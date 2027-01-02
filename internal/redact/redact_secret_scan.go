package redact

import "strings"

func isASCIIWhite(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func isClosingDelim(b byte) bool {
	return b == ')' || b == ']' || b == '}'
}

func isQuotedValueTerminator(b byte) bool {
	return isASCIIWhite(b) || b == ',' || b == ';' || isClosingDelim(b)
}

func isOuterQuoteAt(s string, idx int, inDQ, inSQ bool) bool {
	return idx < len(s) && ((s[idx] == '"' && inDQ) || (s[idx] == '\'' && inSQ))
}

func skipClosingDelims(s string, idx int) int {
	for idx < len(s) && isClosingDelim(s[idx]) {
		idx++
	}
	return idx
}

func skipHSpaceHasColon(s string, k int) bool {
	for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
		k++
	}
	return k < len(s) && s[k] == ':'
}

func isFieldSepEscapedQuotedKey(s string, j, limit int, eq byte) bool {
	for k := j + 2; k < limit && s[k] != '\n' && s[k] != '\r' && s[k] != eq; {
		if s[k] != '\\' {
			k++
			continue
		}
		next, closed := stepEscapedQuoteEscape(s, k, eq)
		if closed {
			return skipHSpaceHasColon(s, next)
		}
		k = next
	}
	return false
}

func isFieldSepQuotedKey(s string, j int, inDQ, inSQ bool) bool {
	n, limit := len(s), min(len(s), j+64)
	if isEscapedFieldQuoteAt(s, j, inDQ, inSQ) {
		return isFieldSepEscapedQuotedKey(s, j, limit, s[j+1])
	}
	q, k := s[j], j+1
	for k < limit && s[k] != q && s[k] != '\n' && s[k] != '\r' {
		if s[k] == '\\' && k+1 < n && s[k+1] != '\n' && s[k+1] != '\r' {
			k += 2
			continue
		}
		k++
	}
	return k < limit && s[k] == q && skipHSpaceHasColon(s, k+1)
}

func isFieldSepBareKey(s string, j int) bool {
	limit := min(len(s), j+64)
	k := j + 1
	for k < limit && (isPEMAlnum(s[k]) || s[k] == '_' || s[k] == '.' || s[k] == '-') {
		k++
	}
	if k >= len(s) || s[k] != '=' || k+1 >= len(s) {
		return false
	}
	nxt := s[k+1]
	return nxt != '=' && nxt != '"' && nxt != '\'' && !isQuotedValueTerminator(nxt)
}

func isEscapedFieldQuoteAt(s string, j int, inDQ, inSQ bool) bool {
	return j+1 < len(s) && s[j] == '\\' && ((inDQ && s[j+1] == '"') || (inSQ && s[j+1] == '\''))
}

func stepOuterQuoteAt(s string, idx int, inDQ, inSQ bool) (int, bool, bool, bool) {
	if !isOuterQuoteAt(s, idx, inDQ, inSQ) {
		return idx, inDQ, inSQ, false
	}
	return idx + 1, inDQ && s[idx] != '"', inSQ && s[idx] != '\'', true
}

func stepContainerOpen(s string, j int) (int, bool) {
	n := len(s)
	if j >= n || (s[j] != '{' && s[j] != '[') {
		return j, false
	}
	if s[j] == '[' && j+1 < n && s[j+1] == '{' {
		j += 2
	} else {
		j++
	}
	for j < n && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	return j, true
}

func isFieldSepToken(s string, j int, inDQ, inSQ, inContainer bool) bool {
	ch := s[j]
	if ch == '"' || ch == '\'' || isEscapedFieldQuoteAt(s, j, inDQ, inSQ) {
		return isFieldSepQuotedKey(s, j, inDQ, inSQ)
	}
	if !inContainer && ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_') {
		return isFieldSepBareKey(s, j)
	}
	return false
}

func stepSepChain(s string, sepIdx int, inDQ, inSQ, afterCloser bool) (int, bool, bool, bool, bool, bool) {
	j, n := sepIdx+1, len(s)
	if j >= n || isASCIIWhite(s[j]) {
		return j, inDQ, inSQ, false, true, true
	}
	if s[j] == ',' || s[j] == ';' {
		return j, inDQ, inSQ, false, true, false
	}
	inContainer := false
	if afterCloser && !strings.HasPrefix(s[j:], "[REDACTED]") {
		j, inContainer = stepContainerOpen(s, j)
		if j >= n || s[j] == '\n' || s[j] == '\r' {
			return j, inDQ, inSQ, false, true, true
		}
	}
	if strings.HasPrefix(s[j:], "[REDACTED]") {
		idx, dq, sq, stepped := stepOuterQuoteAt(s, j+len("[REDACTED]"), inDQ, inSQ)
		return idx, dq, sq, afterCloser && !inContainer && !stepped, false, false
	}
	if isClosingDelim(s[j]) {
		return j, inDQ, inSQ, false, false, false
	}
	return j, inDQ, inSQ, false, true, isFieldSepToken(s, j, inDQ, inSQ, inContainer)
}

func stepCloserPrefix(s string, idx int, inDQ, inSQ bool) (int, bool, bool, bool, bool, bool) {
	if !isClosingDelim(s[idx]) {
		return idx, inDQ, inSQ, false, false, false
	}
	idx = skipClosingDelims(s, idx)
	if idx >= len(s) || isASCIIWhite(s[idx]) {
		return idx, inDQ, inSQ, true, true, true
	}
	var stepped bool
	idx, inDQ, inSQ, stepped = stepOuterQuoteAt(s, idx, inDQ, inSQ)
	return idx, inDQ, inSQ, true, false, stepped
}

func isCleanCloseEnd(s string, idx int, inDQ, inSQ bool) bool {
	n, carryCloser := len(s), false
	for {
		if idx >= n || isASCIIWhite(s[idx]) {
			return true
		}
		var afterCloser, done, stepped bool
		idx, inDQ, inSQ, afterCloser, done, stepped = stepCloserPrefix(s, idx, inDQ, inSQ)
		if done {
			return true
		}
		if stepped {
			carryCloser = false
			continue
		}
		if !afterCloser {
			afterCloser = carryCloser
		}
		carryCloser = false
		if s[idx] != ',' && s[idx] != ';' {
			return false
		}
		var ok bool
		idx, inDQ, inSQ, carryCloser, done, ok = stepSepChain(s, idx, inDQ, inSQ, afterCloser)
		if done {
			return ok
		}
	}
}

func isQuoteToggle(s string, i int, open bool) bool {
	if open || i == 0 || !isPEMAlnum(s[i-1]) {
		return true
	}
	switch s[i-1] {
	case 'r', 'R', 'b', 'B', 'u', 'U', 'f', 'F':
		return i == 1 || !isPEMAlnum(s[i-2])
	}
	return false
}

func isEscapedByte(nxt byte, inQ bool) bool {
	return nxt != '\n' && nxt != '\r' && (inQ || nxt == '\\' || nxt == '"' || nxt == '\'')
}

type secretScanCursor struct {
	pos        int
	inDQ       bool
	inSQ       bool
	parenDepth int
}

func (c *secretScanCursor) stepEscape(s string, target int) bool {
	inQ := c.inDQ || c.inSQ
	if c.pos+1 < target {
		if isEscapedByte(s[c.pos+1], inQ) {
			c.pos += 2
			return false
		}
	} else if target < len(s) && isEscapedByte(s[target], inQ) {
		return true
	}
	c.pos++
	return false
}

func (c *secretScanCursor) advanceTo(s string, target int) {
	if target < c.pos {
		c.pos = strings.LastIndexAny(s[:target], "\n\r") + 1
		c.inDQ, c.inSQ, c.parenDepth = false, false, 0
	}
	for c.pos < target {
		ch := s[c.pos]
		if ch == '\n' || ch == '\r' {
			c.inDQ, c.inSQ, c.parenDepth = false, false, 0
			c.pos++
			continue
		}
		if ch == '\\' {
			if c.stepEscape(s, target) {
				break
			}
			continue
		}
		c.stepChar(s, ch)
		c.pos++
	}
}

func (c *secretScanCursor) stepChar(s string, ch byte) {
	if ch == '"' && !c.inSQ && isQuoteToggle(s, c.pos, c.inDQ) {
		c.inDQ = !c.inDQ
	} else if ch == '\'' && !c.inDQ && isQuoteToggle(s, c.pos, c.inSQ) {
		c.inSQ = !c.inSQ
	} else if !c.inDQ && !c.inSQ {
		if ch == '(' {
			c.parenDepth++
		} else if ch == ')' && c.parenDepth > 0 {
			c.parenDepth--
		}
	}
}

func isQuotedValueClosedCleanly(s string, closeEnd int, q byte, inDQ, inSQ bool) bool {
	if isCleanCloseEnd(s, closeEnd, inDQ, inSQ) {
		return true
	}
	hasOther := closeEnd < len(s) && ((q != '"' && s[closeEnd] == '"' && inDQ) || (q != '\'' && s[closeEnd] == '\'' && inSQ))
	return hasOther && isCleanCloseEnd(s, closeEnd+1, inDQ && s[closeEnd] != '"', inSQ && s[closeEnd] != '\'')
}

func stepEscapedQuoteEscape(s string, i int, q byte) (next int, closed bool) {
	n := len(s)
	if i+1 >= n {
		return i + 1, false
	}
	if s[i+1] == q {
		return i + 2, true
	}
	if i+3 < n && s[i+1] == '\\' && s[i+2] == '\\' && (s[i+3] == '\\' || s[i+3] == q) {
		return i + 4, false
	}
	if s[i+1] != '\n' && s[i+1] != '\r' {
		return i + 2, false
	}
	return i + 1, false
}

func matchEscapedQuotedSecretValue(s string, valStart int, q byte, inDQ, inSQ bool) (accepted, handled bool) {
	n, i := len(s), valStart+2
	stopOuter := (q == '"' && inDQ) || (q == '\'' && inSQ)
	for i < n && s[i] != '\n' && s[i] != '\r' && (!stopOuter || s[i] != q) {
		if s[i] != '\\' {
			i++
			continue
		}
		next, closed := stepEscapedQuoteEscape(s, i, q)
		if closed {
			return i > valStart+2 || !isQuotedValueClosedCleanly(s, next, 0, inDQ, inSQ), true
		}
		i = next
	}
	unclosed := i > valStart+2
	return unclosed, unclosed
}

func scanQuotedEnd(s string, valStart int, q byte) (closeIdx int, closed bool) {
	n, i := len(s), valStart+1
	for i < n && s[i] != '\n' && s[i] != '\r' {
		if s[i] == '\\' && i+1 < n && s[i+1] != '\n' && s[i+1] != '\r' {
			i += 2
			continue
		}
		if s[i] == q {
			return i, true
		}
		i++
	}
	return i, false
}

func matchQuotedSecretValue(s string, valStart int, inDQ, inSQ bool) (accepted, handled bool) {
	if valStart+1 < len(s) && s[valStart] == '\\' && (s[valStart+1] == '"' || s[valStart+1] == '\'') {
		return matchEscapedQuotedSecretValue(s, valStart, s[valStart+1], inDQ, inSQ)
	}
	if valStart >= len(s) || (s[valStart] != '"' && s[valStart] != '\'') {
		return false, false
	}
	q := s[valStart]
	endIdx, closed := scanQuotedEnd(s, valStart, q)
	if closed {
		return endIdx > valStart+1 || !isQuotedValueClosedCleanly(s, endIdx+1, q, inDQ, inSQ), true
	}
	hasOpen := (q == '"' && inDQ) || (q == '\'' && inSQ)
	unclosed := endIdx > valStart+1 && !hasOpen
	return unclosed, unclosed
}

func isContractionApostrophe(s string, start, i int) bool {
	if i <= start || s[i-1] < 'a' || s[i-1] > 'z' {
		return false
	}
	k := i + 1
	for k < min(len(s), i+4) && s[k] >= 'a' && s[k] <= 'z' {
		k++
	}
	switch s[i+1 : k] {
	case "t", "s", "m", "d", "re", "ve", "ll":
		return k >= len(s) || !isPEMAlnum(s[k])
	}
	return false
}

func scanToLineOrOuterQuoteEnd(s string, start int, inDQ, inSQ bool) int {
	end, n := start, len(s)
	for end < n && s[end] != '\n' && s[end] != '\r' {
		if s[end] == '\\' && end+1 < n && s[end+1] != '\n' && s[end+1] != '\r' {
			end += 2
			continue
		}
		if isOuterQuoteAt(s, end, inDQ, inSQ) && (end+1 >= n || isQuotedValueTerminator(s[end+1])) {
			break
		}
		end++
	}
	return end
}

func scanMidTokenQuote(s string, start, i int, q byte, inDQ, inSQ bool) int {
	endIdx, closed := scanQuotedEnd(s, i, q)
	if closed {
		return endIdx + 1
	}
	if q == '\'' && isContractionApostrophe(s, start, i) {
		return i + 1
	}
	return scanToLineOrOuterQuoteEnd(s, i, inDQ, inSQ)
}

func scanMidTokenEscapedQuote(s string, i int, q byte, inDQ, inSQ bool) int {
	n, j := len(s), i+2
	stopOuter := (q == '"' && inDQ) || (q == '\'' && inSQ)
	for j < n && s[j] != '\n' && s[j] != '\r' && (!stopOuter || s[j] != q) {
		if s[j] != '\\' {
			j++
			continue
		}
		next, closed := stepEscapedQuoteEscape(s, j, q)
		if closed {
			return next
		}
		j = next
	}
	return j
}

func scanBareSecretToken(s string, start int, inDQ, inSQ bool) string {
	end, n := start, len(s)
	for end < n && !isASCIIWhite(s[end]) {
		ch := s[end]
		if ch == '\\' && end+1 < n && (s[end+1] == '"' || s[end+1] == '\'') {
			end = scanMidTokenEscapedQuote(s, end, s[end+1], inDQ, inSQ)
			continue
		}
		if ch == '\\' && end+1 < n && s[end+1] != '\n' && s[end+1] != '\r' {
			end += 2
			continue
		}
		if (ch == '"' && !inDQ) || (ch == '\'' && !inSQ) {
			end = scanMidTokenQuote(s, start, end, ch, inDQ, inSQ)
			continue
		}
		end++
	}
	return s[start:end]
}
