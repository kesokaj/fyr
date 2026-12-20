package models

import "strings"

// CuratedDefault holds curated Antigravity subfamily defaults applied above
// external Rank snapshots and below explicit user overrides (ADR-007).
type CuratedDefault struct {
	Tier          string
	ContextWindow int64
	Generation    int
}

var curatedAntigravityDefaults = map[string]CuratedDefault{
	"helium":   {Tier: "flash", ContextWindow: antigravity512KContextTokens, Generation: 4},
	"hydrogen": {Tier: "flash", Generation: 4},
	"neon":     {Tier: "pro", ContextWindow: antigravity512KContextTokens, Generation: 4},
	"carbon":   {Tier: "pro", Generation: 4},
	"argon":    {Tier: "pro", Generation: 4},
}

// CuratedModelDefault returns the curated Antigravity default for a Gemini
// element-named model ID or subfamily, if any. Non-Gemini IDs and orchestrator
// models never match curated subfamily defaults.
func CuratedModelDefault(id, subfamily string) (CuratedDefault, bool) {
	lowID := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "models/")
	sub := strings.ToLower(strings.TrimSpace(subfamily))
	if sub == "orchestrator" || strings.Contains(lowID, "orchestrator") {
		return CuratedDefault{}, false
	}
	if lowID != "" && !strings.HasPrefix(lowID, "gemini-") {
		return CuratedDefault{}, false
	}
	if d, ok := curatedAntigravityDefaults[sub]; ok {
		return d, true
	}
	if sub != "" {
		if d, ok := lookupCuratedToken(sub); ok {
			return d, true
		}
	}
	if lowID != "" {
		return lookupCuratedToken(lowID)
	}
	return CuratedDefault{}, false
}

// IsCuratedGen4Subfamily reports whether subfamily is a curated generation-4
// Antigravity Gemini element subfamily (helium, hydrogen, neon, carbon, argon).
func IsCuratedGen4Subfamily(subfamily string) bool {
	d, ok := curatedAntigravityDefaults[strings.ToLower(strings.TrimSpace(subfamily))]
	return ok && d.Generation >= 4
}

// DisplayClassForTier maps an internal JSON tier ("pro"|"flash"|"light"|"unknown")
// to its human-facing CLASS label ("frontier"|"fast"|"light"|"unknown").
func DisplayClassForTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "pro":
		return "frontier"
	case "flash":
		return "fast"
	case "light":
		return "light"
	default:
		return "unknown"
	}
}

func lookupCuratedToken(text string) (CuratedDefault, bool) {
	for _, tok := range strings.FieldsFunc(text, isModelTokenSep) {
		if d, ok := curatedAntigravityDefaults[tok]; ok {
			return d, true
		}
	}
	return CuratedDefault{}, false
}

func hasModelToken(text string, want ...string) bool {
	if text == "" || len(want) == 0 {
		return false
	}
	for _, tok := range strings.FieldsFunc(strings.ToLower(text), isModelTokenSep) {
		for _, w := range want {
			if tok == w {
				return true
			}
		}
	}
	return false
}

func isModelTokenSep(r rune) bool {
	return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
}
