package httpapi

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

// What agents do with project memories: they get the ones that go with a search
// next to its result, look others up, write down what is worth keeping and
// report what turned out wrong. What an agent writes may come from text it
// merely read, so it is its user's alone until a person shares it, and waits
// for their confirmation when it tells others what to run.

const memoryRequired = "memories need a personal token"

// agentProject names the project a request of the client is about.
type agentProject struct {
	ProjectName string   `json:"project_name"`
	Git         *gitMeta `json:"git"`
	ProjectID   string   `json:"project_id"`
}

// resolve gives the cloud project, if it is one, and where its code is.
func (q agentProject) resolve(s *Server, w http.ResponseWriter, r *http.Request) (domain.ManagedProject, indexer.WorkspaceMeta, bool) {
	id, ok := managedProjectParam(w, r, q.ProjectID, "", q.ProjectName != "" || q.Git != nil)
	if !ok || id == "" {
		return domain.ManagedProject{}, workspaceMeta(r, q.ProjectName, q.Git), ok
	}
	if g := restrictedGrant(r); g != nil && !g.allows(id) {
		writeErrorCode(w, http.StatusForbidden, errTokenScope, "API token is not granted this project")
		return domain.ManagedProject{}, indexer.WorkspaceMeta{}, false
	}
	project, ok := s.managedProject(w, r, id, false)
	return project, indexer.WorkspaceMeta{SnapshotID: project.SnapshotID}, ok
}

// memoriesFor gives the memories a request about a cloud project or workspace
// may see, without those the user found outdated. Restricted tokens only get
// what belongs to a team.
func (s *Server) memoriesFor(ctx context.Context, user domain.User, restricted bool, project domain.ManagedProject, repoKey, workspace string, activeOnly bool) ([]domain.ProjectMemory, error) {
	if user.MemoryOff {
		return nil, nil
	}
	_, teamID, keys, err := s.requestKeys(ctx, user, project, repoKey, workspace)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	filter := domain.MemoryFilter{UserID: user.ID, ProjectKeys: keys, ActiveOnly: activeOnly}
	if restricted {
		filter.UserID = ""
	}
	if teamID != "" {
		filter.TeamIDs = []string{teamID}
	}
	memories, err := s.store.ListMemories(ctx, filter)
	if err != nil {
		return nil, err
	}
	var shared []string
	for _, m := range memories {
		if m.TeamID != "" {
			shared = append(shared, m.ID)
		}
	}
	flags, err := s.store.MemoryFlags(ctx, shared)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(memories, func(m domain.ProjectMemory) bool {
		return slices.ContainsFunc(flags, func(f domain.MemoryFlag) bool {
			return f.MemoryID == m.ID && f.UserID == user.ID && f.Verdict == domain.MemoryWrong
		})
	}), nil
}

// ---- along with a search ----

// pendingMemories is the part of finding memories that does not depend on the
// search result, run while the search is.
type pendingMemories struct {
	memories  []domain.ProjectMemory
	closeness map[string]float64
}

// findMemories starts looking for the memories that go with a task. A failure
// costs the memories, never the answer they come with.
func (s *Server) findMemories(r *http.Request, project domain.ManagedProject, workspace, task string) <-chan pendingMemories {
	out := make(chan pendingMemories, 1)
	user, repoKey, restricted := currentUser(r), requestRepoKey(r), restrictedGrant(r) != nil
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	go func() {
		defer cancel()
		var p pendingMemories
		var err error
		if p.memories, err = s.memoriesFor(ctx, user, restricted, project, repoKey, workspace, true); err != nil {
			s.logger.Warn("project memories not available", "error", err)
			p.memories = nil
		}
		if len(p.memories) > 0 {
			var lacking bool
			ctx := memoryOperation(ctx, user, cmp.Or(project.Name, workspace))
			if p.closeness, lacking = s.indexer.MatchMemories(ctx, p.memories, task); lacking {
				s.embedMemories(user, p.memories...)
			}
		}
		out <- p
	}()
	return out
}

// searched is what a search looked at and found, or the files an agent is about
// to change.
type searched struct {
	task       string
	spans      []indexer.CodeSpan
	files      []string
	snapshotID string
	blobs      []string
	branch     string
}

// withMemories puts the memories for a search behind its result.
func (s *Server) withMemories(r *http.Request, found <-chan pendingMemories, q searched, retrieval string) string {
	if retrieval == "" {
		return retrieval
	}
	return joinTexts(retrieval, s.memoriesText(r, found, q))
}

func joinTexts(texts ...string) string {
	return strings.Join(slices.DeleteFunc(texts, func(v string) bool { return v == "" }), "\n\n")
}

// memoriesText writes out the memories that go with what an agent does. Of
// those its session got before only the titles are repeated: a subagent shares
// the session and a long conversation is shortened, so the text may be gone.
func (s *Server) memoriesText(r *http.Request, found <-chan pendingMemories, q searched) string {
	p := <-found
	if len(p.memories) == 0 {
		return ""
	}
	key := ruleSessionKey(r)
	var memories, given []domain.ProjectMemory
	for _, m := range indexer.RankMemories(p.memories, indexer.MemoryTask{Text: q.task, Close: p.closeness, Spans: q.spans, Files: q.files}) {
		if !s.ruleSessions.has(key, memoryEdition(m)) {
			memories = append(memories, m)
		} else if len(given) < 3 {
			given = append(given, m)
		}
	}
	memories = memories[:min(len(memories), 10)]
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	checks := s.indexer.CheckMemories(ctx, q.snapshotID, q.blobs, memories, false)
	memories, _ = indexer.FitMemories(memories, checks, false)
	s.gaveMemories(r, memories)
	return indexer.RenderMemories(memories, checks, q.branch, given, nil)
}

func memoryEdition(m domain.ProjectMemory) string { return fmt.Sprintf("%s@%d", m.ID, m.Version) }

// gaveMemories remembers and counts the memories an agent now has.
func (s *Server) gaveMemories(r *http.Request, memories []domain.ProjectMemory) {
	var ids, editions []string
	for _, m := range memories {
		ids, editions = append(ids, m.ID), append(editions, memoryEdition(m))
	}
	s.ruleSessions.note(ruleSessionKey(r), editions)
	s.countUses(ids, s.store.RecordMemoryUses)
}

func hitSpans(result indexer.SearchResponse) []indexer.CodeSpan {
	out := make([]indexer.CodeSpan, len(result.Hits))
	for i, h := range result.Hits {
		out[i] = indexer.CodeSpan{Path: h.Path, Start: h.StartLine, End: h.EndLine}
	}
	return out
}

// ---- tools ----

// memoriesByID writes out the memories with these IDs, or the titles of all
// without any.
func (s *Server) memoriesByID(r *http.Request, project domain.ManagedProject, ws indexer.WorkspaceMeta, workspace string, ids []string) (string, error) {
	ctx, user := r.Context(), currentUser(r)
	all, err := s.memoriesFor(ctx, user, restrictedGrant(r) != nil, project, requestRepoKey(r), workspace, len(ids) == 0)
	if err != nil {
		return "", err
	}
	if len(ids) == 0 {
		return indexer.RenderMemories(nil, nil, "", nil, all[:min(len(all), 100)]), nil
	}
	picked := slices.DeleteFunc(all, func(m domain.ProjectMemory) bool { return !slices.Contains(ids, m.ID) })
	if len(picked) == 0 {
		return "The project has no memory with this ID that the user can see; it may have been deleted.", nil
	}
	fit, rest := indexer.FitMemories(picked, nil, true)
	checks := s.indexer.CheckMemories(ctx, s.indexer.CurrentSnapshot(ctx, user.ID, ws), nil, fit, false)
	s.gaveMemories(r, fit)
	return indexer.RenderMemories(fit, checks, ws.Branch, nil, rest), nil
}

const memoryIsOff = "the user has turned project memories off in their BCE settings"

// agentMayRemember rejects tokens that are not a person's and people who do not
// want memories.
func (s *Server) agentMayRemember(w http.ResponseWriter, r *http.Request) bool {
	user := currentUser(r)
	switch {
	case restrictedGrant(r) != nil:
		writeErrorCode(w, http.StatusForbidden, errTokenScope, memoryRequired)
	case user.MemoryOff:
		writeError(w, http.StatusForbidden, memoryIsOff)
	default:
		return s.enforceRPM(w, r, "memory", s.userQuotaSettings(r.Context(), user).RPMRetrieval, "memory")
	}
	return false
}

// newMemory begins a memory of the caller's own about the project.
func (q agentProject) newMemory(w http.ResponseWriter, r *http.Request, a ruleAccess, project domain.ManagedProject, ws indexer.WorkspaceMeta, source string, now time.Time) (domain.ProjectMemory, bool) {
	m := domain.ProjectMemory{ID: identity.NewID("mem"), UserID: a.user.ID, Source: source, Branch: ws.Branch, CreatedBy: a.user.ID, CreatedAt: now}
	switch p := a.requestProject(project.ID, requestRepoKey(r), q.ProjectName); {
	case p != nil:
		m.ProjectKey, m.Project = p.Key, p.Label
	case q.ProjectName != "": // not indexed yet
		m.ProjectKey, m.Project = cmp.Or(requestRepoKey(r), nameRuleKey(q.ProjectName)), q.ProjectName
	default:
		writeError(w, http.StatusBadRequest, "choose the project the memory is about")
		return m, false
	}
	return m, true
}

// saveAgentMemory is the client's save_memory: it keeps something worth
// knowing about the project, or rewrites one of the user's own memories.
// Fields left out keep their value when ID names a memory.
func (s *Server) saveAgentMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		agentProject
		ID     string              `json:"id"`
		Kind   string              `json:"kind"`
		Title  *string             `json:"title"`
		Body   *string             `json:"body"`
		Reason *string             `json:"reason"`
		Code   []indexer.CodePlace `json:"code"`
		// Share suggests to the user to share it with the project's team.
		Share bool `json:"share"`
		// Force saves a memory although there are similar ones.
		Force bool `json:"force"`
	}
	if !decode(w, r, &req) || !s.agentMayRemember(w, r) || !memoryPlaces(w, req.Code) {
		return
	}
	project, ws, ok := req.resolve(s, w, r)
	if !ok {
		return
	}
	ctx, now := r.Context(), time.Now()
	var a ruleAccess
	var m domain.ProjectMemory
	if req.ID == "" {
		if a, ok = s.ruleAccess(w, r, true); !ok {
			return
		}
		if m, ok = req.newMemory(w, r, a, project, ws, domain.MemoryFromAgent, now); !ok {
			return
		}
	} else {
		if m, a, ok = s.memory(w, r, req.ID, true); !ok {
			return
		}
		if m.TeamID != "" || m.UserID != a.user.ID {
			writeError(w, http.StatusForbidden, "this memory belongs to a team, so it can only be changed in the BCE console; if it is wrong, pass its id and state outdated")
			return
		}
	}
	before := m.MemoryContent
	m.Kind = cmp.Or(req.Kind, m.Kind)
	for to, from := range map[*string]*string{&m.Title: req.Title, &m.Body: req.Body, &m.Reason: req.Reason} {
		if from != nil {
			*to = *from
		}
	}
	if !cleanMemory(w, &m.MemoryContent) {
		return
	}
	var unknown []string
	if len(req.Code) > 0 {
		names, err := s.indexer.SnapshotNames(ctx, a.user.ID, ws, time.Time{})
		if err == nil {
			m.Anchors, unknown, err = s.indexer.MemoryAnchors(ctx, names, req.Code)
		}
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
	}
	if m.Title != before.Title || m.Body != before.Body {
		similar, err := s.memoriesLike(ctx, a, m)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if i := slices.IndexFunc(similar, func(o domain.ProjectMemory) bool { return indexer.SameMemory(o.MemoryContent, m.MemoryContent) }); i >= 0 {
			writeJSON(w, http.StatusOK, map[string]any{"saved": false, "id": similar[i].ID, "text": "Nothing to save: " + similar[i].ID + " already says this."})
			return
		}
		if len(similar) > 0 && !req.Force {
			writeJSON(w, http.StatusOK, map[string]any{"saved": false, "text": similarMemoryText(a, similar)})
			return
		}
	}
	// What waits for the user or was put away by them stays so.
	rewritten := len(req.Code) > 0 || m.Kind != before.Kind || m.Title != before.Title || m.Body != before.Body || m.Reason != before.Reason
	switch {
	case m.Status == domain.MemoryArchived:
	case needsPerson(m.MemoryContent) && (rewritten || m.Status == ""):
		m.Status = domain.MemoryPending
	case m.Status == "" || m.Status == domain.MemoryOutdated && rewritten:
		m.Status = domain.MemoryActive
	}
	if p := a.memoryProject(m); req.Share && p != nil && p.TeamID != "" {
		m.ShareTeamID, m.ShareState = p.TeamID, domain.ShareSuggested
	}
	m.Version, m.UpdatedBy, m.UpdatedAt = m.Version+1, a.user.ID, now
	if rewritten || m.ConfirmedBy == "" {
		m.ConfirmedAt, m.ConfirmedBy = now, domain.MemoryFromAgent
	}
	var archived *domain.ProjectMemory
	if m.Version == 1 {
		own, err := s.store.ListMemories(ctx, memoryRoom(m))
		room := false
		if err == nil {
			room, archived, err = s.makeRoom(ctx, own)
		}
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if !room {
			writeError(w, http.StatusConflict, memoriesFull)
			return
		}
	}
	if err := s.store.SaveMemory(ctx, m); err != nil {
		writeStoreError(w, err, "memory not found", "somebody else changed the memory in the meantime; read it again")
		return
	}
	s.embedMemories(a.user, m)
	text := fmt.Sprintf("Saved %s: %s\n", m.ID, m.Title)
	switch {
	case m.Status == domain.MemoryArchived:
		text += "It is archived, so agents do not get it. The user can bring it back on the Memories page of the BCE console. Tell them."
	case m.Status == domain.MemoryOutdated:
		text += "It is still marked as out of date, because nothing about it changed, so agents do not get it."
	case m.Status == domain.MemoryPending && needsPerson(m.MemoryContent):
		text += "It describes a process or contains a command or address, so it is only used after the user confirms it on the Memories page of the BCE console. Tell the user."
	case m.Status == domain.MemoryPending:
		text += "It is only used after the user confirms it on the Memories page of the BCE console. Tell the user."
	default:
		text += "It is the user's own and comes along with their searches in the project " + m.Project + " from now on."
	}
	if m.ShareState == domain.ShareSuggested {
		text += "\nThe user can share it with the team on the Memories page of the BCE console. Tell them."
	}
	if archived != nil {
		text += "\nThe project was full, so " + archived.ID + " was archived, which no agent was given lately: " + archived.Title
	}
	if len(unknown) > 0 {
		text += "\nNot linked, because these files were not found: " + strings.Join(unknown, ", ")
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "id": m.ID, "status": m.Status, "text": text})
}

const maxImported = 50

// importMemories keeps the notes another tool has on the user's computer
// (--import-memory). They wait for the user to confirm them.
func (s *Server) importMemories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		agentProject
		Memories []struct {
			Kind   string `json:"kind"`
			Title  string `json:"title"`
			Body   string `json:"body"`
			Reason string `json:"reason"`
		} `json:"memories"`
	}
	if !decode(w, r, &req) || !s.agentMayRemember(w, r) {
		return
	}
	if len(req.Memories) == 0 || len(req.Memories) > maxImported {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("too few or too many memories at once; the most is %d", maxImported))
		return
	}
	project, ws, ok := req.resolve(s, w, r)
	if !ok {
		return
	}
	a, ok := s.ruleAccess(w, r, true)
	if !ok {
		return
	}
	ctx, now := r.Context(), time.Now()
	blank, ok := req.newMemory(w, r, a, project, ws, domain.MemoryFromImport, now)
	if !ok {
		return
	}
	// What the user archived is not brought back.
	own, err := s.store.ListMemories(ctx, memoryRoom(blank))
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	type skip struct {
		Title  string `json:"title"`
		Reason string `json:"reason"`
	}
	saved, skipped := []domain.ProjectMemory{}, []skip{}
	for _, v := range req.Memories {
		m := blank
		m.ID, m.MemoryContent = identity.NewID("mem"), domain.MemoryContent{Kind: v.Kind, Title: v.Title, Body: v.Body, Reason: v.Reason}
		problem := indexer.TidyMemory(&m.MemoryContent)
		if i := slices.IndexFunc(own, func(o domain.ProjectMemory) bool { return indexer.SameMemory(o.MemoryContent, m.MemoryContent) }); problem == "" && i >= 0 {
			problem = own[i].ID + " already says this"
		}
		if problem != "" {
			skipped = append(skipped, skip{m.Title, problem})
			continue
		}
		room, _, err := s.makeRoom(ctx, own)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if !room {
			skipped = append(skipped, skip{m.Title, memoriesFull})
			continue
		}
		m.Status, m.Version, m.UpdatedBy, m.UpdatedAt = domain.MemoryPending, 1, a.user.ID, now
		m.ConfirmedAt, m.ConfirmedBy = now, domain.MemoryFromAgent
		if err := s.store.SaveMemory(ctx, m); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		own, saved = append(own, m), append(saved, m)
	}
	s.embedMemories(a.user, saved...)
	writeJSON(w, http.StatusOK, map[string]any{"saved": len(saved), "skipped": skipped})
}

func similarMemoryText(a ruleAccess, similar []domain.ProjectMemory) string {
	var b strings.Builder
	b.WriteString("Not saved: there are memories that say something similar.\n\n")
	b.WriteString(indexer.RenderMemories(similar, nil, "", nil, nil))
	b.WriteString("\n\nIf one of them already says it, there is nothing to do. ")
	if slices.ContainsFunc(similar, func(m domain.ProjectMemory) bool { return m.TeamID == "" && m.UserID == a.user.ID }) {
		b.WriteString("If yours says what is right now, bring the personal one up to date: call save_memory with its id. ")
	}
	b.WriteString("If yours is really something else, call save_memory again with force set to true.")
	return b.String()
}

// flagAgentMemory is save_memory with state outdated or correct.
func (s *Server) flagAgentMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		agentProject
		ID      string `json:"id"`
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if !decode(w, r, &req) || !s.agentMayRemember(w, r) || !validVerdict(w, req.Verdict, &req.Note) {
		return
	}
	if req.Verdict == domain.MemoryWrong && req.Note == "" {
		writeError(w, http.StatusBadRequest, "say in the note what is out of date")
		return
	}
	_, ws, ok := req.resolve(s, w, r)
	if !ok {
		return
	}
	m, a, ok := s.memory(w, r, req.ID, true)
	if !ok {
		return
	}
	names, err := s.indexer.SnapshotNames(r.Context(), a.user.ID, ws, m.ConfirmedAt)
	if err == nil {
		err = s.judgeMemory(r.Context(), a, &m, req.Verdict, req.Note, domain.MemoryFromAgent, names)
	}
	if err != nil {
		writeStoreError(w, err, "memory not found", "somebody else changed the memory in the meantime; read it again")
		return
	}
	text := "Noted that it is right as of today."
	switch {
	case req.Verdict == domain.MemoryCorrect && m.TeamID != "":
		text = "Noted as your finding. A team's memory is only confirmed by a person, in the BCE console."
	case req.Verdict == domain.MemoryWrong && m.TeamID != "":
		text = "Noted. The user's agents do not get it any more; the team still has it until its author or a manager changes it in the BCE console."
	case req.Verdict == domain.MemoryWrong:
		text = "Noted. It is not used any more until the user looks at it in the BCE console. If you know what is right now, save it with save_memory and this id."
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text})
}

// removeAgentMemory is save_memory with state removed: it puts away a memory of
// the user's own that they no longer want. The user can bring it back.
func (s *Server) removeAgentMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		agentProject
		ID string `json:"id"`
	}
	if !decode(w, r, &req) || !s.agentMayRemember(w, r) {
		return
	}
	m, a, ok := s.memory(w, r, req.ID, true)
	if !ok {
		return
	}
	if m.TeamID != "" || m.UserID != a.user.ID {
		writeError(w, http.StatusForbidden, "this memory belongs to a team, so only its author or a manager can remove it, on the Memories page of the BCE console; tell the user. If it is wrong, pass state outdated instead, and the user's agents do not get it any more")
		return
	}
	if m.Status != domain.MemoryArchived {
		m.Status, m.ShareTeamID, m.ShareState = domain.MemoryArchived, "", ""
		if err := s.store.SetMemoryState(r.Context(), m, false); err != nil {
			writeStoreError(w, err, "memory not found", "somebody else changed the memory in the meantime; read it again")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": fmt.Sprintf("Removed %s: %s\nIt is archived: agents do not get it any more, and you should not go by it either. The user can bring it back or delete it on the Memories page of the BCE console.", m.ID, m.Title)})
}
