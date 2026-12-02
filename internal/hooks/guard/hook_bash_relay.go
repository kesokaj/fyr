package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxBashInspectDepth = 6

var gitGlobalValFlags = []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--exec-path", "--config-env", "--attr-source"}

var posixShellBoolLongFlags = []string{
	"--debugger", "--dump-po-strings", "--dump-strings", "--help", "--login",
	"--noediting", "--noprofile", "--norc", "--posix", "--pretty-print",
	"--protected", "--restricted", "--verbose", "--version", "--wordexp",
}

// IsRelaySession reports whether the current process runs inside a FYR_RELAY=1 session.
func IsRelaySession() bool {
	return os.Getenv("FYR_RELAY") == "1"
}

func inspectBashCommandTreeDepth(cmd string, depth int, inheritedSep string) (string, bool) {
	if depth > maxBashInspectDepth {
		if IsRelaySession() {
			return "[RELAY_GUARD] nested command inspection depth limit exceeded during fyr relay session (fail-closed)", false
		}
		return "", false
	}
	needPromptGuard := false
	exportedPrompt := false
	listSep := ""
	for _, seg := range SplitShellSegmentsWithSep(cmd) {
		listSep = nextListSep(listSep, seg.PrevSep)
		toks := TokenizeShellSegment(seg.Text)
		if isExportEnvAssign(toks, "GIT_TERMINAL_PROMPT") {
			exportedPrompt = true
		}
		chainSep := effectiveChainSep(inheritedSep, listSep)
		reason, segPrompt := inspectShellSegment(seg.Text, seg.PrevSep, toks, exportedPrompt, depth, chainSep)
		if reason != "" {
			return reason, false
		}
		needPromptGuard = needPromptGuard || segPrompt
	}
	for _, sub := range ExtractSubshellCmds(cmd) {
		if reason, subGuard := inspectBashCommandTreeDepth(sub, depth+1, inheritedSep); reason != "" {
			return reason, false
		} else if subGuard && !exportedPrompt {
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

func inspectShellTokens(toks []string, prevSep string, exportedPrompt bool, depth int, chainSep string) (string, bool) {
	if reason := checkRelayGitConfigEnv(toks); reason != "" {
		return reason, false
	}
	cmdTok, rest, unparsed := unwrapSegmentCommandDetailed(toks)
	if unparsed {
		return relayFailClosed("[RELAY_GUARD] unparsed shell compound/wrapper construct denied during fyr relay session (fail-closed)"), false
	}
	if cmdTok == "" {
		return "", false
	}
	if reason, guardPrompt, handled := inspectNestedShellTokens(cmdTok, rest, prevSep, exportedPrompt, depth, chainSep); handled {
		return reason, guardPrompt
	}
	if reason := checkSegmentGuards(cmdTok, rest, chainSep); reason != "" {
		return reason, false
	}
	if cmdTok == "sudo" {
		if subToks := unwrapSudoCommand(rest); len(subToks) > 0 {
			return inspectShellTokens(subToks, "", exportedPrompt, depth+1, chainSep)
		}
	}
	if cmdTok == "git" && needsGitPromptGuard(rest) && !exportedPrompt && !hasLeadingEnvAssign(toks, "GIT_TERMINAL_PROMPT") {
		return "", true
	}
	return "", false
}

func inspectNestedShellTokens(cmdTok string, rest []string, prevSep string, exportedPrompt bool, depth int, chainSep string) (string, bool, bool) {
	nested, ok, shellUnparsed := extractNestedShellCommandDetailed(cmdTok, rest, prevSep)
	if shellUnparsed {
		return relayFailClosed("[RELAY_GUARD] unparsed shell invocation denied during fyr relay session (fail-closed)"), false, true
	}
	if ok {
		reason, needGuard := inspectBashCommandTreeDepth(nested, depth+1, chainSep)
		return reason, needGuard, true
	}
	if cmdTok == "xargs" {
		if subToks := unwrapXargsCommand(rest); len(subToks) > 0 {
			reason, needGuard := inspectShellTokens(subToks, "", exportedPrompt, depth+1, chainSep)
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
			if reason := checkRelayGitConfigEnvDepth(TokenizeShellSegment(splitArg), depth+1); reason != "" {
				return reason
			}
			continue
		}
		t := strings.TrimLeft(raw, "({")
		eq := strings.IndexByte(t, '=')
		if eq <= 0 {
			continue
		}
		key := t[:eq]
		if key == "GIT_CONFIG_PARAMETERS" || key == "GIT_CONFIG_COUNT" || key == "GIT_CONFIG_GLOBAL" ||
			key == "GIT_CONFIG_SYSTEM" || strings.HasPrefix(key, "GIT_CONFIG_KEY_") {
			return "[RELAY_GUARD] GIT_CONFIG_* env override is forbidden during fyr relay sessions"
		}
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

func unwrapPassThroughWrapperDetailed(kind string, toks []string) ([]string, bool, bool) {
	switch kind {
	case "nohup", "setsid":
		rem, unparsed := skipFlagTokensDetailed(toks, nil, []string{"-w", "--wait", "-c", "--ctty", "-f", "--fork"}, false)
		return rem, true, unparsed
	case "nice":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-n", "--adjustment"}, nil, true)
		return rem, true, unparsed
	case "stdbuf":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-i", "-o", "-e", "--input", "--output", "--error"}, nil, false)
		return rem, true, unparsed
	case "ionice":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-c", "-n", "-p", "-P", "-u", "--class", "--classdata", "--pid", "--pgid", "--uid"}, []string{"-t", "--ignore"}, false)
		return rem, true, unparsed
	case "timeout":
		rem, unparsed := skipFlagTokensDetailed(toks, []string{"-k", "-s", "--kill-after", "--signal"}, []string{"-v", "--verbose", "--preserve-status", "--foreground"}, false)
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

func skipFlagTokensDetailed(toks, valFlags, boolFlags []string, allowNegNum bool) ([]string, bool) {
	for i := 0; i < len(toks); i++ {
		a := toks[i]
		if a == "--" {
			return toks[i+1:], false
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return toks[i:], false
		}
		if slices.Contains(valFlags, a) {
			if i+1 >= len(toks) {
				return toks[i:], true
			}
			i++
			continue
		}
		if slices.Contains(boolFlags, a) || hasLongValEqPrefix(a, valFlags) || hasShortValPrefix(a, valFlags) || (allowNegNum && isNegDigits(a)) {
			continue
		}
		return toks[i:], true
	}
	return nil, false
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

func unwrapSudoCommand(args []string) []string {
	valLong := []string{"--user", "--group", "--host", "--prompt", "--chdir", "--chroot", "--role", "--type"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return args[i+1:]
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return args[i:]
		}
		if strings.HasPrefix(a, "--") {
			if slices.Contains(valLong, a) {
				i++
			}
			continue
		}
		if _, skipNext := scanGitShortCluster(a[1:], "", "ughpCTDrtURac", ""); skipNext {
			i++
		}
	}
	return nil
}

func extractNestedShellCommandDetailed(cmd string, rest []string, prevSep string) (string, bool, bool) {
	if cmd == "eval" {
		nested, ok := extractEvalNestedCommand(rest)
		return nested, ok, false
	}
	if !slices.Contains([]string{"sh", "bash", "zsh", "dash", "ksh"}, cmd) {
		return "", false, false
	}
	return extractPosixShellDashC(rest, prevSep)
}

func extractEvalNestedCommand(rest []string) (string, bool) {
	if len(rest) == 0 {
		return "", false
	}
	if rest[0] == "--" {
		rest = rest[1:]
	}
	return strings.Join(rest, " "), len(rest) > 0
}

func extractPosixShellDashC(rest []string, prevSep string) (string, bool, bool) {
	seenC, sawS := false, false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" || a == "-" {
			return finishPosixShellPositional(rest[i+1:], prevSep, seenC, sawS)
		}
		if a == "" || a == "+" || (a[0] != '-' && a[0] != '+') {
			return finishPosixShellPositional(rest[i:], prevSep, seenC, sawS)
		}
		next, hasC, hasS, ok := stepPosixShellOption(rest, i)
		if !ok {
			return "", false, true
		}
		seenC, sawS, i = seenC || hasC, sawS || hasS, next
	}
	return "", false, !seenC && hasStdinShellSource(nil, prevSep, sawS)
}

func finishPosixShellPositional(rem []string, prevSep string, seenC, sawS bool) (string, bool, bool) {
	if seenC {
		if len(rem) > 0 {
			return rem[0], rem[0] != "", false
		}
		return "", false, false
	}
	return "", false, hasStdinShellSource(rem, prevSep, sawS)
}

func stepPosixShellOption(rest []string, i int) (int, bool, bool, bool) {
	a := rest[i]
	if a == "--rcfile" || a == "--init-file" {
		return i + 1, false, false, i+1 < len(rest)
	}
	if strings.HasPrefix(a, "--rcfile=") || strings.HasPrefix(a, "--init-file=") {
		return i, false, false, true
	}
	if strings.HasPrefix(a, "--") {
		return i, false, false, slices.Contains(posixShellBoolLongFlags, a)
	}
	hasC, hasS, skipArgs := scanPosixShellFlagCluster(a)
	return i + skipArgs, hasC, hasS, i+skipArgs < len(rest)
}

func scanPosixShellFlagCluster(a string) (bool, bool, int) {
	hasC, hasS, skipArgs := false, false, 0
	isDash := a[0] == '-'
	for j := 1; j < len(a); j++ {
		switch a[j] {
		case 'c':
			if isDash {
				hasC = true
			}
		case 's':
			if isDash {
				hasS = true
			}
		case 'o', 'O':
			skipArgs++
		}
	}
	return hasC, hasS, skipArgs
}

func hasStdinShellSource(rem []string, prevSep string, sawS bool) bool {
	if sawS || prevSep == "|" || prevSep == "|&" {
		return true
	}
	for _, a := range rem {
		if isStdinRedirectToken(a) {
			return true
		}
	}
	return false
}

func isStdinRedirectToken(tok string) bool {
	i := 0
	for i < len(tok) && tok[i] >= '0' && tok[i] <= '9' {
		i++
	}
	return i < len(tok) && tok[i] == '<'
}

func unwrapXargsCommand(rest []string) []string {
	valLong := []string{"--replace", "--max-lines", "--max-args", "--max-procs", "--delimiter", "--eof", "--max-chars", "--arg-file"}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			return rest[i+1:]
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return rest[i:]
		}
		if strings.HasPrefix(a, "--") {
			if slices.Contains(valLong, a) {
				i++
			}
			continue
		}
		if _, skipNext := scanGitShortCluster(a[1:], "", "ILnPdEsaR", "i"); skipNext {
			i++
		}
	}
	return nil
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
	if reason := checkRelayGitConfigAlias(args); reason != "" {
		return reason
	}
	switch sub, subArgs := SkipGitGlobalFlags(args); sub {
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
	for i := 0; i < len(args); i++ {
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
