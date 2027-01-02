package httpapi

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

// agentOrigin is the origin of rules an agent wrote. The console translates it.
const agentOrigin = "Written by an agent"

// agentRule is what an agent wants to keep. Fields left out keep their value
// when ID names a rule to change.
type agentRule struct {
	ID      string   `json:"id"`
	Scope   string   `json:"scope"`
	Team    string   `json:"team"` // by name
	Title   *string  `json:"title"`
	Body    *string  `json:"body"`
	Reason  *string  `json:"reason"`
	Trigger string   `json:"trigger"`
	Paths   []string `json:"paths"`
	Topics  []string `json:"topics"`
	Must    *bool    `json:"must"`
	Enabled *bool    `json:"enabled"`
	// Force saves a rule although there are similar ones.
	Force bool `json:"force"`

	agentProject
}

func (q agentRule) apply(v *domain.RuleSettings) {
	for to, from := range map[*string]*string{&v.Title: q.Title, &v.Body: q.Body, &v.Reason: q.Reason} {
		if from != nil {
			*to = *from
		}
	}
	if q.Must != nil {
		v.Must = *q.Must
	}
	if len(q.Paths) > 0 {
		v.Trigger, v.Paths = domain.RuleFiles, q.Paths
	}
	if len(q.Topics) > 0 {
		v.Trigger, v.Topics = domain.RuleTopic, q.Topics
	}
	v.Trigger = cmp.Or(q.Trigger, v.Trigger, domain.RuleAlways)
}

// saveAgentRule is the client's save_rule: it writes down a rule the user
// stated, or changes one. What an agent writes may come from text it merely
// read, so rules that affect others stay drafts until somebody publishes them
// in the console, and published ones can only be changed there.
func (s *Server) saveAgentRule(w http.ResponseWriter, r *http.Request) {
	var req agentRule
	if !decode(w, r, &req) {
		return
	}
	if restrictedGrant(r) != nil {
		writeErrorCode(w, http.StatusForbidden, errTokenScope, "saving rules needs a personal token")
		return
	}
	if len(req.Paths) > 0 && len(req.Topics) > 0 {
		writeError(w, http.StatusBadRequest, "give either paths or topics, not both")
		return
	}
	user := currentUser(r)
	if !s.enforceRPM(w, r, "rules", s.userQuotaSettings(r.Context(), user).RPMRetrieval, "rules") {
		return
	}
	a, ok := s.ruleAccess(w, r, req.ID == "" && req.Scope != domain.RuleUser)
	if !ok {
		return
	}
	now, action := time.Now(), "rule.create"
	var rule domain.DevRule
	if req.ID == "" {
		if rule, ok = s.agentRuleTarget(w, r, a, req); !ok || !s.roomForRules(w, r, rule, 1) {
			return
		}
		rule.ID, rule.CreatedAt, rule.Origin = identity.NewID("rule"), now, agentOrigin
		rule.Status = domain.RuleActive
		if rule.UserID == "" {
			rule.Status = domain.RuleDraft
		}
	} else {
		if rule, _, ok = s.rule(w, r, req.ID, false); !ok {
			return
		}
		if !a.canEdit(rule) || rule.UserID == "" && (rule.Status != domain.RuleDraft || req.Enabled != nil) {
			writeError(w, http.StatusForbidden, "this rule applies to other people as well, so it can only be changed, published or turned off on the Rules page of the BCE console; tell the user")
			return
		}
		action = "rule.update"
	}
	before := rule.RuleSettings
	req.apply(&rule.RuleSettings)
	if !cleanRule(w, &rule.RuleSettings) {
		return
	}
	if req.Enabled != nil && rule.UserID != "" {
		rule.Status = domain.RuleDisabled
		if *req.Enabled {
			rule.Status = domain.RuleActive
		}
	}
	reworded := rule.Title != before.Title || rule.Body != before.Body
	if !req.Force && reworded && rule.Status != domain.RuleDisabled {
		similar, err := s.rulesLike(r.Context(), a, rule)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if len(similar) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"saved": false, "text": similarText(a, similar)})
			return
		}
	}
	rule.Version, rule.UpdatedAt, rule.UpdatedBy = rule.Version+1, now, user.ID
	if err := s.store.SaveRules(r.Context(), []domain.DevRule{rule}, nil); err != nil {
		writeStoreError(w, err, "rule not found", "somebody else changed the rule in the meantime; load it again")
		return
	}
	s.auditRule(r, rule, action, map[string]any{"version": rule.Version, "agent": true})
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "id": rule.ID, "status": rule.Status, "text": savedText(rule)})
}

// agentRuleTarget is the rule without content for whom the agent named. It
// answers the request itself when that is not possible.
func (s *Server) agentRuleTarget(w http.ResponseWriter, r *http.Request, a ruleAccess, req agentRule) (domain.DevRule, bool) {
	rule := domain.DevRule{Scope: req.Scope}
	fail := func(status int, message string) (domain.DevRule, bool) {
		writeError(w, status, message)
		return rule, false
	}
	var p *ruleProject
	if req.Scope == domain.RuleProject || req.Scope == domain.RuleTeam {
		if req.ProjectID != "" {
			if _, ok := s.managedProject(w, r, req.ProjectID, false); !ok {
				return rule, false
			}
		}
		p = a.requestProject(req.ProjectID, requestRepoKey(r), req.ProjectName)
	}
	switch req.Scope {
	case domain.RuleUser:
		rule.UserID = a.user.ID
	case domain.RuleOrg:
		if !a.mayEdit(true, "", "") {
			return fail(http.StatusForbidden, "only administrators can write rules for the company; ask the user whether to keep it for themselves (user) instead")
		}
	case domain.RuleTeam:
		managed := slices.DeleteFunc(slices.Clone(a.teams), func(t domain.Team) bool { return !a.mayEdit(false, t.ID, "") })
		var names []string
		for _, t := range managed {
			names = append(names, t.Name)
		}
		at := -1
		switch {
		case req.Team != "":
			at = slices.IndexFunc(managed, func(t domain.Team) bool { return strings.EqualFold(t.Name, strings.TrimSpace(req.Team)) })
		case p != nil && p.TeamID != "":
			at = slices.IndexFunc(managed, func(t domain.Team) bool { return t.ID == p.TeamID })
		case len(managed) == 1:
			at = 0
		}
		if at < 0 {
			if len(managed) == 0 {
				return fail(http.StatusForbidden, "only a team's owner and administrators can write its rules; ask the user whether to keep it for themselves (user) instead")
			}
			return fail(http.StatusBadRequest, "name the team the rule is for; the user can write rules for: "+strings.Join(names, ", "))
		}
		rule.TeamID = managed[at].ID
	case domain.RuleProject:
		switch {
		case p != nil:
			rule.ProjectKey, rule.Project, rule.TeamID = p.Key, p.Label, p.TeamID
		case req.ProjectName != "": // not indexed yet
			rule.ProjectKey, rule.Project = cmp.Or(requestRepoKey(r), nameRuleKey(req.ProjectName)), req.ProjectName
		default:
			return fail(http.StatusBadRequest, "choose the project the rule is for")
		}
		if rule.TeamID == "" {
			rule.UserID = a.user.ID
		} else if !a.canEdit(rule) {
			return fail(http.StatusForbidden, "this project belongs to a team, and only the team's owner and administrators can write its rules; ask the user whether to keep it for themselves (user) instead")
		}
	default:
		return fail(http.StatusBadRequest, "scope must be user, project, team or org")
	}
	return rule, true
}

// requestProject finds the project a request is about, the way rulesFor does:
// a workspace is only a team's when its repository is.
func (a ruleAccess) requestProject(cloudID, repoKey, workspace string) *ruleProject {
	find := func(match func(p *ruleProject) bool) *ruleProject {
		if i := slices.IndexFunc(a.projects, match); i >= 0 {
			return a.projects[i]
		}
		return nil
	}
	if cloudID != "" {
		return find(func(p *ruleProject) bool { return slices.Contains(p.Cloud, cloudID) })
	}
	if repoKey != "" {
		if p := find(func(p *ruleProject) bool { return slices.Contains(p.Keys, repoKey) }); p != nil {
			return p
		}
	}
	// A project that is known to be of another repository only shares the name.
	return find(func(p *ruleProject) bool {
		return p.TeamID == "" && workspace != "" && (p.Key == nameRuleKey(workspace) ||
			repoKey == "" && (slices.Contains(p.Keys, nameRuleKey(workspace)) || slices.Contains(p.Workspaces, workspace)))
	})
}

func savedText(rule domain.DevRule) string {
	if rule.Status == domain.RuleDisabled {
		return fmt.Sprintf("Turned off %s: %s\nAgents do not get it any more, and you should not go by it either. The user can turn it on again or delete it on the Rules page of the BCE console.", rule.ID, rule.Title)
	}
	text := fmt.Sprintf("Saved %s: %s\n", rule.ID, rule.Title)
	if rule.Status == domain.RuleDraft {
		return text + "It applies to other people as well, so it is a draft until somebody publishes it on the Rules page of the BCE console. Tell the user."
	}
	whose := "in all projects of the user"
	if rule.Scope == domain.RuleProject {
		whose = "in the project " + rule.Project
	}
	when := "with every task"
	switch rule.Trigger {
	case domain.RuleFiles:
		when = "when files matching " + strings.Join(rule.Paths, ", ") + " are involved"
	case domain.RuleTopic:
		when = "when the task is about " + strings.Join(rule.Topics, ", ")
	case domain.RuleManual:
		when = "when the user names it"
	}
	return text + "It applies from now on " + whose + ", " + when + "."
}

func similarText(a ruleAccess, similar []domain.DevRule) string {
	var b strings.Builder
	b.WriteString("Not saved: these rules say something similar.\n")
	for _, o := range similar {
		fmt.Fprintf(&b, "\n%s: %s (%s, %s", o.ID, o.Title, indexer.RuleScopeName(o.Scope), o.Status)
		if !a.canEdit(o) {
			b.WriteString(", the user cannot change it")
		}
		b.WriteString(")\n")
		if o.Body != "" && o.Body != o.Title {
			b.WriteString(o.Body + "\n")
		}
	}
	b.WriteString("\nIf one of them already says it, there is nothing to do. If the user has changed their mind about one or adds to it, call save_rule with its id and what changes. If yours is really a different rule, call save_rule again with force set to true.")
	return b.String()
}
