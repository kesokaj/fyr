package models

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
)

// ModelUsageMode distinguishes headless automation from interactive sessions
// when evaluating models-policy.json rules.
type ModelUsageMode int

const (
	// ModeHeadless applies to pick, panel, bench, swarm, workers, judge,
	// check-intent, auto, dream, eval, and continue.
	ModeHeadless ModelUsageMode = iota
	// ModeInteractive applies to PreInvocation interactive session checks.
	ModeInteractive
)

// String returns "headless" or "interactive".
func (m ModelUsageMode) String() string {
	if m == ModeInteractive {
		return "interactive"
	}
	return "headless"
}

// ModelPolicyDecision is the structured outcome of Policy.EvaluateModel.
type ModelPolicyDecision struct {
	Allowed   bool   `json:"allowed"`
	Model     string `json:"model"`
	Rule      string `json:"rule,omitempty"`
	Reason    string `json:"reason,omitempty"`
	MatchedBy string `json:"matched_by,omitempty"`
}

// ErrPolicyBlocked is returned (wrapped) when a model fails policy evaluation.
var ErrPolicyBlocked = errors.New("model blocked by policy")

// Err returns nil when Allowed is true, otherwise an error wrapping ErrPolicyBlocked.
func (d ModelPolicyDecision) Err() error {
	if d.Allowed {
		return nil
	}
	return fmt.Errorf("%w (%s): %s", ErrPolicyBlocked, d.Rule, d.Reason)
}

// IsTierAlias reports whether id is a bare server-side tier or inheritance alias
// ("pro", "flash", "flash_lite", "flash-lite", "auto", or "inherit").
func IsTierAlias(id string) bool {
	switch policyNormalizeModelID(id) {
	case "pro", "flash", "flash_lite", "flash-lite", "auto", "inherit":
		return true
	default:
		return false
	}
}

// RestrictsModels reports whether p restricts eligible models via
// disabled_families, disabled_models, or allowed_models.
func (p Policy) RestrictsModels() bool {
	return len(p.DisabledFamilies) > 0 || len(p.DisabledModels) > 0 || len(p.AllowedModels) > 0
}

// EvaluateModel evaluates modelID against p in strict fail-closed precedence:
//  1. empty / control-char -> "empty"
//  2. bare tier alias -> "tier_alias"
//  3. ModeHeadless && IsInteractiveOnlyID -> "interactive_only"
//  4. policyIDFamily in DisabledFamilies -> "disabled_family"
//  5. path.Match in DisabledModels -> "disabled_model"
//  6. len(AllowedModels) > 0 and no path.Match -> "not_allowed"
//  7. allow
//
// Deny rules always beat allow rules, and FailoverPolicy=="warn" never bypasses.
func (p Policy) EvaluateModel(modelID string, mode ModelUsageMode) ModelPolicyDecision {
	norm := policyNormalizeModelID(modelID)
	if strings.TrimSpace(modelID) == "" || policyHasControlChar(modelID) || norm == "" {
		return ModelPolicyDecision{
			Model:  "",
			Rule:   "empty",
			Reason: "model ID is empty or contains control characters",
		}
	}
	if strings.Contains(norm, "/") {
		return ModelPolicyDecision{
			Model:  norm,
			Rule:   "invalid_model",
			Reason: fmt.Sprintf("model ID %q contains invalid path separator '/'", norm),
		}
	}
	if IsTierAlias(norm) {
		return ModelPolicyDecision{
			Model:     norm,
			Rule:      "tier_alias",
			Reason:    fmt.Sprintf("bare tier alias %q is forbidden; use a concrete model ID", norm),
			MatchedBy: norm,
		}
	}
	if mode == ModeHeadless && IsInteractiveOnlyID(norm) {
		return ModelPolicyDecision{
			Model:     norm,
			Rule:      "interactive_only",
			Reason:    fmt.Sprintf("interactive-only model %q is not allowed in headless mode", norm),
			MatchedBy: "orchestrator",
		}
	}
	return p.policyEvaluateRules(norm)
}

func (p Policy) policyEvaluateRules(norm string) ModelPolicyDecision {
	fam := policyIDFamily(norm)
	for _, df := range p.DisabledFamilies {
		if strings.EqualFold(strings.TrimSpace(df), fam) {
			return ModelPolicyDecision{
				Model:     norm,
				Rule:      "disabled_family",
				Reason:    fmt.Sprintf("model %q belongs to disabled family %q", norm, fam),
				MatchedBy: fam,
			}
		}
	}
	for _, pat := range p.DisabledModels {
		if cleanPat, ok := policyPatternMatch(pat, norm); ok {
			return ModelPolicyDecision{
				Model:     norm,
				Rule:      "disabled_model",
				Reason:    fmt.Sprintf("model %q matches disabled_models pattern %q", norm, cleanPat),
				MatchedBy: cleanPat,
			}
		}
	}
	if len(p.AllowedModels) > 0 {
		for _, pat := range p.AllowedModels {
			if cleanPat, ok := policyPatternMatch(pat, norm); ok {
				return ModelPolicyDecision{Allowed: true, Model: norm, MatchedBy: cleanPat}
			}
		}
		return ModelPolicyDecision{
			Model:  norm,
			Rule:   "not_allowed",
			Reason: fmt.Sprintf("model %q does not match any allowed_models pattern", norm),
		}
	}
	return ModelPolicyDecision{Allowed: true, Model: norm}
}

// ResolveCatalogModelID maps a catalog DisplayName (or case/prefix variant ID)
// to its concrete model ID when present in cat. Unknown or control-char inputs
// are returned unchanged for downstream validation.
func ResolveCatalogModelID(cat Catalog, raw string) string {
	if policyHasControlChar(raw) {
		return raw
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	norm := policyNormalizeModelID(trimmed)
	for _, e := range cat.Entries {
		if strings.EqualFold(e.ID, trimmed) || strings.EqualFold(e.ID, norm) {
			return e.ID
		}
	}
	for _, e := range cat.Entries {
		if disp := strings.TrimSpace(e.DisplayName); disp != "" && strings.EqualFold(disp, trimmed) {
			return e.ID
		}
	}
	return trimmed
}

func policyIDFamily(norm string) string {
	fam, _, _ := ClassifyModel(norm, "")
	return fam
}

func policyNormalizeModelID(id string) string {
	low := strings.ToLower(strings.TrimSpace(id))
	return strings.TrimSpace(strings.TrimPrefix(low, "models/"))
}

// HasUnsafePolicyRune reports whether s contains any control, line/paragraph
// separator, bidi/format, or default-ignorable Unicode rune.
func HasUnsafePolicyRune(s string) bool {
	return policyHasControlChar(s)
}

func policyHasControlChar(s string) bool {
	for _, r := range s {
		if isUnsafePolicyRune(r) {
			return true
		}
	}
	return false
}

func isUnsafePolicyRune(r rune) bool {
	return unicode.IsControl(r) ||
		unicode.Is(unicode.Zl, r) ||
		unicode.Is(unicode.Zp, r) ||
		unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Variation_Selector, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r)
}

func sanitizePolicyDisplay(s string) string {
	return strings.Map(func(r rune) rune {
		if isUnsafePolicyRune(r) {
			return '?'
		}
		return r
	}, s)
}

func policyPatternMatch(pat, norm string) (string, bool) {
	cleanPat := strings.ToLower(strings.TrimSpace(pat))
	if cleanPat == "" {
		return "", false
	}
	ok, err := path.Match(cleanPat, norm)
	if err != nil || !ok {
		return "", false
	}
	return cleanPat, true
}
