package indexer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

const dashScopeEmbeddingModel = "qwen3.7-text-embedding"

func embeddingTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model      string   `json:"model"`
			Input      []string `json:"input"`
			Dimensions int      `json:"dimensions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/embeddings" || len(req.Input) == 0 {
			t.Error("unexpected embedding request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		dims := req.Dimensions
		if dims == 0 {
			dims = 1024
		}
		if req.Model != dashScopeEmbeddingModel && req.Dimensions != 0 {
			t.Error("fixed-width model received dimensions")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		vector := make([]float32, dims)
		vector[0] = 1
		data := make([]map[string][]float32, 0, len(req.Input))
		for range req.Input {
			data = append(data, map[string][]float32{"embedding": vector})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestEmbeddingProbeRequestsConfiguredDimensions(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, events.New(), ModelDefaults{})
	provider := embeddingTestServer(t)
	for _, tc := range []struct {
		model string
		dims  int
	}{
		{dashScopeEmbeddingModel, 2560},
		{"fixed-width-model", 1024},
	} {
		t.Run(tc.model, func(t *testing.T) {
			checks := s.TestEmbeddingModel(ctx, domain.RetrievalSettings{
				EmbeddingProvider: "openai-compatible",
				EmbeddingURL:      provider.URL + "/v1/", EmbeddingModel: tc.model, EmbeddingDimensions: tc.dims,
			})
			if len(checks) != 1 || !checks[0].OK {
				t.Fatalf("embedding probe failed: %+v", checks)
			}
		})
	}
}

func TestEmbeddingDimensionChangeRefreshesExistingVectors(t *testing.T) {
	ctx := context.Background()
	provider := embeddingTestServer(t)
	for _, mode := range []string{"inline search", "background backfill"} {
		t.Run(mode, func(t *testing.T) {
			st := store.NewMemory()
			s := New(st, events.New(), ModelDefaults{
				EmbeddingURL: provider.URL, EmbeddingModel: dashScopeEmbeddingModel, EmbeddingDimensions: 1024,
			})
			if err := st.SetSettings(ctx, map[string]string{"embedding_dimensions": "2560"}); err != nil {
				t.Fatal(err)
			}
			blob := domain.Blob{Name: "blob", Path: "main.go", Content: "package main\n"}
			chunk := domain.Chunk{ID: "chunk", BlobName: blob.Name, ContentHash: "hash", StartLine: 1, EndLine: 1}
			if err := st.PutBlob(ctx, blob); err != nil {
				t.Fatal(err)
			}
			if err := st.PutChunks(ctx, blob.Name, []domain.Chunk{chunk}, nil); err != nil {
				t.Fatal(err)
			}
			if err := st.PutEmbeddings(ctx, []domain.ChunkEmbedding{{
				ChunkID: chunk.ID, ContentHash: chunk.ContentHash, ModelID: dashScopeEmbeddingModel,
				Dims: 1024, Vector: make([]float32, 1024),
			}}); err != nil {
				t.Fatal(err)
			}

			if mode == "inline search" {
				query := <-s.startQueryEmbed(ctx, "package main")
				if !query.ok || len(query.vec) != 2560 {
					t.Fatalf("search returned %d query dimensions, want 2560", len(query.vec))
				}
				lexDone := make(chan struct{})
				close(lexDone)
				rank, degraded, _ := s.semanticRank(ctx, query, []*candidate{{
					chunk: chunk, path: blob.Path, content: blob.Content,
				}}, time.Now().Add(time.Minute), lexDone)
				if degraded || len(rank) != 1 {
					t.Fatalf("search did not rank the re-embedded chunk: rank=%v degraded=%v", rank, degraded)
				}
			} else {
				s.drainMissingEmbeddings()
			}

			vectors, err := st.EmbeddingsByChunkIDs(ctx, []string{chunk.ID}, dashScopeEmbeddingModel)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(vectors[chunk.ID]); got != 2560 {
				t.Fatalf("stored vector has %d dimensions, want 2560", got)
			}
		})
	}
}
