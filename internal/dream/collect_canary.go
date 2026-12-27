package dream

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

const canaryMaxProseBytes = 1200

// IsCanarySmokeTranscript reports whether raw is a single-turn, zero-tool
// canary or smoke probe transcript (<= 1 user turn, 0 tool calls, carrying
// canary/smoke probe markers such as "canary word" + "GANNET" or
// "zero tool calls" / "do not call any tools").
func IsCanarySmokeTranscript(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	lines := strings.Split(raw, "\n")
	if text, isJSONL, ok := canaryCollectJSONL(lines); isJSONL {
		return ok && canaryHasProbeMarker(text)
	}
	text, ok := canaryCollectPlain(lines)
	return ok && canaryHasProbeMarker(text)
}

type canaryJSONLState struct {
	isJSONL   bool
	sawPlain  bool
	userTurns int
	body      strings.Builder
}

func (s *canaryJSONLState) ingestRawLine(trimmed string) bool {
	low := strings.ToLower(trimmed)
	if canaryIsTruncation(low) || canaryIsToolEvidence(low) {
		return false
	}
	cleaned, safe := canaryStripMetaPrefix(trimmed)
	if !safe {
		return false
	}
	if cleaned == "" {
		return true
	}
	cleanLow := strings.ToLower(cleaned)
	if canaryIsTruncation(cleanLow) || canaryIsToolEvidence(cleanLow) {
		return false
	}
	m, isStep := canaryParseStep(cleaned)
	if !isStep {
		if !canaryIsMetaLine(cleanLow) {
			s.sawPlain = true
		}
		return true
	}
	s.isJSONL = true
	return s.ingest(m)
}

func (s *canaryJSONLState) ingest(m map[string]any) bool {
	isTool, isUser, isSystem, ok := canaryInspectStepRoles(m)
	if !ok || isTool || canaryStepHasTool("", m) {
		return false
	}
	if !isSystem && isUser {
		s.userTurns++
		if s.userTurns > 1 {
			return false
		}
	}
	content, ok := canaryStepContent(m)
	if !ok {
		return false
	}
	kept, ok := canaryCleanPlainLines(strings.Split(content, "\n"))
	if !ok {
		return false
	}
	if isSystem {
		return true
	}
	if len(kept) > 0 {
		s.body.WriteString(strings.Join(kept, "\n"))
		s.body.WriteByte('\n')
	}
	return true
}

func canaryInspectStepRoles(m map[string]any) (isTool, isUser, isSystem, ok bool) {
	var sawSystem, sawOther bool
	for _, k := range []string{"type", "role", "source"} {
		v, exists := m[k]
		if !exists || v == nil {
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			return false, false, false, false
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		switch {
		case canaryIsToolRole(s):
			isTool = true
		case canaryIsUserRole(s):
			isUser = true
		case canaryIsSystemRole(s):
			sawSystem = true
		case !canaryIsNeutralEnvelopeRole(s):
			sawOther = true
		}
	}
	return isTool, isUser, sawSystem && !isTool && !isUser && !sawOther, true
}

func canaryStepContent(m map[string]any) (string, bool) {
	var parts []string
	for _, k := range []string{"content", "text", "msg", "prompt", "response"} {
		v, exists := m[k]
		if !exists || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return "", false
		}
		if strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n"), true
}

func canaryCollectJSONL(lines []string) (string, bool, bool) {
	var st canaryJSONLState
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if next, skipped := canarySkipMetaBlock(lines, i); skipped {
			i = next
			continue
		}
		if !st.ingestRawLine(trimmed) {
			return "", st.isJSONL, false
		}
	}
	ok := st.isJSONL && !st.sawPlain && st.userTurns <= 1 && st.body.Len() <= canaryMaxProseBytes
	return st.body.String(), st.isJSONL, ok
}

func canaryCollectPlain(lines []string) (string, bool) {
	kept, ok := canaryCleanPlainLines(lines)
	if !ok || len(kept) == 0 || len(kept) > 2 {
		return "", false
	}
	joined := strings.Join(kept, "\n")
	if len(joined) > canaryMaxProseBytes {
		return "", false
	}
	return joined, true
}

func canaryCleanPlainLines(lines []string) ([]string, bool) {
	var kept []string
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if next, skipped := canarySkipMetaBlock(lines, i); skipped {
			i = next
			continue
		}
		line, keep, ok := canaryCleanPlainLine(trimmed)
		if !ok {
			return nil, false
		}
		if keep {
			kept = append(kept, line)
		}
	}
	return kept, true
}

func canaryCleanPlainLine(trimmed string) (string, bool, bool) {
	line := canaryStripUserWrapper(trimmed)
	if canaryLineUnsafe(line) {
		return "", false, false
	}
	stripped, safe := canaryStripMetaPrefix(line)
	if !safe {
		return "", false, false
	}
	line = canaryStripUserWrapper(stripped)
	if canaryLineUnsafe(line) {
		return "", false, false
	}
	if line == "" || canaryIsMetaLine(strings.ToLower(line)) {
		return "", false, true
	}
	return line, true, true
}

func canaryLineUnsafe(line string) bool {
	low := strings.ToLower(line)
	return canaryIsTruncation(low) || canaryIsToolEvidence(low)
}

func canaryParseStep(line string) (map[string]any, bool) {
	if !strings.HasPrefix(line, "{") {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal([]byte(line), &m) != nil {
		return nil, false
	}
	if canaryStepString(m, "type", "role", "source") != "" || m["tool_calls"] != nil || m["tool_call"] != nil || m["tool"] != nil {
		return m, true
	}
	return nil, false
}

func canaryStepString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func canaryIsUserRole(role string) bool {
	return strings.EqualFold(role, "user") || strings.EqualFold(role, "USER_INPUT")
}

func canaryIsSystemRole(role string) bool {
	return strings.EqualFold(role, "SYSTEM_MESSAGE") || strings.EqualFold(role, "system")
}

func canaryIsNeutralEnvelopeRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "message", "step", "event":
		return true
	default:
		return false
	}
}

func canaryIsToolRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "generic", "tool", "tool_result", "tool_call", "tool_output":
		return true
	default:
		return false
	}
}

func canaryStepHasTool(role string, m map[string]any) bool {
	if canaryIsToolRole(role) {
		return true
	}
	return canaryNonEmptyValue(m["tool"]) || canaryNonEmptyValue(m["tool_call"]) || canaryNonEmptyValue(m["tool_calls"])
}

func canaryNonEmptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case bool:
		return x
	default:
		return true
	}
}

func canarySkipMetaBlock(lines []string, idx int) (int, bool) {
	closeTag := canaryMetaCloseTag(strings.ToLower(strings.TrimSpace(lines[idx])))
	if closeTag == "" {
		return idx, false
	}
	for j := idx + 1; j < len(lines); j++ {
		cand := strings.ToLower(strings.TrimSpace(lines[j]))
		if canaryIsTruncation(cand) || canaryIsToolEvidence(cand) {
			return idx, false
		}
		if _, after, ok := strings.Cut(cand, closeTag); ok {
			after = strings.TrimSpace(after)
			if after == "" || (!canaryIsTruncation(after) && !canaryIsToolEvidence(after) && canaryIsMetaLine(after)) {
				return j, true
			}
			return idx, false
		}
		if canaryMetaCloseTag(cand) != "" {
			return idx, false
		}
	}
	return idx, false
}

func canaryStripMetaPrefix(trimmed string) (string, bool) {
	for {
		next, stripped, unsafe := canaryCutLeadingXMLMeta(trimmed)
		if unsafe {
			return "", false
		}
		if !stripped {
			return trimmed, true
		}
		trimmed = next
	}
}

func canaryASCIILower(s string) string {
	buf := []byte(s)
	for i, c := range buf {
		if c >= 'A' && c <= 'Z' {
			buf[i] = c + ('a' - 'A')
		}
	}
	return string(buf)
}

func canaryCutLeadingXMLMeta(trimmed string) (rest string, stripped, unsafe bool) {
	low := canaryASCIILower(trimmed)
	for _, tag := range []string{"system_message", "additional_metadata", "user_settings_change"} {
		openTag, openAttr, closeTag := "<"+tag+">", "<"+tag+" ", "</"+tag+">"
		if strings.HasPrefix(low, closeTag) {
			return strings.TrimSpace(trimmed[len(closeTag):]), true, false
		}
		if (strings.HasPrefix(low, openTag) || strings.HasPrefix(low, openAttr)) && strings.Contains(low, closeTag) {
			idx := strings.Index(low, closeTag)
			if gt := strings.IndexByte(low[:idx], '>'); gt >= 0 {
				inner := strings.TrimSpace(strings.ToLower(trimmed[gt+1 : idx]))
				if canaryIsTruncation(inner) || canaryIsToolEvidence(inner) {
					return trimmed, false, true
				}
			}
			return strings.TrimSpace(trimmed[idx+len(closeTag):]), true, false
		}
	}
	return trimmed, false, false
}

func canaryMetaCloseTag(low string) string {
	for _, tag := range []string{"system_message", "additional_metadata", "user_settings_change"} {
		openTag, openAttr, closeTag := "<"+tag+">", "<"+tag+" ", "</"+tag+">"
		if (strings.HasPrefix(low, openTag) || strings.HasPrefix(low, openAttr)) && !strings.Contains(low, closeTag) {
			return closeTag
		}
	}
	return ""
}

func canaryStripUserWrapper(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "<user_request>") {
		s = strings.TrimSpace(s[len("<user_request>"):])
		low = strings.ToLower(s)
	}
	if strings.HasSuffix(low, "</user_request>") {
		s = strings.TrimSpace(s[:len(s)-len("</user_request>")])
	}
	return s
}

func canaryIsTruncation(low string) bool {
	return strings.HasPrefix(low, "[...") &&
		(strings.Contains(low, "dropped") || strings.Contains(low, "omitted") || strings.Contains(low, "truncated"))
}

func canaryIsMetaLine(low string) bool {
	stripped, safe := canaryStripMetaPrefix(low)
	if !safe {
		return false
	}
	if stripped != low {
		strippedLow := strings.ToLower(stripped)
		return strippedLow == "" || (!canaryIsTruncation(strippedLow) && !canaryIsToolEvidence(strippedLow) && canaryIsMetaLine(strippedLow))
	}
	for _, p := range []string{
		"[system_message]", "system_message:", "the following system message was injected",
		"the following is a <system_message>",
		"user-agent:", "created at:", "completed at:",
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(low, "mozilla/"); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
		return true
	}
	return false
}

func canaryIsToolEvidence(low string) bool {
	if low == "command output:" || strings.HasPrefix(low, "encountered error in tool execution:") {
		return true
	}
	if rest, ok := strings.CutPrefix(low, "command exited with code "); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
		return true
	}
	if rest, ok := strings.CutPrefix(low, "showing lines"); ok && rest != "" && (rest[0] == ' ' || rest[0] == ':') {
		rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
		return rest != "" && rest[0] >= '0' && rest[0] <= '9'
	}
	return false
}

func canaryHasProbeMarker(text string) bool {
	low := strings.ToLower(text)
	for _, phrase := range []string{
		"do not call any tools",
		"don't call any tools",
		"zero tool calls",
		"call zero tools",
		"call no tools",
		"without calling any tools",
	} {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	if !strings.Contains(low, "canary word") {
		return false
	}
	if canaryContainsWord(low, "gannet") {
		return true
	}
	if !strings.Contains(low, "agents.md") {
		return false
	}
	for _, ask := range []string{"what is the canary word", "reply with", "answer with", "state the canary word"} {
		if strings.Contains(low, ask) {
			return true
		}
	}
	return false
}

func canaryContainsWord(s, word string) bool {
	for off := 0; off < len(s); {
		i := strings.Index(s[off:], word)
		if i < 0 {
			return false
		}
		start := off + i
		end := start + len(word)
		leftOK := start == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(s[:start])
			leftOK = !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
		}
		rightOK := end == len(s)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(s[end:])
			rightOK = !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
		}
		if leftOK && rightOK {
			return true
		}
		off = start + 1
	}
	return false
}
