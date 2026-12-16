package models

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// SuggestActionUpgrade recommends swapping to a materially higher-pass challenger.
	SuggestActionUpgrade = "UPGRADE"
	// SuggestActionDownshift recommends swapping to a faster/cheaper near-parity challenger.
	SuggestActionDownshift = "DOWNSHIFT"
	// SuggestActionReplace recommends replacing a gone or retiring role assignment.
	SuggestActionReplace = "REPLACE"
	// SuggestActionProbeNew recommends benchmarking an active unprobed newcomer.
	SuggestActionProbeNew = "PROBE_NEW"
	// SuggestActionKeep confirms the current assignment holds or evidence is below threshold.
	SuggestActionKeep = "KEEP"

	// SuggestMinSamples is the matched sample floor required before UPGRADE/DOWNSHIFT.
	SuggestMinSamples = 5
	// SuggestUpgradeMinDelta is the minimum pass-rate gain (+5 pp) for UPGRADE.
	SuggestUpgradeMinDelta = 0.05
	// SuggestDownshiftMaxPassDrop is the maximum pass-rate drop (2 pp) for DOWNSHIFT.
	SuggestDownshiftMaxPassDrop = 0.02
	// SuggestDownshiftMinSaving is the minimum latency or token reduction (20%) for DOWNSHIFT.
	SuggestDownshiftMinSaving = 0.20
	// SuggestProbeMaxDecayedRuns selects active newcomers needing calibration (< 1.0).
	SuggestProbeMaxDecayedRuns = 1.0
)

var suggestCanonicalRoles = []string{
	"builder", "planner", "reviewer", "security", "judge",
	"verifier", "explorer", "documentation", "dreamer", "mechanical",
}

// EvalStratifiedRow holds Tier 1 matched `fyr eval` aggregates for one (label, model).
type EvalStratifiedRow struct {
	Label         string  `json:"label"`
	Kind          string  `json:"kind,omitempty"`
	Model         string  `json:"model"`
	Runs          int     `json:"runs"`
	Pass          int     `json:"pass"`
	PassRate      float64 `json:"pass_rate"`
	WilsonLow     float64 `json:"wilson_low"`
	WilsonHigh    float64 `json:"wilson_high"`
	MedianSeconds float64 `json:"median_seconds,omitempty"`
	MedianTokens  float64 `json:"median_tokens,omitempty"`
}

// RoleTelemetryRow holds Tier 2 role-scoped production telemetry for one (role, model).
type RoleTelemetryRow struct {
	Role            string  `json:"role"`
	Model           string  `json:"model"`
	Sessions        int     `json:"sessions"`
	OutcomeRuns     int     `json:"outcome_runs"`
	OutcomePass     int     `json:"outcome_pass"`
	PassRate        float64 `json:"pass_rate"`
	WilsonLow       float64 `json:"wilson_low"`
	WilsonHigh      float64 `json:"wilson_high"`
	RatingRuns      int     `json:"rating_runs,omitempty"`
	MeanOutcome     float64 `json:"mean_outcome,omitempty"`
	MeanTokenEff    float64 `json:"mean_token_eff,omitempty"`
	MedianSeconds   float64 `json:"median_seconds,omitempty"`
	MedianTokens    float64 `json:"median_tokens,omitempty"`
	WorkerOrchRuns  int     `json:"worker_orch_runs,omitempty"`
	WorkerOrchPass  int     `json:"worker_orch_pass,omitempty"`
	WorkerJudgeRuns int     `json:"worker_judge_runs,omitempty"`
	WorkerJudgePass int     `json:"worker_judge_pass,omitempty"`
}

// JudgeTelemetryRow holds Tier 2 judge-role reliability metrics strictly
// separated from worker pass/fail outcomes (a FAIL verdict is a catch, not an error).
type JudgeTelemetryRow struct {
	Model         string  `json:"model"`
	Runs          int     `json:"runs"`
	Completed     int     `json:"completed"`
	PassVerdicts  int     `json:"pass_verdicts"`
	FailVerdicts  int     `json:"fail_verdicts"`
	ErrorVerdicts int     `json:"error_verdicts"`
	FallbackCount int     `json:"fallback_count,omitempty"`
	MedianSeconds float64 `json:"median_seconds,omitempty"`
}

// PolicyEvidence carries read-only stratified Tier 1 & Tier 2 evidence from metrics.db.
type PolicyEvidence struct {
	Since     string              `json:"since,omitempty"`
	Until     string              `json:"until,omitempty"`
	HasStore  bool                `json:"has_store"`
	EvalRows  []EvalStratifiedRow `json:"eval_rows,omitempty"`
	RoleRows  []RoleTelemetryRow  `json:"role_rows,omitempty"`
	JudgeRows []JudgeTelemetryRow `json:"judge_rows,omitempty"`
}

// SuggestOptions configures read-only policy suggestion generation.
type SuggestOptions struct {
	Role            string
	Since           string
	IncludeDisabled bool
	CallerModel     string
}

// SuggestMetricSnapshot summarizes one model's matched comparison statistics.
type SuggestMetricSnapshot struct {
	Model         string  `json:"model"`
	Runs          int     `json:"runs"`
	PassRate      float64 `json:"pass_rate"`
	WilsonLow     float64 `json:"wilson_low,omitempty"`
	WilsonHigh    float64 `json:"wilson_high,omitempty"`
	MedianSeconds float64 `json:"median_seconds,omitempty"`
	MedianTokens  float64 `json:"median_tokens,omitempty"`
}

// PolicySuggestion is one read-only advisory recommendation for a role.
type PolicySuggestion struct {
	Role                 string                 `json:"role"`
	Tier                 string                 `json:"tier,omitempty"`
	Action               string                 `json:"action"`
	EvidenceTier         string                 `json:"evidence_tier"`
	CurrentModel         string                 `json:"current_model,omitempty"`
	RecommendedModel     string                 `json:"recommended_model,omitempty"`
	RecommendedSubfamily string                 `json:"recommended_subfamily,omitempty"`
	RecommendedEffort    string                 `json:"recommended_effort,omitempty"`
	MatchedLabels        []string               `json:"matched_labels,omitempty"`
	MatchedSamples       int                    `json:"matched_samples,omitempty"`
	PassDeltaPP          float64                `json:"pass_delta_pp,omitempty"`
	LatencyReductionPct  float64                `json:"latency_reduction_pct,omitempty"`
	TokenReductionPct    float64                `json:"token_reduction_pct,omitempty"`
	CINonOverlapping     bool                   `json:"ci_non_overlapping,omitempty"`
	CurrentStats         *SuggestMetricSnapshot `json:"current_stats,omitempty"`
	ChallengerStats      *SuggestMetricSnapshot `json:"challenger_stats,omitempty"`
	Reason               string                 `json:"reason"`
	Command              string                 `json:"command,omitempty"`
}

// PolicySuggestReport is the complete read-only output of `fyr models policy suggest`.
type PolicySuggestReport struct {
	GeneratedAt     string             `json:"generated_at,omitempty"`
	Since           string             `json:"since,omitempty"`
	RoleFilter      string             `json:"role_filter,omitempty"`
	IncludeDisabled bool               `json:"include_disabled,omitempty"`
	ReadOnly        bool               `json:"read_only"`
	HasCatalog      bool               `json:"has_catalog"`
	HasMetricsStore bool               `json:"has_metrics_store"`
	ActionableCount int                `json:"actionable_count"`
	Suggestions     []PolicySuggestion `json:"suggestions"`
	Notes           []string           `json:"notes,omitempty"`
}

type suggestEvidenceIndex struct {
	evalByLabel map[string]map[string]EvalStratifiedRow
	roleByKey   map[string]RoleTelemetryRow
	judgeByID   map[string]JudgeTelemetryRow
}

type suggestComparison struct {
	challenger   CatalogEntry
	action       string
	evidenceTier string
	labels       []string
	matchedN     int
	passDelta    float64
	latCut       float64
	tokCut       float64
	ciNonOverlap bool
	curSnap      SuggestMetricSnapshot
	chalSnap     SuggestMetricSnapshot
}

type suggestEvalContext struct {
	cat             Catalog
	pol             Policy
	disabledSet     map[string]bool
	entriesByID     map[string]CatalogEntry
	allowedIDs      map[string]bool
	callerModel     string
	callerFam       string
	callerSub       string
	includeDisabled bool
	idx             suggestEvidenceIndex
}

// ParseSuggestSinceDate validates a YYYY-MM-DD date string for `--since`.
func ParseSuggestSinceDate(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("--since cannot be empty (want YYYY-MM-DD)")
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --since %q (want YYYY-MM-DD)", raw)
	}
	return t.UTC(), nil
}

// SuggestPolicy computes strictly read-only, deterministic routing policy
// suggestions from catalog, policy, and stratified metrics evidence.
func SuggestPolicy(cat Catalog, pol Policy, ev PolicyEvidence, opts SuggestOptions) (PolicySuggestReport, error) {
	normPol, err := ValidateAndNormalizePolicy(pol)
	if err != nil {
		return PolicySuggestReport{}, err
	}
	roles, roleFilter, err := suggestResolveRoles(opts.Role)
	if err != nil {
		return PolicySuggestReport{}, err
	}
	rep := PolicySuggestReport{
		Since: nonEmpty(strings.TrimSpace(opts.Since), ev.Since), RoleFilter: roleFilter,
		IncludeDisabled: opts.IncludeDisabled, ReadOnly: true,
		HasCatalog: len(cat.Entries) > 0, HasMetricsStore: ev.HasStore,
		Suggestions: make([]PolicySuggestion, 0, len(roles)),
	}
	if len(cat.Entries) == 0 {
		suggestAppendMissingCatalog(&rep, roles)
		return rep, nil
	}
	if !ev.HasStore {
		rep.Notes = append(rep.Notes, "metrics.db not found; only catalog lifecycle and newcomer checks ran")
	}
	sctx := buildSuggestEvalContext(cat, normPol, ev, opts)
	for _, role := range roles {
		sg := suggestForRole(sctx, role)
		if sg.Action != SuggestActionKeep {
			rep.ActionableCount++
		}
		rep.Suggestions = append(rep.Suggestions, sg)
	}
	return rep, nil
}

func suggestResolveRoles(filter string) ([]string, string, error) {
	if strings.TrimSpace(filter) == "" {
		return append([]string(nil), suggestCanonicalRoles...), "", nil
	}
	norm, err := NormalizePolicyRole(filter)
	if err != nil {
		return nil, "", err
	}
	return []string{norm}, norm, nil
}

func suggestAppendMissingCatalog(rep *PolicySuggestReport, roles []string) {
	rep.Notes = append(rep.Notes, "models.json not found; run 'fyr models --refresh' to populate catalog")
	for _, role := range roles {
		rep.Suggestions = append(rep.Suggestions, PolicySuggestion{
			Role: role, Action: SuggestActionKeep, EvidenceTier: "tier3_lifecycle",
			Reason: "no catalog loaded; run 'fyr models --refresh' first",
		})
	}
}

func buildSuggestEvalContext(cat Catalog, pol Policy, ev PolicyEvidence, opts SuggestOptions) suggestEvalContext {
	evalPol := pol
	if opts.IncludeDisabled {
		evalPol.DisabledFamilies = nil
	}
	entries := make([]CatalogEntry, len(cat.Entries))
	byID := make(map[string]CatalogEntry, len(cat.Entries))
	allowedIDs := make(map[string]bool, len(cat.Entries))
	for i, e := range cat.Entries {
		ApplyModelProfile(&e)
		entries[i] = e
		byID[e.ID] = e
		if evalPol.EvaluateModel(e.ID, ModeHeadless).Allowed {
			allowedIDs[e.ID] = true
		}
	}
	cat.Entries = entries
	disabled := make(map[string]bool, len(pol.DisabledFamilies))
	for _, f := range pol.DisabledFamilies {
		disabled[f] = true
	}
	cm, callerFam, callerSub := suggestResolveCaller(cat, pol, opts.CallerModel)
	return suggestEvalContext{
		cat: cat, pol: pol, disabledSet: disabled, entriesByID: byID, allowedIDs: allowedIDs,
		callerModel: cm, callerFam: callerFam, callerSub: callerSub,
		includeDisabled: opts.IncludeDisabled,
		idx:             buildSuggestEvidenceIndex(ev),
	}
}

func suggestResolveCaller(cat Catalog, pol Policy, rawCaller string) (cm, callerFam, callerSub string) {
	cm = strings.TrimSpace(rawCaller)
	if cm != "" {
		cm = ResolveCatalogModelID(cat, cm)
		callerFam, _, _ = ClassifyModel(cm, "")
		callerSub = inferModelSubfamily(cm, callerFam, IsInteractiveOnlyID(cm))
		return cm, callerFam, callerSub
	}
	if pol.DiversityMode == "cross_subfamily" {
		if bp, err := PickFromEntriesWithPolicy(cat.Entries, cat.Picks, cat.Pools, "builder", "", PickRequest{Policy: &pol}); err == nil && bp.Model != "" {
			return bp.Model, bp.Family, bp.Subfamily
		}
	}
	return "", "", ""
}

func buildSuggestEvidenceIndex(ev PolicyEvidence) suggestEvidenceIndex {
	idx := suggestEvidenceIndex{
		evalByLabel: map[string]map[string]EvalStratifiedRow{},
		roleByKey:   map[string]RoleTelemetryRow{},
		judgeByID:   map[string]JudgeTelemetryRow{},
	}
	for _, r := range ev.EvalRows {
		if strings.EqualFold(strings.TrimSpace(r.Kind), "bench") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Label)), "bench=") {
			continue
		}
		if idx.evalByLabel[r.Label] == nil {
			idx.evalByLabel[r.Label] = map[string]EvalStratifiedRow{}
		}
		if prev, exists := idx.evalByLabel[r.Label][r.Model]; exists {
			idx.evalByLabel[r.Label][r.Model] = suggestMergeEvalRows(prev, r)
		} else {
			idx.evalByLabel[r.Label][r.Model] = r
		}
	}
	for _, r := range ev.RoleRows {
		idx.roleByKey[strings.ToLower(strings.TrimSpace(r.Role))+"\x00"+r.Model] = r
	}
	for _, r := range ev.JudgeRows {
		idx.judgeByID[r.Model] = r
	}
	return idx
}

func suggestForRole(sctx suggestEvalContext, role string) PolicySuggestion {
	if repSg, ok := suggestCheckReplace(sctx, role); ok {
		return repSg
	}
	curPick, err := PickFromEntriesWithPolicy(sctx.cat.Entries, sctx.cat.Picks, sctx.cat.Pools, role, "", PickRequest{
		CallerModel: sctx.callerModel, Policy: &sctx.pol,
	})
	if err != nil {
		return suggestNoActivePick(sctx, role, err)
	}
	if repSg, ok := suggestCheckPickedLifecycle(sctx, role, curPick.Model); ok {
		return repSg
	}
	challengers := suggestEligibleChallengers(sctx, role, curPick.Model)
	if best, ok := suggestPickBestComparison(sctx, role, curPick.Model, challengers); ok {
		return suggestFromComparison(sctx, role, "", curPick.Model, best)
	}
	if newcomer, ok := suggestFindProbeNewcomer(challengers); ok {
		return suggestBuildProbeNew(sctx, role, "", curPick.Model, newcomer)
	}
	return PolicySuggestion{
		Role: role, Action: SuggestActionKeep, EvidenceTier: "none",
		CurrentModel: curPick.Model,
		Reason:       suggestKeepReason(sctx, role, curPick.Model),
	}
}

func suggestCheckReplace(sctx suggestEvalContext, role string) (PolicySuggestion, bool) {
	flaggedID, why := suggestLifecycleIssue(sctx, role)
	if why == "" {
		return PolicySuggestion{}, false
	}
	return suggestBuildReplace(sctx, role, flaggedID, why), true
}

func suggestLifecycleIssue(sctx suggestEvalContext, role string) (string, string) {
	if pref, ok := sctx.pol.RolePreferences[role]; ok {
		return suggestPrefLifecycleIssue(sctx, role, pref)
	}
	prev := sctx.cat.Picks[role].Model
	if prev == "" {
		if _, tier, err := NormalizeRoleTier(role, ""); err == nil {
			prev = sctx.cat.Picks[role+":"+tier].Model
		}
	}
	if prev != "" {
		if e, ok := sctx.entriesByID[prev]; ok {
			if e.Status == "gone" {
				return e.ID, fmt.Sprintf("current pick %s is gone from agy models", e.ID)
			}
			if strings.TrimSpace(e.RetiringOn) != "" {
				return e.ID, fmt.Sprintf("current pick %s is retiring on %s", e.ID, e.RetiringOn)
			}
		}
	}
	return "", ""
}

func suggestCheckPickedLifecycle(sctx suggestEvalContext, role, pickedID string) (PolicySuggestion, bool) {
	e, ok := sctx.entriesByID[pickedID]
	if !ok || (e.Status != "gone" && strings.TrimSpace(e.RetiringOn) == "") {
		return PolicySuggestion{}, false
	}
	why := fmt.Sprintf("active pick %s is retiring on %s", e.ID, e.RetiringOn)
	if e.Status == "gone" {
		why = fmt.Sprintf("active pick %s is gone from agy models", e.ID)
	}
	return suggestBuildReplace(sctx, role, e.ID, why), true
}

func suggestBuildReplace(sctx suggestEvalContext, role, flaggedID, why string) PolicySuggestion {
	repl, ok := suggestPickReplacement(sctx, role, flaggedID)
	if !ok {
		return PolicySuggestion{
			Role: role, Action: SuggestActionReplace, EvidenceTier: "tier3_lifecycle",
			CurrentModel: flaggedID,
			Reason:       why + "; no eligible active replacement in catalog",
			Command:      suggestReplaceFallbackCmd(sctx.pol, role),
		}
	}
	return PolicySuggestion{
		Role: role, Action: SuggestActionReplace, EvidenceTier: "tier3_lifecycle",
		CurrentModel: flaggedID, RecommendedModel: repl.ID,
		RecommendedSubfamily: repl.Subfamily, RecommendedEffort: entryEffort(repl),
		Reason:  fmt.Sprintf("%s; replace with active %s", why, repl.ID),
		Command: suggestPolicySetCommand(sctx.pol, role, repl),
	}
}

func suggestMergeEvalRows(a, b EvalStratifiedRow) EvalStratifiedRow {
	totRuns, totPass := a.Runs+b.Runs, a.Pass+b.Pass
	if totRuns <= 0 {
		return a
	}
	rate := roundScore(float64(totPass) / float64(totRuns))
	lo, hi := suggestWilson95(totRuns, rate)
	sec := a.MedianSeconds
	if a.MedianSeconds > 0 && b.MedianSeconds > 0 {
		sec = roundScore((a.MedianSeconds*float64(a.Runs) + b.MedianSeconds*float64(b.Runs)) / float64(totRuns))
	} else if b.MedianSeconds > 0 {
		sec = b.MedianSeconds
	}
	tok := a.MedianTokens
	if a.MedianTokens > 0 && b.MedianTokens > 0 {
		tok = roundScore((a.MedianTokens*float64(a.Runs) + b.MedianTokens*float64(b.Runs)) / float64(totRuns))
	} else if b.MedianTokens > 0 {
		tok = b.MedianTokens
	}
	return EvalStratifiedRow{
		Label: a.Label, Kind: nonEmpty(a.Kind, b.Kind), Model: a.Model,
		Runs: totRuns, Pass: totPass, PassRate: rate, WilsonLow: lo, WilsonHigh: hi,
		MedianSeconds: sec, MedianTokens: tok,
	}
}

func suggestPrefLifecycleIssue(sctx suggestEvalContext, role string, pref RolePreference) (string, string) {
	var flagged *CatalogEntry
	for i := range sctx.cat.Entries {
		e := sctx.cat.Entries[i]
		if !suggestEntryMatchesPref(e, pref) {
			continue
		}
		retiring := strings.TrimSpace(e.RetiringOn) != ""
		if e.Status != "gone" && !retiring && sctx.pol.EvaluateModel(e.ID, ModeHeadless).Allowed {
			return "", ""
		}
		if flagged == nil && (e.Status == "gone" || retiring) {
			cp := e
			flagged = &cp
		}
	}
	return suggestFormatPrefLifecycleIssue(role, pref, flagged)
}

func suggestFormatPrefLifecycleIssue(role string, pref RolePreference, flagged *CatalogEntry) (string, string) {
	if flagged != nil {
		if flagged.Status == "gone" {
			return flagged.ID, fmt.Sprintf("configured %s model %s is gone from agy models", role, flagged.ID)
		}
		return flagged.ID, fmt.Sprintf("configured %s model %s is retiring on %s", role, flagged.ID, flagged.RetiringOn)
	}
	if pref.Model != "" {
		return pref.Model, fmt.Sprintf("configured %s model %q is absent from catalog", role, pref.Model)
	}
	if len(pref.FallbackModels) > 0 && pref.Subfamily == "" && pref.Effort == "" {
		return pref.FallbackModels[0], fmt.Sprintf("configured %s fallback_models (%s) are absent from catalog", role, strings.Join(pref.FallbackModels, ", "))
	}
	if pref.Subfamily != "" {
		return pref.Subfamily, fmt.Sprintf("configured %s subfamily %q is absent from catalog", role, pref.Subfamily)
	}
	return "", ""
}

func suggestEntryMatchesPref(e CatalogEntry, pref RolePreference) bool {
	if e.InteractiveOnly || e.Mode == "orchestrator" {
		return false
	}
	if pref.Model != "" {
		return strings.EqualFold(e.ID, pref.Model)
	}
	if len(pref.FallbackModels) > 0 && pref.Subfamily == "" && pref.Effort == "" {
		for _, fb := range pref.FallbackModels {
			if strings.EqualFold(e.ID, fb) {
				return true
			}
		}
		return false
	}
	if pref.Subfamily != "" && !strings.EqualFold(e.Subfamily, pref.Subfamily) {
		return false
	}
	return pref.Effort == "" || strings.EqualFold(entryEffort(e), pref.Effort)
}

func suggestPickReplacement(sctx suggestEvalContext, role, excludeID string) (CatalogEntry, bool) {
	polCopy := policyClone(sctx.pol)
	delete(polCopy.RolePreferences, role)
	if sctx.includeDisabled {
		polCopy.DisabledFamilies = nil
	}
	filtered := filterEntries(sctx.cat.Entries, func(e CatalogEntry) bool {
		return e.ID != excludeID && isAutoPickEligible(e) && sctx.allowedIDs[e.ID]
	})
	if len(filtered) == 0 {
		return CatalogEntry{}, false
	}
	pick, err := PickFromEntriesWithPolicy(filtered, nil, sctx.cat.Pools, role, "", PickRequest{
		CallerModel: sctx.callerModel, Policy: &polCopy,
	})
	if err != nil {
		return CatalogEntry{}, false
	}
	e, ok := sctx.entriesByID[pick.Model]
	return e, ok
}

func suggestNoActivePick(sctx suggestEvalContext, role string, pickErr error) PolicySuggestion {
	sg := PolicySuggestion{
		Role: role, Action: SuggestActionKeep, EvidenceTier: "tier3_lifecycle",
		Reason: fmt.Sprintf("no active eligible model (%v)", pickErr),
	}
	if sctx.includeDisabled && len(sctx.pol.DisabledFamilies) > 0 {
		if repl, ok := suggestPickReplacement(sctx, role, ""); ok {
			sg.Action = SuggestActionReplace
			sg.RecommendedModel = repl.ID
			sg.RecommendedSubfamily = repl.Subfamily
			sg.RecommendedEffort = entryEffort(repl)
			sg.Reason = fmt.Sprintf("all enabled pools blocked (%v); re-enable %s for %s", pickErr, policyEntryFamily(repl), repl.ID)
			sg.Command = suggestPolicySetCommand(sctx.pol, role, repl)
		}
	}
	return sg
}

func suggestEligibleChallengers(sctx suggestEvalContext, role, currentID string) []CatalogEntry {
	hasEnabledOppFam := suggestHasEnabledOppositeFamily(sctx)
	var out []CatalogEntry
	for _, e := range sctx.cat.Entries {
		if e.ID == currentID || !isAutoPickEligible(e) || !sctx.allowedIDs[e.ID] {
			continue
		}
		if !suggestRespectsDiversity(sctx, role, e, hasEnabledOppFam) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func suggestHasEnabledOppositeFamily(sctx suggestEvalContext) bool {
	wantOpp := "anthropic"
	if sctx.callerFam == "anthropic" {
		wantOpp = "gemini"
	}
	for _, e := range sctx.cat.Entries {
		if isAutoPickEligible(e) && sctx.allowedIDs[e.ID] && policyEntryFamily(e) == wantOpp {
			return true
		}
	}
	return false
}

func suggestRespectsDiversity(sctx suggestEvalContext, role string, cand CatalogEntry, hasOppFam bool) bool {
	if !IsCrossFamilyRole(role) || sctx.pol.DiversityMode == "none" {
		return true
	}
	candFam := policyEntryFamily(cand)
	if sctx.pol.DiversityMode == "cross_family" {
		callerFam := nonEmpty(sctx.callerFam, "gemini")
		if hasOppFam && candFam == callerFam {
			return false
		}
		return true
	}
	if sctx.pol.DiversityMode == "cross_subfamily" && sctx.callerSub != "" {
		if (sctx.callerFam == "" || candFam == sctx.callerFam) && strings.EqualFold(cand.Subfamily, sctx.callerSub) {
			return false
		}
	}
	return true
}

func suggestFindProbeNewcomer(challengers []CatalogEntry) (CatalogEntry, bool) {
	for _, e := range challengers {
		n, _ := EffectiveEvidence(e.Evidence)
		if n < SuggestProbeMaxDecayedRuns {
			return e, true
		}
	}
	return CatalogEntry{}, false
}
