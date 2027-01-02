package store

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Development rules. Like teams they are few and small, so their SQL is shared
// by Postgres and SQLite (sharedSQL). What a rule says is encrypted at rest;
// who it is for and when it applies to whom stays readable for queries.

// ruleUseDays is the window DevRule.Uses covers.
const ruleUseDays = 30

const ruleColumns = `id,scope,team_id,user_id,project_key,project,status,version,source_id,content,created_at,updated_at,updated_by,revision`

func ruleAAD(id string) string { return "dev_rule:" + id }

func (c textCipher) sealRule(id string, v domain.RuleSettings) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return c.encryptWithAAD(string(raw), ruleAAD(id))
}

func (c textCipher) openRule(id, sealed string, into *domain.RuleSettings) error {
	raw, err := c.decryptWithAAD(sealed, ruleAAD(id), false)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), into)
}

func (s sharedSQL) scanRule(row scanner) (domain.DevRule, error) {
	var r domain.DevRule
	var sealed string
	err := row.Scan(&r.ID, &r.Scope, &r.TeamID, &r.UserID, &r.ProjectKey, &r.Project, &r.Status, &r.Version, &r.SourceID, &sealed, &r.CreatedAt, &r.UpdatedAt, &r.UpdatedBy, &r.Revision, &r.Uses)
	if err != nil {
		return r, mapSQLError(err)
	}
	return r, s.cipher.openRule(r.ID, sealed, &r.RuleSettings)
}

// ruleQuery selects rules with their uses since the day in $1.
const ruleQuery = `SELECT ` + ruleColumns + `,(SELECT cast(coalesce(sum(u.uses),0) as bigint) FROM dev_rule_uses u WHERE u.rule_id=dev_rules.id AND u.day>$1) FROM dev_rules`

func (s sharedSQL) ListRules(ctx context.Context, f domain.RuleFilter) ([]domain.DevRule, error) {
	args := []any{usageDay(ruleUseDays)}
	arg := sqlArgs(&args)
	var who []string
	if f.Org {
		who = append(who, `scope='org'`)
	}
	for _, id := range f.TeamIDs {
		who = append(who, `team_id=`+arg(id))
	}
	if f.UserID != "" {
		who = append(who, `user_id=`+arg(f.UserID))
	}
	if len(who) == 0 {
		return []domain.DevRule{}, nil
	}
	query := ruleQuery + ` WHERE (` + strings.Join(who, ` OR `) + `)`
	if len(f.ProjectKeys) > 0 {
		query += ` AND (scope<>'project' OR project_key` + sqlIn(f.ProjectKeys, arg) + `)`
	}
	if f.ActiveOnly {
		query += ` AND status='active'`
	}
	return sqlList(ctx, s.conn(), query+` ORDER BY created_at,id`, args, s.scanRule)
}

func (s sharedSQL) RuleByID(ctx context.Context, id string) (domain.DevRule, error) {
	return s.scanRule(s.conn().row(ctx, ruleQuery+` WHERE id=$2`, usageDay(ruleUseDays), id))
}

func (s sharedSQL) SaveRules(ctx context.Context, rules []domain.DevRule, source *domain.RuleSource) error {
	return s.tx(ctx, func(c sqlConn) error {
		if source != nil {
			if _, err := c.exec(ctx, `INSERT INTO dev_rule_sources(id,scope,team_id,user_id,project_key,ref,path,hash,created_by,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
				ON CONFLICT(id) DO UPDATE SET hash=excluded.hash,updated_at=excluded.updated_at`,
				source.ID, source.Scope, source.TeamID, source.UserID, source.ProjectKey, source.Ref, source.Path, source.Hash, source.CreatedBy, source.UpdatedAt); err != nil {
				return err
			}
		}
		for _, r := range rules {
			if err := s.saveRule(ctx, c, r); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s sharedSQL) saveRule(ctx context.Context, c sqlConn, r domain.DevRule) error {
	sealed, err := s.cipher.sealRule(r.ID, r.RuleSettings)
	if err != nil {
		return err
	}
	if r.Version == 1 {
		_, err = c.exec(ctx, `INSERT INTO dev_rules(`+ruleColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			r.ID, r.Scope, r.TeamID, r.UserID, r.ProjectKey, r.Project, r.Status, r.Version, r.SourceID, sealed, r.CreatedAt, r.UpdatedAt, r.UpdatedBy, r.Revision+1)
	} else {
		var n int64
		n, err = c.exec(ctx, `UPDATE dev_rules SET status=$3,version=$4,source_id=$5,content=$6,updated_at=$7,updated_by=$8,revision=revision+1 WHERE id=$1 AND revision=$2`,
			r.ID, r.Revision, r.Status, r.Version, r.SourceID, sealed, r.UpdatedAt, r.UpdatedBy)
		err = orMissing(ErrConflict, n, err)
	}
	if err != nil {
		return mapSQLError(err)
	}
	if _, err := c.exec(ctx, `INSERT INTO dev_rule_versions(rule_id,version,content,changed_by,created_at) VALUES($1,$2,$3,$4,$5)`, r.ID, r.Version, sealed, r.UpdatedBy, r.UpdatedAt); err != nil {
		return mapSQLError(err)
	}
	return nil
}

func (s sharedSQL) SetRuleStatus(ctx context.Context, r domain.DevRule) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `UPDATE dev_rules SET status=$3,revision=revision+1 WHERE id=$1 AND revision=$2`, r.ID, r.Revision, r.Status)
		return orMissing(ErrConflict, n, err)
	})
}

func (s sharedSQL) DeleteRule(ctx context.Context, id string) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `DELETE FROM dev_rules WHERE id=$1`, id)
		return orMissing(ErrNotFound, n, err)
	})
}

func (s sharedSQL) RuleVersions(ctx context.Context, id string) ([]domain.RuleVersion, error) {
	return sqlList(ctx, s.conn(), `SELECT v.version,v.content,coalesce(u.username,''),v.created_at FROM dev_rule_versions v LEFT JOIN users u ON u.id=v.changed_by
		WHERE v.rule_id=$1 ORDER BY v.version DESC`, []any{id}, func(row scanner) (domain.RuleVersion, error) {
		var v domain.RuleVersion
		var sealed string
		if err := row.Scan(&v.Version, &sealed, &v.ChangedBy, &v.CreatedAt); err != nil {
			return v, err
		}
		return v, s.cipher.openRule(id, sealed, &v.RuleSettings)
	})
}

func (s sharedSQL) RecordRuleUses(ctx context.Context, ids []string) error {
	return s.tx(ctx, func(c sqlConn) error {
		for _, id := range ids {
			// A rule deleted in the meantime has nothing to count.
			if _, err := c.exec(ctx, `INSERT INTO dev_rule_uses AS u(rule_id,day,uses) SELECT id,$2,1 FROM dev_rules WHERE id=$1
				ON CONFLICT(rule_id,day) DO UPDATE SET uses=u.uses+1`, id, usageDay(0)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s sharedSQL) RuleUses(ctx context.Context, id string) (map[string]int64, error) {
	out := map[string]int64{}
	err := s.conn().rows(ctx, `SELECT day,uses FROM dev_rule_uses WHERE rule_id=$1 AND day>$2`, []any{id, usageDay(ruleUseDays)}, func(row scanner) error {
		var day string
		var n int64
		err := row.Scan(&day, &n)
		out[day] = n
		return err
	})
	return out, err
}

func (s sharedSQL) RuleSources(ctx context.Context, teamIDs []string, userID string, org bool) ([]domain.RuleSource, error) {
	args := []any{userID}
	who := `(user_id=$1 AND user_id<>'')`
	for _, id := range teamIDs {
		args = append(args, id)
		who += fmt.Sprintf(` OR team_id=$%d`, len(args))
	}
	if org {
		who += ` OR scope='org'`
	}
	return sqlList(ctx, s.conn(), `SELECT id,scope,team_id,user_id,project_key,ref,path,hash,created_by,updated_at FROM dev_rule_sources
		WHERE (`+who+`) AND EXISTS(SELECT 1 FROM dev_rules r WHERE r.source_id=dev_rule_sources.id) ORDER BY path,id`, args, func(row scanner) (domain.RuleSource, error) {
		var v domain.RuleSource
		err := row.Scan(&v.ID, &v.Scope, &v.TeamID, &v.UserID, &v.ProjectKey, &v.Ref, &v.Path, &v.Hash, &v.CreatedBy, &v.UpdatedAt)
		return v, err
	})
}

// deleteTeamRules drops what a deleted team leaves behind.
func deleteTeamRules(ctx context.Context, c sqlConn, teamID string) error {
	for _, table := range []string{"dev_rules", "dev_rule_sources"} {
		if _, err := c.exec(ctx, `DELETE FROM `+table+` WHERE team_id=$1`, teamID); err != nil {
			return err
		}
	}
	return nil
}

// ---- memory ----

type memoryRule struct {
	rule     domain.DevRule
	versions []domain.RuleVersion // oldest first
	uses     map[string]int64     // by day
}

// view fills in what is counted; callers hold m.mu.
func (r *memoryRule) view() domain.DevRule {
	v := r.rule
	for day, n := range r.uses {
		if day > usageDay(ruleUseDays) {
			v.Uses += n
		}
	}
	return v
}

func (m *Memory) ListRules(_ context.Context, f domain.RuleFilter) ([]domain.DevRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.DevRule{}
	for _, r := range m.rules {
		v := r.view()
		mine := f.Org && v.Scope == domain.RuleOrg || v.TeamID != "" && slices.Contains(f.TeamIDs, v.TeamID) || v.UserID != "" && v.UserID == f.UserID
		here := len(f.ProjectKeys) == 0 || v.Scope != domain.RuleProject || slices.Contains(f.ProjectKeys, v.ProjectKey)
		if mine && here && (!f.ActiveOnly || v.Status == domain.RuleActive) {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b domain.DevRule) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (m *Memory) RuleByID(_ context.Context, id string) (domain.DevRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if r, ok := m.rules[id]; ok {
		return r.view(), nil
	}
	return domain.DevRule{}, ErrNotFound
}

func (m *Memory) SaveRules(_ context.Context, rules []domain.DevRule, source *domain.RuleSource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rules {
		if old, ok := m.rules[r.ID]; ok != (r.Version > 1) || ok && old.rule.Revision != r.Revision {
			return ErrConflict
		}
	}
	if source != nil {
		m.ruleSources[source.ID] = *source
	}
	for _, r := range rules {
		stored := m.rules[r.ID]
		if stored == nil {
			stored = &memoryRule{uses: map[string]int64{}}
			m.rules[r.ID] = stored
		}
		r.Uses, r.Revision = 0, r.Revision+1
		stored.rule = r
		stored.versions = append(stored.versions, domain.RuleVersion{RuleSettings: r.RuleSettings, Version: r.Version, ChangedBy: r.UpdatedBy, CreatedAt: r.UpdatedAt})
	}
	return nil
}

func (m *Memory) SetRuleStatus(_ context.Context, r domain.DevRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.rules[r.ID]
	if !ok || stored.rule.Revision != r.Revision {
		return ErrConflict
	}
	stored.rule.Status = r.Status
	stored.rule.Revision++
	return nil
}

func (m *Memory) DeleteRule(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rules[id]; !ok {
		return ErrNotFound
	}
	delete(m.rules, id)
	return nil
}

func (m *Memory) RuleVersions(_ context.Context, id string) ([]domain.RuleVersion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.RuleVersion{}
	if r, ok := m.rules[id]; ok {
		out = append(out, r.versions...)
	}
	slices.Reverse(out)
	for i, v := range out {
		out[i].ChangedBy = m.users[v.ChangedBy].Username
	}
	return out, nil
}

func (m *Memory) RecordRuleUses(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		if r, ok := m.rules[id]; ok {
			r.uses[usageDay(0)]++
		}
	}
	return nil
}

func (m *Memory) RuleUses(_ context.Context, id string) (map[string]int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int64{}
	if r, ok := m.rules[id]; ok {
		for day, n := range r.uses {
			if day > usageDay(ruleUseDays) {
				out[day] = n
			}
		}
	}
	return out, nil
}

func (m *Memory) RuleSources(_ context.Context, teamIDs []string, userID string, org bool) ([]domain.RuleSource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	used := map[string]bool{}
	for _, r := range m.rules {
		used[r.rule.SourceID] = true
	}
	out := []domain.RuleSource{}
	for _, v := range m.ruleSources {
		if used[v.ID] && (v.UserID != "" && v.UserID == userID || v.TeamID != "" && slices.Contains(teamIDs, v.TeamID) || org && v.Scope == domain.RuleOrg) {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b domain.RuleSource) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

// deleteTeamRules is the counterpart of the SQL one; callers hold m.mu.
func (m *Memory) deleteTeamRules(teamID string) {
	for id, r := range m.rules {
		if r.rule.TeamID == teamID {
			delete(m.rules, id)
		}
	}
	for id, v := range m.ruleSources {
		if v.TeamID == teamID {
			delete(m.ruleSources, id)
		}
	}
}
