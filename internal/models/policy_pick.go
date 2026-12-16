package models

import (
	"fmt"
	"slices"
	"strings"
)

type policyPickCtx struct {
	role, tier, prevModel string
	callerFam, callerSub  string
	pol                   Policy
	pools                 []Pool
	goneIDs               map[string]bool
	peers                 map[peerSubfamilyKey]peerSubfamilyStat
	warnFB                string
	pinFB                 string
}

func buildPolicyRolePick(chosen CatalogEntry, role, tier, reason, fb, divMode, divSat, shedTier string, sc ScoreBreakdown) RolePick {
	return RolePick{
		Role: role, Tier: nonEmpty(tier, chosen.Tier), Model: chosen.ID,
		Family: policyEntryFamily(chosen), Subfamily: chosen.Subfamily,
		DiversityMode: divMode, DiversitySatisfied: divSat, ShedTier: shedTier,
		Reason: reason, FallbackReason: fb,
		PriorMean: sc.PriorMean, PosteriorMean: sc.PosteriorMean,
		ExploreBonus: sc.ExploreBonus, EfficiencyBonus: sc.EfficiencyBonus,
		HeadroomPenalty: sc.HeadroomPenalty, RankScore: sc.RankScore, DecayedRuns: sc.DecayedRuns,
	}
}

func policyEntryFamily(e CatalogEntry) string {
	if isGeminiFamily(e.Family, e.ID) {
		return "gemini"
	}
	if isAnthropicFamily(e.Family) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.ID)), "claude") {
		return "anthropic"
	}
	return "other"
}

func policyFamilyLabel(e CatalogEntry) string {
	switch policyEntryFamily(e) {
	case "gemini":
		return "Gemini"
	case "anthropic":
		return "Anthropic"
	default:
		return nonEmpty(e.Family, "other")
	}
}

type pickExclusions struct {
	families    map[string]bool
	models      map[string]bool
	subfamilies map[string]bool
}

func (x pickExclusions) empty() bool {
	return len(x.families) == 0 && len(x.models) == 0 && len(x.subfamilies) == 0
}

func (x pickExclusions) excludes(e CatalogEntry) bool {
	if x.families[policyEntryFamily(e)] {
		return true
	}
	if x.models[strings.ToLower(strings.TrimSpace(e.ID))] {
		return true
	}
	sub := strings.ToLower(strings.TrimSpace(e.Subfamily))
	if sub == "" {
		return false
	}
	return x.subfamilies[sub] || x.subfamilies[policyEntryFamily(e)+":"+sub]
}

func buildPickExclusions(req PickRequest) (pickExclusions, error) {
	excl := pickExclusions{
		families:    make(map[string]bool, len(req.ExcludeFamilies)),
		models:      make(map[string]bool, len(req.ExcludeModels)),
		subfamilies: make(map[string]bool, len(req.ExcludeSubfamilies)),
	}
	for _, raw := range req.ExcludeFamilies {
		norm, err := NormalizePolicyFamily(raw)
		if err != nil {
			return pickExclusions{}, err
		}
		excl.families[norm] = true
	}
	for _, raw := range req.ExcludeModels {
		if norm := strings.ToLower(strings.TrimSpace(raw)); norm != "" {
			excl.models[norm] = true
		}
	}
	for _, raw := range req.ExcludeSubfamilies {
		if norm := strings.ToLower(strings.TrimSpace(raw)); norm != "" {
			excl.subfamilies[norm] = true
		}
	}
	return excl, nil
}

func resolvePickPolicyInputs(req PickRequest) (pol Policy, callerFam, callerSub string, disabledSet map[string]bool, excl pickExclusions, err error) {
	pol = DefaultPolicy()
	if req.Policy != nil {
		if pol, err = ValidateAndNormalizePolicy(*req.Policy); err != nil {
			return Policy{}, "", "", nil, pickExclusions{}, err
		}
	}
	if callerFam, err = NormalizeCallerFamily(req.CallerFamily); err != nil {
		return Policy{}, "", "", nil, pickExclusions{}, err
	}
	if cm := strings.TrimSpace(req.CallerModel); cm != "" {
		mFam, _, _ := ClassifyModel(cm, "")
		if callerFam != "" && mFam != "" && mFam != "other" && callerFam != mFam {
			return Policy{}, "", "", nil, pickExclusions{}, fmt.Errorf("conflicting caller family %q and caller model %q (family %q)", callerFam, cm, mFam)
		}
		if callerFam == "" {
			callerFam = mFam
		}
		callerSub = inferModelSubfamily(cm, mFam, IsInteractiveOnlyID(cm))
	}
	disabledSet = make(map[string]bool, len(pol.DisabledFamilies))
	for _, f := range pol.DisabledFamilies {
		disabledSet[f] = true
	}
	excl, err = buildPickExclusions(req)
	if err != nil {
		return Policy{}, "", "", nil, pickExclusions{}, err
	}
	return pol, callerFam, callerSub, disabledSet, excl, nil
}

func selectPolicyAllowedEntries(eligible []CatalogEntry, pools []Pool, pol Policy, disabledSet map[string]bool, excl pickExclusions) ([]CatalogEntry, string, error) {
	allowed := filterEntries(eligible, func(e CatalogEntry) bool {
		return !excl.excludes(e) && pol.EvaluateModel(e.ID, ModeHeadless).Allowed
	})
	if len(allowed) > 0 && !allActivePoolsExhausted(allowed, pools) {
		return allowed, "", nil
	}
	if pol.FailoverPolicy == "strict" {
		if len(allowed) == 0 && len(eligible) > 0 && excl.empty() {
			return nil, "", fmt.Errorf("%w (%w): no policy-allowed headless model (failover_policy=strict)", ErrPolicyBlocked, ErrAllPoolsExhausted)
		}
		if len(disabledSet) == 0 && excl.empty() {
			return nil, "", ErrAllPoolsExhausted
		}
		return nil, "", fmt.Errorf("%w: no healthy enabled model (failover_policy=strict)", ErrAllPoolsExhausted)
	}
	// Under failover_policy=warn, only disabled_families may fail over;
	// disabled_models and allowed_models are never bypassed.
	warnPol := pol
	warnPol.DisabledFamilies = nil
	warnPool := filterEntries(eligible, func(e CatalogEntry) bool {
		return !excl.excludes(e) && disabledSet[policyEntryFamily(e)] && warnPol.EvaluateModel(e.ID, ModeHeadless).Allowed
	})
	if len(warnPool) == 0 || allActivePoolsExhausted(warnPool, pools) {
		return nil, "", fmt.Errorf("%w (%w): no healthy policy-allowed model even after failover_policy=warn", ErrAllPoolsExhausted, ErrPolicyBlocked)
	}
	fb := "failover_policy=warn: enabled families unavailable or exhausted; falling back to disabled family"
	return nonExhaustedOrAll(warnPool, pools), fb, nil
}

func pickPolicyCandidate(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	if !IsCrossFamilyRole(ctx.role) {
		return pickPolicyStandardRole(candidates, ctx)
	}
	switch ctx.pol.DiversityMode {
	case "cross_subfamily":
		return pickPolicyCrossSubfamily(candidates, ctx)
	case "none":
		return pickPolicyDirect(candidates, ctx)
	default:
		return pickPolicyCrossFamily(candidates, ctx)
	}
}

func finalizePolicyPick(chosen CatalogEntry, sc ScoreBreakdown, reason, fb, shedTier, divSat string, ctx policyPickCtx) RolePick {
	fb = policyJoinFallback(ctx.warnFB, policyJoinFallback(ctx.pinFB, fb))
	if ctx.warnFB != "" && !strings.Contains(reason, "failover_policy=warn") {
		reason = ctx.warnFB + "; " + reason
	}
	return buildPolicyRolePick(chosen, ctx.role, ctx.tier, reason, fb, ctx.pol.DiversityMode, divSat, shedTier, sc)
}

func pickPolicyCrossFamily(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	if ctx.callerFam == "anthropic" {
		return pickPolicyCrossFamilyGemini(candidates, ctx)
	}
	return pickPolicyCrossFamilyAnthropic(candidates, ctx)
}

func pickPolicyCrossFamilyGemini(candidates []CatalogEntry, ctx policyPickCtx) RolePick {
	usable := nonExhaustedOrAll(candidates, ctx.pools)
	anthHealthy := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "anthropic" })
	if pool, low := familyPoolAtOrBelow(ctx.pools, true, FamilyFailoverHeadroomPct); low && len(anthHealthy) > 0 {
		best, sc, shed, pfb := pickFromBucketWithPolicy(anthHealthy, ctx, false, false)
		fb := fmt.Sprintf("role=%s fallback to Anthropic (%s): %s quota low (5h=%s, week=%s; floor %d%%)",
			ctx.role, best.ID, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), FamilyFailoverHeadroomPct)
		divSat := policyObservedDiversity(best, "anthropic", ctx.callerSub)
		return finalizePolicyPick(best, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, pfb), shed, divSat, ctx)
	}
	gemEntries := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "gemini" })
	if len(gemEntries) > 0 {
		best, sc, shed, pfb := pickFromBucketWithPolicy(gemEntries, ctx, true, false)
		reason := fmt.Sprintf("role=%s -> Gemini (%s; %s)", ctx.role, best.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, best.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(best, sc, reason, fb, shed, "cross_family", ctx)
	}
	if len(anthHealthy) > 0 {
		best, sc, shed, pfb := pickFromBucketWithPolicy(anthHealthy, ctx, false, false)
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
		gem, sc, shed, pfb := pickFromBucketWithPolicy(gemHealthy, ctx, true, false)
		fb := fmt.Sprintf("role=%s fallback to Gemini (%s): %s quota low (5h=%s, week=%s; floor %d%%/%d%%)",
			ctx.role, gem.ID, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), AnthropicJudgeFloorFive, AnthropicJudgeFloorWeek)
		divSat := policyObservedDiversity(gem, nonEmpty(ctx.callerFam, "gemini"), ctx.callerSub)
		return finalizePolicyPick(gem, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, pfb), shed, divSat, ctx)
	}
	anthEntries := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "anthropic" })
	if len(anthEntries) > 0 {
		best, sc, shed, pfb := pickFromBucketWithPolicy(anthEntries, ctx, false, false)
		reason := fmt.Sprintf("role=%s -> Anthropic (%s; %s)", ctx.role, best.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, best.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(best, sc, reason, fb, shed, "cross_family", ctx)
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, true, false)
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
		chosen, sc, shed, pfb := pickFromBucketWithPolicy(opp, ctx, true, false)
		reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(chosen, sc, reason, fb, shed, "cross_family", ctx)
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, true, false)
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
		chosen, sc, shed, pfb := pickFromBucketWithPolicy(diff, ctx, true, skipPrefSub)
		divSat := policyObservedDiversity(chosen, ctx.callerFam, ctx.callerSub)
		reason := fmt.Sprintf("role=%s -> %s (%s; %s)", ctx.role, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
		fb := policyJoinFallback(goneFallbackNote(ctx.prevModel, chosen.ID, ctx.goneIDs), pfb)
		return finalizePolicyPick(chosen, sc, reason, fb, shed, divSat, ctx)
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, true, false)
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
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(usable, ctx, true, false)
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
			best, sc, shed, pfb := pickFromBucketWithPolicy(nonGem, ctx, false, true)
			fb := fmt.Sprintf("role=%s fallback to %s (%s): %s quota low (5h=%s, week=%s; floor %d%%)",
				ctx.role, nonEmpty(best.Family, "other"), best.ID, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), FamilyFailoverHeadroomPct)
			return finalizePolicyPick(best, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, policyJoinFallback(missSubFB, pfb)), shed, policyObservedDiversity(best, ctx.callerFam, ctx.callerSub), ctx)
		}
	}
	bucket := filterEntries(usable, func(e CatalogEntry) bool { return policyEntryFamily(e) == "gemini" })
	if len(bucket) == 0 {
		bucket = usable
	}
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(bucket, ctx, true, missSubFB != "")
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
		chosen, sc, shed, pfb := pickFromBucketWithPolicy(healthySub, ctx, true, true)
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
			best, sc, shed, pfb := pickFromBucketWithPolicy(healthyAlt, ctx, policyEntryFamily(sub[0]) != "gemini", true)
			fb := fmt.Sprintf("role=%s fallback to %s (%s): %s quota low (5h=%s, week=%s; floor %d%%)",
				ctx.role, nonEmpty(best.Family, "other"), best.ID, p.Name, formatPoolPct(p.Five), formatPoolPct(p.Week), FamilyFailoverHeadroomPct)
			return finalizePolicyPick(best, sc, fb+" ("+formatScoreSummary(sc)+")", policyJoinFallback(fb, pfb), shed, policyObservedDiversity(best, ctx.callerFam, ctx.callerSub), ctx), "", true
		}
	}
	return RolePick{}, "", false
}

func pickFromBucketWithPolicy(bucket []CatalogEntry, ctx policyPickCtx, _, skipPrefSub bool) (CatalogEntry, ScoreBreakdown, string, string) {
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

func policyObservedDiversity(chosen CatalogEntry, callerFam, callerSub string) string {
	if callerFam != "" && policyEntryFamily(chosen) != callerFam {
		return "cross_family"
	}
	if callerSub != "" && chosen.Subfamily != "" && !strings.EqualFold(chosen.Subfamily, callerSub) {
		return "cross_subfamily"
	}
	return "same_subfamily"
}

func policyCountSubfamilies(entries []CatalogEntry) int {
	seen := map[string]bool{}
	for _, e := range entries {
		sub := strings.ToLower(strings.TrimSpace(e.Subfamily))
		if sub != "" {
			seen[policyEntryFamily(e)+":"+sub] = true
		}
	}
	return len(seen)
}

func policyJoinFallback(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range []string{a, b} {
		for _, part := range strings.Split(s, ";") {
			if p := strings.TrimSpace(part); p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return strings.Join(out, "; ")
}
