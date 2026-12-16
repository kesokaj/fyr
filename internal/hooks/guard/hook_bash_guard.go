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
	home      string
	curlRCEnv bool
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
	appendPrefix := name + "+="
	for i := 0; i < len(toks); i++ {
		t := strings.TrimLeft(toks[i], "({")
		if strings.HasPrefix(t, prefix) || strings.HasPrefix(t, appendPrefix) {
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

const (
	curlShortValueFlags    = "ECbcDPHmoxUQreXYytzuAw"
	curlUnverifiableErrMsg = `[MODEL_POLICY] raw curl CreateConversation request with -K/--config, --next/-:, -T/--upload-file, -F/--form, --variable/--expand-*, or -- cannot verify concrete "model"; pass inline JSON with an allowed concrete model ID or use fyr continue spawn`
	curlFlagExpErrMsg      = `[MODEL_POLICY] raw curl CreateConversation request uses shell expansion in curl flag; pass static flags and a literal JSON body with an allowed concrete "model"`
)

var curlValueLongFlags = map[string]bool{
	"--abstract-unix-socket": true, "--alt-svc": true, "--aws-sigv4": true,
	"--cacert": true, "--capath": true, "--cert": true, "--ciphers": true,
	"--connect-timeout": true, "--connect-to": true, "--continue-at": true,
	"--cookie": true, "--cookie-jar": true, "--dns-servers": true, "--doh-url": true,
	"--dump-header": true, "--etag-compare": true, "--etag-save": true,
	"--expect100-timeout": true, "--ftp-port": true, "--header": true, "--hsts": true,
	"--interface": true, "--keepalive-time": true, "--key": true, "--limit-rate": true,
	"--max-redirs": true, "--max-time": true, "--netrc-file": true, "--noproxy": true,
	"--oauth2-bearer": true, "--output": true, "--output-dir": true, "--proto": true,
	"--proto-redir": true, "--proxy": true, "--proxy-header": true, "--proxy-user": true,
	"--quote": true, "--range": true, "--referer": true, "--request": true,
	"--request-target": true, "--resolve": true, "--retry": true, "--retry-delay": true,
	"--retry-max-time": true, "--speed-limit": true, "--speed-time": true, "--stderr": true,
	"--telnet-option": true, "--time-cond": true, "--trace": true, "--trace-ascii": true,
	"--unix-socket": true, "--url": true, "--url-query": true, "--user": true,
	"--user-agent": true, "--write-out": true,
}

var curlBoolLongFlags = map[string]bool{
	"--anyauth": true, "--append": true, "--basic": true, "--compressed": true,
	"--create-dirs": true, "--digest": true, "--disable": true, "--disable-eprt": true,
	"--disable-epsv": true, "--disallow-username-in-url": true, "--fail": true,
	"--fail-early": true, "--fail-with-body": true, "--follow": true, "--get": true,
	"--globoff": true, "--head": true, "--http1.0": true, "--http1.1": true,
	"--http2": true, "--http2-prior-knowledge": true, "--http3": true, "--http3-only": true,
	"--include": true, "--insecure": true, "--ipv4": true, "--ipv6": true,
	"--junk-session-cookies": true, "--list-only": true, "--location": true,
	"--location-trusted": true, "--negotiate": true, "--netrc": true, "--netrc-optional": true,
	"--no-alpn": true, "--no-buffer": true, "--no-clobber": true, "--no-keepalive": true,
	"--no-npn": true, "--no-progress-meter": true, "--no-sessionid": true,
	"--ntlm": true, "--out-null": true, "--parallel": true, "--path-as-is": true,
	"--post301": true, "--post302": true, "--post303": true, "--progress-bar": true,
	"--proxytunnel": true, "--raw": true, "--remote-header-name": true, "--remote-name": true,
	"--remote-time": true, "--remove-on-error": true, "--retry-all-errors": true,
	"--retry-connrefused": true, "--show-error": true, "--show-headers": true, "--silent": true,
	"--ssl": true, "--ssl-reqd": true, "--styled-output": true, "--suppress-connect-headers": true,
	"--tcp-nodelay": true, "--tlsv1": true, "--tlsv1.0": true, "--tlsv1.1": true,
	"--tlsv1.2": true, "--tlsv1.3": true, "--tr-encoding": true, "--use-ascii": true,
	"--verbose": true,
}

func (g bashGuardCtx) checkCurlCreateConversationGuard(args []string, argsExp []tokenExpandInfo) string {
	if !curlArgsTargetCreateConversation(args, argsExp) {
		return ""
	}
	if g.curlRCEnv && !curlHasLeadingDisableFlag(args) {
		return `[MODEL_POLICY] raw curl CreateConversation request with CURL_HOME/XDG_CONFIG_HOME/HOME override can load implicit .curlrc; pass -q/--disable as the first curl flag or use fyr continue spawn`
	}
	if deny := curlArgsUnverifiableReason(args, argsExp); deny != "" {
		return deny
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

func curlHasLeadingDisableFlag(args []string) bool {
	return len(args) > 0 && (args[0] == "-q" || args[0] == "--disable")
}

func isCurlRCEnvVarName(name string) bool {
	return name == "CURL_HOME" || name == "XDG_CONFIG_HOME" || name == "HOME"
}

func isCurlRCEnvAssignToken(tok string) bool {
	t := strings.TrimLeft(tok, "({")
	eq := strings.IndexByte(t, '=')
	if eq <= 0 {
		return false
	}
	key := strings.TrimSuffix(t[:eq], "+")
	if br := strings.IndexByte(key, '['); br > 0 {
		if isCurlRCEnvVarName(key[:br]) {
			return true
		}
	}
	if isCurlRCEnvVarName(key) {
		return true
	}
	return !isValidShellIdent(key) && !isGuardArrayAssignToken(t)
}

func isCurlRCEnvExportArg(tok string) bool {
	return isCurlRCEnvAssignToken(tok) || isCurlRCEnvVarName(strings.TrimLeft(tok, "({"))
}

func hasCurlRCEnvOverride(assignToks, toks []string) bool {
	if hasCurlRCEnvAssignToken(assignToks) {
		return true
	}
	return hasLeadingEnvAssign(toks, "CURL_HOME") || hasLeadingEnvAssign(toks, "XDG_CONFIG_HOME") || hasLeadingEnvAssign(toks, "HOME")
}

func segmentExportsCurlRCEnv(segText string, allowCRLFCont bool) bool {
	if rawSegHasCurlRCParamAssign(segText) {
		return true
	}
	rawSeg, armReason := stripSegmentCaseArm(segText, false, allowCRLFCont)
	if armReason != "" {
		return false
	}
	toks, tokExp, _, stripRedirs, _, redirReason := tokenizeSegmentWithFallback(rawSeg, allowCRLFCont)
	if redirReason != "" || len(toks) == 0 {
		return false
	}
	return unwrapMutatesCurlRCEnv(unwrapSegmentCommandMode(toks, tokExp, rawSeg, stripRedirs, allowCRLFCont))
}

func rawSegHasCurlRCParamAssign(s string) bool {
	for _, p := range []string{"${CURL_HOME=", "${CURL_HOME:=", "${XDG_CONFIG_HOME=", "${XDG_CONFIG_HOME:=", "${HOME=", "${HOME:="} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func isPOSIXSpecialBuiltin(cmd string) bool {
	switch cmd {
	case ":", ".", "break", "continue", "eval", "exec", "exit", "export", "readonly", "return", "set", "shift", "times", "trap", "unset":
		return true
	default:
		return false
	}
}

func unwrapMutatesCurlRCEnv(ur unwrapResult) bool {
	if (ur.cmd == "" || isPOSIXSpecialBuiltin(ur.cmd)) && hasCurlRCEnvAssignToken(ur.assignToks) {
		return true
	}
	if hasCurlRCEnvExportArg(ur.exportArgs) || hasDynamicEnvKey(ur.exportArgs, ur.exportArgsExp) {
		return true
	}
	switch ur.cmd {
	case "export", "readonly":
		return hasCurlRCEnvExportArg(ur.rest) || hasDynamicEnvKey(ur.rest, ur.restExp)
	case "declare", "typeset", "local":
		return hasDeclareNamerefFlag(ur.rest) || hasCurlRCEnvDeclareArg(ur.rest) || hasDynamicEnvKey(ur.rest, ur.restExp)
	case "set":
		return setEnablesAllexport(ur.rest)
	case "source", ".":
		return true
	case "printf":
		return printfTargetsCurlRCEnv(ur.rest, ur.restExp)
	case "read":
		return readTargetsCurlRCEnv(ur.rest, ur.restExp)
	case "eval":
		return evalMentionsCurlRCEnv(ur.rest) || hasAnyExpand(ur.restExp)
	default:
		return false
	}
}

func hasCurlRCEnvAssignToken(toks []string) bool {
	for _, t := range toks {
		if isCurlRCEnvAssignToken(t) {
			return true
		}
	}
	return false
}

func hasCurlRCEnvExportArg(toks []string) bool {
	for _, t := range toks {
		if isCurlRCEnvExportArg(t) {
			return true
		}
	}
	return false
}

func hasCurlRCEnvDeclareArg(toks []string) bool {
	for _, t := range toks {
		if isCurlRCEnvExportArg(t) {
			return true
		}
		if _, val, ok := strings.Cut(strings.TrimLeft(t, "({"), "="); ok && isCurlRCEnvVarName(val) {
			return true
		}
	}
	return false
}

func hasDeclareNamerefFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if !isDeclareOptionToken(a) {
			return false
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'n') {
			return true
		}
	}
	return false
}

func hasDynamicEnvKey(args []string, argsExp []tokenExpandInfo) bool {
	pastFlags := false
	for i, a := range args {
		exp := expandAt(argsExp, i)
		if !pastFlags && isDeclareOptionToken(a) {
			if exp.hasAny() {
				return true
			}
			pastFlags = a == "--"
			continue
		}
		pastFlags = true
		if eq := strings.IndexByte(a, '='); eq >= 0 {
			if exp.hasAny() && exp.firstExp < eq {
				return true
			}
		} else if exp.hasAny() {
			return true
		}
	}
	return false
}

func setEnablesAllexport(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if a == "-o" && i+1 < len(args) {
			if args[i+1] == "allexport" {
				return true
			}
			i++
			continue
		}
		if a == "-oallexport" {
			return true
		}
		if len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsRune(a[1:], 'a') {
			return true
		}
	}
	return false
}

func printfTargetsCurlRCEnv(args []string, argsExp []tokenExpandInfo) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") || a == "-" {
			return false
		}
		if a == "-v" && i+1 < len(args) {
			return isCurlRCEnvVarName(args[i+1]) || expandAt(argsExp, i+1).hasAny()
		}
		if strings.HasPrefix(a, "-v") && len(a) > 2 {
			return isCurlRCEnvVarName(a[2:]) || expandAt(argsExp, i).hasAny()
		}
	}
	return false
}

func readTargetsCurlRCEnv(args []string, argsExp []tokenExpandInfo) bool {
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if len(a) < 2 || a[0] != '-' || strings.HasPrefix(a, "--") {
			break
		}
		if _, skipVal := scanGitShortCluster(a[1:], "", "dinNptua", ""); skipVal {
			i++
		}
	}
	for ; i < len(args); i++ {
		if isCurlRCEnvVarName(args[i]) || expandAt(argsExp, i).hasAny() {
			return true
		}
	}
	return false
}

func evalMentionsCurlRCEnv(args []string) bool {
	for _, a := range args {
		if strings.Contains(a, "CURL_HOME") || strings.Contains(a, "XDG_CONFIG_HOME") || strings.Contains(a, "HOME") {
			return true
		}
	}
	return false
}

func curlArgsTargetCreateConversation(args []string, argsExp []tokenExpandInfo) bool {
	for i, a := range args {
		if curlGlobMatchesSubstring(a, "createconversation") {
			return true
		}
		if curlGlobMatchesSubstring(a, "languageserverservice") || curlGlobMatchesSubstring(a, "conversationservice") || curlGlobMatchesSubstring(a, "exa.language_server_pb") {
			exp := expandAt(argsExp, i)
			if exp.hasUnquoted || curlRPCMethodIsDynamic(a, exp) {
				return true
			}
		}
	}
	return false
}

// curlGlobState tracks substring-match bitmasks across HTTP percent-hex
// decoding states: [0]=normal, [1]=after '%', [2..17]=after '%0'..'%'f.
type curlGlobState [18]uint64

func (st *curlGlobState) won(win uint64) bool {
	return st[0]&win != 0
}

func mergeCurlGlobStates(a, b curlGlobState) curlGlobState {
	for i := range a {
		a[i] |= b[i]
	}
	return a
}

// curlGlobMatchesSubstring reports whether any expansion of curl's native URL
// globbing ({a,b} with backslash escapes, [a-z], [0-99:step]) followed by HTTP
// percent-hex decoding can contain lowercase needle (len <= 63).
func curlGlobMatchesSubstring(raw, needle string) bool {
	if len(needle) == 0 || len(needle) > 63 {
		return false
	}
	win := uint64(1) << len(needle)
	st := curlGlobState{0: 1}
	st = curlGlobAdvance(st, raw, needle, win)
	return st.won(win)
}

func curlGlobAdvance(st curlGlobState, s, needle string, win uint64) curlGlobState {
	for i := 0; i < len(s); i++ {
		if st.won(win) {
			return st
		}
		next, skip := curlGlobStepAt(st, s, i, needle, win)
		st = next
		i += skip
	}
	return st
}

func curlGlobStepAt(st curlGlobState, s string, i int, needle string, win uint64) (curlGlobState, int) {
	if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '[') {
		return curlGlobStepStateByte(st, s[i+1], needle, win), 1
	}
	if s[i] == '{' {
		if closeIdx := findCurlBraceClose(s, i+1); closeIdx >= 0 {
			return curlGlobStepBrace(st, s[i+1:closeIdx], needle, win), closeIdx - i
		}
	}
	if s[i] == '[' {
		if end := strings.IndexByte(s[i+1:], ']'); end >= 0 {
			return curlGlobStepBracket(st, s[i+1:i+1+end], needle, win), end + 1
		}
	}
	return curlGlobStepStateByte(st, s[i], needle, win), 0
}

func findCurlBraceClose(s string, start int) int {
	for j := start; j < len(s); j++ {
		if s[j] == '\\' && j+1 < len(s) {
			j++
			continue
		}
		if s[j] == '}' {
			return j
		}
	}
	return -1
}

func curlGlobStepBrace(st curlGlobState, body, needle string, win uint64) curlGlobState {
	var merged curlGlobState
	for _, alt := range splitCurlBraceAlts(body) {
		merged = mergeCurlGlobStates(merged, curlGlobStepStateStr(st, unescapeCurlBraceAlt(alt), needle, win))
	}
	merged[0] |= 1
	return merged
}

func splitCurlBraceAlts(body string) []string {
	var alts []string
	start := 0
	for j := 0; j < len(body); j++ {
		if body[j] == '\\' && j+1 < len(body) {
			j++
			continue
		}
		if body[j] == ',' {
			alts = append(alts, body[start:j])
			start = j + 1
		}
	}
	return append(alts, body[start:])
}

func unescapeCurlBraceAlt(alt string) string {
	if !strings.ContainsRune(alt, '\\') {
		return alt
	}
	var b strings.Builder
	b.Grow(len(alt))
	for i := 0; i < len(alt); i++ {
		if alt[i] == '\\' && i+1 < len(alt) {
			i++
		}
		b.WriteByte(alt[i])
	}
	return b.String()
}

func curlGlobStepStateStr(st curlGlobState, lit, needle string, win uint64) curlGlobState {
	for i := 0; i < len(lit); i++ {
		if st.won(win) {
			return st
		}
		st = curlGlobStepStateByte(st, lit[i], needle, win)
	}
	return st
}

func curlGlobStepStateByte(st curlGlobState, b byte, needle string, win uint64) curlGlobState {
	if st.won(win) {
		return st
	}
	var next curlGlobState
	next[0] = 1 | curlGlobStepByte(st[0], b, needle, win)
	if b == '%' {
		next[1] |= st[0]
	}
	if nib, ok := parseHexNibble(b); ok {
		next[2+nib] |= st[1]
		for hi := byte(0); hi < 16; hi++ {
			if st[2+hi] != 0 {
				next[0] |= curlGlobStepByte(st[2+hi], (hi<<4)|nib, needle, win)
			}
		}
	}
	return next
}

func curlGlobStepByte(dp uint64, b byte, needle string, win uint64) uint64 {
	if dp&win != 0 {
		return win
	}
	lb := asciiLowerByte(b)
	next := uint64(1)
	for k := 0; k < len(needle); k++ {
		if dp&(uint64(1)<<k) != 0 && needle[k] == lb {
			next |= uint64(1) << (k + 1)
		}
	}
	return next
}

func curlGlobStepBracket(st curlGlobState, inner, needle string, win uint64) curlGlobState {
	if st.won(win) {
		return st
	}
	if len(inner) == 1 {
		return curlGlobStepStateByte(st, inner[0], needle, win)
	}
	if lo, hi, ok := parseCurlBracketCharRange(inner); ok {
		return curlGlobStepCharRange(st, lo, hi, needle, win)
	}
	if lo, hi, padWidth, minLen, maxLen, ok := parseCurlNumericRange(inner); ok {
		return curlGlobStepNumericRange(st, lo, hi, padWidth, minLen, maxLen, needle, win)
	}
	st = curlGlobStepStateByte(st, '[', needle, win)
	st = curlGlobStepStateStr(st, inner, needle, win)
	return curlGlobStepStateByte(st, ']', needle, win)
}

func parseCurlBracketCharRange(inner string) (byte, byte, bool) {
	rangePart, _, _ := strings.Cut(inner, ":")
	if len(rangePart) == 3 && rangePart[1] == '-' && rangePart[0] <= rangePart[2] {
		return rangePart[0], rangePart[2], true
	}
	return 0, 0, false
}

func curlGlobStepCharRange(st curlGlobState, lo, hi byte, needle string, win uint64) curlGlobState {
	var merged curlGlobState
	for c := int(lo); c <= int(hi); c++ {
		merged = mergeCurlGlobStates(merged, curlGlobStepStateByte(st, byte(c), needle, win))
		if merged.won(win) {
			return merged
		}
	}
	merged[0] |= 1
	return merged
}

func parseCurlNumericRange(inner string) (lo, hi uint64, padWidth, minLen, maxLen int, ok bool) {
	rangePart, _, _ := strings.Cut(inner, ":")
	loStr, hiStr, cutOK := strings.Cut(rangePart, "-")
	if !cutOK {
		return 0, 0, 0, 0, 0, false
	}
	loVal, ok1 := parseCurlUint(loStr)
	hiVal, ok2 := parseCurlUint(hiStr)
	if !ok1 || !ok2 || loVal > hiVal {
		return 0, 0, 0, 0, 0, false
	}
	if len(loStr) > 1 && loStr[0] == '0' {
		padWidth = len(loStr)
	}
	minLen = max(len(loStr), padWidth)
	maxLen = max(len(hiStr), padWidth)
	return loVal, hiVal, padWidth, minLen, maxLen, true
}

func parseCurlUint(s string) (uint64, bool) {
	if len(s) == 0 || len(s) > 18 {
		return 0, false
	}
	var v uint64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		v = v*10 + uint64(s[i]-'0')
	}
	return v, true
}

func curlGlobStepNumericRange(st curlGlobState, lo, hi uint64, padWidth, minLen, maxLen int, needle string, win uint64) curlGlobState {
	var merged curlGlobState
	if hi-lo <= 256 {
		for n := lo; n <= hi; n++ {
			merged = mergeCurlGlobStates(merged, curlGlobStepStateStr(st, formatCurlUint(n, padWidth), needle, win))
			if merged.won(win) {
				return merged
			}
		}
		merged[0] |= 1
		return merged
	}
	cur := st
	capLen := min(maxLen, 10)
	for d := 1; d <= capLen; d++ {
		cur = curlGlobStepCharRange(cur, '0', '9', needle, win)
		if d >= minLen {
			merged = mergeCurlGlobStates(merged, cur)
			if merged.won(win) {
				return merged
			}
		}
	}
	merged[0] |= 1
	return merged
}

func formatCurlUint(n uint64, padWidth int) string {
	var buf [20]byte
	pos := len(buf)
	if n == 0 {
		pos--
		buf[pos] = '0'
	} else {
		for n > 0 {
			pos--
			buf[pos] = byte('0' + n%10)
			n /= 10
		}
	}
	for len(buf)-pos < padWidth && pos > 0 {
		pos--
		buf[pos] = '0'
	}
	return string(buf[pos:])
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func parseHexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func stripURLQueryAndFragment(a string) string {
	if idx := strings.IndexAny(a, "?#"); idx >= 0 {
		return a[:idx]
	}
	return a
}

func curlRPCMethodIsDynamic(a string, exp tokenExpandInfo) bool {
	clean := stripURLQueryAndFragment(a)
	idx := strings.LastIndexByte(clean, '/')
	if idx < 0 || idx+1 >= len(clean) {
		return true
	}
	if exp.hasAny() && exp.firstExp > idx {
		return true
	}
	return strings.ContainsAny(clean[idx+1:], "{}[]%$`\\")
}

func curlArgsUnverifiableReason(args []string, argsExp []tokenExpandInfo) string {
	for i := 0; i < len(args); i++ {
		reason, skip := checkCurlArgAt(args, argsExp, i)
		if reason != "" {
			return reason
		}
		i += skip
	}
	return ""
}

func checkCurlArgAt(args []string, argsExp []tokenExpandInfo, i int) (string, int) {
	a, exp := args[i], expandAt(argsExp, i)
	if isCurlUnverifiableFlag(a) {
		return curlUnverifiableErrMsg, 0
	}
	if _, consumed, ok := parseCurlDataFlagAt(args, argsExp, i); ok {
		return "", consumed
	}
	if curlFlagTakesSeparateValue(a) {
		return checkCurlSeparateValueArg(args, argsExp, i, exp)
	}
	if strings.HasPrefix(a, "-") {
		return checkCurlFlagArg(a, exp), 0
	}
	if exp.hasUnquoted || exp.firstExp == 0 {
		return `[MODEL_POLICY] raw curl CreateConversation request uses shell expansion in argument position; quote URLs with a static prefix and pass static flags with a literal JSON body`, 0
	}
	return "", 0
}

func checkCurlSeparateValueArg(args []string, argsExp []tokenExpandInfo, i int, exp tokenExpandInfo) (string, int) {
	if exp.hasAny() {
		return curlFlagExpErrMsg, 0
	}
	if i+1 >= len(args) {
		return "", 0
	}
	if args[i+1] == "--" {
		return curlUnverifiableErrMsg, 0
	}
	if expandAt(argsExp, i+1).hasUnquoted {
		return `[MODEL_POLICY] raw curl CreateConversation request uses unquoted shell expansion in option value; quote non-data option values and pass a literal JSON body with an allowed concrete "model"`, 0
	}
	return "", 1
}

func checkCurlFlagArg(a string, exp tokenExpandInfo) string {
	if exp.hasAny() && !isSafeCurlAttachedValueExp(a, exp) {
		return curlFlagExpErrMsg
	}
	if isCurlUnknownLongFlag(a) {
		return `[MODEL_POLICY] raw curl CreateConversation request uses unrecognized long flag; pass standard curl flags and inline JSON with an allowed concrete "model"`
	}
	return ""
}

func isCurlUnverifiableFlag(a string) bool {
	switch a {
	case "--", "-K", "--config", "-:", "--next", "-T", "--upload-file", "-F", "--form", "--form-string", "--variable":
		return true
	}
	for _, pfx := range []string{"--config=", "--upload-file=", "--form=", "--form-string=", "--variable=", "--expand-"} {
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
		if r == 'd' || strings.ContainsRune(curlShortValueFlags, r) {
			return false
		}
	}
	return false
}

func curlFlagTakesSeparateValue(a string) bool {
	if strings.HasPrefix(a, "--") {
		return curlValueLongFlags[a]
	}
	return curlShortFlagTakesSeparateValue(a)
}

func curlShortFlagTakesSeparateValue(a string) bool {
	if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") || len(a) < 2 {
		return false
	}
	for j := 1; j < len(a); j++ {
		if strings.ContainsRune(curlShortValueFlags, rune(a[j])) {
			return j == len(a)-1
		}
		if a[j] == 'd' || a[j] == 'K' || a[j] == 'T' || a[j] == 'F' || a[j] == ':' {
			return false
		}
	}
	return false
}

func curlShortAttachedValueOffset(a string) (int, bool) {
	if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") || len(a) < 3 {
		return 0, false
	}
	for j := 1; j < len(a); j++ {
		if strings.ContainsRune(curlShortValueFlags, rune(a[j])) {
			if j+1 < len(a) {
				return j + 1, true
			}
			return 0, false
		}
		if a[j] == 'd' || a[j] == 'K' || a[j] == 'T' || a[j] == 'F' || a[j] == ':' {
			return 0, false
		}
	}
	return 0, false
}

func isSafeCurlAttachedValueExp(a string, exp tokenExpandInfo) bool {
	if exp.hasUnquoted {
		return false
	}
	if strings.HasPrefix(a, "--") {
		eq := strings.IndexByte(a, '=')
		return eq > 0 && curlValueLongFlags[a[:eq]] && exp.firstExp > eq
	}
	valOff, ok := curlShortAttachedValueOffset(a)
	return ok && exp.firstExp >= valOff
}

func isCurlUnknownLongFlag(a string) bool {
	if !strings.HasPrefix(a, "--") || a == "--" {
		return false
	}
	if eq := strings.IndexByte(a, '='); eq > 0 {
		return !curlValueLongFlags[a[:eq]]
	}
	return !curlValueLongFlags[a] && !curlBoolLongFlags[a]
}

func extractCurlDataPayloads(args []string, argsExp []tokenExpandInfo) []curlDataPayload {
	var payloads []curlDataPayload
	for i := 0; i < len(args); i++ {
		if p, consumed, ok := parseCurlDataFlagAt(args, argsExp, i); ok {
			payloads = append(payloads, p)
			i += consumed
			continue
		}
		if curlFlagTakesSeparateValue(args[i]) && i+1 < len(args) {
			i++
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
		if strings.ContainsRune(curlShortValueFlags+"FTK:", rune(a[j])) {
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
