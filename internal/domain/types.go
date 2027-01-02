package domain

import "time"

type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     Role   `json:"role"`
	Disabled bool   `json:"disabled"`
	// BCETokenHash is the sha256 of the user's personal BCE/MCP token;
	// authentication only ever compares this hash.
	BCETokenHash string `json:"-"`
	// BCEToken is the plaintext personal token kept so the console can
	// re-display it; the postgres store encrypts it at rest.
	BCEToken     string `json:"-"`
	PasswordHash string `json:"-"`
	// Email is set at sign-up (verified via emailed code) and can be changed by
	// its owner or an administrator without that check; it may be empty.
	Email     string `json:"email,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	// LinuxDoID is the immutable forum user id from LinuxDo Connect; non-zero
	// marks an OAuth-linked account. Such accounts may have an empty
	// PasswordHash, which makes password login impossible by construction.
	LinuxDoID       int64  `json:"linuxdo_id,omitempty"`
	LinuxDoUsername string `json:"linuxdo_username,omitempty"`
	// OAuthID links the account to the company's own OAuth2 service: the host of
	// its user info address and the user's ID there, separated by "|".
	OAuthID string `json:"-"`
	// SeenVersion is the release whose news the user has read; empty for none.
	SeenVersion string `json:"-"`
	// EmailUnverified marks an address the user entered without proving that it
	// is theirs: no company login may be linked by it.
	EmailUnverified bool `json:"-"`
	// MemoryOff keeps project memories away from the user's agents.
	MemoryOff  bool `json:"memory_off,omitempty"`
	TrustLevel int  `json:"trust_level,omitempty"`
	// MaxOutputTokens caps the token budget of a single retrieval response for
	// this user; 0 means the server default applies. User-editable from the
	// account settings page.
	MaxOutputTokens int `json:"max_output_tokens"`
	// AutoPurgeDays enables background cleanup of archived projects that saw
	// no retrieval for this many days; 0 = off. New accounts start at
	// DefaultAutoPurgeDays; user-editable from the account settings page.
	AutoPurgeDays int `json:"auto_purge_days"`
	// Per-user quota and RPM overrides; 0 means inherit the deployment default
	// from system_settings. Admin-editable via PATCH /api/v1/admin/users/{id}.
	QuotaStorageMB      int       `json:"quota_storage_mb,omitempty"`
	QuotaDailyRetrieval int       `json:"quota_daily_retrieval,omitempty"`
	QuotaDailyEnhance   int       `json:"quota_daily_enhance,omitempty"`
	QuotaDailyUpload    int       `json:"quota_daily_upload,omitempty"`
	RPMRetrieval        int       `json:"rpm_retrieval,omitempty"`
	RPMUpload           int       `json:"rpm_upload,omitempty"`
	RPMEnhance          int       `json:"rpm_enhance,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
	LastActiveAt        time.Time `json:"last_active_at"`
}

// EffectiveQuota applies any positive per-user quota/RPM overrides on top of
// the deployment-wide defaults.
func (u User) EffectiveQuota(base QuotaSettings) QuotaSettings {
	if u.QuotaStorageMB > 0 {
		base.StorageLimitMB = u.QuotaStorageMB
	}
	if u.QuotaDailyRetrieval > 0 {
		base.DailyRetrieval = u.QuotaDailyRetrieval
	}
	if u.QuotaDailyEnhance > 0 {
		base.DailyEnhance = u.QuotaDailyEnhance
	}
	if u.QuotaDailyUpload > 0 {
		base.DailyUpload = u.QuotaDailyUpload
	}
	if u.RPMRetrieval > 0 {
		base.RPMRetrieval = u.RPMRetrieval
	}
	if u.RPMUpload > 0 {
		base.RPMUpload = u.RPMUpload
	}
	if u.RPMEnhance > 0 {
		base.RPMEnhance = u.RPMEnhance
	}
	return base
}

// DefaultAutoPurgeDays is the idle-project cleanup window a new account starts
// with until an administrator sets another default.
const DefaultAutoPurgeDays = 60

type Session struct {
	TokenHash string
	CSRFToken string
	UserID    string
	ExpiresAt time.Time
}

type RepositoryStatus string

const (
	RepositoryHealthy  RepositoryStatus = "healthy"
	RepositoryIndexing RepositoryStatus = "indexing"
	RepositoryLagging  RepositoryStatus = "lagging"
	RepositoryFailed   RepositoryStatus = "failed"
	RepositoryPaused   RepositoryStatus = "paused"
)

type Repository struct {
	ID              string           `json:"id"`
	OwnerID         string           `json:"owner_id"`
	OwnerUsername   string           `json:"owner_username,omitempty"`
	Name            string           `json:"name"`
	RootPath        string           `json:"root_path"`
	Branch          string           `json:"branch"`
	BaseSnapshot    string           `json:"base_snapshot"`
	SnapshotID      string           `json:"snapshot_id"`
	Status          RepositoryStatus `json:"status"`
	FileCount       int              `json:"file_count"`
	ChunkCount      int              `json:"chunk_count"`
	StorageBytes    int64            `json:"storage_bytes"`
	CurrentRevision int64            `json:"current_revision"`
	IndexedRevision int64            `json:"indexed_revision"`
	IndexLagMS      int64            `json:"index_lag_ms"`
	SearchP95MS     float64          `json:"search_p95_ms"`
	EmbeddingModel  string           `json:"embedding_model"`
	LastSyncedAt    time.Time        `json:"last_synced_at"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
	Paused          bool             `json:"paused"`
}

// Settle sets the status an indexing step arrived at, unless the owner paused
// the repository meanwhile: Paused is user intent and outranks any status a
// background step computes, so pause and status can never disagree.
func (r *Repository) Settle(status RepositoryStatus) {
	if r.Paused {
		status = RepositoryPaused
	}
	r.Status = status
}

type Blob struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Content   string    `json:"content,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Chunk is a structure-aware slice of a blob. Chunks are content-addressed
// through their blob: the same blob always yields the same chunk IDs, so
// embeddings computed for one snapshot remain valid for every other snapshot
// that references the blob.
type Chunk struct {
	ID         string `json:"id"`
	BlobName   string `json:"blob_name"`
	Seq        int    `json:"seq"`
	Symbol     string `json:"symbol,omitempty"`
	SymbolKind string `json:"symbol_kind,omitempty"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Language   string `json:"language,omitempty"`
	// TokenCount is the lexical token count persisted at index time; zero means
	// the chunk predates the inverted index and BM25 falls back to on-the-fly
	// tokenization.
	TokenCount int `json:"token_count,omitempty"`
	// ContentHash fingerprints (path, chunk text) at index time. Embedding
	// vectors are keyed by it, so an edit that leaves a chunk's text in place
	// reuses the existing vector instead of re-embedding: chunk IDs contain
	// the blob name and change wholesale with every file edit, the hash does
	// not. Empty means the chunk predates the hash column and its vectors
	// live under the legacy per-chunk-ID key.
	ContentHash string `json:"content_hash,omitempty"`
	// RID is the database surrogate key chunk_postings is keyed by; zero for
	// chunks that were never persisted (on-the-fly candidates, the memory
	// store). Carrying it lets the search path read postings directly instead
	// of re-resolving text IDs through the chunks table.
	RID int64 `json:"-"`
	// Summary is a one-sentence LLM description written by the embedding
	// pipeline; it enriches the embedding text and rerank documents so
	// natural-language queries can meet code they do not textually resemble.
	// Empty until the summarizer has run (or when it is not configured).
	Summary string `json:"summary,omitempty"`
}

// ChunkPosting is one inverted-index entry: term frequency of a lexical term
// inside a chunk, written when the chunk is first indexed.
type ChunkPosting struct {
	ChunkID string `json:"chunk_id"`
	Term    string `json:"term"`
	TF      int    `json:"tf"`
}

type ChunkEmbedding struct {
	ChunkID string
	// ContentHash routes the write: non-empty stores the vector under the
	// content-addressed key (shared across identical chunks), empty falls
	// back to the legacy per-chunk-ID row.
	ContentHash string
	ModelID     string
	Dims        int
	Vector      []float32
}

// Snapshot is a logical visibility set: an immutable list of blob names.
// Repository syncs and BCE checkpoints both materialize as snapshots, which
// keeps workspace correctness decoupled from index freshness.
type Snapshot struct {
	ID           string    `json:"id"`
	RepositoryID string    `json:"repository_id,omitempty"`
	ParentID     string    `json:"parent_id,omitempty"`
	BlobNames    []string  `json:"blob_names,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type RepositoryFile struct {
	RepositoryID string    `json:"repository_id"`
	BlobName     string    `json:"blob_name"`
	Path         string    `json:"path"`
	Content      string    `json:"content,omitempty"`
	ContentHash  string    `json:"content_hash"`
	LineCount    int       `json:"line_count"`
	Language     string    `json:"language"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type JobStatus string

const (
	JobQueued    JobStatus = "queued"
	JobRunning   JobStatus = "running"
	JobCompleted JobStatus = "completed"
	JobFailed    JobStatus = "failed"
	JobCancelled JobStatus = "cancelled"
)

// jobTransitions is the whole job lifecycle: the only legal status moves.
// Terminal statuses (completed, failed, cancelled) have no exits; a retry is
// a new job, never a revived one.
var jobTransitions = map[JobStatus][]JobStatus{
	JobQueued:  {JobRunning, JobCancelled},
	JobRunning: {JobCompleted, JobFailed},
}

// CanTransition reports whether a job may move from s to next.
func (s JobStatus) CanTransition(next JobStatus) bool {
	for _, to := range jobTransitions[s] {
		if to == next {
			return true
		}
	}
	return false
}

// Terminal reports whether the status has no further transitions.
func (s JobStatus) Terminal() bool { return len(jobTransitions[s]) == 0 }

// JobStage names where a job is (or ended). Status says whether it is alive;
// stage says which step it reached, so failed jobs keep the stage that broke.
type JobStage = string

const (
	StageParse     JobStage = "parse"     // blobs, chunks and postings being written
	StageEmbedding JobStage = "embedding" // lexical index committed, vectors in the background
	StageCommit    JobStage = "commit"    // finished
	StageIndex     JobStage = "index"     // BCE activity record (always completed)
	StageFailed    JobStage = "failed"
	StageCancelled JobStage = "cancelled"
)

// JobInterruptedError is recorded on jobs a dead process left running, so
// the console tells a restart apart from a real indexing failure.
const JobInterruptedError = "interrupted: the server restarted while this job was running"

type IndexJob struct {
	ID           string    `json:"id"`
	RepositoryID string    `json:"repository_id"`
	Repository   string    `json:"repository"`
	OwnerID      string    `json:"owner_id"`
	Revision     int64     `json:"revision"`
	Status       JobStatus `json:"status"`
	Priority     string    `json:"priority"`
	Stage        string    `json:"stage"`
	FilesAdded   int       `json:"files_added"`
	FilesUpdated int       `json:"files_updated"`
	FilesDeleted int       `json:"files_deleted"`
	DurationMS   int64     `json:"duration_ms"`
	QueueMS      int64     `json:"queue_ms"`
	ParseMS      int64     `json:"parse_ms"`
	EmbeddingMS  int64     `json:"embedding_ms"`
	WriteMS      int64     `json:"write_ms"`
	Error        string    `json:"error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	StartedAt    time.Time `json:"started_at,omitempty"`
	CompletedAt  time.Time `json:"completed_at,omitempty"`
}

type MetricPoint struct {
	Scope        string `json:"scope"`
	RepositoryID string `json:"repository_id,omitempty"`
	// UserID attributes search samples to the caller (empty for shared-token
	// and background traffic). Never serialized: the site-wide latency chart
	// returns every user's samples.
	UserID    string    `json:"-"`
	Name      string    `json:"name"`
	Value     float64   `json:"value"`
	Timestamp time.Time `json:"timestamp"`
}

type AuditEvent struct {
	ID         string `json:"id"`
	ActorID    string `json:"actor_id"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Result     string `json:"result"`
	// TeamID is set for what happened inside a team, whose administrators see
	// those events.
	TeamID    string         `json:"team_id,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// AuditFilter selects events, newest first. The zero value selects all.
type AuditFilter struct {
	TeamID string
	// Actions are the beginnings of the names of the actions.
	Actions []string
	Result  string
	Failed  bool // every result but success
	// Query is part of the actor's name or of the details, or the exact ID of
	// what the action was about.
	Query      string
	Since      time.Time
	Until      time.Time
	BeforeTime time.Time // with BeforeID, the last event already read
	BeforeID   string
	Limit      int
}

// Overview aggregates the caller's BCE projects: counts and storage come from
// user_ace_projects snapshots, health from embedding coverage, latency from
// recorded search metrics.
type Overview struct {
	Repositories   int   `json:"repositories"`
	Files          int   `json:"files"`
	Chunks         int   `json:"chunks"`
	EmbeddedChunks int   `json:"embedded_chunks"`
	StorageBytes   int64 `json:"storage_bytes"`
	Healthy        int   `json:"healthy"`
	Lagging        int   `json:"lagging"`
	FailedJobs     int   `json:"failed_jobs"`
	ActiveUsers    int   `json:"active_users"`
	LatencyProfile
	// Site and RecentUpdates come with scope=me only, so the console's
	// overview page needs a single request for them.
	Site          *LatencyProfile `json:"site,omitempty"`
	RecentUpdates []IndexJob      `json:"recent_updates,omitempty"`
	// ProjectSearches counts the caller's searches of the last 7 days by
	// project, most searched first.
	ProjectSearches []ProjectCount `json:"project_searches,omitempty"`
}

// LatencyProfile summarizes the search latency of the last 24 hours.
type LatencyProfile struct {
	SearchP50MS float64 `json:"search_p50_ms"`
	SearchP95MS float64 `json:"search_p95_ms"`
	SearchP99MS float64 `json:"search_p99_ms"`
	// LatencyPoints are the most recent raw search latency samples (time
	// order) backing the console's latency chart.
	LatencyPoints []MetricPoint `json:"latency_points"`
	// LatencyHours are the hourly percentiles of the same window, oldest
	// first; hours without a search are left out.
	LatencyHours []LatencyHour `json:"latency_hours"`
}

type LatencyHour struct {
	Hour  time.Time `json:"hour"`
	P50MS float64   `json:"p50_ms"`
	P95MS float64   `json:"p95_ms"`
}

type ProjectCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// EvalCase is one entry of the retrieval benchmark: a real question about the
// repository plus the files/keywords a good answer must surface.
type EvalCase struct {
	ID               string    `json:"id"`
	RepositoryID     string    `json:"repository_id"`
	Query            string    `json:"query"`
	ExpectedPaths    []string  `json:"expected_paths"`
	ExpectedSymbols  []string  `json:"expected_symbols,omitempty"`
	ExpectedKeywords []string  `json:"expected_keywords"`
	CreatedAt        time.Time `json:"created_at"`
}

// BCEUsage is a per-user, per-endpoint aggregate of MCP/BCE calls. Units are
// endpoint-specific: retrieval = estimated context tokens served, upload =
// blobs uploaded, enhance = estimated tokens generated.
type BCEUsage struct {
	UserID    string    `json:"user_id"`
	Username  string    `json:"username"`
	AvatarURL string    `json:"avatar_url,omitempty"`
	Endpoint  string    `json:"endpoint"`
	Calls     int64     `json:"calls"`
	Units     int64     `json:"units"`
	LastDay   time.Time `json:"last_day"`
}

// BCEUsageDay is one day of MCP/BCE traffic for one endpoint; the console
// renders these as usage trend series (per user, or deployment-wide when
// aggregated without a user filter).
type BCEUsageDay struct {
	Day      time.Time `json:"day"`
	Endpoint string    `json:"endpoint"`
	Calls    int64     `json:"calls"`
	Units    int64     `json:"units"`
}

// BCEProject is a pseudo-repository derived from an ACE client checkpoint.
// The ACE protocol carries no project identity (clients send root-relative
// paths only), so the name is inferred from manifest blobs and stats are
// computed from the archived snapshot.
// BCEProjectTotals aggregates one user's archived projects for the admin user
// list: how many there are and their summed cached storage.
type BCEProjectTotals struct {
	Projects     int
	StorageBytes int64
}

type BCEProject struct {
	Name string `json:"name"`
	// Branch and Worktree come from git-aware bce-tool-rs clients: one row
	// per (name, branch) so sibling worktrees and branches of a repository
	// stay apart; Worktree marks a linked `git worktree` checkout. Both are
	// empty/false for rows archived by older or stock ACE clients.
	Branch   string `json:"branch,omitempty"`
	Worktree bool   `json:"worktree,omitempty"`
	// Protected is the owner's switch against deletion by agents;
	// BranchProtected marks a branch agents never delete, see protectedBranch.
	Protected       bool      `json:"protected,omitempty"`
	BranchProtected bool      `json:"branch_protected,omitempty"`
	OwnerID         string    `json:"owner_id,omitempty"`
	OwnerUsername   string    `json:"owner_username,omitempty"`
	SnapshotID      string    `json:"snapshot_id"`
	FileCount       int       `json:"file_count"`
	ChunkCount      int       `json:"chunk_count"`
	EmbeddedCount   int       `json:"embedded_count"`
	StorageBytes    int64     `json:"storage_bytes"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// BCEProjectRef is the identity + checkpoint pointer of one archived BCE
// project row without the derived stats: (Name, Branch) is the per-user key.
type BCEProjectRef struct {
	Name       string
	Branch     string
	Worktree   bool
	Protected  bool
	SnapshotID string
	// RepoKey fingerprints the repository's remote address, empty for clients
	// that do not send one. Saving an empty key keeps the stored one.
	RepoKey string
}

// SnapshotFileInfo is one logical file's index summary within a snapshot
// (path#chunkNofM pseudo-paths collapsed into a single row).
type SnapshotFileInfo struct {
	Path          string `json:"path"`
	SizeBytes     int64  `json:"size_bytes"`
	ChunkCount    int    `json:"chunk_count"`
	EmbeddedCount int    `json:"embedded_count"`
}

// BCEProjectLabel is the human label of a project row: the bare name, or
// "name (branch)" once a git-aware client reported the branch. Activity jobs
// and audit entries carry this label.
func BCEProjectLabel(name, branch string) string {
	if branch == "" {
		return name
	}
	return name + " (" + branch + ")"
}

// Announcement is one admin-published notice. The console shows the latest
// announcement to every signed-in user as a dismissable popup; content is
// Markdown, rendered client-side.
type Announcement struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Content  string `json:"content"`
	AuthorID string `json:"author_id"`
	// Author is the publishing admin's username, denormalized at publish time
	// so the record survives account changes.
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	// UpdatedAt is set once the announcement has been edited.
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// QuotaSettings are the deployment-wide allowances applied to every non-admin
// user. Admin accounts and the shared deployment token are exempt; counts
// reset daily, storage is a standing ceiling.
type QuotaSettings struct {
	StorageLimitMB int `json:"storage_limit_mb"`
	DailyRetrieval int `json:"daily_retrieval"`
	DailyEnhance   int `json:"daily_enhance"`
	DailyUpload    int `json:"daily_upload"`
	RPMRetrieval   int `json:"rpm_retrieval"`
	RPMUpload      int `json:"rpm_upload"`
	RPMEnhance     int `json:"rpm_enhance"`
}

type RRFWeights struct {
	Lexical    float64 `json:"lexical"`
	Structural float64 `json:"structural"`
	Semantic   float64 `json:"semantic"`
}

func (w RRFWeights) Valid() bool {
	return w.Lexical >= 0 && w.Structural >= 0 && w.Semantic >= 0 && w != (RRFWeights{})
}

type RetrievalSettings struct {
	// Version identifies the configuration a form was loaded from. An update
	// carrying it is refused once the configuration has changed since.
	Version string `json:"version,omitempty"`

	RRFWeights        RRFWeights `json:"rrf_weights"`
	EmbeddingProvider string     `json:"embedding_provider"`
	EmbeddingURL      string     `json:"embedding_url"`
	EmbeddingModel    string     `json:"embedding_model"`
	// EmbeddingDimensions is optional: 0 keeps the model's default width;
	// a value is requested from the provider (using EmbeddingDimensionsField,
	// default "dimensions") and enforced on the returned vectors.
	EmbeddingDimensions int `json:"embedding_dimensions"`
	// EmbeddingInputType controls whether /v1/embeddings requests include
	// input_type ("query" / "document") for asymmetric retrieval providers
	// (e.g. Voyage AI, Canto). Off by default for strict OpenAI gateways.
	EmbeddingInputType bool `json:"embedding_input_type"`
	// EmbeddingDimensionsField selects the JSON field name used when
	// EmbeddingDimensions > 0: "dimensions" (OpenAI default) or
	// "output_dimension" (e.g. Voyage AI).
	EmbeddingDimensionsField string `json:"embedding_dimensions_field"`
	// VectorCoarseMode controls 1-bit sketch pre-selection before exact vector
	// scoring: "on" (default) or "off". VectorCoarseN is how many
	// sketch-nearest chunks get exact scores.
	VectorCoarseMode string `json:"vector_coarse_mode"`
	VectorCoarseN    int    `json:"vector_coarse_n"`
	// The search-time language model calls, both on by default: QueryExpansion
	// adds English search terms and a restatement to queries in scripts such as
	// Chinese, QueryDecompose splits broad questions into sub-queries.
	QueryExpansion bool `json:"query_expansion"`
	QueryDecompose bool `json:"query_decompose"`
	// The reranker shares the embedding provider/URL/key; it only carries its
	// own model name and top-K.
	RerankerEnabled bool   `json:"reranker_enabled"`
	RerankerModel   string `json:"reranker_model"`
	RerankerTopK    int    `json:"reranker_top_k"`
	// RerankerSeparate points the reranker at its own provider (RerankerURL +
	// RerankerAPIKey) instead of the embedding endpoint and key. Off by
	// default; the embedding credentials are never sent to a separate URL.
	RerankerSeparate bool   `json:"reranker_separate"`
	RerankerURL      string `json:"reranker_url"`
	// The enhancer/summary path mirrors the embedding block: its own
	// provider, endpoint and dedicated key(s). Provider is informational for
	// now (every option speaks the OpenAI chat protocol, ollama included).
	EnhancerProvider  string `json:"enhancer_provider"`
	EnhancerURL       string `json:"enhancer_url"`
	EnhancerModel     string `json:"enhancer_model"`
	SummaryModel      string `json:"summary_model"`
	EnhancerOverrides string `json:"enhancer_overrides"`
	SummaryOverrides  string `json:"summary_overrides"`
	// QueryOverrides applies to the search-time helper calls: query expansion
	// and broad-query decomposition. Empty keeps their built-in parameters.
	QueryOverrides string `json:"query_overrides"`
	// SummaryBudget caps LLM summary calls per embedding round; 0 keeps only
	// the free rule-based file descriptions.
	SummaryBudget int `json:"summary_budget"`
	// EnhancerProviders lists OpenRouter provider slugs tried first, in
	// order, for every chat call; only sent when EnhancerURL is OpenRouter.
	EnhancerProviders []string `json:"enhancer_providers"`
	// Prompt-enhance thinking: effort "" = auto (off, minimal when the model
	// requires reasoning) or minimal/low/medium/high (OpenRouter only);
	// tokens is the max_tokens headroom added while the model thinks.
	EnhancerReasoningEffort string `json:"enhancer_reasoning_effort"`
	EnhancerReasoningTokens int    `json:"enhancer_reasoning_tokens"`
	// The model that organizes memories and splits documents into rules. It is
	// the language model unless OrganizerSeparate gives it a service of its
	// own, which then speaks OrganizerFormat (openai, claude or gemini) and
	// never gets another service's key. An empty OrganizerModel is the
	// enhancer model.
	OrganizerEnabled  bool   `json:"organizer_enabled"`
	OrganizerSeparate bool   `json:"organizer_separate"`
	OrganizerFormat   string `json:"organizer_format"`
	OrganizerURL      string `json:"organizer_url"`
	OrganizerModel    string `json:"organizer_model"`
	// OrganizerEffort is how much the model thinks: "" (its own choice), off,
	// low, medium, high or xhigh. OrganizerOutputTokens bounds the answer
	// without the thinking.
	OrganizerEffort       string `json:"organizer_effort"`
	OrganizerOutputTokens int    `json:"organizer_output_tokens"`
	// OrganizerDailyLimit is how often one user may have memories organized.
	OrganizerDailyLimit int `json:"organizer_daily_limit"`
	// Per-provider dedicated keys; either may hold several keys
	// (newline/comma-separated) that are round-robined per request to pool
	// the accounts' separate rate limits. The legacy shared model_api_key
	// (env MODEL_API_KEY / stored setting) remains a code-level fallback but
	// is no longer exposed or editable through the API.
	EmbeddingAPIKey string `json:"embedding_api_key"`
	EnhancerAPIKey  string `json:"enhancer_api_key"`
	RerankerAPIKey  string `json:"reranker_api_key"`
	OrganizerAPIKey string `json:"organizer_api_key"`
	// The stored keys as the console lists them; the plaintext fields above
	// are blank in every response.
	EmbeddingAPIKeys []MaskedAPIKey `json:"embedding_api_keys,omitempty"`
	RerankerAPIKeys  []MaskedAPIKey `json:"reranker_api_keys,omitempty"`
	EnhancerAPIKeys  []MaskedAPIKey `json:"enhancer_api_keys,omitempty"`
	OrganizerAPIKeys []MaskedAPIKey `json:"organizer_api_keys,omitempty"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// MaskedAPIKey stands for one stored key: ID names it in an edit without
// revealing it.
type MaskedAPIKey struct {
	ID     string `json:"id"`
	Masked string `json:"masked"`
}

// Scopes a restricted API token may carry. Personal BCE tokens hold search and
// ingest implicitly; a restricted token only what it was minted with.
const (
	ScopeSearch = "search" // retrieval and prompt enhancement over managed projects
	ScopeIngest = "ingest" // blob upload, missing-blob probe and publishing
	// The config scopes open the /mcp configuration tools and nothing else.
	// Personal tokens never hold them, and the owner must be an administrator
	// on every call. Write implies read.
	ScopeConfigRead  = "config_read"  // view, test and tune the retrieval configuration
	ScopeConfigWrite = "config_write" // also change and reset it
)

// Passkey is one WebAuthn credential that signs its owner in without a
// password. ID is the credential ID in base64url; Credential is the record the
// WebAuthn library needs to verify it (public key, flags, signature counter) as
// JSON and is written back after every sign-in.
type Passkey struct {
	ID         string     `json:"id"`
	UserID     string     `json:"-"`
	Name       string     `json:"name"`
	Credential string     `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// APIToken is a restricted, revocable "bcek_" token. Only the sha256 of the
// plaintext is stored; the plaintext is returned once, at creation. An empty
// ProjectIDs list grants every managed project of the owner.
type APIToken struct {
	ID      string `json:"id"`
	OwnerID string `json:"-"`
	// TeamID makes it a team's token: it reaches the team's projects instead of
	// the owner's and keeps working when the person who created it leaves.
	TeamID      string     `json:"-"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	TokenHash   string     `json:"-"`
	Scopes      []string   `json:"scopes"`
	ProjectIDs  []string   `json:"project_ids"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// HasScope reports whether the token was minted with the scope.
func (t APIToken) HasScope(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

const (
	GitAuthNone = "none"
	GitAuthPAT  = "pat"

	GitSyncIdle    = "idle"
	GitSyncQueued  = "queued"
	GitSyncRunning = "syncing"
	GitSyncError   = "error"

	GitTriggerInitial  = "initial"
	GitTriggerManual   = "manual"
	GitTriggerSchedule = "schedule"
	GitTriggerWebhook  = "webhook"
	GitTriggerSettings = "settings"
	GitTriggerRecovery = "recovery"

	GitRunSuccess = "success"
	GitRunNoop    = "noop"
	GitRunError   = "error"
)

// ManagedProjectGit attaches a remote Git sync source to a ManagedProject.
// Credentials and webhook secrets are encrypted at rest and never serialized.
type ManagedProjectGit struct {
	ProjectID       string     `json:"-"`
	RemoteURL       string     `json:"remote_url"`
	AuthType        string     `json:"auth_type"`
	Credential      string     `json:"-"`
	HasCredential   bool       `json:"has_credential"`
	WebhookSecret   string     `json:"-"`
	HasWebhook      bool       `json:"has_webhook"`
	SyncIntervalMin int        `json:"sync_interval_min"`
	Status          string     `json:"status"`
	LastError       string     `json:"last_error,omitempty"`
	LastSyncAt      *time.Time `json:"last_sync_at,omitempty"`
	NextSyncAt      *time.Time `json:"next_sync_at,omitempty"`
	SyncRequestedAt *time.Time `json:"sync_requested_at,omitempty"`
	SyncTrigger     string     `json:"-"`
}

// ManagedGitSyncRun records one completed remote Git sync attempt for a cloud
// project so users can inspect trigger, commit, file counts, latency and errors.
type ManagedGitSyncRun struct {
	ID         string    `json:"id"`
	ProjectID  string    `json:"project_id"`
	Trigger    string    `json:"trigger"`
	Status     string    `json:"status"`
	Branch     string    `json:"branch"`
	Commit     string    `json:"commit,omitempty"`
	Files      int       `json:"files"`
	Uploaded   int       `json:"uploaded"`
	DurationMS int64     `json:"duration_ms"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

// ManagedProject is a cloud project addressed by ID: either fed by CI/CLI push
// (Git == nil) or pulled from a remote Git repository (Git != nil). Retrieval
// reads the published snapshot identically regardless of source.
type ManagedProject struct {
	BCEProject
	ID string `json:"id"`
	// TeamID is the team the project belongs to, empty for a personal project.
	// OwnerID stays the person who created it.
	TeamID      string             `json:"team_id,omitempty"`
	Kind        string             `json:"kind"`
	Commit      string             `json:"commit"`
	PublishedAt *time.Time         `json:"published_at,omitempty"`
	CreatedAt   time.Time          `json:"created_at"`
	Git         *ManagedProjectGit `json:"git,omitempty"`
}

// Holder is the team or person whose storage the project counts toward.
func (p ManagedProject) Holder() string {
	if p.TeamID != "" {
		return p.TeamID
	}
	return p.OwnerID
}

// Roles in a team. A team always has exactly one owner; administrators manage
// members, projects and tokens but not the team itself.
const (
	TeamOwner  = "owner"
	TeamAdmin  = "admin"
	TeamMember = "member"
)

// DefaultOrgID is the one company a deployment serves today.
const DefaultOrgID = "org_default"

// Team shares cloud projects and repositories between its members.
type Team struct {
	ID    string `json:"id"`
	OrgID string `json:"-"`
	Name  string `json:"name"`
	// StorageLimitMB is 0 when the deployment's default for teams applies.
	StorageLimitMB int `json:"storage_limit_mb"`
	// ShareReview makes the memories members share wait for a manager.
	ShareReview bool      `json:"share_review"`
	CreatedAt   time.Time `json:"created_at"`

	// Role is the role of the user the team was listed for, empty for others.
	Role      string `json:"role"`
	OwnerID   string `json:"owner_id"`
	OwnerName string `json:"owner_name"`
	Members   int    `json:"members"`
	Projects  int    `json:"projects"`
}

type TeamUser struct {
	UserID       string    `json:"user_id"`
	Username     string    `json:"username"`
	Email        string    `json:"email"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	Disabled     bool      `json:"disabled"`
	Role         string    `json:"role"`
	JoinedAt     time.Time `json:"joined_at"`
	LastActiveAt time.Time `json:"last_active_at"`
}

// TeamInvite lets one person join a team. Only the sha256 of the link's token
// is stored.
type TeamInvite struct {
	ID        string `json:"id"`
	TeamID    string `json:"-"`
	TokenHash string `json:"-"`
	// Email, when set, is the only address that may use the invitation.
	Email     string     `json:"email"`
	Role      string     `json:"role"`
	CreatedBy string     `json:"-"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

// TeamRepo is a repository the team works on. Its keys tell which workspaces
// belong to it; a mirror or a second address adds a key.
type TeamRepo struct {
	ID        string        `json:"id"`
	TeamID    string        `json:"-"`
	Name      string        `json:"name"`
	CreatedAt time.Time     `json:"created_at"`
	Keys      []TeamRepoKey `json:"keys"`
}

type TeamRepoKey struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// ProjectUsageDay counts the searches of a project on one day (Beijing date).
type ProjectUsageDay struct {
	Project string `json:"-"`
	Day     string `json:"day"`
	Count   int64  `json:"count"`
}

// TeamUsageRow counts one member's calls on the team's code on one day (Beijing
// date). UserID is empty for the team's own tokens.
type TeamUsageRow struct {
	Day      string `json:"day"`
	UserID   string `json:"user_id"`
	Username string `json:"username"`
	Endpoint string `json:"endpoint"`
	Count    int64  `json:"count"`
}

// Config revision states. Only applied revisions ever changed the settings.
const (
	ConfigApplied  = "applied"
	ConfigPending  = "pending" // waits for an administrator in the console
	ConfigRejected = "rejected"
)

// ConfigChange is one field's effective value before and after a change.
type ConfigChange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ConfigRevision records one change (or proposal) of the retrieval settings.
// It never contains API keys: KeysChanged only names the ones replaced.
type ConfigRevision struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	// Source is "console", "agent" or "baseline" (state found, not changed).
	Source      string                  `json:"source"`
	Action      string                  `json:"action"` // set, reset, restore, baseline
	ActorID     string                  `json:"actor_id"`
	Actor       string                  `json:"actor"`
	TokenName   string                  `json:"token_name,omitempty"`
	Reason      string                  `json:"reason,omitempty"`
	Changes     map[string]ConfigChange `json:"changes"`
	KeysChanged []string                `json:"keys_changed,omitempty"`
	// Values are the raw settings a pending revision will write.
	Values map[string]string `json:"values,omitempty"`
	// Snapshot holds every effective setting after the change, without keys.
	Snapshot  map[string]string `json:"snapshot,omitempty"`
	Evidence  string            `json:"evidence,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	AppliedAt *time.Time        `json:"applied_at,omitempty"`
	DecidedBy string            `json:"decided_by,omitempty"`
}

// ModelCall is one request BCE sent to an embedding, rerank or language model.
// Retries are calls of their own; calls of one search or enhancement share an
// operation ID.
type ModelCall struct {
	ID          string `json:"id"`
	OperationID string `json:"operation_id"`
	Attempt     int    `json:"attempt"`
	Kind        string `json:"kind"`    // embedding, rerank or llm
	Purpose     string `json:"purpose"` // what the call was for, see indexer
	Model       string `json:"model"`
	Host        string `json:"host,omitempty"`
	// UserID is empty for background work.
	UserID  string `json:"user_id"`
	Project string `json:"project"`
	// SharedWith are the other users whose identical request this call answered.
	SharedWith []string `json:"shared_with,omitempty"`
	Items      int      `json:"items"`
	Dimensions int      `json:"dimensions,omitempty"`
	// Tokens are what the provider reported, 0 when it did not.
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	// ReasoningTokens are those of OutputTokens spent on thinking.
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
	// CachedTokens are those of InputTokens the provider had in its cache.
	CachedTokens int `json:"cached_tokens,omitempty"`
	// Cost is what the provider charged in US dollars, nil when it did not say.
	Cost       *float64  `json:"cost_usd,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	Status     string    `json:"status"`
	HTTPStatus int       `json:"http_status,omitempty"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	HasContent bool      `json:"has_content"`
	// Content is loaded and stored apart from the rest and encrypted at rest.
	Content *ModelCallContent `json:"-"`
}

// ModelCallTotals adds up the calls a filter selects, as far as the providers
// reported their usage. CostCalls is how many of them have a cost.
type ModelCallTotals struct {
	Calls           int      `json:"calls"`
	InputTokens     int64    `json:"input_tokens"`
	OutputTokens    int64    `json:"output_tokens"`
	ReasoningTokens int64    `json:"reasoning_tokens"`
	CachedTokens    int64    `json:"cached_tokens"`
	CostCalls       int      `json:"cost_calls"`
	Cost            *float64 `json:"cost_usd,omitempty"`
}

// ModelCallOK is the Status of an answered call; ModelCallFailed selects every
// other status in a filter.
const (
	ModelCallOK          = "ok"
	ModelCallFailed      = "failed"
	ModelCallRateLimited = "rate_limited"
	ModelCallTimeout     = "timeout"
	ModelCallCanceled    = "canceled"
)

// ModelCallContent is what was sent and answered, with API keys and suspected
// secrets removed. Vectors are never part of it.
type ModelCallContent struct {
	Request  string    `json:"request"`
	Response string    `json:"response"`
	Code     []CodeRef `json:"code,omitempty"`
	// Redacted counts the suspected secrets that were hidden.
	Redacted  int  `json:"redacted"`
	Truncated bool `json:"truncated,omitempty"`
}

// CodeRef names a piece of code that was sent to a model.
type CodeRef struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Hash      string `json:"hash,omitempty"`
}

// ModelCallFilter selects calls, newest first; zero fields do not filter.
type ModelCallFilter struct {
	UserID      string
	Project     string // the whole name
	OperationID string
	Kind        string
	Status      string
	Since       time.Time
	Until       time.Time
	// Query matches a part of the project name or a whole call or operation
	// ID; calls of QueryUsers match as well.
	Query      string
	QueryUsers []string
	// BeforeTime and BeforeID continue after the last call of a page.
	BeforeTime time.Time
	BeforeID   string
	Limit      int
}

// ModelCallUsage is the space the call log takes.
type ModelCallUsage struct {
	CallBytes    int64      `json:"call_bytes"`
	ContentBytes int64      `json:"content_bytes"`
	Oldest       *time.Time `json:"oldest,omitempty"`
}
