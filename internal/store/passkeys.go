package store

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

const passkeyColumns = `id, user_id, name, credential, created_at, last_used_at`

func scanPasskey(row scanner) (domain.Passkey, error) {
	var k domain.Passkey
	var used sql.NullTime
	err := row.Scan(&k.ID, &k.UserID, &k.Name, &k.Credential, &k.CreatedAt, &used)
	k.LastUsedAt = nullTimePtr(used)
	return k, mapSQLError(err)
}

// ---- Postgres ----

func (p *Postgres) CreatePasskey(ctx context.Context, k domain.Passkey) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO user_passkeys(id, user_id, name, credential, created_at) VALUES($1,$2,$3,$4,$5)`, k.ID, k.UserID, k.Name, k.Credential, k.CreatedAt)
	return err
}

func (p *Postgres) ListPasskeys(ctx context.Context, userID string) ([]domain.Passkey, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+passkeyColumns+` FROM user_passkeys WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Passkey{}
	for rows.Next() {
		k, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (p *Postgres) UsePasskey(ctx context.Context, id, credential string, at time.Time) error {
	return p.passkeyExec(ctx, `UPDATE user_passkeys SET credential=$2, last_used_at=$3 WHERE id=$1`, id, credential, at)
}

func (p *Postgres) DeletePasskey(ctx context.Context, userID, id string) error {
	return p.passkeyExec(ctx, `DELETE FROM user_passkeys WHERE id=$1 AND user_id=$2`, id, userID)
}

func (p *Postgres) DeleteUserPasskeys(ctx context.Context, userID string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM user_passkeys WHERE user_id=$1`, userID)
	return err
}

// passkeyExec runs a write that must hit one passkey.
func (p *Postgres) passkeyExec(ctx context.Context, query string, args ...any) error {
	r, err := p.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	return mustAffect(r.RowsAffected())
}

// ---- SQLite ----

func (s *SQLite) CreatePasskey(ctx context.Context, k domain.Passkey) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO user_passkeys(id,user_id,name,credential,created_at) VALUES(?1,?2,?3,?4,?5)`, k.ID, k.UserID, k.Name, k.Credential, k.CreatedAt)
	return err
}

func (s *SQLite) ListPasskeys(ctx context.Context, userID string) ([]domain.Passkey, error) {
	return sqliteList(ctx, s.r, `SELECT `+passkeyColumns+` FROM user_passkeys WHERE user_id=?1 ORDER BY created_at DESC`, []any{userID}, scanPasskey)
}

func (s *SQLite) UsePasskey(ctx context.Context, id, credential string, at time.Time) error {
	return mustAffect(sqliteExec(ctx, s.w, `UPDATE user_passkeys SET credential=?2, last_used_at=?3 WHERE id=?1`, id, credential, at))
}

func (s *SQLite) DeletePasskey(ctx context.Context, userID, id string) error {
	return mustAffect(sqliteExec(ctx, s.w, `DELETE FROM user_passkeys WHERE id=?1 AND user_id=?2`, id, userID))
}

func (s *SQLite) DeleteUserPasskeys(ctx context.Context, userID string) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM user_passkeys WHERE user_id=?1`, userID)
	return err
}

// ---- memory ----

func (m *Memory) CreatePasskey(_ context.Context, k domain.Passkey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.passkeys[k.ID]; ok {
		return ErrConflict
	}
	m.passkeys[k.ID] = k
	return nil
}

func (m *Memory) ListPasskeys(_ context.Context, userID string) ([]domain.Passkey, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Passkey{}
	for _, k := range m.passkeys {
		if k.UserID == userID {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) UsePasskey(_ context.Context, id, credential string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.passkeys[id]
	if !ok {
		return ErrNotFound
	}
	k.Credential, k.LastUsedAt = credential, &at
	m.passkeys[id] = k
	return nil
}

func (m *Memory) DeletePasskey(_ context.Context, userID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.passkeys[id]; !ok || k.UserID != userID {
		return ErrNotFound
	}
	delete(m.passkeys, id)
	return nil
}

func (m *Memory) DeleteUserPasskeys(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, k := range m.passkeys {
		if k.UserID == userID {
			delete(m.passkeys, id)
		}
	}
	return nil
}
