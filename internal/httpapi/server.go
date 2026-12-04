package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
	webassets "github.com/linqiu919/better-context-engine/web"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

type contextKey string

const userKey contextKey = "user"
const sessionKey contextKey = "session"

type Server struct {
	config              config.Config
	store               store.Store
	auth                *auth.Service
	indexer             *indexer.Service
	events              *events.Broker
	logger              *slog.Logger
	gitReader           gitBranchReader
	cancelGitRepository func(string)

	// quotaMu guards the in-process rate-limit window, the per-user storage
	// cache and the login-failure counters; all are best-effort accelerators
	// that reset naturally on restart. When Redis is configured they act as
	// the fallback path only.
	quotaMu        sync.Mutex
	rpmWindow      time.Time
	rpmCounts      map[string]int
	storageCache   map[string]storageCacheEntry
	loginFails     map[string]failEntry
	regCodes       map[string]regCodeEntry
	redis          *redis.Client
	redisDownUntil time.Time
	trustedProxies []netip.Prefix

	// Memoized admin analytics payload (analytics.go): rebuilt at most once
	// per analyticsCacheTTL regardless of how many admin tabs poll it.
	analyticsMu    sync.Mutex
	analyticsAt    time.Time
	analyticsCache *analyticsResponse

	// searchGroup collapses concurrent identical searches (same cache key:
	// checkpoint + query + output cap + model fingerprint) into one pipeline
	// run whose result all callers share. graphGroup collapses concurrent
	// project-graph builds on the same snapshot so N tabs never OOM the host.
	searchGroup singleflight.Group
	graphGroup  singleflight.Group

	// deleteMu serializes project detach + storage-delta refund so concurrent
	// deletes by one user cannot double-refund today's upload_bytes counter.
	deleteMu sync.Mutex

	handler    http.Handler
	stopCtx    context.Context
	stopCancel context.CancelFunc
	bgWG       sync.WaitGroup
}

type storageCacheEntry struct {
	bytes   int64
	expires time.Time
}

type ServerOption func(*Server)

// WithGitSyncCancellation connects deletion to this process's running tasks.
func WithGitSyncCancellation(cancel func(repositoryID string)) ServerOption {
	return func(s *Server) { s.cancelGitRepository = cancel }
}

func New(cfg config.Config, st store.Store, authService *auth.Service, idx *indexer.Service, broker *events.Broker, logger *slog.Logger, options ...ServerOption) *Server {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	s := &Server{
		config:         cfg,
		store:          st,
		auth:           authService,
		indexer:        idx,
		events:         broker,
		logger:         logger,
		rpmCounts:      map[string]int{},
		storageCache:   map[string]storageCacheEntry{},
		loginFails:     map[string]failEntry{},
		regCodes:       map[string]regCodeEntry{},
		redis:          newRedisClient(cfg.RedisAddr, cfg.RedisPassword),
		trustedProxies: parseTrustedProxies(cfg.TrustedProxies),
		stopCtx:        stopCtx,
		stopCancel:     stopCancel,
	}
	for _, option := range options {
		option(s)
	}
	s.gitReader = gitsync.NewReader(cfg.GitTempDir)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("GET /api/v1/auth/config", s.authConfig)
	mux.HandleFunc("POST /api/v1/auth/register/send-code", s.sendRegisterCode)
	mux.HandleFunc("POST /api/v1/auth/register", s.register)
	mux.HandleFunc("GET /api/v1/auth/linuxdo", s.linuxdoStart)
	mux.HandleFunc("GET /api/v1/auth/linuxdo/callback", s.linuxdoCallback)
	mux.Handle("POST /batch-upload", s.aceAuth(http.HandlerFunc(s.batchUpload)))
	mux.Handle("POST /blobs/missing", s.aceAuth(http.HandlerFunc(s.blobsMissing)))
	mux.Handle("POST /agents/codebase-retrieval", s.aceAuth(http.HandlerFunc(s.aceSearch)))
	mux.Handle("POST /prompt-enhancer", s.aceAuth(http.HandlerFunc(s.promptEnhance)))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/me", s.me)
	api.HandleFunc("PATCH /api/v1/me/settings", s.updateMySettings)
	api.HandleFunc("POST /api/v1/me/ace-token", s.generateACEToken)
	api.HandleFunc("GET /api/v1/me/ace-token", s.currentACEToken)
	api.HandleFunc("GET /api/v1/me/ace-projects", s.myACEProjects)
	api.HandleFunc("GET /api/v1/me/ace-projects/{name}/graph", s.myACEProjectGraph)
	api.HandleFunc("DELETE /api/v1/me/ace-projects/{name}", s.deleteMyACEProject)
	api.HandleFunc("GET /api/v1/me/auto-purge/preview", s.autoPurgePreview)
	api.HandleFunc("GET /api/v1/me/ace-usage", s.myACEUsage)
	api.HandleFunc("GET /api/v1/me/quota", s.meQuota)
	api.HandleFunc("GET /api/v1/me/announcement", s.myAnnouncement)
	api.HandleFunc("POST /api/v1/me/announcement/dismiss", s.dismissAnnouncement)
	api.HandleFunc("POST /api/v1/auth/logout", s.logout)
	api.HandleFunc("GET /api/v1/overview", s.overview)
	api.HandleFunc("GET /api/v1/repositories", s.repositories)
	api.HandleFunc("POST /api/v1/repositories", s.createRepository)
	api.HandleFunc("GET /api/v1/repositories/{id}", s.repository)
	api.HandleFunc("GET /api/v1/repositories/{id}/metrics", s.repositoryMetrics)
	api.HandleFunc("GET /api/v1/repositories/{id}/sync-jobs", s.repositoryJobs)
	api.HandleFunc("POST /api/v1/repositories/{id}/sync", s.syncRepository)
	api.HandleFunc("POST /api/v1/repositories/{id}/pause", s.pauseRepository)
	api.HandleFunc("DELETE /api/v1/repositories/{id}", s.deleteGitRepository)
	api.HandleFunc("GET /api/v1/repositories/{id}/graph", s.gitRepositoryGraph)
	api.HandleFunc("PATCH /api/v1/repositories/{id}/git-sync", s.patchGitSync)
	api.HandleFunc("POST /api/v1/repositories/{id}/git-sync", s.enqueueGitSync)
	api.HandleFunc("GET /api/v1/git-sources", s.gitSources)
	api.HandleFunc("POST /api/v1/git-sources", s.createGitSource)
	api.HandleFunc("POST /api/v1/git-sources/test", s.testGitSource)
	api.HandleFunc("GET /api/v1/git-sources/{id}", s.gitSource)
	api.HandleFunc("PATCH /api/v1/git-sources/{id}", s.patchGitSource)
	api.HandleFunc("DELETE /api/v1/git-sources/{id}", s.deleteGitSource)
	api.HandleFunc("GET /api/v1/git-sources/{id}/branches", s.gitBranches)
	api.HandleFunc("POST /api/v1/git-sources/{id}/test", s.testGitSource)
	api.HandleFunc("POST /api/v1/git-sources/{id}/repositories", s.importGitRepository)
	api.HandleFunc("GET /api/v1/activity", s.activity)
	api.HandleFunc("POST /api/v1/search/inspect", s.inspectSearch)
	api.HandleFunc("GET /api/v1/repositories/{id}/eval-cases", s.listEvalCases)
	api.HandleFunc("POST /api/v1/repositories/{id}/eval-cases", s.createEvalCase)
	api.HandleFunc("DELETE /api/v1/repositories/{id}/eval-cases/{caseId}", s.deleteEvalCase)
	api.HandleFunc("POST /api/v1/repositories/{id}/eval-run", s.runEval)
	api.HandleFunc("GET /api/v1/events", s.eventStream)
	api.HandleFunc("GET /api/v1/admin/overview", s.adminOnly(s.adminOverview))
	api.HandleFunc("GET /api/v1/admin/analytics", s.adminOnly(s.adminAnalytics))
	api.HandleFunc("GET /api/v1/admin/users", s.adminOnly(s.adminUsers))
	api.HandleFunc("GET /api/v1/admin/ace-usage", s.adminOnly(s.adminACEUsage))
	api.HandleFunc("GET /api/v1/admin/ace-projects", s.adminOnly(s.adminACEProjects))
	api.HandleFunc("POST /api/v1/admin/users", s.adminOnly(s.adminCreateUser))
	api.HandleFunc("PATCH /api/v1/admin/users/{id}", s.adminOnly(s.adminUpdateUser))
	api.HandleFunc("POST /api/v1/admin/users/{id}/reset-quota", s.adminOnly(s.adminResetQuota))
	api.HandleFunc("GET /api/v1/admin/settings/quota", s.adminOnly(s.getQuotaSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/quota", s.adminOnly(s.updateQuotaSettings))
	api.HandleFunc("GET /api/v1/admin/repositories", s.adminOnly(s.adminRepositories))
	api.HandleFunc("GET /api/v1/admin/index-jobs", s.adminOnly(s.adminJobs))
	api.HandleFunc("POST /api/v1/admin/index-jobs/{id}/retry", s.adminOnly(s.retryJob))
	api.HandleFunc("POST /api/v1/admin/index-jobs/{id}/cancel", s.adminOnly(s.cancelJob))
	api.HandleFunc("GET /api/v1/admin/infrastructure", s.adminOnly(s.infrastructure))
	api.HandleFunc("GET /api/v1/admin/settings/retrieval", s.adminOnly(s.getRetrievalSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/retrieval", s.adminOnly(s.updateRetrievalSettings))
	api.HandleFunc("POST /api/v1/admin/settings/retrieval/test", s.adminOnly(s.testRetrievalSettings))
	api.HandleFunc("GET /api/v1/admin/settings/system", s.adminOnly(s.getSystemSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/system", s.adminOnly(s.updateSystemSettings))
	api.HandleFunc("GET /api/v1/admin/announcements", s.adminOnly(s.adminListAnnouncements))
	api.HandleFunc("POST /api/v1/admin/announcements", s.adminOnly(s.adminCreateAnnouncement))
	api.HandleFunc("DELETE /api/v1/admin/announcements/{id}", s.adminOnly(s.adminDeleteAnnouncement))
	api.HandleFunc("GET /api/v1/admin/audit-log", s.adminOnly(s.auditLog))
	mux.Handle("/api/v1/", s.authenticate(api))
	mux.Handle("/", webassets.Handler())
	s.handler = securityHeaders(cfg.CookieSecure, requestLogger(logger, mux))
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		s.autoPurgeLoop()
	}()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// CloseStreams signals long-lived SSE connections and background loops to exit
// immediately so http.Server.Shutdown does not stall waiting on open streams.
func (s *Server) CloseStreams() {
	s.stopCancel()
}

// Close waits for background HTTP tasks (auto-purge, async project purges) up
// to ctx's deadline and releases the optional Redis client.
func (s *Server) Close(ctx context.Context) {
	s.stopCancel()
	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	if s.redis != nil {
		_ = s.redis.Close()
	}
}

func securityHeaders(cookieSecure bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		if cookieSecure {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		// challenges.cloudflare.com hosts the Turnstile widget script and its
		// iframe; avatars (LinuxDo) may come from any https host.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; connect-src 'self'; script-src 'self' https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com; frame-ancestors 'none'; base-uri 'self'; object-src 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		logger.Info("http request", "method", r.Method, "path", r.URL.Path, "duration_ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("bce_session")
		if err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		user, session, err := s.auth.Authenticate(r.Context(), cookie.Value)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid session")
			return
		}
		if mutating(r.Method) && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(session.CSRFToken)) != 1 {
			writeError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		ctx := context.WithValue(indexer.WithMetricUser(r.Context(), user.ID), userKey, user)
		ctx = context.WithValue(ctx, sessionKey, session)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// aceAuth accepts either the shared deployment token (no user attribution)
// or a personal ACE token, which is resolved to its owner and attached to the
// request context so downstream handlers can attribute checkpoints and audit.
func (s *Server) aceAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" {
			writeErrorCode(w, http.StatusUnauthorized, errInvalidToken, "invalid ACE token")
			return
		}
		user, err := s.store.UserByACETokenHash(r.Context(), hashToken(got))
		if err != nil || user.Disabled {
			writeErrorCode(w, http.StatusUnauthorized, errInvalidToken, "invalid ACE token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(indexer.WithMetricUser(r.Context(), user.ID), userKey, user)))
	})
}

// userMaxOutput resolves the retrieval output budget for the calling user:
// the account preference (max_output_tokens, 0 = server default) caps whatever
// the client requests, so no single retrieval can flood an agent's context.
func userMaxOutput(r *http.Request, requested int) int {
	limit := currentUser(r).MaxOutputTokens
	if limit <= 0 {
		limit = indexer.DefaultMaxOutputTokens
	}
	if requested <= 0 || requested > limit {
		return limit
	}
	return requested
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Server) adminOnly(handler func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).Role != domain.RoleAdmin {
			writeError(w, http.StatusForbidden, "administrator access required")
			return
		}
		handler(w, r)
	}
}

func mutating(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
}

func currentUser(r *http.Request) domain.User {
	u, _ := r.Context().Value(userKey).(domain.User)
	return u
}

func currentSession(r *http.Request) domain.Session {
	s, _ := r.Context().Value(sessionKey).(domain.Session)
	return s
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "time": time.Now()})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username       string `json:"username"`
		Password       string `json:"password"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	// Argon2 only makes online brute force slow; the failure throttle makes
	// it stop. Both the claimed username and the source IP are locked out.
	ip := s.clientIP(r)
	if !s.verifyTurnstile(r.Context(), req.TurnstileToken, ip) {
		writeError(w, http.StatusBadRequest, "human verification failed")
		return
	}
	if s.loginThrottled(r.Context(), req.Username, ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, please retry later")
		return
	}
	user, raw, session, err := s.auth.Login(r.Context(), req.Username, req.Password)
	if err != nil {
		s.noteLoginFailure(r.Context(), req.Username, ip)
		s.audit(r.Context(), domain.User{}, "auth.login", "user", req.Username, "failure", map[string]any{"ip": ip})
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	s.clearLoginFailures(r.Context(), req.Username)
	http.SetCookie(w, &http.Cookie{Name: "bce_session", Value: raw, Path: "/", HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt})
	s.audit(r.Context(), user, "auth.login", "user", user.ID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"user": user, "csrf_token": session.CSRFToken})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie("bce_session")
	if cookie != nil {
		_ = s.auth.Logout(r.Context(), cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "bce_session", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": currentUser(r), "csrf_token": currentSession(r).CSRFToken})
}

// updateMySettings lets a user edit their own preferences: the per-retrieval
// output budget (0 restores the server default) and the idle-project
// auto-purge window (0 = off).
func (s *Server) updateMySettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxOutputTokens *int `json:"max_output_tokens"`
		AutoPurgeDays   *int `json:"auto_purge_days"`
	}
	if !decode(w, r, &req) {
		return
	}
	user, err := s.store.UserByID(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if req.MaxOutputTokens != nil {
		v := *req.MaxOutputTokens
		if v != 0 && (v < 1600 || v > 24000) {
			writeError(w, 400, "max output tokens must be between 1600 and 24000 (0 = default)")
			return
		}
		user.MaxOutputTokens = v
	}
	if req.AutoPurgeDays != nil {
		if !slices.Contains(autoPurgeChoices, *req.AutoPurgeDays) {
			writeError(w, 400, "auto purge days must be one of 0, 14, 30, 60, 90")
			return
		}
		user.AutoPurgeDays = *req.AutoPurgeDays
	}
	if err := s.store.UpdateUser(r.Context(), user); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"user": user})
}

func (s *Server) eventStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	events, cancel := s.events.Subscribe()
	defer cancel()
	// Events are broadcast to every subscriber, and their payloads carry
	// other users' repository and job details. The console only uses them as
	// refresh signals, so non-admin subscribers get the type with an empty
	// payload.
	admin := currentUser(r).Role == domain.RoleAdmin
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return
			}
			raw := []byte("{}")
			if admin {
				data := event.Data
				switch job := data.(type) {
				case domain.IndexJob:
					data = publicIndexJob(job)
				case *domain.IndexJob:
					if job != nil {
						data = publicIndexJob(*job)
					}
				}
				raw, _ = json.Marshal(data)
			}
			if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", event.ID, event.Type, raw); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-s.stopCtx.Done():
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) audit(ctx context.Context, actor domain.User, action, targetType, targetID, result string, metadata map[string]any) {
	_ = s.store.CreateAudit(ctx, domain.AuditEvent{ID: identity.NewID("audit"), ActorID: actor.ID, Actor: actor.Username, Action: action, TargetType: targetType, TargetID: targetID, Result: result, Metadata: metadata, CreatedAt: time.Now()})
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	defer r.Body.Close()
	// Reject HTML <form> simple-request media types (text/plain, form-urlencoded,
	// multipart/form-data) to block cross-site Login CSRF / code-send abuse on
	// unauthenticated JSON endpoints while still allowing CLI clients that omit
	// Content-Type.
	if ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))); ct != "" {
		media, _, _ := strings.Cut(ct, ";")
		media = strings.TrimSpace(media)
		if media == "text/plain" || media == "application/x-www-form-urlencoded" || media == "multipart/form-data" {
			writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return false
		}
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		// An oversized body is a size problem, not malformed JSON: clients
		// that see 413 + body_too_large know to split the batch, while 400
		// told them to fix a request that was fine.
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErrorCode(w, http.StatusRequestEntityTooLarge, errBodyTooLarge, fmt.Sprintf("request body exceeds %d MB; split the upload into smaller batches", tooLarge.Limit>>20))
			return false
		}
		writeError(w, 400, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// writeError answers {"error": text, "code": slug}. The text stays
// human-oriented; code is the stable machine-readable half (see errcode.go)
// so agents branch on it instead of substring-matching prose. Call sites
// without a specific code get the generic one for their status.
func writeError(w http.ResponseWriter, status int, message string) {
	writeErrorCode(w, status, statusErrCode(status), message)
}

func writeErrorCode(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": message, "code": code})
}
