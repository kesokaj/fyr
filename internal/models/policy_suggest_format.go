package models

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

func suggestFromComparison(sctx suggestEvalContext, role, tier, currentID string, comp suggestComparison) PolicySuggestion {
	curCopy, chalCopy := comp.curSnap, comp.chalSnap
	sg := PolicySuggestion{
		Role: role, Tier: tier, Action: comp.action, EvidenceTier: comp.evidenceTier,
		CurrentModel: currentID, RecommendedModel: comp.challenger.ID,
		RecommendedSubfamily: comp.challenger.Subfamily, RecommendedEffort: entryEffort(comp.challenger),
		MatchedLabels: comp.labels, MatchedSamples: comp.matchedN,
		PassDeltaPP:         suggestRound1(comp.passDelta * 100),
		LatencyReductionPct: suggestRound1(comp.latCut * 100),
		TokenReductionPct:   suggestRound1(comp.tokCut * 100),
		CINonOverlapping:    comp.ciNonOverlap,
		CurrentStats:        &curCopy,
		ChallengerStats:     &chalCopy,
		Reason:              suggestComparisonReason(comp),
		Command:             suggestPolicySetCommand(sctx.pol, role, comp.challenger),
	}
	return sg
}

func suggestComparisonReason(comp suggestComparison) string {
	src := "matched evals"
	if comp.evidenceTier == "tier2_telemetry" {
		src = "role telemetry"
	} else if comp.evidenceTier == "tier2_judge" {
		src = "judge reliability telemetry"
	}
	if comp.action == SuggestActionUpgrade {
		ciNote := ""
		if comp.ciNonOverlap {
			ciNote = ", non-overlapping 95% CI"
		}
		return fmt.Sprintf("%s beats %s by +%.1f pp on %s (%.1f%% vs %.1f%%, n=%d%s)",
			comp.challenger.ID, comp.curSnap.Model, comp.passDelta*100, src,
			comp.chalSnap.PassRate*100, comp.curSnap.PassRate*100, comp.matchedN, ciNote)
	}
	var gains []string
	if comp.latCut >= SuggestDownshiftMinSaving-1e-9 {
		gains = append(gains, fmt.Sprintf("%.0f%% faster", comp.latCut*100))
	}
	if comp.tokCut >= SuggestDownshiftMinSaving-1e-9 {
		gains = append(gains, fmt.Sprintf("%.0f%% fewer tokens", comp.tokCut*100))
	}
	return fmt.Sprintf("%s matches %s within %.1f pp on %s (%.1f%% vs %.1f%%, n=%d) with %s",
		comp.challenger.ID, comp.curSnap.Model, math.Abs(comp.passDelta*100), src,
		comp.chalSnap.PassRate*100, comp.curSnap.PassRate*100, comp.matchedN, strings.Join(gains, " and "))
}

func suggestBuildProbeNew(sctx suggestEvalContext, role, tier, currentID string, newcomer CatalogEntry) PolicySuggestion {
	n, _ := EffectiveEvidence(newcomer.Evidence)
	cmd := ""
	if ModelIDRe.MatchString(newcomer.ID) {
		cmd = fmt.Sprintf("fyr models --bench --model %s --runs 3", newcomer.ID)
	}
	fam := policyEntryFamily(newcomer)
	note := ""
	if slices.Contains(sctx.pol.DisabledFamilies, fam) {
		note = fmt.Sprintf(" (family %s currently disabled; enable first)", fam)
	}
	return PolicySuggestion{
		Role: role, Tier: tier, Action: SuggestActionProbeNew, EvidenceTier: "tier3_lifecycle",
		CurrentModel: currentID, RecommendedModel: newcomer.ID,
		RecommendedSubfamily: newcomer.Subfamily, RecommendedEffort: entryEffort(newcomer),
		Reason:  fmt.Sprintf("active eligible newcomer %s has %.1f decayed runs (< %.1f)%s", newcomer.ID, n, SuggestProbeMaxDecayedRuns, note),
		Command: cmd,
	}
}

func suggestKeepReason(sctx suggestEvalContext, role, currentID string) string {
	if !sctx.idx.hasEvidenceForRole(role, currentID) {
		return fmt.Sprintf("current %s holds (fewer than %d matched samples)", currentID, SuggestMinSamples)
	}
	return fmt.Sprintf("current %s holds (no eligible challenger meets upgrade/downshift margin)", currentID)
}

func (idx suggestEvidenceIndex) hasEvidenceForRole(role, modelID string) bool {
	if row, ok := idx.roleByKey[role+"\x00"+modelID]; ok && row.OutcomeRuns >= SuggestMinSamples {
		return true
	}
	if role == "judge" {
		if row, ok := idx.judgeByID[modelID]; ok && row.Runs >= SuggestMinSamples {
			return true
		}
	}
	for lbl, m := range idx.evalByLabel {
		if suggestEvalLabelMatchesRole(lbl, role) && m[modelID].Runs >= SuggestMinSamples {
			return true
		}
	}
	return false
}

func suggestPolicySetCommand(pol Policy, role string, target CatalogEntry) string {
	parts := []string{"fyr", "models", "policy", "set"}
	fam := policyEntryFamily(target)
	if slices.Contains(pol.DisabledFamilies, fam) {
		parts = append(parts, "--enable-family", fam)
	}
	parts = append(parts, "--role", role)
	pref := pol.RolePreferences[role]
	if pref.Model != "" || len(pref.FallbackModels) > 0 {
		id := strings.TrimSpace(target.ID)
		if id != "" && ModelIDRe.MatchString(id) && !IsTierAlias(id) && !IsInteractiveOnlyID(id) {
			parts = append(parts, "--model", id)
			if pruned := pruneModelFromFallbacks(pref.FallbackModels, id); len(pruned) != len(pref.FallbackModels) && len(pruned) > 0 {
				parts = append(parts, "--fallback-models", strings.Join(pruned, ","))
			}
			return strings.Join(parts, " ")
		}
		return ""
	}
	hasAttr := false
	if sub := strings.ToLower(strings.TrimSpace(target.Subfamily)); sub != "" && policySubfamilyRe.MatchString(sub) {
		parts = append(parts, "--subfamily", sub)
		hasAttr = true
	}
	if eff := strings.ToLower(strings.TrimSpace(entryEffort(target))); slices.Contains(policyEffortLadder, eff) {
		parts = append(parts, "--effort", eff)
		hasAttr = true
	}
	if !hasAttr {
		return ""
	}
	return strings.Join(parts, " ")
}

func suggestReplaceFallbackCmd(pol Policy, role string) string {
	if _, has := pol.RolePreferences[role]; has {
		return fmt.Sprintf("fyr models policy set --clear-role %s", role)
	}
	return "fyr models --refresh"
}

func suggestRound1(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10) / 10
}

// ReportPointer returns a concise 1-line advisory pointer for `fyr report --md`
// when actionable suggestions exist, or "" when all roles are KEEP.
func (r PolicySuggestReport) ReportPointer() string {
	if r.ActionableCount <= 0 {
		return ""
	}
	var items []string
	for _, sg := range r.Suggestions {
		if sg.Action == SuggestActionKeep {
			continue
		}
		if len(items) < 3 {
			items = append(items, sg.Action+" "+sg.Role)
		}
	}
	extra := ""
	if r.ActionableCount > len(items) {
		extra = fmt.Sprintf(", +%d more", r.ActionableCount-len(items))
	}
	noun := "suggestions"
	if r.ActionableCount == 1 {
		noun = "suggestion"
	}
	return fmt.Sprintf("Model policy: %d actionable %s (%s%s) — run `fyr models policy suggest`.",
		r.ActionableCount, noun, strings.Join(items, ", "), extra)
}

// FormatPolicySuggestText renders a human-readable read-only suggestion report.
func FormatPolicySuggestText(r PolicySuggestReport) string {
	var b strings.Builder
	window := nonEmpty(r.Since, "56d")
	fmt.Fprintf(&b, "Model routing policy suggestions (read-only; since %s; actionable: %d)\n", window, r.ActionableCount)
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "  note: %s\n", n)
	}
	b.WriteString("\n")
	for _, sg := range r.Suggestions {
		cur := nonEmpty(sg.CurrentModel, "-")
		rec := nonEmpty(sg.RecommendedModel, "-")
		roleLabel := sg.Role
		if sg.Tier != "" {
			roleLabel += ":" + sg.Tier
		}
		fmt.Fprintf(&b, "%-10s  %-14s  %s -> %s\n", sg.Action, roleLabel, cur, rec)
		fmt.Fprintf(&b, "            %s\n", sg.Reason)
		if sg.Command != "" {
			fmt.Fprintf(&b, "            apply: %s\n", sg.Command)
		}
	}
	return b.String()
}
