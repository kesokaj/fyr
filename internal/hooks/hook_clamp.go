package hooks

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
)

const (
	maxReadFileLines = 800
	// MaxReadFileBytes is the byte window tracked per read_file call.
	MaxReadFileBytes      = 46080
	clampSkeletonMinLines = 600
	clampSkeletonMinBytes = 32768
	// ClampOnceSentinelLine marks a one-shot [CLAMPED] skeleton notice in read_ledger.
	ClampOnceSentinelLine = -5
	clampMaxSkeletonLines = 60
)

type readFileSnapshot struct {
	resolved   string
	sumHex     string
	data       []byte
	totalLines int
	ok         bool
}

func loadReadFileSnapshot(resolved string) readFileSnapshot {
	sumHex, data, totalLines, ok := readledger.ReadFileDigestAndLines(resolved)
	return readFileSnapshot{
		resolved:   resolved,
		sumHex:     sumHex,
		data:       data,
		totalLines: totalLines,
		ok:         ok,
	}
}

func clampReadRangeWithSnapshot(args map[string]any, snap readFileSnapshot) (int, int, bool) {
	start, end := ExtractLineRangeArgs(args)
	rawOffset := extractIntArg(args, "ByteOffset", "byte_offset", "byteOffset")
	if rawOffset < 0 {
		return 0, 0, false
	}
	if !snap.ok {
		return start, end, true
	}
	if start > snap.totalLines {
		return 0, 0, false
	}
	lines := strings.Split(string(snap.data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return 1, 1, rawOffset == 0
	}
	reqStart, reqEnd := readledger.NormalizeLineRange(start, end, len(lines))
	reqEnd = min(reqEnd, reqStart+maxReadFileLines-1)
	return effectiveClampedWindow(lines, reqStart, reqEnd, rawOffset)
}

func effectiveClampedWindow(lines []string, reqStart, reqEnd, rawOffset int) (int, int, bool) {
	winStart, winEnd, cumBytes, effStart, effEnd := rawOffset, rawOffset+MaxReadFileBytes, 0, 0, 0
	for lineNum := reqStart; lineNum <= reqEnd; lineNum++ {
		contentEnd := cumBytes + len(strconv.Itoa(lineNum)) + 2 + len(lines[lineNum-1])
		nextCum := contentEnd + 1
		if lineNum == reqEnd {
			nextCum = contentEnd
		}
		if nextCum <= winStart {
			cumBytes = nextCum
			continue
		}
		if effStart == 0 {
			effStart = lineNum
		}
		if contentEnd > winEnd {
			break
		}
		effEnd, cumBytes = lineNum, nextCum
	}
	if effEnd == 0 {
		return 0, 0, false
	}
	return effStart, effEnd, true
}

func hasExplicitReadRange(args map[string]any) bool {
	if args == nil {
		return false
	}
	start, end := ExtractLineRangeArgs(args)
	byteOffset := extractIntArg(args, "ByteOffset", "byte_offset", "byteOffset")
	return start > 0 || end > 0 || byteOffset > 0
}

func shouldGuardReadTarget(d Deps, home, ledgerRoot, toolDir, rawTarget, resolved string) bool {
	if shouldGuardReadInRoot(d, ledgerRoot, resolved) {
		return true
	}
	if ledgerRoot == "" || !hasIndexedOrAgentsDir(d, ledgerRoot) {
		return false
	}
	return isSymlinkFreeBrainStepOutput(home, toolDir, rawTarget)
}

func isSymlinkFreeBrainStepOutput(home, toolDir, rawTarget string) bool {
	if strings.TrimSpace(home) == "" {
		return false
	}
	t := strings.TrimSpace(rawTarget)
	if t == "" || strings.ContainsRune(t, '\x00') || clampHasDotDotSegment(t) {
		return false
	}
	if !filepath.IsAbs(t) {
		if strings.TrimSpace(toolDir) == "" {
			return false
		}
		t = filepath.Join(toolDir, t)
	}
	convDir, clean, ok := matchBrainStepOutputLayout(home, t)
	if !ok {
		return false
	}
	return isSymlinkFreeRegularFileUnder(convDir, clean)
}

func clampHasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func matchBrainStepOutputLayout(home, absPath string) (string, string, bool) {
	clean := filepath.Clean(absPath)
	if filepath.Base(clean) != "output.txt" {
		return "", "", false
	}
	stepDir := filepath.Dir(clean)
	stepName := filepath.Base(stepDir)
	if stepName == "" || stepName == "." || stepName == ".." {
		return "", "", false
	}
	stepsDir := filepath.Dir(stepDir)
	if filepath.Base(stepsDir) != "steps" {
		return "", "", false
	}
	sysGenDir := filepath.Dir(stepsDir)
	if filepath.Base(sysGenDir) != ".system_generated" {
		return "", "", false
	}
	convDir := filepath.Dir(sysGenDir)
	if !telemetry.IsUnderBrainDirForHome(home, convDir) {
		return "", "", false
	}
	return convDir, clean, true
}

func isSymlinkFreeRegularFileUnder(baseDir, targetFile string) bool {
	baseInfo, err := os.Lstat(baseDir)
	if err != nil || baseInfo.Mode()&os.ModeSymlink != 0 || !baseInfo.IsDir() {
		return false
	}
	rel, err := filepath.Rel(baseDir, targetFile)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	segs := strings.Split(filepath.ToSlash(rel), "/")
	cur := baseDir
	for i, seg := range segs {
		if seg == "" || seg == "." {
			return false
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if i == len(segs)-1 {
			return fi.Mode().IsRegular()
		}
		if !fi.IsDir() {
			return false
		}
	}
	return false
}

func isSymlinkFreeScratchFile(root, toolDir, rawTarget string) bool {
	base, clean, ok := matchScratchFileLayout(root, toolDir, rawTarget)
	if !ok {
		return false
	}
	return isSymlinkFreeRegularFileUnder(base, clean)
}

func matchScratchFileLayout(root, toolDir, rawTarget string) (string, string, bool) {
	if strings.TrimSpace(root) == "" {
		return "", "", false
	}
	t := strings.TrimSpace(rawTarget)
	if t == "" || strings.ContainsRune(t, '\x00') || clampHasDotDotSegment(t) {
		return "", "", false
	}
	if !filepath.IsAbs(t) {
		if strings.TrimSpace(toolDir) == "" {
			return "", "", false
		}
		t = filepath.Join(toolDir, t)
	}
	clean := filepath.Clean(t)
	for _, base := range clampScratchRootCandidates(root, toolDir) {
		if rel, ok := clampScratchRelPath(base, clean); ok {
			return base, filepath.Join(base, filepath.FromSlash(rel)), true
		}
	}
	return "", "", false
}

func clampScratchRootCandidates(root, toolDir string) []string {
	cleanRoot := filepath.Clean(root)
	out := []string{cleanRoot}
	canonRoot := filepath.FromSlash(readledger.CanonicalizePath("", root))
	if canonRoot != "" && canonRoot != cleanRoot {
		out = append(out, canonRoot)
	}
	if strings.TrimSpace(toolDir) != "" {
		cleanTool := filepath.Clean(toolDir)
		if cleanTool != cleanRoot && cleanTool != canonRoot && readledger.CanonicalizePath("", toolDir) == readledger.CanonicalizePath("", root) {
			out = append(out, cleanTool)
		}
	}
	return out
}

func clampScratchRelPath(base, cleanTarget string) (string, bool) {
	rel, err := filepath.Rel(base, cleanTarget)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", false
	}
	slashRel := filepath.ToSlash(rel)
	if !strings.HasPrefix(slashRel, ".agents/scratch/") || len(slashRel) <= len(".agents/scratch/") {
		return "", false
	}
	return slashRel, true
}

func isSpilledOrScratchTarget(home, root, toolDir, rawTarget string) bool {
	return isSymlinkFreeBrainStepOutput(home, toolDir, rawTarget) || isSymlinkFreeScratchFile(root, toolDir, rawTarget)
}

func isWideDocClampExt(resolved string) bool {
	switch strings.ToLower(filepath.Ext(resolved)) {
	case ".md", ".txt", ".log":
		return true
	default:
		return false
	}
}

func isWideDocExplicitRange(resolved string, dataLen int, args map[string]any, spilledOrScratch bool) bool {
	if args == nil || dataLen < clampSkeletonMinBytes || !isWideDocClampExt(resolved) {
		return false
	}
	if extractIntArg(args, "ByteOffset", "byte_offset", "byteOffset") > 0 {
		return false
	}
	start, end := ExtractLineRangeArgs(args)
	if end <= 0 {
		return false
	}
	if start <= 0 {
		start = 1
	}
	maxSpan := clampSkeletonMinLines
	if spilledOrScratch {
		maxSpan = maxReadFileLines
	}
	return end-start+1 > maxSpan
}

func shouldClampRead(home, root, toolDir, rawTarget string, snap readFileSnapshot, args map[string]any) bool {
	if !snap.ok || isBinaryOrMediaRead(snap.resolved, snap.data) {
		return false
	}
	if !hasExplicitReadRange(args) {
		return snap.totalLines >= clampSkeletonMinLines || len(snap.data) >= clampSkeletonMinBytes
	}
	return isWideDocExplicitRange(snap.resolved, len(snap.data), args, isSpilledOrScratchTarget(home, root, toolDir, rawTarget))
}

func checkUnrangedClampWithStore(ctx context.Context, d Deps, st *Store, home, root, toolDir, rawTarget, conversationID string, snap readFileSnapshot, args map[string]any) (readledger.ReadDecision, bool) {
	if st == nil || st.SQLDB == nil || !shouldGuardReadTarget(d, home, root, toolDir, rawTarget, snap.resolved) || ctx.Err() != nil || !shouldClampRead(home, root, toolDir, rawTarget, snap, args) {
		return readledger.ReadDecision{}, false
	}
	convID := readledger.NormalizeConvID(conversationID)
	genID, defTurn := readledger.CurrentGeneration(st.SQLDB, convID)
	if hasClampBypassOrCoverage(ctx, st.SQLDB, convID, genID, snap.resolved, snap.sumHex, snap.totalLines) {
		return readledger.ReadDecision{}, false
	}
	if ctx.Err() != nil {
		return readledger.ReadDecision{}, false
	}
	_ = readledger.UpsertStamp(st.SQLDB, convID, genID, snap.resolved, ClampOnceSentinelLine, ClampOnceSentinelLine, snap.sumHex, defTurn, d.now().Unix())
	relPath := readledger.RelDisplayPath(root, snap.resolved)
	skel := buildClampSkeleton(snap.resolved, string(snap.data))
	return readledger.ReadDecision{
		Allowed:      false,
		Reason:       telemetry.FormatClampedLedgerNotice(relPath, snap.totalLines, snap.sumHex, skel),
		ResolvedPath: snap.resolved,
		SHA256:       snap.sumHex,
		GenerationID: genID,
	}, true
}

func hasClampBypassOrCoverage(ctx context.Context, db *sql.DB, convID string, genID int, resolved, sumHex string, totalLines int) bool {
	var count int
	minFull := min(totalLines, maxReadFileLines)
	err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND generation_id = ? AND resolved_path = ? AND sha256 = ? AND ((start_line = ? AND end_line = ?) OR (start_line = 1 AND end_line >= ?))`,
		convID, genID, resolved, sumHex, ClampOnceSentinelLine, ClampOnceSentinelLine, minFull,
	).Scan(&count)
	return err == nil && count > 0
}

func buildClampSkeleton(resolvedPath, text string) string {
	if isBinaryOrMediaRead(resolvedPath, []byte(text[:min(len(text), binaryMagicMaxBytes)])) {
		return ""
	}
	syms, _ := symgraph.ExtractSymbolsAndRefs(resolvedPath, text)
	if len(syms) > 0 {
		lines := make([]string, 0, min(len(syms), clampMaxSkeletonLines))
		for _, sy := range syms {
			lines = append(lines, fmt.Sprintf("%d-%d  %s", sy.StartLine, sy.EndLine, telemetry.Printable(redact.Redact(sy.Sig))))
			if len(lines) >= clampMaxSkeletonLines {
				break
			}
		}
		return redact.Redact(strings.Join(lines, "\n"))
	}
	preRedacted := hasMultilineBlockMarker(text)
	if preRedacted {
		text = redact.Redact(text)
	}
	rawLines := symgraph.SplitLines(text)
	if len(rawLines) == 0 {
		return ""
	}
	step := max(1, len(rawLines)/12)
	var out []string
	for i := 0; i < len(rawLines) && len(out) < 12; i += step {
		line := rawLines[i]
		if !preRedacted {
			line = redact.Redact(line)
		}
		snippet := telemetry.Printable(strings.TrimSpace(line))
		if len(snippet) > 72 {
			snippet = telemetry.TruncateBytesUTF8(snippet, 72) + "..."
		}
		out = append(out, fmt.Sprintf("L%d  %s", i+1, snippet))
	}
	return redact.Redact(strings.Join(out, "\n"))
}

// hasMultilineBlockMarker reports whether text can trigger multi-line block
// redaction in internal/redact (dash-bounded PEM/PGP blocks or case-insensitive
// "private" + " " + "key" markers), so clean files can redact only sampled lines.
func hasMultilineBlockMarker(text string) bool {
	if strings.Contains(text, "-----") {
		return true
	}
	return hasFoldPrivateKeyMarker(text)
}

func hasFoldPrivateKeyMarker(text string) bool {
	const (
		left  = "private"
		right = "key"
	)
	for off := len(left); off+1+len(right) <= len(text); {
		rel := strings.IndexByte(text[off:], ' ')
		if rel < 0 {
			return false
		}
		pos := off + rel
		if hasFoldKeyPrefix(text[pos+1:]) && strings.EqualFold(text[pos-len(left):pos], left) {
			return true
		}
		off = pos + 1
	}
	return false
}

func hasFoldKeyPrefix(s string) bool {
	if len(s) >= 3 && (s[0] == 'k' || s[0] == 'K') {
		return strings.EqualFold(s[:3], "key")
	}
	return len(s) >= 5 && strings.HasPrefix(s, "\u212a") && strings.EqualFold(s[3:5], "ey")
}
