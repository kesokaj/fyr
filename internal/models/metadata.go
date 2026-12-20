package models

import (
	"slices"
	"strings"
)

// CuratedDefault holds curated Antigravity subfamily defaults applied above
// external Rank snapshots and below explicit user overrides (ADR-007, ADR-008).
type CuratedDefault struct {
	Class         string
	Tier          string
	ContextWindow int64
	Generation    int
}

var curatedAntigravityDefaults = map[string]CuratedDefault{
	"helium":   {Class: "fast", Tier: "flash", ContextWindow: antigravity512KContextTokens, Generation: 4},
	"hydrogen": {Class: "fast", Tier: "flash", Generation: 4},
	"neon":     {Class: "frontier", Tier: "pro", ContextWindow: antigravity512KContextTokens, Generation: 4},
	"carbon":   {Class: "frontier", Tier: "pro", Generation: 4},
	"argon":    {Class: "frontier", Tier: "pro", Generation: 4},
}

// NormalizeModelClass returns the canonical model class ("frontier", "fast",
// "light", or "unknown"), preferring class when recognized and falling back to
// legacyTier ("pro"->"frontier", "flash"->"fast", "light"->"light").
func NormalizeModelClass(class, legacyTier string) string {
	if c, ok := normalizeClassToken(class); ok {
		return c
	}
	if c, ok := normalizeClassToken(legacyTier); ok {
		return c
	}
	return "unknown"
}

func normalizeClassToken(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "frontier", "pro":
		return "frontier", true
	case "fast", "flash":
		return "fast", true
	case "light":
		return "light", true
	case "unknown":
		return "unknown", true
	default:
		return "", false
	}
}

// TierForClass derives the backward-compatible JSON tier mirror
// ("pro"|"flash"|"light"|"unknown") from a canonical class.
func TierForClass(class string) string {
	switch NormalizeModelClass(class, "") {
	case "frontier":
		return "pro"
	case "fast":
		return "flash"
	case "light":
		return "light"
	default:
		return "unknown"
	}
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
// to its canonical human-facing CLASS label ("frontier"|"fast"|"light"|"unknown").
func DisplayClassForTier(tier string) string {
	return NormalizeModelClass("", tier)
}

// EnrichCatalogMetadata resets derived fields on each entry and applies the
// 4-layer metadata precedence stack (ADR-007, ADR-008):
//
//	(4) unknown fallback -> (3) cached Rank snapshot -> (2) curated Antigravity
//	defaults + display/changelog hints -> (1) local models-overrides.json.
func EnrichCatalogMetadata(entries []CatalogEntry, overrides *Overrides, rank *RankCache) {
	for i := range entries {
		enrichCatalogEntry(&entries[i], overrides, rank)
	}
}

func enrichCatalogEntry(e *CatalogEntry, overrides *Overrides, rank *RankCache) {
	if e == nil {
		return
	}
	resetDerivedMetadata(e)
	classifiedClass := normalizeEntryStructural(e)
	applyRankLayer(e, rank)
	applyCuratedLayer(e, classifiedClass)
	var ov ModelOverride
	var hasOv bool
	if overrides != nil {
		ov, hasOv = overrides.Lookup(e.ID)
	}
	if hasOv && overrideHasAnyField(ov) {
		if ov.Class != nil {
			e.Class = NormalizeModelClass(*ov.Class, "")
		} else if ov.Tier != nil {
			e.Class = NormalizeModelClass("", *ov.Tier)
		}
		e.MetadataSource = "override"
	}
	e.Class = NormalizeModelClass(e.Class, "")
	e.Tier = TierForClass(e.Class)
	e.Speed = inferModelSpeed(e)
	populateDynamicGuidance(e)
	if hasOv {
		applyOverrideFieldLayer(e, ov)
	}
	if e.ContextWindow <= 0 {
		e.ContextWindow = DefaultContextWindow(e.ID)
	}
	e.Tier = TierForClass(e.Class)
	e.MetadataResolved = true
}

func resetDerivedMetadata(e *CatalogEntry) {
	e.Class = "unknown"
	e.Tier = "unknown"
	e.Speed = ""
	e.Summary = ""
	e.BestFor = nil
	e.AvoidFor = nil
	e.ContextWindow = 0
	e.MetadataSource = "unknown"
	e.InputPricePer1M = nil
	e.OutputPricePer1M = nil
	e.TokensPerSec = 0
	e.LatencySeconds = 0
	e.MaxOutputTokens = 0
	e.KnowledgeCutoff = ""
	e.ExternalPrior = nil
	e.ExternalPriorSource = ""
	e.MetadataResolved = false
}

func applyRankLayer(e *CatalogEntry, rank *RankCache) {
	if rank == nil {
		return
	}
	snap, ok := rank.Lookup(e.ID)
	if !ok {
		return
	}
	applied := applyRankNumericFields(e, snap)
	if costClass := NormalizeModelClass("", ClassifyCostTier(snap.InputPricePer1M, snap.OutputPricePer1M)); costClass != "unknown" {
		e.Class = costClass
		applied = true
	}
	if snap.CodingPrior != nil && isFinite(*snap.CodingPrior) &&
		*snap.CodingPrior >= overridesMinExternalPrior && *snap.CodingPrior <= overridesMaxExternalPrior {
		e.ExternalPrior = cloneFloat64Ptr(snap.CodingPrior)
		e.ExternalPriorSource = "rank"
		applied = true
	}
	if applied {
		e.MetadataSource = "rank"
	}
}

func applyRankNumericFields(e *CatalogEntry, snap RankModelSnapshot) bool {
	applied := false
	if validNonNegFloat(snap.InputPricePer1M) {
		e.InputPricePer1M = cloneFloat64Ptr(snap.InputPricePer1M)
		applied = true
	}
	if validNonNegFloat(snap.OutputPricePer1M) {
		e.OutputPricePer1M = cloneFloat64Ptr(snap.OutputPricePer1M)
		applied = true
	}
	if v := snap.TokensPerSec; v > 0 && isFinite(v) {
		e.TokensPerSec = v
		applied = true
	}
	if v := snap.LatencySeconds; v > 0 && isFinite(v) {
		e.LatencySeconds = v
		applied = true
	}
	if v := snap.MaxOutputTokens; v > 0 {
		e.MaxOutputTokens = v
		applied = true
	}
	if c := strings.TrimSpace(snap.KnowledgeCutoff); c != "" {
		e.KnowledgeCutoff = rankPrintable(c)
		applied = true
	}
	if snap.ContextWindow > 0 {
		e.ContextWindow = snap.ContextWindow
		applied = true
	}
	return applied
}

func applyCuratedLayer(e *CatalogEntry, classifiedClass string) {
	if curated, ok := CuratedModelDefault(e.ID, e.Subfamily); ok {
		e.Class = NormalizeModelClass(curated.Class, curated.Tier)
		if curated.ContextWindow > 0 {
			e.ContextWindow = curated.ContextWindow
		}
		e.MetadataSource = "curated"
	} else if classifiedClass != "unknown" {
		e.Class = classifiedClass
		if e.MetadataSource == "unknown" {
			e.MetadataSource = "curated"
		}
	}
	if hint := ParseContextWindowHint(e.DisplayName); hint > 0 {
		e.ContextWindow = hint
	} else if hint := ParseContextWindowHint(e.ChangelogNote); hint > 0 {
		e.ContextWindow = hint
	}
}

func applyOverrideFieldLayer(e *CatalogEntry, ov ModelOverride) {
	if ov.Speed != nil {
		e.Speed = *ov.Speed
	}
	if ov.ContextWindow != nil {
		e.ContextWindow = *ov.ContextWindow
	}
	if ov.BestFor != nil {
		e.BestFor = slices.Clone(*ov.BestFor)
	}
	if ov.AvoidFor != nil {
		e.AvoidFor = slices.Clone(*ov.AvoidFor)
	}
	if ov.Summary != nil {
		e.Summary = *ov.Summary
	}
	if ov.InputPricePer1M != nil {
		e.InputPricePer1M = cloneFloat64Ptr(ov.InputPricePer1M)
	}
	if ov.OutputPricePer1M != nil {
		e.OutputPricePer1M = cloneFloat64Ptr(ov.OutputPricePer1M)
	}
	if ov.TokensPerSec != nil {
		v := *ov.TokensPerSec
		e.TokensPerSec = v
	}
	if ov.ExternalPrior != nil {
		e.ExternalPrior = cloneFloat64Ptr(ov.ExternalPrior)
		e.ExternalPriorSource = "override"
	}
}

func overrideHasAnyField(ov ModelOverride) bool {
	return ov.Class != nil || ov.Tier != nil || ov.Speed != nil || ov.ContextWindow != nil ||
		ov.BestFor != nil || ov.AvoidFor != nil || ov.Summary != nil ||
		ov.InputPricePer1M != nil || ov.OutputPricePer1M != nil ||
		ov.TokensPerSec != nil || ov.ExternalPrior != nil
}

func resolveCatalogOptions(home string, opts CatalogOptions) (CatalogOptions, error) {
	resolved := opts
	if resolved.Overrides != nil {
		norm, err := validateAndNormalizeOverrides(*resolved.Overrides)
		if err != nil {
			return CatalogOptions{}, err
		}
		resolved.Overrides = &norm
	} else if strings.TrimSpace(home) != "" {
		ov, ok, err := LoadOverrides(home)
		if err != nil {
			return CatalogOptions{}, err
		}
		if ok {
			resolved.Overrides = &ov
		}
	}
	if resolved.RankCache == nil && strings.TrimSpace(home) != "" {
		if rc, ok, err := LoadRankCache(home); err == nil && ok {
			resolved.RankCache = &rc
		}
	}
	return resolved, nil
}

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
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
