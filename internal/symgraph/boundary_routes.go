package symgraph

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	// KindBoundaryDef marks a contract provider (route handler, SQL CREATE TABLE, .env.example key).
	KindBoundaryDef = "boundary_def"
	// KindBoundaryRef marks a contract consumer (HTTP client, env lookup, SQL table read/write).
	KindBoundaryRef = "boundary_ref"
	// KindDocRef marks a documentation reference (OpenAPI/Markdown route, env key, symbol).
	KindDocRef = "doc_ref"

	// WeightBoundaryEdge is the 1-hop contract neighbor weight for boundary_def <-> boundary_ref.
	WeightBoundaryEdge = 0.90
	// WeightBoundaryDocEdge is the 1-hop contract neighbor weight for boundary_def <-> doc_ref.
	WeightBoundaryDocEdge = 0.85
)

var (
	validHTTPMethods  = searchWordSet("GET POST PUT PATCH DELETE OPTIONS HEAD ANY")
	goHTTPMethodConst = map[string]string{
		"MethodGet": "GET", "MethodPost": "POST", "MethodPut": "PUT",
		"MethodPatch": "PATCH", "MethodDelete": "DELETE", "MethodOptions": "OPTIONS", "MethodHead": "HEAD",
	}
	nonHTTPRouteReceivers = searchWordSet(
		"fmt log slog os strings path filepath regexp sql db tx cache store kv redis " +
			"t b ctx cfg config env flag flags header headers query params values map m",
	)
	tsFetchStartRe     = regexp.MustCompile(`\bfetch\s*\(\s*((?:'[^'\n]*'|"[^"\n]*"|` + "`[^`\\n]*`" + `)(?:\s*\+\s*[^,)\n]+)?)`)
	tsFetchMethodRe    = regexp.MustCompile(`\bmethod\s*:\s*['"]([A-Za-z]+)['"]`)
	tsClientCallRe     = regexp.MustCompile(`\b(?:axios|(?:this\.)?http(?:Client)?)\.(get|post|put|patch|delete|options|head)(?:\s*<[^>\n]{1,60}>)?\s*\(\s*((?:'[^'\n]*'|"[^"\n]*"|` + "`[^`\\n]*`" + `)(?:\s*\+\s*[^,)\n]+)?)`)
	tsServerRouteRe    = regexp.MustCompile(`\b(?:app|router|server|fastify|hono|api|routes|[A-Za-z0-9_]*(?:Router|App))\.(get|post|put|patch|delete|options|head|all)\s*\(\s*['"` + "`" + `](/[^'"` + "`" + `\n]*)['"` + "`" + `]\s*,`)
	pyDecoVerbRe       = regexp.MustCompile(`^\s*@[A-Za-z_][A-Za-z0-9_.]*\.(get|post|put|patch|delete|options|head)\s*\(\s*[fFrR]?['"]([^'"]+)['"]`)
	pyDecoRouteRe      = regexp.MustCompile(`^\s*@[A-Za-z_][A-Za-z0-9_.]*\.route\s*\(\s*[fFrR]?['"]([^'"]+)['"]([^)]*)\)`)
	pyMethodsArgRe     = regexp.MustCompile(`methods\s*=\s*[\[\(]([^\]\)]+)[\]\)]`)
	pyQuotedWordRe     = regexp.MustCompile(`['"]([A-Za-z]+)['"]`)
	pyClientVerbRe     = regexp.MustCompile(`\b(?:requests|httpx)\.(get|post|put|patch|delete|options|head)\s*\(\s*([fFrR]?(?:'[^'\n]*'|"[^"\n]*")(?:\s*\+\s*[^,)\n]+)?)`)
	pyClientReqRe      = regexp.MustCompile(`\b(?:requests|httpx)\.request\s*\(\s*['"]([A-Za-z]+)['"]\s*,\s*([fFrR]?(?:'[^'\n]*'|"[^"\n]*")(?:\s*\+\s*[^,)\n]+)?)`)
	routeParamSegRe    = regexp.MustCompile(`^(?:\{[^}]+\}|\$\{[^}]+\}|<[^>]+>|:[A-Za-z_][A-Za-z0-9_]*|%[sdvqx])$`)
	routeInlineParamRe = regexp.MustCompile(`\$\{[^}]+\}|\{[^}]+\}`)
)

// ExtractBoundaryRefs extracts all virtual boundary (route, env, table) and
// OpenAPI/Markdown doc_ref SymRefRows in memory without opening any database.
func ExtractBoundaryRefs(filePath, text string) []SymRefRow {
	if IsExcludedASTPath(filePath) || isSecretEnvFile(filePath) {
		return nil
	}
	if isAllowedEnvTemplatePath(filePath) {
		return extractEnvTemplateRefs(text)
	}
	switch strings.ToLower(path.Ext(filePath)) {
	case ".go":
		return DedupSymRefs(extractGoAllBoundaryRefs(filePath, text))
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		clean := stripCStyleComments(text)
		out := append(extractTSRouteRefs(clean), extractTSEnvRefs(clean)...)
		return DedupSymRefs(append(out, extractCodeSQLStringRefs(clean, false)...))
	case ".py":
		clean := stripPyCommentsAndDocstrings(text)
		out := append(extractPyRouteRefs(clean), extractPyEnvRefs(clean)...)
		return DedupSymRefs(append(out, extractCodeSQLStringRefs(clean, true)...))
	case ".sql":
		return DedupSymRefs(extractSQLFileRefs(text))
	case ".yaml", ".yml", ".json":
		return DedupSymRefs(extractOpenAPIRouteRefs(filePath, text))
	case ".md", ".mdx":
		return DedupSymRefs(extractMarkdownBoundaryDocRefs(text))
	}
	return nil
}

// ExtractRouteRefs extracts only canonical HTTP route boundary_def, boundary_ref,
// and doc_ref rows in memory for code, OpenAPI YAML/JSON, and Markdown files.
func ExtractRouteRefs(filePath, text string) []SymRefRow {
	if IsExcludedASTPath(filePath) || isSecretEnvFile(filePath) {
		return nil
	}
	switch strings.ToLower(path.Ext(filePath)) {
	case ".go":
		fset, f := parseGoBoundaryFile(filePath, text)
		if f == nil {
			return nil
		}
		return DedupSymRefs(extractGoASTRouteRefs(fset, f))
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return DedupSymRefs(extractTSRouteRefs(stripCStyleComments(text)))
	case ".py":
		return DedupSymRefs(extractPyRouteRefs(stripPyCommentsAndDocstrings(text)))
	case ".yaml", ".yml", ".json":
		return DedupSymRefs(extractOpenAPIRouteRefs(filePath, text))
	case ".md", ".mdx":
		return DedupSymRefs(extractMarkdownRouteDocRefs(text))
	}
	return nil
}

// NormalizeRouteSpec normalizes an HTTP method and route/URL path into
// canonical "<METHOD>:/normalized/path/{param}" form.
func NormalizeRouteSpec(method, rawPath string) (string, bool) {
	m, p := strings.ToUpper(strings.TrimSpace(method)), strings.TrimSpace(rawPath)
	if p == "" {
		return "", false
	}
	if m == "" {
		if verb, rest, ok := splitLeadingHTTPVerb(p); ok {
			m, p = verb, rest
		} else {
			m = "ANY"
		}
	}
	if m == "ALL" {
		m = "ANY"
	}
	if !validHTTPMethods[m] {
		return "", false
	}
	norm, ok := normalizeRoutePath(p)
	if !ok {
		return "", false
	}
	return m + ":" + norm, true
}

func splitLeadingHTTPVerb(p string) (string, string, bool) {
	verb, rest, ok := strings.Cut(p, " ")
	if !ok {
		return "", "", false
	}
	v := strings.ToUpper(strings.TrimSpace(verb))
	if !validHTTPMethods[v] || v == "ANY" {
		return "", "", false
	}
	return v, strings.TrimSpace(rest), true
}

func normalizeRoutePath(raw string) (string, bool) {
	p := stripRouteURLPrefix(raw)
	if idx := strings.IndexAny(p, "?#"); idx >= 0 {
		p = p[:idx]
	}
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\r\n\"'`();") {
		return "", false
	}
	var segs []string
	for _, seg := range strings.Split(p, "/") {
		if seg == "" {
			continue
		}
		normSeg, ok := normalizeRouteSegment(seg)
		if !ok {
			return "", false
		}
		segs = append(segs, normSeg)
	}
	if len(segs) == 0 {
		return "/", true
	}
	return "/" + strings.Join(segs, "/"), true
}

func stripRouteURLPrefix(raw string) string {
	p := strings.TrimSpace(raw)
	if idx := strings.Index(p, "://"); idx > 0 {
		if slash := strings.IndexByte(p[idx+3:], '/'); slash >= 0 {
			return p[idx+3+slash:]
		}
		return ""
	}
	if strings.HasPrefix(p, "{") || strings.HasPrefix(p, "${") {
		if slash := strings.IndexByte(p, '/'); slash > 0 {
			return p[slash:]
		}
	}
	return p
}

func normalizeRouteSegment(seg string) (string, bool) {
	if routeParamSegRe.MatchString(seg) {
		return "{param}", true
	}
	if strings.Contains(seg, "${") || (strings.Contains(seg, "{") && strings.Contains(seg, "}")) {
		replaced := routeInlineParamRe.ReplaceAllString(seg, "{param}")
		if strings.ContainsAny(strings.ReplaceAll(replaced, "{param}", ""), "<>{}$") {
			return "", false
		}
		return replaced, true
	}
	if strings.ContainsAny(seg, "<>{}$") {
		return "", false
	}
	return seg, true
}

func parseGoBoundaryFile(filePath, text string) (*token.FileSet, *ast.File) {
	if isGeneratedGoText(text) {
		return nil, nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filePath, text, parser.SkipObjectResolution)
	if f == nil || (err != nil && len(f.Decls) == 0) {
		return nil, nil
	}
	return fset, f
}

func extractGoAllBoundaryRefs(filePath, text string) []SymRefRow {
	fset, f := parseGoBoundaryFile(filePath, text)
	if f == nil {
		return nil
	}
	return append(extractGoASTRouteRefs(fset, f), extractGoASTEnvAndSQLRefs(fset, f)...)
}

func collectGoImportAliases(f *ast.File, pkgPath, defaultName string) map[string]bool {
	aliases := map[string]bool{defaultName: true}
	for _, imp := range f.Imports {
		if imp.Path == nil || imp.Name == nil || imp.Name.Name == "_" || imp.Name.Name == "." {
			continue
		}
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == pkgPath {
			aliases[imp.Name.Name] = true
		}
	}
	return aliases
}

func extractGoASTRouteRefs(fset *token.FileSet, f *ast.File) []SymRefRow {
	httpAliases, seen := collectGoImportAliases(f, "net/http", "http"), map[*ast.CallExpr]bool{}
	var out []SymRefRow
	for _, decl := range f.Decls {
		fromSym := goDeclSymName(decl)
		ast.Inspect(decl, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && !seen[call] {
				out = append(out, inspectGoRouteCall(fset, call, fromSym, httpAliases, seen)...)
			}
			return true
		})
	}
	return out
}

func inspectGoRouteCall(fset *token.FileSet, call *ast.CallExpr, fromSym string, httpAliases map[string]bool, seen map[*ast.CallExpr]bool) []SymRefRow {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	line, name := fset.Position(call.Pos()).Line, sel.Sel.Name
	if name == "Methods" {
		return inspectGoMuxMethodsChain(call, sel, fromSym, line, seen)
	}
	recv := goExprIdentName(sel.X)
	if httpAliases[recv] {
		return inspectGoNetHTTPCall(call, recv, name, fromSym, line)
	}
	if strings.HasSuffix(strings.ToLower(recv), "client") {
		if isGoClientVerb(name) && len(call.Args) >= 1 {
			return inspectGoHTTPClientCall(call, name, fromSym, line)
		}
		return nil
	}
	return inspectGoServerRouteCall(call, recv, name, fromSym, line)
}

func inspectGoNetHTTPCall(call *ast.CallExpr, recv, name, fromSym string, line int) []SymRefRow {
	switch name {
	case "NewRequest", "NewRequestWithContext":
		return inspectGoNewRequest(call, name, fromSym, line)
	case "Get", "Post", "PostForm", "Head":
		if len(call.Args) >= 1 && len(call.Args) <= 3 {
			return inspectGoHTTPClientCall(call, name, fromSym, line)
		}
	case "HandleFunc", "Handle":
		return inspectGoServerRouteCall(call, recv, name, fromSym, line)
	}
	return nil
}

func isGoClientVerb(name string) bool {
	switch name {
	case "Get", "GET", "Post", "POST", "PostForm", "Put", "PUT", "Patch", "PATCH", "Delete", "DELETE", "Options", "OPTIONS", "Head", "HEAD":
		return true
	}
	return false
}

func inspectGoMuxMethodsChain(call *ast.CallExpr, sel *ast.SelectorExpr, fromSym string, line int, seen map[*ast.CallExpr]bool) []SymRefRow {
	inner, ok := sel.X.(*ast.CallExpr)
	if !ok || len(inner.Args) < 2 {
		return nil
	}
	innerSel, ok := inner.Fun.(*ast.SelectorExpr)
	if !ok || (innerSel.Sel.Name != "HandleFunc" && innerSel.Sel.Name != "Handle") {
		return nil
	}
	rawPath, ok := extractGoRouteExpr(inner.Args[0])
	if !ok || !strings.HasPrefix(rawPath, "/") {
		return nil
	}
	seen[inner] = true
	var out []SymRefRow
	for _, arg := range call.Args {
		if m, ok := extractGoMethodExpr(arg); ok {
			out = appendNormalizedRoute(out, fromSym, m, rawPath, KindBoundaryDef, WeightBoundaryEdge, line)
		}
	}
	return out
}

func inspectGoNewRequest(call *ast.CallExpr, name, fromSym string, line int) []SymRefRow {
	mIdx, uIdx := 0, 1
	if name == "NewRequestWithContext" {
		mIdx, uIdx = 1, 2
	}
	if len(call.Args) <= uIdx {
		return nil
	}
	method, okM := extractGoMethodExpr(call.Args[mIdx])
	rawURL, okU := extractGoRouteExpr(call.Args[uIdx])
	if !okM || !okU {
		return nil
	}
	return appendNormalizedRoute(nil, fromSym, method, rawURL, KindBoundaryRef, WeightBoundaryEdge, line)
}

func inspectGoHTTPClientCall(call *ast.CallExpr, name, fromSym string, line int) []SymRefRow {
	method := strings.ToUpper(name)
	if method == "POSTFORM" {
		method = "POST"
	}
	if rawURL, ok := extractGoRouteExpr(call.Args[0]); ok {
		return appendNormalizedRoute(nil, fromSym, method, rawURL, KindBoundaryRef, WeightBoundaryEdge, line)
	}
	return nil
}

func inspectGoServerRouteCall(call *ast.CallExpr, recvName, name, fromSym string, line int) []SymRefRow {
	if len(call.Args) < 2 || nonHTTPRouteReceivers[strings.ToLower(recvName)] {
		return nil
	}
	method := ""
	switch name {
	case "HandleFunc", "Handle":
	case "Get", "GET", "Post", "POST", "Put", "PUT", "Patch", "PATCH", "Delete", "DELETE", "Options", "OPTIONS", "Head", "HEAD", "Any", "ANY", "All", "ALL":
		method = strings.ToUpper(name)
	default:
		return nil
	}
	raw, ok := extractGoRouteExpr(call.Args[0])
	if !ok || strings.Contains(raw, "://") {
		return nil
	}
	return appendNormalizedRoute(nil, fromSym, method, raw, KindBoundaryDef, WeightBoundaryEdge, line)
}

func goExprIdentName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

func extractGoMethodExpr(expr ast.Expr) (string, bool) {
	switch x := expr.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			if s, err := strconv.Unquote(x.Value); err == nil {
				v := strings.ToUpper(strings.TrimSpace(s))
				return v, validHTTPMethods[v]
			}
		}
	case *ast.SelectorExpr:
		m, ok := goHTTPMethodConst[x.Sel.Name]
		return m, ok
	}
	return "", false
}

func extractGoRouteExpr(expr ast.Expr) (string, bool) {
	switch x := expr.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			return extractGoRouteConcat(x)
		}
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(x.Args) >= 1 {
			return extractGoRouteExpr(x.Args[0])
		}
	}
	return "", false
}

func extractGoRouteConcat(bin *ast.BinaryExpr) (string, bool) {
	left, okL := extractGoRouteExpr(bin.X)
	right, okR := extractGoRouteExpr(bin.Y)
	if !okL && !okR {
		return "", false
	}
	if !okL {
		left = "{param}"
	}
	if !okR {
		right = "{param}"
	}
	return left + right, true
}

func extractTSRouteRefs(clean string) []SymRefRow {
	out := scanTSFetchCalls(nil, clean)
	for i, line := range SplitLines(clean) {
		ln := i + 1
		out = scanRegexRouteLine(out, line, ln, tsClientCallRe, KindBoundaryRef, true)
		out = scanRegexRouteLine(out, line, ln, tsServerRouteRe, KindBoundaryDef, false)
	}
	return out
}

// ExtractRootRelativeClientRouteRefs extracts only literal root-relative
// ("/...") HTTP client route calls from JS/TS source so client-route-drift
// never false-positives on variable-base or external absolute URLs.
func ExtractRootRelativeClientRouteRefs(filePath, text string) []SymRefRow {
	if IsExcludedASTPath(filePath) || isSecretEnvFile(filePath) {
		return nil
	}
	switch strings.ToLower(path.Ext(filePath)) {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		clean := stripCStyleComments(text)
		return DedupSymRefs(extractTSRootRelativeClientRefs(clean))
	}
	return nil
}

func extractTSRootRelativeClientRefs(clean string) []SymRefRow {
	out := scanTSFetchCallsFiltered(nil, clean, true)
	for i, line := range SplitLines(clean) {
		ln := i + 1
		for _, m := range tsClientCallRe.FindAllStringSubmatch(line, -1) {
			raw := parseQuotedOrConcatRoute(m[2])
			if strings.HasPrefix(raw, "/") {
				out = appendNormalizedRoute(out, "<module>", m[1], raw, KindBoundaryRef, WeightBoundaryEdge, ln)
			}
		}
	}
	return out
}

func scanTSFetchCalls(out []SymRefRow, clean string) []SymRefRow {
	return scanTSFetchCallsFiltered(out, clean, false)
}

func scanTSFetchCallsFiltered(out []SymRefRow, clean string, rootRelativeOnly bool) []SymRefRow {
	prevOff, curLine := 0, 1
	for _, loc := range tsFetchStartRe.FindAllStringSubmatchIndex(clean, -1) {
		curLine += strings.Count(clean[prevOff:loc[0]], "\n")
		prevOff = loc[0]
		raw := parseQuotedOrConcatRoute(clean[loc[2]:loc[3]])
		if rootRelativeOnly && !strings.HasPrefix(raw, "/") {
			continue
		}
		tail := boundedCallTail(clean, loc[1], 250)
		method := "GET"
		if mm := tsFetchMethodRe.FindStringSubmatch(tail); mm != nil {
			method = strings.ToUpper(mm[1])
		}
		out = appendNormalizedRoute(out, "<module>", method, raw, KindBoundaryRef, WeightBoundaryEdge, curLine)
	}
	return out
}

func boundedCallTail(s string, start, maxLen int) string {
	end := min(start+maxLen, len(s))
	sub := s[start:end]
	depth := 1
	for i := 0; i < len(sub); i++ {
		switch sub[i] {
		case '\'', '"', '`':
			i = skipQuotedSpan(sub, i, true)
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return sub[:i]
			}
		}
	}
	return sub
}

func extractPyRouteRefs(clean string) []SymRefRow {
	var out []SymRefRow
	for i, line := range SplitLines(clean) {
		ln := i + 1
		out = scanRegexRouteLine(out, line, ln, pyDecoVerbRe, KindBoundaryDef, false)
		if m := pyDecoRouteRe.FindStringSubmatch(line); m != nil {
			out = appendPyFlaskRoutes(out, m[1], m[2], ln)
		}
		out = scanRegexRouteLine(out, line, ln, pyClientVerbRe, KindBoundaryRef, true)
		out = scanRegexRouteLine(out, line, ln, pyClientReqRe, KindBoundaryRef, true)
	}
	return append(out, extractPyStdlibRouteRefs(clean)...)
}

func scanRegexRouteLine(out []SymRefRow, line string, lineNum int, re *regexp.Regexp, kind string, concat bool) []SymRefRow {
	for _, m := range re.FindAllStringSubmatch(line, -1) {
		raw := m[2]
		if concat {
			raw = parseQuotedOrConcatRoute(raw)
		}
		out = appendNormalizedRoute(out, "<module>", m[1], raw, kind, WeightBoundaryEdge, lineNum)
	}
	return out
}

func appendPyFlaskRoutes(out []SymRefRow, rawPath, rest string, lineNum int) []SymRefRow {
	var methods []string
	if mm := pyMethodsArgRe.FindStringSubmatch(rest); mm != nil {
		for _, wm := range pyQuotedWordRe.FindAllStringSubmatch(mm[1], -1) {
			methods = append(methods, wm[1])
		}
	}
	if len(methods) == 0 {
		methods = []string{"ANY"}
	}
	for _, m := range methods {
		out = appendNormalizedRoute(out, "<module>", m, rawPath, KindBoundaryDef, WeightBoundaryEdge, lineNum)
	}
	return out
}

func parseQuotedOrConcatRoute(expr string) string {
	var b strings.Builder
	for _, p := range strings.Split(expr, "+") {
		t := strings.TrimSpace(p)
		if len(t) >= 2 && strings.ContainsRune("fFrR", rune(t[0])) && (t[1] == '\'' || t[1] == '"') {
			t = t[1:]
		}
		if len(t) >= 2 && t[0] == t[len(t)-1] && (t[0] == '\'' || t[0] == '"' || t[0] == '`') {
			b.WriteString(t[1 : len(t)-1])
		} else if t != "" {
			b.WriteString("{param}")
		}
	}
	return b.String()
}

func appendNormalizedRoute(out []SymRefRow, fromSym, method, rawPath, kind string, weight float64, line int) []SymRefRow {
	if norm, ok := NormalizeRouteSpec(method, rawPath); ok {
		return append(out, newBoundaryRef(fromSym, "route", norm, kind, weight, line))
	}
	return out
}

func newBoundaryRef(fromSym, toPkg, toName, kind string, weight float64, line int) SymRefRow {
	return SymRefRow{
		FromSym: fromSym, ToPkg: toPkg, ToName: toName,
		Kind: kind, Confidence: ConfidenceExtracted, Weight: weight, Line: line,
	}
}
