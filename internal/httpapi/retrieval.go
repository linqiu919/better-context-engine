package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

const gitSearchTimeout = 2 * time.Minute
const gitGraphEvalTimeout = 5 * time.Minute

type aceSearchRequest struct {
	RepositoryID       string `json:"repository_id"`
	InformationRequest string `json:"information_request"`
	Blobs              struct {
		CheckpointID any      `json:"checkpoint_id"`
		Added        []string `json:"added_blobs"`
		Deleted      []string `json:"deleted_blobs"`
	} `json:"blobs"`
	Dialog      []any    `json:"dialog"`
	MaxOutput   int      `json:"max_output_length"`
	Disable     bool     `json:"disable_codebase_retrieval"`
	Commit      bool     `json:"enable_commit_retrieval"`
	ProjectName string   `json:"project_name"`
	Git         *gitMeta `json:"git"`
}

// ResolveInspectableSnapshot authorizes before any content or cache read.
// Personal console snapshot inspection never inherits an admin's other-owner access.
func (s *Server) ResolveInspectableSnapshot(ctx context.Context, owner, id string) (domain.Snapshot, error) {
	snap, err := s.store.SnapshotByID(ctx, id)
	if err != nil {
		return domain.Snapshot{}, err
	}
	if snap.SourceRevision != "" {
		gs, ok := s.store.(store.GitStore)
		if !ok {
			return domain.Snapshot{}, store.ErrNotFound
		}
		return gs.ResolveGitSnapshot(ctx, owner, id)
	}
	refs, err := s.store.ACEProjectRefs(ctx, owner)
	if err != nil {
		return domain.Snapshot{}, err
	}
	for _, p := range refs {
		if p.SnapshotID == id {
			return snap, nil
		}
	}
	return domain.Snapshot{}, store.ErrNotFound
}

func (s *Server) gitSnapshot(ctx context.Context, repo domain.Repository) (domain.Snapshot, error) {
	owner, err := s.store.UserByID(ctx, repo.OwnerID)
	if err != nil {
		return domain.Snapshot{}, err
	}
	if owner.Disabled {
		return domain.Snapshot{}, store.ErrDisabled
	}
	if repo.SnapshotID == "" {
		return domain.Snapshot{}, errGitNotReady
	}
	gs, ok := s.store.(store.GitStore)
	if !ok {
		return domain.Snapshot{}, store.ErrNotFound
	}
	return gs.ResolveGitSnapshot(ctx, repo.OwnerID, repo.SnapshotID)
}

var errGitNotReady = errors.New("repository_not_ready")

func (s *Server) aceRepositorySearch(w http.ResponseWriter, r *http.Request, req aceSearchRequest) {
	ctx, cancel := context.WithTimeout(r.Context(), gitSearchTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	user := currentUser(r)
	if user.ID == "" {
		writeErrorCode(w, 403, "personal_token_required", "repository retrieval requires a personal ACE token")
		return
	}
	checkpoint, checkpointIsString := req.Blobs.CheckpointID.(string)
	if (req.Blobs.CheckpointID != nil && (!checkpointIsString || checkpoint != "")) || len(req.Blobs.Added) > 0 || len(req.Blobs.Deleted) > 0 || req.ProjectName != "" || req.Git != nil {
		writeErrorCode(w, 400, "invalid_retrieval_target", "repository_id cannot be combined with workspace targets")
		return
	}
	if req.Commit {
		writeErrorCode(w, 400, "unsupported_option", "commit retrieval is not supported for Git repositories")
		return
	}
	repo, err := s.store.RepositoryByID(ctx, req.RepositoryID)
	if err != nil || repo.OwnerID != user.ID {
		writeError(w, 404, "repository not found")
		return
	}
	if _, managed, err := s.managedRepository(ctx, repo.ID); err != nil {
		s.gitError(w, r, err)
		return
	} else if !managed {
		writeError(w, 404, "repository not found")
		return
	}
	if req.Disable {
		writeJSON(w, 200, map[string]any{"formatted_retrieval": "", "repository_id": repo.ID, "retrieval_status": retrievalStatus{}})
		return
	}
	snap, err := s.gitSnapshot(ctx, repo)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	refund, ok := s.reserveQuota(w, r, "retrieval", 0)
	if !ok {
		return
	}
	maxOutput := userMaxOutput(r, req.MaxOutput)
	profile := s.indexer.GitIndexProfile(ctx)
	keyData, _ := json.Marshal([]string{snap.ID, snap.IndexProfile, profile})
	key := searchCacheKey("git:"+string(keyData), req.InformationRequest, maxOutput, s.indexer.RetrievalConfigFingerprint(ctx))
	respond := func(formatted string, status retrievalStatus) {
		writeJSON(w, 200, map[string]any{"formatted_retrieval": formatted, "repository_id": repo.ID, "snapshot_id": snap.ID, "commit": snap.SourceRevision, "retrieval_status": status})
	}
	if entry, ok := s.searchCacheGet(ctx, key); ok {
		_ = s.store.RecordMetric(ctx, domain.MetricPoint{Scope: "ace", Name: "search_cache_hit", Value: 1, Timestamp: time.Now()})
		s.recordACEUsage(r, "retrieval", entry.Tokens)
		respond(entry.Formatted, retrievalStatus{Cached: true})
		return
	}
	_ = s.store.RecordMetric(ctx, domain.MetricPoint{Scope: "ace", Name: "search_cache_hit", Value: 0, Timestamp: time.Now()})
	// Followers may stop waiting independently. The shared call preserves the
	// leader's original deadline, including time already spent authorizing.
	deadline, _ := ctx.Deadline()
	call := s.searchGroup.DoChan(key, func() (any, error) {
		callCtx, stop := context.WithDeadline(context.WithoutCancel(ctx), deadline)
		defer stop()
		result, err := s.indexer.SearchGitSnapshot(callCtx, snap, req.InformationRequest, maxOutput)
		if err == nil && !result.Degraded && result.MissingBlobs == 0 && result.FormattedRetrieval != "" {
			s.searchCachePut(callCtx, key, searchCacheEntry{Formatted: result.FormattedRetrieval, Tokens: int64(result.TokenEstimate)})
		}
		return result, err
	})
	var result indexer.SearchResponse
	select {
	case <-ctx.Done():
		refund()
		s.gitError(w, r, ctx.Err())
		return
	case outcome := <-call:
		if outcome.Err != nil {
			refund()
			s.gitError(w, r, outcome.Err)
			return
		}
		result = outcome.Val.(indexer.SearchResponse)
	}
	s.recordACEUsage(r, "retrieval", int64(result.TokenEstimate))
	respond(result.FormattedRetrieval, newRetrievalStatus(result))
}

func (s *Server) searchSnapshot(ctx context.Context, snap domain.Snapshot, query string, maxOutput int) (indexer.SearchResponse, error) {
	if snap.SourceRevision != "" {
		return s.indexer.SearchGitSnapshot(ctx, snap, query, maxOutput)
	}
	return s.indexer.SearchBlobNames(ctx, query, snap.BlobNames, maxOutput)
}
