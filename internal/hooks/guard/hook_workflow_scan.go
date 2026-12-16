package guard

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func skipPythonTrivia(src string, i int) (int, bool) {
	return skipPythonTriviaBounded(src, i, len(src))
}

func skipPythonTriviaBounded(src string, i, limit int) (int, bool) {
	if i < limit && src[i] == '#' {
		for i < limit && src[i] != '\n' {
			i++
		}
		return i, true
	}
	qStart := min(skipStringPrefix(src, i), limit)
	if qStart < limit && (src[qStart] == '\'' || src[qStart] == '"') {
		isF := strings.ContainsAny(src[i:qStart], "fF")
		end, _ := scanPythonStringSpan(src, qStart, limit, isF)
		return end, true
	}
	return i, false
}

func scanPythonStringSpan(src string, qStart, limit int, isF bool) (int, bool) {
	q := src[qStart]
	if qStart+2 < limit && src[qStart+1] == q && src[qStart+2] == q {
		return scanTripleQuotedPythonString(src, qStart, limit, isF)
	}
	return scanSingleQuotedPythonString(src, qStart, limit, isF)
}

func stepPythonStringSpecial(src string, i, limit int, isF bool) (int, bool, bool) {
	if src[i] == '\\' {
		if isF && i+1 < limit && (src[i+1] == '{' || src[i+1] == '}') {
			return i + 1, true, false
		}
		return i + 2, true, false
	}
	if !isF || src[i] != '{' {
		return i, false, false
	}
	if i+1 < limit && src[i+1] == '{' {
		return i + 2, true, false
	}
	if closeBrace := findFStringExprEnd(src, i+1, limit); closeBrace >= 0 {
		return closeBrace + 1, true, false
	}
	return limit, true, true
}

func scanTripleQuotedPythonString(src string, qStart, limit int, isF bool) (int, bool) {
	delim := src[qStart : qStart+3]
	for i := qStart + 3; i+2 < limit; {
		if next, handled, fail := stepPythonStringSpecial(src, i, limit, isF); handled {
			if fail {
				return limit, false
			}
			i = next
			continue
		}
		if src[i:i+3] == delim {
			return i + 3, true
		}
		i++
	}
	return limit, false
}

func scanSingleQuotedPythonString(src string, qStart, limit int, isF bool) (int, bool) {
	q := src[qStart]
	for i := qStart + 1; i < limit; {
		if next, handled, fail := stepPythonStringSpecial(src, i, limit, isF); handled {
			if fail {
				return limit, false
			}
			i = next
			continue
		}
		if src[i] == q {
			return i + 1, true
		}
		i++
	}
	return limit, false
}

func findMatchingParenBounded(src string, openIdx, limit int) int {
	depth := 0
	for i := openIdx; i < limit; {
		if next, ok := skipPythonTriviaBounded(src, i, limit); ok {
			i = next
			continue
		}
		switch src[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

func skipStringPrefix(src string, i int) int {
	j := i
	for j < len(src) && j-i < 2 {
		switch src[j] {
		case 'r', 'R', 'f', 'F', 'u', 'U', 'b', 'B':
			j++
		default:
			return j
		}
	}
	return j
}

func unquotePythonLiteral(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && (s[0] == 'r' || s[0] == 'R' || s[0] == 'u' || s[0] == 'U') && (s[1] == '\'' || s[1] == '"') {
		s = s[1:]
	}
	if len(s) < 2 {
		return "", false
	}
	q := s[0]
	if (q != '"' && q != '\'') || s[len(s)-1] != q {
		return "", false
	}
	for i := 1; i < len(s)-1; i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == q {
			return "", false
		}
	}
	return s[1 : len(s)-1], true
}

func isPythonNone(raw string) bool { return strings.TrimSpace(raw) == "None" }
func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}
func isIdentChar(b byte) bool { return isIdentStart(b) || (b >= '0' && b <= '9') }
func scanPythonIdentEnd(src string, i int) int {
	for i < len(src) && isIdentChar(src[i]) {
		i++
	}
	return i
}

// SkipPythonWSAndComments advances past Python whitespace, comments, and line-continuation escapes.
func SkipPythonWSAndComments(src string, i int) int {
	for i < len(src) {
		switch src[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case '\\':
			if i+1 < len(src) && src[i+1] == '\n' {
				i += 2
				continue
			}
			if i+2 < len(src) && src[i+1] == '\r' && src[i+2] == '\n' {
				i += 3
				continue
			}
			return i
		default:
			return i
		}
	}
	return i
}

func trimPythonArgBounds(src string, start, end int) (int, int) {
	s := min(SkipPythonWSAndComments(src, start), end)
	last := s
	for i := s; i < end; {
		if next, ok := skipPythonTrivia(src, i); ok {
			if src[i] != '#' {
				last = min(next, end)
			}
			i = next
			continue
		}
		if src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n' {
			i++
			continue
		}
		i++
		last = i
	}
	return s, last
}

func resolveAllowedWorkflowRoot(home, dir, path string) (string, string, bool, string) {
	if strings.TrimSpace(dir) != "" {
		cleanDir, err := filepath.Abs(dir)
		if err != nil {
			return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses unreadable ScriptPath."
		}
		if rel, contained, deny := matchContainedWorkspaceScript(cleanDir, path); contained || deny != "" {
			return cleanDir, rel, false, deny
		}
	}
	if !filepath.IsAbs(path) {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath outside workspace directory."
	}
	if strings.TrimSpace(home) != "" {
		if wfDir, rel, matched, deny := matchInstalledWorkflowScript(home, path); matched || deny != "" {
			return wfDir, rel, true, deny
		}
	}
	return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath outside workspace or installed workflows directory."
}

func matchContainedWorkspaceScript(cleanDir, path string) (string, bool, string) {
	if hasDotDotSegment(path) {
		return "", true, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath with '..' segment."
	}
	absPath := path
	if !filepath.IsAbs(absPath) {
		absPath = filepath.Join(cleanDir, absPath)
	}
	rel, err := filepath.Rel(cleanDir, filepath.Clean(absPath))
	if err != nil || !isContainedRelPath(rel) {
		return "", false, ""
	}
	if hasSymlinkRelSegment(cleanDir, rel) {
		return "", true, "[MODEL_OVERRIDE] run_workflow refuses symlink ScriptPath; pass a regular workspace file."
	}
	return rel, true, ""
}

func matchInstalledWorkflowScript(home, path string) (string, string, bool, string) {
	if hasDotDotSegment(path) {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses ScriptPath with '..' segment."
	}
	cleanHome, err := filepath.Abs(home)
	if err != nil {
		return "", "", false, "[MODEL_OVERRIDE] run_workflow refuses unreadable ScriptPath."
	}
	wfRelFromHome := filepath.Join(".gemini", "config", "workflows")
	wfDir := filepath.Join(cleanHome, wfRelFromHome)
	rel, err := filepath.Rel(wfDir, filepath.Clean(path))
	if err != nil || !isContainedRelPath(rel) {
		return "", "", false, ""
	}
	if hasSymlinkRelSegment(cleanHome, wfRelFromHome) || !isRegularDirNoSymlink(wfDir) {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses symlink or invalid installed workflows directory."
	}
	if hasSymlinkRelSegment(wfDir, rel) {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses symlink ScriptPath; pass a regular .py workflow file."
	}
	if filepath.Ext(rel) != ".py" {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses non-.py ScriptPath in installed workflows directory."
	}
	fi, err := os.Lstat(filepath.Join(wfDir, rel))
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return "", "", true, "[MODEL_OVERRIDE] run_workflow refuses missing, non-regular, or > 1 MiB installed workflow ScriptPath."
	}
	return wfDir, rel, true, ""
}

func isContainedRelPath(rel string) bool {
	return rel != "" && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(rel)
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasSymlinkRelSegment(baseDir, rel string) bool {
	cur := baseDir
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func readContainedWorkflowScript(cleanDir, rel string, requireRegular bool) (string, string) {
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		if !requireRegular && errors.Is(err, os.ErrNotExist) {
			return "", ""
		}
		return "", "[MODEL_OVERRIDE] run_workflow refuses unreadable ScriptPath."
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		if !requireRegular && errors.Is(err, os.ErrNotExist) {
			return "", ""
		}
		return "", "[MODEL_OVERRIDE] run_workflow refuses symlink or unreadable ScriptPath."
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "[MODEL_OVERRIDE] run_workflow failed to stat ScriptPath."
	}
	if !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return "", "[MODEL_OVERRIDE] run_workflow refuses non-regular or > 1 MiB ScriptPath."
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return "", "[MODEL_OVERRIDE] run_workflow failed to read ScriptPath."
	}
	if len(data) > 1<<20 {
		return "", "[MODEL_OVERRIDE] run_workflow refuses non-regular or > 1 MiB ScriptPath."
	}
	return string(data), ""
}
