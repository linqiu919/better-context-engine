package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// quotaSettings resolves the deployment quota configuration; every limit is
// strictly positive, so the positive-or-default merge applies to all keys.
func (s *Server) quotaSettings(ctx context.Context) domain.QuotaSettings {
	values, _ := s.store.GetSettings(ctx)
	get := func(key string, def int) int {
		if v, err := strconv.Atoi(values[key]); err == nil && v > 0 {
			return v
		}
		return def
	}
	return domain.QuotaSettings{
		StorageLimitMB: get("quota_storage_mb", 100),
		DailyRetrieval: get("quota_daily_retrieval", 100),
		DailyEnhance:   get("quota_daily_enhance", 50),
		DailyUpload:    get("quota_daily_upload", 500),
		RPMRetrieval:   get("rpm_retrieval", 30),
		RPMUpload:      get("rpm_upload", 120),
		RPMEnhance:     get("rpm_enhance", 10),
	}
}

// userQuotaSettings resolves the effective quota and RPM limits for a user by
// layering positive per-user overrides on top of the deployment defaults.
func (s *Server) userQuotaSettings(ctx context.Context, user domain.User) domain.QuotaSettings {
	return user.EffectiveQuota(s.quotaSettings(ctx))
}

// reserveQuota atomically enforces RPM, daily call quota and (for uploads)
// daily upload volume + storage ceiling before doing work, eliminating the
// check-then-act TOCTOU race. DB errors fail closed. The returned refund
// closure rolls back the reservation when the handler fails before succeeding.
func (s *Server) reserveQuota(w http.ResponseWriter, r *http.Request, kind string, incomingBytes int64) (func(), bool) {
	noop := func() {}
	user := currentUser(r)
	if user.ID == "" || user.Role == domain.RoleAdmin {
		return noop, true
	}
	q := s.userQuotaSettings(r.Context(), user)
	var rpm, daily int
	switch kind {
	case "retrieval":
		rpm, daily = q.RPMRetrieval, q.DailyRetrieval
	case "enhance":
		rpm, daily = q.RPMEnhance, q.DailyEnhance
	case "upload":
		rpm, daily = q.RPMUpload, q.DailyUpload
	}
	if !s.enforceRPM(w, r, kind, rpm, kind) {
		return noop, false
	}
	allowed, _, err := s.store.TryConsumeQuota(r.Context(), user.ID, kind, 1, int64(daily))
	if err != nil {
		s.logger.Warn("quota check failed, failing closed", "user", user.ID, "kind", kind, "error", err)
		writeError(w, http.StatusServiceUnavailable, "quota service temporarily unavailable, please retry")
		return noop, false
	}
	if !allowed {
		setRetryAfter(w, untilQuotaReset(time.Now()))
		writeErrorCode(w, http.StatusTooManyRequests, errQuotaExhausted, fmt.Sprintf("daily %s quota exhausted (%d per day); it resets at midnight Beijing time, or an administrator can reset it", kind, daily))
		return noop, false
	}
	refundCount := func() {
		_ = s.store.AddQuotaUsage(context.WithoutCancel(r.Context()), user.ID, kind, -1)
	}
	if kind == "upload" {
		limit := int64(q.StorageLimitMB) << 20
		chargedBytes := int64(0)
		if incomingBytes > 0 {
			okBytes, _, err := s.store.TryConsumeQuota(r.Context(), user.ID, "upload_bytes", incomingBytes, limit)
			if err != nil {
				refundCount()
				s.logger.Warn("upload volume quota check failed, failing closed", "user", user.ID, "error", err)
				writeError(w, http.StatusServiceUnavailable, "quota service temporarily unavailable, please retry")
				return noop, false
			}
			if !okBytes {
				refundCount()
				s.setQuotaBlock(r.Context(), user.ID)
				writeErrorCode(w, http.StatusRequestEntityTooLarge, errStorageLimit, fmt.Sprintf("daily upload volume exceeds the storage limit (%d MB); it resets at midnight Beijing time, or remove projects to free the allowance", q.StorageLimitMB))
				return noop, false
			}
			chargedBytes = incomingBytes
		}
		if s.userStorageBytes(r.Context(), user.ID)+incomingBytes > limit {
			refundCount()
			if chargedBytes > 0 {
				_ = s.store.AddQuotaUsage(context.WithoutCancel(r.Context()), user.ID, "upload_bytes", -chargedBytes)
			}
			s.setQuotaBlock(r.Context(), user.ID)
			writeErrorCode(w, http.StatusRequestEntityTooLarge, errStorageLimit, fmt.Sprintf("storage limit exceeded (%d MB); remove projects or ask an administrator to raise the limit", q.StorageLimitMB))
			return noop, false
		}
		return func() {
			refundCount()
			if chargedBytes > 0 {
				_ = s.store.AddQuotaUsage(context.WithoutCancel(r.Context()), user.ID, "upload_bytes", -chargedBytes)
			}
		}, true
	}
	return refundCount, true
}

// enforceRPM checks the caller's per-minute window (admin exempt) and writes
// a 429 response with Retry-After when exceeded.
func (s *Server) enforceRPM(w http.ResponseWriter, r *http.Request, kind string, limit int, label string) bool {
	user := currentUser(r)
	if user.ID == "" || user.Role == domain.RoleAdmin {
		return true
	}
	if !s.allowRPM(r.Context(), user.ID, kind, limit) {
		setRetryAfter(w, s.rpmRetryAfter(time.Now()))
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("rate limit exceeded: at most %d %s requests per minute, please retry later", limit, label))
		return false
	}
	return true
}

// allowRPM consumes one slot of the caller's fixed 60-second window, in
// Redis when configured (correct across instances and restarts), otherwise
// process-local — where a restart forgives at most one minute of counts.
func (s *Server) allowRPM(ctx context.Context, userID, kind string, limit int) bool {
	if s.redisUsable() {
		if ok, handled := s.allowRPMRedis(ctx, userID, kind, limit); handled {
			return ok
		}
	}
	now := time.Now()
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	if now.Sub(s.rpmWindow) >= time.Minute {
		s.rpmWindow = now
		s.rpmCounts = map[string]int{}
	}
	key := userID + "|" + kind
	if s.rpmCounts[key] >= limit {
		return false
	}
	s.rpmCounts[key]++
	return true
}

// userStorageBytes is the deduplicated at-rest size of the user's archived
// BCE projects, cached for a minute so upload bursts don't rescan blob sizes
// on every call. Blobs shared by several rows (branches, worktrees) count
// once, so keeping a repository's branches indexed costs their diff.
func (s *Server) userStorageBytes(ctx context.Context, userID string) int64 {
	if s.redisUsable() {
		if total, handled := s.storageBytesRedis(ctx, userID); handled {
			return total
		}
	}
	now := time.Now()
	s.quotaMu.Lock()
	if entry, ok := s.storageCache[userID]; ok && now.Before(entry.expires) {
		s.quotaMu.Unlock()
		return entry.bytes
	}
	s.quotaMu.Unlock()
	total := s.computeStorageBytes(ctx, userID)
	s.quotaMu.Lock()
	s.storageCache[userID] = storageCacheEntry{bytes: total, expires: now.Add(storageCacheTTL)}
	s.quotaMu.Unlock()
	return total
}

// computeStorageBytes is the database truth behind both cache layers.
func (s *Server) computeStorageBytes(ctx context.Context, userID string) int64 {
	total, err := s.store.UserStorageBytes(ctx, userID)
	if err != nil {
		return 0
	}
	return total
}

// noteStoredBytes folds a successful upload's estimated stored size into the
// caller's cached storage total, so bursts inside the cache window see the
// accumulating footprint rather than a stale snapshot. Each bump refreshes
// the entry's TTL: pre-archival uploads are invisible to the database truth,
// so letting the entry expire mid-session would zero the accumulated estimate
// and unbound the ceiling check. Once uploads pause for a TTL the database
// truth wins again (deduplicated blobs make the estimate conservative).
func (s *Server) noteStoredBytes(r *http.Request, n int64) {
	user := currentUser(r)
	if user.ID == "" || user.Role == domain.RoleAdmin {
		return
	}
	if s.redisUsable() && s.noteStoredBytesRedis(r.Context(), user.ID, n) {
		return
	}
	s.quotaMu.Lock()
	if entry, ok := s.storageCache[user.ID]; ok {
		entry.bytes += n
		entry.expires = time.Now().Add(storageCacheTTL)
		s.storageCache[user.ID] = entry
	}
	s.quotaMu.Unlock()
}

// meQuota backs the account page's usage panel: the caller's limits plus
// today's consumption and current storage footprint.
func (s *Server) meQuota(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	used, _ := s.store.QuotaUsageToday(r.Context(), user.ID)
	writeJSON(w, 200, map[string]any{
		"limits":    s.userQuotaSettings(r.Context(), user),
		"unlimited": user.Role == domain.RoleAdmin,
		"usage": map[string]any{
			"storage_bytes": s.userStorageBytes(r.Context(), user.ID),
			"retrieval":     used["retrieval"],
			"enhance":       used["enhance"],
			"upload":        used["upload"],
		},
	})
}

// quotaPage is what the quota page edits: the deployment-wide limits and the
// idle-project window new accounts start with. TeamStorageMB is what a team may
// store unless it has a limit of its own.
type quotaPage struct {
	domain.QuotaSettings
	AutoPurgeDays *int `json:"default_auto_purge_days"`
	TeamStorageMB int  `json:"team_storage_mb"`
}

func (s *Server) getQuotaSettings(w http.ResponseWriter, r *http.Request) {
	days := s.defaultAutoPurgeDays(r.Context())
	writeJSON(w, 200, quotaPage{s.quotaSettings(r.Context()), &days, s.defaultTeamStorageMB(r.Context())})
}

func (s *Server) updateQuotaSettings(w http.ResponseWriter, r *http.Request) {
	current, teamStorage := s.quotaSettings(r.Context()), s.defaultTeamStorageMB(r.Context())
	// Every limit is strictly positive, so zero doubles as "omitted" and the
	// pointer-shadow pattern other settings need does not apply to them.
	var req quotaPage
	if !decode(w, r, &req) {
		return
	}
	merge := func(dst *int, v, minV, maxV int, name string) bool {
		if v == 0 {
			return true
		}
		if v < minV || v > maxV {
			writeError(w, 400, fmt.Sprintf("%s must be between %d and %d", name, minV, maxV))
			return false
		}
		*dst = v
		return true
	}
	if !merge(&current.StorageLimitMB, req.StorageLimitMB, 1, 1048576, "storage limit (MB)") ||
		!merge(&teamStorage, req.TeamStorageMB, 1, 1048576, "team storage limit (MB)") ||
		!merge(&current.DailyRetrieval, req.DailyRetrieval, 1, 1000000, "daily retrieval quota") ||
		!merge(&current.DailyEnhance, req.DailyEnhance, 1, 1000000, "daily enhance quota") ||
		!merge(&current.DailyUpload, req.DailyUpload, 1, 1000000, "daily upload quota") ||
		!merge(&current.RPMRetrieval, req.RPMRetrieval, 1, 100000, "retrieval RPM") ||
		!merge(&current.RPMUpload, req.RPMUpload, 1, 100000, "upload RPM") ||
		!merge(&current.RPMEnhance, req.RPMEnhance, 1, 100000, "enhance RPM") {
		return
	}
	days := s.defaultAutoPurgeDays(r.Context())
	if req.AutoPurgeDays != nil {
		if days = *req.AutoPurgeDays; !slices.Contains(autoPurgeChoices, days) {
			writeError(w, 400, "auto_purge_days must be one of 0, 14, 30, 60, 90")
			return
		}
	}
	values := map[string]string{
		defaultAutoPurgeKey:     strconv.Itoa(days),
		teamStorageKey:          strconv.Itoa(teamStorage),
		"quota_storage_mb":      strconv.Itoa(current.StorageLimitMB),
		"quota_daily_retrieval": strconv.Itoa(current.DailyRetrieval),
		"quota_daily_enhance":   strconv.Itoa(current.DailyEnhance),
		"quota_daily_upload":    strconv.Itoa(current.DailyUpload),
		"rpm_retrieval":         strconv.Itoa(current.RPMRetrieval),
		"rpm_upload":            strconv.Itoa(current.RPMUpload),
		"rpm_enhance":           strconv.Itoa(current.RPMEnhance),
	}
	if err := s.store.SetSettings(r.Context(), values); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "quota_settings.update", "system", "quota", "success", map[string]any{"storage_mb": current.StorageLimitMB, "team_storage_mb": teamStorage, "daily_retrieval": current.DailyRetrieval, defaultAutoPurgeKey: days})
	writeJSON(w, 200, quotaPage{current, &days, teamStorage})
}
