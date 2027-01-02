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

// ---- users and sessions ----

func (s *SQLite) CreateUser(ctx context.Context, u domain.User) error {
	token, err := s.sealToken(u.ID, u.BCEToken)
	if err != nil {
		return err
	}
	_, err = sqliteExec(ctx, s.w, `INSERT INTO users(`+userColumns+`) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20,?21,?22,?23,?24,?25,?26,?27)`,
		u.ID, u.Username, u.Role, u.Disabled, u.PasswordHash, u.BCETokenHash, token, u.Email, u.AvatarURL, u.LinuxDoID, u.LinuxDoUsername, u.TrustLevel, u.CreatedAt, u.LastActiveAt, u.MaxOutputTokens, u.AutoPurgeDays,
		u.QuotaStorageMB, u.QuotaDailyRetrieval, u.QuotaDailyEnhance, u.QuotaDailyUpload, u.RPMRetrieval, u.RPMUpload, u.RPMEnhance, u.OAuthID, u.MemoryOff, u.SeenVersion, u.EmailUnverified)
	return err
}

func (s *SQLite) UpdateUser(ctx context.Context, u domain.User) error {
	token, err := s.sealToken(u.ID, u.BCEToken)
	if err != nil {
		return err
	}
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE users SET username=?2,role=?3,disabled=?4,password_hash=?5,ace_token_hash=?6,ace_token_cipher=?7,email=?8,avatar_url=?9,linuxdo_id=?10,linuxdo_username=?11,trust_level=?12,last_active_at=?13,max_output_tokens=?14,auto_purge_days=?15,quota_storage_mb=?16,quota_daily_retrieval=?17,quota_daily_enhance=?18,quota_daily_upload=?19,rpm_retrieval=?20,rpm_upload=?21,rpm_enhance=?22,oauth_id=?23,memory_off=?24,seen_version=?25,email_unverified=?26 WHERE id=?1`,
		u.ID, u.Username, u.Role, u.Disabled, u.PasswordHash, u.BCETokenHash, token, u.Email, u.AvatarURL, u.LinuxDoID, u.LinuxDoUsername, u.TrustLevel, u.LastActiveAt, u.MaxOutputTokens, u.AutoPurgeDays,
		u.QuotaStorageMB, u.QuotaDailyRetrieval, u.QuotaDailyEnhance, u.QuotaDailyUpload, u.RPMRetrieval, u.RPMUpload, u.RPMEnhance, u.OAuthID, u.MemoryOff, u.SeenVersion, u.EmailUnverified))
}

func (s *SQLite) userBy(ctx context.Context, column string, value any) (domain.User, error) {
	return s.scanUser(sqliteQueryRow(ctx, s.r, `SELECT `+userColumns+` FROM users WHERE `+column+`=?1`, value))
}

func (s *SQLite) UserByUsername(ctx context.Context, name string) (domain.User, error) {
	return s.userBy(ctx, "username", name)
}
func (s *SQLite) UserByID(ctx context.Context, id string) (domain.User, error) {
	return s.userBy(ctx, "id", id)
}
func (s *SQLite) UserByBCETokenHash(ctx context.Context, hash string) (domain.User, error) {
	if hash == "" {
		return domain.User{}, ErrNotFound
	}
	return s.userBy(ctx, "ace_token_hash", hash)
}
func (s *SQLite) UserByEmail(ctx context.Context, email string) (domain.User, error) {
	if email == "" {
		return domain.User{}, ErrNotFound
	}
	return s.userBy(ctx, "email", email)
}
func (s *SQLite) UserByLinuxDoID(ctx context.Context, id int64) (domain.User, error) {
	if id == 0 {
		return domain.User{}, ErrNotFound
	}
	return s.userBy(ctx, "linuxdo_id", id)
}
func (s *SQLite) UserByOAuthID(ctx context.Context, id string) (domain.User, error) {
	if id == "" {
		return domain.User{}, ErrNotFound
	}
	return s.userBy(ctx, "oauth_id", id)
}
func (s *SQLite) ListUsers(ctx context.Context) ([]domain.User, error) {
	return sqliteList(ctx, s.r, `SELECT `+userColumns+` FROM users ORDER BY created_at`, nil, func(row scanner) (domain.User, error) { return s.scanUser(row) })
}

func (s *SQLite) CreateSession(ctx context.Context, v domain.Session) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO sessions(token_hash,csrf_token,user_id,expires_at) VALUES(?1,?2,?3,?4)`, v.TokenHash, v.CSRFToken, v.UserID, v.ExpiresAt)
	return err
}
func (s *SQLite) SessionByTokenHash(ctx context.Context, hash string) (domain.Session, error) {
	var v domain.Session
	err := sqliteQueryRow(ctx, s.r, `SELECT token_hash,csrf_token,user_id,expires_at FROM sessions WHERE token_hash=?1 AND expires_at>?2`, hash, time.Now()).Scan(&v.TokenHash, &v.CSRFToken, &v.UserID, &v.ExpiresAt)
	return v, mapSQLError(err)
}
func (s *SQLite) DeleteSession(ctx context.Context, hash string) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM sessions WHERE token_hash=?1`, hash)
	return err
}
func (s *SQLite) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM sessions WHERE user_id=?1`, userID)
	return err
}
func (s *SQLite) DeleteOtherSessions(ctx context.Context, userID, keep string) (int64, error) {
	return sqliteExec(ctx, s.w, `DELETE FROM sessions WHERE user_id=?1 AND token_hash<>?2 AND expires_at>?3`, userID, keep, time.Now())
}
func (s *SQLite) DeleteExpiredSessions(ctx context.Context) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM sessions WHERE expires_at<=?1`, time.Now())
	return err
}

// ---- API tokens ----

const sqliteTokenColumns = `id, owner_id, team_id, name, token_prefix, token_hash, scopes, project_ids, expires_at, last_used_at, revoked_at, created_at`

func (s *SQLite) CreateAPIToken(ctx context.Context, t domain.APIToken) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO api_tokens(id,owner_id,name,token_prefix,token_hash,scopes,project_ids,expires_at,created_at,team_id) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10)`,
		t.ID, t.OwnerID, t.Name, t.TokenPrefix, t.TokenHash, t.Scopes, storedProjects(t), t.ExpiresAt, t.CreatedAt, t.TeamID)
	return err
}
func (s *SQLite) ListAPITokens(ctx context.Context, holderID string) ([]domain.APIToken, error) {
	return s.listTokens(ctx, `(team_id=?1 OR (team_id='' AND owner_id=?1))`, holderID)
}
func (s *SQLite) ListTeamTokensBy(ctx context.Context, userID string) ([]domain.APIToken, error) {
	return s.listTokens(ctx, `owner_id=?1 AND team_id<>''`, userID)
}
func (s *SQLite) listTokens(ctx context.Context, which, id string) ([]domain.APIToken, error) {
	return sqliteList(ctx, s.r, `SELECT `+sqliteTokenColumns+` FROM api_tokens WHERE `+which+` AND revoked_at IS NULL ORDER BY created_at DESC`, []any{id}, func(row scanner) (domain.APIToken, error) { return scanAPIToken(row) })
}
func (s *SQLite) RevokeAPIToken(ctx context.Context, holderID, id string) error {
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE api_tokens SET revoked_at=?3 WHERE id=?1 AND (team_id=?2 OR (team_id='' AND owner_id=?2)) AND revoked_at IS NULL`, id, holderID, time.Now()))
}
func (s *SQLite) APITokenByHash(ctx context.Context, hash string) (domain.APIToken, error) {
	if hash == "" {
		return domain.APIToken{}, ErrNotFound
	}
	return scanAPIToken(sqliteQueryRow(ctx, s.r, `SELECT `+sqliteTokenColumns+` FROM api_tokens WHERE token_hash=?1`, hash))
}
func (s *SQLite) TouchAPIToken(ctx context.Context, id string, at time.Time) error {
	_, err := sqliteExec(ctx, s.w, `UPDATE api_tokens SET last_used_at=?2 WHERE id=?1`, id, at)
	return err
}

// ---- repositories, eval cases, jobs ----

func (s *SQLite) CreateRepository(ctx context.Context, r domain.Repository) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO repositories(id,owner_id,name,root_path,branch,base_snapshot,snapshot_id,status,file_count,chunk_count,storage_bytes,current_revision,indexed_revision,index_lag_ms,search_p95_ms,embedding_model,last_synced_at,created_at,updated_at,paused) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20)`,
		r.ID, r.OwnerID, r.Name, r.RootPath, r.Branch, r.BaseSnapshot, r.SnapshotID, r.Status, r.FileCount, r.ChunkCount, r.StorageBytes, r.CurrentRevision, r.IndexedRevision, r.IndexLagMS, r.SearchP95MS, r.EmbeddingModel, r.LastSyncedAt, r.CreatedAt, r.UpdatedAt, r.Paused)
	return err
}
func (s *SQLite) UpdateRepository(ctx context.Context, r domain.Repository) error {
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE repositories SET name=?2,root_path=?3,branch=?4,base_snapshot=?5,snapshot_id=?6,status=?7,file_count=?8,chunk_count=?9,storage_bytes=?10,current_revision=?11,indexed_revision=?12,index_lag_ms=?13,search_p95_ms=?14,embedding_model=?15,last_synced_at=?16,updated_at=?17,paused=?18 WHERE id=?1`,
		r.ID, r.Name, r.RootPath, r.Branch, r.BaseSnapshot, r.SnapshotID, r.Status, r.FileCount, r.ChunkCount, r.StorageBytes, r.CurrentRevision, r.IndexedRevision, r.IndexLagMS, r.SearchP95MS, r.EmbeddingModel, r.LastSyncedAt, r.UpdatedAt, r.Paused))
}
func (s *SQLite) SettleRepository(ctx context.Context, id string, status domain.RepositoryStatus, updatedAt time.Time) (domain.Repository, error) {
	if err := mustAffect(sqliteExec(ctx, s.w, `UPDATE repositories SET status=CASE WHEN paused THEN status ELSE ?2 END, updated_at=?3 WHERE id=?1`, id, status, updatedAt)); err != nil {
		return domain.Repository{}, err
	}
	return s.RepositoryByID(ctx, id)
}
func (s *SQLite) UpdateRepositoryLatency(ctx context.Context, id string, p95 float64, updatedAt time.Time) error {
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE repositories SET search_p95_ms=?2, updated_at=?3 WHERE id=?1`, id, p95, updatedAt))
}
func (s *SQLite) RepositoryByID(ctx context.Context, id string) (domain.Repository, error) {
	return scanRepo(sqliteQueryRow(ctx, s.r, repoSelect+` WHERE r.id=?1`, id))
}
func (s *SQLite) ListRepositories(ctx context.Context, owner string, all bool) ([]domain.Repository, error) {
	return sqliteList(ctx, s.r, repoSelect+` WHERE ?2 OR r.owner_id=?1 ORDER BY r.updated_at DESC`, []any{owner, all}, func(row scanner) (domain.Repository, error) { return scanRepo(row) })
}

func (s *SQLite) CreateEvalCase(ctx context.Context, c domain.EvalCase) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO eval_cases(id,repository_id,query,expected_paths,expected_symbols,expected_keywords,created_at) VALUES(?1,?2,?3,?4,?5,?6,?7)`,
		c.ID, c.RepositoryID, c.Query, c.ExpectedPaths, c.ExpectedSymbols, c.ExpectedKeywords, c.CreatedAt)
	return err
}

const sqliteEvalSelect = `SELECT id,repository_id,query,expected_paths,expected_symbols,expected_keywords,created_at FROM eval_cases`

func (s *SQLite) ListEvalCases(ctx context.Context, repoID string) ([]domain.EvalCase, error) {
	return sqliteList(ctx, s.r, sqliteEvalSelect+` WHERE repository_id=?1 ORDER BY created_at`, []any{repoID}, func(row scanner) (domain.EvalCase, error) { return scanEvalCase(row) })
}
func (s *SQLite) DeleteEvalCase(ctx context.Context, id string) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM eval_cases WHERE id=?1`, id)
	return err
}
func (s *SQLite) EvalCaseByID(ctx context.Context, id string) (domain.EvalCase, error) {
	return scanEvalCase(sqliteQueryRow(ctx, s.r, sqliteEvalSelect+` WHERE id=?1`, id))
}

func (s *SQLite) CreateJob(ctx context.Context, j domain.IndexJob) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO index_jobs(id,repository_id,repository_name,owner_id,revision,status,priority,stage,files_added,files_updated,files_deleted,duration_ms,queue_ms,parse_ms,embedding_ms,write_ms,error,created_at,started_at,completed_at) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20)`, jobArgs(j)...)
	return err
}
func (s *SQLite) UpdateJob(ctx context.Context, j domain.IndexJob) error {
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE index_jobs SET status=?2,stage=?3,files_added=?4,files_updated=?5,files_deleted=?6,duration_ms=?7,queue_ms=?8,parse_ms=?9,embedding_ms=?10,write_ms=?11,error=?12,started_at=?13,completed_at=?14 WHERE id=?1`,
		j.ID, j.Status, j.Stage, j.FilesAdded, j.FilesUpdated, j.FilesDeleted, j.DurationMS, j.QueueMS, j.ParseMS, j.EmbeddingMS, j.WriteMS, j.Error, nullTime(j.StartedAt), nullTime(j.CompletedAt)))
}
func (s *SQLite) JobByID(ctx context.Context, id string) (domain.IndexJob, error) {
	return scanJob(sqliteQueryRow(ctx, s.r, jobSelect+` WHERE id=?1`, id))
}

// sqliteLimit maps "no limit" (<= 0) to SQLite's -1.
func sqliteLimit(n int) int {
	if n <= 0 {
		return -1
	}
	return n
}

func (s *SQLite) ListJobs(ctx context.Context, owner string, all bool, limit int) ([]domain.IndexJob, error) {
	query, args := jobSelect+` ORDER BY created_at DESC LIMIT ?1`, []any{sqliteLimit(limit)}
	if !all {
		query, args = jobSelect+` WHERE owner_id=?1 ORDER BY created_at DESC LIMIT ?2`, []any{owner, sqliteLimit(limit)}
	}
	return sqliteList(ctx, s.r, query, args, func(row scanner) (domain.IndexJob, error) { return scanJob(row) })
}
func (s *SQLite) JobsByStatus(ctx context.Context, status domain.JobStatus) ([]domain.IndexJob, error) {
	return sqliteList(ctx, s.r, jobSelect+` WHERE status=?1`, []any{status}, func(row scanner) (domain.IndexJob, error) { return scanJob(row) })
}

// ---- metrics, usage, quota ----

func (s *SQLite) RecordMetric(ctx context.Context, m domain.MetricPoint) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO metrics(scope,repository_id,user_id,name,value,recorded_at) VALUES(?1,NULLIF(?2,''),NULLIF(?3,''),?4,?5,?6)`, m.Scope, m.RepositoryID, m.UserID, m.Name, m.Value, m.Timestamp)
	return err
}
func (s *SQLite) Metrics(ctx context.Context, repo, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	query := `SELECT scope,coalesce(repository_id,''),name,value,recorded_at FROM metrics WHERE recorded_at>=?1`
	args := []any{since, repo, name, sqliteLimit(limit)}
	if repo != "" {
		query += ` AND repository_id=?2`
	}
	if name != "" {
		query += ` AND name=?3`
	}
	out, err := sqliteList(ctx, s.r, query+` ORDER BY recorded_at DESC LIMIT ?4`, args, func(row scanner) (domain.MetricPoint, error) {
		var m domain.MetricPoint
		err := row.Scan(&m.Scope, &m.RepositoryID, &m.Name, &m.Value, &m.Timestamp)
		return m, err
	})
	slices.Reverse(out)
	return out, err
}
func (s *SQLite) UserMetrics(ctx context.Context, userID, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	out, err := sqliteList(ctx, s.r, `SELECT scope,coalesce(repository_id,''),user_id,name,value,recorded_at FROM metrics WHERE user_id=?1 AND name=?2 AND recorded_at>=?3 ORDER BY recorded_at DESC LIMIT ?4`, []any{userID, name, since, sqliteLimit(limit)}, func(row scanner) (domain.MetricPoint, error) {
		var m domain.MetricPoint
		err := row.Scan(&m.Scope, &m.RepositoryID, &m.UserID, &m.Name, &m.Value, &m.Timestamp)
		return m, err
	})
	slices.Reverse(out)
	return out, err
}

// sqliteDay is the quota/usage day column value, days calendar days ago.
func sqliteDay(days int) string {
	return QuotaDay(time.Now()).AddDate(0, 0, -days).Format(time.DateOnly)
}

func (s *SQLite) RecordBCEUsage(ctx context.Context, userID, endpoint string, units int64) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO ace_usage(user_id,day,endpoint,calls,units) VALUES(?1,?2,?3,1,?4) ON CONFLICT(user_id,day,endpoint) DO UPDATE SET calls=calls+1, units=units+excluded.units`, userID, sqliteDay(0), endpoint, units)
	return err
}
func (s *SQLite) ListBCEUsage(ctx context.Context, days int) ([]domain.BCEUsage, error) {
	if days <= 0 {
		days = 30
	}
	return sqliteList(ctx, s.r, `SELECT user_id,endpoint,sum(calls),sum(units),max(day) FROM ace_usage WHERE day>?1 GROUP BY user_id,endpoint ORDER BY sum(calls) DESC`, []any{sqliteDay(days)}, func(row scanner) (domain.BCEUsage, error) {
		var u domain.BCEUsage
		var day string
		err := row.Scan(&u.UserID, &u.Endpoint, &u.Calls, &u.Units, &day)
		if err == nil {
			u.LastDay, err = time.Parse(time.DateOnly, day)
		}
		return u, err
	})
}
func (s *SQLite) BCEUsageDaily(ctx context.Context, userID string, days int) ([]domain.BCEUsageDay, error) {
	if days <= 0 {
		days = 30
	}
	return sqliteList(ctx, s.r, `SELECT day,endpoint,sum(calls),sum(units) FROM ace_usage WHERE day>?1 AND (?2='' OR user_id=?2) GROUP BY day,endpoint ORDER BY day,endpoint`, []any{sqliteDay(days), userID}, func(row scanner) (domain.BCEUsageDay, error) {
		var u domain.BCEUsageDay
		var day string
		err := row.Scan(&day, &u.Endpoint, &u.Calls, &u.Units)
		if err == nil {
			u.Day, err = time.Parse(time.DateOnly, day)
		}
		return u, err
	})
}

func (s *SQLite) AddQuotaUsage(ctx context.Context, userID, kind string, n int64) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO user_quota_usage(user_id,day,kind,used) VALUES(?1,?2,?3,max(?4,0)) ON CONFLICT(user_id,day,kind) DO UPDATE SET used=max(used+?4,0)`, userID, sqliteDay(0), kind, n)
	return err
}
func (s *SQLite) TryConsumeQuota(ctx context.Context, userID, kind string, delta, limit int64) (allowed bool, used int64, err error) {
	delta = max(delta, 0)
	day := sqliteDay(0)
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT used FROM user_quota_usage WHERE user_id=?1 AND day=?2 AND kind=?3`, userID, day, kind).Scan(&used); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if used+delta > limit {
			return nil
		}
		allowed = true
		used += delta
		_, err := sqliteExec(ctx, tx, `INSERT INTO user_quota_usage(user_id,day,kind,used) VALUES(?1,?2,?3,?4) ON CONFLICT(user_id,day,kind) DO UPDATE SET used=excluded.used`, userID, day, kind, used)
		return err
	})
	if err != nil {
		return false, 0, err
	}
	return allowed, used, nil
}
func (s *SQLite) QuotaUsageToday(ctx context.Context, userID string) (map[string]int64, error) {
	out := map[string]int64{}
	err := sqliteQuery(ctx, s.r, `SELECT kind,used FROM user_quota_usage WHERE user_id=?1 AND day=?2`, []any{userID, sqliteDay(0)}, func(row scanner) error {
		var kind string
		var used int64
		err := row.Scan(&kind, &used)
		out[kind] = used
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (s *SQLite) QuotaUsageTodayAll(ctx context.Context) (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	err := sqliteQuery(ctx, s.r, `SELECT user_id,kind,used FROM user_quota_usage WHERE day=?1`, []any{sqliteDay(0)}, func(row scanner) error {
		var userID, kind string
		var used int64
		if err := row.Scan(&userID, &kind, &used); err != nil {
			return err
		}
		if out[userID] == nil {
			out[userID] = map[string]int64{}
		}
		out[userID][kind] = used
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (s *SQLite) ResetQuotaUsage(ctx context.Context, userID string) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM user_quota_usage WHERE user_id=?1 AND day=?2`, userID, sqliteDay(0))
	return err
}

// ---- audit, announcements, settings ----

func (s *SQLite) CreateAudit(ctx context.Context, a domain.AuditEvent) error {
	raw, _ := json.Marshal(a.Metadata)
	_, err := sqliteExec(ctx, s.w, `INSERT INTO audit_events(id,actor_id,actor,action,target_type,target_id,result,metadata,created_at,team_id) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10)`, a.ID, a.ActorID, a.Actor, a.Action, a.TargetType, a.TargetID, a.Result, string(raw), a.CreatedAt, a.TeamID)
	return err
}

const (
	announcementColumns = `id,title,content,author_id,author,created_at,updated_at`
	announcementSelect  = `SELECT ` + announcementColumns + ` FROM announcements ORDER BY created_at DESC LIMIT ?1`
)

func scanAnnouncement(row scanner) (domain.Announcement, error) {
	var a domain.Announcement
	var updated sql.NullTime
	err := row.Scan(&a.ID, &a.Title, &a.Content, &a.AuthorID, &a.Author, &a.CreatedAt, &updated)
	a.UpdatedAt = nullTimePtr(updated)
	return a, mapSQLError(err)
}
func (s *SQLite) CreateAnnouncement(ctx context.Context, a domain.Announcement) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO announcements(id,title,content,author_id,author,created_at) VALUES(?1,?2,?3,?4,?5,?6)`, a.ID, a.Title, a.Content, a.AuthorID, a.Author, a.CreatedAt)
	return err
}
func (s *SQLite) ListAnnouncements(ctx context.Context, limit int) ([]domain.Announcement, error) {
	return sqliteList(ctx, s.r, announcementSelect, []any{sqliteLimit(limit)}, scanAnnouncement)
}
func (s *SQLite) LatestAnnouncement(ctx context.Context) (domain.Announcement, error) {
	return scanAnnouncement(sqliteQueryRow(ctx, s.r, announcementSelect, 1))
}
func (s *SQLite) UpdateAnnouncement(ctx context.Context, a domain.Announcement, renotify bool) (domain.Announcement, error) {
	var stored domain.Announcement
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		stored, err = scanAnnouncement(sqliteQueryRow(ctx, tx, `UPDATE announcements SET title=?2,content=?3,updated_at=?4 WHERE id=?1 RETURNING `+announcementColumns, a.ID, a.Title, a.Content, a.UpdatedAt))
		if err == nil && renotify {
			_, err = sqliteExec(ctx, tx, `DELETE FROM announcement_dismissals WHERE announcement_id=?1`, a.ID)
		}
		return err
	})
	return stored, err
}
func (s *SQLite) DeleteAnnouncement(ctx context.Context, id string) error {
	return mustAffect(sqliteExec(ctx, s.w, `DELETE FROM announcements WHERE id=?1`, id))
}
func (s *SQLite) DismissAnnouncement(ctx context.Context, userID, announcementID string) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO announcement_dismissals(user_id,announcement_id,dismissed_at) VALUES(?1,?2,?3) ON CONFLICT(user_id) DO UPDATE SET announcement_id=excluded.announcement_id,dismissed_at=excluded.dismissed_at`, userID, announcementID, time.Now())
	return err
}
func (s *SQLite) DismissedAnnouncement(ctx context.Context, userID string) (string, error) {
	id, err := scanText(sqliteQueryRow(ctx, s.r, `SELECT announcement_id FROM announcement_dismissals WHERE user_id=?1`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *SQLite) GetSettings(ctx context.Context) (map[string]string, error) {
	return s.readSettings(ctx, s.r)
}
func (s *SQLite) SetSettings(ctx context.Context, values map[string]string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for k, v := range values {
			v, err := s.sealSetting(k, v, s.encryptModelKeys)
			if err != nil {
				return err
			}
			if _, err := sqliteExec(ctx, tx, `INSERT INTO system_settings(key,value,updated_at) VALUES(?1,?2,?3) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, k, v, time.Now()); err != nil {
				return err
			}
		}
		return nil
	})
}
