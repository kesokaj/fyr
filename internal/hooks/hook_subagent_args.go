package hooks

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/vet"
)

// FormatModelTag formats a model ID with display name and thinking effort for hook notices.
func FormatModelTag(home, raw string) string {
	id, disp, think := telemetry.ResolveModelDetails(home, raw)
	if id == "" {
		return strings.TrimSpace(raw)
	}
	lbl := id
	if disp != "" {
		lbl = fmt.Sprintf("%s [%s]", id, disp)
	}
	if think != "" {
		return fmt.Sprintf("%s, thinking=%s", lbl, think)
	}
	return lbl
}

func loadHookCatalog(home string) (models.Catalog, bool) {
	if strings.TrimSpace(home) == "" {
		return models.Catalog{}, false
	}
	cat, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		return models.Catalog{}, false
	}
	return cat, true
}

func classifyHookModel(home, modelName string) (fam, class, eff string, isOrch bool) {
	cat, hasCat := loadHookCatalog(home)
	return telemetry.ClassifyHookModelWithCatalog(cat, hasCat, modelName)
}

func isFastExecutionModelForHome(home, modelName string) bool {
	s := strings.TrimSpace(modelName)
	if s == "" || strings.EqualFold(s, "auto") {
		return false
	}
	fam, class, eff, isOrch := classifyHookModel(home, s)
	return !isOrch && telemetry.IsFastHookClass(fam, class, eff)
}

// NeedsGuardedProUpgradeForHome reports whether a guarded subagent requires a pro model upgrade.
// Allowed concrete models, allowed orchestrators, and homes with active model-policy
// restrictions never rewrite to bare tier alias "pro" (D6 / ADR-006).
func NeedsGuardedProUpgradeForHome(home, modelName string) bool {
	s := strings.TrimSpace(modelName)
	if s == "" || guard.PolicyRestrictsModels(home) {
		return false
	}
	if strings.EqualFold(s, "auto") {
		return true
	}
	_, _, _, isOrch := classifyHookModel(home, s)
	if isOrch {
		return false
	}
	return isFastExecutionModelForHome(home, s)
}

func classifyModelNudge(_, _, fam, class, eff string, res vet.Result) (string, string) {
	return telemetry.ClassifyModelNudge(fam, class, eff, res)
}

func suggestSessionModelNudgeForHome(home string, sc *Scope, convID string, genID, turnNum int, modelName string, res vet.Result) string {
	cat, hasCat := loadHookCatalog(home)
	var db *sql.DB
	if sc != nil && sc.St != nil {
		db = sc.St.SQLDB
	}
	return telemetry.SuggestSessionModelNudgeWithCatalog(cat, hasCat, convID, genID, turnNum, modelName, res, func(cid string, gID, tNum int, key string) bool {
		return MarkSessionSentinelOnce(db, cid, gID, tNum, key)
	})
}

// IsModelGuardedSubagent reports whether name is a guarded audit/judge subagent role.
func IsModelGuardedSubagent(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "reviewer", "verifier", "security", "dreamer", "judge":
		return true
	default:
		return false
	}
}

// IsGuardedSubagentCall extracts the subagent role from args and reports whether it is model-guarded.
func IsGuardedSubagentCall(args map[string]any) (string, bool) {
	subagent := extractSubagentType(args)
	if IsModelGuardedSubagent(subagent) {
		return subagent, true
	}
	if subagent == "" || strings.EqualFold(subagent, "self") {
		if role := guardedRoleFromHint(stringArgCI(args, "Role")); role != "" {
			return role, true
		}
	}
	return subagent, false
}

func guardedRoleFromHint(raw string) string {
	tokens := tokenizeRoleHint(raw)
	if len(tokens) == 0 {
		return ""
	}
	switch {
	case hasSwarmRoleToken(tokens, nil, []string{"judge"}):
		return "judge"
	case hasSwarmRoleToken(tokens, []string{"sec"}, []string{"secur"}):
		return "security"
	case hasSwarmRoleToken(tokens, nil, []string{"review"}):
		return "reviewer"
	case hasSwarmRoleToken(tokens, nil, []string{"verif"}):
		return "verifier"
	case hasSwarmRoleToken(tokens, nil, []string{"dream"}):
		return "dreamer"
	default:
		return ""
	}
}

func extractSubagentType(args map[string]any) string {
	var first string
	for _, k := range []string{
		"TypeName", "typeName", "type_name",
		"SubagentType", "subagentType", "subagent_type",
		"Subagent", "subagent", "Name", "name",
	} {
		s, ok := args[k].(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if IsModelGuardedSubagent(s) {
			return strings.ToLower(s)
		}
		if first == "" {
			first = s
		}
	}
	return first
}

func nonInheritModelOverride(args map[string]any) (string, bool) {
	var keys []string
	for k := range args {
		if isSubagentModelKey(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var overrides []string
	seen := map[string]bool{}
	for _, k := range keys {
		v := args[k]
		if v == nil {
			continue
		}
		var val string
		if s, ok := v.(string); ok {
			val = strings.TrimSpace(s)
		} else {
			val = strings.TrimSpace(fmt.Sprint(v))
		}
		if val == "" || strings.EqualFold(val, "inherit") || seen[val] {
			continue
		}
		seen[val] = true
		overrides = append(overrides, val)
	}
	if len(overrides) == 0 {
		return "", false
	}
	return strings.Join(overrides, ", "), true
}

func isSubagentModelKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "model", "modelname", "model_name", "modeloverride", "model_override":
		return true
	default:
		return false
	}
}
