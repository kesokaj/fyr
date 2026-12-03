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
	i := pos
	if subStart, ok := detectBraceSubscriptStart(cmd, pos); ok {
		var subExp, subU bool
		i, subExp, subU = scanGuardBraceSubscript(cmd, subStart+1, depth+1, inDoubleQuote, subs)
		hasExp, unparsed = hasExp || subExp, unparsed || subU
	}
	for ; i < len(cmd); i++ {
		next, exp, u, done := stepGuardBraceParamByte(cmd, i, depth, inDoubleQuote, subs)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, hasExp, unparsed
		}
		i = next
	}
	return len(cmd), hasExp, true
}

func detectBraceSubscriptStart(cmd string, pos int) (int, bool) {
	k := readledger.SkipLineContinuations(cmd, pos)
	if k < len(cmd) && (cmd[k] == '#' || cmd[k] == '!') {
		k = readledger.SkipLineContinuations(cmd, k+1)
	}
	if k >= len(cmd) || !isIdentStartByte(cmd[k]) {
		return 0, false
	}
	k = readledger.SkipLineContinuations(cmd, k+1)
	for k < len(cmd) && isIdentPartByte(cmd[k]) {
		k = readledger.SkipLineContinuations(cmd, k+1)
	}
	return k, k < len(cmd) && cmd[k] == '['
}

func isIdentStartByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPartByte(c byte) bool {
	return isIdentStartByte(c) || (c >= '0' && c <= '9')
}

func scanGuardBraceSubscript(cmd string, pos, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	return scanGuardBraceSubscriptOpts(cmd, pos, depth, inDoubleQuote, true, subs)
}

func scanGuardBraceSubscriptOpts(cmd string, pos, depth int, inDoubleQuote, stopOnBrace bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed, bDepth := false, false, 1
	for i := pos; i < len(cmd); i++ {
		next, exp, u, done := stepBraceSubscriptByte(cmd, i, depth, inDoubleQuote, stopOnBrace, &bDepth, subs)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, hasExp, unparsed
		}
		i = next
	}
	return len(cmd), hasExp, true
}

func stepBraceSubscriptByte(cmd string, i, depth int, inDoubleQuote, stopOnBrace bool, bDepth *int, subs *[]string) (int, bool, bool, bool) {
	switch cmd[i] {
	case '[':
		*bDepth++
		return i, false, false, false
	case ']':
		if *bDepth--; *bDepth == 0 {
			return i + 1, false, false, true
		}
		return i, false, false, false
	case '}':
		if stopOnBrace {
			return i, false, true, true
		}
		return i, false, false, false
	case '\\':
		return stepBraceSubscriptBackslash(cmd, i), false, true, false
	case '\'':
		return scanBraceSubscriptSQ(cmd, i+1, depth, subs)
	case '"':
		return scanBraceSubscriptDQ(cmd, i+1, depth, subs)
	case '$':
		end, exp, u := stepBraceSubscriptDollar(cmd, i, depth, inDoubleQuote, subs)
		return end, exp, u, false
	case '`':
		end, u := captureGuardBacktick(cmd, i+1, inDoubleQuote, subs)
		return end - 1, true, u, false
	default:
		return i, false, false, false
	}
}

func stepBraceSubscriptBackslash(cmd string, i int) int {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next
	}
	if i+1 < len(cmd) && cmd[i+1] != '$' && cmd[i+1] != '`' {
		return i + 1
	}
	return i
}

func scanBraceSubscriptSQ(cmd string, start, depth int, subs *[]string) (int, bool, bool, bool) {
	for k := start; k < len(cmd); k++ {
		if cmd[k] == '\'' {
			exp, _ := scanArithExpansions(cmd[start:k], depth+1, subs)
			return k, exp, true, false
		}
	}
	exp, _ := scanArithExpansions(cmd[start:], depth+1, subs)
	return len(cmd), exp, true, true
}

func scanBraceSubscriptDQ(cmd string, start, depth int, subs *[]string) (int, bool, bool, bool) {
	end, exp, u := scanGuardDQNestedDQ(cmd, start, depth+1, subs)
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == '"' {
		bodyEnd--
	}
	body := cmd[start:bodyEnd]
	if strings.IndexByte(body, '\\') >= 0 {
		u = true
		if toks := readledger.TokenizeShellSegment(`"` + body + `"`); len(toks) > 0 {
			decExp, _ := scanArithExpansions(toks[0], depth+1, subs)
			exp = exp || decExp
		}
	}
	return end - 1, exp, u, false
}

func stepBraceSubscriptDollar(cmd string, i, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, false
	}
	if cmd[j] == '\'' {
		end, _ := scanGuardUnquotedAnsiC(cmd, j+1)
		rawEnd := end
		if rawEnd > j+1 && cmd[rawEnd-1] == '\'' {
			rawEnd--
		}
		rawExp, _ := scanArithExpansions(cmd[j+1:rawEnd], depth+1, subs)
		decExp := false
		if toks := readledger.TokenizeShellSegment("$'" + cmd[j+1:rawEnd] + "'"); len(toks) > 0 {
			decExp, _ = scanArithExpansions(toks[0], depth+1, subs)
		}
		return end - 1, rawExp || decExp, true
	}
	return stepGuardDQBraceDollar(cmd, i, depth, inDoubleQuote, subs)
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
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true, true
	}
	sqEnd, localExp, closedSQ, sawDQ := scanGuardDQSingleQuoteInfo(cmd, i+1, depth+1, subs)
	if !closedSQ {
		return i + 1, false, false, true
	}
	if !sawDQ {
		return sqEnd, localExp, false, true
	}
	bashEnd, bashExp, bashClosed := scanGuardDQBraceLinear(cmd, sqEnd, depth+1, true, subs)
	posixEnd, posixExp, posixClosed := scanGuardDQBraceLinear(cmd, i+1, depth+1, false, subs)
	exp := localExp || bashExp || posixExp
	if bashClosed {
		return bashEnd, exp, true, true
	}
	if posixClosed {
		return posixEnd, exp, true, true
	}
	return len(cmd), exp, true, true
}

func scanGuardDQSingleQuoteInfo(cmd string, pos, depth int, subs *[]string) (int, bool, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return pos, false, false, false
	}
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
				end, exp, _ := captureGuardDollarParen(cmd, j+1, depth+1, dst)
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
				end, exp, closed, _ := scanGuardDQSingleQuoteInfo(cmd, i+1, depth+1, subs)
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

func captureGuardParenSubMode(cmd string, start, depth int, allowCRLF bool, subs *[]string) (int, bool) {
	end, u := scanBalancedParenAtomMode(cmd, start, depth+1, allowCRLF)
	if subs != nil {
		appendInnerBody(cmd, start, end, ')', subs)
	}
	return end, u
}

func captureGuardBacktick(cmd string, start int, inDoubleQuote bool, subs *[]string) (int, bool) {
	return captureGuardBacktickMode(cmd, start, inDoubleQuote, true, subs)
}

func captureGuardBacktickMode(cmd string, start int, inDoubleQuote, allowCRLF bool, subs *[]string) (int, bool) {
	end, u := scanBacktickAtomCheckedMode(cmd, start, allowCRLF)
	if subs != nil {
		appendBacktickBodyMode(cmd, start, end, inDoubleQuote, allowCRLF, subs)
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

func appendBacktickBodyMode(cmd string, start, end int, inDoubleQuote, allowCRLF bool, subs *[]string) {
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
			i = stepBacktickEscapeMode(cmd, i, end, inDoubleQuote, allowCRLF, &b)
			continue
		}
		b.WriteByte(cmd[i])
	}
	if b.Len() > 0 {
		*subs = append(*subs, b.String())
	}
}

func stepBacktickEscapeMode(cmd string, i, end int, inDoubleQuote, allowCRLF bool, b *strings.Builder) int {
	if next, ok := skipGuardLineCont(cmd, i, allowCRLF); ok && next < end {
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
