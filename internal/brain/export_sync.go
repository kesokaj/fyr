package brain

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

func setExportSHA(c *sql.Conn, scope, sha string) error {
	repoID := ""
	if scope != "" {
		repoID = ResolveRepoID(scope)
	}
	_, err := c.ExecContext(context.Background(), `INSERT INTO meta(scope, repo_id, export_sha) VALUES (?, ?, ?)
		ON CONFLICT(scope) DO UPDATE SET repo_id = excluded.repo_id, export_sha = excluded.export_sha`, scope, repoID, sha)
	return err
}

func scopeAndTop(root string) (scope, top string) {
	if s, t, err := trail.Roots(root); err == nil {
		return s, t
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = filepath.Clean(root)
	}
	return abs, abs
}

func hasScopeRecordsDB(db *sql.DB, scope string) (bool, error) {
	var one int
	err := db.QueryRow(`SELECT 1 FROM records WHERE scope = ? AND kind NOT IN `+unexportedSQL+` LIMIT 1`, scope).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func hasScopeDBRecords(home, scope string) (bool, error) {
	if home == "" || scope == "" {
		return false, nil
	}
	st, ver, err := openStoreReadOnly(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer st.close()
	if ver < 1 {
		return false, nil
	}
	return hasScopeRecordsDB(st.db, scope)
}

// HasRecords reports whether root has project trail records: either a regular
// .agents/trail.jsonl under a real .agents directory or exported-kind rows for
// root's scope in brain.db under home. It never creates brain.db.
func HasRecords(home, root string) (bool, error) {
	scope, top := scopeAndTop(root)
	if err := guardExportPath(top); err != nil {
		return false, nil
	}
	if fi, err := os.Lstat(trailPath(top)); err == nil {
		return fi.Mode().IsRegular(), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return hasScopeDBRecords(home, scope)
}

// ReadScope returns the exported-kind records for root's scope from brain.db
// under home when present, falling back to ReadTrail(top) when brain.db has
// none for the scope. It runs guardExportPath(top) first and never creates
// brain.db.
func ReadScope(home, root string) ([]Record, bool, error) {
	scope, top := scopeAndTop(root)
	if err := guardExportPath(top); err != nil {
		return nil, false, err
	}
	if home != "" {
		recs, ok, err := readScopeDB(home, scope)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return recs, true, nil
		}
	}
	return ReadTrail(top)
}

func readScopeDB(home, scope string) ([]Record, bool, error) {
	st, ver, err := openStoreReadOnly(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer st.close()
	if ver < 1 {
		return nil, false, nil
	}
	cols := selectRecordCols(ver)
	rows, err := st.db.Query(`SELECT `+cols+` FROM records WHERE scope = ? AND kind NOT IN `+unexportedSQL, scope)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	recs, err := scanRecordsRows(rows)
	if err != nil {
		return nil, false, err
	}
	if len(recs) == 0 {
		return nil, false, nil
	}
	sort.Slice(recs, func(i, j int) bool { return idLess(recs[i].ID, recs[j].ID) })
	return recs, true, nil
}

// LastUpdated returns the newest updated timestamp of root's records in
// brain.db under home, or the mtime of <top>/.agents/trail.jsonl when brain.db
// holds no records for the scope. It never creates brain.db.
func LastUpdated(home, root string) (time.Time, bool, error) {
	scope, top := scopeAndTop(root)
	if err := guardExportPath(top); err != nil {
		return time.Time{}, false, err
	}
	if home != "" {
		if t, ok, err := lastUpdatedDB(home, scope); err != nil || ok {
			return t, ok, err
		}
	}
	fi, err := os.Stat(trailPath(top))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, err
	}
	return fi.ModTime(), true, nil
}

func lastUpdatedDB(home, scope string) (time.Time, bool, error) {
	st, ver, err := openStoreReadOnly(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, err
	}
	defer st.close()
	if ver < 1 {
		return time.Time{}, false, nil
	}
	var latest sql.NullString
	err = st.db.QueryRow(`SELECT max(updated) FROM records WHERE scope = ?`, scope).Scan(&latest)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, err
	}
	if !latest.Valid || latest.String == "" {
		return time.Time{}, false, nil
	}
	t, err := time.Parse(time.RFC3339, latest.String)
	if err != nil {
		return time.Time{}, false, err
	}
	return t, true, nil
}

// Export writes the checkout's exported-kind records from brain.db to
// <top>/.agents/trail.jsonl on demand (ADR-091) and returns the number of
// records written. When o.Repo is set, it reads o.Repo's scope from o.Home's
// brain.db read-only and writes <top>/.agents/trail.jsonl in o.Dir.
func Export(o Options) (int, error) {
	if o.Global {
		return 0, usage("fyr record export takes no --global; only a project has .agents/trail.jsonl")
	}
	if o.Repo != "" {
		return exportFromScope(o)
	}
	s, err := openSession(o)
	if err != nil {
		return 0, err
	}
	defer s.close()
	var count int
	err = s.st.tx(func(c *sql.Conn) error {
		n, err := s.exportConn(c)
		count = n
		return err
	})
	return count, err
}

func exportFromScope(o Options) (int, error) {
	scope, _, err := resolveProject(o.Repo)
	if err != nil {
		return 0, err
	}
	_, top, err := resolveProject(o.Dir)
	if err != nil {
		return 0, err
	}
	if err := guardExportPath(top); err != nil {
		return 0, err
	}
	recs, _, err := ReadScope(o.Home, scope)
	if err != nil {
		return 0, err
	}
	data, err := encodeTrail(recs)
	if err != nil {
		return 0, err
	}
	if err := harness.WriteAtomic(trailPath(top), data, 0o644); err != nil {
		return 0, err
	}
	return len(recs), nil
}

func (s *session) exportConn(c *sql.Conn) (int, error) {
	rows, err := c.QueryContext(context.Background(), `SELECT id, kind, status, date, title, updated, body
		FROM records WHERE scope = ? AND kind NOT IN `+unexportedSQL, s.scope)
	if err != nil {
		return 0, err
	}
	var recs []Record
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.ID, &r.Kind, &r.Status, &r.Date, &r.Title, &r.Updated, &r.Body); err != nil {
			rows.Close()
			return 0, err
		}
		recs = append(recs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	data, err := encodeTrail(recs)
	if err != nil {
		return 0, err
	}
	current, ok, err := hashTrail(s.top)
	if err != nil {
		return 0, err
	}
	if !ok || current != sum(data) {
		if err := guardExportPath(s.top); err != nil {
			return 0, err
		}
		// 0644: a portable snapshot file written on demand.
		if err := harness.WriteAtomic(trailPath(s.top), data, 0o644); err != nil {
			return 0, err
		}
	}
	if err := setExportSHA(c, s.scope, sum(data)); err != nil {
		return 0, err
	}
	return len(recs), nil
}

// Sync loads <top>/.agents/trail.jsonl into brain.db and its FTS5 index on
// demand (ADR-091), replacing the scope's exported rows inside one write
// transaction while preserving memory rows, and returns the loaded records.
func Sync(o Options) ([]Record, error) {
	if o.Global {
		return nil, usage("fyr record sync takes no --global; only a project has .agents/trail.jsonl")
	}
	scope, top, err := resolveProject(o.Dir)
	if err != nil {
		return nil, err
	}
	if err := guardExportPath(top); err != nil {
		return nil, err
	}
	f, ok, err := openTrail(top)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, refuse("no .agents/trail.jsonl in %s: run `fyr record export` on the source machine first", top)
	}
	defer f.Close()
	h := sha256.New()
	recs, err := readRecords(io.TeeReader(&capped{r: f, left: maxTrail}, h))
	if err != nil {
		return nil, err
	}
	sha := hex.EncodeToString(h.Sum(nil))
	st, err := openStore(o.Home)
	if err != nil {
		return nil, err
	}
	defer st.close()
	repoID := ResolveRepoID(scope)
	if err := st.tx(func(c *sql.Conn) error {
		return syncScopeTx(c, scope, repoID, sha, recs)
	}); err != nil {
		return nil, err
	}
	return recs, nil
}

func syncScopeTx(c *sql.Conn, scope, repoID, sha string, recs []Record) error {
	ctx := context.Background()
	if _, err := c.ExecContext(ctx, `DELETE FROM records WHERE scope = ? AND kind NOT IN `+unexportedSQL, scope); err != nil {
		return err
	}
	for _, r := range recs {
		if _, err := c.ExecContext(ctx, `INSERT INTO records(scope, repo_id, id, kind, status, date, title, body, project, updated)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?)`, scope, repoID, r.ID, r.Kind, r.Status, r.Date, r.Title, r.Body, r.Updated); err != nil {
			return err
		}
	}
	return setExportSHA(c, scope, sha)
}

// TodoSyncResult reports the outcome of syncing open proposals and an optional
// activity log entry into a repository's DREAM.md, TODO.md, and brain.db.
type TodoSyncResult struct {
	Root          string `json:"root"`
	DreamChanged  bool   `json:"dreamChanged"`
	TodoChanged   bool   `json:"todoChanged"`
	LogChanged    bool   `json:"logChanged"`
	ProposalCount int    `json:"proposalCount"`
	Skipped       string `json:"skipped,omitempty"`
}

// OpenRepoProposals returns queued global proposals relevant to root from
// brain.db read-only without creating brain.db.
func OpenRepoProposals(home, root string) ([]Record, error) {
	if strings.TrimSpace(home) == "" {
		return nil, nil
	}
	scope, top := scopeAndTop(root)
	st, ver, err := openStoreReadOnly(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer st.close()
	if ver < 1 {
		return nil, nil
	}
	q := `SELECT ` + selectRecordCols(ver) + ` FROM records WHERE scope = '' AND kind = 'proposal' AND status = 'queued' ORDER BY date DESC, updated DESC, id DESC`
	rows, err := st.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all, err := scanRecordsRows(rows)
	if err != nil {
		return nil, err
	}
	return syncTodoFilterProposals(all, scope, top), nil
}

// DisplayedRepoProposals returns up to trail.MaxTodoProposals open repo
// proposals in the display order rendered into DREAM.md.
func DisplayedRepoProposals(home, root string) ([]Record, error) {
	recs, err := OpenRepoProposals(home, root)
	if err != nil || len(recs) == 0 {
		return nil, err
	}
	scope, _ := scopeAndTop(root)
	entries := syncTodoMapEntries(recs, scope, ResolveRepoID(scope), home)
	shown, _ := trail.SortAndCapTodoProposalEntries(entries, trail.MaxTodoProposals)
	type propKey struct{ date, id, summary string }
	byKey := make(map[propKey][]int, len(recs))
	for i := range recs {
		k := propKey{entries[i].Date, entries[i].ID, entries[i].Summary}
		byKey[k] = append(byKey[k], i)
	}
	out := make([]Record, 0, len(shown))
	for _, e := range shown {
		k := propKey{e.Date, e.ID, e.Summary}
		if q := byKey[k]; len(q) > 0 {
			out = append(out, recs[q[0]])
			byKey[k] = q[1:]
		}
	}
	return out, nil
}

// PreflightSyncRepoTodoAndLog validates DREAM.md and TODO.md writability
// before persisting a handoff record in dir.
func PreflightSyncRepoTodoAndLog(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return refuse("project directory is required")
	}
	top, skipped, err := syncTodoResolveTop(dir)
	if err != nil || skipped != "" {
		return err
	}
	if err := trail.ValidateTodoAndDreamFiles(top); err != nil {
		return syncTodoRefuseWrap(err)
	}
	return nil
}

// SyncRepoTodoAndLog projects open repository proposals into DREAM.md, strips
// any legacy fenced block from TODO.md, and optionally appends logEntry to
// brain.db activity_log.
func SyncRepoTodoAndLog(o Options, logEntry *trail.LogEntry) (TodoSyncResult, error) {
	if o.Global {
		return TodoSyncResult{}, usage("fyr record sync-todo takes no --global")
	}
	if strings.TrimSpace(o.Dir) == "" {
		return TodoSyncResult{}, refuse("project directory is required")
	}
	top, skipped, err := syncTodoResolveTop(o.Dir)
	if err != nil {
		return TodoSyncResult{}, err
	}
	if skipped != "" {
		return TodoSyncResult{Root: top, Skipped: skipped}, nil
	}
	if logEntry != nil {
		if err := trail.ValidateTodoAndDreamFiles(top); err != nil {
			return TodoSyncResult{}, syncTodoRefuseWrap(err)
		}
		if _, err := normalizeActivityEntry(o.now(), *logEntry); err != nil {
			return TodoSyncResult{}, err
		}
	}
	recs, err := OpenRepoProposals(o.Home, top)
	if err != nil {
		return TodoSyncResult{}, err
	}
	scope, _ := scopeAndTop(top)
	repoID := ResolveRepoID(scope)
	entries := syncTodoMapEntries(recs, scope, repoID, o.Home)
	dreamChanged, todoChanged, err := trail.ReplaceDreamProposalsBlock(top, entries)
	if err != nil {
		return TodoSyncResult{}, syncTodoRefuseWrap(err)
	}
	var logChanged bool
	if logEntry != nil {
		if logChanged, err = AppendActivityLog(Options{Home: o.Home, Dir: top, Now: o.Now}, *logEntry); err != nil {
			return TodoSyncResult{}, err
		}
	}
	return TodoSyncResult{
		Root:          top,
		DreamChanged:  dreamChanged,
		TodoChanged:   todoChanged,
		LogChanged:    logChanged,
		ProposalCount: min(len(entries), trail.MaxTodoProposals),
	}, nil
}

func syncTodoResolveTop(dir string) (top, skipped string, err error) {
	_, top, err = trail.Roots(dir)
	if err != nil {
		if errors.Is(err, trail.ErrNotCheckout) {
			absDir := syncTodoCleanAbs(dir)
			if _, ferr := syncTodoCheckFile(absDir); ferr != nil {
				return "", "", ferr
			}
			return absDir, "not a git checkout", nil
		}
		return "", "", refuse("%v", err)
	}
	if exists, err := syncTodoCheckFile(top); err != nil {
		return "", "", err
	} else if !exists {
		return top, "no TODO.md", nil
	}
	return top, "", nil
}

func syncTodoCleanAbs(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(dir)
}

func syncTodoCheckFile(root string) (bool, error) {
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false, refuse("%v", err)
	}
	defer fsRoot.Close()
	anyExists := false
	for _, name := range []string{"TODO.md", "DREAM.md"} {
		fi, err := fsRoot.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return false, syncTodoRefuseWrap(fmt.Errorf("%w: %s is a symlink", trail.ErrStampSymlink, name))
		}
		if !fi.Mode().IsRegular() {
			return false, syncTodoRefuseWrap(fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, name))
		}
		anyExists = true
	}
	return anyExists, nil
}

func syncTodoRefuseWrap(err error) error {
	return &refusal{msg: err.Error(), err: err}
}

func syncTodoFilterProposals(all []Record, scope, top string) []Record {
	hasHarness := trail.HasHarnessTree(top)
	repoID := ResolveRepoID(scope)
	var out []Record
	for _, r := range all {
		target, _ := syncTodoProposalTargetKind(r)
		if target == "harness" {
			if hasHarness {
				out = append(out, r)
			}
			continue
		}
		if syncTodoProjectMatch(r, scope, repoID) {
			out = append(out, r)
		}
	}
	return out
}

func syncTodoProjectMatch(r Record, scope, repoID string) bool {
	proj, ok := syncTodoUsableProjectPath(r.Project)
	if !ok {
		return false
	}
	if trail.SameDir(proj, scope) {
		return true
	}
	if repoID == "" {
		return false
	}
	return ResolveRepoID(proj) == repoID || (r.RepoID != "" && r.RepoID == repoID)
}

var syncTodoUUIDRe = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)

func syncTodoElideUUIDs(s string) string {
	return syncTodoUUIDRe.ReplaceAllStringFunc(s, func(u string) string {
		return u[:8] + "…"
	})
}

func syncTodoMapEntries(recs []Record, scope, repoID, home string) []trail.TodoProposalEntry {
	entries := make([]trail.TodoProposalEntry, 0, len(recs))
	for _, r := range recs {
		target, kind := syncTodoProposalTargetKind(r)
		summary := syncTodoElideUUIDs(redact.Redact(syncTodoStripPrefix(r.Title)))
		entries = append(entries, trail.TodoProposalEntry{
			Date:    r.Date,
			Target:  redact.Redact(target),
			Kind:    redact.Redact(kind),
			Summary: syncTodoAnonymizeExternalSummary(summary, r, scope, repoID, home),
			ID:      redact.Redact(r.ID),
		})
	}
	return entries
}

func syncTodoProposalTargetKind(r Record) (target, kind string) {
	target = "project"
	kind = "proposal"
	lowTitle := strings.ToLower(strings.TrimSpace(r.Title))
	if strings.HasPrefix(lowTitle, "dream, harness") || strings.HasPrefix(lowTitle, "auto, harness") {
		target = "harness"
	}
	for _, raw := range strings.Split(r.Body, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			break
		}
		bt, bk := syncTodoParseHeaderLine(line)
		if bt == "harness" {
			target = "harness"
		}
		if bk != "" {
			kind = bk
		}
	}
	return target, kind
}

func syncTodoParseHeaderLine(line string) (target, kind string) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", ""
	}
	first := strings.ToLower(fields[0])
	if first != "target:" && first != "kind:" {
		return "", ""
	}
	for i := 0; i+1 < len(fields); i++ {
		switch strings.ToLower(fields[i]) {
		case "target:":
			if v := strings.ToLower(fields[i+1]); v == "harness" || v == "project" {
				target = v
			}
		case "kind:":
			raw := fields[i+1]
			if red := redact.Redact(raw); red != raw {
				kind = red
			} else if v := strings.ToLower(raw); v != "" && !strings.HasSuffix(v, ":") {
				kind = v
			}
		}
	}
	return target, kind
}

var syncTodoTitlePrefixes = []string{
	"dream, harness —", "dream, harness -",
	"dream, project —", "dream, project -",
	"auto, harness —", "auto, harness -",
	"auto, project —", "auto, project -",
}

func syncTodoStripPrefix(title string) string {
	trimmed := strings.TrimSpace(title)
	low := strings.ToLower(trimmed)
	for _, pref := range syncTodoTitlePrefixes {
		if strings.HasPrefix(low, pref) && len(trimmed) >= len(pref) {
			if rest := strings.TrimSpace(trimmed[len(pref):]); rest != "" {
				return rest
			}
			break
		}
	}
	return trimmed
}
