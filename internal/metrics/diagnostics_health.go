package metrics

import (
	"fmt"
	"strings"

	"github.com/kesokaj/fyr/internal/search"
)

const (
	ruleDirectShellRead           = "bash_read_bypass"
	ruleStructuralRegressionDelta = "structural_regression_delta"
	scopeAutoSkill                = "auto_skill"
	scopeProposeOnly              = "propose_only"
	minDirectShellReads           = 3
	directShellReadMedRate        = 0.25
	directShellReadHighRate       = 1.00
	minTimeoutRatePct             = 5.0
	highTimeoutRatePct            = 15.0
	largeFileSpikeRatio           = 0.25
	minLargeFileSpikeCnt          = 3
)

func appendHealthRegressionSignals(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	out = appendPreInvocationTimeoutSignal(out, sum, pfx)
	out = appendDirectShellReadSignal(out, sum, pfx)
	return appendStructuralRegressionSignal(out, sum, pfx)
}

func appendPreInvocationTimeoutSignal(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	if sum.E.TurnVets < minDiagnosticRuns || sum.E.TimeoutRatePct == nil || *sum.E.TimeoutRatePct < minTimeoutRatePct {
		return out
	}
	cur := round4(*sum.E.TimeoutRatePct)
	prev := priorMetricVal(sum, "E.timeout_rate_pct")
	sev := pickSev(cur >= highTimeoutRatePct, "high", "medium")
	msg := fmt.Sprintf("PreInvocation timed out on %d of %d turns (%.1f%%)", sum.E.TimedOutTurns, sum.E.TurnVets, cur)
	return append(out, makeSignal(pfx, "pre_invocation_timeouts", sev, "E.timeout_rate_pct", cur, prev, sum.E.TurnVets, msg))
}

func appendDirectShellReadSignal(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	sessions := max(sum.Sessions["agy"], sum.Health.MainSessions)
	if sessions < minDiagnosticSessions {
		return out
	}
	skips := sum.C.BashReadSkips["agy"]
	if skips < minDirectShellReads {
		return out
	}
	rate := float64(skips) / float64(sessions)
	if rate < directShellReadMedRate {
		return out
	}
	prev := priorMetricVal(sum, "C.bash_read_skips.agy")
	sev := pickSev(rate >= directShellReadHighRate, "high", "medium")
	msg := fmt.Sprintf("%d direct shell file reads skipped read_file ledger across %d sessions (%.2f/session)", skips, sessions, rate)
	return append(out, makeSignal(pfx, ruleDirectShellRead, sev, "C.bash_read_skips.agy", float64(skips), prev, sessions, msg))
}

func appendStructuralRegressionSignal(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	st := sum.Health.Structural
	cycleRisk := st.ProdPkgCycles >= minProdPkgCycles
	couplingRisk := st.HiddenCouplingEditPairs >= minHiddenCouplingPairs
	largeRisk := st.TotalCodeFiles >= minDiagnosticSessions && st.LargeFilesOver350 >= minLargeFileSpikeCnt &&
		float64(st.LargeFilesOver350)/float64(st.TotalCodeFiles) >= largeFileSpikeRatio
	activeRisks := countTrue(cycleRisk, couplingRisk, largeRisk)
	worsened := structuralDeltaCount(sum)
	if activeRisks == 0 || (worsened <= 0 && !(cycleRisk && activeRisks >= 2)) {
		return out
	}
	score := max(activeRisks, worsened)
	sev := pickSev(cycleRisk || activeRisks >= 2, "high", "medium")
	msg := fmt.Sprintf("structural regression across %d risk(s) (cycles=%d, co_edit=%d, large_files=%d/%d)",
		score, st.ProdPkgCycles, st.HiddenCouplingEditPairs, st.LargeFilesOver350, st.TotalCodeFiles)
	return append(out, makeSignal(pfx, "structural_regression", sev, "H.structural.regression",
		float64(score), priorStructuralRiskCount(sum), max(st.TotalCodeFiles, st.TotalProdPkgs), msg))
}

func structuralDeltaCount(sum Summary) int {
	if sum.Deltas == nil || len(sum.Deltas.Metrics) == 0 {
		return 0
	}
	n := 0
	for _, mName := range []string{
		"H.structural.prod_pkg_cycles",
		"H.structural.hidden_coupling_edit_pairs",
		"H.structural.large_files_over_350",
	} {
		if md, ok := sum.Deltas.Metrics[mName]; ok && md.Delta > 0 {
			n++
		}
	}
	return n
}

func countTrue(flags ...bool) int {
	n := 0
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

func assignDiagnosticActions(signals []DiagnosticSignal) {
	for i := range signals {
		scope, action := classifyDiagnosticAction(signals[i].Rule)
		if signals[i].ActionScope == "" {
			signals[i].ActionScope = scope
		}
		if signals[i].RecommendedAction == "" {
			signals[i].RecommendedAction = action
		}
	}
}

func classifyDiagnosticAction(rule string) (string, string) {
	switch rule {
	case "search_grep_low":
		return scopeAutoSkill, "Update skills/ guidance to use fyr ast --slice / fyr search --refs before grep/rg."
	case "redundant_reads_elevated", "redundant_reads_high":
		return scopeAutoSkill, "Update skills/ guidance to use ranged reads and honor read-ledger hints."
	case "eval_pass_rate_low":
		return scopeAutoSkill, "Update failing skill instructions under skills/ and re-run fyr eval."
	case "pre_invocation_timeouts":
		return scopeProposeOnly, "Propose Go hook fast-path optimization in internal/hooks/ (propose_only)."
	case ruleDirectShellRead:
		return scopeProposeOnly, "Propose PreToolUse bash guard tightening in internal/hooks/guard/ and internal/readledger/ (propose_only)."
	case "structural_regression", ruleStructuralRegressionDelta, "prod_pkg_cycles", "hidden_coupling", "large_files_concentration", "god_node_churn":
		return scopeProposeOnly, "Propose modularization or dependency decoupling refactor (propose_only)."
	default:
		return scopeProposeOnly, "Open proposal or bug record for operator review (propose_only)."
	}
}

func severityRank(sev string) int {
	switch sev {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func pickSev(cond bool, t, f string) string {
	if cond {
		return t
	}
	return f
}

func priorMetricVal(sum Summary, key string) float64 {
	if sum.Deltas != nil && sum.Deltas.PreviousSessions >= minDiagnosticSessions {
		if md, ok := sum.Deltas.Metrics[key]; ok {
			return md.Previous
		}
	}
	return 0
}

func priorKneeRate(sum Summary) float64 {
	if sum.Deltas != nil && sum.Deltas.PreviousSessions >= minDiagnosticSessions && sum.Deltas.KneeRatePct != nil {
		return round4(sum.Deltas.KneeRatePct.Previous / 100.0)
	}
	return 0
}

func priorJudgeFailRate(sum Summary) float64 {
	if sum.Deltas == nil || len(sum.Deltas.Metrics) == 0 {
		return 0
	}
	passed := sum.Deltas.Metrics["F.judge_passed"].Previous
	failed := sum.Deltas.Metrics["F.judge_failed"].Previous
	tot := passed + failed
	if passed < 0 || failed < 0 || tot < minDiagnosticRuns {
		return 0
	}
	return round4(failed / tot)
}

func priorWorkWaveFailRate(sum Summary) float64 {
	if sum.Deltas == nil || len(sum.Deltas.Metrics) == 0 {
		return 0
	}
	workers := sum.Deltas.Metrics["F.workers"].Previous
	failed := sum.Deltas.Metrics["F.failed"].Previous
	if workers < minDiagnosticRuns || failed < 0 {
		return 0
	}
	return round4(failed / workers)
}

func priorEvalPassRate(sum Summary) float64 {
	if sum.Deltas == nil || len(sum.Deltas.Metrics) == 0 {
		return 0
	}
	md, ok := sum.Deltas.Metrics["eval.pass_rate"]
	if !ok {
		return 0
	}
	if runs, hasRuns := sum.Deltas.Metrics["eval.graded_runs"]; hasRuns && runs.Previous < minDiagnosticRuns {
		return 0
	}
	return round4(md.Previous)
}

func priorStructuralRiskCount(sum Summary) float64 {
	if sum.Deltas == nil || len(sum.Deltas.Metrics) == 0 {
		return 0
	}
	m := sum.Deltas.Metrics
	prevCycles, hasCycles := m["H.structural.prod_pkg_cycles"]
	prevCoupling, hasCoupling := m["H.structural.hidden_coupling_edit_pairs"]
	prevLarge, hasLarge := m["H.structural.large_files_over_350"]
	prevFiles, hasFiles := m["H.structural.total_code_files"]
	if !hasCycles && !hasCoupling && !hasLarge {
		return 0
	}
	cycleRisk := hasCycles && prevCycles.Previous >= minProdPkgCycles
	couplingRisk := hasCoupling && prevCoupling.Previous >= minHiddenCouplingPairs
	largeRisk := hasLarge && hasFiles && prevFiles.Previous >= minDiagnosticSessions &&
		prevLarge.Previous >= minLargeFileSpikeCnt && prevLarge.Previous/prevFiles.Previous >= largeFileSpikeRatio
	return float64(countTrue(cycleRisk, couplingRisk, largeRisk))
}

func buildDiagnosticReportWithRejected(sum Summary, evals []EvalRow, scope, projectRoot string, prevDigest *DailyDigest, rejected map[string]struct{}) DiagnosticReport {
	return buildDiagnosticReportWithDigests(sum, evals, scope, projectRoot, prevDigest, prevDigest, rejected)
}

func buildDiagnosticReportWithDigests(sum Summary, evals []EvalRow, scope, projectRoot string, consecPrevDigest, latestPrevDigest *DailyDigest, rejected map[string]struct{}) DiagnosticReport {
	normScope, idPrefix := resolveDiagnosticScope(scope, projectRoot)
	var raw []DiagnosticSignal
	raw = appendSessionSignals(raw, sum, idPrefix)
	raw = appendAdherenceSignals(raw, sum, idPrefix)
	raw = appendStructuralSignals(raw, sum, idPrefix)
	raw = appendHealthRegressionSignals(raw, sum, idPrefix)
	raw = appendRunAndEvalSignals(raw, sum, evals, normScope, idPrefix)
	applyRejectedProposalSuppression(raw, latestPrevDigest, rejected)
	applyPersistenceHysteresis(raw, sum, consecPrevDigest)
	signals := dedupAndSortSignals(raw)
	assignDiagnosticActions(signals)
	genAt := sum.Window["until"]
	if genAt == "" {
		genAt = "1970-01-01"
	}
	return DiagnosticReport{
		Scope:       normScope,
		GeneratedAt: printable(genAt),
		Signals:     signals,
	}
}

func applyRejectedProposalSuppression(signals []DiagnosticSignal, prevDigest *DailyDigest, rejected map[string]struct{}) {
	if len(rejected) == 0 {
		return
	}
	for i := range signals {
		if _, ok := rejected[signals[i].Rule]; !ok {
			continue
		}
		baseline := rejectedSignalBaseline(signals[i], prevDigest)
		if baseline > 0 && signals[i].Current > baseline*rejectedSignalWorsenMultiplier {
			continue
		}
		signals[i].Severity = "low"
		if !strings.HasSuffix(signals[i].Summary, rejectedSignalSuffix) {
			signals[i].Summary += rejectedSignalSuffix
		}
	}
}

func rejectedSignalBaseline(sig DiagnosticSignal, prevDigest *DailyDigest) float64 {
	if b := prevDigestSignalBaseline(sig.Rule, prevDigest); b > 0 {
		return b
	}
	if sig.Previous > 0 {
		return sig.Previous
	}
	return 0
}

func prevDigestSignalBaseline(rule string, prevDigest *DailyDigest) float64 {
	if prevDigest == nil {
		return 0
	}
	st := prevDigest.ASTSnapshot
	switch rule {
	case "hidden_coupling":
		return float64(st.HiddenCouplingEditPairs)
	case "large_files_concentration":
		return float64(st.LargeFilesOver350)
	case "god_node_churn":
		return st.GodNodeChurnRate
	case "structural_regression":
		return float64(structuralRiskCount(st))
	default:
		return 0
	}
}

func structuralRiskCount(st search.StructuralSignals) int {
	cycleRisk := st.ProdPkgCycles >= minProdPkgCycles
	couplingRisk := st.HiddenCouplingEditPairs >= minHiddenCouplingPairs
	largeRisk := st.TotalCodeFiles >= minDiagnosticSessions && st.LargeFilesOver350 >= minLargeFileSpikeCnt &&
		float64(st.LargeFilesOver350)/float64(st.TotalCodeFiles) >= largeFileSpikeRatio
	return countTrue(cycleRisk, couplingRisk, largeRisk)
}

func applyPersistenceHysteresis(signals []DiagnosticSignal, sum Summary, prevDigest *DailyDigest) {
	for i := range signals {
		if signals[i].Severity != "high" || isStaticHighSignal(signals[i].Rule, sum) {
			continue
		}
		if isHighConfirmedByPriorDigest(signals[i].Rule, prevDigest) || isHighConfirmedByPriorWindow(signals[i].Rule, sum) {
			continue
		}
		signals[i].Severity = "medium"
		signals[i].Summary += " (1st window; awaiting 2-day persistence)"
	}
}

func isStaticHighSignal(rule string, sum Summary) bool {
	if rule == "prod_pkg_cycles" {
		return true
	}
	return rule == "structural_regression" && sum.Health.Structural.ProdPkgCycles >= minProdPkgCycles
}

func isHighConfirmedByPriorDigest(rule string, prevDigest *DailyDigest) bool {
	if prevDigest == nil {
		return false
	}
	for _, s := range prevDigest.Signals {
		if s.Rule != rule {
			continue
		}
		if s.Severity == "high" || s.Severity == "medium" {
			return true
		}
		if s.Severity == "low" && strings.HasSuffix(s.Summary, rejectedSignalSuffix) {
			return true
		}
	}
	return false
}

func isHighConfirmedByPriorWindow(rule string, sum Summary) bool {
	if sum.Deltas == nil {
		return false
	}
	pv := func(k string) float64 { return sum.Deltas.Metrics[k].Previous }
	prevSess := max(sum.Deltas.PreviousSessions, int(pv("H.main_sessions")))
	prevSubDenom := max(prevSess, int(pv("subagents.agy")))
	if ok, handled := priorWindowSessionRuleConfirmed(rule, sum.Deltas, pv, prevSess, prevSubDenom); handled {
		return ok
	}
	return priorWindowRunRuleConfirmed(rule, sum.Deltas, pv, prevSess)
}

func priorWindowSessionRuleConfirmed(rule string, d *WindowDeltas, pv func(string) float64, prevSess, prevSubDenom int) (bool, bool) {
	if prevSess < minDiagnosticSessions {
		switch rule {
		case "context_knee_rate", "tool_error_rate_high", "subagents_over_budget", "guarded_downgrades",
			"search_grep_low", "retry_loops_elevated", "redundant_reads_elevated", "corrections_elevated",
			"escaped_bugs_present", ruleDirectShellRead, "god_node_churn":
			return false, true
		}
	}
	switch rule {
	case "context_knee_rate":
		return d.KneeRatePct != nil && d.KneeRatePct.Previous >= 25.0, true
	case "tool_error_rate_high":
		errRate := pv("D.tool_error_rate.agy")
		if d.ToolErrorRatePct != nil {
			errRate = d.ToolErrorRatePct.Previous / 100.0
		}
		return pv("B.tool_calls.agy") >= 10 && errRate >= 0.08, true
	case "subagents_over_budget":
		c := pv("H.subagents_over_budget")
		return c >= 2 && c/float64(prevSubDenom) >= subagentOverBudgetMedRate, true
	case "guarded_downgrades":
		c := pv("H.guarded_downgrades")
		return c >= 1 && c/float64(prevSubDenom) >= guardedDowngradeMedRate, true
	case "search_grep_low":
		return pv("C.grep_calls.agy") >= 5 && d.SearchGrepRatio != nil && d.SearchGrepRatio.Previous < 1.0, true
	case "retry_loops_elevated":
		c := pv("D.retry_loops.agy")
		return c >= 5 && c/float64(prevSess) >= retryLoopsMedRate, true
	case "redundant_reads_elevated":
		c := pv("C.redundant_reads.agy")
		return c >= 5 && c/float64(prevSess) >= redundantReadsMedRate, true
	case "corrections_elevated":
		c := pv("A.corrections")
		return c >= 3 && c/float64(prevSess) >= correctionsMedRate, true
	case "escaped_bugs_present":
		c := pv("A.escaped_bugs")
		return c >= 2 && c/float64(prevSess) >= escapedBugsMedRate, true
	case ruleDirectShellRead:
		c := pv("C.bash_read_skips.agy")
		return c >= minDirectShellReads && c/float64(prevSess) >= directShellReadMedRate, true
	case "god_node_churn":
		hits := pv("H.structural.god_node_clamp_hits") + pv("H.structural.god_node_repeat_reads")
		return hits >= 5 && (pv("H.structural.god_node_churn_rate") >= godNodeChurnMedRate || hits/float64(prevSess) >= godNodeHitsPerSessMed), true
	}
	return false, false
}

func priorWindowRunRuleConfirmed(rule string, d *WindowDeltas, pv func(string) float64, _ int) bool {
	switch rule {
	case "low_session_outcome":
		return pv("A.ratings_count") >= minDiagnosticSessions && d.MeanOutcomeScore != nil && d.MeanOutcomeScore.Previous < 3.5
	case "pre_invocation_timeouts":
		return pv("E.turn_vets") >= minDiagnosticRuns && pv("E.timeout_rate_pct") >= minTimeoutRatePct
	case "hidden_coupling":
		return pv("H.structural.hidden_coupling_edit_pairs") >= minHiddenCouplingPairs
	case "structural_regression":
		return pv("H.structural.prod_pkg_cycles") >= minProdPkgCycles || pv("H.structural.hidden_coupling_edit_pairs") >= minHiddenCouplingPairs
	case "judge_fail_rate":
		tot := pv("F.judge_passed") + pv("F.judge_failed")
		return tot >= minDiagnosticRuns && pv("F.judge_failed")/tot >= 0.33
	case "work_waves_failing":
		return pv("F.workers") >= minDiagnosticRuns && pv("F.failed")/pv("F.workers") >= 0.33
	case "dream_runs_failing":
		return pv("H.background_runs.dream.runs") >= minDiagnosticRuns && pv("H.background_runs.dream.failed")/pv("H.background_runs.dream.runs") >= 0.33
	case "auto_runs_failing":
		return pv("H.background_runs.auto.runs") >= minDiagnosticRuns && pv("H.background_runs.auto.failed")/pv("H.background_runs.auto.runs") >= 0.33
	case "eval_pass_rate_low":
		md, ok := d.Metrics["eval.pass_rate"]
		if !ok || md.Previous >= 0.85 {
			return false
		}
		if runs, hasRuns := d.Metrics["eval.graded_runs"]; hasRuns && runs.Previous < minDiagnosticRuns {
			return false
		}
		return true
	}
	return false
}
