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
	checksPassRe        = regexp.MustCompile(`\b(?:pass(?:ed|ing)?|ok|green|clean)\b`)
	checksFailRe        = regexp.MustCompile(`\b(?:fail(?:ed|ing|ures?)?|blocked|denied)\b|\b(?:error|panic):`)
	fileLinkBulletRe    = regexp.MustCompile(`^[-*]\s+(?:\*\*)?\[[^\]]+\]\((?:file://[^)\s]+|[^):\s]+(?:/|\.[a-z0-9]{1,8})(?:#[^)\s]*)?)\)`)
	negatedStatusRe     = regexp.MustCompile(`\b(?:(?:no|zero|none)\s+(?:[a-z0-9_-]+\s+){0,2}|(?:not|never)\s+(?:(?:be|been|an?)\s+)?|without\s+(?:[a-z0-9_-]+\s+){0,3})(?:failed|failures?|errors?|denied|panic)\b:?|\b(?:expect(?:ed|ing|s)?|should|want(?:s|ed)?)\s+(?:to\s+)?(?:exit(?:\s+(?:status|code))?|exited\s+with\s+code)\s+[0-9]*[1-9][0-9]*\b`)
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
	Messages  []string
	Outcome   string
}

func convSourceID(c convSource) string {
	if id := strings.TrimSpace(strings.TrimPrefix(c.label, "antigravity ")); id != "" {
		return id
	}
	return c.label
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
	return w.d
}

// redactDigestInput redacts contiguous non-JSON plain-text runs as multi-line
// blocks before line splitting, while preserving single-line JSON objects for
// per-step parsing and redaction in ingestLine.
func redactDigestInput(raw string) string {
	var out, plain []string
	flush := func() {
		if len(plain) > 0 {
			out = append(out, redact.Redact(strings.Join(plain, "\n")))
			plain = plain[:0]
		}
	}
	for _, ln := range strings.Split(raw, "\n") {
		if isJSONObjectLine(ln) {
			flush()
			out = append(out, ln)
		} else {
			plain = append(plain, ln)
		}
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
			inShowingLines, i = false, next
			continue
		}
		if next, skipped := skipResumeSection(lines, i); skipped {
			inShowingLines, i = false, next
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
	role        string
	status      string
	content     string
	rawJSON     bool
	suppressRaw bool
	structured  bool
	stepTool    string
	stepCmd     string
	stepMsg     string
	callTools   []pendingToolCall
}

type digestWalker struct {
	d                   SessionDigest
	pendingTools        []pendingToolCall
	hasAssistantOutcome bool
}

func (w *digestWalker) ingestLine(line string) {
	st := parseTranscriptStep(line)
	if st.role == "" && isTruncationMarker(strings.ToLower(strings.TrimSpace(line))) {
		w.pendingTools = nil
		return
	}
	if isRequestRole(st.role) {
		w.pendingTools = nil
	}
	if isAssistantRole(st.role) && len(st.callTools) > 0 {
		w.pendingTools = slices.Clone(st.callTools)
	}
	if isSkippedStepRole(st.role) || isThinkingRole(st.role) {
		return
	}
	w.recordStepActions(st)
	if w.skipToolResultStep(st) || st.suppressRaw {
		return
	}
	content := redactStepContent(st, line)
	walkDigestLines(content, func(sub string) {
		w.ingestText(st, sub)
	})
}

func (w *digestWalker) recordStepActions(st transcriptStep) {
	for _, tc := range st.callTools {
		w.d.Actions = appendUniqueBounded(w.d.Actions, redact.Redact(tc.name), 6, 160)
		if tc.msg != "" {
			w.d.Messages = appendUniqueBounded(w.d.Messages, summarizeSendMessage(tc.msg), 3, 400)
		}
	}
	if st.stepTool != "" {
		w.d.Actions = appendUniqueBounded(w.d.Actions, redact.Redact(st.stepTool), 6, 160)
	}
	if st.stepMsg != "" {
		w.d.Messages = appendUniqueBounded(w.d.Messages, summarizeSendMessage(st.stepMsg), 3, 400)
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

func (w *digestWalker) ingestText(st transcriptStep, raw string) {
	text := stripUserRequestWrapper(oneLine(raw))
	if text == "" {
		return
	}
	low := strings.ToLower(text)
	if isNoiseMetadataLine(low) || isListingOutputLine(text) {
		return
	}
	capped := truncateWordBoundary(text, 320)
	userRole := isRequestRole(st.role)
	if w.d.Request == "" && (userRole || (!st.structured && st.role == "")) && !isCommandExitLine(low) {
		w.d.Request = capped
	}
	if isDecisionLine(low) {
		w.d.Decisions = appendUniqueBounded(w.d.Decisions, capped, 4, 200)
	}
	if st.status == "ERROR" || isErrorLine(low) {
		w.d.Errors = appendUniqueBounded(w.d.Errors, capped, 4, 200)
	}
	switch {
	case isAssistantRole(st.role):
		w.d.Outcome = capped
		w.hasAssistantOutcome = true
	case !userRole && !w.hasAssistantOutcome:
		w.d.Outcome = capped
	case w.d.Outcome == "":
		w.d.Outcome = capped
	}
}

func isRequestRole(role string) bool { return isUserRole(role) || strings.EqualFold(role, "caller") }
func isAssistantRole(role string) bool {
	return isPlannerRole(role) || strings.EqualFold(role, "model")
}
func isThinkingRole(role string) bool {
	return containsAny(strings.ToLower(role), "thought", "thinking")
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
		role:       resolveStepRole(m),
		status:     strings.ToUpper(firstString(m, "status")),
		content:    firstString(m, "content", "text", "msg", "prompt", "response"),
		structured: true,
		stepTool:   firstString(m, "tool"),
		stepCmd:    extractToolCallCommand(m),
		callTools:  extractCallTools(m["tool_calls"]),
	}
	if b, ok := m["thought"].(bool); ok && b {
		st.suppressRaw = true
	}
	if isSendMessageTool(st.stepTool) {
		st.stepMsg = extractSendMessage(m)
	}
	if st.content == "" && st.status == "ERROR" {
		st.content = firstString(m, "error", "stderr")
	}
	if st.content == "" && isStructuredEmptyStep(m, st) {
		st.suppressRaw = true
	} else if st.content == "" {
		st.content, st.rawJSON = line, true
	}
	return st
}

func resolveStepRole(m map[string]any) string {
	for _, k := range []string{"type", "role", "source"} {
		if v := firstString(m, k); isSkippedStepRole(v) || isThinkingRole(v) {
			return v
		}
	}
	role := firstString(m, "type", "role", "source")
	if isRequestRole(role) {
		return role
	}
	src := firstString(m, "source", "role")
	if isRequestRole(src) || (!isAssistantRole(role) && isAssistantRole(src) && (!isToolResultRole(role) || (strings.EqualFold(role, "GENERIC") && firstString(m, "tool") == ""))) {
		return src
	}
	return role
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
	if strings.HasPrefix(strings.ToLower(s), "<user_request>") {
		s = strings.TrimSpace(s[len("<user_request>"):])
	}
	if strings.HasSuffix(strings.ToLower(s), "</user_request>") {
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
	return strings.HasPrefix(low, "[...") && containsAny(low, "dropped", "omitted", "truncated")
}
func isNoiseMetadataLine(low string) bool {
	return isUserAgentLine(low) || isToolMetadataLine(low) || isPromptMetaTagLine(low) || isBareCodeFence(low)
}

func isPromptMetaTagLine(low string) bool {
	low = strings.TrimSpace(low)
	if low == "<user_request>" || low == "</user_request>" || low == "<user_request></user_request>" {
		return true
	}
	for _, tag := range []string{"additional_metadata", "user_settings_change"} {
		if low == "</"+tag+">" || strings.HasPrefix(low, "<"+tag+">") || strings.HasPrefix(low, "<"+tag+" ") {
			return true
		}
	}
	return false
}

func isUserAgentLine(low string) bool {
	rest, ok := strings.CutPrefix(low, "mozilla/")
	return strings.HasPrefix(low, "user-agent:") || (ok && rest != "" && isASCIIDigit(rest[0]))
}

func isToolMetadataLine(low string) bool {
	return isSystemMessageLine(low) || isZeroExitLine(low) || isShowingLinesHeader(low) || isTruncationMarker(low) ||
		strings.HasPrefix(low, "created at:") || strings.HasPrefix(low, "completed at:") || low == "command output:"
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
	for _, p := range []string{"<system_message>", "<system_message ", "</system_message>", "[system_message]", "system_message:", "the following system message was injected"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return strings.Contains(low, "the following is a <system_message>") || (strings.Contains(low, "<system_message>") && strings.Contains(low, "</system_message>"))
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

func containsAny(s string, kws ...string) bool {
	for _, kw := range kws {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func isDecisionLine(low string) bool {
	low = strings.ToLower(strings.TrimSpace(low))
	return low != "" && !isNoiseMetadataLine(low) && containsAny(low, "decision", "decided", "adr-", "plan-", "chose", "because")
}

func isErrorLine(low string) bool {
	low = strings.ToLower(strings.TrimSpace(low))
	if low == "" || isNoiseMetadataLine(low) || isNonErrorMarkdownLine(low) {
		return false
	}
	cleaned := negatedStatusRe.ReplaceAllString(stripZeroFailureSummaries(low), " ")
	return containsAny(cleaned, "error:", "failed", "panic:", "denied", "encountered error in tool execution:") || nonZeroExitRe.MatchString(cleaned)
}

func isNonErrorMarkdownLine(low string) bool {
	if (strings.HasPrefix(low, "|") && strings.HasSuffix(low, "|") && strings.Count(low, "|") >= 2) || fileLinkBulletRe.MatchString(low) {
		return true
	}
	rest, ok := strings.CutPrefix(low, ">")
	if !ok {
		return false
	}
	rest = strings.TrimSpace(rest)
	if !strings.HasPrefix(rest, "**checks**") && !strings.HasPrefix(rest, "**checks:**") {
		return false
	}
	cleaned := negatedStatusRe.ReplaceAllString(stripZeroFailureSummaries(rest), " ")
	return checksPassRe.MatchString(cleaned) && !checksFailRe.MatchString(cleaned) && !nonZeroExitRe.MatchString(cleaned)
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
		if before, ok := strings.CutSuffix(s, w); ok && (before == "" || !isASCIIWordChar(before[len(before)-1])) {
			return true
		}
	}
	return false
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }
func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || isASCIIDigit(b) || b == '_'
}

func truncateWordBoundary(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return trail.TruncateUTF8(s, maxBytes)
	}
	cut := trail.TruncateUTF8(s, maxBytes)
	if len(cut) < len(s) && s[len(cut)] != ' ' && s[len(cut)] != '\t' {
		if idx := strings.LastIndexAny(cut, " \t"); idx >= maxBytes/2 {
			cut = cut[:idx]
		}
	}
	return strings.TrimRight(cut, " \t")
}

func appendUniqueBounded(list []string, val string, maxItems, maxBytes int) []string {
	if len(list) >= maxItems {
		return list
	}
	v := truncateWordBoundary(oneLine(strings.TrimSpace(val)), maxBytes)
	if v == "" || slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// Format renders a compact Markdown digest section for learning inputs.
func (d SessionDigest) Format() string {
	if d.ID == "" && d.Label == "" && d.Request == "" && len(d.Actions) == 0 && len(d.Decisions) == 0 && len(d.Errors) == 0 && len(d.Messages) == 0 && d.Outcome == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Conversation %s\n### SessionDigest (%s)\n", oneLine(d.Label), oneLine(d.ID))
	for _, kv := range [][2]string{
		{"Request", d.Request},
		{"Actions", strings.Join(d.Actions, "; ")},
		{"Decisions", strings.Join(d.Decisions, " | ")},
		{"Errors", strings.Join(d.Errors, " | ")},
		{"Messages", strings.Join(d.Messages, " | ")},
	} {
		if kv[1] != "" {
			fmt.Fprintf(&b, "- %s: %s\n", kv[0], kv[1])
		}
	}
	if d.Outcome != "" && d.Outcome != d.Request {
		fmt.Fprintf(&b, "- Outcome: %s\n", d.Outcome)
	}
	b.WriteByte('\n')
	return b.String()
}
