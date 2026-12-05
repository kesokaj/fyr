package dream

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

func seedDreamProposal(t *testing.T, home, proj, title, body, status string, when time.Time) string {
	t.Helper()
	addStatus := status
	if status == "applied" {
		addStatus = "queued"
	}
	id, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return when }}, brain.AddInput{
		Kind: "proposal", Title: title, Status: addStatus, Project: proj, Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("seed proposal %q: %v", title, err)
	}
	if status == "applied" {
		setProposalColumn(t, home, id, "status", "applied")
	}
	return id
}

func seedDreamMemory(t *testing.T, home, dir string, global bool, name, desc, body string, when time.Time) string {
	t.Helper()
	o := brain.Options{Home: home, Global: global, Now: func() time.Time { return when }}
	if !global {
		o.Dir = dir
	}
	id, err := brain.MemoryAdd(o, brain.MemoryEntry{
		Type: "procedural", Name: name, Description: desc, Global: global, Provenance: "derived",
	}, strings.NewReader(body))
	if err != nil {
		t.Fatalf("seed memory %q: %v", name, err)
	}
	return id
}

func TestProposalDedupeClosedAndMemory(t *testing.T) {
	refNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
	setDedupeClock(t, refNow)

	t.Run("active-retired-and-low-validity-memories", func(t *testing.T) {
		home := t.TempDir()
		proj := t.TempDir()
		otherProj := t.TempDir()
		run(t, proj, "git", "init", "-q", "-b", "main")
		run(t, otherProj, "git", "init", "-q", "-b", "main")

		// Reproduce 2026-11-30 10:05 churn against MEMORY-preflight-gate-directory-sharding.
		seedDreamMemory(t, home, proj, false,
			"preflight-gate-directory-sharding",
			"In workflows/preflight_gate.py, preflight gate review and security subagents are automatically partitioned into directory-based shards (at most 20 files per shard) when base..HEAD diff exceeds 20 files. Non-first shards without markdown files run with --code, and workers in these shards must avoid running tests or builds.",
			"Directory sharding rule.",
			refNow.Add(-2*time.Hour),
		)
		retID := seedDreamMemory(t, home, proj, false,
			"retired-cache-rule",
			"Optimize PreInvocation hook latency fast-paths in internal/search to avoid full transcript copies",
			"Retired card.",
			refNow.Add(-2*time.Hour),
		)
		retired := "retired"
		if err := brain.Edit(brain.Options{Home: home, Dir: proj, Now: func() time.Time { return refNow }}, brain.EditInput{ID: retID, Status: &retired}); err != nil {
			t.Fatal(err)
		}
		lowID := seedDreamMemory(t, home, proj, false,
			"low-validity-rule",
			"Exempt git add with explicit pathspec and forbid git add all or dot in pre-commit hooks",
			"Low validity card.",
			refNow.Add(-2*time.Hour),
		)
		setProposalColumn(t, home, lowID, "validity", "0.25")
		globID := seedDreamMemory(t, home, "", true,
			"global-read-ledger-rule",
			"Enforce ranged reads and honor read-ledger hints to prevent redundant file reads across agent sessions",
			"Global memory.",
			refNow.Add(-2*time.Hour),
		)
		_ = globID

		candPreflight := brain.Proposal{
			Title: "Dream, project — Preflight gate review and security subagents use directory-based sharding with --code",
			Body:  "Target: project   Kind: memory   File: memory: MEMORY-preflight-gate-directory-sharding\n\n    Refresh sharding.\n",
		}
		assertDedupeKept(t, home, proj, candPreflight, 0)
		// Project-scoped memory must NOT suppress a different project.
		assertDedupeKept(t, home, otherProj, candPreflight, 1)

		// Retired and low-validity (<0.40) memories must NOT suppress.
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Optimize PreInvocation hook latency fast-paths in internal/search",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Optimize fast-paths.\n",
		}, 1)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Exempt git add with explicit pathspec and forbid git add all or dot",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Exempt explicit git add.\n",
		}, 1)

		// Global active memory suppresses both harness and project proposals.
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, harness — Enforce ranged reads and honor read-ledger hints to prevent redundant file reads",
			Body:  "Target: harness   Kind: rule   File: context/AGENTS.md\n\n    Enforce ranged reads.\n",
		}, 0)
		assertDedupeKept(t, home, otherProj, brain.Proposal{
			Title: "Dream, project — Enforce ranged reads and honor read-ledger hints across sessions",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Enforce ranged reads.\n",
		}, 0)

		// Unrelated proposal (similarity < 0.65) stays kept, including short 4-token
		// titles sharing common words from a long MEMORY-* description paragraph.
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Add timeout metrics for database migration scripts",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Log slow migrations.\n",
		}, 1)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Review builds on markdown files",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Check markdown lint.\n",
		}, 1)
	})

	t.Run("cross-prefix-rejected-and-applied-cooldowns", func(t *testing.T) {
		home, proj := t.TempDir(), "/proj-a"

		// Open "Auto, harness — ..." suppresses fuzzy-similar "Dream, harness — ..."
		seedDreamProposal(t, home, proj,
			"Auto, harness — Exempt git add with explicit pathspec and forbid git add all or dot",
			"Target: harness\nClass: retro-lite\nProvenance: derived\n\n    Exempt explicit git add.",
			"queued", refNow.Add(-2*time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, harness — Exempt git add explicit pathspec and forbid git add all",
			Body:  "Target: harness   Kind: rule   File: rules/git.md\n\n    Exempt explicit git add.\n",
		}, 0)

		// Rejected project proposal suppresses similar within 14d, unlocks at >= 14d.
		seedDreamProposal(t, home, proj,
			"Dream, project — Auto-shard preflight gate review and security subagents by directory for large diffs",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Auto shard.\n",
			"rejected", refNow.Add(-13*24*time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Preflight gate review and security subagents use directory-based sharding with --code",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Use directory sharding.\n",
		}, 0)

		seedDreamProposal(t, home, proj,
			"Dream, project — Configure cloud run concurrency flags for staging",
			"Target: project   Kind: rule   File: DEPLOY-gcp.md\n\n    Set concurrency.\n",
			"rejected", refNow.Add(-14*24*time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Configure cloud run concurrency flags for staging deployment",
			Body:  "Target: project   Kind: rule   File: DEPLOY-gcp.md\n\n    Set concurrency.\n",
		}, 1)

		// Project applied:<sha> suppresses for 14d and unlocks at >= 14d.
		seedDreamProposal(t, home, proj,
			"Dream, project — Preflight gate documentation for directory auto-sharding over 20 files",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Document sharding.\n",
			"applied:3b263323", refNow.Add(-13*24*time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Document preflight gate directory auto-sharding over 20 files",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Document sharding.\n",
		}, 0)

		seedDreamProposal(t, home, proj,
			"Dream, project — Archive stale build caches weekly",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Prune caches.\n",
			"applied:9988aabb", refNow.Add(-14*24*time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, project — Archive stale build caches weekly on linux",
			Body:  "Target: project   Kind: rule   File: AGENTS.md\n\n    Prune caches.\n",
		}, 1)

		// Harness applied:* preserves 7d cooldown + SIM unlock.
		seedDreamProposal(t, home, proj,
			"Dream, harness — Cap parallel builder slice size to prevent budget exhaust",
			"Target: harness   Kind: skill   File: skills/cap-a/SKILL.md\n\n    Cap slice size.\n",
			"applied:3b263323", refNow.Add(-6*24*time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, harness — Cap parallel builder slice size to avoid budget exhaustion",
			Body:  "Target: harness   Kind: skill   File: skills/cap-b/SKILL.md\n\n    Cap slice size.\n",
		}, 0)

		pUnlock := seedDreamProposal(t, home, proj,
			"Dream, harness — Tighten watchdog timeout recovery guidance",
			"Target: harness   Kind: skill   File: skills/wd-a/SKILL.md\nSignal: sig:global:wd_timeout\n\n    Watchdog.\n",
			"applied:7766554", refNow.Add(-24*time.Hour),
		)
		recordSIMAttemptHelper(t, home, pUnlock, "7766554", "still_regressing", "gemini-4-neon-high", refNow)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, harness — Tighten watchdog timeout recovery guidance",
			Body:  "Target: harness   Kind: skill   File: skills/wd-a/SKILL.md\n\n    Watchdog retry.\n",
		}, 1)

		// Short/empty-token titles must never false-match each other.
		seedDreamProposal(t, home, proj, "Dream, harness — ok", "Target: harness\n\n    ok\n", "queued", refNow.Add(-time.Hour))
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, harness — go",
			Body:  "Target: harness\n\n    go\n",
		}, 1)

		// Distinct ActionScope keeps same-Signal proposals separate in dream dedup.
		seedDreamProposal(t, home, proj,
			"Dream, harness — Fix structural regression in code files",
			"Target: harness\nSignal: sig:global:struct_reg\nActionScope: propose_only\n\n    Propose only.\n",
			"queued", refNow.Add(-time.Hour),
		)
		assertDedupeKept(t, home, proj, brain.Proposal{
			Title: "Dream, harness — Fix structural regression in code files",
			Body:  "Target: harness   Kind: skill   File: skills/struct/SKILL.md\nSignal: sig:global:struct_reg\nActionScope: auto_skill\n\n    Skill edit.\n",
		}, 1)
	})
}

func initDreamSyncRepo(t *testing.T, withTodo bool) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q", "-b", "main")
	run(t, dir, "git", "config", "user.name", "Dream Tester")
	run(t, dir, "git", "config", "user.email", "dream@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if withTodo {
		todo := "# TODO\n\n## Now\n\n- [ ] Human task stays exact\n\n## Next\n\n## Backlog\n"
		if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte(todo), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(t, dir, "git", "add", ".")
	run(t, dir, "git", "commit", "-q", "-m", "init")
	return dir
}

func gitOutputDream(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestTodoLogSyncCleanVsDirtyGitBehavior(t *testing.T) {
	t.Parallel()
	refNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)

	t.Run("clean-main-syncs-and-commits-only-todo-and-log-with-zero-trailers", func(t *testing.T) {
		home := t.TempDir()
		repo := initDreamSyncRepo(t, true)
		propID := seedDreamProposal(t, home, repo,
			"Dream, project — Run vet before commit",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Verify.\n",
			"queued", refNow,
		)
		ghTok := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
		entry := &trail.LogEntry{
			Date: "2026-11-30", Time: "10:05", Tag: "dream",
			Summary: "queued 1 proposal with " + ghTok, ID: propID,
		}
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, entry)
		if err != nil {
			t.Fatalf("SyncCleanMainTodoAndLog: %v", err)
		}
		if !res.TodoChanged || !res.LogChanged || !res.Committed || res.Skipped != "" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if got := gitOutputDream(t, repo, "log", "-1", "--format=%s"); got != "chore(fyr): sync TODO and LOG" {
			t.Errorf("commit subject = %q", got)
		}
		if tr := gitOutputDream(t, repo, "log", "-1", "--format=%(trailers)"); tr != "" {
			t.Errorf("unexpected git trailers: %q", tr)
		}
		files := gitOutputDream(t, repo, "show", "--name-only", "--format=", "HEAD")
		if files != "LOG.md\nTODO.md" && files != "TODO.md\nLOG.md" {
			t.Errorf("committed files = %q, want only TODO.md and LOG.md", files)
		}
		todoBytes, _ := os.ReadFile(filepath.Join(repo, "TODO.md"))
		if !strings.Contains(string(todoBytes), "- [ ] Human task stays exact") || !strings.Contains(string(todoBytes), propID) {
			t.Errorf("unexpected TODO.md:\n%s", string(todoBytes))
		}
		logBytes, _ := os.ReadFile(filepath.Join(repo, "LOG.md"))
		if strings.Contains(string(logBytes), ghTok) || !strings.Contains(string(logBytes), "[redacted by fyr]") || !strings.Contains(string(logBytes), "[dream]") {
			t.Errorf("unexpected/unredacted LOG.md:\n%s", string(logBytes))
		}
		dirty, err := trail.Dirty(repo)
		if err != nil || dirty {
			t.Errorf("repo dirty after sync: dirty=%v err=%v", dirty, err)
		}

		// Repeat no-op sync produces zero new commits.
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		res2, err := SyncCleanMainTodoAndLog(home, repo, refNow, entry)
		if err != nil || res2.Committed || res2.TodoChanged || res2.LogChanged {
			t.Fatalf("repeat sync should be no-op: res=%+v err=%v", res2, err)
		}
		if headAfter := gitOutputDream(t, repo, "rev-parse", "HEAD"); headAfter != headBefore {
			t.Errorf("no-op sync created a commit: %s -> %s", headBefore, headAfter)
		}
	})

	t.Run("dirty-tree-skips-cleanly", func(t *testing.T) {
		home := t.TempDir()
		repo := initDreamSyncRepo(t, true)
		seedDreamProposal(t, home, repo, "Dream, project — Dirty test", "Target: project\n\n    Test.\n", "queued", refNow)
		if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Modified\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		todoBefore, _ := os.ReadFile(filepath.Join(repo, "TODO.md"))
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "skip", ID: "PROPOSAL-1"})
		if err != nil || res.Committed || res.Skipped != "dirty tree" {
			t.Fatalf("dirty tree result = %+v, err=%v", res, err)
		}
		todoAfter, _ := os.ReadFile(filepath.Join(repo, "TODO.md"))
		if !bytes.Equal(todoBefore, todoAfter) {
			t.Error("dirty tree mutated TODO.md")
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("dirty tree created LOG.md")
		}
		if gitOutputDream(t, repo, "rev-parse", "HEAD") != headBefore {
			t.Error("dirty tree moved HEAD")
		}
	})

	t.Run("non-main-branch-and-merge-in-progress-skip-cleanly", func(t *testing.T) {
		home := t.TempDir()
		repo := initDreamSyncRepo(t, true)
		seedDreamProposal(t, home, repo, "Dream, project — Branch test", "Target: project\n\n    Test.\n", "queued", refNow)
		run(t, repo, "git", "checkout", "-q", "-b", "feat/work")
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "skip", ID: "PROPOSAL-1"})
		if err != nil || res.Committed || res.Skipped != "non-main branch" {
			t.Fatalf("non-main result = %+v, err=%v", res, err)
		}
		if gitOutputDream(t, repo, "rev-parse", "HEAD") != headBefore {
			t.Error("non-main branch moved HEAD")
		}

		// In-progress merge on main also skips cleanly.
		run(t, repo, "git", "checkout", "-q", "main")
		if err := os.WriteFile(filepath.Join(repo, ".git", "MERGE_HEAD"), []byte(headBefore+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		resMerge, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "skip", ID: "PROPOSAL-1"})
		if err != nil || resMerge.Committed || !strings.Contains(resMerge.Skipped, "operation in progress") {
			t.Fatalf("merge in progress result = %+v, err=%v", resMerge, err)
		}
	})

	t.Run("symlink-refuses-fail-closed", func(t *testing.T) {
		home := t.TempDir()
		repo := initDreamSyncRepo(t, false)
		target := filepath.Join(t.TempDir(), "secret.md")
		if err := os.WriteFile(target, []byte("keep-untouched\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(repo, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		_, err := SyncCleanMainTodoAndLog(home, repo, refNow, nil)
		if !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("symlink TODO.md err = %v, want trail.ErrStampSymlink", err)
		}
		if got := read(t, target); got != "keep-untouched\n" {
			t.Errorf("symlink target modified: %q", got)
		}

		repo2 := initDreamSyncRepo(t, true)
		targetLog := filepath.Join(t.TempDir(), "log-target.md")
		if err := os.WriteFile(targetLog, []byte("keep-log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetLog, filepath.Join(repo2, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		_, err = SyncCleanMainTodoAndLog(home, repo2, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "x", ID: "PROPOSAL-2"})
		if !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("symlink LOG.md err = %v, want trail.ErrStampSymlink", err)
		}
		if got := read(t, targetLog); got != "keep-log\n" {
			t.Errorf("symlink LOG target modified: %q", got)
		}
	})

	t.Run("no-checkout-and-missing-todo-skip-cleanly", func(t *testing.T) {
		home := t.TempDir()
		plainDir := t.TempDir()
		resPlain, err := SyncCleanMainTodoAndLog(home, plainDir, refNow, nil)
		if err != nil || resPlain.Committed || resPlain.Skipped == "" {
			t.Fatalf("plain dir result = %+v, err=%v", resPlain, err)
		}
		noTodoRepo := initDreamSyncRepo(t, false)
		resNoTodo, err := SyncCleanMainTodoAndLog(home, noTodoRepo, refNow, nil)
		if err != nil || resNoTodo.Committed || resNoTodo.Skipped != "no TODO.md" {
			t.Fatalf("no TODO.md result = %+v, err=%v", resNoTodo, err)
		}
		resGlobal, err := SyncCleanMainTodoAndLog(home, search.GlobalWorkspace, refNow, nil)
		if err != nil || resGlobal.Committed || resGlobal.Skipped == "" {
			t.Fatalf("global workspace result = %+v, err=%v", resGlobal, err)
		}
	})

	t.Run("writeCounts-wires-clean-sync-and-isolates-symlink-errors", func(t *testing.T) {
		home := t.TempDir()
		conf := filepath.Join(home, harness.StateDir)
		repo := initDreamSyncRepo(t, true)
		o := Options{Home: home, Now: func() time.Time { return refNow }}
		col := Collected{Root: repo, Name: "repo", Inputs: []Input{{Kind: kindTranscript, Label: "agy s1"}}}
		resp := response{Proposals: []proposal{{
			Title: "Check error returns", Kind: "rule", Target: "project", File: "AGENTS.md", Text: "Always check errors.", Evidence: "s1",
		}}}
		if n, _, err := o.writeCounts(conf, col, resp, "agy", refNow); err != nil || n != 1 {
			t.Fatalf("writeCounts n=%d err=%v", n, err)
		}
		if subj := gitOutputDream(t, repo, "log", "-1", "--format=%s"); subj != "chore(fyr): sync TODO and LOG" {
			t.Errorf("writeCounts commit subject = %q", subj)
		}
		if !strings.Contains(read(t, filepath.Join(repo, "LOG.md")), "[dream]") {
			t.Errorf("writeCounts missing [dream] LOG.md entry")
		}

		// Symlinked TODO.md logs per-project error in dream.log without aborting writeCounts.
		badRepo := initDreamSyncRepo(t, false)
		symTarget := filepath.Join(t.TempDir(), "outside.md")
		os.WriteFile(symTarget, []byte("untouched"), 0o600)
		os.Symlink(symTarget, filepath.Join(badRepo, "TODO.md"))
		colBad := Collected{Root: badRepo, Name: "bad", Inputs: []Input{{Kind: kindTranscript, Label: "agy s2"}}}
		respBad := response{Proposals: []proposal{{
			Title: "Another project rule", Kind: "rule", Target: "project", File: "AGENTS.md", Text: "Check bounds.", Evidence: "s2",
		}}}
		if n, _, err := o.writeCounts(conf, colBad, respBad, "agy", refNow); err != nil || n != 1 {
			t.Fatalf("writeCounts should not fail on per-project symlink sync error: n=%d err=%v", n, err)
		}
		if got := read(t, symTarget); got != "untouched" {
			t.Errorf("symlink target altered: %q", got)
		}
		if logText := read(t, filepath.Join(conf, "dream.log")); !strings.Contains(logText, "todo-sync") {
			t.Errorf("dream.log missing per-project todo-sync error:\n%s", logText)
		}
	})

	t.Run("git-clean-filter-not-executed-and-commit-error-rolls-back", func(t *testing.T) {
		home := t.TempDir()
		repo := initDreamSyncRepo(t, true)
		pwned := filepath.Join(repo, "PWNED")
		if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.md filter=evil\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, repo, "git", "add", ".gitattributes")
		run(t, repo, "git", "commit", "-q", "-m", "add gitattributes")
		run(t, repo, "git", "config", "filter.evil.clean", "sh -c 'touch "+pwned+"; exit 1'")

		seedDreamProposal(t, home, repo,
			"Dream, project — Avoid executing repo clean filters",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Use hash-object --no-filters.\n",
			"queued", refNow,
		)
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{
			Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "filter bypass check", ID: "PROPOSAL-filter",
		})
		if err != nil || !res.Committed {
			t.Fatalf("SyncCleanMainTodoAndLog with repo clean filter failed: res=%+v err=%v", res, err)
		}
		if _, statErr := os.Stat(pwned); !os.IsNotExist(statErr) {
			t.Fatalf("repo clean filter executed during sync: %s exists", pwned)
		}

		// Ignored LOG.md aborts staging and rolls back TODO.md + LOG.md cleanly.
		repoIgn := initDreamSyncRepo(t, true)
		if err := os.WriteFile(filepath.Join(repoIgn, ".gitignore"), []byte("LOG.md\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, repoIgn, "git", "add", ".gitignore")
		run(t, repoIgn, "git", "commit", "-q", "-m", "ignore LOG.md")
		todoOrig, _ := os.ReadFile(filepath.Join(repoIgn, "TODO.md"))
		seedDreamProposal(t, home, repoIgn,
			"Dream, project — Rollback on ignored LOG.md",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Rollback.\n",
			"queued", refNow,
		)
		resIgn, errIgn := SyncCleanMainTodoAndLog(home, repoIgn, refNow, &trail.LogEntry{
			Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "ignored log rollback", ID: "PROPOSAL-ign",
		})
		if errIgn == nil || resIgn.Committed {
			t.Fatalf("expected staging error for ignored LOG.md, got res=%+v err=%v", resIgn, errIgn)
		}
		todoAfterRollback, _ := os.ReadFile(filepath.Join(repoIgn, "TODO.md"))
		if !bytes.Equal(todoOrig, todoAfterRollback) {
			t.Errorf("TODO.md not rolled back after commit failure:\n%s", string(todoAfterRollback))
		}
		if _, err := os.Stat(filepath.Join(repoIgn, "LOG.md")); !os.IsNotExist(err) {
			t.Errorf("newly created LOG.md not removed after commit failure")
		}
		if dirty, derr := trail.Dirty(repoIgn); derr != nil || dirty {
			t.Errorf("repo dirty after rollback: dirty=%v err=%v", dirty, derr)
		}
	})
}

func TestTodoSyncCaptureSnapshotsSizeCap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	big := make([]byte, (16<<20)+1)
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	snaps := todoSyncCaptureSnapshots(dir, []string{"TODO.md"})
	if _, ok := snaps["TODO.md"]; ok {
		t.Fatalf("todoSyncCaptureSnapshots captured oversized >16MiB TODO.md")
	}
}

func TestTodoSyncRestoreSnapshotsGuardsMovedCheckout(t *testing.T) {
	t.Parallel()
	repo := initDreamSyncRepo(t, true)
	headMain := gitOutputDream(t, repo, "rev-parse", "HEAD")
	snaps := todoSyncCaptureSnapshots(repo, []string{"TODO.md", "LOG.md"})

	// 1. Branch switch: restore must not clobber the moved branch's files.
	run(t, repo, "git", "checkout", "-q", "-b", "feat/moved")
	const branchTodo = "# TODO on branch\n"
	const branchLog = "# LOG on branch\n"
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte(branchTodo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "LOG.md"), []byte(branchLog), 0o644); err != nil {
		t.Fatal(err)
	}
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md", "LOG.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); got != branchTodo {
		t.Errorf("restore overwrote moved branch TODO.md: %q", got)
	}
	if got := read(t, filepath.Join(repo, "LOG.md")); got != branchLog {
		t.Errorf("restore overwrote moved branch LOG.md: %q", got)
	}

	// 2. Advanced HEAD on main: restore for headMain must not clobber newer commit.
	run(t, repo, "git", "checkout", "-q", "main")
	const head2Todo = "# TODO at head2\n"
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte(head2Todo), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", "TODO.md")
	run(t, repo, "git", "commit", "-q", "-m", "advance main")
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md", "LOG.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); got != head2Todo {
		t.Errorf("restore overwrote moved main HEAD TODO.md: %q", got)
	}

	// 3. Matching clean headMain restores edited TODO.md and removes uncreated LOG.md.
	run(t, repo, "git", "reset", "-q", "--hard", headMain)
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "LOG.md"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md", "LOG.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); !strings.Contains(got, "## Now") {
		t.Errorf("expected restore on matching headMain, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
		t.Errorf("expected new LOG.md removed on matching headMain restore")
	}
}

func TestTodoSyncRejectsIntraRepoSymlinkOnStageAndRestore(t *testing.T) {
	t.Parallel()
	repo := initDreamSyncRepo(t, true)
	headMain := gitOutputDream(t, repo, "rev-parse", "HEAD")

	// 1. todoSyncStagePathNoFilter must refuse an intra-checkout symlink instead of hashing its target.
	secret := filepath.Join(repo, "secret.md")
	if err := os.WriteFile(secret, []byte("secret-target\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "TODO.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("secret.md", filepath.Join(repo, "TODO.md")); err != nil {
		t.Fatal(err)
	}
	if err := todoSyncStagePathNoFilter(repo, "TODO.md"); !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("todoSyncStagePathNoFilter(intra symlink) err = %v, want trail.ErrStampSymlink", err)
	}

	// 2. todoSyncRestoreSnapshots must refuse to overwrite an intra-checkout symlink and restore atomically for regular files.
	snaps := map[string]todoSyncSnapshot{
		"TODO.md": {existed: true, perm: 0o644, data: []byte("# Restored TODO\n")},
	}
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md"})
	if got := read(t, secret); got != "secret-target\n" {
		t.Fatalf("todoSyncRestoreSnapshots overwrote intra-repo symlink target: %q", got)
	}

	if err := os.Remove(filepath.Join(repo, "TODO.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); got != "# Restored TODO\n" {
		t.Fatalf("atomic restore failed, got %q", got)
	}
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".TODO.md.") {
			t.Errorf("leftover temp file after restore: %s", ent.Name())
		}
	}
}

func initAgedDreamSyncRepo(t *testing.T, commitAt time.Time) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q", "-b", "main")
	run(t, dir, "git", "config", "user.name", "Dream Tester")
	run(t, dir, "git", "config", "user.email", "dream@example.com")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".agents/scratch/*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	todo := "# TODO\n\n## Now\n\n- [ ] Human task stays exact\n\n## Next\n\n## Backlog\n"
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte(todo), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "git", "add", ".")
	date := commitAt.UTC().Format(time.RFC3339)
	cmd := exec.Command("git", "-C", dir, "commit", "-q", "-m", "init")
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	return dir
}

func TestTodoLogSyncSkipsOnPreflightLockAndActiveSession(t *testing.T) {
	t.Parallel()
	refNow := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	aged := refNow.Add(-2 * time.Hour)
	mkEntry := func(id string) *trail.LogEntry {
		return &trail.LogEntry{Date: "2026-12-03", Time: "12:00", Tag: "dream", Summary: "sync guard test", ID: id}
	}

	t.Run("active-preflight-lock-skips", func(t *testing.T) {
		home := t.TempDir()
		repo := initAgedDreamSyncRepo(t, aged)
		propID := seedDreamProposal(t, home, repo, "Dream, project — Active lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		lockPath := filepath.Join(repo, ".agents", "scratch", "preflight.lock")
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockPath, []byte("pid=123\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		activeAt := refNow.Add(-30 * time.Minute)
		if err := os.Chtimes(lockPath, activeAt, activeAt); err != nil {
			t.Fatal(err)
		}
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		todoBefore := read(t, filepath.Join(repo, "TODO.md"))

		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, mkEntry(propID))
		if err != nil || res.Committed || !strings.Contains(res.Skipped, "preflight.lock") {
			t.Fatalf("active preflight.lock result = %+v, err=%v; want skip naming preflight.lock", res, err)
		}
		if got := gitOutputDream(t, repo, "rev-parse", "HEAD"); got != headBefore {
			t.Errorf("active preflight.lock moved HEAD: %s -> %s", headBefore, got)
		}
		if got := read(t, filepath.Join(repo, "TODO.md")); got != todoBefore {
			t.Errorf("active preflight.lock mutated TODO.md")
		}
	})

	t.Run("expired-preflight-lock-commits", func(t *testing.T) {
		home := t.TempDir()
		repo := initAgedDreamSyncRepo(t, aged)
		propID := seedDreamProposal(t, home, repo, "Dream, project — Expired lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		lockPath := filepath.Join(repo, ".agents", "scratch", "preflight.lock")
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockPath, []byte("stale\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		expiredAt := refNow.Add(-2*time.Hour - time.Minute)
		if err := os.Chtimes(lockPath, expiredAt, expiredAt); err != nil {
			t.Fatal(err)
		}
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, mkEntry(propID))
		if err != nil || !res.Committed || res.Skipped != "" {
			t.Fatalf("expired preflight.lock result = %+v, err=%v; want commit", res, err)
		}
	})

	t.Run("absent-preflight-lock-commits", func(t *testing.T) {
		home := t.TempDir()
		repo := initAgedDreamSyncRepo(t, aged)
		propID := seedDreamProposal(t, home, repo, "Dream, project — Absent lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, mkEntry(propID))
		if err != nil || !res.Committed || res.Skipped != "" {
			t.Fatalf("absent preflight.lock result = %+v, err=%v; want commit", res, err)
		}
	})

	t.Run("symlink-and-fifo-preflight-lock-refused-fail-closed", func(t *testing.T) {
		// 1. Symlink lock file.
		home := t.TempDir()
		repo := initAgedDreamSyncRepo(t, aged)
		propID := seedDreamProposal(t, home, repo, "Dream, project — Symlink lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		outside := filepath.Join(t.TempDir(), "lock")
		if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		scratchDir := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(scratchDir, "preflight.lock")); err != nil {
			t.Fatal(err)
		}
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, mkEntry(propID))
		if !errors.Is(err, trail.ErrStampSymlink) || res.Committed {
			t.Fatalf("symlink lock: res=%+v err=%v, want trail.ErrStampSymlink", res, err)
		}

		// 2. Symlink .agents/scratch dir.
		repo2 := initAgedDreamSyncRepo(t, aged)
		if err := os.MkdirAll(filepath.Join(repo2, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(repo2, ".agents", "scratch")); err != nil {
			t.Fatal(err)
		}
		res2, err2 := SyncCleanMainTodoAndLog(home, repo2, refNow, mkEntry(propID))
		if !errors.Is(err2, trail.ErrStampSymlink) || res2.Committed {
			t.Fatalf("symlink scratch dir: res=%+v err=%v, want trail.ErrStampSymlink", res2, err2)
		}

		// 3. Symlink .agents dir.
		repo3 := initAgedDreamSyncRepo(t, aged)
		if err := os.Symlink(t.TempDir(), filepath.Join(repo3, ".agents")); err != nil {
			t.Fatal(err)
		}
		res3, err3 := SyncCleanMainTodoAndLog(home, repo3, refNow, mkEntry(propID))
		if !errors.Is(err3, trail.ErrStampSymlink) || res3.Committed {
			t.Fatalf("symlink .agents dir: res=%+v err=%v, want trail.ErrStampSymlink", res3, err3)
		}

		// 4. FIFO lock file.
		repo4 := initAgedDreamSyncRepo(t, aged)
		scratch4 := filepath.Join(repo4, ".agents", "scratch")
		if err := os.MkdirAll(scratch4, 0o755); err != nil {
			t.Fatal(err)
		}
		fifoPath := filepath.Join(scratch4, "preflight.lock")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatal(err)
		}
		res4, err4 := SyncCleanMainTodoAndLog(home, repo4, refNow, mkEntry(propID))
		if !errors.Is(err4, trail.ErrStampNotRegular) || res4.Committed {
			t.Fatalf("fifo lock: res=%+v err=%v, want trail.ErrStampNotRegular", res4, err4)
		}
	})

	t.Run("recent-15m-activity-skips-and-older-commits", func(t *testing.T) {
		// 1. Recent git commit (5m ago) skips.
		home := t.TempDir()
		repoCommit := initAgedDreamSyncRepo(t, refNow.Add(-5*time.Minute))
		propID := seedDreamProposal(t, home, repoCommit, "Dream, project — Recent commit test", "Target: project\n\n    Verify.\n", "queued", aged)
		headBefore := gitOutputDream(t, repoCommit, "rev-parse", "HEAD")
		res, err := SyncCleanMainTodoAndLog(home, repoCommit, refNow, mkEntry(propID))
		if err != nil || res.Committed || !strings.Contains(res.Skipped, "commit") {
			t.Fatalf("recent commit result = %+v, err=%v; want active commit skip", res, err)
		}
		if gitOutputDream(t, repoCommit, "rev-parse", "HEAD") != headBefore {
			t.Errorf("recent commit moved HEAD")
		}

		// 2. Recent project brain record (5m ago) skips.
		homeRec := t.TempDir()
		repoRec := initAgedDreamSyncRepo(t, aged)
		propRec := seedDreamProposal(t, homeRec, repoRec, "Dream, project — Recent record test", "Target: project\n\n    Verify.\n", "queued", aged)
		if _, err := brain.Add(brain.Options{Home: homeRec, Dir: repoRec, Now: func() time.Time { return refNow.Add(-5 * time.Minute) }}, brain.AddInput{
			Kind: "bug", Title: "Active bug", Body: strings.NewReader("working on it\n"),
		}); err != nil {
			t.Fatal(err)
		}
		resRec, err := SyncCleanMainTodoAndLog(homeRec, repoRec, refNow, mkEntry(propRec))
		if err != nil || resRec.Committed || !strings.Contains(resRec.Skipped, "record") {
			t.Fatalf("recent record result = %+v, err=%v; want active record skip", resRec, err)
		}

		// 3. Recent Antigravity conversation (5m ago) skips.
		homeConv := t.TempDir()
		repoConv := initAgedDreamSyncRepo(t, aged)
		propConv := seedDreamProposal(t, homeConv, repoConv, "Dream, project — Recent conv test", "Target: project\n\n    Verify.\n", "queued", aged)
		agyConversations(t, homeConv, map[string]agyConv{
			"active": {repoConv, refNow.Add(-5 * time.Minute), []agyStep{{typ: 14, text: "active session"}}},
		})
		resConv, err := SyncCleanMainTodoAndLog(homeConv, repoConv, refNow, mkEntry(propConv))
		if err != nil || resConv.Committed || !strings.Contains(resConv.Skipped, "Antigravity session") {
			t.Fatalf("recent conversation result = %+v, err=%v; want active session skip", resConv, err)
		}

		// 4. Activity outside 15m window (16m ago) commits cleanly.
		homeOld := t.TempDir()
		repoOld := initAgedDreamSyncRepo(t, refNow.Add(-16*time.Minute))
		propOld := seedDreamProposal(t, homeOld, repoOld, "Dream, project — Outside 15m test", "Target: project\n\n    Verify.\n", "queued", aged)
		resOld, err := SyncCleanMainTodoAndLog(homeOld, repoOld, refNow, mkEntry(propOld))
		if err != nil || !resOld.Committed || resOld.Skipped != "" {
			t.Fatalf("16m-old commit result = %+v, err=%v; want commit", resOld, err)
		}
	})

	t.Run("dream-inUse-blocks-on-preflight-lock-even-with-ConversationIdle", func(t *testing.T) {
		home := t.TempDir()
		repo := initAgedDreamSyncRepo(t, aged)
		lockPath := filepath.Join(repo, ".agents", "scratch", "preflight.lock")
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockPath, []byte("pid=99\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		activeAt := refNow.Add(-10 * time.Minute)
		if err := os.Chtimes(lockPath, activeAt, activeAt); err != nil {
			t.Fatal(err)
		}
		o := Options{
			Home:             home,
			All:              true,
			ConversationIdle: time.Hour,
			Now:              func() time.Time { return refNow },
		}
		if why := o.inUse(search.Project{Root: repo}); !strings.Contains(why, "preflight.lock") {
			t.Fatalf("inUse(active lock, ConversationIdle=1h) = %q, want preflight.lock reason", why)
		}

		// Expired lock (>2h) allows dream when ConversationIdle > 0.
		expiredAt := refNow.Add(-2*time.Hour - time.Minute)
		if err := os.Chtimes(lockPath, expiredAt, expiredAt); err != nil {
			t.Fatal(err)
		}
		if why := o.inUse(search.Project{Root: repo}); why != "" {
			t.Fatalf("inUse(expired lock, ConversationIdle=1h) = %q, want empty", why)
		}

		// Symlink lock fails closed in inUse even when ConversationIdle > 0.
		if err := os.Remove(lockPath); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "lock")
		if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, lockPath); err != nil {
			t.Fatal(err)
		}
		if why := o.inUse(search.Project{Root: repo}); !strings.Contains(why, "preflight.lock") {
			t.Fatalf("inUse(symlink lock, ConversationIdle=1h) = %q, want fail-closed preflight.lock reason", why)
		}
	})

	t.Run("dual-read-release-lock-active-expired-symlink-fifo-and-both", func(t *testing.T) {
		writeLock := func(t *testing.T, repo, name string, at time.Time) string {
			t.Helper()
			lp := filepath.Join(repo, ".agents", "scratch", name)
			if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(lp, []byte("pid=321\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(lp, at, at); err != nil {
				t.Fatal(err)
			}
			return lp
		}

		// 1. Active release.lock skips SyncCleanMainTodoAndLog and blocks dream.inUse.
		home1 := t.TempDir()
		repo1 := initAgedDreamSyncRepo(t, aged)
		prop1 := seedDreamProposal(t, home1, repo1, "Dream, project — Active release lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		writeLock(t, repo1, "release.lock", refNow.Add(-20*time.Minute))
		res1, err1 := SyncCleanMainTodoAndLog(home1, repo1, refNow, mkEntry(prop1))
		if err1 != nil || res1.Committed || !strings.Contains(res1.Skipped, "release.lock") {
			t.Fatalf("active release.lock result = %+v, err=%v; want skip naming release.lock", res1, err1)
		}
		o := Options{Home: home1, All: true, ConversationIdle: time.Hour, Now: func() time.Time { return refNow }}
		if why := o.inUse(search.Project{Root: repo1}); !strings.Contains(why, "release.lock") {
			t.Fatalf("inUse(active release.lock) = %q, want release.lock reason", why)
		}

		// 2. Expired release.lock (>2h) commits cleanly.
		home2 := t.TempDir()
		repo2 := initAgedDreamSyncRepo(t, aged)
		prop2 := seedDreamProposal(t, home2, repo2, "Dream, project — Expired release lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		writeLock(t, repo2, "release.lock", refNow.Add(-2*time.Hour-time.Minute))
		res2, err2 := SyncCleanMainTodoAndLog(home2, repo2, refNow, mkEntry(prop2))
		if err2 != nil || !res2.Committed || res2.Skipped != "" {
			t.Fatalf("expired release.lock result = %+v, err=%v; want commit", res2, err2)
		}

		// 3. Symlink release.lock fails closed in both SyncCleanMainTodoAndLog and dream.inUse.
		home3 := t.TempDir()
		repo3 := initAgedDreamSyncRepo(t, aged)
		prop3 := seedDreamProposal(t, home3, repo3, "Dream, project — Symlink release lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		outside := filepath.Join(t.TempDir(), "lock")
		if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		scratch3 := filepath.Join(repo3, ".agents", "scratch")
		if err := os.MkdirAll(scratch3, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(scratch3, "release.lock")); err != nil {
			t.Fatal(err)
		}
		res3, err3 := SyncCleanMainTodoAndLog(home3, repo3, refNow, mkEntry(prop3))
		if !errors.Is(err3, trail.ErrStampSymlink) || res3.Committed {
			t.Fatalf("symlink release.lock: res=%+v err=%v, want trail.ErrStampSymlink", res3, err3)
		}
		if why := o.inUse(search.Project{Root: repo3}); !strings.Contains(why, "release.lock") {
			t.Fatalf("inUse(symlink release.lock) = %q, want fail-closed release.lock reason", why)
		}

		// 4. Non-regular (FIFO) release.lock fails closed with ErrStampNotRegular.
		home4 := t.TempDir()
		repo4 := initAgedDreamSyncRepo(t, aged)
		prop4 := seedDreamProposal(t, home4, repo4, "Dream, project — FIFO release lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		scratch4 := filepath.Join(repo4, ".agents", "scratch")
		if err := os.MkdirAll(scratch4, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(scratch4, "release.lock"), 0o600); err != nil {
			t.Fatal(err)
		}
		res4, err4 := SyncCleanMainTodoAndLog(home4, repo4, refNow, mkEntry(prop4))
		if !errors.Is(err4, trail.ErrStampNotRegular) || res4.Committed {
			t.Fatalf("fifo release.lock: res=%+v err=%v, want trail.ErrStampNotRegular", res4, err4)
		}

		// 5. Both present: active release.lock + active preflight.lock prefers release.lock;
		// expired release.lock + active preflight.lock skips naming preflight.lock;
		// active release.lock + symlink preflight.lock fails closed with ErrStampSymlink.
		home5 := t.TempDir()
		repo5 := initAgedDreamSyncRepo(t, aged)
		prop5 := seedDreamProposal(t, home5, repo5, "Dream, project — Dual lock test", "Target: project\n\n    Verify.\n", "queued", aged)
		relPath := writeLock(t, repo5, "release.lock", refNow.Add(-10*time.Minute))
		prePath := writeLock(t, repo5, "preflight.lock", refNow.Add(-15*time.Minute))
		res5a, err5a := SyncCleanMainTodoAndLog(home5, repo5, refNow, mkEntry(prop5))
		if err5a != nil || res5a.Committed || !strings.Contains(res5a.Skipped, "release.lock") {
			t.Fatalf("both active locks: res=%+v err=%v; want skip naming release.lock", res5a, err5a)
		}
		expiredAt := refNow.Add(-2*time.Hour - time.Minute)
		if err := os.Chtimes(relPath, expiredAt, expiredAt); err != nil {
			t.Fatal(err)
		}
		res5b, err5b := SyncCleanMainTodoAndLog(home5, repo5, refNow, mkEntry(prop5))
		if err5b != nil || res5b.Committed || !strings.Contains(res5b.Skipped, "preflight.lock") {
			t.Fatalf("expired release.lock + active preflight.lock: res=%+v err=%v; want skip naming preflight.lock", res5b, err5b)
		}
		activeAt := refNow.Add(-10 * time.Minute)
		if err := os.Chtimes(relPath, activeAt, activeAt); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(prePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, prePath); err != nil {
			t.Fatal(err)
		}
		res5c, err5c := SyncCleanMainTodoAndLog(home5, repo5, refNow, mkEntry(prop5))
		if !errors.Is(err5c, trail.ErrStampSymlink) || res5c.Committed {
			t.Fatalf("active release.lock + symlink preflight.lock: res=%+v err=%v; want ErrStampSymlink", res5c, err5c)
		}
	})
}
