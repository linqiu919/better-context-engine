package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

func sqliteInsertManaged(ctx context.Context, c sqliteConn, m domain.ManagedProject) error {
	n, err := sqliteExec(ctx, c, `INSERT INTO managed_projects(id,owner_id,name,branch,created_at,updated_at,team_id) VALUES(?1,?2,?3,?4,?5,?5,?6) ON CONFLICT DO NOTHING`, m.ID, m.OwnerID, m.Name, m.Branch, m.CreatedAt, m.TeamID)
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

func (s *SQLite) CreateManagedProject(ctx context.Context, m domain.ManagedProject) error {
	return sqliteInsertManaged(ctx, s.w, m)
}

func (s *SQLite) CreateManagedProjectWithGit(ctx context.Context, m domain.ManagedProject, g domain.ManagedProjectGit) error {
	cred, err := s.sealGitSecret(gitCredentialAAD(m.ID), g.Credential)
	if err != nil {
		return err
	}
	hook, err := s.sealGitSecret(gitWebhookAAD(m.ID), g.WebhookSecret)
	if err != nil {
		return err
	}
	if g.Status == "" {
		g.Status = domain.GitSyncQueued
	}
	if g.SyncTrigger == "" && g.SyncRequestedAt != nil {
		g.SyncTrigger = domain.GitTriggerInitial
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := sqliteInsertManaged(ctx, tx, m); err != nil {
			return err
		}
		_, err := sqliteExec(ctx, tx, `INSERT INTO managed_project_git(project_id,remote_url,auth_type,credential_cipher,webhook_secret_cipher,sync_interval_min,status,next_sync_at,sync_requested_at,sync_trigger) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10)`,
			m.ID, g.RemoteURL, g.AuthType, cred, hook, g.SyncIntervalMin, g.Status, g.NextSyncAt, g.SyncRequestedAt, g.SyncTrigger)
		return err
	})
}

func (s *SQLite) UpdateManagedProjectGit(ctx context.Context, ownerID, projectID, branch string, g domain.ManagedProjectGit, updateCred, updateWebhook bool) (domain.ManagedProject, error) {
	var cred, hook string
	var err error
	if updateCred {
		if cred, err = s.sealGitSecret(gitCredentialAAD(projectID), g.Credential); err != nil {
			return domain.ManagedProject{}, err
		}
	}
	if updateWebhook {
		if hook, err = s.sealGitSecret(gitWebhookAAD(projectID), g.WebhookSecret); err != nil {
			return domain.ManagedProject{}, err
		}
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_projects m JOIN managed_project_git g ON g.project_id=m.id WHERE m.id=?1 AND m.owner_id=?2)`, projectID, ownerID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		// The unique index turns a branch another project holds into ErrConflict.
		if _, err := sqliteExec(ctx, tx, `UPDATE managed_projects SET branch=coalesce(NULLIF(?2,''),branch), updated_at=?3 WHERE id=?1`, projectID, branch, time.Now()); err != nil {
			return err
		}
		_, err := sqliteExec(ctx, tx, `UPDATE managed_project_git SET remote_url=?2, auth_type=?3,
			credential_cipher=CASE WHEN ?4 THEN ?5 ELSE credential_cipher END,
			webhook_secret_cipher=CASE WHEN ?6 THEN ?7 ELSE webhook_secret_cipher END,
			sync_interval_min=?8, next_sync_at=?9 WHERE project_id=?1`,
			projectID, g.RemoteURL, g.AuthType, updateCred, cred, updateWebhook, hook, g.SyncIntervalMin, g.NextSyncAt)
		return err
	})
	if err != nil {
		return domain.ManagedProject{}, err
	}
	return s.ManagedProjectByID(ctx, "", projectID)
}

func (s *SQLite) ManagedProjectGitByID(ctx context.Context, projectID string) (domain.ManagedProject, domain.ManagedProjectGit, error) {
	return s.scanManagedGitFull(sqliteQueryRow(ctx, s.r, managedGitFullSelect+` WHERE g.project_id=?1`, projectID))
}

func (s *SQLite) RequestManagedGitSync(ctx context.Context, projectID, trigger string) error {
	if trigger == "" {
		trigger = domain.GitTriggerManual
	}
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE managed_project_git SET sync_requested_at=?3, sync_trigger=?2, status=CASE WHEN status='syncing' THEN status ELSE 'queued' END WHERE project_id=?1`, projectID, trigger, time.Now()))
}

func (s *SQLite) ClaimNextManagedGitSync(ctx context.Context, lease time.Duration) (m domain.ManagedProject, g domain.ManagedProjectGit, claimed bool, err error) {
	const due = ` FROM managed_project_git g WHERE (g.lease_until IS NULL OR g.lease_until<?1)
		AND (g.sync_requested_at IS NOT NULL OR g.status='syncing' OR (g.next_sync_at IS NOT NULL AND g.next_sync_at<=?1))`
	now := time.Now()
	// The worker polls: look on a read connection first so an idle poll never
	// takes the write lock.
	var any bool
	if err := sqliteQueryRow(ctx, s.r, `SELECT EXISTS(SELECT 1`+due+`)`, now).Scan(&any); err != nil || !any {
		return m, g, false, err
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		var id, status, trigger string
		var requested sql.NullTime
		err := sqliteQueryRow(ctx, tx, `SELECT g.project_id, g.status, g.sync_trigger, g.sync_requested_at`+due+` ORDER BY g.sync_requested_at NULLS LAST, g.next_sync_at NULLS LAST LIMIT 1`, now).Scan(&id, &status, &trigger, &requested)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case requested.Valid && trigger == "":
			trigger = domain.GitTriggerManual
		case requested.Valid:
		case status == domain.GitSyncRunning:
			trigger = domain.GitTriggerRecovery
		default:
			trigger = domain.GitTriggerSchedule
		}
		if _, err := sqliteExec(ctx, tx, `UPDATE managed_project_git SET status='syncing', sync_requested_at=NULL, sync_trigger='', lease_until=?2 WHERE project_id=?1`, id, now.Add(lease)); err != nil {
			return err
		}
		if m, g, err = s.scanManagedGitFull(sqliteQueryRow(ctx, tx, managedGitFullSelect+` WHERE g.project_id=?1`, id)); err != nil {
			return err
		}
		g.SyncTrigger, claimed = trigger, true
		return nil
	})
	if err != nil {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, err
	}
	return m, g, claimed, nil
}

func (s *SQLite) FinishManagedGitSync(ctx context.Context, projectID, status, lastErr string, nextSyncAt *time.Time) error {
	_, err := sqliteExec(ctx, s.w, `UPDATE managed_project_git SET status=CASE WHEN sync_requested_at IS NOT NULL THEN 'queued' ELSE ?2 END, last_error=?3, last_sync_at=?5, next_sync_at=?4, lease_until=NULL WHERE project_id=?1`, projectID, status, lastErr, nextSyncAt, time.Now())
	return err
}

func (s *SQLite) RecordManagedGitSyncRun(ctx context.Context, run domain.ManagedGitSyncRun) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := sqliteExec(ctx, tx, `INSERT INTO managed_project_git_runs(id,project_id,trigger,status,branch,commit_sha,files,uploaded,duration_ms,error,started_at,finished_at) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12)`,
			run.ID, run.ProjectID, run.Trigger, run.Status, run.Branch, run.Commit, run.Files, run.Uploaded, run.DurationMS, run.Error, run.StartedAt, run.FinishedAt); err != nil {
			return err
		}
		_, err := sqliteExec(ctx, tx, `DELETE FROM managed_project_git_runs WHERE project_id=?1 AND id NOT IN (SELECT id FROM managed_project_git_runs WHERE project_id=?1 ORDER BY started_at DESC, id DESC LIMIT ?2)`, run.ProjectID, maxManagedGitSyncRuns)
		return err
	})
}

func (s *SQLite) ListManagedGitSyncRuns(ctx context.Context, projectID string, page, pageSize int) ([]domain.ManagedGitSyncRun, int, error) {
	page = max(page, 1)
	if pageSize < 1 {
		pageSize = 10
	}
	var total int
	if err := s.r.QueryRowContext(ctx, `SELECT count(*) FROM managed_project_git_runs WHERE project_id=?1`, projectID).Scan(&total); err != nil {
		return nil, 0, err
	}
	out, err := sqliteList(ctx, s.r, `SELECT id,project_id,trigger,status,branch,commit_sha,files,uploaded,duration_ms,error,started_at,finished_at FROM managed_project_git_runs WHERE project_id=?1 ORDER BY started_at DESC, id DESC LIMIT ?2 OFFSET ?3`, []any{projectID, pageSize, (page - 1) * pageSize}, func(row scanner) (domain.ManagedGitSyncRun, error) {
		var r domain.ManagedGitSyncRun
		err := row.Scan(&r.ID, &r.ProjectID, &r.Trigger, &r.Status, &r.Branch, &r.Commit, &r.Files, &r.Uploaded, &r.DurationMS, &r.Error, &r.StartedAt, &r.FinishedAt)
		return r, err
	})
	return out, total, err
}

func (s *SQLite) ManagedProjectByID(ctx context.Context, holderID, id string) (domain.ManagedProject, error) {
	return scanManaged(sqliteQueryRow(ctx, s.r, `SELECT `+managedColumns+` `+managedSelectFrom+` WHERE m.id=?1 AND (?2='' OR m.team_id=?2 OR (m.team_id='' AND m.owner_id=?2))`, id, holderID))
}
func (s *SQLite) ListManagedProjects(ctx context.Context, holderID, modelID string) ([]domain.ManagedProject, error) {
	return s.listManaged(ctx, ` WHERE m.team_id=?1 OR (m.team_id='' AND m.owner_id=?1)`, []any{holderID}, modelID)
}
func (s *SQLite) ListAllManagedProjects(ctx context.Context, modelID string) ([]domain.ManagedProject, error) {
	return s.listManaged(ctx, ``, nil, modelID)
}
func (s *SQLite) listManaged(ctx context.Context, filter string, args []any, modelID string) ([]domain.ManagedProject, error) {
	out, err := sqliteList(ctx, s.r, `SELECT `+managedColumns+` `+managedSelectFrom+filter+` ORDER BY m.updated_at DESC`, args, func(row scanner) (domain.ManagedProject, error) { return scanManaged(row) })
	if err != nil {
		return nil, err
	}
	refs := make([]*domain.BCEProject, len(out))
	for i := range out {
		refs[i] = &out[i].BCEProject
	}
	return out, s.fillStats(ctx, refs, modelID)
}

func (s *SQLite) PublishManagedProject(ctx context.Context, ownerID, id, snapshotID, commit string) (prev, updated domain.ManagedProject, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		var published sql.NullTime
		if err := sqliteQueryRow(ctx, tx, `SELECT snapshot_id,commit_sha,published_at FROM managed_projects WHERE id=?1 AND owner_id=?2`, id, ownerID).Scan(&prev.SnapshotID, &prev.Commit, &published); err != nil {
			return mapSQLError(err)
		}
		prev.PublishedAt = nullTimePtr(published)
		if _, err := sqliteExec(ctx, tx, `UPDATE managed_projects SET snapshot_id=?2, commit_sha=?3, published_at=?4, updated_at=?4 WHERE id=?1`, id, snapshotID, commit, time.Now()); err != nil {
			return err
		}
		return sqliteSeedStats(ctx, tx, prev.SnapshotID, snapshotID)
	})
	if err != nil {
		return domain.ManagedProject{}, domain.ManagedProject{}, err
	}
	updated, err = s.ManagedProjectByID(ctx, "", id)
	return prev, updated, err
}

func (s *SQLite) RestoreManagedProject(ctx context.Context, ownerID, id, expectedSnapID, prevSnapID, prevCommit string, prevPublishedAt *time.Time) error {
	_, err := sqliteExec(ctx, s.w, `UPDATE managed_projects SET snapshot_id=?4, commit_sha=?5, published_at=?6, updated_at=?7 WHERE id=?1 AND owner_id=?2 AND snapshot_id=?3`, id, ownerID, expectedSnapID, prevSnapID, prevCommit, prevPublishedAt, time.Now())
	return err
}

func (s *SQLite) DeleteManagedProject(ctx context.Context, ownerID, id string) (string, error) {
	snap, err := scanText(sqliteQueryRow(ctx, s.w, `DELETE FROM managed_projects WHERE id=?1 AND owner_id=?2 RETURNING snapshot_id`, id, ownerID))
	return snap, mapSQLError(err)
}
