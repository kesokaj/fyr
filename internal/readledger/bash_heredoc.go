package readledger

import "strings"

// HeredocDelim describes a parsed heredoc delimiter and whether <<- tab stripping applies.
type HeredocDelim struct {
	Word      string
	StripTabs bool
}

// ParseHeredocDelimDetailed parses a heredoc delimiter starting immediately after "<<",
// applying line continuations, quote rules, and rejecting malformed/unterminated delimiters.
func ParseHeredocDelimDetailed(cmd string, i int) (HeredocDelim, int, bool) {
	return parseHeredocDelimDetailed(cmd, i, true)
}

// ParseHeredocDelimDetailedLF parses a heredoc delimiter starting immediately after "<<"
// using strict POSIX \<LF>-only line continuations (never treating \<CRLF> as a continuation).
func ParseHeredocDelimDetailedLF(cmd string, pos int) (HeredocDelim, int, bool) {
	return parseHeredocDelimDetailed(cmd, pos, false)
}

func parseHeredocDelimDetailed(cmd string, i int, allowCRLFCont bool) (HeredocDelim, int, bool) {
	i = skipLineContsMode(cmd, i, allowCRLFCont)
	stripTabs := i < len(cmd) && cmd[i] == '-'
	if stripTabs {
		i++
	}
	for i < len(cmd) {
		if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
			i = next + 1
		} else if cmd[i] == ' ' || cmd[i] == '\t' {
			i++
		} else {
			break
		}
	}
	word, next, ok := scanHeredocDelimWord(cmd, i, allowCRLFCont)
	if !ok {
		return HeredocDelim{}, next, false
	}
	return HeredocDelim{Word: word, StripTabs: stripTabs}, next, true
}

func scanHeredocDelimWord(cmd string, i int, allowCRLFCont bool) (string, int, bool) {
	var d strings.Builder
	q, saw := byte(0), false
	for ; i < len(cmd); i++ {
		if q != 0 {
			next, nextQ, ok := stepHeredocDelimQuoted(cmd, i, q, allowCRLFCont, &d)
			if !ok {
				return "", next, false
			}
			i, q = next, nextQ
			continue
		}
		next, nextQ, nextSaw, stop, ok := stepHeredocDelimUnquoted(cmd, i, saw, allowCRLFCont, &d)
		if !ok {
			return "", next, false
		}
		if stop {
			break
		}
		i, q, saw = next, nextQ, nextSaw
	}
	if q != 0 || !saw {
		return "", i, false
	}
	return d.String(), i, true
}

func stepHeredocDelimUnquoted(cmd string, i int, saw, allowCRLFCont bool, d *strings.Builder) (int, byte, bool, bool, bool) {
	switch c := cmd[i]; c {
	case '\\':
		return stepHeredocDelimBackslash(cmd, i, saw, allowCRLFCont, d)
	case '$':
		return stepHeredocDelimDollar(cmd, i, allowCRLFCont, d)
	case '\'', '"':
		return i, c, true, false, true
	case ' ', '\t', '\n', ';', '|', '&', '<', '>', '(', ')':
		return i, 0, saw, true, true
	case '#':
		if !saw {
			return i, 0, saw, true, true
		}
		d.WriteByte('#')
		return i, 0, true, false, true
	case 0:
		return i, 0, saw, false, false
	default:
		d.WriteByte(c)
		return i, 0, true, false, true
	}
}

func stepHeredocDelimBackslash(cmd string, i int, saw, allowCRLFCont bool, d *strings.Builder) (int, byte, bool, bool, bool) {
	if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
		return next, 0, saw, false, true
	}
	if i+1 >= len(cmd) || cmd[i+1] == 0 {
		return i + 1, 0, saw, false, false
	}
	d.WriteByte(cmd[i+1])
	return i + 1, 0, true, false, true
}

func stepHeredocDelimDollar(cmd string, i int, allowCRLFCont bool, d *strings.Builder) (int, byte, bool, bool, bool) {
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j < len(cmd) && cmd[j] == '\'' {
		return j, '$', true, false, true
	}
	if j < len(cmd) && cmd[j] == '"' {
		return j, 0, false, false, false
	}
	d.WriteByte('$')
	return i, 0, true, false, true
}

func stepHeredocDelimQuoted(cmd string, i int, q byte, allowCRLFCont bool, d *strings.Builder) (int, byte, bool) {
	c := cmd[i]
	if (q == '$' && c == '\'') || (q != '$' && c == q) {
		return i, 0, true
	}
	if c == '\n' || c == 0 {
		return i, q, false
	}
	if q == '"' && c == '\\' {
		return stepHeredocDelimDoubleQuoteEscape(cmd, i, allowCRLFCont, d)
	}
	if q == '$' && c == '\\' {
		next, ok := decodeAnsiCEscape(cmd, i, d, false)
		return next, q, ok
	}
	d.WriteByte(c)
	return i, q, true
}

func stepHeredocDelimDoubleQuoteEscape(cmd string, i int, allowCRLFCont bool, d *strings.Builder) (int, byte, bool) {
	if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
		return next, '"', true
	}
	if i+1 >= len(cmd) || cmd[i+1] == 0 {
		return i + 1, '"', false
	}
	if nxt := cmd[i+1]; nxt == '"' || nxt == '\\' || nxt == '$' || nxt == '`' {
		d.WriteByte(nxt)
	} else {
		d.WriteString(cmd[i : i+2])
	}
	return i + 1, '"', true
}

// SkipHeredocBodiesChecked advances pos past all pending heredoc bodies and reports
// whether every heredoc body was terminated before EOF.
func SkipHeredocBodiesChecked(cmd string, pos int, delims []HeredocDelim) (int, bool) {
	for _, delim := range delims {
		var ok bool
		if pos, ok = skipOneHeredocBody(cmd, pos, delim); !ok {
			return len(cmd), false
		}
	}
	return pos, true
}

func skipOneHeredocBody(cmd string, pos int, delim HeredocDelim) (int, bool) {
	for pos < len(cmd) {
		line := cmd[pos:]
		if nl := strings.IndexByte(line, '\n'); nl < 0 {
			pos = len(cmd)
		} else {
			line, pos = line[:nl], pos+nl+1
		}
		if matchHeredocDelimLine(line, delim) {
			return pos, true
		}
	}
	return len(cmd), false
}

func matchHeredocDelimLine(line string, delim HeredocDelim) bool {
	if delim.StripTabs {
		line = strings.TrimLeft(line, "\t")
	}
	return line == delim.Word
}
