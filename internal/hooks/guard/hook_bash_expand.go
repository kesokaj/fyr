package guard

import (
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

// HasShellExpansionOutsideSingleQuotes reports whether cmd contains command/process substitution outside single quotes.
func HasShellExpansionOutsideSingleQuotes(cmd string) bool {
	hasExp, _, unparsed := scanShellExpansionsMode(cmd, 0, true)
	if hasExp || unparsed {
		return true
	}
	if strings.Contains(cmd, "\\\r\n") {
		lfExp, _, lfUnparsed := scanShellExpansionsMode(cmd, 0, false)
		return lfExp || lfUnparsed
	}
	return false
}

// ExtractSubshellCmds returns all subshell and command-substitution bodies found in cmd.
func ExtractSubshellCmds(cmd string) []string {
	subs, _ := extractSubshellCmdsDetailed(cmd)
	return subs
}

func extractSubshellCmdsDetailed(cmd string) ([]string, bool) {
	_, subs, unparsed := scanShellExpansionsMode(cmd, 0, true)
	if strings.Contains(cmd, "\\\r\n") {
		_, lfSubs, lfUnparsed := scanShellExpansionsMode(cmd, 0, false)
		subs = mergeUniqueStrings(subs, lfSubs)
		unparsed = unparsed || lfUnparsed
	}
	return subs, unparsed
}

func mergeUniqueStrings(base, extra []string) []string {
	for _, s := range extra {
		if !slices.Contains(base, s) {
			base = append(base, s)
		}
	}
	return base
}

type expandHeredoc struct {
	delim  readledger.HeredocDelim
	quoted bool
}

type expandScanCtx struct {
	depth         int
	allowCRLFCont bool
	subs          *[]string
}

func scanShellExpansionsMode(cmd string, depth int, allowCRLFCont bool) (bool, []string, bool) {
	if depth >= maxGuardBraceDepth {
		return false, nil, true
	}
	hasExp, unparsed, prevLogical := false, false, byte(0)
	var subs []string
	var heredocs []expandHeredoc
	ctx := expandScanCtx{depth: depth, allowCRLFCont: allowCRLFCont, subs: &subs}
	for i, q := 0, byte(0); i < len(cmd); i++ {
		var exp, u bool
		if q != 0 {
			i, q, prevLogical, exp, u = ctx.stepQuoted(cmd, i, q, prevLogical)
		} else {
			i, q, prevLogical, heredocs, exp, u = ctx.stepUnquoted(cmd, i, prevLogical, heredocs)
		}
		hasExp, unparsed = hasExp || exp, unparsed || u
	}
	return hasExp, mergeUniqueStrings(nil, subs), unparsed || len(heredocs) > 0
}

func (ctx expandScanCtx) stepQuoted(cmd string, i int, q, prevLogical byte) (int, byte, byte, bool, bool) {
	if q == '$' {
		next, nextQ, u := advanceAnsiCQuote(cmd, i)
		if nextQ == 0 {
			prevLogical = 1
		}
		return next, nextQ, prevLogical, false, u
	}
	if q == '"' {
		if next, exp, u, ok := ctx.captureDoubleQuotedSub(cmd, i); ok {
			return next - 1, q, prevLogical, exp, u
		}
		if cmd[i] == '\\' {
			if next, ok := skipGuardLineCont(cmd, i, ctx.allowCRLFCont); ok {
				return next, q, prevLogical, false, false
			}
			return min(i+1, len(cmd)-1), q, prevLogical, false, false
		}
	}
	if i, q = advanceGuardShellQuote(cmd, i, q, ctx.allowCRLFCont); q == 0 {
		prevLogical = 1
	}
	return i, q, prevLogical, false, false
}

func (ctx expandScanCtx) stepUnquoted(cmd string, i int, prevLogical byte, heredocs []expandHeredoc) (int, byte, byte, []expandHeredoc, bool, bool) {
	ch := cmd[i]
	if ch == '\\' {
		next, nextPrev := stepExpandBackslash(cmd, i, prevLogical, ctx.allowCRLFCont)
		return next, 0, nextPrev, heredocs, false, false
	}
	if ch == '\n' && len(heredocs) > 0 {
		next, exp, u := ctx.processHeredocs(cmd, i+1, heredocs)
		return next - 1, 0, '\n', nil, exp, u
	}
	if ch == '<' {
		if next, hd, nextPrev, u, ok := ctx.tryConsumeHeredoc(cmd, i, heredocs); ok {
			return next, 0, nextPrev, hd, false, u
		}
	}
	if next, q, nextPrev, ok := stepExpandQuoteOrComment(cmd, i, prevLogical, ctx.allowCRLFCont); ok {
		return next, q, nextPrev, heredocs, false, false
	}
	if next, nextPrev, exp, u, ok := ctx.tryScanArraySubscript(cmd, i, prevLogical); ok {
		return next - 1, 0, nextPrev, heredocs, exp, u
	}
	if next, nextPrev, exp, u, ok := ctx.captureUnquotedSub(cmd, i, prevLogical); ok {
		return next - 1, 0, nextPrev, heredocs, exp, u
	}
	return i, 0, ch, heredocs, false, false
}

func isArrayAssignBoundary(prev byte) bool {
	return prev == 0 || strings.ContainsRune(" \t\n;|&({)", rune(prev))
}

func (ctx expandScanCtx) tryScanArraySubscript(cmd string, i int, prevLogical byte) (int, byte, bool, bool, bool) {
	if !isArrayAssignBoundary(prevLogical) || !isIdentStartByte(cmd[i]) {
		return i, prevLogical, false, false, false
	}
	k := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	for k < len(cmd) && isIdentPartByte(cmd[k]) {
		k = skipGuardLineConts(cmd, k+1, ctx.allowCRLFCont)
	}
	if k >= len(cmd) || cmd[k] != '[' {
		return i, prevLogical, false, false, false
	}
	var subSubs []string
	end, subExp, subU := scanGuardBraceSubscriptMode(cmd, k+1, ctx.depth+1, false, false, ctx.allowCRLFCont, &subSubs)
	if end <= k+1 || end > len(cmd) || cmd[end-1] != ']' {
		return i, prevLogical, false, false, false
	}
	if ctx.subs != nil {
		*ctx.subs = mergeUniqueStrings(*ctx.subs, subSubs)
	}
	return k + 1, '[', subExp, subU, true
}

func hasArrayAssignOpAt(cmd string, pos int, allowCRLFCont bool) bool {
	m := skipGuardLineConts(cmd, pos, allowCRLFCont)
	if m >= len(cmd) {
		return false
	}
	if cmd[m] == '=' {
		return true
	}
	if cmd[m] == '+' {
		m2 := skipGuardLineConts(cmd, m+1, allowCRLFCont)
		return m2 < len(cmd) && cmd[m2] == '='
	}
	return false
}

func stepExpandBackslash(cmd string, i int, prevLogical byte, allowCRLFCont bool) (int, byte) {
	if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
		return next, prevLogical
	}
	return min(i+1, len(cmd)-1), 1
}

func stepExpandQuoteOrComment(cmd string, i int, prevLogical byte, allowCRLFCont bool) (int, byte, byte, bool) {
	ch := cmd[i]
	if ch == '$' {
		if j := skipGuardLineConts(cmd, i+1, allowCRLFCont); j < len(cmd) && cmd[j] == '\'' {
			return j, '$', 1, true
		}
	}
	if ch == '\'' || ch == '"' {
		return i, ch, 1, true
	}
	if ch == '#' && isShellCommentBoundary(prevLogical) {
		return readledger.SkipLineComment(cmd, i), 0, 1, true
	}
	return i, 0, prevLogical, false
}

func (ctx expandScanCtx) tryConsumeHeredoc(cmd string, i int, heredocs []expandHeredoc) (int, []expandHeredoc, byte, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '<' {
		return i, heredocs, 0, false, false
	}
	if k := skipGuardLineConts(cmd, j+1, ctx.allowCRLFCont); k < len(cmd) && cmd[k] == '<' {
		return k, heredocs, '<', false, true
	}
	hd, next, ok := parseGuardHeredocDelim(cmd, j+1, ctx.allowCRLFCont)
	if !ok {
		return j, heredocs, '<', true, true
	}
	quoted := isQuotedHeredocDelimRaw(cmd[j+1:next], ctx.allowCRLFCont)
	return next - 1, append(heredocs, expandHeredoc{delim: hd, quoted: quoted}), 1, false, true
}

func isQuotedHeredocDelimRaw(raw string, allowCRLFCont bool) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' {
			if next, ok := skipGuardLineCont(raw, i, allowCRLFCont); ok {
				i = next
				continue
			}
			return true
		}
		if raw[i] == '\'' || raw[i] == '"' {
			return true
		}
	}
	return false
}

func (ctx expandScanCtx) processHeredocs(cmd string, pos int, heredocs []expandHeredoc) (int, bool, bool) {
	hasExp, unparsed := false, false
	for _, h := range heredocs {
		bodyEnd, ok := readledger.SkipHeredocBodiesChecked(cmd, pos, []readledger.HeredocDelim{h.delim})
		if !ok {
			if !h.quoted {
				exp, _ := ctx.scanUnquotedHeredocBody(cmd[pos:])
				hasExp = hasExp || exp
			}
			return len(cmd), hasExp, true
		}
		if !h.quoted {
			body := heredocBodyWithoutDelimLine(cmd, pos, bodyEnd)
			exp, u := ctx.scanUnquotedHeredocBody(body)
			hasExp, unparsed = hasExp || exp, unparsed || u
		}
		pos = bodyEnd
	}
	return pos, hasExp, unparsed
}

func heredocBodyWithoutDelimLine(cmd string, bodyStart, bodyEnd int) string {
	end := bodyEnd
	if end > bodyStart && cmd[end-1] == '\n' {
		end--
	}
	if nl := strings.LastIndexByte(cmd[bodyStart:end], '\n'); nl >= 0 {
		return cmd[bodyStart : bodyStart+nl+1]
	}
	return ""
}

const maxDelayedEvalHeredocBytes = 64 * 1024

func extractAllHeredocBodiesCapped(cmd string, allowCRLFCont bool, remaining *int) ([]string, bool) {
	if !strings.Contains(cmd, "<<") {
		return nil, false
	}
	var bodies []string
	var heredocs []readledger.HeredocDelim
	var q, prev byte
	for i := 0; i < len(cmd); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(cmd, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			if q == 0 {
				prev = 1
			}
			continue
		}
		if cmd[i] == '\n' && len(heredocs) > 0 {
			var hitCap bool
			i, bodies, hitCap = collectHeredocBodiesAt(cmd, i+1, heredocs, bodies, remaining)
			heredocs, prev = nil, '\n'
			if hitCap {
				return bodies, true
			}
			continue
		}
		i, q, prev, heredocs = stepExtractHeredocUnquoted(cmd, i, prev, heredocs, allowCRLFCont)
	}
	return bodies, false
}

func stepExtractHeredocUnquoted(cmd string, i int, prev byte, heredocs []readledger.HeredocDelim, allowCRLFCont bool) (int, byte, byte, []readledger.HeredocDelim) {
	if cmd[i] == '\\' {
		next, nextPrev := stepExpandBackslash(cmd, i, prev, allowCRLFCont)
		return next, 0, nextPrev, heredocs
	}
	if next, q, nextPrev, ok := stepExpandQuoteOrComment(cmd, i, prev, allowCRLFCont); ok {
		return next, q, nextPrev, heredocs
	}
	if cmd[i] == '<' {
		j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
		if j < len(cmd) && cmd[j] == '<' {
			if k := skipGuardLineConts(cmd, j+1, allowCRLFCont); k < len(cmd) && cmd[k] == '<' {
				return k, 0, '<', heredocs
			}
			if hd, next, ok := parseGuardHeredocDelim(cmd, j+1, allowCRLFCont); ok {
				return next - 1, 0, 1, append(heredocs, hd)
			}
			return j, 0, '<', heredocs
		}
	}
	return i, 0, cmd[i], heredocs
}

func collectHeredocBodiesAt(cmd string, pos int, heredocs []readledger.HeredocDelim, bodies []string, remaining *int) (int, []string, bool) {
	for _, hd := range heredocs {
		bodyEnd, ok := readledger.SkipHeredocBodiesChecked(cmd, pos, []readledger.HeredocDelim{hd})
		if !ok {
			out, capped := appendCappedHeredocBody(bodies, cmd[pos:], remaining)
			return len(cmd) - 1, out, capped
		}
		var capped bool
		bodies, capped = appendCappedHeredocBody(bodies, heredocBodyWithoutDelimLine(cmd, pos, bodyEnd), remaining)
		if capped {
			return bodyEnd - 1, bodies, true
		}
		pos = bodyEnd
	}
	return pos - 1, bodies, false
}

func appendCappedHeredocBody(bodies []string, body string, remaining *int) ([]string, bool) {
	if body == "" {
		return bodies, false
	}
	if len(body) > *remaining {
		if *remaining > 0 {
			bodies = append(bodies, body[:*remaining])
			*remaining = 0
		}
		return bodies, true
	}
	*remaining -= len(body)
	return append(bodies, body), false
}

func (ctx expandScanCtx) scanUnquotedHeredocBody(body string) (bool, bool) {
	if ctx.depth+1 >= maxGuardBraceDepth {
		return false, true
	}
	hasExp, unparsed := false, false
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '\\':
			if next, ok := skipGuardLineCont(body, i, ctx.allowCRLFCont); ok {
				i = next
			} else if i+1 < len(body) && (body[i+1] == '$' || body[i+1] == '`' || body[i+1] == '\\') {
				i++
			}
		case '$':
			end, exp, u := ctx.stepHeredocBodyDollar(body, i)
			i, hasExp, unparsed = end, hasExp || exp, unparsed || u
		case '`':
			end, u := captureGuardBacktickMode(body, i+1, false, ctx.allowCRLFCont, ctx.subs)
			i, hasExp, unparsed = end-1, true, unparsed || u
		}
	}
	return hasExp, unparsed
}

func (ctx expandScanCtx) stepHeredocBodyDollar(body string, i int) (int, bool, bool) {
	j := skipGuardLineConts(body, i+1, ctx.allowCRLFCont)
	if j >= len(body) {
		return i, false, false
	}
	if body[j] == '(' {
		end, exp, u := captureGuardDollarParenMode(body, j+1, ctx.depth+2, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	}
	if body[j] == '{' {
		end, exp, u := scanGuardDoubleQuotedBraceParamMode(body, j+1, ctx.depth+2, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	}
	if body[j] == '[' {
		end, exp, u := captureGuardDollarBracketMode(body, j+1, ctx.depth+2, ctx.allowCRLFCont, ctx.subs)
		return end - 1, exp, u
	}
	return i, false, false
}

func (ctx expandScanCtx) captureDoubleQuotedSub(cmd string, i int) (int, bool, bool, bool) {
	if cmd[i] == '$' {
		if j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont); j < len(cmd) {
			if cmd[j] == '(' {
				end, exp, u := captureGuardDollarParenMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
				return end, exp, u, true
			}
			if cmd[j] == '{' {
				end, exp, u := scanGuardDoubleQuotedBraceParamMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
				return end, exp, u, true
			}
			if cmd[j] == '[' {
				end, exp, u := captureGuardDollarBracketMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
				return end, exp, u, true
			}
		}
	}
	if cmd[i] == '`' {
		end, u := captureGuardBacktickMode(cmd, i+1, true, ctx.allowCRLFCont, ctx.subs)
		return end, true, u, true
	}
	return i, false, false, false
}

func (ctx expandScanCtx) captureUnquotedSub(cmd string, i int, prevLogical byte) (int, byte, bool, bool, bool) {
	switch ch := cmd[i]; ch {
	case '$', '<', '>':
		return ctx.captureUnquotedSigilSub(cmd, i, ch)
	case '`':
		end, u := captureGuardBacktickMode(cmd, i+1, false, ctx.allowCRLFCont, ctx.subs)
		return end, 1, true, u, true
	case '(':
		return ctx.captureUnquotedOpenParen(cmd, i, prevLogical)
	default:
		return i, 1, false, false, false
	}
}

func (ctx expandScanCtx) captureUnquotedSigilSub(cmd string, i int, ch byte) (int, byte, bool, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) {
		return i, 1, false, false, false
	}
	if ch == '$' && cmd[j] == '{' {
		end, exp, u := scanGuardUnquotedBraceParamMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end, 1, exp, u, true
	}
	if ch == '$' && cmd[j] == '[' {
		end, exp, u := captureGuardDollarBracketMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end, 1, exp, u, true
	}
	if cmd[j] != '(' {
		return i, 1, false, false, false
	}
	if ch == '$' {
		end, exp, u := captureGuardDollarParenMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
		return end, 1, exp, u, true
	}
	end, u := captureGuardParenSubMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	return end, 1, true, u, true
}

func (ctx expandScanCtx) captureUnquotedOpenParen(cmd string, i int, prevLogical byte) (int, byte, bool, bool, bool) {
	if prevLogical == '=' {
		return ctx.scanCompoundArrayLiteral(cmd, i+1)
	}
	if prevLogical == '@' || prevLogical == '*' || prevLogical == '+' || prevLogical == '?' {
		end, exp, u := ctx.scanExtglobExpansions(cmd, i+1)
		return end, 1, exp, u, true
	}
	if prevLogical != '!' {
		if end, exp, u, ok := ctx.tryCaptureArithOpenParen(cmd, i); ok {
			return end, ')', exp, u, true
		}
	}
	end, u := captureGuardParenSubMode(cmd, i+1, ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	if prevLogical == '!' {
		return ctx.finishBangOpenParen(cmd, i, end, u)
	}
	nextPrev := byte(1)
	if end > i+1 && cmd[end-1] == ')' {
		nextPrev = ')'
	}
	return end, nextPrev, false, u, true
}

func (ctx expandScanCtx) tryCaptureArithOpenParen(cmd string, i int) (int, bool, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, ctx.allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '(' {
		return 0, false, false, false
	}
	end, innerEnd, isArith, u := scanArithParenAtomMode(cmd, j+1, ctx.depth+1, ctx.allowCRLFCont)
	if !isArith {
		return 0, false, false, false
	}
	innerExp, innerU := scanArithExpansionsMode(cmd[j+1:innerEnd], ctx.depth+1, ctx.allowCRLFCont, ctx.subs)
	return end, innerExp, u || innerU, true
}

func (ctx expandScanCtx) finishBangOpenParen(cmd string, i, end int, u bool) (int, byte, bool, bool, bool) {
	innerExp, innerU := ctx.scanBangParenInnerExpansions(cmd, i+1, end)
	if end < len(cmd) && cmd[end] == '#' {
		lineEnd, tailExp := ctx.scanBangParenHashTail(cmd, end)
		return lineEnd, '\n', innerExp || tailExp, true, true
	}
	nextPrev := byte(1)
	if end > i+1 && cmd[end-1] == ')' {
		nextPrev = ')'
	}
	return end, nextPrev, innerExp, u || innerU, true
}

func (ctx expandScanCtx) scanBangParenInnerExpansions(cmd string, start, end int) (bool, bool) {
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == ')' {
		bodyEnd--
	}
	if bodyEnd <= start {
		return false, false
	}
	innerExp, _, innerU := scanShellExpansionsMode(cmd[start:bodyEnd], ctx.depth+1, ctx.allowCRLFCont)
	return innerExp, innerU
}

func (ctx expandScanCtx) scanBangParenHashTail(cmd string, start int) (int, bool) {
	lineEnd := readledger.SkipLineComment(cmd, start) + 1
	tail := strings.TrimSpace(cmd[start+1 : lineEnd])
	if tail == "" {
		return lineEnd, false
	}
	tailExp, _, _ := scanShellExpansionsMode(tail, ctx.depth+1, ctx.allowCRLFCont)
	if ctx.subs != nil {
		*ctx.subs = append(*ctx.subs, tail)
	}
	return lineEnd, tailExp
}

func (ctx expandScanCtx) scanExtglobExpansions(cmd string, start int) (int, bool, bool) {
	end, u := scanBalancedParenAtomMode(cmd, start, ctx.depth+1, ctx.allowCRLFCont)
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == ')' {
		bodyEnd--
	}
	if bodyEnd <= start {
		return end, false, u
	}
	innerExp, innerSubs, innerU := scanShellExpansionsMode(cmd[start:bodyEnd], ctx.depth+1, ctx.allowCRLFCont)
	if ctx.subs != nil {
		*ctx.subs = append(*ctx.subs, innerSubs...)
	}
	return end, innerExp, u || innerU
}
