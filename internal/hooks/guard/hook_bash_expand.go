package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

// HasShellExpansionOutsideSingleQuotes reports whether cmd contains command/process substitution outside single quotes.
func HasShellExpansionOutsideSingleQuotes(cmd string) bool {
	hasExp, _, unparsed := scanShellExpansions(cmd)
	return hasExp || unparsed
}

// ExtractSubshellCmds returns all subshell and command-substitution bodies found in cmd.
func ExtractSubshellCmds(cmd string) []string {
	_, subs, _ := scanShellExpansions(cmd)
	return subs
}

func extractSubshellCmdsDetailed(cmd string) ([]string, bool) {
	_, subs, unparsed := scanShellExpansions(cmd)
	return subs, unparsed
}

func scanShellExpansions(cmd string) (bool, []string, bool) {
	return scanShellExpansionsDepth(cmd, 0)
}

type expandHeredoc struct {
	delim  readledger.HeredocDelim
	quoted bool
}

func scanShellExpansionsDepth(cmd string, depth int) (bool, []string, bool) {
	if depth >= maxGuardBraceDepth {
		return false, nil, true
	}
	hasExp, unparsed, prevLogical := false, false, byte(0)
	var subs []string
	var heredocs []expandHeredoc
	for i, q := 0, byte(0); i < len(cmd); i++ {
		var exp, u bool
		if q != 0 {
			i, q, prevLogical, exp, u = stepQuotedExpansion(cmd, i, q, prevLogical, depth, &subs)
		} else {
			i, q, prevLogical, heredocs, exp, u = stepUnquotedExpansion(cmd, i, prevLogical, depth, heredocs, &subs)
		}
		hasExp, unparsed = hasExp || exp, unparsed || u
	}
	return hasExp, subs, unparsed || len(heredocs) > 0
}

func stepQuotedExpansion(cmd string, i int, q, prevLogical byte, depth int, subs *[]string) (int, byte, byte, bool, bool) {
	if q == '$' {
		next, nextQ, u := advanceAnsiCQuote(cmd, i)
		if nextQ == 0 {
			prevLogical = 1
		}
		return next, nextQ, prevLogical, false, u
	}
	if q == '"' {
		if next, exp, u, ok := captureDoubleQuotedSub(cmd, i, depth, subs); ok {
			return next - 1, q, prevLogical, exp, u
		}
	}
	if i, q = readledger.AdvanceShellQuote(cmd, i, q); q == 0 {
		prevLogical = 1
	}
	return i, q, prevLogical, false, false
}

func stepUnquotedExpansion(cmd string, i int, prevLogical byte, depth int, heredocs []expandHeredoc, subs *[]string) (int, byte, byte, []expandHeredoc, bool, bool) {
	ch := cmd[i]
	if ch == '\\' {
		next, nextPrev := stepExpandBackslash(cmd, i, prevLogical)
		return next, 0, nextPrev, heredocs, false, false
	}
	if ch == '\n' && len(heredocs) > 0 {
		next, exp, u := processExpandHeredocs(cmd, i+1, depth, heredocs, subs)
		return next - 1, 0, '\n', nil, exp, u
	}
	if ch == '<' {
		if next, hd, nextPrev, u, ok := tryConsumeExpandHeredoc(cmd, i, heredocs); ok {
			return next, 0, nextPrev, hd, false, u
		}
	}
	if next, q, nextPrev, ok := stepExpandQuoteOrComment(cmd, i, prevLogical); ok {
		return next, q, nextPrev, heredocs, false, false
	}
	if next, nextPrev, exp, u, ok := captureUnquotedSub(cmd, i, prevLogical, depth, subs); ok {
		return next - 1, 0, nextPrev, heredocs, exp, u
	}
	return i, 0, ch, heredocs, false, false
}

func stepExpandBackslash(cmd string, i int, prevLogical byte) (int, byte) {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next, prevLogical
	}
	return min(i+1, len(cmd)-1), 1
}

func stepExpandQuoteOrComment(cmd string, i int, prevLogical byte) (int, byte, byte, bool) {
	ch := cmd[i]
	if ch == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '\'' {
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

func tryConsumeExpandHeredoc(cmd string, i int, heredocs []expandHeredoc) (int, []expandHeredoc, byte, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) || cmd[j] != '<' {
		return i, heredocs, 0, false, false
	}
	if k := readledger.SkipLineContinuations(cmd, j+1); k < len(cmd) && cmd[k] == '<' {
		return k, heredocs, '<', false, true
	}
	hd, next, ok := readledger.ParseHeredocDelimDetailed(cmd, j+1)
	if !ok {
		return j, heredocs, '<', true, true
	}
	quoted := isQuotedHeredocDelimRaw(cmd[j+1 : next])
	return next - 1, append(heredocs, expandHeredoc{delim: hd, quoted: quoted}), 1, false, true
}

func isQuotedHeredocDelimRaw(raw string) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' {
			if next, ok := readledger.SkipLineContinuation(raw, i); ok {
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

func processExpandHeredocs(cmd string, pos, depth int, heredocs []expandHeredoc, subs *[]string) (int, bool, bool) {
	hasExp, unparsed := false, false
	startPos := pos
	delims := make([]readledger.HeredocDelim, 0, len(heredocs))
	for _, h := range heredocs {
		delims = append(delims, h.delim)
		bodyEnd, ok := readledger.SkipHeredocBodiesChecked(cmd, startPos, delims)
		if !ok {
			if !h.quoted {
				exp, _ := scanUnquotedHeredocBody(cmd[pos:], depth+1, subs)
				hasExp = hasExp || exp
			}
			return len(cmd), hasExp, true
		}
		if !h.quoted {
			body := heredocBodyWithoutDelimLine(cmd, pos, bodyEnd)
			exp, u := scanUnquotedHeredocBody(body, depth+1, subs)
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

func scanUnquotedHeredocBody(body string, depth int, subs *[]string) (bool, bool) {
	if depth >= maxGuardBraceDepth {
		return false, true
	}
	hasExp, unparsed := false, false
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '\\':
			if next, ok := readledger.SkipLineContinuation(body, i); ok {
				i = next
			} else if i+1 < len(body) && (body[i+1] == '$' || body[i+1] == '`' || body[i+1] == '\\') {
				i++
			}
		case '$':
			end, exp, u := stepHeredocBodyDollar(body, i, depth, subs)
			i, hasExp, unparsed = end, hasExp || exp, unparsed || u
		case '`':
			end, u := captureGuardBacktick(body, i+1, false, subs)
			i, hasExp, unparsed = end-1, true, unparsed || u
		}
	}
	return hasExp, unparsed
}

func stepHeredocBodyDollar(body string, i, depth int, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(body, i+1)
	if j >= len(body) {
		return i, false, false
	}
	if body[j] == '(' {
		end, exp, u := captureGuardDollarParen(body, j+1, depth+1, subs)
		return end - 1, exp, u
	}
	if body[j] == '{' {
		end, exp, u := scanGuardDoubleQuotedBraceParam(body, j+1, depth+1, subs)
		return end - 1, exp, u
	}
	return i, false, false
}

func captureDoubleQuotedSub(cmd string, i, depth int, subs *[]string) (int, bool, bool, bool) {
	if cmd[i] == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) {
			if cmd[j] == '(' {
				end, exp, u := captureGuardDollarParen(cmd, j+1, depth+1, subs)
				return end, exp, u, true
			}
			if cmd[j] == '{' {
				end, exp, u := scanGuardDoubleQuotedBraceParam(cmd, j+1, depth+1, subs)
				return end, exp, u, true
			}
		}
	}
	if cmd[i] == '`' {
		end, u := captureGuardBacktick(cmd, i+1, true, subs)
		return end, true, u, true
	}
	return i, false, false, false
}

func captureUnquotedSub(cmd string, i int, prevLogical byte, depth int, subs *[]string) (int, byte, bool, bool, bool) {
	ch := cmd[i]
	if ch == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '{' {
			end, exp, u := scanGuardUnquotedBraceParam(cmd, j+1, depth+1, subs)
			return end, 1, exp, u, true
		}
	}
	if ch == '$' || ch == '<' || ch == '>' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '(' {
			if ch == '$' {
				end, exp, u := captureGuardDollarParen(cmd, j+1, depth+1, subs)
				return end, 1, exp, u, true
			}
			end, u := captureGuardParenSub(cmd, j+1, depth+1, subs)
			return end, 1, true, u, true
		}
	}
	if ch == '`' {
		end, u := captureGuardBacktick(cmd, i+1, false, subs)
		return end, 1, true, u, true
	}
	if ch == '(' && prevLogical != '=' {
		return captureUnquotedOpenParen(cmd, i, prevLogical, depth, subs)
	}
	return i, 1, false, false, false
}

func captureUnquotedOpenParen(cmd string, i int, prevLogical byte, depth int, subs *[]string) (int, byte, bool, bool, bool) {
	if prevLogical == '@' || prevLogical == '*' || prevLogical == '+' || prevLogical == '?' {
		end, exp, u := scanExtglobExpansions(cmd, i+1, depth, subs)
		return end, 1, exp, u, true
	}
	if prevLogical != '!' {
		if end, exp, u, ok := tryCaptureArithOpenParen(cmd, i, depth, subs); ok {
			return end, ')', exp, u, true
		}
	}
	end, u := captureGuardParenSub(cmd, i+1, depth+1, subs)
	if prevLogical == '!' {
		return finishBangOpenParen(cmd, i, end, depth, u, subs)
	}
	nextPrev := byte(1)
	if end > i+1 && cmd[end-1] == ')' {
		nextPrev = ')'
	}
	return end, nextPrev, false, u, true
}

func tryCaptureArithOpenParen(cmd string, i, depth int, subs *[]string) (int, bool, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) || cmd[j] != '(' {
		return 0, false, false, false
	}
	end, innerEnd, isArith, u := scanArithParenAtomDepth(cmd, j+1, depth+1)
	if !isArith {
		return 0, false, false, false
	}
	innerExp, innerU := scanArithExpansions(cmd[j+1:innerEnd], depth+1, subs)
	return end, innerExp, u || innerU, true
}

func finishBangOpenParen(cmd string, i, end, depth int, u bool, subs *[]string) (int, byte, bool, bool, bool) {
	innerExp, innerU := scanBangParenInnerExpansions(cmd, i+1, end, depth)
	if end < len(cmd) && cmd[end] == '#' {
		lineEnd, tailExp := scanBangParenHashTail(cmd, end, depth, subs)
		return lineEnd, '\n', innerExp || tailExp, true, true
	}
	nextPrev := byte(1)
	if end > i+1 && cmd[end-1] == ')' {
		nextPrev = ')'
	}
	return end, nextPrev, innerExp, u || innerU, true
}

func scanBangParenInnerExpansions(cmd string, start, end, depth int) (bool, bool) {
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == ')' {
		bodyEnd--
	}
	if bodyEnd <= start {
		return false, false
	}
	innerExp, _, innerU := scanShellExpansionsDepth(cmd[start:bodyEnd], depth+1)
	return innerExp, innerU
}

func scanBangParenHashTail(cmd string, start, depth int, subs *[]string) (int, bool) {
	lineEnd := readledger.SkipLineComment(cmd, start) + 1
	tail := strings.TrimSpace(cmd[start+1 : lineEnd])
	if tail == "" {
		return lineEnd, false
	}
	tailExp, _, _ := scanShellExpansionsDepth(tail, depth+1)
	if subs != nil {
		*subs = append(*subs, tail)
	}
	return lineEnd, tailExp
}

func scanExtglobExpansions(cmd string, start, depth int, subs *[]string) (int, bool, bool) {
	end, u := scanBalancedParenAtomDepth(cmd, start, depth+1)
	bodyEnd := end
	if bodyEnd > start && cmd[bodyEnd-1] == ')' {
		bodyEnd--
	}
	if bodyEnd <= start {
		return end, false, u
	}
	innerExp, innerSubs, innerU := scanShellExpansionsDepth(cmd[start:bodyEnd], depth+1)
	if subs != nil {
		*subs = append(*subs, innerSubs...)
	}
	return end, innerExp, u || innerU
}
