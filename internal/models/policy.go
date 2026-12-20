package models

import (
	"fmt"
	"path"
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
	// PolicyMaxModelPatterns caps disabled_models and allowed_models entries.
	PolicyMaxModelPatterns = 64
	// PolicyMaxFallbackModels caps role_preferences.<role>.fallback_models entries.
	PolicyMaxFallbackModels = 8
)

var (
	policySubfamilyRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	policyModelPatternRe = regexp.MustCompile(`^[a-z0-9*][a-z0-9._*?-]{0,63}$`)
	policyEffortLadder   = []string{"low", "medium", "high", "xhigh", "max"}
)

// QuotaSheddingPolicy configures quota headroom thresholds for effort shedding.
type QuotaSheddingPolicy struct {
	SoftHeadroomPct int `json:"soft_headroom_pct"`
	HardHeadroomPct int `json:"hard_headroom_pct"`
}

// RolePreference configures concrete model pins and soft subfamily/effort
// preferences for one role.
type RolePreference struct {
	Model          string   `json:"model,omitempty"`
	FallbackModels []string `json:"fallback_models,omitempty"`
	Subfamily      string   `json:"subfamily,omitempty"`
	Effort         string   `json:"effort,omitempty"`
}

// Policy is the operator routing policy persisted in ~/.config/fyr/models-policy.json.
type Policy struct {
	DisabledFamilies []string                  `json:"disabled_families"`
	DisabledModels   []string                  `json:"disabled_models,omitempty"`
	AllowedModels    []string                  `json:"allowed_models,omitempty"`
	FailoverPolicy   string                    `json:"failover_policy"`
	DiversityMode    string                    `json:"diversity_mode"`
	RankFeed         string                    `json:"rank_feed,omitempty"`
	QuotaShedding    QuotaSheddingPolicy       `json:"quota_shedding"`
	RolePreferences  map[string]RolePreference `json:"role_preferences,omitempty"`
}

// RankFeedDisabled reports whether external Rank feed refreshes are disabled by policy.
func (p Policy) RankFeedDisabled() bool {
	return strings.EqualFold(strings.TrimSpace(p.RankFeed), "off")
}

// NormalizePolicyRankFeed validates and lowercases a rank_feed setting ("auto" or "off").
func NormalizePolicyRankFeed(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto":
		return "auto", nil
	case "off":
		return "off", nil
	default:
		return "", fmt.Errorf("invalid rank_feed %q (want auto or off)", raw)
	}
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

// NormalizePolicyModelPattern validates and lowercases a glob pattern for
// disabled_models or allowed_models (matched via stdlib path.Match).
func NormalizePolicyModelPattern(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if !policyModelPatternRe.MatchString(norm) {
		return "", fmt.Errorf("invalid model pattern %q (must match ^[a-z0-9*][a-z0-9._*?-]{0,63}$)", raw)
	}
	if _, err := path.Match(norm, ""); err != nil {
		return "", fmt.Errorf("invalid model glob %q: %w", raw, err)
	}
	return norm, nil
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
	disabledModels, err := policyValidateModelPatterns("disabled_models", p.DisabledModels)
	if err != nil {
		return Policy{}, err
	}
	allowedModels, err := policyValidateModelPatterns("allowed_models", p.AllowedModels)
	if err != nil {
		return Policy{}, err
	}
	failover, div, qs, err := policyValidateScalars(p)
	if err != nil {
		return Policy{}, err
	}
	rankFeed, err := policyValidateRankFeed(p.RankFeed)
	if err != nil {
		return Policy{}, err
	}
	norm := Policy{
		DisabledFamilies: disabled,
		DisabledModels:   disabledModels,
		AllowedModels:    allowedModels,
		FailoverPolicy:   failover,
		DiversityMode:    div,
		RankFeed:         rankFeed,
		QuotaShedding:    qs,
	}
	prefs, err := policyValidateRolePrefs(norm, p.RolePreferences)
	if err != nil {
		return Policy{}, err
	}
	norm.RolePreferences = prefs
	return norm, nil
}

func policyValidateRankFeed(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	return NormalizePolicyRankFeed(trimmed)
}

func policyValidateScalars(p Policy) (string, string, QuotaSheddingPolicy, error) {
	failover := strings.ToLower(strings.TrimSpace(p.FailoverPolicy))
	if failover != "strict" && failover != "warn" {
		return "", "", QuotaSheddingPolicy{}, fmt.Errorf("invalid failover_policy %q (want strict or warn)", p.FailoverPolicy)
	}
	div := strings.ToLower(strings.TrimSpace(p.DiversityMode))
	if div != "cross_family" && div != "cross_subfamily" && div != "none" {
		return "", "", QuotaSheddingPolicy{}, fmt.Errorf("invalid diversity_mode %q (want cross_family, cross_subfamily or none)", p.DiversityMode)
	}
	qs := p.QuotaShedding
	if qs.HardHeadroomPct < 0 || qs.SoftHeadroomPct > 100 || qs.HardHeadroomPct > qs.SoftHeadroomPct {
		return "", "", QuotaSheddingPolicy{}, fmt.Errorf("invalid quota_shedding (hard=%d, soft=%d): require 0 <= hard <= soft <= 100", qs.HardHeadroomPct, qs.SoftHeadroomPct)
	}
	return failover, div, qs, nil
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

func policyValidateModelPatterns(field string, raw []string) ([]string, error) {
	if len(raw) > PolicyMaxModelPatterns {
		return nil, fmt.Errorf("%s has %d entries (max %d)", field, len(raw), PolicyMaxModelPatterns)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		norm, err := NormalizePolicyModelPattern(item)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	return out, nil
}

func policyValidateRolePrefs(pol Policy, raw map[string]RolePreference) (map[string]RolePreference, error) {
	out := make(map[string]RolePreference, len(raw))
	for k, pref := range raw {
		normRole, err := NormalizePolicyRole(k)
		if err != nil {
			return nil, err
		}
		if _, dup := out[normRole]; dup {
			return nil, fmt.Errorf("duplicate role preference %q after alias normalization", normRole)
		}
		clean, err := policyValidateOnePref(pol, normRole, pref)
		if err != nil {
			return nil, err
		}
		out[normRole] = clean
	}
	return out, nil
}

func policyValidateOnePref(pol Policy, role string, pref RolePreference) (RolePreference, error) {
	model, err := policyValidateRoleModelID(pol, "role_preferences."+role+".model", pref.Model)
	if err != nil {
		return RolePreference{}, err
	}
	fallbacks, err := policyValidateFallbackModels(pol, role, model, pref.FallbackModels)
	if err != nil {
		return RolePreference{}, err
	}
	sub := strings.ToLower(strings.TrimSpace(pref.Subfamily))
	eff := strings.ToLower(strings.TrimSpace(pref.Effort))
	if sub != "" && !policySubfamilyRe.MatchString(sub) {
		return RolePreference{}, fmt.Errorf("role_preferences.%s.subfamily %q must match ^[a-z0-9][a-z0-9._-]{0,31}$", role, pref.Subfamily)
	}
	if eff != "" && !slices.Contains(policyEffortLadder, eff) {
		return RolePreference{}, fmt.Errorf("role_preferences.%s.effort %q invalid (want low, medium, high, xhigh or max)", role, pref.Effort)
	}
	if model == "" && len(fallbacks) == 0 && sub == "" && eff == "" {
		return RolePreference{}, fmt.Errorf("role_preferences.%s must specify model, fallback_models, subfamily, or effort", role)
	}
	return RolePreference{Model: model, FallbackModels: fallbacks, Subfamily: sub, Effort: eff}, nil
}

func policyValidateRoleModelID(pol Policy, field, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	norm := strings.ToLower(strings.TrimSpace(raw))
	if !ModelIDRe.MatchString(norm) {
		return "", fmt.Errorf("%s %q must satisfy ModelIDRe", field, raw)
	}
	if IsTierAlias(norm) {
		return "", fmt.Errorf("%s %q cannot be a tier alias", field, raw)
	}
	if IsInteractiveOnlyID(norm) {
		return "", fmt.Errorf("%s %q cannot be an interactive-only model", field, raw)
	}
	if dec := pol.EvaluateModel(norm, ModeHeadless); !dec.Allowed {
		return "", fmt.Errorf("%s %q is blocked by policy (%s): %s", field, norm, dec.Rule, dec.Reason)
	}
	return norm, nil
}

func policyValidateFallbackModels(pol Policy, role, primary string, raw []string) ([]string, error) {
	if len(raw) > PolicyMaxFallbackModels {
		return nil, fmt.Errorf("role_preferences.%s.fallback_models has %d entries (max %d)", role, len(raw), PolicyMaxFallbackModels)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw)+1)
	if primary != "" {
		seen[primary] = true
	}
	field := "role_preferences." + role + ".fallback_models"
	for _, item := range raw {
		if strings.TrimSpace(item) == "" {
			return nil, fmt.Errorf("%s contains an empty model ID", field)
		}
		norm, err := policyValidateRoleModelID(pol, field, item)
		if err != nil {
			return nil, err
		}
		if seen[norm] {
			return nil, fmt.Errorf("%s contains duplicate model %q", field, norm)
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out, nil
}
