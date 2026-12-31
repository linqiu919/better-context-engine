package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// The activity log: administrators read all of it, those who manage a team what
// happened inside the team.

const (
	auditPageSize   = 250
	auditExportPage = 1000
)

// auditGroups are the kinds of actions the log can be narrowed to, by how their
// names begin.
var auditGroups = map[string][]string{
	"login":    {"auth.", "passkey."},
	"users":    {"user."},
	"teams":    {"team."},
	"projects": {"managed_project.", "ace_project.", "repository.", "index_job.", "eval"},
	"rules":    {"rule."},
	"memories": {"memory."},
	"tokens":   {"api_token.", "ace_token."},
	"settings": {"system_settings.", "retrieval_settings.", "quota_settings.", "model_log_settings.", "audit_settings.", "notify_channel.", "announcement.", "update."},
	"logs":     {"model_call.", "audit."},
}

// auditFilter reads team, group, result, q, since, until and cursor. False
// means that an error was written.
func auditFilter(w http.ResponseWriter, r *http.Request) (domain.AuditFilter, bool) {
	q := r.URL.Query()
	f := domain.AuditFilter{TeamID: q.Get("team"), Query: strings.TrimSpace(q.Get("q"))}
	bad := func(message string) (domain.AuditFilter, bool) {
		writeError(w, http.StatusBadRequest, message)
		return f, false
	}
	if group := q.Get("group"); group != "" {
		if f.Actions = auditGroups[group]; f.Actions == nil {
			return bad("unknown group of actions")
		}
	}
	switch q.Get("result") {
	case "":
	case "success":
		f.Result = "success"
	case "failed":
		f.Failed = true
	default:
		return bad("result must be success or failed")
	}
	var message string
	if f.Since, f.Until, f.BeforeTime, f.BeforeID, message = logRange(r); message != "" {
		return bad(message)
	}
	return f, true
}

// logRange reads since, until and the cursor of a log. message is what is wrong
// with them.
func logRange(r *http.Request) (since, until, beforeTime time.Time, beforeID, message string) {
	q := r.URL.Query()
	for name, at := range map[string]*time.Time{"since": &since, "until": &until} {
		if raw := q.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return since, until, beforeTime, "", name + " must be an RFC 3339 time"
			}
			*at = t
		}
	}
	if raw := q.Get("cursor"); raw != "" {
		at, id, ok := strings.Cut(raw, "~")
		micros, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || id == "" {
			return since, until, beforeTime, "", "invalid cursor"
		}
		beforeTime, beforeID = time.UnixMicro(micros).UTC(), id
	}
	return since, until, beforeTime, beforeID, ""
}

func logCursor(at time.Time, id string) string {
	return strconv.FormatInt(at.UnixMicro(), 10) + "~" + id
}

// listAudit returns one page and the cursor of the next, empty at the end. What
// is past its time is gone before the nightly cleanup deletes it.
func (s *Server) listAudit(ctx context.Context, f domain.AuditFilter, page int) ([]domain.AuditEvent, string, error) {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		return nil, "", err
	}
	if oldest := time.Now().AddDate(0, 0, -store.AuditDays(values)); f.Since.Before(oldest) {
		f.Since = oldest
	}
	f.Limit = page + 1
	events, err := s.store.ListAudit(ctx, f)
	if err != nil || len(events) <= page {
		return events, "", err
	}
	last := events[page-1]
	return events[:page], logCursor(last.CreatedAt, last.ID), nil
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	if f, ok := auditFilter(w, r); ok {
		s.writeAudit(w, r, f)
	}
}

func (s *Server) teamAudit(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.teamAuditFilter(w, r); ok {
		s.writeAudit(w, r, f)
	}
}

func (s *Server) teamAuditFilter(w http.ResponseWriter, r *http.Request) (domain.AuditFilter, bool) {
	t, ok := s.team(w, r, teamManagers, true)
	if !ok {
		return domain.AuditFilter{}, false
	}
	f, ok := auditFilter(w, r)
	f.TeamID = t.ID
	return f, ok
}

func (s *Server) writeAudit(w http.ResponseWriter, r *http.Request, f domain.AuditFilter) {
	events, next, err := s.listAudit(r.Context(), f, auditPageSize)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "next": next})
}

func (s *Server) exportAudit(w http.ResponseWriter, r *http.Request) {
	if f, ok := auditFilter(w, r); ok {
		s.sendAudit(w, r, f, "")
	}
}

func (s *Server) exportTeamAudit(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.teamAuditFilter(w, r); ok {
		s.sendAudit(w, r, f, f.TeamID)
	}
}

// sendAudit streams the events a filter selects. teamID is the team whose log
// is exported, empty for that of the platform.
func (s *Server) sendAudit(w http.ResponseWriter, r *http.Request, f domain.AuditFilter, teamID string) {
	q := r.URL.Query()
	format := q.Get("format")
	if format != "csv" && format != "json" {
		writeError(w, http.StatusBadRequest, "format must be csv or json")
		return
	}
	ctx := r.Context()
	teams, err := s.store.ListTeams(ctx, "", true)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	names := map[string]string{}
	for _, t := range teams {
		names[t.ID] = t.Name
	}
	events, next, err := s.listAudit(ctx, f, auditExportPage)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.auditIn(ctx, teamID, currentUser(r), "audit.export", "audit", "", "success", map[string]any{"format": format, "query": f.Query, "group": q.Get("group"), "result": q.Get("result"), "team": f.TeamID, "since": q.Get("since"), "until": q.Get("until")})

	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="activity-%s.%s"`, time.Now().Format("20060102-150405"), format))
	write, finish := exportCSV(w, []string{"time", "id", "actor", "actor_id", "action", "target_type", "target_id", "team", "result", "details"}, func(e domain.AuditEvent) []string {
		details := ""
		if len(e.Metadata) > 0 {
			raw, _ := json.Marshal(e.Metadata)
			details = string(raw)
		}
		team := names[e.TeamID]
		if team == "" {
			team = e.TeamID
		}
		return []string{e.CreatedAt.UTC().Format(time.RFC3339Nano), e.ID, e.Actor, e.ActorID, e.Action, e.TargetType, e.TargetID, team, e.Result, details}
	})
	if format == "json" {
		write, finish = exportJSON[domain.AuditEvent](w)
	}
	for {
		for _, e := range events {
			if write(e) != nil {
				return // the client went away
			}
		}
		if next == "" {
			finish()
			return
		}
		last := events[len(events)-1]
		f.BeforeTime, f.BeforeID = last.CreatedAt, last.ID
		if events, next, err = s.listAudit(ctx, f, auditExportPage); err != nil {
			s.logger.Warn("activity log export failed", "error", err)
			panic(http.ErrAbortHandler) // a cut-off file must not look complete
		}
	}
}

func (s *Server) getAuditSettings(w http.ResponseWriter, r *http.Request) {
	values, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": store.AuditDays(values)})
}

func (s *Server) updateAuditSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Days int `json:"days"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Days < store.AuditMinDays || req.Days > store.AuditMaxDays {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("the activity log must be kept for %d to %d days", store.AuditMinDays, store.AuditMaxDays))
		return
	}
	ctx := r.Context()
	values, err := s.store.GetSettings(ctx)
	if err == nil {
		err = s.store.SetSettings(ctx, map[string]string{store.AuditDaysKey: strconv.Itoa(req.Days)})
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(ctx, currentUser(r), "audit_settings.update", "system", "audit", "success", map[string]any{"from": store.AuditDays(values), "days": req.Days})
	s.getAuditSettings(w, r)
}
