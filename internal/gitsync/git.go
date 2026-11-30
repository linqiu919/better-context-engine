package gitsync

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Remote struct{ URL, Username, Token string }
type File struct{ Path, Content string }
type Checkout struct {
	Commit  string
	Files   []File
	Skipped int
}
type BranchList struct {
	Branches      []string `json:"branches"`
	DefaultBranch string   `json:"default_branch"`
}

// Reader is immutable after construction and can serve concurrent tasks. The
// unexported seams permit tests to use real local Git without enabling local
// transports in the production configuration.
type Reader struct {
	tempDir  string
	limits   readerLimits
	lookupIP func(context.Context, string) ([]net.IPAddr, error)
	command  func(context.Context, ...string) *exec.Cmd
}

func NewReader(tempDir string) *Reader {
	if tempDir == "" {
		tempDir = filepath.Join(os.TempDir(), "bce-git")
	}
	r := &Reader{tempDir: tempDir, limits: defaultLimits(), lookupIP: net.DefaultResolver.LookupIPAddr}
	if binary, err := exec.LookPath("git"); err == nil {
		r.command = func(ctx context.Context, args ...string) *exec.Cmd { return exec.CommandContext(ctx, binary, args...) }
	}
	return r
}

func (r *Reader) Fetch(parent context.Context, remote Remote, branch string) (out Checkout, err error) {
	ctx, cancel := context.WithTimeout(parent, r.limits.timeout)
	defer cancel()
	if err = contextError(ctx); err != nil {
		return Checkout{}, err
	}
	if !validBranch(branch) {
		return Checkout{}, gitError("git_invalid_ref")
	}
	address, pin, err := r.resolveRemote(ctx, remote)
	if err != nil {
		return Checkout{}, err
	}
	remote.URL = address
	task, err := r.newTask(ctx, remote)
	if err != nil {
		return Checkout{}, err
	}
	task.resolve = pin
	defer func() {
		if cleanup := task.close(); err == nil && cleanup != nil {
			out = Checkout{}
			err = cleanup
		}
	}()
	if err = task.requireDNSPin(); err != nil {
		return Checkout{}, err
	}
	if err = task.run([]string{"init", "--bare", "--template=", task.repo}, nil, ioDiscard); err != nil {
		return Checkout{}, err
	}
	if err = task.run([]string{"--git-dir=" + task.repo, "fetch", "--no-tags", "--depth=1", "--no-recurse-submodules", "--no-write-fetch-head", "--no-auto-maintenance", "--", address, "+refs/heads/" + branch + ":refs/bce/target"}, nil, ioDiscard); err != nil {
		return Checkout{}, err
	}
	var oid string
	err = task.run([]string{"--git-dir=" + task.repo, "rev-parse", "--verify", "refs/bce/target^{commit}"}, nil, func(raw io.Reader) error {
		data, e := io.ReadAll(io.LimitReader(raw, 256))
		if e != nil {
			return e
		}
		oid = strings.TrimSpace(string(data))
		if !validOID(oid) {
			return gitError("git_read_failed")
		}
		return nil
	})
	if err != nil {
		return Checkout{}, err
	}
	var entries []treeEntry
	var skipped int
	err = task.run([]string{"--git-dir=" + task.repo, "ls-tree", "-r", "-t", "-l", "-z", "--full-tree", oid}, nil, func(raw io.Reader) error {
		var e error
		entries, skipped, e = readTree(raw, r.limits)
		return e
	})
	if err != nil {
		return Checkout{}, err
	}
	files := []File{}
	if len(entries) > 0 {
		var input strings.Builder
		for _, entry := range entries {
			input.WriteString(entry.oid)
			input.WriteByte('\n')
		}
		err = task.run([]string{"--git-dir=" + task.repo, "cat-file", "--batch"}, strings.NewReader(input.String()), func(raw io.Reader) error {
			var n int
			var e error
			files, n, e = readBlobs(raw, entries, r.limits)
			skipped += n
			return e
		})
		if err != nil {
			return Checkout{}, err
		}
	}
	if err = task.check(); err != nil {
		return Checkout{}, err
	}
	return Checkout{Commit: oid, Files: files, Skipped: skipped}, nil
}

func (r *Reader) Branches(parent context.Context, remote Remote) (out BranchList, err error) {
	ctx, cancel := context.WithTimeout(parent, r.limits.timeout)
	defer cancel()
	address, pin, err := r.resolveRemote(ctx, remote)
	if err != nil {
		return BranchList{}, err
	}
	remote.URL = address
	task, err := r.newTask(ctx, remote)
	if err != nil {
		return BranchList{}, err
	}
	task.resolve = pin
	defer func() {
		if cleanup := task.close(); err == nil && cleanup != nil {
			out = BranchList{}
			err = cleanup
		}
	}()
	if err = task.requireDNSPin(); err != nil {
		return BranchList{}, err
	}
	err = task.run([]string{"ls-remote", "--symref", "--", address, "HEAD", "refs/heads/*"}, nil, func(raw io.Reader) error {
		var e error
		out, e = readBranches(raw, r.limits)
		return e
	})
	if err != nil {
		return BranchList{}, err
	}
	return out, nil
}

// Every task owns its HOME, config, credential helper and plaintext objects.
type gitTask struct {
	reader                   *Reader
	ctx                      context.Context
	cancel                   context.CancelFunc
	root, dir, repo, askpass string
	resolve                  string
	env                      []string
	done                     chan struct{}
	failure                  atomic.Pointer[Error]
}

const askpassScript = `#!/bin/sh
case "$1" in
"Username for '$BCE_GIT_AUTH_ORIGIN'"*|"Username for '$BCE_GIT_AUTH_ORIGIN/"*) printf '%s\n' "$BCE_GIT_USERNAME" ;;
"Password for '$BCE_GIT_PASSWORD_ORIGIN'"*|"Password for '$BCE_GIT_PASSWORD_ORIGIN/"*) printf '%s\n' "$BCE_GIT_TOKEN" ;;
*) exit 1 ;;
esac
`

func (r *Reader) newTask(ctx context.Context, remote Remote) (*gitTask, error) {
	if r.command == nil {
		return nil, gitError("git_unavailable")
	}
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	root, err := filepath.Abs(r.tempDir)
	if err != nil {
		return nil, gitError("git_temp_unavailable")
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, gitError("git_temp_unavailable")
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, gitError("git_temp_unavailable")
	}
	dir, err := os.MkdirTemp(root, "task-")
	if err != nil {
		return nil, gitError("git_temp_unavailable")
	}
	taskCtx, cancel := context.WithCancel(ctx)
	task := &gitTask{reader: r, ctx: taskCtx, cancel: cancel, root: root, dir: dir, repo: filepath.Join(dir, "repo.git"), askpass: filepath.Join(dir, "askpass.sh"), done: make(chan struct{})}
	failed := func() (*gitTask, error) {
		cancel()
		_ = removeTask(root, dir)
		return nil, gitError("git_temp_unavailable")
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return failed()
	}
	if err = os.WriteFile(filepath.Join(dir, taskMarkerName), taskMarker(dir), 0600); err != nil {
		return failed()
	}
	for _, name := range []string{"home", "hooks", "tmp"} {
		if err = os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			return failed()
		}
	}
	if err = os.WriteFile(task.askpass, []byte(askpassScript), 0700); err != nil {
		return failed()
	}
	task.env = isolatedEnvironment(dir, task.askpass, remote)
	if u, _, e := parseGitRemote(remote.URL); e == nil && u.Scheme == "ssh" {
		if err := task.configureSSH(remote); err != nil {
			cancel()
			_ = removeTask(root, dir)
			return nil, err
		}
	}
	go func() {
		defer close(task.done)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-taskCtx.Done():
				return
			case <-ticker.C:
				if e := task.diskUsage(); e != nil {
					var safe *Error
					if errors.As(e, &safe) {
						task.failure.Store(safe)
					}
					cancel()
					return
				}
			}
		}
	}()
	return task, nil
}

func isolatedEnvironment(dir, askpass string, remote Remote) []string {
	env := []string{}
	// In particular, no inherited GIT_*, proxies, tracing, loader variables,
	// credential helpers or alternate object/config directories survive.
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "COMSPEC"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	home := filepath.Join(dir, "home")
	tmp := filepath.Join(dir, "tmp")
	username := remote.Username
	if username == "" && remote.Token != "" {
		username = "oauth2"
	}
	origin, passwordOrigin := "", ""
	if u, err := url.Parse(remote.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		u.Path, u.RawPath, u.RawQuery, u.Fragment = "", "", "", ""
		u.User = nil
		origin = u.String()
		u.User = url.User(username)
		passwordOrigin = u.String()
	}
	return append(env, "HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+home,
		"TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp, "LC_ALL=C", "LANG=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never", "GIT_OPTIONAL_LOCKS=0",
		"GIT_LFS_SKIP_SMUDGE=1", "GIT_ASKPASS="+filepath.ToSlash(askpass),
		"BCE_GIT_AUTH_ORIGIN="+origin, "BCE_GIT_PASSWORD_ORIGIN="+passwordOrigin,
		"BCE_GIT_USERNAME="+username, "BCE_GIT_TOKEN="+remote.Token)
}

func (t *gitTask) check() error {
	if e := t.failure.Load(); e != nil {
		return e
	}
	if err := contextError(t.ctx); err != nil {
		return err
	}
	return t.diskUsage()
}

func (t *gitTask) diskUsage() error {
	var size int64
	err := filepath.WalkDir(t.dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if name != t.dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		size += info.Size()
		if size > t.reader.limits.tempBytes {
			return gitError("git_resource_limit")
		}
		return nil
	})
	if err != nil {
		var safe *Error
		if errors.As(err, &safe) {
			return safe
		}
		return gitError("git_temp_unavailable")
	}
	return nil
}

func removeTask(root, dir string) error {
	relative, err := filepath.Rel(root, dir)
	if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || !strings.HasPrefix(filepath.Base(dir), "task-") {
		return gitError("git_cleanup_failed")
	}
	if err = os.RemoveAll(dir); err != nil {
		return gitError("git_cleanup_failed")
	}
	return nil
}

func (t *gitTask) close() error {
	t.cancel()
	<-t.done
	// No caller-supplied path is ever passed to RemoveAll.
	return removeTask(t.root, t.dir)
}

func ioDiscard(raw io.Reader) error { _, err := io.Copy(io.Discard, raw); return err }

func (t *gitTask) requireDNSPin() error {
	if t.resolve == "" {
		return nil
	}
	found := false
	if err := t.run([]string{"help", "--config"}, nil, func(raw io.Reader) error {
		scanner := bufio.NewScanner(raw)
		for scanner.Scan() {
			if strings.EqualFold(strings.TrimSpace(scanner.Text()), "http.curloptResolve") {
				found = true
			}
		}
		return scanner.Err()
	}); err != nil {
		return err
	}
	if !found {
		return gitError("git_unavailable")
	}
	return nil
}

func (t *gitTask) run(args []string, input io.Reader, consume func(io.Reader) error) error {
	if err := t.check(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(t.ctx)
	defer cancel()
	settings := []string{
		"credential.helper=", "credential.interactive=false", "credential.useHttpPath=true",
		"http.followRedirects=initial", "http.sslVerify=true", "http.proxy=", "http.saveCookies=false",
		"http.lowSpeedLimit=1", "http.lowSpeedTime=30", "protocol.allow=never", "protocol.https.allow=always", "protocol.http.allow=always", "protocol.ssh.allow=always", "protocol.file.allow=never",
		"submodule.recurse=false", "fetch.recurseSubmodules=false", "core.hooksPath=" + filepath.ToSlash(filepath.Join(t.dir, "hooks")),
		"core.attributesFile=" + os.DevNull, "core.fsmonitor=false", "core.quotePath=false", "transfer.fsckObjects=true", "fetch.fsckObjects=true",
		"gc.auto=0", "maintenance.auto=false",
	}
	if t.resolve != "" {
		settings = append(settings, "http.curloptResolve="+t.resolve)
	}
	full := []string{}
	for _, setting := range settings {
		full = append(full, "-c", setting)
	}
	full = append(full, args...)
	cmd := t.reader.command(ctx, full...)
	cmd.Dir = t.dir
	cmd.Env = t.env
	cmd.Stdin = input
	cmd.WaitDelay = 2 * time.Second
	configureGitProcess(cmd)
	stderr := &cappedBuffer{limit: 64 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return gitError("git_unavailable")
	}
	if err = cmd.Start(); err != nil {
		_ = stdout.Close()
		if e := contextError(t.ctx); e != nil {
			return e
		}
		return gitError("git_unavailable")
	}
	// Limit streamed output even for malformed remotes. Blob bodies are consumed
	// one at a time; retained text has its stricter 200 MiB aggregate cap.
	limit := int64(1 << 30)
	for _, arg := range args {
		if arg == "ls-remote" {
			limit = 16 << 20
		}
		if arg == "ls-tree" {
			limit = 256 << 20
		}
	}
	parseErr := consume(&outputBudget{reader: stdout, left: limit})
	if parseErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if err = t.check(); err != nil {
		return err
	}
	if parseErr != nil {
		var safe *Error
		if errors.As(parseErr, &safe) {
			return safe
		}
		return gitError("git_read_failed")
	}
	if waitErr != nil {
		return classifyGitError(stderr.buf.String())
	}
	return nil
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if left := b.limit - b.buf.Len(); left > 0 {
		_, _ = b.buf.Write(p[:min(left, len(p))])
	}
	return n, nil
}

type outputBudget struct {
	reader io.Reader
	left   int64
}

func (b *outputBudget) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.left <= 0 {
		var extra [1]byte
		n, err := b.reader.Read(extra[:])
		if n > 0 {
			return 0, gitError("git_resource_limit")
		}
		return 0, err
	}
	if int64(len(p)) > b.left {
		p = p[:int(b.left)]
	}
	n, err := b.reader.Read(p)
	b.left -= int64(n)
	return n, err
}

func classifyGitError(stderr string) error {
	text := strings.ToLower(stderr)
	switch {
	case strings.Contains(text, "couldn't find remote ref"), strings.Contains(text, "not our ref"):
		return gitError("git_ref_not_found")
	case strings.Contains(text, "host key verification failed"), strings.Contains(text, "remote host identification has changed"):
		return gitError("git_host_key_failed")
	case strings.Contains(text, "permission denied (publickey"), strings.Contains(text, "load key"), strings.Contains(text, "error in libcrypto"):
		return gitError("git_auth_failed")
	case strings.Contains(text, "authentication failed"), strings.Contains(text, "401"), strings.Contains(text, "403"), strings.Contains(text, "could not read username"), strings.Contains(text, "could not read password"):
		return gitError("git_auth_failed")
	case strings.Contains(text, "ssl"), strings.Contains(text, "certificate"), strings.Contains(text, "tls"), strings.Contains(text, "schannel"):
		return gitError("git_tls_failed")
	case strings.Contains(text, "redirect"), strings.Contains(text, "returned error: 301"), strings.Contains(text, "returned error: 302"), strings.Contains(text, "returned error: 303"), strings.Contains(text, "returned error: 307"), strings.Contains(text, "returned error: 308"):
		return gitError("git_redirect_failed")
	case strings.Contains(text, "resolve host"), strings.Contains(text, "connect to"), strings.Contains(text, "timed out"):
		return gitError("git_network_failed")
	default:
		return gitError("git_read_failed")
	}
}

type treeEntry struct {
	oid, path string
	size      int64
}

func readFailure(err error) error {
	var safe *Error
	if errors.As(err, &safe) {
		return safe
	}
	if errors.Is(err, bufio.ErrBufferFull) {
		return gitError("git_resource_limit")
	}
	return gitError("git_read_failed")
}

func readTree(raw io.Reader, limits readerLimits) ([]treeEntry, int, error) {
	reader := bufio.NewReaderSize(raw, 16<<10)
	entries := []treeEntry{}
	count, skipped := 0, 0
	for {
		row, err := reader.ReadSlice(0)
		if err == io.EOF && len(row) == 0 {
			break
		}
		if err != nil {
			return nil, 0, readFailure(err)
		}
		count++
		if count > limits.treeEntries {
			return nil, 0, gitError("git_resource_limit")
		}
		meta, name, ok := strings.Cut(string(row[:len(row)-1]), "\t")
		fields := strings.Fields(meta)
		if !ok || !validPath(name) || len(fields) != 4 || !validOID(fields[2]) {
			return nil, 0, gitError("git_read_failed")
		}
		mode, kind := fields[0], fields[1]
		if mode == "040000" && kind == "tree" && fields[3] == "-" {
			continue
		}
		if mode == "160000" && kind == "commit" && fields[3] == "-" {
			skipped++
			continue
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || size < 0 || kind != "blob" {
			return nil, 0, gitError("git_read_failed")
		}
		if mode == "120000" {
			skipped++
			continue
		}
		if mode != "100644" && mode != "100755" {
			return nil, 0, gitError("git_read_failed")
		}
		if size > maxFileBytes || !indexPath(name) {
			skipped++
			continue
		}
		entries = append(entries, treeEntry{oid: fields[2], path: name, size: size})
	}
	return entries, skipped, nil
}

func readBranches(raw io.Reader, limits readerLimits) (BranchList, error) {
	reader := bufio.NewReaderSize(raw, 16<<10)
	branches := map[string]bool{}
	defaultBranch := ""
	count := 0
	for {
		row, err := reader.ReadSlice('\n')
		if err == io.EOF && len(row) == 0 {
			break
		}
		if err != nil {
			return BranchList{}, readFailure(err)
		}
		value, ref, ok := strings.Cut(strings.TrimSuffix(string(row), "\n"), "\t")
		if !ok {
			return BranchList{}, gitError("git_read_failed")
		}
		if strings.HasPrefix(value, "ref: ") {
			branch, ok := strings.CutPrefix(value, "ref: refs/heads/")
			if !ok || ref != "HEAD" || !validBranch(branch) {
				return BranchList{}, gitError("git_read_failed")
			}
			defaultBranch = branch
			continue
		}
		if !validOID(value) {
			return BranchList{}, gitError("git_read_failed")
		}
		if ref == "HEAD" {
			continue
		}
		branch, ok := strings.CutPrefix(ref, "refs/heads/")
		if !ok || !validBranch(branch) {
			return BranchList{}, gitError("git_read_failed")
		}
		count++
		if count > limits.branches {
			return BranchList{}, gitError("git_resource_limit")
		}
		branches[branch] = true
	}
	out := BranchList{Branches: make([]string, 0, len(branches))}
	for branch := range branches {
		out.Branches = append(out.Branches, branch)
	}
	sort.Strings(out.Branches)
	if branches[defaultBranch] {
		out.DefaultBranch = defaultBranch
	}
	return out, nil
}

func readBlobs(raw io.Reader, entries []treeEntry, limits readerLimits) ([]File, int, error) {
	reader := bufio.NewReaderSize(raw, 16<<10)
	files := []File{}
	skipped := 0
	var total int64
	for _, entry := range entries {
		header, err := reader.ReadSlice('\n')
		if err != nil {
			return nil, 0, readFailure(err)
		}
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[0] != entry.oid || fields[1] != "blob" {
			return nil, 0, gitError("git_read_failed")
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size != entry.size || size < 0 || size > maxFileBytes {
			return nil, 0, gitError("git_read_failed")
		}
		body := make([]byte, int(size))
		if _, err = io.ReadFull(reader, body); err != nil {
			return nil, 0, readFailure(err)
		}
		terminator, err := reader.ReadByte()
		if err != nil || terminator != '\n' {
			return nil, 0, readFailure(err)
		}
		if !indexContent(body) {
			skipped++
			continue
		}
		total += size
		if len(files) >= limits.files || total > limits.textBytes {
			return nil, 0, gitError("git_resource_limit")
		}
		files = append(files, File{Path: entry.path, Content: string(body)})
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return nil, 0, readFailure(err)
	}
	return files, skipped, nil
}
