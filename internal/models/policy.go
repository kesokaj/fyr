package models

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
)

const (
	// DefaultSoftShedHeadroomPct steps preferred effort down 1 notch below this headroom %.
	DefaultSoftShedHeadroomPct = 40
	// DefaultHardShedHeadroomPct steps preferred effort down 2 notches below this headroom %.
	DefaultHardShedHeadroomPct = 20
	// PolicyMaxBytes bounds models-policy.json to 16 KiB.
	PolicyMaxBytes = 16 << 10
)

var (
	policySubfamilyRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	policyEffortLadder = []string{"low", "medium", "high", "xhigh", "max"}
)

// QuotaSheddingPolicy configures quota headroom thresholds for effort shedding.
type QuotaSheddingPolicy struct {
	SoftHeadroomPct int `json:"soft_headroom_pct"`
	HardHeadroomPct int `json:"hard_headroom_pct"`
}

// RolePreference configures soft subfamily and effort preferences for one role.
type RolePreference struct {
	Subfamily string `json:"subfamily,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

// Policy is the operator routing policy persisted in ~/.config/fyr/models-policy.json.
type Policy struct {
	DisabledFamilies []string                  `json:"disabled_families"`
	FailoverPolicy   string                    `json:"failover_policy"`
	DiversityMode    string                    `json:"diversity_mode"`
	QuotaShedding    QuotaSheddingPolicy       `json:"quota_shedding"`
	RolePreferences  map[string]RolePreference `json:"role_preferences,omitempty"`
}

// PolicyMutation holds validated CLI mutations applied by ApplyPolicyMutations.
type PolicyMutation struct {
	DisableFamilies []string
	EnableFamilies  []string
	FailoverPolicy  string
	DiversityMode   string
	SoftHeadroomPct *int
	HardHeadroomPct *int
	Role            string
	Subfamily       *string
	Effort          *string
	ClearRole       string
}

// ModelsCLIFlagCheck carries parsed CLI flags for pure usage validation.
type ModelsCLIFlagCheck struct {
	PolicySub       string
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
}

// PolicyPath returns <home>/.config/fyr/models-policy.json.
func PolicyPath(home string) string {
	home = filepath.Clean(strings.TrimSpace(home))
	return filepath.Join(home, harness.StateDir, policyFileName)
}

// DefaultPolicy returns the backwards-compatible routing policy used when
// models-policy.json is absent.
func DefaultPolicy() Policy {
	return Policy{
		DisabledFamilies: []string{},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_family",
		QuotaShedding: QuotaSheddingPolicy{
			SoftHeadroomPct: DefaultSoftShedHeadroomPct,
			HardHeadroomPct: DefaultHardShedHeadroomPct,
		},
		RolePreferences: map[string]RolePreference{},
	}
}

// NormalizePolicyFamily validates and lowercases a policy family name
// ("gemini", "anthropic", or "other").
func NormalizePolicyFamily(fam string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(fam)) {
	case "gemini":
		return "gemini", nil
	case "anthropic":
		return "anthropic", nil
	case "other":
		return "other", nil
	default:
		return "", fmt.Errorf("unknown policy family %q (want gemini, anthropic or other)", fam)
	}
}

// NormalizePolicyRole validates a policy role key and maps alias "dream" to "dreamer".
func NormalizePolicyRole(role string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(role))
	if norm == "dream" {
		norm = "dreamer"
	}
	switch norm {
	case "builder", "planner", "judge", "reviewer", "verifier", "security",
		"explorer", "documentation", "dreamer", "mechanical":
		return norm, nil
	default:
		return "", fmt.Errorf("unknown policy role %q (want builder, planner, judge, reviewer, verifier, security, explorer, documentation, dreamer/dream or mechanical)", role)
	}
}

// ValidateAndNormalizePolicy validates all policy fields and returns a canonical copy.
func ValidateAndNormalizePolicy(p Policy) (Policy, error) {
	disabled, err := policyValidateDisabled(p.DisabledFamilies)
	if err != nil {
		return Policy{}, err
	}
	failover := strings.ToLower(strings.TrimSpace(p.FailoverPolicy))
	if failover != "strict" && failover != "warn" {
		return Policy{}, fmt.Errorf("invalid failover_policy %q (want strict or warn)", p.FailoverPolicy)
	}
	div := strings.ToLower(strings.TrimSpace(p.DiversityMode))
	if div != "cross_family" && div != "cross_subfamily" && div != "none" {
		return Policy{}, fmt.Errorf("invalid diversity_mode %q (want cross_family, cross_subfamily or none)", p.DiversityMode)
	}
	qs := p.QuotaShedding
	if qs.HardHeadroomPct < 0 || qs.SoftHeadroomPct > 100 || qs.HardHeadroomPct > qs.SoftHeadroomPct {
		return Policy{}, fmt.Errorf("invalid quota_shedding (hard=%d, soft=%d): require 0 <= hard <= soft <= 100", qs.HardHeadroomPct, qs.SoftHeadroomPct)
	}
	prefs, err := policyValidateRolePrefs(p.RolePreferences)
	if err != nil {
		return Policy{}, err
	}
	return Policy{
		DisabledFamilies: disabled, FailoverPolicy: failover, DiversityMode: div,
		QuotaShedding: qs, RolePreferences: prefs,
	}, nil
}

func policyValidateDisabled(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, f := range raw {
		norm, err := NormalizePolicyFamily(f)
		if err != nil {
			return nil, err
		}
		if seen[norm] {
			return nil, fmt.Errorf("duplicate family %q in disabled_families", norm)
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	return out, nil
}

func policyValidateRolePrefs(raw map[string]RolePreference) (map[string]RolePreference, error) {
	out := make(map[string]RolePreference, len(raw))
	for k, pref := range raw {
		normRole, err := NormalizePolicyRole(k)
		if err != nil {
			return nil, err
		}
		if _, dup := out[normRole]; dup {
			return nil, fmt.Errorf("duplicate role preference %q after alias normalization", normRole)
		}
		clean, err := policyValidateOnePref(normRole, pref)
		if err != nil {
			return nil, err
		}
		out[normRole] = clean
	}
	return out, nil
}

func policyValidateOnePref(role string, pref RolePreference) (RolePreference, error) {
	sub := strings.ToLower(strings.TrimSpace(pref.Subfamily))
	eff := strings.ToLower(strings.TrimSpace(pref.Effort))
	if sub != "" && !policySubfamilyRe.MatchString(sub) {
		return RolePreference{}, fmt.Errorf("role_preferences.%s.subfamily %q must match ^[a-z0-9][a-z0-9._-]{0,31}$", role, pref.Subfamily)
	}
	if eff != "" && !slices.Contains(policyEffortLadder, eff) {
		return RolePreference{}, fmt.Errorf("role_preferences.%s.effort %q invalid (want low, medium, high, xhigh or max)", role, pref.Effort)
	}
	if sub == "" && eff == "" {
		return RolePreference{}, fmt.Errorf("role_preferences.%s must specify subfamily or effort", role)
	}
	return RolePreference{Subfamily: sub, Effort: eff}, nil
}

// ApplyPolicyMutations applies m onto base without mutating base, validates,
// and returns the normalized result.
func ApplyPolicyMutations(base Policy, m PolicyMutation) (Policy, error) {
	p := policyClone(base)
	var err error
	p.DisabledFamilies, err = policyApplyFamilyMutations(p.DisabledFamilies, m.DisableFamilies, m.EnableFamilies)
	if err != nil {
		return Policy{}, err
	}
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
	if err := policyApplyRoleMutation(&p, m); err != nil {
		return Policy{}, err
	}
	return ValidateAndNormalizePolicy(p)
}

func policyClone(p Policy) Policy {
	out := p
	out.DisabledFamilies = append([]string{}, p.DisabledFamilies...)
	out.RolePreferences = make(map[string]RolePreference, len(p.RolePreferences))
	for k, v := range p.RolePreferences {
		out.RolePreferences[k] = v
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
	pref := p.RolePreferences[normRole]
	if m.Subfamily != nil {
		pref.Subfamily = *m.Subfamily
	}
	if m.Effort != nil {
		pref.Effort = *m.Effort
	}
	p.RolePreferences[normRole] = pref
	return nil
}

// ParseModelsPolicySubcommand validates positional arguments for `fyr models`.
func ParseModelsPolicySubcommand(args []string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	if args[0] != "policy" {
		return "", fmt.Errorf("fyr models: unexpected arguments %q", args)
	}
	if len(args) == 1 {
		return "", fmt.Errorf("fyr models policy: missing subcommand (show, set, reset, suggest)")
	}
	if len(args) > 2 {
		return "", fmt.Errorf("fyr models policy: unexpected arguments %q", args[2:])
	}
	switch args[1] {
	case "show", "set", "reset", "suggest":
		return args[1], nil
	default:
		return "", fmt.Errorf("fyr models policy: unknown subcommand %q (show, set, reset, suggest)", args[1])
	}
}

// IsModelsPolicyOnlyFlag reports whether flag name belongs exclusively to `fyr models policy set`.
func IsModelsPolicyOnlyFlag(name string) bool {
	switch name {
	case "disable-family", "enable-family", "failover", "diversity",
		"soft-shed", "hard-shed", "role", "subfamily", "effort", "clear-role":
		return true
	default:
		return false
	}
}

// IsModelsSuggestOnlyFlag reports whether flag name belongs exclusively to `fyr models policy suggest`.
func IsModelsSuggestOnlyFlag(name string) bool {
	return name == "since" || name == "include-disabled"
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
	}
	if err := policyValidateCatalogFlagPairs(chk); err != nil {
		return err
	}
	return policyValidatePickFlagValues(chk)
}

func policyValidateCLISubFlags(chk ModelsCLIFlagCheck, isGlobal func(string) bool) error {
	if chk.PolicySub == "suggest" {
		return policyValidateSuggestSubFlags(chk, isGlobal)
	}
	polCount := 0
	for name := range chk.SetFlags {
		if (isGlobal != nil && isGlobal(name)) || name == "json" {
			continue
		}
		if IsModelsPolicyOnlyFlag(name) {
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
	switch {
	case (chk.SetFlags["subfamily"] || chk.SetFlags["effort"]) && !chk.SetFlags["role"]:
		return fmt.Errorf("fyr models policy set: --subfamily and --effort require --role")
	case chk.SetFlags["role"] && !chk.SetFlags["subfamily"] && !chk.SetFlags["effort"]:
		return fmt.Errorf("fyr models policy set: --role requires --subfamily or --effort")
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

// FormatPolicyText renders pol for human CLI output.
func FormatPolicyText(pol Policy, exists bool, path string) string {
	var b strings.Builder
	if exists {
		fmt.Fprintf(&b, "Policy: %s\n", path)
	} else {
		fmt.Fprintf(&b, "Policy: defaults (%s not present)\n", path)
	}
	disabled := "none"
	if len(pol.DisabledFamilies) > 0 {
		disabled = strings.Join(pol.DisabledFamilies, ", ")
	}
	fmt.Fprintf(&b, "  disabled_families: %s\n", disabled)
	fmt.Fprintf(&b, "  failover_policy:   %s\n", pol.FailoverPolicy)
	fmt.Fprintf(&b, "  diversity_mode:    %s\n", pol.DiversityMode)
	fmt.Fprintf(&b, "  quota_shedding:    soft<%d%% (-1 notch), hard<%d%% (-2 notches)\n",
		pol.QuotaShedding.SoftHeadroomPct, pol.QuotaShedding.HardHeadroomPct)
	if len(pol.RolePreferences) == 0 {
		b.WriteString("  role_preferences:  none\n")
		return b.String()
	}
	b.WriteString("  role_preferences:\n")
	roles := make([]string, 0, len(pol.RolePreferences))
	for r := range pol.RolePreferences {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		pref := pol.RolePreferences[r]
		fmt.Fprintf(&b, "    %-14s subfamily=%s effort=%s\n",
			r+":", nonEmpty(pref.Subfamily, "-"), nonEmpty(pref.Effort, "-"))
	}
	return b.String()
}
