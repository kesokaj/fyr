package symgraph

import (
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	allowedEnvTemplateNames = searchWordSet(".env.example .env.sample .env.template env.example env.sample env.template")
	boundaryEnvNoise        = searchWordSet(
		"PATH HOME PWD USER TERM TZ SHELL TMPDIR GOPATH GOROOT " +
			"LANG LC_ALL HOSTNAME LOGNAME OLDPWD SHLVL UID GID " +
			"XDG_CONFIG_HOME XDG_CACHE_HOME XDG_DATA_HOME",
	)
	sqlTableNoise = searchWordSet(
		"select from where set values dual table index view trigger if not exists " +
			"into join inner left right outer cross full natural on using as and or in is " +
			"null true false case when then else end begin commit rollback transaction " +
			"default primary key foreign references unique check constraint cascade restrict " +
			"temp temporary unlogged create alter drop insert update delete replace merge " +
			"with recursive union except intersect all distinct order group by having limit " +
			"offset fetch first next only returning conflict do nothing lateral unnest " +
			"cast coalesce count sum avg min max excluded new old virtual without rowid strict",
	)
	tsEnvDotRe         = regexp.MustCompile(`\b(?:process\.env|import\.meta\.env)\.([A-Z][A-Z0-9_]{2,})\b`)
	tsEnvBracketRe     = regexp.MustCompile(`\b(?:process\.env|import\.meta\.env)\s*\[\s*['"]([A-Z][A-Z0-9_]{2,})['"]\s*\]`)
	tsDenoEnvRe        = regexp.MustCompile(`\bDeno\.env\.get\s*\(\s*['"]([A-Z][A-Z0-9_]{2,})['"]\s*\)`)
	pyEnvRe            = regexp.MustCompile(`\bos\.(?:[Gg]etenv\s*\(|environ\.get\s*\(|environ\s*\[)\s*['"]([A-Z][A-Z0-9_]{2,})['"]`)
	sqlCTERe           = regexp.MustCompile(`(?i)(?:\bWITH(?:\s+RECURSIVE)?|,)\s+([a-zA-Z_][a-zA-Z0-9_]*)\s+AS\s*\(`)
	sqlCreateTblRe     = regexp.MustCompile(`(?i)\bCREATE\s+(?:(?:TEMP|TEMPORARY|UNLOGGED|VIRTUAL)\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*)`)
	sqlInsertIntoRe    = regexp.MustCompile(`(?i)\bINSERT\s+(?:OR\s+\w+\s+)?INTO\s+([a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*)`)
	sqlUpdateTblRe     = regexp.MustCompile(`(?i)\bUPDATE\s+(?:OR\s+\w+\s+)?(?:ONLY\s+)?([a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*)\s+SET\b`)
	sqlDeleteFromRe    = regexp.MustCompile(`(?i)\bDELETE\s+FROM\s+(?:ONLY\s+)?([a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*)`)
	sqlFromTblRe       = regexp.MustCompile(`(?i)\bFROM\s+(?:ONLY\s+)?([a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*)`)
	sqlJoinTblRe       = regexp.MustCompile(`(?i)\bJOIN\s+([a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*)`)
	sqlCreateTblBodyRe = regexp.MustCompile(`(?is)\bCREATE\s+(?:(?:TEMP|TEMPORARY|UNLOGGED|VIRTUAL)\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?[a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*\s*(?:\(|AS\s+SELECT\b)`)
	sqlInsertBodyRe    = regexp.MustCompile(`(?is)\bINSERT\s+(?:OR\s+\w+\s+)?INTO\s+[a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*\s*(?:\([^)]*\)\s*)?(?:VALUES\b|DEFAULT\s+VALUES\b|SELECT\b)`)
	sqlUpdateBodyRe    = regexp.MustCompile(`(?is)\bUPDATE\s+(?:OR\s+\w+\s+)?(?:ONLY\s+)?[a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*\s+SET\s+[a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*\s*=`)
	sqlDeleteWhereRe   = regexp.MustCompile(`(?is)\bDELETE\s+FROM\s+(?:ONLY\s+)?[a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*\b[\s\S]*\bWHERE\b`)
	sqlDeleteSemiRe    = regexp.MustCompile(`\bDELETE\s+FROM\s+(?:ONLY\s+)?[a-zA-Z_"` + "`" + `\[][a-zA-Z0-9_."` + "`" + `\[\]]*\s*;`)
	sqlSelectCueRe     = regexp.MustCompile(`(?i)\bSELECT\b[\s\S]+\bFROM\b`)
	sqlStrongClauseR   = regexp.MustCompile(`(?i:\bSELECT\s+\*|\b(?:INNER|LEFT|RIGHT|FULL|CROSS)\s+JOIN\b|\b(?:ORDER|GROUP)\s+BY\b|\bSET\s+\w+\s*=)|\b(?:WHERE|JOIN|LIMIT|HAVING|RETURNING)\b|\$\d`)
	codeStrLitRe       = regexp.MustCompile(`"([^"\\\n]*(?:\\.[^"\\\n]*)*)"|'([^'\\\n]*(?:\\.[^'\\\n]*)*)'|` + "`([^`]+)`")
)

func isAllowedEnvTemplatePath(filePath string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(filePath, "\\", "/")))
	return allowedEnvTemplateNames[base]
}

// isSecretEnvFile reports whether filePath is a secret .env* file that must
// NEVER be parsed or extracted (all .env* except explicit template allowlist).
func isSecretEnvFile(filePath string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(filePath, "\\", "/")))
	if allowedEnvTemplateNames[base] {
		return false
	}
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

func isValidBoundaryEnvKey(key string) bool {
	if len(key) < 3 || boundaryEnvNoise[key] {
		return false
	}
	if key[0] < 'A' || key[0] > 'Z' {
		return false
	}
	for i := 1; i < len(key); i++ {
		c := key[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func extractEnvTemplateRefs(text string) []SymRefRow {
	var out []SymRefRow
	for i, raw := range SplitLines(text) {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, _, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if isValidBoundaryEnvKey(key) {
			out = append(out, newBoundaryRef("<env>", "env", key, KindBoundaryDef, WeightBoundaryEdge, i+1))
		}
	}
	return DedupSymRefs(out)
}

func goDeclSymName(decl ast.Decl) string {
	fd, ok := decl.(*ast.FuncDecl)
	if !ok || fd.Name == nil {
		return "<file>"
	}
	if recv := goRecvTypeName(fd); recv != "" {
		return recv + "." + fd.Name.Name
	}
	return fd.Name.Name
}

func extractGoASTEnvAndSQLRefs(fset *token.FileSet, f *ast.File) []SymRefRow {
	osAliases := collectGoImportAliases(f, "os", "os")
	sysAliases := collectGoImportAliases(f, "syscall", "syscall")
	var out []SymRefRow
	for _, decl := range f.Decls {
		fromSym := goDeclSymName(decl)
		ast.Inspect(decl, func(n ast.Node) bool {
			out = append(out, inspectGoEnvOrSQLNode(fset, n, fromSym, osAliases, sysAliases)...)
			return true
		})
	}
	return out
}

func inspectGoEnvOrSQLNode(fset *token.FileSet, n ast.Node, fromSym string, osAliases, sysAliases map[string]bool) []SymRefRow {
	switch x := n.(type) {
	case *ast.CallExpr:
		if ref, ok := inspectGoEnvCall(fset, x, fromSym, osAliases, sysAliases); ok {
			return []SymRefRow{ref}
		}
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			if s, err := strconv.Unquote(x.Value); err == nil && looksLikeSQLStatement(s) {
				return extractSQLStatementRefs(s, fromSym, fset.Position(x.Pos()).Line)
			}
		}
	}
	return nil
}

func inspectGoEnvCall(fset *token.FileSet, call *ast.CallExpr, fromSym string, osAliases, sysAliases map[string]bool) (SymRefRow, bool) {
	if len(call.Args) < 1 {
		return SymRefRow{}, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return SymRefRow{}, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return SymRefRow{}, false
	}
	isEnvCall := (osAliases[id.Name] && (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv")) ||
		(sysAliases[id.Name] && sel.Sel.Name == "Getenv")
	if !isEnvCall {
		return SymRefRow{}, false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return SymRefRow{}, false
	}
	key, err := strconv.Unquote(lit.Value)
	if err != nil || !isValidBoundaryEnvKey(key) {
		return SymRefRow{}, false
	}
	return newBoundaryRef(fromSym, "env", key, KindBoundaryRef, WeightBoundaryEdge, fset.Position(call.Pos()).Line), true
}

func extractTSEnvRefs(clean string) []SymRefRow {
	return scanRegexEnvRefs(clean, tsEnvDotRe, tsEnvBracketRe, tsDenoEnvRe)
}

func extractPyEnvRefs(clean string) []SymRefRow {
	return scanRegexEnvRefs(clean, pyEnvRe)
}

func scanRegexEnvRefs(clean string, res ...*regexp.Regexp) []SymRefRow {
	var out []SymRefRow
	for i, line := range SplitLines(clean) {
		ln := i + 1
		for _, re := range res {
			for _, m := range re.FindAllStringSubmatch(line, -1) {
				if isValidBoundaryEnvKey(m[1]) {
					out = append(out, newBoundaryRef("<module>", "env", m[1], KindBoundaryRef, WeightBoundaryEdge, ln))
				}
			}
		}
	}
	return out
}

func extractSQLFileRefs(text string) []SymRefRow {
	return extractSQLStatementRefs(text, "<sql>", 1)
}

func extractCodeSQLStringRefs(clean string, isPy bool) []SymRefRow {
	var out []SymRefRow
	prevOff, curLine := 0, 1
	for _, loc := range codeStrLitRe.FindAllStringSubmatchIndex(clean, -1) {
		curLine += strings.Count(clean[prevOff:loc[0]], "\n")
		prevOff = loc[0]
		lit, groupIdx := "", 0
		for g := 2; g+1 < len(loc); g += 2 {
			if loc[g] >= 0 {
				lit, groupIdx = clean[loc[g]:loc[g+1]], g/2
				break
			}
		}
		if lit == "" || (isPy && groupIdx == 3) || !looksLikeSQLStatement(lit) {
			continue
		}
		out = append(out, extractSQLStatementRefs(lit, "<module>", curLine)...)
	}
	return out
}

func looksLikeSQLStatement(s string) bool {
	if sqlCreateTblBodyRe.MatchString(s) || sqlInsertBodyRe.MatchString(s) || sqlUpdateBodyRe.MatchString(s) {
		return true
	}
	if sqlDeleteWhereRe.MatchString(s) || sqlDeleteSemiRe.MatchString(s) {
		return true
	}
	return sqlSelectCueRe.MatchString(s) && sqlStrongClauseR.MatchString(s)
}

func extractSQLStatementRefs(stmt, fromSym string, baseLine int) []SymRefRow {
	clean := stripSQLComments(stmt)
	ctes := collectSQLCTEs(clean)
	out := appendSQLTableMatches(nil, clean, sqlCreateTblRe, fromSym, KindBoundaryDef, baseLine, ctes)
	for _, re := range []*regexp.Regexp{sqlInsertIntoRe, sqlUpdateTblRe, sqlDeleteFromRe, sqlFromTblRe, sqlJoinTblRe} {
		out = appendSQLTableMatches(out, clean, re, fromSym, KindBoundaryRef, baseLine, ctes)
	}
	return out
}

func collectSQLCTEs(clean string) map[string]bool {
	out := map[string]bool{}
	for _, m := range sqlCTERe.FindAllStringSubmatch(clean, -1) {
		out[strings.ToLower(m[1])] = true
	}
	return out
}

func appendSQLTableMatches(out []SymRefRow, clean string, re *regexp.Regexp, fromSym, kind string, baseLine int, ctes map[string]bool) []SymRefRow {
	prevOff, curLine := 0, baseLine
	for _, loc := range re.FindAllStringSubmatchIndex(clean, -1) {
		if len(loc) < 4 || loc[2] < 0 {
			continue
		}
		curLine += strings.Count(clean[prevOff:loc[0]], "\n")
		prevOff = loc[0]
		if tbl, ok := normalizeSQLTableName(clean[loc[2]:loc[3]], ctes); ok {
			out = append(out, newBoundaryRef(fromSym, "table", tbl, kind, WeightBoundaryEdge, curLine))
		}
	}
	return out
}

func normalizeSQLTableName(raw string, ctes map[string]bool) (string, bool) {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndexByte(s, '.'); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.Trim(s, "\"`[]")
	s = strings.ToLower(s)
	if len(s) < 2 || sqlTableNoise[s] || ctes[s] {
		return "", false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return "", false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return "", false
		}
	}
	return s, true
}

type commentStripLexer struct {
	lineChar        byte
	quotes          string
	keepQuoted      bool
	quote           byte
	inLine, inBlock bool
}

func stripCommentsWithLexer(text string, lex commentStripLexer) string {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		i = lex.step(text, i, &b)
	}
	return b.String()
}

func (l *commentStripLexer) step(text string, i int, b *strings.Builder) int {
	c := text[i]
	if l.inLine {
		if c == '\n' {
			l.inLine = false
			b.WriteByte('\n')
		}
		return i
	}
	if l.inBlock {
		if c == '*' && i+1 < len(text) && text[i+1] == '/' {
			l.inBlock = false
			return i + 1
		}
		if c == '\n' {
			b.WriteByte('\n')
		}
		return i
	}
	if l.quote != 0 {
		return l.stepQuote(text, i, b)
	}
	return l.stepCode(text, i, b)
}

func (l *commentStripLexer) stepQuote(text string, i int, b *strings.Builder) int {
	c := text[i]
	if l.keepQuoted {
		b.WriteByte(c)
		if c == '\\' && i+1 < len(text) {
			b.WriteByte(text[i+1])
			return i + 1
		}
	} else if c == '\n' {
		b.WriteByte('\n')
	}
	if c == l.quote {
		l.quote = 0
	}
	return i
}

func (l *commentStripLexer) stepCode(text string, i int, b *strings.Builder) int {
	c := text[i]
	if i+1 < len(text) && c == l.lineChar && text[i+1] == l.lineChar {
		l.inLine = true
		return i + 1
	}
	if i+1 < len(text) && c == '/' && text[i+1] == '*' {
		l.inBlock = true
		return i + 1
	}
	if strings.IndexByte(l.quotes, c) >= 0 {
		l.quote = c
		if l.keepQuoted {
			b.WriteByte(c)
		} else {
			b.WriteByte(' ')
		}
		return i
	}
	b.WriteByte(c)
	return i
}

func stripCStyleComments(text string) string {
	return stripCommentsWithLexer(text, commentStripLexer{lineChar: '/', quotes: "'\"`", keepQuoted: true})
}

func stripSQLComments(text string) string {
	return stripCommentsWithLexer(text, commentStripLexer{lineChar: '-', quotes: "'", keepQuoted: false})
}

// stripPyCommentsAndDocstrings removes Python # comments and standalone
// triple-quoted docstrings while preserving line numbers.
func stripPyCommentsAndDocstrings(text string) string {
	lines := SplitLines(text)
	out := make([]string, len(lines))
	triple := ""
	for i, raw := range lines {
		if triple != "" {
			if strings.Contains(raw, triple) {
				triple = ""
			}
			continue
		}
		if delim, rest, ok := pyTripleDocstringDelim(strings.TrimSpace(raw)); ok {
			if !strings.Contains(rest, delim) {
				triple = delim
			}
			continue
		}
		out[i] = stripPyComment(raw)
	}
	return strings.Join(out, "\n")
}

func pyTripleDocstringDelim(trim string) (string, string, bool) {
	i := 0
	for i < len(trim) && i < 2 && strings.IndexByte("rRfFbBuU", trim[i]) >= 0 {
		i++
	}
	s := trim[i:]
	if strings.HasPrefix(s, `"""`) || strings.HasPrefix(s, `'''`) {
		return s[:3], s[3:], true
	}
	return "", "", false
}
