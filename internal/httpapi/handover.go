package httpapi

import (
	"errors"
	"net/http"
	"slices"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// When someone leaves, an administrator disables the account and then hands
// over what others still need: the teams it owns and its cloud projects, which
// go to a team.

type handoverTeam struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Role    string            `json:"role"`
	Members []domain.TeamUser `json:"members"` // the others who can sign in
}

type handoverItem struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	TeamID string `json:"team_id,omitempty"`
}

type handover struct {
	Teams []handoverTeam `json:"teams"`
	// Projects are the cloud projects that belong to no team.
	Projects []handoverItem `json:"projects"`
	// OtherTeams are those the person is not in, when there are projects to
	// give to one.
	OtherTeams []handoverItem `json:"other_teams"`
	// Tokens are those the person made for teams; they go on working.
	Tokens []handoverItem `json:"tokens"`
	// Failed names what could not be handed over, and why.
	Failed []handoverFailure `json:"failed,omitempty"`

	projects []domain.ManagedProject
}

type handoverFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

func (s *Server) handoverOf(r *http.Request, user domain.User) (handover, error) {
	ctx := r.Context()
	h := handover{Teams: []handoverTeam{}, Projects: []handoverItem{}, OtherTeams: []handoverItem{}, Tokens: []handoverItem{}}
	teams, err := s.store.ListTeams(ctx, user.ID, false)
	if err != nil {
		return h, err
	}
	for _, t := range teams {
		members, err := s.store.ListTeamMembers(ctx, t.ID)
		if err != nil {
			return h, err
		}
		members = slices.DeleteFunc(members, func(m domain.TeamUser) bool { return m.UserID == user.ID || m.Disabled })
		h.Teams = append(h.Teams, handoverTeam{ID: t.ID, Name: t.Name, Role: t.Role, Members: members})
	}
	// Also those of teams the person has left since.
	tokens, err := s.store.ListTeamTokensBy(ctx, user.ID)
	if err != nil {
		return h, err
	}
	for _, tok := range tokens {
		h.Tokens = append(h.Tokens, handoverItem{tok.ID, tok.Name, tok.TeamID})
	}
	if h.projects, err = s.indexer.ListManagedProjects(ctx, user.ID); err != nil {
		return h, err
	}
	for _, p := range h.projects {
		h.Projects = append(h.Projects, handoverItem{ID: p.ID, Name: domain.BCEProjectLabel(p.Name, p.Branch)})
	}
	if len(h.projects) == 0 {
		return h, nil
	}
	all, err := s.store.ListTeams(ctx, user.ID, true)
	if err != nil {
		return h, err
	}
	for _, t := range all {
		if t.Role == "" {
			h.OtherTeams = append(h.OtherTeams, handoverItem{ID: t.ID, Name: t.Name})
		}
	}
	return h, nil
}

func (s *Server) handoverUser(w http.ResponseWriter, r *http.Request) (user domain.User, h handover, ok bool) {
	user, err := s.store.UserByID(r.Context(), r.PathValue("id"))
	if err == nil {
		h, err = s.handoverOf(r, user)
	}
	if err != nil {
		writeStoreError(w, err, "user not found", "")
	}
	return user, h, err == nil
}

func (s *Server) getHandover(w http.ResponseWriter, r *http.Request) {
	if _, h, ok := s.handoverUser(w, r); ok {
		writeJSON(w, http.StatusOK, h)
	}
}

// handOver does what it can and answers with what is left.
func (s *Server) handOver(w http.ResponseWriter, r *http.Request) {
	var req struct {
		// Owners maps the teams the person owns to their next owners.
		Owners map[string]string `json:"owners"`
		// ProjectsTeam is the team that gets the cloud projects.
		ProjectsTeam string `json:"projects_team"`
		// RevokeTokens stops the tokens the person made for teams.
		RevokeTokens bool `json:"revoke_tokens"`
		// Leave takes the person out of the teams they do not own, once the
		// rest is done: what failed can only be tried again from inside them.
		Leave bool `json:"leave"`
	}
	if !decode(w, r, &req) {
		return
	}
	user, h, ok := s.handoverUser(w, r)
	if !ok {
		return
	}
	if !user.Disabled {
		writeError(w, http.StatusConflict, "disable the account before handing over what it has")
		return
	}
	ctx, by := r.Context(), currentUser(r)
	if req.ProjectsTeam != "" {
		if _, err := s.store.TeamByID(ctx, req.ProjectsTeam, user.ID); err != nil {
			writeStoreError(w, err, "team not found", "")
			return
		}
	}
	owners := map[string]domain.User{}
	for _, t := range h.Teams {
		next := req.Owners[t.ID]
		if t.Role != domain.TeamOwner || next == "" {
			continue
		}
		if owners[t.ID], ok = s.enabledUser(w, r, next); !ok {
			return
		}
	}
	failed := []handoverFailure{}
	fail := func(name string, err error) {
		failed = append(failed, handoverFailure{name, err.Error()})
	}
	if req.ProjectsTeam != "" {
		for _, p := range h.projects {
			target := p
			target.TeamID = req.ProjectsTeam
			if err := s.moveProject(ctx, by, p, target); err != nil {
				if errors.Is(err, store.ErrConflict) {
					err = errors.New(s.takenText(ctx, target, projectTaken))
				}
				fail(domain.BCEProjectLabel(p.Name, p.Branch), err)
			}
		}
	}
	for i, t := range h.Teams {
		owner, ok := owners[t.ID]
		if !ok {
			continue
		}
		if err := s.store.TransferTeam(ctx, t.ID, owner.ID); err != nil {
			fail(t.Name, err)
			continue
		}
		h.Teams[i].Role = domain.TeamAdmin
		s.auditIn(ctx, t.ID, by, "team.transfer", "user", owner.ID, "success", map[string]any{"name": owner.Username})
	}
	if req.RevokeTokens {
		for _, tok := range h.Tokens {
			if err := s.store.RevokeAPIToken(ctx, tok.TeamID, tok.ID); err != nil {
				fail(tok.Name, err)
				continue
			}
			s.tokenTouched.Delete(tok.ID)
			s.auditIn(ctx, tok.TeamID, by, "api_token.revoke", "api_token", tok.ID, "success", map[string]any{"name": tok.Name})
		}
	}
	if req.Leave && len(failed) == 0 {
		for _, t := range h.Teams {
			if t.Role == domain.TeamOwner {
				continue
			}
			if err := s.store.RemoveTeamMember(ctx, t.ID, user.ID); err != nil {
				fail(t.Name, err)
				continue
			}
			s.auditIn(ctx, t.ID, by, "team.member_remove", "user", user.ID, "success", map[string]any{"name": user.Username})
		}
	}
	s.audit(ctx, by, "user.handover", "user", user.ID, "success", map[string]any{"name": user.Username, "failed": len(failed)})
	h, err := s.handoverOf(r, user)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	h.Failed = failed
	writeJSON(w, http.StatusOK, h)
}
