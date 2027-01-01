package metrics

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestV910InferWorkerAttribution(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	s := openT(t, Path(home))
	now := time.Now().UTC()
	projA := filepath.Join(t.TempDir(), "proj-a")
	projB := filepath.Join(t.TempDir(), "proj-b")
	staleProj := filepath.Join(t.TempDir(), "proj-stale")

	for _, row := range []struct {
		id, root, model, agent string
		ended                  int64
	}{
		{"S-RECENT", projA, "gemini-4-neon-high", "", now.Add(-10 * time.Minute).UnixMilli()},
		{"S-REV", projA, "claude-opus-5-5-high", "reviewer", now.Add(-2 * time.Minute).UnixMilli()},
		{"S-OTHER", projB, "claude-sonnet-5-5", "", now.Add(-5 * time.Minute).UnixMilli()},
		{"S-STALE", staleProj, "old-model", "", now.Add(-72 * time.Hour).UnixMilli()},
	} {
		if _, err := s.db.Exec(
			`INSERT INTO sessions(id, vendor, project_root, model, agent_type, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?, ?, ?)`,
			row.id, row.root, row.model, row.agent, row.ended-60_000, row.ended,
		); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(
		`INSERT INTO work_waves(stamp, worker, project_root, state, model, updated_at) VALUES ('2026-11-23-0500', 'slice-wave', ?, 'PASS', 'gemini-4-carbon-high', ?)`,
		projA, now.Add(-5*time.Minute).Unix(),
	); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Branch target must resolve via project_root + recent window, ignoring judge subagent.
	mod, sid := InferWorkerAttribution(home, projA, "work/v910-p9-slice")
	if mod != "gemini-4-neon-high" || sid != "S-RECENT" {
		t.Fatalf("InferWorkerAttribution(branch target) = (%q, %q), want (gemini-4-neon-high, S-RECENT)", mod, sid)
	}

	// Empty target still resolves via project_root + recent window.
	mod, sid = InferWorkerAttribution(home, projA, "")
	if mod != "gemini-4-neon-high" || sid != "S-RECENT" {
		t.Fatalf("InferWorkerAttribution(empty target) = (%q, %q), want (gemini-4-neon-high, S-RECENT)", mod, sid)
	}

	// Explicit work_waves worker match takes precedence for model.
	mod, _ = InferWorkerAttribution(home, projA, "work/slice-wave")
	if mod != "gemini-4-carbon-high" {
		t.Fatalf("InferWorkerAttribution(wave worker) = %q, want gemini-4-carbon-high", mod)
	}

	// Must-fail: stale session outside recent window is NOT attributed.
	if mod, sid := InferWorkerAttribution(home, staleProj, "work/old-slice"); mod != "" || sid != "" {
		t.Errorf("stale session was attributed: (%q, %q), want empty", mod, sid)
	}

	// Must-fail: unrelated project with no sessions returns empty.
	if mod, sid := InferWorkerAttribution(home, filepath.Join(t.TempDir(), "unknown"), "work/x"); mod != "" || sid != "" {
		t.Errorf("unrelated project attributed: (%q, %q), want empty", mod, sid)
	}
}

func TestClipPrintableUTF8Bounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in     string
		maxLen int
		want   string
	}{
		{"  αβγ  ", 4, "αβ"},
		{"αβγ", 3, "α"},
		{"αβγ", 0, ""},
		{"abc", -1, ""},
		{"ok", 10, "ok"},
	}
	for _, tc := range cases {
		got := clipPrintable(tc.in, tc.maxLen)
		if got != tc.want || !utf8.ValidString(got) {
			t.Errorf("clipPrintable(%q, %d) = %q (valid=%v), want %q", tc.in, tc.maxLen, got, utf8.ValidString(got), tc.want)
		}
	}
}

func TestJudgeVerdictsExcludeSandboxSmoke(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		want bool
	}{
		// Must-exclude: sandbox/eval/smoke/probe segments and ~/.config/fyr/eval/.
		{"/.agents/scratch/foo", true},
		{".agents/scratch/run-1", true},
		{"/home/u/workspace/fyr/.agents/scratch/smoke-1", true},
		{"/home/u/workspace/fyr/.agents/scratch", true},
		{"/fyr-eval/trial-1", true},
		{"/home/u/.config/fyr/dev/fyr-eval/trial-1", true},
		{"/home/u/.config/fyr/dev/fyr-eval", true},
		{"~/.config/fyr/eval/trial-1", true},
		{"/home/u/.config/fyr/eval/trial-1", true},
		{"/home/u/.config/fyr/eval", true},
		{"~/sandbox/fyr-auto/run-1", true},
		{"/home/u/sandbox/fyr-auto/run-1", true},
		{"/home/u/workspace/smoke-foo", true},
		{"smoke-foo", true},
		{"/home/u/workspace/real-home-smoke-1", true},
		{"real-home-smoke-1", true},
		{"/home/u/workspace/probes/run-1", true},
		{"/home/u/workspace/fyr-agy-probes-1/run", true},
		{`C:\repo\.agents\scratch\run`, true},
		{`C:\dev\fyr-eval\trial`, true},
		// Must-exclude: anchored system-temp prefixes (Linux + macOS parity).
		{"/tmp/foo", true},
		{"/tmp/smoke-repo", true},
		{"/tmp", true},
		{"/private/tmp/foo", true},
		{"/private/tmp", true},
		{"/var/tmp/sub", true},
		{"/var/folders/ab/cd/T/foo", true},
		{"/private/var/folders/ab/cd/T/foo", true},
		// Must-keep: real repos including non-anchored tmp segments and prefix lookalikes.
		{"/home/u/workspace/fyr", false},
		{"/home/u/workspace/tmp/app", false},
		{"/home/u/workspace/tmp-notes", false},
		{"/home/u/workspace/tmp-app", false},
		{"/home/u/workspace/my-tmp/repo", false},
		{"/home/u/workspace/fyr-eval-docs", false},
		{"/home/u/workspace/fyr-eval-notes", false},
		{"/home/u/workspace/.agents/rules", false},
		{"", false},
	} {
		if got := isSandboxJudgeProject(tc.path); got != tc.want {
			t.Errorf("isSandboxJudgeProject(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	s := openT(t, Path(t.TempDir()))
	baseTS := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	seed := []struct {
		root    string
		target  string
		verdict string
	}{
		{"/home/u/workspace/fyr", "work/real-1", "PASS"},
		{"/home/u/workspace/tmp/app", "work/real-2", "FAIL"},
		{"/home/u/workspace/fyr-eval-docs", "work/real-3", "PASS"},
		{"/home/u/workspace/fyr/.agents/scratch/smoke-1", "work/smoke-1", "FAIL"},
		{"/home/u/.config/fyr/eval/trial-9", "work/eval-1", "FAIL"},
		{"/home/u/sandbox/fyr-auto/run-1", "work/sandbox-1", "FAIL"},
		{"/tmp/judge-smoke-wt", "work/tmp-1", "FAIL"},
		{"/var/folders/ab/cd/T/judge-smoke", "work/mac-tmp-1", "FAIL"},
	}
	for i, tc := range seed {
		if err := s.RecordJudgeVerdict(JudgeVerdictRow{
			TS:            baseTS.Add(time.Duration(i) * time.Minute).UnixMilli(),
			ProjectRoot:   tc.root,
			Target:        tc.target,
			Model:         "claude-opus-5-5-high",
			CriterionHash: "h1",
			Verdict:       tc.verdict,
		}); err != nil {
			t.Fatalf("seed %s: %v", tc.target, err)
		}
	}

	since := baseTS.Add(-time.Hour)
	now := baseTS.Add(time.Hour)
	globalRows, err := s.JudgeVerdicts("", since, now)
	if err != nil {
		t.Fatalf("JudgeVerdicts global: %v", err)
	}
	if len(globalRows) != 3 {
		t.Fatalf("global JudgeVerdicts len=%d, want 3 (got %+v)", len(globalRows), globalRows)
	}
	wantKeep := map[string]bool{
		"/home/u/workspace/fyr":           true,
		"/home/u/workspace/tmp/app":       true,
		"/home/u/workspace/fyr-eval-docs": true,
	}
	for _, r := range globalRows {
		if !wantKeep[r.ProjectRoot] {
			t.Errorf("global JudgeVerdicts leaked sandbox row: %+v", r)
		}
	}

	// Explicit project != "" query MUST preserve matching sandbox rows unchanged.
	for _, proj := range []string{
		"/home/u/workspace/fyr/.agents/scratch/smoke-1",
		"/home/u/.config/fyr/eval/trial-9",
		"/home/u/sandbox/fyr-auto/run-1",
		"/tmp/judge-smoke-wt",
		"/var/folders/ab/cd/T/judge-smoke",
	} {
		rows, err := s.JudgeVerdicts(proj, since, now)
		if err != nil {
			t.Fatalf("JudgeVerdicts(%q): %v", proj, err)
		}
		if len(rows) != 1 || rows[0].ProjectRoot != proj {
			t.Fatalf("JudgeVerdicts(%q) = %+v, want 1 preserved sandbox row", proj, rows)
		}
	}
}

func TestJudgePairingClassification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		worker string
		judge  string
		want   string
	}{
		// True cross-family pairings.
		{"gemini_vs_claude", "gemini-4-neon-high", "claude-opus-5-5-high", JudgePairingCrossFamily},
		{"claude_vs_gemini", "claude-sonnet-5-5", "gemini-4-hydrogen-high", JudgePairingCrossFamily},
		{"gemini_vs_gpt", "gemini-4-neon-high", "gpt-5", JudgePairingCrossFamily},
		{"claude_vs_openai_o3", "claude-opus-5-5-high", "o3-mini", JudgePairingCrossFamily},
		{"opus_alias_vs_gemini", "opus-5-5", "models/gemini-4-pro-high", JudgePairingCrossFamily},
		{"openai_vs_anthropic", "openai-gpt-4o", "anthropic-haiku-4", JudgePairingCrossFamily},

		// Same provider family, different model/subfamily.
		{"gemini_neon_vs_hydrogen", "gemini-4-neon-high", "gemini-4-hydrogen-high", JudgePairingCrossSubfamily},
		{"claude_opus_vs_sonnet", "claude-opus-5-5-high", "claude-sonnet-5-5", JudgePairingCrossSubfamily},
		{"gpt_vs_o3_same_openai", "gpt-5", "o3-mini", JudgePairingCrossSubfamily},

		// Exact same normalized model or same-subfamily thinking-effort variants.
		{"exact_same", "gemini-4-neon-high", "gemini-4-neon-high", JudgePairingSameModel},
		{"gemini_effort_variant", "gemini-4-neon-high", "gemini-4-neon-medium", JudgePairingSameModel},
		{"claude_effort_variant", "claude-opus-4-6-high", "claude-opus-4-6-low", JudgePairingSameModel},
		{"case_and_whitespace", "  Gemini-4-Neon-High ", "\tgemini-4-neon-high\n", JudgePairingSameModel},
		{"models_prefix_normalized", "models/claude-opus-5-5-high", "claude-opus-5-5-high", JudgePairingSameModel},
		{"custom_exact_same", "custom-model-v1", "CUSTOM-MODEL-V1", JudgePairingSameModel},

		// Must-fail / unknown / unattributed cases.
		{"empty_worker", "", "claude-opus-5-5-high", JudgePairingUnknown},
		{"empty_judge", "gemini-4-neon-high", "", JudgePairingUnknown},
		{"both_empty", "", "", JudgePairingUnknown},
		{"whitespace_only", "   ", "gemini-4-neon-high", JudgePairingUnknown},
		{"bare_models_prefix", "models/", "claude-opus-5-5-high", JudgePairingUnknown},
		{"panel_sentinel_judge", "gemini-4-neon-high", "panel:2/3", JudgePairingUnknown},
		{"orchestrator_worker", "orchestrator(claude-opus-5-5-high+gemini-4-neon-high)", "gemini-4-neon-high", JudgePairingUnknown},
		{"orchestrator_judge", "gemini-4-neon-high", "orchestrator(claude-opus-5-5-high+gemini-4-neon-high)", JudgePairingUnknown},
		{"orchestrator_both", "orchestrator(claude-opus-5-5-high+gemini-4-neon-high)", "orchestrator(claude-opus-5-5-high+gemini-4-neon-high)", JudgePairingUnknown},
		{"orchestrator_upper_and_models_prefix", "models/ORCHESTRATOR(claude-opus-5-5-high+gemini-4-neon-high)", "claude-opus-5-5-high", JudgePairingUnknown},
		{"literal_unknown_worker", "unknown", "claude-opus-5-5-high", JudgePairingUnknown},
		{"literal_unknown_both", "unknown", "unknown", JudgePairingUnknown},
		{"unrecognized_distinct_models", "custom-alpha", "custom-beta", JudgePairingUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ClassifyJudgePairing(tc.worker, tc.judge); got != tc.want {
				t.Errorf("ClassifyJudgePairing(%q, %q) = %q, want %q", tc.worker, tc.judge, got, tc.want)
			}
		})
	}
}

func TestJudgePairingTallyIntoWorkSummary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)
	ts := now.Add(-30 * time.Minute).UnixMilli()
	s := openT(t, filepath.Join(t.TempDir(), "pairings.db"))

	rows := []JudgeVerdictRow{
		// 1. Standalone cross-family PASS.
		{TS: ts, ProjectRoot: "/proj/a", Target: "work/s1", WorkerModel: "gemini-4-neon-high", Model: "claude-opus-5-5-high", CriterionHash: "h1", Verdict: "PASS"},
		// 2. Standalone cross-subfamily PASS (Gemini-on-Gemini).
		{TS: ts + 1000, ProjectRoot: "/proj/a", Target: "work/s2", WorkerModel: "gemini-4-neon-high", Model: "gemini-4-hydrogen-high", FallbackReason: "pool-low", CriterionHash: "h2", Verdict: "PASS"},
		// 3. Standalone same-model FAIL.
		{TS: ts + 2000, ProjectRoot: "/proj/a", Target: "work/s3", WorkerModel: "gemini-4-neon-high", Model: "GEMINI-4-NEON-HIGH", FallbackReason: "same", CriterionHash: "h3", Verdict: "FAIL"},
		// 4. Standalone unattributed (missing worker_model).
		{TS: ts + 3000, ProjectRoot: "/proj/a", Target: "work/s4", WorkerModel: "", Model: "claude-opus-5-5-high", CriterionHash: "h4", Verdict: "PASS"},
		// 5. Panel seat rows MUST be skipped.
		{TS: ts + 4000, ProjectRoot: "/proj/a", Target: "work/p1", WorkerModel: "gemini-4-neon-high", Model: "claude-opus-5-5-high", CriterionHash: "h5", Verdict: "PASS", PanelID: "pan1", PanelRound: 1, PanelSeat: 1, RowKind: "panel_seat"},
		{TS: ts + 4001, ProjectRoot: "/proj/a", Target: "work/p1", WorkerModel: "gemini-4-neon-high", Model: "panel:2/3", CriterionHash: "h5", Verdict: "PASS", PanelID: "pan1", PanelRound: 1, PanelSeat: 0, RowKind: "panel_final"},
		// 6. Matches waveRow below -> MUST NOT double-count!
		{TS: ts + 5000, ProjectRoot: "/proj/a", Target: "2026-12-25-1700/slice-wave", WorkerModel: "", Model: "gemini-4-hydrogen-high", CriterionHash: "h6", Verdict: "PASS"},
		// 7. Matched panel_final row with synthetic panel:... model must fall back to wave.JudgeModel.
		{TS: ts + 6000, ProjectRoot: "/proj/a", Target: "2026-12-25-1700/panel-wave", WorkerModel: "gemini-4-neon-high", Model: "panel:2/3", CriterionHash: "h7", Verdict: "PASS", PanelID: "pan2", PanelRound: 1, PanelSeat: 0, RowKind: "panel_final"},
		// 8. Unmatched non-PASS/FAIL verdict (e.g. ESCALATE) must NOT inflate pairing totals.
		{TS: ts + 7000, ProjectRoot: "/proj/a", Target: "work/escalate-1", WorkerModel: "gemini-4-neon-high", Model: "gemini-4-neon-high", CriterionHash: "h8", Verdict: "ESCALATE"},
	}
	for _, r := range rows {
		if err := s.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("RecordJudgeVerdict(%+v): %v", r, err)
		}
	}

	waves := []waveRow{
		// Matched by row #6 above (workerModel falls back to wave.Model -> cross_subfamily once).
		{Stamp: "2026-12-25-1700", Worker: "slice-wave", ProjectRoot: "/proj/a", Model: "gemini-4-neon-high", JudgeModel: "gemini-4-hydrogen-high", JudgeVerdict: "PASS"},
		// Matched by row #7 above (synthetic panel:2/3 model falls back to wave.JudgeModel -> cross_family once).
		{Stamp: "2026-12-25-1700", Worker: "panel-wave", ProjectRoot: "/proj/a", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "PASS"},
		// Unmatched wave row -> tallied as cross_family once.
		{Stamp: "2026-12-25-1700", Worker: "wave-only", ProjectRoot: "/proj/a", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "PASS"},
	}

	var sum Summary
	sum.F.JudgePassed = 3 // pre-populated by SummarizeWorkWaves for the 3 waves
	if err := s.populateJudgeVerdictsHealth(&sum, ShowOptions{Project: "/proj/a"}, waves, now.Add(-2*time.Hour), now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth: %v", err)
	}
	// Expected pairings:
	// - cross_family: row #1 + matched panel-wave row #7 + unmatched wave-only = 3
	// - cross_subfamily: row #2 + matched slice-wave row #6 = 2
	// - same_model: row #3 = 1 (row #8 ESCALATE excluded)
	// - unattributed: row #4 + standalone row #5 panel_final = 2
	if sum.F.JudgeCrossFamily != 3 || sum.F.JudgeCrossSubfamily != 2 || sum.F.JudgeSameModel != 1 || sum.F.JudgeUnattributed != 2 {
		t.Fatalf("WorkSummary pairings = (cross=%d sub=%d same=%d unattr=%d), want (3, 2, 1, 2)",
			sum.F.JudgeCrossFamily, sum.F.JudgeCrossSubfamily, sum.F.JudgeSameModel, sum.F.JudgeUnattributed)
	}
	pairingTotal := sum.F.JudgeCrossFamily + sum.F.JudgeCrossSubfamily + sum.F.JudgeSameModel + sum.F.JudgeUnattributed
	if verdictTotal := sum.F.JudgePassed + sum.F.JudgeFailed; pairingTotal != verdictTotal {
		t.Fatalf("pairingTotal=%d != JudgePassed+JudgeFailed=%d (passed=%d failed=%d)",
			pairingTotal, verdictTotal, sum.F.JudgePassed, sum.F.JudgeFailed)
	}
	if got := firstValidPairingModel("unknown", "gemini-4-neon-high"); got != "gemini-4-neon-high" {
		t.Fatalf("firstValidPairingModel(unknown, wave) = %q, want gemini-4-neon-high", got)
	}
	if got := firstValidPairingModel("models/", "claude-opus-5-5-high"); got != "claude-opus-5-5-high" {
		t.Fatalf("firstValidPairingModel(models/, wave) = %q, want claude-opus-5-5-high", got)
	}
	if got := firstValidPairingModel("panel:2/3", "gemini-4-hydrogen-high"); got != "gemini-4-hydrogen-high" {
		t.Fatalf("firstValidPairingModel(panel:2/3, wave) = %q, want gemini-4-hydrogen-high", got)
	}
	if got := firstValidPairingModel("PANEL:3/3", "claude-opus-5-5-high"); got != "claude-opus-5-5-high" {
		t.Fatalf("firstValidPairingModel(PANEL:3/3, wave) = %q, want claude-opus-5-5-high", got)
	}
}

func TestJudgeVerdictsFilesNoSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"judge_verdicts.go", "judge_verdicts_test.go", "trigger_coverage_judge.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for idx, line := range strings.Split(string(data), "\n") {
			if cls, ok := redact.FirstNeedle(line); ok {
				t.Errorf("%s:%d matched secret needle %q: %s", name, idx+1, cls, strings.TrimSpace(line))
			}
		}
	}
}

func TestJudgeVerdictFailureCauseSplit(t *testing.T) {
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	if len(saved) < 17 {
		t.Fatalf("len(migrations) = %d, want >= 17", len(saved))
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "metrics.db")
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-30 * time.Minute).UnixMilli()

	// 1. Seed a v16 DB without failure_cause, verify RO read safety on v16, then migrate v16 -> v17.
	migrations = saved[:16]
	s16 := openT(t, dbPath)
	if got := s16.meta(t, "schema"); got != "16" {
		t.Fatalf("v16 schema = %q, want 16", got)
	}
	if _, err := s16.db.Exec(
		`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, fallback_reason, criterion_hash, verdict, row_kind)
		 VALUES (?, '/repo/a', 'git:github.com/org/a', 'work/v16-leg', 'claude-opus-5-5-high', 'gemini-4-neon-high', '', 'h-v16', 'FAIL', 'single')`,
		ts,
	); err != nil {
		t.Fatalf("seed v16 verdict: %v", err)
	}
	if _, err := s16.db.Exec(`SELECT failure_cause FROM judge_verdicts`); err == nil {
		t.Fatal("v16 fixture unexpectedly has failure_cause column")
	}
	s16.Close()

	// Read unmigrated v16 DB with v17 binary (tableCols guard).
	migrations = saved
	rawDB, err := sql.Open("sqlite", sqliteutil.DSN(dbPath)+"&mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	roStore := &Store{db: rawDB, path: dbPath}
	v16Rows, err := roStore.JudgeVerdicts("", time.Time{}, time.Time{})
	rawDB.Close()
	if err != nil || len(v16Rows) != 1 || v16Rows[0].FailureCause != "" {
		t.Fatalf("v16 RO JudgeVerdicts = (%+v, %v), want 1 row with empty FailureCause", v16Rows, err)
	}

	// Reopen RW to migrate v16 -> v17.
	s17 := openT(t, dbPath)
	if got := s17.meta(t, "schema"); got != "17" {
		t.Fatalf("v17 schema = %q, want 17", got)
	}
	migratedRows, err := s17.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(migratedRows) != 1 || migratedRows[0].FailureCause != "" {
		t.Fatalf("migrated v16 row = (%+v, %v), want 1 row with empty FailureCause", migratedRows, err)
	}

	// 2. Cross-field validation: must-fail combinations and raw prose rejection.
	base := JudgeVerdictRow{
		TS: ts + 1000, ProjectRoot: "/repo/a", RepoID: "git:github.com/org/a",
		Target: "work/val", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high",
		CriterionHash: "h-val",
	}
	badCases := []struct {
		name, verdict, cause string
	}{
		{"pass_semantic", "PASS", "semantic"},
		{"pass_denied", "PASS", "denied_actions"},
		{"pass_transport", "PASS", "schema_transport"},
		{"escalate_semantic", "ESCALATE", "semantic"},
		{"escalate_transport", "ESCALATE", "schema_transport"},
		{"error_semantic", "ERROR", "semantic"},
		{"error_denied", "ERROR", "denied_actions"},
		{"fail_transport", "FAIL", "schema_transport"},
		{"fail_prose", "FAIL", "timeout: connection refused"},
		{"error_prose", "ERROR", "raw transport error message"},
		{"fail_unknown_enum", "FAIL", "other"},
		{"fail_ctrl_byte", "FAIL", "semantic\x00"},
	}
	for _, tc := range badCases {
		r := base
		r.Verdict, r.FailureCause = tc.verdict, tc.cause
		if err := s17.RecordJudgeVerdict(r); err == nil {
			t.Errorf("%s: RecordJudgeVerdict(verdict=%q, cause=%q) succeeded, want validation error", tc.name, tc.verdict, tc.cause)
		}
	}

	// 3. Must-pass combinations including ERROR+"" -> "schema_transport" and legacy FAIL+"".
	goodCases := []struct {
		target, verdict, inCause, wantCause string
		offsetMS                            int64
	}{
		{"work/pass-ok", "PASS", "", "", 1000},
		{"work/esc-ok", "ESCALATE", "", "", 2000},
		{"work/err-norm", "ERROR", "", "schema_transport", 3000},
		{"work/err-explicit", "ERROR", "schema_transport", "schema_transport", 4000},
		{"work/fail-legacy", "FAIL", "", "", 5000},
		{"work/fail-sem", "FAIL", "semantic", "semantic", 6000},
		{"work/fail-den", "FAIL", "denied_actions", "denied_actions", 7000},
	}
	for _, tc := range goodCases {
		r := base
		r.TS = ts + tc.offsetMS
		r.Target = tc.target
		r.Verdict = tc.verdict
		r.FailureCause = tc.inCause
		if err := s17.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("RecordJudgeVerdict(%s): %v", tc.target, err)
		}
	}

	allRows, err := s17.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(allRows) != 1+len(goodCases) {
		t.Fatalf("JudgeVerdicts = (%d rows, %v), want %d", len(allRows), err, 1+len(goodCases))
	}
	byTarget := map[string]JudgeVerdictRow{}
	for _, r := range allRows {
		byTarget[r.Target] = r
	}
	for _, tc := range goodCases {
		if got := byTarget[tc.target].FailureCause; got != tc.wantCause {
			t.Errorf("target %s FailureCause = %q, want %q", tc.target, got, tc.wantCause)
		}
	}

	// 4. ExportSanitizedState -> ImportSanitizedState round-trip & idempotent dedup.
	exp, err := ExportSanitizedState(s17, "git:github.com/org/a", now.Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	if exp.Schema != 17 || len(exp.JudgeVerdicts) != 1+len(goodCases) {
		t.Fatalf("export schema=%d verdicts=%d, want 17 and %d", exp.Schema, len(exp.JudgeVerdicts), 1+len(goodCases))
	}
	dest := openT(t, filepath.Join(dir, "dest.db"))
	c1, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c1.JudgeVerdicts != 1+len(goodCases) || c1.Inserted != 1+len(goodCases) {
		t.Fatalf("first import = (%+v, %v), want %d inserted", c1, err, 1+len(goodCases))
	}
	c2, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c2.Inserted != 0 || c2.Skipped != 1+len(goodCases) {
		t.Fatalf("re-import = (%+v, %v), want 0 inserted, %d skipped", c2, err, 1+len(goodCases))
	}
	// Invalid failure_cause in import payload is skipped cleanly.
	badImp, err := ImportSanitizedState(dest, SanitizedMetricsExport{
		Schema: 17,
		JudgeVerdicts: []JudgeVerdictRow{{
			TS: ts + 99000, RepoID: "git:github.com/org/a", Target: "work/bad-imp",
			Model: "claude-opus-5-5-high", CriterionHash: "h-bad", Verdict: "PASS", FailureCause: "semantic",
		}},
	}, false)
	if err != nil || badImp.Inserted != 0 || badImp.Skipped != 1 {
		t.Fatalf("invalid import row = (%+v, %v), want 0 inserted, 1 skipped", badImp, err)
	}
	impRows, err := dest.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(impRows) != 1+len(goodCases) {
		t.Fatalf("dest JudgeVerdicts = (%d, %v)", len(impRows), err)
	}
	impByTarget := map[string]JudgeVerdictRow{}
	for _, r := range impRows {
		impByTarget[r.Target] = r
	}
	for _, tc := range goodCases {
		if got := impByTarget[tc.target].FailureCause; got != tc.wantCause {
			t.Errorf("round-tripped %s FailureCause = %q, want %q", tc.target, got, tc.wantCause)
		}
	}

	// 5. Wave-matched + unmatched cause tallying, ERROR vs FAIL separation, panel_seat skip, and report rendering.
	tStore := openT(t, filepath.Join(dir, "tally.db"))
	tallyRows := []JudgeVerdictRow{
		// Matches wave-1 (FAIL + semantic) -> MUST still increment JudgeSemantic, NOT double-count JudgeFailed.
		{TS: ts + 100, ProjectRoot: "/proj/t", Target: "2026-12-27-1100/w-sem", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h1", Verdict: "FAIL", FailureCause: "semantic"},
		// Matches wave-2 (FAIL + denied_actions) -> MUST still increment JudgeDenied, NOT double-count JudgeFailed.
		{TS: ts + 200, ProjectRoot: "/proj/t", Target: "2026-12-27-1100/w-den", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h2", Verdict: "FAIL", FailureCause: "denied_actions"},
		// Unmatched FAIL + semantic -> increments JudgeFailed AND JudgeSemantic.
		{TS: ts + 300, ProjectRoot: "/proj/t", Target: "work/unmatched-sem", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h3", Verdict: "FAIL", FailureCause: "semantic"},
		// Unmatched ERROR -> increments JudgeError ONLY, NEVER JudgeFailed.
		{TS: ts + 400, ProjectRoot: "/proj/t", Target: "work/unmatched-err", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h4", Verdict: "ERROR"},
		// Unmatched PASS -> increments JudgePassed only.
		{TS: ts + 500, ProjectRoot: "/proj/t", Target: "work/unmatched-pass", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h5", Verdict: "PASS"},
		// panel_seat rows MUST be skipped (do not inflate causes).
		{TS: ts + 600, ProjectRoot: "/proj/t", Target: "work/panel-1", Model: "claude-opus-5-5-high", CriterionHash: "h6", Verdict: "ERROR", PanelID: "p1", PanelRound: 1, PanelSeat: 1, RowKind: "panel_seat"},
		{TS: ts + 601, ProjectRoot: "/proj/t", Target: "work/panel-1", Model: "claude-opus-5-5-high", CriterionHash: "h6", Verdict: "FAIL", FailureCause: "denied_actions", PanelID: "p1", PanelRound: 1, PanelSeat: 2, RowKind: "panel_seat"},
	}
	for _, r := range tallyRows {
		if err := tStore.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("seed tally %+v: %v", r, err)
		}
	}
	waves := []waveRow{
		{Stamp: "2026-12-27-1100", Worker: "w-sem", ProjectRoot: "/proj/t", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "FAIL"},
		{Stamp: "2026-12-27-1100", Worker: "w-den", ProjectRoot: "/proj/t", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "FAIL"},
	}
	sum := newSummary(now.Add(-2*time.Hour), now)
	sum.F.JudgeFailed = 2 // pre-populated by SummarizeWorkWaves for the 2 wave FAILs
	if err := tStore.populateJudgeVerdictsHealth(sum, ShowOptions{Project: "/proj/t"}, waves, now.Add(-2*time.Hour), now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth: %v", err)
	}
	if sum.F.JudgePassed != 1 || sum.F.JudgeFailed != 3 || sum.F.JudgeSemantic != 2 || sum.F.JudgeDenied != 1 || sum.F.JudgeUnclassified != 0 || sum.F.JudgeError != 1 {
		t.Fatalf("sum.F = (pass=%d fail=%d sem=%d den=%d unclass=%d err=%d), want (1, 3, 2, 1, 0, 1)",
			sum.F.JudgePassed, sum.F.JudgeFailed, sum.F.JudgeSemantic, sum.F.JudgeDenied, sum.F.JudgeUnclassified, sum.F.JudgeError)
	}
	if sum.Health.JudgePassed != 1 || sum.Health.JudgeFailed != 3 || sum.Health.JudgeSemantic != 2 || sum.Health.JudgeDenied != 1 || sum.Health.JudgeUnclassified != 0 || sum.Health.JudgeError != 1 {
		t.Fatalf("sum.Health = (pass=%d fail=%d sem=%d den=%d unclass=%d err=%d), want (1, 3, 2, 1, 0, 1)",
			sum.Health.JudgePassed, sum.Health.JudgeFailed, sum.Health.JudgeSemantic, sum.Health.JudgeDenied, sum.Health.JudgeUnclassified, sum.Health.JudgeError)
	}

	// Report rendering shows non-zero cause breakdown.
	var mdBuf bytes.Buffer
	if err := RenderMarkdownReport(&mdBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderMarkdownReport: %v", err)
	}
	if !strings.Contains(mdBuf.String(), "Judge failure causes (semantic / denied / unclassified)") || !strings.Contains(mdBuf.String(), "2 / 1 / 0") {
		t.Errorf("markdown report missing FAIL cause breakdown:\n%s", mdBuf.String())
	}
	if !strings.Contains(mdBuf.String(), "Judge error verdicts (excluded)") {
		t.Errorf("markdown report missing excluded ERROR verdicts row:\n%s", mdBuf.String())
	}
}

func TestJudgeVerdictV16ToV17ErrorDedup(t *testing.T) {
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	dbPath := filepath.Join(t.TempDir(), "metrics.db")
	ts := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC).UnixMilli()
	migrations = saved[:16]
	s16 := openT(t, dbPath)
	if _, err := s16.db.Exec(`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, '/repo/a', 'git:github.com/org/a', 'work/v16-err', 'claude-opus-5-5-high', 'gemini-4-neon-high', '', 'h-v16-err', 'ERROR', 'single')`, ts); err != nil {
		t.Fatalf("seed v16 ERROR verdict: %v", err)
	}
	s16.Close()
	migrations = saved
	s17 := openT(t, dbPath)
	exp, err := ExportSanitizedState(s17, "git:github.com/org/a", time.Time{})
	if err != nil || len(exp.JudgeVerdicts) != 1 {
		t.Fatalf("ExportSanitizedState = (%d verdicts, %v), want 1", len(exp.JudgeVerdicts), err)
	}
	for _, tc := range []SanitizedMetricsExport{exp, {Schema: 16, JudgeVerdicts: exp.JudgeVerdicts}} {
		if c, err := ImportSanitizedState(s17, tc, false); err != nil || c.Inserted != 0 || c.Skipped != 1 {
			t.Fatalf("import schema=%d = (%+v, %v), want Inserted=0 Skipped=1", tc.Schema, c, err)
		}
	}
	if rows, err := s17.JudgeVerdicts("", time.Time{}, time.Time{}); err != nil || len(rows) != 1 {
		t.Fatalf("JudgeVerdicts after re-import = (%d rows, %v), want 1", len(rows), err)
	}
}

func TestJudgeVerdictUnclassifiedAndWaveFailCauses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	since := now.Add(-2 * time.Hour)
	ts := now.Add(-30 * time.Minute).UnixMilli()

	// 1. Mixed matched/unmatched FAIL rows (classified + empty failure_cause), unmatched wave FAIL/PASS, ERROR, and panel_seat.
	s := openT(t, filepath.Join(dir, "unclass.db"))
	rows := []JudgeVerdictRow{
		// Matched wave FAIL with empty cause -> JudgeUnclassified +1 ONCE (must NOT double-count with wave entry).
		{TS: ts + 100, ProjectRoot: "/proj/u", Target: "2026-12-27-2300/w-unclass", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "u1", Verdict: "FAIL"},
		// Matched wave FAIL with semantic cause -> JudgeSemantic +1, JudgeUnclassified +0.
		{TS: ts + 200, ProjectRoot: "/proj/u", Target: "2026-12-27-2300/w-sem", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "u2", Verdict: "FAIL", FailureCause: "semantic"},
		// Unmatched FAIL with empty cause -> JudgeFailed +1 and JudgeUnclassified +1.
		{TS: ts + 300, ProjectRoot: "/proj/u", Target: "work/unmatched-empty", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "u3", Verdict: "FAIL"},
		// Unmatched ERROR -> JudgeError +1 ONLY (never JudgeUnclassified or JudgeFailed).
		{TS: ts + 400, ProjectRoot: "/proj/u", Target: "work/unmatched-err", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "u4", Verdict: "ERROR"},
		// panel_seat FAIL with empty cause -> MUST be skipped.
		{TS: ts + 500, ProjectRoot: "/proj/u", Target: "work/panel-u", Model: "claude-opus-5-5-high", CriterionHash: "u5", Verdict: "FAIL", PanelID: "pu1", PanelRound: 1, PanelSeat: 1, RowKind: "panel_seat"},
	}
	for _, r := range rows {
		if err := s.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("seed %s: %v", r.Target, err)
		}
	}
	waves := []waveRow{
		{Stamp: "2026-12-27-2300", Worker: "w-unclass", ProjectRoot: "/proj/u", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "FAIL"},
		{Stamp: "2026-12-27-2300", Worker: "w-sem", ProjectRoot: "/proj/u", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "FAIL"},
		// Unmatched wave FAIL -> JudgeUnclassified +1.
		{Stamp: "2026-12-27-2300", Worker: "w-only-fail", ProjectRoot: "/proj/u", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "FAIL"},
		// Unmatched wave PASS -> MUST NOT increment JudgeUnclassified.
		{Stamp: "2026-12-27-2300", Worker: "w-only-pass", ProjectRoot: "/proj/u", Model: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", JudgeVerdict: "PASS"},
	}
	sum := newSummary(since, now)
	sum.F.JudgePassed = 1 // w-only-pass
	sum.F.JudgeFailed = 3 // w-unclass, w-sem, w-only-fail
	if err := s.populateJudgeVerdictsHealth(sum, ShowOptions{Project: "/proj/u"}, waves, since, now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth: %v", err)
	}
	// Expected: pass=1, fail=4 (3 waves + 1 unmatched), sem=1, den=0, unclass=3 (matched empty + unmatched empty + unmatched wave), err=1.
	if sum.F.JudgePassed != 1 || sum.F.JudgeFailed != 4 || sum.F.JudgeSemantic != 1 || sum.F.JudgeDenied != 0 || sum.F.JudgeUnclassified != 3 || sum.F.JudgeError != 1 {
		t.Fatalf("sum.F = (pass=%d fail=%d sem=%d den=%d unclass=%d err=%d), want (1, 4, 1, 0, 3, 1)",
			sum.F.JudgePassed, sum.F.JudgeFailed, sum.F.JudgeSemantic, sum.F.JudgeDenied, sum.F.JudgeUnclassified, sum.F.JudgeError)
	}
	if sum.Health.JudgePassed != 1 || sum.Health.JudgeFailed != 4 || sum.Health.JudgeSemantic != 1 || sum.Health.JudgeDenied != 0 || sum.Health.JudgeUnclassified != 3 || sum.Health.JudgeError != 1 {
		t.Fatalf("sum.Health = (pass=%d fail=%d sem=%d den=%d unclass=%d err=%d), want (1, 4, 1, 0, 3, 1)",
			sum.Health.JudgePassed, sum.Health.JudgeFailed, sum.Health.JudgeSemantic, sum.Health.JudgeDenied, sum.Health.JudgeUnclassified, sum.Health.JudgeError)
	}
	// End-to-end diagnostics check: causes sum to JudgeFailed and excluded ERROR sits outside cause bracket.
	rep := BuildDiagnosticReport(*sum, nil, "global", "")
	sig, ok := findDiagSignal(rep.Signals, "judge_fail_rate")
	if !ok {
		t.Fatalf("expected judge_fail_rate signal, got %+v", rep.Signals)
	}
	wantDiag := "4 of 5 judge verdicts failed (80.0%) [semantic=1, unclassified=3]; 1 error verdict(s) excluded"
	if !strings.HasPrefix(sig.Summary, wantDiag) || strings.Contains(sig.Summary, "error=") {
		t.Errorf("end-to-end judge_fail_rate Summary = %q, want prefix %q without error=", sig.Summary, wantDiag)
	}

	// 2. JSON serialization: judge_unclassified present when non-zero, omitted when zero.
	rawNonZero, err := json.Marshal(sum)
	if err != nil {
		t.Fatalf("marshal non-zero summary: %v", err)
	}
	if !strings.Contains(string(rawNonZero), `"judge_unclassified":3`) {
		t.Errorf("JSON missing judge_unclassified:3: %s", rawNonZero)
	}
	zeroSum := newSummary(since, now)
	rawZero, err := json.Marshal(zeroSum)
	if err != nil {
		t.Fatalf("marshal zero summary: %v", err)
	}
	if strings.Contains(string(rawZero), `"judge_unclassified"`) {
		t.Errorf("zero summary JSON unexpectedly contains judge_unclassified: %s", rawZero)
	}

	// 3. o.Label != "" early-return path still counts unmatched wave FAILs as unclassified (and ignores wave PASS).
	labeled := newSummary(since, now)
	labeled.F.JudgePassed = 1
	labeled.F.JudgeFailed = 3
	if err := s.populateJudgeVerdictsHealth(labeled, ShowOptions{Label: "exp-a"}, waves, since, now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth(Label): %v", err)
	}
	if labeled.F.JudgeUnclassified != 3 || labeled.Health.JudgeUnclassified != 3 {
		t.Fatalf("labeled unclassified = (F=%d, H=%d), want (3, 3)", labeled.F.JudgeUnclassified, labeled.Health.JudgeUnclassified)
	}

	// 4. Legacy DB missing judge_verdicts table ("no such table") still counts unmatched wave FAILs as unclassified.
	rawDB, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(dir, "no_jv.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rawDB.Close() })
	legacyStore := &Store{db: rawDB}
	noTable := newSummary(since, now)
	noTable.F.JudgePassed = 1
	noTable.F.JudgeFailed = 3
	if err := legacyStore.populateJudgeVerdictsHealth(noTable, ShowOptions{Project: "/proj/u"}, waves, since, now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth(no table): %v", err)
	}
	if noTable.F.JudgeUnclassified != 3 || noTable.Health.JudgeUnclassified != 3 {
		t.Fatalf("no-table unclassified = (F=%d, H=%d), want (3, 3)", noTable.F.JudgeUnclassified, noTable.Health.JudgeUnclassified)
	}
}

func TestJudgeVerdictErrorFailureCauseBuckets(t *testing.T) {
	t.Parallel()
	if FailureCausePolicyBlocked != "policy_blocked" ||
		FailureCauseTimeout != "timeout" ||
		FailureCauseRunnerError != "runner_error" ||
		FailureCauseMalformedVerdict != "malformed_verdict" ||
		FailureCauseSchemaTransport != "schema_transport" {
		t.Fatalf("unexpected ERROR FailureCause constants: %q %q %q %q %q",
			FailureCausePolicyBlocked, FailureCauseTimeout, FailureCauseRunnerError, FailureCauseMalformedVerdict, FailureCauseSchemaTransport)
	}

	dir := t.TempDir()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	since := now.Add(-2 * time.Hour)
	ts := now.Add(-30 * time.Minute).UnixMilli()
	s := openT(t, filepath.Join(dir, "error_buckets.db"))
	if got := s.meta(t, "schema"); got != "17" {
		t.Fatalf("schema = %q, want 17 (no schema bump)", got)
	}

	base := JudgeVerdictRow{
		TS: ts, ProjectRoot: "/proj/err-buckets", RepoID: "git:github.com/org/err-buckets",
		Target: "work/err", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high",
		CriterionHash: "h-err",
	}

	// Must-pass: ERROR allows all five explicit buckets (case/space normalized) and defaults empty to schema_transport.
	good := []struct {
		target, inCause, wantCause string
		offsetMS                   int64
	}{
		{"work/err-default", "", FailureCauseSchemaTransport, 100},
		{"work/err-schema", "schema_transport", FailureCauseSchemaTransport, 200},
		{"work/err-policy", " POLICY_BLOCKED ", FailureCausePolicyBlocked, 300},
		{"work/err-timeout", "timeout", FailureCauseTimeout, 400},
		{"work/err-runner", "Runner_Error", FailureCauseRunnerError, 500},
		{"work/err-malformed", "malformed_verdict", FailureCauseMalformedVerdict, 600},
	}
	for _, tc := range good {
		r := base
		r.TS = ts + tc.offsetMS
		r.Target = tc.target
		r.Verdict = "ERROR"
		r.FailureCause = tc.inCause
		if err := s.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("RecordJudgeVerdict(%s, %q): %v", tc.target, tc.inCause, err)
		}
	}

	// Must-fail: non-ERROR verdicts reject all four new ERROR causes; ERROR still rejects semantic/denied/prose.
	for _, verdict := range []string{"PASS", "ESCALATE", "FAIL", "UNKNOWN"} {
		for _, cause := range []string{FailureCausePolicyBlocked, FailureCauseTimeout, FailureCauseRunnerError, FailureCauseMalformedVerdict} {
			r := base
			r.Verdict = verdict
			r.FailureCause = cause
			if err := s.RecordJudgeVerdict(r); err == nil {
				t.Errorf("RecordJudgeVerdict(verdict=%q, cause=%q) succeeded, want validation error", verdict, cause)
			}
		}
	}
	for _, badCause := range []string{FailureCauseSemantic, FailureCauseDeniedActions, "other_error", "timeout: raw prose"} {
		r := base
		r.Verdict = "ERROR"
		r.FailureCause = badCause
		if err := s.RecordJudgeVerdict(r); err == nil {
			t.Errorf("RecordJudgeVerdict(ERROR, %q) succeeded, want validation error", badCause)
		}
	}

	rows, err := s.JudgeVerdicts("/proj/err-buckets", since, now)
	if err != nil || len(rows) != len(good) {
		t.Fatalf("JudgeVerdicts = (%d rows, %v), want %d", len(rows), err, len(good))
	}
	byTarget := map[string]JudgeVerdictRow{}
	for _, r := range rows {
		byTarget[r.Target] = r
	}
	for _, tc := range good {
		if got := byTarget[tc.target].FailureCause; got != tc.wantCause {
			t.Errorf("stored %s FailureCause = %q, want %q", tc.target, got, tc.wantCause)
		}
	}

	// Export/Import round-trip preserves every explicit ERROR bucket and deduplicates idempotently.
	exp, err := ExportSanitizedState(s, "git:github.com/org/err-buckets", since)
	if err != nil || len(exp.JudgeVerdicts) != len(good) {
		t.Fatalf("ExportSanitizedState = (%d rows, %v), want %d", len(exp.JudgeVerdicts), err, len(good))
	}
	dest := openT(t, filepath.Join(dir, "dest_err_buckets.db"))
	c1, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c1.Inserted != len(good) {
		t.Fatalf("first ImportSanitizedState = (%+v, %v), want Inserted=%d", c1, err, len(good))
	}
	c2, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c2.Inserted != 0 || c2.Skipped != len(good) {
		t.Fatalf("second ImportSanitizedState = (%+v, %v), want 0 inserted / %d skipped", c2, err, len(good))
	}

	// Summary health tallies all 6 ERROR rows under JudgeError only (never JudgeFailed or JudgeUnclassified).
	sum := newSummary(since, now)
	if err := s.populateJudgeVerdictsHealth(sum, ShowOptions{Project: "/proj/err-buckets"}, nil, since, now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth: %v", err)
	}
	if sum.F.JudgeError != len(good) || sum.Health.JudgeError != len(good) || sum.F.JudgeFailed != 0 || sum.F.JudgeUnclassified != 0 {
		t.Fatalf("health = (F.err=%d H.err=%d F.fail=%d F.unclass=%d), want (%d, %d, 0, 0)",
			sum.F.JudgeError, sum.Health.JudgeError, sum.F.JudgeFailed, sum.F.JudgeUnclassified, len(good), len(good))
	}
}
