package guard

import "strings"

const maxGuardBraceDepth = 16

type braceScanCtx struct {
	depth          int
	inDoubleQuote  bool
	inArithContext bool
	allowCRLFCont  bool
	subs           *[]string
}

func (ctx braceScanCtx) deeper() braceScanCtx {
	ctx.depth++
	return ctx
}

func (ctx braceScanCtx) inDQ() braceScanCtx {
	ctx.depth++
	ctx.inDoubleQuote = true
	return ctx
}

func scanGuardDoubleQuotedBraceParamMode(cmd string, pos, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	return braceScanCtx{depth: depth, inDoubleQuote: true, allowCRLFCont: allowCRLFCont, subs: subs}.scanParam(cmd, pos)
}

func scanGuardUnquotedBraceParamMode(cmd string, pos, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	return braceScanCtx{depth: depth, allowCRLFCont: allowCRLFCont, subs: subs}.scanParam(cmd, pos)
}

func (ctx braceScanCtx) scanParam(cmd string, pos int) (int, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed := false, false
	i, afterSub := pos, false
	if subStart, ok := detectBraceSubscriptStart(cmd, pos, ctx.allowCRLFCont); ok {
		var subExp, subU bool
		i, subExp, subU = ctx.deeper().scanSubscript(cmd, subStart+1, true)
		hasExp, unparsed, afterSub = hasExp || subExp, unparsed || subU, true
	}
	if sliceStart, ok := detectBraceSliceStart(cmd, i, afterSub, ctx.allowCRLFCont); ok {
		end, sExp, sU := ctx.deeper().scanSubstringSlice(cmd, sliceStart)
		return end, hasExp || sExp, unparsed || sU
	}
	if isBracePromptTransform(cmd, i, afterSub, ctx.allowCRLFCont) {
		hasExp, unparsed = true, true
	}
	for ; i < len(cmd); i++ {
		next, exp, u, done := ctx.stepParamByte(cmd, i)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, hasExp, unparsed
		}
		i = next
	}
	return len(cmd), hasExp, true
}

func detectBraceSubscriptStart(cmd string, pos int, allowCRLFCont bool) (int, bool) {
	k := skipGuardLineConts(cmd, pos, allowCRLFCont)
	if k < len(cmd) && (cmd[k] == '#' || cmd[k] == '!') {
		k = skipGuardLineConts(cmd, k+1, allowCRLFCont)
	}
	if k >= len(cmd) || !isIdentStartByte(cmd[k]) {
		return 0, false
	}
	k = skipGuardLineConts(cmd, k+1, allowCRLFCont)
	for k < len(cmd) && isIdentPartByte(cmd[k]) {
		k = skipGuardLineConts(cmd, k+1, allowCRLFCont)
	}
	return k, k < len(cmd) && cmd[k] == '['
}

func isIdentStartByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPartByte(c byte) bool {
	return isIdentStartByte(c) || (c >= '0' && c <= '9')
}

func scanGuardBraceSubscriptMode(cmd string, pos, depth int, inDoubleQuote, stopOnBrace, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	return braceScanCtx{depth: depth, inDoubleQuote: inDoubleQuote, allowCRLFCont: allowCRLFCont, subs: subs}.scanSubscript(cmd, pos, stopOnBrace)
}

func (ctx braceScanCtx) scanSubscript(cmd string, pos int, stopOnBrace bool) (int, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	ctx.inArithContext = true
	hasExp, unparsed, bDepth := false, false, 1
	for i := pos; i < len(cmd); i++ {
		next, exp, u, done := ctx.stepSubscriptByte(cmd, i, stopOnBrace, &bDepth)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, hasExp, unparsed
		}
		i = next
	}
	return len(cmd), hasExp, true
}

func (ctx braceScanCtx) stepSubscriptByte(cmd string, i int, stopOnBrace bool, bDepth *int) (int, bool, bool, bool) {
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
		return stepBraceSubscriptBackslash(cmd, i, ctx.allowCRLFCont), false, true, false
	case '\'':
		return ctx.scanSubscriptSQ(cmd, i+1)
	case '"':
		return ctx.scanSubscriptDQ(cmd, i+1)
	case '$':
		end, exp, u := ctx.stepSubscriptDollar(cmd, i)
		return end, exp, u, false
	case '`':
		end, u := captureGuardBacktickMode(cmd, i+1, ctx.inDoubleQuote, ctx.allowCRLFCont, ctx.subs)
		return end - 1, true, u, false
	case '<', '>':
		end, exp, u := ctx.stepSubscriptProcSub(cmd, i)
		return end, exp, u, false
	default:
		return i, false, false, false
	}
}

func stepBraceSubscriptBackslash(cmd string, i int, allowCRLFCont bool) int {
	if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
		return next
	}
	if i+1 < len(cmd) && cmd[i+1] != '$' && cmd[i+1] != '`' {
		return i + 1
	}
	return i
}

func (ctx braceScanCtx) scanSubscriptSQ(cmd string, start int) (int, bool, bool, bool) {
	for k := start; k < len(cmd); k++ {
		if cmd[k] == '\'' {
			exp, _ := scanArithExpansionsMode(cmd[start:k], ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
			return k, exp, true, false
		}
	}
	exp, _ := scanArithExpansionsMode(cmd[start:], ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	return len(cmd), exp, true, true
}

func (ctx braceScanCtx) scanSubscriptDQ(cmd string, start int) (int, bool, bool, bool) {
	end, exp, u := ctx.deeper().scanDQNestedDQ(cmd, start)
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == '"' {
		bodyEnd--
	}
	body := cmd[start:bodyEnd]
	if strings.IndexByte(body, '\\') >= 0 {
		u = true
		if toks, _ := tokenizeGuardShellSegmentMode(`"`+body+`"`, ctx.allowCRLFCont); len(toks) > 0 {
			decExp, _ := scanArithExpansionsMode(toks[0], ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
			exp = exp || decExp
		}
	}
	return end - 1, exp, u, false
}

func (ctx braceScanCtx) stepSubscriptDollar(cmd string, i int) (int, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) {
		return i, false, false
	}
	if !ctx.inDoubleQuote && cmd[j] == '\'' {
		return ctx.scanSubscriptAnsiC(cmd, j+1)
	}
	return ctx.stepDQBraceDollar(cmd, i)
}

func (ctx braceScanCtx) scanSubscriptAnsiC(cmd string, start int) (int, bool, bool) {
	end, _ := scanGuardUnquotedAnsiC(cmd, start)
	rawEnd := end
	if rawEnd > start && cmd[rawEnd-1] == '\'' {
		rawEnd--
	}
	rawExp, _ := scanArithExpansionsMode(cmd[start:rawEnd], ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	decExp := false
	if toks, _ := tokenizeGuardShellSegmentMode("$'"+cmd[start:rawEnd]+"'", ctx.allowCRLFCont); len(toks) > 0 {
		decExp, _ = scanArithExpansionsMode(toks[0], ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	}
	return end - 1, rawExp || decExp, true
}

func (ctx braceScanCtx) stepParamByte(cmd string, i int) (int, bool, bool, bool) {
	switch cmd[i] {
	case '\\':
		return ctx.stepParamBackslash(cmd, i)
	case '}':
		return i + 1, false, false, true
	case '"':
		if ctx.inArithContext {
			return ctx.scanSubscriptDQ(cmd, i+1)
		}
		end, exp, u := ctx.deeper().scanDQNestedDQ(cmd, i+1)
		return end - 1, exp, u, false
	case '\'':
		if ctx.inArithContext && !ctx.inDoubleQuote {
			return ctx.scanSubscriptSQ(cmd, i+1)
		}
		end, exp, done, u := ctx.scanSingleQuote(cmd, i)
		if done {
			return end, exp, u, true
		}
		return end - 1, exp, u, false
	case '$':
		end, exp, u := ctx.stepDQBraceDollar(cmd, i)
		return end, exp, u, false
	case '`':
		end, u := captureGuardBacktickMode(cmd, i+1, ctx.inDoubleQuote, ctx.allowCRLFCont, ctx.subs)
		return end - 1, true, u, false
	case '<', '>':
		end, exp, u := ctx.stepSubscriptProcSub(cmd, i)
		return end, exp, u, false
	default:
		return i, false, false, false
	}
}

func (ctx braceScanCtx) stepParamBackslash(cmd string, i int) (int, bool, bool, bool) {
	if ctx.inArithContext {
		if next, ok := skipGuardLineCont(cmd, i, ctx.allowCRLFCont); ok {
			return next, false, false, false
		}
		return stepBraceSubscriptBackslash(cmd, i, ctx.allowCRLFCont), false, true, false
	}
	next, u := stepGuardDQEscape(cmd, i, ctx.allowCRLFCont)
	return next, false, u, false
}

func stepGuardDQEscape(cmd string, i int, allowCRLFCont bool) (int, bool) {
	if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
		return next, false
	}
	if i+1 < len(cmd) {
		return i + 1, false
	}
	return i, true
}

func (ctx braceScanCtx) scanDQNestedDQ(cmd string, pos int) (int, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed := false, false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var u bool
			i, u = stepGuardDQEscape(cmd, i, ctx.allowCRLFCont)
			unparsed = unparsed || u
		case '"':
			return i + 1, hasExp, unparsed
		case '$':
			end, exp, u := ctx.stepDQNestedDollar(cmd, i)
			i, hasExp, unparsed = end, hasExp || exp, unparsed || u
		case '`':
			end, u := captureGuardBacktickMode(cmd, i+1, true, ctx.allowCRLFCont, ctx.subs)
			i, hasExp, unparsed = end-1, true, unparsed || u
		}
	}
	return len(cmd), hasExp, true
}

func (ctx braceScanCtx) stepDQBraceDollar(cmd string, i int) (int, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) {
		return i, false, false
	}
	switch cmd[j] {
	case '{':
		end, exp, u := ctx.deeper().scanParam(cmd, j+1)
		return end - 1, exp, u
	case '(':
		end, exp, u := captureGuardDollarParenMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	case '[':
		end, exp, u := captureGuardDollarBracketMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	case '\'':
		if ctx.inDoubleQuote {
			return i, false, true
		}
		if ctx.inArithContext {
			return ctx.scanSubscriptAnsiC(cmd, j+1)
		}
		end, u := scanGuardUnquotedAnsiC(cmd, j+1)
		return end - 1, false, u
	}
	return i, false, false
}

func (ctx braceScanCtx) stepDQNestedDollar(cmd string, i int) (int, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) {
		return i, false, false
	}
	if cmd[j] == '{' {
		end, exp, u := ctx.inDQ().scanParam(cmd, j+1)
		return end - 1, exp, u
	}
	if cmd[j] == '(' {
		end, exp, u := captureGuardDollarParenMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	}
	if cmd[j] == '[' {
		end, exp, u := captureGuardDollarBracketMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	}
	return i, false, false
}

func (ctx braceScanCtx) scanSingleQuote(cmd string, i int) (int, bool, bool, bool) {
	if !ctx.inDoubleQuote {
		for k := i + 1; k < len(cmd); k++ {
			if cmd[k] == '\'' {
				return k + 1, false, false, false
			}
		}
		return len(cmd), false, false, true
	}
	return ctx.scanDQSingleQuoteReconcile(cmd, i)
}

func (ctx braceScanCtx) scanDQSingleQuoteReconcile(cmd string, i int) (int, bool, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return len(cmd), false, true, true
	}
	sqEnd, localExp, closedSQ, sawDQ := ctx.deeper().scanDQSingleQuoteInfo(cmd, i+1)
	if !closedSQ {
		return i + 1, false, false, true
	}
	if !sawDQ {
		return sqEnd, localExp, false, true
	}
	bashEnd, bashExp, bashClosed := ctx.deeper().scanDQBraceLinear(cmd, sqEnd, true)
	posixEnd, posixExp, posixClosed := ctx.deeper().scanDQBraceLinear(cmd, i+1, false)
	exp := localExp || bashExp || posixExp
	if bashClosed {
		return bashEnd, exp, true, true
	}
	if posixClosed {
		return posixEnd, exp, true, true
	}
	return len(cmd), exp, true, true
}

func (ctx braceScanCtx) scanDQSingleQuoteInfo(cmd string, pos int) (int, bool, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return pos, false, false, false
	}
	var localSubs []string
	var dst *[]string
	if ctx.subs != nil {
		dst = &localSubs
	}
	hasExp, sawDQ := false, false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\'':
			if ctx.subs != nil && len(localSubs) > 0 {
				*ctx.subs = append(*ctx.subs, localSubs...)
			}
			return i + 1, hasExp, true, sawDQ
		case '}', '\n':
			return pos, false, false, false
		case '"':
			sawDQ = true
		case '$':
			if j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
				end, exp, _ := captureGuardDollarParenMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, dst)
				i, hasExp = end-1, hasExp || exp
			}
		case '`':
			end, _ := captureGuardBacktickMode(cmd, i+1, true, ctx.allowCRLFCont, dst)
			i, hasExp = end-1, true
		}
	}
	return pos, false, false, false
}

func (ctx braceScanCtx) scanDQBraceLinear(cmd string, pos int, allowSQ bool) (int, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return len(cmd), false, false
	}
	hasExp := false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			i, _ = stepGuardDQEscape(cmd, i, ctx.allowCRLFCont)
		case '}':
			return i + 1, hasExp, true
		case '"':
			end, exp, _ := ctx.deeper().scanDQNestedDQ(cmd, i+1)
			i, hasExp = end-1, hasExp || exp
		case '\'':
			if allowSQ {
				end, exp, closed, _ := ctx.deeper().scanDQSingleQuoteInfo(cmd, i+1)
				if closed {
					i, hasExp = end-1, hasExp || exp
				}
			}
		case '$':
			end, exp, _ := ctx.inDQ().stepDQBraceDollar(cmd, i)
			i, hasExp = end, hasExp || exp
		case '`':
			end, _ := captureGuardBacktickMode(cmd, i+1, true, ctx.allowCRLFCont, ctx.subs)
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
