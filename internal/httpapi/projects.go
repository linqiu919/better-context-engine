package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

type projectSyncDTO struct {
	Status          string    `json:"status"`
	IntervalSeconds int       `json:"interval_seconds"`
	Paused          bool      `json:"paused"`
	LastCheckedAt   time.Time `json:"last_checked_at,omitzero"`
	LastPublishedAt time.Time `json:"last_published_at,omitzero"`
	LastErrorCode   string    `json:"last_error_code,omitempty"`
	LastErrorAt     time.Time `json:"last_error_at,omitzero"`
	NextSyncAt      time.Time `json:"next_sync_at,omitzero"`
	ActiveJobID     string    `json:"active_job_id,omitempty"`
}

type projectDTO struct {
	domain.ACEProject
	ProjectKey   string          `json:"project_key"`
	Source       string          `json:"source"`
	RepositoryID string          `json:"repository_id,omitempty"`
	GitSourceID  string          `json:"git_source_id,omitempty"`
	RemoteURL    string          `json:"remote_url,omitempty"`
	Commit       string          `json:"commit,omitempty"`
	Sync         *projectSyncDTO `json:"sync,omitempty"`
}

func mcpProjectKey(p domain.ACEProject) string {
	raw, _ := json.Marshal([3]string{p.OwnerID, p.Name, p.Branch})
	return "mcp:" + base64.RawURLEncoding.EncodeToString(raw)
}

func (s *Server) gitProjects(ctx context.Context, owner string, all bool) ([]projectDTO, error) {
	out := []projectDTO{}
	gs, ok := s.store.(store.GitStore)
	if !ok {
		return out, nil
	}
	if all {
		owner = ""
	}
	syncs, err := gs.ListGitRepositorySyncs(ctx, owner)
	if err != nil {
		return nil, err
	}
	model := s.retrievalSettings(ctx).EmbeddingModel
	for _, sync := range syncs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		repo, err := s.store.RepositoryByID(ctx, sync.RepositoryID)
		if err != nil {
			if err == store.ErrNotFound {
				continue
			}
			return nil, err
		}
		src, err := gs.GitSourceByID(ctx, sync.GitSourceID)
		if err != nil {
			return nil, err
		}
		u, err := s.store.UserByID(ctx, repo.OwnerID)
		if err != nil {
			return nil, err
		}
		p := projectDTO{ACEProject: domain.ACEProject{Name: repo.Name, Branch: sync.Branch, OwnerID: repo.OwnerID, OwnerUsername: u.Username, SnapshotID: repo.SnapshotID, UpdatedAt: repo.CreatedAt}, ProjectKey: "git:" + repo.ID, Source: "git", RepositoryID: repo.ID, GitSourceID: src.ID, RemoteURL: src.RemoteURL, Sync: &projectSyncDTO{Status: "idle", IntervalSeconds: sync.IntervalSeconds, Paused: sync.AutoSyncPaused, LastCheckedAt: sync.LastCheckedAt, LastErrorCode: sync.LastErrorCode, LastErrorAt: sync.LastErrorAt, NextSyncAt: sync.NextSyncAt, ActiveJobID: sync.ActiveJobID}}
		if repo.SnapshotID != "" {
			// The list is an authorized metadata view, including disabled owners
			// for administrators. Content endpoints use ResolveGitSnapshot.
			snap, err := s.store.SnapshotByID(ctx, repo.SnapshotID)
			if err != nil {
				return nil, err
			}
			if snap.RepositoryID != repo.ID || snap.SourceRevision == "" || snap.PublishedAt.IsZero() {
				return nil, store.ErrNotFound
			}
			stats, err := gs.GitSnapshotStats(ctx, snap.ID, model)
			if err != nil {
				return nil, err
			}
			p.Commit = snap.SourceRevision
			p.UpdatedAt = snap.PublishedAt
			p.Sync.LastPublishedAt = snap.PublishedAt
			p.FileCount = stats.FileCount
			p.ChunkCount = stats.ChunkCount
			p.EmbeddedCount = stats.EmbeddedCount
			p.StorageBytes = stats.StorageBytes
		}
		if sync.LastErrorCode != "" {
			p.Sync.Status = "failed"
		}
		if sync.ActiveJobID != "" {
			job, err := s.store.JobByID(ctx, sync.ActiveJobID)
			if err != nil {
				return nil, err
			}
			if !job.Status.Terminal() {
				p.Sync.Status = string(job.Status)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Server) mixedProjects(ctx context.Context, owner string, all bool) ([]projectDTO, error) {
	var legacy []domain.ACEProject
	var err error
	if all {
		legacy, err = s.indexer.ListAllACEProjects(ctx)
	} else {
		legacy, err = s.indexer.ListACEProjects(ctx, owner)
	}
	if err != nil {
		return nil, err
	}
	out := make([]projectDTO, 0, len(legacy))
	for _, p := range legacy {
		out = append(out, projectDTO{ACEProject: p, ProjectKey: mcpProjectKey(p), Source: "mcp"})
	}
	managed, err := s.gitProjects(ctx, owner, all)
	if err != nil {
		return nil, err
	}
	out = append(out, managed...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ProjectKey < out[j].ProjectKey
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}
func (s *Server) writeMixedProjects(w http.ResponseWriter, r *http.Request, owner string, all bool) {
	projects, err := s.mixedProjects(r.Context(), owner, all)
	if err != nil {
		s.gitError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}
