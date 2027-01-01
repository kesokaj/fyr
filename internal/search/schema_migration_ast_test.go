package search

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seedLegacyV9SearchDB(t *testing.T, dbPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir scratch: %v", err)
	}
	if err := prepareFiles(dbPath); err != nil {
		t.Fatalf("prepareFiles: %v", err)
	}
	db, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()
	v9Schema := strings.Replace(schemaSQL, ", line_count INT DEFAULT 0", "", 1)
	v9Schema = strings.Replace(v9Schema, ", duration_ms INT DEFAULT 0, timed_out INT DEFAULT 0, injected_bytes INT DEFAULT 0", "", 1)
	v9Schema = strings.Replace(v9Schema, ", last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0", "", 1)
	v9Schema = strings.Replace(v9Schema, ", last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0", "", 1)
	v9Schema = strings.Replace(v9Schema, ", target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0", "", 1)
	v9Schema = strings.Replace(v9Schema, ", updated_at INT DEFAULT 0", "", 1)
	if _, err := db.Exec(v9Schema); err != nil {
		t.Fatalf("exec v9 schema: %v", err)
	}
	recent := time.Now().Unix() - 60
	stmts := []string{
		`INSERT INTO meta(key, value) VALUES ('schema', '9'), ('touched:/proj', '100')`,
		`INSERT INTO projects(root, name, last_seen) VALUES ('/proj', 'proj', 100)`,
		`INSERT INTO blobs(oid, last_seen, skipped) VALUES ('oid1', 100, 0)`,
		`INSERT INTO files(project, path, oid, state) VALUES ('/proj', 'a.go', 'oid1', 'tracked')`,
		`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('oid1', 1, '', 'bodyword', 'bodyword')`,
		`INSERT INTO refs(oid, line, target) VALUES ('oid1', 1, 'ADR-001')`,
		`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES ('oid1', 'F', '', 'func', 'main', 1, 2, 'func F()', 1, 'h1')`,
		`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid1', 'F', '', 'G', 'call', 'EXTRACTED', 1.0, 1)`,
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('a.go', 'b.go', 'co_modified', 4, %d)`, recent),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('c1', 0, '/proj/a.go', -5, -5, 'sha1', 1, 2, %d)`, recent),
		fmt.Sprintf(`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('c1', 1, 3, %d)`, recent),
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES ('c1', 1, 500, 2, 1200)`,
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('c1', 1, 'TASK', 'PASS_THROUGH', 80, 'p', 'p', '[]', '[]', '[]', '[]', %d)`, recent),
		fmt.Sprintf(`INSERT INTO watchdog_ring(conversation_id, tool, arg_hash, is_error, ts) VALUES ('c1', 'read_file', 'h', 0, %d)`, recent),
	}
	for _, st := range stmts {
		if _, err := db.Exec(st); err != nil {
			t.Fatalf("seed v9 (%s): %v", st, err)
		}
	}
}

func TestSchemaV10InPlaceUpgrade(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "pkg/svc.go", "package pkg\n\nfunc Run() error {\n\treturn nil\n}\n")
	commitAll(t, root, "seed svc")

	dbPath := projectDB(root)
	seedLegacyV9SearchDB(t, dbPath)

	var out bytes.Buffer
	if err := Search(Options{Dir: root, Home: home, Words: []string{"Run"}}, &out); err != nil {
		t.Fatalf("Search on v9 DB: %v", err)
	}
	if strings.Contains(out.String(), "rebuilt") {
		t.Fatalf("v9 -> v10 must migrate in place without rebuilding DB:\n%s", out.String())
	}
	db := openDB(t, root)
	var schema string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("schema = %q, err = %v; want 17", schema, err)
	}
	for _, tbl := range []string{"projects", "co_activity", "read_ledger", "read_ledger_stats", "session_meta", "vet_history", "watchdog_ring"} {
		if n := count(t, db, `SELECT count(*) FROM `+tbl); n != 1 {
			t.Errorf("preserved table %s row count = %d, want 1", tbl, n)
		}
	}
	assertWatchdogV13Defaults(t, db, "c1")
	assertSessionMetaV14Defaults(t, db, "c1")
	if n := count(t, db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'bodyword'`); n != 0 {
		t.Errorf("stale v9 chunks_fts rows survived migration: %d", n)
	}
	if _, err := db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("chunks_fts integrity-check after v9->v12 migration: %v", err)
	}
	if lc := count(t, db, `SELECT line_count FROM blobs b JOIN files f ON f.oid = b.oid WHERE f.path = 'pkg/svc.go'`); lc != 5 {
		t.Errorf("blobs.line_count for pkg/svc.go = %d, want 5", lc)
	}
	assertSchemaV10ToV11PreservesIndexes(t)
	assertSchemaBelowV9Rebuilds(t)
}

func assertSchemaV10ToV11PreservesIndexes(t *testing.T) {
	t.Helper()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "pkg/v10.go", "package pkg\n\nfunc KeepV10() int { return 42 }\n")
	commitAll(t, root, "seed v10")
	dbPath := projectDB(root)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareFiles(dbPath); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	v10Schema := strings.Replace(schemaSQL, ", duration_ms INT DEFAULT 0, timed_out INT DEFAULT 0, injected_bytes INT DEFAULT 0", "", 1)
	v10Schema = strings.Replace(v10Schema, ", last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0", "", 1)
	v10Schema = strings.Replace(v10Schema, ", last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0", "", 1)
	v10Schema = strings.Replace(v10Schema, ", target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0", "", 1)
	v10Schema = strings.Replace(v10Schema, ", updated_at INT DEFAULT 0", "", 1)
	if _, err := rawDB.Exec(v10Schema); err != nil {
		t.Fatalf("exec v10 schema: %v", err)
	}
	for _, st := range []string{
		`INSERT INTO meta(key, value) VALUES ('schema', '10')`,
		`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('v10oid', 200, 0, 3)`,
		`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('v10oid', 1, '', 'v10preserved', 'v10preserved')`,
		`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, subtask_count, directive, created_at) VALUES ('cv10', 1, 'TASK', 'ENRICH_AND_PROCEED', 75, 'fix v10', '', 'target', '', '', 'pkg/v10.go', 0, 'ENRICH_AND_PROCEED', 200)`,
	} {
		if _, err := rawDB.Exec(st); err != nil {
			t.Fatalf("seed v10: %v", err)
		}
	}
	// Direct v10 -> v11 step preserves existing chunks_fts index.
	stepStore := &store{db: rawDB, path: dbPath}
	if err := stepStore.migrateV10ToV11(); err != nil {
		t.Fatalf("step migrateV10ToV11: %v", err)
	}
	var stepSchema string
	if err := rawDB.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&stepSchema); err != nil || stepSchema != "11" {
		t.Fatalf("step v10->v11 schema = %q, err=%v; want 11", stepSchema, err)
	}
	if n := count(t, rawDB, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'v10preserved'`); n != 1 {
		t.Errorf("v10->v11 step wiped existing v10 chunks_fts index: got %d, want 1", n)
	}
	_ = rawDB.Close()

	// Full openStore chains v11->v16, clearing derived chunks for AST re-indexing while preserving vet_history.
	st, err := openStore(dbPath, io.Discard)
	if err != nil {
		t.Fatalf("openStore v11->v16: %v", err)
	}
	defer st.close()
	var schema string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("v10->v17 schema = %q, err=%v; want 17", schema, err)
	}
	if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'v10preserved'`); n != 0 {
		t.Errorf("v10->v15 left stale pre-v15 chunks_fts rows: got %d, want 0", n)
	}
	if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("chunks_fts integrity-check after v10->v15: %v", err)
	}
	rows, err := st.listConversationVetHistory("cv10", 5)
	if err != nil || len(rows) != 1 || rows[0].DurationMS != 0 || rows[0].TimedOut || rows[0].InjectedBytes != 0 {
		t.Errorf("v10->v13 vet_history row = %+v, err=%v", rows, err)
	}
	for _, col := range []string{"target_path", "turn_num", "completed", "ts_ms"} {
		if has, err := tableHasColumn(st.db, "watchdog_ring", col); err != nil || !has {
			t.Fatalf("v10->v13 watchdog_ring missing column %q (has=%v, err=%v)", col, has, err)
		}
	}
	_ = home
}

func TestPhase1SchemaV11ToV12Migration(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	dbPath := projectDB(root)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareFiles(dbPath); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	v11Schema := strings.Replace(schemaSQL, ", last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0", "", 1)
	v11Schema = strings.Replace(v11Schema, ", last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0", "", 1)
	v11Schema = strings.Replace(v11Schema, ", target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0", "", 1)
	v11Schema = strings.Replace(v11Schema, ", updated_at INT DEFAULT 0", "", 1)
	if _, err := rawDB.Exec(v11Schema); err != nil {
		t.Fatalf("exec v11 schema: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO meta(key, value) VALUES ('schema', '11')`,
		`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('v11oid', 300, 0, 2)`,
		`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('v11oid', 1, '', 'v11preserved', 'v11preserved')`,
		`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('a.go', 'b.go', 'co_read', 3, 300)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('c11', 0, '/p/a.go', 1, 10, 's', 1, 1, 300)`,
		`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('c11', 1, 2, 300)`,
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES ('c11', 2, 8000, 4, 2000)`,
		`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('c11', 1, 'BUG', 'PASS_THROUGH', 90, 'p', '', '', '', '', '', 300)`,
		`INSERT INTO watchdog_ring(conversation_id, tool, arg_hash, is_error, ts) VALUES ('c11', 'read_file', 'h', 0, 300)`,
	} {
		if _, err := rawDB.Exec(stmt); err != nil {
			t.Fatalf("seed v11 (%s): %v", stmt, err)
		}
	}
	_ = rawDB.Close()

	var note bytes.Buffer
	st, err := openStore(dbPath, &note)
	if err != nil {
		t.Fatalf("openStore v11->v12: %v", err)
	}
	defer st.close()
	if strings.Contains(note.String(), "rebuilt") {
		t.Fatalf("v11->v12 unexpectedly rebuilt DB: %s", note.String())
	}
	var schema string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("v11->v17 schema = %q, err=%v; want 17", schema, err)
	}
	for _, tbl := range []string{"co_activity", "read_ledger", "read_ledger_stats", "session_meta", "vet_history", "watchdog_ring"} {
		if n := count(t, st.db, `SELECT count(*) FROM `+tbl); n != 1 {
			t.Errorf("v11->v15 lost row in %s: got %d, want 1", tbl, n)
		}
	}
	if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'v11preserved'`); n != 0 {
		t.Errorf("v11->v15 left stale pre-v15 chunks_fts entry: got %d, want 0", n)
	}
	if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("chunks_fts integrity-check after v11->v15: %v", err)
	}
	var lastInv, lastCP int
	if err := st.db.QueryRow(`SELECT last_invocation_num, last_checkpoint_offset FROM session_meta WHERE conversation_id = 'c11'`).Scan(&lastInv, &lastCP); err != nil || lastInv != 0 || lastCP != 0 {
		t.Fatalf("v11->v13 new columns = (%d, %d), err=%v; want (0, 0)", lastInv, lastCP, err)
	}
	assertWatchdogV13Defaults(t, st.db, "c11")
}

func assertWatchdogV13Defaults(t *testing.T, db *sql.DB, convID string) {
	t.Helper()
	wantCols := map[string]struct {
		ctype string
		dflt  string
	}{
		"target_path": {ctype: "TEXT", dflt: "''"},
		"turn_num":    {ctype: "INT", dflt: "0"},
		"completed":   {ctype: "INT", dflt: "0"},
		"ts_ms":       {ctype: "INT", dflt: "0"},
	}
	rows, err := db.Query(`PRAGMA table_info(watchdog_ring)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(watchdog_ring): %v", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		if want, ok := wantCols[name]; ok {
			if ctype != want.ctype || !dflt.Valid || dflt.String != want.dflt {
				t.Fatalf("column %s = (%q, default=%v), want (%q, default=%q)", name, ctype, dflt, want.ctype, want.dflt)
			}
			seen[name] = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	for col := range wantCols {
		if !seen[col] {
			t.Fatalf("watchdog_ring missing column %q", col)
		}
	}
	var targetPath string
	var turnNum, completed int
	var tsMS int64
	if err := db.QueryRow(`SELECT target_path, turn_num, completed, ts_ms FROM watchdog_ring WHERE conversation_id = ? LIMIT 1`, convID).Scan(&targetPath, &turnNum, &completed, &tsMS); err != nil || targetPath != "" || turnNum != 0 || completed != 0 || tsMS != 0 {
		t.Fatalf("watchdog_ring defaults for %q = (%q, %d, %d, %d), err=%v; want ('', 0, 0, 0)", convID, targetPath, turnNum, completed, tsMS, err)
	}
}

func TestSchemaV12ToV13InPlaceUpgrade(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	dbPath := projectDB(root)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareFiles(dbPath); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	v12Schema := strings.Replace(schemaSQL, ", target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0", "", 1)
	v12Schema = strings.Replace(v12Schema, ", last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0", "", 1)
	v12Schema = strings.Replace(v12Schema, ", updated_at INT DEFAULT 0", "", 1)
	if _, err := rawDB.Exec(v12Schema); err != nil {
		t.Fatalf("exec v12 schema: %v", err)
	}
	for _, col := range []string{"target_path", "turn_num", "completed", "ts_ms"} {
		if has, err := tableHasColumn(rawDB, "watchdog_ring", col); err != nil || has {
			t.Fatalf("seeded v12 DB unexpectedly already has column %q (has=%v, err=%v)", col, has, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO meta(key, value) VALUES ('schema', '12')`,
		`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('v12oid', 400, 0, 7)`,
		`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('v12oid', 1, '', 'v12preserved', 'v12preserved')`,
		`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('a.go', 'b.go', 'co_modified', 5, 400)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('c12', 0, '/p/a.go', 1, 20, 's12', 1, 3, 400)`,
		`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('c12', 1, 4, 400)`,
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, last_invocation_num, last_checkpoint_offset) VALUES ('c12', 2, 9000, 3, 2500, 'builder', 5, 1024)`,
		`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, duration_ms, timed_out, injected_bytes, created_at) VALUES ('c12', 1, 'TASK', 'PASS_THROUGH', 88, 'p12', '', '', '', '', '', 15, 0, 120, 400)`,
		`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('c12', 'tc-1', 'read_file', 'h1', 0, 400)`,
		`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('c12', 'tc-2', 'run_command', 'h2', 1, 401)`,
	} {
		if _, err := rawDB.Exec(stmt); err != nil {
			t.Fatalf("seed v12 (%s): %v", stmt, err)
		}
	}
	_ = rawDB.Close()

	var note bytes.Buffer
	st, err := openStore(dbPath, &note)
	if err != nil {
		t.Fatalf("openStore v12->v13: %v", err)
	}
	defer st.close()
	if strings.Contains(note.String(), "rebuilt") {
		t.Fatalf("v12->v13 unexpectedly rebuilt DB: %s", note.String())
	}
	var schema string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("v12->v17 schema = %q, err=%v; want 17", schema, err)
	}
	for _, tbl := range []string{"co_activity", "read_ledger", "read_ledger_stats", "session_meta", "vet_history"} {
		if n := count(t, st.db, `SELECT count(*) FROM `+tbl); n != 1 {
			t.Errorf("v12->v15 lost row in %s: got %d, want 1", tbl, n)
		}
	}
	if n := count(t, st.db, `SELECT count(*) FROM watchdog_ring WHERE conversation_id = 'c12'`); n != 2 {
		t.Fatalf("v12->v15 watchdog_ring rows = %d, want 2", n)
	}
	if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'v12preserved'`); n != 0 {
		t.Errorf("v12->v15 left stale pre-v15 chunks_fts entry: got %d, want 0", n)
	}
	if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("chunks_fts integrity-check after v12->v15: %v", err)
	}
	assertWatchdogV13Defaults(t, st.db, "c12")
	assertSessionMetaV14Defaults(t, st.db, "c12")

	// Inserting both explicit v13 columns and default-omitted rows works after upgrade.
	if _, err := st.db.Exec(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES ('c12', 'tc-3', 'edit_file', 'h3', 0, 402, 'internal/search/store.go', 2, 1, 1700000000123)`); err != nil {
		t.Fatalf("insert explicit v13 row: %v", err)
	}
	if _, err := st.db.Exec(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('c12-def', 'tc-4', 'read_file', 'h4', 0, 403)`); err != nil {
		t.Fatalf("insert default v13 row: %v", err)
	}
	assertWatchdogV13Defaults(t, st.db, "c12-def")

	var tp string
	var tn, comp int
	var tsms int64
	if err := st.db.QueryRow(`SELECT target_path, turn_num, completed, ts_ms FROM watchdog_ring WHERE tool_call_id = 'tc-3'`).Scan(&tp, &tn, &comp, &tsms); err != nil || tp != "internal/search/store.go" || tn != 2 || comp != 1 || tsms != 1700000000123 {
		t.Fatalf("explicit v13 row = (%q, %d, %d, %d), err=%v", tp, tn, comp, tsms, err)
	}

	// Idempotent re-open, step-wise v11->v12->v13->v14->v15 check, and wrong-version rejection.
	if err := st.close(); err != nil {
		t.Fatal(err)
	}
	var reopenNote bytes.Buffer
	st2, err := openStore(dbPath, &reopenNote)
	if err != nil || strings.Contains(reopenNote.String(), "rebuilt") {
		t.Fatalf("reopen v15 failed or rebuilt: err=%v note=%q", err, reopenNote.String())
	}
	defer st2.close()
	if err := st2.migrateV12ToV13(); err != nil {
		t.Fatalf("idempotent migrateV12ToV13 on v15: %v", err)
	}
	if err := st2.migrateV13ToV14(); err != nil {
		t.Fatalf("idempotent migrateV13ToV14 on v15: %v", err)
	}
	if err := st2.migrateV14ToV15(); err != nil {
		t.Fatalf("idempotent migrateV14ToV15 on v16: %v", err)
	}
	if err := st2.migrateV15ToV16(); err != nil {
		t.Fatalf("idempotent migrateV15ToV16 on v16: %v", err)
	}
	if _, err := st2.db.Exec(`UPDATE meta SET value = '11' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	if err := st2.migrateV12ToV13(); err == nil || !strings.Contains(err.Error(), "schema 11") {
		t.Fatalf("migrateV12ToV13 on v11 = %v, want staleSchemaError(11)", err)
	}
	if err := st2.migrateV11ToV12(); err != nil {
		t.Fatalf("step migrateV11ToV12: %v", err)
	}
	if err := st2.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "12" {
		t.Fatalf("migrateV11ToV12 schema = %q, err=%v; want 12", schema, err)
	}
	if err := st2.migrateV12ToV13(); err != nil {
		t.Fatalf("step migrateV12ToV13: %v", err)
	}
	if err := st2.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "13" {
		t.Fatalf("step migrateV12ToV13 schema = %q, err=%v; want 13", schema, err)
	}
	if err := st2.migrateV13ToV14(); err != nil {
		t.Fatalf("step migrateV13ToV14: %v", err)
	}
	if err := st2.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "14" {
		t.Fatalf("step migrateV13ToV14 schema = %q, err=%v; want 14", schema, err)
	}
	if err := st2.migrateV14ToV15(); err != nil {
		t.Fatalf("step migrateV14ToV15: %v", err)
	}
	if err := st2.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "15" {
		t.Fatalf("step migrateV14ToV15 schema = %q, err=%v; want 15", schema, err)
	}
	if err := st2.migrateV15ToV16(); err != nil {
		t.Fatalf("step migrateV15ToV16: %v", err)
	}
	if err := st2.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "16" {
		t.Fatalf("step migrateV15ToV16 schema = %q, err=%v; want 16", schema, err)
	}
	if err := st2.migrateV16ToV17(); err != nil {
		t.Fatalf("step migrateV16ToV17: %v", err)
	}
	if err := st2.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("step migrateV16ToV17 schema = %q, err=%v; want 17", schema, err)
	}
}

func assertSessionMetaV14Defaults(t *testing.T, db *sql.DB, convID string) {
	t.Helper()
	wantCols := map[string]struct {
		ctype string
		dflt  string
	}{
		"last_reprimed_generation": {ctype: "INT", dflt: "0"},
		"last_actual_tokens":       {ctype: "INT", dflt: "0"},
		"last_model":               {ctype: "TEXT", dflt: "''"},
		"planned_compact_gen":      {ctype: "INT", dflt: "-1"},
		"planned_compact_at":       {ctype: "INT", dflt: "0"},
		"planned_compactions":      {ctype: "INT", dflt: "0"},
		"emergency_compactions":    {ctype: "INT", dflt: "0"},
	}
	rows, err := db.Query(`PRAGMA table_info(session_meta)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(session_meta): %v", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		if want, ok := wantCols[name]; ok {
			if ctype != want.ctype || !dflt.Valid || dflt.String != want.dflt {
				t.Fatalf("session_meta.%s = (%q, default=%v), want (%q, default=%q)", name, ctype, dflt, want.ctype, want.dflt)
			}
			seen[name] = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	for col := range wantCols {
		if !seen[col] {
			t.Fatalf("session_meta missing column %q", col)
		}
	}
	var reprimed, actual, plannedGen, plannedCnt, emergCnt int
	var model string
	var plannedAt int64
	if err := db.QueryRow(`SELECT last_reprimed_generation, last_actual_tokens, last_model, planned_compact_gen, planned_compact_at, planned_compactions, emergency_compactions FROM session_meta WHERE conversation_id = ?`, convID).Scan(&reprimed, &actual, &model, &plannedGen, &plannedAt, &plannedCnt, &emergCnt); err != nil {
		t.Fatalf("select session_meta v14 defaults for %q: %v", convID, err)
	}
	if reprimed != 0 || actual != 0 || model != "" || plannedGen != -1 || plannedAt != 0 || plannedCnt != 0 || emergCnt != 0 {
		t.Fatalf("session_meta v14 defaults for %q = (%d, %d, %q, %d, %d, %d, %d), want (0, 0, '', -1, 0, 0, 0)", convID, reprimed, actual, model, plannedGen, plannedAt, plannedCnt, emergCnt)
	}
}

func TestSchemaV13ToV14InPlaceUpgrade(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	dbPath := projectDB(root)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareFiles(dbPath); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	v13Schema := strings.Replace(schemaSQL, ", last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0", "", 1)
	v13Schema = strings.Replace(v13Schema, ", updated_at INT DEFAULT 0", "", 1)
	if _, err := rawDB.Exec(v13Schema); err != nil {
		t.Fatalf("exec v13 schema: %v", err)
	}
	for _, col := range []string{"last_reprimed_generation", "last_actual_tokens", "last_model", "planned_compact_gen", "planned_compact_at", "planned_compactions", "emergency_compactions"} {
		if has, err := tableHasColumn(rawDB, "session_meta", col); err != nil || has {
			t.Fatalf("seeded v13 DB unexpectedly already has column %q (has=%v, err=%v)", col, has, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO meta(key, value) VALUES ('schema', '13')`,
		`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('v13oid', 500, 0, 9)`,
		`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('v13oid', 1, '', 'v13preserved', 'v13preserved')`,
		`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('a.go', 'b.go', 'co_modified', 2, 500)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('c13', 1, '/p/a.go', 1, 20, 's13', 2, 4, 500)`,
		`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('c13', 2, 3, 500)`,
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, agent_name, tool_calls, last_invocation_num, last_checkpoint_offset) VALUES ('c13', 1, 14000, 4, 3500, 'builder', 'phase-1a', 9, 6, 4096)`,
		`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, duration_ms, timed_out, injected_bytes, created_at) VALUES ('c13', 1, 'TASK', 'PASS_THROUGH', 92, 'p13', '', '', '', '', '', 12, 0, 100, 500)`,
		`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES ('c13', 'tc-1', 'read_file', 'h1', 0, 500, 'a.go', 1, 1, 500123)`,
	} {
		if _, err := rawDB.Exec(stmt); err != nil {
			t.Fatalf("seed v13 (%s): %v", stmt, err)
		}
	}
	_ = rawDB.Close()

	var note bytes.Buffer
	st, err := openStore(dbPath, &note)
	if err != nil {
		t.Fatalf("openStore v13->v14: %v", err)
	}
	defer st.close()
	if strings.Contains(note.String(), "rebuilt") {
		t.Fatalf("v13->v14 unexpectedly rebuilt DB: %s", note.String())
	}
	var schema string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("v13->v17 schema = %q, err=%v; want 17", schema, err)
	}
	for _, tbl := range []string{"co_activity", "read_ledger", "read_ledger_stats", "session_meta", "vet_history", "watchdog_ring"} {
		if n := count(t, st.db, `SELECT count(*) FROM `+tbl); n != 1 {
			t.Errorf("v13->v15 lost row in %s: got %d, want 1", tbl, n)
		}
	}
	if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'v13preserved'`); n != 0 {
		t.Errorf("v13->v15 left stale pre-v15 chunks_fts entry: got %d, want 0", n)
	}
	if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("chunks_fts integrity-check after v13->v15: %v", err)
	}
	var genID, lastBytes, turnCount, estTokens, toolCalls, lastInv, lastCPOff int
	var role, name string
	if err := st.db.QueryRow(`SELECT generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, agent_name, tool_calls, last_invocation_num, last_checkpoint_offset FROM session_meta WHERE conversation_id = 'c13'`).Scan(&genID, &lastBytes, &turnCount, &estTokens, &role, &name, &toolCalls, &lastInv, &lastCPOff); err != nil {
		t.Fatalf("read surviving c13 row: %v", err)
	}
	if genID != 1 || lastBytes != 14000 || turnCount != 4 || estTokens != 3500 || role != "builder" || name != "phase-1a" || toolCalls != 9 || lastInv != 6 || lastCPOff != 4096 {
		t.Fatalf("surviving c13 row corrupted: (%d, %d, %d, %d, %q, %q, %d, %d, %d)", genID, lastBytes, turnCount, estTokens, role, name, toolCalls, lastInv, lastCPOff)
	}
	assertSessionMetaV14Defaults(t, st.db, "c13")

	// Explicit v14 writes and default-omitted inserts both work after upgrade.
	if _, err := st.db.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, last_reprimed_generation, last_actual_tokens, last_model, planned_compact_gen, planned_compact_at, planned_compactions, emergency_compactions) VALUES ('c14-exp', 3, 20000, 5, 5000, 2, 26822, 'gemini-pro-orchestrator-neon', 3, 1764430000, 1, 2)`); err != nil {
		t.Fatalf("insert explicit v14 row: %v", err)
	}
	if _, err := st.db.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES ('c14-def', 0, 100, 1, 25)`); err != nil {
		t.Fatalf("insert default v14 row: %v", err)
	}
	assertSessionMetaV14Defaults(t, st.db, "c14-def")

	var rep, act, pGen, pCnt, eCnt int
	var pMod string
	var pAt int64
	if err := st.db.QueryRow(`SELECT last_reprimed_generation, last_actual_tokens, last_model, planned_compact_gen, planned_compact_at, planned_compactions, emergency_compactions FROM session_meta WHERE conversation_id = 'c14-exp'`).Scan(&rep, &act, &pMod, &pGen, &pAt, &pCnt, &eCnt); err != nil {
		t.Fatal(err)
	}
	if rep != 2 || act != 26822 || pMod != "gemini-pro-orchestrator-neon" || pGen != 3 || pAt != 1764430000 || pCnt != 1 || eCnt != 2 {
		t.Fatalf("explicit v14 row mismatch: (%d, %d, %q, %d, %d, %d, %d)", rep, act, pMod, pGen, pAt, pCnt, eCnt)
	}

	// Wrong-version rejection on migrateV13ToV14.
	if _, err := st.db.Exec(`UPDATE meta SET value = '12' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateV13ToV14(); err == nil || !strings.Contains(err.Error(), "schema 12") {
		t.Fatalf("migrateV13ToV14 on v12 = %v, want staleSchemaError(12)", err)
	}
}

func assertSchemaBelowV9Rebuilds(t *testing.T) {
	t.Helper()
	root := newRepo(t)
	home := t.TempDir()
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	db := openDB(t, root)
	if _, err := db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('x.go', 'y.go', 'co_read', 5, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = '8' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	if !strings.Contains(out, "rebuilt") {
		t.Fatalf("schema 8 must trigger staleSchemaError rebuild, got:\n%s", out)
	}
	db2 := openDB(t, root)
	if n := count(t, db2, `SELECT count(*) FROM co_activity`); n != 0 {
		t.Fatalf("expected rebuilt v8 DB to wipe co_activity, got %d", n)
	}
}

func TestClampRowSurvivesEdit(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	var buf strings.Builder
	buf.WriteString("package big\n")
	for i := 2; i <= 620; i++ {
		fmt.Fprintf(&buf, "func Fn%03d() int { return %d }\n", i, i)
	}
	writeFile(t, dir, "big.go", buf.String())

	callHook := func(tool string, args map[string]any) HookDecisionOutput {
		t.Helper()
		req, _ := json.Marshal(map[string]any{"conversationId": "conv-clamp-edit", "workspacePaths": []string{dir}, "toolCall": map[string]any{"name": tool, "args": args}})
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: 15 * time.Second}, &out); err != nil {
			t.Fatalf("pre-tool-use %s: %v", tool, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return dec
	}
	if dec := callHook("read_file", map[string]any{"Path": "big.go"}); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[CLAMPED]") {
		t.Fatalf("initial unranged read: got %+v, want [CLAMPED]", dec)
	}
	if dec := callHook("read_file", map[string]any{"Path": "big.go", "StartLine": 1, "EndLine": 30}); dec.Decision != "allow" {
		t.Fatalf("ranged read 1..30: got %+v", dec)
	}
	oldLine := "func Fn010() int { return 10 }"
	newLine := "func Fn010() int { return 1000 }"
	if dec := callHook("edit_file", map[string]any{"Path": "big.go", "Target": oldLine, "Replacement": newLine}); dec.Decision != "allow" {
		t.Fatalf("pre-edit check: got %+v", dec)
	}
	writeFile(t, dir, "big.go", strings.Replace(buf.String(), oldLine, newLine, 1))
	if dec := callHook("read_file", map[string]any{"Path": "big.go", "StartLine": 40, "EndLine": 80}); dec.Decision != "allow" {
		t.Fatalf("post-edit ranged read: got %+v", dec)
	}
	db := openDB(t, dir)
	if n := count(t, db, `SELECT count(*) FROM read_ledger WHERE conversation_id = 'conv-clamp-edit' AND start_line = -5 AND end_line = -5`); n != 1 {
		t.Fatalf("expected -5 clamp row to survive post-edit read, got count=%d", n)
	}
}

func TestCanonicalPackageNoMainCollision(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/multi\n\ngo 1.24\n")
	writeFile(t, root, "cmd/a/main.go", "package main\n\ntype Runner interface { Run() error }\ntype implA struct{}\nfunc (implA) Run() error { return helperA() }\nfunc helperA() error { return nil }\nfunc main() { _ = implA{}.Run() }\n")
	writeFile(t, root, "cmd/b/main.go", "package main\n\ntype implB struct{}\nfunc (implB) Run() error { return helperB() }\nfunc helperB() error { return nil }\nfunc main() { _ = implB{}.Run() }\n")
	commitAll(t, root, "two mains")

	var mapBuf bytes.Buffer
	if err := Search(Options{Dir: root, Home: home, Map: true}, &mapBuf); err != nil {
		t.Fatalf("Search --map: %v", err)
	}
	gotMap := mapBuf.String()
	if !strings.Contains(gotMap, "cmd/a (") || !strings.Contains(gotMap, "cmd/b (") {
		t.Fatalf("expected distinct canonical packages cmd/a and cmd/b in map:\n%s", gotMap)
	}
	if strings.Contains(gotMap, "cmd/a -> cmd/b") || strings.Contains(gotMap, "cmd/b -> cmd/a") {
		t.Fatalf("unexpected cross-main collision edge in map:\n%s", gotMap)
	}
	snap, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot: %v", err)
	}
	if len(snap.Packages) != 2 || snap.Packages[0].Path != "cmd/a" || snap.Packages[1].Path != "cmd/b" {
		t.Fatalf("snapshot packages = %+v, want [cmd/a cmd/b]", snap.Packages)
	}
}

func TestGoAliasAndNoPhantomEdges(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "go.mod", "module github.com/acme/proj\n\ngo 1.24\n")
	writeFile(t, root, "errors/local_err.go", "package errors\n\nfunc New(s string) error { return nil }\n")
	writeFile(t, root, "log/local_log.go", "package log\n\nfunc Println(v ...any) {}\n")
	writeFile(t, root, "internal/beta/beta.go", "package beta\n\nfunc Connect() error { return nil }\nfunc TargetAlias() error { return nil }\n")
	writeFile(t, root, "internal/unrelated/other.go", "package unrelated\n\nfunc Open() error { return nil }\n")
	writeFile(t, root, "internal/alpha/alpha.go", `package alpha

import (
	"errors"
	"log"
	b "github.com/acme/proj/internal/beta"
	ext "vendor.example.org/driver/sqlx"
)

func UseAlpha() error {
	log.Println("x")
	_ = errors.New("e")
	_ = ext.Open()
	return b.TargetAlias()
}
`)
	commitAll(t, root, "seed alias and external")

	sc, err := prepare(Options{Dir: root, Home: home}, io.Discard)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	defer sc.close()
	g, err := sc.loadSymGraphOpts(false)
	if err != nil {
		t.Fatalf("loadSymGraphOpts: %v", err)
	}
	_, deps := g.SummarizePackages()
	if strings.Join(deps["internal/alpha"], ",") != "internal/beta" {
		t.Fatalf("internal/alpha deps = %v, want [internal/beta] (aliased import resolved, external ignored)", deps["internal/alpha"])
	}
	for _, idx := range g.ByName["Open"] {
		if len(g.In[idx]) != 0 {
			t.Fatalf("phantom fallthrough edge attached to internal/unrelated.Open: %+v", g.In[idx])
		}
	}
	assertNoStdlibOrModlessTailPhantom(t)
}

func assertNoStdlibOrModlessTailPhantom(t *testing.T) {
	t.Helper()
	pkgSet := map[string]bool{"errors": true, "log": true, "crypto/sha256": true, "internal/beta": true, "react": true}
	mods := map[string]string{"github.com/acme/proj": "."}
	for _, std := range []string{"errors", "log", "crypto/sha256"} {
		if pkg, _, ok := resolveImportTarget("internal/alpha/a.go", std, mods, pkgSet, nil); ok || pkg != "" {
			t.Fatalf("stdlib %q resolved to local dir %q", std, pkg)
		}
	}
	if pkg, _, ok := resolveImportTarget("internal/alpha/a.go", "github.com/x/y/internal/beta", nil, pkgSet, nil); ok || pkg != "" {
		t.Fatalf("external module without go.mod bound to local dir %q", pkg)
	}
	if pkg, f, ok := resolveImportTarget("web/ui/view.tsx", "react", nil, pkgSet, map[string]string{"react": "react/index.ts"}); ok || pkg != "" || f != "" {
		t.Fatalf("bare TS package 'react' resolved to local dir (%q, %q)", pkg, f)
	}
}

func TestTSImportsAndConstSuppression(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "web/lib/util.ts", "export const PUBLIC_LIMIT = 10\nconst internalLimit = 5\nexport function formatItem(v: string): string { return v }\n")
	writeFile(t, root, "web/ui/view.tsx", "import { formatItem as fmt } from '../lib/util'\nimport { useState } from 'react'\n\nexport function renderCard(label: string) {\n  const localCount = useState(0)\n  const formatted = fmt(label)\n  return formatted\n}\n")
	writeFile(t, root, "react/index.ts", "export function useState(v: number) { return v }\n")
	commitAll(t, root, "seed ts")

	snap, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot: %v", err)
	}
	symNames := map[string]bool{}
	for _, s := range snap.Symbols {
		symNames[s.Pkg+":"+s.Name] = true
		if s.Name == "useState" && s.InRefs != 0 {
			t.Fatalf("external 'react' import leaked phantom edge to web/other.useState: %+v", s)
		}
	}
	if !symNames["web/lib:PUBLIC_LIMIT"] || symNames["web/lib:internalLimit"] || symNames["web/ui:localCount"] || symNames["web/ui:formatted"] {
		t.Fatalf("const suppression mismatch in symbols: %v", symNames)
	}
	if len(snap.PkgEdges) != 1 || snap.Packages[snap.PkgEdges[0][0]].Path != "web/ui" || snap.Packages[snap.PkgEdges[0][1]].Path != "web/lib" {
		t.Fatalf("expected single TS relative package edge web/ui -> web/lib, got pkgs=%+v edges=%+v", snap.Packages, snap.PkgEdges)
	}
}

func TestIncludeDocsExclusion(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "internal/core/svc.go", "package core\n\nfunc ExecuteCore() error { return nil }\n")
	writeFile(t, root, "docs/guide.md", "# Architecture Guide\n\nCalls `ExecuteCore()`.\n")
	writeFile(t, root, "vendor/ext/v.go", "package ext\n\nfunc VendoredFunc() {}\n")
	writeFile(t, root, "node_modules/pkg/index.js", "export function NodeModFunc() {}\n")
	writeFile(t, root, "internal/core/testdata/fix.go", "package testdata\n\nfunc FixtureFunc() {}\n")
	writeFile(t, root, "ignored/.fyr-noindex", "")
	writeFile(t, root, "ignored/skip.go", "package ignored\n\nfunc NoIndexFunc() {}\n")
	commitAll(t, root, "seed exclusions")

	snapDefault, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot default: %v", err)
	}
	for _, f := range snapDefault.Files {
		if f.Path != "internal/core/svc.go" {
			t.Fatalf("unexpected file in default snapshot: %+v", f)
		}
	}
	snapDocs, err := LoadGraphSnapshot(Options{Dir: root, Home: home, IncludeDocs: true}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot IncludeDocs: %v", err)
	}
	hasDoc := false
	for _, f := range snapDocs.Files {
		if f.Path == "docs/guide.md" && f.IsDoc {
			hasDoc = true
		}
		if strings.Contains(f.Path, "vendor/") || strings.Contains(f.Path, "node_modules/") || strings.Contains(f.Path, "testdata/") || strings.Contains(f.Path, "ignored/") {
			t.Fatalf("excluded path leaked under IncludeDocs: %s", f.Path)
		}
	}
	if !hasDoc {
		t.Fatalf("expected docs/guide.md when Options.IncludeDocs=true, got %+v", snapDocs.Files)
	}
	_ = filepath.Join(root, "docs")
}

func TestLoadGoModulesIgnoresExcludedAndSymlinks(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "go.mod"), []byte("module example.com/escaped\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "go.mod", "module example.com/real\n\ngo 1.24\n")
	writeFile(t, root, "testdata/fixture/go.mod", "module example.com/real\n\ngo 1.24\n")
	writeFile(t, root, "vendor/mod/go.mod", "module example.com/real\n\ngo 1.24\n")
	writeFile(t, root, "internal/a/a.go", "package a\nfunc A() {}\n")
	commitAll(t, root, "seed excluded go.mods")
	if err := Index(Options{Dir: root, Home: home}, io.Discard); err != nil {
		t.Fatal(err)
	}

	db := openDB(t, root)
	defer db.Close()
	mods := loadGoModulesFromDB(db, []string{root})
	if mods["example.com/real"] != "." {
		t.Fatalf("mods[example.com/real] = %q, want \".\" (fixture overwrote root)", mods["example.com/real"])
	}

	if err := os.Symlink(outside, filepath.Join(root, "sublink")); err != nil {
		t.Fatal(err)
	}
	symMods := map[string]string{}
	readGoModAt(root, "sublink/go.mod", symMods)
	if len(symMods) != 0 {
		t.Fatalf("readGoModAt traversed symlinked directory: %+v", symMods)
	}
}

func seedV14BehavioralAndDerivedDB(t *testing.T, dbPath, root, schemaVer string, recent int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareFiles(dbPath); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	ddl := stripV17CoChangeDDL(schemaSQL)
	if schemaVer != "16" {
		ddl = strings.Replace(ddl, ", updated_at INT DEFAULT 0", "", 1)
	}
	if schemaVer == "13" {
		ddl = strings.Replace(ddl, ", last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0", "", 1)
	}
	if _, err := rawDB.Exec(ddl); err != nil {
		t.Fatalf("exec v%s schema: %v", schemaVer, err)
	}
	token := "stalev" + schemaVer + "token"
	oid := "v" + schemaVer + "staleoid"
	conv := "conv-v" + schemaVer
	sessionInsert := fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, agent_name, tool_calls, last_invocation_num, last_checkpoint_offset, last_reprimed_generation, last_actual_tokens, last_model, planned_compact_gen, planned_compact_at, planned_compactions, emergency_compactions) VALUES ('%s', 2, 16000, 5, 4200, 'builder', 'slice-3a', 11, 7, 2048, 2, 26000, 'test-model', 3, %d, 1, 2)`, conv, recent)
	if schemaVer == "16" {
		sessionInsert = fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, updated_at) VALUES ('%s', 2, 16000, 5, 4200, %d)`, conv, recent)
	}
	if schemaVer == "13" {
		sessionInsert = fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, agent_name, tool_calls, last_invocation_num, last_checkpoint_offset) VALUES ('%s', 2, 16000, 5, 4200, 'builder', 'slice-3a', 11, 7, 2048)`, conv)
	}
	stmts := []string{
		fmt.Sprintf(`INSERT INTO meta(key, value) VALUES ('schema', '%s'), ('touched:%s', '%d'), ('git_warm_sig:%s', 'stale-warm'), ('git_idx_head_sig:%s', 'stale-head'), ('model_display:test', '1	TestModel')`, schemaVer, root, recent, root, root),
		fmt.Sprintf(`INSERT INTO projects(root, name, last_seen) VALUES ('%s', 'repo', %d)`, root, recent),
		fmt.Sprintf(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('%s', %d, 0, 5)`, oid, recent),
		fmt.Sprintf(`INSERT INTO files(project, path, oid, state) VALUES ('%s', 'stale.go', '%s', 'tracked')`, root, oid),
		fmt.Sprintf(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('%s', 1, '', '%s', '%s')`, oid, token, token),
		fmt.Sprintf(`INSERT INTO refs(oid, line, target) VALUES ('%s', 1, 'ADR-999')`, oid),
		fmt.Sprintf(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES ('%s', 'StaleFn', '', 'func', 'pkg', 1, 2, 'func StaleFn()', 1, 'hstale')`, oid),
		fmt.Sprintf(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('%s', 'StaleFn', '', 'Other', 'call', 'EXTRACTED', 1.0, 1)`, oid),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('%s', 1, '/p/a.go', 1, 25, 'sha-%s', 2, 4, %d)`, conv, schemaVer, recent),
		fmt.Sprintf(`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('%s', 2, 7, %d)`, conv, recent),
		sessionInsert,
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('a.go', 'b.go', 'co_modified', 6, %d)`, recent),
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, duration_ms, timed_out, injected_bytes, created_at) VALUES ('%s', 1, 'TASK', 'PASS_THROUGH', 91, 'prompt', '', '', '', '', '', 14, 0, 128, %d)`, conv, recent),
		fmt.Sprintf(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES ('%s', 'tc-%s', 'read_file', 'h1', 0, %d, 'pkg/svc.go', 2, 1, %d)`, conv, schemaVer, recent, recent*1000),
	}
	for _, stmt := range stmts {
		if _, err := rawDB.Exec(stmt); err != nil {
			t.Fatalf("seed v%s (%s): %v", schemaVer, stmt, err)
		}
	}
}

func assertAllSixBehavioralTablesIntact(t *testing.T, db *sql.DB, convID string) {
	t.Helper()
	for _, tbl := range []string{"read_ledger", "read_ledger_stats", "session_meta", "co_activity", "vet_history", "watchdog_ring"} {
		if n := count(t, db, `SELECT count(*) FROM `+tbl); n != 1 {
			t.Errorf("behavioral table %s row count = %d, want 1", tbl, n)
		}
	}
	var savedCount int
	if err := db.QueryRow(`SELECT saved_count FROM read_ledger_stats WHERE conversation_id = ?`, convID).Scan(&savedCount); err != nil || savedCount != 7 {
		t.Errorf("read_ledger_stats.saved_count = (%d, %v), want 7", savedCount, err)
	}
	var hitCount int
	if err := db.QueryRow(`SELECT hit_count FROM read_ledger WHERE conversation_id = ?`, convID).Scan(&hitCount); err != nil || hitCount != 4 {
		t.Errorf("read_ledger.hit_count = (%d, %v), want 4", hitCount, err)
	}
	var score int
	if err := db.QueryRow(`SELECT score FROM vet_history WHERE conversation_id = ?`, convID).Scan(&score); err != nil || score != 91 {
		t.Errorf("vet_history.score = (%d, %v), want 91", score, err)
	}
	var targetPath string
	if err := db.QueryRow(`SELECT target_path FROM watchdog_ring WHERE conversation_id = ?`, convID).Scan(&targetPath); err != nil || targetPath != "pkg/svc.go" {
		t.Errorf("watchdog_ring.target_path = (%q, %v), want pkg/svc.go", targetPath, err)
	}
}

func TestSchemaV14ToV15InPlaceUpgrade(t *testing.T) {
	t.Parallel()
	recent := time.Now().Unix() - 60

	t.Run("v14_to_v15", func(t *testing.T) {
		root := newRepo(t)
		home := t.TempDir()
		writeFile(t, root, "pkg/svc.go", "package pkg\n\ntype Worker struct{}\n\nfunc (w *Worker) Run() error {\n\treturn Helper()\n}\n\nfunc Helper() error {\n\treturn nil\n}\n")
		writeFile(t, root, "docs/notes.md", "# Notes\n\nSome markdown body.\n")
		commitAll(t, root, "seed svc and notes")

		dbPath := projectDB(root)
		seedV14BehavioralAndDerivedDB(t, dbPath, root, "14", recent)

		var note bytes.Buffer
		st, err := openStore(dbPath, &note)
		if err != nil {
			t.Fatalf("openStore v14->v15: %v", err)
		}
		if strings.Contains(note.String(), "rebuilt") {
			t.Fatalf("v14->v15 unexpectedly rebuilt DB: %s", note.String())
		}
		var schema string
		if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
			t.Fatalf("v14->v17 schema = %q, err=%v; want 17", schema, err)
		}
		for _, tbl := range []string{"chunks", "refs", "symbols", "sym_refs", "files", "blobs"} {
			if n := count(t, st.db, `SELECT count(*) FROM `+tbl); n != 0 {
				t.Errorf("v14->v15 did not clear derived table %s: count=%d, want 0", tbl, n)
			}
		}
		if n := count(t, st.db, `SELECT count(*) FROM meta WHERE key LIKE 'touched:%'`); n != 0 {
			t.Errorf("v14->v15 did not clear meta touched:* keys: count=%d", n)
		}
		if n := count(t, st.db, `SELECT count(*) FROM meta WHERE key = 'model_display:test'`); n != 1 {
			t.Errorf("v14->v15 wiped non-derived meta key: count=%d, want 1", n)
		}
		if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'stalev14token'`); n != 0 {
			t.Errorf("stale v14 chunks_fts row survived migration: %d", n)
		}
		if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
			t.Errorf("chunks_fts integrity-check after v14->v15: %v", err)
		}
		assertAllSixBehavioralTablesIntact(t, st.db, "conv-v14")
		var lastModel string
		var plannedGen int
		if err := st.db.QueryRow(`SELECT last_model, planned_compact_gen FROM session_meta WHERE conversation_id = 'conv-v14'`).Scan(&lastModel, &plannedGen); err != nil || lastModel != "test-model" || plannedGen != 3 {
			t.Fatalf("v14 session_meta values corrupted: (%q, %d), err=%v", lastModel, plannedGen, err)
		}
		_ = st.close()

		// Reconcile repo into upgraded v15 DB and verify AST-aligned headings.
		var out bytes.Buffer
		if err := Search(Options{Dir: root, Home: home, Words: []string{"Worker"}}, &out); err != nil {
			t.Fatalf("Search after v14->v15: %v", err)
		}
		if strings.Contains(out.String(), "rebuilt") {
			t.Fatalf("Search after v14->v15 unexpectedly rebuilt DB:\n%s", out.String())
		}
		db := openDB(t, root)
		defer db.Close()
		assertAllSixBehavioralTablesIntact(t, db, "conv-v14")
		for _, wantHeading := range []string{"pkg/svc.go :: Worker", "pkg/svc.go :: Worker.Run", "pkg/svc.go :: Helper"} {
			if n := count(t, db, `SELECT count(*) FROM chunks c JOIN files f ON f.oid = c.oid WHERE f.path = 'pkg/svc.go' AND c.heading = ?`, wantHeading); n != 1 {
				t.Errorf("missing AST-aligned chunk heading %q for pkg/svc.go (count=%d)", wantHeading, n)
			}
		}
		if n := count(t, db, `SELECT count(*) FROM chunks c JOIN files f ON f.oid = c.oid WHERE f.path = 'docs/notes.md' AND c.heading = 'Notes'`); n != 1 {
			t.Errorf("markdown chunk heading for docs/notes.md broken (count=%d, want 1)", n)
		}

		// Idempotent migrateV14ToV15 on already-v15 DB keeps newly reconciled chunks; wrong version fails closed.
		chunksBefore := count(t, db, `SELECT count(*) FROM chunks`)
		stV15 := &store{db: db, path: dbPath}
		if err := stV15.migrateV14ToV15(); err != nil {
			t.Fatalf("idempotent migrateV14ToV15 on v15: %v", err)
		}
		if got := count(t, db, `SELECT count(*) FROM chunks`); got != chunksBefore || chunksBefore == 0 {
			t.Errorf("idempotent migrateV14ToV15 altered chunks: before=%d after=%d", chunksBefore, got)
		}
		if _, err := db.Exec(`UPDATE meta SET value = '13' WHERE key = 'schema'`); err != nil {
			t.Fatal(err)
		}
		if err := stV15.migrateV14ToV15(); err == nil || !strings.Contains(err.Error(), "schema 13") {
			t.Fatalf("migrateV14ToV15 on v13 = %v, want staleSchemaError(13)", err)
		}
	})

	t.Run("v13_to_v14_to_v15_chained", func(t *testing.T) {
		root := newRepo(t)
		home := t.TempDir()
		writeFile(t, root, "pkg/chain.go", "package pkg\n\ntype Runner struct{}\n\nfunc (r *Runner) Execute() error {\n\treturn nil\n}\n\nfunc Bootstrap() {}\n")
		writeFile(t, root, "web/app.ts", "export class Greeter {\n  greet(name: string) {\n    return name\n  }\n}\n")
		commitAll(t, root, "seed chain")

		dbPath := projectDB(root)
		seedV14BehavioralAndDerivedDB(t, dbPath, root, "13", recent)

		// First verify openStore chains v13 -> '14' -> '15' and clears all derived index tables.
		var note bytes.Buffer
		st, err := openStore(dbPath, &note)
		if err != nil {
			t.Fatalf("openStore v13->v15: %v", err)
		}
		if strings.Contains(note.String(), "rebuilt") {
			t.Fatalf("v13->v14->v15 unexpectedly rebuilt DB: %s", note.String())
		}
		var schema string
		if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
			t.Fatalf("v13->v17 schema = %q, err=%v; want 17", schema, err)
		}
		for _, tbl := range []string{"chunks", "refs", "symbols", "sym_refs", "files", "blobs"} {
			if n := count(t, st.db, `SELECT count(*) FROM `+tbl); n != 0 {
				t.Errorf("v13->v15 did not clear derived table %s: count=%d, want 0", tbl, n)
			}
		}
		if n := count(t, st.db, `SELECT count(*) FROM meta WHERE key LIKE 'touched:%'`); n != 0 {
			t.Errorf("v13->v15 did not clear meta touched:* keys: count=%d", n)
		}
		if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'stalev13token'`); n != 0 {
			t.Errorf("stale v13 chunks_fts row survived chained upgrade: %d", n)
		}
		if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
			t.Errorf("chunks_fts integrity-check after v13->v15: %v", err)
		}
		assertAllSixBehavioralTablesIntact(t, st.db, "conv-v13")
		assertSessionMetaV14Defaults(t, st.db, "conv-v13")
		_ = st.close()

		// Reconcile into chained v15 DB and verify AST-aligned Go and TS chunk headings.
		var out bytes.Buffer
		if err := Search(Options{Dir: root, Home: home, Words: []string{"Execute"}}, &out); err != nil {
			t.Fatalf("Search on chained v15 DB: %v", err)
		}
		if strings.Contains(out.String(), "rebuilt") {
			t.Fatalf("Search after v13->v14->v15 unexpectedly rebuilt DB:\n%s", out.String())
		}
		db := openDB(t, root)
		defer db.Close()
		assertAllSixBehavioralTablesIntact(t, db, "conv-v13")
		assertSessionMetaV14Defaults(t, db, "conv-v13")
		for _, wantHeading := range []string{"pkg/chain.go :: Runner", "pkg/chain.go :: Runner.Execute", "pkg/chain.go :: Bootstrap"} {
			if n := count(t, db, `SELECT count(*) FROM chunks c JOIN files f ON f.oid = c.oid WHERE f.path = 'pkg/chain.go' AND c.heading = ?`, wantHeading); n != 1 {
				t.Errorf("missing AST-aligned chunk heading %q after v13->v14->v15 chain (count=%d)", wantHeading, n)
			}
		}
		if n := count(t, db, `SELECT count(*) FROM chunks c JOIN files f ON f.oid = c.oid WHERE f.path = 'web/app.ts' AND c.heading = 'web/app.ts :: Greeter.greet'`); n != 1 {
			t.Errorf("missing AST-aligned TS method heading 'web/app.ts :: Greeter.greet' (count=%d)", n)
		}
	})
}

func TestSchemaV15ToV16(t *testing.T) {
	t.Parallel()
	recent := time.Now().Unix() - 60

	t.Run("fresh_db_sets_incremental_auto_vacuum", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "fresh.db")
		st, err := openStore(dbPath, io.Discard)
		if err != nil {
			t.Fatalf("openStore fresh: %v", err)
		}
		defer st.close()
		var av int
		if err := st.db.QueryRow(`PRAGMA auto_vacuum`).Scan(&av); err != nil || av != 2 {
			t.Fatalf("fresh DB PRAGMA auto_vacuum = (%d, %v), want 2", av, err)
		}
		var schema string
		if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
			t.Fatalf("fresh DB schema = (%q, %v), want 17", schema, err)
		}
		if has, err := tableHasColumn(st.db, "session_meta", "updated_at"); err != nil || !has {
			t.Fatalf("fresh DB session_meta missing updated_at (has=%v, err=%v)", has, err)
		}
	})

	t.Run("v15_to_v16_instant_alter_preserves_derived_and_behavioral", func(t *testing.T) {
		t.Parallel()
		root := newRepo(t)
		dbPath := projectDB(root)
		seedV14BehavioralAndDerivedDB(t, dbPath, root, "15", recent)

		// Seed deleted pages in the v15 DB so PRAGMA freelist_count > 0 before openStore.
		rawV15, err := sql.Open("sqlite", dsn(dbPath))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawV15.Exec(`CREATE TABLE _freelist_seed(body TEXT)`); err != nil {
			t.Fatal(err)
		}
		pad := strings.Repeat("freelist-seed-", 80)
		for i := 0; i < 60; i++ {
			if _, err := rawV15.Exec(`INSERT INTO _freelist_seed(body) VALUES (?)`, pad); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := rawV15.Exec(`DROP TABLE _freelist_seed; PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
			t.Fatal(err)
		}
		var freelistBefore int
		if err := rawV15.QueryRow(`PRAGMA freelist_count`).Scan(&freelistBefore); err != nil || freelistBefore <= 0 {
			t.Fatalf("seeded v15 PRAGMA freelist_count = (%d, %v), want > 0", freelistBefore, err)
		}
		_ = rawV15.Close()

		var note bytes.Buffer
		st, err := openStore(dbPath, &note)
		if err != nil {
			t.Fatalf("openStore v15->v16: %v", err)
		}
		defer st.close()
		if strings.Contains(note.String(), "rebuilt") {
			t.Fatalf("v15->v16 unexpectedly rebuilt DB: %s", note.String())
		}
		var avAfter, freelistAfter int
		if err := st.db.QueryRow(`PRAGMA auto_vacuum`).Scan(&avAfter); err != nil || avAfter != 0 {
			t.Fatalf("v15->v16 openStore PRAGMA auto_vacuum = (%d, %v), want 0 (must not VACUUM on v15->v16)", avAfter, err)
		}
		if err := st.db.QueryRow(`PRAGMA freelist_count`).Scan(&freelistAfter); err != nil || freelistAfter <= 0 {
			t.Fatalf("v15->v16 openStore PRAGMA freelist_count = (%d, %v), want > 0 (proving no VACUUM ran)", freelistAfter, err)
		}
		var schema string
		if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
			t.Fatalf("v15->v17 schema = (%q, %v), want 17", schema, err)
		}
		if has, err := tableHasColumn(st.db, "session_meta", "updated_at"); err != nil || !has {
			t.Fatalf("v15->v16 missing session_meta.updated_at (has=%v, err=%v)", has, err)
		}
		if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'stalev15token'`); n != 0 {
			t.Fatalf("v15->v17 left stale pre-v17 chunks_fts rows: %d, want 0", n)
		}
		if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
			t.Fatalf("chunks_fts integrity-check after v15->v17: %v", err)
		}
		assertAllSixBehavioralTablesIntact(t, st.db, "conv-v15")
		var upd int64
		if err := st.db.QueryRow(`SELECT updated_at FROM session_meta WHERE conversation_id = 'conv-v15'`).Scan(&upd); err != nil || upd != 0 {
			t.Fatalf("legacy session_meta.updated_at = (%d, %v), want 0", upd, err)
		}
		if _, err := st.db.Exec(`UPDATE session_meta SET updated_at = ? WHERE conversation_id = 'conv-v15'`, recent); err != nil {
			t.Fatalf("update session_meta.updated_at: %v", err)
		}
		if err := st.migrateV15ToV16(); err != nil {
			t.Fatalf("idempotent migrateV15ToV16 on v16: %v", err)
		}
		if _, err := st.db.Exec(`UPDATE meta SET value = '14' WHERE key = 'schema'`); err != nil {
			t.Fatal(err)
		}
		if err := st.migrateV15ToV16(); err == nil || !strings.Contains(err.Error(), "schema 14") {
			t.Fatalf("migrateV15ToV16 on v14 = %v, want staleSchemaError(14)", err)
		}
	})
}

func stripV17CoChangeDDL(ddl string) string {
	var kept []string
	for _, line := range strings.Split(ddl, "\n") {
		if strings.Contains(line, "git_cochange") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func TestSchemaV16ToV17(t *testing.T) {
	t.Parallel()
	recent := time.Now().Unix() - 60
	assertV17Tables := func(t *testing.T, db *sql.DB) {
		t.Helper()
		for _, tbl := range []string{"git_cochange_files", "git_cochange", "git_cochange_state"} {
			if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl); n != 1 {
				t.Errorf("missing table %s", tbl)
			}
		}
		for _, idx := range []string{"git_cochange_a", "git_cochange_b"} {
			if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx); n != 1 {
				t.Errorf("missing index %s", idx)
			}
		}
	}

	t.Run("v16_to_v17_in_place", func(t *testing.T) {
		t.Parallel()
		root := newRepo(t)
		home := t.TempDir()
		writeFile(t, root, "pkg/svc.go", "package pkg\n\ntype Worker struct{}\n\nfunc (w *Worker) Run() error {\n\treturn Helper()\n}\n\nfunc Helper() error {\n\treturn nil\n}\n")
		commitAll(t, root, "seed svc for v16 upgrade")
		svcOID := strings.TrimSpace(gitT(t, root, "rev-parse", "HEAD:pkg/svc.go"))

		dbPath := projectDB(root)
		seedV14BehavioralAndDerivedDB(t, dbPath, root, "16", recent)
		rawDB, err := sql.Open("sqlite", dsn(dbPath))
		if err != nil {
			t.Fatal(err)
		}
		// Seed tracked pkg/svc.go blob + file row to simulate an already-indexed v16 DB.
		for _, stmt := range []string{
			fmt.Sprintf(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('%s', %d, 0, 11)`, svcOID, recent),
			fmt.Sprintf(`INSERT INTO files(project, path, oid, state) VALUES ('%s', 'pkg/svc.go', '%s', 'tracked')`, root, svcOID),
			`CREATE TABLE _fl(b TEXT)`,
		} {
			if _, err := rawDB.Exec(stmt); err != nil {
				t.Fatalf("seed v16 tracked/freelist (%s): %v", stmt, err)
			}
		}
		for range 120 {
			if _, err := rawDB.Exec(`INSERT INTO _fl(b) VALUES (?)`, strings.Repeat("v16-freelist-", 80)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := rawDB.Exec(`DROP TABLE _fl; PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
			t.Fatal(err)
		}
		_ = rawDB.Close()

		var note bytes.Buffer
		st, err := openStore(dbPath, &note)
		if err != nil {
			t.Fatalf("openStore v16->v17: %v", err)
		}
		if strings.Contains(note.String(), "rebuilt") {
			t.Fatalf("v16->v17 rebuilt DB: %s", note.String())
		}
		var schema string
		if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
			t.Fatalf("schema = (%q, %v), want 17", schema, err)
		}
		var freelist int
		if err := st.db.QueryRow(`PRAGMA freelist_count`).Scan(&freelist); err != nil || freelist <= 0 {
			t.Fatalf("freelist_count = (%d, %v), want > 0 (no VACUUM)", freelist, err)
		}
		assertAllSixBehavioralTablesIntact(t, st.db, "conv-v16")
		assertV17Tables(t, st.db)
		for _, tbl := range []string{"chunks", "refs", "symbols", "sym_refs", "files", "blobs"} {
			if n := count(t, st.db, `SELECT count(*) FROM `+tbl); n != 0 {
				t.Errorf("v16->v17 did not clear derived table %s: count=%d, want 0", tbl, n)
			}
		}
		if n := count(t, st.db, `SELECT count(*) FROM meta WHERE key LIKE 'touched:%' OR key LIKE 'git_warm_sig:%' OR key LIKE 'git_idx_head_sig:%'`); n != 0 {
			t.Errorf("v16->v17 did not clear derived meta keys: count=%d, want 0", n)
		}
		if n := count(t, st.db, `SELECT count(*) FROM meta WHERE key = 'model_display:test'`); n != 1 {
			t.Errorf("v16->v17 wiped non-derived meta key: count=%d, want 1", n)
		}
		if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'stalev16token'`); n != 0 {
			t.Errorf("v16->v17 left stale chunks_fts rows: %d", n)
		}
		if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
			t.Errorf("chunks_fts integrity-check after v16->v17: %v", err)
		}
		_ = st.close()

		// Post-upgrade Index() on unchanged tracked files must repopulate symbols and sym_refs
		// while preserving all 6 behavioral tables and keeping freelist_count > 0.
		var idxOut bytes.Buffer
		if err := Index(Options{Dir: root, Home: home}, &idxOut); err != nil {
			t.Fatalf("post-upgrade Index: %v", err)
		}
		if strings.Contains(idxOut.String(), "rebuilt") {
			t.Fatalf("post-upgrade Index rebuilt DB: %s", idxOut.String())
		}
		st, err = openStore(dbPath, io.Discard)
		if err != nil {
			t.Fatalf("reopen post-upgrade store: %v", err)
		}
		defer st.close()
		if n := count(t, st.db, `SELECT count(*) FROM symbols WHERE oid = ?`, svcOID); n < 3 {
			t.Fatalf("post-upgrade symbols count for unchanged pkg/svc.go = %d, want >= 3", n)
		}
		if n := count(t, st.db, `SELECT count(*) FROM sym_refs WHERE oid = ? AND from_sym = 'Worker.Run' AND to_name = 'Helper'`, svcOID); n != 1 {
			t.Fatalf("post-upgrade sym_refs Worker.Run->Helper count = %d, want 1", n)
		}
		assertAllSixBehavioralTablesIntact(t, st.db, "conv-v16")
		if err := st.db.QueryRow(`PRAGMA freelist_count`).Scan(&freelist); err != nil || freelist <= 0 {
			t.Fatalf("post-upgrade freelist_count = (%d, %v), want > 0", freelist, err)
		}

		// Idempotent on v17 and fail-closed on v15.
		symsBefore := count(t, st.db, `SELECT count(*) FROM symbols`)
		if err := st.migrateV16ToV17(); err != nil || count(t, st.db, `SELECT count(*) FROM symbols`) != symsBefore {
			t.Fatalf("idempotent migrateV16ToV17 failed: err=%v", err)
		}
		if _, err := st.db.Exec(`UPDATE meta SET value = '15' WHERE key = 'schema'`); err != nil {
			t.Fatal(err)
		}
		if err := st.migrateV16ToV17(); err == nil || !strings.Contains(err.Error(), "schema 15") {
			t.Fatalf("migrateV16ToV17 on v15 = %v, want staleSchemaError(15)", err)
		}
	})

	t.Run("v15_to_v16_to_v17_chained", func(t *testing.T) {
		t.Parallel()
		root := newRepo(t)
		dbPath := projectDB(root)
		seedV14BehavioralAndDerivedDB(t, dbPath, root, "15", recent)

		var note bytes.Buffer
		st, err := openStore(dbPath, &note)
		if err != nil {
			t.Fatalf("openStore v15->v17: %v", err)
		}
		defer st.close()
		if strings.Contains(note.String(), "rebuilt") {
			t.Fatalf("v15->v17 rebuilt DB: %s", note.String())
		}
		var schema string
		if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
			t.Fatalf("schema = (%q, %v), want 17", schema, err)
		}
		if has, err := tableHasColumn(st.db, "session_meta", "updated_at"); err != nil || !has {
			t.Fatalf("v15->v17 missing session_meta.updated_at")
		}
		assertAllSixBehavioralTablesIntact(t, st.db, "conv-v15")
		assertV17Tables(t, st.db)
		if count(t, st.db, `SELECT count(*) FROM symbols`) != 0 || count(t, st.db, `SELECT count(*) FROM sym_refs`) != 0 {
			t.Errorf("v15->v17 did not clear derived symbols/sym_refs")
		}
	})
}

func TestSearchDBBoundedGC(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "search.db")
	st, err := openStore(dbPath, io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()

	const day = int64(24 * 60 * 60)
	const now = int64(1_760_000_000)

	var schema string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "17" {
		t.Fatalf("fresh DB schema = %q, err=%v; want 17", schema, err)
	}
	if gcAge != day {
		t.Errorf("gcAge = %d, want %d (24h)", gcAge, day)
	}
	if gcCoActivitySentinelAge != day {
		t.Errorf("gcCoActivitySentinelAge = %d, want %d (24h)", gcCoActivitySentinelAge, day)
	}

	seedBlob := func(oid string, lastSeen int64, tok string, referenced bool) {
		t.Helper()
		for _, stmt := range []string{
			fmt.Sprintf(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES ('%s', %d, 0, 2)`, oid, lastSeen),
			fmt.Sprintf(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES ('%s', 1, 'a.go :: F', '%s', '%s')`, oid, tok, tok),
			fmt.Sprintf(`INSERT INTO refs(oid, line, target) VALUES ('%s', 1, 'ADR-100')`, oid),
			fmt.Sprintf(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES ('%s', 'F', '', 'func', 'pkg', 1, 2, 'func F()', 1, 'h')`, oid),
			fmt.Sprintf(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('%s', 'F', '', 'G', 'call', 'EXTRACTED', 1.0, 1)`, oid),
		} {
			if _, err := st.db.Exec(stmt); err != nil {
				t.Fatalf("seed blob %s (%s): %v", oid, stmt, err)
			}
		}
		if referenced {
			if _, err := st.db.Exec(`INSERT INTO files(project, path, oid, state) VALUES ('/proj', 'live.go', ?, 'tracked')`, oid); err != nil {
				t.Fatalf("seed file for %s: %v", oid, err)
			}
		}
	}

	seedBlob("orphan_old", now-day-1, "orphanoldtoken", false)
	seedBlob("orphan_boundary", now-day, "orphanboundarytoken", false)
	seedBlob("orphan_fresh", now-day+60, "orphanfreshtoken", false)
	seedBlob("ref_old", now-30*day, "refoldtoken", true)

	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-old', 0, '/p/old.go', 1, 10, 's1', 1, 1, %d)`, now-14*day-1),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-boundary', 0, '/p/b.go', 1, 10, 's2', 1, 1, %d)`, now-14*day),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-fresh', 0, '/p/new.go', 1, 10, 's3', 1, 1, %d)`, now-14*day+60),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-normal-2d', 0, '/p/2d.go', 1, 10, 's2d', 1, 1, %d)`, now-2*day),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-mod-2d', 0, '/p/mod2d.go', -1, -1, '', 1, 1, %d)`, now-2*day),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-sentinel-old', -1, 'co_read:a.go'||char(0)||'b.go', -2, -2, '', 0, 1, %d)`, now-day-1),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-sentinel-boundary', -1, 'co_read:a.go'||char(0)||'b.go', -2, -2, '', 0, 1, %d)`, now-day),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('rl-sentinel-fresh', -1, 'co_read:a.go'||char(0)||'b.go', -2, -2, '', 0, 1, %d)`, now-day+60),
		fmt.Sprintf(`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('rls-old', 1, 4, %d)`, now-14*day-1),
		fmt.Sprintf(`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('rls-boundary', 1, 2, %d)`, now-14*day),
		fmt.Sprintf(`INSERT INTO read_ledger_stats(conversation_id, turn_num, saved_count, updated_at) VALUES ('rls-fresh', 1, 2, %d)`, now-14*day+60),
		fmt.Sprintf(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('wd-old', 'tc1', 'read_file', 'h1', 0, %d)`, now-14*day-1),
		fmt.Sprintf(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('wd-boundary', 'tc2', 'read_file', 'h2', 0, %d)`, now-14*day),
		fmt.Sprintf(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('wd-fresh', 'tc3', 'read_file', 'h3', 0, %d)`, now-14*day+60),
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('vh-old', 1, 'TASK', 'PASS_THROUGH', 85, 'p', '', '', '', '', '', %d)`, now-30*day-1),
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('vh-fresh', 1, 'TASK', 'PASS_THROUGH', 85, 'p', '', '', '', '', '', %d)`, now-30*day),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-old-upd', 1, 1000, 2, 250, %d, %d)`, now-30*day-1, now-30*day-1),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-recent-planned', 1, 1000, 2, 250, %d, %d)`, now-5*day, now-30*day-1),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-recent-planned-legacy', 1, 1000, 2, 250, %d, 0)`, now-5*day),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-old-legacy', 1, 1000, 2, 250, %d, 0)`, now-30*day-1),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-pinned-vh', 1, 1000, 2, 250, 0, %d)`, now-40*day),
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('sm-pinned-vh', 1, 'TASK', 'PASS_THROUGH', 85, 'p', '', '', '', '', '', %d)`, now-5*day),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-pinned-rl', 1, 1000, 2, 250, 0, %d)`, now-40*day),
		fmt.Sprintf(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('sm-pinned-rl', 0, '/p/keep.go', 1, 10, 'sk', 1, 1, %d)`, now-5*day),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-pinned-wd', 1, 1000, 2, 250, 0, %d)`, now-40*day),
		fmt.Sprintf(`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts) VALUES ('sm-pinned-wd', 'tc-keep', 'read_file', 'hk', 0, %d)`, now-5*day),
		fmt.Sprintf(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_at, updated_at) VALUES ('sm-fresh', 1, 1000, 2, 250, 0, %d)`, now-30*day),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('weak-old.go', 'b.go', 'co_modified', 2, %d)`, now-90*day-1),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('weak-boundary.go', 'b.go', 'co_modified', 2, %d)`, now-90*day),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('strong-95d.go', 'b.go', 'co_modified', 3, %d)`, now-95*day),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('strong-old.go', 'b.go', 'co_modified', 99, %d)`, now-180*day-1),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('strong-boundary.go', 'b.go', 'co_modified', 3, %d)`, now-180*day),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('.agents/scratch/legacy.txt', 'b.go', 'co_modified', 12, %d)`, now-60),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('b.go', '.git/HEAD', 'co_read', 12, %d)`, now-60),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('web/node_modules/pkg/index.js', 'b.go', 'co_modified', 12, %d)`, now-60),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('.agents/scratchpad.md', 'b.go', 'co_modified', 12, %d)`, now-60),
		fmt.Sprintf(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('nodeXmodules/x.js', 'b.go', 'co_modified', 12, %d)`, now-60),
	} {
		if _, err := st.db.Exec(stmt); err != nil {
			t.Fatalf("seed behavioral (%s): %v", stmt, err)
		}
	}

	if err := st.gc(now); err != nil {
		t.Fatalf("st.gc(now): %v", err)
	}

	for _, tbl := range []string{"blobs", "chunks", "refs", "symbols", "sym_refs"} {
		if n := count(t, st.db, `SELECT count(*) FROM `+tbl+` WHERE oid = 'orphan_old'`); n != 0 {
			t.Errorf("> 24h orphan blob survived in %s: count=%d, want 0", tbl, n)
		}
	}
	if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'orphanoldtoken'`); n != 0 {
		t.Errorf("> 24h orphan blob survived in chunks_fts: count=%d", n)
	}

	for _, tc := range []struct{ oid, tok string }{
		{"orphan_boundary", "orphanboundarytoken"},
		{"orphan_fresh", "orphanfreshtoken"},
		{"ref_old", "refoldtoken"},
	} {
		for _, tbl := range []string{"blobs", "chunks", "refs", "symbols", "sym_refs"} {
			if n := count(t, st.db, `SELECT count(*) FROM `+tbl+` WHERE oid = ?`, tc.oid); n != 1 {
				t.Errorf("%s unexpectedly pruned from %s: count=%d, want 1", tc.oid, tbl, n)
			}
		}
		if n := count(t, st.db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH ?`, tc.tok); n != 1 {
			t.Errorf("%s unexpectedly pruned from chunks_fts: count=%d, want 1", tc.oid, n)
		}
	}
	if _, err := st.db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("chunks_fts integrity-check after gc: %v", err)
	}

	for _, tc := range []struct {
		tbl, col, id string
		want         int
	}{
		{"read_ledger", "conversation_id", "rl-old", 0},
		{"read_ledger", "conversation_id", "rl-boundary", 1},
		{"read_ledger", "conversation_id", "rl-fresh", 1},
		{"read_ledger", "conversation_id", "rl-normal-2d", 1},
		{"read_ledger", "conversation_id", "rl-mod-2d", 1},
		{"read_ledger", "conversation_id", "rl-sentinel-old", 0},
		{"read_ledger", "conversation_id", "rl-sentinel-boundary", 1},
		{"read_ledger", "conversation_id", "rl-sentinel-fresh", 1},
		{"read_ledger_stats", "conversation_id", "rls-old", 0},
		{"read_ledger_stats", "conversation_id", "rls-boundary", 1},
		{"read_ledger_stats", "conversation_id", "rls-fresh", 1},
		{"watchdog_ring", "conversation_id", "wd-old", 0},
		{"watchdog_ring", "conversation_id", "wd-boundary", 1},
		{"watchdog_ring", "conversation_id", "wd-fresh", 1},
		{"vet_history", "conversation_id", "vh-old", 0},
		{"vet_history", "conversation_id", "vh-fresh", 1},
		{"session_meta", "conversation_id", "sm-old-upd", 0},
		{"session_meta", "conversation_id", "sm-recent-planned", 1},
		{"session_meta", "conversation_id", "sm-recent-planned-legacy", 1},
		{"session_meta", "conversation_id", "sm-old-legacy", 0},
		{"session_meta", "conversation_id", "sm-pinned-vh", 1},
		{"session_meta", "conversation_id", "sm-pinned-rl", 1},
		{"session_meta", "conversation_id", "sm-pinned-wd", 1},
		{"session_meta", "conversation_id", "sm-fresh", 1},
		{"co_activity", "file_a", "weak-old.go", 0},
		{"co_activity", "file_a", "weak-boundary.go", 1},
		{"co_activity", "file_a", "strong-95d.go", 1},
		{"co_activity", "file_a", "strong-old.go", 0},
		{"co_activity", "file_a", "strong-boundary.go", 1},
		{"co_activity", "file_a", ".agents/scratch/legacy.txt", 0},
		{"co_activity", "file_b", ".git/HEAD", 0},
		{"co_activity", "file_a", "web/node_modules/pkg/index.js", 0},
		{"co_activity", "file_a", ".agents/scratchpad.md", 1},
		{"co_activity", "file_a", "nodeXmodules/x.js", 1},
	} {
		if n := count(t, st.db, `SELECT count(*) FROM `+tc.tbl+` WHERE `+tc.col+` = ?`, tc.id); n != tc.want {
			t.Errorf("%s[%s=%q] count = %d, want %d", tc.tbl, tc.col, tc.id, n, tc.want)
		}
	}
}
