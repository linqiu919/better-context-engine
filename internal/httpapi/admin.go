package httpapi

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

func (s *Server) adminOverview(w http.ResponseWriter, r *http.Request) {
	o, err := s.buildOverview(r.Context(), "", true, "")
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, o)
}

func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// Project counts and storage aggregate BCE projects — the same rows the
	// console shows; the legacy repositories table stays empty under
	// MCP-only usage. Today's quota consumption rides along so the user list
	// can render usage against the deployment limits.
	totals, _ := s.indexer.BCEProjectTotals(r.Context())
	usage, _ := s.store.QuotaUsageTodayAll(r.Context())
	type row struct {
		domain.User
		Repositories   int   `json:"repositories"`
		StorageBytes   int64 `json:"storage_bytes"`
		RetrievalToday int64 `json:"retrieval_today"`
		EnhanceToday   int64 `json:"enhance_today"`
		UploadToday    int64 `json:"upload_today"`
	}
	out := make([]row, 0, len(users))
	for _, u := range users {
		x := row{User: s.withAvatar(r.Context(), u), Repositories: totals[u.ID].Projects, StorageBytes: totals[u.ID].StorageBytes}
		if used := usage[u.ID]; used != nil {
			x.RetrievalToday, x.EnhanceToday, x.UploadToday = used["retrieval"], used["enhance"], used["upload"]
		}
		out = append(out, x)
	}
	writeJSON(w, 200, map[string]any{"users": out, "limits": s.quotaSettings(r.Context())})
}

// adminCreateUser opens an account on an administrator's behalf. Username and
// password follow the self-registration rules; the email code, Turnstile and
// the registration switch do not apply (the admin vouches for the account),
// and the optional email skips the sign-up domain allowlist.
func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string      `json:"username"`
		Email    string      `json:"email"`
		Password string      `json:"password"`
		Role     domain.Role `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if !usernameRE.MatchString(username) {
		writeError(w, http.StatusBadRequest, "username must be 3-32 characters (letters, digits, . _ -)")
		return
	}
	email := ""
	if strings.TrimSpace(req.Email) != "" {
		normalized, ok := normalizeEmail(req.Email)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid email address")
			return
		}
		email = normalized
	}
	role := req.Role
	if role == "" {
		role = domain.RoleUser
	}
	if role != domain.RoleAdmin && role != domain.RoleUser {
		writeError(w, http.StatusBadRequest, "invalid role")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.UserByUsername(r.Context(), username); err == nil {
		writeError(w, http.StatusConflict, "username already taken")
		return
	}
	if email != "" {
		if _, err := s.store.UserByEmail(r.Context(), email); err == nil {
			writeError(w, http.StatusConflict, "email already registered")
			return
		}
	}
	now := time.Now()
	user := domain.User{ID: identity.NewID("user"), Username: username, Role: role, PasswordHash: hash, Email: email, AutoPurgeDays: s.defaultAutoPurgeDays(r.Context()), CreatedAt: now, LastActiveAt: now}
	if err := s.store.CreateUser(r.Context(), user); err != nil {
		writeError(w, http.StatusConflict, "username or email already taken")
		return
	}
	s.audit(r.Context(), currentUser(r), "user.create", "user", user.ID, "success", map[string]any{"username": username, "role": role})
	writeJSON(w, http.StatusCreated, user)
}

// adminResetQuota zeroes the target user's counters for the current day,
// restoring today's allowance without touching usage statistics.
func (s *Server) adminResetQuota(w http.ResponseWriter, r *http.Request) {
	target, err := s.store.UserByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "user not found")
		return
	}
	if err := s.store.ResetQuotaUsage(r.Context(), target.ID); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.clearQuotaBlock(r.Context(), target.ID)
	s.dropStorageCache(r.Context(), target.ID)
	s.audit(r.Context(), currentUser(r), "user.quota_reset", "user", target.ID, "success", nil)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	target, err := s.store.UserByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "user not found")
		return
	}
	var req struct {
		Disabled            *bool       `json:"disabled"`
		Role                domain.Role `json:"role"`
		Password            string      `json:"password"`
		Email               *string     `json:"email"` // empty removes it
		QuotaStorageMB      *int        `json:"quota_storage_mb"`
		QuotaDailyRetrieval *int        `json:"quota_daily_retrieval"`
		QuotaDailyEnhance   *int        `json:"quota_daily_enhance"`
		QuotaDailyUpload    *int        `json:"quota_daily_upload"`
		RPMRetrieval        *int        `json:"rpm_retrieval"`
		RPMUpload           *int        `json:"rpm_upload"`
		RPMEnhance          *int        `json:"rpm_enhance"`
	}
	if !decode(w, r, &req) {
		return
	}
	quotaChanged := false
	applyOverride := func(dst *int, v *int, maxV int, name string) bool {
		if v == nil {
			return true
		}
		if *v < 0 || *v > maxV {
			writeError(w, 400, fmt.Sprintf("%s must be 0 (default) or between 1 and %d", name, maxV))
			return false
		}
		if *dst != *v {
			*dst = *v
			quotaChanged = true
		}
		return true
	}
	if !applyOverride(&target.QuotaStorageMB, req.QuotaStorageMB, 1048576, "storage limit (MB)") ||
		!applyOverride(&target.QuotaDailyRetrieval, req.QuotaDailyRetrieval, 1000000, "daily retrieval quota") ||
		!applyOverride(&target.QuotaDailyEnhance, req.QuotaDailyEnhance, 1000000, "daily enhance quota") ||
		!applyOverride(&target.QuotaDailyUpload, req.QuotaDailyUpload, 1000000, "daily upload quota") ||
		!applyOverride(&target.RPMRetrieval, req.RPMRetrieval, 100000, "retrieval RPM") ||
		!applyOverride(&target.RPMUpload, req.RPMUpload, 100000, "upload RPM") ||
		!applyOverride(&target.RPMEnhance, req.RPMEnhance, 100000, "enhance RPM") {
		return
	}
	if req.Disabled != nil {
		if *req.Disabled && target.Role == domain.RoleAdmin {
			writeError(w, http.StatusForbidden, "administrator accounts cannot be disabled")
			return
		}
		target.Disabled = *req.Disabled
	}
	if req.Role != "" {
		if req.Role != domain.RoleAdmin && req.Role != domain.RoleUser {
			writeError(w, 400, "invalid role")
			return
		}
		if target.Role == domain.RoleAdmin && req.Role != domain.RoleAdmin {
			users, err := s.store.ListUsers(r.Context())
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			otherAdmins := 0
			for _, u := range users {
				if u.ID != target.ID && u.Role == domain.RoleAdmin && !u.Disabled {
					otherAdmins++
				}
			}
			if otherAdmins == 0 {
				writeError(w, http.StatusForbidden, "cannot demote the last active administrator")
				return
			}
		}
		target.Role = req.Role
	}
	if req.Password != "" {
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		target.PasswordHash = hash
	}
	oldEmail := target.Email
	if req.Email != nil {
		// As in adminCreateUser: no code to enter and no domain allowlist.
		email, ok := normalizeEmail(*req.Email)
		if !ok && strings.TrimSpace(*req.Email) != "" {
			writeError(w, http.StatusBadRequest, "invalid email address")
			return
		}
		if s.emailTaken(r.Context(), email, target.ID) {
			writeError(w, http.StatusConflict, "email already registered")
			return
		}
		target.Email = email
	}
	if !s.saveUser(w, r, target) {
		return
	}
	if quotaChanged {
		s.clearQuotaBlock(r.Context(), target.ID)
	}
	if target.Disabled || req.Password != "" {
		_ = s.store.DeleteUserSessions(r.Context(), target.ID)
	}
	// A reset takes the account back from whoever holds it, so the ways in
	// that do not need the password go too.
	if req.Password != "" {
		if err := s.store.DeleteUserPasskeys(r.Context(), target.ID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	meta := map[string]any{"disabled": target.Disabled, "role": target.Role}
	if target.Email != oldEmail {
		meta["email"] = map[string]string{"from": oldEmail, "to": target.Email}
	}
	if quotaChanged {
		meta["quota_overrides"] = map[string]int{
			"storage_limit_mb": target.QuotaStorageMB,
			"daily_retrieval":  target.QuotaDailyRetrieval,
			"daily_enhance":    target.QuotaDailyEnhance,
			"daily_upload":     target.QuotaDailyUpload,
			"rpm_retrieval":    target.RPMRetrieval,
			"rpm_upload":       target.RPMUpload,
			"rpm_enhance":      target.RPMEnhance,
		}
	}
	s.audit(r.Context(), currentUser(r), "user.update", "user", target.ID, "success", meta)
	writeJSON(w, 200, s.withAvatar(r.Context(), target))
}

func (s *Server) adminRepositories(w http.ResponseWriter, r *http.Request) {
	repos, err := s.store.ListRepositories(r.Context(), "", true)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"repositories": repos})
}

func (s *Server) adminJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.store.ListJobs(r.Context(), "", true, 250)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"jobs": jobs})
}

func (s *Server) retryJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.JobByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "job not found")
		return
	}
	// A retry is a new job over the repository's current files; retrying one
	// that is still running would race it.
	if !job.Status.Terminal() {
		writeError(w, 409, "job is still "+string(job.Status))
		return
	}
	repo, err := s.store.RepositoryByID(r.Context(), job.RepositoryID)
	if err != nil {
		writeError(w, 404, "repository not found")
		return
	}
	if repo.Paused {
		writeErrorCode(w, 409, errRepositoryPaused, "repository is paused")
		return
	}
	files, _ := s.store.RepositoryFiles(r.Context(), repo.ID)
	inputs := make([]indexer.FileInput, 0, len(files))
	for _, f := range files {
		inputs = append(inputs, indexer.FileInput{Path: f.Path, Content: f.Content})
	}
	newJob, err := s.indexer.SyncRepository(r.Context(), repo, indexer.SyncRequest{Files: inputs, Priority: "bulk"})
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "index_job.retry", "index_job", job.ID, "success", map[string]any{"new_job_id": newJob.ID})
	writeJSON(w, 202, newJob)
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.JobByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "job not found")
		return
	}
	if !job.Status.CanTransition(domain.JobCancelled) {
		writeError(w, 409, "only queued jobs can be cancelled")
		return
	}
	job.Status = domain.JobCancelled
	job.Stage = domain.StageCancelled
	job.CompletedAt = time.Now()
	_ = s.store.UpdateJob(r.Context(), job)
	s.audit(r.Context(), currentUser(r), "index_job.cancel", "index_job", job.ID, "success", nil)
	writeJSON(w, 200, job)
}

func (s *Server) retrievalSettings(ctx context.Context) domain.RetrievalSettings {
	values, _ := s.store.GetSettings(ctx)
	return s.retrievalSettingsFrom(values)
}

// embeddingDimensionsValue resolves the stored optional width: an explicit
// "0" (model default) is kept rather than replaced by the env fallback.
func embeddingDimensionsValue(raw string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v >= 0 {
		return v
	}
	return def
}

// summaryBudgetValue resolves the stored summary_budget: explicit "0" is a
// valid value (rule-descriptions only), so the usual getInt "positive or
// default" pattern does not apply.
func summaryBudgetValue(raw string) int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v >= 0 {
		return v
	}
	return indexer.DefaultSummaryBudget
}

func (s *Server) getRetrievalSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.configState(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, s.redactRetrievalSettings(st.versioned()))
}

// testRetrievalSettings probes one model card's unsaved form values against
// the live providers; nothing is persisted. Failures are reported per check
// in a 200 body — only a malformed request is an HTTP error.
func (s *Server) testRetrievalSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target   string                   `json:"target"`
		Settings domain.RetrievalSettings `json:"settings"`
		KeyEdits map[string]apiKeyEdit    `json:"key_edits"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	if len(req.KeyEdits) > 0 {
		var err error
		if ctx, err = s.withKeyEdits(ctx, &req.Settings, req.KeyEdits); err != nil {
			writeConfigError(w, err)
			return
		}
	}
	var checks []indexer.ModelCheck
	switch req.Target {
	case "semantic":
		checks = s.indexer.TestSemanticModels(ctx, req.Settings)
	case "language":
		if err := validateOverrides(req.Settings); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		checks = append(s.indexer.TestLanguageModels(ctx, req.Settings), s.indexer.TestQueryHelpers(ctx, req.Settings)...)
	case "organizer":
		checks = s.indexer.TestOrganizer(ctx, req.Settings)
	default:
		writeError(w, 400, "target must be semantic, language or organizer")
		return
	}
	ok := true
	for _, c := range checks {
		ok = ok && c.OK
	}
	status := "success"
	if !ok {
		status = "failure"
	}
	s.audit(r.Context(), currentUser(r), "retrieval_settings.test", "system", req.Target, status, map[string]any{"checks": checks})
	writeJSON(w, 200, map[string]any{"ok": ok, "checks": checks})
}

func (s *Server) updateRetrievalSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := s.configState(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	req := newRetrievalPatch(st.settings)
	if !decode(w, r, &req) {
		return
	}
	if req.Version != "" && req.Version != st.version() {
		writeError(w, http.StatusConflict, "the configuration was changed elsewhere since this page was loaded; reload the page and make your changes again")
		return
	}
	current, err := req.apply(st.settings)
	if err == nil {
		err = s.applyKeyEdits(&current, req.KeyEdits)
	}
	if err == nil {
		err = s.settleKeys(st, &current, req)
	}
	if err != nil {
		writeConfigError(w, err)
		return
	}
	// The console saves every field, so later environment changes do not alter
	// a configuration an administrator has saved.
	values := retrievalValues(current)
	values["embedding_api_key"] = current.EmbeddingAPIKey
	values["reranker_api_key"] = current.RerankerAPIKey
	values["enhancer_api_key"] = current.EnhancerAPIKey
	values["organizer_api_key"] = current.OrganizerAPIKey
	p, err := s.propose(st, values)
	if err != nil {
		writeConfigError(w, err)
		return
	}
	user := currentUser(r)
	meta := map[string]any{"embedding_model": current.EmbeddingModel, "reranker_model": current.RerankerModel}
	if len(p.changes) == 0 && len(p.keysChanged()) == 0 {
		if err := s.store.SetSettings(ctx, values); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		s.indexer.InvalidateSettingsCache()
	} else {
		rev, err := s.saveProposal(ctx, p, domain.ConfigRevision{Source: "console", Action: "set", ActorID: user.ID, Actor: user.Username})
		if err != nil {
			writeConfigError(w, err)
			return
		}
		meta["revision"] = rev.ID
	}
	s.audit(ctx, user, "retrieval_settings.update", "system", "retrieval", "success", meta)
	writeJSON(w, 200, s.redactRetrievalSettings(p.to.versioned()))
}

const auditPageSize = 250

// auditLog returns one batch of audit events, newest first, starting at offset.
func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	offset, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("offset"), "0"))
	if err != nil || offset < 0 {
		writeError(w, 400, "offset must be a non-negative number")
		return
	}
	// One extra row tells whether older events remain.
	events, err := s.store.ListAudit(r.Context(), auditPageSize+1, offset)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	more := len(events) > auditPageSize
	writeJSON(w, 200, map[string]any{"events": events[:min(len(events), auditPageSize)], "more": more})
}
