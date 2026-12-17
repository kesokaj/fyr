package search

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

func runChurnPreInv(t *testing.T, home, dir, convID, prompt string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"hook_event_name": "pre-invocation",
		"conversation_id": convID,
		"workspace_paths": []string{dir},
		"invocation_num":  0,
		"last_user_input": prompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunHook(Options{Home: home, Dir: dir, Hook: "pre-invocation", hookDeadline: testHookDeadline}, bytes.NewReader(raw), &out); err != nil {
		t.Fatalf("pre-invocation(%s): %v", convID, err)
	}
}

func runChurnEdit(t *testing.T, home, dir, convID, relPath string, seq int, extra ...func(map[string]any)) HookDecisionOutput {
	t.Helper()
	args := map[string]any{
		"TargetFile":  filepath.Join(dir, filepath.FromSlash(relPath)),
		"CodeContent": fmt.Sprintf("package main\n\nfunc v%d() int { return %d }\n", seq, seq),
	}
	return runWatchdogPre(t, home, dir, convID, "write_file", args, extra...)
}

func TestChurnBreakerSameFileAndReset(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "a.go", "package main\n")
	writeFile(t, dir, "b.go", "package main\n")
	writeFile(t, dir, "TODO.md", "# TODO\n")
	writeFile(t, dir, "PLAN-demo.md", "# Plan\n")
	commitAll(t, dir, "seed churn files")
	seedWatchdogSummaryDB(t, home)

	// 1. TDD control: 3 edits + passing run_command + 2 more edits -> 0 warns/denies.
	for i := 1; i <= 3; i++ {
		if dec := runChurnEdit(t, home, dir, "conv-tdd-ctrl", "a.go", i); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("tdd edit %d: got %+v, want clean allow", i, dec)
		}
		writeFile(t, dir, "a.go", fmt.Sprintf("package main\n\nfunc v%d() int { return %d }\n", i, i))
		runWatchdogPost(t, home, dir, "conv-tdd-ctrl", "write_file", map[string]any{"TargetFile": filepath.Join(dir, "a.go")}, "", "", "")
	}
	passCmd := map[string]any{"CommandLine": "go test ./..."}
	if dec := runWatchdogPre(t, home, dir, "conv-tdd-ctrl", "run_command", passCmd, func(p map[string]any) { p["toolCallId"] = "tc-pass-1" }); dec.Decision != "allow" || dec.Reason != "" {
		t.Fatalf("tdd pass cmd pre: %+v", dec)
	}
	runWatchdogPost(t, home, dir, "conv-tdd-ctrl", "run_command", passCmd, "", "tc-pass-1", "")
	for i := 4; i <= 5; i++ {
		if dec := runChurnEdit(t, home, dir, "conv-tdd-ctrl", "a.go", i); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("post-pass edit %d: got %+v, want clean allow", i, dec)
		}
		writeFile(t, dir, "a.go", fmt.Sprintf("package main\n\nfunc v%d() int { return %d }\n", i, i))
	}

	// Verify watchdog_ring enrichment on passing PostToolUse & write_or_edit.
	db := openDB(t, dir)
	var completed, isErr, turnNum int
	var tsMS int64
	if err := db.QueryRow(`SELECT completed, is_error, turn_num, ts_ms FROM watchdog_ring WHERE conversation_id = 'conv-tdd-ctrl' AND tool_call_id = 'tc-pass-1'`).Scan(&completed, &isErr, &turnNum, &tsMS); err != nil {
		t.Fatalf("query tc-pass-1: %v", err)
	}
	if completed != 1 || isErr != 0 || turnNum != 1 || tsMS <= 0 {
		t.Fatalf("tc-pass-1 row = (completed=%d, is_error=%d, turn_num=%d, ts_ms=%d), want (1, 0, 1, >0)", completed, isErr, turnNum, tsMS)
	}
	var editTarget string
	var editTurn int
	if err := db.QueryRow(`SELECT target_path, turn_num FROM watchdog_ring WHERE conversation_id = 'conv-tdd-ctrl' AND tool = 'write_or_edit' ORDER BY seq DESC LIMIT 1`).Scan(&editTarget, &editTurn); err != nil {
		t.Fatalf("query write_or_edit target_path: %v", err)
	}
	if editTarget != "a.go" || editTurn != 1 {
		t.Fatalf("write_or_edit row = (%q, %d), want (\"a.go\", 1)", editTarget, editTurn)
	}

	// 2. 5 warn / 8 one-shot break + 9th non-deadlock allow.
	for i := 1; i <= 4; i++ {
		if dec := runChurnEdit(t, home, dir, "conv-churn-8", "b.go", i); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("churn edit %d: got %+v, want clean allow", i, dec)
		}
		writeFile(t, dir, "b.go", fmt.Sprintf("package main\n\nfunc v%d() int { return %d }\n", i, i))
	}
	dec5 := runChurnEdit(t, home, dir, "conv-churn-8", "b.go", 5)
	if dec5.Decision != "allow" || !strings.Contains(dec5.Reason, "[CHURN_WARN]") || !strings.Contains(dec5.Reason, "b.go") {
		t.Fatalf("churn edit 5: got %+v, want allow with [CHURN_WARN]", dec5)
	}
	writeFile(t, dir, "b.go", "package main\n\nfunc v5() int { return 5 }\n")
	for i := 6; i <= 7; i++ {
		if dec := runChurnEdit(t, home, dir, "conv-churn-8", "b.go", i); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("churn edit %d (warn deduped): got %+v, want clean allow", i, dec)
		}
		writeFile(t, dir, "b.go", fmt.Sprintf("package main\n\nfunc v%d() int { return %d }\n", i, i))
	}
	dec8 := runChurnEdit(t, home, dir, "conv-churn-8", "b.go", 8)
	if dec8.Decision != "deny" || !strings.Contains(dec8.Reason, "[CHURN_BREAKER]") || !strings.Contains(dec8.Reason, "b.go") {
		t.Fatalf("churn edit 8: got %+v, want deny [CHURN_BREAKER]", dec8)
	}
	dec9 := runChurnEdit(t, home, dir, "conv-churn-8", "b.go", 8)
	if dec9.Decision != "allow" {
		t.Fatalf("churn edit 9 (non-deadlock retry): got %+v, want allow", dec9)
	}

	// 3. Uncompleted run_command does NOT reset churn; confirmed passing run_command DOES reset.
	for i := 1; i <= 4; i++ {
		_ = runChurnEdit(t, home, dir, "conv-uncomp", "new_uncomp.go", i)
	}
	_ = runWatchdogPre(t, home, dir, "conv-uncomp", "run_command", map[string]any{"CommandLine": "go test ./..."}) // no PostToolUse
	if dec := runChurnEdit(t, home, dir, "conv-uncomp", "new_uncomp.go", 5); dec.Decision != "allow" || !strings.Contains(dec.Reason, "[CHURN_WARN]") {
		t.Fatalf("uncompleted run_command must not reset churn: got %+v", dec)
	}

	for i := 1; i <= 4; i++ {
		_ = runChurnEdit(t, home, dir, "conv-pass-win", "new_pass.go", i)
	}
	_ = runWatchdogPre(t, home, dir, "conv-pass-win", "run_command", map[string]any{"CommandLine": "go test ./..."}, func(p map[string]any) { p["toolCallId"] = "tc-win-pass" })
	runWatchdogPost(t, home, dir, "conv-pass-win", "run_command", map[string]any{"CommandLine": "go test ./..."}, "", "tc-win-pass", "")
	for i := 5; i <= 8; i++ {
		if dec := runChurnEdit(t, home, dir, "conv-pass-win", "new_pass.go", i); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("post-pass reset edit %d: got %+v, want clean allow", i, dec)
		}
	}

	// 4. Valid intent-check.stamp ts_ms resets churn; symlinked stamp is ignored.
	for i := 1; i <= 4; i++ {
		_ = runChurnEdit(t, home, dir, "conv-stamp-win", "new_stamp.go", i)
	}
	var lastTSMS int64
	if err := db.QueryRow(`SELECT MAX(ts_ms) FROM watchdog_ring WHERE conversation_id = 'conv-stamp-win'`).Scan(&lastTSMS); err != nil {
		t.Fatal(err)
	}
	for time.Now().UnixMilli() <= lastTSMS {
		time.Sleep(2 * time.Millisecond)
	}
	stampTS := time.Now().UnixMilli()
	if _, err := trail.WriteIntentStamp(dir, trail.IntentStamp{
		TreeSHA256:   "tree-1",
		IntentSHA256: "intent-1",
		Verdict:      "ALIGNED",
		Confidence:   "high",
		Summary:      "aligned",
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		UpdatedAtMS:  stampTS,
	}); err != nil {
		t.Fatalf("WriteIntentStamp: %v", err)
	}
	for time.Now().UnixMilli() <= stampTS {
		time.Sleep(2 * time.Millisecond)
	}
	for i := 5; i <= 8; i++ {
		if dec := runChurnEdit(t, home, dir, "conv-stamp-win", "new_stamp.go", i); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("post-stamp reset edit %d: got %+v, want clean allow", i, dec)
		}
	}

	// Symlinked intent-check.stamp must not reset churn.
	stampDir := setupHookRepo(t)
	evilTarget := filepath.Join(t.TempDir(), "evil-stamp.json")
	if err := os.WriteFile(evilTarget, []byte(`{"updatedAtMs":9999999999999,"verdict":"ALIGNED","confidence":"high","summary":"ok","treeSha256":"t","intentSha256":"i","updatedAt":"2026-11-29T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stampDir, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evilTarget, filepath.Join(stampDir, filepath.FromSlash(trail.IntentStampRelPath))); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		_ = runChurnEdit(t, home, stampDir, "conv-sym-stamp", "sym.go", i)
	}
	if dec := runChurnEdit(t, home, stampDir, "conv-sym-stamp", "sym.go", 5); dec.Decision != "allow" || !strings.Contains(dec.Reason, "[CHURN_WARN]") {
		t.Fatalf("symlinked stamp must not reset churn: got %+v, want [CHURN_WARN]", dec)
	}

	// 5. Exempt paths: TODO.md, PLAN*.md, .agents/scratch/agents/**.
	for _, exPath := range []string{"TODO.md", "PLAN-demo.md", ".agents/scratch/agents/worker.md"} {
		conv := "conv-ex-" + exPath
		for i := 1; i <= 9; i++ {
			if dec := runChurnEdit(t, home, dir, conv, exPath, i); dec.Decision != "allow" || dec.Reason != "" {
				t.Fatalf("exempt path %s edit %d: got %+v, want clean allow", exPath, i, dec)
			}
		}
	}

	// 6. Subagent session_meta.turn_count = 0 unifies to turn_num = 1, and budgetWarn + churnWarn join with "; ".
	if dec := runChurnEdit(t, home, dir, "conv-self", "join.go", 1); dec.Decision != "allow" {
		t.Fatalf("conv-self init: %+v", dec)
	}
	var selfTurn int
	if err := db.QueryRow(`SELECT turn_num FROM watchdog_ring WHERE conversation_id = 'conv-self' ORDER BY seq DESC LIMIT 1`).Scan(&selfTurn); err != nil || selfTurn != 1 {
		t.Fatalf("pre-vet subagent turn_num = %d (err=%v), want 1", selfTurn, err)
	}
	for i := 2; i <= 4; i++ {
		_ = runChurnEdit(t, home, dir, "conv-self", "join.go", i)
	}
	_, _ = db.Exec(`UPDATE session_meta SET tool_calls = 90 WHERE conversation_id = 'conv-self'`)
	decJoin := runChurnEdit(t, home, dir, "conv-self", "join.go", 5)
	if decJoin.Decision != "allow" || !strings.Contains(decJoin.Reason, "[SUBAGENT_BUDGET_WARN]") || !strings.Contains(decJoin.Reason, "[CHURN_WARN]") || !strings.Contains(decJoin.Reason, "; ") {
		t.Fatalf("joined warn mismatch: %+v", decJoin)
	}
}

func TestChurnBreakerEditFailThrash(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	seedWatchdogSummaryDB(t, home)

	// 1. Pure failing distinct run_commands without prior write_or_edit must NOT trigger edit-fail thrash.
	for i := 1; i <= 4; i++ {
		cmd := map[string]any{"CommandLine": fmt.Sprintf("false %d", i)}
		id := fmt.Sprintf("pure-fail-%d", i)
		if dec := runWatchdogPre(t, home, dir, "conv-pure-fail", "run_command", cmd, func(p map[string]any) { p["toolCallId"] = id }); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("pure fail %d: got %+v", i, dec)
		}
		runWatchdogPost(t, home, dir, "conv-pure-fail", "run_command", cmd, "exit 1", id, "")
	}
	if dec := runWatchdogPre(t, home, dir, "conv-pure-fail", "run_command", map[string]any{"CommandLine": "false 5"}); dec.Decision != "allow" || dec.Reason != "" {
		t.Fatalf("pure fail 5 should not trigger thrash: %+v", dec)
	}

	// 2. Edit-fail thrash: 3 cycles warn, 4 cycles one-shot break + non-deadlock + dec.Reason join.
	for c := 1; c <= 3; c++ {
		if dec := runChurnEdit(t, home, dir, "conv-thrash", fmt.Sprintf("f%d.go", c), c); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("thrash cycle %d edit: got %+v, want clean allow", c, dec)
		}
		cmd := map[string]any{"CommandLine": fmt.Sprintf("go test -run TestFail%d", c)}
		cid := fmt.Sprintf("tc-thrash-%d", c)
		if dec := runWatchdogPre(t, home, dir, "conv-thrash", "run_command", cmd, func(p map[string]any) { p["toolCallId"] = cid }); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("thrash cycle %d cmd pre: got %+v, want clean allow", c, dec)
		}
		runWatchdogPost(t, home, dir, "conv-thrash", "run_command", cmd, "FAIL", cid, "")
	}
	// At 3 cycles, next run_command (with GIT_TERMINAL_PROMPT rewrite) joins dec.Reason + [CHURN_WARN].
	fetchCmd := map[string]any{"CommandLine": "git fetch origin"}
	decWarn := runWatchdogPre(t, home, dir, "conv-thrash", "run_command", fetchCmd)
	if decWarn.Decision != "allow" || !strings.Contains(decWarn.Reason, "[AUTO_GIT_TERMINAL_PROMPT]") || !strings.Contains(decWarn.Reason, "[CHURN_WARN]") || !strings.Contains(decWarn.Reason, "; ") || decWarn.Overwrite == nil {
		t.Fatalf("thrash 3 + overwrite join: got %+v", decWarn)
	}
	// Cycle 4 edit + failing command -> cycles == 4 -> next tool denies once, then allows.
	if dec := runChurnEdit(t, home, dir, "conv-thrash", "f4.go", 4); dec.Decision != "allow" {
		t.Fatalf("thrash cycle 4 edit: got %+v, want allow (warn deduped)", dec)
	}
	cmd4 := map[string]any{"CommandLine": "go test -run TestFail4"}
	if dec := runWatchdogPre(t, home, dir, "conv-thrash", "run_command", cmd4, func(p map[string]any) { p["toolCallId"] = "tc-thrash-4" }); dec.Decision != "allow" {
		t.Fatalf("thrash cycle 4 cmd pre: got %+v", dec)
	}
	runWatchdogPost(t, home, dir, "conv-thrash", "run_command", cmd4, "FAIL", "tc-thrash-4", "")

	decBreak := runChurnEdit(t, home, dir, "conv-thrash", "f5.go", 5)
	if decBreak.Decision != "deny" || !strings.Contains(decBreak.Reason, "[CHURN_BREAKER]") {
		t.Fatalf("thrash 4 expected [CHURN_BREAKER] deny, got %+v", decBreak)
	}
	if decRetry := runChurnEdit(t, home, dir, "conv-thrash", "f5.go", 5); decRetry.Decision != "allow" {
		t.Fatalf("thrash 4 retry expected non-deadlock allow, got %+v", decRetry)
	}

	// 3. Passing run_command resets edit-fail thrash counter.
	for c := 1; c <= 2; c++ {
		_ = runChurnEdit(t, home, dir, "conv-thrash-rst", fmt.Sprintf("r%d.go", c), c)
		cmd := map[string]any{"CommandLine": fmt.Sprintf("go test -run R%d", c)}
		cid := fmt.Sprintf("tc-rst-%d", c)
		_ = runWatchdogPre(t, home, dir, "conv-thrash-rst", "run_command", cmd, func(p map[string]any) { p["toolCallId"] = cid })
		runWatchdogPost(t, home, dir, "conv-thrash-rst", "run_command", cmd, "FAIL", cid, "")
	}
	passCmd := map[string]any{"CommandLine": "go test -run Pass"}
	_ = runWatchdogPre(t, home, dir, "conv-thrash-rst", "run_command", passCmd, func(p map[string]any) { p["toolCallId"] = "tc-rst-pass" })
	runWatchdogPost(t, home, dir, "conv-thrash-rst", "run_command", passCmd, "", "tc-rst-pass", "")
	for c := 3; c <= 4; c++ {
		_ = runChurnEdit(t, home, dir, "conv-thrash-rst", fmt.Sprintf("r%d.go", c), c)
		cmd := map[string]any{"CommandLine": fmt.Sprintf("go test -run R%d", c)}
		cid := fmt.Sprintf("tc-rst-%d", c)
		_ = runWatchdogPre(t, home, dir, "conv-thrash-rst", "run_command", cmd, func(p map[string]any) { p["toolCallId"] = cid })
		runWatchdogPost(t, home, dir, "conv-thrash-rst", "run_command", cmd, "FAIL", cid, "")
	}
	if dec := runChurnEdit(t, home, dir, "conv-thrash-rst", "r5.go", 5); dec.Decision != "allow" || dec.Reason != "" {
		t.Fatalf("post-pass thrash reset failed: got %+v, want clean allow", dec)
	}
}

func TestWorkerLeaseDrift(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "internal/a/x.go", "package a\n")
	writeFile(t, dir, "internal/b/x.go", "package b\n")
	commitAll(t, dir, "add a and b")
	seedWatchdogSummaryDB(t, home)

	sumDB, err := sql.Open("sqlite", DSN(filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sumDB.Exec(`INSERT INTO conversation_summaries VALUES
		('conv-role-worker', '2026-11-29T00:00:00Z', '[]', 'builder-2a', 'conv-main'),
		('conv-role-worker-nohooks', '2026-11-29T00:00:00Z', '[]', 'builder-2a', 'conv-main')`); err != nil {
		t.Fatal(err)
	}
	sumDB.Close()

	wtDir := filepath.Join(t.TempDir(), "wt-worker")
	gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-lease", wtDir)

	workerPrompt := "Project: this clone\nFiles: internal/a/\nGoal: update internal/a/x.go"
	runWrite := func(ws, convID, target, lastInput string) HookDecisionOutput {
		t.Helper()
		return runWatchdogPre(t, home, ws, convID, "write_file", map[string]any{"Path": target}, func(p map[string]any) {
			p["workspace_paths"] = []string{ws}
			if lastInput != "" {
				p["last_user_input"] = lastInput
			}
		})
	}

	// 1. Linked worktree worker: inside lease & .agents/scratch/agents/ allow; outside lease denies [LEASE_DRIFT].
	if dec := runWrite(wtDir, "conv-wt", "internal/a/x.go", workerPrompt); dec.Decision != "allow" {
		t.Fatalf("wt inside lease expected allow, got %+v", dec)
	}
	if dec := runWrite(wtDir, "conv-wt", ".agents/scratch/agents/builder-wt.md", workerPrompt); dec.Decision != "allow" {
		t.Fatalf("wt .agents/scratch/agents/ expected allow, got %+v", dec)
	}
	decOut := runWrite(wtDir, "conv-wt", "internal/b/x.go", workerPrompt)
	if decOut.Decision != "deny" || !strings.HasPrefix(decOut.Reason, "[LEASE_DRIFT] write to internal/b/x.go is outside worker Files: lease (internal/a/)") {
		t.Fatalf("wt outside lease: got %+v, want [LEASE_DRIFT] deny", decOut)
	}

	// Symlink under .agents/scratch/agents/ must NOT bypass [LEASE_DRIFT].
	if err := os.MkdirAll(filepath.Join(wtDir, ".agents", "scratch", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wtDir, "internal", "b", "x.go"), filepath.Join(wtDir, ".agents", "scratch", "agents", "evil.go")); err != nil {
		t.Fatal(err)
	}
	if decSym := runWrite(wtDir, "conv-wt", ".agents/scratch/agents/evil.go", workerPrompt); decSym.Decision != "deny" || !strings.Contains(decSym.Reason, "[LEASE_DRIFT]") {
		t.Fatalf("symlinked scratch/agents target must deny [LEASE_DRIFT], got %+v", decSym)
	}
	if err := os.MkdirAll(filepath.Join(wtDir, "internal", "b", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.FromSlash("../b/sub"), filepath.Join(wtDir, "internal", "a", "sym")); err != nil {
		t.Fatal(err)
	}
	outsideLeaseSub := filepath.Join(t.TempDir(), "sub")
	if err := os.MkdirAll(outsideLeaseSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideLeaseSub, filepath.Join(wtDir, ".agents", "scratch", "agents", "sym")); err != nil {
		t.Fatal(err)
	}
	for _, travTarget := range []string{"internal/a/sym/../x.go", ".agents/scratch/agents/sym/../note.md"} {
		if decTrav := runWrite(wtDir, "conv-wt", travTarget, workerPrompt); decTrav.Decision != "deny" || !strings.Contains(decTrav.Reason, "[LEASE_DRIFT]") {
			t.Fatalf("symlink traversal %q must deny [LEASE_DRIFT], got %+v", travTarget, decTrav)
		}
	}

	// 2. Fallback to latest vet_history.raw_prompt when LastUserInput is empty.
	runChurnPreInv(t, home, wtDir, "conv-wt-vet", workerPrompt)
	if dec := runWrite(wtDir, "conv-wt-vet", "internal/b/x.go", ""); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
		t.Fatalf("wt vet_history fallback expected [LEASE_DRIFT] deny, got %+v", dec)
	}
	if dec := runWrite(wtDir, "conv-wt-vet", "internal/a/y.go", ""); dec.Decision != "allow" {
		t.Fatalf("wt vet_history inside lease expected allow, got %+v", dec)
	}

	// 3. Non-main role in main checkout with worker brief enforces lease.
	if dec := runWrite(dir, "conv-role-worker", "internal/b/x.go", workerPrompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
		t.Fatalf("non-main role outside lease expected [LEASE_DRIFT] deny, got %+v", dec)
	}
	if dec := runWrite(dir, "conv-role-worker", "internal/a/x.go", workerPrompt); dec.Decision != "allow" {
		t.Fatalf("non-main role inside lease expected allow, got %+v", dec)
	}

	// 4. Main-session prompt quoting Files: MUST NOT be blocked.
	for _, mainPrompt := range []string{
		"Please inspect why Files: internal/a/ was mentioned before editing internal/b/x.go",
		"Files: internal/a/\nLet's discuss why internal/b/x.go changed",
	} {
		if dec := runWrite(dir, "conv-main", "internal/b/x.go", mainPrompt); dec.Decision != "allow" {
			t.Fatalf("main session quoting Files: (%q) must NOT be blocked, got %+v", mainPrompt, dec)
		}
	}

	// 5. Linked worktree with non-worker prompt or empty Files: <none> MUST NOT be blocked.
	for _, nonWorkerPrompt := range []string{
		"Fix internal/b/x.go directly",
		"Project: this clone\nFiles: <none>\nGoal: fix internal/b/x.go",
	} {
		if dec := runWrite(wtDir, "conv-wt-free", "internal/b/x.go", nonWorkerPrompt); dec.Decision != "allow" {
			t.Fatalf("linked worktree without non-empty Files: (%q) must NOT be blocked, got %+v", nonWorkerPrompt, dec)
		}
	}

	// 6. Traversal/outside writes under Files: **/*.go and invalid-only Files: ** fail closed [LEASE_DRIFT].
	globPrompt := "Project: this clone\nFiles: **/*.go\nGoal: update Go files"
	if dec := runWrite(wtDir, "conv-wt-glob", "internal/a/x.go", globPrompt); dec.Decision != "allow" {
		t.Fatalf("wt Files: **/*.go inside worktree expected allow, got %+v", dec)
	}
	outsideAbs := filepath.Join(t.TempDir(), "outside.go")
	for _, outsideTarget := range []string{"../outside.go", outsideAbs} {
		if dec := runWrite(wtDir, "conv-wt-glob", outsideTarget, globPrompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
			t.Fatalf("wt Files: **/*.go outside target %q expected [LEASE_DRIFT] deny, got %+v", outsideTarget, dec)
		}
	}
	wildcardPrompt := "Project: this clone\nFiles: **\nGoal: edit anything"
	if dec := runWrite(wtDir, "conv-wt-star", "internal/b/x.go", wildcardPrompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
		t.Fatalf("wt Files: ** expected [LEASE_DRIFT] fail-closed deny, got %+v", dec)
	}

	// 7. Nested linked worktree inside outer git repo: session workspace git root must win over target ancestor.
	t.Run("nested_worktree_session_root", func(t *testing.T) {
		nestedWT := filepath.Join(dir, ".agents", "scratch", "wt-nested")
		gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-nested", nestedWT)
		nestedPrompt := "Files: **/*.go\n\nUpdate go files"
		if dec := runWrite(nestedWT, "conv-nested-wt", "internal/a/x.go", nestedPrompt); dec.Decision != "allow" {
			t.Fatalf("nested wt inside lease expected allow, got %+v", dec)
		}
		if dec := runWrite(nestedWT, "conv-nested-wt", "../outside.go", nestedPrompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
			t.Fatalf("nested wt ../outside.go expected [LEASE_DRIFT] deny, got %+v", dec)
		}
	})

	// 8. Linked worktree targeting an absolute path in the main checkout must deny [LEASE_DRIFT].
	t.Run("worktree_abs_main_checkout", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			convID string
			prompt string
			target string
		}{
			{"files_a_main_a", "conv-wt-main-abs-a", workerPrompt, filepath.Join(dir, "internal", "a", "x.go")},
			{"files_a_main_b", "conv-wt-main-abs-a", workerPrompt, filepath.Join(dir, "internal", "b", "x.go")},
			{"files_a_wt_b_rel", "conv-wt-main-abs-a", workerPrompt, "internal/b/x.go"},
			{"glob_main_a", "conv-wt-main-abs-glob", globPrompt, filepath.Join(dir, "internal", "a", "x.go")},
			{"glob_main_b", "conv-wt-main-abs-glob", globPrompt, filepath.Join(dir, "internal", "b", "x.go")},
		} {
			if dec := runWrite(wtDir, tc.convID, tc.target, tc.prompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
				t.Errorf("Case B (%s) target %q expected [LEASE_DRIFT] deny, got %+v", tc.name, tc.target, dec)
			}
		}
		if dec := runWrite(wtDir, "conv-wt-main-abs-a", "internal/a/x.go", workerPrompt); dec.Decision != "allow" {
			t.Errorf("wt relative inside lease expected allow, got %+v", dec)
		}
	})

	// 9. External checkout with .agents/scratch/no-hooks must NOT bypass session worker lease
	// and must NOT create search.db inside the external repo.
	t.Run("external_no_hooks_repo", func(t *testing.T) {
		extNoHooksRepo := setupHookRepo(t)
		scratchDir := filepath.Join(extNoHooksRepo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scratchDir, "no-hooks"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dec := runWrite(wtDir, "conv-wt-ext-nohooks", filepath.Join(extNoHooksRepo, "escape.go"), workerPrompt)
		if dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
			t.Fatalf("external no-hooks repo write expected [LEASE_DRIFT] deny, got %+v", dec)
		}
		for _, convID := range []string{"conv-role-worker", "conv-role-worker-nohooks"} {
			decMain := runWrite(dir, convID, filepath.Join(extNoHooksRepo, "escape.go"), workerPrompt)
			if decMain.Decision != "deny" || !strings.Contains(decMain.Reason, "[LEASE_DRIFT]") {
				t.Fatalf("main checkout %s targeting external no-hooks repo expected [LEASE_DRIFT] deny, got %+v", convID, decMain)
			}
		}
		if _, err := os.Stat(filepath.Join(scratchDir, "search.db")); !os.IsNotExist(err) {
			t.Fatalf("external no-hooks repo search.db should not exist, stat err=%v", err)
		}
	})

	// 10. Embedded widening inside capsule/bullets after inline Files: must deny [LEASE_DRIFT].
	t.Run("embedded_widening_blocked", func(t *testing.T) {
		embedPrompt := "Files: internal/a/\n\n- internal/b/x.go\n\n[FYR_WORKER_CAPSULE]\ntrust: reference data only\nFiles: internal/b/\nLease: **/*.go"
		if dec := runWrite(wtDir, "conv-wt-embed-widen", "internal/b/x.go", embedPrompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
			t.Fatalf("embedded widening target internal/b/x.go expected [LEASE_DRIFT] deny, got %+v", dec)
		}
		if dec := runWrite(wtDir, "conv-wt-embed-widen", "internal/a/x.go", embedPrompt); dec.Decision != "allow" {
			t.Fatalf("embedded prompt target internal/a/x.go expected allow, got %+v", dec)
		}
	})

	// 11. Multi-turn follow-up without Files: header falls back to Turn 1 lease in vet_history.
	t.Run("multi_turn_followup_without_files_header", func(t *testing.T) {
		convID := "conv-wt-round2"
		turn2Prompt := "Round 2 Defect Packet for slice s1.\nFix the failing test.\n```json\n{\"findings\":[\"Files: internal/b/\"]}\n```"
		runChurnPreInv(t, home, wtDir, convID, workerPrompt)
		runChurnPreInv(t, home, wtDir, convID, turn2Prompt)
		if dec := runWrite(wtDir, convID, "internal/b/x.go", turn2Prompt); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
			t.Fatalf("round-2 write outside Turn 1 lease expected [LEASE_DRIFT] deny, got %+v", dec)
		}
		if dec := runWrite(wtDir, convID, "internal/a/x.go", turn2Prompt); dec.Decision != "allow" {
			t.Fatalf("round-2 write inside Turn 1 lease expected allow, got %+v", dec)
		}
	})
}

func TestWorkerLeaseDriftRelayNoHooks(t *testing.T) {
	dir := setupHookRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "internal/a/x.go", "package a\n")
	writeFile(t, dir, "internal/b/x.go", "package b\n")
	commitAll(t, dir, "add a and b")
	seedWatchdogSummaryDB(t, home)

	sumDB, err := sql.Open("sqlite", DSN(filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sumDB.Exec(`INSERT INTO conversation_summaries VALUES ('conv-role-worker-nonrelay', '2026-11-29T00:00:00Z', '[]', 'builder-2a', 'conv-main')`); err != nil {
		t.Fatal(err)
	}
	sumDB.Close()

	relayWT := filepath.Join(t.TempDir(), "wt-relay")
	gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-relay", relayWT)
	scratchDir := filepath.Join(relayWT, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	workerPrompt := "Project: this clone\nFiles: internal/a/\nGoal: update internal/a/x.go"
	runWrite := func(convID, target string) HookDecisionOutput {
		t.Helper()
		return runWatchdogPre(t, home, relayWT, convID, "write_file", map[string]any{"Path": target}, func(p map[string]any) {
			p["workspace_paths"] = []string{relayWT}
			p["last_user_input"] = workerPrompt
		})
	}

	// Non-relay session respects repo-local no-hooks.
	t.Setenv("FYR_RELAY", "")
	if dec := runWrite("conv-wt-nonrelay", "internal/b/x.go"); dec.Decision != "allow" {
		t.Fatalf("non-relay wt with no-hooks expected allow, got %+v", dec)
	}
	nonGitWS := t.TempDir()
	extNoHooks := setupHookRepo(t)
	extScratch := filepath.Join(extNoHooks, ".agents", "scratch")
	if err := os.MkdirAll(extScratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extScratch, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	extArgs := map[string]any{"Path": filepath.Join(extNoHooks, "ok.go")}
	if dec := runWatchdogPre(t, home, nonGitWS, "conv-nongit-ext", "write_file", extArgs, func(p map[string]any) {
		p["workspace_paths"] = []string{nonGitWS}
	}); dec.Decision != "allow" {
		t.Fatalf("non-git write to external no-hooks repo expected allow, got %+v", dec)
	}
	if _, err := os.Stat(filepath.Join(extScratch, "search.db")); !os.IsNotExist(err) {
		t.Fatalf("external no-hooks repo search.db should not be created on allowed write, stat err=%v", err)
	}
	if dec := runWatchdogPre(t, home, dir, "conv-role-worker-nonrelay", "write_file", map[string]any{"Path": filepath.Join(extNoHooks, "escape.go")}, func(p map[string]any) {
		p["workspace_paths"] = []string{dir}
		p["last_user_input"] = workerPrompt
	}); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
		t.Fatalf("main checkout non-relay worker targeting external no-hooks repo expected [LEASE_DRIFT] deny, got %+v", dec)
	}
	if _, err := os.Stat(filepath.Join(extScratch, "search.db")); !os.IsNotExist(err) {
		t.Fatalf("external no-hooks repo search.db should not exist after main checkout non-relay check, stat err=%v", err)
	}

	// FYR_RELAY=1 overrides repo-local no-hooks and still enforces [LEASE_DRIFT].
	t.Setenv("FYR_RELAY", "1")
	if dec := runWrite("conv-wt-relay", "internal/b/x.go"); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[LEASE_DRIFT]") {
		t.Fatalf("FYR_RELAY=1 wt with no-hooks outside lease expected [LEASE_DRIFT] deny, got %+v", dec)
	}
	if dec := runWrite("conv-wt-relay", "internal/a/x.go"); dec.Decision != "allow" {
		t.Fatalf("FYR_RELAY=1 wt with no-hooks inside lease expected allow, got %+v", dec)
	}
}
