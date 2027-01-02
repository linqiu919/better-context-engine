package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

// agentClient sends token-authenticated requests the way bce-tool does.
func agentClient(t *testing.T, s *Server, token string) func(path string, body any) (int, map[string]any) {
	return func(path string, body any) (int, map[string]any) {
		t.Helper()
		payload, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
}

func TestDeleteBranchIndex(t *testing.T) {
	s, st := consoleServer(t, config.Config{}, "ann", "bob")
	s.indexer = indexer.New(st, events.New(), indexer.ModelDefaults{})
	personal := func(user string) string {
		status, body := consoleClient(t, s, user)("POST", "/api/v1/me/ace-token", nil)
		if status != 200 {
			t.Fatalf("token: %d %v", status, body)
		}
		return body["token"].(string)
	}
	ann, bob := agentClient(t, s, personal("ann")), agentClient(t, s, personal("bob"))
	search := func(do func(string, any) (int, map[string]any), name, branch string, blobs any) string {
		t.Helper()
		status, body := do("/agents/codebase-retrieval", map[string]any{
			"information_request": "login", "blobs": map[string]any{"added_blobs": blobs, "deleted_blobs": []string{}},
			"project_name": name, "git": map[string]any{"branch": branch, "worktree": false},
		})
		if status != 200 {
			t.Fatalf("search %s (%s): %d %v", name, branch, status, body)
		}
		text, _ := body["formatted_retrieval"].(string)
		return text
	}
	index := func(do func(string, any) (int, map[string]any), name, branch string) any {
		t.Helper()
		status, body := do("/batch-upload", map[string]any{"blobs": []map[string]string{
			{"path": "auth.go", "content": "package auth\nfunc Login() {}"},
			{"path": "extra.go", "content": "package auth\n// " + name + " " + branch},
		}})
		if status != 200 {
			t.Fatalf("upload: %d %v", status, body)
		}
		search(do, name, branch, body["blob_names"])
		return body["blob_names"]
	}
	branches := func(user, name string) []string {
		t.Helper()
		refs, err := st.BCEProjectRefs(t.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, ref := range refs {
			if ref.Name == name {
				out = append(out, ref.Branch)
			}
		}
		return out
	}
	want := func(what string, got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}
	del := func(name, branch string) (int, map[string]any) {
		t.Helper()
		return ann("/branches/delete", map[string]any{"name": name, "branch": branch})
	}

	mainBlobs := index(ann, "app", "main")
	for _, b := range []string{"feat/x", "feat/y"} {
		index(ann, "app", b)
	}
	index(ann, "solo", "feat/x")
	index(bob, "app", "feat/x")
	index(bob, "app", "main")

	// Refusals leave everything in place.
	for _, b := range []string{"main", "Dev", "test", "release/1.2", "HEAD"} {
		status, body := del("app", b)
		if status != 403 || body["code"] != errBranchProtected {
			t.Fatalf("protected %s: %d %v", b, status, body)
		}
	}
	if status, body := del("solo", "feat/x"); status != 403 || body["code"] != errBranchProtected {
		t.Fatalf("only branch: %d %v", status, body)
	}
	if status, body := del("app", " "); status != 400 {
		t.Fatalf("no branch: %d %v", status, body)
	}
	want("after refusals", branches("ann", "app"), []string{"feat/x", "feat/y", "main"})

	// A branch its owner protected stays until the owner lifts it, also after
	// the client searched it again.
	console := consoleClient(t, s, "ann")
	protect := func(on bool) {
		t.Helper()
		if status, body := console("PUT", "/api/v1/me/ace-projects/app/protection?branch=feat%2Fx", map[string]any{"protected": on}); status != 200 {
			t.Fatalf("protect: %d %v", status, body)
		}
	}
	protect(true)
	index(ann, "app", "feat/x")
	if status, body := del("app", "feat/x"); status != 403 || body["code"] != errBranchProtected {
		t.Fatalf("protected by owner: %d %v", status, body)
	}
	want("after owner protection", branches("ann", "app"), []string{"feat/x", "feat/y", "main"})
	protect(false)
	if status, _ := console("PUT", "/api/v1/me/ace-projects/app/protection?branch=nope", map[string]any{"protected": true}); status != 404 {
		t.Fatalf("protect missing branch: %d", status)
	}

	used := func() int64 {
		t.Helper()
		usage, err := st.QuotaUsageToday(t.Context(), "ann")
		if err != nil {
			t.Fatal(err)
		}
		return usage["upload_bytes"]
	}
	before := used()
	if status, body := del("app", "feat/x"); status != 200 || body["ok"] != true {
		t.Fatalf("delete: %d %v", status, body)
	}
	want("deleted one branch", branches("ann", "app"), []string{"feat/y", "main"})
	want("other project kept", branches("ann", "solo"), []string{"feat/x"})
	want("other user kept", branches("bob", "app"), []string{"feat/x", "main"})
	refunded := used()
	if refunded >= before {
		t.Fatalf("upload volume not refunded: %d -> %d", before, refunded)
	}

	// A repeated call reports what is left and refunds nothing more.
	status, body := del("app", "feat/x")
	if left, _ := json.Marshal(body["branches"]); status != 404 || string(left) != `["feat/y","main"]` {
		t.Fatalf("delete again: %d %v", status, body)
	}
	if again := used(); again != refunded {
		t.Fatalf("refunded twice: %d -> %d", refunded, again)
	}

	// The sibling still answers once the background purge is done.
	s.bgWG.Add(-3) // autoPurgeLoop, gitSyncLoop and weeklyReviewLoop run until Close
	s.bgWG.Wait()
	s.bgWG.Add(3)
	if text := search(ann, "app", "main", mainBlobs); !bytes.Contains([]byte(text), []byte("auth.go")) {
		t.Fatalf("main lost its content: %q", text)
	}

	events, err := st.ListAudit(t.Context(), domain.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	deletes := 0
	for _, e := range events {
		if e.Action == "ace_project.delete" {
			deletes++
			if e.TargetID != "app (feat/x)" || e.ActorID != "ann" || e.Metadata["source"] != "agent" {
				t.Fatalf("audit: %+v", e)
			}
		}
	}
	if deletes != 1 {
		t.Fatalf("%d deletions audited, want 1", deletes)
	}
}

func TestDeleteBranchIndexNeedsPersonalToken(t *testing.T) {
	s, st := consoleServer(t, config.Config{}, "ann")
	status, body := consoleClient(t, s, "ann")("POST", "/api/v1/me/api-tokens", map[string]any{"name": "ci", "scopes": []string{domain.ScopeSearch, domain.ScopeIngest}})
	if status != 201 {
		t.Fatalf("token: %d %v", status, body)
	}
	for _, b := range []string{"main", "feat/x"} {
		if err := st.SaveBCEProject(t.Context(), "ann", domain.BCEProjectRef{Name: "app", Branch: b}); err != nil {
			t.Fatal(err)
		}
	}
	status, body = agentClient(t, s, body["token"].(string))("/branches/delete", map[string]any{"name": "app", "branch": "feat/x"})
	if refs, _ := st.BCEProjectRefs(t.Context(), "ann"); status != 403 || body["code"] != errTokenScope || len(refs) != 2 {
		t.Fatalf("restricted token: %d %v, %d rows", status, body, len(refs))
	}
	if status, _ := agentClient(t, s, "bce_unknown")("/branches/delete", map[string]any{"name": "app", "branch": "feat/x"}); status != 401 {
		t.Fatalf("unknown token: %d", status)
	}
}
