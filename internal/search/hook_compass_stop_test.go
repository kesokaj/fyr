package search

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

func setupIndexedCompassRepo(t *testing.T) (string, string) {
	t.Helper()
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	return dir, home
}

func compassTestSHA256File(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func makeLiveIntentStamp(t *testing.T, dir, verdict, treeSHA string, updatedMS int64, touched []string) trail.IntentStamp {
	t.Helper()
	head := strings.TrimSpace(gitT(t, dir, "rev-parse", "HEAD"))
	gitDir := strings.TrimSpace(gitT(t, dir, "rev-parse", "--absolute-git-dir"))
	var tf []trail.IntentTouchedFile
	for _, rel := range touched {
		tf = append(tf, trail.IntentTouchedFile{Path: rel, SHA256: compassTestSHA256File(t, filepath.Join(dir, filepath.FromSlash(rel)))})
	}
	return trail.IntentStamp{
		TreeSHA256: treeSHA, IntentSHA256: strings.Repeat("b", 64), Head: head,
		GitIndexSHA256: compassTestSHA256File(t, filepath.Join(gitDir, "index")),
		Verdict:        verdict, Confidence: "high", Summary: "edited unrelated module",
		TouchedFiles: tf, UpdatedAt: "2026-11-29T00:00:00Z", UpdatedAtMS: updatedMS,
	}
}

func mustWriteIntentStampDoc(t *testing.T, dir string, st trail.IntentStamp) {
	t.Helper()
	if _, err := trail.WriteIntentStamp(dir, st); err != nil {
		t.Fatal(err)
	}
}

func runCompassHookJSON(t *testing.T, home, dir, hook string, payload map[string]any, dl time.Duration, outVal any) time.Duration {
	t.Helper()
	req, _ := json.Marshal(payload)
	var out bytes.Buffer
	t0 := time.Now()
	if err := Search(Options{Dir: dir, Home: home, Hook: hook, HookIn: bytes.NewReader(req), hookDeadline: dl}, &out); err != nil {
		t.Fatalf("Search(%s): %v", hook, err)
	}
	if err := json.Unmarshal(out.Bytes(), outVal); err != nil {
		t.Fatalf("unmarshal %s %q: %v", hook, out.String(), err)
	}
	return time.Since(t0)
}

func runPreInvRaw(t *testing.T, home, dir, convID string, inv int, prompt string, dl time.Duration) (PreInvocationOutput, time.Duration) {
	t.Helper()
	var resp PreInvocationOutput
	return resp, runCompassHookJSON(t, home, dir, "pre-invocation", map[string]any{
		"conversationId": convID, "workspacePaths": []string{dir}, "invocationNum": inv, "lastUserInput": prompt,
	}, dl, &resp)
}

func runCompassStop(t *testing.T, home, dir, convID string, extra map[string]any) (HookDecisionOutput, time.Duration) {
	t.Helper()
	p := map[string]any{"conversationId": convID, "workspacePaths": []string{dir}, "terminationReason": "NO_TOOL_CALL"}
	for k, v := range extra {
		p[k] = v
	}
	var dec HookDecisionOutput
	return dec, runCompassHookJSON(t, home, dir, "stop", p, 0, &dec)
}

func assertCompassStopAllow(t *testing.T, home, dir, convID string, extra map[string]any, label string) {
	t.Helper()
	if d, _ := runCompassStop(t, home, dir, convID, extra); d.Decision != "allow" {
		t.Fatalf("%s Stop = %+v, want allow", label, d)
	}
}

func seedCompassRingRow(t *testing.T, dir, convID, tool, target string, turnNum int, tsMS int64) {
	t.Helper()
	mustExecCompassSQL(t, dir,
		`INSERT INTO watchdog_ring(conversation_id, tool_call_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES (?, ?, ?, 'h', 0, ?, ?, ?, 1, ?)`,
		convID, fmt.Sprintf("id-%d-%s", tsMS, target), tool, tsMS/1000, target, turnNum, tsMS,
	)
}

func mustExecCompassSQL(t *testing.T, dir, query string, args ...any) {
	t.Helper()
	if _, err := openDB(t, dir).Exec(query, args...); err != nil {
		t.Fatalf("sql %q: %v", query, err)
	}
}

func assertCompassMsgBounds(t *testing.T, resp PreInvocationOutput, wantTag string) string {
	t.Helper()
	if len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("expected 1 injectStep for %s, got %+v", wantTag, resp)
	}
	sm := resp.InjectSteps[0].SystemMessage
	if sm.Metadata != nil {
		t.Fatalf("HookSystemMessage.Metadata must be nil (BUG-523), got %+v", sm.Metadata)
	}
	if len(sm.SystemMessage) > 600 {
		t.Fatalf("%s message = %d B, want <= 600 B:\n%s", wantTag, len(sm.SystemMessage), sm.SystemMessage)
	}
	if !strings.Contains(sm.SystemMessage, wantTag) || !strings.Contains(strings.ToLower(sm.SystemMessage), "untrusted") {
		t.Fatalf("%s missing tag or untrusted label:\n%s", wantTag, sm.SystemMessage)
	}
	return sm.SystemMessage
}

func compassLatencyLimit() time.Duration {
	if defaultHookDeadline > 200*time.Millisecond {
		return defaultHookDeadline / 2 // absorb parallel go test -race ./... CPU contention
	}
	return 200 * time.Millisecond
}

func TestMidTurnCompassIntentDriftAndBounds(t *testing.T) {
	t.Parallel()
	dir, home := setupIndexedCompassRepo(t)
	const convID, prompt = "conv-compass-drift", "Fix ReconcileProjectIndex in service.go"
	if r, _ := runPreInvRaw(t, home, dir, convID, 1, prompt, 0); len(r.InjectSteps) != 1 {
		t.Fatalf("turn 1 = %+v", r)
	}
	writeFile(t, dir, "service.go", hookSampleServiceSrc+"\n// drift edit\n")
	st := makeLiveIntentStamp(t, dir, "DRIFT", strings.Repeat("a", 64), 1000, []string{"service.go"})
	st.Summary = strings.Repeat("very long drift summary ", 8) + "\x1b[31m\x00"
	tokPfx := "ghp" + "_"
	synthSecret := fmt.Sprintf("GITHUB_%s=%s%s", "TOKEN", tokPfx, strings.Repeat("a", 36))
	st.Drifts = []string{
		"drift1 " + synthSecret + " " + strings.Repeat("x", 60),
		"drift2 " + strings.Repeat("y", 90), "drift3 " + strings.Repeat("z", 90), "drift4-must-drop",
	}
	st.CourseCorrection = strings.Repeat("revert unrelated edits ", 10)
	mustWriteIntentStampDoc(t, dir, st)
	resp, elapsed := runPreInvRaw(t, home, dir, convID, 2, prompt, 0)
	limit := compassLatencyLimit()
	if elapsed >= limit {
		t.Errorf("mid-turn compass latency = %v, want < %v", elapsed, limit)
	}
	msg := assertCompassMsgBounds(t, resp, "[INTENT_DRIFT]")
	if strings.Contains(msg, tokPfx) || strings.Contains(msg, "\x1b") || strings.Contains(msg, "\x00") || strings.Contains(msg, "drift4-must-drop") {
		t.Errorf("sanitization/trim failed:\n%s", msg)
	}
	if r2, _ := runPreInvRaw(t, home, dir, convID, 3, prompt, 0); len(r2.InjectSteps) != 0 {
		t.Fatalf("expected dedup empty on inv=3, got %+v", r2)
	}
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path = ? AND start_line = -4`, convID, "__intent_drift__:aaaaaaaaaaaa:DRIFT"); cnt != 1 {
		t.Fatalf("sentinel count = %d, want 1", cnt)
	}
	runIntentDriftStaleCases(t, home, dir, convID, prompt)
}

func runIntentDriftStaleCases(t *testing.T, home, dir, convID, prompt string) {
	t.Helper()
	mustWriteIntentStampDoc(t, dir, makeLiveIntentStamp(t, dir, "BLOCKED", strings.Repeat("c", 64), 1000, []string{"service.go"}))
	seedCompassRingRow(t, dir, convID, "read_file", "service.go", 1, 2000)
	seedCompassRingRow(t, dir, convID, "write_or_edit", "clean65.go", 1, 2000)
	if r3, _ := runPreInvRaw(t, home, dir, convID, 4, prompt, 0); len(r3.InjectSteps) != 0 {
		t.Fatalf("stale stamp after ts_ms > UpdatedAtMS must not emit [INTENT_DRIFT], got %+v", r3)
	}
	mustWriteIntentStampDoc(t, dir, makeLiveIntentStamp(t, dir, "BLOCKED", strings.Repeat("d", 64), 3000, []string{"service.go"}))
	seedCompassRingRow(t, dir, convID, "read_file", "clean65.go", 1, 4000)
	r4, _ := runPreInvRaw(t, home, dir, convID, 5, prompt, 0)
	assertCompassMsgBounds(t, r4, "[INTENT_DRIFT]")
}

func TestMidTurnCompassScopeAndMilestone(t *testing.T) {
	t.Parallel()
	dir, home := setupIndexedCompassRepo(t)
	runCompassScopeCase(t, home, dir)
	runCompassMilestoneCase(t, home, dir)
}

func runCompassScopeCase(t *testing.T, home, dir string) {
	t.Helper()
	const convScope, promptScope = "conv-compass-scope", "Fix ReconcileProjectIndex in service.go"
	if r, _ := runPreInvRaw(t, home, dir, convScope, 1, promptScope, 0); len(r.InjectSteps) != 1 {
		t.Fatalf("scope turn 1 = %+v", r)
	}
	seedCompassRingRow(t, dir, convScope, "write_or_edit", ".agents/scratch/agents/note.md", 1, 100)
	seedCompassRingRow(t, dir, convScope, "write_or_edit", "service_test.go", 1, 101)
	seedCompassRingRow(t, dir, convScope, "write_or_edit", "internal/alpha/a.go", 1, 102)
	if r, _ := runPreInvRaw(t, home, dir, convScope, 2, promptScope, 0); len(r.InjectSteps) != 0 {
		t.Fatalf("1 disjoint pkg must not fire scope drift, got %+v", r)
	}
	seedCompassRingRow(t, dir, convScope, "write_or_edit", "internal/beta/b.go", 1, 103)
	respScope, elapsed := runPreInvRaw(t, home, dir, convScope, 3, promptScope, 0)
	limit := compassLatencyLimit()
	if elapsed >= limit {
		t.Errorf("scope compass latency = %v, want < %v", elapsed, limit)
	}
	msg := assertCompassMsgBounds(t, respScope, "[MID_FLIGHT_COMPASS]")
	if !strings.Contains(msg, "internal/alpha") || !strings.Contains(msg, "internal/beta") {
		t.Errorf("scope card missing disjoint pkgs:\n%s", msg)
	}
	if rDup, _ := runPreInvRaw(t, home, dir, convScope, 4, promptScope, 0); len(rDup.InjectSteps) != 0 {
		t.Fatalf("duplicate scope drift expected empty, got %+v", rDup)
	}
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path = ? AND start_line = -4`, convScope, fmt.Sprintf("__compass_%s__:t1:p2", "scope")); cnt != 1 {
		t.Fatalf("scope sentinel count = %d, want 1", cnt)
	}
}

func runCompassMilestoneCase(t *testing.T, home, dir string) {
	t.Helper()
	const convMile = "conv-compass-mile"
	promptMile := "Files: service.go\nRefactor ReconcileProjectIndex in service.go and keep tests passing"
	if r, _ := runPreInvRaw(t, home, dir, convMile, 1, promptMile, 0); len(r.InjectSteps) != 1 {
		t.Fatalf("mile turn 1 = %+v", r)
	}
	mustExecCompassSQL(t, dir, `UPDATE session_meta SET turn_count = 0, tool_calls = 29 WHERE conversation_id = ?`, convMile)
	if r, _ := runPreInvRaw(t, home, dir, convMile, 2, promptMile, 0); len(r.InjectSteps) != 0 {
		t.Fatalf("tool_calls=29 must not trigger milestone, got %+v", r)
	}
	mustExecCompassSQL(t, dir, `UPDATE session_meta SET turn_count = 0, tool_calls = 30 WHERE conversation_id = ?`, convMile)
	if rNoWrite, _ := runPreInvRaw(t, home, dir, convMile, 3, promptMile, 0); len(rNoWrite.InjectSteps) != 0 {
		t.Fatalf("tool_calls=30 without non-scratch write must not trigger milestone, got %+v", rNoWrite)
	}
	for i := 1; i <= 5; i++ {
		seedCompassRingRow(t, dir, convMile, "write_or_edit", fmt.Sprintf("file%d_%s.go", i, strings.Repeat("longpath", 10)), 1, int64(200+i))
	}
	if rShort, _ := runPreInvRaw(t, home, dir, convMile, 4, promptMile, 10*time.Millisecond); len(rShort.InjectSteps) != 0 {
		t.Fatalf("<15ms budget must skip milestone, got %+v", rShort)
	}
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path = ? AND start_line = -4`, convMile, "__compass_step__:g0:b1"); cnt != 0 {
		t.Fatalf("skipped <15ms call recorded sentinel count=%d", cnt)
	}
	rMile, elapsedMile := runPreInvRaw(t, home, dir, convMile, 5, promptMile, 0)
	limit := compassLatencyLimit()
	if elapsedMile >= limit {
		t.Errorf("milestone latency = %v, want < %v", elapsedMile, limit)
	}
	msg := assertCompassMsgBounds(t, rMile, "[MID_FLIGHT_COMPASS]")
	if !strings.Contains(msg, "Lease:") || !strings.Contains(msg, "tools=30") {
		t.Errorf("worker brief milestone expected Lease: and tools=30, got:\n%s", msg)
	}
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path = ? AND start_line = -4`, convMile, "__compass_step__:g0:b1"); cnt != 1 {
		t.Fatalf("milestone sentinel __compass_step__:g0:b1 count=%d, want 1", cnt)
	}
	if rSame, _ := runPreInvRaw(t, home, dir, convMile, 6, promptMile, 0); len(rSame.InjectSteps) != 0 {
		t.Fatalf("same milestone bucket must dedup, got %+v", rSame)
	}
	for i, skipIntent := range []string{"APPROVAL", "QUESTION", "TRIVIAL", "RELEASE"} {
		mustExecCompassSQL(t, dir, `UPDATE session_meta SET tool_calls = 60 WHERE conversation_id = ?`, convMile)
		mustExecCompassSQL(t, dir, `UPDATE vet_history SET intent = ? WHERE conversation_id = ?`, skipIntent, convMile)
		if rSkip, _ := runPreInvRaw(t, home, dir, convMile, 7+i, promptMile, 0); len(rSkip.InjectSteps) != 0 {
			t.Fatalf("intent %s should skip milestone, got %+v", skipIntent, rSkip)
		}
	}
}

func TestStopIntentDriftLifecycle(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	const convID = "conv-stop-intent"
	writeFile(t, dir, "README.md", "# Changed doc\n")

	assertCompassStopAllow(t, home, dir, convID, nil, "missing stamp")
	mustWriteIntentStampDoc(t, dir, makeLiveIntentStamp(t, dir, "ALIGNED", strings.Repeat("1", 64), 1000, nil))
	assertCompassStopAllow(t, home, dir, convID, nil, "ALIGNED stamp")
	staleDisk := makeLiveIntentStamp(t, dir, "DRIFT", strings.Repeat("2", 64), 1000, nil)
	staleDisk.Head = strings.Repeat("f", 40)
	mustWriteIntentStampDoc(t, dir, staleDisk)
	assertCompassStopAllow(t, home, dir, convID, nil, "stale HEAD DRIFT")
	liveDrift := makeLiveIntentStamp(t, dir, "DRIFT", strings.Repeat("3", 64), 1000, nil)
	liveDrift.Summary, liveDrift.CourseCorrection = "changed wrong target", "restore README.md"
	mustWriteIntentStampDoc(t, dir, liveDrift)
	d1, elapsed := runCompassStop(t, home, dir, convID, nil)
	stopLimit := compassLatencyLimit()
	if elapsed >= stopLimit || d1.Decision != "continue" || !strings.Contains(d1.Reason, "[INTENT_DRIFT]") {
		t.Fatalf("1st live DRIFT Stop = %+v (%v >= %v), want continue + [INTENT_DRIFT]", d1, elapsed, stopLimit)
	}
	assertCompassStopAllow(t, home, dir, convID, nil, "2nd live DRIFT same tree")
	runStopVerifyMatchesAndDrift(t, home, dir)
	runStopBlockedAndGuardCases(t, home, dir)
}

func runStopVerifyMatchesAndDrift(t *testing.T, home, dir string) {
	t.Helper()
	writeFile(t, dir, "main.go", "package main\nfunc MainHelper() int { return 9 }\n")
	st, err := ComputeGoTreeState(dir)
	if err != nil {
		t.Fatal(err)
	}
	vb, _ := json.Marshal(map[string]any{"treeSha256": st.TreeSHA256})
	if err := writeScratchStampAtomic(filepath.Join(dir, filepath.FromSlash(verifyStampRelPath)), append(vb, '\n')); err != nil {
		t.Fatal(err)
	}
	mustWriteIntentStampDoc(t, dir, makeLiveIntentStamp(t, dir, "DRIFT", strings.Repeat("5", 64), 1000, []string{"main.go"}))
	if d, _ := runCompassStop(t, home, dir, "conv-stop-vok", nil); d.Decision != "continue" || !strings.Contains(d.Reason, "[INTENT_DRIFT]") {
		t.Fatalf("matching verify.stamp + live DRIFT Stop = %+v, want continue + [INTENT_DRIFT]", d)
	}
}

func runStopBlockedAndGuardCases(t *testing.T, home, dir string) {
	t.Helper()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	mustWriteIntentStampDoc(t, dir, makeLiveIntentStamp(t, dir, "BLOCKED", strings.Repeat("4", 64), 1000, nil))
	seedCompassRingRow(t, dir, "conv-stop-stale", "write_or_edit", "clean.go", 1, 2000)
	assertCompassStopAllow(t, home, dir, "conv-stop-stale", nil, "watchdog-stale BLOCKED")
	for _, extra := range []map[string]any{
		{"continuationActive": true}, {"executionNum": 1},
		{"terminationReason": "USER_CANCELED"}, {"error": "cancelled"},
	} {
		assertCompassStopAllow(t, home, dir, "conv-stop-bypass", extra, fmt.Sprintf("bypass %+v", extra))
	}
	if d, _ := runCompassStop(t, home, dir, "conv-stop-blocked", nil); d.Decision != "continue" || !strings.Contains(d.Reason, "BLOCKED") {
		t.Fatalf("live BLOCKED Stop = %+v, want continue + BLOCKED", d)
	}
	assertCompassStopAllow(t, home, dir, "conv-stop-blocked", nil, "2nd live BLOCKED")
	stampFile := filepath.Join(dir, filepath.FromSlash(trail.IntentStampRelPath))
	_ = os.Remove(stampFile)
	outside := filepath.Join(t.TempDir(), "outside.json")
	_ = os.WriteFile(outside, []byte(`{"verdict":"DRIFT"}`), 0o600)
	if os.Symlink(outside, stampFile) == nil {
		assertCompassStopAllow(t, home, dir, "conv-stop-sym", nil, "symlink stamp")
	}
	writeFile(t, dir, ".agents/scratch/no-hooks", "1\n")
	assertCompassStopAllow(t, home, dir, "conv-stop-nohooks", nil, "no-hooks")
}

func TestMidTurnCompassAndStopNoAddedSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{
		"../hooks/hook_compass.go", "../hooks/hook_pre_invocation.go",
		"../hooks/hook_pre_invocation_fast.go", "../hooks/hook_stop_stamp.go", "hook_compass_stop_test.go",
	} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matched secret pattern", rel, i+1)
			}
		}
	}
}

func appendCompassTranscriptLine(t *testing.T, trPath, line string) {
	t.Helper()
	f, err := os.OpenFile(trPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

func formatCompassPlannerLine(step int, model string, est int) string {
	inTokKey, crTokKey := "input_"+"tokens", "cache_read_"+"tokens"
	return fmt.Sprintf(`{"step_index":%d,"type":"PLANNER_RESPONSE","model":%q,%q:%d,%q:0}`, step, model, inTokKey, est, crTokKey)
}

func runPreCompactHook(t *testing.T, home, dir, convID, trPath string, inv int, model, prompt string, cont bool) (PreInvocationOutput, time.Duration) {
	t.Helper()
	p := map[string]any{
		"conversationId": convID,
		"workspacePaths": []string{dir},
		"transcriptPath": trPath,
		"invocationNum":  inv,
		"lastUserInput":  prompt,
	}
	if model != "" {
		p["modelName"] = model
	}
	if cont {
		p["continuationActive"] = true
	}
	var resp PreInvocationOutput
	return resp, runCompassHookJSON(t, home, dir, "pre-invocation", p, 0, &resp)
}

func TestMidTurnPreCompactDue(t *testing.T) {
	t.Parallel()
	dir, home := setupIndexedCompassRepo(t)
	const convID = "conv-precompact"
	const prompt1 = "Fix ReconcileProjectIndex in service.go"
	const neonModel = "gemini-4-neon-high"
	tr := filepath.Join(t.TempDir(), "transcript.jsonl")

	// 1. Below 80% soft knee (239k < 240k on gemini-4-neon-high) emits nothing.
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, neonModel, 100_000))
	if r, _ := runPreCompactHook(t, home, dir, convID, tr, 1, neonModel, prompt1, false); len(r.InjectSteps) != 1 {
		t.Fatalf("turn 1 = %+v", r)
	}
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(2, neonModel, 239_000))
	if r, _ := runPreCompactHook(t, home, dir, convID, tr, 2, neonModel, prompt1, true); len(r.InjectSteps) != 0 {
		t.Fatalf("below 80%% soft knee must emit nothing, got %+v", r)
	}

	// 2. At 80% (240k), emits [PRE_COMPACT_DUE] even when vet_history.intent is APPROVAL or QUESTION.
	mustExecCompassSQL(t, dir, `UPDATE vet_history SET intent = 'APPROVAL' WHERE conversation_id = ?`, convID)
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(3, neonModel, 240_000))
	rDue, elapsed := runPreCompactHook(t, home, dir, convID, tr, 3, neonModel, prompt1, true)
	if limit := compassLatencyLimit(); elapsed >= limit {
		t.Errorf("pre-compact compass latency = %v, want < %v", elapsed, limit)
	}
	dueMsg := assertCompassMsgBounds(t, rDue, "[PRE_COMPACT_DUE]")
	for _, want := range []string{"fyr checkpoint save --next", "/compact <focus + next>", "/fyr-handoff"} {
		if !strings.Contains(dueMsg, want) {
			t.Errorf("[PRE_COMPACT_DUE] missing %q:\n%s", want, dueMsg)
		}
	}
	runPreCompactQuestionCase(t, home, dir)

	// 3. Dedup once per generation (__pre_compact_due__:g0 count 1).
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(4, neonModel, 250_000))
	if rDup, _ := runPreCompactHook(t, home, dir, convID, tr, 4, neonModel, prompt1, true); len(rDup.InjectSteps) != 0 {
		t.Fatalf("expected gen-0 soft knee dedup, got %+v", rDup)
	}
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND generation_id = 0 AND resolved_path = ? AND start_line = -4`, convID, "__pre_compact_due__:g0"); cnt != 1 {
		t.Fatalf("__pre_compact_due__:g0 count = %d, want 1", cnt)
	}

	// 4. Crossing 100% (305k) emits [PRE_COMPACT_HARD], shares __knee_warn__:300000:0, does not fall through, and suppresses Turn-0 TokenKneeWarning.
	runPreCompactHardAndTurn0Suppress(t, home, dir, convID, tr, neonModel)

	// 5. state.LastModel fallback (gpt-oss-120b-medium with empty/"auto" modelName fires at 62k).
	runPreCompactFallbackCase(t, home, dir)

	// 6. After CHECKPOINT advances to gen=1, crossing 80% fires __pre_compact_due__:g1 once.
	appendCompassTranscriptLine(t, tr, `{"step_index":8,"source":"SYSTEM","type":"CHECKPOINT","content":"# Resuming"}`)
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(9, neonModel, 25_000))
	const prompt2 = "Update ReconcileProjectIndex callers in service.go"
	if rRehy, _ := runPreCompactHook(t, home, dir, convID, tr, 8, neonModel, prompt2, true); len(rRehy.InjectSteps) != 1 || strings.Contains(rRehy.InjectSteps[0].SystemMessage.SystemMessage, "[PRE_COMPACT_DUE]") {
		t.Fatalf("post-checkpoint below 80%% = %+v, want rehydrate only", rRehy)
	}
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(10, neonModel, 242_000))
	rGen1, _ := runPreCompactHook(t, home, dir, convID, tr, 9, neonModel, prompt2, true)
	assertCompassMsgBounds(t, rGen1, "[PRE_COMPACT_DUE]")
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND generation_id = 1 AND resolved_path = ? AND start_line = -4`, convID, "__pre_compact_due__:g1"); cnt != 1 {
		t.Fatalf("__pre_compact_due__:g1 count = %d, want 1", cnt)
	}
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(11, neonModel, 248_000))
	if rGen1Dup, _ := runPreCompactHook(t, home, dir, convID, tr, 10, neonModel, prompt2, true); len(rGen1Dup.InjectSteps) != 0 {
		t.Fatalf("expected gen-1 soft knee dedup, got %+v", rGen1Dup)
	}
}

func runPreCompactQuestionCase(t *testing.T, home, dir string) {
	t.Helper()
	const convQ, promptQ, model = "conv-precompact-question", "What does ReconcileProjectIndex do?", "gemini-4-neon-high"
	tr := filepath.Join(t.TempDir(), "q.jsonl")
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, model, 100_000))
	if r, _ := runPreCompactHook(t, home, dir, convQ, tr, 1, model, promptQ, false); len(r.InjectSteps) != 1 {
		t.Fatalf("question turn 1 = %+v", r)
	}
	mustExecCompassSQL(t, dir, `UPDATE vet_history SET intent = 'QUESTION' WHERE conversation_id = ?`, convQ)
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(2, model, 240_000))
	rDue, _ := runPreCompactHook(t, home, dir, convQ, tr, 2, model, promptQ, true)
	assertCompassMsgBounds(t, rDue, "[PRE_COMPACT_DUE]")
}

func runPreCompactHardAndTurn0Suppress(t *testing.T, home, dir, convID, tr, neonModel string) {
	t.Helper()
	const prompt1 = "Fix ReconcileProjectIndex in service.go"
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(5, neonModel, 305_000))
	rHard, _ := runPreCompactHook(t, home, dir, convID, tr, 5, neonModel, prompt1, true)
	hardMsg := assertCompassMsgBounds(t, rHard, "[PRE_COMPACT_HARD]")
	for _, want := range []string{"fyr checkpoint save", "/compact", "/fyr-handoff"} {
		if !strings.Contains(hardMsg, want) {
			t.Errorf("[PRE_COMPACT_HARD] missing %q:\n%s", want, hardMsg)
		}
	}
	if cnt := count(t, openDB(t, dir), `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND generation_id = 0 AND resolved_path = ? AND start_line = -4`, convID, "__knee_warn__:300000:0"); cnt != 1 {
		t.Fatalf("__knee_warn__:300000:0 count = %d, want 1", cnt)
	}
	// Repeat above 100% must NOT fall through to [PRE_COMPACT_DUE], even on a fresh conv that never fired soft knee.
	const convJump = "conv-precompact-jump-hard"
	trJump := filepath.Join(t.TempDir(), "jump.jsonl")
	appendCompassTranscriptLine(t, trJump, formatCompassPlannerLine(1, neonModel, 100_000))
	_, _ = runPreCompactHook(t, home, dir, convJump, trJump, 1, neonModel, prompt1, false)
	appendCompassTranscriptLine(t, trJump, formatCompassPlannerLine(2, neonModel, 305_000))
	rJump1, _ := runPreCompactHook(t, home, dir, convJump, trJump, 2, neonModel, prompt1, true)
	assertCompassMsgBounds(t, rJump1, "[PRE_COMPACT_HARD]")
	appendCompassTranscriptLine(t, trJump, formatCompassPlannerLine(3, neonModel, 310_000))
	if rJump2, _ := runPreCompactHook(t, home, dir, convJump, trJump, 3, neonModel, prompt1, true); len(rJump2.InjectSteps) != 0 {
		t.Fatalf("repeat at hard knee fell through to soft knee or duplicated: %+v", rJump2)
	}

	// Next Turn-0 PreInvocation must suppress duplicate TokenKneeWarning (D8).
	appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(6, neonModel, 315_000))
	rTurn2, _ := runPreCompactHook(t, home, dir, convID, tr, 7, neonModel, "Update ReconcileProjectIndex callers in service.go", false)
	if len(rTurn2.InjectSteps) != 1 || rTurn2.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("turn 2 envelope = %+v", rTurn2)
	}
	msg2 := rTurn2.InjectSteps[0].SystemMessage.SystemMessage
	b2 := parseStructuredBanner(t, msg2)
	if b2.TokenKneeWarning != "" || strings.Contains(msg2, "[CONTEXT_KNEE_WARNING]") {
		t.Fatalf("Turn-0 PreInvocation duplicated knee warning after [PRE_COMPACT_HARD]: TokenKnee=%q\n%s", b2.TokenKneeWarning, msg2)
	}
}

func runPreCompactFallbackCase(t *testing.T, home, dir string) {
	t.Helper()
	const prompt, ossModel = "Fix ReconcileProjectIndex in service.go", "gpt-oss-120b-medium"
	for _, tc := range []struct {
		conv  string
		model string
	}{
		{"conv-precompact-fb-empty", ""},
		{"conv-precompact-fb-auto", "auto"},
	} {
		tr := filepath.Join(t.TempDir(), tc.conv+".jsonl")
		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, ossModel, 50_000))
		if r, _ := runPreCompactHook(t, home, dir, tc.conv, tr, 1, tc.model, prompt, false); len(r.InjectSteps) != 1 {
			t.Fatalf("%s turn 1 = %+v", tc.conv, r)
		}
		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(2, ossModel, 60_000))
		if rLow, _ := runPreCompactHook(t, home, dir, tc.conv, tr, 2, tc.model, prompt, true); len(rLow.InjectSteps) != 0 {
			t.Fatalf("%s 60k emitted unexpectedly: %+v", tc.conv, rLow)
		}
		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(3, ossModel, 62_000))
		rDue, _ := runPreCompactHook(t, home, dir, tc.conv, tr, 3, tc.model, prompt, true)
		assertCompassMsgBounds(t, rDue, "[PRE_COMPACT_DUE]")
	}
}

func TestMidTurnPreCompactAutoContinueCues(t *testing.T) {
	t.Parallel()
	const (
		prompt    = "Fix ReconcileProjectIndex in service.go"
		neonModel = "gemini-4-neon-high"
	)
	boolPtr := func(v bool) *bool { return &v }
	cases := []struct {
		name         string
		setup        func(t *testing.T, home, dir string)
		wantAutoHint bool
	}{
		{
			name:         "disabled_default",
			setup:        func(*testing.T, string, string) {},
			wantAutoHint: false,
		},
		{
			name: "enabled_project",
			setup: func(t *testing.T, home, dir string) {
				if _, _, err := conversations.ContinuationOn(home, conversations.ContinuationOnOptions{ProjectRoot: dir}); err != nil {
					t.Fatalf("ContinuationOn: %v", err)
				}
			},
			wantAutoHint: true,
		},
		{
			name: "on_pre_compact_false",
			setup: func(t *testing.T, home, dir string) {
				if _, _, err := conversations.ContinuationOn(home, conversations.ContinuationOnOptions{
					ProjectRoot:  dir,
					OnPreCompact: boolPtr(false),
				}); err != nil {
					t.Fatalf("ContinuationOn(on_pre_compact=false): %v", err)
				}
			},
			wantAutoHint: false,
		},
		{
			name: "corrupt_config_fail_open",
			setup: func(t *testing.T, home, _ string) {
				cfgPath := conversations.ContinuationConfigPath(home)
				if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfgPath, []byte("{corrupt-json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantAutoHint: false,
		},
		{
			name: "sentinel_blocks_auto_continue",
			setup: func(t *testing.T, home, dir string) {
				if _, _, err := conversations.ContinuationOn(home, conversations.ContinuationOnOptions{ProjectRoot: dir}); err != nil {
					t.Fatalf("ContinuationOn: %v", err)
				}
				sent := conversations.ContinuationProjectSentinelPath(dir)
				if err := os.MkdirAll(filepath.Dir(sent), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(sent, []byte("1\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantAutoHint: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, home := setupIndexedCompassRepo(t)
			tc.setup(t, home, dir)
			convID := "conv-precompact-auto-" + tc.name
			tr := filepath.Join(t.TempDir(), "tr.jsonl")

			appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, neonModel, 100_000))
			if r, _ := runPreCompactHook(t, home, dir, convID, tr, 1, neonModel, prompt, false); len(r.InjectSteps) != 1 {
				t.Fatalf("turn 1 = %+v", r)
			}

			appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(2, neonModel, 240_000))
			rDue, elapsedDue := runPreCompactHook(t, home, dir, convID, tr, 2, neonModel, prompt, true)
			if limit := compassLatencyLimit(); elapsedDue >= limit {
				t.Errorf("[PRE_COMPACT_DUE] latency = %v, want < %v", elapsedDue, limit)
			}
			dueMsg := assertCompassMsgBounds(t, rDue, "[PRE_COMPACT_DUE]")
			for _, want := range []string{"fyr checkpoint save --next", "/compact <focus + next>", "/fyr-handoff"} {
				if !strings.Contains(dueMsg, want) {
					t.Errorf("[PRE_COMPACT_DUE] missing %q:\n%s", want, dueMsg)
				}
			}
			if got := strings.Contains(dueMsg, "auto-spawn enabled"); got != tc.wantAutoHint {
				t.Errorf("[PRE_COMPACT_DUE] auto-spawn enabled = %v, want %v:\n%s", got, tc.wantAutoHint, dueMsg)
			}

			appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(3, neonModel, 305_000))
			rHard, elapsedHard := runPreCompactHook(t, home, dir, convID, tr, 3, neonModel, prompt, true)
			if limit := compassLatencyLimit(); elapsedHard >= limit {
				t.Errorf("[PRE_COMPACT_HARD] latency = %v, want < %v", elapsedHard, limit)
			}
			hardMsg := assertCompassMsgBounds(t, rHard, "[PRE_COMPACT_HARD]")
			for _, want := range []string{"fyr checkpoint save", "/compact", "/fyr-handoff"} {
				if !strings.Contains(hardMsg, want) {
					t.Errorf("[PRE_COMPACT_HARD] missing %q:\n%s", want, hardMsg)
				}
			}
			if got := strings.Contains(hardMsg, "auto-spawn enabled"); got != tc.wantAutoHint {
				t.Errorf("[PRE_COMPACT_HARD] auto-spawn enabled = %v, want %v:\n%s", got, tc.wantAutoHint, hardMsg)
			}
			if tc.wantAutoHint {
				for _, want := range []string{"fyr checkpoint save --next", "/compact <focus + next>"} {
					if !strings.Contains(hardMsg, want) {
						t.Errorf("[PRE_COMPACT_HARD] auto-enabled missing %q:\n%s", want, hardMsg)
					}
				}
			}
		})
	}
}
