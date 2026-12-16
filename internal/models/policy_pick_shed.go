package models

import (
	"fmt"
	"slices"
	"strings"
)

func pickFromBucketWithPolicy(bucket []CatalogEntry, ctx policyPickCtx, skipPrefSub bool) (CatalogEntry, ScoreBreakdown, string, string) {
	if chosen, sc, shed, pinFB, ok := pickPolicyPinnedInBucket(bucket, ctx); ok {
		return chosen, sc, shed, pinFB
	} else if pinFB != "" {
		return pickFromBucketAfterPinMiss(bucket, ctx, skipPrefSub, pinFB)
	}
	return pickFromBucketAfterPinMiss(bucket, ctx, skipPrefSub, "")
}

func pickFromBucketAfterPinMiss(bucket []CatalogEntry, ctx policyPickCtx, skipPrefSub bool, pinFB string) (CatalogEntry, ScoreBreakdown, string, string) {
	pref, hasPref := ctx.pol.RolePreferences[ctx.role]
	prefFB := pinFB
	if hasPref && pref.Subfamily != "" && !skipPrefSub {
		if sub := filterEntries(bucket, func(e CatalogEntry) bool { return strings.EqualFold(e.Subfamily, pref.Subfamily) }); len(sub) > 0 {
			bucket = sub
		} else {
			prefFB = policyJoinFallback(prefFB, fmt.Sprintf("role=%s preferred subfamily %q unavailable in catalog; falling back", ctx.role, pref.Subfamily))
		}
	}
	bucket, tierFB := policyApplyPerEntryShedding(bucket, ctx, pref, hasPref)
	chosen, sc := rankCandidatesWithPeers(bucket, ctx.role, ctx.tier, ctx.pools, ctx.peers)
	chosenShed, _ := policyEntryShedding(chosen, ctx.pools, ctx.pol.QuotaShedding)
	prefFB = policyJoinFallback(prefFB, tierFB[chosenShed])
	return chosen, sc, chosenShed, prefFB
}

func pickPolicyPinnedInBucket(bucket []CatalogEntry, ctx policyPickCtx) (CatalogEntry, ScoreBreakdown, string, string, bool) {
	pref, hasPref := ctx.pol.RolePreferences[ctx.role]
	if !hasPref || (pref.Model == "" && len(pref.FallbackModels) == 0) {
		return CatalogEntry{}, ScoreBreakdown{}, "", "", false
	}
	var missFB string
	if pref.Model != "" {
		if target, ok := findEntryByID(bucket, pref.Model); ok {
			chosen, sc, shed, shedFB := resolvePinnedWithShedding(bucket, target, ctx)
			return chosen, sc, shed, shedFB, true
		}
		missFB = fmt.Sprintf("role=%s pinned model %q unavailable in eligible candidates; falling back", ctx.role, pref.Model)
	}
	for _, fbID := range pref.FallbackModels {
		if target, ok := findEntryByID(bucket, fbID); ok {
			chosen, sc, shed, shedFB := resolvePinnedWithShedding(bucket, target, ctx)
			return chosen, sc, shed, policyJoinFallback(missFB, shedFB), true
		}
	}
	if missFB == "" {
		missFB = fmt.Sprintf("role=%s pinned fallback_models unavailable in eligible candidates; falling back", ctx.role)
	}
	return CatalogEntry{}, ScoreBreakdown{}, "", missFB, false
}

func resolvePinnedWithShedding(bucket []CatalogEntry, target CatalogEntry, ctx policyPickCtx) (CatalogEntry, ScoreBreakdown, string, string) {
	shedTier, steps := policyEntryShedding(target, ctx.pools, ctx.pol.QuotaShedding)
	chosen := target
	var shedFB string
	if steps > 0 {
		if shedTarget, ok := shedPinnedEntrySameStem(bucket, target, steps); ok {
			chosen = shedTarget
		} else {
			shedFB = fmt.Sprintf("role=%s shed target for %q (%s) unavailable; keeping %s", ctx.role, target.ID, shedTier, target.ID)
		}
	}
	totalSamples := TotalRoleSamples(bucket)
	sc := scoreCandidateWithPeers(chosen, ctx.role, ctx.tier, totalSamples, ctx.pools, ctx.peers)
	return chosen, sc, shedTier, shedFB
}

func shedPinnedEntrySameStem(bucket []CatalogEntry, target CatalogEntry, steps int) (CatalogEntry, bool) {
	origEff := entryEffort(target)
	origIdx := slices.Index(policyEffortLadder, origEff)
	if origIdx <= 0 || steps <= 0 {
		return CatalogEntry{}, false
	}
	stem, _ := bareModelStem(target.ID)
	wantIdx := max(origIdx-steps, 0)
	order := make([]int, 0, origIdx)
	order = append(order, wantIdx)
	for idx := wantIdx - 1; idx >= 0; idx-- {
		order = append(order, idx)
	}
	for idx := wantIdx + 1; idx < origIdx; idx++ {
		order = append(order, idx)
	}
	for _, idx := range order {
		wantEff := policyEffortLadder[idx]
		for _, e := range bucket {
			candStem, _ := bareModelStem(e.ID)
			if candStem == stem && entryEffort(e) == wantEff {
				return e, true
			}
		}
	}
	return CatalogEntry{}, false
}

func findEntryByID(entries []CatalogEntry, id string) (CatalogEntry, bool) {
	for _, e := range entries {
		if strings.EqualFold(e.ID, id) {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

func policyApplyPerEntryShedding(bucket []CatalogEntry, ctx policyPickCtx, pref RolePreference, hasPref bool) ([]CatalogEntry, map[string]string) {
	type shedGroup struct {
		tier    string
		steps   int
		entries []CatalogEntry
	}
	groups := map[string]*shedGroup{
		"none": {tier: "none", steps: 0},
		"soft": {tier: "soft", steps: 1},
		"hard": {tier: "hard", steps: 2},
	}
	for _, e := range bucket {
		tier, _ := policyEntryShedding(e, ctx.pools, ctx.pol.QuotaShedding)
		groups[tier].entries = append(groups[tier].entries, e)
	}
	out := make([]CatalogEntry, 0, len(bucket))
	tierFB := map[string]string{}
	for _, tier := range []string{"none", "soft", "hard"} {
		g := groups[tier]
		if len(g.entries) == 0 {
			continue
		}
		kept := g.entries
		if hasPref && pref.Effort != "" {
			var effFB string
			kept, effFB = policyFilterPreferredEffort(kept, pref.Effort, g.steps, ctx.role)
			tierFB[tier] = effFB
		} else if g.steps > 0 {
			kept = policyFilterDefaultShedEffort(kept, g.tier)
		}
		out = append(out, kept...)
	}
	return out, tierFB
}

func policyEntryShedding(e CatalogEntry, pools []Pool, qs QuotaSheddingPolicy) (string, int) {
	if p, ok := FindPoolForModel(pools, e.Family, e.ID); ok {
		if pct, has := PoolHeadroomPct(p); has {
			return policyShedForPoolPct(pct, true, qs)
		}
	}
	return "none", 0
}

func policyShedForPoolPct(pct int, has bool, qs QuotaSheddingPolicy) (string, int) {
	if !has || pct == DisabledWindow {
		return "none", 0
	}
	if pct < qs.HardHeadroomPct {
		return "hard", 2
	}
	if pct < qs.SoftHeadroomPct {
		return "soft", 1
	}
	return "none", 0
}

func policyFilterPreferredEffort(bucket []CatalogEntry, prefEffort string, steps int, role string) ([]CatalogEntry, string) {
	origIdx := slices.Index(policyEffortLadder, prefEffort)
	if origIdx < 0 {
		return bucket, ""
	}
	wantIdx := max(origIdx-steps, 0)
	wantEff := policyEffortLadder[wantIdx]
	if exact := filterEntries(bucket, func(e CatalogEntry) bool { return entryEffort(e) == wantEff }); len(exact) > 0 {
		return exact, ""
	}
	if steps > 0 {
		if stepped := policyClosestShedEffort(bucket, wantIdx, origIdx); len(stepped) > 0 {
			return stepped, ""
		}
		return bucket, fmt.Sprintf("role=%s shed effort %q (from %q) unavailable; falling back", role, wantEff, prefEffort)
	}
	return bucket, fmt.Sprintf("role=%s preferred effort %q unavailable; falling back", role, prefEffort)
}

func policyClosestShedEffort(bucket []CatalogEntry, wantIdx, origIdx int) []CatalogEntry {
	for idx := wantIdx - 1; idx >= 0; idx-- {
		eff := policyEffortLadder[idx]
		if m := filterEntries(bucket, func(e CatalogEntry) bool { return entryEffort(e) == eff }); len(m) > 0 {
			return m
		}
	}
	for idx := wantIdx + 1; idx <= origIdx; idx++ {
		eff := policyEffortLadder[idx]
		if m := filterEntries(bucket, func(e CatalogEntry) bool { return entryEffort(e) == eff }); len(m) > 0 {
			return m
		}
	}
	return nil
}

func policyFilterDefaultShedEffort(bucket []CatalogEntry, shedTier string) []CatalogEntry {
	if shedTier == "hard" {
		if lowMed := filterEntries(bucket, func(e CatalogEntry) bool {
			eff := entryEffort(e)
			return eff == "low" || eff == "medium"
		}); len(lowMed) > 0 {
			return lowMed
		}
	}
	if nonHeavy := filterEntries(bucket, func(e CatalogEntry) bool { return !modelsIsHeavyEffort(entryEffort(e)) }); len(nonHeavy) > 0 {
		return nonHeavy
	}
	return bucket
}
