package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

func unwrapRawCaseHeader(rawSeg string) (string, bool, bool) {
	pos, unparsed := findRawCaseKeywordPos(rawSeg)
	if unparsed {
		return "", true, true
	}
	if pos < 0 {
		return "", false, false
	}
	i, ok := scanRawTargetWord(rawSeg, skipGuardHorizSpace(rawSeg, pos+4))
	if !ok {
		return "", true, true
	}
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

func findRawCaseKeywordPos(rawSeg string) (int, bool) {
	for i, q := 0, byte(0); i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(rawSeg, i, q)
			if u {
				return -1, true
			}
			i, q = next, nextQ
			continue
		}
		if isRawCaseKeywordAt(rawSeg, i) {
			return i, false
		}
		i, q = stepRawCaseScanUnquoted(rawSeg, i)
	}
	return -1, false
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
		if j := readledger.SkipLineContinuations(rawSeg, i+1); j < len(rawSeg) {
			if rawSeg[j] == '\'' {
				return j, '$'
			}
			if rawSeg[j] == '{' {
				end, _, _ := scanGuardUnquotedBraceParam(rawSeg, j+1, 0, nil)
				return end - 1, 0
			}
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
	if i+2 >= len(rawSeg) {
		return true
	}
	if rawSeg[i+2] == '\r' {
		return i+3 < len(rawSeg) && rawSeg[i+3] == '\n'
	}
	return strings.ContainsRune(" \t\n(", rune(rawSeg[i+2]))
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

type caseArmScanner struct {
	q              byte
	sawChar        bool
	allowSpaces    bool
	hasLeadingOpen bool
	extDepth       int
	prevExtPrefix  bool
}

func isExtglobPrefixByte(c byte) bool {
	return c == '@' || c == '*' || c == '+' || c == '?' || c == '!'
}

func scanCaseArmPatternEnd(s string, start int, allowSpaces bool) (int, bool) {
	sc := caseArmScanner{allowSpaces: allowSpaces}
	for i := start; i < len(s); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(s, i, sc.q)
			if u {
				return 0, false
			}
			i, sc.q, sc.prevExtPrefix = next, nextQ, false
			continue
		}
		resIdx, done, ok := sc.stepByte(s, i)
		if done {
			return resIdx, ok
		}
		i = resIdx
	}
	return 0, false
}

func (sc *caseArmScanner) stepByte(s string, i int) (int, bool, bool) {
	switch ch := s[i]; ch {
	case '\\':
		return sc.stepBackslash(s, i)
	case '$', '<', '>':
		return sc.stepSigil(s, i, ch)
	case '`':
		end, u := scanBacktickAtomChecked(s, i+1)
		sc.sawChar, sc.prevExtPrefix = true, false
		return end - 1, u, false
	case '\'', '"':
		sc.q, sc.sawChar, sc.prevExtPrefix = ch, true, false
		return i, false, false
	case '(':
		return sc.stepOpenParen(i)
	case ')':
		return sc.stepCloseParen(i)
	case ' ', '\t':
		return sc.stepSpace(s, i)
	default:
		sc.sawChar, sc.prevExtPrefix = true, isExtglobPrefixByte(ch)
		return i, false, false
	}
}

func (sc *caseArmScanner) stepOpenParen(i int) (int, bool, bool) {
	if sc.allowSpaces && !sc.sawChar && !sc.hasLeadingOpen {
		sc.hasLeadingOpen, sc.prevExtPrefix = true, false
		return i, false, false
	}
	if sc.prevExtPrefix {
		sc.extDepth++
		sc.sawChar, sc.prevExtPrefix = true, false
		return i, false, false
	}
	return 0, true, false
}

func (sc *caseArmScanner) stepCloseParen(i int) (int, bool, bool) {
	if sc.extDepth > 0 {
		sc.extDepth--
		sc.prevExtPrefix = false
		return i, false, false
	}
	return i, true, sc.sawChar
}

func (sc *caseArmScanner) stepBackslash(s string, i int) (int, bool, bool) {
	if next, ok := readledger.SkipLineContinuation(s, i); ok {
		return next, false, false
	}
	sc.prevExtPrefix = false
	if i+1 < len(s) {
		sc.sawChar = true
		return i + 1, false, false
	}
	return i, false, false
}

func (sc *caseArmScanner) stepSigil(s string, i int, ch byte) (int, bool, bool) {
	j := readledger.SkipLineContinuations(s, i+1)
	sc.sawChar, sc.prevExtPrefix = true, false
	if ch == '$' && j < len(s) && s[j] == '\'' {
		sc.q = '$'
		return j, false, false
	}
	if ch == '$' && j < len(s) && s[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParam(s, j+1, 0, nil)
		return end - 1, u, false
	}
	if j < len(s) && s[j] == '(' {
		end, u := scanBalancedParenAtom(s, j+1)
		return end - 1, u, false
	}
	return i, false, false
}

func (sc *caseArmScanner) stepSpace(s string, i int) (int, bool, bool) {
	sc.prevExtPrefix = false
	if sc.allowSpaces {
		return i, false, false
	}
	if sc.extDepth > 0 {
		return 0, true, false
	}
	j := skipGuardHorizSpace(s, i)
	if sc.sawChar && j < len(s) && s[j] == ')' {
		return j, true, true
	}
	if sc.sawChar && j < len(s) && s[j] == '|' {
		return skipGuardHorizSpace(s, j+1) - 1, false, false
	}
	return 0, true, false
}

func skipGuardHorizSpace(s string, pos int) int {
	for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
		pos++
	}
	return pos
}
