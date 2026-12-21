package symgraph

import (
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"
)

var (
	openAPIHTTPMethods = map[string]bool{
		"get": true, "post": true, "put": true, "patch": true,
		"delete": true, "options": true, "head": true,
	}
	mdRouteTickRe  = regexp.MustCompile("`(GET|POST|PUT|PATCH|DELETE|OPTIONS|HEAD)\\s+(/[^`\\s]+)`")
	mdRouteTableRe = regexp.MustCompile(`\|\s*` + "`?" + `(GET|POST|PUT|PATCH|DELETE|OPTIONS|HEAD)` + "`?" + `\s*\|\s*` + "`?" + `(/[^|\s` + "`" + `]+)` + "`?" + `\s*\|`)
	mdRouteBareRe  = regexp.MustCompile(`(?:^|[\s(\[*])(GET|POST|PUT|PATCH|DELETE|OPTIONS)\s+(/[A-Za-z0-9_./:{}$<>-]+)`)
	mdEnvTickRe    = regexp.MustCompile("`([A-Z][A-Z0-9]*_[A-Z0-9_]+)`")
)

func extractOpenAPIRouteRefs(filePath, text string) []SymRefRow {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".json":
		return extractOpenAPIJSONRoutes(text)
	case ".yaml", ".yml":
		return extractOpenAPIYAMLRoutes(text)
	}
	return nil
}

func extractOpenAPIJSONRoutes(text string) []SymRefRow {
	if !strings.Contains(text, `"openapi"`) && !strings.Contains(text, `"swagger"`) {
		return nil
	}
	var doc struct {
		OpenAPI string                                `json:"openapi"`
		Swagger string                                `json:"swagger"`
		Paths   map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return nil
	}
	if (strings.TrimSpace(doc.OpenAPI) == "" && strings.TrimSpace(doc.Swagger) == "") || len(doc.Paths) == 0 {
		return nil
	}
	lineByPath := indexOpenAPIJSONPathLines(text, doc.Paths)
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var out []SymRefRow
	for _, rawPath := range paths {
		methods := sortedOpenAPIMethods(doc.Paths[rawPath])
		ln := lineByPath[rawPath]
		if ln <= 0 {
			ln = 1
		}
		for _, m := range methods {
			if norm, ok := NormalizeRouteSpec(m, rawPath); ok {
				out = append(out, newBoundaryRef("<openapi>", "route", norm, KindDocRef, WeightBoundaryDocEdge, ln))
			}
		}
	}
	return out
}

func sortedOpenAPIMethods(ops map[string]json.RawMessage) []string {
	var out []string
	for k := range ops {
		if openAPIHTTPMethods[strings.ToLower(k)] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func indexOpenAPIJSONPathLines(text string, paths map[string]map[string]json.RawMessage) map[string]int {
	out := make(map[string]int, len(paths))
	for i, line := range SplitLines(text) {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, `"`) {
			continue
		}
		end := strings.IndexByte(trimmed[1:], '"')
		if end <= 0 {
			continue
		}
		key := trimmed[1 : 1+end]
		if _, wanted := paths[key]; wanted && out[key] == 0 {
			out[key] = i + 1
		}
	}
	return out
}

type openAPIYAMLState struct {
	inPaths      bool
	pathsIndent  int
	curPath      string
	pathIndent   int
	methodIndent int
	inBlock      bool
	blockIndent  int
}

func extractOpenAPIYAMLRoutes(text string) []SymRefRow {
	lines := SplitLines(text)
	if !hasOpenAPIYAMLHeader(lines) {
		return nil
	}
	var out []SymRefRow
	st := openAPIYAMLState{pathsIndent: -1, pathIndent: -1, methodIndent: -1}
	for i, raw := range lines {
		if ref, ok := st.step(raw, i+1); ok {
			out = append(out, ref)
		}
	}
	return out
}

func (st *openAPIYAMLState) consumeBlockScalar(raw string) bool {
	if !st.inBlock {
		return false
	}
	if strings.TrimSpace(raw) == "" || leadingIndentCols(raw) > st.blockIndent {
		return true
	}
	st.inBlock = false
	return false
}

func (st *openAPIYAMLState) step(raw string, lineNum int) (SymRefRow, bool) {
	if st.consumeBlockScalar(raw) {
		return SymRefRow{}, false
	}
	key, val, indent, ok := parseYAMLKeyLine(raw)
	if !ok {
		if hasYAMLListBlockScalar(raw) {
			st.inBlock, st.blockIndent = true, leadingIndentCols(raw)
		}
		return SymRefRow{}, false
	}
	if isYAMLBlockScalarValue(val) {
		st.inBlock, st.blockIndent = true, indent
	}
	if !st.inPaths {
		if indent == 0 && key == "paths" {
			st.inPaths, st.pathsIndent = true, indent
		}
		return SymRefRow{}, false
	}
	if indent <= st.pathsIndent {
		st.inPaths, st.pathsIndent, st.curPath, st.pathIndent, st.methodIndent = false, -1, "", -1, -1
		return SymRefRow{}, false
	}
	return st.stepPathItem(key, indent, lineNum)
}

func (st *openAPIYAMLState) stepPathItem(key string, indent, lineNum int) (SymRefRow, bool) {
	if st.pathIndent < 0 || indent <= st.pathIndent {
		st.enterPath(key, indent)
		return SymRefRow{}, false
	}
	if st.curPath == "" {
		return SymRefRow{}, false
	}
	if st.methodIndent < 0 {
		st.methodIndent = indent
	}
	if indent != st.methodIndent || !openAPIHTTPMethods[strings.ToLower(key)] {
		return SymRefRow{}, false
	}
	norm, ok := NormalizeRouteSpec(key, st.curPath)
	if !ok {
		return SymRefRow{}, false
	}
	return newBoundaryRef("<openapi>", "route", norm, KindDocRef, WeightBoundaryDocEdge, lineNum), true
}

func (st *openAPIYAMLState) enterPath(key string, indent int) {
	st.methodIndent = -1
	st.pathIndent = indent
	if strings.HasPrefix(key, "/") {
		st.curPath = key
		return
	}
	st.curPath = ""
}

func hasOpenAPIYAMLHeader(lines []string) bool {
	for _, raw := range lines {
		key, _, indent, ok := parseYAMLKeyLine(raw)
		if ok && indent == 0 && (key == "openapi" || key == "swagger") {
			return true
		}
	}
	return false
}

func parseYAMLKeyLine(raw string) (string, string, int, bool) {
	trim := strings.TrimSpace(raw)
	if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "-") {
		return "", "", 0, false
	}
	colon := findYAMLMappingColon(trim)
	if colon <= 0 {
		return "", "", 0, false
	}
	key := strings.Trim(strings.TrimSpace(trim[:colon]), `"'`)
	if key == "" {
		return "", "", 0, false
	}
	val := strings.TrimSpace(trim[colon+1:])
	return key, val, leadingIndentCols(raw), true
}

func findYAMLMappingColon(s string) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' || c == '"' {
			i = skipQuotedSpan(s, i, c == '"')
			continue
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return -1
		}
		if c == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return i
		}
	}
	return -1
}

func skipQuotedSpan(s string, start int, esc bool) int {
	quote := s[start]
	for i := start + 1; i < len(s); i++ {
		if esc && s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == quote {
			return i
		}
	}
	return len(s) - 1
}

func isYAMLBlockScalarValue(val string) bool {
	if idx := strings.Index(val, " #"); idx >= 0 {
		val = val[:idx]
	}
	if idx := strings.Index(val, "\t#"); idx >= 0 {
		val = val[:idx]
	}
	val = strings.TrimSpace(val)
	if len(val) == 0 || len(val) > 3 || (val[0] != '|' && val[0] != '>') {
		return false
	}
	for i := 1; i < len(val); i++ {
		c := val[i]
		if c != '+' && c != '-' && (c < '1' || c > '9') {
			return false
		}
	}
	return true
}

func hasYAMLListBlockScalar(raw string) bool {
	trim := strings.TrimSpace(raw)
	if !strings.HasPrefix(trim, "-") {
		return false
	}
	rest := strings.TrimSpace(trim[1:])
	if isYAMLBlockScalarValue(rest) {
		return true
	}
	if colon := findYAMLMappingColon(rest); colon > 0 {
		return isYAMLBlockScalarValue(rest[colon+1:])
	}
	return false
}

func extractMarkdownBoundaryDocRefs(text string) []SymRefRow {
	var out []SymRefRow
	var f MDFence
	for i, line := range SplitLines(text) {
		if f.Step(line) || f.len > 0 {
			continue
		}
		ln := i + 1
		out = append(out, scanMarkdownRouteLine(line, ln)...)
		out = append(out, scanMarkdownEnvLine(line, ln)...)
	}
	return out
}

func extractMarkdownRouteDocRefs(text string) []SymRefRow {
	var out []SymRefRow
	var f MDFence
	for i, line := range SplitLines(text) {
		if f.Step(line) || f.len > 0 {
			continue
		}
		out = append(out, scanMarkdownRouteLine(line, i+1)...)
	}
	return out
}

func scanMarkdownRouteLine(line string, lineNum int) []SymRefRow {
	var out []SymRefRow
	for _, re := range []*regexp.Regexp{mdRouteTickRe, mdRouteTableRe} {
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			out = appendNormalizedRoute(out, "<doc>", m[1], m[2], KindDocRef, WeightBoundaryDocEdge, lineNum)
		}
	}
	if !strings.Contains(line, "://") {
		for _, m := range mdRouteBareRe.FindAllStringSubmatch(line, -1) {
			rawPath := strings.TrimRight(m[2], ".:,;")
			out = appendNormalizedRoute(out, "<doc>", m[1], rawPath, KindDocRef, WeightBoundaryDocEdge, lineNum)
		}
	}
	return out
}

func scanMarkdownEnvLine(line string, lineNum int) []SymRefRow {
	if !strings.Contains(line, "`") {
		return nil
	}
	var out []SymRefRow
	for _, m := range mdEnvTickRe.FindAllStringSubmatch(line, -1) {
		if isValidBoundaryEnvKey(m[1]) {
			out = append(out, newBoundaryRef("<doc>", "env", m[1], KindDocRef, WeightBoundaryDocEdge, lineNum))
		}
	}
	return out
}
