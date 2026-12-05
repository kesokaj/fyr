package symgraph

import (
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
	tsFnExprStartRe = regexp.MustCompile(`^(?:async\s+)?function(?:\s|\*|\(|<|$)`)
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

type tsMatchedDecl struct {
	sym      SymbolRow
	nextSym  string
	frame    tsClassFrame
	isAssign bool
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
		if d, ok := tsMatchLineDecl(lines, i, pkg, trim, lineDepth, classes); ok {
			curSym, curEnd = d.nextSym, d.sym.EndLine
			syms = append(syms, d.sym)
			if d.frame.name != "" {
				classes = append(classes, d.frame)
			}
			refs = append(refs, scanTSDeclLineRefs(trim, d.sym.Kind, d.isAssign, curSym, lineNum, impSyms, impNS, extSyms)...)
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

func tsMatchLineDecl(lines []string, idx int, pkg, trim string, lineDepth int, classes []tsClassFrame) (tsMatchedDecl, bool) {
	if len(classes) > 0 {
		cls := classes[len(classes)-1]
		if lineDepth == cls.bodyDepth {
			if sy, isAssign, ok := tsParseClassMethod(lines, idx, pkg, trim, cls.name); ok {
				return tsMatchedDecl{sym: sy, nextSym: cls.name + "." + sy.Name, isAssign: isAssign}, true
			}
		}
		return tsMatchedDecl{}, false
	}
	if lineDepth != 0 {
		return tsMatchedDecl{}, false
	}
	return tsParseTopDecl(lines, idx, pkg, trim)
}

func tsParseTopDecl(lines []string, idx int, pkg, trim string) (tsMatchedDecl, bool) {
	m := tsDeclRe.FindStringSubmatch(lines[idx])
	if m == nil {
		return tsMatchedDecl{}, false
	}
	exp := boolToInt(strings.TrimSpace(m[1]) == "export")
	kind, name := m[2], m[3]
	isAssign := kind == "const" || kind == "let" || kind == "var"
	if isAssign {
		var ok bool
		kind, ok = tsClassifyVarDecl(lines, idx, kind, exp)
		if !ok {
			return tsMatchedDecl{}, false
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
	return tsMatchedDecl{sym: sy, nextSym: name, frame: frame, isAssign: isAssign}, true
}

func tsParseClassMethod(lines []string, idx int, pkg, trim, className string) (SymbolRow, bool, bool) {
	mods, name, needBody, ok := tsMatchClassMethodHeader(lines, idx)
	if !ok || tsControlWords[name] {
		return SymbolRow{}, false, false
	}
	endLine, hasBody := tsBlockEndLine(lines, idx)
	if needBody && !hasBody && !strings.Contains(mods, "abstract") {
		return SymbolRow{}, false, false
	}
	exp := boolToInt(!strings.Contains(mods, "private") && !strings.Contains(mods, "protected"))
	body := strings.Join(lines[idx:endLine], "\n")
	return SymbolRow{
		Name: name, Recv: className, Kind: "method", Pkg: pkg, StartLine: idx + 1, EndLine: endLine,
		Sig: strings.TrimSpace(strings.TrimSuffix(trim, "{")), Exported: exp, BodyHash: HashString(body),
	}, !needBody, true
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
