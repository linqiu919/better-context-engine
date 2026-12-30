package httpapi

import (
	"cmp"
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
	"strconv"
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
	linuxdoPath          = "/api/v1/auth/linuxdo"
	oauthStateCookie     = "bce_oauth_state"
)

// linuxdoSettings is the LinuxDo login as set in the console.
type linuxdoSettings struct {
	Enabled  bool   `json:"enabled"`
	ClientID string `json:"client_id"`

	secret string
}

func (s *Server) linuxdoSettings(ctx context.Context) (linuxdoSettings, error) {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		return linuxdoSettings{}, err
	}
	if _, ok := values["linuxdo_enabled"]; !ok {
		// Nothing saved yet, or importLinuxdoEnv has not run.
		c := linuxdoSettings{Enabled: true, ClientID: s.config.LinuxDoClientID, secret: s.config.LinuxDoClientSecret}
		c.Enabled = s.linuxdoReady(c)
		return c, nil
	}
	return linuxdoSettings{Enabled: values["linuxdo_enabled"] == "true", ClientID: values["linuxdo_client_id"], secret: values["linuxdo_client_secret"]}, nil
}

func (s *Server) saveLinuxdoSettings(ctx context.Context, c linuxdoSettings) error {
	return s.store.SetSettings(ctx, map[string]string{
		"linuxdo_enabled":       strconv.FormatBool(c.Enabled),
		"linuxdo_client_id":     c.ClientID,
		"linuxdo_client_secret": c.secret,
	})
}

// importLinuxdoEnv moves the credentials of the environment variables, the only
// place for them before v0.5.6, to the console once they work. From then on the
// console decides.
func (s *Server) importLinuxdoEnv(ctx context.Context) {
	values, err := s.store.GetSettings(ctx)
	if err == nil {
		if _, ok := values["linuxdo_enabled"]; ok {
			if values["linuxdo_enabled"] == "true" && values["linuxdo_client_secret"] == "" {
				s.logger.Warn("LinuxDo login is off: its client secret cannot be read (was BCE_ENCRYPTION_KEY changed?), enter it again in the console")
			}
			return
		}
		var c linuxdoSettings
		if c, err = s.linuxdoSettings(ctx); err == nil && c.Enabled {
			err = s.saveLinuxdoSettings(ctx, c)
		}
	}
	if err != nil {
		s.logger.Warn("importing the LinuxDo login settings failed", "error", err)
	}
}

func (s *Server) linuxdoReady(c linuxdoSettings) bool {
	return c.Enabled && c.ClientID != "" && c.secret != "" && s.config.PublicURL != ""
}

func (s *Server) getLinuxdoSettings(w http.ResponseWriter, r *http.Request) {
	c, err := s.linuxdoSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	redirect := ""
	if s.config.PublicURL != "" {
		redirect = s.config.PublicURL + linuxdoPath + "/callback"
	}
	writeJSON(w, http.StatusOK, struct {
		linuxdoSettings
		// The secret itself is never returned.
		SecretSet   bool   `json:"client_secret_set"`
		RedirectURI string `json:"redirect_uri"`
	}{c, c.secret != "", redirect})
}

// updateLinuxdoSettings saves the fields sent and keeps the others; an omitted
// or empty secret keeps the stored one, unless the client ID is cleared.
func (s *Server) updateLinuxdoSettings(w http.ResponseWriter, r *http.Request) {
	old, err := s.linuxdoSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req := struct {
		linuxdoSettings
		ClientSecret string `json:"client_secret"`
	}{linuxdoSettings: old}
	if !decode(w, r, &req) {
		return
	}
	c := req.linuxdoSettings
	c.ClientID = strings.TrimSpace(c.ClientID)
	c.secret = strings.TrimSpace(req.ClientSecret)
	if c.ClientID != "" {
		c.secret = cmp.Or(c.secret, old.secret)
	}
	if len(c.ClientID) > 1024 || len(c.secret) > 1024 {
		writeError(w, http.StatusBadRequest, "LinuxDo settings are too long")
		return
	}
	if c.Enabled && s.config.PublicURL == "" {
		writeError(w, http.StatusBadRequest, "set BCE_PUBLIC_URL before enabling LinuxDo login")
		return
	}
	if c.Enabled && (c.ClientID == "" || c.secret == "") {
		writeError(w, http.StatusBadRequest, "fill in the client ID and client secret before enabling LinuxDo login")
		return
	}
	if err := s.saveLinuxdoSettings(r.Context(), c); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "system_settings.update", "system", "linuxdo", "success", map[string]any{
		"enabled": c.Enabled, "client_id": c.ClientID, "secret_changed": c.secret != old.secret,
	})
	s.getLinuxdoSettings(w, r)
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// startOAuth sends the browser to an authorization page with a random state
// and PKCE verifier pinned in a short-lived HttpOnly cookie. path is both the
// route that starts this login and the scope of the cookie.
func (s *Server) startOAuth(w http.ResponseWriter, r *http.Request, path, authorizeURL string, q url.Values) {
	target, err := url.Parse(authorizeURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "invalid authorization address")
		return
	}
	state := identity.NewToken(24)
	verifier := identity.NewToken(32)
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookie, Value: state + "." + verifier, Path: path, HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: 300})
	query := target.Query()
	for k := range q {
		query.Set(k, q.Get(k))
	}
	query.Set("response_type", "code")
	query.Set("redirect_uri", s.config.PublicURL+path+"/callback")
	query.Set("state", state)
	query.Set("code_challenge", pkceS256(verifier))
	query.Set("code_challenge_method", "S256")
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// finishOAuth checks the state a provider sent back and returns the
// authorization code with its verifier, or the error code to show.
func (s *Server) finishOAuth(w http.ResponseWriter, r *http.Request, path string) (code, verifier, failure string) {
	stateCookie, err := r.Cookie(oauthStateCookie)
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookie, Path: path, MaxAge: -1, HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode})
	if err != nil {
		return "", "", "state_invalid"
	}
	wantState, verifier, hasVerifier := strings.Cut(stateCookie.Value, ".")
	if !hasVerifier || wantState == "" || verifier == "" || subtle.ConstantTimeCompare([]byte(wantState), []byte(r.URL.Query().Get("state"))) != 1 {
		return "", "", "state_invalid"
	}
	if code = r.URL.Query().Get("code"); code == "" {
		return "", "", "cancelled"
	}
	return code, verifier, ""
}

// oauthFail lands on the login page with a fixed error code in oauth_error
// (mapped client-side via whitelist to prevent URL text spoofing).
func oauthFail(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?oauth_error="+url.QueryEscape(code)+"#login", http.StatusFound)
}

// oauthSignIn starts the session of a user a provider vouched for and opens
// the console.
func (s *Server) oauthSignIn(w http.ResponseWriter, r *http.Request, user domain.User, provider string) {
	raw, session, err := s.auth.StartSession(r.Context(), user)
	if err != nil {
		oauthFail(w, r, "session_failed")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "bce_session", Value: raw, Path: "/", HttpOnly: true, Secure: s.config.CookieSecure, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt})
	s.audit(r.Context(), user, "auth.login", "user", user.ID, "success", map[string]any{"provider": provider})
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) linuxdoStart(w http.ResponseWriter, r *http.Request) {
	c, err := s.linuxdoSettings(r.Context())
	if err != nil {
		s.logger.Warn("linuxdo settings lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to read the LinuxDo settings, please retry")
		return
	}
	if !s.linuxdoReady(c) {
		writeError(w, http.StatusNotFound, "linuxdo login is not configured")
		return
	}
	s.startOAuth(w, r, linuxdoPath, linuxdoAuthorizeURL, url.Values{"client_id": {c.ClientID}})
}

// linuxdoCallback finishes the flow: state check, code exchange, profile
// fetch, then log-in-or-create.
func (s *Server) linuxdoCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) { oauthFail(w, r, code) }
	c, err := s.linuxdoSettings(r.Context())
	if err != nil {
		s.logger.Warn("linuxdo settings lookup failed", "error", err)
		fail("account_lookup_failed")
		return
	}
	if !s.linuxdoReady(c) {
		fail("not_configured")
		return
	}
	code, verifier, failure := s.finishOAuth(w, r, linuxdoPath)
	if failure != "" {
		fail(failure)
		return
	}
	token, err := s.linuxdoExchange(r.Context(), c, code, verifier)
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
		username, err := s.uniqueUsername(r.Context(), profile.Username, "ld-")
		if err != nil {
			s.logger.Warn("linuxdo username lookup", "error", err)
			fail("account_create_failed")
			return
		}
		now := time.Now()
		user = domain.User{ID: identity.NewID("user"), Username: username, Role: domain.RoleUser, AvatarURL: profile.avatarURL(), LinuxDoID: profile.ID, LinuxDoUsername: profile.Username, TrustLevel: profile.TrustLevel, AutoPurgeDays: s.defaultAutoPurgeDays(r.Context()), CreatedAt: now, LastActiveAt: now}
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
	s.oauthSignIn(w, r, user, "linuxdo")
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
func (s *Server) linuxdoExchange(ctx context.Context, c linuxdoSettings, code, verifier string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.config.PublicURL + linuxdoPath + "/callback"},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linuxdoTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.ClientID, c.secret)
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

// uniqueUsername derives a free local username (<= 32 chars) from the name a
// provider gave, appending a numeric suffix on collision; a name with too few
// usable characters becomes prefix plus random ones. Only store.ErrNotFound
// counts as available; transient DB errors bubble up instead of masking faults.
func (s *Server) uniqueUsername(ctx context.Context, base, prefix string) (string, error) {
	base = usernameSanitizeRE.ReplaceAllString(base, "")
	if len(base) > 28 {
		base = base[:28]
	}
	if len(base) < 3 {
		base = prefix + identity.NewToken(3)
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
	if len(base) > 24 {
		base = base[:24]
	}
	return base + "-" + identity.NewToken(5), nil
}
