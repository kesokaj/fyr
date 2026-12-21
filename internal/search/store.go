// Package search keeps the derived SQLite indexes behind `fyr search`
// and `fyr index`: one per git checkout at .agents/scratch/search.db and
// the global search index at ~/.config/fyr/search.db. Both are caches of
// files git or ~/.config/fyr/ already holds (R4, ADR-045): every query
// first reconciles the index against git, so an answer never comes from
// another branch or a stale tree, and deleting a database loses nothing.
//
// SQLite driver access is centralized in internal/sqliteutil; the installer in
// internal/harness never imports it.
package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

// schemaVersion is stored in meta; a database with any older value (< 9) is
// rebuilt, while v9..v16 migrate in place to preserve behavioral history (ADR-528, ADR-530, ADR-539, ADR-540, ADR-544, ADR-005, ADR-030).
const schemaVersion = "17"

// busyTimeoutMS is how long a writer waits for another process's write lock
// before the command refuses. A variable so tests can shorten it.
var busyTimeoutMS = 10000

// hookMaxBusyTimeoutMS caps hook-context SQLite busy_timeout waits (<= 40 ms)
// so hooks degrade fail-open under write lock contention instead of timing out (ADR-030).
const hookMaxBusyTimeoutMS = 30

// nowFunc is the clock, replaceable in tests (garbage collection by age).
var nowFunc = time.Now

var errBusy = errors.New("search: index busy (another fyr is indexing); retry, or use grep")

const schemaSQL = `
CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE projects(root TEXT PRIMARY KEY, name TEXT, last_seen INTEGER);
CREATE TABLE files(project TEXT, path TEXT, oid TEXT, state TEXT, PRIMARY KEY(project, path));
CREATE INDEX files_oid ON files(oid);
CREATE TABLE blobs(oid TEXT PRIMARY KEY, last_seen INTEGER, skipped INTEGER, line_count INT DEFAULT 0);
CREATE TABLE chunks(id INTEGER PRIMARY KEY, oid TEXT, line INTEGER, heading TEXT, body TEXT, tokens TEXT);
CREATE INDEX chunks_oid ON chunks(oid);
CREATE VIRTUAL TABLE chunks_fts USING fts5(heading, body, tokens, content='chunks', content_rowid='id', ` + "token" +
	`ize='porter unicode61');
CREATE TRIGGER chunks_ai AFTER INSERT ON chunks BEGIN
  INSERT INTO chunks_fts(rowid, heading, body, tokens) VALUES (new.id, new.heading, new.body, new.tokens);
END;
CREATE TRIGGER chunks_ad AFTER DELETE ON chunks BEGIN
  INSERT INTO chunks_fts(chunks_fts, rowid, heading, body, tokens) VALUES ('delete', old.id, old.heading, old.body, old.tokens);
END;
CREATE TABLE refs(oid TEXT, line INTEGER, target TEXT);
CREATE INDEX refs_target ON refs(target);
CREATE INDEX IF NOT EXISTS refs_oid ON refs(oid);
CREATE TABLE symbols(oid TEXT, name TEXT, recv TEXT, kind TEXT, pkg TEXT, start_line INT, end_line INT, sig TEXT, exported INT, body_hash TEXT);
CREATE INDEX symbols_oid ON symbols(oid);
CREATE INDEX symbols_name ON symbols(name);
CREATE INDEX symbols_pkg_name ON symbols(pkg, name);
CREATE TABLE sym_refs(oid TEXT, from_sym TEXT, to_pkg TEXT, to_name TEXT, kind TEXT, confidence TEXT, weight REAL, line INT);
CREATE INDEX sym_refs_oid ON sym_refs(oid);
CREATE INDEX sym_refs_to_name ON sym_refs(to_name);
CREATE INDEX sym_refs_from_sym ON sym_refs(from_sym);
CREATE TABLE read_ledger(conversation_id TEXT, generation_id INT, resolved_path TEXT, start_line INT, end_line INT, sha256 TEXT, turn_num INT, hit_count INT, updated_at INT, PRIMARY KEY(conversation_id, generation_id, resolved_path, start_line, end_line));
CREATE TABLE read_ledger_stats(conversation_id TEXT, turn_num INT, saved_count INT, updated_at INT, PRIMARY KEY(conversation_id, turn_num));
CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, last_transcript_bytes INT, turn_count INT, est_tokens INT, agent_role TEXT DEFAULT '', agent_name TEXT DEFAULT '', tool_calls INT DEFAULT 0, last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0, last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0, updated_at INT DEFAULT 0);
CREATE TABLE co_activity(file_a TEXT, file_b TEXT, kind TEXT, count INT, updated_at INT, PRIMARY KEY(file_a, file_b, kind));
CREATE TABLE vet_history(conversation_id TEXT, turn_num INT, intent TEXT, gate TEXT, score INT, raw_prompt TEXT, improved_prompt TEXT, present_anchors TEXT, missing_anchors TEXT, suggested_skills TEXT, pivot_files TEXT, subtask_count INT DEFAULT 0, directive TEXT DEFAULT '', duration_ms INT DEFAULT 0, timed_out INT DEFAULT 0, injected_bytes INT DEFAULT 0, created_at INT, PRIMARY KEY(conversation_id, turn_num));
CREATE TABLE watchdog_ring(conversation_id TEXT, seq INTEGER PRIMARY KEY AUTOINCREMENT, tool_call_id TEXT DEFAULT '', tool TEXT, arg_hash TEXT, is_error INT DEFAULT 0, ts INT, target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0);
CREATE INDEX watchdog_ring_conv_seq ON watchdog_ring(conversation_id, seq);
CREATE TABLE git_cochange_files(project TEXT NOT NULL, file TEXT NOT NULL, commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file));
CREATE TABLE git_cochange(project TEXT NOT NULL, file_a TEXT NOT NULL, file_b TEXT NOT NULL, co_commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file_a, file_b));
CREATE INDEX git_cochange_a ON git_cochange(project, file_a);
CREATE INDEX git_cochange_b ON git_cochange(project, file_b);
CREATE TABLE git_cochange_state(project TEXT PRIMARY KEY, last_sha TEXT NOT NULL, updated_at INT NOT NULL);
`

// store is one open index database.
type store struct {
	db             *sql.DB
	path           string
	hookBounded    bool
	ftsTurnCacheMu sync.Mutex
	ftsTurnCache   map[string][]ftsChunkHit
}

func dsn(path string) string { return sqliteutil.DSNWithBusyTimeout(path, busyTimeoutMS) }

func openSearchDSN(path string) string {
	return openSearchDSNCtx(context.Background(), path)
}

func openSearchDSNCtx(ctx context.Context, path string) string {
	return openSearchDSNWithBusyMS(path, sqliteBusySliceMS(ctx))
}

func openSearchDSNWithBusyMS(path string, busyMS int) string {
	base := sqliteutil.DSNWithBusyTimeout(path, busyMS)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 {
		return base
	}
	prefix, query, ok := strings.Cut(base, "?")
	if !ok {
		return base
	}
	return prefix + "?_pragma=auto_vacuum(INCREMENTAL)&" + query
}

func effectiveBusyTimeoutMS(ctx context.Context) int {
	ms := busyTimeoutMS
	if ctx == nil {
		return ms
	}
	if dl, ok := ctx.Deadline(); ok {
		rem := int(time.Until(dl).Milliseconds())
		if rem < 1 {
			rem = 1
		}
		if ms < 0 || rem < ms {
			ms = rem
		}
	}
	return ms
}

func sqliteBusySliceMS(ctx context.Context) int {
	ms := effectiveBusyTimeoutMS(ctx)
	if ctx != nil && ctx.Done() != nil && (ms < 0 || ms > hookMaxBusyTimeoutMS) {
		return hookMaxBusyTimeoutMS
	}
	return ms
}

// openStoreBoundedCtx opens search.db for hook-context callers with SQLite
// busy_timeout capped at hookMaxBusyTimeoutMS (<= 40 ms) and zero 10s retry
// loop, without artificially truncating cold DDL creation under -race (ADR-030).
func openStoreBoundedCtx(ctx context.Context, path string) (*store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	busyMS := min(hookMaxBusyTimeoutMS, sqliteBusySliceMS(ctx))
	if busyMS < 1 {
		busyMS = hookMaxBusyTimeoutMS
	}
	s, err := tryOpenSearchWithBusyMS(ctx, path, busyMS)
	if err == nil {
		s.hookBounded = true
		return s, nil
	}
	var stale staleSchemaError
	if !isUnreadable(err) && !errors.As(err, &stale) {
		if isBusy(err) {
			return nil, errBusy
		}
		return nil, fmt.Errorf("search: %s: %w", path, err)
	}
	if err := removeDB(path); err != nil {
		return nil, fmt.Errorf("search: removing the unreadable index %s: %w", path, err)
	}
	s, err = tryOpenSearchWithBusyMS(ctx, path, busyMS)
	if err != nil {
		if isBusy(err) {
			return nil, errBusy
		}
		return nil, fmt.Errorf("search: %s: %w", path, err)
	}
	s.hookBounded = true
	return s, nil
}

// IsBusy reports whether err is SQLite's busy or locked answer.
func IsBusy(err error) bool { return sqliteutil.IsBusy(err) }

func isBusy(err error) bool { return sqliteutil.IsBusy(err) }

func isUnreadable(err error) bool { return sqliteutil.IsUnreadable(err) }

// removeDB deletes the database at path and its two companion files, and
// nothing else: the three names are this package's own.
func removeDB(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// openStore opens or creates the index at path. An unreadable file or an
// older schema is deleted and rebuilt with a note on out: it is a cache.
func openStore(path string, out io.Writer) (*store, error) {
	s, err := tryOpenWaiting(path)
	if err == nil {
		return s, nil
	}
	var stale staleSchemaError
	if !isUnreadable(err) && !errors.As(err, &stale) {
		if isBusy(err) {
			return nil, errBusy
		}
		return nil, fmt.Errorf("search: %s: %w", path, err)
	}
	if err := removeDB(path); err != nil {
		return nil, fmt.Errorf("search: removing the unreadable index %s: %w", path, err)
	}
	fmt.Fprintln(out, printable(fmt.Sprintf("note: index at %s was unreadable (or an older schema); rebuilt", path)))
	s, err = tryOpenWaiting(path)
	if err != nil {
		if isBusy(err) {
			return nil, errBusy
		}
		return nil, fmt.Errorf("search: %s: %w", path, err)
	}
	return s, nil
}

// prepareFiles refuses a database file, or one of its two companions, that
// is anything but a regular file — SQLite writes through a symlink — and
// keeps all three private: the index holds the text of every file it read,
// whatever that file's own mode (security review of aae16af..f41e5c0). A new
// database is created 0600 here, and SQLite gives its companions the
// database's mode.
func prepareFiles(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Lstat(p)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return err
		case !fi.Mode().IsRegular():
			return fmt.Errorf("%s is not a regular file; refusing to open or write through it", filepath.Base(p))
		case fi.Mode().Perm()&0o077 != 0:
			if err := os.Chmod(p, 0o600); err != nil {
				return err
			}
		}
	}
	// O_EXCL creates a missing file 0600 without following a link. A file
	// that appears between the check above and this call is opened as it
	// is: closing that window would take a lock the rest of the index does
	// not hold, and whoever can race here already writes to the directory.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	switch {
	case err == nil:
		return f.Close()
	case errors.Is(err, os.ErrExist):
		return nil
	}
	return err
}

type staleSchemaError struct{ found string }

func (e staleSchemaError) Error() string { return "schema " + e.found }

// openStoreNoRebuildCtx opens an existing search.db at path without deleting
// or rebuilding foreign or unreadable databases.
func openStoreNoRebuildCtx(ctx context.Context, path string) (*store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s, err := tryOpenWaitingCtx(ctx, path)
	if err == nil {
		return s, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if isBusy(err) {
		return nil, errBusy
	}
	return nil, fmt.Errorf("search: %s: %w", path, err)
}

func openDBWithRetryCtx(ctx context.Context, openFn func() (*sql.DB, error)) (*sql.DB, error) {
	var opened *sql.DB
	err := retryBusyUntilCtx(ctx, 50*time.Millisecond, func() (bool, error) {
		db, err := openFn()
		if err == nil {
			opened = db
			return false, nil
		}
		if db != nil {
			_ = db.Close()
		}
		return isBusy(err), err
	})
	if err != nil {
		return nil, err
	}
	return opened, nil
}

func retryBusyUntilCtx(ctx context.Context, step time.Duration, fn func() (retry bool, err error)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := time.Duration(effectiveBusyTimeoutMS(ctx)) * time.Millisecond
	if timeout <= 0 {
		timeout = sqliteutil.OpenWait
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		retry, err := fn()
		if !retry {
			return err
		}
		if !time.Now().Before(deadline) {
			return err
		}
		wait := min(step, time.Until(deadline))
		if err := sleepSearchCtx(ctx, wait); err != nil {
			return err
		}
	}
}

func sleepSearchCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// tryOpenWaiting is tryOpen, retried while it fails busy, for as long as the
// busy timeout. Two processes opening a new index at once race to switch it
// to WAL, and SQLite answers that race with SQLITE_BUSY without waiting on
// the busy timeout (BUG-187; the brain store's openStore retries the same way).
func tryOpenWaiting(path string) (*store, error) {
	return tryOpenWaitingCtx(context.Background(), path)
}

func tryOpenWaitingCtx(ctx context.Context, path string) (*store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	db, err := openDBWithRetryCtx(ctx, func() (*sql.DB, error) {
		s, err := tryOpenSearchCtx(ctx, path)
		if err != nil {
			return nil, err
		}
		return s.db, nil
	})
	if err != nil {
		return nil, err
	}
	return &store{db: db, path: path}, nil
}

func tryOpen(path string) (*store, error) {
	return tryOpenSearchCtx(context.Background(), path)
}

func tryOpenSearchCtx(ctx context.Context, path string) (*store, error) {
	return tryOpenSearchWithBusyMS(ctx, path, sqliteBusySliceMS(ctx))
}

func tryOpenSearchWithBusyMS(ctx context.Context, path string, busyMS int) (*store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 0700: ~/.config/fyr holds the brain store's global feedback (ConfigDir).
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := prepareFiles(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", openSearchDSNWithBusyMS(path, busyMS))
	if err != nil {
		return nil, err
	}
	// One connection: BEGIN IMMEDIATE and COMMIT must reach the same one,
	// and a command is single-threaded anyway.
	db.SetMaxOpenConns(1)
	s := &store{db: db, path: path}
	if err := s.ensureSchemaCtx(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *store) ensureSchema() error {
	return s.ensureSchemaCtx(context.Background())
}

func (s *store) ensureSchemaCtx(ctx context.Context) error {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema'`).Scan(&v)
	switch {
	case err == nil && v == schemaVersion:
		return s.ensureRefsOIDIndexCtx(ctx)
	case err == nil && (v == "9" || v == "10" || v == "11" || v == "12" || v == "13" || v == "14" || v == "15" || v == "16"):
		return s.migrateFromSchemaCtx(ctx, v)
	case err == nil:
		return staleSchemaError{v}
	case errors.Is(err, sql.ErrNoRows):
		return staleSchemaError{"none"}
	case !strings.Contains(strings.ToLower(err.Error()), "no such table"):
		return err
	}
	return s.initEmptySchemaCtx(ctx)
}

func (s *store) initEmptySchema() error {
	return s.initEmptySchemaCtx(context.Background())
}

func (s *store) initEmptySchemaCtx(ctx context.Context) error {
	var n int
	if qerr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&n); qerr != nil {
		return qerr
	}
	if n != 0 {
		return staleSchemaError{"unknown"}
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil {
		s.db.Exec(`ROLLBACK`)
		return err
	}
	if n != 0 {
		if _, err := s.db.Exec(`ROLLBACK`); err != nil {
			return err
		}
		return s.ensureSchemaCtx(ctx)
	}
	if _, err := s.db.ExecContext(ctx, schemaSQL); err != nil {
		s.db.Exec(`ROLLBACK`)
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('schema', ?)`, schemaVersion); err != nil {
		s.db.Exec(`ROLLBACK`)
		return err
	}
	_, err := s.db.ExecContext(ctx, `COMMIT`)
	return err
}

func (s *store) ensureRefsOIDIndex() error {
	return s.ensureRefsOIDIndexCtx(context.Background())
}

func (s *store) ensureRefsOIDIndexCtx(ctx context.Context) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'refs_oid'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS refs_oid ON refs(oid)`)
	return err
}

func (s *store) withImmediateTx(fn func() error) error {
	return s.withImmediateTxCtx(context.Background(), fn)
}

func (s *store) withImmediateTxCtx(ctx context.Context, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.beginImmediateRetryCtx(ctx); err != nil {
		return err
	}
	if err := fn(); err != nil {
		_, _ = s.db.Exec(`ROLLBACK`)
		return err
	}
	if _, err := s.db.ExecContext(ctx, `COMMIT`); err != nil {
		_, _ = s.db.Exec(`ROLLBACK`)
		return err
	}
	s.clearFTSTurnCache()
	return nil
}

func (s *store) beginImmediateRetryCtx(ctx context.Context) error {
	if s.hookBounded {
		_, err := s.db.ExecContext(ctx, `BEGIN IMMEDIATE`)
		return err
	}
	return retryBusyUntilCtx(ctx, 25*time.Millisecond, func() (bool, error) {
		_, err := s.db.ExecContext(ctx, `BEGIN IMMEDIATE`)
		return isBusy(err), err
	})
}

func (s *store) close() error {
	s.clearFTSTurnCache()
	return s.db.Close()
}

// size is the database plus its WAL, in bytes.
func (s *store) size() int64 {
	var n int64
	for _, p := range []string{s.path, s.path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			n += fi.Size()
		}
	}
	return n
}
