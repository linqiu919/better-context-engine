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

	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func retrievalTestServer(t *testing.T) *Server {
	t.Helper()
	st := store.NewMemory()
	t.Cleanup(func() { _ = st.Close() })
	return &Server{
		config: config.Config{EmbeddingDimensions: 1024, RerankerTopK: 24}, store: st,
		indexer: indexer.New(st, events.New(), indexer.ModelDefaults{}),
		logger:  slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
}

func TestRetrievalSettingsRerankerPatch(t *testing.T) {
	s := retrievalTestServer(t)
	patch := func(body string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		s.updateRetrievalSettings(w, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("PATCH status = %d, body = %s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := patch(`{"reranker_url":"https://rank.example/v1","reranker_api_key":"rank-key"}`, 200)
	if out["reranker_url"] != "https://rank.example/v1" || out["reranker_api_key"] != "" || out["reranker_api_key_masked"] == "" || out["reranker_enabled"] != true {
		t.Fatalf("independent connection or enabled flag was lost")
	}
	out = patch(`{"embedding_model":"another-model"}`, 200)
	if out["reranker_url"] != "https://rank.example/v1" || out["reranker_api_key"] != "" || out["reranker_api_key_masked"] == "" || out["reranker_enabled"] != true {
		t.Fatal("omitted reranker values must be preserved")
	}
	values, err := s.store.GetSettings(context.Background())
	if err != nil || values["reranker_api_key"] != "rank-key" {
		t.Fatal("omitted reranker values must remain stored")
	}
	patch(`{"reranker_enabled":false}`, 200)
	out = patch(`{"reranker_top_k":12}`, 200)
	if out["reranker_enabled"] != false || out["reranker_api_key_masked"] == "" {
		t.Fatal("disabling reranking must retain its connection")
	}
	out = patch(`{"reranker_url":"","reranker_api_key":""}`, 200)
	masked, _ := out["reranker_api_key_masked"].(string)
	if out["reranker_url"] != "" || out["reranker_api_key"] != "" || masked != "" {
		t.Fatal("explicit empty values must clear the independent connection")
	}
	patch(`{"reranker_api_key":"orphan-key"}`, 400)
	patch(`{"reranker_url":"not-a-url"}`, 400)
	values, err = s.store.GetSettings(context.Background())
	if err != nil || values["reranker_api_key"] != "" || values["reranker_url"] != "" {
		t.Fatal("invalid settings must not be persisted")
	}
}

func TestRetrievalSettingsSeparateProbeTargets(t *testing.T) {
	s := retrievalTestServer(t)
	for _, target := range []string{"embedding", "reranker", "semantic", "language"} {
		t.Run(target, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.testRetrievalSettings(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"target":"`+target+`","settings":{}}`)))
			if w.Code != 200 {
				t.Fatalf("target %s: status %d", target, w.Code)
			}
			var result struct {
				Checks []indexer.ModelCheck `json:"checks"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Checks) != 1 || (target != "semantic" && target != "language" && result.Checks[0].Name != target) {
				t.Fatalf("wrong checks for %s: %+v", target, result.Checks)
			}
		})
	}
}

func TestRetrievalSettingsClearRestoresDeploymentDefaults(t *testing.T) {
	s := retrievalTestServer(t)
	s.config.RerankerURL, s.config.RerankerAPIKey = "https://deployment.example/v1", "deployment-key"
	if err := s.store.SetSettings(context.Background(), map[string]string{"reranker_url": "https://override.example/v1", "reranker_api_key": "override-key"}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.updateRetrievalSettings(w, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"reranker_url":"","reranker_api_key":""}`)))
	if w.Code != 200 {
		t.Fatalf("clear: status %d", w.Code)
	}
	resolved := s.retrievalSettings(context.Background())
	if resolved.RerankerURL != "https://deployment.example/v1" || resolved.RerankerAPIKey != "deployment-key" {
		t.Fatal("cleared settings must resolve to deployment defaults")
	}
	values, err := s.store.GetSettings(context.Background())
	if err != nil || values["reranker_url"] != "" || values["reranker_api_key"] != "" {
		t.Fatal("clearing must persist empty overrides rather than pinning deployment defaults")
	}
}

func TestUnrelatedPatchDoesNotPinRerankerDeploymentDefaults(t *testing.T) {
	s := retrievalTestServer(t)
	s.config.RerankerURL, s.config.RerankerAPIKey = "https://deployment.example/v1", "deployment-key"
	w := httptest.NewRecorder()
	s.updateRetrievalSettings(w, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"embedding_model":"new-embedding-model"}`)))
	if w.Code != 200 {
		t.Fatalf("unrelated patch: status %d", w.Code)
	}
	s.config.RerankerURL, s.config.RerankerAPIKey = "https://new-deployment.example/v1", "new-deployment-key"
	resolved := s.retrievalSettings(context.Background())
	if resolved.RerankerURL != "https://new-deployment.example/v1" || resolved.RerankerAPIKey != "new-deployment-key" {
		t.Fatal("omitting reranker overrides must retain deployment inheritance rather than persisting old defaults")
	}
}

func TestSearchCacheSeparatesRerankerConfigurations(t *testing.T) {
	s := retrievalTestServer(t)
	ctx := context.Background()
	key := func() string {
		return searchCacheKey("checkpoint", "handler", 1000, s.indexer.RerankerConfigFingerprint(ctx))
	}
	previous := key()
	if previous != key() {
		t.Fatal("unchanged configuration must keep a stable cache key")
	}
	for _, setting := range []map[string]string{
		{"reranker_url": "https://rank.example/v1"}, {"reranker_api_key": "rank-key"},
		{"reranker_model": "another-model"}, {"reranker_top_k": "12"}, {"reranker_enabled": "false"},
	} {
		if err := s.store.SetSettings(ctx, setting); err != nil {
			t.Fatal(err)
		}
		s.indexer.InvalidateSettingsCache()
		current := key()
		if current == previous || strings.Contains(current, "rank-key") {
			t.Fatal("changed reranker configuration must isolate cached and in-flight searches without exposing keys")
		}
		previous = current
	}
}

func TestSearchCacheKeyCompatibility(t *testing.T) {
	// Keep existing Redis entries reachable for both legacy callers and callers
	// that already supply a fingerprint, including an explicitly empty one.
	for _, tc := range []struct {
		name string
		key  string
		want string
	}{
		{
			name: "legacy caller",
			key:  searchCacheKey("checkpoint", "handler", 1000),
			want: "better-context-engine:scache:f1a2d7b9d4d8622099efde9aa4dd35f5dd1d0c31d4aca26fe020d04b80b0df99",
		},
		{
			name: "fingerprint caller",
			key:  searchCacheKey("checkpoint", "handler", 1000, "fingerprint"),
			want: "better-context-engine:scache:63f4b178d32781355d8d576904d5aaa0ddf54a2d57dc8cf1f6d27704fc824296",
		},
		{
			name: "explicit empty fingerprint",
			key:  searchCacheKey("checkpoint", "handler", 1000, ""),
			want: "better-context-engine:scache:f92202b15bad2a35e4bac9bdeff753f2087de76e1661554ba7b2140c3b095abc",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.key != tc.want {
				t.Fatalf("cache key = %q, want %q", tc.key, tc.want)
			}
		})
	}
}
