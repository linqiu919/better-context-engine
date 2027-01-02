package store

import (
	"context"
	"errors"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

// OrphanCollector is implemented by stores that accumulate unreferenced
// checkpoint snapshots (every client sync mints a new content-addressed
// checkpoint; only the newest one per user/project stays pointed at). It is
// optional: the in-memory store never lives long enough to need it.
type OrphanCollector interface {
	// CollectOrphans deletes checkpoint snapshots and blobs that nothing
	// references and that are older than grace, then the content-keyed
	// vectors no remaining chunk uses, in small batches. The grace window
	// covers clients still holding an old checkpoint ID locally.
	CollectOrphans(ctx context.Context, grace time.Duration) (OrphanCounts, error)
}

// CoarseVectorScorer is implemented by stores that keep a binary-quantized
// sketch next to each full-precision vector. CoarseVectorScores is
// VectorScores narrowed by the sketch: only the n hash-keyed chunks nearest by
// hamming distance (plus legacy and sketch-less ones) get exact scores;
// skipped lists the chunks that do have a vector but fell outside the n, so
// callers must not treat them as missing. Approximate by design — controlled
// through the vector_coarse_mode setting (enabled by default).
type CoarseVectorScorer interface {
	CoarseVectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32, n int) (scores map[string]float64, skipped []string, err error)
}

// VectorStore is the vector half of Store: writing embeddings and scoring a
// candidate set the caller already chose. It is embedded in Store rather than
// injected separately because snapshot statistics, file listings and orphan
// collection join vectors with chunks and snapshots, so both halves have to
// live in the same database.
//
// Every backend follows the same rules: vectors are keyed by content hash when
// the chunk has one and by chunk ID otherwise; a chunk without a vector for
// the model, or with one of another width than the query, is absent from the
// result instead of being an error; PutEmbeddings rejects empty, NaN/Inf and
// wrong-width vectors without storing any of the batch.
type VectorStore interface {
	PutEmbeddings(context.Context, []domain.ChunkEmbedding) error
	// EmbeddingsByChunkIDs returns raw vectors. The scoring hot path is
	// VectorScores (in-database); this remains for existence checks in the
	// embedding pipeline and as the legacy-table fallback while the pgvector
	// migration is still copying old rows.
	EmbeddingsByChunkIDs(context.Context, []string, string) (map[string][]float32, error)
	// VectorScores computes inner-product similarity between the query vector
	// and each candidate chunk's stored vector inside the database (pgvector),
	// so a search ships one query vector in and gets scalars back instead of
	// pulling megabytes of float32 out to score in Go. Chunks without a vector
	// for the model (or with mismatched dims) are simply absent from the map,
	// which is keyed by chunk ID. Chunks are passed whole so hashed ones are
	// scored by content_hash directly.
	VectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32) (map[string]float64, error)
	// TopVectorBlobs returns up to k blob names (among names) ranked by their
	// best head chunk's inner-product similarity to the query vector, computed
	// in-database — the prefilter's semantic signal. Only each file's head
	// chunks (seq < 4) participate: this is file selection, not chunk ranking,
	// and a 5x smaller scan is worth the approximation because the surviving
	// subset gets full per-chunk scoring in the pipeline anyway.
	TopVectorBlobs(ctx context.Context, names []string, modelID string, query []float32, k int) ([]string, error)
	// BlobsMissingEmbeddings lists up to limit blob names that still have
	// chunks without a vector for the given model — the restart-recovery
	// backfill's work queue. dims > 0 also counts vectors of any other width
	// as missing (a requested width changed); 0 ignores width.
	BlobsMissingEmbeddings(ctx context.Context, modelID string, dims, limit int) ([]string, error)
}

// OrphanCounts reports what one CollectOrphans sweep removed (partial counts
// when it stops early).
type OrphanCounts struct {
	Snapshots, Blobs, Vectors, Metrics, Audits int64
}

// Store is everything BCE persists. Conventions shared by all backends (and
// checked by the contract tests): lookups by name lists ignore duplicates and
// silently omit unknown names; ChunksByBlobNames is ordered by blob name, then
// seq; SnapshotByID returns sorted, distinct blob names; a missing single row
// is ErrNotFound.
type Store interface {
	VectorStore

	Close() error
	CreateUser(context.Context, domain.User) error
	UpdateUser(context.Context, domain.User) error
	// TouchUser sets when the user was last active, and nothing else.
	TouchUser(ctx context.Context, id string, at time.Time) error
	UserByUsername(context.Context, string) (domain.User, error)
	UserByID(context.Context, string) (domain.User, error)
	// UserByBCETokenHash resolves a personal BCE/MCP token (by sha256 hash)
	// to its owner; empty hashes never match.
	UserByBCETokenHash(context.Context, string) (domain.User, error)
	// UserByEmail matches the verified registration email; empty email never
	// matches (bootstrap/OAuth accounts may not have one).
	UserByEmail(context.Context, string) (domain.User, error)
	// UserByLinuxDoID resolves a LinuxDo Connect account link; zero never
	// matches.
	UserByLinuxDoID(context.Context, int64) (domain.User, error)
	// UserByOAuthID resolves a link to the company's OAuth2 service; an empty
	// ID never matches.
	UserByOAuthID(context.Context, string) (domain.User, error)
	ListUsers(context.Context) ([]domain.User, error)
	CreateSession(context.Context, domain.Session) error
	SessionByTokenHash(context.Context, string) (domain.Session, error)
	DeleteSession(context.Context, string) error
	DeleteUserSessions(context.Context, string) error
	// DeleteOtherSessions ends the sessions of a user except the one with the
	// given token hash, and counts those that were still valid.
	DeleteOtherSessions(ctx context.Context, userID, keep string) (int64, error)
	// DeleteExpiredSessions drops session rows past their expiry; reads
	// already filter them out, this is periodic hygiene only.
	DeleteExpiredSessions(context.Context) error

	CreateRepository(context.Context, domain.Repository) error
	UpdateRepository(context.Context, domain.Repository) error
	// SettleRepository updates a repository's status only when it is not paused,
	// preventing background sync completion from clearing a concurrent Pause.
	SettleRepository(context.Context, string, domain.RepositoryStatus, time.Time) (domain.Repository, error)
	// UpdateRepositoryLatency updates only search_p95_ms and updated_at so
	// searches never overwrite concurrent status/paused/snapshot updates.
	UpdateRepositoryLatency(context.Context, string, float64, time.Time) error
	RepositoryByID(context.Context, string) (domain.Repository, error)
	ListRepositories(context.Context, string, bool) ([]domain.Repository, error)
	// PutBlobWithChunks atomically persists a blob together with its chunks and
	// postings so a mid-upload failure cannot leave a chunk-less zombie blob.
	PutBlobWithChunks(context.Context, domain.Blob, []domain.Chunk, []domain.ChunkPosting) error
	// BlobsByNames fetches a blob set in one round trip; the BCE search path
	// resolves whole workspaces at once, where per-name queries dominate
	// latency. Missing names are silently absent from the result.
	BlobsByNames(context.Context, []string) ([]domain.Blob, error)
	// ExistingBlobNames reports which of the names are already stored. Blob
	// names are content-addressed, so an existing name means the identical
	// content was fully ingested before and the whole encrypt/chunk/tokenize
	// pipeline can be skipped for it — client sync loops re-upload unchanged
	// files constantly.
	ExistingBlobNames(context.Context, []string) (map[string]bool, error)
	ReplaceRepositoryFiles(context.Context, string, []domain.RepositoryFile, []string) error
	RepositoryFiles(context.Context, string) ([]domain.RepositoryFile, error)

	PutChunks(context.Context, string, []domain.Chunk, []domain.ChunkPosting) error
	ChunksByBlobNames(context.Context, []string) ([]domain.Chunk, error)
	// UpdateChunkSummaries persists LLM summaries (chunk ID -> summary) written
	// by the embedding pipeline after the chunks themselves were indexed.
	UpdateChunkSummaries(context.Context, map[string]string) error
	// ChunkPostings returns term -> chunkID -> tf for the given query terms,
	// restricted to the given chunks (the visible candidate set). Chunks are
	// passed whole so the store can key the read by what it indexes on (the
	// persisted rid) instead of re-resolving text IDs.
	ChunkPostings(context.Context, []string, []domain.Chunk) (map[string]map[string]int, error)
	// BlobPaths returns name -> path for the given blob names without loading
	// or decrypting content: the cheap manifest view the large-workspace
	// search prefilter works from.
	BlobPaths(ctx context.Context, names []string) (map[string]string, error)
	// BlobChunkCounts returns blob name -> stored chunk count for the given
	// blobs: the prefilter's cost model. File count alone is a bad budget —
	// a documentation warehouse averages 5-20 chunks per file (large markdown
	// files reach 165), so 800 nominated files can drag 20k+ chunks into the
	// pipeline and reproduce the exhaustive-path latency the prefilter exists
	// to avoid.
	BlobChunkCounts(ctx context.Context, names []string) (map[string]int, error)
	// BlobSymbols returns blob name -> distinct chunk symbols for the given
	// blobs: the prefilter's identifier signal. (The inverted index cannot
	// serve this role: chunk_postings has no term-leading index, so a
	// term-driven query over its tens of millions of rows seq-scans, and
	// probing it per chunk costs ~200k index probes for a 12k-file project —
	// both measured in seconds. Symbols are a narrow indexed read.)
	BlobSymbols(ctx context.Context, names []string) (map[string][]string, error)
	CreateSnapshot(context.Context, domain.Snapshot) error
	SnapshotByID(context.Context, string) (domain.Snapshot, error)
	// SnapshotExists checks whether a snapshot header row exists without
	// loading its snapshot_blobs manifest; authoritative against concurrent purges.
	SnapshotExists(context.Context, string) (bool, error)
	// SnapshotFiles returns per-logical-file size, chunk count and embedding
	// coverage for one snapshot without decrypting blob contents.
	SnapshotFiles(ctx context.Context, snapshotID, modelID string) ([]domain.SnapshotFileInfo, error)
	// SetUserCheckpoint records the checkpoint a user's ACE client last
	// resolved; UserCheckpoint reads it back. Content-addressed checkpoints
	// are shared between users, so ownership lives in this pointer, not on
	// the snapshot itself.
	SetUserCheckpoint(context.Context, string, string) error
	UserCheckpoint(context.Context, string) (string, error)
	// UserOwnsSnapshot reports whether the snapshot is referenced by one of
	// the user's archived projects or their latest checkpoint pointer — the
	// retrieval-side ownership check for client-claimed checkpoint IDs.
	UserOwnsSnapshot(context.Context, string, string) (bool, error)
	// SaveBCEProject archives (user, name, branch) -> snapshot so the console
	// can list every project an ACE client has indexed; a same-key row is
	// updated in place. ListBCEProjects returns them newest-first with stats
	// computed against the given embedding model ID. BCEProjectRefs is the
	// lightweight identity list used by archival dedupe, and
	// DeleteBCEProject removes one (name, branch) row superseded by a merge.
	SaveBCEProject(context.Context, string, domain.BCEProjectRef) error
	// EnsureBCEProject inserts a placeholder project row (empty snapshot) so
	// the console shows the project while its first upload is still running;
	// it never touches an existing row. Returns whether a row was created.
	EnsureBCEProject(context.Context, string, domain.BCEProjectRef) (bool, error)
	BCEProjectRefs(context.Context, string) ([]domain.BCEProjectRef, error)
	DeleteBCEProject(context.Context, string, string, string) error
	// SetBCEProjectProtected switches a project row's protection against
	// deletion by agents. The other writes leave it as it is. Returns
	// ErrNotFound when the row does not exist.
	SetBCEProjectProtected(ctx context.Context, userID, name, branch string, protected bool) error
	// DetachBCEProject is the fast first half of deleting a user's archived
	// project row (name, branch): it removes the pointer row and its BCE
	// index-activity jobs and returns the snapshot ID the row pointed at
	// (empty for a placeholder row). Returns ErrNotFound when the row does
	// not exist. The project then no longer counts toward UserStorageBytes.
	DetachBCEProject(context.Context, string, string, string) (string, error)
	// PurgeBCESnapshot is the slow second half: it physically deletes every
	// checkpoint snapshot of the detached project's workspace (blob overlap
	// >= 0.5 with snapshot snapID, mirroring archival dedupe) that no
	// project row or other user's checkpoint still references, and any blobs
	// left unreferenced afterwards (chunks/postings/embeddings go with them).
	// Sibling branch/worktree rows keep their snapshots and the blobs they
	// share. Repository sync snapshots (repository_id set) are never touched.
	PurgeBCESnapshot(ctx context.Context, userID, snapID string) error
	// UserHeldBlobNames reports which of the names are both referenced by one
	// of the user's own project snapshots and still present in the blobs table
	// — the per-user view of ExistingBlobNames that upload accounting and the
	// missing-blob probe use, so content another user uploaded still counts
	// against this one, while dangling references whose blob content was
	// reclaimed are reported as missing for re-upload.
	UserHeldBlobNames(context.Context, string, []string) (map[string]bool, error)
	// RenameBCEJobs relabels the user's BCE index-activity jobs (no
	// repository row) from one project label to another, keeping activity
	// history attached when a branch-less row is upgraded to (name, branch).
	RenameBCEJobs(context.Context, string, string, string) error
	// UserStorageBytes is the deduplicated at-rest size of everything the
	// user's archived projects reference: blobs shared by several rows
	// (branches, worktrees, checkpoint history) count once. This is the
	// storage-ceiling truth; per-project sizes in ListBCEProjects overlap.
	UserStorageBytes(context.Context, string) (int64, error)
	ListBCEProjects(context.Context, string, string) ([]domain.BCEProject, error)
	// ListAllBCEProjects is the admin view: every user's archived projects,
	// owner attribution included.
	ListAllBCEProjects(context.Context, string) ([]domain.BCEProject, error)
	// BCEProjectTotals is the user-management view: per-user project count
	// and summed project storage read from the stats cache only (a project
	// whose stats are not cached yet adds zero bytes). It never triggers a
	// stats refresh.
	BCEProjectTotals(context.Context, string) (map[string]domain.BCEProjectTotals, error)

	// Restricted API tokens ("bcek_"). The holder is a user or, for a team's
	// tokens, the team; a user's list leaves out the ones they made for a team.
	// ListAPITokens returns the holder's unrevoked tokens newest first;
	// RevokeAPIToken returns ErrNotFound for a token the holder does not have; APITokenByHash ignores no state — the
	// caller checks revocation, expiry and the owner. TouchAPIToken records
	// last use (callers throttle).
	CreateAPIToken(context.Context, domain.APIToken) error
	ListAPITokens(ctx context.Context, holderID string) ([]domain.APIToken, error)
	// ListTeamTokensBy returns the unrevoked tokens a user made for teams.
	ListTeamTokensBy(ctx context.Context, userID string) ([]domain.APIToken, error)
	RevokeAPIToken(ctx context.Context, holderID, id string) error
	APITokenByHash(context.Context, string) (domain.APIToken, error)
	TouchAPIToken(ctx context.Context, id string, at time.Time) error

	// Passkeys. ListPasskeys returns the user's own, newest first. UsePasskey
	// records a sign-in: the updated credential and its time. It and
	// DeletePasskey return ErrNotFound when the passkey is gone.
	CreatePasskey(context.Context, domain.Passkey) error
	ListPasskeys(ctx context.Context, userID string) ([]domain.Passkey, error)
	UsePasskey(ctx context.Context, id, credential string, at time.Time) error
	DeletePasskey(ctx context.Context, userID, id string) error
	DeleteUserPasskeys(ctx context.Context, userID string) error

	// Managed projects: CI-published indexes addressed by ID. They count
	// toward UserHeldBlobNames, UserStorageBytes and BCEProjectTotals, and
	// their snapshots are protected from PurgeBCESnapshot and orphan GC, but
	// they never take part in MCP archival dedupe or idle auto-purge.
	// A project counts toward its team when it has one, and toward its owner
	// otherwise; that is the holder ListManagedProjects and the storage
	// methods select by. The writes below take the owner, team or not.
	// CreateManagedProject returns ErrConflict for a duplicate (name, branch)
	// of the owner or the team; ManagedProjectByID returns ErrNotFound for
	// another holder's project, and an empty holder finds any. PublishManagedProject atomically switches the published
	// snapshot; DeleteManagedProject removes the row and returns the
	// snapshot it pointed at (empty when never published).
	CreateManagedProject(context.Context, domain.ManagedProject) error
	CreateManagedProjectWithGit(context.Context, domain.ManagedProject, domain.ManagedProjectGit) error
	UpdateManagedProjectGit(ctx context.Context, ownerID, projectID, branch string, g domain.ManagedProjectGit, updateCred, updateWebhook bool) (domain.ManagedProject, error)
	ManagedProjectGitByID(ctx context.Context, projectID string) (domain.ManagedProject, domain.ManagedProjectGit, error)
	RequestManagedGitSync(ctx context.Context, projectID, trigger string) error
	ClaimNextManagedGitSync(ctx context.Context, lease time.Duration) (domain.ManagedProject, domain.ManagedProjectGit, bool, error)
	FinishManagedGitSync(ctx context.Context, projectID, status, lastErr string, nextSyncAt *time.Time) error
	RecordManagedGitSyncRun(ctx context.Context, run domain.ManagedGitSyncRun) error
	ListManagedGitSyncRuns(ctx context.Context, projectID string, page, pageSize int) ([]domain.ManagedGitSyncRun, int, error)
	ManagedProjectByID(ctx context.Context, holderID, id string) (domain.ManagedProject, error)
	ListManagedProjects(ctx context.Context, holderID, modelID string) ([]domain.ManagedProject, error)
	ListAllManagedProjects(ctx context.Context, modelID string) ([]domain.ManagedProject, error)
	PublishManagedProject(ctx context.Context, ownerID, id, snapshotID, commit string) (prev domain.ManagedProject, updated domain.ManagedProject, err error)
	// RestoreManagedProject conditionally reverts a managed project's pointer
	// when a post-publish verification fails (e.g. a concurrent purge swept a
	// blob), only if the row still points at expectedSnapID.
	RestoreManagedProject(ctx context.Context, ownerID, id, expectedSnapID, prevSnapID, prevCommit string, prevPublishedAt *time.Time) error
	DeleteManagedProject(ctx context.Context, ownerID, id string) (string, error)

	CreateEvalCase(context.Context, domain.EvalCase) error
	ListEvalCases(context.Context, string) ([]domain.EvalCase, error)
	DeleteEvalCase(context.Context, string) error
	EvalCaseByID(context.Context, string) (domain.EvalCase, error)

	CreateJob(context.Context, domain.IndexJob) error
	UpdateJob(context.Context, domain.IndexJob) error
	JobByID(context.Context, string) (domain.IndexJob, error)
	ListJobs(context.Context, string, bool, int) ([]domain.IndexJob, error)
	// JobsByStatus lists every job in one status regardless of owner; the
	// startup reconciliation uses it to find jobs a dead process left running.
	JobsByStatus(context.Context, domain.JobStatus) ([]domain.IndexJob, error)
	RecordMetric(context.Context, domain.MetricPoint) error
	Metrics(context.Context, string, string, time.Time, int) ([]domain.MetricPoint, error)
	// UserMetrics returns one user's samples of a metric since the given
	// time, the most recent limit of them in time order.
	UserMetrics(ctx context.Context, userID, name string, since time.Time, limit int) ([]domain.MetricPoint, error)
	// RecordBCEUsage increments today's (user, endpoint) aggregate by one call
	// and the given units; empty user IDs bucket shared-token traffic.
	RecordBCEUsage(context.Context, string, string, int64) error
	// ListBCEUsage aggregates per (user, endpoint) over the trailing N days.
	ListBCEUsage(context.Context, int) ([]domain.BCEUsage, error)
	// BCEUsageDaily returns the per-day, per-endpoint series over the trailing
	// N days; an empty userID aggregates across all users (admin trend view).
	BCEUsageDaily(context.Context, string, int) ([]domain.BCEUsageDay, error)
	// Quota counters are kept separate from ace_usage on purpose: an admin
	// reset clears today's allowance without erasing usage statistics.
	// AddQuotaUsage adds n to today's (user, kind) counter — used by the
	// upload_bytes volume counter, the persistent backstop of the storage
	// ceiling (pre-archival uploads are invisible to snapshot aggregates).
	// A negative n refunds (project deletion returns the bytes it actually
	// freed); the counter never drops below zero.
	AddQuotaUsage(context.Context, string, string, int64) error
	// TryConsumeQuota atomically adds delta to today's (user, kind) counter
	// only if the resulting total does not exceed limit, preventing concurrent
	// TOCTOU quota bypasses.
	TryConsumeQuota(ctx context.Context, userID, kind string, delta, limit int64) (allowed bool, used int64, err error)
	// QuotaUsageToday returns kind -> used for the user's current day.
	QuotaUsageToday(context.Context, string) (map[string]int64, error)
	// QuotaUsageTodayAll returns userID -> kind -> used for the current day
	// (the admin user list view).
	QuotaUsageTodayAll(context.Context) (map[string]map[string]int64, error)
	// ResetQuotaUsage zeroes the user's counters for the current day.
	ResetQuotaUsage(context.Context, string) error
	CreateAudit(context.Context, domain.AuditEvent) error
	ListAudit(context.Context, domain.AuditFilter) ([]domain.AuditEvent, error)
	// RecordModelCalls stores calls with their content, all or none; a call
	// already stored is left alone, so a batch can be retried.
	RecordModelCalls(context.Context, []domain.ModelCall) error
	ListModelCalls(context.Context, domain.ModelCallFilter) ([]domain.ModelCall, error)
	// SumModelCalls ignores the page of the filter.
	SumModelCalls(context.Context, domain.ModelCallFilter) (domain.ModelCallTotals, error)
	// ModelCallByID also loads the content, nil when none is stored.
	ModelCallByID(context.Context, string) (domain.ModelCall, error)
	CountOperationCalls(ctx context.Context, operationID string) (int, error)
	// PurgeModelCalls deletes calls and, separately, contents recorded before
	// the given times, in small batches.
	PurgeModelCalls(ctx context.Context, callsBefore, contentsBefore time.Time) (calls, contents int64, err error)
	ModelCallUsage(context.Context) (domain.ModelCallUsage, error)

	TeamStore
	RuleStore
	ProjectMemoryStore
	MemoryReviewStore

	// Announcements are admin-published console notices, newest first.
	// LatestAnnouncement returns ErrNotFound when none exist. A dismissal
	// records the announcement a user closed, so the login popup stays away
	// until a newer announcement is published; DismissedAnnouncement returns
	// an empty ID (no error) when the user never dismissed one.
	CreateAnnouncement(context.Context, domain.Announcement) error
	ListAnnouncements(context.Context, int) ([]domain.Announcement, error)
	LatestAnnouncement(context.Context) (domain.Announcement, error)
	// UpdateAnnouncement rewrites the title and content of the announcement
	// with a.ID, stamps a.UpdatedAt and returns the stored row. With renotify
	// it also forgets who dismissed it, so the popup shows again.
	UpdateAnnouncement(ctx context.Context, a domain.Announcement, renotify bool) (domain.Announcement, error)
	DeleteAnnouncement(context.Context, string) error
	DismissAnnouncement(context.Context, string, string) error
	DismissedAnnouncement(context.Context, string) (string, error)
	GetSettings(context.Context) (map[string]string, error)
	SetSettings(context.Context, map[string]string) error
	// SaveConfigRevision atomically writes values to the settings (may be
	// empty) and stores the revision: a zero ID inserts and sets rev.ID,
	// otherwise the still pending revision is replaced. It returns ErrConflict
	// and changes nothing when a setting in expected no longer has that value
	// (a missing setting equals "") or the revision is no longer pending.
	SaveConfigRevision(ctx context.Context, rev *domain.ConfigRevision, expected, values map[string]string) error
	ConfigRevisionByID(ctx context.Context, id int64) (domain.ConfigRevision, error)
	// ListConfigRevisions returns the newest revisions first; an empty status
	// selects all of them.
	ListConfigRevisions(ctx context.Context, status string, limit int) ([]domain.ConfigRevision, error)
}

// TeamStore persists teams and what belongs to them. Unknown teams, members,
// invitations and repositories are ErrNotFound.
type TeamStore interface {
	// CreateTeam also makes ownerID its owner.
	CreateTeam(ctx context.Context, t domain.Team, ownerID string) error
	// UpdateTeam writes the name and the storage limit.
	UpdateTeam(context.Context, domain.Team) error
	// DeleteTeam also revokes the team's tokens. It returns ErrConflict while
	// the team still has cloud projects.
	DeleteTeam(ctx context.Context, id string) error
	// TeamByID and ListTeams fill Role for userID. ListTeams returns the teams
	// userID is in, or every team with all.
	TeamByID(ctx context.Context, id, userID string) (domain.Team, error)
	ListTeams(ctx context.Context, userID string, all bool) ([]domain.Team, error)
	// TeamRole is empty when the user is not in the team.
	TeamRole(ctx context.Context, teamID, userID string) (string, error)
	ListTeamMembers(ctx context.Context, teamID string) ([]domain.TeamUser, error)
	// SetTeamMember adds a member or changes their role. It and
	// RemoveTeamMember return ErrConflict for the owner, who only changes
	// through TransferTeam; that makes the previous owner an administrator.
	SetTeamMember(ctx context.Context, teamID, userID, role string) error
	RemoveTeamMember(ctx context.Context, teamID, userID string) error
	TransferTeam(ctx context.Context, teamID, userID string) error

	CreateTeamInvite(context.Context, domain.TeamInvite) error
	// ListTeamInvites returns the unused ones, expired included, newest first.
	ListTeamInvites(ctx context.Context, teamID string) ([]domain.TeamInvite, error)
	DeleteTeamInvite(ctx context.Context, teamID, id string) error
	TeamInviteByHash(ctx context.Context, hash string) (domain.TeamInvite, error)
	// AcceptTeamInvite uses the invitation up and adds the member, or returns
	// ErrConflict when it was used or has expired.
	AcceptTeamInvite(ctx context.Context, id, userID string) error

	// CreateTeamRepo stores the repository with its keys. It and AddTeamRepoKey
	// return ErrConflict when the team already has a repository with a key.
	CreateTeamRepo(context.Context, domain.TeamRepo) error
	ListTeamRepos(ctx context.Context, teamID string) ([]domain.TeamRepo, error)
	DeleteTeamRepo(ctx context.Context, teamID, id string) error
	AddTeamRepoKey(ctx context.Context, teamID, repoID string, key domain.TeamRepoKey) error
	// TeamForRepo is the user's oldest team with the repository, or empty.
	TeamForRepo(ctx context.Context, userID, repoKey string) (string, error)

	// MoveManagedProject gives a project to a team, or to ownerID with an empty
	// team. ErrConflict means a project with its name and branch is there.
	MoveManagedProject(ctx context.Context, id, ownerID, teamID string) error

	// RecordProjectUsage counts one search of a project, by its name, for a user
	// or a team. ProjectUsage gives the counts of the trailing days, of every
	// project with an empty name.
	RecordProjectUsage(ctx context.Context, ownerID, project string) error
	ProjectUsage(ctx context.Context, ownerID, project string, days int) ([]domain.ProjectUsageDay, error)

	RecordTeamUsage(ctx context.Context, teamID, userID, endpoint string) error
	TeamUsage(ctx context.Context, teamID string, days int) ([]domain.TeamUsageRow, error)
}

// RuleStore persists development rules. Unknown rules are ErrNotFound.
type RuleStore interface {
	// ListRules returns the rules that belong to anyone in the filter, oldest
	// first, with their uses.
	ListRules(context.Context, domain.RuleFilter) ([]domain.DevRule, error)
	RuleByID(ctx context.Context, id string) (domain.DevRule, error)
	// SaveRules stores rules together with the file they come from, all or
	// none, and keeps each as a version. Version 1 creates a rule; a higher one
	// replaces the version before it. Like SetRuleStatus it is ErrConflict when
	// another change came first (Revision). Who a rule belongs to never changes.
	SaveRules(ctx context.Context, rules []domain.DevRule, source *domain.RuleSource) error
	// SetRuleStatus writes r.Status.
	SetRuleStatus(ctx context.Context, r domain.DevRule) error
	DeleteRule(ctx context.Context, id string) error
	// RuleVersions returns the newest first; ChangedBy is a username.
	RuleVersions(ctx context.Context, id string) ([]domain.RuleVersion, error)
	RecordRuleUses(ctx context.Context, ids []string) error
	// RuleUses counts the last 30 days, by day.
	RuleUses(ctx context.Context, id string) (map[string]int64, error)
	// RuleSources returns the files that still have rules.
	RuleSources(ctx context.Context, teamIDs []string, userID string, org bool) ([]domain.RuleSource, error)
}

// ProjectMemoryStore persists project memories. Unknown ones are ErrNotFound.
type ProjectMemoryStore interface {
	// ListMemories returns the newest first, with their uses.
	ListMemories(context.Context, domain.MemoryFilter) ([]domain.ProjectMemory, error)
	MemoryByID(ctx context.Context, id string) (domain.ProjectMemory, error)
	// SaveMemory stores a memory and keeps it as a version. Version 1 creates
	// it; a higher one replaces the version before it, along with what people
	// said about that, and is ErrConflict when another change came first.
	SaveMemory(context.Context, domain.ProjectMemory) error
	// SetMemoryState changes whom a memory belongs to, its status, sharing,
	// confirmation and anchors, not what it says. It is ErrConflict when
	// another change came first (Revision). settled drops what people said.
	SetMemoryState(ctx context.Context, m domain.ProjectMemory, settled bool) error
	// DeleteMemory also drops the suggestions about the memory.
	DeleteMemory(ctx context.Context, id string) error
	// MemoryVersions returns the newest first; ChangedBy is a username.
	MemoryVersions(ctx context.Context, id string) ([]domain.MemoryVersion, error)
	RecordMemoryUses(ctx context.Context, ids []string) error
	// FlagMemory replaces what the person said before.
	FlagMemory(context.Context, domain.MemoryFlag) error
	MemoryFlags(ctx context.Context, ids []string) ([]domain.MemoryFlag, error)
	// MemoryVectors returns those made by the model. A new version of a memory
	// has none until PutMemoryVectors, which leaves out those of older versions.
	MemoryVectors(ctx context.Context, model string, ids []string) (map[string][]float32, error)
	PutMemoryVectors(ctx context.Context, model string, vectors []domain.MemoryVector) error
	// ArchiveStaleMemories archives the active personal memories only agents
	// have confirmed, and none of them since before, as well as what they
	// saved and its owner has not confirmed since waiting. What somebody
	// imported waits as long as the others.
	ArchiveStaleMemories(ctx context.Context, before, waiting time.Time) (int64, error)
}

// MemoryReviewStore keeps what a model suggested to tidy up project memories.
type MemoryReviewStore interface {
	// StartMemoryReview is ErrConflict while another one is running for the same
	// owner and project. One without progress since dead counts as failed.
	StartMemoryReview(ctx context.Context, r domain.MemoryReview, dead time.Time) error
	// SaveMemoryReview stores progress and outcome.
	SaveMemoryReview(context.Context, domain.MemoryReview) error
	// MemoryReviews returns the newest first, with their counts.
	MemoryReviews(ctx context.Context, f domain.MemoryFilter, limit int) ([]domain.MemoryReview, error)
	// CountMemoryReviews counts those a person started by hand that are running or asked
	// the model something. One without progress since dead is not running.
	CountMemoryReviews(ctx context.Context, startedBy string, since, dead time.Time) (int, error)
	// AddMemorySuggestions makes pending ones about the same memories stale.
	AddMemorySuggestions(context.Context, []domain.MemorySuggestion) error
	MemorySuggestions(context.Context, domain.SuggestionFilter) ([]domain.MemorySuggestion, error)
	// ApplyMemoryBatch does all of it or nothing. It is ErrConflict when the
	// suggestion or a memory is not as expected any more.
	ApplyMemoryBatch(context.Context, domain.MemoryBatch) error
	DeleteMemoryReviews(ctx context.Context, before time.Time) error
	// SetWeeklyReview has the memories of an owner organized every week, or no
	// longer; WeeklyReviews returns the owners who want that.
	SetWeeklyReview(ctx context.Context, owner domain.MemoryOwner, on bool) error
	WeeklyReviews(ctx context.Context) ([]domain.MemoryOwner, error)
}

var (
	_ Store              = (*Postgres)(nil)
	_ CoarseVectorScorer = (*Postgres)(nil)
	_ OrphanCollector    = (*Postgres)(nil)
	_ Store              = (*Memory)(nil)
)
