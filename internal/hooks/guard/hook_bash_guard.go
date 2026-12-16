package guard

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/readledger"
)

type bashGuardCtx struct {
	home string
}

var bashCmdArgKeys = []string{"CommandLine", "commandLine", "command_line", "Command", "command", "cmd"}

// ExtractBashCmdArg returns the key and command string from a shell tool's args map.
func ExtractBashCmdArg(args map[string]any) (string, string) {
	for _, k := range bashCmdArgKeys {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			return k, s
		}
	}
	return "", ""
}

// CheckInteractiveBashGuard inspects a shell tool's args for interactive/git-safety/relay hazards or git prompt guards.
func CheckInteractiveBashGuard(args map[string]any) (string, map[string]any) {
	return CheckInteractiveBashGuardForHome("", args)
}

// CheckInteractiveBashGuardForHome inspects a shell tool's args with home-scoped model policy enforcement.
func CheckInteractiveBashGuardForHome(home string, args map[string]any) (string, map[string]any) {
	key, cmd := ExtractBashCmdArg(args)
	if key == "" {
		return "", nil
	}
	reason, needPromptGuard := InspectBashCommandTreeForHome(home, cmd)
	if reason != "" {
		return reason, nil
	}
	if needPromptGuard {
		cloned := maps.Clone(args)
		cloned[key] = "export GIT_TERMINAL_PROMPT=0; " + cmd
		return "", cloned
	}
	return "", nil
}

// InspectBashCommandTree analyzes a shell command tree for interactive prompts, git safety, or relay violations.
func InspectBashCommandTree(cmd string) (string, bool) {
	return InspectBashCommandTreeForHome("", cmd)
}

// InspectBashCommandTreeForHome analyzes a shell command tree with home-scoped model policy enforcement.
func InspectBashCommandTreeForHome(home, cmd string) (string, bool) {
	return (bashGuardCtx{home: home}).inspectBashCommandTreeDepth(cmd, 0, "")
}

func needsGitPromptGuard(rest []string, stripRedirs bool) bool {
	sub, _ := skipGitGlobalFlags(rest, stripRedirs)
	return slices.Contains([]string{"fetch", "pull", "push", "clone", "submodule", "ls-remote"}, sub)
}

func isExportEnvAssign(toks []string, name string) bool {
	if len(toks) < 2 || toks[0] != "export" {
		return false
	}
	prefix := name + "="
	for _, t := range toks[1:] {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

func hasLeadingEnvAssign(toks []string, name string) bool {
	prefix := name + "="
	for i := 0; i < len(toks); i++ {
		t := strings.TrimLeft(toks[i], "({")
		if strings.HasPrefix(t, prefix) {
			return true
		}
		if readledger.IsEnvAssignToken(t) || t == "export" || t == "command" || t == "exec" || t == "time" || t == "env" ||
			t == "-i" || t == "-0" || t == "-p" || t == "--ignore-environment" || t == "--null" ||
			strings.HasPrefix(t, "--unset=") || strings.HasPrefix(t, "--chdir=") {
			continue
		}
		if (t == "-u" || t == "--unset" || t == "-C" || t == "--chdir" || t == "-a") && i+1 < len(toks) {
			i++
			continue
		}
		return false
	}
	return false
}

// UnwrapSegmentCommand strips leading env assignments, control keywords, and transparent wrapper commands.
func UnwrapSegmentCommand(toks []string) (string, []string) {
	ur := unwrapSegmentCommandMode(toks, nil, "", true, true)
	return ur.cmd, ur.rest
}

// UnwrapEnvOrExec strips flags from env, exec, command, or time wrappers.
func UnwrapEnvOrExec(kind string, toks []string) []string {
	return unwrapEnvOrExecDetailed(kind, toks, nil, true).toks
}

func isIgnoredEnvExecFlag(kind, a string) bool {
	if isGuardEnvAssignToken(a) {
		return true
	}
	switch kind {
	case "command", "time":
		return a == "-p"
	case "exec":
		return a == "-c" || a == "-l"
	default:
		return false
	}
}

func (g bashGuardCtx) checkInteractiveSegment(cmd string, args []string, argsExp []tokenExpandInfo, stripRedirs bool) string {
	switch cmd {
	case "vim", "nvim", "vi", "nano", "less", "more":
		return "[INTERACTIVE_STDIN] interactive editor/pager " + cmd + " blocks on stdin; use non-interactive read/edit tools"
	case "sudo":
		if !hasNonInteractiveSudoFlag(args) {
			return "[INTERACTIVE_STDIN] sudo without -n/--non-interactive may prompt for input"
		}
	case "read":
		if hasReadPromptFlag(args) {
			return "[INTERACTIVE_STDIN] interactive read -p prompts on stdin; pass values non-interactively"
		}
	case "ssh":
		return checkInteractiveSSH(args)
	case "git":
		return checkInteractiveGitSegment(args, stripRedirs)
	case "curl":
		return g.checkCurlCreateConversationGuard(args, argsExp)
	}
	return ""
}

type curlDataPayload struct {
	raw    string
	hasExp bool
}

func (g bashGuardCtx) checkCurlCreateConversationGuard(args []string, argsExp []tokenExpandInfo) string {
	if !curlArgsTargetCreateConversation(args) {
		return ""
	}
	if curlArgsUseUnverifiableFlag(args) {
		return `[MODEL_POLICY] raw curl CreateConversation request with -K/--config, --next/-:, -T/--upload-file, or -F/--form cannot verify concrete "model"; pass inline JSON with an allowed concrete model ID or use fyr continue spawn`
	}
	payloads := extractCurlDataPayloads(args, argsExp)
	if len(payloads) == 0 {
		return `[MODEL_POLICY] raw curl CreateConversation request omits concrete "model"; pass an allowed concrete model ID`
	}
	for _, p := range payloads {
		if p.hasExp {
			return `[MODEL_POLICY] raw curl CreateConversation request data payload uses shell expansion; pass a literal JSON body with an allowed concrete "model" or use fyr continue spawn`
		}
		if deny := g.checkCreateConversationJSONModel(p.raw); deny != "" {
			return deny
		}
	}
	return ""
}

func curlArgsTargetCreateConversation(args []string) bool {
	for _, a := range args {
		if strings.Contains(strings.ToLower(a), "createconversation") {
			return true
		}
	}
	return false
}

func curlArgsUseUnverifiableFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if _, consumed, ok := parseCurlDataFlagAt(args, nil, i); ok {
			i += consumed
			continue
		}
		if isCurlUnverifiableFlag(a) {
			return true
		}
	}
	return false
}

func isCurlUnverifiableFlag(a string) bool {
	switch a {
	case "-K", "--config", "-:", "--next", "-T", "--upload-file", "-F", "--form", "--form-string":
		return true
	}
	for _, pfx := range []string{"--config=", "--upload-file=", "--form=", "--form-string="} {
		if strings.HasPrefix(a, pfx) {
			return true
		}
	}
	return strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 1 && curlShortBundleHasUnverifiable(a[1:])
}

func curlShortBundleHasUnverifiable(flags string) bool {
	for _, r := range flags {
		if r == 'K' || r == ':' || r == 'T' || r == 'F' {
			return true
		}
		if strings.ContainsRune("dHuAeboCwXm", r) {
			return false
		}
	}
	return false
}

func extractCurlDataPayloads(args []string, argsExp []tokenExpandInfo) []curlDataPayload {
	var payloads []curlDataPayload
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if p, consumed, ok := parseCurlDataFlagAt(args, argsExp, i); ok {
			payloads = append(payloads, p)
			i += consumed
		}
	}
	return payloads
}

func curlTokenHasExp(argsExp []tokenExpandInfo, idx int) bool {
	return idx >= 0 && idx < len(argsExp) && argsExp[idx].hasAny()
}

func parseCurlDataFlagAt(args []string, argsExp []tokenExpandInfo, i int) (curlDataPayload, int, bool) {
	a := args[i]
	valFlags := []string{"-d", "--data", "--data-raw", "--data-binary", "--data-ascii", "--data-urlencode", "--json"}
	if slices.Contains(valFlags, a) {
		return consumeCurlNextArgPayload(args, argsExp, i), min(1, len(args)-1-i), true
	}
	for _, f := range valFlags[1:] {
		if strings.HasPrefix(a, f+"=") {
			return curlDataPayload{raw: a[len(f)+1:], hasExp: curlTokenHasExp(argsExp, i)}, 0, true
		}
	}
	return parseCurlShortDataFlag(args, argsExp, i)
}

func consumeCurlNextArgPayload(args []string, argsExp []tokenExpandInfo, i int) curlDataPayload {
	if i+1 < len(args) {
		hasExp := curlTokenHasExp(argsExp, i) || curlTokenHasExp(argsExp, i+1)
		return curlDataPayload{raw: args[i+1], hasExp: hasExp}
	}
	return curlDataPayload{hasExp: curlTokenHasExp(argsExp, i)}
}

func parseCurlShortDataFlag(args []string, argsExp []tokenExpandInfo, i int) (curlDataPayload, int, bool) {
	a := args[i]
	if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") || len(a) < 3 {
		return curlDataPayload{}, 0, false
	}
	for j := 1; j < len(a); j++ {
		if a[j] == 'd' {
			if j+1 < len(a) {
				return curlDataPayload{raw: a[j+1:], hasExp: curlTokenHasExp(argsExp, i)}, 0, true
			}
			return consumeCurlNextArgPayload(args, argsExp, i), min(1, len(args)-1-i), true
		}
		if strings.ContainsRune("HFuAeboCwXmTK:", rune(a[j])) {
			return curlDataPayload{}, 0, false
		}
	}
	return curlDataPayload{}, 0, false
}

func (g bashGuardCtx) checkCreateConversationJSONModel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return `[MODEL_POLICY] raw curl CreateConversation request has empty body; pass JSON with an allowed concrete "model"`
	}
	if strings.HasPrefix(trimmed, "@") {
		return `[MODEL_POLICY] raw curl CreateConversation request with @file/@- body cannot verify concrete "model"; pass inline JSON with an allowed concrete model ID or use fyr continue spawn`
	}
	modelVal, deny := extractCreateConversationModel(trimmed)
	if deny != "" {
		return deny
	}
	return evaluateCreateConversationModel(g.home, modelVal)
}

func extractCreateConversationModel(trimmed string) (string, string) {
	const badBody = `[MODEL_POLICY] raw curl CreateConversation request body must be JSON with an allowed concrete "model" field`
	dec := json.NewDecoder(strings.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return "", badBody
	}
	found, modelVal, deny := scanCreateConversationModelFields(dec, badBody)
	if deny != "" {
		return "", deny
	}
	if endTok, err := dec.Token(); err != nil || endTok != json.Delim('}') {
		return "", badBody
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", badBody
	}
	if found == 0 {
		return "", `[MODEL_POLICY] raw curl CreateConversation request omits concrete "model"; pass an allowed concrete model ID`
	}
	return modelVal, ""
}

func scanCreateConversationModelFields(dec *json.Decoder, badBody string) (int, string, string) {
	found, modelVal := 0, ""
	for dec.More() {
		key, rawVal, ok := readCreateConversationKeyVal(dec)
		if !ok {
			return 0, "", badBody
		}
		if !strings.EqualFold(key, "model") {
			continue
		}
		found++
		if found > 1 {
			return 0, "", `[MODEL_POLICY] raw curl CreateConversation request has duplicate "model" JSON keys; pass one allowed concrete "model"`
		}
		var s string
		if err := json.Unmarshal(rawVal, &s); err != nil || strings.TrimSpace(s) == "" {
			return 0, "", `[MODEL_POLICY] raw curl CreateConversation request omits concrete "model"; pass an allowed concrete model ID`
		}
		modelVal = s
	}
	return found, modelVal, ""
}

func readCreateConversationKeyVal(dec *json.Decoder) (string, json.RawMessage, bool) {
	kt, err := dec.Token()
	if err != nil {
		return "", nil, false
	}
	key, ok := kt.(string)
	if !ok {
		return "", nil, false
	}
	var val json.RawMessage
	if err := dec.Decode(&val); err != nil {
		return "", nil, false
	}
	return key, val, true
}

func evaluateCreateConversationModel(home, rawModel string) string {
	pol := models.DefaultPolicy()
	resolved := rawModel
	if h := strings.TrimSpace(home); h != "" {
		loaded, _, err := models.LoadPolicy(h)
		if err != nil {
			return fmt.Sprintf("[MODEL_POLICY] models-policy.json unreadable (%s); refusing raw curl CreateConversation", strings.TrimSpace(err.Error()))
		}
		pol = loaded
		if cat, ok, catErr := models.LoadCatalog(h); catErr == nil && ok {
			resolved = models.ResolveCatalogModelID(cat, rawModel)
		}
	}
	if dec := pol.EvaluateModel(resolved, models.ModeHeadless); !dec.Allowed {
		return fmt.Sprintf("[MODEL_POLICY] raw curl CreateConversation model=%q blocked (%s): %s", strings.TrimSpace(rawModel), dec.Rule, dec.Reason)
	}
	return ""
}

func checkInteractiveGitSegment(args []string, stripRedirs bool) string {
	switch sub, subArgs := skipGitGlobalFlags(args, stripRedirs); sub {
	case "commit":
		if !hasNonInteractiveCommitFlag(subArgs) {
			return "[INTERACTIVE_STDIN] git commit without -m/-F/--file/--message/--reuse-message/-C/--reedit-message/-c/--no-edit opens an editor"
		}
	case "rebase":
		if hasGitFlagWithValues(subArgs, "i", "XsxC", "S", []string{"--onto", "--strategy", "--strategy-option", "--exec", "--whitespace", "--empty"}, "--interactive") {
			return "[INTERACTIVE_STDIN] interactive git rebase (-i/--interactive) blocks on editor input"
		}
	case "add":
		if hasGitFlagWithValues(subArgs, "ip", "", "", []string{"--chmod", "--pathspec-from-file"}, "--interactive", "--patch") {
			return "[INTERACTIVE_STDIN] interactive git add (-i/--interactive/-p/--patch) blocks on stdin"
		}
	}
	return ""
}

// SkipGitGlobalFlags skips leading git global flags (and interspersed shell redirections)
// and returns the subcommand and remaining args.
func SkipGitGlobalFlags(args []string) (string, []string) {
	return skipGitGlobalFlags(args, true)
}

func skipGitGlobalFlags(args []string, stripRedirs bool) (string, []string) {
	sub, _, rest := skipGitGlobalFlagsIdx(args, stripRedirs)
	return sub, rest
}

func skipGitGlobalFlagsIdx(args []string, stripRedirs bool) (string, int, []string) {
	for i := 0; i < len(args); i++ {
		nextIdx, skipped, unparsed := trySkipGitRedirect(args, i, stripRedirs)
		if unparsed {
			return "", -1, nil
		}
		if skipped {
			i = nextIdx
			continue
		}
		if sub, subIdx, rest, done := matchGitSubcommandAtIdx(args, i); done {
			return sub, subIdx, rest
		}
		if slices.Contains(gitGlobalValFlags, args[i]) {
			var ok bool
			if i, ok = consumeGitGlobalValArg(args, i, stripRedirs); !ok {
				return "", -1, nil
			}
		}
	}
	return "", -1, nil
}

func trySkipGitRedirect(args []string, i int, stripRedirs bool) (int, bool, bool) {
	if !stripRedirs {
		return i, false, false
	}
	nextIdx, skipped, unparsed := skipLeadingRedirectsAt(args, i)
	if unparsed || !skipped {
		return i, false, unparsed
	}
	return nextIdx - 1, true, false
}

func skipLeadingRedirectsAt(args []string, i int) (int, bool, bool) {
	next, skipped, _, unparsed := skipLeadingRedirectToken(args[i:])
	if unparsed {
		return i, false, true
	}
	if !skipped {
		return i, false, false
	}
	return i + len(args[i:]) - len(next), true, false
}

func matchGitSubcommandAtIdx(args []string, i int) (string, int, []string, bool) {
	a := args[i]
	if !strings.HasPrefix(a, "-") || a == "-" {
		return a, i, args[i+1:], true
	}
	if a == "--" && i+1 < len(args) {
		return args[i+1], i + 1, args[i+2:], true
	}
	return "", -1, nil, false
}

func consumeGitGlobalValArg(args []string, i int, stripRedirs bool) (int, bool) {
	if !stripRedirs {
		if i+1 < len(args) {
			return i + 1, true
		}
		return i, true
	}
	for i+1 < len(args) {
		nextIdx, skipped, unparsed := skipLeadingRedirectsAt(args, i+1)
		if unparsed {
			return i, false
		}
		if !skipped {
			return i + 1, true
		}
		i = nextIdx - 1
	}
	return i, true
}

func hasNonInteractiveCommitFlag(args []string) bool {
	exact := []string{"-m", "-F", "-C", "-c", "--file", "--message", "--reuse-message", "--reedit-message", "--no-edit"}
	prefixes := []string{"--file=", "--message=", "--reuse-message=", "--reedit-message="}
	for _, a := range args {
		if a == "--" {
			return false
		}
		if slices.Contains(exact, a) || hasAnyPrefix(a, prefixes) || hasCommitShortFlag(a) {
			return true
		}
	}
	return false
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func hasCommitShortFlag(a string) bool {
	if len(a) <= 1 || a[0] != '-' || a[1] == '-' {
		return false
	}
	for _, r := range a[1:] {
		if strings.ContainsRune("mFCc", r) {
			return true
		}
		if strings.ContainsRune("Stgu", r) {
			return false
		}
	}
	return false
}

func hasGitFlagWithValues(args []string, shorts, valShorts, optShorts string, valLongs []string, longs ...string) bool {
	for i := 0; i < len(args); i++ {
		next, hit, stop := stepGitFlagArg(args, i, shorts, valShorts, optShorts, valLongs, longs)
		if hit {
			return true
		}
		if stop {
			return false
		}
		i = next
	}
	return false
}

func stepGitFlagArg(args []string, i int, shorts, valShorts, optShorts string, valLongs, longs []string) (int, bool, bool) {
	a := args[i]
	switch {
	case a == "--":
		return i, false, true
	case slices.Contains(longs, a):
		return i, true, false
	case strings.HasPrefix(a, "--"):
		if slices.Contains(valLongs, a) && i+1 < len(args) {
			return i + 1, false, false
		}
		return i, false, false
	case len(a) > 1 && a[0] == '-':
		hit, skipNext := scanGitShortCluster(a[1:], shorts, valShorts, optShorts)
		if skipNext && i+1 < len(args) {
			i++
		}
		return i, hit, false
	default:
		return i, false, false
	}
}

func scanGitShortCluster(cluster, shorts, valShorts, optShorts string) (bool, bool) {
	for j := 0; j < len(cluster); j++ {
		r := rune(cluster[j])
		if strings.ContainsRune(shorts, r) {
			return true, false
		}
		if strings.ContainsRune(valShorts, r) {
			return false, j == len(cluster)-1
		}
		if strings.ContainsRune(optShorts, r) {
			return false, false
		}
	}
	return false, false
}

func hasNonInteractiveSudoFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") || a == "-" {
			return false
		}
		hit, skipNext := matchNonInteractiveSudoArg(a)
		if hit {
			return true
		}
		if skipNext {
			i++
		}
	}
	return false
}

func matchNonInteractiveSudoArg(a string) (bool, bool) {
	if strings.HasPrefix(a, "--") {
		canon, _, hasEq, ok := matchGNULongOpt(a, sudoAllLongFlags)
		if !ok || hasEq {
			return false, false
		}
		return canon == "--non-interactive", slices.Contains(sudoValLongFlags, canon)
	}
	return scanGitShortCluster(a[1:], "n", "ughpCTDrtURac", "")
}

func isReadOnlyGitTag(args []string) bool {
	if len(args) == 0 {
		return true
	}
	hasList := false
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-l" || a == "--list" || strings.HasPrefix(a, "--list=") {
			hasList = true
			continue
		}
		if isMutatingGitTagFlag(a) {
			return false
		}
	}
	return hasList
}

func isMutatingGitTagFlag(a string) bool {
	mutLong := []string{"--annotate", "--sign", "--local-user", "--force", "--delete", "--message", "--file", "--edit", "--cleanup", "--create-reflog"}
	for _, p := range mutLong {
		if a == p || strings.HasPrefix(a, p+"=") {
			return true
		}
	}
	return len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsAny(a[1:], "asufdmFe")
}

func hasReadPromptFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") || a == "-" {
			return false
		}
		if strings.HasPrefix(a, "--") {
			continue
		}
		hit, skipNext := scanGitShortCluster(a[1:], "p", "dinNtua", "")
		if hit {
			return true
		}
		if skipNext {
			i++
		}
	}
	return false
}

func checkInteractiveSSH(args []string) string {
	const sshValFlags = "BbcDEeFIiJLlmOoPpQRSWw"
	batchMode, batchDisabled, forceTTY, nonConn := false, false, false, false
	posIdx := len(args)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posIdx = i + 1
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			posIdx = i
			break
		}
		if strings.HasPrefix(a, "--") {
			continue
		}
		i, batchMode, batchDisabled, forceTTY, nonConn = stepSSHShortFlags(args, i, sshValFlags, batchMode, batchDisabled, forceTTY, nonConn)
	}
	if nonConn {
		return ""
	}
	if forceTTY || len(args)-posIdx < 2 || !batchMode || batchDisabled {
		return "[INTERACTIVE_STDIN] interactive ssh may block on stdin/tty; pass -o BatchMode=yes with a remote command (without -t)"
	}
	return ""
}

func stepSSHShortFlags(args []string, i int, valFlags string, batchMode, batchDisabled, forceTTY, nonConn bool) (int, bool, bool, bool, bool) {
	cl := args[i][1:]
	for j := 0; j < len(cl); j++ {
		c := cl[j]
		switch c {
		case 't':
			forceTTY = true
		case 'V', 'G', 'Q', 'O':
			nonConn = true
		}
		if strings.IndexByte(valFlags, c) >= 0 {
			i, batchMode, batchDisabled = applySSHOptFlag(args, i, c, cl[j+1:], batchMode, batchDisabled)
			return i, batchMode, batchDisabled, forceTTY, nonConn
		}
	}
	return i, batchMode, batchDisabled, forceTTY, nonConn
}

func applySSHOptFlag(args []string, i int, c byte, tail string, batchMode, batchDisabled bool) (int, bool, bool) {
	val := tail
	if val == "" && i+1 < len(args) {
		i++
		val = args[i]
	}
	if c != 'o' {
		return i, batchMode, batchDisabled
	}
	if isSSHBatchModeValue(val, true) {
		return i, true, batchDisabled
	}
	if isSSHBatchModeValue(val, false) {
		return i, batchMode, true
	}
	return i, batchMode, batchDisabled
}

func isSSHBatchModeValue(raw string, wantYes bool) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	var key, val string
	if k, v, ok := strings.Cut(s, "="); ok {
		key, val = strings.TrimSpace(k), strings.TrimSpace(v)
	} else if f := strings.Fields(s); len(f) == 2 {
		key, val = f[0], f[1]
	} else {
		return false
	}
	if key != "batchmode" {
		return false
	}
	if wantYes {
		return val == "yes" || val == "true"
	}
	return val == "no" || val == "false"
}
