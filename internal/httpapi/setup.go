package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

// The setup guide. A new deployment opens it for its administrator, who may
// leave it at any point and come back; an upgraded one only opens it on
// request. What it configures are ordinary settings, saved by their own
// requests; only its progress is kept here.
const (
	setupStateKey = "setup_state"
	setupStepKey  = "setup_step"
	setupOpen     = "open"  // a new deployment, being set up
	setupAgain    = "again" // reopened from the settings
	setupLater    = "later" // left early; the overview offers to go on
	setupDone     = "done"

	todosHiddenKey = "todos_hidden" // comma separated
)

var setupSteps = []string{"usage", "models", "signup", "connect", "done"}

// The values of .env.example. They are public, so leaving one in place is as
// good as having none.
const (
	examplePassword   = "replace-with-a-long-random-password"
	exampleKey        = "replace-with-a-stable-long-encryption-secret"
	exampleModelKey   = "sk-replace-with-your-siliconflow-key"
	examplePublicHost = "bce.example.com"
	exampleMailUser   = "your-account@gmail.com"
)

// keyedHosts are the model services that refuse requests without a key.
var keyedHosts = []string{"api.siliconflow.cn", "api.voyageai.com", "api.openai.com", "openrouter.ai"}

// setupNote is something about the deployment an administrator should know.
// Level is "fix" for what loses data or is unsafe or broken, else "tip".
type setupNote struct {
	Key   string `json:"key"`
	Level string `json:"level"`
}

func setupIsOpen(values map[string]string) bool {
	switch values[setupStateKey] {
	case setupOpen, setupAgain:
		return true
	}
	return values[usageModeKey] == usagePending
}

type examplePasswordCheck struct {
	hash    string
	example bool
}

// adminExamplePassword reports whether the first administrator still has the
// password of .env.example. Checking a password is slow on purpose, so the
// answer is kept until the password changes.
func (s *Server) adminExamplePassword(ctx context.Context) bool {
	admin, err := s.store.UserByUsername(ctx, s.config.BootstrapAdminUsername)
	if err != nil || admin.Disabled || admin.PasswordHash == "" {
		return false
	}
	last := s.examplePassword.Load()
	if last == nil || last.hash != admin.PasswordHash {
		last = &examplePasswordCheck{admin.PasswordHash, auth.VerifyPassword(admin.PasswordHash, examplePassword)}
		s.examplePassword.Store(last)
	}
	return last.example
}

// modelKeyMissing reports whether the embedding service needs a key and has
// none, which leaves only keyword search.
func (s *Server) modelKeyMissing(st configState) bool {
	u, err := url.Parse(st.settings.EmbeddingURL)
	if err != nil || !slices.Contains(keyedHosts, u.Hostname()) {
		return false
	}
	keys := indexer.SplitAPIKeys(st.settings.EmbeddingAPIKey)
	if len(keys) == 0 {
		keys = indexer.SplitAPIKeys(st.raw["model_api_key"] + "\n" + s.config.ModelAPIKey)
	}
	return !slices.ContainsFunc(keys, func(key string) bool { return key != exampleModelKey })
}

// deploymentChecks lists what only the environment variables can change.
func (s *Server) deploymentChecks() []setupNote {
	checks := []setupNote{}
	if s.config.DatabaseURL == "" {
		checks = append(checks, setupNote{"memory_store", "fix"})
	}
	if s.config.EncryptionKey == exampleKey {
		checks = append(checks, setupNote{"example_key", "fix"})
	}
	if s.config.PublicURL == "" || strings.Contains(s.config.PublicURL, examplePublicHost) {
		checks = append(checks, setupNote{"public_url", "tip"})
	}
	if !s.smtpConfigured() || s.config.SMTPUsername == exampleMailUser {
		checks = append(checks, setupNote{"smtp", "tip"})
	}
	return checks
}

// setupTodos lists what the overview reminds administrators of: what needs a
// fix on any deployment, and after an upgrade the choices it left open.
func (s *Server) setupTodos(ctx context.Context, st configState) []setupNote {
	hidden := strings.Split(st.raw[todosHiddenKey], ",")
	todos := []setupNote{}
	add := func(key, level string, applies func() bool) {
		if !slices.Contains(hidden, key) && applies() {
			todos = append(todos, setupNote{key, level})
		}
	}
	later := st.raw[setupStateKey] == setupLater
	add("memory_store", "fix", func() bool { return s.config.DatabaseURL == "" })
	add("example_password", "fix", func() bool { return s.adminExamplePassword(ctx) })
	add("linuxdo", "fix", func() bool {
		return slices.Contains(s.config.RetiredEnv, "LINUXDO_CLIENT_ID") && st.raw["oauth_client_id"] == ""
	})
	add("ace_token", "fix", func() bool { return slices.Contains(s.config.RetiredEnv, "ACE_TOKEN") })
	if later {
		todos = append(todos, setupNote{"setup", "tip"})
	}
	add("model_key", "tip", func() bool { return !later && s.modelKeyMissing(st) })
	history := versionHistory(st.raw)
	if len(history) == 0 || history[len(history)-1].At.IsZero() {
		return todos // never upgraded
	}
	add("team", "tip", func() bool {
		if st.raw[usageModeKey] != usagePersonal {
			return false
		}
		users, err := s.store.ListUsers(ctx)
		return err == nil && len(users) > 1
	})
	add("model_log", "tip", func() bool { return st.raw[indexer.CallLogContentKey] == "" })
	return todos
}

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), currentUser(r)
	st, err := s.configState(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	state, step := st.raw[setupStateKey], st.raw[setupStepKey]
	if state == "" && setupIsOpen(st.raw) {
		state = setupOpen
	}
	if step == "" {
		step = setupSteps[0]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"state": state, "step": step,
		// Only its owner can replace the password here.
		"example_password": user.Username == s.config.BootstrapAdminUsername && s.adminExamplePassword(ctx),
		"checks":           s.deploymentChecks(),
		"todos":            s.setupTodos(ctx, st),
		"model_key":        !s.modelKeyMissing(st),
		// Signup is open by default; a new deployment is offered to close it
		// until the administrator has chosen.
		"close_signup": state == setupOpen && st.raw["registration_enabled"] == "",
		"connected":    s.clientView(user.ID) != nil,
	})
}

func (s *Server) updateSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		State    string `json:"state"`
		Step     string `json:"step"`
		HideTodo string `json:"hide_todo"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	changes := map[string]string{}
	if req.Step != "" {
		if !slices.Contains(setupSteps, req.Step) {
			writeError(w, http.StatusBadRequest, "invalid setup step")
			return
		}
		changes[setupStepKey] = req.Step
	}
	switch req.State {
	case "":
	case setupOpen, setupAgain:
		changes[setupStateKey] = req.State
	case setupLater, setupDone:
		if values[setupStateKey] != setupAgain && s.adminExamplePassword(ctx) && setupIsOpen(values) {
			writeError(w, http.StatusForbidden, "replace the example password first")
			return
		}
		changes[setupStateKey] = req.State
		if values[usageModeKey] == usagePending {
			changes[usageModeKey] = usagePersonal
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid setup state")
		return
	}
	switch hidden := values[todosHiddenKey]; {
	case req.HideTodo == "":
	case req.HideTodo == "setup":
		changes[setupStateKey] = setupDone
	case !slices.Contains([]string{"memory_store", "example_password", "linuxdo", "ace_token", "model_key", "team", "model_log"}, req.HideTodo):
		writeError(w, http.StatusBadRequest, "invalid reminder")
		return
	case !slices.Contains(strings.Split(hidden, ","), req.HideTodo):
		changes[todosHiddenKey] = strings.TrimPrefix(hidden+","+req.HideTodo, ",")
	}
	if len(changes) > 0 {
		if err := s.store.SetSettings(ctx, changes); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// replaceExamplePassword lets the first administrator choose a password while
// theirs is the public example. Everyone who signed in with the old one is
// signed out and loses the passkeys they added; the caller gets a new session.
func (s *Server) replaceExamplePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	user, err := s.store.UserByID(ctx, currentUser(r).ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, examplePassword) {
		writeError(w, http.StatusConflict, "the example password was already replaced; reload the page")
		return
	}
	if req.Password == examplePassword {
		writeError(w, http.StatusBadRequest, "choose a password other than the example")
		return
	}
	if user.PasswordHash, err = auth.HashPassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.saveUser(w, r, user) {
		return
	}
	if err := errors.Join(s.store.DeleteUserSessions(ctx, user.ID), s.store.DeleteUserPasskeys(ctx, user.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	raw, session, err := s.auth.StartSession(ctx, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.setSessionCookie(w, raw, session)
	s.audit(ctx, user, "user.update", "user", user.ID, "success", map[string]any{"password": "replaced the example"})
	writeJSON(w, http.StatusOK, s.accountView(ctx, user, session))
}
