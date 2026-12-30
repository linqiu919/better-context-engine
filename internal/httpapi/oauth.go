package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// LinuxDo Connect (https://connect.linux.do) is one of the services the OAuth2
// login in the console can use. Its accounts are linked by the immutable forum
// user id in users.linuxdo_id, and only accounts with some standing in the
// forum get in.
const (
	linuxdoHost         = "connect.linux.do"
	linuxdoAuthorizeURL = "https://" + linuxdoHost + "/oauth2/authorize"
	linuxdoTokenURL     = "https://" + linuxdoHost + "/oauth2/token"
	linuxdoUserURL      = "https://" + linuxdoHost + "/api/user"
	// linuxdoMinTrustLevel keeps freshly created forum accounts out; level 1
	// requires basic participation.
	linuxdoMinTrustLevel = 1
	linuxdoPath          = "/api/v1/auth/linuxdo"
	oauthStateCookie     = "bce_oauth_state"
)

func linuxdoService(c ssoSettings) bool {
	u, err := url.Parse(c.UserInfoURL)
	return err == nil && strings.EqualFold(u.Hostname(), linuxdoHost)
}

// importLinuxdoEnv fills the OAuth2 login with the LinuxDo credentials of the
// environment variables, the only place for them before v0.5.6. It does so
// once; from then on the console decides.
func (s *Server) importLinuxdoEnv(ctx context.Context) {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		s.logger.Warn("reading the OAuth2 login settings failed", "error", err)
		return
	}
	if values["oauth_enabled"] == "true" && values["oauth_client_secret"] == "" {
		s.logger.Warn("OAuth2 login is off: its client secret cannot be read (was BCE_ENCRYPTION_KEY changed?), enter it again in the console")
	}
	if _, done := values["oauth_callback_path"]; done || s.config.LinuxDoClientID == "" || s.config.LinuxDoClientSecret == "" || s.config.PublicURL == "" {
		return
	}
	if values["oauth_client_id"] != "" {
		if !linuxdoService(ssoSettings{UserInfoURL: values["oauth_userinfo_url"]}) {
			s.logger.Warn("LINUXDO_CLIENT_ID is ignored: the OAuth2 login in the console already uses another service")
		}
		return
	}
	if err := s.store.SetSettings(ctx, map[string]string{
		"oauth_enabled":        "true",
		"oauth_name":           "LinuxDo",
		"oauth_client_id":      s.config.LinuxDoClientID,
		"oauth_client_secret":  s.config.LinuxDoClientSecret,
		"oauth_authorize_url":  linuxdoAuthorizeURL,
		"oauth_token_url":      linuxdoTokenURL,
		"oauth_userinfo_url":   linuxdoUserURL,
		"oauth_scopes":         "",
		"oauth_auth_style":     "basic",
		"oauth_id_field":       "id",
		"oauth_username_field": "username",
		"oauth_email_field":    "email",
		"oauth_auto_create":    "true",
		// The address these deployments registered with LinuxDo.
		"oauth_callback_path": linuxdoPath,
	}); err != nil {
		s.logger.Warn("importing the LinuxDo login settings failed", "error", err)
	}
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

// linuxdoAccount finds the account of a LinuxDo user, or creates one. failure
// is the error code to show.
func (s *Server) linuxdoAccount(ctx context.Context, c ssoSettings, info map[string]any) (user domain.User, failure string, err error) {
	var profile linuxdoProfile
	raw, err := json.Marshal(info)
	if err == nil {
		err = json.Unmarshal(raw, &profile)
	}
	if err == nil && profile.ID == 0 {
		err = errors.New("profile missing user id")
	}
	if err != nil {
		return user, "sso_profile_invalid", err
	}
	if !profile.Active || profile.Silenced {
		return user, "account_restricted", nil
	}
	if profile.TrustLevel < linuxdoMinTrustLevel {
		return user, "trust_level", nil
	}
	user, err = s.store.UserByLinuxDoID(ctx, profile.ID)
	if err == nil {
		// Refresh the mirrored forum profile on every login.
		user.LinuxDoUsername = profile.Username
		user.TrustLevel = profile.TrustLevel
		user.AvatarURL = profile.avatarURL()
		return user, "", nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return user, "account_lookup_failed", err
	}
	if !c.AutoCreate {
		return user, "sso_no_account", nil
	}
	// LinuxDo is open to everyone, so a first sign-in is registration in
	// disguise and the same switch gates it. SMTP is deliberately not required
	// (no verification mail is involved).
	if !s.registrationEnabled(ctx) {
		return user, "registration_disabled", nil
	}
	username, err := s.uniqueUsername(ctx, profile.Username, "ld-")
	if err != nil {
		return user, "account_create_failed", err
	}
	now := time.Now()
	user = domain.User{ID: identity.NewID("user"), Username: username, Role: domain.RoleUser, AvatarURL: profile.avatarURL(), LinuxDoID: profile.ID, LinuxDoUsername: profile.Username, TrustLevel: profile.TrustLevel, AutoPurgeDays: s.defaultAutoPurgeDays(ctx), CreatedAt: now, LastActiveAt: now}
	if err := s.store.CreateUser(ctx, user); err != nil {
		return user, "account_create_failed", err
	}
	s.audit(ctx, user, "auth.register", "user", user.ID, "success", map[string]any{"provider": "linuxdo", "linuxdo_id": profile.ID})
	return user, "", nil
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
