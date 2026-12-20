package models

import (
	"fmt"
	"strings"
)

func pickPolicyCrossFamily(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	if ctx.callerFam == "anthropic" {
		return pickPolicyCrossFamilyGemini(candidates, ctx)
	}
	return pickPolicyCrossFamilyAnthropic(candidates, ctx)
}

func policyPreferCrossSubfamily(bucket []CatalogEntry, ctx policyPickCtx) ([]CatalogEntry, bool) {
	if ctx.callerSub == "" {
		return bucket, false
	}
	alt := filterEntries(bucket, func(e CatalogEntry) bool {
		if ctx.callerFam != "" && policyEntryFamily(e) != ctx.callerFam {
			return true
		}
		return e.Subfamily != "" && !strings.EqualFold(e.Subfamily, ctx.callerSub)
	})
	if len(alt) == 0 {
		return bucket, false
	}
	pref := ctx.pol.RolePreferences[ctx.role]
	skipPrefSub := pref.Subfamily != "" && strings.EqualFold(pref.Subfamily, ctx.callerSub)
	return alt, skipPrefSub
}

func pickPolicyCrossFamilyGemini(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	usable := nonExhaustedOrAll(candidates, ctx.pools)
	anthHealthy := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "anthropic" })
	if pool, low := familyPoolAtOrBelow(ctx.pools, true, FamilyFailoverHeadroomPct); low && len(anthHealthy) > 0 {
		fbBucket, skipPrefSub := policyPreferCrossSubfamily(anthHealthy, ctx)
		best, sc, shed, pfb := pickFromBucketWithPolicy(fbBucket, ctx, skipPrefSub)
		fb := fmt.Sprintf("role=%s fallback to Anthropic (%s): %s quota low (5h=%s, week=%s; floor %d%%)",
			ctx.role, best.ID, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), FamilyFailoverHeadroomPct)
		divSat := policyObservedDiversity(best, "anthropic", ctx.callerSub)
		return finalizePolicyPick(best, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, pfb), shed, divSat, ctx)
	}
	gemEntries := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "gemini" })
	if len(gemEntries) > 0 {
		best, sc, shed, pfb := pickFromBucketWithPolicy(gemEntries, ctx, false)
		reason := fmt.Sprintf("role=%s -> Gemini (%s; %s)", ctx.role, best.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, best.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(best, sc, reason, fb, shed, "cross_family", ctx)
	}
	if len(anthHealthy) > 0 {
		fbBucket, skipPrefSub := policyPreferCrossSubfamily(anthHealthy, ctx)
		best, sc, shed, pfb := pickFromBucketWithPolicy(fbBucket, ctx, skipPrefSub)
		fb := fmt.Sprintf("role=%s fallback to Anthropic (%s): no active Gemini model in agy models", ctx.role, best.ID)
		divSat := policyObservedDiversity(best, "anthropic", ctx.callerSub)
		return finalizePolicyPick(best, sc, fb, policyJoinFallback(fb, pfb), shed, divSat, ctx)
	}
	return pickPolicyStandardRole(usable, ctx)
}

func pickPolicyCrossFamilyAnthropic(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	usable := nonExhaustedOrAll(candidates, ctx.pools)
	gemHealthy := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "gemini" })
	if pool, ok := findAnthropicPool(ctx.pools); ok && (pool.Week < AnthropicJudgeFloorWeek || pool.Five < AnthropicJudgeFloorFive) && len(gemHealthy) > 0 {
		fbBucket, skipPrefSub := policyPreferCrossSubfamily(gemHealthy, ctx)
		gem, sc, shed, pfb := pickFromBucketWithPolicy(fbBucket, ctx, skipPrefSub)
		fb := fmt.Sprintf("role=%s fallback to Gemini (%s): %s quota low (5h=%s, week=%s; floor %d%%/%d%%)",
			ctx.role, gem.ID, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), AnthropicJudgeFloorFive, AnthropicJudgeFloorWeek)
		divSat := policyObservedDiversity(gem, nonEmpty(ctx.callerFam, "gemini"), ctx.callerSub)
		return finalizePolicyPick(gem, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, pfb), shed, divSat, ctx)
	}
	anthEntries := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "anthropic" })
	if len(anthEntries) > 0 {
		best, sc, shed, pfb := pickFromBucketWithPolicy(anthEntries, ctx, false)
		reason := fmt.Sprintf("role=%s -> Anthropic (%s; %s)", ctx.role, best.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, best.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(best, sc, reason, fb, shed, "cross_family", ctx)
	}
	fbBucket, skipPrefSub := policyPreferCrossSubfamily(usable, ctx)
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(fbBucket, ctx, skipPrefSub)
	fb := fmt.Sprintf("role=%s fallback to %s (%s): no active Anthropic model in agy models", ctx.role, policyFamilyLabel(chosen), chosen.ID)
	if ctx.prevModel != "" && ctx.goneIDs[ctx.prevModel] {
		fb = fmt.Sprintf("role=%s fallback to %s (%s): previous model %s is gone and no Anthropic model is active", ctx.role, policyFamilyLabel(chosen), chosen.ID, ctx.prevModel)
	}
	divSat := policyObservedDiversity(chosen, nonEmpty(ctx.callerFam, "gemini"), ctx.callerSub)
	return finalizePolicyPick(chosen, sc, fb, policyJoinFallback(fb, pfb), shed, divSat, ctx)
}

func pickPolicyCrossSubfamily(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	usable := nonExhaustedOrAll(candidates, ctx.pools)
	if ctx.callerSub != "" {
		return pickPolicyCrossSubfamilyWithCaller(usable, ctx)
	}
	if opp := policyOppositeFamilyEntries(usable, ctx); len(opp) > 0 {
		chosen, sc, shed, pfb := pickFromBucketWithPolicy(opp, ctx, false)
		reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(chosen, sc, reason, fb, shed, "cross_family", ctx)
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, false)
	return finishNoCallerSubfamilyPick(usable, chosen, sc, shed, pfb, ctx)
}

func pickPolicyCrossSubfamilyWithCaller(usable []CatalogEntry, ctx policyPickCtx) RolePick {
	diff := filterEntries(usable, func(e CatalogEntry) bool {
		if ctx.callerFam != "" && policyEntryFamily(e) != ctx.callerFam {
			return true
		}
		return e.Subfamily != "" && !strings.EqualFold(e.Subfamily, ctx.callerSub)
	})
	if len(diff) > 0 {
		if healthyDiff := filterEntries(diff, func(e CatalogEntry) bool {
			return !policyEntryBelowFailoverFloor(e, ctx.pools)
		}); len(healthyDiff) > 0 {
			diff = healthyDiff
		}
		pref := ctx.pol.RolePreferences[ctx.role]
		skipPrefSub := pref.Subfamily != "" && strings.EqualFold(pref.Subfamily, ctx.callerSub)
		chosen, sc, shed, pfb := pickFromBucketWithPolicy(diff, ctx, skipPrefSub)
		divSat := policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub)
		reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(chosen, sc, reason, fb, shed, divSat, ctx)
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, false)
	divFB := fmt.Sprintf("role=%s cross_subfamily fallback (%s): only active subfamily %q in catalog", ctx.role, chosen.ID, ctx.callerSub)
	return finalizePolicyPick(chosen, sc, divFB+" ("+formatScoreSummary(sc)+")", policyJoinFallback(divFB, pfb), shed, "same_subfamily", ctx)
}

func finishNoCallerSubfamilyPick(usable []CatalogEntry, chosen CatalogEntry, sc ScoreBreakdown, shed, pfb string, ctx policyPickCtx) RolePick {
	if ctx.callerFam != "" && policyEntryFamily(chosen) != ctx.callerFam {
		reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(chosen, sc, reason, fb, shed, "cross_family", ctx)
	}
	divFB := fmt.Sprintf("role=%s cross_subfamily fallback (%s): --caller-model not provided; cannot guarantee distinct subfamily", ctx.role, chosen.ID)
	if policyCountSubfamilies(usable) <= 1 {
		divFB = fmt.Sprintf("role=%s cross_subfamily fallback (%s): only one active subfamily in catalog", ctx.role, chosen.ID)
	}
	fb := policyJoinFallback(divFB, policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb))
	return finalizePolicyPick(chosen, sc, divFB+" ("+formatScoreSummary(sc)+")", fb, shed, "same_subfamily", ctx)
}

func policyEntryBelowFailoverFloor(e CatalogEntry, pools []Pool) bool {
	if len(pools) == 0 {
		return false
	}
	if policyEntryFamily(e) == "anthropic" {
		p, ok := findAnthropicPool(pools)
		return ok && (p.Week < AnthropicJudgeFloorWeek || p.Five < AnthropicJudgeFloorFive)
	}
	_, low := policyEntryAtOrBelowHeadroom(e, pools, FamilyFailoverHeadroomPct)
	return low
}

func policyEntryAtOrBelowHeadroom(e CatalogEntry, pools []Pool, floorPct int) (Pool, bool) {
	p, ok := FindPoolForModel(pools, e.Family, e.ID)
	if !ok {
		return Pool{}, false
	}
	pct, has := PoolHeadroomPct(p)
	return p, has && pct <= floorPct
}

func policyOppositeFamilyEntries(usable []CatalogEntry, ctx policyPickCtx) []CatalogEntry {
	if ctx.callerFam == "anthropic" {
		if _, low := familyPoolAtOrBelow(ctx.pools, true, FamilyFailoverHeadroomPct); low {
			return nil
		}
		return filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "gemini" })
	}
	if pool, ok := findAnthropicPool(ctx.pools); ok && (pool.Week < AnthropicJudgeFloorWeek || pool.Five < AnthropicJudgeFloorFive) {
		return nil
	}
	return filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "anthropic" })
}

func pickPolicyDirect(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	usable := nonExhaustedOrAll(candidates, ctx.pools)
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, false)
	divSat := policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub)
	reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
	fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
	return finalizePolicyPick(chosen, sc, reason, fb, shed, divSat, ctx)
}

func pickPolicyStandardRole(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	usable := nonExhaustedOrAll(candidates, ctx.pools)
	if pick, pinFB, handled := pickPolicyPinnedStandard(usable, ctx); handled {
		return pick
	} else if pinFB != "" {
		ctx.pinFB = policyJoinFallback(ctx.pinFB, pinFB)
	}
	pick, missSubFB, handled := pickPolicyPreferredStandard(usable, ctx)
	if handled {
		return pick
	}
	if pool, low := familyPoolAtOrBelow(ctx.pools, true, FamilyFailoverHeadroomPct); low {
		if nonGem := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) != "gemini" }); len(nonGem) > 0 {
			best, sc, shed, pfb := pickFromBucketWithPolicy(nonGem, ctx, true)
			fb := fmt.Sprintf("role=%s fallback to %s (%s): %s quota low (5h=%s, week=%s; floor %d%%)",
				ctx.role, nonEmpty(best.Family, "other"), best.ID, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), FamilyFailoverHeadroomPct)
			return finalizePolicyPick(best, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, policyJoinFallback(missSubFB, pfb)), shed, policyObservedDiversity(best, ctx.callerFam, ctx.callerSub), ctx)
		}
	}
	bucket := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "gemini" })
	if len(bucket) == 0 {
		bucket = usable
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(bucket, ctx, missSubFB != "")
	reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
	fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), policyJoinFallback(missSubFB, pfb))
	return finalizePolicyPick(chosen, sc, reason, fb, shed, policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub), ctx)
}

func pickPolicyPinnedStandard(usable []CatalogEntry, ctx policyPickCtx) (RolePick, string, bool) {
	pref, hasPref := ctx.pol.RolePreferences[ctx.role]
	if !hasPref || (pref.Model == "" && len(pref.FallbackModels) == 0) {
		return RolePick{}, "", false
	}
	healthy := filterEntries(usable, func(e CatalogEntry) bool {
		_, low := policyEntryAtOrBelowHeadroom(e, ctx.pools, FamilyFailoverHeadroomPct)
		return !low
	})
	if len(healthy) > 0 {
		if chosen, sc, shed, pfb, ok := pickPolicyPinnedInBucket(healthy, ctx); ok {
			reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
			fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
			return finalizePolicyPick(chosen, sc, reason, fb, shed, policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub), ctx), "", true
		}
	}
	chosen, sc, shed, pfb, ok := pickPolicyPinnedInBucket(usable, ctx)
	if !ok {
		return RolePick{}, pfb, false
	}
	if len(healthy) > 0 {
		return RolePick{}, "", false
	}
	reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
	fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
	return finalizePolicyPick(chosen, sc, reason, fb, shed, policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub), ctx), "", true
}

func pickPolicyPreferredStandard(usable []CatalogEntry, ctx policyPickCtx) (RolePick, string, bool) {
	pref, hasPref := ctx.pol.RolePreferences[ctx.role]
	if !hasPref || pref.Subfamily == "" {
		return RolePick{}, "", false
	}
	sub := filterEntries(usable, func(e CatalogEntry) bool { return strings.EqualFold(e.Subfamily, pref.Subfamily) })
	if len(sub) == 0 {
		return RolePick{}, fmt.Sprintf("role=%s preferred subfamily %q unavailable in catalog; falling back", ctx.role, pref.Subfamily), false
	}
	healthySub := filterEntries(sub, func(e CatalogEntry) bool {
		_, low := policyEntryAtOrBelowHeadroom(e, ctx.pools, FamilyFailoverHeadroomPct)
		return !low
	})
	if len(healthySub) > 0 {
		chosen, sc, shed, pfb := pickFromBucketWithPolicy(healthySub, ctx, true)
		reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(chosen, sc, reason, fb, shed, policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub), ctx), "", true
	}
	if p, low := policyEntryAtOrBelowHeadroom(sub[0], ctx.pools, FamilyFailoverHeadroomPct); low {
		healthyAlt := filterEntries(usable, func(e CatalogEntry) bool {
			_, altLow := policyEntryAtOrBelowHeadroom(e, ctx.pools, FamilyFailoverHeadroomPct)
			return !altLow
		})
		if len(healthyAlt) > 0 {
			best, sc, shed, pfb := pickFromBucketWithPolicy(healthyAlt, ctx, true)
			fb := fmt.Sprintf("role=%s fallback to %s (%s): %s quota low (5h=%s, week=%s; floor %d%%)",
				ctx.role, nonEmpty(best.Family, "other"), best.ID, p.Name, formatPoolPct(p.Five), formatPoolPct(p.Week), FamilyFailoverHeadroomPct)
			return finalizePolicyPick(best, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, pfb), shed, policyObservedDiversity(best, ctx.callerFam, ctx.callerSub), ctx), "", true
		}
	}
	return RolePick{}, "", false
}
