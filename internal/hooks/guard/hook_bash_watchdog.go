package guard

import (
	"slices"
	"strings"
)

// IsExemptWatchdogGitCmd reports whether a bare `git` invocation (args after
// "git") is a read-only/staging/commit/detach recovery command free of
// config-override, exec-path, pager, external-diff, file-output, or hook-bypass flags.
func IsExemptWatchdogGitCmd(args []string) bool {
	sub, subArgs, ok := parseWatchdogGitSubcommand(args)
	if !ok {
		return false
	}
	switch sub {
	case "status", "add":
		return true
	case "diff":
		return !hasForbiddenWatchdogDiffFlag(subArgs)
	case "commit":
		return !hasWatchdogCommitNoVerify(subArgs)
	case "checkout":
		return hasWatchdogCheckoutDetach(subArgs)
	default:
		return false
	}
}

func parseWatchdogGitSubcommand(args []string) (string, []string, bool) {
	safeValFlags := []string{"-C", "--work-tree", "--namespace", "--super-prefix", "--attr-source"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return nextWatchdogPositional(args, i+1)
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return a, args[i+1:], true
		}
		if isForbiddenWatchdogGitGlobalFlag(a) {
			return "", nil, false
		}
		if !slices.Contains(safeValFlags, a) {
			continue
		}
		if i+1 >= len(args) {
			return "", nil, false
		}
		i++
	}
	return "", nil, false
}

func nextWatchdogPositional(args []string, idx int) (string, []string, bool) {
	if idx >= len(args) {
		return "", nil, false
	}
	return args[idx], args[idx+1:], true
}

func isForbiddenWatchdogGitGlobalFlag(a string) bool {
	return a == "-c" || (strings.HasPrefix(a, "-c") && len(a) > 2) ||
		a == "--git-dir" || strings.HasPrefix(a, "--git-dir=") ||
		a == "--exec-path" || strings.HasPrefix(a, "--exec-path=") ||
		a == "--config-env" || strings.HasPrefix(a, "--config-env=") ||
		a == "-p" || a == "--paginate"
}

func hasForbiddenWatchdogDiffFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--ext-diff" || a == "--textconv" || a == "--no-index" ||
			a == "--output" || strings.HasPrefix(a, "--output=") {
			return true
		}
	}
	return false
}

func hasWatchdogCommitNoVerify(args []string) bool {
	for i := 0; i < len(args); i++ {
		next, hit, stop := stepWatchdogCommitFlag(args, i)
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

func stepWatchdogCommitFlag(args []string, i int) (int, bool, bool) {
	valLong := []string{"--message", "--file", "--reuse-message", "--reedit-message", "--fixup", "--squash", "--author", "--date", "--template", "--cleanup", "--pathspec-from-file", "--trailer"}
	a := args[i]
	switch {
	case a == "--":
		return i, false, true
	case a == "--no-verify":
		return i, true, false
	case strings.HasPrefix(a, "--"):
		if slices.Contains(valLong, a) {
			return i + 1, false, false
		}
		return i, false, false
	case len(a) > 1 && a[0] == '-':
		hit, skipNext := scanWatchdogCommitShort(a[1:])
		if skipNext {
			return i + 1, hit, false
		}
		return i, hit, false
	default:
		return i, false, false
	}
}

func scanWatchdogCommitShort(cl string) (bool, bool) {
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'n':
			return true, false
		case 'm', 'F', 'C', 'c', 't':
			return false, j == len(cl)-1
		case 'S', 'u':
			return false, false
		}
	}
	return false, false
}

func hasWatchdogCheckoutDetach(args []string) bool {
	sawDetach := false
	positionals := 0
	for _, a := range args {
		switch {
		case a == "--detach":
			sawDetach = true
		case a == "-q" || a == "--quiet" || a == "--progress" || a == "--no-progress" || a == "--ignore-other-worktrees":
		case strings.HasPrefix(a, "-") || a == "--":
			return false
		default:
			positionals++
			if positionals > 1 {
				return false
			}
		}
	}
	return sawDetach
}
