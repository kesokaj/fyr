package guard

import "strings"

const (
	maxBraceExpandPasses    = 4
	maxBraceWordExpandSteps = 64
	maxBraceExpandItems     = 32
	maxCharBraceExpandItems = 64
	maxBraceWordBytes       = 4096
)

type braceOverflowInfo struct {
	any       bool
	cmd       bool
	arg       bool
	nonEnvArg bool
}

func mergeBraceOverflow(a, b braceOverflowInfo) braceOverflowInfo {
	return braceOverflowInfo{
		any:       a.any || b.any,
		cmd:       a.cmd || b.cmd,
		arg:       a.arg || b.arg,
		nonEnvArg: a.nonEnvArg || b.nonEnvArg,
	}
}

func hasLineContMarker(s string, allowCRLFCont bool) bool {
	return strings.Contains(s, "\\\n") || (allowCRLFCont && strings.Contains(s, "\\\r\n"))
}

func mayHaveBraceExpansion(s string, allowCRLFCont bool) bool {
	if strings.IndexByte(s, '{') < 0 {
		return false
	}
	if strings.IndexByte(s, ',') >= 0 || strings.Contains(s, "..") {
		return true
	}
	return strings.IndexByte(s, '.') >= 0 && hasLineContMarker(s, allowCRLFCont)
}

func stripUnquotedBraceLineConts(word string, allowCRLFCont bool) string {
	if !hasLineContMarker(word, allowCRLFCont) {
		return word
	}
	var b strings.Builder
	b.Grow(len(word))
	var q byte
	for i := 0; i < len(word); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(word, i, q, 0, allowCRLFCont)
			b.WriteString(word[i : next+1])
			i, q = next, nextQ
			continue
		}
		i, q = stepStripBraceLineContUnquoted(word, i, allowCRLFCont, &b)
	}
	return b.String()
}

func stepStripBraceLineContUnquoted(word string, i int, allowCRLFCont bool, b *strings.Builder) (int, byte) {
	switch word[i] {
	case '\\':
		if next, ok := skipGuardLineCont(word, i, allowCRLFCont); ok {
			return next, 0
		}
		end := min(i+2, len(word))
		b.WriteString(word[i:end])
		return end - 1, 0
	case '\'', '"':
		b.WriteByte(word[i])
		return i, word[i]
	case '$':
		if j := skipGuardLineConts(word, i+1, allowCRLFCont); j < len(word) && word[j] == '\'' {
			b.WriteString("$'")
			return j, '$'
		}
		b.WriteByte('$')
		return i, 0
	default:
		b.WriteByte(word[i])
		return i, 0
	}
}

type segBraceExpander struct {
	out             strings.Builder
	ov              braceOverflowInfo
	maxTotal        int
	allowCRLFCont   bool
	seenCmd         bool
	afterFuncKw     bool
	expectArrayOpen bool
	arrayLitDepth   int
}

// expandRawSegmentBracesMode expands top-level unquoted comma and sequence brace
// expressions in a raw segment with hard O(N) item (32) and byte (4096) bounds
// on every step while leaving quoted strings, ${...} parameter expansions,
// { ...; } groups, and leading shell assignment words untouched. Overflowing
// words stay unexpanded so all subsequent words remain intact, and overflow
// positions (command vs argument) are reported for fail-closed enforcement.
func expandRawSegmentBracesMode(seg string, allowCRLFCont bool) (string, braceOverflowInfo) {
	if !mayHaveBraceExpansion(seg, allowCRLFCont) {
		return seg, braceOverflowInfo{}
	}
	ex := segBraceExpander{
		maxTotal:      max(len(seg)*2, 16384),
		allowCRLFCont: allowCRLFCont,
	}
	ex.out.Grow(len(seg))
	for i := 0; i < len(seg); {
		if isBraceWordSep(seg[i]) {
			ex.stepSep(seg[i])
			i++
			continue
		}
		if seg[i] == '#' {
			i = copyBraceCommentLine(seg, i, &ex.out)
			continue
		}
		wEnd := scanRawBraceWordEnd(seg, i, allowCRLFCont)
		ex.stepWord(seg, i, wEnd)
		i = wEnd
	}
	return ex.out.String(), ex.ov
}

func (ex *segBraceExpander) stepSep(ch byte) {
	ex.out.WriteByte(ch)
	if ex.expectArrayOpen {
		ex.expectArrayOpen = false
		if ch == '(' {
			ex.arrayLitDepth = 1
			return
		}
	}
	if ex.arrayLitDepth > 0 {
		if ch == '(' {
			ex.arrayLitDepth++
		} else if ch == ')' {
			ex.arrayLitDepth--
		}
	}
}

func (ex *segBraceExpander) stepWord(seg string, start, wEnd int) {
	word := seg[start:wEnd]
	if ex.arrayLitDepth > 0 {
		ex.expandAndWriteWord(word, false, false)
		return
	}
	if !ex.seenCmd && ex.consumeLeadingPrefixWord(seg, word, wEnd) {
		return
	}
	inCmdPos := !ex.seenCmd
	ex.seenCmd = true
	ex.expandAndWriteWord(word, false, inCmdPos)
}

func (ex *segBraceExpander) consumeLeadingPrefixWord(seg, word string, wEnd int) bool {
	if ex.afterFuncKw {
		ex.afterFuncKw = false
		ex.out.WriteString(word)
		return true
	}
	if word == "{" || word == "}" || isLeadingCommandKeyword(word) {
		ex.out.WriteString(word)
		return true
	}
	if word == "function" {
		ex.afterFuncKw = true
		ex.out.WriteString(word)
		return true
	}
	if isRawFuncNameWord(word) {
		if _, ok := skipRawDBOptionalParens(seg, wEnd, ex.allowCRLFCont); ok {
			ex.out.WriteString(word)
			return true
		}
	}
	if wEnd < len(seg) && seg[wEnd] == '(' && isRawCompoundAssignLHS(word, ex.allowCRLFCont) {
		ex.expectArrayOpen = true
		ex.out.WriteString(word)
		return true
	}
	if isPlainAssignBeforeBrace(word, ex.allowCRLFCont) {
		ex.expandAndWriteWord(word, true, false)
		return true
	}
	return false
}

func (ex *segBraceExpander) expandAndWriteWord(word string, skipAssign, inCmdPos bool) {
	budget := min(maxBraceWordBytes, max(ex.maxTotal-ex.out.Len(), 0))
	expanded, ok, wordOver := expandWordAllBraces(word, skipAssign, ex.allowCRLFCont, budget)
	if wordOver {
		ex.recordOverflow(word, inCmdPos)
	}
	if ok {
		ex.out.WriteString(expanded)
	} else {
		ex.out.WriteString(word)
	}
}

func (ex *segBraceExpander) recordOverflow(word string, inCmdPos bool) {
	ex.ov.any = true
	if inCmdPos {
		ex.ov.cmd = true
		return
	}
	ex.ov.arg = true
	if !isPlainAssignBeforeBrace(word, ex.allowCRLFCont) {
		ex.ov.nonEnvArg = true
	}
}

func isPlainAssignBeforeBrace(word string, allowCRLFCont bool) bool {
	norm := stripUnquotedBraceLineConts(word, allowCRLFCont)
	eq := strings.IndexByte(norm, '=')
	if eq <= 0 {
		return false
	}
	return isValidShellIdent(strings.TrimSuffix(norm[:eq], "+"))
}

func copyBraceCommentLine(seg string, i int, out *strings.Builder) int {
	nl := strings.IndexByte(seg[i:], '\n')
	if nl < 0 {
		out.WriteString(seg[i:])
		return len(seg)
	}
	out.WriteString(seg[i : i+nl+1])
	return i + nl + 1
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
	case '[':
		end, _, _ := scanArithBracketAtomMode(seg, j+1, 0, allowCRLFCont)
		return end - 1, 0
	default:
		return i, 0
	}
}

func expandWordAllBraces(word string, skipAssign, allowCRLFCont bool, maxWordLen int) (string, bool, bool) {
	norm := stripUnquotedBraceLineConts(word, allowCRLFCont)
	if !mayHaveBraceExpansion(norm, allowCRLFCont) {
		return word, false, false
	}
	active, changed, overflow := expandBraceWordLoop(norm, skipAssign, allowCRLFCont, min(maxWordLen, maxBraceWordBytes))
	if !changed {
		return word, false, overflow
	}
	return strings.Join(active, " "), true, overflow
}

func expandBraceWordLoop(norm string, skipAssign, allowCRLFCont bool, maxWordLen int) ([]string, bool, bool) {
	active, changed, overflow := []string{norm}, false, false
	for step := range maxBraceWordExpandSteps {
		next, stepChanged, stepOver, stop := expandBraceWordStep(active, step, skipAssign && step == 0, allowCRLFCont, maxWordLen)
		overflow = overflow || stepOver
		if stop {
			if !stepChanged {
				return nil, false, true
			}
			return next, true, true
		}
		if !stepChanged {
			return active, changed, overflow
		}
		changed = true
		if step >= maxBraceExpandPasses {
			overflow = true
		}
		active = next
		if !anyWordMayHaveBrace(active, allowCRLFCont) {
			return active, changed, overflow
		}
	}
	return nil, false, true
}

func expandBraceWordStep(active []string, step int, skipAssign, allowCRLFCont bool, maxWordLen int) ([]string, bool, bool, bool) {
	var next []string
	totalBytes, changed, overflow := 0, false, false
	for _, w := range active {
		var wChanged, wOver, wStop bool
		next, totalBytes, wChanged, wOver, wStop = stepBraceActiveWord(next, totalBytes, w, len(active), step, skipAssign, allowCRLFCont, maxWordLen)
		changed, overflow = changed || wChanged, overflow || wOver
		if wStop {
			return nil, false, overflow, true
		}
	}
	return next, changed, overflow, overflow && !anyWordMayHaveBrace(next, allowCRLFCont)
}

func stepBraceActiveWord(next []string, totalBytes int, w string, activeLen, step int, skipAssign, allowCRLFCont bool, maxWordLen int) ([]string, int, bool, bool, bool) {
	openIdx, closeIdx, items, ok, isCharSeq, gOver := findFirstBraceGroup(w, skipAssign, allowCRLFCont)
	if !ok {
		if activeLen == 1 {
			return nil, 0, false, gOver, gOver
		}
		nextBytes := addJoinedBraceBytes(totalBytes, len(next), len(w))
		if len(next)+1 > maxBraceExpandItems || nextBytes > maxWordLen {
			return nil, 0, false, true, true
		}
		return append(next, w), nextBytes, false, false, false
	}
	itemLimit := maxBraceExpandItems
	if step == 0 && activeLen == 1 && isCharSeq && len(items) > 0 && len(items) <= maxCharBraceExpandItems {
		itemLimit = maxCharBraceExpandItems
	} else if gOver || len(items) == 0 {
		return nil, 0, false, true, true
	}
	out, nextBytes, fit := appendExpandedBraceItems(next, totalBytes, w[:openIdx], w[closeIdx+1:], items, itemLimit, maxWordLen)
	return out, nextBytes, fit, gOver || !fit, !fit
}

func appendExpandedBraceItems(next []string, totalBytes int, prefix, suffix string, items []string, itemLimit, maxWordLen int) ([]string, int, bool) {
	if len(next)+len(items) > itemLimit {
		return nil, 0, false
	}
	extraLen := len(prefix) + len(suffix)
	for _, it := range items {
		nextBytes := addJoinedBraceBytes(totalBytes, len(next), extraLen+len(it))
		if nextBytes > maxWordLen {
			return nil, 0, false
		}
		totalBytes = nextBytes
		next = append(next, prefix+it+suffix)
	}
	return next, totalBytes, true
}

func addJoinedBraceBytes(cur, count, add int) int {
	if count > 0 {
		return cur + 1 + add
	}
	return cur + add
}

func anyWordMayHaveBrace(words []string, allowCRLFCont bool) bool {
	for _, w := range words {
		if mayHaveBraceExpansion(w, allowCRLFCont) {
			return true
		}
	}
	return false
}

func findFirstBraceGroup(word string, skipAssign, allowCRLFCont bool) (int, int, []string, bool, bool, bool) {
	openIdx, closeIdx, isComma, ok := scanWordBraceSpans(word, skipAssign, false, allowCRLFCont)
	if !ok {
		return 0, 0, nil, false, false, false
	}
	if isComma {
		items, overflow := splitTopLevelCommaItems(word[openIdx+1:closeIdx], allowCRLFCont, maxBraceExpandItems)
		return openIdx, closeIdx, items, true, false, overflow
	}
	body := word[openIdx+1 : closeIdx]
	seqItems, isSeq, seqOver := parseBraceSequence(body)
	if !isSeq {
		return 0, 0, nil, false, false, false
	}
	isCharSeq := len(seqItems) > 0 && len(seqItems[0]) >= 1 && isBraceCharSeqBody(body)
	return openIdx, closeIdx, seqItems, true, isCharSeq, seqOver
}

func isBraceCharSeqBody(body string) bool {
	parts := strings.Split(body, "..")
	return (len(parts) == 2 || len(parts) == 3) && isBraceSeqLetters(parts[0], parts[1])
}

func splitTopLevelCommaItems(body string, allowCRLFCont bool, maxItems int) ([]string, bool) {
	items := make([]string, 0, 4)
	itemStart, braceDepth := 0, 0
	var q byte
	for i := 0; i < len(body); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(body, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		if body[i] == ',' && braceDepth == 0 {
			if len(items)+1 >= maxItems {
				return nil, true
			}
			items = append(items, body[itemStart:i])
			itemStart = i + 1
			continue
		}
		i, q, braceDepth = stepCommaItemUnquoted(body, i, braceDepth, allowCRLFCont)
	}
	if len(items)+1 > maxItems {
		return nil, true
	}
	return append(items, body[itemStart:]), false
}

func stepCommaItemUnquoted(body string, i, braceDepth int, allowCRLFCont bool) (int, byte, int) {
	switch body[i] {
	case '{':
		return i, 0, braceDepth + 1
	case '}':
		if braceDepth > 0 {
			braceDepth--
		}
		return i, 0, braceDepth
	default:
		next, nextQ := stepRawBraceWordByte(body, i, allowCRLFCont)
		return next, nextQ, braceDepth
	}
}
