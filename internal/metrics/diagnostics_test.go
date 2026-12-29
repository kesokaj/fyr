package metrics

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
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
