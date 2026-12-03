package guard

import (
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

func unwrapCaseHeaderTokens(rest []string, rawSeg string) ([]string, []tokenExpandInfo, string, bool, bool) {
	if rawSeg != "" {
		if rem, remExp, body, unparsed, usedFallback, handled := unwrapRawCaseHeaderTokens(rawSeg); handled {
			return rem, remExp, body, unparsed, usedFallback
		}
	}
	rem, unparsed := unwrapTokenizedCaseHeader(rest)
	return rem, nil, "", unparsed, false
}

func unwrapRawCaseHeaderTokens(rawSeg string) ([]string, []tokenExpandInfo, string, bool, bool, bool) {
	body, ok, unparsed := unwrapRawCaseHeader(rawSeg)
	if !ok {
		return nil, nil, "", false, false, false
	}
	if unparsed && (IsRelaySession() || body == "") {
		return nil, nil, "", true, false, true
	}
	if body == "" {
		return nil, nil, "", false, false, true
	}
	rem, remExp, _, rUnparsed, usedFallback := tokenizeSegmentForGuardWithExp(body)
	return rem, remExp, body, unparsed || (rUnparsed && IsRelaySession()), usedFallback, true
}

func unwrapTokenizedCaseHeader(rest []string) ([]string, bool) {
	if len(rest) < 2 {
		return nil, true
	}
	inRel := slices.Index(rest[1:], "in")
	if inRel < 0 {
		return nil, true
	}
	afterIn := rest[inRel+2:]
	if len(afterIn) == 0 {
		return nil, false
	}
	for j, tok := range afterIn {
		if idx := strings.IndexByte(tok, ')'); idx >= 0 {
			return prependNonEmpty(tok[idx+1:], afterIn[j+1:]), false
		}
	}
	return nil, true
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
	patEnd, ok, patUnparsed := scanCaseArmPatternEnd(rawSeg, afterIn, true)
	if !ok {
		return "", true, true
	}
	return strings.TrimSpace(rawSeg[patEnd+1:]), true, patUnparsed
}

func findRawCaseKeywordPos(rawSeg string) (int, bool) {
	for i, q := 0, byte(0); i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(rawSeg, i, q, 0)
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

func stripRawCaseArmHeader(segText string) (string, bool, bool) {
	i := skipGuardHorizSpace(segText, 0)
	if i >= len(segText) {
		return "", false, false
	}
	if hasRawInKeywordAt(segText, i) {
		if next := skipGuardHorizSpace(segText, i+2); next < len(segText) {
			i = next
		}
	}
	hasOpen := segText[i] == '('
	if hasOpen {
		i = skipGuardHorizSpace(segText, i+1)
	}
	patEnd, ok, patUnparsed := scanCaseArmPatternEnd(segText, i, false)
	if !ok {
		return "", false, patUnparsed
	}
	rest := strings.TrimSpace(segText[patEnd+1:])
	if rest == "" {
		return "", false, patUnparsed
	}
	if hasOpen {
		if toks, _, unparsed := tokenizeSegmentForGuard(rest); !unparsed && len(toks) == 0 {
			return "", false, patUnparsed
		}
	}
	return rest, true, patUnparsed
}

type caseArmScanner struct {
	q              byte
	sawChar        bool
	allowSpaces    bool
	hasLeadingOpen bool
	extDepth       int
	prevExtPrefix  bool
	unparsed       bool
}

func isExtglobPrefixByte(c byte) bool {
	return c == '@' || c == '*' || c == '+' || c == '?' || c == '!'
}

func scanCaseArmPatternEnd(s string, start int, allowSpaces bool) (int, bool, bool) {
	sc := caseArmScanner{allowSpaces: allowSpaces}
	for i := start; i < len(s); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(s, i, sc.q, 0)
			sc.unparsed = sc.unparsed || u
			i, sc.q, sc.prevExtPrefix = next, nextQ, false
			continue
		}
		resIdx, done, ok := sc.stepByte(s, i)
		if done {
			return resIdx, ok, sc.unparsed
		}
		i = resIdx
	}
	return 0, false, sc.unparsed || sc.q != 0
}

func (sc *caseArmScanner) stepByte(s string, i int) (int, bool, bool) {
	switch ch := s[i]; ch {
	case '\\':
		return sc.stepBackslash(s, i)
	case '$', '<', '>':
		return sc.stepSigil(s, i, ch)
	case '`':
		end, u := scanBacktickAtomChecked(s, i+1)
		sc.sawChar, sc.prevExtPrefix, sc.unparsed = true, false, sc.unparsed || u
		return end - 1, false, false
	case '\'', '"':
		sc.q, sc.sawChar, sc.prevExtPrefix = ch, true, false
		return i, false, false
	case '[':
		sc.sawChar, sc.prevExtPrefix = true, false
		closeIdx, ok, u := scanShellBracketExpr(s, i+1, 0)
		sc.unparsed = sc.unparsed || u
		if ok {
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
		sc.unparsed = sc.unparsed || u
		return end - 1, false, false
	}
	if j < len(s) && s[j] == '(' {
		var end int
		var u bool
		if ch == '$' {
			end, u = scanDollarParenAtom(s, j+1)
		} else {
			end, u = scanBalancedParenAtom(s, j+1)
		}
		sc.unparsed = sc.unparsed || u
		return end - 1, false, false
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
// after '['. It honors leading '!'/'^', leading literal ']', shell quotes
// ('...', "...", $'...'), embedded expansions, backslash escapes, and POSIX
// classes ([:...:], [=...=], [....]). Returns (closeIdx, closed, unparsed).
func scanShellBracketExpr(s string, start, depth int) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return 0, false, true
	}
	pos, q, unparsed := skipBracketLeadingSpecial(s, start), byte(0), false
	for pos < len(s) {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(s, pos, q, depth+1)
			unparsed, pos, q = unparsed || u, next+1, nextQ
			continue
		}
		next, nextQ, u, closed, stop := stepShellBracketByte(s, pos, depth)
		unparsed = unparsed || u
		if closed {
			return next, true, unparsed
		}
		if stop {
			return 0, false, unparsed
		}
		pos, q = next, nextQ
	}
	return 0, false, unparsed || q != 0
}

func skipBracketLeadingSpecial(s string, pos int) int {
	if pos < len(s) && (s[pos] == '!' || s[pos] == '^') {
		pos++
	}
	if pos < len(s) && s[pos] == ']' {
		pos++
	}
	return pos
}

func stepShellBracketByte(s string, pos, depth int) (int, byte, bool, bool, bool) {
	switch s[pos] {
	case '\n':
		return pos, 0, false, false, true
	case '\\':
		return stepShellBracketBackslash(s, pos), 0, false, false, false
	case '\'', '"':
		return pos + 1, s[pos], false, false, false
	case '`':
		end, u := scanBacktickAtomChecked(s, pos+1)
		return end, 0, u, false, false
	case '$':
		return stepShellBracketDollar(s, pos, depth)
	case '[':
		return stepShellBracketPOSIXClass(s, pos), 0, false, false, false
	case ']':
		return pos, 0, false, true, true
	default:
		return pos + 1, 0, false, false, false
	}
}

func stepShellBracketDollar(s string, pos, depth int) (int, byte, bool, bool, bool) {
	j := readledger.SkipLineContinuations(s, pos+1)
	if j >= len(s) {
		return pos + 1, 0, false, false, false
	}
	switch s[j] {
	case '\'':
		return j + 1, '$', false, false, false
	case '{':
		end, _, u := scanGuardUnquotedBraceParam(s, j+1, depth+1, nil)
		return end, 0, u, false, false
	case '(':
		end, u := scanDollarParenAtomDepth(s, j+1, depth+1)
		return end, 0, u, false, false
	default:
		return pos + 1, 0, false, false, false
	}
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
		if s[k] == marker && s[k+1] == ']' {
			if k == pos+2 {
				return pos + 1
			}
			return k + 2
		}
		if !isBracketPOSIXClassByte(marker, s[k]) {
			return pos + 1
		}
	}
	return pos + 1
}

func isBracketPOSIXClassByte(marker, c byte) bool {
	if marker == ':' {
		return c >= 'a' && c <= 'z'
	}
	return c != '\n' && c != '\'' && c != '"' && c != '\\' && c != '$' && c != '`' && c != ']'
}
