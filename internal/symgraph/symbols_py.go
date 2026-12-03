package symgraph

import (
	"regexp"
	"strings"
)

var (
	pyDeclRe      = regexp.MustCompile(`^(\s*)(?:async\s+)?(def|class)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	pyImportRe    = regexp.MustCompile(`^import\s+(.+)$`)
	pyFromImpRe   = regexp.MustCompile(`^from\s+(\.+[A-Za-z0-9_.]*|[A-Za-z_][A-Za-z0-9_.]*)\s+import\s+(.+)$`)
	pySpecLocRe   = regexp.MustCompile(`\bspec_from_file_location\s*\(\s*['"]([^'"]+)['"]`)
	pyIdentPartRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type pyClassFrame struct {
	name    string
	indent  int
	endLine int
}

func extractPySymbols(filePath, text string) ([]SymbolRow, []SymRefRow) {
	if IsExcludedASTPath(filePath) {
		return nil, nil
	}
	pkg := CanonicalPkgDir(filePath)
	lines := SplitLines(text)
	var syms []SymbolRow
	var refs []SymRefRow
	var classes []pyClassFrame
	curSym, curEnd, triple := "<module>", 0, ""
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		startedTriple := triple != ""
		triple = pyAdvanceTripleQuote(raw, triple)
		if startedTriple {
			continue
		}
		classes = pyPopClosedClasses(classes, i+1)
		if curEnd > 0 && i+1 > curEnd {
			curSym, curEnd = "<module>", 0
		}
		if sy, nextSym, nextClasses, ok := parsePyDeclLine(lines, i, pkg, classes); ok {
			curSym, curEnd, classes = nextSym, sy.EndLine, nextClasses
			syms = append(syms, sy)
			continue
		}
		code := strings.TrimSpace(stripPyComment(raw))
		if code == "" {
			continue
		}
		if impRefs, endIdx, ok := parsePyImportStmt(lines, i, code); ok {
			refs = append(refs, impRefs...)
			i = endIdx
			continue
		}
		refs = append(refs, parsePySpecLocImports(code, i+1)...)
		refs = append(refs, scanLineCalls(code, curSym, i+1, codeSkip)...)
	}
	return syms, DedupSymRefs(refs)
}

func pyPopClosedClasses(classes []pyClassFrame, lineNum int) []pyClassFrame {
	for len(classes) > 0 && lineNum > classes[len(classes)-1].endLine {
		classes = classes[:len(classes)-1]
	}
	return classes
}

func parsePyDeclLine(lines []string, idx int, pkg string, classes []pyClassFrame) (SymbolRow, string, []pyClassFrame, bool) {
	line := lines[idx]
	m := pyDeclRe.FindStringSubmatch(line)
	if m == nil {
		return SymbolRow{}, "", classes, false
	}
	declIndent := leadingIndentCols(line)
	for len(classes) > 0 && declIndent <= classes[len(classes)-1].indent {
		classes = classes[:len(classes)-1]
	}
	kw, name := m[2], m[3]
	endLine := pyBlockEndLine(lines, idx)
	kind, recv, nextSym := "func", "", name
	if kw == "class" {
		kind = "class"
		classes = append(classes, pyClassFrame{name: name, indent: declIndent, endLine: endLine})
	} else if len(classes) > 0 {
		cls := classes[len(classes)-1].name
		kind, recv, nextSym = "method", cls, cls+"."+name
	}
	body := strings.Join(lines[idx:endLine], "\n")
	return SymbolRow{
		Name: name, Recv: recv, Kind: kind, Pkg: pkg, StartLine: idx + 1, EndLine: endLine,
		Sig: strings.TrimSpace(line), Exported: boolToInt(!strings.HasPrefix(name, "_")), BodyHash: HashString(body),
	}, nextSym, classes, true
}

func pyBlockEndLine(lines []string, startIdx int) int {
	baseIndent := leadingIndentCols(lines[startIdx])
	headerEnd, inlineBody := pyFindHeaderEnd(lines, startIdx)
	if inlineBody {
		return min(max(headerEnd+1, startIdx+1), len(lines))
	}
	lastBody := headerEnd + 1
	triple := ""
	for k := headerEnd + 1; k < len(lines); k++ {
		line := lines[k]
		if triple != "" {
			lastBody = k + 1
			triple = pyAdvanceTripleQuote(line, triple)
			continue
		}
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if leadingIndentCols(line) <= baseIndent {
			break
		}
		lastBody = k + 1
		triple = pyAdvanceTripleQuote(line, "")
	}
	return min(max(lastBody, startIdx+1), len(lines))
}

func pyFindHeaderEnd(lines []string, startIdx int) (int, bool) {
	depth := 0
	for j := startIdx; j < len(lines); j++ {
		if col := pyScanHeaderColon(lines[j], &depth); col >= 0 {
			rest := strings.TrimSpace(stripPyComment(lines[j][col+1:]))
			return j, rest != ""
		}
		if depth == 0 {
			return j, true
		}
	}
	return startIdx, true
}

func pyScanHeaderColon(line string, depth *int) int {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\'' || c == '"' {
			i = symgraphSkipQuoted(line, i)
			continue
		}
		if c == '#' {
			break
		}
		if c == ':' && *depth == 0 {
			return i
		}
		pyStepBracketDepth(c, depth)
	}
	return -1
}

func pyStepBracketDepth(c byte, depth *int) {
	switch c {
	case '(', '[', '{':
		*depth++
	case ')', ']', '}':
		if *depth > 0 {
			*depth--
		}
	}
}

func pyAdvanceTripleQuote(line, curQuote string) string {
	for i := 0; i < len(line); {
		if curQuote != "" {
			i, curQuote = pyStepInsideTriple(line, i, curQuote)
			continue
		}
		c := line[i]
		if c == '#' {
			break
		}
		if c != '\'' && c != '"' {
			i++
			continue
		}
		if i+2 < len(line) && line[i+1] == c && line[i+2] == c {
			curQuote = line[i : i+3]
			i += 3
			continue
		}
		i = symgraphSkipQuoted(line, i) + 1
	}
	return curQuote
}

func pyStepInsideTriple(line string, i int, curQuote string) (int, string) {
	if line[i] == '\\' && i+1 < len(line) {
		return i + 2, curQuote
	}
	if strings.HasPrefix(line[i:], curQuote) {
		return i + 3, ""
	}
	return i + 1, curQuote
}

func stripPyComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
		} else if c == '#' {
			return line[:i]
		}
	}
	return line
}

func parsePyImportStmt(lines []string, idx int, code string) ([]SymRefRow, int, bool) {
	lineNum := idx + 1
	if m := pyImportRe.FindStringSubmatch(code); m != nil {
		return parsePyImportList(m[1], lineNum), idx, true
	}
	if !strings.HasPrefix(code, "from ") {
		return nil, idx, false
	}
	stmt, endIdx := collectPyFromStmt(lines, idx, code)
	m := pyFromImpRe.FindStringSubmatch(stmt)
	if m == nil {
		return nil, idx, false
	}
	return parsePyFromClause(m[1], m[2], lineNum), endIdx, true
}

func collectPyFromStmt(lines []string, idx int, code string) (string, int) {
	stmt := code
	if !strings.Contains(stmt, "(") || strings.Contains(stmt, ")") {
		return stmt, idx
	}
	end := idx
	for end+1 < len(lines) && end-idx < 20 {
		end++
		part := strings.TrimSpace(stripPyComment(lines[end]))
		if part != "" {
			stmt += " " + part
		}
		if strings.Contains(part, ")") {
			break
		}
	}
	return stmt, end
}

func parsePyImportList(body string, lineNum int) []SymRefRow {
	var refs []SymRefRow
	for _, part := range strings.Split(body, ",") {
		mod := pyImportHeadToken(part)
		if isValidPyModuleName(mod) {
			refs = append(refs, pyImportRef(mod, "<import>", lineNum))
		}
	}
	return refs
}

func parsePyFromClause(mod, body string, lineNum int) []SymRefRow {
	if !isValidPyFromModule(mod) {
		return nil
	}
	var refs []SymRefRow
	if strings.TrimLeft(mod, ".") != "" {
		refs = append(refs, pyImportRef(mod, "<import>", lineNum))
	}
	cleanBody := strings.Trim(strings.TrimSpace(body), "()")
	for _, part := range strings.Split(cleanBody, ",") {
		name := pyImportHeadToken(part)
		if name == "" || name == "*" || !pyIdentPartRe.MatchString(name) {
			continue
		}
		refs = append(refs, pyImportRef(mod, name, lineNum))
		refs = append(refs, pyImportRef(joinPySubmodule(mod, name), "<import>", lineNum))
	}
	return refs
}

func parsePySpecLocImports(code string, lineNum int) []SymRefRow {
	if !strings.Contains(code, "spec_from_file_location") {
		return nil
	}
	var refs []SymRefRow
	for _, m := range pySpecLocRe.FindAllStringSubmatch(code, -1) {
		mod := strings.TrimSpace(m[1])
		if isValidPyModuleName(mod) {
			refs = append(refs, pyImportRef(mod, "<import>", lineNum))
		}
	}
	return refs
}

func pyImportRef(toPkg, toName string, lineNum int) SymRefRow {
	return SymRefRow{
		FromSym: "<import>", ToPkg: toPkg, ToName: toName,
		Kind: "import", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum,
	}
}

func pyImportHeadToken(part string) string {
	fields := strings.Fields(strings.TrimSpace(part))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func joinPySubmodule(baseMod, name string) string {
	if strings.HasSuffix(baseMod, ".") {
		return baseMod + name
	}
	return baseMod + "." + name
}

func isValidPyModuleName(mod string) bool {
	if mod == "" {
		return false
	}
	for _, seg := range strings.Split(mod, ".") {
		if !pyIdentPartRe.MatchString(seg) {
			return false
		}
	}
	return true
}

func isValidPyFromModule(mod string) bool {
	if mod == "" {
		return false
	}
	rest := strings.TrimLeft(mod, ".")
	if rest == "" {
		return true
	}
	return isValidPyModuleName(rest)
}

func resolvePyImportTarget(fromPath, toPkg string, fileByStem map[string]string) (string, string, bool) {
	if len(fileByStem) == 0 || !isValidPyFromModule(toPkg) {
		return "", "", false
	}
	selfPath := normalizeASTPath(fromPath)
	dir := CanonicalPkgDir(fromPath)
	if strings.HasPrefix(toPkg, ".") {
		return resolvePyRelativeImport(dir, selfPath, toPkg, fileByStem)
	}
	rel := strings.ReplaceAll(toPkg, ".", "/")
	if dir != "." {
		if f, ok := lookupPyFile(dir+"/"+rel, selfPath, false, fileByStem); ok {
			return CanonicalPkgDir(f), f, true
		}
	}
	if dir == "." || strings.Contains(toPkg, ".") {
		if f, ok := lookupPyFile(rel, selfPath, false, fileByStem); ok {
			return CanonicalPkgDir(f), f, true
		}
	}
	return "", "", false
}

func resolvePyRelativeImport(dir, selfPath, toPkg string, fileByStem map[string]string) (string, string, bool) {
	rest := strings.TrimLeft(toPkg, ".")
	up := len(toPkg) - len(rest) - 1
	var segs []string
	if dir != "." {
		segs = strings.Split(dir, "/")
	}
	if up > len(segs) {
		return "", "", false
	}
	base := strings.Join(segs[:len(segs)-up], "/")
	if rest == "" {
		if f, ok := lookupPyFile(base, selfPath, true, fileByStem); ok {
			return CanonicalPkgDir(f), f, true
		}
		return "", "", false
	}
	rel := strings.ReplaceAll(rest, ".", "/")
	cand := rel
	if base != "" {
		cand = base + "/" + rel
	}
	if f, ok := lookupPyFile(cand, selfPath, false, fileByStem); ok {
		return CanonicalPkgDir(f), f, true
	}
	return "", "", false
}

func lookupPyFile(stem, selfPath string, initOnly bool, fileByStem map[string]string) (string, bool) {
	for _, c := range pyFileCandidates(stem, initOnly) {
		if f, ok := fileByStem[c]; ok && isPySource(f) && normalizeASTPath(f) != selfPath {
			return f, true
		}
	}
	return "", false
}

func pyFileCandidates(stem string, initOnly bool) []string {
	if initOnly {
		if stem == "" {
			return []string{"__init__.py"}
		}
		return []string{stem + "/__init__.py"}
	}
	if stem == "" {
		return nil
	}
	return []string{stem + ".py", stem + "/__init__.py", stem}
}
