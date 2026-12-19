package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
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
	nonNever := stripNeverClauses(kickoff)
	if reason := spawnHumanOrReleaseReason(nonNever); reason != "" {
		return "kickoff targets " + reason
	}
	ids := spawnPlanIDRe.FindAllString(nonNever, -1)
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
		if reason := spawnHumanOrReleaseReason(stripNeverClauses(prose)); reason != "" {
			return fmt.Sprintf("referenced open plan %s next open phase targets %s", p.ID, reason)
		}
		if spawnReleaseDirectiveRe.MatchString(fenced) {
			return fmt.Sprintf("referenced open plan %s next open phase targets /fyr-release or git tag", p.ID)
		}
	}
	return ""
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
	var out []string
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceLen > 0 {
			if spawnIsFenceClose(trimmed, fenceChar, fenceLen) {
				fenceLen = 0
			}
			continue
		}
		if ch, n := kickoffFenceRun(trimmed); n >= 3 {
			fenceChar, fenceLen = ch, n
			continue
		}
		out = append(out, trimmed)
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
	inH3, hasOpen      bool
	h2SawChecked       bool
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
		s.inH3, s.h2SawChecked = false, false
		return false
	}
	if s.h2SawChecked {
		s.h2Prose, s.h2Fenced = nil, nil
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
		if !s.inH3 {
			s.h2SawChecked = true
		}
		return
	}
	s.appendLine(trimmed, false)
}

func (s *spawnPhaseScan) step(trimmed string) bool {
	if s.fenceLen > 0 {
		if spawnIsFenceClose(trimmed, s.fenceChar, s.fenceLen) {
			s.fenceLen, s.fenceExec = 0, false
			return false
		}
		if s.fenceExec {
			s.appendLine(trimmed, true)
		}
		return false
	}
	if ch, n := kickoffFenceRun(trimmed); n >= 3 {
		s.fenceChar, s.fenceLen, s.fenceExec = ch, n, spawnFenceIsExec(trimmed, n)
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
