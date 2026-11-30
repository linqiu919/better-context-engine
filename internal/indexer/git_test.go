package indexer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func TestGitSnapshotCannotBeUsedAsClientCheckpoint(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	if err := st.CreateSnapshot(ctx, domain.Snapshot{ID: "snap_git", SourceRevision: "0123456789012345678901234567890123456789", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	svc := New(st, events.New(), ModelDefaults{})
	if _, _, err := svc.ResolveCheckpoint(ctx, "snap_git", nil, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Git snapshot accepted as mutable client checkpoint: %v", err)
	}
}

func TestPrepareGitFilesRepairsBlobWithoutChunks(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	input := FileInput{Path: "auth.go", Content: "package auth\nfunc Authenticate() bool { return true }\n"}
	name := BlobName(input.Path, input.Content)
	if err := st.PutBlob(ctx, domain.Blob{Name: name, Path: input.Path, Content: input.Content, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	svc := New(st, events.New(), ModelDefaults{})
	files, err := svc.PrepareGitFiles(ctx, "repo_git", []FileInput{input})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].BlobName != name {
		t.Fatalf("unexpected manifest: %+v", files)
	}
	chunks, err := st.ChunksByBlobNames(ctx, []string{name})
	if err != nil || len(chunks) == 0 {
		t.Fatalf("missing lexical index was not repaired: %v, chunks=%d", err, len(chunks))
	}
}

func TestGitReadinessRequiresBlobAndLexicalIndex(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	svc := New(st, events.New(), ModelDefaults{})
	inputs := []FileInput{{Path: "auth.go", Content: "package auth\nfunc Authenticate() bool {return true}\n"}}
	if err := st.PutBlob(ctx, domain.Blob{Name: BlobName(inputs[0].Path, inputs[0].Content), Path: inputs[0].Path, Content: inputs[0].Content}); err != nil {
		t.Fatal(err)
	}
	if ready, err := svc.GitFilesReady(ctx, inputs); err != nil || ready {
		t.Fatalf("blob without chunks considered ready: %v %v", ready, err)
	}
	if _, err := svc.PrepareGitFiles(ctx, "repo", inputs); err != nil {
		t.Fatal(err)
	}
	if ready, err := svc.GitFilesReady(ctx, inputs); err != nil || !ready {
		t.Fatalf("repaired index not ready: %v %v", ready, err)
	}
	inputs = append(inputs, FileInput{Path: "empty.go", Content: " \n"})
	if _, err := svc.PrepareGitFiles(ctx, "repo", inputs); err != nil {
		t.Fatal(err)
	}
	if ready, err := svc.GitFilesReady(ctx, inputs); err != nil || !ready {
		t.Fatalf("legitimate empty file failed readiness: %v %v", ready, err)
	}
}
