package dream

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
)

// The kinds, in prompt order. The metrics summary is dropped first when the
// prompt is over the cap (ADR-055a), then the dated kinds together, newest
// first (ADR-069), then SIM optimizer memory (ADR-533), then skills; memory is
// always sent whole (D21).
const (
	kindMemory     = "memory"
	kindFeedback   = "feedback"
	kindTrail      = "trail"
	kindSkill      = "skill"
	kindSIM        = "sim"
	kindTranscript = "transcript"
	kindMetrics    = "metrics"
)

var promptOrder = []string{kindMemory, kindFeedback, kindTrail, kindSkill, kindSIM, kindMetrics, kindTranscript}

// collectWindow collects project inputs in (since, upper], where upper is cutoff
// when non-zero (sliding-window stale conversations), else now.
func collectWindow(home, brainHome string, p search.Project, since, cutoff, now time.Time, limit int) (Collected, error) {
	// The name is the checkout's base name, which may hold a line break: it
	// is folded once here, for the prompt, the proposals header and the file
	// names alike (audit 2026-10-25, SD15).
	c := &Collected{Root: p.Root, Name: oneLine(p.Name)}
	if !cutoff.IsZero() && !cutoff.After(since) {
		return *c, nil
	}
	add := c.adder(since)
	upper := now
	if !cutoff.IsZero() {
		upper = cutoff
	}
	if err := addRecords(brainHome, p.Root, since, upper, add); err != nil {
		return *c, err
	}
	return c.finishWindow(home, brainHome, p, since, cutoff, upper, limit, add)
}

// finishWindow adds skills, metrics summary, Antigravity conversations,
// optional PLAN-*/HANDOFF-* context, and bounded SIM optimizer memory, then
// scrubs, fits, and renders the prompt.
func (c *Collected) finishWindow(home, brainHome string, p search.Project, since, cutoff, upper time.Time, limit int, add func(kind, label, text string, t time.Time)) (Collected, error) {
	installed := skills(home)
	for _, s := range installed {
		add(kindSkill, "skill "+s.name, s.name+": "+s.description, time.Time{})
	}
	// The project's agent metrics, numbers only, for this window and the one
	// before it (R3's addendum, ADR-055a). A store that cannot be read is
	// named as left out; it never fails the project.
	metricsJSON := ""
	if sum, err := metricsSummary(home, p.Root, since, upper); err != nil {
		c.Dropped = append(c.Dropped, "metrics: "+err.Error())
	} else {
		metricsJSON = sum
		add(kindMetrics, "metrics", sum, time.Time{})
	}
	addHiddenCouplingHints(home, p.Root, add)
	// An Antigravity read error fails the project, so its watermark stays and
	// the conversations are read again next time, never skipped for good
	// (code review 2026-09-30).
	agy, leftOut, err := search.AgyConversationTextInWindow(home, p.Root, since, cutoff)
	if err != nil {
		return *c, fmt.Errorf("reading Antigravity's conversations: %w", err)
	}
	for _, a := range agy {
		if IsCanarySmokeTranscript(a.Text) {
			c.Dropped = append(c.Dropped, kindTranscript+" antigravity "+search.Printable(a.ID)+" (canary smoke)")
			continue
		}
		add(kindTranscript, "antigravity "+a.ID, a.Text, a.Modified)
	}
	// A conversation under the root that is not the project's own, a nested
	// checkout's above all, is named and never sent (ledger item 77).
	for _, l := range leftOut {
		c.Dropped = append(c.Dropped, kindTranscript+" antigravity "+l)
	}
	if c.Changed {
		addOptionalPlanAndHandoff(brainHome, p.Root, since, upper, c, add)
	}
	addSIMContext(home, brainHome, installed, metricsJSON, c, upper, add)
	return c.scrubFitAndRender(home, limit)
}

func (c *Collected) scrubFitAndRender(home string, limit int) (Collected, error) {
	// Labels too: a record's ID is project text and can hold a secret's
	// shape (SD31 of the 2026-10-27 audit).
	for i := range c.Inputs {
		c.Inputs[i].Text = scrub(c.Inputs[i].Text, home)
		c.Inputs[i].Label = scrub(c.Inputs[i].Label, home)
	}
	for i := range c.Dropped {
		c.Dropped[i] = scrub(c.Dropped[i], home)
	}
	if err := c.fit(limit); err != nil {
		return *c, err
	}
	c.Prompt = render(*c)
	return *c, nil
}

// scrub is what every input passes before it leaves fyr: the
// redactor's needles (internal/redact), and the home path written as ~.
func scrub(text, home string) string {
	text = redact.Redact(text)
	if home != "" && home != "/" {
		text = strings.ReplaceAll(text, strings.TrimSuffix(home, "/"), "~")
	}
	return text
}

func readFile(path string) (string, time.Time) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", time.Time{}
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", time.Time{}
	}
	return string(body), info.ModTime()
}

type skill struct{ name, description string }

// skills are the installed skills' names and descriptions, from the
// Antigravity CLI's skill directory.
func skills(home string) []skill {
	dir := filepath.Join(home, harness.AgyRoot, "skills")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []skill
	for _, e := range entries {
		body, _ := readFile(filepath.Join(dir, e.Name(), "SKILL.md"))
		// The installer's own reader: a block-scalar description is folded,
		// where a key-line read returned its `>` (project review 2026-10-09).
		fm := harness.Frontmatter{}
		if front, _, err := harness.Split(body); err == nil {
			fm = harness.Parse(front)
		}
		name, desc := fm["name"], fm["description"]
		if name == "" {
			name = e.Name()
		}
		if desc != "" {
			out = append(out, skill{name, desc})
		}
	}
	return out
}

// forDream is brain.ForDream; a test replaces it.
var forDream = brain.ForDream

// recordTime is when a record last changed.
func recordTime(r brain.Record) time.Time {
	t, _ := time.Parse(time.RFC3339, r.Updated)
	return t
}

// redactFeedback redacts a feedback record's body as the JSON line it holds;
// an indented body is compacted to one line first.
func redactFeedback(body string) string {
	var b bytes.Buffer
	if json.Compact(&b, []byte(body)) == nil {
		body = b.String()
	}
	return strings.TrimRight(redact.RedactJSONL(body+"\n"), "\n")
}

// brainCopy is a private copy of home's brain store for a dry run: a
// directory laid out as a home, its brain.db and companions copied in, made
// under ~/.config/fyr whenever that directory exists (swept by removeCopies
// when a run dies), else in the system's temporary directory: a dry run
// never creates ~/.config/fyr, which beside an old ~/.config/sh-agent would
// stop the crossing's migration. Removed by cleanup.
func brainCopy(home string) (string, func(), error) {
	live := brain.Path(home)
	parent, store := "", false
	if info, err := os.Lstat(filepath.Dir(live)); err == nil && info.IsDir() {
		parent = filepath.Dir(live)
	}
	if _, err := os.Lstat(live); err == nil && parent != "" {
		store = true
	}
	tmp, err := os.MkdirTemp(parent, "dream-brain-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(tmp) }
	if store {
		dst := filepath.Dir(brain.Path(tmp))
		if err := os.MkdirAll(dst, 0o700); err != nil {
			cleanup()
			return "", nil, err
		}
		if _, err := search.CopyDB(parent, filepath.Base(live), dst); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return tmp, cleanup, nil
}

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
	m, isStep := canaryParseStep(trimmed)
	if !isStep {
		if !canaryIsMetaLine(low) {
			s.sawPlain = true
		}
		return true
	}
	s.isJSONL = true
	return s.ingest(m)
}

func (s *canaryJSONLState) ingest(m map[string]any) bool {
	role := canaryStepString(m, "type", "role", "source")
	if canaryIsSystemRole(role) {
		return true
	}
	if canaryStepHasTool(role, m) {
		return false
	}
	if canaryIsUserRole(role) {
		s.userTurns++
		if s.userTurns > 1 {
			return false
		}
	}
	content := canaryStepString(m, "content", "text", "msg", "prompt", "response")
	kept, ok := canaryCleanPlainLines(strings.Split(content, "\n"))
	if !ok {
		return false
	}
	if len(kept) > 0 {
		s.body.WriteString(strings.Join(kept, "\n"))
		s.body.WriteByte('\n')
	}
	return true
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
		line := canaryStripUserWrapper(trimmed)
		low := strings.ToLower(line)
		if line == "" || canaryIsMetaLine(low) {
			continue
		}
		if canaryIsTruncation(low) || canaryIsToolEvidence(low) {
			return nil, false
		}
		kept = append(kept, line)
	}
	return kept, true
}

func canaryParseStep(line string) (map[string]any, bool) {
	if !strings.HasPrefix(line, "{") {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal([]byte(line), &m) != nil {
		return nil, false
	}
	if canaryStepString(m, "type", "role", "source") != "" || m["tool_calls"] != nil || m["tool_call"] != nil || canaryStepString(m, "tool") != "" {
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

func canaryStepHasTool(role string, m map[string]any) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "generic", "tool", "tool_result", "tool_call", "tool_output":
		return true
	}
	if canaryStepString(m, "tool") != "" {
		return true
	}
	if tc, ok := m["tool_call"].(map[string]any); ok && len(tc) > 0 {
		return true
	}
	if tcs, ok := m["tool_calls"].([]any); ok && len(tcs) > 0 {
		return true
	}
	return false
}

func canarySkipMetaBlock(lines []string, idx int) (int, bool) {
	closeTag := canaryMetaCloseTag(strings.ToLower(strings.TrimSpace(lines[idx])))
	if closeTag == "" {
		return idx, false
	}
	for j := idx + 1; j < len(lines); j++ {
		cand := strings.ToLower(strings.TrimSpace(lines[j]))
		if strings.Contains(cand, closeTag) {
			return j, true
		}
		if canaryMetaCloseTag(cand) != "" || canaryIsTruncation(cand) {
			return idx, false
		}
	}
	return idx, false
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
	for _, p := range []string{
		"<system_message>", "<system_message ", "</system_message>",
		"[system_message]", "system_message:", "the following system message was injected",
		"<additional_metadata>", "<additional_metadata ", "</additional_metadata>",
		"<user_settings_change>", "<user_settings_change ", "</user_settings_change>",
		"user-agent:", "created at:", "completed at:",
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(low, "mozilla/"); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
		return true
	}
	return strings.Contains(low, "the following is a <system_message>") ||
		(strings.Contains(low, "<system_message>") && strings.Contains(low, "</system_message>"))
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
		idx := strings.Index(s[off:], word)
		if idx < 0 {
			return false
		}
		start := off + idx
		end := start + len(word)
		leftOK := start == 0 || !canaryWordByte(s[start-1])
		rightOK := end == len(s) || !canaryWordByte(s[end])
		if leftOK && rightOK {
			return true
		}
		off = start + 1
	}
	return false
}

func canaryWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
