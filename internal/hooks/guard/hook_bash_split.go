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

func splitShellSegmentsDetailedOpts(cmd string, allowCRLFCont bool) ([]ShellSegment, bool) {
	var out []ShellSegment
	var heredocs []readledger.HeredocDelim
	var cur strings.Builder
	var q, prevLogical byte
	pendingSep, unparsed := "", false
	for i := 0; i < len(cmd); i++ {
		if q != 0 {
			var qUnparsed bool
			i, q, qUnparsed = stepQuotedAtom(cmd, i, q, &cur)
			unparsed = unparsed || qUnparsed
			if q == 0 {
				prevLogical = 1
			}
			continue
		}
		var sep string
		i, q, heredocs, prevLogical, sep = stepShellSplitCharSep(cmd, i, prevLogical, heredocs, &cur, &unparsed, allowCRLFCont, matchShellSeparatorStr)
		if sep != "" {
			out, pendingSep = flushGuardShellSegment(out, &cur, pendingSep, sep)
		}
	}
	if len(heredocs) > 0 || q != 0 {
		unparsed = true
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, ShellSegment{Text: s, PrevSep: pendingSep})
	}
	return out, unparsed
}

func flushGuardShellSegment(out []ShellSegment, cur *strings.Builder, pendingSep, sep string) ([]ShellSegment, string) {
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, ShellSegment{Text: s, PrevSep: pendingSep})
		pendingSep = sep
	} else if len(out) > 0 && (pendingSep == "" || pendingSep == "\n" || sep != "\n") {
		pendingSep = sep
	}
	cur.Reset()
	return out, pendingSep
}

func stepShellSplitCharSep(cmd string, i int, prevLogical byte, heredocs []readledger.HeredocDelim, cur *strings.Builder, unparsed *bool, allowCRLFCont bool, matchSep func(string, int, byte) (int, string)) (int, byte, []readledger.HeredocDelim, byte, string) {
	ch := cmd[i]
	if next, nextPrev, handled := stepGuardSplitBackslash(cmd, i, prevLogical, cur, allowCRLFCont); handled {
		return next, 0, heredocs, nextPrev, ""
	}
	if next, handled := stepOpaqueOrComment(cmd, i, prevLogical, cur, unparsed); handled {
		return next, 0, heredocs, 1, ""
	}
	if next, q, handled := stepGuardSplitQuoteStart(cmd, i, cur); handled {
		return next, q, heredocs, 1, ""
	}
	if next, hd, nextPrev, ok := consumeHeredocOp(cmd, i, heredocs, cur, unparsed); ok {
		return next, 0, hd, nextPrev, ""
	}
	if next, sep := matchSep(cmd, i, prevLogical); sep != "" {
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
	if allowCRLFCont {
		if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
			return next, prevLogical, true
		}
	} else if i+1 < len(cmd) && cmd[i+1] == '\n' {
		return i + 1, prevLogical, true
	}
	if i+1 < len(cmd) {
		cur.WriteString(cmd[i : i+2])
		return i + 1, 1, true
	}
	return i, prevLogical, false
}

func stepGuardSplitQuoteStart(cmd string, i int, cur *strings.Builder) (int, byte, bool) {
	ch := cmd[i]
	if ch == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && cmd[j] == '\'' {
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

func stepOpaqueOrComment(cmd string, i int, prevLogical byte, cur *strings.Builder, unparsed *bool) (int, bool) {
	next, handled := writeOpaqueAtomOrComment(cmd, i, prevLogical, cur, unparsed)
	if !handled {
		return i, false
	}
	if next == i {
		return readledger.SkipLineComment(cmd, i), true
	}
	return next - 1, true
}

func consumeHeredocOp(cmd string, i int, heredocs []readledger.HeredocDelim, cur *strings.Builder, unparsed *bool) (int, []readledger.HeredocDelim, byte, bool) {
	if cmd[i] != '<' {
		return i, heredocs, 0, false
	}
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) || cmd[j] != '<' {
		return i, heredocs, 0, false
	}
	if k := readledger.SkipLineContinuations(cmd, j+1); k < len(cmd) && cmd[k] == '<' {
		cur.WriteString("<<<")
		return k, heredocs, '<', true
	}
	hd, next, ok := readledger.ParseHeredocDelimDetailed(cmd, j+1)
	if !ok {
		*unparsed = true
		cur.WriteString("<<")
		return j, heredocs, '<', true
	}
	cur.WriteString(cmd[i:next])
	return next - 1, append(heredocs, hd), 1, true
}

func stepQuotedAtom(cmd string, i int, q byte, cur *strings.Builder) (int, byte, bool) {
	if q == '$' {
		next, nextQ, u := advanceAnsiCQuote(cmd, i)
		cur.WriteString(cmd[i : next+1])
		return next, nextQ, u
	}
	if q == '"' {
		if next, u, ok := stepDoubleQuotedExpansion(cmd, i, cur); ok {
			return next, q, u
		}
	}
	if next, ok := stepQuotedBackslash(cmd, i, q, cur); ok {
		return next, q, false
	}
	cur.WriteByte(cmd[i])
	if cmd[i] == q {
		return i, 0, false
	}
	return i, q, false
}

func stepDoubleQuotedExpansion(cmd string, i int, cur *strings.Builder) (int, bool, bool) {
	if cmd[i] == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) {
			if cmd[j] == '(' {
				end, u := scanDollarParenAtom(cmd, j+1)
				cur.WriteString("$(")
				cur.WriteString(cmd[j+1 : end])
				return end - 1, u, true
			}
			if cmd[j] == '{' {
				end, _, u := scanGuardDoubleQuotedBraceParam(cmd, j+1, 0, nil)
				cur.WriteString("${")
				cur.WriteString(cmd[j+1 : end])
				return end - 1, u, true
			}
		}
	}
	if cmd[i] == '`' {
		end, u := scanBacktickAtomChecked(cmd, i+1)
		cur.WriteString(cmd[i:end])
		return end - 1, u, true
	}
	return i, false, false
}

func stepQuotedBackslash(cmd string, i int, q byte, cur *strings.Builder) (int, bool) {
	if q != '"' || cmd[i] != '\\' {
		return i, false
	}
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next, true
	}
	if i+1 < len(cmd) {
		cur.WriteString(cmd[i : i+2])
		return i + 1, true
	}
	return i, false
}

func writeOpaqueAtomOrComment(cmd string, i int, prevLogical byte, cur *strings.Builder, unparsed *bool) (int, bool) {
	ch := cmd[i]
	if ch == '#' && isShellCommentBoundary(prevLogical) {
		return i, true
	}
	if ch == '`' {
		end, u := scanBacktickAtomChecked(cmd, i+1)
		*unparsed = *unparsed || u
		cur.WriteString(cmd[i:end])
		return end, true
	}
	if end, ok := writeOpaqueBraceOrArith(cmd, i, ch, cur, unparsed); ok {
		return end, true
	}
	return writeOpaqueParenAtom(cmd, i, ch, cur, unparsed)
}

func writeOpaqueBraceOrArith(cmd string, i int, ch byte, cur *strings.Builder, unparsed *bool) (int, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) {
		return i, false
	}
	if ch == '$' && cmd[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParam(cmd, j+1, 0, nil)
		*unparsed = *unparsed || u
		cur.WriteString("${")
		cur.WriteString(cmd[j+1 : end])
		return end, true
	}
	if ch == '(' && cmd[j] == '(' {
		if end, _, isArith, u := scanArithParenAtom(cmd, j+1); isArith {
			*unparsed = *unparsed || u
			cur.WriteString("((")
			cur.WriteString(cmd[j+1 : end])
			return end, true
		}
	}
	return i, false
}

func writeOpaqueParenAtom(cmd string, i int, ch byte, cur *strings.Builder, unparsed *bool) (int, bool) {
	if !strings.ContainsRune("$<>@*+?", rune(ch)) {
		return i, false
	}
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j >= len(cmd) || cmd[j] != '(' {
		return i, false
	}
	var end int
	var u bool
	if ch == '$' {
		end, u = scanDollarParenAtom(cmd, j+1)
	} else {
		end, u = scanBalancedParenAtom(cmd, j+1)
	}
	*unparsed = *unparsed || u
	cur.WriteByte(ch)
	cur.WriteByte('(')
	cur.WriteString(cmd[j+1 : end])
	return end, true
}

func matchShellSeparatorStr(cmd string, i int, prevLogical byte) (int, string) {
	switch cmd[i] {
	case '\n', ';':
		return i + 1, cmd[i : i+1]
	case '|':
		return matchPipeSeparatorStr(cmd, i, prevLogical)
	case '&':
		return matchAmpSeparatorStr(cmd, i, prevLogical)
	default:
		return i, ""
	}
}

func matchPipeSeparatorStr(cmd string, i int, prevLogical byte) (int, string) {
	if prevLogical == '>' {
		return i, ""
	}
	if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) {
		if cmd[j] == '&' {
			return j + 1, "|&"
		}
		if cmd[j] == '|' {
			return j + 1, "||"
		}
	}
	return i + 1, "|"
}

func matchAmpSeparatorStr(cmd string, i int, prevLogical byte) (int, string) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if (j < len(cmd) && cmd[j] == '>') || prevLogical == '>' || prevLogical == '<' {
		return i, ""
	}
	if j < len(cmd) && cmd[j] == '&' {
		return j + 1, "&&"
	}
	return i + 1, "&"
}

func scanBacktickAtomChecked(cmd string, pos int) (int, bool) {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' {
			if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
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
