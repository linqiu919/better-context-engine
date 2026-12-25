package indexer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type spyVectorStore struct {
	inner store.VectorStore

	mu          sync.Mutex
	putCalls    int
	getCalls    [][]string
	missingCall int
	scoreCalls  int
	topCalls    int
}

func (v *spyVectorStore) PutEmbeddings(ctx context.Context, embeddings []domain.ChunkEmbedding) error {
	v.mu.Lock()
	v.putCalls++
	v.mu.Unlock()
	return v.inner.PutEmbeddings(ctx, embeddings)
}

func (v *spyVectorStore) EmbeddingsByChunkIDs(ctx context.Context, chunkIDs []string, modelID string) (map[string][]float32, error) {
	v.mu.Lock()
	v.getCalls = append(v.getCalls, slices.Clone(chunkIDs))
	v.mu.Unlock()
	return v.inner.EmbeddingsByChunkIDs(ctx, chunkIDs, modelID)
}

func (v *spyVectorStore) BlobsMissingEmbeddings(ctx context.Context, modelID string, dims, limit int) ([]string, error) {
	v.mu.Lock()
	v.missingCall++
	v.mu.Unlock()
	return v.inner.BlobsMissingEmbeddings(ctx, modelID, dims, limit)
}

func (v *spyVectorStore) VectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32) (map[string]float64, error) {
	v.mu.Lock()
	v.scoreCalls++
	v.mu.Unlock()
	return v.inner.VectorScores(ctx, chunks, modelID, query)
}

func (v *spyVectorStore) TopVectorBlobs(ctx context.Context, names []string, modelID string, query []float32, k int) ([]string, error) {
	v.mu.Lock()
	v.topCalls++
	v.mu.Unlock()
	return v.inner.TopVectorBlobs(ctx, names, modelID, query, k)
}

type spyCoarseVectorStore struct {
	*spyVectorStore
	coarseCalls int
	coarseFn    func(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32, n int) (map[string]float64, []string, error)
}

func (v *spyCoarseVectorStore) CoarseVectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32, n int) (map[string]float64, []string, error) {
	v.mu.Lock()
	v.coarseCalls++
	fn := v.coarseFn
	v.mu.Unlock()
	if fn != nil {
		return fn(ctx, chunks, modelID, query, n)
	}
	scores, err := v.inner.VectorScores(ctx, chunks, modelID, query)
	return scores, nil, err
}

func newStubEmbeddingServer(t *testing.T, vec []float32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		data := make([]item, len(req.Input))
		for i := range req.Input {
			data[i] = item{Index: i, Embedding: vec}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNewDefaultsVectorsToStore(t *testing.T) {
	st := store.NewMemory()
	svc := New(st, events.New(), ModelDefaults{})
	if svc.vectors != st {
		t.Fatal("expected New to default vectors to st")
	}
}

func TestVectorStoreRoutingModes(t *testing.T) {
	ctx := context.Background()
	chunks := []domain.Chunk{
		{ID: "b1:0", BlobName: "b1", Seq: 0, ContentHash: "h1"},
		{ID: "b2:0", BlobName: "b2", Seq: 0, ContentHash: "h2"},
	}

	t.Run("on mode routes to CoarseVectorScorer and skips missing lookup", func(t *testing.T) {
		st := store.NewMemory()
		now := time.Now()
		if err := st.PutBlobWithChunks(ctx, domain.Blob{Name: "b1", Path: "a.go", Content: "alpha", CreatedAt: now}, chunks[:1], nil); err != nil {
			t.Fatal(err)
		}
		if err := st.PutBlobWithChunks(ctx, domain.Blob{Name: "b2", Path: "b.go", Content: "beta", CreatedAt: now}, chunks[1:], nil); err != nil {
			t.Fatal(err)
		}
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "h1", ModelID: "m", Dims: 2, Vector: []float32{1, 0}},
			{ChunkID: "b2:0", ContentHash: "h2", ModelID: "m", Dims: 2, Vector: []float32{0, 1}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSettings(ctx, map[string]string{"vector_coarse_mode": "on"}); err != nil {
			t.Fatal(err)
		}
		spy := &spyCoarseVectorStore{
			spyVectorStore: &spyVectorStore{inner: st},
			coarseFn: func(_ context.Context, _ []domain.Chunk, _ string, _ []float32, _ int) (map[string]float64, []string, error) {
				return map[string]float64{"b1:0": 0.9}, []string{"b2:0"}, nil
			},
		}
		svc := New(st, events.New(), ModelDefaults{})
		svc.vectors = spy

		scores, skipped, err := svc.vectorScores(ctx, chunks, "m", []float32{1, 0})
		if err != nil {
			t.Fatal(err)
		}
		if spy.coarseCalls != 1 || spy.scoreCalls != 0 {
			t.Fatalf("expected coarse=1 exact=0, got coarse=%d exact=%d", spy.coarseCalls, spy.scoreCalls)
		}
		if scores["b1:0"] != 0.9 || !slices.Equal(skipped, []string{"b2:0"}) {
			t.Fatalf("unexpected coarse result: scores=%v skipped=%v", scores, skipped)
		}

		// semanticRank must not treat coarse-skipped IDs as missing embeddings.
		cands := []*candidate{
			{chunk: chunks[0], path: "a.go", content: "alpha"},
			{chunk: chunks[1], path: "b.go", content: "beta"},
		}
		lexDone := make(chan struct{})
		close(lexDone)
		rank, degraded, _ := svc.semanticRank(ctx, queryEmbedResult{ok: true, cfg: EmbeddingConfig{Model: "m"}, vec: []float32{1, 0}}, cands, time.Now().Add(time.Second), lexDone)
		if degraded || len(rank) != 1 || rank[0] != 0 {
			t.Fatalf("unexpected semanticRank result: rank=%v degraded=%v", rank, degraded)
		}
		if len(spy.getCalls) != 0 {
			t.Fatalf("expected coarse-skipped chunk not to trigger EmbeddingsByChunkIDs, got %v", spy.getCalls)
		}
	})

	t.Run("off mode routes to VectorScores", func(t *testing.T) {
		st := store.NewMemory()
		now := time.Now()
		if err := st.PutBlobWithChunks(ctx, domain.Blob{Name: "b1", Path: "a.go", Content: "alpha", CreatedAt: now}, chunks[:1], nil); err != nil {
			t.Fatal(err)
		}
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "h1", ModelID: "m", Dims: 2, Vector: []float32{1, 0}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSettings(ctx, map[string]string{"vector_coarse_mode": "off"}); err != nil {
			t.Fatal(err)
		}
		spy := &spyCoarseVectorStore{spyVectorStore: &spyVectorStore{inner: st}}
		svc := New(st, events.New(), ModelDefaults{})
		svc.vectors = spy

		scores, skipped, err := svc.vectorScores(ctx, chunks, "m", []float32{1, 0})
		if err != nil {
			t.Fatal(err)
		}
		if spy.coarseCalls != 0 || spy.scoreCalls != 1 {
			t.Fatalf("expected coarse=0 exact=1, got coarse=%d exact=%d", spy.coarseCalls, spy.scoreCalls)
		}
		if len(skipped) != 0 || scores["b1:0"] != 1 {
			t.Fatalf("unexpected exact result: scores=%v skipped=%v", scores, skipped)
		}
	})

	t.Run("shadow mode returns exact scores and runs CoarseVectorScorer asynchronously", func(t *testing.T) {
		st := store.NewMemory()
		now := time.Now()
		total := MinVectorCoarseN + 1
		shadowChunks := make([]domain.Chunk, total)
		puts := make([]domain.ChunkEmbedding, total)
		for i := range total {
			id := fmt.Sprintf("bs:%d", i)
			hash := fmt.Sprintf("hs_%d", i)
			shadowChunks[i] = domain.Chunk{ID: id, BlobName: "bs", Seq: i, ContentHash: hash}
			puts[i] = domain.ChunkEmbedding{ChunkID: id, ContentHash: hash, ModelID: "m", Dims: 2, Vector: []float32{1, 0}}
		}
		if err := st.PutBlobWithChunks(ctx, domain.Blob{Name: "bs", Path: "s.go", Content: "shadow", CreatedAt: now}, shadowChunks, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.PutEmbeddings(ctx, puts); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSettings(ctx, map[string]string{
			"vector_coarse_mode": "shadow",
			"vector_coarse_n":    fmt.Sprintf("%d", MinVectorCoarseN),
		}); err != nil {
			t.Fatal(err)
		}

		releaseCoarse := make(chan struct{})
		coarseErrCh := make(chan error, 1)
		spy := &spyCoarseVectorStore{
			spyVectorStore: &spyVectorStore{inner: st},
			coarseFn: func(ctx context.Context, _ []domain.Chunk, _ string, _ []float32, _ int) (map[string]float64, []string, error) {
				select {
				case <-releaseCoarse:
					coarseErrCh <- nil
				case <-ctx.Done():
					coarseErrCh <- fmt.Errorf("shadow coarse context expired before release: %w", ctx.Err())
				}
				return map[string]float64{"bs:0": 0.123}, []string{"bs:1"}, nil
			},
		}
		svc := New(st, events.New(), ModelDefaults{})
		svc.vectors = spy

		type vectorScoresResult struct {
			scores  map[string]float64
			skipped []string
			err     error
		}
		resCh := make(chan vectorScoresResult, 1)
		go func() {
			scores, skipped, err := svc.vectorScores(ctx, shadowChunks, "m", []float32{1, 0})
			resCh <- vectorScoresResult{scores: scores, skipped: skipped, err: err}
		}()

		// Wait well below the 15s shadow timeout so synchronous execution fails
		// loudly instead of slipping past after ctx.Done().
		var res vectorScoresResult
		select {
		case res = <-resCh:
		case <-time.After(2 * time.Second):
			close(releaseCoarse)
			t.Fatal("vectorScores blocked waiting for shadow CoarseVectorScores")
		}
		if res.err != nil {
			close(releaseCoarse)
			t.Fatal(res.err)
		}
		// Assert exact results before releasing the blocked coarse goroutine so
		// result overwrite would fail immediately.
		if len(res.skipped) != 0 || len(res.scores) != total || res.scores["bs:0"] != 1 {
			close(releaseCoarse)
			t.Fatalf("expected exact scores for all %d chunks (bs:0=1) with no skipped IDs, got len=%d bs:0=%v skipped=%v", total, len(res.scores), res.scores["bs:0"], res.skipped)
		}
		if spy.scoreCalls != 1 {
			close(releaseCoarse)
			t.Fatalf("expected VectorScores called once synchronously, got %d", spy.scoreCalls)
		}
		close(releaseCoarse)
		select {
		case err := <-coarseErrCh:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for async shadow CoarseVectorScores call")
		}
		spy.mu.Lock()
		cc := spy.coarseCalls
		spy.mu.Unlock()
		if cc != 1 {
			t.Fatalf("expected CoarseVectorScores called once asynchronously, got %d", cc)
		}
	})

	t.Run("VectorStore without CoarseVectorScorer uses VectorScores in on mode", func(t *testing.T) {
		st := store.NewMemory()
		now := time.Now()
		if err := st.PutBlobWithChunks(ctx, domain.Blob{Name: "b1", Path: "a.go", Content: "alpha", CreatedAt: now}, chunks[:1], nil); err != nil {
			t.Fatal(err)
		}
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "h1", ModelID: "m", Dims: 2, Vector: []float32{1, 0}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSettings(ctx, map[string]string{"vector_coarse_mode": "on"}); err != nil {
			t.Fatal(err)
		}
		spy := &spyVectorStore{inner: st}
		svc := New(st, events.New(), ModelDefaults{})
		svc.vectors = spy

		scores, skipped, err := svc.vectorScores(ctx, chunks, "m", []float32{1, 0})
		if err != nil {
			t.Fatal(err)
		}
		if spy.scoreCalls != 1 || len(skipped) != 0 || scores["b1:0"] != 1 {
			t.Fatalf("unexpected fallback result: scoreCalls=%d scores=%v skipped=%v", spy.scoreCalls, scores, skipped)
		}
	})
}

func TestVectorStoreRoutingInlineBackfill(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	blob := domain.Blob{Name: "bi", Path: "internal/inline.go", Content: "package internal\nfunc Inline() {}\n", CreatedAt: time.Now()}
	chunk := domain.Chunk{ID: "bi:0", BlobName: "bi", Seq: 0, Symbol: "Inline", StartLine: 1, EndLine: 2, ContentHash: "hi1"}
	if err := st.PutBlobWithChunks(ctx, blob, []domain.Chunk{chunk}, nil); err != nil {
		t.Fatal(err)
	}

	embedSrv := newStubEmbeddingServer(t, []float32{1, 0})
	spy := &spyVectorStore{inner: st}
	// Leave ModelDefaults empty so the async backfill triggered after inline
	// writes is a no-op and cannot race EmbeddingsByChunkIDs call counts.
	svc := New(st, events.New(), ModelDefaults{})
	svc.vectors = spy

	cands := []*candidate{{chunk: chunk, path: blob.Path, content: blob.Content}}
	lexDone := make(chan struct{})
	close(lexDone)
	rank, degraded, _ := svc.semanticRank(ctx, queryEmbedResult{
		ok:  true,
		cfg: EmbeddingConfig{Provider: "openai", URL: embedSrv.URL, Model: "test-model"},
		vec: []float32{1, 0},
	}, cands, time.Now().Add(5*time.Second), lexDone)
	if degraded || len(rank) != 1 || rank[0] != 0 {
		t.Fatalf("unexpected semanticRank result: rank=%v degraded=%v", rank, degraded)
	}
	spy.mu.Lock()
	scoreCalls, getCalls, putCalls := spy.scoreCalls, len(spy.getCalls), spy.putCalls
	spy.mu.Unlock()
	if scoreCalls != 1 || getCalls != 1 || putCalls != 1 {
		t.Fatalf("expected inline backfill through vectors (score=1 get=1 put=1), got score=%d get=%d put=%d", scoreCalls, getCalls, putCalls)
	}
	gotVecs, err := st.EmbeddingsByChunkIDs(ctx, []string{"bi:0"}, "test-model")
	if err != nil || len(gotVecs["bi:0"]) != 2 {
		t.Fatalf("expected inline embedding persisted in store, got %v err=%v", gotVecs, err)
	}
}

func TestVectorStoreRoutingPrefilterAndEmbeddingPipeline(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	spy := &spyVectorStore{inner: st}

	blob := domain.Blob{Name: "b1", Path: "internal/auth/service.go", Content: "package auth\nfunc Auth() {}\n", CreatedAt: time.Now()}
	chunk := domain.Chunk{ID: "b1:0", BlobName: "b1", Seq: 0, Symbol: "Auth", StartLine: 1, EndLine: 2, ContentHash: "h1"}
	if err := st.PutBlobWithChunks(ctx, blob, []domain.Chunk{chunk}, nil); err != nil {
		t.Fatal(err)
	}

	embedSrv := newStubEmbeddingServer(t, []float32{1, 0})
	svc := New(st, events.New(), ModelDefaults{
		EmbeddingProvider: "openai",
		EmbeddingURL:      embedSrv.URL,
		EmbeddingModel:    "test-model",
	})
	svc.vectors = spy

	// drainMissingEmbeddings routes BlobsMissingEmbeddings, EmbeddingsByChunkIDs, and PutEmbeddings through s.vectors.
	svc.drainMissingEmbeddings()
	if spy.missingCall == 0 || len(spy.getCalls) == 0 || spy.putCalls == 0 {
		t.Fatalf("expected drainMissingEmbeddings to hit vector store, got missing=%d get=%d put=%d", spy.missingCall, len(spy.getCalls), spy.putCalls)
	}
	gotVecs, err := st.EmbeddingsByChunkIDs(ctx, []string{"b1:0"}, "test-model")
	if err != nil || len(gotVecs["b1:0"]) != 2 {
		t.Fatalf("expected embedding persisted in store, got %v err=%v", gotVecs, err)
	}

	// prefilterBlobNames routes TopVectorBlobs through s.vectors.
	embedCh := make(chan queryEmbedResult, 1)
	embedCh <- queryEmbedResult{ok: true, cfg: EmbeddingConfig{Model: "test-model"}, vec: []float32{1, 0}}
	subset, found, _, _ := svc.prefilterBlobNames(ctx, "auth service", []string{"b1"}, map[string]int{"b1": 1}, embedCh, time.Now().Add(5*time.Second), 0)
	if spy.topCalls != 1 {
		t.Fatalf("expected TopVectorBlobs to be called once on vector store, got %d", spy.topCalls)
	}
	if found != 1 || !slices.Equal(subset, []string{"b1"}) {
		t.Fatalf("unexpected prefilter result: subset=%v found=%d", subset, found)
	}
}
