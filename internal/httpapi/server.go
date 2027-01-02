package httpapi

import (
	"context"
	"crypto/cipher"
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
	"sync/atomic"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
	"github.com/linqiu919/better-context-engine/internal/version"
	webassets "github.com/linqiu919/better-context-engine/web"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

type contextKey string

const userKey contextKey = "user"
const sessionKey contextKey = "session"

type Server struct {
	config  config.Config
	store   store.Store
	auth    *auth.Service
	indexer *indexer.Service
	events  *events.Broker
	logger  *slog.Logger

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
	passkeyData    map[string]webauthn.SessionData
	recentUploads  map[string]recentUploads // by user
	redis          *redis.Client
	cacheCipher    cipher.AEAD
	redisDownUntil time.Time
	trustedProxies []netip.Prefix

	// passkeys verifies passkeys (passkeys.go); nil when BCE_PUBLIC_URL does not
	// allow them.
	passkeys *webauthn.WebAuthn

	// Memoized admin analytics payload (analytics.go): rebuilt at most once
	// per analyticsCacheTTL regardless of how many admin tabs poll it.
	analyticsMu    sync.Mutex
	analyticsAt    time.Time
	analyticsCache *analyticsResponse

	// Site-wide latency profile of the overview page (siteLatency).
	siteLatencyMu    sync.Mutex
	siteLatencyAt    time.Time
	siteLatencyCache domain.LatencyProfile
	siteLatencyGroup singleflight.Group

	// searchGroup collapses concurrent identical searches (same cache key:
	// checkpoint + query + output cap + model fingerprint) into one pipeline
	// run whose result all callers share.
	searchGroup singleflight.Group
	// searchOps are the operations of the runs in searchGroup, for the model
	// call log: whoever joins one is noted as a recipient.
	searchOps sync.Map

	// deleteMu serializes project detach + storage-delta refund so concurrent
	// deletes by one user cannot double-refund today's upload_bytes counter.
	deleteMu sync.Mutex

	// tokenTouched throttles last_used_at writes of restricted API tokens:
	// token ID -> time of the last recorded use.
	tokenTouched sync.Map

	ruleSessions ruleSessions
	// memoryEmbedding is set while memories get their vectors.
	memoryEmbedding atomic.Bool

	// configJobs holds the tuning runs and daily limits of the MCP
	// configuration tools (configtune.go).
	configJobs configJobs

	// notifyQuiet holds the keys reported as out of balance; notifyEdit
	// serializes changes to the stored channels (notify.go).
	notifyMu    sync.Mutex
	notifyQuiet map[string]*notifyState
	notifyEdit  sync.Mutex

	// The latest releases read from the public release pages, and the client
	// version each user last connected with (updates.go).
	releaseMu     sync.Mutex
	serverRelease release
	clientRelease release
	clientsSeen   sync.Map
	// examplePassword remembers the last check of adminExamplePassword.
	examplePassword atomic.Pointer[examplePasswordCheck]

	// avatarOrder is each account's place in order of creation (avatars.go).
	avatarMu    sync.Mutex
	avatarOrder map[string]int

	// gitWake signals the single-concurrency remote Git sync worker.
	gitWake chan struct{}

	handler    http.Handler
	stopCtx    context.Context
	stopCancel context.CancelFunc
	bgWG       sync.WaitGroup
}

type storageCacheEntry struct {
	bytes   int64
	expires time.Time
}

func New(cfg config.Config, st store.Store, authService *auth.Service, idx *indexer.Service, broker *events.Broker, logger *slog.Logger) *Server {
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
		passkeyData:    map[string]webauthn.SessionData{},
		recentUploads:  map[string]recentUploads{},
		passkeys:       newPasskeys(cfg.PublicURL),
		cacheCipher:    searchCacheCipher(cfg.EncryptionKey),
		redis:          newRedisClient(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB),
		trustedProxies: parseTrustedProxies(cfg.TrustedProxies),
		notifyQuiet:    map[string]*notifyState{},
		gitWake:        make(chan struct{}, 1),
		stopCtx:        stopCtx,
		stopCancel:     stopCancel,
	}
	if s.redis != nil && s.cacheCipher == nil {
		logger.Warn("Redis search result caching disabled because BCE_ENCRYPTION_KEY is unset")
	}
	if idx != nil {
		idx.OnLowBalance(s.lowBalance)
	}
	s.warnUnreadableSSO(stopCtx)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/passkey/options", s.passkeyLoginOptions)
	mux.HandleFunc("POST /api/v1/auth/passkey", s.passkeyLogin)
	mux.HandleFunc("GET /api/v1/auth/config", s.authConfig)
	mux.HandleFunc("POST /api/v1/auth/register/send-code", s.sendRegisterCode)
	mux.HandleFunc("POST /api/v1/auth/register", s.register)
	mux.HandleFunc("GET /api/v1/auth/linuxdo", s.ssoStart)
	mux.HandleFunc("GET /api/v1/auth/linuxdo/callback", s.ssoCallback)
	mux.HandleFunc("GET /api/v1/auth/oauth", s.ssoStart)
	mux.HandleFunc("GET /api/v1/auth/oauth/callback", s.ssoCallback)
	// Token-authenticated BCE endpoints. Every route declares the scope a
	// restricted API token needs; personal BCE tokens hold search and ingest.
	mux.Handle("POST /batch-upload", s.bceRoute(domain.ScopeIngest, s.batchUpload))
	mux.Handle("POST /blobs/missing", s.bceRoute(domain.ScopeIngest, s.blobsMissing))
	mux.Handle("POST /checkpoint-blobs", s.bceRoute(domain.ScopeIngest, s.checkpointBlobs))
	mux.Handle("POST /branches/delete", s.bceRoute(domain.ScopeIngest, s.deleteBranchIndex))
	mux.Handle("POST /projects/{id}/publish", s.bceRoute(domain.ScopeIngest, s.publishManagedProject))
	mux.Handle("POST /agents/codebase-retrieval", s.bceRoute(domain.ScopeSearch, s.bceSearch))
	mux.Handle("POST /prompt-enhancer", s.bceRoute(domain.ScopeSearch, s.promptEnhance))
	mux.Handle("POST /rules/load", s.bceRoute(domain.ScopeSearch, s.loadRules))
	mux.Handle("POST /rules/save", s.bceRoute(domain.ScopeIngest, s.saveAgentRule))
	mux.Handle("POST /memories/save", s.bceRoute(domain.ScopeIngest, s.saveAgentMemory))
	mux.Handle("POST /memories/flag", s.bceRoute(domain.ScopeIngest, s.flagAgentMemory))
	mux.Handle("POST /memories/remove", s.bceRoute(domain.ScopeIngest, s.removeAgentMemory))
	mux.Handle("POST /memories/import", s.bceRoute(domain.ScopeIngest, s.importMemories))
	mux.Handle("POST /memories/organize", s.bceRoute(domain.ScopeIngest, s.organizeFromTerminal))
	mux.Handle("GET /features", s.bceRoute(domain.ScopeSearch, s.features))
	mux.Handle("/mcp", s.bceRoute(domain.ScopeConfigRead, s.newMCPHandler()))
	// Remote Git webhooks authenticate via per-project HMAC/token and must stay
	// outside /api/v1 Session and CSRF middleware.
	mux.HandleFunc("POST /webhooks/git/{id}", s.gitWebhook)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/me", s.me)
	api.HandleFunc("PATCH /api/v1/me/settings", s.updateMySettings)
	api.HandleFunc("PUT /api/v1/me/email", s.changeMyEmail)
	api.HandleFunc("PUT /api/v1/me/password", s.changeMyPassword)
	api.HandleFunc("DELETE /api/v1/me/sessions", s.signOutOthers)
	api.HandleFunc("POST /api/v1/me/news-seen", s.newsSeen)
	api.HandleFunc("GET /api/v1/me/passkeys", s.myPasskeys)
	api.HandleFunc("POST /api/v1/me/passkeys/options", s.passkeyOptions)
	api.HandleFunc("POST /api/v1/me/passkeys", s.createPasskey)
	api.HandleFunc("DELETE /api/v1/me/passkeys/{id}", s.deletePasskey)
	api.HandleFunc("POST /api/v1/me/ace-token", s.generateBCEToken)
	api.HandleFunc("GET /api/v1/me/ace-token", s.currentBCEToken)
	api.HandleFunc("GET /api/v1/me/ace-projects", s.myBCEProjects)
	api.HandleFunc("GET /api/v1/me/ace-projects/{name}/files", s.myBCEProjectFiles)
	api.HandleFunc("DELETE /api/v1/me/ace-projects/{name}", s.deleteMyBCEProject)
	api.HandleFunc("PUT /api/v1/me/ace-projects/{name}/protection", s.setBCEProjectProtection)
	api.HandleFunc("GET /api/v1/me/api-tokens", s.myAPITokens)
	api.HandleFunc("POST /api/v1/me/api-tokens", s.createAPIToken)
	api.HandleFunc("DELETE /api/v1/me/api-tokens/{id}", s.revokeAPIToken)
	api.HandleFunc("GET /api/v1/me/managed-projects", s.myManagedProjects)
	api.HandleFunc("POST /api/v1/me/managed-projects", s.createManagedProject)
	api.HandleFunc("POST /api/v1/me/managed-projects/git/probe", s.probeManagedGit)
	api.HandleFunc("PATCH /api/v1/me/managed-projects/{id}/git", s.updateManagedProjectGit)
	api.HandleFunc("POST /api/v1/me/managed-projects/{id}/sync", s.syncManagedProject)
	api.HandleFunc("GET /api/v1/me/managed-projects/{id}/sync-runs", s.managedGitSyncRuns)
	api.HandleFunc("GET /api/v1/me/managed-projects/{id}/files", s.managedProjectFiles)
	api.HandleFunc("DELETE /api/v1/me/managed-projects/{id}", s.deleteManagedProject)
	api.HandleFunc("PUT /api/v1/me/managed-projects/{id}/team", s.moveManagedProject)
	api.HandleFunc("GET /api/v1/teams", s.listTeams)
	api.HandleFunc("POST /api/v1/teams", s.createTeam)
	api.HandleFunc("GET /api/v1/teams/{id}", s.getTeam)
	api.HandleFunc("PATCH /api/v1/teams/{id}", s.updateTeam)
	api.HandleFunc("DELETE /api/v1/teams/{id}", s.deleteTeam)
	api.HandleFunc("GET /api/v1/teams/{id}/members", s.teamMembers)
	api.HandleFunc("POST /api/v1/teams/{id}/members", s.adminOnly(s.addTeamMember))
	api.HandleFunc("PATCH /api/v1/teams/{id}/members/{user}", s.updateTeamMember)
	api.HandleFunc("DELETE /api/v1/teams/{id}/members/{user}", s.removeTeamMember)
	api.HandleFunc("POST /api/v1/teams/{id}/transfer", s.transferTeam)
	api.HandleFunc("GET /api/v1/teams/{id}/invites", s.teamInvites)
	api.HandleFunc("POST /api/v1/teams/{id}/invites", s.createTeamInvite)
	api.HandleFunc("DELETE /api/v1/teams/{id}/invites/{invite}", s.deleteTeamInvite)
	api.HandleFunc("GET /api/v1/teams/{id}/repos", s.teamRepos)
	api.HandleFunc("POST /api/v1/teams/{id}/repos", s.createTeamRepo)
	api.HandleFunc("DELETE /api/v1/teams/{id}/repos/{repo}", s.deleteTeamRepo)
	api.HandleFunc("POST /api/v1/teams/{id}/repos/{repo}/keys", s.addTeamRepoKey)
	api.HandleFunc("GET /api/v1/teams/{id}/api-tokens", s.teamAPITokens)
	api.HandleFunc("POST /api/v1/teams/{id}/api-tokens", s.createTeamAPIToken)
	api.HandleFunc("DELETE /api/v1/teams/{id}/api-tokens/{token}", s.revokeTeamAPIToken)
	api.HandleFunc("GET /api/v1/teams/{id}/usage", s.teamUsage)
	api.HandleFunc("GET /api/v1/teams/{id}/project-usage", s.teamProjectUsage)
	api.HandleFunc("GET /api/v1/teams/{id}/audit", s.teamAudit)
	api.HandleFunc("GET /api/v1/teams/{id}/audit/export", s.exportTeamAudit)
	api.HandleFunc("GET /api/v1/rules", s.listRules)
	api.HandleFunc("POST /api/v1/rules", s.createRule)
	api.HandleFunc("GET /api/v1/rules/files", s.ruleFiles)
	api.HandleFunc("GET /api/v1/rules/sources", s.ruleSources)
	api.HandleFunc("POST /api/v1/rules/try", s.tryRules)
	api.HandleFunc("POST /api/v1/rules/import", s.importRules)
	api.HandleFunc("POST /api/v1/rules/import/parse", s.parseRules)
	api.HandleFunc("GET /api/v1/rules/{id}", s.getRule)
	api.HandleFunc("PATCH /api/v1/rules/{id}", s.updateRule)
	api.HandleFunc("DELETE /api/v1/rules/{id}", s.deleteRule)
	api.HandleFunc("GET /api/v1/memories", s.listMemories)
	api.HandleFunc("POST /api/v1/memories", s.createMemory)
	api.HandleFunc("GET /api/v1/memories/reviews", s.listMemoryReviews)
	api.HandleFunc("POST /api/v1/memories/reviews", s.startMemoryReview)
	api.HandleFunc("PUT /api/v1/memories/weekly", s.setWeeklyReview)
	api.HandleFunc("POST /api/v1/memories/suggestions/decide", s.decideSuggestions)
	api.HandleFunc("POST /api/v1/memories/suggestions/undo", s.undoSuggestions)
	api.HandleFunc("GET /api/v1/memories/{id}", s.getMemory)
	api.HandleFunc("PATCH /api/v1/memories/{id}", s.updateMemory)
	api.HandleFunc("DELETE /api/v1/memories/{id}", s.deleteMemory)
	api.HandleFunc("POST /api/v1/memories/{id}/status", s.setMemoryStatus)
	api.HandleFunc("POST /api/v1/memories/{id}/share", s.shareMemory)
	api.HandleFunc("POST /api/v1/memories/{id}/flag", s.flagMemory)
	api.HandleFunc("POST /api/v1/rules/{id}/status", s.setRuleStatus)
	api.HandleFunc("POST /api/v1/invites/preview", s.previewInvite)
	api.HandleFunc("POST /api/v1/invites/accept", s.acceptInvite)
	api.HandleFunc("GET /api/v1/me/auto-purge/preview", s.autoPurgePreview)
	api.HandleFunc("GET /api/v1/me/ace-usage", s.myBCEUsage)
	api.HandleFunc("GET /api/v1/me/project-usage", s.myProjectUsage)
	api.HandleFunc("GET /api/v1/me/model-calls", s.myModelCalls)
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
	api.HandleFunc("GET /api/v1/activity", s.activity)
	api.HandleFunc("POST /api/v1/search/inspect", s.inspectSearch)
	api.HandleFunc("GET /api/v1/repositories/{id}/eval-cases", s.listEvalCases)
	api.HandleFunc("POST /api/v1/repositories/{id}/eval-cases", s.createEvalCase)
	api.HandleFunc("DELETE /api/v1/repositories/{id}/eval-cases/{caseId}", s.deleteEvalCase)
	api.HandleFunc("POST /api/v1/repositories/{id}/eval-run", s.runEval)
	api.HandleFunc("POST /api/v1/eval/run", s.runAdhocEval)
	api.HandleFunc("GET /api/v1/events", s.eventStream)
	api.HandleFunc("GET /api/v1/admin/overview", s.adminOnly(s.adminOverview))
	api.HandleFunc("GET /api/v1/admin/analytics", s.adminOnly(s.adminAnalytics))
	api.HandleFunc("GET /api/v1/admin/users", s.adminOnly(s.adminUsers))
	api.HandleFunc("GET /api/v1/admin/ace-usage", s.adminOnly(s.adminBCEUsage))
	api.HandleFunc("GET /api/v1/admin/ace-projects", s.adminOnly(s.adminBCEProjects))
	api.HandleFunc("GET /api/v1/admin/managed-projects", s.adminOnly(s.adminManagedProjects))
	api.HandleFunc("GET /api/v1/admin/users/{id}/ace-projects/{name}", s.adminOnly(s.adminBCEProject))
	api.HandleFunc("GET /api/v1/admin/managed-projects/{id}", s.adminOnly(s.adminManagedProject))
	api.HandleFunc("DELETE /api/v1/admin/users/{id}/ace-projects/{name}", s.adminOnly(s.adminDeleteBCEProject))
	api.HandleFunc("DELETE /api/v1/admin/managed-projects/{id}", s.adminOnly(s.adminDeleteManagedProject))
	api.HandleFunc("POST /api/v1/admin/managed-projects/{id}/sync", s.adminOnly(s.adminSyncManagedProject))
	api.HandleFunc("POST /api/v1/admin/users", s.adminOnly(s.adminCreateUser))
	api.HandleFunc("PATCH /api/v1/admin/users/{id}", s.adminOnly(s.adminUpdateUser))
	api.HandleFunc("POST /api/v1/admin/users/{id}/reset-quota", s.adminOnly(s.adminResetQuota))
	api.HandleFunc("GET /api/v1/admin/users/{id}/handover", s.adminOnly(s.getHandover))
	api.HandleFunc("POST /api/v1/admin/users/{id}/handover", s.adminOnly(s.handOver))
	api.HandleFunc("GET /api/v1/admin/settings/quota", s.adminOnly(s.getQuotaSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/quota", s.adminOnly(s.updateQuotaSettings))
	api.HandleFunc("GET /api/v1/admin/repositories", s.adminOnly(s.adminRepositories))
	api.HandleFunc("GET /api/v1/admin/index-jobs", s.adminOnly(s.adminJobs))
	api.HandleFunc("POST /api/v1/admin/index-jobs/{id}/retry", s.adminOnly(s.retryJob))
	api.HandleFunc("POST /api/v1/admin/index-jobs/{id}/cancel", s.adminOnly(s.cancelJob))
	api.HandleFunc("GET /api/v1/admin/settings/retrieval", s.adminOnly(s.getRetrievalSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/retrieval", s.adminOnly(s.updateRetrievalSettings))
	api.HandleFunc("POST /api/v1/admin/settings/retrieval/test", s.adminOnly(s.testRetrievalSettings))
	api.HandleFunc("GET /api/v1/admin/settings/retrieval/revisions", s.adminOnly(s.configRevisions))
	api.HandleFunc("POST /api/v1/admin/settings/retrieval/stable", s.adminOnly(s.markStableConfig))
	api.HandleFunc("POST /api/v1/admin/settings/retrieval/revisions/{id}/approve", s.adminOnly(s.approveConfigRevision))
	api.HandleFunc("POST /api/v1/admin/settings/retrieval/revisions/{id}/reject", s.adminOnly(s.rejectConfigRevision))
	api.HandleFunc("POST /api/v1/admin/settings/retrieval/revisions/{id}/restore", s.adminOnly(s.restoreConfigRevision))
	api.HandleFunc("GET /api/v1/admin/setup", s.adminOnly(s.getSetup))
	api.HandleFunc("PATCH /api/v1/admin/setup", s.adminOnly(s.updateSetup))
	api.HandleFunc("PUT /api/v1/admin/setup/password", s.adminOnly(s.replaceExamplePassword))
	api.HandleFunc("GET /api/v1/admin/settings/system", s.adminOnly(s.getSystemSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/system", s.adminOnly(s.updateSystemSettings))
	api.HandleFunc("GET /api/v1/admin/settings/oauth", s.adminOnly(s.getSSOSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/oauth", s.adminOnly(s.updateSSOSettings))
	api.HandleFunc("GET /api/v1/admin/settings/notifications", s.adminOnly(s.getNotifySettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/notifications", s.adminOnly(s.updateNotifySettings))
	api.HandleFunc("POST /api/v1/admin/settings/notifications/test", s.adminOnly(s.testNotifyChannel))
	api.HandleFunc("POST /api/v1/admin/settings/notifications/channels", s.adminOnly(s.createNotifyChannel))
	api.HandleFunc("PATCH /api/v1/admin/settings/notifications/channels/{id}", s.adminOnly(s.updateNotifyChannel))
	api.HandleFunc("DELETE /api/v1/admin/settings/notifications/channels/{id}", s.adminOnly(s.deleteNotifyChannel))
	api.HandleFunc("POST /api/v1/admin/update/skip", s.adminOnly(s.skipUpdate))
	api.HandleFunc("GET /api/v1/admin/announcements", s.adminOnly(s.adminListAnnouncements))
	api.HandleFunc("POST /api/v1/admin/announcements", s.adminOnly(s.adminCreateAnnouncement))
	api.HandleFunc("PATCH /api/v1/admin/announcements/{id}", s.adminOnly(s.adminUpdateAnnouncement))
	api.HandleFunc("DELETE /api/v1/admin/announcements/{id}", s.adminOnly(s.adminDeleteAnnouncement))
	api.HandleFunc("GET /api/v1/admin/audit-log", s.adminOnly(s.auditLog))
	api.HandleFunc("GET /api/v1/admin/audit-log/export", s.adminOnly(s.exportAudit))
	api.HandleFunc("GET /api/v1/admin/settings/audit", s.adminOnly(s.getAuditSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/audit", s.adminOnly(s.updateAuditSettings))
	api.HandleFunc("GET /api/v1/admin/model-calls", s.adminOnly(s.modelCalls))
	api.HandleFunc("GET /api/v1/admin/model-calls/export", s.adminOnly(s.exportModelCalls))
	api.HandleFunc("GET /api/v1/admin/model-calls/{id}", s.adminOnly(s.modelCall))
	api.HandleFunc("GET /api/v1/admin/model-calls/{id}/content", s.adminOnly(s.modelCallContent))
	api.HandleFunc("GET /api/v1/admin/settings/model-log", s.adminOnly(s.getModelLogSettings))
	api.HandleFunc("PATCH /api/v1/admin/settings/model-log", s.adminOnly(s.updateModelLogSettings))
	mux.Handle("/api/v1/", s.authenticate(api))
	mux.Handle("/", webassets.Handler())
	s.handler = securityHeaders(cfg.CookieSecure, requestLogger(logger, mux))
	s.bgWG.Add(3)
	if version.Version != devVersion {
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			s.updateLoop()
		}()
	}
	go func() {
		defer s.bgWG.Done()
		s.autoPurgeLoop()
	}()
	go func() {
		defer s.bgWG.Done()
		s.gitSyncLoop()
	}()
	go func() {
		defer s.bgWG.Done()
		s.weeklyReviewLoop()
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
		// iframe; avatars (third-party logins) may come from any https host.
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

// loginName resolves what was typed into the sign-in form, a username or an
// email address, to the username of the account. A username always wins, since
// the first administrator may be named like an address. What matches nothing is
// returned as typed and fails like any unknown name.
func (s *Server) loginName(ctx context.Context, typed string) string {
	email, ok := normalizeEmail(typed)
	if !ok {
		return typed
	}
	if _, err := s.store.UserByUsername(ctx, typed); err == nil {
		return typed
	}
	if user, err := s.store.UserByEmail(ctx, email); err == nil {
		return user.Username
	}
	return typed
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
	// A form sent empty is no attempt at a password and does not count as one.
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "enter the username and password")
		return
	}
	// Argon2 only makes online brute force slow; the failure throttle makes
	// it stop. Both the claimed username and the source IP are locked out.
	ip := s.clientIP(r)
	if !s.verifyTurnstile(r.Context(), req.TurnstileToken, ip) {
		writeError(w, http.StatusBadRequest, "human verification failed")
		return
	}
	// Failures count per account, whichever of its two names was typed.
	name := s.loginName(r.Context(), req.Username)
	if !s.beginLogin(r.Context(), name, ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, please retry later")
		return
	}
	user, raw, session, err := s.auth.Login(r.Context(), name, req.Password)
	if errors.Is(err, auth.ErrBusy) {
		s.uncountLogin(r.Context(), name)
		writeError(w, http.StatusServiceUnavailable, "too many people are signing in, please retry in a moment")
		return
	}
	if err != nil {
		s.loginFailed(r.Context(), name, ip)
		s.audit(r.Context(), domain.User{}, "auth.login", "user", name, "failure", map[string]any{"ip": ip})
		writeError(w, http.StatusUnauthorized, "invalid username, email or password")
		return
	}
	if !s.loginPassed(r.Context(), name, ip) {
		_ = s.auth.Logout(r.Context(), raw)
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, please retry later")
		return
	}
	if s.refuseOtherLogin(w, r, user) {
		_ = s.auth.Logout(r.Context(), raw)
		return
	}
	s.setSessionCookie(w, raw, session)
	s.audit(r.Context(), user, "auth.login", "user", user.ID, "success", nil)
	writeJSON(w, http.StatusOK, s.accountView(r.Context(), user, session))
}

func (s *Server) setSessionCookie(w http.ResponseWriter, raw string, session domain.Session) {
	http.SetCookie(w, &http.Cookie{Name: "bce_session", Value: raw, Path: "/", HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt})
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
	writeJSON(w, http.StatusOK, s.accountView(r.Context(), currentUser(r), currentSession(r)))
}

// accountView describes the signed-in account. Every way to sign in answers
// with it, so the console knows what the account page offers before it opens.
// email_domains lists the providers the account may change its email to.
func (s *Server) accountView(ctx context.Context, user domain.User, session domain.Session) map[string]any {
	view := map[string]any{"user": s.withAvatar(ctx, user), "csrf_token": session.CSRFToken, "has_password": user.PasswordHash != "", "email_domains": s.emailDomains(ctx), "passkey_origin": s.passkeyOrigin()}
	if client := s.clientView(user.ID); client != nil {
		view["client"] = client
	}
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		s.logger.Warn("account view settings lookup failed", "error", err)
		return view
	}
	if values[usageModeKey] == usageTeam {
		view["team_mode"], view["can_create_team"] = true, canCreateTeam(user, values)
		if teams, err := s.store.ListTeams(ctx, user.ID, false); err != nil {
			s.logger.Warn("account view teams lookup failed", "error", err)
		} else {
			view["teams"] = teams
		}
	}
	if since, unread := newsSince(user, values); unread {
		view["news_since"] = since
	}
	if user.Role == domain.RoleAdmin {
		if n := s.missingModelCalls(values); n > 0 {
			view["model_calls_missing"] = n
		}
		view["setup"] = setupIsOpen(values)
		if update := s.availableUpdate(values); update != nil {
			view["update"] = update
		}
	}
	return view
}

// updateMySettings lets a user edit their own preferences: the per-retrieval
// output budget (0 restores the server default) and the idle-project
// auto-purge window (0 = off).
func (s *Server) updateMySettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxOutputTokens *int `json:"max_output_tokens"`
		AutoPurgeDays   *int `json:"auto_purge_days"`
		// Avatar is one of the built-in characters; empty restores the default.
		Avatar    *string `json:"avatar"`
		MemoryOff *bool   `json:"memory_off"`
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
	if req.MemoryOff != nil {
		user.MemoryOff = *req.MemoryOff
	}
	if req.Avatar != nil {
		user.AvatarURL = ""
		if *req.Avatar != "" {
			if !slices.Contains(avatarNames, *req.Avatar) {
				writeError(w, 400, "unknown avatar")
				return
			}
			user.AvatarURL = avatarPath + *req.Avatar + ".png"
		}
	}
	if err := s.store.UpdateUser(r.Context(), user); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"user": s.withAvatar(r.Context(), user)})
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
	// Send the headers right away: until the first write the browser's
	// EventSource stays "connecting", which used to last until the first
	// heartbeat (~15 s) on a quiet stream.
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()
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
				raw, _ = json.Marshal(event.Data)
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
	s.auditIn(ctx, "", actor, action, targetType, targetID, result, metadata)
}

// auditIn records something that happened inside a team, or outside with an
// empty teamID.
func (s *Server) auditIn(ctx context.Context, teamID string, actor domain.User, action, targetType, targetID, result string, metadata map[string]any) {
	_ = s.store.CreateAudit(ctx, domain.AuditEvent{ID: identity.NewID("audit"), TeamID: teamID, ActorID: actor.ID, Actor: actor.Username, Action: action, TargetType: targetType, TargetID: targetID, Result: result, Metadata: metadata, CreatedAt: time.Now()})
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
