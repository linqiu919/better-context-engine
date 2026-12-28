package httpapi

import (
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Console side of the configuration history: administrators confirm or reject
// what agents proposed, mark a stable revision and restore earlier ones.

type revisionView struct {
	domain.ConfigRevision
	// KeysNeeded lists API keys to enter again before this can take effect.
	KeysNeeded []string `json:"keys_needed,omitempty"`
	// Restorable is false for the configuration already in effect.
	Restorable bool `json:"restorable"`
}

func (s *Server) configRevisions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := s.configState(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	pending, err := s.store.ListConfigRevisions(ctx, domain.ConfigPending, maxPendingConfig)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	recent, err := s.store.ListConfigRevisions(ctx, "", 50)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	view := func(rev domain.ConfigRevision, target map[string]string) revisionView {
		next := s.configStateWith(st, target)
		v := revisionView{ConfigRevision: rev, KeysNeeded: keysNeeded(st.settings, next.settings)}
		v.Restorable = rev.Status == domain.ConfigApplied && len(configDiff(st.values, next.values)) > 0
		v.Values, v.Snapshot = nil, nil
		return v
	}
	out := struct {
		Version string         `json:"version"`
		Stable  int64          `json:"stable"`
		Pending []revisionView `json:"pending"`
		History []revisionView `json:"history"`
	}{Version: st.version(), Stable: stableConfigID(st.raw), Pending: []revisionView{}, History: []revisionView{}}
	for _, rev := range pending {
		out.Pending = append(out.Pending, view(rev, rev.Values))
	}
	for _, rev := range recent {
		if rev.Status != domain.ConfigPending {
			out.History = append(out.History, view(rev, snapshotValues(st, rev.Snapshot, configFieldNames())))
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) revisionFromPath(w http.ResponseWriter, r *http.Request) (domain.ConfigRevision, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid revision")
		return domain.ConfigRevision{}, false
	}
	rev, err := s.store.ConfigRevisionByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "configuration revision not found")
		return rev, false
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return rev, false
	}
	return rev, true
}

// withNewKeys adds the API keys entered in the confirmation dialog and
// refuses when a service moves to another address without one.
func withNewKeys(p proposal, keys map[string]string) error {
	needed := keysNeeded(p.from.settings, p.to.settings)
	for _, name := range needed {
		key := strings.TrimSpace(keys[name])
		if key == "" {
			return badConfig("%s: the service address changes, so its API key must be entered again (any text for a service without keys)", name)
		}
		p.next[name] = key
	}
	return nil
}

// applyRevision tests and saves next on behalf of the administrator.
func (s *Server) applyRevision(w http.ResponseWriter, r *http.Request, st configState, next map[string]string, rev domain.ConfigRevision, auditAction string) {
	var req struct {
		Keys map[string]string `json:"keys"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, user := r.Context(), currentUser(r)
	next = maps.Clone(next)
	p, err := s.propose(st, next)
	if err != nil {
		writeConfigError(w, err)
		return
	}
	if rev.ID != 0 && !maps.Equal(p.changes, rev.Changes) {
		writeConfigError(w, conflictConfig("the configuration changed since this was proposed; reject it and have it proposed again"))
		return
	}
	if len(p.changes) == 0 {
		writeConfigError(w, conflictConfig("this configuration is already in effect"))
		return
	}
	if err := withNewKeys(p, req.Keys); err != nil {
		writeConfigError(w, err)
		return
	}
	if p, err = s.propose(st, next); err != nil {
		writeConfigError(w, err)
		return
	}
	checks, err := s.testProposal(ctx, p)
	if err != nil {
		writeConfigError(w, err)
		return
	}
	rev.DecidedBy = user.Username
	if saved, err := s.saveProposal(ctx, p, rev); err != nil {
		writeConfigError(w, err)
		return
	} else {
		rev = saved
	}
	s.audit(ctx, user, auditAction, "system", "retrieval", "success", map[string]any{"revision": rev.ID})
	writeJSON(w, 200, map[string]any{"revision": rev.ID, "checks": checks, "settings": s.redactRetrievalSettings(p.to.versioned())})
}

func (s *Server) approveConfigRevision(w http.ResponseWriter, r *http.Request) {
	rev, ok := s.revisionFromPath(w, r)
	if !ok {
		return
	}
	if rev.Status != domain.ConfigPending {
		writeError(w, http.StatusConflict, "this change was already decided")
		return
	}
	st, err := s.configState(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.applyRevision(w, r, st, rev.Values, rev, "retrieval_settings.approve")
}

func (s *Server) rejectConfigRevision(w http.ResponseWriter, r *http.Request) {
	rev, ok := s.revisionFromPath(w, r)
	if !ok {
		return
	}
	user := currentUser(r)
	rev.Status, rev.DecidedBy, rev.Values = domain.ConfigRejected, user.Username, nil
	if err := s.store.SaveConfigRevision(r.Context(), &rev, nil, nil); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "this change was already decided")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	s.audit(r.Context(), user, "retrieval_settings.reject", "system", "retrieval", "success", map[string]any{"revision": rev.ID})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) restoreConfigRevision(w http.ResponseWriter, r *http.Request) {
	rev, ok := s.revisionFromPath(w, r)
	if !ok {
		return
	}
	if rev.Status != domain.ConfigApplied {
		writeError(w, http.StatusConflict, "only a configuration that was in effect can be restored")
		return
	}
	st, err := s.configState(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	user := currentUser(r)
	s.applyRevision(w, r, st, snapshotValues(st, rev.Snapshot, configFieldNames()), domain.ConfigRevision{
		Source: "console", Action: "restore", ActorID: user.ID, Actor: user.Username,
		Reason: "#" + strconv.FormatInt(rev.ID, 10),
	}, "retrieval_settings.restore")
}

// markStableConfig marks the configuration in effect as the one a full reset
// returns to.
func (s *Server) markStableConfig(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), currentUser(r)
	st, err := s.configState(ctx)
	if err == nil {
		err = s.ensureConfigBaseline(ctx, st)
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	applied, err := s.appliedConfigRevisions(ctx)
	if err != nil || len(applied) == 0 {
		writeError(w, 500, "the configuration history could not be read")
		return
	}
	id := applied[0].ID
	if err := s.store.SetSettings(ctx, map[string]string{stableConfigKey: strconv.FormatInt(id, 10)}); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.audit(ctx, user, "retrieval_settings.mark_stable", "system", "retrieval", "success", map[string]any{"revision": id})
	writeJSON(w, 200, map[string]any{"stable": id})
}
