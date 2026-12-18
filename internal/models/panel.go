package models

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DefaultJudgePanelSeats is the default number of independent judge sandboxes in a panel.
const DefaultJudgePanelSeats = 3

// ErrInsufficientPanelModels is returned under failover_policy=strict when
// fewer than the requested distinct healthy models exist for a judge panel.
var ErrInsufficientPanelModels = errors.New("insufficient distinct healthy models for judge panel")

// PanelSeatPick records the model selected for one seat (1..N) of a panel.
type PanelSeatPick struct {
	Seat int      `json:"seat"`
	Pick RolePick `json:"pick"`
}

// PanelPickResult is the deterministic multi-seat selection for a role.
type PanelPickResult struct {
	Role           string          `json:"role"`
	Tier           string          `json:"tier,omitempty"`
	Seats          []PanelSeatPick `json:"seats"`
	FallbackReason string          `json:"fallback_reason,omitempty"`
}

type panelPickState struct {
	ctx          policyPickCtx
	effCallerFam string
	seats        int
	primary      []CatalogEntry
	belowFloor   []CatalogEntry
	warnDisabled []CatalogEntry
	allHealthy   []CatalogEntry
	usedModels   map[string]bool
	usedSubfams  map[string]bool
	usedFamilies map[string]bool
}

// PickPanelFromEntriesWithPolicy deterministically selects seats diverse healthy
// models for role honoring models-policy.json, failover_policy, quota shedding,
// Anthropic 30%/20% floors, and caller_model diversity.
// The tier argument is ignored as a transitional no-op.
func PickPanelFromEntriesWithPolicy(entries []CatalogEntry, pools []Pool, role, _ string, req PickRequest, seats int) (PanelPickResult, error) {
	if seats < 1 {
		return PanelPickResult{}, fmt.Errorf("invalid panel seat count %d (want >= 1)", seats)
	}
	normRole, err := NormalizeRole(role)
	if err != nil {
		return PanelPickResult{}, err
	}
	pol, callerFam, callerSub, disabledSet, excl, err := resolvePickPolicyInputs(req)
	if err != nil {
		return PanelPickResult{}, err
	}
	active, eligible, goneIDs := partitionActiveEntries(entries)
	if len(active) == 0 {
		return PanelPickResult{}, errors.New("no active models in catalog")
	}
	if len(eligible) == 0 {
		eligible = active
	}
	allowed, warnFB, err := selectPolicyAllowedEntries(eligible, pools, pol, disabledSet, excl)
	if err != nil {
		return PanelPickResult{}, err
	}
	ctx := policyPickCtx{
		role: normRole, callerFam: callerFam, callerSub: callerSub,
		pol: pol, pools: pools, goneIDs: goneIDs, peers: computePeerSubfamilyStats(eligible), warnFB: warnFB,
	}
	st := newPanelPickState(ctx, eligible, allowed, disabledSet, excl, seats)
	return runPanelPickLoop(st, allowed)
}

func newPanelPickState(ctx policyPickCtx, eligible, allowed []CatalogEntry, disabledSet map[string]bool, excl pickExclusions, seats int) *panelPickState {
	enabledHealthy := healthyEntries(allowed, ctx.pools)
	primary := filterEntries(enabledHealthy, func(e CatalogEntry) bool {
		return !policyEntryBelowFailoverFloor(e, ctx.pools)
	})
	belowFloor := filterEntries(enabledHealthy, func(e CatalogEntry) bool {
		return policyEntryBelowFailoverFloor(e, ctx.pools)
	})
	var warnDisabled []CatalogEntry
	if ctx.pol.FailoverPolicy == "warn" && ctx.warnFB == "" && len(disabledSet) > 0 {
		warnPol := ctx.pol
		warnPol.DisabledFamilies = nil
		dis := filterEntries(eligible, func(e CatalogEntry) bool {
			return disabledSet[policyEntryFamily(e)] && !excl.excludes(e) && warnPol.EvaluateModel(e.ID, ModeHeadless).Allowed
		})
		warnDisabled = healthyEntries(dis, ctx.pools)
	}
	effCaller := ctx.callerFam
	if effCaller == "" && IsCrossFamilyRole(ctx.role) {
		effCaller = "gemini"
	}
	return &panelPickState{
		ctx:          ctx,
		effCallerFam: effCaller,
		seats:        seats,
		primary:      primary,
		belowFloor:   belowFloor,
		warnDisabled: warnDisabled,
		allHealthy:   append(slices.Clone(enabledHealthy), warnDisabled...),
		usedModels:   make(map[string]bool, seats),
		usedSubfams:  make(map[string]bool, seats),
		usedFamilies: make(map[string]bool, seats),
	}
}

func runPanelPickLoop(st *panelPickState, allowed []CatalogEntry) (PanelPickResult, error) {
	picked := make([]PanelSeatPick, 0, st.seats)
	seat1 := pickPolicyCandidate(allowed, st.ctx)
	st.markUsed(seat1)
	picked = append(picked, PanelSeatPick{Seat: 1, Pick: seat1})
	fb := seat1.FallbackReason
	for seat := 2; seat <= st.seats; seat++ {
		next, err := pickNextPanelSeat(st, seat)
		if err != nil {
			return PanelPickResult{}, err
		}
		st.markUsed(next)
		picked = append(picked, PanelSeatPick{Seat: seat, Pick: next})
		fb = joinUniqueFallback(fb, next.FallbackReason)
	}
	return PanelPickResult{
		Role:           st.ctx.role,
		Tier:           seat1.Tier,
		Seats:          picked,
		FallbackReason: fb,
	}, nil
}

func (st *panelPickState) markUsed(p RolePick) {
	if id := strings.ToLower(strings.TrimSpace(p.Model)); id != "" {
		st.usedModels[id] = true
	}
	fam := strings.ToLower(strings.TrimSpace(p.Family))
	if fam != "" {
		st.usedFamilies[fam] = true
	}
	if sub := strings.ToLower(strings.TrimSpace(p.Subfamily)); sub != "" {
		st.usedSubfams[fam+":"+sub] = true
	}
}

func (st *panelPickState) subfamilyUsed(e CatalogEntry) bool {
	sub := strings.ToLower(strings.TrimSpace(e.Subfamily))
	if sub == "" {
		return false
	}
	return st.usedSubfams[policyEntryFamily(e)+":"+sub]
}

func pickNextPanelSeat(st *panelPickState, seat int) (RolePick, error) {
	if p, ok := tryPickPanelFromPool(st, st.primary, seat, true, ""); ok {
		return p, nil
	}
	if p, ok := tryPickPanelFromPool(st, st.primary, seat, false, ""); ok {
		return p, nil
	}
	belowNote := fmt.Sprintf("seat %d fell back to below-floor quota model", seat)
	if p, ok := tryPickPanelFromPool(st, st.belowFloor, seat, true, belowNote); ok {
		return p, nil
	}
	if p, ok := tryPickPanelFromPool(st, st.belowFloor, seat, false, belowNote); ok {
		return p, nil
	}
	if st.ctx.pol.FailoverPolicy == "warn" && len(st.warnDisabled) > 0 {
		warnNote := fmt.Sprintf("failover_policy=warn: enabled families have fewer than %d distinct healthy models; falling back to disabled family", st.seats)
		if p, ok := tryPickPanelFromPool(st, st.warnDisabled, seat, true, warnNote); ok {
			return p, nil
		}
		if p, ok := tryPickPanelFromPool(st, st.warnDisabled, seat, false, warnNote); ok {
			return p, nil
		}
	}
	if st.ctx.pol.FailoverPolicy == "strict" {
		return RolePick{}, fmt.Errorf("%w: need %d distinct healthy models, found %d (failover_policy=strict)", ErrInsufficientPanelModels, st.seats, len(st.usedModels))
	}
	return pickWarnReuseSeat(st, seat), nil
}

func pickWarnReuseSeat(st *panelPickState, seat int) RolePick {
	reusePool := st.allHealthy
	if len(st.primary) > 0 {
		reusePool = st.primary
	}
	chosen := pickPolicyCandidate(reusePool, st.ctx)
	fb := fmt.Sprintf("failover_policy=warn: only %d distinct healthy model(s) available for %d seats; reusing %s for seat %d",
		len(st.usedModels), st.seats, chosen.Model, seat)
	chosen.FallbackReason = joinUniqueFallback(chosen.FallbackReason, fb)
	return chosen
}

func tryPickPanelFromPool(st *panelPickState, pool []CatalogEntry, seat int, distinctSub bool, extraFB string) (RolePick, bool) {
	avail := filterEntries(pool, func(e CatalogEntry) bool {
		if st.usedModels[strings.ToLower(strings.TrimSpace(e.ID))] {
			return false
		}
		return !distinctSub || !st.subfamilyUsed(e)
	})
	if len(avail) == 0 {
		return RolePick{}, false
	}
	bucket := narrowPanelDiversityBucket(avail, st.usedFamilies, st.effCallerFam, st.ctx.callerSub)
	chosen, sc, shed, pfb := pickFromBucketWithPolicy(bucket, st.ctx, true)
	fb := buildPanelSeatFallback(seat, st.seats, distinctSub, chosen, extraFB, pfb)
	reason := fmt.Sprintf("role=%s seat=%d -> %s (%s; %s)", st.ctx.role, seat, policyFamilyLabel(chosen), chosen.ID, formatScoreSummary(sc))
	divSat := policyObservedDiversity(chosen, st.effCallerFam, st.ctx.callerSub)
	return finalizePolicyPick(chosen, sc, reason, fb, shed, divSat, st.ctx), true
}

func narrowPanelDiversityBucket(inTier []CatalogEntry, usedFamilies map[string]bool, effCallerFam, callerSub string) []CatalogEntry {
	bucket := inTier
	if callerSub != "" {
		if nonCallerSub := filterEntries(bucket, func(e CatalogEntry) bool {
			return !isCallerSubfamilyEntry(e, effCallerFam, callerSub)
		}); len(nonCallerSub) > 0 {
			bucket = nonCallerSub
		}
	}
	if unusedNonCaller := filterEntries(bucket, func(e CatalogEntry) bool {
		f := policyEntryFamily(e)
		return !usedFamilies[f] && (effCallerFam == "" || f != effCallerFam)
	}); len(unusedNonCaller) > 0 {
		return unusedNonCaller
	}
	if unusedFam := filterEntries(bucket, func(e CatalogEntry) bool {
		return !usedFamilies[policyEntryFamily(e)]
	}); len(unusedFam) > 0 {
		return unusedFam
	}
	if effCallerFam != "" {
		if nonCallerFam := filterEntries(bucket, func(e CatalogEntry) bool {
			return policyEntryFamily(e) != effCallerFam
		}); len(nonCallerFam) > 0 {
			return nonCallerFam
		}
	}
	return bucket
}

func isCallerSubfamilyEntry(e CatalogEntry, callerFam, callerSub string) bool {
	if callerSub == "" || e.Subfamily == "" || !strings.EqualFold(e.Subfamily, callerSub) {
		return false
	}
	return callerFam == "" || policyEntryFamily(e) == callerFam
}

func buildPanelSeatFallback(seat, seats int, distinctSub bool, chosen CatalogEntry, extraFB, pfb string) string {
	var fb string
	if !distinctSub {
		subNote := fmt.Sprintf("seat %d reused subfamily %s: fewer than %d distinct subfamilies available",
			seat, nonEmpty(chosen.Subfamily, chosen.Family), seats)
		fb = joinUniqueFallback(fb, subNote)
	}
	fb = joinUniqueFallback(fb, extraFB)
	return joinUniqueFallback(fb, pfb)
}

func healthyEntries(entries []CatalogEntry, pools []Pool) []CatalogEntry {
	if len(pools) == 0 {
		return entries
	}
	return filterEntries(entries, func(e CatalogEntry) bool {
		p, ok := FindPoolForModel(pools, e.Family, e.ID)
		if !ok {
			return true
		}
		pct, has := PoolHeadroomPct(p)
		return !has || pct > 0
	})
}

func joinUniqueFallback(existing, addition string) string {
	addition = strings.TrimSpace(addition)
	if addition == "" {
		return existing
	}
	if existing == "" {
		return addition
	}
	parts := strings.Split(existing, "; ")
	for _, seg := range strings.Split(addition, "; ") {
		seg = strings.TrimSpace(seg)
		if seg == "" || slices.Contains(parts, seg) {
			continue
		}
		parts = append(parts, seg)
	}
	return strings.Join(parts, "; ")
}

// ResolveRolePanelWithOptions resolves seats diverse models dynamically from
// listed agy models and live/cached /usage pools, or validates explicitModels
// when supplied by the operator.
func ResolveRolePanelWithOptions(ctx context.Context, opts ResolveRoleOptions, seats int, explicitModels []string) (PanelPickResult, error) {
	if seats < 1 {
		return PanelPickResult{}, fmt.Errorf("invalid panel seat count %d (want >= 1)", seats)
	}
	normRole, err := NormalizeRole(opts.Role)
	if err != nil {
		return PanelPickResult{}, err
	}
	pol, err := loadPanelPolicy(opts.Home)
	if err != nil {
		return PanelPickResult{}, err
	}
	if len(explicitModels) > 0 {
		return buildExplicitPanelResult(opts.Home, pol, normRole, seats, explicitModels)
	}
	if strings.TrimSpace(opts.ExplicitModel) != "" {
		return PanelPickResult{}, errors.New("resolve role panel: use explicitModels instead of ExplicitModel")
	}
	if strings.TrimSpace(opts.AgyPath) == "" {
		return PanelPickResult{}, errors.New("resolve role panel: agy path required")
	}
	ids, err := listModelsForHomeWith(ctx, opts.Home, opts.AgyPath, opts.ListModels)
	if err != nil {
		return PanelPickResult{}, fmt.Errorf("agy models: %w", err)
	}
	if len(ids) == 0 {
		return PanelPickResult{}, errors.New("agy models listed no model")
	}
	entries := BuildListedCatalogEntries(opts.Home, ids)
	activePools, usageNote := resolvePanelPools(ctx, opts)
	res, err := PickPanelFromEntriesWithPolicy(entries, activePools, normRole, "", PickRequest{
		CallerFamily: opts.CallerFamily,
		CallerModel:  opts.CallerModel,
		Policy:       &pol,
	}, seats)
	if err != nil {
		return PanelPickResult{}, err
	}
	res.FallbackReason = joinUniqueFallback(res.FallbackReason, usageNote)
	return res, nil
}

// buildExplicitPanelResult validates an operator-supplied --judge-models list
// as an explicit, silent override: seats must be distinct and pass policy
// checks (ADR-002), while family diversity against CallerModel is intentionally
// not enforced and no FallbackReason warning is emitted on same-family overrides.
func buildExplicitPanelResult(home string, pol Policy, normRole string, seats int, explicitModels []string) (PanelPickResult, error) {
	if len(explicitModels) != seats {
		return PanelPickResult{}, fmt.Errorf("explicit panel models count %d does not match seats %d", len(explicitModels), seats)
	}
	var cat *Catalog
	if strings.TrimSpace(home) != "" {
		loaded, ok, catErr := LoadCatalog(home)
		if catErr != nil {
			return PanelPickResult{}, fmt.Errorf("load catalog: %w", catErr)
		}
		if ok {
			cat = &loaded
		}
	}
	seen := make(map[string]bool, seats)
	seatPicks := make([]PanelSeatPick, 0, seats)
	for i, raw := range explicitModels {
		pick, err := validateExplicitPanelSeat(cat, pol, normRole, i+1, raw, seen)
		if err != nil {
			return PanelPickResult{}, err
		}
		seatPicks = append(seatPicks, PanelSeatPick{Seat: i + 1, Pick: pick})
	}
	var tier string
	if len(seatPicks) > 0 {
		tier = seatPicks[0].Pick.Tier
	}
	return PanelPickResult{Role: normRole, Tier: tier, Seats: seatPicks}, nil
}

func validateExplicitPanelSeat(cat *Catalog, pol Policy, normRole string, seat int, raw string, seen map[string]bool) (RolePick, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return RolePick{}, fmt.Errorf("explicit panel model for seat %d is empty", seat)
	}
	resolved, err := evaluateExplicitHeadlessModel(cat, pol, id)
	if err != nil {
		return RolePick{}, fmt.Errorf("explicit panel model %q for seat %d: %w", id, seat, err)
	}
	if !ModelIDRe.MatchString(resolved) {
		return RolePick{}, fmt.Errorf("invalid explicit panel model %q for seat %d", id, seat)
	}
	key := strings.ToLower(resolved)
	if seen[key] {
		return RolePick{}, fmt.Errorf("explicit panel models must be distinct: duplicate %q", resolved)
	}
	seen[key] = true
	fam, tier, _ := ClassifyModel(resolved, "")
	sub := inferModelSubfamily(resolved, fam, false)
	return RolePick{
		Role:      normRole,
		Tier:      tier,
		Model:     resolved,
		Family:    fam,
		Subfamily: sub,
		Reason:    "explicit model " + resolved,
	}, nil
}

func loadPanelPolicy(home string) (Policy, error) {
	if strings.TrimSpace(home) == "" {
		return DefaultPolicy(), nil
	}
	pol, _, err := LoadPolicy(home)
	return pol, err
}

func resolvePanelPools(ctx context.Context, opts ResolveRoleOptions) ([]Pool, string) {
	now := modelsNow(opts.Now)
	if strings.TrimSpace(opts.Home) != "" {
		if cat, ok, err := LoadCatalog(opts.Home); err == nil && ok {
			ttl := AdaptivePoolQuotaTTL(cat.Pools)
			if HasFreshPoolQuotas(cat, now, ttl) {
				return cat.Pools, ""
			}
		}
	}
	uText, err := probeUsageForHomeWith(ctx, opts.Home, opts.AgyPath, opts.UsageProbe)
	if err != nil {
		return nil, fmt.Sprintf("/usage probe unavailable (%s); proceeding without live quota pools", shortQuote(err.Error()))
	}
	livePools, err := ParseUsage(uText)
	if err != nil {
		return nil, fmt.Sprintf("/usage parse error (%s); proceeding without live quota pools", shortQuote(err.Error()))
	}
	if opts.PersistPools && len(livePools) > 0 && strings.TrimSpace(opts.Home) != "" {
		persistCatalogPoolsAt(opts.Home, livePools, now)
	}
	return livePools, ""
}
