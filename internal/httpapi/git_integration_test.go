package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
)

// Only the remote Git boundary is substituted: authentication, routing,
// persistent jobs, index preparation, publication and retrieval are real.
type integrationGitRemote struct{}

func (integrationGitRemote) Fetch(context.Context, gitsync.Remote, string) (gitsync.Checkout, error) {
	return gitsync.Checkout{Commit: strings.Repeat("b", 40), Files: []gitsync.File{{Path: "save.go", Content: "package page\nfunc SavePageConfiguration() error { return nil }\n"}}}, nil
}

func TestGitHTTPImportRunnerAndSourceFreeAgentRetrieval(t *testing.T) {
	h, st, idx := gitHTTPFixture(t, true)
	w := gitRequest(t, h, "owner", "POST", "/api/v1/git-sources", `{"name":"pages","remote_url":"https://github.com/example/pages.git"}`)
	if w.Code != 201 {
		t.Fatalf("source creation: %d %s", w.Code, w.Body.String())
	}
	var src struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &src); err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "POST", "/api/v1/git-sources/"+src.ID+"/repositories", `{"branch":"main","name":"pages","interval_seconds":900}`)
	if w.Code != 201 {
		t.Fatalf("branch import: %d %s", w.Code, w.Body.String())
	}
	var imported struct {
		RepositoryID string `json:"repository_id"`
		JobID        string `json:"job_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+imported.RepositoryID+`","information_request":"SavePageConfiguration"}`)
	if w.Code != 409 {
		t.Fatalf("unpublished project searchable: %d %s", w.Code, w.Body.String())
	}
	runner := gitsync.NewService(st, idx, integrationGitRemote{}, gitsync.Options{})
	runner.ProcessJob(context.Background(), imported.JobID)
	job, _ := st.JobByID(context.Background(), imported.JobID)
	if job.Status != domain.JobCompleted {
		t.Fatalf("runner failed: %+v", job)
	}
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+imported.RepositoryID+`","information_request":"SavePageConfiguration","max_output_length":0}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "SavePageConfiguration") || strings.Contains(w.Body.String(), "checkpoint_id") {
		t.Fatalf("source-free retrieval: %d %s", w.Code, w.Body.String())
	}
	var response struct {
		SnapshotID string `json:"snapshot_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	w = gitRequest(t, h, "owner", "POST", "/api/v1/search/inspect", `{"snapshot_id":"`+response.SnapshotID+`","query":"SavePageConfiguration","max_output_length":0}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "SavePageConfiguration") {
		t.Fatalf("snapshot inspect: %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "DELETE", "/api/v1/repositories/"+imported.RepositoryID, "")
	if w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	w = gitRequest(t, h, "owner", "POST", "/agents/codebase-retrieval", `{"repository_id":"`+imported.RepositoryID+`","information_request":"SavePageConfiguration"}`)
	if w.Code != 404 {
		t.Fatalf("deleted project remains readable: %d %s", w.Code, w.Body.String())
	}
}
