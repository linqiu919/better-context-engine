package indexer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// GitIndexProfile invalidates unchanged-commit detection when the indexing
// contract or model changes. Credentials are deliberately excluded.
func (s *Service) GitIndexProfile(ctx context.Context) string {
	cfg := s.embeddingConfig(ctx)
	h := sha256.Sum256(fmt.Appendf(nil, "git-text-v1/chunks-v1/%s/%s/%s/%d", cfg.Provider, cfg.URL, cfg.Model, cfg.Dimensions))
	return fmt.Sprintf("git-v1-%x", h[:16])
}

// GitFilesReady checks the persisted content and lexical readiness before an
// unchanged commit can be skipped. Empty files legitimately have no chunks.
func (s *Service) GitFilesReady(ctx context.Context, inputs []FileInput) (bool, error) {
	names := make([]string, len(inputs))
	for i, input := range inputs {
		names[i] = BlobName(input.Path, input.Content)
	}
	exists, err := s.store.ExistingBlobNames(ctx, names)
	if err != nil {
		return false, err
	}
	counts, err := s.store.BlobChunkCounts(ctx, names)
	if err != nil {
		return false, err
	}
	for i, input := range inputs {
		if !exists[names[i]] || counts[names[i]] == 0 && strings.TrimSpace(input.Content) != "" && !toolPathExcluded(input.Path) {
			return false, nil
		}
	}
	return true, nil
}

// PrepareGitFiles builds a lexical index without mutating a repository or
// publishing a snapshot. Existing blobs with missing chunks are repaired.
func (s *Service) PrepareGitFiles(ctx context.Context, repoID string, inputs []FileInput) ([]domain.RepositoryFile, error) {
	names := make([]string, len(inputs))
	for i, input := range inputs {
		names[i] = BlobName(input.Path, input.Content)
	}
	existing, err := s.store.ExistingBlobNames(ctx, names)
	if err != nil {
		return nil, err
	}
	counts, err := s.store.BlobChunkCounts(ctx, names)
	if err != nil {
		return nil, err
	}
	files := make([]domain.RepositoryFile, 0, len(inputs))
	now := time.Now()
	for i, input := range inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := names[i]
		if !existing[name] || counts[name] == 0 && !toolPathExcluded(input.Path) {
			select {
			case ingestSem <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			err := func() error {
				defer func() { <-ingestSem }()
				if !existing[name] {
					if err := s.store.PutBlob(ctx, domain.Blob{Name: name, Path: input.Path, Content: input.Content, CreatedAt: now}); err != nil {
						return err
					}
				}
				if !toolPathExcluded(input.Path) {
					chunks, postings := indexPostings(input.Path, input.Content, ChunkBlob(name, input.Path, input.Content))
					return s.store.PutChunks(ctx, name, chunks, postings)
				}
				return nil
			}()
			if err != nil {
				return nil, err
			}
		}
		files = append(files, domain.RepositoryFile{RepositoryID: repoID, BlobName: name, Path: input.Path, ContentHash: name, LineCount: lineCount(input.Content), Language: language(input.Path), UpdatedAt: now})
	}
	return files, nil
}

// SearchGitSnapshot searches an already-authorized immutable version. It never
// writes repository metadata or changes the caller's MCP checkpoint.
func (s *Service) SearchGitSnapshot(ctx context.Context, snapshot domain.Snapshot, query string, maxOutput int) (SearchResponse, error) {
	if snapshot.SourceRevision == "" || snapshot.PublishedAt.IsZero() {
		return SearchResponse{}, store.ErrNotFound
	}
	return s.searchBlobNames(ctx, query, snapshot.BlobNames, maxOutput, true)
}
