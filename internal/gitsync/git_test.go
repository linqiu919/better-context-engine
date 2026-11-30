package gitsync

import (
	"bytes"
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const readerTestURL = "https://github.com/test/repo.git"

type fixtureBlob struct{ content, mode string }

func fixtureGit(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir=" + dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func fixtureCommit(t *testing.T, bare string, files map[string]fixtureBlob) string {
	t.Helper()
	var tree func(map[string]fixtureBlob) string
	tree = func(entries map[string]fixtureBlob) string {
		groups := map[string]map[string]fixtureBlob{}
		rows := map[string]string{}
		for name, f := range entries {
			first, rest, sub := strings.Cut(name, "/")
			if sub {
				if groups[first] == nil {
					groups[first] = map[string]fixtureBlob{}
				}
				groups[first][rest] = f
				continue
			}
			mode := f.mode
			if mode == "" {
				mode = "100644"
			}
			kind, oid := "blob", ""
			if mode == "160000" {
				kind = "commit"
				oid = f.content
			} else {
				oid = fixtureGit(t, bare, f.content, "hash-object", "-w", "--stdin")
			}
			rows[first] = fmt.Sprintf("%s %s %s\t%s\x00", mode, kind, oid, first)
		}
		for name, entries := range groups {
			rows[name] = fmt.Sprintf("040000 tree %s\t%s\x00", tree(entries), name)
		}
		keys := make([]string, 0, len(rows))
		for name := range rows {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		var data strings.Builder
		for _, name := range keys {
			data.WriteString(rows[name])
		}
		return fixtureGit(t, bare, data.String(), "mktree", "-z")
	}
	return fixtureGit(t, bare, "test\n", "commit-tree", tree(files))
}

func fixtureBare(t *testing.T, files map[string]fixtureBlob) (string, string) {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "remote.git")
	fixtureGit(t, bare, "", "init", "--bare", "--template=", bare)
	commit := fixtureCommit(t, bare, files)
	fixtureGit(t, bare, "", "update-ref", "refs/heads/main", commit)
	fixtureGit(t, bare, "", "symbolic-ref", "HEAD", "refs/heads/main")
	return bare, commit
}

// Only the test command factory maps a validated HTTPS remote to file://.
// Production has no exported transport bypass and always denies file transport.
func localReader(t *testing.T, bare string) *Reader {
	t.Helper()
	r := NewReader(t.TempDir())
	r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("140.82.112.3")}}, nil
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(bare)}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	r.command = func(ctx context.Context, args ...string) *exec.Cmd {
		actual := append([]string(nil), args...)
		for i, arg := range actual {
			if arg == readerTestURL {
				actual[i] = u.String()
			}
			if arg == "protocol.file.allow=never" {
				actual[i] = "protocol.file.allow=always"
			}
		}
		return exec.CommandContext(ctx, "git", actual...)
	}
	return r
}

func assertReaderClean(t *testing.T, r *Reader) {
	t.Helper()
	entries, err := os.ReadDir(r.tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary plaintext left behind: %v", entries)
	}
}

// Catches checkout/path splitting, following symlinks/submodules, filter/LFS
// execution and silently converting invalid or unsupported content.
func TestReaderFetchBareSnapshot(t *testing.T) {
	files := map[string]fixtureBlob{
		"main.go": {"package main\n", ""}, "Dockerfile": {"FROM scratch\n", ""},
		"src/文件 with\nnewline.go": {"package newline\n", "100755"}, "empty.go": {"", ""},
		"nul.go": {"a\x00b", ""}, "bad.go": {string([]byte{0xff, 0xfe}), ""},
		"large.go": {strings.Repeat("x", 1024*1024+1), ""}, "edge.go": {strings.Repeat("x", 1024*1024), ""},
		"lfs.go":     {"version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 123\n", ""},
		"README.txt": {"unsupported", ""}, "a/node_modules/x.ts": {"excluded", ""}, ".cursor/settings.json": {"excluded", ""},
		"link.go": {"main.go", "120000"}, ".gitattributes": {"*.go filter=evil", ""},
		".gitignore": {"main.go\n", ""},
	}
	bare, commit := fixtureBare(t, files)
	files["submodule"] = fixtureBlob{commit, "160000"}
	commit = fixtureCommit(t, bare, files)
	fixtureGit(t, bare, "", "update-ref", "refs/heads/main", commit)
	r := localReader(t, bare)
	got, err := r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
	if err != nil {
		t.Fatal(err)
	}
	if got.Commit != commit {
		t.Fatalf("commit=%s want=%s", got.Commit, commit)
	}
	want := map[string]string{"main.go": "package main\n", "Dockerfile": "FROM scratch\n", "src/文件 with\nnewline.go": "package newline\n", "empty.go": "", "edge.go": strings.Repeat("x", 1024*1024)}
	actual := map[string]string{}
	for _, f := range got.Files {
		actual[f.Path] = f.Content
	}
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("manifest differs; got paths=%v", reflect.ValueOf(actual).MapKeys())
	}
	if got.Skipped != len(files)-len(want) {
		t.Fatalf("skipped=%d want=%d", got.Skipped, len(files)-len(want))
	}
	assertReaderClean(t, r)
	files = map[string]fixtureBlob{"new.go": {"package new\n", ""}}
	newCommit := fixtureCommit(t, bare, files)
	fixtureGit(t, bare, "", "update-ref", "refs/heads/main", newCommit)
	newGot, err := r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
	if err != nil || newGot.Commit != newCommit || !reflect.DeepEqual(newGot.Files, []File{{Path: "new.go", Content: "package new\n"}}) {
		t.Fatalf("force push not read atomically: %+v %v", newGot, err)
	}
	if got.Commit != commit || actual["main.go"] != "package main\n" {
		t.Fatal("previous checkout mutated")
	}
	assertReaderClean(t, r)
}

func TestReaderBranchesAndMissingRef(t *testing.T) {
	bare, commit := fixtureBare(t, map[string]fixtureBlob{})
	fixtureGit(t, bare, "", "update-ref", "refs/heads/feature/a", commit)
	fixtureGit(t, bare, "", "update-ref", "refs/tags/ignore", commit)
	r := localReader(t, bare)
	got, err := r.Branches(context.Background(), Remote{URL: readerTestURL})
	if err != nil || !reflect.DeepEqual(got.Branches, []string{"feature/a", "main"}) || got.DefaultBranch != "main" {
		t.Fatalf("branches=%+v error=%v", got, err)
	}
	_, err = r.Fetch(context.Background(), Remote{URL: readerTestURL}, "missing")
	requireCode(t, err, "git_ref_not_found")
	empty, err := r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
	if err != nil || len(empty.Files) != 0 || empty.Commit != commit {
		t.Fatalf("empty committed tree rejected: %+v %v", empty, err)
	}
	fixtureGit(t, bare, "", "update-ref", "-d", "refs/heads/main")
	fixtureGit(t, bare, "", "update-ref", "-d", "refs/heads/feature/a")
	got, err = r.Branches(context.Background(), Remote{URL: readerTestURL})
	if err != nil || got.Branches == nil || len(got.Branches) != 0 || got.DefaultBranch != "" {
		t.Fatalf("empty remote=%+v %v", got, err)
	}
	assertReaderClean(t, r)
}

// Catches publication of partial results when a total resource cap is crossed.
func TestReaderResourceLimitsFailWholeRead(t *testing.T) {
	bare, _ := fixtureBare(t, map[string]fixtureBlob{"a.go": {"aaa", ""}, "b.go": {"bbb", ""}})
	for _, which := range []string{"tree", "files", "text", "disk", "branches"} {
		t.Run(which, func(t *testing.T) {
			r := localReader(t, bare)
			switch which {
			case "tree":
				r.limits.treeEntries = 1
			case "files":
				r.limits.files = 1
			case "text":
				r.limits.textBytes = 5
			case "disk":
				r.limits.tempBytes = 1
			case "branches":
				r.limits.branches = 0
			}
			if which == "branches" {
				_, err := r.Branches(context.Background(), Remote{URL: readerTestURL})
				requireCode(t, err, "git_resource_limit")
			} else {
				got, err := r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
				requireCode(t, err, "git_resource_limit")
				if got.Commit != "" || len(got.Files) != 0 {
					t.Fatal("partial checkout returned")
				}
			}
			assertReaderClean(t, r)
		})
	}
}

func TestReaderCancellationAndTimeout(t *testing.T) {
	bare, _ := fixtureBare(t, map[string]fixtureBlob{"a.go": {"a", ""}})
	r := localReader(t, bare)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.Fetch(ctx, Remote{URL: readerTestURL}, "main")
	requireCode(t, err, "git_cancelled")
	r.limits.timeout = time.Nanosecond
	_, err = r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
	requireCode(t, err, "git_timeout")
}

// Catches inherited Git config, helper, credential and alternate-object paths.
func TestReaderSanitizesEnvironmentAndCredentials(t *testing.T) {
	bare, _ := fixtureBare(t, map[string]fixtureBlob{"a.go": {"package a\n", ""}})
	for key, value := range map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "invalid", "GIT_CONFIG_VALUE_0": "invalid", "GIT_CONFIG_PARAMETERS": "invalid syntax", "GIT_DIR": "missing", "GIT_WORK_TREE": "missing", "GIT_OBJECT_DIRECTORY": "missing", "GIT_ALTERNATE_OBJECT_DIRECTORIES": "missing", "GIT_EXEC_PATH": "missing", "GIT_SSL_NO_VERIFY": "1", "GIT_ASKPASS": "missing", "GIT_TRACE": "1", "GIT_TRACE_CURL": "1", "HTTPS_PROXY": "http://127.0.0.1:1"} {
		t.Setenv(key, value)
	}
	r := localReader(t, bare)
	const secret = "reader-secret-'$(bad)&value"
	got, err := r.Fetch(context.Background(), Remote{URL: readerTestURL, Username: "oauth2", Token: secret}, "main")
	if err != nil || len(got.Files) != 1 {
		t.Fatalf("environment not isolated: %+v %v", got, err)
	}
	assertReaderClean(t, r)
	_, err = r.Fetch(context.Background(), Remote{URL: readerTestURL, Token: secret}, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err != nil && strings.Contains(err.Error(), secret) {
		t.Fatal("credential leaked")
	}
}

func TestReaderMalformedGitOutputFailsClosed(t *testing.T) {
	for _, data := range []string{"not a tree\x00", "100644 blob bad 5\ta.go\x00", "100644 blob " + strings.Repeat("a", 40) + " 3\t../a.go\x00"} {
		_, _, err := readTree(strings.NewReader(data), defaultLimits())
		requireCode(t, err, "git_read_failed")
	}
	for _, data := range []string{"nonsense\n", strings.Repeat("a", 40) + "\trefs/heads/a:bad\n"} {
		_, err := readBranches(strings.NewReader(data), defaultLimits())
		requireCode(t, err, "git_read_failed")
	}
	entry := treeEntry{oid: strings.Repeat("a", 40), path: "a.go", size: 3}
	for _, data := range []string{entry.oid + " blob 3\nab", entry.oid + " blob 4\nabcd\n", strings.Repeat("b", 40) + " blob 3\nabc\n"} {
		_, _, err := readBlobs(bytes.NewBufferString(data), []treeEntry{entry}, defaultLimits())
		requireCode(t, err, "git_read_failed")
	}
}

// Exercise real Git/libcurl and the real ASKPASS script. The command seam
// changes only the test endpoint and its CA, never credential/helper behavior.
func httpsRemote(server *httptest.Server) string {
	u, _ := url.Parse(server.URL)
	return "https://" + net.JoinHostPort("example.com", u.Port()) + "/repo.git"
}

func httpsReader(t *testing.T, server *httptest.Server, trust bool) *Reader {
	t.Helper()
	r := NewReader(t.TempDir())
	r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("140.82.112.3")}}, nil
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	// httptest's certificate contains example.com. Use the DNS SAN on both
	// OpenSSL and Schannel and pin the fixture's loopback IP only in this seam.
	host := net.JoinHostPort("example.com", endpoint.Port())
	r.command = func(ctx context.Context, args ...string) *exec.Cmd {
		actual := []string{}
		if runtime.GOOS == "windows" {
			actual = append(actual, "-c", "http.schannelUseSSLCAInfo=true")
		}
		if trust {
			actual = append(actual, "-c", "http.sslCAInfo="+filepath.ToSlash(ca))
		}
		for _, arg := range args {
			if strings.HasPrefix(arg, "http.curloptResolve=") {
				arg = "http.curloptResolve=" + host + ":" + endpoint.Hostname()
			}
			actual = append(actual, arg)
		}
		return exec.CommandContext(ctx, "git", actual...)
	}
	return r
}

func TestReaderHTTPSInitialRedirectAndTLSVerification(t *testing.T) {
	var followed atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed.Add(1); w.WriteHeader(500) }))
	defer target.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer server.Close()
	r := httpsReader(t, server, true)
	_, err := r.Branches(context.Background(), Remote{URL: httpsRemote(server)})
	if err == nil || followed.Load() == 0 {
		t.Fatalf("redirect followed=%d error=%v", followed.Load(), err)
	}
	requireCode(t, err, "git_read_failed")
	assertReaderClean(t, r)
	untrusted := httpsReader(t, server, false)
	_, err = untrusted.Branches(context.Background(), Remote{URL: httpsRemote(server)})
	requireCode(t, err, "git_tls_failed")
	assertReaderClean(t, untrusted)
}

func TestClassifyGitHTTPRedirectErrors(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			err := classifyGitError(fmt.Sprintf("fatal: unable to access 'https://git.example.com/team/repo/': The requested URL returned error: %d", status))
			requireCode(t, err, "git_redirect_failed")
		})
	}
	requireCode(t, classifyGitError("The requested URL returned error: 404"), "git_read_failed")
}

func TestReaderHTTPSAskpassAndErrorRedaction(t *testing.T) {
	const username = "oauth2"
	const token = "test-$('&)-secret"
	var authenticated atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if ok && u == username && p == token {
			authenticated.Store(true)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	r := httpsReader(t, server, true)
	_, err := r.Branches(context.Background(), Remote{URL: httpsRemote(server), Username: username, Token: token})
	requireCode(t, err, "git_auth_failed")
	if !authenticated.Load() {
		t.Fatal("ASKPASS did not supply exact credentials")
	}
	if strings.Contains(err.Error(), token) || strings.Contains(fmt.Sprintf("%+v", err), token) {
		t.Fatal("error leaked credential")
	}
	assertReaderClean(t, r)
}

func TestReaderCancellationStopsHTTPProcessTree(t *testing.T) {
	started := make(chan struct{}, 1)
	disconnected := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			select {
			case disconnected <- struct{}{}:
			default:
			}
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	r := httpsReader(t, server, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := r.Branches(ctx, Remote{URL: httpsRemote(server)}); finished <- err }()
	select {
	case <-started:
	case err := <-finished:
		t.Fatalf("Git failed before HTTPS: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Git never reached HTTPS server")
	}
	cancel()
	select {
	case err := <-finished:
		requireCode(t, err, "git_cancelled")
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled Git process or its descendant kept output pipes open")
	}
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("Git HTTPS descendant survived cancellation")
	}
	assertReaderClean(t, r)
}

func TestReaderStreamBudgetKeepsResourceError(t *testing.T) {
	oid := strings.Repeat("a", 40)
	tree := "100644 blob " + oid + " 3\ta.go\x00"
	_, _, err := readTree(&outputBudget{reader: strings.NewReader(tree), left: int64(len(tree) - 1)}, defaultLimits())
	requireCode(t, err, "git_resource_limit")
	branches := oid + "\trefs/heads/main\n"
	_, err = readBranches(&outputBudget{reader: strings.NewReader(branches), left: int64(len(branches) - 1)}, defaultLimits())
	requireCode(t, err, "git_resource_limit")
	blob := oid + " blob 3\nabc\n"
	_, _, err = readBlobs(&outputBudget{reader: strings.NewReader(blob), left: int64(len(blob) - 2)}, []treeEntry{{oid: oid, path: "a.go", size: 3}}, defaultLimits())
	requireCode(t, err, "git_resource_limit")
}

// Catch replacing the pinned OID with a mutable local ref during tree reads.
func TestReaderPinsCommitBeforeTreeRead(t *testing.T) {
	bare, commit := fixtureBare(t, map[string]fixtureBlob{"old.go": {"old", ""}})
	r := localReader(t, bare)
	base := r.command
	r.command = func(ctx context.Context, args ...string) *exec.Cmd {
		if containsArgument(args, "ls-tree") {
			repo := argumentGitDir(args)
			other := fixtureCommit(t, repo, map[string]fixtureBlob{"new.go": {"new", ""}})
			fixtureGit(t, repo, "", "update-ref", "refs/bce/target", other)
		}
		return base(ctx, args...)
	}
	got, err := r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
	if err != nil || got.Commit != commit || !reflect.DeepEqual(got.Files, []File{{Path: "old.go", Content: "old"}}) {
		t.Fatalf("mutable ref changed snapshot: %+v %v", got, err)
	}
	assertReaderClean(t, r)
}

func containsArgument(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}
func argumentGitDir(args []string) string {
	for _, arg := range args {
		if path, ok := strings.CutPrefix(arg, "--git-dir="); ok {
			return path
		}
	}
	return ""
}

func TestReaderMissingBlobFailsWholeRead(t *testing.T) {
	bare, _ := fixtureBare(t, map[string]fixtureBlob{"a.go": {"a", ""}, "b.go": {"b", ""}})
	r := localReader(t, bare)
	base := r.command
	r.command = func(ctx context.Context, args ...string) *exec.Cmd {
		if containsArgument(args, "cat-file") {
			repo := argumentGitDir(args)
			rel, err := filepath.Rel(r.tempDir, repo)
			if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || rel == "." {
				t.Fatal("invalid test fixture deletion target")
			}
			if err := os.RemoveAll(filepath.Join(repo, "objects")); err != nil {
				t.Fatal(err)
			}
		}
		return base(ctx, args...)
	}
	got, err := r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
	requireCode(t, err, "git_read_failed")
	if got.Commit != "" || len(got.Files) > 0 {
		t.Fatal("partial checkout returned after blob read failure")
	}
	assertReaderClean(t, r)
}

func TestReaderTaskPermissionsAndSecretPersistence(t *testing.T) {
	r := NewReader(t.TempDir())
	const secret = "not-on-disk"
	task, err := r.newTask(context.Background(), Remote{Username: "oauth2", Token: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer task.close()
	info, err := os.Stat(task.dir)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
		t.Fatalf("task permissions=%v", info.Mode())
	}
	if err := filepath.WalkDir(task.dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("secret persisted to disk")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "task-outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	requireCode(t, removeTask(task.root, outside), "git_cleanup_failed")
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("cleanup escaped task root: %v", err)
	}
}

// Git renames temporary pack files while the budget monitor enumerates them.
// A disappearing old name is not a read failure or a reason to abort the job.
func TestReaderDiskBudgetToleratesObjectRenames(t *testing.T) {
	r := NewReader(t.TempDir())
	task, err := r.newTask(context.Background(), Remote{})
	if err != nil {
		t.Fatal(err)
	}
	defer task.close()
	first, second := filepath.Join(task.dir, "pack.tmp"), filepath.Join(task.dir, "pack.ready")
	if err := os.WriteFile(first, []byte("object"), 0600); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(first, second)
			_ = os.Rename(second, first)
		}
	}()
	defer func() { close(stop); <-done }()
	for i := 0; i < 2000; i++ {
		if err := task.check(); err != nil {
			t.Fatalf("pack rename failed budget monitor: %v", err)
		}
	}
}
