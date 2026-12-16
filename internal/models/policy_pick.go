package models

import (
	"fmt"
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
