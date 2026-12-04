package brain

import (
	"fmt"
	"strings"

	"github.com/kesokaj/fyr/internal/search"
)

type planPhaseNode struct {
	id        string
	label     string
	deps      []string
	openTasks int
}

// ReadyPhasesLine parses `### Phase ...` headings and `(after: ...)` dependencies
// in a plan body and returns a 1-line "Ready phases: ..." frontier summary.
func ReadyPhasesLine(body string) string {
	phases := parsePlanPhases(body)
	if len(phases) == 0 {
		return ""
	}
	done := map[string]bool{}
	for _, p := range phases {
		isDone := p.openTasks == 0
		done[p.id] = isDone
		done[p.label] = isDone
	}
	var ready []string
	anyOpen := false
	for _, p := range phases {
		if p.openTasks == 0 {
			continue
		}
		anyOpen = true
		unblocked := true
		for _, dep := range p.deps {
			if !done[dep] {
				unblocked = false
				break
			}
		}
		if unblocked {
			ready = append(ready, search.Printable(p.label))
		}
	}
	if len(ready) == 0 {
		if !anyOpen {
			return "Ready phases: (all complete)"
		}
		return "Ready phases: (none)"
	}
	return "Ready phases: " + strings.Join(ready, ", ")
}

func parsePlanPhases(body string) []planPhaseNode {
	var phases []planPhaseNode
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, "### Phase ") {
			prevID := ""
			if len(phases) > 0 {
				prevID = phases[len(phases)-1].id
			}
			phases = append(phases, parsePhaseHeading(strings.TrimPrefix(trimmed, "### "), prevID))
			continue
		}
		if len(phases) > 0 && strings.HasPrefix(trimmed, "- [ ] ") {
			phases[len(phases)-1].openTasks++
		}
	}
	return phases
}

func parsePhaseHeading(hdr, prevID string) planPhaseNode {
	label := strings.TrimSpace(hdr)
	var deps []string
	hasAfter := false
	if idx := strings.LastIndex(label, "("); idx > 0 && strings.HasSuffix(label, ")") {
		inner := strings.TrimSpace(label[idx+1 : len(label)-1])
		label = strings.TrimSpace(label[:idx])
		if strings.HasPrefix(strings.ToLower(inner), "after:") {
			hasAfter = true
			rawDeps := strings.TrimSpace(inner[len("after:"):])
			for _, part := range strings.Split(rawDeps, ",") {
				d := normalizePhaseID(part)
				if d != "" {
					deps = append(deps, d)
				}
			}
		}
	}
	if !hasAfter && prevID != "" {
		deps = []string{prevID}
	}
	return planPhaseNode{id: normalizePhaseID(label), label: label, deps: deps}
}

func normalizePhaseID(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	if low == "" || low == "none" || low == "-" {
		return ""
	}
	fields := strings.Fields(s)
	if len(fields) >= 2 && strings.EqualFold(fields[0], "phase") {
		return "Phase " + strings.TrimRight(fields[1], ":—-")
	}
	if len(fields) == 1 {
		return "Phase " + fields[0]
	}
	return s
}

// RecordSection is one ATX Markdown heading and its 1-indexed line span and
// byte size inside a record body.
type RecordSection struct {
	Level     int    `json:"level"`
	Heading   string `json:"heading"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Bytes     int    `json:"bytes"`
	Body      string `json:"body,omitempty"`
}

// RecordTOCJSON is one record entry in `fyr record get --toc --json`.
type RecordTOCJSON struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Status   string          `json:"status"`
	Date     string          `json:"date"`
	Title    string          `json:"title"`
	Lines    int             `json:"lines"`
	Bytes    int             `json:"bytes"`
	Sections []RecordSection `json:"sections"`
}

// ParseRecordSections parses ATX Markdown headings outside fenced code blocks
// and returns each heading's 1-indexed line range, byte size, and body text.
func ParseRecordSections(body string) []RecordSection {
	lines := splitMarkdownBodyLines(body)
	if len(lines) == 0 {
		return nil
	}
	secs := scanMarkdownHeadings(lines)
	for i := range secs {
		end := len(lines)
		for j := i + 1; j < len(secs); j++ {
			if secs[j].Level <= secs[i].Level {
				end = secs[j].StartLine - 1
				break
			}
		}
		for end > secs[i].StartLine && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		secBody := strings.Join(lines[secs[i].StartLine-1:end], "\n")
		secs[i].EndLine = end
		secs[i].Bytes = len(secBody)
		secs[i].Body = secBody
	}
	return secs
}

func splitMarkdownBodyLines(body string) []string {
	trimmed := strings.TrimSuffix(body, "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func scanMarkdownHeadings(lines []string) []RecordSection {
	var out []RecordSection
	var fenceChar byte
	fenceLen := 0
	for i, line := range lines {
		if ch, n, ok := updateMarkdownFence(line, fenceChar, fenceLen); ok {
			fenceChar, fenceLen = ch, n
			continue
		}
		if fenceLen > 0 {
			continue
		}
		if level, title, ok := parseATXHeadingLine(line); ok {
			out = append(out, RecordSection{Level: level, Heading: title, StartLine: i + 1})
		}
	}
	return out
}

func updateMarkdownFence(line string, curChar byte, curLen int) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 {
		return curChar, curLen, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return curChar, curLen, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return curChar, curLen, false
	}
	if curLen == 0 {
		if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
			return 0, 0, false
		}
		return ch, n, true
	}
	if ch == curChar && n >= curLen && strings.TrimSpace(trimmed[n:]) == "" {
		return 0, 0, true
	}
	return curChar, curLen, false
}

func parseATXHeadingLine(line string) (int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) == 0 || trimmed[0] != '#' {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level > 6 || (level < len(trimmed) && trimmed[level] != ' ' && trimmed[level] != '\t') {
		return 0, "", false
	}
	title := strings.TrimSpace(trimmed[level:])
	title = strings.TrimRight(title, " \t")
	if idx := strings.LastIndexAny(title, " \t"); idx >= 0 && strings.Trim(title[idx+1:], "#") == "" {
		title = strings.TrimSpace(title[:idx])
	}
	if title == "" || strings.Trim(title, "#") == "" {
		return 0, "", false
	}
	return level, title, true
}

// ExtractRecordSections matches Markdown headings in body case-insensitively
// (exact match preferred; case-insensitive substring fallback when no exact
// match exists) and returns non-overlapping matching sections in document order.
func ExtractRecordSections(body, query string) []RecordSection {
	q := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(query), "#"))
	if q == "" {
		return nil
	}
	secs := ParseRecordSections(body)
	var exact, partial []RecordSection
	qLow := strings.ToLower(q)
	for _, s := range secs {
		if strings.EqualFold(s.Heading, q) {
			exact = append(exact, s)
		} else if strings.Contains(strings.ToLower(s.Heading), qLow) {
			partial = append(partial, s)
		}
	}
	if len(exact) > 0 {
		return dropNestedRecordSections(exact)
	}
	return dropNestedRecordSections(partial)
}

func dropNestedRecordSections(in []RecordSection) []RecordSection {
	var out []RecordSection
	for _, s := range in {
		if len(out) > 0 && s.StartLine >= out[len(out)-1].StartLine && s.EndLine <= out[len(out)-1].EndLine {
			continue
		}
		out = append(out, s)
	}
	return out
}

// FormatRecordTOCBody formats the Markdown heading index for a record body.
func FormatRecordTOCBody(body string) string {
	secs := ParseRecordSections(body)
	if len(secs) == 0 {
		lines := len(splitMarkdownBodyLines(body))
		return fmt.Sprintf("  (no markdown headings; %d lines, %d B)\n", lines, len(body))
	}
	var b strings.Builder
	for _, s := range secs {
		hashes := strings.Repeat("#", s.Level)
		fmt.Fprintf(&b, "  L%d-%d  (%d B)  %s %s\n", s.StartLine, s.EndLine, s.Bytes, hashes, search.Printable(s.Heading))
	}
	return b.String()
}

// FormatRecordTOC formats a record header followed by its Markdown TOC.
func FormatRecordTOC(r Record) string {
	return FormatRecordHeader(r) + "\n" + FormatRecordTOCBody(r.Body)
}

// JoinSectionBodies joins extracted section bodies separated by a blank line.
func JoinSectionBodies(secs []RecordSection) string {
	parts := make([]string, len(secs))
	for i, s := range secs {
		parts[i] = s.Body
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// FormatRecordSections formats a record header followed by sanitized extracted sections.
func FormatRecordSections(r Record, secs []RecordSection) string {
	body := strings.TrimSuffix(JoinSectionBodies(secs), "\n")
	return FormatRecordHeader(r) + "\n" + formatPrintableBody(body)
}
