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

var sudoAllLongFlags = slices.Concat(sudoValLongFlags, sudoBoolLongFlags)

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

var xargsAllLongFlags = slices.Concat(xargsValLongFlags, xargsOptValLongFlags, xargsBoolLongFlags)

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
	canon, _, hasEq, ok := matchGNULongOpt(a, sudoAllLongFlags)
	if !ok {
		return i, false, IsRelaySession()
	}
	if slices.Contains(sudoValLongFlags, canon) {
		if hasEq {
			return i, false, relayHasEqFlagExp(a, aExp)
		}
		if i+1 >= len(args) || relayHasValFlagExp(aExp, expandAt(argsExp, i+1)) {
			return i, false, true
		}
		return i + 1, false, false
	}
	if hasEq {
		if canon == "--preserve-env" {
			return i, false, relayHasEqFlagExp(a, aExp)
		}
		return i, false, IsRelaySession()
	}
	return i, canon == "--shell" || canon == "--login", relayHasAnyExp(aExp)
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
	canon, val, hasEq, ok := matchGNULongOpt(a, xargsAllLongFlags)
	if !ok {
		return i, "", IsRelaySession()
	}
	if slices.Contains(xargsValLongFlags, canon) {
		return stepXargsLongVal(rest, restExp, i, a, aExp, hasEq)
	}
	if slices.Contains(xargsOptValLongFlags, canon) {
		bad := relayHasAnyExp(aExp)
		if hasEq && canon != "--replace" {
			bad = relayHasEqFlagExp(a, aExp)
		}
		return i, xargsReplaceStr(canon, val), bad
	}
	if hasEq {
		return i, "", IsRelaySession()
	}
	return i, "", relayHasAnyExp(aExp)
}

func stepXargsLongVal(rest []string, restExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo, hasEq bool) (int, string, bool) {
	if hasEq {
		return i, "", relayHasEqFlagExp(a, aExp)
	}
	if i+1 >= len(rest) || relayHasValFlagExp(aExp, expandAt(restExp, i+1)) {
		return i, "", true
	}
	return i + 1, "", false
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
