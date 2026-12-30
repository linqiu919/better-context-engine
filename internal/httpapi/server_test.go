package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func testServer(t *testing.T) http.Handler {
	t.Helper()
	st := store.NewMemory()
	hash, err := auth.HashPassword("test-administrator-password")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.CreateUser(context.Background(), domain.User{ID: "admin", Username: "admin", Role: domain.RoleAdmin, PasswordHash: hash, BCETokenHash: hashToken("ace-token"), CreatedAt: now, LastActiveAt: now}); err != nil {
		t.Fatal(err)
	}
	broker := events.New()
	cfg := config.Config{SessionTTL: time.Hour}
	return New(cfg, st, auth.New(st, time.Hour), indexer.New(st, broker, indexer.ModelDefaults{}), broker, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}
func TestBCEUploadAndSearch(t *testing.T) {
	handler := testServer(t)
	upload := httptest.NewRequest(http.MethodPost, "/batch-upload", strings.NewReader(`{"blobs":[{"path":"auth.go","content":"package auth\nfunc Login() {}"}]}`))
	upload.Header.Set("Authorization", "Bearer ace-token")
	upload.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, upload)
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	var uploaded struct {
		Names []string `json:"blob_names"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &uploaded)
	payload, _ := json.Marshal(map[string]any{"information_request": "login", "blobs": map[string]any{"added_blobs": uploaded.Names, "deleted_blobs": []string{}}, "dialog": []any{}, "max_output_length": 0, "disable_codebase_retrieval": false, "enable_commit_retrieval": false})
	search := httptest.NewRequest(http.MethodPost, "/agents/codebase-retrieval", bytes.NewReader(payload))
	search.Header.Set("Authorization", "Bearer ace-token")
	search.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, search)
	if rec.Code != 200 {
		t.Fatalf("search: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "auth.go") {
		t.Fatalf("expected formatted retrieval, got %s", rec.Body.String())
	}
}

func TestRedisSearchCacheWarning(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      config.Config
		warnings int
	}{
		{"no Redis", config.Config{}, 0},
		{"missing key", config.Config{RedisAddr: "localhost:6379"}, 1},
		{"encrypted", config.Config{RedisAddr: "localhost:6379", EncryptionKey: "test-only"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			st := store.NewMemory()
			defer st.Close()
			srv := New(tc.cfg, st, nil, nil, nil, logger)
			srv.Close(t.Context())
			if got := strings.Count(logs.String(), "BCE_ENCRYPTION_KEY"); got != tc.warnings {
				t.Fatalf("got %d cache warnings, want %d", got, tc.warnings)
			}
		})
	}
}

func TestOverrideSettingsPatch(t *testing.T) {
	st := store.NewMemory()
	s := &Server{store: st, indexer: indexer.New(st, nil, indexer.ModelDefaults{}), config: config.Config{RerankerTopK: 10}}
	patch := func(body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.updateRetrievalSettings(w, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	}
	patch(`{"enhancer_overrides":"{\"temperature\":0}","summary_overrides":"{\"enable_thinking\":false}"}`, 200)
	patch(`{"summary_overrides":"[]"}`, 400)
	rs := s.retrievalSettings(t.Context())
	if rs.EnhancerOverrides != `{"temperature":0}` || rs.SummaryOverrides != `{"enable_thinking":false}` {
		t.Fatal("overrides did not persist")
	}
	patch(`{"enhancer_overrides":""}`, 200)
	rs = s.retrievalSettings(t.Context())
	if rs.EnhancerOverrides != "" || rs.SummaryOverrides == "" {
		t.Fatal("clear changed the wrong settings")
	}
}

func TestRRFWeightsPatch(t *testing.T) {
	ctx := t.Context()
	st := store.NewMemory()
	s := &Server{store: st, indexer: indexer.New(st, nil, indexer.ModelDefaults{}), config: config.Config{RerankerTopK: 24}}
	patch := func(weights string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.updateRetrievalSettings(w, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(weights)))
		if w.Code != want {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	}
	defaults := domain.RRFWeights{Lexical: 1, Structural: 1, Semantic: 1}
	before := s.indexer.RetrievalConfigFingerprint(ctx)
	if got := s.retrievalSettings(ctx).RRFWeights; got != defaults {
		t.Fatalf("default weights: %+v", got)
	}
	patch(`{"rrf_weights":{"lexical":0,"structural":0.5,"semantic":2}}`, 200)
	if s.indexer.RetrievalConfigFingerprint(ctx) == before {
		t.Fatal("weight change reused the cached search key")
	}
	patch(`{"rrf_weights":{"semantic":-1}}`, 400)
	patch(`{"rrf_weights":{"structural":0,"semantic":0}}`, 400)
	patch(`{"summary_budget":2}`, 200)
	if got := s.retrievalSettings(ctx).RRFWeights; got != (domain.RRFWeights{Structural: 0.5, Semantic: 2}) {
		t.Fatalf("saved weights changed: %+v", got)
	}
	patch(`{"rrf_weights":{"lexical":1,"structural":1,"semantic":1}}`, 200)
	if s.indexer.RetrievalConfigFingerprint(ctx) != before {
		t.Fatalf("reset fingerprint = %q, want %q", s.indexer.RetrievalConfigFingerprint(ctx), before)
	}
}

// A cached answer must look and count like a fresh one.
func TestEnhanceCacheHitAccounting(t *testing.T) {
	ctx := t.Context()
	var calls, fail atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if fail.Load() == 1 {
			http.Error(w, "busy", 503)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Fix the login handler"},"finish_reason":"stop"}]}`))
	}))
	defer model.Close()
	st := store.NewMemory()
	if err := st.CreateUser(ctx, domain.User{ID: "u", Username: "u", Role: "user", BCETokenHash: hashToken("ace-token"), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	broker := events.New()
	idx := indexer.New(st, broker, indexer.ModelDefaults{EnhancerURL: model.URL, EnhancerModel: "chat"})
	defer idx.Close(context.Background())
	handler := New(config.Config{SessionTTL: time.Hour}, st, auth.New(st, time.Hour), idx, broker, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	enhance := func(prompt string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"nodes": []any{map[string]any{"text_node": map[string]string{"content": prompt}}}})
		req := httptest.NewRequest(http.MethodPost, "/prompt-enhancer", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer ace-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	counted := func(want int64) {
		t.Helper()
		quota, err := st.QuotaUsageToday(ctx, "u")
		if err != nil || quota["enhance"] != want {
			t.Fatalf("quota = %v, %v, want %d", quota, err, want)
		}
		usage, err := st.ListBCEUsage(ctx, 1)
		units := want * int64(len("Fix the login handler")/4)
		if err != nil || len(usage) != 1 || usage[0].Endpoint != "enhance" || usage[0].Calls != want || usage[0].Units != units {
			t.Fatalf("usage = %+v, %v, want %d calls and %d units", usage, err, want, units)
		}
	}
	fresh := enhance("fix login")
	if fresh.Code != 200 {
		t.Fatalf("enhance: %d %s", fresh.Code, fresh.Body)
	}
	counted(1)
	cached := enhance("fix login")
	if calls.Load() != 1 {
		t.Fatalf("got %d model calls, want 1", calls.Load())
	}
	if cached.Code != 200 || cached.Body.String() != fresh.Body.String() {
		t.Fatalf("cached: %d %s, fresh: %s", cached.Code, cached.Body, fresh.Body)
	}
	counted(2)
	// A failure is refunded and not remembered.
	fail.Store(1)
	if rec := enhance("fix logout"); rec.Code != 502 {
		t.Fatalf("failing model: %d %s", rec.Code, rec.Body)
	}
	counted(2)
	fail.Store(0)
	if rec := enhance("fix logout"); rec.Code != 200 {
		t.Fatalf("after failure: %d %s", rec.Code, rec.Body)
	}
	counted(3)
}

// latencyStore counts the site-wide latency reads, holds them until release is
// closed and fails them while fail is set.
type latencyStore struct {
	store.Store
	reads   atomic.Int32
	fail    atomic.Bool
	release chan struct{}
}

func (l *latencyStore) Metrics(ctx context.Context, repo, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	l.reads.Add(1)
	select {
	case <-l.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if l.fail.Load() {
		return nil, errors.New("database down")
	}
	return l.Store.Metrics(ctx, repo, name, since, limit)
}

func TestSiteLatencyShared(t *testing.T) {
	ctx := t.Context()
	st := &latencyStore{Store: store.NewMemory(), release: make(chan struct{})}
	record := func(user string, ms float64) {
		t.Helper()
		if err := st.RecordMetric(ctx, domain.MetricPoint{Scope: "ace", UserID: user, Name: "search_latency_ms", Value: ms, Timestamp: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	record("a", 10)
	s := New(config.Config{SessionTTL: time.Hour}, st, auth.New(st, time.Hour), nil, events.New(), slog.New(slog.DiscardHandler))

	// The first caller leaves while its read is still running; the others
	// waiting for the same read are not affected.
	first, leave := context.WithCancel(ctx)
	got := make(chan domain.LatencyProfile, 5)
	left := make(chan struct{})
	go func() { s.latencyProfile(first, ""); close(left) }()
	for st.reads.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	for range cap(got) {
		go func() { got <- s.latencyProfile(ctx, "") }()
	}
	leave()
	<-left
	close(st.release)
	for range cap(got) {
		if p := <-got; p.SearchP50MS != 10 || len(p.LatencyPoints) != 1 {
			t.Fatalf("shared profile = %+v", p)
		}
	}

	record("a", 30)
	if p := s.latencyProfile(ctx, ""); len(p.LatencyPoints) != 1 || st.reads.Load() != 1 {
		t.Fatalf("within the TTL: %d points after %d reads", len(p.LatencyPoints), st.reads.Load())
	}
	// One user's own profile is neither delayed nor mixed with the site's.
	if p := s.latencyProfile(ctx, "a"); len(p.LatencyPoints) != 2 {
		t.Fatalf("own profile = %+v", p)
	}
	if p := s.latencyProfile(ctx, "b"); len(p.LatencyPoints) != 0 {
		t.Fatalf("another user's profile = %+v", p)
	}

	expire := func() {
		s.siteLatencyMu.Lock()
		s.siteLatencyAt = time.Now().Add(-siteLatencyTTL)
		s.siteLatencyMu.Unlock()
	}
	expire()
	st.fail.Store(true)
	if p := s.latencyProfile(ctx, ""); len(p.LatencyPoints) != 0 {
		t.Fatalf("failed read = %+v", p)
	}
	st.fail.Store(false)
	if p := s.latencyProfile(ctx, ""); len(p.LatencyPoints) != 2 || st.reads.Load() != 3 {
		t.Fatalf("after a failure: %d points after %d reads", len(p.LatencyPoints), st.reads.Load())
	}
}
