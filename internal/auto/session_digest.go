package auto

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/redact"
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
	redacted := redactDigestInput(c.text)
	if dream.IsCanarySmokeTranscript(redacted) {
		return SessionDigest{}
	}
	d := buildRedactedSessionDigest(id, c.label, redacted)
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
	redacted := redactDigestInput(raw)
	if dream.IsCanarySmokeTranscript(redacted) {
		return SessionDigest{}
	}
	return buildRedactedSessionDigest(id, label, redacted)
}

func buildRedactedSessionDigest(id, label, redacted string) SessionDigest {
	w := digestWalker{d: SessionDigest{ID: id, Label: label}}
	walkDigestLines(redacted, w.ingestLine)
	if w.d.Request == "" && w.d.Outcome != "" {
		w.d.Request = w.d.Outcome
	}
	return w.d
}

// redactDigestInput redacts contiguous non-JSON plain-text runs as multi-line
// blocks before line splitting, while preserving single-line JSON objects for
// per-step parsing and redaction in ingestLine.
func redactDigestInput(raw string) string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	var plain []string
	flush := func() {
		if len(plain) == 0 {
			return
		}
		out = append(out, redact.Redact(strings.Join(plain, "\n")))
		plain = plain[:0]
	}
	for _, ln := range lines {
		if isJSONObjectLine(ln) {
			flush()
			out = append(out, ln)
			continue
		}
		plain = append(plain, ln)
	}
	flush()
	return strings.Join(out, "\n")
}

func isJSONObjectLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "{") && json.Valid([]byte(t))
}

func walkDigestLines(raw string, fn func(string)) {
	lines := strings.Split(raw, "\n")
	inShowingLines := false
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			inShowingLines = false
			continue
		}
		if next, skipped := skipMetaBlock(lines, i); skipped {
			inShowingLines = false
			i = next
			continue
		}
		if next, skipped := skipResumeSection(lines, i); skipped {
			inShowingLines = false
			i = next
			continue
		}
		if inShowingLines && isNumberedFileLine(line) {
			continue
		}
		inShowingLines = isShowingLinesWithDigits(strings.ToLower(line))
		fn(line)
	}
}

type transcriptStep struct {
	role      string
	status    string
	content   string
	rawJSON   bool
	stepTool  string
	stepCmd   string
	callTools []pendingToolCall
}

type digestWalker struct {
	d            SessionDigest
	pendingTools []pendingToolCall
}

func (w *digestWalker) ingestLine(line string) {
	st := parseTranscriptStep(line)
	if st.role == "" && isTruncationMarker(strings.ToLower(strings.TrimSpace(line))) {
		w.pendingTools = nil
		return
	}
	if isUserRole(st.role) {
		w.pendingTools = nil
	}
	if isPlannerRole(st.role) && len(st.callTools) > 0 {
		w.pendingTools = slices.Clone(st.callTools)
	}
	if strings.EqualFold(st.role, "SYSTEM_MESSAGE") {
		return
	}
	w.recordStepActions(st)
	if w.skipToolResultStep(st) {
		return
	}
	content := redactStepContent(st, line)
	walkDigestLines(content, func(sub string) {
		w.d.ingestText(st.role, st.status, sub)
	})
}

func redactStepContent(st transcriptStep, line string) string {
	if st.rawJSON {
		return redact.RedactJSONL(line)
	}
	content := st.content
	if strings.TrimSpace(content) == "" {
		content = line
	}
	return redact.Redact(content)
}

func (w *digestWalker) recordStepActions(st transcriptStep) {
	for _, tc := range st.callTools {
		w.d.Actions = appendUniqueBounded(w.d.Actions, redact.Redact(tc.name), 6, 160)
	}
	if st.stepTool != "" {
		w.d.Actions = appendUniqueBounded(w.d.Actions, redact.Redact(st.stepTool), 6, 160)
	}
}

func (w *digestWalker) skipToolResultStep(st transcriptStep) bool {
	if !isToolResultRole(st.role) {
		return false
	}
	toolName, toolCmd := w.consumePendingTool(st.stepTool, st.stepCmd)
	if st.status == "ERROR" || isToolExecutionError(st.content) {
		return false
	}
	if strings.EqualFold(toolName, "read_file") {
		return true
	}
	if isFyrListingCommand(toolCmd) && !hasNonZeroCommandExit(st.content) {
		return true
	}
	return toolName == "" && hasShowingLinesBody(st.content)
}

func (d *SessionDigest) ingestText(role, status, raw string) {
	text := stripUserRequestWrapper(oneLine(raw))
	if text == "" {
		return
	}
	low := strings.ToLower(text)
	if isNoiseMetadataLine(low) || isListingOutputLine(text) {
		return
	}
	capped := trail.TruncateUTF8(text, 320)
	userRole := isUserRole(role)
	if d.Request == "" && (userRole || role == "") && !isCommandExitLine(low) {
		d.Request = capped
	}
	if isDecisionLine(low) {
		d.Decisions = appendUniqueBounded(d.Decisions, capped, 4, 200)
	}
	if status == "ERROR" || isErrorLine(low) {
		d.Errors = appendUniqueBounded(d.Errors, capped, 4, 200)
	}
	if !userRole {
		d.Outcome = capped
	} else if d.Outcome == "" {
		d.Outcome = capped
	}
}

func parseTranscriptStep(line string) transcriptStep {
	if !strings.HasPrefix(line, "{") {
		return transcriptStep{content: line}
	}
	var m map[string]any
	if json.Unmarshal([]byte(line), &m) != nil {
		return transcriptStep{content: line}
	}
	st := transcriptStep{
		role:      firstString(m, "type", "role", "source"),
		status:    strings.ToUpper(firstString(m, "status")),
		content:   firstString(m, "content", "text", "msg", "prompt", "response"),
		stepTool:  firstString(m, "tool"),
		stepCmd:   extractToolCallCommand(m),
		callTools: extractCallTools(m["tool_calls"]),
	}
	if st.content == "" {
		st.content = line
		st.rawJSON = true
	}
	return st
}

func extractCallTools(raw any) []pendingToolCall {
	tcs, ok := raw.([]any)
	if !ok {
		return nil
	}
	var tools []pendingToolCall
	for _, rawTC := range tcs {
		if tm, ok := rawTC.(map[string]any); ok {
			if name := firstString(tm, "name", "tool"); name != "" {
				tools = append(tools, pendingToolCall{name: name, cmd: extractToolCallCommand(tm)})
			}
		}
	}
	return tools
}

func isUserRole(role string) bool {
	return strings.EqualFold(role, "user") || strings.EqualFold(role, "USER_INPUT")
}

func isPlannerRole(role string) bool {
	return strings.EqualFold(role, "PLANNER_RESPONSE") || strings.EqualFold(role, "assistant")
}

func isToolResultRole(role string) bool {
	return strings.EqualFold(role, "GENERIC") || strings.EqualFold(role, "tool") || strings.EqualFold(role, "tool_result")
}

func isToolExecutionError(content string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(content)), "encountered error in tool execution:")
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func stripUserRequestWrapper(raw string) string {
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

func skipMetaBlock(lines []string, idx int) (int, bool) {
	closeTag := metaBlockCloseTag(strings.ToLower(strings.TrimSpace(lines[idx])))
	if closeTag == "" {
		return idx, false
	}
	for j := idx + 1; j < len(lines); j++ {
		cand := strings.ToLower(strings.TrimSpace(lines[j]))
		if strings.Contains(cand, closeTag) {
			return j, true
		}
		if metaBlockCloseTag(cand) != "" || isTruncationMarker(cand) {
			return idx, false
		}
	}
	return idx, false
}

func metaBlockCloseTag(low string) string {
	for _, tag := range []string{"system_message", "additional_metadata", "user_settings_change"} {
		openTag, openAttr, closeTag := "<"+tag+">", "<"+tag+" ", "</"+tag+">"
		if (strings.HasPrefix(low, openTag) || strings.HasPrefix(low, openAttr)) && !strings.Contains(low, closeTag) {
			return closeTag
		}
	}
	return ""
}

func isTruncationMarker(low string) bool {
	return strings.HasPrefix(low, "[...") &&
		(strings.Contains(low, "dropped") || strings.Contains(low, "omitted") || strings.Contains(low, "truncated"))
}

func isNoiseMetadataLine(low string) bool {
	return isUserAgentLine(low) || isToolMetadataLine(low) || isPromptMetaTagLine(low) || isBareCodeFence(low)
}

func isPromptMetaTagLine(low string) bool {
	low = strings.TrimSpace(low)
	for _, tag := range []string{"user_request", "additional_metadata", "user_settings_change"} {
		openTag, closeTag := "<"+tag+">", "</"+tag+">"
		if low == openTag || low == closeTag || low == openTag+closeTag {
			return true
		}
	}
	for _, tag := range []string{"additional_metadata", "user_settings_change"} {
		openTag, openAttr := "<"+tag+">", "<"+tag+" "
		if strings.HasPrefix(low, openTag) || strings.HasPrefix(low, openAttr) {
			return true
		}
	}
	return false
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
	return low == "showing lines" || isShowingLinesWithDigits(low)
}

func isShowingLinesWithDigits(low string) bool {
	rest, ok := strings.CutPrefix(low, "showing lines")
	if !ok || rest == "" || (rest[0] != ' ' && rest[0] != ':') {
		return false
	}
	rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
	return rest != "" && isASCIIDigit(rest[0])
}

func isNumberedFileLine(s string) bool {
	i := 0
	for i < len(s) && isASCIIDigit(s[i]) {
		i++
	}
	return i > 0 && i < len(s) && s[i] == ':'
}

func hasShowingLinesBody(content string) bool {
	sawHeader := false
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if !sawHeader {
			if strings.HasPrefix(low, "created at:") || strings.HasPrefix(low, "completed at:") {
				continue
			}
			if isShowingLinesWithDigits(low) {
				sawHeader = true
				continue
			}
			return false
		}
		return isNumberedFileLine(line)
	}
	return false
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
	for _, kw := range []string{"error:", "failed", "panic:", "denied", "encountered error in tool execution:"} {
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
	if d.ID == "" && d.Label == "" && d.Request == "" && len(d.Actions) == 0 && len(d.Decisions) == 0 && len(d.Errors) == 0 && d.Outcome == "" {
		return ""
	}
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
