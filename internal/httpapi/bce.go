package httpapi

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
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

// recordBCEUsage tallies a BCE/MCP call for the attributed user. Usage
// accounting is best-effort and never fails the request.
func (s *Server) recordBCEUsage(r *http.Request, endpoint string, units int64) {
	_ = s.store.RecordBCEUsage(r.Context(), currentUser(r).ID, endpoint, units)
}

// generateBCEToken (re)issues the caller's personal BCE/MCP token. Auth
// verifies the sha256 hash; the plaintext is also stored encrypted at rest so
// the console can re-display it. Regeneration invalidates the previous token.
func (s *Server) generateBCEToken(w http.ResponseWriter, r *http.Request) {
	user, err := s.store.UserByID(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	token := "bce_" + identity.NewToken(24)
	user.BCETokenHash = hashToken(token)
	user.BCEToken = token
	if err := s.store.UpdateUser(r.Context(), user); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), user, "ace_token.generate", "user", user.ID, "success", nil)
	writeJSON(w, 200, map[string]any{"token": token})
}

// currentBCEToken returns the caller's own token for console display; empty
// when none has been generated yet.
func (s *Server) currentBCEToken(w http.ResponseWriter, r *http.Request) {
	user, err := s.store.UserByID(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// A token can exist without its text, which is then no longer readable.
	writeJSON(w, 200, map[string]any{"token": user.BCEToken, "exists": user.BCETokenHash != ""})
}

func (s *Server) myBCEProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.indexer.ListBCEProjects(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	for i := range projects {
		projects[i].BranchProtected = protectedBranch(projects[i].Branch)
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

func (s *Server) adminBCEProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.indexer.ListAllBCEProjects(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

func (s *Server) myBCEProjectFiles(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	project, err := s.indexer.BCEProjectByName(r.Context(), user.ID, r.PathValue("name"), r.URL.Query().Get("branch"))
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
	s.serveSnapshotFiles(w, r, project.SnapshotID)
}

// serveSnapshotFiles returns the per-directory and per-file index breakdown of
// an ownership-checked snapshot, shared by MCP and managed projects.
func (s *Server) serveSnapshotFiles(w http.ResponseWriter, r *http.Request, snapshotID string) {
	fctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	inspect, err := s.indexer.InspectSnapshot(fctx, snapshotID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, 404, "snapshot not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, inspect)
}

// deleteMyBCEProject purges one project row; ?branch= selects the row of a
// git-aware client (empty for rows archived without branch tracking).
func (s *Server) deleteMyBCEProject(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	s.deleteBCEProject(w, r, user, user.ID, nil)
}

// adminDeleteBCEProject purges a project row of any user.
func (s *Server) adminDeleteBCEProject(w http.ResponseWriter, r *http.Request) {
	owner, err := s.store.UserByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err, "user not found", "")
		return
	}
	s.deleteBCEProject(w, r, currentUser(r), owner.ID, map[string]any{"owner": owner.Username})
}

func (s *Server) deleteBCEProject(w http.ResponseWriter, r *http.Request, by domain.User, ownerID string, meta map[string]any) {
	err := s.removeBCEProject(r.Context(), by, ownerID, r.PathValue("name"), r.URL.Query().Get("branch"), nil, meta)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, 404, "project not found")
		return
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// setBCEProjectProtection switches a project row's protection against deletion
// by agents; ?branch= selects the row as in deleteMyBCEProject.
func (s *Server) setBCEProjectProtection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Protected bool `json:"protected"`
	}
	if !decode(w, r, &req) {
		return
	}
	user, name, branch := currentUser(r), r.PathValue("name"), r.URL.Query().Get("branch")
	// The lock keeps the switch out of a deletion that already checked it.
	s.deleteMu.Lock()
	err := s.store.SetBCEProjectProtected(r.Context(), user.ID, name, branch, req.Protected)
	s.deleteMu.Unlock()
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, 404, "project not found")
		return
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), user, "ace_project.protection", "ace_project", domain.BCEProjectLabel(name, branch), "success", map[string]any{"protected": req.Protected})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// removeBCEProject deletes one of the owner's project rows and refunds its
// share of today's upload volume. Only the row removal happens before it
// returns; the snapshot/blob cascade, which takes seconds on large workspaces,
// finishes in the background. allow, when given, may refuse the deletion; it
// runs under the lock, so what it checked still holds when the row goes.
func (s *Server) removeBCEProject(ctx context.Context, by domain.User, ownerID, name, branch string, allow func() error, meta map[string]any) error {
	snapID, err := s.detachBCEProject(ctx, ownerID, name, branch, allow)
	if err != nil {
		return err
	}
	label := domain.BCEProjectLabel(name, branch)
	s.audit(ctx, by, "ace_project.delete", "ace_project", label, "success", meta)
	if s.stopCtx.Err() == nil {
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			start := time.Now()
			if err := s.indexer.PurgeBCESnapshot(s.stopCtx, ownerID, snapID); err != nil {
				s.logger.Warn("ace project purge", "user", by.Username, "project", label, "error", err)
				return
			}
			s.logger.Info("ace project purge", "user", by.Username, "project", label, "duration_ms", time.Since(start).Milliseconds())
		}()
	}
	return nil
}

func (s *Server) detachBCEProject(ctx context.Context, userID, name, branch string, allow func() error) (string, error) {
	// Serialize detach + storage delta measurement so two concurrent deletes
	// cannot both observe the same pre-delete total and double-refund bytes.
	s.deleteMu.Lock()
	defer s.deleteMu.Unlock()
	if allow != nil {
		if err := allow(); err != nil {
			return "", err
		}
	}
	before, beforeErr := s.store.UserStorageBytes(ctx, userID)
	snapID, err := s.indexer.DetachBCEProject(ctx, userID, name, branch)
	if err != nil {
		return "", err
	}
	s.dropStorageCache(ctx, userID)
	s.clearQuotaBlock(ctx, userID)
	if after, err := s.store.UserStorageBytes(ctx, userID); beforeErr == nil && err == nil && before > after {
		_ = s.store.AddQuotaUsage(ctx, userID, "upload_bytes", after-before)
	}
	return snapID, nil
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
	refund, ok := s.reserveQuota(w, r, "upload", incoming)
	if !ok {
		return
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
	fresh := []string{}
	for _, name := range names {
		if !held[name] {
			fresh = append(fresh, name)
		}
	}
	s.noteUploads(r.Context(), currentUser(r).ID, fresh)
	s.indexer.EnsureEmbeddingsAsync(req.ProjectName, names)
	// Restricted tokens push managed projects only; they never create the
	// MCP placeholder row a project_name would otherwise announce.
	if restrictedGrant(r) == nil {
		s.indexer.EnsurePendingBCEProject(r.Context(), currentUser(r).ID, workspaceMeta(r, req.ProjectName, req.Git))
	}
	s.recordBCEUsage(r, "upload", int64(len(names)))
	s.noteStoredBytes(r, incoming)
	writeJSON(w, 200, map[string]any{"blob_names": names})
}

// gitMeta is the git block a git-aware bce-tool-rs client attaches to its
// requests; its presence (not just its values) tells the archive that the
// branch is tracked. Stock ACE clients and older builds omit it.
type gitMeta struct {
	Branch   string `json:"branch"`
	Worktree bool   `json:"worktree"`
}

func workspaceMeta(r *http.Request, name string, git *gitMeta) indexer.WorkspaceMeta {
	ws := indexer.WorkspaceMeta{Name: name, RepoKey: requestRepoKey(r)}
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
//
// What the caller's teams store counts too: publishing a new version of a team
// project then sends only what changed.
func (s *Server) heldBlobNames(r *http.Request, names []string) (map[string]bool, error) {
	ctx, userID := r.Context(), currentUser(r).ID
	held, err := s.store.UserHeldBlobNames(ctx, userID, names)
	if err != nil || len(held) == len(names) {
		return held, err
	}
	teams, err := s.store.ListTeams(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		if t.Projects == 0 {
			continue
		}
		shared, err := s.store.UserHeldBlobNames(ctx, t.ID, names)
		if err != nil {
			return nil, err
		}
		maps.Copy(held, shared)
	}
	return held, nil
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

type blobsDelta struct {
	CheckpointID any      `json:"checkpoint_id"`
	Added        []string `json:"added_blobs"`
	Deleted      []string `json:"deleted_blobs"`
}

// advanceCheckpoint verifies ownership of any claimed base checkpoint, applies
// the blob delta to obtain the resulting snapshot, and updates the caller's
// latest checkpoint and archived BCE project. On failure it writes the HTTP
// error response and returns ok=false.
func (s *Server) advanceCheckpoint(w http.ResponseWriter, r *http.Request, baseCheckpoint string, blobs blobsDelta, ws indexer.WorkspaceMeta) (checkpointID string, blobNames []string, resolveMS, archiveMS int64, ok bool) {
	ctx := r.Context()
	userID := currentUser(r).ID
	if baseCheckpoint != "" {
		owned, err := s.store.UserOwnsSnapshot(ctx, userID, baseCheckpoint)
		if err != nil {
			writeError(w, 500, err.Error())
			return "", nil, 0, 0, false
		}
		if !owned {
			writeErrorCode(w, http.StatusGone, errCheckpointUnknown, "unknown checkpoint")
			return "", nil, 0, 0, false
		}
	}
	resolveStart := time.Now()
	checkpointID, blobNames, err := s.indexer.ResolveCheckpoint(ctx, baseCheckpoint, blobs.Added, blobs.Deleted)
	resolveMS = time.Since(resolveStart).Milliseconds()
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErrorCode(w, http.StatusGone, errCheckpointUnknown, "unknown checkpoint")
			return "", nil, 0, 0, false
		}
		writeError(w, 500, err.Error())
		return "", nil, 0, 0, false
	}
	// The caller's latest workspace state is remembered so the prompt
	// enhancer can pull context from *their* checkpoint, and the
	// checkpoint archived as a named project for the console. Managed
	// projects touch neither: their pointer only moves on publish.
	archiveStart := time.Now()
	_ = s.store.SetUserCheckpoint(ctx, userID, checkpointID)
	s.indexer.ArchiveBCEProject(ctx, userID, checkpointID, ws, len(blobs.Added), len(blobs.Deleted))
	archiveMS = time.Since(archiveStart).Milliseconds()
	return checkpointID, blobNames, resolveMS, archiveMS, true
}

func parseCheckpointID(raw any) (string, bool) {
	if raw == nil {
		return "", true
	}
	s, ok := raw.(string)
	return s, ok
}

// checkpointBlobs advances a client workspace's checkpoint snapshot after
// incremental background batch-upload calls without running retrieval or
// deducting daily retrieval quota.
func (s *Server) checkpointBlobs(w http.ResponseWriter, r *http.Request) {
	if restrictedGrant(r) != nil {
		writeErrorCode(w, http.StatusForbidden, errTokenScope, "restricted API tokens cannot update client checkpoints")
		return
	}
	var req struct {
		Blobs       blobsDelta `json:"blobs"`
		ProjectName string     `json:"project_name"`
		Git         *gitMeta   `json:"git"`
	}
	if !decode(w, r, &req) {
		return
	}
	checkpointID, ok := parseCheckpointID(req.Blobs.CheckpointID)
	if !ok {
		writeError(w, http.StatusBadRequest, "checkpoint_id must be a string")
		return
	}
	if len(req.Blobs.Added)+len(req.Blobs.Deleted) > maxMissingProbe {
		writeError(w, http.StatusRequestEntityTooLarge, "too many blob changes in one checkpoint request")
		return
	}
	if checkpointID == "" && len(req.Blobs.Added) == 0 && len(req.Blobs.Deleted) == 0 {
		writeError(w, http.StatusBadRequest, "checkpoint_id or blob changes required")
		return
	}
	if !s.enforceRPM(w, r, "checkpoint", s.userQuotaSettings(r.Context(), currentUser(r)).RPMUpload, "checkpoint") {
		return
	}
	newCheckpointID, blobNames, resolveMS, archiveMS, ok := s.advanceCheckpoint(w, r, checkpointID, req.Blobs, workspaceMeta(r, req.ProjectName, req.Git))
	if !ok {
		return
	}
	slog.Info("ace checkpoint",
		"user", currentUser(r).Username, "project", req.ProjectName,
		"added", len(req.Blobs.Added), "deleted", len(req.Blobs.Deleted), "files", len(blobNames),
		"resolve_ms", resolveMS, "archive_ms", archiveMS)
	writeJSON(w, http.StatusOK, map[string]any{"checkpoint_id": newCheckpointID})
}

func (s *Server) bceSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InformationRequest string     `json:"information_request"`
		Blobs              blobsDelta `json:"blobs"`
		Dialog             []any      `json:"dialog"`
		MaxOutput          int        `json:"max_output_length"`
		Disable            bool       `json:"disable_codebase_retrieval"`
		Commit             bool       `json:"enable_commit_retrieval"`
		// ProjectName is a bce-tool-rs extension: the client's project folder
		// name, sent with every retrieval so the archived BCE project carries
		// (and follows renames of) the real workspace name. Git (branch +
		// worktree flag) comes from git-aware builds and keys sibling
		// branches/worktrees apart. Both absent from stock ACE clients.
		ProjectName string   `json:"project_name"`
		Git         *gitMeta `json:"git"`
		// ProjectID selects a managed project's published snapshot instead
		// of a client workspace (repository_id is accepted as an alias).
		ProjectID    string   `json:"project_id"`
		RepositoryID string   `json:"repository_id"`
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
	checkpointID, ok := parseCheckpointID(req.Blobs.CheckpointID)
	if !ok {
		writeError(w, http.StatusBadRequest, "checkpoint_id must be a string")
		return
	}
	projectID, ok := managedProjectParam(w, r, req.ProjectID, req.RepositoryID,
		checkpointID != "" || len(req.Blobs.Added) > 0 || len(req.Blobs.Deleted) > 0 || req.ProjectName != "" || req.Git != nil)
	if !ok {
		return
	}
	// ident names what was searched in every response: the checkpoint of a
	// client workspace, or the managed project and its published snapshot.
	ident := map[string]any{"checkpoint_id": checkpointID}
	if projectID != "" {
		ident = map[string]any{"project_id": projectID}
	}
	if req.Disable {
		writeJSON(w, 200, withIdent(ident, map[string]any{"formatted_retrieval": ""}))
		return
	}
	refund, ok := s.reserveQuota(w, r, "retrieval", 0)
	if !ok {
		return
	}
	var blobs []string
	var resolveMS, archiveMS int64
	projectName := req.ProjectName
	var project domain.ManagedProject
	if projectID != "" {
		var snapshot domain.Snapshot
		if project, snapshot, ok = s.managedSnapshot(w, r, projectID); !ok {
			refund()
			return
		}
		checkpointID, blobs, projectName = snapshot.ID, snapshot.BlobNames, project.Name
		ident = map[string]any{"project_id": project.ID, "snapshot_id": snapshot.ID, "commit": project.Commit}
	} else {
		var ok bool
		checkpointID, blobs, resolveMS, archiveMS, ok = s.advanceCheckpoint(w, r, checkpointID, req.Blobs, workspaceMeta(r, req.ProjectName, req.Git))
		if !ok {
			refund()
			return
		}
		ident["checkpoint_id"] = checkpointID
	}
	rules, memories := s.findRules(r, project, req.ProjectName, req.InformationRequest), s.findMemories(r, project, req.ProjectName, req.InformationRequest)
	// The rules and memories are the caller's, so they are added to what is
	// cached and shared.
	complete := func(files []string, spans []indexer.CodeSpan, retrieval string) string {
		return s.withMemories(r, memories, searched{req.InformationRequest, spans, nil, checkpointID, blobs, workspaceMeta(r, "", req.Git).Branch}, s.withRules(r, rules, req.InformationRequest, files, retrieval))
	}
	// Same workspace content + same question + same output cap + same model
	// settings = same answer: any file or model change misses naturally.
	maxOutput := userMaxOutput(r, req.MaxOutput)
	cacheKey := searchCacheKey(checkpointID, req.InformationRequest, maxOutput, s.indexer.RetrievalConfigFingerprint(r.Context()), filter)
	if entry, ok := s.searchCacheGet(r.Context(), cacheKey); ok {
		// Cache hits skip the pipeline and thus record no latency sample; this
		// 1/0 sample is what the analytics hit-rate and QPS curves read.
		_ = s.store.RecordMetric(r.Context(), domain.MetricPoint{Scope: "ace", Name: "search_cache_hit", Value: 1, Timestamp: time.Now()})
		s.recordBCEUsage(r, "retrieval", entry.Tokens)
		s.recordTeamUsage(r, "retrieval", project)
		s.recordProjectSearch(r, projectName, project)
		writeJSON(w, 200, withIdent(ident, map[string]any{"formatted_retrieval": complete(entry.Files, entry.Spans, entry.Formatted), "retrieval_status": retrievalStatus{Cached: true}}))
		return
	}
	_ = s.store.RecordMetric(r.Context(), domain.MetricPoint{Scope: "ace", Name: "search_cache_hit", Value: 0, Timestamp: time.Now()})
	// Concurrent identical requests collapse into one pipeline run via DoChan
	// so disconnected followers release their goroutines immediately, while
	// the shared leader run carries a bounded timeout independent of the
	// leader's request cancellation.
	op := indexer.NewOperation(currentUser(r).ID, projectName)
	running, joined := s.searchOps.LoadOrStore(cacheKey, op)
	if joined {
		running.(*indexer.Operation).Share(currentUser(r).ID)
	} else {
		defer s.searchOps.CompareAndDelete(cacheKey, op)
	}
	ch := s.searchGroup.DoChan(cacheKey, func() (any, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
		defer cancel()
		// The run that was joined may have ended just before this one began.
		s.searchOps.Store(cacheKey, op)
		defer s.searchOps.CompareAndDelete(cacheKey, op)
		sctx = indexer.WithOperation(sctx, op)
		result, err := s.indexer.SearchBlobNamesWithFilter(sctx, req.InformationRequest, blobs, maxOutput, filter)
		if err != nil {
			return nil, err
		}
		if !result.Degraded && !result.Incomplete && result.MissingBlobs == 0 && result.FormattedRetrieval != "" {
			s.searchCachePut(sctx, cacheKey, searchCacheEntry{Formatted: result.FormattedRetrieval, Tokens: int64(result.TokenEstimate), Files: hitFiles(result), Spans: hitSpans(result)})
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
		"user", currentUser(r).Username, "project", req.ProjectName, "managed", projectID, "files", len(blobs),
		"resolve_ms", resolveMS, "archive_ms", archiveMS,
		"duration_ms", int(result.DurationMS), "prefilter_ms", int(result.PrefilterMS),
		"pf_probe_ms", result.Stages.PrefilterProbeMS, "pf_paths_ms", result.Stages.PrefilterPathsMS,
		"pf_symbols_ms", result.Stages.PrefilterSymbolsMS, "pf_vector_ms", result.Stages.PrefilterVectorMS,
		"degraded", result.Degraded, "missing", result.MissingBlobs, "merged", merged,
		"embed_wait_ms", result.Stages.EmbedWaitMS, "embed_ms", result.Stages.EmbedMS, "embed_cached", result.Stages.EmbedCached,
		"expand_ready", result.Stages.ExpandReady,
		"rerank_ms", result.Stages.RerankMS, "rerank_budget_ms", result.Stages.RerankBudgetMS, "reranked", result.Stages.Reranked,
		"broad", result.Stages.Broad, "broad_ms", result.Stages.BroadMS, "broad_subs", result.Stages.BroadSubs, "broad_bm25_ms", result.Stages.BroadBM25MS,
		"load_ms", result.Stages.LoadMS,
		"bm25_ms", result.Stages.BM25MS, "bm25_hits", result.Stages.BM25Hits, "bm25_misses", result.Stages.BM25Misses, "bm25_tok_ms", result.Stages.BM25TokMS, "bm25_score_ms", result.Stages.BM25ScoreMS, "bm25_terms", result.Stages.BM25Terms, "bm25_db_fallback", result.Stages.BM25DBFallback,
		"vector_ms", result.Stages.VectorMS, "pending_vectors", result.Stages.PendingVectors, "incomplete", result.Incomplete, "inline_ms", int(result.InlineEmbedMS),
		"fuse_ms", result.Stages.FuseMS, "relate_ms", result.Stages.RelateMS, "tail_ms", result.Stages.TailMS,
		"budget_left_ms", result.Stages.BudgetLeftMS)
	s.recordBCEUsage(r, "retrieval", int64(result.TokenEstimate))
	s.recordTeamUsage(r, "retrieval", project)
	s.recordProjectSearch(r, projectName, project)
	writeJSON(w, 200, withIdent(ident, map[string]any{"formatted_retrieval": complete(hitFiles(result), hitSpans(result), result.FormattedRetrieval), "retrieval_status": newRetrievalStatus(result)}))
}

// retrievalStatus is the machine-readable side of a retrieval answer, added
// next to the BCE fields (stock clients ignore it). Each flag names a state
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
	// only complete (non-degraded, fully embedded, ghost-free) answers are
	// ever cached, and the per-run flags above are not recorded for them.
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
		// ProjectID takes the context from a managed project's published
		// snapshot (repository_id is accepted as an alias).
		ProjectID    string `json:"project_id"`
		RepositoryID string `json:"repository_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	projectID, ok := managedProjectParam(w, r, req.ProjectID, req.RepositoryID, req.ProjectName != "" || req.Git != nil)
	if !ok {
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
	ws, projectName := workspaceMeta(r, req.ProjectName, req.Git), req.ProjectName
	var project domain.ManagedProject
	if projectID != "" {
		var snapshot domain.Snapshot
		if project, snapshot, ok = s.managedSnapshot(w, r, projectID); !ok {
			refund()
			return
		}
		ws, projectName = indexer.WorkspaceMeta{SnapshotID: snapshot.ID}, project.Name
	}
	ctx := indexer.WithOperation(r.Context(), indexer.NewOperation(currentUser(r).ID, projectName))
	// The rewritten prompt has to respect the rules; the agent itself still
	// gets them with its first search.
	memories := s.findMemories(r, project, req.ProjectName, prompt)
	if found := <-s.findRules(r, project, req.ProjectName, prompt); len(found.rules) > 0 {
		ctx = indexer.WithRules(ctx, indexer.RenderRules(indexer.SelectRules(found.rules, indexer.RuleTask{Text: prompt, Topics: found.topics}), nil))
	}
	if found := <-memories; len(found.memories) > 0 {
		ranked := indexer.RankMemories(found.memories, indexer.MemoryTask{Text: prompt, Close: found.closeness})
		ranked = ranked[:min(len(ranked), 10)]
		checking, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		checks := s.indexer.CheckMemories(checking, s.indexer.CurrentSnapshot(checking, currentUser(r).ID, ws), nil, ranked, false)
		cancel()
		fit, _ := indexer.FitMemories(ranked, checks, false)
		ctx = indexer.WithMemories(ctx, indexer.RenderMemories(fit, checks, ws.Branch, nil, nil))
	}
	text, err := s.indexer.EnhancePrompt(ctx, currentUser(r).ID, ws, prompt, req.ChatHistory)
	if err != nil {
		refund()
		if errors.Is(err, indexer.ErrEnhancerNotConfigured) {
			writeErrorCode(w, http.StatusNotImplemented, errEnhancerUnconfigured, err.Error())
			return
		}
		writeError(w, 502, err.Error())
		return
	}
	s.recordBCEUsage(r, "enhance", int64(len(text)/4))
	s.recordTeamUsage(r, "enhance", project)
	writeJSON(w, 200, map[string]any{"text": text, "enhanced": true})
}

// myBCEUsage reports the caller's own MCP/BCE traffic as a per-day,
// per-endpoint series for the trailing window (default 30 days); totals are
// derived client-side.
func (s *Server) myBCEUsage(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	daily, err := s.store.BCEUsageDaily(r.Context(), currentUser(r).ID, days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"daily": daily})
}

// adminBCEUsage reports per-user MCP/BCE usage aggregates plus the
// deployment-wide daily series for the trailing window (default 30 days);
// rows without a user are historical traffic of the removed shared token.
func (s *Server) adminBCEUsage(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	rows, err := s.store.ListBCEUsage(r.Context(), days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	byID := map[string]domain.User{}
	if users, err := s.store.ListUsers(r.Context()); err == nil {
		for _, u := range users {
			byID[u.ID] = u
		}
	}
	teamNames := map[string]string{}
	if teams, err := s.store.ListTeams(r.Context(), "", true); err == nil {
		for _, t := range teams {
			teamNames[t.ID] = t.Name
		}
	}
	for i := range rows {
		user, known := byID[rows[i].UserID]
		switch {
		case rows[i].UserID == "":
			rows[i].Username = "shared-token"
		case known:
			rows[i].Username, rows[i].AvatarURL = user.Username, s.withAvatar(r.Context(), user).AvatarURL
		default:
			// Calls made with a team's token count toward the team.
			rows[i].Username = cmp.Or(teamNames[rows[i].UserID], rows[i].UserID)
		}
	}
	daily, err := s.store.BCEUsageDaily(r.Context(), "", days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"usage": rows, "daily": daily})
}
