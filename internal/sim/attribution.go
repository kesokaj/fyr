package sim

import (
	"cmp"
	"slices"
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
	inHunk, seenHunk, seenGitHeader := false, false, false
	for _, raw := range strings.Split(unifiedDiff, "\n") {
		line := strings.TrimRight(raw, "\r")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk, seenGitHeader = false, true
		case strings.HasPrefix(line, "@@ "):
			inHunk, seenHunk = true, true
		default:
			if norm, ok := simNormalizeDiffLine(line, inHunk, seenHunk, seenGitHeader); ok {
				if _, dup := seen[norm]; !dup {
					seen[norm] = struct{}{}
					out = append(out, norm)
				}
			}
		}
	}
	slices.SortFunc(out, simCompareDiffLines)
	return out
}

func simNormalizeDiffLine(line string, inHunk, seenHunk, seenGitHeader bool) (string, bool) {
	if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
		return "", false
	}
	if simIsUnifiedDiffHeader(line, inHunk, seenHunk, seenGitHeader) {
		return "", false
	}
	body := strings.TrimSpace(line[1:])
	if body == "" {
		return "", false
	}
	return line[:1] + body, true
}

func simIsUnifiedDiffHeader(line string, inHunk, seenHunk, seenGitHeader bool) bool {
	if inHunk {
		return false
	}
	if !seenHunk && !seenGitHeader {
		return simIsExplicitGitHeader(line)
	}
	return line == "+++" || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "+++\t") ||
		line == "---" || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "---\t")
}

func simIsExplicitGitHeader(line string) bool {
	return strings.HasPrefix(line, "--- a/") || strings.HasPrefix(line, `--- "a/`) || strings.HasPrefix(line, "--- /dev/null") ||
		strings.HasPrefix(line, "+++ b/") || strings.HasPrefix(line, `+++ "b/`) || strings.HasPrefix(line, "+++ /dev/null")
}

func simCompareDiffLines(a, b string) int {
	if c := cmp.Compare(a[1:], b[1:]); c != 0 {
		return c
	}
	return cmp.Compare(a[0], b[0])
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
