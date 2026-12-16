package guard

import "strings"

func isDoubleBracketContSep(sep string) bool {
	return sep == "&&" || sep == "||" || sep == "\n"
}

func isDoubleBracketBinaryLHS(cmdExp tokenExpandInfo, rest []string, stripRedirs bool) bool {
	if cmdExp.hasUnquoted || len(rest) < 2 {
		return false
	}
	switch rest[0] {
	case "==", "=", "!=", "=~", "<", ">", "-eq", "-ne", "-lt", "-le", "-gt", "-ge", "-nt", "-ot", "-ef":
		return isValidDBBinaryTail(rest[2:], stripRedirs)
	default:
		return false
	}
}

func isValidDBBinaryTail(tail []string, stripRedirs bool) bool {
	sawClose := false
	for len(tail) > 0 {
		if stripRedirs {
			next, skipped, _, unparsed := skipLeadingRedirectToken(tail)
			if unparsed {
				return false
			}
			if skipped {
				tail = next
				continue
			}
		}
		t := strings.Trim(tail[0], ")")
		if t == "]]" && !sawClose {
			sawClose = true
		} else if t != "" {
			return false
		}
		tail = tail[1:]
	}
	return true
}

func hasRawDoubleBracketKeyword(rawSeg string, allowCRLFCont bool) (int, bool) {
	for i := 0; i < len(rawSeg); {
		i = skipRawCompoundPrefixSpace(rawSeg, i, allowCRLFCont)
		if i >= len(rawSeg) {
			return 0, false
		}
		if rawSeg[i] == '(' || rawSeg[i] == '{' {
			i++
			continue
		}
		if afterIdx, ok := isRawDoubleBracketTokenAt(rawSeg, i, allowCRLFCont); ok {
			return afterIdx, true
		}
		next, ok := skipRawDBLeadingPrefix(rawSeg, i, allowCRLFCont)
		if !ok {
			return 0, false
		}
		i = next
	}
	return 0, false
}

func isRawDoubleBracketTokenAt(s string, i int, allowCRLFCont bool) (int, bool) {
	if s[i] != '[' {
		return 0, false
	}
	j := skipGuardLineConts(s, i+1, allowCRLFCont)
	if j >= len(s) || s[j] != '[' {
		return 0, false
	}
	after := skipGuardLineConts(s, j+1, allowCRLFCont)
	if after >= len(s) || strings.ContainsRune(" \t\r\n(", rune(s[after])) {
		return j + 1, true
	}
	return 0, false
}

func skipRawDBLeadingPrefix(s string, i int, allowCRLFCont bool) (int, bool) {
	wEnd := scanRawDBKeywordWord(s, i)
	if wEnd <= i {
		return 0, false
	}
	w := s[i:wEnd]
	if isLeadingCommandKeyword(w) || w == "time" {
		return wEnd, true
	}
	if w == "-p" || w == "--" {
		if next, ok := skipRawDBOptionalParens(s, wEnd, allowCRLFCont); ok {
			return next, true
		}
		return wEnd, true
	}
	if w == "coproc" {
		return skipRawCoprocHeader(s, wEnd, allowCRLFCont)
	}
	if w == "function" {
		return skipRawDBFuncAfterKeyword(s, wEnd, allowCRLFCont)
	}
	if isRawFuncNameWord(w) {
		return skipRawDBOptionalParens(s, wEnd, allowCRLFCont)
	}
	return 0, false
}

func skipRawCoprocHeader(s string, pos int, allowCRLFCont bool) (int, bool) {
	i := skipRawCompoundPrefixSpace(s, pos, allowCRLFCont)
	if i >= len(s) {
		return pos, true
	}
	nameEnd := scanRawDBKeywordWord(s, i)
	if nameEnd > i && isValidShellIdent(s[i:nameEnd]) {
		afterName := skipRawCompoundPrefixSpace(s, nameEnd, allowCRLFCont)
		if startsRawCompoundCommand(s, afterName, allowCRLFCont) {
			return afterName, true
		}
	}
	return pos, true
}

func startsRawCompoundCommand(s string, i int, allowCRLFCont bool) bool {
	if i >= len(s) {
		return false
	}
	if s[i] == '{' || s[i] == '(' {
		return true
	}
	if _, ok := isRawDoubleBracketTokenAt(s, i, allowCRLFCont); ok {
		return true
	}
	wEnd := scanRawDBKeywordWord(s, i)
	return wEnd > i && startsCompoundCommand(s[i:wEnd])
}

func advanceRawPastCoproc(rawSeg string, allowCRLFCont bool) string {
	for i := 0; i < len(rawSeg); {
		i = skipRawCompoundPrefixSpace(rawSeg, i, allowCRLFCont)
		if i >= len(rawSeg) {
			return ""
		}
		if rawSeg[i] == '(' || rawSeg[i] == '{' {
			i++
			continue
		}
		wEnd := scanRawDBKeywordWord(rawSeg, i)
		if wEnd <= i {
			return ""
		}
		w := rawSeg[i:wEnd]
		if w == "coproc" {
			next, _ := skipRawCoprocHeader(rawSeg, wEnd, allowCRLFCont)
			return strings.TrimSpace(rawSeg[next:])
		}
		if isLeadingCommandKeyword(w) || w == "time" || w == "-p" || w == "--" {
			i = wEnd
			continue
		}
		return ""
	}
	return ""
}

func advanceRawPastFuncHeader(rawSeg string, allowCRLFCont bool) string {
	for i := 0; i < len(rawSeg); {
		i = skipRawCompoundPrefixSpace(rawSeg, i, allowCRLFCont)
		if i >= len(rawSeg) {
			return ""
		}
		if rawSeg[i] == '(' || rawSeg[i] == '{' {
			i++
			continue
		}
		next, tail, done := stepRawFuncHeaderWord(rawSeg, i, allowCRLFCont)
		if done {
			return tail
		}
		i = next
	}
	return ""
}

func stepRawFuncHeaderWord(rawSeg string, i int, allowCRLFCont bool) (int, string, bool) {
	wEnd := scanRawDBKeywordWord(rawSeg, i)
	if wEnd <= i {
		return 0, "", true
	}
	w := rawSeg[i:wEnd]
	if isLeadingCommandKeyword(w) || w == "time" {
		return wEnd, "", false
	}
	if w == "-p" || w == "--" {
		if next, ok := skipRawDBOptionalParens(rawSeg, wEnd, allowCRLFCont); ok {
			return next, strings.TrimSpace(rawSeg[next:]), true
		}
		return wEnd, "", false
	}
	if w == "coproc" {
		next, _ := skipRawCoprocHeader(rawSeg, wEnd, allowCRLFCont)
		return next, "", false
	}
	if w == "function" {
		if next, ok := skipRawDBFuncAfterKeyword(rawSeg, wEnd, allowCRLFCont); ok {
			return next, strings.TrimSpace(rawSeg[next:]), true
		}
		return 0, "", true
	}
	if isRawFuncNameWord(w) {
		if next, ok := skipRawDBOptionalParens(rawSeg, wEnd, allowCRLFCont); ok {
			return next, strings.TrimSpace(rawSeg[next:]), true
		}
	}
	return 0, "", true
}

func isRawFuncNameWord(w string) bool {
	return w != "" && strings.IndexByte(w, '=') < 0
}

func scanRawDBKeywordWord(s string, i int) int {
	for i < len(s) && !strings.ContainsRune(" \t\r\n(){}<>&|;'\"\\", rune(s[i])) {
		i++
	}
	return i
}

func skipRawDBFuncAfterKeyword(s string, pos int, allowCRLFCont bool) (int, bool) {
	i := skipRawCompoundPrefixSpace(s, pos, allowCRLFCont)
	wEnd := scanRawDBKeywordWord(s, i)
	if wEnd <= i || !isRawFuncNameWord(s[i:wEnd]) {
		return 0, false
	}
	if next, ok := skipRawDBOptionalParens(s, wEnd, allowCRLFCont); ok {
		return next, true
	}
	if s[i:wEnd] == "--" {
		after := skipRawCompoundPrefixSpace(s, wEnd, allowCRLFCont)
		if !startsRawCompoundCommand(s, after, allowCRLFCont) {
			return 0, false
		}
	}
	return wEnd, true
}

func skipRawDBOptionalParens(s string, pos int, allowCRLFCont bool) (int, bool) {
	i := skipRawCompoundPrefixSpace(s, pos, allowCRLFCont)
	if i >= len(s) || s[i] != '(' {
		return 0, false
	}
	j := skipRawCompoundPrefixSpace(s, i+1, allowCRLFCont)
	if j >= len(s) || s[j] != ')' {
		return 0, false
	}
	return j + 1, true
}

func skipRawCompoundPrefixSpace(s string, i int, allowCRLFCont bool) int {
	for i < len(s) {
		if next, ok := skipGuardLineCont(s, i, allowCRLFCont); ok {
			i = next + 1
		} else if s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r' {
			i++
		} else {
			break
		}
	}
	return i
}

func hasUnquotedDoubleBracketClose(rawSeg string, startIdx int, allowCRLFCont bool) bool {
	var q byte
	parenDepth := 0
	for i := startIdx; i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(rawSeg, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		next, nextQ, found, stop := stepDBCloseUnquoted(rawSeg, i, &parenDepth, allowCRLFCont)
		if found {
			return true
		}
		if stop {
			return false
		}
		i, q = next, nextQ
	}
	return false
}

func stepDBCloseUnquoted(rawSeg string, i int, parenDepth *int, allowCRLFCont bool) (int, byte, bool, bool) {
	switch rawSeg[i] {
	case '#':
		if i == 0 || isShellCommentBoundary(rawSeg[i-1]) {
			if nl := strings.IndexByte(rawSeg[i:], '\n'); nl >= 0 {
				return i + nl, 0, false, false
			}
			return len(rawSeg), 0, false, true
		}
	case '(':
		*parenDepth++
		return i, 0, false, false
	case ')':
		if *parenDepth > 0 {
			*parenDepth--
		}
		return i, 0, false, false
	case ']':
		if *parenDepth == 0 && isDBCloseAt(rawSeg, i, allowCRLFCont) {
			return i, 0, true, false
		}
	}
	next, nextQ := stepRawBraceWordByte(rawSeg, i, allowCRLFCont)
	return next, nextQ, false, false
}

func isDBCloseAt(rawSeg string, i int, allowCRLFCont bool) bool {
	j := skipGuardLineConts(rawSeg, i+1, allowCRLFCont)
	return j < len(rawSeg) && rawSeg[j] == ']' && isDBCloseTokenBoundary(rawSeg, i, j, allowCRLFCont)
}

func isDBCloseTokenBoundary(s string, first, second int, allowCRLFCont bool) bool {
	if first > 0 && !strings.ContainsRune(" \t\r\n)", rune(s[first-1])) {
		return false
	}
	after := skipGuardLineConts(s, second+1, allowCRLFCont)
	if after >= len(s) || strings.ContainsRune(" \t\r\n<>)", rune(s[after])) {
		return true
	}
	_, _, isRedir := matchRedirectOpAtMode(s, after, allowCRLFCont)
	return isRedir
}

func (g bashGuardCtx) inspectDoubleBracketClause(toks []string, rawSeg string, depth int, chainSep string, exportedPrompt, allowCRLFCont bool) (string, bool, bool) {
	reason, subGuard := g.inspectBuiltinArraySubscripts("[[", toks, depth, chainSep, exportedPrompt, allowCRLFCont)
	if reason != "" {
		return reason, false, false
	}
	return "", subGuard, !hasUnquotedDoubleBracketClose(rawSeg, 0, allowCRLFCont)
}

func hasDBArithOp(toks []string, allowCRLFCont bool) bool {
	for i, tok := range toks {
		switch tok {
		case "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
			lhs, rhs := "", ""
			if i > 0 {
				lhs = toks[i-1]
			}
			if i+1 < len(toks) {
				rhs = toks[i+1]
			}
			if isArithSubscriptExpr(lhs, allowCRLFCont) || isArithSubscriptExpr(rhs, allowCRLFCont) {
				return true
			}
		}
	}
	return false
}

func hasDynamicVarNameBuiltin(cmd string, args []string, argsExp []tokenExpandInfo) bool {
	if len(args) == 0 || len(argsExp) == 0 {
		return false
	}
	switch cmd {
	case "[[":
		return hasDynamicTestMinusV(args, argsExp, false)
	case "test", "[":
		return hasDynamicTestMinusV(args, argsExp, true)
	case "printf":
		return hasDynamicPrintfVarTarget(args, argsExp)
	case "read":
		return hasDynamicReadTarget(args, argsExp)
	case "mapfile", "readarray":
		return hasDynamicMapfileTarget(args, argsExp)
	case "unset":
		return hasDynamicUnsetTarget(args, argsExp)
	case "declare", "typeset", "local", "export", "readonly":
		return hasDynamicDeclareLHS(args, argsExp)
	default:
		return false
	}
}

func hasDynamicTestMinusV(args []string, argsExp []tokenExpandInfo, allowDynOp bool) bool {
	for i := 0; i < len(args); i++ {
		if args[i] == "-v" && i+1 < len(args) && expandAt(argsExp, i+1).hasAny() {
			return true
		}
		if allowDynOp && isDynamicTestOpAt(args, argsExp, i) {
			return true
		}
	}
	return false
}

func isDynamicTestOpAt(args []string, argsExp []tokenExpandInfo, i int) bool {
	exp := expandAt(argsExp, i)
	if !exp.hasAny() {
		return false
	}
	if len(args[i]) > 1 && args[i][0] == '-' {
		return true
	}
	if i > 0 && isStaticUnaryTestFlag(args[i-1], expandAt(argsExp, i-1)) {
		return false
	}
	if i+1 < len(args) && !isTestBinaryOp(args[i+1]) {
		return true
	}
	if exp.hasUnquoted && (i+1 == len(args) || args[i+1] == "]") {
		return !(i > 0 && isTestCompareOp(args[i-1]))
	}
	return false
}

func isStaticUnaryTestFlag(tok string, exp tokenExpandInfo) bool {
	return len(tok) == 2 && tok[0] == '-' && !exp.hasAny() && tok[1] != 'v' && tok[1] != 'a' && tok[1] != 'o'
}

func isTestBinaryOp(tok string) bool {
	return tok == "-a" || tok == "-o" || tok == "]" || isTestCompareOp(tok)
}

func isTestCompareOp(tok string) bool {
	switch tok {
	case "=", "==", "!=", "<", ">",
		"-eq", "-ne", "-lt", "-le", "-gt", "-ge",
		"-nt", "-ot", "-ef":
		return true
	default:
		return false
	}
}

func hasDynamicPrintfVarTarget(args []string, argsExp []tokenExpandInfo) bool {
	for i := 0; i < len(args); i++ {
		nextI, hit, stop := stepPrintfOptTarget(args, argsExp, i)
		if hit {
			return true
		}
		if stop {
			return false
		}
		i = nextI
	}
	return false
}

func stepPrintfOptTarget(args []string, argsExp []tokenExpandInfo, i int) (int, bool, bool) {
	a := args[i]
	if a == "--" {
		return i, false, true
	}
	if a == "-v" && i+1 < len(args) {
		return i + 1, expandAt(argsExp, i+1).hasAny(), false
	}
	if strings.HasPrefix(a, "-v") && len(a) > 2 {
		return i, expandAt(argsExp, i).hasAny(), false
	}
	exp := expandAt(argsExp, i)
	if strings.HasPrefix(a, "-") && exp.hasAny() {
		return i, true, true
	}
	return i, exp.hasUnquoted || (i+1 < len(args) && exp.hasAny()), true
}

func hasDynamicReadTarget(args []string, argsExp []tokenExpandInfo) bool {
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if len(a) < 2 || a[0] != '-' || strings.HasPrefix(a, "--") {
			break
		}
		nextI, dyn := stepReadFlagArg(args, argsExp, i)
		if dyn {
			return true
		}
		i = nextI
	}
	return hasAnyExpand(tailExpand(argsExp, len(args), len(args)-i))
}

func stepReadFlagArg(args []string, argsExp []tokenExpandInfo, i int) (int, bool) {
	a := args[i]
	hitA, skipVal := scanGitShortCluster(a[1:], "a", "dinNptu", "")
	if !hitA {
		if skipVal {
			return i + 1, false
		}
		return i, false
	}
	if strings.HasSuffix(a, "a") && i+1 < len(args) {
		return i + 1, expandAt(argsExp, i+1).hasAny()
	}
	return i, expandAt(argsExp, i).hasAny()
}

func hasDynamicMapfileTarget(args []string, argsExp []tokenExpandInfo) bool {
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if len(a) < 2 || a[0] != '-' || strings.HasPrefix(a, "--") {
			break
		}
		if _, skipVal := scanGitShortCluster(a[1:], "", "dnOsuCc", ""); skipVal {
			i++
		}
	}
	return hasAnyExpand(tailExpand(argsExp, len(args), len(args)-i))
}

func hasDynamicUnsetTarget(args []string, argsExp []tokenExpandInfo) bool {
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if len(a) < 2 || a[0] != '-' || strings.HasPrefix(a, "--") {
			break
		}
	}
	return hasAnyExpand(tailExpand(argsExp, len(args), len(args)-i))
}

func hasDynamicDeclareLHS(args []string, argsExp []tokenExpandInfo) bool {
	pastFlags, parenDepth := false, 0
	for i, a := range args {
		if parenDepth > 0 {
			parenDepth = advanceDeclareParenDepth(a, parenDepth)
			continue
		}
		if !pastFlags && isDeclareOptionToken(a) {
			if expandAt(argsExp, i).hasAny() {
				return true
			}
			pastFlags = a == "--"
			continue
		}
		pastFlags = true
		if hasExpandBeforeByte(a, expandAt(argsExp, i).firstExp, 0) {
			return true
		}
		parenDepth = startDeclareCompoundParenDepth(a)
	}
	return false
}

func isDeclareOptionToken(a string) bool {
	return a == "--" || (len(a) > 1 && (a[0] == '-' || a[0] == '+') && strings.IndexByte(a, '=') < 0)
}

func advanceDeclareParenDepth(tok string, depth int) int {
	nextDepth, _, closed := scanTokenParenClose(tok, 0, depth)
	if closed {
		return 0
	}
	return nextDepth
}

func startDeclareCompoundParenDepth(tok string) int {
	if !isCompoundArrayAssignStart(tok) {
		return 0
	}
	openPos := strings.IndexByte(tok, '(')
	if openPos < 0 {
		return 0
	}
	nextDepth, _, closed := scanTokenParenClose(tok, openPos+1, 1)
	if closed {
		return 0
	}
	return nextDepth
}
