package gitsync

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Run owns the single-instance queue lifecycle. A restart settles interrupted
// jobs before any new work is claimed, and shutdown waits for active tasks.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(s.options.PollInterval)
	defer ticker.Stop()
	s.cleanupAbandoned(ctx)
	// Recovery must finish before claiming new jobs. A brief database outage
	// at startup must not permanently disable a healthy server's scheduler.
	s.RecoverInterrupted(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	busy := map[string]bool{}
	type execution struct{ id, owner string }
	done := make(chan execution, s.options.Concurrency)
	poll := func() {
		if ctx.Err() != nil {
			return
		}
		syncs, err := s.git.ListGitRepositorySyncs(ctx, "")
		if err == nil {
			for _, sync := range syncs {
				if sync.ActiveJobID != "" || sync.AutoSyncPaused || sync.IntervalSeconds == 0 || sync.NextSyncAt.After(time.Now()) {
					continue
				}
				if repo, err := s.store.RepositoryByID(ctx, sync.RepositoryID); err == nil {
					_, _ = s.git.EnqueueGitSync(ctx, repo.ID, repo.OwnerID, "scheduled")
				}
			}
		}
		queued, err := s.store.JobsByStatus(ctx, domain.JobQueued)
		if err != nil {
			return
		}
		sort.SliceStable(queued, func(i, j int) bool {
			scheduled := func(job domain.IndexJob) bool {
				return job.GitMetadata != nil && job.GitMetadata.Trigger == "scheduled"
			}
			if scheduled(queued[i]) != scheduled(queued[j]) {
				return !scheduled(queued[i])
			}
			return queued[i].CreatedAt.Before(queued[j].CreatedAt)
		})
		for _, job := range queued {
			if len(busy) >= s.options.Concurrency {
				break
			}
			if job.GitMetadata == nil || busy[job.OwnerID] {
				continue
			}
			busy[job.OwnerID] = true
			wg.Add(1)
			go func(id, owner string) {
				defer wg.Done()
				s.ProcessJob(ctx, id)
				done <- execution{id: id, owner: owner}
			}(job.ID, job.OwnerID)
		}
	}
	poll()
	for {
		select {
		case <-ctx.Done():
			return
		case finished := <-done:
			delete(busy, finished.owner)
			// Disabled owners and temporarily failed settlements leave jobs
			// nonterminal. Wait for the normal poll before attempting them again.
			if job, err := s.store.JobByID(ctx, finished.id); err == nil && job.Status.Terminal() {
				poll()
			}
		case <-ticker.C:
			s.retrySettlements()
			s.cleanupAbandoned(ctx)
			poll()
		}
	}
}

// RecoverInterrupted also runs when ingestion is disabled. It settles previous
// executions and releases reservations without claiming or scheduling new work.
func (s *Service) RecoverInterrupted(ctx context.Context) {
	ticker := time.NewTicker(s.options.PollInterval)
	defer ticker.Stop()
	for !s.recoverInterrupted(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) cleanupAbandoned(parent context.Context) {
	cleaner, ok := s.reader.(interface{ CleanupAbandoned(context.Context) error })
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := cleaner.CleanupAbandoned(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("Git temporary cleanup failed")
	}
}

func (s *Service) recoverInterrupted(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	jobs, err := s.store.JobsByStatus(ctx, domain.JobRunning)
	if err != nil {
		slog.Warn("Git startup recovery will retry")
		return false
	}
	for _, job := range jobs {
		if job.GitMetadata == nil {
			continue
		}
		if err := s.git.FinishGitJob(ctx, job.ID, "git_sync_interrupted"); err != nil {
			slog.Warn("Git interrupted job recovery will retry", "job_id", job.ID)
			return false
		}
	}
	return true
}
