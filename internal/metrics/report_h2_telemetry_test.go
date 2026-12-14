package metrics

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestReportAutonomyHarness2Telemetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	ts := now.Add(-2 * time.Hour).UnixMilli()

	t.Run("v5_brain_db_and_v16_metrics", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		s := openT(t, Path(home))
		seedHarness2MetricsT(t, s, now, true)
		seedSIMBrainV5TelemetryT(t, home)

		sum, err := s.Show(ShowOptions{Home: home, Since: since, Now: now})
		if err != nil {
			t.Fatalf("Show: %v", err)
		}
		if sum.SIM == nil || !sum.SIM.Available || sum.SIM.Attempts != 2 {
			t.Fatalf("v5 SIM = %+v, want Available=true Attempts=2", sum.SIM)
		}
		if sum.SIM.Attribution != (SIMAttributionCounts{}) {
			t.Fatalf("v5 SIM.Attribution = %+v, want all zeros", sum.SIM.Attribution)
		}
		if sum.Health.SkillLoadedTrials != 2 || sum.Health.SkillCheckedTrials != 3 || sum.Health.SkillLoadRatePct == nil {
			t.Fatalf("skill-load health = (%d/%d, %v), want 2/3", sum.Health.SkillLoadedTrials, sum.Health.SkillCheckedTrials, sum.Health.SkillLoadRatePct)
		}

		assertHarness2ReportOutputsT(t, sum, now, map[string]int{
			"isolated": 0, "confounded": 0, "no_observed_effect": 0, "duplicate_diff": 0,
		}, "0 / 0 / 0 / 0")
	})

	t.Run("v6_brain_db_attribution_and_dev_eval_fallback", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		s := openT(t, Path(home))
		seedHarness2MetricsT(t, s, now, false)
		seedDevEvalSkillLoadTrialsT(t, home, now)
		seedSIMBrainV6TelemetryT(t, home)

		sum, err := s.Show(ShowOptions{Home: home, Since: since, Now: now})
		if err != nil {
			t.Fatalf("Show: %v", err)
		}
		if sum.SIM == nil || !sum.SIM.Available || sum.SIM.Attempts != 11 {
			t.Fatalf("v6 SIM = %+v, want Available=true Attempts=11", sum.SIM)
		}
		wantAttr := SIMAttributionCounts{Isolated: 2, Confounded: 1, NoObservedEffect: 3, DuplicateDiff: 4}
		if sum.SIM.Attribution != wantAttr {
			t.Fatalf("v6 SIM.Attribution = %+v, want %+v", sum.SIM.Attribution, wantAttr)
		}

		assertHarness2ReportOutputsT(t, sum, now, map[string]int{
			"isolated": 2, "confounded": 1, "no_observed_effect": 3, "duplicate_diff": 4,
		}, "2 / 1 / 3 / 4")
	})

	t.Run("empty_store_and_missing_brain_graceful_zero", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		s := openT(t, Path(home))
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, started_at, ended_at) VALUES ('s1', 'agy', ?, ?)`, ts, ts+1000); err != nil {
			t.Fatal(err)
		}
		sum, err := s.Show(ShowOptions{Home: home, Since: since, Now: now})
		if err != nil {
			t.Fatalf("Show: %v", err)
		}
		var mdBuf, htmlBuf, jsonBuf, txtBuf bytes.Buffer
		sum.WriteText(&txtBuf)
		if err := RenderReport(&htmlBuf, sum, nil, now); err != nil {
			t.Fatal(err)
		}
		if err := RenderMarkdownReport(&mdBuf, sum, nil, now); err != nil {
			t.Fatal(err)
		}
		if err := RenderJSONReport(&jsonBuf, sum, nil, now); err != nil {
			t.Fatal(err)
		}
		for _, out := range []string{mdBuf.String(), htmlBuf.String()} {
			if !strings.Contains(out, "Self-Improvement Efficiency") || !strings.Contains(out, "n/a (0 / 0)") {
				t.Errorf("empty report missing Self-Improvement Efficiency defaults:\n%s", out)
			}
		}
		var jr JSONReport
		if err := json.Unmarshal(jsonBuf.Bytes(), &jr); err != nil {
			t.Fatal(err)
		}
		eff := jr.BackgroundAutonomy.SelfImprovementEfficiency
		if eff.AvgKickoffBytes != nil || eff.EvidenceDropped != 0 || eff.InvalidDrafts != 0 || eff.DupShortCircuits != 0 || eff.EvalSessionsSaved != 0 || eff.SkillLoadRatePct != nil {
			t.Fatalf("unexpected non-zero empty efficiency JSON: %+v", eff)
		}
		if jr.BackgroundAutonomy.SIMAttribution != (SIMAttributionCounts{}) {
			t.Fatalf("unexpected non-zero empty SIMAttribution: %+v", jr.BackgroundAutonomy.SIMAttribution)
		}
	})
}

func seedHarness2MetricsT(t *testing.T, s *Store, now time.Time, withTrials bool) {
	t.Helper()
	ts := now.Add(-time.Hour).UnixMilli()
	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('h2-s1', 'agy', '/repo/h2', ?, ?)`, ts, ts+5000); err != nil {
		t.Fatal(err)
	}
	for _, bg := range []BackgroundRunRow{
		{
			TS: ts, Kind: "auto", Outcome: "pass", DurationMS: 1000, ProjectsChecked: 1, WorkerRan: 1, Applied: 1,
			KickoffBytes: 4000, EvidenceDropped: 2, DraftsInvalid: 1, EvalSessionsSaved: 12, DupShortCircuits: 2,
		},
		{
			TS: ts + 1000, Kind: "auto", Outcome: "noop", DurationMS: 400, ProjectsChecked: 1,
			KickoffBytes: 6000, EvidenceDropped: 1, DraftsInvalid: 0, EvalSessionsSaved: 6, DupShortCircuits: 1,
		},
		{
			TS: ts + 2000, Kind: "dream", Outcome: "pass", DurationMS: 300, ProjectsChecked: 1, RatingsWritten: 1,
		},
	} {
		if err := s.InsertBackgroundRun(bg); err != nil {
			t.Fatalf("InsertBackgroundRun: %v", err)
		}
	}
	if !withTrials {
		return
	}
	for _, tr := range []TrialInput{
		{Run: "h2/un/1", Label: "eval=u", Status: "pass", StartedAt: now.Add(-30 * time.Minute), Seconds: 5, SkillLoaded: nil},
		{Run: "h2/sk/1", Label: "eval=s", Status: "pass", StartedAt: now.Add(-25 * time.Minute), Seconds: 5, Skill: "golang", SkillLoaded: ptrInt(1)},
		{Run: "h2/sk/2", Label: "eval=s", Status: "pass", StartedAt: now.Add(-20 * time.Minute), Seconds: 5, Skill: "golang", SkillLoaded: ptrInt(1)},
		{Run: "h2/sk/3", Label: "eval=s", Status: "fail", Cause: "check", StartedAt: now.Add(-15 * time.Minute), Seconds: 5, Skill: "golang", SkillLoaded: ptrInt(0)},
	} {
		if err := s.RecordTrialInput(tr); err != nil {
			t.Fatalf("RecordTrialInput(%s): %v", tr.Run, err)
		}
	}
}

func seedDevEvalSkillLoadTrialsT(t *testing.T, home string, now time.Time) {
	t.Helper()
	devPath := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "metrics.db")
	dev := openT(t, devPath)
	for _, tr := range []TrialInput{
		{Run: "dev/un/1", Label: "eval=u", Status: "pass", StartedAt: now.Add(-30 * time.Minute), Seconds: 4, SkillLoaded: nil},
		{Run: "dev/sk/1", Label: "eval=s", Status: "pass", StartedAt: now.Add(-25 * time.Minute), Seconds: 4, Skill: "fyr-bug", SkillLoaded: ptrInt(1)},
		{Run: "dev/sk/2", Label: "eval=s", Status: "pass", StartedAt: now.Add(-20 * time.Minute), Seconds: 4, Skill: "fyr-bug", SkillLoaded: ptrInt(1)},
		{Run: "dev/sk/3", Label: "eval=s", Status: "pass", StartedAt: now.Add(-15 * time.Minute), Seconds: 4, Skill: "fyr-bug", SkillLoaded: ptrInt(0)},
	} {
		if err := dev.RecordTrialInput(tr); err != nil {
			t.Fatalf("dev RecordTrialInput: %v", err)
		}
	}
	dev.Close()
}

func seedSIMBrainV5TelemetryT(t *testing.T, home string) {
	t.Helper()
	bdb := filepath.Join(home, harness.StateDir, "brain.db")
	if err := os.MkdirAll(filepath.Dir(bdb), 0o700); err != nil {
		t.Fatal(err)
	}
	sqliteT(t, bdb,
		`PRAGMA user_version = 5`,
		`CREATE TABLE sim_problems(pid INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, root_cause TEXT NOT NULL, norm_root_cause TEXT NOT NULL, mechanism_class TEXT NOT NULL DEFAULT '', signal_id TEXT NOT NULL DEFAULT '', target_paths TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', provenance TEXT NOT NULL DEFAULT 'derived', opened_at TEXT NOT NULL, updated_at TEXT NOT NULL, opened_harness TEXT NOT NULL DEFAULT '', opened_model TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE sim_attempts(id INTEGER PRIMARY KEY AUTOINCREMENT, problem_id TEXT NOT NULL, source_kind TEXT NOT NULL, eval_verdict TEXT NOT NULL DEFAULT 'none', field_status TEXT NOT NULL DEFAULT 'n/a', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`INSERT INTO sim_problems(pid, id, root_cause, norm_root_cause, mechanism_class, status, opened_at, updated_at) VALUES
			(1, 'SIM-P001', 'c1', 'c1', 'prompt_guidance', 'active', '2026-12-14T00:00:00Z', '2026-12-14T00:00:00Z')`,
		`INSERT INTO sim_attempts(problem_id, source_kind, eval_verdict, field_status, created_at, updated_at) VALUES
			('SIM-P001', 'auto_harness_edit', 'kept', 'pending_data', '2026-12-14T01:00:00Z', '2026-12-14T01:00:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', '2026-12-14T02:00:00Z', '2026-12-14T02:00:00Z')`,
	)
}

func seedSIMBrainV6TelemetryT(t *testing.T, home string) {
	t.Helper()
	bdb := filepath.Join(home, harness.StateDir, "brain.db")
	if err := os.MkdirAll(filepath.Dir(bdb), 0o700); err != nil {
		t.Fatal(err)
	}
	sqliteT(t, bdb,
		`PRAGMA user_version = 6`,
		`CREATE TABLE sim_problems(pid INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, root_cause TEXT NOT NULL, norm_root_cause TEXT NOT NULL, mechanism_class TEXT NOT NULL DEFAULT '', signal_id TEXT NOT NULL DEFAULT '', target_paths TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', provenance TEXT NOT NULL DEFAULT 'derived', opened_at TEXT NOT NULL, updated_at TEXT NOT NULL, opened_harness TEXT NOT NULL DEFAULT '', opened_model TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE sim_attempts(id INTEGER PRIMARY KEY AUTOINCREMENT, problem_id TEXT NOT NULL, source_kind TEXT NOT NULL, eval_verdict TEXT NOT NULL DEFAULT 'none', field_status TEXT NOT NULL DEFAULT 'n/a', cue TEXT NOT NULL DEFAULT '', attribution TEXT NOT NULL DEFAULT '', diff_sig TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`INSERT INTO sim_problems(pid, id, root_cause, norm_root_cause, mechanism_class, status, opened_at, updated_at) VALUES
			(1, 'SIM-P001', 'c1', 'c1', 'prompt_guidance', 'active', '2026-12-14T00:00:00Z', '2026-12-14T00:00:00Z')`,
		`INSERT INTO sim_attempts(problem_id, source_kind, eval_verdict, field_status, attribution, created_at, updated_at) VALUES
			('SIM-P001', 'auto_harness_edit', 'kept', 'pending_data', 'isolated', '2026-12-14T01:00:00Z', '2026-12-14T01:00:00Z'),
			('SIM-P001', 'auto_harness_edit', 'kept', 'pending_data', 'isolated', '2026-12-14T01:01:00Z', '2026-12-14T01:01:00Z'),
			('SIM-P001', 'auto_harness_edit', 'kept', 'pending_data', 'confounded', '2026-12-14T01:02:00Z', '2026-12-14T01:02:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'no_observed_effect', '2026-12-14T01:03:00Z', '2026-12-14T01:03:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'no_observed_effect', '2026-12-14T01:04:00Z', '2026-12-14T01:04:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'no_observed_effect', '2026-12-14T01:05:00Z', '2026-12-14T01:05:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'duplicate_diff', '2026-12-14T01:06:00Z', '2026-12-14T01:06:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'duplicate_diff', '2026-12-14T01:07:00Z', '2026-12-14T01:07:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'duplicate_diff', '2026-12-14T01:08:00Z', '2026-12-14T01:08:00Z'),
			('SIM-P001', 'auto_harness_edit', 'not_kept', 'n/a', 'duplicate_diff', '2026-12-14T01:09:00Z', '2026-12-14T01:09:00Z'),
			('SIM-P001', 'manual', 'none', 'n/a', '', '2026-12-14T01:10:00Z', '2026-12-14T01:10:00Z')`,
	)
}

func assertHarness2ReportOutputsT(t *testing.T, sum *Summary, now time.Time, wantAttr map[string]int, wantAttrTuple string) {
	t.Helper()
	var txtBuf, htmlBuf, mdBuf, jsonBuf bytes.Buffer
	sum.WriteText(&txtBuf)
	if err := RenderReport(&htmlBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderReport: %v", err)
	}
	if err := RenderMarkdownReport(&mdBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderMarkdownReport: %v", err)
	}
	if err := RenderJSONReport(&jsonBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderJSONReport: %v", err)
	}

	txt, html, md := txtBuf.String(), htmlBuf.String(), mdBuf.String()
	for _, want := range []string{
		"Self-Improvement Efficiency",
		"5000",
		"66.7% (2 / 3)",
		wantAttrTuple,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML missing %q:\n%s", want, html)
		}
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
	for _, want := range []string{
		"| Avg kickoff bytes | 5000 |",
		"| Evidence dropped | 3 |",
		"| Invalid drafts | 1 |",
		"| Duplicate short-circuits | 3 |",
		"| Eval sessions saved | 18 |",
		"| Skill-load rate | 66.7% (2 / 3) |",
		"| SIM attribution (isolated / confounded / no_observed_effect / duplicate_diff) | " + wantAttrTuple + " |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing row %q:\n%s", want, md)
		}
	}
	for _, want := range []string{"avg kickoff bytes", "evidence dropped", "invalid drafts", "duplicate short-circuits", "eval sessions saved", "skill-load rate", "66.7% (2 / 3)", wantAttrTuple} {
		if !strings.Contains(txt, want) {
			t.Errorf("Text missing %q:\n%s", want, txt)
		}
	}

	var jr JSONReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &jr); err != nil {
		t.Fatalf("json.Unmarshal: %v\n%s", err, jsonBuf.String())
	}
	eff := jr.BackgroundAutonomy.SelfImprovementEfficiency
	if eff.AvgKickoffBytes == nil || *eff.AvgKickoffBytes != 5000 ||
		eff.EvidenceDropped != 3 || eff.InvalidDrafts != 1 ||
		eff.DupShortCircuits != 3 || eff.EvalSessionsSaved != 18 ||
		eff.SkillLoadedTrials != 2 || eff.SkillCheckedTrials != 3 ||
		eff.SkillLoadRatePct == nil || *eff.SkillLoadRatePct < 66.66 || *eff.SkillLoadRatePct > 66.67 {
		t.Fatalf("JSON SelfImprovementEfficiency = %+v", eff)
	}
	attr := jr.BackgroundAutonomy.SIMAttribution
	if attr.Isolated != wantAttr["isolated"] || attr.Confounded != wantAttr["confounded"] ||
		attr.NoObservedEffect != wantAttr["no_observed_effect"] || attr.DuplicateDiff != wantAttr["duplicate_diff"] {
		t.Fatalf("JSON SIMAttribution = %+v, want %v", attr, wantAttr)
	}
}

func TestShowLabelScopedSkillLoadRate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	ts := now.Add(-time.Hour).UnixMilli()

	home := t.TempDir()
	s := openT(t, Path(home))
	seedHarness2MetricsT(t, s, now, false)
	if _, err := s.db.Exec(
		`INSERT INTO sessions(id, vendor, project_root, label, started_at, ended_at) VALUES
			('lbl-a', 'agy', '/repo/h2', 'eval=alpha', ?, ?),
			('lbl-b', 'agy', '/repo/h2', 'eval=beta', ?, ?)`,
		ts, ts+5000, ts, ts+5000,
	); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []TrialInput{
		{Run: "main/a/1", Label: "eval=alpha", Status: "pass", StartedAt: now.Add(-30 * time.Minute), Seconds: 5, Skill: "golang", SkillLoaded: ptrInt(1)},
		{Run: "main/a/2", Label: "eval=alpha", Status: "fail", Cause: "check", StartedAt: now.Add(-25 * time.Minute), Seconds: 5, Skill: "golang", SkillLoaded: ptrInt(0)},
		{Run: "main/a/3", Label: "eval=alpha", Status: "error", Cause: "setup", StartedAt: now.Add(-20 * time.Minute), Seconds: 2, Skill: "golang", SkillLoaded: nil},
		{Run: "main/b/1", Label: "eval=beta", Status: "pass", StartedAt: now.Add(-15 * time.Minute), Seconds: 5, Skill: "fyr-bug", SkillLoaded: ptrInt(1)},
		{Run: "main/b/2", Label: "eval=beta", Status: "pass", StartedAt: now.Add(-10 * time.Minute), Seconds: 5, Skill: "fyr-bug", SkillLoaded: ptrInt(1)},
		{Run: "main/u/1", Label: "eval=unchecked", Status: "error", Cause: "setup", StartedAt: now.Add(-5 * time.Minute), Seconds: 2, Skill: "golang", SkillLoaded: nil},
	} {
		if err := s.RecordTrialInput(tr); err != nil {
			t.Fatalf("RecordTrialInput(%s): %v", tr.Run, err)
		}
	}

	devPath := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "metrics.db")
	dev := openT(t, devPath)
	for _, tr := range []TrialInput{
		{Run: "dev/a/1", Label: "eval=alpha", Status: "pass", StartedAt: now.Add(-20 * time.Minute), Seconds: 4, Skill: "golang", SkillLoaded: ptrInt(1)},
		{Run: "dev/d/1", Label: "eval=devonly", Status: "pass", StartedAt: now.Add(-15 * time.Minute), Seconds: 4, Skill: "golang", SkillLoaded: ptrInt(1)},
		{Run: "dev/u/1", Label: "eval=unchecked", Status: "pass", StartedAt: now.Add(-10 * time.Minute), Seconds: 4, Skill: "golang", SkillLoaded: ptrInt(1)},
	} {
		if err := dev.RecordTrialInput(tr); err != nil {
			t.Fatalf("dev RecordTrialInput(%s): %v", tr.Run, err)
		}
	}
	dev.Close()

	sum, err := s.Show(ShowOptions{Home: home, Label: "eval=alpha", Since: since, Now: now})
	if err != nil {
		t.Fatalf("Show(eval=alpha): %v", err)
	}
	if sum.Health.DreamRuns.Runs != 0 || sum.Health.AutoRuns.Runs != 0 {
		t.Fatalf("labeled Show leaked background runs: dream=%+v auto=%+v", sum.Health.DreamRuns, sum.Health.AutoRuns)
	}
	if sum.Health.SkillLoadedTrials != 1 || sum.Health.SkillCheckedTrials != 2 ||
		sum.Health.SkillLoadRatePct == nil || *sum.Health.SkillLoadRatePct != 50 {
		t.Fatalf("eval=alpha skill-load health = (%d/%d, %v), want 1/2 (50%%)",
			sum.Health.SkillLoadedTrials, sum.Health.SkillCheckedTrials, sum.Health.SkillLoadRatePct)
	}

	var jsonBuf bytes.Buffer
	if err := RenderJSONReport(&jsonBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderJSONReport: %v", err)
	}
	var jr JSONReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &jr); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	eff := jr.BackgroundAutonomy.SelfImprovementEfficiency
	if eff.SkillLoadedTrials != 1 || eff.SkillCheckedTrials != 2 ||
		eff.SkillLoadRatePct == nil || *eff.SkillLoadRatePct != 50 {
		t.Fatalf("eval=alpha JSON SelfImprovementEfficiency = %+v, want 1/2 (50%%)", eff)
	}

	for _, lbl := range []string{"eval=devonly", "eval=unchecked"} {
		emptySum, err := s.Show(ShowOptions{Home: home, Label: lbl, Since: since, Now: now})
		if err != nil {
			t.Fatalf("Show(%s): %v", lbl, err)
		}
		if emptySum.Health.SkillLoadedTrials != 0 || emptySum.Health.SkillCheckedTrials != 0 || emptySum.Health.SkillLoadRatePct != nil {
			t.Fatalf("%s Show leaked trials or dev-eval fallback: (%d/%d, %v)",
				lbl, emptySum.Health.SkillLoadedTrials, emptySum.Health.SkillCheckedTrials, emptySum.Health.SkillLoadRatePct)
		}
	}
}
