package models

import (
	"errors"
	"strings"
	"testing"
)

func TestPolicyEvaluateModel(t *testing.T) {
	t.Parallel()

	t.Run("IsTierAlias", func(t *testing.T) {
		for _, id := range []string{"pro", "PRO", "flash", "flash_lite", "flash-lite", "auto", "inherit", "models/pro", "models/ pro", "  Flash  "} {
			if !IsTierAlias(id) {
				t.Errorf("IsTierAlias(%q) = false, want true", id)
			}
		}
		for _, id := range []string{"", "gemini-4-neon-high", "gemini-3.8-flash-medium", "claude-opus-5-5-high", "pro-max"} {
			if IsTierAlias(id) {
				t.Errorf("IsTierAlias(%q) = true, want false", id)
			}
		}
	})

	strictGemini4 := Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-1*", "gemini-2*", "gemini-3*", "gemini-4-neon-low"},
		AllowedModels:    []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		FailoverPolicy:   "warn", // warn must NEVER bypass EvaluateModel
		DiversityMode:    "cross_subfamily",
	}

	cases := []struct {
		name      string
		pol       Policy
		id        string
		mode      ModelUsageMode
		wantAllow bool
		wantRule  string
		wantMatch string
	}{
		// Rule 1: empty / control chars
		{"empty_string", strictGemini4, "", ModeHeadless, false, "empty", ""},
		{"whitespace_only", strictGemini4, "   ", ModeHeadless, false, "empty", ""},
		{"models_prefix_only", strictGemini4, "models/", ModeHeadless, false, "empty", ""},
		{"models_prefix_whitespace_only", strictGemini4, "models/   ", ModeHeadless, false, "empty", ""},
		{"newline_control", strictGemini4, "gemini-4-neon-high\n", ModeHeadless, false, "empty", ""},
		{"nul_control", strictGemini4, "gemini-4\x00neon-high", ModeHeadless, false, "empty", ""},
		{"esc_control", strictGemini4, "gemini-4\x1b[31m", ModeHeadless, false, "empty", ""},

		// Rule 2: tier aliases (denied even when AllowedModels is "*")
		{"alias_pro", Policy{AllowedModels: []string{"*"}, FailoverPolicy: "warn"}, "pro", ModeHeadless, false, "tier_alias", "pro"},
		{"alias_flash", strictGemini4, "flash", ModeHeadless, false, "tier_alias", "flash"},
		{"alias_flash_lite", strictGemini4, "flash_lite", ModeHeadless, false, "tier_alias", "flash_lite"},
		{"alias_flash_dash", strictGemini4, "flash-lite", ModeInteractive, false, "tier_alias", "flash-lite"},
		{"alias_auto", strictGemini4, "AUTO", ModeInteractive, false, "tier_alias", "auto"},
		{"alias_inherit", strictGemini4, "inherit", ModeHeadless, false, "tier_alias", "inherit"},
		{"alias_models_prefix", strictGemini4, "models/pro", ModeHeadless, false, "tier_alias", "pro"},
		{"alias_models_prefix_space", strictGemini4, "models/ pro", ModeHeadless, false, "tier_alias", "pro"},

		// Rule 3: interactive_only (headless denied, interactive allowed if permitted)
		{"orchestrator_headless", strictGemini4, "gemini-pro-orchestrator-neon", ModeHeadless, false, "interactive_only", "orchestrator"},
		{"orchestrator_base_headless", strictGemini4, "gemini-pro-orchestrator", ModeHeadless, false, "interactive_only", "orchestrator"},
		{"orchestrator_interactive_allowed", strictGemini4, "gemini-pro-orchestrator-neon", ModeInteractive, true, "", "gemini-pro-orchestrator*"},
		{"orchestrator_argon_interactive_allowed", strictGemini4, "gemini-pro-orchestrator-argon", ModeInteractive, true, "", "gemini-pro-orchestrator*"},
		{"orchestrator_interactive_blocked_by_family", Policy{DisabledFamilies: []string{"gemini"}, AllowedModels: []string{"gemini-pro-orchestrator*"}}, "gemini-pro-orchestrator-neon", ModeInteractive, false, "disabled_family", "gemini"},

		// Rule 4: disabled_family beats allowed_models
		{"disabled_family_anthropic", strictGemini4, "claude-opus-5-5-high", ModeHeadless, false, "disabled_family", "anthropic"},
		{"disabled_family_beats_allow", Policy{DisabledFamilies: []string{"anthropic"}, AllowedModels: []string{"claude-*"}, FailoverPolicy: "warn"}, "claude-opus-5-5-high", ModeHeadless, false, "disabled_family", "anthropic"},
		{"disabled_family_other", strictGemini4, "gpt-5-high", ModeHeadless, false, "disabled_family", "other"},

		// Rule 5: disabled_model beats allowed_models, supports globs + models/ prefix + case-insensitive
		{"disabled_model_glob_gemini3", strictGemini4, "gemini-3.1-pro-low", ModeHeadless, false, "disabled_model", "gemini-3*"},
		{"disabled_model_glob_flash", strictGemini4, "models/Gemini-3.8-Flash-Medium", ModeHeadless, false, "disabled_model", "gemini-3*"},
		{"disabled_model_glob_space_after_models_prefix", Policy{DisabledModels: []string{"gemini-3*"}}, "models/ gemini-3.8-flash-medium", ModeHeadless, false, "disabled_model", "gemini-3*"},
		{"disabled_model_glob_nbsp_after_models_prefix", Policy{DisabledModels: []string{"gemini-3*"}}, "models/\u00a0gemini-3.8-flash-medium", ModeHeadless, false, "disabled_model", "gemini-3*"},
		{"disabled_model_beats_allow", strictGemini4, "gemini-4-neon-low", ModeHeadless, false, "disabled_model", "gemini-4-neon-low"},
		{"disabled_model_qmark", Policy{DisabledModels: []string{"gemini-?-flash-*"}, AllowedModels: []string{"*"}}, "gemini-3-flash-high", ModeHeadless, false, "disabled_model", "gemini-?-flash-*"},

		// Rule 6: not_allowed when AllowedModels non-empty
		{"not_allowed_gemini5", strictGemini4, "gemini-5-alpha-high", ModeHeadless, false, "not_allowed", ""},
		{"not_allowed_claude_no_disabled_fam", Policy{AllowedModels: []string{"gemini-4-*"}}, "claude-opus-5-5-high", ModeHeadless, false, "not_allowed", ""},

		// Rule 1b: slash after single models/ prefix (prevents path.Match * bypass)
		{"slash_double_models_prefix", strictGemini4, "models/models/claude-opus-5-5-high", ModeHeadless, false, "invalid_model", ""},
		{"slash_double_models_prefix_space", strictGemini4, "models/ models/gemini-3.8-flash-medium", ModeHeadless, false, "invalid_model", ""},
		{"slash_publisher_prefix", Policy{DisabledModels: []string{"claude-*"}}, "publishers/anthropic/models/claude-opus-5-5-high", ModeHeadless, false, "invalid_model", ""},

		// Rule 7: allow (with allowlist and with unrestricted default policy)
		{"allow_gemini4_neon", strictGemini4, "gemini-4-neon-xhigh", ModeHeadless, true, "", "gemini-4-*"},
		{"allow_gemini4_models_prefix_case", strictGemini4, "models/Gemini-4-Hydrogen-High", ModeHeadless, true, "", "gemini-4-*"},
		{"allow_default_policy", DefaultPolicy(), "claude-opus-5-5-high", ModeHeadless, true, "", ""},
		{"allow_default_interactive_orch", DefaultPolicy(), "gemini-pro-orchestrator-neon", ModeInteractive, true, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := tc.pol.EvaluateModel(tc.id, tc.mode)
			if dec.Allowed != tc.wantAllow || dec.Rule != tc.wantRule || dec.MatchedBy != tc.wantMatch {
				t.Errorf("EvaluateModel(%q, %v) = %+v, want allowed=%v rule=%q matched_by=%q",
					tc.id, tc.mode, dec, tc.wantAllow, tc.wantRule, tc.wantMatch)
			}
			if !tc.wantAllow {
				if dec.Reason == "" {
					t.Errorf("EvaluateModel(%q) denied with empty Reason", tc.id)
				}
				if err := dec.Err(); !errors.Is(err, ErrPolicyBlocked) || !strings.Contains(err.Error(), tc.wantRule) {
					t.Errorf("dec.Err() = %v, want ErrPolicyBlocked mentioning %q", err, tc.wantRule)
				}
			} else if dec.Err() != nil {
				t.Errorf("allowed decision returned non-nil Err(): %v", dec.Err())
			}
		})
	}

	t.Run("ResolveCatalogModelID", func(t *testing.T) {
		cat := Catalog{
			Entries: []CatalogEntry{
				{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic"},
				{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (xHigh)", Family: "gemini"},
			},
		}
		if got := ResolveCatalogModelID(cat, "Claude Opus 5.5 (High)"); got != "claude-opus-5-5-high" {
			t.Errorf("display name resolve = %q, want claude-opus-5-5-high", got)
		}
		if got := ResolveCatalogModelID(cat, "claude opus 5.5 (high)"); got != "claude-opus-5-5-high" {
			t.Errorf("case-insensitive display name resolve = %q, want claude-opus-5-5-high", got)
		}
		if got := ResolveCatalogModelID(cat, "models/Gemini-4-Neon-XHigh"); got != "gemini-4-neon-xhigh" {
			t.Errorf("id resolve = %q, want gemini-4-neon-xhigh", got)
		}
		if got := ResolveCatalogModelID(cat, "models/ Gemini-4-Neon-XHigh"); got != "gemini-4-neon-xhigh" {
			t.Errorf("id resolve with space after models/ = %q, want gemini-4-neon-xhigh", got)
		}
		if got := ResolveCatalogModelID(cat, "pro"); got != "pro" {
			t.Errorf("unknown passthrough = %q, want pro", got)
		}
		if got := ResolveCatalogModelID(cat, "gemini-4\x00"); got != "gemini-4\x00" {
			t.Errorf("control char passthrough = %q, want raw", got)
		}
		dec := strictGemini4.EvaluateModel(ResolveCatalogModelID(cat, "Claude Opus 5.5 (High)"), ModeHeadless)
		if dec.Allowed || dec.Rule != "disabled_family" || dec.Model != "claude-opus-5-5-high" {
			t.Errorf("display name -> EvaluateModel = %+v, want disabled_family for claude-opus-5-5-high", dec)
		}
	})

	t.Run("control and bidi characters clear Model and sanitize FormatPolicyCheckText", func(t *testing.T) {
		for _, bad := range []string{"\x1b[31mgemini-4-neon-high", "gemini-4\x07-high", "gemini-4\u202ehigh", "gemini-4\r\nhigh"} {
			dec := strictGemini4.EvaluateModel(bad, ModeHeadless)
			if dec.Allowed || dec.Rule != "empty" || dec.Model != "" {
				t.Errorf("EvaluateModel(%q) = %+v, want denied rule=empty with empty Model", bad, dec)
			}
			txt := FormatPolicyCheckText(dec, ModeHeadless)
			if strings.ContainsAny(txt, "\x1b\x07\r\u202e") || !strings.Contains(txt, "BLOCK <empty>") {
				t.Errorf("FormatPolicyCheckText(%q) leaked control/bidi or bad label: %q", bad, txt)
			}
		}
		// Defense in depth: even a hand-crafted ModelPolicyDecision with raw control/bidi chars is sanitized.
		rawTxt := FormatPolicyCheckText(ModelPolicyDecision{
			Allowed:   false,
			Model:     "bad\x1b[31m\u202emodel",
			Rule:      "r\x07",
			MatchedBy: "m\u202e",
			Reason:    "evil\x1b]0;title\x07reason",
		}, ModeHeadless)
		if strings.ContainsAny(rawTxt, "\x1b\x07\u202e") {
			t.Errorf("FormatPolicyCheckText leaked raw control/bidi chars: %q", rawTxt)
		}
	})
}
