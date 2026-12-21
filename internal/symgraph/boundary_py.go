package symgraph

import (
	"path"
	"regexp"
	"strings"
)

var (
	goPrefixMountRe    = regexp.MustCompile(`\.(?:Handle|HandleFunc)\s*\(\s*"(?:([A-Z]+)\s+)?(/[^"\s]+/)"`)
	tsPrefixMountRe    = regexp.MustCompile(`\b(?:app|router|server|api)\s*\.\s*use\s*\(\s*['"` + "`" + `](/[^'"` + "`" + `\s]+)['"` + "`" + `]\s*,`)
	pyPrefixMountRe    = regexp.MustCompile(`(?s)\b(?:include_router|register_blueprint)\s*\([^)]*\b(?:url_)?prefix\s*=\s*['"](/[^'"\s]+)['"]`)
	pyMethodPathIfRe   = regexp.MustCompile(`\bmethod\s*==\s*['"]([A-Za-z]+)['"][^\n]*?\b(?:self\.)?path\s*(==\s*|\.startswith\(\s*)['"](/[^'"\s\n]*)['"]`)
	pyPathMethodIfRe   = regexp.MustCompile(`\b(?:self\.)?path\s*(==\s*|\.startswith\(\s*)['"](/[^'"\s\n]*)['"][^\n]*?\bmethod\s*==\s*['"]([A-Za-z]+)['"]`)
	pyRouteTupleKeyRe  = regexp.MustCompile(`\(\s*['"]([A-Za-z]+)['"]\s*,\s*['"](/[^'"\s\n]*)['"]\s*\)\s*[:,\)]`)
	pyDoHTTPMethodRe   = regexp.MustCompile(`^(\s*)def\s+do_(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s*\(`)
	pyPathEqualityInDo = regexp.MustCompile(`\b(?:self\.)?path\s*(==\s*|\.startswith\(\s*)['"](/[^'"\s\n]*)['"]`)
	pyTripleDoubleRe   = regexp.MustCompile(`(?s)[rRfFbBuU]{0,2}"""(.*?)"""`)
	pyTripleSingleRe   = regexp.MustCompile(`(?s)[rRfFbBuU]{0,2}'''(.*?)'''`)
)

// ExtractRoutePrefixMounts returns canonical method-qualified mounted route
// prefixes (e.g. "ANY:/api", "GET:/readonly", "ANY:/orgs/{param}") from
// comment-stripped Go, JS/TS, or Python source so route-drift checks respect
// sub-router mounts (including parameterized segments) and Go 1.22 method verbs
// without matching comments.
func ExtractRoutePrefixMounts(filePath, text string) []string {
	if IsExcludedASTPath(filePath) || isSecretEnvFile(filePath) {
		return nil
	}
	ext := strings.ToLower(path.Ext(filePath))
	switch ext {
	case ".go":
		return collectGoPrefixMounts(stripCStyleComments(text))
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return collectAnyPrefixMounts(stripCStyleComments(text), tsPrefixMountRe)
	case ".py":
		return collectAnyPrefixMounts(stripPyCommentsAndDocstrings(text), pyPrefixMountRe)
	default:
		return nil
	}
}

func collectGoPrefixMounts(clean string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range goPrefixMountRe.FindAllStringSubmatch(clean, -1) {
		method := strings.ToUpper(strings.TrimSpace(m[1]))
		if method == "" || !validHTTPMethods[method] {
			method = "ANY"
		}
		out = appendUniquePrefixMount(out, seen, method, m[2])
	}
	return out
}

func collectAnyPrefixMounts(clean string, re *regexp.Regexp) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(clean, -1) {
		out = appendUniquePrefixMount(out, seen, "ANY", m[1])
	}
	return out
}

func appendUniquePrefixMount(out []string, seen map[string]bool, method, rawPath string) []string {
	norm, ok := normalizeRoutePath(rawPath)
	if !ok || norm == "" || norm == "/" {
		return out
	}
	spec := method + ":" + norm
	if seen[spec] {
		return out
	}
	seen[spec] = true
	return append(out, spec)
}

// extractPyStdlibRouteRefs extracts HTTP route boundary_def rows from common
// Python stdlib dispatch patterns (if method == ... and path == ..., do_GET
// BaseHTTPRequestHandler methods, and (method, path) dispatch tables).
func extractPyStdlibRouteRefs(clean string) []SymRefRow {
	var out []SymRefRow
	doVerb := ""
	doIndent := -1
	for i, line := range SplitLines(clean) {
		ln := i + 1
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := pyIndentWidth(line)
		if doVerb != "" && indent <= doIndent {
			doVerb, doIndent = "", -1
		}
		if dm := pyDoHTTPMethodRe.FindStringSubmatch(line); dm != nil {
			doIndent, doVerb = indent, dm[2]
			continue
		}
		out = appendPyStdlibLineRoutes(out, line, doVerb, ln)
	}
	return out
}

func appendPyStdlibLineRoutes(out []SymRefRow, line, doVerb string, ln int) []SymRefRow {
	for _, m := range pyMethodPathIfRe.FindAllStringSubmatch(line, -1) {
		out = appendNormalizedRoute(out, "<module>", m[1], pyPrefixParamPath(m[2], m[3]), KindBoundaryDef, WeightBoundaryEdge, ln)
	}
	for _, m := range pyPathMethodIfRe.FindAllStringSubmatch(line, -1) {
		out = appendNormalizedRoute(out, "<module>", m[3], pyPrefixParamPath(m[1], m[2]), KindBoundaryDef, WeightBoundaryEdge, ln)
	}
	out = scanRegexRouteLine(out, line, ln, pyRouteTupleKeyRe, KindBoundaryDef, false)
	if doVerb == "" {
		return out
	}
	for _, m := range pyPathEqualityInDo.FindAllStringSubmatch(line, -1) {
		out = appendNormalizedRoute(out, "<module>", doVerb, pyPrefixParamPath(m[1], m[2]), KindBoundaryDef, WeightBoundaryEdge, ln)
	}
	return out
}

func pyPrefixParamPath(op, raw string) string {
	if strings.HasPrefix(op, ".startswith") && strings.HasSuffix(raw, "/") {
		return raw + "{param}"
	}
	return raw
}

func pyIndentWidth(line string) int {
	width := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width
		}
	}
	return width
}

// extractPyTripleQuotedSQLRefs extracts SQL table boundary_def and boundary_ref
// rows from Python multi-line triple-quoted string literals (e.g. SCHEMA_SQL).
func extractPyTripleQuotedSQLRefs(clean string) []SymRefRow {
	var out []SymRefRow
	for _, re := range []*regexp.Regexp{pyTripleDoubleRe, pyTripleSingleRe} {
		prevOff, curLine := 0, 1
		for _, loc := range re.FindAllStringSubmatchIndex(clean, -1) {
			if len(loc) < 4 || loc[2] < 0 {
				continue
			}
			curLine += strings.Count(clean[prevOff:loc[0]], "\n")
			prevOff = loc[0]
			lit := clean[loc[2]:loc[3]]
			if !looksLikeSQLStatement(lit) {
				continue
			}
			out = append(out, extractSQLStatementRefs(lit, "<module>", curLine)...)
		}
	}
	return out
}

// stripPyCommentsAndDocstrings removes Python # comments and standalone
// triple-quoted docstring/comment blocks (at paren/bracket depth 0) while
// preserving line numbers and retained multiline triple-quoted literals verbatim.
func stripPyCommentsAndDocstrings(text string) string {
	lines := SplitLines(text)
	out := make([]string, len(lines))
	stripTriple, keepTriple := "", ""
	parenDepth := 0
	for i, raw := range lines {
		if stripTriple != "" {
			if strings.Contains(raw, stripTriple) {
				stripTriple = ""
			}
			continue
		}
		if keepTriple != "" {
			if idx := strings.Index(raw, keepTriple); idx >= 0 {
				tail := stripPyComment(raw[idx+len(keepTriple):])
				out[i] = raw[:idx+len(keepTriple)] + tail
				parenDepth = max(0, parenDepth+pyBracketDelta(tail))
				keepTriple = ""
			} else {
				out[i] = raw
			}
			continue
		}
		skip, nextStrip := matchStandalonePyDocstring(strings.TrimSpace(raw), parenDepth)
		if skip {
			stripTriple = nextStrip
			continue
		}
		cleaned, nextKeep, delta := scanRetainedPyLine(raw)
		out[i] = cleaned
		keepTriple = nextKeep
		parenDepth = max(0, parenDepth+delta)
	}
	return strings.Join(out, "\n")
}

func matchStandalonePyDocstring(trim string, parenDepth int) (skip bool, openTriple string) {
	if trim == "" || strings.HasPrefix(trim, "#") {
		return true, ""
	}
	if parenDepth != 0 {
		return false, ""
	}
	delim, rest, ok := pyTripleDocstringDelim(trim)
	if !ok {
		return false, ""
	}
	if !strings.Contains(rest, delim) {
		return true, delim
	}
	return true, ""
}

func scanRetainedPyLine(raw string) (cleaned, openTriple string, delta int) {
	if delim, idx := findUnclosedPyTriple(raw); delim != "" {
		return raw, delim, pyBracketDelta(raw[:idx])
	}
	cleaned = stripPyComment(raw)
	return cleaned, "", pyBracketDelta(cleaned)
}

func findUnclosedPyTriple(line string) (string, int) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '#' {
			return "", -1
		}
		if c != '"' && c != '\'' {
			continue
		}
		if i+2 < len(line) && line[i+1] == c && line[i+2] == c {
			delim := line[i : i+3]
			if end := strings.Index(line[i+3:], delim); end >= 0 {
				i += 3 + end + 2
				continue
			}
			return delim, i
		}
		i = skipSingleQuotedPy(line, i, c)
	}
	return "", -1
}

func skipSingleQuotedPy(line string, start int, q byte) int {
	for i := start + 1; i < len(line); i++ {
		if line[i] == '\\' && i+1 < len(line) {
			i++
			continue
		}
		if line[i] == q {
			return i
		}
	}
	return len(line) - 1
}

func pyBracketDelta(line string) int {
	delta := 0
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '(', '[', '{':
			delta++
		case ')', ']', '}':
			delta--
		}
	}
	return delta
}
