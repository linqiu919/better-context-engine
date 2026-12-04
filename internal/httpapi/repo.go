package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	// scope=me narrows the latency profile to the caller's own searches; it
	// never takes a user ID, so nobody can read another user's samples.
	latencyUser := ""
	if r.URL.Query().Get("scope") == "me" {
		latencyUser = currentUser(r).ID
	}
	overview, err := s.buildOverview(r.Context(), currentUser(r).ID, false, latencyUser)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, overview)
}

func (s *Server) repositories(w http.ResponseWriter, r *http.Request) {
	repos, err := s.store.ListRepositories(r.Context(), currentUser(r).ID, false)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"repositories": repos})
}

func (s *Server) createRepository(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		RootPath string `json:"root_path"`
		Branch   string `json:"branch"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, 400, "name is required")
		return
	}
	now := time.Now()
	repo := domain.Repository{ID: identity.NewID("repo"), OwnerID: currentUser(r).ID, Name: req.Name, RootPath: req.RootPath, Branch: req.Branch, Status: domain.RepositoryHealthy, EmbeddingModel: "qwen3-embedding-0.6b", CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}
	if repo.Branch == "" {
		repo.Branch = "main"
	}
	if err := s.store.CreateRepository(r.Context(), repo); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "repository.create", "repository", repo.ID, "success", nil)
	s.events.Publish("repository.updated", repo)
	writeJSON(w, 201, repo)
}

func (s *Server) repository(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	files, _ := s.store.RepositoryFiles(r.Context(), repo.ID)
	writeJSON(w, 200, map[string]any{"repository": repo, "files": files})
}

func (s *Server) repositoryMetrics(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 {
		hours = 24
	}
	points, err := s.store.Metrics(r.Context(), repo.ID, r.URL.Query().Get("name"), time.Now().Add(-time.Duration(hours)*time.Hour), 1000)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"metrics": points})
}

func (s *Server) repositoryJobs(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	gs, ok := s.gitStore(w)
	if !ok {
		return
	}
	limit := 20
	if r.URL.Query().Has("limit") {
		value, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || value < 1 || value > 100 {
			writeErrorCode(w, 400, "invalid_pagination", "limit must be between 1 and 100")
			return
		}
		limit = value
	}
	var before *store.RepositoryJobCursor
	if r.URL.Query().Has("cursor") {
		raw := r.URL.Query().Get("cursor")
		if len(raw) > 2048 {
			writeErrorCode(w, 400, "invalid_pagination", "invalid history cursor")
			return
		}
		data, err := base64.RawURLEncoding.DecodeString(raw)
		var cursor store.RepositoryJobCursor
		if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.RepositoryID != repo.ID || cursor.ID == "" || cursor.CreatedAt.IsZero() {
			writeErrorCode(w, 400, "invalid_pagination", "invalid history cursor")
			return
		}
		before = &cursor
	}
	jobs, err := gs.RepositoryJobs(r.Context(), repo.ID, limit+1, before)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	next := ""
	if len(jobs) > limit {
		jobs = jobs[:limit]
		last := jobs[len(jobs)-1]
		data, _ := json.Marshal(store.RepositoryJobCursor{RepositoryID: repo.ID, CreatedAt: last.CreatedAt, ID: last.ID})
		next = base64.RawURLEncoding.EncodeToString(data)
	}
	writeJSON(w, 200, map[string]any{"jobs": publicIndexJobs(jobs), "next_cursor": next})
}

func (s *Server) syncRepository(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	if _, managed, err := s.managedRepository(r.Context(), repo.ID); err != nil {
		s.gitError(w, r, err)
		return
	} else if managed {
		writeErrorCode(w, 409, "managed_repository", "use the Git sync endpoint")
		return
	}
	if repo.Paused {
		writeErrorCode(w, 409, errRepositoryPaused, "repository is paused")
		return
	}
	var req indexer.SyncRequest
	if !decode(w, r, &req) {
		return
	}
	var incoming int64
	for _, f := range req.Files {
		incoming += store.EstimatedStoredSize(int64(len(f.Content)))
	}
	refund, ok := s.reserveQuota(w, r, "upload", incoming)
	if !ok {
		return
	}
	job, err := s.indexer.SyncRepository(r.Context(), repo, req)
	if err != nil {
		refund()
		writeError(w, 500, err.Error())
		return
	}
	s.noteStoredBytes(r, incoming)
	s.audit(r.Context(), currentUser(r), "repository.sync", "repository", repo.ID, "success", map[string]any{"revision": job.Revision})
	writeJSON(w, 202, publicIndexJob(job))
}

func (s *Server) pauseRepository(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	if _, managed, err := s.managedRepository(r.Context(), repo.ID); err != nil {
		s.gitError(w, r, err)
		return
	} else if managed {
		writeErrorCode(w, 409, "managed_repository", "use the Git sync settings endpoint")
		return
	}
	var req struct {
		Paused bool `json:"paused"`
	}
	if !decode(w, r, &req) {
		return
	}
	repo.Paused = req.Paused
	repo.Settle(domain.RepositoryHealthy)
	repo.UpdatedAt = time.Now()
	if err := s.store.UpdateRepository(r.Context(), repo); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "repository.pause", "repository", repo.ID, "success", map[string]any{"paused": req.Paused})
	s.events.Publish("repository.updated", repo)
	writeJSON(w, 200, repo)
}

func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.store.ListJobs(r.Context(), currentUser(r).ID, false, 50)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"jobs": publicIndexJobs(jobs)})
}

func (s *Server) inspectSearch(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), gitSearchTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	var req struct {
		RepositoryID string `json:"repository_id"`
		SnapshotID   string `json:"snapshot_id"`
		Query        string `json:"query"`
		MaxOutput    int    `json:"max_output_length"`
	}
	if !decode(w, r, &req) {
		return
	}
	// ACE project mode: the console inspects a checkpoint snapshot instead of
	// a registered repository. Ownership is checked against the caller's own
	// archived projects, mirroring authorizedRepo. Console retrieval debugging
	// counts toward regular users' daily retrieval quota and RPM.
	if req.SnapshotID != "" {
		snap, err := s.ResolveInspectableSnapshot(r.Context(), currentUser(r).ID, req.SnapshotID)
		if err != nil {
			s.gitError(w, r, err)
			return
		}
		refund, ok := s.reserveQuota(w, r, "retrieval", 0)
		if !ok {
			return
		}
		result, err := s.searchSnapshot(r.Context(), snap, req.Query, userMaxOutput(r, req.MaxOutput))
		if err != nil {
			refund()
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, result)
		return
	}
	r2 := r.Clone(r.Context())
	r2.SetPathValue("id", req.RepositoryID)
	repo, ok := s.authorizedRepo(w, r2)
	if !ok {
		return
	}
	if _, managed, err := s.managedRepository(r.Context(), repo.ID); err != nil {
		s.gitError(w, r, err)
		return
	} else if managed {
		snap, err := s.gitSnapshot(r.Context(), repo)
		if err != nil {
			s.gitError(w, r, err)
			return
		}
		refund, ok := s.reserveQuota(w, r, "retrieval", 0)
		if !ok {
			return
		}
		result, err := s.indexer.SearchGitSnapshot(r.Context(), snap, req.Query, userMaxOutput(r, req.MaxOutput))
		if err != nil {
			refund()
			s.gitError(w, r, err)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	refund, ok := s.reserveQuota(w, r, "retrieval", 0)
	if !ok {
		return
	}
	result, err := s.indexer.SearchRepository(r.Context(), req.RepositoryID, req.Query, userMaxOutput(r, req.MaxOutput))
	if err != nil {
		refund()
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) listEvalCases(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	cases, err := s.store.ListEvalCases(r.Context(), repo.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"cases": cases})
}

func (s *Server) createEvalCase(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	var req struct {
		Query            string   `json:"query"`
		ExpectedPaths    []string `json:"expected_paths"`
		ExpectedKeywords []string `json:"expected_keywords"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" || (len(req.ExpectedPaths) == 0 && len(req.ExpectedKeywords) == 0) {
		writeError(w, 400, "query and at least one expected path or keyword are required")
		return
	}
	const maxEvalCasesPerRepo = 50
	if existing, err := s.store.ListEvalCases(r.Context(), repo.ID); err == nil && len(existing) >= maxEvalCasesPerRepo {
		writeError(w, 400, fmt.Sprintf("at most %d eval cases per repository", maxEvalCasesPerRepo))
		return
	}
	c := domain.EvalCase{ID: identity.NewID("eval"), RepositoryID: repo.ID, Query: req.Query, ExpectedPaths: req.ExpectedPaths, ExpectedKeywords: req.ExpectedKeywords, CreatedAt: time.Now()}
	if err := s.store.CreateEvalCase(r.Context(), c); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "eval_case.create", "repository", repo.ID, "success", map[string]any{"case_id": c.ID})
	writeJSON(w, 201, c)
}

func (s *Server) deleteEvalCase(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	evalCase, err := s.store.EvalCaseByID(r.Context(), r.PathValue("caseId"))
	if err != nil || evalCase.RepositoryID != repo.ID {
		writeError(w, 404, "eval case not found")
		return
	}
	if err := s.store.DeleteEvalCase(r.Context(), evalCase.ID); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) runEval(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), gitGraphEvalTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	var fixedSnapshot *domain.Snapshot
	if _, managed, err := s.managedRepository(r.Context(), repo.ID); err != nil {
		s.gitError(w, r, err)
		return
	} else if managed {
		snap, err := s.gitSnapshot(r.Context(), repo)
		if err != nil {
			s.gitError(w, r, err)
			return
		}
		fixedSnapshot = &snap
	}
	cases, err := s.store.ListEvalCases(r.Context(), repo.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	type caseResult struct {
		Case          domain.EvalCase `json:"case"`
		PathHit       bool            `json:"path_hit"`
		MatchedPaths  []string        `json:"matched_paths"`
		KeywordRecall float64         `json:"keyword_recall"`
		DurationMS    float64         `json:"duration_ms"`
		Degraded      bool            `json:"degraded"`
	}
	results := make([]caseResult, 0, len(cases))
	pathCases, pathHits, keywordCases := 0, 0, 0
	keywordTotal, latencyTotal := 0.0, 0.0
	for _, c := range cases {
		refund, ok := s.reserveQuota(w, r, "retrieval", 0)
		if !ok {
			return
		}
		var search indexer.SearchResponse
		var err error
		if fixedSnapshot != nil {
			search, err = s.indexer.SearchGitSnapshot(r.Context(), *fixedSnapshot, c.Query, 12000)
		} else {
			search, err = s.indexer.SearchRepository(r.Context(), repo.ID, c.Query, 12000)
		}
		if err != nil {
			refund()
			writeError(w, 500, err.Error())
			return
		}
		item := caseResult{Case: c, MatchedPaths: []string{}, DurationMS: search.DurationMS, Degraded: search.Degraded}
		if len(c.ExpectedPaths) > 0 {
			pathCases++
			for _, expected := range c.ExpectedPaths {
				for _, hit := range search.Hits {
					if hit.Path == expected || strings.HasSuffix(hit.Path, expected) {
						item.MatchedPaths = append(item.MatchedPaths, hit.Path)
						break
					}
				}
			}
			item.PathHit = len(item.MatchedPaths) > 0
			if item.PathHit {
				pathHits++
			}
		}
		if len(c.ExpectedKeywords) > 0 {
			keywordCases++
			lowered := strings.ToLower(search.FormattedRetrieval)
			matched := 0
			for _, keyword := range c.ExpectedKeywords {
				if strings.Contains(lowered, strings.ToLower(keyword)) {
					matched++
				}
			}
			item.KeywordRecall = float64(matched) / float64(len(c.ExpectedKeywords))
			keywordTotal += item.KeywordRecall
		}
		latencyTotal += search.DurationMS
		results = append(results, item)
	}
	summary := map[string]any{"cases": len(cases), "path_cases": pathCases, "keyword_cases": keywordCases}
	if pathCases > 0 {
		summary["path_recall"] = float64(pathHits) / float64(pathCases)
	}
	if keywordCases > 0 {
		summary["keyword_recall"] = keywordTotal / float64(keywordCases)
	}
	if len(cases) > 0 {
		summary["avg_latency_ms"] = latencyTotal / float64(len(cases))
	}
	s.audit(r.Context(), currentUser(r), "eval.run", "repository", repo.ID, "success", map[string]any{"cases": len(cases)})
	writeJSON(w, 200, map[string]any{"results": results, "summary": summary})
}

func (s *Server) authorizedRepo(w http.ResponseWriter, r *http.Request) (domain.Repository, bool) {
	repo, err := s.store.RepositoryByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "repository not found")
		return domain.Repository{}, false
	}
	user := currentUser(r)
	if user.Role != domain.RoleAdmin && repo.OwnerID != user.ID {
		writeError(w, 403, "repository access denied")
		return domain.Repository{}, false
	}
	return repo, true
}

// latencyUser, when set, limits the latency profile to that user's searches;
// empty keeps the site-wide profile.
func (s *Server) buildOverview(ctx context.Context, owner string, all bool, latencyUser string) (domain.Overview, error) {
	// The console works in ACE projects, so the overview aggregates the same
	// user_ace_projects rows the project pages show; the legacy repositories
	// table stays empty when every index arrives through an ACE client.
	projects, err := s.mixedProjects(ctx, owner, all)
	if err != nil {
		return domain.Overview{}, err
	}
	o := domain.Overview{}
	for _, p := range projects {
		o.Repositories++
		o.Files += p.FileCount
		o.Chunks += p.ChunkCount
		o.EmbeddedChunks += p.EmbeddedCount
		o.StorageBytes += p.StorageBytes
		if p.ChunkCount > 0 && p.EmbeddedCount < p.ChunkCount {
			o.Lagging++
		} else {
			o.Healthy++
		}
	}
	if !all {
		o.StorageBytes, err = s.store.UserStorageBytes(ctx, owner)
		if err != nil {
			return domain.Overview{}, err
		}
	}
	jobs, _ := s.store.ListJobs(ctx, owner, all, 500)
	for _, j := range jobs {
		if j.Status == domain.JobFailed {
			o.FailedJobs++
		}
	}
	since := time.Now().Add(-24 * time.Hour)
	var metrics []domain.MetricPoint
	if latencyUser != "" {
		metrics, _ = s.store.UserMetrics(ctx, latencyUser, "search_latency_ms", since, 10000)
	} else {
		metrics, _ = s.store.Metrics(ctx, "", "search_latency_ms", since, 10000)
	}
	values := make([]float64, 0, len(metrics))
	for _, m := range metrics {
		values = append(values, m.Value)
	}
	o.SearchP50MS = percentile(values, .5)
	o.SearchP95MS = percentile(values, .95)
	o.SearchP99MS = percentile(values, .99)
	if len(metrics) > 96 {
		metrics = metrics[len(metrics)-96:]
	}
	o.LatencyPoints = metrics
	if all {
		users, _ := s.store.ListUsers(ctx)
		o.ActiveUsers = len(users)
	}
	return o, nil
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	index := int(float64(len(values)-1) * p)
	return values[index]
}
