package httpapi

import (
	"context"
	"net/http"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/domain"
)

// confirmPassword asks the signed-in user for their password again before a
// change that could lock them out, so an unattended session is not enough. It
// answers the request itself when the check fails, never with 401: the console
// takes that as an expired session. Wrong guesses count towards the same
// lockout as failed logins.
func (s *Server) confirmPassword(w http.ResponseWriter, r *http.Request, user domain.User, password string) bool {
	ip := s.clientIP(r)
	if !s.beginLogin(r.Context(), user.Username, ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, please retry later")
		return false
	}
	if !auth.VerifyPassword(user.PasswordHash, password) {
		s.loginFailed(r.Context(), user.Username, ip)
		writeError(w, http.StatusBadRequest, "current password is incorrect")
		return false
	}
	if !s.loginPassed(r.Context(), user.Username, ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, please retry later")
		return false
	}
	return true
}

// emailTaken reports whether another account owns the address.
func (s *Server) emailTaken(ctx context.Context, email, userID string) bool {
	if email == "" {
		return false
	}
	owner, err := s.store.UserByEmail(ctx, email)
	return err == nil && owner.ID != userID
}

// changeMyEmail moves the account to another address once the password is
// confirmed. The address itself is not verified, so a company login does not
// link the account by it. Accounts that only sign in through LinuxDo or a
// company login have no password to confirm; an administrator changes theirs.
func (s *Server) changeMyEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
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
	if user.PasswordHash == "" {
		writeError(w, http.StatusForbidden, "this account has no password, please contact the administrator")
		return
	}
	email, ok := normalizeEmail(req.Email)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid email address")
		return
	}
	if !s.emailDomainAllowed(ctx, email) {
		writeError(w, http.StatusBadRequest, "email domain not supported")
		return
	}
	if !s.confirmPassword(w, r, user, req.Password) {
		return
	}
	if s.emailTaken(ctx, email, user.ID) {
		writeError(w, http.StatusConflict, "email already registered")
		return
	}
	if user, ok = s.unchangedUser(w, r, user); !ok {
		return
	}
	from := user.Email
	if email != from {
		user.Email, user.EmailUnverified = email, true
	}
	if !s.saveUser(w, r, user) {
		return
	}
	s.audit(ctx, user, "user.email_change", "user", user.ID, "success", map[string]any{"from": from, "to": email})
	writeJSON(w, http.StatusOK, map[string]any{"user": s.withAvatar(ctx, user)})
}

// unchangedUser reads the account again once its password is confirmed, which
// takes a while: what an administrator did meanwhile must not be undone.
func (s *Server) unchangedUser(w http.ResponseWriter, r *http.Request, user domain.User) (domain.User, bool) {
	now, err := s.store.UserByID(r.Context(), user.ID)
	switch {
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	case now.Disabled || now.PasswordHash != user.PasswordHash:
		writeError(w, http.StatusConflict, "the account was changed in the meantime; reload the page and try again")
	default:
		return now, true
	}
	return now, false
}

// changeMyPassword replaces the password once the current one is confirmed and
// signs the account out everywhere else, in case somebody else knows the old
// one. Passkeys and access tokens stay: they do not depend on it.
func (s *Server) changeMyPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password    string `json:"password"`
		NewPassword string `json:"new_password"`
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
	if user.PasswordHash == "" {
		writeError(w, http.StatusForbidden, "this account has no password, please contact the administrator")
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.NewPassword == req.Password {
		writeError(w, http.StatusBadRequest, "choose a password other than the current one")
		return
	}
	if !s.confirmPassword(w, r, user, req.Password) {
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	user, ok := s.unchangedUser(w, r, user)
	if !ok {
		return
	}
	user.PasswordHash = hash
	if !s.saveUser(w, r, user) {
		return
	}
	n, err := s.store.DeleteOtherSessions(ctx, user.ID, currentSession(r).TokenHash)
	s.audit(ctx, user, "user.password_change", "user", user.ID, "success", map[string]any{"signed_out": n})
	if err != nil {
		s.logger.Error("signing out other devices failed", "user", user.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "the password was changed, but other devices are still signed in; sign them out on the profile page")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"signed_out": n})
}

// signOutOthers ends every session of the account but the caller's.
func (s *Server) signOutOthers(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	n, err := s.store.DeleteOtherSessions(r.Context(), user.ID, currentSession(r).TokenHash)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		s.audit(r.Context(), user, "user.sign_out_others", "user", user.ID, "success", map[string]any{"signed_out": n})
	}
	writeJSON(w, http.StatusOK, map[string]any{"signed_out": n})
}

// saveUser stores the account. An address someone else took since it was
// checked is refused by the store's unique index and reported as such.
func (s *Server) saveUser(w http.ResponseWriter, r *http.Request, user domain.User) bool {
	err := s.store.UpdateUser(r.Context(), user)
	switch {
	case err == nil:
		return true
	case s.emailTaken(r.Context(), user.Email, user.ID):
		writeError(w, http.StatusConflict, "email already registered")
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
	return false
}
