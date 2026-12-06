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
	for _, ln := range strings.Split(body, "\n") {
		dreamDedupeParseBodyLine(ln, &m)
	}
	return m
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
	switch {
	case strings.HasPrefix(ln, "Target: "):
		parseTargetLine(ln, m)
	case strings.HasPrefix(ln, "Signal: "):
		if m.signalID == "" {
			m.signalID = cleanSignalID(strings.TrimPrefix(ln, "Signal: "))
		}
	case strings.HasPrefix(ln, "ActionScope: "):
		if m.actionScope == "" {
			m.actionScope = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(ln, "ActionScope: ")))
		}
	case strings.HasPrefix(strings.ToLower(ln), "file:"):
		if m.file == "" {
			m.file = strings.TrimSpace(ln[len("file:"):])
		}
	case strings.HasPrefix(ln, "Evidence: conversation "):
		if m.sessionID == "" {
			rest := strings.TrimPrefix(ln, "Evidence: conversation ")
			if fs := strings.Fields(rest); len(fs) > 0 {
				m.sessionID = fs[0]
			}
		}
	}
}

func parseTargetLine(ln string, m *proposalMeta) {
	rest, ok := strings.CutPrefix(ln, "Target: ")
	if !ok {
		return
	}
	if t, after, ok := strings.Cut(rest, "Kind:"); ok {
		if strings.EqualFold(strings.TrimSpace(t), "harness") {
			m.target = "harness"
		} else {
			m.target = "project"
		}
		if k, f, ok := strings.Cut(after, "File:"); ok {
			m.kind = strings.ToLower(strings.TrimSpace(k))
			m.file = strings.TrimSpace(f)
		}
		return
	}
	if t, f, ok := strings.Cut(rest, "File:"); ok {
		m.file = strings.TrimSpace(f)
		rest = t
	}
	if fields := strings.Fields(rest); len(fields) > 0 {
		if strings.EqualFold(fields[0], "harness") {
			m.target = "harness"
		} else if strings.EqualFold(fields[0], "project") {
			m.target = "project"
		}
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
