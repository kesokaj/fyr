package guard

import "strings"

func (ctx braceScanCtx) stepSubscriptProcSub(cmd string, i int) (int, bool, bool) {
	if ctx.inDoubleQuote {
		return i, false, false
	}
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '(' {
		return i, false, false
	}
	end, u := captureGuardParenSubMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	return end - 1, true, u
}

func detectBraceSliceStart(cmd string, pos int, afterSubscript, allowCRLFCont bool) (int, bool) {
	k := skipGuardLineConts(cmd, pos, allowCRLFCont)
	if !afterSubscript {
		var ok bool
		k, ok = scanBraceParamNameEnd(cmd, k, allowCRLFCont)
		if !ok {
			return 0, false
		}
	}
	if k >= len(cmd) || cmd[k] != ':' {
		return 0, false
	}
	m := skipGuardLineConts(cmd, k+1, allowCRLFCont)
	if m < len(cmd) && (cmd[m] == '-' || cmd[m] == '=' || cmd[m] == '?' || cmd[m] == '+') {
		return 0, false
	}
	return k + 1, true
}

func isBracePromptTransform(cmd string, pos int, afterSubscript, allowCRLFCont bool) bool {
	k := skipGuardLineConts(cmd, pos, allowCRLFCont)
	if !afterSubscript {
		var ok bool
		k, ok = scanBraceParamNameEnd(cmd, k, allowCRLFCont)
		if !ok {
			return false
		}
	}
	if k >= len(cmd) || cmd[k] != '@' {
		return false
	}
	m := skipGuardLineConts(cmd, k+1, allowCRLFCont)
	if m >= len(cmd) || cmd[m] != 'P' {
		return false
	}
	end := skipGuardLineConts(cmd, m+1, allowCRLFCont)
	return end < len(cmd) && cmd[end] == '}'
}

func scanBraceParamNameEnd(cmd string, k int, allowCRLFCont bool) (int, bool) {
	if k >= len(cmd) {
		return 0, false
	}
	if cmd[k] == '!' {
		afterBang := skipGuardLineConts(cmd, k+1, allowCRLFCont)
		if afterBang < len(cmd) && cmd[afterBang] == ':' {
			return afterBang, true
		}
		k = afterBang
	}
	if k >= len(cmd) {
		return 0, false
	}
	if strings.ContainsRune("@*$?#-", rune(cmd[k])) {
		return skipGuardLineConts(cmd, k+1, allowCRLFCont), true
	}
	if cmd[k] >= '0' && cmd[k] <= '9' {
		for k < len(cmd) && cmd[k] >= '0' && cmd[k] <= '9' {
			k = skipGuardLineConts(cmd, k+1, allowCRLFCont)
		}
		return k, true
	}
	if !isIdentStartByte(cmd[k]) {
		return 0, false
	}
	k = skipGuardLineConts(cmd, k+1, allowCRLFCont)
	for k < len(cmd) && isIdentPartByte(cmd[k]) {
		k = skipGuardLineConts(cmd, k+1, allowCRLFCont)
	}
	return k, true
}

func (ctx braceScanCtx) scanSubstringSlice(cmd string, pos int) (int, bool, bool) {
	if ctx.depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	ctx.inArithContext = true
	hasExp, unparsed := false, false
	for i := pos; i < len(cmd); i++ {
		next, exp, u, done := ctx.stepSubstringSliceByte(cmd, i)
		hasExp, unparsed = hasExp || exp, unparsed || u
		if done {
			return next, hasExp, unparsed
		}
		i = next
	}
	return len(cmd), hasExp, true
}

func (ctx braceScanCtx) stepSubstringSliceByte(cmd string, i int) (int, bool, bool, bool) {
	switch cmd[i] {
	case '}':
		return i + 1, false, false, true
	case '\\':
		if next, ok := skipGuardLineCont(cmd, i, ctx.allowCRLFCont); ok {
			return next, false, false, false
		}
		return stepBraceSubscriptBackslash(cmd, i, ctx.allowCRLFCont), false, true, false
	case '\'':
		if ctx.inDoubleQuote {
			return i, false, true, false
		}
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
