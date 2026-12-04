package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

func TestACEPendingUploadCapacity(t *testing.T) {
	for _, stored := range []bool{false, true} {
		t.Run(fmt.Sprintf("stored=%v", stored), func(t *testing.T) {
			s := gitTestStore(t)
			gs, _, job := gitFixture(t, s)
			ctx := context.Background()
			limits := domain.QuotaSettings{StorageLimitMB: 1, DailyUpload: 10}
			// With 440000 bytes already archived, two additional
			// 300000-byte uploads exceed 1 MiB after encryption (1386801).
			if err := s.SetSettings(ctx, map[string]string{"quota_storage_mb": "1"}); err != nil {
				t.Fatal(err)
			}
			if err := s.PutBlob(ctx, domain.Blob{Name: "old", Path: "old.txt", Content: strings.Repeat("x", 440000), CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "mcp_old", BlobNames: []string{"old"}, CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "old", SnapshotID: "mcp_old"}); err != nil {
				t.Fatal(err)
			}
			size := EstimatedStoredSize(300000)
			if _, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"mcp": size}, limits); err != nil {
				t.Fatal(err)
			}
			if stored {
				if err := s.PutBlob(ctx, domain.Blob{Name: "mcp", Path: "mcp.go", Content: strings.Repeat("x", 300000), CreatedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
				t.Fatal(err)
			}
			err := gs.PrepareGitSnapshot(ctx, job.ID, domain.Snapshot{ID: "candidate", RepositoryID: job.RepositoryID, SourceRevision: "rev", IndexProfile: "v1", BlobNames: []string{"git"}}, map[string]int64{"git": size}, limits)
			if !errors.Is(err, ErrStorageLimit) {
				t.Fatalf("accepted unarchived MCP upload bypassed shared capacity: %v", err)
			}
		})
	}
}

func TestACEUploadDailyLimitAppliesToEveryRequest(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty=%v", empty), func(t *testing.T) {
			s := gitTestStore(t)
			gs, _, job := gitFixture(t, s)
			ctx := context.Background()
			if err := s.PutBlob(ctx, domain.Blob{Name: "shared", Path: "a.go", Content: "package a"}); err != nil {
				t.Fatal(err)
			}
			if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "legacy", BlobNames: []string{"shared"}, CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "mcp", SnapshotID: "legacy"}); err != nil {
				t.Fatal(err)
			}
			limits := domain.QuotaSettings{StorageLimitMB: 1, DailyUpload: 1}
			sizes := map[string]int64{"shared": 57}
			if empty {
				sizes = nil
			}
			if _, err := gs.ReserveACEUpload(ctx, "owner", sizes, limits); err != nil {
				t.Fatal(err)
			}
			if _, err := gs.ReserveACEUpload(ctx, "owner", sizes, limits); !errors.Is(err, ErrQuotaExhausted) {
				t.Errorf("MCP request bypassed exhausted daily count: %v", err)
			}
			if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
				t.Fatal(err)
			}
			if err := gs.PrepareGitSnapshot(ctx, job.ID, domain.Snapshot{ID: "candidate", RepositoryID: job.RepositoryID, SourceRevision: "rev", IndexProfile: "v1", BlobNames: []string{"shared"}}, map[string]int64{"shared": 57}, limits); err != nil {
				t.Fatalf("unchanged Git content must remain free: %v", err)
			}
			usage, err := s.QuotaUsageToday(ctx, "owner")
			if err != nil || usage["upload"] != 1 {
				t.Fatalf("rejected request changed usage: %+v %v", usage, err)
			}
		})
	}
}

func TestACEPendingUploadDeduplicatesUntilArchive(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	limits := domain.QuotaSettings{StorageLimitMB: 1, DailyUpload: 10}
	for i := 0; i < 2; i++ {
		n, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"shared": 57}, limits)
		want := int64(57)
		if i > 0 {
			want = 0
		}
		if err != nil || n != want {
			t.Fatalf("reservation %d: bytes=%d err=%v", i, n, err)
		}
	}
	held, err := s.UserHeldBlobNames(ctx, "owner", []string{"shared"})
	if err != nil || held["shared"] {
		t.Fatalf("unwritten reservation must not suppress upload: %+v %v", held, err)
	}
	if err := s.PutBlob(ctx, domain.Blob{Name: "shared", Path: "a.go", Content: "package a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.UserStorageBytes(ctx, "owner"); err != nil || n != 57 {
		t.Fatalf("unarchived storage: %d %v", n, err)
	}
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{"shared": 57})
	j, err := s.JobByID(ctx, job.ID)
	if err != nil || j.GitMetadata.ReservedBytes != 0 {
		t.Fatalf("Git double charged accepted MCP content: %+v %v", j.GitMetadata, err)
	}
	if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "legacy", BlobNames: []string{"shared"}, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "mcp", SnapshotID: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.UserStorageBytes(ctx, "owner"); err != nil || n != 57 {
		t.Fatalf("archive double counted reservation: %d %v", n, err)
	}
	usage, err := s.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload_bytes"] != 57 || usage["upload"] != 2 {
		t.Fatalf("deduplicated daily usage: %+v %v", usage, err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "failed"); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeACEProject(ctx, "owner", "mcp", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := s.UserStorageBytes(ctx, "owner"); err != nil || n != 0 {
		t.Fatalf("archived reservation leaked after purge: %d %v", n, err)
	}
}

// Advance only reservation timestamps/quota dates, without sleeping or
// changing the process clock. The store methods below still run normally.
func ageACEUploadReservations(t *testing.T, s Store, owner, day string) {
	t.Helper()
	switch st := s.(type) {
	case *Memory:
		st.mu.Lock()
		defer st.mu.Unlock()
		for n, r := range st.aceUploads[owner] {
			r.UpdatedAt = time.Now().Add(-48 * time.Hour)
			if day != "" {
				r.QuotaDay = day
			}
			st.aceUploads[owner][n] = r
		}
		if day != "" {
			prefix := quotaDayPrefix(owner)
			for _, kind := range []string{"upload", "upload_bytes"} {
				st.quotaUsage[owner+"|"+day+"|"+kind] = st.quotaUsage[prefix+kind]
				delete(st.quotaUsage, prefix+kind)
			}
		}
	case *Postgres:
		if _, err := st.db.Exec(`UPDATE ace_upload_reservations SET updated_at=now()-interval '48 hours' WHERE user_id=$1`, owner); err != nil {
			t.Fatal(err)
		}
		if day != "" {
			if _, err := st.db.Exec(`UPDATE ace_upload_reservations SET quota_day=$2::date WHERE user_id=$1`, owner, day); err != nil {
				t.Fatal(err)
			}
			if _, err := st.db.Exec(`UPDATE user_quota_usage SET day=$2::date WHERE user_id=$1`, owner, day); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestACEUploadFailedArchiveExpirySettlesOriginalDay(t *testing.T) {
	s := gitTestStore(t)
	gs, _, _ := gitFixture(t, s)
	ctx := context.Background()
	if _, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"written": 57, "missing": 60}, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutBlob(ctx, domain.Blob{Name: "written", Path: "a.go", Content: "package a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	day := QuotaDay(time.Now()).AddDate(0, 0, -2).Format("2006-01-02")
	ageACEUploadReservations(t, s, "owner", day)
	if err := s.AddQuotaUsage(ctx, "owner", "upload_bytes", 200); err != nil {
		t.Fatal(err)
	}
	// No checkpoint or archive was saved. A subsequent admission expires
	// stale ownership and refunds only the bytes that never materialized.
	for i := 0; i < 2; i++ {
		if _, err := gs.ReserveACEUpload(ctx, "owner", nil, domain.QuotaSettings{}); err != nil {
			t.Fatal(err)
		}
	}
	usage, err := s.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload_bytes"] != 200 || usage["upload"] != 2 {
		t.Fatalf("refund hit today's quota: %+v %v", usage, err)
	}
	var bytes, calls int64
	switch st := s.(type) {
	case *Memory:
		bytes, calls = st.quotaUsage["owner|"+day+"|upload_bytes"], st.quotaUsage["owner|"+day+"|upload"]
	case *Postgres:
		if err := st.db.QueryRow(`SELECT coalesce(sum(used) FILTER(WHERE kind='upload_bytes'),0),coalesce(sum(used) FILTER(WHERE kind='upload'),0) FROM user_quota_usage WHERE user_id='owner' AND day=$1::date`, day).Scan(&bytes, &calls); err != nil {
			t.Fatal(err)
		}
	}
	if bytes != 57 || calls != 1 {
		t.Fatalf("past consumption or request count refunded twice: bytes=%d calls=%d", bytes, calls)
	}
	if n, err := s.UserStorageBytes(ctx, "owner"); err != nil || n != 0 {
		t.Fatalf("failed archive leaked owner capacity: %d %v", n, err)
	}
}

func TestACEUploadBorrowsGitReservationUntilSettlement(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{"shared": 57})
	if n, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"shared": 57}, domain.QuotaSettings{}); err != nil || n != 0 {
		t.Fatalf("shared reservation: %d %v", n, err)
	}
	ageACEUploadReservations(t, s, "owner", "")
	if _, err := gs.ReserveACEUpload(ctx, "owner", nil, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "failed"); err != nil {
		t.Fatal(err)
	}
	usage, err := s.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload_bytes"] != 57 {
		t.Fatalf("live MCP reservation refunded with Git: %+v %v", usage, err)
	}
	if _, err := gs.ReserveACEUpload(ctx, "owner", nil, domain.QuotaSettings{}); err != nil {
		t.Fatal(err)
	}
	usage, err = s.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload_bytes"] != 0 || usage["upload"] != 4 {
		t.Fatalf("transferred missing bytes leaked: %+v %v", usage, err)
	}
}

func TestACEPendingReferenceSurvivesOtherOwnerPurge(t *testing.T) {
	s := gitTestStore(t)
	gs, _, _ := gitFixture(t, s)
	ctx := context.Background()
	if err := s.PutBlob(ctx, domain.Blob{Name: "shared", Path: "a.go", Content: "package a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "legacy", BlobNames: []string{"shared"}, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "mcp", SnapshotID: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if n, err := gs.ReserveACEUpload(ctx, "other", map[string]int64{"shared": 57}, domain.QuotaSettings{}); err != nil || n != 57 {
		t.Fatalf("cross-owner charge: %d %v", n, err)
	}
	if err := s.PurgeACEProject(ctx, "owner", "mcp", ""); err != nil {
		t.Fatal(err)
	}
	held, err := s.UserHeldBlobNames(ctx, "other", []string{"shared"})
	if err != nil || !held["shared"] {
		t.Fatalf("purge deleted accepted pending content: %+v %v", held, err)
	}
}

func TestACEArchiveAfterReservationExpiryRechecksCapacity(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	if err := s.SetSettings(ctx, map[string]string{"quota_storage_mb": "1"}); err != nil {
		t.Fatal(err)
	}
	put := func(name string, n int) {
		t.Helper()
		if err := s.PutBlob(ctx, domain.Blob{Name: name, Path: name + ".txt", Content: strings.Repeat("x", n), CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	put("old", 440000)
	if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "old", BlobNames: []string{"old"}, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "old", SnapshotID: "old"}); err != nil {
		t.Fatal(err)
	}
	size := EstimatedStoredSize(300000)
	if _, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"mcp": size}, domain.QuotaSettings{StorageLimitMB: 1}); err != nil {
		t.Fatal(err)
	}
	put("mcp", 300000)
	ageACEUploadReservations(t, s, "owner", "")
	if _, err := gs.ReserveACEUpload(ctx, "owner", nil, domain.QuotaSettings{StorageLimitMB: 1}); err != nil {
		t.Fatal(err)
	}
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{"git": size})
	put("git", 300000)
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "git.txt", BlobName: "git"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "late", BlobNames: []string{"mcp"}, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "new", SnapshotID: "late"}); !errors.Is(err, ErrStorageLimit) {
		t.Fatalf("late archive bypassed released reservation: %v", err)
	}
	refs, err := s.ACEProjectRefs(ctx, "owner")
	if err != nil || len(refs) != 1 || refs[0].SnapshotID != "old" {
		t.Fatalf("rejected archive changed project references: %+v %v", refs, err)
	}
}

type gitStoreUnderTest interface {
	Store
	PurgeACEProject(context.Context, string, string, string) error
	LatestSnapshot(context.Context) (domain.Snapshot, error)
}

func gitTestStore(t *testing.T) gitStoreUnderTest {
	if os.Getenv("BCE_TEST_STORE") == "postgres" {
		return postgresGitFixture(t)
	}
	return NewMemory()
}

func TestRepositoryJobsCursor(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, _ := gitFixture(t, s)
	ctx := context.Background()
	stamp := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	for i := 0; i < 123; i++ {
		if err := s.CreateJob(ctx, domain.IndexJob{ID: fmt.Sprintf("history-%03d", i), RepositoryID: repo.ID, OwnerID: "owner", Status: domain.JobCompleted, CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	other, _, _, err := gs.ImportGitRepository(ctx, "source", "owner", "other", "other", 0)
	if err != nil {
		t.Fatal(err)
	}
	var cursor *RepositoryJobCursor
	seen := map[string]bool{}
	var previous domain.IndexJob
	for page := 0; ; page++ {
		jobs, err := gs.RepositoryJobs(ctx, repo.ID, 20, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) == 0 {
			break
		}
		if page == 0 {
			if len(jobs) != 20 {
				t.Fatalf("page size: %d", len(jobs))
			}
			if err := s.CreateJob(ctx, domain.IndexJob{ID: "insert-after-first-page", RepositoryID: repo.ID, OwnerID: "owner", Status: domain.JobCompleted, CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		for _, j := range jobs {
			if j.RepositoryID == other.ID || j.ID == "insert-after-first-page" || seen[j.ID] {
				t.Fatalf("page drift: %s", j.ID)
			}
			if previous.ID != "" && (j.CreatedAt.After(previous.CreatedAt) || (j.CreatedAt.Equal(previous.CreatedAt) && j.ID >= previous.ID)) {
				t.Fatalf("unstable order: %s then %s", previous.ID, j.ID)
			}
			seen[j.ID] = true
			previous = j
		}
		last := jobs[len(jobs)-1]
		cursor = &RepositoryJobCursor{RepositoryID: repo.ID, CreatedAt: last.CreatedAt, ID: last.ID}
	}
	if len(seen) != 124 {
		t.Fatalf("expected all original jobs, got %d", len(seen))
	}
}

func gitFixture(t *testing.T, s Store) (GitStore, domain.Repository, domain.IndexJob) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"owner", "other"} {
		if err := s.CreateUser(ctx, domain.User{ID: id, Username: id, Role: domain.RoleUser, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	gs, ok := s.(GitStore)
	if !ok {
		t.Fatal("store does not implement GitStore")
	}
	err := gs.SaveGitSource(ctx, domain.GitSource{ID: "source", OwnerID: "owner", Name: "source", RemoteURL: "https://example.com/team/repo.git", RemoteKey: "https://example.com/team/repo", CredentialUsername: "token", CredentialToken: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	repo, job, existing, err := gs.ImportGitRepository(ctx, "source", "owner", "main", "project", 300)
	if err != nil || existing {
		t.Fatalf("initial import: %v existing=%v", err, existing)
	}
	return gs, repo, job
}

func TestGitImportAndEnqueueAreIdempotent(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, job := gitFixture(t, s)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, j, existing, err := gs.ImportGitRepository(ctx, "source", "owner", "main", "ignored", 0)
			if err != nil || !existing || r.ID != repo.ID || j.ID != job.ID {
				t.Errorf("duplicate import: %v %+v %+v %v", err, r, j, existing)
			}
			j, err = gs.EnqueueGitSync(ctx, repo.ID, "owner", "manual")
			if err != nil || j.ID != job.ID {
				t.Errorf("duplicate enqueue: %v %+v", err, j)
			}
		}()
	}
	wg.Wait()
	if _, _, _, err := gs.ImportGitRepository(ctx, "source", "other", "main", "project", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign import: %v", err)
	}
	if err := gs.DeleteGitSource(ctx, "source", "owner"); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete source in use: %v", err)
	}
}

func TestGitTokenOnlyAndMultilineCredentials(t *testing.T) {
	s := gitTestStore(t)
	gs, _, _ := gitFixture(t, s)
	ctx := context.Background()
	for _, token := range []string{"token-without-username", "-----BEGIN OPENSSH PRIVATE KEY-----\nfixture-key-material\n-----END OPENSSH PRIVATE KEY-----\n", ""} {
		source, err := gs.GitSourceByID(ctx, "source")
		if err != nil {
			t.Fatal(err)
		}
		source.CredentialUsername, source.CredentialToken = "", token
		if err := gs.SaveGitSource(ctx, source); err != nil {
			t.Fatalf("save credential without username: %v", err)
		}
		got, err := gs.GitSourceByID(ctx, source.ID)
		if err != nil || got.CredentialUsername != "" || got.CredentialToken != token {
			t.Fatalf("credential round trip failed: %v", err)
		}
		if pg, ok := s.(*Postgres); ok && token != "" {
			var cipher string
			if err := pg.db.QueryRowContext(ctx, `SELECT credential_cipher FROM git_sources WHERE id=$1`, source.ID).Scan(&cipher); err != nil || cipher == "" || strings.Contains(cipher, token) || strings.Contains(cipher, "fixture-key-material") {
				t.Fatalf("credential was not encrypted: %v", err)
			}
		}
	}
}

func TestGitCredentialsCASAndContentVersions(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, job := gitFixture(t, s)
	ctx := context.Background()
	source, err := gs.GitSourceByID(ctx, "source")
	if err != nil {
		t.Fatal(err)
	}
	stale := source
	source.CredentialToken = "replacement"
	if err = gs.SaveGitSource(ctx, source); err != nil {
		t.Fatal(err)
	}
	stale.Name = "stale"
	if err = gs.SaveGitSource(ctx, stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("lost credential update allowed: %v", err)
	}
	source, _ = gs.GitSourceByID(ctx, "source")
	source.RemoteURL = "https://elsewhere/repo"
	if err = gs.SaveGitSource(ctx, source); !errors.Is(err, ErrConflict) {
		t.Fatalf("remote mutation: %v", err)
	}
	claimed, err := gs.ClaimGitJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.GitMetadata.CapturedSourceVersion != 2 {
		t.Fatalf("captured version: %+v", claimed.GitMetadata)
	}
	before, _ := gs.GitRepositorySyncByID(ctx, repo.ID)
	after, err := gs.UpdateGitRepositorySync(ctx, repo.ID, "owner", "renamed", 900, true)
	if err != nil || after.ConfigVersion != before.ConfigVersion {
		t.Fatalf("schedule changed content version: %v %+v", err, after)
	}
	if err = gs.FinishGitJob(ctx, job.ID, ""); err != nil {
		t.Fatal(err)
	}
	j, _ := s.JobByID(ctx, job.ID)
	if j.Status != domain.JobCompleted || j.GitMetadata.Outcome != "unchanged" {
		t.Fatalf("unchanged: %+v", j)
	}
}

func prepareGit(t *testing.T, s Store, gs GitStore, job domain.IndexJob, id, revision string, names map[string]int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	var blobs []string
	for n := range names {
		blobs = append(blobs, n)
	}
	if err := gs.PrepareGitSnapshot(ctx, job.ID, domain.Snapshot{ID: id, RepositoryID: job.RepositoryID, BlobNames: blobs, SourceRevision: revision, IndexProfile: "v1", CreatedAt: time.Now()}, names, domain.QuotaSettings{StorageLimitMB: 1, DailyUpload: 10}); err != nil {
		t.Fatal(err)
	}
}

func TestGitPublicationIsAtomicAndRetainsOldSnapshot(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "snap_first", "revision1", map[string]int64{"blob1": 57})
	if _, err := gs.ResolveGitSnapshot(ctx, "owner", "snap_first"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("candidate visible: %v", err)
	}
	if _, err := s.LatestSnapshot(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Git candidate leaked to legacy fallback: %v", err)
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "a.go", BlobName: "blob1"}}); err == nil {
		t.Fatal("published missing blob")
	}
	if err := s.PutBlob(ctx, domain.Blob{Name: "blob1", Path: "a.go", Content: "package a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "a.go", BlobName: "blob1"}}); err != nil {
		t.Fatal(err)
	}
	first, err := gs.ResolveGitSnapshot(ctx, "owner", "snap_first")
	if err != nil || first.PublishedAt.IsZero() {
		t.Fatalf("published snapshot: %v %+v", err, first)
	}
	next, err := gs.EnqueueGitSync(ctx, repo.ID, "owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	prepareGit(t, s, gs, next, "snap_second", "revision2", map[string]int64{})
	if err := gs.PublishGitSnapshot(ctx, next.ID, nil); err != nil {
		t.Fatal(err)
	}
	old, err := gs.ResolveGitSnapshot(ctx, "owner", "snap_first")
	if err != nil || old.RetiredAt.IsZero() {
		t.Fatalf("retired snapshot lost: %v %+v", err, old)
	}
	files, _ := s.RepositoryFiles(ctx, repo.ID)
	if len(files) != 0 {
		t.Fatalf("empty manifest not published: %+v", files)
	}
	if _, err := s.LatestSnapshot(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("published Git leaked to legacy fallback: %v", err)
	}
	if err := gs.DeleteGitRepository(ctx, repo.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ResolveGitSnapshot(ctx, "owner", "snap_second"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted repo authorized: %v", err)
	}
	if err := gs.PublishGitSnapshot(ctx, next.ID, nil); err == nil {
		t.Fatal("deleted repository resurrected")
	}
}

func TestGitCredentialChangeRejectsPublishAndUnchanged(t *testing.T) {
	for _, prepare := range []bool{false, true} {
		t.Run(map[bool]string{false: "unchanged", true: "publish"}[prepare], func(t *testing.T) {
			s := gitTestStore(t)
			gs, repo, job := gitFixture(t, s)
			ctx := context.Background()
			if prepare {
				prepareGit(t, s, gs, job, "candidate", "revision", map[string]int64{})
			} else if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
				t.Fatal(err)
			}
			src, _ := gs.GitSourceByID(ctx, "source")
			src.CredentialToken = "new"
			if err := gs.SaveGitSource(ctx, src); err != nil {
				t.Fatal(err)
			}
			var err error
			if prepare {
				err = gs.PublishGitSnapshot(ctx, job.ID, nil)
			} else {
				err = gs.FinishGitJob(ctx, job.ID, "")
			}
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("stale version accepted: %v", err)
			}
			r, _ := s.RepositoryByID(ctx, repo.ID)
			if r.SnapshotID != "" {
				t.Fatalf("stale version published: %+v", r)
			}
			if err := gs.FinishGitJob(ctx, job.ID, "git_config_changed"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGitAndACEAdmissionShareOwnerCapacity(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "candidate", "revision", map[string]int64{"large": 700000})
	if _, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"another": 700000}, domain.QuotaSettings{StorageLimitMB: 1}); !errors.Is(err, ErrStorageLimit) {
		t.Fatalf("Git reservation bypassed: %v", err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "git_auth_failed"); err != nil {
		t.Fatal(err)
	}
	if n, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"another": 700000}, domain.QuotaSettings{StorageLimitMB: 1}); err != nil || n != 700000 {
		t.Fatalf("unconsumed reservation not refunded: %d %v", n, err)
	}
	usage, _ := s.QuotaUsageToday(ctx, "owner")
	if usage["upload"] != 1 || usage["upload_bytes"] != 700000 {
		t.Fatalf("quota settlement: %+v", usage)
	}
}

func TestGitFailedCandidateChargesOnlyMaterializedBytes(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "candidate", "revision", map[string]int64{"written": 57, "missing": 70})
	if err := s.PutBlob(ctx, domain.Blob{Name: "written", Path: "x.go", Content: "package x", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "git_resource_limit"); err != nil {
		t.Fatal(err)
	}
	j, _ := s.JobByID(ctx, job.ID)
	if !j.GitMetadata.QuotaSettled || j.GitMetadata.ReservedBytes != 0 || j.GitMetadata.ChargedBytes != 57 {
		t.Fatalf("settlement: %+v", j.GitMetadata)
	}
	usage, _ := s.QuotaUsageToday(ctx, "owner")
	if usage["upload_bytes"] != 57 || usage["upload"] != 1 {
		t.Fatalf("failed actual consumption refunded: %+v", usage)
	}
}

func TestGitRunningJobCannotBeCancelledByQueuedAPI(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, job := gitFixture(t, s)
	ctx := context.Background()
	if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "cancelled"); !errors.Is(err, ErrConflict) {
		t.Fatalf("running cancel: %v", err)
	}
	sync, _ := gs.GitRepositorySyncByID(ctx, repo.ID)
	if sync.ActiveJobID != job.ID {
		t.Fatal("running pointer cleared")
	}
}

func TestGitSnapshotStatisticsUseActualModelCoverage(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "stats", "rev", map[string]int64{"blob": 57})
	if err := s.PutBlob(ctx, domain.Blob{Name: "blob", Path: "a.go", Content: "package a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutChunks(ctx, "blob", []domain.Chunk{{ID: "c1", BlobName: "blob", ContentHash: "hash1"}, {ID: "c2", BlobName: "blob", ContentHash: "hash2"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.PutEmbeddings(ctx, []domain.ChunkEmbedding{{ChunkID: "c1", ContentHash: "hash1", ModelID: "model", Vector: []float32{1}}}); err != nil {
		t.Fatal(err)
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{RepositoryID: repo.ID, Path: "a.go", BlobName: "blob"}}); err != nil {
		t.Fatal(err)
	}
	// A newly selected model can have no cached row yet. Its coverage must
	// become visible after the background statistics refresh.
	deadline := time.Now().Add(5 * time.Second)
	for {
		stats, err := gs.GitSnapshotStats(ctx, "stats", "model")
		if err != nil {
			t.Fatal(err)
		}
		if stats.FileCount == 1 && stats.ChunkCount == 2 && stats.EmbeddedCount == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("coverage: %+v", stats)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGitPendingBlobSharedWithACEIsReservedAndChargedOnce(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{"shared": 57})
	if n, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"shared": 57}, domain.QuotaSettings{StorageLimitMB: 1}); err != nil || n != 0 {
		t.Fatalf("pending content counted twice: %d %v", n, err)
	}
	if err := s.PutBlob(ctx, domain.Blob{Name: "shared", Path: "a.go", Content: "package a"}); err != nil {
		t.Fatal(err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "failed"); err != nil {
		t.Fatal(err)
	}
	usage, _ := s.QuotaUsageToday(ctx, "owner")
	if usage["upload_bytes"] != 57 {
		t.Fatalf("shared pending charge: %+v", usage)
	}
}

func TestGitPublishRechecksLoweredStorageLimit(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := gs.PrepareGitSnapshot(ctx, job.ID, domain.Snapshot{ID: "candidate", RepositoryID: job.RepositoryID, SourceRevision: "rev", IndexProfile: "v1", BlobNames: []string{"large"}}, map[string]int64{"large": 1500000}, domain.QuotaSettings{StorageLimitMB: 3}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutBlob(ctx, domain.Blob{Name: "large", Path: "large.go", Content: string(make([]byte, 1100000))}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSettings(ctx, map[string]string{"quota_storage_mb": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "large.go", BlobName: "large"}}); !errors.Is(err, ErrStorageLimit) {
		t.Fatalf("lowered capacity ignored: %v", err)
	}
}

func TestGitAndMCPHeldBlobsAreDeduplicatedPerOwner(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	if err := s.PutBlob(ctx, domain.Blob{Name: "shared", Path: "a.go", Content: "package a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSnapshot(ctx, domain.Snapshot{ID: "legacy", BlobNames: []string{"shared"}, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "mcp", SnapshotID: "legacy"}); err != nil {
		t.Fatal(err)
	}
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{"shared": 57})
	j, _ := s.JobByID(ctx, job.ID)
	if j.GitMetadata.ReservedBytes != 0 || len(j.GitMetadata.IngestSizes) != 0 {
		t.Fatalf("same owner dedup: %+v", j.GitMetadata)
	}
	total, err := s.UserStorageBytes(ctx, "owner")
	if err != nil || total != 57 {
		t.Fatalf("logical storage union: %d %v", total, err)
	}
	held, err := s.UserHeldBlobNames(ctx, "other", []string{"shared"})
	if err != nil || held["shared"] {
		t.Fatalf("global physical storage granted owner holding: %+v %v", held, err)
	}
	bytes, err := gs.ReserveACEUpload(ctx, "other", map[string]int64{"shared": 57}, domain.QuotaSettings{StorageLimitMB: 1})
	if err != nil || bytes != 57 {
		t.Fatalf("cross-owner dedup free: %d %v", bytes, err)
	}
}

func TestGitDisabledOwnerCannotClaimOrPublish(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	u, _ := s.UserByID(ctx, "owner")
	u.Disabled = true
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ClaimGitJob(ctx, job.ID); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled claim: %v", err)
	}
	u.Disabled = false
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{})
	u.Disabled = true
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, nil); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled publish: %v", err)
	}
	if err := gs.FinishGitJob(ctx, job.ID, "account_disabled"); err != nil {
		t.Fatal(err)
	}
}

func TestGitClaimSerializesOneRunningJobPerOwner(t *testing.T) {
	s := gitTestStore(t)
	gs, _, first := gitFixture(t, s)
	ctx := context.Background()
	_, second, _, err := gs.ImportGitRepository(ctx, "source", "owner", "second", "second", 0)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, id := range []string{first.ID, second.ID} {
		go func(id string) { <-start; _, err := gs.ClaimGitJob(ctx, id); done <- err }(id)
	}
	close(start)
	success, rejected := 0, 0
	for i := 0; i < 2; i++ {
		err := <-done
		if err == nil {
			success++
		} else if errors.Is(err, ErrConflict) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || rejected != 1 {
		t.Fatalf("owner concurrency: success=%d rejected=%d", success, rejected)
	}
}

func TestGitLegacyRepositoryUpdateCannotOverwritePublication(t *testing.T) {
	s := gitTestStore(t)
	gs, repo, job := gitFixture(t, s)
	ctx := context.Background()
	stale := repo
	prepareGit(t, s, gs, job, "published", "rev", map[string]int64{})
	if err := gs.PublishGitSnapshot(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}
	stale.Name = "stale callback"
	if err := s.UpdateRepository(ctx, stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("legacy whole-row managed update: %v", err)
	}
	current, _ := s.RepositoryByID(ctx, repo.ID)
	if current.SnapshotID != "published" {
		t.Fatal("legacy callback reverted publication")
	}
}

func TestGitACEAdminAdmissionKeepsPersonalQuotaExemption(t *testing.T) {
	s := gitTestStore(t)
	gs, _, _ := gitFixture(t, s)
	ctx := context.Background()
	u, _ := s.UserByID(ctx, "owner")
	u.Role = domain.RoleAdmin
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if n, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"large": 2000000}, domain.QuotaSettings{StorageLimitMB: 1, DailyUpload: 1}); err != nil || n != 2000000 {
		t.Fatalf("admin limited: %d %v", n, err)
	}
	usage, err := s.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload"] != 0 || usage["upload_bytes"] != 0 {
		t.Fatalf("admin personal quota changed: %+v %v", usage, err)
	}
	u.Disabled = true
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ReserveACEUpload(ctx, "owner", nil, domain.QuotaSettings{}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled admin admission: %v", err)
	}
}

func TestGitDisabledOwnerCannotResolvePublishedSnapshot(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "published", "rev", map[string]int64{})
	if err := gs.PublishGitSnapshot(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}
	u, _ := s.UserByID(ctx, "owner")
	u.Disabled = true
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ResolveGitSnapshot(ctx, "owner", "published"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled owner snapshot readable: %v", err)
	}
	if _, err := s.SnapshotByID(ctx, "published"); err != nil {
		t.Fatalf("metadata lookup blocked: %v", err)
	}
}

func TestGitScopedBlobWriteRejectsAfterJobSettlement(t *testing.T) {
	s := gitTestStore(t)
	gs, _, job := gitFixture(t, s)
	ctx := context.Background()
	prepareGit(t, s, gs, job, "candidate", "rev", map[string]int64{"late": 57})
	if err := gs.FinishGitJob(ctx, job.ID, "failed"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutBlob(WithGitJob(ctx, job.ID), domain.Blob{Name: "late", Path: "a.go", Content: "package a"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("late write admitted after settlement: %v", err)
	}
	exists, err := s.ExistingBlobNames(ctx, []string{"late"})
	if err != nil || exists["late"] {
		t.Fatalf("late write reached disk: %+v %v", exists, err)
	}
}
