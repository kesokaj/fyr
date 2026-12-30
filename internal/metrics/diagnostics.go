package metrics

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/metrics/report"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

const (
	minDiagnosticSessions  = 5
	minDiagnosticRuns      = 3
	minHiddenCouplingPairs = 3
	minProdPkgCycles       = 1

	subagentOverBudgetMedRate  = 0.10
	subagentOverBudgetHighRate = 0.25
	guardedDowngradeMedRate    = 0.05
	guardedDowngradeHighRate   = 0.15
	correctionsMedRate         = 0.10
	correctionsHighRate        = 0.25
	escapedBugsMedRate         = 0.05
	escapedBugsHighRate        = 0.15
	retryLoopsMedRate          = 0.50
	retryLoopsHighRate         = 2.00
	redundantReadsLowRate      = 0.25
	redundantReadsMedRate      = 1.00
	redundantReadsHighRate     = 3.00
	godNodeChurnMedRate        = 0.15
	godNodeChurnHighRate       = 0.35
	godNodeHitsPerSessMed      = 0.50
	godNodeHitsPerSessHigh     = 2.00

	rejectedProposalMaxAgeDays     = 30
	rejectedSignalWorsenMultiplier = 1.25
	rejectedSignalSuffix           = report.RejectedSignalSuffix
	maxRejectedProposalRows        = 500
	maxRejectedProposalBodyBytes   = 64 << 10
)

var (
	suppressibleSignalRules = map[string]struct{}{
		"hidden_coupling":           {},
		"structural_regression":     {},
		"large_files_concentration": {},
		"god_node_churn":            {},
	}
	scopedSignalIDRe = regexp.MustCompile(`(?i)\b(sig:(?:global|proj-[0-9a-f]{8}):)([a-z0-9_]+)\b`)
)

type (
	// DiagnosticSignal is one strictly shape-only ranked diagnostic finding.
	DiagnosticSignal = report.DiagnosticSignal
	// DiagnosticReport holds ranked, deduplicated, shape-only diagnostic signals.
	DiagnosticReport = report.DiagnosticReport
)

// BuildDiagnosticReport computes a deterministic, deduplicated, strictly
// shape-only DiagnosticReport with zero raw paths, prose, labels, or tool args.
func BuildDiagnosticReport(sum Summary, evals []EvalRow, scope, projectRoot string) DiagnosticReport {
	return buildDiagnosticReport(sum, evals, scope, projectRoot, nil)
}

func buildDiagnosticReport(sum Summary, evals []EvalRow, scope, projectRoot string, prevDigest *DailyDigest) DiagnosticReport {
	return buildDiagnosticReportWithRejected(sum, evals, scope, projectRoot, prevDigest, nil)
}

func (s *Store) populateDiagnostics(sum *Summary, o ShowOptions, now time.Time) error {
	if o.SkipDeltas || o.Label != "" {
		return nil
	}
	scope := "global"
	if strings.TrimSpace(o.Project) != "" {
		scope = "project"
	}
	var evalRows []EvalRow
	var prevDigest, latestDigest *DailyDigest
	if scope == "global" {
		evalRows = evalRowsFromSummary(sum)
		day := now.UTC().Format("2006-01-02")
		if pd, derr := PreviousDailyDigest(s, day); derr == nil && pd != nil {
			latestDigest = pd
			if pd.Day == priorDayString(day) {
				prevDigest = pd
			}
		}
	}
	rejected := loadRejectedSignalRules(s.path, scope, o.Project, now)
	rep := buildDiagnosticReportWithDigests(*sum, evalRows, scope, o.Project, prevDigest, latestDigest, rejected)
	rep.GeneratedAt = now.UTC().Format(time.RFC3339)
	sum.Diagnostics = &rep
	return nil
}

func loadRejectedSignalRules(metricsPath, scope, projectRoot string, now time.Time) map[string]struct{} {
	clean := strings.TrimSpace(metricsPath)
	if clean == "" || clean == ":memory:" {
		return nil
	}
	brainPath := filepath.Join(filepath.Dir(clean), "brain.db")
	if err := checkRegularMetricsReadOnly(brainPath); err != nil {
		return nil
	}
	db, err := sql.Open("sqlite", sqliteutil.DSNReadOnlyWithBusyTimeout(brainPath, HookReadOnlyBusyTimeoutMS))
	if err != nil {
		return nil
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if now.IsZero() {
		now = time.Now()
	}
	nowUTC := now.UTC()
	cutoff := nowUTC.AddDate(0, 0, -rejectedProposalMaxAgeDays-1).Format("2006-01-02")
	ceiling := nowUTC.AddDate(0, 0, 2).Format("2006-01-02")
	q, args := buildRejectedProposalQuery(scope, projectRoot, cutoff, ceiling)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	normScope, expectedPrefix := resolveDiagnosticScope(scope, projectRoot)
	out := map[string]struct{}{}
	for rows.Next() {
		var rowProject, body, updated string
		if err := rows.Scan(&rowProject, &body, &updated); err != nil {
			return nil
		}
		if isRejectedProposalFresh(updated, nowUTC) {
			reqGlobal := normScope == "global" && strings.TrimSpace(rowProject) != ""
			extractRejectedSignalRules(body, expectedPrefix, reqGlobal, out)
		}
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func buildRejectedProposalQuery(scope, projectRoot, cutoff, ceiling string) (string, []any) {
	q := `SELECT project, substr(body, 1, ?), updated FROM records WHERE scope = '' AND kind = 'proposal' AND status = 'rejected' AND updated >= ? AND updated <= ?`
	args := []any{maxRejectedProposalBodyBytes, cutoff, ceiling}
	if strings.EqualFold(strings.TrimSpace(scope), "project") && strings.TrimSpace(projectRoot) != "" {
		q += ` AND (project = '' OR project = ?)`
		args = append(args, filepath.Clean(strings.TrimSpace(projectRoot)))
	} else {
		q += ` AND (project = '' OR instr(lower(body), 'sig:global:') > 0)`
	}
	return q + ` ORDER BY updated DESC LIMIT ?`, append(args, maxRejectedProposalRows)
}

func isRejectedProposalFresh(updated string, nowUTC time.Time) bool {
	s := strings.TrimSpace(updated)
	if s == "" {
		return false
	}
	maxAge := rejectedProposalMaxAgeDays * 24 * time.Hour
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		age := nowUTC.Sub(ts.UTC())
		return age >= -time.Minute && age <= maxAge
	}
	if ts, err := time.Parse("2006-01-02", s); err == nil {
		nowDay := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
		age := nowDay.Sub(ts)
		return age >= 0 && age <= maxAge
	}
	return false
}

func extractRejectedSignalRules(body, expectedPrefix string, requireGlobalPrefix bool, out map[string]struct{}) {
	if extractRejectedSignalHeaders(body, expectedPrefix, requireGlobalPrefix, out) {
		return
	}
	extractRejectedSignalProse(body, expectedPrefix, requireGlobalPrefix, out)
}

func extractRejectedSignalHeaders(body, expectedPrefix string, requireGlobalPrefix bool, out map[string]struct{}) bool {
	hasHeader := false
	for _, line := range strings.Split(body, "\n") {
		pfx, rule, isHdr := parseSignalHeaderLine(line)
		if !isHdr {
			continue
		}
		hasHeader = true
		if rule != "" && signalPrefixAllowed(pfx, expectedPrefix, requireGlobalPrefix) {
			out[rule] = struct{}{}
		}
	}
	return hasHeader
}

func extractRejectedSignalProse(body, expectedPrefix string, requireGlobalPrefix bool, out map[string]struct{}) {
	for _, m := range scopedSignalIDRe.FindAllStringSubmatch(body, -1) {
		pfx, rule := strings.ToLower(m[1]), strings.ToLower(m[2])
		if _, ok := suppressibleSignalRules[rule]; ok && signalPrefixAllowed(pfx, expectedPrefix, requireGlobalPrefix) {
			out[rule] = struct{}{}
		}
	}
	if requireGlobalPrefix {
		return
	}
	stripped := scopedSignalIDRe.ReplaceAllString(body, " ")
	for _, tok := range strings.FieldsFunc(stripped, func(r rune) bool { return !isSignalTokenRune(r) }) {
		low := strings.ToLower(tok)
		if _, ok := suppressibleSignalRules[low]; ok {
			out[low] = struct{}{}
		}
	}
}

func signalPrefixAllowed(pfx, expectedPrefix string, requireGlobalPrefix bool) bool {
	if requireGlobalPrefix {
		return pfx == "sig:global:"
	}
	return signalHeaderMatchesScope(pfx, expectedPrefix)
}

func parseSignalHeaderLine(line string) (string, string, bool) {
	trimmed := strings.TrimSpace(line)
	var rest string
	switch {
	case len(trimmed) >= len("signal:") && strings.EqualFold(trimmed[:len("signal:")], "signal:"):
		rest = trimmed[len("signal:"):]
	case len(trimmed) >= len("signal_id:") && strings.EqualFold(trimmed[:len("signal_id:")], "signal_id:"):
		rest = trimmed[len("signal_id:"):]
	default:
		return "", "", false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", "", true
	}
	tok := strings.Trim(fields[0], ",.;()[]{}`\"'")
	pfx := ""
	if idx := strings.LastIndexByte(tok, ':'); idx >= 0 {
		pfx = strings.ToLower(tok[:idx+1])
		tok = tok[idx+1:]
	}
	low := strings.ToLower(tok)
	if _, ok := suppressibleSignalRules[low]; !ok {
		return pfx, "", true
	}
	return pfx, low, true
}

func signalHeaderMatchesScope(pfx, expectedPrefix string) bool {
	return pfx == "" || pfx == "sig:global:" || pfx == expectedPrefix
}

func isSignalTokenRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}

func resolveDiagnosticScope(scope, projectRoot string) (string, string) {
	sc := strings.ToLower(strings.TrimSpace(scope))
	root := strings.TrimSpace(projectRoot)
	if sc == "global" || root == "" {
		return "global", "sig:global:"
	}
	h := sha256.Sum256([]byte(filepath.Clean(root)))
	return "project", "sig:proj-" + hex.EncodeToString(h[:])[:8] + ":"
}

func appendSessionSignals(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	sessions := max(sum.Sessions["agy"], sum.Health.MainSessions)
	if sessions >= minDiagnosticSessions {
		kneeRate := round4(float64(sum.Health.SessionsOverKnee) / float64(sessions))
		if kneeRate >= 0.25 {
			prev := priorKneeRate(sum)
			sev := pickSev(kneeRate >= 0.50, "high", "medium")
			out = append(out, makeSignal(pfx, "context_knee_rate", sev, "H.sessions_over_knee",
				kneeRate, prev, sessions, fmt.Sprintf("%d of %d sessions reached >=60%% model context knee (%.1f%%)", sum.Health.SessionsOverKnee, sessions, kneeRate*100)))
		}
		if er := sum.D.ToolErrorRate["agy"]; er != nil && sum.B.ToolCalls["agy"] >= 10 && *er >= 0.08 {
			prev := priorMetricVal(sum, "D.tool_error_rate.agy")
			sev := pickSev(*er >= 0.15, "high", "medium")
			out = append(out, makeSignal(pfx, "tool_error_rate_high", sev, "D.tool_error_rate.agy",
				round4(*er), prev, sessions, fmt.Sprintf("tool error rate %.2f%% across %d sessions (%d tool calls)", *er*100, sessions, sum.B.ToolCalls["agy"])))
		}
		out = appendSubagentHealthSignals(out, sum, pfx, sessions)
	}
	if sum.A.RatingsCount >= minDiagnosticSessions && sum.A.MeanOutcomeScore != nil && *sum.A.MeanOutcomeScore < 3.5 {
		prev := priorMetricVal(sum, "A.mean_outcome_score")
		sev := pickSev(*sum.A.MeanOutcomeScore < 2.5, "high", "medium")
		out = append(out, makeSignal(pfx, "low_session_outcome", sev, "A.mean_outcome_score",
			round4(*sum.A.MeanOutcomeScore), prev, sum.A.RatingsCount, fmt.Sprintf("mean rated session outcome %.2f/5 across %d rated sessions", *sum.A.MeanOutcomeScore, sum.A.RatingsCount)))
	}
	return out
}

func appendSubagentHealthSignals(out []DiagnosticSignal, sum Summary, pfx string, sessions int) []DiagnosticSignal {
	denom := subagentSignalDenominator(sum, sessions)
	if sum.Health.SubagentsOverBudget >= 2 {
		rate := float64(sum.Health.SubagentsOverBudget) / float64(denom)
		if rate >= subagentOverBudgetMedRate {
			prev := priorMetricVal(sum, "H.subagents_over_budget")
			sev := pickSev(rate >= subagentOverBudgetHighRate, "high", "medium")
			out = append(out, makeSignal(pfx, "subagents_over_budget", sev, "H.subagents_over_budget",
				float64(sum.Health.SubagentsOverBudget), prev, denom, fmt.Sprintf("%d subagent runs exceeded budget across %d runs (%.1f%%)", sum.Health.SubagentsOverBudget, denom, rate*100)))
		}
	}
	if sum.Health.GuardedDowngrades >= 1 {
		rate := float64(sum.Health.GuardedDowngrades) / float64(denom)
		if rate >= guardedDowngradeMedRate {
			prev := priorMetricVal(sum, "H.guarded_downgrades")
			sev := pickSev(rate >= guardedDowngradeHighRate, "high", "medium")
			out = append(out, makeSignal(pfx, "guarded_downgrades", sev, "H.guarded_downgrades",
				float64(sum.Health.GuardedDowngrades), prev, denom, fmt.Sprintf("%d guarded subagent model downgrades across %d runs (%.1f%%)", sum.Health.GuardedDowngrades, denom, rate*100)))
		}
	}
	return out
}

func subagentSignalDenominator(sum Summary, sessions int) int {
	subTotal := 0
	for _, c := range sum.Subagents["agy"] {
		subTotal += c
	}
	return max(sessions, subTotal)
}

func appendAdherenceSignals(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	sessions := max(sum.Sessions["agy"], sum.Health.MainSessions)
	if sessions < minDiagnosticSessions {
		return out
	}
	if r := sum.C.SearchGrepRatio["agy"]; r != nil && sum.C.GrepCalls["agy"] >= 5 && *r < 1.0 {
		prev := priorMetricVal(sum, "C.search_grep_ratio.agy")
		sev := pickSev(*r < 0.5, "high", "medium")
		out = append(out, makeSignal(pfx, "search_grep_low", sev, "C.search_grep_ratio.agy",
			round4(*r), prev, sessions, fmt.Sprintf("search-to-grep ratio %.2f across %d sessions (%d search vs %d grep)", *r, sessions, sum.C.SQLiteVerbs["agy"], sum.C.GrepCalls["agy"])))
	}
	if retries := sum.D.RetryLoops["agy"]; retries >= 5 {
		rate := float64(retries) / float64(sessions)
		if rate >= retryLoopsMedRate {
			prev := priorMetricVal(sum, "D.retry_loops.agy")
			sev := pickSev(rate >= retryLoopsHighRate, "high", "medium")
			out = append(out, makeSignal(pfx, "retry_loops_elevated", sev, "D.retry_loops.agy",
				float64(retries), prev, sessions, fmt.Sprintf("%d retry loops across %d sessions (%.2f/session)", retries, sessions, rate)))
		}
	}
	out = appendRedundantReadSignal(out, sum, pfx, sessions)
	return appendCorrectionBugSignals(out, sum, pfx, sessions)
}

func appendRedundantReadSignal(out []DiagnosticSignal, sum Summary, pfx string, sessions int) []DiagnosticSignal {
	red := sum.C.RedundantReads["agy"]
	if red < 5 {
		return out
	}
	rate := float64(red) / float64(sessions)
	if rate < redundantReadsLowRate {
		return out
	}
	sev := "low"
	if rate >= redundantReadsHighRate {
		sev = "high"
	} else if rate >= redundantReadsMedRate {
		sev = "medium"
	}
	return append(out, makeSignal(pfx, "redundant_reads_elevated", sev, "C.redundant_reads.agy",
		float64(red), priorMetricVal(sum, "C.redundant_reads.agy"), sessions, fmt.Sprintf("%d redundant file reads across %d sessions (%.2f/session)", red, sessions, rate)))
}

func appendCorrectionBugSignals(out []DiagnosticSignal, sum Summary, pfx string, sessions int) []DiagnosticSignal {
	if sum.A.Corrections >= 3 {
		rate := float64(sum.A.Corrections) / float64(sessions)
		if rate >= correctionsMedRate {
			prev := priorMetricVal(sum, "A.corrections")
			sev := pickSev(rate >= correctionsHighRate, "high", "medium")
			out = append(out, makeSignal(pfx, "corrections_elevated", sev, "A.corrections",
				float64(sum.A.Corrections), prev, sessions, fmt.Sprintf("%d corrections recorded across %d sessions (%.1f%%)", sum.A.Corrections, sessions, rate*100)))
		}
	}
	if sum.A.EscapedBugs >= 2 {
		rate := float64(sum.A.EscapedBugs) / float64(sessions)
		if rate >= escapedBugsMedRate {
			prev := priorMetricVal(sum, "A.escaped_bugs")
			sev := pickSev(rate >= escapedBugsHighRate, "high", "medium")
			out = append(out, makeSignal(pfx, "escaped_bugs_present", sev, "A.escaped_bugs",
				float64(sum.A.EscapedBugs), prev, sessions, fmt.Sprintf("%d escaped bugs recorded across %d sessions (%.1f%%)", sum.A.EscapedBugs, sessions, rate*100)))
		}
	}
	return out
}

func appendStructuralSignals(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	st := sum.Health.Structural
	if st.ProdPkgCycles >= minProdPkgCycles {
		out = append(out, makeSignal(pfx, "prod_pkg_cycles", "high", "H.structural.prod_pkg_cycles",
			float64(st.ProdPkgCycles), priorMetricVal(sum, "H.structural.prod_pkg_cycles"), st.ProdPkgCycles, fmt.Sprintf("%d production package dependency cycle(s) across %d packages", st.ProdPkgCycles, st.TotalProdPkgs)))
	}
	if st.HiddenCouplingEditPairs >= minHiddenCouplingPairs {
		sev := pickSev(st.HiddenCouplingEditPairs >= 8 || st.HiddenCouplingRate >= 0.40, "high", "medium")
		out = append(out, makeSignal(pfx, "hidden_coupling", sev, "H.structural.hidden_coupling_edit_pairs",
			float64(st.HiddenCouplingEditPairs), priorMetricVal(sum, "H.structural.hidden_coupling_edit_pairs"), st.HiddenCouplingEditPairs, fmt.Sprintf("%d co-edited file pairs lack AST edges (co-read %d, rate %.1f%%)", st.HiddenCouplingEditPairs, st.HiddenCouplingReadPairs, st.HiddenCouplingRate*100)))
	}
	sessions := max(sum.Sessions["agy"], sum.Health.MainSessions)
	churnHits := st.GodNodeClampHits + st.GodNodeRepeatReads
	if sessions >= minDiagnosticSessions && churnHits >= 5 {
		hitsPerSess := float64(churnHits) / float64(sessions)
		if st.GodNodeChurnRate >= godNodeChurnMedRate || hitsPerSess >= godNodeHitsPerSessMed {
			sev := pickSev(st.GodNodeChurnRate >= godNodeChurnHighRate || hitsPerSess >= godNodeHitsPerSessHigh, "high", "medium")
			out = append(out, makeSignal(pfx, "god_node_churn", sev, "H.structural.god_node_churn_rate",
				st.GodNodeChurnRate, priorMetricVal(sum, "H.structural.god_node_churn_rate"), sessions, fmt.Sprintf("top-10 hub files drew %d clamp hits and %d repeat reads (churn %.1f%%)", st.GodNodeClampHits, st.GodNodeRepeatReads, st.GodNodeChurnRate*100)))
		}
	}
	if st.TotalCodeFiles >= minDiagnosticSessions && st.LargeFilesOver350 >= 3 && float64(st.LargeFilesOver350)/float64(st.TotalCodeFiles) >= 0.25 {
		sev := pickSev(float64(st.LargeFilesOver350)/float64(st.TotalCodeFiles) >= 0.50, "medium", "low")
		out = append(out, makeSignal(pfx, "large_files_concentration", sev, "H.structural.large_files_over_350",
			float64(st.LargeFilesOver350), priorMetricVal(sum, "H.structural.large_files_over_350"), st.TotalCodeFiles, fmt.Sprintf("%d of %d production code files exceed 350 lines", st.LargeFilesOver350, st.TotalCodeFiles)))
	}
	return out
}

func appendRunAndEvalSignals(out []DiagnosticSignal, sum Summary, evals []EvalRow, normScope, pfx string) []DiagnosticSignal {
	out = appendJudgeFailRateSignal(out, sum, pfx)
	if sum.F.Workers >= minDiagnosticRuns && float64(sum.F.Failed)/float64(sum.F.Workers) >= 0.33 {
		failRate := round4(float64(sum.F.Failed) / float64(sum.F.Workers))
		sev := pickSev(failRate >= 0.50, "high", "medium")
		out = append(out, makeSignal(pfx, "work_waves_failing", sev, "F.failed",
			failRate, priorWorkWaveFailRate(sum), sum.F.Workers, fmt.Sprintf("%d of %d worker runs failed (%.1f%%)", sum.F.Failed, sum.F.Workers, failRate*100)))
	}
	if normScope == "global" {
		out = appendBackgroundRunSignals(out, sum, pfx)
	}
	return appendEvalSignals(out, sum, evals, pfx)
}

func appendJudgeFailRateSignal(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	jTotal := sum.Health.JudgePassed + sum.Health.JudgeFailed
	if jTotal < minDiagnosticRuns {
		return out
	}
	failRate := round4(float64(sum.Health.JudgeFailed) / float64(jTotal))
	if failRate < 0.33 {
		return out
	}
	sev := pickSev(failRate >= 0.50, "high", "medium")
	detail := fmt.Sprintf("%d of %d judge verdicts failed (%.1f%%)", sum.Health.JudgeFailed, jTotal, failRate*100)
	if causes := formatJudgeFailCauseDetail(sum.Health); causes != "" {
		detail += " [" + causes + "]"
	}
	if sum.Health.JudgeError > 0 {
		detail += fmt.Sprintf("; %d error verdict(s) excluded", sum.Health.JudgeError)
	}
	if sum.Health.JudgeFailed > 0 &&
		sum.Health.JudgeSemantic+sum.Health.JudgeDenied == 0 &&
		sum.Health.JudgeUnclassified == sum.Health.JudgeFailed {
		sev = "low"
		detail += "; legacy pre-v17 unclassified only"
	}
	return append(out, makeSignal(pfx, "judge_fail_rate", sev, "F.judge_failed",
		failRate, priorJudgeFailRate(sum), jTotal, detail))
}

func formatJudgeFailCauseDetail(h HealthSignals) string {
	var parts []string
	if h.JudgeSemantic > 0 {
		parts = append(parts, fmt.Sprintf("semantic=%d", h.JudgeSemantic))
	}
	if h.JudgeDenied > 0 {
		parts = append(parts, fmt.Sprintf("denied=%d", h.JudgeDenied))
	}
	if h.JudgeUnclassified > 0 {
		parts = append(parts, fmt.Sprintf("unclassified=%d", h.JudgeUnclassified))
	}
	return strings.Join(parts, ", ")
}

func appendBackgroundRunSignals(out []DiagnosticSignal, sum Summary, pfx string) []DiagnosticSignal {
	if dr := sum.Health.DreamRuns; dr.Runs >= minDiagnosticRuns && float64(dr.Failed)/float64(dr.Runs) >= 0.33 {
		rate := round4(float64(dr.Failed) / float64(dr.Runs))
		sev := pickSev(rate >= 0.50, "high", "medium")
		out = append(out, makeSignal(pfx, "dream_runs_failing", sev, "H.background_runs.dream.failed",
			float64(dr.Failed), priorMetricVal(sum, "H.background_runs.dream.failed"), dr.Runs,
			fmt.Sprintf("%d of %d background dream runs failed (%.1f%%)", dr.Failed, dr.Runs, rate*100)))
	}
	if ar := sum.Health.AutoRuns; ar.Runs >= minDiagnosticRuns && float64(ar.Failed)/float64(ar.Runs) >= 0.33 {
		rate := round4(float64(ar.Failed) / float64(ar.Runs))
		sev := pickSev(rate >= 0.50, "high", "medium")
		out = append(out, makeSignal(pfx, "auto_runs_failing", sev, "H.background_runs.auto.failed",
			float64(ar.Failed), priorMetricVal(sum, "H.background_runs.auto.failed"), ar.Runs,
			fmt.Sprintf("%d of %d background auto runs failed (%.1f%%)", ar.Failed, ar.Runs, rate*100)))
	}
	return out
}

func appendEvalSignals(out []DiagnosticSignal, sum Summary, evals []EvalRow, pfx string) []DiagnosticSignal {
	totalRuns, totalPassed, failingRows := 0, 0, 0
	for _, r := range evals {
		if strings.EqualFold(r.Kind, "indicator") || r.N <= 0 {
			continue
		}
		totalRuns += r.N
		totalPassed += r.C
		if r.C < r.N {
			failingRows++
		}
	}
	if totalRuns >= minDiagnosticRuns && totalPassed < totalRuns {
		passRate := round4(float64(totalPassed) / float64(totalRuns))
		if passRate < 0.85 {
			sev := pickSev(passRate < 0.60, "high", "medium")
			out = append(out, makeSignal(pfx, "eval_pass_rate_low", sev, "eval.pass_rate",
				passRate, priorEvalPassRate(sum), totalRuns, fmt.Sprintf("eval pass rate %.1f%% across %d graded runs (%d failing rows)", passRate*100, totalRuns, failingRows)))
		}
	}
	return out
}

func makeSignal(pfx, rule, sev, metric string, cur, prev float64, sample int, summary string) DiagnosticSignal {
	c, p := round4(cur), round4(prev)
	return DiagnosticSignal{
		SignalID:   pfx + rule,
		Severity:   sev,
		Rule:       rule,
		Metric:     metric,
		Current:    c,
		Previous:   p,
		Delta:      round4(c - p),
		SampleSize: sample,
		Summary:    summary,
	}
}

func dedupAndSortSignals(in []DiagnosticSignal) []DiagnosticSignal {
	byID := make(map[string]DiagnosticSignal, len(in))
	for _, sig := range in {
		if sig.SignalID == "" {
			continue
		}
		if existing, ok := byID[sig.SignalID]; !ok || severityRank(sig.Severity) > severityRank(existing.Severity) {
			byID[sig.SignalID] = sig
		}
	}
	out := make([]DiagnosticSignal, 0, len(byID))
	for _, sig := range byID {
		out = append(out, sig)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := severityRank(out[i].Severity), severityRank(out[j].Severity)
		if ri != rj {
			return ri > rj
		}
		return out[i].SignalID < out[j].SignalID
	})
	return out
}
