package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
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
		`(?i)\bstop(?:ping)?[ \t]+before\b(?:[^.;!?\n(),\[\]|—–]|\.[0-9]+)+`,
	)
	spawnStopBeforeForbidRe = regexp.MustCompile(
		`(?i)\b(?:verify|expect|docs)\s*:|\b(?:run|execute|invoke|trigger|call|cut|ship|approve|complete|perform|do|apply|deploy|push|tag)\b`,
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
	plans, err := spawnOpenPlans(home, topRoot)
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

func spawnIsFenceOpen(trimmed string) (byte, int, bool) {
	ch, n := kickoffFenceRun(trimmed)
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func spawnSplitFences(text string) (prose, fenced string) {
	var proseLines, fencedLines []string
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceLen > 0 {
			if spawnIsFenceClose(trimmed, fenceChar, fenceLen) {
				fenceLen = 0
				proseLines = append(proseLines, "")
				continue
			}
			fencedLines = append(fencedLines, line)
			continue
		}
		if ch, n, ok := spawnIsFenceOpen(trimmed); ok {
			fenceChar, fenceLen = ch, n
			proseLines = append(proseLines, "")
			if info := strings.TrimSpace(trimmed[n:]); info != "" {
				fencedLines = append(fencedLines, info)
			}
			continue
		}
		proseLines = append(proseLines, line)
	}
	return strings.Join(proseLines, "\n"), strings.Join(fencedLines, "\n")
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
	cut := spawnMinCut(strings.Index(clause, "--"), spawnStopBeforeDashCut(clause))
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
	for i := 0; i < len(clause); i++ {
		if clause[i] != ':' {
			continue
		}
		head := strings.ToLower(strings.TrimRight(clause[:i], " \t"))
		if head == "who" || (strings.HasSuffix(head, "who") && !isWordByte(head[len(head)-4])) {
			continue
		}
		return i
	}
	return -1
}

func spawnPrecededByNegation(prefix string) bool {
	trimmed := strings.TrimRight(prefix, " \t\r\n")
	if trimmed == "" || len(trimmed) == len(prefix) {
		return false
	}
	low := strings.ToLower(trimmed)
	if strings.HasSuffix(low, "n't") || strings.HasSuffix(low, "n\u2019t") {
		return true
	}
	for _, neg := range []string{"not", "never", "without", "no", "cannot"} {
		if low == neg || (strings.HasSuffix(low, neg) && !isWordByte(low[len(low)-len(neg)-1])) {
			return true
		}
	}
	return false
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
	return !spawnStopBeforeForbidRe.MatchString(clause)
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

func spawnPlanCheckboxDigest(home, topRoot string) string {
	plans, _ := spawnOpenPlans(home, topRoot)
	if len(plans) == 0 {
		return "none"
	}
	h := sha256.New()
	for _, p := range plans {
		for _, t := range spawnNonFenceLines(p.Body) {
			if spawnIsCheckboxLine(t) {
				_, _ = io.WriteString(h, p.ID+"|"+t+"\n")
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func spawnNonFenceLines(body string) []string {
	var out, pending []string
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceLen > 0 {
			if spawnIsFenceClose(trimmed, fenceChar, fenceLen) {
				fenceLen, pending = 0, nil
			} else {
				pending = append(pending, trimmed)
			}
			continue
		}
		if ch, n, ok := spawnIsFenceOpen(trimmed); ok {
			fenceChar, fenceLen = ch, n
			continue
		}
		out = append(out, trimmed)
	}
	if fenceLen > 0 && len(pending) > 0 {
		out = append(out, pending...)
	}
	return out
}

func spawnIsFenceClose(trimmed string, fenceChar byte, fenceLen int) bool {
	ch, n := kickoffFenceRun(trimmed)
	return ch == fenceChar && n >= fenceLen && strings.TrimLeft(trimmed, string(fenceChar)) == ""
}

func spawnIsCheckboxLine(trimmed string) bool {
	return len(trimmed) >= 6 && (trimmed[0] == '-' || trimmed[0] == '*') && trimmed[1:3] == " [" && trimmed[4:6] == "] " && strings.ContainsRune(" xX-", rune(trimmed[3]))
}

func spawnHeadingLevel(trimmed string) int {
	if strings.HasPrefix(trimmed, "### ") {
		return 3
	}
	if strings.HasPrefix(trimmed, "## ") {
		return 2
	}
	return 0
}

func spawnFenceIsExec(trimmed string, fenceLen int) bool {
	lang := strings.ToLower(strings.TrimSpace(trimmed[fenceLen:]))
	if i := strings.IndexAny(lang, " \t"); i >= 0 {
		lang = lang[:i]
	}
	switch lang {
	case "", "sh", "bash", "zsh", "shell", "console":
		return true
	default:
		return false
	}
}

type spawnPhaseScan struct {
	h2Prose, h3Prose   []string
	h2Fenced, h3Fenced []string
	pendingNonExec     []string
	inH3, hasOpen      bool
	openLevel          int
	fenceChar          byte
	fenceLen           int
	fenceExec          bool
}

func (s *spawnPhaseScan) appendLine(trimmed string, isFence bool) {
	if isFence {
		if s.inH3 {
			s.h3Fenced = append(s.h3Fenced, trimmed)
		} else {
			s.h2Fenced = append(s.h2Fenced, trimmed)
		}
		return
	}
	if s.inH3 {
		s.h3Prose = append(s.h3Prose, trimmed)
	} else {
		s.h2Prose = append(s.h2Prose, trimmed)
	}
}

func (s *spawnPhaseScan) onHeading(lvl int, trimmed string) bool {
	if s.hasOpen && lvl <= s.openLevel {
		return true
	}
	if s.hasOpen {
		s.appendLine(trimmed, false)
		return false
	}
	if lvl == 2 {
		s.h2Prose, s.h2Fenced = []string{trimmed}, nil
		s.h3Prose, s.h3Fenced = nil, nil
		s.inH3 = false
		return false
	}
	s.h3Prose, s.h3Fenced = []string{trimmed}, nil
	s.inH3 = true
	return false
}

func (s *spawnPhaseScan) onLine(trimmed string) {
	if strings.HasPrefix(trimmed, "- [ ] ") || strings.HasPrefix(trimmed, "* [ ] ") {
		if !s.hasOpen {
			s.hasOpen = true
			s.openLevel = 2
			if s.inH3 {
				s.openLevel = 3
			}
		}
		s.appendLine(trimmed, false)
		return
	}
	if spawnIsCheckboxLine(trimmed) {
		return
	}
	s.appendLine(trimmed, false)
}

func (s *spawnPhaseScan) step(trimmed string) bool {
	if s.fenceLen > 0 {
		if spawnIsFenceClose(trimmed, s.fenceChar, s.fenceLen) {
			s.fenceLen, s.fenceExec, s.pendingNonExec = 0, false, nil
			s.appendLine("", false)
			return false
		}
		if s.fenceExec {
			s.appendLine(trimmed, true)
		} else {
			s.pendingNonExec = append(s.pendingNonExec, trimmed)
		}
		return false
	}
	if ch, n, ok := spawnIsFenceOpen(trimmed); ok {
		s.fenceChar, s.fenceLen, s.fenceExec = ch, n, spawnFenceIsExec(trimmed, n)
		s.appendLine("", false)
		if info := strings.TrimSpace(trimmed[n:]); info != "" {
			s.appendLine(info, true)
		}
		return false
	}
	if lvl := spawnHeadingLevel(trimmed); lvl > 0 {
		return s.onHeading(lvl, trimmed)
	}
	s.onLine(trimmed)
	return false
}

func (s *spawnPhaseScan) result() (string, string) {
	if !s.hasOpen {
		return "", ""
	}
	if s.fenceLen > 0 && len(s.pendingNonExec) > 0 {
		for _, ln := range s.pendingNonExec {
			s.appendLine(ln, true)
		}
		s.pendingNonExec = nil
	}
	prose := append(append([]string{}, s.h2Prose...), s.h3Prose...)
	fenced := append(append([]string{}, s.h2Fenced...), s.h3Fenced...)
	return strings.Join(prose, "\n"), strings.Join(fenced, "\n")
}

func spawnNextOpenPlanPhase(body string) (string, string) {
	var st spawnPhaseScan
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if st.step(strings.TrimSpace(raw)) {
			return st.result()
		}
	}
	return st.result()
}
