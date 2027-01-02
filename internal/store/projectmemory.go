package store

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Project memories, stored like development rules: shared SQL, the text
// encrypted, whom it belongs to readable for queries.

const memoryColumns = `id,team_id,user_id,project_key,project,branch,status,source,version,share_team,share_state,content,confirmed_at,confirmed_by,created_by,created_at,updated_by,updated_at,revision`

func memoryAAD(id string) string { return "project_memory:" + id }

func (c textCipher) sealMemory(id string, v domain.MemoryContent) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return c.encryptWithAAD(string(raw), memoryAAD(id))
}

func (c textCipher) openMemory(id, sealed string, into *domain.MemoryContent) error {
	raw, err := c.decryptWithAAD(sealed, memoryAAD(id), false)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), into)
}

func (s sharedSQL) scanMemory(row scanner) (domain.ProjectMemory, error) {
	var m domain.ProjectMemory
	var sealed string
	err := row.Scan(&m.ID, &m.TeamID, &m.UserID, &m.ProjectKey, &m.Project, &m.Branch, &m.Status, &m.Source, &m.Version, &m.ShareTeamID, &m.ShareState, &sealed,
		&m.ConfirmedAt, &m.ConfirmedBy, &m.CreatedBy, &m.CreatedAt, &m.UpdatedBy, &m.UpdatedAt, &m.Revision, &m.Uses)
	if err != nil {
		return m, mapSQLError(err)
	}
	return m, s.cipher.openMemory(m.ID, sealed, &m.MemoryContent)
}

// memoryQuery selects memories with their uses since the day in $1.
const memoryQuery = `SELECT ` + memoryColumns + `,(SELECT cast(coalesce(sum(u.uses),0) as bigint) FROM project_memory_uses u WHERE u.memory_id=project_memories.id AND u.day>$1) FROM project_memories`

func (s sharedSQL) ListMemories(ctx context.Context, f domain.MemoryFilter) ([]domain.ProjectMemory, error) {
	args := []any{usageDay(ruleUseDays)}
	arg := sqlArgs(&args)
	var who []string
	if f.UserID != "" {
		who = append(who, `user_id=`+arg(f.UserID))
	}
	for _, id := range f.TeamIDs {
		who = append(who, `team_id=`+arg(id))
	}
	for _, id := range f.SharedWith {
		who = append(who, `(share_team=`+arg(id)+` AND share_state='`+domain.ShareRequested+`')`)
	}
	if len(who) == 0 {
		return []domain.ProjectMemory{}, nil
	}
	query := memoryQuery + ` WHERE (` + strings.Join(who, ` OR `) + `)`
	if len(f.ProjectKeys) > 0 {
		query += ` AND project_key` + sqlIn(f.ProjectKeys, arg)
	}
	if f.ActiveOnly {
		query += ` AND status='` + domain.MemoryActive + `'`
	}
	return sqlList(ctx, s.conn(), query+` ORDER BY created_at DESC,id`, args, s.scanMemory)
}

func (s sharedSQL) MemoryByID(ctx context.Context, id string) (domain.ProjectMemory, error) {
	return s.scanMemory(s.conn().row(ctx, memoryQuery+` WHERE id=$2`, usageDay(ruleUseDays), id))
}

func (s sharedSQL) SaveMemory(ctx context.Context, m domain.ProjectMemory) error {
	return s.tx(ctx, func(c sqlConn) error { return s.saveMemory(ctx, c, m) })
}

func (s sharedSQL) saveMemory(ctx context.Context, c sqlConn, m domain.ProjectMemory) error {
	sealed, err := s.cipher.sealMemory(m.ID, m.MemoryContent)
	if err != nil {
		return err
	}
	if m.Version == 1 {
		_, err = c.exec(ctx, `INSERT INTO project_memories(`+memoryColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
			m.ID, m.TeamID, m.UserID, m.ProjectKey, m.Project, m.Branch, m.Status, m.Source, m.Version, m.ShareTeamID, m.ShareState, sealed, m.ConfirmedAt, m.ConfirmedBy, m.CreatedBy, m.CreatedAt, m.UpdatedBy, m.UpdatedAt, m.Revision+1)
	} else {
		var n int64
		n, err = c.exec(ctx, `UPDATE project_memories SET team_id=$3,user_id=$4,project_key=$5,project=$6,branch=$7,status=$8,version=$9,share_team=$10,share_state=$11,content=$12,confirmed_at=$13,confirmed_by=$14,updated_by=$15,updated_at=$16,revision=revision+1 WHERE id=$1 AND revision=$2`,
			m.ID, m.Revision, m.TeamID, m.UserID, m.ProjectKey, m.Project, m.Branch, m.Status, m.Version, m.ShareTeamID, m.ShareState, sealed, m.ConfirmedAt, m.ConfirmedBy, m.UpdatedBy, m.UpdatedAt)
		err = orMissing(ErrConflict, n, err)
	}
	if err != nil {
		return mapSQLError(err)
	}
	if _, err := c.exec(ctx, `INSERT INTO project_memory_versions(memory_id,version,content,changed_by,created_at) VALUES($1,$2,$3,$4,$5)`, m.ID, m.Version, sealed, m.UpdatedBy, m.UpdatedAt); err != nil {
		return mapSQLError(err)
	}
	if _, err := c.exec(ctx, `DELETE FROM project_memory_vectors WHERE memory_id=$1`, m.ID); err != nil {
		return err
	}
	_, err = c.exec(ctx, `DELETE FROM project_memory_flags WHERE memory_id=$1`, m.ID)
	return err
}

func (s sharedSQL) SetMemoryState(ctx context.Context, m domain.ProjectMemory, settled bool) error {
	return s.tx(ctx, func(c sqlConn) error { return s.setMemoryState(ctx, c, m, settled) })
}

func (s sharedSQL) setMemoryState(ctx context.Context, c sqlConn, m domain.ProjectMemory, settled bool) error {
	sealed, err := s.cipher.sealMemory(m.ID, m.MemoryContent)
	if err != nil {
		return err
	}
	n, err := c.exec(ctx, `UPDATE project_memories SET team_id=$3,user_id=$4,project_key=$5,project=$6,status=$7,share_team=$8,share_state=$9,content=$10,confirmed_at=$11,confirmed_by=$12,revision=revision+1 WHERE id=$1 AND revision=$2`,
		m.ID, m.Revision, m.TeamID, m.UserID, m.ProjectKey, m.Project, m.Status, m.ShareTeamID, m.ShareState, sealed, m.ConfirmedAt, m.ConfirmedBy)
	if err = orMissing(ErrConflict, n, err); err != nil || !settled {
		return err
	}
	_, err = c.exec(ctx, `DELETE FROM project_memory_flags WHERE memory_id=$1`, m.ID)
	return err
}

// deleteTeamMemories drops what a deleted team leaves behind. What waited to be
// shared with it stays its owner's.
func deleteTeamMemories(ctx context.Context, c sqlConn, teamID string) error {
	for _, table := range []string{"project_memories", "memory_reviews", "memory_weekly"} {
		if _, err := c.exec(ctx, `DELETE FROM `+table+` WHERE team_id=$1`, teamID); err != nil {
			return err
		}
	}
	_, err := c.exec(ctx, `UPDATE project_memories SET share_team='',share_state='',revision=revision+1 WHERE share_team=$1`, teamID)
	return err
}

func (s sharedSQL) DeleteMemory(ctx context.Context, id string) error {
	return s.tx(ctx, func(c sqlConn) error {
		n, err := c.exec(ctx, `DELETE FROM project_memories WHERE id=$1`, id)
		if err = orMissing(ErrNotFound, n, err); err != nil {
			return err
		}
		// Suggestions about it keep a copy of its text and can neither be applied
		// nor undone any more.
		_, err = c.exec(ctx, `DELETE FROM memory_suggestions WHERE memories LIKE $1`, `%"`+id+`"%`)
		return err
	})
}

func (s sharedSQL) MemoryVersions(ctx context.Context, id string) ([]domain.MemoryVersion, error) {
	return sqlList(ctx, s.conn(), `SELECT v.version,v.content,coalesce(u.username,''),v.created_at FROM project_memory_versions v LEFT JOIN users u ON u.id=v.changed_by
		WHERE v.memory_id=$1 ORDER BY v.version DESC`, []any{id}, func(row scanner) (domain.MemoryVersion, error) {
		var v domain.MemoryVersion
		var sealed string
		if err := row.Scan(&v.Version, &sealed, &v.ChangedBy, &v.CreatedAt); err != nil {
			return v, err
		}
		return v, s.cipher.openMemory(id, sealed, &v.MemoryContent)
	})
}

func (s sharedSQL) RecordMemoryUses(ctx context.Context, ids []string) error {
	return s.tx(ctx, func(c sqlConn) error {
		for _, id := range ids {
			if _, err := c.exec(ctx, `INSERT INTO project_memory_uses AS u(memory_id,day,uses) SELECT id,$2,1 FROM project_memories WHERE id=$1
				ON CONFLICT(memory_id,day) DO UPDATE SET uses=u.uses+1`, id, usageDay(0)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s sharedSQL) FlagMemory(ctx context.Context, f domain.MemoryFlag) error {
	note, err := s.cipher.encryptWithAAD(f.Note, memoryAAD(f.MemoryID))
	if err != nil {
		return err
	}
	return s.tx(ctx, func(c sqlConn) error { return s.flagMemory(ctx, c, f, note) })
}

func (s sharedSQL) flagMemory(ctx context.Context, c sqlConn, f domain.MemoryFlag, note string) error {
	n, err := c.exec(ctx, `INSERT INTO project_memory_flags(memory_id,user_id,verdict,note,created_at) SELECT id,$2,$3,$4,$5 FROM project_memories WHERE id=$1
		ON CONFLICT(memory_id,user_id) DO UPDATE SET verdict=excluded.verdict,note=excluded.note,created_at=excluded.created_at`, f.MemoryID, f.UserID, f.Verdict, note, f.CreatedAt)
	return orMissing(ErrNotFound, n, err)
}

func (s sharedSQL) MemoryFlags(ctx context.Context, ids []string) ([]domain.MemoryFlag, error) {
	out := []domain.MemoryFlag{}
	for part := range slices.Chunk(ids, 500) {
		var args []any
		in := sqlIn(part, sqlArgs(&args))
		flags, err := sqlList(ctx, s.conn(), `SELECT f.memory_id,f.user_id,coalesce(u.username,''),f.verdict,f.note,f.created_at FROM project_memory_flags f LEFT JOIN users u ON u.id=f.user_id
			WHERE f.memory_id`+in+` ORDER BY f.created_at,f.user_id`, args, func(row scanner) (domain.MemoryFlag, error) {
			var f domain.MemoryFlag
			var sealed string
			err := row.Scan(&f.MemoryID, &f.UserID, &f.Username, &f.Verdict, &sealed, &f.CreatedAt)
			if err == nil {
				f.Note, err = s.cipher.decryptWithAAD(sealed, memoryAAD(f.MemoryID), false)
			}
			return f, err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, flags...)
	}
	return out, nil
}

func (s sharedSQL) MemoryVectors(ctx context.Context, model string, ids []string) (map[string][]float32, error) {
	out := map[string][]float32{}
	for part := range slices.Chunk(ids, 500) {
		args := []any{model}
		in := sqlIn(part, sqlArgs(&args))
		err := s.conn().rows(ctx, `SELECT memory_id,vec FROM project_memory_vectors WHERE model=$1 AND memory_id`+in, args, func(row scanner) error {
			var key string
			var raw []byte
			if err := row.Scan(&key, &raw); err != nil {
				return err
			}
			vec := make([]float32, len(raw)/4)
			for i := range vec {
				vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
			}
			out[key] = vec
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s sharedSQL) PutMemoryVectors(ctx context.Context, model string, vectors []domain.MemoryVector) error {
	return s.tx(ctx, func(c sqlConn) error {
		for _, v := range vectors {
			raw := make([]byte, 0, len(v.Vec)*4)
			for _, x := range v.Vec {
				raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(x))
			}
			// A memory reworded in the meantime waits for the vector of its new text.
			if _, err := c.exec(ctx, `INSERT INTO project_memory_vectors(memory_id,model,vec) SELECT id,$2,$3 FROM project_memories WHERE id=$1 AND version=$4
				ON CONFLICT(memory_id) DO UPDATE SET model=excluded.model,vec=excluded.vec`, v.ID, model, raw, v.Version); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s sharedSQL) ArchiveStaleMemories(ctx context.Context, before, waiting time.Time) (int64, error) {
	var n int64
	err := s.tx(ctx, func(c sqlConn) (err error) {
		n, err = c.exec(ctx, `UPDATE project_memories SET status='archived',revision=revision+1 WHERE status IN ('active','pending') AND team_id='' AND confirmed_by='agent' AND (confirmed_at<$1 OR status='pending' AND source='agent' AND confirmed_at<$2)`, before, waiting)
		return err
	})
	return n, err
}

// ---- memory ----

type memoryNote struct {
	memory   domain.ProjectMemory
	versions []domain.MemoryVersion // oldest first
	uses     map[string]int64       // by day
	flags    map[string]domain.MemoryFlag
	model    string
	vec      []float32
}

// view fills in what is counted; callers hold m.mu.
func (n *memoryNote) view() domain.ProjectMemory {
	v := n.memory
	for day, uses := range n.uses {
		if day > usageDay(ruleUseDays) {
			v.Uses += uses
		}
	}
	return v
}

func (m *Memory) ListMemories(_ context.Context, f domain.MemoryFilter) ([]domain.ProjectMemory, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.ProjectMemory{}
	for _, n := range m.notes {
		v := n.view()
		mine := v.UserID != "" && v.UserID == f.UserID || v.TeamID != "" && slices.Contains(f.TeamIDs, v.TeamID) ||
			v.ShareState == domain.ShareRequested && slices.Contains(f.SharedWith, v.ShareTeamID)
		if mine && (len(f.ProjectKeys) == 0 || slices.Contains(f.ProjectKeys, v.ProjectKey)) && (!f.ActiveOnly || v.Status == domain.MemoryActive) {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b domain.ProjectMemory) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (m *Memory) MemoryByID(_ context.Context, id string) (domain.ProjectMemory, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if n, ok := m.notes[id]; ok {
		return n.view(), nil
	}
	return domain.ProjectMemory{}, ErrNotFound
}

func (m *Memory) SaveMemory(_ context.Context, v domain.ProjectMemory) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.canSave(v) {
		return ErrConflict
	}
	m.saveNote(v)
	return nil
}

func (m *Memory) canSave(v domain.ProjectMemory) bool {
	n, ok := m.notes[v.ID]
	return ok == (v.Version > 1) && (!ok || n.memory.Revision == v.Revision)
}

// saveNote stores a version that canSave; callers hold m.mu.
func (m *Memory) saveNote(v domain.ProjectMemory) {
	n, ok := m.notes[v.ID]
	if !ok {
		n = &memoryNote{uses: map[string]int64{}}
		m.notes[v.ID] = n
	}
	v.Uses, v.Revision = 0, v.Revision+1
	n.memory, n.flags, n.vec = v, map[string]domain.MemoryFlag{}, nil
	n.versions = append(n.versions, domain.MemoryVersion{MemoryContent: v.MemoryContent, Version: v.Version, ChangedBy: v.UpdatedBy, CreatedAt: v.UpdatedAt})
}

func (m *Memory) SetMemoryState(_ context.Context, v domain.ProjectMemory, settled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.canSetState(v) {
		return ErrConflict
	}
	m.setNoteState(v, settled)
	return nil
}

func (m *Memory) canSetState(v domain.ProjectMemory) bool {
	n, ok := m.notes[v.ID]
	return ok && n.memory.Revision == v.Revision
}

// setNoteState stores what canSetState; callers hold m.mu.
func (m *Memory) setNoteState(v domain.ProjectMemory, settled bool) {
	n := m.notes[v.ID]
	v.Uses, v.Revision = 0, v.Revision+1
	n.memory = v
	if settled {
		n.flags = map[string]domain.MemoryFlag{}
	}
}

// deleteTeamMemories is the counterpart of the SQL one; callers hold m.mu.
func (m *Memory) deleteTeamMemories(teamID string) {
	delete(m.weekly, domain.MemoryOwner{TeamID: teamID})
	for id, r := range m.reviews {
		if r.TeamID == teamID {
			m.dropReview(id)
		}
	}
	for id, n := range m.notes {
		if n.memory.TeamID == teamID {
			delete(m.notes, id)
		} else if n.memory.ShareTeamID == teamID {
			n.memory.ShareTeamID, n.memory.ShareState = "", ""
			n.memory.Revision++
		}
	}
}

func (m *Memory) DeleteMemory(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.notes[id]; !ok {
		return ErrNotFound
	}
	delete(m.notes, id)
	maps.DeleteFunc(m.suggestions, func(_ string, v *domain.MemorySuggestion) bool {
		return slices.ContainsFunc(v.Memories, func(e domain.MemoryEdition) bool { return e.ID == id })
	})
	return nil
}

func (m *Memory) MemoryVersions(_ context.Context, id string) ([]domain.MemoryVersion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.MemoryVersion{}
	if n, ok := m.notes[id]; ok {
		out = append(out, n.versions...)
	}
	slices.Reverse(out)
	for i, v := range out {
		out[i].ChangedBy = m.users[v.ChangedBy].Username
	}
	return out, nil
}

func (m *Memory) RecordMemoryUses(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		if n, ok := m.notes[id]; ok {
			n.uses[usageDay(0)]++
		}
	}
	return nil
}

func (m *Memory) FlagMemory(_ context.Context, f domain.MemoryFlag) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[f.MemoryID]
	if !ok {
		return ErrNotFound
	}
	n.flags[f.UserID] = f
	return nil
}

func (m *Memory) MemoryFlags(_ context.Context, ids []string) ([]domain.MemoryFlag, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.MemoryFlag{}
	for _, id := range ids {
		if n, ok := m.notes[id]; ok {
			for _, f := range n.flags {
				f.Username = m.users[f.UserID].Username
				out = append(out, f)
			}
		}
	}
	slices.SortFunc(out, func(a, b domain.MemoryFlag) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.UserID, b.UserID))
	})
	return out, nil
}

func (m *Memory) MemoryVectors(_ context.Context, model string, ids []string) (map[string][]float32, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string][]float32{}
	for _, id := range ids {
		if n, ok := m.notes[id]; ok && n.model == model && n.vec != nil {
			out[id] = n.vec
		}
	}
	return out, nil
}

func (m *Memory) PutMemoryVectors(_ context.Context, model string, vectors []domain.MemoryVector) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range vectors {
		if n, ok := m.notes[v.ID]; ok && n.memory.Version == v.Version {
			n.model, n.vec = model, v.Vec
		}
	}
	return nil
}

func (m *Memory) ArchiveStaleMemories(_ context.Context, before, waiting time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var count int64
	for _, n := range m.notes {
		v := &n.memory
		if (v.Status == domain.MemoryActive || v.Status == domain.MemoryPending) && v.TeamID == "" && v.ConfirmedBy == domain.MemoryFromAgent &&
			(v.ConfirmedAt.Before(before) || v.Status == domain.MemoryPending && v.Source == domain.MemoryFromAgent && v.ConfirmedAt.Before(waiting)) {
			v.Status = domain.MemoryArchived
			v.Revision++
			count++
		}
	}
	return count, nil
}
