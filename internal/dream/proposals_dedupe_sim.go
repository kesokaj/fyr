package dream

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/sim"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	appliedSkillCooldown      = 7 * 24 * time.Hour
	closedProposalCooldown    = 14 * 24 * time.Hour
	proposalSimilarityMinimum = 0.65
	memoryDescJaccardMinimum  = 0.55
)

var dreamDedupePrefixes = []string{
	"dream, harness —",
	"dream, harness -",
	"dream, project —",
	"dream, project -",
	"auto, harness —",
	"auto, harness -",
	"auto, project —",
	"auto, project -",
}

// dedupeNow returns the current time for applied-proposal cooldown and 7-day
// dominant-model checks; tests override it for deterministic time control.
var dedupeNow = time.Now

var policyEffortSuffixes = []string{
	"-xhigh", "-high", "-medium", "-low", "-minimal", "-max", "-tiered", "-fast",
}

type appliedDedupeContext struct {
	home           string
	now            time.Time
	digestLoaded   bool
	digest         *metrics.DailyDigest
	dominantLoaded bool
	dominantModel  string
}

func newAppliedDedupeContext(home string, now time.Time) *appliedDedupeContext {
	if h := hooksForHome(home); h != nil && h.DedupeNow != nil {
		now = h.DedupeNow()
	}
	return &appliedDedupeContext{home: home, now: now}
}

func isAppliedStatus(status string) bool {
	return status == "applied" || strings.HasPrefix(status, "applied:")
}

func appliedSHA(status string) string {
	rest, ok := strings.CutPrefix(status, "applied:")
	if !ok {
		return ""
	}
	return strings.TrimSpace(rest)
}

func (idx *proposalIndex) addApplied(rec brain.Record, m proposalMeta, ctx *appliedDedupeContext) {
	origSignal := m.signalID
	if origSignal == "" {
		origSignal = firstSignalInText(rec.Title + "\n" + rec.Body)
	}
	m.signalID = ""
	if m.sessionID != "" {
		idx.sessions[m.sessionID] = true
	}
	if m.target != "harness" {
		if withinProposalCooldown(rec, ctx.now, closedProposalCooldown) {
			idx.add(rec.Project, m)
		}
		return
	}
	if !ctx.shouldSuppressApplied(rec, appliedSHA(rec.Status), origSignal) {
		return
	}
	idx.add(rec.Project, m)
}

// ProposalTitlesMatch reports whether two proposal or memory titles share
// normalized prefix-stripped equality or overlap coefficient >= 0.65.
func ProposalTitlesMatch(a, b string) bool {
	ta, tb := trail.NormalizeProposalTokens(a), trail.NormalizeProposalTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		sa, sb := dreamDedupeStripPrefix(a), dreamDedupeStripPrefix(b)
		return sa != "" && sa == sb
	}
	return trail.ProposalSimilarity(a, b) >= proposalSimilarityMinimum
}

// ShouldSuppressClosedProposal reports whether a closed (rejected or applied)
// proposal still suppresses matching candidates under cooldown and SIM unlocks.
func ShouldSuppressClosedProposal(home string, now time.Time, rec brain.Record, target string) bool {
	if rec.Status == "rejected" {
		return withinProposalCooldown(rec, now, closedProposalCooldown)
	}
	if !isAppliedStatus(rec.Status) {
		return false
	}
	if target != "harness" {
		return withinProposalCooldown(rec, now, closedProposalCooldown)
	}
	m := parseProposalMeta(rec.Title, rec.Body)
	origSignal := m.signalID
	if origSignal == "" {
		origSignal = firstSignalInText(rec.Title + "\n" + rec.Body)
	}
	return (&appliedDedupeContext{home: home, now: now}).shouldSuppressApplied(rec, appliedSHA(rec.Status), origSignal)
}

// MatchesActiveMemory returns the first active MEMORY-* card ID whose slug and
// title match title in the global scope or (for project proposals) project scope.
func MatchesActiveMemory(home, project, target, title string, now time.Time) (string, bool) {
	globalMems, projMems := dreamDedupeActiveMemories(home, project, now)
	if id, ok := dreamDedupeMatchMemoryList(title, globalMems); ok {
		return id, true
	}
	if target == "project" {
		return dreamDedupeMatchMemoryList(title, projMems)
	}
	return "", false
}

type dreamMemoryEntry struct {
	id   string
	slug string
	desc string
}

func dreamDedupeStripPrefix(title string) string {
	norm := strings.ToLower(strings.Join(strings.Fields(title), " "))
	for _, pref := range dreamDedupePrefixes {
		if rest, ok := strings.CutPrefix(norm, pref); ok {
			return strings.TrimSpace(rest)
		}
	}
	return norm
}

func dreamDedupeMatchMemoryList(title string, mems []dreamMemoryEntry) (string, bool) {
	for _, m := range mems {
		if dreamMemoryMatch(title, m) {
			return m.id, true
		}
	}
	return "", false
}

func dreamMemoryMatch(title string, m dreamMemoryEntry) bool {
	stripped := dreamDedupeStripPrefix(title)
	if stripped != "" {
		if stripped == strings.ToLower(strings.TrimSpace(m.desc)) ||
			(m.slug != "" && stripped == strings.ToLower(strings.TrimSpace(m.slug))) {
			return true
		}
	}
	ta := trail.NormalizeProposalTokens(title)
	if len(ta) < 3 {
		return false
	}
	if ts := trail.NormalizeProposalTokens(m.slug); len(ts) >= 3 {
		inter := dreamTokenIntersection(ta, ts)
		if inter >= 3 && float64(inter)/float64(min(len(ta), len(ts))) >= proposalSimilarityMinimum {
			return true
		}
	}
	if td := trail.NormalizeProposalTokens(m.desc); len(td) >= 3 {
		inter := dreamTokenIntersection(ta, td)
		union := len(ta) + len(td) - inter
		if inter >= 3 && float64(inter)/float64(union) >= memoryDescJaccardMinimum {
			return true
		}
	}
	return false
}

func dreamTokenIntersection(a, b []string) int {
	inter := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			inter++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return inter
}

func dreamDedupeActiveMemories(home, project string, now time.Time) (globalMems, projMems []dreamMemoryEntry) {
	if !brainDBExists(home) {
		return nil, nil
	}
	dir := dreamDedupeListDir(home, project)
	recs, err := brain.List(brain.Options{Home: home, Dir: dir, Now: func() time.Time { return now }}, brain.ListFilter{Kind: "memory", All: true})
	if err != nil {
		return nil, nil
	}
	projRepoID := dreamDedupeRepoID(home, project)
	for _, r := range recs {
		if r.Scope == "" {
			if dreamDedupeMemoryActive(r, "", now) {
				globalMems = append(globalMems, dreamNewMemoryEntry(r))
			}
			continue
		}
		if dreamDedupeProjectMatches(r, home, project, projRepoID) && dreamDedupeMemoryActive(r, dreamDedupeMemoryTop(project, r.Scope), now) {
			projMems = append(projMems, dreamNewMemoryEntry(r))
		}
	}
	return globalMems, projMems
}

func dreamDedupeListDir(home, project string) string {
	if project != "" && project != search.GlobalWorkspace {
		if info, err := os.Stat(project); err == nil && info.IsDir() {
			return project
		}
	}
	return home
}

func dreamDedupeRepoID(home, project string) string {
	if project == "" || project == home || project == search.GlobalWorkspace {
		return ""
	}
	return brain.ResolveRepoID(project)
}

func dreamDedupeProjectMatches(r brain.Record, home, project, projRepoID string) bool {
	if project == "" || project == home || project == search.GlobalWorkspace {
		return false
	}
	if r.Scope == project || trail.SameDir(r.Scope, project) {
		return true
	}
	return projRepoID != "" && r.RepoID == projRepoID
}

func dreamDedupeMemoryTop(project, scope string) string {
	for _, cand := range []string{project, scope} {
		if cand == "" {
			continue
		}
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			return cand
		}
	}
	return ""
}

func dreamDedupeMemoryActive(r brain.Record, top string, now time.Time) bool {
	if r.Status != "" && r.Status != "closed" {
		return false
	}
	if r.Validity < brain.MinActiveValidity {
		return false
	}
	return brain.ComputeMemoryValidity(top, r, 0, now) >= brain.MinActiveValidity
}

func dreamNewMemoryEntry(r brain.Record) dreamMemoryEntry {
	slug := ""
	if strings.HasPrefix(r.ID, "MEMORY-") {
		slug = strings.TrimPrefix(r.ID, "MEMORY-")
	}
	return dreamMemoryEntry{id: r.ID, slug: slug, desc: r.Title}
}

func (c *appliedDedupeContext) shouldSuppressApplied(rec brain.Record, sha, origSignal string) bool {
	if !withinAppliedCooldown(rec, c.now) {
		return false
	}
	appliedModel, unlocked := c.checkAppliedOutcome(rec.ID, sha, origSignal)
	if unlocked {
		return false
	}
	if appliedModel == "" {
		return true
	}
	return !policyGenerationShifted(appliedModel, c.dominantModel7d())
}

func withinAppliedCooldown(rec brain.Record, now time.Time) bool {
	return withinProposalCooldown(rec, now, appliedSkillCooldown)
}

func withinProposalCooldown(rec brain.Record, now time.Time, window time.Duration) bool {
	appliedAt, ok := parseAppliedTime(rec)
	if !ok {
		return false
	}
	return now.Sub(appliedAt) < window
}

func parseAppliedTime(rec brain.Record) (time.Time, bool) {
	if s := strings.TrimSpace(rec.Updated); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t, true
		}
	}
	if s := strings.TrimSpace(rec.Date); s != "" {
		if t, err := time.Parse("2006-01-02", s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (c *appliedDedupeContext) checkAppliedOutcome(proposalID, sha, origSignal string) (string, bool) {
	appliedModel := ""
	if att, err := brain.FindSIMAttemptByProposalOrSHA(c.home, proposalID, sha); err == nil && att != nil {
		if isUnlockedFieldStatus(att.FieldStatus) {
			return att.PolicyModel, true
		}
		appliedModel = strings.TrimSpace(att.PolicyModel)
	}
	if act, ok := c.findDigestAction(proposalID, sha, origSignal); ok {
		if isUnlockedFieldStatus(act.Status) {
			return appliedModel, true
		}
		if appliedModel == "" {
			appliedModel = strings.TrimSpace(act.PolicyModel)
		}
	}
	return appliedModel, false
}

func (c *appliedDedupeContext) dailyDigest() *metrics.DailyDigest {
	if !c.digestLoaded {
		c.digestLoaded = true
		c.digest, _ = metrics.ReadLatestDailyDigest(c.home)
	}
	return c.digest
}

func (c *appliedDedupeContext) dominantModel7d() string {
	if !c.dominantLoaded {
		c.dominantLoaded = true
		c.dominantModel = readDominantModel7d(c.home, c.now)
	}
	return c.dominantModel
}

func (c *appliedDedupeContext) findDigestAction(proposalID, sha, origSignal string) (metrics.DigestAppliedAction, bool) {
	d := c.dailyDigest()
	if d == nil {
		return metrics.DigestAppliedAction{}, false
	}
	var matched metrics.DigestAppliedAction
	found := false
	for _, act := range d.Actions {
		if !digestActionMatches(act, proposalID, sha, origSignal) {
			continue
		}
		if isUnlockedFieldStatus(act.Status) {
			return act, true
		}
		if !found || (matched.PolicyModel == "" && act.PolicyModel != "") {
			matched = act
			found = true
		}
	}
	return matched, found
}

func digestActionMatches(act metrics.DigestAppliedAction, proposalID, sha, origSignal string) bool {
	if proposalID != "" && act.SignalID == proposalID {
		return true
	}
	actSHA := actionAppliedSHA(act)
	if sha != "" && actSHA != "" {
		return sim.SHAPrefixMatch(actSHA, sha)
	}
	return origSignal != "" && act.SignalID == origSignal
}

func actionAppliedSHA(act metrics.DigestAppliedAction) string {
	if s := strings.TrimSpace(act.AppliedSHA); s != "" {
		return s
	}
	if rest, ok := strings.CutPrefix(strings.TrimSpace(act.RevertCmd), "git revert "); ok {
		fields := strings.Fields(rest)
		if len(fields) > 0 && !strings.EqualFold(fields[0], "HEAD") {
			return fields[0]
		}
	}
	return ""
}

func isUnlockedFieldStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == metrics.StatusStillRegressing || s == "reverted"
}

func policyGenerationKey(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	s = strings.TrimPrefix(s, "models/")
	for {
		trimmed := false
		for _, suf := range policyEffortSuffixes {
			if strings.HasSuffix(s, suf) {
				s = strings.TrimSuffix(s, suf)
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	return strings.TrimSpace(s)
}

func policyGenerationShifted(appliedModel, dominantModel string) bool {
	a := policyGenerationKey(appliedModel)
	b := policyGenerationKey(dominantModel)
	return a != "" && b != "" && a != b
}

func readDominantModel7d(home string, now time.Time) string {
	if home == "" {
		return ""
	}
	path := metrics.Path(home)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	tmp, err := os.MkdirTemp(filepath.Dir(path), "dream-dedupe-metrics-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmp)
	s, err := metrics.Snapshot(path, tmp)
	if err != nil {
		return ""
	}
	defer s.Close()
	model, err := metrics.DominantModelSince(s, now.Add(-appliedSkillCooldown))
	if err != nil {
		return ""
	}
	return model
}

func firstSignalInText(text string) string {
	for _, tok := range strings.FieldsFunc(text, isNotSignalRune) {
		if sig := cleanSignalID(tok); sig != "" {
			return sig
		}
	}
	return ""
}

func isNotSignalRune(r rune) bool { return sim.IsNotSignalRune(r) }
