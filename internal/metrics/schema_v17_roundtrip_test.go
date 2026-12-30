package metrics

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const v17RoundTripRepoID = "git:github.com/org/roundtrip"

func TestSchemaV16ToV17DoubleImportRoundTrip(t *testing.T) {
	t.Parallel()
	if SchemaVersion() < 17 {
		t.Fatalf("SchemaVersion() = %d, want >= 17", SchemaVersion())
	}

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	dbPath := filepath.Join(t.TempDir(), "metrics.db")
	seedV16MetricsFixture(t, dbPath, now)

	// Open migrates v16 -> v17 while preserving legacy ERROR & unclassified FAIL rows.
	s17 := openT(t, dbPath)
	assertV17MigratedStore(t, s17)
	assertV17InvalidFailureCausesRejected(t, s17, now.UnixMilli())

	// Export sanitized state from the migrated v17 store.
	exp, err := ExportSanitizedState(s17, v17RoundTripRepoID, time.Time{})
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	assertV17SanitizedExport(t, exp)

	// BUG-011: re-importing into the migrated store itself must deduplicate legacy ERROR rows.
	selfCounts, err := ImportSanitizedState(s17, exp, false)
	if err != nil {
		t.Fatalf("re-import into migrated store: %v", err)
	}
	if selfCounts.Inserted != 0 || selfCounts.Updated != 0 || selfCounts.Skipped != 7 {
		t.Fatalf("migrated self re-import = %+v, want Inserted=0 Updated=0 Skipped=7", selfCounts)
	}
	assertMetricsRowCounts(t, s17, 1, 2, 1, 3)

	// Double-import into a fresh destination store: 1st inserts all 7, 2nd inserts 0.
	dest := openT(t, filepath.Join(t.TempDir(), "dest.db"))
	assertDoubleImportIdempotent(t, dest, exp)
}

func seedV16MetricsFixture(t *testing.T, dbPath string, now time.Time) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open v16: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatalf("create meta: %v", err)
	}
	for i := 0; i < 16; i++ {
		if _, err := db.Exec(migrations[i]); err != nil {
			t.Fatalf("apply migration %d: %v", i+1, err)
		}
	}
	for _, kv := range [][2]string{{"schema", "16"}, {"salt", "v16testsalt0001"}} {
		if _, err := db.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, kv[0], kv[1]); err != nil {
			t.Fatalf("seed meta %s: %v", kv[0], err)
		}
	}
	if _, err := db.Exec(`SELECT failure_cause FROM judge_verdicts`); err == nil {
		t.Fatalf("v16 fixture unexpectedly has failure_cause column")
	}
	insertV16FixtureRows(t, db, now.UnixMilli())
}

func insertV16FixtureRows(t *testing.T, db *sql.DB, ts int64) {
	t.Helper()
	stmts := []struct {
		query string
		args  []any
	}{
		{
			`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, started_at, ended_at) VALUES (?, 'agy', '/workspace/roundtrip', ?, 'gemini-4-neon-high', 'pass', ?, ?)`,
			[]any{"sess-v16-1", v17RoundTripRepoID, ts, ts + 5000},
		},
		{
			`INSERT INTO steps(session_id, ext_id, ts, kind, tool, skill, tok_in, cmd_hash) VALUES ('sess-v16-1', 'sess-v16-1:1', ?, 'tool', 'read_file', 'golang', 420, 'deadbeef00001111')`,
			[]any{ts + 100},
		},
		{
			`INSERT INTO steps(session_id, ext_id, ts, kind, tool, skill, tok_in, cmd_hash) VALUES ('sess-v16-1', 'sess-v16-1:2', ?, 'tool', 'run_command', 'golang', 640, 'deadbeef00002222')`,
			[]any{ts + 200},
		},
		{
			`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('sess-v16-1', ?, 'commit', 'abc1234', 'ok')`,
			[]any{ts + 300},
		},
		{
			`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, '/workspace/roundtrip', ?, 'work/v16-err', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-v16-1', '', 'hash-v16-err', 'ERROR', 'single')`,
			[]any{ts + 400, v17RoundTripRepoID},
		},
		{
			`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, '/workspace/roundtrip', ?, 'work/v16-fail-unclass', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-v16-1', '', 'hash-v16-fail', 'FAIL', 'single')`,
			[]any{ts + 500, v17RoundTripRepoID},
		},
		{
			`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, '/workspace/roundtrip', ?, 'work/v16-ok', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-v16-1', '', 'hash-v16-ok', 'PASS', 'single')`,
			[]any{ts + 600, v17RoundTripRepoID},
		},
	}
	for i, st := range stmts {
		if _, err := db.Exec(st.query, st.args...); err != nil {
			t.Fatalf("seed v16 stmt[%d]: %v", i, err)
		}
	}
}

func assertV17MigratedStore(t *testing.T, s *Store) {
	t.Helper()
	wantSchema := strconv.Itoa(SchemaVersion())
	if got := s.meta(t, "schema"); got != wantSchema {
		t.Fatalf("migrated schema = %q, want %q", got, wantSchema)
	}
	assertMetricsRowCounts(t, s, 1, 2, 1, 3)

	rows, err := s.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("JudgeVerdicts after migration: %v", err)
	}
	gotCause := map[string]string{}
	for _, r := range rows {
		gotCause[r.CriterionHash] = r.FailureCause
	}
	// Migration 17 leaves legacy pre-v17 rows unbackfilled (empty failure_cause).
	for _, h := range []string{"hash-v16-err", "hash-v16-fail", "hash-v16-ok"} {
		cause, ok := gotCause[h]
		if !ok || cause != "" {
			t.Fatalf("migrated verdict %s = (present=%v, cause=%q), want empty default", h, ok, cause)
		}
	}
}

func assertV17InvalidFailureCausesRejected(t *testing.T, s *Store, ts int64) {
	t.Helper()
	badRows := []JudgeVerdictRow{
		{TS: ts + 700, RepoID: v17RoundTripRepoID, Model: "claude-opus-5-5-high", CriterionHash: "bad-pass", Verdict: "PASS", FailureCause: FailureCauseSemantic},
		{TS: ts + 701, RepoID: v17RoundTripRepoID, Model: "claude-opus-5-5-high", CriterionHash: "bad-err", Verdict: "ERROR", FailureCause: FailureCauseSemantic},
		{TS: ts + 702, RepoID: v17RoundTripRepoID, Model: "claude-opus-5-5-high", CriterionHash: "bad-fail", Verdict: "FAIL", FailureCause: "unknown_cause"},
	}
	for _, bad := range badRows {
		if err := s.RecordJudgeVerdict(bad); err == nil {
			t.Errorf("RecordJudgeVerdict unexpectedly accepted invalid row %+v", bad)
		}
	}
}

func assertV17SanitizedExport(t *testing.T, exp SanitizedMetricsExport) {
	t.Helper()
	if exp.Schema != SchemaVersion() {
		t.Fatalf("exp.Schema = %d, want %d", exp.Schema, SchemaVersion())
	}
	if len(exp.Sessions) != 1 || len(exp.Steps) != 2 || len(exp.Events) != 1 || len(exp.JudgeVerdicts) != 3 {
		t.Fatalf("export counts = (sess=%d steps=%d events=%d verdicts=%d), want (1, 2, 1, 3)",
			len(exp.Sessions), len(exp.Steps), len(exp.Events), len(exp.JudgeVerdicts))
	}
	blob, err := json.Marshal(exp)
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}
	for _, leak := range []string{"/workspace/roundtrip", "deadbeef00001111", "deadbeef00002222", "v16testsalt0001"} {
		if strings.Contains(string(blob), leak) {
			t.Errorf("sanitized export leaked %q", leak)
		}
	}
}

func assertDoubleImportIdempotent(t *testing.T, dest *Store, exp SanitizedMetricsExport) {
	t.Helper()
	c1, err := ImportSanitizedState(dest, exp, false)
	if err != nil {
		t.Fatalf("1st ImportSanitizedState: %v", err)
	}
	if c1.Sessions != 1 || c1.Steps != 2 || c1.Events != 1 || c1.JudgeVerdicts != 3 || c1.Inserted != 7 || c1.Updated != 0 || c1.Skipped != 0 {
		t.Fatalf("1st import counts = %+v, want sess=1 steps=2 events=1 verdicts=3 inserted=7 updated=0 skipped=0", c1)
	}
	assertMetricsRowCounts(t, dest, 1, 2, 1, 3)

	c2, err := ImportSanitizedState(dest, exp, false)
	if err != nil {
		t.Fatalf("2nd ImportSanitizedState: %v", err)
	}
	if c2.Sessions != 0 || c2.Steps != 0 || c2.Events != 0 || c2.JudgeVerdicts != 0 || c2.Inserted != 0 || c2.Updated != 0 || c2.Skipped != 7 {
		t.Fatalf("2nd import counts = %+v, want all 0 inserted/updated and skipped=7", c2)
	}
	assertMetricsRowCounts(t, dest, 1, 2, 1, 3)
	assertImportedVerdictCauses(t, dest)

	// Must-fail: newer schema export is refused without mutating dest.
	future := exp
	future.Schema = SchemaVersion() + 1
	if _, err := ImportSanitizedState(dest, future, false); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("future schema import err = %v, want ErrNewerSchema", err)
	}
}

func assertImportedVerdictCauses(t *testing.T, dest *Store) {
	t.Helper()
	rows, err := dest.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("dest.JudgeVerdicts: %v", err)
	}
	want := map[string]struct{ verdict, cause string }{
		"hash-v16-err":  {"ERROR", FailureCauseSchemaTransport},
		"hash-v16-fail": {"FAIL", ""},
		"hash-v16-ok":   {"PASS", ""},
	}
	if len(rows) != len(want) {
		t.Fatalf("dest verdict count = %d, want %d", len(rows), len(want))
	}
	for _, r := range rows {
		w, ok := want[r.CriterionHash]
		if !ok {
			t.Fatalf("unexpected verdict row: %+v", r)
		}
		if r.Verdict != w.verdict || r.FailureCause != w.cause {
			t.Errorf("verdict %s = (%q, %q), want (%q, %q)", r.CriterionHash, r.Verdict, r.FailureCause, w.verdict, w.cause)
		}
	}
}

func assertMetricsRowCounts(t *testing.T, s *Store, wantSess, wantSteps, wantEvents, wantVerdicts int) {
	t.Helper()
	checks := []struct {
		table string
		want  int
	}{
		{"sessions", wantSess},
		{"steps", wantSteps},
		{"events", wantEvents},
		{"judge_verdicts", wantVerdicts},
	}
	for _, ch := range checks {
		var got int
		if err := s.db.QueryRow(`SELECT count(*) FROM ` + ch.table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", ch.table, err)
		}
		if got != ch.want {
			t.Fatalf("table %s count = %d, want %d", ch.table, got, ch.want)
		}
	}
}
