package models

import (
	"errors"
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
	parts := strings.Split(s, ",")
	if len(parts) == 0 {
		return errors.New("empty value")
	}
	for _, part := range parts {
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
	Failover, Diversity             string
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
		FailoverPolicy:     in.Failover, DiversityMode: in.Diversity,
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
	SoftHeadroomPct    *int
	HardHeadroomPct    *int
	Role               string
	Model              *string
	FallbackModels     *[]string
	Subfamily          *string
	Effort             *string
	ClearRole          string
}

// ModelsCLIFlagCheck carries parsed CLI flags for pure usage validation.
type ModelsCLIFlagCheck struct {
	PolicySub       string
	CheckTarget     string
	SetFlags        map[string]bool
	Pick, Tier      string
	Explain         string
	CallerFamily    string
	CallerModel     string
	ExcludeFamilies []string
	Bench           bool
	Max, Runs       int
	Failover        string
	Diversity       string
	Role, ClearRole string
	Since           string
	IncludeDisabled bool
	Interactive     bool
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
	policyApplyScalarMutations(&p, m)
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

func policyApplyScalarMutations(p *Policy, m PolicyMutation) {
	if m.FailoverPolicy != "" {
		p.FailoverPolicy = m.FailoverPolicy
	}
	if m.DiversityMode != "" {
		p.DiversityMode = m.DiversityMode
	}
	if m.SoftHeadroomPct != nil {
		p.QuotaShedding.SoftHeadroomPct = *m.SoftHeadroomPct
	}
	if m.HardHeadroomPct != nil {
		p.QuotaShedding.HardHeadroomPct = *m.HardHeadroomPct
	}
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

// ParseModelsPolicyArgs validates positional arguments for `fyr models` and
// returns the policy subcommand plus optional target argument (for `policy check`).
func ParseModelsPolicyArgs(args []string) (string, string, error) {
	if len(args) == 0 {
		return "", "", nil
	}
	if args[0] != "policy" {
		return "", "", fmt.Errorf("fyr models: unexpected arguments %q", args)
	}
	if len(args) == 1 {
		return "", "", fmt.Errorf("fyr models policy: missing subcommand (show, set, reset, suggest, check)")
	}
	switch args[1] {
	case "show", "set", "reset", "suggest":
		if len(args) > 2 {
			return "", "", fmt.Errorf("fyr models policy: unexpected arguments %q", args[2:])
		}
		return args[1], "", nil
	case "check":
		if len(args) < 3 {
			return "", "", fmt.Errorf("fyr models policy check: missing <MODEL_ID>")
		}
		if len(args) > 3 {
			return "", "", fmt.Errorf("fyr models policy check: unexpected arguments %q", args[3:])
		}
		return "check", args[2], nil
	default:
		return "", "", fmt.Errorf("fyr models policy: unknown subcommand %q (show, set, reset, suggest, check)", args[1])
	}
}

// ParseModelsPolicySubcommand validates positional arguments for `fyr models`.
func ParseModelsPolicySubcommand(args []string) (string, error) {
	sub, _, err := ParseModelsPolicyArgs(args)
	return sub, err
}

// IsModelsPolicyOnlyFlag reports whether flag name belongs exclusively to `fyr models policy set`.
func IsModelsPolicyOnlyFlag(name string) bool {
	switch name {
	case "disable-family", "enable-family", "disable-model", "enable-model",
		"allow-model", "unallow-model", "clear-allowed-models",
		"failover", "diversity", "soft-shed", "hard-shed",
		"role", "fallback-models", "subfamily", "effort", "clear-role":
		return true
	default:
		return false
	}
}

// IsModelsSuggestOnlyFlag reports whether flag name belongs exclusively to `fyr models policy suggest`.
func IsModelsSuggestOnlyFlag(name string) bool {
	return name == "since" || name == "include-disabled"
}

// IsModelsCheckOnlyFlag reports whether flag name belongs exclusively to `fyr models policy check`.
func IsModelsCheckOnlyFlag(name string) bool {
	return name == "interactive"
}

// ValidateModelsCLIFlags validates flag combinations and values for `fyr models`.
func ValidateModelsCLIFlags(chk ModelsCLIFlagCheck, isGlobal func(string) bool) error {
	if chk.PolicySub != "" {
		return policyValidateCLISubFlags(chk, isGlobal)
	}
	for name := range chk.SetFlags {
		if IsModelsPolicyOnlyFlag(name) {
			return fmt.Errorf("fyr models: --%s requires 'fyr models policy set'", name)
		}
		if IsModelsSuggestOnlyFlag(name) {
			return fmt.Errorf("fyr models: --%s requires 'fyr models policy suggest'", name)
		}
		if IsModelsCheckOnlyFlag(name) {
			return fmt.Errorf("fyr models: --%s requires 'fyr models policy check'", name)
		}
	}
	if err := policyValidateCatalogFlagPairs(chk); err != nil {
		return err
	}
	return policyValidatePickFlagValues(chk)
}

func policyValidateCLISubFlags(chk ModelsCLIFlagCheck, isGlobal func(string) bool) error {
	switch chk.PolicySub {
	case "suggest":
		return policyValidateSuggestSubFlags(chk, isGlobal)
	case "check":
		return policyValidateCheckSubFlags(chk, isGlobal)
	}
	polCount := 0
	for name := range chk.SetFlags {
		if (isGlobal != nil && isGlobal(name)) || name == "json" {
			continue
		}
		if IsModelsPolicyOnlyFlag(name) || name == "model" {
			polCount++
			continue
		}
		return fmt.Errorf("fyr models policy %s does not take --%s", chk.PolicySub, name)
	}
	if chk.PolicySub != "set" {
		if polCount > 0 {
			return fmt.Errorf("fyr models policy %s takes no policy mutation flags", chk.PolicySub)
		}
		return nil
	}
	if polCount == 0 {
		return fmt.Errorf("fyr models policy set requires at least one policy flag")
	}
	return policyValidateSetRequiredValues(chk)
}

func policyValidateCheckSubFlags(chk ModelsCLIFlagCheck, isGlobal func(string) bool) error {
	for name := range chk.SetFlags {
		if (isGlobal != nil && isGlobal(name)) || name == "json" || IsModelsCheckOnlyFlag(name) {
			continue
		}
		return fmt.Errorf("fyr models policy check does not take --%s", name)
	}
	if strings.TrimSpace(chk.CheckTarget) == "" {
		return fmt.Errorf("fyr models policy check: <MODEL_ID> cannot be empty")
	}
	return nil
}

func policyValidateSuggestSubFlags(chk ModelsCLIFlagCheck, isGlobal func(string) bool) error {
	for name := range chk.SetFlags {
		if (isGlobal != nil && isGlobal(name)) || name == "json" || name == "role" || IsModelsSuggestOnlyFlag(name) {
			continue
		}
		return fmt.Errorf("fyr models policy suggest does not take --%s", name)
	}
	if chk.SetFlags["role"] {
		if strings.TrimSpace(chk.Role) == "" {
			return fmt.Errorf("fyr models policy suggest: --role cannot be empty")
		}
		if _, err := NormalizePolicyRole(chk.Role); err != nil {
			return fmt.Errorf("fyr models policy suggest: %w", err)
		}
	}
	if chk.SetFlags["since"] {
		if _, err := ParseSuggestSinceDate(chk.Since); err != nil {
			return fmt.Errorf("fyr models policy suggest: %w", err)
		}
	}
	return nil
}

func policyValidateSetRequiredValues(chk ModelsCLIFlagCheck) error {
	hasRoleAttr := chk.SetFlags["model"] || chk.SetFlags["fallback-models"] ||
		chk.SetFlags["subfamily"] || chk.SetFlags["effort"]
	switch {
	case hasRoleAttr && !chk.SetFlags["role"]:
		return fmt.Errorf("fyr models policy set: --model, --fallback-models, --subfamily, and --effort require --role")
	case chk.SetFlags["role"] && !hasRoleAttr:
		return fmt.Errorf("fyr models policy set: --role requires --model, --fallback-models, --subfamily, or --effort")
	case chk.SetFlags["failover"] && strings.TrimSpace(chk.Failover) == "":
		return fmt.Errorf("fyr models policy set: --failover cannot be empty")
	case chk.SetFlags["diversity"] && strings.TrimSpace(chk.Diversity) == "":
		return fmt.Errorf("fyr models policy set: --diversity cannot be empty")
	case chk.SetFlags["role"] && strings.TrimSpace(chk.Role) == "":
		return fmt.Errorf("fyr models policy set: --role cannot be empty")
	case chk.SetFlags["clear-role"] && strings.TrimSpace(chk.ClearRole) == "":
		return fmt.Errorf("fyr models policy set: --clear-role cannot be empty")
	}
	return nil
}

func policyValidateCatalogFlagPairs(chk ModelsCLIFlagCheck) error {
	switch {
	case chk.Tier != "" && chk.Pick == "":
		return fmt.Errorf("fyr models: --tier requires --pick")
	case chk.SetFlags["caller-family"] && chk.Pick == "":
		return fmt.Errorf("fyr models: --caller-family requires --pick")
	case chk.SetFlags["caller-model"] && chk.Pick == "":
		return fmt.Errorf("fyr models: --caller-model requires --pick")
	case chk.SetFlags["exclude-family"] && chk.Pick == "":
		return fmt.Errorf("fyr models: --exclude-family requires --pick")
	case chk.Explain != "" && chk.Pick != "":
		return fmt.Errorf("fyr models: --explain and --pick cannot be combined")
	case chk.SetFlags["model"] && !chk.Bench:
		return fmt.Errorf("fyr models: --model requires --bench")
	case chk.SetFlags["max"] && !chk.Bench:
		return fmt.Errorf("fyr models: --max requires --bench")
	case chk.SetFlags["runs"] && !chk.Bench:
		return fmt.Errorf("fyr models: --runs requires --bench")
	case chk.Bench && (chk.Pick != "" || chk.Explain != ""):
		return fmt.Errorf("fyr models: --bench cannot be combined with --pick or --explain")
	case chk.Bench && chk.Max < 1:
		return fmt.Errorf("fyr models: --max must be at least 1")
	case chk.Bench && (chk.Runs < 1 || chk.Runs > 5):
		return fmt.Errorf("fyr models: --runs must be between 1 and 5")
	}
	return nil
}

func policyValidatePickFlagValues(chk ModelsCLIFlagCheck) error {
	if chk.Pick == "" {
		return nil
	}
	if _, _, err := NormalizeRoleTier(chk.Pick, chk.Tier); err != nil {
		return fmt.Errorf("fyr models: %w", err)
	}
	normCallerFam, err := NormalizeCallerFamily(chk.CallerFamily)
	if err != nil {
		return fmt.Errorf("fyr models: %w", err)
	}
	if chk.SetFlags["caller-model"] {
		cm := strings.TrimSpace(chk.CallerModel)
		if cm == "" || !ModelIDRe.MatchString(cm) {
			return fmt.Errorf("fyr models: invalid --caller-model %q", chk.CallerModel)
		}
		if mFam, _, _ := ClassifyModel(cm, ""); normCallerFam != "" && mFam != "" && mFam != "other" && normCallerFam != mFam {
			return fmt.Errorf("fyr models: --caller-family %q conflicts with --caller-model %q (family %q)", normCallerFam, cm, mFam)
		}
	}
	for _, fam := range chk.ExcludeFamilies {
		if _, err := NormalizePolicyFamily(fam); err != nil {
			return fmt.Errorf("fyr models: %w", err)
		}
	}
	return nil
}

// CheckPolicyForHome evaluates rawModel against the policy under home,
// resolving catalog DisplayNames best-effort when a catalog is present.
func CheckPolicyForHome(home, rawModel string, mode ModelUsageMode) (ModelPolicyDecision, error) {
	pol, _, err := LoadPolicy(home)
	if err != nil {
		return ModelPolicyDecision{}, err
	}
	resolved := rawModel
	if cat, ok, catErr := LoadCatalog(home); catErr == nil && ok {
		resolved = ResolveCatalogModelID(cat, rawModel)
	}
	return pol.EvaluateModel(resolved, mode), nil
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
	fmt.Fprintf(&b, "  quota_shedding:    soft<%d%% (-1 notch), hard<%d%% (-2 notches)\n",
		pol.QuotaShedding.SoftHeadroomPct, pol.QuotaShedding.HardHeadroomPct)
	policyFormatRolePrefs(&b, pol.RolePreferences)
	return b.String()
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
