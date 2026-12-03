package guard

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// advanceAnsiCQuote advances one byte inside a Bash ANSI-C ($'...') quoted span.
// It keeps quote parity aligned with Bash (never skipping past a closing '\” on
// malformed \c escapes) and reports unparsed=true on NUL, surrogate, truncated,
// or unsupported ANSI-C escapes.
func advanceAnsiCQuote(s string, i int) (int, byte, bool) {
	ch := s[i]
	if ch == '\'' {
		return i, 0, false
	}
	if ch == 0 {
		return i, '$', true
	}
	if ch != '\\' {
		return i, '$', false
	}
	next, ok := validateAnsiCEscape(s, i)
	return next, '$', !ok
}

func advanceAnsiCQuoteLen(s string, i int) (int, byte, int, bool) {
	ch := s[i]
	if ch == '\'' {
		return i, 0, 0, false
	}
	if ch == 0 {
		return i, '$', 1, true
	}
	if ch != '\\' {
		return i, '$', 1, false
	}
	next, dLen, ok := validateAnsiCEscapeLen(s, i)
	return next, '$', dLen, !ok
}

func validateAnsiCEscapeLen(s string, i int) (int, int, bool) {
	if i+1 >= len(s) {
		return i, 1, false
	}
	nxt := s[i+1]
	if isAnsiCSimpleEscape(nxt) {
		return i + 1, 1, true
	}
	if nxt == '\n' || nxt == '\r' {
		return i + 1, 2, true
	}
	switch nxt {
	case 'x':
		end, ok := validateAnsiCHex(s, i)
		return end, 1, ok
	case 'u':
		return validateAnsiCUnicodeLen(s, i, 4)
	case 'U':
		return validateAnsiCUnicodeLen(s, i, 8)
	case 'c':
		end, ok := validateAnsiCControl(s, i)
		return end, 1, ok
	case '0', '1', '2', '3', '4', '5', '6', '7':
		end, ok := validateAnsiCOctal(s, i)
		return end, 1, ok
	default:
		return i + 1, 2, nxt >= 0x20 && nxt != 0x7f
	}
}

func validateAnsiCEscape(s string, i int) (int, bool) {
	end, _, ok := validateAnsiCEscapeLen(s, i)
	return end, ok
}

func isAnsiCSimpleEscape(ch byte) bool {
	switch ch {
	case '\'', '"', '\\', '?', 'a', 'b', 'e', 'E', 'f', 'n', 'r', 't', 'v':
		return true
	default:
		return false
	}
}

func validateAnsiCHex(s string, bsIdx int) (int, bool) {
	start := bsIdx + 2
	end := scanGuardHexDigits(s, start, 2)
	if end == start {
		return bsIdx + 1, false
	}
	v, err := strconv.ParseUint(s[start:end], 16, 8)
	return end - 1, err == nil && v != 0
}

func validateAnsiCOctal(s string, bsIdx int) (int, bool) {
	start := bsIdx + 1
	end := start
	for end < len(s) && end-start < 3 && s[end] >= '0' && s[end] <= '7' {
		end++
	}
	v, err := strconv.ParseUint(s[start:end], 8, 16)
	return end - 1, err == nil && byte(v) != 0
}

func validateAnsiCUnicodeLen(s string, bsIdx, maxDigits int) (int, int, bool) {
	start := bsIdx + 2
	end := scanGuardHexDigits(s, start, maxDigits)
	if end == start {
		return bsIdx + 1, 2, false
	}
	v, err := strconv.ParseUint(s[start:end], 16, 32)
	if err != nil || v == 0 || v > utf8.MaxRune || !utf8.ValidRune(rune(v)) {
		return end - 1, 1, false
	}
	return end - 1, utf8.RuneLen(rune(v)), true
}

func validateAnsiCControl(s string, bsIdx int) (int, bool) {
	if bsIdx+2 >= len(s) {
		return bsIdx + 1, false
	}
	c := s[bsIdx+2]
	if c == '\'' {
		return bsIdx + 1, false
	}
	if c == '\\' {
		if bsIdx+3 < len(s) && s[bsIdx+3] == '\\' {
			return bsIdx + 3, true
		}
		return bsIdx + 1, false
	}
	if c < 0x20 || c > 0x7f {
		return bsIdx + 2, false
	}
	return bsIdx + 2, c == '?' || (c&0x1f) != 0
}

func scanGuardHexDigits(s string, start, maxDigits int) int {
	end := start
	for end < len(s) && end-start < maxDigits && isGuardHexDigit(s[end]) {
		end++
	}
	return end
}

func isGuardHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

const (
	maxPrintfExpandBytes  = 4096
	maxPrintfFormatRounds = 64
)

func decodePromptEscapes(s string, allowHex bool) string {
	return decodeEscapeString(s, allowHex, false)
}

func decodeEscapeString(s string, allowHex, allowFourDigitZeroOctal bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		if next, ok := writeDecodedEscapeAt(&b, s, i+1, allowHex, allowFourDigitZeroOctal); ok {
			i = next - 1
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func writeDecodedEscapeAt(b *strings.Builder, s string, pos int, allowHex, allowFourDigitZeroOctal bool) (int, bool) {
	if s[pos] == '\\' {
		b.WriteByte('\\')
		return pos + 1, true
	}
	if allowHex {
		if next, ok := writeDecodedHexOrUnicodeAt(b, s, pos); ok {
			return next, true
		}
		if ch, ok := decodeSimplePrintfEscape(s[pos]); ok {
			b.WriteByte(ch)
			return pos + 1, true
		}
	}
	if ch, next, ok := decodeOctalAt(s, pos, allowFourDigitZeroOctal); ok {
		b.WriteByte(ch)
		return next, true
	}
	return pos, false
}

func decodeSimplePrintfEscape(c byte) (byte, bool) {
	switch c {
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '\'':
		return '\'', true
	case '"':
		return '"', true
	default:
		return 0, false
	}
}

func writeDecodedHexOrUnicodeAt(b *strings.Builder, s string, pos int) (int, bool) {
	switch s[pos] {
	case 'x':
		end := scanGuardHexDigits(s, pos+1, 2)
		if end > pos+1 {
			if v, err := strconv.ParseUint(s[pos+1:end], 16, 8); err == nil {
				b.WriteByte(byte(v))
				return end, true
			}
		}
	case 'u', 'U':
		maxDigits := 4
		if s[pos] == 'U' {
			maxDigits = 8
		}
		end := scanGuardHexDigits(s, pos+1, maxDigits)
		if end > pos+1 {
			if v, err := strconv.ParseUint(s[pos+1:end], 16, 32); err == nil && v <= utf8.MaxRune && utf8.ValidRune(rune(v)) {
				b.WriteRune(rune(v))
				return end, true
			}
		}
	}
	return pos, false
}

func decodeOctalAt(s string, pos int, allowFourDigitZeroOctal bool) (byte, int, bool) {
	if s[pos] < '0' || s[pos] > '7' {
		return 0, pos, false
	}
	j := pos
	if allowFourDigitZeroOctal && s[j] == '0' {
		j++
	}
	val, end := 0, min(j+3, len(s))
	for ; j < end && s[j] >= '0' && s[j] <= '7'; j++ {
		val = val*8 + int(s[j]-'0')
	}
	return byte(val & 0xff), j, true
}

func appendDecodedPrintfArgs(dst, args []string) []string {
	if len(args) == 0 {
		return dst
	}
	if strings.IndexByte(args[0], '\\') >= 0 {
		if dec := decodeEscapeString(args[0], true, false); dec != args[0] && strings.ContainsAny(dec, "$`\\") {
			dst = append(dst, dec)
		}
	}
	for _, a := range args[1:] {
		if strings.IndexByte(a, '\\') < 0 {
			continue
		}
		if dec := decodeEscapeString(a, true, true); dec != a && strings.ContainsAny(dec, "$`\\") {
			dst = append(dst, dec)
		}
	}
	if expanded := expandPrintfFormat(args[0], args[1:]); expanded != "" && strings.ContainsAny(expanded, "$`\\") {
		dst = append(dst, expanded)
	}
	return dst
}

func appendDecodedEchoArgs(dst, args []string) []string {
	for _, a := range args {
		if strings.IndexByte(a, '\\') < 0 {
			continue
		}
		if dec := decodeEscapeString(a, true, true); dec != a && strings.ContainsAny(dec, "$`\\") {
			dst = append(dst, dec)
		}
	}
	return dst
}

func hasPrintfFormatOrEscape(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if strings.ContainsAny(args[0], "%\\") {
		return true
	}
	for _, a := range args[1:] {
		if strings.IndexByte(a, '\\') >= 0 {
			return true
		}
	}
	return false
}

func expandPrintfFormat(fmtStr string, args []string) string {
	if fmtStr == "" {
		return ""
	}
	var b strings.Builder
	argIdx := 0
	for range maxPrintfFormatRounds {
		startArg := argIdx
		argIdx = runPrintfFormatPass(&b, fmtStr, args, argIdx)
		if b.Len() >= maxPrintfExpandBytes || argIdx >= len(args) || argIdx == startArg {
			break
		}
	}
	return b.String()
}

func runPrintfFormatPass(b *strings.Builder, fmtStr string, args []string, argIdx int) int {
	for i := 0; i < len(fmtStr) && b.Len() < maxPrintfExpandBytes; i++ {
		if fmtStr[i] == '\\' && i+1 < len(fmtStr) {
			if next, ok := writeDecodedEscapeAt(b, fmtStr, i+1, true, false); ok {
				i = next - 1
				continue
			}
		}
		if fmtStr[i] == '%' && i+1 < len(fmtStr) {
			nextI, nextArg := stepPrintfPercent(b, fmtStr, i, args, argIdx)
			i, argIdx = nextI, nextArg
			continue
		}
		b.WriteByte(fmtStr[i])
	}
	return argIdx
}

func stepPrintfPercent(b *strings.Builder, fmtStr string, i int, args []string, argIdx int) (int, int) {
	if fmtStr[i+1] == '%' {
		b.WriteByte('%')
		return i + 1, argIdx
	}
	j, prec, argIdx := parsePrintfSpec(fmtStr, i+1, args, argIdx)
	if j >= len(fmtStr) {
		b.WriteByte('%')
		return i, argIdx
	}
	conv := fmtStr[j]
	arg := ""
	if argIdx < len(args) {
		arg = args[argIdx]
		argIdx++
	}
	writePrintfConvertedArg(b, conv, prec, arg)
	return j, argIdx
}

func parsePrintfSpec(fmtStr string, j int, args []string, argIdx int) (int, int, int) {
	for j < len(fmtStr) && strings.ContainsRune("-+ #0'", rune(fmtStr[j])) {
		j++
	}
	if j < len(fmtStr) && fmtStr[j] == '*' {
		j++
		if argIdx < len(args) {
			argIdx++
		}
	} else {
		for j < len(fmtStr) && fmtStr[j] >= '0' && fmtStr[j] <= '9' {
			j++
		}
	}
	prec := -1
	if j < len(fmtStr) && fmtStr[j] == '.' {
		j++
		j, prec, argIdx = parsePrintfPrecision(fmtStr, j, args, argIdx)
	}
	return j, prec, argIdx
}

func parsePrintfPrecision(fmtStr string, j int, args []string, argIdx int) (int, int, int) {
	if j < len(fmtStr) && fmtStr[j] == '*' {
		prec := -1
		if argIdx < len(args) {
			if n, err := strconv.Atoi(args[argIdx]); err == nil && n >= 0 {
				prec = n
			}
			argIdx++
		}
		return j + 1, prec, argIdx
	}
	start := j
	for j < len(fmtStr) && fmtStr[j] >= '0' && fmtStr[j] <= '9' {
		j++
	}
	if j == start {
		return j, 0, argIdx
	}
	n, err := strconv.Atoi(fmtStr[start:j])
	if err != nil || n < 0 {
		return j, -1, argIdx
	}
	return j, n, argIdx
}

func writePrintfConvertedArg(b *strings.Builder, conv byte, prec int, arg string) {
	var out string
	switch conv {
	case 'c':
		if len(arg) > 0 {
			out = arg[:1]
		}
	case 'b':
		out = decodeEscapeString(arg, true, true)
		if prec >= 0 && prec < len(out) {
			out = out[:prec]
		}
	case 's', 'q':
		out = arg
		if prec >= 0 && prec < len(out) {
			out = out[:prec]
		}
	default:
		out = arg
	}
	rem := maxPrintfExpandBytes - b.Len()
	if rem > 0 {
		if len(out) > rem {
			out = out[:rem]
		}
		b.WriteString(out)
	}
}

func stripPrintfLeadingDashDash(args []string) []string {
	if len(args) > 0 && args[0] == "--" {
		return args[1:]
	}
	return args
}

func extractPrintfVarVals(args []string) ([]string, bool) {
	hasVarFlag := false
	var vals []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			vals = append(vals, args[i+1:]...)
			break
		}
		if a == "-v" && i+1 < len(args) {
			hasVarFlag = true
			i++
			continue
		}
		if strings.HasPrefix(a, "-v") && len(a) > 2 {
			hasVarFlag = true
			continue
		}
		vals = append(vals, a)
	}
	return vals, hasVarFlag
}
