package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

func tokenizeSegmentForGuard(seg string) ([]string, bool, bool) {
	cleaned, hasStdin, unparsed := stripRawSegmentRedirects(seg)
	if unparsed {
		return nil, hasStdin, true
	}
	return TokenizeShellSegment(cleaned), hasStdin, false
}

type rawRedirScanner struct {
	buf          []byte
	hasStdin     bool
	q            byte
	wordStart    int
	allDigits    bool
	pureUnquoted bool
}

func stripRawSegmentRedirects(seg string) (string, bool, bool) {
	sc := rawRedirScanner{
		buf:          make([]byte, 0, len(seg)),
		allDigits:    true,
		pureUnquoted: true,
	}
	for i := 0; i < len(seg); i++ {
		if sc.q != 0 {
			if !sc.stepQuoted(seg, &i) {
				return "", sc.hasStdin, true
			}
			continue
		}
		next, stop, ok := sc.stepUnquoted(seg, i)
		if !ok {
			return "", sc.hasStdin, true
		}
		if stop {
			return string(sc.buf), sc.hasStdin, false
		}
		i = next
	}
	return string(sc.buf), sc.hasStdin, sc.q != 0
}

func (sc *rawRedirScanner) stepQuoted(seg string, i *int) bool {
	next, nextQ, u := advanceShellQuoteWithSub(seg, *i, sc.q)
	sc.buf = append(sc.buf, seg[*i:next+1]...)
	*i, sc.q = next, nextQ
	return !u
}

func (sc *rawRedirScanner) resetWord() {
	sc.wordStart, sc.allDigits, sc.pureUnquoted = len(sc.buf), true, true
}

func (sc *rawRedirScanner) stepUnquoted(seg string, i int) (int, bool, bool) {
	switch ch := seg[i]; ch {
	case ' ', '\t', '\n', '(', ')', ';', '|':
		sc.buf = append(sc.buf, ch)
		sc.resetWord()
	case '\r':
		sc.buf = append(sc.buf, ch)
		if i+1 < len(seg) && seg[i+1] == '\n' {
			sc.resetWord()
		} else {
			sc.allDigits = false
		}
	case '\\':
		return sc.stepBackslash(seg, i), false, true
	case '#':
		if len(sc.buf) == sc.wordStart {
			return i, true, true
		}
		sc.allDigits = false
		sc.buf = append(sc.buf, ch)
	case '\'', '"':
		sc.q, sc.allDigits, sc.pureUnquoted = ch, false, false
		sc.buf = append(sc.buf, ch)
	case '`':
		end, u := scanBacktickAtomChecked(seg, i+1)
		sc.buf = append(sc.buf, seg[i:end]...)
		sc.allDigits, sc.pureUnquoted = false, false
		return end - 1, false, !u
	case '$', '<', '>', '&':
		return sc.stepRedirOrAtom(seg, i)
	default:
		sc.allDigits = sc.allDigits && ch >= '0' && ch <= '9'
		sc.buf = append(sc.buf, ch)
	}
	return i, false, true
}

func (sc *rawRedirScanner) stepBackslash(seg string, i int) int {
	if next, ok := readledger.SkipLineContinuation(seg, i); ok {
		return next
	}
	end := min(i+2, len(seg))
	sc.buf = append(sc.buf, seg[i:end]...)
	sc.allDigits, sc.pureUnquoted = false, false
	return end - 1
}

func (sc *rawRedirScanner) stepRedirOrAtom(seg string, i int) (int, bool, bool) {
	if next, matched, ok := sc.trySubOrAnsiQuote(seg, i); matched {
		return next, false, ok
	}
	opEnd, isStdin, isOp := matchRedirectOpAt(seg, i)
	sc.hasStdin = sc.hasStdin || isStdin
	if !isOp {
		sc.buf = append(sc.buf, seg[i])
		if seg[i] == '&' {
			sc.resetWord()
		} else {
			sc.allDigits, sc.pureUnquoted = false, false
		}
		return i, false, true
	}
	sc.trimPendingFDPrefix(seg[i])
	next, ok := consumeRawRedirectTarget(seg, opEnd)
	if !ok {
		return next, false, false
	}
	sc.buf = append(sc.buf, ' ')
	sc.resetWord()
	return next - 1, false, true
}

func (sc *rawRedirScanner) trySubOrAnsiQuote(seg string, i int) (int, bool, bool) {
	ch := seg[i]
	if ch != '$' && ch != '<' && ch != '>' {
		return i, false, true
	}
	j := readledger.SkipLineContinuations(seg, i+1)
	if j >= len(seg) {
		return i, false, true
	}
	if ch == '$' && seg[j] == '\'' {
		sc.buf = append(sc.buf, '$', '\'')
		sc.q, sc.allDigits, sc.pureUnquoted = '$', false, false
		return j, true, true
	}
	if ch == '$' && seg[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParam(seg, j+1, 0, nil)
		sc.buf = append(append(sc.buf, '$', '{'), seg[j+1:end]...)
		sc.allDigits, sc.pureUnquoted = false, false
		return end - 1, true, !u
	}
	if seg[j] == '(' {
		end, u := scanBalancedParenAtom(seg, j+1)
		sc.hasStdin = sc.hasStdin || ch == '<'
		sc.buf = append(append(sc.buf, ch, '('), seg[j+1:end]...)
		sc.allDigits, sc.pureUnquoted = false, false
		return end - 1, true, !u
	}
	return i, false, true
}

func (sc *rawRedirScanner) trimPendingFDPrefix(ch byte) {
	if ch == '&' || len(sc.buf) <= sc.wordStart {
		return
	}
	if sc.allDigits || (sc.pureUnquoted && isNamedFDPrefix(string(sc.buf[sc.wordStart:]))) {
		sc.buf = sc.buf[:sc.wordStart]
	}
}

func consumeRawRedirectTarget(seg string, opEnd int) (int, bool) {
	i := readledger.SkipLineContinuations(seg, opEnd)
	if i < len(seg) && (seg[i] == '<' || seg[i] == '>') {
		return i, false
	}
	for i < len(seg) {
		if next, ok := readledger.SkipLineContinuation(seg, i); ok {
			i = next + 1
		} else if seg[i] == ' ' || seg[i] == '\t' {
			i++
		} else {
			break
		}
	}
	if _, _, isOp := matchRedirectOpAt(seg, i); i >= len(seg) || isOp {
		return i, false
	}
	return scanRawTargetWord(seg, i)
}

func scanRawTargetWord(seg string, i int) (int, bool) {
	q, saw := byte(0), false
	for ; i < len(seg); i++ {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSub(seg, i, q)
			if u {
				return next, false
			}
			i, q = next, nextQ
			continue
		}
		next, nextQ, wordSaw, done, ok := stepRawTargetWordByte(seg, i)
		if !ok {
			return next, false
		}
		if done {
			return i, saw
		}
		i, q, saw = next, nextQ, saw || wordSaw
	}
	return i, saw && q == 0
}

func stepRawTargetWordByte(seg string, i int) (int, byte, bool, bool, bool) {
	switch ch := seg[i]; ch {
	case ' ', '\t', '\n':
		return i, 0, false, true, true
	case '\r':
		if i+1 < len(seg) && seg[i+1] == '\n' {
			return i, 0, false, true, true
		}
		return i, 0, true, false, true
	case '\\':
		if next, ok := readledger.SkipLineContinuation(seg, i); ok {
			return next, 0, false, false, true
		}
		return min(i+1, len(seg)-1), 0, true, false, true
	case '\'', '"':
		return i, ch, true, false, true
	case '`':
		end, u := scanBacktickAtomChecked(seg, i+1)
		return end - 1, 0, true, false, !u
	case '$', '<', '>':
		return stepRawTargetSigil(seg, i, ch)
	case '&':
		if j := readledger.SkipLineContinuations(seg, i+1); j < len(seg) && seg[j] == '>' {
			return i, 0, false, true, true
		}
		return i, 0, true, false, true
	default:
		return i, 0, true, false, true
	}
}

func stepRawTargetSigil(seg string, i int, ch byte) (int, byte, bool, bool, bool) {
	j := readledger.SkipLineContinuations(seg, i+1)
	if ch == '$' && j < len(seg) && seg[j] == '\'' {
		return j, '$', true, false, true
	}
	if ch == '$' && j < len(seg) && seg[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParam(seg, j+1, 0, nil)
		return end - 1, 0, true, false, !u
	}
	if j < len(seg) && seg[j] == '(' {
		end, u := scanBalancedParenAtom(seg, j+1)
		return end - 1, 0, true, false, !u
	}
	if ch == '$' {
		return i, 0, true, false, true
	}
	return i, 0, false, true, true
}

func matchRedirectOpAt(s string, i int) (int, bool, bool) {
	if i < 0 || i >= len(s) {
		return 0, false, false
	}
	j := readledger.SkipLineContinuations(s, i+1)
	if s[i] == '&' {
		return matchAmpRedirectOpAt(s, j)
	}
	if s[i] != '>' && s[i] != '<' {
		return 0, false, false
	}
	if j < len(s) && s[j] == '(' {
		return 0, false, false
	}
	if s[i] == '<' {
		return matchStdinRedirectOpAt(s, i, j)
	}
	return matchStdoutRedirectOpAt(s, i, j)
}

func matchAmpRedirectOpAt(s string, j int) (int, bool, bool) {
	if j >= len(s) || s[j] != '>' {
		return 0, false, false
	}
	if k := readledger.SkipLineContinuations(s, j+1); k < len(s) && s[k] == '>' {
		return k + 1, false, true
	}
	return j + 1, false, true
}

func matchStdinRedirectOpAt(s string, i, j int) (int, bool, bool) {
	if j >= len(s) {
		return i + 1, true, true
	}
	if s[j] == '<' {
		if k := readledger.SkipLineContinuations(s, j+1); k < len(s) && (s[k] == '<' || s[k] == '-') {
			return k + 1, true, true
		}
		return j + 1, true, true
	}
	if s[j] == '>' || s[j] == '&' {
		return j + 1, true, true
	}
	return i + 1, true, true
}

func matchStdoutRedirectOpAt(s string, i, j int) (int, bool, bool) {
	if j < len(s) && (s[j] == '>' || s[j] == '|' || s[j] == '&') {
		return j + 1, false, true
	}
	return i + 1, false, true
}

func isNamedFDPrefix(s string) bool {
	return len(s) >= 3 && s[0] == '{' && s[len(s)-1] == '}' && isValidShellIdent(s[1:len(s)-1])
}

func parseRedirectToken(tok string) (isRedir, isStdin, needNext, malformed bool) {
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") || tok[0] == '\'' || tok[0] == '"' {
		return false, false, false, false
	}
	pos, ok := redirectOpStartPos(tok)
	if !ok {
		return false, false, false, false
	}
	opEnd, stdin, ok := matchRedirectOpAt(tok, pos)
	if !ok {
		return false, false, false, false
	}
	if opEnd < len(tok) {
		return true, stdin, false, tok[opEnd] == '<' || tok[opEnd] == '>'
	}
	return true, stdin, true, false
}

func redirectOpStartPos(tok string) (int, bool) {
	if tok[0] == '{' {
		c := strings.IndexByte(tok, '}')
		if c > 1 && isValidShellIdent(tok[1:c]) && c+1 < len(tok) && (tok[c+1] == '<' || tok[c+1] == '>') {
			return c + 1, true
		}
		return 0, false
	}
	pos := 0
	for pos < len(tok) && tok[pos] >= '0' && tok[pos] <= '9' {
		pos++
	}
	if pos > 0 && (pos >= len(tok) || (tok[pos] != '<' && tok[pos] != '>')) {
		return 0, false
	}
	return pos, true
}

func skipLeadingRedirectToken(toks []string) ([]string, bool, bool, bool) {
	if len(toks) == 0 {
		return toks, false, false, false
	}
	isRedir, isStdin, needNext, malformed := parseRedirectToken(toks[0])
	if !isRedir || malformed {
		return toks, false, isStdin, isRedir && malformed
	}
	if !needNext {
		return toks[1:], true, isStdin, false
	}
	if len(toks) < 2 || toks[1] == "" {
		return toks, false, isStdin, true
	}
	if r2, _, need2, mal2 := parseRedirectToken(toks[1]); mal2 || (r2 && (need2 || toks[1][0] == '<' || toks[1][0] == '>' || strings.HasPrefix(toks[1], "&>"))) {
		return toks, false, isStdin, true
	}
	return toks[2:], true, isStdin, false
}
