package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/vet"
)

const hookDedupSentinelLine = -4

// MarkSessionSentinelOnceCtx records sentinel in read_ledger (start_line = -4,
// isolated from read/write/co-activity rows) for (convID, genID) using ctx and
// returns (true, nil) only on the first sighting in that compaction generation.
// Pre-exec context cancellation and database errors return (false, err); once
// INSERT OR IGNORE commits, RowsAffected is trusted directly.
func MarkSessionSentinelOnceCtx(ctx context.Context, db *sql.DB, convID string, genID, turnNum int, sentinel string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if db == nil || convID == "" || sentinel == "" {
		return true, nil
	}
	res, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at)
		 VALUES (?, ?, ?, ?, ?, '', ?, 1, ?)`,
		convID, genID, sentinel, hookDedupSentinelLine, hookDedupSentinelLine, max(1, turnNum), time.Now().Unix(),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// MarkSessionSentinelOnce records sentinel in read_ledger (start_line = -4, isolated
// from read/write/co-activity rows) for (conversationID, generationID) and
// returns true only on the first sighting in that compaction generation.
func MarkSessionSentinelOnce(db *sql.DB, convID string, genID, turnNum int, sentinel string) bool {
	marked, err := MarkSessionSentinelOnceCtx(context.Background(), db, convID, genID, turnNum, sentinel)
	if err != nil {
		return true
	}
	return marked
}

// filterSessionDedupTurn strips records, skills, unchanged AST slices, and
// unchanged ImprovedPrompt/Subtasks already injected earlier in the same
// compaction generation so Turn 2+ avoids redundant boilerplate while
// automatically re-priming after compaction increments generationID (ADR-521, ADR-543).
func filterSessionDedupTurn(db *sql.DB, convID string, genID, turnNum int, res *vet.Result, slice *vet.SliceResult, brainCtx *vet.TurnBrainContext) {
	if db == nil || convID == "" || res == nil || brainCtx == nil {
		return
	}
	if turnNum <= 1 {
		seedTurnDedupKeys(db, convID, genID, turnNum, res, slice, brainCtx)
		return
	}
	brainCtx.Memories = dedupRecords(db, convID, genID, turnNum, brainCtx.Memories, nil)
	brainCtx.Bugs = dedupRecords(db, convID, genID, turnNum, brainCtx.Bugs, nil)
	brainCtx.ADRs = dedupRecords(db, convID, genID, turnNum, brainCtx.ADRs, res.Conflicts)
	if brainCtx.ActivePlan != nil && brainCtx.ActivePlan.ID != "" {
		if !MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_rec__:"+brainCtx.ActivePlan.ID) {
			brainCtx.ActivePlan = nil
		}
	}
	res.MatchedRecords = vet.CollectMatchedRecords(*brainCtx)
	if len(res.Skills) > 0 {
		var kept []vet.SkillMeta
		for _, s := range res.Skills {
			if s.Name != "" && MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_skill__:"+s.Name) {
				kept = append(kept, s)
			}
		}
		res.Skills = kept
	}
	dedupTurnSliceAndImproved(db, convID, genID, turnNum, res, slice)
}

func seedTurnDedupKeys(db *sql.DB, convID string, genID, turnNum int, res *vet.Result, slice *vet.SliceResult, brainCtx *vet.TurnBrainContext) {
	for _, r := range vet.CollectMatchedRecords(*brainCtx) {
		if r.ID != "" {
			_ = MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_rec__:"+r.ID)
		}
	}
	for _, s := range res.Skills {
		if s.Name != "" {
			_ = MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_skill__:"+s.Name)
		}
	}
	if slice != nil {
		if h := dedupContentHash12(slice.Capsule); h != "" {
			_ = MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_slice__:"+h)
		}
	}
	if h := dedupContentHash12(res.ImprovedPrompt); h != "" {
		_ = MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_improved__:"+h)
	}
	if h := dedupSubtasksHash12(res.Subtasks); h != "" {
		_ = MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_subtasks__:"+h)
	}
}

func dedupTurnSliceAndImproved(db *sql.DB, convID string, genID, turnNum int, res *vet.Result, slice *vet.SliceResult) {
	if slice != nil {
		if h := dedupContentHash12(slice.Capsule); h != "" {
			if !MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_slice__:"+h) {
				slice.Capsule = ""
			}
		}
	}
	if h := dedupContentHash12(res.ImprovedPrompt); h != "" {
		if !MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_improved__:"+h) {
			res.ImprovedPrompt = ""
		}
	}
	if h := dedupSubtasksHash12(res.Subtasks); h != "" {
		if !MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_subtasks__:"+h) {
			res.Subtasks = nil
		}
	}
}

func dedupSubtasksHash12(subtasks []vet.SubtaskSlice) string {
	if len(subtasks) == 0 {
		return ""
	}
	norm := make([]vet.SubtaskSlice, len(subtasks))
	for i, s := range subtasks {
		norm[i] = vet.SubtaskSlice{
			ID:     strings.TrimSpace(s.ID),
			Role:   strings.TrimSpace(s.Role),
			Goal:   strings.TrimSpace(s.Goal),
			Files:  dedupTrimStrings(s.Files),
			Skills: dedupTrimStrings(s.Skills),
			Verify: strings.TrimSpace(s.Verify),
		}
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	return dedupContentHash12(string(b))
}

func dedupTrimStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	for _, item := range items {
		if t := strings.TrimSpace(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func dedupContentHash12(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	sum := SHA256PromptHex(trimmed)
	if len(sum) > 12 {
		return sum[:12]
	}
	return sum
}

func dedupRecords(db *sql.DB, convID string, genID, turnNum int, recs []vet.MatchedRecord, conflicts []string) []vet.MatchedRecord {
	if len(recs) == 0 {
		return nil
	}
	var kept []vet.MatchedRecord
	for _, r := range recs {
		if r.ID == "" {
			continue
		}
		if hasRecordConflict(r.ID, conflicts) || MarkSessionSentinelOnce(db, convID, genID, turnNum, "__vet_rec__:"+r.ID) {
			kept = append(kept, r)
		}
	}
	return kept
}

func hasRecordConflict(id string, conflicts []string) bool {
	if id == "" || len(conflicts) == 0 {
		return false
	}
	for _, c := range conflicts {
		if strings.Contains(c, id) {
			return true
		}
	}
	return false
}
