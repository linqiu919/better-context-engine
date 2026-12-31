package indexer

import (
	"context"
	"log/slog"
	"time"

	"github.com/linqiu919/better-context-engine/internal/store"
)

// Orphan GC: every client sync mints a new content-addressed checkpoint and
// only the newest one per user/project stays referenced, so superseded
// checkpoints (and blobs only they held) pile up — in production ~1,400
// orphan snapshots and ~73k blobs (~10 GB with postings) within a month.
// A nightly sweep removes them once they are past the grace window.

const (
	// orphanGrace keeps recently superseded checkpoints: a client may still
	// send an old checkpoint ID, and deleting it early would only force a
	// full re-upload (410) for no space gain worth having.
	orphanGrace = 14 * 24 * time.Hour
	// orphanGCHour is the Beijing-time hour the sweep runs — the quietest
	// traffic window, since the blob cascade is IO-heavy on the 2-core host.
	orphanGCHour = 4
	// orphanGCTimeout bounds one sweep; a backlog that does not fit resumes
	// the next night (every batch commits on its own).
	orphanGCTimeout = 3 * time.Hour
)

// StartOrphanGC schedules the nightly cleanup: expired model calls, and orphans
// when the store supports it (not the in-memory one).
func (s *Service) StartOrphanGC() {
	collector, _ := s.store.(store.OrphanCollector)
	s.orphanOnce.Do(func() {
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			for {
				timer := time.NewTimer(time.Until(nextOrphanGC(time.Now())))
				select {
				case <-timer.C:
				case <-s.stopCtx.Done():
					timer.Stop()
					return
				}
				s.purgeModelCalls()
				if collector != nil {
					s.collectOrphans(collector)
				}
			}
		}()
	})
}

// purgeModelCalls drops what the call log no longer has to keep.
func (s *Service) purgeModelCalls() {
	ctx, cancel := context.WithTimeout(s.stopCtx, time.Hour)
	defer cancel()
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		slog.Warn("model call log: cleanup skipped", "error", err)
		return
	}
	now := time.Now()
	keepCalls, keepContents := CallLogRetention(values)
	calls, contents, err := s.store.PurgeModelCalls(ctx, now.Add(-keepCalls), now.Add(-keepContents))
	if err != nil {
		slog.Warn("model call log: cleanup stopped early", "calls", calls, "contents", contents, "error", err)
		return
	}
	slog.Info("model call log: cleanup", "calls", calls, "contents", contents, "ms", time.Since(now).Milliseconds())
}

func (s *Service) collectOrphans(collector store.OrphanCollector) {
	// Share purgeMu with PurgeBCESnapshot so nightly orphan sweeps never stack
	// cascade deletes with user-triggered project deletions on a 2-core host.
	s.purgeMu.Lock()
	defer s.purgeMu.Unlock()
	if s.stopCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.stopCtx, orphanGCTimeout)
	defer cancel()
	started := time.Now()
	n, err := collector.CollectOrphans(ctx, orphanGrace)
	attrs := []any{"snapshots", n.Snapshots, "blobs", n.Blobs, "vectors", n.Vectors, "metrics", n.Metrics, "audits", n.Audits, "ms", time.Since(started).Milliseconds()}
	if err != nil {
		slog.Warn("orphan gc: sweep stopped early", append(attrs, "error", err)...)
		return
	}
	slog.Info("orphan gc", attrs...)
}

// nextOrphanGC is the next orphanGCHour:00 in Beijing time strictly after now.
func nextOrphanGC(now time.Time) time.Time {
	local := now.In(store.QuotaZone)
	next := time.Date(local.Year(), local.Month(), local.Day(), orphanGCHour, 0, 0, 0, store.QuotaZone)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
