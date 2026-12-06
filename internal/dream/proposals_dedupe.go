package dream

import (
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/trail"
)

type proposalMeta struct {
	rawTitle    string
	target      string
	hasTarget   bool
	kind        string
	file        string
	sessionID   string
	signalID    string
	actionScope string
	draftKey    string
}

type dreamIndexedProposal struct {
	rawTitle    string
	actionScope string
	signalID    string
}

type dreamIndexedProjectProposal struct {
	project string
	entry   dreamIndexedProposal
}

type dreamIndexedSignal struct {
	target      string
	project     string
	actionScope string
	signalID    string
}

type proposalIndex struct {
	harnessEntries  []dreamIndexedProposal
	projectEntries  []dreamIndexedProjectProposal
	sessions        map[string]bool
	textSignals     map[string]bool
	signalEntries   []dreamIndexedSignal
	fileTargets     map[string]bool
	drafts          map[string]bool
	globalMemories  []dreamMemoryEntry
	projectMemories []dreamMemoryEntry
}

func newProposalIndex() *proposalIndex {
	return &proposalIndex{
		sessions:    map[string]bool{},
		textSignals: map[string]bool{},
		fileTargets: map[string]bool{},
		drafts:      map[string]bool{},
	}
}

func parseProposalMeta(title, body string) proposalMeta {
	m := proposalMeta{
		rawTitle: title,
		target:   "project",
	}
	if strings.HasPrefix(title, "Dream, harness — draft skills for ") {
		m.target = "harness"
		m.draftKey = dreamDedupeDraftKey(title, body)
		return m
	}
	lowTitle := strings.ToLower(strings.TrimSpace(title))
	if strings.HasPrefix(lowTitle, "dream, harness") || strings.HasPrefix(lowTitle, "auto, harness") {
		m.target = "harness"
	}
	hasHeaderEvidence := false
	for _, ln := range dreamProposalHeaderLines(body) {
		if strings.HasPrefix(strings.ToLower(ln), "evidence:") {
			hasHeaderEvidence = true
		}
		dreamDedupeParseBodyLine(ln, &m)
	}
	if !hasHeaderEvidence && m.sessionID == "" {
		m.sessionID = dreamFooterSessionID(body)
	}
	return m
}

func dreamProposalHeaderLines(body string) []string {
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
			if !dreamContinueHeaderOnBlank(out, inDream, lines[i+1:]) {
				break
			}
			inDream = false
			continue
		}
		if dreamIsPreambleHeaderLine(line, out, inDream) {
			inDream = true
			continue
		}
		if !dreamLooksLikeHeaderKV(line) {
			break
		}
		inDream = false
		out = append(out, line)
	}
	return out
}

func dreamContinueHeaderOnBlank(out []string, inDream bool, rest []string) bool {
	if len(out) == 0 || inDream {
		return true
	}
	return dreamOnlyConsolidateMeta(out) && dreamNextNonBlankStartsWith(rest, "Dream of ")
}

func dreamIsPreambleHeaderLine(line string, out []string, inDream bool) bool {
	if strings.HasPrefix(line, "Dream of ") && (len(out) == 0 || dreamOnlyConsolidateMeta(out)) {
		return true
	}
	return inDream && strings.HasPrefix(line, "Left out: ")
}

func dreamOnlyConsolidateMeta(headers []string) bool {
	for _, h := range headers {
		low := strings.ToLower(h)
		if !strings.HasPrefix(low, "occurrences:") &&
			!strings.HasPrefix(low, "lastseen:") &&
			!strings.HasPrefix(low, "last_seen:") &&
			!strings.HasPrefix(low, "reportdate:") &&
			!strings.HasPrefix(low, "report_date:") &&
			!strings.HasPrefix(low, "actionscope:") &&
			!strings.HasPrefix(low, "action_scope:") {
			return false
		}
	}
	return len(headers) > 0
}

func dreamNextNonBlankStartsWith(lines []string, prefix string) bool {
	for _, raw := range lines {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return strings.HasPrefix(trimmed, prefix)
		}
	}
	return false
}

func dreamLooksLikeHeaderKV(line string) bool {
	k, _, ok := strings.Cut(line, ":")
	if !ok || k == "" || len(k) > 32 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func dreamFooterSessionID(body string) string {
	norm := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	lines := strings.Split(norm, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		ln := lines[i]
		if sid := dreamExtractConversationSession(ln); sid != "" {
			return sid
		}
		if len(ln) >= len("evidence:") && strings.EqualFold(ln[:len("evidence:")], "evidence:") {
			return ""
		}
	}
	return ""
}

func dreamExtractConversationSession(ln string) string {
	const prefix = "evidence: conversation "
	if len(ln) >= len(prefix) && strings.EqualFold(ln[:len(prefix)], prefix) {
		if fs := strings.Fields(ln[len(prefix):]); len(fs) > 0 {
			return fs[0]
		}
	}
	return ""
}

func dreamDedupeDraftKey(title, body string) string {
	norm := strings.ToLower(strings.Join(strings.Fields(title), " "))
	var lines []string
	for _, ln := range strings.Split(body, "\n") {
		if strings.HasPrefix(ln, "Draft skill") {
			lines = append(lines, ln)
		}
	}
	return norm + "\n" + strings.Join(lines, "\n")
}

func dreamDedupeParseBodyLine(ln string, m *proposalMeta) {
	if ln == "" || ln[0] == ' ' || ln[0] == '\t' || ln[0] == '#' {
		return
	}
	low := strings.ToLower(ln)
	switch {
	case strings.HasPrefix(low, "target:"):
		parseTargetLine(ln, m)
	case strings.HasPrefix(low, "signal:"):
		if m.signalID == "" {
			m.signalID = cleanSignalID(strings.TrimSpace(ln[len("signal:"):]))
		}
	case strings.HasPrefix(low, "actionscope:") || strings.HasPrefix(low, "action_scope:"):
		if m.actionScope == "" {
			_, val, _ := strings.Cut(ln, ":")
			m.actionScope = strings.ToLower(strings.TrimSpace(val))
		}
	case strings.HasPrefix(low, "kind:"):
		if m.kind == "" {
			m.kind = strings.ToLower(strings.TrimSpace(ln[len("kind:"):]))
		}
	case strings.HasPrefix(low, "file:"):
		if m.file == "" {
			m.file = strings.TrimSpace(ln[len("file:"):])
		}
	case dreamExtractConversationSession(ln) != "":
		if m.sessionID == "" {
			m.sessionID = dreamExtractConversationSession(ln)
		}
	}
}

func parseTargetLine(ln string, m *proposalMeta) {
	if len(ln) < len("target:") || !strings.EqualFold(ln[:len("target:")], "target:") {
		return
	}
	rest := strings.TrimSpace(ln[len("target:"):])
	if t, after, ok := dreamCutASCIIFold(rest, "kind:"); ok {
		dreamSetTargetIfUnset(t, m)
		dreamParseKindAndFile(after, m)
		return
	}
	if t, f, ok := dreamCutASCIIFold(rest, "file:"); ok {
		if m.file == "" {
			m.file = strings.TrimSpace(f)
		}
		rest = t
	}
	dreamSetTargetIfUnset(rest, m)
}

func dreamParseKindAndFile(after string, m *proposalMeta) {
	if k, f, ok := dreamCutASCIIFold(after, "file:"); ok {
		if m.kind == "" {
			m.kind = strings.ToLower(strings.TrimSpace(k))
		}
		if m.file == "" {
			m.file = strings.TrimSpace(f)
		}
		return
	}
	if m.kind == "" {
		if fs := strings.Fields(after); len(fs) > 0 {
			m.kind = strings.ToLower(fs[0])
		}
	}
}

func dreamCutASCIIFold(s, needle string) (string, string, bool) {
	for i := 0; i+len(needle) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(needle)], needle) {
			return s[:i], s[i+len(needle):], true
		}
	}
	return "", "", false
}

func dreamSetTargetIfUnset(raw string, m *proposalMeta) {
	if m.hasTarget {
		return
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return
	}
	if strings.EqualFold(fields[0], "harness") {
		m.target = "harness"
		m.hasTarget = true
	} else if strings.EqualFold(fields[0], "project") {
		m.target = "project"
		m.hasTarget = true
	}
}

func (idx *proposalIndex) add(project string, m proposalMeta) {
	if m.draftKey != "" {
		idx.drafts[m.draftKey] = true
		return
	}
	if m.sessionID != "" {
		idx.sessions[m.sessionID] = true
	}
	if m.signalID != "" {
		idx.addScopedSignal(project, m, m.signalID)
	}
	if m.target == "harness" && m.kind == "skill" {
		idx.addFileTarget(project, m)
	}
	idx.addTitleEntry(project, m)
}

func dreamFileScopeProject(target, project string) string {
	if target == "harness" {
		return ""
	}
	trimmed := strings.TrimSpace(project)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(real)
	}
	return clean
}

func dreamFileTargetKey(target, scopeProj, actionScope, normFile string) string {
	return target + "|" + scopeProj + "|" + actionScope + "|" + normFile
}

func (idx *proposalIndex) addFileTarget(project string, m proposalMeta) {
	normFile := trail.NormalizeProposalFilePath(m.file)
	if normFile == "" {
		return
	}
	scopeProj := dreamFileScopeProject(m.target, project)
	idx.fileTargets[dreamFileTargetKey(m.target, scopeProj, m.actionScope, normFile)] = true
	idx.fileTargets[dreamFileTargetKey(m.target, scopeProj, "*", normFile)] = true
}

func (idx *proposalIndex) seenFileTarget(project string, m proposalMeta) bool {
	normFile := trail.NormalizeProposalFilePath(m.file)
	if normFile == "" {
		return false
	}
	scopeProj := dreamFileScopeProject(m.target, project)
	if m.actionScope == "" {
		return idx.fileTargets[dreamFileTargetKey(m.target, scopeProj, "*", normFile)]
	}
	return idx.fileTargets[dreamFileTargetKey(m.target, scopeProj, m.actionScope, normFile)] ||
		idx.fileTargets[dreamFileTargetKey(m.target, scopeProj, "", normFile)]
}

func (idx *proposalIndex) addScopedSignal(project string, m proposalMeta, sig string) {
	idx.signalEntries = append(idx.signalEntries, dreamIndexedSignal{
		target:      m.target,
		project:     project,
		actionScope: m.actionScope,
		signalID:    sig,
	})
}

func (idx *proposalIndex) addRejected(project string, m proposalMeta) {
	if m.draftKey != "" {
		return
	}
	if m.sessionID != "" {
		idx.sessions[m.sessionID] = true
	}
	idx.addTitleEntry(project, m)
}

func (idx *proposalIndex) addTitleEntry(project string, m proposalMeta) {
	entry := dreamIndexedProposal{
		rawTitle:    m.rawTitle,
		actionScope: m.actionScope,
		signalID:    m.signalID,
	}
	if m.target == "harness" {
		idx.harnessEntries = append(idx.harnessEntries, entry)
		return
	}
	idx.projectEntries = append(idx.projectEntries, dreamIndexedProjectProposal{project: project, entry: entry})
}

func (idx *proposalIndex) addTextSignals(text string) {
	for _, tok := range strings.FieldsFunc(text, isNotSignalRune) {
		if sig := cleanSignalID(tok); sig != "" {
			idx.textSignals[sig] = true
		}
	}
}

func (idx *proposalIndex) addProposalSignalsFromText(project string, m proposalMeta, text string) {
	for _, tok := range strings.FieldsFunc(text, isNotSignalRune) {
		if sig := cleanSignalID(tok); sig != "" {
			idx.addScopedSignal(project, m, sig)
		}
	}
}

func (idx *proposalIndex) seen(project string, m proposalMeta) bool {
	if m.draftKey != "" {
		return idx.drafts[m.draftKey]
	}
	if m.sessionID != "" && idx.sessions[m.sessionID] {
		return true
	}
	if idx.seenFileTarget(project, m) {
		return true
	}
	if m.signalID != "" && (idx.textSignals[m.signalID] || idx.seenSignal(project, m)) {
		return true
	}
	if m.target == "harness" {
		return idx.seenHarness(m)
	}
	return idx.seenProject(project, m)
}

func (idx *proposalIndex) seenSignal(project string, m proposalMeta) bool {
	for _, s := range idx.signalEntries {
		if s.signalID != m.signalID || s.target != m.target {
			continue
		}
		if m.target == "project" && s.project != project && !trail.SameDir(s.project, project) {
			continue
		}
		if s.actionScope == "" || m.actionScope == "" || s.actionScope == m.actionScope {
			return true
		}
	}
	return false
}

func (idx *proposalIndex) seenHarness(m proposalMeta) bool {
	for _, e := range idx.harnessEntries {
		if dreamDedupeEntriesCompatible(e, m) && ProposalTitlesMatch(m.rawTitle, e.rawTitle) {
			return true
		}
	}
	_, matchedMem := dreamDedupeMatchMemoryList(m.rawTitle, idx.globalMemories)
	return matchedMem
}

func (idx *proposalIndex) seenProject(project string, m proposalMeta) bool {
	for _, pe := range idx.projectEntries {
		if pe.project != project && !trail.SameDir(pe.project, project) {
			continue
		}
		if dreamDedupeEntriesCompatible(pe.entry, m) && ProposalTitlesMatch(m.rawTitle, pe.entry.rawTitle) {
			return true
		}
	}
	if _, ok := dreamDedupeMatchMemoryList(m.rawTitle, idx.projectMemories); ok {
		return true
	}
	_, ok := dreamDedupeMatchMemoryList(m.rawTitle, idx.globalMemories)
	return ok
}

func dreamDedupeEntriesCompatible(e dreamIndexedProposal, m proposalMeta) bool {
	if e.actionScope != "" && m.actionScope != "" && e.actionScope != m.actionScope {
		return false
	}
	if e.signalID != "" && m.signalID != "" && e.signalID != m.signalID {
		return false
	}
	return true
}

func dedupeProposals(home, project string, ps []brain.Proposal) ([]brain.Proposal, error) {
	if len(ps) == 0 {
		return nil, nil
	}
	idx := newProposalIndex()
	if err := loadExistingProposals(home, project, idx); err != nil {
		return nil, err
	}
	var out []brain.Proposal
	for _, p := range ps {
		m := parseProposalMeta(p.Title, p.Body)
		if idx.seen(project, m) {
			continue
		}
		idx.add(project, m)
		idx.addFileTarget(project, m)
		out = append(out, p)
	}
	return out, nil
}

func loadExistingProposals(home, project string, idx *proposalIndex) error {
	if !brainDBExists(home) {
		return nil
	}
	recs, err := brain.List(brain.Options{Home: home, Global: true}, brain.ListFilter{Kind: "proposal"})
	if err != nil {
		return err
	}
	ctx := newAppliedDedupeContext(home, dedupeNow())
	for _, rec := range recs {
		m := parseProposalMeta(rec.Title, rec.Body)
		switch {
		case rec.Status == "queued" || rec.Status == "open":
			idx.addProposalSignalsFromText(rec.Project, m, rec.Body)
			idx.add(rec.Project, m)
			idx.addFileTarget(rec.Project, m)
		case isAppliedStatus(rec.Status):
			idx.addApplied(rec, m, ctx)
		case rec.Status == "rejected" && withinProposalCooldown(rec, ctx.now, closedProposalCooldown):
			idx.addRejected(rec.Project, m)
		}
	}
	idx.globalMemories, idx.projectMemories = dreamDedupeActiveMemories(home, project, ctx.now)
	loadOpenRecordTextSignals(home, project, idx)
	return nil
}

func loadOpenRecordTextSignals(home, project string, idx *proposalIndex) {
	if project == "" || project == home {
		return
	}
	openRecs, err := brain.List(brain.Options{Home: home, Dir: project}, brain.ListFilter{Open: true})
	if err != nil {
		return
	}
	for _, rec := range openRecs {
		if rec.Kind != "proposal" {
			idx.addTextSignals(rec.Body)
		}
	}
}
