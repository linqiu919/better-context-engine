package httpapi

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// apiTokenPrefix marks restricted API tokens. It must not start with "bce_":
// personal tokens are "bce_" + base64url, whose alphabet includes "k" and
// "_", so a "bce_k_" prefix would misroute about one personal token in 4096.
const apiTokenPrefix = "bcek_"

const (
	maxAPITokens        = 20
	apiTokenTouchPeriod = 5 * time.Minute
	// maxConfigWriteDays bounds tokens that may change the configuration.
	maxConfigWriteDays = 30
)

const grantKey contextKey = "token_grant"

// tokenGrant is attached to requests authenticated by a restricted API
// token; personal-token requests carry none.
type tokenGrant struct {
	tokenID    string
	name       string
	scopes     []string
	projectIDs []string
}

// allows reports whether the grant covers the managed project; an empty
// project list grants every managed project of the owner.
func (g *tokenGrant) allows(projectID string) bool {
	return len(g.projectIDs) == 0 || slices.Contains(g.projectIDs, projectID)
}

// restrictedGrant returns the restricted-token grant of the request, or nil
// for personal-token and console requests.
func restrictedGrant(r *http.Request) *tokenGrant {
	g, _ := r.Context().Value(grantKey).(*tokenGrant)
	return g
}

// bceRoute authenticates a token-protected BCE endpoint. Every route declares
// the scope it needs, so a new endpoint cannot be registered without one.
// Personal "bce_" tokens hold search and ingest; restricted "bcek_" tokens must be
// unrevoked, unexpired, owned by an enabled user or a team and carry the scope,
// and a {id} path value must be one of their projects. Unknown tokens get 401.
// The config scopes additionally need an owner who is an administrator now.
func (s *Server) bceRoute(scope string, handler http.HandlerFunc) http.Handler {
	if !slices.Contains(tokenScopes, scope) {
		panic("bceRoute: unknown scope " + scope)
	}
	config := isConfigScope(scope)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" {
			writeErrorCode(w, http.StatusUnauthorized, errInvalidToken, "invalid BCE token")
			return
		}
		ctx := r.Context()
		var user domain.User
		if strings.HasPrefix(got, apiTokenPrefix) {
			tok, err := s.store.APITokenByHash(ctx, hashToken(got))
			if err != nil || tok.RevokedAt != nil || (tok.ExpiresAt != nil && time.Now().After(*tok.ExpiresAt)) {
				writeErrorCode(w, http.StatusUnauthorized, errInvalidToken, "invalid BCE token")
				return
			}
			if tok.TeamID != "" {
				user, err = s.teamTokenUser(ctx, tok)
			} else {
				user, err = s.store.UserByID(ctx, tok.OwnerID)
			}
			if err != nil || user.Disabled {
				writeErrorCode(w, http.StatusUnauthorized, errInvalidToken, "invalid BCE token")
				return
			}
			grant := &tokenGrant{tokenID: tok.ID, name: tok.Name, scopes: tok.Scopes, projectIDs: tok.ProjectIDs}
			if !tok.HasScope(scope) {
				writeErrorCode(w, http.StatusForbidden, errTokenScope, "API token lacks the "+scope+" scope")
				return
			}
			if id := r.PathValue("id"); id != "" && !grant.allows(id) {
				writeErrorCode(w, http.StatusForbidden, errTokenScope, "API token is not granted this project")
				return
			}
			s.touchAPIToken(tok.ID)
			ctx = context.WithValue(ctx, grantKey, grant)
		} else {
			var err error
			user, err = s.store.UserByBCETokenHash(ctx, hashToken(got))
			if err != nil || user.Disabled {
				writeErrorCode(w, http.StatusUnauthorized, errInvalidToken, "invalid BCE token")
				return
			}
			if config {
				writeErrorCode(w, http.StatusForbidden, errTokenScope, "personal tokens cannot manage the configuration; create an access token for that in the console")
				return
			}
		}
		if config && user.Role != domain.RoleAdmin {
			writeErrorCode(w, http.StatusForbidden, errTokenScope, "administrator access required")
			return
		}
		s.noteClient(w, r, user.ID)
		handler(w, r.WithContext(context.WithValue(indexer.WithMetricUser(ctx, user.ID), userKey, user)))
	})
}

// teamTokenUser is who a request with a team's token acts as: the team itself,
// so storage and daily limits count toward it. It does not depend on the person
// who created the token.
func (s *Server) teamTokenUser(ctx context.Context, tok domain.APIToken) (domain.User, error) {
	t, err := s.store.TeamByID(ctx, tok.TeamID, "")
	if err != nil {
		return domain.User{}, err
	}
	return domain.User{ID: t.ID, Username: t.Name + " · " + tok.Name, Role: domain.RoleUser, QuotaStorageMB: s.teamStorageMB(ctx, t)}, nil
}

// touchAPIToken records a token's last use at most once per
// apiTokenTouchPeriod, off the request path.
func (s *Server) touchAPIToken(id string) {
	now := time.Now()
	if last, ok := s.tokenTouched.Load(id); ok && now.Sub(last.(time.Time)) < apiTokenTouchPeriod {
		return
	}
	s.tokenTouched.Store(id, now)
	if s.stopCtx.Err() != nil {
		return
	}
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ctx, cancel := context.WithTimeout(s.stopCtx, 5*time.Second)
		defer cancel()
		_ = s.store.TouchAPIToken(ctx, id, now)
	}()
}

var tokenScopes = []string{domain.ScopeSearch, domain.ScopeIngest, domain.ScopeConfigRead, domain.ScopeConfigWrite}

func isConfigScope(scope string) bool {
	return scope == domain.ScopeConfigRead || scope == domain.ScopeConfigWrite
}

func (s *Server) myAPITokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.ListAPITokens(r.Context(), currentUser(r).ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"tokens": tokens})
}

func (s *Server) teamAPITokens(w http.ResponseWriter, r *http.Request) {
	t, ok := s.team(w, r, teamManagers, false)
	if !ok {
		return
	}
	tokens, err := s.store.ListAPITokens(r.Context(), t.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	names, err := s.usernames(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	type view struct {
		domain.APIToken
		Creator string `json:"creator"`
	}
	out := make([]view, len(tokens))
	for i, tok := range tokens {
		out[i] = view{tok, names[tok.OwnerID]}
	}
	writeJSON(w, 200, map[string]any{"tokens": out})
}

func (s *Server) createTeamAPIToken(w http.ResponseWriter, r *http.Request) {
	if t, ok := s.team(w, r, teamManagers, false); ok {
		s.mintAPIToken(w, r, t.ID)
	}
}

func (s *Server) createAPIToken(w http.ResponseWriter, r *http.Request) {
	s.mintAPIToken(w, r, "")
}

// mintAPIToken creates a token for the caller, or for a team they manage.
func (s *Server) mintAPIToken(w http.ResponseWriter, r *http.Request, teamID string) {
	var req struct {
		Name        string   `json:"name"`
		Scopes      []string `json:"scopes"`
		ProjectIDs  []string `json:"project_ids"`
		ExpiresDays int      `json:"expires_days"`
	}
	if !decode(w, r, &req) {
		return
	}
	user := currentUser(r)
	ctx := r.Context()
	holder := cmp.Or(teamID, user.ID)
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		writeError(w, http.StatusBadRequest, "token name must be 1-64 characters")
		return
	}
	scopes := []string{}
	for _, sc := range req.Scopes {
		if !slices.Contains(tokenScopes, sc) {
			writeError(w, http.StatusBadRequest, "unknown token scope")
			return
		}
		if isConfigScope(sc) && teamID != "" {
			writeError(w, http.StatusBadRequest, "a team's tokens cannot manage the configuration")
			return
		}
		if isConfigScope(sc) && user.Role != domain.RoleAdmin {
			writeError(w, http.StatusForbidden, "only administrators can create tokens that manage the configuration")
			return
		}
		if !slices.Contains(scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	if len(scopes) == 0 {
		writeError(w, http.StatusBadRequest, "select at least one token scope")
		return
	}
	canWriteConfig := slices.Contains(scopes, domain.ScopeConfigWrite)
	if canWriteConfig && !slices.Contains(scopes, domain.ScopeConfigRead) {
		scopes = append(scopes, domain.ScopeConfigRead)
	}
	if !slices.Contains([]int{0, 30, 90, 365}, req.ExpiresDays) {
		writeError(w, http.StatusBadRequest, "invalid token lifetime")
		return
	}
	if canWriteConfig && (req.ExpiresDays == 0 || req.ExpiresDays > maxConfigWriteDays) {
		writeError(w, http.StatusBadRequest, "tokens that can change the configuration must expire within 30 days")
		return
	}
	projects := []string{}
	for _, id := range req.ProjectIDs {
		if slices.Contains(projects, id) {
			continue
		}
		if _, err := s.store.ManagedProjectByID(ctx, holder, id); err != nil {
			writeError(w, http.StatusBadRequest, "unknown managed project")
			return
		}
		projects = append(projects, id)
	}
	existing, err := s.store.ListAPITokens(ctx, holder)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// Expired tokens stay listed (so they can be revoked) but no longer count.
	active := 0
	for _, t := range existing {
		if t.ExpiresAt == nil || time.Now().Before(*t.ExpiresAt) {
			active++
		}
	}
	if active >= maxAPITokens {
		writeError(w, http.StatusConflict, "too many API tokens; revoke one first")
		return
	}
	plain := apiTokenPrefix + identity.NewToken(24)
	tok := domain.APIToken{
		ID: identity.NewID("tok"), OwnerID: user.ID, TeamID: teamID, Name: name,
		TokenPrefix: plain[:len(apiTokenPrefix)+6], TokenHash: hashToken(plain),
		Scopes: scopes, ProjectIDs: projects, CreatedAt: time.Now(),
	}
	if req.ExpiresDays > 0 {
		at := tok.CreatedAt.AddDate(0, 0, req.ExpiresDays)
		tok.ExpiresAt = &at
	}
	if err := s.store.CreateAPIToken(ctx, tok); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.auditIn(ctx, teamID, user, "api_token.create", "api_token", tok.ID, "success", map[string]any{"name": name, "scopes": scopes, "projects": len(projects)})
	writeJSON(w, http.StatusCreated, map[string]any{"token": plain, "api_token": tok})
}

func (s *Server) revokeTeamAPIToken(w http.ResponseWriter, r *http.Request) {
	if t, ok := s.team(w, r, teamManagers, false); ok {
		s.dropAPIToken(w, r, t.ID, r.PathValue("token"))
	}
}

func (s *Server) revokeAPIToken(w http.ResponseWriter, r *http.Request) {
	s.dropAPIToken(w, r, "", r.PathValue("id"))
}

func (s *Server) dropAPIToken(w http.ResponseWriter, r *http.Request, teamID, id string) {
	user := currentUser(r)
	if err := s.store.RevokeAPIToken(r.Context(), cmp.Or(teamID, user.ID), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "API token not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	s.tokenTouched.Delete(id)
	s.auditIn(r.Context(), teamID, user, "api_token.revoke", "api_token", id, "success", nil)
	writeJSON(w, 200, map[string]any{"ok": true})
}
