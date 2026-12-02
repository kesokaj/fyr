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
	var out []ShellSegment
	var heredocs []string
	var cur strings.Builder
	var q byte
	pendingSep := ""
	for i := 0; i < len(cmd); i++ {
		if q != 0 {
			i, q = stepQuotedAtom(cmd, i, q, &cur)
			continue
		}
		var sep string
		i, q, heredocs, sep = stepShellSplitCharSep(cmd, i, heredocs, &cur, matchShellSeparatorStr)
		if sep != "" {
			out, pendingSep = flushGuardShellSegment(out, &cur, pendingSep, sep)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, ShellSegment{Text: s, PrevSep: pendingSep})
	}
	return out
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

func stepShellSplitCharWith(cmd string, i int, heredocs []string, cur *strings.Builder, matchSep func(string, int) (int, bool)) (int, byte, []string, bool) {
	next, q, hd, sep := stepShellSplitCharSep(cmd, i, heredocs, cur, func(s string, pos int) (int, string) {
		n, ok := matchSep(s, pos)
		if !ok {
			return n, ""
		}
		return n, s[pos:n]
	})
	return next, q, hd, sep != ""
}

func stepShellSplitCharSep(cmd string, i int, heredocs []string, cur *strings.Builder, matchSep func(string, int) (int, string)) (int, byte, []string, string) {
	ch := cmd[i]
	if ch == '\\' {
		if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
			return next, 0, heredocs, ""
		}
		if i+1 < len(cmd) {
			cur.WriteString(cmd[i : i+2])
			return i + 1, 0, heredocs, ""
		}
	}
	if next, handled := stepOpaqueOrComment(cmd, i, cur); handled {
		return next, 0, heredocs, ""
	}
	if ch == '$' && i+1 < len(cmd) && cmd[i+1] == '\'' {
		cur.WriteString("$'")
		return i + 1, '$', heredocs, ""
	}
	if ch == '\'' || ch == '"' {
		cur.WriteByte(ch)
		return i, ch, heredocs, ""
	}
	if next, hd, ok := consumeHeredocOp(cmd, i, heredocs, cur); ok {
		return next, 0, hd, ""
	}
	if next, sep := matchSep(cmd, i); sep != "" {
		if ch == '\n' && len(heredocs) > 0 {
			next, heredocs = readledger.SkipHeredocBodies(cmd, next, heredocs), nil
		}
		return next - 1, 0, heredocs, sep
	}
	cur.WriteByte(ch)
	return i, 0, heredocs, ""
}

func matchShellSeparatorStr(cmd string, i int) (int, string) {
	next, ok := matchShellSeparator(cmd, i)
	if !ok {
		return next, ""
	}
	return next, cmd[i:next]
}

func stepOpaqueOrComment(cmd string, i int, cur *strings.Builder) (int, bool) {
	next, handled := writeOpaqueAtomOrComment(cmd, i, cur)
	if !handled {
		return i, false
	}
	if next == i {
		return readledger.SkipLineComment(cmd, i), true
	}
	return next - 1, true
}

func consumeHeredocOp(cmd string, i int, heredocs []string, cur *strings.Builder) (int, []string, bool) {
	if cmd[i] != '<' || i+1 >= len(cmd) || cmd[i+1] != '<' || (i+2 < len(cmd) && cmd[i+2] == '<') {
		return i, heredocs, false
	}
	delim, next := readledger.ParseHeredocDelim(cmd, i+2)
	if delim != "" {
		heredocs = append(heredocs, delim)
	}
	cur.WriteString(cmd[i:next])
	return next - 1, heredocs, true
}

func stepQuotedAtom(cmd string, i int, q byte, cur *strings.Builder) (int, byte) {
	if q == '"' {
		if next, ok := stepDoubleQuotedExpansion(cmd, i, cur); ok {
			return next, q
		}
	}
	if next, ok := stepQuotedBackslash(cmd, i, q, cur); ok {
		return next, q
	}
	cur.WriteByte(cmd[i])
	if (q == '$' && cmd[i] == '\'') || (q != '$' && cmd[i] == q) {
		return i, 0
	}
	return i, q
}

func stepDoubleQuotedExpansion(cmd string, i int, cur *strings.Builder) (int, bool) {
	if cmd[i] == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
		end := scanBalancedParenAtom(cmd, i+2)
		cur.WriteString(cmd[i:end])
		return end - 1, true
	}
	if cmd[i] == '`' {
		end := scanBacktickAtom(cmd, i+1)
		cur.WriteString(cmd[i:end])
		return end - 1, true
	}
	return i, false
}

func stepQuotedBackslash(cmd string, i int, q byte, cur *strings.Builder) (int, bool) {
	if (q != '"' && q != '$') || cmd[i] != '\\' {
		return i, false
	}
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		if q == '$' {
			cur.WriteString(cmd[i : next+1])
		}
		return next, true
	}
	if i+1 < len(cmd) {
		cur.WriteString(cmd[i : i+2])
		return i + 1, true
	}
	return i, false
}

func writeOpaqueAtomOrComment(cmd string, i int, cur *strings.Builder) (int, bool) {
	ch := cmd[i]
	if ch == '#' && (i == 0 || strings.ContainsRune(" \t\n\r;|&(", rune(cmd[i-1]))) {
		return i, true
	}
	if (ch == '$' || ch == '<' || ch == '>') && i+1 < len(cmd) && cmd[i+1] == '(' {
		end := scanBalancedParenAtom(cmd, i+2)
		cur.WriteString(cmd[i:end])
		return end, true
	}
	if ch == '`' {
		end := scanBacktickAtom(cmd, i+1)
		cur.WriteString(cmd[i:end])
		return end, true
	}
	return i, false
}

func matchShellSeparator(cmd string, i int) (int, bool) {
	c := cmd[i]
	if c == '\n' || c == ';' {
		return i + 1, true
	}
	if c == '|' && i+1 < len(cmd) && cmd[i+1] == '&' {
		return i + 2, true
	}
	if c == '&' && i+1 < len(cmd) && cmd[i+1] == '>' {
		return i, false
	}
	if c != '|' && (c != '&' || (i > 0 && (cmd[i-1] == '>' || cmd[i-1] == '<'))) {
		return i, false
	}
	if i+1 < len(cmd) && cmd[i+1] == c {
		return i + 2, true
	}
	return i + 1, true
}

func scanBalancedParenAtom(cmd string, pos int) int {
	depth, q := 1, byte(0)
	for i := pos; i < len(cmd); i++ {
		if q != 0 {
			i, q = readledger.AdvanceShellQuote(cmd, i, q)
			continue
		}
		var done bool
		i, depth, q, done = stepBalancedParenChar(cmd, i, depth)
		if done {
			return i
		}
	}
	return len(cmd)
}

func stepBalancedParenChar(cmd string, i, depth int) (int, int, byte, bool) {
	c := cmd[i]
	switch {
	case c == '\\':
		if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
			return next, depth, 0, false
		}
		if i+1 < len(cmd) {
			return i + 1, depth, 0, false
		}
		return i, depth, 0, false
	case c == '$' && i+1 < len(cmd) && cmd[i+1] == '\'':
		return i + 1, depth, '$', false
	case c == '\'' || c == '"':
		return i, depth, c, false
	case c == '#' && (i == 0 || strings.ContainsRune(" \t\n\r;|&(", rune(cmd[i-1]))):
		return readledger.SkipLineComment(cmd, i), depth, 0, false
	case c == '(':
		return i, depth + 1, 0, false
	case c == ')':
		if depth-1 == 0 {
			return i + 1, 0, 0, true
		}
		return i, depth - 1, 0, false
	default:
		return i, depth, 0, false
	}
}

func scanBacktickAtom(cmd string, pos int) int {
	for i := pos; i < len(cmd); i++ {
		if cmd[i] == '\\' && i+1 < len(cmd) {
			i++
			continue
		}
		if cmd[i] == '`' {
			return i + 1
		}
	}
	return len(cmd)
}

// TokenizeShellSegment splits a shell segment into shell words.
func TokenizeShellSegment(seg string) []string {
	return readledger.TokenizeShellSegment(seg)
}
