package gitsync

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func requireCode(t *testing.T, err error, want string) {
	t.Helper()
	var safe *Error
	if !errors.As(err, &safe) || safe.Code != want {
		t.Fatalf("error = %v, want safe code %s", err, want)
	}
}

// Catches widening the index profile beyond the agent contract or dropping
// supported extensions, Dockerfile, and POSIX paths with unusual characters.
func TestReaderPolicyAgentTextContract(t *testing.T) {
	for _, ext := range []string{"go", "ts", "tsx", "js", "jsx", "py", "java", "rs", "c", "h", "cpp", "md", "json", "yaml", "yml", "toml", "sql", "sh", "css", "html"} {
		for _, name := range []string{"src/file." + ext, "src/文件 with\nnewline." + strings.ToUpper(ext)} {
			if !indexPath(name) {
				t.Errorf("supported path rejected: %q", name)
			}
		}
	}
	for _, name := range []string{"Dockerfile", "dir/Dockerfile"} {
		if !indexPath(name) {
			t.Errorf("supported path rejected: %q", name)
		}
	}
	for _, name := range []string{"a.txt", "a.exe", "dockerfile", "a.vue", ".git/config.go", "a/.CLAUDE/rules.md", "a/.vscode/tasks.json", "node_modules/pkg/a.ts", "a/vendor/a.go", "dist/a.js", "build/a.go", "target/a.rs", ".bce/a.json", "a/.svn/a.go", "a/.hg/a.go", "a/.cursor/a.md", "a/.windsurf/a.md", "a/.trae/a.md", "a/.roo/a.md", "a/.idea/a.json", "a/.vs/a.json", "a/.fleet/a.json", "a/.zed/a.json"} {
		if indexPath(name) {
			t.Errorf("excluded path accepted: %q", name)
		}
	}
	for _, name := range []string{"", "/a.go", "../a.go", "a/../b.go", "a/./b.go", "a//b.go", "a\x00.go", "C:/a.go", `a\b.go`, "a/", string([]byte{0xff}) + ".go"} {
		if validPath(name) {
			t.Errorf("unsafe path accepted: %q", name)
		}
	}
}

// Catches option/refspec injection and acceptance of non-head Git expressions.
func TestReaderBranchValidation(t *testing.T) {
	for _, branch := range []string{"main", "feature/a-b", "中文", "a@b", "release/1.0"} {
		if !validBranch(branch) {
			t.Errorf("valid branch rejected: %q", branch)
		}
	}
	for _, branch := range []string{"", "-main", "main:other", "+main", "main^", "main~1", "main..x", "a.lock", ".a", "a/.b", "a/", "a//b", "a@{b", "a b", "a\nb", "a\x00b", `a\b`, "a?b", "a[b", "a*b", "a.", "@"} {
		if validBranch(branch) {
			t.Errorf("unsafe branch accepted: %q", branch)
		}
	}
}

// Catches local transports, credential/option injection and ambiguous identities
// before the reader starts any Git subprocess.
func TestReaderRejectsUnsafeRemote(t *testing.T) {
	r := NewReader(t.TempDir())
	for _, raw := range []string{"file:///tmp/repo", "/tmp/repo", "https://user:secret@github.com/a/b", "https://github.com/a/b?x=1", "https://github.com/a/b#frag", "https://github.com/a/%2e%2e/b", "https://github.com/a%2fb", "https://github.com/a//b", "https://github.com/a/../b", "https://github.com/a\\b", "https://github.com/a/b?", "https://github.com/a/b#"} {
		t.Run(raw, func(t *testing.T) {
			_, err := r.Fetch(context.Background(), Remote{URL: raw}, "main")
			if err == nil {
				t.Fatalf("unsafe remote accepted: %s", raw)
			}
			var safe *Error
			if !errors.As(err, &safe) {
				t.Fatalf("unsafe error exposed: %v", err)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), raw) {
				t.Fatalf("remote leaked: %v", err)
			}
		})
	}
}

func TestReaderAcceptsHostsWithoutAllowlist(t *testing.T) {
	for _, ip := range []string{"140.82.112.3", "10.1.2.3", "fd00::1", "127.0.0.1", "::1", "169.254.169.254"} {
		r := NewReader(t.TempDir())
		r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) { return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil }
		if _, err := r.remote(context.Background(), Remote{URL: "http://git.enterprise.invalid:8080/team/repo"}); err != nil {
			t.Fatalf("reachable address refused: %v", err)
		}
	}
}

func TestReaderValidateRemoteCanonicalIdentityWithoutNetwork(t *testing.T) {
	r := NewReader(t.TempDir())
	r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		t.Fatal("source validation attempted DNS")
		return nil, nil
	}
	for _, raw := range []string{"https://GitHub.com:443/Team/Repo.git/", "https://github.com/Team/Repo.git", "https://github.com/Team/Repo"} {
		address, key, err := r.ValidateRemote(Remote{URL: raw})
		if err != nil || key != "https://github.com/Team/Repo" {
			t.Fatalf("identity=%q address=%q err=%v", key, address, err)
		}
		if address != "https://github.com/Team/Repo.git" && address != "https://github.com/Team/Repo" {
			t.Fatalf("unexpected canonical address %q", address)
		}
	}
	_, key, err := r.ValidateRemote(Remote{URL: "https://github.com/team/repo.git"})
	if err != nil || key != "https://github.com/team/repo" {
		t.Fatal("path case was not preserved")
	}
	for _, raw := range []string{"file:///tmp/repo", "ext::sh -c bad", "https://user:secret@github.com/a", "https://github.com/a/../b"} {
		if _, _, err := r.ValidateRemote(Remote{URL: raw}); err == nil {
			t.Fatalf("unsafe source accepted: %s", raw)
		}
	}
	if err := ValidateBranch("feature/a"); err != nil {
		t.Fatal(err)
	}
	requireCode(t, ValidateBranch("a:refs/tags/evil"), "git_invalid_ref")
	r = NewReader(t.TempDir())
	address, key, err := r.ValidateRemote(Remote{URL: "https://github.com/团队/repo name.git"})
	if err != nil {
		t.Fatal(err)
	}
	second, secondKey, err := r.ValidateRemote(Remote{URL: address})
	if err != nil || second != address || secondKey != key {
		t.Fatalf("normalization did not round trip: %q %q %v", second, secondKey, err)
	}
}
