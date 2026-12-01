package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	// VerifyStampRelPath is the workspace-relative path of the verification stamp.
	VerifyStampRelPath  = trail.VerifyStampRelPath
	stopNudgeStampRel   = ".agents/scratch/stop-nudge.stamp"
	maxVerifyStampBytes = 4096
)

type stopNudgeDoc struct {
	ConversationID string `json:"conversationId"`
	TreeSHA256     string `json:"treeSha256"`
	UpdatedAt      string `json:"updatedAt"`
}

var readOnlyStopRoles = []string{
	"reviewer",
	"security",
	"explorer",
	"research",
	"judge",
	"dreamer",
	"verifier",
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isReadOnlyStopRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	if r == "" {
		return false
	}
	for _, base := range readOnlyStopRoles {
		if r == base {
			return true
		}
		if rest, ok := strings.CutPrefix(r, base+"-"); ok && isASCIIDigits(strings.TrimPrefix(rest, "s")) {
			return true
		}
	}
	return false
}

func stopCtx(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func evaluateStopStamp(ctx context.Context, d Deps, home, dir string, in HookInput) (bool, string) {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false, ""
	}
	if HooksDisabledForHome(home, dir) || in.ContinuationActive || in.ExecutionNum > 0 {
		return false, ""
	}
	if strings.TrimSpace(in.Error) != "" || !isNormalStopTermination(in.TerminationReason) {
		return false, ""
	}
	root, _, ok := guard.FindGitRootFast(dir)
	if !ok || HooksDisabled(root) || trail.CheckScratchNoSymlinks(root) != nil {
		return false, ""
	}
	convID := strings.TrimSpace(in.ConversationID)
	if convID == "" {
		convID = "_default"
	}
	if shouldContinue, reason := stopIntentEvaluateVerify(ctx, d, root, convID); shouldContinue {
		return true, reason
	}
	return stopIntentEvaluateDrift(ctx, d, root, convID)
}

func stopIntentEvaluateVerify(ctx context.Context, d Deps, root, convID string) (bool, string) {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false, ""
	}
	state, err := guard.ComputeGoTreeState(root, ReadGitBranchReftable)
	if err != nil || len(state.DirtyGo) == 0 || verifyStampMatchesTree(root, state.TreeSHA256) {
		return false, ""
	}
	if ctx.Err() != nil {
		return false, ""
	}
	db, closeDB := stopIntentOpenLedgerDB(d, root)
	defer closeDB()
	role := stopEffectiveRole(ctx, db, convID)
	if ctx.Err() != nil {
		return false, ""
	}
	if !stopSessionRequiresVerify(ctx, d, root, convID, role, state.DirtyGo, db) {
		return false, ""
	}
	if !markStopNudgeOnceWithDB(ctx, root, convID, state.TreeSHA256, db) {
		return false, ""
	}
	return true, formatVerifyStampReason(state.DirtyGo, state.TreeSHA256)
}

func stopEffectiveRole(ctx context.Context, db *sql.DB, convID string) string {
	ctx = stopCtx(ctx)
	if role := strings.TrimSpace(hookSubagentMetaFromCtx(ctx).AgentName); role != "" {
		return role
	}
	return stopSessionRoleFromDB(ctx, db, convID)
}

func stopSessionRequiresVerify(ctx context.Context, d Deps, root, convID, role string, dirtyGo []string, db *sql.DB) bool {
	if isReadOnlyStopRole(role) {
		return sessionWroteDirtyGoWithDB(ctx, d, root, convID, dirtyGo, db)
	}
	return sessionTouchedDirtyGoWithDB(ctx, d, root, convID, dirtyGo, db)
}

func stopSessionRoleFromDB(ctx context.Context, db *sql.DB, convID string) string {
	ctx = stopCtx(ctx)
	if db == nil || convID == "" || convID == "_default" || ctx.Err() != nil {
		return ""
	}
	const q = `SELECT COALESCE(agent_role, '') FROM session_meta WHERE conversation_id = ?`
	var role string
	if err := db.QueryRowContext(ctx, q, convID).Scan(&role); err != nil {
		return ""
	}
	return strings.TrimSpace(role)
}

func stopIntentEvaluateDrift(ctx context.Context, d Deps, root, convID string) (bool, string) {
	ctx = stopCtx(ctx)
	if ctx.Err() != nil {
		return false, ""
	}
	// Check ctx role before disk/DB reads so read-only subagents fast-path out;
	// consult session_meta.agent_role only after confirming a live DRIFT/BLOCKED stamp.
	ctxRole := strings.TrimSpace(hookSubagentMetaFromCtx(ctx).AgentName)
	if isReadOnlyStopRole(ctxRole) {
		return false, ""
	}
	st, err := trail.ReadIntentStamp(root)
	if err != nil {
		return false, ""
	}
	verdict := strings.ToUpper(strings.TrimSpace(st.Verdict))
	if verdict != "DRIFT" && verdict != "BLOCKED" {
		return false, ""
	}
	db, closeDB := stopIntentOpenLedgerDB(d, root)
	defer closeDB()
	if ctxRole == "" && isReadOnlyStopRole(stopSessionRoleFromDB(ctx, db, convID)) {
		return false, ""
	}
	if !isIntentStampLiveForSession(ctx, root, st, db, convID) || !markStopNudgeOnceWithDB(ctx, root, convID, "intent:"+st.TreeSHA256, db) {
		return false, ""
	}
	return true, formatIntentDriftStopReason(st)
}

func stopIntentOpenLedgerDB(d Deps, root string) (*sql.DB, func()) {
	if d.ProjectDB == nil || d.OpenLedgerStore == nil {
		return nil, func() {}
	}
	if fi, err := os.Lstat(d.ProjectDB(root)); err != nil || !fi.Mode().IsRegular() {
		return nil, func() {}
	}
	st, _, err := d.OpenLedgerStore(root)
	if err != nil || st == nil {
		return nil, func() {}
	}
	if st.SQLDB == nil {
		st.Close()
		return nil, func() {}
	}
	return st.SQLDB, func() { st.Close() }
}

func formatIntentDriftStopReason(st trail.IntentStamp) string {
	verdict := strings.ToUpper(strings.TrimSpace(telemetry.Printable(st.Verdict)))
	if verdict != "DRIFT" && verdict != "BLOCKED" {
		verdict = "DRIFT"
	}
	summary := compassSanitizeText(st.Summary, 160)
	correction := compassSanitizeText(st.CourseCorrection, 160)
	var b strings.Builder
	fmt.Fprintf(&b, "[INTENT_DRIFT] live %s verdict=%s (untrusted summary only)", trail.IntentStampRelPath, verdict)
	if summary != "" {
		fmt.Fprintf(&b, ": %s", summary)
	}
	if correction != "" {
		fmt.Fprintf(&b, "; fix: %s", correction)
	}
	b.WriteString("; remediate drift and re-run fyr check-intent before finishing.")
	return telemetry.TruncateBytesUTF8(b.String(), compassMaxBytes)
}

func verifyStampMatchesTree(root, treeSHA string) bool {
	st, err := trail.ReadVerifyStamp(root)
	if err != nil {
		return false
	}
	sum := strings.TrimSpace(st.TreeSHA256)
	if sum == "" {
		sum = strings.TrimSpace(st.TreeSHA256Sn)
	}
	return sum != "" && strings.EqualFold(sum, treeSHA)
}

func formatVerifyStampReason(dirtyGo []string, treeSHA string) string {
	sample := telemetry.CleanPrintableSlice(dirtyGo, 80)
	extra := ""
	if len(sample) > 3 {
		extra = fmt.Sprintf(" (+%d more)", len(sample)-3)
		sample = sample[:3]
	}
	shortHash := treeSHA
	if len(shortHash) > 12 {
		shortHash = shortHash[:12]
	}
	return fmt.Sprintf("[VERIFY_STAMP] dirty Go files (%s%s) lack a matching %s for tree %s; ensure go vet ./... && go test -race ./... pass (or commit verified changes) before finishing.",
		strings.Join(sample, ", "), extra, VerifyStampRelPath, shortHash)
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

func isNormalStopTermination(reason string) bool {
	trimmed := strings.ToUpper(strings.TrimSpace(reason))
	trimmed = strings.TrimPrefix(trimmed, "EXECUTOR_TERMINATION_REASON_")
	return trimmed == "" || trimmed == "NO_TOOL_CALL"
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
		genID, turnCount, err := readledger.CurrentGenerationCtx(ctx, db, convID)
		if err != nil {
			return false
		}
		marked, err := MarkSessionSentinelOnceCtx(ctx, db, convID, genID, turnCount, stopVerifySentinel(treeSHA))
		return err == nil && marked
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
