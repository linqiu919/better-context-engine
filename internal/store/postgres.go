package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/linqiu919/better-context-engine/internal/domain"
)

type statsKey struct {
	snapshotID string
	modelID    string
}

type Postgres struct {
	textCipher
	sharedSQL
	encryptModelKeys bool // see settingsecret.go
	// db serves latency-sensitive online requests (auth, search, upload, console);
	// bgDB isolates heavy background loops (migrations, orphan GC, project purge,
	// snapshot_stats refreshes, backfill scans) so background IO never starves
	// online searches while keeping total open connections bounded at 20.
	db   *sql.DB
	bgDB *sql.DB
	// legacyHashVec / legacyChunkVec track each pre-pgvector bytea table
	// independently so dropping one table never leaves reads probing it.
	legacyHashVec  atomic.Bool
	legacyChunkVec atomic.Bool
	// statsPending queues snapshot_stats refreshes keyed by (snapshot, model)
	// for the single background worker; statsRunning is true while it drains.
	// Requests never compute stats inline, see snapshotStats.
	statsMu      sync.Mutex
	statsPending map[statsKey]struct{}
	statsRunning bool
	// cache serves repeat reads of content-addressed blobs/chunks (pgcache.go).
	cache *blobCache
	// stopCtx/bgWG coordinate clean teardown of background migrations and stats.
	stopCtx    context.Context
	stopCancel context.CancelFunc
	bgWG       sync.WaitGroup
}

// NewPostgres opens the PostgreSQL store; blobCacheMB <= 0 keeps the default
// in-process cache budget.
func NewPostgres(ctx context.Context, databaseURL, encryptionSecret string, blobCacheMB int) (*Postgres, error) {
	sealer, err := newTextCipher(encryptionSecret, "PostgreSQL")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(6)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	bgDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	bgDB.SetMaxOpenConns(4)
	bgDB.SetMaxIdleConns(1)
	bgDB.SetConnMaxLifetime(30 * time.Minute)
	bgDB.SetConnMaxIdleTime(5 * time.Minute)
	if err := bgDB.PingContext(ctx); err != nil {
		_ = bgDB.Close()
		_ = db.Close()
		return nil, err
	}
	stopCtx, stopCancel := context.WithCancel(context.Background())
	p := &Postgres{
		db:           db,
		bgDB:         bgDB,
		textCipher:   sealer,
		statsPending: map[statsKey]struct{}{},
		cache:        newBlobCache(blobCacheMB),
		stopCtx:      stopCtx,
		stopCancel:   stopCancel,
	}
	p.sharedSQL = sharedSQL{cipher: p.textCipher, conn: func() sqlConn { return pgConn{db} }, tx: p.sharedTx}
	if err := p.migrate(ctx); err != nil {
		stopCancel()
		_ = bgDB.Close()
		_ = db.Close()
		return nil, err
	}
	var hasLegacyHash, hasLegacyChunk bool
	if err := p.db.QueryRowContext(ctx, `SELECT to_regclass('hash_embeddings') IS NOT NULL, to_regclass('chunk_embeddings') IS NOT NULL`).Scan(&hasLegacyHash, &hasLegacyChunk); err != nil {
		stopCancel()
		_ = bgDB.Close()
		_ = db.Close()
		return nil, err
	}
	p.legacyHashVec.Store(hasLegacyHash)
	p.legacyChunkVec.Store(hasLegacyChunk)
	p.bgWG.Add(2)
	go func() {
		defer p.bgWG.Done()
		p.ensureBackgroundIndexes()
	}()
	go func() {
		defer p.bgWG.Done()
		// Sketch backfill runs after the legacy migration: migrateVectors
		// writes sketches for the rows it copies, so ordering leaves no gap.
		p.migrateVectors()
		p.backfillSketches()
	}()
	return p, nil
}

// migrateVectors retires the pre-pgvector bytea tables: every row is copied
// into the vector-typed tables (decoding float32-LE in Go, re-encoding as a
// pgvector literal), then the old tables are dropped and the legacy read arms
// switch off. Background, keyset-paginated, and idempotent (ON CONFLICT DO
// NOTHING — concurrent fresh writes go to the new tables directly and win).
func (p *Postgres) migrateVectors() {
	if !p.legacyHashVec.Load() && !p.legacyChunkVec.Load() {
		return
	}
	ctx := p.stopCtx
	type spec struct {
		oldTable, keyCol, newTable, newKeyCol string
		flag                                  *atomic.Bool
	}
	specs := []spec{
		{"hash_embeddings", "content_hash", "hash_vectors", "content_hash", &p.legacyHashVec},
		{"chunk_embeddings", "chunk_id", "chunk_vectors", "chunk_id", &p.legacyChunkVec},
	}
	for _, sp := range specs {
		if !sp.flag.Load() || ctx.Err() != nil {
			continue
		}
		var exists bool
		if err := p.bgDB.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, sp.oldTable).Scan(&exists); err != nil {
			slog.Error("vector migration: probe failed", "table", sp.oldTable, "err", err)
			return
		}
		if !exists {
			sp.flag.Store(false)
			continue
		}
		slog.Info("vector migration: starting", "table", sp.oldTable)
		lastKey, lastModel, copied := "", "", 0
		for {
			if ctx.Err() != nil {
				return
			}
			rows, err := p.bgDB.QueryContext(ctx, fmt.Sprintf(
				`SELECT %s, model_id, dims, vector FROM %s WHERE (%s, model_id) > ($1, $2) ORDER BY %s, model_id LIMIT 200`,
				sp.keyCol, sp.oldTable, sp.keyCol, sp.keyCol), lastKey, lastModel)
			if err != nil {
				slog.Error("vector migration: read failed, will retry next boot", "table", sp.oldTable, "err", err)
				return
			}
			type row struct {
				key, model string
				dims       int
				raw        []byte
			}
			batch := []row{}
			for rows.Next() {
				var r row
				if err := rows.Scan(&r.key, &r.model, &r.dims, &r.raw); err != nil {
					rows.Close()
					slog.Error("vector migration: scan failed", "table", sp.oldTable, "err", err)
					return
				}
				batch = append(batch, r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				slog.Error("vector migration: read failed, will retry next boot", "table", sp.oldTable, "err", err)
				return
			}
			if len(batch) == 0 {
				break
			}
			placeholders := make([]string, 0, len(batch))
			args := make([]any, 0, len(batch)*4)
			validCount := 0
			for _, r := range batch {
				vec := decodeVector(r.raw)
				if !validVector(vec, r.dims) {
					slog.Warn("vector migration: skipping invalid legacy vector", "table", sp.oldTable, "key", r.key, "model", r.model, "dims", r.dims, "decoded", len(vec))
					continue
				}
				base := validCount * 4
				placeholders = append(placeholders, fmt.Sprintf("($%d,$%d,$%d,$%d::vector,binary_quantize($%d::vector))", base+1, base+2, base+3, base+4, base+4))
				args = append(args, r.key, r.model, r.dims, formatVector(vec))
				validCount++
			}
			if validCount > 0 {
				if _, err := p.bgDB.ExecContext(ctx, fmt.Sprintf(
					`INSERT INTO %s(%s,model_id,dims,vec,sketch) VALUES %s ON CONFLICT(%s,model_id) DO NOTHING`,
					sp.newTable, sp.newKeyCol, strings.Join(placeholders, ","), sp.newKeyCol), args...); err != nil {
					slog.Error("vector migration: insert failed, will retry next boot", "table", sp.newTable, "err", err)
					return
				}
			}
			last := batch[len(batch)-1]
			lastKey, lastModel = last.key, last.model
			copied += validCount
			if copied > 0 && copied%20000 < validCount {
				slog.Info("vector migration: progress", "table", sp.oldTable, "rows", copied)
			}
		}
		// Disable fallback reads against this table before dropping it so
		// concurrent readers cannot hit 42P01 while the second table copies.
		sp.flag.Store(false)
		if _, err := p.bgDB.ExecContext(ctx, `DROP TABLE `+sp.oldTable); err != nil {
			slog.Error("vector migration: drop failed", "table", sp.oldTable, "err", err)
			return
		}
		slog.Info("vector migration: table done and dropped", "table", sp.oldTable, "rows", copied)
	}
	slog.Info("vector migration: complete, legacy fallback disabled")
}

func (p *Postgres) backfillSketches() {
	ctx := p.stopCtx
	for _, table := range []string{"hash_vectors", "chunk_vectors"} {
		total := 0
		for {
			if ctx.Err() != nil {
				return
			}
			res, err := p.bgDB.ExecContext(ctx, fmt.Sprintf(
				`UPDATE %s SET sketch = binary_quantize(vec) WHERE ctid IN (SELECT ctid FROM %s WHERE sketch IS NULL LIMIT 2000)`, table, table))
			if err != nil {
				slog.Error("sketch backfill: update failed, will resume next boot", "table", table, "err", err)
				return
			}
			n, _ := res.RowsAffected()
			if n == 0 {
				break
			}
			total += int(n)
			if total%50000 < 2000 {
				slog.Info("sketch backfill: progress", "table", table, "rows", total)
			}
			if err := sleepCtx(ctx, 300*time.Millisecond); err != nil {
				return
			}
		}
		if total > 0 {
			slog.Info("sketch backfill: table complete", "table", table, "rows", total)
		}
	}
}

func (p *Postgres) Close() error {
	p.stopCancel()
	p.bgWG.Wait()
	return errors.Join(p.bgDB.Close(), p.db.Close())
}

func (p *Postgres) migrate(ctx context.Context) error {
	_, err := p.db.ExecContext(ctx, schema)
	return err
}

// backgroundIndexes are built after startup with CREATE INDEX CONCURRENTLY so
// a large existing table never blocks writes (or the boot) while it builds:
// snapshot_blobs(blob_name) serves the purge/orphan-GC "still referenced?"
// probes, metrics(recorded_at) the 30-day telemetry TTL sweep, and
// chunks_head_blob_idx covers TopVectorBlobs (seq < 4) as an index-only scan
// without heap-fetching the full chunks table.
var backgroundIndexes = []struct{ name, ddl string }{
	{"snapshot_blobs_blob_idx", `CREATE INDEX CONCURRENTLY IF NOT EXISTS snapshot_blobs_blob_idx ON snapshot_blobs(blob_name)`},
	{"metrics_recorded_at_idx", `CREATE INDEX CONCURRENTLY IF NOT EXISTS metrics_recorded_at_idx ON metrics(recorded_at)`},
	{"chunks_head_blob_idx", `CREATE INDEX CONCURRENTLY IF NOT EXISTS chunks_head_blob_idx ON chunks(blob_name, seq) INCLUDE (content_hash, id) WHERE seq < 4`},
	{"audit_team_idx", `CREATE INDEX CONCURRENTLY IF NOT EXISTS audit_team_idx ON audit_events(team_id, created_at DESC) WHERE team_id <> ''`},
}

func (p *Postgres) ensureBackgroundIndexes() {
	for _, ix := range backgroundIndexes {
		if p.stopCtx.Err() != nil {
			return
		}
		// A build interrupted by a restart leaves an INVALID index that
		// IF NOT EXISTS would keep forever: drop it and rebuild.
		var valid sql.NullBool
		err := p.bgDB.QueryRowContext(p.stopCtx, `SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid WHERE c.relname=$1`, ix.name).Scan(&valid)
		if err == nil && valid.Bool {
			continue
		}
		if err == nil {
			if _, err := p.bgDB.ExecContext(p.stopCtx, `DROP INDEX CONCURRENTLY IF EXISTS `+ix.name); err != nil {
				slog.Warn("background index: drop invalid", "index", ix.name, "error", err)
				continue
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("background index: probe", "index", ix.name, "error", err)
			continue
		}
		started := time.Now()
		if _, err := p.bgDB.ExecContext(p.stopCtx, ix.ddl); err != nil {
			slog.Warn("background index: build", "index", ix.name, "error", err)
			continue
		}
		slog.Info("background index built", "index", ix.name, "ms", time.Since(started).Milliseconds())
	}
}

func mapSQLError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// userColumns is the single source of truth for the users column list; keep
// it in sync with scanUser, CreateUser and UpdateUser.
const userColumns = "id,username,role,disabled,password_hash,ace_token_hash,ace_token_cipher,email,avatar_url,linuxdo_id,linuxdo_username,trust_level,created_at,last_active_at,max_output_tokens,auto_purge_days,quota_storage_mb,quota_daily_retrieval,quota_daily_enhance,quota_daily_upload,rpm_retrieval,rpm_upload,rpm_enhance,oauth_id,memory_off,seen_version,email_unverified"

func (p *Postgres) CreateUser(ctx context.Context, u domain.User) error {
	cipherToken, err := p.sealToken(u.ID, u.BCEToken)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx, `INSERT INTO users(`+userColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)`, u.ID, u.Username, u.Role, u.Disabled, u.PasswordHash, u.BCETokenHash, cipherToken, u.Email, u.AvatarURL, u.LinuxDoID, u.LinuxDoUsername, u.TrustLevel, u.CreatedAt, u.LastActiveAt, u.MaxOutputTokens, u.AutoPurgeDays, u.QuotaStorageMB, u.QuotaDailyRetrieval, u.QuotaDailyEnhance, u.QuotaDailyUpload, u.RPMRetrieval, u.RPMUpload, u.RPMEnhance, u.OAuthID, u.MemoryOff, u.SeenVersion, u.EmailUnverified)
	return mapSQLError(err)
}
func (p *Postgres) UpdateUser(ctx context.Context, u domain.User) error {
	cipherToken, err := p.sealToken(u.ID, u.BCEToken)
	if err != nil {
		return err
	}
	r, err := p.db.ExecContext(ctx, `UPDATE users SET username=$2,role=$3,disabled=$4,password_hash=$5,ace_token_hash=$6,ace_token_cipher=$7,email=$8,avatar_url=$9,linuxdo_id=$10,linuxdo_username=$11,trust_level=$12,last_active_at=$13,max_output_tokens=$14,auto_purge_days=$15,quota_storage_mb=$16,quota_daily_retrieval=$17,quota_daily_enhance=$18,quota_daily_upload=$19,rpm_retrieval=$20,rpm_upload=$21,rpm_enhance=$22,oauth_id=$23,memory_off=$24,seen_version=$25,email_unverified=$26 WHERE id=$1`, u.ID, u.Username, u.Role, u.Disabled, u.PasswordHash, u.BCETokenHash, cipherToken, u.Email, u.AvatarURL, u.LinuxDoID, u.LinuxDoUsername, u.TrustLevel, u.LastActiveAt, u.MaxOutputTokens, u.AutoPurgeDays, u.QuotaStorageMB, u.QuotaDailyRetrieval, u.QuotaDailyEnhance, u.QuotaDailyUpload, u.RPMRetrieval, u.RPMUpload, u.RPMEnhance, u.OAuthID, u.MemoryOff, u.SeenVersion, u.EmailUnverified)
	if err != nil {
		return mapSQLError(err)
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
func (c textCipher) scanUser(row interface{ Scan(...any) error }) (domain.User, error) {
	var u domain.User
	var cipherToken string
	if err := row.Scan(&u.ID, &u.Username, &u.Role, &u.Disabled, &u.PasswordHash, &u.BCETokenHash, &cipherToken, &u.Email, &u.AvatarURL, &u.LinuxDoID, &u.LinuxDoUsername, &u.TrustLevel, &u.CreatedAt, &u.LastActiveAt, &u.MaxOutputTokens, &u.AutoPurgeDays, &u.QuotaStorageMB, &u.QuotaDailyRetrieval, &u.QuotaDailyEnhance, &u.QuotaDailyUpload, &u.RPMRetrieval, &u.RPMUpload, &u.RPMEnhance, &u.OAuthID, &u.MemoryOff, &u.SeenVersion, &u.EmailUnverified); err != nil {
		return u, mapSQLError(err)
	}
	if cipherToken != "" {
		var err error
		if u.BCEToken, err = c.decryptWithAAD(cipherToken, userTokenAAD(u.ID), true); err != nil {
			return u, err
		}
	}
	return u, nil
}
func (p *Postgres) UserByUsername(ctx context.Context, name string) (domain.User, error) {
	return p.scanUser(p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username=$1`, name))
}
func (p *Postgres) UserByID(ctx context.Context, id string) (domain.User, error) {
	return p.scanUser(p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id=$1`, id))
}
func (p *Postgres) UserByBCETokenHash(ctx context.Context, hash string) (domain.User, error) {
	if hash == "" {
		return domain.User{}, ErrNotFound
	}
	return p.scanUser(p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE ace_token_hash=$1`, hash))
}
func (p *Postgres) UserByEmail(ctx context.Context, email string) (domain.User, error) {
	if email == "" {
		return domain.User{}, ErrNotFound
	}
	return p.scanUser(p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE email=$1`, email))
}
func (p *Postgres) UserByLinuxDoID(ctx context.Context, id int64) (domain.User, error) {
	if id == 0 {
		return domain.User{}, ErrNotFound
	}
	return p.scanUser(p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE linuxdo_id=$1`, id))
}
func (p *Postgres) UserByOAuthID(ctx context.Context, id string) (domain.User, error) {
	if id == "" {
		return domain.User{}, ErrNotFound
	}
	return p.scanUser(p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE oauth_id=$1`, id))
}
func (p *Postgres) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.User{}
	for rows.Next() {
		u, e := p.scanUser(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
func (p *Postgres) CreateSession(ctx context.Context, s domain.Session) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO sessions(token_hash,csrf_token,user_id,expires_at) VALUES($1,$2,$3,$4)`, s.TokenHash, s.CSRFToken, s.UserID, s.ExpiresAt)
	return err
}
func (p *Postgres) SessionByTokenHash(ctx context.Context, h string) (domain.Session, error) {
	var s domain.Session
	err := p.db.QueryRowContext(ctx, `SELECT token_hash,csrf_token,user_id,expires_at FROM sessions WHERE token_hash=$1 AND expires_at>now()`, h).Scan(&s.TokenHash, &s.CSRFToken, &s.UserID, &s.ExpiresAt)
	return s, mapSQLError(err)
}
func (p *Postgres) DeleteSession(ctx context.Context, h string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=$1`, h)
	return err
}
func (p *Postgres) DeleteUserSessions(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=$1`, id)
	return err
}
func (p *Postgres) DeleteOtherSessions(ctx context.Context, userID, keep string) (int64, error) {
	r, err := p.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=$1 AND token_hash<>$2 AND expires_at>now()`, userID, keep)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
func (p *Postgres) DeleteExpiredSessions(ctx context.Context) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at<=now()`)
	return err
}

func (p *Postgres) CreateRepository(ctx context.Context, r domain.Repository) error {
	query, args := repoInsertArgs(r)
	_, err := p.db.ExecContext(ctx, query, args...)
	return mapSQLError(err)
}
func repoInsertArgs(r domain.Repository) (string, []any) {
	return `INSERT INTO repositories(id,owner_id,name,root_path,branch,base_snapshot,snapshot_id,status,file_count,chunk_count,storage_bytes,current_revision,indexed_revision,index_lag_ms,search_p95_ms,embedding_model,last_synced_at,created_at,updated_at,paused) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`, []any{r.ID, r.OwnerID, r.Name, r.RootPath, r.Branch, r.BaseSnapshot, r.SnapshotID, r.Status, r.FileCount, r.ChunkCount, r.StorageBytes, r.CurrentRevision, r.IndexedRevision, r.IndexLagMS, r.SearchP95MS, r.EmbeddingModel, r.LastSyncedAt, r.CreatedAt, r.UpdatedAt, r.Paused}
}
func (p *Postgres) UpdateRepository(ctx context.Context, r domain.Repository) error {
	res, err := p.db.ExecContext(ctx, `UPDATE repositories SET name=$2,root_path=$3,branch=$4,base_snapshot=$5,snapshot_id=$6,status=$7,file_count=$8,chunk_count=$9,storage_bytes=$10,current_revision=$11,indexed_revision=$12,index_lag_ms=$13,search_p95_ms=$14,embedding_model=$15,last_synced_at=$16,updated_at=$17,paused=$18 WHERE id=$1`, r.ID, r.Name, r.RootPath, r.Branch, r.BaseSnapshot, r.SnapshotID, r.Status, r.FileCount, r.ChunkCount, r.StorageBytes, r.CurrentRevision, r.IndexedRevision, r.IndexLagMS, r.SearchP95MS, r.EmbeddingModel, r.LastSyncedAt, r.UpdatedAt, r.Paused)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
func (p *Postgres) SettleRepository(ctx context.Context, id string, status domain.RepositoryStatus, updatedAt time.Time) (domain.Repository, error) {
	res, err := p.db.ExecContext(ctx, `UPDATE repositories SET status = CASE WHEN paused THEN status ELSE $2 END, updated_at=$3 WHERE id=$1`, id, status, updatedAt)
	if err != nil {
		return domain.Repository{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.Repository{}, ErrNotFound
	}
	return p.RepositoryByID(ctx, id)
}
func (p *Postgres) UpdateRepositoryLatency(ctx context.Context, id string, p95 float64, updatedAt time.Time) error {
	res, err := p.db.ExecContext(ctx, `UPDATE repositories SET search_p95_ms=$2, updated_at=$3 WHERE id=$1`, id, p95, updatedAt)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

const repoSelect = `SELECT r.id,r.owner_id,u.username,r.name,r.root_path,r.branch,r.base_snapshot,r.snapshot_id,r.status,r.file_count,r.chunk_count,r.storage_bytes,r.current_revision,r.indexed_revision,r.index_lag_ms,r.search_p95_ms,r.embedding_model,r.last_synced_at,r.created_at,r.updated_at,r.paused FROM repositories r JOIN users u ON u.id=r.owner_id`

func scanRepo(row interface{ Scan(...any) error }) (domain.Repository, error) {
	var r domain.Repository
	err := row.Scan(&r.ID, &r.OwnerID, &r.OwnerUsername, &r.Name, &r.RootPath, &r.Branch, &r.BaseSnapshot, &r.SnapshotID, &r.Status, &r.FileCount, &r.ChunkCount, &r.StorageBytes, &r.CurrentRevision, &r.IndexedRevision, &r.IndexLagMS, &r.SearchP95MS, &r.EmbeddingModel, &r.LastSyncedAt, &r.CreatedAt, &r.UpdatedAt, &r.Paused)
	return r, mapSQLError(err)
}
func (p *Postgres) RepositoryByID(ctx context.Context, id string) (domain.Repository, error) {
	return scanRepo(p.db.QueryRowContext(ctx, repoSelect+` WHERE r.id=$1`, id))
}
func (p *Postgres) ListRepositories(ctx context.Context, owner string, all bool) ([]domain.Repository, error) {
	q := repoSelect
	args := []any{}
	if !all {
		q += ` WHERE r.owner_id=$1`
		args = append(args, owner)
	}
	q += ` ORDER BY r.updated_at DESC`
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Repository{}
	for rows.Next() {
		r, e := scanRepo(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (p *Postgres) PutBlobWithChunks(ctx context.Context, b domain.Blob, chunks []domain.Chunk, postings []domain.ChunkPosting) error {
	encrypted, err := p.encryptWithAAD(b.Content, blobAAD(b.Name))
	if err != nil {
		return err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO blobs(name,path,content,created_at) VALUES($1,$2,$3,$4) ON CONFLICT(name) DO UPDATE SET created_at=GREATEST(blobs.created_at, EXCLUDED.created_at)`, b.Name, b.Path, encrypted, b.CreatedAt); err != nil {
		return err
	}
	wroteChunks := false
	if len(chunks) > 0 {
		wroteChunks, err = insertChunksTx(ctx, tx, b.Name, chunks, postings)
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if wroteChunks {
		p.cache.invalidate(b.Name)
	}
	return nil
}
func (p *Postgres) ExistingBlobNames(ctx context.Context, names []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := p.db.QueryContext(ctx, `SELECT name FROM blobs WHERE name = ANY($1)`, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make([]string, 0, len(names))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
		found = append(found, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Write barrier for CAS GC: touching blobs older than 1 day refreshes
	// created_at before UploadBlobs skips re-writing them, preventing
	// concurrent CollectOrphans / PurgeBCESnapshot from sweeping a reused blob
	// while avoiding any WAL writes for recently uploaded files.
	if len(found) > 0 {
		_, _ = p.db.ExecContext(ctx, `UPDATE blobs SET created_at=now() WHERE name = ANY($1) AND created_at < now() - interval '1 day'`, found)
	}
	return out, nil
}
func (p *Postgres) BlobsByNames(ctx context.Context, names []string) ([]domain.Blob, error) {
	if len(names) == 0 {
		return []domain.Blob{}, nil
	}
	hit, miss, snap := p.cache.blobs(names)
	if len(miss) == 0 {
		return hit, nil
	}
	rows, err := p.db.QueryContext(ctx, `SELECT name,path,content,created_at FROM blobs WHERE name = ANY($1)`, miss)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fetched := make([]domain.Blob, 0, len(miss))
	for rows.Next() {
		var b domain.Blob
		var encrypted string
		if err := rows.Scan(&b.Name, &b.Path, &encrypted, &b.CreatedAt); err != nil {
			return nil, err
		}
		if b.Content, err = p.decryptWithAAD(encrypted, blobAAD(b.Name), true); err != nil {
			return nil, err
		}
		fetched = append(fetched, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	p.cache.putBlobs(snap, fetched)
	return append(hit, fetched...), nil
}
func (p *Postgres) ReplaceRepositoryFiles(ctx context.Context, repo string, upserts []domain.RepositoryFile, deleted []string) error {
	sortedDel := slices.Clone(deleted)
	slices.Sort(sortedDel)
	sortedUpserts := slices.Clone(upserts)
	slices.SortFunc(sortedUpserts, func(a, b domain.RepositoryFile) int {
		return cmp.Compare(a.Path, b.Path)
	})
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, path := range sortedDel {
		if _, err = tx.ExecContext(ctx, `DELETE FROM repository_files WHERE repository_id=$1 AND path=$2`, repo, path); err != nil {
			return err
		}
	}
	for _, f := range sortedUpserts {
		_, err = tx.ExecContext(ctx, `INSERT INTO repository_files(repository_id,blob_name,path,content_hash,line_count,language,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(repository_id,path) DO UPDATE SET blob_name=excluded.blob_name,content_hash=excluded.content_hash,line_count=excluded.line_count,language=excluded.language,updated_at=excluded.updated_at`, repo, f.BlobName, f.Path, f.ContentHash, f.LineCount, f.Language, f.UpdatedAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (p *Postgres) RepositoryFiles(ctx context.Context, repo string) ([]domain.RepositoryFile, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT rf.repository_id,rf.blob_name,rf.path,b.content,rf.content_hash,rf.line_count,rf.language,rf.updated_at FROM repository_files rf JOIN blobs b ON b.name=rf.blob_name WHERE rf.repository_id=$1 ORDER BY rf.path`, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.RepositoryFile{}
	for rows.Next() {
		var f domain.RepositoryFile
		var encrypted string
		if err := rows.Scan(&f.RepositoryID, &f.BlobName, &f.Path, &encrypted, &f.ContentHash, &f.LineCount, &f.Language, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.Content, err = p.decryptWithAAD(encrypted, blobAAD(f.BlobName), true)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func insertChunksTx(ctx context.Context, tx *sql.Tx, blobName string, chunks []domain.Chunk, postings []domain.ChunkPosting) (bool, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chunks WHERE blob_name=$1)`, blobName).Scan(&exists); err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	// Multi-row inserts: one statement per group instead of one per row. A
	// large blob carries thousands of posting rows; row-at-a-time execution
	// made the write phase dominate first-upload latency.
	const chunkCols, chunkRowsPerStmt = 11, 500
	for start := 0; start < len(chunks); start += chunkRowsPerStmt {
		group := chunks[start:min(start+chunkRowsPerStmt, len(chunks))]
		placeholders := make([]string, 0, len(group))
		args := make([]any, 0, len(group)*chunkCols)
		for i, c := range group {
			base := i * chunkCols
			placeholders = append(placeholders, fmt.Sprintf("($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d)", base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8, base+9, base+10, base+11))
			args = append(args, c.ID, c.BlobName, c.Seq, c.Symbol, c.SymbolKind, c.StartLine, c.EndLine, c.Language, c.TokenCount, c.Summary, c.ContentHash)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chunks(id,blob_name,seq,symbol,symbol_kind,start_line,end_line,language,token_count,summary,content_hash) VALUES `+strings.Join(placeholders, ",")+` ON CONFLICT(id) DO NOTHING`, args...); err != nil {
			return false, err
		}
	}
	if len(postings) == 0 {
		return true, nil
	}
	// Postings are keyed by the chunk's int8 surrogate rid, not its ~70-char
	// text ID: at tens of millions of rows the wide text key (stored again in
	// the primary key) dominated the whole database's disk footprint.
	rids := map[string]int64{}
	ridRows, err := tx.QueryContext(ctx, `SELECT id, rid FROM chunks WHERE blob_name=$1`, blobName)
	if err != nil {
		return false, err
	}
	for ridRows.Next() {
		var id string
		var rid int64
		if err := ridRows.Scan(&id, &rid); err != nil {
			ridRows.Close()
			return false, err
		}
		rids[id] = rid
	}
	ridRows.Close()
	if err := ridRows.Err(); err != nil {
		return false, err
	}
	const postingCols, postingRowsPerStmt = 3, 5000
	validPostings := make([]domain.ChunkPosting, 0, len(postings))
	for _, posting := range postings {
		if rids[posting.ChunkID] > 0 {
			validPostings = append(validPostings, posting)
		}
	}
	for start := 0; start < len(validPostings); start += postingRowsPerStmt {
		group := validPostings[start:min(start+postingRowsPerStmt, len(validPostings))]
		placeholders := make([]string, 0, len(group))
		args := make([]any, 0, len(group)*postingCols)
		for i, posting := range group {
			base := i * postingCols
			placeholders = append(placeholders, fmt.Sprintf("($%d,$%d,$%d)", base+1, base+2, base+3))
			args = append(args, rids[posting.ChunkID], posting.Term, posting.TF)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chunk_postings(chunk_rid,term,tf) VALUES `+strings.Join(placeholders, ",")+` ON CONFLICT(chunk_rid,term) DO NOTHING`, args...); err != nil {
			return false, err
		}
	}
	return true, nil
}

// PutChunks writes a blob's chunks and inverted-index postings in one
// transaction. It is idempotent per blob: if the blob already has chunks the
// whole call is a no-op, so postings are only ever written by the first
// indexing of a blob and re-uploads of identical content cost one SELECT.
func (p *Postgres) PutChunks(ctx context.Context, blobName string, chunks []domain.Chunk, postings []domain.ChunkPosting) error {
	var exists bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chunks WHERE blob_name=$1)`, blobName).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	wrote, err := insertChunksTx(ctx, tx, blobName, chunks, postings)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if wrote {
		p.cache.invalidate(blobName)
	}
	return nil
}
func (p *Postgres) ChunksByBlobNames(ctx context.Context, names []string) ([]domain.Chunk, error) {
	if len(names) == 0 {
		return []domain.Chunk{}, nil
	}
	byBlob, miss, snap := p.cache.chunks(names)
	if len(miss) > 0 {
		fetched := map[string][]domain.Chunk{}
		err := p.queryIndexed(ctx, `SELECT id,blob_name,seq,symbol,symbol_kind,start_line,end_line,language,token_count,summary,content_hash,rid FROM chunks WHERE blob_name = ANY($1) ORDER BY blob_name,seq`, []any{miss}, func(rows *sql.Rows) error {
			var c domain.Chunk
			if err := rows.Scan(&c.ID, &c.BlobName, &c.Seq, &c.Symbol, &c.SymbolKind, &c.StartLine, &c.EndLine, &c.Language, &c.TokenCount, &c.Summary, &c.ContentHash, &c.RID); err != nil {
				return err
			}
			fetched[c.BlobName] = append(fetched[c.BlobName], c)
			return nil
		})
		if err != nil {
			return nil, err
		}
		p.cache.putChunks(snap, fetched)
		for name, chunks := range fetched {
			byBlob[name] = chunks
		}
	}
	// Same order the query's ORDER BY blob_name,seq produced: blob names are
	// lowercase hex, so byte order matches the database collation.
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

// UpdateChunkSummaries backfills LLM summaries after indexing; one
// transaction keeps a partially-summarized batch from surfacing mid-write.
func (p *Postgres) UpdateChunkSummaries(ctx context.Context, summaries map[string]string) error {
	if len(summaries) == 0 {
		return nil
	}
	// Sort chunk IDs before updating so concurrent transactions acquire row
	// locks in a deterministic order and never deadlock (40P01).
	ids := make([]string, 0, len(summaries))
	for id := range summaries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE chunks SET summary=$2 WHERE id=$1`, id, summaries[id]); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	p.cache.invalidateChunkIDs(ids)
	return nil
}

// ChunkPostings returns term -> chunkID -> tf restricted to both the query
// terms and the visible candidate set, so common terms never pull postings
// from other repositories or invisible snapshots.
func (p *Postgres) ChunkPostings(ctx context.Context, terms []string, chunks []domain.Chunk) (map[string]map[string]int, error) {
	out := map[string]map[string]int{}
	// Postings live in the rid-keyed chunk_postings table. Chunks loaded by
	// ChunksByBlobNames carry their rid, so the read goes straight to the
	// (chunk_rid, term) primary key; mapping text IDs through chunks instead
	// made every search sequentially scan the whole chunks table. The legacy
	// chunk_terms table was migrated into this one and dropped (v0.1.8/v0.1.9).
	idByRID := make(map[int64]string, len(chunks))
	rids := make([]int64, 0, len(chunks))
	for _, c := range chunks {
		if c.RID > 0 {
			idByRID[c.RID] = c.ID
			rids = append(rids, c.RID)
		}
	}
	if len(terms) == 0 || len(rids) == 0 {
		return out, nil
	}
	err := p.queryIndexed(ctx, `SELECT term, chunk_rid, tf FROM chunk_postings WHERE chunk_rid = ANY($1) AND term = ANY($2)`, []any{rids, terms}, func(rows *sql.Rows) error {
		var term string
		var rid int64
		var tf int
		if err := rows.Scan(&term, &rid, &tf); err != nil {
			return err
		}
		if out[term] == nil {
			out[term] = map[string]int{}
		}
		out[term][idByRID[rid]] = tf
		return nil
	})
	return out, err
}
// PutEmbeddings routes each vector by key generation: chunks carrying a
// content hash store under (content_hash, model) — shared across every chunk
// with identical (path, text), which is what makes re-uploads of edited files
// reuse vectors — while hash-less chunks (pre-migration data, on-the-fly
// candidates) keep the legacy per-chunk-ID row. The two keyspaces are
// disjoint by construction: a hashed chunk never writes a legacy row.
func validVector(vec []float32, dims int) bool {
	if len(vec) == 0 || (dims > 0 && len(vec) != dims) {
		return false
	}
	for _, v := range vec {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return true
}

func (p *Postgres) PutEmbeddings(ctx context.Context, embeddings []domain.ChunkEmbedding) error {
	if len(embeddings) == 0 {
		return nil
	}
	sorted := make([]domain.ChunkEmbedding, 0, len(embeddings))
	for _, e := range embeddings {
		dims := e.Dims
		if dims == 0 {
			dims = len(e.Vector)
		}
		if !validVector(e.Vector, dims) {
			return fmt.Errorf("invalid embedding vector for chunk %s (dims=%d len=%d)", e.ChunkID, dims, len(e.Vector))
		}
		e.Dims = dims
		sorted = append(sorted, e)
	}
	// Deterministic lock ordering across concurrent backfill/inline writers
	// prevents 40P01 deadlocks when two batches share content hashes.
	slices.SortFunc(sorted, func(a, b domain.ChunkEmbedding) int {
		if c := cmp.Compare(a.ContentHash, b.ContentHash); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ChunkID, b.ChunkID); c != 0 {
			return c
		}
		return cmp.Compare(a.ModelID, b.ModelID)
	})
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range sorted {
		if e.ContentHash != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO hash_vectors(content_hash,model_id,dims,vec,sketch) VALUES($1,$2,$3,$4::vector,binary_quantize($4::vector)) ON CONFLICT(content_hash,model_id) DO UPDATE SET dims=excluded.dims,vec=excluded.vec,sketch=excluded.sketch`, e.ContentHash, e.ModelID, e.Dims, formatVector(e.Vector)); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chunk_vectors(chunk_id,model_id,dims,vec,sketch) VALUES($1,$2,$3,$4::vector,binary_quantize($4::vector)) ON CONFLICT(chunk_id,model_id) DO UPDATE SET dims=excluded.dims,vec=excluded.vec,sketch=excluded.sketch`, e.ChunkID, e.ModelID, e.Dims, formatVector(e.Vector)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EmbeddingsByChunkIDs resolves raw vectors dual-track: hash-keyed rows
// joined through the chunks table for hashed chunks, per-chunk-ID rows for
// everything else. While the pgvector migration is still copying, a legacy
// arm covers rows that only exist in the old bytea tables. Scoring should
// use VectorScores; this is for existence checks and the migration-window
// fallback.
func (p *Postgres) EmbeddingsByChunkIDs(ctx context.Context, chunkIDs []string, modelID string) (map[string][]float32, error) {
	out := map[string][]float32{}
	if len(chunkIDs) == 0 {
		return out, nil
	}
	query := `
		SELECT c.id, e.vec::text FROM chunks c JOIN hash_vectors e ON e.content_hash=c.content_hash AND e.model_id=$1 WHERE c.content_hash <> '' AND c.id = ANY($2)
		UNION ALL
		SELECT chunk_id, vec::text FROM chunk_vectors WHERE model_id=$1 AND chunk_id = ANY($2)`
	rows, err := p.db.QueryContext(ctx, query, modelID, chunkIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		out[id] = parseVector(raw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var legacyArms []string
	if p.legacyHashVec.Load() {
		legacyArms = append(legacyArms, `SELECT c.id, e.vector FROM chunks c JOIN hash_embeddings e ON e.content_hash=c.content_hash AND e.model_id=$1 WHERE c.content_hash <> '' AND c.id = ANY($2)`)
	}
	if p.legacyChunkVec.Load() {
		legacyArms = append(legacyArms, `SELECT ce.chunk_id, ce.vector FROM chunk_embeddings ce LEFT JOIN chunks c ON c.id=ce.chunk_id WHERE (c.id IS NULL OR c.content_hash='') AND ce.model_id=$1 AND ce.chunk_id = ANY($2)`)
	}
	if len(legacyArms) == 0 {
		return out, nil
	}
	legacy, err := p.db.QueryContext(ctx, strings.Join(legacyArms, " UNION ALL "), modelID, chunkIDs)
	if err != nil {
		return nil, err
	}
	defer legacy.Close()
	for legacy.Next() {
		var id string
		var raw []byte
		if err := legacy.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if _, ok := out[id]; !ok {
			out[id] = decodeVector(raw)
		}
	}
	return out, legacy.Err()
}

// VectorScores computes inner-product similarity inside the database: one
// query vector goes in, scalars come out. Dims filtering keeps the operator
// from erroring on rows embedded under a different dimensionality.
//
// The two keyspaces are queried by the keys the caller already holds: hashed
// chunks straight against hash_vectors by content_hash (one score fans out to
// every candidate sharing that text), hash-less ones against chunk_vectors by
// chunk ID. Joining through chunks to look the hash up made every search
// sequentially scan the whole chunks table; the legacy branch only runs when
// a hash-less candidate exists, since PutEmbeddings never writes a legacy row
// for a hashed chunk.
func (p *Postgres) VectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32) (map[string]float64, error) {
	out := map[string]float64{}
	if len(chunks) == 0 || len(query) == 0 {
		return out, nil
	}
	idsByHash := map[string][]string{}
	hashes := []string{}
	legacyIDs := []string{}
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
	vec := formatVector(query)
	if len(hashes) > 0 {
		err := p.queryIndexed(ctx, `SELECT content_hash, (vec <#> $1::vector) * -1 FROM hash_vectors WHERE model_id=$2 AND dims=$3 AND content_hash = ANY($4)`, []any{vec, modelID, len(query), hashes}, func(rows *sql.Rows) error {
			var hash string
			var score float64
			if err := rows.Scan(&hash, &score); err != nil {
				return err
			}
			for _, id := range idsByHash[hash] {
				out[id] = score
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(legacyIDs) > 0 {
		err := p.queryIndexed(ctx, `SELECT chunk_id, (vec <#> $1::vector) * -1 FROM chunk_vectors WHERE model_id=$2 AND dims=$3 AND chunk_id = ANY($4)`, []any{vec, modelID, len(query), legacyIDs}, func(rows *sql.Rows) error {
			var id string
			var score float64
			if err := rows.Scan(&id, &score); err != nil {
				return err
			}
			out[id] = score
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// coarseRow is one hash's hamming distance to the query sketch; invalid means
// the row has a vector but no sketch yet.
type coarseRow struct {
	hash string
	dist sql.NullFloat64
}

// selectCoarse splits the candidates into the chunks to score exactly (the n
// hashes nearest by sketch, plus every hash-less chunk) and the IDs that have
// a vector but were left out.
func selectCoarse(chunks []domain.Chunk, rows []coarseRow, n int) (refine []domain.Chunk, skipped []string) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.dist.Valid != b.dist.Valid {
			return !a.dist.Valid
		}
		if a.dist.Float64 != b.dist.Float64 {
			return a.dist.Float64 < b.dist.Float64
		}
		return a.hash < b.hash
	})
	keep := make(map[string]bool, n)
	for i := 0; i < len(rows) && i < n; i++ {
		keep[rows[i].hash] = true
	}
	present := make(map[string]bool, len(rows))
	for _, row := range rows {
		present[row.hash] = true
	}
	refine = make([]domain.Chunk, 0, n)
	skipped = []string{}
	for _, c := range chunks {
		switch {
		case c.ContentHash == "" || keep[c.ContentHash]:
			refine = append(refine, c)
		case present[c.ContentHash]:
			skipped = append(skipped, c.ID)
		}
	}
	return refine, skipped
}

// CoarseVectorScores implements store.CoarseVectorScorer. Stage one reads
// only the inline 128-byte sketches (no TOAST detoasting) and keeps the n
// hashes nearest by hamming distance — sketch-less rows first, so a backfill
// gap never drops a chunk — with ties broken by hash for reproducibility.
// Stage two is plain VectorScores over those plus every legacy chunk.
func (p *Postgres) CoarseVectorScores(ctx context.Context, chunks []domain.Chunk, modelID string, query []float32, n int) (map[string]float64, []string, error) {
	seen := map[string]bool{}
	hashes := []string{}
	for _, c := range chunks {
		if c.ContentHash != "" && !seen[c.ContentHash] {
			seen[c.ContentHash] = true
			hashes = append(hashes, c.ContentHash)
		}
	}
	if n <= 0 || len(hashes) <= n || len(query) == 0 {
		scores, err := p.VectorScores(ctx, chunks, modelID, query)
		return scores, nil, err
	}
	rows := make([]coarseRow, 0, len(hashes))
	err := p.queryIndexed(ctx, `
		WITH q AS (SELECT binary_quantize($1::vector) AS s)
		SELECT content_hash, sketch <~> (SELECT s FROM q) FROM hash_vectors
		 WHERE model_id=$2 AND dims=$3 AND content_hash = ANY($4)`,
		[]any{formatVector(query), modelID, len(query), hashes}, func(r *sql.Rows) error {
			var row coarseRow
			if err := r.Scan(&row.hash, &row.dist); err != nil {
				return err
			}
			rows = append(rows, row)
			return nil
		})
	if err != nil {
		return nil, nil, err
	}
	refine, skipped := selectCoarse(chunks, rows, n)
	scores, err := p.VectorScores(ctx, refine, modelID, query)
	return scores, skipped, err
}

// queryNoJIT runs one read query with JIT compilation off for its
// transaction. The prefilter's whole-workspace scans (tens of thousands of
// blob names in ANY($n)) carry planner costs far past jit_above_cost, so
// every search paid ~0.5s compiling expressions for queries that execute in
// 1-2s — JIT pays off for long analytics, never for a latency-bound read.
func (p *Postgres) queryNoJIT(ctx context.Context, query string, args []any, scan func(*sql.Rows) error) error {
	return p.queryTuned(ctx, []string{`SET LOCAL jit = off`}, query, args, scan)
}

// queryIndexed is queryNoJIT for the per-search candidate reads (chunks by
// blob name, postings by rid, vectors by hash): a few thousand to tens of
// thousands of keys against tables with millions of rows. At the default
// random_page_cost of 4 the planner prices that many index probes above a
// full sequential scan and picks the scan (0.5-1.7s each on production);
// with a ~99.5% buffer hit rate the probes are really cache reads, so the
// transaction prices them as such (index plans measured 0.07-0.7s).
// Deliberately scoped to these reads: the prefilter's whole-workspace scans
// keep the default costs.
func (p *Postgres) queryIndexed(ctx context.Context, query string, args []any, scan func(*sql.Rows) error) error {
	return p.queryTuned(ctx, []string{`SET LOCAL jit = off`, `SET LOCAL random_page_cost = 1.1`}, query, args, scan)
}

// queryTuned runs one read query in a read-only transaction after applying
// transaction-local planner settings.
func (p *Postgres) queryTuned(ctx context.Context, settings []string, query string, args []any, scan func(*sql.Rows) error) error {
	return p.queryTunedOn(ctx, p.db, settings, query, args, scan)
}

func (p *Postgres) queryTunedOn(ctx context.Context, db *sql.DB, settings []string, query string, args []any, scan func(*sql.Rows) error) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, set := range settings {
		if _, err := tx.ExecContext(ctx, set); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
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

func (p *Postgres) BlobPaths(ctx context.Context, names []string) (map[string]string, error) {
	out := make(map[string]string, len(names))
	if len(names) == 0 {
		return out, nil
	}
	hit, miss, snap := p.cache.lightFacts(names, func(l *lightEntry) bool { return l.hasPath })
	for name, l := range hit {
		out[name] = l.path
	}
	if len(miss) == 0 {
		return out, nil
	}
	found := make([]string, 0, len(miss))
	err := p.queryNoJIT(ctx, `SELECT name,path FROM blobs WHERE name = ANY($1)`, []any{miss}, func(rows *sql.Rows) error {
		var name, path string
		if err := rows.Scan(&name, &path); err != nil {
			return err
		}
		out[name] = path
		found = append(found, name)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Only blobs that exist are cached: a missing one may be uploaded later.
	p.cache.putLight(snap, found, func(name string, l *lightEntry) { l.path, l.hasPath = out[name], true })
	return out, nil
}

func (p *Postgres) BlobChunkCounts(ctx context.Context, names []string) (map[string]int, error) {
	out := map[string]int{}
	if len(names) == 0 {
		return out, nil
	}
	hit, miss, snap := p.cache.lightFacts(names, func(l *lightEntry) bool { return l.hasCount })
	for name, l := range hit {
		if l.count > 0 {
			out[name] = l.count
		}
	}
	if len(miss) == 0 {
		return out, nil
	}
	err := p.queryNoJIT(ctx, `SELECT blob_name, count(*) FROM chunks WHERE blob_name = ANY($1) GROUP BY blob_name`, []any{miss}, func(rows *sql.Rows) error {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return err
		}
		out[name] = n
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Zero counts are cached too: PutChunks/PutBlobWithChunks invalidates a
	// blob when its chunks land, and the shard-generation check drops races.
	p.cache.putLight(snap, miss, func(name string, l *lightEntry) { l.count, l.hasCount = out[name], true })
	return out, nil
}

func (p *Postgres) BlobSymbols(ctx context.Context, names []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(names) == 0 {
		return out, nil
	}
	hit, miss, snap := p.cache.lightFacts(names, func(l *lightEntry) bool { return l.hasSymbols })
	for name, l := range hit {
		if len(l.symbols) > 0 {
			out[name] = l.symbols
		}
	}
	if len(miss) == 0 {
		return out, nil
	}
	fetched := map[string][]string{}
	err := p.queryNoJIT(ctx, `SELECT DISTINCT blob_name, symbol FROM chunks WHERE blob_name = ANY($1) AND symbol <> ''`, []any{miss}, func(rows *sql.Rows) error {
		var name, symbol string
		if err := rows.Scan(&name, &symbol); err != nil {
			return err
		}
		fetched[name] = append(fetched[name], symbol)
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.cache.putLight(snap, miss, func(name string, l *lightEntry) { l.symbols, l.hasSymbols = slices.Clone(fetched[name]), true })
	for name, symbols := range fetched {
		out[name] = slices.Clone(symbols)
	}
	return out, nil
}

// TopVectorBlobs ranks files by their best head chunk's similarity (seq < 4),
// dual-track over the hash-keyed and legacy per-chunk vector tables like
// VectorScores. Selection runs on the binary-quantized sketch (hamming
// distance, ascending = closer): full-precision vectors are TOASTed at ~5.5KB
// each and scanning a big project's worth read ~200MB (6-16s cold, which
// chronically tripped the prefilter's deadline); the inline 128-byte sketch
// reads ~40x less and stays sub-second even cold. Quantization noise is fine
// here — this stage only nominates files, and the pipeline re-scores the
// surviving chunks with full-precision vectors. Rows whose sketch has not
// been backfilled yet are simply not nominated during the backfill window.
//
// The legacy branch is restricted to chunks with an empty content_hash — the
// only ones whose vectors live in chunk_vectors. Without that filter the
// planner expected thousands of matches and hash-joined the entire
// chunk_vectors table (550k rows, spilling to temp) on every prefilter: 1.5s
// of a 2.5s budget spent on a branch that matched nothing for hash-era
// projects.
func (p *Postgres) TopVectorBlobs(ctx context.Context, names []string, modelID string, query []float32, k int) ([]string, error) {
	if len(names) == 0 || len(query) == 0 || k <= 0 {
		return []string{}, nil
	}
	out := make([]string, 0, k)
	err := p.queryNoJIT(ctx, `
		WITH q AS (SELECT binary_quantize($1::vector) AS s)
		SELECT blob_name FROM (
			SELECT c.blob_name, MIN(e.sketch <~> (SELECT s FROM q)) AS d
			  FROM chunks c JOIN hash_vectors e ON e.content_hash=c.content_hash AND e.model_id=$2 AND e.dims=$3
			 WHERE e.sketch IS NOT NULL AND c.content_hash <> '' AND c.seq < 4 AND c.blob_name = ANY($4) GROUP BY c.blob_name
			UNION ALL
			SELECT v_c.blob_name, MIN(v.sketch <~> (SELECT s FROM q)) AS d
			  FROM chunks v_c JOIN chunk_vectors v ON v.chunk_id=v_c.id AND v.model_id=$2 AND v.dims=$3
			 WHERE v.sketch IS NOT NULL AND v_c.content_hash = '' AND v_c.seq < 4 AND v_c.blob_name = ANY($4) GROUP BY v_c.blob_name
		) t GROUP BY blob_name ORDER BY MIN(d) ASC, blob_name LIMIT $5`,
		[]any{formatVector(query), modelID, len(query), names, k}, func(rows *sql.Rows) error {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			out = append(out, name)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *Postgres) BlobsMissingEmbeddings(ctx context.Context, modelID string, dims, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	chunkCond := `(c.content_hash='' AND NOT EXISTS (SELECT 1 FROM chunk_vectors cv WHERE cv.chunk_id=c.id AND cv.model_id=$1 AND ($2=0 OR cv.dims=$2))`
	if p.legacyChunkVec.Load() {
		chunkCond += ` AND NOT EXISTS (SELECT 1 FROM chunk_embeddings ce WHERE ce.chunk_id=c.id AND ce.model_id=$1)`
	}
	chunkCond += `)`
	hashCond := `(c.content_hash<>'' AND NOT EXISTS (SELECT 1 FROM hash_vectors hv WHERE hv.content_hash=c.content_hash AND hv.model_id=$1 AND ($2=0 OR hv.dims=$2))`
	if p.legacyHashVec.Load() {
		hashCond += ` AND NOT EXISTS (SELECT 1 FROM hash_embeddings he WHERE he.content_hash=c.content_hash AND he.model_id=$1)`
	}
	hashCond += `)`
	query := `SELECT DISTINCT c.blob_name FROM chunks c WHERE ` + chunkCond + ` OR ` + hashCond + ` LIMIT $3`
	rows, err := p.bgDB.QueryContext(ctx, query, modelID, dims, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
func (p *Postgres) CreateEvalCase(ctx context.Context, c domain.EvalCase) error {
	paths, _ := json.Marshal(c.ExpectedPaths)
	keywords, _ := json.Marshal(c.ExpectedKeywords)
	symbols := c.ExpectedSymbols
	if symbols == nil {
		symbols = []string{}
	}
	_, err := p.db.ExecContext(ctx, `INSERT INTO eval_cases(id,repository_id,query,expected_paths,expected_symbols,expected_keywords,created_at) VALUES($1,$2,$3,$4,$5::text[],$6,$7)`, c.ID, c.RepositoryID, c.Query, paths, symbols, keywords, c.CreatedAt)
	return err
}
func scanEvalCase(row interface{ Scan(...any) error }) (domain.EvalCase, error) {
	var c domain.EvalCase
	var paths, keywords []byte
	var symbols string
	err := row.Scan(&c.ID, &c.RepositoryID, &c.Query, &paths, &symbols, &keywords, &c.CreatedAt)
	if err != nil {
		return c, mapSQLError(err)
	}
	_ = json.Unmarshal(paths, &c.ExpectedPaths)
	_ = json.Unmarshal([]byte(symbols), &c.ExpectedSymbols)
	_ = json.Unmarshal(keywords, &c.ExpectedKeywords)
	return c, nil
}
func (p *Postgres) ListEvalCases(ctx context.Context, repoID string) ([]domain.EvalCase, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id,repository_id,query,expected_paths,array_to_json(expected_symbols)::text,expected_keywords,created_at FROM eval_cases WHERE repository_id=$1 ORDER BY created_at`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.EvalCase{}
	for rows.Next() {
		c, e := scanEvalCase(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (p *Postgres) DeleteEvalCase(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM eval_cases WHERE id=$1`, id)
	return err
}
func (p *Postgres) EvalCaseByID(ctx context.Context, id string) (domain.EvalCase, error) {
	return scanEvalCase(p.db.QueryRowContext(ctx, `SELECT id,repository_id,query,expected_paths,array_to_json(expected_symbols)::text,expected_keywords,created_at FROM eval_cases WHERE id=$1`, id))
}
func strictlySortedStrings(names []string) bool {
	for i := 1; i < len(names); i++ {
		if names[i] <= names[i-1] {
			return false
		}
	}
	return true
}

func (p *Postgres) CreateSnapshot(ctx context.Context, s domain.Snapshot) error {
	gen := p.cache.snapshotGen()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Deterministic checkpoint IDs make identical blob sets race on creation;
	// refresh created_at on conflict so reusing an older snapshot resets its
	// orphan-GC grace clock before user_ace_projects / user_checkpoints link it.
	if _, err := tx.ExecContext(ctx, `INSERT INTO snapshots(id,repository_id,parent_id,created_at) VALUES($1,NULLIF($2,''),NULLIF($3,''),$4) ON CONFLICT(id) DO UPDATE SET created_at=GREATEST(snapshots.created_at, EXCLUDED.created_at)`, s.ID, s.RepositoryID, s.ParentID, s.CreatedAt); err != nil {
		return err
	}
	// One statement for the whole blob set: a per-name INSERT loop cost one
	// round trip per blob, and a 30k-file workspace edited between searches
	// mints a fresh checkpoint almost every time — 5-8s of round trips before
	// retrieval even started.
	if len(s.BlobNames) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO snapshot_blobs(snapshot_id,blob_name) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`, s.ID, s.BlobNames); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if strictlySortedStrings(s.BlobNames) {
		p.cache.putSnapshot(gen, s)
	}
	return nil
}
func (p *Postgres) SnapshotByID(ctx context.Context, id string) (domain.Snapshot, error) {
	cached, ok, gen := p.cache.snapshot(id)
	if ok {
		return cached, nil
	}
	var s domain.Snapshot
	var repoID, parentID sql.NullString
	err := p.db.QueryRowContext(ctx, `SELECT id,repository_id,parent_id,created_at FROM snapshots WHERE id=$1`, id).Scan(&s.ID, &repoID, &parentID, &s.CreatedAt)
	if err != nil {
		return s, mapSQLError(err)
	}
	s.RepositoryID, s.ParentID = repoID.String, parentID.String
	rows, err := p.db.QueryContext(ctx, `SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$1 ORDER BY blob_name`, id)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return s, err
		}
		s.BlobNames = append(s.BlobNames, name)
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	p.cache.putSnapshot(gen, s)
	return s, nil
}
func (p *Postgres) SnapshotExists(ctx context.Context, id string) (bool, error) {
	var exists bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM snapshots WHERE id=$1)`, id).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}
func (p *Postgres) SnapshotFiles(ctx context.Context, snapshotID, modelID string) ([]domain.SnapshotFileInfo, error) {
	exists, err := p.SnapshotExists(ctx, snapshotID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	out := []domain.SnapshotFileInfo{}
	err = p.queryIndexed(ctx, `WITH sb AS (
		SELECT blob_name FROM snapshot_blobs WHERE snapshot_id = $2
	), cs AS (
		SELECT c.blob_name,
			count(*) AS chunks,
			count(*) FILTER (WHERE cv.chunk_id IS NOT NULL OR hv.content_hash IS NOT NULL) AS embedded
		FROM sb
		JOIN chunks c ON c.blob_name = sb.blob_name
		LEFT JOIN chunk_vectors cv ON cv.chunk_id = c.id AND cv.model_id = $1
		LEFT JOIN hash_vectors hv ON c.content_hash <> '' AND hv.content_hash = c.content_hash AND hv.model_id = $1
		GROUP BY c.blob_name
	)
	SELECT split_part(b.path, '#', 1) AS lp,
		coalesce(sum(octet_length(b.content)), 0) AS size_bytes,
		coalesce(sum(cs.chunks), 0) AS chunks,
		coalesce(sum(cs.embedded), 0) AS embedded
	FROM sb
	JOIN blobs b ON b.name = sb.blob_name
	LEFT JOIN cs ON cs.blob_name = sb.blob_name
	GROUP BY lp
	ORDER BY size_bytes DESC, lp ASC`, []any{modelID, snapshotID}, func(rows *sql.Rows) error {
		var f domain.SnapshotFileInfo
		if err := rows.Scan(&f.Path, &f.SizeBytes, &f.ChunkCount, &f.EmbeddedCount); err != nil {
			return err
		}
		out = append(out, f)
		return nil
	})
	return out, err
}
func (p *Postgres) SetUserCheckpoint(ctx context.Context, userID, snapshotID string) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO user_checkpoints(user_id,snapshot_id,updated_at) VALUES($1,$2,$3) ON CONFLICT(user_id) DO UPDATE SET snapshot_id=EXCLUDED.snapshot_id, updated_at=EXCLUDED.updated_at`, userID, snapshotID, time.Now())
	return err
}
func (p *Postgres) UserCheckpoint(ctx context.Context, userID string) (string, error) {
	var id string
	if err := p.db.QueryRowContext(ctx, `SELECT snapshot_id FROM user_checkpoints WHERE user_id=$1`, userID).Scan(&id); err != nil {
		return "", mapSQLError(err)
	}
	return id, nil
}
func (p *Postgres) UserOwnsSnapshot(ctx context.Context, userID, snapshotID string) (bool, error) {
	if snapshotID == "" {
		return false, nil
	}
	var owned bool
	err := p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_ace_projects WHERE user_id=$1 AND snapshot_id=$2)
		OR EXISTS(SELECT 1 FROM user_checkpoints WHERE user_id=$1 AND snapshot_id=$2)`, userID, snapshotID).Scan(&owned)
	return owned, err
}
// SaveBCEProject upserts the project pointer. When the pointer moves to a new
// snapshot (every edit-then-search mints a checkpoint), the old snapshot's
// cached stats are copied to the new one as a provisional row so project
// lists show plausible numbers immediately, and the new row records a
// complete ancestor (base_snapshot_id) that lets the background refresh
// compute it as a small delta instead of re-aggregating the whole snapshot.
func (p *Postgres) SaveBCEProject(ctx context.Context, userID string, ref domain.BCEProjectRef) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var old string
	if err := tx.QueryRowContext(ctx, `SELECT snapshot_id FROM user_ace_projects WHERE user_id=$1 AND project_name=$2 AND branch=$3 FOR UPDATE`, userID, ref.Name, ref.Branch).Scan(&old); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_ace_projects AS p(user_id,project_name,branch,worktree,snapshot_id,updated_at,repo_key) VALUES($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT(user_id,project_name,branch) DO UPDATE SET snapshot_id=EXCLUDED.snapshot_id, worktree=EXCLUDED.worktree, updated_at=EXCLUDED.updated_at, repo_key=CASE WHEN EXCLUDED.repo_key<>'' THEN EXCLUDED.repo_key ELSE p.repo_key END`,
		userID, ref.Name, ref.Branch, ref.Worktree, ref.SnapshotID, time.Now(), ref.RepoKey); err != nil {
		return err
	}
	var seeded []string
	if old != "" && ref.SnapshotID != "" && old != ref.SnapshotID {
		// The base is the nearest complete ancestor: the old snapshot itself
		// when its stats are final, else the base it was itself measured
		// from. Complete rows never change, so a delta against one is exact.
		// The epoch timestamp marks the row stale; DO NOTHING keeps a row
		// the (content-addressed, shared) new snapshot already has.
		rows, err := tx.QueryContext(ctx, `INSERT INTO snapshot_stats(snapshot_id, model_id, files, bytes, chunks, embedded, complete, updated_at, base_snapshot_id)
			SELECT $1, model_id, files, bytes, chunks, embedded, false, 'epoch', CASE WHEN complete THEN snapshot_id ELSE base_snapshot_id END
			FROM snapshot_stats WHERE snapshot_id=$2
			ON CONFLICT (snapshot_id, model_id) DO NOTHING
			RETURNING model_id`, ref.SnapshotID, old)
		if err != nil {
			return err
		}
		for rows.Next() {
			var model string
			if err := rows.Scan(&model); err != nil {
				rows.Close()
				return err
			}
			seeded = append(seeded, model)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Measure the new checkpoint right away while its base is fresh in the
	// chain; the delta is cheap and keeps later list views on cached rows.
	for _, model := range seeded {
		p.queueSnapshotStats(ref.SnapshotID, model)
	}
	return nil
}
func (p *Postgres) EnsureBCEProject(ctx context.Context, userID string, ref domain.BCEProjectRef) (bool, error) {
	r, err := p.db.ExecContext(ctx, `INSERT INTO user_ace_projects(user_id,project_name,branch,worktree,snapshot_id,updated_at,repo_key) VALUES($1,$2,$3,$4,'',$5,$6) ON CONFLICT(user_id,project_name,branch) DO NOTHING`,
		userID, ref.Name, ref.Branch, ref.Worktree, time.Now(), ref.RepoKey)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}
func (p *Postgres) BCEProjectRefs(ctx context.Context, userID string) ([]domain.BCEProjectRef, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT project_name, branch, worktree, protected, snapshot_id, repo_key FROM user_ace_projects WHERE user_id=$1 ORDER BY project_name, branch`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []domain.BCEProjectRef{}
	for rows.Next() {
		var ref domain.BCEProjectRef
		if err := rows.Scan(&ref.Name, &ref.Branch, &ref.Worktree, &ref.Protected, &ref.SnapshotID, &ref.RepoKey); err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}
func (p *Postgres) DeleteBCEProject(ctx context.Context, userID, name, branch string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM user_ace_projects WHERE user_id=$1 AND project_name=$2 AND branch=$3`, userID, name, branch)
	return err
}
func (p *Postgres) SetBCEProjectProtected(ctx context.Context, userID, name, branch string, protected bool) error {
	r, err := p.db.ExecContext(ctx, `UPDATE user_ace_projects SET protected=$4 WHERE user_id=$1 AND project_name=$2 AND branch=$3`, userID, name, branch, protected)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
// userSnapshotsSQL selects every snapshot user or team $1 holds through a
// project row: MCP-archived projects and published managed projects alike.
const userSnapshotsSQL = `SELECT up.snapshot_id FROM user_ace_projects up WHERE up.user_id=$1 AND up.snapshot_id<>''
	UNION SELECT mp.snapshot_id FROM managed_projects mp WHERE (mp.team_id=$1 OR (mp.team_id='' AND mp.owner_id=$1)) AND mp.snapshot_id<>''`

func (p *Postgres) UserHeldBlobNames(ctx context.Context, userID string, names []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := p.db.QueryContext(ctx, `WITH snaps AS (`+userSnapshotsSQL+`)
		SELECT DISTINCT sb.blob_name FROM snapshot_blobs sb
		JOIN snaps ON snaps.snapshot_id=sb.snapshot_id
		JOIN blobs b ON b.name=sb.blob_name
		WHERE sb.blob_name = ANY($2)`, userID, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}
func (p *Postgres) RenameBCEJobs(ctx context.Context, userID, from, to string) error {
	_, err := p.db.ExecContext(ctx, `UPDATE index_jobs SET repository_name=$3 WHERE owner_id=$1 AND repository_name=$2 AND repository_id=''`, userID, from, to)
	return err
}
// UserStorageBytes measures ciphertext at rest over the distinct blob set of
// the user's project snapshots (same octet_length measure as snapshot_stats);
// TOAST reports the size without detoasting, so this stays a metadata scan.
func (p *Postgres) UserStorageBytes(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := p.db.QueryRowContext(ctx, `WITH snaps AS (`+userSnapshotsSQL+`)
		SELECT coalesce(sum(octet_length(b.content)),0) FROM blobs b
		WHERE EXISTS (SELECT 1 FROM snapshot_blobs sb JOIN snaps ON snaps.snapshot_id=sb.snapshot_id
			WHERE sb.blob_name=b.name)`, userID).Scan(&total)
	return total, err
}
func (p *Postgres) DetachBCEProject(ctx context.Context, userID, name, branch string) (string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var snapID string
	if err := tx.QueryRowContext(ctx, `DELETE FROM user_ace_projects WHERE user_id=$1 AND project_name=$2 AND branch=$3 RETURNING snapshot_id`, userID, name, branch).Scan(&snapID); err != nil {
		return "", mapSQLError(err)
	}
	// BCE activity jobs carry no repository row; the empty repository_id
	// guard keeps legacy repo jobs with a same-named repository alive.
	if _, err := tx.ExecContext(ctx, `DELETE FROM index_jobs WHERE owner_id=$1 AND repository_name=$2 AND repository_id=''`, userID, domain.BCEProjectLabel(name, branch)); err != nil {
		return "", err
	}
	return snapID, tx.Commit()
}

func (p *Postgres) PurgeBCESnapshot(ctx context.Context, userID, snapID string) error {
	// Record the write-barrier timestamp up front: any snapshot or blob created
	// or touched by concurrent uploads/searches after startedAt is spared so
	// CAS reuse can never be swept out from under a live checkpoint.
	startedAt := time.Now()
	// Resolve the deletable snapshot family: snapID itself plus older history
	// snapshots of the same workspace (>=50% blob overlap), sparing anything
	// referenced by a surviving project row or by any active checkpoint (only
	// the caller's pointer to snapID itself is cleared so concurrent searches
	// on sibling branches are never harmed).
	doomed, err := p.scanStrings(ctx, `
WITH target AS (
	SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$1
), tsize AS (
	SELECT count(*) AS n FROM target
), ovl AS (
	-- "ovl" 不能叫 overlaps：OVERLAPS 是 PostgreSQL 保留字，做 CTE 名直接语法错误
	SELECT sb.snapshot_id, count(t.blob_name) AS shared, count(*) AS total
	FROM snapshot_blobs sb LEFT JOIN target t ON t.blob_name=sb.blob_name
	GROUP BY sb.snapshot_id
)
SELECT s.id FROM snapshots s
LEFT JOIN ovl o ON o.snapshot_id=s.id
WHERE coalesce(s.repository_id,'')=''
  AND (
    s.id=$1
    OR (s.created_at <= $3
        AND coalesce(o.shared,0) > 0
        AND o.shared::float8 / NULLIF(LEAST(o.total,(SELECT n FROM tsize)),0) >= 0.5)
  )
  AND NOT EXISTS (SELECT 1 FROM user_ace_projects up WHERE up.snapshot_id=s.id)
  AND NOT EXISTS (SELECT 1 FROM managed_projects mp WHERE mp.snapshot_id=s.id)
  AND NOT EXISTS (SELECT 1 FROM user_checkpoints uc WHERE uc.snapshot_id=s.id AND (uc.user_id<>$2 OR s.id<>$1))`, snapID, userID, startedAt)
	if err != nil || len(doomed) == 0 {
		return err
	}
	candidates, err := p.scanStrings(ctx, `SELECT DISTINCT blob_name FROM snapshot_blobs WHERE snapshot_id = ANY($1)`, doomed)
	if err != nil {
		return err
	}
	if slices.Contains(doomed, snapID) {
		if _, err := p.bgDB.ExecContext(ctx, `DELETE FROM user_checkpoints WHERE user_id=$1 AND snapshot_id=$2`, userID, snapID); err != nil {
			return err
		}
	}
	// Delete snapshots and then orphaned blobs in small batches, re-checking
	// live references and the write barrier on every batch so a big project
	// deletion never monopolizes the 2-core host or deletes reused blobs.
	if _, err := p.deleteInBatches(ctx, doomed, orphanSnapshotBatch, `DELETE FROM snapshots s WHERE s.id = ANY($1)
		AND coalesce(s.repository_id,'')=''
		AND NOT EXISTS (SELECT 1 FROM user_ace_projects up WHERE up.snapshot_id=s.id)
		AND NOT EXISTS (SELECT 1 FROM managed_projects mp WHERE mp.snapshot_id=s.id)
		AND NOT EXISTS (SELECT 1 FROM user_checkpoints uc WHERE uc.snapshot_id=s.id)`, nil, func(batch []string) {
		p.cache.invalidateSnapshots(batch...)
	}); err != nil {
		return err
	}
	if len(candidates) == 0 {
		return nil
	}
	_, err = p.deleteInBatches(ctx, candidates, orphanBlobBatch, `DELETE FROM blobs b WHERE b.name = ANY($1)
		AND b.created_at <= $2
		AND NOT EXISTS (SELECT 1 FROM snapshot_blobs s WHERE s.blob_name=b.name)
		AND NOT EXISTS (SELECT 1 FROM repository_files r WHERE r.blob_name=b.name)`, []any{startedAt}, func(batch []string) {
		p.cache.invalidate(batch...)
	})
	return err
}

const (
	orphanSnapshotBatch = 200
	orphanBlobBatch     = 1000
	// Vector rows have no cascades, only their TOASTed vector to free.
	orphanVectorBatch = 2000
	// Metrics/audit TTL cleanup bounds table growth on long-running instances.
	telemetryDeleteBatch = 5000
	metricsRetention     = 30 * 24 * time.Hour
	// orphanBatchPause spaces the batches out so the cascade deletes
	// (snapshot_blobs, chunks, chunk_postings) never monopolize the 2-core
	// host's IO while searches are running.
	orphanBatchPause = 500 * time.Millisecond
)

// CollectOrphans is the periodic counterpart of PurgeBCESnapshot's targeted
// cleanup: checkpoint snapshots no project row or user checkpoint points at,
// then blobs no snapshot or repository file references (chunks, postings and
// chunk vectors follow via FK cascade), then hash_vectors no chunk uses any
// more, plus TTL retention cleanup for metrics (30d) and audit_events (AuditDays).
// Runs on bgDB so nightly sweeps never contend with the online connection pool.
func (p *Postgres) CollectOrphans(ctx context.Context, grace time.Duration) (OrphanCounts, error) {
	var out OrphanCounts
	cutoff := time.Now().Add(-grace)
	for {
		rows, err := p.bgDB.QueryContext(ctx, `DELETE FROM snapshots WHERE id IN (
			SELECT s.id FROM snapshots s
			WHERE coalesce(s.repository_id,'')='' AND s.created_at < $1
			  AND NOT EXISTS (SELECT 1 FROM user_ace_projects p WHERE p.snapshot_id=s.id)
			  AND NOT EXISTS (SELECT 1 FROM managed_projects mp WHERE mp.snapshot_id=s.id)
			  AND NOT EXISTS (SELECT 1 FROM user_checkpoints u WHERE u.snapshot_id=s.id)
			LIMIT $2) RETURNING id`, cutoff, orphanSnapshotBatch)
		if err != nil {
			return out, err
		}
		deleted := make([]string, 0, orphanSnapshotBatch)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return out, err
			}
			deleted = append(deleted, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return out, err
		}
		rows.Close()
		if len(deleted) > 0 {
			p.cache.invalidateSnapshots(deleted...)
		}
		n := int64(len(deleted))
		out.Snapshots += n
		if n < orphanSnapshotBatch {
			break
		}
		if err := sleepCtx(ctx, orphanBatchPause); err != nil {
			return out, err
		}
	}
	names, err := p.scanStrings(ctx, `SELECT b.name FROM blobs b
		WHERE b.created_at < $1
		  AND NOT EXISTS (SELECT 1 FROM snapshot_blobs s WHERE s.blob_name=b.name)
		  AND NOT EXISTS (SELECT 1 FROM repository_files r WHERE r.blob_name=b.name)`, cutoff)
	if err != nil {
		return out, err
	}
	// Re-checked per batch against both references and the cutoff write
	// barrier (ExistingBlobNames/PutBlobWithChunks refresh created_at on reuse); pgcache
	// is invalidated per batch instead of waiting hours for the whole sweep.
	out.Blobs, err = p.deleteInBatches(ctx, names, orphanBlobBatch, `DELETE FROM blobs b WHERE b.name = ANY($1)
		AND b.created_at < $2
		AND NOT EXISTS (SELECT 1 FROM snapshot_blobs s WHERE s.blob_name=b.name)
		AND NOT EXISTS (SELECT 1 FROM repository_files r WHERE r.blob_name=b.name)`, []any{cutoff}, func(batch []string) {
		p.cache.invalidate(batch...)
	})
	if err != nil {
		return out, err
	}
	hashes, err := p.scanStrings(ctx, `SELECT DISTINCT h.content_hash FROM hash_vectors h
		WHERE NOT EXISTS (SELECT 1 FROM chunks c WHERE c.content_hash=h.content_hash AND c.content_hash<>'')`)
	if err != nil {
		return out, err
	}
	out.Vectors, err = p.deleteInBatches(ctx, hashes, orphanVectorBatch, `DELETE FROM hash_vectors h WHERE h.content_hash = ANY($1)
		AND NOT EXISTS (SELECT 1 FROM chunks c WHERE c.content_hash=h.content_hash AND c.content_hash<>'')`, nil, nil)
	if err != nil {
		return out, err
	}
	metricsCutoff := time.Now().Add(-metricsRetention)
	for {
		res, err := p.bgDB.ExecContext(ctx, `DELETE FROM metrics WHERE id IN (SELECT id FROM metrics WHERE recorded_at < $1 LIMIT $2)`, metricsCutoff, telemetryDeleteBatch)
		if err != nil {
			return out, err
		}
		n, _ := res.RowsAffected()
		out.Metrics += n
		if n < telemetryDeleteBatch {
			break
		}
		if err := sleepCtx(ctx, orphanBatchPause); err != nil {
			return out, err
		}
	}
	values, err := p.GetSettings(ctx)
	if err != nil {
		return out, err
	}
	auditCutoff := time.Now().AddDate(0, 0, -AuditDays(values))
	for {
		res, err := p.bgDB.ExecContext(ctx, `DELETE FROM audit_events WHERE id IN (SELECT id FROM audit_events WHERE created_at < $1 LIMIT $2)`, auditCutoff, telemetryDeleteBatch)
		if err != nil {
			return out, err
		}
		n, _ := res.RowsAffected()
		out.Audits += n
		if n < telemetryDeleteBatch {
			break
		}
		if err := sleepCtx(ctx, orphanBatchPause); err != nil {
			return out, err
		}
	}
	_, _ = p.bgDB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
	return out, nil
}

// scanStrings collects a single text column on bgDB (JIT off: the orphan scans
// are large anti-joins where JIT compile time only adds latency).
func (p *Postgres) scanStrings(ctx context.Context, query string, args ...any) ([]string, error) {
	out := []string{}
	// queryTunedOn drives rows.Next itself and calls back once per row.
	err := p.queryTunedOn(ctx, p.bgDB, []string{`SET LOCAL jit = off`}, query, args, func(rows *sql.Rows) error {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		out = append(out, v)
		return nil
	})
	return out, err
}

// deleteInBatches runs stmt on bgDB (with keys bound to $1 and optional
// extraArgs at $2..) over keys in batches, invoking onBatch after each
// committed batch and pausing between them to keep 2-core host IO responsive.
func (p *Postgres) deleteInBatches(ctx context.Context, keys []string, size int, stmt string, extraArgs []any, onBatch func([]string)) (int64, error) {
	var total int64
	args := make([]any, 1+len(extraArgs))
	copy(args[1:], extraArgs)
	for start := 0; start < len(keys); start += size {
		batch := keys[start:min(start+size, len(keys))]
		args[0] = batch
		res, err := p.bgDB.ExecContext(ctx, stmt, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if onBatch != nil && n > 0 {
			onBatch(batch)
		}
		if start+size < len(keys) {
			if err := sleepCtx(ctx, orphanBatchPause); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *Postgres) ListBCEProjects(ctx context.Context, userID, modelID string) ([]domain.BCEProject, error) {
	return p.listBCEProjects(ctx, userID, modelID)
}
func (p *Postgres) ListAllBCEProjects(ctx context.Context, modelID string) ([]domain.BCEProject, error) {
	return p.listBCEProjects(ctx, "", modelID)
}
func (p *Postgres) BCEProjectTotals(ctx context.Context, modelID string) (map[string]domain.BCEProjectTotals, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT p.user_id, count(*), coalesce(sum(st.bytes),0) FROM (
			SELECT user_id, snapshot_id FROM user_ace_projects
			UNION ALL SELECT CASE WHEN team_id<>'' THEN team_id ELSE owner_id END, snapshot_id FROM managed_projects) p
		LEFT JOIN snapshot_stats st ON st.snapshot_id=p.snapshot_id AND st.model_id=$1 GROUP BY p.user_id`, modelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]domain.BCEProjectTotals{}
	for rows.Next() {
		var id string
		var t domain.BCEProjectTotals
		if err := rows.Scan(&id, &t.Projects, &t.StorageBytes); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// snapshotStatsTTL bounds how stale the cached stats of a still-indexing
// snapshot may get; completed snapshots never recompute (they are immutable).
const snapshotStatsTTL = 15 * time.Second

func (p *Postgres) listBCEProjects(ctx context.Context, userID, modelID string) ([]domain.BCEProject, error) {
	// Per-snapshot aggregates (file/byte/chunk counts and embedding coverage)
	// are served from the snapshot_stats cache. Snapshots are immutable, so a
	// snapshot whose coverage reached 100% is final and its row never needs
	// recomputing; the rest refresh in the background (see snapshotStats), so
	// a list view is a couple of indexed reads however many checkpoints the
	// projects churned through.
	filter := ``
	args := []any{}
	if userID != "" {
		filter = ` WHERE p.user_id=$1`
		args = append(args, userID)
	}
	rows, err := p.db.QueryContext(ctx, `SELECT p.user_id, u.username, p.project_name, p.branch, p.worktree, p.protected, p.snapshot_id, p.updated_at
		FROM user_ace_projects p JOIN users u ON u.id=p.user_id`+filter+` ORDER BY p.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.BCEProject{}
	snapIDs := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var pr domain.BCEProject
		if err := rows.Scan(&pr.OwnerID, &pr.OwnerUsername, &pr.Name, &pr.Branch, &pr.Worktree, &pr.Protected, &pr.SnapshotID, &pr.UpdatedAt); err != nil {
			return nil, err
		}
		if pr.SnapshotID != "" && !seen[pr.SnapshotID] {
			seen[pr.SnapshotID] = true
			snapIDs = append(snapIDs, pr.SnapshotID)
		}
		out = append(out, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(snapIDs) == 0 {
		return out, nil
	}
	stats, err := p.snapshotStats(ctx, snapIDs, modelID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if st, ok := stats[out[i].SnapshotID]; ok {
			out[i].FileCount, out[i].StorageBytes, out[i].ChunkCount, out[i].EmbeddedCount = int(st.files), st.bytes, int(st.chunks), int(st.embedded)
		}
	}
	return out, nil
}

type snapStat struct {
	files, bytes, chunks, embedded int64
}

// snapshotStats returns the cached per-snapshot aggregates and never computes
// inside the request: snapshots whose row is missing, or incomplete and older
// than snapshotStatsTTL, are queued for the background worker and served as
// they stand (provisional rows seeded by SaveBCEProject carry the previous
// checkpoint's numbers). Computing inline made every admin list view that
// met a fresh checkpoint pay a multi-second aggregate, and list views fire
// on every search event.
func (p *Postgres) snapshotStats(ctx context.Context, snapIDs []string, modelID string) (map[string]snapStat, error) {
	out := map[string]snapStat{}
	rows, err := p.db.QueryContext(ctx, `SELECT snapshot_id, files, bytes, chunks, embedded, complete OR updated_at > now() - $3::interval FROM snapshot_stats
		WHERE model_id=$1 AND snapshot_id = ANY($2)`,
		modelID, snapIDs, fmt.Sprintf("%d seconds", int(snapshotStatsTTL.Seconds())))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var st snapStat
		var fresh bool
		if err := rows.Scan(&id, &st.files, &st.bytes, &st.chunks, &st.embedded, &fresh); err != nil {
			return nil, err
		}
		out[id] = st
		if !fresh {
			p.queueSnapshotStats(id, modelID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range snapIDs {
		if _, ok := out[id]; !ok {
			p.queueSnapshotStats(id, modelID)
		}
	}
	return out, nil
}

// queueSnapshotStats schedules one (snapshot, model) stats refresh. A single
// worker drains the queue serially: a full aggregate over a 30k-file snapshot
// costs seconds, and several racing on a 2-core host stall searches.
func (p *Postgres) queueSnapshotStats(snapshotID, modelID string) {
	if p.stopCtx.Err() != nil {
		return
	}
	p.statsMu.Lock()
	defer p.statsMu.Unlock()
	p.statsPending[statsKey{snapshotID: snapshotID, modelID: modelID}] = struct{}{}
	if !p.statsRunning {
		p.statsRunning = true
		p.bgWG.Add(1)
		go func() {
			defer p.bgWG.Done()
			p.drainSnapshotStats()
		}()
	}
}

func (p *Postgres) drainSnapshotStats() {
	for {
		p.statsMu.Lock()
		if p.stopCtx.Err() != nil {
			p.statsPending = map[statsKey]struct{}{}
			p.statsRunning = false
			p.statsMu.Unlock()
			return
		}
		var item statsKey
		for k := range p.statsPending {
			item = k
			break
		}
		if item.snapshotID == "" {
			p.statsRunning = false
			p.statsMu.Unlock()
			return
		}
		delete(p.statsPending, item)
		p.statsMu.Unlock()
		ctx, cancel := context.WithTimeout(p.stopCtx, 2*time.Minute)
		if err := p.refreshSnapshotStats(ctx, item.snapshotID, item.modelID); err != nil && p.stopCtx.Err() == nil {
			slog.Warn("snapshot stats refresh failed", "snapshot", item.snapshotID, "err", err)
		}
		cancel()
	}
}

// refreshSnapshotStats recomputes one snapshot's row. With a complete base
// ancestor (recorded when the project pointer moved) only the blob-set
// difference is aggregated, falling back to the full aggregate whenever a
// shared logical path (e.g. filenames containing '#' or partial pseudo-chunk
// changes) or inconsistent counts could drift the delta.
func (p *Postgres) refreshSnapshotStats(ctx context.Context, snapshotID, modelID string) error {
	tx, err := p.bgDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, set := range []string{`SET LOCAL jit = off`, `SET LOCAL random_page_cost = 1.1`} {
		if _, err := tx.ExecContext(ctx, set); err != nil {
			return err
		}
	}
	refreshFull := func() error {
		// storage_bytes measures ciphertext at rest; large files arrive as
		// path#chunkNofM pseudo-path blobs, so the file count collapses that
		// suffix. A non-empty snapshot with 0 chunks yet must stay incomplete
		// so subsequent chunk writes and embeddings still refresh it.
		_, err := tx.ExecContext(ctx, `WITH blob_stats AS (
			SELECT count(DISTINCT split_part(b.path,'#',1)) AS files, coalesce(sum(octet_length(b.content)),0) AS bytes
			FROM snapshot_blobs sb JOIN blobs b ON b.name=sb.blob_name
			WHERE sb.snapshot_id = $2
		), chunk_stats AS (
			SELECT count(*) AS chunks,
				count(*) FILTER (WHERE cv.chunk_id IS NOT NULL OR hv.content_hash IS NOT NULL) AS embedded
			FROM snapshot_blobs sb
			JOIN chunks c ON c.blob_name=sb.blob_name
			LEFT JOIN chunk_vectors cv ON cv.chunk_id=c.id AND cv.model_id=$1
			LEFT JOIN hash_vectors hv ON c.content_hash<>'' AND hv.content_hash=c.content_hash AND hv.model_id=$1
			WHERE sb.snapshot_id = $2
		)
		INSERT INTO snapshot_stats(snapshot_id, model_id, files, bytes, chunks, embedded, complete, updated_at)
		SELECT $2, $1, bs.files, bs.bytes, cs.chunks, cs.embedded, (bs.files = 0 OR (cs.chunks > 0 AND cs.embedded >= cs.chunks)), now()
		FROM blob_stats bs, chunk_stats cs
		WHERE EXISTS (SELECT 1 FROM snapshots WHERE id=$2)
		ON CONFLICT (snapshot_id, model_id) DO UPDATE SET files=excluded.files, bytes=excluded.bytes,
			chunks=excluded.chunks, embedded=excluded.embedded, complete=excluded.complete, updated_at=excluded.updated_at`, modelID, snapshotID)
		return err
	}
	var base string
	var bst snapStat
	err = tx.QueryRowContext(ctx, `SELECT s.base_snapshot_id, b.files, b.bytes, b.chunks, b.embedded
		FROM snapshot_stats s JOIN snapshot_stats b ON b.snapshot_id=s.base_snapshot_id AND b.model_id=s.model_id AND b.complete
		WHERE s.snapshot_id=$1 AND s.model_id=$2 AND s.base_snapshot_id <> ''`, snapshotID, modelID).Scan(&base, &bst.files, &bst.bytes, &bst.chunks, &bst.embedded)
	switch {
	case err == nil:
		var dFiles, dBytes, addChunks, addEmbedded, rmChunks int64
		var hasSharedLP bool
		err = tx.QueryRowContext(ctx, `WITH added AS (
			SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$1 EXCEPT SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$2
		), removed AS (
			SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$2 EXCEPT SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$1
		), ab AS (
			SELECT split_part(b.path,'#',1) AS lp, octet_length(b.content) AS sz FROM added a JOIN blobs b ON b.name=a.blob_name
		), rb AS (
			SELECT split_part(b.path,'#',1) AS lp, octet_length(b.content) AS sz FROM removed r JOIN blobs b ON b.name=r.blob_name
		), ac AS (
			SELECT count(*) AS chunks, count(*) FILTER (WHERE cv.chunk_id IS NOT NULL OR hv.content_hash IS NOT NULL) AS embedded
			FROM added a JOIN chunks c ON c.blob_name=a.blob_name
			LEFT JOIN chunk_vectors cv ON cv.chunk_id=c.id AND cv.model_id=$3
			LEFT JOIN hash_vectors hv ON c.content_hash<>'' AND hv.content_hash=c.content_hash AND hv.model_id=$3
		), touched_lp AS (
			SELECT lp FROM ab UNION SELECT lp FROM rb
		)
		SELECT
			(SELECT count(DISTINCT lp) FROM ab WHERE lp NOT IN (SELECT lp FROM rb)) - (SELECT count(DISTINCT lp) FROM rb WHERE lp NOT IN (SELECT lp FROM ab)),
			coalesce((SELECT sum(sz) FROM ab),0) - coalesce((SELECT sum(sz) FROM rb),0),
			(SELECT chunks FROM ac), (SELECT embedded FROM ac),
			(SELECT count(*) FROM removed r JOIN chunks c ON c.blob_name=r.blob_name),
			EXISTS (
				SELECT 1 FROM (
					SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$1
					INTERSECT
					SELECT blob_name FROM snapshot_blobs WHERE snapshot_id=$2
				) keep
				JOIN blobs b ON b.name=keep.blob_name
				WHERE split_part(b.path,'#',1) IN (SELECT lp FROM touched_lp)
			)`,
			snapshotID, base, modelID).Scan(&dFiles, &dBytes, &addChunks, &addEmbedded, &rmChunks, &hasSharedLP)
		if err != nil {
			return err
		}
		st := snapStat{files: bst.files + dFiles, bytes: bst.bytes + dBytes, chunks: bst.chunks - rmChunks + addChunks, embedded: bst.embedded - rmChunks + addEmbedded}
		if hasSharedLP || st.files < 0 || st.bytes < 0 || st.chunks < 0 || st.embedded < 0 || st.embedded > st.chunks {
			if err := refreshFull(); err != nil {
				return err
			}
		} else {
			// Explicit ::bigint casts prevent PG 42P08 type deduction errors.
			if _, err := tx.ExecContext(ctx, `UPDATE snapshot_stats
				SET files=$3, bytes=$4, chunks=$5, embedded=$6,
				    complete=($3::bigint = 0 OR ($5::bigint > 0 AND $6::bigint >= $5::bigint)),
				    updated_at=now()
				WHERE snapshot_id=$1 AND model_id=$2`, snapshotID, modelID, st.files, st.bytes, st.chunks, st.embedded); err != nil {
				return err
			}
		}
	case errors.Is(err, sql.ErrNoRows):
		if err := refreshFull(); err != nil {
			return err
		}
	default:
		return err
	}
	return tx.Commit()
}
func (p *Postgres) RecordBCEUsage(ctx context.Context, userID, endpoint string, units int64) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO ace_usage(user_id,day,endpoint,calls,units) VALUES($1,`+sqlToday+`,$2,1,$3) ON CONFLICT(user_id,day,endpoint) DO UPDATE SET calls=ace_usage.calls+1, units=ace_usage.units+EXCLUDED.units`, userID, endpoint, units)
	return err
}
func (p *Postgres) ListBCEUsage(ctx context.Context, days int) ([]domain.BCEUsage, error) {
	if days <= 0 {
		days = 30
	}
	rows, err := p.db.QueryContext(ctx, `SELECT user_id,endpoint,SUM(calls),SUM(units),MAX(day) FROM ace_usage WHERE day > `+sqlToday+` - $1::int GROUP BY user_id,endpoint ORDER BY SUM(calls) DESC`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.BCEUsage{}
	for rows.Next() {
		var u domain.BCEUsage
		if err := rows.Scan(&u.UserID, &u.Endpoint, &u.Calls, &u.Units, &u.LastDay); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
func (p *Postgres) BCEUsageDaily(ctx context.Context, userID string, days int) ([]domain.BCEUsageDay, error) {
	if days <= 0 {
		days = 30
	}
	rows, err := p.db.QueryContext(ctx, `SELECT day,endpoint,SUM(calls),SUM(units) FROM ace_usage WHERE day > `+sqlToday+` - $1::int AND ($2::text = '' OR user_id = $2) GROUP BY day,endpoint ORDER BY day,endpoint`, days, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.BCEUsageDay{}
	for rows.Next() {
		var u domain.BCEUsageDay
		if err := rows.Scan(&u.Day, &u.Endpoint, &u.Calls, &u.Units); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
func (p *Postgres) AddQuotaUsage(ctx context.Context, userID, kind string, n int64) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO user_quota_usage(user_id,day,kind,used) VALUES($1,`+sqlToday+`,$2,GREATEST($3,0)) ON CONFLICT(user_id,day,kind) DO UPDATE SET used=GREATEST(user_quota_usage.used+$3,0)`, userID, kind, n)
	return err
}
func (p *Postgres) TryConsumeQuota(ctx context.Context, userID, kind string, delta, limit int64) (bool, int64, error) {
	if delta < 0 {
		delta = 0
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_quota_usage(user_id,day,kind,used) VALUES($1,`+sqlToday+`,$2,0) ON CONFLICT(user_id,day,kind) DO NOTHING`, userID, kind); err != nil {
		return false, 0, err
	}
	var used int64
	err = tx.QueryRowContext(ctx, `UPDATE user_quota_usage SET used = used + $3 WHERE user_id=$1 AND day=`+sqlToday+` AND kind=$2 AND used + $3 <= $4 RETURNING used`, userID, kind, delta, limit).Scan(&used)
	if err == nil {
		return true, used, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, 0, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT used FROM user_quota_usage WHERE user_id=$1 AND day=`+sqlToday+` AND kind=$2`, userID, kind).Scan(&used); err != nil {
		return false, 0, err
	}
	return false, used, tx.Commit()
}
func (p *Postgres) QuotaUsageToday(ctx context.Context, userID string) (map[string]int64, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT kind,used FROM user_quota_usage WHERE user_id=$1 AND day=`+sqlToday, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var kind string
		var used int64
		if err := rows.Scan(&kind, &used); err != nil {
			return nil, err
		}
		out[kind] = used
	}
	return out, rows.Err()
}
func (p *Postgres) QuotaUsageTodayAll(ctx context.Context) (map[string]map[string]int64, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT user_id,kind,used FROM user_quota_usage WHERE day=`+sqlToday)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]int64{}
	for rows.Next() {
		var userID, kind string
		var used int64
		if err := rows.Scan(&userID, &kind, &used); err != nil {
			return nil, err
		}
		if out[userID] == nil {
			out[userID] = map[string]int64{}
		}
		out[userID][kind] = used
	}
	return out, rows.Err()
}
func (p *Postgres) ResetQuotaUsage(ctx context.Context, userID string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM user_quota_usage WHERE user_id=$1 AND day=`+sqlToday, userID)
	return err
}
// formatVector renders a float32 slice in pgvector's text input form
// ("[0.1,0.2,...]"); vectors are sent and stored as the pgvector `vector`
// type so similarity is computed inside the database.
func formatVector(v []float32) string {
	var b strings.Builder
	b.Grow(len(v)*10 + 2)
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// parseVector reads pgvector's text output form back into a float32 slice.
func parseVector(s string) []float32 {
	s = strings.Trim(strings.TrimSpace(s), "[]")
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]float32, len(parts))
	for i, p := range parts {
		f, _ := strconv.ParseFloat(strings.TrimSpace(p), 32)
		out[i] = float32(f)
	}
	return out
}

// decodeVector reads the legacy bytea float32-LE encoding still present in
// the pre-pgvector tables while the background migration copies them over.
func decodeVector(raw []byte) []float32 {
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out
}
func (p *Postgres) CreateJob(ctx context.Context, j domain.IndexJob) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO index_jobs(id,repository_id,repository_name,owner_id,revision,status,priority,stage,files_added,files_updated,files_deleted,duration_ms,queue_ms,parse_ms,embedding_ms,write_ms,error,created_at,started_at,completed_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`, jobArgs(j)...)
	return err
}
func jobArgs(j domain.IndexJob) []any {
	return []any{j.ID, j.RepositoryID, j.Repository, j.OwnerID, j.Revision, j.Status, j.Priority, j.Stage, j.FilesAdded, j.FilesUpdated, j.FilesDeleted, j.DurationMS, j.QueueMS, j.ParseMS, j.EmbeddingMS, j.WriteMS, j.Error, j.CreatedAt, nullTime(j.StartedAt), nullTime(j.CompletedAt)}
}
func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
func (p *Postgres) UpdateJob(ctx context.Context, j domain.IndexJob) error {
	res, err := p.db.ExecContext(ctx, `UPDATE index_jobs SET status=$2,stage=$3,files_added=$4,files_updated=$5,files_deleted=$6,duration_ms=$7,queue_ms=$8,parse_ms=$9,embedding_ms=$10,write_ms=$11,error=$12,started_at=$13,completed_at=$14 WHERE id=$1`, j.ID, j.Status, j.Stage, j.FilesAdded, j.FilesUpdated, j.FilesDeleted, j.DurationMS, j.QueueMS, j.ParseMS, j.EmbeddingMS, j.WriteMS, j.Error, nullTime(j.StartedAt), nullTime(j.CompletedAt))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
func scanJob(row interface{ Scan(...any) error }) (domain.IndexJob, error) {
	var j domain.IndexJob
	var started, completed sql.NullTime
	err := row.Scan(&j.ID, &j.RepositoryID, &j.Repository, &j.OwnerID, &j.Revision, &j.Status, &j.Priority, &j.Stage, &j.FilesAdded, &j.FilesUpdated, &j.FilesDeleted, &j.DurationMS, &j.QueueMS, &j.ParseMS, &j.EmbeddingMS, &j.WriteMS, &j.Error, &j.CreatedAt, &started, &completed)
	if started.Valid {
		j.StartedAt = started.Time
	}
	if completed.Valid {
		j.CompletedAt = completed.Time
	}
	return j, mapSQLError(err)
}

const jobSelect = `SELECT id,repository_id,repository_name,owner_id,revision,status,priority,stage,files_added,files_updated,files_deleted,duration_ms,queue_ms,parse_ms,embedding_ms,write_ms,error,created_at,started_at,completed_at FROM index_jobs`

func (p *Postgres) JobByID(ctx context.Context, id string) (domain.IndexJob, error) {
	return scanJob(p.db.QueryRowContext(ctx, jobSelect+` WHERE id=$1`, id))
}
func (p *Postgres) ListJobs(ctx context.Context, owner string, all bool, limit int) ([]domain.IndexJob, error) {
	q := jobSelect
	args := []any{}
	if !all {
		q += ` WHERE owner_id=$1`
		args = append(args, owner)
	}
	q += ` ORDER BY created_at DESC`
	if limit > 0 {
		q += ` LIMIT $` + strconv.Itoa(len(args)+1)
		args = append(args, limit)
	}
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.IndexJob{}
	for rows.Next() {
		j, e := scanJob(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
func (p *Postgres) JobsByStatus(ctx context.Context, status domain.JobStatus) ([]domain.IndexJob, error) {
	rows, err := p.db.QueryContext(ctx, jobSelect+` WHERE status=$1`, string(status))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.IndexJob{}
	for rows.Next() {
		j, e := scanJob(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
// sqlToday is the calendar day daily quotas and usage roll over on:
// Beijing midnight (QuotaZone), not the database server's UTC date.
const sqlToday = `(now() AT TIME ZONE 'Asia/Shanghai')::date`

func (p *Postgres) RecordMetric(ctx context.Context, m domain.MetricPoint) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO metrics(scope,repository_id,user_id,name,value,recorded_at) VALUES($1,NULLIF($2,''),NULLIF($3,''),$4,$5,$6)`, m.Scope, m.RepositoryID, m.UserID, m.Name, m.Value, m.Timestamp)
	return err
}
func (p *Postgres) UserMetrics(ctx context.Context, userID, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT scope,COALESCE(repository_id,''),user_id,name,value,recorded_at FROM metrics WHERE user_id=$1 AND name=$2 AND recorded_at >= $3 ORDER BY recorded_at DESC LIMIT $4`, userID, name, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.MetricPoint{}
	for rows.Next() {
		var m domain.MetricPoint
		if err := rows.Scan(&m.Scope, &m.RepositoryID, &m.UserID, &m.Name, &m.Value, &m.Timestamp); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	slices.Reverse(out)
	return out, rows.Err()
}
func (p *Postgres) Metrics(ctx context.Context, repo, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	q := `SELECT scope,COALESCE(repository_id,''),name,value,recorded_at FROM metrics WHERE recorded_at >= $1`
	args := []any{since}
	if repo != "" {
		q += ` AND repository_id=$2`
		args = append(args, repo)
	}
	if name != "" {
		q += ` AND name=$` + strconv.Itoa(len(args)+1)
		args = append(args, name)
	}
	if limit > 0 {
		q += ` ORDER BY recorded_at DESC LIMIT $` + strconv.Itoa(len(args)+1)
		args = append(args, limit)
	} else {
		q += ` ORDER BY recorded_at`
	}
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.MetricPoint{}
	for rows.Next() {
		var m domain.MetricPoint
		if err := rows.Scan(&m.Scope, &m.RepositoryID, &m.Name, &m.Value, &m.Timestamp); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if limit > 0 {
		slices.Reverse(out)
	}
	return out, rows.Err()
}
func (p *Postgres) CreateAudit(ctx context.Context, a domain.AuditEvent) error {
	raw, _ := json.Marshal(a.Metadata)
	_, err := p.db.ExecContext(ctx, `INSERT INTO audit_events(id,actor_id,actor,action,target_type,target_id,result,metadata,created_at,team_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, a.ID, a.ActorID, a.Actor, a.Action, a.TargetType, a.TargetID, a.Result, raw, a.CreatedAt, a.TeamID)
	return err
}
func (p *Postgres) CreateAnnouncement(ctx context.Context, a domain.Announcement) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO announcements(id,title,content,author_id,author,created_at) VALUES($1,$2,$3,$4,$5,$6)`, a.ID, a.Title, a.Content, a.AuthorID, a.Author, a.CreatedAt)
	return err
}
func (p *Postgres) ListAnnouncements(ctx context.Context, limit int) ([]domain.Announcement, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+announcementColumns+` FROM announcements ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Announcement{}
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func (p *Postgres) LatestAnnouncement(ctx context.Context) (domain.Announcement, error) {
	return scanAnnouncement(p.db.QueryRowContext(ctx, `SELECT `+announcementColumns+` FROM announcements ORDER BY created_at DESC LIMIT 1`))
}
func (p *Postgres) UpdateAnnouncement(ctx context.Context, a domain.Announcement, renotify bool) (domain.Announcement, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Announcement{}, err
	}
	defer func() { _ = tx.Rollback() }()
	stored, err := scanAnnouncement(tx.QueryRowContext(ctx, `UPDATE announcements SET title=$2,content=$3,updated_at=$4 WHERE id=$1 RETURNING `+announcementColumns, a.ID, a.Title, a.Content, a.UpdatedAt))
	if err != nil {
		return domain.Announcement{}, err
	}
	if renotify {
		if _, err := tx.ExecContext(ctx, `DELETE FROM announcement_dismissals WHERE announcement_id=$1`, a.ID); err != nil {
			return domain.Announcement{}, err
		}
	}
	return stored, tx.Commit()
}
func (p *Postgres) DeleteAnnouncement(ctx context.Context, id string) error {
	result, err := p.db.ExecContext(ctx, `DELETE FROM announcements WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
func (p *Postgres) DismissAnnouncement(ctx context.Context, userID, announcementID string) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO announcement_dismissals(user_id,announcement_id,dismissed_at) VALUES($1,$2,now()) ON CONFLICT(user_id) DO UPDATE SET announcement_id=excluded.announcement_id,dismissed_at=excluded.dismissed_at`, userID, announcementID)
	return err
}
func (p *Postgres) DismissedAnnouncement(ctx context.Context, userID string) (string, error) {
	var id string
	err := p.db.QueryRowContext(ctx, `SELECT announcement_id FROM announcement_dismissals WHERE user_id=$1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (p *Postgres) GetSettings(ctx context.Context) (map[string]string, error) {
	return p.readSettings(ctx, p.db)
}
func (p *Postgres) SetSettings(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	// Sort keys so concurrent setting saves lock rows in a fixed order.
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, k := range keys {
		v, err := p.sealSetting(k, values[k], p.encryptModelKeys)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO system_settings(key,value,updated_at) VALUES($1,$2,now()) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const schema = `
CREATE TABLE IF NOT EXISTS config_revisions (id bigserial PRIMARY KEY, status text NOT NULL, data text NOT NULL, created_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS users (id text PRIMARY KEY, username text UNIQUE NOT NULL, role text NOT NULL, disabled boolean NOT NULL DEFAULT false, password_hash text NOT NULL, created_at timestamptz NOT NULL, last_active_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS sessions (token_hash text PRIMARY KEY, csrf_token text NOT NULL, user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS sessions_user_idx ON sessions(user_id);
CREATE TABLE IF NOT EXISTS repositories (id text PRIMARY KEY, owner_id text NOT NULL REFERENCES users(id), name text NOT NULL, root_path text NOT NULL, branch text NOT NULL, base_snapshot text NOT NULL, status text NOT NULL, file_count int NOT NULL, chunk_count int NOT NULL, storage_bytes bigint NOT NULL, current_revision bigint NOT NULL, indexed_revision bigint NOT NULL, index_lag_ms bigint NOT NULL, search_p95_ms double precision NOT NULL, embedding_model text NOT NULL, last_synced_at timestamptz NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, paused boolean NOT NULL DEFAULT false);
CREATE INDEX IF NOT EXISTS repositories_owner_idx ON repositories(owner_id);
CREATE TABLE IF NOT EXISTS blobs (name text PRIMARY KEY, path text NOT NULL, content text NOT NULL, created_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS repository_files (repository_id text NOT NULL REFERENCES repositories(id) ON DELETE CASCADE, blob_name text NOT NULL REFERENCES blobs(name), path text NOT NULL, content_hash text NOT NULL, line_count int NOT NULL, language text NOT NULL, updated_at timestamptz NOT NULL, PRIMARY KEY(repository_id,path));
CREATE INDEX IF NOT EXISTS repository_files_blob_idx ON repository_files(blob_name);
CREATE TABLE IF NOT EXISTS index_jobs (id text PRIMARY KEY, repository_id text NOT NULL REFERENCES repositories(id) ON DELETE CASCADE, repository_name text NOT NULL, owner_id text NOT NULL REFERENCES users(id), revision bigint NOT NULL, status text NOT NULL, priority text NOT NULL, stage text NOT NULL, files_added int NOT NULL, files_updated int NOT NULL, files_deleted int NOT NULL, duration_ms bigint NOT NULL, queue_ms bigint NOT NULL, parse_ms bigint NOT NULL, embedding_ms bigint NOT NULL, write_ms bigint NOT NULL, error text NOT NULL, created_at timestamptz NOT NULL, started_at timestamptz, completed_at timestamptz);
CREATE INDEX IF NOT EXISTS index_jobs_owner_idx ON index_jobs(owner_id,created_at DESC);
CREATE TABLE IF NOT EXISTS metrics (id bigserial PRIMARY KEY, scope text NOT NULL, repository_id text REFERENCES repositories(id) ON DELETE CASCADE, name text NOT NULL, value double precision NOT NULL, recorded_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS metrics_lookup_idx ON metrics(repository_id,name,recorded_at DESC);
CREATE INDEX IF NOT EXISTS metrics_name_time_idx ON metrics(name,recorded_at DESC);
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS user_id text;
CREATE INDEX IF NOT EXISTS metrics_user_name_time_idx ON metrics(user_id,name,recorded_at DESC) WHERE user_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS audit_events (id text PRIMARY KEY, actor_id text NOT NULL, actor text NOT NULL, action text NOT NULL, target_type text NOT NULL, target_id text NOT NULL, result text NOT NULL, metadata jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS audit_created_idx ON audit_events(created_at DESC);
CREATE TABLE IF NOT EXISTS system_settings (key text PRIMARY KEY, value text NOT NULL, updated_at timestamptz NOT NULL DEFAULT now());
ALTER TABLE repositories ADD COLUMN IF NOT EXISTS snapshot_id text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS chunks (id text PRIMARY KEY, blob_name text NOT NULL REFERENCES blobs(name) ON DELETE CASCADE, seq int NOT NULL, symbol text NOT NULL DEFAULT '', symbol_kind text NOT NULL DEFAULT '', start_line int NOT NULL, end_line int NOT NULL, language text NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS chunks_blob_idx ON chunks(blob_name);
CREATE TABLE IF NOT EXISTS snapshots (id text PRIMARY KEY, repository_id text, parent_id text, created_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS snapshot_blobs (snapshot_id text NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE, blob_name text NOT NULL, PRIMARY KEY(snapshot_id,blob_name));
CREATE TABLE IF NOT EXISTS eval_cases (id text PRIMARY KEY, repository_id text NOT NULL REFERENCES repositories(id) ON DELETE CASCADE, query text NOT NULL, expected_paths jsonb NOT NULL DEFAULT '[]', expected_keywords jsonb NOT NULL DEFAULT '[]', created_at timestamptz NOT NULL);
ALTER TABLE eval_cases ADD COLUMN IF NOT EXISTS expected_symbols text[] NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS eval_cases_repo_idx ON eval_cases(repository_id,created_at);
ALTER TABLE chunks ADD COLUMN IF NOT EXISTS token_count int NOT NULL DEFAULT 0;
ALTER TABLE chunks ADD COLUMN IF NOT EXISTS summary text NOT NULL DEFAULT '';
ALTER TABLE chunks ADD COLUMN IF NOT EXISTS content_hash text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS chunks_content_hash_idx ON chunks(content_hash) WHERE content_hash <> '';
CREATE EXTENSION IF NOT EXISTS vector;
CREATE TABLE IF NOT EXISTS chunk_vectors (chunk_id text NOT NULL REFERENCES chunks(id) ON DELETE CASCADE, model_id text NOT NULL, dims int NOT NULL, vec vector NOT NULL, PRIMARY KEY(chunk_id,model_id));
CREATE TABLE IF NOT EXISTS hash_vectors (content_hash text NOT NULL, model_id text NOT NULL, dims int NOT NULL, vec vector NOT NULL, PRIMARY KEY(content_hash,model_id));
ALTER TABLE chunk_vectors ADD COLUMN IF NOT EXISTS sketch bit varying;
ALTER TABLE hash_vectors ADD COLUMN IF NOT EXISTS sketch bit varying;
CREATE TABLE IF NOT EXISTS snapshot_stats (snapshot_id text NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE, model_id text NOT NULL, files bigint NOT NULL, bytes bigint NOT NULL, chunks bigint NOT NULL, embedded bigint NOT NULL, complete boolean NOT NULL, updated_at timestamptz NOT NULL, PRIMARY KEY(snapshot_id,model_id));
ALTER TABLE snapshot_stats ADD COLUMN IF NOT EXISTS base_snapshot_id text NOT NULL DEFAULT '';
ALTER TABLE chunks ADD COLUMN IF NOT EXISTS rid bigint GENERATED BY DEFAULT AS IDENTITY;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chunks_rid_unique') THEN
    ALTER TABLE chunks ADD CONSTRAINT chunks_rid_unique UNIQUE (rid);
  END IF;
END $$;
CREATE TABLE IF NOT EXISTS chunk_postings (chunk_rid bigint NOT NULL REFERENCES chunks(rid) ON DELETE CASCADE, term text NOT NULL, tf int NOT NULL, PRIMARY KEY(chunk_rid,term));
ALTER TABLE users ADD COLUMN IF NOT EXISTS ace_token_hash text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS ace_token_cipher text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS email text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS linuxdo_id bigint NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS linuxdo_username text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS trust_level integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS max_output_tokens integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS auto_purge_days integer NOT NULL DEFAULT 0;
ALTER TABLE users ALTER COLUMN auto_purge_days SET DEFAULT 60;
ALTER TABLE users ADD COLUMN IF NOT EXISTS quota_storage_mb integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS quota_daily_retrieval integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS quota_daily_enhance integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS quota_daily_upload integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS rpm_retrieval integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS rpm_upload integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS rpm_enhance integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS oauth_id text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS memory_off boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN IF NOT EXISTS seen_version text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS email_unverified boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX IF NOT EXISTS users_email_unique ON users(email) WHERE email <> '';
CREATE UNIQUE INDEX IF NOT EXISTS users_linuxdo_id_unique ON users(linuxdo_id) WHERE linuxdo_id <> 0;
CREATE UNIQUE INDEX IF NOT EXISTS users_oauth_id_unique ON users(oauth_id) WHERE oauth_id <> '';
CREATE UNIQUE INDEX IF NOT EXISTS users_ace_token_idx ON users(ace_token_hash) WHERE ace_token_hash <> '';
CREATE TABLE IF NOT EXISTS user_checkpoints (user_id text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, snapshot_id text NOT NULL, updated_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS user_ace_projects (user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, project_name text NOT NULL, branch text NOT NULL DEFAULT '', worktree boolean NOT NULL DEFAULT false, snapshot_id text NOT NULL, updated_at timestamptz NOT NULL, PRIMARY KEY(user_id,project_name,branch));
ALTER TABLE user_ace_projects ADD COLUMN IF NOT EXISTS branch text NOT NULL DEFAULT '';
ALTER TABLE user_ace_projects ADD COLUMN IF NOT EXISTS worktree boolean NOT NULL DEFAULT false;
ALTER TABLE user_ace_projects ADD COLUMN IF NOT EXISTS protected boolean NOT NULL DEFAULT false;
-- Pre-branch deployments keyed rows by (user, name); widen the key once so
-- sibling branches/worktrees of one repository get their own rows. The
-- table holds one row per project, so the key rebuild is instantaneous.
DO $$ BEGIN
	IF (SELECT count(*) FROM information_schema.key_column_usage WHERE table_schema=current_schema() AND table_name='user_ace_projects' AND constraint_name='user_ace_projects_pkey') = 2 THEN
		ALTER TABLE user_ace_projects DROP CONSTRAINT user_ace_projects_pkey, ADD PRIMARY KEY(user_id,project_name,branch);
	END IF;
END $$;
ALTER TABLE index_jobs DROP CONSTRAINT IF EXISTS index_jobs_repository_id_fkey;
CREATE TABLE IF NOT EXISTS ace_usage (user_id text NOT NULL, day date NOT NULL, endpoint text NOT NULL, calls bigint NOT NULL DEFAULT 0, units bigint NOT NULL DEFAULT 0, PRIMARY KEY(user_id,day,endpoint));
CREATE TABLE IF NOT EXISTS user_quota_usage (user_id text NOT NULL, day date NOT NULL, kind text NOT NULL, used bigint NOT NULL DEFAULT 0, PRIMARY KEY(user_id,day,kind));
CREATE TABLE IF NOT EXISTS announcements (id text PRIMARY KEY, title text NOT NULL, content text NOT NULL, author_id text NOT NULL, author text NOT NULL, created_at timestamptz NOT NULL);
ALTER TABLE announcements ADD COLUMN IF NOT EXISTS updated_at timestamptz;
CREATE INDEX IF NOT EXISTS announcements_created_idx ON announcements(created_at DESC);
CREATE TABLE IF NOT EXISTS announcement_dismissals (user_id text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, announcement_id text NOT NULL, dismissed_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS api_tokens (id text PRIMARY KEY, owner_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, name text NOT NULL, token_prefix text NOT NULL, token_hash text NOT NULL UNIQUE, scopes text[] NOT NULL, project_ids text[] NOT NULL DEFAULT '{}', expires_at timestamptz, last_used_at timestamptz, revoked_at timestamptz, created_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS api_tokens_owner_idx ON api_tokens(owner_id, created_at DESC);
CREATE TABLE IF NOT EXISTS user_passkeys (id text PRIMARY KEY, user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, name text NOT NULL, credential text NOT NULL, created_at timestamptz NOT NULL, last_used_at timestamptz);
CREATE INDEX IF NOT EXISTS user_passkeys_user_idx ON user_passkeys(user_id);
CREATE TABLE IF NOT EXISTS managed_projects (id text PRIMARY KEY, owner_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, name text NOT NULL, branch text NOT NULL DEFAULT 'main', snapshot_id text NOT NULL DEFAULT '', commit_sha text NOT NULL DEFAULT '', published_at timestamptz, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, UNIQUE(owner_id, name, branch));
CREATE INDEX IF NOT EXISTS managed_projects_owner_idx ON managed_projects(owner_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS managed_projects_snapshot_idx ON managed_projects(snapshot_id);
CREATE TABLE IF NOT EXISTS managed_project_git (project_id text PRIMARY KEY REFERENCES managed_projects(id) ON DELETE CASCADE, remote_url text NOT NULL, auth_type text NOT NULL DEFAULT 'none', credential_cipher text NOT NULL DEFAULT '', webhook_secret_cipher text NOT NULL DEFAULT '', sync_interval_min int NOT NULL DEFAULT 0, status text NOT NULL DEFAULT 'idle', last_error text NOT NULL DEFAULT '', last_sync_at timestamptz, next_sync_at timestamptz, sync_requested_at timestamptz, lease_until timestamptz);
ALTER TABLE managed_project_git ADD COLUMN IF NOT EXISTS sync_trigger text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS managed_project_git_due_idx ON managed_project_git(sync_requested_at, next_sync_at);
CREATE TABLE IF NOT EXISTS managed_project_git_runs (id text PRIMARY KEY, project_id text NOT NULL REFERENCES managed_projects(id) ON DELETE CASCADE, trigger text NOT NULL DEFAULT '', status text NOT NULL, branch text NOT NULL DEFAULT '', commit_sha text NOT NULL DEFAULT '', files int NOT NULL DEFAULT 0, uploaded int NOT NULL DEFAULT 0, duration_ms bigint NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '', started_at timestamptz NOT NULL, finished_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS managed_project_git_runs_proj_idx ON managed_project_git_runs(project_id, started_at DESC);
CREATE TABLE IF NOT EXISTS model_calls (id text PRIMARY KEY, operation_id text NOT NULL, attempt int NOT NULL, kind text NOT NULL, purpose text NOT NULL, model text NOT NULL, host text NOT NULL, user_id text NOT NULL, project text NOT NULL, shared_with text NOT NULL, items int NOT NULL, dimensions int NOT NULL, input_tokens int NOT NULL, output_tokens int NOT NULL, duration_ms bigint NOT NULL, status text NOT NULL, http_status int NOT NULL, error text NOT NULL, created_at timestamptz NOT NULL);
ALTER TABLE model_calls ADD COLUMN IF NOT EXISTS reasoning_tokens int NOT NULL DEFAULT 0, ADD COLUMN IF NOT EXISTS cached_tokens int NOT NULL DEFAULT 0, ADD COLUMN IF NOT EXISTS cost double precision;
CREATE INDEX IF NOT EXISTS model_calls_created_idx ON model_calls(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS model_calls_user_idx ON model_calls(user_id, created_at DESC) WHERE user_id <> '';
CREATE INDEX IF NOT EXISTS model_calls_operation_idx ON model_calls(operation_id);
CREATE TABLE IF NOT EXISTS model_call_bodies (call_id text PRIMARY KEY REFERENCES model_calls(id) ON DELETE CASCADE, content text NOT NULL, created_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS model_call_bodies_created_idx ON model_call_bodies(created_at);
CREATE TABLE IF NOT EXISTS teams (id text PRIMARY KEY, org_id text NOT NULL DEFAULT 'org_default', name text NOT NULL, storage_limit_mb int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL);
ALTER TABLE teams ADD COLUMN IF NOT EXISTS share_review boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS team_members (team_id text NOT NULL REFERENCES teams(id) ON DELETE CASCADE, user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, role text NOT NULL, joined_at timestamptz NOT NULL, PRIMARY KEY(team_id,user_id));
CREATE INDEX IF NOT EXISTS team_members_user_idx ON team_members(user_id);
CREATE UNIQUE INDEX IF NOT EXISTS team_members_owner_unique ON team_members(team_id) WHERE role='owner';
CREATE TABLE IF NOT EXISTS team_invites (id text PRIMARY KEY, team_id text NOT NULL REFERENCES teams(id) ON DELETE CASCADE, token_hash text NOT NULL UNIQUE, email text NOT NULL DEFAULT '', role text NOT NULL, created_by text NOT NULL, created_at timestamptz NOT NULL, expires_at timestamptz NOT NULL, used_at timestamptz, used_by text NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS team_invites_team_idx ON team_invites(team_id);
CREATE TABLE IF NOT EXISTS team_repos (id text PRIMARY KEY, team_id text NOT NULL REFERENCES teams(id) ON DELETE CASCADE, name text NOT NULL, created_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS team_repos_team_idx ON team_repos(team_id);
CREATE TABLE IF NOT EXISTS team_repo_keys (team_id text NOT NULL, repo_key text NOT NULL, repo_id text NOT NULL REFERENCES team_repos(id) ON DELETE CASCADE, label text NOT NULL, PRIMARY KEY(team_id,repo_key));
CREATE INDEX IF NOT EXISTS team_repo_keys_key_idx ON team_repo_keys(repo_key);
CREATE INDEX IF NOT EXISTS team_repo_keys_repo_idx ON team_repo_keys(repo_id);
CREATE TABLE IF NOT EXISTS project_usage (owner_id text NOT NULL, project text NOT NULL, day text NOT NULL, calls bigint NOT NULL DEFAULT 0, PRIMARY KEY(owner_id,project,day));
CREATE TABLE IF NOT EXISTS team_usage (team_id text NOT NULL, user_id text NOT NULL, day text NOT NULL, endpoint text NOT NULL, calls bigint NOT NULL DEFAULT 0, PRIMARY KEY(team_id,day,user_id,endpoint));
CREATE TABLE IF NOT EXISTS dev_rules (id text PRIMARY KEY, org_id text NOT NULL DEFAULT 'org_default', scope text NOT NULL, team_id text NOT NULL DEFAULT '', user_id text NOT NULL DEFAULT '', project_key text NOT NULL DEFAULT '', project text NOT NULL DEFAULT '', status text NOT NULL, version int NOT NULL, source_id text NOT NULL DEFAULT '', content text NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, updated_by text NOT NULL, revision int NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS dev_rules_team_idx ON dev_rules(team_id) WHERE team_id <> '';
CREATE INDEX IF NOT EXISTS dev_rules_user_idx ON dev_rules(user_id) WHERE user_id <> '';
CREATE TABLE IF NOT EXISTS dev_rule_versions (rule_id text NOT NULL REFERENCES dev_rules(id) ON DELETE CASCADE, version int NOT NULL, content text NOT NULL, changed_by text NOT NULL, created_at timestamptz NOT NULL, PRIMARY KEY(rule_id,version));
CREATE TABLE IF NOT EXISTS dev_rule_uses (rule_id text NOT NULL REFERENCES dev_rules(id) ON DELETE CASCADE, day text NOT NULL, uses bigint NOT NULL DEFAULT 0, PRIMARY KEY(rule_id,day));
CREATE TABLE IF NOT EXISTS dev_rule_sources (id text PRIMARY KEY, scope text NOT NULL, team_id text NOT NULL DEFAULT '', user_id text NOT NULL DEFAULT '', project_key text NOT NULL DEFAULT '', ref text NOT NULL, path text NOT NULL, hash text NOT NULL, created_by text NOT NULL, updated_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS project_memories (id text PRIMARY KEY, team_id text NOT NULL DEFAULT '', user_id text NOT NULL DEFAULT '', project_key text NOT NULL, project text NOT NULL, branch text NOT NULL DEFAULT '', status text NOT NULL, source text NOT NULL, version int NOT NULL, share_team text NOT NULL DEFAULT '', share_state text NOT NULL DEFAULT '', content text NOT NULL, confirmed_at timestamptz NOT NULL, confirmed_by text NOT NULL, created_by text NOT NULL, created_at timestamptz NOT NULL, updated_by text NOT NULL, updated_at timestamptz NOT NULL, revision int NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS project_memories_team_idx ON project_memories(team_id,project_key) WHERE team_id <> '';
CREATE INDEX IF NOT EXISTS project_memories_user_idx ON project_memories(user_id,project_key) WHERE user_id <> '';
CREATE INDEX IF NOT EXISTS project_memories_share_idx ON project_memories(share_team) WHERE share_team <> '';
CREATE TABLE IF NOT EXISTS project_memory_versions (memory_id text NOT NULL REFERENCES project_memories(id) ON DELETE CASCADE, version int NOT NULL, content text NOT NULL, changed_by text NOT NULL, created_at timestamptz NOT NULL, PRIMARY KEY(memory_id,version));
CREATE TABLE IF NOT EXISTS project_memory_uses (memory_id text NOT NULL REFERENCES project_memories(id) ON DELETE CASCADE, day text NOT NULL, uses bigint NOT NULL DEFAULT 0, PRIMARY KEY(memory_id,day));
CREATE TABLE IF NOT EXISTS project_memory_flags (memory_id text NOT NULL REFERENCES project_memories(id) ON DELETE CASCADE, user_id text NOT NULL, verdict text NOT NULL, note text NOT NULL, created_at timestamptz NOT NULL, PRIMARY KEY(memory_id,user_id));
CREATE TABLE IF NOT EXISTS project_memory_vectors (memory_id text PRIMARY KEY REFERENCES project_memories(id) ON DELETE CASCADE, model text NOT NULL, vec bytea NOT NULL);
CREATE TABLE IF NOT EXISTS memory_reviews (id text PRIMARY KEY, team_id text NOT NULL, user_id text NOT NULL, project_key text NOT NULL, project text NOT NULL, started_by text NOT NULL, source text NOT NULL, status text NOT NULL, model text NOT NULL, error text NOT NULL, total int NOT NULL, done int NOT NULL, failed int NOT NULL, seen text NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS memory_reviews_owner_idx ON memory_reviews(team_id,user_id,created_at DESC);
CREATE INDEX IF NOT EXISTS memory_reviews_starter_idx ON memory_reviews(started_by,created_at);
CREATE UNIQUE INDEX IF NOT EXISTS memory_reviews_running_unique ON memory_reviews(team_id,user_id,project_key) WHERE status='running';
CREATE TABLE IF NOT EXISTS memory_suggestions (id text PRIMARY KEY, review_id text NOT NULL REFERENCES memory_reviews(id) ON DELETE CASCADE, team_id text NOT NULL, user_id text NOT NULL, project_key text NOT NULL, action text NOT NULL, memories text NOT NULL, content text NOT NULL, status text NOT NULL, decided_by text NOT NULL, decided_at timestamptz NOT NULL, created_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS memory_suggestions_owner_idx ON memory_suggestions(team_id,user_id,status);
CREATE INDEX IF NOT EXISTS memory_suggestions_review_idx ON memory_suggestions(review_id);
CREATE TABLE IF NOT EXISTS memory_weekly (team_id text NOT NULL, user_id text NOT NULL, PRIMARY KEY (team_id,user_id));
ALTER TABLE managed_projects ADD COLUMN IF NOT EXISTS team_id text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS managed_projects_team_unique ON managed_projects(team_id,name,branch) WHERE team_id <> '';
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS team_id text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS api_tokens_team_idx ON api_tokens(team_id) WHERE team_id <> '';
ALTER TABLE audit_events ADD COLUMN IF NOT EXISTS team_id text NOT NULL DEFAULT '';
ALTER TABLE user_ace_projects ADD COLUMN IF NOT EXISTS repo_key text NOT NULL DEFAULT '';
`
