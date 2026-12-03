package readledger

import (
	"slices"
	"strings"
)

func isReadOnlySortArgs(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return i == len(args)-1 || (i+1 == len(args)-1 && args[i+1] == "-")
		}
		if a == "-" {
			continue
		}
		if !strings.HasPrefix(a, "-") || len(a) == 1 {
			return false
		}
		nextIdx, ok := stepReadOnlySortFlag(args, i)
		if !ok {
			return false
		}
		i = nextIdx
	}
	return true
}

func stepReadOnlySortFlag(args []string, i int) (int, bool) {
	if strings.HasPrefix(args[i], "--") {
		return stepReadOnlySortLongFlag(args, i)
	}
	return stepReadOnlySortShortCluster(args, i)
}

func stepReadOnlySortLongFlag(args []string, i int) (int, bool) {
	a := args[i]
	boolLongs := []string{
		"--ignore-leading-blanks", "--dictionary-order", "--ignore-case",
		"--general-numeric-sort", "--ignore-nonprinting", "--month-sort",
		"--human-numeric-sort", "--numeric-sort", "--random-sort",
		"--reverse", "--version-sort", "--check", "--debug", "--merge",
		"--stable", "--unique", "--zero-terminated",
	}
	valLongs := []string{
		"--key", "--field-separator", "--temporary-directory",
		"--buffer-size", "--parallel", "--sort", "--batch-size",
	}
	if slices.Contains(boolLongs, a) || strings.HasPrefix(a, "--check=") {
		return i, true
	}
	if slices.Contains(valLongs, a) {
		return i + 1, i+1 < len(args)
	}
	for _, f := range valLongs {
		if strings.HasPrefix(a, f+"=") {
			return i, true
		}
	}
	return i, false
}

func stepReadOnlySortShortCluster(args []string, i int) (int, bool) {
	cl := args[i][1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'o':
			return i, false
		case 'k', 't', 'T', 'S':
			if j+1 < len(cl) {
				return i, true
			}
			return i + 1, i+1 < len(args)
		case 'b', 'd', 'f', 'g', 'i', 'M', 'h', 'n', 'R', 'r', 'V', 'c', 'C', 'm', 's', 'u', 'z':
		default:
			return i, false
		}
	}
	return i, true
}

func applyLossyPipeFilterStage(cur BashFileRead, tool string, args []string) (BashFileRead, bool, bool) {
	var ok bool
	switch tool {
	case "awk":
		ok = isReadOnlyAwkArgs(args)
	case "sort":
		ok = isReadOnlySortArgs(args)
	case "uniq":
		ok = isReadOnlyUniqArgs(args)
	default:
		ok = isReadOnlyFilterArgs(tool, args)
	}
	if !ok {
		return BashFileRead{}, false, false
	}
	cur.LossyPipe = true
	if tool == "wc" {
		cur.MeasureOnly = true
	}
	return cur, false, true
}

func isReadOnlyFilterArgs(tool string, args []string) bool {
	switch tool {
	case "grep", "rg":
		return isStdinPatternFilter(tool, args)
	case "jq":
		return isStdinJqFilter(args)
	case "tr":
		return isStdinPositionalBound(args, 2, nil)
	case "cut":
		return isStdinPositionalBound(args, 0, []string{"-b", "-c", "-d", "-f", "--bytes", "--characters", "--delimiter", "--fields", "--output-delimiter"})
	case "wc":
		return isReadOnlyWcArgs(args)
	case "fold":
		return isStdinPositionalBound(args, 0, []string{"-w", "--width"})
	case "expand":
		return isStdinPositionalBound(args, 0, []string{"-t", "--tabs"})
	case "column":
		return isStdinPositionalBound(args, 0, []string{"-c", "-s", "-o", "-N", "-R", "-H", "-T", "-W", "--output-width", "--separator", "--output-separator"})
	case "rev":
		return isStdinPositionalBound(args, 0, nil)
	default:
		return false
	}
}

func isStdinPatternFilter(tool string, args []string) bool {
	hasExpr, pos := false, 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos += len(args) - i - 1
			break
		}
		if a == "-" {
			continue
		}
		if strings.HasPrefix(a, "-") {
			nextIdx, isExpr, ok := stepStdinPatternFlag(tool, args, i)
			if !ok {
				return false
			}
			hasExpr = hasExpr || isExpr
			i = nextIdx
			continue
		}
		pos++
	}
	if hasExpr {
		return pos == 0
	}
	return pos <= 1
}

func stepStdinPatternFlag(tool string, args []string, i int) (int, bool, bool) {
	a := args[i]
	if strings.HasPrefix(a, "--") {
		return stepStdinPatternLongFlag(tool, args, i)
	}
	return stepStdinPatternShortCluster(args, i)
}

func stepStdinPatternLongFlag(tool string, args []string, i int) (int, bool, bool) {
	a := args[i]
	if isBlockedPatternLongFlag(tool, a) {
		return i, false, false
	}
	if a == "--regexp" {
		return i + 1, true, i+1 < len(args)
	}
	if strings.HasPrefix(a, "--regexp=") {
		return i, true, true
	}
	valLongs := []string{"--max-count", "--after-context", "--before-context", "--context", "--glob", "--type"}
	if slices.Contains(valLongs, a) {
		return i + 1, false, i+1 < len(args)
	}
	for _, f := range valLongs {
		if strings.HasPrefix(a, f+"=") {
			return i, false, true
		}
	}
	boolLongs := []string{
		"--color", "--line-number", "--ignore-case", "--fixed-strings",
		"--extended-regexp", "--basic-regexp", "--perl-regexp", "--invert-match",
		"--count", "--only-matching", "--word-regexp", "--line-regexp",
		"--no-filename", "--with-filename", "--quiet", "--silent",
		"--no-messages", "--text", "--smart-case", "--case-sensitive",
		"--no-heading", "--no-line-number", "--vimgrep", "--json",
		"--multiline", "--trim", "--passthru", "--passthrough",
	}
	return i, false, slices.Contains(boolLongs, a) || strings.HasPrefix(a, "--color=")
}

func isBlockedPatternLongFlag(tool, a string) bool {
	if a == "--file" || strings.HasPrefix(a, "--file=") {
		return true
	}
	return tool == "rg" && (a == "--pre" || strings.HasPrefix(a, "--pre=") || a == "--pre-glob" || strings.HasPrefix(a, "--pre-glob="))
}

func stepStdinPatternShortCluster(args []string, i int) (int, bool, bool) {
	cl := args[i][1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'f':
			return i, false, false
		case 'e':
			if j+1 < len(cl) {
				return i, true, true
			}
			return i + 1, true, i+1 < len(args)
		case 'm', 'A', 'B', 'C', 'g', 't':
			if j+1 < len(cl) {
				return i, false, true
			}
			return i + 1, false, i+1 < len(args)
		}
	}
	return i, false, true
}

func isStdinJqFilter(args []string) bool {
	pos := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos += len(args) - i - 1
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			nextIdx, ok := stepStdinJqFlag(args, i)
			if !ok {
				return false
			}
			i = nextIdx
			continue
		}
		pos++
	}
	return pos <= 1
}

func stepStdinJqFlag(args []string, i int) (int, bool) {
	a := args[i]
	if isBlockedJqFlag(a) {
		return i, false
	}
	if a == "--arg" || a == "--argjson" {
		return i + 2, i+2 < len(args)
	}
	if a == "--indent" {
		return i + 1, i+1 < len(args)
	}
	return i, true
}

func isBlockedJqFlag(a string) bool {
	for _, p := range []string{"-f", "-L", "--from-file", "--slurpfile", "--rawfile", "--argfile", "--library-path"} {
		if a == p || strings.HasPrefix(a, p+"=") {
			return true
		}
	}
	return !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "fL")
}

func isStdinPositionalBound(args []string, maxPos int, valFlags []string) bool {
	pos := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos += len(args) - i - 1
			break
		}
		if a == "-" {
			continue
		}
		if strings.HasPrefix(a, "-") {
			if slices.Contains(valFlags, a) {
				i++
			}
			continue
		}
		pos++
	}
	return pos <= maxPos
}

func isReadOnlyWcArgs(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return isStdinDashTail(args, i)
		}
		if a == "-" {
			continue
		}
		if !isAllowedWcFlag(a) {
			return false
		}
	}
	return true
}

func isAllowedWcFlag(a string) bool {
	if !strings.HasPrefix(a, "-") || len(a) == 1 {
		return false
	}
	if strings.HasPrefix(a, "--") {
		return slices.Contains([]string{"--bytes", "--chars", "--lines", "--max-line-length", "--words"}, a)
	}
	return strings.TrimLeft(a[1:], "cmlLw") == ""
}
