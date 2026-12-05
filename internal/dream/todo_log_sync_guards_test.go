package dream

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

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
