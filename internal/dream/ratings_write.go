package dream

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/trail"
)

func defaultWriteRatings(home, _ string, rows []metrics.SessionRating) error {
	if len(rows) == 0 {
		return nil
	}
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		return err
	}
	defer s.Close()
	return s.UpsertSessionRatings(rows)
}

func (o Options) persistRatings(root string, ratings []metrics.SessionRating) error {
	if len(ratings) == 0 {
		return nil
	}
	writeRatings := o.WriteRatings
	if writeRatings == nil {
		writeRatings = defaultWriteRatings
	}
	return writeRatings(o.Home, root, ratings)
}

func targetSessionCounts(ratings []metrics.SessionRating) map[string]int {
	seen := map[string]map[string]bool{}
	for _, rt := range ratings {
		if !needsSkillProposal(rt) {
			continue
		}
		target := resolvedSkillTarget(rt.TargetSkill)
		if seen[target] == nil {
			seen[target] = map[string]bool{}
		}
		seen[target][rt.SessionID] = true
	}
	counts := make(map[string]int, len(seen))
	for target, ids := range seen {
		counts[target] = len(ids)
	}
	return counts
}

func needsSkillProposal(r metrics.SessionRating) bool {
	if r.SkillAction != "rewrite-skill" && r.SkillAction != "new-skill" {
		return false
	}
	return hasConcreteEditBody(r.Summary)
}

func collectedTranscriptIDs(inputs []Input) map[string]bool {
	ids := make(map[string]bool)
	for _, in := range inputs {
		if in.Kind != kindTranscript {
			continue
		}
		if id, ok := strings.CutPrefix(in.Label, "antigravity "); ok {
			if id = strings.TrimSpace(id); id != "" {
				ids[id] = true
			}
		}
	}
	return ids
}

func (o Options) validRatings(c Collected, raw []sessionRating, t0 time.Time) []metrics.SessionRating {
	allowed := collectedTranscriptIDs(c.Inputs)
	seen := map[string]bool{}
	var out []metrics.SessionRating
	for _, sr := range raw {
		if r, ok := o.validateRating(c.Root, allowed, sr, t0); ok && !seen[r.SessionID] {
			seen[r.SessionID] = true
			out = append(out, r)
		}
	}
	return out
}

func (o Options) validateRating(root string, allowed map[string]bool, sr sessionRating, t0 time.Time) (metrics.SessionRating, bool) {
	id := strings.TrimSpace(o.line(sr.id()))
	if id == "" || len(id) > 128 || !allowed[id] || strings.ContainsAny(id, `/\ `) || id == "." || id == ".." ||
		strings.ContainsFunc(id, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return metrics.SessionRating{}, false
	}
	if sr.OutcomeScore < 1 || sr.OutcomeScore > 5 || sr.TokenEfficiency < 1 || sr.TokenEfficiency > 5 {
		return metrics.SessionRating{}, false
	}
	pa := strings.ToLower(strings.TrimSpace(o.line(sr.PlanAlignment)))
	switch pa {
	case "matched", "partial", "missed", "no-plan":
	default:
		return metrics.SessionRating{}, false
	}
	sa := strings.ToLower(strings.TrimSpace(o.line(sr.SkillAction)))
	if sa == "" {
		sa = "none"
	}
	switch sa {
	case "none", "rewrite-skill", "new-skill":
	default:
		return metrics.SessionRating{}, false
	}
	ts := cleanTargetSkill(o.line(sr.TargetSkill))
	if len(ts) > 200 {
		return metrics.SessionRating{}, false
	}
	eff := sr.TokenEfficiency
	return metrics.SessionRating{
		SessionID:       id,
		ProjectRoot:     root,
		EvaluatedAt:     t0.UnixMilli(),
		OutcomeScore:    sr.OutcomeScore,
		TokenEfficiency: eff,
		PlanAlignment:   pa,
		SkillAction:     sa,
		TargetSkill:     ts,
		Summary:         strings.TrimSpace(trail.TruncateUTF8(strings.ToValidUTF8(strings.TrimSpace(o.line(sr.Summary)), "\ufffd"), 400)),
	}, true
}

func cleanTargetSkill(s string) string {
	s = strings.TrimSpace(filepath.ToSlash(s))
	if s == "" || strings.HasPrefix(s, "/") || strings.ContainsRune(s, 0) {
		return ""
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return ""
		}
	}
	trailing := strings.HasSuffix(s, "/")
	c := path.Clean(s)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return ""
	}
	if c == "skills" {
		return "skills/"
	}
	if trailing && !strings.HasSuffix(c, "/") {
		c += "/"
	}
	if !strings.HasPrefix(c, "skills/") {
		return ""
	}
	return c
}

func resolvedSkillTarget(raw string) string {
	if c := cleanTargetSkill(raw); c != "" {
		return c
	}
	return "skills/"
}

func (o Options) ratingProposal(head string, r metrics.SessionRating, sessionCount int) (brain.Proposal, bool) {
	if r.SkillAction != "rewrite-skill" && r.SkillAction != "new-skill" {
		return brain.Proposal{}, false
	}
	text := strings.TrimSpace(o.clean(r.Summary))
	if !hasConcreteEditBody(text) {
		return brain.Proposal{}, false
	}
	file := resolvedSkillTarget(r.TargetSkill)
	titleTarget := file
	if r.SkillAction == "new-skill" && file == "skills/" {
		titleTarget = "new skill"
	}
	if sessionCount < 1 {
		sessionCount = 1
	}
	title := fmt.Sprintf("Dream, harness — %s (%s)", o.line(titleTarget), o.line(r.SessionID))
	ev := fmt.Sprintf("conversation %s (outcome %d/5, token_efficiency %d/5, plan_alignment %s)",
		o.line(r.SessionID), r.OutcomeScore, r.TokenEfficiency, o.line(r.PlanAlignment))
	body := head + fmt.Sprintf("Target: harness   Kind: skill   File: %s\nSessions: %d\n\n%s\n\nEvidence: %s\n",
		o.line(file), sessionCount, indent(text), ev)
	return brain.Proposal{Title: title, Body: body}, true
}

const (
	minConcreteEditWords = 6
	minConcreteEditChars = 36
	minLabeledEditWords  = 5
	minLabeledEditChars  = 28
)

var concreteEditLabels = []string{
	"recommendedaction:", "recommended action:",
	"edit:", "diff:", "patch:", "change:", "fix:", "replace:",
	"add:", "remove:", "update:", "rewrite:", "create:",
	"insert:", "append:", "action:",
}

var concreteEditVerbs = map[string]bool{
	"add": true, "append": true, "insert": true, "include": true,
	"update": true, "edit": true, "modify": true, "revise": true,
	"rewrite": true, "clarify": true, "tighten": true, "expand": true,
	"replace": true, "change": true, "switch": true, "rename": true,
	"remove": true, "delete": true, "drop": true, "prune": true, "trim": true,
	"create": true, "draft": true, "scaffold": true, "document": true,
	"specify": true, "require": true, "enforce": true, "pin": true, "fix": true,
}

func hasConcreteEditBody(summary string) bool {
	clean := stripRedactedPlaceholder(summary)
	if clean == "" {
		return false
	}
	if hasDiffPatchBody(clean) || hasStructuredEditLabel(clean) {
		return true
	}
	for _, clause := range splitEditClauses(clean) {
		if isImperativeEditClause(clause) {
			return true
		}
	}
	return false
}

func stripRedactedPlaceholder(s string) string {
	const prefix = "[redacted by fyr"
	var b strings.Builder
	for i := 0; i < len(s); {
		idx := strings.Index(s[i:], prefix)
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteString(s[i : i+idx])
		end := strings.IndexByte(s[i+idx:], ']')
		if end < 0 {
			b.WriteString(s[i+idx:])
			break
		}
		b.WriteByte(' ')
		i += idx + end + 1
	}
	return strings.TrimSpace(b.String())
}

func hasDiffPatchBody(s string) bool {
	if !(strings.Contains(s, "@@ ") || (strings.Contains(s, "--- ") && strings.Contains(s, "+++ "))) {
		return false
	}
	return meetsEditSubstance(s, minLabeledEditWords, minLabeledEditChars)
}

func hasStructuredEditLabel(s string) bool {
	low := strings.ToLower(s)
	for _, label := range concreteEditLabels {
		for off := 0; off <= len(low)-len(label); {
			idx := strings.Index(low[off:], label)
			if idx < 0 {
				break
			}
			start := off + idx
			if start == 0 || !isSessionTokenRune(lastRune(low[:start])) {
				rest := strings.TrimSpace(low[start+len(label):])
				if meetsEditSubstance(rest, minLabeledEditWords, minLabeledEditChars) {
					return true
				}
			}
			_, size := utf8.DecodeRuneInString(low[start:])
			off = start + max(size, 1)
		}
	}
	return false
}

func meetsEditSubstance(s string, minWords, minChars int) bool {
	fields := strings.Fields(s)
	if len(fields) < minWords {
		return false
	}
	return len(strings.Join(fields, " ")) >= minChars
}

func splitEditClauses(s string) []string {
	norm := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	var out []string
	for _, line := range strings.Split(norm, "\n") {
		for _, semi := range strings.Split(line, ";") {
			out = append(out, splitSentences(semi)...)
		}
	}
	return out
}

func splitSentences(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s)-1; i++ {
		if s[i] == '.' && s[i+1] == ' ' && (i == 0 || s[i-1] != '.') {
			if part := strings.TrimSpace(s[start : i+1]); part != "" {
				out = append(out, part)
			}
			start = i + 2
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func isImperativeEditClause(clause string) bool {
	c := stripScopePrefix(stripLeadingListPrefix(strings.TrimSpace(clause)))
	fields := strings.Fields(c)
	if len(fields) < minConcreteEditWords {
		return false
	}
	first := strings.ToLower(strings.TrimRight(fields[0], ",:"))
	if !concreteEditVerbs[first] {
		return false
	}
	return len(strings.Join(fields, " ")) >= minConcreteEditChars
}

func stripLeadingListPrefix(s string) string {
	s = strings.TrimLeft(s, "# \t")
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") {
		return strings.TrimSpace(s[2:])
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		return strings.TrimSpace(s[i+2:])
	}
	return s
}

func stripScopePrefix(s string) string {
	low := strings.ToLower(s)
	if !strings.HasPrefix(low, "in ") && !strings.HasPrefix(low, "for ") {
		return s
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 || comma > 80 || len(strings.Fields(s[:comma])) > 4 {
		return s
	}
	return strings.TrimSpace(s[comma+1:])
}

func explicitProposalsCiteSession(props []proposal, sessionID string) bool {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return false
	}
	shortUUID := uuidPrefix8(id)
	for _, p := range props {
		if p.Target != "harness" {
			continue
		}
		if proposalCitesSession(p, id, shortUUID) {
			return true
		}
	}
	return false
}

func proposalCitesSession(p proposal, id, shortUUID string) bool {
	for _, field := range []string{p.Evidence, p.Text, p.Title, p.RecommendedAction} {
		if containsSessionToken(field, id) {
			return true
		}
		if shortUUID != "" && containsSessionToken(field, shortUUID) {
			return true
		}
	}
	return false
}

func uuidPrefix8(id string) string {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return ""
	}
	for i := 0; i < len(id); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return ""
		}
	}
	return id[:8]
}

func containsSessionToken(text, tok string) bool {
	if text == "" || tok == "" {
		return false
	}
	lowText := strings.ToLower(text)
	lowTok := strings.ToLower(tok)
	for off := 0; off <= len(lowText)-len(lowTok); {
		idx := strings.Index(lowText[off:], lowTok)
		if idx < 0 {
			return false
		}
		start := off + idx
		end := start + len(lowTok)
		prevOK := start == 0 || !isSessionTokenRune(lastRune(lowText[:start]))
		nextOK := end == len(lowText) || !isSessionTokenRune(firstRune(lowText[end:]))
		if prevOK && nextOK {
			return true
		}
		_, size := utf8.DecodeRuneInString(lowText[start:])
		off = start + max(size, 1)
	}
	return false
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func isSessionTokenRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}
