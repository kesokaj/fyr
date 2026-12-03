package guard

import "github.com/kesokaj/fyr/internal/readledger"

// scanDollarParenAtom scans $(...) or $((...)) starting immediately after "$(".
// If the construct is a valid $((...)) arithmetic expansion closing with "))",
// bit-shift "<<" tokens inside it are not misclassified as heredocs.
func scanDollarParenAtom(cmd string, pos int) (int, bool) {
	if j := readledger.SkipLineContinuations(cmd, pos); j < len(cmd) && cmd[j] == '(' {
		if end, _, isArith, u := scanArithParenAtom(cmd, j+1); isArith {
			return end, u
		}
	}
	return scanBalancedParenAtom(cmd, pos)
}

// scanArithParenAtom attempts to scan an arithmetic ((...)) or $((...)) body
// starting immediately after the second "(". It returns isArith=true only when
// the balanced body closes with a matching "))" pair.
func scanArithParenAtom(cmd string, start int) (int, int, bool, bool) {
	sc := parenScanner{frames: []parenFrameKind{parenFrameArith}}
	for i := start; i < len(cmd); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(cmd, i, sc.q)
			sc.unparsed = sc.unparsed || u
			i, sc.q = next, nextQ
			if sc.q == 0 {
				sc.prevLogical = 1
			}
			continue
		}
		next, done := sc.stepUnquoted(cmd, i)
		if !done {
			i = next
			continue
		}
		closeIdx := next - 1
		if k := readledger.SkipLineContinuations(cmd, closeIdx+1); k < len(cmd) && cmd[k] == ')' {
			return k + 1, closeIdx, true, sc.unparsed || len(sc.heredocs) > 0
		}
		return 0, 0, false, false
	}
	return 0, 0, false, false
}

// captureGuardDollarParen scans $(...) or $((...)) starting after "$(".
// Arithmetic $((...)) extracts nested command/brace/backtick expansions without
// enqueueing the raw arithmetic expression itself as a subshell command.
func captureGuardDollarParen(cmd string, start, depth int, subs *[]string) (int, bool, bool) {
	if j := readledger.SkipLineContinuations(cmd, start); j < len(cmd) && cmd[j] == '(' {
		if end, innerEnd, isArith, u := scanArithParenAtom(cmd, j+1); isArith {
			_, innerU := scanArithExpansions(cmd[j+1:innerEnd], depth+1, subs)
			return end, true, u || innerU
		}
	}
	end, u := captureGuardParenSub(cmd, start, subs)
	return end, true, u
}

// scanArithExpansions scans an arithmetic expression body for nested command
// substitutions, backticks, and brace parameter expansions without treating
// bit-shift "<<" as a heredoc operator.
func scanArithExpansions(body string, depth int, subs *[]string) (bool, bool) {
	if depth >= maxGuardBraceDepth {
		return false, true
	}
	hasExp, unparsed := false, false
	for i, q := 0, byte(0); i < len(body); i++ {
		if q != 0 {
			var exp, u bool
			i, q, _, exp, u = stepQuotedExpansion(body, i, q, 1, subs)
			hasExp, unparsed = hasExp || exp, unparsed || u
			continue
		}
		var exp, u bool
		i, q, exp, u = stepArithExpansionByte(body, i, depth, subs)
		hasExp, unparsed = hasExp || exp, unparsed || u
	}
	return hasExp, unparsed
}

func stepArithExpansionByte(body string, i, depth int, subs *[]string) (int, byte, bool, bool) {
	switch ch := body[i]; ch {
	case '\\':
		if next, ok := readledger.SkipLineContinuation(body, i); ok {
			return next, 0, false, false
		}
		return min(i+1, len(body)-1), 0, false, false
	case '\'', '"':
		return i, ch, false, false
	case '`':
		end, u := captureGuardBacktick(body, i+1, false, subs)
		return end - 1, 0, true, u
	case '$':
		return stepArithExpansionDollar(body, i, depth, subs)
	default:
		return i, 0, false, false
	}
}

func stepArithExpansionDollar(body string, i, depth int, subs *[]string) (int, byte, bool, bool) {
	j := readledger.SkipLineContinuations(body, i+1)
	if j >= len(body) {
		return i, 0, false, false
	}
	switch body[j] {
	case '\'':
		return j, '$', false, false
	case '(':
		end, exp, u := captureGuardDollarParen(body, j+1, depth+1, subs)
		return end - 1, 0, exp, u
	case '{':
		end, exp, u := scanGuardUnquotedBraceParam(body, j+1, depth+1, subs)
		return end - 1, 0, exp, u
	default:
		return i, 0, false, false
	}
}

func advanceShellQuoteWithSub(s string, i int, q byte) (int, byte, bool) {
	if q == '$' {
		return advanceAnsiCQuote(s, i)
	}
	if q == '"' {
		if next, u, ok := advanceDoubleQuoteSub(s, i); ok {
			return next, q, u
		}
	}
	next, nextQ := readledger.AdvanceShellQuote(s, i, q)
	return next, nextQ, false
}

func advanceDoubleQuoteSub(s string, i int) (int, bool, bool) {
	if s[i] == '$' {
		j := readledger.SkipLineContinuations(s, i+1)
		if j < len(s) && s[j] == '(' {
			end, u := scanDollarParenAtom(s, j+1)
			return end - 1, u, true
		}
		if j < len(s) && s[j] == '{' {
			end, _, u := scanGuardDoubleQuotedBraceParam(s, j+1, 0, nil)
			return end - 1, u, true
		}
	}
	if s[i] == '`' {
		end, u := scanBacktickAtomChecked(s, i+1)
		return end - 1, u, true
	}
	return i, false, false
}
