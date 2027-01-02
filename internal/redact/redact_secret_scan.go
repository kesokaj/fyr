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

func isFieldSepQuotedKey(s string, j int, inDQ bool) bool {
	n, limit := len(s), min(len(s), j+64)
	if inDQ && j+1 < n && s[j] == '\\' && s[j+1] == '"' {
		for k := j + 2; k < limit && s[k] != '\n' && s[k] != '\r' && s[k] != '"'; k++ {
			if s[k] == '\\' && k+1 < n && s[k+1] == '"' {
				return skipHSpaceHasColon(s, k+2)
			}
		}
		return false
	}
	q, k := s[j], j+1
	for k < limit && s[k] != q && s[k] != '\n' && s[k] != '\r' {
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

func isFieldSep(s string, i int, inDQ, inSQ bool) bool {
	j, n := i+1, len(s)
	if j >= n || isASCIIWhite(s[j]) {
		return true
	}
	ch := s[j]
	if isClosingDelim(ch) {
		k := skipClosingDelims(s, j)
		if isOuterQuoteAt(s, k, inDQ, inSQ) {
			k++
		}
		return k >= n || isASCIIWhite(s[k])
	}
	if ch == '"' || ch == '\'' || (inDQ && j+1 < n && ch == '\\' && s[j+1] == '"') {
		return isFieldSepQuotedKey(s, j, inDQ)
	}
	if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' {
		return isFieldSepBareKey(s, j)
	}
	return false
}

func isContainerFollowSep(s string, k int, inDQ, inSQ bool) bool {
	if isFieldSep(s, k, inDQ, inSQ) {
		return true
	}
	n := len(s)
	if k+1 >= n {
		return false
	}
	if s[k+1] == '{' {
		return isFieldSep(s, k+1, inDQ, inSQ)
	}
	if s[k+1] != '[' {
		return false
	}
	return isFieldSep(s, k+1, inDQ, inSQ) || (k+2 < n && s[k+2] == '{' && isFieldSep(s, k+2, inDQ, inSQ))
}

func isCleanCloseEnd(s string, idx int, inDQ, inSQ bool) bool {
	n := len(s)
	if idx >= n || isASCIIWhite(s[idx]) {
		return true
	}
	if s[idx] == ',' || s[idx] == ';' {
		return isFieldSep(s, idx, inDQ, inSQ)
	}
	if !isClosingDelim(s[idx]) {
		return false
	}
	k := skipClosingDelims(s, idx)
	if isOuterQuoteAt(s, k, inDQ, inSQ) {
		return isCleanCloseEnd(s, k+1, inDQ && s[k] != '"', inSQ && s[k] != '\'')
	}
	if k >= n || isASCIIWhite(s[k]) {
		return true
	}
	return (s[k] == ',' || s[k] == ';') && isContainerFollowSep(s, k, inDQ, inSQ)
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

func stepEscapedQuoteEscape(s string, i int) (next int, closed bool) {
	n := len(s)
	if i+1 >= n {
		return i + 1, false
	}
	if s[i+1] == '"' {
		return i + 2, true
	}
	if i+3 < n && s[i:i+4] == `\\\"` {
		return i + 4, false
	}
	if s[i+1] != '\n' && s[i+1] != '\r' {
		return i + 2, false
	}
	return i + 1, false
}

func matchEscapedQuotedSecretValue(s string, valStart int, inDQ, inSQ bool) (accepted, handled bool) {
	n, i := len(s), valStart+2
	for i < n && s[i] != '\n' && s[i] != '\r' && (!inDQ || s[i] != '"') {
		if s[i] != '\\' {
			i++
			continue
		}
		next, closed := stepEscapedQuoteEscape(s, i)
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
	if valStart+1 < len(s) && s[valStart] == '\\' && s[valStart+1] == '"' {
		return matchEscapedQuotedSecretValue(s, valStart, inDQ, inSQ)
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

func scanMidTokenQuote(s string, i int, q byte, inDQ, inSQ bool) int {
	endIdx, closed := scanQuotedEnd(s, i, q)
	if closed {
		return endIdx + 1
	}
	return scanToLineOrOuterQuoteEnd(s, i, inDQ, inSQ)
}

func scanMidTokenEscapedQuote(s string, i int) int {
	n, j := len(s), i+2
	for j < n && s[j] != '\n' && s[j] != '\r' && s[j] != '"' {
		if s[j] != '\\' {
			j++
			continue
		}
		next, closed := stepEscapedQuoteEscape(s, j)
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
		if inDQ && ch == '\\' && end+1 < n && s[end+1] == '"' {
			end = scanMidTokenEscapedQuote(s, end)
			continue
		}
		if ch == '\\' && end+1 < n && s[end+1] != '\n' && s[end+1] != '\r' {
			end += 2
			continue
		}
		if (ch == '"' && !inDQ) || (ch == '\'' && !inSQ && !isContractionApostrophe(s, start, end)) {
			end = scanMidTokenQuote(s, end, ch, inDQ, inSQ)
			continue
		}
		end++
	}
	return s[start:end]
}
