package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func TestRepositoryRetrievalRequiresPersonalToken(t *testing.T) {
	h := testServer(t)
	r := httptest.NewRequest(http.MethodPost, "/agents/codebase-retrieval", strings.NewReader(`{"repository_id":"repo_private","information_request":"authentication"}`))
	r.Header.Set("Authorization", "Bearer ace-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "personal_token_required") {
		t.Fatalf("shared token must not mount a repository: %d %s", w.Code, w.Body.String())
	}
}

func gitHTTPFixture(t *testing.T, enabled bool, options ...ServerOption) (http.Handler, *store.Memory, *indexer.Service) {
	t.Helper()
	st := store.NewMemory()
	ctx := context.Background()
	for _, id := range []string{"owner", "other", "admin"} {
		role := domain.RoleUser
		if id == "admin" {
			role = domain.RoleAdmin
		}
		if err := st.CreateUser(ctx, domain.User{ID: id, Username: id, Role: role, ACETokenHash: hashToken(id + "-token")}); err != nil {
			t.Fatal(err)
		}
		if err := st.CreateSession(ctx, domain.Session{UserID: id, TokenHash: auth.TokenHash(id + "-session"), CSRFToken: "csrf", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	b := events.New()
	idx := indexer.New(st, b, indexer.ModelDefaults{})
	h := New(config.Config{ACEToken: "shared-token", SessionTTL: time.Hour, GitEnabled: enabled}, st, auth.New(st, time.Hour), idx, b, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), options...)
	return h, st, idx
}

func gitRequest(t *testing.T, h http.Handler, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if strings.HasPrefix(path, "/api/") {
		r.AddCookie(&http.Cookie{Name: "bce_session", Value: user + "-session"})
		r.Header.Set("X-CSRF-Token", "csrf")
	} else {
		r.Header.Set("Authorization", "Bearer "+user+"-token")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestRepositoryJobPagination(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, true)
	ctx := context.Background()
	stamp := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	for i := 0; i < 123; i++ {
		if err := st.CreateJob(ctx, domain.IndexJob{ID: fmt.Sprintf("history-%03d", i), RepositoryID: repo.ID, OwnerID: "owner", Status: domain.JobCompleted, CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/v1/repositories/" + repo.ID + "/sync-jobs"
	type page struct {
		Jobs       []domain.IndexJob `json:"jobs"`
		NextCursor string            `json:"next_cursor"`
	}
	read := func(query string) page {
		t.Helper()
		w := gitRequest(t, h, "owner", "GET", path+query, "")
		if w.Code != 200 {
			t.Fatalf("page: %d %s", w.Code, w.Body.String())
		}
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := read("")
	if len(first.Jobs) != 20 || first.NextCursor == "" {
		t.Fatalf("expected default bounded page and cursor, got %+v", first)
	}
	if err := st.CreateJob(ctx, domain.IndexJob{ID: "new-during-pagination", RepositoryID: repo.ID, OwnerID: "owner", Status: domain.JobCompleted, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	p := first
	for {
		for _, j := range p.Jobs {
			if seen[j.ID] || j.ID == "new-during-pagination" {
				t.Fatalf("page drift: %s", j.ID)
			}
			seen[j.ID] = true
		}
		if p.NextCursor == "" {
			break
		}
		p = read("?limit=20&cursor=" + p.NextCursor)
	}
	if len(seen) != 124 {
		t.Fatalf("lost old jobs: %d", len(seen))
	}
	if len(read("?limit=100").Jobs) != 100 {
		t.Fatal("explicit page size ignored")
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=no", "?cursor=bad", "?cursor="} {
		w := gitRequest(t, h, "owner", "GET", path+query, "")
		if w.Code != 400 {
			t.Fatalf("invalid query %s: %d", query, w.Code)
		}
	}
	w := gitRequest(t, h, "other", "GET", path+"?cursor="+first.NextCursor, "")
	if w.Code != 403 {
		t.Fatalf("history must remain private: %d", w.Code)
	}
	other, _, _, err := st.ImportGitRepository(ctx, "source", "owner", "other", "other", 0)
	if err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "GET", "/api/v1/repositories/"+other.ID+"/sync-jobs?cursor="+first.NextCursor, "")
	if w.Code != 400 {
		t.Fatalf("cursor must be scoped to its repository: %d", w.Code)
	}
}

func TestMCPCheckpointHTTPAccessWithoutUpload(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	ctx := context.Background()
	names, err := idx.UploadBlobs(ctx, []indexer.FileInput{{Path: "auth.go", Content: "package auth\nfunc Authenticate() bool { return true }"}})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, _, err := idx.ResolveCheckpoint(ctx, "", names, nil)
	if err != nil {
		t.Fatal(err)
	}
	idx.ArchiveACEProject(ctx, "owner", checkpoint, indexer.WorkspaceMeta{Name: "local-project", Git: true, Branch: "feature/auth", Worktree: true}, 1, 0)
	request := `{"blobs":{"checkpoint_id":"` + checkpoint + `"},"information_request":"Authenticate","max_output_length":0,"project_name":"local-project","git":{"branch":"feature/auth","worktree":true}}`
	w := gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", request)
	if w.Code != 200 || !strings.Contains(w.Body.String(), checkpoint) {
		t.Fatalf("MCP checkpoint HTTP access: %d %s", w.Code, w.Body.String())
	}
	refs, err := st.ACEProjectRefs(ctx, "owner")
	if err != nil || len(refs) != 1 || refs[0].Name != "local-project" || refs[0].Branch != "feature/auth" || !refs[0].Worktree || refs[0].SnapshotID != checkpoint {
		t.Fatalf("workspace identity changed: %+v %v", refs, err)
	}
	w = gitRequest(t, h, "other", "POST", "/agents/codebase-retrieval", request)
	if w.Code != 410 {
		t.Fatalf("foreign checkpoint HTTP access: %d", w.Code)
	}
}

func seedGitHTTP(t *testing.T, st *store.Memory, idx *indexer.Service, published bool) (domain.Repository, domain.IndexJob, domain.Snapshot) {
	t.Helper()
	ctx := context.Background()
	if err := st.SaveGitSource(ctx, domain.GitSource{ID: "source", OwnerID: "owner", Name: "project", RemoteURL: "https://github.com/team/project.git", RemoteKey: "https://github.com/team/project", CredentialUsername: "oauth2", CredentialToken: "test-secret"}); err != nil {
		t.Fatal(err)
	}
	repo, job, _, err := st.ImportGitRepository(ctx, "source", "owner", "main", "project", 900)
	if err != nil {
		t.Fatal(err)
	}
	if !published {
		return repo, job, domain.Snapshot{}
	}
	job, err = st.ClaimGitJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	file := indexer.FileInput{Path: "auth.go", Content: "package auth\nfunc Authenticate() bool { return true }"}
	names, err := idx.UploadBlobs(ctx, []indexer.FileInput{file})
	if err != nil {
		t.Fatal(err)
	}
	snap := domain.Snapshot{ID: "snap_http", RepositoryID: repo.ID, BlobNames: names, SourceRevision: strings.Repeat("a", 40), IndexProfile: "test-profile", CreatedAt: time.Now()}
	if err = st.PrepareGitSnapshot(ctx, job.ID, snap, map[string]int64{names[0]: store.EstimatedStoredSize(int64(len(file.Content)))}, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	if err = st.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: file.Path, BlobName: names[0], Content: file.Content}}); err != nil {
		t.Fatal(err)
	}
	repo, _ = st.RepositoryByID(ctx, repo.ID)
	snap, _ = st.SnapshotByID(ctx, snap.ID)
	return repo, job, snap
}

func TestGitAgentPublishedSnapshotIsReadOnly(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, snap := seedGitHTTP(t, st, idx, true)
	for _, user := range []string{"other", "admin"} {
		w := gitRequest(t, h, user, "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","information_request":"Authenticate"}`)
		if w.Code != 404 {
			t.Fatalf("%s must be owner: %d %s", user, w.Code, w.Body.String())
		}
	}
	w := gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","information_request":"Authenticate","max_output_length":0}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "auth.go") || !strings.Contains(w.Body.String(), snap.SourceRevision) || strings.Contains(w.Body.String(), "checkpoint_id") {
		t.Fatalf("repository result: %d %s", w.Code, w.Body.String())
	}
	if cp, _ := st.UserCheckpoint(context.Background(), "owner"); cp != "" {
		t.Fatalf("mutated checkpoint %s", cp)
	}
	refs, _ := st.ACEProjectRefs(context.Background(), "owner")
	if len(refs) != 0 {
		t.Fatalf("archived Git as MCP: %+v", refs)
	}
	u, _ := st.QuotaUsageToday(context.Background(), "owner")
	if u["retrieval"] != 1 {
		t.Fatalf("usage %+v", u)
	}
}

func TestGitAgentNotReadyDisableAndConflicts(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, false)
	for _, tc := range []struct {
		extra  string
		status int
		code   string
	}{
		{"", 409, "repository_not_ready"}, {`,"disable_codebase_retrieval":true`, 200, ""},
		{`,"project_name":"project"`, 400, "invalid_retrieval_target"}, {`,"git":{"branch":"main"}`, 400, "invalid_retrieval_target"},
		{`,"enable_commit_retrieval":true`, 400, "unsupported_option"},
	} {
		w := gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","information_request":"auth"`+tc.extra+`}`)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("%s: %d %s", tc.extra, w.Code, w.Body.String())
		}
	}
	u, _ := st.QuotaUsageToday(context.Background(), "owner")
	if u["retrieval"] != 0 {
		t.Fatalf("disabled counted: %+v", u)
	}
}

func TestGitSnapshotInspectAndLegacyCheckpointIsolation(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, snap := seedGitHTTP(t, st, idx, true)
	for _, user := range []string{"owner", "other", "admin"} {
		w := gitRequest(t, h, user, "POST", "/api/v1/search/inspect", `{"snapshot_id":"`+snap.ID+`","query":"Authenticate","max_output_length":0}`)
		want := 404
		if user == "owner" {
			want = 200
		}
		if w.Code != want {
			t.Fatalf("inspect %s: %d %s", user, w.Code, w.Body.String())
		}
	}
	for _, user := range []string{"owner", "shared"} {
		w := gitRequest(t, h, user, "POST", "/agents/codebase-retrieval", `{"information_request":"auth","blobs":{"checkpoint_id":"`+snap.ID+`"}}`)
		if w.Code != 410 {
			t.Fatalf("Git checkpoint %s: %d %s", user, w.Code, w.Body.String())
		}
	}
	if err := st.DeleteGitRepository(context.Background(), repo.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	w := gitRequest(t, h, "owner", "POST", "/api/v1/search/inspect", `{"snapshot_id":"`+snap.ID+`","query":"auth"}`)
	if w.Code != 404 {
		t.Fatalf("deleted snapshot: %d %s", w.Code, w.Body.String())
	}
}

func TestGitSourceCRUDImportAndManagedRoutes(t *testing.T) {
	h, st, _ := gitHTTPFixture(t, true)
	w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources", `{"name":"project","remote_url":"https://github.com/team/project.git","credential_username":"oauth2","credential_token":"test-secret"}`)
	if w.Code != 201 || strings.Contains(w.Body.String(), "test-secret") || !strings.Contains(w.Body.String(), `"credential_configured":true`) {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var src struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &src); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/git-sources/" + src.ID
	for _, patch := range []string{`{"name":"renamed"}`, `{"credential_token":null}`} {
		w = gitRequest(t, h, "owner", "PATCH", base, patch)
		if w.Code != 200 {
			t.Fatalf("patch %d %s", w.Code, w.Body.String())
		}
	}
	source, _ := st.GitSourceByID(context.Background(), src.ID)
	if source.CredentialToken != "" {
		t.Fatal("null did not clear token")
	}
	w = gitRequest(t, h, "owner", "PATCH", base, `{"remote_url":"https://github.com/team/other"}`)
	if w.Code != 400 {
		t.Fatalf("immutable URL %d", w.Code)
	}
	w = gitRequest(t, h, "other", "GET", base, "")
	if w.Code != 404 {
		t.Fatalf("source owner %d", w.Code)
	}
	w = gitRequest(t, h, "owner", "POST", base+"/repositories", `{"branch":"main","name":"project","interval_seconds":900}`)
	if w.Code != 201 {
		t.Fatalf("import %d %s", w.Code, w.Body.String())
	}
	var imported struct {
		RepositoryID string `json:"repository_id"`
		JobID        string `json:"job_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &imported)
	w = gitRequest(t, h, "owner", "POST", base+"/repositories", `{"branch":"main","name":"different","interval_seconds":0}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"existing":true`) {
		t.Fatalf("duplicate %d %s", w.Code, w.Body.String())
	}
	repoBase := "/api/v1/repositories/" + imported.RepositoryID
	for _, route := range []string{"/sync", "/pause"} {
		w = gitRequest(t, h, "owner", "POST", repoBase+route, `{}`)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "managed_repository") {
			t.Fatalf("managed %s %d %s", route, w.Code, w.Body.String())
		}
	}
	w = gitRequest(t, h, "owner", "POST", repoBase+"/git-sync", "")
	if w.Code != 202 || !strings.Contains(w.Body.String(), imported.JobID) {
		t.Fatalf("sync dedup %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "DELETE", base, "")
	if w.Code != 409 || !strings.Contains(w.Body.String(), "git_source_in_use") {
		t.Fatalf("source in use %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "DELETE", repoBase, "")
	if w.Code != 204 {
		t.Fatalf("delete repo %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "DELETE", base, "")
	if w.Code != 204 {
		t.Fatalf("delete source %d %s", w.Code, w.Body.String())
	}
}

func TestGitMixedProjectsOptInAndDisabledReads(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, false)
	repo, _, snap := seedGitHTTP(t, st, idx, true)
	if err := st.SaveACEProject(context.Background(), "owner", domain.ACEProjectRef{Name: "project", Branch: "main", SnapshotID: "mcp_snap"}); err != nil {
		t.Fatal(err)
	}
	w := gitRequest(t, h, "owner", "GET", "/api/v1/me/ace-projects", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), repo.ID) || strings.Contains(w.Body.String(), "project_key") {
		t.Fatalf("legacy shape %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "GET", "/api/v1/me/ace-projects?include_git=true", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "git:"+repo.ID) || !strings.Contains(w.Body.String(), `"source":"mcp"`) || !strings.Contains(w.Body.String(), snap.ID) {
		t.Fatalf("mixed %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "POST", "/api/v1/repositories/"+repo.ID+"/git-sync", `{}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "git_disabled") {
		t.Fatalf("disabled %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","information_request":"Authenticate"}`)
	if w.Code != 200 {
		t.Fatalf("disabled read %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "GET", "/api/v1/repositories/"+repo.ID+"/graph", "")
	if w.Code != 200 {
		t.Fatalf("graph %d %s", w.Code, w.Body.String())
	}
}

func TestGitJobCancelRetryAndRepositoryHistory(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, job, _ := seedGitHTTP(t, st, idx, false)
	// Flood a different repository's history beyond the old global 100-row cutoff.
	for i := 0; i < 110; i++ {
		if err := st.CreateJob(context.Background(), domain.IndexJob{ID: fmt.Sprintf("noise_%d", i), RepositoryID: "other_repo", OwnerID: "owner", CreatedAt: time.Now().Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	w := gitRequest(t, h, "owner", "GET", "/api/v1/repositories/"+repo.ID+"/sync-jobs", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), job.ID) {
		t.Fatalf("repo history %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "admin", "POST", "/api/v1/admin/index-jobs/"+job.ID+"/cancel", `{}`)
	if w.Code != 200 {
		t.Fatalf("cancel %d %s", w.Code, w.Body.String())
	}
	sync, _ := st.GitRepositorySyncByID(context.Background(), repo.ID)
	if sync.ActiveJobID != "" {
		t.Fatalf("cancel left active %s", sync.ActiveJobID)
	}
	w = gitRequest(t, h, "admin", "POST", "/api/v1/admin/index-jobs/"+job.ID+"/retry", `{}`)
	if w.Code != 202 {
		t.Fatalf("retry %d %s", w.Code, w.Body.String())
	}
	sync, _ = st.GitRepositorySyncByID(context.Background(), repo.ID)
	retried, _ := st.JobByID(context.Background(), sync.ActiveJobID)
	if retried.GitMetadata == nil || retried.GitMetadata.Trigger != "retry" || retried.Status != domain.JobQueued {
		t.Fatalf("retry did not enqueue Git %+v", retried)
	}
}

func TestGitAtomicUploadCountsOnceAndDisabledUser(t *testing.T) {
	h, st, _ := gitHTTPFixture(t, true)
	w := gitRequest(t, h, "owner", "POST", "/batch-upload", `{"blobs":[{"path":"test.go","content":"package test"}]}`)
	if w.Code != 200 {
		t.Fatalf("upload %d %s", w.Code, w.Body.String())
	}
	u, _ := st.QuotaUsageToday(context.Background(), "owner")
	if u["upload"] != 1 || u["upload_bytes"] != store.EstimatedStoredSize(int64(len("package test"))) {
		t.Fatalf("duplicate quota %+v", u)
	}
	user, _ := st.UserByID(context.Background(), "owner")
	user.Disabled = true
	if err := st.UpdateUser(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"anything","disable_codebase_retrieval":true}`)
	if w.Code != 401 {
		t.Fatalf("disabled ACE %d", w.Code)
	}
	w = gitRequest(t, h, "owner", "GET", "/api/v1/git-sources", "")
	if w.Code != 401 {
		t.Fatalf("disabled session %d", w.Code)
	}
}

func TestGitOverviewAndAdminTotalsIncludeManagedProjects(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	_, _, _ = seedGitHTTP(t, st, idx, true)
	w := gitRequest(t, h, "owner", "GET", "/api/v1/overview", "")
	var overview domain.Overview
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || overview.Repositories != 1 || overview.Files != 1 || overview.Chunks == 0 {
		t.Fatalf("overview %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "admin", "GET", "/api/v1/admin/users", "")
	var response struct {
		Users []struct {
			ID           string `json:"id"`
			Repositories int    `json:"repositories"`
			StorageBytes int64  `json:"storage_bytes"`
		} `json:"users"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	for _, u := range response.Users {
		if u.ID == "owner" && (u.Repositories != 1 || u.StorageBytes <= 0) {
			t.Fatalf("owner totals %+v", u)
		}
	}
}

func TestGitSyncSettingsAcceptConsolePausedField(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, false)
	w := gitRequest(t, h, "owner", "PATCH", "/api/v1/repositories/"+repo.ID+"/git-sync", `{"name":"renamed","interval_seconds":300,"paused":true}`)
	if w.Code != 200 {
		t.Fatalf("console settings %d %s", w.Code, w.Body.String())
	}
	sync, _ := st.GitRepositorySyncByID(context.Background(), repo.ID)
	if !sync.AutoSyncPaused || sync.IntervalSeconds != 300 {
		t.Fatalf("settings %+v", sync)
	}
	w = gitRequest(t, h, "owner", "PATCH", "/api/v1/repositories/"+repo.ID+"/git-sync", `{"paused":true,"auto_sync_paused":false}`)
	if w.Code != 400 {
		t.Fatalf("ambiguous pause %d", w.Code)
	}
}

func TestGitAgentRejectsNonStringCheckpoint(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, false)
	for _, cp := range []string{`123`, `{}`, `[]`, `false`} {
		w := gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","blobs":{"checkpoint_id":`+cp+`}}`)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_retrieval_target") {
			t.Fatalf("checkpoint %s: %d %s", cp, w.Code, w.Body.String())
		}
	}
}

func TestGitAdminCannotReadDisabledOwnersSnapshot(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, true)
	u, _ := st.UserByID(context.Background(), "owner")
	u.Disabled = true
	_ = st.UpdateUser(context.Background(), u)
	// A store may reject content authorization for a disabled owner while its
	// administrative metadata remains readable (as PostgreSQL does).
	observed := &observingGitHTTPStore{Memory: st}
	b := events.New()
	h = New(config.Config{ACEToken: "shared-token", GitEnabled: true}, observed, auth.New(observed, time.Hour), indexer.New(observed, b, indexer.ModelDefaults{}), b, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for _, path := range []string{"/api/v1/admin/ace-projects?include_git=true", "/api/v1/admin/overview", "/api/v1/admin/users"} {
		w := gitRequest(t, h, "admin", "GET", path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "repositories") && !strings.Contains(w.Body.String(), repo.ID) {
			t.Fatalf("disabled owner metadata %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	w := gitRequest(t, h, "admin", "GET", "/api/v1/repositories/"+repo.ID+"/graph", "")
	if w.Code != 403 {
		t.Fatalf("disabled owner's graph %d %s", w.Code, w.Body.String())
	}
	// Administrative removal remains possible for a disabled account.
	w = gitRequest(t, h, "admin", "DELETE", "/api/v1/repositories/"+repo.ID, "")
	if w.Code != 204 {
		t.Fatalf("admin delete %d %s", w.Code, w.Body.String())
	}
}

func TestGitCandidateAndRetainedSnapshotAuthorization(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, old := seedGitHTTP(t, st, idx, true)
	ctx := context.Background()
	job, err := st.EnqueueGitSync(ctx, repo.ID, "owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	job, err = st.ClaimGitJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	file := indexer.FileInput{Path: "new.go", Content: "package next\nfunc NewVersion() {}"}
	names, err := idx.UploadBlobs(ctx, []indexer.FileInput{file})
	if err != nil {
		t.Fatal(err)
	}
	next := domain.Snapshot{ID: "snap_next", RepositoryID: repo.ID, SourceRevision: strings.Repeat("b", 40), IndexProfile: "test-profile", BlobNames: names}
	if err := st.PrepareGitSnapshot(ctx, job.ID, next, map[string]int64{names[0]: store.EstimatedStoredSize(int64(len(file.Content)))}, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	w := gitRequest(t, h, "owner", "POST", "/api/v1/search/inspect", `{"snapshot_id":"snap_next","query":"NewVersion"}`)
	if w.Code != 404 {
		t.Fatalf("unpublished candidate %d %s", w.Code, w.Body.String())
	}
	if err := st.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: file.Path, BlobName: names[0], Content: file.Content}}); err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "POST", "/api/v1/search/inspect", `{"snapshot_id":"`+old.ID+`","repository_id":"ignored","query":"Authenticate"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "auth.go") || strings.Contains(w.Body.String(), "new.go") {
		t.Fatalf("retained snapshot not fixed %d %s", w.Code, w.Body.String())
	}
	old, _ = st.SnapshotByID(ctx, old.ID)
	old.RetiredAt = time.Now().Add(-25 * time.Hour)
	if err := st.CreateSnapshot(ctx, old); err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "POST", "/api/v1/search/inspect", `{"snapshot_id":"`+old.ID+`","query":"Authenticate"}`)
	if w.Code != 404 {
		t.Fatalf("expired snapshot %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","information_request":"NewVersion"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), strings.Repeat("b", 40)) || strings.Contains(w.Body.String(), "auth.go") {
		t.Fatalf("Agent must follow new release %d %s", w.Code, w.Body.String())
	}
}

type observingGitHTTPStore struct {
	*store.Memory
	repoReads       int
	resolveReads    int
	resolveDeadline time.Time
	contentDeadline time.Time
}

func (s *observingGitHTTPStore) RepositoryByID(ctx context.Context, id string) (domain.Repository, error) {
	s.repoReads++
	return s.Memory.RepositoryByID(ctx, id)
}
func (s *observingGitHTTPStore) ResolveGitSnapshot(ctx context.Context, owner, id string) (domain.Snapshot, error) {
	s.resolveReads++
	s.resolveDeadline, _ = ctx.Deadline()
	user, err := s.Memory.UserByID(ctx, owner)
	if err != nil {
		return domain.Snapshot{}, err
	}
	if user.Disabled {
		return domain.Snapshot{}, store.ErrDisabled
	}
	return s.Memory.ResolveGitSnapshot(ctx, owner, id)
}
func (s *observingGitHTTPStore) BlobsByNames(ctx context.Context, names []string) ([]domain.Blob, error) {
	s.contentDeadline, _ = ctx.Deadline()
	return s.Memory.BlobsByNames(ctx, names)
}

func TestGitEvalResolvesOnceAndBoundsWholeOperation(t *testing.T) {
	_, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, true)
	ctx := context.Background()
	for _, id := range []string{"one", "two"} {
		if err := st.CreateEvalCase(ctx, domain.EvalCase{ID: id, RepositoryID: repo.ID, Query: "Authenticate", ExpectedPaths: []string{"auth.go"}}); err != nil {
			t.Fatal(err)
		}
	}
	observed := &observingGitHTTPStore{Memory: st}
	b := events.New()
	service := indexer.New(observed, b, indexer.ModelDefaults{})
	h := New(config.Config{ACEToken: "shared-token", GitEnabled: true}, observed, auth.New(observed, time.Hour), service, b, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	started := time.Now()
	w := gitRequest(t, h, "owner", "POST", "/api/v1/repositories/"+repo.ID+"/eval-run", `{}`)
	if w.Code != 200 || observed.repoReads != 1 || observed.resolveReads != 1 {
		t.Fatalf("eval target: %d repos=%d resolves=%d %s", w.Code, observed.repoReads, observed.resolveReads, w.Body.String())
	}
	if observed.resolveDeadline.Before(started) || observed.resolveDeadline.After(started.Add(5*time.Minute+time.Second)) || observed.contentDeadline != observed.resolveDeadline {
		t.Fatalf("eval deadlines resolve=%s content=%s", observed.resolveDeadline, observed.contentDeadline)
	}
	observed.repoReads = 0
	observed.resolveReads = 0
	started = time.Now()
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+repo.ID+`","information_request":"Authenticate"}`)
	if w.Code != 200 || observed.resolveDeadline.After(started.Add(2*time.Minute+time.Second)) || observed.resolveDeadline != observed.contentDeadline {
		t.Fatalf("Agent deadlines %d resolve=%s content=%s", w.Code, observed.resolveDeadline, observed.contentDeadline)
	}
}

type branchReaderFixture struct {
	calls  int
	remote gitsync.Remote
}

func (f *branchReaderFixture) Branches(ctx context.Context, remote gitsync.Remote) (gitsync.BranchList, error) {
	f.calls++
	f.remote = remote
	return gitsync.BranchList{Branches: []string{"main", "feature/work"}, DefaultBranch: "main"}, nil
}
func TestGitBranchesOwnerGuardAndDisabledNetwork(t *testing.T) {
	_, st, idx := gitHTTPFixture(t, true)
	_, _, _ = seedGitHTTP(t, st, idx, false)
	fake := &branchReaderFixture{}
	s := &Server{store: st, config: config.Config{GitEnabled: true}, gitReader: fake, rpmCounts: map[string]int{}}
	for _, tc := range []struct {
		user    string
		enabled bool
		want    int
		calls   int
	}{{"other", true, 404, 0}, {"owner", false, 503, 0}, {"owner", true, 200, 1}} {
		s.config.GitEnabled = tc.enabled
		r := httptest.NewRequest("GET", "/api/v1/git-sources/source/branches", nil)
		r.SetPathValue("id", "source")
		r = r.WithContext(context.WithValue(r.Context(), userKey, domain.User{ID: tc.user}))
		w := httptest.NewRecorder()
		s.gitBranches(w, r)
		if w.Code != tc.want || fake.calls != tc.calls {
			t.Fatalf("branches %s enabled=%t: %d calls=%d %s", tc.user, tc.enabled, w.Code, fake.calls, w.Body.String())
		}
		if w.Code == 200 && (!strings.Contains(w.Body.String(), "feature/work") || strings.Contains(w.Body.String(), "test-secret") || fake.remote.Token != "test-secret") {
			t.Fatalf("branches remote/result %+v %s", fake.remote, w.Body.String())
		}
	}
}

func TestGitDeleteRefundsAllowanceOnce(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, _, _ := seedGitHTTP(t, st, idx, true)
	if err := st.AddQuotaUsage(context.Background(), "owner", "upload_bytes", 1000); err != nil {
		t.Fatal(err)
	}
	w := gitRequest(t, h, "owner", "DELETE", "/api/v1/repositories/"+repo.ID, "")
	if w.Code != 204 {
		t.Fatalf("delete %d %s", w.Code, w.Body.String())
	}
	usage, _ := st.QuotaUsageToday(context.Background(), "owner")
	if usage["upload_bytes"] != 1000 {
		t.Fatalf("allowance refunded twice: %+v", usage)
	}
}

func TestGitPublicJobsOmitIngestAccountingWithoutMutatingStore(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	repo, job, _ := seedGitHTTP(t, st, idx, false)
	ctx := context.Background()
	job, err := st.ClaimGitJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PrepareGitSnapshot(ctx, job.ID, domain.Snapshot{ID: "candidate_metadata", RepositoryID: repo.ID, SourceRevision: strings.Repeat("c", 40), IndexProfile: "test", BlobNames: []string{"private_accounting_hash"}}, map[string]int64{"private_accounting_hash": 42}, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ user, method, path, body string }{
		{"owner", "GET", "/api/v1/repositories/" + repo.ID + "/sync-jobs", ""},
		{"owner", "GET", "/api/v1/activity", ""},
		{"admin", "GET", "/api/v1/admin/index-jobs", ""},
		{"owner", "POST", "/api/v1/repositories/" + repo.ID + "/git-sync", `{}`},
	} {
		w := gitRequest(t, h, tc.user, tc.method, tc.path, tc.body)
		if w.Code >= 300 || strings.Contains(w.Body.String(), "ingest_sizes") || strings.Contains(w.Body.String(), "private_accounting_hash") || !strings.Contains(w.Body.String(), `"trigger":"manual"`) {
			t.Fatalf("public job %s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	stored, err := st.JobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GitMetadata.IngestSizes["private_accounting_hash"] != 42 {
		t.Fatalf("public sanitizing mutated accounting %+v", stored.GitMetadata)
	}
}

func TestGitOperationErrorsRemainActionable(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("index_inconsistent: %w", store.ErrNotFound), 500, "index_inconsistent"},
		{&gitsync.Error{Code: "git_temp_unavailable"}, 503, "git_unavailable"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		s.gitError(w, r, tc.err)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("%v: %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}

type cancelOnFlushRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *cancelOnFlushRecorder) Flush() { w.ResponseRecorder.Flush(); w.cancel() }

func TestGitAdminEventsOmitIngestAccounting(t *testing.T) {
	b := events.New()
	s := &Server{events: b}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, userKey, domain.User{Role: domain.RoleAdmin})
	w := &cancelOnFlushRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
	done := make(chan struct{})
	go func() {
		s.eventStream(w, httptest.NewRequest("GET", "/api/v1/events", nil).WithContext(ctx))
		close(done)
	}()
	job := domain.IndexJob{ID: "event-job", GitMetadata: &domain.GitJobMetadata{Trigger: "manual", IngestSizes: map[string]int64{"accounting_hash": 42}}}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			if strings.Contains(w.Body.String(), "ingest_sizes") || !strings.Contains(w.Body.String(), `"trigger":"manual"`) {
				t.Fatalf("event payload %s", w.Body.String())
			}
			if job.GitMetadata.IngestSizes["accounting_hash"] != 42 {
				t.Fatal("event presentation mutated job")
			}
			return
		case <-tick.C:
			b.Publish("index.progress", job)
		}
	}
}

func personalGitTestHandler(t *testing.T) (http.Handler, *store.Memory) {
	t.Helper()
	st := store.NewMemory()
	now := time.Now()
	u := domain.User{ID: "git_owner", Username: "owner", Role: domain.RoleUser, ACETokenHash: hashToken("personal-token"), CreatedAt: now, LastActiveAt: now}
	if err := st.CreateUser(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	broker := events.New()
	h := New(config.Config{ACEToken: "shared-token", SessionTTL: time.Hour}, st, auth.New(st, time.Hour), indexer.New(st, broker, indexer.ModelDefaults{}), broker, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	return h, st
}

func TestRepositoryRetrievalDoesNotFallBackToCheckpoint(t *testing.T) {
	h, st := personalGitTestHandler(t)
	r := httptest.NewRequest(http.MethodPost, "/agents/codebase-retrieval", strings.NewReader(`{"repository_id":"repo_missing","information_request":"authentication"}`))
	r.Header.Set("Authorization", "Bearer personal-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown repository: %d %s", w.Code, w.Body.String())
	}
	if cp, err := st.UserCheckpoint(context.Background(), "git_owner"); err == nil || cp != "" {
		t.Fatalf("repository query mutated workspace checkpoint: %q %v", cp, err)
	}
}

func TestRepositoryRetrievalRejectsMixedTargets(t *testing.T) {
	h, _ := personalGitTestHandler(t)
	for _, blobs := range []string{`{"checkpoint_id":"ckpt_local"}`, `{"added_blobs":["blob"]}`, `{"deleted_blobs":["blob"]}`} {
		r := httptest.NewRequest(http.MethodPost, "/agents/codebase-retrieval", strings.NewReader(`{"repository_id":"repo_private","information_request":"authentication","blobs":`+blobs+`}`))
		r.Header.Set("Authorization", "Bearer personal-token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_retrieval_target") {
			t.Fatalf("mixed targets accepted: %d %s", w.Code, w.Body.String())
		}
	}
}
