package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
	"golang.org/x/sync/singleflight"
)

// recordACEUsage tallies an ACE/MCP call for the attributed user. Usage
// accounting is best-effort and never fails the request.
func (s *Server) recordACEUsage(r *http.Request, endpoint string, units int64) {
	_ = s.store.RecordACEUsage(r.Context(), currentUser(r).ID, endpoint, units)
}

// generateACEToken (re)issues the caller's personal ACE/MCP token. Auth
// verifies the sha256 hash; the plaintext is also stored encrypted at rest so
// the console can re-display it. Regeneration invalidates the previous token.
func (s *Server) generateACEToken(w http.ResponseWriter, r *http.Request) {
	user, err := s.store.UserByID(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	token := "bce_" + identity.NewToken(24)
	user.ACETokenHash = hashToken(token)
	user.ACEToken = token
	if err := s.store.UpdateUser(r.Context(), user); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), user, "ace_token.generate", "user", user.ID, "success", nil)
	writeJSON(w, 200, map[string]any{"token": token})
}

// currentACEToken returns the caller's own token for console display; empty
// when none has been generated yet.
func (s *Server) currentACEToken(w http.ResponseWriter, r *http.Request) {
	user, err := s.store.UserByID(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"token": user.ACEToken})
}

func (s *Server) myACEProjects(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("include_git") == "true" {
		s.writeMixedProjects(w, r, currentUser(r).ID, false)
		return
	}
	projects, err := s.indexer.ListACEProjects(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

func (s *Server) adminACEProjects(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("include_git") == "true" {
		s.writeMixedProjects(w, r, "", true)
		return
	}
	projects, err := s.indexer.ListAllACEProjects(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

// Graph responses cache per snapshot ID: snapshots are content-addressed, so
// the same snapshot always yields the same graph and never needs invalidation
// — the TTL only bounds Redis memory. First build pays a full content scan.
const graphCacheTTL = 72 * time.Hour

func graphCacheKey(snapshotID string) string {
	return redisKeyPrefix + "graph:v1:" + snapshotID
}

func (s *Server) myACEProjectGraph(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	project, err := s.indexer.ACEProjectByName(r.Context(), user.ID, r.PathValue("name"), r.URL.Query().Get("branch"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, 404, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	if project.SnapshotID == "" {
		writeError(w, 409, "project is still uploading; try again once indexing starts")
		return
	}
	s.writeProjectGraph(w, r, project.SnapshotID)
}

func (s *Server) writeProjectGraph(w http.ResponseWriter, r *http.Request, snapshotID string) {
	key := graphCacheKey(snapshotID)
	if s.redisUsable() {
		rctx, cancel := redisCtx(r.Context())
		raw, err := s.redis.Get(rctx, key).Result()
		cancel()
		if err == nil && raw != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(200)
			_, _ = w.Write([]byte(raw))
			return
		}
	}
	// Collapse concurrent graph builds for the same snapshot so multiple open
	// tabs never multiply peak memory on large workspaces.
	val, err, _ := s.graphGroup.Do(snapshotID, func() (any, error) {
		gctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
		defer cancel()
		graph, err := s.indexer.BuildProjectGraph(gctx, snapshotID)
		if err != nil {
			return nil, err
		}
		payload, err := json.Marshal(graph)
		if err != nil {
			return nil, err
		}
		if s.redisUsable() {
			rctx, rcancel := redisCtx(gctx)
			if err := s.redis.Set(rctx, key, payload, graphCacheTTL).Err(); err != nil {
				s.noteRedisError(gctx, "graph-cache", err)
			}
			rcancel()
		}
		return payload, nil
	})
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write(val.([]byte))
}

// deleteMyACEProject purges one project row; ?branch= selects the row of a
// git-aware client (empty for rows archived without branch tracking). Only
// the row removal runs in the request; the snapshot/blob cascade, which
// takes seconds on large workspaces, finishes in the background.
func (s *Server) deleteMyACEProject(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	name, branch := r.PathValue("name"), r.URL.Query().Get("branch")
	// Serialize detach + storage delta measurement so two concurrent deletes
	// cannot both observe the same pre-delete total and double-refund bytes.
	s.deleteMu.Lock()
	before, beforeErr := s.store.UserStorageBytes(r.Context(), user.ID)
	snapID, err := s.indexer.DetachACEProject(r.Context(), user.ID, name, branch)
	if err != nil {
		s.deleteMu.Unlock()
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, 404, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	s.dropStorageCache(r.Context(), user.ID)
	s.clearQuotaBlock(r.Context(), user.ID)
	if after, err := s.store.UserStorageBytes(r.Context(), user.ID); beforeErr == nil && err == nil && before > after {
		_ = s.store.AddQuotaUsage(r.Context(), user.ID, "upload_bytes", after-before)
	}
	s.deleteMu.Unlock()
	label := domain.ACEProjectLabel(name, branch)
	s.audit(r.Context(), user, "ace_project.delete", "ace_project", label, "success", nil)
	if s.stopCtx.Err() == nil {
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			start := time.Now()
			if err := s.indexer.PurgeACESnapshot(s.stopCtx, user.ID, snapID); err != nil {
				s.logger.Warn("ace project purge", "user", user.Username, "project", label, "error", err)
				return
			}
			s.logger.Info("ace project purge", "user", user.Username, "project", label, "duration_ms", time.Since(start).Milliseconds())
		}()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) batchUpload(w http.ResponseWriter, r *http.Request) {
	// Fast refusal for users recently rejected on the storage ceiling: one
	// Redis EXISTS before the body is read or parsed. Abusive clients retry
	// a refused upload every few seconds for hours; without this, each retry
	// paid JSON-decoding megabytes just to be told no again.
	if user := currentUser(r); user.ID != "" && user.Role != domain.RoleAdmin && s.quotaBlocked(r.Context(), user.ID) {
		writeErrorCode(w, http.StatusRequestEntityTooLarge, errStorageLimit, "storage or daily upload limit exceeded; remove projects to free space, or wait for the daily reset at midnight Beijing time")
		return
	}
	var req struct {
		Blobs []indexer.FileInput `json:"blobs"`
		// ProjectName (sent by bce-tool-rs) makes the project visible in the
		// console while the first upload is still running; the canonical
		// carrier for archival remains the retrieval request.
		ProjectName string   `json:"project_name"`
		Git         *gitMeta `json:"git"`
	}
	if !decode(w, r, &req) {
		return
	}
	// Measured in ciphertext units so the ceiling check compares like with
	// like against the database-side storage totals. Only content the caller
	// does not already hold counts: blobs are content-addressed and shared,
	// so a second worktree or a fresh clone of one's own indexed repository
	// costs the diff, not the whole tree again (the ingest path skips the
	// same names). "Hold" is per user on purpose — content another user
	// uploaded still counts against this one's daily volume, otherwise
	// re-uploading popular repositories would be free. A lookup failure
	// degrades to charging everything.
	hashes := make([]string, len(req.Blobs))
	for i, blob := range req.Blobs {
		hashes[i] = indexer.BlobName(blob.Path, blob.Content)
	}
	held, err := s.heldBlobNames(r, hashes)
	if err != nil {
		held = map[string]bool{}
	}
	var incoming int64
	for i, blob := range req.Blobs {
		if !held[hashes[i]] {
			incoming += store.EstimatedStoredSize(int64(len(blob.Content)))
		}
	}
	var refund = func() {}
	gitReserved := false
	if user := currentUser(r); user.ID != "" {
		gs, ok := s.gitStore(w)
		if !ok {
			return
		}
		limits := s.quotaSettings(r.Context())
		if user.Role != domain.RoleAdmin && !s.allowRPM(r.Context(), user.ID, "upload", limits.RPMUpload) {
			setRetryAfter(w, s.rpmRetryAfter(time.Now()))
			writeError(w, 429, "upload rate limit exceeded")
			return
		}
		sizes := make(map[string]int64, len(req.Blobs))
		for i, blob := range req.Blobs {
			sizes[hashes[i]] = store.EstimatedStoredSize(int64(len(blob.Content)))
		}
		var err error
		incoming, err = gs.ReserveACEUpload(r.Context(), user.ID, sizes, limits)
		if err != nil {
			s.gitError(w, r, err)
			return
		}
		gitReserved = true
	} else {
		var ok bool
		refund, ok = s.reserveQuota(w, r, "upload", incoming)
		if !ok {
			return
		}
	}
	names, err := s.indexer.UploadBlobs(r.Context(), req.Blobs)
	if err != nil {
		refund()
		writeError(w, 500, err.Error())
		return
	}
	// Upload-pressure samples for the analytics ingest curve: raw plaintext
	// bytes accepted per request (pre-dedup — this measures inbound load, the
	// dedup savings show up as low CPU, not here).
	var rawBytes float64
	for _, blob := range req.Blobs {
		rawBytes += float64(len(blob.Content))
	}
	if len(req.Blobs) > 0 {
		now := time.Now()
		_ = s.store.RecordMetric(r.Context(), domain.MetricPoint{Scope: "ace", Name: "ingest_bytes", Value: rawBytes, Timestamp: now})
		_ = s.store.RecordMetric(r.Context(), domain.MetricPoint{Scope: "ace", Name: "ingest_blobs", Value: float64(len(req.Blobs)), Timestamp: now})
	}
	s.indexer.EnsureEmbeddingsAsync(names)
	s.indexer.EnsurePendingACEProject(r.Context(), currentUser(r).ID, workspaceMeta(req.ProjectName, req.Git))
	s.recordACEUsage(r, "upload", int64(len(names)))
	if gitReserved {
		s.dropStorageCache(r.Context(), currentUser(r).ID)
	} else {
		s.noteStoredBytes(r, incoming)
	}
	writeJSON(w, 200, map[string]any{"blob_names": names})
}

// gitMeta is the git block a git-aware bce-tool-rs client attaches to its
// requests; its presence (not just its values) tells the archive that the
// branch is tracked. Stock ACE clients and older builds omit it.
type gitMeta struct {
	Branch   string `json:"branch"`
	Worktree bool   `json:"worktree"`
}

func workspaceMeta(name string, git *gitMeta) indexer.WorkspaceMeta {
	ws := indexer.WorkspaceMeta{Name: name}
	if git != nil {
		ws.Git, ws.Branch, ws.Worktree = true, git.Branch, git.Worktree
	}
	return ws
}

// maxMissingProbe bounds one /blobs/missing request; a workspace manifest is
// tens of thousands of names at most, and clients probe per indexing round.
const maxMissingProbe = 50000

// heldBlobNames is the caller's view of which blob names already exist: the
// ones referenced by one of their own project snapshots. Upload accounting
// and the missing-blob probe share it so what a client is told to skip is
// exactly what it is not charged for.
func (s *Server) heldBlobNames(r *http.Request, names []string) (map[string]bool, error) {
	return s.store.UserHeldBlobNames(r.Context(), currentUser(r).ID, names)
}

// blobsMissing tells a client which of its content-addressed blob names it
// does not hold yet, so it can upload only those. A fresh worktree or clone
// of one's own already-indexed repository then costs one manifest round trip
// instead of re-sending the whole tree; the answer is advisory only — an
// upload that skips a name the store later loses surfaces as a ghost blob
// on the next retrieval, exactly as a rejected upload does today.
func (s *Server) blobsMissing(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BlobNames []string `json:"blob_names"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.BlobNames) > maxMissingProbe {
		writeError(w, http.StatusRequestEntityTooLarge, "too many blob names in one probe")
		return
	}
	held, err := s.heldBlobNames(r, req.BlobNames)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	missing := make([]string, 0, len(req.BlobNames))
	for _, name := range req.BlobNames {
		if !held[name] {
			missing = append(missing, name)
		}
	}
	writeJSON(w, 200, map[string]any{"missing": missing})
}

func (s *Server) aceSearch(w http.ResponseWriter, r *http.Request) {
	var req aceSearchRequest
	if !decode(w, r, &req) {
		return
	}
	if req.RepositoryID != "" {
		s.aceRepositorySearch(w, r, req)
		return
	}
	checkpointID, _ := req.Blobs.CheckpointID.(string)
	if req.Disable {
		writeJSON(w, 200, map[string]any{"formatted_retrieval": "", "checkpoint_id": checkpointID})
		return
	}
	refund, ok := s.reserveQuota(w, r, "retrieval", 0)
	if !ok {
		return
	}
	if checkpointID != "" {
		owned, err := s.store.UserOwnsSnapshot(r.Context(), currentUser(r).ID, checkpointID)
		if err != nil {
			refund()
			writeError(w, 500, err.Error())
			return
		}
		if !owned {
			refund()
			writeErrorCode(w, http.StatusGone, errCheckpointUnknown, "unknown checkpoint")
			return
		}
	}
	checkpointID, blobs, err := s.indexer.ResolveCheckpoint(r.Context(), checkpointID, req.Blobs.Added, req.Blobs.Deleted)
	if err != nil {
		refund()
		if errors.Is(err, store.ErrNotFound) {
			writeErrorCode(w, http.StatusGone, errCheckpointUnknown, "unknown checkpoint")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	// The caller's latest workspace state is remembered so the prompt
	// enhancer can pull context from *their* checkpoint, and the checkpoint
	// archived as a named project for the console.
	userID := currentUser(r).ID
	_ = s.store.SetUserCheckpoint(r.Context(), userID, checkpointID)
	s.indexer.ArchiveACEProject(r.Context(), userID, checkpointID, workspaceMeta(req.ProjectName, req.Git), len(req.Blobs.Added), len(req.Blobs.Deleted))
	// Same workspace content + same question + same output cap + same model
	// settings = same answer: any file or model change misses naturally.
	maxOutput := userMaxOutput(r, req.MaxOutput)
	cacheKey := searchCacheKey(checkpointID, req.InformationRequest, maxOutput, s.indexer.RetrievalConfigFingerprint(r.Context()))
	if entry, ok := s.searchCacheGet(r.Context(), cacheKey); ok {
		// Cache hits skip the pipeline and thus record no latency sample; this
		// 1/0 sample is what the analytics hit-rate and QPS curves read.
		_ = s.store.RecordMetric(r.Context(), domain.MetricPoint{Scope: "ace", Name: "search_cache_hit", Value: 1, Timestamp: time.Now()})
		s.recordACEUsage(r, "retrieval", entry.Tokens)
		writeJSON(w, 200, map[string]any{"formatted_retrieval": entry.Formatted, "checkpoint_id": checkpointID, "retrieval_status": retrievalStatus{Cached: true}})
		return
	}
	_ = s.store.RecordMetric(r.Context(), domain.MetricPoint{Scope: "ace", Name: "search_cache_hit", Value: 0, Timestamp: time.Now()})
	// Concurrent identical requests collapse into one pipeline run via DoChan
	// so disconnected followers release their goroutines immediately, while
	// the shared leader run carries a bounded timeout independent of the
	// leader's request cancellation.
	ch := s.searchGroup.DoChan(cacheKey, func() (any, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
		defer cancel()
		result, err := s.indexer.SearchBlobNames(sctx, req.InformationRequest, blobs, maxOutput)
		if err != nil {
			return nil, err
		}
		if !result.Degraded && result.MissingBlobs == 0 && result.FormattedRetrieval != "" {
			s.searchCachePut(sctx, cacheKey, searchCacheEntry{Formatted: result.FormattedRetrieval, Tokens: int64(result.TokenEstimate)})
		}
		return result, nil
	})
	var sfRes singleflight.Result
	select {
	case sfRes = <-ch:
	case <-r.Context().Done():
		refund()
		return
	}
	if sfRes.Err != nil {
		refund()
		writeError(w, 500, sfRes.Err.Error())
		return
	}
	merged := sfRes.Shared
	result := sfRes.Val.(indexer.SearchResponse)
	slog.Info("ace search",
		"user", currentUser(r).Username, "project", req.ProjectName, "files", len(blobs),
		"duration_ms", int(result.DurationMS), "prefilter_ms", int(result.PrefilterMS), "degraded", result.Degraded, "missing", result.MissingBlobs,
		"merged", merged,
		"embed_wait_ms", result.Stages.EmbedWaitMS, "expand_ready", result.Stages.ExpandReady,
		"rerank_ms", result.Stages.RerankMS, "rerank_budget_ms", result.Stages.RerankBudgetMS, "reranked", result.Stages.Reranked,
		"broad", result.Stages.Broad, "broad_ms", result.Stages.BroadMS, "load_ms", result.Stages.LoadMS)
	s.recordACEUsage(r, "retrieval", int64(result.TokenEstimate))
	writeJSON(w, 200, map[string]any{"formatted_retrieval": result.FormattedRetrieval, "checkpoint_id": checkpointID, "retrieval_status": newRetrievalStatus(result)})
}

// retrievalStatus is the machine-readable side of a retrieval answer, added
// next to the ACE fields (stock clients ignore it). Each flag names a state
// that used to reach only the server log, so an agent can tell "nothing
// relevant exists" apart from "this answer is partial, retry shortly".
type retrievalStatus struct {
	// Degraded: the semantic path did not contribute (embedding service in
	// cooldown or vectors still being computed); results are lexical only.
	Degraded bool `json:"degraded"`
	// MissingBlobs: checkpoint files with no stored content; re-upload them.
	MissingBlobs int `json:"missing_blobs"`
	// Reranked: the first rerank round produced scores; false when the
	// reranker is down, unconfigured or the latency budget ran out.
	Reranked bool `json:"reranked"`
	// Broad: the query was answered in broad (architecture) mode.
	Broad bool `json:"broad"`
	// Cached: served from the search cache without running the pipeline;
	// only complete (non-degraded, ghost-free) answers are ever cached, and
	// the per-run flags above are not recorded for them.
	Cached bool `json:"cached"`
}

func newRetrievalStatus(result indexer.SearchResponse) retrievalStatus {
	return retrievalStatus{Degraded: result.Degraded, MissingBlobs: result.MissingBlobs, Reranked: result.Stages.Reranked, Broad: result.Stages.Broad}
}

// promptEnhance implements the ACE /prompt-enhancer endpoint consumed by
// ace-tool-rs' enhance_prompt tool: the raw prompt arrives in text nodes and
// the enhanced prompt goes back as {"text": ...}. The client's model field is
// ignored — the configured local chat model is used instead.
func (s *Server) promptEnhance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Nodes []struct {
			ID       int `json:"id"`
			Type     int `json:"type"`
			TextNode struct {
				Content string `json:"content"`
			} `json:"text_node"`
		} `json:"nodes"`
		ChatHistory    []indexer.ChatTurn `json:"chat_history"`
		ConversationID string             `json:"conversation_id"`
		Model          string             `json:"model"`
		Mode           string             `json:"mode"`
		// bce-tool-rs extension: which archived project supplies the
		// codebase context (see contextSnapshot); absent from stock clients.
		ProjectName string   `json:"project_name"`
		Git         *gitMeta `json:"git"`
	}
	if !decode(w, r, &req) {
		return
	}
	parts := make([]string, 0, len(req.Nodes))
	for _, node := range req.Nodes {
		if strings.TrimSpace(node.TextNode.Content) != "" {
			parts = append(parts, node.TextNode.Content)
		}
	}
	prompt := strings.TrimSpace(strings.Join(parts, "\n"))
	if prompt == "" {
		writeError(w, 400, "no prompt content in nodes")
		return
	}
	// Too little to enhance ("1", "a", "?"): echo it back without retrieval,
	// a model call or a quota charge — a rewrite could only guess.
	// enhanced=false (a bce extension next to the ACE text field) tells an
	// agent the echo is not a rewrite.
	if indexer.PromptTooVague(prompt) {
		writeJSON(w, 200, map[string]any{"text": prompt, "enhanced": false})
		return
	}
	refund, ok := s.reserveQuota(w, r, "enhance", 0)
	if !ok {
		return
	}
	text, err := s.indexer.EnhancePrompt(r.Context(), currentUser(r).ID, workspaceMeta(req.ProjectName, req.Git), prompt, req.ChatHistory)
	if err != nil {
		refund()
		if errors.Is(err, indexer.ErrEnhancerNotConfigured) {
			writeErrorCode(w, http.StatusNotImplemented, errEnhancerUnconfigured, err.Error())
			return
		}
		writeError(w, 502, err.Error())
		return
	}
	s.recordACEUsage(r, "enhance", int64(len(text)/4))
	writeJSON(w, 200, map[string]any{"text": text, "enhanced": true})
}

// myACEUsage reports the caller's own MCP/ACE traffic as a per-day,
// per-endpoint series for the trailing window (default 30 days); totals are
// derived client-side.
func (s *Server) myACEUsage(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	daily, err := s.store.ACEUsageDaily(r.Context(), currentUser(r).ID, days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"daily": daily})
}

// adminACEUsage reports per-user MCP/ACE usage aggregates plus the
// deployment-wide daily series for the trailing window (default 30 days);
// rows without a user are historical traffic of the removed shared token.
func (s *Server) adminACEUsage(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	rows, err := s.store.ListACEUsage(r.Context(), days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	names := map[string]string{}
	if users, err := s.store.ListUsers(r.Context()); err == nil {
		for _, u := range users {
			names[u.ID] = u.Username
		}
	}
	for i := range rows {
		switch {
		case rows[i].UserID == "":
			rows[i].Username = "shared-token"
		case names[rows[i].UserID] != "":
			rows[i].Username = names[rows[i].UserID]
		default:
			rows[i].Username = rows[i].UserID
		}
	}
	daily, err := s.store.ACEUsageDaily(r.Context(), "", days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"usage": rows, "daily": daily})
}
