package redact

import "strings"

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

func classifyPEMLine(raw string, jsonl bool) pemLineKind {
	if !jsonl {
		return classifyPlainLine(strings.TrimSpace(strings.TrimSuffix(raw, "\n")), false)
	}
	return classifyJSONLPEMLine(raw)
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
