package readledger

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	pyImportPrefixRe = regexp.MustCompile(`^(?:import\s+(?:sys|pathlib)|from\s+pathlib\s+import\s+Path)\s*(?:;|\n)\s*`)
	pySliceBodyRe    = regexp.MustCompile(`^\s*(\d*)\s*:\s*(\d*)\s*$`)
)

func parseBashPythonRead(args []string) ([]BashFileRead, bool) {
	code, ok := extractPythonCodeArg(args)
	if !ok {
		return nil, false
	}
	stmt, ok := stripPythonAllowedImports(code)
	if !ok {
		return nil, false
	}
	expr, ok := unwrapPythonOutputSink(stmt)
	if !ok {
		return nil, false
	}
	expr = unwrapPythonJoinWrapper(expr)
	path, start, end, ok := parsePythonReadExpr(expr)
	if !ok {
		return nil, false
	}
	return []BashFileRead{{Tool: "python", Path: path, StartLine: start, EndLine: end}}, true
}

func extractPythonCodeArg(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-c":
			if i+1 < len(args) && strings.TrimSpace(args[i+1]) != "" {
				return args[i+1], true
			}
			return "", false
		case strings.HasPrefix(a, "-c") && len(a) > 2:
			return a[2:], true
		case a == "-W" || a == "-X":
			i++
		case a == "-u" || a == "-B" || a == "-S" || a == "-E" || a == "-I" || a == "-s" || a == "-O" || a == "-OO" || a == "-q":
		default:
			return "", false
		}
	}
	return "", false
}

func stripPythonAllowedImports(code string) (string, bool) {
	s := strings.TrimSpace(code)
	for {
		loc := pyImportPrefixRe.FindStringIndex(s)
		if loc == nil {
			break
		}
		s = strings.TrimSpace(s[loc[1]:])
	}
	s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	if s == "" || strings.ContainsAny(s, ";\n\r") {
		return "", false
	}
	return s, true
}

func unwrapPythonOutputSink(stmt string) (string, bool) {
	var body string
	var isPrint bool
	switch {
	case strings.HasPrefix(stmt, "print"):
		rest := strings.TrimSpace(stmt[len("print"):])
		var ok bool
		if body, ok = unwrapBalancedParenCall(rest); !ok {
			return "", false
		}
		isPrint = true
	case strings.HasPrefix(stmt, "sys.stdout.write"):
		rest := strings.TrimSpace(stmt[len("sys.stdout.write"):])
		var ok bool
		if body, ok = unwrapBalancedParenCall(rest); !ok {
			return "", false
		}
	default:
		return "", false
	}
	if isPrint {
		body = stripPythonPrintEndKwarg(body)
	}
	body = strings.TrimSpace(body)
	return body, body != ""
}

func stripPythonPrintEndKwarg(body string) string {
	idx := findTopLevelComma(body)
	if idx < 0 {
		return body
	}
	kw := strings.TrimSpace(body[idx+1:])
	if !strings.HasPrefix(kw, "end") {
		return body
	}
	rest := strings.TrimSpace(kw[3:])
	if !strings.HasPrefix(rest, "=") {
		return body
	}
	val, rem, ok := parsePythonStringLit(strings.TrimSpace(rest[1:]))
	if ok && strings.TrimSpace(rem) == "" && (val == "" || val == `\n` || val == "\n") {
		return strings.TrimSpace(body[:idx])
	}
	return body
}

func unwrapPythonJoinWrapper(expr string) string {
	sep, rest, ok := parsePythonStringLit(expr)
	if !ok || (sep != "" && sep != `\n` && sep != "\n") {
		return expr
	}
	rest = strings.TrimSpace(rest)
	if !strings.HasPrefix(rest, ".") {
		return expr
	}
	rest = strings.TrimSpace(rest[1:])
	if !strings.HasPrefix(rest, "join") {
		return expr
	}
	if inner, ok := unwrapBalancedParenCall(strings.TrimSpace(rest[4:])); ok {
		return strings.TrimSpace(inner)
	}
	return expr
}

func parsePythonReadExpr(expr string) (string, int, int, bool) {
	if strings.HasPrefix(expr, "open") {
		return parsePythonOpenCallExpr(strings.TrimSpace(expr[4:]))
	}
	if strings.HasPrefix(expr, "pathlib.Path") {
		return parsePythonPathCallExpr(strings.TrimSpace(expr[len("pathlib.Path"):]))
	}
	if strings.HasPrefix(expr, "Path") {
		return parsePythonPathCallExpr(strings.TrimSpace(expr[4:]))
	}
	return "", 0, 0, false
}

func parsePythonOpenCallExpr(rest string) (string, int, int, bool) {
	argBody, tail, ok := splitBalancedParenPrefix(rest)
	if !ok {
		return "", 0, 0, false
	}
	path, ok := parsePythonOpenArgs(argBody, true)
	if !ok {
		return "", 0, 0, false
	}
	start, end, ok := parsePythonReadSuffix(strings.TrimSpace(tail))
	return path, start, end, ok
}

func parsePythonPathCallExpr(rest string) (string, int, int, bool) {
	argBody, tail, ok := splitBalancedParenPrefix(rest)
	if !ok {
		return "", 0, 0, false
	}
	path, rem, ok := parsePythonStringLit(strings.TrimSpace(argBody))
	if !ok || strings.TrimSpace(rem) != "" || !isSafePythonReadPath(path) {
		return "", 0, 0, false
	}
	return parsePythonPathSuffix(path, strings.TrimSpace(tail))
}

func parsePythonPathSuffix(path, tail string) (string, int, int, bool) {
	if !strings.HasPrefix(tail, ".") {
		return "", 0, 0, false
	}
	tail = strings.TrimSpace(tail[1:])
	switch {
	case strings.HasPrefix(tail, "read_text"):
		return parsePythonPathReadText(path, strings.TrimSpace(tail[len("read_text"):]))
	case strings.HasPrefix(tail, "read_bytes"):
		argBody, rem, ok := splitBalancedParenPrefix(strings.TrimSpace(tail[len("read_bytes"):]))
		if !ok || strings.TrimSpace(argBody) != "" || strings.TrimSpace(rem) != "" {
			return "", 0, 0, false
		}
		return path, 1, 0, true
	case strings.HasPrefix(tail, "open"):
		argBody, rem, ok := splitBalancedParenPrefix(strings.TrimSpace(tail[4:]))
		if !ok {
			return "", 0, 0, false
		}
		if _, ok := parsePythonOpenArgs(argBody, false); !ok {
			return "", 0, 0, false
		}
		start, end, ok := parsePythonReadSuffix(strings.TrimSpace(rem))
		return path, start, end, ok
	default:
		return "", 0, 0, false
	}
}

func parsePythonPathReadText(path, rest string) (string, int, int, bool) {
	argBody, rem, ok := splitBalancedParenPrefix(rest)
	if !ok {
		return "", 0, 0, false
	}
	if !parsePythonReadOnlyKwargs(argBody, false) {
		return "", 0, 0, false
	}
	rem = strings.TrimSpace(rem)
	if rem == "" {
		return path, 1, 0, true
	}
	start, end, ok := parsePythonSplitlinesSuffix(rem)
	return path, start, end, ok
}

func parsePythonReadSuffix(tail string) (int, int, bool) {
	if !strings.HasPrefix(tail, ".") {
		return 0, 0, false
	}
	tail = strings.TrimSpace(tail[1:])
	switch {
	case strings.HasPrefix(tail, "readlines"):
		argBody, rem, ok := splitBalancedParenPrefix(strings.TrimSpace(tail[len("readlines"):]))
		if !ok || strings.TrimSpace(argBody) != "" {
			return 0, 0, false
		}
		return parsePythonExactSlice(strings.TrimSpace(rem))
	case strings.HasPrefix(tail, "read"):
		argBody, rem, ok := splitBalancedParenPrefix(strings.TrimSpace(tail[4:]))
		if !ok || strings.TrimSpace(argBody) != "" {
			return 0, 0, false
		}
		rem = strings.TrimSpace(rem)
		if rem == "" {
			return 1, 0, true
		}
		return parsePythonSplitlinesSuffix(rem)
	default:
		return 0, 0, false
	}
}

func parsePythonSplitlinesSuffix(rem string) (int, int, bool) {
	if !strings.HasPrefix(rem, ".") {
		return 0, 0, false
	}
	rem = strings.TrimSpace(rem[1:])
	if !strings.HasPrefix(rem, "splitlines") {
		return 0, 0, false
	}
	argBody, tail, ok := splitBalancedParenPrefix(strings.TrimSpace(rem[len("splitlines"):]))
	if !ok || strings.TrimSpace(argBody) != "" {
		return 0, 0, false
	}
	return parsePythonExactSlice(strings.TrimSpace(tail))
}

func parsePythonExactSlice(raw string) (int, int, bool) {
	if raw == "" {
		return 1, 0, true
	}
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return 0, 0, false
	}
	m := pySliceBodyRe.FindStringSubmatch(raw[1 : len(raw)-1])
	if len(m) != 3 {
		return 0, 0, false
	}
	start, end := 1, 0
	if m[1] != "" {
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 0 {
			return 0, 0, false
		}
		start = n + 1
	}
	if m[2] != "" {
		n, err := strconv.Atoi(m[2])
		if err != nil || n < start {
			return 0, 0, false
		}
		end = n
	}
	return start, end, true
}
