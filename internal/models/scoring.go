package models

import (
	"math"
	"strings"
)

const (
	PriorStrength             = 4.0
	UCBExploreCoeff           = 0.04
	UCBExploreCap             = 0.06
	MaxEfficiencyBonus        = 0.08
	FamilyFailoverHeadroomPct = 5
	nonXHighRankPenalty       = 0.20
)

type peerTierKey struct {
	family string
	tier   string
}

type peerTierStat struct {
	sumN      float64
	sumS      float64
	effSumW   float64
	effWeight float64
}

type ScoreBreakdown struct {
	PriorMean         float64 `json:"prior_mean"`
	PosteriorMean     float64 `json:"posterior_mean"`
	ExploreBonus      float64 `json:"explore_bonus"`
	EfficiencyBonus   float64 `json:"efficiency_bonus,omitempty"`
	HeadroomPenalty   float64 `json:"headroom_penalty"`
	RoleEffortPenalty float64 `json:"role_effort_penalty,omitempty"`
	RankScore         float64 `json:"rank_score"`
	DecayedRuns       float64 `json:"decayed_runs"`
	DecayedSuccesses  float64 `json:"decayed_successes"`
	HeadroomPct       int     `json:"headroom_pct,omitempty"`
}

// ScoreCandidate computes the hierarchical Empirical-Bayes + conservative UCB +
// Pareto efficiency - convex headroom rank score for entry.
func ScoreCandidate(entry CatalogEntry, role, tier string, totalRoleSamples float64, pools []Pool) ScoreBreakdown {
	return scoreCandidateWithPeers(entry, role, tier, totalRoleSamples, pools, nil)
}

func scoreCandidateWithPeers(entry CatalogEntry, role, tier string, totalRoleSamples float64, pools []Pool, peers map[peerTierKey]peerTierStat) ScoreBreakdown {
	ApplyModelProfile(&entry)
	nr, nt, err := NormalizeRoleTier(role, tier)
	if err != nil {
		nr, nt = nonEmpty(strings.ToLower(strings.TrimSpace(role)), "builder"), nonEmpty(strings.ToLower(strings.TrimSpace(tier)), "pro")
	}
	prior := RoleBaselineForTier(nr, nt, entry.Tier, entry.Effort)
	nGlobal, sGlobal := EffectiveEvidence(entry.Evidence)
	effBonus := EfficiencyBonus(entry.Evidence)
	if len(peers) > 0 {
		prior, effBonus = applyPeerHyperPrior(nr, nt, entry, nGlobal, prior, effBonus, peers)
	}
	globalPost := (sGlobal + PriorStrength*prior) / (nGlobal + PriorStrength)
	post, nEff, succEff := rolePosterior(entry.Evidence, nr, globalPost, nGlobal, sGlobal)
	explore := ExploreBonus(totalRoleSamples, nEff)
	pen, pct := HeadroomPenalty(entry, pools)
	effortPen := 0.0
	if preferNonXHighRole(nr) && modelsIsHeavyEffort(entry.Effort) {
		effortPen = nonXHighRankPenalty
	}
	rank := post + explore + effBonus - pen - effortPen
	out := ScoreBreakdown{
		PriorMean: roundScore(prior), PosteriorMean: roundScore(post),
		ExploreBonus: roundScore(explore), EfficiencyBonus: roundScore(effBonus),
		HeadroomPenalty: roundScore(pen), RoleEffortPenalty: roundScore(effortPen),
		RankScore:   roundScore(rank),
		DecayedRuns: roundScore(nEff), DecayedSuccesses: roundScore(succEff),
	}
	if pct >= 0 {
		out.HeadroomPct = pct
	}
	return out
}

func computePeerTierStats(entries []CatalogEntry) map[peerTierKey]peerTierStat {
	stats := map[peerTierKey]peerTierStat{}
	for _, e := range entries {
		ApplyModelProfile(&e)
		if !isAutoPickEligible(e) {
			continue
		}
		n, s := EffectiveEvidence(e.Evidence)
		if n <= 0 {
			continue
		}
		key := peerTierKey{family: policyEntryFamily(e), tier: strings.ToLower(strings.TrimSpace(e.Tier))}
		st := stats[key]
		st.sumN += n
		st.sumS += s
		if eb := EfficiencyBonus(e.Evidence); eb > 0 {
			st.effSumW += eb * n
			st.effWeight += n
		}
		stats[key] = st
	}
	return stats
}

func applyPeerHyperPrior(nr, nt string, entry CatalogEntry, nGlobal, fallbackPrior, effBonus float64, peers map[peerTierKey]peerTierStat) (float64, float64) {
	key := peerTierKey{family: policyEntryFamily(entry), tier: strings.ToLower(strings.TrimSpace(entry.Tier))}
	st, ok := peers[key]
	if !ok || st.sumN <= 0 {
		return fallbackPrior, effBonus
	}
	tierBase := modelsTierBasePrior(entry.Tier)
	peerMean := st.sumS / st.sumN
	base := min(max(peerMean-0.05, tierBase), 0.85)
	base += roleTierMismatchPenalty(nr, nt, entry.Tier)
	base += roleEffortAdjustment(nr, entry.Effort)
	prior := min(max(base, 0.05), 0.95)
	if effBonus == 0 && st.effWeight > 0 {
		decay := PriorStrength / (nGlobal + PriorStrength)
		effBonus = min(MaxEfficiencyBonus, 0.5*(st.effSumW/st.effWeight)*decay)
	}
	return prior, effBonus
}

func modelsTierBasePrior(candTier string) float64 {
	switch strings.ToLower(strings.TrimSpace(candTier)) {
	case "flash":
		return 0.55
	case "light":
		return 0.45
	default:
		return 0.65
	}
}

func modelsIsHeavyEffort(effort string) bool {
	eff := strings.ToLower(strings.TrimSpace(effort))
	return eff == "xhigh" || eff == "max"
}

func rolePosterior(ev ModelEvidence, normRole string, globalPost, nGlobal, sGlobal float64) (post, nEff, succEff float64) {
	re := ev.BuilderEvidence
	if IsCrossFamilyRole(normRole) {
		re = ev.JudgeEvidence
	}
	nRole, sRole := effectiveRoleEvidence(re)
	if nRole <= 0 {
		return globalPost, nGlobal, sGlobal
	}
	return (sRole + PriorStrength*globalPost) / (nRole + PriorStrength), nRole, sRole
}

func effectiveRoleEvidence(re RoleEvidence) (float64, float64) {
	if re.DecayedRuns > 0 {
		return re.DecayedRuns, min(max(re.DecayedSuccesses, 0), re.DecayedRuns)
	}
	if re.Runs > 0 {
		okCount := min(max(re.Pass, 0), re.Runs)
		return float64(re.Runs), float64(okCount)
	}
	return 0, 0
}

func RoleBaselineForTier(role, wantTier, candTier, effort string) float64 {
	ct := strings.ToLower(strings.TrimSpace(candTier))
	base := map[string]float64{"pro": 0.65, "flash": 0.55, "light": 0.45}[ct]
	if base == 0 {
		base = 0.65
	}
	base += roleTierMismatchPenalty(role, wantTier, candTier)
	base += roleEffortAdjustment(role, effort)
	return min(max(base, 0.05), 0.95)
}

func roleTierMismatchPenalty(role, wantTier, candTier string) float64 {
	ct, wt := strings.ToLower(strings.TrimSpace(candTier)), strings.ToLower(strings.TrimSpace(wantTier))
	if wt == "light" {
		switch ct {
		case "flash":
			return -0.12
		case "pro", "":
			return -0.25
		}
		return 0
	}
	if (strings.EqualFold(strings.TrimSpace(role), "mechanical") || wt == "flash") && (ct == "pro" || ct == "") {
		return -0.22
	}
	return 0
}

func preferNonXHighRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "verifier", "mechanical":
		return true
	default:
		return false
	}
}

func roleEffortAdjustment(role, effort string) float64 {
	eff := strings.ToLower(strings.TrimSpace(effort))
	if preferNonXHighRole(role) {
		return map[string]float64{"high": 0.02, "medium": 0.01, "low": -0.01, "xhigh": -0.04, "max": -0.04}[eff]
	}
	return map[string]float64{"xhigh": 0.01, "max": 0.01, "high": 0.01, "low": -0.01}[eff]
}

func EffectiveEvidence(ev ModelEvidence) (float64, float64) {
	if ev.DecayedRuns > 0 {
		return ev.DecayedRuns, min(max(ev.DecayedSuccesses, 0), ev.DecayedRuns)
	}
	wRuns, eRuns := max(ev.WorkRuns, 0), max(max(ev.EvalRuns, ev.TrialRuns), 0)
	wPass, ePass := min(max(ev.WorkPass, 0), wRuns), min(max(max(ev.EvalPass, ev.TrialPass), 0), eRuns)
	jRuns, rRuns := max(ev.JudgeRuns, 0), max(ev.RatingRuns, 0)
	n := float64(wRuns + eRuns + jRuns + rRuns)
	s := float64(wPass+ePass+min(max(ev.JudgePass, 0), jRuns)) + min(max(ev.RatingScoreSum, 0), float64(rRuns))
	return n, min(max(s, 0), n)
}

func TotalRoleSamples(candidates []CatalogEntry) float64 {
	total := 0.0
	for _, c := range candidates {
		n, _ := EffectiveEvidence(c.Evidence)
		total += n
	}
	return total
}

func ExploreBonus(totalRoleSamples, decayedN float64) float64 {
	n := max(decayedN, 0)
	raw := UCBExploreCoeff * math.Sqrt(math.Log(max(totalRoleSamples, 0)+math.E)/(n+1.0))
	if n < 5 {
		raw *= math.Sqrt((n + 0.5) / (n + 3.5))
	}
	return min(UCBExploreCap, raw)
}

// EfficiencyBonus returns a bounded Pareto efficiency bonus (<= MaxEfficiencyBonus)
// derived from MeanTokenEfficiency (1..5 scale) and latency seconds.
func EfficiencyBonus(ev ModelEvidence) float64 {
	tokBonus := 0.0
	if ev.MeanTokenEfficiency > 0 {
		q := min(max((ev.MeanTokenEfficiency-1.0)/4.0, 0), 1)
		tokBonus = 0.05 * q
	}
	latSec := ev.WorkMeanSeconds
	if latSec <= 0 {
		latSec = ev.MeanLatencySeconds
	}
	latBonus := 0.0
	if latSec > 0 {
		latBonus = 0.03 / (1.0 + latSec/60.0)
	}
	return min(MaxEfficiencyBonus, tokBonus+latBonus)
}

func HeadroomPenalty(entry CatalogEntry, pools []Pool) (float64, int) {
	if p, ok := FindPoolForModel(pools, entry.Family, entry.ID); ok {
		if pct, has := PoolHeadroomPct(p); has {
			return HeadroomPenaltyForPct(pct), pct
		}
	}
	return 0.0, DisabledWindow
}

func PoolHeadroomPct(p Pool) (int, bool) {
	if p.Five >= 0 && p.Week >= 0 {
		return min(p.Five, p.Week), true
	}
	if p.Five >= 0 {
		return p.Five, true
	}
	if p.Week >= 0 {
		return p.Week, true
	}
	return DisabledWindow, false
}

// HeadroomPenaltyForPct returns the smooth convex quota penalty ((50-pct)/50)^2
// for pct < 50 (1.0 at pct <= 0, 0.0 at pct >= 50 or DisabledWindow).
func HeadroomPenaltyForPct(pct int) float64 {
	if pct == DisabledWindow || pct >= 50 {
		return 0.0
	}
	if pct <= 0 {
		return 1.0
	}
	x := float64(50-pct) / 50.0
	return x * x
}

func FindPoolForModel(pools []Pool, family, modelID string) (Pool, bool) {
	fam := strings.ToLower(strings.TrimSpace(family))
	if fam == "" {
		fam, _, _ = ClassifyModel(modelID, "")
	}
	wantGem := isGeminiFamily(fam, modelID)
	wantAnth := isAnthropicFamily(fam) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelID)), "claude")
	for _, p := range pools {
		low := strings.ToLower(p.Name)
		if (wantGem && (strings.Contains(low, "gemini") || strings.Contains(low, "google"))) ||
			(wantAnth && (strings.Contains(low, "claude") || strings.Contains(low, "anthropic"))) ||
			(!wantGem && !wantAnth && (strings.Contains(low, "gpt") || strings.Contains(low, "openai"))) {
			return p, true
		}
	}
	return Pool{}, false
}

func roundScore(v float64) float64 { return math.Round(v*10000) / 10000 }
