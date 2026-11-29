package ingest

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func execSQLFileT(t *testing.T, dbPath string, stmts ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestSyncSessionCompactionEventsAndSupersede(t *testing.T) {
	t.Parallel()

	// 1. Pre-v14 search.db (missing planned_compactions / emergency_compactions) and missing table skip cleanly.
	mdb := openTestMetricsIngestDB(t)
	defer mdb.Close()
	deps := Deps{DB: mdb, StorePath: filepath.Join(t.TempDir(), "metrics.db")}

	noTablePath := filepath.Join(t.TempDir(), "notable.db")
	execSQLFileT(t, noTablePath, `CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT)`)
	noTableDB, err := sql.Open("sqlite", sqliteutil.DSN(noTablePath))
	if err != nil {
		t.Fatal(err)
	}
	defer noTableDB.Close()
	if err := deps.syncSessionCompactionEvents(noTableDB); err != nil {
		t.Fatalf("missing session_meta returned error: %v", err)
	}

	preV14Path := filepath.Join(t.TempDir(), "prev14.db")
	execSQLFileT(t, preV14Path,
		`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT)`,
		`INSERT INTO session_meta VALUES ('S1', 2)`,
	)
	preV14DB, err := sql.Open("sqlite", sqliteutil.DSN(preV14Path))
	if err != nil {
		t.Fatal(err)
	}
	defer preV14DB.Close()
	if err := deps.syncSessionCompactionEvents(preV14DB); err != nil {
		t.Fatalf("pre-v14 session_meta returned error: %v", err)
	}

	// 2. Seed agy_step:% fallback events in metrics.db, then sync v14 search.db.
	for _, q := range []string{
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S1', 100, 'compaction_emergency', 'agy_step:4', '1')`,
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S1', 200, 'compaction_planned', 'agy_step:9', '1')`,
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S2', 300, 'compaction_planned', 'agy_step:2', '1')`,
	} {
		if _, err := mdb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	v14Path := filepath.Join(t.TempDir(), "v14.db")
	execSQLFileT(t, v14Path,
		`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0, planned_compact_at INT DEFAULT 0)`,
		`INSERT INTO session_meta VALUES ('S1', 2, 0, 1791453600)`,
		`INSERT INTO session_meta VALUES ('S3', 1, 3, 1791453700)`,
		`INSERT INTO session_meta VALUES ('S2', 0, 0, 0)`,
	)
	v14DB, err := sql.Open("sqlite", sqliteutil.DSN(v14Path))
	if err != nil {
		t.Fatal(err)
	}
	defer v14DB.Close()
	if err := deps.syncSessionCompactionEvents(v14DB); err != nil {
		t.Fatalf("v14 syncSessionCompactionEvents: %v", err)
	}

	assertEventVal := func(sid, kind, ref, want string, wantPresent bool) {
		t.Helper()
		var val string
		err := mdb.QueryRow(`SELECT value FROM events WHERE session_id = ? AND kind = ? AND ref = ?`, sid, kind, ref).Scan(&val)
		if wantPresent {
			if err != nil || val != want {
				t.Errorf("event (%s,%s,%s) = (%q, %v), want (%q, nil)", sid, kind, ref, val, err, want)
			}
			return
		}
		if err != sql.ErrNoRows {
			t.Errorf("event (%s,%s,%s) = (%q, %v), want absent", sid, kind, ref, val, err)
		}
	}

	// S1: agy_step:% rows (both planned and emergency) deleted; search_db planned=2 upserted.
	assertEventVal("S1", "compaction_planned", "search_db", "2", true)
	assertEventVal("S1", "compaction_emergency", "search_db", "", false)
	assertEventVal("S1", "compaction_emergency", "agy_step:4", "", false)
	assertEventVal("S1", "compaction_planned", "agy_step:9", "", false)

	// S2: (0,0) in search.db preserves fallback agy_step:2.
	assertEventVal("S2", "compaction_planned", "agy_step:2", "1", true)

	// S3: both planned and emergency upserted.
	assertEventVal("S3", "compaction_planned", "search_db", "1", true)
	assertEventVal("S3", "compaction_emergency", "search_db", "3", true)
}

func TestSyncSessionCompactionEventsAtomicTxRollback(t *testing.T) {
	t.Parallel()
	mdb := openTestMetricsIngestDB(t)
	defer mdb.Close()
	if _, err := mdb.Exec(`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S1', 100, 'compaction_emergency', 'agy_step:1', '1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := mdb.Exec(`CREATE TRIGGER abort_s3 BEFORE INSERT ON events WHEN NEW.session_id = 'S3' BEGIN SELECT RAISE(ABORT, 'boom_tx'); END;`); err != nil {
		t.Fatal(err)
	}
	sdbPath := filepath.Join(t.TempDir(), "v14.db")
	execSQLFileT(t, sdbPath,
		`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0)`,
		`INSERT INTO session_meta VALUES ('S1', 2, 0)`,
		`INSERT INTO session_meta VALUES ('S3', 1, 1)`,
	)
	sdb, err := sql.Open("sqlite", sqliteutil.DSN(sdbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()

	deps := Deps{DB: mdb, StorePath: filepath.Join(t.TempDir(), "metrics.db")}
	if err := deps.syncSessionCompactionEvents(sdb); err == nil {
		t.Fatal("expected trigger error, got nil")
	}
	var val string
	if err := mdb.QueryRow(`SELECT value FROM events WHERE session_id = 'S1' AND kind = 'compaction_emergency' AND ref = 'agy_step:1'`).Scan(&val); err != nil || val != "1" {
		t.Fatalf("failed tx did not roll back S1 agy_step:1 deletion: val=%q err=%v", val, err)
	}
	var cnt int
	if err := mdb.QueryRow(`SELECT count(*) FROM events WHERE ref = 'search_db'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("failed tx left partial search_db rows: cnt=%d err=%v", cnt, err)
	}
}

func TestSyncProjectSearchDBRunsCompactionSyncWhenVetHistoryUnchanged(t *testing.T) {
	t.Parallel()
	mdb := openTestMetricsIngestDB(t)
	defer mdb.Close()

	root := filepath.Join(t.TempDir(), "proj")
	sdb := filepath.Join(root, ".agents", "scratch", "search.db")
	execSQLFileT(t, sdb,
		`CREATE TABLE vet_history(conversation_id TEXT, turn_num INT, intent TEXT, gate TEXT, score INT, raw_prompt TEXT, suggested_skills TEXT, pivot_files TEXT, created_at INT)`,
		`CREATE TABLE read_ledger_stats(conversation_id TEXT, turn_num INT, saved_count INT)`,
		`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0)`,
		`INSERT INTO vet_history VALUES ('S1', 1, 'TASK', 'PROCEED', 85, 'p', '', '', 100)`,
		`INSERT INTO session_meta VALUES ('S1', 0, 0)`,
	)
	if _, err := mdb.Exec(`INSERT INTO sessions(id, vendor, project_root) VALUES ('S1', 'agy', ?)`, root); err != nil {
		t.Fatal(err)
	}
	if _, err := mdb.Exec(`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S1', 100, 'compaction_emergency', 'agy_step:2', '1')`); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	deps := Deps{DB: mdb, StorePath: filepath.Join(t.TempDir(), "metrics.db")}
	deps.ingestSecondBrain(home, nil)

	// Unchanged vet_history & (0,0) compaction counts: fallback still intact.
	var agyCnt int
	if err := mdb.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'S1' AND ref = 'agy_step:2'`).Scan(&agyCnt); err != nil || agyCnt != 1 {
		t.Fatalf("expected fallback preserved when search.db has 0/0, got %d (err=%v)", agyCnt, err)
	}

	// Update ONLY session_meta compaction counts (vet_history untouched), advance mtime.
	execSQLFileT(t, sdb, `UPDATE session_meta SET planned_compactions = 2, emergency_compactions = 1 WHERE conversation_id = 'S1'`)
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(sdb, future, future); err != nil {
		t.Fatal(err)
	}
	deps.ingestSecondBrain(home, nil)

	var pVal, eVal string
	if err := mdb.QueryRow(`SELECT value FROM events WHERE session_id = 'S1' AND kind = 'compaction_planned' AND ref = 'search_db'`).Scan(&pVal); err != nil || pVal != "2" {
		t.Fatalf("compaction_planned search_db = (%q, %v), want '2'", pVal, err)
	}
	if err := mdb.QueryRow(`SELECT value FROM events WHERE session_id = 'S1' AND kind = 'compaction_emergency' AND ref = 'search_db'`).Scan(&eVal); err != nil || eVal != "1" {
		t.Fatalf("compaction_emergency search_db = (%q, %v), want '1'", eVal, err)
	}
	if err := mdb.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'S1' AND ref LIKE 'agy_step:%'`).Scan(&agyCnt); err != nil || agyCnt != 0 {
		t.Fatalf("agy_step fallback was not superseded: cnt=%d err=%v", agyCnt, err)
	}
}
