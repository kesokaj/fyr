package guard

import (
	"path"
	"strings"
)

func isChainedCommitSep(sep string) bool {
	return sep == "&&" || sep == ";" || sep == "\n" || sep == "&"
}

func chainedCommitSepLabel(sep string) string {
	if sep == "\n" {
		return "newline"
	}
	return sep
}

func nextListSep(curListSep, segPrevSep string) string {
	if isChainedCommitSep(segPrevSep) {
		return segPrevSep
	}
	return curListSep
}

func effectiveChainSep(inheritedSep, listSep string) string {
	if isChainedCommitSep(listSep) {
		return listSep
	}
	if isChainedCommitSep(inheritedSep) {
		return inheritedSep
	}
	return ""
}

func (g bashGuardCtx) checkSegmentGuards(cmdTok string, rest []string, restExp []tokenExpandInfo, chainSep string, stripRedirs bool) string {
	if reason := checkRelayBashGuard(cmdTok, rest, restExp, stripRedirs); reason != "" {
		return reason
	}
	if reason := g.checkInteractiveSegment(cmdTok, rest, restExp, stripRedirs); reason != "" {
		return reason
	}
	return checkGitSafetySegment(cmdTok, rest, chainSep, stripRedirs)
}

func (g bashGuardCtx) inspectShellSegmentWithDBMode(segText, prevSep string, exportedPrompt, inDB bool, depth int, chainSep string, allowCRLFCont bool) (string, bool, bool, bool) {
	reason, segPrompt, segExported, nextInDB := g.inspectShellSegmentOnce(segText, prevSep, exportedPrompt, inDB, depth, chainSep, allowCRLFCont)
	if reason != "" {
		return reason, segPrompt, segExported, nextInDB
	}
	if zshBody, ok := extractZshBracketCaseBodyMode(segText, allowCRLFCont); ok {
		zReason, zPrompt, _, _ := g.inspectShellSegmentOnce(zshBody, prevSep, exportedPrompt, false, depth, chainSep, allowCRLFCont)
		if zReason != "" {
			return zReason, false, segExported, nextInDB
		}
		segPrompt = segPrompt || zPrompt
	}
	if !IsRelaySession() {
		if ifsSeg, changed := splitRawUnquotedIFSMode(segText, allowCRLFCont); changed {
			ifsReason, ifsPrompt, _, _ := g.inspectShellSegmentOnce(ifsSeg, prevSep, exportedPrompt, false, depth, chainSep, allowCRLFCont)
			if ifsReason != "" {
				return ifsReason, false, segExported, nextInDB
			}
			segPrompt = segPrompt || ifsPrompt
		}
	}
	return "", segPrompt, segExported, nextInDB
}

func (g bashGuardCtx) inspectShellSegmentOnce(segText, prevSep string, exportedPrompt, inDB bool, depth int, chainSep string, allowCRLFCont bool) (string, bool, bool, bool) {
	rawSeg, armReason := stripSegmentCaseArm(segText, inDB, allowCRLFCont)
	if armReason != "" {
		return armReason, false, false, false
	}
	toks, tokExp, hasStdinRedir, stripRedirs, braceOv, redirReason := tokenizeSegmentWithFallback(rawSeg, allowCRLFCont)
	if redirReason != "" {
		return redirReason, false, false, false
	}
	segExported := isExportEnvAssign(toks, "GIT_TERMINAL_PROMPT")
	reason, segPrompt, opensDB := g.inspectShellTokensMode(toks, tokExp, rawSeg, prevSep, exportedPrompt || segExported, hasStdinRedir, stripRedirs, inDB, depth, chainSep, allowCRLFCont, braceOv)
	if reason != "" {
		return reason, false, segExported, false
	}
	nextInDB := opensDB
	if inDB {
		dbReason, dbGuard, stillOpen := g.inspectDoubleBracketClause(toks, rawSeg, depth, chainSep, exportedPrompt || segExported, allowCRLFCont)
		if dbReason != "" {
			return dbReason, false, segExported, false
		}
		segPrompt, nextInDB = segPrompt || dbGuard, stillOpen
	}
	if subReason := g.inspectChainedSubshells(segText, depth, chainSep); subReason != "" {
		return subReason, false, segExported, false
	}
	return "", segPrompt, segExported, nextInDB
}

func stripSegmentCaseArm(segText string, inDB, allowCRLFCont bool) (string, string) {
	if inDB {
		return segText, ""
	}
	rawRest, armOK, armUnparsed := stripRawCaseArmHeaderMode(segText, allowCRLFCont)
	if armUnparsed {
		if reason := relayFailClosed("[RELAY_GUARD] unparsed case arm header denied during fyr relay session (fail-closed)"); reason != "" {
			return "", reason
		}
	}
	if armOK {
		return rawRest, ""
	}
	return segText, ""
}

func tokenizeSegmentWithFallback(rawSeg string, allowCRLFCont bool) ([]string, []tokenExpandInfo, bool, bool, braceOverflowInfo, string) {
	toks, tokExp, hasStdinRedir, redirUnparsed, stripRedirs, braceOv := tokenizeSegmentForGuardDetailedMode(rawSeg, allowCRLFCont)
	if !redirUnparsed {
		return toks, tokExp, hasStdinRedir, stripRedirs, braceOv, ""
	}
	if reason := relayFailClosed("[RELAY_GUARD] malformed or dangling shell redirection denied during fyr relay session (fail-closed)"); reason != "" {
		return nil, nil, false, false, braceOv, reason
	}
	if len(toks) == 0 {
		toks, _ = tokenizeGuardShellSegmentMode(rawSeg, allowCRLFCont)
		tokExp, stripRedirs = nil, true
	}
	return toks, tokExp, hasStdinRedir, stripRedirs, braceOv, ""
}

func checkNonRelayBraceOverflow(ur unwrapResult, braceOv braceOverflowInfo) string {
	ov := mergeBraceOverflow(braceOv, ur.braceOv)
	if !ov.any {
		return ""
	}
	if ov.cmd {
		return "[BASH_GUARD] [GIT_SAFETY]/[INTERACTIVE_STDIN] complex brace expansion in command position denied (fail-closed)"
	}
	if isStrictBraceGuardedCmd(ur.cmd) {
		return "[BASH_GUARD] [GIT_SAFETY]/[INTERACTIVE_STDIN] complex brace expansion in guarded command arguments denied (fail-closed)"
	}
	if (ur.sawWrapper || isBraceWrapperCmd(ur.cmd)) && (ov.nonEnvArg || ur.sawEnvSplit) {
		return "[BASH_GUARD] [GIT_SAFETY]/[INTERACTIVE_STDIN] complex brace expansion in wrapper arguments denied (fail-closed)"
	}
	return ""
}

func isStrictBraceGuardedCmd(cmd string) bool {
	switch cmd {
	case "git", "eval", "sh", "bash", "dash", "zsh", "ksh", "sudo", "xargs":
		return true
	default:
		return false
	}
}

func isBraceWrapperCmd(cmd string) bool {
	switch cmd {
	case "env", "command", "builtin", "exec", "nohup", "setsid",
		"nice", "stdbuf", "ionice", "timeout", "time", "coproc":
		return true
	default:
		return false
	}
}

func hasChainedSubshellMarker(segText string) bool {
	return strings.ContainsAny(segText, "$`(")
}

func (g bashGuardCtx) inspectChainedSubshells(segText string, depth int, chainSep string) string {
	if !isChainedCommitSep(chainSep) || !hasChainedSubshellMarker(segText) {
		return ""
	}
	subs, subUnparsed := extractSubshellCmdsDetailed(segText)
	if subUnparsed {
		if reason := relayFailClosed("[RELAY_GUARD] malformed or unparsed subshell construct denied during fyr relay session (fail-closed)"); reason != "" {
			return reason
		}
	}
	for _, sub := range subs {
		if reason, _ := g.inspectBashCommandTreeDepth(sub, depth+1, chainSep); reason != "" {
			return reason
		}
	}
	return ""
}

func checkGitSafetySegment(cmd string, args []string, chainSep string, stripRedirs bool) string {
	if cmd != "git" {
		return ""
	}
	sub, subArgs := skipGitGlobalFlags(args, stripRedirs)
	switch sub {
	case "add", "stage":
		return checkBroadGitAdd(subArgs)
	case "commit":
		if isChainedCommitSep(chainSep) {
			return "[GIT_SAFETY] chaining git commit via " + chainedCommitSepLabel(chainSep) + " is forbidden; verify changes first, inspect git diff --cached --stat, and run git commit in its own command (use git -C <dir> commit for another directory)"
		}
	}
	return ""
}

func broadGitAddReason(offender string) string {
	return "[GIT_SAFETY] broad git add (" + offender + ") is forbidden; stage explicit file paths by name and inspect git diff --cached --stat before committing"
}

func checkBroadGitAdd(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return checkBroadGitAddPathspecs(args[i+1:])
		}
		if len(a) > 1 && a[0] == '-' {
			reason, skipVal := checkBroadGitAddFlag(a)
			if reason != "" {
				return reason
			}
			if skipVal {
				i++
			}
			continue
		}
		if isBroadGitAddPathspec(a) {
			return broadGitAddReason(a)
		}
	}
	return ""
}

func checkBroadGitAddPathspecs(args []string) string {
	for _, a := range args {
		if isBroadGitAddPathspec(a) {
			return broadGitAddReason(a)
		}
	}
	return ""
}

func checkBroadGitAddFlag(a string) (string, bool) {
	if (len(a) >= 3 && strings.HasPrefix("--all", a)) || (len(a) >= 13 && strings.HasPrefix("--no-ignore-removal", a)) {
		return broadGitAddReason(a), false
	}
	if a == "--chmod" || a == "--pathspec-from-file" {
		return "", true
	}
	if !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'A') {
		return broadGitAddReason(a), false
	}
	return "", false
}

func isBroadGitAddPathspec(raw string) bool {
	p := strings.TrimSpace(raw)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, ":") {
		return isBroadGitMagicPathspec(p)
	}
	return isBroadCleanedPathspec(cleanGitPathspec(p))
}

func isBroadGitMagicPathspec(p string) bool {
	if strings.HasPrefix(p, ":(") {
		return isBroadGitLongMagicPathspec(p)
	}
	if rest, ok := strings.CutPrefix(p, ":/"); ok {
		rest = strings.TrimPrefix(rest, ":")
		if rest == "" {
			return true
		}
		cleaned := cleanGitPathspec(rest)
		return cleaned == "/" || isBroadCleanedPathspec(cleaned)
	}
	if rest, ok := strings.CutPrefix(p, "::"); ok {
		return rest != "" && isBroadCleanedPathspec(cleanGitPathspec(rest))
	}
	return false
}

func isBroadGitLongMagicPathspec(p string) bool {
	end := strings.IndexByte(p, ')')
	if end < 0 {
		return false
	}
	magic := p[2:end]
	if hasGitMagicKeyword(magic, "exclude") {
		return false
	}
	rest := strings.TrimSpace(p[end+1:])
	hasTop := hasGitMagicKeyword(magic, "top")
	if rest == "" {
		return hasTop
	}
	cleaned := cleanGitPathspec(rest)
	return isBroadCleanedPathspec(cleaned) || (cleaned == "/" && hasTop)
}

func isBroadCleanedPathspec(cleaned string) bool {
	if cleaned == "." || cleaned == ".." || cleaned == "*" || cleaned == "**" || cleaned == "/*" || cleaned == "/**" {
		return true
	}
	parts := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
	allBroad := len(parts) > 0
	for _, seg := range parts {
		if seg != ".." && seg != "*" && seg != "**" {
			allBroad = false
			break
		}
	}
	return allBroad
}

func hasGitMagicKeyword(magic, want string) bool {
	for _, part := range strings.Split(magic, ",") {
		if strings.TrimSpace(part) == want {
			return true
		}
	}
	return false
}

func cleanGitPathspec(p string) string {
	return path.Clean(strings.ReplaceAll(p, "\\", "/"))
}
