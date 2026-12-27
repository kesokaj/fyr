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

const bashStdinRedirPrefix = "\x00<"

func splitReadOnlyPipeStages(stmt string, allowCRLFCont bool) ([][]string, bool, bool, bool) {
	hadRedir, stdinPath := false, ""
	if hasUnquotedCharMode(stmt, "<>", allowCRLFCont) {
		cleaned, target, ok := stripBenignReadRedirects(stmt, allowCRLFCont)
		if !ok {
			return nil, false, statementHasWriteRedirectMode(stmt, allowCRLFCont), false
		}
		stmt, hadRedir, stdinPath = cleaned, true, target
	}
	if hasUnsafeReadExpansionOrGlob(stmt, allowCRLFCont) {
		return nil, hadRedir, false, false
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
		return nil, hadRedir, false, false
	}
	stages = append(stages, tail)
	if stdinPath != "" {
		stages[0] = append(stages[0], bashStdinRedirPrefix+stdinPath)
	}
	return stages, hadRedir, false, true
}

func stripBenignReadRedirects(stmt string, allowCRLFCont bool) (string, string, bool) {
	var b strings.Builder
	last, inFirstStage, stdinPath := 0, true, ""
	for i, q := 0, byte(0); i < len(stmt); i++ {
		if q != 0 {
			i, q = advanceShellQuoteMode(stmt, i, q, 0, allowCRLFCont)
			continue
		}
		if next, nextQ, skipped := stepUnquotedShellEscapeOrQuoteMode(stmt, i, allowCRLFCont); skipped {
			i, q = next, nextQ
			continue
		}
		if stmt[i] == '|' {
			inFirstStage = false
			continue
		}
		if stmt[i] != '<' && stmt[i] != '>' {
			continue
		}
		nextLast, nextStdin, ok := consumeBenignReadRedirect(&b, stmt, last, i, inFirstStage, stdinPath, allowCRLFCont)
		if !ok {
			return "", "", false
		}
		stdinPath, last, i = nextStdin, nextLast, nextLast-1
	}
	b.WriteString(stmt[last:])
	return b.String(), stdinPath, true
}

func consumeBenignReadRedirect(b *strings.Builder, stmt string, last, i int, inFirstStage bool, stdinPath string, allowCRLFCont bool) (int, string, bool) {
	if stmt[i] == '<' {
		if !inFirstStage || stdinPath != "" {
			return 0, "", false
		}
		nextEnd, target, ok := scanBenignStdinRedirect(stmt, i, allowCRLFCont)
		if !ok {
			return 0, "", false
		}
		b.WriteString(stmt[last:i])
		b.WriteByte(' ')
		return nextEnd, target, true
	}
	if i-1 < last {
		return 0, "", false
	}
	nextEnd, ok := matchBenignStderrRedirect(stmt, i)
	if !ok {
		return 0, "", false
	}
	b.WriteString(stmt[last : i-1])
	b.WriteByte(' ')
	return nextEnd, stdinPath, true
}

func isCRLFAt(s string, pos int) bool {
	return pos < len(s) && s[pos] == '\r' && pos+1 < len(s) && s[pos+1] == '\n'
}

func scanBenignStdinRedirect(stmt string, ltIdx int, allowCRLFCont bool) (int, string, bool) {
	if precededByBashIONumber(stmt, ltIdx, allowCRLFCont) {
		return 0, "", false
	}
	j, contOK := skipLineContsCheckedMode(stmt, ltIdx+1, allowCRLFCont)
	if !contOK || j >= len(stmt) || strings.IndexByte("<>(&|;\n", stmt[j]) >= 0 || isCRLFAt(stmt, j) {
		return 0, "", false
	}
	start := skipHorizontalSpace(stmt, j)
	if start >= len(stmt) || strings.IndexByte("<>(&|;#\n", stmt[start]) >= 0 || isCRLFAt(stmt, start) {
		return 0, "", false
	}
	end, ok := scanBashRedirectWordEnd(stmt, start, allowCRLFCont)
	if !ok || end <= start || (end < len(stmt) && strings.IndexByte(" \t\n|<>", stmt[end]) < 0 && !isCRLFAt(stmt, end)) {
		return 0, "", false
	}
	raw := stmt[start:end]
	if hasUnsafeReadExpansionOrGlob(raw, allowCRLFCont) {
		return 0, "", false
	}
	toks, ok := tokenizeShellSegmentMode(raw, allowCRLFCont)
	if !ok || len(toks) != 1 || toks[0] == "" {
		return 0, "", false
	}
	return end, toks[0], true
}

func prevLogicalBashIdx(stmt string, idx int, allowCRLFCont bool) int {
	for idx > 0 {
		if idx >= 2 && stmt[idx-1] == '\n' && stmt[idx-2] == '\\' && !hasOddPrecedingBackslashes(stmt, idx-2) {
			idx -= 2
			continue
		}
		if allowCRLFCont && idx >= 3 && stmt[idx-1] == '\n' && stmt[idx-2] == '\r' && stmt[idx-3] == '\\' && !hasOddPrecedingBackslashes(stmt, idx-3) {
			idx -= 3
			continue
		}
		break
	}
	return idx
}

func precededByBashIONumber(stmt string, idx int, allowCRLFCont bool) bool {
	k := prevLogicalBashIdx(stmt, idx, allowCRLFCont)
	if k == 0 || stmt[k-1] < '0' || stmt[k-1] > '9' {
		return false
	}
	for k > 0 && stmt[k-1] >= '0' && stmt[k-1] <= '9' {
		k = prevLogicalBashIdx(stmt, k-1, allowCRLFCont)
	}
	if k == 0 {
		return true
	}
	c := stmt[k-1]
	return (c == ' ' || c == '\t' || c == '\n' || c == '|') && !hasOddPrecedingBackslashes(stmt, k-1)
}

func scanBashRedirectWordEnd(stmt string, start int, allowCRLFCont bool) (int, bool) {
	var q byte
	i := start
	for ; i < len(stmt); i++ {
		if q != 0 {
			i, q = advanceShellQuoteMode(stmt, i, q, 0, allowCRLFCont)
			continue
		}
		if next, nextQ, skipped := stepUnquotedShellEscapeOrQuoteMode(stmt, i, allowCRLFCont); skipped {
			i, q = next, nextQ
			continue
		}
		if isRedirectTargetBoundary(stmt, i) {
			return i, true
		}
	}
	return i, q == 0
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
