package guard

import "strings"

func tokenizeSegmentForGuardMode(seg string, allowCRLFCont bool) ([]string, bool, bool) {
	toks, _, hasStdin, unparsed, _, _ := tokenizeSegmentForGuardDetailedMode(seg, allowCRLFCont)
	return toks, hasStdin, unparsed
}

func tokenizeSegmentForGuardWithExpMode(seg string, allowCRLFCont bool) ([]string, []tokenExpandInfo, bool, bool, bool) {
	toks, tokExp, hasStdin, unparsed, usedFallback, _ := tokenizeSegmentForGuardDetailedMode(seg, allowCRLFCont)
	return toks, tokExp, hasStdin, unparsed, usedFallback
}

func tokenizeSegmentForGuardDetailedMode(seg string, allowCRLFCont bool) ([]string, []tokenExpandInfo, bool, bool, bool, braceOverflowInfo) {
	cleaned, hasStdin, _, redirUnparsed := stripRawSegmentRedirectsMode(seg, allowCRLFCont)
	src, usedFallback := cleaned, false
	if redirUnparsed && strings.TrimSpace(cleaned) == "" {
		src, usedFallback = seg, true
	}
	src, braceOv := expandRawSegmentBracesMode(src, allowCRLFCont)
	toks, tokOK := tokenizeGuardShellSegmentMode(src, allowCRLFCont)
	tokExp := scanTokenExpandOffsetsMode(src, allowCRLFCont)
	unparsed := redirUnparsed || braceOv.any || !tokOK || len(tokExp) != len(toks)
	return toks, tokExp, hasStdin, unparsed, usedFallback, braceOv
}

// HasUnquotedFileRedirect reports whether seg contains any unquoted shell
// redirection operator (>, >>, >|, &>, <>, <, etc.) or an unparsed construct.
func HasUnquotedFileRedirect(seg string) bool {
	_, _, sawRedir, unparsed := stripRawSegmentRedirectsMode(seg, true)
	if sawRedir || unparsed {
		return true
	}
	if strings.Contains(seg, "\\\r\n") {
		_, _, lfRedir, lfUnparsed := stripRawSegmentRedirectsMode(seg, false)
		return lfRedir || lfUnparsed
	}
	return false
}

type rawRedirScanner struct {
	buf           []byte
	allowCRLFCont bool
	hasStdin      bool
	sawRedirect   bool
	unparsed      bool
	q             byte
	wordStart     int
	allDigits     bool
	pureUnquoted  bool
}

func stripRawSegmentRedirectsMode(seg string, allowCRLFCont bool) (string, bool, bool, bool) {
	sc := rawRedirScanner{
		buf:           make([]byte, 0, len(seg)),
		allowCRLFCont: allowCRLFCont,
		allDigits:     true,
		pureUnquoted:  true,
	}
	for i := 0; i < len(seg); i++ {
		if sc.q != 0 {
			sc.stepQuoted(seg, &i)
			continue
		}
		next, stop, ok := sc.stepUnquoted(seg, i)
		if !ok {
			return "", sc.hasStdin, sc.sawRedirect, true
		}
		if stop {
			return string(sc.buf), sc.hasStdin, sc.sawRedirect, sc.unparsed
		}
		i = next
	}
	return string(sc.buf), sc.hasStdin, sc.sawRedirect, sc.unparsed || sc.q != 0
}

func (sc *rawRedirScanner) stepQuoted(seg string, i *int) {
	next, nextQ, u := advanceShellQuoteWithSubMode(seg, *i, sc.q, 0, sc.allowCRLFCont)
	sc.buf = append(sc.buf, seg[*i:next+1]...)
	sc.unparsed = sc.unparsed || u
	*i, sc.q = next, nextQ
}

func (sc *rawRedirScanner) resetWord() {
	sc.wordStart, sc.allDigits, sc.pureUnquoted = len(sc.buf), true, true
}

func (sc *rawRedirScanner) stepUnquoted(seg string, i int) (int, bool, bool) {
	switch ch := seg[i]; ch {
	case '(':
		if j := skipGuardLineConts(seg, i+1, sc.allowCRLFCont); j < len(seg) && seg[j] == '(' {
			if end, _, isArith, u := scanArithParenAtomMode(seg, j+1, 0, sc.allowCRLFCont); isArith {
				sc.buf = append(append(sc.buf, '(', '('), seg[j+1:end]...)
				sc.unparsed = sc.unparsed || u
				sc.resetWord()
				return end - 1, false, true
			}
		}
		sc.buf = append(sc.buf, ch)
		sc.resetWord()
	case ' ', '\t', '\n', ')', ';', '|':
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
		return sc.stepHashComment(seg, i)
	case '\'', '"':
		sc.q, sc.allDigits, sc.pureUnquoted = ch, false, false
		sc.buf = append(sc.buf, ch)
	case '`':
		end, u := scanBacktickAtomCheckedMode(seg, i+1, sc.allowCRLFCont)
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

func (sc *rawRedirScanner) stepHashComment(seg string, i int) (int, bool, bool) {
	if len(sc.buf) != sc.wordStart {
		sc.allDigits = false
		sc.buf = append(sc.buf, '#')
		return i, false, true
	}
	nl := strings.IndexByte(seg[i:], '\n')
	if nl < 0 {
		return i, true, true
	}
	sc.buf = append(sc.buf, '\n')
	sc.resetWord()
	return i + nl, false, true
}

func (sc *rawRedirScanner) stepBackslash(seg string, i int) int {
	if next, ok := skipGuardLineCont(seg, i, sc.allowCRLFCont); ok {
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
	opEnd, isStdin, isOp := matchRedirectOpAtMode(seg, i, sc.allowCRLFCont)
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
	sc.sawRedirect = true
	sc.trimPendingFDPrefix(seg[i])
	next, ok := consumeRawRedirectTargetMode(seg, opEnd, sc.allowCRLFCont)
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
	j := skipGuardLineConts(seg, i+1, sc.allowCRLFCont)
	if j >= len(seg) {
		return i, false, true
	}
	if ch == '$' && seg[j] == '\'' {
		sc.buf = append(sc.buf, '$', '\'')
		sc.q, sc.allDigits, sc.pureUnquoted = '$', false, false
		return j, true, true
	}
	if ch == '$' && seg[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParamMode(seg, j+1, 0, sc.allowCRLFCont, nil)
		sc.buf = append(append(sc.buf, '$', '{'), seg[j+1:end]...)
		sc.allDigits, sc.pureUnquoted = false, false
		return end - 1, true, !u
	}
	if seg[j] == '(' {
		var end int
		var u bool
		if ch == '$' {
			end, u = scanDollarParenAtomMode(seg, j+1, 0, sc.allowCRLFCont)
		} else {
			end, u = scanBalancedParenAtomMode(seg, j+1, 0, sc.allowCRLFCont)
		}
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

func consumeRawRedirectTargetMode(seg string, opEnd int, allowCRLFCont bool) (int, bool) {
	i := skipGuardLineConts(seg, opEnd, allowCRLFCont)
	if i < len(seg) && (seg[i] == '<' || seg[i] == '>') {
		return i, false
	}
	for i < len(seg) {
		if next, ok := skipGuardLineCont(seg, i, allowCRLFCont); ok {
			i = next + 1
		} else if seg[i] == ' ' || seg[i] == '\t' {
			i++
		} else {
			break
		}
	}
	if _, _, isOp := matchRedirectOpAtMode(seg, i, allowCRLFCont); i >= len(seg) || isOp {
		return i, false
	}
	return scanRawTargetWordMode(seg, i, allowCRLFCont)
}

func scanRawTargetWordMode(seg string, i int, allowCRLFCont bool) (int, bool) {
	q, saw := byte(0), false
	for ; i < len(seg); i++ {
		if q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(seg, i, q, 0, allowCRLFCont)
			if u {
				return next, false
			}
			i, q = next, nextQ
			continue
		}
		next, nextQ, wordSaw, done, ok := stepRawTargetWordByte(seg, i, allowCRLFCont)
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

func stepRawTargetWordByte(seg string, i int, allowCRLFCont bool) (int, byte, bool, bool, bool) {
	switch ch := seg[i]; ch {
	case ' ', '\t', '\n', '(', ')', ';', '|', '&':
		return i, 0, false, true, true
	case '\r':
		if i+1 < len(seg) && seg[i+1] == '\n' {
			return i, 0, false, true, true
		}
		return i, 0, true, false, true
	case '\\':
		if next, ok := skipGuardLineCont(seg, i, allowCRLFCont); ok {
			return next, 0, false, false, true
		}
		return min(i+1, len(seg)-1), 0, true, false, true
	case '\'', '"':
		return i, ch, true, false, true
	case '`':
		end, u := scanBacktickAtomCheckedMode(seg, i+1, allowCRLFCont)
		return end - 1, 0, true, false, !u
	case '$', '<', '>':
		return stepRawTargetSigil(seg, i, ch, allowCRLFCont)
	default:
		return i, 0, true, false, true
	}
}

func stepRawTargetSigil(seg string, i int, ch byte, allowCRLFCont bool) (int, byte, bool, bool, bool) {
	j := skipGuardLineConts(seg, i+1, allowCRLFCont)
	if ch == '$' && j < len(seg) && seg[j] == '\'' {
		return j, '$', true, false, true
	}
	if ch == '$' && j < len(seg) && seg[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParamMode(seg, j+1, 0, allowCRLFCont, nil)
		return end - 1, 0, true, false, !u
	}
	if j < len(seg) && seg[j] == '(' {
		var end int
		var u bool
		if ch == '$' {
			end, u = scanDollarParenAtomMode(seg, j+1, 0, allowCRLFCont)
		} else {
			end, u = scanBalancedParenAtomMode(seg, j+1, 0, allowCRLFCont)
		}
		return end - 1, 0, true, false, !u
	}
	if ch == '$' {
		return i, 0, true, false, true
	}
	return i, 0, false, true, true
}

func matchRedirectOpAtMode(s string, i int, allowCRLFCont bool) (int, bool, bool) {
	if i < 0 || i >= len(s) {
		return 0, false, false
	}
	j := skipGuardLineConts(s, i+1, allowCRLFCont)
	if s[i] == '&' {
		return matchAmpRedirectOpAt(s, j, allowCRLFCont)
	}
	if s[i] != '>' && s[i] != '<' {
		return 0, false, false
	}
	if j < len(s) && s[j] == '(' {
		return 0, false, false
	}
	if s[i] == '<' {
		return matchStdinRedirectOpAt(s, i, j, allowCRLFCont)
	}
	return matchStdoutRedirectOpAt(s, i, j)
}

func matchAmpRedirectOpAt(s string, j int, allowCRLFCont bool) (int, bool, bool) {
	if j >= len(s) || s[j] != '>' {
		return 0, false, false
	}
	if k := skipGuardLineConts(s, j+1, allowCRLFCont); k < len(s) && s[k] == '>' {
		return k + 1, false, true
	}
	return j + 1, false, true
}

func matchStdinRedirectOpAt(s string, i, j int, allowCRLFCont bool) (int, bool, bool) {
	if j >= len(s) {
		return i + 1, true, true
	}
	if s[j] == '<' {
		if k := skipGuardLineConts(s, j+1, allowCRLFCont); k < len(s) && (s[k] == '<' || s[k] == '-') {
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

func appendHerestringOperands(dst []string, rawSeg string, allowCRLFCont bool) []string {
	if !strings.Contains(rawSeg, "<<<") {
		return dst
	}
	var q byte
	for i := 0; i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(rawSeg, i, q, 0, allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		if rawSeg[i] == '<' && strings.HasPrefix(rawSeg[i:], "<<<") {
			wStart := skipRawCompoundPrefixSpace(rawSeg, i+3, allowCRLFCont)
			if wEnd, ok := scanRawTargetWordMode(rawSeg, wStart, allowCRLFCont); ok && wEnd > wStart {
				if toks, _ := tokenizeGuardShellSegmentMode(rawSeg[wStart:wEnd], allowCRLFCont); len(toks) > 0 {
					dst = append(dst, toks...)
				}
				i = wEnd - 1
				continue
			}
		}
		i, q = stepRawBraceWordByte(rawSeg, i, allowCRLFCont)
	}
	return dst
}
