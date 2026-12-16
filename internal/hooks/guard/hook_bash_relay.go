package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxBashInspectDepth = 6

var gitGlobalValFlags = []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--exec-path", "--config-env", "--attr-source"}

// IsRelaySession reports whether the current process runs inside a FYR_RELAY=1 session.
func IsRelaySession() bool {
	return os.Getenv("FYR_RELAY") == "1"
}

func (g bashGuardCtx) inspectBashCommandTreeDepth(cmd string, depth int, inheritedSep string) (string, bool) {
	if depth > maxBashInspectDepth {
		return relayFailClosed("[RELAY_GUARD] nested command inspection depth limit exceeded during fyr relay session (fail-closed)"), false
	}
	segs, splitUnparsed := SplitShellSegmentsDetailed(cmd)
	if splitUnparsed {
		if reason := relayFailClosed("[RELAY_GUARD] malformed or unterminated heredoc denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false
		}
	}
	reason, needPromptGuard, exportedPrompt := g.inspectBashSegmentsMode(segs, depth, inheritedSep, true)
	if reason != "" {
		return reason, false
	}
	if deReason, deGuard := g.inspectDelayedEvalMode(cmd, segs, depth, inheritedSep, exportedPrompt, true); deReason != "" {
		return deReason, false
	} else if deGuard {
		needPromptGuard = true
	}
	if strings.Contains(cmd, "\\\r\n") {
		lfReason, lfGuard, lfExported := g.inspectBashPOSIXLF(cmd, depth, inheritedSep)
		if lfReason != "" {
			return lfReason, false
		}
		needPromptGuard = needPromptGuard || lfGuard
		exportedPrompt = exportedPrompt || lfExported
	}
	subs, subUnparsed := extractSubshellCmdsDetailed(cmd)
	if subUnparsed {
		if r := relayFailClosed("[RELAY_GUARD] malformed or unparsed subshell construct denied during fyr relay session (fail-closed)"); r != "" {
			return r, false
		}
	}
	return g.inspectBashSubshells(subs, depth, inheritedSep, exportedPrompt, needPromptGuard)
}

func (g bashGuardCtx) inspectBashPOSIXLF(cmd string, depth int, inheritedSep string) (string, bool, bool) {
	lfSegs, lfUnparsed := SplitShellSegmentsPOSIXLF(cmd)
	if lfUnparsed {
		if reason := relayFailClosed("[RELAY_GUARD] malformed or unterminated heredoc denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false, false
		}
	}
	reason, needPromptGuard, exportedPrompt := g.inspectBashSegmentsMode(lfSegs, depth, inheritedSep, false)
	if reason != "" {
		return reason, false, exportedPrompt
	}
	if deReason, deGuard := g.inspectDelayedEvalMode(cmd, lfSegs, depth, inheritedSep, exportedPrompt, false); deReason != "" {
		return deReason, false, exportedPrompt
	} else if deGuard {
		needPromptGuard = true
	}
	return "", needPromptGuard, exportedPrompt
}

func (g *bashGuardCtx) inspectBashSegmentsMode(segs []ShellSegment, depth int, inheritedSep string, allowCRLFCont bool) (string, bool, bool) {
	needPromptGuard, exportedPrompt, listSep, inDB := false, false, "", false
	for _, seg := range segs {
		listSep = nextListSep(listSep, seg.PrevSep)
		if inDB && !isDoubleBracketContSep(seg.PrevSep) {
			if reason := relayFailClosed("[RELAY_GUARD] unclosed [[ conditional expression denied during fyr relay session (fail-closed)"); reason != "" {
				return reason, false, exportedPrompt
			}
			inDB = false
		}
		reason, segPrompt, segExported, nextInDB := g.inspectShellSegmentWithDBMode(seg.Text, seg.PrevSep, exportedPrompt, inDB, depth, effectiveChainSep(inheritedSep, listSep), allowCRLFCont)
		exportedPrompt, inDB = exportedPrompt || segExported, nextInDB
		if reason != "" {
			return reason, false, exportedPrompt
		}
		// Any prior segment can mutate CURL_HOME/XDG_CONFIG_HOME/HOME (e.g. via trap/set/export/assignments),
		// so require leading -q/--disable on any subsequent raw curl CreateConversation invocation.
		g.curlRCEnv = true
		needPromptGuard = needPromptGuard || segPrompt
	}
	if inDB {
		if reason := relayFailClosed("[RELAY_GUARD] unclosed [[ conditional expression denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false, exportedPrompt
		}
	}
	return "", needPromptGuard, exportedPrompt
}

func (g bashGuardCtx) inspectBashSubshells(subs []string, depth int, inheritedSep string, exportedPrompt, needPromptGuard bool) (string, bool) {
	for _, sub := range subs {
		reason, subGuard := g.inspectBashCommandTreeDepth(sub, depth+1, inheritedSep)
		if reason != "" {
			return reason, false
		}
		if subGuard && !exportedPrompt {
			needPromptGuard = true
		}
	}
	return "", needPromptGuard
}

func relayFailClosed(msg string) string {
	if IsRelaySession() {
		return msg
	}
	return ""
}

func (g bashGuardCtx) inspectShellTokensMode(toks []string, tokExp []tokenExpandInfo, rawSeg, prevSep string, exportedPrompt, hasStdinRedir, stripRedirs, inDB bool, depth int, chainSep string, allowCRLFCont bool, braceOv braceOverflowInfo) (string, bool, bool) {
	if reason := checkRelayGitConfigEnv(toks); reason != "" {
		return reason, false, false
	}
	ur := unwrapSegmentCommandMode(toks, tokExp, rawSeg, stripRedirs, allowCRLFCont)
	if reason, stop := checkShellUnwrapOrCurlStatus(ur, toks); stop {
		return reason, false, false
	}
	assignReason, assignGuard := g.inspectAssignSubscripts(ur.assignToks, depth, chainSep, exportedPrompt, allowCRLFCont)
	if assignReason != "" {
		return assignReason, false, false
	}
	if len(ur.exportArgs) > 0 {
		reason, expGuard := g.inspectBuiltinArraySubscripts("export", ur.exportArgs, depth, chainSep, exportedPrompt, allowCRLFCont)
		return reason, assignGuard || expGuard, false
	}
	if ur.cmd == "" {
		return nonRelayBraceOverflowReason(ur, braceOv), assignGuard, false
	}
	if ur.cmdExp.hasAny() && !(inDB && isDoubleBracketBinaryLHS(ur.cmdExp, ur.rest, ur.stripRedirs)) {
		if reason := relayFailClosed("[RELAY_GUARD] dynamic command expansion denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false, false
		}
	}
	reason, guardPrompt := g.inspectUnwrappedCommandMode(ur, toks, rawSeg, prevSep, exportedPrompt, hasStdinRedir, depth, chainSep, allowCRLFCont)
	if reason == "" {
		reason = nonRelayBraceOverflowReason(ur, braceOv)
	}
	return reason, assignGuard || guardPrompt, ur.opensDoubleBracket
}

func checkShellUnwrapOrCurlStatus(ur unwrapResult, toks []string) (string, bool) {
	if reason, stop := checkShellUnwrapStatus(ur); stop {
		if reason != "" {
			return reason, true
		}
		return checkDynamicEnvCurlGuard(ur, toks), true
	}
	if reason := checkDynamicEnvCurlGuard(ur, toks); reason != "" {
		return reason, true
	}
	return "", false
}

func checkDynamicEnvCurlGuard(ur unwrapResult, toks []string) string {
	if !ur.unparsed && !ur.envSplitDynamic && !ur.cmdExp.hasAny() {
		return ""
	}
	if tokensMentionCurlRPCService(toks) || tokensMentionCurlRPCService(ur.rest) || tokensMentionCurlRPCService([]string{ur.cmd}) {
		return `[MODEL_POLICY] raw curl CreateConversation request via dynamic command or env -S cannot verify environment or concrete "model"; invoke curl directly with static flags or use fyr continue spawn`
	}
	return ""
}

func tokensMentionCurlRPCService(toks []string) bool {
	for _, raw := range toks {
		if rawTokenMatchesCurlRPCService(raw) {
			return true
		}
	}
	return false
}

func rawTokenMatchesCurlRPCService(raw string) bool {
	if tokenMatchesCurlRPCService(raw) {
		return true
	}
	if stripped := stripShellQuoteEscapes(raw); stripped != raw && tokenMatchesCurlRPCService(stripped) {
		return true
	}
	sub, _ := tokenizeEnvSplitString(raw)
	for _, st := range sub {
		if st != raw && (tokenMatchesCurlRPCService(st) || tokenMatchesCurlRPCService(stripShellQuoteEscapes(st))) {
			return true
		}
	}
	return false
}

func stripShellQuoteEscapes(s string) string {
	s = strings.NewReplacer("\\\r\n", "", "\\\n", "").Replace(s)
	return strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(s)
}

func tokenMatchesCurlRPCService(s string) bool {
	return curlGlobMatchesSubstring(s, "createconversation") ||
		curlGlobMatchesSubstring(s, "languageserverservice") ||
		curlGlobMatchesSubstring(s, "conversationservice") ||
		curlGlobMatchesSubstring(s, "exa.language_server_pb")
}

func checkShellUnwrapStatus(ur unwrapResult) (string, bool) {
	if ur.stepLimitExceeded {
		if reason := relayFailClosed("[RELAY_GUARD] shell wrapper unwrap limit exceeded during fyr relay session (fail-closed)"); reason != "" {
			return reason, true
		}
		return "[BASH_GUARD] [GIT_SAFETY]/[INTERACTIVE_STDIN] shell wrapper unwrap limit exceeded (fail-closed)", true
	}
	if ur.unparsed {
		return relayFailClosed("[RELAY_GUARD] unparsed shell compound/wrapper construct denied during fyr relay session (fail-closed)"), true
	}
	return "", false
}

func nonRelayBraceOverflowReason(ur unwrapResult, braceOv braceOverflowInfo) string {
	if IsRelaySession() {
		return ""
	}
	return checkNonRelayBraceOverflow(ur, braceOv)
}

func (g bashGuardCtx) inspectUnwrappedCommandMode(ur unwrapResult, toks []string, rawSeg, prevSep string, exportedPrompt, hasStdinRedir bool, depth int, chainSep string, allowCRLFCont bool) (string, bool) {
	segGuard := g
	if hasCurlRCEnvOverride(ur.assignToks, toks) || ur.envSplitDynamic || ur.envDynamicAssign || rawSegHasCurlRCParamAssign(rawSeg) {
		segGuard.curlRCEnv = true
	}
	if reason, guardPrompt, handled := segGuard.inspectNestedShellTokens(ur.cmd, ur.rest, ur.restExp, prevSep, exportedPrompt, hasStdinRedir, ur.stripRedirs, depth, chainSep, allowCRLFCont); handled {
		return reason, guardPrompt
	}
	if reason := segGuard.checkSegmentGuards(ur.cmd, ur.rest, ur.restExp, chainSep, ur.stripRedirs); reason != "" {
		return reason, false
	}
	if reason, subGuard := segGuard.inspectBuiltinArraySubscripts(ur.cmd, ur.rest, depth, chainSep, exportedPrompt, allowCRLFCont); reason != "" || subGuard {
		return reason, subGuard
	}
	if ur.cmd == "sudo" {
		return segGuard.inspectSudoInvocation(ur.rest, ur.restExp, exportedPrompt, hasStdinRedir, ur.stripRedirs, depth, chainSep, allowCRLFCont)
	}
	if ur.cmd == "git" && needsGitPromptGuard(ur.rest, ur.stripRedirs) && !exportedPrompt && !hasLeadingEnvAssign(toks, "GIT_TERMINAL_PROMPT") {
		return "", true
	}
	return "", false
}

func (g bashGuardCtx) inspectSudoInvocation(rest []string, restExp []tokenExpandInfo, exportedPrompt, hasStdinRedir, stripRedirs bool, depth int, chainSep string, allowCRLFCont bool) (string, bool) {
	subToks, subExp, shellMode, unparsed := unwrapSudoCommandDetailed(rest, restExp)
	if unparsed {
		if reason := relayFailClosed("[RELAY_GUARD] unparsed sudo invocation denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false
		}
	}
	if shellMode {
		return g.inspectSudoShellMode(subToks, subExp, depth, chainSep)
	}
	if len(subToks) > 0 {
		reason, needGuard, _ := g.inspectShellTokensMode(subToks, subExp, "", "", exportedPrompt, hasStdinRedir, stripRedirs, false, depth+1, chainSep, allowCRLFCont, braceOverflowInfo{})
		return reason, needGuard
	}
	return "", false
}

func (g bashGuardCtx) inspectSudoShellMode(subToks []string, subExp []tokenExpandInfo, depth int, chainSep string) (string, bool) {
	if len(subToks) == 0 {
		return relayFailClosed("[RELAY_GUARD] sudo shell/login invocation without command denied during fyr relay session (fail-closed)"), false
	}
	if IsRelaySession() && hasAnyExpand(subExp) {
		return "[RELAY_GUARD] dynamic sudo shell payload denied during fyr relay session (fail-closed)", false
	}
	return g.inspectBashCommandTreeDepth(strings.Join(subToks, " "), depth+1, chainSep)
}

func (g bashGuardCtx) inspectNestedShellTokens(cmdTok string, rest []string, restExp []tokenExpandInfo, prevSep string, exportedPrompt, hasStdinRedir, stripRedirs bool, depth int, chainSep string, allowCRLFCont bool) (string, bool, bool) {
	cmds, ok, shellUnparsed := extractNestedShellCommandsDetailed(cmdTok, rest, restExp, prevSep, hasStdinRedir, stripRedirs)
	if shellUnparsed {
		if reason := relayFailClosed("[RELAY_GUARD] unparsed shell invocation denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false, true
		}
	}
	if ok {
		needGuard := false
		for _, nested := range cmds {
			reason, subGuard := g.inspectBashCommandTreeDepth(nested, depth+1, chainSep)
			if reason != "" {
				return reason, false, true
			}
			needGuard = needGuard || subGuard
		}
		return "", needGuard, true
	}
	if cmdTok == "xargs" {
		return g.inspectXargsInvocation(rest, restExp, exportedPrompt, stripRedirs, depth, chainSep, allowCRLFCont)
	}
	return "", false, false
}

func (g bashGuardCtx) inspectXargsInvocation(rest []string, restExp []tokenExpandInfo, exportedPrompt, stripRedirs bool, depth int, chainSep string, allowCRLFCont bool) (string, bool, bool) {
	subToks, subExp, replStr, unparsed := unwrapXargsCommandDetailed(rest, restExp)
	if unparsed {
		if reason := relayFailClosed("[RELAY_GUARD] unparsed xargs invocation denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false, true
		}
	}
	if reason := checkRelayXargsInvocation(subToks, replStr); reason != "" {
		return reason, false, true
	}
	if len(subToks) > 0 {
		reason, needGuard, _ := g.inspectShellTokensMode(subToks, subExp, "", "", exportedPrompt, false, stripRedirs, false, depth+1, chainSep, allowCRLFCont, braceOverflowInfo{})
		return reason, needGuard, true
	}
	return "", false, false
}

func checkRelayGitConfigEnv(toks []string) string {
	if !IsRelaySession() {
		return ""
	}
	for _, raw := range toks {
		if reason := checkRelayGitConfigAssign(raw); reason != "" {
			return reason
		}
	}
	return ""
}

func checkRelayGitConfigAssign(raw string) string {
	t := strings.TrimLeft(raw, "({")
	eq := strings.IndexByte(t, '=')
	if eq <= 0 {
		return ""
	}
	key := strings.TrimSuffix(t[:eq], "+")
	if key == "GIT_CONFIG_PARAMETERS" || key == "GIT_CONFIG_COUNT" || key == "GIT_CONFIG_GLOBAL" ||
		key == "GIT_CONFIG_SYSTEM" || strings.HasPrefix(key, "GIT_CONFIG_KEY_") {
		return "[RELAY_GUARD] GIT_CONFIG_* env override is forbidden during fyr relay sessions"
	}
	return ""
}

func unwrapPassThroughWrapperDetailed(kind string, toks []string, tokExp []tokenExpandInfo, stripRedirs bool) ([]string, []tokenExpandInfo, bool, bool) {
	switch kind {
	case "nohup", "setsid":
		rem, remExp, unparsed := skipFlagTokensDetailed(toks, tokExp, nil, []string{"-w", "--wait", "-c", "--ctty", "-f", "--fork", "--help", "--version"}, false, stripRedirs)
		return rem, remExp, true, unparsed
	case "nice":
		rem, remExp, unparsed := skipFlagTokensDetailed(toks, tokExp, []string{"-n", "--adjustment"}, []string{"--help", "--version"}, true, stripRedirs)
		return rem, remExp, true, unparsed
	case "stdbuf":
		rem, remExp, unparsed := skipFlagTokensDetailed(toks, tokExp, []string{"-i", "-o", "-e", "--input", "--output", "--error"}, []string{"--help", "--version"}, false, stripRedirs)
		return rem, remExp, true, unparsed
	case "ionice":
		rem, remExp, unparsed := skipFlagTokensDetailed(toks, tokExp, []string{"-c", "-n", "-p", "-P", "-u", "--class", "--classdata", "--pid", "--pgid", "--uid"}, []string{"-t", "--ignore", "--help", "--version"}, false, stripRedirs)
		return rem, remExp, true, unparsed
	case "timeout":
		return unwrapTimeoutWrapper(toks, tokExp, stripRedirs)
	default:
		return nil, nil, false, false
	}
}

func unwrapTimeoutWrapper(toks []string, tokExp []tokenExpandInfo, stripRedirs bool) ([]string, []tokenExpandInfo, bool, bool) {
	rem, remExp, unparsed := skipFlagTokensDetailed(toks, tokExp, []string{"-k", "-s", "--kill-after", "--signal"}, []string{"-v", "--verbose", "--preserve-status", "--foreground", "--help", "--version"}, false, stripRedirs)
	if unparsed {
		return rem, remExp, true, true
	}
	if len(rem) < 2 {
		if len(rem) == 1 && IsRelaySession() && expandAt(remExp, 0).hasAny() {
			return nil, nil, true, true
		}
		return nil, nil, true, false
	}
	if IsRelaySession() && expandAt(remExp, 0).hasUnquoted {
		return nil, nil, true, true
	}
	return rem[1:], tailExpand(remExp, len(rem), len(rem)-1), true, false
}

func skipFlagTokensDetailed(toks []string, tokExp []tokenExpandInfo, valFlags, boolFlags []string, allowNegNum, stripRedirs bool) ([]string, []tokenExpandInfo, bool) {
	longOpts := collectLongFlags(valFlags, boolFlags)
	for i := 0; i < len(toks); i++ {
		if stripRedirs {
			nextIdx, skipped, unparsed := skipLeadingRedirectsAt(toks, i)
			if unparsed {
				return toks[i:], tailExpand(tokExp, len(toks), len(toks)-i), true
			}
			if skipped {
				i = nextIdx - 1
				continue
			}
		}
		next, stop, flagUnparsed := stepWrapperFlagToken(toks, tokExp, i, valFlags, boolFlags, longOpts, allowNegNum)
		if stop {
			rem := toks[next:]
			return rem, tailExpand(tokExp, len(toks), len(rem)), flagUnparsed
		}
		i = next
	}
	return nil, nil, false
}

func collectLongFlags(valFlags, boolFlags []string) []string {
	var out []string
	for _, f := range valFlags {
		if strings.HasPrefix(f, "--") {
			out = append(out, f)
		}
	}
	for _, f := range boolFlags {
		if strings.HasPrefix(f, "--") {
			out = append(out, f)
		}
	}
	return out
}

func stepWrapperFlagToken(toks []string, tokExp []tokenExpandInfo, i int, valFlags, boolFlags, longOpts []string, allowNegNum bool) (int, bool, bool) {
	a, aExp := toks[i], expandAt(tokExp, i)
	if a == "--" {
		if IsRelaySession() && aExp.hasAny() {
			return i, true, true
		}
		return i + 1, true, false
	}
	if !strings.HasPrefix(a, "-") || a == "-" {
		return i, true, false
	}
	if strings.HasPrefix(a, "--") {
		return stepWrapperLongFlag(toks, tokExp, i, a, aExp, valFlags, longOpts)
	}
	return stepWrapperShortFlag(toks, tokExp, i, a, aExp, valFlags, boolFlags, allowNegNum)
}

func stepWrapperLongFlag(toks []string, tokExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo, valFlags, longOpts []string) (int, bool, bool) {
	canon, _, hasEq, ok := matchGNULongOpt(a, longOpts)
	if !ok {
		return i, IsRelaySession(), IsRelaySession()
	}
	if !slices.Contains(valFlags, canon) {
		bad := hasEq || relayHasAnyExp(aExp)
		return i, bad, bad
	}
	if hasEq {
		bad := relayHasEqFlagExp(a, aExp)
		return i, bad, bad
	}
	if i+1 >= len(toks) || relayHasValFlagExp(aExp, expandAt(tokExp, i+1)) {
		return i, true, true
	}
	return i + 1, false, false
}

func stepWrapperShortFlag(toks []string, tokExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo, valFlags, boolFlags []string, allowNegNum bool) (int, bool, bool) {
	if slices.Contains(valFlags, a) {
		if i+1 >= len(toks) || relayHasValFlagExp(aExp, expandAt(tokExp, i+1)) {
			return i, true, true
		}
		return i + 1, false, false
	}
	if hasShortValPrefix(a, valFlags) {
		bad := relayHasAttachedShortExp(1, aExp)
		return i, bad, bad
	}
	if slices.Contains(boolFlags, a) || (allowNegNum && isNegDigits(a)) {
		bad := relayHasAnyExp(aExp)
		return i, bad, bad
	}
	return i, IsRelaySession(), IsRelaySession()
}

func isNegDigits(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasShortValPrefix(tok string, valFlags []string) bool {
	for _, f := range valFlags {
		if len(f) == 2 && f[0] == '-' && strings.HasPrefix(tok, f) && len(tok) > 2 {
			return true
		}
	}
	return false
}

func checkRelayBashGuard(cmd string, args []string, argsExp []tokenExpandInfo, stripRedirs bool) string {
	if !IsRelaySession() {
		return ""
	}
	if cmd == "git-send-pack" {
		return "[RELAY_GUARD] git-send-pack is forbidden during fyr relay sessions (keep commits local)"
	}
	if cmd != "git" {
		return ""
	}
	if reason := checkRelayGitConfigAliasOpts(args, argsExp, stripRedirs); reason != "" {
		return reason
	}
	sub, subIdx, subArgs := skipGitGlobalFlagsIdx(args, stripRedirs)
	if sub != "" && expandAt(argsExp, subIdx).hasAny() {
		return "[RELAY_GUARD] dynamic git subcommand expansion is forbidden during fyr relay sessions (fail-closed)"
	}
	switch sub {
	case "push":
		return "[RELAY_GUARD] git push is forbidden during fyr relay sessions (keep commits local)"
	case "send-pack":
		return "[RELAY_GUARD] git send-pack is forbidden during fyr relay sessions (keep commits local)"
	case "tag":
		if !isReadOnlyGitTag(subArgs) {
			return "[RELAY_GUARD] git tag mutation is forbidden during fyr relay sessions (only read-only git tag --list/-l is allowed)"
		}
	case "update-ref":
		if targetsGitTagOrStdin(subArgs) {
			return "[RELAY_GUARD] git update-ref on refs/tags/ or --stdin is forbidden during fyr relay sessions"
		}
	}
	return ""
}

func checkRelayGitConfigAliasOpts(args []string, argsExp []tokenExpandInfo, stripRedirs bool) string {
	for i := 0; i < len(args); i++ {
		nextIdx, skipped, unparsed := trySkipGitRedirect(args, i, stripRedirs)
		if unparsed {
			return "[RELAY_GUARD] malformed git redirection denied during fyr relay session (fail-closed)"
		}
		if skipped {
			i = nextIdx
			continue
		}
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") || a == "-" {
			return ""
		}
		reason, skipNext := checkRelayGitAliasArg(args, argsExp, i)
		if reason != "" {
			return reason
		}
		if skipNext {
			i++
		}
	}
	return ""
}

func checkRelayGitAliasArg(args []string, argsExp []tokenExpandInfo, i int) (string, bool) {
	a, aExp, hasNext := args[i], expandAt(argsExp, i), i+1 < len(args)
	if reason, skip, handled := checkRelayGitConfigFlag(a, aExp, args, argsExp, i, hasNext); handled {
		return reason, skip
	}
	if aExp.hasUnquoted || (aExp.hasAny() && !strings.HasPrefix(a, "-C") && hasExpandBeforeByte(a, aExp.firstExp, 0)) {
		return "[RELAY_GUARD] dynamic git global flag expansion is forbidden during fyr relay sessions (fail-closed)", false
	}
	if slices.Contains(gitGlobalValFlags, a) && hasNext {
		if expandAt(argsExp, i+1).hasUnquoted {
			return "[RELAY_GUARD] unquoted git global flag value expansion is forbidden during fyr relay sessions (fail-closed)", false
		}
		return "", true
	}
	return "", false
}

func checkRelayGitConfigFlag(a string, aExp tokenExpandInfo, args []string, argsExp []tokenExpandInfo, i int, hasNext bool) (string, bool, bool) {
	switch {
	case a == "-c" && hasNext:
		return denyRelayGitConfigValue("-c", args[i+1], expandAt(argsExp, i+1), 0), true, true
	case strings.HasPrefix(a, "-c") && len(a) > 2:
		return denyRelayGitConfigValue("-c", a, aExp, 2), false, true
	case a == "--config-env" && hasNext:
		return denyRelayGitConfigValue("--config-env", args[i+1], expandAt(argsExp, i+1), 0), true, true
	case strings.HasPrefix(a, "--config-env="):
		return denyRelayGitConfigValue("--config-env", a, aExp, len("--config-env=")), false, true
	default:
		return "", false, false
	}
}

func denyRelayGitConfigValue(flag, tok string, exp tokenExpandInfo, pfx int) string {
	if hasGitForbiddenConfigPrefix(tok[pfx:]) || hasExpandBeforeByte(tok, exp.firstExp, pfx) || exp.hasUnquoted {
		return "[RELAY_GUARD] git " + flag + " alias./include./includeIf.* or dynamic config key is forbidden during fyr relay sessions"
	}
	return ""
}

func hasGitForbiddenConfigPrefix(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "alias.") || strings.HasPrefix(low, "include.") || strings.HasPrefix(low, "includeif.")
}

func targetsGitTagOrStdin(args []string) bool {
	for _, a := range args {
		t := strings.TrimSpace(a)
		if t == "--stdin" || strings.HasPrefix(filepath.ToSlash(t), "refs/tags/") {
			return true
		}
	}
	return false
}
