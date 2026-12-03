package readledger

import "strings"

func extractSimpleSubshell(cmd string, openIdx int, allowCRLFCont bool) (string, int, bool) {
	closeIdx, ok := scanSimpleSubshellClose(cmd, openIdx, allowCRLFCont)
	if !ok {
		return "", 0, false
	}
	inner := strings.TrimSpace(cmd[openIdx+1 : closeIdx])
	if inner == "" || !isValidSimpleSubshellFollow(cmd, closeIdx+1) || subshellHasControlKeyword(inner, allowCRLFCont) {
		return "", 0, false
	}
	return inner, closeIdx, true
}

func scanSimpleSubshellClose(cmd string, openIdx int, allowCRLFCont bool) (int, bool) {
	q, prevLogical := byte(0), byte(0)
	for i := openIdx + 1; i < len(cmd); i++ {
		if q != 0 {
			var ok bool
			if i, q, ok = stepSimpleSubshellQuoted(cmd, i, q); !ok {
				return 0, false
			}
			if q == 0 {
				prevLogical = 1
			}
			continue
		}
		nextIdx, nextQ, nextPrev, closed, ok := stepSimpleSubshellUnquoted(cmd, i, prevLogical, allowCRLFCont)
		if !ok {
			return 0, false
		}
		if closed {
			return nextIdx, true
		}
		i, q, prevLogical = nextIdx, nextQ, nextPrev
	}
	return 0, false
}

func stepSimpleSubshellQuoted(cmd string, i int, q byte) (int, byte, bool) {
	if q == '"' && isDoubleQuotedCmdSub(cmd, i) {
		return 0, q, false
	}
	if next, handled, ok := stepReadDQBrace(cmd, i, q, nil); handled {
		return next, q, ok
	}
	next, nextQ := AdvanceShellQuote(cmd, i, q)
	return next, nextQ, true
}

func stepSimpleSubshellUnquoted(cmd string, i int, prevLogical byte, allowCRLFCont bool) (int, byte, byte, bool, bool) {
	switch ch := cmd[i]; ch {
	case '\\':
		if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
			return next, 0, prevLogical, false, true
		}
		if i+1 >= len(cmd) {
			return 0, 0, 0, false, false
		}
		return i + 1, 0, 1, false, true
	case '#':
		if prevLogical == 0 || strings.ContainsRune(" \t\n;&|)", rune(prevLogical)) {
			return SkipLineComment(cmd, i), 0, 1, false, true
		}
		return i, 0, '#', false, true
	case '$':
		return stepSimpleSubshellDollar(cmd, i, allowCRLFCont)
	case '\'', '"':
		return i, ch, 1, false, true
	case '`', '(', '|', '<', '>':
		return 0, 0, 0, false, false
	case ')':
		return i, 0, ')', true, true
	default:
		return i, 0, ch, false, true
	}
}

func stepSimpleSubshellDollar(cmd string, i int, allowCRLFCont bool) (int, byte, byte, bool, bool) {
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) {
		return i, 0, '$', false, true
	}
	switch cmd[j] {
	case '\'':
		return j, '$', 1, false, true
	case '(':
		return 0, 0, 0, false, false
	case '{':
		end, hasSub, ok := ScanUnquotedBraceParam(cmd, j+1)
		if !ok || hasSub {
			return 0, 0, 0, false, false
		}
		return end - 1, 0, 1, false, true
	}
	return i, 0, '$', false, true
}

func isValidSimpleSubshellFollow(cmd string, pos int) bool {
	pos = skipHorizontalSpace(cmd, pos)
	if pos >= len(cmd) {
		return true
	}
	switch cmd[pos] {
	case ';', '\n', '#':
		return true
	case '\r':
		return pos+1 < len(cmd) && cmd[pos+1] == '\n'
	case '&':
		return pos+1 < len(cmd) && cmd[pos+1] == '&' && (pos+2 >= len(cmd) || cmd[pos+2] != '&')
	default:
		return false
	}
}

func subshellHasControlKeyword(inner string, allowCRLFCont bool) bool {
	stmts, ok := splitBashReadStatementsMode(inner, false, allowCRLFCont)
	if !ok {
		return true
	}
	for _, st := range stmts {
		if st.hasHeredoc || st.hasOrTrue {
			return true
		}
		toks := TokenizeShellSegment(st.text)
		if len(toks) == 0 {
			continue
		}
		switch toks[0] {
		case "for", "while", "until", "if", "elif", "else", "then", "fi", "do", "done", "case", "esac", "select", "function", "{", "}":
			return true
		}
	}
	return false
}

func isDoubleQuotedCmdSub(cmd string, i int) bool {
	if cmd[i] == '`' {
		return true
	}
	if cmd[i] == '$' {
		j := SkipLineContinuations(cmd, i+1)
		return j < len(cmd) && cmd[j] == '('
	}
	return false
}

func stepReadSplitQuoted(cmd string, i int, q byte, cur *strings.Builder) (int, byte, bool) {
	ch := cmd[i]
	if q == '"' && isDoubleQuotedCmdSub(cmd, i) {
		return i, q, false
	}
	if next, handled, ok := stepReadDQBrace(cmd, i, q, cur); handled {
		return next, q, ok
	}
	if q == '"' && ch == '\\' {
		if next, ok := skipLineContMode(cmd, i, false); ok {
			return next, q, true
		}
	}
	cur.WriteByte(ch)
	if (q == '"' || q == '$') && ch == '\\' && i+1 < len(cmd) {
		cur.WriteByte(cmd[i+1])
		return i + 1, q, true
	}
	if (q == '$' && ch == '\'') || (q != '$' && ch == q) {
		return i, 0, true
	}
	return i, q, true
}

func stepReadDQBrace(cmd string, i int, q byte, cur *strings.Builder) (int, bool, bool) {
	if q != '"' || cmd[i] != '$' {
		return i, false, true
	}
	j := SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) || cmd[j] != '{' {
		return i, false, true
	}
	end, hasSub, ok := ScanDoubleQuotedBraceParam(cmd, j+1)
	if !ok || hasSub {
		return i, true, false
	}
	if cur != nil {
		cur.WriteString(cmd[i:end])
	}
	return end - 1, true, true
}
