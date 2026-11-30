package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"strings"
	"testing"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"golang.org/x/crypto/ssh"
)

func TestGitTokenOnlyCredentialsAcrossTestCreateEdit(t *testing.T) {
	var server *Server
	h, _, _ := gitHTTPFixture(t, true, func(s *Server) { server = s })
	server.gitReader = &connectionReader{}
	for _, remote := range []string{"http://git.enterprise.invalid/team/repo", "https://git.enterprise.invalid/team/repo.git"} {
		body, _ := json.Marshal(map[string]string{"remote_url": remote, "credential_token": "fake-pat"})
		w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/test", string(body))
		if w.Code != http.StatusOK {
			t.Fatalf("token-only test: %d %s", w.Code, w.Body.String())
		}
		body, _ = json.Marshal(map[string]string{"name": "project", "remote_url": remote, "credential_token": "fake-pat"})
		w = gitRequest(t, h, "owner", "POST", "/api/v1/git-sources", string(body))
		if w.Code != http.StatusCreated || strings.Contains(w.Body.String(), "fake-pat") {
			t.Fatalf("token-only create: %d %s", w.Code, w.Body.String())
		}
		var source domain.GitSource
		if err := json.Unmarshal(w.Body.Bytes(), &source); err != nil {
			t.Fatal(err)
		}
		w = gitRequest(t, h, "owner", "PATCH", "/api/v1/git-sources/"+source.ID, `{"credential_username":"","credential_token":"replacement"}`)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "replacement") {
			t.Fatalf("token-only edit: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestGitSSHPrivateKeyAcrossTestCreateEdit(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	private := string(pem.EncodeToMemory(block))
	var server *Server
	h, st, _ := gitHTTPFixture(t, true, func(s *Server) { server = s })
	reader := &connectionReader{}
	server.gitReader = reader
	for _, remote := range []string{"git@git.enterprise.invalid:team/repo.git", "ssh://git.enterprise.invalid:2222/team/repo"} {
		body, _ := json.Marshal(map[string]string{"remote_url": remote, "credential_token": private})
		w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/test", string(body))
		if w.Code != http.StatusOK || len(reader.remotes) == 0 || reader.remotes[len(reader.remotes)-1].Token != private {
			t.Fatalf("SSH draft test status=%d", w.Code)
		}
		body, _ = json.Marshal(map[string]string{"name": "SSH source", "remote_url": remote, "credential_token": private})
		w = gitRequest(t, h, "owner", "POST", "/api/v1/git-sources", string(body))
		if w.Code != http.StatusCreated || strings.Contains(w.Body.String(), "PRIVATE KEY") {
			t.Fatalf("SSH create status=%d", w.Code)
		}
		var dto gitSourceDTO
		if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ patch, token string }{
			{`{"name":"renamed"}`, private},
			{`{"credential_token":null}`, ""},
		} {
			w = gitRequest(t, h, "owner", "PATCH", "/api/v1/git-sources/"+dto.ID, tc.patch)
			if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "PRIVATE KEY") {
				t.Fatalf("SSH patch status=%d", w.Code)
			}
			saved, err := st.GitSourceByID(t.Context(), dto.ID)
			if err != nil || saved.CredentialToken != tc.token {
				t.Fatalf("SSH credential keep/clear failed: %v", err)
			}
		}
	}
}

func TestGitSSHCredentialErrorsAreActionable(t *testing.T) {
	var server *Server
	h, _, _ := gitHTTPFixture(t, true, func(s *Server) { server = s })
	reader := &connectionReader{}
	server.gitReader = reader
	w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/test", `{"remote_url":"git@git.enterprise.invalid:team/repo","credential_token":"fake-pat"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "git_invalid_private_key") {
		t.Fatalf("invalid SSH key: %d %s", w.Code, w.Body.String())
	}
	for _, code := range []string{"git_ssh_unavailable", "git_host_key_failed", "git_redirect_failed"} {
		reader.err = &gitsync.Error{Code: code}
		w = gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/test", `{"remote_url":"git@git.enterprise.invalid:team/repo"}`)
		status := http.StatusBadGateway
		if code == "git_ssh_unavailable" {
			status = http.StatusServiceUnavailable
		}
		if w.Code != status || !strings.Contains(w.Body.String(), code) {
			t.Fatalf("SSH error %s: %d %s", code, w.Code, w.Body.String())
		}
	}
}
