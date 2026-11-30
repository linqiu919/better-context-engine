package gitsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const taskMarkerName = ".bce-git-task"

// Binding the versioned marker to the resolved task path prevents a marker
// copied from another task/root from authorizing deletion. It holds no secrets.
func taskMarker(dir string) []byte {
	return fmt.Appendf(nil, "bce-git-task-v1\n%x\n", sha256.Sum256([]byte(filepath.Clean(dir))))
}

// CleanupAbandoned removes only marked tasks older than the reader's maximum
// ten-minute lifetime plus five minutes of grace. Separate instances sharing
// this root can therefore collect crashes without deleting each other's work.
// The caller controls scheduling; cancellation is checked while scanning, but
// a single Root.RemoveAll operation runs to completion.
func (r *Reader) CleanupAbandoned(ctx context.Context) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	root, err := filepath.Abs(r.tempDir)
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return gitError("git_cleanup_failed")
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	guard, err := os.OpenRoot(root)
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	defer guard.Close()
	directory, err := guard.Open(".")
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	defer directory.Close()
	cutoff := time.Now().Add(-(10*time.Minute + 5*time.Minute))
	for {
		if err := contextError(ctx); err != nil {
			return err
		}
		entries, scanErr := directory.ReadDir(64)
		for _, entry := range entries {
			if err := contextError(ctx); err != nil {
				return err
			}
			if !strings.HasPrefix(entry.Name(), "task-") || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if err := cleanupAbandonedTask(ctx, guard, root, entry.Name(), cutoff); err != nil {
				return err
			}
		}
		if scanErr == io.EOF {
			return nil
		}
		if scanErr != nil {
			return gitError("git_cleanup_failed")
		}
	}
}

func cleanupAbandonedTask(ctx context.Context, guard *os.Root, root, name string, cutoff time.Time) error {
	dirInfo, err := guard.Lstat(name)
	if os.IsNotExist(err) {
		return nil // Another instance or the owning task already cleaned it.
	}
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || !privateTaskMode(dirInfo) {
		return nil
	}
	path := filepath.Join(root, name)
	resolved, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return nil
	}
	// Require an unchanged direct child of the resolved root before removal.
	if err != nil || resolved != path || filepath.Dir(resolved) != root {
		return gitError("git_cleanup_failed")
	}
	marker := filepath.Join(name, taskMarkerName)
	info, err := guard.Lstat(marker)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	expected := taskMarker(resolved)
	if !info.Mode().IsRegular() || !privateTaskMode(info) || info.Size() != int64(len(expected)) || !info.ModTime().Before(cutoff) {
		return nil
	}
	f, err := guard.Open(marker)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return gitError("git_cleanup_failed")
	}
	opened, statErr := f.Stat()
	data, readErr := io.ReadAll(io.LimitReader(f, int64(len(expected)+1)))
	_ = f.Close()
	if statErr != nil || readErr != nil {
		return gitError("git_cleanup_failed")
	}
	if !os.SameFile(info, opened) || !bytes.Equal(data, expected) {
		return nil
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	currentDir, dirErr := guard.Lstat(name)
	currentMarker, markerErr := guard.Lstat(marker)
	if os.IsNotExist(dirErr) || os.IsNotExist(markerErr) {
		return nil
	}
	if dirErr != nil || markerErr != nil {
		return gitError("git_cleanup_failed")
	}
	if !os.SameFile(dirInfo, currentDir) || !os.SameFile(info, currentMarker) || currentDir.Mode()&os.ModeSymlink != 0 || currentMarker.Mode()&os.ModeSymlink != 0 || !currentMarker.ModTime().Equal(info.ModTime()) {
		return nil
	}
	// Root anchors recursive removal to an open directory handle, including
	// when another process renames a path or introduces a symlink concurrently.
	if err := guard.RemoveAll(name); err != nil {
		return gitError("git_cleanup_failed")
	}
	return nil
}

func privateTaskMode(info os.FileInfo) bool {
	return runtime.GOOS == "windows" || info.Mode().Perm()&0077 == 0
}
