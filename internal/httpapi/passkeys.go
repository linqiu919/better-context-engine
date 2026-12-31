package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
	"github.com/redis/go-redis/v9"
)

const (
	maxPasskeys = 10
	// passkeyTTL is how long the browser's answer to a challenge is accepted.
	passkeyTTL = 5 * time.Minute
	// passkeyRPM bounds the sign-ins one address may start per minute: every
	// one stores a challenge, and nobody is signed in yet.
	passkeyRPM = 30
)

// newPasskeys sets passkeys up for the public address. They are bound to its
// host name, and browsers only offer them on HTTPS or localhost, so it returns
// nil for anything else, an IP address included.
func newPasskeys(publicURL string) *webauthn.WebAuthn {
	u, err := url.Parse(publicURL)
	if err != nil || (u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost")) {
		return nil
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyTTL}
	w, err := webauthn.New(&webauthn.Config{
		RPID:                  strings.ToLower(u.Hostname()),
		RPDisplayName:         "Better Context Engine",
		RPOrigins:             []string{u.Scheme + "://" + strings.ToLower(u.Host)},
		AttestationPreference: protocol.PreferNoAttestation,
		// Stored on the device with the account, so signing in needs no
		// username; the fingerprint, face or PIN is asked for every time.
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return nil
	}
	return w
}

// passkeyUser is an account with its passkeys, as the WebAuthn library wants it.
type passkeyUser struct {
	domain.User
	credentials webauthn.Credentials
}

func (u passkeyUser) WebAuthnID() []byte                         { return []byte(u.ID) }
func (u passkeyUser) WebAuthnName() string                       { return u.Username }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.Username }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

func (s *Server) passkeyUser(ctx context.Context, userID string) (passkeyUser, error) {
	user, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return passkeyUser{}, err
	}
	keys, err := s.store.ListPasskeys(ctx, userID)
	if err != nil {
		return passkeyUser{}, err
	}
	u := passkeyUser{User: user, credentials: make(webauthn.Credentials, len(keys))}
	for i, k := range keys {
		if err := json.Unmarshal([]byte(k.Credential), &u.credentials[i]); err != nil {
			return passkeyUser{}, err
		}
	}
	return u, nil
}

func passkeyID(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// storePasskeyData keeps what is needed to check the browser's answer under the
// challenge the answer will carry.
func (s *Server) storePasskeyData(ctx context.Context, data *webauthn.SessionData) {
	if s.redisUsable() {
		raw, _ := json.Marshal(data)
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		err := s.redis.Set(rctx, redisKeyPrefix+"passkey:"+data.Challenge, raw, passkeyTTL).Err()
		if err == nil {
			return
		}
		s.noteRedisError(ctx, "passkey", err)
	}
	now := time.Now()
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	for challenge, old := range s.passkeyData {
		if now.After(old.Expires) {
			delete(s.passkeyData, challenge)
		}
	}
	s.passkeyData[data.Challenge] = *data
}

// takePasskeyData hands the data out once, so an answer cannot be replayed.
func (s *Server) takePasskeyData(ctx context.Context, challenge string) (data webauthn.SessionData, ok bool) {
	s.quotaMu.Lock()
	data, ok = s.passkeyData[challenge]
	delete(s.passkeyData, challenge)
	s.quotaMu.Unlock()
	if ok || !s.redisUsable() {
		return data, ok
	}
	key := redisKeyPrefix + "passkey:" + challenge
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	pipe := s.redis.TxPipeline()
	raw := pipe.Get(rctx, key)
	pipe.Del(rctx, key)
	if _, err := pipe.Exec(rctx); err != nil {
		if !errors.Is(err, redis.Nil) {
			s.noteRedisError(ctx, "passkey", err)
		}
		return data, false
	}
	return data, json.Unmarshal([]byte(raw.Val()), &data) == nil
}

// passkeyOrigin is the only address passkeys work under, empty when they are
// not available. The console hides them elsewhere.
func (s *Server) passkeyOrigin() string {
	if s.passkeys == nil {
		return ""
	}
	return s.passkeys.Config.RPOrigins[0]
}

func (s *Server) passkeysAvailable(w http.ResponseWriter) bool {
	if s.passkeys == nil {
		writeError(w, http.StatusNotFound, "passkeys are not available on this server")
		return false
	}
	return true
}

// ---- sign-in ----

func (s *Server) passkeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	if !s.passkeysAvailable(w) {
		return
	}
	if !s.allowRPM(r.Context(), "ip:"+s.clientIP(r), "passkey", passkeyRPM) {
		writeError(w, http.StatusTooManyRequests, "too many requests, please retry later")
		return
	}
	options, data, err := s.passkeys.BeginDiscoverableLogin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.storePasskeyData(r.Context(), data)
	writeJSON(w, http.StatusOK, options)
}

func (s *Server) passkeyLogin(w http.ResponseWriter, r *http.Request) {
	if !s.passkeysAvailable(w) {
		return
	}
	var req struct {
		Credential json.RawMessage `json:"credential"`
	}
	if !decode(w, r, &req) {
		return
	}
	answer, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid passkey response")
		return
	}
	ctx := r.Context()
	data, ok := s.takePasskeyData(ctx, answer.Response.CollectedClientData.Challenge)
	if !ok {
		writeError(w, http.StatusBadRequest, "the passkey request has expired, please retry")
		return
	}
	user, err := s.verifyPasskey(ctx, data, answer)
	if err != nil {
		s.logger.Warn("passkey sign-in refused", "user", user.ID, "error", err)
		s.audit(ctx, domain.User{}, "auth.login", "user", user.Username, "failure", map[string]any{"ip": s.clientIP(r), "method": "passkey"})
		writeError(w, http.StatusUnauthorized, "this passkey cannot sign in")
		return
	}
	if s.refuseOtherLogin(w, r, user) {
		return
	}
	raw, session, err := s.auth.StartSession(ctx, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start the session, please retry")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "bce_session", Value: raw, Path: "/", HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt})
	s.audit(ctx, user, "auth.login", "user", user.ID, "success", map[string]any{"method": "passkey"})
	writeJSON(w, http.StatusOK, s.accountView(ctx, user, session))
}

// verifyPasskey checks the browser's answer and records the use. The user is
// returned with an error too when the answer named one.
func (s *Server) verifyPasskey(ctx context.Context, data webauthn.SessionData, answer *protocol.ParsedCredentialAssertionData) (domain.User, error) {
	var user passkeyUser
	_, credential, err := s.passkeys.ValidatePasskeyLogin(func(_, userID []byte) (webauthn.User, error) {
		var err error
		if user, err = s.passkeyUser(ctx, string(userID)); err != nil {
			return nil, err
		}
		if user.Disabled {
			return nil, errors.New("account disabled")
		}
		return user, nil
	}, data, answer)
	if err != nil {
		return user.User, err
	}
	// The device counts signatures; a count that does not grow means the key
	// was copied.
	if credential.Authenticator.CloneWarning {
		return user.User, errors.New("signature counter did not increase")
	}
	record, err := json.Marshal(credential)
	if err != nil {
		return user.User, err
	}
	return user.User, s.store.UsePasskey(ctx, passkeyID(credential.ID), string(record), time.Now())
}

// ---- account settings ----

func (s *Server) myPasskeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.ListPasskeys(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": keys})
}

// passkeyOptions starts adding a passkey once the password is confirmed.
// Accounts that only sign in through LinuxDo or a company login have no
// password and cannot add one.
func (s *Server) passkeyOptions(w http.ResponseWriter, r *http.Request) {
	if !s.passkeysAvailable(w) {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	user, err := s.passkeyUser(ctx, currentUser(r).ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if user.PasswordHash == "" {
		writeError(w, http.StatusForbidden, "this account has no password, please contact the administrator")
		return
	}
	if !s.confirmPassword(w, r, user.User, req.Password) || !passkeyRoom(w, len(user.credentials)) {
		return
	}
	options, data, err := s.passkeys.BeginRegistration(user, webauthn.WithExclusions(user.credentials.CredentialDescriptors()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.storePasskeyData(ctx, data)
	writeJSON(w, http.StatusOK, options)
}

func passkeyRoom(w http.ResponseWriter, have int) bool {
	if have >= maxPasskeys {
		writeError(w, http.StatusConflict, "too many passkeys; delete one first")
		return false
	}
	return true
}

func (s *Server) createPasskey(w http.ResponseWriter, r *http.Request) {
	if !s.passkeysAvailable(w) {
		return
	}
	var req struct {
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decode(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		writeError(w, http.StatusBadRequest, "passkey name must be 1-64 characters")
		return
	}
	answer, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid passkey response")
		return
	}
	ctx := r.Context()
	data, ok := s.takePasskeyData(ctx, answer.Response.CollectedClientData.Challenge)
	if !ok {
		writeError(w, http.StatusBadRequest, "the passkey request has expired, please retry")
		return
	}
	user, err := s.passkeyUser(ctx, currentUser(r).ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !passkeyRoom(w, len(user.credentials)) {
		return
	}
	// Also refuses a challenge that was given to someone else.
	credential, err := s.passkeys.CreateCredential(user, data, answer)
	if err != nil {
		s.logger.Warn("passkey refused", "user", user.ID, "error", err)
		writeError(w, http.StatusBadRequest, "invalid passkey response")
		return
	}
	record, err := json.Marshal(credential)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	key := domain.Passkey{ID: passkeyID(credential.ID), UserID: user.ID, Name: name, Credential: string(record), CreatedAt: time.Now()}
	if err := s.store.CreatePasskey(ctx, key); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(ctx, user.User, "passkey.create", "passkey", key.ID, "success", map[string]any{"name": name})
	writeJSON(w, http.StatusCreated, map[string]any{"passkey": key})
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	id := r.PathValue("id")
	if err := s.store.DeletePasskey(r.Context(), user.ID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "passkey not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), user, "passkey.delete", "passkey", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
