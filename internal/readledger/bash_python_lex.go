package readledger

import (
	"regexp"
	"strings"
)

var pyIdentRe = regexp.MustCompile(`^[A-Za-z0-9_.\-+]*$`)

func parsePythonOpenArgs(argBody string, needPath bool) (string, bool) {
	parts, ok := splitPythonTopLevelArgs(argBody)
	if !ok {
		return "", false
	}
	idx, path := 0, ""
	if needPath {
		if len(parts) == 0 || !isSingleSafePythonPathArg(parts[0], &path) {
			return "", false
		}
		idx = 1
	}
	if idx < len(parts) && !strings.Contains(parts[idx], "=") {
		if !isSingleReadOnlyModeArg(parts[idx]) {
			return "", false
		}
		idx++
	}
	for _, p := range parts[idx:] {
		if !isAllowedPythonOpenKwarg(p, true) {
			return "", false
		}
	}
	return path, true
}

func isSingleSafePythonPathArg(raw string, out *string) bool {
	p, rem, ok := parsePythonStringLit(raw)
	if !ok || strings.TrimSpace(rem) != "" || !isSafePythonReadPath(p) {
		return false
	}
	*out = p
	return true
}

func isSingleReadOnlyModeArg(raw string) bool {
	mode, rem, ok := parsePythonStringLit(raw)
	return ok && strings.TrimSpace(rem) == "" && isReadOnlyPythonMode(mode)
}

func parsePythonReadOnlyKwargs(argBody string, allowMode bool) bool {
	if strings.TrimSpace(argBody) == "" {
		return true
	}
	parts, ok := splitPythonTopLevelArgs(argBody)
	if !ok {
		return false
	}
	for _, p := range parts {
		if !isAllowedPythonOpenKwarg(p, allowMode) {
			return false
		}
	}
	return true
}

func isAllowedPythonOpenKwarg(part string, allowMode bool) bool {
	k, v, ok := strings.Cut(part, "=")
	if !ok {
		return false
	}
	key := strings.TrimSpace(k)
	val, rem, ok := parsePythonStringLit(strings.TrimSpace(v))
	if !ok || strings.TrimSpace(rem) != "" {
		return false
	}
	switch key {
	case "mode":
		return allowMode && isReadOnlyPythonMode(val)
	case "encoding", "errors":
		return val != "" && pyIdentRe.MatchString(val)
	case "newline":
		return val == "" || val == `\n` || val == `\r` || val == `\r\n` || val == "\n"
	default:
		return false
	}
}

func isReadOnlyPythonMode(mode string) bool {
	return mode == "r" || mode == "rb" || mode == "rt" || mode == "rU"
}

func isSafePythonReadPath(p string) bool {
	return p != "" && p != "-" && !strings.ContainsAny(p, "$*?[\x00\n\r\\")
}

func parsePythonStringLit(s string) (string, string, bool) {
	if len(s) < 2 || (s[0] != '\'' && s[0] != '"') {
		return "", "", false
	}
	q := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			if i+1 >= len(s) {
				return "", "", false
			}
			i++
			continue
		}
		if s[i] == q {
			return s[1:i], s[i+1:], true
		}
	}
	return "", "", false
}

func unwrapBalancedParenCall(s string) (string, bool) {
	body, tail, ok := splitBalancedParenPrefix(s)
	return body, ok && strings.TrimSpace(tail) == ""
}

func stepPythonScanQuote(s string, i int, q byte) (int, byte) {
	if s[i] == '\\' && i+1 < len(s) {
		return i + 1, q
	}
	if s[i] == q {
		return i, 0
	}
	return i, q
}

func splitBalancedParenPrefix(s string) (string, string, bool) {
	if !strings.HasPrefix(s, "(") {
		return "", "", false
	}
	depth, q := 0, byte(0)
	for i := 0; i < len(s); i++ {
		if q != 0 {
			i, q = stepPythonScanQuote(s, i, q)
			continue
		}
		switch s[i] {
		case '\'', '"':
			q = s[i]
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[1:i], s[i+1:], true
			}
		}
	}
	return "", "", false
}

func splitPythonTopLevelArgs(argBody string) ([]string, bool) {
	s := strings.TrimSpace(argBody)
	if s == "" {
		return nil, true
	}
	var out []string
	start, depth, q := 0, 0, byte(0)
	for i := 0; i < len(s); i++ {
		if q != 0 {
			i, q = stepPythonScanQuote(s, i, q)
			continue
		}
		var ok bool
		if out, start, depth, q, ok = stepPythonArgChar(s, i, start, depth, out); !ok {
			return nil, false
		}
	}
	if q != 0 || depth != 0 {
		return nil, false
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		out = append(out, tail)
	}
	return out, true
}

func stepPythonArgChar(s string, i, start, depth int, out []string) ([]string, int, int, byte, bool) {
	switch s[i] {
	case '\'', '"':
		return out, start, depth, s[i], true
	case '(', '[', '{':
		return out, start, depth + 1, 0, true
	case ')', ']', '}':
		if depth == 0 {
			return out, start, depth, 0, false
		}
		return out, start, depth - 1, 0, true
	case ',':
		if depth == 0 {
			part := strings.TrimSpace(s[start:i])
			if part == "" {
				return out, start, depth, 0, false
			}
			return append(out, part), i + 1, depth, 0, true
		}
	}
	return out, start, depth, 0, true
}

func findTopLevelComma(s string) int {
	depth, q := 0, byte(0)
	for i := 0; i < len(s); i++ {
		if q != 0 {
			i, q = stepPythonScanQuote(s, i, q)
			continue
		}
		switch s[i] {
		case '\'', '"':
			q = s[i]
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
