package gitsync

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type stubReader struct {
	checkout Checkout
	err      error
	before   func()
}

func (r *stubReader) Fetch(context.Context, Remote, string) (Checkout, error) {
	if r.before != nil {
		r.before()
	}
	return r.checkout, r.err
}

func runnerFixture(t *testing.T) (*store.Memory, domain.GitSource, domain.Repository, *Service, *stubReader) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemory()
	if err := st.CreateUser(ctx, domain.User{ID: "owner", Username: "owner", Role: domain.RoleUser}); err != nil {
		t.Fatal(err)
	}
	source := domain.GitSource{ID: "src", OwnerID: "owner", Name: "repo", RemoteURL: "https://github.com/test/repo.git", RemoteKey: "github.com/test/repo"}
	if err := st.SaveGitSource(ctx, source); err != nil {
		t.Fatal(err)
	}
	source, _ = st.GitSourceByID(ctx, source.ID)
	repo, _, _, err := st.ImportGitRepository(ctx, source.ID, "owner", "main", "repo", 0)
	if err != nil {
		t.Fatal(err)
	}
	r := &stubReader{checkout: Checkout{Commit: "0123456789012345678901234567890123456789", Files: []File{{Path: "auth.go", Content: "package auth\nfunc Authenticate() bool { return true }\n"}}}}
	return st, source, repo, NewService(st, indexer.New(st, events.New(), indexer.ModelDefaults{}), r, Options{}), r
}

func runNext(t *testing.T, svc *Service, st *store.Memory) domain.IndexJob {
	t.Helper()
	jobs, err := st.JobsByStatus(context.Background(), domain.JobQueued)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("queued jobs: %v %v", jobs, err)
	}
	svc.ProcessJob(context.Background(), jobs[0].ID)
	j, err := st.JobByID(context.Background(), jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestRunnerPublishesAndSkipsUnchangedCommit(t *testing.T) {
	st, _, repo, svc, _ := runnerFixture(t)
	j := runNext(t, svc, st)
	if j.Status != domain.JobCompleted {
		t.Fatalf("first sync: %+v", j)
	}
	published, _ := st.RepositoryByID(context.Background(), repo.ID)
	if published.SnapshotID == "" || published.FileCount != 1 {
		t.Fatalf("not published: %+v", published)
	}
	if _, err := st.EnqueueGitSync(context.Background(), repo.ID, "owner", "manual"); err != nil {
		t.Fatal(err)
	}
	j = runNext(t, svc, st)
	after, _ := st.RepositoryByID(context.Background(), repo.ID)
	if j.Status != domain.JobCompleted || j.GitMetadata.Outcome != "unchanged" || after.SnapshotID != published.SnapshotID {
		t.Fatalf("unchanged sync republished: %+v %+v", j, after)
	}
	if _, err := st.UserCheckpoint(context.Background(), "owner"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Git sync changed MCP checkpoint: %v", err)
	}
}

func TestRunnerFailureKeepsPublishedSnapshot(t *testing.T) {
	st, _, repo, svc, reader := runnerFixture(t)
	runNext(t, svc, st)
	before, _ := st.RepositoryByID(context.Background(), repo.ID)
	reader.err = errors.New("secret credential must never appear in job")
	_, _ = st.EnqueueGitSync(context.Background(), repo.ID, "owner", "manual")
	j := runNext(t, svc, st)
	after, _ := st.RepositoryByID(context.Background(), repo.ID)
	if j.Status != domain.JobFailed || j.Error != "git_fetch_failed" || after.SnapshotID != before.SnapshotID {
		t.Fatalf("failure corrupted publication: %+v %+v", j, after)
	}
}

func TestRunnerRejectsCredentialChangeDuringFetch(t *testing.T) {
	st, source, repo, svc, reader := runnerFixture(t)
	reader.before = func() {
		source.CredentialUsername = "oauth2"
		source.CredentialToken = "rotated"
		if err := st.SaveGitSource(context.Background(), source); err != nil {
			t.Fatal(err)
		}
	}
	j := runNext(t, svc, st)
	after, _ := st.RepositoryByID(context.Background(), repo.ID)
	if j.Status != domain.JobFailed || after.SnapshotID != "" {
		t.Fatalf("stale credentials published: %+v %+v", j, after)
	}
}

func TestRunnerShutdownAndRecovery(t *testing.T) {
	st, _, _, svc, _ := runnerFixture(t)
	jobs, _ := st.JobsByStatus(context.Background(), domain.JobQueued)
	_, err := st.ClaimGitJob(context.Background(), jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		j, _ := st.JobByID(context.Background(), jobs[0].ID)
		if j.Status == domain.JobFailed {
			cancel()
			select {
			case <-done:
				return
			case <-time.After(time.Second):
				t.Fatal("shutdown blocked")
			}
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	t.Fatal("interrupted job was not recovered")
}

type brokenChunks struct{ *store.Memory }

func (s brokenChunks) PutChunks(context.Context, string, []domain.Chunk, []domain.ChunkPosting) error {
	return errors.New("injected chunk persistence failure")
}

func TestRunnerDoesNotPublishPartiallyIndexedContent(t *testing.T) {
	st, _, repo, svc, _ := runnerFixture(t)
	svc.indexer = indexer.New(brokenChunks{st}, events.New(), indexer.ModelDefaults{})
	j := runNext(t, svc, st)
	after, _ := st.RepositoryByID(context.Background(), repo.ID)
	if j.Status != domain.JobFailed || j.Error != "git_index_failed" || after.SnapshotID != "" {
		t.Fatalf("partial lexical index published: %+v %+v", j, after)
	}
	if _, err := st.ResolveGitSnapshot(context.Background(), "owner", j.GitMetadata.CandidateSnapshotID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("failed candidate is visible: %v", err)
	}
	// The blob write succeeded before chunks failed; a retry must repair it.
	svc.indexer = indexer.New(st, events.New(), indexer.ModelDefaults{})
	_, _ = st.EnqueueGitSync(context.Background(), repo.ID, "owner", "retry")
	j = runNext(t, svc, st)
	if j.Status != domain.JobCompleted {
		t.Fatalf("failed to repair partial ingest: %+v", j)
	}
	files, _ := st.RepositoryFiles(context.Background(), repo.ID)
	chunks, err := st.ChunksByBlobNames(context.Background(), []string{files[0].BlobName})
	if err != nil || len(chunks) == 0 {
		t.Fatalf("repaired publication lacks chunks: %v", err)
	}
}

func TestRunnerUnchangedCommitStillChecksSourceVersion(t *testing.T) {
	st, source, repo, svc, reader := runnerFixture(t)
	runNext(t, svc, st)
	_, _ = st.EnqueueGitSync(context.Background(), repo.ID, "owner", "manual")
	reader.before = func() {
		source.CredentialUsername = "oauth2"
		source.CredentialToken = "rotated"
		if err := st.SaveGitSource(context.Background(), source); err != nil {
			t.Fatal(err)
		}
	}
	j := runNext(t, svc, st)
	if j.Status != domain.JobFailed || j.Error != "git_config_changed" {
		t.Fatalf("unchanged commit bypassed credential CAS: %+v", j)
	}
}

func TestRunnerRealGitIncrementalSnapshotAndRetrieval(t *testing.T) {
	ctx := context.Background()
	st, _, repo, svc, _ := runnerFixture(t)
	bare, firstCommit := fixtureBare(t, map[string]fixtureBlob{
		"auth.go":   {content: "package auth\nfunc Authenticate() bool { return true }\n"},
		"common.go": {content: "package common\nfunc SharedHelper() {}\n"},
	})
	reader := localReader(t, bare)
	svc.reader = reader
	firstJob := runNext(t, svc, st)
	if firstJob.Status != domain.JobCompleted {
		t.Fatalf("initial Git sync: %+v", firstJob)
	}
	first, _ := st.RepositoryByID(ctx, repo.ID)
	old, err := st.ResolveGitSnapshot(ctx, "owner", first.SnapshotID)
	if err != nil || old.SourceRevision != firstCommit {
		t.Fatalf("initial published revision: %+v %v", old, err)
	}
	secondCommit := fixtureCommit(t, bare, map[string]fixtureBlob{
		"payments.go": {content: "package payments\nfunc CapturePayment() error { return nil }\n"},
		"common.go":   {content: "package common\nfunc SharedHelper() {}\n"},
	})
	fixtureGit(t, bare, "", "update-ref", "refs/heads/main", secondCommit)
	_, err = st.EnqueueGitSync(ctx, repo.ID, "owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	secondJob := runNext(t, svc, st)
	if secondJob.Status != domain.JobCompleted {
		t.Fatalf("incremental Git sync: %+v", secondJob)
	}
	after, _ := st.RepositoryByID(ctx, repo.ID)
	if after.SnapshotID == first.SnapshotID || after.FileCount != 2 {
		t.Fatalf("new snapshot not published: %+v", after)
	}
	manifest, _ := st.RepositoryFiles(ctx, repo.ID)
	for _, file := range manifest {
		if file.Path == "auth.go" {
			t.Fatal("deleted path retained in current manifest")
		}
	}
	if len(secondJob.GitMetadata.IngestSizes) != 1 {
		t.Fatalf("unchanged blob was charged again: %+v", secondJob.GitMetadata)
	}
	result, err := svc.indexer.SearchRepository(ctx, repo.ID, "CapturePayment", 6400)
	if err != nil || len(result.Hits) == 0 || result.Hits[0].Path != "payments.go" {
		t.Fatalf("current snapshot retrieval: %+v %v", result, err)
	}
	result, err = svc.indexer.SearchGitSnapshot(ctx, old, "Authenticate", 6400)
	if err != nil || len(result.Hits) == 0 || result.Hits[0].Path != "auth.go" {
		t.Fatalf("fixed old snapshot changed: %+v %v", result, err)
	}
	assertReaderClean(t, reader)
}

type transientRecoveryStore struct {
	*store.Memory
	reads atomic.Int32
}

func (s *transientRecoveryStore) JobsByStatus(ctx context.Context, status domain.JobStatus) ([]domain.IndexJob, error) {
	if status == domain.JobRunning && s.reads.Add(1) == 1 {
		return nil, errors.New("database temporarily unavailable")
	}
	return s.Memory.JobsByStatus(ctx, status)
}

func TestRunnerRetriesTransientStartupRecovery(t *testing.T) {
	st, _, _, svc, _ := runnerFixture(t)
	flaky := &transientRecoveryStore{Memory: st}
	svc.store = flaky
	svc.options.PollInterval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		jobs, _ := st.JobsByStatus(ctx, domain.JobCompleted)
		if len(jobs) == 1 {
			cancel()
			<-done
			return
		}
		select {
		case <-done:
			t.Fatal("transient recovery failure permanently stopped scheduler")
		default:
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("scheduler did not recover and process queue")
}

type branchRecorder struct{ branches chan string }

func (r branchRecorder) Fetch(_ context.Context, _ Remote, branch string) (Checkout, error) {
	r.branches <- branch
	return Checkout{Commit: "0123456789012345678901234567890123456789"}, nil
}

func TestRunnerManualImportPrecedesScheduledBacklog(t *testing.T) {
	st, source, _, svc, _ := runnerFixture(t)
	ctx := context.Background()
	jobs, _ := st.JobsByStatus(ctx, domain.JobQueued)
	scheduled := jobs[0]
	scheduled.GitMetadata.Trigger = "scheduled"
	scheduled.CreatedAt = time.Now().Add(-time.Hour)
	if err := st.UpdateJob(ctx, scheduled); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.ImportGitRepository(ctx, source.ID, "owner", "urgent", "urgent", 0); err != nil {
		t.Fatal(err)
	}
	branches := make(chan string, 2)
	svc.reader = branchRecorder{branches: branches}
	svc.options.Concurrency = 1
	app, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { svc.Run(app); close(done) }()
	select {
	case branch := <-branches:
		cancel()
		<-done
		if branch != "urgent" {
			t.Fatalf("manual import waited behind automatic backlog: %s", branch)
		}
	case <-time.After(time.Second):
		t.Fatal("queue did not start")
	}
}

type deleteBeforeBlob struct {
	*store.Memory
	repositoryID string
	once         sync.Once
	err          error
}

func (s *deleteBeforeBlob) PutBlob(ctx context.Context, blob domain.Blob) error {
	s.once.Do(func() { s.err = s.DeleteGitRepository(ctx, s.repositoryID, "owner") })
	if s.err != nil {
		return s.err
	}
	return s.Memory.PutBlob(ctx, blob)
}

func TestRunnerCannotWriteBlobAfterRepositoryDeletionSettlesQuota(t *testing.T) {
	st, _, repo, svc, reader := runnerFixture(t)
	svc.indexer = indexer.New(&deleteBeforeBlob{Memory: st, repositoryID: repo.ID}, events.New(), indexer.ModelDefaults{})
	runNext(t, svc, st)
	name := indexer.BlobName(reader.checkout.Files[0].Path, reader.checkout.Files[0].Content)
	exists, err := st.ExistingBlobNames(context.Background(), []string{name})
	if err != nil || exists[name] {
		t.Fatalf("blob escaped settled reservation: %v %v", exists, err)
	}
}

func TestRunnerDisabledOwnerKeepsQueuedJobUntilReenabled(t *testing.T) {
	st, _, _, svc, _ := runnerFixture(t)
	ctx := context.Background()
	u, _ := st.UserByID(ctx, "owner")
	u.Disabled = true
	if err := st.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	j := runNext(t, svc, st)
	if j.Status != domain.JobQueued {
		t.Fatalf("disabled owner lost accepted queued work: %+v", j)
	}
	u.Disabled = false
	if err := st.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	j = runNext(t, svc, st)
	if j.Status != domain.JobCompleted {
		t.Fatalf("reenabled owner could not resume queued work: %+v", j)
	}
}

type incompleteIndexStore struct {
	*store.Memory
	missing atomic.Bool
}

func (s *incompleteIndexStore) BlobChunkCounts(ctx context.Context, names []string) (map[string]int, error) {
	if s.missing.Load() {
		return map[string]int{}, nil
	}
	return s.Memory.BlobChunkCounts(ctx, names)
}
func (s *incompleteIndexStore) PutChunks(ctx context.Context, name string, chunks []domain.Chunk, postings []domain.ChunkPosting) error {
	s.missing.Store(false)
	return s.Memory.PutChunks(ctx, name, chunks, postings)
}

func TestRunnerUnchangedCommitRepairsMissingLexicalIndex(t *testing.T) {
	st, _, repo, svc, _ := runnerFixture(t)
	runNext(t, svc, st)
	before, _ := st.RepositoryByID(context.Background(), repo.ID)
	broken := &incompleteIndexStore{Memory: st}
	broken.missing.Store(true)
	svc.indexer = indexer.New(broken, events.New(), indexer.ModelDefaults{})
	_, _ = st.EnqueueGitSync(context.Background(), repo.ID, "owner", "manual")
	j := runNext(t, svc, st)
	after, _ := st.RepositoryByID(context.Background(), repo.ID)
	if j.Status != domain.JobCompleted || broken.missing.Load() || after.SnapshotID == before.SnapshotID {
		t.Fatalf("incomplete published index was skipped as unchanged: %+v", j)
	}
}
