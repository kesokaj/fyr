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

	"github.com/kesokaj/fyr/internal/redact"
)

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			os.Unsetenv(k)
		}
	}
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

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

func TestGrepGuardCommandParsingAndScrubFallbacks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		cmd       string
		wantOK    bool
		wantTool  string
		wantPat   string
		wantDir   string
		wantRec   bool
		wantDash  bool
		wantTargs []string
		wantGlobs []string
	}{
		{name: "rg_basic", cmd: "rg ReconcileProjectIndex", wantOK: true, wantTool: "rg", wantPat: "ReconcileProjectIndex"},
		{name: "rg_with_stderr_redir", cmd: "rg ReconcileProjectIndex 2>/dev/null", wantOK: true, wantTool: "rg", wantPat: "ReconcileProjectIndex"},
		{name: "rg_replace_not_recursive", cmd: "rg -r repl MySym", wantOK: true, wantTool: "rg", wantPat: "MySym"},
		{name: "rg_glob_separated", cmd: `rg -g "*.md" MySym .`, wantOK: true, wantTool: "rg", wantPat: "MySym", wantTargs: []string{"."}, wantGlobs: []string{"*.md"}},
		{name: "grep_recursive_cluster", cmd: `grep -rn "error msg" .`, wantOK: true, wantTool: "grep", wantPat: "error msg", wantRec: true, wantTargs: []string{"."}},
		{name: "git_grep_repo", cmd: "git grep ReconcileProjectIndex", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex"},
		{name: "git_nopager_grep", cmd: "git --no-pager grep -n ReconcileProjectIndex", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex"},
		{name: "git_C_grep", cmd: "git -C /tmp/myrepo grep ReconcileProjectIndex", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex", wantDir: "/tmp/myrepo"},
		{name: "git_grep_dashdash_file", cmd: "git grep ReconcileProjectIndex HEAD -- service.go", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex", wantDash: true, wantTargs: []string{"service.go"}},
		{name: "git_status_ignored", cmd: "git status", wantOK: false},
		{name: "piped_grep_ignored", cmd: "go test ./... | grep ReconcileProjectIndex", wantOK: false},
		{name: "piped_stderr_rg_ignored", cmd: "go test ./... |& rg ReconcileProjectIndex", wantOK: false},
		{name: "grep_pattern_file_ignored", cmd: "grep -f patterns.txt service.go", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reqs := extractBashGrepInvocations(tc.cmd)
			if !tc.wantOK {
				if len(reqs) != 0 {
					t.Fatalf("extractBashGrepInvocations(%q) = %+v, want empty", tc.cmd, reqs)
				}
				return
			}
			if len(reqs) != 1 {
				t.Fatalf("extractBashGrepInvocations(%q) len = %d (%+v), want 1", tc.cmd, len(reqs), reqs)
			}
			got := reqs[0]
			if got.tool != tc.wantTool || got.pattern != tc.wantPat || got.workDir != tc.wantDir || got.recursive != tc.wantRec || got.dashDash != tc.wantDash {
				t.Errorf("got %+v, want tool=%q pat=%q dir=%q rec=%v dash=%v", got, tc.wantTool, tc.wantPat, tc.wantDir, tc.wantRec, tc.wantDash)
			}
			if !slices.Equal(got.targets, tc.wantTargs) || !slices.Equal(got.globs, tc.wantGlobs) {
				t.Errorf("targets=%v globs=%v, want targets=%v globs=%v", got.targets, got.globs, tc.wantTargs, tc.wantGlobs)
			}
		})
	}

	// Nil-fallback scrubbing MUST still redact synthetic secrets and strip ANSI/control bytes.
	synthVal := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("A1b2", 9)
	scrubbed := grepGuardScrubSingle(NudgeDeps{}, "func Load\x1b[31m() // "+synthVal+"\x00\u202e")
	if strings.Contains(scrubbed, synthVal) || !strings.Contains(scrubbed, "[redacted by fyr]") {
		t.Fatalf("nil-fallback Redact failed: %q", scrubbed)
	}
	cleanCtrl := grepGuardScrubSingle(NudgeDeps{}, "func Load\x1b[31m() \x00\u202e// ok")
	if strings.ContainsAny(cleanCtrl, "\x1b\x00\x7f\u202e") || !strings.Contains(cleanCtrl, "func Load") {
		t.Fatalf("nil-fallback Printable failed: %q", cleanCtrl)
	}

	// PEM block collapse inside chunk lines must emit redacted placeholder without leaking interior lines.
	pemBody := strings.Join([]string{
		"func Key() {",
		strings.Join([]string{"---", "--BEG", "IN RSA ", "PRI", "VATE K", "EY---", "--"}, ""),
		"MIIEowIBAAKCAQEA0123456789SYNTHETICLINE",
		strings.Join([]string{"---", "--E", "ND RSA ", "PRI", "VATE K", "EY---", "--"}, ""),
		"}",
	}, "\n")
	var outLines []string
	grepGuardExtractScrubbedLines(NudgeDeps{}, 1, pemBody, 1, 5, &outLines)
	joined := strings.Join(outLines, "\n")
	if strings.Contains(joined, "SYNTHETICLINE") || !strings.Contains(joined, "[redacted by fyr]") {
		t.Fatalf("PEM chunk redaction leaked or missed marker: %q", joined)
	}
}

func TestGrepGuardNilWriteDecisionAndDotDotPaths(t *testing.T) {
	t.Parallel()

	t.Run("nil_write_decision_returns_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		in := NudgeInput{Dir: dir, ToolName: "grep_search", ToolArgs: map[string]any{"Query": "MySymbol"}}
		var buf bytes.Buffer
		if err := HandlePreToolGrepNudgeCtx(context.Background(), in, nil, "", NudgeDeps{}, &buf); err == nil {
			t.Fatal("HandlePreToolGrepNudgeCtx(nil WriteDecision) = nil, want explicit error")
		}
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := HandlePreToolGrepNudgeCtx(cctx, in, nil, "", NudgeDeps{}, &buf); err == nil {
			t.Fatal("HandlePreToolGrepNudgeCtx(canceled ctx, nil WriteDecision) = nil, want explicit error")
		}
		disabled := NudgeDeps{HooksDisabled: func(_, _ string) bool { return true }}
		if err := HandlePreToolGrepNudgeCtx(context.Background(), in, nil, "", disabled, &buf); err == nil {
			t.Fatal("HandlePreToolGrepNudgeCtx(HooksDisabled, nil WriteDecision) = nil, want explicit error")
		}
	})

	t.Run("dotdot_relative_traversal_not_misclassified_noncode", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		outside := t.TempDir()
		sub := filepath.Join(root, "pkg")
		scratch := filepath.Join(root, ".agents", "scratch")
		for _, d := range []string{sub, scratch, filepath.Join(root, "internal"), filepath.Join(root, "src"), filepath.Join(root, "logs")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		cases := []struct {
			name string
			root string
			dir  string
			path string
			want bool
		}{
			{"scratch_dotdot_to_code", root, root, ".agents/scratch/../../internal/foo.go", false},
			{"dot_scratch_dotdot_to_code", root, root, "./.agents/scratch/../../internal/foo.go", false},
			{"logs_dotdot_to_code", root, root, "logs/../src/foo.go", false},
			{"sub_logs_dotdot_to_code", root, root, "pkg/logs/../src/foo.go", false},
			{"cwd_sub_logs_dotdot_to_code", root, sub, "logs/../src/foo.go", false},
			{"cwd_scratch_dotdot_to_code", root, scratch, "../../internal/foo.go", false},
			{"scratch_dotdot_glob_code", root, root, ".agents/scratch/../../internal/*.go", false},
			{"empty_root_scratch_dotdot_code", "", "", ".agents/scratch/../../internal/foo.go", false},
			{"empty_root_sub_logs_dotdot_code", "", "", "pkg/logs/../src/foo.go", false},
			{"bare_code_glob_from_scratch_cwd", root, scratch, "*.go", false},
			{"direct_scratch_noncode", root, root, ".agents/scratch/out.go", true},
			{"dotdot_into_scratch_noncode", root, root, "pkg/../.agents/scratch/out.go", true},
			{"scratch_sub_dotdot_stays_scratch", root, root, ".agents/scratch/sub/../out.go", true},
			{"cwd_scratch_rel_file_noncode", root, scratch, "out.go", true},
			{"nested_logs_noncode", root, root, "pkg/logs/server.go", true},
			{"root_logs_noncode", root, root, "logs/server.go", true},
			{"cwd_sub_logs_noncode", root, sub, "logs/server.go", true},
			{"doc_ext_noncode", root, root, "README.md", true},
			{"bare_doc_glob_noncode", root, root, "*.md", true},
			{"abs_outside_root_noncode", root, root, filepath.Join(outside, "foo.go"), true},
			{"rel_escapes_root_noncode", root, root, "../outside/foo.go", true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := isNonCodePathTarget(tc.root, tc.dir, tc.path, grepGuardNonCodeExts); got != tc.want {
					t.Errorf("isNonCodePathTarget(%q, %q, %q) = %v, want %v", tc.root, tc.dir, tc.path, got, tc.want)
				}
			})
		}
		if isNonCodeSearchScope(root, root, []string{".agents/scratch/../../internal/foo.go"}) {
			t.Error("isNonCodeSearchScope(.agents/scratch/../../internal/foo.go) = true, want false")
		}
		if isNonCodeSearchScope(root, root, []string{"logs/../src/foo.go"}) {
			t.Error("isNonCodeSearchScope(logs/../src/foo.go) = true, want false")
		}
		if err := os.WriteFile(ProjectDB(root), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
		gotRoot := grepGuardResolveActiveRoot(
			NudgeInput{Dir: scratch},
			root,
			NudgeDeps{},
			grepGuardRequest{globs: []string{"sub/*.go"}},
		)
		if gotRoot != root {
			t.Errorf("grepGuardResolveActiveRoot(dir=.agents/scratch, globs=[sub/*.go]) = %q, want %q", gotRoot, root)
		}
	})
}

func TestGuardFilesNoAddedSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"guard_test.go", "hook_pretool_nudge.go"} {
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
