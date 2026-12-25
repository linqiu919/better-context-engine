// Package storetest provides shared cross-backend contract tests for
// store.Store and store.VectorStore implementations.
package storetest

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Factory creates a fresh, isolated store instance for a single contract subtest.
type Factory func(t *testing.T) store.Store

// RunAll runs both the Store and VectorStore contract test suites.
func RunAll(t *testing.T, newStore Factory) {
	t.Helper()
	t.Run("Store", func(t *testing.T) {
		RunStoreContract(t, newStore)
	})
	t.Run("Vector", func(t *testing.T) {
		RunVectorContract(t, newStore)
	})
}

func baseTime() time.Time {
	return time.Now().UTC().Truncate(time.Second)
}

func mustCreateUser(t *testing.T, st store.Store, id, username string, role domain.Role, createdAt time.Time) domain.User {
	t.Helper()
	u := domain.User{
		ID:            id,
		Username:      username,
		Role:          role,
		PasswordHash:  "hash-" + id,
		AutoPurgeDays: domain.DefaultAutoPurgeDays,
		CreatedAt:     createdAt,
		LastActiveAt:  createdAt,
	}
	if err := st.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser(%s): %v", id, err)
	}
	return u
}

func mustPutBlobWithChunks(t *testing.T, st store.Store, b domain.Blob, chunks []domain.Chunk, postings []domain.ChunkPosting) {
	t.Helper()
	if err := st.PutBlobWithChunks(context.Background(), b, chunks, postings); err != nil {
		t.Fatalf("PutBlobWithChunks(%s): %v", b.Name, err)
	}
}

func approxEqual(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func eventually(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("timed out waiting for %s", desc)
	}
}
