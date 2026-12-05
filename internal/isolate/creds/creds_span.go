package creds

import "sort"

func inCoveredSpan(start, end int, spans [][2]int) bool {
	_, ok := coveredSpanFor(start, end, spans)
	return ok
}

func coveredSpanFor(start, end int, spans [][2]int) ([2]int, bool) {
	if len(spans) == 0 || start < 0 || end < start {
		return [2]int{}, false
	}
	idx := sort.Search(len(spans), func(i int) bool { return spans[i][1] > start })
	if idx < len(spans) && spans[idx][0] <= start && end <= spans[idx][1] {
		return spans[idx], true
	}
	return [2]int{}, false
}

func skipCoveredMatch(kind string, b []byte, start, end int, skip [][2]int) bool {
	span, ok := coveredSpanFor(start, end, skip)
	if !ok {
		return false
	}
	switch kind {
	case "private-key":
		return privKeySpanContained(b, end, span[1])
	case "refresh-token":
		return refreshTokenSpanContained(b, end, span[1])
	default:
		return true
	}
}

func privKeySpanContained(b []byte, end, spanEnd int) bool {
	if spanEnd >= len(b) {
		return true
	}
	sub := b[end : spanEnd+1]
	if beforeBinaryControl(sub) < len(sub) {
		return true
	}
	pe, ok := coveredPhysicalLineEnd(b, end, spanEnd)
	if !ok {
		return false
	}
	if end+4096 <= spanEnd && pe+300 <= spanEnd {
		return true
	}
	if credPrivBegin.FindIndex(b[end:spanEnd]) == nil {
		return false
	}
	return pe+300 <= spanEnd || credPrivBegin.FindIndex(b[pe:min(spanEnd, pe+256)]) != nil
}

func coveredPhysicalLineEnd(b []byte, end, spanEnd int) (int, bool) {
	pe := end
	for pe < spanEnd && pe-end < maxLineScan && !isLineBreakOrBin(b[pe]) {
		pe++
	}
	if pe >= spanEnd || pe-end >= maxLineScan {
		return 0, false
	}
	return pe, true
}

func refreshTokenSpanContained(b []byte, end, spanEnd int) bool {
	if spanEnd >= len(b) {
		return true
	}
	matched, resolved := refreshValResolvedInSpan(b, end, spanEnd)
	if !resolved {
		return false
	}
	if matched {
		return true
	}
	pe, ok := coveredPhysicalLineEnd(b, end, spanEnd)
	if !ok {
		return spanEnd-end < maxLineScan && isBinaryControl(b[spanEnd]) && !isASCIIWS(b[spanEnd]) && b[spanEnd] != '\v'
	}
	return pe+300 <= spanEnd || assignLookaheadStoppedInSpan(b, pe, spanEnd)
}

func refreshValResolvedInSpan(b []byte, end, spanEnd int) (matched, resolved bool) {
	if end+300 <= spanEnd {
		return credRefreshVal.FindIndex(b[end:end+300]) != nil, true
	}
	i := skipASCIIWS(b, end, spanEnd)
	if i == spanEnd {
		return false, !isASCIIWS(b[spanEnd]) && b[spanEnd] != ':'
	}
	if b[i] != ':' {
		return false, true
	}
	i = skipASCIIWS(b, i+1, spanEnd)
	if i == spanEnd {
		return false, false
	}
	if b[i] == '"' || b[i] == '\'' {
		return refreshQuotedValResolved(b, i, spanEnd)
	}
	return refreshBareValResolved(b, i, spanEnd)
}

func refreshQuotedValResolved(b []byte, qStart, spanEnd int) (matched, resolved bool) {
	q := b[qStart]
	limit := min(spanEnd, qStart+1+256)
	for j := qStart + 1; j < limit; j++ {
		switch b[j] {
		case q, '\r', '\n':
			return true, true
		case '\\':
			return refreshBareValResolved(b, qStart, spanEnd)
		}
	}
	if limit < spanEnd && b[limit] == q {
		return true, true
	}
	if limit < spanEnd {
		return refreshBareValResolved(b, qStart, spanEnd)
	}
	return false, false
}

func refreshBareValResolved(b []byte, start, spanEnd int) (matched, resolved bool) {
	limit := min(spanEnd, start+256)
	for j := start; j < limit; j++ {
		if isRefreshBareStop(b[j]) {
			return j > start, true
		}
	}
	if limit < spanEnd || start+256 <= spanEnd {
		return true, true
	}
	return false, false
}

func assignLookaheadStoppedInSpan(b []byte, pe, spanEnd int) bool {
	limit := min(spanEnd+1, pe+128)
	for i := pe; i < limit; i++ {
		c := b[i]
		if isASCIIWS(c) || c == '\v' {
			continue
		}
		return c < 0x80 && c != '\\' && c != ':' && c != '='
	}
	return limit <= spanEnd
}

func isASCIIWS(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

func skipASCIIWS(b []byte, start, limit int) int {
	i := start
	for i < limit && isASCIIWS(b[i]) {
		i++
	}
	return i
}

func isRefreshBareStop(c byte) bool {
	return isASCIIWS(c) || c == ',' || c == '}' || c == ']' || c == '`'
}
