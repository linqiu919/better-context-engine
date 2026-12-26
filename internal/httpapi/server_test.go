package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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
