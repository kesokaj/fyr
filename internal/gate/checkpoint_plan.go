package gate

import "strings"

type checkpointPhaseInfo struct {
	id, heading string
	deps        []string
	firstBox    string
	openCount   int
}

type checkpointPhaseScan struct {
	phases             []checkpointPhaseInfo
	curHeading, fbHead string
	fbBox              string
	fence              spawnFenceState
	pendingFence       []string
	inPhase            bool
}

// ExtractActivePhaseAndBox extracts the heading of the first ready open phase and its
// first unchecked task box (falling back to the first open box in body).
func ExtractActivePhaseAndBox(body string) (phaseHeading, nextBox string) {
	return checkpointExtractPhaseAndBox(body)
}

func checkpointExtractPhaseAndBox(body string) (phaseHeading, nextBox string) {
	var st checkpointPhaseScan
	for _, raw := range strings.Split(spawnNormalizeNewlines(body), "\n") {
		checkpointScanLine(&st, raw)
	}
	st.flushUnclosedFence()
	if p, b, ok := checkpointPickReadyPhase(st.phases); ok {
		return p, b
	}
	return st.fbHead, st.fbBox
}

func checkpointScanLine(st *checkpointPhaseScan, raw string) {
	t := strings.TrimSpace(raw)
	wasOpen := st.fence.n > 0
	if st.fence.step(t) {
		if wasOpen && st.fence.n == 0 {
			st.pendingFence = nil
		} else if wasOpen {
			st.pendingFence = append(st.pendingFence, t)
		}
		return
	}
	checkpointScanNonFenceLine(st, t)
}

func (st *checkpointPhaseScan) flushUnclosedFence() {
	if st.fence.n == 0 || len(st.pendingFence) == 0 {
		return
	}
	pending := st.pendingFence
	st.fence = spawnFenceState{}
	st.pendingFence = nil
	for _, line := range pending {
		checkpointScanNonFenceLine(st, line)
	}
}

func checkpointScanNonFenceLine(st *checkpointPhaseScan, t string) {
	if h, isHdr := checkpointParseHeading(t); isHdr {
		st.curHeading = h
		checkpointAddPhaseHeading(st, h)
		return
	}
	if box, isBox := checkpointParseOpenBox(t); isBox {
		checkpointRecordOpenBox(st, box)
	}
}

func checkpointAddPhaseHeading(st *checkpointPhaseScan, h string) {
	if !checkpointIsPhaseHeading(h) {
		st.inPhase = false
		return
	}
	st.inPhase = true
	prevID := ""
	if n := len(st.phases); n > 0 {
		prevID = st.phases[n-1].id
	}
	st.phases = append(st.phases, checkpointNewPhaseInfo(h, prevID))
}

func checkpointRecordOpenBox(st *checkpointPhaseScan, box string) {
	if st.fbBox == "" {
		st.fbHead, st.fbBox = st.curHeading, box
	}
	if st.inPhase && len(st.phases) > 0 {
		p := &st.phases[len(st.phases)-1]
		p.openCount++
		if p.firstBox == "" {
			p.firstBox = box
		}
	}
}

func checkpointParseHeading(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "### ") {
		return strings.TrimSpace(trimmed[4:]), true
	}
	if strings.HasPrefix(trimmed, "## ") {
		return strings.TrimSpace(trimmed[3:]), true
	}
	return "", false
}

func checkpointIsPhaseHeading(heading string) bool {
	return len(heading) >= 6 && strings.EqualFold(heading[:6], "phase ")
}

func checkpointParseOpenBox(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "- [ ] ") || strings.HasPrefix(trimmed, "* [ ] ") {
		return checkpointCollapseSpace(trimmed[6:]), true
	}
	return "", false
}

func checkpointNewPhaseInfo(heading, prevID string) checkpointPhaseInfo {
	clean, deps, hasAfter := checkpointStripAfterSuffix(heading)
	if !hasAfter && prevID != "" {
		deps = []string{prevID}
	}
	return checkpointPhaseInfo{id: checkpointNormPhaseID(clean), heading: clean, deps: deps}
}

func checkpointStripAfterSuffix(heading string) (clean string, deps []string, hasAfter bool) {
	clean = strings.TrimSpace(heading)
	if idx := strings.LastIndex(clean, "("); idx > 0 && strings.HasSuffix(clean, ")") {
		inner := strings.TrimSpace(clean[idx+1 : len(clean)-1])
		if len(inner) >= 6 && strings.EqualFold(inner[:6], "after:") {
			clean = strings.TrimSpace(clean[:idx])
			hasAfter = true
			for _, part := range strings.Split(inner[6:], ",") {
				if d := checkpointNormPhaseID(part); d != "" {
					deps = append(deps, d)
				}
			}
		}
	}
	return clean, deps, hasAfter
}

func checkpointNormPhaseID(s string) string {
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

func checkpointPickReadyPhase(phases []checkpointPhaseInfo) (string, string, bool) {
	done := map[string]bool{}
	for _, p := range phases {
		done[p.id] = p.openCount == 0
	}
	for _, p := range phases {
		if p.openCount == 0 || !checkpointPhaseDepsDone(p.deps, done) {
			continue
		}
		return p.heading, p.firstBox, true
	}
	return "", "", false
}

func checkpointPhaseDepsDone(deps []string, done map[string]bool) bool {
	for _, d := range deps {
		if !done[d] {
			return false
		}
	}
	return true
}
