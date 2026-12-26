package indexer

import (
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func TestRRFWeightsChangeSearchOrder(t *testing.T) {
	ctx := withoutQueryLLM(t.Context())
	st := store.NewMemory()
	s := New(st, nil, ModelDefaults{})
	files := []domain.RepositoryFile{
		{Path: "a.txt", BlobName: "a", Content: "needle"},
		{Path: "needle.txt", BlobName: "b", Content: "path only"},
		{Path: "z.txt", BlobName: "c", Content: "vector only"},
	}
	for _, c := range s.collectCandidates(ctx, files) {
		vec := []float32{0, 1}
		if c.path == "z.txt" {
			vec = []float32{1, 0}
		}
		if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{{ChunkID: c.chunk.ID, ModelID: "test", Dims: 2, Vector: vec}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		weights, first string
		count          int
		weight         float64
	}{
		{"", "a.txt", 3, 1},
		{`{"lexical":1,"structural":1,"semantic":2}`, "z.txt", 3, 2},
		{`{"lexical":0,"structural":0.5,"semantic":0}`, "needle.txt", 1, 0.5},
		{`{"lexical":1,"structural":0,"semantic":0}`, "a.txt", 1, 1},
	} {
		if err := st.SetSettings(ctx, map[string]string{"rrf_weights": tc.weights}); err != nil {
			t.Fatal(err)
		}
		s.InvalidateSettingsCache()
		embed := make(chan queryEmbedResult, 1)
		embed <- queryEmbedResult{cfg: EmbeddingConfig{Model: "test"}, vec: []float32{1, 0}, ok: true}
		hits := s.searchWith(ctx, "needle", files, 0, embed, nil, time.Time{}).Hits
		if len(hits) != tc.count || hits[0].Path != tc.first || hits[0].Score != tc.weight/(rrfK+1) {
			t.Fatalf("weights %q: got %+v", tc.weights, hits)
		}
	}
}

func TestRRFWeightsForAdditionalTerms(t *testing.T) {
	ctx := t.Context()
	s := New(store.NewMemory(), nil, ModelDefaults{})
	candidates := s.collectCandidates(ctx, []domain.RepositoryFile{
		{Path: "a.txt", BlobName: "a", Content: "needle"},
		{Path: "needle.txt", BlobName: "b", Content: "path only"},
	})
	terms := []string{"needle"}
	fused := map[int]float64{}
	s.fuseExpandedTerms(ctx, candidates, terms, fused, domain.RRFWeights{Lexical: 2})
	if len(fused) != 1 || fused[0] != 2.0/(rrfK+1) {
		t.Fatalf("expanded terms: %v", fused)
	}
	s.fuseSubQueries(ctx, candidates, terms, fused, domain.RRFWeights{Structural: 0.5})
	if len(fused) != 2 || fused[0] != 2.0/(rrfK+1) || fused[1] != 0.5/(rrfK+1) {
		t.Fatalf("sub-queries: %v", fused)
	}
}
