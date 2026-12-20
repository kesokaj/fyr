package models

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

func formatScoreSummary(sc ScoreBreakdown) string {
	return fmt.Sprintf("score=%.2f post=%.2f ucb=%.2f pen=%.2f n=%.1f",
		sc.RankScore, sc.PosteriorMean, sc.ExploreBonus, sc.HeadroomPenalty, sc.DecayedRuns)
}

func allActivePoolsExhausted(eligible []CatalogEntry, pools []Pool) bool {
	if len(pools) == 0 || len(eligible) == 0 {
		return false
	}
	matched := 0
	for _, e := range eligible {
		p, ok := FindPoolForModel(pools, e.Family, e.ID)
		if !ok {
			return false
		}
		pct, has := PoolHeadroomPct(p)
		if !has {
			return false
		}
		matched++
		if pct > 0 {
			return false
		}
	}
	return matched > 0
}

func nonExhaustedOrAll(entries []CatalogEntry, pools []Pool) []CatalogEntry {
	if len(pools) == 0 {
		return entries
	}
	healthy := filterEntries(entries, func(e CatalogEntry) bool {
		p, ok := FindPoolForModel(pools, e.Family, e.ID)
		if !ok {
			return true
		}
		pct, has := PoolHeadroomPct(p)
		return !has || pct > 0
	})
	if len(healthy) > 0 {
		return healthy
	}
	return entries
}

func findGeminiPool(pools []Pool) (Pool, bool) {
	for _, p := range pools {
		low := strings.ToLower(p.Name)
		if strings.Contains(low, "gemini") || strings.Contains(low, "google") {
			return p, true
		}
	}
	return Pool{}, false
}

func familyPoolAtOrBelow(pools []Pool, wantGemini bool, floorPct int) (Pool, bool) {
	var p Pool
	var ok bool
	if wantGemini {
		p, ok = findGeminiPool(pools)
	} else {
		p, ok = findAnthropicPool(pools)
	}
	if !ok {
		return Pool{}, false
	}
	pct, has := PoolHeadroomPct(p)
	return p, has && pct <= floorPct
}

func isGeminiFamily(family, id string) bool {
	f := strings.ToLower(strings.TrimSpace(family))
	return f == "gemini" || f == "google" || strings.HasPrefix(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(id), "models/")), "gemini")
}

func isAnthropicFamily(family string) bool {
	return strings.EqualFold(strings.TrimSpace(family), "anthropic")
}

func goneFallbackNote(prevModel, newModel string, goneIDs map[string]bool) string {
	if prevModel != "" && prevModel != newModel && goneIDs[prevModel] {
		return fmt.Sprintf("previous model %s is gone from agy models; fell back to %s", prevModel, newModel)
	}
	return ""
}

func filterEntries(in []CatalogEntry, keep func(CatalogEntry) bool) []CatalogEntry {
	var out []CatalogEntry
	for _, e := range in {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}

func rankCandidates(candidates []CatalogEntry, role, tier string, pools []Pool) (CatalogEntry, ScoreBreakdown) {
	return rankCandidatesWithPeers(candidates, role, tier, pools, computePeerSubfamilyStats(candidates))
}

func rankCandidatesWithPeers(candidates []CatalogEntry, role, tier string, pools []Pool, peers map[peerSubfamilyKey]peerSubfamilyStat) (CatalogEntry, ScoreBreakdown) {
	totalSamples := TotalRoleSamples(candidates)
	type scored struct {
		entry CatalogEntry
		score ScoreBreakdown
	}
	items := make([]scored, len(candidates))
	for i, c := range candidates {
		items[i] = scored{entry: c, score: scoreCandidateWithPeers(c, role, tier, totalSamples, pools, peers)}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return betterScoredCandidate(role, items[i].entry, items[i].score, items[j].entry, items[j].score)
	})
	return items[0].entry, items[0].score
}

func betterScoredCandidate(role string, a CatalogEntry, sa ScoreBreakdown, b CatalogEntry, sb ScoreBreakdown) bool {
	if ra, rb := roundMicro(sa.RankScore), roundMicro(sb.RankScore); ra != rb {
		return ra > rb
	}
	if la, lb := latencySortKey(a.Evidence.WorkMeanSeconds), latencySortKey(b.Evidence.WorkMeanSeconds); la != lb {
		return la < lb
	}
	if cmp := compareModelVersions(a.ID, b.ID); cmp != 0 {
		return cmp > 0
	}
	return betterEffortTieBreak(role, entryEffort(a), entryEffort(b))
}

func roundMicro(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1e6) / 1e6
}

func latencySortKey(sec float64) float64 {
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return math.Inf(1)
	}
	return roundMicro(sec)
}

func betterEffortTieBreak(role, effortA, effortB string) bool {
	if preferNonXHighRole(role) {
		ra, rb := nonXHighEffortRank(effortA), nonXHighEffortRank(effortB)
		return ra != rb && ra < rb
	}
	ra, rb := equalHighEffortRank(effortA), equalHighEffortRank(effortB)
	return ra != rb && ra > rb
}

func nonXHighEffortRank(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	case "xhigh":
		return 5
	case "max":
		return 6
	default:
		return 4
	}
}

func equalHighEffortRank(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "max", "xhigh", "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func populateEntryScores(entries []CatalogEntry, pools []Pool) {
	active := filterEntries(entries, func(e CatalogEntry) bool { return e.Status != "gone" && isAutoPickEligible(e) })
	totalSamples := TotalRoleSamples(active)
	peers := computePeerSubfamilyStats(active)
	for i := range entries {
		if entries[i].InteractiveOnly || entries[i].Mode == "orchestrator" {
			entries[i].Score = nil
			continue
		}
		role, tier := defaultEntryRoleTier(entries[i])
		sc := scoreCandidateWithPeers(entries[i], role, tier, totalSamples, pools, peers)
		entries[i].Score = &sc
	}
}

func defaultEntryRoleTier(e CatalogEntry) (string, string) {
	class := NormalizeModelClass(e.Class, e.Tier)
	tier := TierForClass(class)
	if isAnthropicFamily(e.Family) {
		return "judge", tier
	}
	if class == "light" || class == "fast" {
		return "mechanical", tier
	}
	return "builder", tier
}

func compareModelVersions(idA, idB string) int {
	va, vb := effectiveVersionNums(idA), effectiveVersionNums(idB)
	n := max(len(va), len(vb))
	for i := 0; i < n; i++ {
		var xa, xb int
		if i < len(va) {
			xa = va[i]
		}
		if i < len(vb) {
			xb = vb[i]
		}
		if xa != xb {
			if xa > xb {
				return 1
			}
			return -1
		}
	}
	return 0
}

func effectiveVersionNums(id string) []int {
	nums := parseVersionNums(id)
	if len(nums) > 0 {
		return nums
	}
	if curated, ok := CuratedModelDefault(id, ""); ok && curated.Generation > 0 {
		return []int{curated.Generation}
	}
	return nums
}

func parseVersionNums(id string) []int {
	raw := numTokenRe.FindAllString(id, -1)
	nums := make([]int, 0, len(raw))
	for _, s := range raw {
		if n, err := strconv.Atoi(s); err == nil {
			nums = append(nums, n)
		}
	}
	return nums
}

// FormatCatalogEntryDetail renders one CatalogEntry for `fyr models --explain`.
func FormatCatalogEntryDetail(e CatalogEntry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ID: %s (%s)\n", e.ID, e.Status)
	fmt.Fprintf(&b, "Family/Subfamily: %s / %s · Class: %s · Effort: %s · Speed: %s · Mode: %s\n",
		e.Family, e.Subfamily, NormalizeModelClass(e.Class, e.Tier), e.Effort, e.Speed, e.Mode)
	formatCatalogEntryMetadata(&b, e)
	formatCatalogEntryPricing(&b, e)
	if e.ExternalPrior != nil {
		fmt.Fprintf(&b, "External prior: %.3f (%s)\n", *e.ExternalPrior, nonEmpty(e.ExternalPriorSource, "external"))
	}
	if e.Summary != "" {
		fmt.Fprintf(&b, "Summary: %s\n", e.Summary)
	}
	if len(e.BestFor) > 0 {
		fmt.Fprintf(&b, "Best-for: %s\n", strings.Join(e.BestFor, ", "))
	}
	if len(e.AvoidFor) > 0 {
		fmt.Fprintf(&b, "Avoid-for: %s\n", strings.Join(e.AvoidFor, ", "))
	}
	formatCatalogEntryEvidenceAndScore(&b, e)
	if e.RetiringOn != "" {
		fmt.Fprintf(&b, "Retiring: %s\n", e.RetiringOn)
	}
	if e.ChangelogNote != "" {
		fmt.Fprintf(&b, "Changelog: %s\n", e.ChangelogNote)
	}
	return b.String()
}

func formatCatalogEntryMetadata(b *strings.Builder, e CatalogEntry) {
	var parts []string
	if e.MetadataSource != "" {
		parts = append(parts, "source="+e.MetadataSource)
	}
	if e.ContextWindow > 0 {
		parts = append(parts, "context="+formatTokenCount(e.ContextWindow))
	}
	if e.MaxOutputTokens > 0 {
		parts = append(parts, "max_output="+formatTokenCount(e.MaxOutputTokens))
	}
	if e.KnowledgeCutoff != "" {
		parts = append(parts, "cutoff="+e.KnowledgeCutoff)
	}
	if len(parts) > 0 {
		fmt.Fprintf(b, "Metadata: %s\n", strings.Join(parts, " · "))
	}
}

func formatCatalogEntryPricing(b *strings.Builder, e CatalogEntry) {
	var parts []string
	switch {
	case e.InputPricePer1M != nil && e.OutputPricePer1M != nil:
		parts = append(parts, fmt.Sprintf("$%.2f/$%.2f per 1M", *e.InputPricePer1M, *e.OutputPricePer1M))
	case e.InputPricePer1M != nil:
		parts = append(parts, fmt.Sprintf("in=$%.2f/1M", *e.InputPricePer1M))
	case e.OutputPricePer1M != nil:
		parts = append(parts, fmt.Sprintf("out=$%.2f/1M", *e.OutputPricePer1M))
	}
	if e.TokensPerSec > 0 {
		parts = append(parts, fmt.Sprintf("%.1f tok/s", e.TokensPerSec))
	}
	if e.LatencySeconds > 0 {
		parts = append(parts, fmt.Sprintf("%.2fs TTFT", e.LatencySeconds))
	}
	if len(parts) > 0 {
		fmt.Fprintf(b, "Pricing/Speed: %s\n", strings.Join(parts, " · "))
	}
}

func formatCatalogEntryEvidenceAndScore(b *strings.Builder, e CatalogEntry) {
	if tot := TotalEvidenceRuns(e.Evidence); tot > 0 || e.Evidence.DecayedRuns > 0 {
		parts := []string{
			fmt.Sprintf("decayed %.2f/%.2f", e.Evidence.DecayedSuccesses, e.Evidence.DecayedRuns),
		}
		if e.Evidence.WorkRuns > 0 {
			parts = append(parts, fmt.Sprintf("work %d/%d @ %.0fs", e.Evidence.WorkPass, e.Evidence.WorkRuns, e.Evidence.WorkMeanSeconds))
		}
		parts = append(parts,
			fmt.Sprintf("trials %d/%d", max(e.Evidence.EvalPass, e.Evidence.TrialPass), max(e.Evidence.EvalRuns, e.Evidence.TrialRuns)),
			fmt.Sprintf("judge %d/%d", e.Evidence.JudgePass, e.Evidence.JudgeRuns),
			fmt.Sprintf("ratings %d", e.Evidence.RatingRuns),
		)
		fmt.Fprintf(b, "Evidence: %d runs (%s)\n", tot, strings.Join(parts, ", "))
	} else {
		b.WriteString("Evidence: 0 runs (unprobed --bench candidate)\n")
	}
	if e.Score != nil {
		extra := ""
		if e.Score.RoleEffortPenalty > 0 {
			extra = fmt.Sprintf(", role_effort_penalty=%.3f", e.Score.RoleEffortPenalty)
		}
		fmt.Fprintf(b, "Score: %.3f (posterior=%.3f, ucb1=%.3f, headroom_penalty=%.3f%s, decayed_runs=%.2f)\n",
			e.Score.RankScore, e.Score.PosteriorMean, e.Score.ExploreBonus, e.Score.HeadroomPenalty, extra, e.Score.DecayedRuns)
	}
}

func formatTokenCount(n int64) string {
	if n >= 1_000_000 && n%1_000_000 == 0 {
		return fmt.Sprintf("%dM", n/1_000_000)
	}
	if n >= 1_000 && n%1_000 == 0 {
		return fmt.Sprintf("%dK", n/1_000)
	}
	return fmt.Sprintf("%d", n)
}

// FormatCatalogText renders the catalog table and role picks for `fyr models`.
func FormatCatalogText(cat Catalog) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-30s  %-6s  %-9s  %-8s  %-10s  %-7s  %-22s  %s\n",
		"MODEL", "STATUS", "FAMILY", "CLASS", "EFFORT", "DECAYED", "SCORE (POST/UCB/PEN)", "BEST FOR")
	for _, e := range cat.Entries {
		eff := nonEmpty(e.Effort, "-")
		runs := "-"
		if n, s := EffectiveEvidence(e.Evidence); n > 0 {
			runs = fmt.Sprintf("%.1f/%.1f", s, n)
		}
		spd := "-"
		if e.Score != nil {
			spd = fmt.Sprintf("%.2f (%.2f+%.2f-%.2f)", e.Score.RankScore, e.Score.PosteriorMean, e.Score.ExploreBonus, e.Score.HeadroomPenalty)
		}
		best := e.DisplayName
		if len(e.BestFor) > 0 {
			best = strings.Join(e.BestFor, ",")
		} else if best == "" {
			best = "-"
		}
		if e.RetiringOn != "" {
			best += " [retiring " + e.RetiringOn + "]"
		}
		fmt.Fprintf(&b, "%-30s  %-6s  %-9s  %-8s  %-10s  %-7s  %-22s  %s\n",
			e.ID, e.Status, e.Family, NormalizeModelClass(e.Class, e.Tier), eff, runs, spd, best)
	}
	formatCatalogRolePicks(&b, cat.Picks)
	return b.String()
}

func formatCatalogRolePicks(b *strings.Builder, picks map[string]RolePick) {
	if len(picks) == 0 {
		return
	}
	b.WriteString("\nRole picks:\n")
	for _, role := range StandardRoles {
		p, ok := picks[role]
		if !ok {
			continue
		}
		line := fmt.Sprintf("  %s: %s — %s", p.Role, p.Model, p.Reason)
		if p.FallbackReason != "" && p.FallbackReason != p.Reason {
			line += fmt.Sprintf(" [fallback: %s]", p.FallbackReason)
		}
		b.WriteString(line + "\n")
	}
}
