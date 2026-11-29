package ingest

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

type turnKey struct {
	convID  string
	turnNum int
}

type turnVetRow struct {
	projectRoot, repoID, convID, intent, gate, directive       string
	suggestedSkills                                            string
	turnNum, score, bypassed, skillsCount, pivotsCount, ledger int
	subtaskCount, durationMS, timedOut, injectedBytes          int
	pivotsUsedCount, skillsLoadedCount                         int
	createdAt                                                  int64
}

func (d Deps) ingestSecondBrainAndWaves(home string, log io.Writer) {
	if d.DB == nil || strings.TrimSpace(home) == "" {
		return
	}
	d.ingestSecondBrain(home, log)
	d.IngestWorkWaves(home, log)
}

func noteSecondBrain(log io.Writer, format string, args ...any) {
	if log == nil {
		return
	}
	fmt.Fprintln(log, search.Printable("metrics: note: "+fmt.Sprintf(format, args...)))
}

func (d Deps) ingestSecondBrain(home string, log io.Writer) {
	d.ingestSearchDBRoots(d.candidateProjectRoots(home, log), log)
	d.rejoinTurnVetSkillsLoaded(log)
}

func (d Deps) ingestSourceSecondBrain(o Options, log io.Writer) {
	if d.DB == nil {
		return
	}
	d.ingestSearchDBRoots(d.sourceProjectRoots(o), log)
	d.rejoinTurnVetSkillsLoaded(log)
}

func (d Deps) ingestSearchDBRoots(roots []string, log io.Writer) {
	if len(roots) == 0 {
		return
	}
	var tmp string
	defer func() {
		if tmp != "" {
			os.RemoveAll(tmp)
		}
	}()
	tempDir := func() (string, error) {
		if tmp == "" {
			dir, err := os.MkdirTemp(filepath.Dir(d.StorePath), "metrics-sb-")
			if err != nil {
				return "", err
			}
			tmp = dir
		}
		return tmp, nil
	}
	for i, root := range roots {
		d.ingestProjectSearchDB(root, i, tempDir, log)
	}
}

func (d Deps) sourceProjectRoots(o Options) []string {
	var rows *sql.Rows
	var err error
	switch {
	case o.Run != "":
		rows, err = d.DB.Query(`SELECT DISTINCT project_root FROM sessions WHERE run = ? AND project_root IS NOT NULL AND project_root <> ''`, o.Run)
	case o.Label != "":
		rows, err = d.DB.Query(`SELECT DISTINCT project_root FROM sessions WHERE label = ? AND project_root IS NOT NULL AND project_root <> ''`, o.Label)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	var sessionRoots []string
	for rows.Next() {
		var r string
		if rows.Scan(&r) == nil {
			sessionRoots = append(sessionRoots, r)
		}
	}
	rows.Close()
	seen := map[string]bool{}
	for _, r := range sessionRoots {
		d.addCandidateRoot(seen, r)
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func (d Deps) candidateProjectRoots(home string, log io.Writer) []string {
	seen := map[string]bool{}
	rows, err := d.DB.Query(`SELECT DISTINCT project_root FROM sessions WHERE project_root IS NOT NULL AND project_root <> ''`)
	if err == nil {
		var sessionRoots []string
		for rows.Next() {
			var r string
			if rows.Scan(&r) == nil {
				sessionRoots = append(sessionRoots, r)
			}
		}
		rows.Close()
		for _, r := range sessionRoots {
			d.addCandidateRoot(seen, r)
		}
	}
	projs, perr := search.ListProjects(home)
	if perr != nil {
		noteSecondBrain(log, "global search.db: %v", perr)
	}
	for _, p := range projs {
		d.addCandidateRoot(seen, p.Root)
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func (d Deps) addCandidateRoot(seen map[string]bool, r string) {
	r = strings.TrimSpace(r)
	if r == "" {
		return
	}
	clean := filepath.Clean(r)
	seen[clean] = true
	fi, err := os.Stat(clean)
	if err != nil || !fi.IsDir() {
		return
	}
	anc, isSelf := findAncestorGitRoot(clean)
	if anc == "" || isSelf || seen[anc] || d.isSearchDBUnchanged(anc) {
		return
	}
	if top := trail.Toplevel(clean); top != "" {
		seen[filepath.Clean(top)] = true
	}
}

func hasGitEntry(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

func findAncestorGitRoot(dir string) (string, bool) {
	if hasGitEntry(dir) {
		return dir, true
	}
	cur := filepath.Dir(dir)
	for cur != dir {
		if hasGitEntry(cur) {
			return cur, false
		}
		dir = cur
		cur = filepath.Dir(dir)
	}
	return "", false
}

func (d Deps) isSearchDBUnchanged(root string) bool {
	dbPath := filepath.Join(root, ".agents", "scratch", "search.db")
	fi, err := os.Lstat(dbPath)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	size, mtime := searchDBSignature(dbPath, fi)
	return d.sourceUnchanged(dbPath, size, mtime)
}

func searchDBSignature(dbPath string, fi os.FileInfo) (int64, int64) {
	size := fi.Size()
	mtime := fi.ModTime().UnixNano()
	if wfi, err := os.Lstat(dbPath + "-wal"); err == nil && wfi.Mode().IsRegular() && wfi.Size() > 0 {
		size += wfi.Size()
		if wm := wfi.ModTime().UnixNano(); wm > mtime {
			mtime = wm
		}
	}
	return size, mtime
}

func (d Deps) sourceUnchanged(source string, size, mtime int64) bool {
	var prevSize, prevMtime int64
	err := d.DB.QueryRow(`SELECT size, mtime FROM ingest_state WHERE source = ?`, source).Scan(&prevSize, &prevMtime)
	return err == nil && prevSize == size && prevMtime == mtime
}

func (d Deps) recordIngestState(source string, size, mtime int64) error {
	_, err := d.DB.Exec(
		`INSERT INTO ingest_state(source, size, mtime, offset) VALUES (?, ?, ?, 0)
		ON CONFLICT(source) DO UPDATE SET size = excluded.size, mtime = excluded.mtime`,
		source, size, mtime,
	)
	return err
}

func (d Deps) ingestProjectSearchDB(root string, idx int, tempDir func() (string, error), log io.Writer) {
	if d.IsRealDirChain != nil && !d.IsRealDirChain(root, ".agents", "scratch") {
		return
	}
	dbPath := filepath.Join(root, ".agents", "scratch", "search.db")
	fi, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		noteSecondBrain(log, "%s: %v", dbPath, err)
		return
	}
	if !fi.Mode().IsRegular() {
		noteSecondBrain(log, "%s: not a regular file", dbPath)
		return
	}
	size, mtime := searchDBSignature(dbPath, fi)
	if d.sourceUnchanged(dbPath, size, mtime) && !d.rootNeedsSuggestedSkillsBackfill(filepath.Clean(root)) {
		return
	}
	baseTmp, err := tempDir()
	if err != nil {
		noteSecondBrain(log, "second-brain temp dir: %v", err)
		return
	}
	tmpDir := filepath.Join(baseTmp, strconv.Itoa(idx))
	if err := d.syncProjectSearchDB(root, dbPath, tmpDir); err != nil {
		noteSecondBrain(log, "%s: %v", dbPath, err)
		return
	}
	if err := d.recordIngestState(dbPath, size, mtime); err != nil {
		noteSecondBrain(log, "%s: %v", dbPath, err)
	}
}

func (d Deps) syncProjectSearchDB(root, dbPath, tmpDir string) error {
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return err
	}
	db, err := search.OpenCopy(filepath.Dir(dbPath), filepath.Base(dbPath), tmpDir)
	if err != nil {
		return err
	}
	defer db.Close()
	ledger, err := readLedgerSavings(db)
	if err != nil {
		return err
	}
	cleanRoot := filepath.Clean(root)
	repoID := d.resolveRepoID(cleanRoot)
	vets, err := d.readVetHistoryRows(db, cleanRoot, repoID, ledger)
	if err != nil {
		return err
	}
	if err := d.upsertTurnVets(vets); err != nil {
		return err
	}
	return d.syncSessionCompactionEvents(db)
}

type sessionCompactionRow struct {
	sessionID string
	planned   int
	emergency int
	compactAt int64
}

func (d Deps) syncSessionCompactionEvents(searchDB *sql.DB) error {
	if d.DB == nil || searchDB == nil {
		return nil
	}
	rows, err := readSessionMetaCompactions(searchDB)
	if err != nil || len(rows) == 0 {
		return err
	}
	tx, err := d.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range rows {
		if err := applySessionCompactionTx(tx, r); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func readSessionMetaCompactions(searchDB *sql.DB) ([]sessionCompactionRow, error) {
	cols, err := searchSessionMetaCols(searchDB)
	if err != nil || !cols["conversation_id"] || !cols["planned_compactions"] || !cols["emergency_compactions"] {
		return nil, err
	}
	atExpr := "0"
	if cols["planned_compact_at"] {
		atExpr = "COALESCE(planned_compact_at, 0)"
	}
	rows, err := searchDB.Query(`SELECT conversation_id, COALESCE(planned_compactions, 0), COALESCE(emergency_compactions, 0), ` + atExpr + ` FROM session_meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sessionCompactionRow
	for rows.Next() {
		var convID string
		var planned, emergency int
		var compactAt int64
		if err := rows.Scan(&convID, &planned, &emergency, &compactAt); err != nil {
			return nil, err
		}
		if sid := search.Printable(strings.TrimSpace(convID)); sid != "" {
			out = append(out, sessionCompactionRow{sessionID: sid, planned: max(0, planned), emergency: max(0, emergency), compactAt: max(0, compactAt)})
		}
	}
	return out, rows.Err()
}

func searchSessionMetaCols(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(session_meta)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func applySessionCompactionTx(tx *sql.Tx, r sessionCompactionRow) error {
	if r.planned == 0 && r.emergency == 0 {
		_, err := tx.Exec(`DELETE FROM events WHERE session_id = ? AND kind IN ('compaction_planned', 'compaction_emergency') AND ref = 'search_db'`, r.sessionID)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE session_id = ? AND kind IN ('compaction_planned', 'compaction_emergency') AND ref LIKE 'agy_step:%'`, r.sessionID); err != nil {
		return err
	}
	ts := r.compactAt * 1000
	if ts <= 0 {
		_ = tx.QueryRow(`SELECT COALESCE(ended_at, started_at, 0) FROM sessions WHERE id = ?`, r.sessionID).Scan(&ts)
	}
	if err := upsertCompactionKindTx(tx, r.sessionID, ts, "compaction_planned", r.planned); err != nil {
		return err
	}
	return upsertCompactionKindTx(tx, r.sessionID, ts, "compaction_emergency", r.emergency)
}

func upsertCompactionKindTx(tx *sql.Tx, sid string, ts int64, kind string, count int) error {
	if count <= 0 {
		_, err := tx.Exec(`DELETE FROM events WHERE session_id = ? AND kind = ? AND ref = 'search_db'`, sid, kind)
		return err
	}
	_, err := tx.Exec(
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES (?, ?, ?, 'search_db', ?)
		ON CONFLICT(session_id, kind, ref) DO UPDATE SET ts = excluded.ts, value = excluded.value`,
		sid, ts, kind, strconv.Itoa(count),
	)
	return err
}

func readLedgerSavings(db *sql.DB) (map[turnKey]int, error) {
	rows, err := db.Query(`SELECT conversation_id, turn_num, COALESCE(SUM(saved_count), 0) FROM read_ledger_stats GROUP BY conversation_id, turn_num`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return map[turnKey]int{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := map[turnKey]int{}
	for rows.Next() {
		var convID string
		var turnNum, saved int
		if err := rows.Scan(&convID, &turnNum, &saved); err != nil {
			return nil, err
		}
		if saved > 0 {
			out[turnKey{convID: search.Printable(strings.TrimSpace(convID)), turnNum: turnNum}] += saved
		}
	}
	return out, rows.Err()
}

func (d Deps) upsertTurnVets(rows []turnVetRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := d.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const q = `INSERT OR REPLACE INTO turn_vets(
		project_root, repo_id, conversation_id, turn_num, intent, gate, score, bypassed,
		skills_count, pivots_count, ledger_saved, directive, subtask_count, duration_ms,
		timed_out, injected_bytes, pivots_used_count, skills_loaded_count, suggested_skills, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	for _, r := range rows {
		if _, err := tx.Exec(
			q, r.projectRoot, r.repoID, r.convID, r.turnNum, r.intent, r.gate, r.score, r.bypassed,
			r.skillsCount, r.pivotsCount, r.ledger, r.directive, r.subtaskCount, r.durationMS,
			r.timedOut, r.injectedBytes, r.pivotsUsedCount, r.skillsLoadedCount, r.suggestedSkills, r.createdAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}
