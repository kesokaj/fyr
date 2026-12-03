package guard

import (
	"math"
	"strconv"
	"strings"
)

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

func isBraceIndirectParam(cmd string, pos int, allowCRLFCont bool) bool {
	k := skipGuardLineConts(cmd, pos, allowCRLFCont)
	if k >= len(cmd) || cmd[k] != '!' {
		return false
	}
	nameStart := skipGuardLineConts(cmd, k+1, allowCRLFCont)
	end, ok := scanIndirectParamNameEnd(cmd, nameStart, allowCRLFCont)
	if !ok || end >= len(cmd) {
		return false
	}
	return !isBraceKeyOrPrefixListing(cmd, end, allowCRLFCont)
}

func scanIndirectParamNameEnd(cmd string, start int, allowCRLFCont bool) (int, bool) {
	if start >= len(cmd) {
		return 0, false
	}
	if cmd[start] >= '0' && cmd[start] <= '9' {
		end := skipGuardLineConts(cmd, start+1, allowCRLFCont)
		for end < len(cmd) && cmd[end] >= '0' && cmd[end] <= '9' {
			end = skipGuardLineConts(cmd, end+1, allowCRLFCont)
		}
		return end, true
	}
	if !isIdentStartByte(cmd[start]) {
		return 0, false
	}
	end := skipGuardLineConts(cmd, start+1, allowCRLFCont)
	for end < len(cmd) && isIdentPartByte(cmd[end]) {
		end = skipGuardLineConts(cmd, end+1, allowCRLFCont)
	}
	return end, true
}

func isBraceKeyOrPrefixListing(cmd string, end int, allowCRLFCont bool) bool {
	if cmd[end] == '*' || cmd[end] == '@' {
		after := skipGuardLineConts(cmd, end+1, allowCRLFCont)
		return after < len(cmd) && cmd[after] == '}'
	}
	if cmd[end] != '[' {
		return false
	}
	afterBr := skipGuardLineConts(cmd, end+1, allowCRLFCont)
	if afterBr >= len(cmd) || (cmd[afterBr] != '@' && cmd[afterBr] != '*') {
		return false
	}
	closeBr := skipGuardLineConts(cmd, afterBr+1, allowCRLFCont)
	if closeBr >= len(cmd) || cmd[closeBr] != ']' {
		return false
	}
	afterClose := skipGuardLineConts(cmd, closeBr+1, allowCRLFCont)
	return afterClose < len(cmd) && cmd[afterClose] == '}'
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

func isValidBraceSequenceBody(body string) bool {
	_, ok, _ := parseBraceSequence(body)
	return ok
}

func parseBraceSequence(body string) ([]string, bool, bool) {
	if !strings.Contains(body, "..") {
		return nil, false, false
	}
	parts := strings.Split(body, "..")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, false, false
	}
	step, stepOver, ok := parseBraceSeqStep(parts)
	if !ok {
		return nil, false, false
	}
	if start, end, pad, isInt, intOver := parseBraceSeqInts(parts[0], parts[1]); isInt {
		if intOver || stepOver {
			return nil, true, true
		}
		return buildIntBraceSeq(start, end, step, pad)
	}
	if isBraceSeqLetters(parts[0], parts[1]) {
		if stepOver {
			return nil, true, true
		}
		return buildCharBraceSeq(parts[0][0], parts[1][0], step)
	}
	return nil, false, false
}

func parseBraceSeqStep(parts []string) (int64, bool, bool) {
	if len(parts) == 2 {
		return 1, false, true
	}
	if !isBraceIntToken(parts[2]) {
		return 0, false, false
	}
	step, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || step == math.MinInt64 {
		return 0, true, true
	}
	if step == 0 {
		return 1, false, true
	}
	if step < 0 {
		step = -step
	}
	return step, false, true
}

func parseBraceSeqInts(a, b string) (int64, int64, int, bool, bool) {
	if !isBraceIntToken(a) || !isBraceIntToken(b) {
		return 0, 0, 0, false, false
	}
	start, errA := strconv.ParseInt(a, 10, 64)
	end, errB := strconv.ParseInt(b, 10, 64)
	if errA != nil || errB != nil {
		return 0, 0, 0, true, true
	}
	pad := 0
	if hasBraceLeadingZero(a) || hasBraceLeadingZero(b) {
		pad = max(len(a), len(b))
	}
	return start, end, pad, true, false
}

func isBraceIntToken(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' || s[0] == '+' {
		if len(s) == 1 {
			return false
		}
		i = 1
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasBraceLeadingZero(s string) bool {
	s = strings.TrimPrefix(s, "-")
	return len(s) > 1 && s[0] == '0'
}

func isBraceSeqLetters(a, b string) bool {
	return len(a) == 1 && len(b) == 1 && isASCIILetterByte(a[0]) && isASCIILetterByte(b[0])
}

func isASCIILetterByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func buildIntBraceSeq(start, end, step int64, pad int) ([]string, bool, bool) {
	var dist uint64
	if end >= start {
		dist = uint64(end) - uint64(start)
	} else {
		dist = uint64(start) - uint64(end)
	}
	uStep := uint64(step)
	steps := dist / uStep
	overflow := steps >= maxBraceExpandItems
	n := maxBraceExpandItems
	if !overflow {
		n = int(steps) + 1
	}
	out := make([]string, 0, n)
	for k := range n {
		var val int64
		if end >= start {
			val = start + int64(uint64(k)*uStep)
		} else {
			val = start - int64(uint64(k)*uStep)
		}
		out = append(out, formatBraceSeqInt(val, pad))
	}
	return out, true, overflow
}

func formatBraceSeqInt(v int64, pad int) string {
	s := strconv.FormatInt(v, 10)
	if pad <= len(s) {
		return s
	}
	neg := strings.HasPrefix(s, "-")
	digits := strings.TrimPrefix(s, "-")
	zeros := strings.Repeat("0", pad-len(s))
	if neg {
		return "-" + zeros + digits
	}
	return zeros + digits
}

func buildCharBraceSeq(a, b byte, step int64) ([]string, bool, bool) {
	var dist int64
	if b >= a {
		dist = int64(b - a)
	} else {
		dist = int64(a - b)
	}
	n := int(dist/step) + 1
	if n > maxCharBraceExpandItems {
		n = maxCharBraceExpandItems
	}
	out := make([]string, 0, n)
	for k := range n {
		var ch byte
		if b >= a {
			ch = byte(int64(a) + int64(k)*step)
		} else {
			ch = byte(int64(a) - int64(k)*step)
		}
		out = append(out, escapeBraceSeqChar(ch))
	}
	overflow := n > maxBraceExpandItems || (a >= 'a') != (b >= 'a')
	return out, true, overflow
}

func escapeBraceSeqChar(ch byte) string {
	if ch == '\\' || ch == '`' {
		return "\\" + string(ch)
	}
	return string(ch)
}
