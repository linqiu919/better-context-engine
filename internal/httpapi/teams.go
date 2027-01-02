package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Teams share cloud projects and repositories. They exist only when the
// deployment is used by a team. Administrators of the deployment manage every
// team and its members, but see its repositories, tokens and projects only
// after joining it, which the team's activity log records.

const (
	teamCreateOpenKey    = "team_create_open"
	teamStorageKey       = "quota_team_storage_mb"
	defaultTeamStorageMB = 1024

	teamNameMax    = 40 // characters
	maxOwnedTeams  = 10
	maxTeamInvites = 50
	// inviteMailsPerMinute bounds the invitations one person has mailed.
	inviteMailsPerMinute = 10
	teamInviteStays      = 7 * 24 * time.Hour
	teamInvitePrefix     = "bcei_"
	teamUsageDays        = 30
	teamUsageMaxDays     = 90
)

var (
	teamManagers = []string{domain.TeamOwner, domain.TeamAdmin}
	teamAnyone   = []string{domain.TeamOwner, domain.TeamAdmin, domain.TeamMember}
)

func canCreateTeam(user domain.User, values map[string]string) bool {
	return values[usageModeKey] == usageTeam && (user.Role == domain.RoleAdmin || values[teamCreateOpenKey] == "true")
}

// team loads the team in the request path for a member with one of the roles,
// or for any administrator of the deployment when admins is set. It answers the
// request itself otherwise; only members learn that a team exists.
func (s *Server) team(w http.ResponseWriter, r *http.Request, roles []string, admins bool) (domain.Team, bool) {
	return s.teamByID(w, r, r.PathValue("id"), roles, admins)
}

func (s *Server) teamByID(w http.ResponseWriter, r *http.Request, id string, roles []string, admins bool) (domain.Team, bool) {
	user := currentUser(r)
	t, err := s.store.TeamByID(r.Context(), id, user.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, 500, err.Error())
		return t, false
	}
	admin := user.Role == domain.RoleAdmin
	switch {
	case err != nil || t.Role == "" && !admin:
		writeError(w, http.StatusNotFound, "team not found")
	case slices.Contains(roles, t.Role) || admins && admin:
		return t, true
	case t.Role == "":
		writeError(w, http.StatusForbidden, "join the team first to see its projects, repositories and tokens")
	default:
		writeError(w, http.StatusForbidden, "your role in the team does not allow this")
	}
	return t, false
}

// leadsTeam reports whether the caller may decide about the team itself and its
// administrators.
func leadsTeam(r *http.Request, t domain.Team) bool {
	return t.Role == domain.TeamOwner || currentUser(r).Role == domain.RoleAdmin
}

func (s *Server) auditTeam(r *http.Request, t domain.Team, action, targetType, targetID string, metadata map[string]any) {
	s.auditIn(r.Context(), t.ID, currentUser(r), action, targetType, targetID, "success", metadata)
}

// writeStoreError answers a failed team operation.
func writeStoreError(w http.ResponseWriter, err error, notFound, conflict string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, notFound)
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, conflict)
	default:
		writeError(w, 500, err.Error())
	}
}

func (s *Server) defaultTeamStorageMB(ctx context.Context) int {
	values, _ := s.store.GetSettings(ctx)
	if v, err := strconv.Atoi(values[teamStorageKey]); err == nil && v > 0 {
		return v
	}
	return defaultTeamStorageMB
}

func (s *Server) teamStorageMB(ctx context.Context, t domain.Team) int {
	if t.StorageLimitMB > 0 {
		return t.StorageLimitMB
	}
	return s.defaultTeamStorageMB(ctx)
}

// holderLimitMB is the storage ceiling of the team or person a project counts
// toward, 0 when there is none.
func (s *Server) holderLimitMB(ctx context.Context, p domain.ManagedProject) (int, error) {
	if p.TeamID != "" {
		t, err := s.store.TeamByID(ctx, p.TeamID, "")
		if err != nil {
			return 0, err
		}
		return s.teamStorageMB(ctx, t), nil
	}
	owner, err := s.store.UserByID(ctx, p.OwnerID)
	if err != nil || owner.Role == domain.RoleAdmin {
		return 0, err
	}
	return s.userQuotaSettings(ctx, owner).StorageLimitMB, nil
}

// overStorage reports whether what the project's holder now stores exceeds its
// ceiling, and the ceiling.
func (s *Server) overStorage(ctx context.Context, p domain.ManagedProject) (bool, int, error) {
	limit, err := s.holderLimitMB(ctx, p)
	if err != nil || limit == 0 {
		return false, 0, err
	}
	used, err := s.store.UserStorageBytes(ctx, p.Holder())
	return used > int64(limit)<<20, limit, err
}

// ---- project access ----

// managedProject loads a cloud project the caller may see, or with manage
// change. People reach their own and their teams' projects; a restricted token
// only those of its holder. It answers the request itself otherwise.
func (s *Server) managedProject(w http.ResponseWriter, r *http.Request, id string, manage bool) (domain.ManagedProject, bool) {
	ctx, user := r.Context(), currentUser(r)
	p, err := s.store.ManagedProjectByID(ctx, "", id)
	if err == nil && p.Holder() == user.ID {
		return p, true
	}
	role := ""
	if err == nil && p.TeamID != "" && restrictedGrant(r) == nil {
		role, err = s.store.TeamRole(ctx, p.TeamID, user.ID)
	}
	switch {
	case err != nil && !errors.Is(err, store.ErrNotFound):
		writeError(w, 500, err.Error())
	case err != nil || role == "":
		writeError(w, http.StatusNotFound, "project not found")
	case manage && !slices.Contains(teamManagers, role):
		writeError(w, http.StatusForbidden, "only the team's owner and administrators can change its projects")
	default:
		return p, true
	}
	return domain.ManagedProject{}, false
}

// findManaged loads a cloud project for a handler, or answers the request.
type findManaged func(w http.ResponseWriter, r *http.Request, id string, manage bool) (domain.ManagedProject, bool)

// anyManagedProject is managedProject for the handlers of administrators, who
// manage the cloud projects of every user and team.
func (s *Server) anyManagedProject(w http.ResponseWriter, r *http.Request, id string, _ bool) (domain.ManagedProject, bool) {
	p, err := s.store.ManagedProjectByID(r.Context(), "", id)
	if err != nil {
		writeStoreError(w, err, "project not found", "")
		return domain.ManagedProject{}, false
	}
	return p, true
}

// readableManaged lists the cloud projects a person can search: their own and
// those of their teams.
func (s *Server) readableManaged(ctx context.Context, userID string) ([]domain.ManagedProject, error) {
	projects, err := s.indexer.ListManagedProjects(ctx, userID)
	if err != nil {
		return nil, err
	}
	teams, err := s.store.ListTeams(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		shared, err := s.indexer.ListManagedProjects(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		projects = append(projects, shared...)
	}
	return projects, nil
}

// moveManagedProject gives a project to a team, or takes it out of one. A
// project taken out belongs to whoever did it.
func (s *Server) moveManagedProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamID string `json:"team_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, user := r.Context(), currentUser(r)
	project, ok := s.managedProject(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if req.TeamID == project.TeamID {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	target := project
	target.TeamID = req.TeamID
	if req.TeamID == "" {
		target.OwnerID = user.ID
	} else if _, ok := s.teamByID(w, r, req.TeamID, teamManagers, false); !ok {
		return
	}
	switch err := s.moveProject(ctx, user, project, target); {
	case errors.Is(err, errNoRoom):
		writeErrorCode(w, http.StatusRequestEntityTooLarge, errStorageLimit, err.Error())
	case err != nil:
		writeStoreError(w, err, "project not found", s.takenText(ctx, target, projectTaken))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

const projectTaken = "a project with this name and branch is already there"

// takenText says why p could not have its name and branch: here when its space
// has one already, otherwise that its creator does elsewhere, which the
// database does not allow either.
func (s *Server) takenText(ctx context.Context, p domain.ManagedProject, here string) string {
	projects, err := s.indexer.ListManagedProjects(ctx, p.Holder())
	if err != nil || slices.ContainsFunc(projects, func(o domain.ManagedProject) bool {
		return o.ID != p.ID && o.Name == p.Name && o.Branch == p.Branch
	}) {
		return here
	}
	return "this project's creator already has one with the same name and branch in another team or among their own projects"
}

var errNoRoom = errors.New("the project does not fit into the storage limit there")

// moveProject gives the project the owner and team of target.
func (s *Server) moveProject(ctx context.Context, by domain.User, project, target domain.ManagedProject) error {
	s.deleteMu.Lock()
	defer s.deleteMu.Unlock()
	if err := s.store.MoveManagedProject(ctx, project.ID, target.OwnerID, target.TeamID); err != nil {
		return err
	}
	over, _, err := s.overStorage(ctx, target)
	if err != nil || over {
		if rerr := s.store.MoveManagedProject(context.WithoutCancel(ctx), project.ID, project.OwnerID, project.TeamID); rerr != nil {
			s.logger.Warn("project move rollback failed", "project", project.ID, "error", rerr)
		}
		return cmp.Or(err, errNoRoom)
	}
	for _, p := range []domain.ManagedProject{project, target} {
		s.dropStorageCache(ctx, p.Holder())
		s.clearQuotaBlock(ctx, p.Holder())
		if p.TeamID != "" {
			action := "managed_project.team_add"
			if p.TeamID == project.TeamID {
				action = "managed_project.team_remove"
			}
			s.auditIn(ctx, p.TeamID, by, action, "managed_project", project.ID, "success", map[string]any{"name": domain.BCEProjectLabel(project.Name, project.Branch)})
		}
	}
	s.events.Publish("project.published", map[string]any{"user_id": by.ID, "project_id": project.ID})
	return nil
}

// ---- usage ----

// repoKeyHeader carries the fingerprint of the workspace's remote address, see
// gitsync.RepoKey.
const repoKeyHeader = "X-BCE-Repo"

func requestRepoKey(r *http.Request) string {
	key := r.Header.Get(repoKeyHeader)
	if len(key) != 64 || strings.Trim(key, "0123456789abcdef") != "" {
		return ""
	}
	return key
}

// recordTeamUsage counts a call toward the team whose code it was about: the
// team of the cloud project, or for a workspace the caller's team that has its
// repository. Like all usage accounting it never fails the request.
func (s *Server) recordTeamUsage(r *http.Request, endpoint string, project domain.ManagedProject) {
	teamID, userID := project.TeamID, currentUser(r).ID
	if key := requestRepoKey(r); project.ID == "" && key != "" {
		teamID, _ = s.store.TeamForRepo(r.Context(), userID, key)
	}
	if teamID == "" {
		return
	}
	if userID == teamID { // the team's own token
		userID = ""
	}
	_ = s.store.RecordTeamUsage(r.Context(), teamID, userID, endpoint)
}

// teamUsage gives the team's daily calls. Only those who manage the team see
// who made them.
func (s *Server) teamUsage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamAnyone, true)
	if !ok {
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days < 1 || days > teamUsageMaxDays {
		days = teamUsageDays
	}
	rows, err := s.store.TeamUsage(r.Context(), t.ID, days)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	byMember := t.Role != domain.TeamMember
	if !byMember {
		sums := map[domain.TeamUsageRow]int64{}
		for _, u := range rows {
			sums[domain.TeamUsageRow{Day: u.Day, Endpoint: u.Endpoint}] += u.Count
		}
		rows = rows[:0]
		for u, n := range sums {
			u.Count = n
			rows = append(rows, u)
		}
		slices.SortFunc(rows, func(a, b domain.TeamUsageRow) int {
			return cmp.Or(strings.Compare(a.Day, b.Day), strings.Compare(a.Endpoint, b.Endpoint))
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"usage": rows, "by_member": byMember})
}

// ---- teams ----

type teamView struct {
	domain.Team
	StorageBytes int64 `json:"storage_bytes"`
	// StorageLimit is the limit that applies, the team's own or the default.
	StorageLimit int `json:"storage_limit"`
	// Searches and Enhances are those of the last teamUsageDays days, counted
	// for administrators of the deployment.
	Searches int64 `json:"searches"`
	Enhances int64 `json:"enhances"`
}

// listTeams gives the caller's teams, or with ?all=1 every team to an
// administrator of the deployment.
func (s *Server) listTeams(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), currentUser(r)
	all := r.URL.Query().Get("all") == "1"
	if all && user.Role != domain.RoleAdmin {
		writeError(w, http.StatusForbidden, "administrator access required")
		return
	}
	teams, err := s.store.ListTeams(ctx, user.ID, all)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	out, def := make([]teamView, len(teams)), s.defaultTeamStorageMB(ctx)
	for i, t := range teams {
		out[i] = teamView{Team: t, StorageBytes: s.userStorageBytes(ctx, t.ID), StorageLimit: cmp.Or(t.StorageLimitMB, def)}
		if !all {
			continue
		}
		rows, err := s.store.TeamUsage(ctx, t.ID, teamUsageDays)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		for _, u := range rows {
			if u.Endpoint == "enhance" {
				out[i].Enhances += u.Count
			} else {
				out[i].Searches += u.Count
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": out})
}

func (s *Server) getTeam(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamAnyone, true)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, teamView{Team: t, StorageBytes: s.userStorageBytes(r.Context(), t.ID), StorageLimit: s.teamStorageMB(r.Context(), t)})
}

// shortName trims a name an administrator or team member entered and checks its
// length, answering the request itself when it does not fit.
func shortName(w http.ResponseWriter, raw string, limit int) (string, bool) {
	name := strings.Join(strings.Fields(raw), " ")
	if name == "" || utf8.RuneCountInString(name) > limit {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("the name must be 1-%d characters", limit))
		return "", false
	}
	return name, true
}

func (s *Server) createTeam(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		// OwnerID lets an administrator of the deployment create a team for
		// someone else.
		OwnerID string `json:"owner_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, user := r.Context(), currentUser(r)
	admin := user.Role == domain.RoleAdmin
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if values[usageModeKey] != usageTeam {
		writeError(w, http.StatusConflict, "teams need the deployment to be set to team use")
		return
	}
	if !canCreateTeam(user, values) {
		writeError(w, http.StatusForbidden, "only administrators can create teams")
		return
	}
	name, ok := shortName(w, req.Name, teamNameMax)
	if !ok {
		return
	}
	owner := user.ID
	if admin && req.OwnerID != "" {
		if _, ok := s.enabledUser(w, r, req.OwnerID); !ok {
			return
		}
		owner = req.OwnerID
	}
	if !admin {
		teams, err := s.store.ListTeams(ctx, user.ID, false)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		owned := 0
		for _, t := range teams {
			if t.Role == domain.TeamOwner {
				owned++
			}
		}
		if owned >= maxOwnedTeams {
			writeError(w, http.StatusConflict, fmt.Sprintf("you can own at most %d teams", maxOwnedTeams))
			return
		}
	}
	t := domain.Team{ID: identity.NewID("team"), OrgID: domain.DefaultOrgID, Name: name, CreatedAt: time.Now()}
	if err := s.store.CreateTeam(ctx, t, owner); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.auditTeam(r, t, "team.create", "team", t.ID, map[string]any{"name": name})
	if t, err = s.store.TeamByID(ctx, t.ID, user.ID); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// enabledUser loads an account that can sign in, answering the request itself
// otherwise.
func (s *Server) enabledUser(w http.ResponseWriter, r *http.Request, id string) (domain.User, bool) {
	u, err := s.store.UserByID(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, 500, err.Error())
		return u, false
	}
	if err != nil || u.Disabled {
		writeError(w, http.StatusBadRequest, "this user does not exist or is disabled")
		return u, false
	}
	return u, true
}

func (s *Server) updateTeam(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name *string `json:"name"`
		// 0 restores the default for teams.
		StorageLimitMB *int  `json:"storage_limit_mb"`
		ShareReview    *bool `json:"share_review"`
	}
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, []string{domain.TeamOwner}, true)
	if !ok {
		return
	}
	meta := map[string]any{}
	if req.Name != nil {
		if t.Name, ok = shortName(w, *req.Name, teamNameMax); !ok {
			return
		}
		meta["name"] = t.Name
	}
	if req.StorageLimitMB != nil {
		if currentUser(r).Role != domain.RoleAdmin {
			writeError(w, http.StatusForbidden, "only administrators can change a team's storage limit")
			return
		}
		if t.StorageLimitMB = *req.StorageLimitMB; t.StorageLimitMB < 0 || t.StorageLimitMB > 1048576 {
			writeError(w, http.StatusBadRequest, "storage limit (MB) must be between 0 and 1048576")
			return
		}
		meta["storage_limit_mb"] = t.StorageLimitMB
	}
	if req.ShareReview != nil {
		t.ShareReview = *req.ShareReview
		meta["share_review"] = t.ShareReview
	}
	if err := s.store.UpdateTeam(r.Context(), t); err != nil {
		writeStoreError(w, err, "team not found", "")
		return
	}
	s.clearQuotaBlock(r.Context(), t.ID)
	s.auditTeam(r, t, "team.update", "team", t.ID, meta)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, []string{domain.TeamOwner}, true)
	if !ok {
		return
	}
	if err := s.store.DeleteTeam(r.Context(), t.ID); err != nil {
		writeStoreError(w, err, "team not found", "the team still has cloud projects; delete them or move them out first")
		return
	}
	s.auditTeam(r, t, "team.delete", "team", t.ID, map[string]any{"name": t.Name})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- members ----

func (s *Server) teamMembers(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamAnyone, true)
	if !ok {
		return
	}
	members, err := s.store.ListTeamMembers(r.Context(), t.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	for i, m := range members {
		members[i].AvatarURL = s.withAvatar(r.Context(), domain.User{ID: m.UserID, AvatarURL: m.AvatarURL}).AvatarURL
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

// teamRole checks a role someone is to get. Only those who lead the team make
// administrators; ownership moves through transferTeam alone.
func teamRole(w http.ResponseWriter, r *http.Request, t domain.Team, role string) bool {
	switch {
	case role != domain.TeamAdmin && role != domain.TeamMember:
		writeError(w, http.StatusBadRequest, "the role must be admin or member")
	case role == domain.TeamAdmin && !leadsTeam(r, t):
		writeError(w, http.StatusForbidden, "only the team's owner can appoint administrators")
	default:
		return true
	}
	return false
}

const ownerStays = "the owner's role changes only by handing over the team"

// addTeamMember lets an administrator of the deployment add someone directly;
// teams themselves invite.
func (s *Server) addTeamMember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, nil, true)
	if !ok || !teamRole(w, r, t, req.Role) {
		return
	}
	member, ok := s.enabledUser(w, r, req.UserID)
	if !ok {
		return
	}
	if err := s.store.SetTeamMember(r.Context(), t.ID, member.ID, req.Role); err != nil {
		writeStoreError(w, err, "team not found", ownerStays)
		return
	}
	s.auditTeam(r, t, "team.member_add", "user", member.ID, map[string]any{"name": member.Username, "role": req.Role})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// teamMember loads the member a request is about. Only those who lead the team
// may touch its administrators.
func (s *Server) teamMember(w http.ResponseWriter, r *http.Request, t domain.Team) (id, name string, ok bool) {
	id = r.PathValue("user")
	role, err := s.store.TeamRole(r.Context(), t.ID, id)
	switch {
	case err != nil:
		writeError(w, 500, err.Error())
	case role == "":
		writeError(w, http.StatusNotFound, "this person is not in the team")
	case role == domain.TeamAdmin && id != currentUser(r).ID && !leadsTeam(r, t):
		writeError(w, http.StatusForbidden, "only the team's owner can change its administrators")
	default:
		u, err := s.store.UserByID(r.Context(), id)
		if err != nil {
			writeError(w, 500, err.Error())
			return "", "", false
		}
		return id, u.Username, true
	}
	return "", "", false
}

func (s *Server) updateTeamMember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role string `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, teamManagers, true)
	if !ok || !teamRole(w, r, t, req.Role) {
		return
	}
	id, name, ok := s.teamMember(w, r, t)
	if !ok {
		return
	}
	if err := s.store.SetTeamMember(r.Context(), t.ID, id, req.Role); err != nil {
		writeStoreError(w, err, "team not found", ownerStays)
		return
	}
	s.auditTeam(r, t, "team.member_role", "user", id, map[string]any{"name": name, "role": req.Role})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// removeTeamMember also lets members leave by removing themselves.
func (s *Server) removeTeamMember(w http.ResponseWriter, r *http.Request) {
	leaving := r.PathValue("user") == currentUser(r).ID
	roles, action := teamManagers, "team.member_remove"
	if leaving {
		roles, action = teamAnyone, "team.member_leave"
	}
	t, ok := s.team(w, r, roles, true)
	if !ok {
		return
	}
	id, name, ok := s.teamMember(w, r, t)
	if !ok {
		return
	}
	if err := s.store.RemoveTeamMember(r.Context(), t.ID, id); err != nil {
		writeStoreError(w, err, "this person is not in the team", "hand over the team before leaving it")
		return
	}
	s.auditTeam(r, t, action, "user", id, map[string]any{"name": name})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// transferTeam makes someone else the owner; the previous one stays as an
// administrator. An administrator of the deployment may pick anyone.
func (s *Server) transferTeam(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, []string{domain.TeamOwner}, true)
	if !ok {
		return
	}
	next, ok := s.enabledUser(w, r, req.UserID)
	if !ok {
		return
	}
	role, err := s.store.TeamRole(r.Context(), t.ID, next.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if role == "" && currentUser(r).Role != domain.RoleAdmin {
		writeError(w, http.StatusBadRequest, "the new owner must already be in the team")
		return
	}
	if role != domain.TeamOwner {
		if err := s.store.TransferTeam(r.Context(), t.ID, next.ID); err != nil {
			writeStoreError(w, err, "team not found", "")
			return
		}
		s.auditTeam(r, t, "team.transfer", "user", next.ID, map[string]any{"name": next.Username})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- invitations ----

func (s *Server) teamInvites(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamManagers, true)
	if !ok {
		return
	}
	invites, err := s.store.ListTeamInvites(r.Context(), t.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

// createTeamInvite answers with the token of the link once. With an address the
// invitation works only for the account that has it, and is mailed there when
// the server can send mail.
func (s *Server) createTeamInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, teamManagers, true)
	if !ok || !teamRole(w, r, t, req.Role) {
		return
	}
	ctx, user := r.Context(), currentUser(r)
	email := ""
	if strings.TrimSpace(req.Email) != "" {
		if email, ok = normalizeEmail(req.Email); !ok {
			writeError(w, http.StatusBadRequest, "invalid email address")
			return
		}
	}
	pending, err := s.store.ListTeamInvites(ctx, t.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	now := time.Now()
	pending = slices.DeleteFunc(pending, func(v domain.TeamInvite) bool { return !v.ExpiresAt.After(now) })
	if len(pending) >= maxTeamInvites {
		writeError(w, http.StatusConflict, "too many open invitations; withdraw some first")
		return
	}
	token := teamInvitePrefix + identity.NewToken(24)
	invite := domain.TeamInvite{ID: identity.NewID("inv"), TeamID: t.ID, TokenHash: hashToken(token), Email: email, Role: req.Role,
		CreatedBy: user.ID, CreatedAt: now, ExpiresAt: now.Add(teamInviteStays)}
	if err := s.store.CreateTeamInvite(ctx, invite); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// Without the mail the link still works; the limits keep an address from
	// being flooded.
	mailed := false
	if email != "" && s.smtpConfigured() && s.config.PublicURL != "" &&
		s.allowRPM(ctx, user.ID, "team_invite", inviteMailsPerMinute) && s.regCooldownArm(ctx, "invite:"+email) {
		link := s.config.PublicURL + "/#invite=" + token
		text := fmt.Sprintf("%s 邀请您加入 BCE 团队「%s」。\n\n打开链接加入（7 天内有效，仅可使用一次）：\n%s\n", user.Username, t.Name, link)
		if err := s.sendMail(email, "邀请您加入团队「"+t.Name+"」", text, inviteMailHTML(user.Username, t.Name, link)); err != nil {
			s.logger.Warn("team invitation mail failed", "error", err)
		} else {
			mailed = true
		}
	}
	s.auditTeam(r, t, "team.invite", "team_invite", invite.ID, map[string]any{"email": email, "role": req.Role})
	writeJSON(w, http.StatusCreated, map[string]any{"invite": invite, "token": token, "mailed": mailed})
}

func inviteMailHTML(inviter, team, link string) string {
	const font = `font-family:'Helvetica Neue',Arial,'PingFang SC','Microsoft YaHei',sans-serif;`
	inviter, team, link = html.EscapeString(inviter), html.EscapeString(team), html.EscapeString(link)
	return `<!doctype html>
<html lang="zh"><head><meta charset="utf-8"></head>
<body style="margin:0;padding:0;background:#faf9f7;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#faf9f7;"><tr><td align="center" style="padding:48px 16px;">
  <table role="presentation" width="440" cellpadding="0" cellspacing="0" style="max-width:440px;width:100%;background:#ffffff;border:1px solid #e8e6e1;border-radius:10px;">
  <tr><td style="padding:30px 36px 0;` + font + `font-size:20px;font-weight:600;color:#171512;">加入团队「` + team + `」</td></tr>
  <tr><td style="padding:12px 36px 0;` + font + `font-size:14px;line-height:22px;color:#5e5a53;">` + inviter + ` 邀请您加入 BCE 上的这个团队，加入后可以使用团队的代码仓库和云端项目。</td></tr>
  <tr><td style="padding:22px 36px 0;"><a href="` + link + `" style="display:inline-block;padding:10px 20px;border-radius:6px;background:#171512;color:#ffffff;text-decoration:none;` + font + `font-size:14px;">加入团队</a></td></tr>
  <tr><td style="padding:18px 36px 30px;` + font + `font-size:12px;line-height:19px;color:#6f6a62;">链接 7 天内有效，仅可使用一次。如果您不认识邀请人，请忽略本邮件。</td></tr>
  </table>
</td></tr></table>
</body></html>`
}

func (s *Server) deleteTeamInvite(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamManagers, true)
	if !ok {
		return
	}
	id := r.PathValue("invite")
	if err := s.store.DeleteTeamInvite(r.Context(), t.ID, id); err != nil {
		writeStoreError(w, err, "invitation not found", "")
		return
	}
	s.auditTeam(r, t, "team.invite_withdraw", "team_invite", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// openInvite checks the invitation whose token is in the request body; the link
// keeps it in the fragment, which never reaches a server log.
func (s *Server) openInvite(w http.ResponseWriter, r *http.Request) (domain.TeamInvite, domain.Team, bool) {
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return domain.TeamInvite{}, domain.Team{}, false
	}
	ctx, user := r.Context(), currentUser(r)
	invite, err := s.store.TeamInviteByHash(ctx, hashToken(req.Token))
	var t domain.Team
	if err == nil {
		t, err = s.store.TeamByID(ctx, invite.TeamID, user.ID)
	}
	switch {
	case err != nil && !errors.Is(err, store.ErrNotFound):
		writeError(w, 500, err.Error())
	case err == nil && t.Role != "":
		return invite, t, true // already in, whatever became of the invitation
	case err != nil || invite.UsedAt != nil || time.Now().After(invite.ExpiresAt) || !s.inviterActive(ctx, invite):
		writeError(w, http.StatusGone, "this invitation has been used, withdrawn or has expired")
	case invite.Email != "" && !strings.EqualFold(invite.Email, user.Email):
		writeError(w, http.StatusForbidden, "this invitation is for another email address")
	default:
		return invite, t, true
	}
	return invite, t, false
}

// inviterActive is false for what a disabled or deleted account sent.
func (s *Server) inviterActive(ctx context.Context, invite domain.TeamInvite) bool {
	u, err := s.store.UserByID(ctx, invite.CreatedBy)
	return err == nil && !u.Disabled
}

func (s *Server) previewInvite(w http.ResponseWriter, r *http.Request) {
	invite, t, ok := s.openInvite(w, r)
	if !ok {
		return
	}
	inviter := ""
	if u, err := s.store.UserByID(r.Context(), invite.CreatedBy); err == nil {
		inviter = u.Username
	}
	writeJSON(w, http.StatusOK, map[string]any{"team_id": t.ID, "team": t.Name, "role": invite.Role, "inviter": inviter, "members": t.Members, "joined": t.Role != ""})
}

func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	invite, t, ok := s.openInvite(w, r)
	if !ok {
		return
	}
	if user := currentUser(r); t.Role == "" {
		if err := s.store.AcceptTeamInvite(r.Context(), invite.ID, user.ID); err != nil {
			if errors.Is(err, store.ErrConflict) {
				writeError(w, http.StatusGone, "this invitation has been used, withdrawn or has expired")
				return
			}
			writeError(w, 500, err.Error())
			return
		}
		s.auditTeam(r, t, "team.member_join", "user", user.ID, map[string]any{"name": user.Username, "role": invite.Role})
	}
	writeJSON(w, http.StatusOK, map[string]any{"team_id": t.ID, "team": t.Name})
}

// ---- repositories ----

// teamRepos also names the caller's workspaces whose repository the team does
// not have yet, for the dialog that adds one.
func (s *Server) teamRepos(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamAnyone, false)
	if !ok {
		return
	}
	repos, err := s.store.ListTeamRepos(r.Context(), t.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	refs, err := s.store.BCEProjectRefs(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	known := map[string]bool{}
	for _, repo := range repos {
		for _, k := range repo.Keys {
			known[k.Key] = true
		}
	}
	workspaces := []string{}
	for _, ref := range refs {
		if ref.RepoKey != "" && !known[ref.RepoKey] {
			known[ref.RepoKey] = true
			workspaces = append(workspaces, ref.Name)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"repos": repos, "workspaces": workspaces})
}

type repoSource struct {
	// Address is a clone address, Workspace the name of one of the caller's
	// projects; one of them identifies the repository.
	Address   string `json:"address"`
	Workspace string `json:"workspace"`
}

func (s *Server) repoSourceKey(w http.ResponseWriter, r *http.Request, src repoSource) (domain.TeamRepoKey, bool) {
	if src.Workspace == "" {
		key, name, ok := gitsync.RepoKey(src.Address)
		if !ok {
			writeError(w, http.StatusBadRequest, "enter the address the repository is cloned from")
		}
		return domain.TeamRepoKey{Key: key, Label: name}, ok
	}
	refs, err := s.store.BCEProjectRefs(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return domain.TeamRepoKey{}, false
	}
	for _, ref := range refs {
		if ref.Name == src.Workspace && ref.RepoKey != "" {
			return domain.TeamRepoKey{Key: ref.RepoKey, Label: ref.Name}, true
		}
	}
	writeError(w, http.StatusBadRequest, "this project has not reported its repository; update the client and search once")
	return domain.TeamRepoKey{}, false
}

const repoTaken = "the team already has this repository"

func (s *Server) createTeamRepo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		repoSource
	}
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, teamManagers, false)
	if !ok {
		return
	}
	key, ok := s.repoSourceKey(w, r, req.repoSource)
	if !ok {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = key.Label[strings.LastIndexByte(key.Label, '/')+1:]
	}
	name, ok := shortName(w, req.Name, 128)
	if !ok {
		return
	}
	repo := domain.TeamRepo{ID: identity.NewID("repo"), TeamID: t.ID, Name: name, CreatedAt: time.Now(), Keys: []domain.TeamRepoKey{key}}
	if err := s.store.CreateTeamRepo(r.Context(), repo); err != nil {
		writeStoreError(w, err, "team not found", repoTaken)
		return
	}
	s.auditTeam(r, t, "team.repo_add", "team_repo", repo.ID, map[string]any{"name": name})
	writeJSON(w, http.StatusCreated, repo)
}

func (s *Server) deleteTeamRepo(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamManagers, false)
	if !ok {
		return
	}
	id := r.PathValue("repo")
	if err := s.store.DeleteTeamRepo(r.Context(), t.ID, id); err != nil {
		writeStoreError(w, err, "repository not found", "")
		return
	}
	s.auditTeam(r, t, "team.repo_remove", "team_repo", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) addTeamRepoKey(w http.ResponseWriter, r *http.Request) {
	var req repoSource
	if !decode(w, r, &req) {
		return
	}
	t, ok := s.team(w, r, teamManagers, false)
	if !ok {
		return
	}
	key, ok := s.repoSourceKey(w, r, req)
	if !ok {
		return
	}
	id := r.PathValue("repo")
	if err := s.store.AddTeamRepoKey(r.Context(), t.ID, id, key); err != nil {
		writeStoreError(w, err, "repository not found", repoTaken)
		return
	}
	s.auditTeam(r, t, "team.repo_address", "team_repo", id, map[string]any{"name": key.Label})
	writeJSON(w, http.StatusOK, key)
}
