package indexer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func TestRerankConnection(t *testing.T) {
	for _, tt := range []struct {
		name, url, key, wantURL string
		wantKeys                []string
	}{
		{"legacy dedicated embedding key", "", "", "https://embedding.example/v1", []string{"embed-key"}},
		{"independent provider", "https://reranker.example/v1", "rank-a,rank-b", "https://reranker.example/v1", []string{"rank-a", "rank-b"}},
		{"independent anonymous provider", "https://local.example/v1", "", "https://local.example/v1", nil},
		{"same URL different key", "https://embedding.example/v1", "rank-key", "https://embedding.example/v1", []string{"rank-key"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewMemory()
			defer st.Close()
			if err := st.SetSettings(context.Background(), map[string]string{
				"embedding_url": "https://embedding.example/v1", "embedding_api_key": "embed-key",
				"model_api_key": "global-key", "reranker_url": tt.url, "reranker_api_key": tt.key,
			}); err != nil {
				t.Fatal(err)
			}
			s := New(st, events.New(), ModelDefaults{RerankerModel: "rank-model"})
			cfg := s.rerankConfig(context.Background())
			if cfg.URL != tt.wantURL || !slices.Equal(cfg.APIKeys, tt.wantKeys) {
				t.Errorf("connection = %q with %d keys, want %q with %d keys", cfg.URL, len(cfg.APIKeys), tt.wantURL, len(tt.wantKeys))
			}
		})
	}
}

func TestSemanticProbeUsesIndependentReranker(t *testing.T) {
	for _, anonymous := range []bool{false, true} {
		t.Run(map[bool]string{false: "authenticated", true: "anonymous"}[anonymous], func(t *testing.T) {
			var embedCalls, rerankCalls atomic.Int32
			embed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				embedCalls.Add(1)
				if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer embed-key" {
					t.Errorf("unexpected embedding request: %s", r.URL.Path)
					w.WriteHeader(400)
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0]}]}`))
			}))
			defer embed.Close()
			rank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rerankCalls.Add(1)
				wantAuth := "Bearer rank-key"
				if anonymous {
					wantAuth = ""
				}
				if r.URL.Path != "/v1/rerank" || r.Header.Get("Authorization") != wantAuth {
					t.Error("reranker received the wrong path or credential")
					w.WriteHeader(400)
					return
				}
				_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.9},{"index":1,"relevance_score":0.1}]}`))
			}))
			defer rank.Close()
			key := "rank-key"
			if anonymous {
				key = ""
			}
			raw, _ := json.Marshal(map[string]any{
				"embedding_provider": "openai-compatible", "embedding_url": embed.URL + "/v1",
				"embedding_model": "embed-model", "embedding_api_key": "embed-key", "embedding_dimensions": 2,
				"reranker_enabled": true, "reranker_model": "rank-model", "reranker_url": rank.URL + "/v1", "reranker_api_key": key,
			})
			var rs domain.RetrievalSettings
			if err := json.Unmarshal(raw, &rs); err != nil {
				t.Fatal(err)
			}
			st := store.NewMemory()
			defer st.Close()
			s := New(st, events.New(), ModelDefaults{ModelAPIKey: "global-key"})
			checks := s.TestSemanticModels(context.Background(), rs)
			if len(checks) != 2 || !checks[0].OK || !checks[1].OK || embedCalls.Load() != 1 || rerankCalls.Load() != 1 {
				t.Fatalf("checks = %+v; embedding calls %d, reranker calls %d", checks, embedCalls.Load(), rerankCalls.Load())
			}
		})
	}
}

func TestRerankConnectionChangeBypassesCooldown(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer working-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.8}]}`))
	}))
	defer provider.Close()
	ctx := context.Background()
	st := store.NewMemory()
	defer st.Close()
	if err := st.SetSettings(ctx, map[string]string{
		"embedding_url": provider.URL, "embedding_api_key": "bad-key", "reranker_url": provider.URL,
		"reranker_api_key": "bad-key", "reranker_model": "rank-model",
	}); err != nil {
		t.Fatal(err)
	}
	s := New(st, events.New(), ModelDefaults{})
	run := func() bool {
		_, _, _, ok := s.applyRerank(ctx, "handler", nil, []*candidate{{path: "main.go", content: "func handler() {}"}}, []int{0}, false, time.Second)
		return ok
	}
	if run() || run() || calls.Load() != 1 {
		t.Fatal("failed provider must fall back and enter cooldown")
	}
	if err := st.SetSettings(ctx, map[string]string{"reranker_api_key": "working-key"}); err != nil {
		t.Fatal(err)
	}
	s.InvalidateSettingsCache()
	if !run() || calls.Load() != 2 {
		t.Fatal("a new credential must be tried immediately instead of inheriting cooldown")
	}
}

func TestRerankDeploymentDefaults(t *testing.T) {
	for _, tt := range []struct {
		name, url, key, wantURL string
		wantKeys                []string
	}{
		{"legacy global key", "", "", "https://embed.example/v1", []string{"global-key"}},
		{"dedicated default", "https://rank.example/v1", "rank-key", "https://rank.example/v1", []string{"rank-key"}},
		{"anonymous default", "http://local.example/v1", "", "http://local.example/v1", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewMemory()
			defer st.Close()
			if err := st.SetSettings(context.Background(), map[string]string{"reranker_url": "", "reranker_api_key": ""}); err != nil {
				t.Fatal(err)
			}
			s := New(st, events.New(), ModelDefaults{EmbeddingURL: "https://embed.example/v1", ModelAPIKey: "global-key", RerankerURL: tt.url, RerankerAPIKey: tt.key})
			cfg := s.rerankConfig(context.Background())
			if cfg.URL != tt.wantURL || !slices.Equal(cfg.APIKeys, tt.wantKeys) {
				t.Fatal("empty overrides did not restore the expected deployment connection")
			}
		})
	}
}

func TestSemanticProbeReranksWithoutEmbeddingURL(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("anonymous reranker received a credential")
		}
		_, _ = w.Write([]byte(`{"results":[{"index":0,"score":0.9},{"index":1,"score":0.1}]}`))
	}))
	defer provider.Close()
	st := store.NewMemory()
	defer st.Close()
	s := New(st, events.New(), ModelDefaults{ModelAPIKey: "global-key"})
	checks := s.TestSemanticModels(context.Background(), domain.RetrievalSettings{RerankerEnabled: true, RerankerURL: provider.URL + "/rerank", RerankerModel: "rank-model"})
	if len(checks) != 2 || checks[0].OK || !checks[1].OK {
		t.Fatalf("a missing embedding URL must not block an independent reranker probe: %+v", checks)
	}
}

func TestOldRerankFailureDoesNotCoolNewConnection(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var healthyCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer bad-key" {
			close(started)
			<-release
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		healthyCalls.Add(1)
		_, _ = w.Write([]byte(`{"results":[{"index":0,"score":0.8}]}`))
	}))
	defer provider.Close()
	ctx := context.Background()
	st := store.NewMemory()
	defer st.Close()
	if err := st.SetSettings(ctx, map[string]string{"reranker_url": provider.URL, "reranker_api_key": "bad-key", "reranker_model": "rank-model"}); err != nil {
		t.Fatal(err)
	}
	s := New(st, events.New(), ModelDefaults{})
	run := func() bool {
		_, _, _, ok := s.applyRerank(ctx, "handler", nil, []*candidate{{path: "main.go", content: "func handler() {}"}}, []int{0}, false, 5*time.Second)
		return ok
	}
	done := make(chan bool, 1)
	go func() { done <- run() }()
	<-started
	if err := st.SetSettings(ctx, map[string]string{"reranker_api_key": "working-key"}); err != nil {
		close(release)
		t.Fatal(err)
	}
	s.InvalidateSettingsCache()
	ok := run()
	close(release)
	if oldOK := <-done; oldOK || !ok || !run() || healthyCalls.Load() != 2 {
		t.Fatal("an old in-flight failure cooled down the new connection")
	}
}

type pausedRerankSettings struct {
	store.Store
	pauseNext atomic.Bool
	started   chan struct{}
	release   chan struct{}
}

func (p *pausedRerankSettings) GetSettings(ctx context.Context) (map[string]string, error) {
	values, err := p.Store.GetSettings(ctx)
	if p.pauseNext.Swap(false) {
		close(p.started)
		<-p.release
	}
	return values, err
}

func TestOldRerankRequestDoesNotClearNewConnectionCooldown(t *testing.T) {
	var failingCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer new-key" {
			failingCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"index":0,"score":0.8}]}`))
	}))
	defer provider.Close()
	st := &pausedRerankSettings{Store: store.NewMemory(), started: make(chan struct{}), release: make(chan struct{})}
	defer st.Close()
	ctx := context.Background()
	if err := st.SetSettings(ctx, map[string]string{"reranker_url": provider.URL, "reranker_api_key": "old-key", "reranker_model": "rank-model"}); err != nil {
		t.Fatal(err)
	}
	s := New(st, events.New(), ModelDefaults{})
	run := func() bool {
		_, _, _, ok := s.applyRerank(ctx, "handler", nil, []*candidate{{path: "main.go", content: "func handler() {}"}}, []int{0}, false, time.Second)
		return ok
	}
	st.pauseNext.Store(true)
	done := make(chan bool, 1)
	go func() { done <- run() }()
	<-st.started
	if err := st.SetSettings(ctx, map[string]string{"reranker_api_key": "new-key"}); err != nil {
		close(st.release)
		t.Fatal(err)
	}
	s.InvalidateSettingsCache()
	newOK := run()
	close(st.release)
	oldOK := <-done
	laterOK := run()
	if newOK || !oldOK || laterOK || failingCalls.Load() != 1 {
		t.Fatalf("newOK=%v oldOK=%v laterOK=%v failingCalls=%d: an old request cleared the new configuration's cooldown", newOK, oldOK, laterOK, failingCalls.Load())
	}
}
