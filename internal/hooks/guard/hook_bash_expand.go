package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

// HasShellExpansionOutsideSingleQuotes reports whether cmd contains command/process substitution outside single quotes.
func HasShellExpansionOutsideSingleQuotes(cmd string) bool {
	hasExp, _ := scanShellExpansions(cmd)
	return hasExp
}

// ExtractSubshellCmds returns all subshell and command-substitution bodies found in cmd.
func ExtractSubshellCmds(cmd string) []string {
	_, subs := scanShellExpansions(cmd)
	return subs
}

func scanShellExpansions(cmd string) (bool, []string) {
	hasExp, prevLogical := false, byte(0)
	var subs []string
	for i, q := 0, byte(0); i < len(cmd); i++ {
		if q != 0 {
			var exp bool
			i, q, prevLogical, exp = stepQuotedExpansion(cmd, i, q, prevLogical, &subs)
			hasExp = hasExp || exp
			continue
		}
		var exp bool
		i, q, prevLogical, exp = stepUnquotedExpansion(cmd, i, prevLogical, &subs)
		hasExp = hasExp || exp
	}
	return hasExp, subs
}

func stepQuotedExpansion(cmd string, i int, q, prevLogical byte, subs *[]string) (int, byte, byte, bool) {
	if q == '"' {
		if next, ok := captureDoubleQuotedSub(cmd, i, subs); ok {
			return next - 1, q, prevLogical, true
		}
	}
	if i, q = readledger.AdvanceShellQuote(cmd, i, q); q == 0 {
		prevLogical = 1
	}
	return i, q, prevLogical, false
}

func stepUnquotedExpansion(cmd string, i int, prevLogical byte, subs *[]string) (int, byte, byte, bool) {
	ch := cmd[i]
	if ch == '\\' {
		if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
			return next, 0, prevLogical, false
		}
		return min(i+1, len(cmd)-1), 0, 1, false
	}
	if ch == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '\'' {
			return j, '$', 1, false
		}
	}
	if ch == '\'' || ch == '"' {
		return i, ch, 1, false
	}
	if ch == '#' && isShellCommentBoundary(prevLogical) {
		return readledger.SkipLineComment(cmd, i), 0, 1, false
	}
	if next, exp, ok := captureUnquotedSub(cmd, i, prevLogical, subs); ok {
		return next - 1, 0, 1, exp
	}
	return i, 0, ch, false
}

func captureDoubleQuotedSub(cmd string, i int, subs *[]string) (int, bool) {
	if cmd[i] == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '(' {
			end := scanBalancedParenAtom(cmd, j+1)
			appendInnerBody(cmd, j+1, end, ')', subs)
			return end, true
		}
	}
	if cmd[i] == '`' {
		end := scanBacktickAtom(cmd, i+1)
		appendBacktickBody(cmd, i+1, end, true, subs)
		return end, true
	}
	return i, false
}

func captureUnquotedSub(cmd string, i int, prevLogical byte, subs *[]string) (int, bool, bool) {
	ch := cmd[i]
	if ch == '$' || ch == '<' || ch == '>' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '(' {
			end := scanBalancedParenAtom(cmd, j+1)
			appendInnerBody(cmd, j+1, end, ')', subs)
			return end, true, true
		}
	}
	if ch == '`' {
		end := scanBacktickAtom(cmd, i+1)
		appendBacktickBody(cmd, i+1, end, false, subs)
		return end, true, true
	}
	if ch == '(' && prevLogical != '=' {
		end := scanBalancedParenAtom(cmd, i+1)
		appendInnerBody(cmd, i+1, end, ')', subs)
		return end, false, true
	}
	return i, false, false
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
