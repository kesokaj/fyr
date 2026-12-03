package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

func tokenizeGuardShellSegmentMode(seg string, allowCRLFCont bool) ([]string, bool) {
	if allowCRLFCont {
		toks, ok := readledger.TokenizeShellSegmentChecked(seg)
		if !ok {
			return readledger.TokenizeShellSegment(seg), false
		}
		return toks, true
	}
	return tokenizeShellSegmentPOSIXLF(seg)
}

func tokenizeShellSegmentPOSIXLF(seg string) ([]string, bool) {
	var toks []string
	var cur strings.Builder
	inTok, allOK := false, strings.IndexByte(seg, 0) < 0
	var q byte
	for i := 0; i < len(seg); i++ {
		if q != 0 {
			var stepOK bool
			i, q, stepOK = stepGuardTokLFQuoted(seg, i, q, &cur)
			allOK = allOK && stepOK
			continue
		}
		var flush, stepOK bool
		i, q, inTok, flush, stepOK = stepGuardTokLFUnquoted(seg, i, inTok, &cur)
		allOK = allOK && stepOK
		if flush {
			toks, inTok = append(toks, cur.String()), false
			cur.Reset()
		}
	}
	if q != 0 {
		allOK = false
	}
	if inTok {
		toks = append(toks, cur.String())
	}
	return toks, allOK
}

func stepGuardTokLFQuoted(seg string, i int, q byte, cur *strings.Builder) (int, byte, bool) {
	ch := seg[i]
	if q == '"' && ch == '$' {
		if next, handled, ok := stepGuardTokLFDQBrace(seg, i, cur); handled {
			return next, q, ok
		}
	}
	if q == '"' && ch == '\\' {
		return stepGuardTokLFDQBackslash(seg, i, cur)
	}
	if ch == q {
		return i, 0, true
	}
	cur.WriteByte(ch)
	return i, q, ch != 0
}

func stepGuardTokLFDQBrace(seg string, i int, cur *strings.Builder) (int, bool, bool) {
	j := readledger.SkipLineContinuationsLF(seg, i+1)
	if j >= len(seg) || seg[j] != '{' {
		return i, false, true
	}
	end, _, ok := readledger.ScanDoubleQuotedBraceParamLF(seg, j+1)
	cur.WriteString(seg[i:end])
	return end - 1, true, ok && strings.IndexByte(seg[i:end], 0) < 0
}

func stepGuardTokLFDQBackslash(seg string, i int, cur *strings.Builder) (int, byte, bool) {
	if next, ok := readledger.SkipLineContinuationLF(seg, i); ok {
		return next, '"', true
	}
	if i+1 >= len(seg) {
		return i, '"', false
	}
	nxt := seg[i+1]
	if nxt == 0 {
		return i + 1, '"', false
	}
	if nxt == '"' || nxt == '\\' || nxt == '$' || nxt == '`' {
		cur.WriteByte(nxt)
	} else {
		cur.WriteString(seg[i : i+2])
	}
	return i + 1, '"', true
}

func stepGuardTokLFUnquoted(seg string, i int, inTok bool, cur *strings.Builder) (int, byte, bool, bool, bool) {
	switch ch := seg[i]; {
	case ch == '$':
		return stepGuardTokLFDollar(seg, i, cur)
	case ch == '\'' || ch == '"':
		return i, ch, true, false, true
	case ch == '\\':
		return stepGuardTokLFBackslash(seg, i, inTok, cur)
	case ch == ' ' || ch == '\t' || ch == '\n' || (ch == '\r' && i+1 < len(seg) && seg[i+1] == '\n'):
		return i, 0, inTok, inTok, true
	default:
		cur.WriteByte(ch)
		return i, 0, true, false, ch != 0
	}
}

func stepGuardTokLFDollar(seg string, i int, cur *strings.Builder) (int, byte, bool, bool, bool) {
	if j := readledger.SkipLineContinuationsLF(seg, i+1); j < len(seg) {
		if seg[j] == '\'' {
			end, ok := appendDecodedAnsiCSpan(seg, j+1, cur)
			return end, 0, true, false, ok
		}
		if seg[j] == '{' {
			end, _, ok := readledger.ScanUnquotedBraceParamLF(seg, j+1)
			cur.WriteString(seg[i:end])
			return end - 1, 0, true, false, ok && strings.IndexByte(seg[i:end], 0) < 0
		}
	}
	cur.WriteByte('$')
	return i, 0, true, false, true
}

func appendDecodedAnsiCSpan(seg string, bodyStart int, cur *strings.Builder) (int, bool) {
	end, closed := len(seg), false
	for k := bodyStart; k < len(seg); k++ {
		next, nextQ, _ := advanceAnsiCQuote(seg, k)
		if nextQ == 0 {
			end, closed = next+1, true
			break
		}
		k = next
	}
	lit := "$'" + seg[bodyStart:end]
	toks, ok := readledger.TokenizeShellSegmentChecked(lit)
	if !ok {
		toks = readledger.TokenizeShellSegment(lit)
	}
	if len(toks) > 0 {
		cur.WriteString(toks[0])
	}
	return end - 1, closed && ok
}

func stepGuardTokLFBackslash(seg string, i int, inTok bool, cur *strings.Builder) (int, byte, bool, bool, bool) {
	if next, ok := readledger.SkipLineContinuationLF(seg, i); ok {
		return next, 0, inTok, false, true
	}
	if i+1 < len(seg) {
		if seg[i+1] == 0 {
			return i + 1, 0, true, false, false
		}
		cur.WriteByte(seg[i+1])
		return i + 1, 0, true, false, true
	}
	cur.WriteByte('\\')
	return i, 0, true, false, false
}
