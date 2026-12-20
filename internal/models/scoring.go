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
	defaultBasePrior          = 0.65
	nonXHighRankPenalty       = 0.20
)

type peerSubfamilyKey struct {
	family    string
	subfamily string
}

type peerSubfamilyStat struct {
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
// The tier argument is ignored as a transitional no-op.
func ScoreCandidate(entry CatalogEntry, role, tier string, totalRoleSamples float64, pools []Pool) ScoreBreakdown {
	return scoreCandidateWithPeers(entry, role, tier, totalRoleSamples, pools, nil)
}

func scoreCandidateWithPeers(entry CatalogEntry, role, _ string, totalRoleSamples float64, pools []Pool, peers map[peerSubfamilyKey]peerSubfamilyStat) ScoreBreakdown {
	ApplyModelProfile(&entry)
	nr, err := NormalizeRole(role)
	if err != nil {
		nr = nonEmpty(strings.ToLower(strings.TrimSpace(role)), "builder")
	}
	nGlobal, sGlobal := EffectiveEvidence(entry.Evidence)
	effBonus := EfficiencyBonus(entry.Evidence)
	prior, effBonus := resolveCandidatePrior(nr, entry, nGlobal, effBonus, peers)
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

func computePeerSubfamilyStats(entries []CatalogEntry) map[peerSubfamilyKey]peerSubfamilyStat {
	stats := map[peerSubfamilyKey]peerSubfamilyStat{}
	for _, e := range entries {
		ApplyModelProfile(&e)
		if !isAutoPickEligible(e) {
			continue
		}
		n, s := EffectiveEvidence(e.Evidence)
		if n <= 0 {
			continue
		}
		key := peerSubfamilyKey{
			family:    policyEntryFamily(e),
			subfamily: strings.ToLower(strings.TrimSpace(e.Subfamily)),
		}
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

func resolveCandidatePrior(nr string, entry CatalogEntry, nGlobal, effBonus float64, peers map[peerSubfamilyKey]peerSubfamilyStat) (float64, float64) {
	hasExt := entry.ExternalPrior != nil && isFinite(*entry.ExternalPrior)
	if hasExt && entry.ExternalPriorSource == "override" {
		return clampPrior(*entry.ExternalPrior + roleEffortAdjustment(nr, entry.Effort)), effBonus
	}
	if hasExt {
		prior := clampPrior(*entry.ExternalPrior + roleEffortAdjustment(nr, entry.Effort))
		if len(peers) > 0 {
			prior, effBonus = applyPeerHyperPrior(nr, entry, nGlobal, prior, effBonus, peers, PriorStrength)
		}
		return prior, effBonus
	}
	prior := RoleBaseline(nr, entry.Effort)
	if len(peers) > 0 {
		prior, effBonus = applyPeerHyperPrior(nr, entry, nGlobal, prior, effBonus, peers, 0)
	}
	return prior, effBonus
}

func clampPrior(v float64) float64 {
	return min(max(v, 0.05), 0.95)
}

func applyPeerHyperPrior(nr string, entry CatalogEntry, nGlobal, fallbackPrior, effBonus float64, peers map[peerSubfamilyKey]peerSubfamilyStat, minPeerN float64) (float64, float64) {
	key := peerSubfamilyKey{
		family:    policyEntryFamily(entry),
		subfamily: strings.ToLower(strings.TrimSpace(entry.Subfamily)),
	}
	st, ok := peers[key]
	if !ok || st.sumN <= 0 {
		return fallbackPrior, effBonus
	}
	prior := fallbackPrior
	if minPeerN <= 0 || st.sumN >= minPeerN {
		peerMean := st.sumS / st.sumN
		base := min(max(peerMean-0.05, defaultBasePrior), 0.85)
		prior = clampPrior(base + roleEffortAdjustment(nr, entry.Effort))
	}
	if effBonus == 0 && st.effWeight > 0 {
		decay := PriorStrength / (nGlobal + PriorStrength)
		effBonus = min(MaxEfficiencyBonus, 0.5*(st.effSumW/st.effWeight)*decay)
	}
	return prior, effBonus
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

// RoleBaseline returns the role-only prior mean for effort without tier-bucket bias.
func RoleBaseline(role, effort string) float64 {
	base := defaultBasePrior + roleEffortAdjustment(role, effort)
	return min(max(base, 0.05), 0.95)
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
