package readledger

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func parseBashReadPipelineMulti(stages [][]string) ([]BashFileRead, bool) {
	first := stripLeadingEnvAssigns(stages[0])
	reads, ok := parseBashReadTokensMulti(first)
	if !ok || len(reads) == 0 {
		return nil, false
	}
	lineMapped := len(reads) == 1 && isSourceLineMapped(first)
	for _, stage := range stages[1:] {
		toks := stripLeadingEnvAssigns(stage)
		if len(toks) == 0 {
			return nil, false
		}
		if len(reads) == 1 {
			var stageOK bool
			reads[0], lineMapped, stageOK = applyReadOnlyPipeStage(reads[0], lineMapped, toks)
			if !stageOK {
				return nil, false
			}
			continue
		}
		next, _, stageOK := applyReadOnlyPipeStage(reads[0], false, toks)
		if !stageOK {
			return nil, false
		}
		propagatePipeFlags(reads, next)
	}
	return reads, true
}

func propagatePipeFlags(reads []BashFileRead, sample BashFileRead) {
	for i := range reads {
		reads[i].LossyPipe = reads[i].LossyPipe || sample.LossyPipe
		reads[i].MeasureOnly = reads[i].MeasureOnly || sample.MeasureOnly
	}
}

func stripLeadingEnvAssigns(toks []string) []string {
	for len(toks) > 0 && IsEnvAssignToken(toks[0]) {
		toks = toks[1:]
	}
	return toks
}

func isSourceLineMapped(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	base := filepath.Base(toks[0])
	if isPythonToolName(base) {
		return false
	}
	if base == "cat" {
		for _, a := range toks[1:] {
			if a == "--" {
				break
			}
			if strings.HasPrefix(a, "-") && isCatSqueezeFlag(a) {
				return false
			}
		}
	}
	return true
}

func applyReadOnlyPipeStage(cur BashFileRead, lineMapped bool, toks []string) (BashFileRead, bool, bool) {
	tool := filepath.Base(toks[0])
	args := toks[1:]
	switch tool {
	case "nl":
		return cur, lineMapped, isStdinOnlyNL(args)
	case "cat":
		return applyStdinCatStage(cur, lineMapped, args)
	case "sed":
		return applyStdinSedStage(cur, lineMapped, args)
	case "head":
		return applyStdinHeadStage(cur, lineMapped, args)
	case "tail":
		return applyStdinTailStage(cur, lineMapped, args)
	case "wc", "grep", "rg", "cut", "jq", "awk", "sort", "uniq", "tr", "column", "expand", "fold", "rev":
		return applyLossyPipeFilterStage(cur, tool, args)
	default:
		return BashFileRead{}, false, false
	}
}

func isStdinOnlyNL(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return i == len(args)-1 || (i+1 == len(args)-1 && args[i+1] == "-")
		}
		if a == "-" {
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return false
		}
		if strings.Contains("|-b|-n|-s|-w|-v|-i|-l|", "|"+a+"|") && i+1 < len(args) {
			i++
		}
	}
	return true
}

func isStdinDashTail(args []string, dashDashIdx int) bool {
	return dashDashIdx == len(args)-1 || (dashDashIdx+1 == len(args)-1 && args[dashDashIdx+1] == "-")
}

func isCatSqueezeFlag(a string) bool {
	return a == "--squeeze-blank" || (!strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 's'))
}

func applyStdinCatStage(cur BashFileRead, lineMapped bool, args []string) (BashFileRead, bool, bool) {
	for i, a := range args {
		if a == "--" {
			if isStdinDashTail(args, i) {
				return cur, lineMapped, true
			}
			return BashFileRead{}, false, false
		}
		if a == "-" {
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return BashFileRead{}, false, false
		}
		if isCatSqueezeFlag(a) {
			lineMapped = false
		}
	}
	return cur, lineMapped, true
}

func applyStdinHeadStage(cur BashFileRead, lineMapped bool, args []string) (BashFileRead, bool, bool) {
	rawCount, ok := parseStdinLineCount(args, false)
	if !ok {
		return BashFileRead{}, false, false
	}
	n, ok := parseStrictPosInt(strings.TrimPrefix(rawCount, "+"))
	if strings.HasPrefix(rawCount, "-") || !ok {
		return BashFileRead{}, false, false
	}
	if !lineMapped || cur.TailLines > 0 {
		cur.LossyPipe = true
		return cur, false, true
	}
	next, mapped := refineStreamRange(cur, 1, n)
	return next, mapped, true
}

func applyStdinTailStage(cur BashFileRead, lineMapped bool, args []string) (BashFileRead, bool, bool) {
	rawCount, ok := parseStdinLineCount(args, true)
	if !ok {
		return BashFileRead{}, false, false
	}
	if strings.HasPrefix(rawCount, "+") {
		n, ok := parseStrictPosInt(rawCount[1:])
		if !ok {
			return BashFileRead{}, false, false
		}
		if !lineMapped || cur.TailLines > 0 {
			cur.LossyPipe = true
			return cur, false, true
		}
		next, mapped := refineStreamRange(cur, n, 0)
		return next, mapped, true
	}
	n, ok := parseStrictPosInt(strings.TrimPrefix(rawCount, "-"))
	if !ok {
		return BashFileRead{}, false, false
	}
	if !lineMapped {
		cur.LossyPipe = true
		return cur, false, true
	}
	next, mapped := refineStreamTail(cur, n)
	return next, mapped, true
}

func parseStdinLineCount(args []string, isTail bool) (string, bool) {
	rawCount := "10"
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return rawCount, i == len(args)-1 || (i+1 == len(args)-1 && args[i+1] == "-")
		}
		if a == "-" {
			continue
		}
		if !strings.HasPrefix(a, "-") || len(a) <= 1 {
			return "", false
		}
		var ok bool
		if i, rawCount, ok = stepHeadOrTailCountFlag(args, i, rawCount, isTail); !ok {
			return "", false
		}
	}
	return rawCount, true
}

func refineStreamRange(cur BashFileRead, s, e int) (BashFileRead, bool) {
	base := max(1, cur.StartLine)
	nextStart := base + s - 1
	nextEnd := cur.EndLine
	if e > 0 {
		candEnd := base + e - 1
		if nextEnd == 0 || candEnd < nextEnd {
			nextEnd = candEnd
		}
	}
	if nextEnd > 0 && nextStart > nextEnd {
		cur.LossyPipe = true
		return cur, false
	}
	cur.StartLine, cur.EndLine, cur.TailLines = nextStart, nextEnd, 0
	return cur, true
}

func refineStreamTail(cur BashFileRead, n int) (BashFileRead, bool) {
	if cur.TailLines > 0 {
		keep := min(cur.TailLines, n)
		cur.StartLine, cur.EndLine, cur.TailLines = -keep, 0, keep
		return cur, true
	}
	if cur.EndLine > 0 || cur.StartLine > 1 {
		cur.LossyPipe = true
		return cur, false
	}
	cur.StartLine, cur.EndLine, cur.TailLines = -n, 0, n
	return cur, true
}

func isReadOnlyUniqArgs(args []string) bool {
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
		if !strings.HasPrefix(a, "-") {
			pos++
			continue
		}
		if slices.Contains([]string{"-f", "-s", "-w", "--skip-fields", "--skip-chars", "--check-chars"}, a) && i+1 < len(args) {
			i++
		}
	}
	return pos == 0
}

func isPythonToolName(tool string) bool {
	if tool == "python" || tool == "python3" {
		return true
	}
	if !strings.HasPrefix(tool, "python3.") || len(tool) <= len("python3.") {
		return false
	}
	_, err := strconv.Atoi(tool[len("python3."):])
	return err == nil
}

func parseBashMatchAllGrepRead(tool string, args []string) ([]BashFileRead, bool) {
	fixed, maxCount := tool == "fgrep", 0
	var patterns, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			var ok bool
			if i, fixed, maxCount, patterns, ok = stepGrepReadFlag(tool, args, i, fixed, maxCount, patterns); !ok {
				return nil, false
			}
			continue
		}
		pos = append(pos, a)
	}
	if len(patterns) == 0 && len(pos) > 0 {
		patterns, pos = []string{pos[0]}, pos[1:]
	}
	if !hasMatchAllGrepPattern(patterns, fixed) {
		return nil, false
	}
	normTool := "grep"
	if tool == "rg" {
		normTool = "rg"
	}
	return buildUniformBashReads(normTool, pos, 1, maxCount)
}

func stepGrepReadFlag(tool string, args []string, i int, fixed bool, maxCount int, patterns []string) (int, bool, int, []string, bool) {
	a := args[i]
	switch {
	case a == "-e" || a == "--regexp":
		if i+1 >= len(args) {
			return i, fixed, maxCount, patterns, false
		}
		return i + 1, fixed, maxCount, append(patterns, args[i+1]), true
	case strings.HasPrefix(a, "--regexp="):
		return i, fixed, maxCount, append(patterns, strings.TrimPrefix(a, "--regexp=")), true
	case a == "-m" || a == "--max-count":
		if i+1 >= len(args) {
			return i, fixed, maxCount, patterns, false
		}
		n, err := strconv.Atoi(args[i+1])
		return i + 1, fixed, n, patterns, err == nil && n > 0
	case strings.HasPrefix(a, "--max-count="):
		n, err := strconv.Atoi(strings.TrimPrefix(a, "--max-count="))
		return i, fixed, n, patterns, err == nil && n > 0
	case a == "--fixed-strings":
		return i, true, maxCount, patterns, true
	case strings.HasPrefix(a, "--"):
		ok := slices.Contains([]string{
			"--line-number", "--with-filename", "--no-filename", "--extended-regexp",
			"--basic-regexp", "--perl-regexp", "--ignore-case", "--no-messages",
			"--text", "--color", "--no-heading", "--no-line-number",
		}, a) || strings.HasPrefix(a, "--color=")
		return i, fixed, maxCount, patterns, ok
	default:
		return stepGrepShortCluster(tool, args, i, fixed, maxCount, patterns)
	}
}

func stepGrepShortCluster(tool string, args []string, i int, fixed bool, maxCount int, patterns []string) (int, bool, int, []string, bool) {
	cl := args[i][1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'n', 'H', 'P', 'i', 's', 'a', 'I', 'N':
		case 'E', 'h', 'G':
			if tool == "rg" {
				return i, fixed, maxCount, patterns, false
			}
		case 'F':
			fixed = true
		case 'e':
			nextIdx, pat, ok := consumeShortClusterArg(args, i, cl[j+1:])
			return nextIdx, fixed, maxCount, append(patterns, pat), ok
		case 'm':
			nextIdx, raw, ok := consumeShortClusterArg(args, i, cl[j+1:])
			if !ok {
				return i, fixed, maxCount, patterns, false
			}
			n, err := strconv.Atoi(raw)
			return nextIdx, fixed, n, patterns, err == nil && n > 0
		default:
			return i, fixed, maxCount, patterns, false
		}
	}
	return i, fixed, maxCount, patterns, true
}

func consumeShortClusterArg(args []string, i int, tail string) (int, string, bool) {
	if tail != "" {
		return i, tail, true
	}
	if i+1 >= len(args) {
		return i, "", false
	}
	return i + 1, args[i+1], true
}

func hasMatchAllGrepPattern(patterns []string, fixed bool) bool {
	for _, p := range patterns {
		if p == "" {
			return true
		}
		if !fixed && (p == "^" || p == "$" || p == ".*" || p == "^.*$") {
			return true
		}
	}
	return false
}
