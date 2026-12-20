package models

import (
	"fmt"
	"strings"
)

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
	RankFeed        string
	Role, ClearRole string
	Since           string
	IncludeDisabled bool
	Interactive     bool
	Offline         bool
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

// isModelsPolicyOnlyFlag reports whether flag name belongs exclusively to `fyr models policy set`.
func isModelsPolicyOnlyFlag(name string) bool {
	switch name {
	case "disable-family", "enable-family", "disable-model", "enable-model",
		"allow-model", "unallow-model", "clear-allowed-models",
		"failover", "diversity", "rank-feed", "soft-shed", "hard-shed",
		"role", "fallback-models", "subfamily", "effort", "clear-role":
		return true
	default:
		return false
	}
}

// isModelsSuggestOnlyFlag reports whether flag name belongs exclusively to `fyr models policy suggest`.
func isModelsSuggestOnlyFlag(name string) bool {
	return name == "since" || name == "include-disabled"
}

// isModelsCheckOnlyFlag reports whether flag name belongs exclusively to `fyr models policy check`.
func isModelsCheckOnlyFlag(name string) bool {
	return name == "interactive"
}

// ValidateModelsCLIFlags validates flag combinations and values for `fyr models`.
func ValidateModelsCLIFlags(chk ModelsCLIFlagCheck, isGlobal func(string) bool) error {
	if chk.PolicySub != "" {
		if chk.Offline || chk.SetFlags["offline"] {
			return fmt.Errorf("fyr models policy %s does not take --offline", chk.PolicySub)
		}
		return policyValidateCLISubFlags(chk, isGlobal)
	}
	for name := range chk.SetFlags {
		if isModelsPolicyOnlyFlag(name) {
			return fmt.Errorf("fyr models: --%s requires 'fyr models policy set'", name)
		}
		if isModelsSuggestOnlyFlag(name) {
			return fmt.Errorf("fyr models: --%s requires 'fyr models policy suggest'", name)
		}
		if isModelsCheckOnlyFlag(name) {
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
		if isModelsPolicyOnlyFlag(name) || name == "model" {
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
		if (isGlobal != nil && isGlobal(name)) || name == "json" || isModelsCheckOnlyFlag(name) {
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
		if (isGlobal != nil && isGlobal(name)) || name == "json" || name == "role" || isModelsSuggestOnlyFlag(name) {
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
	if chk.SetFlags["rank-feed"] {
		return policyValidateRankFeedFlag(chk.RankFeed)
	}
	return nil
}

func policyValidateRankFeedFlag(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("fyr models policy set: --rank-feed cannot be empty")
	}
	if _, err := NormalizePolicyRankFeed(raw); err != nil {
		return fmt.Errorf("fyr models policy set: %w", err)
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
