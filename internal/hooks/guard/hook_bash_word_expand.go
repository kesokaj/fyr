package guard

import (
	"math"
	"strconv"
	"strings"
)

const (
	maxBraceExpandPasses = 4
	maxBracePeelPasses   = 64
	maxBraceExpandItems  = 32
)

func mayHaveBraceExpansion(s string) bool {
	return strings.IndexByte(s, '{') >= 0 && (strings.IndexByte(s, ',') >= 0 || strings.Contains(s, ".."))
}

// expandRawSegmentBracesMode expands top-level unquoted comma and sequence brace
// expressions (e.g. {bash,-c,"git push"} or {g..g}it push) in a raw segment
// while leaving quoted strings, ${...} parameter expansions, { ...; } groups,
// and assignment words untouched. Returns overflow=true if expansion limits are
// exceeded while still peeling/truncating leading items for non-relay inspection.
func expandRawSegmentBracesMode(seg string, allowCRLFCont bool) (string, bool) {
	if !mayHaveBraceExpansion(seg) {
		return seg, false
	}
	maxLen := max(len(seg)*4, 4096)
	cur, overflow := seg, false
	for range maxBraceExpandPasses {
		next, changed, passOver := expandRawBracesOnce(cur, allowCRLFCont, maxLen)
		overflow = overflow || passOver
		if !changed {
			return cur, overflow
		}
		cur = next
	}
	if !hasExpandableBraceInSegment(cur, allowCRLFCont) {
		return cur, overflow
	}
	return peelOverflowBraces(cur, allowCRLFCont, maxLen), true
}

func peelOverflowBraces(cur string, allowCRLFCont bool, maxLen int) string {
	for range maxBracePeelPasses {
		next, changed, _ := expandRawBracesOnce(cur, allowCRLFCont, maxLen)
		if !changed {
			return cur
		}
		cur = next
	}
	return cur
}

func hasExpandableBraceInSegment(seg string, allowCRLFCont bool) bool {
	if !mayHaveBraceExpansion(seg) {
		return false
	}
	for i := 0; i < len(seg); {
		if isBraceWordSep(seg[i]) {
			i++
			continue
		}
		if seg[i] == '#' {
			nl := strings.IndexByte(seg[i:], '\n')
			if nl < 0 {
				return false
			}
			i += nl + 1
			continue
		}
		wEnd := scanRawBraceWordEnd(seg, i, allowCRLFCont)
		_, _, _, ok, over := findFirstBraceGroup(seg[i:wEnd], allowCRLFCont)
		if ok || over {
			return true
		}
		i = wEnd
	}
	return false
}

func expandRawBracesOnce(seg string, allowCRLFCont bool, maxLen int) (string, bool, bool) {
	var out strings.Builder
	out.Grow(len(seg))
	changed, overflow := false, false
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
		expanded, ok, wordOver := expandSingleBraceWord(seg[i:wEnd], allowCRLFCont, maxLen-out.Len())
		overflow = overflow || wordOver
		if ok {
			out.WriteString(expanded)
			changed = true
		} else if out.Len()+wEnd-i <= maxLen {
			out.WriteString(seg[i:wEnd])
		} else {
			return out.String(), changed, true
		}
		i = wEnd
	}
	return out.String(), changed, overflow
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
	if !mayHaveBraceExpansion(word) {
		return word, false, false
	}
	openIdx, closeIdx, items, ok, overflow := findFirstBraceGroup(word, allowCRLFCont)
	if !ok || len(items) == 0 {
		return word, false, overflow
	}
	prefix, suffix := word[:openIdx], word[closeIdx+1:]
	var b strings.Builder
	for idx, it := range items {
		addLen := len(prefix) + len(it) + len(suffix)
		if idx > 0 {
			addLen++
		}
		if b.Len()+addLen > maxLen {
			return b.String(), idx > 0, true
		}
		if idx > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(prefix)
		b.WriteString(it)
		b.WriteString(suffix)
	}
	return b.String(), true, overflow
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
	depth, itemStart, totalItems := 1, start, 0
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
				return finishBraceGroup(word, itemStart, i, items, totalItems)
			}
		case ',':
			if depth == 1 {
				items, totalItems = appendCappedBraceItem(items, word[itemStart:i], totalItems)
				itemStart = i + 1
			}
		default:
			i, q = stepRawBraceWordByte(word, i, allowCRLFCont)
		}
	}
	return 0, nil, false, false
}

func appendCappedBraceItem(items []string, item string, totalItems int) ([]string, int) {
	totalItems++
	if item == "" && len(items) > 0 && items[len(items)-1] == "" {
		return items, totalItems
	}
	if len(items) < maxBraceExpandItems {
		return append(items, item), totalItems
	}
	return items, totalItems
}

func finishBraceGroup(word string, itemStart, closeIdx int, items []string, totalItems int) (int, []string, bool, bool) {
	items, totalItems = appendCappedBraceItem(items, word[itemStart:closeIdx], totalItems)
	if totalItems > 1 {
		return closeIdx, items, true, totalItems > maxBraceExpandItems
	}
	if len(items) == 1 {
		if seqItems, isSeq, seqOver := parseBraceSequence(items[0]); isSeq {
			return closeIdx, seqItems, true, seqOver
		}
	}
	return 0, nil, false, false
}

func parseBraceSequence(body string) ([]string, bool, bool) {
	if !strings.Contains(body, "..") {
		return nil, false, false
	}
	parts := strings.Split(body, "..")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, false, false
	}
	step, stepOver, ok := parseBraceSeqStep(parts)
	if !ok {
		return nil, false, false
	}
	if start, end, pad, isInt, intOver := parseBraceSeqInts(parts[0], parts[1]); isInt {
		if intOver || stepOver {
			return nil, true, true
		}
		return buildIntBraceSeq(start, end, step, pad)
	}
	if isBraceSeqLetters(parts[0], parts[1]) {
		if stepOver {
			return nil, true, true
		}
		return buildCharBraceSeq(parts[0][0], parts[1][0], step)
	}
	return nil, false, false
}

func parseBraceSeqStep(parts []string) (int64, bool, bool) {
	if len(parts) == 2 {
		return 1, false, true
	}
	if !isBraceIntToken(parts[2]) {
		return 0, false, false
	}
	step, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || step == math.MinInt64 {
		return 0, true, true
	}
	if step == 0 {
		return 1, false, true
	}
	if step < 0 {
		step = -step
	}
	return step, false, true
}

func parseBraceSeqInts(a, b string) (int64, int64, int, bool, bool) {
	if !isBraceIntToken(a) || !isBraceIntToken(b) {
		return 0, 0, 0, false, false
	}
	start, errA := strconv.ParseInt(a, 10, 64)
	end, errB := strconv.ParseInt(b, 10, 64)
	if errA != nil || errB != nil {
		return 0, 0, 0, true, true
	}
	pad := 0
	if hasBraceLeadingZero(a) || hasBraceLeadingZero(b) {
		pad = max(len(a), len(b))
	}
	return start, end, pad, true, false
}

func isBraceIntToken(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' {
		if len(s) == 1 {
			return false
		}
		i = 1
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasBraceLeadingZero(s string) bool {
	s = strings.TrimPrefix(s, "-")
	return len(s) > 1 && s[0] == '0'
}

func isBraceSeqLetters(a, b string) bool {
	return len(a) == 1 && len(b) == 1 && isASCIILetterByte(a[0]) && isASCIILetterByte(b[0])
}

func isASCIILetterByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func buildIntBraceSeq(start, end, step int64, pad int) ([]string, bool, bool) {
	var dist uint64
	if end >= start {
		dist = uint64(end) - uint64(start)
	} else {
		dist = uint64(start) - uint64(end)
	}
	uStep := uint64(step)
	count := dist/uStep + 1
	overflow := count > maxBraceExpandItems
	n := int(min(count, maxBraceExpandItems))
	out := make([]string, 0, n)
	for k := range n {
		var val int64
		if end >= start {
			val = start + int64(uint64(k)*uStep)
		} else {
			val = start - int64(uint64(k)*uStep)
		}
		out = append(out, formatBraceSeqInt(val, pad))
	}
	return out, true, overflow
}

func formatBraceSeqInt(v int64, pad int) string {
	s := strconv.FormatInt(v, 10)
	if pad <= len(s) {
		return s
	}
	neg := strings.HasPrefix(s, "-")
	digits := strings.TrimPrefix(s, "-")
	zeros := strings.Repeat("0", pad-len(s))
	if neg {
		return "-" + zeros + digits
	}
	return zeros + digits
}

func buildCharBraceSeq(a, b byte, step int64) ([]string, bool, bool) {
	if (a >= 'a') != (b >= 'a') {
		return nil, true, true
	}
	var dist int64
	if b >= a {
		dist = int64(b - a)
	} else {
		dist = int64(a - b)
	}
	n := int(dist/step + 1)
	out := make([]string, 0, n)
	for k := range n {
		var ch byte
		if b >= a {
			ch = byte(int64(a) + int64(k)*step)
		} else {
			ch = byte(int64(a) - int64(k)*step)
		}
		out = append(out, string(ch))
	}
	return out, true, false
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
	if end, ok := matchBracedIFSVar(seg, j, allowCRLFCont); ok {
		return end, true
	}
	if strings.HasPrefix(seg[j:], "IFS") && (j+3 >= len(seg) || !isIdentPartByte(seg[j+3])) {
		return j + 3, true
	}
	return 0, false
}

func matchBracedIFSVar(seg string, j int, allowCRLFCont bool) (int, bool) {
	if !strings.HasPrefix(seg[j:], "{IFS") {
		return 0, false
	}
	k := j + 4
	if k >= len(seg) {
		return 0, false
	}
	if seg[k] == '}' {
		return k + 1, true
	}
	if !isIFSParamOpAt(seg, k) {
		return 0, false
	}
	end, _, u := scanGuardUnquotedBraceParamMode(seg, j+1, 0, allowCRLFCont, nil)
	if u || end <= k || end > len(seg) || seg[end-1] != '}' {
		return 0, false
	}
	return end, true
}

func isIFSParamOpAt(seg string, k int) bool {
	switch seg[k] {
	case '-', '+', '=', '?', '#', '%':
		return true
	case ':':
		return k+1 < len(seg) && (seg[k+1] == '-' || seg[k+1] == '+' || seg[k+1] == '=' || seg[k+1] == '?')
	default:
		return false
	}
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
