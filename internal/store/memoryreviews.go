package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Reviews of project memories by a model and what came out of them, in shared
// SQL like the memories themselves.

const (
	reviewColumns     = `id,team_id,user_id,project_key,project,started_by,source,status,model,error,total,done,failed,seen,created_at,updated_at`
	suggestionColumns = `id,review_id,team_id,user_id,project_key,action,memories,content,status,decided_by,decided_at,created_at`
)

func suggestionAAD(id string) string { return "memory_suggestion:" + id }

func (s sharedSQL) StartMemoryReview(ctx context.Context, r domain.MemoryReview, dead time.Time) error {
	seen, err := json.Marshal(r.Seen)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(c sqlConn) error {
		if _, err := c.exec(ctx, `UPDATE memory_reviews SET status='failed' WHERE team_id=$1 AND user_id=$2 AND project_key=$3 AND status='running' AND updated_at<$4`, r.TeamID, r.UserID, r.ProjectKey, dead); err != nil {
			return err
		}
		n, err := c.exec(ctx, `INSERT INTO memory_reviews(`+reviewColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) ON CONFLICT DO NOTHING`,
			r.ID, r.TeamID, r.UserID, r.ProjectKey, r.Project, r.StartedBy, r.Source, r.Status, r.Model, r.Error, r.Total, r.Done, r.Failed, string(seen), r.CreatedAt, r.UpdatedAt)
		return orMissing(ErrConflict, n, err)
	})
}

func (s sharedSQL) SaveMemoryReview(ctx context.Context, r domain.MemoryReview) error {
	seen, err := json.Marshal(r.Seen)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `UPDATE memory_reviews SET status=$2,error=$3,total=$4,done=$5,failed=$6,seen=$7,updated_at=$8 WHERE id=$1`,
			r.ID, r.Status, r.Error, r.Total, r.Done, r.Failed, string(seen), r.UpdatedAt)
		return orMissing(ErrNotFound, n, err)
	})
}

// owners is the condition for what belongs to a person or one of the teams;
// empty when there is nobody.
func owners(userID string, teamIDs []string, arg func(any) string) string {
	var who []string
	if userID != "" {
		who = append(who, `(team_id='' AND user_id=`+arg(userID)+`)`)
	}
	for _, id := range teamIDs {
		who = append(who, `team_id=`+arg(id))
	}
	if len(who) == 0 {
		return ""
	}
	return `(` + strings.Join(who, ` OR `) + `)`
}

// sqlArgs collects the arguments of a query and gives their placeholders.
func sqlArgs(args *[]any) func(any) string {
	return func(v any) string {
		*args = append(*args, v)
		return fmt.Sprintf("$%d", len(*args))
	}
}

func sqlIn(list []string, arg func(any) string) string {
	in := make([]string, len(list))
	for i, v := range list {
		in[i] = arg(v)
	}
	return ` IN (` + strings.Join(in, `,`) + `)`
}

func (s sharedSQL) MemoryReviews(ctx context.Context, f domain.MemoryFilter, limit int) ([]domain.MemoryReview, error) {
	var args []any
	arg := sqlArgs(&args)
	where := owners(f.UserID, f.TeamIDs, arg)
	if where == "" {
		return []domain.MemoryReview{}, nil
	}
	if len(f.ProjectKeys) > 0 {
		where += ` AND project_key` + sqlIn(f.ProjectKeys, arg)
	}
	reviews, err := sqlList(ctx, s.conn(), `SELECT `+reviewColumns+` FROM memory_reviews WHERE `+where+` ORDER BY created_at DESC,id LIMIT `+arg(limit), args, func(row scanner) (domain.MemoryReview, error) {
		var r domain.MemoryReview
		var seen string
		if err := row.Scan(&r.ID, &r.TeamID, &r.UserID, &r.ProjectKey, &r.Project, &r.StartedBy, &r.Source, &r.Status, &r.Model, &r.Error, &r.Total, &r.Done, &r.Failed, &seen, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return r, err
		}
		r.Counts = []domain.SuggestionCount{}
		return r, json.Unmarshal([]byte(seen), &r.Seen)
	})
	if err != nil || len(reviews) == 0 {
		return reviews, err
	}
	args = nil
	ids := make([]string, len(reviews))
	for i, r := range reviews {
		ids[i] = r.ID
	}
	err = s.conn().rows(ctx, `SELECT review_id,action,status,count(*) FROM memory_suggestions WHERE review_id`+sqlIn(ids, arg)+` GROUP BY review_id,action,status ORDER BY action,status`, args, func(row scanner) error {
		var id string
		var n domain.SuggestionCount
		if err := row.Scan(&id, &n.Action, &n.Status, &n.N); err != nil {
			return err
		}
		i := slices.Index(ids, id)
		reviews[i].Counts = append(reviews[i].Counts, n)
		return nil
	})
	return reviews, err
}

func (s sharedSQL) CountMemoryReviews(ctx context.Context, startedBy string, since, dead time.Time) (n int, err error) {
	err = s.conn().row(ctx, `SELECT count(*) FROM memory_reviews WHERE started_by=$1 AND created_at>=$2 AND source<>'`+domain.ReviewWeekly+`' AND (status='running' AND updated_at>=$3 OR done>failed)`, startedBy, since, dead).Scan(&n)
	return n, err
}

func (s sharedSQL) SetWeeklyReview(ctx context.Context, owner domain.MemoryOwner, on bool) error {
	query := `DELETE FROM memory_weekly WHERE team_id=$1 AND user_id=$2`
	if on {
		query = `INSERT INTO memory_weekly(team_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`
	}
	return s.tx(ctx, func(c sqlConn) error {
		_, err := c.exec(ctx, query, owner.TeamID, owner.UserID)
		return err
	})
}

func (s sharedSQL) WeeklyReviews(ctx context.Context) ([]domain.MemoryOwner, error) {
	return sqlList(ctx, s.conn(), `SELECT user_id,team_id FROM memory_weekly ORDER BY team_id,user_id`, nil, func(row scanner) (domain.MemoryOwner, error) {
		var o domain.MemoryOwner
		return o, row.Scan(&o.UserID, &o.TeamID)
	})
}

func (s sharedSQL) sealSuggestion(v domain.MemorySuggestion) (string, error) {
	raw, err := json.Marshal(v.SuggestionContent)
	if err != nil {
		return "", err
	}
	return s.cipher.encryptWithAAD(string(raw), suggestionAAD(v.ID))
}

func (s sharedSQL) AddMemorySuggestions(ctx context.Context, list []domain.MemorySuggestion) error {
	if len(list) == 0 {
		return nil
	}
	return s.tx(ctx, func(c sqlConn) error {
		first := list[0]
		var old []string
		err := c.rows(ctx, `SELECT id,memories FROM memory_suggestions WHERE team_id=$1 AND user_id=$2 AND project_key=$3 AND status='pending'`, []any{first.TeamID, first.UserID, first.ProjectKey}, func(row scanner) error {
			var id, raw string
			var memories []domain.MemoryEdition
			if err := row.Scan(&id, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &memories); err != nil {
				return err
			}
			if aboutSame(memories, list) {
				old = append(old, id)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, id := range old {
			if _, err := c.exec(ctx, `UPDATE memory_suggestions SET status='stale' WHERE id=$1 AND status='pending'`, id); err != nil {
				return err
			}
		}
		for _, v := range list {
			sealed, err := s.sealSuggestion(v)
			if err != nil {
				return err
			}
			memories, err := json.Marshal(v.Memories)
			if err != nil {
				return err
			}
			if _, err := c.exec(ctx, `INSERT INTO memory_suggestions(`+suggestionColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
				v.ID, v.ReviewID, v.TeamID, v.UserID, v.ProjectKey, v.Action, string(memories), sealed, v.Status, v.DecidedBy, v.DecidedAt, v.CreatedAt); err != nil {
				return mapSQLError(err)
			}
		}
		return nil
	})
}

func aboutSame(memories []domain.MemoryEdition, list []domain.MemorySuggestion) bool {
	return slices.ContainsFunc(list, func(v domain.MemorySuggestion) bool {
		return slices.ContainsFunc(v.Memories, func(m domain.MemoryEdition) bool {
			return slices.ContainsFunc(memories, func(o domain.MemoryEdition) bool { return o.ID == m.ID })
		})
	})
}

func (s sharedSQL) MemorySuggestions(ctx context.Context, f domain.SuggestionFilter) ([]domain.MemorySuggestion, error) {
	var args []any
	arg := sqlArgs(&args)
	where := owners(f.UserID, f.TeamIDs, arg)
	if where == "" {
		return []domain.MemorySuggestion{}, nil
	}
	if len(f.IDs) > 0 {
		where += ` AND id` + sqlIn(f.IDs, arg)
	}
	if f.ReviewID != "" {
		where += ` AND review_id=` + arg(f.ReviewID)
	}
	if f.Status != "" {
		where += ` AND status=` + arg(f.Status)
	}
	return sqlList(ctx, s.conn(), `SELECT `+suggestionColumns+` FROM memory_suggestions WHERE `+where+` ORDER BY created_at DESC,id`, args, func(row scanner) (domain.MemorySuggestion, error) {
		var v domain.MemorySuggestion
		var memories, sealed string
		if err := row.Scan(&v.ID, &v.ReviewID, &v.TeamID, &v.UserID, &v.ProjectKey, &v.Action, &memories, &sealed, &v.Status, &v.DecidedBy, &v.DecidedAt, &v.CreatedAt); err != nil {
			return v, err
		}
		if err := json.Unmarshal([]byte(memories), &v.Memories); err != nil {
			return v, err
		}
		raw, err := s.cipher.decryptWithAAD(sealed, suggestionAAD(v.ID), false)
		if err != nil {
			return v, err
		}
		return v, json.Unmarshal([]byte(raw), &v.SuggestionContent)
	})
}

func (s sharedSQL) ApplyMemoryBatch(ctx context.Context, b domain.MemoryBatch) error {
	v := b.Suggestion
	sealed, err := s.sealSuggestion(v)
	if err != nil {
		return err
	}
	memories, err := json.Marshal(v.Memories)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `UPDATE memory_suggestions SET status=$3,memories=$4,content=$5,decided_by=$6,decided_at=$7 WHERE id=$1 AND status=$2`, v.ID, b.From, v.Status, string(memories), sealed, v.DecidedBy, v.DecidedAt)
		if err = orMissing(ErrConflict, n, err); err != nil {
			return err
		}
		for _, m := range b.Save {
			if err := s.saveMemory(ctx, c, m); err != nil {
				return err
			}
		}
		for _, m := range b.State {
			if err := s.setMemoryState(ctx, c, m, slices.Contains(b.Settled, m.ID)); err != nil {
				return err
			}
		}
		for _, m := range b.Delete {
			n, err := c.exec(ctx, `DELETE FROM project_memories WHERE id=$1 AND revision=$2`, m.ID, m.Revision)
			if err = orMissing(ErrConflict, n, err); err != nil {
				return err
			}
		}
		for _, f := range b.Flags {
			note, err := s.cipher.encryptWithAAD(f.Note, memoryAAD(f.MemoryID))
			if err != nil {
				return err
			}
			if err := s.flagMemory(ctx, c, f, note); err != nil {
				return err
			}
		}
		if b.Rule != nil {
			if err := s.saveRule(ctx, c, *b.Rule); err != nil {
				return err
			}
		}
		if r := b.DropRule; r != nil {
			n, err := c.exec(ctx, `DELETE FROM dev_rules WHERE id=$1 AND revision=$2`, r.ID, r.Revision)
			return orMissing(ErrConflict, n, err)
		}
		return nil
	})
}

func (s sharedSQL) DeleteMemoryReviews(ctx context.Context, before time.Time) error {
	return s.tx(ctx, func(c sqlConn) error {
		_, err := c.exec(ctx, `DELETE FROM memory_reviews WHERE created_at<$1 AND NOT EXISTS(SELECT 1 FROM memory_suggestions s WHERE s.review_id=memory_reviews.id AND s.status='pending')`, before)
		return err
	})
}

// ---- memory ----

func owns(userID string, teamIDs []string, ofUser, ofTeam string) bool {
	if ofTeam == "" {
		return userID != "" && ofUser == userID
	}
	return slices.Contains(teamIDs, ofTeam)
}

func (m *Memory) StartMemoryReview(_ context.Context, r domain.MemoryReview, dead time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.reviews {
		if o.Status == domain.ReviewRunning && o.TeamID == r.TeamID && o.UserID == r.UserID && o.ProjectKey == r.ProjectKey {
			if !o.UpdatedAt.Before(dead) {
				return ErrConflict
			}
			o.Status = domain.ReviewFailed
		}
	}
	m.reviews[r.ID] = &r
	return nil
}

func (m *Memory) SaveMemoryReview(_ context.Context, r domain.MemoryReview) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reviews[r.ID] == nil {
		return ErrNotFound
	}
	r.Seen = slices.Clone(r.Seen)
	m.reviews[r.ID] = &r
	return nil
}

func (m *Memory) MemoryReviews(_ context.Context, f domain.MemoryFilter, limit int) ([]domain.MemoryReview, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.MemoryReview{}
	for _, r := range m.reviews {
		if owns(f.UserID, f.TeamIDs, r.UserID, r.TeamID) && (len(f.ProjectKeys) == 0 || slices.Contains(f.ProjectKeys, r.ProjectKey)) {
			v := *r
			v.Counts = []domain.SuggestionCount{}
			for _, s := range m.suggestions {
				if s.ReviewID != r.ID {
					continue
				}
				i := slices.IndexFunc(v.Counts, func(c domain.SuggestionCount) bool { return c.Action == s.Action && c.Status == s.Status })
				if i < 0 {
					i, v.Counts = len(v.Counts), append(v.Counts, domain.SuggestionCount{Action: s.Action, Status: s.Status})
				}
				v.Counts[i].N++
			}
			slices.SortFunc(v.Counts, func(a, b domain.SuggestionCount) int { return strings.Compare(a.Action+a.Status, b.Action+b.Status) })
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b domain.MemoryReview) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out[:min(len(out), limit)], nil
}

func (m *Memory) CountMemoryReviews(_ context.Context, startedBy string, since, dead time.Time) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, r := range m.reviews {
		if r.StartedBy == startedBy && r.Source != domain.ReviewWeekly && !r.CreatedAt.Before(since) && (r.Status == domain.ReviewRunning && !r.UpdatedAt.Before(dead) || r.Done > r.Failed) {
			n++
		}
	}
	return n, nil
}

func (m *Memory) SetWeeklyReview(_ context.Context, owner domain.MemoryOwner, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if on {
		m.weekly[owner] = true
	} else {
		delete(m.weekly, owner)
	}
	return nil
}

func (m *Memory) WeeklyReviews(context.Context) ([]domain.MemoryOwner, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.SortedFunc(maps.Keys(m.weekly), func(a, b domain.MemoryOwner) int {
		return strings.Compare(a.TeamID+"\x00"+a.UserID, b.TeamID+"\x00"+b.UserID)
	}), nil
}

func (m *Memory) AddMemorySuggestions(_ context.Context, list []domain.MemorySuggestion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.suggestions {
		if len(list) > 0 && o.Status == domain.SuggestionPending && o.TeamID == list[0].TeamID && o.UserID == list[0].UserID && aboutSame(o.Memories, list) {
			o.Status = domain.SuggestionStale
		}
	}
	for _, v := range list {
		m.suggestions[v.ID] = &v
	}
	return nil
}

func (m *Memory) MemorySuggestions(_ context.Context, f domain.SuggestionFilter) ([]domain.MemorySuggestion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.MemorySuggestion{}
	for _, v := range m.suggestions {
		if owns(f.UserID, f.TeamIDs, v.UserID, v.TeamID) && (len(f.IDs) == 0 || slices.Contains(f.IDs, v.ID)) &&
			(f.ReviewID == "" || f.ReviewID == v.ReviewID) && (f.Status == "" || f.Status == v.Status) {
			out = append(out, *v)
		}
	}
	slices.SortFunc(out, func(a, b domain.MemorySuggestion) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *Memory) ApplyMemoryBatch(_ context.Context, b domain.MemoryBatch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.suggestions[b.Suggestion.ID]
	if v == nil || v.Status != b.From {
		return ErrConflict
	}
	for _, n := range b.Save {
		if !m.canSave(n) {
			return ErrConflict
		}
	}
	for _, n := range b.State {
		if !m.canSetState(n) {
			return ErrConflict
		}
	}
	for _, n := range b.Delete {
		if old := m.notes[n.ID]; old == nil || old.memory.Revision != n.Revision {
			return ErrConflict
		}
	}
	if r := b.DropRule; r != nil && (m.rules[r.ID] == nil || m.rules[r.ID].rule.Revision != r.Revision) {
		return ErrConflict
	}
	*v = b.Suggestion
	for _, n := range b.Save {
		m.saveNote(n)
	}
	for _, n := range b.State {
		m.setNoteState(n, slices.Contains(b.Settled, n.ID))
	}
	for _, n := range b.Delete {
		delete(m.notes, n.ID)
	}
	for _, f := range b.Flags {
		if n := m.notes[f.MemoryID]; n != nil {
			n.flags[f.UserID] = f
		}
	}
	if r := b.Rule; r != nil {
		made := *r
		made.Revision++
		m.rules[r.ID] = &memoryRule{rule: made, uses: map[string]int64{}, versions: []domain.RuleVersion{{RuleSettings: r.RuleSettings, Version: r.Version, ChangedBy: r.UpdatedBy, CreatedAt: r.UpdatedAt}}}
	}
	if b.DropRule != nil {
		delete(m.rules, b.DropRule.ID)
	}
	return nil
}

// dropReview deletes a review with its suggestions; callers hold m.mu.
func (m *Memory) dropReview(id string) {
	delete(m.reviews, id)
	for k, v := range m.suggestions {
		if v.ReviewID == id {
			delete(m.suggestions, k)
		}
	}
}

func (m *Memory) DeleteMemoryReviews(_ context.Context, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	open := map[string]bool{}
	for _, v := range m.suggestions {
		open[v.ReviewID] = open[v.ReviewID] || v.Status == domain.SuggestionPending
	}
	for id, r := range m.reviews {
		if r.CreatedAt.Before(before) && !open[id] {
			m.dropReview(id)
		}
	}
	return nil
}
