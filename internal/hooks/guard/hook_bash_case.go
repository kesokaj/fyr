package guard

import (
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

func unwrapCaseHeaderTokens(rest []string, rawSeg string) ([]string, []int, string, bool) {
	if rawSeg != "" {
		if body, ok, unparsed := unwrapRawCaseHeader(rawSeg); ok {
			if unparsed {
				return nil, nil, "", true
			}
			if body == "" {
				return nil, nil, "", false
			}
			rem, remExp, _, rUnparsed := tokenizeSegmentForGuardWithExp(body)
			return rem, remExp, body, rUnparsed
		}
	}
	if len(rest) < 2 {
		return nil, nil, "", true
	}
	inRel := slices.Index(rest[1:], "in")
	if inRel < 0 {
		return nil, nil, "", true
	}
	afterIn := rest[inRel+2:]
	if len(afterIn) == 0 {
		return nil, nil, "", false
	}
	for j, tok := range afterIn {
		if idx := strings.IndexByte(tok, ')'); idx >= 0 {
			return prependNonEmpty(tok[idx+1:], afterIn[j+1:]), nil, "", false
		}
	}
	return nil, nil, "", true
}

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
		next, nextQ, u := stepRawCaseScanUnquoted(rawSeg, i)
		if u {
			return -1, true
		}
		i, q = next, nextQ
	}
	return -1, false
}

func stepRawCaseScanUnquoted(rawSeg string, i int) (int, byte, bool) {
	switch ch := rawSeg[i]; ch {
	case '\\':
		if next, ok := readledger.SkipLineContinuation(rawSeg, i); ok {
			return next, 0, false
		}
		return min(i+1, len(rawSeg)-1), 0, false
	case '\'', '"':
		return i, ch, false
	case '`':
		end, u := scanBacktickAtomChecked(rawSeg, i+1)
		return end - 1, 0, u
	case '$', '<', '>', '&':
		return stepRawCaseSigilOrRedir(rawSeg, i, ch)
	}
	return i, 0, false
}

func stepRawCaseSigilOrRedir(rawSeg string, i int, ch byte) (int, byte, bool) {
	j := readledger.SkipLineContinuations(rawSeg, i+1)
	if ch == '$' && j < len(rawSeg) {
		if rawSeg[j] == '\'' {
			return j, '$', false
		}
		if rawSeg[j] == '{' {
			end, _, u := scanGuardUnquotedBraceParam(rawSeg, j+1, 0, nil)
			return end - 1, 0, u
		}
		if rawSeg[j] == '(' {
			end, u := scanDollarParenAtom(rawSeg, j+1)
			return end - 1, 0, u
		}
	}
	if (ch == '<' || ch == '>') && j < len(rawSeg) && rawSeg[j] == '(' {
		end, u := scanBalancedParenAtom(rawSeg, j+1)
		return end - 1, 0, u
	}
	if opEnd, _, isOp := matchRedirectOpAt(rawSeg, i); isOp {
		next, ok := consumeRawRedirectTarget(rawSeg, opEnd)
		return next - 1, 0, !ok
	}
	return i, 0, false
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
	case '[':
		sc.sawChar, sc.prevExtPrefix = true, false
		if closeIdx, ok := scanShellBracketExpr(s, i+1); ok {
			return closeIdx, false, false
		}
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
		var end int
		var u bool
		if ch == '$' {
			end, u = scanDollarParenAtom(s, j+1)
		} else {
			end, u = scanBalancedParenAtom(s, j+1)
		}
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

// scanShellBracketExpr scans a glob bracket expression [...] starting right
// after '['. It honors leading '!'/'^', leading literal ']', backslash escapes,
// and POSIX classes ([:...:], [=...=], [....]). Returns (closeIdx, true) on
// match, or (0, false) if unclosed so callers fall back to literal '['.
func scanShellBracketExpr(s string, start int) (int, bool) {
	pos := start
	if pos < len(s) && (s[pos] == '!' || s[pos] == '^') {
		pos++
	}
	if pos < len(s) && s[pos] == ']' {
		pos++
	}
	for pos < len(s) {
		switch s[pos] {
		case '\n':
			return 0, false
		case '\\':
			pos = stepShellBracketBackslash(s, pos)
		case '[':
			pos = stepShellBracketPOSIXClass(s, pos)
		case ']':
			return pos, true
		default:
			pos++
		}
	}
	return 0, false
}

func stepShellBracketBackslash(s string, pos int) int {
	if next, ok := readledger.SkipLineContinuation(s, pos); ok {
		return next + 1
	}
	if pos+1 < len(s) {
		return pos + 2
	}
	return len(s)
}

func stepShellBracketPOSIXClass(s string, pos int) int {
	if pos+1 >= len(s) {
		return pos + 1
	}
	marker := s[pos+1]
	if marker != ':' && marker != '=' && marker != '.' {
		return pos + 1
	}
	for k := pos + 2; k+1 < len(s); k++ {
		if s[k] == '\n' {
			return pos + 1
		}
		if s[k] == marker && s[k+1] == ']' {
			return k + 2
		}
	}
	return pos + 1
}
