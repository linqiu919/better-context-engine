package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

const (
	maxGitSyncPerMinute = 3
	gitSyncLease        = 10 * time.Minute
	gitSyncPollInterval = 30 * time.Second
	gitUploadChunkSize  = 200
)

var allowedSyncIntervals = []int{0, 60, 360, 1440}

type gitProjectInput struct {
	RemoteURL           string `json:"remote_url"`
	AuthType            string `json:"auth_type"`
	Token               string `json:"token"`
	ClearCredential     bool   `json:"clear_credential"`
	SyncIntervalMin     int    `json:"sync_interval_min"`
	EnableWebhook       bool   `json:"enable_webhook"`
	RotateWebhookSecret bool   `json:"rotate_webhook_secret"`
	DisableWebhook      bool   `json:"disable_webhook"`
}

type managedProjectResponse struct {
	domain.ManagedProject
	WebhookSecret string `json:"webhook_secret,omitempty"`
}

func (s *Server) gitPolicy() gitsync.Policy {
	return gitsync.Policy{
		AllowedHosts:      gitsync.ParseAllowedHosts(s.config.GitAllowedHosts),
		AllowPrivateHosts: s.config.GitAllowPrivateHosts,
		AllowHTTP:         s.config.GitAllowHTTP,
		MaxRepoMB:         s.config.GitMaxRepoMB,
		Timeout:           s.config.GitSyncTimeout,
	}
}

func (s *Server) gitPolicyView(user domain.User) map[string]any {
	p := s.gitPolicy()
	hosts := p.AllowedHosts
	if hosts == nil {
		hosts = []string{}
	}
	return map[string]any{
		"can_create_git":      user.Role == domain.RoleAdmin || len(hosts) > 0,
		"allow_http":          p.AllowHTTP,
		"allow_private_hosts": p.AllowPrivateHosts,
		"allowed_hosts":       hosts,
	}
}

func (s *Server) wakeGitSync() {
	if s.gitWake == nil {
		return
	}
	select {
	case s.gitWake <- struct{}{}:
	default:
	}
}

func nextSyncTime(intervalMin int, from time.Time) *time.Time {
	if intervalMin <= 0 {
		return nil
	}
	t := from.Add(time.Duration(intervalMin) * time.Minute)
	return &t
}

func writeGitPolicyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gitsync.ErrHostPolicyForbidden):
		writeErrorCode(w, http.StatusForbidden, errGitForbidden, err.Error())
	case errors.Is(err, gitsync.ErrHostNotAllowed),
		errors.Is(err, gitsync.ErrPrivateHostBlocked),
		errors.Is(err, gitsync.ErrMetadataBlocked),
		errors.Is(err, gitsync.ErrHTTPNotAllowed):
		writeErrorCode(w, http.StatusBadRequest, errGitInvalidURL, err.Error())
	default:
		writeErrorCode(w, http.StatusBadRequest, errGitInvalidURL, err.Error())
	}
}

func normalizeGitAuth(authType, token string) (string, string, error) {
	at := strings.TrimSpace(strings.ToLower(authType))
	if at == "" {
		if strings.TrimSpace(token) != "" {
			at = domain.GitAuthPAT
		} else {
			at = domain.GitAuthNone
		}
	}
	switch at {
	case domain.GitAuthNone:
		return domain.GitAuthNone, "", nil
	case domain.GitAuthPAT:
		return domain.GitAuthPAT, strings.TrimSpace(token), nil
	default:
		return "", "", errors.New("unsupported auth type")
	}
}

func (s *Server) createManagedGitProject(w http.ResponseWriter, r *http.Request, name, branch string, input gitProjectInput) {
	user := currentUser(r)
	if err := gitsync.ValidateBranch(branch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	remoteURL, err := s.gitPolicy().ValidateURL(input.RemoteURL, user.Role == domain.RoleAdmin)
	if err != nil {
		writeGitPolicyError(w, err)
		return
	}
	if !slices.Contains(allowedSyncIntervals, input.SyncIntervalMin) {
		writeError(w, http.StatusBadRequest, "invalid sync interval")
		return
	}
	authType, token, err := normalizeGitAuth(input.AuthType, input.Token)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if authType == domain.GitAuthPAT && token == "" {
		writeError(w, http.StatusBadRequest, "access token is required when authentication is enabled")
		return
	}
	now := time.Now()
	var webhookSecret string
	if input.EnableWebhook {
		webhookSecret = identity.NewToken(24)
	}
	reqAt := now
	project := domain.ManagedProject{
		BCEProject: domain.BCEProject{Name: name, Branch: branch, OwnerID: user.ID, OwnerUsername: user.Username, UpdatedAt: now},
		ID:         identity.NewID("mp"), Kind: "managed", CreatedAt: now,
	}
	gitCfg := domain.ManagedProjectGit{
		ProjectID:       project.ID,
		RemoteURL:       remoteURL,
		AuthType:        authType,
		Credential:      token,
		HasCredential:   token != "",
		WebhookSecret:   webhookSecret,
		HasWebhook:      webhookSecret != "",
		SyncIntervalMin: input.SyncIntervalMin,
		Status:          domain.GitSyncQueued,
		NextSyncAt:      nextSyncTime(input.SyncIntervalMin, now),
		SyncRequestedAt: &reqAt,
	}
	if err := s.store.CreateManagedProjectWithGit(r.Context(), project, gitCfg); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "a managed project with this name and branch already exists")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	sanitized := gitCfg
	sanitized.Credential, sanitized.WebhookSecret = "", ""
	project.Git = &sanitized
	s.audit(r.Context(), user, "managed_project.create", "managed_project", project.ID, "success", map[string]any{
		"name": domain.BCEProjectLabel(name, branch), "source": "git", "remote_url": remoteURL,
	})
	s.wakeGitSync()
	s.events.Publish("project.sync", map[string]any{"user_id": user.ID, "project_id": project.ID, "status": domain.GitSyncQueued})
	writeJSON(w, http.StatusCreated, managedProjectResponse{ManagedProject: project, WebhookSecret: webhookSecret})
}

func (s *Server) updateManagedProjectGit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Branch string `json:"branch"`
		gitProjectInput
	}
	if !decode(w, r, &req) {
		return
	}
	user := currentUser(r)
	id := r.PathValue("id")
	existing, err := s.store.ManagedProjectByID(r.Context(), user.ID, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	if existing.Git == nil {
		writeError(w, http.StatusBadRequest, "this project is not configured for remote Git sync")
		return
	}
	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		branch = existing.Branch
	}
	if err := gitsync.ValidateBranch(branch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	remoteURL := existing.Git.RemoteURL
	if strings.TrimSpace(req.RemoteURL) != "" {
		var verr error
		remoteURL, verr = s.gitPolicy().ValidateURL(req.RemoteURL, user.Role == domain.RoleAdmin)
		if verr != nil {
			writeGitPolicyError(w, verr)
			return
		}
	}
	if !slices.Contains(allowedSyncIntervals, req.SyncIntervalMin) {
		writeError(w, http.StatusBadRequest, "invalid sync interval")
		return
	}
	authType, token, err := normalizeGitAuth(req.AuthType, req.Token)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updateCred := false
	switch {
	case authType == domain.GitAuthNone || req.ClearCredential:
		authType = domain.GitAuthNone
		token = ""
		updateCred = true
	case token != "":
		updateCred = true
	case !existing.Git.HasCredential:
		writeError(w, http.StatusBadRequest, "access token is required when authentication is enabled")
		return
	}
	updateWebhook := false
	var newWebhookSecret string
	switch {
	case req.DisableWebhook:
		updateWebhook = true
		newWebhookSecret = ""
	case req.RotateWebhookSecret || (req.EnableWebhook && !existing.Git.HasWebhook):
		updateWebhook = true
		newWebhookSecret = identity.NewToken(24)
	}
	nextAt := nextSyncTime(req.SyncIntervalMin, time.Now())
	updated, err := s.store.UpdateManagedProjectGit(r.Context(), user.ID, id, branch, domain.ManagedProjectGit{
		ProjectID:       id,
		RemoteURL:       remoteURL,
		AuthType:        authType,
		Credential:      token,
		WebhookSecret:   newWebhookSecret,
		SyncIntervalMin: req.SyncIntervalMin,
		NextSyncAt:      nextAt,
	}, updateCred, updateWebhook)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "a managed project with this name and branch already exists")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), user, "managed_project.git_update", "managed_project", id, "success", map[string]any{
		"branch": branch, "remote_url": remoteURL, "sync_interval_min": req.SyncIntervalMin,
	})
	if branch != existing.Branch || remoteURL != existing.Git.RemoteURL {
		if err := s.store.RequestManagedGitSync(r.Context(), id); err == nil {
			s.wakeGitSync()
			if updated.Git != nil && updated.Git.Status != domain.GitSyncRunning {
				updated.Git.Status = domain.GitSyncQueued
			}
			s.events.Publish("project.sync", map[string]any{"user_id": user.ID, "project_id": id, "status": domain.GitSyncQueued})
		}
	}
	writeJSON(w, http.StatusOK, managedProjectResponse{ManagedProject: updated, WebhookSecret: newWebhookSecret})
}

func (s *Server) syncManagedProject(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	id := r.PathValue("id")
	project, err := s.store.ManagedProjectByID(r.Context(), user.ID, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	if project.Git == nil {
		writeError(w, http.StatusBadRequest, "this project is not configured for remote Git sync")
		return
	}
	if user.Role != domain.RoleAdmin && !s.allowRPM(r.Context(), user.ID, "git_sync", maxGitSyncPerMinute) {
		setRetryAfter(w, s.rpmRetryAfter(time.Now()))
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("rate limit exceeded: at most %d sync requests per minute, please retry later", maxGitSyncPerMinute))
		return
	}
	if err := s.store.RequestManagedGitSync(r.Context(), id); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.wakeGitSync()
	s.audit(r.Context(), user, "managed_project.sync", "managed_project", id, "success", nil)
	s.events.Publish("project.sync", map[string]any{"user_id": user.ID, "project_id": id, "status": domain.GitSyncQueued})
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "status": domain.GitSyncQueued})
}

// gitWebhook triggers an asynchronous remote Git sync from GitHub, Gitea or
// GitLab push webhooks. Mounted on the top-level mux outside /api/v1 Session
// and CSRF middleware and authenticated solely by the per-project HMAC/token.
func (s *Server) gitWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusNotFound, "webhook not found")
		return
	}
	project, gitCfg, err := s.store.ManagedProjectGitByID(r.Context(), id)
	if err != nil || gitCfg.WebhookSecret == "" {
		writeError(w, http.StatusNotFound, "webhook not found")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid webhook payload")
		return
	}
	if !verifyWebhookAuth(r, body, gitCfg.WebhookSecret) {
		writeError(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}
	if strings.EqualFold(r.Header.Get("X-GitHub-Event"), "ping") {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pong": true})
		return
	}
	var payload struct {
		Ref string `json:"ref"`
	}
	if len(body) > 0 && json.Unmarshal(body, &payload) == nil && payload.Ref != "" {
		want := "refs/heads/" + project.Branch
		if payload.Ref != want {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
			return
		}
	}
	if err := s.store.RequestManagedGitSync(r.Context(), id); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.wakeGitSync()
	s.events.Publish("project.sync", map[string]any{"user_id": project.OwnerID, "project_id": id, "status": domain.GitSyncQueued})
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "queued": true})
}

func verifyWebhookAuth(r *http.Request, body []byte, secret string) bool {
	if sig := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256")); sig != "" {
		gotHex := strings.TrimPrefix(sig, "sha256=")
		got, err := hex.DecodeString(gotHex)
		if err != nil {
			return false
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(body)
		return hmac.Equal(got, mac.Sum(nil))
	}
	if tok := strings.TrimSpace(r.Header.Get("X-Gitlab-Token")); tok != "" {
		return subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1
	}
	return false
}

// gitSyncLoop runs one remote Git sync at a time so cloning can never compete
// with online retrieval for the 2-core host or exceed the container memory cap.
func (s *Server) gitSyncLoop() {
	ticker := time.NewTicker(gitSyncPollInterval)
	defer ticker.Stop()
	for {
		for {
			if s.stopCtx.Err() != nil {
				return
			}
			project, gitCfg, ok, err := s.store.ClaimNextManagedGitSync(s.stopCtx, gitSyncLease)
			if err != nil {
				if s.stopCtx.Err() == nil {
					s.logger.Warn("git sync: claim failed", "error", err)
				}
				break
			}
			if !ok {
				break
			}
			s.runOneGitSync(s.stopCtx, project, gitCfg)
		}
		select {
		case <-s.gitWake:
		case <-ticker.C:
		case <-s.stopCtx.Done():
			return
		}
	}
}

func (s *Server) runOneGitSync(ctx context.Context, project domain.ManagedProject, gitCfg domain.ManagedProjectGit) {
	started := time.Now()
	finish := func(status, errMsg string) {
		nextAt := nextSyncTime(gitCfg.SyncIntervalMin, time.Now())
		if err := s.store.FinishManagedGitSync(context.WithoutCancel(ctx), project.ID, status, errMsg, nextAt); err != nil {
			s.logger.Warn("git sync: finish update failed", "project", project.ID, "error", err)
		}
		s.events.Publish("project.sync", map[string]any{"user_id": project.OwnerID, "project_id": project.ID, "status": status})
	}
	fail := func(err error) {
		msg := gitsync.Redact(err.Error(), gitCfg.Credential)
		s.logger.Warn("git sync failed", "project", project.ID, "owner", project.OwnerUsername, "error", msg)
		finish(domain.GitSyncError, msg)
	}

	user, err := s.store.UserByID(ctx, project.OwnerID)
	if err != nil || user.Disabled {
		fail(errors.New("project owner is disabled or missing"))
		return
	}
	policy := s.gitPolicy()
	if _, err := policy.ValidateURL(gitCfg.RemoteURL, user.Role == domain.RoleAdmin); err != nil {
		fail(err)
		return
	}
	req := gitsync.Request{
		RemoteURL:  gitCfg.RemoteURL,
		Branch:     project.Branch,
		AuthType:   gitCfg.AuthType,
		Credential: gitCfg.Credential,
		Policy:     policy,
	}

	// Lightweight ls-remote short-circuit: skip cloning when the branch tip is
	// unchanged and a published snapshot already exists.
	head, err := gitsync.ProbeHead(ctx, req)
	if err != nil {
		fail(err)
		return
	}
	if head != "" && head == project.Commit && project.SnapshotID != "" {
		finish(domain.GitSyncIdle, "")
		return
	}

	checkout, err := gitsync.CloneAndScan(ctx, req)
	if err != nil {
		fail(err)
		return
	}
	defer checkout.Close()

	names := make([]string, len(checkout.Files))
	fileByName := make(map[string]gitsync.ScannedFile, len(checkout.Files))
	for i, f := range checkout.Files {
		names[i] = f.BlobName
		fileByName[f.BlobName] = f
	}

	// Bail out early if the user deleted the project while cloning so we do
	// not ingest blobs for a gone project.
	if _, err := s.store.ManagedProjectByID(ctx, user.ID, project.ID); err != nil {
		return
	}

	// Enforce the owner's storage ceiling against the net new encrypted bytes
	// this sync would add (mirroring batchUpload accounting).
	var incoming int64
	if user.Role != domain.RoleAdmin {
		q := s.quotaSettings(ctx)
		if q.StorageLimitMB > 0 {
			held, err := s.store.UserHeldBlobNames(ctx, user.ID, names)
			if err != nil {
				fail(err)
				return
			}
			for _, f := range checkout.Files {
				if !held[f.BlobName] {
					incoming += store.EstimatedStoredSize(f.RawBytes)
				}
			}
			limit := int64(q.StorageLimitMB) * 1024 * 1024
			if s.userStorageBytes(ctx, user.ID)+incoming > limit {
				fail(fmt.Errorf("storage limit exceeded (%d MB); remove projects or ask an administrator to raise the limit", q.StorageLimitMB))
				return
			}
		}
	}

	// Upload only blobs not yet in the content-addressed store, reading files
	// from disk in small chunks so memory stays flat on large repositories.
	existing, err := s.store.ExistingBlobNames(ctx, names)
	if err != nil {
		fail(err)
		return
	}
	missing := make([]string, 0)
	for _, name := range names {
		if !existing[name] {
			missing = append(missing, name)
		}
	}
	uploaded := 0
	for start := 0; start < len(missing); start += gitUploadChunkSize {
		end := start + gitUploadChunkSize
		if end > len(missing) {
			end = len(missing)
		}
		batch := make([]indexer.FileInput, 0, end-start)
		for _, name := range missing[start:end] {
			f := fileByName[name]
			normPath, content, err := checkout.ReadFile(f.RelPath)
			if err != nil {
				fail(err)
				return
			}
			batch = append(batch, indexer.FileInput{Path: normPath, Content: content})
		}
		if _, err := s.indexer.UploadBlobs(ctx, batch); err != nil {
			fail(err)
			return
		}
		uploaded += len(batch)
	}

	snapID, err := s.indexer.PublishSnapshot(ctx, names)
	if err != nil {
		fail(err)
		return
	}
	prev, _, err := s.store.PublishManagedProject(ctx, user.ID, project.ID, snapID, checkout.Commit)
	if err != nil {
		fail(err)
		return
	}
	rollback := func() {
		if prev.SnapshotID == snapID {
			return
		}
		// Detached: server shutdown must not leave the project pointing at a
		// snapshot whose blobs were purged concurrently.
		if rerr := s.store.RestoreManagedProject(context.WithoutCancel(ctx), user.ID, project.ID, snapID, prev.SnapshotID, prev.Commit, prev.PublishedAt); rerr != nil {
			s.logger.Warn("git sync publish rollback failed", "user", user.Username, "project", project.ID, "error", rerr)
		}
	}
	// Guard against a concurrent project deletion sweeping overlapping blobs.
	if _, err := s.store.SnapshotByID(ctx, snapID); errors.Is(err, store.ErrNotFound) {
		if _, err := s.indexer.PublishSnapshot(ctx, names); err != nil {
			rollback()
			fail(err)
			return
		}
	} else if err != nil {
		rollback()
		fail(err)
		return
	}
	if stillMissing, err := s.missingBlobs(ctx, names); err != nil || len(stillMissing) > 0 {
		rollback()
		if err != nil {
			fail(err)
		} else {
			fail(errors.New("some files were purged concurrently during sync; retry sync"))
		}
		return
	}

	if incoming > 0 {
		_ = s.store.AddQuotaUsage(ctx, user.ID, "upload_bytes", incoming)
	}
	s.indexer.EnsureEmbeddingsAsync(names)
	s.dropStorageCache(ctx, user.ID)
	s.events.Publish("project.published", map[string]any{"user_id": user.ID, "project_id": project.ID, "snapshot_id": snapID})
	s.audit(ctx, user, "managed_project.git_sync", "managed_project", project.ID, "success", map[string]any{
		"commit": checkout.Commit, "files": len(names), "uploaded": uploaded, "duration_ms": time.Since(started).Milliseconds(),
	})
	s.logger.Info("git sync published", "project", project.ID, "owner", user.Username, "files", len(names), "uploaded", uploaded, "ms", time.Since(started).Milliseconds())
	finish(domain.GitSyncIdle, "")
}
