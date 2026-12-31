package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// The model call log (see indexer/calllog.go). Every administrator sees the
// calls. What was sent and answered is only for administrators on the list of
// viewers, and each look at it is audited.

const (
	modelLogViewersKey = "model_log_viewers" // user IDs, comma separated

	modelCallPage       = 100
	modelCallExportPage = 1000
	modelLogMaxDays     = 3650
)

type modelCallView struct {
	domain.ModelCall
	// Username is empty for background work, and the ID of a deleted user.
	Username   string   `json:"username"`
	SharedWith []string `json:"shared_with,omitempty"` // names
}

// usernames maps account IDs to names, and team IDs for what a team's token did.
func (s *Server) usernames(ctx context.Context) (map[string]string, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	teams, err := s.store.ListTeams(ctx, "", true)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(users)+len(teams))
	for _, u := range users {
		names[u.ID] = u.Username
	}
	for _, t := range teams {
		names[t.ID] = t.Name
	}
	return names, nil
}

func viewModelCall(c domain.ModelCall, names map[string]string) modelCallView {
	name := func(id string) string {
		if n, ok := names[id]; ok {
			return n
		}
		return id
	}
	v := modelCallView{ModelCall: c, Username: name(c.UserID)}
	for _, id := range c.SharedWith {
		v.SharedWith = append(v.SharedWith, name(id))
	}
	return v
}

// modelCallFilter reads kind, status, since, until, operation and cursor. False
// means that an error was written.
func modelCallFilter(w http.ResponseWriter, r *http.Request) (domain.ModelCallFilter, bool) {
	q := r.URL.Query()
	f := domain.ModelCallFilter{Kind: q.Get("kind"), Status: q.Get("status"), OperationID: q.Get("operation"), Query: strings.TrimSpace(q.Get("q"))}
	bad := func(message string) (domain.ModelCallFilter, bool) {
		writeError(w, http.StatusBadRequest, message)
		return f, false
	}
	if f.Kind != "" && !slices.Contains(indexer.CallKinds, f.Kind) {
		return bad("kind must be one of " + strings.Join(indexer.CallKinds, ", "))
	}
	statuses := []string{domain.ModelCallOK, domain.ModelCallFailed, domain.ModelCallRateLimited, domain.ModelCallTimeout, domain.ModelCallCanceled}
	if f.Status != "" && !slices.Contains(statuses, f.Status) {
		return bad("status must be one of " + strings.Join(statuses, ", "))
	}
	for name, at := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if raw := q.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return bad(name + " must be an RFC 3339 time")
			}
			*at = t
		}
	}
	if raw := q.Get("cursor"); raw != "" {
		at, id, ok := strings.Cut(raw, "~")
		micros, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || id == "" {
			return bad("invalid cursor")
		}
		f.BeforeTime, f.BeforeID = time.UnixMicro(micros).UTC(), id
	}
	return f, true
}

func modelCallCursor(c domain.ModelCall) string {
	return strconv.FormatInt(c.CreatedAt.UnixMicro(), 10) + "~" + c.ID
}

// matchUsers adds the users whose name contains the search text.
func matchUsers(f *domain.ModelCallFilter, names map[string]string) {
	if f.Query == "" {
		return
	}
	for id, name := range names {
		if strings.Contains(strings.ToLower(name), strings.ToLower(f.Query)) {
			f.QueryUsers = append(f.QueryUsers, id)
		}
	}
}

// listModelCalls returns one page and the cursor of the next, empty at the end.
// Expired calls and contents are gone before the nightly cleanup deletes them.
func (s *Server) listModelCalls(ctx context.Context, f domain.ModelCallFilter, page int, values map[string]string) ([]domain.ModelCall, string, error) {
	keepCalls, keepContents := indexer.CallLogRetention(values)
	now := time.Now()
	if oldest := now.Add(-keepCalls); f.Since.Before(oldest) {
		f.Since = oldest
	}
	f.Limit = page + 1
	calls, err := s.store.ListModelCalls(ctx, f)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(calls) > page {
		calls = calls[:page]
		next = modelCallCursor(calls[page-1])
	}
	for i := range calls {
		calls[i].HasContent = calls[i].HasContent && now.Sub(calls[i].CreatedAt) < keepContents
	}
	return calls, next, nil
}

func (s *Server) modelCalls(w http.ResponseWriter, r *http.Request) {
	f, ok := modelCallFilter(w, r)
	if !ok {
		return
	}
	names, err := s.usernames(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	matchUsers(&f, names)
	calls, next, err := s.listModelCalls(r.Context(), f, modelCallPage, values)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	views := make([]modelCallView, len(calls))
	for i, c := range calls {
		views[i] = viewModelCall(c, names)
	}
	writeJSON(w, 200, map[string]any{"calls": views, "next": next})
}

// myModelCalls lists the caller's own calls, without what concerns the
// deployment or other users.
func (s *Server) myModelCalls(w http.ResponseWriter, r *http.Request) {
	f, ok := modelCallFilter(w, r)
	if !ok {
		return
	}
	f.UserID = currentUser(r).ID
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	calls, next, err := s.listModelCalls(r.Context(), f, modelCallPage, values)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	for i := range calls {
		calls[i].Host, calls[i].Error, calls[i].HTTPStatus, calls[i].SharedWith = "", "", 0, nil
	}
	writeJSON(w, 200, map[string]any{"calls": calls, "next": next})
}

// findModelCall loads the call in the path. HasContent and Content follow the
// retention; until is when the content expires.
func (s *Server) findModelCall(w http.ResponseWriter, r *http.Request, values map[string]string) (c domain.ModelCall, until time.Time, ok bool) {
	c, err := s.store.ModelCallByID(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, 500, err.Error())
		return c, until, false
	}
	keepCalls, keepContents := indexer.CallLogRetention(values)
	if err != nil || time.Since(c.CreatedAt) >= keepCalls {
		writeError(w, 404, "model call not found")
		return c, until, false
	}
	until = c.CreatedAt.Add(keepContents)
	if time.Now().After(until) {
		c.HasContent, c.Content = false, nil
	}
	return c, until, true
}

func modelLogViewers(values map[string]string) []string {
	return strings.FieldsFunc(values[modelLogViewersKey], func(r rune) bool { return r == ',' })
}

func (s *Server) modelCall(w http.ResponseWriter, r *http.Request) {
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	c, until, ok := s.findModelCall(w, r, values)
	if !ok {
		return
	}
	names, err := s.usernames(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	n, err := s.store.CountOperationCalls(r.Context(), c.OperationID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	out := map[string]any{"call": viewModelCall(c, names), "operation_calls": n, "can_view_content": slices.Contains(modelLogViewers(values), currentUser(r).ID)}
	if c.HasContent {
		out["content_until"] = until
	}
	writeJSON(w, 200, out)
}

func (s *Server) modelCallContent(w http.ResponseWriter, r *http.Request) {
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	user := currentUser(r)
	if !slices.Contains(modelLogViewers(values), user.ID) {
		s.audit(r.Context(), user, "model_call.view_content", "model_call", r.PathValue("id"), "denied", nil)
		writeError(w, http.StatusForbidden, "you are not allowed to view the content of model calls")
		return
	}
	c, until, ok := s.findModelCall(w, r, values)
	if !ok {
		return
	}
	if c.Content == nil {
		writeError(w, 404, "no content is stored for this call")
		return
	}
	// No look without a trace: unlike other audit entries, this one must be
	// written.
	if err := s.store.CreateAudit(r.Context(), domain.AuditEvent{ID: identity.NewID("audit"), ActorID: user.ID, Actor: user.Username, Action: "model_call.view_content", TargetType: "model_call", TargetID: c.ID, Result: "success",
		Metadata: map[string]any{"user_id": c.UserID, "project": c.Project, "purpose": c.Purpose}, CreatedAt: time.Now()}); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"content": c.Content, "until": until})
}

// exportModelCalls streams the calls a filter selects, never their content.
func (s *Server) exportModelCalls(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "csv" && format != "json" {
		writeError(w, http.StatusBadRequest, "format must be csv or json")
		return
	}
	f, ok := modelCallFilter(w, r)
	if !ok {
		return
	}
	names, err := s.usernames(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	matchUsers(&f, names)
	calls, next, err := s.listModelCalls(r.Context(), f, modelCallExportPage, values)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "model_call.export", "model_call", "", "success", map[string]any{"format": format, "query": f.Query, "kind": f.Kind, "status": f.Status, "since": r.URL.Query().Get("since"), "until": r.URL.Query().Get("until")})

	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="model-calls-%s.%s"`, time.Now().Format("20060102-150405"), format))
	write, finish := modelCallCSV(w)
	if format == "json" {
		write, finish = modelCallJSON(w)
	}
	for {
		for _, c := range calls {
			if err = write(viewModelCall(c, names)); err != nil {
				return // the client went away
			}
		}
		if next == "" {
			finish()
			return
		}
		last := calls[len(calls)-1]
		f.BeforeTime, f.BeforeID = last.CreatedAt, last.ID
		if calls, next, err = s.listModelCalls(r.Context(), f, modelCallExportPage, values); err != nil {
			s.logger.Warn("model call export failed", "error", err)
			panic(http.ErrAbortHandler) // a cut-off file must not look complete
		}
	}
}

func modelCallJSON(w http.ResponseWriter) (write func(modelCallView) error, finish func()) {
	w.Header().Set("Content-Type", "application/json")
	enc, separator := json.NewEncoder(w), "["
	write = func(c modelCallView) error {
		if _, err := io.WriteString(w, separator); err != nil {
			return err
		}
		separator = ","
		return enc.Encode(c)
	}
	return write, func() {
		if separator == "[" {
			_, _ = io.WriteString(w, separator)
		}
		_, _ = io.WriteString(w, "]\n")
	}
}

func modelCallCSV(w http.ResponseWriter) (write func(modelCallView) error, finish func()) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	out := csv.NewWriter(w)
	// Without a byte order mark Excel misreads names that are not ASCII.
	header := []string{"\ufefftime", "id", "operation_id", "attempt", "kind", "purpose", "model", "host", "username", "project", "shared_with", "items", "dimensions", "input_tokens", "output_tokens", "reasoning_tokens", "duration_ms", "status", "http_status", "error"}
	started := false
	start := func() {
		if !started {
			started = true
			_ = out.Write(header)
		}
	}
	write = func(c modelCallView) error {
		start()
		username := c.Username
		if c.UserID == "" {
			username = "background"
		}
		row := []string{c.CreatedAt.UTC().Format(time.RFC3339Nano), c.ID, c.OperationID, strconv.Itoa(c.Attempt), c.Kind, c.Purpose, c.Model, c.Host, username, c.Project, strings.Join(c.SharedWith, " "),
			strconv.Itoa(c.Items), strconv.Itoa(c.Dimensions), strconv.Itoa(c.InputTokens), strconv.Itoa(c.OutputTokens), strconv.Itoa(c.ReasoningTokens), strconv.FormatInt(c.DurationMS, 10), c.Status, strconv.Itoa(c.HTTPStatus), c.Error}
		for i, cell := range row {
			// Spreadsheets run cells that begin like a formula.
			if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
				row[i] = "'" + cell
			}
		}
		return out.Write(row)
	}
	return write, func() {
		start()
		out.Flush()
	}
}

// missingModelCalls is how many calls could not be stored.
func (s *Server) missingModelCalls(values map[string]string) int {
	n, _ := strconv.Atoi(values[indexer.CallLogMissingKey])
	if s.indexer != nil {
		n += s.indexer.UnsavedModelCalls()
	}
	return n
}

func (s *Server) getModelLogSettings(w http.ResponseWriter, r *http.Request) {
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	names, err := s.usernames(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	usage, err := s.store.ModelCallUsage(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	type viewer struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	viewers := []viewer{}
	for _, id := range modelLogViewers(values) {
		if name, ok := names[id]; ok {
			viewers = append(viewers, viewer{id, name})
		}
	}
	calls, contents := indexer.CallLogRetention(values)
	const day = 24 * time.Hour
	writeJSON(w, 200, map[string]any{
		"content": values[indexer.CallLogContentKey] == "true",
		// False after an upgrade, until an administrator has chosen.
		"content_decided":  values[indexer.CallLogContentKey] != "",
		"full_code":        values[indexer.CallLogCodeKey] == indexer.CallLogCodeFull,
		"days":             int(calls / day),
		"content_days":     int(contents / day),
		"viewers":          viewers,
		"can_view_content": slices.ContainsFunc(viewers, func(v viewer) bool { return v.ID == currentUser(r).ID }),
		"missing":          s.missingModelCalls(values),
		"missing_at":       values[indexer.CallLogMissingAtKey],
		"usage":            usage,
	})
}

func (s *Server) updateModelLogSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content     *bool     `json:"content"`
		FullCode    *bool     `json:"full_code"`
		Days        *int      `json:"days"`
		ContentDays *int      `json:"content_days"`
		Viewers     *[]string `json:"viewers"` // IDs of administrators
		// ClearMissing resets the count of calls that could not be stored.
		ClearMissing bool `json:"clear_missing"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	changes, audited := map[string]string{}, map[string]any{}
	if req.Content != nil {
		changes[indexer.CallLogContentKey], audited["content"] = strconv.FormatBool(*req.Content), *req.Content
	}
	if req.FullCode != nil {
		mode := "refs"
		if *req.FullCode {
			mode = indexer.CallLogCodeFull
		}
		changes[indexer.CallLogCodeKey], audited["full_code"] = mode, *req.FullCode
	}
	keepCalls, keepContents := indexer.CallLogRetention(values)
	days, contentDays := int(keepCalls/(24*time.Hour)), int(keepContents/(24*time.Hour))
	if req.Days != nil {
		days = *req.Days
		changes[indexer.CallLogDaysKey], audited["days"] = strconv.Itoa(days), days
	}
	if req.ContentDays != nil {
		contentDays = *req.ContentDays
		changes[indexer.CallLogContentDaysKey], audited["content_days"] = strconv.Itoa(contentDays), contentDays
	}
	if days < 1 || days > modelLogMaxDays || contentDays < 1 || contentDays > days {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("days must be between 1 and %d, and content_days between 1 and days", modelLogMaxDays))
		return
	}
	if req.Viewers != nil {
		users, err := s.store.ListUsers(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		viewers, names := []string{}, []string{}
		for _, id := range *req.Viewers {
			i := slices.IndexFunc(users, func(u domain.User) bool { return u.ID == id && u.Role == domain.RoleAdmin })
			if i < 0 {
				writeError(w, http.StatusBadRequest, "only administrators can be allowed to view content")
				return
			}
			if !slices.Contains(viewers, id) {
				viewers, names = append(viewers, id), append(names, users[i].Username)
			}
		}
		changes[modelLogViewersKey], audited["viewers"] = strings.Join(viewers, ","), names
	}
	if req.ClearMissing {
		changes[indexer.CallLogMissingKey], changes[indexer.CallLogMissingAtKey], audited["clear_missing"] = "", "", values[indexer.CallLogMissingKey]
	}
	if len(changes) > 0 {
		if err := s.store.SetSettings(ctx, changes); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		s.indexer.ReloadCallLogSettings()
		s.audit(ctx, currentUser(r), "model_log_settings.update", "system", "model_log", "success", audited)
	}
	s.getModelLogSettings(w, r)
}
