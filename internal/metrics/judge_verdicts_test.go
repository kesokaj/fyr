package metrics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/redact"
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
