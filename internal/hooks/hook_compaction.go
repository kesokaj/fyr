package hooks

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

const (
	// MaxColdTranscriptScanBytes bounds cold or large-jump transcript scanning (4 MiB).
	MaxColdTranscriptScanBytes = 4 << 20
	transcriptScanChunkBytes   = 256 << 10
	// CompactRehydrateMaxBytes bounds the post-compaction rehydration capsule.
	CompactRehydrateMaxBytes = 2500
	plannedCompactWindowSec  = 1800
)

var (
	needleCheckpoint      = []byte("CHECKPOINT")
	needlePlannerResponse = []byte("PLANNER_RESPONSE")
)

// TranscriptScan captures exact checkpoint offsets and token/model telemetry from a transcript scan.
type TranscriptScan struct {
	CurBytes             int64
	LastCheckpointOffset int64
	Checkpoints          int
	LastActualTokens     int
	HasActualTokens      bool
	LastModel            string
	Ok                   bool
}

type sessionMetaRow struct {
	exists                 bool
	generationID           int
	lastTranscriptBytes    int
	turnCount              int
	estTokens              int
	lastInvocationNum      int
	lastCheckpointOffset   int
	lastReprimedGeneration int
	lastActualTokens       int
	lastModel              string
	plannedCompactGen      int
	plannedCompactAt       int64
	plannedCompactions     int
	emergencyCompactions   int
}

type transcriptEventRow struct {
	Type            string `json:"type"`
	Model           string `json:"model"`
	InputTokens     *int   `json:"input_tokens"`
	CacheReadTokens *int   `json:"cache_read_tokens"`
}

// ScanTranscriptState inspects regular transcript JSONL files incrementally from fromOffset
// (capped at 512 KiB on incremental tails; bounded 4 MiB chunked scan when fromOffset == 0
// or delta > 512 KiB), extracting PLANNER_RESPONSE tokens/model and resetting tokens on CHECKPOINT.
func ScanTranscriptState(path string, fromOffset int64) TranscriptScan {
	p := strings.TrimSpace(path)
	if p == "" {
		return TranscriptScan{}
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return TranscriptScan{}
	}
	curBytes := fi.Size()
	f, err := trail.OpenRegular(p)
	if err != nil {
		return TranscriptScan{}
	}
	defer f.Close()
	if fromOffset < 0 || fromOffset > curBytes {
		fromOffset = 0
	}
	if fromOffset == curBytes {
		return TranscriptScan{CurBytes: curBytes, Ok: true}
	}
	scanStart := transcriptScanStart(curBytes, fromOffset)
	realScanStart, skipFirst, ok := prepareTranscriptScanStart(f, fromOffset, scanStart)
	if !ok {
		return TranscriptScan{CurBytes: curBytes, Ok: true}
	}
	out := scanTranscriptChunks(f, realScanStart, curBytes, skipFirst)
	out.CurBytes = curBytes
	out.Ok = true
	return out
}

func transcriptScanStart(curBytes, fromOffset int64) int64 {
	delta := curBytes - fromOffset
	if fromOffset > 0 && delta <= MaxCheckpointScanBytes {
		return fromOffset
	}
	if delta > MaxColdTranscriptScanBytes {
		return curBytes - MaxColdTranscriptScanBytes
	}
	return fromOffset
}

func prepareTranscriptScanStart(f *os.File, fromOffset, scanStart int64) (int64, bool, bool) {
	if scanStart <= 0 {
		return 0, false, true
	}
	if _, err := f.Seek(scanStart-1, io.SeekStart); err != nil {
		return scanStart, false, false
	}
	var prev [1]byte
	if _, err := io.ReadFull(f, prev[:]); err != nil {
		return scanStart, false, false
	}
	if prev[0] == '\n' {
		return scanStart, false, true
	}
	if scanStart > fromOffset {
		return scanStart, true, true
	}
	return rewindIncrementalLineStart(f, scanStart)
}

func rewindIncrementalLineStart(f *os.File, scanStart int64) (int64, bool, bool) {
	winStart := max(int64(0), scanStart-MaxCheckpointScanBytes)
	buf := make([]byte, int(scanStart-winStart))
	n, err := f.ReadAt(buf, winStart)
	if n < len(buf) || (err != nil && !errors.Is(err, io.EOF)) {
		return scanStart, false, false
	}
	target := scanStart
	skipFirst := true
	if idx := bytes.LastIndexByte(buf, '\n'); idx >= 0 {
		target = winStart + int64(idx) + 1
		skipFirst = false
	} else if winStart == 0 {
		target = 0
		skipFirst = false
	}
	if _, err := f.Seek(target, io.SeekStart); err != nil {
		return scanStart, false, false
	}
	return target, skipFirst, true
}

func scanTranscriptChunks(f *os.File, realScanStart, curBytes int64, skipFirst bool) TranscriptScan {
	var out TranscriptScan
	chunkOffset := realScanStart
	buf := make([]byte, transcriptScanChunkBytes)
	var carry []byte
	for chunkOffset < curBytes {
		want := min(len(buf), int(curBytes-chunkOffset))
		n, err := f.Read(buf[:want])
		if n > 0 {
			carry = consumeTranscriptChunk(buf[:n], chunkOffset, &skipFirst, carry, &out)
			chunkOffset += int64(n)
		}
		if err != nil {
			break
		}
	}
	return out
}

func consumeTranscriptChunk(data []byte, chunkOffset int64, skipFirst *bool, carry []byte, out *TranscriptScan) []byte {
	pos := 0
	for pos < len(data) {
		nl := bytes.IndexByte(data[pos:], '\n')
		if nl < 0 {
			if *skipFirst {
				return carry[:0]
			}
			return append(carry, data[pos:]...)
		}
		lineEnd := chunkOffset + int64(pos+nl+1)
		if *skipFirst {
			*skipFirst = false
			carry = carry[:0]
		} else if len(carry) > 0 {
			carry = append(carry, data[pos:pos+nl]...)
			applyTranscriptLine(carry, lineEnd, out)
			carry = carry[:0]
		} else {
			applyTranscriptLine(data[pos:pos+nl], lineEnd, out)
		}
		pos += nl + 1
	}
	return carry
}

func applyTranscriptLine(line []byte, lineEndOff int64, out *TranscriptScan) {
	if !bytes.Contains(line, needleCheckpoint) && !bytes.Contains(line, needlePlannerResponse) {
		return
	}
	var row transcriptEventRow
	if json.Unmarshal(bytes.TrimSpace(line), &row) != nil {
		return
	}
	switch row.Type {
	case "CHECKPOINT":
		out.Checkpoints++
		out.LastCheckpointOffset = lineEndOff
		out.LastActualTokens = 0
		out.HasActualTokens = false
	case "PLANNER_RESPONSE":
		if m := strings.TrimSpace(row.Model); m != "" {
			out.LastModel = m
		}
		if row.InputTokens != nil || row.CacheReadTokens != nil {
			sum := nonNegTokenPtr(row.InputTokens) + nonNegTokenPtr(row.CacheReadTokens)
			out.LastActualTokens = sum
			out.HasActualTokens = true
		}
	}
}

func nonNegTokenPtr(p *int) int {
	if p == nil || *p < 0 {
		return 0
	}
	return *p
}

func loadSessionMetaCtx(ctx context.Context, db *sql.DB, convID string) (sessionMetaRow, error) {
	row := sessionMetaRow{plannedCompactGen: -1}
	if db == nil {
		return row, errors.New("hooks: nil db")
	}
	err := db.QueryRowContext(ctx,
		`SELECT generation_id, last_transcript_bytes, turn_count, est_tokens,
		        COALESCE(last_invocation_num, 0), COALESCE(last_checkpoint_offset, 0),
		        COALESCE(last_reprimed_generation, 0), COALESCE(last_actual_tokens, 0),
		        COALESCE(last_model, ''), COALESCE(planned_compact_gen, -1),
		        COALESCE(planned_compact_at, 0), COALESCE(planned_compactions, 0),
		        COALESCE(emergency_compactions, 0)
		 FROM session_meta WHERE conversation_id = ?`,
		convID,
	).Scan(
		&row.generationID, &row.lastTranscriptBytes, &row.turnCount, &row.estTokens,
		&row.lastInvocationNum, &row.lastCheckpointOffset,
		&row.lastReprimedGeneration, &row.lastActualTokens,
		&row.lastModel, &row.plannedCompactGen,
		&row.plannedCompactAt, &row.plannedCompactions,
		&row.emergencyCompactions,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return row, nil
	}
	if err != nil {
		return sessionMetaRow{}, err
	}
	row.exists = true
	return row, nil
}

func applyTranscriptScanCtx(ctx context.Context, db *sql.DB, nowUnix int64, convID, rawPrompt string, scan TranscriptScan, st sessionMetaRow) (readledger.SessionState, error) {
	convID = readledger.NormalizeConvID(convID)
	next, compacted := computeTranscriptTransition(nowUnix, rawPrompt, scan, st)
	if db != nil && (ctx == nil || ctx.Err() == nil) {
		if err := persistTranscriptMetaCtx(ctx, db, convID, next); err != nil {
			return readledger.SessionState{}, err
		}
	}
	est, act := next.estTokens, next.lastActualTokens
	return readledger.SessionState{
		ConversationID:         convID,
		GenerationID:           next.generationID,
		LastTranscriptBytes:    next.lastTranscriptBytes,
		TurnCount:              next.turnCount,
		EstTokens:              est,
		Compacted:              compacted,
		LastReprimedGeneration: st.lastReprimedGeneration,
		LastActualTokens:       act,
		LastModel:              next.lastModel,
		PlannedCompactGen:      next.plannedCompactGen,
		PlannedCompactAt:       next.plannedCompactAt,
		PlannedCompactions:     next.plannedCompactions,
		EmergencyCompactions:   next.emergencyCompactions,
	}, nil
}

func persistTranscriptMetaCtx(ctx context.Context, db *sql.DB, convID string, next sessionMetaRow) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO session_meta(
			conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens,
			last_invocation_num, last_checkpoint_offset, last_reprimed_generation,
			last_actual_tokens, last_model, planned_compact_gen, planned_compact_at,
			planned_compactions, emergency_compactions
		) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(conversation_id) DO UPDATE SET
			generation_id = excluded.generation_id,
			last_transcript_bytes = excluded.last_transcript_bytes,
			turn_count = MAX(session_meta.turn_count, excluded.turn_count),
			est_tokens =
				excluded.est_tokens,
			last_invocation_num = excluded.last_invocation_num,
			last_checkpoint_offset = excluded.last_checkpoint_offset,
			last_actual_tokens =
				excluded.last_actual_tokens,
			last_model = excluded.last_model,
			planned_compact_gen = excluded.planned_compact_gen,
			planned_compact_at = excluded.planned_compact_at,
			planned_compactions = excluded.planned_compactions,
			emergency_compactions = excluded.emergency_compactions`,
		convID, next.generationID, next.lastTranscriptBytes, next.turnCount, next.estTokens,
		next.lastInvocationNum, next.lastCheckpointOffset,
		next.lastActualTokens, next.lastModel, next.plannedCompactGen, next.plannedCompactAt,
		next.plannedCompactions, next.emergencyCompactions,
	)
	return err
}

func computeTranscriptTransition(nowUnix int64, rawPrompt string, scan TranscriptScan, st sessionMetaRow) (sessionMetaRow, bool) {
	next := st
	if !st.exists {
		next.generationID = 0
		next.plannedCompactGen = -1
	}
	oldGen := next.generationID
	if isSlashCompactPrompt(rawPrompt) {
		next.plannedCompactGen = oldGen
		next.plannedCompactAt = nowUnix
	}
	if scan.Ok && scan.LastModel != "" {
		next.lastModel = scan.LastModel
	}
	if scan.Ok {
		next.lastTranscriptBytes = int(scan.CurBytes)
	}
	truncated := scan.Ok && st.exists && st.lastTranscriptBytes > 0 && scan.CurBytes < int64(st.lastTranscriptBytes)*80/100
	sawCP := scan.Ok && scan.Checkpoints > 0
	compacted := truncated || sawCP
	next.lastCheckpointOffset = resolveCheckpointOffset(st.lastCheckpointOffset, int(scan.LastCheckpointOffset), next.lastTranscriptBytes, truncated, sawCP)
	preCompactTok := st.estTokens
	if st.lastActualTokens > 0 {
		preCompactTok = st.lastActualTokens
	}
	updateTransitionTokens(&next, st, scan, compacted)
	if compacted {
		cpCount := max(1, scan.Checkpoints)
		next.generationID = oldGen + cpCount
		classifyCompactions(&next, oldGen, cpCount, nowUnix, preCompactTok)
	}
	return next, compacted
}

func isSlashCompactPrompt(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	rest, ok := strings.CutPrefix(trimmed, "/compact")
	if !ok {
		return false
	}
	return rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\n' || rest[0] == '\r'
}

func updateTransitionTokens(next *sessionMetaRow, st sessionMetaRow, scan TranscriptScan, compacted bool) {
	switch {
	case scan.Ok && scan.HasActualTokens:
		act := scan.LastActualTokens
		next.lastActualTokens = act
		next.estTokens = act
	case compacted:
		est := calcEstTokens(next.lastTranscriptBytes, next.lastCheckpointOffset)
		next.lastActualTokens = 0
		next.estTokens = est
	case scan.Ok && st.lastActualTokens > 0:
		act := st.lastActualTokens
		next.lastActualTokens = act
		next.estTokens = act
	case scan.Ok || !st.exists:
		est := calcEstTokens(next.lastTranscriptBytes, next.lastCheckpointOffset)
		next.lastActualTokens = 0
		next.estTokens = est
	}
}

func classifyCompactions(next *sessionMetaRow, oldGen, count int, nowUnix int64, preCompactTokens int) {
	budget := models.EffectiveContextBudget(next.lastModel)
	for i := 0; i < count; i++ {
		curGen := oldGen + i
		isPlanned := next.plannedCompactGen == curGen &&
			next.plannedCompactAt > 0 &&
			(nowUnix-next.plannedCompactAt <= plannedCompactWindowSec || int64(preCompactTokens) < budget*85/100)
		if isPlanned {
			next.plannedCompactions++
			next.plannedCompactGen = -1
			next.plannedCompactAt = 0
			continue
		}
		next.emergencyCompactions++
		if next.plannedCompactGen == curGen {
			next.plannedCompactGen = -1
			next.plannedCompactAt = 0
		}
	}
}

// SyncTranscriptCompactionCtx keeps session_meta synced with transcript CHECKPOINT
// and PLANNER_RESPONSE updates during PreToolUse before read_ledger lookups.
func SyncTranscriptCompactionCtx(ctx context.Context, d Deps, home string, st *Store, in HookInput) {
	if st == nil || st.SQLDB == nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	tp := strings.TrimSpace(in.TranscriptPath)
	if tp == "" || !isTranscriptUnderBrainDirForHome(home, tp) {
		return
	}
	fi, err := os.Lstat(tp)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	convID := readledger.NormalizeConvID(in.ConversationID)
	stRow, err := loadSessionMetaCtx(ctx, st.SQLDB, convID)
	if err != nil || (stRow.exists && fi.Size() == int64(stRow.lastTranscriptBytes)) {
		return
	}
	fromOffset := int64(0)
	if stRow.exists {
		fromOffset = int64(stRow.lastTranscriptBytes)
	}
	scan := ScanTranscriptState(tp, fromOffset)
	if !scan.Ok {
		return
	}
	_, _ = applyTranscriptScanCtx(ctx, st.SQLDB, d.now().Unix(), convID, "", scan, stRow)
}

func isTranscriptUnderBrainDirForHome(home, tp string) bool {
	if strings.TrimSpace(home) == "" || !filepath.IsAbs(tp) {
		return false
	}
	clean := filepath.Clean(tp)
	cur := filepath.Dir(clean)
	for i := 0; i < 6 && cur != "/" && cur != "."; i++ {
		if telemetry.IsUnderBrainDirForHome(home, cur) {
			return noSymlinksToTranscript(cur, clean)
		}
		cur = filepath.Dir(cur)
	}
	return false
}

func noSymlinksToTranscript(rootDir, targetFile string) bool {
	rel, err := filepath.Rel(rootDir, targetFile)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	cur := rootDir
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func markReprimedGenerationCtx(ctx context.Context, db *sql.DB, convID string, genID int) {
	if db == nil || genID <= 0 || (ctx != nil && ctx.Err() != nil) {
		return
	}
	convID = readledger.NormalizeConvID(convID)
	_, _ = db.ExecContext(ctx,
		`UPDATE session_meta SET last_reprimed_generation = MAX(COALESCE(last_reprimed_generation, 0), ?) WHERE conversation_id = ?`,
		genID, convID,
	)
}

// BuildCompactRehydrateSection renders a bounded (<= 2500 B), redacted, printable,
// cryptographically fenced [FYR_COMPACT_REHYDRATE gen=N] section combining compact-ledger,
// pure-Go live dirty tree state, and brainReprime.
func BuildCompactRehydrateSection(root, convID string, genID int, brainReprime string) string {
	header := fmt.Sprintf("[FYR_COMPACT_REHYDRATE gen=%d]", max(1, genID))
	branch, dirty := rehydrateLiveTreeSummary(root)
	ledger := rehydrateReadLedger(root, convID)
	brain := sanitizeRehydrateMultiline(brainReprime)
	return fitCompactRehydrateSection(header, branch, dirty, ledger, brain)
}

func rehydrateLiveTreeSummary(root string) (string, []string) {
	if strings.TrimSpace(root) == "" {
		return "", nil
	}
	st, err := guard.ComputeGoTreeState(root, nil)
	if err != nil {
		return "", nil
	}
	branch := collapseRehydrateToken(st.Branch)
	dirty := make([]string, 0, len(st.DirtyGo))
	for _, p := range st.DirtyGo {
		if clean := collapseRehydrateToken(p); clean != "" {
			dirty = append(dirty, clean)
		}
	}
	return branch, dirty
}

func rehydrateReadLedger(root, convID string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	data, ok, err := trail.ReadCompactLedger(root, convID)
	if err != nil || !ok || len(data) == 0 {
		return ""
	}
	return sanitizeRehydrateMultiline(string(data))
}

func collapseRehydrateToken(s string) string {
	return strings.TrimSpace(telemetry.Printable(redact.Redact(strings.Join(strings.Fields(s), " "))))
}

func sanitizeRehydrateMultiline(raw string) string {
	s := redact.Redact(raw)
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\t", "  ")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = telemetry.Printable(redact.Redact(strings.TrimRight(line, "\r")))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func fitCompactRehydrateSection(header, branch string, dirty []string, ledger, brain string) string {
	dirtyCap := min(len(dirty), 15)
	for {
		body := formatCompactRehydrateBody(branch, dirty, dirtyCap, ledger, brain)
		out := header + "\n" + vet.New(body).Data("compact_rehydrate", "trail", body)
		if len(out) <= CompactRehydrateMaxBytes {
			return out
		}
		excess := len(out) - CompactRehydrateMaxBytes
		if !trimCompactRehydrateStep(&branch, &dirtyCap, &ledger, &brain, excess) {
			trimmed := truncateUTF8Bytes(body, max(0, len(body)-excess-16))
			return header + "\n" + vet.New(trimmed).Data("compact_rehydrate", "trail", trimmed)
		}
	}
}

func trimCompactRehydrateStep(branch *string, dirtyCap *int, ledger, brain *string, excess int) bool {
	step := max(excess, 64)
	switch {
	case *dirtyCap > 4:
		*dirtyCap = max(4, *dirtyCap-4)
	case len(*brain) > 0:
		*brain = shrinkRehydrateText(*brain, step)
	case *dirtyCap > 0:
		*dirtyCap = 0
	case len(*ledger) > 0:
		*ledger = shrinkRehydrateText(*ledger, step)
	case len(*branch) > 24:
		*branch = truncateUTF8Bytes(*branch, 24)
	default:
		return false
	}
	return true
}

func shrinkRehydrateText(s string, step int) string {
	if len(s) <= step+32 {
		return ""
	}
	cut := truncateUTF8Bytes(s, len(s)-step)
	if nl := strings.LastIndexByte(cut, '\n'); nl > len(cut)/2 {
		cut = cut[:nl]
	}
	return strings.TrimSpace(cut)
}

func formatCompactRehydrateBody(branch string, dirty []string, dirtyCap int, ledger, brain string) string {
	parts := []string{formatRehydrateTreeLine(branch, dirty, dirtyCap)}
	if ledger != "" {
		parts = append(parts, ledger)
	}
	if brain != "" {
		parts = append(parts, brain)
	}
	return strings.Join(parts, "\n\n")
}

func formatRehydrateTreeLine(branch string, dirty []string, dirtyCap int) string {
	b := branch
	if b == "" {
		b = "unknown"
	}
	if len(dirty) == 0 {
		return fmt.Sprintf("LiveTree: branch=%s | dirty_go=none", b)
	}
	if dirtyCap <= 0 {
		return fmt.Sprintf("LiveTree: branch=%s | dirty_go=%d files", b, len(dirty))
	}
	shown := dirty
	extra := ""
	if len(dirty) > dirtyCap {
		shown = dirty[:dirtyCap]
		extra = fmt.Sprintf(" (+%d more)", len(dirty)-dirtyCap)
	}
	return fmt.Sprintf("LiveTree: branch=%s | dirty_go=%d (%s%s)", b, len(dirty), strings.Join(shown, ", "), extra)
}
