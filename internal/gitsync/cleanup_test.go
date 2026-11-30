package gitsync

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

type abandonedCleaner interface {
	CleanupAbandoned(context.Context) error
}

func readerCleaner(t *testing.T, r *Reader) abandonedCleaner {
	t.Helper()
	c, ok := any(r).(abandonedCleaner)
	if !ok {
		t.Fatal("Reader lacks CleanupAbandoned startup entry point")
	}
	return c
}

func abandonedTask(t *testing.T, r *Reader, age time.Duration) string {
	t.Helper()
	task, err := r.newTask(context.Background(), Remote{})
	if err != nil {
		t.Fatal(err)
	}
	task.cancel()
	<-task.done
	t.Cleanup(func() { _ = removeTask(task.root, task.dir) })
	marker := filepath.Join(task.dir, ".bce-git-task")
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("task has no regular ownership marker: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("marker is not private: %v", info.Mode())
	}
	stamp := time.Now().Add(-age)
	if err := os.Chtimes(marker, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	return task.dir
}

// Missing expiry cleanup leaks plaintext; deleting by prefix alone or using
// directory mtime also removes unknown data or misses a crash after a write.
func TestReaderCleanupAbandonedOwnedAndExpiredOnly(t *testing.T) {
	r := NewReader(t.TempDir())
	cleaner := readerCleaner(t, r)
	old := abandonedTask(t, r, 16*time.Minute)
	recent := abandonedTask(t, r, 14*time.Minute)
	future := abandonedTask(t, r, -time.Hour)
	unknown := filepath.Join(r.tempDir, "task-unknown")
	if err := os.Mkdir(unknown, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unknown, "keep"), []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	if err := os.Chtimes(unknown, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	// A new Reader represents a restarted or separate BCE instance sharing root.
	cleaner = readerCleaner(t, NewReader(r.tempDir))
	if err := cleaner.CleanupAbandoned(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("expired owned plaintext remains: %v", err)
	}
	for _, path := range []string{recent, future, filepath.Join(unknown, "keep")} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("unexpired or unknown data removed: %s: %v", path, err)
		}
	}
	if err := cleaner.CleanupAbandoned(context.Background()); err != nil {
		t.Fatalf("cleanup is not idempotent: %v", err)
	}
}

// A copied/corrupted marker must not authorize deleting another directory.
func TestReaderCleanupAbandonedRejectsUntrustedMarkers(t *testing.T) {
	r := NewReader(t.TempDir())
	cleaner := readerCleaner(t, r)
	corrupt := abandonedTask(t, r, 16*time.Minute)
	if err := os.WriteFile(filepath.Join(corrupt, ".bce-git-task"), []byte("not a BCE task"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(corrupt, ".bce-git-task"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	source := abandonedTask(t, r, 16*time.Minute)
	copied := filepath.Join(r.tempDir, "task-copied")
	if err := os.Mkdir(copied, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(source, ".bce-git-task"))
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(copied, ".bce-git-task")
	if err := os.WriteFile(marker, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(marker, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := cleaner.CleanupAbandoned(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{corrupt, copied} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("untrusted task deleted: %v", err)
		}
	}
}

// Symlinked task/marker/root must never authorize recursive deletion outside
// the configured root. Nested links may be unlinked, never traversed.
func TestReaderCleanupAbandonedSymlinkBoundaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Windows developer privilege")
	}
	r := NewReader(t.TempDir())
	cleaner := readerCleaner(t, r)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(r.tempDir, "task-link")
	if err := os.Symlink(outside, linked); err != nil {
		t.Fatal(err)
	}
	markerLink := abandonedTask(t, r, 16*time.Minute)
	marker := filepath.Join(markerLink, ".bce-git-task")
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	outsideMarker := filepath.Join(outside, "marker")
	if err := os.WriteFile(outsideMarker, data, 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(outsideMarker, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideMarker, marker); err != nil {
		t.Fatal(err)
	}
	nested := abandonedTask(t, r, 16*time.Minute)
	if err := os.Symlink(outside, filepath.Join(nested, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := cleaner.CleanupAbandoned(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{keep, linked, markerLink} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("symlink boundary violated: %s: %v", path, err)
		}
	}
	if _, err := os.Lstat(nested); !os.IsNotExist(err) {
		t.Fatalf("owned directory with nested link remains: %v", err)
	}
	old := abandonedTask(t, r, 16*time.Minute)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(r.tempDir, alias); err != nil {
		t.Fatal(err)
	}
	requireCode(t, readerCleaner(t, NewReader(alias)).CleanupAbandoned(context.Background()), "git_cleanup_failed")
	if _, err := os.Stat(old); err != nil {
		t.Fatal("symlink root was followed")
	}
}

func TestReaderCleanupAbandonedMissingRootAndCancellation(t *testing.T) {
	r := NewReader(filepath.Join(t.TempDir(), "missing"))
	cleaner := readerCleaner(t, r)
	if err := cleaner.CleanupAbandoned(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.tempDir); !os.IsNotExist(err) {
		t.Fatal("cleanup created missing root")
	}
	r = NewReader(t.TempDir())
	old := abandonedTask(t, r, 16*time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	requireCode(t, readerCleaner(t, r).CleanupAbandoned(ctx), "git_cancelled")
	if _, err := os.Stat(old); err != nil {
		t.Fatal("cancelled cleanup deleted task")
	}
}
