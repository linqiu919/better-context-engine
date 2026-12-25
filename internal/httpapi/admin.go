package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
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
		x := row{User: u, Repositories: totals[u.ID].Projects, StorageBytes: totals[u.ID].StorageBytes}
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
	user := domain.User{ID: identity.NewID("user"), Username: username, Role: role, PasswordHash: hash, Email: email, AutoPurgeDays: domain.DefaultAutoPurgeDays, CreatedAt: now, LastActiveAt: now}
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
	if err := s.store.UpdateUser(r.Context(), target); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if quotaChanged {
		s.clearQuotaBlock(r.Context(), target.ID)
	}
	if target.Disabled || req.Password != "" {
		_ = s.store.DeleteUserSessions(r.Context(), target.ID)
	}
	meta := map[string]any{"disabled": target.Disabled, "role": target.Role}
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
	writeJSON(w, 200, target)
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
	get := func(key, def string) string {
		if v := values[key]; v != "" {
			return v
		}
		return def
	}
	getInt := func(key string, def int) int {
		v, _ := strconv.Atoi(values[key])
		if v > 0 {
			return v
		}
		return def
	}
	getBool := func(key string, def bool) bool {
		if values[key] == "" {
			return def
		}
		v, _ := strconv.ParseBool(values[key])
		return v
	}
	return domain.RetrievalSettings{
		RRFWeights:               indexer.RRFWeightsValue(values["rrf_weights"]),
		EmbeddingProvider:        get("embedding_provider", s.config.EmbeddingProvider),
		EmbeddingURL:             get("embedding_url", s.config.EmbeddingURL),
		EmbeddingModel:           get("embedding_model", s.config.EmbeddingModel),
		EmbeddingDimensions:      embeddingDimensionsValue(values["embedding_dimensions"], s.config.EmbeddingDimensions),
		EmbeddingInputType:       getBool("embedding_input_type", false),
		EmbeddingDimensionsField: indexer.NormalizeEmbeddingDimensionsField(values["embedding_dimensions_field"]),
		VectorCoarseMode:         indexer.NormalizeVectorCoarseMode(values["vector_coarse_mode"]),
		VectorCoarseN:            indexer.VectorCoarseNValue(values["vector_coarse_n"]),
		RerankerEnabled:          getBool("reranker_enabled", true),
		RerankerModel:            get("reranker_model", s.config.RerankerModel),
		RerankerTopK:             getInt("reranker_top_k", s.config.RerankerTopK),
		RerankerSeparate:         getBool("reranker_separate", false),
		RerankerURL:              strings.TrimSpace(values["reranker_url"]),
		RerankerAPIKey:           values["reranker_api_key"],
		EnhancerProvider:         get("enhancer_provider", "openai-compatible"),
		EnhancerURL:              get("enhancer_url", s.config.EnhancerURL),
		EnhancerModel:            get("enhancer_model", s.config.EnhancerModel),
		SummaryModel:             get("summary_model", s.config.SummaryModel),
		EnhancerOverrides:        values["enhancer_overrides"],
		SummaryOverrides:         values["summary_overrides"],
		SummaryBudget:            summaryBudgetValue(values["summary_budget"]),
		EnhancerProviders:        indexer.ParseProviderList(values["enhancer_providers"]),
		EnhancerReasoningEffort:  strings.TrimSpace(values["enhancer_reasoning_effort"]),
		EnhancerReasoningTokens:  indexer.ReasoningTokensValue(values["enhancer_reasoning_tokens"]),
		EmbeddingAPIKey:          values["embedding_api_key"],
		EnhancerAPIKey:           values["enhancer_api_key"],
		UpdatedAt:                time.Now(),
	}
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

func maskAPIKeys(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		k := strings.TrimSpace(line)
		if k == "" {
			continue
		}
		r := []rune(k)
		if len(r) <= 12 {
			out = append(out, "••••••••")
		} else {
			out = append(out, string(r[:4])+"••••••••"+string(r[len(r)-4:]))
		}
	}
	return strings.Join(out, "\n")
}

// redactRetrievalSettings strips plaintext API keys from HTTP responses while
// preserving masked per-line previews so the console never exposes secrets in
// network payloads or the DOM.
func redactRetrievalSettings(cfg domain.RetrievalSettings) domain.RetrievalSettings {
	cfg.EmbeddingAPIKeyMasked = maskAPIKeys(cfg.EmbeddingAPIKey)
	cfg.RerankerAPIKeyMasked = maskAPIKeys(cfg.RerankerAPIKey)
	cfg.RerankerAPIKey = ""
	cfg.EnhancerAPIKeyMasked = maskAPIKeys(cfg.EnhancerAPIKey)
	cfg.EmbeddingAPIKey = ""
	cfg.EnhancerAPIKey = ""
	return cfg
}

func (s *Server) getRetrievalSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, redactRetrievalSettings(s.retrievalSettings(r.Context())))
}

// testRetrievalSettings probes one model card's unsaved form values against
// the live providers; nothing is persisted. Failures are reported per check
// in a 200 body — only a malformed request is an HTTP error.
func (s *Server) testRetrievalSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target   string                   `json:"target"`
		Settings domain.RetrievalSettings `json:"settings"`
	}
	if !decode(w, r, &req) {
		return
	}
	var checks []indexer.ModelCheck
	switch req.Target {
	case "semantic":
		checks = s.indexer.TestSemanticModels(r.Context(), req.Settings)
	case "language":
		if err := validateOverrides(req.Settings); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		checks = s.indexer.TestLanguageModels(r.Context(), req.Settings)
	default:
		writeError(w, 400, "target must be semantic or language")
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

func validateOverrides(rs domain.RetrievalSettings) error {
	if _, err := indexer.ParseChatOverrides(rs.EnhancerOverrides); err != nil {
		return fmt.Errorf("enhancer_overrides: %w", err)
	}
	if _, err := indexer.ParseChatOverrides(rs.SummaryOverrides); err != nil {
		return fmt.Errorf("summary_overrides: %w", err)
	}
	return nil
}

func (s *Server) updateRetrievalSettings(w http.ResponseWriter, r *http.Request) {
	current := s.retrievalSettings(r.Context())
	// summary_budget needs present/absent detection: 0 is a meaningful value
	// (LLM tier off), so the shadowing pointer distinguishes it from omitted.
	var req struct {
		domain.RetrievalSettings
		EnhancerOverrides *string `json:"enhancer_overrides"`
		SummaryOverrides  *string `json:"summary_overrides"`
		SummaryBudget     *int    `json:"summary_budget"`
		// Optional width: 0 clears it back to the model default.
		EmbeddingDimensions      *int    `json:"embedding_dimensions"`
		EmbeddingInputType       *bool   `json:"embedding_input_type"`
		EmbeddingDimensionsField *string `json:"embedding_dimensions_field"`
		VectorCoarseMode         *string `json:"vector_coarse_mode"`
		VectorCoarseN            *int    `json:"vector_coarse_n"`
		// The dedicated keys also need present/absent detection: submitting an
		// explicit empty string clears the override back to the fallback key.
		EmbeddingAPIKey *string `json:"embedding_api_key"`
		RerankerAPIKey  *string `json:"reranker_api_key"`
		// nil = omitted (keep); "" clears the separate reranker endpoint.
		RerankerURL    *string `json:"reranker_url"`
		EnhancerAPIKey *string `json:"enhancer_api_key"`
		// nil = omitted (keep), [] = clear the OpenRouter provider list.
		EnhancerProviders *[]string `json:"enhancer_providers"`
		// "" (auto) and 0 are valid values, so both need present/absent too.
		EnhancerReasoningEffort *string `json:"enhancer_reasoning_effort"`
		EnhancerReasoningTokens *int    `json:"enhancer_reasoning_tokens"`
	}
	// A weights-only PATCH must also preserve the reranker switches.
	req.RerankerEnabled = current.RerankerEnabled
	req.RerankerSeparate = current.RerankerSeparate
	req.RRFWeights = current.RRFWeights
	if !decode(w, r, &req) {
		return
	}
	if !req.RRFWeights.Valid() {
		writeError(w, 400, "RRF weights must be non-negative and at least one must be positive")
		return
	}
	current.RRFWeights = req.RRFWeights
	if req.EmbeddingProvider != "" {
		current.EmbeddingProvider = req.EmbeddingProvider
	}
	if req.EmbeddingURL != "" {
		current.EmbeddingURL = req.EmbeddingURL
	}
	if req.EmbeddingModel != "" {
		current.EmbeddingModel = req.EmbeddingModel
	}
	if req.EmbeddingDimensions != nil {
		current.EmbeddingDimensions = *req.EmbeddingDimensions
	}
	if req.EmbeddingInputType != nil {
		current.EmbeddingInputType = *req.EmbeddingInputType
	}
	if req.EmbeddingDimensionsField != nil {
		current.EmbeddingDimensionsField = strings.TrimSpace(*req.EmbeddingDimensionsField)
	}
	if req.VectorCoarseMode != nil {
		current.VectorCoarseMode = strings.TrimSpace(*req.VectorCoarseMode)
	}
	if req.VectorCoarseN != nil {
		current.VectorCoarseN = *req.VectorCoarseN
	}
	current.RerankerEnabled = req.RerankerEnabled
	current.RerankerSeparate = req.RerankerSeparate
	if req.RerankerURL != nil {
		current.RerankerURL = strings.TrimSpace(*req.RerankerURL)
	}
	if req.RerankerAPIKey != nil {
		current.RerankerAPIKey = *req.RerankerAPIKey
	}
	if req.RerankerModel != "" {
		current.RerankerModel = req.RerankerModel
	}
	if req.RerankerTopK > 0 {
		current.RerankerTopK = req.RerankerTopK
	}
	if req.EnhancerProvider != "" {
		current.EnhancerProvider = req.EnhancerProvider
	}
	if req.EnhancerURL != "" {
		current.EnhancerURL = req.EnhancerURL
	}
	if req.EnhancerModel != "" {
		current.EnhancerModel = req.EnhancerModel
	}
	if req.SummaryModel != "" {
		current.SummaryModel = req.SummaryModel
	}
	if req.EnhancerOverrides != nil {
		current.EnhancerOverrides = *req.EnhancerOverrides
	}
	if req.SummaryOverrides != nil {
		current.SummaryOverrides = *req.SummaryOverrides
	}
	if err := validateOverrides(current); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	current.EnhancerOverrides = strings.TrimSpace(current.EnhancerOverrides)
	current.SummaryOverrides = strings.TrimSpace(current.SummaryOverrides)
	if req.SummaryBudget != nil {
		current.SummaryBudget = *req.SummaryBudget
	}
	if req.EmbeddingAPIKey != nil {
		current.EmbeddingAPIKey = *req.EmbeddingAPIKey
	}
	if req.EnhancerAPIKey != nil {
		current.EnhancerAPIKey = *req.EnhancerAPIKey
	}
	if req.EnhancerProviders != nil {
		current.EnhancerProviders = indexer.ParseProviderList(strings.Join(*req.EnhancerProviders, ","))
	}
	if req.EnhancerReasoningEffort != nil {
		current.EnhancerReasoningEffort = strings.TrimSpace(*req.EnhancerReasoningEffort)
	}
	if req.EnhancerReasoningTokens != nil {
		current.EnhancerReasoningTokens = *req.EnhancerReasoningTokens
	}
	if (current.EmbeddingDimensions != 0 && (current.EmbeddingDimensions < 128 || current.EmbeddingDimensions > 8192)) || current.RerankerTopK < 1 || current.RerankerTopK > 200 {
		writeError(w, 400, "invalid model dimensions or reranker top-k")
		return
	}
	if !slices.Contains(indexer.EmbeddingDimensionsFields, current.EmbeddingDimensionsField) {
		writeError(w, 400, "embedding dimensions field must be dimensions or output_dimension")
		return
	}
	if !slices.Contains(indexer.VectorCoarseModes, current.VectorCoarseMode) {
		writeError(w, 400, "vector coarse mode must be on, shadow or off")
		return
	}
	if current.VectorCoarseN < indexer.MinVectorCoarseN || current.VectorCoarseN > indexer.MaxVectorCoarseN {
		writeError(w, 400, fmt.Sprintf("vector coarse candidates must be between %d and %d", indexer.MinVectorCoarseN, indexer.MaxVectorCoarseN))
		return
	}
	if current.RerankerEnabled && current.RerankerSeparate && current.RerankerURL == "" {
		writeError(w, 400, "a separate reranker needs its own service URL")
		return
	}
	if current.SummaryBudget < 0 || current.SummaryBudget > 500 {
		writeError(w, 400, "summary budget must be between 0 and 500")
		return
	}
	if !slices.Contains(indexer.ReasoningEfforts, current.EnhancerReasoningEffort) {
		writeError(w, 400, "reasoning effort must be one of minimal, low, medium, high or empty (auto)")
		return
	}
	if current.EnhancerReasoningTokens < 0 || current.EnhancerReasoningTokens > 8192 {
		writeError(w, 400, "reasoning tokens must be between 0 and 8192")
		return
	}
	weights, err := json.Marshal(current.RRFWeights)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	values := map[string]string{
		"rrf_weights":                string(weights),
		"embedding_provider":         current.EmbeddingProvider,
		"embedding_url":              current.EmbeddingURL,
		"embedding_model":            current.EmbeddingModel,
		"embedding_dimensions":       strconv.Itoa(current.EmbeddingDimensions),
		"embedding_input_type":       strconv.FormatBool(current.EmbeddingInputType),
		"embedding_dimensions_field": current.EmbeddingDimensionsField,
		"vector_coarse_mode":         current.VectorCoarseMode,
		"vector_coarse_n":            strconv.Itoa(current.VectorCoarseN),
		"reranker_enabled":           strconv.FormatBool(current.RerankerEnabled),
		"reranker_model":             current.RerankerModel,
		"reranker_top_k":             strconv.Itoa(current.RerankerTopK),
		"reranker_separate":          strconv.FormatBool(current.RerankerSeparate),
		"reranker_url":               current.RerankerURL,
		"reranker_api_key":           current.RerankerAPIKey,
		"enhancer_provider":          current.EnhancerProvider,
		"enhancer_url":               current.EnhancerURL,
		"enhancer_model":             current.EnhancerModel,
		"summary_model":              current.SummaryModel,
		"enhancer_overrides":         current.EnhancerOverrides,
		"summary_overrides":          current.SummaryOverrides,
		"summary_budget":             strconv.Itoa(current.SummaryBudget),
		"embedding_api_key":          current.EmbeddingAPIKey,
		"enhancer_api_key":           current.EnhancerAPIKey,
		"enhancer_providers":         strings.Join(current.EnhancerProviders, ","),
		"enhancer_reasoning_effort":  current.EnhancerReasoningEffort,
		"enhancer_reasoning_tokens":  strconv.Itoa(current.EnhancerReasoningTokens),
	}
	if err := s.store.SetSettings(r.Context(), values); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.indexer.InvalidateSettingsCache()
	s.audit(r.Context(), currentUser(r), "retrieval_settings.update", "system", "retrieval", "success", map[string]any{"embedding_model": current.EmbeddingModel, "reranker_model": current.RerankerModel})
	current.UpdatedAt = time.Now()
	writeJSON(w, 200, redactRetrievalSettings(current))
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListAudit(r.Context(), 250)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"events": events})
}
