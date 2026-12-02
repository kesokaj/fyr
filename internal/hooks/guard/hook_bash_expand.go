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

func scanShellExpansionsDepth(cmd string, depth int) (bool, []string, bool) {
	if depth >= maxGuardBraceDepth {
		return false, nil, true
	}
	hasExp, unparsed, prevLogical := false, false, byte(0)
	var subs []string
	for i, q := 0, byte(0); i < len(cmd); i++ {
		var exp, u bool
		if q != 0 {
			i, q, prevLogical, exp, u = stepQuotedExpansion(cmd, i, q, prevLogical, &subs)
		} else {
			i, q, prevLogical, exp, u = stepUnquotedExpansion(cmd, i, prevLogical, depth, &subs)
		}
		hasExp, unparsed = hasExp || exp, unparsed || u
	}
	return hasExp, subs, unparsed
}

func stepQuotedExpansion(cmd string, i int, q, prevLogical byte, subs *[]string) (int, byte, byte, bool, bool) {
	if q == '"' {
		if next, exp, u, ok := captureDoubleQuotedSub(cmd, i, subs); ok {
			return next - 1, q, prevLogical, exp, u
		}
	}
	if i, q = readledger.AdvanceShellQuote(cmd, i, q); q == 0 {
		prevLogical = 1
	}
	return i, q, prevLogical, false, false
}

func stepUnquotedExpansion(cmd string, i int, prevLogical byte, depth int, subs *[]string) (int, byte, byte, bool, bool) {
	ch := cmd[i]
	if ch == '\\' {
		if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
			return next, 0, prevLogical, false, false
		}
		return min(i+1, len(cmd)-1), 0, 1, false, false
	}
	if ch == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '\'' {
			return j, '$', 1, false, false
		}
	}
	if ch == '\'' || ch == '"' {
		return i, ch, 1, false, false
	}
	if ch == '#' && isShellCommentBoundary(prevLogical) {
		return readledger.SkipLineComment(cmd, i), 0, 1, false, false
	}
	if next, nextPrev, exp, u, ok := captureUnquotedSub(cmd, i, prevLogical, depth, subs); ok {
		return next - 1, 0, nextPrev, exp, u
	}
	return i, 0, ch, false, false
}

func captureDoubleQuotedSub(cmd string, i int, subs *[]string) (int, bool, bool, bool) {
	if cmd[i] == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) {
			if cmd[j] == '(' {
				end, u := captureGuardParenSub(cmd, j+1, subs)
				return end, true, u, true
			}
			if cmd[j] == '{' {
				end, exp, u := scanGuardDoubleQuotedBraceParam(cmd, j+1, 0, subs)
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
			end, u := captureGuardParenSub(cmd, j+1, subs)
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
	end, u := captureGuardParenSub(cmd, i+1, subs)
	if prevLogical == '!' && end < len(cmd) && cmd[end] == '#' {
		lineEnd, tailExp := scanBangParenHashTail(cmd, end, depth, subs)
		return lineEnd, '\n', tailExp, true, true
	}
	nextPrev := byte(1)
	if end > i+1 && cmd[end-1] == ')' {
		nextPrev = ')'
	}
	return end, nextPrev, false, u, true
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
	end, u := scanBalancedParenAtom(cmd, start)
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
