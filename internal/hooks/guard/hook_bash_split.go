package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

// ShellSegment holds a top-level shell segment and the separator preceding it.
type ShellSegment struct {
	Text    string
	PrevSep string
}

// SplitShellSegments splits a shell command into top-level pipeline/list segments.
func SplitShellSegments(cmd string) []string {
	segs := SplitShellSegmentsWithSep(cmd)
	if len(segs) == 0 {
		return nil
	}
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = s.Text
	}
	return out
}

// SplitShellSegmentsWithSep splits a shell command into top-level segments,
// recording the separator (&&, ;, \n, ||, |, |&, &) preceding each segment.
func SplitShellSegmentsWithSep(cmd string) []ShellSegment {
	segs, _ := SplitShellSegmentsDetailed(cmd)
	return segs
}

// SplitShellSegmentsDetailed splits a shell command into top-level segments and
// reports whether any malformed or unterminated heredoc construct was encountered.
func SplitShellSegmentsDetailed(cmd string) ([]ShellSegment, bool) {
	return splitShellSegmentsDetailedOpts(cmd, true)
}

// SplitShellSegmentsPOSIXLF splits a shell command treating unquoted \\\r\n as
// escaped \r followed by a command-separating newline (Linux GNU Bash 5.x).
func SplitShellSegmentsPOSIXLF(cmd string) ([]ShellSegment, bool) {
	return splitShellSegmentsDetailedOpts(cmd, false)
}

func skipGuardLineCont(s string, i int, allowCRLF bool) (int, bool) {
	if allowCRLF {
		return readledger.SkipLineContinuation(s, i)
	}
	return readledger.SkipLineContinuationLF(s, i)
}

func skipGuardLineConts(s string, i int, allowCRLF bool) int {
	if allowCRLF {
		return readledger.SkipLineContinuations(s, i)
	}
	return readledger.SkipLineContinuationsLF(s, i)
}

func parseGuardHeredocDelim(cmd string, pos int, allowCRLF bool) (readledger.HeredocDelim, int, bool) {
	if allowCRLF {
		return readledger.ParseHeredocDelimDetailed(cmd, pos)
	}
	return readledger.ParseHeredocDelimDetailedLF(cmd, pos)
}

func advanceGuardShellQuote(cmd string, i int, q byte, allowCRLF bool) (int, byte) {
	if allowCRLF {
		return readledger.AdvanceShellQuote(cmd, i, q)
	}
	return readledger.AdvanceShellQuoteLF(cmd, i, q)
}

func scanGuardReadledgerDQBrace(cmd string, pos int, allowCRLF bool) (int, bool, bool) {
	if allowCRLF {
		return readledger.ScanDoubleQuotedBraceParam(cmd, pos)
	}
	return readledger.ScanDoubleQuotedBraceParamLF(cmd, pos)
}

func scanGuardReadledgerUnquotedBrace(cmd string, pos int, allowCRLF bool) (int, bool, bool) {
	if allowCRLF {
		return readledger.ScanUnquotedBraceParam(cmd, pos)
	}
	return readledger.ScanUnquotedBraceParamLF(cmd, pos)
}

func splitShellSegmentsDetailedOpts(cmd string, allowCRLFCont bool) ([]ShellSegment, bool) {
	var out []ShellSegment
	var heredocs []readledger.HeredocDelim
	var cur strings.Builder
	var q, prevLogical byte
	pendingSep, unparsed := "", false
	for i := 0; i < len(cmd); i++ {
		if q != 0 {
			var qUnparsed bool
			i, q, qUnparsed = stepQuotedAtom(cmd, i, q, &cur, allowCRLFCont)
			unparsed = unparsed || qUnparsed
			if q == 0 {
				prevLogical = 1
			}
			continue
		}
		var sep string
		i, q, heredocs, prevLogical, sep = stepShellSplitCharSep(cmd, i, prevLogical, heredocs, &cur, &unparsed, allowCRLFCont)
		if sep != "" {
			out, pendingSep = flushGuardShellSegment(out, &cur, pendingSep, sep)
		}
	}
	if len(heredocs) > 0 || q != 0 {
		unparsed = true
	}
	if s := trimGuardSegmentSpace(cur.String()); s != "" {
		out = append(out, ShellSegment{Text: s, PrevSep: pendingSep})
	}
	return out, unparsed
}

func flushGuardShellSegment(out []ShellSegment, cur *strings.Builder, pendingSep, sep string) ([]ShellSegment, string) {
	if s := trimGuardSegmentSpace(cur.String()); s != "" {
		out = append(out, ShellSegment{Text: s, PrevSep: pendingSep})
		pendingSep = sep
	} else if len(out) > 0 && (pendingSep == "" || pendingSep == "\n" || sep != "\n") {
		pendingSep = sep
	}
	cur.Reset()
	return out, pendingSep
}

func trimGuardSegmentSpace(s string) string {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
	for len(s) > 0 && strings.ContainsRune(" \t\n\r\v\f", rune(s[len(s)-1])) {
		bs := 0
		for j := len(s) - 2; j >= 0 && s[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

func stepShellSplitCharSep(cmd string, i int, prevLogical byte, heredocs []readledger.HeredocDelim, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, byte, []readledger.HeredocDelim, byte, string) {
	ch := cmd[i]
	if next, nextPrev, handled := stepGuardSplitBackslash(cmd, i, prevLogical, cur, allowCRLFCont); handled {
		return next, 0, heredocs, nextPrev, ""
	}
	if next, handled := stepOpaqueOrComment(cmd, i, prevLogical, cur, unparsed, allowCRLFCont); handled {
		return next, 0, heredocs, 1, ""
	}
	if next, q, handled := stepGuardSplitQuoteStart(cmd, i, cur, allowCRLFCont); handled {
		return next, q, heredocs, 1, ""
	}
	if next, hd, nextPrev, ok := consumeHeredocOp(cmd, i, heredocs, cur, unparsed, allowCRLFCont); ok {
		return next, 0, hd, nextPrev, ""
	}
	if next, sep := matchShellSeparatorStr(cmd, i, prevLogical, allowCRLFCont); sep != "" {
		next, heredocs, nextPrev := applyGuardSplitSep(cmd, ch, next, sep, heredocs, unparsed)
		return next - 1, 0, heredocs, nextPrev, sep
	}
	cur.WriteByte(ch)
	return i, 0, heredocs, ch, ""
}

func stepGuardSplitBackslash(cmd string, i int, prevLogical byte, cur *strings.Builder, allowCRLFCont bool) (int, byte, bool) {
	if cmd[i] != '\\' {
		return i, prevLogical, false
	}
	if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
		return next, prevLogical, true
	}
	if i+1 < len(cmd) {
		cur.WriteString(cmd[i : i+2])
		return i + 1, 1, true
	}
	return i, prevLogical, false
}

func stepGuardSplitQuoteStart(cmd string, i int, cur *strings.Builder, allowCRLFCont bool) (int, byte, bool) {
	ch := cmd[i]
	if ch == '$' {
		if j := skipGuardLineConts(cmd, i+1, allowCRLFCont); j < len(cmd) && cmd[j] == '\'' {
			cur.WriteString("$'")
			return j, '$', true
		}
	}
	if ch == '\'' || ch == '"' {
		cur.WriteByte(ch)
		return i, ch, true
	}
	return i, 0, false
}

func applyGuardSplitSep(cmd string, ch byte, next int, sep string, heredocs []readledger.HeredocDelim, unparsed *bool) (int, []readledger.HeredocDelim, byte) {
	nextPrev := sep[len(sep)-1]
	if ch == '\n' && len(heredocs) > 0 {
		var ok bool
		if next, ok = readledger.SkipHeredocBodiesChecked(cmd, next, heredocs); !ok {
			*unparsed = true
		}
		return next, nil, '\n'
	}
	return next, heredocs, nextPrev
}

func stepOpaqueOrComment(cmd string, i int, prevLogical byte, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, bool) {
	next, handled := writeOpaqueAtomOrComment(cmd, i, prevLogical, cur, unparsed, allowCRLFCont)
	if !handled {
		return i, false
	}
	if next == i {
		return readledger.SkipLineComment(cmd, i), true
	}
	return next - 1, true
}

func consumeHeredocOp(cmd string, i int, heredocs []readledger.HeredocDelim, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, []readledger.HeredocDelim, byte, bool) {
	if cmd[i] != '<' {
		return i, heredocs, 0, false
	}
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '<' {
		return i, heredocs, 0, false
	}
	if k := skipGuardLineConts(cmd, j+1, allowCRLFCont); k < len(cmd) && cmd[k] == '<' {
		cur.WriteString("<<<")
		return k, heredocs, '<', true
	}
	hd, next, ok := parseGuardHeredocDelim(cmd, j+1, allowCRLFCont)
	if !ok {
		*unparsed = true
		cur.WriteString("<<")
		return j, heredocs, '<', true
	}
	cur.WriteString(cmd[i:next])
	return next - 1, append(heredocs, hd), 1, true
}

func stepQuotedAtom(cmd string, i int, q byte, cur *strings.Builder, allowCRLFCont bool) (int, byte, bool) {
	if q == '$' {
		next, nextQ, u := advanceAnsiCQuote(cmd, i)
		cur.WriteString(cmd[i : next+1])
		return next, nextQ, u
	}
	if q == '"' {
		if next, u, ok := stepDoubleQuotedExpansion(cmd, i, cur, allowCRLFCont); ok {
			return next, q, u
		}
	}
	if next, ok := stepQuotedBackslash(cmd, i, q, cur, allowCRLFCont); ok {
		return next, q, false
	}
	cur.WriteByte(cmd[i])
	if cmd[i] == q {
		return i, 0, false
	}
	return i, q, false
}

func stepDoubleQuotedExpansion(cmd string, i int, cur *strings.Builder, allowCRLFCont bool) (int, bool, bool) {
	if cmd[i] == '$' {
		if j := skipGuardLineConts(cmd, i+1, allowCRLFCont); j < len(cmd) {
			if cmd[j] == '(' {
				end, u := scanDollarParenAtomMode(cmd, j+1, 0, allowCRLFCont)
				cur.WriteString("$(")
				cur.WriteString(cmd[j+1 : end])
				return end - 1, u, true
			}
			if cmd[j] == '{' {
				end, _, u := scanGuardDoubleQuotedBraceParamMode(cmd, j+1, 0, allowCRLFCont, nil)
				cur.WriteString("${")
				cur.WriteString(cmd[j+1 : end])
				return end - 1, u, true
			}
		}
	}
	if cmd[i] == '`' {
		end, u := scanBacktickAtomCheckedMode(cmd, i+1, allowCRLFCont)
		cur.WriteString(cmd[i:end])
		return end - 1, u, true
	}
	return i, false, false
}

func stepQuotedBackslash(cmd string, i int, q byte, cur *strings.Builder, allowCRLFCont bool) (int, bool) {
	if q != '"' || cmd[i] != '\\' {
		return i, false
	}
	if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
		return next, true
	}
	if i+1 < len(cmd) {
		cur.WriteString(cmd[i : i+2])
		return i + 1, true
	}
	return i, false
}

func writeOpaqueAtomOrComment(cmd string, i int, prevLogical byte, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, bool) {
	ch := cmd[i]
	if ch == '#' && isShellCommentBoundary(prevLogical) {
		return i, true
	}
	if ch == '`' {
		end, u := scanBacktickAtomCheckedMode(cmd, i+1, allowCRLFCont)
		*unparsed = *unparsed || u
		cur.WriteString(cmd[i:end])
		return end, true
	}
	if end, ok := writeOpaqueBraceOrArith(cmd, i, ch, cur, unparsed, allowCRLFCont); ok {
		return end, true
	}
	return writeOpaqueParenAtom(cmd, i, ch, cur, unparsed, allowCRLFCont)
}

func writeOpaqueBraceOrArith(cmd string, i int, ch byte, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, bool) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) {
		return i, false
	}
	if ch == '$' && cmd[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParamMode(cmd, j+1, 0, allowCRLFCont, nil)
		*unparsed = *unparsed || u
		cur.WriteString("${")
		cur.WriteString(cmd[j+1 : end])
		return end, true
	}
	if ch == '(' && cmd[j] == '(' {
		if end, _, isArith, u := scanArithParenAtomMode(cmd, j+1, 0, allowCRLFCont); isArith {
			*unparsed = *unparsed || u
			cur.WriteString("((")
			cur.WriteString(cmd[j+1 : end])
			return end, true
		}
	}
	return i, false
}

func writeOpaqueParenAtom(cmd string, i int, ch byte, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, bool) {
	if ch == '=' {
		return writeOpaqueCompoundArrayAtom(cmd, i, cur, unparsed, allowCRLFCont)
	}
	if !strings.ContainsRune("$<>@*+?", rune(ch)) {
		return i, false
	}
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '(' {
		return i, false
	}
	var end int
	var u bool
	if ch == '$' {
		end, u = scanDollarParenAtomMode(cmd, j+1, 0, allowCRLFCont)
	} else {
		end, u = scanBalancedParenAtomMode(cmd, j+1, 0, allowCRLFCont)
	}
	*unparsed = *unparsed || u
	cur.WriteByte(ch)
	cur.WriteByte('(')
	cur.WriteString(cmd[j+1 : end])
	return end, true
}

func writeOpaqueCompoundArrayAtom(cmd string, i int, cur *strings.Builder, unparsed *bool, allowCRLFCont bool) (int, bool) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '(' || !curEndsWithCompoundArrayIdent(cur.String()) {
		return i, false
	}
	closeIdx, closed, _, u := scanRawCompoundArrayEndMode(cmd, j+1, allowCRLFCont)
	end := closeIdx
	if closed {
		end = closeIdx + 1
	} else {
		*unparsed = true
	}
	*unparsed = *unparsed || u
	cur.WriteByte('=')
	cur.WriteByte('(')
	cur.WriteString(cmd[j+1 : end])
	return end, true
}

func curEndsWithCompoundArrayIdent(s string) bool {
	s = strings.TrimSuffix(s, "+")
	if s == "" {
		return false
	}
	start := len(s)
	for start > 0 && isIdentPartByte(s[start-1]) {
		start--
	}
	if start == len(s) || !isValidShellIdent(s[start:]) {
		return false
	}
	return start == 0 || strings.ContainsRune(" \t\n\r({;|&", rune(s[start-1]))
}

func matchShellSeparatorStr(cmd string, i int, prevLogical byte, allowCRLFCont bool) (int, string) {
	switch cmd[i] {
	case '\n', ';':
		return i + 1, cmd[i : i+1]
	case '|':
		return matchPipeSeparatorStr(cmd, i, prevLogical, allowCRLFCont)
	case '&':
		return matchAmpSeparatorStr(cmd, i, prevLogical, allowCRLFCont)
	default:
		return i, ""
	}
}

func matchPipeSeparatorStr(cmd string, i int, prevLogical byte, allowCRLFCont bool) (int, string) {
	if prevLogical == '>' {
		return i, ""
	}
	if j := skipGuardLineConts(cmd, i+1, allowCRLFCont); j < len(cmd) {
		if cmd[j] == '&' {
			return j + 1, "|&"
		}
		if cmd[j] == '|' {
			return j + 1, "||"
		}
	}
	return i + 1, "|"
}

func matchAmpSeparatorStr(cmd string, i int, prevLogical byte, allowCRLFCont bool) (int, string) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if (j < len(cmd) && cmd[j] == '>') || prevLogical == '>' || prevLogical == '<' {
		return i, ""
	}
	if j < len(cmd) && cmd[j] == '&' {
		return j + 1, "&&"
	}
	return i + 1, "&"
}

func scanBacktickAtomCheckedMode(cmd string, pos int, allowCRLFCont bool) (int, bool) {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' {
			if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
				i = next
				continue
			}
			if i+1 < len(cmd) {
				i++
				continue
			}
		}
		if cmd[i] == '`' {
			return i + 1, false
		}
	}
	return len(cmd), true
}

// TokenizeShellSegment splits a shell segment into shell words.
func TokenizeShellSegment(seg string) []string {
	return readledger.TokenizeShellSegment(seg)
}
