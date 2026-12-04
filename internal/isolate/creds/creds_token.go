package creds

import (
	"bytes"
	"crypto/sha256"
)

const maxPrivBodyHash = 2048

type credAcc struct {
	kinds    map[string]int
	unparsed map[string]int
	digests  map[string]map[[32]byte]int
	origin   sqliteOrigin
}

func (a *credAcc) record(kind string, tok []byte, ok bool) {
	a.kinds[kind]++
	if !ok {
		a.unparsed[kind]++
		return
	}
	if a.digests[kind] == nil {
		a.digests[kind] = map[[32]byte]int{}
	}
	a.digests[kind][sha256.Sum256(tok)]++
}

func (a *credAcc) recordPattern(c credPattern, b []byte, safeEnd int, skip [][2]int) {
	for _, loc := range c.re.FindAllIndex(b, -1) {
		if loc[0] < safeEnd && !skipCoveredMatch(c.kind, b, loc[0], loc[1], skip) {
			tok, ok := canonicalCredToken(c.kind, b, loc[0], loc[1], a.origin)
			a.record(c.kind, tok, ok)
		}
	}
}

func (a *credAcc) recordAWS(b []byte, safeEnd int, skip [][2]int) {
	for _, loc := range credAWS.FindAllIndex(b, -1) {
		if loc[0] < safeEnd && !inCoveredSpan(loc[0], loc[1], skip) {
			m := b[loc[0]:loc[1]]
			if !bytes.Equal(m, credExample) {
				a.record("aws-key", m, true)
			}
		}
	}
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

func recordWindowCreds(b []byte, safeEnd int, kinds, unparsed map[string]int, digests map[string]map[[32]byte]int) {
	recordWindowCredsSkip(b, safeEnd, nil, sqliteOrigin{}, kinds, unparsed, digests)
}

func recordWindowCredsSkip(b []byte, safeEnd int, skip [][2]int, origin sqliteOrigin, kinds, unparsed map[string]int, digests map[string]map[[32]byte]int) {
	ensureCredPatterns()
	acc := credAcc{kinds: kinds, unparsed: unparsed, digests: digests, origin: origin}
	for _, c := range credText {
		acc.recordPattern(c, b, safeEnd, skip)
	}
	acc.recordAWS(b, safeEnd, skip)
}

// canonicalCredToken returns a canonical token slice for cross-file baseline
// digesting when a full secret value, PEM body/span, or normalized full-line
// source/prose context can be extracted; otherwise ok is false so bare markers
// remain per-file count-bounded and never enter cross-file known[k] (BUG-542, BUG-544).
func canonicalCredToken(kind string, b []byte, start, end int, origin sqliteOrigin) ([]byte, bool) {
	switch kind {
	case "refresh-token":
		return canonicalRefreshToken(b, start, end, origin)
	case "private-key":
		return canonicalPrivKeyToken(b, start, end, origin)
	}
	return b[start:end], true
}

func canonicalRefreshToken(b []byte, start, end int, origin sqliteOrigin) ([]byte, bool) {
	tail := b[end:min(len(b), end+300)]
	if m := credRefreshVal.FindSubmatch(tail); m != nil {
		if len(bytes.Trim(bytes.TrimSpace(m[1]), "\"'`")) > 0 {
			return append(append([]byte("refresh-token:"), m[1]...), 0), true
		}
		return nil, false
	}
	if line, afterEnd, ok := peelLogicalLine(b, start, end, true, origin); ok && !followedByAssign(afterEnd) {
		return prefixToken("refresh-token-line:", b[start:end], line), true
	}
	return nil, false
}

func followedByAssign(afterEnd []byte) bool {
	norm := bytes.TrimSpace(normalizeSpan(afterEnd[:min(len(afterEnd), 128)]))
	return len(norm) > 0 && (norm[0] == ':' || norm[0] == '=')
}

func canonicalPrivKeyToken(b []byte, start, end int, origin sqliteOrigin) ([]byte, bool) {
	hdr := b[start:end]
	endTag := append([]byte("---"+"--END "), hdr[11:]...)
	tail := b[end:min(len(b), end+4096)]
	if next := credPrivBegin.FindIndex(tail); next != nil {
		tail = tail[:next[0]]
	}
	tail = tail[:beforeBinaryControl(tail)]
	if body, ok := extractPrivKeyBody(tail, endTag); ok {
		return prefixToken("private-key-body:", hdr, body), true
	}
	if span, ok := extractPrivKeySpan(tail, endTag); ok {
		return prefixToken("private-key-span:", hdr, span), true
	}
	if line, afterEnd, ok := peelLogicalLine(b, start, end, false, origin); ok {
		if next := credPrivBegin.FindIndex(afterEnd); next != nil {
			afterEnd = afterEnd[:next[0]]
		}
		afterEnd = afterEnd[:beforeBinaryControl(afterEnd)]
		if !followedByKeyContinuation(afterEnd) {
			return prefixToken("private-key-line:", hdr, line), true
		}
	}
	return nil, false
}

func prefixToken(tag string, hdr, body []byte) []byte {
	out := make([]byte, 0, len(tag)+len(hdr)+1+len(body))
	return append(append(append(out, tag...), hdr...), append([]byte{':'}, body...)...)
}

func extractPrivKeyBody(tail, endTag []byte) ([]byte, bool) {
	norm := normalizeSpan(tail)
	completeEnd := false
	if idx := bytes.Index(norm, endTag); idx >= 0 {
		norm, completeEnd = norm[:idx], true
	}
	body := make([]byte, 0, maxPrivBodyHash)
	for _, rawLine := range bytes.Split(norm, []byte{'\n'}) {
		line := stripLineNumPrefix(bytes.TrimSpace(rawLine))
		if len(line) == 0 || isPEMHeaderLine(line) {
			continue
		}
		if !isBase64Line(line) {
			completeEnd = false
			break
		}
		body = append(body, line[:min(len(line), maxPrivBodyHash-len(body))]...)
		if len(body) >= maxPrivBodyHash {
			break
		}
	}
	return body, (completeEnd && len(body) >= 4) || len(body) >= 64
}

func extractPrivKeySpan(tail, endTag []byte) ([]byte, bool) {
	idx := bytes.Index(tail, endTag)
	if idx < 0 {
		return nil, false
	}
	var lines [][]byte
	for _, rawLine := range bytes.Split(normalizeSpan(tail[:idx]), []byte{'\n'}) {
		if line := stripLineNumPrefix(bytes.TrimSpace(rawLine)); len(line) > 0 {
			lines = append(lines, line)
		}
	}
	joined := bytes.Join(lines, []byte{'\n'})
	return joined[:min(len(joined), maxPrivBodyHash)], len(joined) > 0
}

func normalizeSpan(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\r' {
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
			}
			out = append(out, '\n')
			continue
		}
		if b[i] != '\\' {
			out = append(out, b[i])
			continue
		}
		out, i = consumeEscapeRun(out, b, i)
	}
	return out
}

func consumeEscapeRun(out, b []byte, i int) ([]byte, int) {
	j := i
	for j < len(b) && b[j] == '\\' {
		j++
	}
	run := j - i
	if j >= len(b) {
		return append(out, '\\'), j - 1
	}
	switch b[j] {
	case 'r':
		k := j + 1
		for k < len(b) && k-(j+1) < run && b[k] == '\\' {
			k++
		}
		if k-(j+1) == run && k < len(b) && b[k] == 'n' {
			return append(out, '\n'), k
		}
		return append(out, '\n'), j
	case 'n':
		return append(out, '\n'), j
	case 't':
		return append(out, '\t'), j
	case '"':
		return append(out, '"'), j
	case 'u':
		if dec, step, ok := decodeUnicodeEscape(b, j); ok {
			return append(out, dec...), j + step
		}
		return append(out, '\\'), j - 1
	default:
		return append(out, '\\'), j - 1
	}
}

func followedByKeyContinuation(afterEnd []byte) bool {
	lines := bytes.Split(normalizeSpan(afterEnd[:min(len(afterEnd), 300)]), []byte{'\n'})
	checked := 0
	for _, rawLine := range lines {
		for _, p := range splitContParts(rawLine) {
			cand := cleanContToken(p)
			if len(cand) == 0 || isPEMHeaderLine(cand) {
				continue
			}
			if isKeyBodyToken(cand) {
				return true
			}
			if checked++; checked >= 8 {
				return false
			}
		}
	}
	return false
}

func splitContParts(line []byte) [][]byte {
	var parts [][]byte
	start := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		isConcat := c == '+' && (i == 0 || !isBase64Byte(line[i-1]) || i+1 >= len(line) || !isBase64Byte(line[i+1]))
		if c == ',' || c == '"' || c == '\'' || isConcat {
			parts = append(parts, line[start:i])
			start = i + 1
		}
	}
	return append(parts, line[start:])
}

func cleanContToken(p []byte) []byte {
	s := stripLineNumPrefix(bytes.TrimSpace(p))
	return bytes.Trim(s, " \t,:;+-\\[]{}()\"'`")
}

func isKeyBodyToken(cand []byte) bool {
	if len(cand) >= 12 && isBase64Line(cand) {
		return true
	}
	if idx := bytes.IndexAny(cand, ":="); idx >= 0 {
		val := cleanContToken(cand[idx+1:])
		if len(val) >= 12 && isBase64Line(val) {
			return true
		}
	}
	return false
}

func beforeBinaryControl(b []byte) int {
	for i, c := range b {
		if isBinaryControl(c) {
			return i
		}
	}
	return len(b)
}

func isBinaryControl(c byte) bool {
	return isLineBreakOrBin(c) && c != '\n' && c != '\r'
}

func isLineBreakOrBin(c byte) bool {
	return (c < 0x20 && c != '\t') || c == 0x7f
}

func stripLineNumPrefix(line []byte) []byte {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(line) || line[i] != ':' {
		return line
	}
	for i++; i < len(line) && (line[i] == ' ' || line[i] == '\t'); i++ {
	}
	return line[i:]
}

func isPEMHeaderLine(line []byte) bool {
	colon := bytes.IndexByte(line, ':')
	if colon <= 0 || colon+1 >= len(line) || (line[colon+1] != ' ' && line[colon+1] != '\t') {
		return false
	}
	for i := 0; i < colon; i++ {
		c := line[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9' && i > 0) || ((c == '-' || c == '_') && i > 0)
		if !ok {
			return false
		}
	}
	return true
}

func isBase64Byte(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '='
}

func isBase64Line(line []byte) bool {
	for _, c := range line {
		if !isBase64Byte(c) {
			return false
		}
	}
	return len(line) > 0
}
