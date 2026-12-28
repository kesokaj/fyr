package metrics

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/metrics/show"
)

type waveJudgeEntry struct {
	proj, stamp, rawStamp, worker, verdict string
	workerModel, judgeModel                string
	matched, fallbackCounted               bool
}

func buildWaveJudgeEntries(waves []waveRow) []waveJudgeEntry {
	var out []waveJudgeEntry
	for _, w := range waves {
		jv := show.NormJudgeVerdict(w.JudgeVerdict)
		if jv == "" {
			continue
		}
		_, raw := decodeWaveStamp(w.Stamp)
		proj := ""
		if p := strings.TrimSpace(w.ProjectRoot); p != "" {
			proj = filepath.Clean(p)
		}
		out = append(out, waveJudgeEntry{
			proj: proj, stamp: strings.TrimSpace(w.Stamp), rawStamp: raw,
			worker: strings.TrimSpace(w.Worker), verdict: jv,
			workerModel: strings.TrimSpace(w.Model), judgeModel: strings.TrimSpace(w.JudgeModel),
			fallbackCounted: sameModelFamily(w.Model, w.JudgeModel),
		})
	}
	return out
}

func matchWaveJudgeEntry(entries []waveJudgeEntry, r JudgeVerdictRow, verdict string) int {
	target := strings.TrimSpace(r.Target)
	if target == "" || verdict == "" {
		return -1
	}
	rProj := ""
	if p := strings.TrimSpace(r.ProjectRoot); p != "" {
		rProj = filepath.Clean(p)
	}
	for i := range entries {
		e := &entries[i]
		if e.matched || e.verdict != verdict {
			continue
		}
		if e.proj != "" && rProj != "" && e.proj != rProj {
			continue
		}
		if waveTargetMatches(target, *e) {
			return i
		}
	}
	return -1
}

func waveTargetMatches(target string, e waveJudgeEntry) bool {
	if target == e.stamp || (e.rawStamp != "" && target == e.rawStamp) {
		return true
	}
	if e.worker == "" {
		return false
	}
	return target == e.stamp+"/"+e.worker || (e.rawStamp != "" && target == e.rawStamp+"/"+e.worker) || (e.stamp != "" && target == e.worker)
}

func (s *Store) populateJudgeVerdictsHealth(sum *Summary, o ShowOptions, waves []waveRow, since, now time.Time) error {
	sum.Health.JudgePassed, sum.Health.JudgeFailed, sum.Health.JudgeFallback =
		sum.F.JudgePassed, sum.F.JudgeFailed, sum.F.JudgeFallback
	entries := buildWaveJudgeEntries(waves)
	if o.Label != "" {
		tallyUnmatchedWaveEntries(sum, entries)
		return nil
	}
	rows, err := s.JudgeVerdicts(o.Project, since, now)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			tallyUnmatchedWaveEntries(sum, entries)
			return nil
		}
		return err
	}
	for _, r := range rows {
		applyJudgeVerdictRow(sum, entries, r)
	}
	tallyUnmatchedWaveEntries(sum, entries)
	return nil
}

func applyJudgeVerdictRow(sum *Summary, entries []waveJudgeEntry, r JudgeVerdictRow) {
	if strings.EqualFold(strings.TrimSpace(r.RowKind), "panel_seat") {
		return
	}
	v := show.NormJudgeVerdict(r.Verdict)
	tallyJudgeFailureCause(sum, r.Verdict, v, r.FailureCause)
	isFallback := strings.TrimSpace(r.FallbackReason) != ""
	if idx := matchWaveJudgeEntry(entries, r, v); idx >= 0 {
		entries[idx].matched = true
		tallyJudgePairing(&sum.F, firstValidPairingModel(r.WorkerModel, entries[idx].workerModel), firstValidPairingModel(r.Model, entries[idx].judgeModel))
		if isFallback && !entries[idx].fallbackCounted {
			entries[idx].fallbackCounted = true
			sum.Health.JudgeFallback++
			sum.F.JudgeFallback++
		}
		return
	}
	if v == "PASS" || v == "FAIL" {
		tallyJudgePairing(&sum.F, r.WorkerModel, r.Model)
	}
	switch v {
	case "PASS":
		sum.Health.JudgePassed++
		sum.F.JudgePassed++
		sum.TriggerCoverage.JudgePassed++
	case "FAIL":
		sum.Health.JudgeFailed++
		sum.F.JudgeFailed++
		sum.TriggerCoverage.JudgeFailed++
	}
	if isFallback {
		sum.Health.JudgeFallback++
		sum.F.JudgeFallback++
	}
}

func tallyJudgeFailureCause(sum *Summary, rawVerdict, normVerdict, failureCause string) {
	if strings.EqualFold(strings.TrimSpace(rawVerdict), "ERROR") {
		sum.Health.JudgeError++
		sum.F.JudgeError++
		return
	}
	if normVerdict != "FAIL" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(failureCause)) {
	case FailureCauseDeniedActions:
		sum.Health.JudgeDenied++
		sum.F.JudgeDenied++
	case FailureCauseSemantic:
		sum.Health.JudgeSemantic++
		sum.F.JudgeSemantic++
	default:
		sum.Health.JudgeUnclassified++
		sum.F.JudgeUnclassified++
	}
}

func tallyUnmatchedWaveEntries(sum *Summary, entries []waveJudgeEntry) {
	for _, e := range entries {
		if e.matched {
			continue
		}
		tallyJudgePairing(&sum.F, e.workerModel, e.judgeModel)
		if e.verdict == "FAIL" {
			sum.Health.JudgeUnclassified++
			sum.F.JudgeUnclassified++
		}
	}
}

func tallyJudgePairing(ws *WorkSummary, workerModel, judgeModel string) {
	switch ClassifyJudgePairing(workerModel, judgeModel) {
	case JudgePairingCrossFamily:
		ws.JudgeCrossFamily++
	case JudgePairingCrossSubfamily:
		ws.JudgeCrossSubfamily++
	case JudgePairingSameModel:
		ws.JudgeSameModel++
	default:
		ws.JudgeUnattributed++
	}
}

func isUsablePairingModel(raw string) bool {
	return normalizePairingModel(raw) != ""
}

func firstValidPairingModel(a, b string) string {
	if isUsablePairingModel(a) {
		return a
	}
	return b
}
