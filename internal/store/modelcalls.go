package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// The model call log. Contents live in a table of their own, because they are
// large, encrypted and kept for a shorter time than the calls.

const (
	modelCallColumns = `id,operation_id,attempt,kind,purpose,model,host,user_id,project,shared_with,items,dimensions,input_tokens,output_tokens,duration_ms,status,http_status,error,created_at,reasoning_tokens,cached_tokens,cost`
	modelCallSelect  = `SELECT ` + modelCallColumns + `,EXISTS(SELECT 1 FROM model_call_bodies b WHERE b.call_id=model_calls.id) FROM model_calls`
	modelCallSums    = `SELECT count(*),coalesce(sum(input_tokens),0),coalesce(sum(output_tokens),0),coalesce(sum(reasoning_tokens),0),coalesce(sum(cached_tokens),0),count(cost),sum(cost) FROM model_calls`

	// memoryModelCalls is how many calls the in-memory store keeps.
	memoryModelCalls = 2000
	// sqliteCallBytes is a rough row size, indexes included: SQLite cannot
	// tell how much space a table takes.
	sqliteCallBytes = 600
)

func modelCallAAD(id string) string { return "model_call:" + id }

func modelCallArgs(c domain.ModelCall) []any {
	return []any{c.ID, c.OperationID, c.Attempt, c.Kind, c.Purpose, c.Model, c.Host, c.UserID, c.Project, strings.Join(c.SharedWith, ","),
		c.Items, c.Dimensions, c.InputTokens, c.OutputTokens, c.DurationMS, c.Status, c.HTTPStatus, c.Error, c.CreatedAt, c.ReasoningTokens, c.CachedTokens, c.Cost}
}

func scanModelCall(row scanner) (domain.ModelCall, error) {
	var c domain.ModelCall
	var shared string
	err := row.Scan(&c.ID, &c.OperationID, &c.Attempt, &c.Kind, &c.Purpose, &c.Model, &c.Host, &c.UserID, &c.Project, &shared,
		&c.Items, &c.Dimensions, &c.InputTokens, &c.OutputTokens, &c.DurationMS, &c.Status, &c.HTTPStatus, &c.Error, &c.CreatedAt, &c.ReasoningTokens, &c.CachedTokens, &c.Cost, &c.HasContent)
	if shared != "" {
		c.SharedWith = strings.Split(shared, ",")
	}
	return c, mapSQLError(err)
}

func scanModelCallTotals(row scanner) (domain.ModelCallTotals, error) {
	var t domain.ModelCallTotals
	err := row.Scan(&t.Calls, &t.InputTokens, &t.OutputTokens, &t.ReasoningTokens, &t.CachedTokens, &t.CostCalls, &t.Cost)
	return t, err
}

func (c textCipher) sealModelCall(call domain.ModelCall) (string, error) {
	raw, err := json.Marshal(call.Content)
	if err != nil {
		return "", err
	}
	return c.encryptWithAAD(string(raw), modelCallAAD(call.ID))
}

func (c textCipher) openModelCall(id, sealed string) (*domain.ModelCallContent, error) {
	raw, err := c.decryptWithAAD(sealed, modelCallAAD(id), false)
	if err != nil {
		return nil, err
	}
	var content domain.ModelCallContent
	if err := json.Unmarshal([]byte(raw), &content); err != nil {
		return nil, err
	}
	return &content, nil
}

// modelCallQuery builds the listing for a dialect, see modelCallWhere.
func modelCallQuery(f domain.ModelCallFilter, mark, find string) (string, []any) {
	where, args := modelCallWhere(f, mark, find)
	args = append(args, f.Limit)
	return fmt.Sprintf(`%s%s ORDER BY created_at DESC,id DESC LIMIT %s%d`, modelCallSelect, where, mark, len(args)), args
}

func modelCallSumQuery(f domain.ModelCallFilter, mark, find string) (string, []any) {
	f.BeforeID = ""
	where, args := modelCallWhere(f, mark, find)
	return modelCallSums + where, args
}

// modelCallWhere builds the condition of a filter: mark introduces a numbered
// parameter and find is the function returning a substring's position.
func modelCallWhere(f domain.ModelCallFilter, mark, find string) (string, []any) {
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("%s%d", mark, len(args))
	}
	if f.UserID != "" {
		where = append(where, `user_id=`+arg(f.UserID))
	}
	if f.Project != "" {
		where = append(where, `project=`+arg(f.Project))
	}
	if f.OperationID != "" {
		where = append(where, `operation_id=`+arg(f.OperationID))
	}
	if f.Kind != "" {
		where = append(where, `kind=`+arg(f.Kind))
	}
	switch f.Status {
	case "":
	case domain.ModelCallFailed:
		where = append(where, `status<>`+arg(domain.ModelCallOK))
	default:
		where = append(where, `status=`+arg(f.Status))
	}
	if !f.Since.IsZero() {
		where = append(where, `created_at>=`+arg(f.Since))
	}
	if !f.Until.IsZero() {
		where = append(where, `created_at<`+arg(f.Until))
	}
	if f.Query != "" {
		match := []string{find + `(lower(project),` + arg(strings.ToLower(f.Query)) + `)>0`, `id=` + arg(f.Query), `operation_id=` + arg(f.Query)}
		for _, id := range f.QueryUsers {
			match = append(match, `user_id=`+arg(id))
		}
		where = append(where, `(`+strings.Join(match, ` OR `)+`)`)
	}
	if f.BeforeID != "" {
		where = append(where, `(created_at,id)<(`+arg(f.BeforeTime)+`,`+arg(f.BeforeID)+`)`)
	}
	if len(where) == 0 {
		return "", args
	}
	return ` WHERE ` + strings.Join(where, ` AND `), args
}

// ---- Postgres ----

func (p *Postgres) RecordModelCalls(ctx context.Context, calls []domain.ModelCall) error {
	// bgDB: the log must not take connections from searches.
	tx, err := p.bgDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range calls {
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_calls(`+modelCallColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22) ON CONFLICT DO NOTHING`, modelCallArgs(c)...); err != nil {
			return err
		}
		if c.Content == nil {
			continue
		}
		sealed, err := p.sealModelCall(c)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_call_bodies(call_id,content,created_at) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, c.ID, sealed, c.CreatedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *Postgres) ListModelCalls(ctx context.Context, f domain.ModelCallFilter) ([]domain.ModelCall, error) {
	query, args := modelCallQuery(f, "$", "strpos")
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ModelCall{}
	for rows.Next() {
		c, err := scanModelCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) SumModelCalls(ctx context.Context, f domain.ModelCallFilter) (domain.ModelCallTotals, error) {
	query, args := modelCallSumQuery(f, "$", "strpos")
	return scanModelCallTotals(p.db.QueryRowContext(ctx, query, args...))
}

func (p *Postgres) ModelCallByID(ctx context.Context, id string) (domain.ModelCall, error) {
	c, err := scanModelCall(p.db.QueryRowContext(ctx, modelCallSelect+` WHERE id=$1`, id))
	if err != nil || !c.HasContent {
		return c, err
	}
	var sealed string
	err = p.db.QueryRowContext(ctx, `SELECT content FROM model_call_bodies WHERE call_id=$1`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) { // purged in between
		c.HasContent = false
		return c, nil
	}
	if err == nil {
		c.Content, err = p.openModelCall(id, sealed)
	}
	return c, err
}

func (p *Postgres) CountOperationCalls(ctx context.Context, operationID string) (n int, err error) {
	err = p.db.QueryRowContext(ctx, `SELECT count(*) FROM model_calls WHERE operation_id=$1`, operationID).Scan(&n)
	return n, err
}

func (p *Postgres) PurgeModelCalls(ctx context.Context, callsBefore, contentsBefore time.Time) (calls, contents int64, err error) {
	purge := func(stmt string, before time.Time) (int64, error) {
		var total int64
		for {
			res, err := p.bgDB.ExecContext(ctx, stmt, before, telemetryDeleteBatch)
			if err != nil {
				return total, err
			}
			n, _ := res.RowsAffected()
			total += n
			if n < telemetryDeleteBatch {
				return total, nil
			}
			if err := sleepCtx(ctx, orphanBatchPause); err != nil {
				return total, err
			}
		}
	}
	if contents, err = purge(`DELETE FROM model_call_bodies WHERE call_id IN (SELECT call_id FROM model_call_bodies WHERE created_at < $1 LIMIT $2)`, contentsBefore); err != nil {
		return 0, contents, err
	}
	calls, err = purge(`DELETE FROM model_calls WHERE id IN (SELECT id FROM model_calls WHERE created_at < $1 LIMIT $2)`, callsBefore)
	return calls, contents, err
}

func (p *Postgres) ModelCallUsage(ctx context.Context) (domain.ModelCallUsage, error) {
	var u domain.ModelCallUsage
	var oldest sql.NullTime
	err := p.db.QueryRowContext(ctx, `SELECT pg_total_relation_size('model_calls'), pg_total_relation_size('model_call_bodies'), (SELECT min(created_at) FROM model_calls)`).Scan(&u.CallBytes, &u.ContentBytes, &oldest)
	u.Oldest = nullTimePtr(oldest)
	return u, err
}

// ---- SQLite ----

func (s *SQLite) RecordModelCalls(ctx context.Context, calls []domain.ModelCall) error {
	// Encrypt before taking the only write connection.
	sealed := make([][]byte, len(calls))
	for i, c := range calls {
		if c.Content == nil {
			continue
		}
		text, err := s.sealModelCall(c)
		if err != nil {
			return err
		}
		sealed[i] = []byte(text)
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		for i, c := range calls {
			if _, err := sqliteExec(ctx, tx, `INSERT INTO model_calls(`+modelCallColumns+`) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20,?21,?22) ON CONFLICT DO NOTHING`, modelCallArgs(c)...); err != nil {
				return err
			}
			if sealed[i] == nil {
				continue
			}
			if _, err := sqliteExec(ctx, tx, `INSERT INTO model_call_bodies(call_id,content,created_at) VALUES(?1,?2,?3) ON CONFLICT DO NOTHING`, c.ID, sealed[i], c.CreatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLite) ListModelCalls(ctx context.Context, f domain.ModelCallFilter) ([]domain.ModelCall, error) {
	query, args := modelCallQuery(f, "?", "instr")
	return sqliteList(ctx, s.r, query, args, scanModelCall)
}

func (s *SQLite) SumModelCalls(ctx context.Context, f domain.ModelCallFilter) (domain.ModelCallTotals, error) {
	query, args := modelCallSumQuery(f, "?", "instr")
	return scanModelCallTotals(sqliteQueryRow(ctx, s.r, query, args...))
}

func (s *SQLite) ModelCallByID(ctx context.Context, id string) (domain.ModelCall, error) {
	c, err := scanModelCall(sqliteQueryRow(ctx, s.r, modelCallSelect+` WHERE id=?1`, id))
	if err != nil || !c.HasContent {
		return c, err
	}
	var sealed []byte
	err = sqliteQueryRow(ctx, s.r, `SELECT content FROM model_call_bodies WHERE call_id=?1`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) { // purged in between
		c.HasContent = false
		return c, nil
	}
	if err == nil {
		c.Content, err = s.openModelCall(id, string(sealed))
	}
	return c, err
}

func (s *SQLite) CountOperationCalls(ctx context.Context, operationID string) (n int, err error) {
	err = sqliteQueryRow(ctx, s.r, `SELECT count(*) FROM model_calls WHERE operation_id=?1`, operationID).Scan(&n)
	return n, err
}

func (s *SQLite) PurgeModelCalls(ctx context.Context, callsBefore, contentsBefore time.Time) (calls, contents int64, err error) {
	if contents, err = s.deleteUntilDone(ctx, `DELETE FROM model_call_bodies WHERE call_id IN (SELECT call_id FROM model_call_bodies WHERE created_at<?1 LIMIT ?2)`, contentsBefore, sqliteRowBatch); err == nil {
		calls, err = s.deleteUntilDone(ctx, `DELETE FROM model_calls WHERE id IN (SELECT id FROM model_calls WHERE created_at<?1 LIMIT ?2)`, callsBefore, sqliteRowBatch)
	}
	s.reclaimQuietly(ctx)
	return calls, contents, err
}

func (s *SQLite) ModelCallUsage(ctx context.Context) (domain.ModelCallUsage, error) {
	var u domain.ModelCallUsage
	var oldest sql.NullTime
	// length() of a blob reads only the row header.
	err := sqliteQueryRow(ctx, s.r, `SELECT (SELECT count(*) FROM model_calls), (SELECT coalesce(sum(length(content)),0) FROM model_call_bodies), (SELECT min(created_at) FROM model_calls)`).Scan(&u.CallBytes, &u.ContentBytes, &oldest)
	u.CallBytes *= sqliteCallBytes
	u.Oldest = nullTimePtr(oldest)
	return u, err
}

// ---- memory ----

func (m *Memory) RecordModelCalls(_ context.Context, calls []domain.ModelCall) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range calls {
		if slices.ContainsFunc(m.modelCalls, func(o domain.ModelCall) bool { return o.ID == c.ID }) {
			continue
		}
		c.HasContent = c.Content != nil
		m.modelCalls = append(m.modelCalls, c)
	}
	slices.SortStableFunc(m.modelCalls, compareModelCalls)
	if extra := len(m.modelCalls) - memoryModelCalls; extra > 0 {
		m.modelCalls = slices.Delete(m.modelCalls, 0, extra)
	}
	return nil
}

func compareModelCalls(a, b domain.ModelCall) int {
	if d := a.CreatedAt.Compare(b.CreatedAt); d != 0 {
		return d
	}
	return strings.Compare(a.ID, b.ID)
}

func (m *Memory) ListModelCalls(_ context.Context, f domain.ModelCallFilter) ([]domain.ModelCall, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.ModelCall{}
	for _, c := range slices.Backward(m.modelCalls) {
		if len(out) == f.Limit {
			break
		}
		if f.UserID != "" && c.UserID != f.UserID || f.Project != "" && c.Project != f.Project || f.OperationID != "" && c.OperationID != f.OperationID || f.Kind != "" && c.Kind != f.Kind ||
			f.Status == domain.ModelCallFailed && c.Status == domain.ModelCallOK || f.Status != "" && f.Status != domain.ModelCallFailed && c.Status != f.Status ||
			!f.Since.IsZero() && c.CreatedAt.Before(f.Since) || !f.Until.IsZero() && !c.CreatedAt.Before(f.Until) ||
			f.BeforeID != "" && compareModelCalls(c, domain.ModelCall{ID: f.BeforeID, CreatedAt: f.BeforeTime}) >= 0 {
			continue
		}
		if f.Query != "" && !strings.Contains(strings.ToLower(c.Project), strings.ToLower(f.Query)) && c.ID != f.Query && c.OperationID != f.Query && !slices.Contains(f.QueryUsers, c.UserID) {
			continue
		}
		c.Content = nil
		out = append(out, c)
	}
	return out, nil
}

func (m *Memory) SumModelCalls(ctx context.Context, f domain.ModelCallFilter) (domain.ModelCallTotals, error) {
	f.BeforeID, f.Limit = "", -1
	calls, err := m.ListModelCalls(ctx, f)
	t := domain.ModelCallTotals{Calls: len(calls)}
	for _, c := range calls {
		t.InputTokens += int64(c.InputTokens)
		t.OutputTokens += int64(c.OutputTokens)
		t.ReasoningTokens += int64(c.ReasoningTokens)
		t.CachedTokens += int64(c.CachedTokens)
		if c.Cost != nil {
			sum := *c.Cost
			if t.Cost != nil {
				sum += *t.Cost
			}
			t.Cost = &sum
			t.CostCalls++
		}
	}
	return t, err
}

func (m *Memory) ModelCallByID(_ context.Context, id string) (domain.ModelCall, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.modelCalls {
		if c.ID == id {
			return c, nil
		}
	}
	return domain.ModelCall{}, ErrNotFound
}

func (m *Memory) CountOperationCalls(_ context.Context, operationID string) (n int, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.modelCalls {
		if c.OperationID == operationID {
			n++
		}
	}
	return n, nil
}

func (m *Memory) PurgeModelCalls(_ context.Context, callsBefore, contentsBefore time.Time) (calls, contents int64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.modelCalls[:0]
	for _, c := range m.modelCalls {
		if c.HasContent && c.CreatedAt.Before(contentsBefore) {
			c.Content, c.HasContent = nil, false
			contents++
		}
		if c.CreatedAt.Before(callsBefore) {
			calls++
			continue
		}
		kept = append(kept, c)
	}
	clear(m.modelCalls[len(kept):])
	m.modelCalls = kept
	return calls, contents, nil
}

func (m *Memory) ModelCallUsage(context.Context) (domain.ModelCallUsage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var u domain.ModelCallUsage
	for _, c := range m.modelCalls {
		u.CallBytes += sqliteCallBytes
		if c.Content != nil {
			u.ContentBytes += int64(len(c.Content.Request) + len(c.Content.Response))
		}
	}
	if len(m.modelCalls) > 0 {
		oldest := m.modelCalls[0].CreatedAt
		u.Oldest = &oldest
	}
	return u, nil
}
