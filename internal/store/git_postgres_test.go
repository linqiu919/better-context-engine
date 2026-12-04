package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Each test gets a private schema; BCE_TEST_POSTGRES_URL must name a disposable
// pgvector-enabled database. No production database or external Git is used.
func postgresGitFixture(t *testing.T) *Postgres {
	t.Helper()
	url := os.Getenv("BCE_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("BCE_TEST_POSTGRES_URL is not set")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schemaName := "git_test_" + strings.TrimPrefix(gitID(""), "_")
	if _, err = admin.ExecContext(ctx, `CREATE SCHEMA `+schemaName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.ExecContext(ctx, `DROP SCHEMA `+schemaName+` CASCADE`) })
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	db, err := sql.Open("pgx", url+sep+"search_path="+schemaName+",public")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key := sha256.Sum256([]byte("git-test-encryption-secret"))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	p := &Postgres{db: db, bgDB: db, aead: aead, statsPending: map[statsKey]struct{}{}}
	if err = p.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = p.migrate(ctx); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	return p
}

func TestPostgresGitSnapshotStatsReadsCacheWithoutWriting(t *testing.T) {
	for _, complete := range []bool{true, false} {
		name := "fresh_incomplete"
		if complete {
			name = "old_complete"
		}
		t.Run(name, func(t *testing.T) {
			p := postgresGitFixture(t)
			gs, repo, job := gitFixture(t, p)
			ctx := context.Background()
			prepareGit(t, p, gs, job, "cached", "rev", map[string]int64{"blob": 57})
			if err := p.PutBlob(ctx, domain.Blob{Name: "blob", Path: "a.go", Content: "package a"}); err != nil {
				t.Fatal(err)
			}
			chunks := 0
			if !complete {
				chunks = 1
				if err := p.PutChunks(ctx, "blob", []domain.Chunk{{ID: "c1", BlobName: "blob"}}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "a.go", BlobName: "blob"}}); err != nil {
				t.Fatal(err)
			}
			if complete {
				if _, err := p.db.ExecContext(ctx, `UPDATE snapshot_stats SET updated_at='2000-01-01' WHERE snapshot_id='cached'`); err != nil {
					t.Fatal(err)
				}
			}
			tx, err := p.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, `SELECT 1 FROM snapshot_stats WHERE snapshot_id='cached' FOR UPDATE`); err != nil {
				t.Fatal(err)
			}
			readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			stats, err := p.GitSnapshotStats(readCtx, "cached", repo.EmbeddingModel)
			if err != nil {
				t.Fatalf("cached stats must remain readable while writes are blocked: %v", err)
			}
			if stats.FileCount != 1 || stats.ChunkCount != chunks || stats.EmbeddedCount != 0 || stats.StorageBytes != 57 {
				t.Fatalf("cached stats: %+v", stats)
			}
			p.statsMu.Lock()
			refreshing := p.statsRunning || len(p.statsPending) > 0
			p.statsMu.Unlock()
			if refreshing {
				t.Fatal("a cache hit must not schedule another aggregate")
			}
		})
	}
}

func TestPostgresGitSnapshotStatsRefreshesInBackground(t *testing.T) {
	for _, missing := range []bool{true, false} {
		name := "stale_incomplete"
		if missing {
			name = "missing_model"
		}
		t.Run(name, func(t *testing.T) {
			p := postgresGitFixture(t)
			gs, _, job := gitFixture(t, p)
			ctx := context.Background()
			prepareGit(t, p, gs, job, "refresh", "rev", map[string]int64{"blob": 57})
			if err := p.PutBlob(ctx, domain.Blob{Name: "blob", Path: "a.go", Content: "package a"}); err != nil {
				t.Fatal(err)
			}
			if err := p.PutChunks(ctx, "blob", []domain.Chunk{{ID: "c1", BlobName: "blob", ContentHash: "h1"}, {ID: "c2", BlobName: "blob", ContentHash: "h2"}}, nil); err != nil {
				t.Fatal(err)
			}
			if err := p.PutEmbeddings(ctx, []domain.ChunkEmbedding{{ChunkID: "c1", ContentHash: "h1", ModelID: "model", Vector: []float32{1}}}); err != nil {
				t.Fatal(err)
			}
			if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "a.go", BlobName: "blob"}}); err != nil {
				t.Fatal(err)
			}
			if !missing {
				if err := p.refreshSnapshotStats(ctx, "refresh", "model"); err != nil {
					t.Fatal(err)
				}
				if _, err := p.db.ExecContext(ctx, `UPDATE snapshot_stats SET updated_at='2000-01-01' WHERE snapshot_id='refresh' AND model_id='model'`); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.PutEmbeddings(ctx, []domain.ChunkEmbedding{{ChunkID: "c2", ContentHash: "h2", ModelID: "model", Vector: []float32{1}}}); err != nil {
				t.Fatal(err)
			}
			tx, err := p.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			// Block the aggregate's write while allowing the request's cache read.
			if _, err := tx.ExecContext(ctx, `LOCK TABLE snapshot_stats IN SHARE MODE`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					p.statsMu.Lock()
					running := p.statsRunning
					p.statsMu.Unlock()
					if !running {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Error("snapshot statistics worker did not finish")
			})
			readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			stats, err := p.GitSnapshotStats(readCtx, "refresh", "model")
			if err != nil {
				t.Fatalf("statistics refresh blocked the cache read: %v", err)
			}
			want := domain.GitSnapshotStats{}
			if !missing {
				want = domain.GitSnapshotStats{FileCount: 1, ChunkCount: 2, EmbeddedCount: 1, StorageBytes: 57}
			}
			if stats != want {
				t.Fatalf("provisional stats: got %+v, want %+v", stats, want)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				var files, chunks, embedded int
				var complete bool
				err := p.db.QueryRowContext(ctx, `SELECT files,chunks,embedded,complete FROM snapshot_stats WHERE snapshot_id='refresh' AND model_id='model'`).Scan(&files, &chunks, &embedded, &complete)
				if err == nil && files == 1 && chunks == 2 && embedded == 2 && complete {
					break
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(err)
				}
				if time.Now().After(deadline) {
					t.Fatalf("background refresh did not update model coverage: files=%d chunks=%d embedded=%d complete=%v err=%v", files, chunks, embedded, complete, err)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestPostgresGitTransactionsAndEncryption(t *testing.T) {
	p := postgresGitFixture(t)
	gs, repo, job := gitFixture(t, p)
	ctx := context.Background()
	var cipher string
	if err := p.db.QueryRow(`SELECT credential_cipher FROM git_sources WHERE id='source'`).Scan(&cipher); err != nil || cipher == "secret" {
		t.Fatalf("plaintext Git credential: %q %v", cipher, err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, j, exists, err := gs.ImportGitRepository(ctx, "source", "owner", "main", "ignored", 0)
			if err != nil || !exists || r.ID != repo.ID || j.ID != job.ID {
				t.Errorf("concurrent import: %v %+v %+v %v", err, r, j, exists)
			}
		}()
	}
	wg.Wait()
	prepareGit(t, p, gs, job, "candidate", "rev1", map[string]int64{"blob": 57})
	if err := p.PutBlob(ctx, domain.Blob{Name: "blob", Path: "a.go", Content: "package a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ResolveGitSnapshot(ctx, "owner", "candidate"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("candidate readable: %v", err)
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "a.go", BlobName: "blob"}, {Path: "duplicate.go", BlobName: "blob"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("partial manifest accepted: %v", err)
	}
	r, _ := p.RepositoryByID(ctx, repo.ID)
	if r.SnapshotID != "" {
		t.Fatal("failed transaction changed published pointer")
	}
	if err := gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{Path: "a.go", BlobName: "blob"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ResolveGitSnapshot(ctx, "other", "candidate"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign snapshot: %v", err)
	}
	if err := gs.DeleteGitRepository(ctx, repo.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.ResolveGitSnapshot(ctx, "owner", "candidate"); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted authorization survived")
	}
	if _, err := p.SnapshotByID(ctx, "candidate"); err != nil {
		t.Fatal("query grace snapshot deleted")
	}
}

func TestPostgresGitAndACEConcurrentAdmission(t *testing.T) {
	p := postgresGitFixture(t)
	gs, _, job := gitFixture(t, p)
	ctx := context.Background()
	if _, err := gs.ClaimGitJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	limits := domain.QuotaSettings{StorageLimitMB: 1, DailyUpload: 10}
	start := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		<-start
		errs <- gs.PrepareGitSnapshot(ctx, job.ID, domain.Snapshot{ID: "candidate", RepositoryID: job.RepositoryID, SourceRevision: "rev", IndexProfile: "v1", BlobNames: []string{"git"}}, map[string]int64{"git": 700000}, limits)
	}()
	go func() {
		<-start
		_, err := gs.ReserveACEUpload(ctx, "owner", map[string]int64{"ace": 700000}, limits)
		errs <- err
	}()
	close(start)
	success, rejected := 0, 0
	for i := 0; i < 2; i++ {
		err := <-errs
		if err == nil {
			success++
		} else if errors.Is(err, ErrStorageLimit) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || rejected != 1 {
		t.Fatalf("admission success=%d rejected=%d", success, rejected)
	}
}

func TestPostgresACEUploadReservationGC(t *testing.T) {
	p := postgresGitFixture(t)
	gs, _, _ := gitFixture(t, p)
	ctx := context.Background()
	assertBlobExists := func(want bool) {
		t.Helper()
		held, err := p.ExistingBlobNames(ctx, []string{"shared"})
		if err != nil || held["shared"] != want {
			t.Fatalf("shared blob exists=%v want=%v err=%v", held["shared"], want, err)
		}
	}
	// A fresh logical reference must protect even old, globally deduplicated
	// content while archival has not yet established a snapshot reference.
	if err := p.PutBlob(ctx, domain.Blob{Name: "shared", Path: "a.go", Content: "package a", CreatedAt: time.Now().Add(-72 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"owner", "other"} {
		if n, err := gs.ReserveACEUpload(ctx, owner, map[string]int64{"shared": 57, "missing": 60}, domain.QuotaSettings{}); err != nil || n != 117 {
			t.Fatalf("reserve %s: %d %v", owner, n, err)
		}
	}
	if _, err := p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	assertBlobExists(true)
	ageACEUploadReservations(t, p, "owner", "")
	if _, err := p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	assertBlobExists(true)
	usage, err := p.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload_bytes"] != 57 || usage["upload"] != 1 {
		t.Fatalf("failed archive settlement: %+v %v", usage, err)
	}
	ageACEUploadReservations(t, p, "other", "")
	if _, err := p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	assertBlobExists(false)
	var count int
	if err := p.db.QueryRow(`SELECT count(*) FROM ace_upload_reservations`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("reservation metadata leaked: %d %v", count, err)
	}
	if _, err := p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	usage, err = p.QuotaUsageToday(ctx, "other")
	if err != nil || usage["upload_bytes"] != 57 || usage["upload"] != 1 {
		t.Fatalf("cleanup refunded actual consumption: %+v %v", usage, err)
	}
}

func TestPostgresReferenceMutationsRespectCollectorLock(t *testing.T) {
	p := postgresGitFixture(t)
	_, repo, _ := gitFixture(t, p)
	ctx := context.Background()
	actions := map[string]func(context.Context) error{
		"snapshot": func(ctx context.Context) error {
			return p.CreateSnapshot(ctx, domain.Snapshot{ID: "legacy", CreatedAt: time.Now()})
		},
		"project": func(ctx context.Context) error {
			return p.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "legacy", SnapshotID: "legacy"})
		},
		"checkpoint": func(ctx context.Context) error { return p.SetUserCheckpoint(ctx, "owner", "legacy") },
		"files":      func(ctx context.Context) error { return p.ReplaceRepositoryFiles(ctx, repo.ID, nil, nil) },
	}
	for name, action := range actions {
		t.Run(name, func(t *testing.T) {
			tx, err := p.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err = lockReferenceGraph(ctx, tx, true); err != nil {
				t.Fatal(err)
			}
			limited, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
			defer cancel()
			if err = action(limited); err == nil {
				t.Fatal("reference mutation bypassed exclusive GC lock")
			}
		})
	}
}

func TestPostgresGitRetirementAndDeletionGraceGC(t *testing.T) {
	p := postgresGitFixture(t)
	gs, repo, job := gitFixture(t, p)
	ctx := context.Background()
	prepareGit(t, p, gs, job, "old", "rev", map[string]int64{})
	if err := gs.PublishGitSnapshot(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := gs.DeleteGitRepository(ctx, repo.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SnapshotByID(ctx, "old"); err != nil {
		t.Fatalf("deleted snapshot lost before query grace: %v", err)
	}
	if _, err := p.db.Exec(`UPDATE snapshots SET retired_at=now()-interval '11 minutes' WHERE id='old'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SnapshotByID(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted snapshot leaked after query grace: %v", err)
	}
}

func TestPostgresGitCASFailureAndQuotaDaySettlement(t *testing.T) {
	p := postgresGitFixture(t)
	gs, repo, job := gitFixture(t, p)
	ctx := context.Background()
	prepareGit(t, p, gs, job, "candidate", "rev1", map[string]int64{"written": 57, "missing": 60})
	if err := p.PutBlob(ctx, domain.Blob{Name: "written", Path: "a.go", Content: "package a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// Model a reservation from yesterday without changing the server clock.
	day := QuotaDay(time.Now()).AddDate(0, 0, -1).Format("2006-01-02")
	if _, err := p.db.Exec(`UPDATE user_quota_usage SET day=$1::date WHERE user_id='owner'`, day); err != nil {
		t.Fatal(err)
	}
	if _, err := p.db.Exec(`UPDATE index_jobs SET git_metadata=jsonb_set(git_metadata,'{quota_day}',to_jsonb($1::text)) WHERE id=$2`, day, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := p.AddQuotaUsage(ctx, "owner", "upload_bytes", 200); err != nil {
		t.Fatal(err)
	}
	src, err := gs.GitSourceByID(ctx, "source")
	if err != nil {
		t.Fatal(err)
	}
	src.CredentialToken = "new"
	if err = gs.SaveGitSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err = gs.PublishGitSnapshot(ctx, job.ID, []domain.RepositoryFile{{BlobName: "written", Path: "a.go"}, {BlobName: "missing", Path: "b.go"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale publish accepted: %v", err)
	}
	if err = gs.FinishGitJob(ctx, job.ID, "git_config_changed"); err != nil {
		t.Fatal(err)
	}
	usage, err := p.QuotaUsageToday(ctx, "owner")
	if err != nil || usage["upload_bytes"] != 200 {
		t.Fatalf("yesterday reservation refunded today: %v %+v", err, usage)
	}
	var old int64
	if err = p.db.QueryRow(`SELECT used FROM user_quota_usage WHERE user_id='owner' AND kind='upload_bytes' AND day=$1::date`, day).Scan(&old); err != nil || old != 57 {
		t.Fatalf("past actual consumption: %d %v", old, err)
	}
	j, _ := p.JobByID(ctx, job.ID)
	if !j.GitMetadata.QuotaSettled || j.GitMetadata.ChargedBytes != 57 {
		t.Fatalf("failed candidate not settled: %+v", j.GitMetadata)
	}
	r, _ := p.RepositoryByID(ctx, repo.ID)
	if r.SnapshotID != "" {
		t.Fatal("stale publication changed pointer")
	}
}

func TestPostgresGitSupersededSnapshotRetentionStartsAtRetirement(t *testing.T) {
	p := postgresGitFixture(t)
	gs, repo, job := gitFixture(t, p)
	ctx := context.Background()
	prepareGit(t, p, gs, job, "old", "rev1", map[string]int64{})
	if err := gs.PublishGitSnapshot(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.db.Exec(`UPDATE snapshots SET created_at=now()-interval '60 days' WHERE id='old'`); err != nil {
		t.Fatal(err)
	}
	next, err := gs.EnqueueGitSync(ctx, repo.ID, "owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	prepareGit(t, p, gs, next, "current", "rev2", map[string]int64{})
	if err = gs.PublishGitSnapshot(ctx, next.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = gs.ResolveGitSnapshot(ctx, "owner", "old"); err != nil {
		t.Fatalf("creation time shortened retirement: %v", err)
	}
	if _, err = p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = p.SnapshotByID(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	if _, err = p.db.Exec(`UPDATE snapshots SET retired_at=now()-interval '24 hours 5 minutes' WHERE id='old'`); err != nil {
		t.Fatal(err)
	}
	if _, err = gs.ResolveGitSnapshot(ctx, "owner", "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired snapshot authorized: %v", err)
	}
	if _, err = p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = p.SnapshotByID(ctx, "old"); err != nil {
		t.Fatalf("query grace missing: %v", err)
	}
	if _, err = p.db.Exec(`UPDATE snapshots SET retired_at=now()-interval '24 hours 11 minutes' WHERE id='old'`); err != nil {
		t.Fatal(err)
	}
	if _, err = p.CollectOrphans(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = p.SnapshotByID(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired snapshot leaked: %v", err)
	}
}

func TestPostgresGitDeleteAndPublishRaceCannotResurrect(t *testing.T) {
	p := postgresGitFixture(t)
	gs, repo, job := gitFixture(t, p)
	ctx := context.Background()
	prepareGit(t, p, gs, job, "candidate", "rev", map[string]int64{})
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() { <-start; done <- gs.PublishGitSnapshot(ctx, job.ID, nil) }()
	go func() { <-start; done <- gs.DeleteGitRepository(ctx, repo.ID, "owner") }()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if _, err := p.RepositoryByID(ctx, repo.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repository resurrected: %v", err)
	}
	if _, err := gs.ResolveGitSnapshot(ctx, "owner", "candidate"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted snapshot authorized: %v", err)
	}
}

func TestPostgresGitContract(t *testing.T) {
	if os.Getenv("BCE_TEST_POSTGRES_URL") == "" {
		t.Skip("BCE_TEST_POSTGRES_URL is not set")
	}
	t.Setenv("BCE_TEST_STORE", "postgres")
	tests := map[string]func(*testing.T){
		"ace_pending_capacity":   TestACEPendingUploadCapacity,
		"ace_request_limit":      TestACEUploadDailyLimitAppliesToEveryRequest,
		"ace_reservation_dedup":  TestACEPendingUploadDeduplicatesUntilArchive,
		"ace_reservation_expiry": TestACEUploadFailedArchiveExpirySettlesOriginalDay,
		"ace_git_borrow":         TestACEUploadBorrowsGitReservationUntilSettlement,
		"ace_purge_reference":    TestACEPendingReferenceSurvivesOtherOwnerPurge,
		"ace_late_archive":       TestACEArchiveAfterReservationExpiryRechecksCapacity,
		"idempotency":            TestGitImportAndEnqueueAreIdempotent,
		"credentials":            TestGitCredentialsCASAndContentVersions,
		"token_only_credentials": TestGitTokenOnlyAndMultilineCredentials,
		"publication":            TestGitPublicationIsAtomicAndRetainsOldSnapshot,
		"credential_cas":         TestGitCredentialChangeRejectsPublishAndUnchanged,
		"admission":              TestGitAndACEAdmissionShareOwnerCapacity,
		"failed_charge":          TestGitFailedCandidateChargesOnlyMaterializedBytes,
		"cancel":                 TestGitRunningJobCannotBeCancelledByQueuedAPI,
		"coverage":               TestGitSnapshotStatisticsUseActualModelCoverage,
		"pending_blob":           TestGitPendingBlobSharedWithACEIsReservedAndChargedOnce,
		"lowered_limit":          TestGitPublishRechecksLoweredStorageLimit,
		"owner_union":            TestGitAndMCPHeldBlobsAreDeduplicatedPerOwner,
		"disabled":               TestGitDisabledOwnerCannotClaimOrPublish,
		"claim":                  TestGitClaimSerializesOneRunningJobPerOwner,
		"legacy_update":          TestGitLegacyRepositoryUpdateCannotOverwritePublication,
		"admin_admission":        TestGitACEAdminAdmissionKeepsPersonalQuotaExemption,
		"disabled_read":          TestGitDisabledOwnerCannotResolvePublishedSnapshot,
		"late_blob":              TestGitScopedBlobWriteRejectsAfterJobSettlement,
	}
	for name, fn := range tests {
		t.Run(name, fn)
	}
}
