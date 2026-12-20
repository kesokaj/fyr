package models

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// PolicyCSVFlag implements flag.Value for repeatable comma-separated CLI flags.
type PolicyCSVFlag struct {
	Vals []string
}

// String returns the comma-joined flag values.
func (f *PolicyCSVFlag) String() string { return strings.Join(f.Vals, ",") }

// Set appends non-empty trimmed values split on commas.
func (f *PolicyCSVFlag) Set(s string) error {
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			return fmt.Errorf("empty value in %q", s)
		}
		f.Vals = append(f.Vals, p)
	}
	return nil
}

// PolicySetFlags carries raw parsed flag values from `fyr models policy set`.
type PolicySetFlags struct {
	DisableFamilies, EnableFamilies []string
	DisableModels, EnableModels     []string
	AllowModels, UnallowModels      []string
	FallbackModels                  []string
	ClearAllowedModels              bool
	Failover, Diversity, RankFeed   string
	SoftShed, HardShed              int
	Role, Model, Subfamily, Effort  string
	ClearRole                       string
}

// BuildPolicyMutation converts parsed CLI values + set-flag map into a PolicyMutation.
func BuildPolicyMutation(in PolicySetFlags, set map[string]bool) PolicyMutation {
	mut := PolicyMutation{
		DisableFamilies: in.DisableFamilies, EnableFamilies: in.EnableFamilies,
		DisableModels: in.DisableModels, EnableModels: in.EnableModels,
		AllowModels: in.AllowModels, UnallowModels: in.UnallowModels,
		ClearAllowedModels: in.ClearAllowedModels,
		FailoverPolicy:     in.Failover, DiversityMode: in.Diversity, RankFeed: in.RankFeed,
		Role: in.Role, ClearRole: in.ClearRole,
	}
	if set["soft-shed"] {
		v := in.SoftShed
		mut.SoftHeadroomPct = &v
	}
	if set["hard-shed"] {
		v := in.HardShed
		mut.HardHeadroomPct = &v
	}
	if set["model"] {
		v := in.Model
		mut.Model = &v
	}
	if set["fallback-models"] {
		v := append([]string{}, in.FallbackModels...)
		mut.FallbackModels = &v
	}
	if set["subfamily"] {
		v := in.Subfamily
		mut.Subfamily = &v
	}
	if set["effort"] {
		v := in.Effort
		mut.Effort = &v
	}
	return mut
}

// PolicyMutation holds validated CLI mutations applied by ApplyPolicyMutations.
type PolicyMutation struct {
	DisableFamilies    []string
	EnableFamilies     []string
	DisableModels      []string
	EnableModels       []string
	AllowModels        []string
	UnallowModels      []string
	ClearAllowedModels bool
	FailoverPolicy     string
	DiversityMode      string
	RankFeed           string
	SoftHeadroomPct    *int
	HardHeadroomPct    *int
	Role               string
	Model              *string
	FallbackModels     *[]string
	Subfamily          *string
	Effort             *string
	ClearRole          string
}

// ApplyPolicyMutations applies m onto base without mutating base, validates,
// and returns the normalized result.
func ApplyPolicyMutations(base Policy, m PolicyMutation) (Policy, error) {
	p := policyClone(base)
	var err error
	if p.DisabledFamilies, err = policyApplyFamilyMutations(p.DisabledFamilies, m.DisableFamilies, m.EnableFamilies); err != nil {
		return Policy{}, err
	}
	if p.DisabledModels, err = policyApplyPatternMutations(p.DisabledModels, m.DisableModels, m.EnableModels, "disabled", "enabled"); err != nil {
		return Policy{}, err
	}
	if err := policyApplyAllowedMutations(&p, m); err != nil {
		return Policy{}, err
	}
	if err := policyApplyScalarMutations(&p, m); err != nil {
		return Policy{}, err
	}
	if err := policyApplyRoleMutation(&p, m); err != nil {
		return Policy{}, err
	}
	return ValidateAndNormalizePolicy(p)
}

func policyApplyAllowedMutations(p *Policy, m PolicyMutation) error {
	if m.ClearAllowedModels && len(m.UnallowModels) > 0 {
		return fmt.Errorf("--clear-allowed-models cannot be combined with --unallow-model")
	}
	cur := p.AllowedModels
	if m.ClearAllowedModels {
		cur = nil
	}
	next, err := policyApplyPatternMutations(cur, m.AllowModels, m.UnallowModels, "allowed", "unallowed")
	if err != nil {
		return err
	}
	p.AllowedModels = next
	return nil
}

func policyApplyScalarMutations(p *Policy, m PolicyMutation) error {
	if m.FailoverPolicy != "" {
		p.FailoverPolicy = m.FailoverPolicy
	}
	if m.DiversityMode != "" {
		p.DiversityMode = m.DiversityMode
	}
	if m.RankFeed != "" {
		rf, err := NormalizePolicyRankFeed(m.RankFeed)
		if err != nil {
			return err
		}
		p.RankFeed = rf
	}
	if m.SoftHeadroomPct != nil {
		p.QuotaShedding.SoftHeadroomPct = *m.SoftHeadroomPct
	}
	if m.HardHeadroomPct != nil {
		p.QuotaShedding.HardHeadroomPct = *m.HardHeadroomPct
	}
	return nil
}

func policyClone(p Policy) Policy {
	out := p
	out.DisabledFamilies = slices.Clone(p.DisabledFamilies)
	out.DisabledModels = slices.Clone(p.DisabledModels)
	out.AllowedModels = slices.Clone(p.AllowedModels)
	if p.RolePreferences != nil {
		out.RolePreferences = make(map[string]RolePreference, len(p.RolePreferences))
		for k, v := range p.RolePreferences {
			v.FallbackModels = slices.Clone(v.FallbackModels)
			out.RolePreferences[k] = v
		}
	}
	return out
}

func policyApplyFamilyMutations(cur, disable, enable []string) ([]string, error) {
	disabled := map[string]bool{}
	for _, f := range cur {
		norm, err := NormalizePolicyFamily(f)
		if err != nil {
			return nil, err
		}
		disabled[norm] = true
	}
	disSet := map[string]bool{}
	for _, f := range disable {
		norm, err := NormalizePolicyFamily(f)
		if err != nil {
			return nil, err
		}
		disSet[norm], disabled[norm] = true, true
	}
	for _, f := range enable {
		norm, err := NormalizePolicyFamily(f)
		if err != nil {
			return nil, err
		}
		if disSet[norm] {
			return nil, fmt.Errorf("family %q cannot be both disabled and enabled", norm)
		}
		delete(disabled, norm)
	}
	out := make([]string, 0, len(disabled))
	for f := range disabled {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

func policyApplyPatternMutations(cur, add, remove []string, addVerb, remVerb string) ([]string, error) {
	active := map[string]bool{}
	for _, p := range cur {
		norm, err := NormalizePolicyModelPattern(p)
		if err != nil {
			return nil, err
		}
		active[norm] = true
	}
	added := map[string]bool{}
	for _, p := range add {
		norm, err := NormalizePolicyModelPattern(p)
		if err != nil {
			return nil, err
		}
		added[norm], active[norm] = true, true
	}
	for _, p := range remove {
		norm, err := NormalizePolicyModelPattern(p)
		if err != nil {
			return nil, err
		}
		if added[norm] {
			return nil, fmt.Errorf("model pattern %q cannot be both %s and %s", norm, addVerb, remVerb)
		}
		delete(active, norm)
	}
	if len(active) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(active))
	for p := range active {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func policyApplyRoleMutation(p *Policy, m PolicyMutation) error {
	var cleared string
	if m.ClearRole != "" {
		norm, err := NormalizePolicyRole(m.ClearRole)
		if err != nil {
			return err
		}
		cleared = norm
		delete(p.RolePreferences, norm)
	}
	if m.Role == "" {
		return nil
	}
	normRole, err := NormalizePolicyRole(m.Role)
	if err != nil {
		return err
	}
	if normRole == cleared {
		return fmt.Errorf("role %q cannot be both set and cleared", normRole)
	}
	if p.RolePreferences == nil {
		p.RolePreferences = map[string]RolePreference{}
	}
	pref := p.RolePreferences[normRole]
	if m.Model != nil {
		pref.Model = *m.Model
		if m.FallbackModels == nil && len(pref.FallbackModels) > 0 {
			pref.FallbackModels = pruneModelFromFallbacks(pref.FallbackModels, pref.Model)
		}
	}
	if m.FallbackModels != nil {
		pref.FallbackModels = append([]string{}, (*m.FallbackModels)...)
	}
	if m.Subfamily != nil {
		pref.Subfamily = *m.Subfamily
	}
	if m.Effort != nil {
		pref.Effort = *m.Effort
	}
	p.RolePreferences[normRole] = pref
	return nil
}

func pruneModelFromFallbacks(fallbacks []string, model string) []string {
	norm := policyNormalizeModelID(model)
	if norm == "" {
		return fallbacks
	}
	var out []string
	for _, fb := range fallbacks {
		if policyNormalizeModelID(fb) != norm {
			out = append(out, fb)
		}
	}
	return out
}
