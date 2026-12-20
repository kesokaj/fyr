package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/harness"
)

const (
	// OverridesFileName is the user-owned local model metadata overrides file under StateDir.
	OverridesFileName = "models-overrides.json"
	// OverridesMaxBytes bounds models-overrides.json to 64 KiB.
	OverridesMaxBytes = 64 << 10
	// OverridesMaxModels caps the number of model entries in models-overrides.json.
	OverridesMaxModels = 128

	overridesMaxTags          = 16
	overridesMaxSummaryRunes  = 200
	overridesMinContextWindow = 16000
	overridesMaxContextWindow = 10000000
	overridesMaxPricePer1M    = 10000.0
	overridesMaxTPS           = 100000.0
	overridesMinExternalPrior = 0.05
	overridesMaxExternalPrior = 0.95
	overridesMaxJSONDepth     = 8
)

var overrideTagRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ModelOverride holds optional user-owned metadata overrides for one model ID or
// bare model stem. Pointer fields distinguish explicit empty values (such as
// "avoid_for": [] to clear defaults) from omitted fields.
type ModelOverride struct {
	Class            *string   `json:"class,omitempty"`
	Tier             *string   `json:"tier,omitempty"`
	Speed            *string   `json:"speed,omitempty"`
	ContextWindow    *int64    `json:"context_window,omitempty"`
	BestFor          *[]string `json:"best_for,omitempty"`
	AvoidFor         *[]string `json:"avoid_for,omitempty"`
	Summary          *string   `json:"summary,omitempty"`
	InputPricePer1M  *float64  `json:"input_price_per_1m,omitempty"`
	OutputPricePer1M *float64  `json:"output_price_per_1m,omitempty"`
	TokensPerSec     *float64  `json:"tokens_per_sec,omitempty"`
	ExternalPrior    *float64  `json:"external_prior,omitempty"`
}

// Overrides is the parsed contents of ~/.config/fyr/models-overrides.json.
type Overrides struct {
	Models map[string]ModelOverride `json:"models"`
}

// OverridesPath returns <home>/.config/fyr/models-overrides.json.
func OverridesPath(home string) string {
	home = filepath.Clean(strings.TrimSpace(home))
	return filepath.Join(home, harness.StateDir, OverridesFileName)
}

// LoadOverrides strictly reads <home>/.config/fyr/models-overrides.json, failing
// closed on symlinks (including intermediate .config/.config/fyr hops), non-regular
// files, group/world-accessible permissions, oversized payloads, unknown/duplicate
// keys, null values, trailing tokens, or out-of-range fields. A missing state dir
// or missing file returns (Overrides{}, false, nil).
func LoadOverrides(home string) (Overrides, bool, error) {
	if strings.TrimSpace(home) == "" {
		return Overrides{}, false, nil
	}
	root, err := policyOpenStateRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return Overrides{}, false, nil
	}
	if err != nil {
		return Overrides{}, false, err
	}
	defer root.Close()
	data, err := overridesReadBoundedInRoot(root, OverridesPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return Overrides{}, false, nil
	}
	if err != nil {
		return Overrides{}, false, err
	}
	raw, err := overridesDecodeJSON(data)
	if err != nil {
		return Overrides{}, false, err
	}
	norm, err := validateAndNormalizeOverrides(raw)
	if err != nil {
		return Overrides{}, false, err
	}
	return norm, true, nil
}

// Lookup returns the override matching modelID, preferring an exact lowercased
// model ID (without a "models/" prefix) over its bareModelStem fallback.
func (o Overrides) Lookup(modelID string) (ModelOverride, bool) {
	if len(o.Models) == 0 {
		return ModelOverride{}, false
	}
	exact := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(modelID)), "models/")
	if exact == "" {
		return ModelOverride{}, false
	}
	if ov, ok := o.Models[exact]; ok {
		return ov, true
	}
	if stem, hasEffort := bareModelStem(exact); hasEffort && stem != "" {
		if ov, ok := o.Models[stem]; ok {
			return ov, true
		}
	}
	return ModelOverride{}, false
}

func overridesReadBoundedInRoot(root *os.Root, fullPath string) ([]byte, error) {
	f, err := policyOpenRegularInRoot(root, OverridesFileName, fullPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("models overrides %s has insecure permissions %04o (want 0600)", fullPath, perm)
	}
	data, err := io.ReadAll(io.LimitReader(f, OverridesMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > OverridesMaxBytes {
		return nil, fmt.Errorf("models overrides %s exceeds %d bytes", fullPath, OverridesMaxBytes)
	}
	return data, nil
}

func overridesDecodeJSON(data []byte) (Overrides, error) {
	if err := overridesCheckStrictJSON(data); err != nil {
		return Overrides{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var raw Overrides
	if err := dec.Decode(&raw); err != nil {
		return Overrides{}, fmt.Errorf("models overrides decode: %w", err)
	}
	return raw, nil
}

func overridesCheckStrictJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return errors.New("models overrides must be a JSON object")
	}
	if err := overridesWalkStrictObject(dec, 1); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("models overrides has trailing tokens after JSON object")
	}
	return nil
}

func overridesWalkStrictObject(dec *json.Decoder, depth int) error {
	seen := map[string]bool{}
	for dec.More() {
		key, err := policyDecodeString(dec, "models overrides key")
		if err != nil {
			return err
		}
		if (depth == 1 || depth == 3) && !isCanonicalOverrideFieldKey(key) {
			return fmt.Errorf("non-canonical key %q in models overrides", key)
		}
		folded := canonicalFoldKey(key)
		if seen[folded] {
			return fmt.Errorf("duplicate key %q in models overrides", key)
		}
		seen[folded] = true
		vtok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("models overrides value for %q: %w", key, err)
		}
		if err := overridesWalkStrictValue(dec, vtok, depth+1); err != nil {
			return err
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return errors.New("models overrides truncated JSON object")
	}
	return nil
}

func isCanonicalOverrideFieldKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func canonicalFoldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		minR := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < minR {
				minR = f
			}
		}
		b.WriteRune(minR)
	}
	return b.String()
}

func overridesWalkStrictValue(dec *json.Decoder, tok json.Token, depth int) error {
	if depth > overridesMaxJSONDepth {
		return errors.New("models overrides JSON nesting too deep")
	}
	if tok == nil {
		return errors.New("models overrides null values are not allowed")
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		return overridesWalkStrictObject(dec, depth)
	case '[':
		return overridesWalkStrictArray(dec, depth)
	default:
		return fmt.Errorf("models overrides unexpected JSON delimiter %v", delim)
	}
}

func overridesWalkStrictArray(dec *json.Decoder, depth int) error {
	for dec.More() {
		elem, err := dec.Token()
		if err != nil {
			return fmt.Errorf("models overrides array element: %w", err)
		}
		if err := overridesWalkStrictValue(dec, elem, depth+1); err != nil {
			return err
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim(']') {
		return errors.New("models overrides truncated JSON array")
	}
	return nil
}

func validateAndNormalizeOverrides(raw Overrides) (Overrides, error) {
	if len(raw.Models) > OverridesMaxModels {
		return Overrides{}, fmt.Errorf("models overrides defines %d models (max %d)", len(raw.Models), OverridesMaxModels)
	}
	out := make(map[string]ModelOverride, len(raw.Models))
	for rawKey, val := range raw.Models {
		key, err := normalizeOverrideModelKey(rawKey)
		if err != nil {
			return Overrides{}, err
		}
		if _, exists := out[key]; exists {
			return Overrides{}, fmt.Errorf("duplicate model override %q after normalization", key)
		}
		norm, err := validateModelOverride(key, val)
		if err != nil {
			return Overrides{}, err
		}
		out[key] = norm
	}
	return Overrides{Models: out}, nil
}

func normalizeOverrideModelKey(raw string) (string, error) {
	if HasUnsafePolicyRune(raw) {
		return "", errors.New("override model key contains unsafe control characters")
	}
	low := strings.ToLower(strings.TrimSpace(raw))
	low = strings.TrimPrefix(low, "models/")
	if !ModelIDRe.MatchString(low) {
		return "", fmt.Errorf("invalid override model key %q", raw)
	}
	return low, nil
}

func validateModelOverride(modelID string, in ModelOverride) (ModelOverride, error) {
	var out ModelOverride
	if err := validateOverrideTextFields(modelID, in, &out); err != nil {
		return ModelOverride{}, err
	}
	if err := validateOverrideNumFields(modelID, in, &out); err != nil {
		return ModelOverride{}, err
	}
	return out, nil
}

func validateOverrideTextFields(modelID string, in ModelOverride, out *ModelOverride) error {
	var err error
	if out.Class, err = validateOverrideEnum(modelID, "class", in.Class, "frontier", "fast", "light", "unknown"); err != nil {
		return err
	}
	if out.Tier, err = validateOverrideEnum(modelID, "tier", in.Tier, "pro", "flash", "light", "unknown"); err != nil {
		return err
	}
	if err = reconcileOverrideClassTier(modelID, out); err != nil {
		return err
	}
	if out.Speed, err = validateOverrideEnum(modelID, "speed", in.Speed, "fast", "balanced", "deep"); err != nil {
		return err
	}
	if out.BestFor, err = validateOverrideTags(modelID, "best_for", in.BestFor); err != nil {
		return err
	}
	if out.AvoidFor, err = validateOverrideTags(modelID, "avoid_for", in.AvoidFor); err != nil {
		return err
	}
	out.Summary, err = validateOverrideSummary(modelID, in.Summary)
	return err
}

func reconcileOverrideClassTier(modelID string, out *ModelOverride) error {
	if out.Tier == nil {
		return nil
	}
	fromTier := NormalizeModelClass("", *out.Tier)
	if out.Class != nil && *out.Class != fromTier {
		return fmt.Errorf("override %s has conflicting class %q and legacy tier %q (maps to %q)", modelID, *out.Class, *out.Tier, fromTier)
	}
	if out.Class == nil {
		out.Class = &fromTier
	}
	return nil
}

func validateOverrideNumFields(modelID string, in ModelOverride, out *ModelOverride) error {
	if in.ContextWindow != nil {
		v := *in.ContextWindow
		if v < overridesMinContextWindow || v > overridesMaxContextWindow {
			return fmt.Errorf("override %s.context_window = %d out of range [%d..%d]", modelID, v, overridesMinContextWindow, overridesMaxContextWindow)
		}
		out.ContextWindow = &v
	}
	specs := []struct {
		name   string
		in     *float64
		dst    **float64
		lo, hi float64
	}{
		{"input_price_per_1m", in.InputPricePer1M, &out.InputPricePer1M, 0, overridesMaxPricePer1M},
		{"output_price_per_1m", in.OutputPricePer1M, &out.OutputPricePer1M, 0, overridesMaxPricePer1M},
		{"tokens_per_sec", in.TokensPerSec, &out.TokensPerSec, 0, overridesMaxTPS},
		{"external_prior", in.ExternalPrior, &out.ExternalPrior, overridesMinExternalPrior, overridesMaxExternalPrior},
	}
	for _, s := range specs {
		if s.in == nil {
			continue
		}
		v := *s.in
		if math.IsNaN(v) || math.IsInf(v, 0) || v < s.lo || v > s.hi {
			return fmt.Errorf("override %s.%s = %v out of finite range [%g..%g]", modelID, s.name, v, s.lo, s.hi)
		}
		if v == 0 {
			v = 0
		}
		*s.dst = &v
	}
	return nil
}

func validateOverrideEnum(modelID, field string, ptr *string, allowed ...string) (*string, error) {
	if ptr == nil {
		return nil, nil
	}
	if HasUnsafePolicyRune(*ptr) {
		return nil, fmt.Errorf("override %s.%s contains unsafe control characters", modelID, field)
	}
	norm := strings.ToLower(strings.TrimSpace(*ptr))
	if !slices.Contains(allowed, norm) {
		return nil, fmt.Errorf("override %s.%s = %q (want one of %s)", modelID, field, *ptr, strings.Join(allowed, ", "))
	}
	return &norm, nil
}

func validateOverrideTags(modelID, field string, ptr *[]string) (*[]string, error) {
	if ptr == nil {
		return nil, nil
	}
	if len(*ptr) > overridesMaxTags {
		return nil, fmt.Errorf("override %s.%s has %d tags (max %d)", modelID, field, len(*ptr), overridesMaxTags)
	}
	out := make([]string, 0, len(*ptr))
	seen := make(map[string]bool, len(*ptr))
	for _, raw := range *ptr {
		if HasUnsafePolicyRune(raw) {
			return nil, fmt.Errorf("override %s.%s tag contains unsafe control characters", modelID, field)
		}
		tag := strings.ToLower(strings.TrimSpace(raw))
		if !overrideTagRe.MatchString(tag) {
			return nil, fmt.Errorf("override %s.%s invalid tag %q", modelID, field, raw)
		}
		if !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return &out, nil
}

func validateOverrideSummary(modelID string, ptr *string) (*string, error) {
	if ptr == nil {
		return nil, nil
	}
	raw := *ptr
	if !utf8.ValidString(raw) || HasUnsafePolicyRune(raw) {
		return nil, fmt.Errorf("override %s.summary contains invalid UTF-8 or control characters", modelID)
	}
	if utf8.RuneCountInString(raw) > overridesMaxSummaryRunes {
		return nil, fmt.Errorf("override %s.summary exceeds %d runes", modelID, overridesMaxSummaryRunes)
	}
	trimmed := strings.TrimSpace(raw)
	return &trimmed, nil
}
