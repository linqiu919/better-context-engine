package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Retrieval configuration history: one small table in every backend. The id
// and status columns are authoritative; everything else lives in data.

func settingsMatch(current, expected map[string]string) bool {
	for k, v := range expected {
		if current[k] != v {
			return false
		}
	}
	return true
}

func scanConfigRevision(row scanner) (domain.ConfigRevision, error) {
	var rev domain.ConfigRevision
	var id int64
	var status, data string
	if err := row.Scan(&id, &status, &data); err != nil {
		return rev, mapSQLError(err)
	}
	if err := json.Unmarshal([]byte(data), &rev); err != nil {
		return rev, err
	}
	rev.ID, rev.Status = id, status
	return rev, nil
}

const configRevisionSelect = `SELECT id,status,data FROM config_revisions`

func (p *Postgres) SaveConfigRevision(ctx context.Context, rev *domain.ConfigRevision, expected, values map[string]string) error {
	data, err := json.Marshal(rev)
	if err != nil {
		return err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if len(expected) > 0 || len(values) > 0 {
		// Rows may not exist yet, so row locks cannot protect the comparison.
		// Readers are not blocked.
		if _, err := tx.ExecContext(ctx, `LOCK TABLE system_settings IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		current, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !settingsMatch(current, expected) {
			return ErrConflict
		}
		for k, v := range values {
			if _, err := tx.ExecContext(ctx, `INSERT INTO system_settings(key,value,updated_at) VALUES($1,$2,now()) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, k, v); err != nil {
				return err
			}
		}
	}
	id := rev.ID
	if id == 0 {
		if err := tx.QueryRowContext(ctx, `INSERT INTO config_revisions(status,data,created_at) VALUES($1,$2,$3) RETURNING id`, rev.Status, string(data), rev.CreatedAt).Scan(&id); err != nil {
			return err
		}
	} else {
		r, err := tx.ExecContext(ctx, `UPDATE config_revisions SET status=$2,data=$3 WHERE id=$1 AND status='pending'`, id, rev.Status, string(data))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrConflict
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	rev.ID = id
	return nil
}

func readSettings(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT key,value FROM system_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (p *Postgres) ConfigRevisionByID(ctx context.Context, id int64) (domain.ConfigRevision, error) {
	return scanConfigRevision(p.db.QueryRowContext(ctx, configRevisionSelect+` WHERE id=$1`, id))
}

func (p *Postgres) ListConfigRevisions(ctx context.Context, status string, limit int) ([]domain.ConfigRevision, error) {
	rows, err := p.db.QueryContext(ctx, configRevisionSelect+` WHERE ($1='' OR status=$1) ORDER BY id DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ConfigRevision{}
	for rows.Next() {
		rev, err := scanConfigRevision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}

func (s *SQLite) SaveConfigRevision(ctx context.Context, rev *domain.ConfigRevision, expected, values map[string]string) error {
	data, err := json.Marshal(rev)
	if err != nil {
		return err
	}
	id := rev.ID
	// The single write connection serializes the comparison and the write.
	err = s.write(ctx, func(tx *sql.Tx) error {
		current, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !settingsMatch(current, expected) {
			return ErrConflict
		}
		for k, v := range values {
			if _, err := sqliteExec(ctx, tx, `INSERT INTO system_settings(key,value,updated_at) VALUES(?1,?2,?3) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, k, v, time.Now()); err != nil {
				return err
			}
		}
		if id != 0 {
			n, err := sqliteExec(ctx, tx, `UPDATE config_revisions SET status=?2,data=?3 WHERE id=?1 AND status='pending'`, id, rev.Status, string(data))
			if err == nil && n == 0 {
				err = ErrConflict
			}
			return err
		}
		return sqliteQueryRow(ctx, tx, `INSERT INTO config_revisions(status,data,created_at) VALUES(?1,?2,?3) RETURNING id`, rev.Status, string(data), rev.CreatedAt).Scan(&id)
	})
	if err != nil {
		return err
	}
	rev.ID = id
	return nil
}

func (s *SQLite) ConfigRevisionByID(ctx context.Context, id int64) (domain.ConfigRevision, error) {
	return scanConfigRevision(sqliteQueryRow(ctx, s.r, configRevisionSelect+` WHERE id=?1`, id))
}

func (s *SQLite) ListConfigRevisions(ctx context.Context, status string, limit int) ([]domain.ConfigRevision, error) {
	return sqliteList(ctx, s.r, configRevisionSelect+` WHERE (?1='' OR status=?1) ORDER BY id DESC LIMIT ?2`, []any{status, sqliteLimit(limit)}, scanConfigRevision)
}

func (m *Memory) SaveConfigRevision(_ context.Context, rev *domain.ConfigRevision, expected, values map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !settingsMatch(m.settings, expected) {
		return ErrConflict
	}
	if rev.ID != 0 && (rev.ID > int64(len(m.configRevs)) || m.configRevs[rev.ID-1].Status != domain.ConfigPending) {
		return ErrConflict
	}
	for k, v := range values {
		m.settings[k] = v
	}
	if rev.ID == 0 {
		rev.ID = int64(len(m.configRevs) + 1)
		m.configRevs = append(m.configRevs, *rev)
	} else {
		m.configRevs[rev.ID-1] = *rev
	}
	return nil
}

func (m *Memory) ConfigRevisionByID(_ context.Context, id int64) (domain.ConfigRevision, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if id < 1 || id > int64(len(m.configRevs)) {
		return domain.ConfigRevision{}, ErrNotFound
	}
	return m.configRevs[id-1], nil
}

func (m *Memory) ListConfigRevisions(_ context.Context, status string, limit int) ([]domain.ConfigRevision, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.ConfigRevision{}
	for _, rev := range slices.Backward(m.configRevs) {
		if limit > 0 && len(out) >= limit {
			break
		}
		if status == "" || rev.Status == status {
			out = append(out, rev)
		}
	}
	return out, nil
}
