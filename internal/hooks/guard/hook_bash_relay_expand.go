package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

type wordExpandScanner struct {
	offsets  []int
	curLen   int
	firstExp int
	inTok    bool
	q        byte
}

// scanTokenExpandOffsets scans a redirection-stripped shell segment in lockstep
// with readledger.TokenizeShellSegment and returns, for each token, the decoded
// byte offset of its first unescaped live shell expansion ($var/${...}/$(...)/`...`),
// or -1 when the token contains no outer-shell expansion.
func scanTokenExpandOffsets(seg string) []int {
	sc := wordExpandScanner{firstExp: -1}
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

func (sc *wordExpandScanner) markExpand() {
	if sc.firstExp < 0 {
		sc.firstExp = sc.curLen
	}
}

func (sc *wordExpandScanner) flush() {
	if !sc.inTok {
		return
	}
	sc.offsets = append(sc.offsets, sc.firstExp)
	sc.curLen, sc.firstExp, sc.inTok = 0, -1, false
}

func (sc *wordExpandScanner) stepQuoted(seg string, i int) int {
	ch := seg[i]
	if sc.q == '"' && ch == '$' {
		if next, handled := sc.stepDQDollar(seg, i); handled {
			return next
		}
	}
	if sc.q == '"' && ch == '`' {
		sc.markExpand()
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
	j := readledger.SkipLineContinuations(seg, i+1)
	if j >= len(seg) {
		return i, false
	}
	if seg[j] == '{' {
		sc.markExpand()
		end, _, _ := readledger.ScanDoubleQuotedBraceParam(seg, j+1)
		sc.curLen += end - i
		return end - 1, true
	}
	if isLiveShellDollarStart(seg[j], true) {
		sc.markExpand()
	}
	return i, false
}

func (sc *wordExpandScanner) stepDQBackslash(seg string, i int) int {
	if next, ok := readledger.SkipLineContinuation(seg, i); ok {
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
		sc.markExpand()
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

func (sc *wordExpandScanner) stepUnquotedDollar(seg string, i int) int {
	sc.inTok = true
	if j := readledger.SkipLineContinuations(seg, i+1); j < len(seg) {
		if seg[j] == '\'' {
			sc.q = '$'
			return j
		}
		if seg[j] == '{' {
			sc.markExpand()
			end, _, _ := readledger.ScanUnquotedBraceParam(seg, j+1)
			sc.curLen += end - i
			return end - 1
		}
		if isLiveShellDollarStart(seg[j], false) {
			sc.markExpand()
		}
	}
	sc.curLen++
	return i
}

func (sc *wordExpandScanner) stepUnquotedBackslash(seg string, i int) int {
	if next, ok := readledger.SkipLineContinuation(seg, i); ok {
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

func expandAt(tokExp []int, idx int) int {
	if idx < 0 || idx >= len(tokExp) {
		return -1
	}
	return tokExp[idx]
}

func tailExpand(exp []int, origLen, newLen int) []int {
	if len(exp) != origLen || newLen <= 0 || newLen > origLen {
		return nil
	}
	return exp[origLen-newLen:]
}

func alignExpandedToks(prefixLen int, origToks []string, origExp []int, rest []string) []int {
	if len(origExp) != len(origToks) {
		return nil
	}
	out := make([]int, prefixLen+len(rest))
	for i := 0; i < prefixLen; i++ {
		out[i] = -1
	}
	if tail := tailExpand(origExp, len(origToks), len(rest)); len(tail) == len(rest) {
		copy(out[prefixLen:], tail)
	} else {
		for i := prefixLen; i < len(out); i++ {
			out[i] = -1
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

func hasAnyExpand(tokExp []int) bool {
	for _, off := range tokExp {
		if off >= 0 {
			return true
		}
	}
	return false
}
