package readledger

import (
	"strconv"
	"strings"
)

// HeredocDelim describes a parsed heredoc delimiter and whether <<- tab stripping applies.
type HeredocDelim struct {
	Word      string
	StripTabs bool
}

// ParseHeredocDelimDetailed parses a heredoc delimiter starting immediately after "<<",
// applying line continuations, quote rules, and rejecting malformed/unterminated delimiters.
func ParseHeredocDelimDetailed(cmd string, i int) (HeredocDelim, int, bool) {
	i = SkipLineContinuations(cmd, i)
	stripTabs := i < len(cmd) && cmd[i] == '-'
	if stripTabs {
		i++
	}
	for i < len(cmd) {
		if next, ok := SkipLineContinuation(cmd, i); ok {
			i = next + 1
		} else if cmd[i] == ' ' || cmd[i] == '\t' {
			i++
		} else {
			break
		}
	}
	word, next, ok := scanHeredocDelimWord(cmd, i)
	if !ok {
		return HeredocDelim{}, next, false
	}
	return HeredocDelim{Word: word, StripTabs: stripTabs}, next, true
}

func scanHeredocDelimWord(cmd string, i int) (string, int, bool) {
	var d strings.Builder
	q, saw := byte(0), false
	for ; i < len(cmd); i++ {
		if q != 0 {
			next, nextQ, ok := stepHeredocDelimQuoted(cmd, i, q, &d)
			if !ok {
				return "", next, false
			}
			i, q = next, nextQ
			continue
		}
		next, nextQ, nextSaw, stop, ok := stepHeredocDelimUnquoted(cmd, i, saw, &d)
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

func stepHeredocDelimUnquoted(cmd string, i int, saw bool, d *strings.Builder) (int, byte, bool, bool, bool) {
	switch c := cmd[i]; c {
	case '\\':
		return stepHeredocDelimBackslash(cmd, i, saw, d)
	case '$':
		return stepHeredocDelimDollar(cmd, i, d)
	case '\'', '"':
		return i, c, true, false, true
	case ' ', '\t', '\n', ';', '|', '&', '<', '>', '(', ')':
		return i, 0, saw, true, true
	case '\r':
		if i+1 < len(cmd) && cmd[i+1] == '\n' {
			return i, 0, saw, true, true
		}
		d.WriteByte(c)
		return i, 0, true, false, true
	case '#':
		if !saw {
			return i, 0, saw, true, true
		}
		d.WriteByte('#')
		return i, 0, true, false, true
	default:
		d.WriteByte(c)
		return i, 0, true, false, true
	}
}

func stepHeredocDelimBackslash(cmd string, i int, saw bool, d *strings.Builder) (int, byte, bool, bool, bool) {
	if next, ok := SkipLineContinuation(cmd, i); ok {
		return next, 0, saw, false, true
	}
	if i+1 >= len(cmd) {
		return i + 1, 0, saw, false, false
	}
	d.WriteByte(cmd[i+1])
	return i + 1, 0, true, false, true
}

func stepHeredocDelimDollar(cmd string, i int, d *strings.Builder) (int, byte, bool, bool, bool) {
	j := SkipLineContinuations(cmd, i+1)
	if j < len(cmd) && cmd[j] == '\'' {
		return j, '$', true, false, true
	}
	if j < len(cmd) && cmd[j] == '"' {
		return j, 0, false, false, false
	}
	d.WriteByte('$')
	return i, 0, true, false, true
}

func stepHeredocDelimQuoted(cmd string, i int, q byte, d *strings.Builder) (int, byte, bool) {
	c := cmd[i]
	if (q == '$' && c == '\'') || (q != '$' && c == q) {
		return i, 0, true
	}
	if c == '\n' {
		return i, q, false
	}
	if q == '"' && c == '\\' {
		return stepHeredocDelimDoubleQuoteEscape(cmd, i, d)
	}
	if q == '$' && c == '\\' {
		next, ok := decodeAnsiCEscape(cmd, i, d)
		return next, q, ok
	}
	d.WriteByte(c)
	return i, q, true
}

func stepHeredocDelimDoubleQuoteEscape(cmd string, i int, d *strings.Builder) (int, byte, bool) {
	if next, ok := SkipLineContinuation(cmd, i); ok {
		return next, '"', true
	}
	if i+1 >= len(cmd) {
		return i + 1, '"', false
	}
	if nxt := cmd[i+1]; nxt == '"' || nxt == '\\' || nxt == '$' || nxt == '`' {
		d.WriteByte(nxt)
	} else {
		d.WriteString(cmd[i : i+2])
	}
	return i + 1, '"', true
}

func decodeAnsiCEscape(cmd string, i int, d *strings.Builder) (int, bool) {
	if i+1 >= len(cmd) {
		return i + 1, false
	}
	switch nxt := cmd[i+1]; nxt {
	case '\'', '"', '\\', '?':
		d.WriteByte(nxt)
	case 'a', 'b', 'e', 'E', 'f', 'r', 't', 'v':
		d.WriteByte(map[byte]byte{'a': '\a', 'b': '\b', 'e': 0x1b, 'E': 0x1b, 'f': '\f', 'r': '\r', 't': '\t', 'v': '\v'}[nxt])
	case 'x':
		return decodeAnsiCRadix(cmd, i+2, 2, 16, d)
	case 'n', 'c', 'u', 'U', '\n', '\r':
		return i + 1, false
	default:
		if nxt >= '0' && nxt <= '7' {
			return decodeAnsiCRadix(cmd, i+1, 3, 8, d)
		}
		d.WriteString(cmd[i : i+2])
	}
	return i + 1, true
}

func decodeAnsiCRadix(cmd string, start, maxD, base int, d *strings.Builder) (int, bool) {
	end := start
	for end < len(cmd) && end-start < maxD {
		c := cmd[end]
		if (base == 8 && (c < '0' || c > '7')) || (base == 16 && !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'))) {
			break
		}
		end++
	}
	v, err := strconv.ParseUint(cmd[start:end], base, 16)
	if end == start || err != nil || byte(v) == 0 || byte(v) == '\n' {
		return end, false
	}
	d.WriteByte(byte(v))
	return end - 1, true
}

// SkipHeredocBodiesChecked advances pos past all pending heredoc bodies and reports
// whether every heredoc body was terminated before EOF.
func SkipHeredocBodiesChecked(cmd string, pos int, delims []HeredocDelim) (int, bool) {
	for _, delim := range delims {
		matched := false
		for pos < len(cmd) {
			line := cmd[pos:]
			if nl := strings.IndexByte(line, '\n'); nl < 0 {
				pos = len(cmd)
			} else {
				line, pos = line[:nl], pos+nl+1
			}
			cand := strings.TrimSuffix(line, "\r")
			if delim.StripTabs {
				cand = strings.TrimLeft(cand, "\t")
			}
			if cand == delim.Word {
				matched = true
				break
			}
		}
		if !matched {
			return len(cmd), false
		}
	}
	return pos, true
}
