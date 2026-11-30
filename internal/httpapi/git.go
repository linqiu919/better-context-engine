package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type gitBranchReader interface {
	Branches(context.Context, gitsync.Remote) (gitsync.BranchList, error)
}

type gitSourceDTO struct {
	ID                   string    `json:"id"`
	OwnerID              string    `json:"owner_id"`
	Name                 string    `json:"name"`
	RemoteURL            string    `json:"remote_url"`
	CredentialUsername   string    `json:"credential_username"`
	CredentialConfigured bool      `json:"credential_configured"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

func sourceDTO(src domain.GitSource) gitSourceDTO {
	return gitSourceDTO{ID: src.ID, OwnerID: src.OwnerID, Name: src.Name, RemoteURL: src.RemoteURL, CredentialUsername: src.CredentialUsername, CredentialConfigured: src.CredentialToken != "", CreatedAt: src.CreatedAt, UpdatedAt: src.UpdatedAt}
}

func (s *Server) gitStore(w http.ResponseWriter) (store.GitStore, bool) {
	gs, ok := s.store.(store.GitStore)
	if !ok {
		writeErrorCode(w, 503, "git_unavailable", "Git capability is unavailable")
	}
	return gs, ok
}
func (s *Server) gitEnabled(w http.ResponseWriter) bool {
	if !s.config.GitEnabled {
		writeErrorCode(w, 503, "git_disabled", "Git ingestion is disabled")
		return false
	}
	return true
}
func (s *Server) managedRepository(ctx context.Context, id string) (domain.GitRepositorySync, bool, error) {
	gs, ok := s.store.(store.GitStore)
	if !ok {
		return domain.GitRepositorySync{}, false, nil
	}
	sync, err := gs.GitRepositorySyncByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return sync, false, nil
	}
	return sync, err == nil, err
}
func (s *Server) ownedGitSource(w http.ResponseWriter, r *http.Request) (domain.GitSource, store.GitStore, bool) {
	gs, ok := s.gitStore(w)
	if !ok {
		return domain.GitSource{}, nil, false
	}
	src, err := gs.GitSourceByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.gitError(w, r, err)
		return src, gs, false
	}
	if src.OwnerID != currentUser(r).ID {
		writeError(w, 404, "Git source not found")
		return src, gs, false
	}
	return src, gs, true
}
func (s *Server) ownedGitRepository(w http.ResponseWriter, r *http.Request) (domain.Repository, domain.GitRepositorySync, store.GitStore, bool) {
	gs, ok := s.gitStore(w)
	if !ok {
		return domain.Repository{}, domain.GitRepositorySync{}, nil, false
	}
	repo, err := s.store.RepositoryByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.gitError(w, r, err)
		return repo, domain.GitRepositorySync{}, gs, false
	}
	if repo.OwnerID != currentUser(r).ID && currentUser(r).Role != domain.RoleAdmin {
		writeError(w, 404, "repository not found")
		return repo, domain.GitRepositorySync{}, gs, false
	}
	sync, err := gs.GitRepositorySyncByID(r.Context(), repo.ID)
	if err != nil {
		s.gitError(w, r, err)
		return repo, sync, gs, false
	}
	return repo, sync, gs, true
}

func (s *Server) gitError(w http.ResponseWriter, r *http.Request, err error) {
	var ge *gitsync.Error
	switch {
	case strings.HasPrefix(err.Error(), "index_inconsistent:"):
		writeErrorCode(w, 500, "index_inconsistent", "published repository index is incomplete")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, 404, "resource not found")
	case errors.Is(err, errGitNotReady):
		writeErrorCode(w, 409, "repository_not_ready", "repository has no published snapshot")
	case errors.Is(err, store.ErrConflict):
		writeError(w, 409, "Git configuration or job state changed")
	case errors.Is(err, store.ErrDisabled):
		writeError(w, 403, "repository owner is disabled")
	case errors.Is(err, store.ErrStorageLimit):
		s.setQuotaBlock(r.Context(), currentUser(r).ID)
		writeErrorCode(w, 413, errStorageLimit, "storage limit exceeded")
	case errors.Is(err, store.ErrQuotaExhausted):
		setRetryAfter(w, time.Minute)
		writeErrorCode(w, 429, errQuotaExhausted, "Git queue or ingestion quota exhausted")
	case errors.Is(err, context.DeadlineExceeded):
		writeErrorCode(w, 504, "git_sync_timeout", "Git operation timed out")
	case errors.As(err, &ge):
		code, status := ge.Code, 502
		switch code {
		case "git_invalid_url", "git_invalid_credentials", "git_invalid_ref":
			code = "git_remote_rejected"
			status = 400
		case "git_invalid_private_key", "git_key_passphrase_required":
			status = 400
		case "git_timeout":
			code = "git_sync_timeout"
			status = 504
		case "git_ssh_unavailable":
			status = 503
		case "git_unavailable", "git_temp_unavailable":
			code = "git_unavailable"
			status = 503
		case "git_resource_limit":
			status = 413
		}
		message := "Git operation failed: " + code
		writeErrorCode(w, status, code, message)
	default:
		writeErrorCode(w, 500, "internal", "Git operation failed")
	}
}

func (s *Server) gitSources(w http.ResponseWriter, r *http.Request) {
	gs, ok := s.gitStore(w)
	if !ok {
		return
	}
	sources, err := gs.ListGitSources(r.Context(), currentUser(r).ID)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	out := make([]gitSourceDTO, 0, len(sources))
	for _, src := range sources {
		out = append(out, sourceDTO(src))
	}
	_, gitErr := exec.LookPath("git")
	writeJSON(w, 200, map[string]any{"sources": out, "enabled": s.config.GitEnabled, "available": gitErr == nil})
}
func (s *Server) createGitSource(w http.ResponseWriter, r *http.Request) {
	if !s.gitEnabled(w) {
		return
	}
	gs, ok := s.gitStore(w)
	if !ok {
		return
	}
	var req struct {
		Name      string `json:"name"`
		RemoteURL string `json:"remote_url"`
		Username  string `json:"credential_username"`
		Token     string `json:"credential_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, 400, "name is required")
		return
	}
	remote, key, err := gitsync.NewReader(s.config.GitTempDir).ValidateRemote(gitsync.Remote{URL: req.RemoteURL, Username: req.Username, Token: req.Token})
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	src := domain.GitSource{ID: identity.NewID("git"), OwnerID: currentUser(r).ID, Name: strings.TrimSpace(req.Name), RemoteURL: remote, RemoteKey: key, CredentialUsername: req.Username, CredentialToken: req.Token}
	if err = gs.SaveGitSource(r.Context(), src); err != nil {
		s.gitError(w, r, err)
		return
	}
	src, err = gs.GitSourceByID(r.Context(), src.ID)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	s.audit(r.Context(), currentUser(r), "git_source.create", "git_source", src.ID, "success", nil)
	writeJSON(w, 201, sourceDTO(src))
}
func (s *Server) gitSource(w http.ResponseWriter, r *http.Request) {
	src, _, ok := s.ownedGitSource(w, r)
	if !ok {
		return
	}
	dto := sourceDTO(src)
	projects, err := s.gitProjects(r.Context(), src.OwnerID, false)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	branches := []projectDTO{}
	for _, p := range projects {
		if p.GitSourceID == src.ID {
			branches = append(branches, p)
		}
	}
	writeJSON(w, 200, map[string]any{"source": dto, "repositories": branches})
}
func (s *Server) patchGitSource(w http.ResponseWriter, r *http.Request) {
	src, gs, ok := s.ownedGitSource(w, r)
	if !ok {
		return
	}
	var req struct {
		Name      *string         `json:"name"`
		Username  *string         `json:"credential_username"`
		Token     json.RawMessage `json:"credential_token"`
		RemoteURL json.RawMessage `json:"remote_url"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.RemoteURL != nil {
		writeError(w, 400, "remote_url is immutable")
		return
	}
	if req.Name != nil {
		src.Name = strings.TrimSpace(*req.Name)
		if src.Name == "" {
			writeError(w, 400, "name is required")
			return
		}
	}
	if req.Username != nil {
		src.CredentialUsername = *req.Username
	}
	if req.Token != nil {
		if string(req.Token) == "null" {
			src.CredentialToken = ""
		} else if err := json.Unmarshal(req.Token, &src.CredentialToken); err != nil {
			writeError(w, 400, "credential_token must be a string or null")
			return
		}
	}
	if _, _, err := gitsync.NewReader(s.config.GitTempDir).ValidateRemote(gitsync.Remote{URL: src.RemoteURL, Username: src.CredentialUsername, Token: src.CredentialToken}); err != nil {
		s.gitError(w, r, err)
		return
	}
	if err := gs.SaveGitSource(r.Context(), src); err != nil {
		s.gitError(w, r, err)
		return
	}
	src, err := gs.GitSourceByID(r.Context(), src.ID)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	s.audit(r.Context(), currentUser(r), "git_source.update", "git_source", src.ID, "success", nil)
	writeJSON(w, 200, sourceDTO(src))
}
func (s *Server) deleteGitSource(w http.ResponseWriter, r *http.Request) {
	src, gs, ok := s.ownedGitSource(w, r)
	if !ok {
		return
	}
	err := gs.DeleteGitSource(r.Context(), src.ID, src.OwnerID)
	if errors.Is(err, store.ErrConflict) {
		writeErrorCode(w, 409, "git_source_in_use", "delete the managed repositories first")
		return
	}
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	s.audit(r.Context(), currentUser(r), "git_source.delete", "git_source", src.ID, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) gitBranches(w http.ResponseWriter, r *http.Request) {
	src, _, ok := s.ownedGitSource(w, r)
	if !ok || !s.gitEnabled(w) {
		return
	}
	branches, ok := s.readGitBranches(w, r, gitsync.Remote{URL: src.RemoteURL, Username: src.CredentialUsername, Token: src.CredentialToken})
	if ok {
		writeJSON(w, 200, branches)
	}
}

// testGitSource checks draft credentials without persisting them or creating a
// source. On edits, omitted credentials retain their saved values, just as PATCH
// does; an explicit null token tests access without the saved token.
func (s *Server) testGitSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.gitEnabled(w) {
		return
	}
	var req struct {
		RemoteURL json.RawMessage `json:"remote_url"`
		Username  *string         `json:"credential_username"`
		Token     json.RawMessage `json:"credential_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	remote := gitsync.Remote{}
	if r.PathValue("id") != "" {
		src, _, ok := s.ownedGitSource(w, r)
		if !ok {
			return
		}
		if req.RemoteURL != nil {
			writeError(w, 400, "remote_url is immutable")
			return
		}
		remote = gitsync.Remote{URL: src.RemoteURL, Username: src.CredentialUsername, Token: src.CredentialToken}
	} else if req.RemoteURL != nil {
		if err := json.Unmarshal(req.RemoteURL, &remote.URL); err != nil {
			writeError(w, 400, "remote_url must be a string")
			return
		}
	}
	if req.Username != nil {
		remote.Username = *req.Username
	}
	if req.Token != nil {
		if string(req.Token) == "null" {
			remote.Token = ""
		} else if err := json.Unmarshal(req.Token, &remote.Token); err != nil {
			writeError(w, 400, "credential_token must be a string or null")
			return
		}
	}
	branches, ok := s.readGitBranches(w, r, remote)
	if ok {
		writeJSON(w, 200, map[string]any{"branch_count": len(branches.Branches), "default_branch": branches.DefaultBranch})
	}
}

func (s *Server) readGitBranches(w http.ResponseWriter, r *http.Request, remote gitsync.Remote) (gitsync.BranchList, bool) {
	if _, _, err := gitsync.NewReader(s.config.GitTempDir).ValidateRemote(remote); err != nil {
		s.gitError(w, r, err)
		return gitsync.BranchList{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	if !s.allowRPM(ctx, currentUser(r).ID, "git_branches", 10) {
		setRetryAfter(w, time.Minute)
		writeError(w, 429, "too many branch requests")
		return gitsync.BranchList{}, false
	}
	branches, err := s.gitReader.Branches(ctx, remote)
	if err != nil {
		s.gitError(w, r, err)
		return gitsync.BranchList{}, false
	}
	return branches, true
}
func (s *Server) importGitRepository(w http.ResponseWriter, r *http.Request) {
	src, gs, ok := s.ownedGitSource(w, r)
	if !ok || !s.gitEnabled(w) {
		return
	}
	var req struct {
		Branch   string `json:"branch"`
		Name     string `json:"name"`
		Interval int    `json:"interval_seconds"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := gitsync.ValidateBranch(req.Branch); err != nil {
		s.gitError(w, r, err)
		return
	}
	if !validGitInterval(req.Interval) {
		writeError(w, 400, "interval_seconds must be 0, 300, 900 or 3600")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = src.Name
	}
	repo, job, existing, err := gs.ImportGitRepository(r.Context(), src.ID, src.OwnerID, req.Branch, req.Name, req.Interval)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	status := 201
	if existing {
		status = 200
	}
	syncStatus := "idle"
	if job.ID != "" {
		syncStatus = string(job.Status)
	}
	s.audit(r.Context(), currentUser(r), "git_repository.import", "repository", repo.ID, "success", map[string]any{"existing": existing})
	writeJSON(w, status, map[string]any{"repository_id": repo.ID, "snapshot_id": repo.SnapshotID, "source": "git", "existing": existing, "job_id": job.ID, "sync_status": syncStatus})
}
func validGitInterval(n int) bool { return n == 0 || n == 300 || n == 900 || n == 3600 }

func (s *Server) patchGitSync(w http.ResponseWriter, r *http.Request) {
	repo, sync, gs, ok := s.ownedGitRepository(w, r)
	if !ok {
		return
	}
	var req struct {
		Name          *string `json:"name"`
		Interval      *int    `json:"interval_seconds"`
		Paused        *bool   `json:"auto_sync_paused"`
		ConsolePaused *bool   `json:"paused"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.ConsolePaused != nil {
		if req.Paused != nil && *req.Paused != *req.ConsolePaused {
			writeError(w, 400, "conflicting pause settings")
			return
		}
		req.Paused = req.ConsolePaused
	}
	if req.Name != nil {
		repo.Name = strings.TrimSpace(*req.Name)
		if repo.Name == "" {
			writeError(w, 400, "name is required")
			return
		}
	}
	if req.Interval != nil {
		sync.IntervalSeconds = *req.Interval
	}
	if !validGitInterval(sync.IntervalSeconds) {
		writeError(w, 400, "invalid interval_seconds")
		return
	}
	if req.Paused != nil {
		sync.AutoSyncPaused = *req.Paused
	}
	sync, err := gs.UpdateGitRepositorySync(r.Context(), repo.ID, repo.OwnerID, repo.Name, sync.IntervalSeconds, sync.AutoSyncPaused)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	s.audit(r.Context(), currentUser(r), "git_repository.settings", "repository", repo.ID, "success", map[string]any{"paused": sync.AutoSyncPaused, "interval_seconds": sync.IntervalSeconds})
	writeJSON(w, 200, sync)
}
func (s *Server) enqueueGitSync(w http.ResponseWriter, r *http.Request) {
	repo, _, gs, ok := s.ownedGitRepository(w, r)
	if !ok || !s.gitEnabled(w) {
		return
	}
	// Accept an empty body or {}, rejecting client-supplied scheduler metadata.
	defer r.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil {
		writeError(w, 400, "invalid sync request")
		return
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj == nil || len(obj) > 0 {
			writeError(w, 400, "Git sync accepts only an empty object")
			return
		}
	}
	job, err := gs.EnqueueGitSync(r.Context(), repo.ID, repo.OwnerID, "manual")
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	s.audit(r.Context(), currentUser(r), "git_repository.sync", "repository", repo.ID, "success", map[string]any{"job_id": job.ID})
	writeJSON(w, 202, publicIndexJob(job))
}

// Internal admission maps can contain every file in a repository. Copy the
// metadata before stripping them so presentation never changes durable quota state.
func publicIndexJob(job domain.IndexJob) domain.IndexJob {
	if job.GitMetadata != nil {
		metadata := *job.GitMetadata
		metadata.IngestSizes = nil
		job.GitMetadata = &metadata
	}
	return job
}
func publicIndexJobs(jobs []domain.IndexJob) []domain.IndexJob {
	if jobs == nil {
		return nil
	}
	out := make([]domain.IndexJob, len(jobs))
	for i, job := range jobs {
		out[i] = publicIndexJob(job)
	}
	return out
}
func (s *Server) deleteGitRepository(w http.ResponseWriter, r *http.Request) {
	repo, _, gs, ok := s.ownedGitRepository(w, r)
	if !ok {
		return
	}
	if err := gs.DeleteGitRepository(r.Context(), repo.ID, repo.OwnerID); err != nil {
		s.gitError(w, r, err)
		return
	}
	if s.cancelGitRepository != nil {
		s.cancelGitRepository(repo.ID)
	}
	s.dropStorageCache(r.Context(), repo.OwnerID)
	s.clearQuotaBlock(r.Context(), repo.OwnerID)
	// DeleteGitRepository refunds the allowance inside the owner transaction.
	s.events.Publish("repository.updated", map[string]any{"owner_id": repo.OwnerID})
	s.audit(r.Context(), currentUser(r), "git_repository.delete", "repository", repo.ID, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) gitRepositoryGraph(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), gitGraphEvalTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	repo, _, _, ok := s.ownedGitRepository(w, r)
	if !ok {
		return
	}
	snap, err := s.gitSnapshot(ctx, repo)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	s.writeProjectGraph(w, r, snap.ID)
}
