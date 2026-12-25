package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"sort"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// ---- blobs and chunks ----

func (s *SQLite) PutBlobWithChunks(ctx context.Context, b domain.Blob, chunks []domain.Chunk, _ []domain.ChunkPosting) error {
	encrypted, err := s.encryptWithAAD(b.Content, blobAAD(b.Name))
	if err != nil {
		return err
	}
	wrote := false
	err = s.write(ctx, func(tx *sql.Tx) error {
		if _, err := sqliteExec(ctx, tx, `INSERT INTO blobs(name,path,size,created_at,content) VALUES(?1,?2,?3,?4,?5)
			ON CONFLICT(name) DO UPDATE SET created_at=max(created_at, excluded.created_at)`, b.Name, b.Path, len(encrypted), b.CreatedAt, []byte(encrypted)); err != nil {
			return err
		}
		wrote, err = sqliteInsertChunks(ctx, tx, b.Name, chunks)
		return err
	})
	if err == nil && wrote {
		s.cache.invalidate(b.Name)
	}
	return err
}

func (s *SQLite) PutChunks(ctx context.Context, blobName string, chunks []domain.Chunk, _ []domain.ChunkPosting) error {
	wrote := false
	err := s.write(ctx, func(tx *sql.Tx) (err error) {
		wrote, err = sqliteInsertChunks(ctx, tx, blobName, chunks)
		return err
	})
	if err == nil && wrote {
		s.cache.invalidate(blobName)
	}
	return err
}

// sqliteInsertChunks is a no-op for a blob that already has chunks.
func sqliteInsertChunks(ctx context.Context, tx *sql.Tx, blobName string, chunks []domain.Chunk) (bool, error) {
	if len(chunks) == 0 {
		return false, nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chunks WHERE blob_name=?1)`, blobName).Scan(&exists); err != nil || exists {
		return false, err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO chunks(id,blob_name,seq,symbol,symbol_kind,start_line,end_line,language,token_count,summary,content_hash) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11) ON CONFLICT(id) DO NOTHING`)
	if err != nil {
		return false, err
	}
	defer stmt.Close()
	for _, c := range chunks {
		if _, err := stmt.ExecContext(ctx, c.ID, c.BlobName, c.Seq, c.Symbol, c.SymbolKind, c.StartLine, c.EndLine, c.Language, c.TokenCount, c.Summary, c.ContentHash); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (s *SQLite) ExistingBlobNames(ctx context.Context, names []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(names) == 0 {
		return out, nil
	}
	stale := []string{}
	staleBefore := time.Now().Add(-24 * time.Hour)
	err := sqliteQuery(ctx, s.r, `SELECT b.name, b.created_at FROM json_each(?1) j CROSS JOIN blobs b ON b.name=j.value`, []any{names}, func(row scanner) error {
		var name string
		var created time.Time
		if err := row.Scan(&name, &created); err != nil {
			return err
		}
		if !out[name] && created.Before(staleBefore) {
			stale = append(stale, name)
		}
		out[name] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Write barrier for orphan GC, as in Postgres: the caller is about to skip
	// re-uploading these. A blob the GC removed between the read and this
	// update must not be reported as present, so the update decides.
	if len(stale) > 0 {
		touched, err := sqliteList(ctx, s.w, `UPDATE blobs SET created_at=?2 WHERE name IN (SELECT value FROM json_each(?1)) RETURNING name`, []any{stale, time.Now()}, scanText)
		if err != nil {
			return nil, err
		}
		for _, name := range stale {
			delete(out, name)
		}
		for _, name := range touched {
			out[name] = true
		}
	}
	return out, nil
}

func (s *SQLite) BlobsByNames(ctx context.Context, names []string) ([]domain.Blob, error) {
	if len(names) == 0 {
		return []domain.Blob{}, nil
	}
	hit, miss, snap := s.cache.blobs(names)
	if len(miss) == 0 {
		return hit, nil
	}
	fetched, err := sqliteList(ctx, s.r, `SELECT b.name,b.path,b.content,b.created_at FROM json_each(?1) j CROSS JOIN blobs b ON b.name=j.value`, []any{miss}, func(row scanner) (domain.Blob, error) {
		var b domain.Blob
		var encrypted string
		err := row.Scan(&b.Name, &b.Path, &encrypted, &b.CreatedAt)
		if err == nil {
			b.Content, err = s.decryptWithAAD(encrypted, blobAAD(b.Name), true)
		}
		return b, err
	})
	if err != nil {
		return nil, err
	}
	s.cache.putBlobs(snap, fetched)
	return append(hit, fetched...), nil
}

func (s *SQLite) ReplaceRepositoryFiles(ctx context.Context, repo string, upserts []domain.RepositoryFile, deleted []string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := sqliteExec(ctx, tx, `DELETE FROM repository_files WHERE repository_id=?1 AND path IN (SELECT value FROM json_each(?2))`, repo, deleted); err != nil {
			return err
		}
		for _, f := range upserts {
			if _, err := sqliteExec(ctx, tx, `INSERT INTO repository_files(repository_id,blob_name,path,content_hash,line_count,language,updated_at) VALUES(?1,?2,?3,?4,?5,?6,?7)
				ON CONFLICT(repository_id,path) DO UPDATE SET blob_name=excluded.blob_name,content_hash=excluded.content_hash,line_count=excluded.line_count,language=excluded.language,updated_at=excluded.updated_at`,
				repo, f.BlobName, f.Path, f.ContentHash, f.LineCount, f.Language, f.UpdatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLite) RepositoryFiles(ctx context.Context, repo string) ([]domain.RepositoryFile, error) {
	return sqliteList(ctx, s.r, `SELECT rf.repository_id,rf.blob_name,rf.path,b.content,rf.content_hash,rf.line_count,rf.language,rf.updated_at FROM repository_files rf JOIN blobs b ON b.name=rf.blob_name WHERE rf.repository_id=?1 ORDER BY rf.path`, []any{repo}, func(row scanner) (domain.RepositoryFile, error) {
		var f domain.RepositoryFile
		var encrypted string
		err := row.Scan(&f.RepositoryID, &f.BlobName, &f.Path, &encrypted, &f.ContentHash, &f.LineCount, &f.Language, &f.UpdatedAt)
		if err == nil {
			f.Content, err = s.decryptWithAAD(encrypted, blobAAD(f.BlobName), true)
		}
		return f, err
	})
}

func (s *SQLite) ChunksByBlobNames(ctx context.Context, names []string) ([]domain.Chunk, error) {
	if len(names) == 0 {
		return []domain.Chunk{}, nil
	}
	byBlob, miss, snap := s.cache.chunks(names)
	if len(miss) > 0 {
		fetched := map[string][]domain.Chunk{}
		err := sqliteQuery(ctx, s.r, `SELECT c.id,c.blob_name,c.seq,c.symbol,c.symbol_kind,c.start_line,c.end_line,c.language,c.token_count,c.summary,c.content_hash
			FROM json_each(?1) j CROSS JOIN chunks c ON c.blob_name=j.value`, []any{miss}, func(row scanner) error {
			var c domain.Chunk
			if err := row.Scan(&c.ID, &c.BlobName, &c.Seq, &c.Symbol, &c.SymbolKind, &c.StartLine, &c.EndLine, &c.Language, &c.TokenCount, &c.Summary, &c.ContentHash); err != nil {
				return err
			}
			fetched[c.BlobName] = append(fetched[c.BlobName], c)
			return nil
		})
		if err != nil {
			return nil, err
		}
		for name, chunks := range fetched {
			slices.SortFunc(chunks, func(a, b domain.Chunk) int { return a.Seq - b.Seq })
			byBlob[name] = chunks
		}
		s.cache.putChunks(snap, fetched)
	}
	blobNames := make([]string, 0, len(byBlob))
	total := 0
	for name, chunks := range byBlob {
		blobNames = append(blobNames, name)
		total += len(chunks)
	}
	slices.Sort(blobNames)
	out := make([]domain.Chunk, 0, total)
	for _, name := range blobNames {
		out = append(out, byBlob[name]...)
	}
	return out, nil
}

func (s *SQLite) UpdateChunkSummaries(ctx context.Context, summaries map[string]string) error {
	if len(summaries) == 0 {
		return nil
	}
	ids := make([]string, 0, len(summaries))
	err := s.write(ctx, func(tx *sql.Tx) error {
		for id, summary := range summaries {
			ids = append(ids, id)
			if _, err := sqliteExec(ctx, tx, `UPDATE chunks SET summary=?2 WHERE id=?1`, id, summary); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.cache.invalidateChunkIDs(ids)
	}
	return err
}

// ChunkPostings has nothing to return: this backend never stored postings, and
// callers tokenize chunks without them on the fly.
func (s *SQLite) ChunkPostings(context.Context, []string, []domain.Chunk) (map[string]map[string]int, error) {
	return map[string]map[string]int{}, nil
}

func (s *SQLite) BlobPaths(ctx context.Context, names []string) (map[string]string, error) {
	out := make(map[string]string, len(names))
	if len(names) == 0 {
		return out, nil
	}
	hit, miss, snap := s.cache.lightFacts(names, func(l *lightEntry) bool { return l.hasPath })
	for name, l := range hit {
		out[name] = l.path
	}
	if len(miss) == 0 {
		return out, nil
	}
	found := make([]string, 0, len(miss))
	err := sqliteQuery(ctx, s.r, `SELECT b.name,b.path FROM json_each(?1) j CROSS JOIN blobs b ON b.name=j.value`, []any{miss}, func(row scanner) error {
		var name, path string
		if err := row.Scan(&name, &path); err != nil {
			return err
		}
		out[name] = path
		found = append(found, name)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.cache.putLight(snap, found, func(name string, l *lightEntry) { l.path, l.hasPath = out[name], true })
	return out, nil
}

func (s *SQLite) BlobChunkCounts(ctx context.Context, names []string) (map[string]int, error) {
	out := map[string]int{}
	if len(names) == 0 {
		return out, nil
	}
	hit, miss, snap := s.cache.lightFacts(names, func(l *lightEntry) bool { return l.hasCount })
	for name, l := range hit {
		if l.count > 0 {
			out[name] = l.count
		}
	}
	if len(miss) == 0 {
		return out, nil
	}
	err := sqliteQuery(ctx, s.r, `SELECT c.blob_name, count(*) FROM json_each(?1) j CROSS JOIN chunks c ON c.blob_name=j.value GROUP BY c.blob_name`, []any{miss}, func(row scanner) error {
		var name string
		var n int
		if err := row.Scan(&name, &n); err != nil {
			return err
		}
		out[name] = n
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.cache.putLight(snap, miss, func(name string, l *lightEntry) { l.count, l.hasCount = out[name], true })
	return out, nil
}

func (s *SQLite) BlobSymbols(ctx context.Context, names []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(names) == 0 {
		return out, nil
	}
	hit, miss, snap := s.cache.lightFacts(names, func(l *lightEntry) bool { return l.hasSymbols })
	for name, l := range hit {
		if len(l.symbols) > 0 {
			out[name] = l.symbols
		}
	}
	if len(miss) == 0 {
		return out, nil
	}
	fetched := map[string][]string{}
	err := sqliteQuery(ctx, s.r, `SELECT DISTINCT c.blob_name, c.symbol FROM json_each(?1) j CROSS JOIN chunks c ON c.blob_name=j.value WHERE c.symbol <> ''`, []any{miss}, func(row scanner) error {
		var name, symbol string
		if err := row.Scan(&name, &symbol); err != nil {
			return err
		}
		fetched[name] = append(fetched[name], symbol)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.cache.putLight(snap, miss, func(name string, l *lightEntry) { l.symbols, l.hasSymbols = slices.Clone(fetched[name]), true })
	for name, symbols := range fetched {
		out[name] = symbols
	}
	return out, nil
}

// ---- vectors ----

func encodeVector(v []float32) []byte {
	out := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(f))
	}
	return out
}

// quantizeVector is pgvector's binary_quantize: one bit per component, set
// when it is positive. The result is padded to whole 64-bit words.
func quantizeVector(v []float32) []byte {
	out := make([]byte, (len(v)+63)/64*8)
	for i, f := range v {
		if f > 0 {
			out[i/8] |= 1 << (i % 8)
		}
	}
	return out
}

// hammingDistance compares two sketches; ok is false for different widths.
func hammingDistance(a, b []byte) (n int, ok bool) {
	if len(a) != len(b) {
		return 0, false
	}
	for ; len(a) >= 8; a, b = a[8:], b[8:] {
		n += bits.OnesCount64(binary.LittleEndian.Uint64(a) ^ binary.LittleEndian.Uint64(b))
	}
	return n, true
}

// dotEncoded is the inner product of a query and a stored vector; ok is false
// when the stored bytes do not hold exactly len(q) components.
func dotEncoded(q []float32, raw []byte) (sum float64, ok bool) {
	if len(raw) != 4*len(q) {
		return 0, false
	}
	for i, f := range q {
		sum += float64(f) * float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:])))
	}
	return sum, true
}

func (s *SQLite) PutEmbeddings(ctx context.Context, embeddings []domain.ChunkEmbedding) error {
	if len(embeddings) == 0 {
		return nil
	}
	for i := range embeddings {
		e := &embeddings[i]
		if !validVector(e.Vector, e.Dims) {
			return fmt.Errorf("invalid embedding vector for chunk %s (dims=%d len=%d)", e.ChunkID, e.Dims, len(e.Vector))
		}
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, e := range embeddings {
			table, column, key := "hash_vectors", "content_hash", e.ContentHash
			if key == "" {
				table, column, key = "chunk_vectors", "chunk_id", e.ChunkID
			}
			if _, err := sqliteExec(ctx, tx, `INSERT INTO `+table+`(`+column+`,model_id,dims,sketch,vec) VALUES(?1,?2,?3,?4,?5)
				ON CONFLICT(`+column+`,model_id) DO UPDATE SET dims=excluded.dims,sketch=excluded.sketch,vec=excluded.vec`,
				key, e.ModelID, len(e.Vector), quantizeVector(e.Vector), encodeVector(e.Vector)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLite) EmbeddingsByChunkIDs(ctx context.Context, chunkIDs []string, modelID string) (map[string][]float32, error) {
	out := map[string][]float32{}
	if len(chunkIDs) == 0 {
		return out, nil
	}
	err := sqliteQuery(ctx, s.r, `
		SELECT c.id, e.vec FROM json_each(?2) j CROSS JOIN chunks c ON c.id=j.value CROSS JOIN hash_vectors e ON e.content_hash=c.content_hash AND e.model_id=?1 WHERE c.content_hash<>''
		UNION ALL
		SELECT e.chunk_id, e.vec FROM json_each(?2) j CROSS JOIN chunk_vectors e ON e.chunk_id=j.value AND e.model_id=?1`, []any{modelID, chunkIDs}, func(row scanner) error {
		var id string
		var raw sql.RawBytes
		if err := row.Scan(&id, &raw); err != nil {
			return err
		}
		out[id] = decodeVector(raw)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SQLite) VectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32) (map[string]float64, error) {
	out := map[string]float64{}
	if len(chunks) == 0 || len(query) == 0 {
		return out, nil
	}
	idsByHash := map[string][]string{}
	hashes, legacyIDs := []string{}, []string{}
	for _, c := range chunks {
		if c.ContentHash == "" {
			legacyIDs = append(legacyIDs, c.ID)
			continue
		}
		if _, ok := idsByHash[c.ContentHash]; !ok {
			hashes = append(hashes, c.ContentHash)
		}
		idsByHash[c.ContentHash] = append(idsByHash[c.ContentHash], c.ID)
	}
	score := func(table, column string, keys []string, emit func(key string, v float64)) error {
		if len(keys) == 0 {
			return nil
		}
		return sqliteQuery(ctx, s.r, `SELECT e.`+column+`, e.vec FROM json_each(?1) j CROSS JOIN `+table+` e ON e.`+column+`=j.value AND e.model_id=?2 WHERE e.dims=?3`, []any{keys, modelID, len(query)}, func(row scanner) error {
			var key string
			var raw sql.RawBytes
			if err := row.Scan(&key, &raw); err != nil {
				return err
			}
			if v, ok := dotEncoded(query, raw); ok {
				emit(key, v)
			}
			return nil
		})
	}
	if err := score("hash_vectors", "content_hash", hashes, func(hash string, v float64) {
		for _, id := range idsByHash[hash] {
			out[id] = v
		}
	}); err != nil {
		return nil, err
	}
	if err := score("chunk_vectors", "chunk_id", legacyIDs, func(id string, v float64) { out[id] = v }); err != nil {
		return nil, err
	}
	return out, nil
}

// CoarseVectorScores implements CoarseVectorScorer with the same selection
// rule as Postgres: nearest n hashes by sketch, then exact scores.
func (s *SQLite) CoarseVectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32, n int) (map[string]float64, []string, error) {
	seen := map[string]bool{}
	hashes := []string{}
	for _, c := range chunks {
		if c.ContentHash != "" && !seen[c.ContentHash] {
			seen[c.ContentHash] = true
			hashes = append(hashes, c.ContentHash)
		}
	}
	if n <= 0 || len(hashes) <= n || len(query) == 0 {
		scores, err := s.VectorScores(ctx, chunks, modelID, query)
		return scores, nil, err
	}
	sketch := quantizeVector(query)
	rows := make([]coarseRow, 0, len(hashes))
	err := sqliteQuery(ctx, s.r, `SELECT e.content_hash, e.sketch FROM json_each(?1) j CROSS JOIN hash_vectors e ON e.content_hash=j.value AND e.model_id=?2 WHERE e.dims=?3`, []any{hashes, modelID, len(query)}, func(row scanner) error {
		var hash string
		var raw sql.RawBytes
		if err := row.Scan(&hash, &raw); err != nil {
			return err
		}
		d, ok := hammingDistance(sketch, raw)
		rows = append(rows, coarseRow{hash: hash, dist: sql.NullFloat64{Float64: float64(d), Valid: ok}})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	refine, skipped := selectCoarse(chunks, rows, n)
	scores, err := s.VectorScores(ctx, refine, modelID, query)
	return scores, skipped, err
}

// TopVectorBlobs ranks files by their closest head-chunk sketch, reading only
// sketches: about 6 MB for a 12k-file workspace instead of 190 MB of vectors.
func (s *SQLite) TopVectorBlobs(ctx context.Context, names []string, modelID string, query []float32, k int) ([]string, error) {
	if len(names) == 0 || len(query) == 0 || k <= 0 {
		return []string{}, nil
	}
	sketch := quantizeVector(query)
	best := map[string]int{}
	collect := func(row scanner) error {
		var name string
		var raw sql.RawBytes
		if err := row.Scan(&name, &raw); err != nil {
			return err
		}
		if d, ok := hammingDistance(sketch, raw); ok {
			if cur, seen := best[name]; !seen || d < cur {
				best[name] = d
			}
		}
		return nil
	}
	args := []any{names, modelID, len(query)}
	if err := sqliteQuery(ctx, s.r, `SELECT c.blob_name, e.sketch FROM json_each(?1) j CROSS JOIN chunks c ON c.blob_name=j.value AND c.seq<4
		CROSS JOIN hash_vectors e ON e.content_hash=c.content_hash AND e.model_id=?2 WHERE c.content_hash<>'' AND e.dims=?3`, args, collect); err != nil {
		return nil, err
	}
	var hashless bool
	if err := s.r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chunk_vectors)`).Scan(&hashless); err != nil {
		return nil, err
	}
	if hashless {
		if err := sqliteQuery(ctx, s.r, `SELECT c.blob_name, e.sketch FROM json_each(?1) j CROSS JOIN chunks c ON c.blob_name=j.value AND c.seq<4
			CROSS JOIN chunk_vectors e ON e.chunk_id=c.id AND e.model_id=?2 WHERE c.content_hash='' AND e.dims=?3`, args, collect); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(best))
	for name := range best {
		out = append(out, name)
	}
	sort.Slice(out, func(i, j int) bool {
		if best[out[i]] != best[out[j]] {
			return best[out[i]] < best[out[j]]
		}
		return out[i] < out[j]
	})
	return out[:min(k, len(out))], nil
}

func (s *SQLite) BlobsMissingEmbeddings(ctx context.Context, modelID string, dims, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	return sqliteList(ctx, s.r, `SELECT DISTINCT c.blob_name FROM chunks c WHERE
		(c.content_hash='' AND NOT EXISTS (SELECT 1 FROM chunk_vectors v WHERE v.chunk_id=c.id AND v.model_id=?1 AND (?2=0 OR v.dims=?2)))
		OR (c.content_hash<>'' AND NOT EXISTS (SELECT 1 FROM hash_vectors v WHERE v.content_hash=c.content_hash AND v.model_id=?1 AND (?2=0 OR v.dims=?2)))
		LIMIT ?3`, []any{modelID, dims, limit}, scanText)
}

// ---- snapshots ----

func (s *SQLite) CreateSnapshot(ctx context.Context, snap domain.Snapshot) error {
	gen := s.cache.snapshotGen()
	err := s.write(ctx, func(tx *sql.Tx) error {
		var rid int64
		if err := sqliteQueryRow(ctx, tx, `INSERT INTO snapshots(id,repository_id,parent_id,created_at) VALUES(?1,?2,?3,?4)
			ON CONFLICT(id) DO UPDATE SET created_at=max(created_at, excluded.created_at) RETURNING rid`, snap.ID, snap.RepositoryID, snap.ParentID, snap.CreatedAt).Scan(&rid); err != nil {
			return err
		}
		if len(snap.BlobNames) == 0 {
			return nil
		}
		names := jsonList(snap.BlobNames)
		if _, err := sqliteExec(ctx, tx, `INSERT OR IGNORE INTO blob_names(name) SELECT j.value FROM json_each(?1) j WHERE NOT EXISTS (SELECT 1 FROM blob_names n WHERE n.name=j.value)`, names); err != nil {
			return err
		}
		_, err := sqliteExec(ctx, tx, `INSERT OR IGNORE INTO snapshot_blobs(snapshot_rid,blob_id) SELECT ?1, n.id FROM json_each(?2) j CROSS JOIN blob_names n ON n.name=j.value ORDER BY n.id`, rid, names)
		return err
	})
	if err == nil && strictlySortedStrings(snap.BlobNames) {
		s.cache.putSnapshot(gen, snap)
	}
	return err
}

func (s *SQLite) SnapshotByID(ctx context.Context, id string) (domain.Snapshot, error) {
	cached, ok, gen := s.cache.snapshot(id)
	if ok {
		return cached, nil
	}
	var snap domain.Snapshot
	var rid int64
	if err := sqliteQueryRow(ctx, s.r, `SELECT rid,id,repository_id,parent_id,created_at FROM snapshots WHERE id=?1`, id).Scan(&rid, &snap.ID, &snap.RepositoryID, &snap.ParentID, &snap.CreatedAt); err != nil {
		return snap, mapSQLError(err)
	}
	names, err := sqliteList(ctx, s.r, `SELECT n.name FROM snapshot_blobs sb CROSS JOIN blob_names n ON n.id=sb.blob_id WHERE sb.snapshot_rid=?1`, []any{rid}, scanText)
	if err != nil {
		return snap, err
	}
	slices.Sort(names)
	snap.BlobNames = names
	s.cache.putSnapshot(gen, snap)
	return snap, nil
}

func (s *SQLite) SnapshotExists(ctx context.Context, id string) (bool, error) {
	var exists bool
	err := s.r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM snapshots WHERE id=?1)`, id).Scan(&exists)
	return exists, err
}

// sqliteSnapshotNames lists the blob names of snapshot ?1.
const sqliteSnapshotNames = `SELECT n.name FROM snapshots s CROSS JOIN snapshot_blobs sb ON sb.snapshot_rid=s.rid CROSS JOIN blob_names n ON n.id=sb.blob_id WHERE s.id=?1`

// sqliteLogicalPath collapses path#chunkNofM pseudo-paths of large files.
const sqliteLogicalPath = `CASE instr(b.path,'#') WHEN 0 THEN b.path ELSE substr(b.path,1,instr(b.path,'#')-1) END`

// sqliteEmbedded is 1 when chunk c has a vector for model ?2.
const sqliteEmbedded = `(EXISTS (SELECT 1 FROM hash_vectors v WHERE c.content_hash<>'' AND v.content_hash=c.content_hash AND v.model_id=?2)
	OR EXISTS (SELECT 1 FROM chunk_vectors v WHERE v.chunk_id=c.id AND v.model_id=?2))`

func (s *SQLite) SnapshotFiles(ctx context.Context, snapshotID, modelID string) ([]domain.SnapshotFileInfo, error) {
	exists, err := s.SnapshotExists(ctx, snapshotID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	return sqliteList(ctx, s.r, `WITH sb AS MATERIALIZED (`+sqliteSnapshotNames+`),
		cs AS MATERIALIZED (SELECT c.blob_name, count(*) AS chunks, sum(`+sqliteEmbedded+`) AS embedded FROM sb CROSS JOIN chunks c ON c.blob_name=sb.name GROUP BY c.blob_name)
		SELECT `+sqliteLogicalPath+` AS lp, sum(b.size) AS size_bytes, coalesce(sum(cs.chunks),0), coalesce(sum(cs.embedded),0)
		FROM sb CROSS JOIN blobs b ON b.name=sb.name LEFT JOIN cs ON cs.blob_name=sb.name
		GROUP BY lp ORDER BY size_bytes DESC, lp`, []any{snapshotID, modelID}, func(row scanner) (domain.SnapshotFileInfo, error) {
		var f domain.SnapshotFileInfo
		err := row.Scan(&f.Path, &f.SizeBytes, &f.ChunkCount, &f.EmbeddedCount)
		return f, err
	})
}
