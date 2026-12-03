package readledger

const maxDoubleQuotedBraceDepth = 16

// AdvanceShellQuote steps one byte inside a single-, double-, or ANSI-C ($'...') quoted shell span.
func AdvanceShellQuote(cmd string, i int, q byte) (int, byte) {
	return advanceShellQuoteMode(cmd, i, q, 0, true)
}

// AdvanceShellQuoteLF steps one byte inside a single-, double-, or ANSI-C ($'...') quoted
// shell span using strict POSIX \<LF>-only line continuations (never \<CRLF>).
func AdvanceShellQuoteLF(cmd string, i int, q byte) (int, byte) {
	return advanceShellQuoteMode(cmd, i, q, 0, false)
}

func advanceShellQuoteMode(cmd string, i int, q byte, depth int, allowCRLFCont bool) (int, byte) {
	if next, ok := advanceDoubleQuoteBraceDepthMode(cmd, i, q, depth, allowCRLFCont); ok {
		return next, q
	}
	if q == '"' && cmd[i] == '\\' {
		if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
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

func advanceDoubleQuoteBraceDepthMode(cmd string, i int, q byte, depth int, allowCRLFCont bool) (int, bool) {
	if q != '"' || cmd[i] != '$' {
		return i, false
	}
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '{' {
		return i, false
	}
	end, _, _ := scanBraceParamDepth(cmd, j+1, depth+1, true, allowCRLFCont)
	return end - 1, true
}

// ScanDoubleQuotedBraceParam scans a ${...} parameter expansion starting at pos
// (immediately after "${") inside a double-quoted shell span.
func ScanDoubleQuotedBraceParam(cmd string, pos int) (int, bool, bool) {
	return scanDoubleQuotedBraceParamMode(cmd, pos, true)
}

// ScanDoubleQuotedBraceParamLF scans a ${...} parameter expansion starting at pos
// (immediately after "${") inside a double-quoted shell span using strict POSIX \<LF>-only continuations.
func ScanDoubleQuotedBraceParamLF(cmd string, pos int) (int, bool, bool) {
	return scanDoubleQuotedBraceParamMode(cmd, pos, false)
}

func scanDoubleQuotedBraceParamMode(cmd string, pos int, allowCRLFCont bool) (int, bool, bool) {
	return scanBraceParamDepth(cmd, pos, 0, true, allowCRLFCont)
}

// ScanUnquotedBraceParam scans an unquoted ${...} parameter expansion starting at pos
// (immediately after "${").
func ScanUnquotedBraceParam(cmd string, pos int) (int, bool, bool) {
	return scanUnquotedBraceParamMode(cmd, pos, true)
}

// ScanUnquotedBraceParamLF scans an unquoted ${...} parameter expansion starting at pos
// (immediately after "${") using strict POSIX \<LF>-only continuations.
func ScanUnquotedBraceParamLF(cmd string, pos int) (int, bool, bool) {
	return scanUnquotedBraceParamMode(cmd, pos, false)
}

func scanUnquotedBraceParamMode(cmd string, pos int, allowCRLFCont bool) (int, bool, bool) {
	return scanBraceParamDepth(cmd, pos, 0, false, allowCRLFCont)
}

func scanBraceParamDepth(cmd string, pos, depth int, inDoubleQuote, allowCRLFCont bool) (int, bool, bool) {
	if depth >= maxDoubleQuotedBraceDepth {
		return len(cmd), false, false
	}
	hasSub, ok := false, true
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var escOK bool
			i, escOK = stepBraceEscapeMode(cmd, i, allowCRLFCont)
			ok = ok && escOK
		case '}':
			return i + 1, hasSub, ok
		case '"':
			end, sub, qOK := scanDQBraceNestedDoubleQuote(cmd, i+1, depth+1, allowCRLFCont)
			i, hasSub, ok = end-1, hasSub || sub, ok && qOK
		case '\'':
			end, sub, sqOK := scanBraceSingleQuote(cmd, i+1, inDoubleQuote, allowCRLFCont)
			i, hasSub, ok = end-1, hasSub || sub, ok && sqOK
		case '$':
			end, sub, dOK := stepBraceDollarMode(cmd, i, depth, inDoubleQuote, allowCRLFCont)
			i, hasSub, ok = end, hasSub || sub, ok && dOK
		case '`':
			end, btOK := scanDQBacktickEnd(cmd, i+1, allowCRLFCont)
			i, hasSub, ok = end-1, true, ok && btOK
		}
	}
	return len(cmd), hasSub, false
}

func stepBraceEscapeMode(cmd string, i int, allowCRLFCont bool) (int, bool) {
	if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
		return next, next-i == 1
	}
	if i+1 < len(cmd) {
		return i + 1, cmd[i+1] != 0
	}
	return i, false
}

func scanDQBraceNestedDoubleQuote(cmd string, pos, depth int, allowCRLFCont bool) (int, bool, bool) {
	if depth >= maxDoubleQuotedBraceDepth {
		return len(cmd), false, false
	}
	hasSub, ok := false, true
	for i := pos; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			var escOK bool
			i, escOK = stepBraceEscapeMode(cmd, i, allowCRLFCont)
			ok = ok && escOK
		case '"':
			return i + 1, hasSub, ok
		case '$':
			end, sub, dOK := stepDQNestedDollar(cmd, i, depth, allowCRLFCont)
			i, hasSub, ok = end, hasSub || sub, ok && dOK
		case '`':
			end, btOK := scanDQBacktickEnd(cmd, i+1, allowCRLFCont)
			i, hasSub, ok = end-1, true, ok && btOK
		}
	}
	return len(cmd), hasSub, false
}

func stepBraceDollarMode(cmd string, i, depth int, inDoubleQuote, allowCRLFCont bool) (int, bool, bool) {
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) {
		return i, false, true
	}
	switch cmd[j] {
	case '{':
		end, sub, ok := scanBraceParamDepth(cmd, j+1, depth+1, inDoubleQuote, allowCRLFCont)
		return end - 1, sub, ok
	case '\'':
		end, ok := scanDQAnsiCQuoteEnd(cmd, j+1, inDoubleQuote)
		return end - 1, false, !inDoubleQuote && ok
	case '(':
		end, _ := scanDQBalancedParen(cmd, j+1, depth+1, allowCRLFCont)
		return end - 1, true, false
	}
	return i, false, true
}

func stepDQNestedDollar(cmd string, i, depth int, allowCRLFCont bool) (int, bool, bool) {
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) {
		return i, false, true
	}
	if cmd[j] == '{' {
		end, sub, ok := scanBraceParamDepth(cmd, j+1, depth+1, true, allowCRLFCont)
		return end - 1, sub, ok
	}
	if cmd[j] == '(' {
		end, _ := scanDQBalancedParen(cmd, j+1, depth+1, allowCRLFCont)
		return end - 1, true, false
	}
	return i, false, true
}

func scanBraceSingleQuote(cmd string, pos int, inDoubleQuote, allowCRLFCont bool) (int, bool, bool) {
	if !inDoubleQuote {
		for i := pos; i < len(cmd); i++ {
			if cmd[i] == '\'' {
				return i + 1, false, true
			}
		}
		return len(cmd), false, false
	}
	return scanDQBraceSingleQuote(cmd, pos, allowCRLFCont)
}

func scanDQBraceSingleQuote(cmd string, pos int, allowCRLFCont bool) (int, bool, bool) {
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
			if j := skipLineContsMode(cmd, i+1, allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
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

func scanDQBalancedParen(cmd string, pos, depth int, allowCRLFCont bool) (int, bool) {
	if depth >= maxDoubleQuotedBraceDepth {
		return len(cmd), false
	}
	pDepth, q := 1, byte(0)
	for i := pos; i < len(cmd); i++ {
		if q != 0 {
			i, q = advanceShellQuoteMode(cmd, i, q, depth+1, allowCRLFCont)
			continue
		}
		switch cmd[i] {
		case '\\':
			i, _ = stepBraceEscapeMode(cmd, i, allowCRLFCont)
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

func scanDQBacktickEnd(cmd string, pos int, allowCRLFCont bool) (int, bool) {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' {
			if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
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
