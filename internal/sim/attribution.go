package sim

import (
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/trail"
)

const (
	AttributionIsolated         = "isolated"
	AttributionConfounded       = "confounded"
	AttributionNoObservedEffect = "no_observed_effect"
	AttributionDuplicateDiff    = "duplicate_diff"
)

// NormalizeDiffSignature extracts sorted, unique, trimmed +/- content lines
// (excluding +++/---/@@ headers and whitespace-only lines), newline-delimited
// and capped at MaxDiffSigBytes.
func NormalizeDiffSignature(unifiedDiff string) string {
	lines := simCollectDiffLines(unifiedDiff)
	if len(lines) == 0 {
		return ""
	}
	return simJoinCappedLines(lines, MaxDiffSigBytes)
}

func simCollectDiffLines(unifiedDiff string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, raw := range strings.Split(unifiedDiff, "\n") {
		line := strings.TrimRight(raw, "\r")
		if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
			continue
		}
		if simIsUnifiedDiffHeader(line) {
			continue
		}
		body := strings.TrimSpace(line[1:])
		if body == "" {
			continue
		}
		norm := line[:1] + body
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	sort.Strings(out)
	return out
}

func simIsUnifiedDiffHeader(line string) bool {
	return line == "+++" || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "+++\t") ||
		line == "---" || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "---\t")
}

func simJoinCappedLines(lines []string, maxBytes int) string {
	var b strings.Builder
	for _, l := range lines {
		need := len(l)
		if b.Len() > 0 {
			need++
		}
		if b.Len()+need > maxBytes {
			if b.Len() == 0 {
				b.WriteString(trail.TruncateUTF8(l, maxBytes))
			}
			break
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l)
	}
	return b.String()
}

// DiffJaccard computes |A ∩ B| / |A ∪ B| over newline-delimited signatures,
// returning 0.0 when either signature has no lines.
func DiffJaccard(sigA, sigB string) float64 {
	setA, setB := simSigLineSet(sigA), simSigLineSet(sigB)
	if len(setA) == 0 || len(setB) == 0 {
		return 0.0
	}
	if len(setA) > len(setB) {
		setA, setB = setB, setA
	}
	inter := 0
	for k := range setA {
		if _, ok := setB[k]; ok {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	return float64(inter) / float64(union)
}

func simSigLineSet(sig string) map[string]struct{} {
	if strings.TrimSpace(sig) == "" {
		return nil
	}
	out := map[string]struct{}{}
	for _, raw := range strings.Split(sig, "\n") {
		if line := strings.TrimRight(raw, "\r"); strings.TrimSpace(line) != "" {
			out[line] = struct{}{}
		}
	}
	return out
}

// InferAttribution assigns a deterministic causal attribution for a SIM attempt
// from edited file count, eval verdict/delta, and skill-load trial checks.
func InferAttribution(files []string, evalVerdict string, targetCheckedTrials, targetLoadedTrials, passedDelta int) string {
	if targetCheckedTrials > 0 && targetLoadedTrials == 0 {
		return AttributionNoObservedEffect
	}
	if len(files) > 1 {
		return AttributionConfounded
	}
	if evalVerdict == "kept" && passedDelta == 0 && targetCheckedTrials == 0 {
		return AttributionConfounded
	}
	return AttributionIsolated
}
