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

// searched is what a search looked at and found.
type searched struct {
	task       string
	spans      []indexer.CodeSpan
	snapshotID string
	blobs      []string
}

// withMemories puts the memories for a search behind its result, those the
// agent's session does not have yet.
func (s *Server) withMemories(r *http.Request, found <-chan pendingMemories, q searched, retrieval string) string {
	p := <-found
	if len(p.memories) == 0 || retrieval == "" {
		return retrieval
	}
	key := ruleSessionKey(r)
	memories := slices.DeleteFunc(p.memories, func(m domain.ProjectMemory) bool { return s.ruleSessions.has(key, memoryEdition(m)) })
	memories = indexer.RankMemories(memories, indexer.MemoryTask{Text: q.task, Close: p.closeness, Spans: q.spans})
	if len(memories) == 0 {
		return retrieval
	}
	memories = memories[:min(len(memories), 10)]
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	checks := s.indexer.CheckMemories(ctx, q.snapshotID, q.blobs, memories, false)
	memories, _ = indexer.FitMemories(memories, checks, false)
	s.gaveMemories(r, memories)
	if text := indexer.RenderMemories(memories, checks, nil); text != "" {
		return retrieval + "\n\n" + text
	}
	return retrieval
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

// recallMemories is the client's recall_memory: the memories about a question,
// some files or with the given IDs, or an overview without any of them.
func (s *Server) recallMemories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		agentProject
		Query string   `json:"query"`
		Files []string `json:"files"`
		IDs   []string `json:"ids"`
		Kind  string   `json:"kind"`
	}
	if !decode(w, r, &req) || !ruleTaskFits(w, req.Query, req.Files, req.IDs) {
		return
	}
	project, ws, ok := req.resolve(s, w, r)
	user := currentUser(r)
	if !ok || !s.enforceRPM(w, r, "memory", s.userQuotaSettings(r.Context(), user).RPMRetrieval, "memory") {
		return
	}
	if user.MemoryOff {
		writeError(w, http.StatusForbidden, memoryIsOff)
		return
	}
	ctx := memoryOperation(r.Context(), user, cmp.Or(project.Name, req.ProjectName))
	all, err := s.memoriesFor(ctx, user, restrictedGrant(r) != nil, project, requestRepoKey(r), req.ProjectName, len(req.IDs) == 0)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if req.Kind != "" {
		all = slices.DeleteFunc(all, func(m domain.ProjectMemory) bool { return m.Kind != req.Kind })
	}
	picked := all
	switch {
	case len(req.IDs) > 0:
		picked = slices.DeleteFunc(slices.Clone(all), func(m domain.ProjectMemory) bool { return !slices.Contains(req.IDs, m.ID) })
	case strings.TrimSpace(req.Query) != "" || len(req.Files) > 0:
		closeness, lacking := s.indexer.MatchMemories(ctx, all, req.Query)
		if lacking {
			s.embedMemories(user, all...)
		}
		files := make([]string, len(req.Files))
		for i, f := range req.Files {
			files[i] = indexer.CleanCodePath(f)
		}
		picked = indexer.RankMemories(all, indexer.MemoryTask{Text: req.Query, Close: closeness, Files: files})
	}
	fit, rest := indexer.FitMemories(picked, nil, true)
	snapshotID, names, err := s.indexer.SnapshotNames(ctx, user.ID, ws)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	checks := s.indexer.CheckMemories(ctx, snapshotID, names, fit, false)
	s.gaveMemories(r, fit)
	text := indexer.RenderMemories(fit, checks, rest[:min(len(rest), 30)])
	switch {
	case text == "" && len(all) == 0:
		text = "There are no memories about this project yet."
	case text == "":
		text = fmt.Sprintf("None of the project's %d memories is about this. Call recall_memory without a query for an overview.", len(all))
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": text, "count": len(picked)})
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
		m = domain.ProjectMemory{ID: identity.NewID("mem"), UserID: a.user.ID, Source: domain.MemoryFromAgent, Branch: ws.Branch, CreatedBy: a.user.ID, CreatedAt: now}
		switch p := a.requestProject(project.ID, requestRepoKey(r), req.ProjectName); {
		case p != nil:
			m.ProjectKey, m.Project = p.Key, p.Label
		case req.ProjectName != "": // not indexed yet
			m.ProjectKey, m.Project = cmp.Or(requestRepoKey(r), nameRuleKey(req.ProjectName)), req.ProjectName
		default:
			writeError(w, http.StatusBadRequest, "choose the project the memory is about")
			return
		}
		if !s.roomForMemory(w, r, m) {
			return
		}
	} else {
		if m, a, ok = s.memory(w, r, req.ID, true); !ok {
			return
		}
		if m.TeamID != "" || m.UserID != a.user.ID {
			writeError(w, http.StatusForbidden, "this memory belongs to a team, so it can only be changed in the BCE console; report it with flag_memory if it is wrong")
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
		_, names, err := s.indexer.SnapshotNames(ctx, a.user.ID, ws)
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
	m.Status = domain.MemoryActive
	if needsPerson(m.MemoryContent) {
		m.Status = domain.MemoryPending
	}
	if p := a.memoryProject(m); req.Share && p != nil && p.TeamID != "" {
		m.ShareTeamID, m.ShareState = p.TeamID, domain.ShareSuggested
	}
	m.Version, m.UpdatedBy, m.UpdatedAt = m.Version+1, a.user.ID, now
	m.ConfirmedAt, m.ConfirmedBy = now, domain.MemoryFromAgent
	if err := s.store.SaveMemory(ctx, m); err != nil {
		writeStoreError(w, err, "memory not found", "somebody else changed the memory in the meantime; read it again")
		return
	}
	s.embedMemories(a.user, m)
	text := fmt.Sprintf("Saved %s: %s\n", m.ID, m.Title)
	if m.Status == domain.MemoryPending {
		text += "It describes a process or contains a command or address, so it is only used after the user confirms it on the Memories page of the BCE console. Tell the user."
	} else {
		text += "It is the user's own and comes along with their searches in the project " + m.Project + " from now on."
	}
	if m.ShareState == domain.ShareSuggested {
		text += "\nThe user can share it with the team on the Memories page of the BCE console. Tell them."
	}
	if len(unknown) > 0 {
		text += "\nNot linked, because these files were not found: " + strings.Join(unknown, ", ")
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "id": m.ID, "status": m.Status, "text": text})
}

func similarMemoryText(a ruleAccess, similar []domain.ProjectMemory) string {
	var b strings.Builder
	b.WriteString("Not saved: there are memories that say something similar.\n\n")
	b.WriteString(indexer.RenderMemories(similar, nil, nil))
	b.WriteString("\n\nIf one of them already says it, there is nothing to do. ")
	if slices.ContainsFunc(similar, func(m domain.ProjectMemory) bool { return m.TeamID == "" && m.UserID == a.user.ID }) {
		b.WriteString("To bring a personal one up to date, call save_memory with its id. ")
	}
	b.WriteString("If yours is really something else, call save_memory again with force set to true.")
	return b.String()
}

// flagAgentMemory is the client's flag_memory.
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
	_, names, err := s.indexer.SnapshotNames(r.Context(), a.user.ID, ws)
	if err == nil {
		err = s.judgeMemory(r.Context(), a, &m, req.Verdict, req.Note, domain.MemoryFromAgent, names)
	}
	if err != nil {
		writeStoreError(w, err, "memory not found", "somebody else changed the memory in the meantime; read it again")
		return
	}
	text := "Noted that it is right as of today."
	switch {
	case req.Verdict == domain.MemoryWrong && m.TeamID != "":
		text = "Noted. The user's agents do not get it any more; the team still has it until its author or a manager changes it in the BCE console."
	case req.Verdict == domain.MemoryWrong:
		text = "Noted. It is not used any more until the user looks at it in the BCE console. If you know what is right now, save it with save_memory and this id."
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text})
}
