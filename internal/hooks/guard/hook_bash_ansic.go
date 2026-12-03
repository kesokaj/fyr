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

func appendDecodedPrintfArgs(dst, args []string) ([]string, bool) {
	if len(args) == 0 {
		return dst, false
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
	expanded, truncated := expandPrintfFormat(args[0], args[1:])
	if expanded != "" && strings.ContainsAny(expanded, "$`\\") {
		dst = append(dst, expanded)
	}
	return dst, truncated
}

func appendDynamicPrintfOperands(dst, args []string, argsExp []tokenExpandInfo) ([]string, bool, bool) {
	if !hasDynamicPrintfVarTarget(args, argsExp) {
		return dst, false, false
	}
	dst = append(dst, args...)
	hasFmt, truncated := false, false
	for _, offset := range []int{1, 2} {
		if offset >= len(args) {
			continue
		}
		vals := stripPrintfLeadingDashDash(args[offset:])
		if len(vals) == 0 {
			continue
		}
		var trunc bool
		dst, trunc = appendDecodedPrintfArgs(dst, vals)
		hasFmt = hasFmt || hasPrintfFormatOrEscape(vals)
		truncated = truncated || trunc
	}
	return dst, hasFmt, truncated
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

func expandPrintfFormat(fmtStr string, args []string) (string, bool) {
	if fmtStr == "" {
		return "", false
	}
	var b strings.Builder
	argIdx, truncated := 0, false
	for round := range maxPrintfFormatRounds {
		startArg := argIdx
		var roundTrunc bool
		argIdx, roundTrunc = runPrintfFormatPass(&b, fmtStr, args, argIdx)
		truncated = truncated || roundTrunc
		if b.Len() >= maxPrintfExpandBytes {
			if argIdx < len(args) && argIdx > startArg {
				truncated = true
			}
			break
		}
		if argIdx >= len(args) || argIdx == startArg {
			break
		}
		if round == maxPrintfFormatRounds-1 {
			truncated = true
		}
	}
	return b.String(), truncated
}

func runPrintfFormatPass(b *strings.Builder, fmtStr string, args []string, argIdx int) (int, bool) {
	truncated := false
	for i := 0; i < len(fmtStr); i++ {
		if b.Len() >= maxPrintfExpandBytes {
			return argIdx, true
		}
		if fmtStr[i] == '\\' && i+1 < len(fmtStr) {
			if next, ok := writeDecodedEscapeAt(b, fmtStr, i+1, true, false); ok {
				i = next - 1
				continue
			}
		}
		if fmtStr[i] == '%' && i+1 < len(fmtStr) {
			nextI, nextArg, trunc := stepPrintfPercent(b, fmtStr, i, args, argIdx)
			i, argIdx, truncated = nextI, nextArg, truncated || trunc
			continue
		}
		b.WriteByte(fmtStr[i])
	}
	return argIdx, truncated
}

func stepPrintfPercent(b *strings.Builder, fmtStr string, i int, args []string, argIdx int) (int, int, bool) {
	if fmtStr[i+1] == '%' {
		b.WriteByte('%')
		return i + 1, argIdx, false
	}
	j, prec, argIdx, precTrunc := parsePrintfSpec(fmtStr, i+1, args, argIdx)
	if j >= len(fmtStr) {
		b.WriteByte('%')
		return i, argIdx, precTrunc
	}
	conv := fmtStr[j]
	arg := ""
	if argIdx < len(args) {
		arg = args[argIdx]
		argIdx++
	}
	outTrunc := writePrintfConvertedArg(b, conv, prec, arg)
	return j, argIdx, precTrunc || outTrunc
}

func parsePrintfSpec(fmtStr string, j int, args []string, argIdx int) (int, int, int, bool) {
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
	prec, trunc := -1, false
	if j < len(fmtStr) && fmtStr[j] == '.' {
		j++
		j, prec, argIdx, trunc = parsePrintfPrecision(fmtStr, j, args, argIdx)
	}
	return j, prec, argIdx, trunc
}

func parsePrintfPrecision(fmtStr string, j int, args []string, argIdx int) (int, int, int, bool) {
	if j < len(fmtStr) && fmtStr[j] == '*' {
		prec, nextArg, trunc := parsePrintfStarPrecision(args, argIdx)
		return j + 1, prec, nextArg, trunc
	}
	start := j
	for j < len(fmtStr) && fmtStr[j] >= '0' && fmtStr[j] <= '9' {
		j++
	}
	if j == start {
		return j, 0, argIdx, false
	}
	n, err := strconv.Atoi(fmtStr[start:j])
	if err != nil || n < 0 {
		return j, -1, argIdx, true
	}
	return j, n, argIdx, false
}

func parsePrintfStarPrecision(args []string, argIdx int) (int, int, bool) {
	if argIdx >= len(args) {
		return -1, argIdx, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(args[argIdx]), 0, 64)
	if err != nil {
		return -1, argIdx + 1, true
	}
	if n < 0 {
		return -1, argIdx + 1, false
	}
	return int(min(n, maxPrintfExpandBytes)), argIdx + 1, false
}

func writePrintfConvertedArg(b *strings.Builder, conv byte, prec int, arg string) bool {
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
	if len(out) > rem {
		if rem > 0 {
			b.WriteString(out[:rem])
		}
		return true
	}
	b.WriteString(out)
	return false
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
