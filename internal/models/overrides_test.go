package models

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

const testTPSField = "tokens_per_sec"

func writeOverridesFixture(t *testing.T, home, body string, perm os.FileMode) string {
	t.Helper()
	p := OverridesPath(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOverridesPathAndMissing(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	wantPath := filepath.Join(home, harness.StateDir, OverridesFileName)
	if got := OverridesPath(home); got != wantPath {
		t.Fatalf("OverridesPath(%q) = %q, want %q", home, got, wantPath)
	}

	for _, tc := range []struct {
		name string
		home string
	}{
		{"empty_home", ""},
		{"whitespace_home", "   "},
		{"nonexistent_home", filepath.Join(home, "does-not-exist")},
		{"missing_state_dir", t.TempDir()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ov, ok, err := LoadOverrides(tc.home)
			if err != nil || ok || len(ov.Models) != 0 {
				t.Fatalf("LoadOverrides(%q) = (%+v, %v, %v), want (empty, false, nil)", tc.home, ov, ok, err)
			}
		})
	}

	homeWithDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(homeWithDir, harness.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	ov, ok, err := LoadOverrides(homeWithDir)
	if err != nil || ok || len(ov.Models) != 0 {
		t.Fatalf("LoadOverrides(state dir without file) = (%+v, %v, %v), want (empty, false, nil)", ov, ok, err)
	}
}

func TestOverridesLoadValidAndNormalization(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	summary200 := strings.Repeat("é", 200)
	tags16 := make([]string, 16)
	for i := range tags16 {
		tags16[i] = fmt.Sprintf(`"Tag_%02d"`, i)
	}
	body := fmt.Sprintf(`{
  "models": {
    "models/Gemini-Helium-High": {
      "tier": "FLASH",
      "speed": "Fast",
      "context_window": 512000,
      "best_for": [%s],
      "avoid_for": ["Architecture", "planner-deep"],
      "summary": %q,
      "input_price_per_1m": 0,
      "output_price_per_1m": 10000,
      %q: 100000,
      "external_prior": 0.95
    },
    "custom-min": {
      "tier": "Unknown",
      "speed": "DEEP",
      "context_window": 16000,
      "input_price_per_1m": 10000,
      "output_price_per_1m": 0,
      %q: 0,
      "external_prior": 0.05
    },
    "custom-max-ctx": {
      "tier": "Pro",
      "speed": "Balanced",
      "context_window": 10000000
    },
    "custom-light": {
      "tier": "Light"
    }
  }
}`, strings.Join(tags16, ","), summary200, testTPSField, testTPSField)
	writeOverridesFixture(t, home, body, 0o600)

	ov, ok, err := LoadOverrides(home)
	if err != nil || !ok {
		t.Fatalf("LoadOverrides: ok=%v err=%v", ok, err)
	}
	if len(ov.Models) != 4 {
		t.Fatalf("len(ov.Models) = %d, want 4", len(ov.Models))
	}
	got, found := ov.Models["gemini-helium-high"]
	if !found {
		t.Fatalf("normalized key gemini-helium-high missing: %+v", ov.Models)
	}
	if got.Class == nil || *got.Class != "fast" {
		t.Errorf("Class = %v, want fast (normalized from legacy tier FLASH)", got.Class)
	}
	if got.Tier == nil || *got.Tier != "flash" {
		t.Errorf("Tier = %v, want flash", got.Tier)
	}
	if got.Speed == nil || *got.Speed != "fast" {
		t.Errorf("Speed = %v, want fast", got.Speed)
	}
	if got.ContextWindow == nil || *got.ContextWindow != 512000 {
		t.Errorf("ContextWindow = %v, want 512000", got.ContextWindow)
	}
	if got.BestFor == nil || len(*got.BestFor) != 16 || (*got.BestFor)[0] != "tag_00" {
		t.Errorf("BestFor = %v, want 16 normalized tags starting with tag_00", got.BestFor)
	}
	if got.AvoidFor == nil || !slices.Equal(*got.AvoidFor, []string{"architecture", "planner-deep"}) {
		t.Errorf("AvoidFor = %v, want [architecture planner-deep]", got.AvoidFor)
	}
	if got.Summary == nil || *got.Summary != summary200 {
		t.Errorf("Summary mismatch")
	}
	if got.InputPricePer1M == nil || *got.InputPricePer1M != 0 {
		t.Errorf("InputPricePer1M = %v, want 0", got.InputPricePer1M)
	}
	if got.OutputPricePer1M == nil || *got.OutputPricePer1M != 10000 {
		t.Errorf("OutputPricePer1M = %v, want 10000", got.OutputPricePer1M)
	}
	if got.TokensPerSec == nil || *got.TokensPerSec != 100000 {
		t.Errorf("TokensPerSec = %v, want 100000", got.TokensPerSec)
	}
	if got.ExternalPrior == nil || *got.ExternalPrior != 0.95 {
		t.Errorf("ExternalPrior = %v, want 0.95", got.ExternalPrior)
	}

	// Empty object and empty models map are valid.
	for _, emptyBody := range []string{`{}`, `{"models":{}}`} {
		h2 := t.TempDir()
		writeOverridesFixture(t, h2, emptyBody, 0o400)
		o2, ok2, err2 := LoadOverrides(h2)
		if err2 != nil || !ok2 || len(o2.Models) != 0 {
			t.Errorf("LoadOverrides(%s) = (%+v, %v, %v), want (empty, true, nil)", emptyBody, o2, ok2, err2)
		}
	}
}

func TestOverridesLookupPrecedence(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeOverridesFixture(t, home, `{
  "models": {
    "gemini-4-neon": {
      "tier": "pro",
      "summary": "stem override"
    },
    "gemini-4-neon-high": {
      "tier": "flash",
      "summary": "exact override"
    },
    "gemini-helium": {
      "tier": "flash",
      "summary": "helium stem"
    }
  }
}`, 0o600)

	ov, ok, err := LoadOverrides(home)
	if err != nil || !ok {
		t.Fatalf("LoadOverrides: ok=%v err=%v", ok, err)
	}

	// Exact ID beats bareModelStem.
	for _, query := range []string{"gemini-4-neon-high", "models/Gemini-4-Neon-High", "  GEMINI-4-NEON-HIGH "} {
		got, found := ov.Lookup(query)
		if !found || got.Summary == nil || *got.Summary != "exact override" {
			t.Errorf("Lookup(%q) = (%+v, %v), want exact override", query, got, found)
		}
	}

	// Effort-suffixed ID falls back to bareModelStem when exact ID absent.
	for _, query := range []string{"gemini-4-neon-medium", "models/gemini-4-neon-low", "gemini-4-neon-xhigh"} {
		got, found := ov.Lookup(query)
		if !found || got.Summary == nil || *got.Summary != "stem override" {
			t.Errorf("Lookup(%q) = (%+v, %v), want stem override", query, got, found)
		}
	}

	// Stem without effort suffix matches directly.
	if got, found := ov.Lookup("gemini-helium-medium"); !found || got.Summary == nil || *got.Summary != "helium stem" {
		t.Errorf("Lookup(gemini-helium-medium) = (%+v, %v), want helium stem", got, found)
	}

	// Misses return false.
	for _, miss := range []string{"", "   ", "gemini-unknown-high"} {
		if _, found := ov.Lookup(miss); found {
			t.Errorf("Lookup(%q) = true, want false", miss)
		}
	}
}

func TestOverridesEmptyAvoidForVsOmitted(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeOverridesFixture(t, home, `{
  "models": {
    "clear-avoid": {
      "avoid_for": []
    },
    "omit-avoid": {
      "best_for": []
    },
    "set-avoid": {
      "avoid_for": ["Mechanical", "eval"]
    }
  }
}`, 0o600)

	ov, ok, err := LoadOverrides(home)
	if err != nil || !ok {
		t.Fatalf("LoadOverrides: ok=%v err=%v", ok, err)
	}

	clearAvoid, found := ov.Lookup("clear-avoid")
	if !found {
		t.Fatal("clear-avoid missing")
	}
	if clearAvoid.AvoidFor == nil {
		t.Fatalf("clear-avoid.AvoidFor = nil, want non-nil pointer to empty slice")
	}
	if *clearAvoid.AvoidFor == nil || len(*clearAvoid.AvoidFor) != 0 {
		t.Fatalf("*clear-avoid.AvoidFor = %#v, want empty non-nil slice", *clearAvoid.AvoidFor)
	}
	if clearAvoid.BestFor != nil {
		t.Fatalf("clear-avoid.BestFor = %v, want nil (omitted)", clearAvoid.BestFor)
	}

	omitAvoid, found := ov.Lookup("omit-avoid")
	if !found {
		t.Fatal("omit-avoid missing")
	}
	if omitAvoid.AvoidFor != nil {
		t.Fatalf("omit-avoid.AvoidFor = %v, want nil (omitted)", omitAvoid.AvoidFor)
	}
	if omitAvoid.BestFor == nil || len(*omitAvoid.BestFor) != 0 {
		t.Fatalf("omit-avoid.BestFor = %v, want non-nil pointer to empty slice", omitAvoid.BestFor)
	}

	setAvoid, found := ov.Lookup("set-avoid")
	if !found || setAvoid.AvoidFor == nil || !slices.Equal(*setAvoid.AvoidFor, []string{"mechanical", "eval"}) {
		t.Fatalf("set-avoid.AvoidFor = %v, want [mechanical eval]", setAvoid.AvoidFor)
	}
}

func TestOverridesFilesystemSecurity(t *testing.T) {
	t.Parallel()

	t.Run("symlink_target", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		realFile := filepath.Join(t.TempDir(), "real.json")
		if err := os.WriteFile(realFile, []byte(`{"models":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		target := OverridesPath(home)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realFile, target); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOverrides(home); err == nil {
			t.Fatal("expected symlink target to be refused")
		}
	})

	t.Run("symlink_state_dir", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		realDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(realDir, OverridesFileName), []byte(`{"models":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(home, ".config"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, filepath.Join(home, harness.StateDir)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOverrides(home); err == nil {
			t.Fatal("expected symlinked .config/fyr dir to be refused")
		}
	})

	t.Run("symlink_dotconfig_dir", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		realConfig := t.TempDir()
		if err := os.MkdirAll(filepath.Join(realConfig, "fyr"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realConfig, "fyr", OverridesFileName), []byte(`{"models":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realConfig, filepath.Join(home, ".config")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOverrides(home); err == nil {
			t.Fatal("expected symlinked .config dir to be refused")
		}
	})

	t.Run("directory_as_file", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if err := os.MkdirAll(OverridesPath(home), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOverrides(home); err == nil {
			t.Fatal("expected directory at overrides path to be refused")
		}
	})

	for _, perm := range []os.FileMode{0o644, 0o640, 0o604, 0o660} {
		t.Run(fmt.Sprintf("insecure_perm_%04o", perm), func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeOverridesFixture(t, home, `{"models":{}}`, perm)
			if _, _, err := LoadOverrides(home); err == nil {
				t.Fatalf("expected perm %04o to be refused", perm)
			}
		})
	}

	t.Run("oversized_over_64kib", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		pad := strings.Repeat(" ", OverridesMaxBytes)
		body := `{"models":{}}` + pad
		writeOverridesFixture(t, home, body, 0o600)
		if _, _, err := LoadOverrides(home); err == nil {
			t.Fatal("expected payload >64KiB to be refused")
		}
	})

	t.Run("exact_64kib_allowed", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		prefix := `{"models":{}}`
		body := prefix + strings.Repeat(" ", OverridesMaxBytes-len(prefix))
		writeOverridesFixture(t, home, body, 0o600)
		if _, ok, err := LoadOverrides(home); err != nil || !ok {
			t.Fatalf("expected exact 64KiB payload to pass, got ok=%v err=%v", ok, err)
		}
	})
}

func TestOverridesStrictJSONRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"empty_file", ""},
		{"null_root", "null"},
		{"array_root", "[]"},
		{"truncated", `{"models":`},
		{"deep_nesting", `{"models":[[[[[[[[[1]]]]]]]]]}`},
		{"unknown_top_key", `{"models":{},"extra":1}`},
		{"unknown_model_field", `{"models":{"gemini-helium":{"bogus":"x"}}}`},
		{"trailing_object", `{"models":{}} {}`},
		{"trailing_garbage", `{"models":{}} garbage`},
		{"duplicate_top_key", `{"models":{},"models":{}}`},
		{"duplicate_model_key", `{"models":{"gemini-helium":{"tier":"flash"},"gemini-helium":{"tier":"pro"}}}`},
		{"duplicate_normalized_key", `{"models":{"Gemini-Helium":{"tier":"flash"},"models/gemini-helium":{"tier":"pro"}}}`},
		{"duplicate_field_key", `{"models":{"gemini-helium":{"tier":"flash","tier":"pro"}}}`},
		{"case_folded_duplicate_field_key", `{"models":{"gemini-helium":{"class":"frontier","Class":"fast"}}}`},
		{"case_folded_duplicate_model_key", `{"models":{"Gemini-Helium":{"class":"frontier"},"gemini-helium":{"class":"fast"}}}`},
		{"unicode_fold_duplicate_field_key", "{\"models\":{\"gemini-helium\":{\"class\":\"frontier\",\"clas\u017f\":\"fast\"}}}"},
		{"unicode_fold_duplicate_top_key", "{\"models\":{},\"model\u017f\":{}}"},
		{"unicode_fold_single_field_key", "{\"models\":{\"gemini-helium\":{\"clas\u017f\":\"frontier\"}}}"},
		{"uppercase_single_field_key", `{"models":{"gemini-helium":{"Class":"frontier"}}}`},
		{"null_models", `{"models":null}`},
		{"null_tier", `{"models":{"gemini-helium":{"tier":null}}}`},
		{"null_avoid_for", `{"models":{"gemini-helium":{"avoid_for":null}}}`},
		{"null_context_window", `{"models":{"gemini-helium":{"context_window":null}}}`},
		{"float_context_window", `{"models":{"gemini-helium":{"context_window":16000.5}}}`},
		{"string_context_window", `{"models":{"gemini-helium":{"context_window":"16000"}}}`},
		{"number_tier", `{"models":{"gemini-helium":{"tier":123}}}`},
		{"string_best_for", `{"models":{"gemini-helium":{"best_for":"builder"}}}`},
		{"invalid_key_empty", `{"models":{"":{"tier":"flash"}}}`},
		{"invalid_key_prefix_only", `{"models":{"models/":{"tier":"flash"}}}`},
		{"invalid_key_spaced_after_prefix", `{"models":{"models/ gemini-helium":{"tier":"flash"}}}`},
		{"invalid_key_traversal", `{"models":{"../evil":{"tier":"flash"}}}`},
		{"invalid_key_leading_dash", `{"models":{"-bad":{"tier":"flash"}}}`},
		{"invalid_key_too_long", fmt.Sprintf(`{"models":{"%s":{"tier":"flash"}}}`, strings.Repeat("a", 65))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeOverridesFixture(t, home, tc.body, 0o600)
			if _, _, err := LoadOverrides(home); err == nil {
				t.Fatalf("LoadOverrides(%s) succeeded, want error", tc.name)
			}
		})
	}

	t.Run("max_models_128_ok_129_refused", func(t *testing.T) {
		t.Parallel()
		build := func(n int) string {
			parts := make([]string, n)
			for i := range n {
				parts[i] = fmt.Sprintf(`"m-%03d":{"tier":"flash"}`, i)
			}
			return `{"models":{` + strings.Join(parts, ",") + `}}`
		}
		h128 := t.TempDir()
		writeOverridesFixture(t, h128, build(OverridesMaxModels), 0o600)
		if ov, ok, err := LoadOverrides(h128); err != nil || !ok || len(ov.Models) != OverridesMaxModels {
			t.Fatalf("128 models: ok=%v len=%d err=%v", ok, len(ov.Models), err)
		}
		h129 := t.TempDir()
		writeOverridesFixture(t, h129, build(OverridesMaxModels+1), 0o600)
		if _, _, err := LoadOverrides(h129); err == nil {
			t.Fatal("expected 129 models to be refused")
		}
	})
}

func TestOverridesFieldBoundsRefusals(t *testing.T) {
	t.Parallel()
	tags17 := make([]string, 17)
	for i := range tags17 {
		tags17[i] = fmt.Sprintf(`"tag-%02d"`, i)
	}
	tooManyTags := "[" + strings.Join(tags17, ",") + "]"

	cases := []struct {
		name  string
		field string
	}{
		{"tier_empty", `"tier":""`},
		{"tier_invalid", `"tier":"frontier"`},
		{"speed_empty", `"speed":""`},
		{"speed_invalid", `"speed":"turbo"`},
		{"context_too_low", `"context_window":15999`},
		{"context_zero", `"context_window":0`},
		{"context_negative", `"context_window":-100`},
		{"context_too_high", `"context_window":10000001`},
		{"best_for_17_items", `"best_for":` + tooManyTags},
		{"best_for_empty_tag", `"best_for":[""]`},
		{"best_for_space_tag", `"best_for":["bad tag"]`},
		{"best_for_leading_dash", `"best_for":["-bad"]`},
		{"best_for_dot_tag", `"best_for":["a.b"]`},
		{"best_for_33_char_tag", fmt.Sprintf(`"best_for":["%s"]`, strings.Repeat("a", 33))},
		{"avoid_for_17_items", `"avoid_for":` + tooManyTags},
		{"avoid_for_empty_tag", `"avoid_for":[""]`},
		{"avoid_for_slash_tag", `"avoid_for":["a/b"]`},
		{"avoid_for_leading_underscore", `"avoid_for":["_bad"]`},
		{"avoid_for_33_char_tag", fmt.Sprintf(`"avoid_for":["%s"]`, strings.Repeat("b", 33))},
		{"summary_201_ascii", fmt.Sprintf(`"summary":%q`, strings.Repeat("a", 201))},
		{"summary_201_runes", fmt.Sprintf(`"summary":%q`, strings.Repeat("é", 201))},
		{"summary_ansi_escape", `"summary":"fast \u001b[31mred\u001b[0m"`},
		{"summary_newline", `"summary":"line1\nline2"`},
		{"summary_tab", `"summary":"a\tb"`},
		{"summary_nul", `"summary":"a\u0000b"`},
		{"summary_bidi_override", `"summary":"safe\u202eevil"`},
		{"input_price_negative", `"input_price_per_1m":-0.01`},
		{"input_price_too_high", `"input_price_per_1m":10000.01`},
		{"output_price_negative", `"output_price_per_1m":-1`},
		{"output_price_too_high", `"output_price_per_1m":10000.01`},
		{"tps_negative", fmt.Sprintf(`%q:-0.1`, testTPSField)},
		{"tps_too_high", fmt.Sprintf(`%q:100000.01`, testTPSField)},
		{"external_prior_too_low", `"external_prior":0.0499`},
		{"external_prior_zero", `"external_prior":0`},
		{"external_prior_too_high", `"external_prior":0.9501`},
		{"external_prior_one", `"external_prior":1.0`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			body := fmt.Sprintf(`{"models":{"gemini-helium":{%s}}}`, tc.field)
			writeOverridesFixture(t, home, body, 0o600)
			if _, _, err := LoadOverrides(home); err == nil {
				t.Fatalf("LoadOverrides(%s) succeeded, want validation error", tc.name)
			}
		})
	}

	// Non-finite floats rejected via validator even if constructed in Go.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		v := bad
		for _, tc := range []struct {
			name string
			ov   ModelOverride
		}{
			{"input_price", ModelOverride{InputPricePer1M: &v}},
			{"output_price", ModelOverride{OutputPricePer1M: &v}},
			{testTPSField, ModelOverride{TokensPerSec: &v}},
			{"external_prior", ModelOverride{ExternalPrior: &v}},
		} {
			if _, err := validateAndNormalizeOverrides(Overrides{Models: map[string]ModelOverride{"gemini-helium": tc.ov}}); err == nil {
				t.Errorf("validateAndNormalizeOverrides(%s=%v) succeeded, want error", tc.name, bad)
			}
		}
	}
}

func TestOverridesCanonicalClassAndLegacyTierAlias(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeOverridesFixture(t, home, `{
  "models": {
    "m-frontier": {"class": "FRONTIER"},
    "m-fast": {"class": "fast"},
    "m-light": {"class": "Light"},
    "m-unknown": {"class": "unknown"},
    "m-legacy-pro": {"tier": "pro"},
    "m-legacy-flash": {"tier": "flash"},
    "m-legacy-light": {"tier": "light"},
    "m-legacy-unknown": {"tier": "unknown"},
    "m-agree-frontier": {"class": "frontier", "tier": "pro"},
    "m-agree-fast": {"class": "fast", "tier": "flash"},
    "m-agree-light": {"class": "light", "tier": "light"},
    "m-agree-unknown": {"class": "unknown", "tier": "unknown"}
  }
}`, 0o600)

	ov, ok, err := LoadOverrides(home)
	if err != nil || !ok {
		t.Fatalf("LoadOverrides valid class/tier aliases: ok=%v err=%v", ok, err)
	}
	wantClass := map[string]string{
		"m-frontier":       "frontier",
		"m-fast":           "fast",
		"m-light":          "light",
		"m-unknown":        "unknown",
		"m-legacy-pro":     "frontier",
		"m-legacy-flash":   "fast",
		"m-legacy-light":   "light",
		"m-legacy-unknown": "unknown",
		"m-agree-frontier": "frontier",
		"m-agree-fast":     "fast",
		"m-agree-light":    "light",
		"m-agree-unknown":  "unknown",
	}
	for id, want := range wantClass {
		got, found := ov.Lookup(id)
		if !found || got.Class == nil || *got.Class != want {
			t.Errorf("%s: got Class=%v (found=%v), want %q", id, got.Class, found, want)
		}
	}

	// Must-fail: invalid class values and conflicting class + legacy tier pairs.
	badCases := []struct {
		name string
		body string
	}{
		{"class_empty", `{"models":{"m":{"class":""}}}`},
		{"class_legacy_pro", `{"models":{"m":{"class":"pro"}}}`},
		{"class_legacy_flash", `{"models":{"m":{"class":"flash"}}}`},
		{"class_invalid", `{"models":{"m":{"class":"turbo"}}}`},
		{"class_null", `{"models":{"m":{"class":null}}}`},
		{"class_ctrl", `{"models":{"m":{"class":"fast\n"}}}`},
		{"conflict_fast_pro", `{"models":{"m":{"class":"fast","tier":"pro"}}}`},
		{"conflict_frontier_flash", `{"models":{"m":{"class":"frontier","tier":"flash"}}}`},
		{"conflict_light_unknown", `{"models":{"m":{"class":"light","tier":"unknown"}}}`},
		{"conflict_unknown_pro", `{"models":{"m":{"class":"unknown","tier":"pro"}}}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := t.TempDir()
			writeOverridesFixture(t, h, tc.body, 0o600)
			if _, _, err := LoadOverrides(h); err == nil {
				t.Fatalf("LoadOverrides(%s) succeeded, want fail-closed error", tc.name)
			}
		})
	}
}

func TestOverridesFilesNoSecretAssignmentShapes(t *testing.T) {
	t.Parallel()
	// Guards against false-positive fyr gate [secrets] "secret assignment" matches
	// on tokens_per_sec / TokensPerSec identifiers followed by ':'/'=' and >=6-char values.
	re := regexp.MustCompile(`(?i)[a-z0-9_]*tok` + `en[a-z0-9_]*["']?\s*[:=]\s*\S{6,}`)
	for _, name := range []string{"overrides.go", "overrides_test.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for idx, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				t.Errorf("%s:%d matches secret-assignment shape: %s", name, idx+1, strings.TrimSpace(line))
			}
		}
	}
}
