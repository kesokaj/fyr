package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	// EnvOffline disables outbound Rank feed network requests when set to "1".
	EnvOffline = "FYR_OFFLINE"

	// DefaultRankBaseURL is the canonical read-only Rank feed base URL.
	DefaultRankBaseURL = "https://llmleaderboard.com"

	// DefaultRankFeedTTL is the 24-hour freshness window for cached Rank snapshots.
	DefaultRankFeedTTL = 24 * time.Hour

	// RankFeedHTTPTimeout bounds each Rank feed HTTP request.
	RankFeedHTTPTimeout = 8 * time.Second

	// RankFeedMaxBodyBytes caps every Rank feed HTTP response and cache file read at 4 MiB.
	RankFeedMaxBodyBytes = 4 << 20

	// RankCacheFileName is the filename stored under <home>/.config/fyr/.
	RankCacheFileName = "models-rank-cache.json"

	rankCacheSchemaVersion = 1
	rankMaxClockSkew       = time.Minute
	rankMaxVersionBytes    = 64
	rankMaxShortFieldBytes = 64
	rankMaxModelIDBytes    = 128
	rankMaxSourceBytes     = 128
	rankMaxETagBytes       = 256
	rankMaxLatencySeconds  = 3600.0
)

var codingComponentDefaultWeights = map[string]float64{
	"agentic":   0.20,
	"terminal":  0.15,
	"reasoning": 0.10,
	"coding":    0.05,
}

// RankIndexComponent holds a single benchmark component score from /api/rank-index.
type RankIndexComponent struct {
	ModelID         string   `json:"modelId"`
	Key             string   `json:"key"`
	Weight          *float64 `json:"weight"`
	RawScore        *float64 `json:"rawScore"`
	NormalizedScore *float64 `json:"normalizedScore"`
}

// RankModelSnapshot stores merged comparison and rank-index metadata for one modelId.
type RankModelSnapshot struct {
	ModelID              string   `json:"model_id"`
	CreatorID            string   `json:"creator_id,omitempty"`
	HostingProviderID    string   `json:"hosting_provider_id,omitempty"`
	Provider             string   `json:"provider,omitempty"`
	InputPricePer1M      *float64 `json:"input_price_per_1m,omitempty"`
	OutputPricePer1M     *float64 `json:"output_price_per_1m,omitempty"`
	TokensPerSec         float64  `json:"tokens_per_sec,omitempty"`
	LatencySeconds       float64  `json:"latency_seconds,omitempty"`
	ContextWindow        int64    `json:"context_window,omitempty"`
	MaxOutputTokens      int64    `json:"max_output_tokens,omitempty"`
	KnowledgeCutoff      string   `json:"knowledge_cutoff,omitempty"`
	IndexScore           *float64 `json:"index_score,omitempty"`
	IndexRank            int      `json:"index_rank,omitempty"`
	IndexCoverage        int      `json:"index_coverage,omitempty"`
	IndexStatus          string   `json:"index_status,omitempty"`
	CodingPrior          *float64 `json:"coding_prior,omitempty"`
	CodingComponentCount int      `json:"coding_component_count,omitempty"`
	CodingPriorSource    string   `json:"coding_prior_source,omitempty"`
}

// RankCache is the persisted <home>/.config/fyr/models-rank-cache.json document.
type RankCache struct {
	SchemaVersion         int                          `json:"schema_version"`
	Source                string                       `json:"source"`
	ETag                  string                       `json:"etag,omitempty"`
	LastCheckedAt         string                       `json:"last_checked_at,omitempty"`
	LastAttemptedAt       string                       `json:"last_attempted_at,omitempty"`
	LastError             string                       `json:"last_error,omitempty"`
	RankIndexVersion      string                       `json:"rank_index_version,omitempty"`
	RankIndexCalculatedAt string                       `json:"rank_index_calculated_at,omitempty"`
	Models                map[string]RankModelSnapshot `json:"models,omitempty"`
}

// RankCachePath returns <home>/.config/fyr/models-rank-cache.json.
func RankCachePath(home string) string {
	home = filepath.Clean(strings.TrimSpace(home))
	return filepath.Join(home, harness.StateDir, RankCacheFileName)
}

// LoadRankCache reads <home>/.config/fyr/models-rank-cache.json via os.Root
// confinement if present, refusing symlinks (including intermediate directory
// hops), non-regular files, group/world-accessible permissions, and payloads
// exceeding 4 MiB.
func LoadRankCache(home string) (RankCache, bool, error) {
	if strings.TrimSpace(home) == "" {
		return RankCache{}, false, nil
	}
	root, err := policyOpenStateRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return RankCache{}, false, nil
	}
	if err != nil {
		return RankCache{}, false, err
	}
	defer root.Close()
	data, err := readRankCacheInRoot(root, RankCachePath(home), RankFeedMaxBodyBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return RankCache{}, false, nil
	}
	if err != nil {
		return RankCache{}, false, err
	}
	var cache RankCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return RankCache{}, false, err
	}
	sanitizeRankCache(&cache)
	return cache, true, nil
}

func readRankCacheInRoot(root *os.Root, fullPath string, maxBytes int64) ([]byte, error) {
	f, err := policyOpenRegularInRoot(root, RankCacheFileName, fullPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("rank cache %s has insecure permissions %04o (want 0600)", fullPath, perm)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("rank cache %s exceeds %d bytes", fullPath, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("rank cache %s exceeds %d bytes", fullPath, maxBytes)
	}
	return data, nil
}

func sanitizeRankCache(c *RankCache) {
	c.Source = rankBoundString(c.Source, rankMaxSourceBytes)
	c.ETag = rankBoundETag(c.ETag)
	c.LastCheckedAt = rankBoundString(c.LastCheckedAt, rankMaxShortFieldBytes)
	c.LastAttemptedAt = rankBoundString(c.LastAttemptedAt, rankMaxShortFieldBytes)
	c.LastError = rankBoundString(c.LastError, rankMaxErrBytes)
	c.RankIndexVersion = rankSafeToken(c.RankIndexVersion, rankMaxVersionBytes)
	c.RankIndexCalculatedAt = rankBoundString(c.RankIndexCalculatedAt, rankMaxShortFieldBytes)
	if len(c.Models) == 0 {
		return
	}
	clean := make(map[string]RankModelSnapshot, len(c.Models))
	exact := make(map[string]bool, len(c.Models))
	for k, snap := range c.Models {
		norm := normalizeRankModelKey(k)
		if norm == "" {
			continue
		}
		if exact[norm] && k != norm {
			continue
		}
		sanitizeRankSnapshot(&snap)
		if snap.ModelID == "" {
			snap.ModelID = norm
		}
		clean[norm] = snap
		if k == norm {
			exact[norm] = true
		}
	}
	c.Models = clean
}

func sanitizeRankSnapshot(snap *RankModelSnapshot) {
	snap.ModelID = rankBoundString(snap.ModelID, rankMaxModelIDBytes)
	snap.CreatorID = rankBoundString(snap.CreatorID, rankMaxShortFieldBytes)
	snap.HostingProviderID = rankBoundString(snap.HostingProviderID, rankMaxShortFieldBytes)
	snap.Provider = rankBoundString(snap.Provider, rankMaxShortFieldBytes)
	snap.KnowledgeCutoff = rankSafeToken(snap.KnowledgeCutoff, rankMaxShortFieldBytes)
	snap.IndexStatus = rankBoundString(snap.IndexStatus, rankMaxShortFieldBytes)
	snap.CodingPriorSource = rankBoundString(snap.CodingPriorSource, rankMaxSourceBytes)
	if !validRankPrice(snap.InputPricePer1M) {
		snap.InputPricePer1M = nil
	}
	if !validRankPrice(snap.OutputPricePer1M) {
		snap.OutputPricePer1M = nil
	}
	if !validRankTPS(snap.TokensPerSec) {
		snap.TokensPerSec = 0
	}
	if !validRankLatency(snap.LatencySeconds) {
		snap.LatencySeconds = 0
	}
	if !validRankContextWindow(snap.ContextWindow) {
		snap.ContextWindow = 0
	}
	if snap.MaxOutputTokens <= 0 || snap.MaxOutputTokens > overridesMaxContextWindow {
		snap.MaxOutputTokens = 0
	}
	if !validNonNegFloat(snap.IndexScore) {
		snap.IndexScore = nil
	}
	if snap.IndexRank < 0 {
		snap.IndexRank = 0
	}
	if snap.IndexCoverage < 0 {
		snap.IndexCoverage = 0
	}
	if snap.CodingComponentCount < 0 {
		snap.CodingComponentCount = 0
	}
	if snap.CodingPrior != nil && (!isFinite(*snap.CodingPrior) ||
		*snap.CodingPrior < overridesMinExternalPrior || *snap.CodingPrior > overridesMaxExternalPrior) {
		snap.CodingPrior = nil
		snap.CodingPriorSource = ""
		snap.CodingComponentCount = 0
	}
}

func marshalRankCacheBounded(c RankCache) ([]byte, error) {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) <= RankFeedMaxBodyBytes {
		return data, nil
	}
	data, err = json.Marshal(c)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > RankFeedMaxBodyBytes {
		return nil, fmt.Errorf("rank cache exceeds %d bytes", RankFeedMaxBodyBytes)
	}
	return data, nil
}

// SaveRankCache writes c atomically (0600, <= 4 MiB, fsynced) to
// <home>/.config/fyr/models-rank-cache.json via os.Root confinement, refusing
// symlinks on home, state directories, and target file.
func SaveRankCache(home string, c RankCache) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("save rank cache: empty home")
	}
	if c.SchemaVersion == 0 {
		c.SchemaVersion = rankCacheSchemaVersion
	}
	data, err := marshalRankCacheBounded(c)
	if err != nil {
		return err
	}
	root, err := policyOpenStateRoot(home, true)
	if err != nil {
		return err
	}
	defer root.Close()
	return stateWriteFileInRoot(root, RankCacheFileName, RankCachePath(home), data)
}

// RankFeedDue reports whether the Rank feed should be checked at now.
// It returns true when cache is absent (!ok) or when both LastCheckedAt and
// LastAttemptedAt are missing, invalid, or at least ttl old.
func RankFeedDue(c RankCache, ok bool, now time.Time, ttl time.Duration) bool {
	if !ok {
		return true
	}
	if ttl <= 0 {
		ttl = DefaultRankFeedTTL
	}
	return !rankTimestampFresh(c.LastCheckedAt, now, ttl) && !rankTimestampFresh(c.LastAttemptedAt, now, ttl)
}

func rankTimestampFresh(raw string, now time.Time, ttl time.Duration) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return false
	}
	age := now.UTC().Sub(ts.UTC())
	return age >= -rankMaxClockSkew && age < ttl
}

// Lookup resolves modelID against RankCache.Models using normalized exact match,
// effort-stripped bareModelStem match, and dot-to-dash fallback.
func (c RankCache) Lookup(modelID string) (RankModelSnapshot, bool) {
	if len(c.Models) == 0 {
		return RankModelSnapshot{}, false
	}
	low := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(modelID)), "models/")
	if low == "" {
		return RankModelSnapshot{}, false
	}
	if snap, ok := c.Models[low]; ok {
		return snap, true
	}
	stem, _ := bareModelStem(low)
	if stem != low {
		if snap, ok := c.Models[stem]; ok {
			return snap, true
		}
	}
	if strings.Contains(stem, ".") {
		if snap, ok := c.Models[strings.ReplaceAll(stem, ".", "-")]; ok {
			return snap, true
		}
	}
	return RankModelSnapshot{}, false
}

// ComputeCodingPrior derives a coding-weighted cold-start prior in [0.55, 0.85]
// over available coding components (agentic, terminal, reasoning, coding) when
// at least 2 valid non-null components exist. Missing components are never zero-filled.
func ComputeCodingPrior(components []RankIndexComponent, version string) (prior *float64, count int, source string) {
	seen := make(map[string]bool, len(codingComponentDefaultWeights))
	var weightedSum, weightSum float64
	for _, comp := range components {
		key := strings.ToLower(strings.TrimSpace(comp.Key))
		defWeight, isCoding := codingComponentDefaultWeights[key]
		if !isCoding || seen[key] {
			continue
		}
		score, ok := extractComponentScore(comp.NormalizedScore, comp.RawScore)
		if !ok {
			continue
		}
		w := codingComponentWeight(comp, defWeight)
		seen[key] = true
		weightedSum += w * score
		weightSum += w
		count++
	}
	if count < 2 || weightSum <= 0 || !isFinite(weightSum) || !isFinite(weightedSum) {
		return nil, count, ""
	}
	ratio := weightedSum / weightSum
	if !isFinite(ratio) {
		return nil, count, ""
	}
	p := math.Round(math.Max(0.55, math.Min(0.85, 0.55+0.30*ratio))*10000) / 10000
	if !isFinite(p) {
		return nil, count, ""
	}
	return &p, count, formatCodingPriorSource(version, count)
}

func codingComponentWeight(comp RankIndexComponent, defWeight float64) float64 {
	if comp.Weight != nil && isFinite(*comp.Weight) && *comp.Weight > 0 {
		return *comp.Weight
	}
	return defWeight
}

func formatCodingPriorSource(version string, count int) string {
	ver := rankSafeToken(version, rankMaxVersionBytes)
	prefix := "rank"
	if ver != "" {
		prefix += ":" + ver
	}
	if count < len(codingComponentDefaultWeights) {
		return fmt.Sprintf("%s (%d/%d coding, partial)", prefix, count, len(codingComponentDefaultWeights))
	}
	return fmt.Sprintf("%s (%d/%d coding)", prefix, count, len(codingComponentDefaultWeights))
}

func extractComponentScore(normPtr, rawPtr *float64) (float64, bool) {
	var v float64
	switch {
	case normPtr != nil && isFinite(*normPtr):
		v = *normPtr
	case rawPtr != nil && isFinite(*rawPtr):
		v = *rawPtr
	default:
		return 0, false
	}
	if v < 0 || v > 100 {
		return 0, false
	}
	if v > 1.0 {
		v /= 100.0
	}
	return v, true
}

// ClassifyCostTier maps per-1M input/output USD prices into light, flash, pro, or unknown.
func ClassifyCostTier(inPrice, outPrice *float64) string {
	if !validNonNegFloat(inPrice) || !validNonNegFloat(outPrice) {
		return "unknown"
	}
	in, out := *inPrice, *outPrice
	if in <= 0.5 && out <= 2.0 {
		return "light"
	}
	if in <= 2.0 && out <= 10.0 {
		return "flash"
	}
	return "pro"
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func validNonNegFloat(p *float64) bool { return p != nil && isFinite(*p) && *p >= 0 }

func validRankPrice(p *float64) bool { return validNonNegFloat(p) && *p <= overridesMaxPricePer1M }

func validRankTPS(v float64) bool { return v > 0 && isFinite(v) && v <= overridesMaxTPS }

func validRankLatency(v float64) bool { return v > 0 && isFinite(v) && v <= rankMaxLatencySeconds }

func validRankContextWindow(n int64) bool {
	return n >= overridesMinContextWindow && n <= overridesMaxContextWindow
}

func rankBoundString(s string, maxBytes int) string {
	trimmed := strings.TrimSpace(s)
	if maxBytes <= 0 || trimmed == "" {
		return ""
	}
	return strings.TrimSpace(rankPrintable(trail.TruncateUTF8(trimmed, maxBytes)))
}

func rankSafeToken(raw string, maxBytes int) string {
	trimmed := strings.TrimSpace(raw)
	if maxBytes <= 0 || trimmed == "" || len(trimmed) > maxBytes {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == ':' || c == '+') {
			return ""
		}
	}
	return trimmed
}

func rankBoundETag(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > rankMaxETagBytes {
		return ""
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) {
			return ""
		}
	}
	return trimmed
}

// rankPrintable matches search.Printable / isolate.Printable without importing
// forbidden sibling packages (TestModelsPackageDeps).
func rankPrintable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) {
			return '?'
		}
		return r
	}, s)
}
