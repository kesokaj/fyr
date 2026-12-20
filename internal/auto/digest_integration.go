package auto

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
)

func isValidSignalID(raw string) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "sig:") || len(s) < 5 || len(s) > 96 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != ':' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isValidActionScope(raw string) bool {
	switch raw {
	case "", "auto_skill", "operator_code", "operator_rule", "propose_only":
		return true
	}
	return false
}

func isValidReportDate(raw string) bool {
	if len(raw) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", raw)
	return err == nil
}

func hasProposalMetaFields(d draftLine) bool {
	return d.SignalID != "" || d.ReportDate != "" || d.ActionScope != "" || d.RecommendedAction != ""
}

const maxRecommendedActionBytes = 280

func validateProposalDraftMeta(d draftLine) error {
	if d.SignalID != "" && !isValidSignalID(d.SignalID) {
		return fmt.Errorf("proposal signal_id must be sig:..., not %q", d.SignalID)
	}
	if d.ReportDate != "" && !isValidReportDate(d.ReportDate) {
		return fmt.Errorf("proposal report_date must be YYYY-MM-DD, not %q", d.ReportDate)
	}
	if !isValidActionScope(d.ActionScope) {
		return fmt.Errorf("proposal action_scope invalid: %q", d.ActionScope)
	}
	if len(strings.TrimSpace(d.RecommendedAction)) > maxRecommendedActionBytes {
		return fmt.Errorf("proposal recommended_action exceeds %d bytes", maxRecommendedActionBytes)
	}
	return nil
}

func formatProposalDraftMeta(d draftLine) string {
	var b strings.Builder
	for _, pair := range [][2]string{
		{"Signal", d.SignalID},
		{"ReportDate", d.ReportDate},
		{"ActionScope", d.ActionScope},
		{"RecommendedAction", d.RecommendedAction},
	} {
		if v := strings.TrimSpace(oneLine(pair[1])); v != "" {
			fmt.Fprintf(&b, "%s: %s\n", pair[0], v)
		}
	}
	return b.String()
}

func isDerivedProposal(rec brain.Record) bool {
	if strings.EqualFold(strings.TrimSpace(rec.Provenance), "derived") {
		return true
	}
	for _, line := range proposalHeaderLines(rec.Body) {
		if v, ok := recordFieldVal(line, "provenance:"); ok && strings.EqualFold(strings.TrimSpace(v), "derived") {
			return true
		}
	}
	return false
}

func extractProposalAttribution(rec brain.Record) (sigID, repDate string) {
	headers := proposalHeaderLines(rec.Body)
	for _, line := range headers {
		if v, ok := recordFieldVal(line, "signal:", "signal_id:"); ok && sigID == "" && isValidSignalID(v) {
			sigID = v
		}
		if v, ok := recordFieldVal(line, "reportdate:", "report_date:"); ok && repDate == "" {
			if fld := strings.Fields(v); len(fld) > 0 && isValidReportDate(fld[0]) {
				repDate = fld[0]
			}
		}
	}
	if sigID == "" && !isDerivedProposal(rec) {
		sigID = firstSignalID(rec.Title + "\n" + strings.Join(headers, "\n"))
	}
	return sigID, repDate
}

func firstSignalID(text string) string {
	for _, fld := range strings.FieldsFunc(text, isSignalTokenSep) {
		if isValidSignalID(fld) {
			return fld
		}
	}
	return ""
}

func isSignalTokenSep(r rune) bool {
	return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != ':' && r != '_' && r != '-'
}

func recordFieldVal(line string, prefixes ...string) (string, bool) {
	for _, pfx := range prefixes {
		if autoHasASCIIPrefixFold(line, pfx) {
			return strings.TrimSpace(line[len(pfx):]), true
		}
	}
	return "", false
}

func formatTriggerProse(sigID, repDate string) string {
	sig := strings.TrimSpace(oneLine(sigID))
	day := strings.TrimSpace(oneLine(repDate))
	switch {
	case day != "" && sig != "":
		return fmt.Sprintf("Triggered by daily report %s (%s).", day, sig)
	case day != "":
		return fmt.Sprintf("Triggered by daily report %s.", day)
	case sig != "":
		return fmt.Sprintf("Triggered by daily signal (%s).", sig)
	}
	return ""
}

func (r *run) finishKeptGateApply(root string, t Task, policyModel, v string, af []Finding) (string, []Finding) {
	// D19 item 3 / ADR-534 D4: auto never installs into a real home; persist installPending for status banner.
	r.installPending = true
	r.st.InstallPending = true
	r.st.InstallPendingSHA = cmp.Or(r.st.InstallPendingSHA, r.appliedSHA)
	warn := ""
	if t.ID != "" {
		status := "applied:" + r.appliedSHA
		if err := brain.Edit(brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}, brain.EditInput{ID: t.ID, Status: &status}); err != nil {
			warn = "; warning: proposal " + t.ID + " update failed: " + oneLine(err.Error())
		} else if r.st.OpenAsks > 0 {
			r.st.OpenAsks--
		}
	}
	r.recordAppliedDigestCheckpoint(root, t, policyModel)
	suffix := "; install pending" + warn
	v += suffix
	for i := range af {
		if af[i].Check == "worker" {
			af[i].Text += suffix
		}
	}
	return v, af
}

func (r *run) recordAppliedDigestCheckpoint(root string, t Task, policyModel string) {
	if r.appliedSHA == "" || r.o.Apply != nil {
		return
	}
	dbPath := metrics.Path(r.o.Home)
	if _, err := os.Lstat(dbPath); err != nil {
		return
	}
	s, err := metrics.Open(dbPath)
	if err != nil {
		return
	}
	defer s.Close()
	now := r.o.now()
	sigID := cmp.Or(t.SignalID, t.ID)
	metric, baseVal := captureSignalBaseline(r.projectSummary(root), sigID)
	_ = metrics.RecordDigestAppliedAction(s, r.o.Home, "", now, metrics.DigestAppliedAction{
		SignalID: sigID, ReportDate: cmp.Or(t.ReportDate, now.UTC().Format("2006-01-02")),
		ActionScope: "auto_skill", Status: metrics.StatusPendingData, InstallPending: true,
		RevertCmd: "git revert " + r.appliedSHA, Summary: oneLine(t.Class + " applied " + r.appliedSHA),
		AppliedSHA: r.appliedSHA, Metric: metric, BaselineValue: baseVal, AppliedAt: now.UnixMilli(),
		PolicyModel: strings.TrimSpace(policyModel),
	})
}

func captureSignalBaseline(sum *metrics.Summary, sigID string) (string, *float64) {
	if sum == nil || sigID == "" {
		return "", nil
	}
	if sum.Diagnostics != nil {
		for _, sig := range sum.Diagnostics.Signals {
			if sig.SignalID == sigID {
				v := sig.Current
				return sig.Metric, &v
			}
		}
	}
	metric := ruleToMetricName(sigID)
	if metric == "" {
		return "", nil
	}
	if v, ok := lookupBaselineFromSummary(sum, metric); ok {
		return metric, &v
	}
	return metric, nil
}

func ruleToMetricName(sigID string) string {
	idx := strings.LastIndexByte(sigID, ':')
	if idx < 0 || idx+1 >= len(sigID) {
		return ""
	}
	switch sigID[idx+1:] {
	case "search_grep_low":
		return "C.search_grep_ratio.agy"
	case "redundant_reads_elevated":
		return "C.redundant_reads.agy"
	case "context_knee_rate":
		return "H.sessions_over_knee"
	case "tool_error_rate_high":
		return "D.tool_error_rate.agy"
	case "pre_invocation_timeouts":
		return "E.timeout_rate_pct"
	case "bash_read_bypass":
		return "C.bash_read_skips.agy"
	case "retry_loops_elevated":
		return "D.retry_loops.agy"
	case "low_session_outcome":
		return "A.mean_outcome_score"
	}
	return ""
}

func lookupBaselineFromSummary(sum *metrics.Summary, metric string) (float64, bool) {
	switch metric {
	case "E.timeout_rate_pct":
		if sum.E.TimeoutRatePct != nil {
			return *sum.E.TimeoutRatePct, true
		}
		return 0, false
	case "C.bash_read_skips.agy":
		return float64(sum.C.BashReadSkips["agy"]), true
	case "H.sessions_over_knee":
		sess := max(sum.Sessions["agy"], sum.Health.MainSessions)
		if sess > 0 {
			return float64(sum.Health.SessionsOverKnee) / float64(sess), true
		}
		return 0, false
	}
	v, ok := sum.Numbers()[metric]
	return v, ok
}

func (r *run) selectModelTask(root string, p *Project, findings []Finding) (*Task, string) {
	lastSlot := r.st.modelRunsToday(r.o.now()) == modelRunsPerDay-1
	if lastSlot && r.isHarnessCheckout(root) {
		if t := r.pickReservedHarnessEditTask(root, false); t != nil {
			return t, ""
		}
	}
	t := r.pickProjectTask(root, p, findings)
	if t == nil {
		return nil, "no model task due"
	}
	if lastSlot && !r.isHarnessCheckout(root) && t.Class != ClassHarnessEdit {
		if r.o.Repo != "" && workerCheckoutStop(r.o.Repo) == "" && r.pickReservedHarnessEditTask(r.o.Repo, false) != nil {
			return nil, "worker deferred: 4th daily slot reserved for high-severity harness-edit"
		}
	}
	return t, ""
}

func (r *run) pickReservedHarnessEditTask(root string, expireStale bool) *Task {
	cands := r.collectHarnessCandidates(root, expireStale)
	if len(cands) == 0 {
		return nil
	}
	suite, suiteErr := readCheckoutSuite(r.o.Home, root)
	if suiteErr != nil {
		return nil
	}
	dig, _ := metrics.ReadLatestDailyDigest(r.o.Home)
	for _, c := range cands {
		if !hasMatchingEvalRows(suite, c.entries) {
			if expireStale {
				r.quarantineUnmappedProposal(c.rec, c.entries)
			}
			continue
		}
		t := preparedTask(ClassHarnessEdit, c.entries, c.rec.ID, len(c.entries))
		if t == nil || len(t.Kept) == 0 {
			continue
		}
		if isHighSeverityAutoSkillProposal(dig, c.rec, t.Kept) {
			t.SignalID, t.ReportDate = extractProposalAttribution(c.rec)
			return t
		}
	}
	return nil
}

func isHighSeverityAutoSkillProposal(dig *metrics.DailyDigest, rec brain.Record, kept []string) bool {
	return isHighSeverityProposal(dig, rec) && isAutoSkillProposal(rec, kept)
}

func isHighSeverityProposal(dig *metrics.DailyDigest, rec brain.Record) bool {
	sigID, _ := extractProposalAttribution(rec)
	if sigID != "" && dig != nil {
		for _, s := range dig.Signals {
			if s.SignalID == sigID && strings.EqualFold(s.Severity, "high") {
				return true
			}
		}
	}
	if isDerivedProposal(rec) {
		return false
	}
	if strings.Contains(strings.ToLower(rec.Title), "[high]") {
		return true
	}
	for _, line := range proposalHeaderLines(rec.Body) {
		if v, ok := recordFieldVal(line, "severity:"); ok && strings.EqualFold(v, "high") {
			return true
		}
	}
	return false
}

func isAutoSkillProposal(rec brain.Record, kept []string) bool {
	for _, line := range proposalHeaderLines(rec.Body) {
		if v, ok := recordFieldVal(line, "actionscope:", "action_scope:"); ok && v != "" {
			return strings.EqualFold(v, "auto_skill")
		}
	}
	if slices.ContainsFunc(kept, func(e string) bool { return strings.HasPrefix(e, "skills/") }) {
		return true
	}
	return strings.Contains(rec.Title+"\n"+rec.Body, "skills/")
}

func (r *run) redactedDailyDigest() string {
	d, err := metrics.ReadLatestDailyDigest(r.o.Home)
	if err != nil || d == nil {
		return ""
	}
	return marshalRedactedJSON(func() (any, error) { return d, nil })
}

var (
	memoryIndexLineRe = regexp.MustCompile(`^-\s+[a-z0-9][a-z0-9-]*\s+\((?:semantic|procedural|episodic|user|feedback|project|reference),\s*[0-9]+\.[0-9]{2}\)(?:\s+\[global\])?\s+(?:—|--)\s+`)
	recordListLineRe  = regexp.MustCompile(`^(?:global:)?(?:ADR|BUG|CHANGE|DEPLOY|FEEDBACK|GUIDE|HANDOFF|MEMORY|PLAN|PROPOSAL|RESEARCH|REVIEW|SPEC|TEST)-[A-Za-z0-9_-]+\s+(?:adr|bug|change|deploy|feedback|guide|handoff|memory|plan|proposal|research|review|spec|testing)\s+(?:open|closed|current|queued|accepted|superseded|retired|graduated|draft|rejected|applied:\S+|-)\s+\d{4}-\d{2}-\d{2}\s+`)
	memoryFooterRe    = regexp.MustCompile(`^\(…\s+\d+\s+more:\s+fyr record list\b`)
)

type pendingToolCall struct{ name, cmd string }

func (w *digestWalker) consumePendingTool(stepTool, stepCmd string) (string, string) {
	if len(w.pendingTools) == 0 {
		return stepTool, stepCmd
	}
	head := w.pendingTools[0]
	if stepTool == "" || strings.EqualFold(head.name, stepTool) {
		w.pendingTools = w.pendingTools[1:]
		return cmp.Or(stepTool, head.name), cmp.Or(stepCmd, head.cmd)
	}
	return stepTool, stepCmd
}

func extractToolCallCommand(m map[string]any) string { return extractCommandFromMap(m, 0) }

func extractCommandFromMap(m map[string]any, depth int) string {
	if depth > 4 || len(m) == 0 {
		return ""
	}
	if cmd := firstString(m, "CommandLine", "command_line", "command", "cmd"); cmd != "" {
		return cmd
	}
	for _, k := range []string{"args", "arguments", "input", "function"} {
		if cmd := extractCommandFromValue(m[k], depth+1); cmd != "" {
			return cmd
		}
	}
	return ""
}

func extractCommandFromValue(v any, depth int) string {
	switch x := v.(type) {
	case map[string]any:
		return extractCommandFromMap(x, depth)
	case string:
		var sub map[string]any
		if strings.HasPrefix(strings.TrimSpace(x), "{") && json.Unmarshal([]byte(x), &sub) == nil {
			return extractCommandFromMap(sub, depth)
		}
	}
	return ""
}

func hasNonZeroCommandExit(content string) bool {
	return nonZeroExitRe.MatchString(strings.ToLower(content))
}

func isFyrListingCommand(cmd string) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	sawListing, inPipe := false, false
	for _, seg := range splitShellSegments(cmd) {
		s := strings.TrimSpace(seg.text)
		if s == "" {
			continue
		}
		if isFyrListingSegment(s) {
			sawListing, inPipe = true, true
			continue
		}
		if seg.afterPipe && inPipe && isPipeFilterSegment(s) {
			continue
		}
		inPipe = false
		if !isBenignShellSegment(s) {
			return false
		}
	}
	return sawListing
}

type shellSeg struct {
	text      string
	afterPipe bool
}

func splitShellSegments(cmd string) []shellSeg {
	var out []shellSeg
	var cur strings.Builder
	var quote byte
	afterPipe := false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if c == '\\' && quote != '\'' && i+1 < len(cmd) {
			cur.WriteByte(c)
			i++
			cur.WriteByte(cmd[i])
			continue
		}
		if quote != 0 || c == '\'' || c == '"' {
			cur.WriteByte(c)
			if quote == 0 {
				quote = c
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if adv, isPipe := shellSepKind(cmd, i); adv > 0 {
			out, afterPipe, i = append(out, shellSeg{cur.String(), afterPipe}), isPipe, i+adv-1
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	return append(out, shellSeg{cur.String(), afterPipe})
}

func shellSepKind(s string, i int) (int, bool) {
	if s[i] == ';' || s[i] == '\n' {
		return 1, false
	}
	if (s[i] == '&' || s[i] == '|') && i+1 < len(s) && s[i+1] == s[i] {
		return 2, false
	}
	if s[i] == '|' {
		return 1, true
	}
	return 0, false
}

func isBenignShellSegment(seg string) bool {
	fields := strings.Fields(seg)
	return len(fields) == 0 || fields[0] == "cd" || fields[0] == "export" || fields[0] == "true"
}

func isPipeFilterSegment(seg string) bool {
	fields := strings.Fields(seg)
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "head", "tail", "cat", "wc", "sed", "grep", "rg", "jq", "sort", "cut", "awk":
		return true
	}
	return false
}

func isFyrListingSegment(seg string) bool {
	fields := strings.Fields(seg)
	for len(fields) > 0 && !strings.HasPrefix(fields[0], "-") && strings.Contains(fields[0], "=") {
		fields = fields[1:]
	}
	rest, ok := stripFyrInvocation(fields)
	if !ok {
		return false
	}
	verb, tail := nextNonFlagArg(rest)
	switch verb {
	case "resume":
		return true
	case "memory":
		sub, _ := nextNonFlagArg(tail)
		return sub == "show"
	case "record":
		sub, _ := nextNonFlagArg(tail)
		return sub == "list"
	}
	return false
}

func unquoteShellToken(tok string) string {
	if len(tok) >= 2 && ((tok[0] == '"' && tok[len(tok)-1] == '"') || (tok[0] == '\'' && tok[len(tok)-1] == '\'')) {
		return tok[1 : len(tok)-1]
	}
	return tok
}

func hasEdgeQuote(tok string) bool {
	if len(tok) == 0 {
		return false
	}
	first, last := tok[0], tok[len(tok)-1]
	return first == '"' || first == '\'' || last == '"' || last == '\''
}

func stripFyrInvocation(fields []string) ([]string, bool) {
	if len(fields) == 0 {
		return nil, false
	}
	bin := unquoteShellToken(fields[0])
	if !hasEdgeQuote(bin) && (bin == "fyr" || strings.HasSuffix(bin, "/fyr")) {
		return fields[1:], true
	}
	if len(fields) >= 3 && bin == "go" && fields[1] == "run" {
		pkg := unquoteShellToken(fields[2])
		if !hasEdgeQuote(pkg) && (pkg == "./cmd/fyr" || strings.HasSuffix(pkg, "/cmd/fyr")) {
			return fields[3:], true
		}
	}
	return nil, false
}

func nextNonFlagArg(fields []string) (string, []string) {
	for i := 0; i < len(fields); i++ {
		tok := fields[i]
		if !strings.HasPrefix(tok, "-") {
			return tok, fields[i+1:]
		}
		if (tok == "-C" || tok == "--home" || tok == "--dir") && i+1 < len(fields) {
			i++
		}
	}
	return "", nil
}
