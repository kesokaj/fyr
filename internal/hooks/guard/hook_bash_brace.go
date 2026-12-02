package guard

import "github.com/kesokaj/fyr/internal/readledger"

const maxGuardBraceDepth = 16

func scanGuardDoubleQuotedBraceParam(cmd string, pos, depth int, subs *[]string) (int, bool, bool) {
	return scanGuardBraceParam(cmd, pos, depth, true, subs)
}

func scanGuardUnquotedBraceParam(cmd string, pos, depth int, subs *[]string) (int, bool, bool) {
	return scanGuardBraceParam(cmd, pos, depth, false, subs)
}

func scanGuardBraceParam(cmd string, pos, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed := false, false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var u bool
			i, u = stepGuardDQEscape(cmd, i)
			unparsed = unparsed || u
		case '}':
			return i + 1, hasExp, unparsed
		case '"':
			end, exp, u := scanGuardDQNestedDQ(cmd, i+1, depth+1, subs)
			i, hasExp, unparsed = end-1, hasExp || exp, unparsed || u
		case '\'':
			end, exp, u := scanGuardBraceSingleQuote(cmd, i+1, inDoubleQuote, subs)
			i, hasExp, unparsed = end-1, hasExp || exp, unparsed || u
		case '$':
			end, exp, u := stepGuardDQBraceDollar(cmd, i, depth, inDoubleQuote, subs)
			i, hasExp, unparsed = end, hasExp || exp, unparsed || u
		case '`':
			end, u := captureGuardBacktick(cmd, i+1, inDoubleQuote, subs)
			i, hasExp, unparsed = end-1, true, unparsed || u
		}
	}
	return len(cmd), hasExp, true
}

func stepGuardDQEscape(cmd string, i int) (int, bool) {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next, false
	}
	if i+1 < len(cmd) {
		return i + 1, false
	}
	return i, true
}

func scanGuardDQNestedDQ(cmd string, pos, depth int, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	hasExp, unparsed := false, false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var u bool
			i, u = stepGuardDQEscape(cmd, i)
			unparsed = unparsed || u
		case '"':
			return i + 1, hasExp, unparsed
		case '$':
			end, exp, u := stepGuardDQNestedDollar(cmd, i, depth, subs)
			i, hasExp, unparsed = end, hasExp || exp, unparsed || u
		case '`':
			end, u := captureGuardBacktick(cmd, i+1, true, subs)
			i, hasExp, unparsed = end-1, true, unparsed || u
		}
	}
	return len(cmd), hasExp, true
}

func stepGuardDQBraceDollar(cmd string, i, depth int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, false
	}
	switch cmd[j] {
	case '{':
		end, exp, u := scanGuardBraceParam(cmd, j+1, depth+1, inDoubleQuote, subs)
		return end - 1, exp, u
	case '(':
		end, u := captureGuardParenSub(cmd, j+1, subs)
		return end - 1, true, u
	case '\'':
		end, u := scanGuardDQAnsiC(cmd, j+1, inDoubleQuote)
		return end - 1, false, inDoubleQuote || u
	}
	return i, false, false
}

func stepGuardDQNestedDollar(cmd string, i, depth int, subs *[]string) (int, bool, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, false
	}
	if cmd[j] == '{' {
		end, exp, u := scanGuardBraceParam(cmd, j+1, depth+1, true, subs)
		return end - 1, exp, u
	}
	if cmd[j] == '(' {
		end, u := captureGuardParenSub(cmd, j+1, subs)
		return end - 1, true, u
	}
	return i, false, false
}

func scanGuardBraceSingleQuote(cmd string, pos int, inDoubleQuote bool, subs *[]string) (int, bool, bool) {
	if !inDoubleQuote {
		for i := pos; i < len(cmd); i++ {
			if cmd[i] == '\'' {
				return i + 1, false, false
			}
		}
		return len(cmd), false, true
	}
	return scanGuardDQSingleQuote(cmd, pos, subs)
}

func scanGuardDQSingleQuote(cmd string, pos int, subs *[]string) (int, bool, bool) {
	var localSubs []string
	var dst *[]string
	if subs != nil {
		dst = &localSubs
	}
	hasExp := false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\'':
			if subs != nil && len(localSubs) > 0 {
				*subs = append(*subs, localSubs...)
			}
			return i + 1, hasExp, true
		case '}', '\n':
			return pos, false, true
		case '$':
			if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '(' {
				end, _ := captureGuardParenSub(cmd, j+1, dst)
				i, hasExp = end-1, true
			}
		case '`':
			end, _ := captureGuardBacktick(cmd, i+1, true, dst)
			i, hasExp = end-1, true
		}
	}
	return pos, false, true
}

func scanGuardDQAnsiC(cmd string, pos int, stopAtBraceDQ bool) (int, bool) {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' && i+1 < len(cmd) {
			i++
			continue
		}
		if cmd[i] == '\'' {
			return i + 1, false
		}
		if stopAtBraceDQ && (cmd[i] == '}' || cmd[i] == '\n') {
			return pos, true
		}
	}
	if stopAtBraceDQ {
		return pos, true
	}
	return len(cmd), true
}

func captureGuardParenSub(cmd string, start int, subs *[]string) (int, bool) {
	end, u := scanBalancedParenAtom(cmd, start)
	if subs != nil {
		appendInnerBody(cmd, start, end, ')', subs)
	}
	return end, u
}

func captureGuardBacktick(cmd string, start int, inDoubleQuote bool, subs *[]string) (int, bool) {
	end, u := scanBacktickAtomChecked(cmd, start)
	if subs != nil {
		appendBacktickBody(cmd, start, end, inDoubleQuote, subs)
	}
	return end, u
}
