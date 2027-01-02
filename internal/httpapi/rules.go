package httpapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Development rules belong to the company, a team, a project or a person.
// Agents get the ones that go with a task next to their search results or by
// asking for them; the console is where people write, import and try them.

const (
	ruleTitleMax   = 80
	ruleBodyMax    = 4000
	ruleReasonMax  = 500
	rulePathsMax   = 20
	ruleTopicsMax  = 12
	ruleTopicChars = 80
	maxRules       = 500 // per company, team, person or project
	maxRuleImport  = 200

	// ruleTextMax bounds a document to import, in bytes.
	ruleTextMax = 200 << 10
	// ruleImportRPM bounds imports, each of which may take many model calls.
	ruleImportRPM = 10
	// ruleHitFiles is how many of the files a search found count as involved.
	ruleHitFiles = 8

	// ruleSessionTTL is how long an agent's session is taken to remember a
	// rule it was given; until then it only gets the title again.
	ruleSessionTTL  = 30 * time.Minute
	maxRuleSessions = 5000
	sessionHeader   = "X-Request-Session-Id"
)

// ---- projects ----

// ruleProject is a repository or cloud project rules can be for. ID names it in
// requests: the team it belongs to, empty for the caller's own, and its key.
type ruleProject struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	TeamID string `json:"team_id,omitempty"`
	// Key goes into the rules, Keys are all under which the project is known.
	Key  string   `json:"key"`
	Keys []string `json:"keys"`
	// Workspaces and Cloud are the caller's projects behind it, by name and ID.
	Workspaces []string `json:"workspaces"`
	Cloud      []string `json:"cloud"`
	CanEdit    bool     `json:"can_edit"`
	// Files tells whether there is content to read instruction files from.
	Files     bool `json:"files"`
	snapshots []string
}

// nameRuleKey is the key of a project whose repository is not known.
func nameRuleKey(name string) string { return "name:" + name }

func cloudRuleKey(p domain.ManagedProject) string {
	if p.Git != nil {
		if key, _, ok := gitsync.RepoKey(p.Git.RemoteURL); ok {
			return key
		}
	}
	return nameRuleKey(p.Name)
}

// repoRuleKeys includes the name: a team's cloud project without a remote
// address is taken for the repository of that name.
func repoRuleKeys(repo domain.TeamRepo) []string {
	var keys []string
	for _, k := range repo.Keys {
		keys = append(keys, k.Key)
	}
	return append(keys, nameRuleKey(repo.Name))
}

// orgRulesOpenKey makes the company's rules apply to every account. Without it
// they are for the members of teams: on a public deployment the other accounts
// belong to strangers.
const orgRulesOpenKey = "org_rules_open"

func orgRules(values map[string]string, user domain.User, inTeam bool) bool {
	return values[usageModeKey] == usageTeam && (inTeam || user.Role == domain.RoleAdmin || values[orgRulesOpenKey] == "true")
}

// ruleTeams gives the caller's teams, none while the deployment is used by one
// person, and tells whether the company's rules are for the caller (org).
func (s *Server) ruleTeams(ctx context.Context, user domain.User) (teams []domain.Team, org bool, err error) {
	values, err := s.store.GetSettings(ctx)
	if err != nil || values[usageModeKey] != usageTeam {
		return nil, false, err
	}
	teams, err = s.store.ListTeams(ctx, user.ID, false)
	return teams, orgRules(values, user, len(teams) > 0), err
}

// ruleProjects lists the projects of the caller and the caller's teams. A
// repository is one project however many workspaces and branches it has.
func (s *Server) ruleProjects(ctx context.Context, user domain.User, teams []domain.Team) ([]*ruleProject, error) {
	out := []*ruleProject{}
	add := func(teamID, key, label string, edit bool) *ruleProject {
		for _, p := range out {
			if p.TeamID == teamID && slices.Contains(p.Keys, key) {
				return p
			}
		}
		p := &ruleProject{ID: teamID + ":" + key, Label: label, TeamID: teamID, Key: key, Keys: []string{key}, Workspaces: []string{}, Cloud: []string{}, CanEdit: edit}
		out = append(out, p)
		return p
	}
	cloud := func(holder, teamID string, edit bool) error {
		projects, err := s.indexer.ListManagedProjects(ctx, holder)
		for _, m := range projects {
			p := add(teamID, cloudRuleKey(m), m.Name, edit)
			p.Cloud = append(p.Cloud, m.ID)
			if m.SnapshotID != "" {
				p.snapshots = append(p.snapshots, m.SnapshotID)
			}
		}
		return err
	}
	for _, t := range teams {
		edit := slices.Contains(teamManagers, t.Role)
		repos, err := s.store.ListTeamRepos(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		for _, repo := range repos {
			if len(repo.Keys) == 0 {
				continue
			}
			add(t.ID, repo.Keys[0].Key, repo.Name, edit).Keys = repoRuleKeys(repo)
		}
		if err := cloud(t.ID, t.ID, edit); err != nil {
			return nil, err
		}
	}
	refs, err := s.store.BCEProjectRefs(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	// The main branch says best what the instruction files are.
	slices.SortStableFunc(refs, func(a, b domain.BCEProjectRef) int { return branchRank(a) - branchRank(b) })
	keys := map[string]string{}
	for _, ref := range refs {
		keys[ref.Name] = cmp.Or(keys[ref.Name], ref.RepoKey)
	}
	for _, ref := range refs {
		key, teamID := cmp.Or(keys[ref.Name], nameRuleKey(ref.Name)), ""
		for _, p := range out {
			if p.TeamID != "" && slices.Contains(p.Keys, key) {
				teamID = p.TeamID
				break
			}
		}
		p := add(teamID, key, ref.Name, true)
		if !slices.Contains(p.Workspaces, ref.Name) {
			p.Workspaces = append(p.Workspaces, ref.Name)
		}
		if ref.SnapshotID != "" {
			p.snapshots = append(p.snapshots, ref.SnapshotID)
		}
	}
	if err := cloud(user.ID, "", true); err != nil {
		return nil, err
	}
	for _, p := range out {
		p.Files = len(p.snapshots) > 0
		// As in requestKeys, a workspace is also known by its name, unless that is
		// another project's only key.
		for _, name := range p.Workspaces {
			key := nameRuleKey(name)
			if !slices.ContainsFunc(out, func(o *ruleProject) bool { return o.TeamID == p.TeamID && slices.Contains(o.Keys, key) }) {
				p.Keys = append(p.Keys, key)
			}
		}
	}
	return out, nil
}

func branchRank(ref domain.BCEProjectRef) int {
	switch {
	case ref.Branch == "main" || ref.Branch == "master":
		return 0
	case !ref.Worktree:
		return 1
	}
	return 2
}

// ruleAccess is what the caller may see and change.
type ruleAccess struct {
	user     domain.User
	teams    []domain.Team
	org      bool // whether the company's rules are for them
	projects []*ruleProject
}

func (s *Server) ruleAccess(w http.ResponseWriter, r *http.Request, projects bool) (ruleAccess, bool) {
	a, err := s.accessOf(r.Context(), currentUser(r), projects)
	if err != nil {
		writeError(w, 500, err.Error())
		return a, false
	}
	return a, true
}

func (s *Server) accessOf(ctx context.Context, user domain.User, projects bool) (a ruleAccess, err error) {
	a.user = user
	if a.teams, a.org, err = s.ruleTeams(ctx, user); err == nil && projects {
		a.projects, err = s.ruleProjects(ctx, user, a.teams)
	}
	return a, err
}

func (a ruleAccess) teamIDs() []string {
	ids := make([]string, len(a.teams))
	for i, t := range a.teams {
		ids[i] = t.ID
	}
	return ids
}

func (a ruleAccess) project(id string) *ruleProject {
	for _, p := range a.projects {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// mayEdit decides about the rules of the company (org), a team or a person.
func (a ruleAccess) mayEdit(org bool, teamID, userID string) bool {
	if org {
		return a.org && a.user.Role == domain.RoleAdmin
	}
	if teamID != "" {
		return slices.ContainsFunc(a.teams, func(t domain.Team) bool { return t.ID == teamID && slices.Contains(teamManagers, t.Role) })
	}
	return userID == a.user.ID
}

func (a ruleAccess) canEdit(r domain.DevRule) bool {
	return a.mayEdit(r.Scope == domain.RuleOrg, r.TeamID, r.UserID)
}

// visibleRules leaves out the drafts and disabled rules others work on.
func (s *Server) visibleRules(ctx context.Context, a ruleAccess) ([]domain.DevRule, error) {
	rules, err := s.store.ListRules(ctx, domain.RuleFilter{Org: a.org, TeamIDs: a.teamIDs(), UserID: a.user.ID})
	return slices.DeleteFunc(rules, func(r domain.DevRule) bool { return r.Status != domain.RuleActive && !a.canEdit(r) }), err
}

type ruleView struct {
	domain.DevRule
	CanEdit bool `json:"can_edit"`
	Tokens  int  `json:"tokens"`
}

func (a ruleAccess) view(r domain.DevRule) ruleView {
	return ruleView{DevRule: r, CanEdit: a.canEdit(r), Tokens: indexer.RuleTokens(r.RuleSettings)}
}

// ---- console ----

func (s *Server) listRules(w http.ResponseWriter, r *http.Request) {
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	rules, err := s.visibleRules(r.Context(), a)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	out := make([]ruleView, len(rules))
	for i, rule := range rules {
		out[i] = a.view(rule)
	}
	type teamRef struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		CanEdit bool   `json:"can_edit"`
	}
	teams := make([]teamRef, len(a.teams))
	for i, t := range a.teams {
		teams[i] = teamRef{t.ID, t.Name, slices.Contains(teamManagers, t.Role)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out, "projects": a.projects, "teams": teams, "org": a.org, "can_edit_org": a.mayEdit(true, "", ""), "always_limit": indexer.RuleAlwaysTokens})
}

// rule loads the rule in the path; only those who can see it learn it exists.
func (s *Server) rule(w http.ResponseWriter, r *http.Request, id string, edit bool) (domain.DevRule, ruleAccess, bool) {
	a, ok := s.ruleAccess(w, r, false)
	if !ok {
		return domain.DevRule{}, a, false
	}
	rule, err := s.store.RuleByID(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, 500, err.Error())
		return rule, a, false
	}
	canEdit := err == nil && a.canEdit(rule)
	visible := canEdit || err == nil && rule.Status == domain.RuleActive &&
		(rule.Scope == domain.RuleOrg && a.org || rule.TeamID != "" && slices.Contains(a.teamIDs(), rule.TeamID))
	switch {
	case !visible:
		writeError(w, http.StatusNotFound, "rule not found")
	case edit && !canEdit:
		writeError(w, http.StatusForbidden, "you cannot change this rule")
	default:
		return rule, a, true
	}
	return rule, a, false
}

func (s *Server) getRule(w http.ResponseWriter, r *http.Request) {
	rule, a, ok := s.rule(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	versions, err := s.store.RuleVersions(r.Context(), rule.ID)
	if err == nil {
		var uses map[string]int64
		if uses, err = s.store.RuleUses(r.Context(), rule.ID); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"rule": a.view(rule), "versions": versions, "uses": uses})
			return
		}
	}
	writeError(w, 500, err.Error())
}

// ruleTarget says whom new rules are for.
type ruleTarget struct {
	Scope   string `json:"scope"`
	TeamID  string `json:"team_id"`
	Project string `json:"project"` // ruleProject.ID
}

// resolve turns the target into a rule without content, checking that the
// caller may write rules there. It answers the request itself otherwise.
func (t ruleTarget) resolve(w http.ResponseWriter, a ruleAccess) (domain.DevRule, bool) {
	rule := domain.DevRule{Scope: t.Scope}
	switch t.Scope {
	case domain.RuleOrg:
	case domain.RuleTeam:
		rule.TeamID = t.TeamID
	case domain.RuleUser:
		rule.UserID = a.user.ID
	case domain.RuleProject:
		p := a.project(t.Project)
		if p == nil {
			writeError(w, http.StatusBadRequest, "choose the project the rule is for")
			return rule, false
		}
		rule.ProjectKey, rule.Project, rule.TeamID = p.Key, p.Label, p.TeamID
		if p.TeamID == "" {
			rule.UserID = a.user.ID
		}
	default:
		writeError(w, http.StatusBadRequest, "choose whom the rule is for")
		return rule, false
	}
	if t.Scope == domain.RuleTeam && t.TeamID == "" || !a.canEdit(rule) {
		writeError(w, http.StatusForbidden, "you cannot write rules there")
		return rule, false
	}
	return rule, true
}

func cleanRule(w http.ResponseWriter, v *domain.RuleSettings) bool {
	problem := tidyRule(v)
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
	}
	return problem == ""
}

// tidyRule trims what an author entered and returns what keeps it from being a
// usable rule, empty when nothing does.
func tidyRule(v *domain.RuleSettings) (problem string) {
	list := func(in []string) []string {
		var out []string
		for _, item := range in {
			if item = strings.TrimSpace(item); item != "" && !slices.Contains(out, item) {
				out = append(out, item)
			}
		}
		return out
	}
	v.Title = strings.Join(strings.Fields(v.Title), " ")
	v.Body, v.Reason, v.Origin = strings.TrimSpace(v.Body), strings.TrimSpace(v.Reason), strings.TrimSpace(v.Origin)
	v.Paths, v.Topics = list(v.Paths), list(v.Topics)
	if v.Trigger != domain.RuleFiles {
		v.Paths = nil
	}
	if v.Trigger != domain.RuleTopic {
		v.Topics = nil
	}
	long := func(text string, limit int) bool { return utf8.RuneCountInString(text) > limit }
	switch {
	case v.Title == "" || long(v.Title, ruleTitleMax):
		problem = fmt.Sprintf("the title must be 1-%d characters", ruleTitleMax)
	case long(v.Body, ruleBodyMax):
		problem = fmt.Sprintf("the rule must not be longer than %d characters", ruleBodyMax)
	case long(v.Reason, ruleReasonMax) || long(v.Origin, ruleReasonMax):
		problem = fmt.Sprintf("the reason must not be longer than %d characters", ruleReasonMax)
	case !slices.Contains([]string{domain.RuleAlways, domain.RuleTopic, domain.RuleFiles, domain.RuleManual}, v.Trigger):
		problem = "choose when the rule applies"
	case v.Trigger == domain.RuleFiles && (len(v.Paths) == 0 || len(v.Paths) > rulePathsMax):
		problem = fmt.Sprintf("enter 1-%d file patterns", rulePathsMax)
	case v.Trigger == domain.RuleTopic && (len(v.Topics) == 0 || len(v.Topics) > ruleTopicsMax):
		problem = fmt.Sprintf("enter 1-%d descriptions of the tasks the rule is for", ruleTopicsMax)
	case slices.ContainsFunc(v.Paths, func(p string) bool { return len(p) > 200 || !indexer.ValidRulePath(p) }):
		problem = "one of the file patterns is not valid"
	case slices.ContainsFunc(v.Topics, func(t string) bool { return long(t, ruleTopicChars) }):
		problem = fmt.Sprintf("a task description must not be longer than %d characters", ruleTopicChars)
	}
	return problem
}

func validRuleStatus(w http.ResponseWriter, status string) bool {
	ok := status == domain.RuleActive || status == domain.RuleDraft || status == domain.RuleDisabled
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown rule status")
	}
	return ok
}

// ruleCount counts the rules that share a limit with one for target: those of
// the same project, or those a company, team or person has for all projects.
func ruleCount(rules []domain.DevRule, target domain.DevRule) (n int) {
	for _, r := range rules {
		if r.Scope == target.Scope && r.ProjectKey == target.ProjectKey {
			n++
		}
	}
	return n
}

// roomForRules checks the limit of whoever the new rules belong to.
func (s *Server) roomForRules(w http.ResponseWriter, r *http.Request, target domain.DevRule, more int) bool {
	filter := domain.RuleFilter{Org: target.Scope == domain.RuleOrg, UserID: target.UserID}
	if target.TeamID != "" {
		filter.TeamIDs = []string{target.TeamID}
	}
	rules, err := s.store.ListRules(r.Context(), filter)
	switch {
	case err != nil:
		writeError(w, 500, err.Error())
	case ruleCount(rules, target)+more > maxRules:
		writeError(w, http.StatusConflict, fmt.Sprintf("there can be at most %d rules; delete some first", maxRules))
	default:
		return true
	}
	return false
}

// rulesLike finds the rules the author can see that say about the same.
func (s *Server) rulesLike(ctx context.Context, a ruleAccess, rule domain.DevRule) ([]domain.DevRule, error) {
	rules, err := s.visibleRules(ctx, a)
	if err != nil {
		return nil, err
	}
	rules = slices.DeleteFunc(rules, func(o domain.DevRule) bool {
		return o.ID == rule.ID || o.Status == domain.RuleDisabled || o.Scope == domain.RuleProject && rule.Scope == domain.RuleProject && o.ProjectKey != rule.ProjectKey
	})
	return s.indexer.SimilarRules(ctx, rule.RuleSettings, rules), nil
}

// similarRules answers with the rules that say about the same, for the author
// to decide. It reports whether it did.
func (s *Server) similarRules(w http.ResponseWriter, r *http.Request, a ruleAccess, rule domain.DevRule) bool {
	similar, err := s.rulesLike(r.Context(), a, rule)
	if err != nil {
		writeError(w, 500, err.Error())
		return true
	}
	if len(similar) == 0 {
		return false
	}
	out := make([]ruleView, len(similar))
	for i, o := range similar {
		out[i] = a.view(o)
	}
	writeJSON(w, http.StatusOK, map[string]any{"similar": out})
	return true
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ruleTarget
		domain.RuleSettings
		Status string `json:"status"`
		Force  bool   `json:"force"`
	}
	if !decode(w, r, &req) || !cleanRule(w, &req.RuleSettings) || !validRuleStatus(w, req.Status) {
		return
	}
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	rule, ok := req.resolve(w, a)
	if !ok || !s.roomForRules(w, r, rule, 1) {
		return
	}
	rule.RuleSettings, rule.Status = req.RuleSettings, req.Status
	if !req.Force && rule.Status == domain.RuleActive && s.similarRules(w, r, a, rule) {
		return
	}
	now := time.Now()
	rule.ID, rule.Version, rule.CreatedAt, rule.UpdatedAt, rule.UpdatedBy = identity.NewID("rule"), 1, now, now, a.user.ID
	if err := s.store.SaveRules(r.Context(), []domain.DevRule{rule}, nil); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.auditRule(r, rule, "rule.create", nil)
	writeJSON(w, http.StatusCreated, map[string]any{"rule": a.view(rule)})
}

const ruleChanged = "somebody else changed the rule in the meantime; reload the page"

func (s *Server) updateRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		domain.RuleSettings
		// Version is the one the author started from.
		Version int  `json:"version"`
		Force   bool `json:"force"`
	}
	if !decode(w, r, &req) || !cleanRule(w, &req.RuleSettings) {
		return
	}
	rule, a, ok := s.rule(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if req.Version != rule.Version {
		writeError(w, http.StatusConflict, ruleChanged)
		return
	}
	reworded := req.Title != rule.Title || req.Body != rule.Body
	req.Origin = rule.Origin
	rule.RuleSettings = req.RuleSettings
	if !req.Force && reworded && rule.Status == domain.RuleActive && s.similarRules(w, r, a, rule) {
		return
	}
	rule.Version, rule.UpdatedAt, rule.UpdatedBy = rule.Version+1, time.Now(), a.user.ID
	if err := s.store.SaveRules(r.Context(), []domain.DevRule{rule}, nil); err != nil {
		writeStoreError(w, err, "rule not found", ruleChanged)
		return
	}
	s.auditRule(r, rule, "rule.update", map[string]any{"version": rule.Version})
	writeJSON(w, http.StatusOK, map[string]any{"rule": a.view(rule)})
}

func (s *Server) setRuleStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Status string `json:"status"`
		// Version is the one the caller has seen: nobody publishes a text they
		// have not read.
		Version int `json:"version"`
	}
	if !decode(w, r, &req) || !validRuleStatus(w, req.Status) {
		return
	}
	rule, a, ok := s.rule(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if req.Version != rule.Version {
		writeError(w, http.StatusConflict, ruleChanged)
		return
	}
	rule.Status = req.Status
	if err := s.store.SetRuleStatus(r.Context(), rule); err != nil {
		writeStoreError(w, err, "rule not found", ruleChanged)
		return
	}
	s.auditRule(r, rule, "rule.status", map[string]any{"status": req.Status})
	writeJSON(w, http.StatusOK, map[string]any{"rule": a.view(rule)})
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request) {
	rule, _, ok := s.rule(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if err := s.store.DeleteRule(r.Context(), rule.ID); err != nil {
		writeStoreError(w, err, "rule not found", "")
		return
	}
	s.auditRule(r, rule, "rule.delete", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// auditRule records changes others are affected by; personal rules are nobody
// else's business.
func (s *Server) auditRule(r *http.Request, rule domain.DevRule, action string, metadata map[string]any) {
	if rule.UserID != "" {
		return
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	if _, ok := metadata["name"]; !ok {
		metadata["name"] = rule.Title
	}
	s.auditIn(r.Context(), rule.TeamID, currentUser(r), action, "rule", rule.ID, "success", metadata)
}

type ruleHit struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
	Full   bool   `json:"full"`
}

func ruleHits(matches []indexer.RuleMatch) []ruleHit {
	out := make([]ruleHit, len(matches))
	for i, m := range matches {
		out[i] = ruleHit{m.Rule.ID, m.Rule.Title, m.Reason, m.Detail, m.Full}
	}
	return out
}

// tryRules shows which rules a task would bring along, without counting it as a
// use.
func (s *Server) tryRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Task    string   `json:"task"`
		Files   []string `json:"files"`
		Project string   `json:"project"`
	}
	if !decode(w, r, &req) || !ruleTaskFits(w, req.Task, req.Files, nil) {
		return
	}
	if !s.enforceRPM(w, r, "rules", s.userQuotaSettings(r.Context(), currentUser(r)).RPMRetrieval, "rules") {
		return
	}
	a, ok := s.ruleAccess(w, r, req.Project != "")
	if !ok {
		return
	}
	rules, err := s.visibleRules(r.Context(), a)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	project := a.project(req.Project)
	if req.Project != "" && project == nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	rules = slices.DeleteFunc(rules, func(v domain.DevRule) bool {
		return v.Status != domain.RuleActive || project != nil && !ruleApplies(v, project.TeamID, project.Keys)
	})
	ctx := indexer.WithOperation(r.Context(), indexer.NewOperation(a.user.ID, ""))
	matches := indexer.SelectRules(rules, indexer.RuleTask{Text: req.Task, Files: req.Files, Topics: s.indexer.MatchRuleTopics(ctx, rules, req.Task)})
	text := indexer.RenderRules(matches, nil)
	tokens := 0
	for _, m := range matches {
		if m.Full {
			tokens += indexer.RuleTokens(m.Rule.RuleSettings)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": ruleHits(matches), "tokens": tokens, "text": text})
}

func ruleTaskFits(w http.ResponseWriter, task string, files, ids []string) bool {
	ok := len(task) <= 32<<10 && len(files) <= 100 && len(ids) <= 50 && !slices.ContainsFunc(files, func(f string) bool { return len(f) > 1024 })
	if !ok {
		writeError(w, http.StatusBadRequest, "the task is too long or names too many files")
	}
	return ok
}

// ---- import ----

// projectRuleFiles gives the instruction files of a project from the first of
// its snapshots that has any.
func (s *Server) projectRuleFiles(ctx context.Context, p *ruleProject) ([]indexer.SnapshotRuleFile, error) {
	for _, id := range p.snapshots[:min(len(p.snapshots), 5)] {
		files, err := s.indexer.SnapshotRuleFiles(ctx, id)
		if err != nil || len(files) > 0 {
			return files, err
		}
	}
	return nil, nil
}

func (s *Server) ruleFiles(w http.ResponseWriter, r *http.Request) {
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	p := a.project(r.URL.Query().Get("project"))
	if p == nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	files, err := s.projectRuleFiles(r.Context(), p)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": paths})
}

// parseRules splits a document into drafts without saving anything. The
// document is a file of a project, an uploaded file or pasted text.
func (s *Server) parseRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		// Project has the file at Path; otherwise it is the one the rules are
		// probably for.
		Project string `json:"project"`
		Path    string `json:"path"`
		Name    string `json:"name"`
		Text    string `json:"text"`
		// Data is an uploaded file in base64.
		Data string `json:"data"`
	}
	if !decode(w, r, &req) || !s.enforceRPM(w, r, "rule-import", ruleImportRPM, "rule import") {
		return
	}
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	ctx := r.Context()
	name, text, hash := cmp.Or(req.Path, req.Name), req.Text, ""
	switch {
	case req.Path != "":
		p := a.project(req.Project)
		if p == nil {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		files, err := s.projectRuleFiles(ctx, p)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		i := slices.IndexFunc(files, func(f indexer.SnapshotRuleFile) bool { return f.Path == req.Path })
		if i < 0 {
			writeError(w, http.StatusNotFound, "the project no longer has this file")
			return
		}
		hash = files[i].Hash
		if text, err = s.indexer.ReadRuleFile(ctx, files[i]); err != nil {
			writeError(w, 500, err.Error())
			return
		}
	case req.Data != "":
		raw, err := base64.StdEncoding.DecodeString(req.Data)
		if err == nil && strings.HasSuffix(strings.ToLower(req.Name), ".docx") {
			text, err = indexer.ReadDocx(raw)
		} else if err == nil {
			text = string(raw)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	switch {
	case strings.TrimSpace(text) == "":
		writeError(w, http.StatusBadRequest, "there is no text in this file")
		return
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		writeError(w, http.StatusBadRequest, "this is not a text file; use Markdown, text or Word (.docx)")
		return
	case len(text) > ruleTextMax:
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the document is longer than %d KB; import it in parts", ruleTextMax>>10))
		return
	}
	existing, err := s.visibleRules(ctx, a)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// The rules of other projects are no reason to leave one out.
	about := a.project(req.Project)
	existing = slices.DeleteFunc(existing, func(v domain.DevRule) bool {
		return v.Status == domain.RuleDisabled || v.Scope == domain.RuleProject && (about == nil || !ruleApplies(v, about.TeamID, about.Keys))
	})
	text, preset := indexer.ReadRuleHeader(req.Path, text)
	drafts, byModel, partly := s.indexer.SplitRules(indexer.WithOperation(ctx, indexer.NewOperation(a.user.ID, "")), text, preset, existing)
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "text": text, "hash": hash, "drafts": drafts, "by_model": byModel, "partly": partly})
}

// importRules publishes checked drafts together. Without any it only notes that
// the current state of the file has been looked at.
func (s *Server) importRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ruleTarget
		Status string `json:"status"`
		Rules  []struct {
			domain.RuleSettings
			// ReplaceID is the existing rule this one takes the place of, if it
			// belongs to the same and the import is not just a draft.
			ReplaceID string `json:"replace_id"`
		} `json:"rules"`
		// Source is set when the rules come from a file of a project.
		Source *struct {
			Project string `json:"project"`
			Path    string `json:"path"`
			Hash    string `json:"hash"`
		} `json:"source"`
	}
	if !decode(w, r, &req) || !validRuleStatus(w, req.Status) {
		return
	}
	if len(req.Rules) > maxRuleImport || len(req.Rules) == 0 && req.Source == nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("import 1-%d rules at a time", maxRuleImport))
		return
	}
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	target, ok := req.resolve(w, a)
	if !ok {
		return
	}
	now := time.Now()
	var source *domain.RuleSource
	if req.Source != nil {
		if a.project(req.Source.Project) == nil || req.Source.Path == "" || len(req.Source.Hash) > 128 {
			writeError(w, http.StatusBadRequest, "the project of the imported file was not found")
			return
		}
		id := sha256.Sum256([]byte(strings.Join([]string{target.Scope, target.TeamID, target.UserID, target.ProjectKey, req.Source.Project, req.Source.Path}, "\x00")))
		source = &domain.RuleSource{ID: "rsrc_" + hex.EncodeToString(id[:12]), Scope: target.Scope, TeamID: target.TeamID, UserID: target.UserID, ProjectKey: target.ProjectKey,
			Ref: req.Source.Project, Path: req.Source.Path, Hash: req.Source.Hash, CreatedBy: a.user.ID, UpdatedAt: now}
		target.SourceID = source.ID
	}
	existing, err := s.visibleRules(r.Context(), a)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	created, replaced := 0, map[string]bool{}
	rules := make([]domain.DevRule, 0, len(req.Rules))
	for _, in := range req.Rules {
		if !cleanRule(w, &in.RuleSettings) {
			return
		}
		rule := target
		at := slices.IndexFunc(existing, func(o domain.DevRule) bool {
			return in.ReplaceID != "" && o.ID == in.ReplaceID && o.Scope == target.Scope && o.TeamID == target.TeamID && o.UserID == target.UserID && o.ProjectKey == target.ProjectKey &&
				(req.Status != domain.RuleDraft || o.Status == domain.RuleDraft)
		})
		if at >= 0 {
			old := existing[at]
			if replaced[old.ID] {
				writeError(w, http.StatusBadRequest, "two rules replace the same one")
				return
			}
			replaced[old.ID] = true
			rule = old
			rule.Version++
			rule.SourceID = cmp.Or(target.SourceID, old.SourceID)
		} else {
			created++
			rule.ID, rule.Version, rule.CreatedAt = identity.NewID("rule"), 1, now
		}
		rule.RuleSettings, rule.Status, rule.UpdatedAt, rule.UpdatedBy = in.RuleSettings, req.Status, now, a.user.ID
		rules = append(rules, rule)
	}
	if !s.roomForRules(w, r, target, created) {
		return
	}
	if err := s.store.SaveRules(r.Context(), rules, source); err != nil {
		writeStoreError(w, err, "rule not found", ruleChanged)
		return
	}
	if len(rules) > 0 {
		name := rules[0].Title
		if source != nil {
			name = source.Path
		}
		s.auditRule(r, target, "rule.import", map[string]any{"name": name, "rules": len(rules), "status": req.Status})
	}
	out := make([]ruleView, len(rules))
	for i, rule := range rules {
		out[i] = a.view(rule)
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out})
}

// ruleSources lists the files rules were imported from that the caller manages
// and whose content is different now.
func (s *Server) ruleSources(w http.ResponseWriter, r *http.Request) {
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	sources, err := s.store.RuleSources(r.Context(), a.teamIDs(), a.user.ID, a.org)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	type changed struct {
		domain.RuleSource
		Project string `json:"project"`
	}
	out, files := []changed{}, map[string][]indexer.SnapshotRuleFile{}
	for _, src := range sources {
		p := a.project(src.Ref)
		if p == nil || !a.mayEdit(src.Scope == domain.RuleOrg, src.TeamID, src.UserID) {
			continue
		}
		if _, ok := files[p.ID]; !ok {
			if files[p.ID], err = s.projectRuleFiles(r.Context(), p); err != nil {
				writeError(w, 500, err.Error())
				return
			}
		}
		if slices.ContainsFunc(files[p.ID], func(f indexer.SnapshotRuleFile) bool { return f.Path == src.Path && f.Hash != src.Hash }) {
			out = append(out, changed{src, p.Label})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": out})
}

// ---- agents ----

// ruleApplies tells whether a rule the caller has access to is for a project,
// given the team it belongs to and the keys it is known by.
func ruleApplies(r domain.DevRule, teamID string, keys []string) bool {
	if r.TeamID != "" && r.TeamID != teamID {
		return false
	}
	return r.Scope != domain.RuleProject || slices.Contains(keys, r.ProjectKey)
}

// rulesFor gives the rules in force for a request about a cloud project or,
// without one, about a workspace.
func (s *Server) rulesFor(ctx context.Context, user domain.User, project domain.ManagedProject, repoKey, workspace string) ([]domain.DevRule, error) {
	org, teamID, keys, err := s.requestKeys(ctx, user, project, repoKey, workspace)
	if err != nil {
		return nil, err
	}
	filter := domain.RuleFilter{Org: org, UserID: user.ID, ProjectKeys: keys, ActiveOnly: true}
	if teamID != "" {
		filter.TeamIDs = []string{teamID}
	}
	rules, err := s.store.ListRules(ctx, filter)
	return slices.DeleteFunc(rules, func(r domain.DevRule) bool { return !ruleApplies(r, teamID, keys) }), err
}

// requestKeys tells which project a request is about: the keys it is known by
// and the team it belongs to, if any. org tells whether the company's rules
// apply to it.
func (s *Server) requestKeys(ctx context.Context, user domain.User, project domain.ManagedProject, repoKey, workspace string) (org bool, teamID string, keys []string, err error) {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		return false, "", nil, err
	}
	inTeams := values[usageModeKey] == usageTeam
	teamID = project.TeamID
	if project.ID != "" {
		keys = append(keys, cloudRuleKey(project))
	} else {
		if repoKey != "" {
			keys = append(keys, repoKey)
			if inTeams {
				if teamID, err = s.store.TeamForRepo(ctx, user.ID, repoKey); err != nil {
					return false, "", nil, err
				}
			}
		}
	}
	if !inTeams {
		teamID = ""
	}
	if teamID != "" {
		repos, err := s.store.ListTeamRepos(ctx, teamID)
		if err != nil {
			return false, "", nil, err
		}
		known := slices.Clone(keys)
		for _, repo := range repos {
			names := repoRuleKeys(repo)
			if slices.ContainsFunc(names, func(k string) bool { return slices.Contains(known, k) }) {
				keys = append(keys, names...)
			}
		}
	}
	if workspace != "" && project.ID == "" {
		keys = append(keys, nameRuleKey(workspace))
	}
	if org = orgRules(values, user, teamID != ""); inTeams && !org {
		teams, err := s.store.ListTeams(ctx, user.ID, false)
		if err != nil {
			return false, "", nil, err
		}
		org = len(teams) > 0
	}
	return org, teamID, keys, nil
}

// pendingRules is the part of finding rules that does not depend on the search
// result, run while the search is.
type pendingRules struct {
	rules  []domain.DevRule
	topics map[string]string
}

// findRules starts looking for the rules that go with a task. A failure costs
// the rules, never the answer they come with.
func (s *Server) findRules(r *http.Request, project domain.ManagedProject, workspace, task string) <-chan pendingRules {
	out := make(chan pendingRules, 1)
	user, repoKey := currentUser(r), requestRepoKey(r)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	go func() {
		defer cancel()
		var p pendingRules
		var err error
		if p.rules, err = s.rulesFor(ctx, user, project, repoKey, workspace); err != nil {
			s.logger.Warn("development rules not available", "error", err)
			p.rules = nil
		}
		if len(p.rules) > 0 {
			ctx := indexer.WithOperation(ctx, indexer.NewOperation(user.ID, cmp.Or(project.Name, workspace)))
			p.topics = s.indexer.MatchRuleTopics(ctx, p.rules, task)
		}
		out <- p
	}()
	return out
}

// withRules puts the rules for a search in front of its result.
func (s *Server) withRules(r *http.Request, found <-chan pendingRules, task string, files []string, retrieval string) string {
	p := <-found
	if len(p.rules) == 0 || retrieval == "" {
		return retrieval
	}
	matches := indexer.SelectRules(p.rules, indexer.RuleTask{Text: task, Files: files, Topics: p.topics, Given: s.rulesGiven(r)})
	s.gaveRules(r, matches)
	if text := indexer.RenderRules(matches, nil); text != "" {
		return text + "\n\n" + retrieval
	}
	return retrieval
}

func hitFiles(result indexer.SearchResponse) []string {
	var out []string
	for _, h := range result.Hits {
		if len(out) == ruleHitFiles {
			break
		}
		if !slices.Contains(out, h.Path) {
			out = append(out, h.Path)
		}
	}
	return out
}

// ruleSessions remembers which rules and memories agents have been given.
type ruleSessions struct {
	mu    sync.Mutex
	given map[string]map[string]time.Time // session -> what and its version -> when
}

func (g *ruleSessions) has(session, edition string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.given[session][edition]
	return ok && time.Since(at) < ruleSessionTTL
}

func (g *ruleSessions) note(session string, editions []string) {
	if session == "" || len(editions) == 0 {
		return
	}
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.given == nil {
		g.given = map[string]map[string]time.Time{}
	}
	if g.given[session] == nil {
		if len(g.given) >= maxRuleSessions {
			g.dropOldLocked(now)
		}
		g.given[session] = map[string]time.Time{}
	}
	for _, edition := range editions {
		g.given[session][edition] = now
	}
}

func ruleSessionKey(r *http.Request) string {
	id := r.Header.Get(sessionHeader)
	if id == "" || len(id) > 128 {
		return ""
	}
	return currentUser(r).ID + "|" + id
}

func ruleEdition(r domain.DevRule) string { return fmt.Sprintf("%s@%d", r.ID, r.Version) }

func (s *Server) rulesGiven(r *http.Request) func(domain.DevRule) bool {
	key := ruleSessionKey(r)
	return func(rule domain.DevRule) bool { return s.ruleSessions.has(key, ruleEdition(rule)) }
}

// gaveRules remembers and counts the rules whose text an agent now has.
func (s *Server) gaveRules(r *http.Request, matches []indexer.RuleMatch) {
	var ids, editions []string
	for _, m := range matches {
		if m.Full {
			ids, editions = append(ids, m.Rule.ID), append(editions, ruleEdition(m.Rule))
		}
	}
	s.ruleSessions.note(ruleSessionKey(r), editions)
	s.countUses(ids, s.store.RecordRuleUses)
}

// countUses counts what agents were given, in the background.
func (s *Server) countUses(ids []string, record func(context.Context, []string) error) {
	if len(ids) == 0 || s.stopCtx.Err() != nil {
		return
	}
	slices.Sort(ids) // rows are locked in the same order by everybody
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ctx, cancel := context.WithTimeout(s.stopCtx, 5*time.Second)
		defer cancel()
		_ = record(ctx, ids)
	}()
}

// dropOldLocked makes room by forgetting ended sessions, or all of them when
// none has ended: a rule given twice does no harm.
func (g *ruleSessions) dropOldLocked(now time.Time) {
	for key, given := range g.given {
		ended := true
		for _, at := range given {
			ended = ended && now.Sub(at) >= ruleSessionTTL
		}
		if ended {
			delete(g.given, key)
		}
	}
	if len(g.given) >= maxRuleSessions {
		g.given = map[string]map[string]time.Time{}
	}
}

// loadRules is the client's load_rules: the rules for a task, or those with the
// given IDs, in full where they fit.
func (s *Server) loadRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Task  string   `json:"task"`
		Files []string `json:"files"`
		IDs   []string `json:"ids"`
		// All lists every rule and memory instead, to find one to change.
		All bool `json:"all"`
		agentProject
	}
	if !decode(w, r, &req) || !ruleTaskFits(w, req.Task, req.Files, req.IDs) {
		return
	}
	ctx, user := r.Context(), currentUser(r)
	if !s.enforceRPM(w, r, "rules", s.userQuotaSettings(ctx, user).RPMRetrieval, "rules") {
		return
	}
	project, ws, ok := req.resolve(s, w, r)
	if !ok {
		return
	}
	isMemory := func(id string) bool { return strings.HasPrefix(id, "mem_") }
	memoryIDs := slices.DeleteFunc(slices.Clone(req.IDs), func(id string) bool { return !isMemory(id) })
	var found <-chan pendingMemories
	about := !req.All && (strings.TrimSpace(req.Task) != "" || len(req.Files) > 0)
	if about {
		found = s.findMemories(r, project, req.ProjectName, req.Task)
	}
	rules, err := s.rulesFor(ctx, user, project, requestRepoKey(r), req.ProjectName)
	var memories string
	if err == nil && (req.All || len(memoryIDs) > 0) {
		memories, err = s.memoriesByID(r, project, ws, req.ProjectName, memoryIDs)
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if req.All {
		writeJSON(w, http.StatusOK, map[string]any{"rules": joinTexts(indexer.ListRules(rules), memories), "count": len(rules), "matches": []ruleHit{}})
		return
	}
	var named []domain.DevRule
	if len(req.IDs) > 0 && req.Task == "" && len(req.Files) == 0 {
		rules = slices.DeleteFunc(rules, func(v domain.DevRule) bool { return !slices.Contains(req.IDs, v.ID) })
	}
	ctx = indexer.WithOperation(ctx, indexer.NewOperation(user.ID, cmp.Or(project.Name, req.ProjectName)))
	matches := indexer.SelectRules(rules, indexer.RuleTask{Text: req.Task, Files: req.Files, IDs: req.IDs, Asked: true, Topics: s.indexer.MatchRuleTopics(ctx, rules, req.Task)})
	for _, rule := range rules {
		if rule.Trigger == domain.RuleManual && !slices.ContainsFunc(matches, func(m indexer.RuleMatch) bool { return m.Rule.ID == rule.ID }) {
			named = append(named, rule)
		}
	}
	s.gaveRules(r, matches)
	text := indexer.RenderRules(matches, named)
	unknown := slices.DeleteFunc(slices.Clone(req.IDs), func(id string) bool {
		return isMemory(id) || slices.ContainsFunc(rules, func(v domain.DevRule) bool { return v.ID == id })
	})
	if len(unknown) > 0 {
		text = strings.TrimSpace(text + "\n\nNo rule in force for this project has the ID " + strings.Join(unknown, ", ") + ".")
	}
	if about {
		q := searched{task: req.Task, files: make([]string, len(req.Files)), snapshotID: s.indexer.CurrentSnapshot(ctx, user.ID, ws), branch: ws.Branch}
		for i, f := range req.Files {
			q.files[i] = indexer.CleanCodePath(f)
		}
		memories = joinTexts(memories, s.memoriesText(r, found, q))
	}
	text = joinTexts(text, memories)
	writeJSON(w, http.StatusOK, map[string]any{"rules": text, "count": len(matches), "matches": ruleHits(matches)})
}

// features tells a client which of its tools this server supports.
func (s *Server) features(w http.ResponseWriter, r *http.Request) {
	out := []string{"rules", "save_rule"}
	if !currentUser(r).MemoryOff {
		out = append(out, "memory")
	}
	writeJSON(w, http.StatusOK, map[string]any{"features": out})
}
