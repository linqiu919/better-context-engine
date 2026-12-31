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
	if s.loginThrottled(r.Context(), user.Username, ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, please retry later")
		return false
	}
	if !auth.VerifyPassword(user.PasswordHash, password) {
		s.noteLoginFailure(r.Context(), user.Username, ip)
		writeError(w, http.StatusBadRequest, "current password is incorrect")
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
// confirmed. The address itself is not verified. Accounts that only sign in
// through LinuxDo or a company login have no password to confirm; an
// administrator changes theirs.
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
	from := user.Email
	user.Email = email
	if !s.saveUser(w, r, user) {
		return
	}
	s.audit(ctx, user, "user.email_change", "user", user.ID, "success", map[string]any{"from": from, "to": email})
	writeJSON(w, http.StatusOK, map[string]any{"user": s.withAvatar(ctx, user)})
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
