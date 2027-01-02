package domain

import "time"

// Scopes of development rules, from the widest to the most specific. Where
// recommended rules disagree the most specific one wins; one that must be
// followed cannot be overridden.
const (
	RuleOrg     = "org"
	RuleTeam    = "team"
	RuleProject = "project"
	RuleUser    = "user"
)

// When a rule is given to an agent.
const (
	RuleAlways = "always" // with every task
	RuleTopic  = "topic"  // when the task is about one of its topics
	RuleFiles  = "files"  // when files matching its paths are involved
	RuleManual = "manual" // when somebody names it
)

const (
	RuleDraft    = "draft"
	RuleActive   = "active"
	RuleDisabled = "disabled"
)

// RuleSettings is what an author writes. It is encrypted at rest and kept for
// every version.
type RuleSettings struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	Trigger string `json:"trigger"`
	// Must marks a rule that has to be followed, the others are recommended.
	Must bool `json:"must"`
	// Paths are globs for RuleFiles, Topics the ways to describe a task for
	// RuleTopic.
	Paths  []string `json:"paths,omitempty"`
	Topics []string `json:"topics,omitempty"`
	Reason string   `json:"reason,omitempty"`
	// Origin says where the rule comes from, such as a file and its heading.
	Origin string `json:"origin,omitempty"`
}

// DevRule is a development rule. TeamID is set for the rules of a team and of
// its projects, UserID for those of a person and of their own projects.
type DevRule struct {
	RuleSettings
	ID     string `json:"id"`
	Scope  string `json:"scope"`
	TeamID string `json:"team_id,omitempty"`
	UserID string `json:"-"`
	// ProjectKey identifies the project of a RuleProject rule: the fingerprint
	// of its repository, or a key of its own when it has none.
	ProjectKey string    `json:"project_key,omitempty"`
	Project    string    `json:"project,omitempty"` // its name, for display
	Status     string    `json:"status"`
	Version    int       `json:"version"`
	Revision   int       `json:"-"` // see ProjectMemory.Revision
	SourceID   string    `json:"source_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	UpdatedBy  string    `json:"-"`
	// Uses is how often the rule was given to an agent in the last 30 days.
	Uses int64 `json:"uses"`
}

// RuleVersion is a rule as it was saved once.
type RuleVersion struct {
	RuleSettings
	Version   int       `json:"version"`
	ChangedBy string    `json:"changed_by"`
	CreatedAt time.Time `json:"created_at"`
}

// RuleFilter selects rules by whom they belong to; the parts add up.
type RuleFilter struct {
	Org     bool
	TeamIDs []string
	UserID  string
	// ProjectKeys leaves out the rules of other projects when not empty.
	ProjectKeys []string
	// ActiveOnly leaves out drafts and disabled rules.
	ActiveOnly bool
}

// RuleSource is a file of a project that rules were imported from, so that a
// later change of the file can be noticed.
type RuleSource struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	TeamID     string `json:"team_id,omitempty"`
	UserID     string `json:"-"`
	ProjectKey string `json:"project_key,omitempty"`
	// Ref names the project the file is read from, see httpapi.ruleProject;
	// Path is the file in it.
	Ref       string    `json:"ref"`
	Path      string    `json:"path"`
	Hash      string    `json:"-"`
	CreatedBy string    `json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
}
