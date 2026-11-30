package gitsync

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type transientSettlementStore struct {
	*store.Memory
	attempts atomic.Int32
}

func (s *transientSettlementStore) FinishGitJob(ctx context.Context, id, code string) error {
	if s.attempts.Add(1) == 1 {
		return errors.New("temporary settlement outage")
	}
	return s.Memory.FinishGitJob(ctx, id, code)
}

func TestRunnerRetriesSettlementAfterExecutionExits(t *testing.T) {
	st, _, _, svc, reader := runnerFixture(t)
	flaky := &transientSettlementStore{Memory: st}
	svc.git = flaky
	svc.options.PollInterval = time.Millisecond
	settledNotice := make(chan struct{}, 1)
	svc.options.Published = func(string) {
		if jobs, _ := st.JobsByStatus(context.Background(), domain.JobFailed); len(jobs) == 1 {
			select {
			case settledNotice <- struct{}{}:
			default:
			}
		}
	}
	reader.err = errors.New("remote unavailable")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		jobs, _ := st.JobsByStatus(ctx, domain.JobFailed)
		if len(jobs) == 1 {
			if jobs[0].Error != "git_fetch_failed" {
				t.Fatalf("lost original error: %+v", jobs[0])
			}
			select {
			case <-settledNotice:
			case <-time.After(100 * time.Millisecond):
				t.Fatal("settlement retry did not refresh console state")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("execution exited but settlement never retried; owner remains blocked")
}

type claimCountingStore struct {
	*store.Memory
	claims  atomic.Int32
	started chan struct{}
}

func (s *claimCountingStore) ClaimGitJob(ctx context.Context, id string) (domain.IndexJob, error) {
	if s.claims.Add(1) == 1 {
		close(s.started)
	}
	return s.Memory.ClaimGitJob(ctx, id)
}

func TestRunnerDoesNotBusyLoopOnUnclaimableQueuedJob(t *testing.T) {
	st, _, _, svc, _ := runnerFixture(t)
	u, _ := st.UserByID(context.Background(), "owner")
	u.Disabled = true
	if err := st.UpdateUser(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	counted := &claimCountingStore{Memory: st, started: make(chan struct{})}
	svc.git = counted
	svc.options.PollInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	select {
	case <-counted.started:
	case <-time.After(time.Second):
		cancel()
		<-done
		t.Fatal("queue did not attempt initial claim")
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	<-done
	if attempts := counted.claims.Load(); attempts > 1 {
		t.Fatalf("unclaimable job retried without poll backoff: %d claims", attempts)
	}
}

type deleteOnClaimStore struct {
	*store.Memory
	before func()
}

func (s deleteOnClaimStore) ClaimGitJob(ctx context.Context, id string) (domain.IndexJob, error) {
	s.before()
	return s.Memory.ClaimGitJob(ctx, id)
}

func TestRunnerDeletionRacingClaimNeverStartsFetch(t *testing.T) {
	st, _, repo, svc, reader := runnerFixture(t)
	svc.git = deleteOnClaimStore{Memory: st, before: func() {
		if err := st.DeleteGitRepository(context.Background(), repo.ID, "owner"); err != nil {
			t.Fatal(err)
		}
		svc.CancelRepository(repo.ID)
	}}
	reader.before = func() { t.Error("deleted job entered fetch") }
	jobs, _ := st.JobsByStatus(context.Background(), domain.JobQueued)
	svc.ProcessJob(context.Background(), jobs[0].ID)
	job, _ := st.JobByID(context.Background(), jobs[0].ID)
	if job.Status != domain.JobCancelled {
		t.Fatalf("deleted job changed status: %+v", job)
	}
}

type blockingReader struct{ started chan context.Context }

func (r blockingReader) Fetch(ctx context.Context, _ Remote, _ string) (Checkout, error) {
	r.started <- ctx
	<-ctx.Done()
	return Checkout{}, ctx.Err()
}

func TestRunnerCancellationStopsDeletedRepositoryFetch(t *testing.T) {
	st, _, repo, svc, _ := runnerFixture(t)
	reader := blockingReader{started: make(chan context.Context, 1)}
	svc.reader = reader
	jobs, _ := st.JobsByStatus(context.Background(), domain.JobQueued)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { svc.ProcessJob(parent, jobs[0].ID); close(done) }()
	fetchCtx := <-reader.started
	if err := st.DeleteGitRepository(parent, repo.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	// The HTTP layer invokes this only after the delete transaction commits.
	svc.CancelRepository(repo.ID)
	select {
	case <-fetchCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("deleted repository fetch still occupies a runner slot")
	}
	<-done
}

func TestRecoveryOnlySettlesReservationsWithoutClaimingQueuedJobs(t *testing.T) {
	st, source, repo, svc, reader := runnerFixture(t)
	ctx := context.Background()
	jobs, _ := st.JobsByStatus(ctx, domain.JobQueued)
	job, err := st.ClaimGitJob(ctx, jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	snap := domain.Snapshot{ID: "interrupted-candidate", RepositoryID: repo.ID, SourceRevision: reader.checkout.Commit, IndexProfile: "test", BlobNames: []string{"pending"}, CreatedAt: time.Now()}
	if err := st.PrepareGitSnapshot(ctx, job.ID, snap, map[string]int64{"pending": 100}, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	_, queued, _, err := st.ImportGitRepository(ctx, source.ID, "owner", "another", "another", 0)
	if err != nil {
		t.Fatal(err)
	}
	reader.before = func() { t.Error("disabled recovery fetched Git") }
	svc.RecoverInterrupted(ctx)
	settled, _ := st.JobByID(ctx, job.ID)
	stillQueued, _ := st.JobByID(ctx, queued.ID)
	if settled.Status != domain.JobFailed || settled.GitMetadata.ReservedBytes != 0 || stillQueued.Status != domain.JobQueued {
		t.Fatalf("recovery failed: settled=%+v queued=%+v", settled, stillQueued)
	}
	if _, err := st.SnapshotByID(ctx, snap.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("candidate not removed: %v", err)
	}
}
