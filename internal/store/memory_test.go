package store_test

import (
	"testing"

	"github.com/linqiu919/better-context-engine/internal/store"
	"github.com/linqiu919/better-context-engine/internal/store/storetest"
)

func TestMemoryStoreContract(t *testing.T) {
	storetest.RunAll(t, func(t *testing.T) store.Store {
		st := store.NewMemory()
		t.Cleanup(func() { _ = st.Close() })
		return st
	})
}
