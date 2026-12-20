package models

import (
	"fmt"
	"sort"
	"strings"
)

// CheckPolicyForHome evaluates rawModel against the policy under home,
// resolving catalog DisplayNames when a catalog is present and failing closed
// on non-missing catalog errors or resolved IDs that do not satisfy ModelIDRe.
func CheckPolicyForHome(home, rawModel string, mode ModelUsageMode) (ModelPolicyDecision, error) {
	pol, _, err := LoadPolicy(home)
	if err != nil {
		return ModelPolicyDecision{}, err
	}
	resolved := rawModel
	cat, ok, err := LoadCatalog(home)
	if err != nil {
		return ModelPolicyDecision{}, fmt.Errorf("load catalog: %w", err)
	}
	if ok {
		resolved = ResolveCatalogModelID(cat, rawModel)
	}
	dec := pol.EvaluateModel(resolved, mode)
	if !dec.Allowed {
		return dec, nil
	}
	if !ModelIDRe.MatchString(dec.Model) {
		return ModelPolicyDecision{
			Allowed: false,
			Model:   dec.Model,
			Rule:    "invalid_model",
			Reason:  fmt.Sprintf("model ID %q is not a valid concrete model identifier", dec.Model),
		}, nil
	}
	return dec, nil
}

// FormatPolicyCheckText renders a 1-line human summary for `fyr models policy check`.
func FormatPolicyCheckText(dec ModelPolicyDecision, mode ModelUsageMode) string {
	model := nonEmpty(strings.TrimSpace(sanitizePolicyDisplay(dec.Model)), "<empty>")
	rule := sanitizePolicyDisplay(dec.Rule)
	matchedBy := sanitizePolicyDisplay(dec.MatchedBy)
	reason := sanitizePolicyDisplay(dec.Reason)
	if dec.Allowed {
		if matchedBy != "" {
			return fmt.Sprintf("ALLOW %s (%s, matched_by=%s)\n", model, mode.String(), matchedBy)
		}
		return fmt.Sprintf("ALLOW %s (%s)\n", model, mode.String())
	}
	if matchedBy != "" {
		return fmt.Sprintf("BLOCK %s (%s, rule=%s, matched_by=%s): %s\n", model, mode.String(), rule, matchedBy, reason)
	}
	return fmt.Sprintf("BLOCK %s (%s, rule=%s): %s\n", model, mode.String(), rule, reason)
}

// FormatPolicyText renders pol for human CLI output.
func FormatPolicyText(pol Policy, exists bool, path string) string {
	var b strings.Builder
	if exists {
		fmt.Fprintf(&b, "Policy: %s\n", path)
	} else {
		fmt.Fprintf(&b, "Policy: defaults (%s not present)\n", path)
	}
	fmt.Fprintf(&b, "  disabled_families: %s\n", policyJoinOrNone(pol.DisabledFamilies, "none"))
	fmt.Fprintf(&b, "  disabled_models:   %s\n", policyJoinOrNone(pol.DisabledModels, "none"))
	fmt.Fprintf(&b, "  allowed_models:    %s\n", policyJoinOrNone(pol.AllowedModels, "none (unrestricted)"))
	fmt.Fprintf(&b, "  failover_policy:   %s\n", pol.FailoverPolicy)
	fmt.Fprintf(&b, "  diversity_mode:    %s\n", pol.DiversityMode)
	fmt.Fprintf(&b, "  rank_feed:         %s\n", policyEffectiveRankFeed(pol))
	fmt.Fprintf(&b, "  quota_shedding:    soft<%d%% (-1 notch), hard<%d%% (-2 notches)\n",
		pol.QuotaShedding.SoftHeadroomPct, pol.QuotaShedding.HardHeadroomPct)
	policyFormatRolePrefs(&b, pol.RolePreferences)
	return b.String()
}

func policyEffectiveRankFeed(pol Policy) string {
	if pol.RankFeedDisabled() {
		return "off"
	}
	return "auto"
}

func policyJoinOrNone(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return strings.Join(items, ", ")
}

func policyFormatRolePrefs(b *strings.Builder, prefs map[string]RolePreference) {
	if len(prefs) == 0 {
		b.WriteString("  role_preferences:  none\n")
		return
	}
	b.WriteString("  role_preferences:\n")
	roles := make([]string, 0, len(prefs))
	for r := range prefs {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		pref := prefs[r]
		fmt.Fprintf(b, "    %-14s %s\n", r+":", policyFormatOneRolePref(pref))
	}
}

func policyFormatOneRolePref(pref RolePreference) string {
	var parts []string
	if pref.Model != "" {
		parts = append(parts, "model="+pref.Model)
	}
	if len(pref.FallbackModels) > 0 {
		parts = append(parts, "fallback_models="+strings.Join(pref.FallbackModels, ","))
	}
	if pref.Subfamily != "" || len(parts) == 0 {
		parts = append(parts, "subfamily="+nonEmpty(pref.Subfamily, "-"))
	}
	if pref.Effort != "" || (pref.Model == "" && len(pref.FallbackModels) == 0) {
		parts = append(parts, "effort="+nonEmpty(pref.Effort, "-"))
	}
	return strings.Join(parts, " ")
}
