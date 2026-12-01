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

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	// VerifyStampRelPath is the workspace-relative path of the verification stamp.
	VerifyStampRelPath   = trail.VerifyStampRelPath
	stopNudgeStampRel    = ".agents/scratch/stop-nudge.stamp"
	maxVerifyStampBytes  = 4096
	maxStopNudgeErrBytes = 120
)

type stopNudgeDoc struct {
	ConversationID string `json:"conversationId"`
	TreeSHA256     string `json:"treeSha256"`
	UpdatedAt      string `json:"updatedAt"`
}

type stopNudgeTelemetryWriterCtx struct{}

func withStopNudgeTelemetryWriter(ctx context.Context, w io.Writer) context.Context {
	return context.WithValue(stopCtx(ctx), stopNudgeTelemetryWriterCtx{}, w)
}

func stopNudgeTelemetryWriter(ctx context.Context) io.Writer {
	if w, ok := stopCtx(ctx).Value(stopNudgeTelemetryWriterCtx{}).(io.Writer); ok && w != nil {
		return w
	}
	return os.Stderr
}

func logStopNudgeDBError(ctx context.Context, stage string, err error) {
	w := stopNudgeTelemetryWriter(ctx)
	if w == nil {
		return
	}
	msg := ""
	if err != nil {
		msg = compassSanitizeText(err.Error(), maxStopNudgeErrBytes)
	}
	if msg == "" {
		msg = "unknown error"
	}
	_, _ = fmt.Fprintf(w, "fyr: stop_nudge_db_fallback stage=%s fallback=file_stamp err=%q\n", stage, msg)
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

func markStopNudgeOnceWithDB(ctx context.Context, root, convID, treeSHA string, db *sql.DB) bool {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false
	}
	if db != nil {
		marked, handled := markStopNudgeInDB(ctx, db, convID, treeSHA)
		if handled {
			return marked
		}
		if ctx.Err() != nil {
			return false
		}
	}
	return markStopNudgeInFile(ctx, root, convID, treeSHA)
}

func markStopNudgeInDB(ctx context.Context, db *sql.DB, convID, treeSHA string) (marked, handled bool) {
	genID, turnCount, err := readledger.CurrentGenerationCtx(ctx, db, convID)
	if err != nil {
		if ctx.Err() != nil {
			return false, true
		}
		logStopNudgeDBError(ctx, "current_generation", err)
		return false, false
	}
	marked, err = MarkSessionSentinelOnceCtx(ctx, db, convID, genID, turnCount, stopVerifySentinel(treeSHA))
	if err != nil {
		if ctx.Err() != nil {
			return false, true
		}
		logStopNudgeDBError(ctx, "mark_sentinel", err)
		return false, false
	}
	return marked, true
}

func markStopNudgeInFile(ctx context.Context, root, convID, treeSHA string) bool {
	if ctx.Err() != nil {
		return false
	}
	nudgePath := filepath.Join(root, filepath.FromSlash(stopNudgeStampRel))
	if data, ok := readSmallRegularFile(nudgePath, maxVerifyStampBytes); ok {
		var prev stopNudgeDoc
		if json.Unmarshal(data, &prev) == nil && prev.ConversationID == convID && strings.EqualFold(prev.TreeSHA256, treeSHA) {
			return false
		}
	}
	if ctx.Err() != nil {
		return false
	}
	payload, err := json.Marshal(stopNudgeDoc{
		ConversationID: convID,
		TreeSHA256:     treeSHA,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
	})
	if err == nil {
		_ = WriteScratchStampAtomic(nudgePath, append(payload, '\n'))
	}
	return true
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
