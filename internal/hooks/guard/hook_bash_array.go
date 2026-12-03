package guard

import (
	"slices"
	"strings"
)

var arraySubscriptBuiltins = []string{
	"unset", "let", "declare", "typeset", "local", "export",
	"readonly", "printf", "read", "test", "[", "[[",
}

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
			return next, 0, ']', exp, u, false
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
	if hasUnquotedSubscriptControl(cmd[k+1 : end-1]) {
		return k, subExp, subU, true
	}
	return end - 1, subExp, subU, true
}

func hasUnquotedSubscriptControl(s string) bool {
	var q byte
	for i := 0; i < len(s); i++ {
		if q != 0 {
			if q == '"' && s[i] == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if s[i] == q {
				q = 0
			}
			continue
		}
		switch s[i] {
		case '\\':
			i++
		case '\'', '"':
			q = s[i]
		case ';', '\n', '(', '|', '&', '<', '>', '#':
			return true
		}
	}
	return false
}

func inspectBuiltinArraySubscripts(cmd string, args []string, depth int, chainSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	if !slices.Contains(arraySubscriptBuiltins, cmd) || len(args) == 0 {
		return "", false
	}
	needGuard := false
	for i, arg := range args {
		expr, ok := extractBuiltinArithExpr(cmd, arg, i)
		if !ok {
			continue
		}
		reason, subGuard := inspectArithExprArg(expr, depth, chainSep, exportedPrompt, allowCRLFCont)
		if reason != "" {
			return reason, false
		}
		needGuard = needGuard || subGuard
	}
	return "", needGuard
}

func extractBuiltinArithExpr(cmd, arg string, idx int) (string, bool) {
	if cmd == "let" {
		if idx == 0 && arg == "--" {
			return "", false
		}
		return arg, true
	}
	openIdx := strings.IndexByte(arg, '[')
	closeIdx := strings.LastIndexByte(arg, ']')
	if openIdx < 0 || closeIdx <= openIdx {
		return "", false
	}
	return arg[openIdx+1 : closeIdx], true
}

func inspectArithExprArg(expr string, depth int, chainSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	var subs []string
	_, unparsed := scanArithExpansionsMode(expr, 0, allowCRLFCont, &subs)
	if allowCRLFCont && strings.Contains(expr, "\\\r\n") {
		var lfSubs []string
		_, lfU := scanArithExpansionsMode(expr, 0, false, &lfSubs)
		subs = mergeUniqueStrings(subs, lfSubs)
		unparsed = unparsed || lfU
	}
	if unparsed {
		if reason := relayFailClosed("[RELAY_GUARD] malformed arithmetic subscript expansion denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false
		}
	}
	return inspectBashSubshells(subs, depth, chainSep, exportedPrompt, false)
}
