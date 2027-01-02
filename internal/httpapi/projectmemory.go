package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Project memories in the console. A memory is its author's until it is shared
// with the team the project belongs to; what agents do with them is in
// memoryagent.go.

const (
	// maxMemories bounds the memories in use, per project of a person or a team.
	// Archived ones take no room, and nobody loses any who had more before.
	maxMemories = 100
	// memoryIdleDays is how long a memory must have been of no use before it
	// makes room for a new one.
	memoryIdleDays = 30

	// memoryStaleDays is after how long personal memories are archived that
	// only agents have ever confirmed, and memoryWaitDays those that agents
	// would like their owner to confirm.
	memoryStaleDays = 90
	memoryWaitDays  = 14
	// memorySnapshots is in how many of a project's branches its code is looked
	// for, memoryPreview how many lines of it a list shows.
	memorySnapshots = 3
	memoryPreview   = 12
)

// ---- access ----

// mayChange: the owner, or for a team's memory its author and the managers.
func (a ruleAccess) mayChange(m domain.ProjectMemory) bool {
	if m.TeamID == "" {
		return m.UserID == a.user.ID
	}
	return a.mayEdit(false, m.TeamID, "") || m.CreatedBy == a.user.ID && slices.Contains(a.teamIDs(), m.TeamID)
}

// mayReview: a manager of the team somebody wants to share the memory with.
func (a ruleAccess) mayReview(m domain.ProjectMemory) bool {
	return m.ShareState == domain.ShareRequested && a.mayEdit(false, m.ShareTeamID, "")
}

func (a ruleAccess) managedTeams() []string {
	return slices.DeleteFunc(a.teamIDs(), func(id string) bool { return !a.mayEdit(false, id, "") })
}

// memoryProject finds the project a memory is about, the one of its team first.
func (a ruleAccess) memoryProject(m domain.ProjectMemory) *ruleProject {
	var other *ruleProject
	for _, p := range a.projects {
		if slices.Contains(p.Keys, m.ProjectKey) {
			if p.TeamID == cmp.Or(m.TeamID, m.ShareTeamID) {
				return p
			}
			other = cmp.Or(other, p)
		}
	}
	if m.TeamID != "" {
		return nil
	}
	return other
}

// memory loads a memory; only those who can see it learn that it exists.
func (s *Server) memory(w http.ResponseWriter, r *http.Request, id string, projects bool) (domain.ProjectMemory, ruleAccess, bool) {
	a, ok := s.ruleAccess(w, r, projects)
	if !ok {
		return domain.ProjectMemory{}, a, false
	}
	m, err := s.store.MemoryByID(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, 500, err.Error())
		return m, a, false
	}
	if err != nil || !(a.mayChange(m) || a.mayReview(m) || m.TeamID != "" && slices.Contains(a.teamIDs(), m.TeamID)) {
		writeError(w, http.StatusNotFound, "memory not found")
		return m, a, false
	}
	return m, a, true
}

func (s *Server) memoryToChange(w http.ResponseWriter, r *http.Request) (domain.ProjectMemory, ruleAccess, bool) {
	m, a, ok := s.memory(w, r, r.PathValue("id"), true)
	if ok && !a.mayChange(m) {
		writeError(w, http.StatusForbidden, "you cannot change this memory")
		ok = false
	}
	return m, a, ok
}

type memoryView struct {
	domain.ProjectMemory
	// ProjectID is the ruleProject the memory is about, empty when it is gone.
	ProjectID string `json:"project_id"`
	Author    string `json:"author"`
	Avatar    string `json:"avatar,omitempty"` // of the author
	Mine      bool   `json:"mine"`
	CanEdit   bool   `json:"can_edit"`
	CanReview bool   `json:"can_review"`
	Tokens    int    `json:"tokens"`
	// Wrong counts the people who found it outdated, MyVerdict is the caller's.
	Wrong     int                  `json:"wrong"`
	MyVerdict string               `json:"my_verdict,omitempty"`
	Check     *indexer.MemoryCheck `json:"check,omitempty"`
}

// bareAnchors leaves out what only the server needs.
func bareAnchors(anchors []domain.MemoryAnchor) []domain.MemoryAnchor {
	out := make([]domain.MemoryAnchor, len(anchors))
	for i, v := range anchors {
		out[i] = domain.MemoryAnchor{Path: v.Path, Start: v.Start, End: v.End}
	}
	return out
}

// memoryViews prepares memories for the caller. preview shortens the code.
func (s *Server) memoryViews(ctx context.Context, a ruleAccess, memories []domain.ProjectMemory, preview bool) ([]memoryView, error) {
	ids := make([]string, len(memories))
	for i, m := range memories {
		ids[i] = m.ID
	}
	flags, err := s.store.MemoryFlags(ctx, ids)
	if err != nil {
		return nil, err
	}
	authors := map[string]domain.User{a.user.ID: s.withAvatar(ctx, a.user)}
	// Of archived memories a list does not show the code.
	checked := memories
	if preview {
		checked = slices.DeleteFunc(slices.Clone(memories), func(m domain.ProjectMemory) bool { return m.Status == domain.MemoryArchived })
	}
	checks := s.checkMemories(ctx, a, checked, 2*time.Second)
	out := make([]memoryView, len(memories))
	for i, m := range memories {
		author, ok := authors[m.CreatedBy]
		if !ok {
			if author, err = s.store.UserByID(ctx, m.CreatedBy); err == nil {
				author = s.withAvatar(ctx, author)
			}
			authors[m.CreatedBy] = author
		}
		v := memoryView{ProjectMemory: m, Author: author.Username, Avatar: author.AvatarURL, Mine: m.CreatedBy == a.user.ID, CanEdit: a.mayChange(m), CanReview: a.mayReview(m), Tokens: indexer.MemoryTokens(m.MemoryContent)}
		v.Anchors = bareAnchors(m.Anchors)
		if p := a.memoryProject(m); p != nil {
			v.ProjectID = p.ID
		}
		for _, f := range flags {
			if f.MemoryID != m.ID {
				continue
			}
			if f.Verdict == domain.MemoryWrong {
				v.Wrong++
			}
			if f.UserID == a.user.ID {
				v.MyVerdict = f.Verdict
			}
		}
		if check, ok := checks[m.ID]; ok {
			check.Anchors = slices.Clone(check.Anchors)
			for j := range check.Anchors {
				if preview {
					previewCode(&check.Anchors[j], j > 0)
				}
			}
			v.Check = &check
		}
		out[i] = v
	}
	return out, nil
}

// previewCode shortens the code of an anchor so that what changed stays visible.
func previewCode(at *indexer.AnchorCheck, drop bool) {
	if drop {
		at.Code = nil
	}
	from := 0
	if len(at.Changed) > 0 {
		from = max(min(at.Changed[0]-at.CodeStart-memoryPreview/2, len(at.Code)-memoryPreview), 0)
	}
	at.Code, at.CodeStart = at.Code[from:min(len(at.Code), from+memoryPreview)], at.CodeStart+from
}

// checkMemories looks at the code the memories are about, in the first of a
// project's branches that has it. The caller can read these projects. Memories
// it does not get to within the limit are missing.
func (s *Server) checkMemories(ctx context.Context, a ruleAccess, memories []domain.ProjectMemory, limit time.Duration) map[string]indexer.MemoryCheck {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, of := map[string]indexer.MemoryCheck{}, map[*ruleProject][]domain.ProjectMemory{}
	for _, m := range memories {
		if p := a.memoryProject(m); p != nil && len(m.Anchors) > 0 {
			of[p] = append(of[p], m)
		}
	}
	for p, open := range of {
		for _, id := range p.snapshots[:min(len(p.snapshots), memorySnapshots)] {
			for memory, check := range s.indexer.CheckMemories(ctx, id, nil, open, true) {
				out[memory] = check
			}
			open = slices.DeleteFunc(open, func(m domain.ProjectMemory) bool {
				check, ok := out[m.ID]
				return ok && check.State != indexer.CodeGone
			})
			if len(open) == 0 {
				break
			}
		}
	}
	return out
}

// projectBlobs gives the stored files of a project to look up places in, those
// of the first branch that has all of the paths or else of the main one. Copies
// older than after are left out: what they have may have been replaced since.
func (s *Server) projectBlobs(ctx context.Context, p *ruleProject, paths []string, after time.Time) ([]string, error) {
	var main []string
	if p == nil || len(paths) == 0 {
		return nil, nil
	}
	places := make([]indexer.CodePlace, len(paths))
	for i, path := range paths {
		places[i] = indexer.CodePlace{Path: path, Start: 1}
	}
	for _, id := range p.snapshots[:min(len(p.snapshots), memorySnapshots)] {
		snapshot, err := s.store.SnapshotByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if snapshot.CreatedAt.Before(after) {
			continue
		}
		names := snapshot.BlobNames
		if main == nil {
			main = names
		}
		_, unknown, err := s.indexer.MemoryAnchors(ctx, names, places)
		if err != nil {
			return nil, err
		}
		if len(unknown) == 0 {
			return names, nil
		}
	}
	return main, nil
}

func anchorPaths(anchors []domain.MemoryAnchor) []string {
	out := make([]string, len(anchors))
	for i, v := range anchors {
		out[i] = v.Path
	}
	return out
}

// ---- content ----

// cleanMemory trims what an author entered and checks it.
func cleanMemory(w http.ResponseWriter, v *domain.MemoryContent) bool {
	problem := indexer.TidyMemory(v)
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
	}
	return problem == ""
}

// memoryPlaces checks the places in the code somebody named.
func memoryPlaces(w http.ResponseWriter, places []indexer.CodePlace) bool {
	problem := ""
	if len(places) > indexer.MemoryAnchorsMax {
		problem = fmt.Sprintf("a memory can refer to at most %d places in the code", indexer.MemoryAnchorsMax)
	}
	for i, p := range places {
		if places[i].Path = indexer.CleanCodePath(p.Path); places[i].Path == "" || p.Start < 0 || p.End < 0 || p.End > 0 && p.End < p.Start || len(p.Lines) > 1000 {
			problem = "code must be a file in the project, given by its relative path, and lines in it"
		}
	}
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
	}
	return problem == ""
}

// memoryRoom selects the memories that share a limit with m.
func memoryRoom(m domain.ProjectMemory) domain.MemoryFilter {
	f := domain.MemoryFilter{UserID: m.UserID, ProjectKeys: []string{m.ProjectKey}}
	if m.TeamID != "" {
		f.UserID, f.TeamIDs = "", []string{m.TeamID}
	}
	return f
}

var memoriesFull = fmt.Sprintf("a project can have at most %d memories in use; archive some first", maxMemories)

func memoriesInUse(memories []domain.ProjectMemory) (n int) {
	for _, m := range memories {
		if m.Status != domain.MemoryArchived {
			n++
		}
	}
	return n
}

// makeRoom lets agents go on saving when a person's project is full: of the
// memories only agents have confirmed it archives the oldest that nobody was
// given lately. It reports whether there is room, and what made it.
func (s *Server) makeRoom(ctx context.Context, memories []domain.ProjectMemory) (room bool, archived *domain.ProjectMemory, err error) {
	if memoriesInUse(memories) < maxMemories {
		return true, nil, nil
	}
	before := time.Now().AddDate(0, 0, -memoryIdleDays)
	for i, m := range memories {
		if m.Status == domain.MemoryActive && m.TeamID == "" && m.ShareState == "" && m.Uses == 0 && m.ConfirmedBy == domain.MemoryFromAgent &&
			m.ConfirmedAt.Before(before) && (archived == nil || m.ConfirmedAt.Before(archived.ConfirmedAt)) {
			archived = &memories[i]
		}
	}
	if archived == nil {
		return false, nil, nil
	}
	archived.Status = domain.MemoryArchived
	return true, archived, s.store.SetMemoryState(ctx, *archived, false)
}

func (s *Server) roomForMemory(w http.ResponseWriter, r *http.Request, m domain.ProjectMemory) bool {
	err := s.memoryRoomFor(r.Context(), m, 1)
	var full problem
	switch {
	case errors.As(err, &full):
		writeError(w, http.StatusConflict, string(full))
	case err != nil:
		writeError(w, 500, err.Error())
	}
	return err == nil
}

// memoryRoomFor reports as a problem when there is no room for more memories
// like m.
func (s *Server) memoryRoomFor(ctx context.Context, m domain.ProjectMemory, more int) error {
	memories, err := s.store.ListMemories(ctx, memoryRoom(m))
	if err == nil && memoriesInUse(memories)+more > maxMemories {
		return problem(memoriesFull)
	}
	return err
}

// memoriesLike finds the memories of the same project the author can see that
// say about the same.
func (s *Server) memoriesLike(ctx context.Context, a ruleAccess, m domain.ProjectMemory) ([]domain.ProjectMemory, error) {
	keys := []string{m.ProjectKey}
	if p := a.memoryProject(m); p != nil {
		keys = p.Keys
	}
	others, err := s.store.ListMemories(ctx, domain.MemoryFilter{UserID: a.user.ID, TeamIDs: a.teamIDs(), ProjectKeys: keys})
	if err != nil {
		return nil, err
	}
	others = slices.DeleteFunc(others, func(o domain.ProjectMemory) bool {
		return o.ID == m.ID || o.Status == domain.MemoryArchived || o.Status == domain.MemoryOutdated
	})
	return s.indexer.SimilarMemories(memoryOperation(ctx, a.user, m.Project), m.MemoryContent, others), nil
}

func memoryOperation(ctx context.Context, user domain.User, project string) context.Context {
	return indexer.WithOperation(ctx, indexer.NewOperation(user.ID, project))
}

// similarMemories answers with the memories that say about the same, for the
// author to decide. It reports whether it did.
func (s *Server) similarMemories(w http.ResponseWriter, r *http.Request, a ruleAccess, m domain.ProjectMemory, among func(domain.ProjectMemory) bool) bool {
	similar, err := s.memoriesLike(r.Context(), a, m)
	if err == nil {
		similar = slices.DeleteFunc(similar, func(o domain.ProjectMemory) bool { return !among(o) })
		if len(similar) == 0 {
			return false
		}
		var out []memoryView
		if out, err = s.memoryViews(r.Context(), a, similar, true); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"similar": out})
			return true
		}
	}
	writeError(w, 500, err.Error())
	return true
}

// auditMemory records what concerns a team; personal memories are nobody else's
// business.
func (s *Server) auditMemory(r *http.Request, teamID string, m domain.ProjectMemory, action string, metadata map[string]any) {
	if teamID == "" {
		return
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["name"], metadata["project"] = m.Title, m.Project
	s.auditIn(r.Context(), teamID, currentUser(r), action, "memory", m.ID, "success", metadata)
}

// embedMemories prepares memories for matching without keeping anybody waiting.
func (s *Server) embedMemories(user domain.User, memories ...domain.ProjectMemory) {
	if len(memories) == 0 || s.stopCtx.Err() != nil || !s.memoryEmbedding.CompareAndSwap(false, true) {
		return
	}
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		defer s.memoryEmbedding.Store(false)
		ctx, cancel := context.WithTimeout(s.stopCtx, time.Minute)
		defer cancel()
		s.indexer.EmbedMemories(memoryOperation(ctx, user, memories[0].Project), memories)
	}()
}

const memoryChanged = "somebody else changed the memory in the meantime; reload the page"

func (s *Server) writeMemory(w http.ResponseWriter, r *http.Request, status int, a ruleAccess, m domain.ProjectMemory) {
	views, err := s.memoryViews(r.Context(), a, []domain.ProjectMemory{m}, true)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, status, map[string]any{"memory": views[0]})
}

// ---- endpoints ----

func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	memories, err := s.store.ListMemories(r.Context(), domain.MemoryFilter{UserID: a.user.ID, TeamIDs: a.teamIDs(), SharedWith: a.managedTeams()})
	if err == nil {
		var out []memoryView
		if out, err = s.memoryViews(r.Context(), a, memories, true); err == nil {
			type teamRef struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Manager bool   `json:"manager"`
				Weekly  bool   `json:"weekly"` // its memories are organized every week
			}
			weekly, err := s.store.WeeklyReviews(r.Context())
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			teams := make([]teamRef, len(a.teams))
			for i, t := range a.teams {
				teams[i] = teamRef{t.ID, t.Name, a.mayEdit(false, t.ID, ""), slices.Contains(weekly, domain.MemoryOwner{TeamID: t.ID})}
			}
			var organize organizeState
			if organize, err = s.organizeState(r.Context(), a, memories); err == nil {
				organize.Weekly = slices.Contains(weekly, domain.MemoryOwner{UserID: a.user.ID})
				writeJSON(w, http.StatusOK, map[string]any{"memories": out, "projects": a.projects, "teams": teams, "off": a.user.MemoryOff, "organize": organize, "limit": maxMemories})
				return
			}
		}
	}
	writeError(w, 500, err.Error())
}

func (s *Server) getMemory(w http.ResponseWriter, r *http.Request) {
	m, a, ok := s.memory(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	ctx := r.Context()
	views, err := s.memoryViews(ctx, a, []domain.ProjectMemory{m}, false)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	versions, err := s.store.MemoryVersions(ctx, m.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	for i := range versions {
		versions[i].Anchors = bareAnchors(versions[i].Anchors)
	}
	flags, err := s.store.MemoryFlags(ctx, []string{m.ID})
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// The old lines are only shown to those who can see the current ones.
	old := make([][]string, len(m.Anchors))
	if check := views[0].Check; check != nil {
		for i, now := range check.Anchors {
			if now.State != indexer.CodeSame {
				old[i] = s.indexer.OldCode(ctx, m.Anchors[i])
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"memory": views[0], "versions": versions, "flags": flags, "old_code": old})
}

func (s *Server) createMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string              `json:"kind"`
		Title   string              `json:"title"`
		Body    string              `json:"body"`
		Reason  string              `json:"reason"`
		Code    []indexer.CodePlace `json:"code"`
		Project string              `json:"project"` // ruleProject.ID
		// Team saves it for the project's team instead of the author alone.
		Team  bool `json:"team"`
		Force bool `json:"force"`
	}
	if !decode(w, r, &req) {
		return
	}
	now := time.Now()
	m := domain.ProjectMemory{MemoryContent: domain.MemoryContent{Kind: req.Kind, Title: req.Title, Body: req.Body, Reason: req.Reason}}
	if !cleanMemory(w, &m.MemoryContent) || !memoryPlaces(w, req.Code) {
		return
	}
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	p := a.project(req.Project)
	if p == nil || req.Team && p.TeamID == "" {
		writeError(w, http.StatusBadRequest, "choose the project the memory is about")
		return
	}
	m.ID, m.UserID, m.ProjectKey, m.Project = identity.NewID("mem"), a.user.ID, p.Key, p.Label
	m.Status, m.Source, m.Version = domain.MemoryActive, domain.MemoryFromUser, 1
	m.ConfirmedAt, m.ConfirmedBy = now, domain.MemoryFromUser
	m.CreatedBy, m.CreatedAt, m.UpdatedBy, m.UpdatedAt = a.user.ID, now, a.user.ID, now
	if req.Team {
		s.shareWith(&m, a, p)
	}
	if m.Anchors, ok = s.consoleAnchors(w, r, p, req.Code, nil); !ok || !s.roomForMemory(w, r, m) {
		return
	}
	if !req.Force && s.similarMemories(w, r, a, m, func(domain.ProjectMemory) bool { return true }) {
		return
	}
	if err := s.store.SaveMemory(r.Context(), m); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.embedMemories(a.user, m)
	s.auditMemory(r, m.TeamID, m, "memory.create", nil)
	s.writeMemory(w, r, http.StatusCreated, a, m)
}

// consoleAnchors notes the places an author entered. Those the memory already
// has are not looked up again, as their file may be gone or not uploaded yet.
func (s *Server) consoleAnchors(w http.ResponseWriter, r *http.Request, p *ruleProject, places []indexer.CodePlace, old []domain.MemoryAnchor) ([]domain.MemoryAnchor, bool) {
	var out []domain.MemoryAnchor
	var fresh []indexer.CodePlace
	var paths []string
	for _, place := range places {
		place.Lines = nil
		if i := slices.IndexFunc(old, func(v domain.MemoryAnchor) bool {
			return v.Path == place.Path && v.Start == place.Start && v.End == place.End
		}); i >= 0 {
			out = append(out, old[i])
			continue
		}
		fresh, paths = append(fresh, place), append(paths, place.Path)
	}
	if len(fresh) == 0 {
		return out, true
	}
	names, err := s.projectBlobs(r.Context(), p, paths, time.Time{})
	if err == nil {
		var added []domain.MemoryAnchor
		var unknown []string
		if added, unknown, err = s.indexer.MemoryAnchors(r.Context(), names, fresh); err == nil {
			if len(unknown) > 0 {
				writeError(w, http.StatusBadRequest, "not found in the project's code: "+strings.Join(unknown, ", "))
				return nil, false
			}
			return append(out, added...), true
		}
	}
	writeError(w, 500, err.Error())
	return nil, false
}

func (s *Server) updateMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string              `json:"kind"`
		Title   string              `json:"title"`
		Body    string              `json:"body"`
		Reason  string              `json:"reason"`
		Code    []indexer.CodePlace `json:"code"`
		Version int                 `json:"version"`
		Force   bool                `json:"force"`
	}
	if !decode(w, r, &req) || !memoryPlaces(w, req.Code) {
		return
	}
	m, a, ok := s.memoryToChange(w, r)
	if !ok {
		return
	}
	if req.Version != m.Version {
		writeError(w, http.StatusConflict, memoryChanged)
		return
	}
	content := domain.MemoryContent{Kind: req.Kind, Title: req.Title, Body: req.Body, Reason: req.Reason}
	if !cleanMemory(w, &content) {
		return
	}
	p := a.memoryProject(m)
	if content.Anchors, ok = s.consoleAnchors(w, r, p, req.Code, m.Anchors); !ok {
		return
	}
	// Whoever rewrites a memory has looked at the code as it is now.
	names, err := s.projectBlobs(r.Context(), p, anchorPaths(content.Anchors), m.ConfirmedAt)
	if err == nil {
		content.Anchors, err = s.indexer.RenewAnchors(r.Context(), names, domain.ProjectMemory{MemoryContent: content})
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	reworded := content.Title != m.Title || content.Body != m.Body
	m.MemoryContent = content
	if !mayPublish(w, a, m) {
		return
	}
	if !req.Force && reworded && s.similarMemories(w, r, a, m, func(domain.ProjectMemory) bool { return true }) {
		return
	}
	now := time.Now()
	m.Version, m.UpdatedBy, m.UpdatedAt = m.Version+1, a.user.ID, now
	m.ConfirmedAt, m.ConfirmedBy = now, domain.MemoryFromUser
	if m.Status != domain.MemoryArchived {
		m.Status = domain.MemoryActive
	}
	if err := s.store.SaveMemory(r.Context(), m); err != nil {
		writeStoreError(w, err, "memory not found", memoryChanged)
		return
	}
	s.embedMemories(a.user, m)
	s.auditMemory(r, m.TeamID, m, "memory.update", map[string]any{"version": m.Version})
	s.writeMemory(w, r, http.StatusOK, a, m)
}

// mayPublish tells whether the caller may give the team's agents what m says.
// It answers the request itself otherwise.
func mayPublish(w http.ResponseWriter, a ruleAccess, m domain.ProjectMemory) bool {
	ok := m.TeamID == "" || a.mayEdit(false, m.TeamID, "") || !a.reviewed(m)
	if !ok {
		writeError(w, http.StatusForbidden, "the team checks memories like this one, so only its owner and administrators can change it")
	}
	return ok
}

// setMemoryStatus confirms, restores (active) or archives a memory.
func (s *Server) setMemoryStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Status string `json:"status"`
		// Version is the one the caller has seen: nobody confirms a text they
		// have not read.
		Version int `json:"version"`
	}
	if !decode(w, r, &req) {
		return
	}
	m, a, ok := s.memoryToChange(w, r)
	if !ok {
		return
	}
	if req.Version != m.Version {
		writeError(w, http.StatusConflict, memoryChanged)
		return
	}
	var err error
	switch req.Status {
	case domain.MemoryActive:
		if m.Status != domain.MemoryActive && !mayPublish(w, a, m) || m.Status == domain.MemoryArchived && !s.roomForMemory(w, r, m) {
			return
		}
		err = s.confirmMemory(r.Context(), a, &m, domain.MemoryFromUser)
	case domain.MemoryArchived:
		m.Status, m.ShareTeamID, m.ShareState = req.Status, "", ""
		err = s.store.SetMemoryState(r.Context(), m, false)
	default:
		writeError(w, http.StatusBadRequest, "unknown memory status")
		return
	}
	if err != nil {
		writeStoreError(w, err, "memory not found", memoryChanged)
		return
	}
	s.auditMemory(r, m.TeamID, m, "memory.status", map[string]any{"status": req.Status})
	s.writeMemory(w, r, http.StatusOK, a, m)
}

// confirmMemory takes a memory for right as of now: it is given to agents again
// and the code it is about is noted as it is.
func (s *Server) confirmMemory(ctx context.Context, a ruleAccess, m *domain.ProjectMemory, by string) error {
	names, err := s.projectBlobs(ctx, a.memoryProject(*m), anchorPaths(m.Anchors), m.ConfirmedAt)
	if err != nil {
		return err
	}
	return s.confirmMemoryIn(ctx, names, m, by)
}

func (s *Server) confirmMemoryIn(ctx context.Context, names []string, m *domain.ProjectMemory, by string) (err error) {
	if m.Anchors, err = s.indexer.RenewAnchors(ctx, names, *m); err != nil {
		return err
	}
	m.Status = domain.MemoryActive
	if by == domain.MemoryFromUser || m.ConfirmedBy != domain.MemoryFromUser {
		m.ConfirmedAt, m.ConfirmedBy = time.Now(), by
	}
	return s.store.SetMemoryState(ctx, *m, true)
}

// shareWith gives a memory to the team of p, or asks its managers to accept it
// when the team wants that or the memory holds commands or addresses, which all
// members' agents would read.
func (s *Server) shareWith(m *domain.ProjectMemory, a ruleAccess, p *ruleProject) {
	shared := *m
	shared.TeamID, shared.UserID, shared.ShareTeamID, shared.ShareState, shared.ProjectKey, shared.Project = p.TeamID, "", "", "", p.Key, p.Label
	if a.reviewed(shared) && !a.mayEdit(false, p.TeamID, "") {
		m.ShareTeamID, m.ShareState = p.TeamID, domain.ShareRequested
		return
	}
	*m = shared
}

// reviewed tells whether a memory of a team needs the consent of a manager.
func (a ruleAccess) reviewed(m domain.ProjectMemory) bool {
	return needsPerson(m.MemoryContent) || slices.ContainsFunc(a.teams, func(t domain.Team) bool { return t.ID == m.TeamID && t.ShareReview })
}

// needsPerson: a memory that tells what to run has to be looked at by somebody
// before agents get it.
func needsPerson(m domain.MemoryContent) bool {
	return m.Kind == domain.MemoryProcess || indexer.HasCommand(m.Title+"\n"+m.Body+"\n"+m.Reason)
}

// shareMemory moves a personal memory to its project's team, or keeps it
// personal after an agent suggested or its owner asked for that.
func (s *Server) shareMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Share   bool `json:"share"`
		Force   bool `json:"force"`
		Version int  `json:"version"` // as in setMemoryStatus
	}
	if !decode(w, r, &req) {
		return
	}
	m, a, ok := s.memory(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	owner := m.TeamID == "" && m.UserID == a.user.ID
	if !owner && !a.mayReview(m) {
		writeError(w, http.StatusForbidden, "you cannot change this memory")
		return
	}
	if req.Version != m.Version {
		writeError(w, http.StatusConflict, memoryChanged)
		return
	}
	team, action := m.ShareTeamID, "memory.share"
	if req.Share {
		i := slices.IndexFunc(a.projects, func(p *ruleProject) bool {
			return p.TeamID != "" && (m.ShareTeamID == "" || p.TeamID == m.ShareTeamID) && slices.Contains(p.Keys, m.ProjectKey)
		})
		if i < 0 {
			writeError(w, http.StatusBadRequest, "this project does not belong to a team")
			return
		}
		p := a.projects[i]
		team = p.TeamID
		s.shareWith(&m, a, p)
		if m.TeamID != "" && !s.roomForMemory(w, r, m) {
			return
		}
		if !req.Force && s.similarMemories(w, r, a, m, func(o domain.ProjectMemory) bool { return o.TeamID == p.TeamID }) {
			return
		}
		m.Status, m.ConfirmedAt, m.ConfirmedBy = domain.MemoryActive, time.Now(), domain.MemoryFromUser
	} else {
		m.ShareTeamID, m.ShareState, action = "", "", "memory.share_decline"
	}
	if err := s.store.SetMemoryState(r.Context(), m, false); err != nil {
		writeStoreError(w, err, "memory not found", memoryChanged)
		return
	}
	if m.TeamID != "" || m.ShareState == domain.ShareRequested || !owner {
		s.auditMemory(r, team, m, action, map[string]any{"waiting": m.ShareState == domain.ShareRequested})
	}
	s.writeMemory(w, r, http.StatusOK, a, m)
}

func (s *Server) flagMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if !decode(w, r, &req) {
		return
	}
	m, a, ok := s.memory(w, r, r.PathValue("id"), true)
	if !ok || !validVerdict(w, req.Verdict, &req.Note) {
		return
	}
	names, err := s.projectBlobs(r.Context(), a.memoryProject(m), anchorPaths(m.Anchors), m.ConfirmedAt)
	if err == nil {
		err = s.judgeMemory(r.Context(), a, &m, req.Verdict, req.Note, domain.MemoryFromUser, names)
	}
	if err != nil {
		writeStoreError(w, err, "memory not found", memoryChanged)
		return
	}
	s.writeMemory(w, r, http.StatusOK, a, m)
}

func validVerdict(w http.ResponseWriter, verdict string, note *string) bool {
	*note = strings.TrimSpace(*note)
	switch {
	case verdict != domain.MemoryCorrect && verdict != domain.MemoryWrong:
		writeError(w, http.StatusBadRequest, "verdict must be correct or outdated")
	case utf8.RuneCountInString(*note) > indexer.MemoryReasonMax:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("the note must not be longer than %d characters", indexer.MemoryReasonMax))
	default:
		return true
	}
	return false
}

// judgeMemory takes note of what somebody or their agent found out about a
// memory. For a team's memory that decides only what they get themselves,
// unless they may change it anyway. An agent never confirms in place of a
// person: a team's memory stays as it is, and one its owner has confirmed only
// gets the code noted anew.
func (s *Server) judgeMemory(ctx context.Context, a ruleAccess, m *domain.ProjectMemory, verdict, note, by string, names []string) error {
	if verdict == domain.MemoryCorrect && a.mayChange(*m) && (m.Status == domain.MemoryActive || m.Status == domain.MemoryOutdated) && (by == domain.MemoryFromUser || m.TeamID == "") {
		return s.confirmMemoryIn(ctx, names, m, by)
	}
	if verdict == domain.MemoryWrong && m.TeamID == "" && a.mayChange(*m) && m.Status == domain.MemoryActive {
		m.Status = domain.MemoryOutdated
		if err := s.store.SetMemoryState(ctx, *m, false); err != nil {
			return err
		}
	}
	return s.store.FlagMemory(ctx, domain.MemoryFlag{MemoryID: m.ID, UserID: a.user.ID, Verdict: verdict, Note: note, CreatedAt: time.Now()})
}

func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	m, _, ok := s.memoryToChange(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteMemory(r.Context(), m.ID); err != nil {
		writeStoreError(w, err, "memory not found", "")
		return
	}
	s.auditMemory(r, m.TeamID, m, "memory.delete", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// archiveMemories puts away what no person has looked at for long.
func (s *Server) archiveMemories(ctx context.Context) {
	now := time.Now()
	n, err := s.store.ArchiveStaleMemories(ctx, now.AddDate(0, 0, -memoryStaleDays), now.AddDate(0, 0, -memoryWaitDays))
	if err != nil {
		s.logger.Warn("project memories: archiving failed", "error", err)
	} else if n > 0 {
		s.logger.Info("project memories archived", "count", n)
	}
}
