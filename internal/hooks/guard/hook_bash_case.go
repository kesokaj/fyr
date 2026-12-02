package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

func unwrapRawCaseHeader(rawSeg string) (string, bool, bool) {
	pos := findRawCaseKeywordPos(rawSeg)
	if pos < 0 {
		return "", false, false
	}
	i, _ := scanRawTargetWord(rawSeg, skipGuardHorizSpace(rawSeg, pos+4))
	i = skipGuardHorizSpace(rawSeg, i)
	if !hasRawInKeywordAt(rawSeg, i) {
		return "", true, true
	}
	afterIn := skipGuardHorizSpace(rawSeg, i+2)
	if afterIn >= len(rawSeg) {
		return "", true, false
	}
	patEnd, ok := scanCaseArmPatternEnd(rawSeg, afterIn, true)
	if !ok {
		return "", true, true
	}
	return strings.TrimSpace(rawSeg[patEnd+1:]), true, false
}

func findRawCaseKeywordPos(rawSeg string) int {
	for i, q := 0, byte(0); i < len(rawSeg); i++ {
		if q != 0 {
			i, q = advanceShellQuoteWithSub(rawSeg, i, q)
			continue
		}
		if isRawCaseKeywordAt(rawSeg, i) {
			return i
		}
		i, q = stepRawCaseScanUnquoted(rawSeg, i)
	}
	return -1
}

func stepRawCaseScanUnquoted(rawSeg string, i int) (int, byte) {
	switch ch := rawSeg[i]; ch {
	case '\\':
		if next, ok := readledger.SkipLineContinuation(rawSeg, i); ok {
			return next, 0
		}
		return min(i+1, len(rawSeg)-1), 0
	case '\'', '"':
		return i, ch
	case '$':
		if i+1 < len(rawSeg) && rawSeg[i+1] == '\'' {
			return i + 1, '$'
		}
	}
	return i, 0
}

func isRawCaseKeywordAt(rawSeg string, i int) bool {
	if rawSeg[i] != 'c' || !strings.HasPrefix(rawSeg[i:], "case") {
		return false
	}
	if i > 0 && !strings.ContainsRune(" \t\r\n;|&({)", rune(rawSeg[i-1])) {
		return false
	}
	return i+4 < len(rawSeg) && (rawSeg[i+4] == ' ' || rawSeg[i+4] == '\t')
}

func hasRawInKeywordAt(rawSeg string, i int) bool {
	if !strings.HasPrefix(rawSeg[i:], "in") {
		return false
	}
	return i+2 >= len(rawSeg) || strings.ContainsRune(" \t\r\n", rune(rawSeg[i+2]))
}

func stripRawCaseArmHeader(segText string) (string, bool) {
	i := skipGuardHorizSpace(segText, 0)
	if i >= len(segText) {
		return "", false
	}
	hasOpen := segText[i] == '('
	if hasOpen {
		i = skipGuardHorizSpace(segText, i+1)
	}
	patEnd, ok := scanCaseArmPatternEnd(segText, i, false)
	if !ok {
		return "", false
	}
	rest := strings.TrimSpace(segText[patEnd+1:])
	if rest == "" {
		return "", false
	}
	if hasOpen {
		if toks, _, unparsed := tokenizeSegmentForGuard(rest); !unparsed && len(toks) == 0 {
			return "", false
		}
	}
	return rest, true
}

func scanCaseArmPatternEnd(s string, start int, allowSpaces bool) (int, bool) {
	q, sawChar := byte(0), false
	for i := start; i < len(s); i++ {
		if q != 0 {
			i, q = advanceShellQuoteWithSub(s, i, q)
			continue
		}
		resIdx, nextQ, saw, done, ok := stepCaseArmPatternByte(s, i, allowSpaces, sawChar)
		if done {
			return resIdx, ok
		}
		i, q, sawChar = resIdx, nextQ, saw
	}
	return 0, false
}

func stepCaseArmPatternByte(s string, i int, allowSpaces, sawChar bool) (int, byte, bool, bool, bool) {
	switch ch := s[i]; ch {
	case '\\':
		return stepCaseArmBackslash(s, i, sawChar)
	case '$', '<', '>':
		return stepCaseArmSigil(s, i, ch)
	case '`':
		return scanBacktickAtom(s, i+1) - 1, 0, true, false, false
	case '\'', '"':
		return i, ch, true, false, false
	case '(':
		if allowSpaces && !sawChar {
			return i, 0, sawChar, false, false
		}
		return 0, 0, sawChar, true, false
	case ')':
		return i, 0, sawChar, true, sawChar
	case ' ', '\t':
		return stepCaseArmSpace(s, i, allowSpaces, sawChar)
	default:
		return i, 0, true, false, false
	}
}

func stepCaseArmBackslash(s string, i int, sawChar bool) (int, byte, bool, bool, bool) {
	if next, ok := readledger.SkipLineContinuation(s, i); ok {
		return next, 0, sawChar, false, false
	}
	if i+1 < len(s) {
		return i + 1, 0, true, false, false
	}
	return i, 0, sawChar, false, false
}

func stepCaseArmSigil(s string, i int, ch byte) (int, byte, bool, bool, bool) {
	j := readledger.SkipLineContinuations(s, i+1)
	if ch == '$' && j < len(s) && s[j] == '\'' {
		return j, '$', true, false, false
	}
	if j < len(s) && s[j] == '(' {
		return scanBalancedParenAtom(s, j+1) - 1, 0, true, false, false
	}
	return i, 0, true, false, false
}

func stepCaseArmSpace(s string, i int, allowSpaces, sawChar bool) (int, byte, bool, bool, bool) {
	if allowSpaces {
		return i, 0, sawChar, false, false
	}
	j := skipGuardHorizSpace(s, i)
	if sawChar && j < len(s) && s[j] == ')' {
		return j, 0, sawChar, true, true
	}
	if sawChar && j < len(s) && s[j] == '|' {
		return skipGuardHorizSpace(s, j+1) - 1, 0, sawChar, false, false
	}
	return 0, 0, sawChar, true, false
}

func skipGuardHorizSpace(s string, pos int) int {
	for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
		pos++
	}
	return pos
}
