package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
)

type connectionReader struct {
	remotes []gitsync.Remote
	err     error
}

func (b *connectionReader) Branches(ctx context.Context, remote gitsync.Remote) (gitsync.BranchList, error) {
	b.remotes = append(b.remotes, remote)
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Minute {
		panic("connection test must have a bounded deadline")
	}
	return gitsync.BranchList{Branches: []string{"main", "develop"}, DefaultBranch: "main"}, b.err
}

func TestGitConnectionTestDoesNotSaveSource(t *testing.T) {
	var server *Server
	h, st, _ := gitHTTPFixture(t, true, func(s *Server) { server = s })
	reader := &connectionReader{}
	server.gitReader = reader
	w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/test", `{"remote_url":"https://github.com/team/repo.git","credential_username":"git-user","credential_token":"fake-pat"}`)
	if w.Code != 200 {
		t.Fatalf("test: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Count   int    `json:"branch_count"`
		Default string `json:"default_branch"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 || result.Default != "main" || strings.Contains(w.Body.String(), "fake-pat") {
		t.Fatalf("result: %s", w.Body.String())
	}
	if len(reader.remotes) != 1 || reader.remotes[0].Token != "fake-pat" {
		t.Fatal("draft credentials were not used")
	}
	sources, err := st.ListGitSources(context.Background(), "owner")
	if err != nil || len(sources) != 0 {
		t.Fatalf("test persisted a source: %v", err)
	}
}

func TestGitConnectionTestUsesDraftWithoutChangingSavedCredentials(t *testing.T) {
	var server *Server
	h, st, _ := gitHTTPFixture(t, true, func(s *Server) { server = s })
	reader := &connectionReader{}
	server.gitReader = reader
	src := domain.GitSource{ID: "connection", OwnerID: "owner", Name: "source", RemoteURL: "https://github.com/team/repo.git", RemoteKey: "https://github.com/team/repo", CredentialUsername: "saved-user", CredentialToken: "saved-token"}
	if err := st.SaveGitSource(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ body, username, token string }{
		{`{}`, "saved-user", "saved-token"},
		{`{"credential_username":"draft-user","credential_token":"replacement"}`, "draft-user", "replacement"},
		{`{"credential_token":null}`, "saved-user", ""},
	} {
		w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/connection/test", tc.body)
		if w.Code != 200 {
			t.Fatalf("test: %d %s", w.Code, w.Body.String())
		}
		got := reader.remotes[len(reader.remotes)-1]
		if got.URL != src.RemoteURL || got.Username != tc.username || got.Token != tc.token {
			t.Fatal("incorrect effective credentials")
		}
	}
	saved, err := st.GitSourceByID(context.Background(), src.ID)
	if err != nil || saved.CredentialToken != src.CredentialToken || saved.CredentialUsername != src.CredentialUsername {
		t.Fatal("test changed saved credentials")
	}
	before := len(reader.remotes)
	for _, tc := range []struct {
		user, path, body string
		status           int
	}{
		{"other", "/api/v1/git-sources/connection/test", `{}`, 404},
		{"owner", "/api/v1/git-sources/connection/test", `{"remote_url":"https://github.com/other/repo"}`, 400},
		{"owner", "/api/v1/git-sources/test", `{"remote_url":"file:///tmp/repo"}`, 400},
		{"owner", "/api/v1/git-sources/test", `{"remote_url":"https://github.com/a/b","credential_token":"bad\npat"}`, 400},
	} {
		w := gitRequest(t, h, tc.user, "POST", tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatalf("rejection: got %d want %d: %s", w.Code, tc.status, w.Body.String())
		}
	}
	if len(reader.remotes) != before {
		t.Fatal("invalid request reached Git")
	}
}

func TestGitConnectionTestRespectsSessionCSRFAndCapability(t *testing.T) {
	h, _, _ := gitHTTPFixture(t, true)
	for _, signedIn := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/git-sources/test", strings.NewReader(`{}`))
		if signedIn {
			r.AddCookie(&http.Cookie{Name: "bce_session", Value: "owner-session"})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 401
		if signedIn {
			want = 403
		}
		if w.Code != want {
			t.Fatalf("auth: got %d want %d", w.Code, want)
		}
	}
	h, _, _ = gitHTTPFixture(t, false)
	w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/test", `{}`)
	if w.Code != 503 {
		t.Fatalf("disabled: %d", w.Code)
	}
}

func TestGitConnectionTestRedactsErrorsAndSharesBranchRateLimit(t *testing.T) {
	var server *Server
	h, st, _ := gitHTTPFixture(t, true, func(s *Server) { server = s })
	reader := &connectionReader{err: &gitsync.Error{Code: "git_auth_failed"}}
	server.gitReader = reader
	if err := st.SaveGitSource(context.Background(), domain.GitSource{ID: "rate-test", OwnerID: "owner", Name: "source", RemoteURL: "https://github.com/team/repo.git", RemoteKey: "https://github.com/team/repo"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 11; i++ {
		method, path, body := "POST", "/api/v1/git-sources/test", `{"remote_url":"https://github.com/team/repo.git","credential_username":"user","credential_token":"fake-pat"}`
		if i%2 == 1 {
			method, path, body = "GET", "/api/v1/git-sources/rate-test/branches", ""
		}
		w := gitRequest(t, h, "owner", method, path, body)
		want := 502
		if i == 10 {
			want = 429
		}
		if w.Code != want || strings.Contains(w.Body.String(), "fake-pat") {
			t.Fatalf("failure: %d %s", w.Code, w.Body.String())
		}
	}
	if len(reader.remotes) != 10 {
		t.Fatal("rate limit did not bound remote calls")
	}
}
