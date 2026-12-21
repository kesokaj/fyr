package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/hooks"
	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/trail"
)

// Detached hook index refresh constants (ADR-030).
const (
	EnvNoAutoIndex     = "FYR_NO_AUTO_INDEX"
	IndexLockFile      = "index.lock"
	IndexHookStampFile = "index-hook.stamp"
	IndexHookDebounce  = 30 * time.Second
)

// inserter holds the four insert statements, prepared once per reconcile:
// a full build runs some fifty thousand inserts.
type inserter struct{ chunk, ref, sym, symRef *sql.Stmt }

func (s *store) newInserter() (*inserter, error) {
	var in inserter
	var err error
	if in.chunk, err = s.db.Prepare(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES (?, ?, ?, ?, ?)`); err != nil {
		return nil, err
	}
	if in.ref, err = s.db.Prepare(`INSERT INTO refs(oid, line, target) VALUES (?, ?, ?)`); err != nil {
		in.close()
		return nil, err
	}
	if in.sym, err = s.db.Prepare(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`); err != nil {
		in.close()
		return nil, err
	}
	if in.symRef, err = s.db.Prepare(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`); err != nil {
		in.close()
		return nil, err
	}
	return &in, nil
}

func (in *inserter) close() {
	for _, st := range []*sql.Stmt{in.chunk, in.ref, in.sym, in.symRef} {
		if st != nil {
			st.Close()
		}
	}
}

func (in *inserter) content(e entry, text string) error {
	syms, srefs := extractSymbolsAndRefsForIndex(e.path, text)
	for _, c := range chunkCodeWithSymbols(e.path, text, syms) {
		if _, err := in.chunk.Exec(e.oid, c.Line, c.Heading, c.Body, splitIdentTokens(e.path, c.Heading, c.Body)); err != nil {
			return err
		}
	}
	for _, r := range parseRefs(text) {
		if _, err := in.ref.Exec(e.oid, r.Line, r.Target); err != nil {
			return err
		}
	}
	for _, sy := range syms {
		if _, err := in.sym.Exec(e.oid, sy.Name, sy.Recv, sy.Kind, sy.Pkg, sy.StartLine, sy.EndLine, sy.Sig, sy.Exported, sy.BodyHash); err != nil {
			return err
		}
	}
	for _, sr := range srefs {
		if _, err := in.symRef.Exec(e.oid, sr.FromSym, sr.ToPkg, sr.ToName, sr.Kind, sr.Confidence, sr.Weight, sr.Line); err != nil {
			return err
		}
	}
	return nil
}

// gc drops blobs no project's view references that were last seen more
// than gcAge ago, with everything derived from them (the chunks trigger
// keeps chunks_fts in step), and prunes bounded telemetry and behavioral rows
// according to ADR-005 retention windows.
func (s *store) gc(now int64) error {
	return s.gcCtx(context.Background(), now)
}

func (s *store) gcCtx(ctx context.Context, now int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cut := now - gcAge
	old := `SELECT oid FROM blobs WHERE last_seen < ? AND oid NOT IN (SELECT oid FROM files)`
	for _, t := range []string{"chunks", "refs", "symbols", "sym_refs"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+t+` WHERE oid IN (`+old+`)`, cut); err != nil {
			return err
		}
	}
	telemetryCut := now - gcTelemetryAge
	sentinelCut := now - gcCoActivitySentinelAge
	vetCut := now - gcVetHistoryAge
	sessCut := now - gcSessionMetaAge
	weakCut := now - gcCoActivityWeakAge
	maxCut := now - gcCoActivityMaxAge
	stmts := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM blobs WHERE oid IN (` + old + `)`, []any{cut}},
		{`DELETE FROM read_ledger WHERE updated_at < ?`, []any{telemetryCut}},
		{`DELETE FROM read_ledger WHERE start_line = -2 AND end_line = -2 AND updated_at < ?`, []any{sentinelCut}},
		{`DELETE FROM read_ledger WHERE start_line = -3 AND end_line = -3 AND resolved_path != ? AND updated_at < ?`, []any{hooks.PreInvocationSentinel, sentinelCut}},
		{`DELETE FROM read_ledger_stats WHERE updated_at < ?`, []any{telemetryCut}},
		{`DELETE FROM watchdog_ring WHERE ts < ?`, []any{telemetryCut}},
		{`DELETE FROM vet_history WHERE created_at < ?`, []any{vetCut}},
		{`DELETE FROM session_meta
WHERE MAX(COALESCE(updated_at, 0), COALESCE(planned_compact_at, 0)) < ?
  AND NOT EXISTS (SELECT 1 FROM read_ledger r WHERE r.conversation_id = session_meta.conversation_id)
  AND NOT EXISTS (SELECT 1 FROM vet_history v WHERE v.conversation_id = session_meta.conversation_id)
  AND NOT EXISTS (SELECT 1 FROM watchdog_ring w WHERE w.conversation_id = session_meta.conversation_id)`, []any{sessCut}},
		{`DELETE FROM co_activity WHERE (updated_at < ? AND count <= 2) OR updated_at < ?`, []any{weakCut, maxCut}},
		{`DELETE FROM co_activity
WHERE file_a = '.agents/scratch' OR file_a GLOB '.agents/scratch/*'
   OR file_b = '.agents/scratch' OR file_b GLOB '.agents/scratch/*'
   OR file_a = '.git' OR file_a GLOB '.git/*'
   OR file_b = '.git' OR file_b GLOB '.git/*'
   OR INSTR('/' || file_a || '/', '/node_modules/') > 0
   OR INSTR('/' || file_b || '/', '/node_modules/') > 0`, nil},
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx, st.q, st.args...); err != nil {
			return err
		}
	}
	return nil
}

func boolInt(b bool) int { return sqliteutil.BoolInt(b) }

func (s *store) indexOneBlob(fsRoot *os.Root, e entry, blobs map[string]bool, now int64, blobStmt **sql.Stmt, in **inserter) error {
	if *blobStmt == nil {
		stmt, err := s.db.Prepare(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		*blobStmt = stmt
	}
	text, ok := readIndexable(fsRoot, filepath.FromSlash(e.path))
	lineCount := 0
	if ok {
		lineCount = len(splitLines(text))
	}
	if _, err := (*blobStmt).Exec(e.oid, now, boolInt(!ok), lineCount); err != nil {
		return err
	}
	blobs[e.oid] = !ok
	if !ok {
		return nil
	}
	if *in == nil {
		created, err := s.newInserter()
		if err != nil {
			return err
		}
		*in = created
	}
	return (*in).content(e, text)
}

func deleteStaleFiles(ctx context.Context, del *sql.Stmt, project string, files map[string]string, w map[string]entry) (int, error) {
	n := 0
	for p, oid := range files {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if e, ok := w[p]; !ok || e.oid != oid {
			if _, err := del.Exec(project, p); err != nil {
				return 0, err
			}
			n++
		}
	}
	return n, nil
}

func upsertWantedFiles(ctx context.Context, stmts fileWriteStmts, project string, files map[string]string, w map[string]entry) (int, error) {
	n := 0
	for p, e := range w {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		old, existed := files[p]
		if existed && old == e.oid {
			if _, err := stmts.upd.Exec(e.state, project, p, e.state); err != nil {
				return 0, err
			}
			continue
		}
		if !existed {
			n++
		}
		if _, err := stmts.ins.Exec(project, p, e.oid, e.state); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// IndexHookDisabled reports whether detached/auto index refreshes are disabled
// by FYR_NO_AUTO_INDEX=1 or global/project no-hooks markers.
func IndexHookDisabled(home, dir string) bool {
	if os.Getenv(EnvNoAutoIndex) == "1" {
		return true
	}
	if hooks.HooksDisabledGlobal(home) {
		return true
	}
	return strings.TrimSpace(dir) != "" && hooks.HooksDisabled(dir)
}

// IndexLockPath returns <root>/.agents/scratch/index.lock.
func IndexLockPath(root string) string {
	return filepath.Join(root, ".agents", "scratch", IndexLockFile)
}

// IndexHookStampPath returns <root>/.agents/scratch/index-hook.stamp.
func IndexHookStampPath(root string) string {
	return filepath.Join(root, ".agents", "scratch", IndexHookStampFile)
}

// IndexHookDebounced reports whether root's index-hook.stamp is within the 30s
// debounce window or unreadable/non-regular (fail-closed against symlink races).
func IndexHookDebounced(root string, now time.Time) bool {
	if err := checkScratchNoSymlinks(root); err != nil {
		return true
	}
	stampPath := IndexHookStampPath(root)
	f, err := trail.OpenRegular(stampPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return true
	}
	ts, ok := parseIndexHookStamp(strings.TrimSpace(string(raw)))
	if !ok {
		fi, serr := f.Stat()
		if serr != nil {
			return true
		}
		ts = fi.ModTime()
	}
	return now.Sub(ts) < IndexHookDebounce
}

func parseIndexHookStamp(text string) (time.Time, bool) {
	if text == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, text); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

// StampIndexHook writes the UTC RFC3339Nano timestamp atomically to
// <root>/.agents/scratch/index-hook.stamp without following symlinks.
func StampIndexHook(root string, now time.Time) error {
	if err := checkScratchNoSymlinks(root); err != nil {
		return err
	}
	return hooks.WriteScratchStampAtomic(IndexHookStampPath(root), []byte(now.UTC().Format(time.RFC3339Nano)+"\n"))
}

// IndexLockHeld probes <root>/.agents/scratch/index.lock without blocking or
// following symlinks using a shared flock so concurrent read-only probes never
// contend with each other. Missing lock returns false; held or refused returns true.
func IndexLockHeld(root string) bool {
	if err := checkScratchNoSymlinks(root); err != nil {
		return true
	}
	f, err := os.OpenFile(IndexLockPath(root), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// AcquireIndexLock acquires a non-blocking exclusive flock on
// <root>/.agents/scratch/index.lock using O_NOFOLLOW|O_NONBLOCK and verifies
// regular-file identity via os.SameFile before and after locking.
func AcquireIndexLock(root string) (unlock func(), held bool, err error) {
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, false, err
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return nil, false, err
	}
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, false, err
	}
	lockPath := IndexLockPath(root)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, false, err
	}
	fi, err := verifyIndexLockRegular(f, lockPath)
	if err != nil {
		_ = f.Close()
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, true, nil
		}
		return nil, false, err
	}
	if _, err := verifyIndexLockSameFile(fi, lockPath); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, false, nil
}

func verifyIndexLockRegular(f *os.File, lockPath string) (os.FileInfo, error) {
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("search: %s is not a regular file", lockPath)
	}
	return verifyIndexLockSameFile(fi, lockPath)
}

func verifyIndexLockSameFile(fi os.FileInfo, lockPath string) (os.FileInfo, error) {
	lfi, err := os.Lstat(lockPath)
	if err != nil || !lfi.Mode().IsRegular() || !os.SameFile(fi, lfi) {
		return nil, fmt.Errorf("search: %s changed or is not a regular file", lockPath)
	}
	return lfi, nil
}

// ShouldSpawnIndexFromHook performs a fast, read-only (< 1 ms) pre-check before
// spawning a detached `fyr index --from-hook` child from a lifecycle hook.
func ShouldSpawnIndexFromHook(home, dir string, now time.Time) bool {
	if IndexHookDisabled(home, dir) {
		return false
	}
	gitRoot, _, ok := guard.FindGitRootFast(dir)
	if !ok || guardProject(gitRoot) != nil {
		return false
	}
	return !IndexHookDebounced(gitRoot, now) && !IndexLockHeld(gitRoot)
}

// IndexFromHook executes a fail-open, flock-locked, 30s-debounced incremental
// index refresh for a single checkout (ADR-030). Returns ran=true when Index ran.
func IndexFromHook(o Options, out io.Writer) (bool, error) {
	nowFn := o.nowFunc
	if nowFn == nil {
		nowFn = nowFunc
	}
	if IndexHookDisabled(o.Home, o.Dir) {
		return false, nil
	}
	gitRoot, _, ok := guard.FindGitRootFast(o.Dir)
	if !ok || guardProject(gitRoot) != nil {
		return false, nil
	}
	unlock, held, err := AcquireIndexLock(gitRoot)
	if err != nil || held {
		return false, nil
	}
	defer unlock()
	now := nowFn()
	if IndexHookDebounced(gitRoot, now) {
		return false, nil
	}
	if err := StampIndexHook(gitRoot, now); err != nil {
		return false, err
	}
	o.Dir, o.Global, o.Rebuild = gitRoot, false, false
	if err := Index(o, out); err != nil {
		return false, err
	}
	return true, nil
}

// RefreshIndexCleanTree performs a fail-open incremental index refresh after
// fyr verify or fyr close, skipping dirty trees, kill switches, and held locks.
func RefreshIndexCleanTree(dir, home string) {
	if IndexHookDisabled(home, dir) {
		return
	}
	gitRoot, _, ok := guard.FindGitRootFast(dir)
	if !ok || guardProject(gitRoot) != nil {
		return
	}
	dirty, err := trail.Dirty(gitRoot)
	if err != nil || dirty {
		return
	}
	unlock, held, err := AcquireIndexLock(gitRoot)
	if err != nil || held {
		return
	}
	defer unlock()
	_ = Index(Options{Dir: gitRoot, Home: home}, io.Discard)
}

// RefreshRegisteredProjects incrementally refreshes registered projects (and
// extraRepo if non-empty) during hourly fyr auto finishSweep without mutating
// auto state or fighting active hook locks.
func RefreshRegisteredProjects(ctx context.Context, home, extraRepo string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if os.Getenv(EnvNoAutoIndex) == "1" || hooks.HooksDisabledGlobal(home) {
		return nil
	}
	projects, err := ListProjects(home)
	if err != nil {
		return err
	}
	roots := dedupeIndexRoots(filepath.Join(home, harness.StateDir), projects, extraRepo)
	var errs []error
	for _, root := range roots {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if err := refreshOneAutoProject(ctx, home, root); err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

func dedupeIndexRoots(stateDir string, projects []Project, extraRepo string) []string {
	var out []string
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" || p == GlobalWorkspace {
			return
		}
		for _, prev := range out {
			if trail.SameDir(prev, p) {
				return
			}
		}
		out = append(out, p)
	}
	for _, p := range projects {
		if trail.Registered(stateDir, p.Root) {
			add(p.Root)
		}
	}
	if extra := strings.TrimSpace(extraRepo); extra != "" && (trail.Registered(stateDir, extra) || hasRegularProjectDB(extra)) {
		add(extra)
	}
	return out
}

func hasRegularProjectDB(root string) bool {
	if checkScratchNoSymlinks(root) != nil {
		return false
	}
	fi, err := os.Lstat(projectDB(root))
	return err == nil && fi.Mode().IsRegular()
}

func refreshOneAutoProject(ctx context.Context, home, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if IndexHookDisabled(home, root) {
		return nil
	}
	gitRoot, _, ok := guard.FindGitRootFast(root)
	if !ok || guardProject(gitRoot) != nil {
		return nil
	}
	unlock, held, err := AcquireIndexLock(gitRoot)
	if err != nil || held {
		return nil
	}
	defer unlock()
	return indexProjectCtx(ctx, Options{Dir: gitRoot, Home: home}, io.Discard)
}

func indexProjectCtx(ctx context.Context, o Options, out io.Writer) error {
	if err := validate(&o, "index"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := checkoutRoot(o.Dir)
	if err != nil {
		return errNotCheckout
	}
	if err := guardProject(root); err != nil {
		return err
	}
	st, err := openStore(projectDB(root), out)
	if err != nil {
		return err
	}
	defer st.close()
	view, leftOut, err := gitView(root)
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := st.applyCtx(ctx, source{project: root, dir: root, view: view}); err != nil {
		return err
	}
	if len(leftOut) == 0 && ctx.Err() == nil {
		st.saveGitWarmSig(root)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return registerConsented(o, root, out)
}
