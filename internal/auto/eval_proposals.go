package auto

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

var (
	proposalSkillRe        = regexp.MustCompile(`\bskills/([A-Za-z0-9][A-Za-z0-9_-]*)\b`)
	proposalWorkflowRe     = regexp.MustCompile(`\bworkflows/([A-Za-z0-9][A-Za-z0-9_-]*\.py)\b`)
	proposalSkillSlugRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	proposalWorkflowFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*\.py$`)
)

var retiredProposalTargetSet = map[string]bool{
	"skills/fyr-preflight":        true,
	"workflows/preflight_gate.py": true,
	"skills/fyr-feedback-log":     true,
	"skills/fyr-harness-audit":    true,
}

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
	missing := missingProposalTargets(root, rec)
	if len(missing) == 0 {
		return
	}
	rejected := "rejected"
	note := fmt.Sprintf("## Auto-rejected\n\nTarget(s) no longer exist in checkout: %s.", strings.Join(missing, ", "))
	body := strings.TrimRight(rec.Body, "\n") + "\n\n" + note
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	_ = brain.Edit(g, brain.EditInput{ID: rec.ID, Status: &rejected, Body: strings.NewReader(redact.Redact(body))})
}

func missingProposalTargets(harnessRoot string, rec brain.Record) []string {
	text := rec.Title + "\n" + rec.Body
	fileSkills, fileWorkflows := extractProposalFileTargets(rec.Body)
	proseSkills := collectProseTargetMatches(text, proposalSkillRe)
	proseWorkflows := collectProseTargetMatches(text, proposalWorkflowRe)
	if retired := findRetiredProposalTargets(fileSkills, fileWorkflows, proseSkills, proseWorkflows); len(retired) > 0 {
		return retired
	}
	if isSkillCreationProposal(rec) || strings.TrimSpace(harnessRoot) == "" {
		return nil
	}
	if len(fileSkills) > 0 || len(fileWorkflows) > 0 {
		return missingExplicitFileTargets(harnessRoot, fileSkills, fileWorkflows)
	}
	var missing []string
	missing = append(missing, missingProposalSkillSlugs(harnessRoot, proseSkills)...)
	return append(missing, missingProposalWorkflowFiles(harnessRoot, proseWorkflows)...)
}

func missingProposalSkills(root, text string) []string {
	return missingProposalSkillSlugs(root, collectProseTargetMatches(text, proposalSkillRe))
}

func missingProposalSkillSlugs(root string, slugs []string) []string {
	if len(slugs) == 0 {
		return nil
	}
	var missing []string
	for _, slug := range slugs {
		if _, err := os.Stat(filepath.Join(root, "skills", slug, "SKILL.md")); err == nil {
			return nil
		}
		missing = append(missing, "skills/"+slug)
	}
	return missing
}

func missingProposalWorkflowFiles(root string, files []string) []string {
	if len(files) == 0 {
		return nil
	}
	var missing []string
	for _, name := range files {
		if _, err := os.Stat(filepath.Join(root, "workflows", name)); err == nil {
			return nil
		}
		missing = append(missing, "workflows/"+name)
	}
	return missing
}

func missingExplicitFileTargets(root string, skills, workflows []string) []string {
	var missing []string
	for _, slug := range skills {
		if _, err := os.Stat(filepath.Join(root, "skills", slug, "SKILL.md")); err != nil {
			missing = append(missing, "skills/"+slug)
		}
	}
	for _, name := range workflows {
		if _, err := os.Stat(filepath.Join(root, "workflows", name)); err != nil {
			missing = append(missing, "workflows/"+name)
		}
	}
	return missing
}

func collectProseTargetMatches(text string, re *regexp.Regexp) []string {
	idxs := re.FindAllStringSubmatchIndex(text, -1)
	if len(idxs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, loc := range idxs {
		if !isSafeProseTargetSpan(text, loc[0], loc[1]) {
			continue
		}
		val := text[loc[2]:loc[3]]
		if val != "" && !seen[val] {
			seen[val] = true
			out = append(out, val)
		}
	}
	return out
}

func isSafeProseTargetSpan(text string, start, end int) bool {
	if start > 0 && (text[start-1] == '/' || text[start-1] == '\\') {
		return false
	}
	return !strings.HasPrefix(text[end:], "/..")
}

func extractProposalFileTargets(body string) (skills, workflows []string) {
	seenSkill, seenWF := map[string]bool{}, map[string]bool{}
	for _, line := range proposalHeaderLines(body) {
		raw := proposalFileHeaderValue(line)
		if raw == "" {
			continue
		}
		for _, seg := range splitCleanProposalFileSegments(raw) {
			skills, workflows = appendClassifiedProposalFileTarget(seg, skills, workflows, seenSkill, seenWF)
		}
	}
	return skills, workflows
}

func splitCleanProposalFileSegments(raw string) []string {
	cleaned := strings.NewReplacer("`", "", "\"", "", "'", "").Replace(raw)
	var out []string
	for _, part := range strings.Split(cleaned, ",") {
		seg := strings.TrimSpace(part)
		if seg == "" || strings.Contains(seg, "..") {
			continue
		}
		seg = strings.TrimSuffix(path.Clean(strings.ReplaceAll(seg, "\\", "/")), "/")
		if seg != "" && seg != "." && !strings.HasPrefix(seg, "/") {
			out = append(out, seg)
		}
	}
	return out
}

func appendClassifiedProposalFileTarget(seg string, skills, workflows []string, seenSkill, seenWF map[string]bool) ([]string, []string) {
	low := strings.ToLower(seg)
	if strings.HasPrefix(low, "skills/") {
		slug, _, _ := strings.Cut(seg[len("skills/"):], "/")
		if proposalSkillSlugRe.MatchString(slug) && !seenSkill[slug] {
			seenSkill[slug] = true
			skills = append(skills, slug)
		}
	} else if strings.HasPrefix(low, "workflows/") {
		name := seg[len("workflows/"):]
		if proposalWorkflowFileRe.MatchString(name) && !seenWF[name] {
			seenWF[name] = true
			workflows = append(workflows, name)
		}
	}
	return skills, workflows
}

func findRetiredProposalTargets(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for i, group := range lists {
		prefix := "skills/"
		if i%2 == 1 {
			prefix = "workflows/"
		}
		for _, item := range group {
			key := prefix + strings.ToLower(item)
			if retiredProposalTargetSet[key] && !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	return out
}

func isSkillCreationProposal(rec brain.Record) bool {
	low := strings.ToLower(rec.Title + "\n" + rec.Body)
	for _, marker := range []string{"draft skills for ", "missing skill", "missing-skill:", "auto-distilled-"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func proposalFileHeaderValue(line string) string {
	if v, ok := recordFieldVal(line, "file:"); ok {
		return v
	}
	low := strings.ToLower(line)
	if !strings.HasPrefix(low, "target:") && !strings.HasPrefix(low, "scope:") {
		return ""
	}
	for _, sep := range []string{" file:", "\tfile:"} {
		if idx := strings.Index(low, sep); idx >= 0 {
			return strings.TrimSpace(line[idx+len(sep):])
		}
	}
	return ""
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
		if line := strings.TrimSpace(raw); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func parseProposalSessions(line string) (int, bool) {
	if !strings.HasPrefix(strings.ToLower(line), "sessions:") {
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
	norm := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	for _, raw := range strings.Split(norm, "\n") {
		if raw != strings.TrimLeft(raw, " \t") {
			continue
		}
		if strings.HasPrefix(raw, "## Eval gate") || strings.Contains(strings.ToLower(raw), "missing-skill:") {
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
			if len(out) > 0 && !(onlyConsolidateMetaHeaders(out) && nextNonBlankStartsWith(lines[i+1:], "Dream of ")) {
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
		if !strings.HasPrefix(low, "occurrences:") && !strings.HasPrefix(low, "lastseen:") && !strings.HasPrefix(low, "last_seen:") {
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
	low := strings.ToLower(line)
	if strings.HasPrefix(low, "evidence:") && strings.TrimSpace(line[len("evidence:"):]) != "" {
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
