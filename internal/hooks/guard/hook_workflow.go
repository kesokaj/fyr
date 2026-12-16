package guard

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/vet"
)

// WorkflowInput carries home, dir, and tool call args for run_workflow guarding.
type WorkflowInput struct {
	Home     string
	Dir      string
	ToolArgs map[string]any
}

// WorkflowDeps supplies model-policy and decision-writer callbacks for run_workflow guarding.
type WorkflowDeps struct {
	EffectiveSessionModel  func() string
	NeedsGuardedProUpgrade func(home, modelName string) bool
	IsModelGuardedSubagent func(name string) bool
	FormatModelTag         func(home, raw string) string
	SanitizePrintable      func(s string) string
	WriteDecision          func(out io.Writer, decision, reason string) error
	WriteDecisionOverwrite func(out io.Writer, decision, reason string, overwrite map[string]any)
}

type workflowArg struct {
	kwName   string
	raw      string
	valStart int
	valEnd   int
}

type workflowPatch struct {
	start int
	end   int
	repl  string
	kind  string
}

// IsBrowserSubagent reports whether name refers to the browser subagent.
func IsBrowserSubagent(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "browser", "browser_subagent":
		return true
	default:
		return false
	}
}

// IsFlashTierAlias reports whether raw is a bare flash tier alias.
func IsFlashTierAlias(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "flash", "flash_lite", "flash-lite":
		return true
	default:
		return false
	}
}

// PolicyRestrictsModels reports whether home configures model/family restrictions
// (or an unreadable policy file), disabling bare "pro" tier-alias rewrites.
func PolicyRestrictsModels(home string) bool {
	if strings.TrimSpace(home) == "" {
		return false
	}
	pol, hasPol, err := models.LoadPolicy(home)
	if err != nil {
		return true
	}
	return hasPol && pol.RestrictsModels()
}

// IsFlashAliasBlockedByPolicy reports whether models-policy.json under home blocks
// any active catalog flash model (or rejects flash when no catalog flash entries exist).
func IsFlashAliasBlockedByPolicy(home string) (bool, string) {
	resolved := strings.TrimSpace(home)
	if resolved == "" {
		return false, ""
	}
	pol, hasPol, err := models.LoadPolicy(resolved)
	if err != nil {
		return true, "models-policy.json unreadable"
	}
	if !hasPol {
		return false, ""
	}
	return evaluateFlashPolicyAgainstCatalog(resolved, pol)
}

func evaluateFlashPolicyAgainstCatalog(home string, pol models.Policy) (bool, string) {
	cat, hasCat, _ := models.LoadCatalog(home)
	if hasCat {
		sawFlash := false
		for _, e := range cat.Entries {
			if !isActiveCatalogFlashEntry(e) {
				continue
			}
			sawFlash = true
			if dec := pol.EvaluateModel(e.ID, models.ModeHeadless); !dec.Allowed {
				return true, dec.Rule
			}
		}
		if sawFlash {
			return false, ""
		}
	}
	dec := pol.EvaluateModel("gemini-3.8-flash-medium", models.ModeHeadless)
	if !dec.Allowed {
		return true, dec.Rule
	}
	return false, ""
}

func isActiveCatalogFlashEntry(e models.CatalogEntry) bool {
	if e.InteractiveOnly || models.IsInteractiveOnlyID(e.ID) {
		return false
	}
	if e.Status != "" && !strings.EqualFold(e.Status, "active") {
		return false
	}
	return strings.EqualFold(e.Tier, "flash") || strings.Contains(strings.ToLower(e.ID), "flash")
}

type workflowCallSpan struct {
	start     int
	end       int
	inFString bool
}

func validateWorkflowPolicyDeps(deps WorkflowDeps) string {
	switch {
	case deps.NeedsGuardedProUpgrade == nil:
		return "[MODEL_OVERRIDE] run_workflow guard misconfigured: missing NeedsGuardedProUpgrade callback."
	case deps.IsModelGuardedSubagent == nil:
		return "[MODEL_OVERRIDE] run_workflow guard misconfigured: missing IsModelGuardedSubagent callback."
	default:
		return ""
	}
}

func validateWorkflowDeps(deps WorkflowDeps) string {
	if deny := validateWorkflowPolicyDeps(deps); deny != "" {
		return deny
	}
	if deps.WriteDecisionOverwrite == nil {
		return "[MODEL_OVERRIDE] run_workflow guard misconfigured: missing WriteDecisionOverwrite callback."
	}
	return ""
}

// HandlePreToolWorkflow validates and optionally rewrites guarded agent() calls in run_workflow scripts.
func HandlePreToolWorkflow(in WorkflowInput, deps WorkflowDeps, out io.Writer) error {
	if deps.WriteDecision == nil {
		return errors.New("[MODEL_OVERRIDE] run_workflow guard misconfigured: missing WriteDecision callback")
	}
	if deny := validateWorkflowDeps(deps); deny != "" {
		return deps.WriteDecision(out, "deny", deny)
	}
	src, loadDeny := loadWorkflowScriptSource(in.Home, in.Dir, in.ToolArgs)
	if loadDeny != "" {
		return deps.WriteDecision(out, "deny", loadDeny)
	}
	if strings.TrimSpace(src.script) == "" {
		return deps.WriteDecision(out, "allow", "")
	}
	sessionModel := ""
	if deps.EffectiveSessionModel != nil {
		sessionModel = deps.EffectiveSessionModel()
	}
	denyReason, patches := inspectWorkflowScript(in.Home, src.script, sessionModel, src.isInline, src.isInstalled, deps)
	if denyReason != "" {
		return deps.WriteDecision(out, "deny", denyReason)
	}
	if len(patches) > 0 && src.isInline {
		rewritten := applyWorkflowPatches(src.script, patches)
		cloned := maps.Clone(in.ToolArgs)
		if cloned == nil {
			cloned = map[string]any{}
		}
		cloned[src.inlineKey] = rewritten
		reason := formatWorkflowPatchReason(deps, in.Home, sessionModel, patches)
		deps.WriteDecisionOverwrite(out, "allow", reason, cloned)
		return nil
	}
	return deps.WriteDecision(out, "allow", "")
}

func formatWorkflowPatchReason(deps WorkflowDeps, home, sessionModel string, patches []workflowPatch) string {
	hasInherit, hasPro := false, false
	for _, p := range patches {
		if p.kind == "inherit" {
			hasInherit = true
		} else {
			hasPro = true
		}
	}
	if hasInherit && !hasPro {
		return `[MODEL_POLICY] rewrote browser run_workflow subagent(s) from flash alias to model="inherit"`
	}
	base := fmt.Sprintf("[AUTO_MODEL_UPGRADE] upgraded guarded run_workflow subagent(s) from %s to model=\"pro\"", formatWorkflowModelTag(deps, home, sessionModel))
	if hasInherit {
		return base + `; [MODEL_POLICY] rewrote browser subagent(s) to model="inherit"`
	}
	return base
}

func formatWorkflowModelTag(deps WorkflowDeps, home, model string) string {
	if deps.FormatModelTag != nil {
		return deps.FormatModelTag(home, model)
	}
	return strings.TrimSpace(model)
}

func sanitizeWorkflowText(deps WorkflowDeps, s string) string {
	if deps.SanitizePrintable != nil {
		return deps.SanitizePrintable(s)
	}
	return s
}

type workflowScriptSource struct {
	script      string
	inlineKey   string
	isInline    bool
	isInstalled bool
}

func isWorkflowScriptKey(k string) bool {
	return strings.EqualFold(strings.TrimSpace(k), "script")
}

func isWorkflowScriptPathKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "scriptpath", "script_path":
		return true
	default:
		return false
	}
}

func selectWorkflowScriptArg(args map[string]any) (key, val string, isInline bool, deny string) {
	count := 0
	for k, v := range args {
		inl := isWorkflowScriptKey(k)
		if (!inl && !isWorkflowScriptPathKey(k)) || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			if strings.TrimSpace(fmt.Sprint(v)) != "" {
				return "", "", false, "[MODEL_OVERRIDE] run_workflow Script/ScriptPath argument must be a string."
			}
			continue
		}
		if strings.TrimSpace(s) == "" {
			continue
		}
		count++
		key, val, isInline = k, s, inl
	}
	if count > 1 {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow forbids multiple Script/ScriptPath arguments; pass exactly one of Script or ScriptPath."
	}
	if !isInline {
		val = strings.TrimSpace(val)
	}
	return key, val, isInline, ""
}

func loadWorkflowScriptSource(home, dir string, args map[string]any) (workflowScriptSource, string) {
	key, val, isInline, argDeny := selectWorkflowScriptArg(args)
	if argDeny != "" {
		return workflowScriptSource{}, argDeny
	}
	if val == "" {
		return workflowScriptSource{}, ""
	}
	if isInline {
		return workflowScriptSource{script: val, inlineKey: key, isInline: true}, ""
	}
	rootDir, rel, isInstalled, deny := resolveAllowedWorkflowRoot(home, dir, val)
	if deny != "" {
		return workflowScriptSource{}, deny
	}
	src, readDeny := readContainedWorkflowScript(rootDir, rel, isInstalled)
	if readDeny != "" {
		return workflowScriptSource{}, readDeny
	}
	return workflowScriptSource{script: src, isInstalled: isInstalled}, ""
}

func resolveAllowedWorkflowRoot(home, dir, path string) (string, string, bool, string) {
	if strings.TrimSpace(dir) != "" {
		cleanDir, err := filepath.Abs(dir)
		if err != nil {
			return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses unreadable ScriptPath."
		}
		if rel, contained, deny := matchContainedWorkspaceScript(cleanDir, path); contained || deny != "" {
			return cleanDir, rel, false, deny
		}
	}
	if !filepath.IsAbs(path) {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath outside workspace directory."
	}
	if strings.TrimSpace(home) != "" {
		if wfDir, rel, matched, deny := matchInstalledWorkflowScript(home, path); matched || deny != "" {
			return wfDir, rel, true, deny
		}
	}
	return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath outside workspace or installed workflows directory."
}

func matchContainedWorkspaceScript(cleanDir, path string) (string, bool, string) {
	if hasDotDotSegment(path) {
		return "", true, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath with '..' segment."
	}
	absPath := path
	if !filepath.IsAbs(absPath) {
		absPath = filepath.Join(cleanDir, absPath)
	}
	rel, err := filepath.Rel(cleanDir, filepath.Clean(absPath))
	if err != nil || !isContainedRelPath(rel) {
		return "", false, ""
	}
	if hasSymlinkRelSegment(cleanDir, rel) {
		return "", true, "[MODEL_OVERRIDE] run_workflow refuses symlink ScriptPath; pass a regular workspace file."
	}
	return rel, true, ""
}

func matchInstalledWorkflowScript(home, path string) (string, string, bool, string) {
	if hasDotDotSegment(path) {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath with '..' segment."
	}
	cleanHome, err := filepath.Abs(home)
	if err != nil {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses unreadable ScriptPath."
	}
	wfRelFromHome := filepath.Join(".gemini", "config", "workflows")
	wfDir := filepath.Join(cleanHome, wfRelFromHome)
	rel, err := filepath.Rel(wfDir, filepath.Clean(path))
	if err != nil || !isContainedRelPath(rel) {
		return "", "", false, ""
	}
	if hasSymlinkRelSegment(cleanHome, wfRelFromHome) || !isRegularDirNoSymlink(wfDir) {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses symlink or invalid installed workflows directory."
	}
	if hasSymlinkRelSegment(wfDir, rel) {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses symlink ScriptPath; pass a regular .py workflow file."
	}
	if filepath.Ext(rel) != ".py" {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses non-.py ScriptPath in installed workflows directory."
	}
	fi, err := os.Lstat(filepath.Join(wfDir, rel))
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses missing, non-regular, or > 1 MiB installed workflow ScriptPath."
	}
	return wfDir, rel, true, ""
}

func isContainedRelPath(rel string) bool {
	return rel != "" && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(rel)
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasSymlinkRelSegment(baseDir, rel string) bool {
	cur := baseDir
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func readContainedWorkflowScript(cleanDir, rel string, requireRegular bool) (string, string) {
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		if !requireRegular && errors.Is(err, os.ErrNotExist) {
			return "", ""
		}
		return "", "[MODEL_OVERRIDE] run_workflow refuses unreadable ScriptPath."
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		if !requireRegular && errors.Is(err, os.ErrNotExist) {
			return "", ""
		}
		return "", "[MODEL_OVERRIDE] run_workflow refuses symlink or unreadable ScriptPath."
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "[MODEL_OVERRIDE] run_workflow failed to stat ScriptPath."
	}
	if !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return "", "[MODEL_OVERRIDE] run_workflow refuses non-regular or > 1 MiB ScriptPath."
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return "", "[MODEL_OVERRIDE] run_workflow failed to read ScriptPath."
	}
	if len(data) > 1<<20 {
		return "", "[MODEL_OVERRIDE] run_workflow refuses non-regular or > 1 MiB ScriptPath."
	}
	return string(data), ""
}

func inspectWorkflowScript(home, src, modelName string, isInline, isInstalled bool, deps WorkflowDeps) (string, []workflowPatch) {
	if deny := validateWorkflowPolicyDeps(deps); deny != "" {
		return deny, nil
	}
	spans, scanDeny := scanWorkflowAgentCalls(src)
	if scanDeny != "" {
		return scanDeny, nil
	}
	fast := !PolicyRestrictsModels(home) && deps.NeedsGuardedProUpgrade(home, modelName)
	return collectWorkflowScriptPatches(home, src, modelName, fast, isInline, isInstalled, spans, deps)
}

func collectWorkflowScriptPatches(home, src, modelName string, fast, isInline, isInstalled bool, spans []workflowCallSpan, deps WorkflowDeps) (string, []workflowPatch) {
	var (
		proDeny string
		patches []workflowPatch
	)
	for _, sp := range spans {
		denyOverride, denyPro, patch := inspectSingleAgentCall(home, src, [2]int{sp.start, sp.end}, modelName, fast, isInline, isInstalled, deps)
		if denyOverride != "" {
			return denyOverride, nil
		}
		if fDeny := workflowFStringPatchDeny(deps, home, modelName, sp.inFString, patch); fDeny != "" {
			return fDeny, nil
		}
		if denyPro != "" && proDeny == "" {
			proDeny = denyPro
		}
		if patch != nil {
			patches = append(patches, *patch)
		}
	}
	if proDeny != "" {
		return proDeny, nil
	}
	return "", patches
}

func workflowFStringPatchDeny(deps WorkflowDeps, home, modelName string, inFString bool, patch *workflowPatch) string {
	if !inFString || patch == nil {
		return ""
	}
	if patch.kind == "inherit" {
		return `[MODEL_POLICY] run_workflow browser subagent requires explicit model="inherit" inside f-string call.`
	}
	return fmt.Sprintf("[AUTO_SUBAGENT_PRO] fast session (%s) requires explicit model=\"pro\" (not \"inherit\") inside f-string run_workflow call.", formatWorkflowModelTag(deps, home, modelName))
}

func inspectSingleAgentCall(home, src string, sp [2]int, modelName string, fast, isInline, isInstalled bool, deps WorkflowDeps) (string, string, *workflowPatch) {
	args := splitPythonCallArgs(src, sp[0], sp[1])
	if hasPythonKwargsSplat(args) {
		return "[MODEL_OVERRIDE] run_workflow subagent forbids *args/**kwargs splat that could override type_name or model.", "", nil
	}
	typeArg := findWorkflowArg(args, "type_name", 3)
	mArg := findWorkflowArg(args, "model", 5)
	if typeArg == nil || isPythonNone(typeArg.raw) {
		polDeny, polPatch := inspectWorkflowModelPolicy(home, "self", mArg, false, isInline, isInstalled)
		return polDeny, "", polPatch
	}
	typeName, typeIsLit := unquotePythonLiteral(typeArg.raw)
	typeName = strings.TrimSpace(typeName)
	if !typeIsLit {
		return inspectNonLiteralTypeAgent(home, typeArg, mArg, args, modelName, fast, isInline, isInstalled, deps)
	}
	if deps.IsModelGuardedSubagent == nil {
		return "[MODEL_OVERRIDE] run_workflow guard misconfigured: missing IsModelGuardedSubagent callback.", "", nil
	}
	guarded := deps.IsModelGuardedSubagent(typeName)
	if polDeny, polPatch := inspectWorkflowModelPolicy(home, typeName, mArg, guarded, isInline, isInstalled); polDeny != "" || polPatch != nil {
		return polDeny, "", polPatch
	}
	if !guarded {
		return "", "", nil
	}
	return inspectGuardedModelArg(home, typeName, mArg, modelName, fast, isInline, deps)
}

func inspectWorkflowModelPolicy(home, typeName string, mArg *workflowArg, guarded, isInline, isInstalled bool) (string, *workflowPatch) {
	if mArg == nil || isPythonNone(mArg.raw) {
		return "", nil
	}
	mVal, isLit := unquotePythonLiteral(mArg.raw)
	if !isLit {
		return inspectWorkflowNonLiteralModel(home, typeName, mArg.raw, isInline, isInstalled), nil
	}
	if models.HasUnsafePolicyRune(mVal) {
		return evaluateWorkflowConcreteModel(home, typeName, mVal)
	}
	trimmed := strings.TrimSpace(mVal)
	if trimmed == "" || strings.EqualFold(trimmed, "inherit") {
		return "", nil
	}
	if IsFlashTierAlias(trimmed) {
		return inspectWorkflowFlashAlias(home, typeName, mArg, trimmed, guarded, isInline)
	}
	if models.IsTierAlias(trimmed) {
		return inspectWorkflowTierAlias(home, typeName, trimmed, guarded), nil
	}
	return evaluateWorkflowConcreteModel(home, typeName, mVal)
}

func inspectWorkflowNonLiteralModel(home, typeName, rawExpr string, isInline, isInstalled bool) string {
	if isInstalled || !PolicyRestrictsModels(home) {
		return ""
	}
	kind := "inline"
	if !isInline {
		kind = "workspace ScriptPath"
	}
	return fmt.Sprintf("[MODEL_POLICY] %s run_workflow subagent %q forbids non-literal model=%s under active models-policy.json; omit model or pass \"inherit\".", kind, typeName, vet.CollapseOneLine(rawExpr, 64))
}

func inspectWorkflowTierAlias(home, typeName, trimmed string, guarded bool) string {
	if !PolicyRestrictsModels(home) {
		return ""
	}
	if guarded {
		return fmt.Sprintf("[MODEL_POLICY] run_workflow subagent %q forbids tier alias model=%q under active models-policy.json; omit model or pass \"inherit\".", typeName, trimmed)
	}
	return fmt.Sprintf("[MODEL_POLICY] run_workflow subagent %q forbids tier alias model=%q under active models-policy.json; omit model, pass \"inherit\", or use an allowed concrete model.", typeName, trimmed)
}

func inspectWorkflowFlashAlias(home, typeName string, mArg *workflowArg, mVal string, guarded, isInline bool) (string, *workflowPatch) {
	blocked, why := IsFlashAliasBlockedByPolicy(home)
	if !blocked {
		return "", nil
	}
	if IsBrowserSubagent(typeName) {
		if isInline {
			return "", &workflowPatch{start: mArg.valStart, end: mArg.valEnd, repl: `"inherit"`, kind: "inherit"}
		}
		return fmt.Sprintf("[MODEL_POLICY] run_workflow browser subagent forbids model=%q (%s); use model=\"inherit\".", mVal, why), nil
	}
	if guarded {
		return fmt.Sprintf("[MODEL_POLICY] run_workflow subagent %q forbids model=%q (%s); omit model or pass \"inherit\".", typeName, mVal, why), nil
	}
	return fmt.Sprintf("[MODEL_POLICY] run_workflow subagent %q forbids model=%q (%s); omit model, pass \"inherit\", or use an allowed concrete model.", typeName, mVal, why), nil
}

func evaluateWorkflowConcreteModel(home, typeName, rawModel string) (string, *workflowPatch) {
	pol := models.DefaultPolicy()
	resolved := rawModel
	if h := strings.TrimSpace(home); h != "" {
		loaded, _, err := models.LoadPolicy(h)
		if err != nil {
			return fmt.Sprintf("[MODEL_POLICY] models-policy.json unreadable; refusing run_workflow subagent %q model=%q.", typeName, rawModel), nil
		}
		pol = loaded
		if cat, ok, catErr := models.LoadCatalog(h); catErr == nil && ok {
			resolved = models.ResolveCatalogModelID(cat, rawModel)
		}
	}
	if dec := pol.EvaluateModel(resolved, models.ModeHeadless); !dec.Allowed {
		return fmt.Sprintf("[MODEL_POLICY] run_workflow subagent %q model=%q blocked (%s): %s", typeName, rawModel, dec.Rule, dec.Reason), nil
	}
	return "", nil
}

func guardedModelHint(home string) string {
	if PolicyRestrictsModels(home) {
		return `omit model or pass "inherit".`
	}
	return `omit model or pass "inherit" (or "pro" on fast turns).`
}

func nonLiteralTypeModelHint(home string, literal bool) string {
	if PolicyRestrictsModels(home) {
		if literal {
			return `omit model or pass literal "inherit".`
		}
		return `omit model or pass "inherit".`
	}
	if literal {
		return `pass literal "pro" or "inherit".`
	}
	return `pass "pro" or "inherit".`
}

func inspectGuardedModelArg(home, typeName string, mArg *workflowArg, modelName string, fast, isInline bool, deps WorkflowDeps) (string, string, *workflowPatch) {
	if mArg == nil || isPythonNone(mArg.raw) {
		if fast {
			return "", fmt.Sprintf("[AUTO_SUBAGENT_PRO] fast session (%s) forbids omitted model on guarded run_workflow subagent %q; pass model=\"pro\".", formatWorkflowModelTag(deps, home, modelName), typeName), nil
		}
		return "", "", nil
	}
	mVal, isLit := unquotePythonLiteral(mArg.raw)
	if !isLit {
		safeExpr := vet.CollapseOneLine(sanitizeWorkflowText(deps, mArg.raw), 64)
		return fmt.Sprintf("[MODEL_OVERRIDE] run_workflow subagent %q forbids non-literal model=%s; %s", typeName, safeExpr, guardedModelHint(home)), "", nil
	}
	if isBlockedWorkflowModel(mVal) {
		safeVal := vet.CollapseOneLine(sanitizeWorkflowText(deps, mVal), 64)
		return fmt.Sprintf("[MODEL_OVERRIDE] run_workflow subagent %q forbids model=%q; %s", typeName, safeVal, guardedModelHint(home)), "", nil
	}
	return "", "", nil
}

func inspectNonLiteralTypeAgent(home string, typeArg, mArg *workflowArg, args []workflowArg, modelName string, fast, isInline, isInstalled bool, deps WorkflowDeps) (string, string, *workflowPatch) {
	if hasPythonKwargsSplat(args) {
		safeType := vet.CollapseOneLine(sanitizeWorkflowText(deps, typeArg.raw), 64)
		return fmt.Sprintf("[MODEL_OVERRIDE] run_workflow subagent type_name=%s forbids **kwargs splat.", safeType), "", nil
	}
	if polDeny, polPatch := inspectWorkflowModelPolicy(home, vet.CollapseOneLine(sanitizeWorkflowText(deps, typeArg.raw), 64), mArg, true, isInline, isInstalled); polDeny != "" || polPatch != nil {
		return polDeny, "", polPatch
	}
	if mArg == nil || isPythonNone(mArg.raw) {
		if fast {
			safeType := vet.CollapseOneLine(sanitizeWorkflowText(deps, typeArg.raw), 64)
			if !isInline {
				return "", fmt.Sprintf("[AUTO_SUBAGENT_PRO] fast session (%s) requires explicit model=\"pro\" inside ScriptPath for dynamic subagent %s.", formatWorkflowModelTag(deps, home, modelName), safeType), nil
			}
			return fmt.Sprintf("[MODEL_OVERRIDE] fast session (%s) requires explicit model=\"pro\" on inline run_workflow dynamic subagent %s.", formatWorkflowModelTag(deps, home, modelName), safeType), "", nil
		}
		return "", "", nil
	}
	mVal, isLit := unquotePythonLiteral(mArg.raw)
	if !isLit {
		safeType := vet.CollapseOneLine(sanitizeWorkflowText(deps, typeArg.raw), 64)
		safeExpr := vet.CollapseOneLine(sanitizeWorkflowText(deps, mArg.raw), 64)
		return fmt.Sprintf("[MODEL_OVERRIDE] run_workflow subagent type_name=%s forbids non-literal model=%s; %s", safeType, safeExpr, nonLiteralTypeModelHint(home, true)), "", nil
	}
	if isBlockedWorkflowModel(mVal) {
		safeType := vet.CollapseOneLine(sanitizeWorkflowText(deps, typeArg.raw), 64)
		safeVal := vet.CollapseOneLine(sanitizeWorkflowText(deps, mVal), 64)
		return fmt.Sprintf("[MODEL_OVERRIDE] run_workflow subagent type_name=%s forbids model=%q; %s", safeType, safeVal, nonLiteralTypeModelHint(home, false)), "", nil
	}
	return "", "", nil
}

func hasPythonKwargsSplat(args []workflowArg) bool {
	for _, a := range args {
		if a.kwName == "" && strings.HasPrefix(strings.TrimSpace(a.raw), "*") {
			return true
		}
	}
	return false
}

func isBlockedWorkflowModel(val string) bool {
	v := strings.ToLower(strings.TrimSpace(val))
	if v == "" || v == "inherit" || v == "pro" {
		return false
	}
	return true
}

func findWorkflowArg(args []workflowArg, kw string, pos int) *workflowArg {
	for i := range args {
		if args[i].kwName == kw {
			return &args[i]
		}
	}
	for i := range args {
		if args[i].kwName == "" && i == pos {
			return &args[i]
		}
	}
	return nil
}

func applyWorkflowPatches(src string, patches []workflowPatch) string {
	out := src
	for i := len(patches) - 1; i >= 0; i-- {
		p := patches[i]
		out = out[:p.start] + p.repl + out[p.end:]
	}
	return out
}
