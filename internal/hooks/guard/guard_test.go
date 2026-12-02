package guard

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckInteractiveBashGuard(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		cmd         string
		wantDenySub string
		wantRewrite bool
	}{
		{name: "vim_denied", cmd: "vim main.go", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "sudo_interactive", cmd: "sudo ls", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "sudo_noninteractive", cmd: "sudo -n true"},
		{name: "read_prompt_denied", cmd: `read -p "continue?" ans`, wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "ssh_missing_batch", cmd: "ssh user@host ls", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "ssh_tty_denied", cmd: "ssh -t -o BatchMode=yes user@host ls", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "ssh_batch_ok", cmd: "ssh -o BatchMode=yes user@host hostname"},
		{name: "git_commit_editor", cmd: "git commit", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "git_commit_msg_ok", cmd: `git commit -m "ok"`},
		{name: "git_rebase_interactive", cmd: "git rebase -i HEAD~2", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "git_add_patch", cmd: "git add -p", wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "nested_sh_c_vim", cmd: `bash -lc "vim a.go"`, wantDenySub: "[INTERACTIVE_STDIN]"},
		{name: "git_fetch_rewritten", cmd: "git fetch origin", wantRewrite: true},
		{name: "git_fetch_prompt_set", cmd: "GIT_TERMINAL_PROMPT=0 git fetch origin"},
		{name: "env_split_vim", cmd: `env -S "vim a.go"`, wantDenySub: "[INTERACTIVE_STDIN]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": tc.cmd})
			if tc.wantDenySub != "" {
				if !strings.Contains(reason, tc.wantDenySub) {
					t.Fatalf("cmd=%q reason=%q, want substring %q", tc.cmd, reason, tc.wantDenySub)
				}
				if ow != nil {
					t.Fatalf("cmd=%q got unexpected overwrite %v", tc.cmd, ow)
				}
				return
			}
			if reason != "" {
				t.Fatalf("cmd=%q unexpected deny: %q", tc.cmd, reason)
			}
			if tc.wantRewrite {
				got, _ := ow["CommandLine"].(string)
				if !strings.HasPrefix(got, "export GIT_TERMINAL_PROMPT=0; ") {
					t.Fatalf("cmd=%q overwrite=%q, want GIT_TERMINAL_PROMPT prefix", tc.cmd, got)
				}
			} else if ow != nil {
				t.Fatalf("cmd=%q unexpected overwrite: %v", tc.cmd, ow)
			}
		})
	}
}

func TestHasShellExpansionOutsideSingleQuotes(t *testing.T) {
	t.Parallel()
	if !HasShellExpansionOutsideSingleQuotes(`echo "$(id)"`) {
		t.Fatal("expected command substitution inside double quotes to be detected")
	}
	if !HasShellExpansionOutsideSingleQuotes("echo `id`") {
		t.Fatal("expected backtick expansion to be detected")
	}
	if HasShellExpansionOutsideSingleQuotes(`echo '$(id)'`) {
		t.Fatal("single-quoted expansion should not trigger")
	}
}

func TestParseWorkerFilesHeaderAndCoordinatorMode(t *testing.T) {
	t.Parallel()
	prompt := "Files:\n- internal/hooks/guard/a.go\n* `internal/hooks/telemetry/b.go`\n- <none>\nNext line"
	got, ok := ParseWorkerFilesHeader(prompt)
	if !ok {
		t.Fatal("expected Files: header to be detected")
	}
	want := []string{"internal/hooks/guard/a.go", "internal/hooks/telemetry/b.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseWorkerFilesHeader = %v, want %v", got, want)
	}

	root := t.TempDir()
	if IsCoordinatorOnlyMode("", root) {
		t.Fatal("empty temp root should not be coordinator-only")
	}
	scratch := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "coordinator-only"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsCoordinatorOnlyMode("", root) {
		t.Fatal("expected coordinator-only marker to activate mode")
	}

	t.Run("inline header ignores bullets and trailing headers", func(t *testing.T) {
		in := "Files: internal/a/\n\n- internal/b/x.go\n\nFiles: internal/c/\nLease: **/*.go"
		got, ok := ParseWorkerFilesHeader(in)
		if !ok || !slices.Equal(got, []string{"internal/a"}) {
			t.Fatalf("ParseWorkerFilesHeader(inline) = (%v, %v), want ([internal/a], true)", got, ok)
		}
		rawGot, rawOK := extractWorkerFilesHeaderTokens(in)
		if !rawOK || !slices.Equal(rawGot, []string{"internal/a/"}) {
			t.Fatalf("extractWorkerFilesHeaderTokens(inline) = (%v, %v), want ([internal/a/], true)", rawGot, rawOK)
		}
	})

	t.Run("bulleted header stops at blank line after first bullet", func(t *testing.T) {
		in := "Files:\n- internal/a/\n\n- internal/b/"
		got, ok := ParseWorkerFilesHeader(in)
		if !ok || !slices.Equal(got, []string{"internal/a"}) {
			t.Fatalf("ParseWorkerFilesHeader(bulleted) = (%v, %v), want ([internal/a], true)", got, ok)
		}
		rawGot, rawOK := extractWorkerFilesHeaderTokens(in)
		if !rawOK || !slices.Equal(rawGot, []string{"internal/a/"}) {
			t.Fatalf("extractWorkerFilesHeaderTokens(bulleted) = (%v, %v), want ([internal/a/], true)", rawGot, rawOK)
		}
	})

	t.Run("embedded Files inside capsule data fence or markdown fences ignored", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
		}{
			{"capsule", "Goal: inspect\n[FYR_WORKER_CAPSULE]\nFiles: internal/b/\n[/fyr_worker_capsule]"},
			{"begin_data", "Goal: inspect\n=====0123456789abcdef01===== BEGIN DATA SLICE =====\nFiles: internal/b/\n=====0123456789abcdef01===== end data slice ====="},
			{"backtick_fence", "Goal: inspect\n```text\nFiles: internal/b/\n```"},
			{"tilde_fence", "Goal: inspect\n~~~md\nFiles: internal/b/\n~~~"},
		}
		for _, tc := range cases {
			got, ok := ParseWorkerFilesHeader(tc.in)
			if ok || len(got) != 0 {
				t.Errorf("%s: ParseWorkerFilesHeader = (%v, %v), want (nil, false)", tc.name, got, ok)
			}
		}
	})
}

func TestGitGuardAndIndexState(t *testing.T) {
	t.Parallel()
	if !IsRefusedAutoInitDir("/") {
		t.Fatal("root directory must be refused for auto-init")
	}
	dir := t.TempDir()
	if IsRefusedAutoInitDir(dir) {
		t.Fatalf("fresh temp dir %s should not be refused", dir)
	}
	if err := EnsureHookProjectReady(dir); err != nil {
		t.Fatalf("EnsureHookProjectReady: %v", err)
	}
	root, commonDir, ok := FindGitRootFast(dir)
	if !ok || root == "" || commonDir == "" {
		t.Fatalf("FindGitRootFast(%s) = (%q, %q, %v)", dir, root, commonDir, ok)
	}
	if !ScratchIgnoredFast(root, commonDir) {
		t.Fatal("expected .agents/scratch/* to be ignored after EnsureHookProjectReady")
	}
	if !PatternCoversRootScratch(".agents/scratch/*") || PatternCoversRootScratch("README.md") {
		t.Fatal("PatternCoversRootScratch classification mismatch")
	}

	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := ComputeGoTreeState(dir, nil)
	if err != nil {
		t.Fatalf("ComputeGoTreeState: %v", err)
	}
	if state.GoFileCount != 1 || state.TreeSHA256 == "" || !slices.Contains(state.DirtyGo, "main.go") {
		t.Fatalf("unexpected GoTreeState: %+v", state)
	}

	var hdr [12]byte
	copy(hdr[0:4], "DIRC")
	binary.BigEndian.PutUint32(hdr[4:8], 2)
	binary.BigEndian.PutUint32(hdr[8:12], 0)
	entries, err := ParseGitIndex(hdr[:])
	if err != nil || len(entries) != 0 {
		t.Fatalf("ParseGitIndex valid empty = (%v, %v)", entries, err)
	}
	if _, err := ParseGitIndex([]byte("NOPE")); err == nil {
		t.Fatal("ParseGitIndex should reject invalid header")
	}
}

func TestAskQuestionGuardAndEscapeClause(t *testing.T) {
	t.Parallel()
	if !HasAskQuestionEscapeClause("Found a PRD.md conflict with R3") {
		t.Fatal("expected PRD conflict escape clause to allow")
	}
	if !HasAskQuestionEscapeClause("Quota exhausted at 0%") {
		t.Fatal("expected quota exhaustion escape clause to allow")
	}
	if HasAskQuestionEscapeClause("Should I name this helper foo or bar?") {
		t.Fatal("routine naming question must not satisfy escape clause")
	}

	var buf bytes.Buffer
	writeDec := func(w io.Writer, dec, reason string) error {
		return json.NewEncoder(w).Encode(map[string]any{"decision": dec, "reason": reason})
	}
	err := HandlePreToolAskQuestionCtx(
		context.Background(),
		AskInput{
			LastUserInput: "Files: internal/a.go\nImplement task",
			ToolCallArgs:  map[string]any{"question": "Pick style?"},
		},
		nil, "",
		AskDeps{WriteDecision: writeDec},
		&buf,
	)
	if err != nil {
		t.Fatalf("HandlePreToolAskQuestionCtx: %v", err)
	}
	if !strings.Contains(buf.String(), `"decision":"deny"`) || !strings.Contains(buf.String(), "[KICKOFF_GUARD]") {
		t.Fatalf("expected KICKOFF_GUARD deny, got %s", buf.String())
	}
}

func TestWorkflowGuardAndWatchdogPreamble(t *testing.T) {
	t.Parallel()
	makeDeps := func(fast bool) WorkflowDeps {
		return WorkflowDeps{
			EffectiveSessionModel:  func() string { return "gemini-2.5-flash" },
			NeedsGuardedProUpgrade: func(_, _ string) bool { return fast },
			IsModelGuardedSubagent: func(name string) bool { return name == "reviewer" || name == "security" },
			FormatModelTag:         func(_, raw string) string { return raw },
			SanitizePrintable:      func(s string) string { return s },
			WriteDecision: func(w io.Writer, dec, reason string) error {
				return json.NewEncoder(w).Encode(map[string]any{"decision": dec, "reason": reason})
			},
			WriteDecisionOverwrite: func(w io.Writer, dec, reason string, ow map[string]any) {
				_ = json.NewEncoder(w).Encode(map[string]any{"decision": dec, "reason": reason, "overwrite": ow})
			},
		}
	}

	var denyBuf bytes.Buffer
	_ = HandlePreToolWorkflow(WorkflowInput{
		ToolArgs: map[string]any{"script": `agent("a", "b", "c", type_name="reviewer", model="flash")`},
	}, makeDeps(false), &denyBuf)
	if !strings.Contains(denyBuf.String(), `"decision":"deny"`) || !strings.Contains(denyBuf.String(), "[MODEL_OVERRIDE]") {
		t.Fatalf("expected MODEL_OVERRIDE deny, got %s", denyBuf.String())
	}

	var upgBuf bytes.Buffer
	_ = HandlePreToolWorkflow(WorkflowInput{
		ToolArgs: map[string]any{"script": `agent("a", "b", "c", type_name="reviewer", model="inherit")`},
	}, makeDeps(true), &upgBuf)
	if !strings.Contains(upgBuf.String(), "[AUTO_MODEL_UPGRADE]") || !strings.Contains(upgBuf.String(), `model=\"pro\"`) {
		t.Fatalf("expected AUTO_MODEL_UPGRADE rewrite, got %s", upgBuf.String())
	}

	var litBuf bytes.Buffer
	_ = HandlePreToolWorkflow(WorkflowInput{
		ToolArgs: map[string]any{"script": `msg = 'agent(type_name="reviewer", model="flash")'`},
	}, makeDeps(true), &litBuf)
	if !strings.Contains(litBuf.String(), `"decision":"allow"`) {
		t.Fatalf("string literal should be allowed, got %s", litBuf.String())
	}

	var pathBuf bytes.Buffer
	_ = HandlePreToolWorkflow(WorkflowInput{
		Dir:      t.TempDir(),
		ToolArgs: map[string]any{"script_path": "../escape.py"},
	}, makeDeps(false), &pathBuf)
	if !strings.Contains(pathBuf.String(), `"decision":"deny"`) {
		t.Fatalf("parent traversal script_path must be denied, got %s", pathBuf.String())
	}

	if got := MatchWatchdogPromptPreamble("You are a senior code reviewer.\nCheck diff."); got != "reviewer" {
		t.Fatalf("MatchWatchdogPromptPreamble = %q, want reviewer", got)
	}
	if got := MatchWatchdogPromptPreamble("Regular task prompt"); got != "" {
		t.Fatalf("MatchWatchdogPromptPreamble regular = %q, want empty", got)
	}
	if pos := SkipPythonWSAndComments("  # note\n  x", 0); pos != 11 {
		t.Fatalf("SkipPythonWSAndComments = %d, want 11", pos)
	}
}

func testWorkflowDeps(fast bool) WorkflowDeps {
	return WorkflowDeps{
		EffectiveSessionModel:  func() string { return "gemini-2.5-flash" },
		NeedsGuardedProUpgrade: func(_, _ string) bool { return fast },
		IsModelGuardedSubagent: func(name string) bool { return name == "reviewer" || name == "security" },
		FormatModelTag:         func(_, raw string) string { return raw },
		SanitizePrintable:      func(s string) string { return s },
		WriteDecision: func(w io.Writer, dec, reason string) error {
			return json.NewEncoder(w).Encode(map[string]any{"decision": dec, "reason": reason})
		},
		WriteDecisionOverwrite: func(w io.Writer, dec, reason string, ow map[string]any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"decision": dec, "reason": reason, "overwrite": ow})
		},
	}
}

func TestWorkflowGuardNilCallbacksFailClosed(t *testing.T) {
	t.Parallel()
	script := `agent("a", "b", "c", type_name="reviewer", model="flash")`
	in := WorkflowInput{ToolArgs: map[string]any{"script": script}}

	depsNoWriter := testWorkflowDeps(false)
	depsNoWriter.WriteDecision = nil
	var errBuf bytes.Buffer
	if err := HandlePreToolWorkflow(in, depsNoWriter, &errBuf); err == nil {
		t.Fatal("expected error when WriteDecision is nil")
	}

	cases := []struct {
		name         string
		mutate       func(*WorkflowDeps)
		want         string
		checkInspect bool
	}{
		{"nil_needs_pro_upgrade", func(d *WorkflowDeps) { d.NeedsGuardedProUpgrade = nil }, "NeedsGuardedProUpgrade", true},
		{"nil_is_guarded_subagent", func(d *WorkflowDeps) { d.IsModelGuardedSubagent = nil }, "IsModelGuardedSubagent", true},
		{"nil_write_decision_overwrite", func(d *WorkflowDeps) { d.WriteDecisionOverwrite = nil }, "WriteDecisionOverwrite", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deps := testWorkflowDeps(false)
			tc.mutate(&deps)
			var buf bytes.Buffer
			if err := HandlePreToolWorkflow(WorkflowInput{ToolArgs: map[string]any{"script": "x = 1"}}, deps, &buf); err != nil {
				t.Fatalf("HandlePreToolWorkflow error: %v", err)
			}
			if !strings.Contains(buf.String(), `"decision":"deny"`) || !strings.Contains(buf.String(), tc.want) {
				t.Fatalf("expected fail-closed deny mentioning %q, got %s", tc.want, buf.String())
			}
			if tc.checkInspect {
				deny, patches := inspectWorkflowScript("", script, "gemini-2.5-flash", true, deps)
				if deny == "" || !strings.Contains(deny, tc.want) || len(patches) != 0 {
					t.Fatalf("inspectWorkflowScript = (%q, %v), want deny mentioning %q", deny, patches, tc.want)
				}
			}
		})
	}
}

func TestResolveTargetAndSymlinkSegmentPreClean(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	canonRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	canonOutside, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(scratch, "escape")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing", "sub"), filepath.Join(scratch, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loopB", filepath.Join(scratch, "loopA")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loopA", filepath.Join(scratch, "loopB")); err != nil {
		t.Fatal(err)
	}

	gotEscape := ResolveTargetWithAncestors(root, ".agents/scratch/escape/../evil.go")
	wantEscape := filepath.ToSlash(filepath.Join(canonOutside, "evil.go"))
	if gotEscape != wantEscape {
		t.Errorf("ResolveTargetWithAncestors(escape/../evil.go) = %q, want %q", gotEscape, wantEscape)
	}

	gotDangling := ResolveTargetWithAncestors(root, ".agents/scratch/dangling/../evil.go")
	wantDangling := filepath.ToSlash(filepath.Join(canonOutside, "missing", "evil.go"))
	if gotDangling != wantDangling {
		t.Errorf("ResolveTargetWithAncestors(dangling/../evil.go) = %q, want %q", gotDangling, wantDangling)
	}

	gotNormal := ResolveTargetWithAncestors(root, ".agents/scratch/newdir/../ok.txt")
	wantNormal := filepath.ToSlash(filepath.Join(canonRoot, ".agents", "scratch", "ok.txt"))
	if gotNormal != wantNormal {
		t.Errorf("ResolveTargetWithAncestors(newdir/../ok.txt) = %q, want %q", gotNormal, wantNormal)
	}

	absEscape := root + string(filepath.Separator) + filepath.FromSlash(".agents/scratch/escape/../ok.txt")
	if !HasSymlinkSegmentUnder(root, root, ".agents/scratch/escape/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(rel escape/../ok.txt) = false, want true")
	}
	if !HasSymlinkSegmentUnder(root, root, absEscape) {
		t.Errorf("HasSymlinkSegmentUnder(abs %q) = false, want true", absEscape)
	}
	if !HasSymlinkSegmentUnder(root, root, ".agents/scratch/dangling/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(dangling/../ok.txt) = false, want true")
	}
	if HasSymlinkSegmentUnder(root, root, ".agents/scratch/newdir/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(newdir/../ok.txt) = true, want false")
	}

	gotLoop := ResolveTargetWithAncestors(root, ".agents/scratch/loopA/../evil.go")
	if gotLoop == "" {
		t.Error("ResolveTargetWithAncestors(loopA/../evil.go) returned empty")
	}
	if !HasSymlinkSegmentUnder(root, root, ".agents/scratch/loopA/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(loopA/../ok.txt) = false, want true")
	}
}

func TestCheckInteractiveBashGuardGitSafety(t *testing.T) {
	t.Parallel()
	broadAddDenies := []string{
		"git add -A", "git add --all", "git add -Av", "git add -vA", "git add -uA",
		"git add -u -A", "git add -u .", "git add .", "git add ./", "git add ./.",
		"git add .//", "git add -- .", "git add -- ./", "git add :/", "git add :/.",
		"git add :/./", "git add :(top)", "git add :(top).", "git add a.go .", "git add a.go -A",
		"git -C sub add .", "git --work-tree . add .", "git stage -A", "git stage .",
		"env git add -A", "/usr/bin/git add .", `git add "."`, `sh -c "git add -A"`,
		`bash -lc 'git add .'`, `eval "git add :/"`, "echo $(git add -A)", "(git add .)",
		"(echo hi && git add .)", "sudo -n git add -A", "echo a | xargs git add -A",
		"git add --chmod +x .",
	}
	for _, cmd := range broadAddDenies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "git diff --cached --stat") || ow != nil {
			t.Errorf("broad add %q: reason=%q ow=%v, want [GIT_SAFETY] deny citing git diff --cached --stat", cmd, reason, ow)
		}
	}

	chainedCommitDenies := []string{
		`go test ./... && git commit -m "x"`,
		`git add a.go && git commit -m "x"`,
		`git add a.go ; git commit -m "x"`,
		`git add a.go && git commit -m "x" && git status`,
		"go test ./... &&\ngit commit -m \"x\"",
		"git add a.go;\ngit commit -m \"x\"",
		`go test ./... && git -C repo commit -m "x"`,
		`go test ./... && git commit -F msg.txt`,
		`go test ./... && git commit --amend --no-edit`,
		`sh -c "go test ./... && git commit -m x"`,
		`bash -c 'git add a.go ; git commit -m x'`,
		`eval "go test ./... && git commit -m x"`,
		`sh -c "bash -c 'go test ./... && git commit -m x'"`,
		`go test ./... && sh -c "git commit -m x"`,
		`go test ./... && eval "git commit -m x"`,
		`go test ./... && (git commit -m x)`,
		`go test ./... && { git commit -m x; }`,
		`go test ./... && sudo -n git commit -m x`,
		`go test ./... && echo ok | git commit -F -`,
		`go test ./... && echo $(git commit -m x)`,
		`(go test ./... && git commit -m x)`,
		`echo $(git add a.go && git commit -m x)`,
	}
	for _, cmd := range chainedCommitDenies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "git diff --cached --stat") || !strings.Contains(reason, "own") || ow != nil {
			t.Errorf("chained commit %q: reason=%q ow=%v, want [GIT_SAFETY] deny citing git diff --cached --stat and own command", cmd, reason, ow)
		}
	}

	allows := []string{
		"git add cmd/fyr/main.go", "git add .agents/trail.jsonl", "git add .gitignore",
		"git add ./.gitignore", "git add ./cmd/fyr/main.go", "git add ./internal/hooks/deps.go",
		"git add -- .env.example", "git add -- -A", "git add -u", "git add --update",
		"git add -u cmd/fyr/main.go", "git add --no-all cmd/fyr/main.go",
		"git add --chmod +x script.sh", "git add --pathspec-from-file .agents/scratch/paths.txt",
		"git add :/cmd/fyr/main.go", "git add :/.gitignore", "git add :(top)cmd/fyr/main.go",
		"git -C . add a.go", "git --work-tree . add a.go", "git status && git add a.go",
		`git commit -m "chore: msg"`, "git commit -F .agents/scratch/msg.txt", `git -C repo commit -m "msg"`,
		`git commit -m "fix: never run git add . && git commit -m x"`,
		`git commit -m 'fix: a; git commit -m b'`, `git commit -m "msg";`,
		"# comment\ngit commit -m \"msg\"", `echo "msg" | git commit -F -`,
		`echo "git add . && git commit -m x"`, `echo 'git add -A; git commit -m x'`,
		`echo ok && echo '$(git commit -m x)'`,
		"cat <<'EOF'\ngit add .\n&& git commit -m x\nEOF",
		"git commit -F - <<'EOF'\nchore: body mentioning git add .\nand && git commit -m x\nEOF",
		"git commit -m \"$(cat <<'EOF'\nchore: body mentioning git add .\nand && git commit -m x\nEOF\n)\"",
	}
	for _, cmd := range allows {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if reason != "" || ow != nil {
			t.Errorf("allowed cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}
}

func TestCheckInteractiveBashGuardChainedCommitListSep(t *testing.T) {
	t.Parallel()
	denies := []string{
		`go test ./... && true || git commit -m x`,
		`git add a.go ; false || git commit -m x`,
		`sh -c "go test ./... && true || git commit -m x"`,
		`go test ./... && true || echo ok | git commit -F -`,
		`go test ./... && true || sh -c "git commit -m x"`,
		`go test ./... && true || (git commit -m x)`,
		`go test ./... && true || echo $(git commit -m x)`,
		`go test ./... && sleep 1 & git commit -m x`,
		"git add a.go\ngit commit -m x",
		"go test ./...\ngit commit -m x",
		"go test ./... && true\ngit commit -m x",
		`git add a.go & git commit -m x`,
		`cd /repo && git commit -m x`,
	}
	for _, cmd := range denies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "git diff --cached --stat") || !strings.Contains(reason, "git -C") || ow != nil {
			t.Errorf("chained commit %q: reason=%q ow=%v, want [GIT_SAFETY] deny with git -C hint", cmd, reason, ow)
		}
	}

	broadAddDenies := []string{
		`git add --no-ignore-removal`,
		`git add --no-ignore-r`,
		`git add --al`,
		`git add --a`,
		`git add '*'`,
		`git add '**'`,
		`git add './*'`,
		`git add ':/*'`,
		`git add ':(glob)**'`,
		`git add ':(top)*'`,
		`git add ..`,
		`git add ../`,
		`git add ../..`,
	}
	for _, cmd := range broadAddDenies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "broad git add") || ow != nil {
			t.Errorf("broad add %q: reason=%q ow=%v, want [GIT_SAFETY] deny", cmd, reason, ow)
		}
	}

	allows := []string{
		`git commit -m x`,
		"# comment\ngit commit -m x",
		`false || git commit -m x`,
		`git add --ignore-errors a.go`,
		`git add --ignore-missing a.go`,
		`git add '*.go'`,
		`git add internal/hooks/*.go`,
		`git add ../foo.go`,
	}
	for _, cmd := range allows {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if reason != "" || ow != nil {
			t.Errorf("allowed cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}

	fetchCmd := `git commit -m "GIT_TERMINAL_PROMPT=0" && git fetch origin`
	reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": fetchCmd})
	if reason != "" || ow == nil || ow["CommandLine"] != "export GIT_TERMINAL_PROMPT=0; "+fetchCmd {
		t.Errorf("prompt-guard cmd %q: reason=%q ow=%v, want allow with GIT_TERMINAL_PROMPT=0 overwrite", fetchCmd, reason, ow)
	}
}

func TestSplitShellSegmentsWithSep(t *testing.T) {
	t.Parallel()
	if got := SplitShellSegments("   "); got != nil {
		t.Fatalf("SplitShellSegments(blank) = %#v, want nil", got)
	}
	cases := []struct {
		name string
		cmd  string
		want []ShellSegment
	}{
		{
			name: "all_operators",
			cmd:  "a && b ; c\nd || e | f |& g & h",
			want: []ShellSegment{
				{Text: "a", PrevSep: ""},
				{Text: "b", PrevSep: "&&"},
				{Text: "c", PrevSep: ";"},
				{Text: "d", PrevSep: "\n"},
				{Text: "e", PrevSep: "||"},
				{Text: "f", PrevSep: "|"},
				{Text: "g", PrevSep: "|&"},
				{Text: "h", PrevSep: "&"},
			},
		},
		{
			name: "continuation_after_and_and_semicolon",
			cmd:  "go test ./... &&\n# comment\ngit add a.go;\ngit commit -m x",
			want: []ShellSegment{
				{Text: "go test ./...", PrevSep: ""},
				{Text: "git add a.go", PrevSep: "&&"},
				{Text: "git commit -m x", PrevSep: ";"},
			},
		},
		{
			name: "leading_comment_no_prev_sep",
			cmd:  "# note\ngit commit -m x;",
			want: []ShellSegment{{Text: "git commit -m x", PrevSep: ""}},
		},
		{
			name: "heredoc_skipped_with_newline_sep",
			cmd:  "cat <<'EOF'\na && b; git commit\nEOF\ngit commit -m x",
			want: []ShellSegment{
				{Text: "cat <<'EOF'", PrevSep: ""},
				{Text: "git commit -m x", PrevSep: "\n"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := SplitShellSegmentsWithSep(tc.cmd)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("SplitShellSegmentsWithSep(%q) = %#v, want %#v", tc.cmd, got, tc.want)
			}
			wantTexts := make([]string, len(tc.want))
			for i, s := range tc.want {
				wantTexts[i] = s.Text
			}
			if gotTexts := SplitShellSegments(tc.cmd); !slices.Equal(gotTexts, wantTexts) {
				t.Fatalf("SplitShellSegments(%q) = %#v, want %#v", tc.cmd, gotTexts, wantTexts)
			}
		})
	}
}
