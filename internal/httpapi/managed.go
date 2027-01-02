package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Managed projects: indexes pushed by the owner's CI (bce-agent --once or
// any client of /blobs/missing + /batch-upload) and switched atomically by
// POST /projects/{id}/publish. Retrieval reads the published snapshot through
// the same pipeline as MCP checkpoints; the server never fetches code itself.

// ciProjectsEnabled resolves the admin switch that allows creating CI
// (managed) projects. It is off until an administrator turns it on, and a
// settings lookup error fails closed. Existing projects keep publishing and
// serving retrieval either way; only creation is gated.
func (s *Server) ciProjectsEnabled(ctx context.Context) bool {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		s.logger.Warn("ci projects switch lookup failed, failing closed", "error", err)
		return false
	}
	v, err := strconv.ParseBool(values["ci_projects_enabled"])
	return err == nil && v
}

// managedProjectParam validates the optional managed-project selector of a
// retrieval or enhancer request. project_id and its alias repository_id must
// agree, cannot be mixed with workspace fields (conflicting), and restricted
// API tokens must use it: they never reach a personal MCP workspace.
func managedProjectParam(w http.ResponseWriter, r *http.Request, projectID, alias string, conflicting bool) (string, bool) {
	if projectID == "" {
		projectID = alias
	} else if alias != "" && alias != projectID {
		writeError(w, http.StatusBadRequest, "project_id and repository_id disagree")
		return "", false
	}
	if projectID != "" && conflicting {
		writeError(w, http.StatusBadRequest, "project_id cannot be combined with blobs, project_name or git")
		return "", false
	}
	if projectID == "" && restrictedGrant(r) != nil {
		writeErrorCode(w, http.StatusForbidden, errTokenScope, "API tokens can only query managed projects; pass project_id")
		return "", false
	}
	return projectID, true
}

// withIdent merges the identity fields of the searched target into a body.
func withIdent(ident, body map[string]any) map[string]any {
	for k, v := range ident {
		body[k] = v
	}
	return body
}

// maxPublishPerMinute caps POST /projects/{id}/publish per user; CI publishes
// once per push, so this only stops runaway loops.
const maxPublishPerMinute = 10

// missingBlobs returns the names (in request order) not stored on the server.
func (s *Server) missingBlobs(ctx context.Context, names []string) ([]string, error) {
	existing, err := s.store.ExistingBlobNames(ctx, names)
	if err != nil {
		return nil, err
	}
	missing := []string{}
	for _, name := range names {
		if !existing[name] {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

// unpublishable returns the names (in request order) the caller cannot publish:
// not stored, or stored but neither held nor sent lately by the caller. Which
// files others have is not told.
func (s *Server) unpublishable(r *http.Request, names []string) ([]string, error) {
	// ExistingBlobNames also refreshes created_at on old blobs: the write
	// barrier that keeps orphan GC from sweeping them before the snapshot
	// references them.
	existing, err := s.store.ExistingBlobNames(r.Context(), names)
	if err != nil {
		return nil, err
	}
	held, err := s.heldBlobNames(r, names)
	if err != nil {
		return nil, err
	}
	s.addRecentUploads(r.Context(), currentUser(r).ID, names, held)
	missing := []string{}
	for _, name := range names {
		if !existing[name] || !held[name] {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

func writeMissingBlobs(w http.ResponseWriter, missing []string) {
	writeJSON(w, http.StatusConflict, map[string]any{"error": "upload the missing blobs, then publish again", "code": errMissingBlobs, "missing": missing})
}

// managedSnapshot resolves a managed project the caller and the token reach and
// its published snapshot, writing the error response itself on failure.
func (s *Server) managedSnapshot(w http.ResponseWriter, r *http.Request, projectID string) (domain.ManagedProject, domain.Snapshot, bool) {
	if g := restrictedGrant(r); g != nil && !g.allows(projectID) {
		writeErrorCode(w, http.StatusForbidden, errTokenScope, "API token is not granted this project")
		return domain.ManagedProject{}, domain.Snapshot{}, false
	}
	project, ok := s.managedProject(w, r, projectID, false)
	if !ok {
		return project, domain.Snapshot{}, false
	}
	if project.SnapshotID == "" {
		writeErrorCode(w, http.StatusConflict, errProjectNotReady, "project has not been published yet")
		return project, domain.Snapshot{}, false
	}
	snapshot, err := s.store.SnapshotByID(r.Context(), project.SnapshotID)
	if err != nil {
		writeError(w, 500, err.Error())
		return project, snapshot, false
	}
	return project, snapshot, true
}

// publishManagedProject atomically points a managed project at the full blob
// set the client just made sure is stored. Missing blobs fail the publish
// with 409 missing_blobs (and the list) so the client uploads them and
// retries; until then retrieval keeps serving the previous snapshot.
func (s *Server) publishManagedProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Commit    string   `json:"commit"`
		BlobNames []string `json:"blob_names"`
	}
	if !decode(w, r, &req) {
		return
	}
	user := currentUser(r)
	ctx := r.Context()
	id := r.PathValue("id")
	commit := strings.TrimSpace(req.Commit)
	if len(commit) > 64 {
		writeError(w, http.StatusBadRequest, "commit is too long")
		return
	}
	if len(req.BlobNames) == 0 {
		writeError(w, http.StatusBadRequest, "blob_names is empty")
		return
	}
	if len(req.BlobNames) > maxMissingProbe {
		writeError(w, http.StatusRequestEntityTooLarge, "too many blob names in one publish")
		return
	}
	project, ok := s.managedProject(w, r, id, true)
	if !ok {
		return
	}
	if project.Git != nil {
		writeError(w, http.StatusConflict, "remote Git projects cannot be published via push")
		return
	}
	// Each publish writes up to maxMissingProbe snapshot_blobs rows, so a
	// looping job or leaked ingest token is capped per user.
	if user.Role != domain.RoleAdmin && !s.allowRPM(ctx, user.ID, "publish", maxPublishPerMinute) {
		setRetryAfter(w, s.rpmRetryAfter(time.Now()))
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("rate limit exceeded: at most %d publish requests per minute, please retry later", maxPublishPerMinute))
		return
	}
	missing, err := s.unpublishable(r, req.BlobNames)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if len(missing) > 0 {
		writeMissingBlobs(w, missing)
		return
	}
	snapID, err := s.indexer.PublishSnapshot(ctx, req.BlobNames)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	prev, project, err := s.store.PublishManagedProject(ctx, project.OwnerID, id, snapID, commit)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	rollback := func() {
		if prev.SnapshotID == snapID {
			return
		}
		// Detached: a client disconnect must not leave the pointer on a
		// snapshot that lost blobs.
		if rerr := s.store.RestoreManagedProject(context.WithoutCancel(ctx), project.OwnerID, id, snapID, prev.SnapshotID, prev.Commit, prev.PublishedAt); rerr != nil {
			s.logger.Warn("managed publish rollback failed", "user", user.Username, "project", id, "error", rerr)
		}
	}
	// A project deletion purging overlapping content can run between the
	// check above and the snapshot commit (fresh blobs are not refreshed by
	// the barrier, and snapshot_blobs has no FK to blobs). Re-verify now that
	// the snapshot is referenced: recreate a swept snapshot row, and if any
	// blobs were swept roll the project pointer back to the previous snapshot
	// before returning 409 so retrieval keeps serving an intact version.
	if exists, err := s.store.SnapshotExists(ctx, snapID); err != nil {
		rollback()
		writeError(w, 500, err.Error())
		return
	} else if !exists {
		if _, err := s.indexer.PublishSnapshot(ctx, req.BlobNames); err != nil {
			rollback()
			writeError(w, 500, err.Error())
			return
		}
	}
	if missing, err = s.missingBlobs(ctx, req.BlobNames); err != nil {
		rollback()
		writeError(w, 500, err.Error())
		return
	}
	if len(missing) > 0 {
		rollback()
		s.logger.Warn("managed publish lost blobs to a concurrent purge", "user", user.Username, "project", id, "missing", len(missing))
		writeMissingBlobs(w, missing)
		return
	}
	// Uploads are checked against whoever sends them, which for a team's project
	// is not where the storage goes.
	if project.TeamID != "" {
		over, limit, err := s.overStorage(ctx, project)
		if err != nil {
			rollback()
			writeError(w, 500, err.Error())
			return
		}
		if over {
			rollback()
			writeErrorCode(w, http.StatusRequestEntityTooLarge, errStorageLimit, fmt.Sprintf("the team's storage limit is exceeded (%d MB); delete projects or ask an administrator to raise the limit", limit))
			return
		}
	}
	s.indexer.EnsureEmbeddingsAsync(project.Name, req.BlobNames)
	s.dropStorageCache(ctx, project.Holder())
	s.events.Publish("project.published", map[string]any{"user_id": user.ID, "project_id": id, "snapshot_id": snapID})
	s.auditIn(ctx, project.TeamID, user, "managed_project.publish", "managed_project", id, "success", map[string]any{"name": domain.BCEProjectLabel(project.Name, project.Branch), "commit": commit, "files": len(req.BlobNames)})
	writeJSON(w, 200, map[string]any{"project_id": id, "snapshot_id": snapID, "commit": project.Commit, "published_at": project.PublishedAt})
}

// myManagedProjects lists the caller's own cloud projects, or with ?team= those
// of a team they are in.
func (s *Server) myManagedProjects(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	holder, manage := user.ID, true
	if id := r.URL.Query().Get("team"); id != "" {
		t, ok := s.teamByID(w, r, id, teamAnyone, false)
		if !ok {
			return
		}
		holder, manage = t.ID, t.Role != domain.TeamMember
	}
	projects, err := s.indexer.ListManagedProjects(r.Context(), holder)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"projects":       projects,
		"can_manage":     manage,
		"create_enabled": s.ciProjectsEnabled(r.Context()),
		"git_policy":     s.gitPolicyView(user),
	})
}

func (s *Server) adminManagedProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.indexer.ListAllManagedProjects(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// A team's project shows the team instead of whoever created it.
	teams, err := s.store.ListTeams(r.Context(), "", true)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	for _, t := range teams {
		for i := range projects {
			if projects[i].TeamID == t.ID {
				projects[i].OwnerUsername = t.Name
			}
		}
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

func (s *Server) createManagedProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string           `json:"name"`
		Branch string           `json:"branch"`
		Git    *gitProjectInput `json:"git"`
		// TeamID creates the project in a team the caller manages.
		TeamID string `json:"team_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !s.ciProjectsEnabled(r.Context()) {
		writeErrorCode(w, http.StatusForbidden, errCIProjectsDisabled, "CI projects are not enabled by the administrator")
		return
	}
	name, branch := strings.TrimSpace(req.Name), strings.TrimSpace(req.Branch)
	if branch == "" {
		branch = "main"
	}
	if name == "" || utf8.RuneCountInString(name) > 128 || utf8.RuneCountInString(branch) > 128 {
		writeError(w, http.StatusBadRequest, "project name and branch must be 1-128 characters")
		return
	}
	if req.TeamID != "" {
		if _, ok := s.teamByID(w, r, req.TeamID, teamManagers, false); !ok {
			return
		}
	}
	if req.Git != nil {
		s.createManagedGitProject(w, r, req.TeamID, name, branch, *req.Git)
		return
	}
	user := currentUser(r)
	now := time.Now()
	project := domain.ManagedProject{
		BCEProject: domain.BCEProject{Name: name, Branch: branch, OwnerID: user.ID, OwnerUsername: user.Username, UpdatedAt: now},
		ID:         identity.NewID("mp"), TeamID: req.TeamID, Kind: "managed", CreatedAt: now,
	}
	if err := s.store.CreateManagedProject(r.Context(), project); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, s.takenText(r.Context(), project, "a managed project with this name and branch already exists"))
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	s.auditIn(r.Context(), project.TeamID, user, "managed_project.create", "managed_project", project.ID, "success", map[string]any{"name": domain.BCEProjectLabel(name, branch)})
	writeJSON(w, http.StatusCreated, project)
}

func (s *Server) managedProjectFiles(w http.ResponseWriter, r *http.Request) {
	project, ok := s.managedProject(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	if project.SnapshotID == "" {
		writeErrorCode(w, http.StatusConflict, errProjectNotReady, "project has not been published yet")
		return
	}
	s.serveSnapshotFiles(w, r, project.SnapshotID)
}

// deleteManagedProject mirrors deleteMyBCEProject: the row goes in the
// request (with the storage-delta refund), the snapshot cascade runs in the
// background. The purge passes no user ID so every user's checkpoint pointer
// keeps protecting a content-identical MCP snapshot.
func (s *Server) deleteManagedProject(w http.ResponseWriter, r *http.Request) {
	s.deleteManaged(w, r, s.managedProject)
}

func (s *Server) adminDeleteManagedProject(w http.ResponseWriter, r *http.Request) {
	s.deleteManaged(w, r, s.anyManagedProject)
}

func (s *Server) deleteManaged(w http.ResponseWriter, r *http.Request, find findManaged) {
	user := currentUser(r)
	id := r.PathValue("id")
	s.deleteMu.Lock()
	// Looked up under the lock: moving the project to a team changes both.
	project, ok := find(w, r, id, true)
	if !ok {
		s.deleteMu.Unlock()
		return
	}
	holder := project.Holder()
	before, beforeErr := s.store.UserStorageBytes(r.Context(), holder)
	snapID, err := s.store.DeleteManagedProject(r.Context(), project.OwnerID, id)
	if err != nil {
		s.deleteMu.Unlock()
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, 404, "project not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	s.dropStorageCache(r.Context(), holder)
	s.clearQuotaBlock(r.Context(), holder)
	if after, err := s.store.UserStorageBytes(r.Context(), holder); beforeErr == nil && err == nil && before > after {
		_ = s.store.AddQuotaUsage(r.Context(), holder, "upload_bytes", after-before)
	}
	s.deleteMu.Unlock()
	meta := map[string]any{"name": domain.BCEProjectLabel(project.Name, project.Branch)}
	if project.OwnerID != user.ID && project.OwnerUsername != "" {
		meta["owner"] = project.OwnerUsername
	}
	s.auditIn(r.Context(), project.TeamID, user, "managed_project.delete", "managed_project", id, "success", meta)
	if snapID != "" && s.stopCtx.Err() == nil {
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			start := time.Now()
			if err := s.indexer.PurgeBCESnapshot(s.stopCtx, "", snapID); err != nil {
				s.logger.Warn("managed project purge", "user", user.Username, "project", id, "error", err)
				return
			}
			s.logger.Info("managed project purge", "user", user.Username, "project", id, "duration_ms", time.Since(start).Milliseconds())
		}()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
