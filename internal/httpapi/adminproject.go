package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// What an administrator sees of a project besides its row in the list: how much
// it is used, what it holds and how its index was updated. Names and contents of
// files stay with its owner.

const (
	adminProjectDays    = 60 // the last 30 days and the 30 before
	adminProjectUpdates = 5
)

type adminProjectUpdate struct {
	At      time.Time `json:"at"`
	Added   int       `json:"added"`
	Removed int       `json:"removed"`
	Failed  bool      `json:"failed,omitempty"`
	Error   string    `json:"error,omitempty"`
}

type adminProject struct {
	// Searches and ModelCalls cover every branch of the project. ModelCalls are
	// those of the last 30 days, nil for a team: the log does not tell a team's
	// project from a member's own of the same name.
	Searches   []domain.ProjectUsageDay  `json:"searches"`
	ModelCalls *domain.ModelCallTotals   `json:"model_calls,omitempty"`
	Languages  []indexer.ProjectLanguage `json:"languages"`
	// Redundant files are generated ones and the like, which Patterns exclude.
	RedundantFiles int                  `json:"redundant_files"`
	RedundantBytes int64                `json:"redundant_bytes"`
	Patterns       []string             `json:"patterns"`
	Updates        []adminProjectUpdate `json:"updates"`
}

func (s *Server) adminBCEProject(w http.ResponseWriter, r *http.Request) {
	ctx, ownerID := r.Context(), r.PathValue("id")
	p, err := s.indexer.BCEProjectByName(ctx, ownerID, r.PathValue("name"), r.URL.Query().Get("branch"))
	if err != nil {
		writeStoreError(w, err, "project not found", "")
		return
	}
	jobs, err := s.store.ListJobs(ctx, ownerID, false, 500)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	updates, label := []adminProjectUpdate{}, domain.BCEProjectLabel(p.Name, p.Branch)
	for _, j := range jobs {
		if len(updates) == adminProjectUpdates {
			break
		}
		added := j.FilesAdded + j.FilesUpdated
		if j.Repository == label && (j.Status == domain.JobFailed || added+j.FilesDeleted > 0) {
			updates = append(updates, adminProjectUpdate{At: j.CreatedAt, Added: added, Removed: j.FilesDeleted, Failed: j.Status == domain.JobFailed, Error: j.Error})
		}
	}
	s.writeAdminProject(w, r, p, ownerID, true, updates)
}

func (s *Server) adminManagedProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.anyManagedProject(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	updates := []adminProjectUpdate{}
	if p.Git != nil {
		runs, _, err := s.store.ListManagedGitSyncRuns(r.Context(), p.ID, 1, adminProjectUpdates)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		for _, run := range runs {
			updates = append(updates, adminProjectUpdate{At: run.StartedAt, Added: run.Uploaded, Failed: run.Error != "", Error: run.Error})
		}
	}
	s.writeAdminProject(w, r, p.BCEProject, p.Holder(), p.TeamID == "", updates)
}

func (s *Server) writeAdminProject(w http.ResponseWriter, r *http.Request, p domain.BCEProject, holder string, personal bool, updates []adminProjectUpdate) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out := adminProject{Languages: []indexer.ProjectLanguage{}, Patterns: []string{}, Updates: updates}
	var err error
	if out.Searches, err = s.store.ProjectUsage(ctx, holder, p.Name, adminProjectDays); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if p.SnapshotID != "" {
		inspect, err := s.indexer.InspectSnapshot(ctx, p.SnapshotID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			writeError(w, 500, err.Error())
			return
		}
		if err == nil {
			out.Languages, out.RedundantFiles, out.RedundantBytes = inspect.Languages, inspect.NoisyFiles, inspect.NoisyBytes
			out.Patterns = append(out.Patterns, inspect.IgnorePatterns...)
		}
	}
	if personal {
		values, err := s.store.GetSettings(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		out.ModelCalls = s.modelCallTotals(ctx, domain.ModelCallFilter{UserID: holder, Project: p.Name, Since: time.Now().AddDate(0, 0, -30)}, values)
	}
	writeJSON(w, 200, out)
}
