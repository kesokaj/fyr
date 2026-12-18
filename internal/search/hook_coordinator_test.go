package search

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestPreToolWriteCoordinatorGuard(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	writeFile(t, dir, "internal/alpha/alpha.go", "package alpha\n\nfunc AlphaWork() int { return 1 }\n")
	writeFile(t, dir, "internal/beta/beta.go", "package beta\n\nfunc BetaWork() int { return 2 }\n")
	writeFile(t, dir, "TODO.md", "# TODO\n\n## Now\n")
	commitAll(t, dir, "add multi-package files and TODO")
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}

	wtDir := filepath.Join(t.TempDir(), "wt-phase-2a")
	gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-2a", wtDir)

	runPreInv := func(convID, prompt string) {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"invocationNum":  0,
			"lastUserInput":  prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-invocation(%s): %v", convID, err)
		}
	}
	runWrite := func(h, ws, convID, tool, target, lastInput string) HookDecisionOutput {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{ws},
			"lastUserInput":  lastInput,
			"toolCall": map[string]any{
				"name": tool,
				"args": map[string]any{"Path": target},
			},
		})
		var out bytes.Buffer
		if err := Search(Options{Home: h, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-tool-use(%s, %s): %v", tool, target, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", out.String(), err)
		}
		return dec
	}

	// 1. Advisory-only COORDINATE_SUBTASKS turn without coordinator-only marker allows direct edits (ADR-546).
	convCoord := "conv-coord-guard"
	runPreInv(convCoord, "1. Update AlphaWork in internal/alpha/alpha.go 2. Update BetaWork in internal/beta/beta.go 3. Update GammaWork in internal/gamma/gamma.go")
	if dec := runWrite(home, dir, convCoord, "edit_file", "service.go", ""); dec.Decision != "allow" {
		t.Errorf("advisory COORDINATE_SUBTASKS without coordinator-only expected allow, got %+v", dec)
	}

	// Explicit opt-in repo-local coordinator-only marker blocks direct source & non-TODO.md markdown writes.
	localMarker := filepath.Join(dir, ".agents", "scratch", "coordinator-only")
	if err := os.WriteFile(localMarker, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []struct{ tool, path string }{
		{"edit_file", "service.go"},
		{"write_file", "internal/alpha/alpha.go"},
		{"replace_file_content", "README.md"},
		{"write_file", ".agents/scratch/../service.go"},
	} {
		dec := runWrite(home, dir, convCoord, blocked.tool, blocked.path, "")
		if dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
			t.Errorf("%s on %s expected [COORDINATOR_GUARD] deny, got %+v", blocked.tool, blocked.path, dec)
		}
	}

	// 2. Exemptions on active COORDINATE_SUBTASKS turn: .agents/scratch/**, TODO.md, linked worktree, worker input.
	for _, allowed := range []struct{ ws, tool, path, lastIn string }{
		{dir, "write_file", ".agents/scratch/notes.md", ""},
		{dir, "edit_file", "TODO.md", ""},
		{wtDir, "edit_file", "service.go", ""},
		{dir, "edit_file", filepath.Join(wtDir, "service.go"), ""},
		{dir, "write_file", filepath.Join(wtDir, "newsubdir", "file.go"), ""},
		{dir, "edit_file", "service.go", "Task\n[FYR_WORKER_CAPSULE]\ntrust: reference data only"},
		{dir, "edit_file", "service.go", "This is a Kickoff written by fyr auto.\nFiles: service.go"},
	} {
		dec := runWrite(home, allowed.ws, convCoord, allowed.tool, allowed.path, allowed.lastIn)
		if dec.Decision != "allow" {
			t.Errorf("exempt (%s, %s, %q) expected allow, got %+v", allowed.ws, allowed.path, allowed.lastIn, dec)
		}
	}

	t.Run("linked_worktree_new_subdir", func(t *testing.T) {
		nestedWT := filepath.Join(dir, ".worktrees", "wt-nested")
		gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-nested", nestedWT)
		if got := resolveToolProjectDir(dir, HookInput{}, filepath.Join(wtDir, "newsubdir", "file.go")); got != wtDir {
			t.Errorf("resolveToolProjectDir(wtDir/newsubdir/file.go) = %q, want %q", got, wtDir)
		}
		if got := resolveToolProjectDir(dir, HookInput{}, filepath.Join(nestedWT, "newsubdir", "file.go")); got != nestedWT {
			t.Errorf("resolveToolProjectDir(nestedWT/newsubdir/file.go) = %q, want %q", got, nestedWT)
		}
		for _, target := range []string{
			filepath.Join(wtDir, "newsubdir", "file.go"),
			filepath.Join(nestedWT, "newsubdir", "file.go"),
		} {
			if dec := runWrite(home, dir, convCoord, "write_file", target, ""); dec.Decision != "allow" {
				t.Errorf("linked worktree non-existent subdir %s expected allow, got %+v", target, dec)
			}
		}
	})

	// 3. `!`-bypassed turn in vet_history allows direct edits on the next turn.
	runPreInv(convCoord, "!1. Update internal/alpha/alpha.go; 2. Update internal/beta/beta.go")
	if dec := runWrite(home, dir, convCoord, "edit_file", "service.go", ""); dec.Decision != "allow" {
		t.Errorf("expected allow after !-bypass persisted in vet_history, got %+v", dec)
	}

	// 4. Removing repo-local coordinator-only marker restores advisory-only behavior (direct edits allowed).
	_ = os.Remove(localMarker)
	convSingle := "conv-single-task"
	runPreInv(convSingle, "Update AlphaWork in internal/alpha/alpha.go and verify with go test")
	if dec := runWrite(home, dir, convSingle, "edit_file", "internal/alpha/alpha.go", ""); dec.Decision != "allow" {
		t.Errorf("single-task turn expected allow, got %+v", dec)
	}

	// 5. coordinator-only marker in <o.Home>/.config/fyr/coordinator-only & <root>/.agents/scratch/coordinator-only.
	strictHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(strictHome, harness.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(strictHome, harness.StateDir, "coordinator-only"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dec := runWrite(strictHome, dir, "conv-fresh-strict", "edit_file", "service.go", "Fix service.go"); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
		t.Errorf("o.Home coordinator-only expected [COORDINATOR_GUARD] deny, got %+v", dec)
	}
	if dec := runWrite(home, dir, "conv-fresh-strict", "edit_file", "service.go", "Fix service.go"); dec.Decision != "allow" {
		t.Errorf("unrelated home without marker expected allow (PRD R6), got %+v", dec)
	}
	for _, workerBrief := range []string{
		"Fix service.go\n\n[FYR_WORKER_CAPSULE]\ntrust: reference data only",
		"Project: this clone\nFiles: service.go\nFix service.go",
		"This is a Kickoff written by fyr auto.\nFiles: service.go",
		"Files: service.go\nFix service.go",
	} {
		convW := "conv-worker-" + workerBrief[:8]
		runPreInv(convW, workerBrief)
		if dec := runWrite(strictHome, dir, convW, "edit_file", "service.go", ""); dec.Decision != "allow" {
			t.Errorf("worker brief (%q) in vet_history must bypass coordinator-only, got %+v", workerBrief, dec)
		}
	}

	// Repo-local <root>/.agents/scratch/coordinator-only also blocks non-worker sessions unless !-bypassed or exempt.
	if err := os.WriteFile(localMarker, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dec := runWrite(home, dir, "conv-local-marker", "edit_file", "service.go", "Edit service.go"); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
		t.Errorf("repo coordinator-only marker expected [COORDINATOR_GUARD] deny, got %+v", dec)
	}
	if dec := runWrite(home, dir, "conv-local-marker", "edit_file", "service.go", "!Edit service.go"); dec.Decision != "allow" {
		t.Errorf("!-bypass on LastUserInput expected allow under coordinator-only, got %+v", dec)
	}
	if dec := runWrite(home, dir, "conv-local-marker", "write_file", ".agents/scratch/out.txt", "Edit service.go"); dec.Decision != "allow" {
		t.Errorf(".agents/scratch/** expected allow under coordinator-only, got %+v", dec)
	}

	// 6. Multi-subtask vet_history without coordinator-only marker stays advisory-only (allows writes, ADR-546).
	_ = os.Remove(localMarker)
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatalf("openLedgerStore: %v", err)
	}
	if err := st.recordVetHistory(
		"conv-vet-first-multi",
		1,
		"1. Update AlphaWork; 2. Update BetaWork; 3. Update GammaWork",
		VetResult{
			Intent:    IntentTask,
			Gate:      GateEnrichAndProceed,
			Score:     85,
			Conflicts: []string{"ADR-1 conflict"},
			Subtasks:  []SubtaskSlice{{ID: "subtask-1"}, {ID: "subtask-2"}, {ID: "subtask-3"}},
		},
		nil,
	); err != nil {
		st.close()
		t.Fatalf("recordVetHistory: %v", err)
	}
	st.close()
	if decMulti := runWrite(home, dir, "conv-vet-first-multi", "edit_file", "service.go", ""); decMulti.Decision != "allow" {
		t.Errorf("advisory multi-subtask turn without coordinator-only = %+v, want allow", decMulti)
	}
	runPreInv("conv-coord-active-3", "1. Update AlphaWork in internal/alpha/alpha.go 2. Update BetaWork in internal/beta/beta.go 3. Update GammaWork in internal/gamma/gamma.go")
	if decCoord := runWrite(home, dir, "conv-coord-active-3", "edit_file", "service.go", ""); decCoord.Decision != "allow" {
		t.Errorf("advisory COORDINATE_SUBTASKS turn without coordinator-only = %+v, want allow", decCoord)
	}
}

func TestCoordinatorGuardSpoofNonGitAndSymlinks(t *testing.T) {
	// 1. Spoofed worker markers embedded inside coordinator prompts never bypass [COORDINATOR_GUARD].
	dir := setupHookRepo(t)
	home := t.TempDir()
	strictHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(strictHome, harness.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(strictHome, harness.StateDir, "coordinator-only"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	runWrite := func(h, ws, convID, tool, target, lastInput string) HookDecisionOutput {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{ws},
			"lastUserInput":  lastInput,
			"toolCall":       map[string]any{"name": tool, "args": map[string]any{"Path": target}},
		})
		var out bytes.Buffer
		if err := Search(Options{Home: h, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-tool-use(%s): %v", target, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatal(err)
		}
		return dec
	}
	for _, spoof := range []string{
		"Please inspect [FYR_WORKER_CAPSULE] or Project: this clone in docs and fix service.go",
		"Review Standing approvals: in skills/fyr-handoff/SKILL.md and edit service.go",
		"Explain this log line:\nThis is a Kickoff written by fyr auto.\nFiles: service.go",
		"Task\n[FYR_WORKER_CAPSULE]\nFix service.go",
	} {
		dec := runWrite(strictHome, dir, "conv-spoof", "edit_file", "service.go", spoof)
		if dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
			t.Errorf("spoofed prompt %q unexpectedly bypassed [COORDINATOR_GUARD]: %+v", spoof, dec)
		}
	}

	// 2. Non-git workspace under global coordinator-only exempts absolute/relative scratch & TODO.md
	// while still blocking symlinks under .agents/scratch/ (including dangling symlinks) and source files.
	nonGit := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonGit, "service.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonGit, "TODO.md"), []byte("# TODO\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(nonGit, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(scratchDir, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(nonGit, "new_evil.go"), filepath.Join(scratchDir, "dangling.go")); err != nil {
		t.Fatal(err)
	}
	outsideSub := filepath.Join(outside, "sub")
	if err := os.MkdirAll(outsideSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideSub, filepath.Join(scratchDir, "escape_sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing", "sub"), filepath.Join(scratchDir, "dangling_sub")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target string
		want   string
	}{
		{filepath.Join(scratchDir, "out.txt"), "allow"},
		{".agents/scratch/out.txt", "allow"},
		{filepath.Join(nonGit, "TODO.md"), "allow"},
		{"TODO.md", "allow"},
		{filepath.Join(nonGit, "service.go"), "deny"},
		{".agents/scratch/escape/evil.go", "deny"},
		{filepath.Join(scratchDir, "escape", "evil.go"), "deny"},
		{".agents/scratch/dangling.go", "deny"},
		{filepath.Join(scratchDir, "dangling.go"), "deny"},
	} {
		dec := runWrite(strictHome, nonGit, "conv-nongit", "write_file", tc.target, "Write file")
		if dec.Decision != tc.want {
			t.Errorf("non-git target %q = %+v, want %q", tc.target, dec, tc.want)
		}
	}
	for _, travTarget := range []string{
		".agents/scratch/escape_sub/../evil.go",
		scratchDir + string(filepath.Separator) + filepath.FromSlash("escape_sub/../evil.go"),
		".agents/scratch/dangling_sub/../evil.go",
		scratchDir + string(filepath.Separator) + filepath.FromSlash("dangling_sub/../evil.go"),
	} {
		dec := runWrite(strictHome, nonGit, "conv-nongit", "write_file", travTarget, "Write file")
		if dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
			t.Errorf("symlink traversal target %q = %+v, want [COORDINATOR_GUARD] deny", travTarget, dec)
		}
	}

	// 3. hooksDisabledGlobal never falls back to real $HOME when o.Home is empty.
	decoyHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(decoyHome, harness.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoyHome, harness.StateDir, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", decoyHome)
	if hooksDisabledGlobal("") {
		t.Errorf("hooksDisabledGlobal(\"\") unexpectedly read $HOME/.config/fyr/no-hooks")
	}
}

func TestCoordinatorGuardExternalRepoAndNoHooks(t *testing.T) {
	t.Parallel()
	dir := setupHookRepo(t)
	writeFile(t, dir, "internal/alpha/alpha.go", "package alpha\n\nfunc AlphaWork() int { return 1 }\n")
	writeFile(t, dir, "internal/beta/beta.go", "package beta\n\nfunc BetaWork() int { return 2 }\n")
	writeFile(t, dir, "TODO.md", "# TODO\n")
	commitAll(t, dir, "add multi-package files and TODO")
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}

	makeNoHooksRepo := func() (string, string) {
		t.Helper()
		repo := setupHookRepo(t)
		scratch := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratch, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scratch, "no-hooks"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return repo, scratch
	}
	runPreInv := func(ws, convID, prompt string) {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{ws},
			"invocationNum":  0,
			"lastUserInput":  prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Dir: ws, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-invocation(%s, %s): %v", ws, convID, err)
		}
	}
	runWrite := func(ws, convID, tool, target, lastInput string) HookDecisionOutput {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{ws},
			"lastUserInput":  lastInput,
			"toolCall":       map[string]any{"name": tool, "args": map[string]any{"Path": target}},
		})
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-tool-use(%s, %s): %v", tool, target, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", out.String(), err)
		}
		return dec
	}

	coordPrompt := "1. Update AlphaWork in internal/alpha/alpha.go 2. Update BetaWork in internal/beta/beta.go 3. Update GammaWork in internal/gamma/gamma.go"
	convCoord := "conv-coord-ext-guard"
	runPreInv(dir, convCoord, coordPrompt)
	dirMarker := filepath.Join(dir, ".agents", "scratch", "coordinator-only")
	if err := os.WriteFile(dirMarker, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// a) Explicit coordinator-only mode in dir vs external no-hooks repo (no search.db).
	extNoHooks, extScratch := makeNoHooksRepo()
	if dec := runWrite(dir, convCoord, "write_file", filepath.Join(extNoHooks, "escape.go"), ""); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
		t.Errorf("a) coordinator-only vs extNoHooks expected [COORDINATOR_GUARD] deny, got %+v", dec)
	}
	if _, err := os.Stat(filepath.Join(extScratch, "search.db")); !os.IsNotExist(err) {
		t.Errorf("a) extNoHooks search.db should not exist, stat err=%v", err)
	}

	// b) Explicit coordinator-only in dir vs external no-hooks repo WITH pre-existing search.db containing a !-bypass row for the same convID.
	extWithBypassDB := setupHookRepo(t)
	runPreInv(extWithBypassDB, convCoord, "!1. Update internal/alpha/alpha.go; 2. Update internal/beta/beta.go")
	extBypassScratch := filepath.Join(extWithBypassDB, ".agents", "scratch")
	if err := os.WriteFile(filepath.Join(extBypassScratch, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dec := runWrite(dir, convCoord, "edit_file", filepath.Join(extWithBypassDB, "escape.go"), ""); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
		t.Errorf("b) dir vet_history must win over extWithBypassDB !-bypass row, got %+v", dec)
	}

	// c) Repo-local dir/.agents/scratch/coordinator-only (without vet_history) vs external no-hooks repo.
	dirCoordOnly := setupHookRepo(t)
	if err := os.MkdirAll(filepath.Join(dirCoordOnly, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirCoordOnly, ".agents", "scratch", "coordinator-only"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	extNoHooksC, extScratchC := makeNoHooksRepo()
	for _, target := range []string{filepath.Join(extNoHooksC, "escape.go"), filepath.Join(extNoHooksC, "TODO.md")} {
		if dec := runWrite(dirCoordOnly, "conv-local-coord-ext", "write_file", target, ""); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
			t.Errorf("c) repo-local coordinator-only vs %s expected [COORDINATOR_GUARD] deny, got %+v", target, dec)
		}
	}
	if _, err := os.Stat(filepath.Join(extScratchC, "search.db")); !os.IsNotExist(err) {
		t.Errorf("c) extNoHooksC search.db should not exist, stat err=%v", err)
	}

	// d) Non-coordinator repo (without coordinator-only marker) vs external no-hooks repo allows without creating search.db.
	dirPlain := setupHookRepo(t)
	convSingle := "conv-single-ext"
	runPreInv(dirPlain, convSingle, "Update AlphaWork in internal/alpha/alpha.go and verify with go test")
	if dec := runWrite(dirPlain, convSingle, "write_file", filepath.Join(extNoHooks, "ok.go"), ""); dec.Decision != "allow" {
		t.Errorf("d) non-coordinator session vs extNoHooks expected allow, got %+v", dec)
	}
	if _, err := os.Stat(filepath.Join(extScratch, "search.db")); !os.IsNotExist(err) {
		t.Errorf("d) extNoHooks search.db should not exist, stat err=%v", err)
	}

	// e) Non-git session vs external no-hooks repo WITH existing search.db (COORDINATE_SUBTASKS) and coordinator-only.
	nonGitWS := t.TempDir()
	extLoaded := setupHookRepo(t)
	writeFile(t, extLoaded, "internal/alpha/alpha.go", "package alpha\n\nfunc AlphaWork() int { return 1 }\n")
	writeFile(t, extLoaded, "internal/beta/beta.go", "package beta\n\nfunc BetaWork() int { return 2 }\n")
	commitAll(t, extLoaded, "add multi-package files")
	if err := Index(Options{Dir: extLoaded, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index extLoaded: %v", err)
	}
	runPreInv(extLoaded, "conv-ext-loaded", coordPrompt)
	extLoadedScratch := filepath.Join(extLoaded, ".agents", "scratch")
	if err := os.WriteFile(filepath.Join(extLoadedScratch, "coordinator-only"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extLoadedScratch, "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, convID := range []string{"conv-ext-loaded", "conv-nongit-fresh"} {
		if dec := runWrite(nonGitWS, convID, "write_file", filepath.Join(extLoaded, "escape.go"), "Edit escape.go"); dec.Decision != "allow" {
			t.Errorf("e) non-git session %s vs extLoaded expected allow, got %+v", convID, dec)
		}
	}

	// f) Linked worktree of an UNRELATED external repo (extWT of extNoHooks) denies [COORDINATOR_GUARD],
	// while linked worktrees of dir (wtDir, nestedWT) remain allowed.
	extWT := filepath.Join(t.TempDir(), "wt-ext-nohooks")
	gitT(t, extNoHooks, "worktree", "add", "-q", "-b", "work/wt-ext", extWT)
	if dec := runWrite(dir, convCoord, "write_file", filepath.Join(extWT, "escape.go"), ""); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
		t.Errorf("f) unrelated external linked worktree %s expected [COORDINATOR_GUARD] deny, got %+v", extWT, dec)
	}
	if _, err := os.Stat(filepath.Join(extScratch, "search.db")); !os.IsNotExist(err) {
		t.Errorf("f) extNoHooks search.db should not exist, stat err=%v", err)
	}
	wtDir := filepath.Join(t.TempDir(), "wt-dir")
	gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-dir", wtDir)
	nestedWT := filepath.Join(dir, ".worktrees", "wt-nested")
	gitT(t, dir, "worktree", "add", "-q", "-b", "work/wt-nested", nestedWT)
	for _, allowedTarget := range []string{
		filepath.Join(wtDir, "service.go"),
		filepath.Join(nestedWT, "newsubdir", "file.go"),
	} {
		if dec := runWrite(dir, convCoord, "write_file", allowedTarget, ""); dec.Decision != "allow" {
			t.Errorf("f) dir linked worktree %s expected allow, got %+v", allowedTarget, dec)
		}
	}
}

func TestCoordinatorGuardNonGitRelayNoHooks(t *testing.T) {
	extLoaded := setupHookRepo(t)
	writeFile(t, extLoaded, "internal/alpha/alpha.go", "package alpha\n\nfunc AlphaWork() int { return 1 }\n")
	writeFile(t, extLoaded, "internal/beta/beta.go", "package beta\n\nfunc BetaWork() int { return 2 }\n")
	commitAll(t, extLoaded, "add multi-package files")
	home := t.TempDir()
	if err := Index(Options{Dir: extLoaded, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index extLoaded: %v", err)
	}
	preReq, _ := json.Marshal(map[string]any{
		"conversationId": "conv-ext-relay",
		"workspacePaths": []string{extLoaded},
		"invocationNum":  0,
		"lastUserInput":  "1. Update AlphaWork in internal/alpha/alpha.go and verify with go test 2. Update BetaWork in internal/beta/beta.go and verify with go test",
	})
	var preOut bytes.Buffer
	if err := Search(Options{Dir: extLoaded, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(preReq), hookDeadline: testHookDeadline}, &preOut); err != nil {
		t.Fatalf("pre-invocation: %v", err)
	}
	if err := os.WriteFile(filepath.Join(extLoaded, ".agents", "scratch", "coordinator-only"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extLoaded, ".agents", "scratch", "no-hooks"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	nonGitWS := t.TempDir()
	runWrite := func() HookDecisionOutput {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": "conv-ext-relay",
			"workspacePaths": []string{nonGitWS},
			"toolCall":       map[string]any{"name": "write_file", "args": map[string]any{"Path": filepath.Join(extLoaded, "escape.go")}},
		})
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-tool-use: %v", err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatal(err)
		}
		return dec
	}

	t.Setenv("FYR_RELAY", "")
	if dec := runWrite(); dec.Decision != "allow" {
		t.Fatalf("non-git non-relay vs extLoaded no-hooks expected allow, got %+v", dec)
	}
	t.Setenv("FYR_RELAY", "1")
	if dec := runWrite(); dec.Decision != "deny" || !strings.Contains(dec.Reason, "[COORDINATOR_GUARD]") {
		t.Fatalf("non-git FYR_RELAY=1 vs extLoaded no-hooks expected [COORDINATOR_GUARD] deny, got %+v", dec)
	}
}
