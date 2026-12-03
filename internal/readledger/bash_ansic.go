package readledger

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// decodeAnsiCEscape decodes one Bash ANSI-C ($'...') escape sequence starting at
// s[i] == '\\'. It returns the index of the last consumed byte (never advancing past
// a closing single quote) and reports whether the escape is valid and non-NUL.
// When allowNewline is false (heredoc delimiters), decoded LF and literal backslash-CR/LF
// are rejected.
func decodeAnsiCEscape(s string, i int, out *strings.Builder, allowNewline bool) (int, bool) {
	if i+1 >= len(s) {
		return i, false
	}
	nxt := s[i+1]
	if b, ok := ansiCSimpleEscape(nxt); ok {
		if !allowNewline && b == '\n' {
			return i + 1, false
		}
		writeOptByte(out, b)
		return i + 1, true
	}
	switch nxt {
	case 'x':
		return decodeAnsiCHexByte(s, i, out, allowNewline)
	case 'u':
		return decodeAnsiCUnicode(s, i, 4, out, allowNewline)
	case 'U':
		return decodeAnsiCUnicode(s, i, 8, out, allowNewline)
	case 'c':
		return decodeAnsiCControl(s, i, out, allowNewline)
	case '0', '1', '2', '3', '4', '5', '6', '7':
		return decodeAnsiCOctalByte(s, i, out, allowNewline)
	case '\n', '\r':
		if !allowNewline {
			return i + 1, false
		}
		writeOptString(out, s[i:i+2])
		return i + 1, true
	default:
		if nxt < 0x20 || nxt == 0x7f {
			return i + 1, false
		}
		writeOptString(out, s[i:i+2])
		return i + 1, true
	}
}

func ansiCSimpleEscape(ch byte) (byte, bool) {
	switch ch {
	case '\'', '"', '\\', '?':
		return ch, true
	case 'a':
		return '\a', true
	case 'b':
		return '\b', true
	case 'e', 'E':
		return 0x1b, true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case 'v':
		return '\v', true
	default:
		return 0, false
	}
}

func decodeAnsiCHexByte(s string, bsIdx int, out *strings.Builder, allowNewline bool) (int, bool) {
	start := bsIdx + 2
	end := scanAnsiCHexDigits(s, start, 2)
	if end == start {
		return bsIdx + 1, false
	}
	v, err := strconv.ParseUint(s[start:end], 16, 8)
	if err != nil || v == 0 || (!allowNewline && v == '\n') {
		return end - 1, false
	}
	writeOptByte(out, byte(v))
	return end - 1, true
}

func decodeAnsiCOctalByte(s string, bsIdx int, out *strings.Builder, allowNewline bool) (int, bool) {
	start := bsIdx + 1
	end := start
	for end < len(s) && end-start < 3 && s[end] >= '0' && s[end] <= '7' {
		end++
	}
	v, err := strconv.ParseUint(s[start:end], 8, 16)
	b := byte(v)
	if err != nil || b == 0 || (!allowNewline && b == '\n') {
		return end - 1, false
	}
	writeOptByte(out, b)
	return end - 1, true
}

func decodeAnsiCUnicode(s string, bsIdx, maxDigits int, out *strings.Builder, allowNewline bool) (int, bool) {
	start := bsIdx + 2
	end := scanAnsiCHexDigits(s, start, maxDigits)
	if end == start {
		return bsIdx + 1, false
	}
	v, err := strconv.ParseUint(s[start:end], 16, 32)
	if err != nil || v == 0 || v > utf8.MaxRune || !utf8.ValidRune(rune(v)) || (!allowNewline && v == '\n') {
		return end - 1, false
	}
	if out != nil {
		out.WriteRune(rune(v))
	}
	return end - 1, true
}

func decodeAnsiCControl(s string, bsIdx int, out *strings.Builder, allowNewline bool) (int, bool) {
	if bsIdx+2 >= len(s) {
		return bsIdx + 1, false
	}
	c := s[bsIdx+2]
	if c == '\'' {
		return bsIdx + 1, false
	}
	if c == '\\' {
		if bsIdx+3 < len(s) && s[bsIdx+3] == '\\' {
			writeOptByte(out, 0x1c)
			return bsIdx + 3, true
		}
		return bsIdx + 1, false
	}
	if c < 0x20 || c >= 0x7f {
		return bsIdx + 2, false
	}
	ctrl := c & 0x1f
	if c == '?' {
		ctrl = 0x7f
	}
	if ctrl == 0 || (!allowNewline && ctrl == '\n') {
		return bsIdx + 2, false
	}
	writeOptByte(out, ctrl)
	return bsIdx + 2, true
}

func scanAnsiCHexDigits(s string, start, maxDigits int) int {
	end := start
	for end < len(s) && end-start < maxDigits && isHexDigitByte(s[end]) {
		end++
	}
	return end
}

func isHexDigitByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func writeOptByte(out *strings.Builder, b byte) {
	if out != nil {
		out.WriteByte(b)
	}
}

func writeOptString(out *strings.Builder, s string) {
	if out != nil {
		out.WriteString(s)
	}
}
