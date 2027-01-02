package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	mrand "math/rand"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// The contract tests run the same cases against every backend. Postgres needs
// BCE_TEST_DATABASE_URL (a pgvector server where databases may be created);
// each test gets its own throwaway database.
const testSecret = "contract-test-secret"

func eachStore(t *testing.T, run func(t *testing.T, s Store)) {
	t.Run("memory", func(t *testing.T) { run(t, NewMemory()) })
	t.Run("sqlite", func(t *testing.T) {
		run(t, openTestSQLite(t, filepath.Join(t.TempDir(), "bce.db")))
	})
	t.Run("postgres", func(t *testing.T) { run(t, openTestPostgres(t)) })
}

// eachPersistent skips the memory store, which has no sketches and no GC.
func eachPersistent(t *testing.T, run func(t *testing.T, s Store)) {
	eachStore(t, func(t *testing.T, s Store) {
		if _, ok := s.(*Memory); ok {
			t.Skip("not implemented by the memory store")
		}
		run(t, s)
	})
}

func openTestSQLite(t *testing.T, path string) *SQLite {
	t.Helper()
	s, err := NewSQLite(context.Background(), "sqlite://"+path, testSecret, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func openTestPostgres(t *testing.T) Store {
	t.Helper()
	base := os.Getenv("BCE_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("BCE_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 6)
	_, _ = rand.Read(raw)
	name := "bce_test_" + hex.EncodeToString(raw)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(ctx)
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	s, err := NewPostgres(ctx, u.String(), testSecret, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// ---- helpers ----

var ctx = context.Background()

func now() time.Time { return time.Now().Truncate(time.Microsecond) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func val[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		must(t, err)
		return v
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: got error %v, want %v", what, err, want)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting: %s", what)
}

func addUser(t *testing.T, s Store, id string) domain.User {
	t.Helper()
	u := domain.User{ID: id, Username: "name-" + id, Role: domain.RoleUser, CreatedAt: now(), LastActiveAt: now()}
	must(t, s.CreateUser(ctx, u))
	return u
}

func addRepo(t *testing.T, s Store, id, owner string) domain.Repository {
	t.Helper()
	r := domain.Repository{ID: id, OwnerID: owner, Name: id, Branch: "main", Status: domain.RepositoryIndexing, LastSyncedAt: now(), CreatedAt: now(), UpdatedAt: now()}
	must(t, s.CreateRepository(ctx, r))
	return r
}

// addBlob stores a blob with n chunks; chunk i has content hash "h-<name>-<i>".
// Chunk IDs are blobName:seq, as the indexer mints them: caches rely on it.
func addBlob(t *testing.T, s Store, name string, n int, at time.Time) []domain.Chunk {
	t.Helper()
	chunks := make([]domain.Chunk, n)
	for i := range chunks {
		chunks[i] = domain.Chunk{ID: fmt.Sprintf("%s:%d", name, i), BlobName: name, Seq: i, Symbol: fmt.Sprintf("Sym%d", i), SymbolKind: "func", StartLine: i*10 + 1, EndLine: i*10 + 10, Language: "go", TokenCount: 7, ContentHash: fmt.Sprintf("h-%s-%d", name, i)}
	}
	must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: name, Path: "src/" + name + ".go", Content: "content of " + name, CreatedAt: at}, chunks, nil))
	return chunks
}

func addSnapshot(t *testing.T, s Store, id string, at time.Time, names ...string) {
	t.Helper()
	must(t, s.CreateSnapshot(ctx, domain.Snapshot{ID: id, BlobNames: names, CreatedAt: at}))
}

func embed(t *testing.T, s Store, model string, chunks []domain.Chunk, vec func(i int) []float32) {
	t.Helper()
	batch := make([]domain.ChunkEmbedding, len(chunks))
	for i, c := range chunks {
		v := vec(i)
		batch[i] = domain.ChunkEmbedding{ChunkID: c.ID, ContentHash: c.ContentHash, ModelID: model, Dims: len(v), Vector: v}
	}
	must(t, s.PutEmbeddings(ctx, batch))
}

func unitVector(r *mrand.Rand, dims int) []float32 {
	v := make([]float32, dims)
	var sum float64
	for i := range v {
		v[i] = float32(r.NormFloat64())
		sum += float64(v[i]) * float64(v[i])
	}
	for i := range v {
		v[i] = float32(float64(v[i]) / math.Sqrt(sum))
	}
	return v
}

func blobNames(blobs []domain.Blob) []string {
	out := []string{}
	for _, b := range blobs {
		out = append(out, b.Name)
	}
	slices.Sort(out)
	return out
}

func sorted(v []string) []string {
	out := slices.Clone(v)
	slices.Sort(out)
	return out
}

func trueKeys(m map[string]bool) []string {
	out := []string{}
	for k, ok := range m {
		if ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// ---- accounts ----

func TestUsersAndSessions(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		u := domain.User{ID: "u1", Username: "alice", Role: domain.RoleAdmin, PasswordHash: "ph", BCEToken: "bce_plain", BCETokenHash: "th", Email: "a@example.com", LinuxDoID: 42, OAuthID: "sso.example.com|7", AutoPurgeDays: 60, QuotaStorageMB: 5, RPMEnhance: 9, CreatedAt: now(), LastActiveAt: now()}
		must(t, s.CreateUser(ctx, u))
		addUser(t, s, "u2")
		addUser(t, s, "u3") // several accounts may lack email, token and LinuxDo link
		for what, got := range map[string]domain.User{
			"by id":       val(s.UserByID(ctx, "u1"))(t),
			"by username": val(s.UserByUsername(ctx, "alice"))(t),
			"by token":    val(s.UserByBCETokenHash(ctx, "th"))(t),
			"by email":    val(s.UserByEmail(ctx, "a@example.com"))(t),
			"by linuxdo":  val(s.UserByLinuxDoID(ctx, 42))(t),
			"by oauth id": val(s.UserByOAuthID(ctx, "sso.example.com|7"))(t),
		} {
			if !got.CreatedAt.Equal(u.CreatedAt) || !got.LastActiveAt.Equal(u.LastActiveAt) {
				t.Fatalf("%s: times differ: %v %v", what, got.CreatedAt, got.LastActiveAt)
			}
			got.CreatedAt, got.LastActiveAt = u.CreatedAt, u.LastActiveAt
			equal(t, what, got, u)
		}
		_, err := s.UserByEmail(ctx, "")
		wantErr(t, "empty email", err, ErrNotFound)
		_, err = s.UserByBCETokenHash(ctx, "")
		wantErr(t, "empty token", err, ErrNotFound)
		_, err = s.UserByLinuxDoID(ctx, 0)
		wantErr(t, "zero linuxdo id", err, ErrNotFound)
		_, err = s.UserByOAuthID(ctx, "")
		wantErr(t, "empty oauth id", err, ErrNotFound)
		for what, dup := range map[string]domain.User{
			"username": {Username: "alice"}, "email": {Username: "x", Email: "a@example.com"},
			"oauth id":   {Username: "x", OAuthID: "sso.example.com|7"},
			"linuxdo id": {Username: "x", LinuxDoID: 42}, "token": {Username: "x", BCETokenHash: "th"},
		} {
			dup.ID = "u9"
			if err := s.CreateUser(ctx, dup); err == nil {
				t.Fatalf("duplicate %s accepted", what)
			}
		}
		u.Disabled, u.BCEToken, u.Email = true, "bce_other", ""
		must(t, s.UpdateUser(ctx, u))
		got := val(s.UserByID(ctx, "u1"))(t)
		if !got.Disabled || got.BCEToken != "bce_other" || got.Email != "" {
			t.Fatalf("update lost fields: %+v", got)
		}
		must(t, s.UpdateUser(ctx, domain.User{ID: "u2", Username: "u2", Role: domain.RoleUser, Email: "b@example.com", CreatedAt: now(), LastActiveAt: now()}))
		taken := u
		taken.Email = "b@example.com"
		if err := s.UpdateUser(ctx, taken); err == nil {
			t.Fatal("update to another account's email accepted")
		}
		wantErr(t, "update unknown user", s.UpdateUser(ctx, domain.User{ID: "nope", Username: "nope"}), ErrNotFound)
		equal(t, "user count", len(val(s.ListUsers(ctx))(t)), 3)

		must(t, s.CreateSession(ctx, domain.Session{TokenHash: "live", CSRFToken: "c", UserID: "u1", ExpiresAt: now().Add(time.Hour)}))
		must(t, s.CreateSession(ctx, domain.Session{TokenHash: "dead", UserID: "u1", ExpiresAt: now().Add(-time.Hour)}))
		equal(t, "csrf", val(s.SessionByTokenHash(ctx, "live"))(t).CSRFToken, "c")
		_, err = s.SessionByTokenHash(ctx, "dead")
		wantErr(t, "expired session", err, ErrNotFound)
		must(t, s.DeleteExpiredSessions(ctx))
		must(t, s.DeleteUserSessions(ctx, "u1"))
		_, err = s.SessionByTokenHash(ctx, "live")
		wantErr(t, "deleted session", err, ErrNotFound)
	})
}

func TestAPITokens(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addUser(t, s, "u2")
		expires := now().Add(time.Hour)
		must(t, s.CreateAPIToken(ctx, domain.APIToken{ID: "t1", OwnerID: "u1", Name: "ci", TokenPrefix: "bcek_a", TokenHash: "h1", Scopes: []string{"search", "ingest"}, ProjectIDs: []string{"p1"}, ExpiresAt: &expires, CreatedAt: now()}))
		must(t, s.CreateAPIToken(ctx, domain.APIToken{ID: "t2", OwnerID: "u1", Name: "all", TokenHash: "h2", Scopes: []string{"search"}, CreatedAt: now().Add(time.Second)}))
		got := val(s.APITokenByHash(ctx, "h1"))(t)
		equal(t, "scopes", got.Scopes, []string{"search", "ingest"})
		equal(t, "projects", got.ProjectIDs, []string{"p1"})
		if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) || got.LastUsedAt != nil || got.RevokedAt != nil {
			t.Fatalf("token times: %+v", got)
		}
		equal(t, "empty grant list", len(val(s.APITokenByHash(ctx, "h2"))(t).ProjectIDs), 0)
		used := now()
		must(t, s.TouchAPIToken(ctx, "t1", used))
		if at := val(s.APITokenByHash(ctx, "h1"))(t).LastUsedAt; at == nil || !at.Equal(used) {
			t.Fatalf("last used %v, want %v", at, used)
		}
		wantErr(t, "revoke foreign token", s.RevokeAPIToken(ctx, "u2", "t1"), ErrNotFound)
		must(t, s.RevokeAPIToken(ctx, "u1", "t1"))
		wantErr(t, "revoke twice", s.RevokeAPIToken(ctx, "u1", "t1"), ErrNotFound)
		if val(s.APITokenByHash(ctx, "h1"))(t).RevokedAt == nil {
			t.Fatal("revoked token must stay readable by hash with its state")
		}
		list := val(s.ListAPITokens(ctx, "u1"))(t)
		if len(list) != 1 || list[0].ID != "t2" {
			t.Fatalf("list must hide revoked tokens: %+v", list)
		}
	})
}

func TestPasskeys(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addUser(t, s, "u2")
		must(t, s.CreatePasskey(ctx, domain.Passkey{ID: "k1", UserID: "u1", Name: "laptop", Credential: `{"n":1}`, CreatedAt: now()}))
		must(t, s.CreatePasskey(ctx, domain.Passkey{ID: "k2", UserID: "u1", Name: "phone", Credential: `{}`, CreatedAt: now().Add(time.Second)}))
		must(t, s.CreatePasskey(ctx, domain.Passkey{ID: "k3", UserID: "u2", Name: "other", Credential: `{}`, CreatedAt: now()}))
		if err := s.CreatePasskey(ctx, domain.Passkey{ID: "k1", UserID: "u2", Name: "copy", Credential: `{}`, CreatedAt: now()}); err == nil {
			t.Fatal("a credential ID was stored twice")
		}
		used := now()
		must(t, s.UsePasskey(ctx, "k1", `{"n":2}`, used))
		wantErr(t, "use a missing passkey", s.UsePasskey(ctx, "nope", `{}`, used), ErrNotFound)
		list := val(s.ListPasskeys(ctx, "u1"))(t)
		if len(list) != 2 || list[0].ID != "k2" || list[0].LastUsedAt != nil {
			t.Fatalf("list = %+v", list)
		}
		if k := list[1]; k.UserID != "u1" || k.Name != "laptop" || k.Credential != `{"n":2}` || k.LastUsedAt == nil || !k.LastUsedAt.Equal(used) {
			t.Fatalf("used passkey = %+v", k)
		}
		wantErr(t, "delete a foreign passkey", s.DeletePasskey(ctx, "u2", "k1"), ErrNotFound)
		must(t, s.DeletePasskey(ctx, "u1", "k1"))
		wantErr(t, "delete twice", s.DeletePasskey(ctx, "u1", "k1"), ErrNotFound)
		must(t, s.DeleteUserPasskeys(ctx, "u1"))
		equal(t, "after deleting all", len(val(s.ListPasskeys(ctx, "u1"))(t)), 0)
		equal(t, "other user's passkeys", len(val(s.ListPasskeys(ctx, "u2"))(t)), 1)
	})
}

func TestQuotaAndUsage(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		var wg sync.WaitGroup
		var mu sync.Mutex
		allowed := 0
		for range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, _, err := s.TryConsumeQuota(ctx, "u1", "retrieval", 1, 7)
				if err != nil {
					t.Error(err)
				}
				if ok {
					mu.Lock()
					allowed++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		equal(t, "concurrent grants", allowed, 7)
		must(t, s.AddQuotaUsage(ctx, "u1", "upload_bytes", 100))
		must(t, s.AddQuotaUsage(ctx, "u1", "upload_bytes", -500))
		equal(t, "today", val(s.QuotaUsageToday(ctx, "u1"))(t), map[string]int64{"retrieval": 7, "upload_bytes": 0})
		equal(t, "today, all users", val(s.QuotaUsageTodayAll(ctx))(t)["u1"]["retrieval"], int64(7))
		must(t, s.ResetQuotaUsage(ctx, "u1"))
		equal(t, "after reset", val(s.QuotaUsageToday(ctx, "u1"))(t), map[string]int64{})

		must(t, s.RecordBCEUsage(ctx, "u1", "retrieval", 10))
		must(t, s.RecordBCEUsage(ctx, "u1", "retrieval", 5))
		must(t, s.RecordBCEUsage(ctx, "", "upload", 1))
		today := QuotaDay(time.Now())
		usage := val(s.ListBCEUsage(ctx, 7))(t)
		if len(usage) != 2 || usage[0].UserID != "u1" || usage[0].Calls != 2 || usage[0].Units != 15 || !usage[0].LastDay.Equal(today) {
			t.Fatalf("usage: %+v", usage)
		}
		daily := val(s.BCEUsageDaily(ctx, "u1", 7))(t)
		if len(daily) != 1 || daily[0].Units != 15 || !daily[0].Day.Equal(today) {
			t.Fatalf("daily: %+v", daily)
		}
		equal(t, "daily, all users", len(val(s.BCEUsageDaily(ctx, "", 7))(t)), 2)
	})
}

func TestConsoleRecords(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addUser(t, s, "u2")
		r := addRepo(t, s, "r1", "u1")
		addRepo(t, s, "r2", "u2")
		must(t, s.UpdateRepositoryLatency(ctx, "r1", 12.5, now()))
		settled := val(s.SettleRepository(ctx, "r1", domain.RepositoryHealthy, now()))(t)
		if settled.Status != domain.RepositoryHealthy || settled.SearchP95MS != 12.5 || settled.OwnerUsername != "name-u1" {
			t.Fatalf("settle: %+v", settled)
		}
		r.Paused, r.Status = true, domain.RepositoryPaused
		must(t, s.UpdateRepository(ctx, r))
		equal(t, "paused outranks settle", val(s.SettleRepository(ctx, "r1", domain.RepositoryHealthy, now()))(t).Status, domain.RepositoryPaused)
		equal(t, "own repos", len(val(s.ListRepositories(ctx, "u1", false))(t)), 1)
		equal(t, "all repos", len(val(s.ListRepositories(ctx, "u1", true))(t)), 2)
		_, err := s.RepositoryByID(ctx, "nope")
		wantErr(t, "unknown repo", err, ErrNotFound)

		c := domain.EvalCase{ID: "e1", RepositoryID: "r1", Query: "q", ExpectedPaths: []string{"a", "b"}, ExpectedSymbols: []string{"S"}, ExpectedKeywords: []string{"k"}, CreatedAt: now()}
		must(t, s.CreateEvalCase(ctx, c))
		got := val(s.EvalCaseByID(ctx, "e1"))(t)
		equal(t, "eval lists", [][]string{got.ExpectedPaths, got.ExpectedSymbols, got.ExpectedKeywords}, [][]string{{"a", "b"}, {"S"}, {"k"}})
		must(t, s.DeleteEvalCase(ctx, "e1"))
		equal(t, "eval cases", len(val(s.ListEvalCases(ctx, "r1"))(t)), 0)

		for i, status := range []domain.JobStatus{domain.JobRunning, domain.JobQueued, domain.JobRunning} {
			must(t, s.CreateJob(ctx, domain.IndexJob{ID: fmt.Sprint("j", i), Repository: "proj", OwnerID: "u1", Status: status, CreatedAt: now().Add(time.Duration(i) * time.Second)}))
		}
		j := val(s.JobByID(ctx, "j0"))(t)
		if !j.StartedAt.IsZero() || !j.CompletedAt.IsZero() {
			t.Fatalf("unset job times must stay zero: %+v", j)
		}
		j.Status, j.CompletedAt, j.Error = domain.JobFailed, now(), "boom"
		must(t, s.UpdateJob(ctx, j))
		equal(t, "running jobs", len(val(s.JobsByStatus(ctx, domain.JobRunning))(t)), 1)
		jobs := val(s.ListJobs(ctx, "u1", false, 2))(t)
		if len(jobs) != 2 || jobs[0].ID != "j2" || jobs[1].ID != "j1" {
			t.Fatalf("jobs newest first: %+v", jobs)
		}
		must(t, s.RenameBCEJobs(ctx, "u1", "proj", "proj (main)"))
		equal(t, "renamed", val(s.JobByID(ctx, "j0"))(t).Repository, "proj (main)")
		wantErr(t, "update unknown job", s.UpdateJob(ctx, domain.IndexJob{ID: "nope"}), ErrNotFound)

		start := now().Add(-time.Minute)
		for i := range 4 {
			must(t, s.RecordMetric(ctx, domain.MetricPoint{Scope: "search", RepositoryID: "r1", UserID: "u1", Name: "ms", Value: float64(i), Timestamp: start.Add(time.Duration(i) * time.Second)}))
		}
		must(t, s.RecordMetric(ctx, domain.MetricPoint{Scope: "search", Name: "ms", Value: 9, Timestamp: now()}))
		values := func(points []domain.MetricPoint) (out []float64) {
			for _, p := range points {
				out = append(out, p.Value)
			}
			return out
		}
		equal(t, "newest samples in time order", values(val(s.Metrics(ctx, "r1", "ms", start, 2))(t)), []float64{2, 3})
		equal(t, "all repos", values(val(s.Metrics(ctx, "", "", start, 10))(t)), []float64{0, 1, 2, 3, 9})
		equal(t, "user samples", values(val(s.UserMetrics(ctx, "u1", "ms", start.Add(time.Second), 10))(t)), []float64{1, 2, 3})

		must(t, s.CreateAudit(ctx, domain.AuditEvent{ID: "a1", Actor: "x", Metadata: map[string]any{"k": "v"}, CreatedAt: now()}))
		must(t, s.CreateAudit(ctx, domain.AuditEvent{ID: "a2", Actor: "x", CreatedAt: now().Add(time.Second)}))
		audits := val(s.ListAudit(ctx, domain.AuditFilter{Limit: 10}))(t)
		if len(audits) != 2 || audits[0].ID != "a2" || audits[1].Metadata["k"] != "v" {
			t.Fatalf("audits: %+v", audits)
		}
		equal(t, "older audits", val(s.ListAudit(ctx, domain.AuditFilter{Limit: 10, BeforeTime: audits[0].CreatedAt, BeforeID: "a2"}))(t)[0].ID, "a1")

		_, err = s.LatestAnnouncement(ctx)
		wantErr(t, "no announcement", err, ErrNotFound)
		must(t, s.CreateAnnouncement(ctx, domain.Announcement{ID: "n1", Title: "one", CreatedAt: now()}))
		must(t, s.CreateAnnouncement(ctx, domain.Announcement{ID: "n2", Title: "two", CreatedAt: now().Add(time.Second)}))
		equal(t, "latest", val(s.LatestAnnouncement(ctx))(t).ID, "n2")
		equal(t, "never dismissed", val(s.DismissedAnnouncement(ctx, "u1"))(t), "")
		must(t, s.DismissAnnouncement(ctx, "u1", "n1"))
		must(t, s.DismissAnnouncement(ctx, "u1", "n2"))
		equal(t, "dismissed", val(s.DismissedAnnouncement(ctx, "u1"))(t), "n2")
		must(t, s.DeleteAnnouncement(ctx, "n2"))
		wantErr(t, "delete twice", s.DeleteAnnouncement(ctx, "n2"), ErrNotFound)
		equal(t, "announcements", len(val(s.ListAnnouncements(ctx, 10))(t)), 1)

		must(t, s.SetSettings(ctx, map[string]string{"a": "1", "b": "2"}))
		must(t, s.SetSettings(ctx, map[string]string{"a": "3"}))
		settings := val(s.GetSettings(ctx))(t)
		if settings["a"] != "3" || settings["b"] != "2" {
			t.Fatalf("settings: %v", settings)
		}
	})
}

// ---- content ----

func TestBlobsAndChunks(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: "b2", Path: "b2.md", Content: "", CreatedAt: now()}, nil, nil))
		equal(t, "chunk-less blob", len(val(s.ChunksByBlobNames(ctx, []string{"b2"}))(t)), 0)
		equal(t, "chunk-less count", val(s.BlobChunkCounts(ctx, []string{"b2"}))(t), map[string]int{})
		want := addBlob(t, s, "b1", 3, now())
		// Chunks added to an existing blob later must become visible.
		late := []domain.Chunk{{ID: "b2:0", BlobName: "b2", Symbol: "Late", ContentHash: "hl"}}
		must(t, s.PutChunks(ctx, "b2", late, nil))
		// Content-addressed: a second write changes nothing.
		must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: "b1", Path: "other", Content: "other", CreatedAt: now()}, late, nil))
		must(t, s.PutChunks(ctx, "b1", late, nil))

		names := []string{"b2", "missing", "b1", "b2"}
		blobs := val(s.BlobsByNames(ctx, names))(t)
		equal(t, "blob names", blobNames(blobs), []string{"b1", "b2"})
		for _, b := range blobs {
			if b.Name == "b1" && (b.Path != "src/b1.go" || b.Content != "content of b1") {
				t.Fatalf("blob changed: %+v", b)
			}
		}
		for range 2 { // the second round is served from cache
			got := val(s.ChunksByBlobNames(ctx, names))(t)
			for i := range got {
				got[i].RID = 0
			}
			equal(t, "chunks", got, append(slices.Clone(want), late...))
			equal(t, "paths", val(s.BlobPaths(ctx, names))(t), map[string]string{"b1": "src/b1.go", "b2": "b2.md"})
			equal(t, "counts", val(s.BlobChunkCounts(ctx, names))(t), map[string]int{"b1": 3, "b2": 1})
			symbols := val(s.BlobSymbols(ctx, names))(t)
			equal(t, "symbols", [][]string{sorted(symbols["b1"]), symbols["b2"]}, [][]string{{"Sym0", "Sym1", "Sym2"}, {"Late"}})
		}
		equal(t, "existing", trueKeys(val(s.ExistingBlobNames(ctx, names))(t)), []string{"b1", "b2"})
		must(t, s.UpdateChunkSummaries(ctx, map[string]string{"b1:1": "sum", "unknown": "x"}))
		equal(t, "summary visible", val(s.ChunksByBlobNames(ctx, []string{"b1"}))(t)[1].Summary, "sum")
		for _, empty := range [][]string{nil, {}} {
			equal(t, "no names", len(val(s.BlobsByNames(ctx, empty))(t))+len(val(s.ChunksByBlobNames(ctx, empty))(t)), 0)
		}
	})
}

func TestRepositoryFiles(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addRepo(t, s, "r1", "u1")
		for _, n := range []string{"b1", "b2", "b3"} {
			addBlob(t, s, n, 1, now())
		}
		file := func(path, blob string) domain.RepositoryFile {
			return domain.RepositoryFile{RepositoryID: "r1", Path: path, BlobName: blob, Content: "content of " + blob, LineCount: 1, Language: "go", UpdatedAt: now()}
		}
		must(t, s.ReplaceRepositoryFiles(ctx, "r1", []domain.RepositoryFile{file("b.go", "b2"), file("a.go", "b1")}, nil))
		must(t, s.ReplaceRepositoryFiles(ctx, "r1", []domain.RepositoryFile{file("a.go", "b3")}, []string{"b.go", "gone.go"}))
		files := val(s.RepositoryFiles(ctx, "r1"))(t)
		if len(files) != 1 || files[0].Path != "a.go" || files[0].BlobName != "b3" || files[0].Content != "content of b3" {
			t.Fatalf("files: %+v", files)
		}
	})
}

// ---- vectors ----

func TestVectorScores(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		const dims = 96
		r := mrand.New(mrand.NewSource(1))
		chunks := addBlob(t, s, "b1", 6, now())
		legacy := domain.Chunk{ID: "old:0", BlobName: "old"}
		must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: "old", Path: "old", CreatedAt: now()}, []domain.Chunk{legacy}, nil))
		// A copy of b1's first chunk elsewhere shares its vector by content hash.
		twin := domain.Chunk{ID: "twin:0", BlobName: "twin", ContentHash: chunks[0].ContentHash}
		must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: "twin", Path: "twin", CreatedAt: now()}, []domain.Chunk{twin}, nil))
		query := unitVector(r, dims)
		vecs := map[string][]float32{}
		embed(t, s, "m", append(slices.Clone(chunks[:4]), legacy), func(i int) []float32 {
			v := unitVector(r, dims)
			vecs[append(slices.Clone(chunks[:4]), legacy)[i].ID] = v
			return v
		})
		vecs["twin:0"] = vecs[chunks[0].ID]
		embed(t, s, "m", chunks[4:5], func(int) []float32 { return unitVector(r, dims/2) })  // another width
		embed(t, s, "other", chunks[5:], func(int) []float32 { return unitVector(r, dims) }) // another model

		// Scoring follows the ContentHash passed in, stored or not.
		onTheFly := domain.Chunk{ID: "fly", ContentHash: chunks[1].ContentHash}
		vecs["fly"] = vecs[chunks[1].ID]
		scores := val(s.VectorScores(ctx, append(slices.Clone(chunks), legacy, twin, onTheFly), "m", query))(t)
		equal(t, "scored chunks", len(scores), len(vecs))
		for id, v := range vecs {
			var want float64
			for i := range v {
				want += float64(v[i]) * float64(query[i])
			}
			if got, ok := scores[id]; !ok || math.Abs(got-want) > 1e-5 {
				t.Fatalf("%s: score %v, want %v", id, got, want)
			}
		}
		raw := val(s.EmbeddingsByChunkIDs(ctx, []string{chunks[0].ID, "twin:0", "old:0", chunks[5].ID, "nope"}, "m"))(t)
		equal(t, "raw vectors", raw, map[string][]float32{chunks[0].ID: vecs[chunks[0].ID], "twin:0": vecs[chunks[0].ID], "old:0": vecs["old:0"]})
		equal(t, "missing any width", sorted(val(s.BlobsMissingEmbeddings(ctx, "m", 0, 10))(t)), []string{"b1"})
		equal(t, "missing at half width", sorted(val(s.BlobsMissingEmbeddings(ctx, "m", dims/2, 10))(t)), []string{"b1", "old", "twin"})
		equal(t, "missing, limited", len(val(s.BlobsMissingEmbeddings(ctx, "m", dims/2, 2))(t)), 2)

		nan := unitVector(r, dims)
		nan[3] = float32(math.NaN())
		for what, bad := range map[string]domain.ChunkEmbedding{
			"empty": {Dims: dims}, "nan": {Dims: dims, Vector: nan}, "narrow": {Dims: dims, Vector: unitVector(r, 8)},
		} {
			bad.ChunkID, bad.ContentHash, bad.ModelID = chunks[5].ID, chunks[5].ContentHash, "m"
			good := domain.ChunkEmbedding{ChunkID: "x", ContentHash: "hash-" + what, ModelID: "m", Dims: dims, Vector: unitVector(r, dims)}
			if err := s.PutEmbeddings(ctx, []domain.ChunkEmbedding{good, bad}); err == nil {
				t.Fatalf("%s vector accepted", what)
			}
			equal(t, what+" batch not stored", len(val(s.VectorScores(ctx, []domain.Chunk{{ID: "x", ContentHash: "hash-" + what}, chunks[5]}, "m", query))(t)), 0)
		}
		// Re-embedding replaces.
		embed(t, s, "m", chunks[:1], func(int) []float32 { return query })
		if got := val(s.VectorScores(ctx, chunks[:1], "m", query))(t)[chunks[0].ID]; math.Abs(got-1) > 1e-5 {
			t.Fatalf("replaced vector scores %v, want 1", got)
		}
	})
}

func TestTopVectorBlobs(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		const dims = 128
		r := mrand.New(mrand.NewSource(2))
		query := unitVector(r, dims)
		names := []string{}
		for i := range 30 {
			name := fmt.Sprintf("b%02d", i)
			names = append(names, name)
			embed(t, s, "m", addBlob(t, s, name, 5, now()), func(seq int) []float32 {
				switch {
				case name == "b07" && seq == 2: // nearly the query, in a head chunk
					v := slices.Clone(query)
					v[0] += 0.01
					return v
				case name == "b09" && seq == 4: // the query itself, past the head
					return query
				}
				return unitVector(r, dims)
			})
		}
		top := val(s.TopVectorBlobs(ctx, append(names, "missing", "b07"), "m", query, 3))(t)
		if len(top) != 3 || top[0] != "b07" || slices.Contains(top, "b09") {
			t.Fatalf("top blobs: %v", top)
		}
		equal(t, "restricted to names", val(s.TopVectorBlobs(ctx, names[:2], "m", query, 9))(t) != nil, true)
		equal(t, "other width", len(val(s.TopVectorBlobs(ctx, names, "m", query[:64], 3))(t)), 0)
		equal(t, "k=0", len(val(s.TopVectorBlobs(ctx, names, "m", query, 0))(t)), 0)
	})
}

func TestCoarseVectorScores(t *testing.T) {
	eachPersistent(t, func(t *testing.T, s Store) {
		const dims = 128
		r := mrand.New(mrand.NewSource(3))
		query := unitVector(r, dims)
		chunks := addBlob(t, s, "b", 60, now())
		// The first 10 are close to the query, the rest random; the last has no vector.
		embed(t, s, "m", chunks[:59], func(i int) []float32 {
			v := unitVector(r, dims)
			if i < 10 {
				for k := range v {
					v[k] = query[k] + 0.2*v[k]
				}
			}
			return v
		})
		coarse := s.(CoarseVectorScorer)
		scores, skipped, err := coarse.CoarseVectorScores(ctx, chunks, "m", query, 10)
		must(t, err)
		equal(t, "exact scores", len(scores), 10)
		equal(t, "skipped", len(skipped), 49)
		if slices.Contains(skipped, chunks[59].ID) {
			t.Fatal("a chunk without a vector was reported as skipped")
		}
		exact := val(s.VectorScores(ctx, chunks, "m", query))(t)
		for _, c := range chunks[:10] {
			if got, ok := scores[c.ID]; !ok || got != exact[c.ID] {
				t.Fatalf("%s: coarse %v, exact %v", c.ID, got, exact[c.ID])
			}
		}
		scores, skipped, err = coarse.CoarseVectorScores(ctx, chunks, "m", query, 100)
		must(t, err)
		equal(t, "below n: all exact", []int{len(scores), len(skipped)}, []int{59, 0})
	})
}

// ---- snapshots and projects ----

func TestSnapshots(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		first, second := now().Add(-time.Hour), now()
		must(t, s.CreateSnapshot(ctx, domain.Snapshot{ID: "s1", ParentID: "p", BlobNames: []string{"b", "a", "never-uploaded", "a"}, CreatedAt: first}))
		must(t, s.CreateSnapshot(ctx, domain.Snapshot{ID: "s1", ParentID: "ignored", BlobNames: []string{"a", "b", "never-uploaded"}, CreatedAt: second}))
		must(t, s.CreateSnapshot(ctx, domain.Snapshot{ID: "empty", CreatedAt: first}))
		for range 2 {
			got := val(s.SnapshotByID(ctx, "s1"))(t)
			equal(t, "names", got.BlobNames, []string{"a", "b", "never-uploaded"})
			equal(t, "exists", val(s.SnapshotExists(ctx, "s1"))(t), true)
		}
		equal(t, "empty", len(val(s.SnapshotByID(ctx, "empty"))(t).BlobNames), 0)
		_, err := s.SnapshotByID(ctx, "nope")
		wantErr(t, "unknown snapshot", err, ErrNotFound)
		equal(t, "unknown exists", val(s.SnapshotExists(ctx, "nope"))(t), false)

		big := make([]string, 20000)
		for i := range big {
			big[i] = fmt.Sprintf("name-%05d", i)
		}
		addSnapshot(t, s, "big", now(), big...)
		equal(t, "large manifest", val(s.SnapshotByID(ctx, "big"))(t).BlobNames, big)

		// Large files are uploaded in parts: path#chunk1of2.
		for i, path := range []string{"big.go#chunk1of2", "big.go#chunk2of2", "small.go"} {
			name := fmt.Sprint("f", i)
			c := []domain.Chunk{{ID: name + ":0", BlobName: name, ContentHash: "fh" + name}, {ID: name + ":1", BlobName: name, Seq: 1}}
			must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: name, Path: path, Content: "0123456789", CreatedAt: now()}, c, nil))
			embed(t, s, "m", c[i%2:], func(int) []float32 { return []float32{1, 0} })
		}
		addSnapshot(t, s, "files", now(), "f0", "f1", "f2", "gone")
		files := val(s.SnapshotFiles(ctx, "files", "m"))(t)
		if len(files) != 2 || files[0].Path != "big.go" || files[0].ChunkCount != 4 || files[0].EmbeddedCount != 3 || files[0].SizeBytes != 2*files[1].SizeBytes || files[1].EmbeddedCount != 2 {
			t.Fatalf("snapshot files: %+v", files)
		}
		_, err = s.SnapshotFiles(ctx, "nope", "m")
		wantErr(t, "files of unknown snapshot", err, ErrNotFound)
	})
}

func TestBCEProjects(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addUser(t, s, "u2")
		_, err := s.UserCheckpoint(ctx, "u1")
		wantErr(t, "no checkpoint", err, ErrNotFound)
		chunks := addBlob(t, s, "b1", 2, now())
		addBlob(t, s, "b2", 2, now())
		addSnapshot(t, s, "s1", now(), "b1")
		addSnapshot(t, s, "s2", now(), "b1", "b2", "gone")
		embed(t, s, "m", chunks, func(int) []float32 { return []float32{1, 0} })

		equal(t, "placeholder created", val(s.EnsureBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", Branch: "main"}))(t), true)
		equal(t, "placeholder repeated", val(s.EnsureBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", Branch: "main"}))(t), false)
		must(t, s.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", Branch: "main", SnapshotID: "s1"}))
		must(t, s.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", Branch: "dev", Worktree: true, SnapshotID: "s2"}))
		must(t, s.SaveBCEProject(ctx, "u2", domain.BCEProjectRef{Name: "p", SnapshotID: "s1"}))
		equal(t, "refs", val(s.BCEProjectRefs(ctx, "u1"))(t), []domain.BCEProjectRef{{Name: "p", Branch: "dev", Worktree: true, SnapshotID: "s2"}, {Name: "p", Branch: "main", SnapshotID: "s1"}})
		must(t, s.SetBCEProjectProtected(ctx, "u1", "p", "dev", true))
		must(t, s.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", Branch: "dev", Worktree: true, SnapshotID: "s2"}))
		equal(t, "protection survives an upload", val(s.BCEProjectRefs(ctx, "u1"))(t), []domain.BCEProjectRef{{Name: "p", Branch: "dev", Worktree: true, Protected: true, SnapshotID: "s2"}, {Name: "p", Branch: "main", SnapshotID: "s1"}})
		must(t, s.SetBCEProjectProtected(ctx, "u1", "p", "dev", false))
		wantErr(t, "protect a missing row", s.SetBCEProjectProtected(ctx, "u1", "p", "nope", true), ErrNotFound)
		must(t, s.SetUserCheckpoint(ctx, "u2", "s2"))
		must(t, s.SetUserCheckpoint(ctx, "u2", "s1"))
		equal(t, "checkpoint", val(s.UserCheckpoint(ctx, "u2"))(t), "s1")
		equal(t, "owns", []bool{val(s.UserOwnsSnapshot(ctx, "u1", "s2"))(t), val(s.UserOwnsSnapshot(ctx, "u2", "s2"))(t), val(s.UserOwnsSnapshot(ctx, "u2", ""))(t)}, []bool{true, false, false})
		equal(t, "held", trueKeys(val(s.UserHeldBlobNames(ctx, "u1", []string{"b1", "b2", "gone", "x", "b1"}))(t)), []string{"b1", "b2"})
		equal(t, "held by u2", trueKeys(val(s.UserHeldBlobNames(ctx, "u2", []string{"b1", "b2"}))(t)), []string{"b1"})

		// Shared blobs count once per user.
		one, both := val(s.UserStorageBytes(ctx, "u2"))(t), val(s.UserStorageBytes(ctx, "u1"))(t)
		if one <= 0 || both != 2*one {
			t.Fatalf("storage: one blob %d, two blobs %d", one, both)
		}
		var dev domain.BCEProject
		eventually(t, "project statistics", func() bool {
			list := val(s.ListBCEProjects(ctx, "u1", "m"))(t)
			if len(list) != 2 || list[0].Branch != "dev" {
				t.Fatalf("projects newest first: %+v", list)
			}
			dev = list[0]
			return dev.FileCount == 2 && list[1].FileCount == 1
		})
		if dev.ChunkCount != 4 || dev.EmbeddedCount != 2 || dev.StorageBytes != both || dev.OwnerUsername != "name-u1" || !dev.Worktree {
			t.Fatalf("project stats: %+v", dev)
		}
		equal(t, "admin list", len(val(s.ListAllBCEProjects(ctx, "m"))(t)), 3)
		totals := val(s.BCEProjectTotals(ctx, "m"))(t)
		equal(t, "totals", totals["u1"], domain.BCEProjectTotals{Projects: 2, StorageBytes: 3 * one})

		must(t, s.CreateJob(ctx, domain.IndexJob{ID: "j", Repository: "p (dev)", OwnerID: "u1", CreatedAt: now()}))
		equal(t, "detached snapshot", val(s.DetachBCEProject(ctx, "u1", "p", "dev"))(t), "s2")
		_, err = s.JobByID(ctx, "j")
		wantErr(t, "project jobs removed", err, ErrNotFound)
		_, err = s.DetachBCEProject(ctx, "u1", "p", "dev")
		wantErr(t, "detach twice", err, ErrNotFound)
		equal(t, "sibling branch kept", val(s.BCEProjectRefs(ctx, "u1"))(t), []domain.BCEProjectRef{{Name: "p", Branch: "main", SnapshotID: "s1"}})
		equal(t, "other user's project kept", len(val(s.BCEProjectRefs(ctx, "u2"))(t)), 1)
		must(t, s.DeleteBCEProject(ctx, "u1", "p", "main"))
		equal(t, "no projects left", len(val(s.BCEProjectRefs(ctx, "u1"))(t)), 0)
	})
}

func TestPurgeKeepsSharedContent(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addUser(t, s, "u2")
		addRepo(t, s, "r1", "u1")
		at := now().Add(-time.Minute)
		for _, n := range []string{"shared", "mine", "older", "synced", "other"} {
			addBlob(t, s, n, 1, at)
		}
		addSnapshot(t, s, "target", at, "shared", "mine", "synced")
		addSnapshot(t, s, "history", at, "shared", "mine", "older") // same workspace, earlier edit
		addSnapshot(t, s, "sibling", at, "shared", "other")         // another user's project
		addSnapshot(t, s, "elsewhere", at, "other")                 // unrelated, unreferenced
		must(t, s.CreateSnapshot(ctx, domain.Snapshot{ID: "repo", RepositoryID: "r1", BlobNames: []string{"mine"}, CreatedAt: at}))
		must(t, s.ReplaceRepositoryFiles(ctx, "r1", []domain.RepositoryFile{{RepositoryID: "r1", Path: "x", BlobName: "synced", UpdatedAt: at}}, nil))
		must(t, s.SaveBCEProject(ctx, "u2", domain.BCEProjectRef{Name: "p", SnapshotID: "sibling"}))
		must(t, s.SetUserCheckpoint(ctx, "u1", "target"))
		// Fill the caches so stale entries would show.
		all := []string{"shared", "mine", "older", "synced", "other"}
		val(s.ChunksByBlobNames(ctx, all))(t)
		val(s.SnapshotByID(ctx, "history"))(t)

		// Someone else's checkpoint still points at it: nothing may go.
		must(t, s.SetUserCheckpoint(ctx, "u2", "target"))
		must(t, s.PurgeBCESnapshot(ctx, "u1", "target"))
		equal(t, "kept for the other checkpoint", val(s.SnapshotExists(ctx, "target"))(t), true)
		must(t, s.SetUserCheckpoint(ctx, "u2", "sibling"))

		must(t, s.PurgeBCESnapshot(ctx, "u1", "target"))
		got := []bool{}
		for _, id := range []string{"target", "history", "sibling", "elsewhere", "repo"} {
			got = append(got, val(s.SnapshotExists(ctx, id))(t))
		}
		equal(t, "snapshots left", got, []bool{false, false, true, true, true})
		_, err := s.SnapshotByID(ctx, "history")
		wantErr(t, "purged snapshot", err, ErrNotFound)
		_, err = s.UserCheckpoint(ctx, "u1")
		wantErr(t, "own checkpoint removed", err, ErrNotFound)
		left := []string{"mine", "other", "shared", "synced"}
		equal(t, "blobs left", blobNames(val(s.BlobsByNames(ctx, all))(t)), left)
		equal(t, "chunks left", len(val(s.ChunksByBlobNames(ctx, all))(t)), 4)
		// Uploading the purged content again works.
		addBlob(t, s, "older", 1, now())
		equal(t, "re-uploaded", len(val(s.ChunksByBlobNames(ctx, []string{"older"}))(t)), 1)
	})
}

// Two branches of a project may point at one snapshot, right after branching.
func TestPurgeKeepsSiblingBranchOnSameSnapshot(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		at := now().Add(-time.Minute)
		addBlob(t, s, "b1", 2, at)
		addSnapshot(t, s, "s1", at, "b1")
		for _, b := range []string{"main", "feat/x"} {
			must(t, s.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", Branch: b, SnapshotID: "s1"}))
		}
		must(t, s.PurgeBCESnapshot(ctx, "u1", val(s.DetachBCEProject(ctx, "u1", "p", "feat/x"))(t)))
		equal(t, "refs", val(s.BCEProjectRefs(ctx, "u1"))(t), []domain.BCEProjectRef{{Name: "p", Branch: "main", SnapshotID: "s1"}})
		equal(t, "snapshot kept", val(s.SnapshotExists(ctx, "s1"))(t), true)
		equal(t, "chunks kept", len(val(s.ChunksByBlobNames(ctx, []string{"b1"}))(t)), 2)
	})
}

func TestCollectOrphans(t *testing.T) {
	eachPersistent(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		old, fresh := now().Add(-72*time.Hour), now()
		for _, n := range []string{"kept", "drop", "touched"} {
			embed(t, s, "m", addBlob(t, s, n, 1, old), func(int) []float32 { return []float32{1, 0} })
		}
		addBlob(t, s, "fresh", 1, fresh)
		addSnapshot(t, s, "project", old, "kept")
		addSnapshot(t, s, "ckpt", old, "kept")
		addSnapshot(t, s, "managed", old, "kept")
		addSnapshot(t, s, "orphan", old, "kept", "drop", "touched")
		addSnapshot(t, s, "young", fresh, "fresh")
		must(t, s.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", SnapshotID: "project"}))
		must(t, s.SetUserCheckpoint(ctx, "u1", "ckpt"))
		must(t, s.CreateManagedProject(ctx, domain.ManagedProject{ID: "m1", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "m", Branch: "main"}, CreatedAt: now()}))
		_, _, err := s.PublishManagedProject(ctx, "u1", "m1", "managed", "c")
		must(t, err)
		must(t, s.CreateAudit(ctx, domain.AuditEvent{ID: "ancient", CreatedAt: now().Add(-200 * 24 * time.Hour)}))
		must(t, s.RecordMetric(ctx, domain.MetricPoint{Name: "ms", Timestamp: now().Add(-40 * 24 * time.Hour)}))
		must(t, s.RecordMetric(ctx, domain.MetricPoint{Name: "ms", Timestamp: now()}))

		// A client asked about this blob and will skip uploading it.
		equal(t, "existing", trueKeys(val(s.ExistingBlobNames(ctx, []string{"touched"}))(t)), []string{"touched"})
		counts := val(s.(OrphanCollector).CollectOrphans(ctx, 24*time.Hour))(t)
		equal(t, "counts", counts, OrphanCounts{Snapshots: 1, Blobs: 1, Vectors: 1, Metrics: 1, Audits: 1})
		equal(t, "blobs left", blobNames(val(s.BlobsByNames(ctx, []string{"kept", "drop", "touched", "fresh"}))(t)), []string{"fresh", "kept", "touched"})
		for _, id := range []string{"project", "ckpt", "managed", "young"} {
			equal(t, id, val(s.SnapshotExists(ctx, id))(t), true)
		}
		equal(t, "second sweep", val(s.(OrphanCollector).CollectOrphans(ctx, 24*time.Hour))(t), OrphanCounts{})
	})
}

// ---- cloud projects ----

func TestManagedProjects(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		addUser(t, s, "u2")
		addBlob(t, s, "b1", 1, now())
		addSnapshot(t, s, "s1", now(), "b1")
		addSnapshot(t, s, "s2", now(), "b1")
		m := domain.ManagedProject{ID: "m1", BCEProject: domain.BCEProject{OwnerID: "u1", Name: "web", Branch: "main"}, CreatedAt: now()}
		must(t, s.CreateManagedProject(ctx, m))
		m.ID = "m2"
		wantErr(t, "duplicate name and branch", s.CreateManagedProject(ctx, m), ErrConflict)
		_, err := s.ManagedProjectByID(ctx, "u2", "m1")
		wantErr(t, "foreign project", err, ErrNotFound)

		prev, updated, err := s.PublishManagedProject(ctx, "u1", "m1", "s1", "c1")
		must(t, err)
		if prev.SnapshotID != "" || prev.PublishedAt != nil || updated.SnapshotID != "s1" || updated.Commit != "c1" || updated.PublishedAt == nil {
			t.Fatalf("first publish: %+v -> %+v", prev, updated)
		}
		prev, _, err = s.PublishManagedProject(ctx, "u1", "m1", "s2", "c2")
		must(t, err)
		// A rollback based on a stale pointer is ignored, a matching one applies.
		must(t, s.RestoreManagedProject(ctx, "u1", "m1", "stale", "x", "x", nil))
		equal(t, "stale rollback", val(s.ManagedProjectByID(ctx, "u1", "m1"))(t).SnapshotID, "s2")
		must(t, s.RestoreManagedProject(ctx, "u1", "m1", "s2", prev.SnapshotID, prev.Commit, prev.PublishedAt))
		got := val(s.ManagedProjectByID(ctx, "u1", "m1"))(t)
		if got.SnapshotID != "s1" || got.Commit != "c1" || got.PublishedAt == nil {
			t.Fatalf("rollback: %+v", got)
		}
		_, _, err = s.PublishManagedProject(ctx, "u2", "m1", "s2", "")
		wantErr(t, "publish foreign project", err, ErrNotFound)
		equal(t, "held", trueKeys(val(s.UserHeldBlobNames(ctx, "u1", []string{"b1"}))(t)), []string{"b1"})
		eventually(t, "managed statistics", func() bool {
			list := val(s.ListManagedProjects(ctx, "u1", "m"))(t)
			return len(list) == 1 && list[0].FileCount == 1 && list[0].ChunkCount == 1
		})
		equal(t, "admin list", len(val(s.ListAllManagedProjects(ctx, "m"))(t)), 1)
		must(t, s.PurgeBCESnapshot(ctx, "", "s1"))
		equal(t, "published snapshot is protected", val(s.SnapshotExists(ctx, "s1"))(t), true)
		_, err = s.DeleteManagedProject(ctx, "u2", "m1")
		wantErr(t, "delete foreign project", err, ErrNotFound)
		equal(t, "deleted", val(s.DeleteManagedProject(ctx, "u1", "m1"))(t), "s1")
	})
}

func TestManagedGitSync(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		addUser(t, s, "u1")
		requested := now()
		git := domain.ManagedProjectGit{RemoteURL: "https://example.com/r.git", AuthType: domain.GitAuthPAT, Credential: "pat", WebhookSecret: "hook", SyncIntervalMin: 60, SyncRequestedAt: &requested}
		project := func(id, branch string) domain.ManagedProject {
			return domain.ManagedProject{ID: id, BCEProject: domain.BCEProject{OwnerID: "u1", Name: "web", Branch: branch}, CreatedAt: now()}
		}
		must(t, s.CreateManagedProjectWithGit(ctx, project("g1", "main"), git))
		wantErr(t, "duplicate", s.CreateManagedProjectWithGit(ctx, project("g2", "main"), git), ErrConflict)
		must(t, s.CreateManagedProject(ctx, project("push", "push")))
		_, full, err := s.ManagedProjectGitByID(ctx, "g1")
		must(t, err)
		if full.Credential != "pat" || full.WebhookSecret != "hook" || !full.HasCredential || full.Status != domain.GitSyncQueued {
			t.Fatalf("git config: %+v", full)
		}
		_, _, err = s.ManagedProjectGitByID(ctx, "push")
		wantErr(t, "push project has no git config", err, ErrNotFound)

		claim := func(lease time.Duration) (string, bool) {
			m, g, ok, err := s.ClaimNextManagedGitSync(ctx, lease)
			must(t, err)
			if ok && (m.ID != "g1" || g.Credential != "pat") {
				t.Fatalf("claimed %+v %+v", m, g)
			}
			return g.SyncTrigger, ok
		}
		// Concurrent workers: exactly one gets it.
		var wg sync.WaitGroup
		wins := make(chan string, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, g, ok, err := s.ClaimNextManagedGitSync(ctx, time.Hour); err != nil {
					t.Error(err)
				} else if ok {
					wins <- g.SyncTrigger
				}
			}()
		}
		wg.Wait()
		equal(t, "claims", len(wins), 1)
		equal(t, "trigger", <-wins, domain.GitTriggerInitial)
		// A request during the run queues a second one.
		must(t, s.RequestManagedGitSync(ctx, "g1", ""))
		if _, ok := claim(time.Hour); ok {
			t.Fatal("claimed under a live lease")
		}
		must(t, s.FinishManagedGitSync(ctx, "g1", domain.GitSyncIdle, "", nil))
		_, full, _ = s.ManagedProjectGitByID(ctx, "g1")
		equal(t, "requeued", full.Status, domain.GitSyncQueued)
		trigger, ok := claim(time.Millisecond)
		equal(t, "manual", []any{trigger, ok}, []any{domain.GitTriggerManual, true})
		// The worker died: its lease runs out and the sync is recovered.
		time.Sleep(20 * time.Millisecond)
		trigger, ok = claim(time.Hour)
		equal(t, "recovery", []any{trigger, ok}, []any{domain.GitTriggerRecovery, true})
		due := now().Add(-time.Second)
		must(t, s.FinishManagedGitSync(ctx, "g1", domain.GitSyncError, "failed", &due))
		_, full, _ = s.ManagedProjectGitByID(ctx, "g1")
		if full.LastError != "failed" || full.LastSyncAt == nil || full.NextSyncAt == nil || !full.NextSyncAt.Equal(due) {
			t.Fatalf("finished: %+v", full)
		}
		trigger, ok = claim(time.Hour)
		equal(t, "schedule", []any{trigger, ok}, []any{domain.GitTriggerSchedule, true})
		must(t, s.FinishManagedGitSync(ctx, "g1", domain.GitSyncIdle, "", nil))
		if _, ok = claim(time.Hour); ok {
			t.Fatal("claimed with nothing due")
		}

		// Secrets are kept unless explicitly replaced.
		updated := val(s.UpdateManagedProjectGit(ctx, "u1", "g1", "dev", domain.ManagedProjectGit{RemoteURL: "https://example.com/2.git", AuthType: domain.GitAuthPAT, WebhookSecret: "new"}, false, true))(t)
		equal(t, "branch", updated.Branch, "dev")
		_, full, _ = s.ManagedProjectGitByID(ctx, "g1")
		equal(t, "secrets", []string{full.Credential, full.WebhookSecret, full.RemoteURL}, []string{"pat", "new", "https://example.com/2.git"})
		_, err = s.UpdateManagedProjectGit(ctx, "u1", "g1", "push", git, false, false)
		wantErr(t, "branch taken", err, ErrConflict)
		_, err = s.UpdateManagedProjectGit(ctx, "u1", "push", "", git, false, false)
		wantErr(t, "update push project", err, ErrNotFound)

		for i := range maxManagedGitSyncRuns + 5 {
			at := now().Add(time.Duration(i) * time.Second)
			must(t, s.RecordManagedGitSyncRun(ctx, domain.ManagedGitSyncRun{ID: fmt.Sprintf("run%03d", i), ProjectID: "g1", Status: domain.GitRunSuccess, StartedAt: at, FinishedAt: at}))
		}
		runs, total, err := s.ListManagedGitSyncRuns(ctx, "g1", 2, 10)
		must(t, err)
		equal(t, "history", []any{total, len(runs), runs[0].ID}, []any{maxManagedGitSyncRuns, 10, fmt.Sprintf("run%03d", maxManagedGitSyncRuns+5-11)})
	})
}
