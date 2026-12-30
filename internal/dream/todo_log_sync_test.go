package dream

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	t.Parallel()
	refNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)

	t.Run("active-retired-and-low-validity-memories", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		setHomeDedupeClock(t, home, refNow)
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
		t.Parallel()
		home, proj := t.TempDir(), "/proj-a"
		setHomeDedupeClock(t, home, refNow)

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

	t.Run("clean-main-syncs-and-commits-only-dream-and-todo-with-zero-trailers", func(t *testing.T) {
		t.Parallel()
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
		if !res.DreamChanged || res.TodoChanged || !res.LogChanged || !res.Committed || res.Skipped != "" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if got := gitOutputDream(t, repo, "log", "-1", "--format=%s"); got != "chore(fyr): sync DREAM and TODO" {
			t.Errorf("commit subject = %q", got)
		}
		if tr := gitOutputDream(t, repo, "log", "-1", "--format=%(trailers)"); tr != "" {
			t.Errorf("unexpected git trailers: %q", tr)
		}
		files := gitOutputDream(t, repo, "show", "--name-only", "--format=", "HEAD")
		if files != "DREAM.md" {
			t.Errorf("committed files = %q, want only DREAM.md", files)
		}
		todoBytes, _ := os.ReadFile(filepath.Join(repo, "TODO.md"))
		if !strings.Contains(string(todoBytes), "- [ ] Human task stays exact") || strings.Contains(string(todoBytes), propID) {
			t.Errorf("unexpected TODO.md:\n%s", string(todoBytes))
		}
		dreamBytes, _ := os.ReadFile(filepath.Join(repo, "DREAM.md"))
		if !strings.Contains(string(dreamBytes), propID) {
			t.Errorf("unexpected DREAM.md:\n%s", string(dreamBytes))
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Errorf("clean sync must never create LOG.md on disk")
		}
		logs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{})
		if err != nil {
			t.Fatalf("ListActivityLog: %v", err)
		}
		if len(logs) != 1 || logs[0].Tag != "dream" || logs[0].RefID != propID || strings.Contains(logs[0].Summary, ghTok) || !strings.Contains(logs[0].Summary, "[redacted by fyr]") {
			t.Errorf("unexpected/unredacted activity_log rows: %+v", logs)
		}
		dirty, err := trail.Dirty(repo)
		if err != nil || dirty {
			t.Errorf("repo dirty after sync: dirty=%v err=%v", dirty, err)
		}

		// Repeat no-op sync produces zero new commits and zero duplicate rows.
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		res2, err := SyncCleanMainTodoAndLog(home, repo, refNow, entry)
		if err != nil || res2.Committed || res2.DreamChanged || res2.TodoChanged || res2.LogChanged {
			t.Fatalf("repeat sync should be no-op: res=%+v err=%v", res2, err)
		}
		if headAfter := gitOutputDream(t, repo, "rev-parse", "HEAD"); headAfter != headBefore {
			t.Errorf("no-op sync created a commit: %s -> %s", headBefore, headAfter)
		}

		// Log-only sync (no DREAM.md/TODO.md diff) preserves LogChanged: true with zero Git commit.
		entry2 := &trail.LogEntry{
			Date: "2026-11-30", Time: "10:06", Tag: "dream",
			Summary: "log-only sync event", ID: "PROPOSAL-log-only",
		}
		res3, err := SyncCleanMainTodoAndLog(home, repo, refNow, entry2)
		if err != nil || res3.Committed || res3.DreamChanged || res3.TodoChanged || !res3.LogChanged || res3.Skipped != "" {
			t.Fatalf("log-only sync = %+v, err=%v; want LogChanged=true, Committed=false", res3, err)
		}
		if headAfter := gitOutputDream(t, repo, "rev-parse", "HEAD"); headAfter != headBefore {
			t.Errorf("log-only sync created a commit: %s -> %s", headBefore, headAfter)
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Errorf("log-only sync created LOG.md on disk")
		}
		logs2, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{})
		if err != nil || len(logs2) != 2 || logs2[0].RefID != "PROPOSAL-log-only" {
			t.Fatalf("activity_log after log-only sync = %+v, err=%v", logs2, err)
		}
	})

	t.Run("dirty-tree-persists-activity-log-and-skips-git", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		repo := initDreamSyncRepo(t, true)
		seedDreamProposal(t, home, repo, "Dream, project — Dirty test", "Target: project\n\n    Test.\n", "queued", refNow)
		if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Modified\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		todoBefore, _ := os.ReadFile(filepath.Join(repo, "TODO.md"))
		entry := &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "dirty db log", ID: "PROPOSAL-1"}
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, entry)
		if err != nil || res.Committed || !res.LogChanged || res.Skipped != "dirty tree" {
			t.Fatalf("dirty tree result = %+v, err=%v; want LogChanged=true, Skipped=dirty tree", res, err)
		}
		todoAfter, _ := os.ReadFile(filepath.Join(repo, "TODO.md"))
		if !bytes.Equal(todoBefore, todoAfter) {
			t.Error("dirty tree mutated TODO.md")
		}
		if _, err := os.Stat(filepath.Join(repo, "DREAM.md")); !os.IsNotExist(err) {
			t.Error("dirty tree created DREAM.md")
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("dirty tree created LOG.md")
		}
		if gitOutputDream(t, repo, "rev-parse", "HEAD") != headBefore {
			t.Error("dirty tree moved HEAD")
		}
		logs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{})
		if err != nil || len(logs) != 1 || logs[0].RefID != "PROPOSAL-1" {
			t.Fatalf("dirty tree activity_log = %+v, err=%v; want 1 row", logs, err)
		}
		// Repeat dirty sync is idempotent (LogChanged=false).
		resDup, err := SyncCleanMainTodoAndLog(home, repo, refNow, entry)
		if err != nil || resDup.Committed || resDup.LogChanged || resDup.Skipped != "dirty tree" {
			t.Fatalf("repeat dirty tree result = %+v, err=%v; want LogChanged=false", resDup, err)
		}
	})

	t.Run("non-main-branch-and-merge-in-progress-persist-activity-log-and-skip-git", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		repo := initDreamSyncRepo(t, true)
		seedDreamProposal(t, home, repo, "Dream, project — Branch test", "Target: project\n\n    Test.\n", "queued", refNow)
		run(t, repo, "git", "checkout", "-q", "-b", "feat/work")
		headBefore := gitOutputDream(t, repo, "rev-parse", "HEAD")
		res, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "branch db log", ID: "PROPOSAL-1"})
		if err != nil || res.Committed || !res.LogChanged || res.Skipped != "non-main branch" {
			t.Fatalf("non-main result = %+v, err=%v; want LogChanged=true, Skipped=non-main branch", res, err)
		}
		if gitOutputDream(t, repo, "rev-parse", "HEAD") != headBefore {
			t.Error("non-main branch moved HEAD")
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("non-main branch created LOG.md")
		}
		logs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{})
		if err != nil || len(logs) != 1 || logs[0].RefID != "PROPOSAL-1" {
			t.Fatalf("non-main activity_log = %+v, err=%v", logs, err)
		}

		// In-progress merge on main also skips Git cleanly while persisting activity_log.
		run(t, repo, "git", "checkout", "-q", "main")
		if err := os.WriteFile(filepath.Join(repo, ".git", "MERGE_HEAD"), []byte(headBefore+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		resMerge, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:06", Tag: "dream", Summary: "merge db log", ID: "PROPOSAL-MERGE"})
		if err != nil || resMerge.Committed || !resMerge.LogChanged || !strings.Contains(resMerge.Skipped, "operation in progress") {
			t.Fatalf("merge in progress result = %+v, err=%v; want LogChanged=true, operation in progress", resMerge, err)
		}
		logs2, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{})
		if err != nil || len(logs2) != 2 || logs2[0].RefID != "PROPOSAL-MERGE" {
			t.Fatalf("merge in progress activity_log = %+v, err=%v", logs2, err)
		}
	})

	t.Run("symlink-refuses-fail-closed", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		repo := initDreamSyncRepo(t, false)
		target := filepath.Join(t.TempDir(), "secret.md")
		if err := os.WriteFile(target, []byte("keep-untouched\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(repo, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		_, err := SyncCleanMainTodoAndLog(home, repo, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "sym todo", ID: "PROPOSAL-SYM-TODO"})
		if !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("symlink TODO.md err = %v, want trail.ErrStampSymlink", err)
		}
		if got := read(t, target); got != "keep-untouched\n" {
			t.Errorf("symlink target modified: %q", got)
		}
		if logs, lerr := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{}); lerr != nil || len(logs) != 0 {
			t.Errorf("symlink TODO.md wrote DB row: logs=%+v err=%v", logs, lerr)
		}

		// Symlink LOG.md is never read or written by SyncCleanMainTodoAndLog.
		repo2 := initDreamSyncRepo(t, true)
		targetLog := filepath.Join(t.TempDir(), "log-target.md")
		if err := os.WriteFile(targetLog, []byte("keep-log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetLog, filepath.Join(repo2, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		res2, err := SyncCleanMainTodoAndLog(home, repo2, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "x", ID: "PROPOSAL-2"})
		if err != nil || res2.Committed || !res2.LogChanged {
			t.Fatalf("symlink LOG.md result = %+v, err=%v; want no error, Committed=false, LogChanged=true", res2, err)
		}
		if got := read(t, targetLog); got != "keep-log\n" {
			t.Errorf("symlink LOG target modified: %q", got)
		}

		repo3 := initDreamSyncRepo(t, true)
		targetDream := filepath.Join(t.TempDir(), "dream-target.md")
		if err := os.WriteFile(targetDream, []byte("keep-dream\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetDream, filepath.Join(repo3, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		_, err = SyncCleanMainTodoAndLog(home, repo3, refNow, &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "sym dream", ID: "PROPOSAL-SYM-DREAM"})
		if !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("symlink DREAM.md err = %v, want trail.ErrStampSymlink", err)
		}
		if got := read(t, targetDream); got != "keep-dream\n" {
			t.Errorf("symlink DREAM target modified: %q", got)
		}
		if logs, lerr := brain.ListActivityLog(brain.Options{Home: home, Dir: repo3}, brain.ActivityLogQuery{}); lerr != nil || len(logs) != 0 {
			t.Errorf("symlink DREAM.md wrote DB row: logs=%+v err=%v", logs, lerr)
		}
	})

	t.Run("no-checkout-and-missing-todo-skip-cleanly", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		plainDir := t.TempDir()
		entryPlain := &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "plain dir", ID: "PROPOSAL-PLAIN"}
		resPlain, err := SyncCleanMainTodoAndLog(home, plainDir, refNow, entryPlain)
		if err != nil || resPlain.Committed || resPlain.LogChanged || resPlain.Skipped != "not a git checkout" {
			t.Fatalf("plain dir result = %+v, err=%v; want skip both DB and Git", resPlain, err)
		}
		if logs, lerr := brain.ListActivityLog(brain.Options{Home: home, Dir: plainDir}, brain.ActivityLogQuery{}); lerr != nil || len(logs) != 0 {
			t.Errorf("plain dir wrote DB row: logs=%+v err=%v", logs, lerr)
		}

		noTodoRepo := initDreamSyncRepo(t, false)
		resNoTodoNil, err := SyncCleanMainTodoAndLog(home, noTodoRepo, refNow, nil)
		if err != nil || resNoTodoNil.Committed || resNoTodoNil.LogChanged || resNoTodoNil.Skipped != "no TODO.md" {
			t.Fatalf("no TODO.md (nil log) result = %+v, err=%v", resNoTodoNil, err)
		}
		entryNoTodo := &trail.LogEntry{Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "no todo db log", ID: "PROPOSAL-NOTODO"}
		resNoTodo, err := SyncCleanMainTodoAndLog(home, noTodoRepo, refNow, entryNoTodo)
		if err != nil || resNoTodo.Committed || !resNoTodo.LogChanged || resNoTodo.Skipped != "no TODO.md" {
			t.Fatalf("no TODO.md (with log) result = %+v, err=%v; want LogChanged=true, Skipped=no TODO.md", resNoTodo, err)
		}
		if _, err := os.Stat(filepath.Join(noTodoRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("no TODO.md created LOG.md")
		}
		if logs, lerr := brain.ListActivityLog(brain.Options{Home: home, Dir: noTodoRepo}, brain.ActivityLogQuery{}); lerr != nil || len(logs) != 1 || logs[0].RefID != "PROPOSAL-NOTODO" {
			t.Errorf("no TODO.md activity_log = %+v, err=%v", logs, lerr)
		}

		resGlobal, err := SyncCleanMainTodoAndLog(home, search.GlobalWorkspace, refNow, entryPlain)
		if err != nil || resGlobal.Committed || resGlobal.LogChanged || resGlobal.Skipped != "no checkout" {
			t.Fatalf("global workspace result = %+v, err=%v", resGlobal, err)
		}
	})

	t.Run("writeCounts-wires-clean-sync-and-isolates-symlink-errors", func(t *testing.T) {
		t.Parallel()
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
		if subj := gitOutputDream(t, repo, "log", "-1", "--format=%s"); subj != "chore(fyr): sync DREAM and TODO" {
			t.Errorf("writeCounts commit subject = %q", subj)
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Errorf("writeCounts created LOG.md on disk")
		}
		logs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repo}, brain.ActivityLogQuery{})
		if err != nil || len(logs) != 1 || logs[0].Tag != "dream" {
			t.Errorf("writeCounts missing [dream] activity_log row: logs=%+v err=%v", logs, err)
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
		t.Parallel()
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
		if err != nil || !res.Committed || !res.LogChanged {
			t.Fatalf("SyncCleanMainTodoAndLog with repo clean filter failed: res=%+v err=%v", res, err)
		}
		if _, statErr := os.Stat(pwned); !os.IsNotExist(statErr) {
			t.Fatalf("repo clean filter executed during sync: %s exists", pwned)
		}
		if _, err := os.Stat(filepath.Join(repo, "LOG.md")); !os.IsNotExist(err) {
			t.Fatalf("sync created LOG.md on disk")
		}

		// Ignored DREAM.md aborts staging, rolls back Git files cleanly, and writes zero orphaned DB rows.
		repoIgn := initDreamSyncRepo(t, true)
		if err := os.WriteFile(filepath.Join(repoIgn, ".gitignore"), []byte("DREAM.md\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, repoIgn, "git", "add", ".gitignore")
		run(t, repoIgn, "git", "commit", "-q", "-m", "ignore DREAM.md")
		todoOrig, _ := os.ReadFile(filepath.Join(repoIgn, "TODO.md"))
		seedDreamProposal(t, home, repoIgn,
			"Dream, project — Rollback on ignored DREAM.md",
			"Target: project   Kind: rule   File: AGENTS.md\n\n    Rollback.\n",
			"queued", refNow,
		)
		resIgn, errIgn := SyncCleanMainTodoAndLog(home, repoIgn, refNow, &trail.LogEntry{
			Date: "2026-11-30", Time: "10:05", Tag: "dream", Summary: "ignored dream rollback", ID: "PROPOSAL-ign",
		})
		if errIgn == nil || resIgn.Committed || resIgn.LogChanged {
			t.Fatalf("expected staging error for ignored DREAM.md, got res=%+v err=%v", resIgn, errIgn)
		}
		todoAfterRollback, _ := os.ReadFile(filepath.Join(repoIgn, "TODO.md"))
		if !bytes.Equal(todoOrig, todoAfterRollback) {
			t.Errorf("TODO.md not rolled back after commit failure:\n%s", string(todoAfterRollback))
		}
		if _, err := os.Stat(filepath.Join(repoIgn, "DREAM.md")); !os.IsNotExist(err) {
			t.Errorf("newly created DREAM.md not removed after commit failure")
		}
		if _, err := os.Stat(filepath.Join(repoIgn, "LOG.md")); !os.IsNotExist(err) {
			t.Errorf("unexpected LOG.md after commit failure")
		}
		if dirty, derr := trail.Dirty(repoIgn); derr != nil || dirty {
			t.Errorf("repo dirty after rollback: dirty=%v err=%v", dirty, derr)
		}
		if logs, lerr := brain.ListActivityLog(brain.Options{Home: home, Dir: repoIgn}, brain.ActivityLogQuery{}); lerr != nil || len(logs) != 0 {
			t.Errorf("git commit failure left orphaned DB activity_log rows: logs=%+v err=%v", logs, lerr)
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
	snaps := todoSyncCaptureSnapshots(repo, []string{"TODO.md", "DREAM.md"})

	// 1. Branch switch: restore must not clobber the moved branch's files.
	run(t, repo, "git", "checkout", "-q", "-b", "feat/moved")
	const branchTodo = "# TODO on branch\n"
	const branchDream = "# DREAM on branch\n"
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte(branchTodo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "DREAM.md"), []byte(branchDream), 0o644); err != nil {
		t.Fatal(err)
	}
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md", "DREAM.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); got != branchTodo {
		t.Errorf("restore overwrote moved branch TODO.md: %q", got)
	}
	if got := read(t, filepath.Join(repo, "DREAM.md")); got != branchDream {
		t.Errorf("restore overwrote moved branch DREAM.md: %q", got)
	}

	// 2. Advanced HEAD on main: restore for headMain must not clobber newer commit.
	run(t, repo, "git", "checkout", "-q", "main")
	const head2Todo = "# TODO at head2\n"
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte(head2Todo), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", "TODO.md")
	run(t, repo, "git", "commit", "-q", "-m", "advance main")
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md", "DREAM.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); got != head2Todo {
		t.Errorf("restore overwrote moved main HEAD TODO.md: %q", got)
	}

	// 3. Matching clean headMain restores edited TODO.md and removes uncreated DREAM.md.
	run(t, repo, "git", "reset", "-q", "--hard", headMain)
	if err := os.WriteFile(filepath.Join(repo, "TODO.md"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "DREAM.md"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	todoSyncRestoreSnapshots(repo, headMain, snaps, []string{"TODO.md", "DREAM.md"})
	if got := read(t, filepath.Join(repo, "TODO.md")); !strings.Contains(got, "## Now") {
		t.Errorf("expected restore on matching headMain, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, "DREAM.md")); !os.IsNotExist(err) {
		t.Errorf("expected new DREAM.md removed on matching headMain restore")
	}
}
