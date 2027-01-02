package store

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// ---- checkpoints and MCP projects ----

func (s *SQLite) SetUserCheckpoint(ctx context.Context, userID, snapshotID string) error {
	_, err := sqliteExec(ctx, s.w, `INSERT INTO user_checkpoints(user_id,snapshot_id,updated_at) VALUES(?1,?2,?3) ON CONFLICT(user_id) DO UPDATE SET snapshot_id=excluded.snapshot_id, updated_at=excluded.updated_at`, userID, snapshotID, time.Now())
	return err
}
func (s *SQLite) UserCheckpoint(ctx context.Context, userID string) (string, error) {
	id, err := scanText(sqliteQueryRow(ctx, s.r, `SELECT snapshot_id FROM user_checkpoints WHERE user_id=?1`, userID))
	return id, mapSQLError(err)
}
func (s *SQLite) UserOwnsSnapshot(ctx context.Context, userID, snapshotID string) (bool, error) {
	if snapshotID == "" {
		return false, nil
	}
	var owned bool
	err := s.r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_ace_projects WHERE user_id=?1 AND snapshot_id=?2)
		OR EXISTS(SELECT 1 FROM user_checkpoints WHERE user_id=?1 AND snapshot_id=?2)`, userID, snapshotID).Scan(&owned)
	return owned, err
}

// sqliteSeedStats copies the previous snapshot's cached stats to the new one,
// marked stale, so lists show plausible numbers until the next refresh.
func sqliteSeedStats(ctx context.Context, tx *sql.Tx, oldSnap, newSnap string) error {
	if oldSnap == "" || newSnap == "" || oldSnap == newSnap {
		return nil
	}
	_, err := sqliteExec(ctx, tx, `INSERT OR IGNORE INTO snapshot_stats(snapshot_id,model_id,files,bytes,chunks,embedded,complete,updated_at)
		SELECT ?1,model_id,files,bytes,chunks,embedded,0,0 FROM snapshot_stats WHERE snapshot_id=?2 AND EXISTS (SELECT 1 FROM snapshots WHERE id=?1)`, newSnap, oldSnap)
	return err
}

func (s *SQLite) SaveBCEProject(ctx context.Context, userID string, ref domain.BCEProjectRef) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		old, err := scanText(sqliteQueryRow(ctx, tx, `SELECT snapshot_id FROM user_ace_projects WHERE user_id=?1 AND project_name=?2 AND branch=?3`, userID, ref.Name, ref.Branch))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := sqliteExec(ctx, tx, `INSERT INTO user_ace_projects(user_id,project_name,branch,worktree,snapshot_id,updated_at,repo_key) VALUES(?1,?2,?3,?4,?5,?6,?7)
			ON CONFLICT(user_id,project_name,branch) DO UPDATE SET snapshot_id=excluded.snapshot_id, worktree=excluded.worktree, updated_at=excluded.updated_at, repo_key=CASE WHEN excluded.repo_key<>'' THEN excluded.repo_key ELSE repo_key END`,
			userID, ref.Name, ref.Branch, ref.Worktree, ref.SnapshotID, time.Now(), ref.RepoKey); err != nil {
			return err
		}
		return sqliteSeedStats(ctx, tx, old, ref.SnapshotID)
	})
}
func (s *SQLite) EnsureBCEProject(ctx context.Context, userID string, ref domain.BCEProjectRef) (bool, error) {
	n, err := sqliteExec(ctx, s.w, `INSERT INTO user_ace_projects(user_id,project_name,branch,worktree,snapshot_id,updated_at,repo_key) VALUES(?1,?2,?3,?4,'',?5,?6) ON CONFLICT(user_id,project_name,branch) DO NOTHING`, userID, ref.Name, ref.Branch, ref.Worktree, time.Now(), ref.RepoKey)
	return n > 0, err
}
func (s *SQLite) BCEProjectRefs(ctx context.Context, userID string) ([]domain.BCEProjectRef, error) {
	return sqliteList(ctx, s.r, `SELECT project_name, branch, worktree, protected, snapshot_id, repo_key FROM user_ace_projects WHERE user_id=?1 ORDER BY project_name, branch`, []any{userID}, func(row scanner) (domain.BCEProjectRef, error) {
		var ref domain.BCEProjectRef
		err := row.Scan(&ref.Name, &ref.Branch, &ref.Worktree, &ref.Protected, &ref.SnapshotID, &ref.RepoKey)
		return ref, err
	})
}
func (s *SQLite) DeleteBCEProject(ctx context.Context, userID, name, branch string) error {
	_, err := sqliteExec(ctx, s.w, `DELETE FROM user_ace_projects WHERE user_id=?1 AND project_name=?2 AND branch=?3`, userID, name, branch)
	return err
}
func (s *SQLite) SetBCEProjectProtected(ctx context.Context, userID, name, branch string, protected bool) error {
	n, err := sqliteExec(ctx, s.w, `UPDATE user_ace_projects SET protected=?4 WHERE user_id=?1 AND project_name=?2 AND branch=?3`, userID, name, branch, protected)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
func (s *SQLite) RenameBCEJobs(ctx context.Context, userID, from, to string) error {
	_, err := sqliteExec(ctx, s.w, `UPDATE index_jobs SET repository_name=?3 WHERE owner_id=?1 AND repository_name=?2 AND repository_id=''`, userID, from, to)
	return err
}
func (s *SQLite) DetachBCEProject(ctx context.Context, userID, name, branch string) (string, error) {
	var snapID string
	err := s.write(ctx, func(tx *sql.Tx) (err error) {
		if snapID, err = scanText(sqliteQueryRow(ctx, tx, `DELETE FROM user_ace_projects WHERE user_id=?1 AND project_name=?2 AND branch=?3 RETURNING snapshot_id`, userID, name, branch)); err != nil {
			return mapSQLError(err)
		}
		_, err = sqliteExec(ctx, tx, `DELETE FROM index_jobs WHERE owner_id=?1 AND repository_name=?2 AND repository_id=''`, userID, domain.BCEProjectLabel(name, branch))
		return err
	})
	if err != nil {
		return "", err
	}
	return snapID, nil
}

// sqliteUserBlobs lists the interned blob IDs of every snapshot user or team ?1
// holds.
const sqliteUserBlobs = `SELECT DISTINCT sb.blob_id FROM (
		SELECT snapshot_id FROM user_ace_projects WHERE user_id=?1 AND snapshot_id<>''
		UNION SELECT snapshot_id FROM managed_projects WHERE (team_id=?1 OR (team_id='' AND owner_id=?1)) AND snapshot_id<>'') held
	CROSS JOIN snapshots s ON s.id=held.snapshot_id CROSS JOIN snapshot_blobs sb ON sb.snapshot_rid=s.rid`

func (s *SQLite) UserHeldBlobNames(ctx context.Context, userID string, names []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(names) == 0 {
		return out, nil
	}
	err := sqliteQuery(ctx, s.r, `WITH held AS MATERIALIZED (`+sqliteUserBlobs+`)
		SELECT n.name FROM json_each(?2) j CROSS JOIN blob_names n ON n.name=j.value
		WHERE n.id IN (SELECT blob_id FROM held) AND EXISTS (SELECT 1 FROM blobs b WHERE b.name=n.name)`, []any{userID, names}, func(row scanner) error {
		name, err := scanText(row)
		out[name] = true
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (s *SQLite) UserStorageBytes(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := s.r.QueryRowContext(ctx, `SELECT coalesce(sum(b.size),0) FROM (`+sqliteUserBlobs+`) held CROSS JOIN blob_names n ON n.id=held.blob_id CROSS JOIN blobs b ON b.name=n.name`, userID).Scan(&total)
	return total, err
}

func (s *SQLite) ListBCEProjects(ctx context.Context, userID, modelID string) ([]domain.BCEProject, error) {
	return s.listBCEProjects(ctx, `WHERE p.user_id=?1`, []any{userID}, modelID)
}
func (s *SQLite) ListAllBCEProjects(ctx context.Context, modelID string) ([]domain.BCEProject, error) {
	return s.listBCEProjects(ctx, ``, nil, modelID)
}
func (s *SQLite) listBCEProjects(ctx context.Context, filter string, args []any, modelID string) ([]domain.BCEProject, error) {
	out, err := sqliteList(ctx, s.r, `SELECT p.user_id, u.username, p.project_name, p.branch, p.worktree, p.protected, p.snapshot_id, p.updated_at
		FROM user_ace_projects p JOIN users u ON u.id=p.user_id `+filter+` ORDER BY p.updated_at DESC`, args, func(row scanner) (domain.BCEProject, error) {
		var pr domain.BCEProject
		err := row.Scan(&pr.OwnerID, &pr.OwnerUsername, &pr.Name, &pr.Branch, &pr.Worktree, &pr.Protected, &pr.SnapshotID, &pr.UpdatedAt)
		return pr, err
	})
	if err != nil {
		return nil, err
	}
	refs := make([]*domain.BCEProject, len(out))
	for i := range out {
		refs[i] = &out[i]
	}
	return out, s.fillStats(ctx, refs, modelID)
}
func (s *SQLite) BCEProjectTotals(ctx context.Context, modelID string) (map[string]domain.BCEProjectTotals, error) {
	out := map[string]domain.BCEProjectTotals{}
	err := sqliteQuery(ctx, s.r, `SELECT p.user_id, count(*), coalesce(sum(st.bytes),0) FROM (
			SELECT user_id, snapshot_id FROM user_ace_projects UNION ALL SELECT CASE WHEN team_id<>'' THEN team_id ELSE owner_id END, snapshot_id FROM managed_projects) p
		LEFT JOIN snapshot_stats st ON st.snapshot_id=p.snapshot_id AND st.model_id=?1 GROUP BY p.user_id`, []any{modelID}, func(row scanner) error {
		var id string
		var t domain.BCEProjectTotals
		err := row.Scan(&id, &t.Projects, &t.StorageBytes)
		out[id] = t
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---- snapshot statistics ----

// fillStats copies cached per-snapshot aggregates into the projects. It never
// computes inside the request: missing or stale rows are queued for the
// background worker, and complete ones are final (snapshots are immutable).
func (s *SQLite) fillStats(ctx context.Context, projects []*domain.BCEProject, modelID string) error {
	ids, seen := []string{}, map[string]bool{}
	for _, p := range projects {
		if p.SnapshotID != "" && !seen[p.SnapshotID] {
			seen[p.SnapshotID] = true
			ids = append(ids, p.SnapshotID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	stats, fresh := map[string]snapStat{}, map[string]bool{}
	err := sqliteQuery(ctx, s.r, `SELECT snapshot_id,files,bytes,chunks,embedded, complete OR updated_at>?3 FROM snapshot_stats WHERE model_id=?1 AND snapshot_id IN (SELECT value FROM json_each(?2))`, []any{modelID, ids, time.Now().Add(-snapshotStatsTTL)}, func(row scanner) error {
		var id string
		var st snapStat
		var ok bool
		err := row.Scan(&id, &st.files, &st.bytes, &st.chunks, &st.embedded, &ok)
		stats[id], fresh[id] = st, ok
		return err
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !fresh[id] {
			s.queueSnapshotStats(id, modelID)
		}
	}
	for _, p := range projects {
		if st, ok := stats[p.SnapshotID]; ok {
			p.FileCount, p.StorageBytes, p.ChunkCount, p.EmbeddedCount = int(st.files), st.bytes, int(st.chunks), int(st.embedded)
		}
	}
	return nil
}

// queueSnapshotStats schedules one refresh on the single stats worker.
func (s *SQLite) queueSnapshotStats(snapshotID, modelID string) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	if s.stopCtx.Err() != nil {
		return
	}
	s.statsPending[statsKey{snapshotID: snapshotID, modelID: modelID}] = struct{}{}
	if s.statsRunning {
		return
	}
	s.statsRunning = true
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		for {
			s.statsMu.Lock()
			var item statsKey
			for item = range s.statsPending {
				break
			}
			if item.snapshotID == "" || s.stopCtx.Err() != nil {
				s.statsRunning = false
				s.statsMu.Unlock()
				return
			}
			delete(s.statsPending, item)
			s.statsMu.Unlock()
			ctx, cancel := context.WithTimeout(s.stopCtx, 2*time.Minute)
			if err := s.refreshSnapshotStats(ctx, item.snapshotID, item.modelID); err != nil && s.stopCtx.Err() == nil {
				slog.Warn("snapshot stats refresh failed", "snapshot", item.snapshotID, "err", err)
			}
			cancel()
		}
	}()
}

// refreshSnapshotStats aggregates on a read connection, so only the final
// one-row upsert occupies the writer.
func (s *SQLite) refreshSnapshotStats(ctx context.Context, snapshotID, modelID string) error {
	var st snapStat
	if err := s.r.QueryRowContext(ctx, `WITH sb AS MATERIALIZED (`+sqliteSnapshotNames+`),
		bs AS (SELECT count(DISTINCT `+sqliteLogicalPath+`) AS files, coalesce(sum(b.size),0) AS bytes FROM sb CROSS JOIN blobs b ON b.name=sb.name),
		cs AS (SELECT count(*) AS chunks, coalesce(sum(`+sqliteEmbedded+`),0) AS embedded FROM sb CROSS JOIN chunks c ON c.blob_name=sb.name)
		SELECT bs.files, bs.bytes, cs.chunks, cs.embedded FROM bs, cs`, snapshotID, modelID).Scan(&st.files, &st.bytes, &st.chunks, &st.embedded); err != nil {
		return err
	}
	complete := st.files == 0 || (st.chunks > 0 && st.embedded >= st.chunks)
	_, err := sqliteExec(ctx, s.w, `INSERT INTO snapshot_stats(snapshot_id,model_id,files,bytes,chunks,embedded,complete,updated_at)
		SELECT ?1,?2,?3,?4,?5,?6,?7,?8 WHERE EXISTS (SELECT 1 FROM snapshots WHERE id=?1)
		ON CONFLICT(snapshot_id,model_id) DO UPDATE SET files=excluded.files,bytes=excluded.bytes,chunks=excluded.chunks,embedded=excluded.embedded,complete=excluded.complete,updated_at=excluded.updated_at`,
		snapshotID, modelID, st.files, st.bytes, st.chunks, st.embedded, complete, time.Now())
	return err
}

// ---- purge and orphan collection ----

// Batches are far smaller than Postgres': each one holds the only write
// connection, and online searches and uploads queue behind it.
const (
	sqliteSnapshotBatch = 5
	sqliteBlobBatch     = 100
	sqliteRowBatch      = 1000
	sqliteBatchPause    = 50 * time.Millisecond
)

// sqliteUnpinned holds for snapshot rows (alias s) no project, managed
// project, checkpoint or repository keeps alive.
const sqliteUnpinned = `s.repository_id=''
	AND NOT EXISTS (SELECT 1 FROM user_ace_projects p WHERE p.snapshot_id=s.id)
	AND NOT EXISTS (SELECT 1 FROM managed_projects m WHERE m.snapshot_id=s.id)
	AND NOT EXISTS (SELECT 1 FROM user_checkpoints u WHERE u.snapshot_id=s.id)`

// sqliteUnreferenced holds for blob rows (alias b) nothing lists.
const sqliteUnreferenced = `NOT EXISTS (SELECT 1 FROM blob_names n JOIN snapshot_blobs sb ON sb.blob_id=n.id WHERE n.name=b.name)
	AND NOT EXISTS (SELECT 1 FROM repository_files r WHERE r.blob_name=b.name)`

// deleteBatches runs stmt (keys as JSON in ?1, extra from ?2) over keys. Every
// batch re-checks its conditions, so anything reused meanwhile survives.
func (s *SQLite) deleteBatches(ctx context.Context, keys []string, size int, stmt string, extra []any, onBatch func([]string)) (int64, error) {
	var total int64
	for start := 0; start < len(keys); start += size {
		batch := keys[start:min(start+size, len(keys))]
		n, err := sqliteExec(ctx, s.w, stmt, append([]any{batch}, extra...)...)
		if err != nil {
			return total, err
		}
		total += n
		if n > 0 && onBatch != nil {
			onBatch(batch)
		}
		if err := sleepCtx(ctx, sqliteBatchPause); err != nil {
			return total, err
		}
	}
	return total, nil
}

// deleteUntilDone repeats a LIMIT-ed delete until it runs out of rows.
func (s *SQLite) deleteUntilDone(ctx context.Context, stmt string, args ...any) (int64, error) {
	var total int64
	for {
		n, err := sqliteExec(ctx, s.w, stmt, args...)
		total += n
		if err != nil || n < sqliteRowBatch {
			return total, err
		}
		if err := sleepCtx(ctx, sqliteBatchPause); err != nil {
			return total, err
		}
	}
}

func (s *SQLite) deleteSnapshots(ctx context.Context, ids []string) (int64, error) {
	return s.deleteBatches(ctx, ids, sqliteSnapshotBatch, `DELETE FROM snapshots AS s WHERE s.id IN (SELECT value FROM json_each(?1)) AND `+sqliteUnpinned, nil, func(batch []string) {
		s.cache.invalidateSnapshots(batch...)
	})
}

func (s *SQLite) deleteBlobs(ctx context.Context, names []string, notAfter time.Time) (int64, error) {
	return s.deleteBatches(ctx, names, sqliteBlobBatch, `DELETE FROM blobs AS b WHERE b.name IN (SELECT value FROM json_each(?1)) AND b.created_at<=?2 AND `+sqliteUnreferenced, []any{notAfter}, func(batch []string) {
		s.cache.invalidate(batch...)
	})
}

func (s *SQLite) PurgeBCESnapshot(ctx context.Context, userID, snapID string) error {
	// Same write barrier as Postgres: anything created or touched after this
	// point is spared.
	startedAt := time.Now()
	doomed, err := sqliteList(ctx, s.r, `WITH target AS MATERIALIZED (
			SELECT sb.blob_id FROM snapshots s CROSS JOIN snapshot_blobs sb ON sb.snapshot_rid=s.rid WHERE s.id=?1
		), shared AS MATERIALIZED (
			SELECT sb.snapshot_rid, count(*) AS n FROM target t CROSS JOIN snapshot_blobs sb ON sb.blob_id=t.blob_id GROUP BY sb.snapshot_rid
		)
		SELECT s.id FROM snapshots s LEFT JOIN shared o ON o.snapshot_rid=s.rid
		WHERE s.repository_id=''
		  AND (s.id=?1 OR (s.created_at<=?3 AND o.n>0
			AND o.n*2 >= min((SELECT count(*) FROM snapshot_blobs x WHERE x.snapshot_rid=s.rid),(SELECT count(*) FROM target))))
		  AND NOT EXISTS (SELECT 1 FROM user_ace_projects p WHERE p.snapshot_id=s.id)
		  AND NOT EXISTS (SELECT 1 FROM managed_projects m WHERE m.snapshot_id=s.id)
		  AND NOT EXISTS (SELECT 1 FROM user_checkpoints u WHERE u.snapshot_id=s.id AND (u.user_id<>?2 OR s.id<>?1))`, []any{snapID, userID, startedAt}, scanText)
	if err != nil || len(doomed) == 0 {
		return err
	}
	candidates, err := sqliteList(ctx, s.r, `SELECT DISTINCT n.name FROM json_each(?1) j CROSS JOIN snapshots s ON s.id=j.value CROSS JOIN snapshot_blobs sb ON sb.snapshot_rid=s.rid CROSS JOIN blob_names n ON n.id=sb.blob_id`, []any{doomed}, scanText)
	if err != nil {
		return err
	}
	for _, id := range doomed {
		if id == snapID {
			if _, err := sqliteExec(ctx, s.w, `DELETE FROM user_checkpoints WHERE user_id=?1 AND snapshot_id=?2`, userID, snapID); err != nil {
				return err
			}
		}
	}
	if _, err := s.deleteSnapshots(ctx, doomed); err != nil {
		return err
	}
	if _, err := s.deleteBlobs(ctx, candidates, startedAt); err != nil {
		return err
	}
	s.reclaimQuietly(ctx)
	return nil
}

func (s *SQLite) CollectOrphans(ctx context.Context, grace time.Duration) (out OrphanCounts, err error) {
	// Return whatever was freed even when the sweep stops early.
	defer s.reclaimQuietly(ctx)
	cutoff := time.Now().Add(-grace)
	snapshots, err := sqliteList(ctx, s.r, `SELECT s.id FROM snapshots s WHERE s.created_at<?1 AND `+sqliteUnpinned, []any{cutoff}, scanText)
	if err != nil {
		return out, err
	}
	// The per-batch re-check has no age condition: CreateSnapshot may refresh
	// a listed snapshot before its project row points at it.
	out.Snapshots, err = s.deleteBatches(ctx, snapshots, sqliteSnapshotBatch, `DELETE FROM snapshots AS s WHERE s.id IN (SELECT value FROM json_each(?1)) AND s.created_at<?2 AND `+sqliteUnpinned, []any{cutoff}, func(batch []string) {
		s.cache.invalidateSnapshots(batch...)
	})
	if err != nil {
		return out, err
	}
	blobs, err := sqliteList(ctx, s.r, `SELECT b.name FROM blobs b WHERE b.created_at<?1 AND `+sqliteUnreferenced, []any{cutoff}, scanText)
	if err != nil {
		return out, err
	}
	if out.Blobs, err = s.deleteBlobs(ctx, blobs, cutoff); err != nil {
		return out, err
	}
	hashes, err := sqliteList(ctx, s.r, `SELECT DISTINCT h.content_hash FROM hash_vectors h WHERE NOT EXISTS (SELECT 1 FROM chunks c WHERE c.content_hash=h.content_hash AND c.content_hash<>'')`, nil, scanText)
	if err != nil {
		return out, err
	}
	if out.Vectors, err = s.deleteBatches(ctx, hashes, sqliteBlobBatch*5, `DELETE FROM hash_vectors AS h WHERE h.content_hash IN (SELECT value FROM json_each(?1))
		AND NOT EXISTS (SELECT 1 FROM chunks c WHERE c.content_hash=h.content_hash AND c.content_hash<>'')`, nil, nil); err != nil {
		return out, err
	}
	if _, err = s.deleteUntilDone(ctx, `DELETE FROM blob_names WHERE id IN (SELECT n.id FROM blob_names n WHERE NOT EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id=n.id) LIMIT ?1)`, sqliteRowBatch); err != nil {
		return out, err
	}
	if out.Metrics, err = s.deleteUntilDone(ctx, `DELETE FROM metrics WHERE id IN (SELECT id FROM metrics WHERE recorded_at<?1 LIMIT ?2)`, time.Now().Add(-metricsRetention), sqliteRowBatch); err != nil {
		return out, err
	}
	values, err := s.GetSettings(ctx)
	if err != nil {
		return out, err
	}
	if out.Audits, err = s.deleteUntilDone(ctx, `DELETE FROM audit_events WHERE id IN (SELECT id FROM audit_events WHERE created_at<?1 LIMIT ?2)`, time.Now().AddDate(0, 0, -AuditDays(values)), sqliteRowBatch); err != nil {
		return out, err
	}
	return out, s.DeleteExpiredSessions(ctx)
}
