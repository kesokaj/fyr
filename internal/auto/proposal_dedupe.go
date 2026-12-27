package auto

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

var (
	proposalDateRe  = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}(?:-\d{4})?\b`)
	proposalSHARe   = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	proposalCountRe = regexp.MustCompile(`\b(?:x\d+|\d+x)\b`)
)

type proposalSpec struct {
	Project, Title, Body, UpdateBody, ReportDate, CustomKey string
	Derived                                                 bool
}

func (r *run) invalidateProposalCache() {
	if r.sweepCache != nil {
		r.sweepCache.propsLoaded, r.sweepCache.props, r.sweepCache.propsErr = false, nil, nil
	}
}

func (r *run) upsertProposal(spec proposalSpec) (id string, created bool, err error) {
	spec.Title = redact.Redact(spec.Title)
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	cand := brain.Record{Title: spec.Title, Body: spec.Body, Project: spec.Project}
	key := spec.CustomKey
	if key == "" {
		key = proposalDedupeKey(cand)
	}
	all, hasDB, err := autoDedupeAllProposals(r.o.Home, g)
	if err != nil {
		return "", false, err
	}
	if match, ok := autoDedupeMergeableOpen(all, cand, key, spec.CustomKey == "", spec.Derived); ok {
		merged := mergeRecurringProposalBody(match.Body, spec, r.o.now())
		if err := brain.Edit(g, brain.EditInput{ID: match.ID, Body: strings.NewReader(redact.Redact(merged))}); err != nil {
			return "", false, err
		}
		r.invalidateProposalCache()
		return match.ID, false, nil
	}
	if suppressID, ok := r.autoDedupeSuppressed(all, cand, key, spec, hasDB); ok {
		return suppressID, false, nil
	}
	id, err = brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Title: spec.Title, Project: spec.Project,
		Body: strings.NewReader(redact.Redact(spec.Body)),
	})
	if err != nil {
		return "", false, err
	}
	r.invalidateProposalCache()
	r.noteAutoProposalLog(spec, id)
	return id, true, nil
}

type autoProposalLog struct {
	entry      *trail.LogEntry
	firstTitle string
	count      int
}

func autoProposalLogSummary(short string, count int) string {
	if count <= 1 {
		return "queued " + short
	}
	return fmt.Sprintf("queued %d proposals (%s)", count, short)
}

func (r *run) lookupAutoProposalLog(root string) (pl *autoProposalLog, hasOther bool) {
	for k, entry := range r.autoLogs {
		if k != root && !trail.SameDir(k, root) {
			continue
		}
		if p, ok := r.autoProposalLogs[k]; ok && p.entry == entry {
			pl = p
			continue
		}
		return nil, true
	}
	return pl, false
}

func (r *run) noteAutoProposalLog(spec proposalSpec, id string) {
	root := r.autoSyncProposalRoot(spec)
	if root == "" {
		return
	}
	if pl, hasOther := r.lookupAutoProposalLog(root); hasOther {
		return
	} else if pl != nil {
		pl.count++
		pl.entry.Summary = autoProposalLogSummary(pl.firstTitle, pl.count)
		return
	}
	if r.autoLogs == nil {
		r.autoLogs = map[string]*trail.LogEntry{}
	}
	if r.autoProposalLogs == nil {
		r.autoProposalLogs = map[string]*autoProposalLog{}
	}
	now := r.o.now()
	short := autoSyncStripPrefix(spec.Title)
	entry := &trail.LogEntry{
		Date:    now.Format("2006-01-02"),
		Time:    now.Format("15:04"),
		Tag:     "auto",
		Summary: autoProposalLogSummary(short, 1),
		ID:      id,
	}
	r.autoLogs[root] = entry
	r.autoProposalLogs[root] = &autoProposalLog{
		entry:      entry,
		firstTitle: short,
		count:      1,
	}
}

func (r *run) autoSyncProposalRoot(spec proposalSpec) string {
	cand := brain.Record{Title: spec.Title, Body: spec.Body, Project: spec.Project}
	if proposalScopeKey(cand) == "harness" {
		if repo, ok := autoUsableNonHomePath(r.o.Repo, r.o.Home); ok {
			return filepath.Clean(repo)
		}
		if isConsolidateHarnessRoot(spec.Project, r.o.Home) {
			return filepath.Clean(strings.TrimSpace(spec.Project))
		}
		return ""
	}
	if proj, ok := autoUsableNonHomePath(spec.Project, r.o.Home); ok {
		return filepath.Clean(proj)
	}
	return ""
}

func autoSyncStripPrefix(title string) string {
	trimmed := strings.TrimSpace(title)
	low := strings.ToLower(trimmed)
	for _, pref := range []string{
		"auto, harness —", "auto, harness -",
		"auto, project —", "auto, project -",
		"dream, harness —", "dream, harness -",
		"dream, project —", "dream, project -",
	} {
		if strings.HasPrefix(low, pref) && len(trimmed) >= len(pref) {
			if rest := strings.TrimSpace(trimmed[len(pref):]); rest != "" {
				return rest
			}
		}
	}
	return trimmed
}

func autoDedupeAllProposals(home string, g brain.Options) ([]brain.Record, bool, error) {
	if !brainDBExists(home) {
		return nil, false, nil
	}
	all, err := brain.List(g, brain.ListFilter{Kind: "proposal"})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, err
	}
	return all, true, nil
}

func autoDedupeMergeableOpen(all []brain.Record, cand brain.Record, key string, allowFuzzy, derivedOnly bool) (brain.Record, bool) {
	for _, rec := range all {
		if rec.Status != "queued" && rec.Status != "open" {
			continue
		}
		if derivedOnly && !isDerivedProposal(rec) {
			continue
		}
		if key != "" && proposalKeysMatch(proposalDedupeKey(rec), key) {
			return rec, true
		}
		if allowFuzzy && autoDedupeFuzzyMatch(cand, rec) {
			return rec, true
		}
	}
	return brain.Record{}, false
}

func (r *run) autoDedupeSuppressed(all []brain.Record, cand brain.Record, key string, spec proposalSpec, hasDB bool) (string, bool) {
	if spec.CustomKey != "" {
		return "", false
	}
	if spec.Derived {
		if id, ok := autoDedupeMatchOpenDream(all, cand, key); ok {
			return id, true
		}
	}
	target := autoDedupeTargetOf(cand)
	if id, ok := autoDedupeMatchClosed(r.o.Home, r.o.now(), all, cand, key, target); ok {
		return id, true
	}
	if hasDB {
		return dream.MatchesActiveMemory(r.o.Home, spec.Project, target, spec.Title, r.o.now())
	}
	return "", false
}

func autoDedupeMatchOpenDream(all []brain.Record, cand brain.Record, key string) (string, bool) {
	for _, rec := range all {
		if rec.Status != "queued" && rec.Status != "open" {
			continue
		}
		if autoDedupeIsDreamTitle(rec.Title) && autoDedupeProposalMatch(cand, rec, key) {
			return rec.ID, true
		}
	}
	return "", false
}

func autoDedupeMatchClosed(home string, now time.Time, all []brain.Record, cand brain.Record, key, target string) (string, bool) {
	for _, rec := range all {
		if !autoDedupeIsClosedStatus(rec.Status) {
			continue
		}
		if autoDedupeClosedMatch(cand, rec, key) && dream.ShouldSuppressClosedProposal(home, now, rec, target) {
			return rec.ID, true
		}
	}
	return "", false
}

func autoDedupeClosedMatch(cand, rec brain.Record, key string) bool {
	if strings.HasPrefix(key, "file|") || strings.HasPrefix(proposalDedupeKey(rec), "file|") {
		fbCand := proposalFallbackDedupeKey(cand, proposalScopeKey(cand), proposalActionScopeHeader(cand))
		fbRec := proposalFallbackDedupeKey(rec, proposalScopeKey(rec), proposalActionScopeHeader(rec))
		if fbCand != "" && fbRec == fbCand {
			return autoDedupeSameScopeCompatible(cand, rec)
		}
		return autoDedupeFuzzyMatch(cand, rec)
	}
	return autoDedupeProposalMatch(cand, rec, key)
}

func autoDedupeProposalMatch(cand, rec brain.Record, key string) bool {
	if key != "" && proposalKeysMatch(proposalDedupeKey(rec), key) {
		return autoDedupeSameScopeCompatible(cand, rec)
	}
	return autoDedupeFuzzyMatch(cand, rec)
}

func autoDedupeFuzzyMatch(cand, rec brain.Record) bool {
	return autoDedupeSameScopeCompatible(cand, rec) && dream.ProposalTitlesMatch(cand.Title, rec.Title)
}

func autoDedupeSameScopeCompatible(a, b brain.Record) bool {
	if proposalScopeKey(a) != proposalScopeKey(b) {
		return false
	}
	asA, asB := proposalActionScopeHeader(a), proposalActionScopeHeader(b)
	if asA != "" && asB != "" && asA != asB {
		return false
	}
	sigA, sigB := autoDedupeSignalID(a), autoDedupeSignalID(b)
	return sigA == "" || sigB == "" || sigA == sigB
}

func autoDedupeSignalID(rec brain.Record) string {
	sig, _ := extractProposalAttribution(rec)
	if sig != "" {
		return sig
	}
	return firstSignalID(rec.Title)
}

func autoDedupeTargetOf(rec brain.Record) string {
	if proposalScopeKey(rec) == "harness" {
		return "harness"
	}
	return "project"
}

func autoDedupeIsDreamTitle(title string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(title)), "dream, ")
}

func autoDedupeIsClosedStatus(status string) bool {
	return status == "rejected" || status == "applied" || strings.HasPrefix(status, "applied:")
}

func brainDBExists(home string) bool {
	if strings.TrimSpace(home) == "" {
		return false
	}
	_, err := os.Lstat(isolate.Root(home, "brain.db"))
	return err == nil
}

func noTestAskKey(root, class string) string {
	return "ask:no-test|" + proposalProjectKey(root) + "|" + strings.ToLower(strings.TrimSpace(class))
}

func rubricAskKey(root, class, denied string) string {
	return "ask:denied|" + proposalProjectKey(root) + "|" + strings.ToLower(strings.TrimSpace(class)) + "|" + strings.ToLower(strings.TrimSpace(denied))
}

func evalGateProposalKey(class string) string {
	return "eval-gate|harness|" + strings.ToLower(strings.TrimSpace(class))
}

func proposalProjectKey(root string) string {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(real)
	}
	return clean
}

func proposalScopeKey(rec brain.Record) string {
	for _, line := range proposalHeaderLines(rec.Body) {
		if tgt := proposalHeaderTarget(line); tgt == "harness" {
			return "harness"
		} else if tgt == "project" {
			return "project:" + proposalProjectKey(rec.Project)
		}
	}
	low := strings.ToLower(strings.TrimSpace(rec.Title))
	if strings.HasPrefix(low, "auto, harness") || strings.HasPrefix(low, "dream, harness") {
		return "harness"
	}
	return "project:" + proposalProjectKey(rec.Project)
}

func proposalActionScopeHeader(rec brain.Record) string {
	for _, line := range proposalHeaderLines(rec.Body) {
		if v, ok := recordFieldVal(line, "actionscope:", "action_scope:"); ok && v != "" {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

func proposalNormalizedFile(rec brain.Record) string {
	for _, line := range proposalHeaderLines(rec.Body) {
		if raw := proposalFileHeaderValue(line); raw != "" {
			if norm := trail.NormalizeProposalFilePath(raw); norm != "" {
				return norm
			}
		}
	}
	return ""
}

func proposalDedupeKey(rec brain.Record) string {
	if k := systemAskDedupeKey(rec); k != "" {
		return k
	}
	scopeKey := proposalScopeKey(rec)
	if k := evalGateDedupeKey(rec, scopeKey); k != "" {
		return k
	}
	actionScope := proposalActionScopeHeader(rec)
	if normFile := proposalNormalizedFile(rec); normFile != "" {
		return "file|" + cleanFileKeySegment(scopeKey) + "|" + cleanFileKeySegment(actionScope) + "|" + cleanFileKeySegment(normFile)
	}
	return proposalFallbackDedupeKey(rec, scopeKey, actionScope)
}

func cleanFileKeySegment(s string) string {
	return strings.ReplaceAll(s, "|", "%7C")
}

func proposalKeysMatch(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	sA, asA, fA, okA := parseFileDedupeKey(a)
	sB, asB, fB, okB := parseFileDedupeKey(b)
	return okA && okB && sA == sB && fA == fB && (asA == "" || asB == "" || asA == asB)
}

func parseFileDedupeKey(key string) (scopeKey, actionScope, normFile string, ok bool) {
	rest, found := strings.CutPrefix(key, "file|")
	if !found {
		return "", "", "", false
	}
	parts := strings.Split(rest, "|")
	if len(parts) != 3 {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

func proposalFallbackDedupeKey(rec brain.Record, scopeKey, actionScope string) string {
	sigID, _ := extractProposalAttribution(rec)
	if sigID == "" {
		sigID = firstSignalID(rec.Title)
	}
	if sigID != "" {
		return "signal|" + scopeKey + "|" + sigID + "|" + actionScope
	}
	norm := normalizeProposalTitle(rec.Title)
	if isStillRegressingProposal(rec) {
		return "still-regressing|" + scopeKey + "|" + actionScope + "|" + norm
	}
	if norm == "" {
		return ""
	}
	return "title|" + scopeKey + "|" + actionScope + "|" + norm
}

func systemAskDedupeKey(rec brain.Record) string {
	low := strings.ToLower(strings.TrimSpace(rec.Title))
	rest, ok := strings.CutPrefix(low, "auto ask:")
	if !ok {
		return ""
	}
	rest = strings.TrimSpace(rest)
	if strings.Contains(rest, "no # auto: test line") {
		class, _, _ := strings.Cut(rest, " in ")
		return noTestAskKey(rec.Project, class)
	}
	if class, after, ok := strings.Cut(rest, " in "); ok {
		if idx := strings.LastIndex(after, "("); idx >= 0 && strings.HasSuffix(after, ")") {
			return rubricAskKey(rec.Project, class, after[idx+1:len(after)-1])
		}
	}
	return "ask|" + proposalProjectKey(rec.Project) + "|" + normalizeProposalTitle(rec.Title)
}

func evalGateDedupeKey(rec brain.Record, scopeKey string) string {
	low := strings.ToLower(strings.TrimSpace(rec.Title))
	idx := strings.Index(low, " not kept (")
	if idx < 0 {
		return ""
	}
	head := strings.TrimSpace(low[:idx])
	for _, pfx := range []string{"auto, harness — ", "auto, harness - ", "auto, project — ", "auto, project - "} {
		head = strings.TrimPrefix(head, pfx)
	}
	if head == "" {
		return ""
	}
	return "eval-gate|" + scopeKey + "|" + head
}

func isStillRegressingProposal(rec brain.Record) bool {
	low := strings.ToLower(rec.Title + "\n" + rec.Body)
	return strings.Contains(low, "still_regressing") || strings.Contains(low, "still regressing")
}

func normalizeProposalTitle(title string) string {
	low := strings.ToLower(strings.TrimSpace(title))
	for _, pfx := range []string{
		"auto, harness — ", "auto, harness - ", "auto, project — ", "auto, project - ",
		"dream, harness — ", "dream, harness - ", "dream, project — ", "dream, project - ",
	} {
		low = strings.TrimPrefix(low, pfx)
	}
	low = proposalCountRe.ReplaceAllString(proposalSHARe.ReplaceAllString(proposalDateRe.ReplaceAllString(low, " "), " "), " ")
	low = strings.NewReplacer("(", " ", ")", " ", "[", " ", "]", " ", ":", " ", ",", " ", ";", " ").Replace(low)
	return strings.Join(strings.Fields(low), " ")
}

func parseProposalOccurrences(body string) int {
	for _, line := range proposalHeaderLines(body) {
		if v, ok := recordFieldVal(line, "occurrences:"); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				return n
			}
		}
	}
	return 1
}

func proposalLastSeen(rec brain.Record) time.Time {
	for _, line := range proposalHeaderLines(rec.Body) {
		if v, ok := recordFieldVal(line, "lastseen:", "last_seen:"); ok {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err == nil {
				return t
			}
		}
	}
	return recordTime(rec)
}

func splitProposalHeaderAndBody(body string) (headers []string, rest string) {
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body), "\n")
	i := 0
	for i < len(lines) {
		raw := lines[i]
		if strings.TrimSpace(raw) == "" {
			i++
			break
		}
		if raw != strings.TrimLeft(raw, " \t") || !looksLikeHeaderKV(raw) {
			break
		}
		headers = append(headers, strings.TrimSpace(raw))
		i++
	}
	return headers, strings.TrimRight(strings.Join(lines[i:], "\n"), "\n")
}

func looksLikeHeaderKV(line string) bool {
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

func upsertHeaderLine(headers []string, key, value string) []string {
	want, line := strings.ToLower(key)+":", key+": "+value
	for i, h := range headers {
		if strings.HasPrefix(strings.ToLower(h), want) {
			headers[i] = line
			return headers
		}
	}
	return append(headers, line)
}

func mergeRecurringProposalBody(existingBody string, spec proposalSpec, now time.Time) string {
	count, stamp := parseProposalOccurrences(existingBody)+1, now.UTC().Format(time.RFC3339)
	headers, rest := splitProposalHeaderAndBody(existingBody)
	headers = upsertHeaderLine(upsertHeaderLine(headers, "Occurrences", strconv.Itoa(count)), "LastSeen", stamp)
	if spec.ReportDate != "" {
		headers = updateNewerReportDate(headers, spec.ReportDate)
	}
	if inScope := proposalActionScopeHeader(brain.Record{Body: spec.Body}); inScope != "" && proposalActionScopeHeader(brain.Record{Body: existingBody}) == "" {
		headers = upsertHeaderLine(headers, "ActionScope", inScope)
	}
	rest = stripPriorLatestSection(rest, spec.Derived)
	return assembleProposalBody(headers, rest, formatLatestOccurrence(spec, stamp, count))
}

func updateNewerReportDate(headers []string, incoming string) []string {
	for _, h := range headers {
		if v, ok := recordFieldVal(h, "reportdate:", "report_date:"); ok && v >= incoming {
			return headers
		}
	}
	return upsertHeaderLine(headers, "ReportDate", incoming)
}

func stripPriorLatestSection(rest string, derived bool) string {
	marker := "\n\n## Latest occurrence\n"
	if derived {
		marker = "\n\n    [latest occurrence "
	}
	if idx := strings.Index(rest, marker); idx >= 0 {
		return strings.TrimRight(rest[:idx], "\n")
	}
	if derived && strings.HasPrefix(rest, "    [latest occurrence ") {
		return ""
	}
	return strings.TrimRight(rest, "\n")
}

func formatLatestOccurrence(spec proposalSpec, stamp string, count int) string {
	text := strings.TrimSpace(spec.UpdateBody)
	if spec.Derived {
		head := fmt.Sprintf("    [latest occurrence %s, count %d]", stamp, count)
		if text == "" {
			return head
		}
		return head + "\n" + indentProposalBody(text)
	}
	out := fmt.Sprintf("## Latest occurrence\n\n- occurrences: %d\n- last_seen: %s", count, stamp)
	if text != "" {
		out += "\n\n" + text
	}
	return out
}

func assembleProposalBody(headers []string, rest, footer string) string {
	var parts []string
	if len(headers) > 0 {
		parts = append(parts, strings.Join(headers, "\n"))
	}
	if strings.TrimSpace(rest) != "" {
		parts = append(parts, rest)
	}
	if strings.TrimSpace(footer) != "" {
		parts = append(parts, footer)
	}
	return strings.Join(parts, "\n\n") + "\n"
}
