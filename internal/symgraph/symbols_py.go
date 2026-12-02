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

func extractPySymbols(filePath, text string) ([]SymbolRow, []SymRefRow) {
	if IsExcludedASTPath(filePath) {
		return nil, nil
	}
	pkg := CanonicalPkgDir(filePath)
	lines := SplitLines(text)
	var syms []SymbolRow
	var refs []SymRefRow
	curClass, curSym := "", "<module>"
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		if sy, nextClass, nextSym, ok := parsePyDeclLine(raw, pkg, curClass, i+1); ok {
			curClass, curSym = nextClass, nextSym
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

func parsePyDeclLine(line, pkg, curClass string, lineNum int) (SymbolRow, string, string, bool) {
	m := pyDeclRe.FindStringSubmatch(line)
	if m == nil {
		return SymbolRow{}, "", "", false
	}
	indent, kw, name := m[1], m[2], m[3]
	kind, recv, nextClass, nextSym := "func", "", "", name
	if kw == "class" {
		kind, nextClass, nextSym = "class", name, name
	} else if len(indent) > 0 && curClass != "" {
		kind, recv, nextClass, nextSym = "method", curClass, curClass, curClass+"."+name
	}
	return SymbolRow{
		Name: name, Recv: recv, Kind: kind, Pkg: pkg, StartLine: lineNum, EndLine: lineNum,
		Sig: strings.TrimSpace(line), Exported: boolToInt(!strings.HasPrefix(name, "_")), BodyHash: HashString(line),
	}, nextClass, nextSym, true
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
