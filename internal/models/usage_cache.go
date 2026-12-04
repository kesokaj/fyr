package models

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// DefaultPoolQuotaTTL is the maximum age of cached models.json pool quotas
	// reused by warm `fyr models --pick` when all active pools are >= 30%.
	DefaultPoolQuotaTTL = 10 * time.Minute

	// LowPoolQuotaTTL shortens quota cache TTL when any active pool is < 30%.
	LowPoolQuotaTTL = 2 * time.Minute

	// LowPoolQuotaPct is the headroom threshold below which LowPoolQuotaTTL applies.
	LowPoolQuotaPct = 30

	maxQuotaClockSkew = time.Minute
)

// usageNowFunc returns the current UTC clock; overridden in unit tests.
var usageNowFunc = func() time.Time { return time.Now().UTC() }

// PickRoleOptions configures catalog-based role picking and quota cache behavior.
type PickRoleOptions struct {
	Home            string
	AgyPath         string
	ForceRefresh    bool
	QuotaTTL        time.Duration                                 // <= 0 uses AdaptivePoolQuotaTTL(cat.Pools)
	CallerFamily    string                                        // optional caller family for cross-family roles
	CallerModel     string                                        // optional concrete caller model for cross-subfamily diversity
	ExcludeFamilies []string                                      // optional per-call hard family exclusions
	Policy          *Policy                                       // nil loads LoadPolicy(Home) (fail closed on error)
	UsageProbe      func(context.Context, string) (string, error) // nil uses UsageProbeFunc
	Now             func() time.Time                              // nil uses usageNowFunc
}

// AdaptivePoolQuotaTTL returns LowPoolQuotaTTL (2m) when any active pool has
// headroom < 30%, otherwise DefaultPoolQuotaTTL (10m).
func AdaptivePoolQuotaTTL(pools []Pool) time.Duration {
	minPct := 101
	for _, p := range pools {
		if pct, ok := PoolHeadroomPct(p); ok && pct < minPct {
			minPct = pct
		}
	}
	if minPct < LowPoolQuotaPct {
		return LowPoolQuotaTTL
	}
	return DefaultPoolQuotaTTL
}

// HasFreshPoolQuotas reports whether cat carries structurally valid pool quotas
// whose QuotaUpdatedAt timestamp is within ttl of now (and not far in the future).
func HasFreshPoolQuotas(cat Catalog, now time.Time, ttl time.Duration) bool {
	if ttl <= 0 || len(cat.Pools) == 0 {
		return false
	}
	rawTS := strings.TrimSpace(cat.QuotaUpdatedAt)
	if rawTS == "" {
		return false
	}
	ts, err := time.Parse(time.RFC3339Nano, rawTS)
	if err != nil {
		return false
	}
	age := now.UTC().Sub(ts.UTC())
	if age > ttl || age < -maxQuotaClockSkew {
		return false
	}
	return validCachedPools(cat.Pools)
}

func validCachedPools(pools []Pool) bool {
	if len(pools) == 0 || len(pools) > poolsLimit {
		return false
	}
	for _, p := range pools {
		name := strings.TrimSpace(p.Name)
		if name == "" || len(name) > poolLimit {
			return false
		}
		if !validPoolWindow(p.Five) || !validPoolWindow(p.Week) {
			return false
		}
	}
	return true
}

func validPoolWindow(v int) bool {
	return v == DisabledWindow || (v >= 0 && v <= 100)
}

// PickRoleFromCatalogForHome selects an active model from cat for role+tier,
// enforcing models-policy.json (fail-closed), reusing fresh cached pool quotas
// when available unless opts.ForceRefresh is set, and returning any freshly
// probed live pools to persist into models.json.
func PickRoleFromCatalogForHome(ctx context.Context, cat Catalog, opts PickRoleOptions, role, tier string) (RolePick, []Pool, error) {
	normRole, normTier, err := NormalizeRoleTier(role, tier)
	if err != nil {
		return RolePick{}, nil, err
	}
	normCaller, err := NormalizeCallerFamily(opts.CallerFamily)
	if err != nil {
		return RolePick{}, nil, err
	}
	pol, err := resolvePickRoleOptionsPolicy(opts)
	if err != nil {
		return RolePick{}, nil, err
	}
	req := PickRequest{
		CallerFamily:    normCaller,
		CallerModel:     opts.CallerModel,
		ExcludeFamilies: opts.ExcludeFamilies,
		Policy:          &pol,
	}
	ttl := opts.QuotaTTL
	if ttl <= 0 {
		ttl = AdaptivePoolQuotaTTL(cat.Pools)
	}
	freshCache := !opts.ForceRefresh && HasFreshPoolQuotas(cat, modelsNow(opts.Now), ttl)
	if shouldUseAnthropicQuotaProbe(normRole, pol, opts, normCaller, freshCache) {
		return pickCrossFamilyWithQuota(ctx, cat, opts, normRole, normTier, req, freshCache)
	}
	return pickRoleWithQuota(ctx, cat, opts, normRole, normTier, req, freshCache)
}

func resolvePickRoleOptionsPolicy(opts PickRoleOptions) (Policy, error) {
	if opts.Policy != nil {
		return ValidateAndNormalizePolicy(*opts.Policy)
	}
	if strings.TrimSpace(opts.Home) != "" {
		pol, _, err := LoadPolicy(opts.Home)
		return pol, err
	}
	return DefaultPolicy(), nil
}

func shouldUseAnthropicQuotaProbe(normRole string, pol Policy, opts PickRoleOptions, normCaller string, freshCache bool) bool {
	if !IsCrossFamilyRole(normRole) {
		return false
	}
	if opts.AgyPath == "" && !freshCache {
		return false
	}
	if slices.Contains(pol.DisabledFamilies, "anthropic") {
		return false
	}
	for _, ex := range opts.ExcludeFamilies {
		if f, err := NormalizePolicyFamily(ex); err == nil && f == "anthropic" {
			return false
		}
	}
	if pol.DiversityMode == "cross_family" {
		effCaller := normCaller
		if effCaller == "" && strings.TrimSpace(opts.CallerModel) != "" {
			effCaller, _, _ = ClassifyModel(opts.CallerModel, "")
		}
		if effCaller == "anthropic" {
			return false
		}
	}
	return true
}

func pickRoleWithQuota(ctx context.Context, cat Catalog, opts PickRoleOptions, normRole, normTier string, req PickRequest, freshCache bool) (RolePick, []Pool, error) {
	activePools := cat.Pools
	var livePools []Pool
	if !freshCache {
		activePools = nil
		if opts.AgyPath != "" {
			if uText, err := probeUsageForHomeWith(ctx, opts.Home, opts.AgyPath, opts.UsageProbe); err == nil {
				if parsed, perr := ParseUsage(uText); perr == nil {
					livePools, activePools = parsed, parsed
				}
			}
		}
	}
	pick, err := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, activePools, normRole, normTier, req)
	if err != nil {
		return RolePick{}, livePools, err
	}
	if freshCache && IsCrossFamilyRole(normRole) && pick.FallbackReason == "" && !strings.Contains(pick.Reason, "cached") {
		pick.Reason += "; cached"
	}
	return pick, livePools, nil
}

func pickCrossFamilyWithQuota(ctx context.Context, cat Catalog, opts PickRoleOptions, normRole, normTier string, req PickRequest, freshCache bool) (RolePick, []Pool, error) {
	pick, err := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, nil, normRole, normTier, req)
	if err != nil {
		return RolePick{}, nil, err
	}
	if !isAnthropicEntryID(cat.Entries, pick.Model) {
		return pickRoleWithQuota(ctx, cat, opts, normRole, normTier, req, freshCache)
	}
	fallbackReq := req
	fallbackReq.ExcludeFamilies = append(slices.Clone(req.ExcludeFamilies), "anthropic")
	if req.Policy != nil {
		strictPol := policyClone(*req.Policy)
		strictPol.FailoverPolicy = "strict"
		fallbackReq.Policy = &strictPol
	}
	fallbackPick, ferr := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, nil, normRole, normTier, fallbackReq)
	if ferr != nil {
		return pickRoleWithQuota(ctx, cat, opts, normRole, normTier, req, freshCache)
	}
	_, reason, fb, livePools, activePools := resolveAnthropicQuota(ctx, cat, opts, normRole, pick.Model, fallbackPick.Model, freshCache)
	if fb != "" {
		return applyAnthropicQuotaFallback(cat, fallbackPick, fallbackReq, req, activePools, livePools, normRole, normTier, reason, fb)
	}
	return finalizeAnthropicPick(cat, pick, activePools, normRole, normTier, req, reason), livePools, nil
}

func applyAnthropicQuotaFallback(cat Catalog, fallbackPick RolePick, fallbackReq, origReq PickRequest, activePools, livePools []Pool, normRole, normTier, reason, fb string) (RolePick, []Pool, error) {
	if len(activePools) == 0 {
		fallbackPick.Reason = reason
		fallbackPick.FallbackReason = policyJoinFallback(fb, fallbackPick.FallbackReason)
		return fallbackPick, livePools, nil
	}
	repick, rerr := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, activePools, normRole, normTier, fallbackReq)
	if rerr != nil {
		picked, perr := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, activePools, normRole, normTier, origReq)
		return picked, livePools, perr
	}
	if repick.Model != fallbackPick.Model {
		reason, fb = rewriteFallbackModelName(reason, fb, fallbackPick.Model, repick)
	}
	repick.Reason = reason
	repick.FallbackReason = policyJoinFallback(fb, repick.FallbackReason)
	return repick, livePools, nil
}

func rewriteFallbackModelName(reason, fb, oldID string, repick RolePick) (string, string) {
	famLabel := "Gemini"
	if repick.Family != "gemini" {
		famLabel = nonEmpty(repick.Family, "other")
	}
	reason = strings.ReplaceAll(reason, "Gemini ("+oldID+")", famLabel+" ("+repick.Model+")")
	fb = strings.ReplaceAll(fb, "Gemini ("+oldID+")", famLabel+" ("+repick.Model+")")
	reason = strings.ReplaceAll(reason, "("+oldID+")", "("+repick.Model+")")
	fb = strings.ReplaceAll(fb, "("+oldID+")", "("+repick.Model+")")
	return reason, fb
}

func resolveAnthropicQuota(ctx context.Context, cat Catalog, opts PickRoleOptions, role, anthropicModel, geminiFallback string, freshCache bool) (model, reason, fb string, livePools, activePools []Pool) {
	if freshCache {
		model, reason, fb = evaluateAnthropicPools(cat.Pools, role, anthropicModel, geminiFallback, true)
		return model, reason, fb, nil, cat.Pools
	}
	model, reason, fb, livePools = probeAnthropicQuotaPools(ctx, opts.Home, opts.AgyPath, role, anthropicModel, geminiFallback, opts.UsageProbe)
	return model, reason, fb, livePools, livePools
}

func finalizeAnthropicPick(cat Catalog, base RolePick, pools []Pool, normRole, normTier string, req PickRequest, reason string) RolePick {
	scoredPick, serr := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, pools, normRole, normTier, req)
	if serr != nil {
		scoredPick = base
	}
	if !isAnthropicEntryID(cat.Entries, scoredPick.Model) {
		if strings.Contains(reason, "; cached") && scoredPick.FallbackReason == "" && !strings.Contains(scoredPick.Reason, "cached") {
			scoredPick.Reason += "; cached"
		}
		return scoredPick
	}
	if scoredPick.Model != base.Model {
		reason = strings.ReplaceAll(reason, base.Model, scoredPick.Model)
	}
	scoredPick.Reason = reason + "; " + formatScoreSummary(ScoreBreakdown{
		PriorMean: scoredPick.PriorMean, PosteriorMean: scoredPick.PosteriorMean,
		ExploreBonus: scoredPick.ExploreBonus, HeadroomPenalty: scoredPick.HeadroomPenalty,
		RankScore: scoredPick.RankScore, DecayedRuns: scoredPick.DecayedRuns,
	})
	if scoredPick.FallbackReason == "" {
		scoredPick.FallbackReason = base.FallbackReason
	}
	return scoredPick
}

func evaluateAnthropicPools(pools []Pool, role, anthropicModel, geminiFallback string, cached bool) (model, reason, fb string) {
	pool, ok := findAnthropicPool(pools)
	if !ok {
		fb = fmt.Sprintf("role=%s fallback to Gemini (%s): no Anthropic/Claude pool in /usage", role, geminiFallback)
		return geminiFallback, fb, fb
	}
	if pool.Week < AnthropicJudgeFloorWeek || pool.Five < AnthropicJudgeFloorFive {
		fb = fmt.Sprintf("role=%s fallback to Gemini (%s): %s quota low (5h=%s, week=%s; floor %d%%/%d%%)",
			role, geminiFallback, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), AnthropicJudgeFloorFive, AnthropicJudgeFloorWeek)
		return geminiFallback, fb, fb
	}
	suffix := ""
	if cached {
		suffix = "; cached"
	}
	note := fmt.Sprintf("role=%s -> Anthropic (%s; %s 5h=%s, week=%s%s)",
		role, anthropicModel, pool.Name, formatPoolPct(pool.Five), formatPoolPct(pool.Week), suffix)
	return anthropicModel, note, ""
}
