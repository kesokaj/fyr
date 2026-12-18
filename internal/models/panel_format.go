package models

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ValidatePanelFlag checks CLI flag constraints for `fyr models --panel`.
func ValidatePanelFlag(set bool, panel int, pick, explain string, bench bool) error {
	if !set {
		return nil
	}
	if bench || explain != "" {
		return errors.New("fyr models: --panel cannot be combined with --bench or --explain")
	}
	if pick == "" {
		return errors.New("fyr models: --panel requires --pick")
	}
	if panel != DefaultJudgePanelSeats {
		return fmt.Errorf("fyr models: --panel must be %d (only %d-seat panels are supported)",
			DefaultJudgePanelSeats, DefaultJudgePanelSeats)
	}
	return nil
}

// ResolvePanelPoolsWithStatus returns fresh cached quota pools or probes live
// pools when agy is available, reporting whether live pools were freshly probed.
func ResolvePanelPoolsWithStatus(ctx context.Context, home, agyPath string, cat Catalog, forceRefresh bool) ([]Pool, bool) {
	ttl := AdaptivePoolQuotaTTL(cat.Pools)
	if !forceRefresh && HasFreshPoolQuotas(cat, time.Now().UTC(), ttl) {
		return cat.Pools, false
	}
	if agyPath == "" {
		return nil, false
	}
	if enriched, probed := EnrichCatalogPoolsWithStatus(ctx, home, agyPath, cat); probed {
		return enriched.Pools, true
	}
	return nil, false
}

// ResolvePanelPools returns fresh cached quota pools or probes live pools when agy is available.
func ResolvePanelPools(ctx context.Context, home, agyPath string, cat Catalog, forceRefresh bool) []Pool {
	pools, _ := ResolvePanelPoolsWithStatus(ctx, home, agyPath, cat, forceRefresh)
	return pools
}

// FormatPanelPickText renders a PanelPickResult as concise seat lines for CLI text output.
func FormatPanelPickText(res PanelPickResult) string {
	var b strings.Builder
	for _, s := range res.Seats {
		fam := s.Pick.Family
		if s.Pick.Subfamily != "" {
			fam += "/" + s.Pick.Subfamily
		}
		fmt.Fprintf(&b, "seat %d: %s (%s) — %s\n", s.Seat, s.Pick.Model, fam, s.Pick.Reason)
	}
	if res.FallbackReason != "" {
		fmt.Fprintf(&b, "fallback: %s\n", res.FallbackReason)
	}
	return b.String()
}

// IsAnthropicPick reports whether modelID belongs to the Anthropic family in entries.
func IsAnthropicPick(entries []CatalogEntry, modelID string) bool {
	for _, e := range entries {
		if e.ID == modelID {
			return strings.EqualFold(e.Family, "anthropic")
		}
	}
	return strings.HasPrefix(strings.ToLower(modelID), "claude")
}

// FallbackPickWithoutAgy selects a non-Anthropic peer when agy is absent and quota cannot be probed.
func FallbackPickWithoutAgy(cat Catalog, normRole, normTier string, opts PickRoleOptions) (RolePick, error) {
	req := PickRequest{
		CallerFamily:    opts.CallerFamily,
		CallerModel:     opts.CallerModel,
		ExcludeFamilies: append(slices.Clone(opts.ExcludeFamilies), "anthropic"),
		Policy:          opts.Policy,
	}
	fb, err := PickFromEntriesWithPolicy(cat.Entries, nil, cat.Pools, normRole, normTier, req)
	if err != nil {
		return RolePick{}, fmt.Errorf("agy not found on PATH; cannot verify Anthropic quota for %s: %w", normRole, err)
	}
	fb.FallbackReason = "agy not found on PATH; cannot verify Anthropic quota — fallback to Gemini"
	return fb, nil
}

// FindCatalogEntry looks up a catalog entry by exact ID or subfamily name (case-insensitive).
func FindCatalogEntry(entries []CatalogEntry, target string) (CatalogEntry, bool) {
	lowTarget := strings.ToLower(strings.TrimSpace(target))
	for _, e := range entries {
		if strings.EqualFold(e.ID, lowTarget) || strings.ToLower(e.Subfamily) == lowTarget {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

// FormatCatalogEntriesDetail renders detailed catalog profiles for every entry separated by blank lines.
func FormatCatalogEntriesDetail(entries []CatalogEntry) string {
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(FormatCatalogEntryDetail(e))
	}
	return b.String()
}

// MergeWeightedMean combines two positive sample means weighted by their observation counts.
func MergeWeightedMean(curMean float64, curN int, addMean float64, addN int) float64 {
	switch {
	case addMean <= 0:
		return curMean
	case curMean <= 0:
		return addMean
	case curN > 0 && addN > 0:
		return (curMean*float64(curN) + addMean*float64(addN)) / float64(curN+addN)
	default:
		return curMean
	}
}

// MergeRoleEvidence adds role evidence counters into dst.
func MergeRoleEvidence(dst *RoleEvidence, runs, pass int, decayedRuns, decayedSuccesses float64) {
	dst.Runs += runs
	dst.Pass += pass
	dst.DecayedRuns += decayedRuns
	dst.DecayedSuccesses += decayedSuccesses
}
