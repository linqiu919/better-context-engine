package httpapi

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// maxBranchDeletesPerMinute bounds agent deletions per user; each one
// measures the user's storage twice under a server-wide lock.
const maxBranchDeletesPerMinute = 10

// protectedBranches are long-lived by convention. The first five are also the
// console's trunk list (ui/src/lib/idleBranches.ts).
var protectedBranches = []string{
	"main", "master", "develop", "dev", "trunk",
	"test", "testing", "qa", "uat", "staging", "pre", "preprod",
	"prod", "production", "release", "releases",
}

// protectedBranch reports whether agents must leave a branch alone: a
// long-lived one, a release line such as release/1.2 or release-1.2, or a row
// that names no branch (archived without one, or a detached HEAD, which every
// detached checkout of the project shares).
func protectedBranch(branch string) bool {
	b := strings.ToLower(branch)
	return b == "" || b == "head" || slices.Contains(protectedBranches, b) ||
		strings.HasPrefix(b, "release/") || strings.HasPrefix(b, "release-") || strings.HasPrefix(b, "releases/")
}

var (
	errLastBranch       = errors.New("this is the project's only branch; it can only be deleted in the console")
	errProtectedByOwner = errors.New("the user protected this project branch from deletion by agents; ask them to turn protection off on the My projects page of the console first")
)

// deleteBranchIndex lets an agent drop the index of a finished branch from the
// caller's own MCP projects. Local code and Git branches are not involved.
func (s *Server) deleteBranchIndex(w http.ResponseWriter, r *http.Request) {
	if restrictedGrant(r) != nil {
		writeErrorCode(w, http.StatusForbidden, errTokenScope, "restricted API tokens cannot delete MCP project branches; use the personal token")
		return
	}
	var req struct {
		Name   string `json:"name"`
		Branch string `json:"branch"`
	}
	if !decode(w, r, &req) {
		return
	}
	name, branch := indexer.ClipName(req.Name), indexer.ClipName(req.Branch)
	if name == "" || branch == "" {
		writeError(w, http.StatusBadRequest, "name and branch are required")
		return
	}
	if protectedBranch(branch) {
		writeErrorCode(w, http.StatusForbidden, errBranchProtected, "branch "+branch+" is protected; it can only be deleted in the console")
		return
	}
	if !s.enforceRPM(w, r, "branch_delete", maxBranchDeletesPerMinute, "branch deletion") {
		return
	}
	ctx, user := r.Context(), currentUser(r)
	branches := []string{}
	err := s.removeBCEProject(ctx, user, user.ID, name, branch, func() error {
		refs, err := s.store.BCEProjectRefs(ctx, user.ID)
		if err != nil {
			return err
		}
		protected := false
		for _, ref := range refs {
			if ref.Name == name {
				branches = append(branches, ref.Branch)
				protected = protected || ref.Branch == branch && ref.Protected
			}
		}
		if !slices.Contains(branches, branch) {
			return store.ErrNotFound
		}
		if protected {
			return errProtectedByOwner
		}
		if len(branches) == 1 {
			return errLastBranch
		}
		return nil
	}, map[string]any{"source": "agent"})
	switch {
	case errors.Is(err, errLastBranch), errors.Is(err, errProtectedByOwner):
		writeErrorCode(w, http.StatusForbidden, errBranchProtected, err.Error())
	case errors.Is(err, store.ErrNotFound):
		// The project's branches let the agent correct a misspelled one.
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no index for " + domain.BCEProjectLabel(name, branch), "code": errNotFound, "branches": branches})
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name, "branch": branch})
	}
}
