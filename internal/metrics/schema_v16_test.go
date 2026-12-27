package metrics

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func ptrInt(v int) *int { return &v }

func TestSchemaV15ToV16(t *testing.T) {
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	if len(saved) < 16 {
		t.Fatalf("len(migrations) = %d, want >= 16", len(saved))
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "metrics.db")

	// 1. Seed a v15 store with trials & background_runs rows lacking v16 columns.
	migrations = saved[:15]
	s15 := openT(t, dbPath)
	if got := s15.meta(t, "schema"); got != "15" {
		t.Fatalf("v15 schema = %q, want 15", got)
	}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if _, err := s15.db.Exec(
		`INSERT INTO trials(run, label, harness, status, cause, started_at, seconds) VALUES ('v15/row/1', 'eval=r1', 'h15', 'pass', '', ?, 12)`,
		now.UnixMilli(),
	); err != nil {
		t.Fatalf("seed v15 trial: %v", err)
	}
	if _, err := s15.db.Exec(
		`INSERT INTO background_runs(ts, kind, outcome, duration_ms, projects_checked, worker_ran, applied) VALUES (?, 'auto', 'pass', 900, 2, 1, 1)`,
		now.UnixMilli(),
	); err != nil {
		t.Fatalf("seed v15 background_run: %v", err)
	}
	for _, absent := range []string{
		`SELECT skill_loaded FROM trials`,
		`SELECT kickoff_bytes, evidence_dropped, drafts_invalid, eval_sessions_saved, dup_short_circuits FROM background_runs`,
	} {
		if _, err := s15.db.Exec(absent); err == nil {
			t.Fatalf("v15 fixture unexpectedly accepted %s", absent)
		}
	}
	s15.Close()

	// 2. Reopen at current schema (v17): existing rows keep -1 / 0 defaults.
	migrations = saved
	s16 := openT(t, dbPath)
	if got := s16.meta(t, "schema"); got != "17" {
		t.Fatalf("upgraded schema = %q, want 17", got)
	}
	var legacySkill int
	if err := s16.db.QueryRow(`SELECT skill_loaded FROM trials WHERE run = 'v15/row/1'`).Scan(&legacySkill); err != nil || legacySkill != -1 {
		t.Fatalf("upgraded v15 trial skill_loaded = (%d, %v), want -1", legacySkill, err)
	}
	bgRows, err := s16.QueryBackgroundRuns(time.Time{}, time.Time{})
	if err != nil || len(bgRows) != 1 {
		t.Fatalf("upgraded QueryBackgroundRuns = (%+v, %v), want 1 row", bgRows, err)
	}
	bg0 := bgRows[0]
	if bg0.KickoffBytes != 0 || bg0.EvidenceDropped != 0 || bg0.DraftsInvalid != 0 || bg0.EvalSessionsSaved != 0 || bg0.DupShortCircuits != 0 {
		t.Fatalf("upgraded v15 background_runs defaults = %+v, want all zeros", bg0)
	}

	// 3. Must-fail: invalid skill_loaded values and negative background_runs counters.
	for _, bad := range []int{-2, 2, 99} {
		if err := s16.RecordTrialInput(TrialInput{
			Run: "bad/sl/" + string(rune('a'+bad+10)), Status: "pass", StartedAt: now, Seconds: 1, SkillLoaded: ptrInt(bad),
		}); err == nil {
			t.Errorf("RecordTrialInput accepted invalid skill_loaded=%d", bad)
		}
		tr := trialT("bad/tr/"+string(rune('a'+bad+10)), "pass", "")
		tr.SkillLoaded = bad
		if err := s16.RecordTrial(tr); err == nil {
			t.Errorf("RecordTrial accepted invalid skill_loaded=%d", bad)
		}
	}
	negRuns := []BackgroundRunRow{
		{TS: now.UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 100, KickoffBytes: -1},
		{TS: now.UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 100, EvidenceDropped: -1},
		{TS: now.UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 100, DraftsInvalid: -1},
		{TS: now.UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 100, EvalSessionsSaved: -1},
		{TS: now.UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 100, DupShortCircuits: -1},
	}
	for i, bad := range negRuns {
		if err := s16.InsertBackgroundRun(bad); err == nil {
			t.Errorf("negRuns[%d] (%+v) succeeded, want error", i, bad)
		}
	}

	// 4. Must-pass: valid TrialInput (nil -> -1, 0, 1), Trial (-1, 0, 1), and BackgroundRunRow counters.
	for _, tc := range []struct {
		run  string
		in   *int
		want int
	}{
		{"v16/ti/nil", nil, -1},
		{"v16/ti/neg1", ptrInt(-1), -1},
		{"v16/ti/zero", ptrInt(0), 0},
		{"v16/ti/one", ptrInt(1), 1},
	} {
		if err := s16.RecordTrialInput(TrialInput{
			Run: tc.run, Label: "eval=s", Status: "pass", StartedAt: now, Seconds: 5,
			RepoID: "git:github.com/org/repo", Skill: "golang", SkillLoaded: tc.in,
		}); err != nil {
			t.Fatalf("RecordTrialInput(%s): %v", tc.run, err)
		}
		var got int
		if err := s16.db.QueryRow(`SELECT skill_loaded FROM trials WHERE run = ?`, tc.run).Scan(&got); err != nil || got != tc.want {
			t.Fatalf("%s skill_loaded = (%d, %v), want %d", tc.run, got, err, tc.want)
		}
	}
	trDirect := trialT("v16/direct/one", "pass", "")
	trDirect.StartedAt = now
	trDirect.SkillLoaded = 1
	if err := s16.RecordTrial(trDirect); err != nil {
		t.Fatalf("RecordTrial valid: %v", err)
	}
	if err := s16.InsertBackgroundRun(BackgroundRunRow{
		TS: now.Add(time.Minute).UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 500,
		ProjectsChecked: 1, WorkerRan: 1, Applied: 1,
		KickoffBytes: 4200, EvidenceDropped: 3, DraftsInvalid: 1, EvalSessionsSaved: 12, DupShortCircuits: 2,
	}); err != nil {
		t.Fatalf("InsertBackgroundRun v16: %v", err)
	}

	// 5. Export / import round-trip + v15 NDJSON backward compat + schema 18 refusal.
	exp, err := ExportSanitizedState(s16, "", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	if exp.Schema != 17 {
		t.Fatalf("exp.Schema = %d, want 17", exp.Schema)
	}
	dest := openT(t, filepath.Join(dir, "dest.db"))
	if _, err := ImportSanitizedState(dest, SanitizedMetricsExport{Schema: 18}, false); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("ImportSanitizedState(schema 18) = %v, want ErrNewerSchema", err)
	}
	if cnt, err := ImportSanitizedState(dest, exp, false); err != nil || cnt.Trials != 6 || cnt.BackgroundRuns != 2 {
		t.Fatalf("ImportSanitizedState v16 = (%+v, %v), want 6 trials and 2 background_runs", cnt, err)
	}
	reExp, err := ExportSanitizedState(dest, "", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("re-ExportSanitizedState: %v", err)
	}
	var foundOne, foundUnchecked bool
	for _, tr := range reExp.Trials {
		if tr.Run == "v16/ti/one" && tr.SkillLoaded != nil && *tr.SkillLoaded == 1 {
			foundOne = true
		}
		if tr.Run == "v16/ti/nil" && tr.SkillLoaded != nil && *tr.SkillLoaded == -1 {
			foundUnchecked = true
		}
	}
	if !foundOne || !foundUnchecked {
		t.Fatalf("round-trip trials lost skill_loaded: %+v", reExp.Trials)
	}
	if len(reExp.BackgroundRuns) != 2 || reExp.BackgroundRuns[0].KickoffBytes != 4200 || reExp.BackgroundRuns[0].EvalSessionsSaved != 12 || reExp.BackgroundRuns[0].DupShortCircuits != 2 {
		t.Fatalf("round-trip background_runs lost v16 fields: %+v", reExp.BackgroundRuns)
	}

	// v15 NDJSON payload lacking skill_loaded and v16 background_runs fields imports with -1 / 0 defaults.
	v15JSON := `{"schema":15,"trials":[{"run":"v15ndjson/1","label":"eval=x","harness":"h1","status":"pass","cause":"","started_at":` +
		jsonInt64(now.UnixMilli()) + `,"seconds":4}],"background_runs":[{"ts":` + jsonInt64(now.Add(2*time.Minute).UnixMilli()) +
		`,"kind":"dream","outcome":"pass","duration_ms":200}]}`
	var v15Exp SanitizedMetricsExport
	if err := json.Unmarshal([]byte(v15JSON), &v15Exp); err != nil {
		t.Fatalf("unmarshal v15 NDJSON: %v", err)
	}
	if cnt, err := ImportSanitizedState(dest, v15Exp, false); err != nil || cnt.Trials != 1 || cnt.BackgroundRuns != 1 {
		t.Fatalf("import v15 NDJSON = (%+v, %v)", cnt, err)
	}
	var v15SL int
	if err := dest.db.QueryRow(`SELECT skill_loaded FROM trials WHERE run = 'v15ndjson/1'`).Scan(&v15SL); err != nil || v15SL != -1 {
		t.Fatalf("v15 NDJSON trial skill_loaded = (%d, %v), want -1", v15SL, err)
	}

	// Invalid rows in import payload are skipped cleanly without inserting.
	badPayload := SanitizedMetricsExport{
		Schema:         16,
		Trials:         []SanitizedTrial{{Run: "bad-imp/1", Label: "eval=x", Harness: "h1", Status: "pass", StartedAt: now.UnixMilli(), Seconds: 1, SkillLoaded: ptrInt(2)}},
		BackgroundRuns: []BackgroundRunRow{{TS: now.Add(3 * time.Minute).UnixMilli(), Kind: "auto", Outcome: "pass", DurationMS: 100, DraftsInvalid: -2}},
	}
	if badCnt, err := ImportSanitizedState(dest, badPayload, false); err != nil || badCnt.Inserted != 0 || badCnt.Skipped != 2 {
		t.Fatalf("invalid import rows = (%+v, %v), want 0 inserted / 2 skipped", badCnt, err)
	}

	// 6. Future schema 18 refused untouched.
	if _, err := s16.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s16.db.Exec(`UPDATE meta SET value = '18' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s16.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	s16.Close()
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if s18, err := Open(dbPath); err == nil {
		s18.Close()
		t.Fatal("Open accepted schema 18")
	} else if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("schema 18 err = %v, want ErrNewerSchema", err)
	}
	after, err := os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("refused schema 18 store was modified (err=%v)", err)
	}
}

func TestNegativeSchemaRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "metrics.db")
	s := openT(t, dbPath)
	if _, err := s.db.Exec(`UPDATE meta SET value = '-1' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if bad, err := Open(dbPath); err == nil {
		bad.Close()
		t.Fatal("Open accepted negative schema -1")
	}
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
