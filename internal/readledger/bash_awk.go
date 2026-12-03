package readledger

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	awkSystemCallRe        = regexp.MustCompile(`(?i)\bsystem\s*\(`)
	awkDirectiveRe         = regexp.MustCompile(`(?i)@\s*(?:load|include)\b`)
	awkNRRangeCommaRe      = regexp.MustCompile(`^\s*(F?NR)\s*==\s*(\d+)\s*,\s*(F?NR)\s*==\s*(\d+)\s*$`)
	awkNREqRe              = regexp.MustCompile(`^\s*(F?NR)\s*==\s*(\d+)\s*$`)
	awkNRCmpRe             = regexp.MustCompile(`^\s*(?:(F?NR)\s*(>=|>|<=|<)\s*(\d+)|(\d+)\s*(>=|>|<=|<)\s*(F?NR))\s*$`)
	awkVerbatimPrintBodyRe = regexp.MustCompile(`^print(?:\s+\$0|\s+F?NR(?:\s*,\s*|\s+|\s*"[^"]*"\s*|\s*,\s*"[^"]*"\s*,\s*)\$0)?$`)
)

func isUnsafeAwkArg(a string) bool {
	low := strings.ToLower(a)
	return strings.ContainsAny(a, ">|") || awkSystemCallRe.MatchString(a) ||
		awkDirectiveRe.MatchString(a) || strings.Contains(low, "getline")
}

func isReadOnlyAwkArgs(args []string) bool {
	hasProg := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if isUnsafeAwkArg(a) {
			return false
		}
		if a == "--" {
			return len(args)-i-1 == 1 && !hasProg && args[i+1] != "-" && !isUnsafeAwkArg(args[i+1])
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			nextIdx, ok := stepSafeAwkFlag(args, i, true)
			if !ok {
				return false
			}
			i = nextIdx
			continue
		}
		if hasProg || a == "-" {
			return false
		}
		hasProg = true
	}
	return hasProg
}

func stepSafeAwkFlag(args []string, i int, allowAssign bool) (int, bool) {
	a := args[i]
	if a == "-F" || a == "--field-separator" {
		return i + 1, i+1 < len(args)
	}
	if strings.HasPrefix(a, "-F") || strings.HasPrefix(a, "--field-separator=") {
		return i, true
	}
	if !allowAssign {
		return i, false
	}
	if a == "-v" || a == "--assign" {
		return i + 1, i+1 < len(args)
	}
	if strings.HasPrefix(a, "-v") || strings.HasPrefix(a, "--assign=") {
		return i, true
	}
	return i, false
}

func parseBashAwkRead(args []string) ([]BashFileRead, bool) {
	prog, files, ok := splitAwkProgAndFiles(args)
	if !ok || prog == "" || len(files) == 0 || !isSafeAwkReadProgram(prog) {
		return nil, false
	}
	start, end, ok := parseAwkLineRange(prog, len(files) > 1)
	if !ok {
		return nil, false
	}
	return buildUniformBashReads("awk", files, start, end)
}

func splitAwkProgAndFiles(args []string) (string, []string, bool) {
	var prog string
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			prog, files = splitAwkDoubleDash(prog, files, args[i+1:])
			return prog, files, !hasAwkAssignOperand(files)
		}
		if prog == "" && strings.HasPrefix(a, "-") && len(a) > 1 {
			nextIdx, ok := stepSafeAwkFlag(args, i, false)
			if !ok {
				return "", nil, false
			}
			i = nextIdx
			continue
		}
		if prog == "" {
			prog = a
		} else {
			if IsEnvAssignToken(a) {
				return "", nil, false
			}
			files = append(files, a)
		}
	}
	return prog, files, true
}

func hasAwkAssignOperand(files []string) bool {
	for _, f := range files {
		if IsEnvAssignToken(f) {
			return true
		}
	}
	return false
}

func splitAwkDoubleDash(prog string, files, rest []string) (string, []string) {
	if prog == "" && len(rest) > 0 {
		prog, rest = rest[0], rest[1:]
	}
	return prog, append(files, rest...)
}

func isSafeAwkReadProgram(prog string) bool {
	low := strings.ToLower(prog)
	if strings.Contains(prog, "|") || strings.Contains(prog, ">>") ||
		awkSystemCallRe.MatchString(prog) || awkDirectiveRe.MatchString(prog) ||
		strings.Contains(low, "getline") ||
		strings.Contains(low, "close(") || strings.Contains(low, "fflush(") {
		return false
	}
	brace := strings.IndexByte(prog, '{')
	for i := 0; i < len(prog); i++ {
		if prog[i] != '>' || (i+1 < len(prog) && prog[i+1] == '=') {
			continue
		}
		if brace >= 0 && i >= brace {
			return false
		}
	}
	return true
}

func isVerbatimAwkPrintBody(body string) bool {
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return false
	}
	inner := strings.TrimSpace(body[1 : len(body)-1])
	inner = strings.TrimSpace(strings.TrimSuffix(inner, ";"))
	if inner == "" || strings.ContainsAny(inner, "{};") {
		return false
	}
	return awkVerbatimPrintBodyRe.MatchString(inner)
}

func parseAwkLineRange(prog string, requireFNR bool) (int, int, bool) {
	cond, body := strings.TrimSpace(prog), ""
	if brace := strings.IndexByte(cond, '{'); brace >= 0 {
		body = strings.TrimSpace(cond[brace:])
		cond = strings.TrimSpace(cond[:brace])
		if !isVerbatimAwkPrintBody(body) {
			return 0, 0, false
		}
	}
	if cond == "" {
		return 1, 0, body != ""
	}
	for strings.HasPrefix(cond, "(") && strings.HasSuffix(cond, ")") {
		cond = strings.TrimSpace(cond[1 : len(cond)-1])
	}
	if cond == "1" {
		return 1, 0, true
	}
	if s, e, ok := parseAwkSimpleNRRange(cond, requireFNR); ok {
		return s, e, true
	}
	return parseAwkNRCompound(cond, requireFNR)
}

func parseAwkSimpleNRRange(cond string, requireFNR bool) (int, int, bool) {
	if m := awkNRRangeCommaRe.FindStringSubmatch(cond); len(m) == 5 {
		if requireFNR && (m[1] != "FNR" || m[3] != "FNR") {
			return 0, 0, false
		}
		s, err1 := strconv.Atoi(m[2])
		e, err2 := strconv.Atoi(m[4])
		return s, e, err1 == nil && err2 == nil && s >= 1 && e >= s
	}
	if m := awkNREqRe.FindStringSubmatch(cond); len(m) == 3 {
		if requireFNR && m[1] != "FNR" {
			return 0, 0, false
		}
		n, err := strconv.Atoi(m[2])
		return n, n, err == nil && n >= 1
	}
	return 0, 0, false
}

func parseAwkNRCompound(cond string, requireFNR bool) (int, int, bool) {
	clauses := strings.Split(cond, "&&")
	if len(clauses) == 0 || len(clauses) > 2 {
		return 0, 0, false
	}
	lower, upper, hasBound := 1, 0, false
	for _, cl := range clauses {
		isLower, val, ok := parseAwkNRBound(cl, requireFNR)
		if !ok {
			return 0, 0, false
		}
		hasBound = true
		if isLower {
			lower = max(lower, val)
		} else if upper == 0 || val < upper {
			upper = val
		}
	}
	return lower, upper, hasBound && lower >= 1 && (upper == 0 || upper >= lower)
}

func parseAwkNRBound(clause string, requireFNR bool) (bool, int, bool) {
	m := awkNRCmpRe.FindStringSubmatch(strings.TrimSpace(clause))
	if len(m) != 7 {
		return false, 0, false
	}
	if requireFNR && m[1] != "FNR" && m[6] != "FNR" {
		return false, 0, false
	}
	op, n, ok := decodeAwkNRCmpMatch(m)
	if !ok {
		return false, 0, false
	}
	switch op {
	case ">=":
		return true, max(1, n), n >= 0
	case ">":
		return true, max(1, n+1), n >= 0
	case "<=":
		return false, n, n >= 1
	case "<":
		return false, n - 1, n >= 2
	}
	return false, 0, false
}

func decodeAwkNRCmpMatch(m []string) (string, int, bool) {
	if m[1] != "" {
		n, err := strconv.Atoi(m[3])
		return m[2], n, err == nil
	}
	n, err := strconv.Atoi(m[4])
	if err != nil {
		return "", 0, false
	}
	switch m[5] {
	case "<=":
		return ">=", n, true
	case "<":
		return ">", n, true
	case ">=":
		return "<=", n, true
	case ">":
		return "<", n, true
	}
	return "", 0, false
}
