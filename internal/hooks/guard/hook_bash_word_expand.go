package guard

import "strings"

const (
	maxBraceExpandPasses    = 4
	maxBraceWordExpandSteps = 64
	maxBraceExpandItems     = 32
	maxCharBraceExpandItems = 64
	maxBraceWordCapHalf     = 16
)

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

// expandRawSegmentBracesMode expands top-level unquoted comma and sequence brace
// expressions (e.g. {bash,-c,"git push"} or {g..g}it push) in a raw segment
// while leaving quoted strings, ${...} parameter expansions, { ...; } groups,
// and shell assignment words untouched. Returns overflow=true if expansion
// limits are exceeded while preserving head/tail items and all subsequent words.
func expandRawSegmentBracesMode(seg string, allowCRLFCont bool) (string, bool) {
	if !mayHaveBraceExpansion(seg, allowCRLFCont) {
		return seg, false
	}
	maxTotal := max(len(seg)*8, 16384)
	var out strings.Builder
	out.Grow(len(seg))
	overflow := false
	for i := 0; i < len(seg); {
		if isBraceWordSep(seg[i]) {
			out.WriteByte(seg[i])
			i++
			continue
		}
		if seg[i] == '#' {
			i = copyBraceCommentLine(seg, i, &out)
			continue
		}
		wEnd := scanRawBraceWordEnd(seg, i, allowCRLFCont)
		word := seg[i:wEnd]
		budget := braceWordBudget(len(word), maxTotal-out.Len())
		expanded, ok, wordOver := expandWordAllBraces(word, allowCRLFCont, budget)
		overflow = overflow || wordOver
		if ok {
			out.WriteString(expanded)
		} else {
			out.WriteString(word)
		}
		i = wEnd
	}
	return out.String(), overflow
}

func braceWordBudget(wordLen, remaining int) int {
	budget := min(max(wordLen*4, 1024), max(wordLen, 4096))
	if remaining < budget {
		return max(remaining, 0)
	}
	return budget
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

func expandWordAllBraces(word string, allowCRLFCont bool, maxWordLen int) (string, bool, bool) {
	norm := stripUnquotedBraceLineConts(word, allowCRLFCont)
	if !mayHaveBraceExpansion(norm, allowCRLFCont) {
		return word, false, false
	}
	active, changed, overflow := expandBraceWordLoop(norm, allowCRLFCont)
	if !changed {
		return word, false, overflow
	}
	joined, joinOver := joinExpandedBraceWords(active, maxWordLen)
	if joined == "" && len(active) > 0 && active[0] != "" {
		return word, false, true
	}
	return joined, true, overflow || joinOver
}

func expandBraceWordLoop(norm string, allowCRLFCont bool) ([]string, bool, bool) {
	active, changed, overflow := []string{norm}, false, false
	for step := range maxBraceWordExpandSteps {
		next, stepChanged, stepOver := expandBraceWordStep(active, step, allowCRLFCont)
		overflow = overflow || stepOver
		if !stepChanged {
			return active, changed, overflow
		}
		changed = true
		overflow = overflow || step >= maxBraceExpandPasses || len(next) > maxBraceExpandItems
		active = next
		if !anyWordMayHaveBrace(active, allowCRLFCont) {
			return active, changed, overflow
		}
		if len(active) > maxBraceExpandItems {
			active = capHeadTailStrings(active, maxBraceWordCapHalf)
		}
	}
	return active, changed, true
}

func expandBraceWordStep(active []string, step int, allowCRLFCont bool) ([]string, bool, bool) {
	var next []string
	changed, overflow := false, false
	for _, w := range active {
		openIdx, closeIdx, items, ok, gOver := findFirstBraceGroup(w, allowCRLFCont)
		overflow = overflow || gOver
		if !ok || len(items) == 0 {
			next = append(next, w)
			continue
		}
		changed = true
		if step > 0 && len(items) > maxBraceExpandItems {
			items = capHeadTailStrings(items, maxBraceWordCapHalf)
			overflow = true
		}
		prefix, suffix := w[:openIdx], w[closeIdx+1:]
		for _, it := range items {
			next = append(next, prefix+it+suffix)
		}
	}
	if step > 0 && len(next) > maxBraceExpandItems {
		next = dedupBraceWords(next)
	}
	return next, changed, overflow
}

func anyWordMayHaveBrace(words []string, allowCRLFCont bool) bool {
	for _, w := range words {
		if mayHaveBraceExpansion(w, allowCRLFCont) {
			return true
		}
	}
	return false
}

func capHeadTailStrings(in []string, half int) []string {
	if len(in) <= half*2 {
		return in
	}
	out := make([]string, 0, half*2)
	out = append(out, in[:half]...)
	return append(out, in[len(in)-half:]...)
}

func dedupBraceWords(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func joinExpandedBraceWords(words []string, maxLen int) (string, bool) {
	if len(words) == 0 {
		return "", false
	}
	total := len(words) - 1
	for _, w := range words {
		total += len(w)
	}
	if total <= maxLen {
		return strings.Join(words, " "), false
	}
	if maxLen <= 0 {
		return "", true
	}
	return joinHeadTailBraceWords(words, maxLen), true
}

func joinHeadTailBraceWords(words []string, maxLen int) string {
	headEnd, headLen := selectBraceHeadEnd(words, maxLen)
	tailStart, tailLen := selectBraceTailStart(words, headEnd, maxLen-headLen)
	var b strings.Builder
	b.Grow(headLen + tailLen)
	writeJoinedSlice(&b, words[:headEnd])
	writeJoinedSlice(&b, words[tailStart:])
	return b.String()
}

func selectBraceHeadEnd(words []string, maxLen int) (int, int) {
	headBudget := maxLen / 2
	headEnd, headLen := 0, 0
	for headEnd < len(words) {
		add := len(words[headEnd])
		if headEnd > 0 {
			add++
		}
		if headLen+add > maxLen || (headEnd > 0 && headLen+add > headBudget) {
			break
		}
		headLen += add
		headEnd++
	}
	return headEnd, headLen
}

func selectBraceTailStart(words []string, headEnd, remBudget int) (int, int) {
	tailStart, tailLen := len(words), 0
	for tailStart > headEnd {
		add := len(words[tailStart-1])
		if headEnd > 0 || tailStart < len(words) {
			add++
		}
		if tailLen+add > remBudget {
			break
		}
		tailLen += add
		tailStart--
	}
	return tailStart, tailLen
}

func writeJoinedSlice(b *strings.Builder, words []string) {
	for _, w := range words {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(w)
	}
}

func findFirstBraceGroup(word string, allowCRLFCont bool) (int, int, []string, bool, bool) {
	openIdx, closeIdx, isComma, ok := scanWordBraceSpans(word, true, false, allowCRLFCont)
	if !ok {
		return 0, 0, nil, false, false
	}
	if isComma {
		items, totalItems, maxDepth := extractFlattenedCommaItems(word, openIdx, closeIdx, allowCRLFCont)
		overflow := totalItems > maxBraceExpandItems || maxDepth > maxBraceExpandPasses
		return openIdx, closeIdx, items, true, overflow
	}
	seqItems, isSeq, seqOver := parseBraceSequence(word[openIdx+1 : closeIdx])
	if !isSeq {
		return 0, 0, nil, false, false
	}
	return openIdx, closeIdx, seqItems, true, seqOver
}

func extractFlattenedCommaItems(word string, openIdx, closeIdx int, allowCRLFCont bool) ([]string, int, int) {
	sub := word[openIdx : closeIdx+1]
	anyClose, commaClose := buildCommaSpanTables(sub, allowCRLFCont)
	return collectFlattenedItems(sub, anyClose, commaClose, allowCRLFCont)
}

func buildCommaSpanTables(sub string, allowCRLFCont bool) ([]int, []int) {
	anyClose := make([]int, len(sub))
	commaClose := make([]int, len(sub))
	var stack []braceSpanFrame
	var q byte
	for i := 0; i < len(sub); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(sub, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		switch sub[i] {
		case '{':
			stack = append(stack, braceSpanFrame{openIdx: i})
		case ',':
			if n := len(stack); n > 0 {
				stack[n-1].commaCount++
			}
		case '}':
			if n := len(stack); n > 0 {
				f := stack[n-1]
				stack = stack[:n-1]
				anyClose[f.openIdx] = i
				if f.commaCount > 0 {
					commaClose[f.openIdx] = i
				}
			}
		default:
			i, q = stepRawBraceWordByte(sub, i, allowCRLFCont)
		}
	}
	return anyClose, commaClose
}

func isPureWrapperEnd(sub string, closeIdx int) bool {
	return closeIdx+1 < len(sub) && (sub[closeIdx+1] == ',' || sub[closeIdx+1] == '}')
}

type flattenState struct {
	items          []string
	pureEnd        []int
	totalItems     int
	itemStart      int
	maxDepth       int
	atItemStart    bool
	justClosedPure bool
}

func collectFlattenedItems(sub string, anyClose, commaClose []int, allowCRLFCont bool) ([]string, int, int) {
	st := flattenState{
		pureEnd:     []int{len(sub) - 1},
		itemStart:   1,
		maxDepth:    1,
		atItemStart: true,
	}
	var q byte
	for i := 1; i < len(sub); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(sub, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			st.atItemStart, st.justClosedPure = false, false
			continue
		}
		i, q = st.stepUnquoted(sub, i, anyClose, commaClose, allowCRLFCont)
	}
	return st.items, st.totalItems, st.maxDepth
}

func (st *flattenState) stepUnquoted(sub string, i int, anyClose, commaClose []int, allowCRLFCont bool) (int, byte) {
	switch sub[i] {
	case '{':
		if st.atItemStart && commaClose[i] > 0 && isPureWrapperEnd(sub, commaClose[i]) {
			st.pureEnd = append(st.pureEnd, commaClose[i])
			st.maxDepth = max(st.maxDepth, len(st.pureEnd))
			st.itemStart, st.atItemStart, st.justClosedPure = i+1, true, false
			return i, 0
		}
		st.atItemStart, st.justClosedPure = false, false
		if anyClose[i] > 0 {
			return anyClose[i], 0
		}
		return i, 0
	case ',':
		if !st.justClosedPure {
			st.items, st.totalItems = appendDedupBraceItem(st.items, sub[st.itemStart:i], st.totalItems)
		}
		st.itemStart, st.atItemStart, st.justClosedPure = i+1, true, false
		return i, 0
	case '}':
		if n := len(st.pureEnd); n > 0 && i == st.pureEnd[n-1] {
			if !st.justClosedPure {
				st.items, st.totalItems = appendDedupBraceItem(st.items, sub[st.itemStart:i], st.totalItems)
			}
			st.pureEnd = st.pureEnd[:n-1]
			st.itemStart, st.atItemStart, st.justClosedPure = i+1, false, true
			return i, 0
		}
		st.atItemStart, st.justClosedPure = false, false
		return i, 0
	default:
		st.atItemStart, st.justClosedPure = false, false
		return stepRawBraceWordByte(sub, i, allowCRLFCont)
	}
}

func appendDedupBraceItem(items []string, item string, totalItems int) ([]string, int) {
	totalItems++
	if item == "" && len(items) > 0 && items[len(items)-1] == "" {
		return items, totalItems
	}
	return append(items, item), totalItems
}
