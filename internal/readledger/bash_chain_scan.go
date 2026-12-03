package readledger

import "strings"

// ScanUnquotedShellChars invokes onUnquoted for each unquoted, unescaped byte in s until it returns true.
func ScanUnquotedShellChars(s string, onUnquoted func(i int, ch byte) bool) bool {
	return scanUnquotedShellCharsMode(s, true, onUnquoted)
}

func scanUnquotedShellCharsMode(s string, allowCRLFCont bool, onUnquoted func(i int, ch byte) bool) bool {
	for i, q := 0, byte(0); i < len(s); i++ {
		if q != 0 {
			i, q = advanceShellQuoteMode(s, i, q, 0, allowCRLFCont)
			continue
		}
		if next, nextQ, skipped := stepUnquotedShellEscapeOrQuoteMode(s, i, allowCRLFCont); skipped {
			i, q = next, nextQ
			continue
		}
		if onUnquoted(i, s[i]) {
			return true
		}
	}
	return false
}

func stepUnquotedShellEscapeOrQuoteMode(s string, i int, allowCRLFCont bool) (int, byte, bool) {
	switch ch := s[i]; ch {
	case '\\':
		return stepReadLedgerBackslashMode(s, i, allowCRLFCont), 0, true
	case '$':
		if j, ok := tryAnsiCQuoteStartMode(s, i, allowCRLFCont); ok {
			return j, '$', true
		}
		return i, 0, false
	case '\'', '"':
		return i, ch, true
	default:
		return i, 0, false
	}
}

func stepReadLedgerBackslashMode(s string, i int, allowCRLFCont bool) int {
	if next, ok := skipLineContMode(s, i, allowCRLFCont); ok {
		return next
	}
	if i+1 < len(s) {
		return i + 1
	}
	return i
}

func tryAnsiCQuoteStartMode(s string, i int, allowCRLFCont bool) (int, bool) {
	if j := skipLineContsMode(s, i+1, allowCRLFCont); j < len(s) && s[j] == '\'' {
		return j, true
	}
	return i, false
}

func hasUnquotedCharMode(s, chars string, allowCRLFCont bool) bool {
	return scanUnquotedShellCharsMode(s, allowCRLFCont, func(_ int, ch byte) bool { return strings.IndexByte(chars, ch) >= 0 })
}

func statementHasWriteRedirectMode(stmt string, allowCRLFCont bool) bool {
	return scanUnquotedShellCharsMode(stmt, allowCRLFCont, func(i int, ch byte) bool {
		if ch != '>' {
			return false
		}
		t := strings.TrimLeft(strings.TrimPrefix(stmt[i+1:], ">"), " \t")
		return !isBenignWriteRedirectTarget(t)
	})
}

func isBenignWriteRedirectTarget(t string) bool {
	for _, tgt := range []string{"/dev/null", "'/dev/null'", `"/dev/null"`, "&1", "&2", "&-"} {
		if !strings.HasPrefix(t, tgt) {
			continue
		}
		end := len(tgt)
		if end == len(t) || isRedirectTargetBoundary(t, end) {
			return true
		}
	}
	return false
}

func isRedirectTargetBoundary(s string, pos int) bool {
	switch s[pos] {
	case ' ', '\t', '\n', ';', '&', '|', '<', '>', '(', ')':
		return true
	case '\r':
		return pos+1 < len(s) && s[pos+1] == '\n'
	default:
		return false
	}
}

func splitReadOnlyPipeStages(stmt string, allowCRLFCont bool) ([][]string, bool, bool, bool) {
	hadStderrRedir := false
	if hasUnquotedCharMode(stmt, "<>", allowCRLFCont) {
		cleaned, ok := stripBenignStderrRedirects(stmt, allowCRLFCont)
		if !ok {
			return nil, false, statementHasWriteRedirectMode(stmt, allowCRLFCont), false
		}
		stmt, hadStderrRedir = cleaned, true
	}
	if hasUnsafeReadExpansionOrGlob(stmt, allowCRLFCont) {
		return nil, hadStderrRedir, false, false
	}
	var stages [][]string
	start := 0
	badPipe := scanUnquotedShellCharsMode(stmt, allowCRLFCont, func(i int, ch byte) bool {
		if ch != '|' {
			return false
		}
		toks, ok := tokenizeShellSegmentMode(stmt[start:i], allowCRLFCont)
		if !ok || len(toks) == 0 {
			return true
		}
		stages, start = append(stages, toks), i+1
		return false
	})
	tail, tailOK := tokenizeShellSegmentMode(stmt[start:], allowCRLFCont)
	if badPipe || !tailOK || len(tail) == 0 {
		return nil, hadStderrRedir, false, false
	}
	return append(stages, tail), hadStderrRedir, false, true
}

func stripBenignStderrRedirects(stmt string, allowCRLFCont bool) (string, bool) {
	var b strings.Builder
	last := 0
	for i, q := 0, byte(0); i < len(stmt); i++ {
		if q != 0 {
			i, q = advanceShellQuoteMode(stmt, i, q, 0, allowCRLFCont)
			continue
		}
		if next, nextQ, skipped := stepUnquotedShellEscapeOrQuoteMode(stmt, i, allowCRLFCont); skipped {
			i, q = next, nextQ
			continue
		}
		if stmt[i] == '<' {
			return "", false
		}
		if stmt[i] == '>' {
			nextEnd, ok := matchBenignStderrRedirect(stmt, i)
			if !ok {
				return "", false
			}
			b.WriteString(stmt[last : i-1])
			b.WriteByte(' ')
			last, i = nextEnd, nextEnd-1
		}
	}
	b.WriteString(stmt[last:])
	return b.String(), true
}

func matchBenignStderrRedirect(stmt string, gtIdx int) (int, bool) {
	if gtIdx < 1 || stmt[gtIdx-1] != '2' {
		return 0, false
	}
	if gtIdx >= 2 {
		prev := stmt[gtIdx-2]
		if (prev != ' ' && prev != '\t' && prev != '|') || hasOddPrecedingBackslashes(stmt, gtIdx-2) {
			return 0, false
		}
	}
	j, appendMode := gtIdx+1, false
	if j < len(stmt) && stmt[j] == '>' {
		j, appendMode = j+1, true
	}
	return matchStderrTarget(stmt, skipHorizontalSpace(stmt, j), appendMode)
}

func hasOddPrecedingBackslashes(s string, idx int) bool {
	n := 0
	for j := idx - 1; j >= 0 && s[j] == '\\'; j-- {
		n++
	}
	return n%2 == 1
}

func matchStderrTarget(stmt string, pos int, appendMode bool) (int, bool) {
	targets := []string{"/dev/null", "'/dev/null'", `"/dev/null"`}
	if !appendMode {
		targets = append(targets, "&1", "&-")
	}
	for _, tgt := range targets {
		if !strings.HasPrefix(stmt[pos:], tgt) {
			continue
		}
		end := pos + len(tgt)
		if end == len(stmt) || stmt[end] == ' ' || stmt[end] == '\t' || stmt[end] == '|' {
			return end, true
		}
	}
	return 0, false
}

func hasUnsafeReadExpansionOrGlob(stmt string, allowCRLFCont bool) bool {
	if strings.IndexByte(stmt, 0) >= 0 {
		return true
	}
	var q byte
	atWordStart := true
	for i := 0; i < len(stmt); i++ {
		if q != 0 {
			var unsafe bool
			if i, q, unsafe = stepQuotedUnsafe(stmt, i, q, allowCRLFCont); unsafe {
				return true
			}
			continue
		}
		if next, nextQ, nextStart, unsafe, skipped := stepUnquotedUnsafe(stmt, i, atWordStart, allowCRLFCont); skipped {
			if unsafe {
				return true
			}
			i, q, atWordStart = next, nextQ, nextStart
			continue
		}
		if isUnsafeUnquotedReadByte(stmt[i], atWordStart) {
			return true
		}
		atWordStart = isReadWordBoundaryByte(stmt[i])
	}
	return q != 0
}

func isReadWordBoundaryByte(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '|'
}

func isUnsafeUnquotedReadByte(ch byte, atWordStart bool) bool {
	return ch == '$' || strings.IndexByte("`*?[]{}", ch) >= 0 || (ch == '~' && atWordStart)
}

func stepUnquotedUnsafe(stmt string, i int, atWordStart, allowCRLFCont bool) (int, byte, bool, bool, bool) {
	if stmt[i] == '\\' {
		if next, ok := skipLineContMode(stmt, i, allowCRLFCont); ok {
			return next, 0, atWordStart, next-i != 1, true
		}
		if i+1 >= len(stmt) {
			return i, 0, false, true, true
		}
		return i + 1, 0, false, stmt[i+1] == 0, true
	}
	next, nextQ, skipped := stepUnquotedShellEscapeOrQuoteMode(stmt, i, allowCRLFCont)
	return next, nextQ, false, false, skipped
}

func stepQuotedUnsafe(stmt string, i int, q byte, allowCRLFCont bool) (int, byte, bool) {
	if q == '"' {
		next, closed, unsafe := stepDoubleQuotedUnsafe(stmt, i, allowCRLFCont)
		if closed {
			return next, 0, unsafe
		}
		return next, q, unsafe
	}
	if q == '$' {
		return stepAnsiCQuotedUnsafe(stmt, i)
	}
	if stmt[i] == 0 {
		return i, q, true
	}
	i, q = advanceShellQuoteMode(stmt, i, q, 0, allowCRLFCont)
	return i, q, false
}

func stepAnsiCQuotedUnsafe(stmt string, i int) (int, byte, bool) {
	switch stmt[i] {
	case '\'':
		return i, 0, false
	case 0:
		return i, '$', true
	case '\\':
		next, ok := decodeAnsiCEscape(stmt, i, nil, true)
		return next, '$', !ok
	default:
		return i, '$', false
	}
}

func stepDoubleQuotedUnsafe(stmt string, i int, allowCRLFCont bool) (int, bool, bool) {
	ch := stmt[i]
	if ch == 0 {
		return i, false, true
	}
	if ch == '\\' {
		if next, ok := skipLineContMode(stmt, i, allowCRLFCont); ok {
			return next, false, next-i != 1
		}
		if i+1 < len(stmt) {
			return i + 1, false, stmt[i+1] == 0
		}
		return i, false, true
	}
	if ch == '$' || ch == '`' {
		return i, false, true
	}
	return i, ch == '"', false
}
