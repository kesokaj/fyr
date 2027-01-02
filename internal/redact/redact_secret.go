package redact

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// credAssignRe matches the key and separator of a credential assignment or CLI
// flag. Values are parsed iteratively in Go so rejected matches advance only
// to sepEnd (never past bare tokens) and scanning stays strictly linear O(N)
// with O(1) stack depth.
var (
	credAssignRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9]|\\[nrt])(?P<flag>--)?(?P<key>(?:[a-z0-9_][a-z0-9_-]*[_-])?(?:pass|pwd)[a-z0-9_-]*|(?:[a-z0-9_][a-z0-9_-]*)?(?:pass(?:word|wd|phrase)|secret|token|api[_-]?key)[a-z0-9_-]*)(?:\\?["'])?\s*(?P<sep>[:=]|\s)\s*`)
	credFlagIdx  = credAssignRe.SubexpIndex("flag")
	credKeyIdx   = credAssignRe.SubexpIndex("key")
	credSepIdx   = credAssignRe.SubexpIndex("sep")
)

var numericCountPrefixes = map[string]bool{
	"est": true, "input": true, "output": true, "max": true, "min": true,
	"total": true, "actual": true, "cache": true, "cache_read": true,
	"cacheread": true, "cache_write": true, "cachewrite": true, "cached": true,
	"prompt": true, "completion": true, "context": true, "budget": true,
	"used": true, "limit": true, "num": true, "count": true, "window": true,
	"last_actual": true, "lastactual": true, "turn": true, "peak": true,
}

var proseCompoundKeys = map[string]bool{
	"must-pass": true, "must_pass": true, "fast-pass": true, "smoke-pass": true,
	"first-pass": true, "second-pass": true, "single-pass": true, "multi-pass": true,
}

var fixturePluralPrefixes = map[string]bool{
	"trailing": true, "extra": true, "unexpected": true,
	"malformed": true, "invalid": true, "multiple": true, "duplicate": true,
}

var numericTokenMetricKeys = map[string]bool{
	"mean_token_efficiency": true,
	"token_efficiency":      true,
	"tokens_in":             true,
	"tokens_out":            true,
	"token_count":           true,
	"token_budget":          true,
	"token_limit":           true,
}

const (
	maxBenignKeyLookback = 32
	maxMetricFloatLen    = 24
)

func isTokenCountDigits(s string) bool {
	if s == "" || len(s) > 9 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isJSONMetricNumber(s string) bool {
	if s == "" || len(s) > maxMetricFloatLen {
		return false
	}
	if !strings.ContainsAny(s, ".eE") {
		return (len(s) == 1 || s[0] != '0') && isTokenCountDigits(s)
	}
	return isJSONFloatLiteral(s)
}

func isJSONFloatLiteral(s string) bool {
	i := 0
	if s[i] == '-' {
		i++
	}
	intEnd, ok := scanJSONIntPart(s, i)
	if !ok {
		return false
	}
	i = intEnd
	if i < len(s) && s[i] == '.' {
		i = scanDigits(s, i+1)
		if i == intEnd+1 {
			return false
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expStart := i
		i = scanDigits(s, i)
		if i == expStart {
			return false
		}
	}
	return i == len(s)
}

func scanJSONIntPart(s string, start int) (int, bool) {
	if start >= len(s) || s[start] < '0' || s[start] > '9' {
		return 0, false
	}
	if s[start] == '0' {
		end := start + 1
		if end < len(s) && s[end] >= '0' && s[end] <= '9' {
			return 0, false
		}
		return end, true
	}
	return scanDigits(s, start), true
}

func scanDigits(s string, start int) int {
	i := start
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

func isNumericTokenCountKey(key string) bool {
	prefix, ok := strings.CutSuffix(key, "tokens")
	if !ok {
		return false
	}
	prefix = strings.TrimRight(prefix, "_-")
	return numericCountPrefixes[prefix]
}

func isNumericTokenMetricKey(key string) bool {
	return isNumericTokenCountKey(key) || numericTokenMetricKeys[strings.ReplaceAll(key, "-", "_")]
}

func isPassLikeKey(key string) bool {
	return strings.Contains(key, "pass") || strings.Contains(key, "pwd") || strings.Contains(key, "secret")
}

func isBenignPassProse(key, sep, flag string) bool {
	return sep == ":" && flag == "" && proseCompoundKeys[key]
}

func isBenignNumericTokenCount(key, flag, v string) bool {
	return flag == "" && !strings.Contains(key, "api") && isNumericTokenMetricKey(key) && isJSONMetricNumber(strings.TrimRight(v, "}]"))
}

func isBenignTokensFixtureKey(fullKey string) bool {
	prefix, ok := strings.CutSuffix(strings.ToLower(fullKey), "tokens")
	if !ok || len(prefix) < 2 {
		return false
	}
	sep := prefix[len(prefix)-1]
	if sep != ' ' && sep != '_' && sep != '-' {
		return false
	}
	return fixturePluralPrefixes[prefix[:len(prefix)-1]]
}

func extractQuotedOrBareKey(s string, keyStart, keyEnd int) string {
	if keyEnd < len(s) && (s[keyEnd] == '"' || s[keyEnd] == '\'') {
		return extractQuotedKey(s, keyStart, keyEnd)
	}
	if keyStart > 0 && (s[keyStart-1] == '"' || s[keyStart-1] == '\'') {
		return ""
	}
	return s[keyStart:keyEnd]
}

func extractQuotedKey(s string, keyStart, keyEnd int) string {
	q := s[keyEnd]
	minIdx := max(0, keyStart-maxBenignKeyLookback)
	for i := keyStart - 1; i >= minIdx; i-- {
		if s[i] == '\n' || s[i] == '\r' {
			return ""
		}
		if s[i] != q {
			continue
		}
		if i > 0 && (s[i-1] == '\\' || isPEMAlnum(s[i-1])) {
			return ""
		}
		return s[i+1 : keyEnd]
	}
	return ""
}

func isValidJSONSequence(body string) bool {
	if body == "" || (body[0] != '{' && body[0] != '[') {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(body))
	var raw json.RawMessage
	for {
		raw = raw[:0]
		if err := dec.Decode(&raw); err != nil {
			return err == io.EOF
		}
	}
}

func isBenignTokensBacktick(s string, keyStart, keyEnd int, sep, flag string, sepEnd, valStart int) bool {
	if sep != ":" || flag != "" || valStart >= len(s) || s[valStart] != '`' {
		return false
	}
	if strings.ContainsAny(s[sepEnd:valStart], "\n\r") {
		return false
	}
	if !isBenignTokensFixtureKey(extractQuotedOrBareKey(s, keyStart, keyEnd)) {
		return false
	}
	closeRel := strings.IndexByte(s[valStart+1:], '`')
	if closeRel <= 0 {
		return false
	}
	body := s[valStart+1 : valStart+1+closeRel]
	if strings.ContainsAny(body, "\n\r") {
		return false
	}
	return isValidJSONSequence(body)
}

func trimSecretBare(bare string) string {
	return strings.TrimRight(bare, `,;)`)
}

func isShortPassSecret(bare string, parenDepth int) bool {
	trimmed := trimSecretBare(bare)
	if len(trimmed) >= 4 {
		return true
	}
	if trimmed == "" {
		return false
	}
	raw := strings.TrimRight(bare, ",;")
	for rem := parenDepth; rem > 0 && len(raw) > 0 && raw[len(raw)-1] == ')'; rem-- {
		raw = raw[:len(raw)-1]
	}
	return len(raw) >= 4
}

func evalSecretMatch(s string, loc []int, off int, cur *secretScanCursor) (bool, int) {
	sepStart, sepEnd := off+loc[2*credSepIdx], off+loc[2*credSepIdx+1]
	valStart := off + loc[1]
	sep := strings.TrimSpace(s[sepStart:sepEnd])
	flag := ""
	if loc[2*credFlagIdx] >= 0 {
		flag = s[off+loc[2*credFlagIdx] : off+loc[2*credFlagIdx+1]]
	}
	if sep == "" && flag == "" {
		return false, sepEnd // a word, not an assignment or a flag
	}
	keyStart, keyEnd := off+loc[2*credKeyIdx], off+loc[2*credKeyIdx+1]
	cur.advanceTo(s, keyStart)
	parenDepth := cur.parenDepth
	cur.advanceTo(s, valStart)
	if accepted, handled := matchQuotedSecretValue(s, valStart, cur.inDQ, cur.inSQ); handled {
		return accepted, sepEnd
	}
	key := strings.ToLower(s[keyStart:keyEnd])
	if isPassLikeKey(key) {
		if isBenignPassProse(key, sep, flag) {
			return false, sepEnd
		}
		return isShortPassSecret(scanBareSecretToken(s, valStart, cur.inDQ, cur.inSQ), parenDepth), sepEnd
	}
	if isBenignTokensBacktick(s, keyStart, keyEnd, sep, flag, sepEnd, valStart) {
		return false, sepEnd
	}
	v := trimSecretBare(scanBareSecretToken(s, valStart, cur.inDQ, cur.inSQ))
	if isBenignNumericTokenCount(key, flag, v) {
		return false, sepEnd
	}
	return len(v) >= 8 || len(v) >= 6 && strings.ContainsAny(v, "0123456789"), sepEnd
}

// hasSecretAssignment scans s iteratively in linear time, advancing only to
// sepEnd when a match is rejected so inner secret assignments after benign
// prefixes or inside backtick JSON payloads are always examined.
func hasSecretAssignment(s string) bool {
	var cur secretScanCursor
	for off := 0; off < len(s); {
		loc := credAssignRe.FindStringSubmatchIndex(s[off:])
		if loc == nil {
			return false
		}
		accepted, nextOff := evalSecretMatch(s, loc, off, &cur)
		if accepted {
			return true
		}
		if nextOff <= off {
			nextOff = off + max(loc[1], 1)
		}
		off = nextOff
	}
	return false
}
