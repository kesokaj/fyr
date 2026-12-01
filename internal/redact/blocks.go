package redact

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

// A key block opens at a PEM header, or at a header whose dashes a chat UI
// rewrote, and closes at the matching footer. A footer followed on the same
// line by another header keeps the block open (two keys concatenated).
var blockLabel = regexp.MustCompile(`(?i)^BEGIN ([A-Z0-9][A-Z0-9 ]*[A-Z0-9])`)

// labelAt returns the label of the header that starts at s ("RSA PRIVATE
// KEY"), or "" when the header names none.
func labelAt(s string) string {
	idx := strings.Index(strings.ToUpper(s), "BEGIN")
	if idx < 0 {
		return ""
	}
	if m := blockLabel.FindStringSubmatch(s[idx:]); m != nil {
		return strings.ToUpper(m[1])
	}
	return ""
}

func blockOpenStart(raw string, jsonl bool) (string, []int) {
	ensureNeedles()
	line := strings.TrimSuffix(raw, "\n")
	if open := blockOpen.FindStringIndex(line); open != nil || !jsonl {
		return line, open
	}
	line = decoded(line)
	return line, blockOpen.FindStringIndex(line)
}

func decodedBlockClose(raw string, first bool) (string, int, []int) {
	ensureNeedles()
	dec := decoded(strings.TrimSuffix(raw, "\n"))
	off := 0
	if first {
		open := blockOpen.FindStringIndex(dec)
		if open == nil {
			return "", 0, nil
		}
		off = open[1]
	}
	loc := blockClose.FindStringIndex(dec[off:])
	if loc == nil {
		return "", 0, nil
	}
	return dec, off, loc
}

func findBlockClose(cur string, off int, raw string, first, jsonl, isDecoded bool) (string, int, []int, bool) {
	ensureNeedles()
	if loc := blockClose.FindStringIndex(cur[off:]); loc != nil {
		return cur, off, loc, isDecoded
	}
	if !jsonl || isDecoded {
		return cur, off, nil, isDecoded
	}
	if dec, dOff, dLoc := decodedBlockClose(raw, first); dLoc != nil {
		return dec, dOff, dLoc, true
	}
	return cur, off, nil, isDecoded
}

// blockEnd returns the index of the line that closes the key block opened on
// line i, or the last non-empty line and false when nothing closes it.
func blockEnd(lines []string, i int, jsonl bool) (int, bool) {
	ensureNeedles()
	openLine, open := blockOpenStart(lines[i], jsonl)
	if open == nil {
		return i, false
	}
	j, off, label := i, open[1], labelAt(openLine[open[0]:])
	cur, isDecoded := openLine, openLine != strings.TrimSuffix(lines[i], "\n")
	for j < len(lines) {
		var loc []int
		cur, off, loc, isDecoded = findBlockClose(cur, off, lines[j], j == i, jsonl, isDecoded)
		if loc == nil {
			j++
			if j < len(lines) {
				cur, off, isDecoded = lines[j], 0, false
			}
			continue
		}
		after := off + loc[1]
		// A block opened with a label closes only at a footer naming that
		// opening label: a line mentioning a generic footer or a different
		// label ("-----END NOTE-----") must not close the key early (D14, SD90).
		if label != "" && !strings.Contains(strings.ToUpper(cur[off+loc[0]:after]), label) {
			off = after
			continue
		}
		if nCur, nOff, next, nDec := nextBlockOpen(cur, after, jsonl, isDecoded); next != nil {
			label = labelAt(nCur[nOff+next[0]:])
			cur, off, isDecoded = nCur, nOff+next[1], nDec
			continue
		}
		return j, true
	}
	last := len(lines) - 1
	if lines[last] == "" {
		last--
	}
	return last, false
}

func nextBlockOpen(cur string, after int, jsonl, isDecoded bool) (string, int, []int, bool) {
	ensureNeedles()
	if next := blockOpen.FindStringIndex(cur[after:]); next != nil {
		return cur, after, next, isDecoded
	}
	if !jsonl || isDecoded {
		return "", 0, nil, false
	}
	tail := strings.TrimSuffix(cur[after:], "\n")
	if dec := decoded(tail); dec != "" {
		if next := blockOpen.FindStringIndex(dec); next != nil {
			return dec, 0, next, true
		}
	}
	if decQ := decoded(`"` + tail); decQ != "" {
		if next := blockOpen.FindStringIndex(decQ); next != nil {
			return decQ, 0, next, true
		}
	}
	return "", 0, nil, false
}

const maxOrphanPEMLookbackLines = 128

type emittedLine struct {
	raw      string
	origIdx  int
	redacted bool
}

type pemLineKind uint8

const (
	pemLineNone pemLineKind = iota
	pemLineBlank
	pemLineShortTail
	pemLineHeaderPartial
	pemLineHeader
	pemLineBase64Partial
	pemLineBase64
)

var pemHeaderKeys = map[string]bool{
	"proc-type":                true,
	"dek-info":                 true,
	"content-domain":           true,
	"key-info":                 true,
	"mic-info":                 true,
	"originator-id-asymmetric": true,
	"originator-id-symmetric":  true,
	"originator-certificate":   true,
	"issuer-certificate":       true,
	"version":                  true,
	"comment":                  true,
	"messageid":                true,
	"hash":                     true,
	"charset":                  true,
	"encryption":               true,
}

// orphanPEMTailStart walks backwards from the end of already-emitted lines to
// locate immediately contiguous PEM base64 and header continuation lines
// preceding an orphan blockClose marker, strictly bounded by
// maxOrphanPEMLookbackLines so normal prose above is untouched.
func orphanPEMTailStart(out []emittedLine, jsonl bool) int {
	if len(out) == 0 {
		return 0
	}
	limit := max(0, len(out)-maxOrphanPEMLookbackLines)
	start, k := scanOrphanPEMBase64(out, limit, jsonl)
	return scanOrphanPEMHeaders(out, start, k, limit, jsonl)
}

func scanOrphanPEMHeaders(out []emittedLine, start, k, limit int, jsonl bool) int {
	if k < limit || out[k].redacted {
		return start
	}
	if classifyPEMLine(out[k].raw, jsonl) == pemLineBlank {
		if !hasPriorPEMHeader(out, k, limit, jsonl) {
			return start
		}
		start = k
		k--
	}
	for k >= limit && !out[k].redacted {
		switch classifyPEMLine(out[k].raw, jsonl) {
		case pemLineHeader:
			start = k
			k--
		case pemLineHeaderPartial:
			return k
		default:
			return start
		}
	}
	return start
}

func hasPriorPEMHeader(out []emittedLine, k, limit int, jsonl bool) bool {
	if k <= limit || out[k-1].redacted {
		return false
	}
	prev := classifyPEMLine(out[k-1].raw, jsonl)
	return prev == pemLineHeader || prev == pemLineHeaderPartial
}

func scanOrphanPEMBase64(out []emittedLine, limit int, jsonl bool) (int, int) {
	n := len(out)
	start, k := n, n-1
	for k >= limit && !out[k].redacted {
		kind := classifyPEMLine(out[k].raw, jsonl)
		if kind == pemLineBase64 {
			start = k
			k--
			continue
		}
		if kind == pemLineBase64Partial {
			return k, limit - 1
		}
		atTail := k == n-1 || (k == n-2 && isPGPChecksumEntry(out[n-1].raw, jsonl))
		if kind == pemLineShortTail && atTail && k > limit && !out[k-1].redacted {
			prev := classifyPEMLine(out[k-1].raw, jsonl)
			if prev == pemLineBase64 || prev == pemLineBase64Partial || prev == pemLineHeader || prev == pemLineHeaderPartial {
				start = k
				k--
				continue
			}
		}
		break
	}
	return start, k
}

func isPGPChecksumEntry(raw string, jsonl bool) bool {
	s := strings.TrimSpace(strings.TrimSuffix(raw, "\n"))
	if !jsonl {
		return isPGPChecksum(s)
	}
	vals, ok := jsonlStringValues(strings.TrimSuffix(raw, "\n"))
	if !ok {
		return isPGPChecksum(s)
	}
	for _, v := range vals {
		if isPGPChecksum(strings.TrimSpace(v)) {
			return true
		}
	}
	return false
}

func isPGPChecksum(s string) bool {
	return len(s) == 5 && s[0] == '=' && isAllBase64Data(s[1:])
}

func classifyPEMLine(raw string, jsonl bool) pemLineKind {
	if !jsonl {
		return classifyPlainLine(strings.TrimSpace(strings.TrimSuffix(raw, "\n")), false)
	}
	return classifyJSONLPEMLine(raw)
}

func classifyJSONLPEMLine(raw string) pemLineKind {
	body := strings.TrimSuffix(raw, "\n")
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return pemLineBlank
	}
	if redactPEMHeaderLine(trimmed) {
		return pemLineHeader
	}
	vals, isJSON := jsonlStringValues(body)
	if !isJSON {
		return classifyPlainLine(trimmed, false)
	}
	return classifyJSONLValues(vals)
}

func classifyJSONLValues(vals []string) pemLineKind {
	best, bestStrong := pemLineNone, pemLineNone
	hasProse := false
	for _, v := range vals {
		k := classifyPEMValue(v, true)
		best = max(best, k)
		if k == pemLineNone && strings.ContainsAny(strings.TrimSpace(v), " \t") {
			hasProse = true
		}
		if k >= pemLineHeaderPartial && (k != pemLineBase64 || isStrongJSONLProsePEMValue(v)) {
			bestStrong = max(bestStrong, k)
		}
	}
	if !hasProse {
		return best
	}
	if bestStrong != pemLineNone {
		return bestStrong
	}
	if best == pemLineShortTail || best == pemLineBase64 {
		return pemLineShortTail
	}
	return pemLineNone
}

func isStrongJSONLProsePEMValue(v string) bool {
	s := strings.TrimSpace(v)
	if strings.Contains(s, "\n") {
		return true
	}
	return isPGPChecksum(s) || len(s) >= 24 || (len(s) >= 16 && strings.HasSuffix(s, "="))
}

func classifyPEMValue(v string, strictJSONL bool) pemLineKind {
	trimmed := strings.TrimRight(v, "\r\n")
	if !strings.Contains(trimmed, "\n") {
		return classifyPlainLine(strings.TrimSpace(trimmed), strictJSONL)
	}
	sub := strings.Split(trimmed, "\n")
	last := len(sub) - 1
	for last >= 0 && strings.TrimSpace(sub[last]) == "" {
		last--
	}
	if last < 0 {
		return pemLineBlank
	}
	lastTrim := strings.TrimSpace(sub[last])
	tailKind := classifyPlainLine(lastTrim, strictJSONL)
	if tailKind == pemLineShortTail && last > 0 {
		prevKind := classifyPlainLine(strings.TrimSpace(sub[last-1]), strictJSONL)
		if prevKind == pemLineBase64 || prevKind == pemLineHeader {
			tailKind = pemLineBase64
		}
	}
	if tailKind != pemLineBase64 && tailKind != pemLineHeader {
		return pemLineNone
	}
	allPEM := allSubLinesPEM(sub[:last], strictJSONL, isPGPChecksum(lastTrim))
	if tailKind == pemLineBase64 {
		if allPEM {
			return pemLineBase64
		}
		return pemLineBase64Partial
	}
	if allPEM {
		return pemLineHeader
	}
	return pemLineHeaderPartial
}

func allSubLinesPEM(sub []string, strictJSONL, lastIsPGP bool) bool {
	for i, line := range sub {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		k := classifyPlainLine(s, strictJSONL)
		if k == pemLineBase64 || k == pemLineHeader {
			continue
		}
		if k == pemLineShortTail && lastIsPGP && i == len(sub)-1 {
			continue
		}
		return false
	}
	return true
}

func classifyPlainLine(s string, strictJSONL bool) pemLineKind {
	if s == "" {
		return pemLineBlank
	}
	if redactPEMHeaderLine(s) {
		return pemLineHeader
	}
	if isStrongPEMBase64(s, strictJSONL) {
		return pemLineBase64
	}
	if isShortPEMBase64Tail(s) {
		return pemLineShortTail
	}
	return pemLineNone
}

func redactPEMHeaderLine(s string) bool {
	k, v, ok := strings.Cut(s, ":")
	if !ok || strings.TrimSpace(v) == "" {
		return false
	}
	return pemHeaderKeys[strings.ToLower(strings.TrimSpace(k))]
}

func isShortPEMBase64Tail(s string) bool {
	if len(s) < 4 || len(s) > 76 || !isValidBase64Token(s) {
		return false
	}
	cl := scanBase64Classes(s)
	if s[0] == '/' {
		return isLeadingSlashTail(s, cl)
	}
	return !isSlashDateOrLowerPath(s, cl)
}

func isLeadingSlashTail(s string, cl base64Classes) bool {
	if cl.eq {
		return cl.hasAlnum()
	}
	if !cl.upper || !cl.lower || !cl.digit {
		return false
	}
	return strings.Count(s, "/") == 1 || cl.plus || (len(s) >= 16 && hasUpperAfterLowerOrDigit(s))
}

func isSlashDateOrLowerPath(s string, cl base64Classes) bool {
	if !cl.slash {
		return false
	}
	return !cl.hasLetter() || (!cl.upper && strings.Count(s, "/") >= 2)
}

func isStrongPEMBase64(s string, strictJSONL bool) bool {
	if isPGPChecksum(s) {
		return true
	}
	if len(s) < 4 || !isValidBase64Token(s) {
		return false
	}
	cl := scanBase64Classes(s)
	if s[0] == '/' {
		return isStrongLeadingSlashBase64(s, cl)
	}
	if cl.eq {
		return isStrongEqBase64(len(s), cl, strictJSONL)
	}
	if cl.slash || cl.plus {
		return isStrongSymbolBase64(len(s), cl)
	}
	if isPureLowerHex(s) {
		return false
	}
	return isStrongAlnumBase64(len(s), cl, strictJSONL)
}

func isStrongLeadingSlashBase64(s string, cl base64Classes) bool {
	if !cl.upper || !cl.lower || !cl.digit {
		return false
	}
	if cl.eq {
		return len(s) >= 16
	}
	return len(s) >= 48 && (cl.plus || hasUpperAfterLowerOrDigit(s))
}

func hasUpperAfterLowerOrDigit(s string) bool {
	for i := 1; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			continue
		}
		p := s[i-1]
		if (p >= 'a' && p <= 'z') || (p >= '0' && p <= '9') {
			return true
		}
	}
	return false
}

func isStrongEqBase64(n int, cl base64Classes, strictJSONL bool) bool {
	if n >= 16 && cl.hasLetter() {
		return true
	}
	if n >= 8 && cl.upper && cl.lower && cl.digit {
		return true
	}
	return !strictJSONL && !cl.slash && !cl.plus && cl.hasAlnum()
}

func isStrongSymbolBase64(n int, cl base64Classes) bool {
	if !cl.upper || !cl.lower || (!cl.adjUpper && !cl.midSegUpper) {
		return false
	}
	if n >= 24 {
		return true
	}
	return n >= 16 && n%4 == 0 && cl.digit
}

func isStrongAlnumBase64(n int, cl base64Classes, strictJSONL bool) bool {
	switch {
	case n >= 32:
		return cl.hasLetter()
	case n >= 24 && strictJSONL:
		return cl.upper && cl.lower
	case n >= 16:
		return isStrongMediumBase64(cl, strictJSONL)
	case strictJSONL:
		return false
	case n >= 8:
		return (cl.innerUpper && cl.lower) || (cl.digit && cl.hasLetter())
	default:
		return n%4 == 0 && cl.upper && cl.lower && cl.digit
	}
}

func isStrongMediumBase64(cl base64Classes, strictJSONL bool) bool {
	if strictJSONL {
		return cl.upper && cl.lower && (cl.digit || cl.adjUpper)
	}
	if cl.upper && cl.lower {
		return true
	}
	return cl.digit && cl.hasLetter()
}

func isValidBase64Token(s string) bool {
	end := len(s)
	eq := 0
	for end > 0 && s[end-1] == '=' {
		eq++
		end--
	}
	if eq > 2 || end == 0 {
		return false
	}
	return isAllBase64Data(s[:end])
}

func isAllBase64Data(s string) bool {
	for i := range len(s) {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '/'
		if !ok {
			return false
		}
	}
	return len(s) > 0
}

type base64Classes struct {
	upper, lower, innerUpper, midSegUpper, adjUpper, digit, plus, slash, eq bool
}

func (c base64Classes) hasAlnum() bool  { return c.upper || c.lower || c.digit }
func (c base64Classes) hasLetter() bool { return c.upper || c.lower }

func scanBase64Classes(s string) base64Classes {
	var cl base64Classes
	prevUpper := false
	for i := range len(s) {
		c := s[i]
		isUpper := c >= 'A' && c <= 'Z'
		switch {
		case isUpper:
			cl.upper = true
			cl.innerUpper = cl.innerUpper || i > 0
			cl.midSegUpper = cl.midSegUpper || (i > 0 && s[i-1] != '/' && s[i-1] != '+')
			cl.adjUpper = cl.adjUpper || prevUpper
		case c >= 'a' && c <= 'z':
			cl.lower = true
		case c >= '0' && c <= '9':
			cl.digit = true
		case c == '+':
			cl.plus = true
		case c == '/':
			cl.slash = true
		case c == '=':
			cl.eq = true
		}
		prevUpper = isUpper
	}
	return cl
}

func isPureLowerHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

func jsonlStringValues(line string) ([]string, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(line, "\xef\xbb\xbf"))
	idx := strings.IndexAny(s, "{[\"")
	if idx < 0 {
		return nil, false
	}
	s = s[idx:]
	var vals []string
	parsedAny := false
	for len(s) > 0 {
		adv, ok, done := walkJSONLStringValuesChunk(s, &vals)
		if ok {
			parsedAny = true
		}
		if done || adv <= 0 || adv >= len(s) {
			break
		}
		s = s[adv:]
	}
	return vals, parsedAny
}

func walkJSONLStringValuesChunk(s string, vals *[]string) (int, bool, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var frames []jsonFrame
	var pendingKey string
	lastStr, sawTok := "", false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return len(s), sawTok, true
		}
		if err != nil {
			off := min(max(int(dec.InputOffset()), 0), len(s))
			if errors.Is(err, io.ErrUnexpectedEOF) {
				got := appendTruncatedJSONValue(s[off:], vals)
				return len(s), sawTok || got, true
			}
			return recoverJSONError(s, off, err, lastStr, &pendingKey), sawTok, false
		}
		sawTok = true
		lastStr = collectJSONLValueToken(tok, &frames, vals)
	}
}

func appendTruncatedJSONValue(s string, vals *[]string) bool {
	tail := strings.TrimLeft(s, " \t\r\n:,")
	if !strings.HasPrefix(tail, `"`) {
		return false
	}
	v, ok := unquoteTruncatedJSONString(tail)
	if !ok {
		return false
	}
	*vals = append(*vals, v)
	return true
}

func collectJSONLValueToken(tok any, frames *[]jsonFrame, vals *[]string) string {
	switch v := tok.(type) {
	case json.Delim:
		updateJSONFrames(byte(v), frames)
		return ""
	case string:
		if len(*frames) > 0 && (*frames)[len(*frames)-1].delim == '{' {
			top := &(*frames)[len(*frames)-1]
			if top.expectKey {
				top.expectKey = false
				return v
			}
			top.expectKey = true
		}
		*vals = append(*vals, v)
		return v
	default:
		if len(*frames) > 0 && (*frames)[len(*frames)-1].delim == '{' {
			(*frames)[len(*frames)-1].expectKey = true
		}
		return ""
	}
}
