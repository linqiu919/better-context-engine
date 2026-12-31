package domain

import "time"

// States of a MemoryReview.
const (
	ReviewRunning = "running"
	ReviewDone    = "done"
	ReviewFailed  = "failed"
)

// What a MemorySuggestion wants to do with its memories.
const (
	SuggestMerge    = "merge"    // several become one
	SuggestRewrite  = "rewrite"  // one is worded anew
	SuggestSplit    = "split"    // one becomes several
	SuggestArchive  = "archive"  // no longer worth giving to agents
	SuggestConflict = "conflict" // they disagree; a person says which one holds
	SuggestRule     = "rule"     // it is a rule for everybody's work
	SuggestShare    = "share"    // the team should have it
)

// States of a MemorySuggestion. It is stale once one of its memories has
// changed or a newer suggestion is about it.
const (
	SuggestionPending = "pending"
	SuggestionApplied = "applied"
	SuggestionIgnored = "ignored"
	SuggestionStale   = "stale"
)

// ArchiveUnused is the SuggestionContent.Cause of a memory nobody used or
// confirmed for long, which takes no model to see.
const ArchiveUnused = "unused"

// MemoryReview is one run in which a model looked through the memories a person
// (UserID) or a team has about a project.
type MemoryReview struct {
	ID         string `json:"id"`
	UserID     string `json:"-"`
	TeamID     string `json:"team_id,omitempty"`
	ProjectKey string `json:"project_key"`
	Project    string `json:"project"`
	StartedBy  string `json:"-"`
	Source     string `json:"source"` // MemoryFromUser or MemoryFromAgent
	Status     string `json:"status"`
	Model      string `json:"-"`
	Error      string `json:"-"`
	// Total counts the requests to the model, Done those answered and Failed
	// those of them that brought nothing.
	Total  int `json:"total"`
	Done   int `json:"done"`
	Failed int `json:"failed"`
	// Seen are the fingerprints of what has been looked at, so that the next
	// run only looks at what is new.
	Seen      []string  `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Counts are its suggestions, filled in when reading.
	Counts []SuggestionCount `json:"counts"`
}

type SuggestionCount struct {
	Action string `json:"action"`
	Status string `json:"status"`
	N      int    `json:"n"`
}

// MemoryEdition names a memory as it was when somebody looked at it.
type MemoryEdition struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// SuggestionContent is encrypted at rest.
type SuggestionContent struct {
	// Results are the memories there would be instead; for SuggestShare,
	// SuggestArchive and SuggestConflict there are none.
	Results []MemoryContent `json:"results,omitempty"`
	Rule    *RuleSettings   `json:"rule,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Cause   string          `json:"cause,omitempty"`
	// Keep is the memory that becomes the result, or the one of a conflict that
	// seems to hold.
	Keep string `json:"keep,omitempty"`
	// Undo is there once it was applied.
	Undo *SuggestionUndo `json:"undo,omitempty"`
}

// SuggestionUndo is what it takes to go back: the memories and what people said
// about them before, how applying left them, and what it created.
type SuggestionUndo struct {
	Before  []ProjectMemory `json:"before"`
	Flags   []SavedFlag     `json:"flags,omitempty"`
	After   []MemoryState   `json:"after"`
	Created []MemoryEdition `json:"created,omitempty"`
	Rule    *MemoryEdition  `json:"rule,omitempty"`
}

// SavedFlag is a MemoryFlag with what its JSON leaves out.
type SavedFlag struct {
	MemoryID string `json:"memory_id"`
	UserID   string `json:"user_id"`
	MemoryFlag
}

// MemoryState tells whether a memory has been touched since.
type MemoryState struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Status  string `json:"status"`
	TeamID  string `json:"team_id,omitempty"`
}

func (m ProjectMemory) State() MemoryState {
	return MemoryState{m.ID, m.Version, m.Status, m.TeamID}
}

type MemorySuggestion struct {
	SuggestionContent
	ID         string          `json:"id"`
	ReviewID   string          `json:"review_id"`
	UserID     string          `json:"-"`
	TeamID     string          `json:"team_id,omitempty"`
	ProjectKey string          `json:"project_key"`
	Action     string          `json:"action"`
	Memories   []MemoryEdition `json:"memories"`
	Status     string          `json:"status"`
	DecidedBy  string          `json:"-"`
	DecidedAt  time.Time       `json:"decided_at"` // CreatedAt until then
	CreatedAt  time.Time       `json:"created_at"`
}

// SuggestionFilter selects suggestions by whom they belong to and, where set,
// by the rest.
type SuggestionFilter struct {
	UserID   string
	TeamIDs  []string
	IDs      []string
	ReviewID string
	Status   string
}

// MemoryBatch is a set of changes that happen together: applying a suggestion
// or going back. Save are new and reworded memories as SaveMemory takes them,
// State those of which only the state changes, Settled those of State whose
// flags go. From is the status Suggestion must have had.
type MemoryBatch struct {
	Suggestion MemorySuggestion
	From       string
	Save       []ProjectMemory
	State      []ProjectMemory
	Settled    []string
	Delete     []string
	Flags      []MemoryFlag
	Rule       *DevRule
	DropRule   string
}
