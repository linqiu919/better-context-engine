package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/linqiu919/better-context-engine/internal/domain"
)

var _ GitStore = (*Postgres)(nil)

func (p *Postgres) putGitBlob(ctx context.Context, id string, b domain.Blob) error {
	cipher, err := p.encryptWithAAD(b.Content, blobAAD(b.Name))
	if err != nil {
		return err
	}
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := p.gitLockJob(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = state.check(); err != nil {
		return err
	}
	if state.job.GitMetadata.QuotaSettled {
		return ErrConflict
	}
	var allowed bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM snapshot_blobs WHERE snapshot_id=$1 AND blob_name=$2)`, state.job.GitMetadata.CandidateSnapshotID, b.Name).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO blobs(name,path,content,created_at) VALUES($1,$2,$3,$4) ON CONFLICT(name) DO NOTHING`, b.Name, b.Path, cipher, b.CreatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *Postgres) GitSnapshotStats(ctx context.Context, id, model string) (domain.GitSnapshotStats, error) {
	var out domain.GitSnapshotStats
	var published bool
	if err := p.db.QueryRowContext(ctx, `SELECT source_revision IS NOT NULL AND published_at IS NOT NULL FROM snapshots WHERE id=$1`, id).Scan(&published); err != nil {
		return out, mapSQLError(err)
	}
	if !published {
		return out, ErrNotFound
	}
	// Reuse the console's cache policy: completed rows are immutable, while
	// missing or stale coverage is refreshed by the shared background worker.
	stats, err := p.snapshotStats(ctx, []string{id}, model)
	if err != nil {
		return out, err
	}
	st := stats[id]
	out = domain.GitSnapshotStats{FileCount: int(st.files), ChunkCount: int(st.chunks), EmbeddedCount: int(st.embedded), StorageBytes: st.bytes}
	return out, nil
}

// Every reference mutation takes this transaction-scoped lock before row locks.
// GC takes the exclusive arm and rechecks roots in that same transaction.
const referenceGraphLock int64 = 0x424345474954
const gitQueueLock int64 = referenceGraphLock + 1

type gitSQL interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Whole-row legacy writes cannot roll back a managed publication. Taking the
// owner and repository first also keeps file FK locks in the common lock order.
func gitLockLegacyRepository(ctx context.Context, tx *sql.Tx, id string) error {
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM repositories WHERE id=$1`, id).Scan(&owner); err != nil {
		return mapSQLError(err)
	}
	if _, err := gitOwner(ctx, tx, owner); err != nil {
		return err
	}
	var managed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM git_repository_sync WHERE repository_id=$1)`, id).Scan(&managed); err != nil {
		return err
	}
	if managed {
		return ErrConflict
	}
	return mapSQLError(tx.QueryRowContext(ctx, `SELECT id FROM repositories WHERE id=$1 FOR UPDATE`, id).Scan(&id))
}

func lockReferenceGraph(ctx context.Context, tx *sql.Tx, exclusive bool) error {
	q := `SELECT pg_advisory_xact_lock_shared($1)`
	if exclusive {
		q = `SELECT pg_advisory_xact_lock($1)`
	}
	_, err := tx.ExecContext(ctx, q, referenceGraphLock)
	return err
}
func (p *Postgres) gitBegin(ctx context.Context, exclusive bool) (*sql.Tx, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if err = lockReferenceGraph(ctx, tx, exclusive); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}
func gitSQLError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23503" || pg.Code == "23514") {
		return ErrConflict
	}
	return mapSQLError(err)
}
func gitOwner(ctx context.Context, tx *sql.Tx, id string) (domain.User, error) {
	var u domain.User
	if id == "" {
		return u, nil
	}
	err := tx.QueryRowContext(ctx, `SELECT id,role,disabled FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&u.ID, &u.Role, &u.Disabled)
	return u, mapSQLError(err)
}
func gitNow(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT now()`).Scan(&now)
	return now, err
}

const gitSourceSelect = `SELECT id,owner_id,name,remote_url,remote_key,credential_username,credential_cipher,config_version,created_at,updated_at FROM git_sources`

func gitSourceAAD(id string) string {
	return "git_source_token:" + id
}

func (p *Postgres) sealGitSourceToken(id, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	return p.encryptWithAAD(token, gitSourceAAD(id))
}

func (p *Postgres) scanGitSource(row interface{ Scan(...any) error }) (domain.GitSource, error) {
	var s domain.GitSource
	var cipher string
	err := row.Scan(&s.ID, &s.OwnerID, &s.Name, &s.RemoteURL, &s.RemoteKey, &s.CredentialUsername, &cipher, &s.ConfigVersion, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return s, mapSQLError(err)
	}
	if cipher != "" {
		s.CredentialToken, err = p.decryptWithAAD(cipher, gitSourceAAD(s.ID), false)
	}
	return s, err
}
func (p *Postgres) GitSourceByID(ctx context.Context, id string) (domain.GitSource, error) {
	return p.scanGitSource(p.db.QueryRowContext(ctx, gitSourceSelect+` WHERE id=$1`, id))
}
func (p *Postgres) ListGitSources(ctx context.Context, owner string) ([]domain.GitSource, error) {
	rows, err := p.db.QueryContext(ctx, gitSourceSelect+` WHERE owner_id=$1 ORDER BY id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.GitSource{}
	for rows.Next() {
		s, err := p.scanGitSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func (p *Postgres) SaveGitSource(ctx context.Context, s domain.GitSource) error {
	if s.ID == "" || s.OwnerID == "" || s.RemoteURL == "" || s.RemoteKey == "" {
		return ErrConflict
	}
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = gitOwner(ctx, tx, s.OwnerID); err != nil {
		return err
	}
	old, err := p.scanGitSource(tx.QueryRowContext(ctx, gitSourceSelect+` WHERE id=$1 FOR UPDATE`, s.ID))
	cipher, sealErr := p.sealGitSourceToken(s.ID, s.CredentialToken)
	if sealErr != nil {
		return sealErr
	}
	if errors.Is(err, ErrNotFound) {
		_, err = tx.ExecContext(ctx, `INSERT INTO git_sources(id,owner_id,name,remote_url,remote_key,credential_username,credential_cipher,config_version,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,1,now(),now())`, s.ID, s.OwnerID, s.Name, s.RemoteURL, s.RemoteKey, s.CredentialUsername, cipher)
	} else if err == nil {
		if old.OwnerID != s.OwnerID {
			return ErrNotFound
		}
		if old.RemoteURL != s.RemoteURL || old.RemoteKey != s.RemoteKey || old.ConfigVersion != s.ConfigVersion {
			return ErrConflict
		}
		version := old.ConfigVersion
		if old.CredentialToken != s.CredentialToken || old.CredentialUsername != s.CredentialUsername {
			version++
		}
		_, err = tx.ExecContext(ctx, `UPDATE git_sources SET name=$2,credential_username=$3,credential_cipher=$4,config_version=$5,updated_at=now() WHERE id=$1`, s.ID, s.Name, s.CredentialUsername, cipher, version)
	}
	if err != nil {
		return gitSQLError(err)
	}
	return tx.Commit()
}
func (p *Postgres) DeleteGitSource(ctx context.Context, id, owner string) error {
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = gitOwner(ctx, tx, owner); err != nil {
		return err
	}
	s, err := p.scanGitSource(tx.QueryRowContext(ctx, gitSourceSelect+` WHERE id=$1 FOR UPDATE`, id))
	if err != nil {
		return err
	}
	if s.OwnerID != owner {
		return ErrNotFound
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM git_sources WHERE id=$1`, id); err != nil {
		return gitSQLError(err)
	}
	return tx.Commit()
}

const gitSyncSelect = `SELECT repository_id,git_source_id,branch,interval_seconds,auto_sync_paused,next_sync_at,active_job_id,config_version,last_checked_at,last_error_code,last_error_at,failure_count,created_at,updated_at FROM git_repository_sync`

func scanGitSync(row interface{ Scan(...any) error }) (domain.GitRepositorySync, error) {
	var s domain.GitRepositorySync
	var next, checked, failed sql.NullTime
	err := row.Scan(&s.RepositoryID, &s.GitSourceID, &s.Branch, &s.IntervalSeconds, &s.AutoSyncPaused, &next, &s.ActiveJobID, &s.ConfigVersion, &checked, &s.LastErrorCode, &failed, &s.FailureCount, &s.CreatedAt, &s.UpdatedAt)
	s.NextSyncAt = next.Time
	s.LastCheckedAt = checked.Time
	s.LastErrorAt = failed.Time
	return s, mapSQLError(err)
}
func (p *Postgres) GitRepositorySyncByID(ctx context.Context, id string) (domain.GitRepositorySync, error) {
	return scanGitSync(p.db.QueryRowContext(ctx, gitSyncSelect+` WHERE repository_id=$1`, id))
}
func (p *Postgres) ListGitRepositorySyncs(ctx context.Context, owner string) ([]domain.GitRepositorySync, error) {
	rows, err := p.db.QueryContext(ctx, gitSyncSelect+` WHERE $1='' OR repository_id IN (SELECT id FROM repositories WHERE owner_id=$1) ORDER BY repository_id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.GitRepositorySync{}
	for rows.Next() {
		s, err := scanGitSync(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func writeGitSync(ctx context.Context, tx *sql.Tx, s domain.GitRepositorySync) error {
	_, err := tx.ExecContext(ctx, `UPDATE git_repository_sync SET interval_seconds=$2,auto_sync_paused=$3,next_sync_at=$4,active_job_id=$5,last_checked_at=$6,last_error_code=$7,last_error_at=$8,failure_count=$9,updated_at=$10 WHERE repository_id=$1`, s.RepositoryID, s.IntervalSeconds, s.AutoSyncPaused, nullTime(s.NextSyncAt), s.ActiveJobID, nullTime(s.LastCheckedAt), s.LastErrorCode, nullTime(s.LastErrorAt), s.FailureCount, s.UpdatedAt)
	return err
}
func insertGitJob(ctx context.Context, tx *sql.Tx, j domain.IndexJob) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO index_jobs(id,repository_id,repository_name,owner_id,revision,status,priority,stage,files_added,files_updated,files_deleted,duration_ms,queue_ms,parse_ms,embedding_ms,write_ms,error,created_at,started_at,completed_at,git_metadata) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`, jobArgs(j)...)
	return gitSQLError(err)
}
func updateGitJob(ctx context.Context, tx *sql.Tx, j domain.IndexJob) error {
	_, err := tx.ExecContext(ctx, `UPDATE index_jobs SET status=$2,stage=$3,error=$4,started_at=$5,completed_at=$6,queue_ms=$7,duration_ms=$8,git_metadata=$9 WHERE id=$1`, j.ID, j.Status, j.Stage, j.Error, nullTime(j.StartedAt), nullTime(j.CompletedAt), j.QueueMS, j.DurationMS, gitMetadataJSON(j))
	return err
}
func gitQueueAvailable(ctx context.Context, tx *sql.Tx, owner string) error {
	var total, own int
	err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE owner_id=$1) FROM index_jobs WHERE git_metadata IS NOT NULL AND status='queued'`, owner).Scan(&total, &own)
	if err != nil {
		return err
	}
	if total >= 200 || own >= 20 {
		return ErrQuotaExhausted
	}
	return nil
}

func (p *Postgres) ImportGitRepository(ctx context.Context, sourceID, owner, branch, name string, interval int) (domain.Repository, domain.IndexJob, bool, error) {
	var r domain.Repository
	var j domain.IndexJob
	fail := func(err error) (domain.Repository, domain.IndexJob, bool, error) { return r, j, false, err }
	if branch == "" || !validGitInterval(interval) {
		return fail(ErrConflict)
	}
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, gitQueueLock); err != nil {
		return fail(err)
	}
	u, err := gitOwner(ctx, tx, owner)
	if err != nil {
		return fail(err)
	}
	if u.Disabled {
		return fail(ErrDisabled)
	}
	src, err := p.scanGitSource(tx.QueryRowContext(ctx, gitSourceSelect+` WHERE id=$1 FOR UPDATE`, sourceID))
	if err != nil {
		return fail(err)
	}
	if src.OwnerID != owner {
		return fail(ErrNotFound)
	}
	s, err := scanGitSync(tx.QueryRowContext(ctx, gitSyncSelect+` WHERE git_source_id=$1 AND branch=$2 FOR UPDATE`, sourceID, branch))
	if err == nil {
		r, err = scanRepo(tx.QueryRowContext(ctx, repoSelect+` WHERE r.id=$1`, s.RepositoryID))
		if err != nil {
			return fail(err)
		}
		if s.ActiveJobID != "" {
			j, err = scanJob(tx.QueryRowContext(ctx, jobSelect+` WHERE id=$1`, s.ActiveJobID))
			if err != nil {
				return fail(err)
			}
		}
		return r, j, true, tx.Commit()
	}
	if !errors.Is(err, ErrNotFound) {
		return fail(err)
	}
	if err = gitQueueAvailable(ctx, tx, owner); err != nil {
		return fail(err)
	}
	now, err := gitNow(ctx, tx)
	if err != nil {
		return fail(err)
	}
	r = domain.Repository{ID: gitID("repo_"), OwnerID: owner, Name: name, Branch: branch, Status: domain.RepositoryIndexing, CreatedAt: now, UpdatedAt: now}
	j = newGitJob(r, "manual", now)
	q, args := repoInsertArgs(r)
	if _, err = tx.ExecContext(ctx, q, args...); err != nil {
		return fail(err)
	}
	next := gitNextSync(domain.GitRepositorySync{IntervalSeconds: interval}, now)
	if _, err = tx.ExecContext(ctx, `INSERT INTO git_repository_sync(repository_id,git_source_id,branch,interval_seconds,active_job_id,config_version,next_sync_at,created_at,updated_at) VALUES($1,$2,$3,$4,$5,1,$6,$7,$7)`, r.ID, sourceID, branch, interval, j.ID, nullTime(next), now); err != nil {
		return fail(gitSQLError(err))
	}
	if err = insertGitJob(ctx, tx, j); err != nil {
		return fail(err)
	}
	return r, j, false, tx.Commit()
}

// Lock immutable owner/source identity before sync/repository, then the job.
func (p *Postgres) gitLockRepo(ctx context.Context, tx *sql.Tx, id, owner string) (domain.GitSource, domain.GitRepositorySync, domain.Repository, error) {
	var src domain.GitSource
	var s domain.GitRepositorySync
	var r domain.Repository
	var sourceID string
	err := tx.QueryRowContext(ctx, `SELECT gs.git_source_id FROM git_repository_sync gs JOIN repositories r ON r.id=gs.repository_id WHERE gs.repository_id=$1 AND r.owner_id=$2`, id, owner).Scan(&sourceID)
	if err != nil {
		return src, s, r, mapSQLError(err)
	}
	src, err = p.scanGitSource(tx.QueryRowContext(ctx, gitSourceSelect+` WHERE id=$1 FOR UPDATE`, sourceID))
	if err != nil {
		return src, s, r, err
	}
	s, err = scanGitSync(tx.QueryRowContext(ctx, gitSyncSelect+` WHERE repository_id=$1 FOR UPDATE`, id))
	if err != nil {
		return src, s, r, err
	}
	r, err = scanRepo(tx.QueryRowContext(ctx, repoSelect+` WHERE r.id=$1 AND r.owner_id=$2 FOR UPDATE OF r`, id, owner))
	return src, s, r, err
}
func (p *Postgres) UpdateGitRepositorySync(ctx context.Context, id, owner, name string, interval int, paused bool) (domain.GitRepositorySync, error) {
	var s domain.GitRepositorySync
	if !validGitInterval(interval) {
		return s, ErrConflict
	}
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	if _, err = gitOwner(ctx, tx, owner); err != nil {
		return s, err
	}
	_, s, _, err = p.gitLockRepo(ctx, tx, id, owner)
	if err != nil {
		return s, err
	}
	now, err := gitNow(ctx, tx)
	if err != nil {
		return s, err
	}
	s.IntervalSeconds = interval
	s.AutoSyncPaused = paused
	s.UpdatedAt = now
	s.NextSyncAt = gitNextSync(s, now)
	if paused && s.ActiveJobID != "" {
		j, e := scanJob(tx.QueryRowContext(ctx, jobSelect+` WHERE id=$1 FOR UPDATE`, s.ActiveJobID))
		if e != nil {
			return s, e
		}
		if j.Status == domain.JobQueued && j.GitMetadata != nil && j.GitMetadata.Trigger == "scheduled" {
			j.Status = domain.JobCancelled
			j.Stage = domain.StageCancelled
			j.Error = "cancelled"
			j.CompletedAt = now
			j.GitMetadata.QuotaSettled = true
			if err = updateGitJob(ctx, tx, j); err != nil {
				return s, err
			}
			s.ActiveJobID = ""
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE repositories SET name=$2 WHERE id=$1`, id, name); err != nil {
		return s, err
	}
	if err = writeGitSync(ctx, tx, s); err != nil {
		return s, err
	}
	return s, tx.Commit()
}
func (p *Postgres) EnqueueGitSync(ctx context.Context, id, owner, trigger string) (domain.IndexJob, error) {
	var j domain.IndexJob
	if trigger != "manual" && trigger != "scheduled" && trigger != "retry" {
		return j, ErrConflict
	}
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, gitQueueLock); err != nil {
		return j, err
	}
	u, err := gitOwner(ctx, tx, owner)
	if err != nil {
		return j, err
	}
	if u.Disabled {
		return j, ErrDisabled
	}
	_, s, r, err := p.gitLockRepo(ctx, tx, id, owner)
	if err != nil {
		return j, err
	}
	if s.ActiveJobID != "" {
		j, err = scanJob(tx.QueryRowContext(ctx, jobSelect+` WHERE id=$1 FOR UPDATE`, s.ActiveJobID))
		if err != nil {
			return j, err
		}
		if !j.Status.Terminal() {
			return j, tx.Commit()
		}
	}
	now, err := gitNow(ctx, tx)
	if err != nil {
		return j, err
	}
	if trigger == "scheduled" && (s.AutoSyncPaused || s.IntervalSeconds == 0 || s.NextSyncAt.After(now)) {
		return j, ErrConflict
	}
	if err = gitQueueAvailable(ctx, tx, owner); err != nil {
		return j, err
	}
	j = newGitJob(r, trigger, now)
	if err = insertGitJob(ctx, tx, j); err != nil {
		return j, err
	}
	s.ActiveJobID = j.ID
	s.UpdatedAt = now
	if err = writeGitSync(ctx, tx, s); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

type gitJobState struct {
	user   domain.User
	source domain.GitSource
	sync   domain.GitRepositorySync
	repo   domain.Repository
	job    domain.IndexJob
	now    time.Time
}

func (p *Postgres) gitLockJob(ctx context.Context, tx *sql.Tx, id string) (gitJobState, error) {
	var state gitJobState
	var owner, repo string
	err := tx.QueryRowContext(ctx, `SELECT owner_id,repository_id FROM index_jobs WHERE id=$1 AND git_metadata IS NOT NULL`, id).Scan(&owner, &repo)
	if err != nil {
		return state, mapSQLError(err)
	}
	state.user, err = gitOwner(ctx, tx, owner)
	if err != nil {
		return state, err
	}
	state.source, state.sync, state.repo, err = p.gitLockRepo(ctx, tx, repo, owner)
	if err != nil {
		return state, err
	}
	state.job, err = scanJob(tx.QueryRowContext(ctx, jobSelect+` WHERE id=$1 FOR UPDATE`, id))
	if err != nil {
		return state, err
	}
	state.now, err = gitNow(ctx, tx)
	return state, err
}
func (s gitJobState) check() error {
	if s.user.Disabled {
		return ErrDisabled
	}
	g := s.job.GitMetadata
	if g == nil || s.job.Status != domain.JobRunning || s.sync.ActiveJobID != s.job.ID {
		return ErrConflict
	}
	if g.CapturedSourceVersion != s.source.ConfigVersion || g.CapturedSyncVersion != s.sync.ConfigVersion || g.BaseSnapshotID != s.repo.SnapshotID {
		return gitVersionConflict()
	}
	return nil
}
func (p *Postgres) ClaimGitJob(ctx context.Context, id string) (domain.IndexJob, error) {
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return domain.IndexJob{}, err
	}
	defer tx.Rollback()
	s, err := p.gitLockJob(ctx, tx, id)
	if err != nil {
		return s.job, err
	}
	j := s.job
	if s.user.Disabled {
		return j, ErrDisabled
	}
	if j.Status != domain.JobQueued || s.sync.ActiveJobID != id {
		return j, ErrConflict
	}
	var running bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM index_jobs WHERE owner_id=$1 AND git_metadata IS NOT NULL AND status='running')`, j.OwnerID).Scan(&running); err != nil {
		return j, err
	}
	if running {
		return j, ErrConflict
	}
	j.Status = domain.JobRunning
	j.StartedAt = s.now
	j.QueueMS = s.now.Sub(j.CreatedAt).Milliseconds()
	j.GitMetadata.CapturedSourceVersion = s.source.ConfigVersion
	j.GitMetadata.CapturedSyncVersion = s.sync.ConfigVersion
	j.GitMetadata.BaseSnapshotID = s.repo.SnapshotID
	if err = updateGitJob(ctx, tx, j); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

// $1 is owner. Candidate references are established only after admission.
const gitHeldSQL = `SELECT sb.blob_name FROM snapshot_blobs sb JOIN user_ace_projects up ON up.snapshot_id=sb.snapshot_id WHERE up.user_id=$1
 UNION SELECT blob_name FROM ace_upload_reservations WHERE user_id=$1
 UNION SELECT sb.blob_name FROM snapshot_blobs sb JOIN snapshots s ON s.id=sb.snapshot_id JOIN repositories r ON r.id=s.repository_id JOIN git_repository_sync gs ON gs.repository_id=r.id WHERE r.owner_id=$1 AND s.source_revision IS NOT NULL AND (r.snapshot_id=s.id OR s.retired_at>now()-interval '24 hours')
 UNION SELECT sb.blob_name FROM snapshot_blobs sb JOIN index_jobs j ON j.git_metadata->>'candidate_snapshot_id'=sb.snapshot_id WHERE j.owner_id=$1 AND j.git_metadata IS NOT NULL AND NOT coalesce((j.git_metadata->>'quota_settled')::boolean,false)`

func gitOwnerUsage(ctx context.Context, q gitSQL, owner string) (int64, int64, error) {
	var stored, pending int64
	err := q.QueryRowContext(ctx, `WITH held AS (`+gitHeldSQL+`), reserved AS (
 SELECT blob_name,stored_bytes FROM ace_upload_reservations WHERE user_id=$1
 UNION ALL SELECT v.key,v.value::bigint FROM index_jobs j CROSS JOIN LATERAL jsonb_each_text(coalesce(j.git_metadata->'ingest_sizes','{}'::jsonb)) v WHERE j.owner_id=$1 AND j.git_metadata IS NOT NULL AND NOT coalesce((j.git_metadata->>'quota_settled')::boolean,false)
 ), missing AS (SELECT blob_name,max(stored_bytes) AS bytes FROM reserved GROUP BY blob_name) SELECT
 (SELECT coalesce(sum(octet_length(b.content)),0) FROM blobs b JOIN held h ON h.blob_name=b.name),
 (SELECT coalesce(sum(bytes),0) FROM missing m WHERE NOT EXISTS(SELECT 1 FROM blobs b WHERE b.name=m.blob_name))`, owner).Scan(&stored, &pending)
	return stored, pending, err
}

// Call with the owner lock, or the exclusive reference-graph lock for GC.
// Active Git candidates may have borrowed this reservation, so keep their
// bytes reserved until the producer settles. An empty owner sweeps all users.
func expireACEUploads(ctx context.Context, tx *sql.Tx, owner string, cutoff time.Time) error {
	_, err := tx.ExecContext(ctx, `WITH expired AS (
 DELETE FROM ace_upload_reservations a WHERE ($1='' OR a.user_id=$1) AND a.updated_at<$2
 AND NOT EXISTS(SELECT 1 FROM index_jobs j JOIN snapshot_blobs sb ON sb.snapshot_id=j.git_metadata->>'candidate_snapshot_id' WHERE j.owner_id=a.user_id AND sb.blob_name=a.blob_name AND j.git_metadata IS NOT NULL AND NOT coalesce((j.git_metadata->>'quota_settled')::boolean,false))
 RETURNING a.*
 ), refunds AS (
 SELECT user_id,quota_day,sum(charged_bytes)::bigint AS bytes FROM expired a WHERE charged_bytes>0 AND NOT EXISTS(SELECT 1 FROM blobs b WHERE b.name=a.blob_name) GROUP BY user_id,quota_day
 ) INSERT INTO user_quota_usage(user_id,day,kind,used)
 SELECT user_id,quota_day,'upload_bytes',0 FROM refunds
 ON CONFLICT(user_id,day,kind) DO UPDATE SET used=greatest(user_quota_usage.used-(SELECT r.bytes FROM refunds r WHERE r.user_id=excluded.user_id AND r.quota_day=excluded.day),0)`, owner, cutoff)
	return err
}
func gitQuota(ctx context.Context, q gitSQL, owner, day string) (int64, int64, error) {
	var calls, bytes int64
	err := q.QueryRowContext(ctx, `SELECT coalesce(sum(used) FILTER(WHERE kind='upload'),0),coalesce(sum(used) FILTER(WHERE kind='upload_bytes'),0) FROM user_quota_usage WHERE user_id=$1 AND day=$2::date`, owner, day).Scan(&calls, &bytes)
	return calls, bytes, err
}
func gitAddQuota(ctx context.Context, tx *sql.Tx, owner, day, kind string, n int64) error {
	if n == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO user_quota_usage(user_id,day,kind,used) VALUES($1,$2::date,$3,greatest($4::bigint,0)) ON CONFLICT(user_id,day,kind) DO UPDATE SET used=greatest(user_quota_usage.used+$4::bigint,0)`, owner, day, kind, n)
	return err
}
func gitAdmit(ctx context.Context, tx *sql.Tx, u domain.User, sizes map[string]int64, limits domain.QuotaSettings, now time.Time) (map[string]int64, int64, error) {
	if err := validateSizes(sizes); err != nil {
		return nil, 0, err
	}
	if u.ID != "" {
		if err := expireACEUploads(ctx, tx, u.ID, now.Add(-aceUploadRetention)); err != nil {
			return nil, 0, err
		}
	}
	names := sortedSizeNames(sizes)
	rows, err := tx.QueryContext(ctx, `SELECT blob_name FROM (`+gitHeldSQL+`) held WHERE blob_name=ANY($2)`, u.ID, names)
	if err != nil {
		return nil, 0, err
	}
	held := map[string]bool{}
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			rows.Close()
			return nil, 0, err
		}
		held[n] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	increment := map[string]int64{}
	var added int64
	for n, size := range sizes {
		if !held[n] {
			increment[n] = size
			added += size
		}
	}
	stored, pending, err := gitOwnerUsage(ctx, tx, u.ID)
	if err != nil {
		return nil, 0, err
	}
	calls, bytes, err := gitQuota(ctx, tx, u.ID, QuotaDay(now).Format("2006-01-02"))
	if err != nil {
		return nil, 0, err
	}
	if err = checkAdmission(u, stored, pending, bytes, calls, added, limits); err != nil {
		return nil, 0, err
	}
	return increment, added, nil
}
func (p *Postgres) PrepareGitSnapshot(ctx context.Context, id string, snapshot domain.Snapshot, sizes map[string]int64, limits domain.QuotaSettings) error {
	if err := validateCandidate(snapshot, sizes); err != nil {
		return err
	}
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := p.gitLockJob(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = s.check(); err != nil {
		return err
	}
	j := s.job
	if snapshot.RepositoryID != j.RepositoryID || j.GitMetadata.CandidateSnapshotID != "" {
		return ErrConflict
	}
	increment, added, err := gitAdmit(ctx, tx, s.user, sizes, limits, s.now)
	if err != nil {
		return err
	}
	g := j.GitMetadata
	g.IngestSizes = increment
	g.ReservedBytes = added
	g.QuotaDay = QuotaDay(s.now).Format("2006-01-02")
	g.CandidateSnapshotID = snapshot.ID
	g.SourceRevision = snapshot.SourceRevision
	g.IndexProfile = snapshot.IndexProfile
	snapshot.ParentID = g.BaseSnapshotID
	snapshot.CreatedAt = s.now
	if err = insertSnapshot(ctx, tx, snapshot, false); err != nil {
		return gitSQLError(err)
	}
	if added > 0 {
		if err = gitAddQuota(ctx, tx, j.OwnerID, g.QuotaDay, "upload", 1); err != nil {
			return err
		}
		if err = gitAddQuota(ctx, tx, j.OwnerID, g.QuotaDay, "upload_bytes", added); err != nil {
			return err
		}
	}
	j.Stage = domain.StageDiff
	if err = updateGitJob(ctx, tx, j); err != nil {
		return err
	}
	return tx.Commit()
}
func (p *Postgres) ReserveACEUpload(ctx context.Context, owner string, sizes map[string]int64, limits domain.QuotaSettings) (int64, error) {
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	u, err := gitOwner(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	now, err := gitNow(ctx, tx)
	if err != nil {
		return 0, err
	}
	increment, added, err := gitAdmit(ctx, tx, u, sizes, limits, now)
	if err != nil {
		return 0, err
	}
	day := QuotaDay(now).Format("2006-01-02")
	exempt := u.Role == domain.RoleAdmin || owner == ""
	if !exempt && limits.DailyUpload > 0 {
		calls, _, err := gitQuota(ctx, tx, owner, day)
		if err != nil {
			return 0, err
		}
		if calls >= int64(limits.DailyUpload) {
			return 0, ErrQuotaExhausted
		}
	}
	if owner != "" && len(sizes) > 0 {
		if exempt {
			increment = map[string]int64{}
		}
		rawSizes, _ := json.Marshal(sizes)
		rawCharges, _ := json.Marshal(increment)
		_, err = tx.ExecContext(ctx, `INSERT INTO ace_upload_reservations(user_id,blob_name,stored_bytes,charged_bytes,quota_day,updated_at)
 SELECT $1,v.key,v.value::bigint,coalesce(($3::jsonb->>v.key)::bigint,0),$4::date,$5 FROM jsonb_each_text($2::jsonb) v
 WHERE NOT EXISTS(SELECT 1 FROM snapshot_blobs sb JOIN user_ace_projects up ON up.snapshot_id=sb.snapshot_id WHERE up.user_id=$1 AND sb.blob_name=v.key)
 ON CONFLICT(user_id,blob_name) DO UPDATE SET updated_at=excluded.updated_at`, owner, string(rawSizes), string(rawCharges), day, now)
		if err != nil {
			return 0, err
		}
	}
	if exempt {
		return added, tx.Commit()
	}
	if err = gitAddQuota(ctx, tx, owner, day, "upload", 1); err != nil {
		return 0, err
	}
	if err = gitAddQuota(ctx, tx, owner, day, "upload_bytes", added); err != nil {
		return 0, err
	}
	return added, tx.Commit()
}

func gitSettle(ctx context.Context, tx *sql.Tx, j *domain.IndexJob) error {
	g := j.GitMetadata
	if g.QuotaSettled {
		return nil
	}
	var charged int64
	if len(g.IngestSizes) > 0 {
		raw, _ := json.Marshal(g.IngestSizes)
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(v.value::bigint),0) FROM jsonb_each_text($1::jsonb) v WHERE EXISTS(SELECT 1 FROM blobs b WHERE b.name=v.key) OR EXISTS(SELECT 1 FROM ace_upload_reservations a WHERE a.user_id=$2 AND a.blob_name=v.key)`, string(raw), j.OwnerID).Scan(&charged); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ace_upload_reservations a SET charged_bytes=a.charged_bytes+v.value::bigint,quota_day=$3::date FROM jsonb_each_text($1::jsonb) v WHERE a.user_id=$2 AND a.blob_name=v.key AND NOT EXISTS(SELECT 1 FROM blobs b WHERE b.name=v.key)`, string(raw), j.OwnerID, g.QuotaDay); err != nil {
			return err
		}
	}
	if g.QuotaDay != "" {
		if err := gitAddQuota(ctx, tx, j.OwnerID, g.QuotaDay, "upload_bytes", -max(g.ReservedBytes-charged, 0)); err != nil {
			return err
		}
		if g.ReservedBytes > 0 && charged == 0 {
			if err := gitAddQuota(ctx, tx, j.OwnerID, g.QuotaDay, "upload", -1); err != nil {
				return err
			}
		}
	}
	g.ChargedBytes = charged
	g.ReservedBytes = 0
	g.QuotaSettled = true
	return nil
}
func gitFinish(ctx context.Context, tx *sql.Tx, s gitJobState, j *domain.IndexJob, code string) error {
	j.CompletedAt = s.now
	if !j.StartedAt.IsZero() {
		j.DurationMS = s.now.Sub(j.StartedAt).Milliseconds()
	}
	j.Error = code
	if code == "" {
		j.Status = domain.JobCompleted
		j.Stage = domain.StageCommit
	} else if code == "cancelled" {
		j.Status = domain.JobCancelled
		j.Stage = domain.StageCancelled
	} else {
		j.Status = domain.JobFailed
	}
	if err := gitSettle(ctx, tx, j); err != nil {
		return err
	}
	if err := updateGitJob(ctx, tx, *j); err != nil {
		return err
	}
	sync := s.sync
	if sync.ActiveJobID != j.ID {
		return nil
	}
	sync.ActiveJobID = ""
	sync.UpdatedAt = s.now
	if code == "" {
		sync.LastCheckedAt = s.now
		sync.LastErrorCode = ""
		sync.LastErrorAt = time.Time{}
		sync.FailureCount = 0
	} else if code != "cancelled" {
		sync.LastErrorCode = code
		sync.LastErrorAt = s.now
		sync.FailureCount++
	}
	sync.NextSyncAt = gitNextSync(sync, s.now)
	if err := writeGitSync(ctx, tx, sync); err != nil {
		return err
	}
	status := domain.RepositoryHealthy
	if code != "" {
		status = domain.RepositoryFailed
	}
	if code == "cancelled" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE repositories SET status=CASE WHEN paused THEN 'paused' ELSE $2 END WHERE id=$1`, j.RepositoryID, status)
	return err
}
func gitCurrentLimits(ctx context.Context, tx *sql.Tx) (domain.QuotaSettings, error) {
	limits := domain.QuotaSettings{StorageLimitMB: 100, DailyUpload: 500}
	rows, err := tx.QueryContext(ctx, `SELECT key,value FROM system_settings WHERE key IN ('quota_storage_mb','quota_daily_upload')`)
	if err != nil {
		return limits, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err = rows.Scan(&k, &v); err != nil {
			return limits, err
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return limits, err
		}
		if k == "quota_storage_mb" {
			limits.StorageLimitMB = n
		} else {
			limits.DailyUpload = n
		}
	}
	return limits, rows.Err()
}
func (p *Postgres) PublishGitSnapshot(ctx context.Context, id string, files []domain.RepositoryFile) error {
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := p.gitLockJob(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = s.check(); err != nil {
		return err
	}
	j := s.job
	candidate, err := readSnapshot(ctx, tx, j.GitMetadata.CandidateSnapshotID, true)
	if err != nil {
		return err
	}
	if !candidate.PublishedAt.IsZero() || candidate.RepositoryID != j.RepositoryID || candidate.SourceRevision != j.GitMetadata.SourceRevision || candidate.IndexProfile != j.GitMetadata.IndexProfile {
		return ErrConflict
	}
	if err = validateGitFiles(candidate, files); err != nil {
		return err
	}
	var present int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM snapshot_blobs sb JOIN blobs b ON b.name=sb.blob_name WHERE sb.snapshot_id=$1`, candidate.ID).Scan(&present); err != nil {
		return err
	}
	if present != len(candidate.BlobNames) {
		return ErrConflict
	}
	limits, err := gitCurrentLimits(ctx, tx)
	if err != nil {
		return err
	}
	stored, pending, err := gitOwnerUsage(ctx, tx, j.OwnerID)
	if err != nil {
		return err
	}
	calls, bytes, err := gitQuota(ctx, tx, j.OwnerID, QuotaDay(s.now).Format("2006-01-02"))
	if err != nil {
		return err
	}
	if err = checkAdmission(s.user, stored, pending, bytes, calls, 0, limits); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE snapshots SET retired_at=now() WHERE id=$1`, s.repo.SnapshotID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE snapshots SET published_at=now() WHERE id=$1 AND published_at IS NULL`, candidate.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM repository_files WHERE repository_id=$1`, j.RepositoryID); err != nil {
		return err
	}
	// One JSON recordset avoids a round trip for each file in the full manifest.
	for i := range files {
		files[i].RepositoryID = j.RepositoryID
		files[i].UpdatedAt = s.now
	}
	if files == nil {
		files = []domain.RepositoryFile{}
	}
	raw, _ := json.Marshal(files)
	if _, err = tx.ExecContext(ctx, `INSERT INTO repository_files(repository_id,blob_name,path,content_hash,line_count,language,updated_at) SELECT $1,f.blob_name,f.path,f.content_hash,f.line_count,f.language,now() FROM jsonb_to_recordset($2::jsonb) AS f(blob_name text,path text,content_hash text,line_count int,language text)`, j.RepositoryID, string(raw)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `WITH bs AS (SELECT count(*) files,coalesce(sum(octet_length(b.content)),0) bytes FROM snapshot_blobs sb JOIN blobs b ON b.name=sb.blob_name WHERE sb.snapshot_id=$1),cs AS (SELECT count(*) chunks,count(*) FILTER(WHERE cv.chunk_id IS NOT NULL OR hv.content_hash IS NOT NULL) embedded FROM snapshot_blobs sb JOIN chunks c ON c.blob_name=sb.blob_name LEFT JOIN chunk_vectors cv ON cv.chunk_id=c.id AND cv.model_id=$2 LEFT JOIN hash_vectors hv ON hv.content_hash=c.content_hash AND c.content_hash<>'' AND hv.model_id=$2 WHERE sb.snapshot_id=$1) INSERT INTO snapshot_stats(snapshot_id,model_id,files,bytes,chunks,embedded,complete,updated_at) SELECT $1,$2,bs.files,bs.bytes,cs.chunks,cs.embedded,cs.embedded>=cs.chunks,now() FROM bs,cs ON CONFLICT(snapshot_id,model_id) DO UPDATE SET files=excluded.files,bytes=excluded.bytes,chunks=excluded.chunks,embedded=excluded.embedded,complete=excluded.complete,updated_at=excluded.updated_at`, candidate.ID, s.repo.EmbeddingModel); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE repositories r SET base_snapshot=r.snapshot_id,snapshot_id=$2,current_revision=r.current_revision+1,indexed_revision=r.current_revision+1,file_count=ss.files,chunk_count=ss.chunks,storage_bytes=ss.bytes,last_synced_at=now(),updated_at=now() FROM snapshot_stats ss WHERE r.id=$1 AND ss.snapshot_id=$2 AND ss.model_id=$3`, j.RepositoryID, candidate.ID, s.repo.EmbeddingModel); err != nil {
		return err
	}
	j.GitMetadata.Outcome = "changed"
	if err = gitFinish(ctx, tx, s, &j, ""); err != nil {
		return err
	}
	return tx.Commit()
}
func (p *Postgres) FinishGitJob(ctx context.Context, id, code string) error {
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := p.gitLockJob(ctx, tx, id)
	if err != nil {
		// Deleted repositories leave job history. Finalization must still settle an
		// interrupted job without recreating its former owner/source/repository.
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		j, e := scanJob(tx.QueryRowContext(ctx, jobSelect+` WHERE id=$1 FOR UPDATE`, id))
		if e != nil {
			return e
		}
		if j.GitMetadata == nil {
			return ErrNotFound
		}
		if j.Status.Terminal() {
			return nil
		}
		if code == "" {
			return ErrNotFound
		}
		s.job = j
		s.now = time.Now()
	}
	j := s.job
	if code == "cancelled" && j.Status != domain.JobQueued {
		return ErrConflict
	}
	if j.Status.Terminal() {
		return nil
	}
	if code == "" {
		if err = s.check(); err != nil {
			return err
		}
		if j.GitMetadata.CandidateSnapshotID != "" {
			return ErrConflict
		}
		j.GitMetadata.Outcome = "unchanged"
	}
	if err = gitFinish(ctx, tx, s, &j, code); err != nil {
		return err
	}
	if code != "" && j.GitMetadata.CandidateSnapshotID != "" {
		if _, err = tx.ExecContext(ctx, `DELETE FROM snapshots WHERE id=$1 AND published_at IS NULL`, j.GitMetadata.CandidateSnapshotID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (p *Postgres) DeleteGitRepository(ctx context.Context, id, owner string) error {
	tx, err := p.gitBegin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	u, err := gitOwner(ctx, tx, owner)
	if err != nil {
		return err
	}
	src, sync, r, err := p.gitLockRepo(ctx, tx, id, owner)
	if err != nil {
		return err
	}
	before, _, err := gitOwnerUsage(ctx, tx, owner)
	if err != nil {
		return err
	}
	now, err := gitNow(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, jobSelect+` WHERE repository_id=$1 AND git_metadata IS NOT NULL AND status IN ('queued','running') ORDER BY id FOR UPDATE`, id)
	if err != nil {
		return err
	}
	jobs := []domain.IndexJob{}
	for rows.Next() {
		j, e := scanJob(rows)
		if e != nil {
			rows.Close()
			return e
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, j := range jobs {
		if err = gitFinish(ctx, tx, gitJobState{user: u, source: src, sync: sync, repo: r, job: j, now: now}, &j, "cancelled"); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE snapshots SET retired_at=now() WHERE repository_id=$1 AND source_revision IS NOT NULL`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM repositories WHERE id=$1`, id); err != nil {
		return err
	}
	after, _, err := gitOwnerUsage(ctx, tx, owner)
	if err != nil {
		return err
	}
	if err = gitAddQuota(ctx, tx, owner, QuotaDay(now).Format("2006-01-02"), "upload_bytes", -max(before-after, 0)); err != nil {
		return err
	}
	return tx.Commit()
}
func (p *Postgres) ResolveGitSnapshot(ctx context.Context, owner, id string) (domain.Snapshot, error) {
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return domain.Snapshot{}, err
	}
	defer tx.Rollback()
	var disabled bool
	err = tx.QueryRowContext(ctx, `SELECT u.disabled FROM snapshots s JOIN repositories r ON r.id=s.repository_id JOIN git_repository_sync gs ON gs.repository_id=r.id JOIN users u ON u.id=r.owner_id WHERE s.id=$2 AND r.owner_id=$1 AND s.source_revision IS NOT NULL AND s.published_at IS NOT NULL AND (r.snapshot_id=s.id OR s.retired_at>now()-interval '24 hours')`, owner, id).Scan(&disabled)
	if err != nil {
		return domain.Snapshot{}, mapSQLError(err)
	}
	if disabled {
		return domain.Snapshot{}, ErrDisabled
	}
	s, err := readSnapshot(ctx, tx, id, false)
	if err != nil {
		return s, err
	}
	return s, tx.Commit()
}
func (p *Postgres) RepositoryJobs(ctx context.Context, repoID string, limit int, before *RepositoryJobCursor) ([]domain.IndexJob, error) {
	q := jobSelect + ` WHERE repository_id=$1`
	args := []any{repoID}
	if before != nil {
		q += ` AND (created_at,id) < ($2,$3)`
		args = append(args, before.CreatedAt, before.ID)
	}
	q += ` ORDER BY created_at DESC,id DESC`
	if limit > 0 {
		q += fmt.Sprintf(` LIMIT $%d`, len(args)+1)
		args = append(args, limit)
	}
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.IndexJob{}
	for rows.Next() {
		j, e := scanJob(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func insertSnapshot(ctx context.Context, tx *sql.Tx, s domain.Snapshot, ignoreConflict bool) error {
	q := `INSERT INTO snapshots(id,repository_id,parent_id,created_at,source_revision,index_profile,published_at,retired_at) VALUES($1,NULLIF($2,''),NULLIF($3,''),$4,NULLIF($5,''),NULLIF($6,''),$7,$8)`
	if ignoreConflict {
		// Deterministic checkpoint IDs make identical blob sets race on creation;
		// refresh created_at when one is reused so its orphan-GC grace clock
		// restarts before user_ace_projects / user_checkpoints link it.
		q += ` ON CONFLICT(id) DO UPDATE SET created_at=GREATEST(snapshots.created_at, EXCLUDED.created_at)`
	}
	if _, err := tx.ExecContext(ctx, q, s.ID, s.RepositoryID, s.ParentID, s.CreatedAt, s.SourceRevision, s.IndexProfile, nullTime(s.PublishedAt), nullTime(s.RetiredAt)); err != nil {
		return err
	}
	if len(s.BlobNames) > 0 {
		_, err := tx.ExecContext(ctx, `INSERT INTO snapshot_blobs(snapshot_id,blob_name) SELECT $1,unnest($2::text[]) ON CONFLICT DO NOTHING`, s.ID, s.BlobNames)
		return err
	}
	return nil
}
func readSnapshot(ctx context.Context, q gitSQL, id string, lock bool) (domain.Snapshot, error) {
	var s domain.Snapshot
	var repo, parent, revision, profile sql.NullString
	var published, retired sql.NullTime
	query := `SELECT id,repository_id,parent_id,created_at,source_revision,index_profile,published_at,retired_at FROM snapshots WHERE id=$1`
	if lock {
		query += ` FOR UPDATE`
	}
	err := q.QueryRowContext(ctx, query, id).Scan(&s.ID, &repo, &parent, &s.CreatedAt, &revision, &profile, &published, &retired)
	if err != nil {
		return s, mapSQLError(err)
	}
	s.RepositoryID = repo.String
	s.ParentID = parent.String
	s.SourceRevision = revision.String
	s.IndexProfile = profile.String
	s.PublishedAt = published.Time
	s.RetiredAt = retired.Time
	rows, err := q.QueryContext(ctx, `SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$1 ORDER BY blob_name`, id)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			return s, err
		}
		s.BlobNames = append(s.BlobNames, n)
	}
	return s, rows.Err()
}

const gitSchema = `
ALTER TABLE snapshots ADD COLUMN IF NOT EXISTS source_revision text;
ALTER TABLE snapshots ADD COLUMN IF NOT EXISTS index_profile text;
ALTER TABLE snapshots ADD COLUMN IF NOT EXISTS published_at timestamptz;
ALTER TABLE snapshots ADD COLUMN IF NOT EXISTS retired_at timestamptz;
ALTER TABLE index_jobs ADD COLUMN IF NOT EXISTS git_metadata jsonb;
CREATE TABLE IF NOT EXISTS git_sources(id text PRIMARY KEY,owner_id text NOT NULL REFERENCES users(id),name text NOT NULL,remote_url text NOT NULL,remote_key text NOT NULL,credential_username text NOT NULL DEFAULT '',credential_cipher text NOT NULL DEFAULT '',config_version bigint NOT NULL DEFAULT 1,created_at timestamptz NOT NULL,updated_at timestamptz NOT NULL,UNIQUE(owner_id,remote_key));
CREATE TABLE IF NOT EXISTS git_repository_sync(repository_id text PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,git_source_id text NOT NULL REFERENCES git_sources(id) ON DELETE RESTRICT,branch text NOT NULL,interval_seconds int NOT NULL DEFAULT 0 CHECK(interval_seconds IN (0,300,900,3600)),auto_sync_paused boolean NOT NULL DEFAULT false,next_sync_at timestamptz,active_job_id text NOT NULL DEFAULT '',config_version bigint NOT NULL DEFAULT 1,last_checked_at timestamptz,last_error_code text NOT NULL DEFAULT '',last_error_at timestamptz,failure_count int NOT NULL DEFAULT 0,created_at timestamptz NOT NULL,updated_at timestamptz NOT NULL,UNIQUE(git_source_id,branch));
CREATE INDEX IF NOT EXISTS git_sync_due ON git_repository_sync(next_sync_at) WHERE NOT auto_sync_paused AND interval_seconds>0;
CREATE UNIQUE INDEX IF NOT EXISTS git_job_active_repo ON index_jobs(repository_id) WHERE git_metadata IS NOT NULL AND status IN ('queued','running');
CREATE INDEX IF NOT EXISTS git_job_owner_status ON index_jobs(owner_id,status) WHERE git_metadata IS NOT NULL;
CREATE INDEX IF NOT EXISTS index_jobs_repository_history ON index_jobs(repository_id,created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS git_snapshot_retired ON snapshots(retired_at) WHERE source_revision IS NOT NULL;
CREATE INDEX IF NOT EXISTS snapshot_blobs_blob_name ON snapshot_blobs(blob_name);
`
