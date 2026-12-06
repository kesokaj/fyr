package auto

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

type proposalImpact struct {
	sessions int
	signals  int
	targets  int
	when     time.Time
}

type proposalCandidate struct {
	rec     brain.Record
	entries []string
	score   proposalImpact
}

func (r *run) triggerHarnessEdit(root string) *Task {
	cands := r.collectHarnessCandidates(root, true)
	if len(cands) == 0 {
		return nil
	}
	suite, suiteErr := readCheckoutSuite(r.o.Home, root)
	if suiteErr != nil {
		return nil
	}
	for _, c := range cands {
		if !hasMatchingEvalRows(suite, c.entries) {
			r.quarantineUnmappedProposal(c.rec, c.entries)
			continue
		}
		if t := preparedTask(ClassHarnessEdit, c.entries, c.rec.ID, len(c.entries)); t != nil {
			t.SignalID, t.ReportDate = extractProposalAttribution(c.rec)
			return t
		}
	}
	return nil
}

func (r *run) quarantineUnmappedProposal(rec brain.Record, entries []string) {
	reason := fmt.Sprintf("no GUIDE-eval row names %s; quarantined pre-dispatch without consuming a worker slot", strings.Join(entries, ", "))
	section := fmt.Sprintf("## Eval gate\n\n- verdict: skipped (%s)\n", oneLine(reason))
	body := strings.TrimRight(rec.Body, "\n") + "\n\n" + section
	queued := "queued"
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	if brain.Edit(g, brain.EditInput{ID: rec.ID, Status: &queued, Body: strings.NewReader(redact.Redact(body))}) == nil {
		r.invalidateProposalCache()
	}
	if r.say != nil {
		r.say("eval-gate pre-dispatch skip: " + oneLine(rec.ID) + ": " + oneLine(reason))
	}
}

func (r *run) collectHarnessCandidates(root string, expireStale bool) []proposalCandidate {
	if !r.isHarnessCheckout(root) {
		return nil
	}
	recs, err := r.sweepOpenProposals()
	if err != nil {
		return nil
	}
	targets := listHarnessTargets(root)
	var cands []proposalCandidate
	for _, rec := range recs {
		if !eligibleHarnessProposal(root, rec) {
			continue
		}
		entries := matchProposalTargets(rec, targets)
		if len(entries) == 0 {
			if expireStale {
				r.expireStaleProposal(root, rec)
			}
			continue
		}
		cands = append(cands, proposalCandidate{
			rec:     rec,
			entries: entries,
			score:   scoreProposalImpact(rec, len(entries)),
		})
	}
	slices.SortFunc(cands, compareProposalCandidates)
	return cands
}

func (r *run) expireStaleProposal(root string, rec brain.Record) {
	if r.dry || !isAutoOrDreamProposal(rec) {
		return
	}
	missing := missingProposalTargets(root, rec)
	if len(missing) == 0 {
		return
	}
	rejected := "rejected"
	note := fmt.Sprintf("## Auto-rejected\n\nTarget(s) no longer exist in checkout: %s.", strings.Join(missing, ", "))
	body := strings.TrimRight(rec.Body, "\n") + "\n\n" + note
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	if brain.Edit(g, brain.EditInput{ID: rec.ID, Status: &rejected, Body: strings.NewReader(redact.Redact(body))}) == nil {
		r.invalidateProposalCache()
	}
}

func proposalFileHeaderValue(line string) string {
	if v, ok := recordFieldVal(line, "file:"); ok {
		return v
	}
	if !autoHasASCIIPrefixFold(line, "target:") && !autoHasASCIIPrefixFold(line, "scope:") {
		return ""
	}
	for _, sep := range []string{" file:", "\tfile:"} {
		if idx := autoIndexASCIIFold(line, sep); idx >= 0 {
			return strings.TrimSpace(line[idx+len(sep):])
		}
	}
	return ""
}

func autoHasASCIIPrefixFold(s, pfx string) bool {
	return len(s) >= len(pfx) && autoASCIIEqualFold(s[:len(pfx)], pfx)
}

func autoIndexASCIIFold(s, sep string) int {
	if len(sep) == 0 || len(s) < len(sep) {
		return -1
	}
	for i := 0; i <= len(s)-len(sep); i++ {
		if autoASCIIEqualFold(s[i:i+len(sep)], sep) {
			return i
		}
	}
	return -1
}

func autoASCIIEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func isRecommendedActionHeaderLine(line string) bool {
	return autoHasASCIIPrefixFold(line, "recommendedaction:") || autoHasASCIIPrefixFold(line, "recommended_action:")
}

func scoreProposalImpact(rec brain.Record, targets int) proposalImpact {
	sessions := 0
	signals := map[string]bool{}
	signalLines := 0
	for _, line := range unindentedProposalLines(rec.Body) {
		if n, ok := parseProposalSessions(line); ok && n > sessions {
			sessions = n
		}
		if v, ok := recordFieldVal(line, "signal_id:", "signal:"); ok && v != "" {
			signalLines++
		}
		addProposalRecordRefs(line, signals)
	}
	return proposalImpact{sessions: sessions, signals: len(signals) + signalLines, targets: targets, when: recordTime(rec)}
}

func unindentedProposalLines(body string) []string {
	norm := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	var out []string
	for _, raw := range strings.Split(norm, "\n") {
		if raw != strings.TrimLeft(raw, " \t") {
			continue
		}
		if line := strings.TrimSpace(raw); line != "" && !isRecommendedActionHeaderLine(line) {
			out = append(out, line)
		}
	}
	return out
}

func parseProposalSessions(line string) (int, bool) {
	if !autoHasASCIIPrefixFold(line, "sessions:") {
		return 0, false
	}
	rest := strings.Fields(strings.TrimSpace(line[len("sessions:"):]))
	if len(rest) == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimRight(rest[0], ",;"))
	if err != nil {
		return 0, false
	}
	return n, true
}

func addProposalRecordRefs(line string, dst map[string]bool) {
	for _, tok := range strings.FieldsFunc(line, isNonRecordRune) {
		if recordForm.MatchString(tok) && !strings.HasPrefix(tok, "PROPOSAL-") {
			dst[tok] = true
		}
	}
}

func hasProposalRecordRef(line string) bool {
	for _, tok := range strings.FieldsFunc(line, isNonRecordRune) {
		if recordForm.MatchString(tok) && !strings.HasPrefix(tok, "PROPOSAL-") {
			return true
		}
	}
	return false
}

func isNonRecordRune(r rune) bool {
	return (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
}

func compareProposalCandidates(a, b proposalCandidate) int {
	if a.score.sessions != b.score.sessions {
		return b.score.sessions - a.score.sessions
	}
	if a.score.signals != b.score.signals {
		return b.score.signals - a.score.signals
	}
	if a.score.targets != b.score.targets {
		return b.score.targets - a.score.targets
	}
	if !a.score.when.Equal(b.score.when) {
		if a.score.when.After(b.score.when) {
			return -1
		}
		return 1
	}
	return strings.Compare(b.rec.ID, a.rec.ID)
}

func eligibleHarnessProposal(root string, rec brain.Record) bool {
	lowTitle := strings.ToLower(strings.TrimSpace(rec.Title))
	if rec.Status != "queued" || strings.HasPrefix(lowTitle, "auto ask:") || strings.Contains(lowTitle, "missing skill") {
		return false
	}
	if hasUnindentedProposalDisqualifier(rec.Body) {
		return false
	}
	return isHarnessTargetProposal(root, rec) && hasProposalEvidence(rec.Body)
}

func hasUnindentedProposalDisqualifier(body string) bool {
	for _, line := range unindentedProposalLines(body) {
		if strings.HasPrefix(line, "## Eval gate") || strings.Contains(strings.ToLower(line), "missing-skill:") {
			return true
		}
	}
	return false
}

func proposalHeaderLines(body string) []string {
	norm := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	lines := strings.Split(norm, "\n")
	var out []string
	inDream := false
	for i, raw := range lines {
		if raw != strings.TrimLeft(raw, " \t") {
			break
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			if len(out) > 0 && !inDream && !(onlyConsolidateMetaHeaders(out) && nextNonBlankStartsWith(lines[i+1:], "Dream of ")) {
				break
			}
			inDream = false
			continue
		}
		if isDreamPreambleHeaderLine(line, out, inDream) {
			inDream = true
			continue
		}
		if !looksLikeHeaderKV(line) {
			break
		}
		inDream = false
		out = append(out, line)
	}
	return out
}

func isDreamPreambleHeaderLine(line string, out []string, inDream bool) bool {
	if strings.HasPrefix(line, "Dream of ") && (len(out) == 0 || onlyConsolidateMetaHeaders(out)) {
		return true
	}
	return inDream && strings.HasPrefix(line, "Left out: ")
}

func onlyConsolidateMetaHeaders(headers []string) bool {
	for _, h := range headers {
		low := strings.ToLower(h)
		if !strings.HasPrefix(low, "occurrences:") &&
			!strings.HasPrefix(low, "lastseen:") && !strings.HasPrefix(low, "last_seen:") &&
			!strings.HasPrefix(low, "reportdate:") && !strings.HasPrefix(low, "report_date:") &&
			!strings.HasPrefix(low, "actionscope:") && !strings.HasPrefix(low, "action_scope:") {
			return false
		}
	}
	return len(headers) > 0
}

func nextNonBlankStartsWith(lines []string, prefix string) bool {
	for _, raw := range lines {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return strings.HasPrefix(trimmed, prefix)
		}
	}
	return false
}

func isHarnessTargetProposal(root string, rec brain.Record) bool {
	for _, line := range proposalHeaderLines(rec.Body) {
		if tgt := proposalHeaderTarget(line); tgt == "project" {
			return false
		} else if tgt == "harness" {
			return true
		}
	}
	lowTitle := strings.ToLower(rec.Title)
	if strings.HasPrefix(lowTitle, "dream, harness") || strings.HasPrefix(lowTitle, "auto, harness") {
		return true
	}
	return rec.Project != "" && trail.SameDir(rec.Project, root)
}

func proposalHeaderTarget(line string) string {
	if isRecommendedActionHeaderLine(line) {
		return ""
	}
	low := strings.ToLower(line)
	hasHarness := false
	for _, key := range []string{"target:", "scope:"} {
		switch proposalHeaderKeyTarget(low, key) {
		case "project":
			return "project"
		case "harness":
			hasHarness = true
		}
	}
	if hasHarness {
		return "harness"
	}
	return ""
}

func proposalHeaderKeyTarget(low, key string) string {
	hasHarness := false
	for _, atStart := range []bool{true, false} {
		switch proposalHeaderValueAt(low, key, atStart) {
		case "project":
			return "project"
		case "harness":
			hasHarness = true
		}
	}
	if hasHarness {
		return "harness"
	}
	return ""
}

func proposalHeaderValueAt(low, key string, atStart bool) string {
	var rest string
	if atStart {
		var ok bool
		if rest, ok = strings.CutPrefix(low, key); !ok {
			return ""
		}
	} else {
		_, after, ok := strings.Cut(low, " "+key)
		if !ok {
			return ""
		}
		rest = after
	}
	flds := strings.Fields(rest)
	if len(flds) == 0 {
		return ""
	}
	return flds[0]
}

func hasProposalEvidence(body string) bool {
	for _, line := range unindentedProposalLines(body) {
		if lineHasProposalEvidence(line) {
			return true
		}
	}
	return false
}

func lineHasProposalEvidence(line string) bool {
	if autoHasASCIIPrefixFold(line, "evidence:") && strings.TrimSpace(line[len("evidence:"):]) != "" {
		return true
	}
	if v, ok := recordFieldVal(line, "signal:", "signal_id:"); ok && isValidSignalID(v) {
		return true
	}
	if n, ok := parseProposalSessions(line); ok && n >= 2 {
		return true
	}
	return hasProposalRecordRef(line)
}

func matchProposalTargets(rec brain.Record, targets []harnessTarget) []string {
	text := rec.Title + "\n" + rec.Body
	var byPath, byWord []string
	for _, tgt := range targets {
		entry := filepath.ToSlash(tgt.relPath) + "/"
		if deniedPath(entry) {
			continue
		}
		if strings.Contains(text, tgt.relPath) && !slices.Contains(byPath, entry) {
			byPath = append(byPath, entry)
		}
		if mentionsWord(text, tgt.name) && !slices.Contains(byWord, entry) {
			byWord = append(byWord, entry)
		}
	}
	if len(byPath) > 0 {
		return byPath
	}
	return byWord
}

func (r *run) fileEvalGateProposal(root string, t Task, branch string, scores []gateRowScore, sessions int, reason string) string {
	section := formatEvalGateSection(branch, scores, sessions, reason)
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	if t.ID != "" {
		if recs, _, err := brain.Get(g, []string{t.ID}); err == nil && len(recs) == 1 {
			queued := "queued"
			body := strings.TrimRight(recs[0].Body, "\n") + "\n\n" + section
			if brain.Edit(g, brain.EditInput{ID: t.ID, Status: &queued, Body: strings.NewReader(redact.Redact(body))}) == nil {
				r.invalidateProposalCache()
				return t.ID
			}
		}
	}
	body := fmt.Sprintf("Target: harness\nClass: %s\nProvenance: derived\n\n%s", t.Class, section)
	id, created, err := r.upsertProposal(proposalSpec{
		Project:    root,
		Title:      fmt.Sprintf("Auto, harness — %s not kept (%s)", t.Class, oneLine(branch)),
		Body:       body,
		UpdateBody: section,
		CustomKey:  evalGateProposalKey(t.Class),
		Derived:    true,
	})
	if err != nil {
		r.failed = true
		return "failed"
	}
	if created {
		r.st.OpenAsks++
	}
	return id
}

func formatEvalGateSection(branch string, scores []gateRowScore, sessions int, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Eval gate\n\n- verdict: not kept (%s)\n- branch: `%s`\n- sessions: %d eval sessions\n", oneLine(reason), oneLine(branch), sessions)
	if len(scores) > 0 {
		b.WriteString("\n| row | suite | parent | candidate |\n|---|---|---|---|\n")
		for _, s := range scores {
			suite := "GUIDE-eval"
			if s.row.IsHoldout {
				suite = "holdout"
			} else if s.row.IsRegression {
				suite = "regression"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %d/%d (%d errors) | %d/%d (%d errors) |\n",
				s.row.ID, suite, s.parent.Passed, s.parent.Graded, s.parent.Errors, s.cand.Passed, s.cand.Graded, s.cand.Errors)
		}
	}
	return b.String()
}
