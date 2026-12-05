package symgraph

import (
	"path"
	"strings"
)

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
		for !strings.Contains(stmt, "from ") && !strings.Contains(stmt, ";") && !tsSideImportRe.MatchString(stmt) && i+1 < len(lines) && i-startLine < 20 {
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

func scanTSDeclLineRefs(line, kind string, isAssign bool, curSym string, lineNum int, syms map[string]tsBinding, ns map[string]string, ext map[string]bool) []SymRefRow {
	if kind != "method" && kind != "func" {
		return scanTSLineRefs(line, curSym, lineNum, syms, ns, ext)
	}
	header, body := tsSplitDeclBody(line, isAssign)
	out := scanTSTypeRefs(header, curSym, lineNum, syms, ext)
	if body != "" {
		out = append(out, scanTSLineRefs(body, curSym, lineNum, syms, ns, ext)...)
	}
	return out
}

func tsSplitDeclBody(line string, isAssign bool) (string, string) {
	if isAssign {
		if eqIdx := tsFindAssignEq(line); eqIdx >= 0 {
			rhs := line[eqIdx+1:]
			if tsFnExprStartRe.MatchString(strings.TrimSpace(rhs)) {
				return tsSplitAtBodyBrace(line, eqIdx+1)
			}
			return tsSplitAtArrow(line, eqIdx+1)
		}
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
		case '>':
			return i > 0 && s[i-1] == '='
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
