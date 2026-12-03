package guard

import "strings"

type tokenExpandInfo struct {
	firstExp    int
	hasUnquoted bool
}

func noExpand() tokenExpandInfo {
	return tokenExpandInfo{firstExp: -1}
}

func (e tokenExpandInfo) hasAny() bool {
	return e.firstExp >= 0
}

type wordExpandScanner struct {
	offsets       []tokenExpandInfo
	allowCRLFCont bool
	curLen        int
	firstExp      int
	hasUnquoted   bool
	inTok         bool
	q             byte
}

// scanTokenExpandOffsetsMode scans a redirection-stripped shell segment in lockstep
// with tokenizeGuardShellSegmentMode and returns, for each token, the decoded
// byte offset of its first unescaped live shell expansion ($var/${...}/$(...)/`...`)
// and whether any live expansion occurs outside double quotes (subject to IFS
// word splitting).
func scanTokenExpandOffsetsMode(seg string, allowCRLFCont bool) []tokenExpandInfo {
	sc := wordExpandScanner{allowCRLFCont: allowCRLFCont, firstExp: -1}
	for i := 0; i < len(seg); i++ {
		if sc.q != 0 {
			i = sc.stepQuoted(seg, i)
			continue
		}
		i = sc.stepUnquoted(seg, i)
	}
	sc.flush()
	return sc.offsets
}

func (sc *wordExpandScanner) markExpand(unquoted bool) {
	if sc.firstExp < 0 {
		sc.firstExp = sc.curLen
	}
	if unquoted {
		sc.hasUnquoted = true
	}
}

func (sc *wordExpandScanner) flush() {
	if !sc.inTok {
		return
	}
	sc.offsets = append(sc.offsets, tokenExpandInfo{firstExp: sc.firstExp, hasUnquoted: sc.hasUnquoted})
	sc.curLen, sc.firstExp, sc.hasUnquoted, sc.inTok = 0, -1, false, false
}

func (sc *wordExpandScanner) stepQuoted(seg string, i int) int {
	ch := seg[i]
	if sc.q == '"' && ch == '$' {
		if next, handled := sc.stepDQDollar(seg, i); handled {
			return next
		}
	}
	if sc.q == '"' && ch == '`' {
		sc.markExpand(false)
		sc.curLen++
		return i
	}
	if ch == '\\' {
		if sc.q == '"' {
			return sc.stepDQBackslash(seg, i)
		}
		if sc.q == '$' {
			next, _, dLen, _ := advanceAnsiCQuoteLen(seg, i)
			sc.curLen += dLen
			return next
		}
	}
	if (sc.q == '$' && ch == '\'') || (sc.q != '$' && ch == sc.q) {
		sc.q = 0
		return i
	}
	sc.curLen++
	return i
}

func (sc *wordExpandScanner) stepDQDollar(seg string, i int) (int, bool) {
	j := skipGuardLineConts(seg, i+1, sc.allowCRLFCont)
	if j >= len(seg) {
		return i, false
	}
	if seg[j] == '{' {
		sc.markExpand(false)
		end, _, _ := scanGuardReadledgerDQBrace(seg, j+1, sc.allowCRLFCont)
		sc.curLen += end - i
		return end - 1, true
	}
	if isLiveShellDollarStart(seg[j], true) {
		sc.markExpand(false)
	}
	return i, false
}

func (sc *wordExpandScanner) stepDQBackslash(seg string, i int) int {
	if next, ok := skipGuardLineCont(seg, i, sc.allowCRLFCont); ok {
		return next
	}
	if i+1 >= len(seg) {
		return i
	}
	if nxt := seg[i+1]; nxt == '"' || nxt == '\\' || nxt == '$' || nxt == '`' {
		sc.curLen++
	} else {
		sc.curLen += 2
	}
	return i + 1
}

func (sc *wordExpandScanner) stepUnquoted(seg string, i int) int {
	switch ch := seg[i]; {
	case ch == '$':
		return sc.stepUnquotedDollar(seg, i)
	case ch == '\'' || ch == '"':
		sc.q, sc.inTok = ch, true
		return i
	case ch == '`':
		sc.inTok = true
		sc.markExpand(true)
		sc.curLen++
		return i
	case ch == '{':
		sc.inTok = true
		if hasUnexpandedBraceGroupAt(seg, i, sc.allowCRLFCont) {
			sc.markExpand(true)
		}
		sc.curLen++
		return i
	case ch == '\\':
		return sc.stepUnquotedBackslash(seg, i)
	case ch == ' ' || ch == '\t' || ch == '\n' || (ch == '\r' && i+1 < len(seg) && seg[i+1] == '\n'):
		sc.flush()
		return i
	default:
		sc.inTok = true
		sc.curLen++
		return i
	}
}

func hasUnexpandedBraceGroupAt(seg string, i int, allowCRLFCont bool) bool {
	wEnd := scanRawBraceWordEnd(seg, i, allowCRLFCont)
	word := seg[i:wEnd]
	if !mayHaveBraceExpansion(word) {
		return false
	}
	_, _, ok, overflow := parseBraceGroupItems(word, 1, allowCRLFCont)
	return ok || overflow
}

func (sc *wordExpandScanner) stepUnquotedDollar(seg string, i int) int {
	sc.inTok = true
	if j := skipGuardLineConts(seg, i+1, sc.allowCRLFCont); j < len(seg) {
		if seg[j] == '\'' {
			sc.q = '$'
			return j
		}
		if seg[j] == '{' {
			sc.markExpand(true)
			end, _, _ := scanGuardReadledgerUnquotedBrace(seg, j+1, sc.allowCRLFCont)
			sc.curLen += end - i
			return end - 1
		}
		if isLiveShellDollarStart(seg[j], false) {
			sc.markExpand(true)
		}
	}
	sc.curLen++
	return i
}

func (sc *wordExpandScanner) stepUnquotedBackslash(seg string, i int) int {
	if next, ok := skipGuardLineCont(seg, i, sc.allowCRLFCont); ok {
		return next
	}
	sc.inTok = true
	sc.curLen++
	if i+1 < len(seg) {
		return i + 1
	}
	return i
}

func isLiveShellDollarStart(c byte, inDoubleQuote bool) bool {
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		return true
	}
	if !inDoubleQuote && c == '"' {
		return true
	}
	return strings.ContainsRune("_{(@*#?-$!", rune(c))
}

func expandAt(tokExp []tokenExpandInfo, idx int) tokenExpandInfo {
	if idx < 0 || idx >= len(tokExp) {
		return noExpand()
	}
	return tokExp[idx]
}

func tailExpand(exp []tokenExpandInfo, origLen, newLen int) []tokenExpandInfo {
	if len(exp) != origLen || newLen <= 0 || newLen > origLen {
		return nil
	}
	return exp[origLen-newLen:]
}

func alignExpandedToks(prefixLen int, origToks []string, origExp []tokenExpandInfo, rest []string) []tokenExpandInfo {
	if len(origExp) != len(origToks) {
		return nil
	}
	out := make([]tokenExpandInfo, prefixLen+len(rest))
	for i := 0; i < prefixLen; i++ {
		out[i] = noExpand()
	}
	if tail := tailExpand(origExp, len(origToks), len(rest)); len(tail) == len(rest) {
		copy(out[prefixLen:], tail)
	} else {
		for i := prefixLen; i < len(out); i++ {
			out[i] = noExpand()
		}
	}
	return out
}

func hasExpandBeforeByte(tok string, expOffset, prefixLen int) bool {
	if expOffset < 0 {
		return false
	}
	eq := strings.IndexByte(tok[prefixLen:], '=')
	if eq < 0 {
		return true
	}
	return expOffset < prefixLen+eq
}

func hasAnyExpand(tokExp []tokenExpandInfo) bool {
	for _, info := range tokExp {
		if info.hasAny() {
			return true
		}
	}
	return false
}

func relayHasAnyExp(e tokenExpandInfo) bool {
	return IsRelaySession() && e.hasAny()
}

func relayHasEqFlagExp(tok string, e tokenExpandInfo) bool {
	return IsRelaySession() && (hasExpandBeforeByte(tok, e.firstExp, 0) || e.hasUnquoted)
}

func relayHasValFlagExp(flagExp, valExp tokenExpandInfo) bool {
	return IsRelaySession() && (flagExp.hasAny() || valExp.hasUnquoted)
}

func relayHasAttachedShortExp(flagEnd int, e tokenExpandInfo) bool {
	return IsRelaySession() && (e.hasUnquoted || (e.hasAny() && e.firstExp <= flagEnd))
}
