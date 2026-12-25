package store

import (
	"context"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// VectorStorage covers raw embedding persistence, lookup, and backfill
// discovery for a backend's vector index.
type VectorStorage interface {
	PutEmbeddings(context.Context, []domain.ChunkEmbedding) error
	// EmbeddingsByChunkIDs returns raw vectors. The scoring hot path is
	// VectorScores (in-database); this remains for existence checks in the
	// embedding pipeline and as the legacy-table fallback while the pgvector
	// migration is still copying old rows.
	EmbeddingsByChunkIDs(context.Context, []string, string) (map[string][]float32, error)
	// BlobsMissingEmbeddings lists up to limit blob names that still have
	// chunks without a vector for the given model — the restart-recovery
	// backfill's work queue. dims > 0 also counts vectors of any other width
	// as missing (a requested width changed); 0 ignores width.
	BlobsMissingEmbeddings(ctx context.Context, modelID string, dims, limit int) ([]string, error)
}

// VectorScorer computes similarity between a query vector and candidate chunks.
type VectorScorer interface {
	// VectorScores computes inner-product similarity between the query vector
	// and each candidate chunk's stored vector inside the database (pgvector),
	// so a search ships one query vector in and gets scalars back instead of
	// pulling megabytes of float32 out to score in Go. Chunks without a vector
	// for the model (or with mismatched dims) are simply absent from the map,
	// which is keyed by chunk ID. Chunks are passed whole so hashed ones are
	// scored by content_hash directly.
	VectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32) (map[string]float64, error)
}

// VectorPrefilter selects candidate files using vector similarity before the
// full chunk pipeline runs.
type VectorPrefilter interface {
	// TopVectorBlobs returns up to k unique blob names from names, considering
	// only each file's head chunks (seq < 4) that have a vector for modelID
	// with dims matching len(query). Backends may rank candidates with an
	// approximate similarity algorithm (for example, PostgreSQL uses Hamming
	// distance on binary-quantized sketches); exact inner-product scoring is
	// guaranteed by VectorScorer.VectorScores.
	TopVectorBlobs(ctx context.Context, names []string, modelID string, query []float32, k int) ([]string, error)
}

// VectorStore groups all required vector read/write, scoring, and file-level
// prefilter capabilities. Store embeds VectorStore for backwards compatibility.
type VectorStore interface {
	VectorStorage
	VectorScorer
	VectorPrefilter
}

// CoarseVectorScorer is implemented by stores that keep a binary-quantized
// sketch next to each full-precision vector. CoarseVectorScores is
// VectorScores narrowed by the sketch: only the n hash-keyed chunks nearest by
// hamming distance (plus legacy and sketch-less ones) get exact scores;
// skipped lists the chunks that do have a vector but fell outside the n, so
// callers must not treat them as missing. Approximate by design — controlled
// through the vector_coarse_mode setting (enabled by default).
type CoarseVectorScorer interface {
	CoarseVectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32, n int) (scores map[string]float64, skipped []string, err error)
}

var (
	_ Store              = (*Memory)(nil)
	_ VectorStore        = (*Memory)(nil)
	_ Store              = (*Postgres)(nil)
	_ VectorStore        = (*Postgres)(nil)
	_ CoarseVectorScorer = (*Postgres)(nil)
	_ OrphanCollector    = (*Postgres)(nil)
)
