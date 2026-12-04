package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// LinuxDo Connect (https://connect.linux.do) third-party login: a standard
// OAuth2 authorization-code + PKCE (S256) flow. Accounts are linked by the
// immutable forum user id; first login auto-creates a passwordless local
// account (empty PasswordHash cannot pass VerifyPassword, so password login
// stays closed).
const (
	linuxdoAuthorizeURL = "https://connect.linux.do/oauth2/authorize"
	linuxdoTokenURL     = "https://connect.linux.do/oauth2/token"
	linuxdoUserURL      = "https://connect.linux.do/api/user"
	// linuxdoMinTrustLevel keeps freshly created forum accounts out; level 1
	// requires basic participation.
	linuxdoMinTrustLevel = 1
	oauthStateCookie     = "bce_oauth_state"
)

func (s *Server) linuxdoRedirectURI() string {
	return s.config.PublicURL + "/api/v1/auth/linuxdo/callback"
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// linuxdoStart sends the browser to the LinuxDo authorization page with a
// random state and PKCE verifier pinned in a short-lived HttpOnly cookie.
func (s *Server) linuxdoStart(w http.ResponseWriter, r *http.Request) {
	if !s.linuxdoConfigured() {
		writeError(w, http.StatusNotFound, "linuxdo login is not configured")
		return
	}
	state := identity.NewToken(24)
	verifier := identity.NewToken(32)
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookie, Value: state + "." + verifier, Path: "/api/v1/auth/linuxdo", HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: 300})
	q := url.Values{
		"client_id":             {s.config.LinuxDoClientID},
		"response_type":         {"code"},
		"redirect_uri":          {s.linuxdoRedirectURI()},
		"state":                 {state},
		"code_challenge":        {pkceS256(verifier)},
		"code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, linuxdoAuthorizeURL+"?"+q.Encode(), http.StatusFound)
}

// linuxdoCallback finishes the flow: state check, code exchange, profile
// fetch, then log-in-or-create. Failures land back on the login page with a
// fixed error code in oauth_error (mapped client-side via whitelist to prevent
// URL text spoofing).
func (s *Server) linuxdoCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) {
		http.Redirect(w, r, "/?oauth_error="+url.QueryEscape(code)+"#login", http.StatusFound)
	}
	if !s.linuxdoConfigured() {
		fail("not_configured")
		return
	}
	stateCookie, err := r.Cookie(oauthStateCookie)
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookie, Path: "/api/v1/auth/linuxdo", MaxAge: -1, HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode})
	if err != nil {
		fail("state_invalid")
		return
	}
	wantState, verifier, hasVerifier := strings.Cut(stateCookie.Value, ".")
	if !hasVerifier || wantState == "" || verifier == "" || subtle.ConstantTimeCompare([]byte(wantState), []byte(r.URL.Query().Get("state"))) != 1 {
		fail("state_invalid")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		fail("cancelled")
		return
	}
	token, err := s.linuxdoExchange(r.Context(), code, verifier)
	if err != nil {
		s.logger.Warn("linuxdo token exchange", "error", err)
		fail("provider_error")
		return
	}
	profile, err := s.linuxdoFetchUser(r.Context(), token)
	if err != nil {
		s.logger.Warn("linuxdo profile fetch", "error", err)
		fail("provider_error")
		return
	}
	if !profile.Active || profile.Silenced {
		fail("account_restricted")
		return
	}
	if profile.TrustLevel < linuxdoMinTrustLevel {
		fail("trust_level")
		return
	}
	user, err := s.store.UserByLinuxDoID(r.Context(), profile.ID)
	switch {
	case err == nil:
		if user.Disabled {
			fail("account_disabled")
			return
		}
		// Refresh the mirrored forum profile on every login.
		user.LinuxDoUsername = profile.Username
		user.TrustLevel = profile.TrustLevel
		user.AvatarURL = profile.avatarURL()
	case errors.Is(err, store.ErrNotFound):
		// First-time OAuth sign-in creates an account, which is registration
		// in disguise — the same switch gates it. Existing linked accounts
		// are unaffected and keep signing in above. SMTP is deliberately not
		// required here (no verification mail is involved).
		if !s.registrationEnabled(r.Context()) {
			fail("registration_disabled")
			return
		}
		username, err := s.uniqueUsername(r.Context(), profile.Username)
		if err != nil {
			s.logger.Warn("linuxdo username lookup", "error", err)
			fail("account_create_failed")
			return
		}
		now := time.Now()
		user = domain.User{ID: identity.NewID("user"), Username: username, Role: domain.RoleUser, AvatarURL: profile.avatarURL(), LinuxDoID: profile.ID, LinuxDoUsername: profile.Username, TrustLevel: profile.TrustLevel, AutoPurgeDays: domain.DefaultAutoPurgeDays, CreatedAt: now, LastActiveAt: now}
		if err := s.store.CreateUser(r.Context(), user); err != nil {
			s.logger.Warn("linuxdo account creation", "error", err)
			fail("account_create_failed")
			return
		}
		s.audit(r.Context(), user, "auth.register", "user", user.ID, "success", map[string]any{"provider": "linuxdo", "linuxdo_id": profile.ID})
	default:
		fail("account_lookup_failed")
		return
	}
	raw, session, err := s.auth.StartSession(r.Context(), user)
	if err != nil {
		fail("session_failed")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "bce_session", Value: raw, Path: "/", HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt})
	s.audit(r.Context(), user, "auth.login", "user", user.ID, "success", map[string]any{"provider": "linuxdo"})
	http.Redirect(w, r, "/", http.StatusFound)
}

type linuxdoProfile struct {
	ID             int64  `json:"id"`
	Username       string `json:"username"`
	Name           string `json:"name"`
	AvatarTemplate string `json:"avatar_template"`
	Active         bool   `json:"active"`
	TrustLevel     int    `json:"trust_level"`
	Silenced       bool   `json:"silenced"`
}

// avatarURL resolves the Discourse avatar template ({size} placeholder,
// possibly host-relative) into a validated https image URL.
func (p linuxdoProfile) avatarURL() string {
	if p.AvatarTemplate == "" {
		return ""
	}
	avatar := strings.ReplaceAll(strings.TrimSpace(p.AvatarTemplate), "{size}", "120")
	if strings.HasPrefix(avatar, "/") {
		avatar = "https://linux.do" + avatar
	}
	parsed, err := url.Parse(avatar)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return ""
	}
	return parsed.String()
}

// linuxdoExchange trades the authorization code for an access token; LinuxDo
// expects the client credentials as HTTP Basic auth.
func (s *Server) linuxdoExchange(ctx context.Context, code, verifier string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.linuxdoRedirectURI()},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linuxdoTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(s.config.LinuxDoClientID, s.config.LinuxDoClientSecret)
	resp, err := externalHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("empty access token")
	}
	return out.AccessToken, nil
}

func (s *Server) linuxdoFetchUser(ctx context.Context, token string) (linuxdoProfile, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, linuxdoUserURL, nil)
	if err != nil {
		return linuxdoProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := externalHTTP.Do(req)
	if err != nil {
		return linuxdoProfile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return linuxdoProfile{}, fmt.Errorf("user endpoint returned %d", resp.StatusCode)
	}
	var profile linuxdoProfile
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&profile); err != nil {
		return linuxdoProfile{}, err
	}
	if profile.ID == 0 {
		return linuxdoProfile{}, errors.New("profile missing user id")
	}
	return profile, nil
}

var usernameSanitizeRE = regexp.MustCompile(`[^a-zA-Z0-9_.-]`)

// uniqueUsername derives a free local username (<= 32 chars) from the forum
// handle, appending a numeric suffix on collision. Only store.ErrNotFound
// counts as available; transient DB errors bubble up instead of masking faults.
func (s *Server) uniqueUsername(ctx context.Context, base string) (string, error) {
	base = usernameSanitizeRE.ReplaceAllString(base, "")
	if len(base) > 28 {
		base = base[:28]
	}
	if len(base) < 3 {
		base = "ld-" + identity.NewToken(3)
	}
	if _, err := s.store.UserByUsername(ctx, base); errors.Is(err, store.ErrNotFound) {
		return base, nil
	} else if err != nil {
		return "", err
	}
	for i := 2; i <= 50; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if _, err := s.store.UserByUsername(ctx, candidate); errors.Is(err, store.ErrNotFound) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	prefix := base
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	return prefix + "-" + identity.NewToken(5), nil
}
