package models

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// RoleEvidence holds empirical run counts and decayed totals for one role partition.
type RoleEvidence struct {
	Runs             int     `json:"runs,omitempty"`
	Pass             int     `json:"pass,omitempty"`
	DecayedRuns      float64 `json:"decayed_runs,omitempty"`
	DecayedSuccesses float64 `json:"decayed_successes,omitempty"`
}

// ModelEvidence holds empirical run counts and pass rates for one model ID.
type ModelEvidence struct {
	WorkRuns            int          `json:"work_runs"`
	WorkPass            int          `json:"work_pass"`
	WorkMeanSeconds     float64      `json:"work_mean_seconds"`
	MeanLatencySeconds  float64      `json:"mean_latency_seconds,omitempty"`
	EvalRuns            int          `json:"eval_runs"`
	EvalPass            int          `json:"eval_pass"`
	TrialRuns           int          `json:"trial_runs"`
	TrialPass           int          `json:"trial_pass"`
	JudgeRuns           int          `json:"judge_runs"`
	JudgePass           int          `json:"judge_pass"`
	RatingRuns          int          `json:"rating_runs"`
	RatingScoreSum      float64      `json:"rating_score_sum"`
	DecayedRuns         float64      `json:"decayed_runs"`
	DecayedSuccesses    float64      `json:"decayed_successes"`
	MeanTokenEfficiency float64      `json:"mean_token_efficiency,omitempty"`
	BuilderEvidence     RoleEvidence `json:"builder_evidence,omitzero"`
	JudgeEvidence       RoleEvidence `json:"judge_evidence,omitzero"`

	// WorkFromMetrics reports whether WorkRuns/WorkPass/WorkMeanSeconds came
	// from metrics.db work_waves (disjoint per raw model key) rather than
	// undecayed work/*/status.json snapshots. Never persisted to models.json.
	WorkFromMetrics bool `json:"-"`
}

// CatalogEntry describes one model tracked in .config/fyr/models.json.
type CatalogEntry struct {
	ID                  string        `json:"id"`
	DisplayName         string        `json:"display_name"`
	Family              string        `json:"family"`
	Subfamily           string        `json:"subfamily,omitempty"`
	Class               string        `json:"class,omitempty"`
	Tier                string        `json:"tier"`
	Effort              string        `json:"effort"`
	Mode                string        `json:"mode,omitempty"`
	Speed               string        `json:"speed,omitempty"`
	Summary             string        `json:"summary,omitempty"`
	BestFor             []string      `json:"best_for,omitempty"`
	AvoidFor            []string      `json:"avoid_for,omitempty"`
	InteractiveOnly     bool          `json:"interactive_only,omitempty"`
	RetiringOn          string        `json:"retiring_on,omitempty"`
	ChangelogNote       string        `json:"changelog_note,omitempty"`
	Status              string        `json:"status"`
	FirstSeen           string        `json:"first_seen"`
	LastSeen            string        `json:"last_seen"`
	ContextWindow       int64         `json:"context_window,omitempty"`
	MetadataSource      string        `json:"metadata_source,omitempty"`
	InputPricePer1M     *float64      `json:"input_price_per_1m,omitempty"`
	OutputPricePer1M    *float64      `json:"output_price_per_1m,omitempty"`
	TokensPerSec        float64       `json:"tokens_per_sec,omitempty"`
	LatencySeconds      float64       `json:"latency_seconds,omitempty"`
	MaxOutputTokens     int64         `json:"max_output_tokens,omitempty"`
	KnowledgeCutoff     string        `json:"knowledge_cutoff,omitempty"`
	ExternalPrior       *float64      `json:"external_prior,omitempty"`
	ExternalPriorSource string        `json:"external_prior_source,omitempty"`
	MetadataResolved    bool          `json:"metadata_resolved,omitempty"`
	Evidence            ModelEvidence `json:"evidence"`

	Score *ScoreBreakdown `json:"score,omitempty"`
}

// CatalogOptions passes optional preloaded overrides and Rank cache snapshots
// into catalog refresh and rebuild operations without performing network calls.
type CatalogOptions struct {
	Overrides *Overrides
	RankCache *RankCache
}

// RolePick records the selected active model and rationale for a role.
type RolePick struct {
	Role               string `json:"role"`
	Tier               string `json:"tier,omitempty"`
	Model              string `json:"model"`
	Family             string `json:"family,omitempty"`
	Subfamily          string `json:"subfamily,omitempty"`
	DiversityMode      string `json:"diversity_mode,omitempty"`
	DiversitySatisfied string `json:"diversity_satisfied,omitempty"`
	ShedTier           string `json:"shed_tier,omitempty"`
	Reason             string `json:"reason"`
	FallbackReason     string `json:"fallback_reason,omitempty"`

	PriorMean       float64 `json:"prior_mean"`
	PosteriorMean   float64 `json:"posterior_mean"`
	ExploreBonus    float64 `json:"explore_bonus"`
	EfficiencyBonus float64 `json:"efficiency_bonus,omitempty"`
	HeadroomPenalty float64 `json:"headroom_penalty"`
	RankScore       float64 `json:"rank_score"`
	DecayedRuns     float64 `json:"decayed_runs"`
}

// PickRequest holds per-invocation routing context and policy for PickFromEntriesWithPolicy.
type PickRequest struct {
	CallerFamily       string
	CallerModel        string
	ExcludeFamilies    []string
	ExcludeModels      []string
	ExcludeSubfamilies []string
	Policy             *Policy
}

// ErrAllPoolsExhausted is returned when every active model's quota pool is <= 0%.
var ErrAllPoolsExhausted = errors.New("all active model quota pools are exhausted (<= 0%)")

// Catalog is the persisted .config/fyr/models.json document.
type Catalog struct {
	UpdatedAt      string              `json:"updated_at"`
	QuotaUpdatedAt string              `json:"quota_updated_at,omitempty"`
	Entries        []CatalogEntry      `json:"entries"`
	Picks          map[string]RolePick `json:"picks"`
	Pools          []Pool              `json:"pools,omitempty"`
}

// StandardRoles lists the 10 canonical roles persisted in Catalog.Picks.
var StandardRoles = []string{
	"builder",
	"planner",
	"judge",
	"reviewer",
	"verifier",
	"security",
	"explorer",
	"documentation",
	"dreamer",
	"mechanical",
}

// RefreshCatalog runs `agy models`, merges previous status/dates and empirical
// evidence, enriches metadata from local overrides and cached Rank snapshots
// (strictly zero-network), and atomically writes <home>/.config/fyr/models.json.
// On command, empty-list, policy, or override error, any existing models.json is left untouched.
func RefreshCatalog(ctx context.Context, home, agyPath string, extra map[string]ModelEvidence) (Catalog, error) {
	return refreshCatalogAtWithOptions(ctx, home, agyPath, extra, time.Now().UTC(), CatalogOptions{})
}

// RefreshCatalogWithOptions behaves like RefreshCatalog using explicit opts
// overrides/rank cache (loading local files from home when nil, zero-network).
func RefreshCatalogWithOptions(ctx context.Context, home, agyPath string, extra map[string]ModelEvidence, opts CatalogOptions) (Catalog, error) {
	return refreshCatalogAtWithOptions(ctx, home, agyPath, extra, time.Now().UTC(), opts)
}

func refreshCatalogAt(ctx context.Context, home, agyPath string, extra map[string]ModelEvidence, now time.Time) (Catalog, error) {
	return refreshCatalogAtWithOptions(ctx, home, agyPath, extra, now, CatalogOptions{})
}

func refreshCatalogAtWithOptions(ctx context.Context, home, agyPath string, extra map[string]ModelEvidence, now time.Time, opts CatalogOptions) (Catalog, error) {
	if agyPath == "" {
		var err error
		agyPath, err = exec.LookPath("agy")
		if err != nil {
			return Catalog{}, errors.New("agy models: agy not found on PATH")
		}
	}
	resolvedOpts, err := resolveCatalogOptions(home, opts)
	if err != nil {
		return Catalog{}, err
	}
	raw, err := runAgyModelsForHome(ctx, home, agyPath)
	if err != nil {
		return Catalog{}, fmt.Errorf("agy models: %w", err)
	}
	parsed := ParseModelsOutput(raw)
	if len(parsed) == 0 {
		return Catalog{}, errors.New("agy models listed no model")
	}
	var prevPtr *Catalog
	var prevPicks map[string]RolePick
	if prev, ok, err := LoadCatalog(home); err == nil && ok {
		prevPtr = &prev
		prevPicks = prev.Picks
	}
	ev := AggregateWorkEvidence(home, extra)
	cat := buildCatalogWithOptions(now, parsed, prevPtr, ev, resolvedOpts)
	if home != "" {
		pol, ok, perr := LoadPolicy(home)
		if perr != nil {
			return Catalog{}, perr
		}
		if ok {
			cat.Picks = computeStandardPicksWithPolicy(cat.Entries, prevPicks, cat.Pools, &pol)
		}
		if err := SaveCatalog(home, cat); err != nil {
			return Catalog{}, err
		}
	}
	return cat, nil
}

// EnrichCatalogPools runs `agy -p "/usage"` best-effort (never failing the
// caller), updates QuotaUpdatedAt and Pools on cat, and saves cat when changed.
func EnrichCatalogPools(ctx context.Context, home, agyPath string, cat Catalog) Catalog {
	updated, _ := EnrichCatalogPoolsWithStatus(ctx, home, agyPath, cat)
	return updated
}

// PoolOptions configures live `/usage` enrichment and clock seams.
type PoolOptions struct {
	UsageProbe func(context.Context, string) (string, error)
	Now        func() time.Time
}

// EnrichCatalogPoolsWithStatus behaves like EnrichCatalogPools and also reports
// whether the live `/usage` probe succeeded.
func EnrichCatalogPoolsWithStatus(ctx context.Context, home, agyPath string, cat Catalog) (Catalog, bool) {
	return EnrichCatalogPoolsWithOptions(ctx, home, agyPath, cat, PoolOptions{})
}

// EnrichCatalogPoolsWithOptions runs live `/usage` enrichment using opts seams
// without mutating package globals. Fails closed without updating picks or
// saving models.json when models-policy.json under home is invalid.
func EnrichCatalogPoolsWithOptions(ctx context.Context, home, agyPath string, cat Catalog, opts PoolOptions) (Catalog, bool) {
	var polPtr *Policy
	if strings.TrimSpace(home) != "" {
		pol, ok, err := LoadPolicy(home)
		if err != nil {
			return cat, false
		}
		if ok {
			polPtr = &pol
		}
	}
	if probeCatalogPoolsBestEffort(ctx, home, agyPath, modelsNow(opts.Now), opts.UsageProbe, &cat) {
		populateEntryScores(cat.Entries, cat.Pools)
		cat.Picks = computeStandardPicksWithPolicy(cat.Entries, cat.Picks, cat.Pools, polPtr)
		if home != "" {
			_ = SaveCatalog(home, cat)
		}
		return cat, true
	}
	return cat, false
}

func probeCatalogPoolsBestEffort(ctx context.Context, home, agyPath string, now time.Time, probe func(context.Context, string) (string, error), cat *Catalog) bool {
	if cat == nil || strings.TrimSpace(agyPath) == "" {
		return false
	}
	uText, err := probeUsageForHomeWith(ctx, home, agyPath, probe)
	if err != nil {
		return false
	}
	pools, err := ParseUsage(uText)
	if err != nil || len(pools) == 0 {
		return false
	}
	cat.QuotaUpdatedAt = now.UTC().Format(time.RFC3339)
	cat.Pools = pools
	return true
}

// BuildCatalog merges freshly parsed entries with optional previous state and evidence.
func BuildCatalog(now time.Time, parsed []CatalogEntry, prev *Catalog, evidence map[string]ModelEvidence) Catalog {
	return buildCatalogWithOptions(now, parsed, prev, evidence, CatalogOptions{})
}

func buildCatalogWithOptions(now time.Time, parsed []CatalogEntry, prev *Catalog, evidence map[string]ModelEvidence, opts CatalogOptions) Catalog {
	today := now.UTC().Format("2006-01-02")
	entries := mergeCatalogEntries(today, parsed, prev, evidence)
	EnrichCatalogMetadata(entries, opts.Overrides, opts.RankCache)
	var prevPicks map[string]RolePick
	var quotaUpdatedAt string
	var prevPools []Pool
	if prev != nil {
		prevPicks = prev.Picks
		quotaUpdatedAt = prev.QuotaUpdatedAt
		prevPools = append([]Pool(nil), prev.Pools...)
	}
	populateEntryScores(entries, prevPools)
	picks := computeStandardPicks(entries, prevPicks, prevPools)
	return Catalog{
		UpdatedAt:      now.UTC().Format(time.RFC3339),
		QuotaUpdatedAt: quotaUpdatedAt,
		Entries:        entries,
		Picks:          picks,
		Pools:          prevPools,
	}
}

// RebuildCatalogWithEvidence refreshes evidence, scores, and picks on cat.
func RebuildCatalogWithEvidence(now time.Time, cat Catalog, evidence map[string]ModelEvidence) Catalog {
	return RebuildCatalogWithEvidenceAndPolicy(now, cat, evidence, nil)
}

// RebuildCatalogWithEvidenceAndPolicy refreshes evidence, scores, and picks on
// cat using pol (or DefaultPolicy when pol is nil).
func RebuildCatalogWithEvidenceAndPolicy(now time.Time, cat Catalog, evidence map[string]ModelEvidence, pol *Policy) Catalog {
	entries := append([]CatalogEntry(nil), cat.Entries...)
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	applyCatalogEvidence(entries, evidence)
	populateEntryScores(entries, cat.Pools)
	cat.Entries = entries
	cat.Picks = computeStandardPicksWithPolicy(entries, cat.Picks, cat.Pools, pol)
	cat.UpdatedAt = now.UTC().Format(time.RFC3339)
	return cat
}

// RebuildCatalogWithOptions re-enriches metadata using opts (failing closed on
// invalid overrides), refreshes evidence, scores, and picks using pol, with zero network calls.
func RebuildCatalogWithOptions(now time.Time, cat Catalog, evidence map[string]ModelEvidence, pol *Policy, opts CatalogOptions) (Catalog, error) {
	resolved, err := resolveCatalogOptions("", opts)
	if err != nil {
		return Catalog{}, err
	}
	entries := append([]CatalogEntry(nil), cat.Entries...)
	EnrichCatalogMetadata(entries, resolved.Overrides, resolved.RankCache)
	applyCatalogEvidence(entries, evidence)
	populateEntryScores(entries, cat.Pools)
	cat.Entries = entries
	cat.Picks = computeStandardPicksWithPolicy(entries, cat.Picks, cat.Pools, pol)
	cat.UpdatedAt = now.UTC().Format(time.RFC3339)
	return cat, nil
}

func computeStandardPicks(entries []CatalogEntry, prevPicks map[string]RolePick, pools []Pool) map[string]RolePick {
	return computeStandardPicksWithPolicy(entries, prevPicks, pools, nil)
}

func computeStandardPicksWithPolicy(entries []CatalogEntry, prevPicks map[string]RolePick, pools []Pool, pol *Policy) map[string]RolePick {
	picks := make(map[string]RolePick, len(StandardRoles))
	req := PickRequest{Policy: pol}
	for _, role := range StandardRoles {
		if p, err := PickFromEntriesWithPolicy(entries, prevPicks, pools, role, "", req); err == nil {
			picks[role] = p
		}
	}
	return picks
}

func mergeCatalogEntries(today string, parsed []CatalogEntry, prev *Catalog, evidence map[string]ModelEvidence) []CatalogEntry {
	prevByID := map[string]CatalogEntry{}
	hasPrev := prev != nil && len(prev.Entries) > 0
	if hasPrev {
		for _, e := range prev.Entries {
			prevByID[e.ID] = e
		}
	}
	seen := map[string]bool{}
	entries := make([]CatalogEntry, 0, len(parsed)+len(prevByID))
	for _, e := range parsed {
		seen[e.ID] = true
		preserveCatalogHistory(&e, prevByID, hasPrev, today)
		ApplyModelProfile(&e)
		entries = append(entries, e)
	}
	if hasPrev {
		for _, old := range prev.Entries {
			if seen[old.ID] {
				continue
			}
			ApplyModelProfile(&old)
			old.Status = "gone"
			entries = append(entries, old)
		}
	}
	applyCatalogEvidence(entries, evidence)
	return entries
}

func preserveCatalogHistory(e *CatalogEntry, prevByID map[string]CatalogEntry, hasPrev bool, today string) {
	if old, ok := prevByID[e.ID]; ok {
		e.Status = "active"
		e.FirstSeen = nonEmpty(old.FirstSeen, today)
		e.ChangelogNote = nonEmpty(e.ChangelogNote, old.ChangelogNote)
		e.RetiringOn = nonEmpty(e.RetiringOn, old.RetiringOn)
		if e.ContextWindow <= 0 && ParseContextWindowHint(e.DisplayName) == 0 && old.ContextWindow > 0 {
			e.ContextWindow = old.ContextWindow
		}
	} else if hasPrev {
		e.Status = "new"
		e.FirstSeen = today
	} else {
		e.Status = "active"
		e.FirstSeen = today
	}
	e.LastSeen = today
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// IsCrossFamilyRole reports whether role requires cross-family dispatch.
func IsCrossFamilyRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "judge", "reviewer", "verifier", "security":
		return true
	default:
		return false
	}
}

// NormalizeCallerFamily normalizes an optional caller family hint.
func NormalizeCallerFamily(fam string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(fam)) {
	case "":
		return "", nil
	case "gemini", "google":
		return "gemini", nil
	case "anthropic", "claude":
		return "anthropic", nil
	case "other", "openai", "gpt":
		return "other", nil
	default:
		return "", fmt.Errorf("unknown caller family %q (want gemini, anthropic or other)", fam)
	}
}

// NormalizeRole validates and canonicalizes a routing role name.
// Empty and "worker" map to "builder"; "dream" maps to "dreamer".
func NormalizeRole(role string) (string, error) {
	normRole := strings.ToLower(strings.TrimSpace(role))
	if normRole == "" || normRole == "worker" {
		normRole = "builder"
	}
	if normRole == "dream" {
		normRole = "dreamer"
	}
	switch normRole {
	case "builder", "planner", "judge", "reviewer", "verifier", "security",
		"explorer", "documentation", "dreamer", "mechanical":
		return normRole, nil
	default:
		return "", fmt.Errorf("unknown role %q (want builder, planner, judge, reviewer, verifier, security, explorer, documentation, dreamer or mechanical)", role)
	}
}

// NormalizeRoleTier is a transitional forwarding shim around NormalizeRole for
// callers that still accept a deprecated tier argument.
func NormalizeRoleTier(role, tier string) (normRole, normTier string, err error) {
	normRole, err = NormalizeRole(role)
	if err != nil {
		return "", "", err
	}
	rawTier := strings.ToLower(strings.Trim(strings.TrimSpace(tier), "[]"))
	switch rawTier {
	case "":
		if normRole == "mechanical" || normRole == "explorer" || normRole == "documentation" {
			normTier = "flash"
		} else {
			normTier = "pro"
		}
	case "pro", "opus":
		normTier = "pro"
	case "flash", "sonnet":
		normTier = "flash"
	case "light", "lite", "haiku":
		normTier = "light"
	default:
		return "", "", fmt.Errorf("unknown tier %q (want pro, flash or light)", tier)
	}
	return normRole, normTier, nil
}

// PickFromCatalog selects the highest-ranked active model in cat for role+tier.
func PickFromCatalog(cat Catalog, role, tier string) (RolePick, error) {
	return PickFromEntriesWithPools(cat.Entries, cat.Picks, cat.Pools, role, tier)
}

// PickFromCatalogForHome selects the highest-ranked active model in cat for
// role+tier while loading <home>/.config/fyr/models-policy.json fail-closed.
func PickFromCatalogForHome(home string, cat Catalog, role, tier string) (RolePick, error) {
	var polPtr *Policy
	if strings.TrimSpace(home) != "" {
		pol, _, err := LoadPolicy(home)
		if err != nil {
			return RolePick{}, err
		}
		polPtr = &pol
	}
	return PickFromEntriesWithPolicy(cat.Entries, cat.Picks, cat.Pools, role, tier, PickRequest{Policy: polPtr})
}

// PickFromEntries chooses the highest-ranked active model in entries for role+tier.
func PickFromEntries(entries []CatalogEntry, prevPicks map[string]RolePick, role, tier string) (RolePick, error) {
	return PickFromEntriesWithPools(entries, prevPicks, nil, role, tier)
}

// PickFromEntriesWithPools chooses the highest-ranked active model in entries for role+tier.
func PickFromEntriesWithPools(entries []CatalogEntry, prevPicks map[string]RolePick, pools []Pool, role, tier string) (RolePick, error) {
	return PickFromEntriesWithPoolsAndCaller(entries, prevPicks, pools, role, tier, "")
}

// PickFromEntriesWithPoolsAndCaller selects the highest-ranked active model for
// role+tier considering quota pools and an optional caller family for cross-family roles.
func PickFromEntriesWithPoolsAndCaller(entries []CatalogEntry, prevPicks map[string]RolePick, pools []Pool, role, tier, callerFamily string) (RolePick, error) {
	return PickFromEntriesWithPolicy(entries, prevPicks, pools, role, tier, PickRequest{CallerFamily: callerFamily})
}

// PickFromEntriesWithPolicy selects the highest-ranked active model for role
// honoring disabled_families, disabled_models, allowed_models, ExcludeFamilies,
// failover_policy, diversity_mode, role_preferences, and quota_shedding.
// The tier argument is ignored as a transitional no-op.
func PickFromEntriesWithPolicy(entries []CatalogEntry, prevPicks map[string]RolePick, pools []Pool, role, _ string, req PickRequest) (RolePick, error) {
	normRole, err := NormalizeRole(role)
	if err != nil {
		return RolePick{}, err
	}
	pol, callerFam, callerSub, disabledSet, excl, err := resolvePickPolicyInputs(req)
	if err != nil {
		return RolePick{}, err
	}
	active, eligible, goneIDs := partitionActiveEntries(entries)
	if len(active) == 0 {
		return RolePick{}, errors.New("no active models in catalog")
	}
	if len(eligible) == 0 {
		eligible = active
	}
	candidates, warnFB, err := selectPolicyAllowedEntries(eligible, pools, pol, disabledSet, excl)
	if err != nil {
		return RolePick{}, err
	}
	peers := computePeerSubfamilyStats(eligible)
	prevModel := prevPicks[normRole].Model
	ctx := policyPickCtx{
		role: normRole, prevModel: prevModel,
		callerFam: callerFam, callerSub: callerSub,
		pol: pol, pools: pools, goneIDs: goneIDs, peers: peers, warnFB: warnFB,
	}
	return pickPolicyCandidate(candidates, ctx), nil
}

func partitionActiveEntries(entries []CatalogEntry) (active, eligible []CatalogEntry, goneIDs map[string]bool) {
	active = make([]CatalogEntry, 0, len(entries))
	eligible = make([]CatalogEntry, 0, len(entries))
	goneIDs = map[string]bool{}
	for _, e := range entries {
		ApplyModelProfile(&e)
		if e.Status == "gone" {
			goneIDs[e.ID] = true
			continue
		}
		active = append(active, e)
		if isAutoPickEligible(e) {
			eligible = append(eligible, e)
		}
	}
	return active, eligible, goneIDs
}
