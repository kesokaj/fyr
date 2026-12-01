package auto

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/trail"
)

var (
	zeroFailurePhraseRe = regexp.MustCompile(`(?:^|[^0-9a-z_.-])0\s+(?:[a-z][a-z0-9_-]*\s+){0,2}(?:(?:failed|failures?|errors?)\b|(?:failure|error)\(s\))`)
	zeroFailureKVRe     = regexp.MustCompile(`\b(?:failed|failures?|errors)\s*[:=]\s*0\b`)
	nonZeroExitRe       = regexp.MustCompile(`\b(?:exit(?:\s+(?:status|code))?|exited\s+with\s+code)\s+[0-9]*[1-9][0-9]*\b`)
)

// SessionDigest summarizes one conversation's request, key actions/decisions,
// errors, and outcome once per conversation ID in projectPassCache.
type SessionDigest struct {
	ID        string
	Label     string
	Request   string
	Actions   []string
	Decisions []string
	Errors    []string
	Outcome   string
}

func convSourceID(c convSource) string {
	id := strings.TrimSpace(strings.TrimPrefix(c.label, "antigravity "))
	if id == "" {
		return c.label
	}
	return id
}

func (r *run) sessionDigestFor(c convSource) SessionDigest {
	id := convSourceID(c)
	if r.sweepCache != nil {
		if d, ok := r.sweepCache.digests[id]; ok {
			return d
		}
	}
	d := buildSessionDigest(id, c.label, c.text)
	if r.sweepCache != nil {
		if r.sweepCache.digests == nil {
			r.sweepCache.digests = map[string]SessionDigest{}
		}
		r.sweepCache.digests[id] = d
		r.sweepCache.digestBuilds++
	}
	return d
}

// buildSessionDigest extracts a bounded summary from JSONL or plain-text
// conversation content.
func buildSessionDigest(id, label, raw string) SessionDigest {
	d := SessionDigest{ID: id, Label: label}
	walkDigestLines(raw, d.ingestLine)
	if d.Request == "" && d.Outcome != "" {
		d.Request = d.Outcome
	}
	return d
}

func walkDigestLines(raw string, fn func(string)) {
	lines := strings.Split(raw, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if next, skipped := skipSystemMessageBlock(lines, i); skipped {
			i = next
			continue
		}
		fn(line)
	}
}

func (d *SessionDigest) ingestLine(line string) {
	role, status, content, tools := parseTranscriptStep(line)
	for _, tc := range tools {
		d.Actions = appendUniqueBounded(d.Actions, tc, 6, 160)
	}
	if strings.EqualFold(role, "SYSTEM_MESSAGE") {
		return
	}
	if strings.TrimSpace(content) == "" {
		content = line
	}
	walkDigestLines(content, func(sub string) {
		d.ingestText(role, status, sub)
	})
}

func (d *SessionDigest) ingestText(role, status, raw string) {
	text := strings.TrimSpace(oneLine(raw))
	if text == "" {
		return
	}
	low := strings.ToLower(text)
	if isNoiseMetadataLine(low) {
		return
	}
	capped := trail.TruncateUTF8(text, 320)
	if d.Request == "" && (role == "user" || role == "USER_INPUT" || role == "") && !isCommandExitLine(low) {
		d.Request = capped
	}
	if isDecisionLine(low) {
		d.Decisions = appendUniqueBounded(d.Decisions, capped, 4, 200)
	}
	if status == "ERROR" || isErrorLine(low) {
		d.Errors = appendUniqueBounded(d.Errors, capped, 4, 200)
	}
	if role != "user" && role != "USER_INPUT" {
		d.Outcome = capped
	} else if d.Outcome == "" {
		d.Outcome = capped
	}
}

func parseTranscriptStep(line string) (role, status, content string, tools []string) {
	if !strings.HasPrefix(line, "{") {
		return "", "", line, nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(line), &m) != nil {
		return "", "", line, nil
	}
	role = firstString(m, "type", "role", "source")
	status = strings.ToUpper(firstString(m, "status"))
	content = firstString(m, "content", "text", "msg", "prompt", "response")
	if tcs, ok := m["tool_calls"].([]any); ok {
		for _, rawTC := range tcs {
			if tm, ok := rawTC.(map[string]any); ok {
				if name := firstString(tm, "name", "tool"); name != "" {
					tools = append(tools, name)
				}
			}
		}
	}
	if tool := firstString(m, "tool"); tool != "" {
		tools = append(tools, tool)
	}
	if content == "" {
		content = line
	}
	return role, status, content, tools
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func skipSystemMessageBlock(lines []string, idx int) (int, bool) {
	low := strings.ToLower(strings.TrimSpace(lines[idx]))
	if !isSystemMessageOpen(low) {
		return idx, false
	}
	for j := idx + 1; j < len(lines); j++ {
		cand := strings.ToLower(strings.TrimSpace(lines[j]))
		if strings.Contains(cand, "</system_message>") {
			return j, true
		}
		if isSystemMessageOpen(cand) || isTruncationMarker(cand) {
			return idx, false
		}
	}
	return idx, false
}

func isSystemMessageOpen(low string) bool {
	return (strings.HasPrefix(low, "<system_message>") || strings.HasPrefix(low, "<system_message ")) &&
		!strings.Contains(low, "</system_message>")
}

func isTruncationMarker(low string) bool {
	return strings.HasPrefix(low, "[...") && (strings.Contains(low, "dropped") || strings.Contains(low, "omitted"))
}

func isNoiseMetadataLine(low string) bool {
	return isUserAgentLine(low) || isToolMetadataLine(low) || isBareCodeFence(low)
}

func isUserAgentLine(low string) bool {
	if strings.HasPrefix(low, "user-agent:") {
		return true
	}
	rest, ok := strings.CutPrefix(low, "mozilla/")
	return ok && rest != "" && isASCIIDigit(rest[0])
}

func isToolMetadataLine(low string) bool {
	return isSystemMessageLine(low) || isZeroExitLine(low) || isShowingLinesHeader(low) ||
		isTruncationMarker(low) || strings.HasPrefix(low, "created at:") ||
		strings.HasPrefix(low, "completed at:") || low == "command output:"
}

func isShowingLinesHeader(low string) bool {
	rest, ok := strings.CutPrefix(low, "showing lines")
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	if rest[0] != ' ' && rest[0] != ':' {
		return false
	}
	rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
	return rest != "" && isASCIIDigit(rest[0])
}

func isSystemMessageLine(low string) bool {
	prefixes := []string{
		"<system_message>", "<system_message ", "</system_message>",
		"[system_message]", "system_message:", "the following system message was injected",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return strings.Contains(low, "the following is a <system_message>") ||
		(strings.Contains(low, "<system_message>") && strings.Contains(low, "</system_message>"))
}

func isZeroExitLine(low string) bool {
	rest, ok := strings.CutPrefix(low, "command exited with code 0")
	return ok && (rest == "" || !isASCIIDigit(rest[0]))
}

func isCommandExitLine(low string) bool {
	rest, ok := strings.CutPrefix(low, "command exited with code ")
	return ok && rest != "" && isASCIIDigit(rest[0])
}

func isBareCodeFence(s string) bool {
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return false
	}
	ch, i := s[0], 0
	for i < len(s) && s[i] == ch {
		i++
	}
	return i >= 3 && !strings.ContainsAny(strings.TrimSpace(s[i:]), " \t`~")
}

func isDecisionLine(low string) bool {
	low = strings.ToLower(strings.TrimSpace(low))
	if low == "" || isNoiseMetadataLine(low) {
		return false
	}
	for _, kw := range []string{"decision", "decided", "adr-", "plan-", "chose", "because"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func isErrorLine(low string) bool {
	low = strings.ToLower(strings.TrimSpace(low))
	if low == "" || isNoiseMetadataLine(low) {
		return false
	}
	cleaned := stripZeroFailureSummaries(low)
	for _, kw := range []string{"error:", "failed", "panic:", "denied"} {
		if strings.Contains(cleaned, kw) {
			return true
		}
	}
	return nonZeroExitRe.MatchString(cleaned)
}

func stripZeroFailureSummaries(low string) string {
	// Strip key-value zero counts (failed=0, errors: 0) before phrase counts
	// so adjacent pairs like "failed=0 errors=0" do not match across keys.
	cleaned := stripMatchedRanges(low, zeroFailureKVRe.FindAllStringIndex(low, -1), func(s string, start, end int) (int, bool) {
		return start, end >= len(s) || s[end] != '.'
	})
	return stripMatchedRanges(cleaned, zeroFailurePhraseRe.FindAllStringIndex(cleaned, -1), func(s string, start, end int) (int, bool) {
		zeroIdx := start
		if zeroIdx < end && s[zeroIdx] != '0' {
			zeroIdx++
		}
		if (zeroIdx > 0 && s[zeroIdx-1] == '=') || isFollowedByKVValue(s[end:]) {
			return zeroIdx, false
		}
		before := strings.TrimRight(s[:zeroIdx], " \t")
		return zeroIdx, !hasTrailingWord(before, "exit", "code", "status")
	})
}

func isFollowedByKVValue(rest string) bool {
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" || (rest[0] != '=' && rest[0] != ':') {
		return false
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	return rest != "" && isASCIIDigit(rest[0])
}

func stripMatchedRanges(s string, matches [][]int, check func(s string, start, end int) (trimStart int, strip bool)) string {
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	pos := 0
	for _, m := range matches {
		trimStart, strip := check(s, m[0], m[1])
		if !strip {
			continue
		}
		b.WriteString(s[pos:trimStart])
		b.WriteByte(' ')
		pos = m[1]
	}
	if pos == 0 {
		return s
	}
	b.WriteString(s[pos:])
	return b.String()
}

func hasTrailingWord(s string, words ...string) bool {
	for _, w := range words {
		if strings.HasSuffix(s, w) {
			idx := len(s) - len(w)
			if idx == 0 || !isASCIIWordChar(s[idx-1]) {
				return true
			}
		}
	}
	return false
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || isASCIIDigit(b) || b == '_'
}

func appendUniqueBounded(list []string, val string, maxItems, maxBytes int) []string {
	if len(list) >= maxItems {
		return list
	}
	v := trail.TruncateUTF8(oneLine(strings.TrimSpace(val)), maxBytes)
	if v == "" || slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// Format renders a compact Markdown digest section for learning inputs.
func (d SessionDigest) Format() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Conversation %s\n### SessionDigest (%s)\n", oneLine(d.Label), oneLine(d.ID))
	if d.Request != "" {
		fmt.Fprintf(&b, "- Request: %s\n", d.Request)
	}
	if len(d.Actions) > 0 {
		fmt.Fprintf(&b, "- Actions: %s\n", strings.Join(d.Actions, "; "))
	}
	if len(d.Decisions) > 0 {
		fmt.Fprintf(&b, "- Decisions: %s\n", strings.Join(d.Decisions, " | "))
	}
	if len(d.Errors) > 0 {
		fmt.Fprintf(&b, "- Errors: %s\n", strings.Join(d.Errors, " | "))
	}
	if d.Outcome != "" && d.Outcome != d.Request {
		fmt.Fprintf(&b, "- Outcome: %s\n", d.Outcome)
	}
	b.WriteByte('\n')
	return b.String()
}
