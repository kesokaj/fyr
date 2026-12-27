package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
)

func spawnNormalizeNewlines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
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

func spawnIsFenceClose(trimmed string, fenceChar byte, fenceLen int) bool {
	ch, n := kickoffFenceRun(trimmed)
	return ch == fenceChar && n >= fenceLen && strings.TrimLeft(trimmed, string(fenceChar)) == ""
}

type spawnFenceState struct {
	ch byte
	n  int
}

// step updates fence state for trimmed and reports whether trimmed is a fence
// delimiter or lies inside an open fenced block.
func (f *spawnFenceState) step(trimmed string) bool {
	if f.n > 0 {
		if spawnIsFenceClose(trimmed, f.ch, f.n) {
			f.n = 0
		}
		return true
	}
	if ch, n, ok := spawnIsFenceOpen(trimmed); ok {
		f.ch, f.n = ch, n
		return true
	}
	return false
}

func spawnSplitFences(text string) (prose, fenced string) {
	var proseLines, fencedLines []string
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(spawnNormalizeNewlines(text), "\n") {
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

func spawnHasUnclosedFence(body string) bool {
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(spawnNormalizeNewlines(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceLen > 0 {
			if spawnIsFenceClose(trimmed, fenceChar, fenceLen) {
				fenceLen = 0
			}
			continue
		}
		if ch, n, ok := spawnIsFenceOpen(trimmed); ok {
			fenceChar, fenceLen = ch, n
		}
	}
	return fenceLen > 0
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
	for _, line := range strings.Split(spawnNormalizeNewlines(body), "\n") {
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
		// Emit an empty separator so skipping checked boxes cannot glue a preceding
		// Never: line onto a later unchecked checkbox.
		s.appendLine("", false)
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
	if !s.hasOpen && s.fenceLen == 0 {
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
	for _, raw := range strings.Split(spawnNormalizeNewlines(body), "\n") {
		if st.step(strings.TrimSpace(raw)) {
			return st.result()
		}
	}
	return st.result()
}
