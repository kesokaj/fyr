package search

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/hooks"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/trail"
)

const hookSampleServiceSrc = `package sample

func ReconcileProjectIndex(root string) error {
	return AlphaHelper(root)
}

func AlphaHelper(root string) error {
	return nil
}

func BetaValidator(input string) bool {
	return len(input) > 0
}

func GammaFormatter(msg string) string {
	return msg
}

func DeltaNotifier(code int) error {
	return nil
}
`

// testHookDeadline gives non-latency functional hook tests headroom under
// parallel full-suite CPU load without tripping the 200ms production fail-open.
const testHookDeadline = 5 * time.Second

func setupHookRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	writeFile(t, dir, "service.go", hookSampleServiceSrc)
	commitAll(t, dir, "init hook fixture")
	return dir
}

func TestRunHookPreInvocationCapsuleAndPreseed(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	// Pre-warm index so we also measure warm hook latency (< 50 ms).
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}

	inJSON, err := json.Marshal(map[string]any{
		"conversationId": "conv-hook-1",
		"workspacePaths": []string{dir},
		"invocationNum":  1,
		"lastUserInput":  "Investigate ReconcileProjectIndex failure on modified blobs",
	})
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	var seenBrainDir string
	start := time.Now()
	// Set Dir to an unrelated directory to verify workspacePaths[0] resolution (D6).
	err = Search(Options{
		Dir:          home,
		Home:         home,
		Hook:         "pre-invocation",
		HookIn:       bytes.NewReader(inJSON),
		hookDeadline: testHookDeadline,
		BrainTurnContext: func(d, h, prompt string, files []string) TurnBrainContext {
			seenBrainDir = d
			return TurnBrainContext{}
		},
	}, &out)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Search --hook pre-invocation: %v", err)
	}
	if seenBrainDir != dir {
		t.Errorf("BrainTurnContext got dir=%q, want workspacePaths[0]=%q", seenBrainDir, dir)
	}
	if elapsed > 50*time.Millisecond {
		t.Logf("note: warm pre-invocation took %v", elapsed)
	}

	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal PreInvocationOutput: %v\nraw: %s", err, out.String())
	}
	if len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("expected 1 injectStep with systemMessage, got: %+v", resp)
	}
	sysMsg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(sysMsg, "[FYR_TURN_CONTRACT] PRE_INVOCATION") {
		t.Errorf("expected PRE_INVOCATION banner in systemMessage, got:\n%s", sysMsg)
	}
	if strings.Contains(sysMsg, "[Hop 0]") {
		t.Errorf("routine PreInvocation unexpectedly dumped [Hop 0] capsule under ADR-546:\n%s", sysMsg)
	}
	if resp.InjectSteps[0].SystemMessage.Metadata != nil {
		t.Errorf("HookSystemMessage.Metadata must stay nil to avoid agy utils.scrubMessage panic (BUG-523), got: %+v", resp.InjectSteps[0].SystemMessage.Metadata)
	}

	// Verify explicit RegisterCapsulePivots pre-seeding on a >250L file denies unchanged re-reads,
	// while small files (<= 250 lines & <= 12 KiB) allow with [UNCHANGED_NOTE] advisory.
	writeFile(t, dir, "service_big.go", hookSampleServiceSrc+"\n"+strings.Repeat("// pad\n", 250))
	if err := RegisterCapsulePivots(dir, "conv-hook-1", 1, []CapsulePivot{{Path: "service_big.go", StartLine: 3, EndLine: 5}}); err != nil {
		t.Fatalf("RegisterCapsulePivots: %v", err)
	}
	readReq, _ := json.Marshal(map[string]any{
		"conversationId": "conv-hook-1",
		"workspacePaths": []string{dir},
		"toolCall": map[string]any{
			"name": "read_file",
			"args": map[string]any{
				"Path":      "service_big.go",
				"StartLine": 3,
				"EndLine":   5,
			},
		},
	})
	var readOut1 bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(readReq), hookDeadline: testHookDeadline}, &readOut1); err != nil {
		t.Fatalf("pre-tool-use 1: %v", err)
	}
	var dec1 HookDecisionOutput
	if err := json.Unmarshal(readOut1.Bytes(), &dec1); err != nil {
		t.Fatalf("unmarshal dec1: %v", err)
	}
	if dec1.Decision != "deny" || !strings.Contains(dec1.Reason, "[UNCHANGED]") {
		t.Errorf("expected 1st read after capsule pre-seed on >250L file to be denied with [UNCHANGED], got: %+v", dec1)
	}

	// Retry remains denied with [UNCHANGED] because the persistent hash-keyed stamp stays active.
	var readOut2 bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(readReq), hookDeadline: testHookDeadline}, &readOut2); err != nil {
		t.Fatalf("pre-tool-use 2: %v", err)
	}
	var dec2 HookDecisionOutput
	if err := json.Unmarshal(readOut2.Bytes(), &dec2); err != nil {
		t.Fatalf("unmarshal dec2: %v", err)
	}
	if dec2.Decision != "deny" || !strings.Contains(dec2.Reason, "[UNCHANGED]") {
		t.Errorf("expected persistent retry with unchanged sha256 to be denied, got: %+v", dec2)
	}
}

func TestRunHookPreInvocationConfidenceGate(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}

	for _, prompt := range []string{
		"yes ok",
		"please explain general relativity and thermodynamics",
	} {
		inJSON, _ := json.Marshal(map[string]any{
			"conversationId": "conv-low-conf",
			"workspacePaths": []string{dir},
			"invocationNum":  1,
			"lastUserInput":  prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inJSON), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("Search(%q): %v", prompt, err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal(%q): %v", prompt, err)
		}
		if prompt == "yes ok" {
			if len(resp.InjectSteps) != 0 {
				t.Errorf("approval prompt %q should PASS_THROUGH without injection, got %+v", prompt, resp.InjectSteps)
			}
			continue
		}
		if len(resp.InjectSteps) > 0 && resp.InjectSteps[0].SystemMessage != nil {
			b := parseStructuredBanner(t, resp.InjectSteps[0].SystemMessage.SystemMessage)
			if b.Enrichment != nil && (len(b.Enrichment.Targets) > 0 || len(b.Enrichment.Records) > 0 || b.Enrichment.AstSlice != "") {
				t.Errorf("off-topic prompt %q leaked targets/records/astSlice: %+v", prompt, b.Enrichment)
			}
		}
	}
}

func TestRunHookPreInvocationCompactionReprimeAndKneeWarning(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	// 760,000 bytes => ~190,000 tokens (>= 180K knee).
	if err := os.WriteFile(transcript, bytes.Repeat([]byte("a"), 760_000), 0o644); err != nil {
		t.Fatal(err)
	}

	reprimeCalled := 0
	reprime := func(gotDir, gotHome string) string {
		reprimeCalled++
		return "# Re-primed Memory & Ready Phases\n- MEMORY-test: keep hooks fast\n- Ready phases: Phase 4"
	}

	// Turn 1: above 180K token knee, no compaction yet.
	in1, _ := json.Marshal(map[string]any{
		"conversationId": "conv-compact",
		"workspacePaths": []string{dir},
		"transcriptPath": transcript,
		"invocationNum":  1,
		"lastUserInput":  "Check ReconcileProjectIndex",
	})
	var out1 bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(in1), BrainReprime: reprime, hookDeadline: testHookDeadline}, &out1); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	var resp1 PreInvocationOutput
	if err := json.Unmarshal(out1.Bytes(), &resp1); err != nil {
		t.Fatalf("unmarshal 1: %v", err)
	}
	if len(resp1.InjectSteps) == 0 || resp1.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("expected injectSteps on turn 1, got %+v", resp1)
	}
	if !strings.Contains(resp1.InjectSteps[0].SystemMessage.SystemMessage, "180k") && !strings.Contains(resp1.InjectSteps[0].SystemMessage.SystemMessage, "180K") {
		t.Errorf("expected 180K knee warning in systemMessage, got:\n%s", resp1.InjectSteps[0].SystemMessage.SystemMessage)
	}
	if reprimeCalled != 0 {
		t.Errorf("expected BrainReprime not called on turn 1, got %d", reprimeCalled)
	}

	// Shrink transcript by > 20% to simulate context compaction.
	if err := os.WriteFile(transcript, bytes.Repeat([]byte("a"), 120_000), 0o644); err != nil {
		t.Fatal(err)
	}
	in2, _ := json.Marshal(map[string]any{
		"conversationId": "conv-compact",
		"workspacePaths": []string{dir},
		"transcriptPath": transcript,
		"invocationNum":  2,
		"lastUserInput":  "Continue with ReconcileProjectIndex",
	})
	var out2 bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(in2), BrainReprime: reprime, hookDeadline: testHookDeadline}, &out2); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	var resp2 PreInvocationOutput
	if err := json.Unmarshal(out2.Bytes(), &resp2); err != nil {
		t.Fatalf("unmarshal 2: %v", err)
	}
	if reprimeCalled != 1 {
		t.Errorf("expected BrainReprime called once on compaction, got %d", reprimeCalled)
	}
	sys2 := resp2.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(sys2, "Re-primed Memory & Ready Phases") || !strings.Contains(sys2, "[FYR_COMPACT_REHYDRATE gen=1]") {
		t.Errorf("expected post-compaction memory re-prime in systemMessage, got:\n%s", sys2)
	}
}

func runKneeHookTurn(t *testing.T, home, dir, transcript, convID string, inv int, fields map[string]any, nBytes int) (string, PreInvocationBanner) {
	t.Helper()
	if err := os.WriteFile(transcript, bytes.Repeat([]byte("a"), nBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"conversationId": convID,
		"workspacePaths": []string{dir},
		"transcriptPath": transcript,
		"invocationNum":  1,
		"lastUserInput":  fmt.Sprintf("Check ReconcileProjectIndex turn %d", inv),
	}
	for k, v := range fields {
		payload[k] = v
	}
	rawIn, _ := json.Marshal(payload)
	var out bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(rawIn), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("PreInvocation inv=%d: %v", inv, err)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal PreInvocation: %v", err)
	}
	if len(resp.InjectSteps) == 0 || resp.InjectSteps[0].SystemMessage == nil {
		return "", PreInvocationBanner{}
	}
	msg := resp.InjectSteps[0].SystemMessage.SystemMessage
	return msg, parseStructuredBanner(t, msg)
}

func assertKneeBanner(t *testing.T, msg string, b PreInvocationBanner, wantSub string) {
	t.Helper()
	if wantSub == "" {
		if strings.Contains(msg, "[CONTEXT_KNEE_WARNING]") || b.TokenKneeWarning != "" {
			t.Fatalf("unexpected knee warning: msg=%q banner=%+v", msg, b)
		}
		return
	}
	if !strings.Contains(b.TokenKneeWarning, wantSub) ||
		!strings.Contains(b.TokenKneeWarning, "/fyr-handoff") ||
		!strings.Contains(b.TokenKneeWarning, "fresh conversation") {
		t.Fatalf("TokenKneeWarning = %q (Notices=%v), want %q with /fyr-handoff fresh conversation cue", b.TokenKneeWarning, b.Notices, wantSub)
	}
	for _, notice := range b.Notices {
		if strings.Contains(notice, "knee") {
			t.Fatalf("knee warning leaked into Notices: %v", b.Notices)
		}
	}
}

func TestRunHookPreInvocationPerModelKnee(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")

	// gemini-4-neon-high: 220K under 300K knee, 305K over 300K knee.
	msg1, b1 := runKneeHookTurn(t, home, dir, transcript, "conv-knee-neon", 1, map[string]any{"modelName": "gemini-4-neon-high"}, 880_000)
	assertKneeBanner(t, msg1, b1, "")
	msg2, b2 := runKneeHookTurn(t, home, dir, transcript, "conv-knee-neon", 2, map[string]any{"modelName": "gemini-4-neon-high"}, 1_220_000)
	assertKneeBanner(t, msg2, b2, ">= 300K 60% model knee")

	// gpt-oss-120b-medium: 80K triggers rounded 77K knee cleanly in TokenKneeWarning.
	msg3, b3 := runKneeHookTurn(t, home, dir, filepath.Join(t.TempDir(), "gpt.jsonl"), "conv-knee-gpt", 1, map[string]any{"modelName": "gpt-oss-120b-medium"}, 320_000)
	assertKneeBanner(t, msg3, b3, ">= 77K 60% model knee")
}

func TestRunHookPreInvocationKneeOverridesAndFallback(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := models.SaveCatalog(home, models.Catalog{
		UpdatedAt: "2026-11-20T00:00:00Z",
		Entries:   []models.CatalogEntry{{ID: "custom-wide-hook", DisplayName: "Wide", Status: "active", ContextWindow: 700000}},
	}); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(t.TempDir(), "override.jsonl")
	msg1, b1 := runKneeHookTurn(t, home, dir, transcript, "conv-knee-ovr", 1, map[string]any{"modelName": "custom-wide-hook"}, 1_400_000)
	assertKneeBanner(t, msg1, b1, "")
	msg2, b2 := runKneeHookTurn(t, home, dir, transcript, "conv-knee-ovr", 2, map[string]any{"modelName": "custom-wide-hook"}, 1_700_000)
	assertKneeBanner(t, msg2, b2, ">= 420K 60% model knee")

	// modelName="auto" falls back to conversations/<conv>.db gen_metadata (claude-opus-5-5-high => 300K knee).
	appDir := filepath.Join(home, ".gemini", "antigravity-cli")
	convID := "conv-knee-fallback"
	brainDir := filepath.Join(appDir, "brain", convID)
	convDir := filepath.Join(appDir, "conversations")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	seedGenMetadataModelT(t, filepath.Join(convDir, convID+".db"), "claude-opus-5-5-high")
	fbTranscript := filepath.Join(brainDir, "transcript.jsonl")
	msg3, b3 := runKneeHookTurn(t, home, dir, fbTranscript, convID, 1, map[string]any{
		"modelName": "auto", "artifactDirectoryPath": brainDir,
	}, 880_000)
	assertKneeBanner(t, msg3, b3, "")
	msg4, b4 := runKneeHookTurn(t, home, dir, fbTranscript, convID, 2, map[string]any{
		"modelName": "auto", "artifactDirectoryPath": brainDir,
	}, 1_220_000)
	assertKneeBanner(t, msg4, b4, ">= 300K 60% model knee")
}

func seedGenMetadataModelT(t *testing.T, dbPath, model string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB)`); err != nil {
		t.Fatal(err)
	}
	val := []byte(model)
	inner := binary.AppendUvarint(nil, uint64((19<<3)|2))
	inner = binary.AppendUvarint(inner, uint64(len(val)))
	inner = append(inner, val...)
	outer := binary.AppendUvarint(nil, uint64((1<<3)|2))
	outer = binary.AppendUvarint(outer, uint64(len(inner)))
	outer = append(outer, inner...)
	if _, err := db.Exec(`INSERT INTO gen_metadata(idx, data) VALUES (0, ?)`, outer); err != nil {
		t.Fatal(err)
	}
}

func TestRunHookPreInvocationDirtyFastPath(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	// Create 18 untracked dirty files (> 15 threshold).
	for i := 0; i < 18; i++ {
		writeFile(t, dir, fmt.Sprintf("dirty_%02d.go", i), fmt.Sprintf("package sample\nfunc Dirty%02d() {}\n", i))
	}

	inJSON, _ := json.Marshal(map[string]any{
		"conversationId": "conv-dirty",
		"workspacePaths": []string{dir},
		"invocationNum":  1,
		"lastUserInput":  "Inspect ReconcileProjectIndex behavior in service.go",
	})
	var out bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inJSON), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("Search: %v", err)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.InjectSteps) == 0 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("expected injectSteps on dirty fast-path")
	}
	sysMsg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(sysMsg, "dirty_00.go") || !strings.Contains(sysMsg, "FastPath: dirty") {
		t.Errorf("expected dirty fast-path flag + dirty file list, got:\n%s", sysMsg)
	}
}

func TestRunHookPreInvocationStoreDegradationFailOpen(t *testing.T) {
	t.Parallel()
	brokenDir := t.TempDir()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(brokenDir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(brokenDir, ".agents", "scratch")); err != nil {
		t.Fatal(err)
	}
	inJSON, _ := json.Marshal(map[string]any{
		"conversationId": "conv-broken",
		"workspacePaths": []string{brokenDir},
		"invocationNum":  1,
		"lastUserInput":  "Inspect ReconcileProjectIndex",
	})
	var out bytes.Buffer
	err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inJSON), hookDeadline: testHookDeadline}, &out)
	if err != nil {
		t.Fatalf("expected fail-open nil error on store failure, got: %v", err)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal degradation response: %v\nraw: %s", err, out.String())
	}
	if len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("expected degradation step, got: %+v", resp)
	}
	if resp.InjectSteps[0].SystemMessage.Metadata != nil {
		t.Errorf("degraded turn metadata = %v, want nil (BUG-523)", resp.InjectSteps[0].SystemMessage.Metadata)
	}
	sysMsg := resp.InjectSteps[0].SystemMessage.SystemMessage
	for _, want := range []string{
		"StoreError: store unavailable (",
		"run fyr index",
		"[FYR_TURN_CONTRACT] PRE_INVOCATION · STORE_DEGRADED",
	} {
		if !strings.Contains(sysMsg, want) {
			t.Errorf("degraded systemMessage missing %q:\n%s", want, sysMsg)
		}
	}

	// Mid-turn continuation (invocationNum > 1) suppresses repeated degraded banners.
	inMid, _ := json.Marshal(map[string]any{
		"conversationId": "conv-broken",
		"workspacePaths": []string{brokenDir},
		"invocationNum":  2,
		"lastUserInput":  "Inspect ReconcileProjectIndex",
	})
	var midOut bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inMid), hookDeadline: testHookDeadline}, &midOut); err != nil {
		t.Fatalf("mid-turn degraded: %v", err)
	}
	var midResp PreInvocationOutput
	if err := json.Unmarshal(midOut.Bytes(), &midResp); err != nil {
		t.Fatal(err)
	}
	if len(midResp.InjectSteps) != 0 {
		t.Errorf("expected 0 injectSteps on mid-turn degraded invocationNum=2, got %+v", midResp.InjectSteps)
	}

	// `fyr vet` also falls back to stateless vetting when store is unavailable.
	var vetOut bytes.Buffer
	if err := Search(Options{Dir: brokenDir, Home: home, Vet: "Inspect ReconcileProjectIndex"}, &vetOut); err != nil {
		t.Fatalf("Search --vet on brokenDir: %v", err)
	}
	if !strings.Contains(vetOut.String(), "[FYR_TURN_CONTRACT]") {
		t.Errorf("expected [FYR_TURN_CONTRACT] from Search --vet fallback, got:\n%s", vetOut.String())
	}
}

func TestRunHookPreInvocationAutoInitsUnindexedDir(t *testing.T) {
	t.Parallel()
	rawDir, home := t.TempDir(), t.TempDir()
	writeFile(t, rawDir, "service.go", hookSampleServiceSrc)
	for i := 0; i < 20; i++ {
		writeFile(t, rawDir, fmt.Sprintf("extra_%02d.go", i), fmt.Sprintf("package sample\nfunc Extra%02d() {}\n", i))
	}
	if err := os.MkdirAll(filepath.Join(rawDir, "nested-clone", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	callPreInv := func(convID, prompt string) string {
		inJSON, _ := json.Marshal(map[string]any{"conversationId": convID, "workspacePaths": []string{rawDir}, "invocationNum": 1, "lastUserInput": prompt})
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inJSON), hookDeadline: 10 * time.Second}, &out); err != nil {
			t.Fatalf("pre-invocation(%s): %v", convID, err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
			t.Fatalf("unmarshal(%s): err=%v resp=%+v", convID, err, resp)
		}
		return resp.InjectSteps[0].SystemMessage.SystemMessage
	}

	sysMsg := callPreInv("conv-auto-init", "Investigate ReconcileProjectIndex failure on modified blobs")
	if !strings.Contains(sysMsg, "[FYR_TURN_CONTRACT] PRE_INVOCATION") {
		t.Errorf("Turn 1 auto-init systemMessage missing turn contract:\n%s", sysMsg)
	}
	if strings.Contains(sysMsg, ">15 dirty files") || strings.Contains(sysMsg, "# fast-path:") {
		t.Errorf("Turn 1 auto-init with >20 files unexpectedly took dirty fast-path:\n%s", sysMsg)
	}

	sysMsg2 := callPreInv("conv-auto-init-2", "Inspect BetaValidator in service.go")
	if strings.Contains(sysMsg2, ">15 dirty files") || strings.Contains(sysMsg2, "# fast-path:") {
		t.Errorf("Turn 2 uncommitted repo (diffN=0) unexpectedly took dirty fast-path:\n%s", sysMsg2)
	}
	if !strings.Contains(sysMsg2, "Targets:   service.go") {
		t.Errorf("Turn 2 systemMessage missing service.go target:\n%s", sysMsg2)
	}
	var sliceOut bytes.Buffer
	if err := Search(Options{Dir: rawDir, Home: home, Slice: "BetaValidator"}, &sliceOut); err != nil || !strings.Contains(sliceOut.String(), "BetaValidator") {
		t.Errorf("auto-initialized search.db missing BetaValidator on slice query: err=%v out=%s", err, sliceOut.String())
	}
	excludeData, err := os.ReadFile(filepath.Join(rawDir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("read .git/info/exclude: %v", err)
	}
	for _, wantPattern := range []string{".agents/scratch/*", "/nested-clone/"} {
		if !strings.Contains(string(excludeData), wantPattern) {
			t.Errorf(".git/info/exclude missing %q:\n%s", wantPattern, string(excludeData))
		}
	}
	if _, err := os.Stat(filepath.Join(rawDir, ".gitignore")); !os.IsNotExist(err) {
		t.Errorf("expected tracked .gitignore not to be created, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(rawDir, ".agents", "scratch", "search.db")); err != nil {
		t.Errorf("expected .agents/scratch/search.db to be created: %v", err)
	}
	if err := ensureHookProjectReady(os.TempDir()); err == nil {
		t.Errorf("expected ensureHookProjectReady(os.TempDir()) to refuse system temp root")
	}
}

func TestRunHookPreToolUseAndStop(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "service.go", hookSampleServiceSrc+"\n"+strings.Repeat("// pad\n", 250))
	commitAll(t, dir, "pad service.go above 250L for hard [UNCHANGED] test")

	// 1. First read_file on service.go is allowed.
	readCall := func() HookDecisionOutput {
		req, _ := json.Marshal(map[string]any{
			"conversationId": "conv-tools",
			"workspacePaths": []string{dir},
			"toolCall": map[string]any{
				"name": "read_file",
				"args": map[string]any{"Path": "service.go"},
			},
		})
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("read_file hook: %v", err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return dec
	}
	if d := readCall(); d.Decision != "allow" {
		t.Fatalf("1st read_file want allow, got %+v", d)
	}
	// 2. Bash single-file cat on already-read service.go is denied with [UNCHANGED]; persistent stamp stays active.
	bashReq, _ := json.Marshal(map[string]any{"conversationId": "conv-tools", "workspacePaths": []string{dir}, "toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "cat service.go"}}})
	var bashOut bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(bashReq), hookDeadline: testHookDeadline}, &bashOut); err != nil {
		t.Fatalf("run_command hook: %v", err)
	}
	var bashDec HookDecisionOutput
	if err := json.Unmarshal(bashOut.Bytes(), &bashDec); err != nil {
		t.Fatal(err)
	}
	if bashDec.Decision != "deny" || !strings.Contains(bashDec.Reason, "[UNCHANGED]") {
		t.Errorf("expected cat service.go to be denied after read_file, got %+v", bashDec)
	}

	// 3. Re-read remains blocked while sha256 matches, then modify service.go on disk and check edit_file pre-write hash guard.
	if d := readCall(); d.Decision != "deny" {
		t.Fatalf("re-read with persistent stamp want deny, got %+v", d)
	}
	writeFile(t, dir, "service.go", "package sample\nfunc ReconcileProjectIndex(root string) error { return nil }\n")
	editReq, _ := json.Marshal(map[string]any{"conversationId": "conv-tools", "workspacePaths": []string{dir}, "toolCall": map[string]any{"name": "edit_file", "args": map[string]any{"Path": "service.go"}}})
	var editOut bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(editReq), hookDeadline: testHookDeadline}, &editOut); err != nil {
		t.Fatalf("edit_file hook: %v", err)
	}
	var editDec HookDecisionOutput
	if err := json.Unmarshal(editOut.Bytes(), &editDec); err != nil {
		t.Fatal(err)
	}
	if editDec.Decision != "deny" || !strings.Contains(editDec.Reason, "[MODIFIED]") {
		t.Errorf("expected edit_file on externally modified file to be denied with [MODIFIED], got %+v", editDec)
	}

	// 4. Stop hook returns decision: allow.
	stopReq, _ := json.Marshal(map[string]any{
		"conversationId":    "conv-tools",
		"workspacePaths":    []string{dir},
		"terminationReason": "COMPLETE",
		"fullyIdle":         true,
	})
	var stopOut bytes.Buffer
	if err := Search(Options{Home: home, Hook: "stop", HookIn: bytes.NewReader(stopReq), hookDeadline: testHookDeadline}, &stopOut); err != nil {
		t.Fatalf("stop hook: %v", err)
	}
	var stopDec HookDecisionOutput
	if err := json.Unmarshal(stopOut.Bytes(), &stopDec); err != nil {
		t.Fatal(err)
	}
	if stopDec.Decision != "allow" {
		t.Errorf("expected stop hook allow, got %+v", stopDec)
	}
}

func TestRunHookPreInvocationFenceAndTurnContract(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}

	inJSON, _ := json.Marshal(map[string]any{
		"conversationId": "conv-fence-contract",
		"workspacePaths": []string{dir},
		"invocationNum":  1,
		"lastUserInput":  "Fix ReconcileProjectIndex in service.go when root is empty and run go test",
	})
	var out bytes.Buffer
	catalog := loadInstalledRepoSkillCatalog(t)
	err := Search(Options{
		Dir:          dir,
		Home:         home,
		Hook:         "pre-invocation",
		HookIn:       bytes.NewReader(inJSON),
		hookDeadline: testHookDeadline,
		SkillCatalog: func(_ string) []SkillMeta { return catalog },
		BrainTurnContext: func(d, h, p string, files []string) TurnBrainContext {
			return TurnBrainContext{
				Memories: []MatchedRecord{
					{ID: "MEMORY-reconcile", Kind: "memory", Title: "Reconcile invariant", Provenance: "operator", Body: "Keep reconcile deterministic."},
				},
			}
		},
	}, &out)
	if err != nil {
		t.Fatalf("Search --hook pre-invocation: %v", err)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("expected 1 injectStep, got %+v", resp)
	}
	sysMsg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.HasPrefix(sysMsg, "```text\n") || !strings.HasSuffix(sysMsg, "\n```") || strings.Count(sysMsg, "```") != 2 {
		t.Fatalf("expected strictly one text fenced block with no surrounding prose, got:\n%s", sysMsg)
	}
	parsed := parseStructuredBanner(t, sysMsg)
	if parsed.Surface != "PRE_INVOCATION" || parsed.Contract != "[FYR_TURN_CONTRACT]" ||
		parsed.Intent != "BUG" || parsed.Gate != "ENRICH_AND_PROCEED" || parsed.Directive != "ENRICH_AND_PROCEED" {
		t.Errorf("parsed envelope metadata mismatch: %+v\nraw:\n%s", parsed, sysMsg)
	}
	if len(parsed.Skills) != 0 {
		t.Errorf("routine PreInvocation leaked unrequested skills under ADR-546: %v", parsed.Skills)
	}
	if parsed.Enrichment == nil || len(parsed.Enrichment.Records) != 1 ||
		parsed.Enrichment.Records[0].ID != "MEMORY-reconcile" ||
		parsed.Enrichment.Records[0].Provenance != "operator" ||
		parsed.Enrichment.Records[0].Note != "Keep reconcile deterministic." ||
		parsed.Enrichment.AstSlice != "" ||
		parsed.Enrichment.Trust == "" {
		t.Errorf("parsed enrichment mismatch: %+v\nraw:\n%s", parsed.Enrichment, sysMsg)
	}
}

func invokePreToolBashT(t *testing.T, dir, home, convID, cmd string) HookDecisionOutput {
	t.Helper()
	req, _ := json.Marshal(map[string]any{
		"conversationId": convID,
		"workspacePaths": []string{dir},
		"toolCall":       map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": cmd}},
	})
	var out bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("pre-tool-use %q: %v", cmd, err)
	}
	var dec HookDecisionOutput
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatalf("unmarshal %q: %v", out.String(), err)
	}
	return dec
}

func TestRunHookPreToolBashChainClamping(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	var big strings.Builder
	big.WriteString("package sub\n\n")
	for i := 1; i <= 620; i++ {
		fmt.Fprintf(&big, "func BigFn%03d() int { return %d }\n", i, i)
	}
	writeFile(t, dir, "sub/big.go", big.String())
	writeFile(t, dir, "sub/small.go", "package sub\n\nfunc SmallFn() int { return 1 }\n")
	commitAll(t, dir, "add sub files")

	if d := invokePreToolBashT(t, dir, home, "conv-bash-cat", "cd sub && cat small.go && cat big.go"); d.Decision != "deny" || !strings.HasPrefix(d.Reason, "[CLAMPED]\n") || !strings.Contains(d.Reason, "sub/big.go") {
		t.Fatalf("chained cd && cat big.go = %+v, want deny [CLAMPED] for sub/big.go", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-bash-cat", "cat sub/small.go"); d.Decision != "allow" {
		t.Fatalf("sub/small.go after aborted chain = %+v, want allow (not stamped)", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-bash-nl", "nl -ba sub/big.go"); d.Decision != "deny" || !strings.HasPrefix(d.Reason, "[CLAMPED]\n") {
		t.Fatalf("unranged nl -ba sub/big.go = %+v, want deny [CLAMPED]", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-bash-bat", "bat sub/big.go"); d.Decision != "deny" || !strings.HasPrefix(d.Reason, "[CLAMPED]\n") {
		t.Fatalf("unranged bat sub/big.go = %+v, want deny [CLAMPED]", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-bash-bat", "bat -r 1:25 sub/big.go; sed -n '26,50p' sub/big.go"); d.Decision != "allow" {
		t.Fatalf("ranged bat ; sed after clamp = %+v, want allow", d)
	}
}

func TestRunHookPreToolBashChainDedupAndBypass(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	pad := strings.Repeat("// pad\n", 260)
	writeFile(t, dir, "sub/a.go", "package sub\n\nfunc Alpha() int { return 1 }\n"+pad)
	writeFile(t, dir, "sub/b.go", "package sub\n\nfunc Beta() int { return 2 }\n"+pad)
	writeFile(t, dir, "sub/c.go", "package sub\n\nfunc Gamma() int { return 3 }\n"+pad)
	commitAll(t, dir, "add sub a/b/c")

	if d := invokePreToolBashT(t, dir, home, "conv-chain-dedup", "cd sub && head -n 3 a.go && cat b.go"); d.Decision != "allow" {
		t.Fatalf("1st chained read = %+v, want allow", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-chain-dedup", "sed -n '1,3p' sub/a.go"); d.Decision != "deny" || !strings.HasPrefix(d.Reason, "[UNCHANGED]") {
		t.Fatalf("repeat ranged read of sub/a.go = %+v, want deny [UNCHANGED]", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-chain-dedup", "cat sub/c.go ; cat sub/b.go"); d.Decision != "deny" || !strings.HasPrefix(d.Reason, "[UNCHANGED]") {
		t.Fatalf("chain containing already-read sub/b.go = %+v, want deny [UNCHANGED]", d)
	}
	if d := invokePreToolBashT(t, dir, home, "conv-chain-dedup", "cat sub/c.go"); d.Decision != "allow" {
		t.Fatalf("sub/c.go after denied chain = %+v, want allow (not stamped)", d)
	}
	for _, cmd := range []string{
		"grep Alpha sub/a.go | head -n 5",
		"cat sub/b.go > out.txt",
		"cat $(echo sub/b.go)",
		"cat sub/*.go",
		"cat sub/b.go &",
	} {
		if d := invokePreToolBashT(t, dir, home, "conv-chain-dedup", cmd); d.Decision != "allow" {
			t.Errorf("bypass command %q = %+v, want allow", cmd, d)
		}
	}
}

func TestRunHookPreToolBashHonorsArgsCwdNoHooks(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	otherDir := setupHookRepo(t)
	home := t.TempDir()

	// Without no-hooks, interactive git add -p is denied in both dir and otherDir.
	if d := invokePreToolBashT(t, dir, home, "conv-nohooks-cwd", "git add -p"); d.Decision != "deny" || !strings.Contains(d.Reason, "[INTERACTIVE_STDIN]") {
		t.Fatalf("baseline interactive git add -p = %+v, want deny [INTERACTIVE_STDIN]", d)
	}

	// Place .agents/scratch/no-hooks ONLY in otherDir while dir still has hooks enabled.
	writeFile(t, otherDir, ".agents/scratch/no-hooks", "1\n")
	req, _ := json.Marshal(map[string]any{
		"conversationId": "conv-nohooks-cwd",
		"workspacePaths": []string{dir},
		"toolCall": map[string]any{
			"name": "run_command",
			"args": map[string]any{
				"CommandLine": "git add -p",
				"Cwd":         otherDir,
			},
		},
	})
	var out bytes.Buffer
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("pre-tool-use with Args.Cwd no-hooks: %v", err)
	}
	var dec HookDecisionOutput
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatalf("unmarshal %q: %v", out.String(), err)
	}
	if dec.Decision != "allow" {
		t.Fatalf("Args.Cwd with .agents/scratch/no-hooks = %+v, want allow before checkInteractiveBashGuard", dec)
	}

	// Subdirectory inside otherDir also resolves to otherDir's checkout root no-hooks.
	subDir := filepath.Join(otherDir, "nested", "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	reqSub, _ := json.Marshal(map[string]any{
		"conversationId": "conv-nohooks-cwd-sub",
		"workspacePaths": []string{dir},
		"toolCall": map[string]any{
			"name": "run_command",
			"args": map[string]any{
				"CommandLine": "git add -p",
				"cwd":         subDir,
			},
		},
	})
	out.Reset()
	if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(reqSub), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("pre-tool-use with nested Args.cwd no-hooks: %v", err)
	}
	dec = HookDecisionOutput{}
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil || dec.Decision != "allow" {
		t.Fatalf("nested Args.cwd with root no-hooks = %+v (%v), want allow", dec, err)
	}
}

func TestMidTurnSkipRehydrationAndOncePerGenGuard(t *testing.T) {
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	writeFile(t, dir, "dirty_live.go", "package sample\nfunc DirtyLive() {}\n")

	preRow, cpRow, postRow := synthetic0752TranscriptRows()
	const convID = "conv-midturn-rehydrate"
	tr := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(tr, []byte(preRow+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokPfx := "ghp" + "_"
	secretVal := tokPfx + strings.Repeat("a", 36)
	ledger := trail.FormatCompactLedger(trail.CompactLedger{
		Version:        1,
		ConversationID: convID,
		PlanID:         "PLAN-TEST",
		ActivePhase:    "Phase 2A-1",
		NextBox:        "Wire hooks",
		NextStep:       "Sync pretool " + secretVal + "\x1b[31m\x00",
		Decisions:      []string{"D1 pure-Go tree state"},
	})
	if _, err := trail.WriteCompactLedger(dir, convID, []byte(ledger)); err != nil {
		t.Fatalf("WriteCompactLedger: %v", err)
	}

	prompt := "Implement ReconcileProjectIndex in service.go"
	runPre := func(inv int, extra map[string]any) PreInvocationOutput {
		p := map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"transcriptPath": tr,
			"invocationNum":  inv,
			"lastUserInput":  prompt,
		}
		for k, v := range extra {
			p[k] = v
		}
		raw, _ := json.Marshal(p)
		var out bytes.Buffer
		if err := Search(Options{
			Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(raw), hookDeadline: testHookDeadline,
			BrainReprime: func(_, _ string) string { return "# Re-primed Memory\n- MEM-1: pure Go" },
		}, &out); err != nil {
			t.Fatalf("pre-invocation inv=%d: %v", inv, err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal inv=%d: %v", inv, err)
		}
		return resp
	}

	// Turn 1: establishes turn_count=1, gen=0.
	r1 := runPre(0, nil)
	if len(r1.InjectSteps) != 1 {
		t.Fatalf("turn 1 inv 0 = %+v", r1)
	}

	// Mid-turn compaction happens; PreInvocation runs with skip==true (continuationActive=true, same Turn-0 prompt) and PATH="" (zero git subprocesses!).
	if err := os.WriteFile(tr, []byte(preRow+"\n"+cpRow+"\n"+postRow+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	rSkipRehydrate := runPre(1, map[string]any{"continuationActive": true})
	if len(rSkipRehydrate.InjectSteps) != 1 || rSkipRehydrate.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("mid-turn skip after compaction expected 1 rehydrate step, got %+v", rSkipRehydrate)
	}
	msg := rSkipRehydrate.InjectSteps[0].SystemMessage.SystemMessage
	for _, want := range []string{"[FYR_COMPACT_REHYDRATE gen=1]", "BEGIN DATA", "END DATA", "reference data only", "dirty_live.go", "Phase 2A-1", "MEM-1"} {
		if !strings.Contains(msg, want) {
			t.Errorf("mid-turn rehydrate missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, tokPfx) || strings.Contains(msg, "\x1b") || strings.Contains(msg, "\x00") || strings.Contains(msg, "[FYR_TURN_CONTRACT]") {
		t.Errorf("mid-turn rehydrate leaked secret/control or re-vetted full turn contract:\n%s", msg)
	}

	db := openDB(t, dir)
	var gen, turnCount, reprimed int
	if err := db.QueryRow(`SELECT generation_id, turn_count, last_reprimed_generation FROM session_meta WHERE conversation_id = ?`, convID).Scan(&gen, &turnCount, &reprimed); err != nil {
		t.Fatal(err)
	}
	if gen != 1 || turnCount != 1 || reprimed != 1 {
		t.Fatalf("after mid-turn skip rehydrate: gen=%d turnCount=%d reprimed=%d, want (1, 1, 1)", gen, turnCount, reprimed)
	}

	// Next mid-turn call in same gen MUST NOT duplicate rehydration.
	rSkip2 := runPre(2, map[string]any{"continuationActive": true})
	if len(rSkip2.InjectSteps) != 0 {
		t.Fatalf("duplicate mid-turn rehydrate in same gen: %+v", rSkip2)
	}
	// Genuine new user turn in same gen MUST NOT duplicate rehydration either.
	rNewTurn := runPre(3, map[string]any{"initialNumSteps": 6, "stepIdx": 6})
	if len(rNewTurn.InjectSteps) == 1 && strings.Contains(rNewTurn.InjectSteps[0].SystemMessage.SystemMessage, "[FYR_COMPACT_REHYDRATE") {
		t.Fatalf("new turn in already-reprimed gen 1 duplicated rehydration:\n%s", rNewTurn.InjectSteps[0].SystemMessage.SystemMessage)
	}
}

func TestBuildCompactRehydrateBoundsAndSymlinkFailOpen(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	writeFile(t, dir, "dirty_a.go", "package sample\nfunc DirtyA() {}\n")

	// 1. Oversized inputs strictly stay <= 2500 B while keeping crypto/rand fence intact.
	tokPfx := "ghp" + "_"
	bigBrain := "# Memory\n" + strings.Repeat("- item "+tokPfx+strings.Repeat("b", 36)+"\n", 60)
	sec := hooks.BuildCompactRehydrateSection(dir, "conv-bound", 2, bigBrain)
	if len(sec) == 0 || len(sec) > 2500 {
		t.Fatalf("BuildCompactRehydrateSection len = %d, want 1..2500", len(sec))
	}
	if !strings.Contains(sec, "[FYR_COMPACT_REHYDRATE gen=2]") || !strings.Contains(sec, "BEGIN DATA") || !strings.Contains(sec, "END DATA") || strings.Contains(sec, tokPfx) {
		t.Fatalf("BuildCompactRehydrateSection fence/redaction check failed:\n%s", sec)
	}

	// 2. Symlinked compact-ledger fails open: omits symlinked file while keeping live tree + brainReprime.
	evilFile := filepath.Join(t.TempDir(), "evil-ledger.md")
	if err := os.WriteFile(evilFile, []byte("SECRET_SYMLINK_PAYLOAD"), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evilFile, trail.CompactLedgerPath(dir, "conv-sym")); err == nil {
		got := hooks.BuildCompactRehydrateSection(dir, "conv-sym", 1, "# Brain\n- MEM-ok")
		if strings.Contains(got, "SECRET_SYMLINK_PAYLOAD") {
			t.Fatalf("symlinked compact-ledger leaked into rehydration:\n%s", got)
		}
		if !strings.Contains(got, "dirty_a.go") || !strings.Contains(got, "MEM-ok") {
			t.Fatalf("fail-open rehydration dropped live tree or brainReprime:\n%s", got)
		}
	}
}

func TestEmptyConvIDKneeDedupAcrossTurnsAndMidTurnCompass(t *testing.T) {
	t.Parallel()
	const neonModel = "gemini-4-neon-high"
	const kneeSentinel = "__knee_warn__:300000:0"

	t.Run("turn0_dedup_and_midturn_share_default", func(t *testing.T) {
		t.Parallel()
		dir, home := setupIndexedCompassRepo(t)
		tr := filepath.Join(t.TempDir(), "tr-turn0.jsonl")
		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, neonModel, 305_000))

		r1, _ := runPreCompactHook(t, home, dir, "", tr, 0, neonModel, "Check ReconcileProjectIndex in service.go", false)
		if len(r1.InjectSteps) != 1 || r1.InjectSteps[0].SystemMessage == nil {
			t.Fatalf("turn 1 injectSteps = %+v", r1)
		}
		assertKneeBanner(t, r1.InjectSteps[0].SystemMessage.SystemMessage, parseStructuredBanner(t, r1.InjectSteps[0].SystemMessage.SystemMessage), ">= 300K 60% model knee")

		db := openDB(t, dir)
		if cnt := count(t, db, `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = 'default' AND generation_id = 0 AND resolved_path = ? AND start_line = -4`, kneeSentinel); cnt != 1 {
			t.Fatalf("read_ledger default knee sentinel count = %d, want 1", cnt)
		}
		if cnt := count(t, db, `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = '' AND start_line = -4`); cnt != 0 {
			t.Fatalf("read_ledger raw empty conversation_id sentinel count = %d, want 0", cnt)
		}

		// Consecutive Turn-0 with empty conversationId must suppress duplicate knee warning.
		r2, _ := runPreCompactHook(t, home, dir, "", tr, 0, neonModel, "Update AlphaHelper in service.go", false)
		if len(r2.InjectSteps) == 1 && r2.InjectSteps[0].SystemMessage != nil {
			msg2 := r2.InjectSteps[0].SystemMessage.SystemMessage
			assertKneeBanner(t, msg2, parseStructuredBanner(t, msg2), "")
		}

		// Mid-turn continuation with empty conversationId shares dedup state with Turn-0 on "default".
		rMid, _ := runPreCompactHook(t, home, dir, "", tr, 1, neonModel, "Update AlphaHelper in service.go", true)
		if len(rMid.InjectSteps) != 0 {
			t.Fatalf("mid-turn after Turn-0 knee warning emitted unexpectedly: %+v", rMid)
		}
	})

	t.Run("midturn_hard_suppresses_empty_conv_turn0", func(t *testing.T) {
		t.Parallel()
		dir, home := setupIndexedCompassRepo(t)
		tr := filepath.Join(t.TempDir(), "tr-mid.jsonl")
		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, neonModel, 100_000))
		if r, _ := runPreCompactHook(t, home, dir, "", tr, 1, neonModel, "Check ReconcileProjectIndex in service.go", false); len(r.InjectSteps) != 1 {
			t.Fatalf("turn 1 = %+v", r)
		}
		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(2, neonModel, 305_000))
		rHard, _ := runPreCompactHook(t, home, dir, "", tr, 2, neonModel, "Check ReconcileProjectIndex in service.go", true)
		assertCompassMsgBounds(t, rHard, "[PRE_COMPACT_HARD]")

		appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(3, neonModel, 315_000))
		rNext, _ := runPreCompactHook(t, home, dir, "", tr, 3, neonModel, "Update BetaValidator in service.go", false)
		if len(rNext.InjectSteps) != 1 || rNext.InjectSteps[0].SystemMessage == nil {
			t.Fatalf("turn 2 envelope = %+v", rNext)
		}
		msgNext := rNext.InjectSteps[0].SystemMessage.SystemMessage
		assertKneeBanner(t, msgNext, parseStructuredBanner(t, msgNext), "")
	})

	t.Run("direct_handleParallelHookTurn_empty_and_default_state", func(t *testing.T) {
		t.Parallel()
		dir, home := setupIndexedCompassRepo(t)
		sc, err := prepareHookScope(dir)
		if err != nil {
			t.Fatalf("prepareHookScope: %v", err)
		}
		defer sc.st.close()

		in := HookInput{
			WorkspacePaths: []string{dir},
			ModelName:      neonModel,
			LastUserInput:  "Check ReconcileProjectIndex in service.go",
		}
		const est = 305_000
		emptyState := SessionState{EstTokens: est, TurnCount: 1}
		sys1, _ := handleParallelHookTurn(context.Background(), Options{Home: home}, sc, dir, in, emptyState, in.LastUserInput, in.LastUserInput, time.Now())
		assertKneeBanner(t, sys1, parseStructuredBanner(t, sys1), ">= 300K 60% model knee")

		db := openDB(t, dir)
		if cnt := count(t, db, `SELECT COUNT(*) FROM read_ledger WHERE conversation_id = 'default' AND generation_id = 0 AND resolved_path = ? AND start_line = -4`, kneeSentinel); cnt != 1 {
			t.Fatalf("direct HandleParallelHookTurn default sentinel count = %d, want 1", cnt)
		}

		sys2, _ := handleParallelHookTurn(context.Background(), Options{Home: home}, sc, dir, in, emptyState, in.LastUserInput, in.LastUserInput, time.Now())
		if sys2 != "" {
			assertKneeBanner(t, sys2, parseStructuredBanner(t, sys2), "")
		}

		defaultState := SessionState{ConversationID: "default", EstTokens: est, TurnCount: 2}
		sys3, _ := handleParallelHookTurn(context.Background(), Options{Home: home}, sc, dir, in, defaultState, in.LastUserInput, in.LastUserInput, time.Now())
		if sys3 != "" {
			assertKneeBanner(t, sys3, parseStructuredBanner(t, sys3), "")
		}
	})
}

func TestContextKneeAutoContinueCue(t *testing.T) {
	t.Parallel()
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
				if err := os.WriteFile(cfgPath, []byte("{bad-json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantAutoHint: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := setupHookRepo(t)
			home := t.TempDir()
			tc.setup(t, home, dir)
			transcript := filepath.Join(t.TempDir(), "knee-"+tc.name+".jsonl")
			msg, b := runKneeHookTurn(t, home, dir, transcript, "conv-knee-auto-"+tc.name, 1, map[string]any{"modelName": "gemini-4-neon-high"}, 1_220_000)
			assertKneeBanner(t, msg, b, ">= 300K 60% model knee")
			if len(b.TokenKneeWarning) > 220 {
				t.Fatalf("TokenKneeWarning len = %d, want <= 220: %q", len(b.TokenKneeWarning), b.TokenKneeWarning)
			}
			for _, want := range []string{"fyr checkpoint save", "/compact", "/fyr-handoff", "fresh conversation"} {
				if !strings.Contains(b.TokenKneeWarning, want) {
					t.Errorf("TokenKneeWarning missing %q: %q", want, b.TokenKneeWarning)
				}
			}
			if got := strings.Contains(b.TokenKneeWarning, "auto-spawn enabled"); got != tc.wantAutoHint {
				t.Errorf("TokenKneeWarning auto-spawn enabled = %v, want %v: %q", got, tc.wantAutoHint, b.TokenKneeWarning)
			}
		})
	}
}

func TestContextKneeAutoContinueSuppressedForSubagent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		extraFields  map[string]any
		wantSubagent bool
		wantAutoHint bool
	}{
		{
			name:         "main_turn_retains_auto_spawn_hint",
			extraFields:  map[string]any{"modelName": "gemini-4-neon-high"},
			wantSubagent: false,
			wantAutoHint: true,
		},
		{
			name:         "subagent_role_suppresses_auto_spawn_hint",
			extraFields:  map[string]any{"modelName": "gemini-4-neon-high", "agentName": "reviewer"},
			wantSubagent: true,
			wantAutoHint: false,
		},
		{
			name:         "subagent_parent_conv_suppresses_auto_spawn_hint",
			extraFields:  map[string]any{"modelName": "gemini-4-neon-high", "parentConversationId": "conv-parent-1"},
			wantSubagent: true,
			wantAutoHint: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := setupHookRepo(t)
			home := t.TempDir()
			if _, _, err := conversations.ContinuationOn(home, conversations.ContinuationOnOptions{ProjectRoot: dir}); err != nil {
				t.Fatalf("ContinuationOn: %v", err)
			}
			transcript := filepath.Join(t.TempDir(), "knee-sub-"+tc.name+".jsonl")
			msg, b := runKneeHookTurn(t, home, dir, transcript, "conv-knee-sub-"+tc.name, 1, tc.extraFields, 1_220_000)
			assertKneeBanner(t, msg, b, ">= 300K 60% model knee")
			if tc.wantSubagent && !strings.Contains(msg, "subagent fast-path:") {
				t.Fatalf("expected subagent fast-path notice in systemMessage:\n%s", msg)
			}
			if got := strings.Contains(b.TokenKneeWarning, "auto-spawn enabled"); got != tc.wantAutoHint {
				t.Errorf("TokenKneeWarning auto-spawn enabled = %v, want %v: %q", got, tc.wantAutoHint, b.TokenKneeWarning)
			}
			if gotMsg := strings.Contains(msg, "auto-spawn enabled"); gotMsg != tc.wantAutoHint {
				t.Errorf("systemMessage auto-spawn enabled = %v, want %v:\n%s", gotMsg, tc.wantAutoHint, msg)
			}
		})
	}
}

func TestMidTurnPreCompactAutoContinueSuppressedForSubagent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		extraFields  map[string]any
		wantAutoHint bool
	}{
		{
			name:         "main_midturn_retains_auto_spawn_hint",
			extraFields:  map[string]any{"modelName": "gemini-4-neon-high"},
			wantAutoHint: true,
		},
		{
			name:         "subagent_role_midturn_suppresses_auto_spawn_hint",
			extraFields:  map[string]any{"modelName": "gemini-4-neon-high", "agentName": "reviewer"},
			wantAutoHint: false,
		},
		{
			name:         "subagent_parent_conv_midturn_suppresses_auto_spawn_hint",
			extraFields:  map[string]any{"modelName": "gemini-4-neon-high", "parentConversationId": "conv-parent-1"},
			wantAutoHint: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, home := setupIndexedCompassRepo(t)
			if _, _, err := conversations.ContinuationOn(home, conversations.ContinuationOnOptions{ProjectRoot: dir}); err != nil {
				t.Fatalf("ContinuationOn: %v", err)
			}
			convID := "conv-midturn-sub-" + tc.name
			tr := filepath.Join(t.TempDir(), "tr-"+tc.name+".jsonl")
			appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(1, "gemini-4-neon-high", 100_000))
			// Seed Turn 1 so Turn 2 enters the mid-turn compass path (skip == true).
			t1Payload := map[string]any{
				"conversationId": convID,
				"transcriptPath": tr,
				"lastUserInput":  "Fix ReconcileProjectIndex in service.go",
				"invocationNum":  1,
				"workspacePaths": []string{dir},
				"modelName":      "gemini-4-neon-high",
			}
			for k, v := range tc.extraFields {
				t1Payload[k] = v
			}
			var r1 PreInvocationOutput
			runCompassHookJSON(t, home, dir, "pre-invocation", t1Payload, testHookDeadline, &r1)

			// Cross 80% soft knee (240k) on mid-turn invocation (continuationActive=true -> skip == true).
			appendCompassTranscriptLine(t, tr, formatCompassPlannerLine(2, "gemini-4-neon-high", 242_000))
			t2Payload := map[string]any{
				"conversationId":     convID,
				"transcriptPath":     tr,
				"lastUserInput":      "Fix ReconcileProjectIndex in service.go",
				"invocationNum":      2,
				"continuationActive": true,
				"workspacePaths":     []string{dir},
				"modelName":          "gemini-4-neon-high",
			}
			for k, v := range tc.extraFields {
				t2Payload[k] = v
			}
			var r2 PreInvocationOutput
			runCompassHookJSON(t, home, dir, "pre-invocation", t2Payload, testHookDeadline, &r2)
			msg := assertCompassMsgBounds(t, r2, "[PRE_COMPACT_DUE]")
			if got := strings.Contains(msg, "auto-spawn enabled"); got != tc.wantAutoHint {
				t.Errorf("mid-turn [PRE_COMPACT_DUE] auto-spawn enabled = %v, want %v:\n%s", got, tc.wantAutoHint, msg)
			}
		})
	}
}

func TestSessionStartGCForwardingAndBounds(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	req, _ := json.Marshal(map[string]any{"conversationId": "conv-gc", "workspacePaths": []string{dir}})

	// 1. SessionStartGC is forwarded from search.Options -> hooks.Options and runs < 250ms.
	var out bytes.Buffer
	var gotHome, gotRoot string
	var gotDeadline bool
	t0 := time.Now()
	err := Search(Options{
		Home:         home,
		Hook:         "session-start",
		HookIn:       bytes.NewReader(req),
		hookDeadline: testHookDeadline,
		SessionStartGC: func(ctx context.Context, h, r string, now time.Time) string {
			gotHome, gotRoot = h, r
			_, gotDeadline = ctx.Deadline()
			if now.IsZero() {
				t.Error("expected non-zero now")
			}
			return "2 expired dirs cleaned\n\x1b[32mignored"
		},
	}, &out)
	if err != nil {
		t.Fatalf("Search(session-start): %v", err)
	}
	if elapsed := time.Since(t0); elapsed >= 250*time.Millisecond {
		t.Logf("note: SessionStart with SessionStartGC elapsed %v under parallel load", elapsed)
	}
	if gotHome != home || gotRoot != dir || !gotDeadline {
		t.Fatalf("SessionStartGC args = (home=%q root=%q hasDeadline=%v), want (%q, %q, true)", gotHome, gotRoot, gotDeadline, home, dir)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("unexpected SessionStart response: %+v (%v)", resp, err)
	}
	msg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if len(msg) > sessionStartMaxBytes || !strings.Contains(msg, "GC:        2 expired dirs cleaned") || strings.Contains(msg, "\x1b") {
		t.Fatalf("unexpected SessionStart GC capsule (len=%d):\n%s", len(msg), msg)
	}

	// 2. Nil / empty SessionStartGC fails open cleanly without GC line.
	for _, fn := range []func(context.Context, string, string, time.Time) string{
		nil,
		func(context.Context, string, string, time.Time) string { return "" },
	} {
		out.Reset()
		if err := Search(Options{Home: home, Hook: "session-start", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline, SessionStartGC: fn}, &out); err != nil {
			t.Fatalf("Search(session-start empty/nil): %v", err)
		}
		var emptyResp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &emptyResp); err != nil || len(emptyResp.InjectSteps) != 1 || emptyResp.InjectSteps[0].SystemMessage == nil {
			t.Fatalf("unexpected empty-GC SessionStart response: %+v (%v)", emptyResp, err)
		}
		if strings.Contains(emptyResp.InjectSteps[0].SystemMessage.SystemMessage, "GC:") {
			t.Fatalf("empty/nil SessionStartGC rendered GC line:\n%s", emptyResp.InjectSteps[0].SystemMessage.SystemMessage)
		}
	}

	// 3. Slow SessionStartGC respects hookDeadline and fails open under < 250ms.
	out.Reset()
	tSlow := time.Now()
	if err := Search(Options{
		Home:         home,
		Hook:         "session-start",
		HookIn:       bytes.NewReader(req),
		hookDeadline: 20 * time.Millisecond,
		SessionStartGC: func(ctx context.Context, _, _ string, _ time.Time) string {
			<-ctx.Done()
			return "late"
		},
	}, &out); err != nil {
		t.Fatalf("Search(session-start slow): %v", err)
	}
	if elapsed := time.Since(tSlow); elapsed >= 250*time.Millisecond {
		t.Errorf("slow SessionStartGC elapsed = %v, want < 250ms", elapsed)
	}
	var slowResp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &slowResp); err != nil {
		t.Fatalf("slow SessionStartGC emitted invalid JSON %q: %v", out.String(), err)
	}
}
