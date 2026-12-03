package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

type delayedEvalTriggers struct {
	hasArithVar    bool
	hasIntAttr     bool
	hasPromptXform bool
}

func (t delayedEvalTriggers) any() bool {
	return t.hasArithVar || t.hasIntAttr || t.hasPromptXform
}

// inspectDelayedEvalMode catches indirect or delayed Bash evaluations across a
// command tree: declare/typeset/local -i, (( ... )), $(( ... )), let, and
// ${var@P} prompt transformations paired with quoted assignments such as
// y='$(...)'; z="a[$y]"; (( z )) or x='$(...)'; : ${x@P}.
func inspectDelayedEvalMode(cmd string, segs []ShellSegment, depth int, inheritedSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	if strings.IndexByte(cmd, '=') < 0 {
		return "", false
	}
	triggers := delayedEvalTriggers{}
	triggers.hasArithVar, triggers.hasPromptXform = scanDelayedEvalSyntaxMode(cmd, 0, allowCRLFCont)
	rhsList := collectDelayedEvalSegments(segs, &triggers, allowCRLFCont)
	if !triggers.any() || len(rhsList) == 0 {
		return "", false
	}
	return inspectDelayedEvalRHSList(rhsList, triggers, depth, inheritedSep, exportedPrompt, allowCRLFCont)
}

func collectDelayedEvalSegments(segs []ShellSegment, triggers *delayedEvalTriggers, allowCRLFCont bool) []string {
	var rhsList []string
	for _, seg := range segs {
		rawSeg, _ := stripSegmentCaseArm(seg.Text, false, allowCRLFCont)
		toks, tokExp, _, redirUnparsed, stripRedirs := tokenizeSegmentForGuardWithExpMode(rawSeg, allowCRLFCont)
		if redirUnparsed && len(toks) == 0 {
			toks, _ = tokenizeGuardShellSegmentMode(rawSeg, allowCRLFCont)
			tokExp, stripRedirs = nil, true
		}
		if len(toks) == 0 {
			continue
		}
		ur := unwrapSegmentCommandMode(toks, tokExp, rawSeg, stripRedirs, allowCRLFCont)
		recordDelayedEvalTriggerCmd(ur, triggers)
		rhsList = appendDelayedEvalAssigns(rhsList, ur)
	}
	return rhsList
}

func recordDelayedEvalTriggerCmd(ur unwrapResult, triggers *delayedEvalTriggers) {
	switch ur.cmd {
	case "let":
		triggers.hasArithVar = true
	case "declare", "typeset", "local":
		if hasIntDeclareFlag(ur.rest) {
			triggers.hasIntAttr = true
		}
	}
}

func hasIntDeclareFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if len(a) > 1 && a[0] == '-' && strings.IndexByte(a, '=') < 0 && strings.ContainsRune(a[1:], 'i') {
			return true
		}
	}
	return false
}

func appendDelayedEvalAssigns(dst []string, ur unwrapResult) []string {
	dst = appendSplitAssignRHS(dst, ur.assignToks)
	dst = appendSplitAssignRHS(dst, ur.exportArgs)
	switch ur.cmd {
	case "declare", "typeset", "local", "readonly":
		dst = appendSplitAssignRHS(dst, ur.rest)
	}
	return dst
}

func appendSplitAssignRHS(dst, toks []string) []string {
	for _, tok := range toks {
		if strings.HasPrefix(tok, "-") && strings.IndexByte(tok, '=') < 0 {
			continue
		}
		if rhs, ok := splitAssignRHS(tok); ok && strings.ContainsAny(rhs, "$`") {
			dst = append(dst, rhs)
		}
	}
	return dst
}

func inspectDelayedEvalRHSList(rhsList []string, triggers delayedEvalTriggers, depth int, inheritedSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	needGuard, hasIndirectDollar := false, false
	for _, rhs := range rhsList {
		if hasBareOrVarDollar(rhs) {
			hasIndirectDollar = true
		}
		var subs []string
		_, u := scanArithExpansionsMode(rhs, depth+1, allowCRLFCont, &subs)
		if u {
			hasIndirectDollar = true
		}
		reason, subGuard := inspectBashSubshells(subs, depth, inheritedSep, exportedPrompt, false)
		if reason != "" {
			return reason, false
		}
		needGuard = needGuard || subGuard
	}
	if IsRelaySession() {
		if triggers.hasPromptXform {
			return "[RELAY_GUARD] prompt transformation (@P) denied during fyr relay session (fail-closed)", false
		}
		if triggers.hasArithVar || (triggers.hasIntAttr && hasIndirectDollar) {
			return "[RELAY_GUARD] indirect delayed arithmetic evaluation denied during fyr relay session (fail-closed)", false
		}
	}
	return "", needGuard
}

func hasBareOrVarDollar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '(' {
			end, u := scanDollarParenAtomMode(s, i+2, 0, true)
			if u {
				return true
			}
			i = end - 1
			continue
		}
		return true
	}
	return false
}

func scanDelayedEvalSyntaxMode(cmd string, depth int, allowCRLFCont bool) (bool, bool) {
	if depth >= maxGuardBraceDepth {
		return false, false
	}
	var q byte
	hasArithVar, hasPromptXform := false, false
	for i := 0; i < len(cmd); i++ {
		if q != 0 {
			next, nextQ, aVar, pXform := stepDelayedEvalQuoted(cmd, i, q, depth, allowCRLFCont)
			hasArithVar, hasPromptXform = hasArithVar || aVar, hasPromptXform || pXform
			i, q = next, nextQ
			continue
		}
		next, nextQ, aVar, pXform := stepDelayedEvalUnquoted(cmd, i, depth, allowCRLFCont)
		hasArithVar, hasPromptXform = hasArithVar || aVar, hasPromptXform || pXform
		i, q = next, nextQ
	}
	return hasArithVar, hasPromptXform
}

func stepDelayedEvalQuoted(cmd string, i int, q byte, depth int, allowCRLFCont bool) (int, byte, bool, bool) {
	if q == '$' {
		next, nextQ, _ := advanceAnsiCQuote(cmd, i)
		return next, nextQ, false, false
	}
	if q == '\'' {
		if cmd[i] == '\'' {
			return i, 0, false, false
		}
		return i, q, false, false
	}
	switch cmd[i] {
	case '\\':
		if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
			return next, q, false, false
		}
		return min(i+1, len(cmd)-1), q, false, false
	case '"':
		return i, 0, false, false
	case '$':
		next, aVar, pXform := stepDelayedEvalDollar(cmd, i, true, depth, allowCRLFCont)
		return next, q, aVar, pXform
	default:
		return i, q, false, false
	}
}

func stepDelayedEvalUnquoted(cmd string, i, depth int, allowCRLFCont bool) (int, byte, bool, bool) {
	switch cmd[i] {
	case '\\':
		if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
			return next, 0, false, false
		}
		return min(i+1, len(cmd)-1), 0, false, false
	case '\'', '"':
		return i, cmd[i], false, false
	case '#':
		if i == 0 || isShellCommentBoundary(cmd[i-1]) {
			return readledger.SkipLineComment(cmd, i), 0, false, false
		}
	case '(':
		if end, aVar, ok := matchArithCompoundAt(cmd, i, depth, allowCRLFCont); ok {
			return end - 1, 0, aVar, false
		}
	case '$':
		if j := skipGuardLineConts(cmd, i+1, allowCRLFCont); j < len(cmd) && cmd[j] == '\'' {
			return j, '$', false, false
		}
		next, aVar, pXform := stepDelayedEvalDollar(cmd, i, false, depth, allowCRLFCont)
		return next, 0, aVar, pXform
	}
	return i, 0, false, false
}

func matchArithCompoundAt(cmd string, i, depth int, allowCRLFCont bool) (int, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '(' {
		return 0, false, false
	}
	end, innerEnd, isArith, _ := scanArithParenAtomMode(cmd, j+1, depth+1, allowCRLFCont)
	if !isArith {
		return 0, false, false
	}
	return end, hasArithIdent(cmd[j+1 : innerEnd]), true
}

func stepDelayedEvalDollar(cmd string, i int, inDQ bool, depth int, allowCRLFCont bool) (int, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) {
		return i, false, false
	}
	if cmd[j] == '(' {
		if end, aVar, ok := matchArithCompoundAt(cmd, j, depth, allowCRLFCont); ok {
			return end - 1, aVar, false
		}
		return i, false, false
	}
	if cmd[j] == '{' {
		return scanDelayedEvalBraceParam(cmd, j+1, inDQ, depth, allowCRLFCont)
	}
	return i, false, false
}

func scanDelayedEvalBraceParam(cmd string, pos int, inDQ bool, depth int, allowCRLFCont bool) (int, bool, bool) {
	pXform := hasBracePromptTransformAt(cmd, pos, allowCRLFCont)
	var end int
	if inDQ {
		end, _, _ = scanGuardDoubleQuotedBraceParamMode(cmd, pos, depth+1, allowCRLFCont, nil)
	} else {
		end, _, _ = scanGuardUnquotedBraceParamMode(cmd, pos, depth+1, allowCRLFCont, nil)
	}
	bodyEnd := end
	if bodyEnd > pos && cmd[bodyEnd-1] == '}' {
		bodyEnd--
	}
	aVar := false
	if bodyEnd > pos {
		inner := cmd[pos:bodyEnd]
		if strings.Contains(inner, "@P") || strings.Contains(inner, "((") {
			iVar, iXform := scanDelayedEvalSyntaxMode(inner, depth+1, allowCRLFCont)
			aVar, pXform = aVar || iVar, pXform || iXform
		}
	}
	return end - 1, aVar, pXform
}

func hasBracePromptTransformAt(cmd string, pos int, allowCRLFCont bool) bool {
	i, afterSub := pos, false
	if subStart, ok := detectBraceSubscriptStart(cmd, pos, allowCRLFCont); ok {
		i, _, _ = scanGuardBraceSubscriptMode(cmd, subStart+1, 0, false, true, allowCRLFCont, nil)
		afterSub = true
	}
	return isBracePromptTransform(cmd, i, afterSub, allowCRLFCont)
}

func hasArithIdent(body string) bool {
	for i := 0; i < len(body); i++ {
		if !isIdentStartByte(body[i]) {
			continue
		}
		if i > 0 && (isIdentPartByte(body[i-1]) || (body[i-1] >= '0' && body[i-1] <= '9')) {
			continue
		}
		return true
	}
	return false
}

func isDoubleBracketBinaryLHS(cmdExp tokenExpandInfo, rest []string) bool {
	if cmdExp.hasUnquoted || len(rest) < 2 {
		return false
	}
	switch rest[0] {
	case "==", "=", "!=", "=~", "<", ">", "-eq", "-ne", "-lt", "-le", "-gt", "-ge", "-nt", "-ot", "-ef":
		return true
	default:
		return false
	}
}

func hasRawDoubleBracketKeyword(rawSeg string, allowCRLFCont bool) bool {
	for i := 0; i < len(rawSeg); {
		i = skipRawCompoundPrefixSpace(rawSeg, i, allowCRLFCont)
		if i >= len(rawSeg) {
			return false
		}
		if rawSeg[i] == '(' || rawSeg[i] == '{' {
			i++
			continue
		}
		if isRawDoubleBracketTokenAt(rawSeg, i, allowCRLFCont) {
			return true
		}
		next, ok := skipRawDBLeadingPrefix(rawSeg, i, allowCRLFCont)
		if !ok {
			return false
		}
		i = next
	}
	return false
}

func isRawDoubleBracketTokenAt(s string, i int, allowCRLFCont bool) bool {
	if s[i] != '[' {
		return false
	}
	j := skipGuardLineConts(s, i+1, allowCRLFCont)
	if j >= len(s) || s[j] != '[' {
		return false
	}
	after := skipGuardLineConts(s, j+1, allowCRLFCont)
	return after >= len(s) || strings.ContainsRune(" \t\r\n(", rune(s[after]))
}

func skipRawDBLeadingPrefix(s string, i int, allowCRLFCont bool) (int, bool) {
	wEnd := scanRawDBKeywordWord(s, i)
	if wEnd <= i {
		return 0, false
	}
	w := s[i:wEnd]
	if isLeadingCommandKeyword(w) || w == "time" || w == "-p" {
		return wEnd, true
	}
	if w == "function" {
		return skipRawDBFuncAfterKeyword(s, wEnd, allowCRLFCont)
	}
	if isValidShellIdent(w) {
		return skipRawDBOptionalParens(s, wEnd, allowCRLFCont)
	}
	return 0, false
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
	if isLeadingCommandKeyword(w) || w == "time" || w == "-p" {
		return wEnd, "", false
	}
	if w == "function" {
		if next, ok := skipRawDBFuncAfterKeyword(rawSeg, wEnd, allowCRLFCont); ok {
			return next, strings.TrimSpace(rawSeg[next:]), true
		}
		return 0, "", true
	}
	if isValidShellIdent(w) {
		if next, ok := skipRawDBOptionalParens(rawSeg, wEnd, allowCRLFCont); ok {
			return next, strings.TrimSpace(rawSeg[next:]), true
		}
	}
	return 0, "", true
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
	if wEnd <= i || !isValidShellIdent(s[i:wEnd]) {
		return 0, false
	}
	if next, ok := skipRawDBOptionalParens(s, wEnd, allowCRLFCont); ok {
		return next, true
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
