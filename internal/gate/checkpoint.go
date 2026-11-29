package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	checkpointMaxModifiedFiles = 20
	checkpointMaxHotFiles      = 8
	checkpointMaxCmdBytes      = 240
)

// CheckpointSaveOptions configures SaveCheckpoint.
type CheckpointSaveOptions struct {
	Dir       string
	Home      string
	ConvID    string
	PlanID    string
	Base      string
	Next      string
	Decisions []string
	DeadEnds  []string
	Now       func() time.Time
}

// CheckpointResult summarizes a checkpoint save, show, or clear call.
type CheckpointResult struct {
	OK             bool   `json:"ok"`
	Action         string `json:"action"`
	Root           string `json:"root"`
	ConversationID string `json:"conversationId"`
	LedgerPath     string `json:"ledgerPath"`
	Found          bool   `json:"found"`
	Bytes          int    `json:"bytes,omitempty"`
	GenerationID   int    `json:"generationId"`
	Branch         string `json:"branch,omitempty"`
	Head           string `json:"head,omitempty"`
	PlanID         string `json:"planId,omitempty"`
	ActivePhase    string `json:"activePhase,omitempty"`
	NextBox        string `json:"nextBox,omitempty"`
	VerifyStatus   string `json:"verifyStatus,omitempty"`
	CompactCommand string `json:"compactCommand,omitempty"`
	Content        string `json:"content,omitempty"`
}

// SaveCheckpoint harvests git, open plan, verify stamp, and read_ledger state,
// redacts all text fields, writes the <= 2048 B compact ledger atomically,
// stamps planned_compact_gen in search.db, and returns the /compact command.
func SaveCheckpoint(opts CheckpointSaveOptions) (CheckpointResult, error) {
	if err := checkpointValidateConvID(opts.ConvID); err != nil {
		return CheckpointResult{}, err
	}
	_, top, err := trail.Roots(checkpointDefaultDir(opts.Dir))
	if err != nil {
		return CheckpointResult{}, refusef("resolve checkout root: %v", err)
	}
	if err := checkpointWrapScratchErr(trail.CheckScratchNoSymlinks(top)); err != nil {
		return CheckpointResult{}, err
	}
	ctx := context.Background()
	baseRef, err := checkpointResolveBase(ctx, top, opts.Base)
	if err != nil {
		return CheckpointResult{}, err
	}
	convID := checkpointResolveConvID(top, opts.ConvID)
	return checkpointBuildAndSave(ctx, top, baseRef, convID, opts)
}

func checkpointBuildAndSave(ctx context.Context, top, baseRef, convID string, opts CheckpointSaveOptions) (CheckpointResult, error) {
	branch, head, modFiles, err := checkpointHarvestGit(ctx, top, baseRef)
	if err != nil {
		return CheckpointResult{}, err
	}
	planID, phase, nextBox, err := checkpointHarvestPlan(opts.Home, top, opts.PlanID)
	if err != nil {
		return CheckpointResult{}, err
	}
	verifyStatus, err := checkpointHarvestVerify(top)
	if err != nil {
		return CheckpointResult{}, err
	}
	hotFiles, err := checkpointHarvestHotFiles(top, convID)
	if err != nil {
		return CheckpointResult{}, err
	}
	now := checkpointNow(opts.Now)
	ledger := checkpointBuildLedger(convID, now, branch, head, planID, phase, nextBox, verifyStatus, modFiles, hotFiles, opts)
	content := checkpointFormatRedacted(ledger)
	ledgerPath, err := trail.WriteCompactLedger(top, convID, []byte(content))
	if err != nil {
		return CheckpointResult{}, checkpointWrapScratchErr(err)
	}
	genID, err := search.StampPlannedCompact(top, convID, now.Unix())
	if err != nil {
		return CheckpointResult{}, checkpointWrapScratchErr(err)
	}
	return CheckpointResult{
		OK: true, Action: "save", Root: top, ConversationID: ledger.ConversationID,
		LedgerPath: ledgerPath, Found: true, Bytes: len(content), GenerationID: genID,
		Branch: ledger.Branch, Head: ledger.Head, PlanID: ledger.PlanID,
		ActivePhase: ledger.ActivePhase, NextBox: ledger.NextBox, VerifyStatus: ledger.VerifyStatus,
		CompactCommand: checkpointBuildCompactCmd(ledger.PlanID, ledger.ActivePhase, ledger.Branch, ledger.NextStep, ledger.NextBox),
		Content:        content,
	}, nil
}

// ShowCheckpoint safely reads and returns the existing compact ledger for convID.
func ShowCheckpoint(root, convID string) (CheckpointResult, error) {
	if err := checkpointValidateConvID(convID); err != nil {
		return CheckpointResult{}, err
	}
	top, err := checkpointResolveExistingRoot(root)
	if err != nil {
		return CheckpointResult{}, err
	}
	if err := checkpointWrapScratchErr(trail.CheckScratchNoSymlinks(top)); err != nil {
		return CheckpointResult{}, err
	}
	resolved := checkpointResolveConvID(top, convID)
	ledgerPath := trail.CompactLedgerPath(top, resolved)
	data, found, err := trail.ReadCompactLedger(top, resolved)
	if err != nil {
		return CheckpointResult{}, checkpointWrapScratchErr(err)
	}
	return CheckpointResult{
		OK: true, Action: "show", Root: top, ConversationID: resolved,
		LedgerPath: ledgerPath, Found: found, Bytes: len(data), Content: string(data),
	}, nil
}

// ClearCheckpoint safely removes any existing compact ledger for convID.
func ClearCheckpoint(root, convID string) (CheckpointResult, error) {
	if err := checkpointValidateConvID(convID); err != nil {
		return CheckpointResult{}, err
	}
	top, err := checkpointResolveExistingRoot(root)
	if err != nil {
		return CheckpointResult{}, err
	}
	if err := checkpointWrapScratchErr(trail.CheckScratchNoSymlinks(top)); err != nil {
		return CheckpointResult{}, err
	}
	resolved := checkpointResolveConvID(top, convID)
	ledgerPath := trail.CompactLedgerPath(top, resolved)
	_, lerr := os.Lstat(ledgerPath)
	existed := lerr == nil
	if err := trail.RemoveCompactLedger(top, resolved); err != nil {
		return CheckpointResult{}, checkpointWrapScratchErr(err)
	}
	return CheckpointResult{
		OK: true, Action: "clear", Root: top, ConversationID: resolved,
		LedgerPath: ledgerPath, Found: existed,
	}, nil
}

func checkpointDefaultDir(dir string) string {
	if d := strings.TrimSpace(dir); d != "" {
		return d
	}
	return "."
}

func checkpointNow(fn func() time.Time) time.Time {
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

func checkpointValidateConvID(convID string) error {
	if convID == "" {
		return nil
	}
	if strings.ContainsAny(convID, "/\\") || strings.Contains(convID, "..") || strings.ContainsRune(convID, 0) {
		return refusef("invalid conversation id %q", convID)
	}
	return nil
}

func checkpointResolveConvID(top, explicit string) string {
	if id := strings.TrimSpace(explicit); id != "" {
		return id
	}
	if id := strings.TrimSpace(search.LatestConversationID(top)); id != "" {
		return id
	}
	return "default"
}

func checkpointResolveExistingRoot(dir string) (string, error) {
	d := checkpointDefaultDir(dir)
	if _, top, err := trail.Roots(d); err == nil {
		return top, nil
	} else if !errors.Is(err, trail.ErrNotCheckout) {
		return "", refusef("resolve checkout root: %v", err)
	}
	abs, err := filepath.Abs(d)
	if err != nil {
		return "", refusef("resolve path %s: %v", d, err)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", refusef("resolve path %s: %v", d, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: %w: %s is a symlink", ErrRefused, trail.ErrStampSymlink, abs)
	}
	return abs, nil
}

func checkpointWrapScratchErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, trail.ErrStampSymlink) || errors.Is(err, trail.ErrStampNotRegular) {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return err
}

func checkpointResolveBase(ctx context.Context, top, base string) (string, error) {
	b := strings.TrimSpace(base)
	if b == "" {
		return "", nil
	}
	sha, err := verifyCommitRef(ctx, top, b)
	if err != nil {
		return "", refusef("invalid --base %q: %v", b, err)
	}
	return sha, nil
}

func checkpointHarvestGit(ctx context.Context, top, baseRef string) (branch, head string, files []string, err error) {
	branch, _ = gitLine(ctx, top, "--no-optional-locks", "symbolic-ref", "--short", "-q", "HEAD")
	head, _ = gitLine(ctx, top, "--no-optional-locks", "rev-parse", "--short=8", "HEAD")
	seen := map[string]bool{}
	if err := checkpointCollectModified(ctx, top, baseRef, head, seen); err != nil {
		return "", "", nil, err
	}
	untracked, err := gitBytes(ctx, top, "--no-optional-locks", "-c", "core.quotePath=false", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", "", nil, err
	}
	checkpointAddNullPaths(untracked, seen)
	files = slices.Sorted(func(yield func(string) bool) {
		for p := range seen {
			if !yield(p) {
				return
			}
		}
	})
	if len(files) > checkpointMaxModifiedFiles {
		files = files[:checkpointMaxModifiedFiles]
	}
	return branch, head, files, nil
}

func checkpointCollectModified(ctx context.Context, top, baseRef, head string, seen map[string]bool) error {
	switch {
	case baseRef != "":
		out, err := gitBytes(ctx, top, "--no-optional-locks", "-c", "core.quotePath=false", "diff", "--name-only", "-z", baseRef)
		if err != nil {
			return err
		}
		checkpointAddNullPaths(out, seen)
	case head != "":
		out, err := gitBytes(ctx, top, "--no-optional-locks", "-c", "core.quotePath=false", "diff", "--name-only", "-z", "HEAD")
		if err != nil {
			return err
		}
		checkpointAddNullPaths(out, seen)
	default:
		for _, args := range [][]string{
			{"--no-optional-locks", "-c", "core.quotePath=false", "diff", "--name-only", "-z"},
			{"--no-optional-locks", "-c", "core.quotePath=false", "diff", "--name-only", "--cached", "-z"},
		} {
			out, err := gitBytes(ctx, top, args...)
			if err != nil {
				return err
			}
			checkpointAddNullPaths(out, seen)
		}
	}
	return nil
}

func checkpointAddNullPaths(raw []byte, seen map[string]bool) {
	for _, b := range bytes.Split(raw, []byte{0}) {
		rel := filepath.ToSlash(strings.TrimSpace(string(b)))
		if rel == "" || rel == ".agents/scratch" || strings.HasPrefix(rel, ".agents/scratch/") {
			continue
		}
		seen[rel] = true
	}
}

func checkpointHarvestVerify(top string) (string, error) {
	st, err := ReadStamp(top)
	if errors.Is(err, os.ErrNotExist) {
		return "missing", nil
	}
	if err != nil {
		if errors.Is(err, ErrRefused) {
			return "", err
		}
		return "unreadable", nil
	}
	if !st.OK {
		return "FAIL (" + st.UpdatedAt + ")", nil
	}
	cur, err := search.ComputeGoTreeState(top)
	if err == nil && st.TreeSHA256 != "" && st.TreeSHA256 == cur.TreeSHA256 {
		return "PASS (fresh, " + checkpointShort(st.TreeSHA256, 8) + ")", nil
	}
	return "stale (tree changed since " + st.UpdatedAt + ")", nil
}

func checkpointHarvestHotFiles(top, convID string) ([]string, error) {
	raw, err := search.HotReadLedgerFiles(top, convID, checkpointMaxHotFiles)
	if err != nil {
		return nil, checkpointWrapScratchErr(err)
	}
	canonTop, _ := filepath.EvalSymlinks(top)
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		out = append(out, checkpointRelPath(top, canonTop, p))
	}
	return out, nil
}

func checkpointRelPath(top, canonTop, p string) string {
	for _, base := range []string{top, canonTop} {
		if base == "" {
			continue
		}
		if rel, err := filepath.Rel(base, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

func checkpointHarvestPlan(home, top, explicitPlanID string) (planID, activePhase, nextBox string, err error) {
	if id := strings.TrimSpace(explicitPlanID); id != "" {
		rec, err := checkpointFindPlanByID(home, top, id)
		if err != nil {
			return "", "", "", err
		}
		phase, box := checkpointExtractPhaseAndBox(rec.Body)
		return rec.ID, phase, box, nil
	}
	rec, ok := checkpointNewestOpenPlan(home, top)
	if !ok {
		return "", "", "", nil
	}
	phase, box := checkpointExtractPhaseAndBox(rec.Body)
	return rec.ID, phase, box, nil
}

func checkpointFindPlanByID(home, top, id string) (brain.Record, error) {
	if home != "" {
		if _, err := os.Lstat(brain.Path(home)); err == nil {
			recs, _, gerr := brain.Get(brain.Options{Home: home, Dir: top}, []string{id})
			if gerr == nil && len(recs) > 0 {
				return checkpointRequirePlanRecord(recs[0])
			}
		}
	}
	trailRecs, ok, err := brain.ReadTrail(top)
	if err == nil && ok {
		for _, r := range trailRecs {
			if r.ID == id {
				return checkpointRequirePlanRecord(r)
			}
		}
	}
	return brain.Record{}, refusef("no record %s in this scope", id)
}

func checkpointRequirePlanRecord(r brain.Record) (brain.Record, error) {
	if r.Kind != "plan" {
		return brain.Record{}, refusef("%s is %s, not plan", r.ID, r.Kind)
	}
	return r, nil
}

func checkpointNewestOpenPlan(home, top string) (brain.Record, bool) {
	if home != "" {
		if _, err := os.Lstat(brain.Path(home)); err == nil {
			recs, lerr := brain.List(brain.Options{Home: home, Dir: top}, brain.ListFilter{Kind: "plan", Open: true})
			if lerr == nil && len(recs) > 0 {
				return recs[0], true
			}
		}
	}
	trailRecs, ok, err := brain.ReadTrail(top)
	if err != nil || !ok {
		return brain.Record{}, false
	}
	var open []brain.Record
	for _, r := range trailRecs {
		if r.Kind == "plan" && r.Status == "open" {
			open = append(open, r)
		}
	}
	if len(open) == 0 {
		return brain.Record{}, false
	}
	slices.SortFunc(open, checkpointCompareRecordDesc)
	return open[0], true
}

func checkpointCompareRecordDesc(a, b brain.Record) int {
	if a.Date != b.Date {
		return strings.Compare(b.Date, a.Date)
	}
	if a.Updated != b.Updated {
		return strings.Compare(b.Updated, a.Updated)
	}
	return strings.Compare(b.ID, a.ID)
}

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
	inFence            bool
}

// ExtractActivePhaseAndBox extracts the heading of the first ready open phase and its
// first unchecked task box (falling back to the first open box in body).
func ExtractActivePhaseAndBox(body string) (phaseHeading, nextBox string) {
	return checkpointExtractPhaseAndBox(body)
}

func checkpointExtractPhaseAndBox(body string) (phaseHeading, nextBox string) {
	var st checkpointPhaseScan
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		checkpointScanLine(&st, raw)
	}
	if p, b, ok := checkpointPickReadyPhase(st.phases); ok {
		return p, b
	}
	return st.fbHead, st.fbBox
}

func checkpointScanLine(st *checkpointPhaseScan, raw string) {
	t := strings.TrimSpace(raw)
	if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
		st.inFence = !st.inFence
		return
	}
	if st.inFence {
		return
	}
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
		return
	}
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
	if n := len(st.phases); n > 0 {
		p := &st.phases[n-1]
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

func checkpointBuildLedger(convID string, now time.Time, branch, head, planID, phase, nextBox, verifyStatus string, modFiles, hotFiles []string, opts CheckpointSaveOptions) trail.CompactLedger {
	return trail.CompactLedger{
		Version:        1,
		ConversationID: redact.Redact(convID),
		UpdatedAt:      now.UTC().Format(time.RFC3339),
		Branch:         redact.Redact(branch),
		Head:           redact.Redact(head),
		PlanID:         redact.Redact(planID),
		ActivePhase:    redact.Redact(phase),
		NextBox:        redact.Redact(nextBox),
		VerifyStatus:   redact.Redact(verifyStatus),
		NextStep:       redact.Redact(opts.Next),
		ModifiedFiles:  checkpointRedactSlice(modFiles),
		HotFiles:       checkpointRedactSlice(hotFiles),
		Decisions:      checkpointRedactSlice(opts.Decisions),
		DeadEnds:       checkpointRedactSlice(opts.DeadEnds),
	}
}

func checkpointRedactSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = redact.Redact(s)
	}
	return out
}

func checkpointFormatRedacted(l trail.CompactLedger) string {
	out := redact.Redact(trail.FormatCompactLedger(l))
	if len(out) <= trail.CompactLedgerMaxBytes {
		return out
	}
	return checkpointTruncateUTF8(out, trail.CompactLedgerMaxBytes)
}

func checkpointBuildCompactCmd(planID, phase, branch, nextStep, nextBox string) string {
	focus := planID
	if focus != "" && phase != "" {
		focus += " " + phase
	} else if focus == "" {
		focus = branch
	}
	focus = checkpointCollapseSpace(redact.Redact(focus))
	next := checkpointCollapseSpace(redact.Redact(nextStep))
	if next == "" {
		next = checkpointCollapseSpace(redact.Redact(nextBox))
	}
	body := focus
	if focus != "" && next != "" {
		body = focus + "; next: " + next
	} else if next != "" {
		body = next
	}
	if body == "" {
		body = "continue current work"
	}
	cmd := "/compact " + body
	if len(cmd) > checkpointMaxCmdBytes {
		cmd = strings.TrimRight(checkpointTruncateUTF8(cmd, checkpointMaxCmdBytes-3), " ") + "..."
	}
	return cmd
}

func checkpointCollapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func checkpointShort(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return s[:n]
}

// TruncateUTF8 truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func TruncateUTF8(s string, maxBytes int) string {
	return checkpointTruncateUTF8(s, maxBytes)
}

func checkpointTruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for cut < len(s) {
		_, sz := utf8.DecodeRuneInString(s[cut:])
		if cut+sz > maxBytes {
			break
		}
		cut += sz
	}
	return s[:cut]
}
