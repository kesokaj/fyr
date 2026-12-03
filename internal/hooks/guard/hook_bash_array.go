package guard

import "strings"

func (ctx expandScanCtx) scanCompoundArrayLiteral(cmd string, start int) (int, byte, bool, bool, bool) {
	if ctx.depth+1 >= maxGuardBraceDepth {
		return len(cmd), 1, false, true, true
	}
	hasExp, unparsed, prev, q := false, false, byte('('), byte(0)
	for k := start; k < len(cmd); k++ {
		if q != 0 {
			var exp, u bool
			k, q, prev, exp, u = ctx.stepQuoted(cmd, k, q, prev)
			hasExp, unparsed = hasExp || exp, unparsed || u
			continue
		}
		next, nextQ, nextPrev, exp, u, done := ctx.stepCompoundArrayUnquoted(cmd, k, prev)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, nextPrev, hasExp, unparsed, true
		}
		k, q, prev = next, nextQ, nextPrev
	}
	return len(cmd), 1, hasExp, true, true
}

func (ctx expandScanCtx) stepCompoundArrayUnquoted(cmd string, k int, prev byte) (int, byte, byte, bool, bool, bool) {
	ch := cmd[k]
	if ch == ')' {
		return k + 1, 0, ')', false, false, true
	}
	if ch == '\\' {
		next, nextPrev := stepExpandBackslash(cmd, k, prev, ctx.allowCRLFCont)
		return next, 0, nextPrev, false, false, false
	}
	if next, q, nextPrev, ok := stepExpandQuoteOrComment(cmd, k, prev, ctx.allowCRLFCont); ok {
		return next, q, nextPrev, false, false, false
	}
	if ch == '[' && isArrayAssignBoundary(prev) {
		if next, exp, u, ok := ctx.tryScanCompoundArraySubscript(cmd, k); ok {
			return next, 0, '[', exp, u, false
		}
	}
	if next, nextPrev, exp, u, ok := ctx.captureUnquotedSub(cmd, k, prev); ok {
		return next - 1, 0, nextPrev, exp, u, false
	}
	return k, 0, ch, false, false, false
}

func (ctx expandScanCtx) tryScanCompoundArraySubscript(cmd string, k int) (int, bool, bool, bool) {
	var subSubs []string
	end, subExp, subU := scanGuardBraceSubscriptMode(cmd, k+1, ctx.depth+1, false, false, ctx.allowCRLFCont, &subSubs)
	if end <= k+1 || end > len(cmd) || cmd[end-1] != ']' || !hasArrayAssignOpAt(cmd, end, ctx.allowCRLFCont) {
		return k, false, false, false
	}
	if ctx.subs != nil {
		*ctx.subs = mergeUniqueStrings(*ctx.subs, subSubs)
	}
	return k, subExp, subU, true
}

func isCompoundArrayAssignStart(t string) bool {
	eq := strings.IndexByte(t, '=')
	if eq <= 0 || eq+1 >= len(t) || t[eq+1] != '(' {
		return false
	}
	return isValidShellIdent(strings.TrimSuffix(t[:eq], "+"))
}

func (st *unwrapState) unwrapCompoundArrayPrefix() (bool, bool, bool) {
	if st.rawSeg != "" {
		handled, unparsed, isScalar := st.unwrapRawCompoundArrayPrefix()
		if isScalar || handled || unparsed {
			return handled, unparsed, isScalar
		}
		st.rawSeg, st.skippedAssigns = "", 0
		handled, unparsed = st.unwrapTokenizedCompoundArray()
		return handled, unparsed || IsRelaySession(), false
	}
	handled, unparsed := st.unwrapTokenizedCompoundArray()
	return handled, unparsed, false
}

func (st *unwrapState) unwrapRawCompoundArrayPrefix() (bool, bool, bool) {
	src := st.rawSeg
	if cleaned, _, _, redirU := stripRawSegmentRedirectsMode(src, st.allowCRLFCont); !redirU || strings.TrimSpace(cleaned) != "" {
		src = cleaned
	}
	openIdx, found, isScalar := findRawCompoundArrayOpen(src, st.skippedAssigns, st.allowCRLFCont)
	if isScalar {
		return false, false, true
	}
	if !found {
		return false, false, false
	}
	closeIdx, closed, hasUnqExp, u := scanRawCompoundArrayEndMode(src, openIdx+1, st.allowCRLFCont)
	if !closed || (IsRelaySession() && (u || hasUnqExp)) {
		return true, true, false
	}
	if inner := strings.TrimSpace(src[openIdx+1 : closeIdx]); inner != "" {
		elemToks, _ := tokenizeGuardShellSegmentMode(inner, st.allowCRLFCont)
		st.recordCompoundArrayElements(elemToks)
	}
	afterClose := advancePastAttachedWord(src, closeIdx+1, st.allowCRLFCont)
	tail := strings.TrimSpace(src[afterClose:])
	if tail == "" {
		st.toks, st.tokExp, st.rawSeg, st.skippedAssigns = nil, nil, "", 0
		return true, false, false
	}
	rem, remExp, _, rUnparsed, tailStrip, tailOv := tokenizeSegmentForGuardDetailedMode(tail, st.allowCRLFCont)
	st.toks, st.tokExp, st.rawSeg, st.skippedAssigns = rem, remExp, tail, 0
	st.braceOv = mergeBraceOverflow(st.braceOv, tailOv)
	st.stripRedirs = st.stripRedirs || tailStrip
	return true, rUnparsed && IsRelaySession(), false
}

func findRawCompoundArrayOpen(rawSeg string, skippedAssigns int, allowCRLFCont bool) (int, bool, bool) {
	for i := 0; i < len(rawSeg); {
		i = skipRawCompoundPrefixSpace(rawSeg, i, allowCRLFCont)
		if i >= len(rawSeg) {
			return -1, false, false
		}
		if rawSeg[i] == '(' || rawSeg[i] == '{' {
			i++
			continue
		}
		if opEnd, _, isOp := matchRedirectOpAtMode(rawSeg, i, allowCRLFCont); isOp {
			next, ok := consumeRawRedirectTargetMode(rawSeg, opEnd, allowCRLFCont)
			if !ok {
				return -1, false, false
			}
			i = next
			continue
		}
		next, openIdx, found, stop := stepRawCompoundPrefixWord(rawSeg, i, &skippedAssigns, allowCRLFCont)
		if found {
			return openIdx, true, false
		}
		if stop {
			return -1, false, openIdx == -2
		}
		i = next
	}
	return -1, false, false
}

func stepRawCompoundPrefixWord(rawSeg string, i int, skippedAssigns *int, allowCRLFCont bool) (int, int, bool, bool) {
	wEnd, ok := scanRawTargetWordMode(rawSeg, i, allowCRLFCont)
	if !ok || wEnd <= i {
		return i, -1, false, true
	}
	rawWord := rawSeg[i:wEnd]
	if wEnd < len(rawSeg) && rawSeg[wEnd] == '(' && isRawCompoundAssignLHS(rawWord, allowCRLFCont) {
		if *skippedAssigns == 0 {
			return wEnd, wEnd, true, true
		}
		closeIdx, closed, _, _ := scanRawCompoundArrayEndMode(rawSeg, wEnd+1, allowCRLFCont)
		if !closed {
			return i, -1, false, true
		}
		*skippedAssigns--
		return advancePastAttachedWord(rawSeg, closeIdx+1, allowCRLFCont), -1, false, false
	}
	if opEnd, _, isOp := matchRedirectOpAtMode(rawSeg, wEnd, allowCRLFCont); isOp {
		next, redirOK := consumeRawRedirectTargetMode(rawSeg, opEnd, allowCRLFCont)
		return next, -1, false, !redirOK
	}
	if isLeadingCommandKeyword(rawWord) || rawWord == "time" || rawWord == "-p" || rawWord == "--" {
		return wEnd, -1, false, false
	}
	if *skippedAssigns > 0 {
		*skippedAssigns--
		return wEnd, -1, false, false
	}
	if isRawQuotedScalarAssign(rawWord, allowCRLFCont) {
		return i, -2, false, true
	}
	return i, -1, false, true
}

func isRawQuotedScalarAssign(word string, allowCRLFCont bool) bool {
	eq := strings.IndexByte(word, '=')
	if eq <= 0 || eq+1 >= len(word) || word[eq+1] == '(' {
		return false
	}
	return isRawCompoundAssignLHS(word[:eq+1], allowCRLFCont)
}

func isRawCompoundAssignLHS(word string, allowCRLFCont bool) bool {
	var b strings.Builder
	for i := 0; i < len(word); i++ {
		if word[i] == '\\' {
			if next, ok := skipGuardLineCont(word, i, allowCRLFCont); ok {
				i = next
				continue
			}
			return false
		}
		b.WriteByte(word[i])
	}
	w := b.String()
	if !strings.HasSuffix(w, "=") {
		return false
	}
	return isValidShellIdent(strings.TrimSuffix(w[:len(w)-1], "+"))
}

func advancePastAttachedWord(s string, pos int, allowCRLFCont bool) int {
	if pos >= len(s) || strings.ContainsRune(" \t\r\n<>", rune(s[pos])) {
		return pos
	}
	if wEnd, ok := scanRawTargetWordMode(s, pos, allowCRLFCont); ok {
		return wEnd
	}
	return pos
}

func scanRawCompoundArrayEndMode(rawSeg string, start int, allowCRLFCont bool) (int, bool, bool, bool) {
	q, hasUnqExp, unparsed := byte(0), false, false
	for i := start; i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(rawSeg, i, q, 0, allowCRLFCont)
			unparsed, i, q = unparsed || u, next, nextQ
			continue
		}
		next, nextQ, exp, u, done, closed := stepRawCompoundArrayByte(rawSeg, i, start, allowCRLFCont)
		hasUnqExp, unparsed = hasUnqExp || exp, unparsed || u
		if done {
			return next, closed, hasUnqExp, unparsed
		}
		i, q = next, nextQ
	}
	return len(rawSeg), false, hasUnqExp, true
}

func stepRawCompoundArrayByte(rawSeg string, i, start int, allowCRLFCont bool) (int, byte, bool, bool, bool, bool) {
	switch ch := rawSeg[i]; ch {
	case ')':
		return i, 0, false, false, true, true
	case '(':
		end, u := scanBalancedParenAtomMode(rawSeg, i+1, 0, allowCRLFCont)
		return end - 1, 0, false, true || u, false, false
	case '\\':
		return stepRawCompoundArrayBackslash(rawSeg, i, allowCRLFCont), 0, false, false, false, false
	case '\'', '"':
		return i, ch, false, false, false, false
	case '`':
		end, u := scanBacktickAtomCheckedMode(rawSeg, i+1, allowCRLFCont)
		return end - 1, 0, true, u, false, false
	case '$':
		next, nextQ, exp, u := stepRawCompoundArrayDollar(rawSeg, i, allowCRLFCont)
		return next, nextQ, exp, u, false, false
	default:
		return stepRawCompoundArrayOther(rawSeg, i, start, ch, allowCRLFCont)
	}
}

func stepRawCompoundArrayBackslash(rawSeg string, i int, allowCRLFCont bool) int {
	if next, ok := skipGuardLineCont(rawSeg, i, allowCRLFCont); ok {
		return next
	}
	return min(i+1, len(rawSeg)-1)
}

func stepRawCompoundArrayOther(rawSeg string, i, start int, ch byte, allowCRLFCont bool) (int, byte, bool, bool, bool, bool) {
	if ch == '#' && (i == start || rawSeg[i-1] == ' ' || rawSeg[i-1] == '\t' || rawSeg[i-1] == '\n' || rawSeg[i-1] == '\r') {
		if nl := strings.IndexByte(rawSeg[i:], '\n'); nl >= 0 {
			return i + nl, 0, false, false, false, false
		}
		return len(rawSeg), 0, false, true, true, false
	}
	if ch == '<' || ch == '>' {
		if j := skipGuardLineConts(rawSeg, i+1, allowCRLFCont); j < len(rawSeg) && rawSeg[j] == '(' {
			end, u := scanBalancedParenAtomMode(rawSeg, j+1, 0, allowCRLFCont)
			return end - 1, 0, true, u, false, false
		}
	}
	if isExtglobPrefixByte(ch) {
		if j := skipGuardLineConts(rawSeg, i+1, allowCRLFCont); j < len(rawSeg) && rawSeg[j] == '(' {
			end, u := scanBalancedParenAtomMode(rawSeg, j+1, 0, allowCRLFCont)
			return end - 1, 0, false, u, false, false
		}
	}
	return i, 0, false, false, false, false
}

func stepRawCompoundArrayDollar(rawSeg string, i int, allowCRLFCont bool) (int, byte, bool, bool) {
	j := skipGuardLineConts(rawSeg, i+1, allowCRLFCont)
	if j >= len(rawSeg) {
		return i, 0, false, false
	}
	switch rawSeg[j] {
	case '\'':
		return j, '$', false, false
	case '{':
		end, _, u := scanGuardUnquotedBraceParamMode(rawSeg, j+1, 0, allowCRLFCont, nil)
		return end - 1, 0, true, u
	case '(':
		end, u := scanDollarParenAtomMode(rawSeg, j+1, 0, allowCRLFCont)
		return end - 1, 0, true, u
	case '[':
		end, _, u := scanArithBracketAtomMode(rawSeg, j+1, 0, allowCRLFCont)
		return end - 1, 0, true, u
	default:
		return i, 0, isLiveShellDollarStart(rawSeg[j], false), false
	}
}

func (st *unwrapState) unwrapTokenizedCompoundArray() (bool, bool) {
	depth, hasUnqExp := 0, false
	for idx, tok := range st.toks {
		hasUnqExp = hasUnqExp || expandAt(st.tokExp, idx).hasUnquoted
		start := 0
		if idx == 0 {
			start = strings.IndexByte(tok, '=') + 1
		}
		var closePos int
		var closed bool
		depth, closePos, closed = scanTokenParenClose(tok, start, depth)
		if closed {
			if IsRelaySession() && hasUnqExp {
				return true, true
			}
			st.recordCompoundArrayElements(extractTokenizedCompoundElements(st.toks, idx, closePos))
			st.shiftBy(idx + 1)
			return true, false
		}
	}
	if !IsRelaySession() {
		st.assignToks = append(st.assignToks, st.toks[0])
		st.shiftBy(1)
		return true, false
	}
	return true, true
}

func extractTokenizedCompoundElements(toks []string, closeIdx, closePos int) []string {
	openPos := strings.IndexByte(toks[0], '(')
	if openPos < 0 {
		return nil
	}
	if closeIdx == 0 {
		if closePos > openPos+1 {
			return []string{toks[0][openPos+1 : closePos]}
		}
		return nil
	}
	elems := make([]string, 0, closeIdx+1)
	if head := toks[0][openPos+1:]; head != "" {
		elems = append(elems, head)
	}
	elems = append(elems, toks[1:closeIdx]...)
	if tail := toks[closeIdx][:closePos]; tail != "" {
		elems = append(elems, tail)
	}
	return elems
}

func (st *unwrapState) recordCompoundArrayElements(elems []string) {
	for _, elem := range elems {
		if elem == "" {
			continue
		}
		if key, val, ok := splitCompoundElementKeyVal(elem); ok {
			st.recordCompoundKeyVal(key, val)
			continue
		}
		st.assignToks = append(st.assignToks, "_="+elem)
	}
}

func (st *unwrapState) recordCompoundKeyVal(key, val string) {
	if key != "" {
		st.assignToks = append(st.assignToks, "["+key+"]=")
		if strings.IndexByte(key, '[') >= 0 || hasSubscriptExpansionSigil(key) {
			st.assignToks = append(st.assignToks, "_=["+key+"]")
		}
	}
	if val != "" {
		st.assignToks = append(st.assignToks, "_="+val)
	}
}

func hasDeclareShortFlag(args []string, flag rune) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if len(a) > 1 && a[0] == '-' && strings.IndexByte(a, '=') < 0 && strings.ContainsRune(a[1:], flag) {
			return true
		}
	}
	return false
}

func collectDeclareCompoundElems(args []string, allowCRLFCont bool) ([]string, []string) {
	var elems, scalars []string
	depth := 0
	for _, tok := range args {
		if depth > 0 {
			elems, depth = stepDeclareCompoundElem(elems, tok, depth)
			continue
		}
		if strings.HasPrefix(tok, "-") && strings.IndexByte(tok, '=') < 0 {
			continue
		}
		if isCompoundArrayAssignStart(tok) {
			elems, depth = startDeclareCompoundElem(elems, tok, allowCRLFCont)
			continue
		}
		scalars = appendDeclareScalarOperand(scalars, tok)
	}
	return elems, scalars
}

func stepDeclareCompoundElem(elems []string, tok string, depth int) ([]string, int) {
	nextDepth, closePos, closed := scanTokenParenClose(tok, 0, depth)
	if closed {
		if tail := tok[:closePos]; tail != "" {
			elems = append(elems, tail)
		}
		return elems, 0
	}
	if tok != "" {
		elems = append(elems, tok)
	}
	return elems, nextDepth
}

func startDeclareCompoundElem(elems []string, tok string, allowCRLFCont bool) ([]string, int) {
	openPos := strings.IndexByte(tok, '(')
	trimmedTok := strings.TrimSpace(tok)
	if len(trimmedTok) > openPos+1 && trimmedTok[len(trimmedTok)-1] == ')' {
		inner := trimmedTok[openPos+1 : len(trimmedTok)-1]
		return appendSplitCompoundChunk(elems, inner, allowCRLFCont), 0
	}
	nextDepth, closePos, closed := scanTokenParenClose(tok, openPos+1, 1)
	if closed {
		return appendSplitCompoundChunk(elems, tok[openPos+1:closePos], allowCRLFCont), 0
	}
	return appendSplitCompoundChunk(elems, tok[openPos+1:], allowCRLFCont), nextDepth
}

func appendSplitCompoundChunk(elems []string, chunk string, allowCRLFCont bool) []string {
	trimmed := strings.TrimSpace(chunk)
	if trimmed == "" {
		return elems
	}
	if parts, ok := tokenizeGuardShellSegmentMode(trimmed, allowCRLFCont); ok && len(parts) > 0 {
		return append(elems, parts...)
	}
	return append(elems, trimmed)
}

func appendDeclareScalarOperand(scalars []string, tok string) []string {
	if rhs, ok := splitAssignRHS(tok); ok && rhs != "" {
		return append(scalars, rhs)
	}
	if strings.ContainsAny(tok, "$`") {
		return append(scalars, tok)
	}
	return scalars
}

func hasDeclareCompoundSubscriptVar(args []string, allowCRLFCont bool) bool {
	elems, _ := collectDeclareCompoundElems(args, allowCRLFCont)
	for _, elem := range elems {
		if key, _, ok := splitCompoundElementKeyVal(elem); ok && isArithSubscriptExpr(key, allowCRLFCont) {
			return true
		}
	}
	return false
}

func appendDeclareOperands(dst, args []string, allowCRLFCont bool) []string {
	elems, scalars := collectDeclareCompoundElems(args, allowCRLFCont)
	dst = append(dst, scalars...)
	for _, elem := range elems {
		if _, val, ok := splitCompoundElementKeyVal(elem); ok {
			if val != "" {
				dst = append(dst, val)
			}
			continue
		}
		dst = append(dst, elem)
	}
	return dst
}

func splitCompoundElementKeyVal(elem string) (string, string, bool) {
	if len(elem) < 3 || elem[0] != '[' {
		return "", "", false
	}
	if idx := strings.Index(elem[1:], "]+="); idx >= 0 {
		return elem[1 : 1+idx], elem[1+idx+3:], true
	}
	if idx := strings.Index(elem[1:], "]="); idx >= 0 {
		return elem[1 : 1+idx], elem[1+idx+2:], true
	}
	return "", "", false
}

func scanTokenParenClose(tok string, start, depth int) (int, int, bool) {
	for k := start; k < len(tok); k++ {
		if tok[k] == '(' {
			depth++
		} else if tok[k] == ')' {
			if depth--; depth == 0 {
				return 0, k, true
			}
		}
	}
	return depth, -1, false
}
