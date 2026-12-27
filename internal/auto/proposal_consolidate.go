package auto

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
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

type proposalTargetState uint8

const (
	targetPresent proposalTargetState = iota
	targetMissing
	targetUnknown
)

type proposalGroupBucket struct {
	key  string
	recs []brain.Record
}

const (
	stillRegressingProposalTTL = 14 * 24 * time.Hour
	generalProposalTTL         = 30 * 24 * time.Hour
)

// consolidateProposals deduplicates open proposals sharing the same canonical
// key and retires stale still_regressing, >30d unactioned auto/dream, and
// retired/missing-target proposals during a real sweep. It edits records in
// place via brain.Edit and never deletes rows from brain.db (PRD R7).
func (r *run) consolidateProposals(targets []dream.Target) {
	if r.dry || !brainDBExists(r.o.Home) {
		return
	}
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	open, err := brain.List(g, brain.ListFilter{Kind: "proposal", Open: true})
	if err != nil || len(open) == 0 {
		return
	}
	harnessRoot := resolveConsolidateHarnessRoot(r.o.Repo, r.o.Home, targets)
	survivors, merged := r.consolidateDuplicateGroups(g, open)
	retiredStill, retiredTTL, retiredTargets := r.retireStaleProposals(g, survivors, harnessRoot)
	if merged > 0 || retiredStill > 0 || retiredTTL > 0 || retiredTargets > 0 {
		r.invalidateProposalCache()
		r.say(formatConsolidateSummary(merged, retiredStill, retiredTTL, retiredTargets))
	}
}

func autoUsableProjectPath(raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" || p == search.GlobalWorkspace || !filepath.IsAbs(p) {
		return "", false
	}
	if clean := filepath.Clean(p); clean == string(filepath.Separator) || clean == "/" {
		return "", false
	}
	return p, true
}

func autoUsableNonHomePath(raw, home string) (string, bool) {
	proj, ok := autoUsableProjectPath(raw)
	h := strings.TrimSpace(home)
	if !ok || (h != "" && trail.SameDir(proj, h)) {
		return "", false
	}
	return proj, true
}

func isConsolidateHarnessRoot(proj, home string) bool {
	p, ok := autoUsableNonHomePath(proj, home)
	return ok && trail.HasHarnessTree(p)
}

func resolveConsolidateHarnessRoot(repo, home string, targets []dream.Target) string {
	if isConsolidateHarnessRoot(repo, home) {
		return strings.TrimSpace(repo)
	}
	for _, t := range targets {
		if isConsolidateHarnessRoot(t.Root, home) {
			return strings.TrimSpace(t.Root)
		}
	}
	return ""
}

func isAutoOrDreamProposal(rec brain.Record) bool {
	if isDerivedProposal(rec) {
		return true
	}
	lowTitle := strings.ToLower(strings.TrimSpace(rec.Title))
	if strings.HasPrefix(lowTitle, "dream, ") || strings.HasPrefix(lowTitle, "auto, ") || strings.HasPrefix(lowTitle, "auto ask:") {
		return true
	}
	return strings.HasPrefix(strings.TrimLeft(rec.Body, "\r\n"), "Dream of ")
}

func formatConsolidateSummary(merged, retiredStill, retiredTTL, retiredTargets int) string {
	msg := fmt.Sprintf("proposals: consolidated %d duplicate(s), retired %d stale still_regressing", merged, retiredStill)
	if retiredTTL > 0 {
		msg += fmt.Sprintf(", retired %d stale (>30d)", retiredTTL)
	}
	if retiredTargets > 0 {
		msg += fmt.Sprintf(", retired %d missing/retired target(s)", retiredTargets)
	}
	return msg
}

func (r *run) consolidateDuplicateGroups(g brain.Options, open []brain.Record) (survivors []brain.Record, merged int) {
	var buckets []proposalGroupBucket
	byKey := map[string]int{}
	for _, rec := range open {
		if !isAutoOrDreamProposal(rec) {
			survivors = append(survivors, rec)
			continue
		}
		key := proposalDedupeKey(rec)
		if key == "" {
			survivors = append(survivors, rec)
			continue
		}
		buckets = appendProposalGroupBucket(buckets, byKey, key, rec)
	}
	for _, b := range buckets {
		if len(b.recs) == 1 {
			survivors = append(survivors, b.recs[0])
			continue
		}
		kept, count := r.mergeProposalGroup(g, b.key, b.recs)
		survivors = append(survivors, kept)
		merged += count
	}
	return survivors, merged
}

func appendProposalGroupBucket(buckets []proposalGroupBucket, byKey map[string]int, key string, rec brain.Record) []proposalGroupBucket {
	if idx, exists := byKey[key]; exists {
		buckets[idx].recs = append(buckets[idx].recs, rec)
		return buckets
	}
	if idx := matchingFileBucketIndex(buckets, key); idx >= 0 {
		oldKey := buckets[idx].key
		buckets[idx].recs = append(buckets[idx].recs, rec)
		if narrowFileBucketKey(oldKey, key) {
			delete(byKey, oldKey)
			buckets[idx].key = key
			byKey[key] = idx
		}
		return buckets
	}
	byKey[key] = len(buckets)
	return append(buckets, proposalGroupBucket{key: key, recs: []brain.Record{rec}})
}

func matchingFileBucketIndex(buckets []proposalGroupBucket, key string) int {
	if !strings.HasPrefix(key, "file|") {
		return -1
	}
	for i := range buckets {
		if proposalKeysMatch(buckets[i].key, key) {
			return i
		}
	}
	return -1
}

func narrowFileBucketKey(curKey, incomingKey string) bool {
	_, curAS, _, ok1 := parseFileDedupeKey(curKey)
	_, inAS, _, ok2 := parseFileDedupeKey(incomingKey)
	return ok1 && ok2 && curAS == "" && inAS != ""
}

func (r *run) mergeProposalGroup(g brain.Options, key string, grp []brain.Record) (brain.Record, int) {
	slices.SortFunc(grp, compareCanonicalProposal)
	keep := grp[0]
	totalOcc := 0
	latest := time.Time{}
	var superseded []string
	for i, rec := range grp {
		totalOcc += parseProposalOccurrences(rec.Body)
		if ts := proposalLastSeen(rec); ts.After(latest) {
			latest = ts
		}
		if i > 0 {
			superseded = append(superseded, rec.ID)
		}
	}
	if latest.IsZero() {
		latest = r.o.now()
	}
	narrowedScope := narrowedProposalActionScope(keep, grp[1:])
	updatedKeep := formatConsolidatedSurvivorBody(keep, narrowedScope, totalOcc, latest, superseded)
	if err := brain.Edit(g, brain.EditInput{ID: keep.ID, Body: strings.NewReader(redact.Redact(updatedKeep))}); err != nil {
		return keep, 0
	}
	keep.Body = updatedKeep
	merged := 0
	rejected := "rejected"
	for _, dup := range grp[1:] {
		note := fmt.Sprintf("## Auto-consolidated\n\nSuperseded by %s (duplicate key: `%s`; record preserved per R7).", keep.ID, oneLine(key))
		body := strings.TrimRight(dup.Body, "\n") + "\n\n" + note + "\n"
		if brain.Edit(g, brain.EditInput{ID: dup.ID, Status: &rejected, Body: strings.NewReader(redact.Redact(body))}) == nil {
			merged++
		}
	}
	return keep, merged
}

func narrowedProposalActionScope(keep brain.Record, dups []brain.Record) string {
	if proposalActionScopeHeader(keep) != "" {
		return ""
	}
	for _, rec := range dups {
		if as := proposalActionScopeHeader(rec); as != "" {
			return as
		}
	}
	return ""
}

func compareCanonicalProposal(a, b brain.Record) int {
	aAuto, bAuto := isAutoOrDreamProposal(a), isAutoOrDreamProposal(b)
	if aAuto != bAuto {
		if !aAuto {
			return -1
		}
		return 1
	}
	at, bt := proposalLastSeen(a), proposalLastSeen(b)
	if !at.Equal(bt) {
		if at.After(bt) {
			return -1
		}
		return 1
	}
	return strings.Compare(b.ID, a.ID)
}

func formatConsolidatedSurvivorBody(keep brain.Record, narrowedScope string, totalOcc int, latest time.Time, superseded []string) string {
	headers, rest := splitProposalHeaderAndBody(keep.Body)
	headers = upsertHeaderLine(headers, "Occurrences", strconv.Itoa(totalOcc))
	headers = upsertHeaderLine(headers, "LastSeen", latest.UTC().Format(time.RFC3339))
	if narrowedScope != "" && proposalActionScopeHeader(keep) == "" {
		headers = upsertHeaderLine(headers, "ActionScope", narrowedScope)
	}
	shown := superseded
	extra := 0
	if len(shown) > 10 {
		extra = len(shown) - 10
		shown = shown[:10]
	}
	note := "Consolidated duplicates: " + strings.Join(shown, ", ")
	if extra > 0 {
		note += fmt.Sprintf(" (+%d more)", extra)
	}
	if isDerivedProposal(keep) {
		note = "    [" + note + "]"
	} else {
		note = "## Auto-consolidated\n\n" + note
	}
	return assembleProposalBody(headers, rest, note)
}

func (r *run) retireStaleProposals(g brain.Options, open []brain.Record, harnessRoot string) (retiredStill, retiredTTL, retiredTargets int) {
	dig, _ := metrics.ReadLatestDailyDigest(r.o.Home)
	recovered := recoveredSignalSet(dig)
	now := r.o.now()
	rejected := "rejected"
	for _, rec := range open {
		kind, reason := staleProposalReason(rec, recovered, harnessRoot, now)
		if reason == "" {
			continue
		}
		note := fmt.Sprintf("## Auto-consolidated\n\n%s (record preserved per R7).", reason)
		body := strings.TrimRight(rec.Body, "\n") + "\n\n" + note + "\n"
		if brain.Edit(g, brain.EditInput{ID: rec.ID, Status: &rejected, Body: strings.NewReader(redact.Redact(body))}) != nil {
			continue
		}
		switch kind {
		case "target":
			retiredTargets++
		case "still":
			retiredStill++
		case "ttl":
			retiredTTL++
		}
	}
	return retiredStill, retiredTTL, retiredTargets
}

func staleProposalReason(rec brain.Record, recovered map[string]bool, harnessRoot string, now time.Time) (string, string) {
	if isAutoOrDreamProposal(rec) && proposalScopeKey(rec) == "harness" {
		if missing := missingProposalTargets(harnessRoot, rec); len(missing) > 0 {
			return "target", fmt.Sprintf("Target(s) retired or missing in harness checkout: %s", strings.Join(missing, ", "))
		}
	}
	if isDerivedProposal(rec) && isStillRegressingProposal(rec) {
		if reason := staleStillRegressingReason(rec, recovered, now); reason != "" {
			return "still", reason
		}
	}
	if isAutoOrDreamProposal(rec) {
		if lastSeen := proposalLastSeen(rec); !lastSeen.IsZero() && now.Sub(lastSeen) > generalProposalTTL {
			return "ttl", fmt.Sprintf("TTL expired: unactioned >30d (last seen %s)", lastSeen.UTC().Format(time.RFC3339))
		}
	}
	return "", ""
}

func recoveredSignalSet(dig *metrics.DailyDigest) map[string]bool {
	if dig == nil {
		return nil
	}
	out := map[string]bool{}
	for _, a := range dig.Actions {
		if a.SignalID != "" && a.Status == metrics.StatusRecovered {
			out[a.SignalID] = true
		}
	}
	return out
}

func staleStillRegressingReason(rec brain.Record, recovered map[string]bool, now time.Time) string {
	sigID, _ := extractProposalAttribution(rec)
	if sigID == "" {
		sigID = firstSignalID(rec.Title)
	}
	if sigID != "" && recovered[sigID] {
		return fmt.Sprintf("Signal `%s` recovered in latest daily digest", sigID)
	}
	lastSeen := proposalLastSeen(rec)
	if !lastSeen.IsZero() && now.Sub(lastSeen) > stillRegressingProposalTTL {
		return fmt.Sprintf("TTL expired: no recurrence of still_regressing for >14d (last seen %s)", lastSeen.UTC().Format(time.RFC3339))
	}
	return ""
}

func missingProposalTargets(harnessRoot string, rec brain.Record) []string {
	fileSkills, fileWorkflows, hasFileHeader := extractProposalFileTargets(rec.Body)
	if hasFileHeader {
		return missingFromTargetLists(harnessRoot, rec, true, fileSkills, fileWorkflows)
	}
	text := rec.Title + "\n" + rec.Body
	proseSkills := collectProseTargetMatches(text, proposalSkillRe)
	proseWorkflows := collectProseTargetMatches(text, proposalWorkflowRe)
	return missingFromTargetLists(harnessRoot, rec, false, proseSkills, proseWorkflows)
}

func missingFromTargetLists(harnessRoot string, rec brain.Record, explicit bool, skills, workflows []string) []string {
	if retired := findRetiredProposalTargets(skills, workflows); len(retired) > 0 {
		return retired
	}
	if isSkillCreationProposal(rec) || strings.TrimSpace(harnessRoot) == "" {
		return nil
	}
	fsRoot, err := os.OpenRoot(harnessRoot)
	if err != nil {
		return nil
	}
	defer fsRoot.Close()
	if explicit {
		return missingExplicitFileTargets(fsRoot, skills, workflows)
	}
	var missing []string
	missing = append(missing, missingProposalSkillSlugs(fsRoot, skills)...)
	return append(missing, missingProposalWorkflowFiles(fsRoot, workflows)...)
}

func missingProposalSkillSlugs(fsRoot *os.Root, slugs []string) []string {
	if len(slugs) == 0 {
		return nil
	}
	var missing []string
	for _, slug := range slugs {
		if checkSkillTarget(fsRoot, slug) != targetMissing {
			return nil
		}
		missing = append(missing, "skills/"+slug)
	}
	return missing
}

func missingProposalWorkflowFiles(fsRoot *os.Root, files []string) []string {
	if len(files) == 0 {
		return nil
	}
	var missing []string
	for _, name := range files {
		if checkWorkflowTarget(fsRoot, name) != targetMissing {
			return nil
		}
		missing = append(missing, "workflows/"+name)
	}
	return missing
}

func missingExplicitFileTargets(fsRoot *os.Root, skills, workflows []string) []string {
	var missing []string
	for _, slug := range skills {
		if checkSkillTarget(fsRoot, slug) == targetMissing {
			missing = append(missing, "skills/"+slug)
		}
	}
	for _, name := range workflows {
		if checkWorkflowTarget(fsRoot, name) == targetMissing {
			missing = append(missing, "workflows/"+name)
		}
	}
	return missing
}

func checkSkillTarget(fsRoot *os.Root, slug string) proposalTargetState {
	if st := checkRootDir(fsRoot, "skills"); st != targetPresent {
		return st
	}
	dir := filepath.Join("skills", slug)
	if st := checkRootDir(fsRoot, dir); st != targetPresent {
		return st
	}
	return checkRootRegularFile(fsRoot, filepath.Join(dir, "SKILL.md"))
}

func checkWorkflowTarget(fsRoot *os.Root, name string) proposalTargetState {
	if st := checkRootDir(fsRoot, "workflows"); st != targetPresent {
		return st
	}
	return checkRootRegularFile(fsRoot, filepath.Join("workflows", name))
}

func checkRootDir(fsRoot *os.Root, rel string) proposalTargetState {
	info, err := fsRoot.Lstat(rel)
	if err != nil {
		if isMissingTargetErr(err) {
			return targetMissing
		}
		return targetUnknown
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return targetMissing
	}
	return targetPresent
}

func checkRootRegularFile(fsRoot *os.Root, rel string) proposalTargetState {
	info, err := fsRoot.Lstat(rel)
	if err != nil {
		if isMissingTargetErr(err) {
			return targetMissing
		}
		return targetUnknown
	}
	if !info.Mode().IsRegular() {
		return targetMissing
	}
	return targetPresent
}

func isMissingTargetErr(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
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
	if end+1 < len(text) && text[end] == '.' && isProseTargetAlphaNum(text[end+1]) {
		return false
	}
	return !strings.HasPrefix(text[end:], "/..")
}

func isProseTargetAlphaNum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func extractProposalFileTargets(body string) (skills, workflows []string, hasFileHeader bool) {
	seenSkill, seenWF := map[string]bool{}, map[string]bool{}
	for _, line := range proposalHeaderLines(body) {
		raw := proposalFileHeaderValue(line)
		if raw == "" {
			continue
		}
		hasFileHeader = true
		for _, seg := range splitCleanProposalFileSegments(raw) {
			skills, workflows = appendClassifiedProposalFileTarget(seg, skills, workflows, seenSkill, seenWF)
		}
	}
	return skills, workflows, hasFileHeader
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
	if autoHasASCIIPrefixFold(seg, "skills/") {
		slug, _, _ := strings.Cut(seg[len("skills/"):], "/")
		if proposalSkillSlugRe.MatchString(slug) && !seenSkill[slug] {
			seenSkill[slug] = true
			skills = append(skills, slug)
		}
	} else if autoHasASCIIPrefixFold(seg, "workflows/") {
		name := seg[len("workflows/"):]
		if proposalWorkflowFileRe.MatchString(name) && !seenWF[name] {
			seenWF[name] = true
			workflows = append(workflows, name)
		}
	}
	return skills, workflows
}

func findRetiredProposalTargets(skills, workflows []string) []string {
	seen := map[string]bool{}
	var out []string
	out = appendRetiredTargets(out, seen, "skills/", skills)
	return appendRetiredTargets(out, seen, "workflows/", workflows)
}

func appendRetiredTargets(out []string, seen map[string]bool, prefix string, items []string) []string {
	for _, item := range items {
		key := prefix + strings.ToLower(item)
		if retiredProposalTargetSet[key] && !seen[key] {
			seen[key] = true
			out = append(out, key)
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
