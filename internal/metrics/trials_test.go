package metrics

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A store written at schema 3 (before trials) upgrades in place: its rows
// stay, its sessions get a NULL run, the trials table, migration-5 step
// and stage columns, migration-6 turn_vets/work_waves tables, migration-7
// work_waves stage columns, migration-8 session_ratings table, migration-9
// judge_verdicts table, and migration-10 background_runs table exist, the
// schema reads 10; a store at schema 11 is still refused untouched.
func TestMigrationThreeToCurrent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "metrics.db")
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	migrations = saved[:3]
	s := openT(t, p)
	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, label, outcome, started_at) VALUES ('old', 'agy', 'eval=x', 'pass', 5)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, kind) VALUES ('old', 'e1', 'tool')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO trials(run) VALUES ('x')`); err == nil {
		t.Fatal("the schema-3 fixture already has a trials table: the test proves nothing")
	}
	s.Close()

	migrations = saved
	s2 := openT(t, p)
	if v := s2.meta(t, "schema"); v != "14" {
		t.Fatalf("schema after upgrade = %s, want 14", v)
	}
	var got string
	if err := s2.db.QueryRow(`SELECT (SELECT count(*) FROM trials) || ',' ||
		(SELECT count(*) FROM turn_vets) || ',' ||
		(SELECT count(*) FROM work_waves WHERE setup_s = 0 AND agy_s = 0 AND check_s = 0) || ',' ||
		(SELECT count(*) FROM session_ratings) || ',' ||
		(SELECT count(*) FROM judge_verdicts) || ',' ||
		(SELECT count(*) FROM background_runs) || ',' ||
		(SELECT count(*) FROM orchestration_runs) || ',' ||
		(SELECT count(*) FROM sessions WHERE id = 'old' AND run IS NULL AND outcome = 'pass') || ',' ||
		(SELECT count(*) FROM steps WHERE session_id = 'old' AND started_ms IS NULL AND ended_ms IS NULL AND wait_ms IS NULL)`).Scan(&got); err != nil || got != "0,0,0,0,0,0,0,1,1" {
		t.Fatalf("after upgrade: %q, %v; want 0,0,0,0,0,0,0,1,1", got, err)
	}
	s2.db.Exec(`UPDATE meta SET value = '15' WHERE key = 'schema'`)
	s2.Close()
	if s3, err := Open(p); err == nil {
		s3.Close()
		t.Fatal("a store at schema 15 was opened by a binary at 14")
	} else if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("schema 15: %v, want ErrNewerSchema", err)
	}
}

func trialT(run, status, cause string) Trial {
	return Trial{Run: run, Label: "eval=smoke", Harness: "abc1234 (dirty)", CLI: "agy 1.4.12", Status: status, Cause: cause,
		StartedAt: time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC), Seconds: 61}
}

// A trial is stored once: recording the same run again adds no row and
// changes none; the per-row fields and the stage times are NULL until
// given; the export carries the table.
func TestRecordTrialOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openT(t, filepath.Join(dir, "metrics.db"))
	if err := s.RecordTrial(trialT("2026-10-31-100000/smoke/1", "pass", "")); err != nil {
		t.Fatal(err)
	}
	again := trialT("2026-10-31-100000/smoke/1", "fail", "check")
	if err := s.RecordTrial(again); err != nil {
		t.Fatal(err)
	}
	setup, secs, check := int64(3), int64(40), int64(2)
	errored := trialT("2026-10-31-100000/smoke/2", "error", "setup")
	errored.SetupSeconds, errored.SessionSeconds, errored.CheckSeconds = &setup, &secs, &check
	errored.RowVersion, errored.Kind, errored.Cluster, errored.Expect = 2, "regression", "fam", "Read,fyr-record"
	if err := s.RecordTrial(errored); err != nil {
		t.Fatal(err)
	}
	noCLI := trialT("2026-10-31-100000/smoke/3", "fail", "check")
	noCLI.CLI = ""
	if err := s.RecordTrial(noCLI); err != nil {
		t.Fatal(err)
	}
	var got string
	err := s.db.QueryRow(`SELECT count(*) || ',' ||
		(SELECT status || '/' || cause || '/' || COALESCE(row_version, 'null') || '/' || COALESCE(kind, 'null') || '/' || COALESCE(cluster, 'null') || '/' || COALESCE(expect, 'null') || '/' || COALESCE(setup_seconds, 'null') || '/' || COALESCE(session_seconds, 'null') || '/' || COALESCE(check_seconds, 'null') || '/' || harness || '/' || cli || '/' || started_at || '/' || seconds
			FROM trials WHERE run = '2026-10-31-100000/smoke/1') || ',' ||
		(SELECT status || '/' || cause || '/' || row_version || '/' || kind || '/' || cluster || '/' || expect || '/' || setup_seconds || '/' || session_seconds || '/' || check_seconds
			FROM trials WHERE run = '2026-10-31-100000/smoke/2') || ',' ||
		(SELECT status || '/' || cause || '/' || COALESCE(cli, 'null') FROM trials WHERE run = '2026-10-31-100000/smoke/3') FROM trials`).Scan(&got)
	want := fmt.Sprintf("3,pass//null/null/null/null/null/null/null/abc1234 (dirty)/agy 1.4.12/%d/61,error/setup/2/regression/fam/Read,fyr-record/3/40/2,fail/check/null", again.StartedAt.UnixMilli())
	if err != nil || got != want {
		t.Fatalf("trials:\n got %q\nwant %q\n%v", got, want, err)
	}
	out := filepath.Join(dir, "e.jsonl")
	if err := s.Export(out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); !strings.Contains(string(b), `{"table":"trials","row":{`) {
		t.Error("the export has no trials rows")
	}
}

// What a trial must look like to be stored: the status set, a cause only
// on a fail or an error and identifier-shaped, a run, a harness and a
// KEY=VALUE label, printable short text, no count below 0.
func TestRecordTrialRefuses(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	bad := map[string]Trial{
		"status":          trialT("r", "PASS", ""),
		"pass with cause": trialT("r", "pass", "check"),
		"fail no cause":   trialT("r", "fail", ""),
		"error no cause":  trialT("r", "error", ""),
		"cause prose":     trialT("r", "fail", "the check failed"),
	}
	noRun := trialT("", "pass", "")
	bad["no run"] = noRun
	noHarness := trialT("r", "pass", "")
	noHarness.Harness = ""
	bad["no harness"] = noHarness
	badLabel := trialT("r", "pass", "")
	badLabel.Label = "smoke"
	bad["label"] = badLabel
	escape := trialT("r", "pass", "")
	escape.CLI = "agy \x1b[2J"
	bad["escape in cli"] = escape
	long := trialT("r", "pass", "")
	long.Harness = strings.Repeat("a", trialText+1)
	bad["long harness"] = long
	negative := trialT("r", "pass", "")
	negative.Seconds = -1
	bad["negative seconds"] = negative
	negStage := int64(-1)
	negSetup := trialT("r", "pass", "")
	negSetup.SetupSeconds = &negStage
	bad["negative setup"] = negSetup
	negCheck := trialT("r", "pass", "")
	negCheck.CheckSeconds = &negStage
	bad["negative check"] = negCheck
	noStart := trialT("r", "pass", "")
	noStart.StartedAt = time.Time{}
	bad["zero start time"] = noStart
	for name, tr := range bad {
		if err := s.RecordTrial(tr); err == nil {
			t.Errorf("%s: stored", name)
		} else if strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: the error carries the escape byte: %q", name, err)
		}
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM trials`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d trials stored from refused inputs", n)
	}
}

// Options.Run reaches every session of the source at insert and stays: a
// second ingest of the same conversations, changed in between, with another
// run keeps the first; an ingest with no run leaves NULL.
func TestIngestRun(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, s, Options{Home: "/nonexistent", Source: home, Label: "eval=x", Outcome: "pass", Run: "s/x/1"})
	runs := func() string {
		var got string
		if err := s.db.QueryRow(`SELECT group_concat(id || '=' || COALESCE(run, 'null'), ' ') FROM (SELECT id, run FROM sessions ORDER BY id)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := runs(); got != "C1=s/x/1 C2=s/x/1" {
		t.Fatalf("after the first ingest: %q", got)
	}
	// The conversations change, so the second ingest re-reads them.
	sqliteT(t, filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db"),
		`UPDATE conversation_summaries SET last_modified_time = '2026-10-08 11:00:00+00:00'`)
	r := ingestT(t, s, Options{Home: "/nonexistent", Source: home, Label: "eval=x", Outcome: "pass", Run: "s/x/2"})
	if len(r.Failed) > 0 {
		t.Fatalf("second ingest failed: %v", r.Failed)
	}
	if got := runs(); got != "C1=s/x/1 C2=s/x/1" {
		t.Fatalf("after the second ingest: %q, want the first run kept", got)
	}
	plain := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, plain, Options{Home: "/nonexistent", Source: home, Label: "eval=x", Outcome: "pass"})
	var n int
	plain.db.QueryRow(`SELECT count(*) FROM sessions WHERE run IS NULL`).Scan(&n)
	if n != 2 {
		t.Fatalf("an ingest with no run left %d NULL runs, want 2", n)
	}
	// A run without a source would stamp the real home's sessions; one that
	// is not printable or too long is not a trial's run: Validate and Ingest
	// both refuse, and Ingest before it reads anything.
	for name, o := range map[string]Options{
		"no source": {Home: "/nonexistent", Run: "s/x/1"},
		"escape":    {Home: "/nonexistent", Source: home, Label: "eval=x", Run: "s/x\x1b[2J/1"},
		"long":      {Home: "/nonexistent", Source: home, Label: "eval=x", Run: strings.Repeat("r", trialText+1)},
	} {
		if err := o.Validate(); err == nil {
			t.Errorf("%s: Validate accepted", name)
		}
		fresh := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
		if _, err := Ingest(fresh, o, io.Discard); err == nil || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: Ingest returned %v, want a refusal without the escape byte", name, err)
		}
		fresh.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n)
		if n != 0 {
			t.Errorf("%s: Ingest stored %d sessions after refusing", name, n)
		}
	}
}

// --outcome error is the third value: accepted, and stamped on the label's
// sessions like pass and fail.
func TestIngestOutcomeError(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	o := Options{Home: "/nonexistent", Source: home, Label: "eval=x", Outcome: "error"}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	ingestT(t, s, o)
	var n int
	s.db.QueryRow(`SELECT count(*) FROM sessions WHERE outcome = 'error'`).Scan(&n)
	if n != 2 {
		t.Fatalf("sessions with outcome error = %d, want 2", n)
	}
	if err := (Options{Source: home, Label: "a=b", Outcome: "errored"}).Validate(); err == nil || !strings.Contains(err.Error(), "pass, fail or error") {
		t.Errorf("Validate(errored) = %v, want the three values named", err)
	}
}

// TestRunModels: the distinct models of the sessions of the named runs,
// sorted, a session with no model or of another run left out; no run is
// no model.
func TestRunModels(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	for _, x := range [][3]any{
		{"A", "r/x/1", "gemini-b"}, {"B", "r/x/1", "gemini-a"}, {"C", "r/x/2", "gemini-b"},
		{"D", "r/x/2", nil}, {"E", "other/x/1", "gemini-z"}, {"F", nil, "gemini-y"},
	} {
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, model, run) VALUES (?, 'agy', ?, ?)`, x[0], x[2], x[1]); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		runs []string
		want string
	}{
		"two runs":      {[]string{"r/x/1", "r/x/2"}, "gemini-a gemini-b"},
		"one model":     {[]string{"r/x/2"}, "gemini-b"},
		"no session":    {[]string{"r/x/3"}, ""},
		"no run at all": {nil, ""},
	} {
		got, err := s.RunModels(c.runs)
		if err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, c.want)
		}
	}
}

func TestV910RunModelsExcludesSubagents(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	for _, row := range []struct {
		id, run, model string
		parent         any
	}{
		{"main-1", "r/sub/1", "gemini-4-carbon-high", nil},
		{"sub-1", "r/sub/1", "gemini-3-flash", "main-1"},
		{"sub-2", "r/sub/1", "claude-opus-5-5-high", "main-1"},
		{"sub-only", "r/sub/2", "gemini-3-flash", "missing-parent"},
	} {
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, model, run, parent_id) VALUES (?, 'agy', ?, ?, ?)`,
			row.id, row.model, row.run, row.parent); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RunModels([]string{"r/sub/1"})
	if err != nil || strings.Join(got, ",") != "gemini-4-carbon-high" {
		t.Fatalf("RunModels(r/sub/1) = (%v, %v), want [gemini-4-carbon-high]", got, err)
	}
	gotEmpty, err := s.RunModels([]string{"r/sub/2"})
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("RunModels(subagent-only) = (%v, %v), want empty", gotEmpty, err)
	}
}

func TestRunModelsExcludesSubagents(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	for _, row := range []struct {
		id, run, model string
		parent, agent  any
	}{
		{"main-1", "r/wf/1", "gemini-4-carbon-high", nil, nil},
		{"sub-parented", "r/wf/1", "gemini-3-flash", "main-1", "explorer"},
		{"sub-wf-null-parent", "r/wf/1", "claude-opus-5-5-high", nil, "workflow-builder-abc"},
		{"sub-wf-empty-parent", "r/wf/1", "gemini-3-flash-lite", "", "reviewer"},
		{"wf-only", "r/wf/2", "claude-opus-5-5-high", nil, "workflow-builder-xyz"},
	} {
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, model, run, parent_id, agent_type) VALUES (?, 'agy', ?, ?, ?, ?)`,
			row.id, row.model, row.run, row.parent, row.agent); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RunModels([]string{"r/wf/1"})
	if err != nil || strings.Join(got, ",") != "gemini-4-carbon-high" {
		t.Fatalf("RunModels(r/wf/1) = (%v, %v), want [gemini-4-carbon-high]", got, err)
	}
	gotEmpty, err := s.RunModels([]string{"r/wf/2"})
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("RunModels(workflow-only) = (%v, %v), want empty", gotEmpty, err)
	}
}

func TestRecordTrialTokensAndBackfill(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))

	// Must-fail: negative tokens refused.
	neg := trialT("2026-12-03-100000/neg/1", "pass", "")
	neg.Tokens = -1
	if err := s.RecordTrial(neg); err == nil {
		t.Fatal("RecordTrial accepted negative tokens")
	}

	// Direct positive tokens stored.
	direct := trialT("2026-12-03-100000/direct/1", "pass", "")
	direct.Tokens = 12345
	if err := s.RecordTrial(direct); err != nil {
		t.Fatalf("RecordTrial direct: %v", err)
	}
	var gotDirect int64
	if err := s.db.QueryRow(`SELECT tokens FROM trials WHERE run = ?`, direct.Run).Scan(&gotDirect); err != nil || gotDirect != 12345 {
		t.Fatalf("direct tokens = (%d, %v), want 12345", gotDirect, err)
	}

	// Historical 0-token trial with parent + parented child + run_workflow child.
	wfRun := "2026-12-03-100000/wf/1"
	if err := s.RecordTrial(trialT(wfRun, "pass", "")); err != nil {
		t.Fatal(err)
	}
	// Setup-error trial with zero sessions, and fail trial with zero-token step.
	errRun := "2026-12-03-100000/err/1"
	if err := s.RecordTrial(trialT(errRun, "error", "setup")); err != nil {
		t.Fatal(err)
	}
	zeroRun := "2026-12-03-100000/zero/1"
	if err := s.RecordTrial(trialT(zeroRun, "fail", "check")); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sessions(id, vendor, label, run, parent_id, agent_type) VALUES
		('m1', 'agy', 'eval=wf', ?, NULL, NULL),
		('c1', 'agy', 'eval=wf', ?, 'm1', 'explorer'),
		('w1', 'agy', 'eval=wf', ?, NULL, 'workflow-builder-1'),
		('z1', 'agy', 'eval=zero', ?, NULL, NULL),
		('other', 'agy', 'eval=other', '2026-12-03-100000/other/1', NULL, NULL),
		('nullrun', 'agy', 'eval=wf', NULL, NULL, NULL)`, wfRun, wfRun, wfRun, zeroRun)
	exec(`INSERT INTO steps(session_id, ext_id, kind, tok_in, cache_read, tok_out, cache_write) VALUES
		('m1', 'm1:1', 'generation', 1000, 2000, 300, 50),
		('m1', 'm1:2', 'tool', NULL, NULL, NULL, NULL),
		('c1', 'c1:1', 'generation', 400, 500, 100, 0),
		('w1', 'w1:1', 'generation', 600, 700, 200, 150),
		('z1', 'z1:1', 'user', NULL, NULL, NULL, NULL),
		('other', 'o:1', 'generation', 99999, 0, 0, 0),
		('nullrun', 'n:1', 'generation', 88888, 0, 0, 0)`)

	runTok, err := s.RunTokens(wfRun)
	if err != nil || runTok != 6000 {
		t.Fatalf("RunTokens(%s) = (%d, %v), want 6000", wfRun, runTok, err)
	}
	if emptyTok, err := s.RunTokens(""); err != nil || emptyTok != 0 {
		t.Fatalf("RunTokens(\"\") = (%d, %v), want 0", emptyTok, err)
	}
	if missTok, err := s.RunTokens("no-such-run"); err != nil || missTok != 0 {
		t.Fatalf("RunTokens(missing) = (%d, %v), want 0", missTok, err)
	}

	// First backfill updates only wfRun; direct, errRun, and zeroRun stay untouched.
	updated, err := s.BackfillTrialTokens()
	if err != nil || updated != 1 {
		t.Fatalf("first BackfillTrialTokens() = (%d, %v), want (1, nil)", updated, err)
	}
	var gotWF, gotErr, gotZero int64
	if err := s.db.QueryRow(`SELECT tokens FROM trials WHERE run = ?`, wfRun).Scan(&gotWF); err != nil || gotWF != runTok {
		t.Fatalf("backfilled wf tokens = (%d, %v), want %d", gotWF, err, runTok)
	}
	if err := s.db.QueryRow(`SELECT tokens FROM trials WHERE run = ?`, direct.Run).Scan(&gotDirect); err != nil || gotDirect != 12345 {
		t.Fatalf("direct tokens after backfill = (%d, %v), want 12345", gotDirect, err)
	}
	if err := s.db.QueryRow(`SELECT tokens FROM trials WHERE run = ?`, errRun).Scan(&gotErr); err != nil || gotErr != 0 {
		t.Fatalf("errRun tokens = (%d, %v), want 0", gotErr, err)
	}
	if err := s.db.QueryRow(`SELECT tokens FROM trials WHERE run = ?`, zeroRun).Scan(&gotZero); err != nil || gotZero != 0 {
		t.Fatalf("zeroRun tokens = (%d, %v), want 0", gotZero, err)
	}

	// Repeat backfill skips zero-session error trial and zero-token trial (0 rows affected).
	again, err := s.BackfillTrialTokens()
	if err != nil || again != 0 {
		t.Fatalf("second BackfillTrialTokens() = (%d, %v), want (0, nil)", again, err)
	}

	// Ingest invokes BackfillTrialTokens once at the end.
	home, _ := agyFixture(t)
	ingRun := "2026-12-03-100000/ing/1"
	if err := s.RecordTrial(trialT(ingRun, "pass", "")); err != nil {
		t.Fatal(err)
	}
	ingestT(t, s, Options{Home: "/nonexistent", Source: home, Label: "eval=ing", Outcome: "pass", Run: ingRun})
	wantIng, err := s.RunTokens(ingRun)
	if err != nil || wantIng <= 0 {
		t.Fatalf("RunTokens(ing) = (%d, %v), want > 0", wantIng, err)
	}
	var gotIng int64
	if err := s.db.QueryRow(`SELECT tokens FROM trials WHERE run = ?`, ingRun).Scan(&gotIng); err != nil || gotIng != wantIng {
		t.Fatalf("Ingest backfill tokens = (%d, %v), want %d", gotIng, err, wantIng)
	}
}

func TestValidateRunLowercaseErrors(t *testing.T) {
	t.Parallel()
	ok := Options{Home: "/nonexistent", Source: "/src", Label: "eval=x", Run: "s/x/1"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid Options.Validate() = %v, want nil", err)
	}
	for name, o := range map[string]Options{
		"no source": {Home: "/nonexistent", Run: "s/x/1"},
		"escape":    {Home: "/nonexistent", Source: "/src", Label: "eval=x", Run: "s/x\x1b[2J/1"},
		"long":      {Home: "/nonexistent", Source: "/src", Label: "eval=x", Run: strings.Repeat("r", trialText+1)},
	} {
		err := o.Validate()
		if err == nil {
			t.Fatalf("%s: Validate accepted invalid run", name)
		}
		if !strings.HasPrefix(err.Error(), "run ") {
			t.Errorf("%s: Validate error = %q, want lowercase prefix \"run \"", name, err.Error())
		}
		if strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: Validate error leaked escape byte: %q", name, err.Error())
		}
	}
}

func TestRecordTrialArm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openT(t, filepath.Join(dir, "metrics.db"))
	tr := trialT("2026-12-05-120000/t1/1", "pass", "")
	tr.Harness = "none"
	tr.Arm = "bare"
	if err := s.RecordTrial(tr); err != nil {
		t.Fatalf("RecordTrial with arm: %v", err)
	}
	var gotArm, gotHarness string
	if err := s.db.QueryRow(`SELECT arm, harness FROM trials WHERE run = ?`, tr.Run).Scan(&gotArm, &gotHarness); err != nil {
		t.Fatalf("query arm: %v", err)
	}
	if gotArm != "bare" || gotHarness != "none" {
		t.Fatalf("stored (arm=%q, harness=%q), want (bare, none)", gotArm, gotHarness)
	}
	bad := trialT("2026-12-05-120000/t1/2", "pass", "")
	bad.Arm = "bad\x1barm"
	if err := s.RecordTrial(bad); err == nil {
		t.Fatal("RecordTrial accepted control byte in Arm")
	}
}
