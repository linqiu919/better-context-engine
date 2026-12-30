package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

const testPassword = "correct horse battery"

// consoleServer is a server with one account per name, each with testPassword.
func consoleServer(t *testing.T, cfg config.Config, names ...string) (*Server, store.Store) {
	t.Helper()
	st := store.NewMemory()
	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		role := domain.RoleUser
		if name == "admin" {
			role = domain.RoleAdmin
		}
		if err := st.CreateUser(t.Context(), domain.User{ID: name, Username: name, Role: role, PasswordHash: hash, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	cfg.SessionTTL = time.Hour
	s := New(cfg, st, auth.New(st, time.Hour), nil, events.New(), slog.New(slog.DiscardHandler))
	t.Cleanup(func() { s.Close(context.Background()) })
	return s, st
}

// consoleClient sends requests in a session of the user, or signed out when
// userID is empty.
func consoleClient(t *testing.T, s *Server, userID string) func(method, path string, body any) (int, map[string]any) {
	t.Helper()
	var raw string
	var session domain.Session
	if userID != "" {
		user, err := s.store.UserByID(t.Context(), userID)
		if err != nil {
			t.Fatal(err)
		}
		if raw, session, err = s.auth.StartSession(t.Context(), user); err != nil {
			t.Fatal(err)
		}
	}
	return func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		payload, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		if raw != "" {
			req.AddCookie(&http.Cookie{Name: "bce_session", Value: raw})
			req.Header.Set("X-CSRF-Token", session.CSRFToken)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
}

func expect(t *testing.T, what string, status int, body map[string]any, wantStatus int, wantError string) {
	t.Helper()
	got, _ := body["error"].(string)
	if status != wantStatus || got != wantError {
		t.Fatalf("%s: %d %v, want %d %q", what, status, body, wantStatus, wantError)
	}
}

func TestChangeMyEmail(t *testing.T) {
	s, st := consoleServer(t, config.Config{}, "alice", "bob")
	alice, bob := consoleClient(t, s, "alice"), consoleClient(t, s, "bob")
	change := func(client func(string, string, any) (int, map[string]any), email, password string) (int, map[string]any) {
		t.Helper()
		return client("PUT", "/api/v1/me/email", map[string]string{"email": email, "password": password})
	}
	emailOf := func(id string) string {
		t.Helper()
		user, err := st.UserByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return user.Email
	}
	status, body := change(alice, "alice@gmail.com", "wrong password")
	expect(t, "wrong password", status, body, 400, "current password is incorrect")
	status, body = change(alice, "alice@example.com", testPassword)
	expect(t, "domain off the list", status, body, 400, "email domain not supported")
	if emailOf("alice") != "" {
		t.Fatalf("refused change saved %q", emailOf("alice"))
	}
	status, body = change(alice, "Alice@Gmail.com", testPassword)
	expect(t, "add", status, body, 200, "")
	status, body = change(bob, "alice@gmail.com", testPassword)
	expect(t, "address of another account", status, body, 409, "email already registered")
	status, body = change(alice, "alice@qq.com", testPassword)
	expect(t, "change", status, body, 200, "")
	if emailOf("alice") != "alice@qq.com" || emailOf("bob") != "" {
		t.Fatalf("emails = %q, %q", emailOf("alice"), emailOf("bob"))
	}
	if err := st.CreateUser(t.Context(), domain.User{ID: "dan", Username: "dan", LinuxDoID: 7}); err != nil {
		t.Fatal(err)
	}
	status, body = change(consoleClient(t, s, "dan"), "dan@gmail.com", "")
	expect(t, "account without a password", status, body, 403, "this account has no password, please contact the administrator")
}

func TestPasswordConfirmationLockout(t *testing.T) {
	s, _ := consoleServer(t, config.Config{}, "alice")
	alice := consoleClient(t, s, "alice")
	for range loginFailLimit {
		status, body := alice("PUT", "/api/v1/me/email", map[string]string{"email": "a@gmail.com", "password": "nope"})
		expect(t, "wrong password", status, body, 400, "current password is incorrect")
	}
	status, body := alice("PUT", "/api/v1/me/email", map[string]string{"email": "a@gmail.com", "password": testPassword})
	expect(t, "locked out", status, body, 429, "too many failed login attempts, please retry later")
}

func TestAdminChangesEmail(t *testing.T) {
	s, st := consoleServer(t, config.Config{}, "admin", "alice", "bob")
	admin, alice := consoleClient(t, s, "admin"), consoleClient(t, s, "alice")
	set := func(id string, patch map[string]any) (int, map[string]any) {
		t.Helper()
		return admin("PATCH", "/api/v1/admin/users/"+id, patch)
	}
	status, body := set("alice", map[string]any{"email": " Alice@Example.com "})
	expect(t, "set", status, body, 200, "")
	status, body = set("bob", map[string]any{"email": "alice@example.com"})
	expect(t, "taken", status, body, 409, "email already registered")
	status, body = set("bob", map[string]any{"email": "nonsense"})
	expect(t, "invalid", status, body, 400, "invalid email address")
	status, body = set("alice", map[string]any{"quota_daily_enhance": 5})
	expect(t, "other field", status, body, 200, "")
	if user, _ := st.UserByID(t.Context(), "alice"); user.Email != "alice@example.com" {
		t.Fatalf("email = %q", user.Email)
	}
	// The change does not sign the user out.
	status, body = alice("GET", "/api/v1/me", nil)
	if status != 200 || body["has_password"] != true {
		t.Fatalf("me: %d %v", status, body)
	}
	status, body = alice("PATCH", "/api/v1/admin/users/alice", map[string]any{"email": "x@example.com"})
	if status != 403 {
		t.Fatalf("not an admin: %d %v", status, body)
	}
	status, body = set("alice", map[string]any{"email": ""})
	expect(t, "clear", status, body, 200, "")
	if user, _ := st.UserByID(t.Context(), "alice"); user.Email != "" {
		t.Fatalf("email = %q", user.Email)
	}
}
