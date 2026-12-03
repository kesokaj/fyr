package guard

import (
	"slices"
	"strings"
)

var bashBracketPOSIXClasses = []string{
	"alnum", "alpha", "ascii", "blank", "cntrl", "digit", "graph",
	"lower", "print", "punct", "space", "upper", "word", "xdigit",
}

func unwrapCaseHeaderTokensMode(rest []string, rawSeg string, allowCRLFCont bool) ([]string, []tokenExpandInfo, string, bool, bool, braceOverflowInfo) {
	if rawSeg != "" {
		if rem, remExp, body, unparsed, usedFallback, braceOv, handled := unwrapRawCaseHeaderTokensMode(rawSeg, allowCRLFCont); handled {
			return rem, remExp, body, unparsed, usedFallback, braceOv
		}
	}
	rem, unparsed := unwrapTokenizedCaseHeader(rest)
	return rem, nil, "", unparsed, false, braceOverflowInfo{}
}

func unwrapRawCaseHeaderTokensMode(rawSeg string, allowCRLFCont bool) ([]string, []tokenExpandInfo, string, bool, bool, braceOverflowInfo, bool) {
	body, ok, unparsed := unwrapRawCaseHeaderMode(rawSeg, allowCRLFCont)
	if !ok {
		return nil, nil, "", false, false, braceOverflowInfo{}, false
	}
	if unparsed && (IsRelaySession() || body == "") {
		return nil, nil, "", true, false, braceOverflowInfo{}, true
	}
	if body == "" {
		return nil, nil, "", false, false, braceOverflowInfo{}, true
	}
	rem, remExp, _, rUnparsed, usedFallback, braceOv := tokenizeSegmentForGuardDetailedMode(body, allowCRLFCont)
	return rem, remExp, body, unparsed || (rUnparsed && IsRelaySession()), usedFallback, braceOv, true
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

func unwrapRawCaseHeaderMode(rawSeg string, allowCRLFCont bool) (string, bool, bool) {
	pos, unparsed := findRawCaseKeywordPos(rawSeg, allowCRLFCont)
	if unparsed {
		return "", true, true
	}
	if pos < 0 {
		return "", false, false
	}
	i, ok := scanRawTargetWordMode(rawSeg, skipGuardHorizSpace(rawSeg, pos+4), allowCRLFCont)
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
	patEnd, ok, patUnparsed := scanCaseArmPatternEndMode(rawSeg, afterIn, true, allowCRLFCont)
	if !ok {
		return "", true, true
	}
	return strings.TrimSpace(rawSeg[patEnd+1:]), true, patUnparsed
}

func findRawCaseKeywordPos(rawSeg string, allowCRLFCont bool) (int, bool) {
	for i, q := 0, byte(0); i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(rawSeg, i, q, 0, allowCRLFCont)
			if u {
				return -1, true
			}
			i, q = next, nextQ
			continue
		}
		if isRawCaseKeywordAt(rawSeg, i) {
			return i, false
		}
		next, nextQ, u := stepRawCaseScanUnquoted(rawSeg, i, allowCRLFCont)
		if u {
			return -1, true
		}
		i, q = next, nextQ
	}
	return -1, false
}

func stepRawCaseScanUnquoted(rawSeg string, i int, allowCRLFCont bool) (int, byte, bool) {
	switch ch := rawSeg[i]; ch {
	case '\\':
		if next, ok := skipGuardLineCont(rawSeg, i, allowCRLFCont); ok {
			return next, 0, false
		}
		return min(i+1, len(rawSeg)-1), 0, false
	case '\'', '"':
		return i, ch, false
	case '`':
		end, u := scanBacktickAtomCheckedMode(rawSeg, i+1, allowCRLFCont)
		return end - 1, 0, u
	case '$', '<', '>', '&':
		return stepRawCaseSigilOrRedir(rawSeg, i, ch, allowCRLFCont)
	}
	return i, 0, false
}

func stepRawCaseSigilOrRedir(rawSeg string, i int, ch byte, allowCRLFCont bool) (int, byte, bool) {
	j := skipGuardLineConts(rawSeg, i+1, allowCRLFCont)
	if ch == '$' && j < len(rawSeg) {
		if rawSeg[j] == '\'' {
			return j, '$', false
		}
		if rawSeg[j] == '{' {
			end, _, u := scanGuardUnquotedBraceParamMode(rawSeg, j+1, 0, allowCRLFCont, nil)
			return end - 1, 0, u
		}
		if rawSeg[j] == '(' {
			end, u := scanDollarParenAtomMode(rawSeg, j+1, 0, allowCRLFCont)
			return end - 1, 0, u
		}
	}
	if (ch == '<' || ch == '>') && j < len(rawSeg) && rawSeg[j] == '(' {
		end, u := scanBalancedParenAtomMode(rawSeg, j+1, 0, allowCRLFCont)
		return end - 1, 0, u
	}
	if opEnd, _, isOp := matchRedirectOpAtMode(rawSeg, i, allowCRLFCont); isOp {
		next, ok := consumeRawRedirectTargetMode(rawSeg, opEnd, allowCRLFCont)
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

func stripRawCaseArmHeaderMode(segText string, allowCRLFCont bool) (string, bool, bool) {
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
	patEnd, ok, patUnparsed := scanCaseArmPatternEndMode(segText, i, false, allowCRLFCont)
	if !ok {
		return "", false, patUnparsed
	}
	rest := strings.TrimSpace(segText[patEnd+1:])
	if rest == "" {
		return "", false, patUnparsed
	}
	if hasOpen {
		if toks, _, unparsed := tokenizeSegmentForGuardMode(rest, allowCRLFCont); !unparsed && len(toks) == 0 {
			return "", false, patUnparsed
		}
	}
	return rest, true, patUnparsed
}

type caseArmScanner struct {
	q              byte
	sawChar        bool
	allowSpaces    bool
	allowCRLFCont  bool
	hasLeadingOpen bool
	extDepth       int
	prevExtPrefix  bool
	unparsed       bool
}

func isExtglobPrefixByte(c byte) bool {
	return c == '@' || c == '*' || c == '+' || c == '?' || c == '!'
}

func scanCaseArmPatternEndMode(s string, start int, allowSpaces, allowCRLFCont bool) (int, bool, bool) {
	sc := caseArmScanner{allowSpaces: allowSpaces, allowCRLFCont: allowCRLFCont}
	for i := start; i < len(s); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(s, i, sc.q, 0, sc.allowCRLFCont)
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
		end, u := scanBacktickAtomCheckedMode(s, i+1, sc.allowCRLFCont)
		sc.sawChar, sc.prevExtPrefix, sc.unparsed = true, false, sc.unparsed || u
		return end - 1, false, false
	case '\'', '"':
		sc.q, sc.sawChar, sc.prevExtPrefix = ch, true, false
		return i, false, false
	case '[':
		sc.sawChar, sc.prevExtPrefix = true, false
		closeIdx, ok, u := scanShellBracketExprMode(s, i+1, 0, sc.allowCRLFCont)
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
	if next, ok := skipGuardLineCont(s, i, sc.allowCRLFCont); ok {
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
	j := skipGuardLineConts(s, i+1, sc.allowCRLFCont)
	sc.sawChar, sc.prevExtPrefix = true, false
	if ch == '$' && j < len(s) && s[j] == '\'' {
		sc.q = '$'
		return j, false, false
	}
	if ch == '$' && j < len(s) && s[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParamMode(s, j+1, 0, sc.allowCRLFCont, nil)
		sc.unparsed = sc.unparsed || u
		return end - 1, false, false
	}
	if j < len(s) && s[j] == '(' {
		var end int
		var u bool
		if ch == '$' {
			end, u = scanDollarParenAtomMode(s, j+1, 0, sc.allowCRLFCont)
		} else {
			end, u = scanBalancedParenAtomMode(s, j+1, 0, sc.allowCRLFCont)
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

// scanShellBracketExprMode scans a glob bracket expression [...] starting right
// after '['. It honors leading '!'/'^', leading literal ']', shell quotes
// ('...', "...", $'...'), embedded expansions, backslash escapes, and valid
// POSIX classes ([:class:], [=c=], [.c.]). Unquoted shell metacharacters or
// whitespace immediately abort the bracket scan so unclosed '[' never swallows
// shell control structure. Returns (closeIdx, closed, unparsed).
func scanShellBracketExprMode(s string, start, depth int, allowCRLFCont bool) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return 0, false, true
	}
	pos, q, unparsed := skipBracketLeadingSpecial(s, start), byte(0), false
	for pos < len(s) {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(s, pos, q, depth+1, allowCRLFCont)
			unparsed, pos, q = unparsed || u, next+1, nextQ
			continue
		}
		next, nextQ, u, closed, stop := stepShellBracketByte(s, pos, depth, allowCRLFCont)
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

func stepShellBracketByte(s string, pos, depth int, allowCRLFCont bool) (int, byte, bool, bool, bool) {
	switch s[pos] {
	case ' ', '\t', '\n', '\r', '(', ')', ';', '|', '&', '<', '>':
		return pos, 0, false, false, true
	case '\\':
		return stepShellBracketBackslash(s, pos, allowCRLFCont), 0, false, false, false
	case '\'', '"':
		return pos + 1, s[pos], false, false, false
	case '`':
		end, u := scanBacktickAtomCheckedMode(s, pos+1, allowCRLFCont)
		return end, 0, u, false, false
	case '$':
		return stepShellBracketDollar(s, pos, depth, allowCRLFCont)
	case '[':
		return stepShellBracketPOSIXClass(s, pos), 0, false, false, false
	case ']':
		return pos, 0, false, true, true
	default:
		return pos + 1, 0, false, false, false
	}
}

func stepShellBracketDollar(s string, pos, depth int, allowCRLFCont bool) (int, byte, bool, bool, bool) {
	j := skipGuardLineConts(s, pos+1, allowCRLFCont)
	if j >= len(s) {
		return pos + 1, 0, false, false, false
	}
	switch s[j] {
	case '\'':
		return j + 1, '$', false, false, false
	case '{':
		end, _, u := scanGuardUnquotedBraceParamMode(s, j+1, depth+1, allowCRLFCont, nil)
		return end, 0, u, false, false
	case '(':
		end, u := scanDollarParenAtomMode(s, j+1, depth+1, allowCRLFCont)
		return end, 0, u, false, false
	default:
		return pos + 1, 0, false, false, false
	}
}

func stepShellBracketBackslash(s string, pos int, allowCRLFCont bool) int {
	if next, ok := skipGuardLineCont(s, pos, allowCRLFCont); ok {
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
	switch marker := s[pos+1]; marker {
	case ':':
		return stepShellBracketNamedClass(s, pos)
	case '=', '.':
		if pos+4 < len(s) && isBracketSingleClassByte(marker, s[pos+2]) && s[pos+3] == marker && s[pos+4] == ']' {
			return pos + 5
		}
		return pos + 1
	default:
		return pos + 1
	}
}

func stepShellBracketNamedClass(s string, pos int) int {
	for k := pos + 2; k+1 < len(s) && k-(pos+2) <= 6; k++ {
		if s[k] == ':' && s[k+1] == ']' {
			if slices.Contains(bashBracketPOSIXClasses, s[pos+2:k]) {
				return k + 2
			}
			return pos + 1
		}
		if s[k] < 'a' || s[k] > 'z' {
			return pos + 1
		}
	}
	return pos + 1
}

func isBracketSingleClassByte(marker, c byte) bool {
	if c < 0x21 || c >= 0x7f || c == marker {
		return false
	}
	return !strings.ContainsRune("'\"\\$`[]();|&<>", rune(c))
}

func extractZshBracketCaseBodyMode(segText string, allowCRLFCont bool) (string, bool) {
	if !strings.Contains(segText, "[") || !strings.Contains(segText, "]") || !strings.Contains(segText, ")") {
		return "", false
	}
	body, ok, _ := unwrapRawCaseHeaderMode(segText, allowCRLFCont)
	if !ok {
		body, ok, _ = stripRawCaseArmHeaderMode(segText, allowCRLFCont)
	}
	if !ok || body == "" || !strings.Contains(body, "]") {
		return "", false
	}
	prefixLen := len(segText) - len(body)
	if prefixLen <= 0 || !strings.Contains(segText[:prefixLen], "[") {
		return "", false
	}
	rest, restOK, _ := stripRawCaseArmHeaderMode(body, allowCRLFCont)
	return rest, restOK && rest != ""
}
