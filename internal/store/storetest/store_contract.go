package storetest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// RunStoreContract verifies non-vector store.Store operations (and optional
// store.OrphanCollector) against any store backend.
func RunStoreContract(t *testing.T, newStore Factory) {
	t.Helper()

	t.Run("UsersAndSessions", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		u1 := domain.User{
			ID:                  "u1",
			Username:            "alice",
			Role:                domain.RoleAdmin,
			PasswordHash:        "pw1",
			BCETokenHash:        "tokhash1",
			BCEToken:            "bcep_plain1",
			Email:               "alice@example.com",
			LinuxDoID:           101,
			LinuxDoUsername:     "alice_ld",
			TrustLevel:          2,
			MaxOutputTokens:     4000,
			AutoPurgeDays:       30,
			QuotaStorageMB:      512,
			QuotaDailyRetrieval: 100,
			QuotaDailyEnhance:   50,
			QuotaDailyUpload:    20,
			RPMRetrieval:        60,
			RPMUpload:           10,
			RPMEnhance:          15,
			CreatedAt:           now.Add(-time.Minute),
			LastActiveAt:        now.Add(-time.Minute),
		}
		if err := st.CreateUser(ctx, u1); err != nil {
			t.Fatalf("CreateUser(u1): %v", err)
		}
		if err := st.CreateUser(ctx, domain.User{ID: "u_dup", Username: "alice", Role: domain.RoleUser, CreatedAt: now, LastActiveAt: now}); err == nil {
			t.Fatal("expected error for duplicate username")
		}
		if err := st.CreateUser(ctx, domain.User{ID: "u_dup2", Username: "bob2", Email: "alice@example.com", Role: domain.RoleUser, CreatedAt: now, LastActiveAt: now}); err == nil {
			t.Fatal("expected error for duplicate email")
		}
		if err := st.CreateUser(ctx, domain.User{ID: "u_dup3", Username: "bob3", LinuxDoID: 101, Role: domain.RoleUser, CreatedAt: now, LastActiveAt: now}); err == nil {
			t.Fatal("expected error for duplicate LinuxDoID")
		}
		if err := st.CreateUser(ctx, domain.User{ID: "u_dup4", Username: "bob4", BCETokenHash: "tokhash1", Role: domain.RoleUser, CreatedAt: now, LastActiveAt: now}); err == nil {
			t.Fatal("expected error for duplicate BCETokenHash")
		}

		// Empty / zero lookup keys never match.
		if _, err := st.UserByEmail(ctx, ""); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("UserByEmail empty: %v", err)
		}
		if _, err := st.UserByBCETokenHash(ctx, ""); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("UserByBCETokenHash empty: %v", err)
		}
		if _, err := st.UserByLinuxDoID(ctx, 0); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("UserByLinuxDoID 0: %v", err)
		}

		got, err := st.UserByID(ctx, "u1")
		if err != nil {
			t.Fatalf("UserByID: %v", err)
		}
		if got.BCEToken != "bcep_plain1" || got.QuotaStorageMB != 512 || got.RPMEnhance != 15 || !got.CreatedAt.Equal(u1.CreatedAt) {
			t.Fatalf("unexpected user fields: %+v", got)
		}
		if byName, err := st.UserByUsername(ctx, "alice"); err != nil || byName.ID != "u1" {
			t.Fatalf("UserByUsername: %+v err=%v", byName, err)
		}
		if byTok, err := st.UserByBCETokenHash(ctx, "tokhash1"); err != nil || byTok.ID != "u1" {
			t.Fatalf("UserByBCETokenHash: %+v err=%v", byTok, err)
		}
		if byEmail, err := st.UserByEmail(ctx, "alice@example.com"); err != nil || byEmail.ID != "u1" {
			t.Fatalf("UserByEmail: %+v err=%v", byEmail, err)
		}
		if byLD, err := st.UserByLinuxDoID(ctx, 101); err != nil || byLD.ID != "u1" {
			t.Fatalf("UserByLinuxDoID: %+v err=%v", byLD, err)
		}

		u1.QuotaDailyRetrieval = 250
		if err := st.UpdateUser(ctx, u1); err != nil {
			t.Fatalf("UpdateUser: %v", err)
		}
		if updated, err := st.UserByID(ctx, "u1"); err != nil || updated.QuotaDailyRetrieval != 250 {
			t.Fatalf("UpdateUser not persisted: %+v err=%v", updated, err)
		}
		if err := st.UpdateUser(ctx, domain.User{ID: "missing"}); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("UpdateUser missing: %v", err)
		}

		mustCreateUser(t, st, "u2", "bob", domain.RoleUser, now)
		users, err := st.ListUsers(ctx)
		if err != nil || len(users) != 2 || users[0].ID != "u1" || users[1].ID != "u2" {
			t.Fatalf("ListUsers order: %+v err=%v", users, err)
		}

		// Sessions.
		sLive := domain.Session{TokenHash: "sh_live", CSRFToken: "c1", UserID: "u1", ExpiresAt: now.Add(time.Hour)}
		sExp := domain.Session{TokenHash: "sh_exp", CSRFToken: "c2", UserID: "u1", ExpiresAt: now.Add(-time.Hour)}
		sOther := domain.Session{TokenHash: "sh_other", CSRFToken: "c3", UserID: "u2", ExpiresAt: now.Add(time.Hour)}
		for _, s := range []domain.Session{sLive, sExp, sOther} {
			if err := st.CreateSession(ctx, s); err != nil {
				t.Fatalf("CreateSession(%s): %v", s.TokenHash, err)
			}
		}
		if _, err := st.SessionByTokenHash(ctx, "sh_live"); err != nil {
			t.Fatalf("SessionByTokenHash live: %v", err)
		}
		if _, err := st.SessionByTokenHash(ctx, "sh_exp"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("SessionByTokenHash expired: %v", err)
		}
		if err := st.DeleteExpiredSessions(ctx); err != nil {
			t.Fatalf("DeleteExpiredSessions: %v", err)
		}
		if err := st.DeleteSession(ctx, "sh_live"); err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
		if _, err := st.SessionByTokenHash(ctx, "sh_live"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("SessionByTokenHash after delete: %v", err)
		}
		if err := st.DeleteUserSessions(ctx, "u2"); err != nil {
			t.Fatalf("DeleteUserSessions: %v", err)
		}
		if _, err := st.SessionByTokenHash(ctx, "sh_other"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("SessionByTokenHash after DeleteUserSessions: %v", err)
		}
	})

	t.Run("RepositoriesAndFiles", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		mustCreateUser(t, st, "u2", "bob", domain.RoleUser, now)

		r1 := domain.Repository{ID: "r1", OwnerID: "u1", Name: "alpha", RootPath: "/a", Branch: "main", Status: domain.RepositoryIndexing, CreatedAt: now, UpdatedAt: now.Add(-time.Minute), LastSyncedAt: now}
		r2 := domain.Repository{ID: "r2", OwnerID: "u2", Name: "beta", RootPath: "/b", Branch: "main", Status: domain.RepositoryHealthy, Paused: true, CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}
		if err := st.CreateRepository(ctx, r1); err != nil {
			t.Fatalf("CreateRepository(r1): %v", err)
		}
		if err := st.CreateRepository(ctx, r1); err == nil {
			t.Fatal("expected error for duplicate repository ID")
		}
		if err := st.CreateRepository(ctx, r2); err != nil {
			t.Fatalf("CreateRepository(r2): %v", err)
		}

		got, err := st.RepositoryByID(ctx, "r1")
		if err != nil || got.OwnerUsername != "alice" {
			t.Fatalf("RepositoryByID: %+v err=%v", got, err)
		}

		// SettleRepository transitions unpaused repos and leaves paused ones intact.
		settled1, err := st.SettleRepository(ctx, "r1", domain.RepositoryHealthy, now.Add(time.Minute))
		if err != nil || settled1.Status != domain.RepositoryHealthy {
			t.Fatalf("SettleRepository(r1): %+v err=%v", settled1, err)
		}
		r2.Status = domain.RepositoryPaused
		if err := st.UpdateRepository(ctx, r2); err != nil {
			t.Fatalf("UpdateRepository(r2): %v", err)
		}
		settled2, err := st.SettleRepository(ctx, "r2", domain.RepositoryHealthy, now.Add(time.Minute))
		if err != nil || settled2.Status != domain.RepositoryPaused {
			t.Fatalf("SettleRepository paused repo: %+v err=%v", settled2, err)
		}

		// UpdateRepositoryLatency only updates latency and updated_at.
		if err := st.UpdateRepositoryLatency(ctx, "r2", 42.5, now.Add(2*time.Minute)); err != nil {
			t.Fatalf("UpdateRepositoryLatency: %v", err)
		}
		got2, err := st.RepositoryByID(ctx, "r2")
		if err != nil || !approxEqual(got2.SearchP95MS, 42.5, 1e-5) || !got2.Paused || got2.Status != domain.RepositoryPaused {
			t.Fatalf("UpdateRepositoryLatency mutated unexpected fields: %+v err=%v", got2, err)
		}

		owned, err := st.ListRepositories(ctx, "u1", false)
		if err != nil || len(owned) != 1 || owned[0].ID != "r1" {
			t.Fatalf("ListRepositories(owner): %+v err=%v", owned, err)
		}
		all, err := st.ListRepositories(ctx, "u1", true)
		if err != nil || len(all) != 2 || all[0].ID != "r2" {
			t.Fatalf("ListRepositories(all): %+v err=%v", all, err)
		}

		// Repository files require backing blobs; populate Content matching
		// production indexer.SyncRepository so both Memory and Postgres agree.
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b_a", Path: "a.go", Content: "package a", CreatedAt: now}, nil, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b_b", Path: "b.go", Content: "package b", CreatedAt: now}, nil, nil)
		upserts := []domain.RepositoryFile{
			{RepositoryID: "r1", BlobName: "b_b", Path: "b.go", Content: "package b", ContentHash: "hb", LineCount: 1, Language: "go", UpdatedAt: now},
			{RepositoryID: "r1", BlobName: "b_a", Path: "a.go", Content: "package a", ContentHash: "ha", LineCount: 1, Language: "go", UpdatedAt: now},
		}
		if err := st.ReplaceRepositoryFiles(ctx, "r1", upserts, nil); err != nil {
			t.Fatalf("ReplaceRepositoryFiles: %v", err)
		}
		files, err := st.RepositoryFiles(ctx, "r1")
		if err != nil || len(files) != 2 || files[0].Path != "a.go" || files[0].Content != "package a" {
			t.Fatalf("RepositoryFiles: %+v err=%v", files, err)
		}
		if err := st.ReplaceRepositoryFiles(ctx, "r1", nil, []string{"a.go"}); err != nil {
			t.Fatalf("ReplaceRepositoryFiles delete: %v", err)
		}
		files, err = st.RepositoryFiles(ctx, "r1")
		if err != nil || len(files) != 1 || files[0].Path != "b.go" {
			t.Fatalf("RepositoryFiles after delete: %+v err=%v", files, err)
		}
	})

	t.Run("BlobsChunksPostingsAndMetadata", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		// Chunk IDs follow production "<blobName>:<seq>" format so cache
		// invalidation in UpdateChunkSummaries locates the owning blob.
		c1 := domain.Chunk{ID: "bl_1:0", BlobName: "bl_1", Seq: 0, Symbol: "Foo", SymbolKind: "func", StartLine: 1, EndLine: 3, Language: "go", TokenCount: 5, ContentHash: "ch_1"}
		c2 := domain.Chunk{ID: "bl_1:1", BlobName: "bl_1", Seq: 1, Symbol: "Foo", SymbolKind: "func", StartLine: 4, EndLine: 6, Language: "go", TokenCount: 3, ContentHash: "ch_2"}
		postings := []domain.ChunkPosting{
			{ChunkID: "bl_1:0", Term: "foo", TF: 2},
			{ChunkID: "bl_1:0", Term: "bar", TF: 1},
			{ChunkID: "bl_1:1", Term: "foo", TF: 1},
		}
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "bl_1", Path: "pkg/foo.go", Content: "func Foo() {}", CreatedAt: now}, []domain.Chunk{c1, c2}, postings)
		// Idempotent re-write must not replace existing chunks.
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "bl_1", Path: "pkg/foo.go", Content: "other", CreatedAt: now}, []domain.Chunk{{ID: "bl_1:99", BlobName: "bl_1"}}, nil)

		mustPutBlobWithChunks(t, st, domain.Blob{Name: "bl_2", Path: "pkg/empty.go", Content: "// empty", CreatedAt: now}, nil, nil)
		if err := st.PutChunks(ctx, "bl_2", []domain.Chunk{{ID: "bl_2:0", BlobName: "bl_2", Seq: 0, Symbol: "Empty", StartLine: 1, EndLine: 1}}, []domain.ChunkPosting{{ChunkID: "bl_2:0", Term: "empty", TF: 1}}); err != nil {
			t.Fatalf("PutChunks(bl_2): %v", err)
		}
		// PutChunks is idempotent per blob.
		if err := st.PutChunks(ctx, "bl_2", []domain.Chunk{{ID: "bl_2:99", BlobName: "bl_2"}}, nil); err != nil {
			t.Fatalf("PutChunks idempotent: %v", err)
		}

		exists, err := st.ExistingBlobNames(ctx, []string{"bl_1", "bl_2", "missing"})
		if err != nil || !exists["bl_1"] || !exists["bl_2"] || exists["missing"] {
			t.Fatalf("ExistingBlobNames: %v err=%v", exists, err)
		}
		blobs, err := st.BlobsByNames(ctx, []string{"bl_1", "missing"})
		if err != nil || len(blobs) != 1 || blobs[0].Content != "func Foo() {}" {
			t.Fatalf("BlobsByNames: %+v err=%v", blobs, err)
		}

		chunks, err := st.ChunksByBlobNames(ctx, []string{"bl_1", "bl_2"})
		if err != nil || len(chunks) != 3 {
			t.Fatalf("ChunksByBlobNames: %+v err=%v", chunks, err)
		}
		if err := st.UpdateChunkSummaries(ctx, map[string]string{"bl_1:0": "handles foo"}); err != nil {
			t.Fatalf("UpdateChunkSummaries: %v", err)
		}
		chunks, err = st.ChunksByBlobNames(ctx, []string{"bl_1", "bl_2"})
		if err != nil {
			t.Fatalf("ChunksByBlobNames after summary: %v", err)
		}
		var visible []domain.Chunk
		var gotSummary string
		for _, c := range chunks {
			if c.ID == "bl_1:0" {
				gotSummary = c.Summary
				visible = append(visible, c)
			}
		}
		if gotSummary != "handles foo" {
			t.Fatalf("expected updated summary, got %q", gotSummary)
		}

		// ChunkPostings uses chunks from ChunksByBlobNames (RID populated in Postgres).
		gotPostings, err := st.ChunkPostings(ctx, []string{"foo", "empty"}, visible)
		if err != nil {
			t.Fatalf("ChunkPostings: %v", err)
		}
		if gotPostings["foo"]["bl_1:0"] != 2 || len(gotPostings["foo"]) != 1 || len(gotPostings["empty"]) != 0 {
			t.Fatalf("unexpected postings: %v", gotPostings)
		}

		paths, err := st.BlobPaths(ctx, []string{"bl_1", "missing"})
		if err != nil || paths["bl_1"] != "pkg/foo.go" || len(paths) != 1 {
			t.Fatalf("BlobPaths: %v err=%v", paths, err)
		}
		counts, err := st.BlobChunkCounts(ctx, []string{"bl_1", "bl_2", "missing"})
		if err != nil || counts["bl_1"] != 2 || counts["bl_2"] != 1 {
			t.Fatalf("BlobChunkCounts: %v err=%v", counts, err)
		}
		syms, err := st.BlobSymbols(ctx, []string{"bl_1", "bl_2"})
		if err != nil || !slices.Equal(syms["bl_1"], []string{"Foo"}) || !slices.Equal(syms["bl_2"], []string{"Empty"}) {
			t.Fatalf("BlobSymbols: %v err=%v", syms, err)
		}
	})

	t.Run("SnapshotsCheckpointsAndBCEProjects", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()
		past := now.Add(-2 * time.Hour)

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, past)
		mustCreateUser(t, st, "u2", "bob", domain.RoleUser, past)

		mustPutBlobWithChunks(t, st, domain.Blob{Name: "p1", Path: "big.go#chunk1of2", Content: "part1", CreatedAt: past}, []domain.Chunk{
			{ID: "p1:0", BlobName: "p1", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "sph_1"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "p2", Path: "big.go#chunk2of2", Content: "part2", CreatedAt: past}, []domain.Chunk{
			{ID: "p2:0", BlobName: "p2", Seq: 0, StartLine: 1, EndLine: 2},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "shared", Path: "shared.go", Content: "shared content", CreatedAt: past}, []domain.Chunk{
			{ID: "shared:0", BlobName: "shared", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "sph_shared"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "only_a", Path: "only_a.go", Content: "only a", CreatedAt: past}, []domain.Chunk{
			{ID: "only_a:0", BlobName: "only_a", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "sph_only_a"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "repo_blob", Path: "repo.go", Content: "repo", CreatedAt: past}, nil, nil)
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "p1:0", ContentHash: "sph_1", ModelID: "m", Dims: 2, Vector: []float32{1, 0}},
			{ChunkID: "p2:0", ModelID: "m", Dims: 2, Vector: []float32{0, 1}},
		}); err != nil {
			t.Fatalf("PutEmbeddings: %v", err)
		}

		// Snapshots.
		sMain := domain.Snapshot{ID: "snap_main", BlobNames: []string{"only_a", "p1", "p2", "shared"}, CreatedAt: past}
		sHist := domain.Snapshot{ID: "snap_hist", BlobNames: []string{"only_a", "p1", "shared"}, CreatedAt: past}
		sSibling := domain.Snapshot{ID: "snap_sib", BlobNames: []string{"shared"}, CreatedAt: past}
		sManaged := domain.Snapshot{ID: "snap_mp", BlobNames: []string{"p1"}, CreatedAt: past}
		sRepo := domain.Snapshot{ID: "snap_repo", RepositoryID: "repo_x", BlobNames: []string{"only_a", "repo_blob"}, CreatedAt: past}
		for _, s := range []domain.Snapshot{sMain, sHist, sSibling, sManaged, sRepo} {
			if err := st.CreateSnapshot(ctx, s); err != nil {
				t.Fatalf("CreateSnapshot(%s): %v", s.ID, err)
			}
		}
		if ok, err := st.SnapshotExists(ctx, "snap_main"); err != nil || !ok {
			t.Fatalf("SnapshotExists(snap_main): %v err=%v", ok, err)
		}
		if ok, err := st.SnapshotExists(ctx, "missing"); err != nil || ok {
			t.Fatalf("SnapshotExists(missing): %v err=%v", ok, err)
		}
		gotSnap, err := st.SnapshotByID(ctx, "snap_main")
		if err != nil || len(gotSnap.BlobNames) != 4 {
			t.Fatalf("SnapshotByID: %+v err=%v", gotSnap, err)
		}

		// SnapshotFiles collapses pseudo-paths and counts hashed + legacy embeddings.
		sfiles, err := st.SnapshotFiles(ctx, "snap_main", "m")
		if err != nil {
			t.Fatalf("SnapshotFiles: %v", err)
		}
		var bigInfo *domain.SnapshotFileInfo
		for i := range sfiles {
			if sfiles[i].Path == "big.go" {
				bigInfo = &sfiles[i]
			}
		}
		if bigInfo == nil || bigInfo.ChunkCount != 2 || bigInfo.EmbeddedCount != 2 || bigInfo.SizeBytes <= 0 {
			t.Fatalf("unexpected SnapshotFiles big.go entry: %+v (all=%+v)", bigInfo, sfiles)
		}

		// Checkpoints & ownership.
		if err := st.SetUserCheckpoint(ctx, "u1", "snap_main"); err != nil {
			t.Fatalf("SetUserCheckpoint: %v", err)
		}
		if ck, err := st.UserCheckpoint(ctx, "u1"); err != nil || ck != "snap_main" {
			t.Fatalf("UserCheckpoint: %q err=%v", ck, err)
		}
		if owned, err := st.UserOwnsSnapshot(ctx, "u1", "snap_main"); err != nil || !owned {
			t.Fatalf("UserOwnsSnapshot(u1, snap_main): %v err=%v", owned, err)
		}
		if owned, err := st.UserOwnsSnapshot(ctx, "u2", "snap_main"); err != nil || owned {
			t.Fatalf("UserOwnsSnapshot(u2, snap_main): %v err=%v", owned, err)
		}

		// BCE projects.
		created, err := st.EnsureBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "proj", Branch: "main"})
		if err != nil || !created {
			t.Fatalf("EnsureBCEProject first: created=%v err=%v", created, err)
		}
		created, err = st.EnsureBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "proj", Branch: "main"})
		if err != nil || created {
			t.Fatalf("EnsureBCEProject second: created=%v err=%v", created, err)
		}
		if err := st.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "proj", Branch: "main", SnapshotID: "snap_main"}); err != nil {
			t.Fatalf("SaveBCEProject(main): %v", err)
		}
		if err := st.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "proj", Branch: "dev", Worktree: true, SnapshotID: "snap_sib"}); err != nil {
			t.Fatalf("SaveBCEProject(dev): %v", err)
		}
		if err := st.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "temp", Branch: "tmp", SnapshotID: "snap_sib"}); err != nil {
			t.Fatalf("SaveBCEProject(temp): %v", err)
		}
		if err := st.DeleteBCEProject(ctx, "u1", "temp", "tmp"); err != nil {
			t.Fatalf("DeleteBCEProject: %v", err)
		}
		if err := st.CreateManagedProject(ctx, domain.ManagedProject{ID: "mp_keep", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "mp", Branch: "main"}, CreatedAt: past}); err != nil {
			t.Fatalf("CreateManagedProject: %v", err)
		}
		if _, _, err := st.PublishManagedProject(ctx, "u1", "mp_keep", "snap_mp", "abc"); err != nil {
			t.Fatalf("PublishManagedProject: %v", err)
		}

		refs, err := st.BCEProjectRefs(ctx, "u1")
		if err != nil || len(refs) != 2 {
			t.Fatalf("BCEProjectRefs: %+v err=%v", refs, err)
		}

		// UserHeldBlobNames & deduplicated UserStorageBytes.
		held, err := st.UserHeldBlobNames(ctx, "u1", []string{"shared", "p1", "repo_blob", "missing"})
		if err != nil || !held["shared"] || !held["p1"] || held["repo_blob"] || held["missing"] {
			t.Fatalf("UserHeldBlobNames: %v err=%v", held, err)
		}
		totalBytes, err := st.UserStorageBytes(ctx, "u1")
		if err != nil || totalBytes <= 0 {
			t.Fatalf("UserStorageBytes: %d err=%v", totalBytes, err)
		}

		// Async snapshot_stats in Postgres: poll until stats are populated.
		var sumProjectBytes int64
		eventually(t, 5*time.Second, "BCEProject stats populated", func() bool {
			list, err := st.ListBCEProjects(ctx, "u1", "m")
			if err != nil || len(list) != 2 {
				return false
			}
			sumProjectBytes = 0
			for _, p := range list {
				if p.StorageBytes <= 0 || p.FileCount <= 0 {
					return false
				}
				sumProjectBytes += p.StorageBytes
			}
			return true
		})
		if totalBytes >= sumProjectBytes {
			// shared blob belongs to both proj/main and proj/dev, so deduped bytes < summed.
			t.Fatalf("expected deduplicated UserStorageBytes (%d) < summed project bytes (%d)", totalBytes, sumProjectBytes)
		}
		if allProjs, err := st.ListAllBCEProjects(ctx, "m"); err != nil || len(allProjs) != 2 {
			t.Fatalf("ListAllBCEProjects: %+v err=%v", allProjs, err)
		}
		eventually(t, 5*time.Second, "BCEProjectTotals populated", func() bool {
			totals, err := st.BCEProjectTotals(ctx, "m")
			return err == nil && totals["u1"].Projects == 3 && totals["u1"].StorageBytes > 0
		})

		// RenameBCEJobs + DetachBCEProject removes BCE activity job.
		if err := st.CreateJob(ctx, domain.IndexJob{ID: "jb_bce", OwnerID: "u1", Repository: "proj", Status: domain.JobCompleted, Stage: domain.StageIndex, CreatedAt: past}); err != nil {
			t.Fatalf("CreateJob: %v", err)
		}
		if err := st.RenameBCEJobs(ctx, "u1", "proj", domain.BCEProjectLabel("proj", "main")); err != nil {
			t.Fatalf("RenameBCEJobs: %v", err)
		}
		detachedSnap, err := st.DetachBCEProject(ctx, "u1", "proj", "main")
		if err != nil || detachedSnap != "snap_main" {
			t.Fatalf("DetachBCEProject: %q err=%v", detachedSnap, err)
		}
		if _, err := st.JobByID(ctx, "jb_bce"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expected detached project's job removed, got %v", err)
		}
		if _, err := st.DetachBCEProject(ctx, "u1", "proj", "main"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("DetachBCEProject twice: %v", err)
		}

		// PurgeBCESnapshot removes detached & overlapping history snapshots while
		// sparing sibling branch, managed project, and repo snapshots.
		if err := st.PurgeBCESnapshot(ctx, "u1", "snap_main"); err != nil {
			t.Fatalf("PurgeBCESnapshot: %v", err)
		}
		for _, tc := range []struct {
			id   string
			want bool
		}{
			{"snap_main", false},
			{"snap_hist", false},
			{"snap_sib", true},
			{"snap_mp", true},
			{"snap_repo", true},
		} {
			ok, err := st.SnapshotExists(ctx, tc.id)
			if err != nil {
				t.Fatalf("SnapshotExists(%s): %v", tc.id, err)
			}
			if ok != tc.want {
				t.Fatalf("SnapshotExists(%s) = %v, want %v", tc.id, ok, tc.want)
			}
		}
		if _, err := st.UserCheckpoint(ctx, "u1"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expected caller checkpoint cleared, got %v", err)
		}
		// p2 is only in purged snap_main so it must be reclaimed; shared/p1/only_a remain referenced.
		rem, err := st.ExistingBlobNames(ctx, []string{"p2", "p1", "shared", "only_a"})
		if err != nil || rem["p2"] || !rem["p1"] || !rem["shared"] || !rem["only_a"] {
			t.Fatalf("unexpected blobs remaining after purge: %v err=%v", rem, err)
		}

		// Optional OrphanCollector check (Postgres).
		if oc, ok := st.(store.OrphanCollector); ok {
			old := now.Add(-48 * time.Hour)
			mustPutBlobWithChunks(t, st, domain.Blob{Name: "orph_blob", Path: "orph.go", Content: "orph", CreatedAt: old}, []domain.Chunk{
				{ID: "orph_blob:0", BlobName: "orph_blob", Seq: 0, StartLine: 1, EndLine: 1, ContentHash: "orph_hash"},
			}, nil)
			if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
				{ChunkID: "orph_blob:0", ContentHash: "orph_hash", ModelID: "m", Dims: 2, Vector: []float32{1, 0}},
			}); err != nil {
				t.Fatalf("PutEmbeddings orphan: %v", err)
			}
			if err := st.CreateSnapshot(ctx, domain.Snapshot{ID: "snap_orph", BlobNames: []string{"orph_blob"}, CreatedAt: old}); err != nil {
				t.Fatalf("CreateSnapshot orphan: %v", err)
			}
			if err := st.RecordMetric(ctx, domain.MetricPoint{Scope: "global", Name: "old_m", Value: 1, Timestamp: now.Add(-31 * 24 * time.Hour)}); err != nil {
				t.Fatalf("RecordMetric old: %v", err)
			}
			if err := st.CreateAudit(ctx, domain.AuditEvent{ID: "aud_old", ActorID: "u1", Actor: "alice", Action: "x", TargetType: "t", TargetID: "1", Result: "ok", CreatedAt: now.Add(-181 * 24 * time.Hour)}); err != nil {
				t.Fatalf("CreateAudit old: %v", err)
			}
			counts, err := oc.CollectOrphans(ctx, 24*time.Hour)
			if err != nil {
				t.Fatalf("CollectOrphans: %v", err)
			}
			if counts.Snapshots < 1 || counts.Blobs < 1 || counts.Vectors < 1 || counts.Metrics < 1 || counts.Audits < 1 {
				t.Fatalf("expected CollectOrphans to reap all orphan types, got %+v", counts)
			}
		}
	})

	t.Run("APITokensAndManagedProjects", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		mustCreateUser(t, st, "u2", "bob", domain.RoleUser, now)

		// API tokens.
		t1 := domain.APIToken{ID: "tk1", OwnerID: "u1", Name: "ci", TokenPrefix: "bcek_1", TokenHash: "hash1", Scopes: []string{domain.ScopeSearch}, CreatedAt: now.Add(-time.Minute)}
		t2 := domain.APIToken{ID: "tk2", OwnerID: "u1", Name: "push", TokenPrefix: "bcek_2", TokenHash: "hash2", Scopes: []string{domain.ScopeIngest}, ProjectIDs: []string{"mp1"}, CreatedAt: now}
		if err := st.CreateAPIToken(ctx, t1); err != nil {
			t.Fatalf("CreateAPIToken(t1): %v", err)
		}
		if err := st.CreateAPIToken(ctx, domain.APIToken{ID: "tk_dup", OwnerID: "u1", Name: "dup", TokenHash: "hash1", Scopes: []string{domain.ScopeSearch}, CreatedAt: now}); err == nil {
			t.Fatal("expected error for duplicate API token hash")
		}
		if err := st.CreateAPIToken(ctx, t2); err != nil {
			t.Fatalf("CreateAPIToken(t2): %v", err)
		}
		toks, err := st.ListAPITokens(ctx, "u1")
		if err != nil || len(toks) != 2 || toks[0].ID != "tk2" {
			t.Fatalf("ListAPITokens: %+v err=%v", toks, err)
		}
		if err := st.TouchAPIToken(ctx, "tk1", now); err != nil {
			t.Fatalf("TouchAPIToken: %v", err)
		}
		if got, err := st.APITokenByHash(ctx, "hash1"); err != nil || got.LastUsedAt == nil {
			t.Fatalf("APITokenByHash after touch: %+v err=%v", got, err)
		}
		if err := st.RevokeAPIToken(ctx, "u2", "tk1"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("RevokeAPIToken wrong owner: %v", err)
		}
		if err := st.RevokeAPIToken(ctx, "u1", "tk1"); err != nil {
			t.Fatalf("RevokeAPIToken: %v", err)
		}
		if toks, err := st.ListAPITokens(ctx, "u1"); err != nil || len(toks) != 1 || toks[0].ID != "tk2" {
			t.Fatalf("ListAPITokens after revoke: %+v err=%v", toks, err)
		}
		if got, err := st.APITokenByHash(ctx, "hash1"); err != nil || got.RevokedAt == nil {
			t.Fatalf("APITokenByHash revoked: %+v err=%v", got, err)
		}

		// Managed projects.
		mp := domain.ManagedProject{ID: "mp1", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "svc", Branch: "main"}, CreatedAt: now}
		if err := st.CreateManagedProject(ctx, mp); err != nil {
			t.Fatalf("CreateManagedProject: %v", err)
		}
		if err := st.CreateManagedProject(ctx, domain.ManagedProject{ID: "mp_dup", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "svc", Branch: "main"}, CreatedAt: now}); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("CreateManagedProject duplicate: %v", err)
		}
		if _, err := st.ManagedProjectByID(ctx, "u2", "mp1"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("ManagedProjectByID wrong owner: %v", err)
		}
		prev, updated, err := st.PublishManagedProject(ctx, "u1", "mp1", "s1", "sha1")
		if err != nil || prev.SnapshotID != "" || updated.SnapshotID != "s1" || updated.PublishedAt == nil {
			t.Fatalf("PublishManagedProject(1): prev=%+v updated=%+v err=%v", prev, updated, err)
		}
		prev2, updated2, err := st.PublishManagedProject(ctx, "u1", "mp1", "s2", "sha2")
		if err != nil || prev2.SnapshotID != "s1" || updated2.SnapshotID != "s2" {
			t.Fatalf("PublishManagedProject(2): prev=%+v updated=%+v err=%v", prev2, updated2, err)
		}
		// Restore with wrong expectedSnapID is a no-op.
		if err := st.RestoreManagedProject(ctx, "u1", "mp1", "wrong", prev2.SnapshotID, prev2.Commit, prev2.PublishedAt); err != nil {
			t.Fatalf("RestoreManagedProject(wrong): %v", err)
		}
		cur, err := st.ManagedProjectByID(ctx, "u1", "mp1")
		if err != nil {
			t.Fatalf("ManagedProjectByID after no-op restore: %v", err)
		}
		if cur.SnapshotID != "s2" {
			t.Fatalf("expected snapshot unchanged, got %+v", cur)
		}
		if err := st.RestoreManagedProject(ctx, "u1", "mp1", "s2", prev2.SnapshotID, prev2.Commit, prev2.PublishedAt); err != nil {
			t.Fatalf("RestoreManagedProject: %v", err)
		}
		cur, err = st.ManagedProjectByID(ctx, "u1", "mp1")
		if err != nil {
			t.Fatalf("ManagedProjectByID after restore: %v", err)
		}
		if cur.SnapshotID != "s1" {
			t.Fatalf("expected snapshot restored to s1, got %+v", cur)
		}

		// Remote Git sync config and queue.
		mpGit := domain.ManagedProject{ID: "mp_git", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "git-svc", Branch: "main"}, CreatedAt: now}
		gitCfg := domain.ManagedProjectGit{
			RemoteURL:       "https://example.com/repo.git",
			AuthType:        domain.GitAuthPAT,
			Credential:      "secret-pat",
			WebhookSecret:   "secret-hook",
			SyncIntervalMin: 15,
			Status:          domain.GitSyncIdle,
		}
		if err := st.CreateManagedProjectWithGit(ctx, mpGit, gitCfg); err != nil {
			t.Fatalf("CreateManagedProjectWithGit: %v", err)
		}
		if err := st.CreateManagedProjectWithGit(ctx, domain.ManagedProject{ID: "mp_git_dup", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "git-svc", Branch: "main"}, CreatedAt: now}, gitCfg); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("CreateManagedProjectWithGit duplicate: %v", err)
		}
		gotMP, gotGit, err := st.ManagedProjectGitByID(ctx, "mp_git")
		if err != nil {
			t.Fatalf("ManagedProjectGitByID: %v", err)
		}
		if gotGit.Credential != "secret-pat" || gotGit.WebhookSecret != "secret-hook" {
			t.Fatalf("expected decrypted secrets, got %+v", gotGit)
		}
		if gotMP.Git == nil || !gotMP.Git.HasCredential || !gotMP.Git.HasWebhook || gotMP.Git.Credential != "" || gotMP.Git.WebhookSecret != "" {
			t.Fatalf("expected sanitized mp.Git, got %+v", gotMP.Git)
		}

		// Update preserving secrets, then clearing credential.
		gitCfg.RemoteURL = "https://example.com/repo2.git"
		if _, err := st.UpdateManagedProjectGit(ctx, "u1", "mp_git", "main", gitCfg, false, false); err != nil {
			t.Fatalf("UpdateManagedProjectGit(keep): %v", err)
		}
		_, g, err := st.ManagedProjectGitByID(ctx, "mp_git")
		if err != nil {
			t.Fatalf("ManagedProjectGitByID after keep update: %v", err)
		}
		if g.Credential != "secret-pat" || g.WebhookSecret != "secret-hook" || g.RemoteURL != "https://example.com/repo2.git" {
			t.Fatalf("secrets were not preserved: %+v", g)
		}
		gitCfg.Credential = ""
		if _, err := st.UpdateManagedProjectGit(ctx, "u1", "mp_git", "dev", gitCfg, true, false); err != nil {
			t.Fatalf("UpdateManagedProjectGit(clear cred): %v", err)
		}
		_, g, err = st.ManagedProjectGitByID(ctx, "mp_git")
		if err != nil {
			t.Fatalf("ManagedProjectGitByID after clear update: %v", err)
		}
		if g.Credential != "" || g.HasCredential || g.WebhookSecret != "secret-hook" {
			t.Fatalf("unexpected secret state after clear: %+v", g)
		}
		// Branch conflict with existing mp1 (svc/main) is separate; create git-svc/main to trigger conflict.
		if err := st.CreateManagedProject(ctx, domain.ManagedProject{ID: "mp_conflict", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "git-svc", Branch: "main"}, CreatedAt: now}); err != nil {
			t.Fatalf("CreateManagedProject conflict setup: %v", err)
		}
		if _, err := st.UpdateManagedProjectGit(ctx, "u1", "mp_git", "main", gitCfg, false, false); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("UpdateManagedProjectGit branch conflict: %v", err)
		}

		// Sync request / claim / finish.
		if err := st.RequestManagedGitSync(ctx, "mp_git", domain.GitTriggerManual); err != nil {
			t.Fatalf("RequestManagedGitSync: %v", err)
		}
		claimedMP, claimedGit, ok, err := st.ClaimNextManagedGitSync(ctx, time.Minute)
		if err != nil || !ok || claimedMP.ID != "mp_git" || claimedGit.SyncTrigger != domain.GitTriggerManual {
			t.Fatalf("ClaimNextManagedGitSync: ok=%v mp=%+v git=%+v err=%v", ok, claimedMP, claimedGit, err)
		}
		if _, _, ok2, err := st.ClaimNextManagedGitSync(ctx, time.Minute); err != nil || ok2 {
			t.Fatalf("expected lease to prevent double claim: ok=%v err=%v", ok2, err)
		}
		nextAt := now.Add(time.Hour)
		if err := st.FinishManagedGitSync(ctx, "mp_git", domain.GitSyncIdle, "", &nextAt); err != nil {
			t.Fatalf("FinishManagedGitSync: %v", err)
		}

		// Sync runs recorded in ascending StartedAt, returned newest first with pagination.
		for i, id := range []string{"run1", "run2", "run3"} {
			stAt := now.Add(time.Duration(i) * time.Minute)
			if err := st.RecordManagedGitSyncRun(ctx, domain.ManagedGitSyncRun{
				ID: id, ProjectID: "mp_git", Trigger: domain.GitTriggerManual, Status: domain.GitRunSuccess,
				Branch: "dev", StartedAt: stAt, FinishedAt: stAt.Add(time.Second),
			}); err != nil {
				t.Fatalf("RecordManagedGitSyncRun(%s): %v", id, err)
			}
		}
		p1, total, err := st.ListManagedGitSyncRuns(ctx, "mp_git", 1, 2)
		if err != nil || total != 3 || len(p1) != 2 || p1[0].ID != "run3" || p1[1].ID != "run2" {
			t.Fatalf("ListManagedGitSyncRuns page1: total=%d runs=%+v err=%v", total, p1, err)
		}
		p2, total2, err := st.ListManagedGitSyncRuns(ctx, "mp_git", 2, 2)
		if err != nil || total2 != 3 || len(p2) != 1 || p2[0].ID != "run1" {
			t.Fatalf("ListManagedGitSyncRuns page2: total=%d runs=%+v err=%v", total2, p2, err)
		}

		if list, err := st.ListManagedProjects(ctx, "u1", "m"); err != nil || len(list) != 3 {
			t.Fatalf("ListManagedProjects: %+v err=%v", list, err)
		}
		if all, err := st.ListAllManagedProjects(ctx, "m"); err != nil || len(all) != 3 {
			t.Fatalf("ListAllManagedProjects: %+v err=%v", all, err)
		}
		snap, err := st.DeleteManagedProject(ctx, "u1", "mp1")
		if err != nil || snap != "s1" {
			t.Fatalf("DeleteManagedProject: %q err=%v", snap, err)
		}
		if _, err := st.DeleteManagedProject(ctx, "u1", "mp1"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("DeleteManagedProject twice: %v", err)
		}
	})

	t.Run("EvalCases", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		if err := st.CreateRepository(ctx, domain.Repository{ID: "r1", OwnerID: "u1", Name: "repo", Branch: "main", Status: domain.RepositoryHealthy, CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}); err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}
		ec := domain.EvalCase{ID: "ec1", RepositoryID: "r1", Query: "how auth works", ExpectedPaths: []string{"auth.go"}, ExpectedSymbols: []string{"Auth"}, ExpectedKeywords: []string{"token"}, CreatedAt: now}
		if err := st.CreateEvalCase(ctx, ec); err != nil {
			t.Fatalf("CreateEvalCase: %v", err)
		}
		gotEC, err := st.EvalCaseByID(ctx, "ec1")
		if err != nil || gotEC.Query != ec.Query || !slices.Equal(gotEC.ExpectedPaths, ec.ExpectedPaths) {
			t.Fatalf("EvalCaseByID: %+v err=%v", gotEC, err)
		}
		if list, err := st.ListEvalCases(ctx, "r1"); err != nil || len(list) != 1 {
			t.Fatalf("ListEvalCases: %+v err=%v", list, err)
		}
		if err := st.DeleteEvalCase(ctx, "ec1"); err != nil {
			t.Fatalf("DeleteEvalCase: %v", err)
		}
		if _, err := st.EvalCaseByID(ctx, "ec1"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("EvalCaseByID after delete: %v", err)
		}
	})

	t.Run("IndexJobs", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		if err := st.CreateRepository(ctx, domain.Repository{ID: "r1", OwnerID: "u1", Name: "repo", Branch: "main", Status: domain.RepositoryHealthy, CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}); err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}
		j1 := domain.IndexJob{ID: "j1", RepositoryID: "r1", Repository: "repo", OwnerID: "u1", Revision: 1, Status: domain.JobRunning, Stage: domain.StageParse, CreatedAt: now.Add(-time.Minute), StartedAt: now.Add(-time.Minute)}
		if err := st.CreateJob(ctx, j1); err != nil {
			t.Fatalf("CreateJob: %v", err)
		}
		if running, err := st.JobsByStatus(ctx, domain.JobRunning); err != nil || len(running) != 1 || running[0].ID != "j1" {
			t.Fatalf("JobsByStatus: %+v err=%v", running, err)
		}
		j1.Status = domain.JobCompleted
		j1.Stage = domain.StageCommit
		j1.CompletedAt = now
		if err := st.UpdateJob(ctx, j1); err != nil {
			t.Fatalf("UpdateJob: %v", err)
		}
		if gotJ, err := st.JobByID(ctx, "j1"); err != nil || gotJ.Status != domain.JobCompleted {
			t.Fatalf("JobByID: %+v err=%v", gotJ, err)
		}
		if list, err := st.ListJobs(ctx, "u1", false, 10); err != nil || len(list) != 1 {
			t.Fatalf("ListJobs: %+v err=%v", list, err)
		}
	})

	t.Run("Metrics", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		if err := st.CreateRepository(ctx, domain.Repository{ID: "r1", OwnerID: "u1", Name: "repo", Branch: "main", Status: domain.RepositoryHealthy, CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}); err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}
		for i := 1; i <= 3; i++ {
			if err := st.RecordMetric(ctx, domain.MetricPoint{Scope: "search", RepositoryID: "r1", UserID: "u1", Name: "latency_ms", Value: float64(i * 10), Timestamp: now.Add(time.Duration(i) * time.Second)}); err != nil {
				t.Fatalf("RecordMetric(%d): %v", i, err)
			}
		}
		ms, err := st.Metrics(ctx, "r1", "latency_ms", now, 2)
		if err != nil || len(ms) != 2 || ms[0].Value != 20 || ms[1].Value != 30 {
			t.Fatalf("Metrics: %+v err=%v", ms, err)
		}
		ums, err := st.UserMetrics(ctx, "u1", "latency_ms", now, 2)
		if err != nil || len(ums) != 2 || ums[0].Value != 20 || ums[1].Value != 30 {
			t.Fatalf("UserMetrics: %+v err=%v", ums, err)
		}
	})

	t.Run("BCEUsage", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		if err := st.RecordBCEUsage(ctx, "u1", "search", 100); err != nil {
			t.Fatalf("RecordBCEUsage(1): %v", err)
		}
		if err := st.RecordBCEUsage(ctx, "u1", "search", 50); err != nil {
			t.Fatalf("RecordBCEUsage(2): %v", err)
		}
		usage, err := st.ListBCEUsage(ctx, 7)
		if err != nil || len(usage) != 1 || usage[0].Calls != 2 || usage[0].Units != 150 {
			t.Fatalf("ListBCEUsage: %+v err=%v", usage, err)
		}
		daily, err := st.BCEUsageDaily(ctx, "u1", 7)
		if err != nil || len(daily) != 1 || daily[0].Calls != 2 || daily[0].Units != 150 {
			t.Fatalf("BCEUsageDaily: %+v err=%v", daily, err)
		}
	})

	t.Run("Quotas", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		if err := st.AddQuotaUsage(ctx, "u1", "upload_bytes", 100); err != nil {
			t.Fatalf("AddQuotaUsage(+100): %v", err)
		}
		if err := st.AddQuotaUsage(ctx, "u1", "upload_bytes", -200); err != nil {
			t.Fatalf("AddQuotaUsage(-200): %v", err)
		}
		today, err := st.QuotaUsageToday(ctx, "u1")
		if err != nil || today["upload_bytes"] != 0 {
			t.Fatalf("expected quota floor 0, got %v err=%v", today, err)
		}
		ok, used, err := st.TryConsumeQuota(ctx, "u1", "retrieval", 3, 5)
		if err != nil || !ok || used != 3 {
			t.Fatalf("TryConsumeQuota(3/5): ok=%v used=%d err=%v", ok, used, err)
		}
		ok, used, err = st.TryConsumeQuota(ctx, "u1", "retrieval", 3, 5)
		if err != nil || ok || used != 3 {
			t.Fatalf("TryConsumeQuota(6/5): ok=%v used=%d err=%v", ok, used, err)
		}
		allQ, err := st.QuotaUsageTodayAll(ctx)
		if err != nil || allQ["u1"]["retrieval"] != 3 {
			t.Fatalf("QuotaUsageTodayAll: %v err=%v", allQ, err)
		}
		if err := st.ResetQuotaUsage(ctx, "u1"); err != nil {
			t.Fatalf("ResetQuotaUsage: %v", err)
		}
		if today, err := st.QuotaUsageToday(ctx, "u1"); err != nil || len(today) != 0 {
			t.Fatalf("QuotaUsageToday after reset: %v err=%v", today, err)
		}
	})

	t.Run("AuditEvents", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		if err := st.CreateAudit(ctx, domain.AuditEvent{ID: "a1", ActorID: "u1", Actor: "alice", Action: "login", TargetType: "user", TargetID: "u1", Result: "ok", Metadata: map[string]any{"ip": "127.0.0.1"}, CreatedAt: now}); err != nil {
			t.Fatalf("CreateAudit: %v", err)
		}
		audits, err := st.ListAudit(ctx, 10)
		if err != nil || len(audits) != 1 || audits[0].Metadata["ip"] != "127.0.0.1" {
			t.Fatalf("ListAudit: %+v err=%v", audits, err)
		}
	})

	t.Run("Announcements", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustCreateUser(t, st, "u1", "alice", domain.RoleUser, now)
		if _, err := st.LatestAnnouncement(ctx); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("LatestAnnouncement empty: %v", err)
		}
		if d, err := st.DismissedAnnouncement(ctx, "u1"); err != nil || d != "" {
			t.Fatalf("DismissedAnnouncement initial: %q err=%v", d, err)
		}
		if err := st.CreateAnnouncement(ctx, domain.Announcement{ID: "an1", Title: "t1", Content: "c1", AuthorID: "u1", Author: "alice", CreatedAt: now.Add(-time.Minute)}); err != nil {
			t.Fatalf("CreateAnnouncement(an1): %v", err)
		}
		if err := st.CreateAnnouncement(ctx, domain.Announcement{ID: "an2", Title: "t2", Content: "c2", AuthorID: "u1", Author: "alice", CreatedAt: now}); err != nil {
			t.Fatalf("CreateAnnouncement(an2): %v", err)
		}
		if latest, err := st.LatestAnnouncement(ctx); err != nil || latest.ID != "an2" {
			t.Fatalf("LatestAnnouncement: %+v err=%v", latest, err)
		}
		if list, err := st.ListAnnouncements(ctx, 10); err != nil || len(list) != 2 || list[0].ID != "an2" {
			t.Fatalf("ListAnnouncements: %+v err=%v", list, err)
		}
		if err := st.DismissAnnouncement(ctx, "u1", "an2"); err != nil {
			t.Fatalf("DismissAnnouncement: %v", err)
		}
		if d, err := st.DismissedAnnouncement(ctx, "u1"); err != nil || d != "an2" {
			t.Fatalf("DismissedAnnouncement: %q err=%v", d, err)
		}
		if err := st.DeleteAnnouncement(ctx, "an2"); err != nil {
			t.Fatalf("DeleteAnnouncement: %v", err)
		}
		if err := st.DeleteAnnouncement(ctx, "an2"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("DeleteAnnouncement missing: %v", err)
		}
	})

	t.Run("Settings", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)

		if err := st.SetSettings(ctx, map[string]string{"k1": "v1", "k2": "v2"}); err != nil {
			t.Fatalf("SetSettings: %v", err)
		}
		if err := st.SetSettings(ctx, map[string]string{"k2": "v2b"}); err != nil {
			t.Fatalf("SetSettings update: %v", err)
		}
		settings, err := st.GetSettings(ctx)
		if err != nil || settings["k1"] != "v1" || settings["k2"] != "v2b" {
			t.Fatalf("GetSettings: %v err=%v", settings, err)
		}
	})
}
