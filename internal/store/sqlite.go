package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"
)

const (
	sqliteScheme = "sqlite:"
	// SQLiteTFCacheMB is the default BM25 cache budget next to this backend;
	// both defaults target single-user hosts with about 1 GB of memory.
	SQLiteTFCacheMB   = 48
	sqliteBlobCacheMB = 64
	// sqliteSchemaVersion is stored in PRAGMA user_version. Bump it together
	// with a migration step in migrate.
	sqliteSchemaVersion = 1
	sqliteReadConns     = 4
)

// SQLite is the single-process, single-file backend for personal and small
// team deployments. It mirrors Postgres semantics (the shared contract tests
// run against both) with these structural differences:
//
//   - one write connection serializes all writers in Go, a small pool of
//     read-only connections serves reads from WAL snapshots; write
//     transactions must stay short, since searches write too;
//   - timestamps are integer microseconds, string lists are JSON text;
//   - vectors are float32-LE blobs scored in Go over the candidate set the
//     caller chose — there is no vector index, exactly as in Postgres;
//   - snapshot membership is stored as integer pairs, because every
//     edit-then-search mints a full manifest;
//   - chunk_postings does not exist: nothing writes postings any more.
type SQLite struct {
	textCipher
	sharedSQL
	encryptModelKeys bool // see settingsecret.go

	w, r  *sql.DB
	cache *blobCache

	statsMu      sync.Mutex
	statsPending map[statsKey]struct{}
	statsRunning bool

	stopCtx    context.Context
	stopCancel context.CancelFunc
	bgWG       sync.WaitGroup
}

var (
	_ Store              = (*SQLite)(nil)
	_ CoarseVectorScorer = (*SQLite)(nil)
	_ OrphanCollector    = (*SQLite)(nil)
)

// sqlitePath resolves sqlite:///abs/file.db, sqlite://rel/file.db and
// sqlite:rel/file.db to an absolute path.
func sqlitePath(databaseURL string) (string, error) {
	path := strings.TrimPrefix(strings.TrimPrefix(databaseURL, sqliteScheme), "//")
	if path == "" || strings.HasPrefix(path, ":memory:") || strings.ContainsRune(path, '?') {
		return "", fmt.Errorf("invalid SQLite URL %q: expected sqlite:///path/to/bce.db", databaseURL)
	}
	return filepath.Abs(path)
}

// NewSQLite opens (creating if needed) the database file. Only one process may
// use a file at a time: caches and the write queue are in-process.
func NewSQLite(ctx context.Context, databaseURL, encryptionSecret string, blobCacheMB int) (*SQLite, error) {
	sealer, err := newTextCipher(encryptionSecret, "SQLite")
	if err != nil {
		return nil, err
	}
	path, err := sqlitePath(databaseURL)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// Create the file ourselves so password hashes are never world-readable;
	// SQLite gives the -wal and -shm files the same mode.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database (is the directory writable by this user?): %w", err)
	}
	_ = f.Close()

	base := "file:" + (&url.URL{Path: path}).EscapedPath() + "?_foreign_keys=1&_busy_timeout=10000&_cache_size=-8000&_synchronous=NORMAL"
	w, err := sql.Open("sqlite3", base+"&_auto_vacuum=incremental&_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if blobCacheMB <= 0 {
		blobCacheMB = sqliteBlobCacheMB
	}
	s := &SQLite{textCipher: sealer, w: w, cache: newBlobCache(blobCacheMB), statsPending: map[statsKey]struct{}{}}
	s.sharedSQL = sharedSQL{cipher: sealer, conn: func() sqlConn { return liteConn{s.r} }, tx: func(ctx context.Context, fn func(sqlConn) error) error {
		return s.write(ctx, func(tx *sql.Tx) error { return fn(liteConn{tx}) })
	}}
	if err := s.migrate(ctx); err != nil {
		_ = w.Close()
		return nil, err
	}
	if s.r, err = sql.Open("sqlite3", base+"&_query_only=1"); err != nil {
		_ = w.Close()
		return nil, err
	}
	s.r.SetMaxOpenConns(sqliteReadConns)
	s.r.SetMaxIdleConns(sqliteReadConns)
	s.stopCtx, s.stopCancel = context.WithCancel(context.Background())
	return s, nil
}

func (s *SQLite) Close() error {
	s.stopCancel()
	s.bgWG.Wait()
	return errors.Join(s.r.Close(), s.w.Close())
}

func (s *SQLite) migrate(ctx context.Context) error {
	// Bound the WAL file after a burst (it is otherwise only reused, never
	// shrunk). Connection-scoped: the write connection never expires.
	if _, err := s.w.ExecContext(ctx, `PRAGMA journal_size_limit=67108864`); err != nil {
		return err
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var version, tables int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table'`).Scan(&tables); err != nil {
		return err
	}
	switch {
	case version == sqliteSchemaVersion:
		if err := sqliteAdd(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	case version > sqliteSchemaVersion:
		return fmt.Errorf("SQLite database has schema version %d, this release supports up to %d: upgrade BCE or restore a backup", version, sqliteSchemaVersion)
	case tables > 0:
		return errors.New("SQLite file is not a BCE database")
	}
	if _, err := tx.ExecContext(ctx, sqliteSchema); err != nil {
		return err
	}
	if err := sqliteAdd(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version=%d`, sqliteSchemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// sqliteAdd applies sqliteAdditions and the nullable or defaulted columns added
// since version 1. Older releases name their columns, so they ignore the new
// ones.
func sqliteAdd(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, sqliteAdditions); err != nil {
		return err
	}
	for _, add := range []struct{ table, column, ddl string }{
		{"announcements", "updated_at", `ALTER TABLE announcements ADD COLUMN updated_at INTEGER`},
		{"users", "oauth_id", `ALTER TABLE users ADD COLUMN oauth_id TEXT NOT NULL DEFAULT ''`},
		{"users", "memory_off", `ALTER TABLE users ADD COLUMN memory_off INTEGER NOT NULL DEFAULT 0`},
		{"users", "seen_version", `ALTER TABLE users ADD COLUMN seen_version TEXT NOT NULL DEFAULT ''`},
		{"users", "email_unverified", `ALTER TABLE users ADD COLUMN email_unverified INTEGER NOT NULL DEFAULT 0`},
		{"model_calls", "reasoning_tokens", `ALTER TABLE model_calls ADD COLUMN reasoning_tokens INTEGER NOT NULL DEFAULT 0`},
		{"model_calls", "cached_tokens", `ALTER TABLE model_calls ADD COLUMN cached_tokens INTEGER NOT NULL DEFAULT 0`},
		{"model_calls", "cost", `ALTER TABLE model_calls ADD COLUMN cost REAL`},
		{"teams", "share_review", `ALTER TABLE teams ADD COLUMN share_review INTEGER NOT NULL DEFAULT 0`},
		{"user_ace_projects", "protected", `ALTER TABLE user_ace_projects ADD COLUMN protected INTEGER NOT NULL DEFAULT 0`},
		{"user_ace_projects", "repo_key", `ALTER TABLE user_ace_projects ADD COLUMN repo_key TEXT NOT NULL DEFAULT ''`},
		{"managed_projects", "team_id", `ALTER TABLE managed_projects ADD COLUMN team_id TEXT NOT NULL DEFAULT ''`},
		{"api_tokens", "team_id", `ALTER TABLE api_tokens ADD COLUMN team_id TEXT NOT NULL DEFAULT ''`},
		{"dev_rules", "revision", `ALTER TABLE dev_rules ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
		{"project_memories", "revision", `ALTER TABLE project_memories ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
		{"audit_events", "team_id", `ALTER TABLE audit_events ADD COLUMN team_id TEXT NOT NULL DEFAULT ''`},
	} {
		var present int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?1) WHERE name=?2`, add.table, add.column).Scan(&present); err != nil {
			return err
		}
		if present > 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, add.ddl); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS users_oauth_id_unique ON users(oauth_id) WHERE oauth_id <> '';
		CREATE UNIQUE INDEX IF NOT EXISTS managed_projects_team_unique ON managed_projects(team_id,name,branch) WHERE team_id <> '';
		CREATE INDEX IF NOT EXISTS api_tokens_team_idx ON api_tokens(team_id) WHERE team_id <> '';
		CREATE INDEX IF NOT EXISTS audit_team_idx ON audit_events(team_id, created_at DESC) WHERE team_id <> ''`)
	return err
}

// ---- driver adaptation ----

// sqliteConn is satisfied by *sql.DB and *sql.Tx.
type sqliteConn interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type scanner interface{ Scan(...any) error }

// sqliteRow converts integer timestamps on scan, so the row readers shared
// with Postgres (scanUser, scanRepo, scanJob, ...) work unchanged.
type sqliteRow struct{ row scanner }

func (r sqliteRow) Scan(dest ...any) error {
	wrapped := make([]any, len(dest))
	for i, d := range dest {
		switch v := d.(type) {
		case *time.Time:
			wrapped[i] = sqliteTime{required: v}
		case *sql.NullTime:
			wrapped[i] = sqliteTime{nullable: v}
		default:
			wrapped[i] = d
		}
	}
	return r.row.Scan(wrapped...)
}

type sqliteTime struct {
	required *time.Time
	nullable *sql.NullTime
}

func (t sqliteTime) Scan(src any) error {
	if src == nil && t.nullable != nil {
		*t.nullable = sql.NullTime{}
		return nil
	}
	us, ok := src.(int64)
	if !ok {
		return fmt.Errorf("unexpected timestamp value %T", src)
	}
	if t.nullable != nil {
		*t.nullable = sql.NullTime{Time: time.UnixMicro(us), Valid: true}
	} else {
		*t.required = time.UnixMicro(us)
	}
	return nil
}

func sqliteArgs(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case time.Time:
			out[i] = v.UnixMicro()
		case *time.Time:
			if v != nil {
				out[i] = v.UnixMicro()
			}
		case []string:
			out[i] = jsonList(v)
		default:
			out[i] = a
		}
	}
	return out
}

func jsonList(v []string) string {
	if v == nil {
		return "[]"
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func sqliteExec(ctx context.Context, c sqliteConn, query string, args ...any) (int64, error) {
	res, err := c.ExecContext(ctx, query, sqliteArgs(args)...)
	if err != nil {
		var se sqlite3.Error
		if errors.As(err, &se) && (se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
			return 0, fmt.Errorf("%w: %w", ErrConflict, err)
		}
		return 0, err
	}
	return res.RowsAffected()
}

func sqliteQueryRow(ctx context.Context, c sqliteConn, query string, args ...any) sqliteRow {
	return sqliteRow{c.QueryRowContext(ctx, query, sqliteArgs(args)...)}
}

func sqliteQuery(ctx context.Context, c sqliteConn, query string, args []any, scan func(scanner) error) error {
	rows, err := c.QueryContext(ctx, query, sqliteArgs(args)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(sqliteRow{rows}); err != nil {
			return err
		}
	}
	return rows.Err()
}

func sqliteList[T any](ctx context.Context, c sqliteConn, query string, args []any, scan func(scanner) (T, error)) ([]T, error) {
	out := []T{}
	err := sqliteQuery(ctx, c, query, args, func(row scanner) error {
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

func scanText(row scanner) (string, error) {
	var v string
	err := row.Scan(&v)
	return v, err
}

// mustAffect turns a zero-row write into ErrNotFound.
func mustAffect(n int64, err error) error {
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// write runs fn in one write transaction.
func (s *SQLite) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// reclaim returns freed pages to the filesystem in small steps, so online
// writers get the connection back between them.
func (s *SQLite) reclaim(ctx context.Context) error {
	const pagesPerStep = 1000
	for {
		var free int
		if err := s.r.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil || free == 0 {
			return err
		}
		// The pragma frees one page per returned row, so it has to be drained.
		rows, err := s.w.QueryContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pagesPerStep))
		if err != nil {
			return err
		}
		for rows.Next() {
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		if free <= pagesPerStep {
			return nil
		}
		if err := sleepCtx(ctx, sqliteBatchPause); err != nil {
			return err
		}
	}
}

func (s *SQLite) reclaimQuietly(ctx context.Context) {
	if err := s.reclaim(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("sqlite: reclaiming free pages failed", "error", err)
	}
}

// sqliteAdditions are small tables added after version 1 shipped. They run on
// every start without a version bump, because older releases refuse a newer
// version but ignore an extra table, so a rollback keeps working.
const sqliteAdditions = `
CREATE TABLE IF NOT EXISTS config_revisions (id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT NOT NULL, data TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS user_passkeys (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, credential TEXT NOT NULL, created_at INTEGER NOT NULL, last_used_at INTEGER);
CREATE INDEX IF NOT EXISTS user_passkeys_user_idx ON user_passkeys(user_id);
CREATE TABLE IF NOT EXISTS model_calls (id TEXT PRIMARY KEY, operation_id TEXT NOT NULL, attempt INTEGER NOT NULL, kind TEXT NOT NULL, purpose TEXT NOT NULL, model TEXT NOT NULL, host TEXT NOT NULL, user_id TEXT NOT NULL, project TEXT NOT NULL, shared_with TEXT NOT NULL, items INTEGER NOT NULL, dimensions INTEGER NOT NULL, input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL, duration_ms INTEGER NOT NULL, status TEXT NOT NULL, http_status INTEGER NOT NULL, error TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS model_calls_created_idx ON model_calls(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS model_calls_user_idx ON model_calls(user_id, created_at DESC) WHERE user_id <> '';
CREATE INDEX IF NOT EXISTS model_calls_operation_idx ON model_calls(operation_id);
CREATE TABLE IF NOT EXISTS model_call_bodies (call_id TEXT PRIMARY KEY REFERENCES model_calls(id) ON DELETE CASCADE, created_at INTEGER NOT NULL, content BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS model_call_bodies_created_idx ON model_call_bodies(created_at);
CREATE TABLE IF NOT EXISTS teams (id TEXT PRIMARY KEY, org_id TEXT NOT NULL DEFAULT 'org_default', name TEXT NOT NULL, storage_limit_mb INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS team_members (team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, role TEXT NOT NULL, joined_at INTEGER NOT NULL, PRIMARY KEY(team_id,user_id));
CREATE INDEX IF NOT EXISTS team_members_user_idx ON team_members(user_id);
CREATE UNIQUE INDEX IF NOT EXISTS team_members_owner_unique ON team_members(team_id) WHERE role='owner';
CREATE TABLE IF NOT EXISTS team_invites (id TEXT PRIMARY KEY, team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE, token_hash TEXT NOT NULL UNIQUE, email TEXT NOT NULL DEFAULT '', role TEXT NOT NULL, created_by TEXT NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, used_at INTEGER, used_by TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS team_invites_team_idx ON team_invites(team_id);
CREATE TABLE IF NOT EXISTS team_repos (id TEXT PRIMARY KEY, team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE, name TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS team_repos_team_idx ON team_repos(team_id);
CREATE TABLE IF NOT EXISTS team_repo_keys (team_id TEXT NOT NULL, repo_key TEXT NOT NULL, repo_id TEXT NOT NULL REFERENCES team_repos(id) ON DELETE CASCADE, label TEXT NOT NULL, PRIMARY KEY(team_id,repo_key));
CREATE INDEX IF NOT EXISTS team_repo_keys_key_idx ON team_repo_keys(repo_key);
CREATE INDEX IF NOT EXISTS team_repo_keys_repo_idx ON team_repo_keys(repo_id);
CREATE TABLE IF NOT EXISTS project_usage (owner_id TEXT NOT NULL, project TEXT NOT NULL, day TEXT NOT NULL, calls INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(owner_id,project,day));
CREATE TABLE IF NOT EXISTS team_usage (team_id TEXT NOT NULL, user_id TEXT NOT NULL, day TEXT NOT NULL, endpoint TEXT NOT NULL, calls INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(team_id,day,user_id,endpoint));
CREATE TABLE IF NOT EXISTS dev_rules (id TEXT PRIMARY KEY, org_id TEXT NOT NULL DEFAULT 'org_default', scope TEXT NOT NULL, team_id TEXT NOT NULL DEFAULT '', user_id TEXT NOT NULL DEFAULT '', project_key TEXT NOT NULL DEFAULT '', project TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, version INTEGER NOT NULL, source_id TEXT NOT NULL DEFAULT '', content TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, updated_by TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS dev_rules_team_idx ON dev_rules(team_id) WHERE team_id <> '';
CREATE INDEX IF NOT EXISTS dev_rules_user_idx ON dev_rules(user_id) WHERE user_id <> '';
CREATE TABLE IF NOT EXISTS dev_rule_versions (rule_id TEXT NOT NULL REFERENCES dev_rules(id) ON DELETE CASCADE, version INTEGER NOT NULL, content TEXT NOT NULL, changed_by TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(rule_id,version));
CREATE TABLE IF NOT EXISTS dev_rule_uses (rule_id TEXT NOT NULL REFERENCES dev_rules(id) ON DELETE CASCADE, day TEXT NOT NULL, uses INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(rule_id,day));
CREATE TABLE IF NOT EXISTS dev_rule_sources (id TEXT PRIMARY KEY, scope TEXT NOT NULL, team_id TEXT NOT NULL DEFAULT '', user_id TEXT NOT NULL DEFAULT '', project_key TEXT NOT NULL DEFAULT '', ref TEXT NOT NULL, path TEXT NOT NULL, hash TEXT NOT NULL, created_by TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS project_memories (id TEXT PRIMARY KEY, team_id TEXT NOT NULL DEFAULT '', user_id TEXT NOT NULL DEFAULT '', project_key TEXT NOT NULL, project TEXT NOT NULL, branch TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, source TEXT NOT NULL, version INTEGER NOT NULL, share_team TEXT NOT NULL DEFAULT '', share_state TEXT NOT NULL DEFAULT '', content TEXT NOT NULL, confirmed_at INTEGER NOT NULL, confirmed_by TEXT NOT NULL, created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_by TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS project_memories_team_idx ON project_memories(team_id,project_key) WHERE team_id <> '';
CREATE INDEX IF NOT EXISTS project_memories_user_idx ON project_memories(user_id,project_key) WHERE user_id <> '';
CREATE INDEX IF NOT EXISTS project_memories_share_idx ON project_memories(share_team) WHERE share_team <> '';
CREATE TABLE IF NOT EXISTS project_memory_versions (memory_id TEXT NOT NULL REFERENCES project_memories(id) ON DELETE CASCADE, version INTEGER NOT NULL, content TEXT NOT NULL, changed_by TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(memory_id,version));
CREATE TABLE IF NOT EXISTS project_memory_uses (memory_id TEXT NOT NULL REFERENCES project_memories(id) ON DELETE CASCADE, day TEXT NOT NULL, uses INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(memory_id,day));
CREATE TABLE IF NOT EXISTS project_memory_flags (memory_id TEXT NOT NULL REFERENCES project_memories(id) ON DELETE CASCADE, user_id TEXT NOT NULL, verdict TEXT NOT NULL, note TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(memory_id,user_id));
CREATE TABLE IF NOT EXISTS project_memory_vectors (memory_id TEXT PRIMARY KEY REFERENCES project_memories(id) ON DELETE CASCADE, model TEXT NOT NULL, vec BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS memory_reviews (id TEXT PRIMARY KEY, team_id TEXT NOT NULL, user_id TEXT NOT NULL, project_key TEXT NOT NULL, project TEXT NOT NULL, started_by TEXT NOT NULL, source TEXT NOT NULL, status TEXT NOT NULL, model TEXT NOT NULL, error TEXT NOT NULL, total INTEGER NOT NULL, done INTEGER NOT NULL, failed INTEGER NOT NULL, seen TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS memory_reviews_owner_idx ON memory_reviews(team_id,user_id,created_at DESC);
CREATE INDEX IF NOT EXISTS memory_reviews_starter_idx ON memory_reviews(started_by,created_at);
CREATE UNIQUE INDEX IF NOT EXISTS memory_reviews_running_unique ON memory_reviews(team_id,user_id,project_key) WHERE status='running';
CREATE TABLE IF NOT EXISTS memory_suggestions (id TEXT PRIMARY KEY, review_id TEXT NOT NULL REFERENCES memory_reviews(id) ON DELETE CASCADE, team_id TEXT NOT NULL, user_id TEXT NOT NULL, project_key TEXT NOT NULL, action TEXT NOT NULL, memories TEXT NOT NULL, content TEXT NOT NULL, status TEXT NOT NULL, decided_by TEXT NOT NULL, decided_at INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS memory_suggestions_owner_idx ON memory_suggestions(team_id,user_id,status);
CREATE INDEX IF NOT EXISTS memory_suggestions_review_idx ON memory_suggestions(review_id);
CREATE TABLE IF NOT EXISTS memory_weekly (team_id TEXT NOT NULL, user_id TEXT NOT NULL, PRIMARY KEY (team_id,user_id));
`

// sqliteSchema keeps Postgres' table and column names. In blobs and the vector
// tables the large column comes last on purpose: SQLite can then read the
// others without walking the row's overflow pages.
const sqliteSchema = `
CREATE TABLE users (id TEXT PRIMARY KEY, username TEXT UNIQUE NOT NULL, role TEXT NOT NULL, disabled INTEGER NOT NULL, password_hash TEXT NOT NULL, ace_token_hash TEXT NOT NULL DEFAULT '', ace_token_cipher TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', avatar_url TEXT NOT NULL DEFAULT '', linuxdo_id INTEGER NOT NULL DEFAULT 0, linuxdo_username TEXT NOT NULL DEFAULT '', trust_level INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, last_active_at INTEGER NOT NULL, max_output_tokens INTEGER NOT NULL DEFAULT 0, auto_purge_days INTEGER NOT NULL DEFAULT 60, quota_storage_mb INTEGER NOT NULL DEFAULT 0, quota_daily_retrieval INTEGER NOT NULL DEFAULT 0, quota_daily_enhance INTEGER NOT NULL DEFAULT 0, quota_daily_upload INTEGER NOT NULL DEFAULT 0, rpm_retrieval INTEGER NOT NULL DEFAULT 0, rpm_upload INTEGER NOT NULL DEFAULT 0, rpm_enhance INTEGER NOT NULL DEFAULT 0);
CREATE UNIQUE INDEX users_email_unique ON users(email) WHERE email <> '';
CREATE UNIQUE INDEX users_linuxdo_id_unique ON users(linuxdo_id) WHERE linuxdo_id <> 0;
CREATE UNIQUE INDEX users_ace_token_idx ON users(ace_token_hash) WHERE ace_token_hash <> '';
CREATE TABLE sessions (token_hash TEXT PRIMARY KEY, csrf_token TEXT NOT NULL, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires_at INTEGER NOT NULL);
CREATE INDEX sessions_user_idx ON sessions(user_id);
CREATE TABLE repositories (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES users(id), name TEXT NOT NULL, root_path TEXT NOT NULL, branch TEXT NOT NULL, base_snapshot TEXT NOT NULL, snapshot_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, file_count INTEGER NOT NULL, chunk_count INTEGER NOT NULL, storage_bytes INTEGER NOT NULL, current_revision INTEGER NOT NULL, indexed_revision INTEGER NOT NULL, index_lag_ms INTEGER NOT NULL, search_p95_ms REAL NOT NULL, embedding_model TEXT NOT NULL, last_synced_at INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, paused INTEGER NOT NULL DEFAULT 0);
CREATE INDEX repositories_owner_idx ON repositories(owner_id);
CREATE TABLE blobs (name TEXT PRIMARY KEY, path TEXT NOT NULL, size INTEGER NOT NULL, created_at INTEGER NOT NULL, content BLOB NOT NULL);
CREATE TABLE repository_files (repository_id TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE, blob_name TEXT NOT NULL REFERENCES blobs(name), path TEXT NOT NULL, content_hash TEXT NOT NULL, line_count INTEGER NOT NULL, language TEXT NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY(repository_id,path));
CREATE INDEX repository_files_blob_idx ON repository_files(blob_name);
CREATE TABLE index_jobs (id TEXT PRIMARY KEY, repository_id TEXT NOT NULL, repository_name TEXT NOT NULL, owner_id TEXT NOT NULL REFERENCES users(id), revision INTEGER NOT NULL, status TEXT NOT NULL, priority TEXT NOT NULL, stage TEXT NOT NULL, files_added INTEGER NOT NULL, files_updated INTEGER NOT NULL, files_deleted INTEGER NOT NULL, duration_ms INTEGER NOT NULL, queue_ms INTEGER NOT NULL, parse_ms INTEGER NOT NULL, embedding_ms INTEGER NOT NULL, write_ms INTEGER NOT NULL, error TEXT NOT NULL, created_at INTEGER NOT NULL, started_at INTEGER, completed_at INTEGER);
CREATE INDEX index_jobs_owner_idx ON index_jobs(owner_id,created_at DESC);
CREATE INDEX index_jobs_status_idx ON index_jobs(status);
CREATE TABLE metrics (id INTEGER PRIMARY KEY, scope TEXT NOT NULL, repository_id TEXT REFERENCES repositories(id) ON DELETE CASCADE, user_id TEXT, name TEXT NOT NULL, value REAL NOT NULL, recorded_at INTEGER NOT NULL);
CREATE INDEX metrics_lookup_idx ON metrics(repository_id,name,recorded_at DESC) WHERE repository_id IS NOT NULL;
CREATE INDEX metrics_name_time_idx ON metrics(name,recorded_at DESC);
CREATE INDEX metrics_user_name_time_idx ON metrics(user_id,name,recorded_at DESC) WHERE user_id IS NOT NULL;
CREATE INDEX metrics_recorded_at_idx ON metrics(recorded_at);
CREATE TABLE audit_events (id TEXT PRIMARY KEY, actor_id TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, target_type TEXT NOT NULL, target_id TEXT NOT NULL, result TEXT NOT NULL, metadata TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL);
CREATE INDEX audit_created_idx ON audit_events(created_at DESC);
CREATE TABLE system_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE chunks (id TEXT PRIMARY KEY, blob_name TEXT NOT NULL REFERENCES blobs(name) ON DELETE CASCADE, seq INTEGER NOT NULL, symbol TEXT NOT NULL DEFAULT '', symbol_kind TEXT NOT NULL DEFAULT '', start_line INTEGER NOT NULL, end_line INTEGER NOT NULL, language TEXT NOT NULL DEFAULT '', token_count INTEGER NOT NULL DEFAULT 0, summary TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL DEFAULT '');
CREATE INDEX chunks_blob_idx ON chunks(blob_name,seq,content_hash);
CREATE INDEX chunks_content_hash_idx ON chunks(content_hash) WHERE content_hash <> '';
CREATE TABLE chunk_vectors (id INTEGER PRIMARY KEY, chunk_id TEXT NOT NULL REFERENCES chunks(id) ON DELETE CASCADE, model_id TEXT NOT NULL, dims INTEGER NOT NULL, sketch BLOB NOT NULL, vec BLOB NOT NULL, UNIQUE(chunk_id,model_id));
CREATE TABLE hash_vectors (id INTEGER PRIMARY KEY, content_hash TEXT NOT NULL, model_id TEXT NOT NULL, dims INTEGER NOT NULL, sketch BLOB NOT NULL, vec BLOB NOT NULL, UNIQUE(content_hash,model_id));
CREATE TABLE snapshots (rid INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, repository_id TEXT NOT NULL DEFAULT '', parent_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
-- Names are interned independently of blobs: a snapshot may list a blob whose
-- content was never uploaded or has been reclaimed.
CREATE TABLE blob_names (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
CREATE TABLE snapshot_blobs (snapshot_rid INTEGER NOT NULL REFERENCES snapshots(rid) ON DELETE CASCADE, blob_id INTEGER NOT NULL REFERENCES blob_names(id), PRIMARY KEY(snapshot_rid,blob_id)) WITHOUT ROWID;
CREATE INDEX snapshot_blobs_blob_idx ON snapshot_blobs(blob_id);
CREATE TABLE snapshot_stats (snapshot_id TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE, model_id TEXT NOT NULL, files INTEGER NOT NULL, bytes INTEGER NOT NULL, chunks INTEGER NOT NULL, embedded INTEGER NOT NULL, complete INTEGER NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY(snapshot_id,model_id));
CREATE TABLE eval_cases (id TEXT PRIMARY KEY, repository_id TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE, query TEXT NOT NULL, expected_paths TEXT NOT NULL DEFAULT '[]', expected_symbols TEXT NOT NULL DEFAULT '[]', expected_keywords TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL);
CREATE INDEX eval_cases_repo_idx ON eval_cases(repository_id,created_at);
CREATE TABLE user_checkpoints (user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, snapshot_id TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX user_checkpoints_snapshot_idx ON user_checkpoints(snapshot_id);
CREATE TABLE user_ace_projects (user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, project_name TEXT NOT NULL, branch TEXT NOT NULL DEFAULT '', worktree INTEGER NOT NULL DEFAULT 0, snapshot_id TEXT NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY(user_id,project_name,branch));
CREATE INDEX user_ace_projects_snapshot_idx ON user_ace_projects(snapshot_id);
CREATE TABLE ace_usage (user_id TEXT NOT NULL, day TEXT NOT NULL, endpoint TEXT NOT NULL, calls INTEGER NOT NULL DEFAULT 0, units INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id,day,endpoint));
CREATE TABLE user_quota_usage (user_id TEXT NOT NULL, day TEXT NOT NULL, kind TEXT NOT NULL, used INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id,day,kind));
CREATE TABLE announcements (id TEXT PRIMARY KEY, title TEXT NOT NULL, content TEXT NOT NULL, author_id TEXT NOT NULL, author TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX announcements_created_idx ON announcements(created_at DESC);
CREATE TABLE announcement_dismissals (user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, announcement_id TEXT NOT NULL, dismissed_at INTEGER NOT NULL);
CREATE TABLE api_tokens (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, token_prefix TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, scopes TEXT NOT NULL, project_ids TEXT NOT NULL DEFAULT '[]', expires_at INTEGER, last_used_at INTEGER, revoked_at INTEGER, created_at INTEGER NOT NULL);
CREATE INDEX api_tokens_owner_idx ON api_tokens(owner_id,created_at DESC);
CREATE TABLE managed_projects (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, branch TEXT NOT NULL DEFAULT 'main', snapshot_id TEXT NOT NULL DEFAULT '', commit_sha TEXT NOT NULL DEFAULT '', published_at INTEGER, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, UNIQUE(owner_id,name,branch));
CREATE INDEX managed_projects_snapshot_idx ON managed_projects(snapshot_id);
CREATE TABLE managed_project_git (project_id TEXT PRIMARY KEY REFERENCES managed_projects(id) ON DELETE CASCADE, remote_url TEXT NOT NULL, auth_type TEXT NOT NULL DEFAULT 'none', credential_cipher TEXT NOT NULL DEFAULT '', webhook_secret_cipher TEXT NOT NULL DEFAULT '', sync_interval_min INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'idle', last_error TEXT NOT NULL DEFAULT '', last_sync_at INTEGER, next_sync_at INTEGER, sync_requested_at INTEGER, sync_trigger TEXT NOT NULL DEFAULT '', lease_until INTEGER);
CREATE TABLE managed_project_git_runs (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES managed_projects(id) ON DELETE CASCADE, trigger TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, branch TEXT NOT NULL DEFAULT '', commit_sha TEXT NOT NULL DEFAULT '', files INTEGER NOT NULL DEFAULT 0, uploaded INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '', started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL);
CREATE INDEX managed_project_git_runs_proj_idx ON managed_project_git_runs(project_id,started_at DESC);
`
