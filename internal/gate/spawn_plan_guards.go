package gate

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
)

const spawnStopBeforeMaxBytes = 120

var (
	spawnNegReleaseClauseRe = regexp.MustCompile(
		`(?i)\b(?:never|do[ \t]+not|don't)[ \t]+(?:auto-?spawn|spawn|run|execute|invoke|trigger|call)[ \t]+` +
			"`?" + `/fyr-release(?:[ \t]+v(?:\d+(?:\.\d+)*|[xX]\.[yY]\.[zZ]))?` + "`?",
	)
	spawnStopBeforeClauseRe = regexp.MustCompile(
		`(?i)\bstop(?:ping)?[ \t]+before\b(?:[^.;!?\r\n(),\[\]|—–/&+=>]|\.[0-9]+)+`,
	)
	spawnStopBeforeAllowRe = regexp.MustCompile(
		`(?i)^stop(?:ping)?[ \t]+before[ \t]+` +
			`(?:(?:the|any|final|next|human|operator|manual|phase|stage|wave|step|release|cutover|deploy|deployment|gate|signoff|v\d+(?:\.\d+)*|[a-z]?\d+[a-z]?(?:\.\d+[a-z]?)*)[ \t]+){0,6}` +
			"`?" + `who[ \t]*:[ \t]*user` + "`?" +
			`(?:[ \t]+(?:release|step|phase|stage|wave|gate|cutover|deploy|deployment|signoff|review|handoff|task|box|item|work|approval|check|only)){0,4}[ \t]*$`,
	)
	spawnStopBeforeForbidRe = regexp.MustCompile(
		`(?i)\b(?:verify|expect|docs)\s*:|\b(?:run|execute|invoke|trigger|call|cut|ship|approve|complete|perform|do|apply|deploy|push|tag|proceed|continue|finish|merge|publish|promote|start|handle|begin|and|then|plus|also|sign[ \t]+off)\b`,
	)
)

func spawnHumanOrReleaseReason(text string) string {
	switch {
	case spawnReleaseDirectiveRe.MatchString(text):
		return "/fyr-release or git tag"
	case spawnWhoUserRe.MatchString(text):
		return "who: user"
	case spawnOpenRowRe.MatchString(text):
		return "Open: human-decision row"
	default:
		return ""
	}
}

func spawnIsDecisionOrOpenSection(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "## ") {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")))
	return strings.HasPrefix(h, "decision") || strings.HasPrefix(h, "open")
}

func spawnPlanUnresolvedOpenRow(body string) bool {
	inDecisionSection := false
	for _, line := range spawnNonFenceLines(body) {
		if strings.HasPrefix(line, "## ") {
			inDecisionSection = spawnIsDecisionOrOpenSection(line)
			continue
		}
		if inDecisionSection && spawnOpenRowRe.MatchString(stripNeverClauses(line)) {
			return true
		}
	}
	return false
}

func spawnCheckHumanOrReleaseGuard(home, topRoot, kickoff string) string {
	prose, fenced := spawnSplitFences(kickoff)
	if reason := spawnHumanOrReleaseReason(fenced); reason != "" {
		return "kickoff targets " + reason
	}
	nonNever := stripNeverClauses(prose)
	if reason := spawnHumanOrReleaseReason(stripNegativeGuardCaveats(nonNever)); reason != "" {
		return "kickoff targets " + reason
	}
	ids := spawnPlanIDRe.FindAllString(nonNever+"\n"+fenced, -1)
	if len(ids) == 0 {
		return ""
	}
	plans, err := spawnGuardablePlans(home, topRoot)
	if err != nil {
		return fmt.Sprintf("cannot inspect referenced plan in brain.db: %v", err)
	}
	return spawnCheckReferencedPlans(plans, ids)
}

func spawnCheckReferencedPlans(plans []brain.Record, ids []string) string {
	for _, p := range plans {
		if !slices.Contains(ids, p.ID) {
			continue
		}
		if spawnPlanUnresolvedOpenRow(p.Body) {
			return fmt.Sprintf("referenced open plan %s has Open: human-decision row", p.ID)
		}
		prose, fenced := spawnNextOpenPlanPhase(p.Body)
		if reason := spawnHumanOrReleaseReason(stripNegativeGuardCaveats(stripNeverClauses(prose))); reason != "" {
			return fmt.Sprintf("referenced open plan %s next open phase targets %s", p.ID, reason)
		}
		if reason := spawnHumanOrReleaseReason(fenced); reason != "" {
			return fmt.Sprintf("referenced open plan %s next open phase targets %s", p.ID, reason)
		}
	}
	return ""
}

func stripNegativeGuardCaveats(prose string) string {
	return stripStopBeforeClauses(stripNegReleaseClauses(prose))
}

func stripNegReleaseClauses(s string) string {
	locs := spawnNegReleaseClauseRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		if !spawnNegClauseBoundaryOK(s, loc[0], loc[1]) {
			continue
		}
		b.WriteString(s[prev:loc[0]])
		b.WriteByte(' ')
		prev = loc[1]
	}
	if prev == 0 {
		return s
	}
	b.WriteString(s[prev:])
	return b.String()
}

func stripStopBeforeClauses(s string) string {
	locs := spawnStopBeforeClauseRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		end := loc[1]
		clause := s[loc[0]:end]
		if cut := spawnStopBeforeCutoff(clause); cut >= 0 {
			end = loc[0] + cut
		}
		if !spawnCanStripStopBefore(s[:loc[0]], s[loc[0]:end]) {
			continue
		}
		b.WriteString(s[prev:loc[0]])
		b.WriteByte(' ')
		prev = end
	}
	if prev == 0 {
		return s
	}
	b.WriteString(s[prev:])
	return b.String()
}

func spawnNegativePrefixOK(prefix string) bool {
	if prefix == "" {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(prefix)
	return strings.ContainsRune(" \t\n([;,:.—–", prev) && !spawnPrecededByNegation(prefix)
}

func spawnNegClauseBoundaryOK(s string, start, end int) bool {
	if !spawnNegativePrefixOK(s[:start]) {
		return false
	}
	if end < len(s) && s[end-1] != '`' {
		next, _ := utf8.DecodeRuneInString(s[end:])
		if spawnIsReleaseTokenTail(next) {
			return false
		}
	}
	return true
}

func spawnStopBeforeCutoff(clause string) int {
	cut := spawnMinCut(strings.Index(clause, "--"), strings.Index(clause, "->"))
	cut = spawnMinCut(cut, spawnStopBeforeDashCut(clause))
	return spawnMinCut(cut, spawnStopBeforeColonCut(clause))
}

func spawnMinCut(a, b int) int {
	if a < 0 {
		return b
	}
	if b >= 0 && b < a {
		return b
	}
	return a
}

func spawnStopBeforeDashCut(clause string) int {
	for i := 0; i+1 < len(clause); i++ {
		if (clause[i] == ' ' || clause[i] == '\t') && clause[i+1] == '-' {
			return i
		}
	}
	return -1
}

func spawnStopBeforeColonCut(clause string) int {
	seenWho := false
	for i := 0; i < len(clause); i++ {
		if clause[i] != ':' {
			continue
		}
		head := strings.ToLower(strings.TrimRight(clause[:i], " \t"))
		if !seenWho && (head == "who" || (strings.HasSuffix(head, "who") && !isWordByte(head[len(head)-4]))) {
			seenWho = true
			continue
		}
		return i
	}
	return -1
}

func spawnPrecededByNegation(prefix string) bool {
	trimmed := strings.TrimRight(prefix, " \t\r\n([:,—–*_`\"'\u201c\u201d\u2018\u2019")
	if trimmed == "" || len(trimmed) == len(prefix) {
		return false
	}
	if idx := strings.LastIndexAny(trimmed, ".;!?\n"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[idx+1:])
	}
	words := strings.Fields(strings.ToLower(trimmed))
	start := max(len(words)-3, 0)
	for _, w := range words[start:] {
		if spawnIsNegationWord(strings.Trim(w, "()[]:,—–*_`\"'\u201c\u201d\u2018\u2019")) {
			return true
		}
	}
	return false
}

func spawnIsNegationWord(w string) bool {
	if strings.HasSuffix(w, "n't") || strings.HasSuffix(w, "n\u2019t") {
		return true
	}
	switch w {
	case "not", "never", "without", "no", "cannot":
		return true
	default:
		return false
	}
}

func spawnIsReleaseTokenTail(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '/' || r == '-'
}

func spawnCanStripStopBefore(prefix, clause string) bool {
	if len(clause) > spawnStopBeforeMaxBytes || !spawnWhoUserRe.MatchString(clause) || !spawnNegativePrefixOK(prefix) {
		return false
	}
	if spawnReleaseDirectiveRe.MatchString(clause) || spawnOpenRowRe.MatchString(clause) {
		return false
	}
	if !spawnStopBeforeAllowRe.MatchString(clause) {
		return false
	}
	return !spawnStopBeforeForbidRe.MatchString(clause)
}

func spawnGuardablePlans(home, topRoot string) ([]brain.Record, error) {
	recs, ok, err := brain.ReadScope(home, topRoot)
	if err != nil || !ok {
		return nil, err
	}
	var plans []brain.Record
	for _, r := range recs {
		if r.Kind == "plan" && (r.Status == "open" || spawnHasUnclosedFence(r.Body)) {
			plans = append(plans, r)
		}
	}
	slices.SortFunc(plans, func(a, b brain.Record) int { return strings.Compare(a.ID, b.ID) })
	return plans, nil
}

func spawnOpenPlans(home, topRoot string) ([]brain.Record, error) {
	recs, ok, err := brain.ReadScope(home, topRoot)
	if err != nil || !ok {
		return nil, err
	}
	var plans []brain.Record
	for _, r := range recs {
		if r.Kind == "plan" && r.Status == "open" {
			plans = append(plans, r)
		}
	}
	slices.SortFunc(plans, func(a, b brain.Record) int { return strings.Compare(a.ID, b.ID) })
	return plans, nil
}
