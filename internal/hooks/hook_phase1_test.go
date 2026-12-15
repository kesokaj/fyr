package hooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

func openPhase1TestStore(t *testing.T, repoDir string) (*Store, string) {
	t.Helper()
	scratchDir := filepath.Join(repoDir, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatalf("mkdir scratch: %v", err)
	}
	dbPath := filepath.Join(scratchDir, "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	schema := `
CREATE TABLE read_ledger(conversation_id TEXT, generation_id INT, resolved_path TEXT, start_line INT, end_line INT, sha256 TEXT, turn_num INT, hit_count INT, updated_at INT, PRIMARY KEY(conversation_id, generation_id, resolved_path, start_line, end_line));
CREATE TABLE read_ledger_stats(conversation_id TEXT, turn_num INT, saved_count INT, updated_at INT, PRIMARY KEY(conversation_id, turn_num));
CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, last_transcript_bytes INT, turn_count INT, est_tokens INT, agent_role TEXT DEFAULT '', agent_name TEXT DEFAULT '', tool_calls INT DEFAULT 0, last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0, last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0, updated_at INT DEFAULT 0);
CREATE TABLE vet_history(conversation_id TEXT, turn_num INT, intent TEXT, gate TEXT, score INT, raw_prompt TEXT, improved_prompt TEXT, present_anchors TEXT, missing_anchors TEXT, suggested_skills TEXT, pivot_files TEXT, subtask_count INT DEFAULT 0, directive TEXT DEFAULT '', duration_ms INT DEFAULT 0, timed_out INT DEFAULT 0, injected_bytes INT DEFAULT 0, created_at INT, PRIMARY KEY(conversation_id, turn_num));
CREATE TABLE watchdog_ring(conversation_id TEXT, seq INTEGER PRIMARY KEY AUTOINCREMENT, tool_call_id TEXT DEFAULT '', tool TEXT, arg_hash TEXT, is_error INT DEFAULT 0, ts INT, target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		t.Fatalf("init schema: %v", err)
	}
	st := &Store{
		SQLDB: db,
		Path:  dbPath,
		CloseFn: func() error {
			return db.Close()
		},
		WithImmediateTxFn: func(fn func() error) error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			if err := fn(); err != nil {
				_ = tx.Rollback()
				return err
			}
			return tx.Commit()
		},
	}
	t.Cleanup(func() { _ = db.Close() })
	return st, dbPath
}

func makePhase1GitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runRehydrateTestGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".agents/scratch/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRehydrateTestGit(t, repo, "add", ".gitignore", "main.go")
	runRehydrateTestGit(t, repo, "commit", "-qm", "init")
	return repo
}

func TestPreInvocationWakeupSkipsReinjection(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openPhase1TestStore(t, repo)
	d := Deps{
		Now: func() time.Time { return time.Unix(1700000100, 0) },
		OpenLedgerStore: func(_ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
	}
	ctx := context.Background()
	const prompt = "Implement phase 1 hooks"

	// 1. Transcript with USER_INPUT -> Turn 1 runs, then wakeup with zero new USER_INPUT skips.
	tr := filepath.Join(t.TempDir(), "transcript.jsonl")
	line1 := `{"type":"USER_INPUT","text":"Implement phase 1 hooks"}` + "\n"
	if err := os.WriteFile(tr, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	sc0 := ScanTranscriptState(tr, 0)
	if !sc0.Ok || sc0.UserInputEvents != 1 {
		t.Fatalf("ScanTranscriptState initial = %+v, want Ok=true UserInputEvents=1", sc0)
	}

	in1 := HookInput{
		ConversationID:  "conv-wakeup",
		TranscriptPath:  tr,
		InvocationNum:   1,
		InitialNumSteps: 1,
		StepIdx:         1,
		LastUserInput:   prompt,
	}
	state1, skip1, err := CheckTurnOrMidTurnWithStore(ctx, d, st, in1, prompt)
	if err != nil || skip1 || state1.TurnCount != 1 {
		t.Fatalf("Turn 1 = (state=%+v skip=%v err=%v), want skip=false turn=1", state1, skip1, err)
	}

	// Append PLANNER_RESPONSE (plus decoy string "USER_INPUT" inside payload and malformed JSON): still 0 new USER_INPUT events.
	plannerRow, err := json.Marshal(struct {
		Type        string `json:"type"`
		Model       string `json:"model"`
		InputTokens int    `json:"input_tokens"`
		Text        string `json:"text"`
	}{
		Type:        "PLANNER_RESPONSE",
		Model:       "gemini-pro",
		InputTokens: 1000,
		Text:        "USER_INPUT decoy",
	})
	if err != nil {
		t.Fatal(err)
	}
	wakePayload := line1 + string(plannerRow) + "\n" + `{"type":"USER_INPUT", broken` + "\n"
	if err := os.WriteFile(tr, []byte(wakePayload), 0o600); err != nil {
		t.Fatal(err)
	}
	scWake := ScanTranscriptState(tr, int64(state1.LastTranscriptBytes))
	if !scWake.Ok || scWake.UserInputEvents != 0 {
		t.Fatalf("ScanTranscriptState wakeup = %+v, want Ok=true UserInputEvents=0", scWake)
	}

	// Wakeup carries identical prompt AND new-turn step cue (StepIdx == InitialNumSteps, InvocationNum == 1).
	inWake := HookInput{
		ConversationID:  "conv-wakeup",
		TranscriptPath:  tr,
		InvocationNum:   1,
		InitialNumSteps: 6,
		StepIdx:         6,
		LastUserInput:   prompt,
	}
	stateWake, skipWake, err := CheckTurnOrMidTurnWithStore(ctx, d, st, inWake, prompt)
	if err != nil || !skipWake || stateWake.TurnCount != 1 {
		t.Fatalf("Wakeup = (state=%+v skip=%v err=%v), want skip=true turn=1", stateWake, skipWake, err)
	}

	// End-to-end handlePreInvocation on another wakeup emits empty {} (zero re-injection).
	var out bytes.Buffer
	if err := handlePreInvocation(ctx, d, Options{Home: t.TempDir(), Dir: repo}, repo, inWake, &out); err != nil {
		t.Fatalf("handlePreInvocation wakeup: %v", err)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal wakeup output %q: %v", out.String(), err)
	}
	if len(resp.InjectSteps) != 0 {
		t.Fatalf("wakeup handlePreInvocation emitted InjectSteps=%+v, want empty", resp.InjectSteps)
	}

	// 2. Repeat identical USER_INPUT appended to transcript MUST run Turn 2 and increment turnCount.
	turn2Payload := wakePayload + `{"type":"USER_INPUT","text":"Implement phase 1 hooks"}` + "\n"
	if err := os.WriteFile(tr, []byte(turn2Payload), 0o600); err != nil {
		t.Fatal(err)
	}
	inTurn2 := HookInput{
		ConversationID:  "conv-wakeup",
		TranscriptPath:  tr,
		InvocationNum:   2,
		InitialNumSteps: 8,
		StepIdx:         8,
		LastUserInput:   prompt,
	}
	state2, skip2, err := CheckTurnOrMidTurnWithStore(ctx, d, st, inTurn2, prompt)
	if err != nil || skip2 || state2.TurnCount != 2 {
		t.Fatalf("Repeat USER_INPUT Turn 2 = (state=%+v skip=%v err=%v), want skip=false turn=2", state2, skip2, err)
	}

	// 3. !scan.Ok preserves existing fallback (missing transcript path).
	missingTr := filepath.Join(t.TempDir(), "missing.jsonl")
	fb1, fbSkip1, err := CheckTurnOrMidTurnWithStore(ctx, d, st, HookInput{
		ConversationID: "conv-fallback", TranscriptPath: missingTr, InvocationNum: 1, InitialNumSteps: 4, StepIdx: 4,
	}, prompt)
	if err != nil || fbSkip1 || fb1.TurnCount != 1 {
		t.Fatalf("fallback Turn 1 = (state=%+v skip=%v err=%v)", fb1, fbSkip1, err)
	}
	// Identical prompt with explicit new-turn cue still runs Turn 2 when !scan.Ok.
	fb2, fbSkip2, err := CheckTurnOrMidTurnWithStore(ctx, d, st, HookInput{
		ConversationID: "conv-fallback", TranscriptPath: missingTr, InvocationNum: 2, InitialNumSteps: 8, StepIdx: 8,
	}, prompt)
	if err != nil || fbSkip2 || fb2.TurnCount != 2 {
		t.Fatalf("fallback Turn 2 (!scan.Ok + new-turn cue) = (state=%+v skip=%v err=%v), want skip=false turn=2", fb2, fbSkip2, err)
	}
	// Advancing InvocationNum without new-turn cue still skips when !scan.Ok.
	fb3, fbSkip3, err := CheckTurnOrMidTurnWithStore(ctx, d, st, HookInput{
		ConversationID: "conv-fallback", TranscriptPath: missingTr, InvocationNum: 3, InitialNumSteps: 0, StepIdx: 0,
	}, prompt)
	if err != nil || !fbSkip3 || fb3.TurnCount != 2 {
		t.Fatalf("fallback mid-turn (!scan.Ok + inv bump) = (state=%+v skip=%v err=%v), want skip=true turn=2", fb3, fbSkip3, err)
	}
}

func TestTurn2DedupSliceAndImprovedPrompt(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, _ := openPhase1TestStore(t, repo)
	const convID = "conv-dedup-slice"

	capsuleA := "# slice: Alpha\n[Hop 0] main.go:1-10 (Alpha)"
	capsuleB := "# slice: Beta\n[Hop 0] main.go:11-20 (Beta)"
	impA := "[VET_IMPROVED_PROMPT]\nscore: 65/100\ntargets: main.go"
	impB := "[VET_IMPROVED_PROMPT]\nscore: 70/100\ntargets: other.go"
	subtasks := []vet.SubtaskSlice{{ID: "s1", Goal: "part 1"}, {ID: "s2", Goal: "part 2"}}
	subtasksB := []vet.SubtaskSlice{{ID: "s3", Goal: "part 3"}, {ID: "s4", Goal: "part 4"}}
	subtasksC := []vet.SubtaskSlice{{ID: "s5", Goal: "part 5"}}

	// Turn 1: seeds __vet_slice__:<12hex>, __vet_improved__:<12hex>, and __vet_subtasks__:<12hex>, keeps all fields.
	res1 := vet.Result{ImprovedPrompt: impA, Subtasks: append([]vet.SubtaskSlice(nil), subtasks...)}
	slice1 := vet.SliceResult{Capsule: capsuleA, Files: []string{"main.go"}}
	brain1 := vet.TurnBrainContext{}
	filterSessionDedupTurn(st.SQLDB, convID, 0, 1, &res1, &slice1, &brain1)
	if slice1.Capsule != capsuleA || res1.ImprovedPrompt != impA || len(res1.Subtasks) != 2 {
		t.Fatalf("Turn 1 unexpectedly stripped fields: slice=%q imp=%q subtasks=%d", slice1.Capsule, res1.ImprovedPrompt, len(res1.Subtasks))
	}

	// Verify exact 12-hex sentinel keys recorded in read_ledger (including __vet_subtasks__).
	wantSliceKey := "__vet_slice__:" + SHA256PromptHex(capsuleA)[:12]
	wantImpKey := "__vet_improved__:" + SHA256PromptHex(impA)[:12]
	for _, key := range []string{wantSliceKey, wantImpKey} {
		var cnt int
		if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND generation_id = 0 AND resolved_path = ? AND start_line = -4`, convID, key).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("sentinel %q count=%d err=%v, want 1", key, cnt, err)
		}
	}
	var subKey string
	if err := st.SQLDB.QueryRow(`SELECT resolved_path FROM read_ledger WHERE conversation_id = ? AND generation_id = 0 AND resolved_path LIKE '__vet_subtasks__:%' AND start_line = -4`, convID).Scan(&subKey); err != nil || len(strings.TrimPrefix(subKey, "__vet_subtasks__:")) != 12 {
		t.Fatalf("__vet_subtasks__ sentinel = %q err=%v, want __vet_subtasks__:<12hex>", subKey, err)
	}

	// Turn 2 via finalizeParallelMeta: unchanged slice + ImprovedPrompt + Subtasks strips all three (keeps Files).
	res2 := vet.Result{Intent: vet.IntentTask, Gate: vet.GateEnrichAndProceed, ImprovedPrompt: impA, Subtasks: append([]vet.SubtaskSlice(nil), subtasks...)}
	slice2 := vet.SliceResult{Capsule: capsuleA, Files: []string{"main.go"}}
	brain2 := vet.TurnBrainContext{}
	var meta2 telemetry.TurnBannerMeta
	finalizeParallelMeta(t.TempDir(), &Scope{St: st, Projects: []string{repo}}, convID, 0, 2, "", &res2, &slice2, &brain2, &meta2, nil)
	if slice2.Capsule != "" || len(slice2.Files) != 1 || res2.ImprovedPrompt != "" || len(res2.Subtasks) != 0 {
		t.Fatalf("Turn 2 unchanged dedup = (capsule=%q files=%v imp=%q subtasks=%d), want stripped capsule/imp/subtasks and kept files", slice2.Capsule, slice2.Files, res2.ImprovedPrompt, len(res2.Subtasks))
	}
	if enr := telemetry.BuildPreInvocationEnrichment(res2, slice2, brain2, nil, 0); enr != nil && (enr.AstSlice != "" || enr.ImprovedPrompt != "" || len(enr.Subtasks) != 0) {
		t.Fatalf("Turn 2 enrichment retained deduped fields: %+v", enr)
	}

	// Turn 2b (divergent subtasks): SAME ImprovedPrompt (stripped), CHANGED Subtasks (MUST be kept!).
	resDiv := vet.Result{ImprovedPrompt: impA, Subtasks: append([]vet.SubtaskSlice(nil), subtasksB...)}
	sliceDiv := vet.SliceResult{Capsule: capsuleA, Files: []string{"main.go"}}
	brainDiv := vet.TurnBrainContext{}
	filterSessionDedupTurn(st.SQLDB, convID, 0, 2, &resDiv, &sliceDiv, &brainDiv)
	if sliceDiv.Capsule != "" || resDiv.ImprovedPrompt != "" || len(resDiv.Subtasks) != 2 || resDiv.Subtasks[0].ID != "s3" {
		t.Fatalf("Turn 2b divergent subtasks = (capsule=%q imp=%q subtasks=%+v), want stripped capsule/imp and kept subtasksB", sliceDiv.Capsule, resDiv.ImprovedPrompt, resDiv.Subtasks)
	}

	// Turn 3: changed slice + changed ImprovedPrompt + changed Subtasks -> all kept; repeated Subtasks with changed ImprovedPrompt stripped.
	res3 := vet.Result{ImprovedPrompt: impB, Subtasks: append([]vet.SubtaskSlice(nil), subtasksC...)}
	slice3 := vet.SliceResult{Capsule: capsuleB, Files: []string{"other.go"}}
	brain3 := vet.TurnBrainContext{}
	filterSessionDedupTurn(st.SQLDB, convID, 0, 3, &res3, &slice3, &brain3)
	if slice3.Capsule != capsuleB || res3.ImprovedPrompt != impB || len(res3.Subtasks) != 1 || res3.Subtasks[0].ID != "s5" {
		t.Fatalf("Turn 3 changed content should be kept: capsule=%q imp=%q subtasks=%+v", slice3.Capsule, res3.ImprovedPrompt, res3.Subtasks)
	}

	// Empty ImprovedPrompt case: Subtasks MUST still seed on Turn 1, dedup on Turn 2 (canonicalized), and keep on change.
	const emptyImpConv = "conv-dedup-empty-imp"
	emptySub1 := []vet.SubtaskSlice{{ID: "e1", Goal: "alpha", Files: []string{"a.go"}}}
	emptySub1Canon := []vet.SubtaskSlice{{ID: " e1 ", Goal: "  alpha  ", Files: []string{" a.go ", ""}, Skills: []string{}}}
	resE1 := vet.Result{Subtasks: append([]vet.SubtaskSlice(nil), emptySub1...)}
	filterSessionDedupTurn(st.SQLDB, emptyImpConv, 0, 1, &resE1, &vet.SliceResult{}, &vet.TurnBrainContext{})
	if len(resE1.Subtasks) != 1 {
		t.Fatalf("empty-ImprovedPrompt Turn 1 subtasks = %+v, want kept", resE1.Subtasks)
	}
	resE2 := vet.Result{Subtasks: append([]vet.SubtaskSlice(nil), emptySub1Canon...)}
	filterSessionDedupTurn(st.SQLDB, emptyImpConv, 0, 2, &resE2, &vet.SliceResult{}, &vet.TurnBrainContext{})
	if len(resE2.Subtasks) != 0 {
		t.Fatalf("empty-ImprovedPrompt Turn 2 repeated subtasks = %+v, want stripped", resE2.Subtasks)
	}
	resE3 := vet.Result{Subtasks: append([]vet.SubtaskSlice(nil), subtasksB...)}
	filterSessionDedupTurn(st.SQLDB, emptyImpConv, 0, 3, &resE3, &vet.SliceResult{}, &vet.TurnBrainContext{})
	if len(resE3.Subtasks) != 2 || resE3.Subtasks[0].ID != "s3" {
		t.Fatalf("empty-ImprovedPrompt Turn 3 changed subtasks = %+v, want kept", resE3.Subtasks)
	}

	// Turn 4 after compaction (genID=1): previous hashes re-prime!
	res4 := vet.Result{ImprovedPrompt: impA, Subtasks: append([]vet.SubtaskSlice(nil), subtasks...)}
	slice4 := vet.SliceResult{Capsule: capsuleA, Files: []string{"main.go"}}
	brain4 := vet.TurnBrainContext{}
	filterSessionDedupTurn(st.SQLDB, convID, 1, 4, &res4, &slice4, &brain4)
	if slice4.Capsule != capsuleA || res4.ImprovedPrompt != impA || len(res4.Subtasks) != 2 {
		t.Fatalf("Post-compaction gen=1 should re-prime: capsule=%q imp=%q subtasks=%d", slice4.Capsule, res4.ImprovedPrompt, len(res4.Subtasks))
	}
}

func TestCompassGenerationBucketAndReadOnlySuppression(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, _ := openPhase1TestStore(t, repo)
	home := t.TempDir()
	ctx := context.Background()
	const convID = "conv-compass-p1"

	// Seed session_meta + vet_history for a BUILD/TASK session.
	if _, err := st.SQLDB.Exec(
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, tool_calls) VALUES (?, 0, 100, 1, 1000, 29)`,
		convID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQLDB.Exec(
		`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES (?, 1, 'TASK', 'ENRICH_AND_PROCEED', 80, 'Refactor main.go', '', '', '', '', '["main.go"]', 1000)`,
		convID,
	); err != nil {
		t.Fatal(err)
	}
	lastVet := &vet.HistoryRow{TurnNum: 1, Intent: vet.IntentTask, RawPrompt: "Refactor main.go", PivotFiles: []string{"main.go"}}

	// 1. tool_calls=29 (< 30) -> suppressed.
	if msg := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 0, 1, lastVet); msg != "" {
		t.Fatalf("tool_calls=29 emitted %q, want empty", msg)
	}

	// 2. tool_calls=30 with ZERO writes -> suppressed and sentinel NOT stamped.
	if _, err := st.SQLDB.Exec(`UPDATE session_meta SET tool_calls = 30 WHERE conversation_id = ?`, convID); err != nil {
		t.Fatal(err)
	}
	if msg := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 0, 1, lastVet); msg != "" {
		t.Fatalf("read-only tool_calls=30 emitted %q, want empty", msg)
	}

	// 3. Only .agents/scratch/ and out-of-repo writes -> still suppressed and sentinel NOT stamped.
	for i, p := range []string{".agents/scratch/agents/note.md", filepath.Join(repo, ".agents", "scratch", "tmp.txt"), "/outside/repo/file.go"} {
		if _, err := st.SQLDB.Exec(
			`INSERT INTO watchdog_ring(conversation_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES (?, 'write_or_edit', ?, 0, 1000, ?, 1, 1, 1000)`,
			convID, fmt.Sprintf("h%d", i), p,
		); err != nil {
			t.Fatal(err)
		}
	}
	if msg := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 0, 1, lastVet); msg != "" {
		t.Fatalf("scratch-only writes emitted %q, want empty", msg)
	}
	var sentCnt int
	if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path = '__compass_step__:g0:b1'`, convID).Scan(&sentCnt); err != nil || sentCnt != 0 {
		t.Fatalf("suppressed read-only milestone stamped sentinel count=%d err=%v, want 0", sentCnt, err)
	}

	// 4. Add a non-scratch repo write -> fires once and stamps __compass_step__:g0:b1.
	if _, err := st.SQLDB.Exec(
		`INSERT INTO watchdog_ring(conversation_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES (?, 'write_or_edit', 'hw1', 0, 1001, 'main.go', 1, 1, 1001)`,
		convID,
	); err != nil {
		t.Fatal(err)
	}
	msg1 := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 0, 1, lastVet)
	if !strings.Contains(msg1, "[MID_FLIGHT_COMPASS]") || !strings.Contains(msg1, "tools=30") || !strings.Contains(msg1, "main.go") {
		t.Fatalf("write-session milestone = %q, want [MID_FLIGHT_COMPASS] with tools=30 and main.go", msg1)
	}
	if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path = '__compass_step__:g0:b1' AND start_line = -4`, convID).Scan(&sentCnt); err != nil || sentCnt != 1 {
		t.Fatalf("__compass_step__:g0:b1 count=%d err=%v, want 1", sentCnt, err)
	}

	// 5. Turn advances (turn 1 -> turn 2) in SAME generation & bucket (b1, tools=35) -> deduped!
	if _, err := st.SQLDB.Exec(`UPDATE session_meta SET tool_calls = 35 WHERE conversation_id = ?`, convID); err != nil {
		t.Fatal(err)
	}
	if msg := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 0, 2, lastVet); msg != "" {
		t.Fatalf("same generation+bucket across turns emitted %q, want empty", msg)
	}

	// 6. Bucket advances to b2 (tool_calls=60, gen=0) -> fires once with __compass_step__:g0:b2.
	if _, err := st.SQLDB.Exec(`UPDATE session_meta SET tool_calls = 60 WHERE conversation_id = ?`, convID); err != nil {
		t.Fatal(err)
	}
	msg2 := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 0, 2, lastVet)
	if !strings.Contains(msg2, "[MID_FLIGHT_COMPASS]") || !strings.Contains(msg2, "tools=60") {
		t.Fatalf("bucket 2 milestone = %q, want tools=60", msg2)
	}

	// 7. Compaction increments generation (gen=1, b2) -> re-arms with __compass_step__:g1:b2.
	msgGen1 := compassCheckMilestone(ctx, st.SQLDB, repo, convID, 1, 2, lastVet)
	if !strings.Contains(msgGen1, "[MID_FLIGHT_COMPASS]") || !strings.Contains(msgGen1, "tools=60") {
		t.Fatalf("post-compaction gen=1 milestone = %q, want tools=60", msgGen1)
	}

	// 7b. Sentinel DB error and canceled context both fail closed (return "") in compassCheckMilestone.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if msgCancel := compassCheckMilestone(canceledCtx, st.SQLDB, repo, convID, 2, 2, lastVet); msgCancel != "" {
		t.Fatalf("canceled ctx milestone = %q, want empty", msgCancel)
	}
	errRepo := makePhase1GitRepo(t)
	errSt, _ := openPhase1TestStore(t, errRepo)
	if _, err := errSt.SQLDB.Exec(
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, tool_calls) VALUES (?, 0, 100, 1, 1000, 30)`,
		convID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := errSt.SQLDB.Exec(
		`INSERT INTO watchdog_ring(conversation_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES (?, 'write_or_edit', 'he1', 0, 1001, 'main.go', 1, 1, 1001)`,
		convID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := errSt.SQLDB.Exec(`DROP TABLE read_ledger`); err != nil {
		t.Fatal(err)
	}
	if msgErr := compassCheckMilestone(ctx, errSt.SQLDB, errRepo, convID, 0, 1, lastVet); msgErr != "" {
		t.Fatalf("read_ledger error milestone = %q, want empty (fail closed)", msgErr)
	}

	// 8. PreCompact, IntentDrift, and ScopeDrift remain active (even on read-only sessions for PreCompact/IntentDrift).
	est := 250000
	preCompact := compassCheckPreCompact(home, st.SQLDB, "conv-ro-precompact", "gemini-4-neon-high", readledger.SessionState{EstTokens: est}, 1)
	if !strings.Contains(preCompact, "[PRE_COMPACT_DUE]") {
		t.Fatalf("compassCheckPreCompact = %q, want [PRE_COMPACT_DUE]", preCompact)
	}
	for i, p := range []string{"pkg/alpha/a.go", "pkg/beta/b.go"} {
		if _, err := st.SQLDB.Exec(
			`INSERT INTO watchdog_ring(conversation_id, tool, arg_hash, is_error, ts, target_path, turn_num, completed, ts_ms) VALUES (?, 'write_or_edit', ?, 0, 1002, ?, 2, 1, 1002)`,
			convID, fmt.Sprintf("hs%d", i), p,
		); err != nil {
			t.Fatal(err)
		}
	}
	scopeMsg := compassCheckScopeDrift(ctx, st.SQLDB, repo, convID, 0, 2, lastVet)
	if !strings.Contains(scopeMsg, "[MID_FLIGHT_COMPASS]") || !strings.Contains(scopeMsg, "scope_drift=2") {
		t.Fatalf("compassCheckScopeDrift = %q, want scope_drift=2", scopeMsg)
	}
	headSHA := runRehydrateTestGit(t, repo, "rev-parse", "HEAD")
	idxBytes, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatalf("read git index: %v", err)
	}
	idxSum := sha256.Sum256(idxBytes)
	stamp := trail.IntentStamp{
		Verdict:          "DRIFT",
		Head:             headSHA,
		GitIndexSHA256:   hex.EncodeToString(idxSum[:]),
		TreeSHA256:       strings.Repeat("a", 64),
		Summary:          "drifted off target",
		CourseCorrection: "restore main.go",
		UpdatedAtMS:      2000,
	}
	stampBytes, _ := json.Marshal(stamp)
	if err := os.WriteFile(filepath.Join(repo, ".agents", "scratch", "intent-check.stamp"), append(stampBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	driftMsg := compassCheckIntentDrift(ctx, st.SQLDB, repo, "conv-ro-drift", 0, 1)
	if !strings.Contains(driftMsg, "[INTENT_DRIFT]") {
		t.Fatalf("compassCheckIntentDrift = %q, want [INTENT_DRIFT]", driftMsg)
	}
}

func TestMidTurnSkipAvoidsRedundantSessionMetaWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openPhase1TestStore(t, t.TempDir())
	if _, err := st.SQLDB.Exec(`
CREATE TABLE session_meta_updates(n INT);
INSERT INTO session_meta_updates(n) VALUES (0);
CREATE TRIGGER count_session_meta_updates AFTER UPDATE ON session_meta
BEGIN UPDATE session_meta_updates SET n = n + 1; END;
`); err != nil {
		t.Fatalf("install update trigger: %v", err)
	}
	updateCount := func() int {
		t.Helper()
		var n int
		if err := st.SQLDB.QueryRow(`SELECT n FROM session_meta_updates`).Scan(&n); err != nil {
			t.Fatalf("read update count: %v", err)
		}
		return n
	}
	lastInvNum := func(convID string) int {
		t.Helper()
		var v int
		if err := st.SQLDB.QueryRow(`SELECT last_invocation_num FROM session_meta WHERE conversation_id = ?`, convID).Scan(&v); err != nil {
			t.Fatalf("read last_invocation_num(%s): %v", convID, err)
		}
		return v
	}
	d := Deps{Now: func() time.Time { return time.Unix(1700000200, 0) }}
	check := func(name string, in HookInput, prompt string, wantSkip bool, wantTurn, wantDelta int) readledger.SessionState {
		t.Helper()
		before := updateCount()
		state, skip, err := CheckTurnOrMidTurnWithStore(ctx, d, st, in, prompt)
		if err != nil {
			t.Fatalf("%s: unexpected err: %v", name, err)
		}
		if skip != wantSkip || state.TurnCount != wantTurn {
			t.Fatalf("%s: got (skip=%v turn=%d), want (skip=%v turn=%d)", name, skip, state.TurnCount, wantSkip, wantTurn)
		}
		if got := updateCount() - before; got != wantDelta {
			t.Fatalf("%s: session_meta UPDATE delta=%d, want %d", name, got, wantDelta)
		}
		return state
	}

	// a) 1-indexed Turn 1 -> mid-turn inv=2,3,4 (with & without ContinuationActive): 0 UPDATEs.
	const p1 = "Run the build"
	check("a-turn1", HookInput{ConversationID: "conv-a", InvocationNum: 1}, p1, false, 1, 0)
	check("a-inv2-cont", HookInput{ConversationID: "conv-a", InvocationNum: 2, ContinuationActive: true}, p1, true, 1, 0)
	check("a-inv3-nocont", HookInput{ConversationID: "conv-a", InvocationNum: 3}, p1, true, 1, 0)
	check("a-inv4-nocont", HookInput{ConversationID: "conv-a", InvocationNum: 4}, p1, true, 1, 0)

	// b) 0-indexed Turn 1 -> inv=1 updates once (0->1), then inv=2,3 cause 0 UPDATEs.
	check("b-turn1-inv0", HookInput{ConversationID: "conv-b", InvocationNum: 0}, p1, false, 1, 0)
	check("b-inv1", HookInput{ConversationID: "conv-b", InvocationNum: 1, ContinuationActive: true}, p1, true, 1, 1)
	if got := lastInvNum("conv-b"); got != 1 {
		t.Fatalf("b-inv1: last_invocation_num=%d, want 1", got)
	}
	check("b-inv2", HookInput{ConversationID: "conv-b", InvocationNum: 2}, p1, true, 1, 0)
	check("b-inv3", HookInput{ConversationID: "conv-b", InvocationNum: 3, ContinuationActive: true}, p1, true, 1, 0)

	// c) Real transcript: unchanged causes 0 UPDATEs; appended PLANNER_RESPONSE causes 1 UPDATE.
	tr := filepath.Join(t.TempDir(), "transcript.jsonl")
	line1 := `{"type":"USER_INPUT","text":"Run the build"}` + "\n"
	if err := os.WriteFile(tr, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	check("c-turn1", HookInput{ConversationID: "conv-c", TranscriptPath: tr, InvocationNum: 1}, p1, false, 1, 0)
	check("c-unchanged", HookInput{ConversationID: "conv-c", TranscriptPath: tr, InvocationNum: 2, ContinuationActive: true}, p1, true, 1, 0)
	plannerBytes, err := json.Marshal(struct {
		Type            string `json:"type"`
		Model           string `json:"model"`
		InputTokens     int    `json:"input_tokens"`
		CacheReadTokens int    `json:"cache_read_tokens"`
	}{
		Type:            "PLANNER_RESPONSE",
		Model:           "gemini-pro",
		InputTokens:     1200,
		CacheReadTokens: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	line2 := string(plannerBytes) + "\n"
	if err := os.WriteFile(tr, []byte(line1+line2), 0o600); err != nil {
		t.Fatal(err)
	}
	stC := check("c-appended", HookInput{ConversationID: "conv-c", TranscriptPath: tr, InvocationNum: 3, ContinuationActive: true}, p1, true, 1, 1)
	wantBytes := len(line1) + len(line2)
	if stC.LastActualTokens != 1500 || stC.LastTranscriptBytes != wantBytes {
		t.Fatalf("c-appended: tokens=%d bytes=%d, want 1500/%d", stC.LastActualTokens, stC.LastTranscriptBytes, wantBytes)
	}
	rowC, err := loadSessionMetaCtx(ctx, st.SQLDB, "conv-c")
	if err != nil || rowC.lastActualTokens != 1500 || rowC.lastTranscriptBytes != wantBytes {
		t.Fatalf("c-appended persisted = %+v err=%v, want tokens=1500 bytes=%d", rowC, err, wantBytes)
	}
	check("c-after-append-unchanged", HookInput{ConversationID: "conv-c", TranscriptPath: tr, InvocationNum: 4}, p1, true, 1, 0)

	// d) Turn 2 (new prompt, inv=5) updates once; subsequent inv=0 ContinuationActive causes 0 UPDATEs and preserves last_invocation_num=5.
	const p2 = "Add regression test"
	check("d-turn2", HookInput{ConversationID: "conv-a", InvocationNum: 5}, p2, false, 2, 1)
	if got := lastInvNum("conv-a"); got != 5 {
		t.Fatalf("d-turn2: last_invocation_num=%d, want 5", got)
	}
	check("d-turn2-inv0-cont", HookInput{ConversationID: "conv-a", InvocationNum: 0, ContinuationActive: true}, p2, true, 2, 0)
	if got := lastInvNum("conv-a"); got != 5 {
		t.Fatalf("d-turn2-inv0-cont: last_invocation_num=%d, want 5", got)
	}
}
