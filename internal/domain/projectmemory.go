package domain

import "time"

// Kinds of project memories.
const (
	MemoryDecision   = "decision"
	MemoryConvention = "convention"
	MemoryPitfall    = "pitfall"
	MemoryProcess    = "process"
)

// Only active memories are given to agents. Pending ones wait for their owner
// to confirm them, outdated ones were reported as wrong.
const (
	MemoryPending  = "pending"
	MemoryActive   = "active"
	MemoryOutdated = "outdated"
	MemoryArchived = "archived"
)

const (
	MemoryFromUser   = "user"
	MemoryFromAgent  = "agent"
	MemoryFromImport = "import" // from the notes another tool keeps on the user's computer
)

// How far a personal memory is on its way to the team in ShareTeamID.
const (
	ShareSuggested = "suggested" // by an agent, waits for the owner
	ShareRequested = "requested" // by the owner, waits for a team manager
)

const (
	MemoryCorrect = "correct"
	MemoryWrong   = "outdated"
)

// MemoryAnchor is a place in the code a memory is about. It keeps hashes of the
// lines, never the lines, to tell later whether they changed.
type MemoryAnchor struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	// Lines has one hash per line, see indexer.lineHash.
	Lines []uint32 `json:"lines,omitempty"`
	// Blobs are the parts of the file as it was, to show what changed while
	// they are still stored.
	Blobs []string `json:"blobs,omitempty"`
}

// MemoryContent is what a memory says. It is encrypted at rest and kept for
// every version.
type MemoryContent struct {
	Kind    string         `json:"kind"`
	Title   string         `json:"title"`
	Body    string         `json:"body"`
	Reason  string         `json:"reason"`
	Anchors []MemoryAnchor `json:"anchors,omitempty"`
}

// ProjectMemory is something worth knowing about a project that its code does
// not say. It belongs to a team or, with an empty TeamID, to UserID alone.
type ProjectMemory struct {
	MemoryContent
	ID     string `json:"id"`
	TeamID string `json:"team_id,omitempty"`
	UserID string `json:"-"`
	// ProjectKey identifies the project like DevRule.ProjectKey.
	ProjectKey string `json:"project_key"`
	Project    string `json:"project"` // its name, for display
	Branch     string `json:"branch,omitempty"`
	Status     string `json:"status"`
	Source     string `json:"source"`
	Version    int    `json:"version"`
	// Revision counts every write, also those that leave the text as it is, so
	// that of two changes at the same time the second one fails.
	Revision int `json:"-"`
	// ShareTeamID and ShareState are set while the memory may move to a team.
	ShareTeamID string `json:"share_team_id,omitempty"`
	ShareState  string `json:"share_state,omitempty"`
	// ConfirmedBy tells who last said that it is right: MemoryFromUser or
	// MemoryFromAgent.
	ConfirmedAt time.Time `json:"confirmed_at"`
	ConfirmedBy string    `json:"confirmed_by"`
	CreatedBy   string    `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedBy   string    `json:"-"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Uses is how often it was given to an agent in the last 30 days.
	Uses int64 `json:"uses"`
}

// MemoryOwner is a team or, with an empty TeamID, a person.
type MemoryOwner struct {
	UserID string
	TeamID string
}

// MemoryVersion is a memory as it was saved once.
type MemoryVersion struct {
	MemoryContent
	Version   int       `json:"version"`
	ChangedBy string    `json:"changed_by"`
	CreatedAt time.Time `json:"created_at"`
}

// MemoryVector is what the text of one version of a memory was embedded as.
type MemoryVector struct {
	ID      string
	Version int
	Vec     []float32
}

// MemoryFlag is one person's verdict on a memory. A team memory somebody found
// outdated is no longer given to their agents, but still to those of others.
type MemoryFlag struct {
	MemoryID  string    `json:"-"`
	UserID    string    `json:"-"`
	Username  string    `json:"username"`
	Verdict   string    `json:"verdict"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// MemoryFilter selects memories by whom they belong to; the parts add up.
type MemoryFilter struct {
	UserID  string
	TeamIDs []string
	// SharedWith adds the personal memories waiting for these teams' managers.
	SharedWith []string
	// ProjectKeys narrows the result to these projects when not empty.
	ProjectKeys []string
	ActiveOnly  bool
}
