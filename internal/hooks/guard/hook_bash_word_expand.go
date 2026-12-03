package guard

import "strings"

const (
	maxBraceExpandPasses = 4
	maxBraceExpandItems  = 32
)

// expandRawSegmentBracesMode expands top-level unquoted comma brace lists
// (e.g. {bash,-c,"git push",]} -> bash -c "git push" ]) in a raw segment while
// leaving quoted strings, ${...} parameter expansions, { ...; } groups, and
// assignment words untouched. Returns overflow=true if expansion limits are hit.
func expandRawSegmentBracesMode(seg string, allowCRLFCont bool) (string, bool) {
	if strings.IndexByte(seg, '{') < 0 || strings.IndexByte(seg, ',') < 0 {
		return seg, false
	}
	maxLen := max(len(seg)*4, 4096)
	cur := seg
	for range maxBraceExpandPasses {
		next, changed, overflow := expandRawBracesOnce(cur, allowCRLFCont, maxLen)
		if overflow {
			return cur, true
		}
		if !changed {
			return cur, false
		}
		cur = next
	}
	return cur, false
}

func expandRawBracesOnce(seg string, allowCRLFCont bool, maxLen int) (string, bool, bool) {
	var out strings.Builder
	out.Grow(len(seg))
	changed := false
	for i := 0; i < len(seg); {
		if isBraceWordSep(seg[i]) {
			out.WriteByte(seg[i])
			i++
			continue
		}
		if seg[i] == '#' {
			nl := strings.IndexByte(seg[i:], '\n')
			if nl < 0 {
				out.WriteString(seg[i:])
				break
			}
			out.WriteString(seg[i : i+nl+1])
			i += nl + 1
			continue
		}
		wEnd := scanRawBraceWordEnd(seg, i, allowCRLFCont)
		expanded, ok, overflow := expandSingleBraceWord(seg[i:wEnd], allowCRLFCont, maxLen)
		if overflow || out.Len()+len(expanded) > maxLen {
			return "", false, true
		}
		if ok {
			out.WriteString(expanded)
			changed = true
		} else {
			out.WriteString(seg[i:wEnd])
		}
		i = wEnd
	}
	return out.String(), changed, false
}

func isBraceWordSep(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '(' || c == ')' || c == ';' || c == '|' || c == '&' || c == '<' || c == '>'
}

func scanRawBraceWordEnd(seg string, start int, allowCRLFCont bool) int {
	var q byte
	for i := start; i < len(seg); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(seg, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		if isBraceWordSep(seg[i]) {
			return i
		}
		i, q = stepRawBraceWordByte(seg, i, allowCRLFCont)
	}
	return len(seg)
}

func stepRawBraceWordByte(seg string, i int, allowCRLFCont bool) (int, byte) {
	switch seg[i] {
	case '\\':
		if next, ok := skipGuardLineCont(seg, i, allowCRLFCont); ok {
			return next, 0
		}
		return min(i+1, len(seg)-1), 0
	case '\'', '"':
		return i, seg[i]
	case '`':
		end, _ := scanBacktickAtomCheckedMode(seg, i+1, allowCRLFCont)
		return end - 1, 0
	case '$':
		return stepRawBraceWordDollar(seg, i, allowCRLFCont)
	default:
		return i, 0
	}
}

func stepRawBraceWordDollar(seg string, i int, allowCRLFCont bool) (int, byte) {
	j := skipGuardLineConts(seg, i+1, allowCRLFCont)
	if j >= len(seg) {
		return i, 0
	}
	switch seg[j] {
	case '\'':
		return j, '$'
	case '{':
		end, _, _ := scanGuardUnquotedBraceParamMode(seg, j+1, 0, allowCRLFCont, nil)
		return end - 1, 0
	case '(':
		end, _ := scanDollarParenAtomMode(seg, j+1, 0, allowCRLFCont)
		return end - 1, 0
	default:
		return i, 0
	}
}

func expandSingleBraceWord(word string, allowCRLFCont bool, maxLen int) (string, bool, bool) {
	if strings.IndexByte(word, '{') < 0 || strings.IndexByte(word, ',') < 0 {
		return word, false, false
	}
	openIdx, closeIdx, items, ok, overflow := findFirstBraceGroup(word, allowCRLFCont)
	if overflow || !ok {
		return word, false, overflow
	}
	prefix, suffix := word[:openIdx], word[closeIdx+1:]
	var b strings.Builder
	for idx, it := range items {
		if idx > 0 {
			b.WriteByte(' ')
		}
		if b.Len()+len(prefix)+len(it)+len(suffix) > maxLen {
			return "", false, true
		}
		b.WriteString(prefix)
		b.WriteString(it)
		b.WriteString(suffix)
	}
	return b.String(), true, false
}

func findFirstBraceGroup(word string, allowCRLFCont bool) (int, int, []string, bool, bool) {
	var q byte
	for i := 0; i < len(word); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(word, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		if word[i] == '=' && isValidShellIdent(strings.TrimSuffix(word[:i], "+")) {
			return 0, 0, nil, false, false
		}
		if word[i] == '{' {
			closeIdx, items, ok, overflow := parseBraceGroupItems(word, i+1, allowCRLFCont)
			if overflow || ok {
				return i, closeIdx, items, ok, overflow
			}
			continue
		}
		i, q = stepRawBraceWordByte(word, i, allowCRLFCont)
	}
	return 0, 0, nil, false, false
}

func parseBraceGroupItems(word string, start int, allowCRLFCont bool) (int, []string, bool, bool) {
	var items []string
	var q byte
	depth, itemStart := 1, start
	for i := start; i < len(word); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(word, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		switch word[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				items = append(items, word[itemStart:i])
				return i, items, len(items) > 1, len(items) > maxBraceExpandItems
			}
		case ',':
			if depth == 1 {
				items = append(items, word[itemStart:i])
				if len(items) >= maxBraceExpandItems {
					return 0, nil, false, true
				}
				itemStart = i + 1
			}
		default:
			i, q = stepRawBraceWordByte(word, i, allowCRLFCont)
		}
	}
	return 0, nil, false, false
}

// splitRawUnquotedIFSMode replaces unquoted $IFS / ${IFS} occurrences with a
// literal space for secondary non-relay guard inspection (e.g. dash case arms
// using vim${IFS}]). Quoted strings and identifiers like $IFS_X are untouched.
func splitRawUnquotedIFSMode(seg string, allowCRLFCont bool) (string, bool) {
	if !strings.Contains(seg, "IFS") {
		return seg, false
	}
	var out strings.Builder
	out.Grow(len(seg))
	var q byte
	changed := false
	for i := 0; i < len(seg); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(seg, i, q, 0, allowCRLFCont)
			out.WriteString(seg[i : next+1])
			i, q = next, nextQ
			continue
		}
		if seg[i] == '#' && (i == 0 || isShellCommentBoundary(seg[i-1])) {
			nl := strings.IndexByte(seg[i:], '\n')
			if nl < 0 {
				out.WriteString(seg[i:])
				break
			}
			out.WriteString(seg[i : i+nl+1])
			i += nl
			continue
		}
		if end, ok := matchUnquotedIFSVar(seg, i, allowCRLFCont); ok {
			out.WriteByte(' ')
			changed = true
			i = end - 1
			continue
		}
		next, nextQ := stepRawIFSScanByte(seg, i, allowCRLFCont)
		out.WriteString(seg[i : next+1])
		i, q = next, nextQ
	}
	return out.String(), changed
}

func matchUnquotedIFSVar(seg string, i int, allowCRLFCont bool) (int, bool) {
	if seg[i] != '$' {
		return 0, false
	}
	j := skipGuardLineConts(seg, i+1, allowCRLFCont)
	if strings.HasPrefix(seg[j:], "{IFS}") {
		return j + 5, true
	}
	if strings.HasPrefix(seg[j:], "IFS") && (j+3 >= len(seg) || !isIdentPartByte(seg[j+3])) {
		return j + 3, true
	}
	return 0, false
}

func stepRawIFSScanByte(seg string, i int, allowCRLFCont bool) (int, byte) {
	switch seg[i] {
	case '\\':
		if next, ok := skipGuardLineCont(seg, i, allowCRLFCont); ok {
			return next, 0
		}
		return min(i+1, len(seg)-1), 0
	case '\'', '"':
		return i, seg[i]
	case '$':
		if j := skipGuardLineConts(seg, i+1, allowCRLFCont); j < len(seg) && seg[j] == '\'' {
			return j, '$'
		}
		return i, 0
	default:
		return i, 0
	}
}
