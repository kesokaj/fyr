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

// LoadRankCache reads <home>/.config/fyr/models-rank-cache.json if present,
// refusing symlinks, non-regular files, and payloads exceeding 4 MiB.
func LoadRankCache(home string) (RankCache, bool, error) {
	if strings.TrimSpace(home) == "" {
		return RankCache{}, false, nil
	}
	home = filepath.Clean(strings.TrimSpace(home))
	if err := CheckHomeDir(home); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return RankCache{}, false, err
	}
	p := RankCachePath(home)
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return RankCache{}, false, nil
	}
	if err != nil {
		return RankCache{}, false, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return RankCache{}, false, fmt.Errorf("rank cache %s is not a regular file", p)
	}
	if st.Size() > RankFeedMaxBodyBytes {
		return RankCache{}, false, fmt.Errorf("rank cache %s exceeds 4 MiB", p)
	}
	data, err := readRankCacheFile(p, st, RankFeedMaxBodyBytes)
	if err != nil {
		return RankCache{}, false, err
	}
	var cache RankCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return RankCache{}, false, err
	}
	return cache, true, nil
}

func readRankCacheFile(path string, lstatInfo os.FileInfo, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lstatInfo, fi) {
		return nil, fmt.Errorf("rank cache %s changed or is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("rank cache %s exceeds %d bytes", path, maxBytes)
	}
	return data, nil
}

// SaveRankCache writes c atomically (0600) to <home>/.config/fyr/models-rank-cache.json,
// refusing symlinks on home, state directories, and target file.
func SaveRankCache(home string, c RankCache) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("save rank cache: empty home")
	}
	home = filepath.Clean(strings.TrimSpace(home))
	if err := ensureHomeDirSafe(home); err != nil {
		return err
	}
	target := RankCachePath(home)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing non-directory state path %s", dir)
	}
	if st, err := os.Lstat(target); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink %s", target)
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular %s", target)
		}
	}
	if c.SchemaVersion == 0 {
		c.SchemaVersion = rankCacheSchemaVersion
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, RankCacheFileName+".*.tmp")
	if err != nil {
		return err
	}
	return writeTempAndRename(tmp, data, target)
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
		w := defWeight
		if comp.Weight != nil && isFinite(*comp.Weight) && *comp.Weight > 0 {
			w = *comp.Weight
		}
		seen[key] = true
		weightedSum += w * score
		weightSum += w
		count++
	}
	if count < 2 || weightSum <= 0 {
		return nil, count, ""
	}
	p := math.Round(math.Max(0.55, math.Min(0.85, 0.55+0.30*(weightedSum/weightSum)))*10000) / 10000
	ver := strings.TrimSpace(rankPrintable(version))
	prefix := "rank"
	if ver != "" {
		prefix += ":" + ver
	}
	if count < len(codingComponentDefaultWeights) {
		source = fmt.Sprintf("%s (%d/%d coding, partial)", prefix, count, len(codingComponentDefaultWeights))
	} else {
		source = fmt.Sprintf("%s (%d/%d coding)", prefix, count, len(codingComponentDefaultWeights))
	}
	return &p, count, source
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

func validPosFloat(p *float64) bool { return p != nil && isFinite(*p) && *p > 0 }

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
