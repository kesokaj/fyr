package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

const maxGuardBraceDepth = 16

func scanGuardDoubleQuotedBraceParam(cmd string, pos, depth int, subs *[]string) (int, bool, bool) {
	return scanGuardBraceParam(cmd, pos, depth, true, subs)
}

func scanGuardUnquotedBraceParam(cmd string, pos, depth int, subs *[]string) (int, bool, bool) {
	return scanGuardBraceParam(cmd, pos, depth, false, subs)
}

func scanGuardBraceParam(cmd string, pos, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed := false, false
	for i := pos; i < len(cmd); i++ {
		next, exp, u, done := stepGuardBraceParamByte(cmd, i, depth, inDoubleQuote, subs)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, hasExp, unparsed
		}
		i = next
	}
	return len(cmd), hasExp, true
}

func stepGuardBraceParamByte(cmd string, i, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool, bool) {
	switch cmd[i] {
	case '\\':
		next, u := stepGuardDQEscape(cmd, i)
		return next, false, u, false
	case '}':
		return i + 1, false, false, true
	case '"':
		end, exp, u := scanGuardDQNestedDQ(cmd, i+1, depth+1, subs)
		return end - 1, exp, u, false
	case '\'':
		end, exp, done, u := scanGuardBraceSingleQuote(cmd, i, depth, inDoubleQuote, subs)
		if done {
			return end, exp, u, true
		}
		return end - 1, exp, u, false
	case '$':
		end, exp, u := stepGuardDQBraceDollar(cmd, i, depth, inDoubleQuote, subs)
		return end, exp, u, false
	case '`':
		end, u := captureGuardBacktick(cmd, i+1, inDoubleQuote, subs)
		return end - 1, true, u, false
	default:
		return i, false, false, false
	}
}

func stepGuardDQEscape(cmd string, i int) (int, bool) {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next, false
	}
	if i+1 < len(cmd) {
		return i + 1, false
	}
	return i, true
}

func scanGuardDQNestedDQ(cmd string, pos, depth int, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed := false, false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var u bool
			i, u = stepGuardDQEscape(cmd, i)
			unparsed = unparsed || u
		case '"':
			return i + 1, hasExp, unparsed
		case '$':
			end, exp, u := stepGuardDQNestedDollar(cmd, i, depth, subs)
			i, hasExp, unparsed = end, hasExp || exp, unparsed || u
		case '`':
			end, u := captureGuardBacktick(cmd, i+1, true, subs)
			i, hasExp, unparsed = end-1, true, unparsed || u
		}
	}
	return len(cmd), hasExp, true
}

func stepGuardDQBraceDollar(cmd string, i, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, false
	}
	switch cmd[j] {
	case '{':
		end, exp, u := scanGuardBraceParam(cmd, j+1, depth+1, inDoubleQuote, subs)
		return end - 1, exp, u
	case '(':
		end, exp, u := captureGuardDollarParen(cmd, j+1, depth+1, subs)
		return end - 1, exp, u
	case '\'':
		if inDoubleQuote {
			return i, false, true
		}
		end, u := scanGuardUnquotedAnsiC(cmd, j+1)
		return end - 1, false, u
	}
	return i, false, false
}

func stepGuardDQNestedDollar(cmd string, i, depth int, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, false
	}
	if cmd[j] == '{' {
		end, exp, u := scanGuardBraceParam(cmd, j+1, depth+1, true, subs)
		return end - 1, exp, u
	}
	if cmd[j] == '(' {
		end, exp, u := captureGuardDollarParen(cmd, j+1, depth+1, subs)
		return end - 1, exp, u
	}
	return i, false, false
}

func scanGuardBraceSingleQuote(cmd string, i, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool, bool) {
	if !inDoubleQuote {
		for k := i + 1; k < len(cmd); k++ {
			if cmd[k] == '\'' {
				return k + 1, false, false, false
			}
		}
		return len(cmd), false, false, true
	}
	return scanGuardDQSingleQuoteReconcile(cmd, i, depth, subs)
}

func scanGuardDQSingleQuoteReconcile(cmd string, i, depth int, subs *[]string) (int, bool, bool, bool) {
	sqEnd, localExp, closedSQ, sawDQ := scanGuardDQSingleQuoteInfo(cmd, i+1, subs)
	if !closedSQ {
		return i + 1, false, false, true
	}
	if !sawDQ {
		return sqEnd, localExp, false, true
	}
	bashEnd, bashExp, bashClosed := scanGuardDQBraceLinear(cmd, sqEnd, depth+1, true, subs)
	posixEnd, posixExp, posixClosed := scanGuardDQBraceLinear(cmd, i+1, depth+1, false, subs)
	exp := localExp || bashExp || posixExp
	if posixClosed && (!bashClosed || posixEnd < bashEnd) {
		return posixEnd, exp, true, true
	}
	if bashClosed {
		return bashEnd, exp, true, true
	}
	return len(cmd), exp, true, true
}

func scanGuardDQSingleQuoteInfo(cmd string, pos int, subs *[]string) (int, bool, bool, bool) {
	var localSubs []string
	var dst *[]string
	if subs != nil {
		dst = &localSubs
	}
	hasExp, sawDQ := false, false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\'':
			if subs != nil && len(localSubs) > 0 {
				*subs = append(*subs, localSubs...)
			}
			return i + 1, hasExp, true, sawDQ
		case '}', '\n':
			return pos, false, false, false
		case '"':
			sawDQ = true
		case '$':
			if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '(' {
				end, exp, _ := captureGuardDollarParen(cmd, j+1, 0, dst)
				i, hasExp = end-1, hasExp || exp
			}
		case '`':
			end, _ := captureGuardBacktick(cmd, i+1, true, dst)
			i, hasExp = end-1, true
		}
	}
	return pos, false, false, false
}

func scanGuardDQBraceLinear(cmd string, pos, depth int, allowSQ bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, false
	}
	hasExp := false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			i, _ = stepGuardDQEscape(cmd, i)
		case '}':
			return i + 1, hasExp, true
		case '"':
			end, exp, _ := scanGuardDQNestedDQ(cmd, i+1, depth+1, subs)
			i, hasExp = end-1, hasExp || exp
		case '\'':
			if allowSQ {
				end, exp, closed, _ := scanGuardDQSingleQuoteInfo(cmd, i+1, subs)
				if closed {
					i, hasExp = end-1, hasExp || exp
				}
			}
		case '$':
			end, exp, _ := stepGuardDQBraceDollar(cmd, i, depth+1, true, subs)
			i, hasExp = end, hasExp || exp
		case '`':
			end, _ := captureGuardBacktick(cmd, i+1, true, subs)
			i, hasExp = end-1, true
		}
	}
	return len(cmd), hasExp, false
}

func scanGuardUnquotedAnsiC(cmd string, pos int) (int, bool) {
	unparsed := false
	for i := pos; i < len(cmd); i++ {
		next, nextQ, u := advanceAnsiCQuote(cmd, i)
		unparsed = unparsed || u
		if nextQ == 0 {
			return next + 1, unparsed
		}
		i = next
	}
	return len(cmd), true
}

func captureGuardParenSub(cmd string, start int, subs *[]string) (int, bool) {
	end, u := scanBalancedParenAtom(cmd, start)
	if subs != nil {
		appendInnerBody(cmd, start, end, ')', subs)
	}
	return end, u
}

func captureGuardBacktick(cmd string, start int, inDoubleQuote bool, subs *[]string) (int, bool) {
	end, u := scanBacktickAtomChecked(cmd, start)
	if subs != nil {
		appendBacktickBody(cmd, start, end, inDoubleQuote, subs)
	}
	return end, u
}

func appendInnerBody(cmd string, start, end int, closeCh byte, subs *[]string) {
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == closeCh {
		bodyEnd--
	}
	if bodyEnd > start {
		*subs = append(*subs, cmd[start:bodyEnd])
	}
}

func appendBacktickBody(cmd string, start, end int, inDoubleQuote bool, subs *[]string) {
	if end > start && cmd[end-1] == '`' {
		end--
	}
	if end <= start {
		return
	}
	var b strings.Builder
	b.Grow(end - start)
	for i := start; i < end; i++ {
		if cmd[i] == '\\' {
			i = stepBacktickEscape(cmd, i, end, inDoubleQuote, &b)
			continue
		}
		b.WriteByte(cmd[i])
	}
	if b.Len() > 0 {
		*subs = append(*subs, b.String())
	}
}

func stepBacktickEscape(cmd string, i, end int, inDoubleQuote bool, b *strings.Builder) int {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok && next < end {
		return next
	}
	if i+1 < end && isBacktickEscapable(cmd[i+1], inDoubleQuote) {
		b.WriteByte(cmd[i+1])
		return i + 1
	}
	b.WriteByte(cmd[i])
	return i
}

func isBacktickEscapable(nxt byte, inDoubleQuote bool) bool {
	return nxt == '`' || nxt == '\\' || nxt == '$' || (inDoubleQuote && nxt == '"')
}
