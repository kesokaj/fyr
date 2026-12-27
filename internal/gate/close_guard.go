package gate

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
)

var (
	quotedLiteralRe = regexp.MustCompile(`"(?:\\.|[^"\\\n])*"`)
	tagDirectiveRe  = regexp.MustCompile(`(?i)(?:/fyr-(?:release|preflight)\s+|\bgit\s+tag(?:\s+-[a-zA-Z0-9]+)*\s+|\b(?:cut|ship|release)\s+(?:tag\s+)?)(v\d+\.\d+\.\d+)\b`)
	earliestDateRe  = regexp.MustCompile(`(?i)\bearliest(?::\s*|\s+)(\d{4}-\d{2}-\d{2})\b`)
	boxEarliestRe   = regexp.MustCompile(`(?i)(?:\s*[(\[]\s*earliest(?::\s*|\s+)\d{4}-\d{2}-\d{2}[^)\]]*[)\]]|\s*[;,]?\s*\bearliest(?::\s*|\s+)\d{4}-\d{2}-\d{2}\b)`)
	neverClauseRe   = regexp.MustCompile(`(?:^|[\s.;(])Never:`)
	kickoffHeaderRe = regexp.MustCompile(`(?i)\b(?:Project|Files|Model|Base-check|Judge|Judge-model|Done when|Standing approvals(?:\s*\([^)]*\))?):`)
)

func validateCloseKickoff(ctx context.Context, top string, opts CloseOptions) error {
	kickoff := extractKickoffSection(opts.Body)
	if strings.TrimSpace(kickoff) == "" {
		return nil
	}
	nonNever := stripNeverClauses(kickoff)
	unquoted := quotedLiteralRe.ReplaceAllString(nonNever, " ")
	if err := checkKickoffTags(ctx, top, unquoted); err != nil {
		return err
	}
	today := currentCloseDate(opts.Now)
	if err := checkKickoffEarliestDate(nonNever, today); err != nil {
		return err
	}
	return checkOpenPlansEarliest(opts.Home, top, nonNever, today)
}

func extractKickoffSection(body string) string {
	lines := strings.Split(spawnNormalizeNewlines(body), "\n")
	maxBT, maxTilde := computeMaxCloseAfter(lines)
	var fence spawnFenceState
	var out []string
	found := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		inFence := stepCloseableFence(&fence, trimmed, maxBT[i], maxTilde[i])
		if !found {
			found = !inFence && isKickoffHeading(trimmed)
			continue
		}
		if !inFence && strings.HasPrefix(trimmed, "## ") {
			break
		}
		out = append(out, line)
	}
	if !found {
		return ""
	}
	return strings.Join(out, "\n")
}

func computeMaxCloseAfter(lines []string) (maxBT, maxTilde []int) {
	n := len(lines)
	maxBT = make([]int, n)
	maxTilde = make([]int, n)
	bt, tilde := 0, 0
	for i := n - 1; i >= 0; i-- {
		maxBT[i], maxTilde[i] = bt, tilde
		trimmed := strings.TrimSpace(lines[i])
		ch, run := kickoffFenceRun(trimmed)
		if run >= 3 && strings.TrimLeft(trimmed, string(ch)) == "" {
			if ch == '`' && run > bt {
				bt = run
			} else if ch == '~' && run > tilde {
				tilde = run
			}
		}
	}
	return maxBT, maxTilde
}

func stepCloseableFence(fence *spawnFenceState, trimmed string, maxBT, maxTilde int) bool {
	if fence.n > 0 {
		if spawnIsFenceClose(trimmed, fence.ch, fence.n) {
			fence.n = 0
		}
		return true
	}
	ch, n, ok := spawnIsFenceOpen(trimmed)
	if !ok {
		return false
	}
	if (ch == '`' && maxBT < n) || (ch == '~' && maxTilde < n) {
		return false
	}
	fence.ch, fence.n = ch, n
	return true
}

func isKickoffHeading(trimmed string) bool {
	return trimmed == "## Kickoff" || strings.HasPrefix(trimmed, "## Kickoff ")
}

// unwrapKickoffFence extracts the raw text inside an outer fenced block that
// wraps the entire ## Kickoff section, or returns the trimmed section intact.
func unwrapKickoffFence(section string) string {
	trimmedSection := strings.TrimSpace(section)
	if trimmedSection == "" {
		return ""
	}
	lines := strings.Split(spawnNormalizeNewlines(trimmedSection), "\n")
	firstTrim := strings.TrimSpace(lines[0])
	fenceChar, fenceLen := kickoffFenceRun(firstTrim)
	if fenceLen < 3 || len(lines) < 2 {
		return trimmedSection
	}
	if fenceChar == '`' && strings.ContainsRune(firstTrim[fenceLen:], '`') {
		return trimmedSection
	}
	for i := 1; i < len(lines); i++ {
		lineTrim := strings.TrimSpace(lines[i])
		ch, n := kickoffFenceRun(lineTrim)
		if ch == fenceChar && n >= fenceLen && strings.TrimLeft(lineTrim, string(fenceChar)) == "" {
			if i != len(lines)-1 {
				return trimmedSection
			}
			return strings.TrimSpace(strings.Join(lines[1:i], "\n"))
		}
	}
	return trimmedSection
}

func kickoffFenceRun(trimmed string) (byte, int) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0
	}
	ch, n := trimmed[0], 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	return ch, n
}

func stripNeverClauses(kickoff string) string {
	lines := strings.Split(spawnNormalizeNewlines(kickoff), "\n")
	var out []string
	inNever := false
	neverIndent := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inNever {
			if isNeverContinuation(line, trimmed, neverIndent) {
				continue
			}
			inNever = false
		}
		kept, started := stripLineNever(line)
		if started {
			inNever = true
			neverIndent = leadingSpaces(line)
		}
		out = append(out, kept)
	}
	return strings.Join(out, "\n")
}

func isNeverContinuation(line, trimmed string, neverIndent int) bool {
	if trimmed == "" || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") || strings.HasPrefix(trimmed, "#") || spawnIsCheckboxLine(trimmed) {
		return false
	}
	if loc := kickoffHeaderRe.FindStringIndex(trimmed); loc != nil && loc[0] == 0 {
		return false
	}
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
		return true
	}
	return leadingSpaces(line) > neverIndent
}

func stripLineNever(line string) (string, bool) {
	for {
		loc := neverClauseRe.FindStringIndex(line)
		if loc == nil {
			return line, false
		}
		neverStart := loc[1] - len("Never:")
		after := line[loc[1]:]
		if cut := neverClauseResume(after); cut >= 0 {
			line = line[:neverStart] + " " + after[cut:]
			continue
		}
		standalone := strings.TrimSpace(line[:neverStart]) == "" && strings.TrimSpace(after) == ""
		return line[:neverStart], standalone
	}
}

func neverClauseResume(after string) int {
	cut := -1
	if h := kickoffHeaderRe.FindStringIndex(after); h != nil {
		cut = h[0]
	}
	if s := neverSentenceEnd(after); s >= 0 && (cut < 0 || s < cut) {
		cut = s
	}
	return cut
}

func neverSentenceEnd(s string) int {
	for i := 0; i < len(s)-1; i++ {
		if s[i] != '.' && s[i] != '!' && s[i] != '?' {
			continue
		}
		if s[i+1] != ' ' && s[i+1] != '\t' {
			continue
		}
		if strings.TrimSpace(s[i+1:]) != "" {
			return i + 1
		}
	}
	return -1
}

func leadingSpaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " \t"))
}

func checkKickoffTags(ctx context.Context, top, unquoted string) error {
	matches := tagDirectiveRe.FindAllStringSubmatch(unquoted, -1)
	if len(matches) == 0 {
		return nil
	}
	out, err := gitBytes(ctx, top, "tag", "--list")
	if err != nil {
		return err
	}
	tags := parseTagSet(out)
	for _, m := range matches {
		if existing, ok := matchExistingTag(tags, m[1]); ok {
			return refusef("kickoff schedules already-existing git tag %s (verify with live `git tag`)", existing)
		}
	}
	return nil
}

func parseTagSet(out []byte) map[string]string {
	tags := map[string]string{}
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		t := strings.TrimSpace(string(line))
		if t == "" {
			continue
		}
		tags[t] = t
		low := strings.ToLower(t)
		if _, exists := tags[low]; !exists {
			tags[low] = t
		}
	}
	return tags
}

func matchExistingTag(tags map[string]string, tag string) (string, bool) {
	if existing, ok := tags[tag]; ok {
		return existing, true
	}
	if existing, ok := tags[strings.ToLower(tag)]; ok {
		return existing, true
	}
	return "", false
}

func currentCloseDate(nowFn func() time.Time) string {
	if nowFn == nil {
		nowFn = time.Now
	}
	return nowFn().Format("2006-01-02")
}

func checkKickoffEarliestDate(nonNever, today string) error {
	for _, m := range earliestDateRe.FindAllStringSubmatch(nonNever, -1) {
		date := m[1]
		if !isValidISODate(date) {
			continue
		}
		if date > today {
			return refusef("kickoff schedules work before earliest date %s (today is %s)", date, today)
		}
	}
	return nil
}

func isValidISODate(date string) bool {
	_, err := time.Parse("2006-01-02", date)
	return err == nil
}

func checkOpenPlansEarliest(home, top, nonNever, today string) error {
	if !spawnPlanIDRe.MatchString(nonNever) {
		return nil
	}
	plans, err := spawnGuardablePlans(home, top)
	if err != nil {
		return refusef("cannot inspect referenced plan in brain.db: %v", err)
	}
	for _, r := range plans {
		if !containsPlanID(nonNever, r.ID) {
			continue
		}
		if err := matchOpenPlanPhaseBoxes(r, nonNever, today); err != nil {
			return err
		}
	}
	return nil
}

func matchOpenPlanPhaseBoxes(r brain.Record, nonNever, today string) error {
	phaseID := ""
	for _, trimmed := range spawnNonFenceLines(r.Body) {
		if next, changed := matchOpenPlanPhaseHeading(trimmed); changed {
			phaseID = next
			continue
		}
		if err := matchOpenPlanBoxEarliest(r.ID, phaseID, trimmed, nonNever, today); err != nil {
			return err
		}
	}
	return nil
}

func matchOpenPlanPhaseHeading(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "### Phase ") {
		return parsePhaseLabel(strings.TrimPrefix(trimmed, "### ")), true
	}
	if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ") {
		return "", true
	}
	return "", false
}

func matchOpenPlanBoxEarliest(planID, phaseID, trimmed, nonNever, today string) error {
	if !strings.HasPrefix(trimmed, "- [ ] ") && !strings.HasPrefix(trimmed, "* [ ] ") {
		return nil
	}
	boxText := strings.TrimSpace(trimmed[len("- [ ] "):])
	date := futurePlanEarliestDate(boxText, today)
	if date == "" || !kickoffTargetsPhaseOrBox(nonNever, phaseID, boxText) {
		return nil
	}
	phaseName := phaseID
	if phaseName == "" {
		phaseName = "open task"
	}
	return refusef("kickoff schedules %s (%s) before earliest date %s (today is %s)", planID, phaseName, date, today)
}

func futurePlanEarliestDate(boxText, today string) string {
	for _, m := range earliestDateRe.FindAllStringSubmatch(boxText, -1) {
		if isValidISODate(m[1]) && m[1] > today {
			return m[1]
		}
	}
	return ""
}

func parsePhaseLabel(hdr string) string {
	title := strings.TrimSpace(hdr)
	if idx := strings.LastIndex(title, "("); idx > 0 && strings.HasSuffix(title, ")") {
		inner := strings.TrimSpace(title[idx+1 : len(title)-1])
		if strings.HasPrefix(strings.ToLower(inner), "after:") {
			title = strings.TrimSpace(title[:idx])
		}
	}
	fields := strings.Fields(title)
	if len(fields) >= 2 && strings.EqualFold(fields[0], "phase") {
		if num := strings.TrimRight(fields[1], ":—-"); num != "" {
			return "Phase " + num
		}
	}
	return title
}

func containsPlanID(text, id string) bool {
	if id == "" {
		return false
	}
	for start := 0; start < len(text); {
		idx := strings.Index(text[start:], id)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(id)
		leftOK := pos == 0 || (!isPlanIDChar(text[pos-1]) && text[pos-1] != '.')
		dotExt := end+1 < len(text) && text[end] == '.' && isPlanIDAlnum(text[end+1])
		rightOK := end == len(text) || (!isPlanIDChar(text[end]) && !dotExt)
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func isPlanIDAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isPlanIDChar(b byte) bool { return isPlanIDAlnum(b) || b == '-' || b == '_' }

func isWordByte(b byte) bool { return isPlanIDAlnum(b) || b == '_' }

func kickoffTargetsPhaseOrBox(nonNever, phaseID, boxText string) bool {
	if phaseID != "" && containsTokenBoundary(nonNever, phaseID) {
		return true
	}
	lowKickoff := strings.ToLower(nonNever)
	if boxText != "" && strings.Contains(lowKickoff, strings.ToLower(boxText)) {
		return true
	}
	core := stripBoxMetadata(boxText)
	if core == "" {
		return false
	}
	if len(core) >= 6 && strings.Contains(lowKickoff, strings.ToLower(core)) {
		return true
	}
	return containsTokenBoundary(nonNever, core)
}

func containsTokenBoundary(text, tok string) bool {
	lowText, lowTok := strings.ToLower(text), strings.ToLower(tok)
	if lowTok == "" {
		return false
	}
	for start := 0; start < len(lowText); {
		idx := strings.Index(lowText[start:], lowTok)
		if idx < 0 {
			return false
		}
		pos, end := start+idx, start+idx+len(lowTok)
		if (pos == 0 || !isWordByte(lowText[pos-1])) && (end == len(lowText) || !isWordByte(lowText[end])) {
			return true
		}
		start = pos + 1
	}
	return false
}

func stripBoxMetadata(boxText string) string {
	s := boxText
	for _, sep := range []string{" — verify:", " — expect:", " — docs:", " -- verify:", " -- expect:", " -- docs:"} {
		if idx := strings.Index(strings.ToLower(s), sep); idx >= 0 {
			s = s[:idx]
		}
	}
	s = boxEarliestRe.ReplaceAllString(s, "")
	return strings.TrimSpace(strings.TrimRight(s, "—-;:,"))
}
