package indexer

import (
	"context"
	"testing"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type archiveFailureStore struct {
	*store.Memory
	err error
}

func (s *archiveFailureStore) SaveACEProject(ctx context.Context, owner string, ref domain.ACEProjectRef) error {
	if s.err != nil {
		return s.err
	}
	return s.Memory.SaveACEProject(ctx, owner, ref)
}

func TestArchiveRejectionPreservesPreviousProjectLabel(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	if err := st.CreateUser(ctx, domain.User{ID: "owner", Username: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSnapshot(ctx, domain.Snapshot{ID: "checkpoint"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveACEProject(ctx, "owner", domain.ACEProjectRef{Name: "repo", SnapshotID: "checkpoint"}); err != nil {
		t.Fatal(err)
	}
	blocked := &archiveFailureStore{Memory: st, err: store.ErrStorageLimit}
	svc := New(blocked, events.New(), ModelDefaults{})
	svc.ArchiveACEProject(ctx, "owner", "checkpoint", WorkspaceMeta{Name: "repo", Git: true, Branch: "main"}, 0, 0)
	refs, err := st.ACEProjectRefs(ctx, "owner")
	if err != nil || len(refs) != 1 || refs[0].Name != "repo" || refs[0].Branch != "" || refs[0].SnapshotID != "checkpoint" {
		t.Fatalf("failed archive deleted old label: %+v %v", refs, err)
	}
	blocked.err = nil
	svc.ArchiveACEProject(ctx, "owner", "checkpoint", WorkspaceMeta{Name: "repo", Git: true, Branch: "main"}, 0, 0)
	refs, err = st.ACEProjectRefs(ctx, "owner")
	if err != nil || len(refs) != 1 || refs[0].Branch != "main" {
		t.Fatalf("successful archive did not migrate label: %+v %v", refs, err)
	}
}
