package hooks

import (
	"fmt"
	"strings"

	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/vet"
)

func formatSwarmPickReason(home, picked, fbNote string) string {
	lbl := FormatModelTag(home, picked)
	if lbl == "" {
		lbl = strings.TrimSpace(picked)
	}
	reason := "[AUTO_SWARM_MODEL] selected " + lbl
	if fbNote != "" {
		reason += "; " + fbNote
	}
	return reason
}

type swarmRoleMatcher struct {
	role     string
	exact    []string
	prefixes []string
}

var swarmRoleMatchers = []swarmRoleMatcher{
	{role: "security", exact: []string{"sec"}, prefixes: []string{"secur"}},
	{role: "judge", prefixes: []string{"judge"}},
	{role: "reviewer", prefixes: []string{"review"}},
	{role: "verifier", prefixes: []string{"verif"}},
	{role: "dreamer", prefixes: []string{"dream"}},
	{role: "planner", exact: []string{"plan"}, prefixes: []string{"plann"}},
	{role: "explorer", prefixes: []string{"explor"}},
	{role: "documentation", exact: []string{"doc", "docs", "document", "documents", "documentation"}},
	{role: "mechanical", prefixes: []string{"mech", "triv"}},
}

// InferSwarmRole classifies a swarm worker name into one of the 10 canonical
// routing roles, defaulting unrecognized names to builder.
func InferSwarmRole(args map[string]any) string {
	tokens := tokenizeRoleHint(stringArgCI(args, "name"))
	if len(tokens) == 0 {
		return "builder"
	}
	for _, m := range swarmRoleMatchers {
		if hasSwarmRoleToken(tokens, m.exact, m.prefixes) {
			return m.role
		}
	}
	return "builder"
}

func isGuardedSwarmRole(role string) bool {
	return models.IsCrossFamilyRole(role) || strings.EqualFold(strings.TrimSpace(role), "dreamer")
}

func checkSwarmModelPolicy(home, action, role string, modelVals []string) (string, bool) {
	explicit := collectExplicitSwarmModels(action, modelVals)
	pol, polErr := loadSwarmModelPolicy(home)
	if polErr != nil {
		return fmt.Sprintf("[MODEL_POLICY] models-policy.json unreadable (%s); refusing swarm %s", oneLineErr(polErr), action), len(explicit) > 0
	}
	if len(explicit) == 0 {
		return "", false
	}
	var cat models.Catalog
	if strings.TrimSpace(home) != "" {
		var catErr error
		cat, _, catErr = models.LoadCatalog(home)
		if catErr != nil {
			return fmt.Sprintf("[MODEL_POLICY] models.json unreadable (%s); refusing swarm %s", oneLineErr(catErr), action), true
		}
	}
	for _, rawModel := range explicit {
		if deny := evaluateSingleSwarmModel(home, action, role, rawModel, pol, cat); deny != "" {
			return deny, true
		}
	}
	return "", true
}

func collectExplicitSwarmModels(action string, modelVals []string) []string {
	var out []string
	for _, raw := range modelVals {
		if models.HasUnsafePolicyRune(raw) {
			out = append(out, raw)
			continue
		}
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" || (action == "add" && m == "auto") {
			continue
		}
		out = append(out, raw)
	}
	return out
}

func loadSwarmModelPolicy(home string) (models.Policy, error) {
	if strings.TrimSpace(home) == "" {
		return models.DefaultPolicy(), nil
	}
	pol, _, err := models.LoadPolicy(home)
	return pol, err
}

func evaluateSingleSwarmModel(home, action, role, rawModel string, pol models.Policy, cat models.Catalog) string {
	resolved := models.ResolveCatalogModelID(cat, rawModel)
	if dec := pol.EvaluateModel(resolved, models.ModeHeadless); !dec.Allowed {
		return fmt.Sprintf("[MODEL_POLICY] swarm %s model=%q blocked (%s): %s", action, rawModel, dec.Rule, dec.Reason)
	}
	if isGuardedSwarmRole(role) && !isExplicitPolicyRoleModel(pol, cat, role, resolved) && isFastExecutionModelForHome(home, resolved) {
		return fmt.Sprintf("[MODEL_OVERRIDE] swarm review/security worker forbids weak model=%q override", rawModel)
	}
	return ""
}

func isExplicitPolicyRoleModel(pol models.Policy, cat models.Catalog, role, resolved string) bool {
	pref, ok := lookupPolicyRolePreference(pol, role)
	if !ok {
		return false
	}
	target := normalizeSwarmPolicyModelID(cat, resolved)
	if target == "" {
		return false
	}
	if pref.Model != "" && normalizeSwarmPolicyModelID(cat, pref.Model) == target {
		return true
	}
	for _, fb := range pref.FallbackModels {
		if fb != "" && normalizeSwarmPolicyModelID(cat, fb) == target {
			return true
		}
	}
	return false
}

func lookupPolicyRolePreference(pol models.Policy, role string) (models.RolePreference, bool) {
	if len(pol.RolePreferences) == 0 {
		return models.RolePreference{}, false
	}
	normRole, err := models.NormalizePolicyRole(role)
	if err != nil {
		return models.RolePreference{}, false
	}
	if pref, ok := pol.RolePreferences[normRole]; ok {
		return pref, true
	}
	for k, pref := range pol.RolePreferences {
		if nk, err := models.NormalizePolicyRole(k); err == nil && nk == normRole {
			return pref, true
		}
	}
	return models.RolePreference{}, false
}

func normalizeSwarmPolicyModelID(cat models.Catalog, raw string) string {
	res := models.ResolveCatalogModelID(cat, raw)
	low := strings.ToLower(strings.TrimSpace(res))
	return strings.TrimSpace(strings.TrimPrefix(low, "models/"))
}

// PickSwarmModel picks an eligible policy-backed model ID and optional fallback reason for role.
func PickSwarmModel(home, role string) (string, string) {
	resolved := strings.TrimSpace(home)
	if resolved == "" {
		return "", ""
	}
	cat, ok, err := models.LoadCatalog(resolved)
	if err != nil || !ok || len(cat.Entries) == 0 {
		return "", ""
	}
	pick, err := models.PickFromCatalogForHome(resolved, cat, role, "")
	if err != nil || pick.Model == "" || models.IsInteractiveOnlyID(pick.Model) {
		return "", ""
	}
	return pick.Model, pick.FallbackReason
}

func pickSwarmModelForSession(home, role, sessionModel string) (string, string) {
	resolved := strings.TrimSpace(home)
	if resolved == "" || strings.TrimSpace(sessionModel) == "" || !models.IsCrossFamilyRole(role) {
		return PickSwarmModel(home, role)
	}
	cat, ok, err := models.LoadCatalog(resolved)
	if err != nil || !ok || len(cat.Entries) == 0 {
		return "", ""
	}
	pol, hasPol, perr := models.LoadPolicy(resolved)
	if perr != nil {
		return "", ""
	}
	if !hasPol {
		return PickSwarmModel(home, role)
	}
	pick, err := models.PickFromEntriesWithPolicy(cat.Entries, cat.Picks, cat.Pools, role, "", models.PickRequest{
		Policy:      &pol,
		CallerModel: sessionModel,
	})
	if err != nil || pick.Model == "" || models.IsInteractiveOnlyID(pick.Model) {
		return "", ""
	}
	return pick.Model, pick.FallbackReason
}

func tokenizeRoleHint(raw string) []string {
	return strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
}

func hasSwarmRoleToken(tokens, exact, prefixes []string) bool {
	for _, tok := range tokens {
		for _, e := range exact {
			if tok == e {
				return true
			}
		}
		for _, p := range prefixes {
			if strings.HasPrefix(tok, p) {
				return true
			}
		}
	}
	return false
}

func subagentCrossFamilyNotice(d Deps, home, subagent, sessionModel string, upgraded bool) string {
	resolved := strings.TrimSpace(home)
	if resolved == "" {
		return ""
	}
	cat, ok, err := models.LoadCatalog(resolved)
	if err != nil || !ok || len(cat.Entries) == 0 {
		return ""
	}
	pick, ok := pickSubagentRoleForHome(resolved, cat, crossFamilyCatalogRole(subagent), sessionModel)
	if !ok {
		return ""
	}
	sessID, sessOrch := catalogSessionIDAndOrch(cat.Entries, sessionModel)
	if !upgraded && !sessOrch && strings.EqualFold(sessID, pick.Model) {
		return ""
	}
	_, pickTag := catalogPickFamilyAndTag(d, cat.Entries, pick.Model)
	return fmt.Sprintf(
		"[CROSS_FAMILY_NOTICE] invoke_subagent only accepts tier enums (inherit/pro/flash) and cannot pin concrete cross-family model %s for %s; use workflows/review_parallel.py, fyr gate --judge, or swarm for concrete cross-family pinning",
		pickTag, subagent,
	)
}

func pickSubagentRoleForHome(home string, cat models.Catalog, role, sessionModel string) (models.RolePick, bool) {
	pol, hasPol, err := models.LoadPolicy(home)
	if err != nil {
		return models.RolePick{}, false
	}
	var pick models.RolePick
	if hasPol {
		pick, err = models.PickFromEntriesWithPolicy(cat.Entries, cat.Picks, cat.Pools, role, "", models.PickRequest{
			Policy:      &pol,
			CallerModel: sessionModel,
		})
	} else {
		pick, err = models.PickFromCatalogForHome(home, cat, role, "")
	}
	if err != nil || strings.TrimSpace(pick.Model) == "" || models.IsInteractiveOnlyID(pick.Model) {
		return models.RolePick{}, false
	}
	return pick, true
}

func catalogPickFamilyAndTag(d Deps, entries []models.CatalogEntry, modelID string) (string, string) {
	s := strings.TrimSpace(modelID)
	for _, e := range entries {
		if strings.EqualFold(e.ID, s) || (e.DisplayName != "" && strings.EqualFold(e.DisplayName, s)) {
			lbl := e.ID
			if e.DisplayName != "" && !strings.EqualFold(e.DisplayName, e.ID) {
				lbl = fmt.Sprintf("%s [%s]", e.ID, vet.CollapseOneLine(d.printable(e.DisplayName), 120))
			}
			if think := telemetry.NormalizeThinking(e.Effort, e.ID); think != "" {
				lbl = fmt.Sprintf("%s, thinking=%s", lbl, think)
			}
			return strings.ToLower(e.Family), lbl
		}
	}
	fam, _, _ := models.ClassifyModel(s, "")
	return fam, s
}

func catalogSessionIDAndOrch(entries []models.CatalogEntry, modelName string) (string, bool) {
	s := strings.TrimSpace(modelName)
	if s == "" {
		return "", false
	}
	for _, e := range entries {
		if strings.EqualFold(e.ID, s) || (e.DisplayName != "" && strings.EqualFold(e.DisplayName, s)) {
			orch := e.InteractiveOnly || e.Mode == "orchestrator" || e.Effort == "orchestrator" || models.IsInteractiveOnlyID(e.ID)
			return e.ID, orch
		}
	}
	_, _, eff := models.ClassifyModel(s, "")
	return s, models.IsInteractiveOnlyID(s) || eff == "orchestrator"
}

func crossFamilyCatalogRole(subagent string) string {
	switch strings.ToLower(strings.TrimSpace(subagent)) {
	case "reviewer":
		return "reviewer"
	case "security":
		return "security"
	case "verifier":
		return "verifier"
	case "dreamer":
		return "dreamer"
	default:
		return "judge"
	}
}
