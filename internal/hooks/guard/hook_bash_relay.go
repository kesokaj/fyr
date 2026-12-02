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

func inspectBashCommandTreeDepth(cmd string, depth int, inheritedSep string) (string, bool) {
	if depth > maxBashInspectDepth {
		return relayFailClosed("[RELAY_GUARD] nested command inspection depth limit exceeded during fyr relay session (fail-closed)"), false
	}
	segs, splitUnparsed := SplitShellSegmentsDetailed(cmd)
	if splitUnparsed {
		if reason := relayFailClosed("[RELAY_GUARD] malformed or unterminated heredoc denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false
		}
	}
	reason, needPromptGuard, exportedPrompt := inspectBashSegments(segs, depth, inheritedSep)
	if reason != "" {
		return reason, false
	}
	subs, subUnparsed := extractSubshellCmdsDetailed(cmd)
	if subUnparsed {
		if r := relayFailClosed("[RELAY_GUARD] malformed or unparsed subshell construct denied during fyr relay session (fail-closed)"); r != "" {
			return r, false
		}
	}
	return inspectBashSubshells(subs, depth, inheritedSep, exportedPrompt, needPromptGuard)
}

func inspectBashSegments(segs []ShellSegment, depth int, inheritedSep string) (string, bool, bool) {
	needPromptGuard, exportedPrompt, listSep := false, false, ""
	for _, seg := range segs {
		listSep = nextListSep(listSep, seg.PrevSep)
		reason, segPrompt, segExported := inspectShellSegment(seg.Text, seg.PrevSep, exportedPrompt, depth, effectiveChainSep(inheritedSep, listSep))
		exportedPrompt = exportedPrompt || segExported
		if reason != "" {
			return reason, false, exportedPrompt
		}
		needPromptGuard = needPromptGuard || segPrompt
	}
	return "", needPromptGuard, exportedPrompt
}

func inspectBashSubshells(subs []string, depth int, inheritedSep string, exportedPrompt, needPromptGuard bool) (string, bool) {
	for _, sub := range subs {
		reason, subGuard := inspectBashCommandTreeDepth(sub, depth+1, inheritedSep)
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

func inspectShellTokens(toks []string, rawSeg, prevSep string, exportedPrompt, hasStdinRedir bool, depth int, chainSep string) (string, bool) {
	if reason := checkRelayGitConfigEnv(toks); reason != "" {
		return reason, false
	}
	cmdTok, rest, unparsed := unwrapSegmentCommandOpts(toks, rawSeg, false)
	if unparsed {
		return relayFailClosed("[RELAY_GUARD] unparsed shell compound/wrapper construct denied during fyr relay session (fail-closed)"), false
	}
	if cmdTok == "" {
		return "", false
	}
	if reason, guardPrompt, handled := inspectNestedShellTokens(cmdTok, rest, prevSep, exportedPrompt, hasStdinRedir, depth, chainSep); handled {
		return reason, guardPrompt
	}
	if reason := checkSegmentGuards(cmdTok, rest, chainSep); reason != "" {
		return reason, false
	}
	if cmdTok == "sudo" {
		if subToks := unwrapSudoCommand(rest); len(subToks) > 0 {
			return inspectShellTokens(subToks, "", "", exportedPrompt, hasStdinRedir, depth+1, chainSep)
		}
	}
	if cmdTok == "git" && needsGitPromptGuard(rest) && !exportedPrompt && !hasLeadingEnvAssign(toks, "GIT_TERMINAL_PROMPT") {
		return "", true
	}
	return "", false
}

func inspectNestedShellTokens(cmdTok string, rest []string, prevSep string, exportedPrompt, hasStdinRedir bool, depth int, chainSep string) (string, bool, bool) {
	nested, ok, shellUnparsed := extractNestedShellCommandDetailed(cmdTok, rest, prevSep, hasStdinRedir)
	if shellUnparsed {
		return relayFailClosed("[RELAY_GUARD] unparsed shell invocation denied during fyr relay session (fail-closed)"), false, true
	}
	if ok {
		reason, needGuard := inspectBashCommandTreeDepth(nested, depth+1, chainSep)
		return reason, needGuard, true
	}
	if cmdTok == "xargs" {
		if subToks := unwrapXargsCommand(rest); len(subToks) > 0 {
			reason, needGuard := inspectShellTokens(subToks, "", "", exportedPrompt, false, depth+1, chainSep)
			return reason, needGuard, true
		}
	}
	return "", false, false
}

func checkRelayGitConfigEnv(toks []string) string {
	return checkRelayGitConfigEnvDepth(toks, 0)
}

func checkRelayGitConfigEnvDepth(toks []string, depth int) string {
	if !IsRelaySession() {
		return ""
	}
	if depth > maxBashInspectDepth {
		return "[RELAY_GUARD] nested env -S depth limit exceeded during fyr relay session (fail-closed)"
	}
	for i := 0; i < len(toks); i++ {
		raw := toks[i]
		if splitArg, ok := extractEnvSplitStringArg(toks, &i); ok {
			if reason := checkRelayGitConfigSplitArg(splitArg, depth); reason != "" {
				return reason
			}
			continue
		}
		if reason := checkRelayGitConfigAssign(raw); reason != "" {
			return reason
		}
	}
	return ""
}

func checkRelayGitConfigSplitArg(splitArg string, depth int) string {
	splitToks, splitUnparsed := tokenizeEnvSplitString(splitArg)
	if splitUnparsed {
		return "[RELAY_GUARD] unparsed env -S argument denied during fyr relay session (fail-closed)"
	}
	return checkRelayGitConfigEnvDepth(splitToks, depth+1)
}

func checkRelayGitConfigAssign(raw string) string {
	t := strings.TrimLeft(raw, "({")
	eq := strings.IndexByte(t, '=')
	if eq <= 0 {
		return ""
	}
	key := t[:eq]
	if key == "GIT_CONFIG_PARAMETERS" || key == "GIT_CONFIG_COUNT" || key == "GIT_CONFIG_GLOBAL" ||
		key == "GIT_CONFIG_SYSTEM" || strings.HasPrefix(key, "GIT_CONFIG_KEY_") {
		return "[RELAY_GUARD] GIT_CONFIG_* env override is forbidden during fyr relay sessions"
	}
	return ""
}

func extractEnvSplitStringArg(toks []string, idx *int) (string, bool) {
	a := toks[*idx]
	if (a == "-S" || a == "--split-string") && *idx+1 < len(toks) {
		*idx++
		return toks[*idx], true
	}
	if rest, ok := strings.CutPrefix(a, "--split-string="); ok {
		return rest, true
	}
	if len(a) >= 2 && a[0] == '-' && a[1] != '-' {
		return extractEnvSplitShortCluster(a[1:], toks, idx)
	}
	return "", false
}

func extractEnvSplitShortCluster(cl string, toks []string, idx *int) (string, bool) {
	for j := 0; j < len(cl); j++ {
		if cl[j] == 'i' || cl[j] == '0' || cl[j] == 'v' {
			continue
		}
		if cl[j] != 'S' {
			return "", false
		}
		if j+1 < len(cl) {
			return cl[j+1:], true
		}
		if *idx+1 < len(toks) {
			*idx++
			return toks[*idx], true
		}
		return "", false
	}
	return "", false
}

func unwrapPassThroughWrapperDetailed(kind string, toks []string, stripRedirs bool) ([]string, bool, bool) {
	switch kind {
	case "nohup", "setsid":
		rem, unparsed := skipFlagTokensDetailed(toks, nil, []string{"-w", "--wait", "-c", "--ctty", "-f", "--fork"}, false, stripRedirs)
		return rem, true, unparsed
	case "nice":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-n", "--adjustment"}, nil, true, stripRedirs)
		return rem, true, unparsed
	case "stdbuf":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-i", "-o", "-e", "--input", "--output", "--error"}, nil, false, stripRedirs)
		return rem, true, unparsed
	case "ionice":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-c", "-n", "-p", "-P", "-u", "--class", "--classdata", "--pid", "--pgid", "--uid"}, []string{"-t", "--ignore"}, false, stripRedirs)
		return rem, true, unparsed
	case "timeout":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-k", "-s", "--kill-after", "--signal"}, []string{"-v", "--verbose", "--preserve-status", "--foreground"}, false, stripRedirs)
		if unparsed {
			return rem, true, true
		}
		if len(rem) > 1 {
			return rem[1:], true, false
		}
		return nil, true, false
	default:
		return nil, false, false
	}
}

func skipFlagTokensDetailed(toks, valFlags, boolFlags []string, allowNegNum, stripRedirs bool) ([]string, bool) {
	for i := 0; i < len(toks); i++ {
		if stripRedirs {
			nextIdx, skipped, unparsed := skipLeadingRedirectsAt(toks, i)
			if unparsed {
				return toks[i:], true
			}
			if skipped {
				i = nextIdx - 1
				continue
			}
		}
		next, stop, flagUnparsed := stepWrapperFlagToken(toks, i, valFlags, boolFlags, allowNegNum)
		if stop {
			return toks[next:], flagUnparsed
		}
		i = next
	}
	return nil, false
}

func stepWrapperFlagToken(toks []string, i int, valFlags, boolFlags []string, allowNegNum bool) (int, bool, bool) {
	a := toks[i]
	if a == "--" {
		return i + 1, true, false
	}
	if !strings.HasPrefix(a, "-") || a == "-" {
		return i, true, false
	}
	if slices.Contains(valFlags, a) {
		if i+1 >= len(toks) {
			return i, true, true
		}
		return i + 1, false, false
	}
	if isStandaloneWrapperFlag(a, valFlags, boolFlags, allowNegNum) {
		return i, false, false
	}
	return i, true, true
}

func isStandaloneWrapperFlag(a string, valFlags, boolFlags []string, allowNegNum bool) bool {
	return slices.Contains(boolFlags, a) || hasLongValEqPrefix(a, valFlags) || hasShortValPrefix(a, valFlags) || (allowNegNum && isNegDigits(a))
}

func hasLongValEqPrefix(tok string, valFlags []string) bool {
	for _, f := range valFlags {
		if strings.HasPrefix(f, "--") && strings.HasPrefix(tok, f+"=") {
			return true
		}
	}
	return false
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

func checkRelayBashGuard(cmd string, args []string) string {
	if !IsRelaySession() {
		return ""
	}
	if cmd == "git-send-pack" {
		return "[RELAY_GUARD] git-send-pack is forbidden during fyr relay sessions (keep commits local)"
	}
	if cmd != "git" {
		return ""
	}
	if reason := checkRelayGitConfigAliasOpts(args, false); reason != "" {
		return reason
	}
	switch sub, subArgs := skipGitGlobalFlags(args, false); sub {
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

func checkRelayGitConfigAlias(args []string) string {
	return checkRelayGitConfigAliasOpts(args, true)
}

func checkRelayGitConfigAliasOpts(args []string, stripRedirs bool) string {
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
		reason, skipNext := checkRelayGitAliasArg(args, i)
		if reason != "" {
			return reason
		}
		if skipNext {
			i++
		}
	}
	return ""
}

func checkRelayGitAliasArg(args []string, i int) (string, bool) {
	a := args[i]
	hasNext := i+1 < len(args)
	switch {
	case a == "-c" && hasNext:
		if hasGitAliasPrefix(args[i+1]) {
			return "[RELAY_GUARD] git -c alias.* is forbidden during fyr relay sessions", false
		}
		return "", true
	case strings.HasPrefix(a, "-c") && len(a) > 2:
		if hasGitAliasPrefix(a[2:]) {
			return "[RELAY_GUARD] git -c alias.* is forbidden during fyr relay sessions", false
		}
	case a == "--config-env" && hasNext:
		if hasGitAliasPrefix(args[i+1]) {
			return "[RELAY_GUARD] git --config-env alias.* is forbidden during fyr relay sessions", false
		}
		return "", true
	case strings.HasPrefix(strings.ToLower(a), "--config-env=alias."):
		return "[RELAY_GUARD] git --config-env alias.* is forbidden during fyr relay sessions", false
	case slices.Contains(gitGlobalValFlags, a) && hasNext:
		return "", true
	}
	return "", false
}

func hasGitAliasPrefix(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "alias.")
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
