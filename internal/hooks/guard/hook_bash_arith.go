package guard

import "github.com/kesokaj/fyr/internal/readledger"

// scanDollarParenAtom scans $(...) or $((...)) starting immediately after "$(".
// If the construct is a valid $((...)) arithmetic expansion closing with "))",
// bit-shift "<<" tokens inside it are not misclassified as heredocs.
func scanDollarParenAtom(cmd string, pos int) (int, bool) {
	return scanDollarParenAtomMode(cmd, pos, 0, true)
}

func scanDollarParenAtomDepth(cmd string, pos, depth int) (int, bool) {
	return scanDollarParenAtomMode(cmd, pos, depth, true)
}

func scanDollarParenAtomMode(cmd string, pos, depth int, allowCRLFCont bool) (int, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), true
	}
	if j := skipGuardLineConts(cmd, pos, allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
		if end, _, isArith, u := scanArithParenAtomMode(cmd, j+1, depth+1, allowCRLFCont); isArith {
			return end, u
		}
	}
	return scanBalancedParenAtomMode(cmd, pos, depth+1, allowCRLFCont)
}

// scanArithParenAtom attempts to scan an arithmetic ((...)) or $((...)) body
// starting immediately after the second "(". It returns isArith=true only when
// the balanced body closes with a matching "))" pair.
func scanArithParenAtom(cmd string, start int) (int, int, bool, bool) {
	return scanArithParenAtomMode(cmd, start, 0, true)
}

func scanArithParenAtomMode(cmd string, start, depth int, allowCRLFCont bool) (int, int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), start, false, true
	}
	sc := parenScanner{frames: []parenFrameKind{parenFrameArith}, nestDepth: depth, allowCRLFCont: allowCRLFCont}
	for i := start; i < len(cmd); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(cmd, i, sc.q, sc.nestDepth+1, allowCRLFCont)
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
		if k := skipGuardLineConts(cmd, closeIdx+1, allowCRLFCont); k < len(cmd) && cmd[k] == ')' {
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
	return captureGuardDollarParenMode(cmd, start, depth, true, subs)
}

func captureGuardDollarParenMode(cmd string, start, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	if j := skipGuardLineConts(cmd, start, allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
		if end, innerEnd, isArith, u := scanArithParenAtomMode(cmd, j+1, depth+1, allowCRLFCont); isArith {
			_, innerU := scanArithExpansions(cmd[j+1:innerEnd], depth+1, subs)
			return end, true, u || innerU
		}
	}
	end, u := captureGuardParenSubMode(cmd, start, depth+1, allowCRLFCont, subs)
	return end, true, u
}

// scanArithExpansions scans an arithmetic expression body under Bash
// double-quote expansion semantics: single quotes and $'...' do not suppress
// nested command substitutions, backticks, or ${...} expansions, and backslash
// escaping applies only to line continuations, \$, \`, and \\.
func scanArithExpansions(body string, depth int, subs *[]string) (bool, bool) {
	if depth >= maxGuardBraceDepth {
		return false, true
	}
	hasExp, unparsed := false, false
	for i := 0; i < len(body); i++ {
		var exp, u bool
		i, exp, u = stepArithExpansionByte(body, i, depth, subs)
		hasExp, unparsed = hasExp || exp, unparsed || u
	}
	return hasExp, unparsed
}

func stepArithExpansionByte(body string, i, depth int, subs *[]string) (int, bool, bool) {
	switch body[i] {
	case '\\':
		if next, ok := readledger.SkipLineContinuation(body, i); ok {
			return next, false, false
		}
		if i+1 < len(body) && (body[i+1] == '$' || body[i+1] == '`' || body[i+1] == '\\') {
			return i + 1, false, false
		}
		return i, false, false
	case '`':
		end, u := captureGuardBacktick(body, i+1, false, subs)
		return end - 1, true, u
	case '$':
		return stepArithExpansionDollar(body, i, depth, subs)
	default:
		return i, false, false
	}
}

func stepArithExpansionDollar(body string, i, depth int, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(body, i+1)
	if j >= len(body) {
		return i, false, false
	}
	switch body[j] {
	case '(':
		end, exp, u := captureGuardDollarParen(body, j+1, depth+1, subs)
		return end - 1, exp, u
	case '{':
		end, exp, u := scanGuardDoubleQuotedBraceParam(body, j+1, depth+1, subs)
		return end - 1, exp, u
	default:
		return i, false, false
	}
}

func advanceShellQuoteWithSub(s string, i int, q byte, depth int) (int, byte, bool) {
	return advanceShellQuoteWithSubMode(s, i, q, depth, true)
}

func advanceShellQuoteWithSubMode(s string, i int, q byte, depth int, allowCRLFCont bool) (int, byte, bool) {
	if q == '$' {
		return advanceAnsiCQuote(s, i)
	}
	if q == '"' {
		if next, u, ok := advanceDoubleQuoteSubMode(s, i, depth, allowCRLFCont); ok {
			return next, q, u
		}
		if s[i] == '\\' {
			if next, ok := skipGuardLineCont(s, i, allowCRLFCont); ok {
				return next, q, false
			}
			return min(i+1, len(s)-1), q, false
		}
	}
	next, nextQ := readledger.AdvanceShellQuote(s, i, q)
	return next, nextQ, false
}

func advanceDoubleQuoteSubMode(s string, i, depth int, allowCRLFCont bool) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(s) - 1, true, true
	}
	if s[i] == '$' {
		j := skipGuardLineConts(s, i+1, allowCRLFCont)
		if j < len(s) && s[j] == '(' {
			end, u := scanDollarParenAtomMode(s, j+1, depth+1, allowCRLFCont)
			return end - 1, u, true
		}
		if j < len(s) && s[j] == '{' {
			end, _, u := scanGuardDoubleQuotedBraceParam(s, j+1, depth+1, nil)
			return end - 1, u, true
		}
	}
	if s[i] == '`' {
		end, u := scanBacktickAtomCheckedMode(s, i+1, allowCRLFCont)
		return end - 1, u, true
	}
	return i, false, false
}
