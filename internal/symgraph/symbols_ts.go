package symgraph

import (
	"path"
	"regexp"
	"strings"
)

type tsBinding struct {
	spec string
	name string
}

var (
	tsImportFromRe  = regexp.MustCompile(`(?s)^\s*(?:import|export)\s+(?:type\s+)?(.+?)\s+from\s+['"]([^'"]+)['"]`)
	tsSideImportRe  = regexp.MustCompile(`^\s*import\s+['"]([^'"]+)['"]`)
	tsTypeIdentRe   = regexp.MustCompile(`(?::|extends|implements|<)\s*([A-Za-z_$][A-Za-z0-9_$]*)`)
	tsFnExprStartRe = regexp.MustCompile(`^(?:async\s+)?function(?:\s|\*|\(|$)`)
	tsMethodRe      = regexp.MustCompile(`^\s*((?:(?:public|private|protected|static|readonly|abstract|override|declare|async)\s+)*)(?:(get|set)\s+)?(?:\*\s*)?([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>{}()]*>)?\s*\(`)
	tsFieldArrowRe  = regexp.MustCompile(`^\s*((?:(?:public|private|protected|static|readonly|override|declare)\s+)*)([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=`)
	tsControlWords  = searchWordSet("if for while switch catch return else do try finally throw case default break continue with debugger super new typeof void delete await yield import export function class interface type const let var enum")
)

type tsLexState struct {
	inBlockComment bool
	templateDepths []int
}

func (s *tsLexState) inTemplateText() bool {
	n := len(s.templateDepths)
	return n > 0 && s.templateDepths[n-1] == 0
}

func (s *tsLexState) inForeign() bool {
	return s.inBlockComment || len(s.templateDepths) > 0
}

type tsClassFrame struct {
	name      string
	bodyDepth int
	endLine   int
}

func extractTSSymbols(filePath, text string) ([]SymbolRow, []SymRefRow) {
	if IsExcludedASTPath(filePath) {
		return nil, nil
	}
	pkg := CanonicalPkgDir(filePath)
	lines := SplitLines(text)
	impSyms, impNS, extSyms, impRefs := parseTSImports(filePath, lines)
	var syms []SymbolRow
	refs := append([]SymRefRow(nil), impRefs...)
	var lex tsLexState
	var classes []tsClassFrame
	parenDepth, braceDepth := 0, 0
	curSym, curEnd := "<module>", 0
	for i, l := range lines {
		lineNum := i + 1
		lineDepth := braceDepth
		startedForeign := lex.inForeign()
		tsScanLine(l, &lex, &parenDepth, &braceDepth)
		classes = tsPopClosedClasses(classes, lineNum)
		if curEnd > 0 && lineNum > curEnd && len(classes) == 0 && lineDepth == 0 {
			curSym, curEnd = "<module>", 0
		}
		trim := strings.TrimSpace(l)
		if startedForeign || tsSkipDeclLine(trim) {
			continue
		}
		if sy, nextSym, frame, ok := tsMatchLineDecl(lines, i, pkg, trim, lineDepth, classes); ok {
			curSym, curEnd = nextSym, sy.EndLine
			syms = append(syms, sy)
			if frame.name != "" {
				classes = append(classes, frame)
			}
			refs = append(refs, scanTSDeclLineRefs(trim, sy.Kind, curSym, lineNum, impSyms, impNS, extSyms)...)
			continue
		}
		refs = append(refs, scanTSLineRefs(trim, curSym, lineNum, impSyms, impNS, extSyms)...)
	}
	return syms, DedupSymRefs(refs)
}

func tsPopClosedClasses(classes []tsClassFrame, lineNum int) []tsClassFrame {
	for len(classes) > 0 && lineNum > classes[len(classes)-1].endLine {
		classes = classes[:len(classes)-1]
	}
	return classes
}

func tsSkipDeclLine(trim string) bool {
	return trim == "" || strings.HasPrefix(trim, "//") || strings.HasPrefix(trim, "/*") ||
		strings.HasPrefix(trim, "import ") || strings.HasPrefix(trim, "import{")
}

func tsMatchLineDecl(lines []string, idx int, pkg, trim string, lineDepth int, classes []tsClassFrame) (SymbolRow, string, tsClassFrame, bool) {
	if len(classes) > 0 {
		cls := classes[len(classes)-1]
		if lineDepth == cls.bodyDepth {
			if sy, ok := tsParseClassMethod(lines, idx, pkg, trim, cls.name); ok {
				return sy, cls.name + "." + sy.Name, tsClassFrame{}, true
			}
		}
		return SymbolRow{}, "", tsClassFrame{}, false
	}
	if lineDepth != 0 {
		return SymbolRow{}, "", tsClassFrame{}, false
	}
	return tsParseTopDecl(lines, idx, pkg, trim)
}

func tsParseTopDecl(lines []string, idx int, pkg, trim string) (SymbolRow, string, tsClassFrame, bool) {
	m := tsDeclRe.FindStringSubmatch(lines[idx])
	if m == nil {
		return SymbolRow{}, "", tsClassFrame{}, false
	}
	exp := boolToInt(strings.TrimSpace(m[1]) == "export")
	kind, name := m[2], m[3]
	if kind == "const" || kind == "let" || kind == "var" {
		var ok bool
		kind, ok = tsClassifyVarDecl(lines, idx, kind, exp)
		if !ok {
			return SymbolRow{}, "", tsClassFrame{}, false
		}
	} else if kind == "function" {
		kind = "func"
	}
	endLine, hasBody := tsBlockEndLine(lines, idx)
	var frame tsClassFrame
	if kind == "class" && hasBody && endLine > idx+1 {
		frame = tsClassFrame{name: name, bodyDepth: 1, endLine: endLine}
	}
	body := strings.Join(lines[idx:endLine], "\n")
	sy := SymbolRow{
		Name: name, Kind: kind, Pkg: pkg, StartLine: idx + 1, EndLine: endLine,
		Sig: strings.TrimSpace(strings.TrimSuffix(trim, "{")), Exported: exp, BodyHash: HashString(body),
	}
	return sy, name, frame, true
}

func tsParseClassMethod(lines []string, idx int, pkg, trim, className string) (SymbolRow, bool) {
	mods, name, needBody, ok := tsMatchClassMethodHeader(lines, idx)
	if !ok || tsControlWords[name] {
		return SymbolRow{}, false
	}
	endLine, hasBody := tsBlockEndLine(lines, idx)
	if needBody && !hasBody && !strings.Contains(mods, "abstract") {
		return SymbolRow{}, false
	}
	exp := boolToInt(!strings.Contains(mods, "private") && !strings.Contains(mods, "protected"))
	body := strings.Join(lines[idx:endLine], "\n")
	return SymbolRow{
		Name: name, Recv: className, Kind: "method", Pkg: pkg, StartLine: idx + 1, EndLine: endLine,
		Sig: strings.TrimSpace(strings.TrimSuffix(trim, "{")), Exported: exp, BodyHash: HashString(body),
	}, true
}

func tsMatchClassMethodHeader(lines []string, idx int) (mods, name string, needBody, ok bool) {
	if m := tsMethodRe.FindStringSubmatch(lines[idx]); m != nil {
		return m[1], m[3], true, true
	}
	if m := tsFieldArrowRe.FindStringSubmatch(lines[idx]); m != nil && tsIsVarFuncDecl(lines, idx) {
		return m[1], m[2], false, true
	}
	return "", "", false, false
}

func tsClassifyVarDecl(lines []string, startIdx int, rawKind string, exp int) (string, bool) {
	if tsIsVarFuncDecl(lines, startIdx) {
		return "func", true
	}
	if rawKind == "const" && exp == 1 {
		return "const", true
	}
	return "", false
}

func tsIsVarFuncDecl(lines []string, startIdx int) bool {
	eqIdx := tsFindAssignEq(lines[startIdx])
	if eqIdx < 0 {
		return false
	}
	if tsFnExprStartRe.MatchString(strings.TrimSpace(lines[startIdx][eqIdx+1:])) {
		return true
	}
	return tsScanArrowRHS(lines, startIdx, eqIdx+1)
}

func tsFindAssignEq(line string) int {
	var lex tsLexState
	paren, brace, found := 0, 0, -1
	tsWalkCode(line, &lex, func(i int) bool {
		c := line[i]
		if c == '=' && paren == 0 && brace == 0 && len(lex.templateDepths) == 0 && tsIsBareAssign(line, i) {
			found = i
			return true
		}
		tsStepDelimiter(c, &lex, &paren, &brace)
		return false
	})
	return found
}

func tsIsBareAssign(line string, i int) bool {
	if i > 0 {
		switch line[i-1] {
		case '=', '!', '<', '>':
			return false
		}
	}
	return i+1 >= len(line) || (line[i+1] != '=' && line[i+1] != '>')
}

func tsScanArrowRHS(lines []string, startIdx, col int) bool {
	var lex tsLexState
	paren, brace, bracket := 0, 0, 0
	limit := min(len(lines), startIdx+12)
	for j := startIdx; j < limit; j++ {
		seg := lines[j]
		if j == startIdx {
			seg = seg[col:]
		}
		if tsWalkCode(seg, &lex, func(i int) bool { return tsStepArrowToken(seg, i, &lex, &paren, &brace, &bracket) }) {
			return true
		}
		if paren == 0 && !lex.inForeign() {
			return false
		}
	}
	return false
}

func tsStepArrowToken(line string, i int, lex *tsLexState, paren, brace, bracket *int) bool {
	c := line[i]
	if len(lex.templateDepths) > 0 {
		tsStepDelimiter(c, lex, paren, brace)
		return false
	}
	if c == '=' && i+1 < len(line) && line[i+1] == '>' && *paren == 0 && *brace == 0 && *bracket == 0 {
		return true
	}
	if c == '[' {
		*bracket++
	} else if c == ']' && *bracket > 0 {
		*bracket--
	} else {
		tsStepDelimiter(c, lex, paren, brace)
	}
	return false
}

func tsBlockEndLine(lines []string, startIdx int) (int, bool) {
	var lex tsLexState
	paren, brace, sawBody := 0, 0, false
	for j := startIdx; j < len(lines); j++ {
		if tsScanLine(lines[j], &lex, &paren, &brace) {
			sawBody = true
		}
		if sawBody && brace == 0 && !lex.inForeign() {
			return j + 1, true
		}
		if !sawBody && !tsHeaderContinues(lines, j, paren, &lex) {
			return min(max(j+1, startIdx+1), len(lines)), false
		}
	}
	return len(lines), sawBody
}

func tsHeaderContinues(lines []string, j, paren int, lex *tsLexState) bool {
	if paren > 0 || lex.inForeign() {
		return true
	}
	if j+1 >= len(lines) {
		return false
	}
	code := strings.TrimSpace(tsStripLineComment(lines[j]))
	if strings.HasSuffix(code, ";") {
		return false
	}
	if strings.HasSuffix(code, "=>") || strings.HasSuffix(code, "=") || strings.HasSuffix(code, ",") {
		return true
	}
	next := strings.TrimSpace(lines[j+1])
	return strings.HasPrefix(next, "{") || strings.HasPrefix(next, "extends ") || strings.HasPrefix(next, "implements ")
}

func tsStripLineComment(line string) string {
	var lex tsLexState
	for i := 0; i < len(line); i++ {
		next, consumed, stop := tsStepNonCode(line, i, &lex)
		if stop {
			return line[:i]
		}
		if consumed {
			i = next
		}
	}
	return line
}

func tsScanLine(line string, lex *tsLexState, parenDepth, braceDepth *int) bool {
	sawBodyBrace := false
	tsWalkCode(line, lex, func(i int) bool {
		if tsStepDelimiter(line[i], lex, parenDepth, braceDepth) {
			sawBodyBrace = true
		}
		return false
	})
	return sawBodyBrace
}

func tsWalkCode(line string, lex *tsLexState, fn func(i int) bool) bool {
	for i := 0; i < len(line); i++ {
		next, consumed, stop := tsStepNonCode(line, i, lex)
		if stop {
			return false
		}
		if consumed {
			i = next
			continue
		}
		if fn(i) {
			return true
		}
	}
	return false
}

func tsStepNonCode(line string, i int, lex *tsLexState) (int, bool, bool) {
	if lex.inBlockComment {
		return tsAdvanceBlockComment(line, i, lex), true, false
	}
	if lex.inTemplateText() {
		return tsAdvanceTemplateText(line, i, lex), true, false
	}
	c := line[i]
	if c == '\'' || c == '"' {
		return symgraphSkipQuoted(line, i), true, false
	}
	if c == '`' {
		lex.templateDepths = append(lex.templateDepths, 0)
		return i, true, false
	}
	if c == '/' && i+1 < len(line) {
		if line[i+1] == '/' {
			return i, true, true
		}
		if line[i+1] == '*' {
			lex.inBlockComment = true
			return i + 1, true, false
		}
	}
	return i, false, false
}

func tsAdvanceBlockComment(line string, i int, lex *tsLexState) int {
	if line[i] == '*' && i+1 < len(line) && line[i+1] == '/' {
		lex.inBlockComment = false
		return i + 1
	}
	return i
}

func tsAdvanceTemplateText(line string, i int, lex *tsLexState) int {
	c := line[i]
	if c == '\\' && i+1 < len(line) {
		return i + 1
	}
	if c == '`' {
		lex.templateDepths = lex.templateDepths[:len(lex.templateDepths)-1]
		return i
	}
	if c == '$' && i+1 < len(line) && line[i+1] == '{' {
		lex.templateDepths[len(lex.templateDepths)-1] = 1
		return i + 1
	}
	return i
}

func tsStepDelimiter(c byte, lex *tsLexState, parenDepth, braceDepth *int) bool {
	if len(lex.templateDepths) > 0 {
		top := len(lex.templateDepths) - 1
		if c == '{' {
			lex.templateDepths[top]++
		} else if c == '}' {
			lex.templateDepths[top]--
		}
		return false
	}
	switch c {
	case '(':
		*parenDepth++
	case ')':
		if *parenDepth > 0 {
			*parenDepth--
		}
	case '{':
		*braceDepth++
		return *parenDepth == 0
	case '}':
		if *braceDepth > 0 {
			*braceDepth--
		}
	}
	return false
}

func parseTSImports(filePath string, lines []string) (map[string]tsBinding, map[string]string, map[string]bool, []SymRefRow) {
	impSyms := map[string]tsBinding{}
	impNS := map[string]string{}
	extSyms := map[string]bool{}
	var refs []SymRefRow
	for i := 0; i < len(lines); i++ {
		trim := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trim, "import") && !strings.HasPrefix(trim, "export") {
			continue
		}
		if strings.HasPrefix(trim, "export ") && !strings.Contains(trim, " from ") && !strings.HasPrefix(trim, "export {") && !strings.HasPrefix(trim, "export *") && !strings.HasPrefix(trim, "export type {") {
			continue
		}
		startLine := i + 1
		stmt := trim
		for !strings.Contains(stmt, "from ") && !tsSideImportRe.MatchString(stmt) && i+1 < len(lines) && i-startLine < 20 {
			i++
			stmt += " " + strings.TrimSpace(lines[i])
			if strings.Contains(lines[i], ";") {
				break
			}
		}
		refs = append(refs, parseSingleTSImport(filePath, stmt, startLine, impSyms, impNS, extSyms)...)
	}
	return impSyms, impNS, extSyms, refs
}

func parseSingleTSImport(filePath, stmt string, lineNum int, syms map[string]tsBinding, ns map[string]string, ext map[string]bool) []SymRefRow {
	if sm := tsSideImportRe.FindStringSubmatch(stmt); sm != nil {
		if resolved, ok := resolveTSRelativeSpec(filePath, sm[1]); ok {
			return []SymRefRow{{
				FromSym: "<import>", ToPkg: resolved, ToName: "<import>",
				Kind: "import", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum,
			}}
		}
		return nil
	}
	m := tsImportFromRe.FindStringSubmatch(stmt)
	if m == nil {
		return nil
	}
	clause, spec := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	resolved, isRel := resolveTSRelativeSpec(filePath, spec)
	return bindTSClause(clause, resolved, isRel, lineNum, syms, ns, ext)
}

func bindTSClause(clause, resolvedSpec string, isRel bool, lineNum int, syms map[string]tsBinding, ns map[string]string, ext map[string]bool) []SymRefRow {
	var refs []SymRefRow
	if isRel {
		refs = append(refs, SymRefRow{
			FromSym: "<import>", ToPkg: resolvedSpec, ToName: "<import>",
			Kind: "import", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum,
		})
	}
	if braceStart := strings.IndexByte(clause, '{'); braceStart >= 0 {
		if braceEnd := strings.LastIndexByte(clause, '}'); braceEnd > braceStart {
			refs = append(refs, bindTSNamedList(clause[braceStart+1:braceEnd], resolvedSpec, isRel, lineNum, syms, ext)...)
		}
		clause = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(clause[:braceStart]), ","))
	}
	if clause == "" || clause == "*" {
		return refs
	}
	if strings.HasPrefix(clause, "* as ") {
		alias := strings.TrimSpace(strings.TrimPrefix(clause, "* as "))
		if isRel {
			ns[alias] = resolvedSpec
		} else if alias != "" {
			ext[alias] = true
		}
		return refs
	}
	if isRel {
		syms[clause] = tsBinding{spec: resolvedSpec, name: clause}
	} else {
		ext[clause] = true
	}
	return refs
}

func bindTSNamedList(body, resolvedSpec string, isRel bool, lineNum int, syms map[string]tsBinding, ext map[string]bool) []SymRefRow {
	var refs []SymRefRow
	for _, part := range strings.Split(body, ",") {
		tok := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "type "))
		if tok == "" {
			continue
		}
		orig, local := tok, tok
		if lhs, rhs, ok := strings.Cut(tok, " as "); ok {
			orig, local = strings.TrimSpace(lhs), strings.TrimSpace(rhs)
		}
		if !isRel {
			if local != "" {
				ext[local] = true
			}
			continue
		}
		if local != "" && orig != "" {
			syms[local] = tsBinding{spec: resolvedSpec, name: orig}
			refs = append(refs, SymRefRow{
				FromSym: "<import>", ToPkg: resolvedSpec, ToName: orig,
				Kind: "import", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum,
			})
		}
	}
	return refs
}

func resolveTSRelativeSpec(filePath, spec string) (string, bool) {
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		return "", false
	}
	dir := CanonicalPkgDir(filePath)
	joined := spec
	if dir != "." {
		joined = dir + "/" + spec
	}
	clean := strings.TrimPrefix(path.Clean(joined), "./")
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return "./" + clean, true
}

func scanTSDeclLineRefs(line, kind, curSym string, lineNum int, syms map[string]tsBinding, ns map[string]string, ext map[string]bool) []SymRefRow {
	if kind != "method" && kind != "func" {
		return scanTSLineRefs(line, curSym, lineNum, syms, ns, ext)
	}
	header, body := tsSplitDeclBody(line)
	out := scanTSTypeRefs(header, curSym, lineNum, syms, ext)
	if body != "" {
		out = append(out, scanTSLineRefs(body, curSym, lineNum, syms, ns, ext)...)
	}
	return out
}

func tsSplitDeclBody(line string) (string, string) {
	if eqIdx := tsFindAssignEq(line); eqIdx >= 0 {
		rhs := line[eqIdx+1:]
		if tsFnExprStartRe.MatchString(strings.TrimSpace(rhs)) {
			return tsSplitAtBodyBrace(line, eqIdx+1)
		}
		return tsSplitAtArrow(line, eqIdx+1)
	}
	return tsSplitAtBodyBrace(line, 0)
}

func tsSplitAtArrow(line string, startCol int) (string, string) {
	var lex tsLexState
	paren, brace, bracket, pos := 0, 0, 0, -1
	seg := line[startCol:]
	tsWalkCode(seg, &lex, func(i int) bool {
		if tsStepArrowToken(seg, i, &lex, &paren, &brace, &bracket) {
			pos = startCol + i
			return true
		}
		return false
	})
	if pos < 0 {
		return line, ""
	}
	return line[:pos], line[pos+2:]
}

func tsSplitAtBodyBrace(line string, startCol int) (string, string) {
	var lex tsLexState
	paren, brace, sawParamClose, pos := 0, 0, false, -1
	seg := line[startCol:]
	tsWalkCode(seg, &lex, func(i int) bool {
		c := seg[i]
		if c == '{' && paren == 0 && brace == 0 && len(lex.templateDepths) == 0 && sawParamClose && !tsPrecededByTypePunct(seg, i) {
			pos = startCol + i
			return true
		}
		prevParen := paren
		tsStepDelimiter(c, &lex, &paren, &brace)
		if prevParen > 0 && paren == 0 {
			sawParamClose = true
		}
		return false
	})
	if pos < 0 {
		return line, ""
	}
	return line[:pos], line[pos+1:]
}

func tsPrecededByTypePunct(s string, idx int) bool {
	for i := idx - 1; i >= 0; i-- {
		switch s[i] {
		case ' ', '\t':
			continue
		case ':', '|', '&', '=', '<', '[', ',':
			return true
		default:
			return false
		}
	}
	return false
}

func scanTSLineRefs(line, curSym string, lineNum int, syms map[string]tsBinding, ns map[string]string, ext map[string]bool) []SymRefRow {
	var out []SymRefRow
	for _, m := range callIdentRe.FindAllStringSubmatch(line, -1) {
		if row, ok := resolveTSCallMatch(m[1], m[2], curSym, lineNum, syms, ns, ext); ok {
			out = append(out, row)
		}
	}
	return append(out, scanTSTypeRefs(line, curSym, lineNum, syms, ext)...)
}

func resolveTSCallMatch(qual, name, curSym string, lineNum int, syms map[string]tsBinding, ns map[string]string, ext map[string]bool) (SymRefRow, bool) {
	if codeSkip[name] || codeSkip[qual] || name == curSym {
		return SymRefRow{}, false
	}
	if qual != "" {
		return resolveTSQualifiedCall(qual, name, curSym, lineNum, ns, ext)
	}
	if ext[name] {
		return SymRefRow{}, false
	}
	toPkg, toName := "", name
	if b, ok := syms[name]; ok {
		toPkg, toName = b.spec, b.name
	}
	return SymRefRow{FromSym: curSym, ToPkg: toPkg, ToName: toName, Kind: "call", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum}, true
}

func resolveTSQualifiedCall(qual, name, curSym string, lineNum int, ns map[string]string, ext map[string]bool) (SymRefRow, bool) {
	if ext[qual] {
		return SymRefRow{}, false
	}
	if spec, ok := ns[qual]; ok {
		return SymRefRow{FromSym: curSym, ToPkg: spec, ToName: name, Kind: "call", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum}, true
	}
	if qual == "this" {
		qual = ""
	}
	return SymRefRow{FromSym: curSym, ToPkg: qual, ToName: name, Kind: "call", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum}, true
}

func scanTSTypeRefs(line, curSym string, lineNum int, syms map[string]tsBinding, ext map[string]bool) []SymRefRow {
	var out []SymRefRow
	for _, tm := range tsTypeIdentRe.FindAllStringSubmatch(line, -1) {
		tName := tm[1]
		if codeSkip[tName] || ext[tName] {
			continue
		}
		if b, ok := syms[tName]; ok {
			out = append(out, SymRefRow{FromSym: curSym, ToPkg: b.spec, ToName: b.name, Kind: "type_ref", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: lineNum})
		}
	}
	return out
}
