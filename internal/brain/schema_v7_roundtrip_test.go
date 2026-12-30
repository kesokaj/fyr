package brain

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

const v7RoundTripRepoID = "git:github.com/org/v7roundtrip"

type v6SeedRecord struct {
	scope, repoID, id, kind, status, date, title, body, project, provenance, memoryKind string
	validity                                                                            float64
}

func TestSchemaV6ToV7DoubleImportRoundTrip(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	git(t, dir, "remote", "add", "origin", "https://github.com/org/v7roundtrip.git")
	scope, _ := scopeAndTop(dir)
	if got := ResolveRepoID(scope); got != v7RoundTripRepoID {
		t.Fatalf("ResolveRepoID = %q, want %q", got, v7RoundTripRepoID)
	}

	srcHome := t.TempDir()
	dbPath := seedV6BrainRoundTripFixture(t, srcHome, scope)
	srcOpts := opts(dir, srcHome)

	// Migrate v6 -> v7 (activity_log) and verify schema version + row survival.
	assertV6ToV7MigrationAndSurvival(t, srcHome, dbPath, srcOpts)

	// Export trail via brain.Export and verify PRD.md R7/R8 exclusion boundaries.
	assertV7TrailExportExcludesPrivateData(t, dir, srcOpts)

	// Re-import exported trail records TWICE into a fresh destination via Sync.
	assertDoubleTrailSyncIdempotent(t, dir)

	// Re-import state trail records TWICE into a fresh destination via ImportStateRecords.
	assertDoubleStateImportIdempotent(t, srcHome)
}

func seedV6BrainRoundTripFixture(t *testing.T, home, scope string) string {
	t.Helper()
	p := Path(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatalf("sql.Open v6 brain: %v", err)
	}
	defer db.Close()

	for i := 0; i < 6; i++ {
		if _, err := db.Exec(migrations[i]); err != nil {
			t.Fatalf("brain migration %d: %v", i+1, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatalf("set user_version=6: %v", err)
	}
	if _, err := db.Exec(`SELECT count(*) FROM activity_log`); err == nil {
		t.Fatalf("v6 fixture unexpectedly has activity_log table")
	}

	ts := fixed.UTC().Format(time.RFC3339)
	for _, r := range v6FixtureRecords(scope) {
		if _, err := db.Exec(`INSERT INTO records(scope, repo_id, id, kind, status, date, title, body, project, provenance, memory_kind, validity, verified_at, updated)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.scope, r.repoID, r.id, r.kind, r.status, r.date, r.title, r.body, r.project, r.provenance, r.memoryKind, r.validity, ts, ts); err != nil {
			t.Fatalf("seed v6 record %s: %v", r.id, err)
		}
	}
	insertV6SIMRows(t, db, scope, ts)
	return p
}

func v6FixtureRecords(scope string) []v6SeedRecord {
	const d = "2026-12-20"
	return []v6SeedRecord{
		{scope, v7RoundTripRepoID, "PLAN-2026-12-20-1000-v6-rollout", "plan", "open", d, "V6 rollout plan", "- [ ] ship v7 migration", "", "", "", 1.0},
		{scope, v7RoundTripRepoID, "ADR-001", "adr", "accepted", d, "Store activity log in SQLite", "Decided to move activity log to brain.db.", "", "", "", 1.0},
		{scope, v7RoundTripRepoID, "BUG-001", "bug", "graduated", d, "Legacy v6 export edge case", "Pinned by round-trip test.", "", "", "", 1.0},
		{scope, v7RoundTripRepoID, "HANDOFF-2026-12-20-1200-v6-close", "handoff", "", d, "V6 handoff checkpoint", "All v6 checks green.", "", "", "", 1.0},
		{scope, v7RoundTripRepoID, "SPEC-demo-contract", "spec", "current", d, "Demo surface contract", "## Invariants\nTrail stays portable.", "", "", "", 1.0},
		{scope, v7RoundTripRepoID, "TEST-2026-12-20-1100-v6-verify", "testing", "closed", d, "V6 verification report", "PASS across unit suite.", "", "", "", 1.0},
		{scope, v7RoundTripRepoID, "CHANGE-2026-12-20-1300-v6-release", "change", "closed", d, "V6 release notes", "Shipped v6 schema.", "", "", "", 1.0},
		// Non-trail records: project memory, global proposal, global memory, global feedback.
		{scope, v7RoundTripRepoID, "MEMORY-project-rule", "memory", "closed", d, "Project local rule", "type: procedural\n\nKeep private project memory out of trail.", "", "operator", "procedural", 1.0},
		{"", v7RoundTripRepoID, "PROPOSAL-2026-12-20-1400-tighten-skill", "proposal", "queued", d, "Tighten skill phrasing", "Target: harness\nPrivate global proposal body.", scope, "", "", 1.0},
		{"", "", "MEMORY-global-pref", "memory", "closed", d, "Global operator preference", "type: semantic\n\nPrivate global memory body.", "", "derived", "semantic", 0.55},
		{"", v7RoundTripRepoID, "FEEDBACK-2026-12-20-1410-concise", "feedback", "closed", d, "Keep replies concise", "Private global feedback body.", scope, "operator", "", 1.0},
	}
}

func insertV6SIMRows(t *testing.T, db *sql.DB, scope, ts string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO sim_problems(id, root_cause, norm_root_cause, status, provenance, opened_at, updated_at)
		VALUES ('SIM-P001', 'v6 sim root cause', 'v6 sim root cause', 'active', 'derived', ?, ?)`, ts, ts); err != nil {
		t.Fatalf("seed v6 sim_problems: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sim_attempts(problem_id, source_kind, proposal_id, project_scope, what, cue, attribution, diff_sig, created_at, updated_at)
		VALUES ('SIM-P001', 'proposal', 'PROPOSAL-2026-12-20-1400-tighten-skill', ?, 'refine prompt', 'cue-v6', 'attr-v6', 'sig-v6', ?, ?)`, scope, ts, ts); err != nil {
		t.Fatalf("seed v6 sim_attempts: %v", err)
	}
}

func assertV6ToV7MigrationAndSurvival(t *testing.T, home, dbPath string, srcOpts Options) {
	t.Helper()
	ins, err := AppendActivityLog(srcOpts, trail.LogEntry{
		Tag: "session", Summary: "migrated v6 store to v7", ID: "HANDOFF-2026-12-20-1200-v6-close",
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog v6->v7 = (%v, %v), want (true, nil)", ins, err)
	}
	if uv := readUserVersion(t, dbPath); uv != len(migrations) || uv != 7 {
		t.Fatalf("user_version after migration = %d, want 7", uv)
	}
	logRows, err := ListActivityLog(srcOpts, ActivityLogQuery{})
	if err != nil || len(logRows) != 1 || logRows[0].RefID != "HANDOFF-2026-12-20-1200-v6-close" {
		t.Fatalf("ListActivityLog after migration = (%+v, %v)", logRows, err)
	}

	projRecs, err := List(srcOpts, ListFilter{})
	if err != nil || len(projRecs) != 8 {
		t.Fatalf("project List after migration = (%d rows, %v), want 8 (7 trail + 1 memory)", len(projRecs), err)
	}
	globRecs, err := List(Options{Home: home, Global: true}, ListFilter{})
	if err != nil || len(globRecs) != 3 {
		t.Fatalf("global List after migration = (%d rows, %v), want 3 (proposal, memory, feedback)", len(globRecs), err)
	}
	st, err := GetSIMStatus(home)
	if err != nil || st.ActiveProblems != 1 || st.TotalAttempts != 1 {
		t.Fatalf("GetSIMStatus after migration = (%+v, %v), want ActiveProblems=1 TotalAttempts=1", st, err)
	}
}

func assertV7TrailExportExcludesPrivateData(t *testing.T, dir string, srcOpts Options) {
	t.Helper()
	// Must-fail: --global export is refused.
	if _, err := Export(Options{Home: srcOpts.Home, Dir: dir, Global: true}); !IsUsage(err) {
		t.Fatalf("Export(--global) err = %v, want usage error", err)
	}

	n, err := Export(srcOpts)
	if err != nil || n != 7 {
		t.Fatalf("Export = (%d, %v), want (7, nil)", n, err)
	}
	raw := trailText(t, dir)
	for _, forbidden := range []string{
		"PROPOSAL-2026-12-20-1400-tighten-skill", "MEMORY-project-rule", "MEMORY-global-pref",
		"FEEDBACK-2026-12-20-1410-concise", "SIM-P001", "migrated v6 store to v7",
		`"kind":"proposal"`, `"kind":"memory"`, `"kind":"feedback"`,
	} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("trail.jsonl leaked %q (PRD.md R7/R8):\n%s", forbidden, raw)
		}
	}

	parsed, ok, err := ReadTrail(dir)
	if err != nil || !ok || len(parsed) != 7 {
		t.Fatalf("ReadTrail = (len=%d, ok=%v, err=%v), want 7", len(parsed), ok, err)
	}
	wantKinds := map[string]string{
		"PLAN-2026-12-20-1000-v6-rollout":   "plan",
		"ADR-001":                           "adr",
		"BUG-001":                           "bug",
		"HANDOFF-2026-12-20-1200-v6-close":  "handoff",
		"SPEC-demo-contract":                "spec",
		"TEST-2026-12-20-1100-v6-verify":    "testing",
		"CHANGE-2026-12-20-1300-v6-release": "change",
	}
	for _, r := range parsed {
		if wantKinds[r.ID] != r.Kind {
			t.Errorf("exported record %s has kind %q, want %q", r.ID, r.Kind, wantKinds[r.ID])
		}
		delete(wantKinds, r.ID)
	}
	if len(wantKinds) != 0 {
		t.Fatalf("missing exported trail records: %v", wantKinds)
	}
}

func assertDoubleTrailSyncIdempotent(t *testing.T, dir string) {
	t.Helper()
	destHome := t.TempDir()
	destOpts := opts(dir, destHome)

	recs1, err := Sync(destOpts)
	if err != nil || len(recs1) != 7 {
		t.Fatalf("1st Sync = (len=%d, err=%v), want 7", len(recs1), err)
	}
	if uv := readUserVersion(t, Path(destHome)); uv != 7 {
		t.Fatalf("fresh dest user_version = %d, want 7", uv)
	}
	assertBrainRecordCount(t, destHome, 7)

	// 2nd Sync over the same trail must be strictly idempotent with zero duplication.
	recs2, err := Sync(destOpts)
	if err != nil || len(recs2) != 7 {
		t.Fatalf("2nd Sync = (len=%d, err=%v), want 7", len(recs2), err)
	}
	assertBrainRecordCount(t, destHome, 7)

	hits, err := Search(destOpts, []string{"portable"}, "", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != "SPEC-demo-contract" {
		t.Fatalf("Search after double Sync = (%+v, %v), want single SPEC-demo-contract hit", hits, err)
	}
}

func assertDoubleStateImportIdempotent(t *testing.T, srcHome string) {
	t.Helper()
	exported, err := ExportStateRecords(srcHome, StateExportOpts{})
	if err != nil || len(exported) != 7 {
		t.Fatalf("ExportStateRecords default = (len=%d, err=%v), want 7 trail-only records", len(exported), err)
	}
	for _, r := range exported {
		if unexported[r.Kind] || r.Scope == "" {
			t.Errorf("ExportStateRecords default leaked private/global row: %+v", r)
		}
	}

	destHome := t.TempDir()
	st1, err := ImportStateRecords(destHome, exported, StateImportOpts{})
	if err != nil {
		t.Fatalf("1st ImportStateRecords: %v", err)
	}
	if st1.Total != 7 || st1.Inserted != 7 || st1.Updated != 0 || st1.Skipped != 0 || st1.Conflicts != 0 {
		t.Fatalf("1st ImportStateRecords stats = %+v, want Total=7 Inserted=7", st1)
	}
	assertBrainRecordCount(t, destHome, 7)

	st2, err := ImportStateRecords(destHome, exported, StateImportOpts{})
	if err != nil {
		t.Fatalf("2nd ImportStateRecords: %v", err)
	}
	if st2.Total != 7 || st2.Inserted != 0 || st2.Updated != 0 || st2.Skipped != 7 || st2.Conflicts != 0 {
		t.Fatalf("2nd ImportStateRecords stats = %+v, want Total=7 Inserted=0 Skipped=7", st2)
	}
	assertBrainRecordCount(t, destHome, 7)

	// Must-fail / defense-in-depth: default ImportStateRecords ignores unexported & global records.
	allWithPrivate, err := ExportStateRecords(srcHome, StateExportOpts{IncludeMemory: true})
	if err != nil || len(allWithPrivate) != 11 {
		t.Fatalf("ExportStateRecords(IncludeMemory=true) = (len=%d, err=%v), want 11", len(allWithPrivate), err)
	}
	stPrivate, err := ImportStateRecords(destHome, allWithPrivate, StateImportOpts{IncludeMemory: false})
	if err != nil || stPrivate.Inserted != 0 || stPrivate.Updated != 0 || stPrivate.Total != 7 || stPrivate.Skipped != 7 {
		t.Fatalf("ImportStateRecords(IncludeMemory=false) leaked private rows: stats=%+v err=%v", stPrivate, err)
	}
	assertBrainRecordCount(t, destHome, 7)
}

func assertBrainRecordCount(t *testing.T, home string, want int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+Path(home)+"?mode=ro")
	if err != nil {
		t.Fatalf("open brain.db ro: %v", err)
	}
	defer db.Close()
	var got int
	if err := db.QueryRow(`SELECT count(*) FROM records`).Scan(&got); err != nil {
		t.Fatalf("count records: %v", err)
	}
	if got != want {
		t.Fatalf("records count = %d, want %d", got, want)
	}
}
