package metrics

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestDiagnosticReportShapeOnly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	s := openT(t, Path(home))
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	sensitiveRoot := "/Users/alice/private-corp/payments-api"
	seedDiagnosticStoreFixture(t, s, sensitiveRoot, now)

	sumGlobal, err := s.Show(ShowOptions{Home: home, Since: since, Now: now})
	if err != nil {
		t.Fatalf("Show global: %v", err)
	}
	sumProj, err := s.Show(ShowOptions{Home: home, Since: since, Now: now, Project: sensitiveRoot})
	if err != nil {
		t.Fatalf("Show project: %v", err)
	}
	assertDiagnosticReportNoLeak(t, sumGlobal.Diagnostics, "sig:global:", sensitiveRoot, home)
	assertDiagnosticReportNoLeak(t, sumProj.Diagnostics, "sig:proj-", sensitiveRoot, home)
}

func seedDiagnosticStoreFixture(t *testing.T, s *Store, root string, now time.Time) {
	t.Helper()
	ts := now.Add(-2 * time.Hour).UnixMilli()
	for i := 0; i < 6; i++ {
		sid := fmt.Sprintf("conv-canary-%d", i)
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?)`,
			sid, root, ts+int64(i)*1000, ts+int64(i)*1000+500); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool, is_error, context, cmd_hash) VALUES (?, 'm1', ?, 'model', '', 0, 210000, ''), (?, 't1', ?, 'tool', 'Grep', 1, 0, '/Users/alice/raw-arg'), (?, 't2', ?, 'tool', 'Bash', 1, 0, 'canary-cmd')`,
			sid, ts+10, sid, ts+20, sid, ts+30); err != nil {
			t.Fatal(err)
		}
	}
	var ratings []SessionRating
	for i := 0; i < 5; i++ {
		ratings = append(ratings, SessionRating{
			SessionID: fmt.Sprintf("conv-canary-%d", i), ProjectRoot: root, EvaluatedAt: ts,
			OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed", SkillAction: "rewrite-skill",
			TargetSkill: "skills/golang/SKILL.md", Summary: "leaked-prose about /Users/alice/private-corp",
		})
	}
	if err := s.UpsertSessionRatings(ratings); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := s.InsertBackgroundRun(BackgroundRunRow{TS: ts + int64(i), Kind: "dream", Outcome: "fail", DurationMS: 100}); err != nil {
			t.Fatal(err)
		}
	}
}

func assertDiagnosticReportNoLeak(t *testing.T, rep *DiagnosticReport, wantPrefix, sensitiveRoot, home string) {
	t.Helper()
	if rep == nil || len(rep.Signals) == 0 {
		t.Fatalf("expected non-empty DiagnosticReport for %s, got %+v", wantPrefix, rep)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{
		sensitiveRoot, "Users/alice", "private-corp", "payments-api",
		"conv-canary", "leaked-prose", "raw-arg", "canary-cmd", "skills/golang", home,
	} {
		if forbidden != "" && strings.Contains(text, forbidden) {
			t.Fatalf("DiagnosticReport JSON leaked %q:\n%s", forbidden, text)
		}
	}
	for i, sig := range rep.Signals {
		if !strings.HasPrefix(sig.SignalID, wantPrefix) || strings.Contains(sig.SignalID, "/") {
			t.Fatalf("invalid SignalID %q (want prefix %q)", sig.SignalID, wantPrefix)
		}
		if i > 0 && severityRank(rep.Signals[i-1].Severity) < severityRank(sig.Severity) {
			t.Fatalf("signals out of severity order: %+v", rep.Signals)
		}
	}
}

func TestDiagnosticReportDedupAndMinSamples(t *testing.T) {
	t.Parallel()
	er, sr, lowScore := 0.50, 0.10, 2.0
	under := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	under.Sessions["agy"] = 4
	under.Health.MainSessions = 4
	under.Health.SessionsOverKnee = 4
	under.B.ToolCalls["agy"] = 20
	under.D.ToolErrorRate["agy"] = &er
	under.C.GrepCalls["agy"] = 10
	under.C.SearchGrepRatio["agy"] = &sr
	under.A.RatingsCount = 4
	under.A.MeanOutcomeScore = &lowScore
	under.F = WorkSummary{Workers: 2, Failed: 2}
	under.Health.DreamRuns = BackgroundKindStats{Runs: 2, Failed: 2}
	under.Health.Structural = search.StructuralSignals{HiddenCouplingPairs: 2}

	rep := BuildDiagnosticReport(*under, []EvalRow{{Kind: "capability", N: 2, C: 0}}, "global", "")
	if len(rep.Signals) != 0 {
		t.Fatalf("below-min-sample inputs triggered signals: %+v", rep.Signals)
	}
	assertDiagnosticDedupAndCycleMin(t, under)
}

func assertDiagnosticDedupAndCycleMin(t *testing.T, base *Summary) {
	t.Helper()
	base.Health.Structural.ProdPkgCycles = 1
	base.Health.Structural.TotalProdPkgs = 4
	rep := BuildDiagnosticReport(*base, nil, "project", "/work/svc")
	if len(rep.Signals) != 1 || rep.Signals[0].Rule != "prod_pkg_cycles" || rep.Signals[0].Severity != "high" {
		t.Fatalf("want single high prod_pkg_cycles signal, got %+v", rep.Signals)
	}

	dups := dedupAndSortSignals([]DiagnosticSignal{
		{SignalID: "sig:global:b_rule", Severity: "low", Rule: "b_rule"},
		{SignalID: "sig:global:a_rule", Severity: "medium", Rule: "a_rule"},
		{SignalID: "sig:global:b_rule", Severity: "high", Rule: "b_rule"},
		{SignalID: "sig:global:c_rule", Severity: "medium", Rule: "c_rule"},
	})
	if len(dups) != 3 || dups[0].SignalID != "sig:global:b_rule" || dups[0].Severity != "high" ||
		dups[1].SignalID != "sig:global:a_rule" || dups[2].SignalID != "sig:global:c_rule" {
		t.Fatalf("dedupAndSortSignals = %+v", dups)
	}
}

func TestHiddenCouplingEditVsReadDiagnostic(t *testing.T) {
	t.Parallel()
	readOnly := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	readOnly.Health.Structural = search.StructuralSignals{
		HiddenCouplingPairs:     5,
		HiddenCouplingEditPairs: 0,
		HiddenCouplingReadPairs: 5,
		HiddenCouplingRate:      1.0,
	}
	if rep := BuildDiagnosticReport(*readOnly, nil, "project", "/work/svc"); len(rep.Signals) != 0 {
		t.Fatalf("co_read-only pairs falsely triggered hidden_coupling: %+v", rep.Signals)
	}

	belowEditMin := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	belowEditMin.Health.Structural = search.StructuralSignals{
		HiddenCouplingPairs:     6,
		HiddenCouplingEditPairs: 2,
		HiddenCouplingReadPairs: 4,
		HiddenCouplingRate:      0.8,
	}
	if rep := BuildDiagnosticReport(*belowEditMin, nil, "project", "/work/svc"); len(rep.Signals) != 0 {
		t.Fatalf("below-threshold co_edit with high co_read triggered signal: %+v", rep.Signals)
	}

	editTriggered := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	editTriggered.Health.Structural = search.StructuralSignals{
		HiddenCouplingPairs:     5,
		HiddenCouplingEditPairs: 3,
		HiddenCouplingReadPairs: 2,
		HiddenCouplingRate:      0.6,
	}
	rep := BuildDiagnosticReport(*editTriggered, nil, "project", "/work/svc")
	if len(rep.Signals) != 1 || rep.Signals[0].Rule != "hidden_coupling" ||
		rep.Signals[0].Metric != "H.structural.hidden_coupling_edit_pairs" || rep.Signals[0].Current != 3 {
		t.Fatalf("co_edit diagnostic mismatch: %+v", rep.Signals)
	}
}

func TestDiagnosticsHealthRegressionRulesAndActionScopes(t *testing.T) {
	t.Parallel()
	t.Run("pre_invocation_timeouts thresholds", func(t *testing.T) {
		pLow := 4.9
		underRuns := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		underRuns.E = SecondBrain{TurnVets: 2, TimedOutTurns: 1, TimeoutRatePct: ptrF(50.0)}
		if rep := BuildDiagnosticReport(*underRuns, nil, "global", ""); len(rep.Signals) != 0 {
			t.Fatalf("under minDiagnosticRuns triggered signal: %+v", rep.Signals)
		}
		underPct := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		underPct.E = SecondBrain{TurnVets: 20, TimedOutTurns: 1, TimeoutRatePct: &pLow}
		if rep := BuildDiagnosticReport(*underPct, nil, "global", ""); len(rep.Signals) != 0 {
			t.Fatalf("below 5%% timeout triggered signal: %+v", rep.Signals)
		}

		med := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		med.E = SecondBrain{TurnVets: 10, TimedOutTurns: 1, TimeoutRatePct: ptrF(10.0)}
		repMed := BuildDiagnosticReport(*med, nil, "global", "")
		if len(repMed.Signals) != 1 || repMed.Signals[0].Rule != "pre_invocation_timeouts" ||
			repMed.Signals[0].Severity != "medium" || repMed.Signals[0].ActionScope != scopeProposeOnly ||
			!strings.Contains(repMed.Signals[0].RecommendedAction, "internal/hooks/") ||
			strings.Contains(repMed.Signals[0].RecommendedAction, "internal/search/") {
			t.Fatalf("medium timeout signal = %+v", repMed.Signals)
		}

		// Single-window high timeout rate downgrades to medium under 2-day hysteresis.
		high := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		high.E = SecondBrain{TurnVets: 10, TimedOutTurns: 2, TimeoutRatePct: ptrF(20.0)}
		repDay1 := BuildDiagnosticReport(*high, nil, "global", "")
		if len(repDay1.Signals) != 1 || repDay1.Signals[0].Severity != "medium" {
			t.Fatalf("day1 timeout signal = %+v, want medium under hysteresis", repDay1.Signals)
		}
		// Sustained timeout regression across prior window promotes to high.
		high.Deltas = &WindowDeltas{
			PreviousSessions: 5,
			Metrics: map[string]MetricDelta{
				"E.turn_vets":        {Current: 10, Previous: 10},
				"E.timeout_rate_pct": {Current: 20.0, Previous: 10.0},
			},
		}
		repHigh := BuildDiagnosticReport(*high, nil, "global", "")
		if len(repHigh.Signals) != 1 || repHigh.Signals[0].Severity != "high" {
			t.Fatalf("sustained high timeout signal = %+v", repHigh.Signals)
		}
	})

	t.Run("bash_read_bypass thresholds", func(t *testing.T) {
		underSess := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		underSess.Sessions["agy"] = 4
		underSess.C.BashReadSkips = map[string]int{"agy": 5}
		if rep := BuildDiagnosticReport(*underSess, nil, "global", ""); len(rep.Signals) != 0 {
			t.Fatalf("under minDiagnosticSessions triggered signal: %+v", rep.Signals)
		}
		underSkips := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		underSkips.Sessions["agy"] = 6
		underSkips.C.BashReadSkips = map[string]int{"agy": 2}
		if rep := BuildDiagnosticReport(*underSkips, nil, "global", ""); len(rep.Signals) != 0 {
			t.Fatalf("below 3 skips triggered signal: %+v", rep.Signals)
		}

		med := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		med.Sessions["agy"] = 5
		med.C.BashReadSkips = map[string]int{"agy": 3}
		repMed := BuildDiagnosticReport(*med, nil, "global", "")
		if len(repMed.Signals) != 1 || repMed.Signals[0].Rule != "bash_read_bypass" ||
			repMed.Signals[0].Severity != "medium" || repMed.Signals[0].ActionScope != scopeProposeOnly ||
			!strings.Contains(repMed.Signals[0].RecommendedAction, "internal/hooks/guard/") ||
			!strings.Contains(repMed.Signals[0].RecommendedAction, "internal/readledger/") ||
			strings.Contains(repMed.Signals[0].RecommendedAction, "internal/search/") {
			t.Fatalf("medium bash_read_bypass signal = %+v", repMed.Signals)
		}

		// Single-window high rate downgrades to medium; sustained prior-window rate promotes to high.
		high := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		high.Sessions["agy"] = 5
		high.C.BashReadSkips = map[string]int{"agy": 10}
		repDay1 := BuildDiagnosticReport(*high, nil, "global", "")
		if len(repDay1.Signals) != 1 || repDay1.Signals[0].Severity != "medium" {
			t.Fatalf("day1 bash_read_bypass signal = %+v, want medium under hysteresis", repDay1.Signals)
		}
		high.Deltas = &WindowDeltas{
			PreviousSessions: 5,
			Metrics: map[string]MetricDelta{
				"C.bash_read_skips.agy": {Current: 10, Previous: 4},
			},
		}
		repHigh := BuildDiagnosticReport(*high, nil, "global", "")
		if len(repHigh.Signals) != 1 || repHigh.Signals[0].Severity != "high" {
			t.Fatalf("sustained high bash_read_bypass signal = %+v", repHigh.Signals)
		}
	})

	t.Run("structural_regression multi-factor and deltas plus ActionScope", func(t *testing.T) {
		// Single-factor ProdPkgCycles without worsening delta must emit only prod_pkg_cycles, NOT structural_regression.
		single := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		single.Health.Structural = search.StructuralSignals{ProdPkgCycles: 1, TotalProdPkgs: 4}
		repSingle := BuildDiagnosticReport(*single, nil, "project", "/work/svc")
		if len(repSingle.Signals) != 1 || repSingle.Signals[0].Rule != "prod_pkg_cycles" || repSingle.Signals[0].ActionScope != scopeProposeOnly {
			t.Fatalf("single-factor cycle signal = %+v", repSingle.Signals)
		}

		// Multi-factor (cycles + coupling) triggers structural_regression too.
		multi := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		multi.Health.Structural = search.StructuralSignals{
			ProdPkgCycles: 1, TotalProdPkgs: 4, HiddenCouplingEditPairs: 3, TotalCodeFiles: 10,
		}
		repMulti := BuildDiagnosticReport(*multi, nil, "project", "/work/svc")
		if !hasDiagRule(repMulti.Signals, "structural_regression") {
			t.Fatalf("multi-factor structural_regression missing: %+v", repMulti.Signals)
		}

		// Single risk (large files) WITH positive delta triggers structural_regression.
		deltaOnly := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		deltaOnly.Health.Structural = search.StructuralSignals{TotalCodeFiles: 8, LargeFilesOver350: 3}
		deltaOnly.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{
			"H.structural.large_files_over_350": {Current: 3, Previous: 1, Delta: 2},
		}}
		repDelta := BuildDiagnosticReport(*deltaOnly, nil, "project", "/work/svc")
		if !hasDiagRule(repDelta.Signals, "structural_regression") {
			t.Fatalf("delta-driven structural_regression missing: %+v", repDelta.Signals)
		}

		// Auto-skill scope vs propose_only scope checks.
		sk := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		sk.Sessions["agy"] = 6
		sk.C.GrepCalls["agy"] = 10
		sk.C.SearchGrepRatio["agy"] = ptrF(0.2)
		sk.C.RedundantReads = map[string]int{"agy": 12}
		repSk := BuildDiagnosticReport(*sk, []EvalRow{{Kind: "capability", N: 4, C: 1}}, "global", "")
		for _, rule := range []string{"search_grep_low", "redundant_reads_elevated", "eval_pass_rate_low"} {
			sig, ok := findDiagSignal(repSk.Signals, rule)
			if !ok || sig.ActionScope != scopeAutoSkill || sig.RecommendedAction == "" {
				t.Fatalf("rule %s missing auto_skill action: %+v", rule, sig)
			}
			if rule == "search_grep_low" && (!strings.Contains(sig.RecommendedAction, "fyr ast --slice / fyr search --refs") || strings.Contains(sig.RecommendedAction, "fyr search --slice")) {
				t.Fatalf("search_grep_low RecommendedAction = %q, want fyr ast --slice / fyr search --refs", sig.RecommendedAction)
			}
		}
	})
}

func ptrF(v float64) *float64 { return &v }

func hasDiagRule(sigs []DiagnosticSignal, rule string) bool {
	_, ok := findDiagSignal(sigs, rule)
	return ok
}

func findDiagSignal(sigs []DiagnosticSignal, rule string) (DiagnosticSignal, bool) {
	for _, s := range sigs {
		if s.Rule == rule {
			return s, true
		}
	}
	return DiagnosticSignal{}, false
}

func TestJudgeFailRateCauseAnnotation(t *testing.T) {
	t.Parallel()
	// 1. ERROR-only verdicts (with or without PASSes) must NEVER trigger judge_fail_rate or inflate its denominator.
	for _, tc := range []struct {
		name           string
		passed, errors int
	}{
		{"pass_and_errors", 3, 5},
		{"errors_only_zero_pass", 0, 5},
	} {
		errOnly := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
		errOnly.Health.JudgePassed = tc.passed
		errOnly.Health.JudgeFailed = 0
		errOnly.Health.JudgeError = tc.errors
		if rep := BuildDiagnosticReport(*errOnly, nil, "global", ""); hasDiagRule(rep.Signals, "judge_fail_rate") {
			t.Fatalf("%s: ERROR-only verdicts triggered judge_fail_rate: %+v", tc.name, rep.Signals)
		}
	}

	// 2. Mixed semantic + denied + unclassified + error: denominator stays JudgePassed + JudgeFailed (1 + 4 = 5),
	// FAIL cause bracket lists ONLY semantic/denied/unclassified (never error=), and excluded ERRORs appear separately outside the bracket.
	mixed := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	mixed.Health.JudgePassed = 1
	mixed.Health.JudgeFailed = 4
	mixed.Health.JudgeSemantic = 1
	mixed.Health.JudgeDenied = 1
	mixed.Health.JudgeUnclassified = 2
	mixed.Health.JudgeError = 4
	rep := BuildDiagnosticReport(*mixed, nil, "global", "")
	sig, ok := findDiagSignal(rep.Signals, "judge_fail_rate")
	if !ok {
		t.Fatalf("expected judge_fail_rate signal, got %+v", rep.Signals)
	}
	if sig.SampleSize != 5 || sig.Current != round4(4.0/5.0) {
		t.Fatalf("judge_fail_rate sample=%d current=%v, want sample=5 current=%.4f (error must not change denominator)",
			sig.SampleSize, sig.Current, round4(4.0/5.0))
	}
	wantMixed := "4 of 5 judge verdicts failed (80.0%) [semantic=1, denied=1, unclassified=2]; 4 error verdict(s) excluded"
	if !strings.HasPrefix(sig.Summary, wantMixed) {
		t.Errorf("judge_fail_rate Summary = %q, want prefix %q", sig.Summary, wantMixed)
	}
	if strings.Contains(sig.Summary, "error=") {
		t.Errorf("judge_fail_rate Summary must not mix error= into FAIL cause bracket: %q", sig.Summary)
	}

	// 3. Only denied non-zero omits zero semantic/unclassified and omits excluded error suffix.
	deniedOnly := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	deniedOnly.Health.JudgePassed = 2
	deniedOnly.Health.JudgeFailed = 2
	deniedOnly.Health.JudgeDenied = 2
	repDenied := BuildDiagnosticReport(*deniedOnly, nil, "global", "")
	sigDenied, ok := findDiagSignal(repDenied.Signals, "judge_fail_rate")
	if !ok {
		t.Fatalf("expected judge_fail_rate for deniedOnly, got %+v", repDenied.Signals)
	}
	if !strings.Contains(sigDenied.Summary, "[denied=2]") ||
		strings.Contains(sigDenied.Summary, "semantic=") ||
		strings.Contains(sigDenied.Summary, "unclassified=") ||
		strings.Contains(sigDenied.Summary, "error") {
		t.Errorf("deniedOnly Summary = %q, want only [denied=2]", sigDenied.Summary)
	}

	// 4. Unclassified-only FAILs (e.g. wave-only or legacy empty-cause FAILs) emit [unclassified=N] without error suffix.
	unclassOnly := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	unclassOnly.Health.JudgePassed = 1
	unclassOnly.Health.JudgeFailed = 2
	unclassOnly.Health.JudgeUnclassified = 2
	repUnclass := BuildDiagnosticReport(*unclassOnly, nil, "global", "")
	sigUnclass, ok := findDiagSignal(repUnclass.Signals, "judge_fail_rate")
	if !ok {
		t.Fatalf("expected judge_fail_rate for unclassOnly, got %+v", repUnclass.Signals)
	}
	wantUnclass := "2 of 3 judge verdicts failed (66.7%) [unclassified=2]"
	if !strings.HasPrefix(sigUnclass.Summary, wantUnclass) || strings.Contains(sigUnclass.Summary, "error") {
		t.Errorf("unclassOnly Summary = %q, want prefix %q without error suffix", sigUnclass.Summary, wantUnclass)
	}

	// 5. Legacy zero FAIL causes with excluded ERRORs omits bracket entirely and reports excluded ERRORs separately.
	legacyErr := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	legacyErr.Health.JudgePassed = 1
	legacyErr.Health.JudgeFailed = 2
	legacyErr.Health.JudgeError = 3
	repLegacyErr := BuildDiagnosticReport(*legacyErr, nil, "global", "")
	sigLegacyErr, ok := findDiagSignal(repLegacyErr.Signals, "judge_fail_rate")
	if !ok {
		t.Fatalf("expected judge_fail_rate for legacyErr, got %+v", repLegacyErr.Signals)
	}
	wantLegacyErr := "2 of 3 judge verdicts failed (66.7%); 3 error verdict(s) excluded"
	if !strings.HasPrefix(sigLegacyErr.Summary, wantLegacyErr) {
		t.Errorf("legacyErr Summary = %q, want prefix %q", sigLegacyErr.Summary, wantLegacyErr)
	}
	if strings.Contains(sigLegacyErr.Summary, "[") || strings.Contains(sigLegacyErr.Summary, "error=") {
		t.Errorf("legacyErr Summary unexpectedly bracketed or mixed error=: %q", sigLegacyErr.Summary)
	}

	// 6. Legacy zero causes and zero errors omits both bracket and error suffix.
	legacy := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	legacy.Health.JudgePassed = 1
	legacy.Health.JudgeFailed = 2
	repLegacy := BuildDiagnosticReport(*legacy, nil, "global", "")
	sigLegacy, ok := findDiagSignal(repLegacy.Signals, "judge_fail_rate")
	if !ok {
		t.Fatalf("expected judge_fail_rate for legacy, got %+v", repLegacy.Signals)
	}
	if strings.Contains(sigLegacy.Summary, "[") || strings.Contains(sigLegacy.Summary, "error") {
		t.Errorf("legacy zero-cause Summary unexpectedly annotated: %q", sigLegacy.Summary)
	}
}

func TestJudgeFailRateLegacyUnclassifiedDowngraded(t *testing.T) {
	t.Parallel()
	confirmedDeltas := func() *WindowDeltas {
		m := map[string]MetricDelta{}
		m["F.judge_passed"] = MetricDelta{Current: 2, Previous: 2}
		m["F.judge_failed"] = MetricDelta{Current: 8, Previous: 8}
		return &WindowDeltas{Metrics: m}
	}
	cases := []struct {
		name                            string
		pass, fail, sem, den, unc, errs int
		withPrior                       bool
		wantSev, wantDetailSub          string
		wantLegacyNote                  bool
	}{
		{"all_legacy_high_rate_confirmed", 20, 30, 0, 0, 30, 0, true, "low", "30 of 50 judge verdicts failed (60.0%) [unclassified=30]", true},
		{"all_legacy_med_rate_with_errors", 3, 2, 0, 0, 2, 1, false, "low", "2 of 5 judge verdicts failed (40.0%) [unclassified=2]; 1 error verdict(s) excluded", true},
		{"semantic_present_high_confirmed", 2, 8, 1, 0, 7, 0, true, "high", "[semantic=1, unclassified=7]", false},
		{"semantic_present_medium", 3, 2, 1, 0, 1, 0, false, "medium", "[semantic=1, unclassified=1]", false},
		{"denied_present_high_confirmed", 2, 8, 0, 1, 7, 0, true, "high", "[denied=1, unclassified=7]", false},
		{"denied_present_medium", 3, 2, 0, 1, 1, 0, false, "medium", "[denied=1, unclassified=1]", false},
		{"zero_unclassified_not_downgraded", 2, 3, 0, 0, 0, 0, true, "high", "3 of 5 judge verdicts failed (60.0%)", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
			sum.Health.JudgePassed, sum.Health.JudgeFailed = tc.pass, tc.fail
			sum.Health.JudgeSemantic, sum.Health.JudgeDenied = tc.sem, tc.den
			sum.Health.JudgeUnclassified, sum.Health.JudgeError = tc.unc, tc.errs
			if tc.withPrior {
				sum.Deltas = confirmedDeltas()
			}
			rep := BuildDiagnosticReport(*sum, nil, "global", "")
			sig, ok := findDiagSignal(rep.Signals, "judge_fail_rate")
			if !ok {
				t.Fatalf("expected judge_fail_rate signal, got %+v", rep.Signals)
			}
			if sig.Severity != tc.wantSev {
				t.Errorf("Severity = %q, want %q (summary=%q)", sig.Severity, tc.wantSev, sig.Summary)
			}
			if !strings.Contains(sig.Summary, tc.wantDetailSub) {
				t.Errorf("Summary = %q, want substring %q", sig.Summary, tc.wantDetailSub)
			}
			hasNote := strings.Contains(sig.Summary, "legacy pre-v17 unclassified only")
			if hasNote != tc.wantLegacyNote {
				t.Errorf("Summary legacy note present=%v, want %v (summary=%q)", hasNote, tc.wantLegacyNote, sig.Summary)
			}
		})
	}
}

func TestStructuralRegressionStaticThresholdsAndDeltaRule(t *testing.T) {
	t.Parallel()
	// Static coupling + large files with zero cycles and zero worsening delta must NOT fire structural_regression.
	staticSum := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	staticSum.Health.Structural = search.StructuralSignals{
		HiddenCouplingEditPairs: 5, LargeFilesOver350: 10, TotalCodeFiles: 20,
	}
	if rep := BuildDiagnosticReport(*staticSum, nil, "global", ""); hasDiagRule(rep.Signals, "structural_regression") {
		t.Fatalf("static thresholds without worsening delta fired structural_regression: %+v", rep.Signals)
	}
	// Improving (negative) deltas with static thresholds must NOT fire structural_regression.
	staticSum.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{
		"H.structural.hidden_coupling_edit_pairs": {Current: 5, Previous: 7, Delta: -2},
		"H.structural.large_files_over_350":       {Current: 10, Previous: 12, Delta: -2},
		"H.structural.total_code_files":           {Current: 20, Previous: 20, Delta: 0},
	}}
	if rep := BuildDiagnosticReport(*staticSum, nil, "global", ""); hasDiagRule(rep.Signals, "structural_regression") {
		t.Fatalf("improving structural deltas fired structural_regression: %+v", rep.Signals)
	}
	// Positive worsening delta on static thresholds fires structural_regression with real prior risk count (2 -> 2, delta 0).
	staticSum.Deltas.Metrics["H.structural.hidden_coupling_edit_pairs"] = MetricDelta{Current: 5, Previous: 4, Delta: 1}
	staticSum.Deltas.Metrics["H.structural.large_files_over_350"] = MetricDelta{Current: 10, Previous: 10, Delta: 0}
	repWorse := BuildDiagnosticReport(*staticSum, nil, "global", "")
	sig, ok := findDiagSignal(repWorse.Signals, "structural_regression")
	if !ok || sig.Current != 2 || sig.Previous != 2 || sig.Delta != 0 {
		t.Fatalf("worsening structural_regression = (%+v, %v), want cur=2 prev=2 delta=0", sig, ok)
	}
	// Distinct day-over-day rule classifies as propose_only modularization refactor.
	if sc, act := classifyDiagnosticAction("structural_regression_delta"); sc != scopeProposeOnly || !strings.Contains(act, "modularization") {
		t.Fatalf("classifyDiagnosticAction(structural_regression_delta) = (%q, %q)", sc, act)
	}
}

func TestDiagnosticRunAndEvalPriorWindowBaselines(t *testing.T) {
	t.Parallel()
	sum := newSummary(time.Unix(0, 0), time.Unix(86400, 0))
	sum.Health.JudgePassed, sum.Health.JudgeFailed = 1, 4
	sum.F = WorkSummary{Workers: 4, Failed: 2}
	m := map[string]MetricDelta{}
	m["F.judge_passed"] = MetricDelta{Current: 1, Previous: 2}
	m["F.judge_failed"] = MetricDelta{Current: 4, Previous: 3}
	m["F.workers"] = MetricDelta{Current: 4, Previous: 4}
	m["F.failed"] = MetricDelta{Current: 2, Previous: 1}
	m["eval.pass_rate"] = MetricDelta{Current: 0.5, Previous: 0.75}
	m["eval.graded_runs"] = MetricDelta{Current: 4, Previous: 4}
	sum.Deltas = &WindowDeltas{Metrics: m}
	evals := []EvalRow{{Kind: "capability", N: 4, C: 2}}
	rep := BuildDiagnosticReport(*sum, evals, "global", "")
	for _, tc := range []struct {
		rule             string
		cur, prev, delta float64
	}{
		{"judge_fail_rate", 0.8, 0.6, 0.2},
		{"work_waves_failing", 0.5, 0.25, 0.25},
		{"eval_pass_rate_low", 0.5, 0.75, -0.25},
	} {
		sig, ok := findDiagSignal(rep.Signals, tc.rule)
		if !ok || sig.Current != tc.cur || sig.Previous != tc.prev || sig.Delta != tc.delta {
			t.Errorf("%s = (%+v, %v), want cur=%v prev=%v delta=%v", tc.rule, sig, ok, tc.cur, tc.prev, tc.delta)
		}
	}
	// Below-min-run prior denominators must stay guarded at previous=0.
	m["F.judge_passed"] = MetricDelta{Current: 1, Previous: 1}
	m["F.judge_failed"] = MetricDelta{Current: 4, Previous: 1}
	m["F.workers"] = MetricDelta{Current: 4, Previous: 2}
	m["eval.graded_runs"] = MetricDelta{Current: 4, Previous: 2}
	repLow := BuildDiagnosticReport(*sum, evals, "global", "")
	for _, rule := range []string{"judge_fail_rate", "work_waves_failing", "eval_pass_rate_low"} {
		sig, ok := findDiagSignal(repLow.Signals, rule)
		if !ok || sig.Previous != 0 {
			t.Errorf("below-min-runs %s = (%+v, %v), want prev=0", rule, sig, ok)
		}
	}
}

func TestDiagnosticsFilesNoSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"diagnostics.go", "diagnostics_health.go", "report.go",
		"diagnostics_test.go", "daily_digest_test.go",
		"report/daily_digest.go", "report/daily_digest_recovery.go", "report/daily_digest_test.go",
	} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if cls, ok := redact.FirstNeedle(line); ok {
				t.Errorf("%s:%d matched secret needle %q (would trip fyr gate [secrets])", name, i+1, cls)
			}
		}
	}
}

func seedRejectedProposalBrainDB(t *testing.T, brainPath string, rows ...[4]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(brainPath), 0o700); err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE records(rid INTEGER PRIMARY KEY, scope TEXT NOT NULL, id TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, date TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, project TEXT NOT NULL DEFAULT '', updated TEXT NOT NULL, UNIQUE(scope, id))`,
	}
	for i, r := range rows {
		// r = {kind, status, body, updated}
		body := strings.ReplaceAll(r[2], "'", "''")
		stmts = append(stmts, fmt.Sprintf(
			`INSERT INTO records VALUES (%d, '', 'REC-%d', '%s', '%s', '2026-12-20', 'title-%d', '%s', '', '%s')`,
			i+1, i+1, r[0], r[1], i+1, body, r[3],
		))
	}
	sqliteT(t, brainPath, stmts...)
}

func TestDiagnosticRejectedProposalSuppression(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	const wantSuffix = "; operator-rejected proposal acknowledged"
	const canaryProse = "/Users/alice/secret-proposal-prose"

	t.Run("loadRejectedSignalRules_parsing_expiry_and_allowlist", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		metricsPath := filepath.Join(dir, "metrics.db")
		brainPath := filepath.Join(dir, "brain.db")
		seedRejectedProposalBrainDB(t, brainPath,
			// Fresh RFC3339 Signal: line with sig:global: prefix
			[4]string{"proposal", "rejected", "Target: project\nSignal: sig:global:hidden_coupling\n" + canaryProse, now.Add(-10 * 24 * time.Hour).Format(time.RFC3339)},
			// Fresh 2006-01-02 boundary (exact 30 days) with whole-token allowlist rule
			[4]string{"proposal", "rejected", "Notes on large_files_concentration and god_node_churn in repo.", "2026-11-30"},
			// Expired RFC3339 (> 30 days) must be ignored
			[4]string{"proposal", "rejected", "Signal: structural_regression", now.Add(-(30*24 + 1) * time.Hour).Format(time.RFC3339)},
			// Expired 2006-01-02 (31 days) must be ignored
			[4]string{"proposal", "rejected", "structural_regression", "2026-11-29"},
			// Unparseable updated must be ignored
			[4]string{"proposal", "rejected", "Signal: structural_regression", "not-a-date"},
			// Non-rejected statuses and non-proposal kinds must be ignored
			[4]string{"proposal", "queued", "Signal: structural_regression", now.Format(time.RFC3339)},
			[4]string{"proposal", "applied:abc1234", "Signal: structural_regression", now.Format(time.RFC3339)},
			[4]string{"plan", "rejected", "Signal: structural_regression", now.Format(time.RFC3339)},
			// Substring non-whole-token and non-allowlisted rule must be ignored
			[4]string{"proposal", "rejected", "Metric hidden_coupling_edit_pairs and Signal: prod_pkg_cycles and my_structural_regression", now.Format(time.RFC3339)},
			// Explicit Signal: header must prevent prose mentions of other allowlisted rules from suppressing them
			[4]string{"proposal", "rejected", "Signal: sig:global:judge_fail_rate\nUnrelated to structural_regression in prose.", now.Format(time.RFC3339)},
			// Future-dated updated timestamp must be ignored
			[4]string{"proposal", "rejected", "Signal: structural_regression", now.Add(24 * time.Hour).Format(time.RFC3339)},
			[4]string{"proposal", "rejected", "Signal: structural_regression", "2027-01-05"},
		)

		got := loadRejectedSignalRules(metricsPath, "global", "", now)
		for _, want := range []string{"hidden_coupling", "large_files_concentration", "god_node_churn"} {
			if _, ok := got[want]; !ok {
				t.Errorf("loadRejectedSignalRules missing %q in %v", want, got)
			}
		}
		for _, unwant := range []string{"structural_regression", "prod_pkg_cycles", "hidden_coupling_edit_pairs"} {
			if _, ok := got[unwant]; ok {
				t.Errorf("loadRejectedSignalRules unexpectedly matched %q in %v", unwant, got)
			}
		}
	})

	t.Run("loadRejectedSignalRules_fail_open_missing_corrupt_symlink_dir", func(t *testing.T) {
		t.Parallel()
		// Empty and in-memory paths
		if got := loadRejectedSignalRules("", "global", "", now); got != nil {
			t.Fatalf("empty metricsPath = %v, want nil", got)
		}
		if got := loadRejectedSignalRules(":memory:", "global", "", now); got != nil {
			t.Fatalf(":memory: metricsPath = %v, want nil", got)
		}
		// Missing brain.db
		missingDir := t.TempDir()
		if got := loadRejectedSignalRules(filepath.Join(missingDir, "metrics.db"), "global", "", now); got != nil {
			t.Fatalf("missing brain.db = %v, want nil", got)
		}
		// Corrupt brain.db
		corruptDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(corruptDir, "brain.db"), []byte("not-a-sqlite-db"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := loadRejectedSignalRules(filepath.Join(corruptDir, "metrics.db"), "global", "", now); got != nil {
			t.Fatalf("corrupt brain.db = %v, want nil", got)
		}
		// Symlinked brain.db pointing to valid rejected-proposal DB
		realDir := t.TempDir()
		realBrain := filepath.Join(realDir, "brain.db")
		seedRejectedProposalBrainDB(t, realBrain, [4]string{"proposal", "rejected", "Signal: hidden_coupling", now.Format(time.RFC3339)})
		symDir := t.TempDir()
		if err := os.Symlink(realBrain, filepath.Join(symDir, "brain.db")); err != nil {
			t.Fatal(err)
		}
		if got := loadRejectedSignalRules(filepath.Join(symDir, "metrics.db"), "global", "", now); got != nil {
			t.Fatalf("symlinked brain.db = %v, want nil", got)
		}
		// Non-regular brain.db (directory)
		nonRegDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(nonRegDir, "brain.db"), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := loadRejectedSignalRules(filepath.Join(nonRegDir, "metrics.db"), "global", "", now); got != nil {
			t.Fatalf("directory brain.db = %v, want nil", got)
		}
		// Exclusively locked brain.db fails open within bounded busy_timeout (<= 30 ms).
		busyDir := t.TempDir()
		busyBrain := filepath.Join(busyDir, "brain.db")
		seedRejectedProposalBrainDB(t, busyBrain, [4]string{"proposal", "rejected", "Signal: hidden_coupling", now.Format(time.RFC3339)})
		lockDB, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(busyBrain, 1000))
		if err != nil {
			t.Fatal(err)
		}
		defer lockDB.Close()
		lockDB.SetMaxOpenConns(1)
		if _, err := lockDB.Exec(`PRAGMA locking_mode = EXCLUSIVE`); err != nil {
			t.Fatal(err)
		}
		tx, err := lockDB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`UPDATE records SET title = 'locked' WHERE id = 'REC-1'`); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		defer tx.Rollback()
		start := time.Now()
		if got := loadRejectedSignalRules(filepath.Join(busyDir, "metrics.db"), "global", "", now); got != nil {
			t.Fatalf("locked brain.db = %v, want nil", got)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("locked brain.db stalled for %v (want bounded <= 30ms busy_timeout)", elapsed)
		}
	})

	t.Run("pure_BuildDiagnosticReport_and_suppression_precedence_and_worsening", func(t *testing.T) {
		t.Parallel()
		sum := newSummary(now.AddDate(0, 0, -7), now)
		sum.Health.Structural = search.StructuralSignals{
			HiddenCouplingEditPairs: 10,
			HiddenCouplingRate:      0.50,
			TotalCodeFiles:          20,
			TotalProdPkgs:           8,
		}
		sum.Deltas = &WindowDeltas{
			PreviousSessions: minDiagnosticSessions,
			Metrics: map[string]MetricDelta{
				"H.structural.hidden_coupling_edit_pairs": {Current: 10, Previous: 8, Delta: 2},
			},
		}
		// Exported BuildDiagnosticReport must stay pure (rejected = nil).
		pureRep := BuildDiagnosticReport(*sum, nil, "global", "")
		pureSig, ok := findDiagSignal(pureRep.Signals, "hidden_coupling")
		if !ok || pureSig.Severity != "high" || strings.Contains(pureSig.Summary, wantSuffix) {
			t.Fatalf("BuildDiagnosticReport pure hidden_coupling = (%+v, %v), want high without suffix", pureSig, ok)
		}

		rejected := map[string]struct{}{"hidden_coupling": {}}
		// Exactly +25% (10 vs baseline 8 => 10 <= 8*1.25): suppressed to low with suffix.
		prev8 := &DailyDigest{
			Day:         "2026-12-29",
			ASTSnapshot: search.StructuralSignals{HiddenCouplingEditPairs: 8},
			Signals:     []DigestAction{{SignalID: "sig:global:hidden_coupling", Severity: "high", Rule: "hidden_coupling"}},
		}
		repEq := buildDiagnosticReportWithRejected(*sum, nil, "global", "", prev8, rejected)
		sigEq, ok := findDiagSignal(repEq.Signals, "hidden_coupling")
		if !ok || sigEq.Severity != "low" || !strings.HasSuffix(sigEq.Summary, wantSuffix) {
			t.Fatalf("exact +25%% hidden_coupling = (%+v, %v), want low with suffix", sigEq, ok)
		}

		// > 25% worsening over prevDigest baseline (11 > 8*1.25 = 10): re-escalates to high without suffix.
		sumWorse := *sum
		sumWorse.Health.Structural.HiddenCouplingEditPairs = 11
		repWorse := buildDiagnosticReportWithRejected(sumWorse, nil, "global", "", prev8, rejected)
		sigWorse, ok := findDiagSignal(repWorse.Signals, "hidden_coupling")
		if !ok || sigWorse.Severity != "high" || strings.Contains(sigWorse.Summary, wantSuffix) {
			t.Fatalf(">25%% worsening hidden_coupling = (%+v, %v), want high without suffix", sigWorse, ok)
		}

		// prevDigest baseline (>0) takes precedence over sig.Previous (>0): prevDigest=10 vs cur=11 (<= 12.5) stays suppressed even though sig.Previous=8 (11 > 10).
		prev10 := &DailyDigest{
			Day:         "2026-12-29",
			ASTSnapshot: search.StructuralSignals{HiddenCouplingEditPairs: 10},
		}
		repPrevDigestWins := buildDiagnosticReportWithRejected(sumWorse, nil, "global", "", prev10, rejected)
		sigPD, ok := findDiagSignal(repPrevDigestWins.Signals, "hidden_coupling")
		if !ok || sigPD.Severity != "low" || !strings.HasSuffix(sigPD.Summary, wantSuffix) {
			t.Fatalf("prevDigest precedence hidden_coupling = (%+v, %v), want low with suffix", sigPD, ok)
		}

		// Fallback to sig.Previous when prevDigest is nil: cur=11 > prev=8*1.25 => re-escalates to high.
		repPrevFallback := buildDiagnosticReportWithRejected(sumWorse, nil, "global", "", nil, rejected)
		sigFB, ok := findDiagSignal(repPrevFallback.Signals, "hidden_coupling")
		if !ok || sigFB.Severity != "high" || strings.Contains(sigFB.Summary, wantSuffix) {
			t.Fatalf("sig.Previous fallback >25%% = (%+v, %v), want high without suffix", sigFB, ok)
		}

		// First window (baseline == 0): suppressed to low.
		sumFirst := newSummary(now.AddDate(0, 0, -7), now)
		sumFirst.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 10}
		repFirst := buildDiagnosticReportWithRejected(*sumFirst, nil, "global", "", nil, rejected)
		sigFirst, ok := findDiagSignal(repFirst.Signals, "hidden_coupling")
		if !ok || sigFirst.Severity != "low" || !strings.HasSuffix(sigFirst.Summary, wantSuffix) {
			t.Fatalf("first-window baseline=0 hidden_coupling = (%+v, %v), want low with suffix", sigFirst, ok)
		}

		// Precedence strictly before applyPersistenceHysteresis / isStaticHighSignal:
		// structural_regression with ProdPkgCycles >= 1 is a static high signal, yet rejected suppression downgrades it to low
		// while prod_pkg_cycles itself stays high.
		sumStatic := newSummary(now.AddDate(0, 0, -7), now)
		sumStatic.Health.Structural = search.StructuralSignals{
			ProdPkgCycles: 1, HiddenCouplingEditPairs: 8, TotalCodeFiles: 20, TotalProdPkgs: 8,
		}
		repStatic := buildDiagnosticReportWithRejected(*sumStatic, nil, "global", "", nil, map[string]struct{}{"structural_regression": {}})
		sigSR, ok := findDiagSignal(repStatic.Signals, "structural_regression")
		if !ok || sigSR.Severity != "low" || !strings.HasSuffix(sigSR.Summary, wantSuffix) {
			t.Fatalf("rejected structural_regression before isStaticHighSignal = (%+v, %v), want low with suffix", sigSR, ok)
		}
		sigCyc, ok := findDiagSignal(repStatic.Signals, "prod_pkg_cycles")
		if !ok || sigCyc.Severity != "high" {
			t.Fatalf("prod_pkg_cycles must remain high, got (%+v, %v)", sigCyc, ok)
		}
	})

	t.Run("populateDiagnostics_reads_sibling_brain_db_shape_only", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		s := openT(t, Path(home))
		brainPath := filepath.Join(filepath.Dir(s.path), "brain.db")
		seedRejectedProposalBrainDB(t, brainPath,
			[4]string{"proposal", "rejected", "Signal: sig:global:hidden_coupling\nPrivate note: " + canaryProse, now.Add(-24 * time.Hour).Format(time.RFC3339)},
		)
		sum := newSummary(now.AddDate(0, 0, -7), now)
		sum.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 9, TotalCodeFiles: 20, TotalProdPkgs: 8}
		sum.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{
			"H.structural.hidden_coupling_edit_pairs": {Current: 9, Previous: 9, Delta: 0},
		}}
		if err := s.populateDiagnostics(sum, ShowOptions{Home: home}, now); err != nil {
			t.Fatalf("populateDiagnostics: %v", err)
		}
		if sum.Diagnostics == nil {
			t.Fatal("expected Diagnostics to be populated")
		}
		sig, ok := findDiagSignal(sum.Diagnostics.Signals, "hidden_coupling")
		if !ok || sig.SignalID != "sig:global:hidden_coupling" || sig.Severity != "low" || !strings.HasSuffix(sig.Summary, wantSuffix) {
			t.Fatalf("populateDiagnostics hidden_coupling = (%+v, %v), want low with suffix", sig, ok)
		}
		raw, err := json.Marshal(sum.Diagnostics)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), canaryProse) || strings.Contains(string(raw), "Private note") {
			t.Fatalf("DiagnosticReport leaked raw proposal prose: %s", raw)
		}
	})

	t.Run("project_scoped_rejection_does_not_leak_across_projects", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		s := openT(t, Path(home))
		brainPath := filepath.Join(filepath.Dir(s.path), "brain.db")
		projA := filepath.Join(t.TempDir(), "repo-a")
		projB := filepath.Join(t.TempDir(), "repo-b")
		sqliteT(t, brainPath,
			`CREATE TABLE records(rid INTEGER PRIMARY KEY, scope TEXT NOT NULL, id TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, date TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, project TEXT NOT NULL DEFAULT '', updated TEXT NOT NULL, UNIQUE(scope, id))`,
			fmt.Sprintf(`INSERT INTO records VALUES (1, '', 'PROP-A', 'proposal', 'rejected', '2026-12-29', 'a', 'Signal: hidden_coupling', '%s', '%s')`, projA, now.Add(-2*time.Hour).Format(time.RFC3339)),
		)
		sumA := newSummary(now.AddDate(0, 0, -7), now)
		sumA.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 9, TotalCodeFiles: 20, TotalProdPkgs: 8}
		sumA.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{"H.structural.hidden_coupling_edit_pairs": {Current: 9, Previous: 9, Delta: 0}}}
		if err := s.populateDiagnostics(sumA, ShowOptions{Home: home, Project: projA}, now); err != nil {
			t.Fatalf("populateDiagnostics projA: %v", err)
		}
		sigA, ok := findDiagSignal(sumA.Diagnostics.Signals, "hidden_coupling")
		if !ok || sigA.Severity != "low" || !strings.HasSuffix(sigA.Summary, wantSuffix) {
			t.Fatalf("projA hidden_coupling = (%+v, %v), want suppressed low", sigA, ok)
		}
		sumB := newSummary(now.AddDate(0, 0, -7), now)
		sumB.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 9, TotalCodeFiles: 20, TotalProdPkgs: 8}
		sumB.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{"H.structural.hidden_coupling_edit_pairs": {Current: 9, Previous: 9, Delta: 0}}}
		if err := s.populateDiagnostics(sumB, ShowOptions{Home: home, Project: projB}, now); err != nil {
			t.Fatalf("populateDiagnostics projB: %v", err)
		}
		sigB, ok := findDiagSignal(sumB.Diagnostics.Signals, "hidden_coupling")
		if !ok || sigB.Severity != "high" || strings.Contains(sigB.Summary, wantSuffix) {
			t.Fatalf("projB hidden_coupling = (%+v, %v), want unsuppressed high", sigB, ok)
		}
		sumGlobal := newSummary(now.AddDate(0, 0, -7), now)
		sumGlobal.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 9, TotalCodeFiles: 20, TotalProdPkgs: 8}
		sumGlobal.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{"H.structural.hidden_coupling_edit_pairs": {Current: 9, Previous: 9, Delta: 0}}}
		if err := s.populateDiagnostics(sumGlobal, ShowOptions{Home: home}, now); err != nil {
			t.Fatalf("populateDiagnostics global: %v", err)
		}
		sigG, ok := findDiagSignal(sumGlobal.Diagnostics.Signals, "hidden_coupling")
		if !ok || sigG.Severity != "high" || strings.Contains(sigG.Summary, wantSuffix) {
			t.Fatalf("global hidden_coupling = (%+v, %v), want unsuppressed high (project rejection must not leak)", sigG, ok)
		}
	})

	t.Run("global_scope_accepts_workspace_sig_global_and_blocks_proj_prefix_prose", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		metricsPath := filepath.Join(dir, "metrics.db")
		brainPath := filepath.Join(dir, "brain.db")
		ts := now.Add(-3 * time.Hour).Format(time.RFC3339)
		sqliteT(t, brainPath,
			`CREATE TABLE records(rid INTEGER PRIMARY KEY, scope TEXT NOT NULL, id TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, date TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, project TEXT NOT NULL DEFAULT '', updated TEXT NOT NULL, UNIQUE(scope, id))`,
			fmt.Sprintf(`INSERT INTO records VALUES (1, '', 'P1', 'proposal', 'rejected', '2026-12-30', 'p1', 'Signal: sig:global:hidden_coupling', '/workspace/fyr', '%s')`, ts),
			fmt.Sprintf(`INSERT INTO records VALUES (2, '', 'P2', 'proposal', 'rejected', '2026-12-30', 'p2', 'Daily digest fires sig:global:large_files_concentration and mentions structural_regression', '/workspace/fyr', '%s')`, ts),
			fmt.Sprintf(`INSERT INTO records VALUES (3, '', 'P3', 'proposal', 'rejected', '2026-12-30', 'p3', 'Signal: sig:proj-1df79298:god_node_churn\nNote about sig:global:unrelated', '/workspace/fyr', '%s')`, ts),
			fmt.Sprintf(`INSERT INTO records VALUES (4, '', 'P4', 'proposal', 'rejected', '2026-12-30', 'p4', 'Prose cites sig:proj-1df79298:structural_regression only', '', '%s')`, ts),
		)
		got := loadRejectedSignalRules(metricsPath, "global", "", now)
		for _, want := range []string{"hidden_coupling", "large_files_concentration"} {
			if _, ok := got[want]; !ok {
				t.Errorf("global loadRejectedSignalRules missing %q in %v", want, got)
			}
		}
		for _, unwant := range []string{"god_node_churn", "structural_regression"} {
			if _, ok := got[unwant]; ok {
				t.Errorf("global loadRejectedSignalRules unexpectedly matched %q in %v", unwant, got)
			}
		}
	})

	t.Run("populateDiagnostics_uses_latest_digest_across_gap_for_suppression_only", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		s := openT(t, Path(home))
		brainPath := filepath.Join(filepath.Dir(s.path), "brain.db")
		seedRejectedProposalBrainDB(t, brainPath,
			[4]string{"proposal", "rejected", "Signal: sig:global:hidden_coupling", now.Add(-24 * time.Hour).Format(time.RFC3339)},
		)
		// Prior digest 3 days before now (2026-12-27 vs 2026-12-30): calendar gap.
		if err := SaveDailyDigest(s, DailyDigest{
			Day:         "2026-12-27",
			Verdict:     VerdictSteady,
			ASTSnapshot: search.StructuralSignals{HiddenCouplingEditPairs: 8},
			Signals:     []DigestAction{{SignalID: "sig:global:hidden_coupling", Severity: "high", Rule: "hidden_coupling"}},
		}); err != nil {
			t.Fatalf("SaveDailyDigest: %v", err)
		}
		// Current=11 exceeds 2026-12-27 baseline 8*1.25=10 even though 7d Previous=10 (<=12.5):
		// suppression must re-escalate, while persistence hysteresis sees no consecutive yesterday
		// digest (PreviousSessions < minDiagnosticSessions, no prior window confirmation -> medium 1st window).
		sumWorse := newSummary(now.AddDate(0, 0, -7), now)
		sumWorse.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 11, TotalCodeFiles: 20, TotalProdPkgs: 8}
		sumWorse.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{
			"H.structural.hidden_coupling_edit_pairs": {Current: 11, Previous: 10, Delta: 1},
		}}
		if err := s.populateDiagnostics(sumWorse, ShowOptions{Home: home}, now); err != nil {
			t.Fatalf("populateDiagnostics worse: %v", err)
		}
		sigWorse, ok := findDiagSignal(sumWorse.Diagnostics.Signals, "hidden_coupling")
		if !ok || sigWorse.Severity != "high" || strings.Contains(sigWorse.Summary, wantSuffix) {
			t.Fatalf("gap-baseline worsening hidden_coupling = (%+v, %v), want re-escalated high without suffix", sigWorse, ok)
		}
		// Current=8 matches 2026-12-27 baseline=8 (0% change) even though 7d Previous=5 (8 > 5*1.25):
		// suppression must stay acknowledged (low with suffix), never falsely re-escalating on a gap.
		sumSteady := newSummary(now.AddDate(0, 0, -7), now)
		sumSteady.Health.Structural = search.StructuralSignals{HiddenCouplingEditPairs: 8, TotalCodeFiles: 20, TotalProdPkgs: 8}
		sumSteady.Deltas = &WindowDeltas{Metrics: map[string]MetricDelta{
			"H.structural.hidden_coupling_edit_pairs": {Current: 8, Previous: 5, Delta: 3},
		}}
		if err := s.populateDiagnostics(sumSteady, ShowOptions{Home: home}, now); err != nil {
			t.Fatalf("populateDiagnostics steady: %v", err)
		}
		sigSteady, ok := findDiagSignal(sumSteady.Diagnostics.Signals, "hidden_coupling")
		if !ok || sigSteady.Severity != "low" || !strings.HasSuffix(sigSteady.Summary, wantSuffix) {
			t.Fatalf("gap-baseline steady hidden_coupling = (%+v, %v), want suppressed low with suffix", sigSteady, ok)
		}
		// Consecutive-day persistence hysteresis must STILL require yesterday (2026-12-29), not 2026-12-27:
		// a non-rejected high signal (retry_loops_elevated) confirmed only on 2026-12-27 must stay 1st-window medium.
		if err := SaveDailyDigest(s, DailyDigest{
			Day:         "2026-12-27",
			Verdict:     VerdictRegress,
			ASTSnapshot: search.StructuralSignals{HiddenCouplingEditPairs: 8},
			Signals:     []DigestAction{{SignalID: "sig:global:retry_loops_elevated", Severity: "high", Rule: "retry_loops_elevated"}},
		}); err != nil {
			t.Fatalf("SaveDailyDigest retry: %v", err)
		}
		sumHyst := newSummary(now.AddDate(0, 0, -7), now)
		sumHyst.Sessions["agy"] = 10
		sumHyst.D.RetryLoops["agy"] = 25
		if err := s.populateDiagnostics(sumHyst, ShowOptions{Home: home}, now); err != nil {
			t.Fatalf("populateDiagnostics hysteresis: %v", err)
		}
		sigHyst, ok := findDiagSignal(sumHyst.Diagnostics.Signals, "retry_loops_elevated")
		if !ok || sigHyst.Severity != "medium" || !strings.Contains(sigHyst.Summary, "awaiting 2-day persistence") {
			t.Fatalf("gap-day hysteresis retry_loops_elevated = (%+v, %v), want medium awaiting 2-day persistence", sigHyst, ok)
		}
	})
}
