package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Organizing memories every week, for the people and teams that want it. Such a
// run only makes suggestions, like one started by hand, and is over at once
// when nothing has changed.

const (
	weeklyEvery  = 7 * 24 * time.Hour
	weeklyRetry  = 24 * time.Hour // after a run that failed
	weeklyWarmup = 10 * time.Minute
)

func (s *Server) setWeeklyReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamID string `json:"team_id"` // empty for the caller's own memories
		On     bool   `json:"on"`
	}
	if !decode(w, r, &req) {
		return
	}
	a, ok := s.ruleAccess(w, r, false)
	if !ok {
		return
	}
	owner := domain.MemoryOwner{UserID: a.user.ID}
	if req.TeamID != "" {
		if !a.mayEdit(false, req.TeamID, "") {
			writeError(w, http.StatusForbidden, "only the team's owner and administrators can change this")
			return
		}
		owner = domain.MemoryOwner{TeamID: req.TeamID}
	}
	if err := s.store.SetWeeklyReview(r.Context(), owner, req.On); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if owner.TeamID != "" {
		team := a.teams[slices.IndexFunc(a.teams, func(t domain.Team) bool { return t.ID == owner.TeamID })]
		s.auditTeam(r, team, "memory.weekly", "team", team.ID, map[string]any{"name": team.Name, "on": req.On})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) weeklyReviewLoop() {
	timer := time.NewTimer(weeklyWarmup)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			s.weeklyReviews(s.stopCtx)
			timer.Reset(time.Hour)
		case <-s.stopCtx.Done():
			return
		}
	}
}

// weeklyReviews does what is due, one run after the other.
func (s *Server) weeklyReviews(ctx context.Context) {
	if _, ok := s.indexer.OrganizerModel(ctx); !ok {
		return
	}
	owners, err := s.store.WeeklyReviews(ctx)
	if err != nil {
		s.logger.Warn("project memories: weekly organizing failed", "error", err)
		return
	}
	for _, owner := range owners {
		if ctx.Err() != nil {
			return
		}
		if err := s.weeklyReview(ctx, owner); err != nil {
			s.logger.Warn("project memories: weekly organizing failed", "user", owner.UserID, "team", owner.TeamID, "error", err)
		}
	}
}

// weeklyReview goes through the projects of a person or, as its owner, of a
// team.
func (s *Server) weeklyReview(ctx context.Context, owner domain.MemoryOwner) error {
	userID := owner.UserID
	if owner.TeamID != "" {
		team, err := s.store.TeamByID(ctx, owner.TeamID, "")
		if err != nil {
			return err
		}
		userID = team.OwnerID
	}
	user, err := s.store.UserByID(ctx, userID)
	if err != nil || user.Disabled || owner.TeamID == "" && user.MemoryOff {
		return err
	}
	a, err := s.accessOf(ctx, user, true)
	if err != nil || owner.TeamID != "" && !a.mayEdit(false, owner.TeamID, "") {
		return err
	}
	f := domain.MemoryFilter{UserID: owner.UserID}
	if owner.TeamID != "" {
		f.TeamIDs = []string{owner.TeamID}
	}
	memories, err := s.store.ListMemories(ctx, f)
	if err != nil {
		return err
	}
	var projects []*ruleProject
	for _, m := range memories {
		if p := a.memoryProject(m); p != nil && m.Status != domain.MemoryArchived && !slices.Contains(projects, p) {
			projects = append(projects, p)
		}
	}
	for _, p := range projects {
		c := reviewScope{project: p, teamID: owner.TeamID}
		last, err := s.store.MemoryReviews(ctx, c.filter(a), 1)
		if err != nil {
			return err
		}
		if len(last) > 0 {
			wait := weeklyEvery
			if reviewStatus(last[0]) == domain.ReviewFailed {
				wait = weeklyRetry
			}
			if time.Since(last[0].CreatedAt) < wait {
				continue
			}
		}
		review, list, err := s.newReview(ctx, a, c, domain.ReviewWeekly)
		if err != nil {
			if errors.Is(err, errReviewRunning) {
				continue
			}
			return err
		}
		s.runReview(a, c, review, list)
	}
	return nil
}
