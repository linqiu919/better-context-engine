package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// recentUpdates is how many index updates the overview page lists.
const recentUpdates = 5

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
	if latencyUser != "" {
		site := s.latencyProfile(r.Context(), "")
		overview.Site = &site
		overview.ProjectSearches = s.projectSearches(r.Context(), latencyUser)
		jobs, err := s.store.ListJobs(r.Context(), latencyUser, false, 50)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		for _, j := range jobs {
			if len(overview.RecentUpdates) == recentUpdates {
				break
			}
			if j.Status == domain.JobFailed || j.FilesAdded+j.FilesUpdated+j.FilesDeleted > 0 {
				overview.RecentUpdates = append(overview.RecentUpdates, j)
			}
		}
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
	jobs, err := s.store.ListJobs(r.Context(), repo.OwnerID, false, 100)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	filtered := jobs[:0]
	for _, j := range jobs {
		if j.RepositoryID == repo.ID {
			filtered = append(filtered, j)
		}
	}
	writeJSON(w, 200, map[string]any{"jobs": filtered})
}

func (s *Server) syncRepository(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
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
	writeJSON(w, 202, job)
}

func (s *Server) pauseRepository(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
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
	writeJSON(w, 200, map[string]any{"jobs": jobs})
}

func (s *Server) inspectSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryID string   `json:"repository_id"`
		SnapshotID   string   `json:"snapshot_id"`
		Query        string   `json:"query"`
		MaxOutput    int      `json:"max_output_length"`
		PathPrefix   string   `json:"path_prefix"`
		ExcludePaths []string `json:"exclude_paths"`
	}
	if !decode(w, r, &req) {
		return
	}
	filter, err := indexer.NormalizeSearchFilter(req.PathPrefix, req.ExcludePaths)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// BCE project mode: the console inspects a checkpoint snapshot instead of
	// a registered repository. Ownership is checked against the caller's own
	// archived projects, mirroring authorizedRepo. Console retrieval debugging
	// counts toward regular users' daily retrieval quota and RPM.
	if req.SnapshotID != "" {
		projects, err := s.indexer.ListBCEProjects(r.Context(), currentUser(r).ID)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		owned, project := false, ""
		for _, p := range projects {
			if p.SnapshotID == req.SnapshotID {
				owned, project = true, p.Name
				break
			}
		}
		if !owned {
			// Published managed projects are debuggable the same way.
			managed, err := s.readableManaged(r.Context(), currentUser(r).ID)
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			for _, p := range managed {
				if p.SnapshotID == req.SnapshotID {
					owned, project = true, p.Name
					break
				}
			}
		}
		if !owned {
			writeError(w, 404, "project not found")
			return
		}
		snap, err := s.store.SnapshotByID(r.Context(), req.SnapshotID)
		if err != nil {
			writeError(w, 404, "snapshot not found")
			return
		}
		refund, ok := s.reserveQuota(w, r, "retrieval", 0)
		if !ok {
			return
		}
		result, err := s.indexer.SearchBlobNamesWithFilter(indexer.WithCallProject(r.Context(), project), req.Query, snap.BlobNames, userMaxOutput(r, req.MaxOutput), filter)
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
	refund, ok := s.reserveQuota(w, r, "retrieval", 0)
	if !ok {
		return
	}
	result, err := s.indexer.SearchRepositoryWithFilter(indexer.WithCallProject(r.Context(), repo.Name), req.RepositoryID, req.Query, userMaxOutput(r, req.MaxOutput), filter)
	if err != nil {
		refund()
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

const maxEvalCasesPerRun = 50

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
		ExpectedSymbols  []string `json:"expected_symbols"`
		ExpectedKeywords []string `json:"expected_keywords"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.ExpectedPaths = trimNonEmpty(req.ExpectedPaths)
	req.ExpectedSymbols = trimNonEmpty(req.ExpectedSymbols)
	req.ExpectedKeywords = trimNonEmpty(req.ExpectedKeywords)
	if strings.TrimSpace(req.Query) == "" || (len(req.ExpectedPaths) == 0 && len(req.ExpectedSymbols) == 0 && len(req.ExpectedKeywords) == 0) {
		writeError(w, 400, "query and at least one expected path, symbol or keyword are required")
		return
	}
	if existing, err := s.store.ListEvalCases(r.Context(), repo.ID); err == nil && len(existing) >= maxEvalCasesPerRun {
		writeError(w, 400, fmt.Sprintf("at most %d eval cases per repository", maxEvalCasesPerRun))
		return
	}
	c := domain.EvalCase{
		ID:               identity.NewID("eval"),
		RepositoryID:     repo.ID,
		Query:            req.Query,
		ExpectedPaths:    req.ExpectedPaths,
		ExpectedSymbols:  req.ExpectedSymbols,
		ExpectedKeywords: req.ExpectedKeywords,
		CreatedAt:        time.Now(),
	}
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

type evalCaseInput struct {
	ID               string   `json:"id,omitempty"`
	Name             string   `json:"name,omitempty"`
	Query            string   `json:"query"`
	ExpectedPaths    []string `json:"expected_paths,omitempty"`
	ExpectedSymbols  []string `json:"expected_symbols,omitempty"`
	ExpectedKeywords []string `json:"expected_keywords,omitempty"`
	PathPrefix       string   `json:"path_prefix,omitempty"`
	ExcludePaths     []string `json:"exclude_paths,omitempty"`
}

type evalCaseResult struct {
	Case           domain.EvalCase `json:"case"`
	Name           string          `json:"name,omitempty"`
	PathHit        bool            `json:"path_hit"`
	AllPathsHit    bool            `json:"all_paths_hit"`
	PathCoverage   float64         `json:"path_coverage"`
	MatchedPaths   []string        `json:"matched_paths"`
	MissedPaths    []string        `json:"missed_paths"`
	MatchedSymbols []string        `json:"matched_symbols"`
	MissedSymbols  []string        `json:"missed_symbols"`
	SymbolCoverage float64         `json:"symbol_coverage"`
	AllSymbolsHit  bool            `json:"all_symbols_hit"`
	KeywordRecall  float64         `json:"keyword_recall"`
	Complete       bool            `json:"complete"`
	TokenEstimate  int             `json:"token_estimate"`
	DurationMS     float64         `json:"duration_ms"`
	Degraded       bool            `json:"degraded"`
}

func evalMaxOutput(requested int) (int, bool) {
	if requested == 0 {
		return indexer.DefaultMaxOutputTokens, true
	}
	if requested < 1600 || requested > 24000 {
		return 0, false
	}
	return requested, true
}

func (s *Server) userCanAccessSnapshot(ctx context.Context, user domain.User, snapshotID string) (bool, error) {
	if user.Role == domain.RoleAdmin {
		return true, nil
	}
	owned, err := s.store.UserOwnsSnapshot(ctx, user.ID, snapshotID)
	if err != nil {
		return false, err
	}
	if owned {
		return true, nil
	}
	managed, err := s.readableManaged(ctx, user.ID)
	if err != nil {
		return false, err
	}
	for _, p := range managed {
		if p.SnapshotID == snapshotID {
			return true, nil
		}
	}
	repos, err := s.store.ListRepositories(ctx, user.ID, false)
	if err != nil {
		return false, err
	}
	for _, repo := range repos {
		if repo.SnapshotID == snapshotID {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) resolveEvalSnapshot(w http.ResponseWriter, r *http.Request, snapshotID, projectID string) (domain.Snapshot, bool) {
	ctx := r.Context()
	user := currentUser(r)
	if snapshotID != "" && projectID != "" {
		writeError(w, http.StatusBadRequest, "specify either snapshot_id or project_id, not both")
		return domain.Snapshot{}, false
	}
	if projectID != "" {
		var project domain.ManagedProject
		if user.Role == domain.RoleAdmin {
			var err error
			if project, err = s.store.ManagedProjectByID(ctx, "", projectID); err != nil {
				writeStoreError(w, err, "project not found", "")
				return domain.Snapshot{}, false
			}
		} else {
			var ok bool
			if project, ok = s.managedProject(w, r, projectID, false); !ok {
				return domain.Snapshot{}, false
			}
		}
		if project.SnapshotID == "" {
			writeErrorCode(w, http.StatusConflict, errProjectNotReady, "project has not been published yet")
			return domain.Snapshot{}, false
		}
		snap, err := s.store.SnapshotByID(ctx, project.SnapshotID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "snapshot not found")
			} else {
				writeError(w, 500, err.Error())
			}
			return domain.Snapshot{}, false
		}
		return snap, true
	}
	allowed, err := s.userCanAccessSnapshot(ctx, user, snapshotID)
	if err != nil {
		writeError(w, 500, err.Error())
		return domain.Snapshot{}, false
	}
	if !allowed {
		writeError(w, http.StatusNotFound, "snapshot not found")
		return domain.Snapshot{}, false
	}
	snap, err := s.store.SnapshotByID(ctx, snapshotID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "snapshot not found")
		} else {
			writeError(w, 500, err.Error())
		}
		return domain.Snapshot{}, false
	}
	return snap, true
}

func evalIdentByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func containsWholeIdent(content, sym string) bool {
	if sym == "" {
		return false
	}
	for start := 0; ; {
		i := strings.Index(content[start:], sym)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(sym)
		if (i == 0 || !evalIdentByte(content[i-1])) && (end >= len(content) || !evalIdentByte(content[end])) {
			return true
		}
		start = i + 1
	}
}

func evalSymbolMatched(hits []indexer.SearchHit, expected string) bool {
	for _, hit := range hits {
		if hit.Symbol != "" && strings.EqualFold(hit.Symbol, expected) {
			return true
		}
	}
	for _, hit := range hits {
		if containsWholeIdent(hit.Content, expected) {
			return true
		}
	}
	return false
}

func trimNonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// prepareEvalCases trims the expectations and parses the path filters.
func prepareEvalCases(cases []evalCaseInput) ([]evalCaseInput, []indexer.SearchFilter, error) {
	cleaned := make([]evalCaseInput, len(cases))
	filters := make([]indexer.SearchFilter, len(cases))
	for i, c := range cases {
		c.ExpectedPaths = trimNonEmpty(c.ExpectedPaths)
		c.ExpectedSymbols = trimNonEmpty(c.ExpectedSymbols)
		c.ExpectedKeywords = trimNonEmpty(c.ExpectedKeywords)
		if strings.TrimSpace(c.Query) == "" || (len(c.ExpectedPaths) == 0 && len(c.ExpectedSymbols) == 0 && len(c.ExpectedKeywords) == 0) {
			return nil, nil, fmt.Errorf("case %d: query and at least one expected path, symbol or keyword are required", i+1)
		}
		f, err := indexer.NormalizeSearchFilter(c.PathPrefix, c.ExcludePaths)
		if err != nil {
			return nil, nil, fmt.Errorf("case %d: %s", i+1, err.Error())
		}
		cleaned[i] = c
		filters[i] = f
	}
	return cleaned, filters, nil
}

// scoreEvalCase compares one search with the case's expectations.
func scoreEvalCase(c evalCaseInput, search indexer.SearchResponse) evalCaseResult {
	item := evalCaseResult{
		Case: domain.EvalCase{
			ID:               c.ID,
			Query:            c.Query,
			ExpectedPaths:    c.ExpectedPaths,
			ExpectedSymbols:  c.ExpectedSymbols,
			ExpectedKeywords: c.ExpectedKeywords,
		},
		Name:           c.Name,
		MatchedPaths:   []string{},
		MissedPaths:    []string{},
		MatchedSymbols: []string{},
		MissedSymbols:  []string{},
		TokenEstimate:  search.TokenEstimate,
		DurationMS:     search.DurationMS,
		Degraded:       search.Degraded,
	}
	if len(c.ExpectedPaths) > 0 {
		for _, expected := range c.ExpectedPaths {
			matched := ""
			for _, hit := range search.Hits {
				if hit.Path == expected || strings.HasSuffix(hit.Path, expected) {
					matched = hit.Path
					break
				}
			}
			if matched != "" {
				item.MatchedPaths = append(item.MatchedPaths, matched)
			} else {
				item.MissedPaths = append(item.MissedPaths, expected)
			}
		}
		item.PathHit = len(item.MatchedPaths) > 0
		item.AllPathsHit = len(item.MissedPaths) == 0
		item.PathCoverage = float64(len(item.MatchedPaths)) / float64(len(c.ExpectedPaths))
	}
	if len(c.ExpectedSymbols) > 0 {
		for _, expected := range c.ExpectedSymbols {
			if evalSymbolMatched(search.Hits, expected) {
				item.MatchedSymbols = append(item.MatchedSymbols, expected)
			} else {
				item.MissedSymbols = append(item.MissedSymbols, expected)
			}
		}
		item.AllSymbolsHit = len(item.MissedSymbols) == 0
		item.SymbolCoverage = float64(len(item.MatchedSymbols)) / float64(len(c.ExpectedSymbols))
	}
	if len(c.ExpectedKeywords) > 0 {
		lowered := strings.ToLower(search.FormattedRetrieval)
		matched := 0
		for _, keyword := range c.ExpectedKeywords {
			if strings.Contains(lowered, strings.ToLower(keyword)) {
				matched++
			}
		}
		item.KeywordRecall = float64(matched) / float64(len(c.ExpectedKeywords))
	}
	complete := true
	if len(c.ExpectedPaths) > 0 && !item.AllPathsHit {
		complete = false
	}
	if len(c.ExpectedSymbols) > 0 && !item.AllSymbolsHit {
		complete = false
	}
	if len(c.ExpectedPaths) == 0 && len(c.ExpectedSymbols) == 0 && len(c.ExpectedKeywords) > 0 && item.KeywordRecall < 1 {
		complete = false
	}
	item.Complete = complete
	return item
}

// summarizeEval aggregates the results of prepared cases.
func summarizeEval(cases []evalCaseInput, results []evalCaseResult, maxOutput int, snapshotID string) map[string]any {
	pathCases, pathHits, symbolCases, keywordCases, completeHits, degradedCases := 0, 0, 0, 0, 0, 0
	pathCoverageTotal, symbolCoverageTotal, keywordTotal, latencyTotal := 0.0, 0.0, 0.0, 0.0
	latencies := make([]float64, 0, len(cases))
	for i, item := range results {
		c := cases[i]
		if item.Degraded {
			degradedCases++
		}
		if len(c.ExpectedPaths) > 0 {
			pathCases++
			if item.PathHit {
				pathHits++
			}
			pathCoverageTotal += item.PathCoverage
		}
		if len(c.ExpectedSymbols) > 0 {
			symbolCases++
			symbolCoverageTotal += item.SymbolCoverage
		}
		if len(c.ExpectedKeywords) > 0 {
			keywordCases++
			keywordTotal += item.KeywordRecall
		}
		if item.Complete {
			completeHits++
		}
		latencyTotal += item.DurationMS
		latencies = append(latencies, item.DurationMS)
	}
	summary := map[string]any{
		"cases":          len(cases),
		"path_cases":     pathCases,
		"symbol_cases":   symbolCases,
		"keyword_cases":  keywordCases,
		"degraded_cases": degradedCases,
		"max_output":     maxOutput,
		"snapshot_id":    snapshotID,
	}
	if pathCases > 0 {
		summary["path_recall"] = float64(pathHits) / float64(pathCases)
		summary["avg_path_coverage"] = pathCoverageTotal / float64(pathCases)
	}
	if symbolCases > 0 {
		summary["symbol_recall"] = symbolCoverageTotal / float64(symbolCases)
	}
	if keywordCases > 0 {
		summary["keyword_recall"] = keywordTotal / float64(keywordCases)
	}
	if len(cases) > 0 {
		summary["complete_rate"] = float64(completeHits) / float64(len(cases))
		summary["avg_latency_ms"] = latencyTotal / float64(len(cases))
		summary["p50_ms"] = percentile(latencies, .50)
		summary["p95_ms"] = percentile(latencies, .95)
	}
	return summary
}

func (s *Server) executeEvalCases(w http.ResponseWriter, r *http.Request, cases []evalCaseInput, rawCases []domain.EvalCase, maxOutput int, snapshotID string, runSearch func(ctx context.Context, query string, filter indexer.SearchFilter) (indexer.SearchResponse, error)) ([]evalCaseResult, map[string]any, bool) {
	cases, filters, err := prepareEvalCases(cases)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	results := make([]evalCaseResult, 0, len(cases))
	for i, c := range cases {
		refund, ok := s.reserveQuota(w, r, "retrieval", 0)
		if !ok {
			return nil, nil, false
		}
		search, err := runSearch(r.Context(), c.Query, filters[i])
		if err != nil {
			refund()
			writeError(w, 500, err.Error())
			return nil, nil, false
		}
		item := scoreEvalCase(c, search)
		if i < len(rawCases) {
			item.Case = rawCases[i]
		}
		results = append(results, item)
	}
	return results, summarizeEval(cases, results, maxOutput, snapshotID), true
}

func (s *Server) runEval(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizedRepo(w, r)
	if !ok {
		return
	}
	var req struct {
		SnapshotID string `json:"snapshot_id"`
		ProjectID  string `json:"project_id"`
		MaxOutput  int    `json:"max_output"`
	}
	if r.Body != nil {
		defer r.Body.Close()
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
		}
	}
	maxOutput, ok := evalMaxOutput(req.MaxOutput)
	if !ok {
		writeError(w, http.StatusBadRequest, "max_output must be between 1600 and 24000")
		return
	}
	cases, err := s.store.ListEvalCases(r.Context(), repo.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	inputs := make([]evalCaseInput, len(cases))
	for i, c := range cases {
		inputs[i] = evalCaseInput{
			ID:               c.ID,
			Query:            c.Query,
			ExpectedPaths:    c.ExpectedPaths,
			ExpectedSymbols:  c.ExpectedSymbols,
			ExpectedKeywords: c.ExpectedKeywords,
		}
	}
	snapshotID := repo.SnapshotID
	runSearch := func(ctx context.Context, query string, filter indexer.SearchFilter) (indexer.SearchResponse, error) {
		return s.indexer.SearchRepositoryWithFilter(indexer.WithCallProject(ctx, repo.Name), repo.ID, query, maxOutput, filter)
	}
	if req.SnapshotID != "" || req.ProjectID != "" {
		snap, ok := s.resolveEvalSnapshot(w, r, req.SnapshotID, req.ProjectID)
		if !ok {
			return
		}
		snapshotID = snap.ID
		runSearch = func(ctx context.Context, query string, filter indexer.SearchFilter) (indexer.SearchResponse, error) {
			return s.indexer.SearchBlobNamesWithFilter(ctx, query, snap.BlobNames, maxOutput, filter)
		}
	}
	results, summary, ok := s.executeEvalCases(w, r, inputs, cases, maxOutput, snapshotID, runSearch)
	if !ok {
		return
	}
	s.audit(r.Context(), currentUser(r), "eval.run", "repository", repo.ID, "success", map[string]any{"cases": len(cases), "snapshot_id": snapshotID})
	writeJSON(w, 200, map[string]any{"results": results, "summary": summary})
}

func (s *Server) runAdhocEval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SnapshotID string          `json:"snapshot_id"`
		ProjectID  string          `json:"project_id"`
		MaxOutput  int             `json:"max_output"`
		Cases      []evalCaseInput `json:"cases"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.SnapshotID == "" && req.ProjectID == "" {
		writeError(w, http.StatusBadRequest, "snapshot_id or project_id is required")
		return
	}
	if len(req.Cases) == 0 {
		writeError(w, http.StatusBadRequest, "at least one eval case is required")
		return
	}
	if len(req.Cases) > maxEvalCasesPerRun {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d eval cases per run", maxEvalCasesPerRun))
		return
	}
	maxOutput, ok := evalMaxOutput(req.MaxOutput)
	if !ok {
		writeError(w, http.StatusBadRequest, "max_output must be between 1600 and 24000")
		return
	}
	snap, ok := s.resolveEvalSnapshot(w, r, req.SnapshotID, req.ProjectID)
	if !ok {
		return
	}
	results, summary, ok := s.executeEvalCases(w, r, req.Cases, nil, maxOutput, snap.ID, func(ctx context.Context, query string, filter indexer.SearchFilter) (indexer.SearchResponse, error) {
		return s.indexer.SearchBlobNamesWithFilter(ctx, query, snap.BlobNames, maxOutput, filter)
	})
	if !ok {
		return
	}
	targetType, targetID := "snapshot", snap.ID
	if req.ProjectID != "" {
		targetType, targetID = "managed_project", req.ProjectID
	}
	s.audit(r.Context(), currentUser(r), "eval.run", targetType, targetID, "success", map[string]any{"cases": len(req.Cases), "snapshot_id": snap.ID})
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

// siteLatencyTTL matches how often an open console reloads while others search.
const siteLatencyTTL = 15 * time.Second

// latencyProfile covers one user's searches, or everyone's when userID is empty.
func (s *Server) latencyProfile(ctx context.Context, userID string) domain.LatencyProfile {
	if userID == "" {
		return s.siteLatency(ctx)
	}
	metrics, _ := s.store.UserMetrics(ctx, userID, "search_latency_ms", time.Now().Add(-24*time.Hour), 10000)
	return newLatencyProfile(metrics)
}

// siteLatency is the same for every caller, and one event makes all open
// consoles ask for it at once: they share one read, reused for siteLatencyTTL.
// Callers must not modify the result.
func (s *Server) siteLatency(ctx context.Context) domain.LatencyProfile {
	s.siteLatencyMu.Lock()
	cached, fresh := s.siteLatencyCache, time.Since(s.siteLatencyAt) < siteLatencyTTL
	s.siteLatencyMu.Unlock()
	if fresh {
		return cached
	}
	// Like bceSearch: the shared read outlives the request that started it.
	ch := s.siteLatencyGroup.DoChan("", func() (any, error) {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		metrics, err := s.store.Metrics(lctx, "", "search_latency_ms", time.Now().Add(-24*time.Hour), 10000)
		p := newLatencyProfile(metrics)
		if err != nil {
			return p, nil // shown empty, and read again next time
		}
		p.LatencyPoints = slices.Clone(p.LatencyPoints) // drop the other samples
		s.siteLatencyMu.Lock()
		s.siteLatencyCache, s.siteLatencyAt = p, time.Now()
		s.siteLatencyMu.Unlock()
		return p, nil
	})
	select {
	case res := <-ch:
		return res.Val.(domain.LatencyProfile)
	case <-ctx.Done():
		return domain.LatencyProfile{}
	}
}

func newLatencyProfile(metrics []domain.MetricPoint) domain.LatencyProfile {
	values := make([]float64, 0, len(metrics))
	for _, m := range metrics {
		values = append(values, m.Value)
	}
	p := domain.LatencyProfile{SearchP50MS: percentile(values, .5), SearchP95MS: percentile(values, .95), SearchP99MS: percentile(values, .99), LatencyHours: latencyHours(metrics)}
	if len(metrics) > 96 {
		metrics = metrics[len(metrics)-96:]
	}
	p.LatencyPoints = metrics
	return p
}

// latencyHours groups samples in time order into hourly percentiles.
func latencyHours(metrics []domain.MetricPoint) []domain.LatencyHour {
	hours, values := []domain.LatencyHour{}, []float64{}
	for i, m := range metrics {
		values = append(values, m.Value)
		hour := m.Timestamp.Truncate(time.Hour)
		if i+1 < len(metrics) && metrics[i+1].Timestamp.Truncate(time.Hour).Equal(hour) {
			continue
		}
		hours = append(hours, domain.LatencyHour{Hour: hour, P50MS: percentile(values, .5), P95MS: percentile(values, .95)})
		values = values[:0]
	}
	return hours
}

// recordProjectSearch counts a search for its caller and, in a team's project,
// for the team. A team's own token is the team.
func (s *Server) recordProjectSearch(r *http.Request, name string, project domain.ManagedProject) {
	if name == "" || len(name) > 256 {
		return
	}
	userID := currentUser(r).ID
	_ = s.store.RecordProjectUsage(r.Context(), userID, name)
	if project.TeamID != "" && project.TeamID != userID {
		_ = s.store.RecordProjectUsage(r.Context(), project.TeamID, name)
	}
}

// projectUsageDays is a year in whole weeks, as the project page draws it.
const projectUsageDays = 53 * 7

// myProjectUsage gives the caller's daily searches of one project, and
// teamProjectUsage those of everybody in the team.
func (s *Server) myProjectUsage(w http.ResponseWriter, r *http.Request) {
	s.writeProjectUsage(w, r, currentUser(r).ID)
}

func (s *Server) teamProjectUsage(w http.ResponseWriter, r *http.Request) {
	if t, ok := s.team(w, r, teamAnyone, true); ok {
		s.writeProjectUsage(w, r, t.ID)
	}
}

func (s *Server) writeProjectUsage(w http.ResponseWriter, r *http.Request, ownerID string) {
	name := r.URL.Query().Get("project")
	if name == "" {
		writeError(w, http.StatusBadRequest, "project not found")
		return
	}
	days, err := s.store.ProjectUsage(r.Context(), ownerID, name, projectUsageDays)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": days})
}

func (s *Server) projectSearches(ctx context.Context, userID string) []domain.ProjectCount {
	days, _ := s.store.ProjectUsage(ctx, userID, "", 7)
	counts := map[string]int{}
	for _, d := range days {
		counts[d.Project] += int(d.Count)
	}
	out := make([]domain.ProjectCount, 0, len(counts))
	for name, count := range counts {
		out = append(out, domain.ProjectCount{Name: name, Count: count})
	}
	slices.SortFunc(out, func(a, b domain.ProjectCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// latencyUser, when set, limits the latency profile to that user's searches;
// empty keeps the site-wide profile.
func (s *Server) buildOverview(ctx context.Context, owner string, all bool, latencyUser string) (domain.Overview, error) {
	// The console works in BCE projects, so the overview aggregates the same
	// user_ace_projects and managed_projects rows the project pages show; the legacy repositories
	// table stays empty when every index arrives through an ACE client.
	var projects []domain.BCEProject
	var err error
	if all {
		projects, err = s.indexer.ListAllBCEProjects(ctx)
	} else {
		projects, err = s.indexer.ListBCEProjects(ctx, owner)
	}
	if err != nil {
		return domain.Overview{}, err
	}
	// Managed projects count alongside MCP projects.
	var managed []domain.ManagedProject
	if all {
		managed, err = s.indexer.ListAllManagedProjects(ctx)
	} else {
		managed, err = s.indexer.ListManagedProjects(ctx, owner)
	}
	if err != nil {
		return domain.Overview{}, err
	}
	for _, m := range managed {
		projects = append(projects, m.BCEProject)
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
	jobs, _ := s.store.ListJobs(ctx, owner, all, 500)
	for _, j := range jobs {
		if j.Status == domain.JobFailed {
			o.FailedJobs++
		}
	}
	o.LatencyProfile = s.latencyProfile(ctx, latencyUser)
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
