package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	churnSameFileWarnAt   = 5
	churnSameFileBreakAt  = 8
	churnThrashWarnCycles = 3
	churnThrashBreakAt    = 4
)

type churnThrashRow struct {
	tool      string
	completed int
	isError   int
}

func churnEvaluateBreach(ctx context.Context, st *Store, evalIn watchdogEvalInput) (string, string) {
	if ctx.Err() != nil || st == nil || st.SQLDB == nil || evalIn.exempt || churnIsExemptTargetPath(evalIn.targetPath) {
		return "", ""
	}
	if evalIn.normTool != "write_or_edit" && evalIn.normTool != "run_command" {
		return "", ""
	}
	sinceSeq, sinceMS := churnResetBoundary(ctx, st, evalIn.convID, evalIn.turnNum, evalIn.root)
	if ctx.Err() != nil {
		return "", ""
	}
	genID, _ := readledger.CurrentGeneration(st.SQLDB, evalIn.convID)
	editCount := churnCountSameFileEdits(ctx, st, evalIn, sinceSeq, sinceMS)
	cycles := churnCountEditFailThrash(ctx, st, evalIn, sinceSeq, sinceMS)
	if deny := churnCheckDeny(st, evalIn, genID, editCount, cycles); deny != "" {
		return deny, ""
	}
	return "", churnCheckWarn(st, evalIn, genID, editCount, cycles)
}

func churnIsExemptTargetPath(targetPath string) bool {
	if targetPath == "" {
		return false
	}
	rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(targetPath)), "./")
	if strings.HasPrefix(rel, ".agents/scratch/agents/") || rel == "TODO.md" {
		return true
	}
	base := path.Base(rel)
	return strings.HasPrefix(base, "PLAN") && strings.HasSuffix(base, ".md")
}

func churnResetBoundary(ctx context.Context, st *Store, convID string, turnNum int, root string) (int64, int64) {
	var sinceSeq int64
	_ = st.SQLDB.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM watchdog_ring WHERE conversation_id = ? AND turn_num = ? AND tool = 'run_command' AND completed = 1 AND is_error = 0`,
		convID, turnNum,
	).Scan(&sinceSeq)
	var sinceMS int64
	if root != "" {
		if stamp, err := trail.ReadIntentStamp(root); err == nil && stamp.UpdatedAtMS > 0 {
			sinceMS = stamp.UpdatedAtMS
		}
	}
	return sinceSeq, sinceMS
}

func churnCountSameFileEdits(ctx context.Context, st *Store, evalIn watchdogEvalInput, sinceSeq, sinceMS int64) int {
	if evalIn.normTool != "write_or_edit" || evalIn.targetPath == "" {
		return 0
	}
	var prior int
	_ = st.SQLDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM watchdog_ring WHERE conversation_id = ? AND turn_num = ? AND tool = 'write_or_edit' AND target_path = ? AND seq > ? AND (? <= 0 OR ts_ms > ?)`,
		evalIn.convID, evalIn.turnNum, evalIn.targetPath, sinceSeq, sinceMS, sinceMS,
	).Scan(&prior)
	return prior + 1
}

func churnCountEditFailThrash(ctx context.Context, st *Store, evalIn watchdogEvalInput, sinceSeq, sinceMS int64) int {
	rows, err := st.SQLDB.QueryContext(ctx,
		`SELECT tool, completed, is_error FROM watchdog_ring WHERE conversation_id = ? AND turn_num = ? AND tool IN ('write_or_edit', 'run_command') AND seq > ? AND (? <= 0 OR ts_ms > ?) ORDER BY seq ASC`,
		evalIn.convID, evalIn.turnNum, sinceSeq, sinceMS, sinceMS,
	)
	if err != nil {
		return 0
	}
	defer rows.Close()
	sawEdit, cycles := false, 0
	for rows.Next() {
		var r churnThrashRow
		if rows.Scan(&r.tool, &r.completed, &r.isError) != nil {
			continue
		}
		if r.tool == "write_or_edit" {
			sawEdit = true
			continue
		}
		if r.tool == "run_command" && r.completed == 1 && r.isError == 1 && sawEdit {
			cycles++
			sawEdit = false
		}
	}
	return cycles
}

func churnCheckDeny(st *Store, evalIn watchdogEvalInput, genID, editCount, cycles int) string {
	if editCount >= churnSameFileBreakAt {
		sent := fmt.Sprintf("__churn_break__:t%d:%s", evalIn.turnNum, churnShortHash(evalIn.targetPath))
		if MarkSessionSentinelOnce(st.SQLDB, evalIn.convID, genID, evalIn.turnNum, sent) {
			return fmt.Sprintf("[CHURN_BREAKER] %s edited %d times this turn without passing checks; pause, run fyr check-intent, or change approach.", evalIn.targetPath, editCount)
		}
	}
	if cycles >= churnThrashBreakAt {
		sent := fmt.Sprintf("__thrash_break__:t%d:c%d", evalIn.turnNum, cycles)
		if MarkSessionSentinelOnce(st.SQLDB, evalIn.convID, genID, evalIn.turnNum, sent) {
			return fmt.Sprintf("[CHURN_BREAKER] %d edit-fail thrash cycles this turn without a passing check; pause, run fyr check-intent, or change approach.", cycles)
		}
	}
	return ""
}

func churnCheckWarn(st *Store, evalIn watchdogEvalInput, genID, editCount, cycles int) string {
	var fileWarn, thrashWarn string
	if editCount >= churnSameFileWarnAt && editCount < churnSameFileBreakAt {
		sent := fmt.Sprintf("__churn_warn__:t%d:%s", evalIn.turnNum, churnShortHash(evalIn.targetPath))
		if MarkSessionSentinelOnce(st.SQLDB, evalIn.convID, genID, evalIn.turnNum, sent) {
			fileWarn = fmt.Sprintf("[CHURN_WARN] %s edited %d times this turn without a passing check; re-read goal or run fyr check-intent.", evalIn.targetPath, editCount)
		}
	}
	if cycles >= churnThrashWarnCycles && cycles < churnThrashBreakAt {
		sent := fmt.Sprintf("__thrash_warn__:t%d:c%d", evalIn.turnNum, cycles)
		if MarkSessionSentinelOnce(st.SQLDB, evalIn.convID, genID, evalIn.turnNum, sent) {
			thrashWarn = fmt.Sprintf("[CHURN_WARN] %d edit-fail thrash cycles this turn without a passing check; re-read goal or run fyr check-intent.", cycles)
		}
	}
	return wdJoinReasons(fileWarn, thrashWarn)
}

func churnShortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:16]
}
