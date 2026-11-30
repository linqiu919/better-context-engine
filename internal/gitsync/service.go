package gitsync

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type Fetcher interface {
	Fetch(context.Context, Remote, string) (Checkout, error)
}

type Options struct {
	Concurrency  int
	Timeout      time.Duration
	PollInterval time.Duration
	// Published can invalidate process-local quota/read-model caches.
	Published func(ownerID string)
}

type Service struct {
	store   store.Store
	git     store.GitStore
	indexer *indexer.Service
	reader  Fetcher
	options Options
	mu      sync.Mutex
	active  map[string]activeJob
	pending map[string]pendingSettlement
}

type pendingSettlement struct{ code, owner string }

type activeJob struct {
	repositoryID string
	cancel       context.CancelFunc
}

// CancelRepository is called after deletion commits. Registration precedes
// claiming, so deletion either cancels an execution or makes its claim fail.
func (s *Service) CancelRepository(repositoryID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, active := range s.active {
		if active.repositoryID == repositoryID {
			active.cancel()
		}
	}
}

func (s *Service) register(id, repositoryID string, cancel context.CancelFunc) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.active[id]; exists {
		return false
	}
	if s.active == nil {
		s.active = map[string]activeJob{}
	}
	s.active[id] = activeJob{repositoryID: repositoryID, cancel: cancel}
	return true
}

func (s *Service) unregister(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, id)
}

func NewService(st store.Store, idx *indexer.Service, reader Fetcher, opts Options) *Service {
	gs, ok := st.(store.GitStore)
	if !ok {
		panic("Git service requires a GitStore")
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 2
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Minute
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 15 * time.Second
	}
	return &Service{store: st, git: gs, indexer: idx, reader: reader, options: opts}
}

func (s *Service) quotaSettings(ctx context.Context) domain.QuotaSettings {
	values, _ := s.store.GetSettings(ctx)
	get := func(key string, fallback int) int {
		n, err := strconv.Atoi(values[key])
		if err == nil && n > 0 {
			return n
		}
		return fallback
	}
	return domain.QuotaSettings{StorageLimitMB: get("quota_storage_mb", 100), DailyUpload: get("quota_daily_upload", 500)}
}

// ProcessJob runs one durable job. Publication and terminal settlement are
// transactions owned by the store; no stale repository object is written back.
func (s *Service) ProcessJob(parent context.Context, id string) {
	ctx, cancel := context.WithTimeout(parent, s.options.Timeout)
	defer cancel()
	queued, err := s.store.JobByID(ctx, id)
	if err != nil || !s.register(id, queued.RepositoryID, cancel) {
		return
	}
	defer s.unregister(id)
	job, err := s.git.ClaimGitJob(ctx, id)
	if err != nil {
		return
	}
	code := "git_sync_interrupted"
	settled := false
	defer func() {
		if !settled {
			s.finish(id, code, job.OwnerID)
		}
		if s.options.Published != nil {
			s.options.Published(job.OwnerID)
		}
	}()
	sync, err := s.git.GitRepositorySyncByID(ctx, job.RepositoryID)
	if err != nil {
		code = jobError(err)
		return
	}
	source, err := s.git.GitSourceByID(ctx, sync.GitSourceID)
	if err != nil {
		code = jobError(err)
		return
	}
	checkout, err := s.reader.Fetch(ctx, Remote{URL: source.RemoteURL, Username: source.CredentialUsername, Token: source.CredentialToken}, sync.Branch)
	if err != nil {
		code = jobError(err)
		return
	}
	if !validOID(checkout.Commit) {
		code = "git_invalid_revision"
		return
	}
	inputs := make([]indexer.FileInput, len(checkout.Files))
	for i, file := range checkout.Files {
		inputs[i] = indexer.FileInput{Path: file.Path, Content: file.Content}
	}
	profile := IndexProfile + "/" + s.indexer.GitIndexProfile(ctx)
	if job.GitMetadata.BaseSnapshotID != "" {
		base, err := s.store.SnapshotByID(ctx, job.GitMetadata.BaseSnapshotID)
		if err != nil {
			code = jobError(err)
			return
		}
		if base.SourceRevision == checkout.Commit && base.IndexProfile == profile {
			ready, err := s.indexer.GitFilesReady(ctx, inputs)
			if err != nil {
				code = "git_index_failed"
				return
			}
			set := make(map[string]bool, len(base.BlobNames))
			for _, name := range base.BlobNames {
				set[name] = true
			}
			ready = ready && len(set) == len(inputs)
			for _, input := range inputs {
				if !set[indexer.BlobName(input.Path, input.Content)] {
					ready = false
					break
				}
			}
			if ready {
				if err := s.git.FinishGitJob(ctx, id, ""); err != nil {
					code = jobError(err)
					return
				}
				settled = true
				return
			}
		}
	}
	sizes := make(map[string]int64, len(checkout.Files))
	paths := make(map[string]bool, len(checkout.Files))
	for _, file := range checkout.Files {
		if paths[file.Path] || !validPath(file.Path) {
			code = "git_invalid_tree"
			return
		}
		paths[file.Path] = true
		sizes[indexer.BlobName(file.Path, file.Content)] = store.EstimatedStoredSize(int64(len(file.Content)))
	}
	names := make([]string, 0, len(sizes))
	for name := range sizes {
		names = append(names, name)
	}
	sort.Strings(names)
	snapshot := domain.Snapshot{ID: identity.NewID("snap"), RepositoryID: job.RepositoryID, ParentID: job.GitMetadata.BaseSnapshotID, SourceRevision: checkout.Commit, IndexProfile: profile, BlobNames: names, CreatedAt: time.Now()}
	if err := s.git.PrepareGitSnapshot(ctx, id, snapshot, sizes, s.quotaSettings(ctx)); err != nil {
		code = jobError(err)
		return
	}
	files, err := s.indexer.PrepareGitFiles(store.WithGitJob(ctx, id), job.RepositoryID, inputs)
	if err != nil {
		code = "git_index_failed"
		if ctx.Err() != nil {
			code = jobError(ctx.Err())
		}
		return
	}
	if err := s.git.PublishGitSnapshot(ctx, id, files); err != nil {
		code = jobError(err)
		return
	}
	settled = true
	// Vector backfill may improve quality later; lexical publication is complete.
	s.indexer.EnsureEmbeddingsAsync(names)
}

func (s *Service) finish(id, code, owner string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.git.FinishGitJob(ctx, id, code); err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("Git job settlement failed", "job_id", id, "code", code)
		s.mu.Lock()
		if s.pending == nil {
			s.pending = map[string]pendingSettlement{}
		}
		s.pending[id] = pendingSettlement{code: code, owner: owner}
		s.mu.Unlock()
		return false
	}
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
	return true
}

// Retry only executions that have exited; running fetches are never recovered
// by a normal poll. The durable running job also survives a process restart.
func (s *Service) retrySettlements() {
	s.mu.Lock()
	pending := make(map[string]pendingSettlement, len(s.pending))
	for id, settlement := range s.pending {
		pending[id] = settlement
	}
	s.mu.Unlock()
	for id, settlement := range pending {
		if s.finish(id, settlement.code, settlement.owner) && s.options.Published != nil {
			s.options.Published(settlement.owner)
		}
	}
}

func jobError(err error) string {
	var classified *Error
	if errors.As(err, &classified) {
		return classified.Code
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "git_timeout"
	case errors.Is(err, context.Canceled):
		return "git_cancelled"
	case errors.Is(err, store.ErrDisabled):
		return "owner_disabled"
	case errors.Is(err, store.ErrNotFound):
		return "git_target_deleted"
	case errors.Is(err, store.ErrConflict):
		return "git_config_changed"
	case errors.Is(err, store.ErrStorageLimit):
		return "storage_limit"
	case errors.Is(err, store.ErrQuotaExhausted):
		return "quota_exhausted"
	default:
		return "git_fetch_failed"
	}
}
