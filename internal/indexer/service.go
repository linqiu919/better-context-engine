package indexer

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"maps"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type FileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type SyncRequest struct {
	Branch       string      `json:"branch"`
	BaseSnapshot string      `json:"base_snapshot"`
	Files        []FileInput `json:"files"`
	DeletedPaths []string    `json:"deleted_paths"`
	Priority     string      `json:"priority"`
}
type SearchHit struct {
	Path          string  `json:"path"`
	StartLine     int     `json:"start_line"`
	EndLine       int     `json:"end_line"`
	Symbol        string  `json:"symbol,omitempty"`
	Content       string  `json:"content"`
	Score         float64 `json:"score"`
	LexicalScore  float64 `json:"lexical_score"`
	PathScore     float64 `json:"path_score"`
	SymbolScore   float64 `json:"symbol_score"`
	SemanticScore float64 `json:"semantic_score"`
	RerankScore   float64 `json:"rerank_score,omitempty"`
}
type MoreCandidate struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Symbol    string `json:"symbol,omitempty"`
}
type SearchResponse struct {
	FormattedRetrieval string          `json:"formatted_retrieval"`
	Hits               []SearchHit     `json:"hits,omitempty"`
	RelatedSymbols     []RelatedSymbol `json:"related_symbols,omitempty"`
	MoreCandidates     []MoreCandidate `json:"more_candidates,omitempty"`
	Confidence         string          `json:"confidence,omitempty"`
	DurationMS         float64         `json:"duration_ms"`
	// InlineEmbedMS is the slice of DurationMS spent embedding candidates that
	// had no stored vector yet (first search after an upload or a model
	// switch). It is one-off indexing debt, not retrieval speed: the overview
	// latency metric subtracts it so cold first queries don't pollute the
	// P95/P99 a steady-state search is judged by. DurationMS stays the honest
	// end-to-end figure the client experienced.
	InlineEmbedMS float64 `json:"inline_embed_ms,omitempty"`
	// PrefilterMS is the slice of DurationMS the large-workspace prefilter
	// took before the pipeline started (0 when it did not run).
	PrefilterMS    float64 `json:"prefilter_ms,omitempty"`
	CandidateCount int     `json:"candidate_count"`
	TokenEstimate  int     `json:"token_estimate"`
	Degraded       bool    `json:"degraded"`
	// MissingBlobs counts checkpoint blob names with no stored content —
	// ghosts left by uploads the quota rejected while the client cached its
	// manifest as sent. Their files are invisible to retrieval.
	MissingBlobs int `json:"missing_blobs,omitempty"`
	// Incomplete: some files had no vectors yet, so the semantic path saw only
	// part of the workspace and the same search will answer better once the
	// backfill is done. Such an answer must not be cached.
	Incomplete bool `json:"-"`
	// Stages breaks the pipeline's wall clock down for the server log only;
	// it never reaches clients or the search cache.
	Stages SearchStages `json:"-"`
}

// SearchStages records where one search spent its time. Budget truncation is
// silent by design (no cooldown, no warning), so without these a search that
// lost its rerank round looks identical to a slow one.
type SearchStages struct {
	EmbedWaitMS        int  // blocked on the query vector
	EmbedMS            int  // query embedding API wall clock (0 on cache hit)
	EmbedCached        bool // query embedding served from in-process cache
	ExpandReady        bool // expansion was in hand for the first rerank
	RerankBudgetMS     int  // budget the first rerank round was given
	RerankMS           int  // first rerank round, including a skip (≈0) or a truncation (≈budget)
	Reranked           bool // the first round produced scores
	Broad              bool
	BroadMS            int  // whole broad stage: decompose wait plus the second rerank
	BroadSubs          int  // number of sub-queries fused in broad mode
	BroadBM25MS        int  // batched BM25 scoring across all broad sub-queries
	LoadMS             int  // blob loading plus candidate collection (chunk reads, line splitting)
	BM25MS             int  // BM25 scoring wall clock (runs alongside the embed wait and vector scoring)
	BM25Hits           int  // candidates served from in-process tfCache
	BM25Misses         int  // candidates tokenized on tfCache miss
	BM25TokMS          int  // time spent tokenizing tfCache misses
	BM25ScoreMS        int  // pure BM25 scoring wall clock (excluding tokenization)
	BM25Terms          int  // deduplicated query term count scored by BM25
	BM25DBFallback     bool // true if empty-content candidates fell back to ChunkPostings
	VectorMS           int  // VectorScores database read, excluding inline embedding
	PendingVectors     int  // candidates still without a vector after the inline backfill
	FuseMS             int  // first-pass expansion-term fusion
	RelateMS           int  // one-hop structural relation expansion (expandRelations)
	TailMS             int  // curation, relation expansion, budget selection and formatting
	PrefilterProbeMS   int  // shouldPrefilter chunk-count probe
	PrefilterPathsMS   int  // prefilter BlobPaths read
	PrefilterSymbolsMS int  // prefilter BlobSymbols read
	PrefilterVectorMS  int  // prefilter TopVectorBlobs read
	BudgetLeftMS       int  // remaining unified 5s search budget at completion (negative = overrun)
}

// ModelDefaults carries environment-level model configuration; admin settings
// stored in the database override these at call time.
type ModelDefaults struct {
	EmbeddingProvider   string
	EmbeddingURL        string
	EmbeddingModel      string
	EmbeddingDimensions int
	// The reranker rides on the embedding provider/URL/key; it only owns its
	// model name and top-K.
	RerankerModel string
	RerankerTopK  int
	EnhancerURL   string
	EnhancerModel string
	SummaryModel  string
	// ModelAPIKey is shared by all three model paths (embedding / reranker /
	// enhancer); local servers such as ollama simply ignore the Bearer header.
	ModelAPIKey          string
	ExpansionConcurrency int
	// TFCacheMB is the BM25 term-frequency cache budget; <= 0 = default.
	TFCacheMB int
}

type Service struct {
	store    store.Store
	events   *events.Broker
	defaults ModelDefaults

	embedMu         sync.Mutex
	embedding       map[string]bool
	embedDownUntil  time.Time
	rerankDownUntil time.Time
	// embedRejected holds chunks (by rejectedKey) the provider refuses even
	// shortened. In memory on purpose: a restart or a settings change gives
	// them another try.
	embedRejected map[string]bool
	embedLimiter  embedLimiter
	embedShare    embedShare
	embedWrites   chan struct{} // slots for vector writes
	// embedWake asks the backfill to run now instead of at its next period.
	embedWake chan struct{}
	// embedBacklog is set while files may lack vectors without a worker
	// holding them: from startup or a failed worker until the backfill finds
	// nothing left to do.
	embedBacklog atomic.Bool

	tfCache         tfLRU
	queryEmbedCache queryLRU[[]float32]
	ruleVectorCache queryLRU[[]float32]
	memoryChecks    queryLRU[MemoryCheck]
	expansions      expansionPool
	enhancements    enhancePool

	purgeMu sync.Mutex

	// Short-TTL in-process cache for system_settings so one search does not
	// hit the database 4-5 times for identical model configuration.
	settingsMu    sync.Mutex
	settingsCache map[string]string
	settingsExp   time.Time

	calls *callLog // every model request, see calllog.go

	lowBalance atomic.Pointer[balanceHook] // see OnLowBalance

	orphanOnce sync.Once
	stopCtx    context.Context
	stopCancel context.CancelFunc
	bgWG       sync.WaitGroup
}

const settingsCacheTTL = 5 * time.Second

func New(st store.Store, broker *events.Broker, defaults ModelDefaults) *Service {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	s := &Service{store: st, events: broker, defaults: defaults, embedding: map[string]bool{}, embedRejected: map[string]bool{}, embedWake: make(chan struct{}, 1), embedWrites: make(chan struct{}, embedWriteConcurrency), stopCtx: stopCtx, stopCancel: stopCancel, tfCache: tfLRU{max: max(0, defaults.TFCacheMB) << 20}}
	s.calls = newCallLog(st, s.cachedSettings)
	s.embedBacklog.Store(true)
	return s
}

// Close cancels background work, waits for it and stores the rest of the model
// call log, until ctx expires.
func (s *Service) Close(ctx context.Context) {
	s.expansions.mu.Lock()
	s.enhancements.mu.Lock()
	s.stopCancel()
	s.enhancements.mu.Unlock()
	s.expansions.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	// Storing the log is quick, and must not fail because the rest used up the
	// time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.calls.close(ctx)
}

func (s *Service) cachedSettings(ctx context.Context) map[string]string {
	if values, ok := trialSettings(ctx); ok {
		return values
	}
	s.settingsMu.Lock()
	if s.settingsCache != nil && time.Now().Before(s.settingsExp) {
		out := s.settingsCache
		s.settingsMu.Unlock()
		return out
	}
	fallback := s.settingsCache
	s.settingsMu.Unlock()
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		if fallback != nil {
			return fallback
		}
		return map[string]string{}
	}
	s.settingsMu.Lock()
	s.settingsCache = values
	s.settingsExp = time.Now().Add(settingsCacheTTL)
	s.settingsMu.Unlock()
	return values
}

// InvalidateSettingsCache drops the cached model settings (and cached query
// embeddings) immediately after an admin updates system_settings.
func (s *Service) InvalidateSettingsCache() {
	s.settingsMu.Lock()
	s.settingsCache = nil
	s.settingsExp = time.Time{}
	s.settingsMu.Unlock()
	s.embedMu.Lock()
	s.embedRejected = map[string]bool{}
	s.embedMu.Unlock()
	s.embedLimiter.reset()
	s.embedShare.recent.flush()
	s.queryEmbedCache.flush()
	s.expansions.invalidate()
}

// RetrievalConfigFingerprint summarizes active retrieval model settings so the
// Redis search cache isolates results across model, reranker and fusion changes.
func (s *Service) RetrievalConfigFingerprint(ctx context.Context) string {
	ecfg := s.embeddingConfig(ctx)
	rcfg := s.rerankConfig(ctx)
	fp := fmt.Sprintf("%s|%s|%d|%t|%t|%s|%s|%d", ecfg.Provider, ecfg.Model, ecfg.Dimensions, ecfg.InputType, rcfg.Enabled, rcfg.URL, rcfg.Model, rcfg.TopK)
	if w := RRFWeightsValue(s.cachedSettings(ctx)["rrf_weights"]); w != defaultRRFWeights() {
		fp += fmt.Sprintf("|rrf:%g:%g:%g", w.Lexical, w.Structural, w.Semantic)
	}
	// Coarse scoring can change results, so cached answers never cross the
	// switch; off keeps the exact path and the old fingerprint.
	if mode, n := s.vectorCoarse(ctx); mode == "on" {
		fp += fmt.Sprintf("|coarse%d", n)
	}
	// Keep opt-in results separate in mixed deployments. Cache warmth and
	// concurrency limits must not fragment the Redis result cache.
	if s.defaults.ExpansionConcurrency > 0 {
		cfg := s.enhanceConfig(ctx)
		fp += fmt.Sprintf("|expand-v1:%q:%q:%q", cfg.URL, cfg.Model, cfg.Providers)
	}
	// They change what expansion and decomposition return, hence the results.
	if raw := s.cachedSettings(ctx)["query_overrides"]; raw != "" {
		fp += fmt.Sprintf("|query-overrides:%q", raw)
	}
	if !s.queryHelperOn(ctx, "query_expansion") {
		fp += "|no-expansion"
	}
	if !s.queryHelperOn(ctx, "query_decompose") {
		fp += "|no-decompose"
	}
	return fp
}

func BlobName(path, content string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte(content))
	return hex.EncodeToString(h.Sum(nil))
}

// UploadBlobs stores content-addressed blobs together with their chunks and
// inverted-index postings. Blob names are sha256(path+content), so re-uploads
// of identical content are no-ops and chunk IDs (blobName:seq) stay stable.
// toolDirSkip lists editor/AI-assistant private, VCS, dependency and cache
// directories whose contents (settings.local.json, caches, rule files,
// third-party packages) are never useful retrieval context yet burn indexing
// budget and score deceptively well on config-flavored queries. Kept in sync
// with bce-tool-rs SKIP_DIR_NAMES. Their blobs still upload (checkpoint
// accounting needs every name) but are neither chunked nor searchable.
var toolDirSkip = map[string]bool{
	".claude": true, ".cursor": true, ".windsurf": true, ".trae": true, ".roo": true,
	".idea": true, ".vscode": true, ".vs": true, ".fleet": true, ".zed": true,
	".git": true, ".svn": true, ".hg": true,
	"node_modules": true, "__pycache__": true, "site-packages": true,
	".mypy_cache": true, ".pytest_cache": true, ".tox": true,
}

func toolPathExcluded(path string) bool {
	for _, seg := range strings.Split(strings.ToLower(filepath.ToSlash(path)), "/") {
		if toolDirSkip[seg] {
			return true
		}
	}
	return false
}

// ingestSem caps how many blobs are being chunk-indexed at once, machine-wide.
// Ingestion (AST chunking, posting tokenization, encryption) is pure CPU: on a
// small host a burst of concurrent batch-upload requests otherwise pins every
// core for tens of seconds, dragging concurrent retrievals from ~2s to >10s.
// Capacity NumCPU-1 (floor 1) always leaves one core serving searches; the
// slot is acquired per blob, so a small upload interleaves with — rather than
// queues behind — a 30s first-index batch of a big project.
var ingestSem = make(chan struct{}, max(1, runtime.NumCPU()-1))

func (s *Service) UploadBlobs(ctx context.Context, inputs []FileInput) ([]string, error) {
	names := make([]string, len(inputs))
	for i, input := range inputs {
		names[i] = BlobName(input.Path, input.Content)
	}
	// Content-addressed dedup up front: an existing name means the identical
	// content already went through encrypt+chunk+tokenize, so the whole
	// pipeline is skipped for it. Client sync loops re-upload unchanged files
	// constantly; without this every re-upload burned the full ingest CPU and
	// then threw the result away at PutChunks' exists-check. A lookup failure
	// degrades to ingesting everything (the old behavior).
	existing, err := s.store.ExistingBlobNames(ctx, names)
	if err != nil {
		existing = map[string]bool{}
	}
	now := time.Now()
	for i, input := range inputs {
		if existing[names[i]] {
			continue
		}
		select {
		case ingestSem <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		err := func() error {
			defer func() { <-ingestSem }()
			name := names[i]
			var chunks []domain.Chunk
			var tfEntries []tfLRUEntry
			if !toolPathExcluded(input.Path) {
				chunks, tfEntries = stampChunks(input.Path, input.Content, ChunkBlob(name, input.Path, input.Content))
			}
			// One transaction: a mid-upload failure cannot leave a chunk-less blob.
			// Postings are no longer written to chunk_postings — BM25 scores from
			// the bounded in-memory tfCache, which we warm here on success.
			if err := s.store.PutBlobWithChunks(ctx, domain.Blob{Name: name, Path: input.Path, Content: input.Content, CreatedAt: now}, chunks, nil); err != nil {
				return err
			}
			if len(tfEntries) > 0 {
				s.tfCache.putBatch(tfEntries)
			}
			return nil
		}()
		if err != nil {
			return nil, err
		}
	}
	return names, nil
}

// SyncRepository ingests a file delta into the repository: blobs + chunks +
// postings are written, the file manifest is replaced, and a new immutable
// snapshot becomes the repository's visibility set. The call returns as soon
// as the lexical index is committed; vectors land in a background stage so
// sync latency stays low (searches run degraded until then).
func (s *Service) SyncRepository(ctx context.Context, repo domain.Repository, req SyncRequest) (domain.IndexJob, error) {
	// Once accepted, a sync runs to a terminal job state even if the client
	// hangs up: with the request context, a disconnect failed every later
	// write — failJob's included — and left the job running and the
	// repository indexing forever.
	ctx = context.WithoutCancel(ctx)
	start := time.Now()
	repo.CurrentRevision++
	repo.Status = domain.RepositoryIndexing
	repo.UpdatedAt = start
	if req.Branch != "" {
		repo.Branch = req.Branch
	}
	if req.BaseSnapshot != "" {
		repo.BaseSnapshot = req.BaseSnapshot
	}
	if err := s.store.UpdateRepository(ctx, repo); err != nil {
		return domain.IndexJob{}, err
	}
	job := domain.IndexJob{ID: identity.NewID("job"), RepositoryID: repo.ID, Repository: repo.Name, OwnerID: repo.OwnerID, Revision: repo.CurrentRevision, Status: domain.JobRunning, Priority: req.Priority, Stage: domain.StageParse, CreatedAt: start, StartedAt: start, FilesAdded: len(req.Files), FilesDeleted: len(req.DeletedPaths)}
	if job.Priority == "" {
		job.Priority = "realtime"
	}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return domain.IndexJob{}, err
	}
	s.events.Publish("index.progress", job)
	parseStart := time.Now()
	names, err := s.UploadBlobs(ctx, req.Files)
	job.ParseMS = time.Since(parseStart).Milliseconds()
	if err != nil {
		return s.failJob(ctx, repo, job, err)
	}
	files := make([]domain.RepositoryFile, 0, len(req.Files))
	var bytes int64
	for i, input := range req.Files {
		bytes += int64(len(input.Content))
		files = append(files, domain.RepositoryFile{RepositoryID: repo.ID, BlobName: names[i], Path: input.Path, Content: input.Content, ContentHash: names[i], LineCount: lineCount(input.Content), Language: language(input.Path), UpdatedAt: time.Now()})
	}
	writeStart := time.Now()
	if err := s.store.ReplaceRepositoryFiles(ctx, repo.ID, files, req.DeletedPaths); err != nil {
		return s.failJob(ctx, repo, job, err)
	}
	job.WriteMS = time.Since(writeStart).Milliseconds()
	allFiles, err := s.store.RepositoryFiles(ctx, repo.ID)
	if err != nil {
		return s.failJob(ctx, repo, job, err)
	}
	blobNames := make([]string, 0, len(allFiles))
	for _, f := range allFiles {
		blobNames = append(blobNames, f.BlobName)
	}
	snapshot := domain.Snapshot{ID: identity.NewID("snap"), RepositoryID: repo.ID, ParentID: repo.SnapshotID, BlobNames: blobNames, CreatedAt: time.Now()}
	if err := s.store.CreateSnapshot(ctx, snapshot); err != nil {
		return s.failJob(ctx, repo, job, err)
	}
	repo.SnapshotID = snapshot.ID
	repo.FileCount = len(allFiles)
	chunks, _ := s.store.ChunksByBlobNames(ctx, blobNames)
	repo.ChunkCount = len(chunks)
	repo.StorageBytes = 0
	for _, f := range allFiles {
		repo.StorageBytes += int64(len(f.Content))
	}
	if repo.StorageBytes == 0 {
		repo.StorageBytes = bytes
	}
	repo.IndexedRevision = repo.CurrentRevision
	repo.IndexLagMS = 0
	// repo is the copy loaded before the sync; a pause that landed meanwhile
	// must survive this write-back.
	if current, err := s.store.RepositoryByID(ctx, repo.ID); err == nil {
		repo.Paused = current.Paused
	}
	repo.Settle(domain.RepositoryHealthy)
	repo.LastSyncedAt = time.Now()
	repo.UpdatedAt = repo.LastSyncedAt
	if err := s.store.UpdateRepository(ctx, repo); err != nil {
		return s.failJob(ctx, repo, job, err)
	}
	s.events.Publish("repository.updated", repo)
	// The lexical index is committed at this point and search already works.
	// Vectors are filled in by a background stage so sync latency stays low;
	// a search that arrives first embeds its own top candidates inline
	// (embedCandidatesNow), so results are not degraded while this catches up.
	cfg := s.embeddingConfig(ctx)
	if cfg.enabled() && len(names) > 0 {
		job.Stage = domain.StageEmbedding
		_ = s.store.UpdateJob(ctx, job)
		s.events.Publish("index.progress", job)
		go s.finishEmbedding(repo.ID, repo.Name, job, names, cfg, start)
		return job, nil
	}
	s.completeJob(ctx, repo.ID, job, start, nil)
	return job, nil
}

func (s *Service) completeJob(ctx context.Context, repoID string, job domain.IndexJob, start time.Time, embedErr error) {
	if !s.transitionJob(&job, domain.JobCompleted) {
		return
	}
	job.Stage = domain.StageCommit
	if embedErr != nil {
		job.Error = "embedding degraded: " + embedErr.Error()
	}
	job.DurationMS = time.Since(start).Milliseconds()
	job.CompletedAt = time.Now()
	_ = s.store.UpdateJob(ctx, job)
	_ = s.store.RecordMetric(ctx, domain.MetricPoint{Scope: "repository", RepositoryID: repoID, Name: "index_update_ms", Value: float64(job.DurationMS), Timestamp: time.Now()})
	s.events.Publish("index.completed", job)
}

func (s *Service) finishEmbedding(repoID, project string, job domain.IndexJob, blobNames []string, cfg EmbeddingConfig, start time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	embedStart := time.Now()
	_, err := s.embedMissing(WithOperation(ctx, NewOperation("", project)), cfg, blobNames)
	s.wakeBackfill(err)
	job.EmbeddingMS = time.Since(embedStart).Milliseconds()
	s.completeJob(ctx, repoID, job, start, err)
	status := domain.RepositoryHealthy
	if err != nil {
		status = domain.RepositoryLagging
	}
	// Conditional settle: a concurrent Pause is never overwritten.
	if repo, rerr := s.store.SettleRepository(ctx, repoID, status, time.Now()); rerr == nil {
		s.events.Publish("repository.updated", repo)
	}
}

// EnsureEmbeddingsAsync backfills vectors for blobs uploaded outside a sync
// job (the BCE batch-upload path). project is only for the model call log.
func (s *Service) EnsureEmbeddingsAsync(project string, blobNames []string) {
	if len(blobNames) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		cfg := s.embeddingConfig(ctx)
		if !cfg.enabled() {
			return
		}
		_, err := s.embedMissing(WithOperation(ctx, NewOperation("", project)), cfg, blobNames)
		s.wakeBackfill(err)
	}()
}

// wakeBackfill hands chunks a worker left behind to the backfill right away
// when a rate limit or the worker's deadline stopped it. Other failures keep
// waiting for the periodic pass: the provider is likely down, and listing the
// missing chunks is an expensive query.
func (s *Service) wakeBackfill(err error) {
	if err != nil {
		s.embedBacklog.Store(true)
	}
	if !isRateLimited(err) && !errors.Is(err, context.DeadlineExceeded) {
		return
	}
	select {
	case s.embedWake <- struct{}{}:
	default:
	}
}

// StartEmbeddingBackfill resumes vector backfill for chunks that never got
// embeddings — typically because a restart killed the async worker an upload
// had started (upload-triggered workers only ever cover their own blobs, so
// nothing else would retry). Runs shortly after boot, then periodically as a
// safety net; the claim mechanism prevents double work with upload workers.
func (s *Service) StartEmbeddingBackfill() {
	go func() {
		if !s.pause(15 * time.Second) {
			return
		}
		for {
			s.drainMissingEmbeddings()
			select {
			case <-s.embedWake:
			case <-time.After(10 * time.Minute):
			case <-s.stopCtx.Done():
				return
			}
		}
	}()
}

// pause waits d; false means the service is stopping.
func (s *Service) pause(d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-s.stopCtx.Done():
		return false
	}
}

func (s *Service) drainMissingEmbeddings() {
	for s.stopCtx.Err() == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		cfg := s.embeddingConfig(ctx)
		if !cfg.enabled() {
			cancel()
			return
		}
		if wait := cfg.limiter.stalled(cfg); wait > 0 {
			cancel()
			slog.Info("embedding backfill: rate limited; resuming after cooldown", "wait", wait.Round(time.Second).String())
			if !s.pause(wait) {
				return
			}
			continue
		}
		// Blobs other workers hold and rejected chunks still count as missing;
		// ask for that many more so they cannot crowd out the actual work.
		s.embedMu.Lock()
		skip := min(len(s.embedding)+len(s.embedRejected), 2000)
		s.embedMu.Unlock()
		names, err := s.store.BlobsMissingEmbeddings(ctx, cfg.Model, cfg.requestDimensions(), 100+skip)
		if err != nil {
			slog.Warn("embedding backfill: listing missing blobs failed", "error", err)
		}
		if err != nil || len(names) == 0 {
			if err == nil {
				s.embedBacklog.Store(false)
			}
			cancel()
			return
		}
		done, err := s.embedMissing(WithOperation(ctx, NewOperation("", "")), cfg, names)
		cancel()
		// Without progress or error, all that is left is held by other workers
		// or refused by the provider.
		s.embedBacklog.Store(done > 0 || err != nil)
		if err != nil {
			slog.Warn("embedding backfill: batch error", "embedded", done, "error", err)
		} else if done > 0 {
			slog.Info("embedding backfill: batch committed", "embedded", done)
		}
		// A rate limit only pauses the pass (at the top of the loop), and a
		// failed group does not hold up the others while there is progress.
		// Zero progress means the embedder is down or another worker holds the
		// claims; stop and let the next periodic pass pick it up.
		if done == 0 && !isRateLimited(err) {
			return
		}
	}
}

// embedMissing embeds every chunk of the given blobs that has no vector for
// the configured model yet. Blobs are claimed so concurrent sync jobs and the
// batch-upload path never embed the same blob twice; already-embedded chunks
// are skipped, which makes retries after partial failures cheap.
func (s *Service) embedMissing(ctx context.Context, cfg EmbeddingConfig, blobNames []string) (int, error) {
	if cfg.limiter.stalled(cfg) > 0 {
		return 0, errEmbedCooling // before spending summary calls on this pass
	}
	claimed := s.claimEmbedding(blobNames)
	defer s.releaseEmbedding(claimed)
	if len(claimed) == 0 {
		return 0, nil
	}
	chunks, err := s.store.ChunksByBlobNames(ctx, claimed)
	if err != nil || len(chunks) == 0 {
		return 0, err
	}
	// Only presence and width matter here. Look them up in batches: a publish
	// passes every file of the project, and holding all its vectors at once
	// costs hundreds of megabytes. A vector of another width than the
	// configured one is stale (the width setting changed) and gets
	// re-embedded; the upsert replaces it.
	want := cfg.requestDimensions()
	embedded := make(map[string]bool, len(chunks))
	for start := 0; start < len(chunks); start += embedLookupBatch {
		batch := chunks[start:min(start+embedLookupBatch, len(chunks))]
		ids := make([]string, len(batch))
		for i, c := range batch {
			ids[i] = c.ID
		}
		vectors, err := s.store.EmbeddingsByChunkIDs(ctx, ids, cfg.Model)
		if err != nil {
			return 0, err
		}
		for id, v := range vectors {
			embedded[id] = want == 0 || len(v) == want
		}
	}
	// Vectors are keyed by content hash, so chunks sharing a hash need only
	// one embedding call — keep the first of each (hash-less legacy chunks
	// all pass). This matters during rapid re-uploads, when two versions of
	// a file are pending at once and most chunks are shared between them.
	seenHash := map[string]bool{}
	pending := make([]domain.Chunk, 0, len(chunks))
	for _, c := range chunks {
		if embedded[c.ID] || s.isEmbedRejected(cfg.Model, c.ID) {
			continue
		}
		if c.ContentHash != "" {
			if seenHash[c.ContentHash] {
				continue
			}
			seenHash[c.ContentHash] = true
		}
		pending = append(pending, c)
	}
	if len(pending) == 0 {
		return 0, nil
	}
	needed := map[string]bool{}
	for _, c := range pending {
		needed[c.BlobName] = true
	}
	uniq := make([]string, 0, len(needed))
	for name := range needed {
		uniq = append(uniq, name)
	}
	blobs, err := s.store.BlobsByNames(ctx, uniq)
	if err != nil {
		return 0, err
	}
	blobContent := make(map[string]string, len(blobs))
	blobPath := make(map[string]string, len(blobs))
	blobLines := make(map[string][]string, len(blobs))
	for _, b := range blobs {
		blobContent[b.Name] = b.Content
		blobPath[b.Name] = b.Path
		blobLines[b.Name] = strings.Split(b.Content, "\n")
	}
	// Skip chunks whose blob was concurrently deleted instead of failing the
	// whole backfill batch for one missing blob.
	live := pending[:0]
	texts := make([]string, 0, len(pending))
	for _, c := range pending {
		lines, ok := blobLines[c.BlobName]
		if !ok {
			continue
		}
		live = append(live, c)
		texts = append(texts, chunkTextLines(lines, c))
	}
	pending = live
	if len(pending) == 0 {
		return 0, nil
	}
	// Summary enrichment rides the background path only: summaries are
	// generated before embedding so the vector includes them, then persisted
	// for rerank-document enrichment at query time. Chunks the budget (or a
	// missing enhancer configuration) skips embed with path+symbol enrichment
	// alone. Two tiers: deterministic rule descriptions first (free, always
	// on), then the budgeted LLM pass for config-ish files no rule covered.
	applySummaries := func(summaries map[string]string) {
		if len(summaries) == 0 {
			return
		}
		_ = s.store.UpdateChunkSummaries(ctx, summaries)
		for i := range pending {
			if summary, ok := summaries[pending[i].ID]; ok {
				pending[i].Summary = summary
			}
		}
	}
	applySummaries(ruleSummaries(pending, blobPath, blobContent))
	if enh := s.enhanceConfig(ctx); enh.summariesEnabled() {
		applySummaries(s.summarizeChunks(ctx, enh, pending, texts, blobPath))
	}
	sent := make([]sentCode, len(pending))
	for i, c := range pending {
		texts[i] = embedDocText(blobPath[c.BlobName], c, texts[i])
		sent[i] = sentCode{texts[i], []domain.CodeRef{chunkRef(blobPath[c.BlobName], c)}}
	}
	// Embed and commit in independent concurrent groups: a deadline or API
	// error near the end of a big backlog batch must not discard vectors
	// already computed (the old all-or-nothing commit wedged the backfill on
	// one oversized batch forever), and bounded concurrency keeps a whole
	// project's backlog inside the drain loop's time budget.
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		done     int
		firstErr error
	)
	sem := make(chan struct{}, embedCommitConcurrency)
	for start := 0; start < len(pending); start += embedCommitSize {
		end := start + embedCommitSize
		if end > len(pending) {
			end = len(pending)
		}
		group, groupTexts := pending[start:end], texts[start:end]
		gctx := withSentCode(ctx, sent[start:end])
		wg.Add(1)
		sem <- struct{}{}
		go func(group []domain.Chunk, groupTexts []string) {
			defer wg.Done()
			defer func() { <-sem }()
			vectors, rejected, err := embedInputs(gctx, cfg, groupTexts, "document", false)
			puts := make([]domain.ChunkEmbedding, 0, len(group))
			for i, c := range group {
				if rejected[i] {
					s.rejectEmbedding(cfg.Model, c.ID)
					slog.Warn("embedding backfill: chunk refused as too long", "path", blobPath[c.BlobName], "line", c.StartLine)
				} else if len(vectors[i]) > 0 {
					puts = append(puts, domain.ChunkEmbedding{ChunkID: c.ID, ContentHash: c.ContentHash, ModelID: cfg.Model, Dims: len(vectors[i]), Vector: vectors[i]})
				}
			}
			s.embedWrites <- struct{}{}
			defer func() { <-s.embedWrites }()
			// Vectors already paid for are stored even when a sibling batch
			// failed or the pass just ran out of time.
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			putErr := s.store.PutEmbeddings(pctx, puts)
			mu.Lock()
			defer mu.Unlock()
			if putErr == nil {
				done += len(puts)
			} else if err == nil {
				err = putErr
			}
			// A rate limit outranks other errors: it is the one callers resume.
			if firstErr == nil || (isRateLimited(err) && !isRateLimited(firstErr)) {
				firstErr = err
			}
		}(group, groupTexts)
	}
	wg.Wait()
	return done, firstErr
}

func rejectedKey(model, chunkID string) string { return model + "\x00" + chunkID }

func (s *Service) rejectEmbedding(model, chunkID string) {
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	s.embedRejected[rejectedKey(model, chunkID)] = true
}

func (s *Service) isEmbedRejected(model, chunkID string) bool {
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	return s.embedRejected[rejectedKey(model, chunkID)]
}

func (s *Service) claimEmbedding(names []string) []string {
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	out := make([]string, 0, len(names))
	for _, n := range names {
		if s.embedding[n] {
			continue
		}
		s.embedding[n] = true
		out = append(out, n)
	}
	return out
}

// embeddingPending reports whether some of the blobs may still lack vectors: a
// worker is on them now, or there is a backlog, which may include them (finding
// out for sure is an expensive query).
func (s *Service) embeddingPending(names []string) bool {
	if s.embedBacklog.Load() {
		return true
	}
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	return len(s.embedding) > 0 && slices.ContainsFunc(names, func(n string) bool { return s.embedding[n] })
}

func (s *Service) releaseEmbedding(names []string) {
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	for _, n := range names {
		delete(s.embedding, n)
	}
}

func (s *Service) failJob(ctx context.Context, repo domain.Repository, job domain.IndexJob, cause error) (domain.IndexJob, error) {
	if !s.transitionJob(&job, domain.JobFailed) {
		return job, cause
	}
	job.Stage = domain.StageFailed
	job.Error = cause.Error()
	job.DurationMS = time.Since(job.CreatedAt).Milliseconds()
	job.CompletedAt = time.Now()
	_ = s.store.UpdateJob(ctx, job)
	if current, err := s.store.RepositoryByID(ctx, repo.ID); err == nil {
		repo.Paused = current.Paused
	}
	repo.Settle(domain.RepositoryFailed)
	repo.IndexLagMS = job.DurationMS
	repo.UpdatedAt = time.Now()
	_ = s.store.UpdateRepository(ctx, repo)
	s.events.Publish("index.failed", job)
	return job, cause
}

// transitionJob moves job to next if the lifecycle allows it. An illegal move
// is a bug in the caller, not a client error: it is logged and refused so a
// terminal job is never silently revived or re-finished.
func (s *Service) transitionJob(job *domain.IndexJob, next domain.JobStatus) bool {
	if !job.Status.CanTransition(next) {
		slog.Error("illegal index job transition", "job", job.ID, "from", job.Status, "to", next)
		return false
	}
	job.Status = next
	return true
}

// ReconcileInterruptedJobs settles jobs a previous process left running: a
// crash or restart mid-sync otherwise leaves them running and their
// repository indexing forever. Jobs that already reached the embedding
// stage had their lexical index committed, so they complete with a note
// (the periodic backfill embeds what is missing) and the repository is
// lagging; earlier stages fail. Call once at startup, before serving —
// the deployment is single-instance, so every running job is orphaned then.
func (s *Service) ReconcileInterruptedJobs(ctx context.Context) {
	jobs, err := s.store.JobsByStatus(ctx, domain.JobRunning)
	if err != nil {
		slog.Warn("job reconciliation skipped", "error", err)
		return
	}
	for _, job := range jobs {
		repoStatus := domain.RepositoryFailed
		if job.Stage == domain.StageEmbedding {
			job.Status, job.Stage = domain.JobCompleted, domain.StageCommit
			repoStatus = domain.RepositoryLagging
		} else {
			job.Status, job.Stage = domain.JobFailed, domain.StageFailed
		}
		job.Error = domain.JobInterruptedError
		job.CompletedAt = time.Now()
		if err := s.store.UpdateJob(ctx, job); err != nil {
			slog.Warn("job reconciliation failed", "job", job.ID, "error", err)
			continue
		}
		if repo, err := s.store.RepositoryByID(ctx, job.RepositoryID); err == nil && (repo.Status == domain.RepositoryIndexing || repoStatus == domain.RepositoryLagging && repo.Status == domain.RepositoryHealthy) {
			repo.Settle(repoStatus)
			repo.UpdatedAt = time.Now()
			_ = s.store.UpdateRepository(ctx, repo)
		}
	}
	if len(jobs) > 0 {
		slog.Info("reconciled interrupted index jobs", "count", len(jobs))
	}
}

// ResolveCheckpoint materializes the effective blob set for a BCE search:
// base checkpoint minus deleted blobs plus added blobs. When the set changes a
// new checkpoint snapshot is persisted so the client can send deltas next time.
func (s *Service) ResolveCheckpoint(ctx context.Context, checkpointID string, added, deleted []string) (string, []string, error) {
	// Fast path: unchanged checkpoint reuses the cached sorted manifest
	// directly without rebuilding the map or re-sorting thousands of names.
	if checkpointID != "" && len(added) == 0 && len(deleted) == 0 {
		snapshot, err := s.store.SnapshotByID(ctx, checkpointID)
		if err != nil {
			return "", nil, fmt.Errorf("checkpoint %s: %w", checkpointID, err)
		}
		return checkpointID, snapshot.BlobNames, nil
	}
	set := map[string]bool{}
	if checkpointID != "" {
		snapshot, err := s.store.SnapshotByID(ctx, checkpointID)
		if err != nil {
			// Unknown checkpoints must fail loudly: silently continuing with
			// only the delta blobs would search a fraction of the workspace.
			return "", nil, fmt.Errorf("checkpoint %s: %w", checkpointID, err)
		}
		for _, name := range snapshot.BlobNames {
			set[name] = true
		}
	}
	for _, name := range deleted {
		if name != "" {
			delete(set, name)
		}
	}
	for _, name := range added {
		if name != "" {
			set[name] = true
		}
	}
	blobs := make([]string, 0, len(set))
	for name := range set {
		blobs = append(blobs, name)
	}
	sort.Strings(blobs)
	// The checkpoint ID is derived from the blob set, so clients that never
	// adopt checkpoints (ace-tool-rs sends the full blob list every search)
	// reuse one snapshot per workspace state instead of persisting a new one
	// per query. SnapshotExists checks the primary key without scanning
	// snapshot_blobs.
	id := checkpointName(blobs)
	if exists, err := s.store.SnapshotExists(ctx, id); err == nil && exists {
		return id, blobs, nil
	}
	if err := s.store.CreateSnapshot(ctx, domain.Snapshot{ID: id, ParentID: checkpointID, BlobNames: blobs, CreatedAt: time.Now()}); err != nil {
		return "", nil, err
	}
	return id, blobs, nil
}

// PublishSnapshot persists the full blob set a managed project publishes as
// a content-addressed snapshot (the same ID an MCP checkpoint of identical
// content gets) and returns its ID. CreateSnapshot always runs: on an
// existing ID it refreshes created_at, resetting the orphan-GC grace clock
// before the project row links it.
func (s *Service) PublishSnapshot(ctx context.Context, names []string) (string, error) {
	set := make(map[string]bool, len(names))
	blobs := make([]string, 0, len(names))
	for _, name := range names {
		if name != "" && !set[name] {
			set[name] = true
			blobs = append(blobs, name)
		}
	}
	sort.Strings(blobs)
	id := checkpointName(blobs)
	if err := s.store.CreateSnapshot(ctx, domain.Snapshot{ID: id, BlobNames: blobs, CreatedAt: time.Now()}); err != nil {
		return "", err
	}
	return id, nil
}

// checkpointName is content-addressed over the sorted visible blob set.
func checkpointName(blobs []string) string {
	h := sha256.New()
	for _, name := range blobs {
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{'\n'})
	}
	return "ckpt_" + hex.EncodeToString(h.Sum(nil))[:32]
}

// SearchBlobNames runs retrieval over an explicit blob set — the BCE search
// path, where visibility comes from a resolved checkpoint rather than a
// repository manifest.
func (s *Service) SearchBlobNames(ctx context.Context, query string, names []string, maxOutput int) (SearchResponse, error) {
	return s.SearchBlobNamesWithFilter(ctx, query, names, maxOutput, SearchFilter{})
}

// SearchBlobNamesWithFilter narrows the candidate blob set by path_prefix /
// exclude_paths before entering prefilter or retrieval. An inactive filter
// executes the exact unfiltered path.
func (s *Service) SearchBlobNamesWithFilter(ctx context.Context, query string, names []string, maxOutput int, filter SearchFilter) (SearchResponse, error) {
	// Heavy workspaces first pass through the in-database prefilter
	// (prefilter.go): only the files nominated by the lexical / semantic /
	// structural signals get loaded and ranked, which is what keeps a
	// 12k-file project inside the latency budget. "Heavy" is decided by file
	// count or by stored chunk total (shouldPrefilter) — chunk-dense mid-size
	// projects cost like large ones. The prefilter also settles ghost-blob
	// accounting (missing = referenced but never uploaded), since skipping
	// most blobs is now intentional, and hands over the query-embed channel
	// it started so the pipeline reuses the same embedding call.
	ctx = startOperation(ctx)
	begin := time.Now()
	ghostBlobs := 0
	if filter.Active() {
		paths, err := s.store.BlobPaths(ctx, names)
		if err != nil {
			return SearchResponse{}, err
		}
		ghostBlobs = max(0, len(names)-len(paths))
		filtered := make([]string, 0, len(names))
		for _, n := range names {
			if p, ok := paths[n]; ok && filter.Matches(p) {
				filtered = append(filtered, n)
			}
		}
		if len(filtered) == 0 {
			formatted := format(nil, nil, nil, false, false, false)
			if ghostBlobs > 0 {
				formatted = missingBlobsNote(ghostBlobs) + formatted
			}
			return SearchResponse{
				FormattedRetrieval: formatted,
				MissingBlobs:       ghostBlobs,
				DurationMS:         math.Round(float64(time.Since(begin).Microseconds())/10) / 100,
			}, nil
		}
		names = filtered
	}
	deadline := begin.Add(searchBudget)
	requested := len(names)
	missing := -1
	// The query embedding (a network round trip) and the term expansion (an
	// LLM round trip, ~2s) need only the query, so both start before the
	// prefilter probe and blob loading on every workspace and overlap them
	// instead of queueing behind them.
	embedCh := s.startQueryEmbed(ctx, query)
	var expandCh <-chan queryExpansion
	if needsTermExpansion(query) {
		expandCh = s.startTermExpand(ctx, query)
	}
	probeStart := time.Now()
	counts, heavy := s.shouldPrefilter(ctx, names)
	probeMS := int(time.Since(probeStart).Milliseconds())
	// The prefilter picks files by their stored vectors, so files still being
	// embedded can be left out without a trace among the candidates.
	incomplete := heavy && s.embeddingPending(names)
	var pfDiag prefilterDiag
	if heavy {
		var subset []string
		var found int
		var ch <-chan queryEmbedResult
		subset, found, ch, pfDiag = s.prefilterBlobNames(ctx, query, names, counts, embedCh, deadline, probeMS)
		embedCh = ch // nil on the prefilter's error path: the pipeline re-embeds
		if ch != nil {
			missing = requested - found
			if len(subset) > 0 {
				names = subset
			}
		}
	}
	prefiltered := time.Now()
	// One round trip for the whole workspace: per-name queries would cost a
	// SELECT plus a decrypt handshake per blob, which dominates search latency
	// on workspaces with thousands of files.
	blobs, err := s.store.BlobsByNames(ctx, names)
	if err != nil {
		return SearchResponse{}, err
	}
	blobLoadMS := int(time.Since(prefiltered).Milliseconds())
	byName := make(map[string]domain.Blob, len(blobs))
	for _, b := range blobs {
		byName[b.Name] = b
	}
	files := make([]domain.RepositoryFile, 0, len(blobs))
	for _, name := range names {
		blob, ok := byName[name]
		if !ok {
			continue
		}
		files = append(files, domain.RepositoryFile{BlobName: blob.Name, Path: blob.Path, Content: blob.Content})
	}
	result := s.searchWith(ctx, query, files, maxOutput, embedCh, expandCh, deadline)
	result.Incomplete = result.Incomplete || incomplete
	result.Stages.LoadMS += blobLoadMS
	result.Stages.PrefilterProbeMS = probeMS
	if pfDiag.Used {
		result.Stages.PrefilterPathsMS = pfDiag.PathsMS
		result.Stages.PrefilterSymbolsMS = pfDiag.SymbolsMS
		result.Stages.PrefilterVectorMS = pfDiag.VectorMS
	}
	// DurationMS covers this whole call, not just the pipeline: on a heavy
	// workspace the prefilter and blob loading ran before it and used to be
	// invisible to the latency metric — a 30k-file project answering in 10s
	// end to end showed up as 4.5s samples.
	result.PrefilterMS = math.Round(float64(prefiltered.Sub(begin).Microseconds())/10) / 100
	result.DurationMS = math.Round(float64(time.Since(begin).Microseconds())/10) / 100
	// Ghost files: the checkpoint references blob names whose content never
	// made it into the store (the upload was rejected — quota, size — but the
	// client cached its manifest as sent and won't retry). Without this note
	// retrieval quietly degrades with no signal to the caller.
	if missing < 0 {
		missing = requested - len(files)
	}
	missing += ghostBlobs
	if missing > 0 {
		result.MissingBlobs = missing
		result.FormattedRetrieval = missingBlobsNote(missing) + result.FormattedRetrieval
	}
	if isTrial(ctx) {
		return result, nil
	}
	// BCE searches are the only search traffic in MCP-only deployments;
	// without this sample the overview latency profile sits at zero forever.
	// The sample is retrieval time minus one thing: inline embedding of vectors a
	// fresh upload hasn't backfilled yet is one-off indexing debt, and
	// counting it made every "first search after upload" a fake P99 outlier.
	// Companion samples for the admin analytics page: a 0/1 per search feeds
	// the hourly degraded-rate curve, and the inline-embedding debt (recorded
	// only when paid) feeds the first-query cost curve. The inserts are
	// bookkeeping, so they run off the response path.
	degradedVal := 0.0
	if result.Degraded {
		degradedVal = 1
	}
	now := time.Now()
	points := []domain.MetricPoint{
		{Scope: "ace", UserID: metricUser(ctx), Name: "search_latency_ms", Value: max(0, result.DurationMS-result.InlineEmbedMS), Timestamp: now},
		{Scope: "ace", Name: "search_degraded", Value: degradedVal, Timestamp: now},
	}
	if result.InlineEmbedMS > 0 {
		points = append(points, domain.MetricPoint{Scope: "ace", Name: "inline_embed_ms", Value: result.InlineEmbedMS, Timestamp: now})
	}
	mctx := context.WithoutCancel(ctx)
	go func() {
		for _, pt := range points {
			_ = s.store.RecordMetric(mctx, pt)
		}
	}()
	s.events.Publish("latency.updated", map[string]any{"duration_ms": result.DurationMS})
	return result, nil
}

type metricUserKey struct{}

// WithMetricUser attributes the search latency samples recorded under ctx to
// a user, backing the console's personal latency profile. The HTTP auth
// layers set it once per request; an empty ID records unattributed samples.
func WithMetricUser(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, metricUserKey{}, userID)
}

func metricUser(ctx context.Context) string {
	id, _ := ctx.Value(metricUserKey{}).(string)
	return id
}

// SearchRepository runs retrieval over the repository's current file manifest
// (the console path) and records the observed latency as a metric.
func (s *Service) SearchRepository(ctx context.Context, repoID, query string, maxOutput int) (SearchResponse, error) {
	return s.SearchRepositoryWithFilter(ctx, repoID, query, maxOutput, SearchFilter{})
}

// SearchRepositoryWithFilter mirrors SearchRepository with an optional
// stateless path filter applied before retrieval.
func (s *Service) SearchRepositoryWithFilter(ctx context.Context, repoID, query string, maxOutput int, filter SearchFilter) (SearchResponse, error) {
	ctx = startOperation(ctx)
	files, err := s.store.RepositoryFiles(ctx, repoID)
	if err != nil {
		return SearchResponse{}, err
	}
	start := time.Now()
	if filter.Active() {
		filtered := make([]domain.RepositoryFile, 0, len(files))
		for _, f := range files {
			if filter.Matches(f.Path) {
				filtered = append(filtered, f)
			}
		}
		if len(filtered) == 0 {
			return SearchResponse{
				FormattedRetrieval: format(nil, nil, nil, false, false, false),
				DurationMS:         math.Round(float64(time.Since(start).Microseconds())/10) / 100,
			}, nil
		}
		files = filtered
	}
	result := s.search(ctx, query, files, maxOutput)
	_ = s.store.RecordMetric(ctx, domain.MetricPoint{Scope: "repository", RepositoryID: repoID, UserID: metricUser(ctx), Name: "search_latency_ms", Value: max(0, result.DurationMS-result.InlineEmbedMS), Timestamp: time.Now()})
	_ = s.store.UpdateRepositoryLatency(ctx, repoID, result.DurationMS, time.Now())
	s.events.Publish("latency.updated", map[string]any{"repository_id": repoID, "duration_ms": time.Since(start).Seconds() * 1000})
	return result, nil
}

type candidate struct {
	chunk     domain.Chunk
	path      string
	content   string
	lex       float64
	pathScore float64
	symbol    float64
	semantic  float64
	rerank    float64
}

func (c *candidate) structuralTotal() float64 { return c.pathScore + c.symbol }

const (
	rrfK          = 60
	rankDepth     = 100
	maxHits       = 12
	minCosine     = 0.05
	queryEmbedTTL = 8 * time.Second
)

// DefaultMaxOutputTokens is the retrieval output budget applied when neither
// the user preference nor the request specifies one. Kept moderate so a few
// retrievals don't dominate an agent's context window.
const DefaultMaxOutputTokens = 6400

// Latency budget. One search answers within searchBudget of wall clock: every
// external wait below draws on what remains of it instead of spending its own
// full TTL. In-flight calls keep their generous per-call TTLs and their
// cooldown semantics — the pipeline merely stops waiting and continues on the
// signals already in hand, with the existing degraded / low-confidence notes
// telling the caller which paths sat out. When the platform is healthy every
// stage runs exactly as before; only the tail-latency searches that used to
// blow past the budget get trimmed.
const (
	searchBudget     = 5 * time.Second
	queryEmbedWait   = 2 * time.Second         // cap on waiting for the query vector
	rerankMinBudget  = 800 * time.Millisecond  // below this a rerank round is not worth firing
	firstRerankFloor = 1200 * time.Millisecond // time the prefilter leaves for the first rerank round
	rerankRoom       = 1800 * time.Millisecond // time other stages leave for a rerank round
	finishReserve    = 200 * time.Millisecond  // local post-processing tail
)

// search is the retrieval pipeline: chunk-level candidates → three ranking
// paths (BM25 lexical, path/symbol structural, dense semantic) fused with
// reciprocal rank fusion → cross-encoder rerank of the head → curation
// (per-file diversity, adjacent-span merge, small-span padding) → token
// budget → XML context block. Every path degrades independently; a search
// never fails outright because a model server is down.
func (s *Service) search(ctx context.Context, query string, files []domain.RepositoryFile, maxOutput int) SearchResponse {
	return s.searchWith(ctx, query, files, maxOutput, nil, nil, time.Now().Add(searchBudget))
}

// searchWith is search with an optionally pre-started query embed, term
// expansion, and unified end-to-end deadline: the large-workspace prefilter
// already needed the query vector for its semantic signal, and handing the
// channel and deadline over means one embedding API call per search and one
// shared 5s budget covering prefilter, load, scoring, and reranking.
func (s *Service) searchWith(ctx context.Context, query string, files []domain.RepositoryFile, maxOutput int, embedCh <-chan queryEmbedResult, expandCh <-chan queryExpansion, deadline time.Time) SearchResponse {
	started := time.Now()
	if deadline.IsZero() {
		deadline = started.Add(searchBudget)
	}
	// The query embedding is a network round trip (hundreds of ms against a
	// cloud model), so it runs concurrently with candidate collection and the
	// lexical/structural scoring instead of serializing after them.
	if embedCh == nil {
		embedCh = s.startQueryEmbed(ctx, query)
	}
	// Speculative prefetch only: identifier-free queries are LIKELY broad, so
	// the LLM decomposition starts now to hide its latency. Whether broad mode
	// actually engages is decided by the first-pass rerank score below, not by
	// the query's surface shape.
	var decomposeCh <-chan []string
	if queryLooksBroad(query) {
		decomposeCh = s.startDecompose(ctx, query)
	}
	// Queries with segments in spaceless scripts tokenize into opaque blobs
	// the lexical/structural paths can't use; expansion starts concurrently
	// with everything below. Terms feed recall, while a faithful English
	// restatement preserves the query's operations and scope for reranking.
	if expandCh == nil && needsTermExpansion(query) {
		expandCh = s.startTermExpand(ctx, query)
	}
	collectStart := time.Now()
	candidates := s.collectCandidates(ctx, files)
	collectMS := int(time.Since(collectStart).Milliseconds())
	// Three retrieval paths fused with reciprocal rank fusion: BM25 over
	// code-aware tokens, path/symbol structure, and dense vectors. BM25 runs
	// concurrently with the semantic path; each writes only its own candidate
	// field (lex vs semantic).
	lexDone := make(chan struct{})
	var bm25MS int // written before close(lexDone), read after <-lexDone
	var bm25Diag bm25Stats
	go func() {
		defer close(lexDone)
		bm25Start := time.Now()
		bm25Diag = s.bm25Score(ctx, candidates, codeTokens(query))
		bm25MS = int(time.Since(bm25Start).Milliseconds())
	}()
	structuralTerms := tokens(query)
	for _, cand := range candidates {
		scoreStructural(cand, structuralTerms)
	}
	structRank := rankBy(candidates, func(c *candidate) float64 { return c.structuralTotal() })
	// Right after an upload the best candidates have no vectors yet. Which ones
	// to embed does not depend on the query vector, so both go out together.
	early := s.startCandidateEmbeds(ctx, candidates, deadline, lexDone)
	// The query vector earns a bounded wait drawn from the unified deadline:
	// always drain an already-ready buffered result first, otherwise wait up to
	// min(queryEmbedWait, remaining budget above rerankRoom + finishReserve).
	stages := SearchStages{LoadMS: collectMS}
	var embedRes queryEmbedResult
	waitStart := time.Now()
	select {
	case embedRes = <-embedCh:
	default:
		waitCap := queryEmbedWait
		if rem := time.Until(deadline) - rerankRoom - finishReserve; rem < waitCap {
			waitCap = max(0, rem)
		}
		if waitCap > 0 {
			select {
			case embedRes = <-embedCh:
			case <-time.After(waitCap):
			}
		}
	}
	stages.EmbedWaitMS = int(time.Since(waitStart).Milliseconds())
	stages.EmbedCached = embedRes.cached
	stages.EmbedMS = embedRes.durMS
	semStart := time.Now()
	semRank, degraded, pendingVectors, inlineEmbedMS := s.semanticRank(ctx, embedRes, candidates, deadline, lexDone, early)
	stages.PendingVectors = pendingVectors
	stages.VectorMS = max(0, int(time.Since(semStart).Milliseconds())-int(inlineEmbedMS))
	<-lexDone
	<-early.picked // it reads the lexical scores, which change below
	stages.BM25MS = bm25MS
	stages.BM25Hits = bm25Diag.Hits
	stages.BM25Misses = bm25Diag.Misses
	stages.BM25TokMS = bm25Diag.TokenizeMS
	stages.BM25ScoreMS = bm25Diag.ScoreMS
	stages.BM25Terms = bm25Diag.Terms
	stages.BM25DBFallback = bm25Diag.DBFallback
	lexRank := rankBy(candidates, func(c *candidate) float64 { return c.lex })

	fused := map[int]float64{}
	weights := RRFWeightsValue(s.cachedSettings(ctx)["rrf_weights"])
	fuseRanks := func() {
		addRank(fused, lexRank, weights.Lexical)
		addRank(fused, structRank, weights.Structural)
		addRank(fused, semRank, weights.Semantic)
	}
	fuseRanks()
	// Zero weights must not turn an outage into "no relevant code": when the
	// enabled paths return nothing (semantic-only while the embedding backend
	// is down), this query falls back to the default weights.
	if len(fused) == 0 && weights != defaultRRFWeights() {
		weights = defaultRRFWeights()
		fuseRanks()
	}
	// Expanded terms fold in before the first rerank when they are already in
	// hand — a zero-blocking drain, not a bounded wait. Production showed the
	// expansion LLM taking 1.9–5.5s (median ~3.4s) while the old 1.5s wait
	// almost never saw it arrive: 20 of 23 waits ran out empty-handed, adding
	// ~1.4s to every spaceless-script query for nothing. A heavy workspace
	// starts the expansion before the prefilter, so it can still be ready
	// here; a late arrival folds in at the broad-mode stage below.
	var expansion queryExpansion
	if expandCh != nil {
		select {
		case expansion = <-expandCh:
			expandCh = nil // single write; a second receive would hang
			stages.ExpandReady = true
			if len(expansion.Terms) > 0 {
				fuseStart := time.Now()
				s.fuseExpandedTerms(ctx, candidates, expansion.Terms, fused, weights)
				stages.FuseMS = int(time.Since(fuseStart).Milliseconds())
			}
		default:
		}
	}
	// Architecture/config-intent queries get the manifest prior in the first
	// pass: waiting for broad mode would lose it whenever some code chunk
	// scores ≥ the broad threshold on rerank and keeps the pipeline focused.
	structuralIntent := queryWantsStructure(query)
	// Structural intent or a degraded semantic path (e.g. vectors still
	// backfilling after an upload) makes broad mode likely, so the
	// decomposition prefetch widens to those cases: it runs behind the
	// first-pass rerank instead of serializing after it. Clearly focused
	// queries outside these gates still skip the speculative LLM call.
	if decomposeCh == nil && (structuralIntent || degraded) {
		decomposeCh = s.startDecompose(ctx, query)
	}
	applyManifestPrior := func() {
		boost := make([]float64, len(candidates))
		for i, c := range candidates {
			boost[i] = manifestBoost(logicalPath(c.path))
		}
		addRank(fused, rankByValues(candidates, boost), weights.Structural)
	}
	if structuralIntent {
		applyManifestPrior()
	}
	order := buildOrder(candidates, fused)
	// Preserve the cross-lingual rerank view, but never score a bare keyword
	// bag as if it were equivalent to the question when a faithful restatement
	// exists: per-document max could otherwise promote a field mention over
	// the operation being sought. The original text stays in the additional
	// view so exact identifiers, exclusions and boundaries remain visible.
	// Fallback order: restatement > keyword bag > nothing — a failed
	// restatement (malformed JSON, truncation) must not reopen the
	// cross-lingual blind spot the expansion exists to close.
	expandQueries := func(base []string) []string {
		switch {
		case expansion.RerankQuery != "":
			expandedQuery := "Original query (preserve all constraints):\n" + query +
				"\n\nEnglish restatement of the same query:\n" + expansion.RerankQuery
			return append(append([]string(nil), base...), expandedQuery)
		case len(expansion.Terms) > 0:
			// Legacy behavior, kept only as the degraded path: English
			// vocabulary for the reranker beats no English view at all.
			return append(append([]string(nil), base...), strings.Join(expansion.Terms, " "))
		default:
			return base
		}
	}
	// First pass: rerank against the original query (plus its restatement when
	// available). A strong head score means a chunk directly answers the query
	// — the focused pipeline stands unchanged. A weak head means the answer is
	// spread across the codebase (or absent), so retrieval re-runs in broad
	// mode. Without a rerank signal the surface heuristic is the fallback
	// classifier.
	// The first pass gets all the time left. Cutting it short to hold room for
	// broad mode cost both rounds when the reranker was slow: each was paid for
	// and cancelled. Broad mode still reranks when enough time remains.
	firstBudget := time.Until(deadline) - finishReserve
	rerankStart := time.Now()
	order, rerankTop, steep, reranked := s.applyRerank(ctx, query, expandQueries(nil), candidates, order, false, firstBudget)
	stages.RerankBudgetMS = int(firstBudget.Milliseconds())
	stages.RerankMS = int(time.Since(rerankStart).Milliseconds())
	stages.Reranked = reranked
	// A weak head alone no longer engages broad mode: a cliff-shaped head
	// (steep) means a few chunks directly answer a focused question whose
	// absolute scores just run low — wiring questions in a repo saturated
	// with the query's vocabulary, typically cross-lingual. Rebuilding the
	// order and skeletonizing would push exactly those chunks out.
	broad := rerankTop < broadEngageTop && !steep
	if !reranked {
		broad = queryLooksBroad(query)
	}
	var subQueries []string
	stages.Broad = broad
	if broad {
		broadStart := time.Now()
		// Second pass, coverage-oriented: sub-query decomposition and the
		// manifest-file prior fold into the fusion map, the order is rebuilt
		// (first-pass truncation is void), and the rerank re-runs against the
		// original query plus every sub-query in parallel, keeping the
		// per-document maximum.
		//
		// The rebuild re-sorts purely by fused (RRF) mass, which measures
		// breadth; the chunks that directly answered the query in the first
		// pass may hold little of it. They get pinned back into the head so
		// the second rerank window is guaranteed to re-score them — under
		// per-document max they keep their slots only by winning again.
		var firstHead []int
		if reranked {
			firstHead = append(firstHead, order[:min(broadProtectHits, len(order))]...)
		}
		if decomposeCh == nil {
			decomposeCh = s.startDecompose(ctx, query)
		}
		// Bounded wait, keeping at least a minimal rerank round in reserve:
		// the decomposition was usually prefetched and is ready by now; when it
		// is not, going wide on the manifest prior and expansion terms alone
		// beats spending the rest of the budget on an LLM round trip.
		select {
		case subQueries = <-decomposeCh:
		case <-time.After(time.Until(deadline) - rerankMinBudget - finishReserve):
		}
		// The decompose wait above covered an LLM round trip, so the term
		// expansion (launched earlier, smaller output) is normally ready now;
		// still never worth blocking on if it isn't.
		if expandCh != nil {
			select {
			case expansion = <-expandCh:
				expandCh = nil
				if len(expansion.Terms) > 0 {
					s.fuseExpandedTerms(ctx, candidates, expansion.Terms, fused, weights)
				}
			default:
			}
		}
		if !structuralIntent { // already folded into fused in the first pass
			applyManifestPrior()
		}
		stages.BroadSubs = len(subQueries)
		stages.BroadBM25MS = s.fuseSubQueries(ctx, candidates, subQueries, fused, weights)
		order = pinHead(buildOrder(candidates, fused), firstHead)
		if o, top, _, ok := s.applyRerank(ctx, query, expandQueries(subQueries), candidates, order, true, time.Until(deadline)-finishReserve); ok {
			order, rerankTop, reranked = o, top, ok
		}
		stages.BroadMS = int(time.Since(broadStart).Milliseconds())
	}
	// Curation: per-file diversity cap, adjacent-span merging and small-span
	// padding shape the final context window.
	tailStart := time.Now()
	rankedOrder := order
	limit, fileCap := maxHits, perFileCap
	if broad {
		limit, fileCap = broadMaxHits, broadPerFileCap
	}
	order = diversifyOrder(candidates, order, limit, fileCap)
	// One-hop structural expansion rides along at the tail: referenced
	// type/behavioral definitions and cross-file callers rarely rank on
	// their own relevance, but complete the call chain.
	relateStart := time.Now()
	order = expandRelations(candidates, order, fused)
	stages.RelateMS = int(time.Since(relateStart).Milliseconds())
	contentByBlob := map[string]string{}
	for _, f := range files {
		if _, ok := contentByBlob[f.BlobName]; !ok {
			contentByBlob[f.BlobName] = f.Content
		}
	}
	// Split oversized files ("path#chunkNofM" pseudo blobs) are stitched back
	// together so hits merge across part boundaries and report real paths
	// with true line numbers.
	pseudo, logicalContent := buildPseudoIndex(files)
	hits := curateHits(candidates, order, fused, contentByBlob, pseudo, logicalContent)
	if broad {
		// Broad answers are candidate lists, not deep dives: long excerpts
		// shrink to skeletons (head + term-matching lines, elided runs cite
		// their line range) so the token budget spreads across many files and
		// the agent reads the cited ranges for full bodies.
		skelTerms := structuralTerms
		for _, sub := range subQueries {
			skelTerms = append(skelTerms, tokens(sub)...)
		}
		if len(expansion.Terms) > 0 {
			skelTerms = append(skelTerms, tokens(strings.Join(expansion.Terms, " "))...)
		}
		for i := range hits {
			// The head keeps full excerpts even in broad mode: when the best
			// answer is a single function, its trimmed skeleton (head lines +
			// term hits) is exactly the part that reads like imports.
			if i < broadProtectHits {
				continue
			}
			hits[i].Content = skeletonize(hits[i].Path, hits[i].StartLine, hits[i].Content, skelTerms)
		}
	}
	budget := maxOutput
	if budget <= 0 {
		budget = DefaultMaxOutputTokens
	}
	selected := make([]SearchHit, 0, len(hits))
	var budgetSkipped []SearchHit
	used := 0
	for _, hit := range hits {
		estimate := len(hit.Content) / 4
		if used+estimate > budget && len(selected) > 0 {
			budgetSkipped = append(budgetSkipped, hit)
			continue
		}
		used += estimate
		selected = append(selected, hit)
	}
	related := relatedSymbolHints(candidates, selected, pseudo)
	// A reranked head this weak means the query has no real answer in this
	// codebase — surface that instead of letting padded weak matches imply
	// the implementation was found.
	confidence := ""
	if reranked && rerankTop < rerankWeakTop {
		confidence = "low"
	}
	var more []MoreCandidate
	if confidence != "low" {
		more = collectMoreCandidates(budgetSkipped, rankedOrder, order, candidates, selected, pseudo, reranked, maxMoreCandidates)
	}
	formatted := format(selected, related, more, confidence == "low", broad, degraded)
	stages.TailMS = int(time.Since(tailStart).Milliseconds())
	stages.BudgetLeftMS = int(time.Until(deadline).Milliseconds())
	return SearchResponse{FormattedRetrieval: formatted, Hits: selected, RelatedSymbols: related, MoreCandidates: more, Confidence: confidence, DurationMS: math.Round(time.Since(started).Seconds()*100000) / 100, InlineEmbedMS: math.Round(inlineEmbedMS*100) / 100, CandidateCount: len(candidates), TokenEstimate: used, Degraded: degraded, Incomplete: pendingVectors > 0, Stages: stages}
}

// collectCandidates expands the visible files into chunk-level candidates.
// Chunks normally come from the store (written at upload time); blobs indexed
// before the chunk layer existed are chunked on the fly, which leaves
// TokenCount at zero and routes them through the BM25 fallback path.
func (s *Service) collectCandidates(ctx context.Context, files []domain.RepositoryFile) []*candidate {
	fileByBlob := map[string]domain.RepositoryFile{}
	blobNames := make([]string, 0, len(files))
	for _, f := range files {
		// Tool-dir blobs indexed before the exclusion existed must not
		// resurface via the chunk-on-the-fly fallback below.
		if toolPathExcluded(f.Path) {
			continue
		}
		if _, ok := fileByBlob[f.BlobName]; ok {
			continue
		}
		fileByBlob[f.BlobName] = f
		blobNames = append(blobNames, f.BlobName)
	}
	stored, _ := s.store.ChunksByBlobNames(ctx, blobNames)
	chunksByBlob := map[string][]domain.Chunk{}
	for _, c := range stored {
		chunksByBlob[c.BlobName] = append(chunksByBlob[c.BlobName], c)
	}
	candidates := []*candidate{}
	for _, name := range blobNames {
		f := fileByBlob[name]
		chunks := chunksByBlob[name]
		if len(chunks) == 0 {
			// Blobs indexed before the chunk layer existed: chunk on the fly.
			chunks = ChunkBlob(name, f.Path, f.Content)
		}
		lines := strings.Split(f.Content, "\n")
		for _, c := range chunks {
			start := c.StartLine - 1
			end := min(c.EndLine, len(lines))
			if start < 0 || start >= len(lines) {
				continue
			}
			candidates = append(candidates, &candidate{chunk: c, path: f.Path, content: strings.Join(lines[start:end], "\n")})
		}
	}
	return candidates
}

// queryEmbedResult carries the embedded query from the background goroutine
// into semanticRank; ok is false when the semantic path cannot contribute
// (embeddings disabled, server on cooldown, or the embed call failed).
type queryEmbedResult struct {
	cfg    EmbeddingConfig
	vec    []float32
	ok     bool
	cached bool
	durMS  int
}

// startQueryEmbed launches the query embedding concurrently with candidate
// collection and lexical scoring, serving cross-snapshot repeat queries from
// the in-process queryEmbedCache without hitting the embedding API. The
// channel is buffered so the goroutine never blocks, and failures arm the
// same cooldown as before.
func (s *Service) startQueryEmbed(ctx context.Context, query string) <-chan queryEmbedResult {
	ch := make(chan queryEmbedResult, 1)
	go func() {
		cfg := s.embeddingConfig(ctx)
		if !cfg.enabled() {
			ch <- queryEmbedResult{}
			return
		}
		cacheKey := queryEmbedCacheKey(cfg, query)
		if vec, ok := s.queryEmbedCache.get(cacheKey); ok {
			ch <- queryEmbedResult{cfg: cfg, vec: vec, ok: true, cached: true}
			return
		}
		// A dead embedding server must not add its timeout to every search:
		// after one failure the semantic path is skipped for a cooldown window.
		s.embedMu.Lock()
		down := time.Now().Before(s.embedDownUntil)
		s.embedMu.Unlock()
		if down && !isTrial(ctx) {
			ch <- queryEmbedResult{}
			return
		}
		t0 := time.Now()
		qctx, cancel := context.WithTimeout(ctx, queryEmbedTTL)
		defer cancel()
		vec, err := embedQuery(qctx, cfg, query)
		if err != nil {
			// A caller cancellation says nothing about embedding backend health,
			// and a rate limit passes quickly: the next search tries again.
			if ctx.Err() == nil && !isTrial(ctx) && !isRateLimited(err) {
				s.embedMu.Lock()
				s.embedDownUntil = time.Now().Add(30 * time.Second)
				s.embedMu.Unlock()
			}
			ch <- queryEmbedResult{}
			return
		}
		if len(vec) > 0 {
			s.queryEmbedCache.put(cacheKey, vec)
		}
		ch <- queryEmbedResult{cfg: cfg, vec: vec, ok: true, durMS: int(time.Since(t0).Milliseconds())}
	}()
	return ch
}

// semanticRank scores candidates against the embedded query and returns
// their ranking plus a degraded flag. Degraded means the semantic path did
// not contribute: embeddings disabled, the server on cooldown, the query
// embed failed, or no candidate vectors could be produced in time.
//
// Scoring happens inside the database (pgvector inner product): one query
// vector goes in, scalars come out, so the cost per search is bounded by ID
// lookups instead of shipping megabytes of float32 to Go — which is also why
// no application-side ANN structure exists anymore.
//
// pending counts the candidates left without a vector (the backfill still owes
// them), not those the provider refuses for good.
//
// early is the inline backfill started along with the query embedding, if any.
// Without one it starts here, and needs lexDone, which closes once the
// concurrent BM25 pass has filled candidate.lex.
func (s *Service) semanticRank(ctx context.Context, q queryEmbedResult, candidates []*candidate, deadline time.Time, lexDone <-chan struct{}, early *inlineEmbeds) (rank []int, degraded bool, pending int, inlineMS float64) {
	if !q.ok || len(candidates) == 0 {
		return nil, true, 0, 0
	}
	ids := make([]string, 0, len(candidates))
	chunks := make([]domain.Chunk, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.chunk.ID)
		chunks = append(chunks, c.chunk)
	}
	scores, skipped, err := s.vectorScores(ctx, chunks, q.cfg.Model, q.vec)
	if err != nil {
		return nil, true, 0, 0
	}
	// Coarse mode leaves chunks outside the refined set unscored on purpose;
	// they have vectors and must not be embedded inline.
	notMissing := make(map[string]bool, len(skipped))
	for _, id := range skipped {
		notMissing[id] = true
	}
	// Vectors can be missing right after an upload (backfill still running),
	// after an embedding-model switch, or — transiently — while the pgvector
	// migration is still copying legacy rows. The legacy fetch covers the
	// migration window (it reads the old bytea tables and costs nothing once
	// they are dropped); whatever remains is embedded inline, head first, so
	// even the first search answers with the semantic path.
	missing := make([]string, 0)
	for _, id := range ids {
		if _, ok := scores[id]; !ok && !notMissing[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		// Everything inside this block is indexing debt paid inline, not
		// retrieval work; its duration is reported separately so the latency
		// metric can subtract it (cold first queries would otherwise dominate
		// the overview P95/P99).
		inlineStart := time.Now()
		vectors, err := s.store.EmbeddingsByChunkIDs(ctx, missing, q.cfg.Model)
		if err != nil {
			vectors = map[string][]float32{}
		}
		if len(vectors) < len(missing) {
			close(early.asked)
			<-early.ready
			if len(early.sent) == 0 {
				<-lexDone
				early = s.embedCandidatesNow(ctx, q.cfg, s.withoutVector(q.cfg, embedOrder(candidates), missing, vectors), deadline, early.asked)
				<-early.ready
			}
			for id, v := range early.vectors {
				if _, ok := scores[id]; !ok {
					vectors[id] = v
				}
			}
		}
		for id, v := range vectors {
			scores[id] = dot(q.vec, v)
		}
		blobOf := make(map[string]string, len(candidates))
		for _, c := range candidates {
			blobOf[c.chunk.ID] = c.chunk.BlobName
		}
		blobs := map[string]bool{}
		for _, id := range missing {
			if _, ok := scores[id]; !ok && !s.isEmbedRejected(q.cfg.Model, id) {
				pending++
				blobs[blobOf[id]] = true
			}
		}
		// The background does the rest, unless a worker already is.
		s.EnsureEmbeddingsAsync(operationFrom(ctx).projectName(), slices.Collect(maps.Keys(blobs)))
		inlineMS = time.Since(inlineStart).Seconds() * 1000
	}
	if len(scores) == 0 {
		return nil, true, pending, inlineMS
	}
	for _, c := range candidates {
		if v, ok := scores[c.chunk.ID]; ok {
			c.semantic = v
		}
	}
	rank = rankBy(candidates, func(c *candidate) float64 {
		if c.semantic < minCosine {
			return 0
		}
		return c.semantic
	})
	return rank, len(rank) == 0, pending, inlineMS
}

// Bounds for the inline candidate backfill: enough chunks to cover the RRF
// fusion depth (100) with headroom, and a deadline that keeps the first
// search after an upload at seconds, not minutes.
const (
	syncEmbedLimit = 256
	syncEmbedTTL   = 20 * time.Second
	// How the early start looks for candidates without a vector: this many per
	// query, at most this many queries.
	embedProbeSize  = 512
	embedProbePages = 2
	// A search with everything else in hand gives the last eighth of its
	// batches this much longer, once the strongest embedHeadBatches are in.
	embedStragglerWait = 300 * time.Millisecond
	embedHeadBatches   = 4
)

// inlineEmbeds is the embedding work a search waits for.
type inlineEmbeds struct {
	picked chan struct{} // closes once the candidates' scores have been read
	asked  chan struct{} // closed when the search has nothing else to wait for
	ready  chan struct{} // closes when all vectors are in or time is up
	// Valid after ready closes.
	sent    []*candidate
	vectors map[string][]float32
}

// embedOrder sorts candidates by how much an answer needs their vector: the
// strongest lexical and structural matches first.
func embedOrder(candidates []*candidate) []*candidate {
	out := slices.Clone(candidates)
	slices.SortStableFunc(out, func(a, b *candidate) int {
		return cmp.Compare(b.lex+b.structuralTotal(), a.lex+a.structuralTotal())
	})
	return out
}

// withoutVector returns, in order, the first syncEmbedLimit candidates that
// are among ids and neither in vectors nor refused by the provider for good.
func (s *Service) withoutVector(cfg EmbeddingConfig, order []*candidate, ids []string, vectors map[string][]float32) []*candidate {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	var out []*candidate
	for _, c := range order {
		if len(out) == syncEmbedLimit {
			break
		}
		if _, ok := vectors[c.chunk.ID]; !ok && wanted[c.chunk.ID] && !s.isEmbedRejected(cfg.Model, c.chunk.ID) {
			out = append(out, c)
		}
	}
	return out
}

// startCandidateEmbeds starts the inline backfill without waiting for the query
// vector. It only looks at files a worker is embedding right now, so searches
// of a finished project cost nothing extra; semanticRank catches the rest.
func (s *Service) startCandidateEmbeds(ctx context.Context, candidates []*candidate, deadline time.Time, lexDone <-chan struct{}) *inlineEmbeds {
	out := &inlineEmbeds{picked: make(chan struct{}), asked: make(chan struct{}), ready: make(chan struct{})}
	cfg := s.embeddingConfig(ctx)
	s.embedMu.Lock()
	down := time.Now().Before(s.embedDownUntil) && !isTrial(ctx)
	var held []*candidate
	if len(s.embedding) > 0 {
		for _, c := range candidates {
			if s.embedding[c.chunk.BlobName] {
				held = append(held, c)
			}
		}
	}
	s.embedMu.Unlock()
	if !cfg.enabled() || down || len(held) == 0 {
		close(out.picked)
		close(out.ready)
		return out
	}
	go func() {
		defer close(out.ready)
		<-lexDone
		order := embedOrder(held)
		close(out.picked)
		pctx, cancel := context.WithDeadline(ctx, inlineDeadline(deadline))
		defer cancel()
		var missing []*candidate
		for page := 0; page < embedProbePages && page*embedProbeSize < len(order) && len(missing) < syncEmbedLimit; page++ {
			part := order[page*embedProbeSize : min((page+1)*embedProbeSize, len(order))]
			ids := make([]string, len(part))
			for i, c := range part {
				ids[i] = c.chunk.ID
			}
			vectors, err := s.store.EmbeddingsByChunkIDs(pctx, ids, cfg.Model)
			if err != nil {
				return
			}
			missing = append(missing, s.withoutVector(cfg, part, ids, vectors)...)
		}
		work := s.embedCandidatesNow(ctx, cfg, missing[:min(len(missing), syncEmbedLimit)], deadline, out.asked)
		<-work.ready
		out.sent, out.vectors = work.sent, work.vectors
	}()
	return out
}

// inlineDeadline is when a search stops waiting for candidate vectors: it
// spends only what the search budget can spare after holding room for a rerank
// round. First-search-after-upload coverage bows to the latency target, not the
// other way around.
func inlineDeadline(deadline time.Time) time.Time {
	return deadline.Add(-rerankRoom - finishReserve)
}

// embedCandidatesNow embeds candidates that have no vector yet so the first
// search after an upload (or a model switch) already gets the semantic path
// instead of a degraded lexical-only answer. All batches fly in parallel, and
// the search takes those that made it by its deadline, or shortly after asked
// closes when only a few are left. The others are paid for as well, so they
// finish and are stored too. Chunk texts come from the
// candidates themselves (no store round trips).
func (s *Service) embedCandidatesNow(ctx context.Context, cfg EmbeddingConfig, missing []*candidate, deadline time.Time, asked <-chan struct{}) *inlineEmbeds {
	out := &inlineEmbeds{ready: make(chan struct{}), sent: missing, vectors: map[string][]float32{}}
	wait := time.Until(inlineDeadline(deadline))
	if len(missing) == 0 || wait <= 0 {
		close(out.ready)
		return out
	}
	cfg.search = true
	resume := cfg.limiter.yield()
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), syncEmbedTTL)
	type result struct {
		n       int
		batch   []*candidate
		vectors [][]float32
	}
	results := make(chan result, len(missing)/embedBatchSize+1)
	var wg sync.WaitGroup
	batches := slices.Collect(slices.Chunk(missing, embedBatchSize))
	for n, batch := range batches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			texts, sent := make([]string, len(batch)), make([]sentCode, len(batch))
			for i, c := range batch {
				// Inline embeds cannot wait for the summarizer, but the free
				// path+symbol enrichment (plus any summary already persisted)
				// keeps them in the same document shape as background vectors.
				texts[i] = embedDocText(c.path, c.chunk, c.content)
				sent[i] = sentCode{texts[i], []domain.CodeRef{chunkRef(c.path, c.chunk)}}
			}
			vectors, _, _ := embedInputs(withSentCode(work, sent), cfg, texts, "document", false)
			results <- result{n, batch, vectors}
			// The answer needs the vectors, not the rows: storing them must not
			// hold it up.
			puts := make([]domain.ChunkEmbedding, 0, len(batch))
			for i, c := range batch {
				if len(vectors[i]) > 0 { // the async worker retries failures
					puts = append(puts, domain.ChunkEmbedding{ChunkID: c.chunk.ID, ContentHash: c.chunk.ContentHash, ModelID: cfg.Model, Dims: len(vectors[i]), Vector: vectors[i]})
				}
			}
			if len(puts) == 0 {
				return
			}
			s.embedWrites <- struct{}{}
			defer func() { <-s.embedWrites }()
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = s.store.PutEmbeddings(pctx, puts)
		}()
	}
	go func() {
		defer close(out.ready)
		defer resume()
		timeout := time.NewTimer(wait)
		defer timeout.Stop()
		left, head := len(batches), min(embedHeadBatches, len(batches))
		var stragglers <-chan time.Time
		for left > 0 {
			select {
			case r := <-results:
				left--
				if r.n < embedHeadBatches {
					head--
				}
				for i, c := range r.batch {
					if len(r.vectors[i]) > 0 {
						out.vectors[c.chunk.ID] = r.vectors[i]
					}
				}
			case <-asked:
				asked = nil
			case <-stragglers:
				return
			case <-timeout.C:
				return
			case <-ctx.Done():
				return
			}
			if asked == nil && stragglers == nil && head == 0 && left*8 <= len(batches) {
				stragglers = time.After(embedStragglerWait)
			}
		}
	}()
	go func() {
		wg.Wait()
		cancel()
	}()
	return out
}

// buildOrder sorts the fused RRF map into a deterministic ranking; it runs
// once for focused queries and again after broad-mode fusion widens the map.
func buildOrder(candidates []*candidate, fused map[int]float64) []int {
	order := make([]int, 0, len(fused))
	for idx := range fused {
		order = append(order, idx)
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if fused[a] == fused[b] {
			if candidates[a].path == candidates[b].path {
				return candidates[a].chunk.StartLine < candidates[b].chunk.StartLine
			}
			return candidates[a].path < candidates[b].path
		}
		return fused[a] > fused[b]
	})
	return order
}

// pinHead moves the pinned indices (first-pass rerank winners) to the front
// of order, preserving their relative ranking and everyone else's. The pinned
// entries are always present somewhere in order — fused only gains entries
// between the passes — so this is a reorder, never an insertion of strangers.
func pinHead(order []int, pinned []int) []int {
	if len(pinned) == 0 {
		return order
	}
	isPinned := make(map[int]bool, len(pinned))
	for _, idx := range pinned {
		isPinned[idx] = true
	}
	out := make([]int, 0, len(order))
	out = append(out, pinned...)
	for _, idx := range order {
		if !isPinned[idx] {
			out = append(out, idx)
		}
	}
	return out
}

// rankBy returns candidate indices with score > 0, best first, capped at
// rankDepth for reciprocal rank fusion.
func rankBy(candidates []*candidate, score func(*candidate) float64) []int {
	idx := []int{}
	for i, c := range candidates {
		if score(c) > 0 {
			idx = append(idx, i)
		}
	}
	sort.Slice(idx, func(i, j int) bool {
		a, b := idx[i], idx[j]
		if score(candidates[a]) == score(candidates[b]) {
			return candidates[a].path < candidates[b].path
		}
		return score(candidates[a]) > score(candidates[b])
	})
	if len(idx) > rankDepth {
		idx = idx[:rankDepth]
	}
	return idx
}

// scoreStructural fills the structural path: substring matches of query terms
// against the file path and prefix/exact matches against the chunk symbol.
// Exact symbol hits dominate so "where is X defined" queries surface the
// declaration above mere mentions. The value-returning core serves sub-query
// scoring without touching the primary scores.
func scoreStructural(c *candidate, terms []string) {
	c.pathScore, c.symbol = structuralValues(c, terms)
}

func structuralValues(c *candidate, terms []string) (pathScore, symbol float64) {
	pathLower := strings.ToLower(c.path)
	symbolLower := strings.ToLower(c.chunk.Symbol)
	for _, term := range terms {
		if term == "" {
			continue
		}
		if strings.Contains(pathLower, term) {
			pathScore += 2.5
		}
		if symbolLower != "" {
			if symbolLower == term {
				symbol += 6
			} else if strings.HasPrefix(term, symbolLower) || strings.HasPrefix(symbolLower, term) {
				symbol += 3
			}
		}
	}
	return pathScore, symbol
}

func tokens(value string) []string {
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			return unicode.ToLower(r)
		}
		return ' '
	}, value)
	parts := strings.Fields(normalized)
	seen := map[string]bool{}
	out := []string{}
	for _, part := range parts {
		for _, piece := range strings.FieldsFunc(part, func(r rune) bool { return r == '_' || r == '-' }) {
			if len([]rune(piece)) > 1 && !seen[piece] {
				seen[piece] = true
				out = append(out, piece)
			}
		}
	}
	return out
}
func missingBlobsNote(missing int) string {
	return fmt.Sprintf("Note: %d file(s) referenced by your workspace snapshot are currently missing from the server (e.g. an earlier upload was rejected by a storage/rate quota, or a deleted project/branch reclaimed those blobs), so their content is invisible to this search. Re-run indexing with a current client to re-upload the missing files, or clear the client's local index cache (.bce-tool/index.bin for bce-tool, .bce/mcp.json for bce-mcp) to force a full re-upload.\n", missing)
}

const maxMoreCandidates = 8

// collectMoreCandidates gathers up to limit deduplicated high-scoring
// candidates that were cut by the output token budget or hit cap, without
// touching the selected hits or ranking.
func collectMoreCandidates(budgetSkipped []SearchHit, rankedOrder, curatedOrder []int, candidates []*candidate, selected []SearchHit, pseudo map[string]pseudoSpan, reranked bool, limit int) []MoreCandidate {
	if len(selected) == 0 || limit <= 0 {
		return nil
	}
	covered := make(map[string][][2]int, len(selected))
	for _, h := range selected {
		covered[h.Path] = append(covered[h.Path], [2]int{h.StartLine, h.EndLine})
	}
	overlaps := func(path string, start, end int) bool {
		for _, span := range covered[path] {
			if start <= span[1] && end >= span[0] {
				return true
			}
		}
		return false
	}
	out := make([]MoreCandidate, 0, limit)
	add := func(path string, start, end int, sym string) bool {
		if path == "" || start <= 0 || end < start || overlaps(path, start, end) {
			return false
		}
		covered[path] = append(covered[path], [2]int{start, end})
		out = append(out, MoreCandidate{Path: path, StartLine: start, EndLine: end, Symbol: sym})
		return len(out) >= limit
	}
	for _, h := range budgetSkipped {
		if add(h.Path, h.StartLine, h.EndLine, h.Symbol) {
			return out
		}
	}
	inCurated := make(map[int]bool, len(curatedOrder))
	for _, idx := range curatedOrder {
		inCurated[idx] = true
	}
	scanLimit := min(len(rankedOrder), 32)
	for _, idx := range rankedOrder[:scanLimit] {
		if inCurated[idx] {
			continue
		}
		c := candidates[idx]
		if reranked && c.rerank == 0 {
			continue
		}
		path := logicalPath(c.path)
		off := pseudo[c.chunk.BlobName].offset
		if add(path, c.chunk.StartLine+off, c.chunk.EndLine+off, c.chunk.Symbol) {
			return out
		}
	}
	return out
}

func format(hits []SearchHit, related []RelatedSymbol, more []MoreCandidate, weak, broad, degraded bool) string {
	if len(hits) == 0 {
		return "No relevant code context found for your query."
	}
	var b strings.Builder
	if degraded {
		// The semantic path silently dropping out (embedding server slow or
		// down, vectors still backfilling) looks identical to bad retrieval
		// from the outside; the note lets the caller tell platform trouble
		// from a genuinely poor match and retry later if the query depended
		// on meaning rather than keywords.
		b.WriteString("Note: the semantic index did not participate in this search (embedding backend unavailable or still indexing) — results are keyword/structure matches only and may miss conceptually related code. Retrying later may give better results.\n")
	}
	if weak {
		// Without this note, weak matches padded into the window read as "the
		// implementation was found" — misleading when the real code lives in
		// another repository.
		b.WriteString("Note: no strongly matching code was found for this query. The fragments below are weak matches — the functionality you are looking for may not be implemented in this codebase (it could live in a separate repository or service).\n")
	}
	if broad {
		// Broad mode trades depth for coverage; without this note the elided
		// skeletons read as if the shown lines were all there is.
		b.WriteString("Note: exploratory query — the excerpts below are trimmed candidates from across the codebase. Long sections are elided; read the cited file paths and line ranges for full detail.\n")
	}
	b.WriteString("<codebase_context>\n")
	for _, h := range hits {
		fmt.Fprintf(&b, "  <file path=\"%s\" start_line=\"%d\" end_line=\"%d\">\n    <![CDATA[%s]]>\n  </file>\n", html.EscapeString(h.Path), h.StartLine, h.EndLine, strings.ReplaceAll(h.Content, "]]>", "]]]]><![CDATA[>"))
	}
	b.WriteString("</codebase_context>")
	if len(related) > 0 {
		// Grep leads for the calling agent: symbols the context references
		// whose definitions did not fit the window.
		b.WriteString("\n<related_symbols hint=\"referenced by the context above and defined in this codebase, but not shown; search for them to explore further\">\n")
		for _, r := range related {
			fmt.Fprintf(&b, "  <symbol name=\"%s\" kind=\"%s\" path=\"%s\"/>\n", html.EscapeString(r.Name), html.EscapeString(r.Kind), html.EscapeString(r.Path))
		}
		b.WriteString("</related_symbols>")
	}
	if len(more) > 0 {
		b.WriteString("\n<more_candidates note=\"truncated by output budget; read locally or narrow with path_prefix\">\n")
		for _, m := range more {
			if m.Symbol != "" {
				fmt.Fprintf(&b, "  <candidate path=\"%s\" lines=\"%d-%d\" symbol=\"%s\"/>\n", html.EscapeString(m.Path), m.StartLine, m.EndLine, html.EscapeString(m.Symbol))
			} else {
				fmt.Fprintf(&b, "  <candidate path=\"%s\" lines=\"%d-%d\"/>\n", html.EscapeString(m.Path), m.StartLine, m.EndLine)
			}
		}
		b.WriteString("</more_candidates>")
	}
	return b.String()
}
func lineCount(value string) int {
	if value == "" {
		return 0
	}
	return strings.Count(value, "\n") + 1
}
func language(path string) string {
	// ACE clients (ace-tool-rs, augment.mjs) upload oversized files as
	// "name.go#chunk1of3" pseudo paths; strip the fragment so extension
	// detection sees the real file name and structure-aware chunking works.
	if i := strings.IndexByte(path, '#'); i >= 0 {
		path = path[:i]
	}
	ext := strings.ToLower(filepath.Ext(path))
	languages := map[string]string{".go": "Go", ".ts": "TypeScript", ".tsx": "TSX", ".js": "JavaScript", ".jsx": "JavaScript", ".py": "Python", ".java": "Java", ".rs": "Rust", ".c": "C", ".h": "C", ".cpp": "C++", ".hpp": "C++", ".md": "Markdown", ".yaml": "YAML", ".yml": "YAML", ".json": "JSON", ".sql": "SQL", ".sh": "Shell", ".css": "CSS", ".html": "HTML", ".toml": "TOML", ".vue": "Vue", ".xml": "XML", ".properties": "Properties"}
	if v, ok := languages[ext]; ok {
		return v
	}
	return "Text"
}
