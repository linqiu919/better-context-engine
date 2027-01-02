package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Teams use small tables whose SQL is the same in Postgres and SQLite, so it is
// written once: sharedSQL gives both stores the methods, and a sqlConn takes
// $1-style parameters whatever the database.

type sqlConn interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	row(ctx context.Context, query string, args ...any) scanner
	rows(ctx context.Context, query string, args []any, scan func(scanner) error) error
}

type sharedSQL struct {
	cipher textCipher
	conn func() sqlConn // for reads
	tx   func(context.Context, func(sqlConn) error) error
}

type pgConn struct{ c sqliteConn }

func (p pgConn) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := p.c.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p pgConn) row(ctx context.Context, query string, args ...any) scanner {
	return p.c.QueryRowContext(ctx, query, args...)
}

func (p pgConn) rows(ctx context.Context, query string, args []any, scan func(scanner) error) error {
	rows, err := p.c.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (p *Postgres) sharedTx(ctx context.Context, fn func(sqlConn) error) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(pgConn{tx}); err != nil {
		return err
	}
	return tx.Commit()
}

type liteConn struct{ c sqliteConn }

func liteQuery(query string) string { return strings.ReplaceAll(query, "$", "?") }

func (l liteConn) exec(ctx context.Context, query string, args ...any) (int64, error) {
	return sqliteExec(ctx, l.c, liteQuery(query), args...)
}

func (l liteConn) row(ctx context.Context, query string, args ...any) scanner {
	return sqliteQueryRow(ctx, l.c, liteQuery(query), args...)
}

func (l liteConn) rows(ctx context.Context, query string, args []any, scan func(scanner) error) error {
	return sqliteQuery(ctx, l.c, liteQuery(query), args, scan)
}

func sqlList[T any](ctx context.Context, c sqlConn, query string, args []any, scan func(scanner) (T, error)) ([]T, error) {
	out := []T{}
	err := c.rows(ctx, query, args, func(row scanner) error {
		v, err := scan(row)
		if err == nil {
			out = append(out, v)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// orMissing turns a write that changed nothing into missing.
func orMissing(missing error, n int64, err error) error {
	if err == nil && n == 0 {
		return missing
	}
	return err
}

// ---- audit ----

const auditSelect = `SELECT id,actor_id,actor,action,target_type,target_id,result,metadata,created_at,team_id FROM audit_events`

func scanAudit(row scanner) (domain.AuditEvent, error) {
	var a domain.AuditEvent
	var raw []byte
	err := row.Scan(&a.ID, &a.ActorID, &a.Actor, &a.Action, &a.TargetType, &a.TargetID, &a.Result, &raw, &a.CreatedAt, &a.TeamID)
	_ = json.Unmarshal(raw, &a.Metadata)
	return a, err
}

const (
	// AuditDaysKey is the setting for how many days events are kept.
	AuditDaysKey = "audit_days"
	AuditMinDays = 30
	AuditMaxDays = 3650
	auditDays    = 180
)

func AuditDays(values map[string]string) int {
	if n, err := strconv.Atoi(values[AuditDaysKey]); err == nil && n >= AuditMinDays {
		return n
	}
	return auditDays
}

func likePart(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(s)) + "%"
}

func (s sharedSQL) ListAudit(ctx context.Context, f domain.AuditFilter) ([]domain.AuditEvent, error) {
	where, args := []string{}, []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.TeamID != "" {
		where = append(where, `team_id=`+arg(f.TeamID)+` AND team_id<>''`)
	}
	if len(f.Actions) > 0 {
		match := make([]string, len(f.Actions))
		for i, prefix := range f.Actions {
			match[i] = `substr(action,1,` + strconv.Itoa(len(prefix)) + `)=` + arg(prefix)
		}
		where = append(where, `(`+strings.Join(match, ` OR `)+`)`)
	}
	if f.Result != "" {
		where = append(where, `result=`+arg(f.Result))
	}
	if f.Failed {
		where = append(where, `result<>'success'`)
	}
	if f.Query != "" {
		part := arg(likePart(f.Query))
		where = append(where, `(lower(actor) LIKE `+part+` ESCAPE '\' OR lower(CAST(metadata AS text)) LIKE `+part+` ESCAPE '\' OR target_id=`+arg(f.Query)+`)`)
	}
	if !f.Since.IsZero() {
		where = append(where, `created_at>=`+arg(f.Since))
	}
	if !f.Until.IsZero() {
		where = append(where, `created_at<`+arg(f.Until))
	}
	if f.BeforeID != "" {
		where = append(where, `(created_at,id)<(`+arg(f.BeforeTime)+`,`+arg(f.BeforeID)+`)`)
	}
	query := auditSelect
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, ` AND `)
	}
	return sqlList(ctx, s.conn(), query+` ORDER BY created_at DESC,id DESC LIMIT `+arg(f.Limit), args, scanAudit)
}

// ---- users ----

func (s sharedSQL) TouchUser(ctx context.Context, id string, at time.Time) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `UPDATE users SET last_active_at=$2 WHERE id=$1`, id, at)
		return orMissing(ErrNotFound, n, err)
	})
}

// ---- teams and members ----

const teamSelect = `SELECT t.id,t.org_id,t.name,t.storage_limit_mb,t.share_review,t.created_at,
	coalesce((SELECT m.role FROM team_members m WHERE m.team_id=t.id AND m.user_id=$1),''),
	coalesce(o.user_id,''),coalesce(u.username,''),
	(SELECT count(*) FROM team_members m WHERE m.team_id=t.id),
	(SELECT count(*) FROM managed_projects p WHERE p.team_id=t.id)
	FROM teams t LEFT JOIN team_members o ON o.team_id=t.id AND o.role='owner' LEFT JOIN users u ON u.id=o.user_id`

func scanTeam(row scanner) (domain.Team, error) {
	var t domain.Team
	err := row.Scan(&t.ID, &t.OrgID, &t.Name, &t.StorageLimitMB, &t.ShareReview, &t.CreatedAt, &t.Role, &t.OwnerID, &t.OwnerName, &t.Members, &t.Projects)
	return t, mapSQLError(err)
}

func (s sharedSQL) CreateTeam(ctx context.Context, t domain.Team, ownerID string) error {
	return s.tx(ctx, func(c sqlConn) error {
		if _, err := c.exec(ctx, `INSERT INTO teams(id,org_id,name,storage_limit_mb,created_at) VALUES($1,$2,$3,$4,$5)`, t.ID, t.OrgID, t.Name, t.StorageLimitMB, t.CreatedAt); err != nil {
			return err
		}
		_, err := c.exec(ctx, `INSERT INTO team_members(team_id,user_id,role,joined_at) VALUES($1,$2,'owner',$3)`, t.ID, ownerID, t.CreatedAt)
		return err
	})
}

func (s sharedSQL) UpdateTeam(ctx context.Context, t domain.Team) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `UPDATE teams SET name=$2,storage_limit_mb=$3,share_review=$4 WHERE id=$1`, t.ID, t.Name, t.StorageLimitMB, t.ShareReview)
		return orMissing(ErrNotFound, n, err)
	})
}

func (s sharedSQL) DeleteTeam(ctx context.Context, id string) error {
	return s.tx(ctx, func(c sqlConn) error {
		var projects int
		if err := c.row(ctx, `SELECT count(*) FROM managed_projects WHERE team_id=$1`, id).Scan(&projects); err != nil {
			return err
		}
		if projects > 0 {
			return ErrConflict
		}
		n, err := c.exec(ctx, `DELETE FROM teams WHERE id=$1`, id)
		if err = orMissing(ErrNotFound, n, err); err != nil {
			return err
		}
		if _, err := c.exec(ctx, `UPDATE api_tokens SET revoked_at=$2 WHERE team_id=$1 AND revoked_at IS NULL`, id, time.Now()); err != nil {
			return err
		}
		if _, err = c.exec(ctx, `DELETE FROM team_usage WHERE team_id=$1`, id); err != nil {
			return err
		}
		if _, err = c.exec(ctx, `DELETE FROM project_usage WHERE owner_id=$1`, id); err != nil {
			return err
		}
		if err := deleteTeamRules(ctx, c, id); err != nil {
			return err
		}
		return deleteTeamMemories(ctx, c, id)
	})
}

func (s sharedSQL) TeamByID(ctx context.Context, id, userID string) (domain.Team, error) {
	return scanTeam(s.conn().row(ctx, teamSelect+` WHERE t.id=$2`, userID, id))
}

func (s sharedSQL) ListTeams(ctx context.Context, userID string, all bool) ([]domain.Team, error) {
	filter := ` WHERE EXISTS(SELECT 1 FROM team_members m WHERE m.team_id=t.id AND m.user_id=$1)`
	if all {
		filter = ``
	}
	return sqlList(ctx, s.conn(), teamSelect+filter+` ORDER BY t.created_at,t.id`, []any{userID}, scanTeam)
}

func (s sharedSQL) TeamRole(ctx context.Context, teamID, userID string) (string, error) {
	role, err := scanText(s.conn().row(ctx, `SELECT role FROM team_members WHERE team_id=$1 AND user_id=$2`, teamID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return role, err
}

func (s sharedSQL) ListTeamMembers(ctx context.Context, teamID string) ([]domain.TeamUser, error) {
	return sqlList(ctx, s.conn(), `SELECT u.id,u.username,u.email,u.avatar_url,u.disabled,m.role,m.joined_at,u.last_active_at
		FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=$1
		ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END,m.joined_at,u.id`, []any{teamID}, func(row scanner) (domain.TeamUser, error) {
		var m domain.TeamUser
		err := row.Scan(&m.UserID, &m.Username, &m.Email, &m.AvatarURL, &m.Disabled, &m.Role, &m.JoinedAt, &m.LastActiveAt)
		return m, err
	})
}

func (s sharedSQL) SetTeamMember(ctx context.Context, teamID, userID, role string) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `INSERT INTO team_members AS m(team_id,user_id,role,joined_at) VALUES($1,$2,$3,$4)
			ON CONFLICT(team_id,user_id) DO UPDATE SET role=excluded.role WHERE m.role<>'owner'`, teamID, userID, role, time.Now())
		if err = orMissing(ErrConflict, n, err); err != nil || role != domain.TeamMember {
			return err
		}
		return withdrawInvites(ctx, c, teamID, userID)
	})
}

// withdrawInvites ends what someone who no longer manages the team sent.
func withdrawInvites(ctx context.Context, c sqlConn, teamID, userID string) error {
	_, err := c.exec(ctx, `DELETE FROM team_invites WHERE team_id=$1 AND created_by=$2 AND used_at IS NULL`, teamID, userID)
	return err
}

func (s sharedSQL) RemoveTeamMember(ctx context.Context, teamID, userID string) error {
	return s.tx(ctx, func(c sqlConn) error {
		role, err := scanText(c.row(ctx, `SELECT role FROM team_members WHERE team_id=$1 AND user_id=$2`, teamID, userID))
		if err != nil {
			return mapSQLError(err)
		}
		if role == domain.TeamOwner {
			return ErrConflict
		}
		n, err := c.exec(ctx, `DELETE FROM team_members WHERE team_id=$1 AND user_id=$2 AND role<>'owner'`, teamID, userID)
		if err = orMissing(ErrConflict, n, err); err != nil {
			return err
		}
		return withdrawInvites(ctx, c, teamID, userID)
	})
}

func (s sharedSQL) TransferTeam(ctx context.Context, teamID, userID string) error {
	return s.tx(ctx, func(c sqlConn) error {
		// Only an owner may invite administrators.
		if _, err := c.exec(ctx, `DELETE FROM team_invites WHERE team_id=$1 AND role='admin' AND used_at IS NULL
			AND created_by IN (SELECT user_id FROM team_members WHERE team_id=$1 AND role='owner' AND user_id<>$2)`, teamID, userID); err != nil {
			return err
		}
		n, err := c.exec(ctx, `UPDATE team_members SET role='admin' WHERE team_id=$1 AND role='owner'`, teamID)
		if err = orMissing(ErrNotFound, n, err); err != nil {
			return err
		}
		_, err = c.exec(ctx, `INSERT INTO team_members(team_id,user_id,role,joined_at) VALUES($1,$2,'owner',$3)
			ON CONFLICT(team_id,user_id) DO UPDATE SET role=excluded.role`, teamID, userID, time.Now())
		return err
	})
}

// ---- invitations ----

const inviteSelect = `SELECT id,team_id,token_hash,email,role,created_by,created_at,expires_at,used_at FROM team_invites`

func scanInvite(row scanner) (domain.TeamInvite, error) {
	var v domain.TeamInvite
	var used sql.NullTime
	err := row.Scan(&v.ID, &v.TeamID, &v.TokenHash, &v.Email, &v.Role, &v.CreatedBy, &v.CreatedAt, &v.ExpiresAt, &used)
	v.UsedAt = nullTimePtr(used)
	return v, mapSQLError(err)
}

func (s sharedSQL) CreateTeamInvite(ctx context.Context, v domain.TeamInvite) error {
	return s.tx(ctx, func(c sqlConn) error {
		_, err := c.exec(ctx, `INSERT INTO team_invites(id,team_id,token_hash,email,role,created_by,created_at,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
			v.ID, v.TeamID, v.TokenHash, v.Email, v.Role, v.CreatedBy, v.CreatedAt, v.ExpiresAt)
		return err
	})
}

func (s sharedSQL) ListTeamInvites(ctx context.Context, teamID string) ([]domain.TeamInvite, error) {
	return sqlList(ctx, s.conn(), inviteSelect+` WHERE team_id=$1 AND used_at IS NULL ORDER BY created_at DESC,id`, []any{teamID}, scanInvite)
}

func (s sharedSQL) DeleteTeamInvite(ctx context.Context, teamID, id string) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `DELETE FROM team_invites WHERE team_id=$1 AND id=$2 AND used_at IS NULL`, teamID, id)
		return orMissing(ErrNotFound, n, err)
	})
}

func (s sharedSQL) TeamInviteByHash(ctx context.Context, hash string) (domain.TeamInvite, error) {
	return scanInvite(s.conn().row(ctx, inviteSelect+` WHERE token_hash=$1`, hash))
}

func (s sharedSQL) AcceptTeamInvite(ctx context.Context, id, userID string) error {
	now := time.Now()
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `UPDATE team_invites SET used_at=$2,used_by=$3 WHERE id=$1 AND used_at IS NULL AND expires_at>$2`, id, now, userID)
		if err = orMissing(ErrConflict, n, err); err != nil {
			return err
		}
		_, err = c.exec(ctx, `INSERT INTO team_members(team_id,user_id,role,joined_at) SELECT team_id,$2,role,used_at FROM team_invites WHERE id=$1
			ON CONFLICT(team_id,user_id) DO NOTHING`, id, userID)
		return err
	})
}

// ---- repositories ----

func (s sharedSQL) CreateTeamRepo(ctx context.Context, r domain.TeamRepo) error {
	return s.tx(ctx, func(c sqlConn) error {
		if _, err := c.exec(ctx, `INSERT INTO team_repos(id,team_id,name,created_at) VALUES($1,$2,$3,$4)`, r.ID, r.TeamID, r.Name, r.CreatedAt); err != nil {
			return err
		}
		for _, k := range r.Keys {
			if err := insertRepoKey(ctx, c, r.TeamID, r.ID, k); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertRepoKey(ctx context.Context, c sqlConn, teamID, repoID string, k domain.TeamRepoKey) error {
	n, err := c.exec(ctx, `INSERT INTO team_repo_keys(team_id,repo_key,repo_id,label) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, teamID, k.Key, repoID, k.Label)
	return orMissing(ErrConflict, n, err)
}

func (s sharedSQL) ListTeamRepos(ctx context.Context, teamID string) ([]domain.TeamRepo, error) {
	repos, err := sqlList(ctx, s.conn(), `SELECT id,team_id,name,created_at FROM team_repos WHERE team_id=$1 ORDER BY created_at DESC,id`, []any{teamID}, func(row scanner) (domain.TeamRepo, error) {
		r := domain.TeamRepo{Keys: []domain.TeamRepoKey{}}
		err := row.Scan(&r.ID, &r.TeamID, &r.Name, &r.CreatedAt)
		return r, err
	})
	if err != nil || len(repos) == 0 {
		return repos, err
	}
	err = s.conn().rows(ctx, `SELECT repo_id,repo_key,label FROM team_repo_keys WHERE team_id=$1 ORDER BY label,repo_key`, []any{teamID}, func(row scanner) error {
		var id string
		var k domain.TeamRepoKey
		if err := row.Scan(&id, &k.Key, &k.Label); err != nil {
			return err
		}
		if i := slices.IndexFunc(repos, func(r domain.TeamRepo) bool { return r.ID == id }); i >= 0 {
			repos[i].Keys = append(repos[i].Keys, k)
		}
		return nil
	})
	return repos, err
}

func (s sharedSQL) DeleteTeamRepo(ctx context.Context, teamID, id string) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `DELETE FROM team_repos WHERE team_id=$1 AND id=$2`, teamID, id)
		return orMissing(ErrNotFound, n, err)
	})
}

func (s sharedSQL) AddTeamRepoKey(ctx context.Context, teamID, repoID string, k domain.TeamRepoKey) error {
	return s.tx(ctx, func(c sqlConn) error {
		if _, err := scanText(c.row(ctx, `SELECT id FROM team_repos WHERE team_id=$1 AND id=$2`, teamID, repoID)); err != nil {
			return mapSQLError(err)
		}
		return insertRepoKey(ctx, c, teamID, repoID, k)
	})
}

func (s sharedSQL) TeamForRepo(ctx context.Context, userID, repoKey string) (string, error) {
	id, err := scanText(s.conn().row(ctx, `SELECT t.id FROM team_repo_keys k JOIN teams t ON t.id=k.team_id
		JOIN team_members m ON m.team_id=k.team_id AND m.user_id=$1 WHERE k.repo_key=$2 ORDER BY t.created_at,t.id LIMIT 1`, userID, repoKey))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ---- projects and usage ----

func (s sharedSQL) MoveManagedProject(ctx context.Context, id, ownerID, teamID string) error {
	return s.tx(ctx, func(c sqlConn) error {
		var taken int
		err := c.row(ctx, `SELECT (SELECT count(*) FROM managed_projects o WHERE o.id<>m.id AND o.name=m.name AND o.branch=m.branch
			AND (o.owner_id=$2 OR (o.team_id=$3 AND o.team_id<>''))) FROM managed_projects m WHERE m.id=$1`, id, ownerID, teamID).Scan(&taken)
		if err != nil {
			return mapSQLError(err)
		}
		if taken > 0 {
			return ErrConflict
		}
		_, err = c.exec(ctx, `UPDATE managed_projects SET owner_id=$2,team_id=$3 WHERE id=$1`, id, ownerID, teamID)
		return err
	})
}

func usageDay(ago int) string {
	return QuotaDay(time.Now()).AddDate(0, 0, -ago).Format(time.DateOnly)
}

func (s sharedSQL) RecordProjectUsage(ctx context.Context, ownerID, project string) error {
	return s.tx(ctx, func(c sqlConn) error {
		_, err := c.exec(ctx, `INSERT INTO project_usage AS u(owner_id,project,day,calls) VALUES($1,$2,$3,1)
			ON CONFLICT(owner_id,project,day) DO UPDATE SET calls=u.calls+1`, ownerID, project, usageDay(0))
		return err
	})
}

func (s sharedSQL) ProjectUsage(ctx context.Context, ownerID, project string, days int) ([]domain.ProjectUsageDay, error) {
	return sqlList(ctx, s.conn(), `SELECT project,day,calls FROM project_usage WHERE owner_id=$1 AND ($2='' OR project=$2) AND day>$3
		ORDER BY day,project`, []any{ownerID, project, usageDay(days)}, func(row scanner) (domain.ProjectUsageDay, error) {
		var u domain.ProjectUsageDay
		err := row.Scan(&u.Project, &u.Day, &u.Count)
		return u, err
	})
}

func (s sharedSQL) RecordTeamUsage(ctx context.Context, teamID, userID, endpoint string) error {
	return s.tx(ctx, func(c sqlConn) error {
		_, err := c.exec(ctx, `INSERT INTO team_usage AS u(team_id,user_id,day,endpoint,calls) VALUES($1,$2,$3,$4,1)
			ON CONFLICT(team_id,day,user_id,endpoint) DO UPDATE SET calls=u.calls+1`, teamID, userID, usageDay(0), endpoint)
		return err
	})
}

func (s sharedSQL) TeamUsage(ctx context.Context, teamID string, days int) ([]domain.TeamUsageRow, error) {
	return sqlList(ctx, s.conn(), `SELECT t.day,t.user_id,coalesce(u.username,''),t.endpoint,t.calls FROM team_usage t LEFT JOIN users u ON u.id=t.user_id
		WHERE t.team_id=$1 AND t.day>$2 ORDER BY t.day,t.user_id,t.endpoint`, []any{teamID, usageDay(days)}, func(row scanner) (domain.TeamUsageRow, error) {
		var u domain.TeamUsageRow
		err := row.Scan(&u.Day, &u.UserID, &u.Username, &u.Endpoint, &u.Count)
		return u, err
	})
}

// ---- memory ----

type memoryTeam struct {
	team    domain.Team
	members map[string]domain.TeamUser // user ID -> role and join time
	invites map[string]domain.TeamInvite
	repos   map[string]domain.TeamRepo
	usage   map[domain.TeamUsageRow]int64 // row without its count
}

// memoryTeamView fills what the SQL stores join in; callers hold m.mu.
func (m *Memory) memoryTeamView(t *memoryTeam, userID string) domain.Team {
	v := t.team
	v.Role, v.Members = t.members[userID].Role, len(t.members)
	for id, member := range t.members {
		if member.Role == domain.TeamOwner {
			v.OwnerID, v.OwnerName = id, m.users[id].Username
		}
	}
	for _, p := range m.managed {
		if p.TeamID == v.ID {
			v.Projects++
		}
	}
	return v
}

func compareTeams(a, b domain.Team) int {
	return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
}

// changeTeam runs fn on a team under the write lock.
func (m *Memory) changeTeam(id string, fn func(*memoryTeam) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[id]
	if !ok {
		return ErrNotFound
	}
	return fn(t)
}

func (m *Memory) CreateTeam(_ context.Context, t domain.Team, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.teams[t.ID] = &memoryTeam{team: t, invites: map[string]domain.TeamInvite{}, repos: map[string]domain.TeamRepo{}, usage: map[domain.TeamUsageRow]int64{},
		members: map[string]domain.TeamUser{ownerID: {UserID: ownerID, Role: domain.TeamOwner, JoinedAt: t.CreatedAt}}}
	return nil
}

func (m *Memory) UpdateTeam(_ context.Context, t domain.Team) error {
	return m.changeTeam(t.ID, func(mt *memoryTeam) error {
		mt.team.Name, mt.team.StorageLimitMB, mt.team.ShareReview = t.Name, t.StorageLimitMB, t.ShareReview
		return nil
	})
}

func (m *Memory) DeleteTeam(_ context.Context, id string) error {
	return m.changeTeam(id, func(*memoryTeam) error {
		for _, p := range m.managed {
			if p.TeamID == id {
				return ErrConflict
			}
		}
		delete(m.teams, id)
		maps.DeleteFunc(m.projectUsage, func(key [3]string, _ int64) bool { return key[0] == id })
	m.deleteTeamRules(id)
		m.deleteTeamMemories(id)
		now := time.Now()
		for key, t := range m.apiTokens {
			if t.TeamID == id && t.RevokedAt == nil {
				t.RevokedAt = &now
				m.apiTokens[key] = t
			}
		}
		return nil
	})
}

func (m *Memory) TeamByID(_ context.Context, id, userID string) (domain.Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.teams[id]
	if !ok {
		return domain.Team{}, ErrNotFound
	}
	return m.memoryTeamView(t, userID), nil
}

func (m *Memory) ListTeams(_ context.Context, userID string, all bool) ([]domain.Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Team{}
	for _, t := range m.teams {
		if v := m.memoryTeamView(t, userID); all || v.Role != "" {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, compareTeams)
	return out, nil
}

func (m *Memory) TeamRole(_ context.Context, teamID, userID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if t, ok := m.teams[teamID]; ok {
		return t.members[userID].Role, nil
	}
	return "", nil
}

func (m *Memory) ListTeamMembers(_ context.Context, teamID string) ([]domain.TeamUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.TeamUser{}
	if t, ok := m.teams[teamID]; ok {
		for id, member := range t.members {
			u := m.users[id]
			member.Username, member.Email, member.AvatarURL, member.Disabled, member.LastActiveAt = u.Username, u.Email, u.AvatarURL, u.Disabled, u.LastActiveAt
			out = append(out, member)
		}
	}
	rank := func(role string) int {
		return slices.Index([]string{domain.TeamOwner, domain.TeamAdmin, domain.TeamMember}, role)
	}
	slices.SortFunc(out, func(a, b domain.TeamUser) int {
		return cmp.Or(rank(a.Role)-rank(b.Role), a.JoinedAt.Compare(b.JoinedAt), strings.Compare(a.UserID, b.UserID))
	})
	return out, nil
}

func (m *Memory) SetTeamMember(_ context.Context, teamID, userID, role string) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		member, ok := t.members[userID]
		if member.Role == domain.TeamOwner {
			return ErrConflict
		}
		if !ok {
			member = domain.TeamUser{UserID: userID, JoinedAt: time.Now()}
		}
		member.Role = role
		t.members[userID] = member
		if role == domain.TeamMember {
			t.withdrawInvites(userID, false)
		}
		return nil
	})
}

func (m *Memory) RemoveTeamMember(_ context.Context, teamID, userID string) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		member, ok := t.members[userID]
		if !ok {
			return ErrNotFound
		}
		if member.Role == domain.TeamOwner {
			return ErrConflict
		}
		delete(t.members, userID)
		t.withdrawInvites(userID, false)
		return nil
	})
}

func (t *memoryTeam) withdrawInvites(userID string, adminsOnly bool) {
	maps.DeleteFunc(t.invites, func(_ string, v domain.TeamInvite) bool {
		return v.CreatedBy == userID && v.UsedAt == nil && (!adminsOnly || v.Role == domain.TeamAdmin)
	})
}

func (m *Memory) TransferTeam(_ context.Context, teamID, userID string) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		for id, member := range t.members {
			if member.Role == domain.TeamOwner && id != userID {
				member.Role = domain.TeamAdmin
				t.members[id] = member
				t.withdrawInvites(id, true)
			}
		}
		member, ok := t.members[userID]
		if !ok {
			member = domain.TeamUser{UserID: userID, JoinedAt: time.Now()}
		}
		member.Role = domain.TeamOwner
		t.members[userID] = member
		return nil
	})
}

func (m *Memory) CreateTeamInvite(_ context.Context, v domain.TeamInvite) error {
	return m.changeTeam(v.TeamID, func(t *memoryTeam) error {
		t.invites[v.ID] = v
		return nil
	})
}

func (m *Memory) ListTeamInvites(_ context.Context, teamID string) ([]domain.TeamInvite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.TeamInvite{}
	if t, ok := m.teams[teamID]; ok {
		for _, v := range t.invites {
			if v.UsedAt == nil {
				out = append(out, v)
			}
		}
	}
	slices.SortFunc(out, func(a, b domain.TeamInvite) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (m *Memory) DeleteTeamInvite(_ context.Context, teamID, id string) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		if v, ok := t.invites[id]; !ok || v.UsedAt != nil {
			return ErrNotFound
		}
		delete(t.invites, id)
		return nil
	})
}

func (m *Memory) TeamInviteByHash(_ context.Context, hash string) (domain.TeamInvite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.teams {
		for _, v := range t.invites {
			if v.TokenHash == hash {
				return v, nil
			}
		}
	}
	return domain.TeamInvite{}, ErrNotFound
}

func (m *Memory) AcceptTeamInvite(_ context.Context, id, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, t := range m.teams {
		v, ok := t.invites[id]
		if !ok {
			continue
		}
		if v.UsedAt != nil || !v.ExpiresAt.After(now) {
			return ErrConflict
		}
		v.UsedAt = &now
		t.invites[id] = v
		if _, member := t.members[userID]; !member {
			t.members[userID] = domain.TeamUser{UserID: userID, Role: v.Role, JoinedAt: now}
		}
		return nil
	}
	return ErrConflict
}

func (t *memoryTeam) hasRepoKey(key string) bool {
	for _, r := range t.repos {
		if slices.ContainsFunc(r.Keys, func(k domain.TeamRepoKey) bool { return k.Key == key }) {
			return true
		}
	}
	return false
}

func (m *Memory) CreateTeamRepo(_ context.Context, r domain.TeamRepo) error {
	return m.changeTeam(r.TeamID, func(t *memoryTeam) error {
		for _, k := range r.Keys {
			if t.hasRepoKey(k.Key) {
				return ErrConflict
			}
		}
		r.Keys = slices.Clone(r.Keys)
		t.repos[r.ID] = r
		return nil
	})
}

func (m *Memory) ListTeamRepos(_ context.Context, teamID string) ([]domain.TeamRepo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.TeamRepo{}
	if t, ok := m.teams[teamID]; ok {
		for _, r := range t.repos {
			r.Keys = slices.Clone(r.Keys)
			slices.SortFunc(r.Keys, func(a, b domain.TeamRepoKey) int {
				return cmp.Or(strings.Compare(a.Label, b.Label), strings.Compare(a.Key, b.Key))
			})
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b domain.TeamRepo) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (m *Memory) DeleteTeamRepo(_ context.Context, teamID, id string) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		if _, ok := t.repos[id]; !ok {
			return ErrNotFound
		}
		delete(t.repos, id)
		return nil
	})
}

func (m *Memory) AddTeamRepoKey(_ context.Context, teamID, repoID string, k domain.TeamRepoKey) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		r, ok := t.repos[repoID]
		if !ok {
			return ErrNotFound
		}
		if t.hasRepoKey(k.Key) {
			return ErrConflict
		}
		r.Keys = append(slices.Clone(r.Keys), k)
		t.repos[repoID] = r
		return nil
	})
}

func (m *Memory) TeamForRepo(_ context.Context, userID, repoKey string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var found []domain.Team
	for _, t := range m.teams {
		if _, member := t.members[userID]; member && t.hasRepoKey(repoKey) {
			found = append(found, t.team)
		}
	}
	if len(found) == 0 {
		return "", nil
	}
	return slices.MinFunc(found, compareTeams).ID, nil
}

func (m *Memory) MoveManagedProject(_ context.Context, id, ownerID, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.managed[id]
	if !ok {
		return ErrNotFound
	}
	p.OwnerID, p.TeamID = ownerID, teamID
	if m.managedTaken(p) {
		return ErrConflict
	}
	m.managed[id] = p
	return nil
}

func (m *Memory) RecordProjectUsage(_ context.Context, ownerID, project string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.projectUsage[[3]string{ownerID, project, usageDay(0)}]++
	return nil
}

func (m *Memory) ProjectUsage(_ context.Context, ownerID, project string, days int) ([]domain.ProjectUsageDay, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.ProjectUsageDay{}
	for key, n := range m.projectUsage {
		if key[0] == ownerID && (project == "" || key[1] == project) && key[2] > usageDay(days) {
			out = append(out, domain.ProjectUsageDay{Project: key[1], Day: key[2], Count: n})
		}
	}
	slices.SortFunc(out, func(a, b domain.ProjectUsageDay) int {
		return cmp.Or(strings.Compare(a.Day, b.Day), strings.Compare(a.Project, b.Project))
	})
	return out, nil
}

func (m *Memory) RecordTeamUsage(_ context.Context, teamID, userID, endpoint string) error {
	return m.changeTeam(teamID, func(t *memoryTeam) error {
		t.usage[domain.TeamUsageRow{Day: usageDay(0), UserID: userID, Endpoint: endpoint}]++
		return nil
	})
}

func (m *Memory) TeamUsage(_ context.Context, teamID string, days int) ([]domain.TeamUsageRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.TeamUsageRow{}
	if t, ok := m.teams[teamID]; ok {
		for row, n := range t.usage {
			if row.Day > usageDay(days) {
				row.Username, row.Count = m.users[row.UserID].Username, n
				out = append(out, row)
			}
		}
	}
	slices.SortFunc(out, func(a, b domain.TeamUsageRow) int {
		return cmp.Or(strings.Compare(a.Day, b.Day), strings.Compare(a.UserID, b.UserID), strings.Compare(a.Endpoint, b.Endpoint))
	})
	return out, nil
}

func (m *Memory) ListAudit(_ context.Context, f domain.AuditFilter) ([]domain.AuditEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	query := strings.ToLower(f.Query)
	out := []domain.AuditEvent{}
	for _, e := range m.audit {
		raw, _ := json.Marshal(e.Metadata)
		if f.TeamID != "" && e.TeamID != f.TeamID || f.Result != "" && e.Result != f.Result || f.Failed && e.Result == "success" ||
			!f.Since.IsZero() && e.CreatedAt.Before(f.Since) || !f.Until.IsZero() && !e.CreatedAt.Before(f.Until) ||
			f.BeforeID != "" && cmp.Or(e.CreatedAt.Compare(f.BeforeTime), strings.Compare(e.ID, f.BeforeID)) >= 0 ||
			len(f.Actions) > 0 && !slices.ContainsFunc(f.Actions, func(p string) bool { return strings.HasPrefix(e.Action, p) }) ||
			query != "" && e.TargetID != f.Query && !strings.Contains(strings.ToLower(e.Actor), query) && !strings.Contains(strings.ToLower(string(raw)), query) {
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b domain.AuditEvent) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	return out[:min(f.Limit, len(out))], nil
}
