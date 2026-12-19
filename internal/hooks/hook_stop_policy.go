package hooks

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/trail"
)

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

func isNonEmptyASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isReadOnlyStopRole(role string) bool {
	if !isNonEmptyASCII(role) {
		return false
	}
	trimmed := strings.TrimSpace(role)
	if trimmed == "" {
		return false
	}
	r := strings.ToLower(trimmed)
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
	if err != nil || len(state.DirtyGo) == 0 || verifyStampMatchesTree(root, state.TreeSHA256) || verifyLockMatchesLiveRun(root, state.TreeSHA256, d.now()) {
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
	if !markStopNudgeOnceWithDB(ctx, d, root, convID, state.TreeSHA256, db) {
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
	if !isIntentStampLiveForSession(ctx, root, st, db, convID) || !markStopNudgeOnceWithDB(ctx, d, root, convID, "intent:"+st.TreeSHA256, db) {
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

func isNormalStopTermination(reason string) bool {
	trimmed := strings.ToUpper(strings.TrimSpace(reason))
	trimmed = strings.TrimPrefix(trimmed, "EXECUTOR_TERMINATION_REASON_")
	return trimmed == "" || trimmed == "NO_TOOL_CALL"
}
