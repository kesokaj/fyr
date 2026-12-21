package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	// VerifyStampRelPath is the workspace-relative path of the verification stamp.
	VerifyStampRelPath   = trail.VerifyStampRelPath
	stopNudgeStampRel    = ".agents/scratch/stop-nudge.stamp"
	maxVerifyStampBytes  = 4096
	maxStopNudgeErrBytes = 120
	maxStopNudgeEntries  = 8
)

type stopNudgeEntry struct {
	ConversationID string `json:"conversationId"`
	Key            string `json:"key"`
	UpdatedAt      string `json:"updatedAt"`
}

type stopNudgeDoc struct {
	ConversationID string           `json:"conversationId,omitempty"`
	TreeSHA256     string           `json:"treeSha256,omitempty"`
	UpdatedAt      string           `json:"updatedAt,omitempty"`
	Entries        []stopNudgeEntry `json:"entries,omitempty"`
}

func logStopNudgeTelemetry(stderr io.Writer, event, stage, detail string, err error) {
	w := stderr
	if w == nil {
		w = os.Stderr
	}
	msg := ""
	if err != nil {
		msg = compassSanitizeText(err.Error(), maxStopNudgeErrBytes)
	}
	if msg == "" {
		msg = "unknown error"
	}
	_, _ = fmt.Fprintf(w, "fyr: %s stage=%s %s err=%q\n", event, stage, detail, msg)
}

func stopDirtySet(dirtyGo []string) map[string]bool {
	dirty := make(map[string]bool, len(dirtyGo))
	for _, rel := range dirtyGo {
		dirty[rel] = true
	}
	return dirty
}

func stopRelPath(d Deps, root, resolved string) string {
	if d.RelPathInRepo != nil {
		return d.RelPathInRepo(root, resolved)
	}
	return readledger.RelDisplayPath(root, resolved)
}

func isLedgerWriteRow(startLine int, sha string) bool {
	return startLine == -1 || startLine == readledger.PendingLine || (startLine == 0 && sha == "")
}

func triggerStopIndex(ctx context.Context, d Deps, o Options, dir string, in HookInput) {
	ctx = stopCtx(ctx)
	if o.StopIndex == nil || ctx.Err() != nil {
		return
	}
	if HooksDisabledForHome(o.Home, dir) || in.ContinuationActive || in.ExecutionNum > 0 {
		return
	}
	root, _, ok := guard.FindGitRootFast(dir)
	if !ok || HooksDisabled(root) || trail.CheckScratchNoSymlinks(root) != nil {
		return
	}
	convID := strings.TrimSpace(in.ConversationID)
	if convID == "" {
		convID = "_default"
	}
	if !sessionHasAnyWriteRow(ctx, d, root, convID) {
		return
	}
	now := d.now()
	if o.NowFunc != nil {
		now = o.NowFunc()
	}
	o.StopIndex(ctx, o.Home, root, now)
}

func sessionHasAnyWriteRow(ctx context.Context, d Deps, root, convID string) bool {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false
	}
	db, closeDB := stopIntentOpenLedgerDB(d, root)
	defer closeDB()
	if db == nil {
		return false
	}
	matched, _ := scanStopLedgerRows(ctx, db, convID, func(_ string, sha string, startLine int) bool {
		return isLedgerWriteRow(startLine, sha)
	})
	return matched
}

func scanStopLedgerRows(ctx context.Context, db *sql.DB, convID string, match func(resolved, sha string, startLine int) bool) (bool, bool) {
	ctx = stopCtx(ctx)
	rows, err := db.QueryContext(ctx, `SELECT resolved_path, start_line, sha256 FROM read_ledger WHERE conversation_id = ?`, convID)
	if err != nil {
		return false, false
	}
	defer rows.Close()
	for rows.Next() {
		if ctx.Err() != nil {
			return false, false
		}
		var resolved, sha string
		var startLine int
		if rows.Scan(&resolved, &startLine, &sha) != nil {
			continue
		}
		if match(resolved, sha, startLine) {
			return true, true
		}
	}
	return false, true
}

// sessionWroteDirtyGoWithDB reports whether a canonical read-only role recorded
// a write row in read_ledger against any currently dirty Go file. When db == nil
// (no project ledger DB exists, e.g. scratch or unindexed worktrees), it
// intentionally fails open and returns false so read-only audit subagents are
// not blocked by unrelated parent-workspace edits (PRD R3); write-capable and
// unknown roles use sessionTouchedDirtyGoWithDB and remain fail-closed.
func sessionWroteDirtyGoWithDB(ctx context.Context, d Deps, root, convID string, dirtyGo []string, db *sql.DB) bool {
	ctx = stopCtx(ctx)
	if db == nil || ctx.Err() != nil {
		return false
	}
	dirty := stopDirtySet(dirtyGo)
	matched, _ := scanStopLedgerRows(ctx, db, convID, func(resolved, sha string, startLine int) bool {
		return dirty[stopRelPath(d, root, resolved)] && isLedgerWriteRow(startLine, sha)
	})
	return matched
}

func sessionTouchedDirtyGoWithDB(ctx context.Context, d Deps, root, convID string, dirtyGo []string, db *sql.DB) bool {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false
	}
	if db == nil {
		return true
	}
	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM read_ledger`).Scan(&total); err != nil {
		return ctx.Err() == nil
	}
	if total == 0 {
		return true
	}
	dirty := stopDirtySet(dirtyGo)
	matched, ok := scanStopLedgerRows(ctx, db, convID, func(resolved, sha string, startLine int) bool {
		return ledgerRowTouchedDirty(d, root, resolved, sha, startLine, dirty)
	})
	if !ok {
		return ctx.Err() == nil
	}
	return matched
}

func ledgerRowTouchedDirty(d Deps, root, resolved, sha string, startLine int, dirty map[string]bool) bool {
	rel := stopRelPath(d, root, resolved)
	if !dirty[rel] {
		return false
	}
	if isLedgerWriteRow(startLine, sha) {
		return true
	}
	if sha == "" {
		return false
	}
	cur, _, _, _ := readledger.ReadFileDigestAndLines(filepath.Join(root, filepath.FromSlash(rel)))
	return cur != "" && cur != sha
}

func stopVerifySentinel(treeSHA string) string {
	short := strings.ToLower(strings.TrimSpace(treeSHA))
	if len(short) > 16 {
		short = short[:16]
	}
	return "stop_verify:" + short
}

func markStopNudgeOnceWithDB(ctx context.Context, d Deps, root, convID, key string, db *sql.DB) bool {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false
	}
	if db != nil {
		marked, handled := markStopNudgeInDB(ctx, d.stderr(), db, convID, key)
		if handled {
			return marked
		}
		if ctx.Err() != nil {
			return false
		}
	}
	return markStopNudgeInFile(ctx, d, root, convID, key)
}

func markStopNudgeInDB(ctx context.Context, stderr io.Writer, db *sql.DB, convID, key string) (marked, handled bool) {
	genID, turnCount, err := readledger.CurrentGenerationCtx(ctx, db, convID)
	if err != nil {
		if ctx.Err() != nil {
			return false, true
		}
		logStopNudgeTelemetry(stderr, "stop_nudge_db_fallback", "current_generation", "fallback=file_stamp", err)
		return false, false
	}
	marked, err = MarkSessionSentinelOnceCtx(ctx, db, convID, genID, turnCount, stopVerifySentinel(key))
	if err != nil {
		if ctx.Err() != nil {
			return false, true
		}
		logStopNudgeTelemetry(stderr, "stop_nudge_db_fallback", "mark_sentinel", "fallback=file_stamp", err)
		return false, false
	}
	return marked, true
}

func readStopNudgeEntries(path string) []stopNudgeEntry {
	data, ok := readSmallRegularFile(path, maxVerifyStampBytes)
	if !ok {
		return nil
	}
	var doc stopNudgeDoc
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	entries := make([]stopNudgeEntry, 0, len(doc.Entries)+1)
	for _, e := range doc.Entries {
		if e.ConversationID != "" && e.Key != "" {
			entries = append(entries, e)
		}
	}
	if doc.ConversationID != "" && doc.TreeSHA256 != "" && !hasStopNudgeEntry(entries, doc.ConversationID, doc.TreeSHA256) {
		entries = append(entries, stopNudgeEntry{
			ConversationID: doc.ConversationID,
			Key:            doc.TreeSHA256,
			UpdatedAt:      doc.UpdatedAt,
		})
	}
	return entries
}

func hasStopNudgeEntry(entries []stopNudgeEntry, convID, key string) bool {
	for _, e := range entries {
		if e.ConversationID == convID && strings.EqualFold(e.Key, key) {
			return true
		}
	}
	return false
}

func parseStopNudgeTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return t
}

func trimStopNudgeEntries(entries []stopNudgeEntry, limit int) []stopNudgeEntry {
	for len(entries) > limit {
		oldest := 0
		oldestTime := parseStopNudgeTime(entries[0].UpdatedAt)
		for i := 1; i < len(entries); i++ {
			if t := parseStopNudgeTime(entries[i].UpdatedAt); t.Before(oldestTime) {
				oldest = i
				oldestTime = t
			}
		}
		entries = append(entries[:oldest], entries[oldest+1:]...)
	}
	return entries
}

func markStopNudgeInFile(ctx context.Context, d Deps, root, convID, key string) bool {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false
	}
	nudgePath := filepath.Join(root, filepath.FromSlash(stopNudgeStampRel))
	entries := readStopNudgeEntries(nudgePath)
	if hasStopNudgeEntry(entries, convID, key) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	entries = append(entries, stopNudgeEntry{
		ConversationID: convID,
		Key:            key,
		UpdatedAt:      d.now().UTC().Format(time.RFC3339),
	})
	entries = trimStopNudgeEntries(entries, maxStopNudgeEntries)
	payload, err := marshalBoundedStopNudge(entries)
	if err != nil {
		logStopNudgeTelemetry(d.stderr(), "stop_nudge_file_write_error", "marshal_stamp", "action=fail_open", err)
		return false
	}
	if err := WriteScratchStampAtomic(nudgePath, append(payload, '\n')); err != nil {
		logStopNudgeTelemetry(d.stderr(), "stop_nudge_file_write_error", "write_stamp", "action=fail_open", err)
		return false
	}
	return true
}

func marshalBoundedStopNudge(entries []stopNudgeEntry) ([]byte, error) {
	for {
		payload, err := json.Marshal(stopNudgeDoc{Entries: entries})
		if err != nil || len(payload)+1 <= maxVerifyStampBytes {
			return payload, err
		}
		if len(entries) <= 1 {
			return nil, fmt.Errorf("stop nudge stamp exceeds %d bytes", maxVerifyStampBytes)
		}
		entries = trimStopNudgeEntries(entries, len(entries)-1)
	}
}

func readSmallRegularFile(path string, maxBytes int64) ([]byte, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxBytes {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

// WriteScratchStampAtomic writes data to target via temp-file + chmod 0600 + rename, refusing symlinks.
func WriteScratchStampAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink stamp %s", target)
	}
	tmp, err := os.CreateTemp(dir, ".stamp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}
