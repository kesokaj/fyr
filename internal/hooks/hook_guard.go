package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/vet"
)

const (
	// PreInvocationSentinel identifies the prompt-hash stamp row in read_ledger.
	PreInvocationSentinel = "__pre_invocation__"
	// MaxCheckpointScanBytes bounds per-turn transcript tail scanning for CHECKPOINT rows.
	MaxCheckpointScanBytes = 512 << 10
)

// StripSandboxPreamble removes the fyr eval / fyr work print-mode preamble
// when present at the start of prompt so anchor checks and prefix gates see
// the operator's actual prompt.
func StripSandboxPreamble(prompt string) string {
	return vet.StripSandboxPreamble(prompt)
}

// CheckTurnOrMidTurnWithStore advances session_meta for a new turn or reports
// skip=true when the invocation is a mid-turn continuation of the same prompt.
func CheckTurnOrMidTurnWithStore(ctx context.Context, d Deps, st *Store, in HookInput, rawPrompt string) (readledger.SessionState, bool, error) {
	if err := ctx.Err(); err != nil {
		return readledger.SessionState{}, false, err
	}
	conversationID := readledger.NormalizeConvID(in.ConversationID)
	promptSum := SHA256PromptHex(rawPrompt)
	stRow, err := loadSessionMetaCtx(ctx, st.SQLDB, conversationID)
	if err != nil {
		return readledger.SessionState{}, false, err
	}
	if !stRow.exists {
		return initSessionMetaTurn(ctx, d, st, conversationID, in, promptSum, rawPrompt)
	}
	return advanceOrSkipTurn(ctx, d, st, conversationID, stRow, in, promptSum, rawPrompt)
}

func initSessionMetaTurn(ctx context.Context, d Deps, st *Store, conversationID string, in HookInput, promptSum, rawPrompt string) (readledger.SessionState, bool, error) {
	scan := ScanTranscriptState(in.TranscriptPath, 0)
	stRow := sessionMetaRow{turnCount: 1, lastInvocationNum: in.InvocationNum, plannedCompactGen: -1}
	state, err := applyTranscriptScanCtx(ctx, st.SQLDB, d.now().Unix(), conversationID, rawPrompt, scan, sessionMetaRow{}, stRow)
	if err != nil {
		return readledger.SessionState{}, false, err
	}
	state.Compacted = state.Compacted || (state.GenerationID > state.LastReprimedGeneration)
	upsertPreInvocationStampCtx(ctx, d, st, conversationID, state.GenerationID, state.TurnCount, promptSum)
	return state, false, nil
}

func isMidTurnContinuation(in HookInput) bool {
	return in.ContinuationActive || in.ExecutionNum > 0 || (in.StepIdx > 0 && in.StepIdx > in.InitialNumSteps)
}

func hasNewTurnCue(in HookInput) bool {
	return !in.ContinuationActive && in.ExecutionNum == 0 && in.InitialNumSteps > 0 && in.StepIdx == in.InitialNumSteps
}

func calcEstTokens(curBytes, checkpointOffset int) int {
	delta := curBytes - checkpointOffset
	if delta < 0 {
		delta = curBytes
	}
	if delta < 0 {
		return 0
	}
	return delta / 4
}

func advanceOrSkipTurn(ctx context.Context, d Deps, st *Store, conversationID string, stRow sessionMetaRow, in HookInput, promptSum, rawPrompt string) (readledger.SessionState, bool, error) {
	scan := ScanTranscriptState(in.TranscriptPath, int64(stRow.lastTranscriptBytes))
	var prevSum string
	_ = st.SQLDB.QueryRowContext(ctx,
		`SELECT sha256 FROM read_ledger WHERE conversation_id = ? AND generation_id <= ? AND resolved_path = ? AND start_line = -3 ORDER BY generation_id DESC LIMIT 1`,
		conversationID, stRow.generationID, PreInvocationSentinel,
	).Scan(&prevSum)
	if err := ctx.Err(); err != nil {
		return readledger.SessionState{}, false, err
	}
	wakeupContinuation := scan.Ok && scan.UserInputEvents == 0 && promptSum != "" && prevSum == promptSum
	midTurn := isMidTurnContinuation(in) || wakeupContinuation || (!hasNewTurnCue(in) && in.InvocationNum > 0 && in.InvocationNum > stRow.lastInvocationNum)
	midTurnLoop := promptSum != "" && prevSum == promptSum && midTurn
	origRow := stRow
	if midTurnLoop {
		stRow.turnCount = max(1, stRow.turnCount)
		if stRow.lastInvocationNum <= 0 && in.InvocationNum > 0 {
			stRow.lastInvocationNum = in.InvocationNum
		}
	} else {
		stRow.lastInvocationNum = in.InvocationNum
		stRow.turnCount = max(0, stRow.turnCount) + 1
	}
	state, err := applyTranscriptScanCtx(ctx, st.SQLDB, d.now().Unix(), conversationID, rawPrompt, scan, origRow, stRow)
	if err != nil {
		return readledger.SessionState{}, false, err
	}
	state.Compacted = state.Compacted || (state.GenerationID > stRow.lastReprimedGeneration)
	if midTurnLoop {
		return state, true, nil
	}
	upsertPreInvocationStampCtx(ctx, d, st, conversationID, state.GenerationID, state.TurnCount, promptSum)
	return state, false, nil
}

func resolveCheckpointOffset(prevOff, newOff, curBytes int, truncated, sawCheckpoint bool) int {
	if truncated {
		if sawCheckpoint {
			return newOff
		}
		return 0
	}
	if sawCheckpoint {
		return newOff
	}
	if curBytes < prevOff {
		return 0
	}
	return prevOff
}

// ScanTranscriptCheckpoint safely inspects regular transcript JSONL files from
// fromOffset and returns the current byte length, offset immediately after the
// last CHECKPOINT record, checkpoint count, and whether path was a readable regular file.
func ScanTranscriptCheckpoint(path string, fromOffset int64) (curBytes, lastCheckpointOffset int64, checkpoints int, ok bool) {
	sc := ScanTranscriptState(path, fromOffset)
	return sc.CurBytes, sc.LastCheckpointOffset, sc.Checkpoints, sc.Ok
}

// SHA256PromptHex returns the hex SHA-256 digest of rawPrompt (or "" when empty).
func SHA256PromptHex(rawPrompt string) string {
	if rawPrompt == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(rawPrompt))
	return hex.EncodeToString(sum[:])
}

func upsertPreInvocationStampCtx(ctx context.Context, d Deps, st *Store, conversationID string, genID, turnCount int, promptSum string) {
	if st == nil || st.SQLDB == nil || promptSum == "" {
		return
	}
	if ctx == nil || ctx.Err() != nil {
		return
	}
	_, _ = st.SQLDB.ExecContext(ctx,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at)
		 VALUES (?, ?, ?, -3, -3, ?, ?, 1, ?)
		 ON CONFLICT(conversation_id, generation_id, resolved_path, start_line, end_line)
		 DO UPDATE SET sha256 = excluded.sha256, turn_num = excluded.turn_num, updated_at = excluded.updated_at`,
		readledger.NormalizeConvID(conversationID), genID, PreInvocationSentinel, promptSum, max(1, turnCount), d.now().Unix(),
	)
}

// stampPreInvocationFallbackCtx ensures session_meta and the __pre_invocation__
// prompt-hash stamp stay synced (including CHECKPOINT/PLANNER_RESPONSE state)
// when PreInvocation times out before stamping, breaking mid-turn repeat timeout spirals (ADR-532).
func stampPreInvocationFallbackCtx(ctx context.Context, d Deps, st *Store, convID string, in HookInput, rawPrompt string) int {
	if st == nil || st.SQLDB == nil || ctx.Err() != nil {
		return 1
	}
	convID = readledger.NormalizeConvID(convID)
	stRow, err := loadSessionMetaCtx(ctx, st.SQLDB, convID)
	if err != nil {
		return 1
	}
	origRow := stRow
	fromOffset := int64(0)
	if stRow.exists {
		fromOffset = int64(stRow.lastTranscriptBytes)
	}
	scan := ScanTranscriptState(in.TranscriptPath, fromOffset)
	stRow.turnCount = max(1, stRow.turnCount)
	stRow.lastInvocationNum = in.InvocationNum
	state, err := applyTranscriptScanCtx(ctx, st.SQLDB, d.now().Unix(), convID, rawPrompt, scan, origRow, stRow)
	if err != nil {
		return 1
	}
	if promptSum := SHA256PromptHex(rawPrompt); promptSum != "" {
		upsertPreInvocationStampCtx(ctx, d, st, convID, state.GenerationID, state.TurnCount, promptSum)
	}
	return max(1, state.TurnCount)
}

func isRefusedAutoInitDir(absDir string) bool {
	clean := filepath.Clean(absDir)
	if clean == "/" || clean == "." {
		return true
	}
	refused := []string{"/", os.TempDir(), os.Getenv("HOME")}
	if uh, err := os.UserHomeDir(); err == nil && uh != "" {
		refused = append(refused, uh)
	}
	for _, r := range refused {
		r = strings.TrimSpace(r)
		if r != "" && sameAutoInitPath(clean, filepath.Clean(r)) {
			return true
		}
	}
	return false
}

func sameAutoInitPath(a, b string) bool {
	if a == b {
		return true
	}
	ea, errA := filepath.EvalSymlinks(a)
	eb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && filepath.Clean(ea) == filepath.Clean(eb)
}
