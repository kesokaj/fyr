package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/vet"
)

func TestClampBrainStepOutputAndWideDocRange(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openPhase1TestStore(t, repo)
	home := t.TempDir()
	ctx := context.Background()

	d := Deps{
		Now:       func() time.Time { return time.Unix(1700000200, 0) },
		ProjectDB: func(r string) string { return filepath.Join(r, ".agents", "scratch", "search.db") },
		ResolveSessionLedgerDir: func(sessionDir, _ string) string {
			return sessionDir
		},
		OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		CheckAndRecordResolvedRead: func(s *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
			return readledger.CheckAndRecordResolvedRead(s, readledger.Hooks{
				Now: func() time.Time { return time.Unix(1700000200, 0) },
			}, root, convID, resolved, start, end, turn)
		},
	}

	callRead := func(convID string, args map[string]any) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{
			ConversationID: convID,
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "read_file", Args: args},
		}
		if err := handlePreToolReadCtx(ctx, d, home, repo, st, repo, in, &buf); err != nil {
			t.Fatalf("handlePreToolReadCtx(%+v): %v", args, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}

	// Build a >=16 KiB step output.txt with a runtime-constructed synthetic credential.
	synthPrefix := strings.Join([]string{"gh", "p_"}, "")
	synthVal := synthPrefix + strings.Repeat("Z9aB", 9)
	synthEnvKey := strings.Join([]string{"GITHUB", "TOKEN"}, "_")
	var stepBuf strings.Builder
	stepBuf.WriteString(synthEnvKey + "=" + synthVal + "\n")
	for i := 2; i <= 450; i++ {
		fmt.Fprintf(&stepBuf, "step output line %04d %s\n", i, strings.Repeat("x", 40))
	}

	// 1. Symlink-free brain step output.txt: unranged read clamps with redacted 12-line skeleton, retry passes.
	stepOut := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps", "42", "output.txt")
	if err := os.MkdirAll(filepath.Dir(stepOut), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stepOut, []byte(stepBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	dStep1 := callRead("conv-brain-1", map[string]any{"Path": stepOut})
	if dStep1.Decision != "deny" || !strings.HasPrefix(dStep1.Reason, "[CLAMPED]\n") {
		t.Fatalf("1st unranged brain step output = %+v, want deny [CLAMPED]", dStep1)
	}
	if strings.Contains(dStep1.Reason, synthVal) {
		t.Fatalf("brain step output skeleton leaked synthetic value:\n%s", dStep1.Reason)
	}
	if !strings.Contains(dStep1.Reason, "[redacted by fyr]") || !strings.Contains(dStep1.Reason, "L1  ") {
		t.Fatalf("brain step output skeleton missing redacted 12-line fallback:\n%s", dStep1.Reason)
	}
	// Immediate retry passes because ClampOnceSentinelLine was stamped.
	if dStep2 := callRead("conv-brain-1", map[string]any{"Path": stepOut}); dStep2.Decision != "allow" {
		t.Fatalf("immediate retry brain step output = %+v, want allow", dStep2)
	}
	// Small ranged read on fresh conv passes; wide explicit range (>400) clamps one-shot.
	if dStepRange := callRead("conv-brain-ranged", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 50}); dStepRange.Decision != "allow" {
		t.Fatalf("small ranged brain step output = %+v, want allow", dStepRange)
	}
	if dStepWide := callRead("conv-brain-wide", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 420}); dStepWide.Decision != "deny" || !strings.HasPrefix(dStepWide.Reason, "[CLAMPED]\n") {
		t.Fatalf("wide ranged brain step output = %+v, want deny [CLAMPED]", dStepWide)
	}
	if dStepWideRetry := callRead("conv-brain-wide", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 420}); dStepWideRetry.Decision != "allow" {
		t.Fatalf("wide ranged brain step output retry = %+v, want allow", dStepWideRetry)
	}

	// 2. Symlinked output.txt and symlinked step directory both fail open (allow, not clamped).
	stepsBase := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps")
	symStepDir := filepath.Join(stepsBase, "99")
	if err := os.MkdirAll(symStepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symOut := filepath.Join(symStepDir, "output.txt")
	if err := os.Symlink(stepOut, symOut); err != nil {
		t.Fatal(err)
	}
	if dSym := callRead("conv-brain-sym", map[string]any{"Path": symOut}); dSym.Decision != "allow" {
		t.Fatalf("symlinked brain step output = %+v, want allow fail-open", dSym)
	}
	symDirLink := filepath.Join(stepsBase, "100")
	if err := os.Symlink(filepath.Join(stepsBase, "42"), symDirLink); err != nil {
		t.Fatal(err)
	}
	if dSymDir := callRead("conv-brain-symdir", map[string]any{"Path": filepath.Join(symDirLink, "output.txt")}); dSymDir.Decision != "allow" {
		t.Fatalf("symlinked brain step dir = %+v, want allow fail-open", dSymDir)
	}

	// 3. Non-brain outside paths are refused by the brain guard (allowed without clamping or ledger writes).
	otherBrain := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps", "42", "other.txt")
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	for _, p := range []string{otherBrain, outsideFile} {
		if err := os.WriteFile(p, []byte(stepBuf.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		if dec := callRead("conv-outside", map[string]any{"Path": p}); dec.Decision != "allow" {
			t.Fatalf("non-brain outside path %q = %+v, want allow without clamp", p, dec)
		}
	}
	var outLedger int
	if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = 'conv-outside'`).Scan(&outLedger); err != nil || outLedger != 0 {
		t.Fatalf("non-brain outside paths wrote %d read_ledger rows, want 0", outLedger)
	}

	// 4. Wide explicit range (EndLine - StartLine + 1 > 400) on >=16 KiB .md/.txt/.log clamps one-shot.
	for _, ext := range []string{".md", ".txt", ".log"} {
		name := "wide_doc" + ext
		var doc strings.Builder
		for i := 1; i <= 500; i++ {
			fmt.Fprintf(&doc, "line %04d %s\n", i, strings.Repeat("a", 40))
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(doc.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		convWide := "conv-wide-" + ext
		d1 := callRead(convWide, map[string]any{"Path": name, "StartLine": 1, "EndLine": 401})
		if d1.Decision != "deny" || !strings.HasPrefix(d1.Reason, "[CLAMPED]\n") {
			t.Fatalf("%s span=401 1st call = %+v, want deny [CLAMPED]", name, d1)
		}
		if d2 := callRead(convWide, map[string]any{"Path": name, "StartLine": 1, "EndLine": 401}); d2.Decision != "allow" {
			t.Fatalf("%s span=401 retry = %+v, want allow", name, d2)
		}
		if d400 := callRead("conv-exact400-"+ext, map[string]any{"Path": name, "StartLine": 1, "EndLine": 400}); d400.Decision != "allow" {
			t.Fatalf("%s span=400 = %+v, want allow", name, d400)
		}
		if dOff := callRead("conv-byteoff-"+ext, map[string]any{"Path": name, "StartLine": 1, "EndLine": 500, "ByteOffset": 2048}); dOff.Decision != "allow" {
			t.Fatalf("%s ByteOffset continuation = %+v, want allow", name, dOff)
		}
		if dOpen := callRead("conv-open-"+ext, map[string]any{"Path": name, "StartLine": 1}); dOpen.Decision != "allow" {
			t.Fatalf("%s open-ended StartLine=1 = %+v, want allow", name, dOpen)
		}
	}

	// 5. Negative controls: <16 KiB .md and >=16 KiB .go with wide explicit span 1..500 MUST NOT clamp.
	var smallDoc strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&smallDoc, "l%d\n", i)
	}
	if len(smallDoc.String()) >= clampSkeletonMinBytes {
		t.Fatalf("smallDoc unexpectedly >= 16 KiB: %d", len(smallDoc.String()))
	}
	if err := os.WriteFile(filepath.Join(repo, "small_many_lines.md"), []byte(smallDoc.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if dSmall := callRead("conv-small-md", map[string]any{"Path": "small_many_lines.md", "StartLine": 1, "EndLine": 500}); dSmall.Decision != "allow" {
		t.Fatalf("<16 KiB .md span=500 = %+v, want allow", dSmall)
	}
	var bigGo strings.Builder
	bigGo.WriteString("package main\n\n")
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&bigGo, "func BigFn%03d() string { return %q }\n", i, strings.Repeat("g", 32))
	}
	if err := os.WriteFile(filepath.Join(repo, "big_code.go"), []byte(bigGo.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if dGo := callRead("conv-big-go", map[string]any{"Path": "big_code.go", "StartLine": 1, "EndLine": 500}); dGo.Decision != "allow" {
		t.Fatalf(">=16 KiB .go span=500 = %+v, want allow", dGo)
	}
}

func TestClassifyModelNudgeReleaseEffortOneShot(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, _ := openPhase1TestStore(t, repo)
	sc := &Scope{St: st, Projects: []string{repo}}
	home := t.TempDir()

	// Must-fire on xhigh and max with IntentRelease (one-shot per generation).
	for _, eff := range []string{"xhigh", "max"} {
		sent, tip := classifyModelNudge(home, "claude-opus-4-6-"+eff, "anthropic", "pro", eff, vet.Result{Intent: vet.IntentRelease})
		if sent == "" || !strings.HasPrefix(tip, "model tip:") {
			t.Errorf("classifyModelNudge(%s, RELEASE) = (%q, %q), want non-empty sentinel and model tip", eff, sent, tip)
		}
	}

	// Negative controls: lower effort or non-release intent or orchestrator must not fire.
	for _, tc := range []struct {
		name   string
		model  string
		fam    string
		tier   string
		eff    string
		intent vet.IntentMode
	}{
		{"high release", "claude-opus-4-6-high", "anthropic", "pro", "high", vet.IntentRelease},
		{"medium release", "gemini-pro-medium", "google", "pro", "medium", vet.IntentRelease},
		{"xhigh task", "gpt-5.4-xhigh", "openai", "pro", "xhigh", vet.IntentTask},
		{"max feature", "claude-opus-4-6-max", "anthropic", "pro", "max", vet.IntentFeature},
	} {
		if sent, tip := classifyModelNudge(home, tc.model, tc.fam, tc.tier, tc.eff, vet.Result{Intent: tc.intent}); sent != "" || tip != "" {
			t.Errorf("%s: classifyModelNudge = (%q, %q), want empty", tc.name, sent, tip)
		}
	}

	// One-shot behavior through suggestSessionModelNudgeForHome (gen 0 fires once, suppresses 2nd, re-arms gen 1).
	relRes := vet.Result{Intent: vet.IntentRelease}
	tip1 := suggestSessionModelNudgeForHome(home, sc, "conv-rel-nudge", 0, 1, "gpt-5.4-xhigh", relRes)
	if !strings.HasPrefix(tip1, "model tip:") {
		t.Fatalf("1st xhigh release nudge = %q, want model tip", tip1)
	}
	if tip2 := suggestSessionModelNudgeForHome(home, sc, "conv-rel-nudge", 0, 2, "gpt-5.4-xhigh", relRes); tip2 != "" {
		t.Fatalf("2nd xhigh release nudge in same gen = %q, want empty", tip2)
	}
	if tipGen1 := suggestSessionModelNudgeForHome(home, sc, "conv-rel-nudge", 1, 3, "gpt-5.4-xhigh", relRes); !strings.HasPrefix(tipGen1, "model tip:") {
		t.Fatalf("gen=1 xhigh release nudge = %q, want re-armed model tip", tipGen1)
	}
	if tipOrch := suggestSessionModelNudgeForHome(home, sc, "conv-rel-orch", 0, 1, "gemini-pro-orchestrator", relRes); tipOrch != "" {
		t.Fatalf("orchestrator release nudge = %q, want empty", tipOrch)
	}
}
