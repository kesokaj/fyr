package trail

import (
	"slices"
	"strings"
)

var todoLogProposalPrefixes = []string{
	"dream, harness —",
	"dream, harness -",
	"dream, project —",
	"dream, project -",
	"auto, harness —",
	"auto, harness -",
	"auto, project —",
	"auto, project -",
}

var todoLogPunctReplacer = strings.NewReplacer(
	"-", " ", "_", " ", "/", " ", ",", " ", ":", " ",
	";", " ", "(", " ", ")", " ", "[", " ", "]", " ",
)

var todoLogStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true,
	"into": true, "that": true, "this": true, "are": true, "was": true,
	"use": true, "using": true, "when": true, "not": true, "all": true,
	"per": true, "over": true, "under": true, "only": true, "via": true,
}

// NormalizeProposalTokens canonicalizes a proposal title into a sorted,
// deduplicated slice of informative tokens.
func NormalizeProposalTokens(s string) []string {
	norm := strings.ToLower(strings.TrimSpace(s))
	for _, pref := range todoLogProposalPrefixes {
		if rest, ok := strings.CutPrefix(norm, pref); ok {
			norm = strings.TrimSpace(rest)
			break
		}
	}
	norm = todoLogPunctReplacer.Replace(norm)
	seen := make(map[string]bool)
	var out []string
	for _, w := range strings.Fields(norm) {
		tok, ok := todoLogNormalizeWord(w)
		if !ok || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	slices.Sort(out)
	return out
}

func todoLogNormalizeWord(w string) (string, bool) {
	if len(w) < 3 || todoLogStopwords[w] || todoLogIsDigits(w) {
		return "", false
	}
	if len(w) > 4 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
		w = w[:len(w)-1]
	}
	return w, true
}

func todoLogIsDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// ProposalSimilarity scores similarity between two proposal titles in [0.0, 1.0].
func ProposalSimilarity(a, b string) float64 {
	ta, tb := NormalizeProposalTokens(a), NormalizeProposalTokens(b)
	minLen := min(len(ta), len(tb))
	if minLen < 3 {
		if slices.Equal(ta, tb) {
			return 1.0
		}
		return 0.0
	}
	setB := make(map[string]bool, len(tb))
	for _, tok := range tb {
		setB[tok] = true
	}
	inter := 0
	for _, tok := range ta {
		if setB[tok] {
			inter++
		}
	}
	return float64(inter) / float64(minLen)
}
