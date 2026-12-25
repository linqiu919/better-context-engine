package indexer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func expansionService(t *testing.T, limit int, handler http.HandlerFunc) *Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s := New(store.NewMemory(), nil, ModelDefaults{EnhancerURL: srv.URL, EnhancerModel: "test", ExpansionConcurrency: limit})
	t.Cleanup(func() { s.Close(context.Background()) })
	return s
}

func sendTerms(w http.ResponseWriter, finish string) {
	json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": map[string]string{"content": `{"terms":["overflow"],"rerank_query":"handle queue overflow"}`}}}})
}

func TestExpansionSharedAndBounded(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	s := expansionService(t, 1, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			sendTerms(w, "stop")
		case <-r.Context().Done():
		}
	})
	const q = "队列溢出"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fp := s.RetrievalConfigFingerprint(ctx)
	first := s.startTermExpand(ctx, q)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no provider request")
	}
	cancel()
	second := s.startTermExpand(t.Context(), q)
	select {
	case v := <-s.startTermExpand(t.Context(), "另一问题"):
		if len(v.Terms) > 0 {
			t.Fatal("unexpected expansion when saturated")
		}
	case <-time.After(time.Second):
		t.Fatal("saturated request queued")
	}
	close(release)
	for _, ch := range []<-chan queryExpansion{first, second, s.startTermExpand(t.Context(), q)} {
		if e := <-ch; len(e.Terms) != 1 || e.RerankQuery != "handle queue overflow" {
			t.Fatalf("missing result: %+v", e)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d provider requests", calls.Load())
	}
	if s.RetrievalConfigFingerprint(t.Context()) != fp {
		t.Fatal("late result invalidated Redis fingerprint")
	}
	if e := <-s.startTermExpand(withoutQueryLLM(t.Context()), q); len(e.Terms) > 0 {
		t.Fatal("skipped request used cache")
	}
	s.InvalidateSettingsCache()
	<-s.startTermExpand(t.Context(), q)
	if calls.Load() != 2 {
		t.Fatal("settings did not invalidate cache")
	}
}

func TestExpansionInvalidatedDuringFlight(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	s := expansionService(t, 1, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		sendTerms(w, "stop")
	})
	ch := s.startTermExpand(t.Context(), "队列")
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("no request")
	}
	s.InvalidateSettingsCache()
	close(release)
	<-ch
	<-s.startTermExpand(t.Context(), "队列")
	if calls.Load() != 2 {
		t.Fatal("stale response entered cache")
	}
}

func TestExpansionRetriesFailures(t *testing.T) {
	var calls atomic.Int32
	s := expansionService(t, 1, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			http.Error(w, "busy", 429)
		case 2:
			io.WriteString(w, `{"choices":[{"message":{"content":"{}"}}]}`)
		case 3:
			sendTerms(w, "length")
		default:
			sendTerms(w, "stop")
		}
	})
	for i := range 5 {
		e := <-s.startTermExpand(t.Context(), "队列")
		if i >= 3 && e.RerankQuery == "" {
			t.Fatal("missing complete response")
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("got %d calls, want 4", calls.Load())
	}
}

func TestExpansionCancellation(t *testing.T) {
	for _, limit := range []int{0, 1} {
		started := make(chan struct{})
		s := expansionService(t, limit, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			close(started)
			<-r.Context().Done()
		})
		ctx, cancel := context.WithCancel(t.Context())
		ch := s.startTermExpand(ctx, "队列")
		select {
		case <-started:
		case <-time.After(time.Second):
			cancel()
			t.Fatal("no provider request")
		}
		if limit == 0 {
			cancel()
		} else {
			s.Close(t.Context())
		}
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Error("provider request still running")
		}
		cancel()
	}
}

// Compare the same expansion arriving before first rerank with a warm lookup.
// Keep the fixture lexical so ranking is reproducible without API credentials.
func TestExpansionRankingReplay(t *testing.T) {
	var calls atomic.Int32
	s := expansionService(t, 1, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		sendTerms(w, "stop")
	})
	files := []domain.RepositoryFile{
		{Path: "queue.go", BlobName: "q", Content: "package app\nfunc overflow() {}"},
		{Path: "config.go", BlobName: "c", Content: "package app\nfunc defaults() {}"},
		{Path: "auth.go", BlobName: "a", Content: "package app\nfunc login() {}"},
	}
	const query = "队列溢出"
	rank := func() []string {
		expansion := <-s.startTermExpand(t.Context(), query)
		ready := make(chan queryExpansion, 1)
		ready <- expansion
		result := s.searchWith(withoutQueryLLM(t.Context()), query, files, 0, nil, ready, time.Time{})
		var paths []string
		for _, hit := range result.Hits {
			paths = append(paths, hit.Path)
		}
		return paths
	}
	fresh, warm := rank(), rank()
	if len(fresh) == 0 || fresh[0] != "queue.go" || !slices.Equal(fresh, warm) || calls.Load() != 1 {
		t.Fatalf("fresh=%v warm=%v calls=%d", fresh, warm, calls.Load())
	}
}
