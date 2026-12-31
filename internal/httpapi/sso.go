package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// OAuth2 login: administrators connect LinuxDo or their own authorization
// service in the console. It is the standard OAuth2 authorization-code flow with PKCE (S256)
// followed by a user info request, which OpenID Connect services answer too.

const ssoPath = "/api/v1/auth/oauth"

// ssoHTTP never follows redirects: a token request carries the client secret.
var ssoHTTP = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type ssoSettings struct {
	Enabled      bool   `json:"enabled"`
	Name         string `json:"name"` // shown on the sign-in button
	ClientID     string `json:"client_id"`
	AuthorizeURL string `json:"authorize_url"`
	TokenURL     string `json:"token_url"`
	UserInfoURL  string `json:"userinfo_url"`
	Scopes       string `json:"scopes"`
	// AuthStyle is how the token request carries the client credentials:
	// "basic" (HTTP Basic) or "post" (form fields).
	AuthStyle string `json:"auth_style"`
	// The user info fields to read; dots reach into nested objects.
	IDField       string `json:"id_field"`
	UsernameField string `json:"username_field"`
	EmailField    string `json:"email_field"`
	// AutoCreate opens an account at the first sign-in. It does not depend on
	// the self-service signup switch.
	AutoCreate bool `json:"auto_create"`
	// TrustEmail uses the service's email addresses without its word that they
	// are verified; many company services never say so.
	TrustEmail bool `json:"trust_email"`

	secret string
	// path is where the login starts and, with /callback, where the service
	// sends the browser back.
	path string
}

func (s *Server) ssoSettings(ctx context.Context) (ssoSettings, error) {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		return ssoSettings{}, err
	}
	get := func(key, def string) string {
		if v := values["oauth_"+key]; v != "" {
			return v
		}
		return def
	}
	c := ssoSettings{
		Enabled:       get("enabled", "false") == "true",
		Name:          get("name", ""),
		ClientID:      get("client_id", ""),
		AuthorizeURL:  get("authorize_url", ""),
		TokenURL:      get("token_url", ""),
		UserInfoURL:   get("userinfo_url", ""),
		Scopes:        get("scopes", "openid profile email"),
		AuthStyle:     get("auth_style", "basic"),
		IDField:       get("id_field", "sub"),
		UsernameField: get("username_field", "preferred_username"),
		EmailField:    get("email_field", "email"),
		AutoCreate:    get("auto_create", "true") == "true",
		TrustEmail:    get("trust_email", "false") == "true",
		secret:        get("client_secret", ""),
		path:          ssoPath,
	}
	if v, ok := values["oauth_scopes"]; ok {
		c.Scopes = v // LinuxDo is asked for none
	}
	if values["oauth_callback_path"] == linuxdoPath && linuxdoService(c) {
		c.path = linuxdoPath
	}
	return c, nil
}

func (s *Server) ssoReady(c ssoSettings) bool {
	return c.Enabled && c.secret != "" && s.config.PublicURL != ""
}

func (s *Server) writeSSOSettings(w http.ResponseWriter, c ssoSettings) {
	redirect := ""
	if s.config.PublicURL != "" {
		redirect = s.config.PublicURL + c.path + "/callback"
	}
	writeJSON(w, http.StatusOK, struct {
		ssoSettings
		// The secret itself is never returned.
		SecretSet   bool   `json:"client_secret_set"`
		RedirectURI string `json:"redirect_uri"`
	}{c, c.secret != "", redirect})
}

func (s *Server) getSSOSettings(w http.ResponseWriter, r *http.Request) {
	c, err := s.ssoSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.writeSSOSettings(w, c)
}

// updateSSOSettings saves the fields sent and keeps the others. The secret is
// write-only: omitted or empty keeps the stored one.
func (s *Server) updateSSOSettings(w http.ResponseWriter, r *http.Request) {
	old, err := s.ssoSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req := struct {
		ssoSettings
		ClientSecret string `json:"client_secret"`
	}{ssoSettings: old}
	if !decode(w, r, &req) {
		return
	}
	c := req.ssoSettings
	c.Name = strings.Join(strings.Fields(c.Name), " ")
	c.Scopes = strings.Join(strings.Fields(c.Scopes), " ")
	for _, v := range []*string{&c.ClientID, &c.IDField, &c.UsernameField, &c.EmailField, &req.ClientSecret} {
		if *v = strings.TrimSpace(*v); len(*v) > 1024 {
			writeError(w, http.StatusBadRequest, "OAuth2 settings are too long")
			return
		}
	}
	if len(c.Scopes) > 1024 {
		writeError(w, http.StatusBadRequest, "OAuth2 settings are too long")
		return
	}
	if utf8.RuneCountInString(c.Name) > companyNameMax {
		writeError(w, http.StatusBadRequest, "login name can have at most 40 characters")
		return
	}
	for _, v := range []*string{&c.AuthorizeURL, &c.TokenURL, &c.UserInfoURL} {
		if *v = strings.TrimSpace(*v); *v == "" {
			continue
		}
		var ok bool
		if *v, ok = webURL(*v); !ok {
			writeError(w, http.StatusBadRequest, "links must be complete http:// or https:// addresses")
			return
		}
	}
	if c.AuthStyle != "basic" && c.AuthStyle != "post" {
		writeError(w, http.StatusBadRequest, "client authentication must be basic or post")
		return
	}
	if req.ClientSecret != "" {
		c.secret = req.ClientSecret
	} else if c.TokenURL == "" && old.TokenURL != "" {
		c.secret = ""
	} else if c.secret != "" && old.TokenURL != "" && !indexer.SameServiceOrigin(old.TokenURL, c.TokenURL) {
		// As with model keys: a stored secret is never sent to an address it
		// was not entered for.
		writeError(w, http.StatusBadRequest, "the token address points to another server; enter the client secret again")
		return
	}
	if c.Enabled {
		if s.config.PublicURL == "" {
			writeError(w, http.StatusBadRequest, "set BCE_PUBLIC_URL before enabling OAuth2 login")
			return
		}
		if c.Name == "" || c.ClientID == "" || c.secret == "" || c.AuthorizeURL == "" || c.TokenURL == "" || c.UserInfoURL == "" || c.IDField == "" {
			writeError(w, http.StatusBadRequest, "fill in the login name, client ID, client secret, all three addresses and the user ID field before enabling OAuth2 login")
			return
		}
	}
	values := map[string]string{
		"oauth_enabled":        strconv.FormatBool(c.Enabled),
		"oauth_name":           c.Name,
		"oauth_client_id":      c.ClientID,
		"oauth_client_secret":  c.secret,
		"oauth_authorize_url":  c.AuthorizeURL,
		"oauth_token_url":      c.TokenURL,
		"oauth_userinfo_url":   c.UserInfoURL,
		"oauth_scopes":         c.Scopes,
		"oauth_auth_style":     c.AuthStyle,
		"oauth_id_field":       c.IDField,
		"oauth_username_field": c.UsernameField,
		"oauth_email_field":    c.EmailField,
		"oauth_auto_create":    strconv.FormatBool(c.AutoCreate),
		"oauth_trust_email":    strconv.FormatBool(c.TrustEmail),
	}
	if err := s.store.SetSettings(r.Context(), values); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "system_settings.update", "system", "oauth", "success", map[string]any{
		"enabled": c.Enabled, "client_id": c.ClientID, "authorize_url": c.AuthorizeURL, "token_url": c.TokenURL,
		"userinfo_url": c.UserInfoURL, "auto_create": c.AutoCreate, "trust_email": c.TrustEmail, "secret_changed": c.secret != old.secret,
	})
	s.getSSOSettings(w, r)
}

func (s *Server) ssoStart(w http.ResponseWriter, r *http.Request) {
	c, err := s.ssoSettings(r.Context())
	if err != nil || !s.ssoReady(c) {
		oauthFail(w, r, "sso_not_configured")
		return
	}
	q := url.Values{"client_id": {c.ClientID}}
	if c.Scopes != "" {
		q.Set("scope", c.Scopes)
	}
	s.startOAuth(w, r, c.path, c.AuthorizeURL, q)
}

func (s *Server) ssoCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(code string, err error) {
		if err != nil {
			s.logger.Warn("oauth login failed", "reason", code, "error", err)
		}
		oauthFail(w, r, code)
	}
	c, err := s.ssoSettings(ctx)
	if err != nil || !s.ssoReady(c) {
		fail("sso_not_configured", err)
		return
	}
	code, verifier, failure := s.finishOAuth(w, r, c.path)
	if failure != "" {
		fail(failure, nil)
		return
	}
	token, err := s.ssoExchange(ctx, c, code, verifier)
	if err != nil {
		fail("sso_provider_error", err)
		return
	}
	info, err := ssoUserInfo(ctx, c.UserInfoURL, token)
	if err != nil {
		fail("sso_provider_error", err)
		return
	}
	if linuxdoService(c) {
		user, failure, err := s.linuxdoAccount(ctx, c, info)
		if failure == "" && user.Disabled {
			failure = "account_disabled"
		}
		if failure != "" {
			fail(failure, err)
			return
		}
		s.oauthSignIn(w, r, user, "linuxdo")
		return
	}
	subject := infoField(info, c.IDField)
	if subject == "" || len(subject) > 255 {
		fail("sso_profile_invalid", fmt.Errorf("user info has no usable %q field", c.IDField))
		return
	}
	// The host keeps IDs of a later, different service from matching.
	service, err := url.Parse(c.UserInfoURL)
	if err != nil {
		fail("sso_not_configured", err)
		return
	}
	oauthID := strings.ToLower(service.Host) + "|" + subject

	user, err := s.store.UserByOAuthID(ctx, oauthID)
	if errors.Is(err, store.ErrNotFound) {
		user, failure, err = s.ssoFirstSignIn(ctx, c, info, oauthID)
		if failure != "" {
			fail(failure, err)
			return
		}
	} else if err != nil {
		fail("account_lookup_failed", err)
		return
	}
	if user.Disabled {
		fail("account_disabled", nil)
		return
	}
	if picture := infoField(info, "picture"); strings.HasPrefix(picture, "https://") && len(picture) <= 2048 && !builtinAvatar(user.AvatarURL) {
		user.AvatarURL = picture
	}
	s.oauthSignIn(w, r, user, "oauth")
}

// ssoFirstSignIn links the account that owns the same verified email, or
// creates one. Without the service's word that the email is verified, or the
// administrator's that its addresses can be trusted, it is not used at all:
// anyone could otherwise take over an account by claiming its address.
func (s *Server) ssoFirstSignIn(ctx context.Context, c ssoSettings, info map[string]any, oauthID string) (user domain.User, failure string, err error) {
	email, _ := normalizeEmail(infoField(info, c.EmailField))
	unverified := email != "" && !c.TrustEmail && infoField(info, "email_verified") != "true"
	if unverified {
		email = ""
	}
	if email != "" {
		user, err := s.store.UserByEmail(ctx, email)
		switch {
		case err == nil && user.OAuthID == "" && !user.Disabled:
			user.OAuthID = oauthID
			if err := s.store.UpdateUser(ctx, user); err != nil {
				return user, "account_lookup_failed", err
			}
			s.audit(ctx, user, "auth.link", "user", user.ID, "success", map[string]any{"provider": "oauth"})
			return user, "", nil
		case err == nil && user.Disabled:
			return user, "account_disabled", nil
		case err == nil:
			email = "" // taken by an account linked to someone else
		case !errors.Is(err, store.ErrNotFound):
			return user, "account_lookup_failed", err
		}
	}
	if !c.AutoCreate {
		if unverified {
			return user, "sso_email_unverified", nil
		}
		return user, "sso_no_account", nil
	}
	// A name in Chinese, say, leaves nothing usable: the mailbox name is next.
	name := ""
	for _, field := range []string{c.UsernameField, c.EmailField} {
		name, _, _ = strings.Cut(infoField(info, field), "@")
		if len(usernameSanitizeRE.ReplaceAllString(name, "")) >= 3 {
			break
		}
	}
	username, err := s.uniqueUsername(ctx, name, "user-")
	if err != nil {
		return user, "account_create_failed", err
	}
	now := time.Now()
	user = domain.User{ID: identity.NewID("user"), Username: username, Role: domain.RoleUser, Email: email, OAuthID: oauthID, AutoPurgeDays: s.defaultAutoPurgeDays(ctx), CreatedAt: now, LastActiveAt: now}
	if err := s.store.CreateUser(ctx, user); err != nil {
		return user, "account_create_failed", err
	}
	s.audit(ctx, user, "auth.register", "user", user.ID, "success", map[string]any{"provider": "oauth"})
	return user, "", nil
}

func (s *Server) ssoExchange(ctx context.Context, c ssoSettings, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.config.PublicURL + c.path + "/callback"},
		"code_verifier": {verifier},
	}
	if c.AuthStyle == "post" {
		form.Set("client_id", c.ClientID)
		form.Set("client_secret", c.secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.AuthStyle != "post" {
		// RFC 6749 section 2.3.1 form-encodes both halves first.
		req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(c.secret))
	}
	out, err := ssoJSON(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	token, _ := out["access_token"].(string)
	if token == "" {
		return "", errors.New("token request: the response has no access_token")
	}
	return token, nil
}

func ssoUserInfo(ctx context.Context, address, token string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	out, err := ssoJSON(req)
	if err != nil {
		return nil, fmt.Errorf("user info request: %w", err)
	}
	return out, nil
}

// ssoJSON sends the request and reads a JSON object, keeping numeric IDs exact.
func ssoJSON(req *http.Request) (map[string]any, error) {
	req.Header.Set("Accept", "application/json")
	resp, err := ssoHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the service answered %d", resp.StatusCode)
	}
	var out map[string]any
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New("the service did not answer with a JSON object")
	}
	return out, nil
}

// infoField reads a text, number or boolean field; a dotted path that is not a
// field name itself descends into nested objects.
func infoField(info map[string]any, path string) string {
	switch v := info[path].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	head, rest, nested := strings.Cut(path, ".")
	if inner, ok := info[head].(map[string]any); ok && nested {
		return infoField(inner, rest)
	}
	return ""
}
