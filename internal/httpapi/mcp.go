package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The /mcp endpoint lets an administrator's agent view, test, tune, change and
// reset the retrieval configuration. It is stateless: every request carries
// its token, and the token's scopes decide which tools exist.

const mcpInstructions = `Manages the model and search configuration of this BCE server: models, request parameters, search ranking and the model that organizes project memories. Users, teams, sign-in, quotas, rules and the memories themselves are managed in the console.

Start with config_get. Each field has a level:
- direct: config_set applies it once the affected models pass a test.
- evaluated: it changes search ranking. Run config_tune with the same changes first, then pass its tune_id to config_set.
- confirm: service addresses, the embedding model and the switch for organizing memories. config_set only files a proposal; an administrator confirms it in the console, under Settings > Audit log > Change history.
API keys can neither be read nor changed here.

Every change needs the version from config_get as base_version, and a reason. To undo a change use config_reset. Ask the user before changing the configuration unless they already told you to.`

// newMCPHandler serves the configuration tools; bceRoute authenticates.
func (s *Server) newMCPHandler() http.HandlerFunc {
	cache := mcp.NewSchemaCache()
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return s.mcpServer(r, cache)
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// Requests are authenticated by a token no browser sends on its own,
		// and a local reverse proxy forwards the public Host header.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        512 << 10,
		Logger:                     s.logger,
	})
	return handler.ServeHTTP
}

// mcpSession is the caller of one MCP request.
type mcpSession struct {
	s     *Server
	user  domain.User
	grant *tokenGrant
}

func (s *Server) mcpServer(r *http.Request, cache *mcp.SchemaCache) *mcp.Server {
	m := &mcpSession{s: s, user: currentUser(r), grant: restrictedGrant(r)}
	server := mcp.NewServer(&mcp.Implementation{Name: "better-context-engine", Title: "Better Context Everywhere", Version: "1"}, &mcp.ServerOptions{
		Instructions: mcpInstructions, SchemaCache: cache, Logger: s.logger,
	})
	no, yes := false, true
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
	trial := &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &yes}
	change := &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &yes}
	addConfigTool(m, server, "config_get", "Read the current configuration: every field with its value, default, level and meaning, the version to base changes on, proposals waiting for confirmation, and the projects config_tune can search.", readOnly, m.get)
	addConfigTool(m, server, "config_history", "List past and proposed configuration changes, newest first, or read one revision in full.", readOnly, m.history)
	addConfigTool(m, server, "config_test", "Call the configured models with realistic inputs and return what they answered. Pass changes to try values without saving them. Service addresses cannot be tried here.", trial, m.test)
	addConfigTool(m, server, "config_tune", "Compare up to 3 candidate changes with the current configuration on labeled searches over one project, without saving anything. Give 5-20 cases, each a query plus the files, symbols or keywords a good result must contain; verify those labels against the code first. Returns the results, or a tune_id to call again with while the run continues.", trial, m.tune)
	if slices.Contains(m.grant.scopes, domain.ScopeConfigWrite) {
		addConfigTool(m, server, "config_set", "Change configuration fields. Applies at once when the fields' level allows it and the model tests pass; otherwise nothing is saved, or a proposal is filed for an administrator.", change, m.set)
		addConfigTool(m, server, "config_reset", "Return fields, a group or everything to the stable configuration an administrator marked, to the previous values, to a past revision, or to the program defaults.", change, m.reset)
	}
	return server
}

// addConfigTool registers a tool whose refusals reach the agent as tool
// errors, model answers included, while internal errors stay in the log.
func addConfigTool[In any](m *mcpSession, server *mcp.Server, name, description string, notes *mcp.ToolAnnotations, handle func(context.Context, In) (any, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: notes}, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		out, err := handle(ctx, in)
		if err == nil {
			return nil, out, nil
		}
		var refused *configError
		if !errors.As(err, &refused) {
			m.s.logger.Error("mcp tool failed", "tool", name, "error", err)
			return nil, nil, errors.New("internal error; see the server log")
		}
		text := refused.message
		if refused.checks != nil {
			data, _ := json.Marshal(refused.checks)
			text += "\n" + string(data)
		}
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
}

type mcpGetIn struct{}

type mcpFieldView struct {
	Name        string `json:"name"`
	Group       string `json:"group"`
	Level       string `json:"level"`
	Description string `json:"description"`
	Value       any    `json:"value"`
	Default     any    `json:"default"`
}

type mcpProjectView struct {
	ProjectID  string `json:"project_id,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
	Name       string `json:"name"`
	Team       string `json:"team,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Files      int    `json:"files"`
}

// typedConfig gives the settings the JSON types config_set accepts.
func typedConfig(rs domain.RetrievalSettings) map[string]any {
	data, _ := json.Marshal(rs)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	for name, v := range out {
		if str, ok := v.(string); ok {
			out[name] = publicConfigValue(name, str)
		}
	}
	if out["enhancer_providers"] == nil {
		out["enhancer_providers"] = []string{}
	}
	return out
}

func (m *mcpSession) get(ctx context.Context, _ mcpGetIn) (any, error) {
	st, err := m.s.configState(ctx)
	if err != nil {
		return nil, err
	}
	pending, err := m.s.store.ListConfigRevisions(ctx, domain.ConfigPending, maxPendingConfig)
	if err != nil {
		return nil, err
	}
	projects, err := m.projects(ctx)
	if err != nil {
		return nil, err
	}
	values, defaults := typedConfig(st.settings), typedConfig(m.s.retrievalSettingsFrom(nil))
	fields := make([]mcpFieldView, 0, len(configFields))
	for _, f := range configFields {
		fields = append(fields, mcpFieldView{f.name, f.group, f.level, f.about, values[f.name], defaults[f.name]})
	}
	views := make([]mcpRevisionView, 0, len(pending))
	for _, rev := range pending {
		views = append(views, revisionForAgent(rev, 0))
	}
	return map[string]any{
		"version": st.version(), "stable_revision": stableConfigID(st.raw),
		"fields": fields, "pending": views, "projects": projects,
	}, nil
}

// projects lists what the token may search: the cloud projects of its owner and
// of the teams the owner is in and, when it is not limited to some of them, the
// owner's own MCP projects.
func (m *mcpSession) projects(ctx context.Context) ([]mcpProjectView, error) {
	managed, err := m.s.readableManaged(ctx, m.user.ID)
	if err != nil {
		return nil, err
	}
	teams, err := m.s.store.ListTeams(ctx, m.user.ID, false)
	if err != nil {
		return nil, err
	}
	teamNames := map[string]string{}
	for _, t := range teams {
		teamNames[t.ID] = t.Name
	}
	out := []mcpProjectView{}
	for _, p := range managed {
		if p.SnapshotID != "" && m.grant.allows(p.ID) {
			out = append(out, mcpProjectView{ProjectID: p.ID, Name: p.Name, Team: teamNames[p.TeamID], Branch: p.Branch, Files: p.FileCount})
		}
	}
	if len(m.grant.projectIDs) > 0 {
		return out, nil
	}
	own, err := m.s.indexer.ListBCEProjects(ctx, m.user.ID)
	if err != nil {
		return nil, err
	}
	for _, p := range own {
		if p.SnapshotID != "" {
			out = append(out, mcpProjectView{SnapshotID: p.SnapshotID, Name: p.Name, Branch: p.Branch, Files: p.FileCount})
		}
	}
	return out, nil
}

func (m *mcpSession) snapshot(ctx context.Context, projectID, snapshotID string) (domain.Snapshot, error) {
	if (projectID == "") == (snapshotID == "") {
		return domain.Snapshot{}, badConfig("give either project_id or snapshot_id from config_get")
	}
	projects, err := m.projects(ctx)
	if err != nil {
		return domain.Snapshot{}, err
	}
	if !slices.ContainsFunc(projects, func(p mcpProjectView) bool {
		return p.ProjectID == projectID && p.SnapshotID == snapshotID
	}) {
		return domain.Snapshot{}, badConfig("project not found; config_get lists the projects this token can search")
	}
	if projectID != "" {
		p, err := m.s.store.ManagedProjectByID(ctx, "", projectID)
		if err != nil {
			return domain.Snapshot{}, err
		}
		snapshotID = p.SnapshotID
	}
	snap, err := m.s.store.SnapshotByID(ctx, snapshotID)
	if errors.Is(err, store.ErrNotFound) {
		return snap, badConfig("the project was updated in the meantime; call config_get again")
	}
	return snap, err
}

type mcpHistoryIn struct {
	Revision int64  `json:"revision,omitempty" jsonschema:"read this revision, including the full configuration after it"`
	Status   string `json:"status,omitempty" jsonschema:"applied, pending or rejected; all by default"`
	Limit    int    `json:"limit,omitempty" jsonschema:"1-50, 10 by default"`
}

type mcpRevisionView struct {
	Revision    int64                          `json:"revision"`
	Status      string                         `json:"status"`
	Stable      bool                           `json:"stable,omitempty"`
	Source      string                         `json:"source"`
	Action      string                         `json:"action"`
	Actor       string                         `json:"actor,omitempty"`
	Token       string                         `json:"token,omitempty"`
	Reason      string                         `json:"reason,omitempty"`
	Changes     map[string]domain.ConfigChange `json:"changes,omitempty"`
	KeysChanged []string                       `json:"keys_changed,omitempty"`
	Evidence    string                         `json:"evidence,omitempty"`
	CreatedAt   time.Time                      `json:"created_at"`
	AppliedAt   *time.Time                     `json:"applied_at,omitempty"`
	DecidedBy   string                         `json:"decided_by,omitempty"`
	Snapshot    map[string]string              `json:"configuration,omitempty"`
}

func revisionForAgent(rev domain.ConfigRevision, stable int64) mcpRevisionView {
	return mcpRevisionView{
		Revision: rev.ID, Status: rev.Status, Stable: rev.ID == stable, Source: rev.Source, Action: rev.Action,
		Actor: rev.Actor, Token: rev.TokenName, Reason: rev.Reason, Changes: publicConfigChanges(rev.Changes),
		KeysChanged: rev.KeysChanged, Evidence: rev.Evidence, CreatedAt: rev.CreatedAt, AppliedAt: rev.AppliedAt, DecidedBy: rev.DecidedBy,
	}
}

func (m *mcpSession) history(ctx context.Context, in mcpHistoryIn) (any, error) {
	st, err := m.s.configState(ctx)
	if err != nil {
		return nil, err
	}
	stable := stableConfigID(st.raw)
	if in.Revision != 0 {
		rev, err := m.revision(ctx, in.Revision)
		if err != nil {
			return nil, err
		}
		view := revisionForAgent(rev, stable)
		view.Snapshot = map[string]string{}
		for name, v := range rev.Snapshot {
			view.Snapshot[name] = publicConfigValue(name, v)
		}
		return view, nil
	}
	if !slices.Contains([]string{"", domain.ConfigApplied, domain.ConfigPending, domain.ConfigRejected}, in.Status) {
		return nil, badConfig("status must be applied, pending or rejected")
	}
	if in.Limit <= 0 {
		in.Limit = 10
	}
	revs, err := m.s.store.ListConfigRevisions(ctx, in.Status, min(in.Limit, 50))
	if err != nil {
		return nil, err
	}
	views := make([]mcpRevisionView, 0, len(revs))
	for _, rev := range revs {
		views = append(views, revisionForAgent(rev, stable))
	}
	return map[string]any{"version": st.version(), "revisions": views}, nil
}

func (m *mcpSession) revision(ctx context.Context, id int64) (domain.ConfigRevision, error) {
	rev, err := m.s.store.ConfigRevisionByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return rev, badConfig("revision %d was not found", id)
	}
	return rev, err
}

type mcpTestIn struct {
	Changes map[string]any `json:"changes,omitempty" jsonschema:"field values to try without saving, by the names config_get gives"`
	Checks  []string       `json:"checks,omitempty" jsonschema:"model paths to call: embedding, reranker, enhancer, expansion, decompose, summary, organizer; by default those the changes affect, or all"`
	Query   string         `json:"query,omitempty" jsonschema:"search question for expansion and decompose; a built-in one by default"`
	Prompt  string         `json:"prompt,omitempty" jsonschema:"prompt for the enhancer to rewrite; a built-in one by default"`
}

func (m *mcpSession) test(ctx context.Context, in mcpTestIn) (any, error) {
	if len(in.Query) > 4000 || len(in.Prompt) > 8000 {
		return nil, badConfig("query or prompt is too long")
	}
	st, err := m.s.configState(ctx)
	if err != nil {
		return nil, err
	}
	names := allModelChecks
	if len(in.Changes) > 0 {
		p, err := m.proposal(st, in.Changes)
		if err != nil {
			return nil, err
		}
		if changesLevel(p.changes) == levelConfirm {
			return nil, badConfig("service addresses and the embedding model cannot be tried here; file them with config_set and they are tested when an administrator confirms")
		}
		st, names = p.to, p.modelChecks()
		if len(names) == 0 && len(in.Checks) == 0 {
			return nil, badConfig("these fields have no model to test; compare them with config_tune")
		}
	}
	if len(in.Checks) > 0 {
		for _, c := range in.Checks {
			if !slices.Contains(allModelChecks, c) {
				return nil, badConfig("unknown check %q; use %s", c, strings.Join(allModelChecks, ", "))
			}
		}
		names = in.Checks
	}
	if err := m.s.takeConfigBudget(1, 0); err != nil {
		return nil, err
	}
	checks := m.s.indexer.SampleModels(indexer.WithTrialSettings(ctx, st.raw), st.settings, names, strings.TrimSpace(in.Query), strings.TrimSpace(in.Prompt))
	if len(checks) == 0 {
		return nil, badConfig("nothing was tested: these models are turned off")
	}
	ok, status := true, "success"
	for _, c := range checks {
		ok = ok && c.OK
	}
	if !ok {
		status = "failure"
	}
	m.audit(ctx, "retrieval_settings.test", status, map[string]any{"checks": names, "fields": len(in.Changes)})
	return map[string]any{"ok": ok, "checks": checks}, nil
}

func (m *mcpSession) proposal(st configState, changes map[string]any) (proposal, error) {
	next, err := proposedValues(st, changes)
	if err != nil {
		return proposal{}, err
	}
	p, err := m.s.propose(st, next)
	if err == nil && len(p.changes) == 0 {
		err = badConfig("nothing would change: the fields already have these values")
	}
	return p, err
}

type mcpTuneCandidate struct {
	Name    string         `json:"name,omitempty" jsonschema:"label shown in the result"`
	Changes map[string]any `json:"changes" jsonschema:"field values of this candidate, by the names config_get gives"`
}

type mcpTuneIn struct {
	TuneID      string             `json:"tune_id,omitempty" jsonschema:"continue waiting for this run, or read its result; leave the other fields out"`
	BaseVersion string             `json:"base_version,omitempty" jsonschema:"version from config_get"`
	ProjectID   string             `json:"project_id,omitempty" jsonschema:"cloud project to search, from config_get"`
	SnapshotID  string             `json:"snapshot_id,omitempty" jsonschema:"or the snapshot of an MCP project, from config_get"`
	Candidates  []mcpTuneCandidate `json:"candidates,omitempty" jsonschema:"1-3 changes to compare with the current configuration"`
	Cases       []evalCaseInput    `json:"cases,omitempty" jsonschema:"searches with a query and expected_paths, expected_symbols or expected_keywords; at least 5 to be able to apply a candidate, at most 20"`
	MaxOutput   int                `json:"max_output,omitempty" jsonschema:"output budget per search in tokens, 1600-24000"`
}

func (m *mcpSession) tune(ctx context.Context, in mcpTuneIn) (any, error) {
	if in.TuneID != "" {
		run, err := m.s.tuneRunFor(in.TuneID, m.user.ID)
		if err != nil {
			return nil, err
		}
		return m.waitTune(ctx, run), nil
	}
	if len(in.Candidates) == 0 || len(in.Candidates) > maxTuneCandidates {
		return nil, badConfig("give 1 to %d candidates", maxTuneCandidates)
	}
	if len(in.Cases) == 0 || len(in.Cases) > maxTuneCases {
		return nil, badConfig("give 1 to %d cases", maxTuneCases)
	}
	maxOutput, ok := evalMaxOutput(in.MaxOutput)
	if !ok {
		return nil, badConfig("max_output must be between 1600 and 24000")
	}
	cases, filters, err := prepareEvalCases(in.Cases)
	if err != nil {
		return nil, badConfig("%s", err.Error())
	}
	st, err := m.stateAt(ctx, in.BaseVersion)
	if err != nil {
		return nil, err
	}
	groups := make([]tuneGroup, 0, len(in.Candidates))
	for i, c := range in.Candidates {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = fmt.Sprintf("candidate %d", i+1)
		}
		p, err := m.proposal(st, c.Changes)
		if err != nil {
			return nil, badConfig("%s: %s", name, err.Error())
		}
		if changesLevel(p.changes) == levelConfirm {
			return nil, badConfig("%s: service addresses and the embedding model cannot be tuned", name)
		}
		search := false
		for field := range p.changes {
			f, _ := configFieldByName(field)
			search = search || f.search
		}
		if !search {
			return nil, badConfig("%s: these fields do not affect search results; check them with config_test", name)
		}
		groups = append(groups, tuneGroup{name: name, state: p.to, changes: p.changes})
	}
	snap, err := m.snapshot(ctx, in.ProjectID, in.SnapshotID)
	if err != nil {
		return nil, err
	}
	run, err := m.s.startTune(m.user.ID, st, groups, cases, filters, snap, maxOutput)
	if err != nil {
		return nil, err
	}
	m.audit(ctx, "retrieval_settings.tune", "success", map[string]any{"tune_id": run.id, "cases": len(cases), "candidates": len(groups)})
	return m.waitTune(ctx, run), nil
}

func (m *mcpSession) waitTune(ctx context.Context, run *tuneRun) any {
	timer := time.NewTimer(tuneWait)
	defer timer.Stop()
	select {
	case <-run.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	m.s.configJobs.mu.Lock()
	defer m.s.configJobs.mu.Unlock()
	out := map[string]any{"tune_id": run.id, "base_version": run.base, "searches_done": run.searchesDone, "searches_total": run.searchesTotal}
	select {
	case <-run.done:
	default:
		out["status"] = "running"
		out["message"] = "call config_tune again with only this tune_id"
		return out
	}
	if run.err != "" {
		out["status"], out["error"] = "failed", run.err
		return out
	}
	out["status"], out["current"], out["candidates"] = "done", run.baseline, run.candidates
	return out
}

type mcpSetIn struct {
	Changes     map[string]any `json:"changes" jsonschema:"new field values, by the names config_get gives"`
	BaseVersion string         `json:"base_version" jsonschema:"version from config_get"`
	Reason      string         `json:"reason" jsonschema:"why, for the change history"`
	TuneID      string         `json:"tune_id,omitempty" jsonschema:"config_tune run that compared exactly these changes; required for fields of level evaluated"`
}

func (m *mcpSession) set(ctx context.Context, in mcpSetIn) (any, error) {
	st, err := m.stateAt(ctx, in.BaseVersion)
	if err != nil {
		return nil, err
	}
	p, err := m.proposal(st, in.Changes)
	if err != nil {
		return nil, err
	}
	return m.submit(ctx, p, "set", in.Reason, in.TuneID, false)
}

type mcpResetIn struct {
	Fields      []string `json:"fields,omitempty" jsonschema:"fields to reset; or use group or all"`
	Group       string   `json:"group,omitempty" jsonschema:"language, ranking or endpoints"`
	All         bool     `json:"all,omitempty" jsonschema:"reset every field"`
	Target      string   `json:"target,omitempty" jsonschema:"stable (default): the configuration an administrator marked; previous: the values before the last change of these fields; revision: the configuration after a past revision; default: the program defaults"`
	Revision    int64    `json:"revision,omitempty" jsonschema:"revision number for target revision"`
	BaseVersion string   `json:"base_version" jsonschema:"version from config_get"`
	Reason      string   `json:"reason" jsonschema:"why, for the change history"`
	TuneID      string   `json:"tune_id,omitempty" jsonschema:"config_tune run that compared exactly these changes; required to reset ranking fields to values that were never in effect"`
}

func (m *mcpSession) reset(ctx context.Context, in mcpResetIn) (any, error) {
	names, err := resetFields(in)
	if err != nil {
		return nil, err
	}
	st, err := m.stateAt(ctx, in.BaseVersion)
	if err != nil {
		return nil, err
	}
	next := map[string]string{}
	var snapshot map[string]string
	switch in.Target {
	case "", "stable":
		id := stableConfigID(st.raw)
		if id == 0 {
			return nil, badConfig("no stable configuration is marked yet: an administrator marks it in the console, under Settings > Audit log > Change history; until then use target previous, revision or default")
		}
		rev, err := m.revision(ctx, id)
		if err != nil {
			return nil, err
		}
		snapshot = rev.Snapshot
	case "revision":
		rev, err := m.revision(ctx, in.Revision)
		if err != nil {
			return nil, err
		}
		if rev.Status != domain.ConfigApplied {
			return nil, badConfig("revision %d never took effect", in.Revision)
		}
		snapshot = rev.Snapshot
	case "previous":
		applied, err := m.s.appliedConfigRevisions(ctx)
		if err != nil {
			return nil, err
		}
		for _, rev := range applied {
			if len(snapshotValues(st, rev.Snapshot, names)) > 0 {
				snapshot = rev.Snapshot
				break
			}
		}
		if snapshot == nil {
			return nil, badConfig("the history holds no other values for these fields")
		}
	case "default":
		for _, name := range names {
			next[name] = "" // read as the environment or built-in default
		}
	default:
		return nil, badConfig("target must be stable, previous, revision or default")
	}
	// Values that ran before against the same services need neither a test nor
	// a comparison, so undoing works while a provider is failing.
	proven := snapshot != nil
	if snapshot != nil {
		next = snapshotValues(st, snapshot, names)
		for _, f := range configFields {
			if f.level == levelConfirm && snapshot[f.name] != st.values[f.name] {
				proven = false
			}
		}
	}
	p, err := m.s.propose(st, next)
	if err != nil {
		return nil, err
	}
	if len(p.changes) == 0 {
		return nil, badConfig("nothing would change: the fields already have these values")
	}
	return m.submit(ctx, p, "reset", in.Reason, in.TuneID, proven)
}

func resetFields(in mcpResetIn) ([]string, error) {
	given := 0
	for _, set := range []bool{len(in.Fields) > 0, in.Group != "", in.All} {
		if set {
			given++
		}
	}
	if given != 1 {
		return nil, badConfig("give exactly one of fields, group or all")
	}
	if in.All {
		return configFieldNames(), nil
	}
	if in.Group != "" {
		var names []string
		for _, f := range configFields {
			if f.group == in.Group {
				names = append(names, f.name)
			}
		}
		if names == nil {
			return nil, badConfig("group must be language, ranking or endpoints")
		}
		return names, nil
	}
	for _, name := range in.Fields {
		if _, ok := configFieldByName(name); !ok {
			return nil, badConfig("unknown field %q; config_get lists the fields", name)
		}
	}
	return in.Fields, nil
}

// stateAt reads the configuration and refuses when it is not the version the
// agent worked from.
func (m *mcpSession) stateAt(ctx context.Context, version string) (configState, error) {
	st, err := m.s.configState(ctx)
	if err != nil {
		return st, err
	}
	if version != st.version() {
		return st, conflictConfig("base_version %q is not the current version %s; call config_get and check your change against it", version, st.version())
	}
	return st, nil
}

// submit applies a change or files it for confirmation, by its strictest
// field. proven skips the test and the comparison.
func (m *mcpSession) submit(ctx context.Context, p proposal, action, reason, tuneID string, proven bool) (any, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 500 {
		return nil, badConfig("give a reason of 1-500 characters")
	}
	rev := domain.ConfigRevision{Source: "agent", Action: action, ActorID: m.user.ID, Actor: m.user.Username, TokenName: m.grant.name, Reason: reason}
	fields := make([]string, 0, len(p.changes))
	for _, name := range configFieldNames() {
		if _, ok := p.changes[name]; ok {
			fields = append(fields, name)
		}
	}
	level := changesLevel(p.changes)
	if level == levelConfirm {
		return m.file(ctx, p, rev, fields)
	}
	var checks []indexer.ModelCheck
	if proven {
		rev.Evidence = "values that were in effect before"
	} else {
		var err error
		if level == levelEvaluated {
			if rev.Evidence, err = m.s.tuneEvidence(tuneID, m.user.ID, p.from.version(), p.changes); err != nil {
				return nil, err
			}
		}
		if len(p.modelChecks()) > 0 {
			if err := m.s.takeConfigBudget(1, 0); err != nil {
				return nil, err
			}
		}
		if checks, err = m.s.testProposal(ctx, p); err != nil {
			m.audit(ctx, "retrieval_settings.update", "failure", map[string]any{"fields": fields})
			return nil, err
		}
	}
	rev, err := m.s.saveProposal(ctx, p, rev)
	if err != nil {
		return nil, err
	}
	m.audit(ctx, "retrieval_settings.update", "success", map[string]any{"revision": rev.ID, "fields": fields})
	return map[string]any{
		"status": "applied", "revision": rev.ID, "version": p.to.version(),
		"changes": publicConfigChanges(p.changes), "checks": checks,
	}, nil
}

// file stores a proposal for an administrator to confirm in the console.
func (m *mcpSession) file(ctx context.Context, p proposal, rev domain.ConfigRevision, fields []string) (any, error) {
	pending, err := m.s.store.ListConfigRevisions(ctx, domain.ConfigPending, maxPendingConfig)
	if err != nil {
		return nil, err
	}
	if len(pending) >= maxPendingConfig {
		return nil, badConfig("%d proposals already wait for confirmation; an administrator has to decide them first", maxPendingConfig)
	}
	rev.Status, rev.Changes, rev.Values, rev.CreatedAt = domain.ConfigPending, p.changes, p.next, time.Now()
	if err := m.s.store.SaveConfigRevision(ctx, &rev, p.from.expected(), nil); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, conflictConfig("the configuration changed in the meantime; read it again and retry")
		}
		return nil, err
	}
	m.audit(ctx, "retrieval_settings.propose", "success", map[string]any{"revision": rev.ID, "fields": fields})
	return map[string]any{
		"status": "pending_confirmation", "revision": rev.ID, "version": p.from.version(), "changes": publicConfigChanges(p.changes),
		"message": "Nothing changed yet. The whole change waits for an administrator to confirm it in the console, under Settings > Audit log > Change history.",
	}, nil
}

func (m *mcpSession) audit(ctx context.Context, action, result string, meta map[string]any) {
	meta["source"], meta["token"] = "agent", m.grant.name
	m.s.audit(ctx, m.user, action, "system", "retrieval", result, meta)
}
