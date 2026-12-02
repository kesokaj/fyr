package guard

import (
	"maps"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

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
	key, cmd := ExtractBashCmdArg(args)
	if key == "" {
		return "", nil
	}
	reason, needPromptGuard := InspectBashCommandTree(cmd)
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
	return inspectBashCommandTreeDepth(cmd, 0, "")
}

func needsGitPromptGuard(rest []string) bool {
	sub, _ := skipGitGlobalFlags(rest, false)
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
	cmd, rest, _ := unwrapSegmentCommandOpts(toks, "", true)
	return cmd, rest
}

// UnwrapEnvOrExec strips flags from env, exec, command, or time wrappers.
func UnwrapEnvOrExec(kind string, toks []string) []string {
	rem, _ := unwrapEnvOrExecDetailed(kind, toks, true)
	return rem
}

func expandEnvSplitArg(toks []string) ([]string, bool, bool) {
	a := toks[0]
	var raw string
	var rest []string
	switch {
	case (a == "-S" || a == "--split-string") && len(toks) > 1:
		raw, rest = toks[1], toks[2:]
	case strings.HasPrefix(a, "--split-string="):
		raw, rest = strings.TrimPrefix(a, "--split-string="), toks[1:]
	case strings.HasPrefix(a, "-S") && len(a) > 2:
		raw, rest = a[2:], toks[1:]
	default:
		return nil, false, false
	}
	subToks, unparsed := tokenizeEnvSplitString(raw)
	if unparsed && IsRelaySession() {
		return nil, true, true
	}
	return append(subToks, rest...), true, false
}

func isIgnoredEnvExecFlag(kind, a string) bool {
	if readledger.IsEnvAssignToken(a) {
		return true
	}
	switch kind {
	case "command", "time":
		return a == "-p"
	case "exec":
		return a == "-c" || a == "-l"
	case "env":
		envBool := []string{"-i", "-0", "-v", "--ignore-environment", "--null", "--debug", "--list-signal-handling"}
		envPref := []string{"--unset=", "--chdir=", "--argv0=", "--block-signal", "--default-signal", "--ignore-signal"}
		return slices.Contains(envBool, a) || hasAnyPrefix(a, envPref)
	default:
		return false
	}
}

func checkInteractiveSegment(cmd string, args []string) string {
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
		return checkInteractiveGitSegment(args)
	}
	return ""
}

func checkInteractiveGitSegment(args []string) string {
	switch sub, subArgs := skipGitGlobalFlags(args, false); sub {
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
	for i := 0; i < len(args); i++ {
		nextIdx, skipped, unparsed := trySkipGitRedirect(args, i, stripRedirs)
		if unparsed {
			return "", nil
		}
		if skipped {
			i = nextIdx
			continue
		}
		if sub, rest, done := matchGitSubcommandAt(args, i); done {
			return sub, rest
		}
		if slices.Contains(gitGlobalValFlags, args[i]) {
			var ok bool
			if i, ok = consumeGitGlobalValArg(args, i, stripRedirs); !ok {
				return "", nil
			}
		}
	}
	return "", nil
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

func matchGitSubcommandAt(args []string, i int) (string, []string, bool) {
	a := args[i]
	if !strings.HasPrefix(a, "-") || a == "-" {
		return a, args[i+1:], true
	}
	if a == "--" && i+1 < len(args) {
		return args[i+1], args[i+2:], true
	}
	return "", nil, false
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
	valLong := []string{"--user", "--group", "--host", "--prompt", "--chdir", "--chroot", "--role", "--type"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--" || !strings.HasPrefix(a, "-") || a == "-":
			return false
		case a == "-n" || a == "--non-interactive":
			return true
		case slices.Contains(valLong, a):
			i++
		case strings.HasPrefix(a, "--"):
		default:
			hit, skipNext := scanGitShortCluster(a[1:], "n", "ughpCTDrtURac", "")
			if hit {
				return true
			}
			if skipNext {
				i++
			}
		}
	}
	return false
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
