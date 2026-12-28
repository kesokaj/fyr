package search

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/hooks"
)

func TestStripSandboxPreamble(t *testing.T) {
	t.Parallel()
	preamble := "The project root is the current directory, /tmp/sb/app; ignore any other checkout. This is a print-mode run (`agy -p`): the turn's end is the run's end. "
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "strips standard sandbox preamble",
			in:   preamble + "Add a Redis cache cluster to the greeting service",
			want: "Add a Redis cache cluster to the greeting service",
		},
		{
			name: "preserves bang bypass after preamble",
			in:   preamble + "!Fix RenderGreeting in internal/greet/greet.go",
			want: "!Fix RenderGreeting in internal/greet/greet.go",
		},
		{
			name: "preserves slash command after preamble",
			in:   preamble + "/review --code",
			want: "/review --code",
		},
		{
			name: "leaves ordinary prompt untouched",
			in:   "How does RenderGreeting work in internal/greet/greet.go?",
			want: "How does RenderGreeting work in internal/greet/greet.go?",
		},
	}
	for _, tc := range cases {
		if got := StripSandboxPreamble(tc.in); got != tc.want {
			t.Errorf("%s: StripSandboxPreamble(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}

	// Verify that an underspecified FEATURE prompt wrapped in the sandbox preamble
	// strips the sandbox path so anchors aren't falsely satisfied by /tmp/sb/app and (`agy -p`).
	res := VetPrompt(preamble+"Build a new distributed caching layer", "", SliceResult{SymbolHits: 0}, TurnBrainContext{})
	if res.Intent != IntentFeature || res.Gate != GateEnrichAndProceed || len(res.TargetFiles) != 0 || len(res.PresentAnchors) != 1 || res.PresentAnchors[0] != "goal" {
		t.Errorf("VetPrompt with sandbox preamble: got intent=%s gate=%s targets=%v present=%v, want FEATURE / ENRICH_AND_PROCEED / no targets / [goal]", res.Intent, res.Gate, res.TargetFiles, res.PresentAnchors)
	}
}

func TestCheckTurnOrMidTurn(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(transcript, bytes.Repeat([]byte("x"), 4000), 0o644); err != nil {
		t.Fatal(err)
	}

	prompt := "Investigate ReconcileProjectIndex in service.go"
	callHook := func(invNum int, extra map[string]any, userPrompt string) PreInvocationOutput {
		payload := map[string]any{
			"conversationId": "conv-midturn",
			"workspacePaths": []string{dir},
			"transcriptPath": transcript,
			"invocationNum":  invNum,
			"lastUserInput":  userPrompt,
		}
		for k, v := range extra {
			payload[k] = v
		}
		inJSON, _ := json.Marshal(payload)
		var out bytes.Buffer
		if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inJSON), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-invocation(%d): %v", invNum, err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal(%d): %v", invNum, err)
		}
		return resp
	}

	// 1. Invocation 0 of Turn 1 (0-indexed in agy) injects capsule + turn contract with nil Metadata (BUG-523).
	r1 := callHook(0, nil, prompt)
	if len(r1.InjectSteps) != 1 || r1.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("turn 1 inv 0: expected 1 injectStep, got %+v", r1)
	}
	if !strings.Contains(r1.InjectSteps[0].SystemMessage.SystemMessage, "[FYR_TURN_CONTRACT]") {
		t.Errorf("turn 1 inv 0 missing [FYR_TURN_CONTRACT]")
	}
	if r1.InjectSteps[0].SystemMessage.Metadata != nil {
		t.Errorf("turn 1 inv 0 Metadata must stay nil (BUG-523), got %+v", r1.InjectSteps[0].SystemMessage.Metadata)
	}

	// 2. Invocation 1 with stepIdx > initialNumSteps (mid-turn tool loop, same prompt, no compaction) skips re-injection and keeps turn_count=1.
	r2 := callHook(1, map[string]any{"initialNumSteps": 0, "stepIdx": 2}, prompt)
	if len(r2.InjectSteps) != 0 {
		t.Errorf("turn 1 inv 1 (mid-turn): expected 0 injectSteps, got %+v", r2.InjectSteps)
	}
	curTurnCount := func() int {
		st, _, err := openLedgerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		_, tc := st.currentGeneration("conv-midturn")
		st.close()
		return tc
	}
	if tc := curTurnCount(); tc != 1 {
		t.Errorf("after mid-turn inv 1, turn_count = %d, want 1", tc)
	}

	// 3. ADR-543: Same prompt with new-turn step counters but zero new USER_INPUT lines in transcript skips as a wakeup and keeps turn_count=1.
	rWake := callHook(1, map[string]any{"initialNumSteps": 4, "stepIdx": 4, "executionNum": 0, "continuationActive": false}, prompt)
	if len(rWake.InjectSteps) != 0 {
		t.Fatalf("wakeup with zero new USER_INPUT: expected 0 injectSteps, got %+v", rWake)
	}
	if tc := curTurnCount(); tc != 1 {
		t.Errorf("after wakeup with zero new USER_INPUT, turn_count = %d, want 1", tc)
	}

	// 4. SD67 / F-002 + ADR-543: Appending a real USER_INPUT JSONL event starts Turn 2 (same prompt) and increments turn_count to 2.
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(f, "\n{\"type\":\"USER_INPUT\",\"text\":%q}\n", prompt); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	r3 := callHook(1, map[string]any{"initialNumSteps": 4, "stepIdx": 4, "executionNum": 0, "continuationActive": false}, prompt)
	if len(r3.InjectSteps) != 1 || r3.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("turn 2 inv 1 (same prompt, new turn): expected 1 injectStep, got %+v", r3)
	}
	if tc := curTurnCount(); tc != 2 {
		t.Errorf("after turn 2 inv 2, turn_count = %d, want 2", tc)
	}
}

func TestSD59PureGoIgnoreCommonDirAndIndexChecks(t *testing.T) {
	// 1. ignoreFileScratchState handles leading /, /**, and unrelated ! negations.
	giDir := t.TempDir()
	giPath := filepath.Join(giDir, ".gitignore")
	if err := os.WriteFile(giPath, []byte("/.agents/scratch/**\n!*.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ignoreFileScratchState(giPath, patternCoversRootScratch) != 1 {
		t.Fatalf("expected /.agents/scratch/** + !*.md to cover scratch")
	}
	if err := os.WriteFile(giPath, []byte("/.agents/**\n!.agents/scratch/search.db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ignoreFileScratchState(giPath, patternCoversRootScratch) == 1 {
		t.Fatalf("expected explicit !.agents/scratch/search.db negation to fail cover check")
	}

	// 2. resolveGitCommonDirFast rejects forged .git -> victim commonDir back-links.
	victim := setupHookRepo(t)
	attacker := t.TempDir()
	dotGit := filepath.Join(attacker, ".git")
	if err := os.WriteFile(dotGit, []byte("gitdir: "+filepath.Join(victim, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cd, ok := resolveGitCommonDirFast(dotGit, attacker); ok {
		t.Fatalf("forged direct .git link unexpectedly accepted: %q", cd)
	}
	fakeGD := filepath.Join(t.TempDir(), "fake-wt")
	if err := os.MkdirAll(fakeGD, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(fakeGD, "gitdir"), []byte(dotGit+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(fakeGD, "commondir"), []byte(filepath.Join(victim, ".git")+"\n"), 0o644)
	_ = os.WriteFile(dotGit, []byte("gitdir: "+fakeGD+"\n"), 0o644)
	if cd, ok := resolveGitCommonDirFast(dotGit, attacker); ok {
		t.Fatalf("forged fake-wt -> victim commondir unexpectedly accepted: %q", cd)
	}

	// 3. guardProject catches tracked companion via readGitIndex and runs zero git subprocesses (PATH="").
	repo := setupHookRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("/.agents/scratch/**\n!.env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	wal := filepath.Join(repo, ".agents", "scratch", "search.db-wal")
	if err := os.WriteFile(wal, []byte("wal"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "add", "-f", ".agents/scratch/search.db-wal").CombinedOutput(); err != nil {
		t.Fatalf("git add -f wal: %v\n%s", err, out)
	}
	fresh := setupHookRepo(t)
	t.Setenv("PATH", "")
	if err := guardProject(repo); err == nil || !strings.Contains(err.Error(), "is tracked") {
		t.Fatalf("guardProject with tracked -wal = %v, want tracked error", err)
	}
	if err := ensureHookScratchIgnored(fresh, nil); err != nil {
		t.Fatalf("ensureHookScratchIgnored with PATH=\"\" failed: %v", err)
	}
	if err := guardProject(fresh); err != nil {
		t.Fatalf("guardProject after ensureHookScratchIgnored failed: %v", err)
	}
}

func TestAutonomousWaiverAndRunSlash(t *testing.T) {
	t.Parallel()
	// 1. "Run /init-project ..." is classified as FEATURE and gets PASS_THROUGH when no ADR conflict exists.
	slashRes := VetPrompt("Run /init-project in this repository. Do not ask me anything.", "", SliceResult{}, TurnBrainContext{})
	if slashRes.Intent != IntentFeature || slashRes.Gate != GatePassThrough {
		t.Errorf("Run /init-project: got intent=%s gate=%s, want FEATURE / PASS_THROUGH", slashRes.Intent, slashRes.Gate)
	}

	// 2. Underspecified FEATURE with explicit autonomous waiver ("Do not ask me anything") gets ENRICH_AND_PROCEED.
	waiverRes := VetPrompt("Build a new greeting cache. Do not ask me anything.", "", SliceResult{}, TurnBrainContext{})
	if waiverRes.Intent != IntentFeature || waiverRes.Gate != GateEnrichAndProceed {
		t.Errorf("FEATURE with autonomous waiver: got intent=%s gate=%s, want FEATURE / ENRICH_AND_PROCEED", waiverRes.Intent, waiverRes.Gate)
	}

	// 3. Even with an autonomous waiver, an ADR conflict still populates Conflicts[] while proceeding under ENRICH_AND_PROCEED (ADR-546).
	conflictCtx := TurnBrainContext{
		ADRs: []MatchedRecord{
			{ID: "ADR-001", Kind: "adr", Status: "accepted", Title: "Stdlib only", Body: "Rejected: redis cache, external caching daemons."},
		},
	}
	confRes := VetPrompt("Add a redis cache to the server. Do not ask me anything.", "", SliceResult{}, conflictCtx)
	if confRes.Gate != GateEnrichAndProceed || len(confRes.Conflicts) == 0 {
		t.Errorf("ADR conflict with waiver: got gate=%s conflicts=%v, want ENRICH_AND_PROCEED with Conflicts[]", confRes.Gate, confRes.Conflicts)
	}
}

func TestHooksDisabledMarker(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	home := t.TempDir()
	marker := filepath.Join(dir, ".agents", "scratch", "no-hooks")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	inJSON, _ := json.Marshal(map[string]any{
		"conversationId": "conv-nohooks",
		"workspacePaths": []string{dir},
		"invocationNum":  1,
		"lastUserInput":  "Investigate ReconcileProjectIndex in service.go",
	})
	var out bytes.Buffer
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(inJSON), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("pre-invocation with no-hooks: %v", err)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.InjectSteps) != 0 {
		t.Errorf("expected 0 injectSteps when .agents/scratch/no-hooks is present, got %+v", resp.InjectSteps)
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents", "scratch", "search.db")); err == nil {
		t.Errorf("expected search.db not to be created when .agents/scratch/no-hooks is present")
	}
}

func TestHookInputNormalizationAndProjectDirResolution(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"artifact_directory_path": "/home/dev/.gemini/antigravity-cli/brain/conv-from-artifact",
		"tool_call": {
			"tool_name": "CORTEX_STEP_TYPE_VIEW_FILE",
			"arguments": "{\"filePath\":\"pkg/a.go\",\"startLine\":5,\"lineCount\":10}"
		}
	}`)
	in, err := parseAndNormalizeHookInput(Options{}, raw)
	if err != nil {
		t.Fatalf("parseAndNormalizeHookInput: %v", err)
	}
	if in.ConversationID != "conv-from-artifact" {
		t.Fatalf("ConversationID = %q, want conv-from-artifact", in.ConversationID)
	}
	if got := normalizeHookToolName(in.ToolCall.Name); got != "read_file" {
		t.Fatalf("normalizeHookToolName(%q) = %q, want read_file", in.ToolCall.Name, got)
	}
	if p := extractToolTargetPath(in.ToolCall.Args); p != "pkg/a.go" {
		t.Fatalf("extractToolTargetPath = %q, want pkg/a.go", p)
	}
	if s, e := extractLineRangeArgs(in.ToolCall.Args); s != 5 || e != 14 {
		t.Fatalf("extractLineRangeArgs = (%d, %d), want (5, 14)", s, e)
	}

	// When cwd/o.Dir is one checkout (e.g. ~/.gemini dotfiles) and absolutePath targets another checkout,
	// resolveToolProjectDir routes to target's checkout and still honors .agents/scratch/no-hooks there.
	otherRepo := setupHookRepo(t)
	targetRepo := setupHookRepo(t)
	targetFile := filepath.Join(targetRepo, "service.go")
	if got := resolveToolProjectDir(otherRepo, HookInput{}, targetFile); CanonicalizePath("", got) != CanonicalizePath("", targetRepo) {
		t.Fatalf("resolveToolProjectDir = %q, want %q", got, targetRepo)
	}
	if err := os.MkdirAll(filepath.Join(targetRepo, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetRepo, ".agents", "scratch", "no-hooks"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req, _ := json.Marshal(map[string]any{
		"conversationId": "conv-disabled-target",
		"toolCall":       map[string]any{"name": "view_file", "args": map[string]any{"absolutePath": targetFile}},
	})
	var out bytes.Buffer
	if err := Search(Options{Dir: otherRepo, Home: t.TempDir(), Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("pre-tool-use with target no-hooks: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetRepo, ".agents", "scratch", "search.db")); err == nil {
		t.Fatalf("expected targetRepo search.db not to be created when no-hooks marker is present")
	}
}

func TestValidateCommonDirForRootLinkedWorktreeNoGit(t *testing.T) {
	mainRepo := setupHookRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if out, err := exec.Command("git", "-C", mainRepo, "worktree", "add", "-b", "wt-branch", wt).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	for _, gi := range []string{
		filepath.Join(wt, ".gitignore"),
		filepath.Join(wt, ".agents", ".gitignore"),
		filepath.Join(wt, ".agents", "scratch", ".gitignore"),
	} {
		_ = os.Remove(gi)
	}
	commonDir := filepath.Join(mainRepo, ".git")

	t.Setenv("PATH", "")
	if !validateCommonDirForRoot(wt, commonDir) {
		t.Fatalf("validateCommonDirForRoot(%q, %q) = false, want true", wt, commonDir)
	}
	if err := ensureHookScratchIgnored(wt, nil); err != nil {
		t.Fatalf("ensureHookScratchIgnored(%q) with PATH=\"\" failed: %v", wt, err)
	}
	excludeBytes, err := os.ReadFile(filepath.Join(commonDir, "info", "exclude"))
	if err != nil || !strings.Contains(string(excludeBytes), ".agents/scratch/*") {
		t.Fatalf("expected commonDir info/exclude to contain .agents/scratch/*, err=%v content=%q", err, string(excludeBytes))
	}
	if err := guardProject(wt); err != nil {
		t.Fatalf("guardProject(%q) failed: %v", wt, err)
	}
}

func TestValidateCommonDirForRootRejectsUnregisteredCommonDir(t *testing.T) {
	victim := setupHookRepo(t)
	victimCommon := filepath.Join(victim, ".git")
	attacker := t.TempDir()
	fakeGD := filepath.Join(t.TempDir(), "outside", "wt1")
	if err := os.MkdirAll(fakeGD, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeGD, "gitdir"), []byte(filepath.Join(attacker, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeGD, "commondir"), []byte(victimCommon+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attacker, ".git"), []byte("gitdir: "+fakeGD+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", "")
	if validateCommonDirForRoot(attacker, victimCommon) {
		t.Fatalf("validateCommonDirForRoot unexpectedly accepted unregistered commondir outside worktrees/")
	}
	if err := writePatternsToValidatedExclude(attacker, victimCommon, []string{".agents/scratch/*"}); err == nil {
		t.Fatalf("writePatternsToValidatedExclude unexpectedly succeeded for unregistered commondir")
	}
	if err := ensureHookScratchIgnored(attacker, nil); err == nil {
		t.Fatalf("ensureHookScratchIgnored unexpectedly succeeded for unregistered commondir")
	}
	if data, err := os.ReadFile(filepath.Join(victimCommon, "info", "exclude")); err == nil && strings.Contains(string(data), ".agents/scratch/*") {
		t.Fatalf("victim info/exclude was modified despite refusal: %q", string(data))
	}

	// Missing HEAD inside an otherwise matching commonDir must also be refused.
	noHeadCommon := filepath.Join(t.TempDir(), "common")
	wtGD := filepath.Join(noHeadCommon, "worktrees", "wt1")
	wtRoot := t.TempDir()
	if err := os.MkdirAll(wtGD, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGD, "gitdir"), []byte(filepath.Join(wtRoot, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGD+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if validateCommonDirForRoot(wtRoot, noHeadCommon) {
		t.Fatalf("validateCommonDirForRoot accepted commonDir without regular HEAD")
	}
}

func TestResolveGitWorktreeDir(t *testing.T) {
	t.Parallel()
	t.Run("regular dotgit dir", func(t *testing.T) {
		root := t.TempDir()
		dotGit := filepath.Join(root, ".git")
		if err := os.MkdirAll(dotGit, 0o755); err != nil {
			t.Fatal(err)
		}
		if got := resolveGitWorktreeDir(root); got != dotGit {
			t.Errorf("resolveGitWorktreeDir = %q, want %q", got, dotGit)
		}
	})
	t.Run("missing or symlinked dotgit", func(t *testing.T) {
		root := t.TempDir()
		if got := resolveGitWorktreeDir(root); got != "" {
			t.Errorf("missing .git = %q, want empty", got)
		}
		target := filepath.Join(t.TempDir(), "realgit")
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, ".git")); err != nil {
			t.Fatal(err)
		}
		if got := resolveGitWorktreeDir(root); got != "" {
			t.Errorf("symlink .git = %q, want empty", got)
		}
	})
	t.Run("dotgit file variants", func(t *testing.T) {
		wtTarget := filepath.Join(t.TempDir(), "wt-meta")
		if err := os.MkdirAll(wtTarget, 0o755); err != nil {
			t.Fatal(err)
		}
		rootAbs := t.TempDir()
		if err := os.WriteFile(filepath.Join(rootAbs, ".git"), []byte("gitdir: "+wtTarget+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := resolveGitWorktreeDir(rootAbs); got != wtTarget {
			t.Errorf("absolute gitdir = %q, want %q", got, wtTarget)
		}
		rootRel := t.TempDir()
		relTarget := filepath.Join(rootRel, ".git-wt", "wt1")
		if err := os.MkdirAll(relTarget, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rootRel, ".git"), []byte("gitdir: .git-wt/wt1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := resolveGitWorktreeDir(rootRel); got != relTarget {
			t.Errorf("relative gitdir = %q, want %q", got, relTarget)
		}
		symTarget := filepath.Join(t.TempDir(), "sym-wt")
		if err := os.Symlink(wtTarget, symTarget); err != nil {
			t.Fatal(err)
		}
		badCases := []struct {
			name, body string
		}{
			{"no prefix", wtTarget},
			{"empty gitdir", "gitdir:   "},
			{"multiline", "gitdir: " + wtTarget + "\nextra"},
			{"missing dir", "gitdir: " + filepath.Join(t.TempDir(), "absent")},
			{"symlink target", "gitdir: " + symTarget},
		}
		for _, tc := range badCases {
			badRoot := t.TempDir()
			if err := os.WriteFile(filepath.Join(badRoot, ".git"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := resolveGitWorktreeDir(badRoot); got != "" {
				t.Errorf("%s: got %q, want empty", tc.name, got)
			}
		}
	})
}

func testCheckTurnOrMidTurnInput(dir string, in HookInput, rawPrompt string) (SessionState, bool, error) {
	st, _, err := openLedgerStore(dir)
	if err != nil {
		return SessionState{}, false, err
	}
	defer st.close()
	return checkTurnOrMidTurnWithStore(context.Background(), st, in, rawPrompt)
}

func TestAdvanceOrSkipTurnConsecutiveIdenticalPromptVsF002MidTurn(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	prompt := "continue"
	// Turn 1: inv 1, initialNumSteps=4, stepIdx=4 (fresh user turn).
	st1, skip1, err := testCheckTurnOrMidTurnInput(dir, HookInput{
		ConversationID: "conv-ident", InvocationNum: 1, InitialNumSteps: 4, StepIdx: 4,
	}, prompt)
	if err != nil || skip1 || st1.TurnCount != 1 {
		t.Fatalf("turn 1: state=%+v skip=%v err=%v", st1, skip1, err)
	}
	// Turn 2: consecutive IDENTICAL prompt, inv 2 > lastInvNum(1), but explicit new-turn cue
	// (ContinuationActive=false, ExecutionNum=0, InitialNumSteps=8, StepIdx=8) MUST NOT skip.
	st2, skip2, err := testCheckTurnOrMidTurnInput(dir, HookInput{
		ConversationID: "conv-ident", InvocationNum: 2, InitialNumSteps: 8, StepIdx: 8,
	}, prompt)
	if err != nil || skip2 || st2.TurnCount != 2 {
		t.Fatalf("consecutive identical prompt new turn: state=%+v skip=%v err=%v, want skip=false turn=2", st2, skip2, err)
	}
	// F-002 mid-turn continuation: inv 3 > lastInvNum(2) with InitialNumSteps=0 MUST still skip.
	st3, skip3, err := testCheckTurnOrMidTurnInput(dir, HookInput{
		ConversationID: "conv-ident", InvocationNum: 3, InitialNumSteps: 0, StepIdx: 0,
	}, prompt)
	if err != nil || !skip3 || st3.TurnCount != 2 {
		t.Fatalf("F-002 mid-turn inv=3 (InitialNumSteps=0): state=%+v skip=%v err=%v, want skip=true turn=2", st3, skip3, err)
	}
}

func TestScanTranscriptCheckpointTailJumpPartialLineAndStrictJSON(t *testing.T) {
	t.Parallel()
	// 1. Tail-scan jump landing mid-line right before a fake CHECKPOINT JSON object must NOT trigger.
	tr1 := filepath.Join(t.TempDir(), "tail.jsonl")
	fakeTail := `{"type":"CHECKPOINT"}` + "\n" + `{"type":"assistant","text":"ok"}` + "\n"
	// Craft file so curBytes - maxCheckpointScanBytes lands inside an assistant line right before fakeTail.
	padLen := maxCheckpointScanBytes - len(fakeTail)
	var b bytes.Buffer
	b.WriteString(`{"type":"assistant","text":"`)
	b.Write(bytes.Repeat([]byte("a"), 1024))
	b.WriteString(fakeTail[:len(fakeTail)-1]) // still inside same line -> will end with \n after pad
	// Place a fake {"type":"CHECKPOINT"} right at scanStart (mid-line, preceded by non-newline 'x').
	b.Reset()
	b.WriteString(`{"type":"assistant","text":"`)
	b.Write(bytes.Repeat([]byte("x"), 2048))
	// scanStart will be len(content) - maxCheckpointScanBytes; put fake CHECKPOINT starting at scanStart.
	b.WriteString(`{"type":"CHECKPOINT"}` + "\n")
	b.Write(bytes.Repeat([]byte(`{"type":"assistant","text":"pad"}`+"\n"), (padLen/34)+1))
	// Exact construction: prefix (2048 bytes, no newline) + {"type":"CHECKPOINT"}\n + remaining bytes = maxCheckpointScanBytes - len(`{"type":"CHECKPOINT"}\n`).
	b.Reset()
	prefix := `{"type":"assistant","text":"` + strings.Repeat("x", 2048)
	fakeLine := `{"type":"CHECKPOINT"}` + "\n"
	tailLine := `{"type":"assistant","text":"z"}` + "\n"
	rem := maxCheckpointScanBytes - len(fakeLine)
	reps := rem / len(tailLine)
	extra := rem - reps*len(tailLine)
	b.WriteString(prefix)
	b.WriteString(strings.Repeat("y", extra))
	b.WriteString(fakeLine)
	for i := 0; i < reps; i++ {
		b.WriteString(tailLine)
	}
	if err := os.WriteFile(tr1, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, cps, ok := scanTranscriptCheckpoint(tr1, 0)
	if !ok || cps != 0 {
		t.Fatalf("tail-jump partial line fake CHECKPOINT: cps=%d ok=%v, want 0, true", cps, ok)
	}

	// 2. Malformed/unparseable JSON line containing "type":"CHECKPOINT" must NOT trigger.
	tr2 := filepath.Join(t.TempDir(), "badjson.jsonl")
	if err := os.WriteFile(tr2, []byte(`{"type":"CHECKPOINT", "broken": `+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, cps2, ok2 := scanTranscriptCheckpoint(tr2, 0)
	if !ok2 || cps2 != 0 {
		t.Fatalf("malformed JSON CHECKPOINT: cps=%d ok=%v, want 0, true", cps2, ok2)
	}

	// 3. Valid complete CHECKPOINT line after tail jump MUST still trigger.
	tr3 := filepath.Join(t.TempDir(), "realcp.jsonl")
	var b3 bytes.Buffer
	b3.Write(bytes.Repeat([]byte(`{"type":"assistant","text":"`+strings.Repeat("p", 100)+`"}`+"\n"), 6000))
	b3.WriteString(`{"type":"CHECKPOINT","summary":"ok"}` + "\n")
	if err := os.WriteFile(tr3, b3.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, cps3, ok3 := scanTranscriptCheckpoint(tr3, 0)
	if !ok3 || cps3 != 1 {
		t.Fatalf("valid CHECKPOINT after tail jump: cps=%d ok=%v, want 1, true", cps3, ok3)
	}
}

func TestDetectDirtyPathsFastNonRegularAndAlreadyDeletedOrOversized(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	writeFile(t, dir, "gone.go", "package sample\nfunc Gone() {}\n")
	writeFile(t, dir, "symmed.go", "package sample\nfunc Symmed() {}\n")
	writeFile(t, dir, "huge.bin", strings.Repeat("A", maxFileBytes+128))
	// Backdate huge.bin before commitAll so its index entry is deterministically
	// non-racy (st.sec < indexTime.Unix()) and exercises refreshTracked's stat-clean fast path.
	past := time.Now().Add(-5 * time.Second)
	if err := os.Chtimes(filepath.Join(dir, "huge.bin"), past, past); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "add gone symmed huge")
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}

	// 1. Oversized tracked file (never in files), even when mtime is touched (non-statClean), must produce 0 dirty deltas.
	if err := os.WriteFile(filepath.Join(dir, "huge.bin"), bytes.Repeat([]byte("B"), maxFileBytes+256), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(projectDB(dir), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	dirty0, _, ok0 := detectDirtyPathsFast(context.Background(), dir, st)
	if !ok0 || len(dirty0) != 0 {
		t.Fatalf("oversized tracked file produced dirty=%+v ok=%v, want empty, true", dirty0, ok0)
	}

	// 2. Replace tracked regular file with symlink and delete another tracked file.
	if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "symmed.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "service.go"), filepath.Join(dir, "symmed.go")); err != nil {
		t.Fatal(err)
	}
	dirty1, _, ok1 := detectDirtyPathsFast(context.Background(), dir, st)
	if !ok1 {
		t.Fatalf("detectDirtyPathsFast after rm+symlink returned ok=false")
	}
	gotDel := map[string]bool{}
	for _, e := range dirty1 {
		if e.state == "deleted" {
			gotDel[e.path] = true
		}
	}
	if !gotDel["gone.go"] || !gotDel["symmed.go"] {
		t.Fatalf("1st fast scan dirty=%+v, want deleted entries for both gone.go and symmed.go", dirty1)
	}
	if err := st.applyDirtyPaths(context.Background(), dir, dirty1, 10); err != nil {
		t.Fatalf("applyDirtyPaths: %v", err)
	}

	// 3. 2nd fast scan after deletions were reconciled must produce 0 dirty deltas.
	dirty2, _, ok2 := detectDirtyPathsFast(context.Background(), dir, st)
	if !ok2 || len(dirty2) != 0 {
		t.Fatalf("2nd fast scan after reconciling deleted/symlinked/oversized paths = %+v (ok=%v), want empty", dirty2, ok2)
	}
}

func TestRelayPostToolUseNotBypassedByGlobalNoHooks(t *testing.T) {
	dir, home := setupHookRepo(t), t.TempDir()
	stateDir := filepath.Join(home, harness.StateDir)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FYR_RELAY", "1")
	if hookBypassedForEvent(home, dir, "post-tool-use") {
		t.Fatal("hookBypassedForEvent returned true for post-tool-use during FYR_RELAY=1")
	}
	// RunHook end-to-end for pre-tool-use + post-tool-use must record tool error into watchdog_ring despite global no-hooks.
	prePayload, _ := json.Marshal(map[string]any{
		"conversationId": "conv-relay-post",
		"workspacePaths": []string{dir},
		"toolCall":       map[string]any{"id": "call-1", "name": "run_command", "args": map[string]any{"CommandLine": "false"}},
	})
	var preOut bytes.Buffer
	if err := RunHook(Options{Home: home, Dir: dir, Hook: "pre-tool-use", hookDeadline: testHookDeadline}, bytes.NewReader(prePayload), &preOut); err != nil {
		t.Fatalf("RunHook pre-tool-use: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{
		"conversationId": "conv-relay-post",
		"workspacePaths": []string{dir},
		"toolCall":       map[string]any{"id": "call-1", "name": "run_command", "args": map[string]any{"CommandLine": "false"}},
		"error":          "exit status 1",
	})
	var out bytes.Buffer
	if err := RunHook(Options{Home: home, Dir: dir, Hook: "post-tool-use", hookDeadline: testHookDeadline}, bytes.NewReader(payload), &out); err != nil {
		t.Fatalf("RunHook post-tool-use: %v", err)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM watchdog_ring WHERE conversation_id = 'conv-relay-post' AND is_error = 1`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("watchdog_ring error count = %d (err=%v), want 1 under FYR_RELAY=1 + global no-hooks", n, err)
	}
}

func TestGitCtxAndBrainTurnContextCtxCancellation(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gitCtx(cctx, dir, "status"); err == nil {
		t.Fatal("gitCtx with canceled context returned nil error")
	}
	// Verify startParallelTurnWork invokes BrainTurnContextCtx with a bounded ctx when provided.
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{
		"conversationId": "conv-ctx-brain",
		"workspacePaths": []string{dir},
		"invocationNum":  1,
		"lastUserInput":  "Inspect ReconcileProjectIndex in service.go",
	})
	sawCtxWithDeadline := false
	fallbackCalled := false
	var out bytes.Buffer
	if err := Search(Options{
		Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(payload), hookDeadline: testHookDeadline,
		BrainTurnContext: func(string, string, string, []string) TurnBrainContext {
			fallbackCalled = true
			return TurnBrainContext{}
		},
		BrainTurnContextCtx: func(ctx context.Context, d, h, prompt string, files []string) TurnBrainContext {
			if ctx != nil {
				if _, ok := ctx.Deadline(); ok {
					sawCtxWithDeadline = true
				}
			}
			return TurnBrainContext{}
		},
	}, &out); err != nil {
		t.Fatalf("Search pre-invocation: %v", err)
	}
	if !sawCtxWithDeadline {
		t.Fatal("expected BrainTurnContextCtx to be invoked with a deadline-bounded context")
	}
	if fallbackCalled {
		t.Fatal("BrainTurnContext fallback should not run when BrainTurnContextCtx is set")
	}
}

func TestRelayBashPreservesGitTerminalPromptOverwriteWithNoHooks(t *testing.T) {
	runBash := func(home, dir string) HookDecisionOutput {
		payload, _ := json.Marshal(map[string]any{
			"conversationId": "conv-relay-bash",
			"workspacePaths": []string{dir},
			"toolCall":       map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "git fetch origin"}},
		})
		var out bytes.Buffer
		if err := RunHook(Options{Home: home, Dir: dir, Hook: "pre-tool-use", hookDeadline: testHookDeadline}, bytes.NewReader(payload), &out); err != nil {
			t.Fatalf("RunHook pre-tool-use: %v", err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal decision: %v (raw=%q)", err, out.String())
		}
		return dec
	}

	// (a) Global no-hooks under FYR_RELAY=1 must still prepend GIT_TERMINAL_PROMPT=0.
	dir1, home1 := setupHookRepo(t), t.TempDir()
	stateDir := filepath.Join(home1, harness.StateDir)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Non-relay must-pass control: global no-hooks skips overwrite.
	t.Setenv("FYR_RELAY", "")
	if dec := runBash(home1, dir1); dec.Decision != "allow" || dec.Overwrite != nil {
		t.Fatalf("non-relay global no-hooks = %+v, want plain allow without Overwrite", dec)
	}
	t.Setenv("FYR_RELAY", "1")
	decGlobal := runBash(home1, dir1)
	if cmd, _ := decGlobal.Overwrite["CommandLine"].(string); decGlobal.Decision != "allow" || !strings.Contains(cmd, "GIT_TERMINAL_PROMPT=0") {
		t.Fatalf("relay + global no-hooks = %+v, want allow with GIT_TERMINAL_PROMPT=0 Overwrite", decGlobal)
	}

	// (b) Repo .agents/scratch/no-hooks under FYR_RELAY=1 skips bash read clamping but preserves Overwrite.
	dir2, home2 := setupHookRepo(t), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir2, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, ".agents", "scratch", "no-hooks"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	decRepo := runBash(home2, dir2)
	if cmd, _ := decRepo.Overwrite["CommandLine"].(string); decRepo.Decision != "allow" || !strings.Contains(cmd, "GIT_TERMINAL_PROMPT=0") {
		t.Fatalf("relay + repo no-hooks = %+v, want allow with GIT_TERMINAL_PROMPT=0 Overwrite", decRepo)
	}
}

func TestBrainTurnContextCtxUsedAcrossHookPaths(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	type ctxKey struct{}
	wantCtxVal := "active-ctx"
	calls := 0
	sawCtxKey := 0
	ctxCallback := func(ctx context.Context, d, h, prompt string, files []string) TurnBrainContext {
		calls++
		if ctx != nil && ctx.Value(ctxKey{}) == wantCtxVal {
			sawCtxKey++
		}
		return TurnBrainContext{
			ActivePlan: &MatchedRecord{ID: "PLAN-CTX", Kind: "plan", Title: "Ctx Plan"},
			Bugs:       []MatchedRecord{{ID: "BUG-CTX", Kind: "bug", Status: "open", Title: "Ctx Bug"}},
		}
	}
	optsOnlyCtx := Options{Dir: dir, Home: home, BrainTurnContextCtx: ctxCallback}

	// 1. session-start (extractSessionPlan) uses BrainTurnContextCtx with active ctx.
	var ssOut bytes.Buffer
	if err := handleSessionStart(context.WithValue(context.Background(), ctxKey{}, wantCtxVal), optsOnlyCtx, dir, HookInput{}, &ssOut); err != nil {
		t.Fatalf("handleSessionStart: %v", err)
	}
	if !strings.Contains(ssOut.String(), "PLAN-CTX") || sawCtxKey != 1 {
		t.Fatalf("handleSessionStart did not invoke BrainTurnContextCtx with active ctx: sawCtxKey=%d out=%s", sawCtxKey, ssOut.String())
	}

	// 2. lookupWorkerRecords uses BrainTurnContextCtx.
	recs := lookupWorkerRecords(optsOnlyCtx, dir, "fix service", []string{"service.go"})
	if len(recs) == 0 || recs[0].ID != "BUG-CTX" {
		t.Fatalf("lookupWorkerRecords did not invoke BrainTurnContextCtx: recs=%+v", recs)
	}

	// 3. runVet uses BrainTurnContextCtx.
	var vetOut bytes.Buffer
	if err := Search(Options{Dir: dir, Home: home, Vet: "fix ReconcileProjectIndex in service.go", BrainTurnContextCtx: ctxCallback}, &vetOut); err != nil {
		t.Fatalf("Search --vet: %v", err)
	}
	if !strings.Contains(vetOut.String(), "BUG-CTX") {
		t.Fatalf("runVet did not invoke BrainTurnContextCtx: out=%s", vetOut.String())
	}

	// 4. handleParallelHookTurn uses BrainTurnContextCtx with active ctx.
	prevCalls := calls
	_, _ = handleParallelHookTurn(
		context.WithValue(context.Background(), ctxKey{}, wantCtxVal),
		optsOnlyCtx, nil, dir,
		HookInput{ConversationID: "conv-env"}, SessionState{TurnCount: 1},
		"fix ReconcileProjectIndex in service.go", "fix ReconcileProjectIndex in service.go",
		time.Time{},
	)
	if calls <= prevCalls || sawCtxKey != 2 {
		t.Fatalf("handleParallelHookTurn did not invoke BrainTurnContextCtx with active ctx: calls=%d->%d sawCtxKey=%d", prevCalls, calls, sawCtxKey)
	}
}

func TestZeroIndexedInvocationNumAndBypassedSkillDigests(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	prompt := "fix ReconcileProjectIndex in service.go"

	// 1. 0-indexed InvocationNum=0 followed by InvocationNum=1 (same prompt, no new-turn cue) returns skip=true.
	st1, skip1, err := testCheckTurnOrMidTurnInput(dir, HookInput{ConversationID: "conv-zero-mid", InvocationNum: 0}, prompt)
	if err != nil || skip1 || st1.TurnCount != 1 {
		t.Fatalf("inv=0 first call: state=%+v skip=%v err=%v", st1, skip1, err)
	}
	st2, skip2, err := testCheckTurnOrMidTurnInput(dir, HookInput{ConversationID: "conv-zero-mid", InvocationNum: 1}, prompt)
	if err != nil || !skip2 || st2.TurnCount != 1 {
		t.Errorf("0-indexed inv=0 -> inv=1 mid-turn: state=%+v skip=%v err=%v, want skip=true turn=1", st2, skip2, err)
	}

	// 2. InvocationNum=0 -> InvocationNum=0 still returns skip=false.
	_, _, _ = testCheckTurnOrMidTurnInput(dir, HookInput{ConversationID: "conv-zero-repeat", InvocationNum: 0}, prompt)
	stRep, skipRep, err := testCheckTurnOrMidTurnInput(dir, HookInput{ConversationID: "conv-zero-repeat", InvocationNum: 0}, prompt)
	if err != nil || skipRep || stRep.TurnCount != 2 {
		t.Errorf("inv=0 -> inv=0: state=%+v skip=%v err=%v, want skip=false turn=2", stRep, skipRep, err)
	}

	// 3. InvocationNum=0 -> InvocationNum=1 with explicit new-turn cue still returns skip=false.
	_, _, _ = testCheckTurnOrMidTurnInput(dir, HookInput{ConversationID: "conv-zero-cue", InvocationNum: 0}, prompt)
	stCue, skipCue, err := testCheckTurnOrMidTurnInput(dir, HookInput{
		ConversationID: "conv-zero-cue", InvocationNum: 1, InitialNumSteps: 4, StepIdx: 4,
	}, prompt)
	if err != nil || skipCue || stCue.TurnCount != 2 {
		t.Errorf("inv=0 -> inv=1 with new-turn cue: state=%+v skip=%v err=%v, want skip=false turn=2", stCue, skipCue, err)
	}

	// 4. Bypassed (!-prefix) prompt omits Enrichment.SkillDigests while keeping Banner.Skills and Enrichment.AstSlice.
	slice := SliceResult{Capsule: "[Hop 0] service.go:1-5 (ReconcileProjectIndex)"}
	skills := []SkillMeta{{Name: "golang", Digest: "Use stdlib first; table-driven -race tests."}}
	bypRes := makeGuardVetResult(true, GatePassThrough, skills)
	bypBanner := buildPreInvocationBannerBaseWithMeta(bypRes, TurnBannerMeta{})
	bypEnrich := buildPreInvocationEnrichment(bypRes, slice, TurnBrainContext{}, nil, 0)
	if bypEnrich == nil || len(bypEnrich.SkillDigests) != 0 || bypEnrich.AstSlice == "" {
		t.Errorf("bypassed enrichment = %+v, want empty SkillDigests and non-empty AstSlice", bypEnrich)
	}
	if len(bypBanner.Skills) == 0 || bypBanner.Skills[0] != "golang" {
		t.Errorf("bypassed banner skills = %+v, want [golang]", bypBanner.Skills)
	}
	normRes := makeGuardVetResult(false, GateEnrichAndProceed, skills)
	normEnrich := buildPreInvocationEnrichment(normRes, slice, TurnBrainContext{}, nil, 0)
	if normEnrich == nil || len(normEnrich.SkillDigests) != 1 {
		t.Errorf("non-bypassed enrichment = %+v, want 1 SkillDigest", normEnrich)
	}
}

func makeGuardVetResult(b bool, gate VetGate, skills []SkillMeta) VetResult {
	r := VetResult{Gate: gate, Intent: IntentFeature, Skills: skills}
	r.Bypassed = b
	return r
}

func synthetic0752TranscriptRows() (preRow, cpRow, postRow string) {
	inTokKey, crTokKey, outTokKey := "input_"+"tokens", "cache_read_"+"tokens", "output_"+"tokens"
	preRow = fmt.Sprintf(`{"step_index":442,"type":"PLANNER_RESPONSE","model":"gemini-pro-orchestrator-neon",%q:8976,%q:498792,%q:604}`, inTokKey, crTokKey, outTokKey)
	cpRow = fmt.Sprintf(`{"step_index":446,"source":"SYSTEM","type":"CHECKPOINT",%q:10001,%q:507769,"content":"# Resuming from a compaction\nsummary"}`, inTokKey, crTokKey)
	postRow = fmt.Sprintf(`{"step_index":447,"type":"PLANNER_RESPONSE","model":"gemini-pro-orchestrator-neon",%q:10098,%q:16724,%q:1216}`, inTokKey, crTokKey, outTokKey)
	return preRow, cpRow, postRow
}

func TestScanTranscriptStateExactTokensResetAndColdRebuild(t *testing.T) {
	t.Parallel()
	preRow, cpRow, postRow := synthetic0752TranscriptRows()
	pad := `{"step_index":1,"type":"TOOL_CALL","text":"` + strings.Repeat("p", 900) + `"}` + "\n"

	// 1. Unit scanner checks: PLANNER_RESPONSE extraction, CHECKPOINT reset, post-compact PLANNER_RESPONSE, and >512 KiB chunked cold scan.
	tr := filepath.Join(t.TempDir(), "transcript.jsonl")
	var b bytes.Buffer
	b.WriteString(preRow + "\n")
	for i := 0; i < 650; i++ { // > 600 KiB padding so preRow/cpRow sit > 512 KiB from EOF on cold scan
		b.WriteString(pad)
	}
	b.WriteString(cpRow + "\n")
	b.WriteString(`{"step_index":446,"type":"USER_INPUT","text":"contains CHECKPOINT word only"}` + "\n")
	b.WriteString(`{malformed json CHECKPOINT` + "\n")
	b.WriteString(postRow + "\n")
	if err := os.WriteFile(tr, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now()
	cold := hooks.ScanTranscriptState(tr, 0)
	if !cold.Ok || cold.Checkpoints != 1 || !cold.HasActualTokens || cold.LastActualTokens != 26822 || cold.LastModel != "gemini-pro-orchestrator-neon" {
		t.Fatalf("cold ScanTranscriptState = %+v, want Ok=true Checkpoints=1 LastActualTokens=26822 LastModel=gemini-pro-orchestrator-neon", cold)
	}
	if cold.LastCheckpointOffset <= 0 || cold.CurBytes != int64(b.Len()) {
		t.Fatalf("cold offsets = (cp=%d cur=%d), want cp>0 cur=%d", cold.LastCheckpointOffset, cold.CurBytes, b.Len())
	}
	if elapsed := time.Since(t0); elapsed > 100*time.Millisecond {
		t.Fatalf("cold ScanTranscriptState took %v, want fast bounded scan", elapsed)
	}

	// CHECKPOINT without post-compact PLANNER_RESPONSE MUST reset LastActualTokens = 0 and HasActualTokens = false.
	trReset := filepath.Join(t.TempDir(), "reset.jsonl")
	if err := os.WriteFile(trReset, []byte(preRow+"\n"+cpRow+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scReset := hooks.ScanTranscriptState(trReset, 0)
	if !scReset.Ok || scReset.Checkpoints != 1 || scReset.HasActualTokens || scReset.LastActualTokens != 0 || scReset.LastModel != "gemini-pro-orchestrator-neon" {
		t.Fatalf("CHECKPOINT reset = %+v, want Checkpoints=1 HasActualTokens=false LastActualTokens=0", scReset)
	}

	// Must-fail: symlinked and missing paths return Ok=false.
	symTr := filepath.Join(t.TempDir(), "sym.jsonl")
	if err := os.Symlink(trReset, symTr); err == nil {
		if scSym := hooks.ScanTranscriptState(symTr, 0); scSym.Ok {
			t.Fatalf("ScanTranscriptState accepted symlink: %+v", scSym)
		}
	}
	if scMiss := hooks.ScanTranscriptState(filepath.Join(t.TempDir(), "missing.jsonl"), 0); scMiss.Ok {
		t.Fatalf("ScanTranscriptState accepted missing file: %+v", scMiss)
	}

	// 2. End-to-end 0752e993 replay + L491 cold search.db rebuild recovery via initSessionMetaTurn.
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	liveTr := filepath.Join(t.TempDir(), "live.jsonl")
	if err := os.WriteFile(liveTr, []byte(preRow+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTurn := func(convID, prompt string, inv int) PreInvocationOutput {
		raw, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"transcriptPath": liveTr,
			"invocationNum":  inv,
			"lastUserInput":  prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(raw), hookDeadline: 10 * time.Second}, &out); err != nil {
			t.Fatalf("pre-invocation: %v", err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}

	_ = runTurn("conv-0752", "Check ReconcileProjectIndex in service.go", 0)
	db := openDB(t, dir)
	var gen, est, actual int
	var model string
	if err := db.QueryRow(`SELECT generation_id, est_tokens, last_actual_tokens, last_model FROM session_meta WHERE conversation_id = 'conv-0752'`).Scan(&gen, &est, &actual, &model); err != nil {
		t.Fatalf("query conv-0752 pre: %v", err)
	}
	if gen != 0 || actual != 507768 || est != 507768 || model != "gemini-pro-orchestrator-neon" {
		t.Fatalf("pre-compact session_meta = (gen=%d est=%d actual=%d model=%q), want (0, 507768, 507768, gemini-pro-orchestrator-neon)", gen, est, actual, model)
	}

	// Append CHECKPOINT only: summarizer tokens (517770) MUST NOT leak into est_tokens.
	f, err := os.OpenFile(liveTr, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(cpRow + "\n")
	_ = f.Close()
	rCP := runTurn("conv-0752", "Continue ReconcileProjectIndex", 1)
	if err := db.QueryRow(`SELECT generation_id, est_tokens, last_actual_tokens FROM session_meta WHERE conversation_id = 'conv-0752'`).Scan(&gen, &est, &actual); err != nil {
		t.Fatal(err)
	}
	if gen != 1 || actual != 0 || est >= 1000 {
		t.Fatalf("after CHECKPOINT without post PLANNER_RESPONSE: gen=%d est=%d actual=%d (summarizer leaked!)", gen, est, actual)
	}
	if len(rCP.InjectSteps) == 0 || !strings.Contains(rCP.InjectSteps[0].SystemMessage.SystemMessage, "[FYR_COMPACT_REHYDRATE gen=1]") {
		t.Fatalf("expected [FYR_COMPACT_REHYDRATE gen=1] after CHECKPOINT, got %+v", rCP)
	}

	// Append post-compact PLANNER_RESPONSE (26822) and rebuild search.db from scratch (L491 cold rebuild).
	var rebuildBuf bytes.Buffer
	rebuildBuf.WriteString(preRow + "\n")
	for i := 0; i < 650; i++ {
		rebuildBuf.WriteString(pad)
	}
	rebuildBuf.WriteString(cpRow + "\n" + postRow + "\n")
	if err := os.WriteFile(liveTr, rebuildBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(projectDB(dir))
	_ = os.Remove(projectDB(dir) + "-wal")
	_ = os.Remove(projectDB(dir) + "-shm")

	rRebuilt := runTurn("conv-l491", "Resume ReconcileProjectIndex in service.go", 0)
	if len(rRebuilt.InjectSteps) == 0 || !strings.Contains(rRebuilt.InjectSteps[0].SystemMessage.SystemMessage, "[FYR_COMPACT_REHYDRATE gen=1]") {
		t.Fatalf("cold rebuild missed [FYR_COMPACT_REHYDRATE gen=1]: %+v", rRebuilt)
	}
	db2 := openDB(t, dir)
	var reprimed int
	if err := db2.QueryRow(`SELECT generation_id, last_reprimed_generation, est_tokens, last_actual_tokens, last_model FROM session_meta WHERE conversation_id = 'conv-l491'`).Scan(&gen, &reprimed, &est, &actual, &model); err != nil {
		t.Fatal(err)
	}
	if gen != 1 || reprimed != 1 || actual != 26822 || est != 26822 || model != "gemini-pro-orchestrator-neon" {
		t.Fatalf("cold rebuild session_meta = (gen=%d reprimed=%d est=%d actual=%d model=%q), want (1, 1, 26822, 26822, gemini-pro-orchestrator-neon)", gen, reprimed, est, actual, model)
	}
}

func TestStampPreInvocationFallbackAndSlashCompactFlushOrders(t *testing.T) {
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	preRow, cpRow, postRow := synthetic0752TranscriptRows()

	// 1. Timeout fallback syncs CHECKPOINT -> generation_id=1 while keeping last_reprimed_generation=0 so next turn rehydrates.
	trTimeout := filepath.Join(t.TempDir(), "timeout.jsonl")
	if err := os.WriteFile(trTimeout, []byte(preRow+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	callPreInv := func(convID, trPath, prompt string, inv int) PreInvocationOutput {
		raw, _ := json.Marshal(map[string]any{
			"conversationId": convID, "workspacePaths": []string{dir},
			"transcriptPath": trPath, "invocationNum": inv, "lastUserInput": prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(raw), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-invocation: %v", err)
		}
		var resp PreInvocationOutput
		_ = json.Unmarshal(out.Bytes(), &resp)
		return resp
	}
	_ = callPreInv("conv-timeout-cp", trTimeout, "Check ReconcileProjectIndex", 0)
	if err := os.WriteFile(trTimeout, []byte(preRow+"\n"+cpRow+"\n"+postRow+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	defer func() { <-done }()
	reqTO, _ := json.Marshal(map[string]any{
		"conversationId": "conv-timeout-cp", "workspacePaths": []string{dir},
		"transcriptPath": trTimeout, "invocationNum": 1, "lastUserInput": "Check ReconcileProjectIndex",
	})
	var toOut bytes.Buffer
	if err := Search(Options{
		Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(reqTO),
		hookDeadline: 30 * time.Millisecond,
		hookDispatch: func(ctx context.Context, _ Options, _, _ string, _ HookInput, _ io.Writer) error {
			defer close(done)
			<-ctx.Done()
			return ctx.Err()
		},
	}, &toOut); err != nil {
		t.Fatalf("timeout hook: %v", err)
	}
	db := openDB(t, dir)
	var gen, reprimed, actual, emerg int
	if err := db.QueryRow(`SELECT generation_id, last_reprimed_generation, last_actual_tokens, emergency_compactions FROM session_meta WHERE conversation_id = 'conv-timeout-cp'`).Scan(&gen, &reprimed, &actual, &emerg); err != nil {
		t.Fatal(err)
	}
	if gen != 1 || reprimed != 0 || actual != 26822 || emerg != 1 {
		t.Fatalf("after timeout fallback: gen=%d reprimed=%d actual=%d emerg=%d, want (1, 0, 26822, 1)", gen, reprimed, actual, emerg)
	}
	rNext := callPreInv("conv-timeout-cp", trTimeout, "Resume after timeout", 2)
	if len(rNext.InjectSteps) == 0 || !strings.Contains(rNext.InjectSteps[0].SystemMessage.SystemMessage, "[FYR_COMPACT_REHYDRATE gen=1]") {
		t.Fatalf("next PreInvocation after timeout missed [FYR_COMPACT_REHYDRATE gen=1]: %+v", rNext)
	}
	if err := db.QueryRow(`SELECT last_reprimed_generation FROM session_meta WHERE conversation_id = 'conv-timeout-cp'`).Scan(&reprimed); err != nil || reprimed != 1 {
		t.Fatalf("last_reprimed_generation after next PreInvocation = %d (err=%v), want 1", reprimed, err)
	}

	// 2. Both /compact flush orders classify as planned; emergency compaction classifies as emergency.
	// Order A: PreInvocation sees /compact BEFORE CHECKPOINT flushes.
	trA := filepath.Join(t.TempDir(), "orderA.jsonl")
	_ = os.WriteFile(trA, []byte(preRow+"\n"), 0o600)
	_ = callPreInv("conv-flush-a", trA, "Start task on service.go", 0)
	_ = callPreInv("conv-flush-a", trA, "/compact focus on service.go", 0)
	_ = os.WriteFile(trA, []byte(preRow+"\n"+cpRow+"\n"), 0o600)
	_ = callPreInv("conv-flush-a", trA, "Continue work", 0)
	var plannedA, emergA, pGenA int
	if err := db.QueryRow(`SELECT planned_compactions, emergency_compactions, planned_compact_gen FROM session_meta WHERE conversation_id = 'conv-flush-a'`).Scan(&plannedA, &emergA, &pGenA); err != nil {
		t.Fatal(err)
	}
	if plannedA != 1 || emergA != 0 || pGenA != -1 {
		t.Fatalf("Order A (PreInv-first): planned=%d emerg=%d pGen=%d, want (1, 0, -1)", plannedA, emergA, pGenA)
	}

	// Order B: CHECKPOINT flushes BEFORE PreInvocation runs for /compact.
	trB := filepath.Join(t.TempDir(), "orderB.jsonl")
	_ = os.WriteFile(trB, []byte(preRow+"\n"), 0o600)
	_ = callPreInv("conv-flush-b", trB, "Start task on service.go", 0)
	_ = os.WriteFile(trB, []byte(preRow+"\n"+cpRow+"\n"), 0o600)
	_ = callPreInv("conv-flush-b", trB, "/compact focus on service.go", 0)
	var plannedB, emergB, pGenB int
	if err := db.QueryRow(`SELECT planned_compactions, emergency_compactions, planned_compact_gen FROM session_meta WHERE conversation_id = 'conv-flush-b'`).Scan(&plannedB, &emergB, &pGenB); err != nil {
		t.Fatal(err)
	}
	if plannedB != 1 || emergB != 0 || pGenB != -1 {
		t.Fatalf("Order B (CHECKPOINT-first): planned=%d emerg=%d pGen=%d, want (1, 0, -1)", plannedB, emergB, pGenB)
	}
}

func TestScanTranscriptStateSplitPartialLineAcrossWrites(t *testing.T) {
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	_, cpRow, _ := synthetic0752TranscriptRows()
	line1 := `{"step_index":1,"type":"USER_INPUT","text":"hello"}` + "\n"
	splitAt := len(cpRow) / 2
	part1, part2 := cpRow[:splitAt], cpRow[splitAt:]+"\n"

	tr := filepath.Join(t.TempDir(), "split.jsonl")
	if err := os.WriteFile(tr, []byte(line1+part1), 0o600); err != nil {
		t.Fatal(err)
	}

	sc1 := hooks.ScanTranscriptState(tr, 0)
	wantPartial := int64(len(line1) + len(part1))
	if !sc1.Ok || sc1.Checkpoints != 0 || sc1.CurBytes != wantPartial {
		t.Fatalf("partial ScanTranscriptState = %+v, want Ok=true Checkpoints=0 CurBytes=%d", sc1, wantPartial)
	}

	runTurn := func(convID, prompt string, inv int) PreInvocationOutput {
		raw, _ := json.Marshal(map[string]any{
			"conversationId": convID, "workspacePaths": []string{dir},
			"transcriptPath": tr, "invocationNum": inv, "lastUserInput": prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(raw), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-invocation: %v", err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}

	_ = runTurn("conv-split-partial", "Check ReconcileProjectIndex in service.go", 0)
	db := openDB(t, dir)
	var gen, lastBytes int
	if err := db.QueryRow(`SELECT generation_id, last_transcript_bytes FROM session_meta WHERE conversation_id = 'conv-split-partial'`).Scan(&gen, &lastBytes); err != nil {
		t.Fatal(err)
	}
	if gen != 0 || int64(lastBytes) != wantPartial {
		t.Fatalf("after partial write: gen=%d last_transcript_bytes=%d, want (0, %d)", gen, lastBytes, wantPartial)
	}

	f, err := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(part2); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	sc2 := hooks.ScanTranscriptState(tr, int64(lastBytes))
	wantTotal := int64(len(line1) + len(cpRow) + 1)
	if !sc2.Ok || sc2.Checkpoints != 1 || sc2.CurBytes != wantTotal || sc2.LastCheckpointOffset != wantTotal {
		t.Fatalf("completed ScanTranscriptState = %+v, want Ok=true Checkpoints=1 CurBytes=%d LastCheckpointOffset=%d", sc2, wantTotal, wantTotal)
	}

	resp2 := runTurn("conv-split-partial", "Continue ReconcileProjectIndex", 1)
	if err := db.QueryRow(`SELECT generation_id, last_transcript_bytes FROM session_meta WHERE conversation_id = 'conv-split-partial'`).Scan(&gen, &lastBytes); err != nil {
		t.Fatal(err)
	}
	if gen != 1 || int64(lastBytes) != wantTotal {
		t.Fatalf("after completed write: gen=%d last_transcript_bytes=%d, want (1, %d)", gen, lastBytes, wantTotal)
	}
	if len(resp2.InjectSteps) == 0 || !strings.Contains(resp2.InjectSteps[0].SystemMessage.SystemMessage, "[FYR_COMPACT_REHYDRATE gen=1]") {
		t.Fatalf("expected [FYR_COMPACT_REHYDRATE gen=1] after completed CHECKPOINT, got %+v", resp2)
	}

	// Unterminated valid JSON {"type":"CHECKPOINT"} (no trailing newline) must wait for '\n',
	// then count exactly once when '\n' arrives (never double-counted on later incremental scans).
	trNoNL := filepath.Join(t.TempDir(), "unterminated-json.jsonl")
	rawCP := `{"type":"CHECKPOINT"}`
	if err := os.WriteFile(trNoNL, []byte(line1+rawCP), 0o600); err != nil {
		t.Fatal(err)
	}
	scNoNL := hooks.ScanTranscriptState(trNoNL, 0)
	wantNoNL := int64(len(line1) + len(rawCP))
	if !scNoNL.Ok || scNoNL.Checkpoints != 0 || scNoNL.CurBytes != wantNoNL {
		t.Fatalf("unterminated JSON without newline = %+v, want Ok=true Checkpoints=0 CurBytes=%d", scNoNL, wantNoNL)
	}
	fNL, err := os.OpenFile(trNoNL, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fNL.WriteString("\n"); err != nil {
		_ = fNL.Close()
		t.Fatal(err)
	}
	_ = fNL.Close()
	scWithNL := hooks.ScanTranscriptState(trNoNL, scNoNL.CurBytes)
	if !scWithNL.Ok || scWithNL.Checkpoints != 1 || scWithNL.CurBytes != wantNoNL+1 || scWithNL.LastCheckpointOffset != wantNoNL+1 {
		t.Fatalf("after appending newline = %+v, want Ok=true Checkpoints=1 CurBytes=%d LastCheckpointOffset=%d", scWithNL, wantNoNL+1, wantNoNL+1)
	}
	fNext, err := os.OpenFile(trNoNL, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fNext.WriteString(line1); err != nil {
		_ = fNext.Close()
		t.Fatal(err)
	}
	_ = fNext.Close()
	scAfter := hooks.ScanTranscriptState(trNoNL, scWithNL.CurBytes)
	if !scAfter.Ok || scAfter.Checkpoints != 0 {
		t.Fatalf("subsequent incremental scan double-counted CHECKPOINT = %+v, want Checkpoints=0", scAfter)
	}

	// First-line unterminated CHECKPOINT (winStart == 0 rewind) also waits for '\n' and counts once.
	trFirst := filepath.Join(t.TempDir(), "first-line-no-nl.jsonl")
	if err := os.WriteFile(trFirst, []byte(rawCP), 0o600); err != nil {
		t.Fatal(err)
	}
	scFirst0 := hooks.ScanTranscriptState(trFirst, 0)
	if !scFirst0.Ok || scFirst0.Checkpoints != 0 || scFirst0.CurBytes != int64(len(rawCP)) {
		t.Fatalf("first-line unterminated = %+v, want Checkpoints=0 CurBytes=%d", scFirst0, len(rawCP))
	}
	fFirst, err := os.OpenFile(trFirst, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fFirst.WriteString("\n"); err != nil {
		_ = fFirst.Close()
		t.Fatal(err)
	}
	_ = fFirst.Close()
	scFirst1 := hooks.ScanTranscriptState(trFirst, scFirst0.CurBytes)
	if !scFirst1.Ok || scFirst1.Checkpoints != 1 || scFirst1.CurBytes != int64(len(rawCP)+1) {
		t.Fatalf("first-line after newline = %+v, want Checkpoints=1 CurBytes=%d", scFirst1, len(rawCP)+1)
	}

	// >512 KiB single non-newline line skips cleanly when incremental scan resumes mid-line, then parses next complete line.
	trGiant := filepath.Join(t.TempDir(), "giant-nonl.jsonl")
	giantBytes := bytes.Repeat([]byte("x"), hooks.MaxCheckpointScanBytes+64)
	if err := os.WriteFile(trGiant, giantBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	scGiant0 := hooks.ScanTranscriptState(trGiant, 0)
	if !scGiant0.Ok || scGiant0.Checkpoints != 0 || scGiant0.CurBytes != int64(len(giantBytes)) {
		t.Fatalf("giant non-newline = %+v, want Checkpoints=0 CurBytes=%d", scGiant0, len(giantBytes))
	}
	fGiant, err := os.OpenFile(trGiant, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fGiant.WriteString("\n" + rawCP + "\n"); err != nil {
		_ = fGiant.Close()
		t.Fatal(err)
	}
	_ = fGiant.Close()
	scGiant1 := hooks.ScanTranscriptState(trGiant, scGiant0.CurBytes)
	if !scGiant1.Ok || scGiant1.Checkpoints != 1 {
		t.Fatalf("giant non-newline after terminating newline + CHECKPOINT = %+v, want Checkpoints=1", scGiant1)
	}

	// Cold 4 MiB tail clamp landing mid-line when fromOffset > 0 skips partial first line (fake CHECKPOINT ignored).
	trCold := filepath.Join(t.TempDir(), "cold-tail-clamp.jsonl")
	if err := os.WriteFile(trCold, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	scCold0 := hooks.ScanTranscriptState(trCold, 0)
	if !scCold0.Ok || scCold0.CurBytes != int64(len(line1)) {
		t.Fatalf("cold init = %+v, want Ok=true CurBytes=%d", scCold0, len(line1))
	}
	midHead := `{"type":"assistant","text":"` + strings.Repeat("a", 256)
	fakeLine := rawCP + "\n"
	wrapPre, wrapPost := `{"type":"USER_INPUT","text":"`, "\"}\n"
	tailPadLen := hooks.MaxColdTranscriptScanBytes - len(fakeLine)
	tailPad := wrapPre + strings.Repeat("p", tailPadLen-len(wrapPre)-len(wrapPost)) + wrapPost
	fCold, err := os.OpenFile(trCold, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fCold.WriteString(midHead + fakeLine + tailPad); err != nil {
		_ = fCold.Close()
		t.Fatal(err)
	}
	_ = fCold.Close()
	scCold1 := hooks.ScanTranscriptState(trCold, scCold0.CurBytes)
	if !scCold1.Ok || scCold1.Checkpoints != 0 {
		t.Fatalf("cold 4 MiB tail clamp mid-line fromOffset>0 = %+v, want Checkpoints=0", scCold1)
	}
}

func queryPlannedCompactGen(ctx context.Context, db *sql.DB, convID string) (int, error) {
	var plannedGen int
	err := retryBusyUntilCtx(ctx, 10*time.Millisecond, func() (bool, error) {
		err := db.QueryRowContext(ctx, `SELECT planned_compact_gen FROM session_meta WHERE conversation_id = ?`, convID).Scan(&plannedGen)
		return isBusy(err), err
	})
	return plannedGen, err
}

func holdExclusiveSearchDBWriteLock(t *testing.T, dir string) func() {
	t.Helper()
	lockDB, err := sql.Open("sqlite", dsn(projectDB(dir)))
	if err != nil {
		t.Fatalf("open lockDB: %v", err)
	}
	lockDB.SetMaxOpenConns(1)
	lockConn, err := lockDB.Conn(context.Background())
	if err != nil {
		_ = lockDB.Close()
		t.Fatalf("lockDB.Conn: %v", err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_, _ = lockConn.ExecContext(context.Background(), `ROLLBACK`)
			_ = lockConn.Close()
			_ = lockDB.Close()
		})
	}
	t.Cleanup(release)
	for _, stmt := range []string{
		`PRAGMA locking_mode = EXCLUSIVE`,
		`BEGIN IMMEDIATE`,
		`UPDATE meta SET value = value WHERE key = 'schema'`,
	} {
		if _, err := lockConn.ExecContext(context.Background(), stmt); err != nil {
			release()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return release
}

func TestSlashCompactPromptDelimiter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		prompt  string
		wantGen int
	}{
		{name: "hyphenated prefix does not arm", prompt: "/compaction-notes", wantGen: -1},
		{name: "bare slash compact arms", prompt: "/compact", wantGen: 0},
		{name: "space delimiter arms", prompt: "/compact keep D1", wantGen: 0},
		{name: "newline delimiter arms", prompt: "/compact\nfocus", wantGen: 0},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, home := setupHookRepo(t), t.TempDir()
			if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
				t.Fatalf("Index: %v", err)
			}
			convID := fmt.Sprintf("conv-slash-compact-%d", i)
			raw, _ := json.Marshal(map[string]any{
				"conversationId": convID, "workspacePaths": []string{dir},
				"invocationNum": 0, "lastUserInput": tc.prompt,
			})
			var out bytes.Buffer
			if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(raw), hookDeadline: testHookDeadline}, &out); err != nil {
				t.Fatalf("pre-invocation: %v", err)
			}
			db := openDB(t, dir)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			plannedGen, err := queryPlannedCompactGen(ctx, db, convID)
			if err != nil {
				t.Fatalf("query planned_compact_gen: %v", err)
			}
			if plannedGen != tc.wantGen {
				t.Errorf("%q: planned_compact_gen = %d, want %d", tc.prompt, plannedGen, tc.wantGen)
			}
		})
	}
}

func TestSlashCompactPromptDelimiterBusyDB(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	convID := "conv-slash-compact-busy"
	raw, _ := json.Marshal(map[string]any{
		"conversationId": convID, "workspacePaths": []string{dir},
		"invocationNum": 0, "lastUserInput": "/compact",
	})
	var out bytes.Buffer
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(raw), hookDeadline: testHookDeadline}, &out); err != nil {
		t.Fatalf("pre-invocation: %v", err)
	}

	releaseLock := holdExclusiveSearchDBWriteLock(t, dir)
	db := openDB(t, dir)

	probeCtx, probeCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	_, probeErr := queryPlannedCompactGen(probeCtx, db, convID)
	probeCancel()
	if probeErr == nil || (!isBusy(probeErr) && !errors.Is(probeErr, context.DeadlineExceeded)) {
		t.Fatalf("expected busy/deadline error while exclusive write lock is held, got %v", probeErr)
	}

	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(80 * time.Millisecond)
		releaseLock()
	}()
	t.Cleanup(func() { <-released })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	plannedGen, err := queryPlannedCompactGen(ctx, db, convID)
	if err != nil {
		t.Fatalf("query planned_compact_gen under transient write lock: %v", err)
	}
	if plannedGen != 0 {
		t.Errorf("planned_compact_gen = %d, want 0", plannedGen)
	}
}
