package storetest

import (
	"context"
	"slices"
	"testing"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// RunVectorContract verifies store.VectorStore (and optional store.CoarseVectorScorer)
// behavior against any store backend.
func RunVectorContract(t *testing.T, newStore Factory) {
	t.Helper()

	t.Run("PutEmbeddingsAndEmbeddingsByChunkIDs", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		// Empty batch is a no-op.
		if err := st.PutEmbeddings(ctx, nil); err != nil {
			t.Fatalf("PutEmbeddings(nil): %v", err)
		}
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{}); err != nil {
			t.Fatalf("PutEmbeddings(empty): %v", err)
		}
		if got, err := st.EmbeddingsByChunkIDs(ctx, nil, "model-a"); err != nil || len(got) != 0 {
			t.Fatalf("EmbeddingsByChunkIDs(nil): got=%v err=%v", got, err)
		}

		// Chunk IDs follow production "<blobName>:<seq>" format so cache
		// invalidation paths (e.g. Postgres pgcache) can resolve owning blobs.
		cHash1 := domain.Chunk{ID: "b1:0", BlobName: "b1", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "hash_shared"}
		cHash2 := domain.Chunk{ID: "b2:0", BlobName: "b2", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "hash_shared"}
		cLegacy := domain.Chunk{ID: "b1:1", BlobName: "b1", Seq: 1, StartLine: 3, EndLine: 4}
		cMissing := domain.Chunk{ID: "b1:2", BlobName: "b1", Seq: 2, StartLine: 5, EndLine: 6, ContentHash: "hash_missing"}

		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b1", Path: "a.go", Content: "a", CreatedAt: now}, []domain.Chunk{cHash1, cLegacy, cMissing}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b2", Path: "b.go", Content: "b", CreatedAt: now}, []domain.Chunk{cHash2}, nil)

		// Note: Memory and Postgres currently differ on invalid-vector rejection
		// and returned-slice cloning, so this shared contract verifies their
		// common guaranteed behavior only.
		//
		// Dual-track storage: hashed chunks share one vector, legacy stores per chunk ID.
		err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "hash_shared", ModelID: "model-a", Dims: 2, Vector: []float32{0.6, 0.8}},
			{ChunkID: "b1:1", ModelID: "model-a", Dims: 2, Vector: []float32{1, 0}},
			{ChunkID: "b1:1", ModelID: "model-b", Dims: 2, Vector: []float32{0, 1}},
		})
		if err != nil {
			t.Fatalf("PutEmbeddings valid: %v", err)
		}

		gotA, err := st.EmbeddingsByChunkIDs(ctx, []string{"b1:0", "b2:0", "b1:1", "b1:2", "nonexistent"}, "model-a")
		if err != nil {
			t.Fatalf("EmbeddingsByChunkIDs(model-a): %v", err)
		}
		if len(gotA) != 3 {
			t.Fatalf("expected 3 vectors for model-a, got %v", gotA)
		}
		for _, id := range []string{"b1:0", "b2:0"} {
			if len(gotA[id]) != 2 || !approxEqual(float64(gotA[id][0]), 0.6, 1e-5) || !approxEqual(float64(gotA[id][1]), 0.8, 1e-5) {
				t.Fatalf("unexpected shared vector for %s: %v", id, gotA[id])
			}
		}
		if len(gotA["b1:1"]) != 2 || !approxEqual(float64(gotA["b1:1"][0]), 1, 1e-5) || !approxEqual(float64(gotA["b1:1"][1]), 0, 1e-5) {
			t.Fatalf("unexpected legacy vector for b1:1: %v", gotA["b1:1"])
		}

		// Model isolation.
		gotB, err := st.EmbeddingsByChunkIDs(ctx, []string{"b1:0", "b1:1"}, "model-b")
		if err != nil {
			t.Fatalf("EmbeddingsByChunkIDs(model-b): %v", err)
		}
		if len(gotB) != 1 || len(gotB["b1:1"]) != 2 || !approxEqual(float64(gotB["b1:1"][1]), 1, 1e-5) {
			t.Fatalf("unexpected model-b vectors: %v", gotB)
		}

		// Upsert replaces existing vector including dimensions.
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "hash_shared", ModelID: "model-a", Dims: 3, Vector: []float32{1, 0, 0}},
		}); err != nil {
			t.Fatalf("PutEmbeddings upsert: %v", err)
		}
		gotUpsert, err := st.EmbeddingsByChunkIDs(ctx, []string{"b1:0", "b2:0"}, "model-a")
		if err != nil {
			t.Fatalf("EmbeddingsByChunkIDs after upsert: %v", err)
		}
		if len(gotUpsert["b1:0"]) != 3 || len(gotUpsert["b2:0"]) != 3 {
			t.Fatalf("expected updated 3-dim vector for both shared chunks, got %v", gotUpsert)
		}
	})

	t.Run("VectorScores", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		cHash1 := domain.Chunk{ID: "b1:0", BlobName: "b1", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "vs_shared"}
		cHash2 := domain.Chunk{ID: "b2:0", BlobName: "b2", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "vs_shared"}
		cLegacy := domain.Chunk{ID: "b1:1", BlobName: "b1", Seq: 1, StartLine: 3, EndLine: 4}
		cWrongDim := domain.Chunk{ID: "b1:2", BlobName: "b1", Seq: 2, StartLine: 5, EndLine: 6, ContentHash: "vs_dim3"}
		cOtherModel := domain.Chunk{ID: "b1:3", BlobName: "b1", Seq: 3, StartLine: 7, EndLine: 8, ContentHash: "vs_other"}
		cUnembedded := domain.Chunk{ID: "b1:4", BlobName: "b1", Seq: 4, StartLine: 9, EndLine: 10, ContentHash: "vs_none"}

		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b1", Path: "a.go", Content: "a", CreatedAt: now}, []domain.Chunk{cHash1, cLegacy, cWrongDim, cOtherModel, cUnembedded}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b2", Path: "b.go", Content: "b", CreatedAt: now}, []domain.Chunk{cHash2}, nil)

		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "vs_shared", ModelID: "model-a", Dims: 2, Vector: []float32{0.6, 0.8}},
			{ChunkID: "b1:1", ModelID: "model-a", Dims: 2, Vector: []float32{1, 0}},
			{ChunkID: "b1:2", ContentHash: "vs_dim3", ModelID: "model-a", Dims: 3, Vector: []float32{1, 0, 0}},
			{ChunkID: "b1:3", ContentHash: "vs_other", ModelID: "model-b", Dims: 2, Vector: []float32{1, 0}},
		}); err != nil {
			t.Fatalf("PutEmbeddings: %v", err)
		}

		// Empty inputs return empty map without error.
		if got, err := st.VectorScores(ctx, nil, "model-a", []float32{1, 0}); err != nil || len(got) != 0 {
			t.Fatalf("VectorScores(nil chunks): got=%v err=%v", got, err)
		}
		if got, err := st.VectorScores(ctx, []domain.Chunk{cHash1}, "model-a", nil); err != nil || len(got) != 0 {
			t.Fatalf("VectorScores(nil query): got=%v err=%v", got, err)
		}

		scores, err := st.VectorScores(ctx, []domain.Chunk{cHash1, cHash2, cLegacy, cWrongDim, cOtherModel, cUnembedded}, "model-a", []float32{0.5, 0.5})
		if err != nil {
			t.Fatalf("VectorScores: %v", err)
		}
		if len(scores) != 3 {
			t.Fatalf("expected 3 scores (shared fan-out + legacy), got %v", scores)
		}
		if !approxEqual(scores["b1:0"], 0.7, 1e-5) || !approxEqual(scores["b2:0"], 0.7, 1e-5) {
			t.Fatalf("unexpected fan-out scores: %v", scores)
		}
		if !approxEqual(scores["b1:1"], 0.5, 1e-5) {
			t.Fatalf("unexpected legacy score: %v", scores)
		}
	})

	t.Run("TopVectorBlobs", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		// Sign-separated unit vectors so exact dot product and 1-bit binary-quantized
		// sketch Hamming distance strictly agree on order.
		query := []float32{0.5, 0.5, 0.5, 0.5}
		vecBest := []float32{0.5, 0.5, 0.5, 0.5}      // dot=1.0, hamming=0
		vecMid := []float32{0.5, 0.5, -0.5, -0.5}     // dot=0.0, hamming=2
		vecWorst := []float32{-0.5, -0.5, -0.5, -0.5} // dot=-1.0, hamming=4

		// Put best vector on the second head chunk (seq=1) to verify best-head
		// selection rather than checking seq=0 alone.
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "best", Path: "best.go", Content: "b", CreatedAt: now}, []domain.Chunk{
			{ID: "best:0", BlobName: "best", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "tb_h_worst"},
			{ID: "best:1", BlobName: "best", Seq: 1, StartLine: 3, EndLine: 4, ContentHash: "tb_h_best"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "best_single", Path: "best_single.go", Content: "bs", CreatedAt: now}, []domain.Chunk{
			{ID: "best_single:0", BlobName: "best_single", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "tb_h_best"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "mid_legacy", Path: "mid.go", Content: "m", CreatedAt: now}, []domain.Chunk{
			{ID: "mid_legacy:3", BlobName: "mid_legacy", Seq: 3, StartLine: 1, EndLine: 2},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "worst", Path: "worst.go", Content: "w", CreatedAt: now}, []domain.Chunk{
			{ID: "worst:0", BlobName: "worst", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "tb_h_worst"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "tail_only", Path: "tail.go", Content: "t", CreatedAt: now}, []domain.Chunk{
			{ID: "tail_only:4", BlobName: "tail_only", Seq: 4, StartLine: 1, EndLine: 2, ContentHash: "tb_h_best"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "wrong_dim", Path: "dim.go", Content: "d", CreatedAt: now}, []domain.Chunk{
			{ID: "wrong_dim:0", BlobName: "wrong_dim", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "tb_h_dim"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "wrong_model", Path: "mod.go", Content: "x", CreatedAt: now}, []domain.Chunk{
			{ID: "wrong_model:0", BlobName: "wrong_model", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "tb_h_mod"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "unembedded", Path: "unemb.go", Content: "u", CreatedAt: now}, []domain.Chunk{
			{ID: "unembedded:0", BlobName: "unembedded", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "tb_h_none"},
		}, nil)

		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "best:1", ContentHash: "tb_h_best", ModelID: "model-a", Dims: 4, Vector: vecBest},
			{ChunkID: "mid_legacy:3", ModelID: "model-a", Dims: 4, Vector: vecMid},
			{ChunkID: "worst:0", ContentHash: "tb_h_worst", ModelID: "model-a", Dims: 4, Vector: vecWorst},
			{ChunkID: "wrong_dim:0", ContentHash: "tb_h_dim", ModelID: "model-a", Dims: 2, Vector: []float32{1, 0}},
			{ChunkID: "wrong_model:0", ContentHash: "tb_h_mod", ModelID: "model-b", Dims: 4, Vector: vecBest},
		}); err != nil {
			t.Fatalf("PutEmbeddings: %v", err)
		}

		// Empty / non-positive guards.
		if got, err := st.TopVectorBlobs(ctx, nil, "model-a", query, 5); err != nil || len(got) != 0 {
			t.Fatalf("TopVectorBlobs(nil names): got=%v err=%v", got, err)
		}
		if got, err := st.TopVectorBlobs(ctx, []string{"best"}, "model-a", nil, 5); err != nil || len(got) != 0 {
			t.Fatalf("TopVectorBlobs(nil query): got=%v err=%v", got, err)
		}
		if got, err := st.TopVectorBlobs(ctx, []string{"best"}, "model-a", query, 0); err != nil || len(got) != 0 {
			t.Fatalf("TopVectorBlobs(k=0): got=%v err=%v", got, err)
		}

		// Shuffled input order differs from expected ranking to catch order-preserving stubs.
		all := []string{"unembedded", "wrong_model", "worst", "tail_only", "mid_legacy", "wrong_dim", "best"}
		top, err := st.TopVectorBlobs(ctx, all, "model-a", query, 10)
		if err != nil {
			t.Fatalf("TopVectorBlobs: %v", err)
		}
		want := []string{"best", "mid_legacy", "worst"}
		if !slices.Equal(top, want) {
			t.Fatalf("TopVectorBlobs got %v, want %v", top, want)
		}

		// Inverting the query over single-chunk files reverses the ranking.
		negQuery := []float32{-0.5, -0.5, -0.5, -0.5}
		inverted, err := st.TopVectorBlobs(ctx, []string{"best_single", "mid_legacy", "worst"}, "model-a", negQuery, 10)
		if err != nil {
			t.Fatalf("TopVectorBlobs(inverted): %v", err)
		}
		wantInverted := []string{"worst", "mid_legacy", "best_single"}
		if !slices.Equal(inverted, wantInverted) {
			t.Fatalf("TopVectorBlobs(inverted) got %v, want %v", inverted, wantInverted)
		}

		// Respects k limit and candidate name restriction.
		top2, err := st.TopVectorBlobs(ctx, all, "model-a", query, 2)
		if err != nil {
			t.Fatalf("TopVectorBlobs(k=2): %v", err)
		}
		if !slices.Equal(top2, []string{"best", "mid_legacy"}) {
			t.Fatalf("TopVectorBlobs(k=2) got %v", top2)
		}
		subset, err := st.TopVectorBlobs(ctx, []string{"worst", "mid_legacy"}, "model-a", query, 5)
		if err != nil {
			t.Fatalf("TopVectorBlobs(subset): %v", err)
		}
		if !slices.Equal(subset, []string{"mid_legacy", "worst"}) {
			t.Fatalf("TopVectorBlobs(subset) got %v", subset)
		}
	})

	t.Run("BlobsMissingEmbeddings", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		now := baseTime()

		mustPutBlobWithChunks(t, st, domain.Blob{Name: "complete_blob", Path: "c.go", Content: "c", CreatedAt: now}, []domain.Chunk{
			{ID: "complete_blob:0", BlobName: "complete_blob", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "bm_h_done"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "partial_blob", Path: "p.go", Content: "p", CreatedAt: now}, []domain.Chunk{
			{ID: "partial_blob:0", BlobName: "partial_blob", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "bm_h_part_done"},
			{ID: "partial_blob:1", BlobName: "partial_blob", Seq: 1, StartLine: 3, EndLine: 4, ContentHash: "bm_h_part_miss"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "other_model_blob", Path: "om.go", Content: "om", CreatedAt: now}, []domain.Chunk{
			{ID: "other_model_blob:0", BlobName: "other_model_blob", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "bm_h_other_model"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "missing_hash", Path: "mh.go", Content: "mh", CreatedAt: now}, []domain.Chunk{
			{ID: "missing_hash:0", BlobName: "missing_hash", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "bm_h_miss1"},
			{ID: "missing_hash:1", BlobName: "missing_hash", Seq: 1, StartLine: 3, EndLine: 4, ContentHash: "bm_h_miss2"},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "missing_legacy", Path: "ml.go", Content: "ml", CreatedAt: now}, []domain.Chunk{
			{ID: "missing_legacy:0", BlobName: "missing_legacy", Seq: 0, StartLine: 1, EndLine: 2},
		}, nil)
		mustPutBlobWithChunks(t, st, domain.Blob{Name: "wrong_dims_blob", Path: "wd.go", Content: "wd", CreatedAt: now}, []domain.Chunk{
			{ID: "wrong_dims_blob:0", BlobName: "wrong_dims_blob", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "bm_h_dim2"},
		}, nil)

		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "complete_blob:0", ContentHash: "bm_h_done", ModelID: "model-a", Dims: 4, Vector: []float32{1, 0, 0, 0}},
			{ChunkID: "partial_blob:0", ContentHash: "bm_h_part_done", ModelID: "model-a", Dims: 4, Vector: []float32{1, 0, 0, 0}},
			{ChunkID: "other_model_blob:0", ContentHash: "bm_h_other_model", ModelID: "model-b", Dims: 4, Vector: []float32{1, 0, 0, 0}},
			{ChunkID: "wrong_dims_blob:0", ContentHash: "bm_h_dim2", ModelID: "model-a", Dims: 2, Vector: []float32{1, 0}},
		}); err != nil {
			t.Fatalf("PutEmbeddings: %v", err)
		}

		if got, err := st.BlobsMissingEmbeddings(ctx, "model-a", 0, 0); err != nil || len(got) != 0 {
			t.Fatalf("BlobsMissingEmbeddings(limit=0): got=%v err=%v", got, err)
		}

		// dims=0 ignores width mismatch, so wrong_dims_blob is treated as embedded.
		missAny, err := st.BlobsMissingEmbeddings(ctx, "model-a", 0, 10)
		if err != nil {
			t.Fatalf("BlobsMissingEmbeddings(dims=0): %v", err)
		}
		slices.Sort(missAny)
		wantAny := []string{"missing_hash", "missing_legacy", "other_model_blob", "partial_blob"}
		if !slices.Equal(missAny, wantAny) {
			t.Fatalf("dims=0 got %v, want %v", missAny, wantAny)
		}

		// dims=4 counts the 2-dim vector as missing.
		miss4, err := st.BlobsMissingEmbeddings(ctx, "model-a", 4, 10)
		if err != nil {
			t.Fatalf("BlobsMissingEmbeddings(dims=4): %v", err)
		}
		slices.Sort(miss4)
		want4 := []string{"missing_hash", "missing_legacy", "other_model_blob", "partial_blob", "wrong_dims_blob"}
		if !slices.Equal(miss4, want4) {
			t.Fatalf("dims=4 got %v, want %v", miss4, want4)
		}

		// Model isolation: other_model_blob is complete for model-b.
		missModelB, err := st.BlobsMissingEmbeddings(ctx, "model-b", 4, 10)
		if err != nil {
			t.Fatalf("BlobsMissingEmbeddings(model-b): %v", err)
		}
		if slices.Contains(missModelB, "other_model_blob") {
			t.Fatalf("other_model_blob should not be missing for model-b, got %v", missModelB)
		}

		// Respects limit.
		limited, err := st.BlobsMissingEmbeddings(ctx, "model-a", 4, 1)
		if err != nil {
			t.Fatalf("BlobsMissingEmbeddings(limit=1): %v", err)
		}
		if len(limited) != 1 {
			t.Fatalf("expected 1 blob for limit=1, got %v", limited)
		}
	})

	t.Run("CoarseVectorScorer", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		coarse, ok := st.(store.CoarseVectorScorer)
		if !ok {
			t.Skip("store does not implement CoarseVectorScorer")
		}
		now := baseTime()
		query := []float32{0.5, 0.5, 0.5, 0.5}

		cBest := domain.Chunk{ID: "b1:0", BlobName: "b1", Seq: 0, StartLine: 1, EndLine: 2, ContentHash: "cv_h_best"}
		cMid := domain.Chunk{ID: "b1:1", BlobName: "b1", Seq: 1, StartLine: 3, EndLine: 4, ContentHash: "cv_h_mid"}
		cWorst := domain.Chunk{ID: "b1:2", BlobName: "b1", Seq: 2, StartLine: 5, EndLine: 6, ContentHash: "cv_h_worst"}
		cLegacy := domain.Chunk{ID: "b1:3", BlobName: "b1", Seq: 3, StartLine: 7, EndLine: 8}
		cUnembedded := domain.Chunk{ID: "b1:4", BlobName: "b1", Seq: 4, StartLine: 9, EndLine: 10, ContentHash: "cv_h_none"}
		cWrongDim := domain.Chunk{ID: "b1:5", BlobName: "b1", Seq: 5, StartLine: 11, EndLine: 12, ContentHash: "cv_h_dim"}
		cWrongModel := domain.Chunk{ID: "b1:6", BlobName: "b1", Seq: 6, StartLine: 13, EndLine: 14, ContentHash: "cv_h_mod"}
		allChunks := []domain.Chunk{cBest, cMid, cWorst, cLegacy, cUnembedded, cWrongDim, cWrongModel}

		mustPutBlobWithChunks(t, st, domain.Blob{Name: "b1", Path: "a.go", Content: "a", CreatedAt: now}, allChunks, nil)
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{
			{ChunkID: "b1:0", ContentHash: "cv_h_best", ModelID: "model-a", Dims: 4, Vector: []float32{0.5, 0.5, 0.5, 0.5}},
			{ChunkID: "b1:1", ContentHash: "cv_h_mid", ModelID: "model-a", Dims: 4, Vector: []float32{0.5, 0.5, -0.5, -0.5}},
			{ChunkID: "b1:2", ContentHash: "cv_h_worst", ModelID: "model-a", Dims: 4, Vector: []float32{-0.5, -0.5, -0.5, -0.5}},
			{ChunkID: "b1:3", ModelID: "model-a", Dims: 4, Vector: []float32{0.5, -0.5, 0.5, -0.5}},
			{ChunkID: "b1:5", ContentHash: "cv_h_dim", ModelID: "model-a", Dims: 2, Vector: []float32{1, 0}},
			{ChunkID: "b1:6", ContentHash: "cv_h_mod", ModelID: "model-b", Dims: 4, Vector: []float32{0.5, 0.5, 0.5, 0.5}},
		}); err != nil {
			t.Fatalf("PutEmbeddings: %v", err)
		}

		// Fallbacks to exact scoring with no skipped IDs.
		for _, tc := range []struct {
			name string
			q    []float32
			n    int
		}{
			{"n=0", query, 0},
			{"n>=uniqueHashes", query, 10},
			{"empty query", nil, 1},
		} {
			scores, skipped, err := coarse.CoarseVectorScores(ctx, allChunks, "model-a", tc.q, tc.n)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if len(skipped) != 0 {
				t.Fatalf("%s: expected no skipped IDs, got %v", tc.name, skipped)
			}
			exact, err := st.VectorScores(ctx, allChunks, "model-a", tc.q)
			if err != nil {
				t.Fatalf("%s exact: %v", tc.name, err)
			}
			if len(scores) != len(exact) {
				t.Fatalf("%s: scores=%v exact=%v", tc.name, scores, exact)
			}
			for id, want := range exact {
				got, ok := scores[id]
				if !ok || !approxEqual(got, want, 1e-5) {
					t.Fatalf("%s: mismatch for %s: got=%v (ok=%v) want=%v", tc.name, id, got, ok, want)
				}
			}
		}

		// Narrowed coarse run: n=1 keeps best hashed chunk plus legacy chunk.
		scores, skipped, err := coarse.CoarseVectorScores(ctx, allChunks, "model-a", query, 1)
		if err != nil {
			t.Fatalf("CoarseVectorScores(n=1): %v", err)
		}
		if _, ok := scores["b1:0"]; !ok || !approxEqual(scores["b1:0"], 1.0, 1e-5) {
			t.Fatalf("expected b1:0 kept with score 1.0, got scores=%v skipped=%v", scores, skipped)
		}
		if _, ok := scores["b1:3"]; !ok || !approxEqual(scores["b1:3"], 0.0, 1e-5) {
			t.Fatalf("expected legacy chunk always scored, got scores=%v", scores)
		}
		skippedSet := map[string]bool{}
		for _, id := range skipped {
			if _, inScores := scores[id]; inScores {
				t.Fatalf("chunk %s appears in both scores and skipped", id)
			}
			skippedSet[id] = true
		}
		if !skippedSet["b1:2"] || !skippedSet["b1:1"] {
			t.Fatalf("expected b1:1 and b1:2 in skipped, got %v", skipped)
		}
		for _, absent := range []string{"b1:4", "b1:5", "b1:6"} {
			if _, ok := scores[absent]; ok {
				t.Fatalf("unexpected score for %s", absent)
			}
			if skippedSet[absent] {
				t.Fatalf("unexpected skipped entry for %s", absent)
			}
		}
	})
}
