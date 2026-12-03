package readledger

const maxDoubleQuotedBraceDepth = 16

// AdvanceShellQuote steps one byte inside a single-, double-, or ANSI-C ($'...') quoted shell span.
func AdvanceShellQuote(cmd string, i int, q byte) (int, byte) {
	return advanceShellQuoteDepth(cmd, i, q, 0)
}

func advanceShellQuoteDepth(cmd string, i int, q byte, depth int) (int, byte) {
	if next, ok := advanceDoubleQuoteBraceDepth(cmd, i, q, depth); ok {
		return next, q
	}
	if q == '"' && cmd[i] == '\\' {
		if next, ok := SkipLineContinuation(cmd, i); ok {
			return next, q
		}
	}
	if (q == '"' || q == '$') && cmd[i] == '\\' && i+1 < len(cmd) {
		return i + 1, q
	}
	if (q == '$' && cmd[i] == '\'') || (q != '$' && cmd[i] == q) {
		return i, 0
	}
	return i, q
}

func advanceDoubleQuoteBraceDepth(cmd string, i int, q byte, depth int) (int, bool) {
	if q != '"' || cmd[i] != '$' {
		return i, false
	}
	j := SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) || cmd[j] != '{' {
		return i, false
	}
	end, _, _ := scanBraceParamDepth(cmd, j+1, depth+1, true)
	return end - 1, true
}

// ScanDoubleQuotedBraceParam scans a ${...} parameter expansion starting at pos
// (immediately after "${") inside a double-quoted shell span.
func ScanDoubleQuotedBraceParam(cmd string, pos int) (int, bool, bool) {
	return scanBraceParamDepth(cmd, pos, 0, true)
}

// ScanUnquotedBraceParam scans an unquoted ${...} parameter expansion starting at pos
// (immediately after "${").
func ScanUnquotedBraceParam(cmd string, pos int) (int, bool, bool) {
	return scanBraceParamDepth(cmd, pos, 0, false)
}

func scanBraceParamDepth(cmd string, pos, depth int, inDoubleQuote bool) (int, bool, bool) {
	if depth >= maxDoubleQuotedBraceDepth {
		return len(cmd), false, false
	}
	hasSub, ok := false, true
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var escOK bool
			i, escOK = stepDQBraceEscape(cmd, i)
			ok = ok && escOK
		case '}':
			return i + 1, hasSub, ok
		case '"':
			end, sub, qOK := scanDQBraceNestedDoubleQuote(cmd, i+1, depth+1)
			i, hasSub, ok = end-1, hasSub || sub, ok && qOK
		case '\'':
			end, sub, sqOK := scanBraceSingleQuote(cmd, i+1, inDoubleQuote)
			i, hasSub, ok = end-1, hasSub || sub, ok && sqOK
		case '$':
			end, sub, dOK := stepDQBraceDollar(cmd, i, depth, inDoubleQuote)
			i, hasSub, ok = end, hasSub || sub, ok && dOK
		case '`':
			end, btOK := scanDQBacktickEnd(cmd, i+1)
			i, hasSub, ok = end-1, true, ok && btOK
		}
	}
	return len(cmd), hasSub, false
}

func stepDQBraceEscape(cmd string, i int) (int, bool) {
	if next, ok := SkipLineContinuation(cmd, i); ok {
		return next, next-i == 1
	}
	if i+1 < len(cmd) {
		return i + 1, cmd[i+1] != 0
	}
	return i, false
}

func scanDQBraceNestedDoubleQuote(cmd string, pos, depth int) (int, bool, bool) {
	if depth >= maxDoubleQuotedBraceDepth {
		return len(cmd), false, false
	}
	hasSub, ok := false, true
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var escOK bool
			i, escOK = stepDQBraceEscape(cmd, i)
			ok = ok && escOK
		case '"':
			return i + 1, hasSub, ok
		case '$':
			end, sub, dOK := stepDQNestedDollar(cmd, i, depth)
			i, hasSub, ok = end, hasSub || sub, ok && dOK
		case '`':
			end, btOK := scanDQBacktickEnd(cmd, i+1)
			i, hasSub, ok = end-1, true, ok && btOK
		}
	}
	return len(cmd), hasSub, false
}

func stepDQBraceDollar(cmd string, i, depth int, inDoubleQuote bool) (int, bool, bool) {
	j := SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, true
	}
	switch cmd[j] {
	case '{':
		end, sub, ok := scanBraceParamDepth(cmd, j+1, depth+1, inDoubleQuote)
		return end - 1, sub, ok
	case '\'':
		end, ok := scanDQAnsiCQuoteEnd(cmd, j+1, inDoubleQuote)
		return end - 1, false, !inDoubleQuote && ok
	case '(':
		end, _ := scanDQBalancedParen(cmd, j+1, depth+1)
		return end - 1, true, false
	}
	return i, false, true
}

func stepDQNestedDollar(cmd string, i, depth int) (int, bool, bool) {
	j := SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false, true
	}
	if cmd[j] == '{' {
		end, sub, ok := scanBraceParamDepth(cmd, j+1, depth+1, true)
		return end - 1, sub, ok
	}
	if cmd[j] == '(' {
		end, _ := scanDQBalancedParen(cmd, j+1, depth+1)
		return end - 1, true, false
	}
	return i, false, true
}

func scanBraceSingleQuote(cmd string, pos int, inDoubleQuote bool) (int, bool, bool) {
	if !inDoubleQuote {
		for i := pos; i < len(cmd); i++ {
			if cmd[i] == '\'' {
				return i + 1, false, true
			}
		}
		return len(cmd), false, false
	}
	return scanDQBraceSingleQuote(cmd, pos)
}

func scanDQBraceSingleQuote(cmd string, pos int) (int, bool, bool) {
	hasSub := false
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\'':
			return i + 1, hasSub, false
		case '}', '\n':
			return pos, false, false
		case '`':
			hasSub = true
		case '$':
			if j := SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '(' {
				hasSub = true
			}
		}
	}
	return pos, false, false
}

func scanDQAnsiCQuoteEnd(cmd string, pos int, stopAtBraceDQ bool) (int, bool) {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' && i+1 < len(cmd) {
			i++
			continue
		}
		if cmd[i] == '\'' {
			return i + 1, true
		}
		if stopAtBraceDQ && (cmd[i] == '}' || cmd[i] == '\n') {
			return pos, false
		}
	}
	if stopAtBraceDQ {
		return pos, false
	}
	return len(cmd), false
}

func scanDQBalancedParen(cmd string, pos, depth int) (int, bool) {
	if depth >= maxDoubleQuotedBraceDepth {
		return len(cmd), false
	}
	pDepth, q := 1, byte(0)
	for i := pos; i < len(cmd); i++ {
		if q != 0 {
			i, q = advanceShellQuoteDepth(cmd, i, q, depth+1)
			continue
		}
		switch cmd[i] {
		case '\\':
			i, _ = stepDQBraceEscape(cmd, i)
		case '\'', '"':
			q = cmd[i]
		case '(':
			pDepth++
		case ')':
			if pDepth--; pDepth == 0 {
				return i + 1, true
			}
		}
	}
	return len(cmd), false
}

func scanDQBacktickEnd(cmd string, pos int) (int, bool) {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' {
			if next, ok := SkipLineContinuation(cmd, i); ok {
				i = next
				continue
			}
			if i+1 < len(cmd) {
				i++
				continue
			}
		}
		if cmd[i] == '`' {
			return i + 1, true
		}
	}
	return len(cmd), false
}
