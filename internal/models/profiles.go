package models

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	changelogDateRe = regexp.MustCompile(`\b(20\d{2}-\d{2}-\d{2})\b`)
	modelSizeTokRe  = regexp.MustCompile(`^\d+(?:\.\d+)?(?:[bkm])?$`)
)

// ApplyModelProfile populates dynamic capability metadata and role guidance on
// a CatalogEntry from its normalized ID and display name. When e.MetadataResolved
// is true, only structural fields are normalized so resolved metadata is preserved.
func ApplyModelProfile(e *CatalogEntry) {
	if e == nil {
		return
	}
	applyBaseModelProfile(e, e.MetadataResolved)
}

func normalizeEntryStructural(e *CatalogEntry) string {
	fam, tier, eff := ClassifyModel(e.ID, e.DisplayName)
	e.Family = nonEmpty(e.Family, fam)
	if e.Effort == "" || eff == "orchestrator" {
		e.Effort = eff
	}
	if IsInteractiveOnlyID(e.ID) || strings.Contains(strings.ToLower(e.DisplayName), "orchestrator") || e.Effort == "orchestrator" {
		e.InteractiveOnly, e.Mode = true, "orchestrator"
	} else {
		e.Mode = "standard"
	}
	e.Subfamily = inferModelSubfamily(e.ID, e.Family, e.InteractiveOnly)
	if e.RetiringOn == "" {
		lowDisp := strings.ToLower(e.DisplayName)
		if kwIdx := earliestKeywordIndex(lowDisp, "retir", "deprecat"); kwIdx >= 0 {
			e.RetiringOn = changelogDateRe.FindString(lowDisp[kwIdx:])
		}
	}
	return NormalizeModelClass("", tier)
}

func applyBaseModelProfile(e *CatalogEntry, preserveMetadata bool) {
	if e == nil {
		return
	}
	classifiedClass := normalizeEntryStructural(e)
	if preserveMetadata {
		if e.Class == "" {
			e.Class = NormalizeModelClass(e.Class, e.Tier)
		}
		e.Tier = TierForClass(e.Class)
		if e.Speed == "" {
			e.Speed = inferModelSpeed(e)
		}
		if e.ContextWindow <= 0 {
			e.ContextWindow = inferEntryContextWindow(*e)
		}
		return
	}
	if e.Class != "" || e.Tier != "" {
		e.Class = NormalizeModelClass(e.Class, e.Tier)
	} else {
		e.Class = classifiedClass
	}
	e.Tier = TierForClass(e.Class)
	e.Speed = inferModelSpeed(e)
	populateDynamicGuidance(e)
	if e.ContextWindow <= 0 {
		e.ContextWindow = inferEntryContextWindow(*e)
	}
}

func inferEntryContextWindow(e CatalogEntry) int64 {
	if hint := ParseContextWindowHint(e.DisplayName); hint > 0 {
		return hint
	}
	if hint := ParseContextWindowHint(e.ChangelogNote); hint > 0 {
		return hint
	}
	if curated, ok := CuratedModelDefault(e.ID, e.Subfamily); ok && curated.ContextWindow > 0 {
		return curated.ContextWindow
	}
	return DefaultContextWindow(e.ID)
}

func inferModelSubfamily(id, family string, interactive bool) string {
	if interactive {
		return "orchestrator"
	}
	stem, _ := bareModelStem(id)
	var kept []string
	for i, tok := range strings.FieldsFunc(stem, func(r rune) bool { return r == '-' || r == '_' }) {
		if (i == 0 && (tok == "gemini" || tok == "claude")) || modelSizeTokRe.MatchString(tok) {
			continue
		}
		kept = append(kept, tok)
	}
	if len(kept) == 0 {
		return nonEmpty(family, "other")
	}
	return strings.Join(kept, "-")
}

func inferModelSpeed(e *CatalogEntry) string {
	if e.InteractiveOnly || e.Mode == "orchestrator" {
		return "balanced"
	}
	class := NormalizeModelClass(e.Class, e.Tier)
	if class == "unknown" {
		if e.Effort == "low" {
			return "fast"
		}
		return "balanced"
	}
	if class == "light" || (class == "fast" && e.Effort != "xhigh" && e.Effort != "max") || e.Effort == "low" {
		return "fast"
	}
	if class == "frontier" && (e.Effort == "high" || e.Effort == "xhigh" || e.Effort == "max") {
		return "deep"
	}
	return "balanced"
}

func populateDynamicGuidance(e *CatalogEntry) {
	effLabel := nonEmpty(e.Effort, "default")
	class := NormalizeModelClass(e.Class, e.Tier)
	switch {
	case e.InteractiveOnly || e.Mode == "orchestrator":
		e.BestFor, e.AvoidFor = []string{"interactive-sessions"}, []string{"headless-work", "eval", "bench"}
		e.Summary = "Interactive multi-phase orchestrator; excluded from headless routing"
	case class == "unknown":
		e.BestFor, e.AvoidFor = nil, nil
		e.Summary = fmt.Sprintf("Dynamic %s (%s) model (unclassified)", nonEmpty(e.Family, "other"), effLabel)
	case isAnthropicFamily(e.Family):
		if class == "frontier" {
			e.BestFor, e.AvoidFor = []string{"judge", "reviewer", "verifier", "architecture"}, []string{"mechanical"}
		} else {
			e.BestFor, e.AvoidFor = []string{"judge", "reviewer", "verifier"}, []string{"quota-constrained-bulk"}
		}
		e.Summary = fmt.Sprintf("Dynamic %s (%s) cross-family model", e.Family, effLabel)
	case isGeminiFamily(e.Family, e.ID):
		if class == "frontier" {
			e.BestFor, e.AvoidFor = []string{"builder", "planner", "architecture"}, []string{"mechanical"}
		} else {
			e.BestFor, e.AvoidFor = []string{"mechanical", "builder"}, nil
		}
		e.Summary = fmt.Sprintf("Dynamic %s (%s) model", e.Family, effLabel)
	default:
		e.BestFor, e.AvoidFor = []string{"fallback"}, []string{"cross-family-judge"}
		e.Summary = fmt.Sprintf("Dynamic %s (%s) model", nonEmpty(e.Family, "other"), effLabel)
	}
}

// RunAgyChangelog runs `agy changelog` best-effort in probeWorkDir() with
// process-group cleanup.
func RunAgyChangelog(ctx context.Context, agyPath string) string {
	return runAgyChangelogForHome(ctx, "", agyPath)
}

func runAgyChangelogForHome(ctx context.Context, home, agyPath string) string {
	if strings.TrimSpace(agyPath) == "" {
		return ""
	}
	out, err := runAgyProbeCapped(ctx, home, agyPath, ChangelogTimeout, 2*time.Second, MaxChangelogOut, "changelog")
	if err != nil {
		return ""
	}
	return ansiCSIRe.ReplaceAllString(out, "")
}

// EnrichCatalogChangelog runs `agy changelog` best-effort (never failing the
// caller), enriches ChangelogNote/RetiringOn on cat.Entries, and saves cat.
// Fails closed without updating picks or saving models.json when
// models-policy.json or models-overrides.json under home is invalid.
func EnrichCatalogChangelog(ctx context.Context, home, agyPath string, cat Catalog) Catalog {
	var polPtr *Policy
	var ovPtr *Overrides
	if strings.TrimSpace(home) != "" {
		pol, ok, err := LoadPolicy(home)
		if err != nil {
			return cat
		}
		if ok {
			polPtr = &pol
		}
		ov, ok, err := LoadOverrides(home)
		if err != nil {
			return cat
		}
		if ok {
			ovPtr = &ov
		}
	}
	enrichEntriesFromChangelog(ctx, home, agyPath, cat.Entries, ovPtr)
	populateEntryScores(cat.Entries, cat.Pools)
	cat.Picks = computeStandardPicksWithPolicy(cat.Entries, cat.Picks, cat.Pools, polPtr)
	if strings.TrimSpace(home) != "" {
		_ = SaveCatalog(home, cat)
	}
	return cat
}

func enrichEntriesFromChangelog(ctx context.Context, home, agyPath string, entries []CatalogEntry, ov *Overrides) {
	raw := runAgyChangelogForHome(ctx, home, agyPath)
	if strings.TrimSpace(raw) == "" {
		return
	}
	applyChangelogTextWithOverrides(raw, entries, ov)
}

func applyChangelogText(raw string, entries []CatalogEntry) {
	applyChangelogTextWithOverrides(raw, entries, nil)
}

func applyChangelogTextWithOverrides(raw string, entries []CatalogEntry, ov *Overrides) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i := range entries {
		applyChangelogLinesToEntry(&entries[i], lines, ov)
	}
}

func applyChangelogLinesToEntry(e *CatalogEntry, lines []string, ov *Overrides) {
	preserveCtx := hasOverrideContextWindow(ov, e.ID)
	if hint := ParseContextWindowHint(e.DisplayName); hint > 0 {
		if !preserveCtx && e.ContextWindow <= 0 {
			e.ContextWindow = hint
		}
		preserveCtx = true
	}
	appliedCtx := false
	for _, line := range lines {
		for _, clause := range splitChangelogClauses(line) {
			if applyChangelogClause(e, clause, preserveCtx || appliedCtx) {
				appliedCtx = true
			}
		}
	}
}

func applyChangelogClause(e *CatalogEntry, clause string, skipContextWindow bool) bool {
	low := strings.ToLower(clause)
	if clause == "" || !matchesChangelogLine(*e, low) {
		return false
	}
	if e.RetiringOn == "" {
		if kwIdx := earliestKeywordIndex(low, "retir", "deprecat"); kwIdx >= 0 {
			if m := changelogDateRe.FindString(low[kwIdx:]); m != "" {
				e.RetiringOn = m
			}
		}
	}
	appliedCtx := false
	if !skipContextWindow {
		if hint := ParseContextWindowHint(clause); hint > 0 {
			e.ContextWindow = hint
			appliedCtx = true
		}
	}
	if e.ChangelogNote == "" {
		e.ChangelogNote = shortQuote(clause)
	}
	return appliedCtx
}

func splitChangelogClauses(line string) []string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil
	}
	var clauses []string
	for _, semi := range strings.Split(trimmed, ";") {
		for _, sent := range strings.Split(semi, ". ") {
			if c := strings.TrimSpace(sent); c != "" {
				clauses = append(clauses, c)
			}
		}
	}
	return clauses
}

func matchesChangelogLine(e CatalogEntry, lowLine string) bool {
	stem, ok := bareModelStem(e.ID)
	if !ok {
		stem = strings.ToLower(strings.TrimSpace(e.ID))
	}
	if stem != "" && strings.Contains(lowLine, stem) {
		return true
	}
	sub := strings.ToLower(strings.TrimSpace(e.Subfamily))
	if sub == "" || sub == "other" || sub == "orchestrator" || sub == "gemini" || sub == "anthropic" {
		return false
	}
	hasSub, hasFam := false, false
	for _, w := range strings.FieldsFunc(lowLine, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' }) {
		hasSub = hasSub || w == sub
		hasFam = hasFam || w == e.Family || (e.Family == "anthropic" && w == "claude")
	}
	return hasSub && hasFam
}

func isAutoPickEligible(e CatalogEntry) bool {
	if e.Status == "gone" || e.InteractiveOnly || e.Mode == "orchestrator" {
		return false
	}
	return strings.TrimSpace(e.RetiringOn) == ""
}

// ResolveScopeRole determines the best role for a task based on its touched
// files scope and prompt complexity.
func ResolveScopeRole(files []string, text string) (role, rationale string) {
	low := strings.ToLower(text)
	fileCount := len(files)
	isDocOrMechanical := fileCount > 0 && fileCount <= 2
	for _, f := range files {
		lf := strings.ToLower(f)
		isDoc := strings.HasSuffix(lf, ".md") || strings.HasSuffix(lf, ".txt") ||
			strings.HasPrefix(lf, "skills/") || strings.HasPrefix(lf, "rules/") || strings.HasPrefix(lf, "context/")
		if !isDoc {
			isDocOrMechanical = false
		}
		if strings.Contains(lf, "auth") || strings.Contains(lf, "crypto") ||
			strings.Contains(lf, "sandbox") || strings.Contains(lf, "hook") ||
			strings.Contains(lf, "search") || strings.Contains(lf, "security") {
			return "builder", "critical/security scope -> builder"
		}
	}
	for _, kw := range []string{"architecture", "refactor", "security", "migration", "schema", "design"} {
		if strings.Contains(low, kw) {
			return "builder", "complex scope (" + kw + ") -> builder"
		}
	}
	if isDocOrMechanical || strings.Contains(low, "typo") || strings.Contains(low, "rename") {
		return "mechanical", "small docs/mechanical scope -> mechanical"
	}
	if fileCount > 0 && fileCount <= 3 {
		return "builder", "focused <=3-file coding scope -> builder"
	}
	return "builder", "multi-file coding scope -> builder"
}

func earliestKeywordIndex(s string, keywords ...string) int {
	best := -1
	for _, kw := range keywords {
		if idx := strings.Index(s, kw); idx >= 0 && (best < 0 || idx < best) {
			best = idx
		}
	}
	return best
}

// IsInteractiveOnlyID reports whether id refers to an interactive-only model
// (such as an orchestrator) that cannot run headless.
func IsInteractiveOnlyID(id string) bool {
	low := strings.ToLower(strings.TrimSpace(id))
	return strings.Contains(low, "orchestrator")
}

// PickAutoModelForScope resolves the best eligible listed model for files+text.
func PickAutoModelForScope(home string, files []string, text string, listed map[string]bool, ids []string) (string, string, error) {
	role, rationale := ResolveScopeRole(files, text)
	picked := PickFromListedIDs(home, listed, ids, role, "")
	if picked == "" {
		return "", "", errors.New("auto-pick model: no eligible non-orchestrator model listed by agy models")
	}
	return picked, rationale, nil
}

// PickFromListedIDs selects the best eligible listed model for role using
// empirical evidence and models-policy.json stored under home when present.
// The tier argument is ignored as a transitional no-op.
// Fails closed (returns "") if policy is corrupt or all enabled pools are exhausted.
func PickFromListedIDs(home string, listed map[string]bool, ids []string, role, tier string) string {
	var pol *Policy
	if strings.TrimSpace(home) != "" {
		loaded, _, err := LoadPolicy(home)
		if err != nil {
			return ""
		}
		pol = &loaded
	}
	entries, pools := buildListedCatalogEntriesAndPools(home, ids)
	var eligible []CatalogEntry
	for _, e := range entries {
		ApplyModelProfile(&e)
		if listed[e.ID] && isAutoPickEligible(e) {
			eligible = append(eligible, e)
		}
	}
	if len(eligible) == 0 {
		return ""
	}
	pick, err := PickFromEntriesWithPolicy(eligible, nil, pools, role, tier, PickRequest{Policy: pol})
	if err != nil {
		return ""
	}
	return pick.Model
}
