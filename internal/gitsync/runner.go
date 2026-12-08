package gitsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxFileBytes     = 1024 * 1024 // matches cmd/agent per-file cap
	maxFiles         = 50000       // matches server publish limit
	maxProbeBranches = 200         // cap remote branch list returned to the UI
)

// ProbeResult holds the remote repository's default branch and available
// branches discovered via `git ls-remote --symref`.
type ProbeResult struct {
	DefaultBranch string   `json:"default_branch"`
	Branches      []string `json:"branches"`
	Truncated     bool     `json:"truncated,omitempty"`
}

// ProbeRemote verifies connectivity and credentials against a remote Git
// repository through the SSRF-filtering proxy and returns its default branch
// and head branch list without cloning any objects.
func ProbeRemote(ctx context.Context, req Request) (ProbeResult, error) {
	proxy, err := startSyncProxy(req.Policy)
	if err != nil {
		return ProbeResult{}, err
	}
	defer proxy.Close()
	tmpHome, err := os.MkdirTemp("", "bce-git-probe-*")
	if err != nil {
		return ProbeResult{}, err
	}
	defer os.RemoveAll(tmpHome)
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := runGit(pctx, tmpHome, proxy.proxyURL, req, "ls-remote", "--symref", "--", req.RemoteURL, "HEAD", "refs/heads/*")
	if err != nil {
		return ProbeResult{}, err
	}
	var defaultBranch string
	seen := map[string]struct{}{}
	branches := make([]string, 0, 16)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "ref:") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[2] == "HEAD" && strings.HasPrefix(fields[1], "refs/heads/") {
				cand := strings.TrimPrefix(fields[1], "refs/heads/")
				if ValidateBranch(cand) == nil {
					defaultBranch = cand
				}
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "refs/heads/") {
			name := strings.TrimPrefix(fields[1], "refs/heads/")
			if ValidateBranch(name) != nil {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			branches = append(branches, name)
		}
	}
	sort.Strings(branches)
	if defaultBranch == "" {
		for _, pref := range []string{"main", "master"} {
			if _, ok := seen[pref]; ok {
				defaultBranch = pref
				break
			}
		}
		if defaultBranch == "" && len(branches) > 0 {
			defaultBranch = branches[0]
		}
	}
	if defaultBranch != "" {
		if _, ok := seen[defaultBranch]; ok {
			ordered := make([]string, 0, len(branches))
			ordered = append(ordered, defaultBranch)
			for _, b := range branches {
				if b != defaultBranch {
					ordered = append(ordered, b)
				}
			}
			branches = ordered
		}
	}
	truncated := false
	if len(branches) > maxProbeBranches {
		branches = branches[:maxProbeBranches]
		truncated = true
	}
	return ProbeResult{
		DefaultBranch: defaultBranch,
		Branches:      branches,
		Truncated:     truncated,
	}, nil
}

// Request specifies one remote Git probe or shallow sync operation.
type Request struct {
	RemoteURL  string
	Branch     string
	AuthType   string
	Credential string
	Policy     Policy
}

// ScannedFile records one indexable file's metadata without retaining its
// content in memory; callers read content on demand only for missing blobs.
type ScannedFile struct {
	BlobName string
	NormPath string
	RelPath  string
	RawBytes int64
}

// Checkout holds a shallow cloned repository on disk and its scanned manifest.
// Callers must call Close() to remove the temporary directory.
type Checkout struct {
	Commit  string
	Files   []ScannedFile
	tmpDir  string
	repoDir string
}

// Close removes the temporary checkout directory.
func (c *Checkout) Close() {
	if c != nil && c.tmpDir != "" {
		_ = os.RemoveAll(c.tmpDir)
		c.tmpDir = ""
	}
}

// ReadFile reads one previously scanned file back from disk and re-normalizes
// its path and content to valid UTF-8.
func (c *Checkout) ReadFile(rel string) (string, string, error) {
	normPath, content, ok := readIndexFile(c.repoDir, rel)
	if !ok {
		return "", "", fmt.Errorf("file %s is no longer readable", rel)
	}
	return normPath, content, nil
}

// ProbeHead queries the remote's branch tip via `git ls-remote` through the
// SSRF-filtering proxy without transferring any repository objects.
func ProbeHead(ctx context.Context, req Request) (string, error) {
	if err := ValidateBranch(req.Branch); err != nil {
		return "", err
	}
	proxy, err := startSyncProxy(req.Policy)
	if err != nil {
		return "", err
	}
	defer proxy.Close()
	tmpHome, err := os.MkdirTemp("", "bce-git-probe-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpHome)
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ref := "refs/heads/" + req.Branch
	out, err := runGit(pctx, tmpHome, proxy.proxyURL, req, "ls-remote", "--heads", "--", req.RemoteURL, ref)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ref {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("branch %q not found on remote", req.Branch)
}

// CloneAndScan performs a single-branch shallow clone into a temporary
// directory (bounded by timeout and disk quota) and streams files to compute
// content-addressed blob names matching cmd/agent and the BCE server.
func CloneAndScan(ctx context.Context, req Request) (*Checkout, error) {
	if err := ValidateBranch(req.Branch); err != nil {
		return nil, err
	}
	proxy, err := startSyncProxy(req.Policy)
	if err != nil {
		return nil, err
	}
	defer proxy.Close()
	tmpDir, err := os.MkdirTemp("", "bce-git-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	homeDir := filepath.Join(tmpDir, "home")
	repoDir := filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(homeDir, 0700); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, req.Policy.syncTimeout())
	defer cancel()

	// Watch temporary disk usage while cloning so a huge repo cannot fill the
	// container's disk or memory.
	maxBytes := req.Policy.maxRepoBytes()
	var overLimit atomic.Bool
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-cctx.Done():
				return
			case <-ticker.C:
				if dirBytes(tmpDir) > maxBytes {
					overLimit.Store(true)
					cancel()
					return
				}
			}
		}
	}()

	// Try --filter=blob:limit=1m first to skip oversized blobs during the
	// initial fetch (git checkout may still lazily fetch working-tree files
	// over 1 MB; total checkout size is enforced by the disk watchdog above),
	// and fall back to a plain shallow clone for older internal Git servers
	// that do not advertise uploadpack.allowFilter.
	_, err = runGit(cctx, homeDir, proxy.proxyURL, req,
		"clone", "--depth=1", "--single-branch", "--no-tags", "--branch", req.Branch,
		"--filter=blob:limit=1m", "--", req.RemoteURL, repoDir)
	if err != nil && !overLimit.Load() && cctx.Err() == nil && isUnsupportedFilter(err.Error()) {
		_ = os.RemoveAll(repoDir)
		_, err = runGit(cctx, homeDir, proxy.proxyURL, req,
			"clone", "--depth=1", "--single-branch", "--no-tags", "--branch", req.Branch,
			"--", req.RemoteURL, repoDir)
	}
	cancel()
	<-watchDone
	if overLimit.Load() {
		return nil, fmt.Errorf("repository checkout exceeded the %d MB disk limit", maxBytes/(1024*1024))
	}
	if err != nil {
		return nil, err
	}
	if dirBytes(tmpDir) > maxBytes {
		return nil, fmt.Errorf("repository checkout exceeded the %d MB disk limit", maxBytes/(1024*1024))
	}

	commitOut, err := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return nil, fmt.Errorf("read HEAD commit: %w", err)
	}
	commit := strings.TrimSpace(string(commitOut))

	rawList, err := exec.CommandContext(ctx, "git", "-C", repoDir, "ls-files", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("list repository files: %w", err)
	}
	parts := bytes.Split(rawList, []byte{0})
	seen := make(map[string]bool, len(parts))
	files := make([]ScannedFile, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		rel := string(p)
		normPath, content, ok := readIndexFile(repoDir, rel)
		if !ok {
			continue
		}
		name := blobName(normPath, content)
		if seen[name] {
			continue
		}
		seen[name] = true
		files = append(files, ScannedFile{
			BlobName: name,
			NormPath: normPath,
			RelPath:  rel,
			RawBytes: int64(len(content)),
		})
		if len(files) > maxFiles {
			return nil, fmt.Errorf("repository exceeds the %d-file index limit", maxFiles)
		}
	}
	if len(files) == 0 {
		return nil, errors.New("no indexable files found in repository")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].BlobName < files[j].BlobName })
	cleanup = false
	return &Checkout{Commit: commit, Files: files, tmpDir: tmpDir, repoDir: repoDir}, nil
}

func runGit(ctx context.Context, homeDir, proxyURL string, req Request, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = homeDir
	cmd.Env = gitEnv(homeDir, proxyURL, req)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(Redact(msg, req.Credential))
	}
	return stdout.String(), nil
}

func gitEnv(homeDir, proxyURL string, req Request) []string {
	allowProto := "https"
	if req.Policy.AllowHTTP {
		allowProto = "http:https"
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + homeDir,
		"LC_ALL=C",
		"LANG=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ALLOW_PROTOCOL=" + allowProto,
		"HTTPS_PROXY=" + proxyURL,
		"HTTP_PROXY=" + proxyURL,
		"https_proxy=" + proxyURL,
		"http_proxy=" + proxyURL,
		"NO_PROXY=",
		"no_proxy=",
		"ALL_PROXY=",
		"all_proxy=",
	}
	cfgIdx := 0
	addCfg := func(k, v string) {
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", cfgIdx, k),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", cfgIdx, v),
		)
		cfgIdx++
	}
	// Restrict redirects to initial connection so later object fetches cannot
	// be steered arbitrarily; every redirect still traverses syncProxy.
	addCfg("http.followRedirects", "initial")
	if req.Credential != "" {
		if u, err := url.Parse(req.RemoteURL); err == nil && u.Scheme != "" && u.Host != "" {
			// Scoped to the exact origin so redirects to another host never
			// receive the PAT Authorization header.
			origin := u.Scheme + "://" + u.Host
			basic := base64.StdEncoding.EncodeToString([]byte("git:" + req.Credential))
			addCfg("http."+origin+".extraheader", "Authorization: Basic "+basic)
		}
	}
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", cfgIdx))
	return env
}

func isUnsupportedFilter(errMsg string) bool {
	lower := strings.ToLower(errMsg)
	return strings.Contains(lower, "filter") && (strings.Contains(lower, "not supported") ||
		strings.Contains(lower, "does not support") ||
		strings.Contains(lower, "not recognized") ||
		strings.Contains(lower, "unknown") ||
		strings.Contains(lower, "invalid"))
}

func dirBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func blobName(path, content string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte(content))
	return hex.EncodeToString(h.Sum(nil))
}

var supportedExts = map[string]bool{
	".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
	".py": true, ".java": true, ".rs": true, ".c": true, ".h": true,
	".cpp": true, ".hpp": true, ".vue": true, ".xml": true, ".properties": true,
	".md": true, ".json": true, ".yaml": true, ".yml": true, ".toml": true,
	".sql": true, ".sh": true, ".css": true, ".html": true,
}

var ignoredDirs = map[string]bool{
	".git": true, ".bce": true, "node_modules": true,
	"vendor": true, "dist": true, "build": true, "target": true,
}

func readIndexFile(root, relative string) (string, string, bool) {
	relSlash := filepath.ToSlash(relative)
	for _, seg := range strings.Split(relSlash, "/") {
		if ignoredDirs[seg] {
			return "", "", false
		}
	}
	ext := strings.ToLower(filepath.Ext(relative))
	if !supportedExts[ext] && filepath.Base(relative) != "Dockerfile" {
		return "", "", false
	}
	full := filepath.Join(root, filepath.FromSlash(relative))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes {
		return "", "", false
	}
	raw, err := os.ReadFile(full)
	if err != nil || bytes.Contains(raw, []byte{0}) {
		return "", "", false
	}
	return strings.ToValidUTF8(relSlash, "\uFFFD"), strings.ToValidUTF8(string(raw), "\uFFFD"), true
}
