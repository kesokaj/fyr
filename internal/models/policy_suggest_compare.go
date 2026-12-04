package models

import (
	"math"
	"slices"
	"sort"
	"strings"
)

func suggestPickBestComparison(sctx suggestEvalContext, role, currentID string, challengers []CatalogEntry) (suggestComparison, bool) {
	var best suggestComparison
	found := false
	for _, chal := range challengers {
		comp, ok := suggestCompareCandidate(sctx, role, currentID, chal)
		if !ok {
			continue
		}
		if !found || suggestBetterComparison(comp, best) {
			best, found = comp, true
		}
	}
	return best, found
}

func suggestCompareCandidate(sctx suggestEvalContext, role, currentID string, chal CatalogEntry) (suggestComparison, bool) {
	if comp, ok, conclusive := suggestCompareTier1Eval(sctx.idx, role, currentID, chal); conclusive {
		return comp, ok
	}
	if role == "judge" {
		if comp, ok, conclusive := suggestCompareTier2Judge(sctx.idx, currentID, chal); conclusive {
			return comp, ok
		}
	}
	return suggestCompareTier2Role(sctx.idx, role, currentID, chal)
}

func suggestCompareTier1Eval(idx suggestEvidenceIndex, role, currentID string, chal CatalogEntry) (suggestComparison, bool, bool) {
	matchedLabels := suggestMatchedLabelsForRole(idx.evalByLabel, role, currentID, chal.ID)
	if len(matchedLabels) == 0 {
		return suggestComparison{}, false, false
	}
	var sumW, curWeightedPass, chalWeightedPass float64
	var curTotRuns, chalTotRuns int
	var latW, latRatioSum, curLatSum, chalLatSum float64
	var tokW, tokRatioSum, curTokSum, chalTokSum float64
	for _, lbl := range matchedLabels {
		curRow, chalRow := idx.evalByLabel[lbl][currentID], idx.evalByLabel[lbl][chal.ID]
		w := float64(min(curRow.Runs, chalRow.Runs))
		sumW += w
		curTotRuns += curRow.Runs
		chalTotRuns += chalRow.Runs
		curWeightedPass += w * curRow.PassRate
		chalWeightedPass += w * chalRow.PassRate
		if curRow.MedianSeconds > 0 && chalRow.MedianSeconds > 0 {
			latW += w
			latRatioSum += w * (chalRow.MedianSeconds / curRow.MedianSeconds)
			curLatSum += w * curRow.MedianSeconds
			chalLatSum += w * chalRow.MedianSeconds
		}
		if curRow.MedianTokens > 0 && chalRow.MedianTokens > 0 {
			tokW += w
			tokRatioSum += w * (chalRow.MedianTokens / curRow.MedianTokens)
			curTokSum += w * curRow.MedianTokens
			chalTokSum += w * chalRow.MedianTokens
		}
	}
	matchedN := int(math.Round(sumW))
	if matchedN < SuggestMinSamples || curTotRuns < SuggestMinSamples || chalTotRuns < SuggestMinSamples {
		return suggestComparison{}, false, false
	}
	curRate, chalRate := curWeightedPass/sumW, chalWeightedPass/sumW
	curLo, curHi := suggestWilson95(matchedN, curRate)
	chalLo, chalHi := suggestWilson95(matchedN, chalRate)
	latCut, curLat, chalLat := suggestWeightedReduction(latW, latRatioSum, curLatSum, chalLatSum)
	tokCut, curTok, chalTok := suggestWeightedReduction(tokW, tokRatioSum, curTokSum, chalTokSum)
	comp, ok := suggestClassifyComparison("tier1_eval", matchedLabels, matchedN, chal,
		SuggestMetricSnapshot{Model: currentID, Runs: curTotRuns, PassRate: roundScore(curRate), WilsonLow: curLo, WilsonHigh: curHi, MedianSeconds: roundScore(curLat), MedianTokens: roundScore(curTok)},
		SuggestMetricSnapshot{Model: chal.ID, Runs: chalTotRuns, PassRate: roundScore(chalRate), WilsonLow: chalLo, WilsonHigh: chalHi, MedianSeconds: roundScore(chalLat), MedianTokens: roundScore(chalTok)},
		latCut, tokCut)
	return comp, ok, true
}

func suggestMatchedLabelsForRole(byLabel map[string]map[string]EvalStratifiedRow, role, currentID, chalID string) []string {
	var labels []string
	for lbl, modelsMap := range byLabel {
		if !suggestEvalLabelMatchesRole(lbl, role) {
			continue
		}
		cur, ok1 := modelsMap[currentID]
		chal, ok2 := modelsMap[chalID]
		if ok1 && ok2 && cur.Runs > 0 && chal.Runs > 0 {
			labels = append(labels, lbl)
		}
	}
	sort.Strings(labels)
	return labels
}

func suggestEvalLabelMatchesRole(label, role string) bool {
	row := strings.ToLower(strings.TrimSpace(label))
	row = strings.TrimPrefix(row, "eval=")
	row = strings.TrimPrefix(row, "holdout/")
	if row == "" {
		return false
	}
	if row == role || strings.HasPrefix(row, role+"-") || strings.HasPrefix(row, role+"_") {
		return true
	}
	switch role {
	case "builder":
		return slices.Contains([]string{"autonomy", "ab-pipeline-on", "ab-pipeline-off", "vet-question-and-bypass"}, row)
	case "planner":
		return slices.Contains([]string{"feature", "feature-empty", "feature-recon", "feature-routing", "triage", "spec"}, row)
	case "reviewer":
		return row == "review" || strings.HasPrefix(row, "reviewer")
	case "security":
		return row == "fence-injection-guard" || strings.Contains(row, "security")
	case "judge":
		return strings.Contains(row, "judge")
	case "explorer":
		return row == "ast-slice-citations"
	case "documentation":
		return slices.Contains([]string{"init-project", "handoff", "resume"}, row)
	case "dreamer":
		return slices.Contains([]string{"dream", "retro", "sim-avoid-repeat", "feedback-log", "project-memory"}, row)
	case "mechanical":
		return row == "read-ledger-dedup"
	default:
		return false
	}
}

func suggestCompareTier2Role(idx suggestEvidenceIndex, role, currentID string, chal CatalogEntry) (suggestComparison, bool) {
	cur, ok1 := idx.roleByKey[role+"\x00"+currentID]
	ch, ok2 := idx.roleByKey[role+"\x00"+chal.ID]
	if !ok1 || !ok2 || cur.OutcomeRuns < SuggestMinSamples || ch.OutcomeRuns < SuggestMinSamples {
		return suggestComparison{}, false
	}
	latCut := suggestSimpleReduction(cur.MedianSeconds, ch.MedianSeconds)
	tokCut := suggestSimpleReduction(cur.MedianTokens, ch.MedianTokens)
	return suggestClassifyComparison("tier2_telemetry", nil, min(cur.OutcomeRuns, ch.OutcomeRuns), chal,
		SuggestMetricSnapshot{Model: currentID, Runs: cur.OutcomeRuns, PassRate: cur.PassRate, WilsonLow: cur.WilsonLow, WilsonHigh: cur.WilsonHigh, MedianSeconds: cur.MedianSeconds, MedianTokens: cur.MedianTokens},
		SuggestMetricSnapshot{Model: chal.ID, Runs: ch.OutcomeRuns, PassRate: ch.PassRate, WilsonLow: ch.WilsonLow, WilsonHigh: ch.WilsonHigh, MedianSeconds: ch.MedianSeconds, MedianTokens: ch.MedianTokens},
		latCut, tokCut)
}

func suggestCompareTier2Judge(idx suggestEvidenceIndex, currentID string, chal CatalogEntry) (suggestComparison, bool, bool) {
	cur, ok1 := idx.judgeByID[currentID]
	ch, ok2 := idx.judgeByID[chal.ID]
	if !ok1 || !ok2 || cur.Runs < SuggestMinSamples || ch.Runs < SuggestMinSamples {
		return suggestComparison{}, false, false
	}
	curRate := float64(cur.Completed) / float64(cur.Runs)
	chRate := float64(ch.Completed) / float64(ch.Runs)
	curLo, curHi := suggestWilson95(cur.Runs, curRate)
	chLo, chHi := suggestWilson95(ch.Runs, chRate)
	latCut := suggestSimpleReduction(cur.MedianSeconds, ch.MedianSeconds)
	comp, ok := suggestClassifyComparison("tier2_judge", nil, min(cur.Runs, ch.Runs), chal,
		SuggestMetricSnapshot{Model: currentID, Runs: cur.Runs, PassRate: roundScore(curRate), WilsonLow: curLo, WilsonHigh: curHi, MedianSeconds: cur.MedianSeconds},
		SuggestMetricSnapshot{Model: chal.ID, Runs: ch.Runs, PassRate: roundScore(chRate), WilsonLow: chLo, WilsonHigh: chHi, MedianSeconds: ch.MedianSeconds},
		latCut, 0)
	return comp, ok, true
}

func suggestClassifyComparison(evTier string, labels []string, matchedN int, chal CatalogEntry, cur, ch SuggestMetricSnapshot, latCut, tokCut float64) (suggestComparison, bool) {
	delta := ch.PassRate - cur.PassRate
	ciSep := ch.WilsonLow > cur.WilsonHigh
	action := ""
	switch {
	case delta >= SuggestUpgradeMinDelta-1e-9:
		action = SuggestActionUpgrade
	case delta >= -SuggestDownshiftMaxPassDrop-1e-9 && (latCut >= SuggestDownshiftMinSaving-1e-9 || tokCut >= SuggestDownshiftMinSaving-1e-9):
		action = SuggestActionDownshift
	default:
		return suggestComparison{}, false
	}
	return suggestComparison{
		challenger: chal, action: action, evidenceTier: evTier, labels: labels,
		matchedN: matchedN, passDelta: delta, latCut: latCut, tokCut: tokCut,
		ciNonOverlap: ciSep, curSnap: cur, chalSnap: ch,
	}, true
}

func suggestBetterComparison(a, b suggestComparison) bool {
	if a.action != b.action {
		return a.action == SuggestActionUpgrade
	}
	if a.action == SuggestActionUpgrade {
		if math.Abs(a.passDelta-b.passDelta) > 1e-6 {
			return a.passDelta > b.passDelta
		}
		if a.ciNonOverlap != b.ciNonOverlap {
			return a.ciNonOverlap
		}
	} else {
		sa, sb := max(a.latCut, a.tokCut), max(b.latCut, b.tokCut)
		if math.Abs(sa-sb) > 1e-6 {
			return sa > sb
		}
	}
	if a.matchedN != b.matchedN {
		return a.matchedN > b.matchedN
	}
	return a.challenger.ID < b.challenger.ID
}

func suggestWeightedReduction(w, ratioSum, curSum, chalSum float64) (cut, curAvg, chalAvg float64) {
	if w <= 0 {
		return 0, 0, 0
	}
	curAvg, chalAvg = curSum/w, chalSum/w
	if w < SuggestMinSamples {
		return 0, curAvg, chalAvg
	}
	return 1.0 - ratioSum/w, curAvg, chalAvg
}

func suggestSimpleReduction(cur, chal float64) float64 {
	if cur <= 0 || chal <= 0 {
		return 0
	}
	return (cur - chal) / cur
}

func suggestWilson95(n int, p float64) (float64, float64) {
	if n <= 0 {
		return 0, 0
	}
	nf := float64(n)
	p = min(max(p, 0), 1)
	const z = 1.96
	z2 := z * z
	denom := 1 + z2/nf
	centre := (p + z2/(2*nf)) / denom
	half := z / denom * math.Sqrt(p*(1-p)/nf+z2/(4*nf*nf))
	return roundScore(max(0, centre-half)), roundScore(min(1, centre+half))
}
