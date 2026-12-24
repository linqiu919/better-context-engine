package indexer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/store"
)

func TestLateExpansionSurvivesSearchCancellation(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		writeExpansion(t, w, `{"terms":["queue","overflow"],"rerank_query":"handle a full queue"}`)
	}))
	defer srv.Close()
	s := New(store.NewMemory(), nil, ModelDefaults{EnhancerModel: "test", EnhancerURL: srv.URL})
	defer s.Close(context.Background())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const q = "队列满了怎么办"
	first := s.startTermExpand(ctx, q)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("request did not start")
	}
	cancel()
	second := s.startTermExpand(t.Context(), q)
	close(release)
	for _, ch := range []<-chan queryExpansion{first, second, s.startTermExpand(t.Context(), q)} {
		if e := <-ch; len(e.Terms) != 2 || e.RerankQuery != "handle a full queue" {
			t.Fatalf("missing expansion: %+v", e)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected a single upstream request, got %d", calls.Load())
	}
	s.InvalidateSettingsCache()
	<-s.startTermExpand(t.Context(), q)
	if calls.Load() != 2 {
		t.Fatal("invalidation did not refresh expansion")
	}
}

func writeExpansion(t *testing.T, w http.ResponseWriter, content string) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}, "finish_reason": "stop"}}}); err != nil {
		t.Error(err)
	}
}

func TestFailedExpansionRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeExpansion(t, w, "{}")
			return
		}
		writeExpansion(t, w, `{"terms":["queue"]}`)
	}))
	defer srv.Close()
	s := New(store.NewMemory(), nil, ModelDefaults{EnhancerModel: "test", EnhancerURL: srv.URL})
	defer s.Close(context.Background())
	const q = "队列满了怎么办"
	first := <-s.startTermExpand(t.Context(), q)
	if !first.failed {
		t.Fatal("empty expansion marked successful")
	}
	if retry := <-s.startTermExpand(t.Context(), q); retry.failed || retry.cached || len(retry.Terms) != 1 {
		t.Fatalf("bad retry: %+v", retry)
	}
	if hit := <-s.startTermExpand(t.Context(), q); !hit.cached || calls.Load() != 2 {
		t.Fatal("expected cached expansion")
	}
}

func TestExpansionSettingsChangeSearchFingerprint(t *testing.T) {
	st := store.NewMemory()
	s := New(st, nil, ModelDefaults{EnhancerModel: "model-a", EnhancerURL: "https://example.com"})
	defer s.Close(context.Background())
	before := s.RetrievalConfigFingerprint(t.Context())
	if err := st.SetSettings(t.Context(), map[string]string{"enhancer_model": "model-b"}); err != nil {
		t.Fatal(err)
	}
	s.InvalidateSettingsCache()
	if before == s.RetrievalConfigFingerprint(t.Context()) {
		t.Fatal("changed enhancer reused previous result cache key")
	}
}

func TestExpansionStageCacheEligibility(t *testing.T) {
	s := New(store.NewMemory(), nil, ModelDefaults{})
	defer s.Close(context.Background())
	for _, tc := range []struct {
		name                     string
		expansion                *queryExpansion
		incomplete, used, cached bool
	}{
		{"pending", nil, true, false, false},
		{"failed", &queryExpansion{failed: true}, true, false, false},
		{"disabled", &queryExpansion{}, false, false, false},
		{"cached", &queryExpansion{Terms: []string{"queue"}, cached: true}, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := make(chan queryExpansion, 1)
			if tc.expansion != nil {
				ch <- *tc.expansion
			}
			got := s.searchWith(t.Context(), "queue", nil, 0, nil, ch, time.Time{}).Stages
			if got.ExpandIncomplete != tc.incomplete || got.ExpandUsed != tc.used || got.ExpandCached != tc.cached {
				t.Fatalf("unexpected expansion state: %+v", got)
			}
		})
	}
}
