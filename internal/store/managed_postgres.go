package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Restricted API tokens and managed projects. Both are small tables created
// by the startup schema; neither touches the large blob/chunk tables.

const apiTokenColumns = `id, owner_id, team_id, name, token_prefix, token_hash, array_to_json(scopes)::text, array_to_json(project_ids)::text, expires_at, last_used_at, revoked_at, created_at`

func scanAPIToken(row interface{ Scan(...any) error }) (domain.APIToken, error) {
	var t domain.APIToken
	var scopes, projects string
	var expires, used, revoked sql.NullTime
	if err := row.Scan(&t.ID, &t.OwnerID, &t.TeamID, &t.Name, &t.TokenPrefix, &t.TokenHash, &scopes, &projects, &expires, &used, &revoked, &t.CreatedAt); err != nil {
		return t, mapSQLError(err)
	}
	if err := json.Unmarshal([]byte(scopes), &t.Scopes); err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(projects), &t.ProjectIDs); err != nil {
		return t, err
	}
	if t.ProjectIDs == nil || slices.Equal(t.ProjectIDs, everyTeamProject) {
		t.ProjectIDs = []string{}
	}
	t.ExpiresAt, t.LastUsedAt, t.RevokedAt = nullTimePtr(expires), nullTimePtr(used), nullTimePtr(revoked)
	return t, nil
}

// everyTeamProject is stored for a team token that reaches every project of the
// team. Up to v0.5.9 no project listed meant every project of whoever made the
// token, so going back to it must find something listed.
var everyTeamProject = []string{"*"}

func storedProjects(t domain.APIToken) []string {
	if t.TeamID != "" && len(t.ProjectIDs) == 0 {
		return everyTeamProject
	}
	if t.ProjectIDs == nil {
		return []string{}
	}
	return t.ProjectIDs
}

func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func (p *Postgres) CreateAPIToken(ctx context.Context, t domain.APIToken) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO api_tokens(id, owner_id, name, token_prefix, token_hash, scopes, project_ids, expires_at, created_at, team_id)
		VALUES($1,$2,$3,$4,$5,$6::text[],$7::text[],$8,$9,$10)`,
		t.ID, t.OwnerID, t.Name, t.TokenPrefix, t.TokenHash, t.Scopes, storedProjects(t), t.ExpiresAt, t.CreatedAt, t.TeamID)
	return err
}

func (p *Postgres) ListAPITokens(ctx context.Context, holderID string) ([]domain.APIToken, error) {
	return p.listTokens(ctx, `(team_id=$1 OR (team_id='' AND owner_id=$1))`, holderID)
}

func (p *Postgres) ListTeamTokensBy(ctx context.Context, userID string) ([]domain.APIToken, error) {
	return p.listTokens(ctx, `owner_id=$1 AND team_id<>''`, userID)
}

func (p *Postgres) listTokens(ctx context.Context, which, id string) ([]domain.APIToken, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE `+which+` AND revoked_at IS NULL ORDER BY created_at DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.APIToken{}
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) RevokeAPIToken(ctx context.Context, holderID, id string) error {
	r, err := p.db.ExecContext(ctx, `UPDATE api_tokens SET revoked_at=now() WHERE id=$1 AND (team_id=$2 OR (team_id='' AND owner_id=$2)) AND revoked_at IS NULL`, id, holderID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) APITokenByHash(ctx context.Context, hash string) (domain.APIToken, error) {
	if hash == "" {
		return domain.APIToken{}, ErrNotFound
	}
	return scanAPIToken(p.db.QueryRowContext(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE token_hash=$1`, hash))
}

func (p *Postgres) TouchAPIToken(ctx context.Context, id string, at time.Time) error {
	_, err := p.bgDB.ExecContext(ctx, `UPDATE api_tokens SET last_used_at=$2 WHERE id=$1`, id, at)
	return err
}

const managedSelectFrom = `FROM managed_projects m JOIN users u ON u.id=m.owner_id LEFT JOIN managed_project_git g ON g.project_id=m.id`

const managedColumns = `m.id, m.team_id, m.owner_id, u.username, m.name, m.branch, m.snapshot_id, m.commit_sha, m.published_at, m.created_at, m.updated_at,
	g.project_id, coalesce(g.remote_url,''), coalesce(g.auth_type,''), coalesce(g.credential_cipher<>'',false), coalesce(g.webhook_secret_cipher<>'',false),
	coalesce(g.sync_interval_min,0), coalesce(g.status,''), coalesce(g.last_error,''), g.last_sync_at, g.next_sync_at, g.sync_requested_at`

func scanManaged(row interface{ Scan(...any) error }) (domain.ManagedProject, error) {
	var m domain.ManagedProject
	var published, lastSync, nextSync, syncReq sql.NullTime
	var gitID sql.NullString
	var g domain.ManagedProjectGit
	if err := row.Scan(
		&m.ID, &m.TeamID, &m.OwnerID, &m.OwnerUsername, &m.Name, &m.Branch, &m.SnapshotID, &m.Commit, &published, &m.CreatedAt, &m.UpdatedAt,
		&gitID, &g.RemoteURL, &g.AuthType, &g.HasCredential, &g.HasWebhook,
		&g.SyncIntervalMin, &g.Status, &g.LastError, &lastSync, &nextSync, &syncReq,
	); err != nil {
		return m, mapSQLError(err)
	}
	m.Kind = "managed"
	m.PublishedAt = nullTimePtr(published)
	if gitID.Valid {
		g.ProjectID = gitID.String
		g.LastSyncAt = nullTimePtr(lastSync)
		g.NextSyncAt = nullTimePtr(nextSync)
		g.SyncRequestedAt = nullTimePtr(syncReq)
		m.Git = &g
	}
	return m, nil
}

func (p *Postgres) CreateManagedProject(ctx context.Context, m domain.ManagedProject) error {
	r, err := p.db.ExecContext(ctx, `INSERT INTO managed_projects(id, owner_id, name, branch, created_at, updated_at, team_id) VALUES($1,$2,$3,$4,$5,$5,$6)
		ON CONFLICT DO NOTHING`, m.ID, m.OwnerID, m.Name, m.Branch, m.CreatedAt, m.TeamID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (p *Postgres) CreateManagedProjectWithGit(ctx context.Context, m domain.ManagedProject, g domain.ManagedProjectGit) error {
	credCipher, err := p.sealGitSecret(gitCredentialAAD(m.ID), g.Credential)
	if err != nil {
		return err
	}
	hookCipher, err := p.sealGitSecret(gitWebhookAAD(m.ID), g.WebhookSecret)
	if err != nil {
		return err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	r, err := tx.ExecContext(ctx, `INSERT INTO managed_projects(id, owner_id, name, branch, created_at, updated_at, team_id) VALUES($1,$2,$3,$4,$5,$5,$6)
		ON CONFLICT DO NOTHING`, m.ID, m.OwnerID, m.Name, m.Branch, m.CreatedAt, m.TeamID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrConflict
	}
	status := g.Status
	if status == "" {
		status = domain.GitSyncQueued
	}
	trigger := g.SyncTrigger
	if trigger == "" && g.SyncRequestedAt != nil {
		trigger = domain.GitTriggerInitial
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO managed_project_git(project_id, remote_url, auth_type, credential_cipher, webhook_secret_cipher, sync_interval_min, status, next_sync_at, sync_requested_at, sync_trigger)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		m.ID, g.RemoteURL, g.AuthType, credCipher, hookCipher, g.SyncIntervalMin, status, g.NextSyncAt, g.SyncRequestedAt, trigger); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *Postgres) UpdateManagedProjectGit(ctx context.Context, ownerID, projectID, branch string, g domain.ManagedProjectGit, updateCred, updateWebhook bool) (domain.ManagedProject, error) {
	var credCipher, hookCipher string
	var err error
	if updateCred {
		if credCipher, err = p.sealGitSecret(gitCredentialAAD(projectID), g.Credential); err != nil {
			return domain.ManagedProject{}, err
		}
	}
	if updateWebhook {
		if hookCipher, err = p.sealGitSecret(gitWebhookAAD(projectID), g.WebhookSecret); err != nil {
			return domain.ManagedProject{}, err
		}
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ManagedProject{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var curName, curBranch, teamID string
	if err := tx.QueryRowContext(ctx, `SELECT m.name, m.branch, m.team_id FROM managed_projects m JOIN managed_project_git g ON g.project_id=m.id WHERE m.id=$1 AND m.owner_id=$2 FOR UPDATE OF m`, projectID, ownerID).Scan(&curName, &curBranch, &teamID); err != nil {
		return domain.ManagedProject{}, mapSQLError(err)
	}
	if branch != "" && branch != curBranch {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_projects WHERE (owner_id=$1 OR ($5<>'' AND team_id=$5)) AND name=$2 AND branch=$3 AND id<>$4)`, ownerID, curName, branch, projectID, teamID).Scan(&exists); err != nil {
			return domain.ManagedProject{}, err
		}
		if exists {
			return domain.ManagedProject{}, ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE managed_projects SET branch=$2, updated_at=now() WHERE id=$1`, projectID, branch); err != nil {
			return domain.ManagedProject{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE managed_projects SET updated_at=now() WHERE id=$1`, projectID); err != nil {
			return domain.ManagedProject{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE managed_project_git SET
		remote_url=$2,
		auth_type=$3,
		credential_cipher=CASE WHEN $4 THEN $5 ELSE credential_cipher END,
		webhook_secret_cipher=CASE WHEN $6 THEN $7 ELSE webhook_secret_cipher END,
		sync_interval_min=$8,
		next_sync_at=$9
		WHERE project_id=$1`,
		projectID, g.RemoteURL, g.AuthType, updateCred, credCipher, updateWebhook, hookCipher, g.SyncIntervalMin, g.NextSyncAt); err != nil {
		return domain.ManagedProject{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ManagedProject{}, err
	}
	return p.ManagedProjectByID(ctx, "", projectID)
}

func (c textCipher) scanManagedGitFull(row interface{ Scan(...any) error }) (domain.ManagedProject, domain.ManagedProjectGit, error) {
	var m domain.ManagedProject
	var g domain.ManagedProjectGit
	var published, lastSync, nextSync, syncReq sql.NullTime
	var credCipher, hookCipher string
	if err := row.Scan(
		&m.ID, &m.TeamID, &m.OwnerID, &m.OwnerUsername, &m.Name, &m.Branch, &m.SnapshotID, &m.Commit, &published, &m.CreatedAt, &m.UpdatedAt,
		&g.ProjectID, &g.RemoteURL, &g.AuthType, &credCipher, &hookCipher,
		&g.SyncIntervalMin, &g.Status, &g.LastError, &lastSync, &nextSync, &syncReq,
	); err != nil {
		return m, g, mapSQLError(err)
	}
	var err error
	if g.Credential, err = c.openGitSecret(gitCredentialAAD(m.ID), credCipher); err != nil {
		return m, g, err
	}
	if g.WebhookSecret, err = c.openGitSecret(gitWebhookAAD(m.ID), hookCipher); err != nil {
		return m, g, err
	}
	g.HasCredential = credCipher != ""
	g.HasWebhook = hookCipher != ""
	g.LastSyncAt = nullTimePtr(lastSync)
	g.NextSyncAt = nullTimePtr(nextSync)
	g.SyncRequestedAt = nullTimePtr(syncReq)
	m.Kind = "managed"
	m.PublishedAt = nullTimePtr(published)
	sanitized := g
	sanitized.Credential, sanitized.WebhookSecret = "", ""
	m.Git = &sanitized
	return m, g, nil
}

const managedGitFullSelect = `SELECT m.id, m.team_id, m.owner_id, u.username, m.name, m.branch, m.snapshot_id, m.commit_sha, m.published_at, m.created_at, m.updated_at,
	g.project_id, g.remote_url, g.auth_type, g.credential_cipher, g.webhook_secret_cipher,
	g.sync_interval_min, g.status, g.last_error, g.last_sync_at, g.next_sync_at, g.sync_requested_at
	FROM managed_project_git g JOIN managed_projects m ON m.id=g.project_id JOIN users u ON u.id=m.owner_id`

func (p *Postgres) ManagedProjectGitByID(ctx context.Context, projectID string) (domain.ManagedProject, domain.ManagedProjectGit, error) {
	return p.scanManagedGitFull(p.db.QueryRowContext(ctx, managedGitFullSelect+` WHERE g.project_id=$1`, projectID))
}

func (p *Postgres) RequestManagedGitSync(ctx context.Context, projectID, trigger string) error {
	if trigger == "" {
		trigger = domain.GitTriggerManual
	}
	r, err := p.db.ExecContext(ctx, `UPDATE managed_project_git SET
		sync_requested_at=now(),
		sync_trigger=$2,
		status=CASE WHEN status='syncing' THEN status ELSE 'queued' END
		WHERE project_id=$1`, projectID, trigger)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ClaimNextManagedGitSync(ctx context.Context, lease time.Duration) (domain.ManagedProject, domain.ManagedProjectGit, bool, error) {
	tx, err := p.bgDB.BeginTx(ctx, nil)
	if err != nil {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var id, curStatus, curTrigger string
	var reqAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT g.project_id, g.status, g.sync_trigger, g.sync_requested_at FROM managed_project_git g
		WHERE (g.lease_until IS NULL OR g.lease_until < now())
		  AND (g.sync_requested_at IS NOT NULL OR g.status='syncing' OR (g.next_sync_at IS NOT NULL AND g.next_sync_at <= now()))
		ORDER BY g.sync_requested_at NULLS LAST, g.next_sync_at NULLS LAST
		FOR UPDATE OF g SKIP LOCKED
		LIMIT 1`).Scan(&id, &curStatus, &curTrigger, &reqAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, nil
	}
	if err != nil {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, err
	}
	trigger := domain.GitTriggerSchedule
	if reqAt.Valid {
		trigger = curTrigger
		if trigger == "" {
			trigger = domain.GitTriggerManual
		}
	} else if curStatus == domain.GitSyncRunning {
		trigger = domain.GitTriggerRecovery
	}
	if _, err := tx.ExecContext(ctx, `UPDATE managed_project_git SET status='syncing', sync_requested_at=NULL, sync_trigger='', lease_until=$2 WHERE project_id=$1`, id, time.Now().Add(lease)); err != nil {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, err
	}
	m, g, err := p.scanManagedGitFull(tx.QueryRowContext(ctx, managedGitFullSelect+` WHERE g.project_id=$1`, id))
	if err != nil {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, err
	}
	g.SyncTrigger = trigger
	if err := tx.Commit(); err != nil {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, err
	}
	return m, g, true, nil
}

func (p *Postgres) FinishManagedGitSync(ctx context.Context, projectID, status, lastErr string, nextSyncAt *time.Time) error {
	_, err := p.bgDB.ExecContext(ctx, `UPDATE managed_project_git SET
		status=CASE WHEN sync_requested_at IS NOT NULL THEN 'queued' ELSE $2 END,
		last_error=$3,
		last_sync_at=now(),
		next_sync_at=$4,
		lease_until=NULL
		WHERE project_id=$1`, projectID, status, lastErr, nextSyncAt)
	return err
}

const maxManagedGitSyncRuns = 100

func (p *Postgres) RecordManagedGitSyncRun(ctx context.Context, run domain.ManagedGitSyncRun) error {
	if _, err := p.bgDB.ExecContext(ctx, `INSERT INTO managed_project_git_runs(id, project_id, trigger, status, branch, commit_sha, files, uploaded, duration_ms, error, started_at, finished_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		run.ID, run.ProjectID, run.Trigger, run.Status, run.Branch, run.Commit, run.Files, run.Uploaded, run.DurationMS, run.Error, run.StartedAt, run.FinishedAt); err != nil {
		return err
	}
	// Keep the per-project history bounded so the table stays tiny.
	_, _ = p.bgDB.ExecContext(ctx, `DELETE FROM managed_project_git_runs
		WHERE project_id=$1 AND id NOT IN (
			SELECT id FROM managed_project_git_runs WHERE project_id=$1 ORDER BY started_at DESC, id DESC LIMIT $2
		)`, run.ProjectID, maxManagedGitSyncRuns)
	return nil
}

func (p *Postgres) ListManagedGitSyncRuns(ctx context.Context, projectID string, page, pageSize int) ([]domain.ManagedGitSyncRun, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM managed_project_git_runs WHERE project_id=$1`, projectID).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * pageSize
	rows, err := p.db.QueryContext(ctx, `SELECT id, project_id, trigger, status, branch, commit_sha, files, uploaded, duration_ms, error, started_at, finished_at
		FROM managed_project_git_runs WHERE project_id=$1 ORDER BY started_at DESC, id DESC LIMIT $2 OFFSET $3`,
		projectID, pageSize, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.ManagedGitSyncRun{}
	for rows.Next() {
		var r domain.ManagedGitSyncRun
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Trigger, &r.Status, &r.Branch, &r.Commit, &r.Files, &r.Uploaded, &r.DurationMS, &r.Error, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (p *Postgres) ManagedProjectByID(ctx context.Context, holderID, id string) (domain.ManagedProject, error) {
	return scanManaged(p.db.QueryRowContext(ctx, `SELECT `+managedColumns+` `+managedSelectFrom+` WHERE m.id=$1 AND ($2='' OR m.team_id=$2 OR (m.team_id='' AND m.owner_id=$2))`, id, holderID))
}

func (p *Postgres) ListManagedProjects(ctx context.Context, holderID, modelID string) ([]domain.ManagedProject, error) {
	return p.listManaged(ctx, holderID, modelID)
}

func (p *Postgres) ListAllManagedProjects(ctx context.Context, modelID string) ([]domain.ManagedProject, error) {
	return p.listManaged(ctx, "", modelID)
}

// listManaged mirrors listBCEProjects: rows first, then per-snapshot stats
// from the snapshot_stats cache only (never computed inside the request).
func (p *Postgres) listManaged(ctx context.Context, holderID, modelID string) ([]domain.ManagedProject, error) {
	filter, args := ``, []any{}
	if holderID != "" {
		filter, args = ` WHERE m.team_id=$1 OR (m.team_id='' AND m.owner_id=$1)`, append(args, holderID)
	}
	rows, err := p.db.QueryContext(ctx, `SELECT `+managedColumns+` `+managedSelectFrom+filter+` ORDER BY m.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ManagedProject{}
	snapIDs, seen := []string{}, map[string]bool{}
	for rows.Next() {
		m, err := scanManaged(rows)
		if err != nil {
			return nil, err
		}
		if m.SnapshotID != "" && !seen[m.SnapshotID] {
			seen[m.SnapshotID] = true
			snapIDs = append(snapIDs, m.SnapshotID)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(snapIDs) == 0 {
		return out, nil
	}
	stats, err := p.snapshotStats(ctx, snapIDs, modelID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if st, ok := stats[out[i].SnapshotID]; ok {
			out[i].FileCount, out[i].StorageBytes, out[i].ChunkCount, out[i].EmbeddedCount = int(st.files), st.bytes, int(st.chunks), int(st.embedded)
		}
	}
	return out, nil
}

// PublishManagedProject switches the project's published snapshot under a
// row lock. Like SaveBCEProject it seeds provisional snapshot_stats from the
// previous snapshot so list views show numbers right away, then queues the
// exact delta for the background stats worker.
func (p *Postgres) PublishManagedProject(ctx context.Context, ownerID, id, snapshotID, commit string) (domain.ManagedProject, domain.ManagedProject, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ManagedProject{}, domain.ManagedProject{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var prev domain.ManagedProject
	var prevPub sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT snapshot_id, commit_sha, published_at FROM managed_projects WHERE id=$1 AND owner_id=$2 FOR UPDATE`, id, ownerID).Scan(&prev.SnapshotID, &prev.Commit, &prevPub); err != nil {
		return domain.ManagedProject{}, domain.ManagedProject{}, mapSQLError(err)
	}
	prev.PublishedAt = nullTimePtr(prevPub)
	old := prev.SnapshotID
	if _, err := tx.ExecContext(ctx, `UPDATE managed_projects SET snapshot_id=$2, commit_sha=$3, published_at=now(), updated_at=now() WHERE id=$1`, id, snapshotID, commit); err != nil {
		return domain.ManagedProject{}, domain.ManagedProject{}, err
	}
	var seeded []string
	if old != "" && old != snapshotID {
		rows, err := tx.QueryContext(ctx, `INSERT INTO snapshot_stats(snapshot_id, model_id, files, bytes, chunks, embedded, complete, updated_at, base_snapshot_id)
			SELECT $1, model_id, files, bytes, chunks, embedded, false, 'epoch', CASE WHEN complete THEN snapshot_id ELSE base_snapshot_id END
			FROM snapshot_stats WHERE snapshot_id=$2
			ON CONFLICT (snapshot_id, model_id) DO NOTHING
			RETURNING model_id`, snapshotID, old)
		if err != nil {
			return domain.ManagedProject{}, domain.ManagedProject{}, err
		}
		for rows.Next() {
			var model string
			if err := rows.Scan(&model); err != nil {
				rows.Close()
				return domain.ManagedProject{}, domain.ManagedProject{}, err
			}
			seeded = append(seeded, model)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return domain.ManagedProject{}, domain.ManagedProject{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.ManagedProject{}, domain.ManagedProject{}, err
	}
	for _, model := range seeded {
		p.queueSnapshotStats(snapshotID, model)
	}
	updated, err := p.ManagedProjectByID(ctx, "", id)
	return prev, updated, err
}

func (p *Postgres) RestoreManagedProject(ctx context.Context, ownerID, id, expectedSnapID, prevSnapID, prevCommit string, prevPublishedAt *time.Time) error {
	_, err := p.db.ExecContext(ctx, `UPDATE managed_projects SET snapshot_id=$4, commit_sha=$5, published_at=$6, updated_at=now() WHERE id=$1 AND owner_id=$2 AND snapshot_id=$3`,
		id, ownerID, expectedSnapID, prevSnapID, prevCommit, prevPublishedAt)
	return err
}

func (p *Postgres) DeleteManagedProject(ctx context.Context, ownerID, id string) (string, error) {
	var snap string
	err := p.db.QueryRowContext(ctx, `DELETE FROM managed_projects WHERE id=$1 AND owner_id=$2 RETURNING snapshot_id`, id, ownerID).Scan(&snap)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return snap, err
}
