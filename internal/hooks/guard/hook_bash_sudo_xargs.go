package guard

import (
	"path/filepath"
	"slices"
	"strings"
)

var sudoValLongFlags = []string{
	"--user", "--group", "--host", "--prompt", "--chdir", "--chroot",
	"--role", "--type", "--close-from", "--command-timeout",
	"--other-user", "--auth-type", "--login-class",
}

var sudoBoolLongFlags = []string{
	"--non-interactive", "--background", "--bell", "--edit", "--preserve-env",
	"--set-home", "--login", "--remove-timestamp", "--reset-timestamp",
	"--list", "--preserve-groups", "--shell", "--stdin", "--validate",
	"--version", "--help", "--askpass", "--no-update",
}

var xargsValLongFlags = []string{
	"--max-args", "--max-procs", "--delimiter", "--max-chars",
	"--arg-file", "--process-slot-var",
}

var xargsOptValLongFlags = []string{
	"--replace", "--eof", "--max-lines",
}

var xargsBoolLongFlags = []string{
	"--null", "--exit", "--interactive", "--no-run-if-empty",
	"--open-tty", "--verbose", "--show-limits", "--help", "--version",
}

func unwrapSudoCommandDetailed(args []string, argsExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	shellMode := false
	for i := 0; i < len(args); i++ {
		a, aExp := args[i], expandAt(argsExp, i)
		if a == "--" {
			if IsRelaySession() && aExp.hasAny() {
				return nil, nil, shellMode, true
			}
			rem := args[i+1:]
			return rem, tailExpand(argsExp, len(args), len(rem)), shellMode, false
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			rem := args[i:]
			return rem, tailExpand(argsExp, len(args), len(rem)), shellMode, false
		}
		next, isShell, unparsed := stepSudoFlag(args, argsExp, i, a, aExp)
		shellMode = shellMode || isShell
		if unparsed {
			return nil, nil, shellMode, true
		}
		i = next
	}
	return nil, nil, shellMode, false
}

func stepSudoFlag(args []string, argsExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo) (int, bool, bool) {
	if strings.HasPrefix(a, "--") {
		return stepSudoLongFlag(args, argsExp, i, a, aExp)
	}
	return stepSudoShortCluster(args, argsExp, i, a[1:], aExp)
}

func stepSudoLongFlag(args []string, argsExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo) (int, bool, bool) {
	if slices.Contains(sudoValLongFlags, a) {
		if i+1 >= len(args) || relayHasValFlagExp(aExp, expandAt(argsExp, i+1)) {
			return i, false, true
		}
		return i + 1, false, false
	}
	if hasLongValEqPrefix(a, sudoValLongFlags) || strings.HasPrefix(a, "--preserve-env=") {
		return i, false, relayHasEqFlagExp(a, aExp)
	}
	if slices.Contains(sudoBoolLongFlags, a) {
		return i, a == "--shell" || a == "--login", relayHasAnyExp(aExp)
	}
	return i, false, IsRelaySession()
}

func stepSudoShortCluster(args []string, argsExp []tokenExpandInfo, i int, cl string, aExp tokenExpandInfo) (int, bool, bool) {
	shellMode := false
	for j := 0; j < len(cl); j++ {
		c := cl[j]
		if c == 's' || c == 'i' {
			shellMode = true
		}
		if strings.IndexByte("ughpCTDrtURac", c) >= 0 {
			return finishSudoShortVal(args, argsExp, i, j, len(cl), aExp, shellMode)
		}
		if strings.IndexByte("AbBEeHhiKkLlnPSsVv", c) < 0 && IsRelaySession() {
			return i, shellMode, true
		}
	}
	return i, shellMode, IsRelaySession() && aExp.hasAny()
}

func finishSudoShortVal(args []string, argsExp []tokenExpandInfo, i, j, clLen int, aExp tokenExpandInfo, shellMode bool) (int, bool, bool) {
	if IsRelaySession() && aExp.hasAny() && aExp.firstExp <= j+1 {
		return i, shellMode, true
	}
	if j == clLen-1 {
		if i+1 >= len(args) {
			return i, shellMode, true
		}
		if IsRelaySession() && expandAt(argsExp, i+1).hasUnquoted {
			return i, shellMode, true
		}
		return i + 1, shellMode, false
	}
	return i, shellMode, IsRelaySession() && aExp.hasUnquoted
}

func unwrapXargsCommandDetailed(rest []string, restExp []tokenExpandInfo) ([]string, []tokenExpandInfo, string, bool) {
	replStr := ""
	for i := 0; i < len(rest); i++ {
		a, aExp := rest[i], expandAt(restExp, i)
		if a == "--" {
			if IsRelaySession() && aExp.hasAny() {
				return nil, nil, replStr, true
			}
			rem := rest[i+1:]
			return rem, tailExpand(restExp, len(rest), len(rem)), replStr, false
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			rem := rest[i:]
			return rem, tailExpand(restExp, len(rest), len(rem)), replStr, false
		}
		next, repl, unparsed := stepXargsFlag(rest, restExp, i, a, aExp)
		if repl != "" {
			replStr = repl
		}
		if unparsed {
			return nil, nil, replStr, true
		}
		i = next
	}
	return nil, nil, replStr, false
}

func stepXargsFlag(rest []string, restExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo) (int, string, bool) {
	if strings.HasPrefix(a, "--") {
		return stepXargsLongFlag(rest, restExp, i, a, aExp)
	}
	return stepXargsShortCluster(rest, restExp, i, a[1:], aExp)
}

func stepXargsLongFlag(rest []string, restExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo) (int, string, bool) {
	if slices.Contains(xargsValLongFlags, a) {
		if i+1 >= len(rest) {
			return i, "", true
		}
		if IsRelaySession() && (aExp.hasAny() || expandAt(restExp, i+1).hasUnquoted) {
			return i, "", true
		}
		return i + 1, "", false
	}
	if hasLongValEqPrefix(a, xargsValLongFlags) {
		if IsRelaySession() && (hasExpandBeforeByte(a, aExp.firstExp, 0) || aExp.hasUnquoted) {
			return i, "", true
		}
		return i, "", false
	}
	if repl, matched, unparsed := matchXargsOptValLong(a, aExp); matched {
		return i, repl, unparsed
	}
	if slices.Contains(xargsBoolLongFlags, a) {
		return i, "", IsRelaySession() && aExp.hasAny()
	}
	return i, "", IsRelaySession()
}

func matchXargsOptValLong(a string, aExp tokenExpandInfo) (string, bool, bool) {
	for _, f := range xargsOptValLongFlags {
		if a == f {
			return xargsReplaceStr(f, ""), true, relayHasAnyExp(aExp)
		}
		if val, ok := strings.CutPrefix(a, f+"="); ok {
			bad := relayHasEqFlagExp(a, aExp) || (f == "--replace" && relayHasAnyExp(aExp))
			return xargsReplaceStr(f, val), true, bad
		}
	}
	return "", false, false
}

func xargsReplaceStr(flag, val string) string {
	if flag != "--replace" {
		return ""
	}
	if val == "" {
		return "{}"
	}
	return val
}

func stepXargsShortCluster(rest []string, restExp []tokenExpandInfo, i int, cl string, aExp tokenExpandInfo) (int, string, bool) {
	for j := 0; j < len(cl); j++ {
		c := cl[j]
		if strings.IndexByte("ILnPdEsaRJS", c) >= 0 {
			return finishXargsShortVal(rest, restExp, i, j, cl, aExp)
		}
		if strings.IndexByte("iel", c) >= 0 {
			return finishXargsShortOpt(i, j, cl, aExp)
		}
		if strings.IndexByte("0oprtvx", c) < 0 && IsRelaySession() {
			return i, "", true
		}
	}
	return i, "", IsRelaySession() && aExp.hasAny()
}

func xargsRelayValBad(isRepl bool, e tokenExpandInfo) bool {
	return IsRelaySession() && (e.hasUnquoted || (isRepl && e.hasAny()))
}

func finishXargsShortVal(rest []string, restExp []tokenExpandInfo, i, j int, cl string, aExp tokenExpandInfo) (int, string, bool) {
	c := cl[j]
	isRepl := c == 'I' || c == 'J'
	if relayHasAnyExp(aExp) && aExp.firstExp <= j+1 {
		return i, "", true
	}
	if j == len(cl)-1 {
		if i+1 >= len(rest) || xargsRelayValBad(isRepl, expandAt(restExp, i+1)) {
			return i, "", true
		}
		if isRepl {
			return i + 1, rest[i+1], false
		}
		return i + 1, "", false
	}
	repl := ""
	if isRepl {
		repl = cl[j+1:]
	}
	return i, repl, xargsRelayValBad(isRepl, aExp)
}

func finishXargsShortOpt(i, j int, cl string, aExp tokenExpandInfo) (int, string, bool) {
	if relayHasAnyExp(aExp) && aExp.firstExp <= j+1 {
		return i, "", true
	}
	isRepl := cl[j] == 'i'
	repl := ""
	if isRepl {
		if j+1 < len(cl) {
			repl = cl[j+1:]
		} else {
			repl = "{}"
		}
	}
	return i, repl, xargsRelayValBad(isRepl, aExp)
}

func checkRelayXargsInvocation(subToks []string, replStr string) string {
	if !IsRelaySession() || len(subToks) == 0 {
		return ""
	}
	if replStr != "" && xargsTokensContainRepl(subToks, replStr) {
		return "[RELAY_GUARD] xargs placeholder substitution is forbidden during fyr relay sessions (fail-closed)"
	}
	base := filepath.Base(subToks[0])
	if isXargsDynamicTarget(base) {
		return "[RELAY_GUARD] xargs invoking shell or wrapper " + base + " is forbidden during fyr relay sessions (fail-closed)"
	}
	if base == "git" {
		return checkRelayXargsGit(subToks[1:])
	}
	return ""
}

func xargsTokensContainRepl(toks []string, replStr string) bool {
	for _, t := range toks {
		if strings.Contains(t, replStr) {
			return true
		}
	}
	return false
}

func isXargsDynamicTarget(base string) bool {
	switch base {
	case "sh", "bash", "dash", "zsh", "ksh", "eval",
		"env", "sudo", "command", "exec", "time", "builtin",
		"nohup", "setsid", "nice", "stdbuf", "ionice", "timeout", "xargs":
		return true
	default:
		return false
	}
}

func checkRelayXargsGit(args []string) string {
	sub, subArgs := skipGitGlobalFlags(args, false)
	if sub == "" {
		return "[RELAY_GUARD] xargs with bare git (stdin-supplied subcommand) is forbidden during fyr relay sessions (fail-closed)"
	}
	if sub == "tag" && !hasExplicitGitTagList(subArgs) {
		return "[RELAY_GUARD] xargs git tag without --list/-l is forbidden during fyr relay sessions (fail-closed)"
	}
	if sub == "update-ref" {
		return "[RELAY_GUARD] xargs git update-ref is forbidden during fyr relay sessions (fail-closed)"
	}
	return ""
}

func hasExplicitGitTagList(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-l" || a == "--list" || strings.HasPrefix(a, "--list=") {
			return true
		}
	}
	return false
}
