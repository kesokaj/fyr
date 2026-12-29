package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLandWorktreeDirStableAndLocked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	c1 := runGit(t, repo, "rev-parse", "HEAD")

	writeFile(t, filepath.Join(repo, "extra.go"), "package main\n\nfunc Extra() int { return 7 }\n")
	runGit(t, repo, "add", "extra.go")
	runGit(t, repo, "commit", "-m", "add extra.go")
	c2 := runGit(t, repo, "rev-parse", "HEAD")

	wantStable := filepath.Join(repo, ".agents", "scratch", "land-wt")

	// Call 1: creates persistent worktree at <root>/.agents/scratch/land-wt.
	dir1, release1, err := landWorktreeDir(ctx, repo, c1)
	if err != nil {
		t.Fatalf("landWorktreeDir(c1) failed: %v", err)
	}
	if dir1 != wantStable {
		t.Fatalf("call 1 dir = %q, want %q", dir1, wantStable)
	}
	if got := runGit(t, dir1, "rev-parse", "HEAD"); got != c1 {
		t.Fatalf("call 1 HEAD = %q, want %q", got, c1)
	}

	info1, err := os.Stat(filepath.Join(dir1, "main.go"))
	if err != nil {
		t.Fatalf("stat main.go after call 1: %v", err)
	}
	mtime1 := info1.ModTime()

	// Plant untracked and nested scratch leftovers inside the persistent worktree.
	leftover := filepath.Join(dir1, "leftover-untracked.tmp")
	nestedLeftover := filepath.Join(dir1, ".agents", "scratch", "stale.stamp")
	writeFile(t, leftover, "leftover")
	writeFile(t, nestedLeftover, "stale")

	// Concurrent call while lock is held must fall back to a distinct land-wt-* temp dir.
	dirBusy, releaseBusy, err := landWorktreeDir(ctx, repo, c2)
	if err != nil {
		t.Fatalf("landWorktreeDir(busy) failed: %v", err)
	}
	if dirBusy == dir1 {
		t.Fatalf("busy call reused locked dir %q, want distinct land-wt-* temp dir", dirBusy)
	}
	if filepath.Dir(dirBusy) != filepath.Join(repo, ".agents", "scratch") || !strings.HasPrefix(filepath.Base(dirBusy), "land-wt-") {
		t.Fatalf("busy call dir = %q, want <root>/.agents/scratch/land-wt-*", dirBusy)
	}
	if got := runGit(t, dirBusy, "rev-parse", "HEAD"); got != c2 {
		t.Fatalf("busy call HEAD = %q, want %q", got, c2)
	}
	releaseBusy()
	if _, err := os.Stat(dirBusy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("busy temp dir %q should be removed on release, stat err=%v", dirBusy, err)
	}

	// Release call 1; persistent worktree must stay on disk.
	release1()
	if _, err := os.Stat(dir1); err != nil {
		t.Fatalf("persistent worktree %q removed on release: %v", dir1, err)
	}

	// Wait briefly so a fresh checkout would get a newer mtime than mtime1.
	time.Sleep(25 * time.Millisecond)

	// Call 2: reuses the exact same persistent dir, preserves unchanged file mtime, cleans untracked leftovers.
	dir2, release2, err := landWorktreeDir(ctx, repo, c2)
	if err != nil {
		t.Fatalf("landWorktreeDir(c2) failed: %v", err)
	}
	defer release2()
	if dir2 != wantStable {
		t.Fatalf("call 2 dir = %q, want %q", dir2, wantStable)
	}
	if got := runGit(t, dir2, "rev-parse", "HEAD"); got != c2 {
		t.Fatalf("call 2 HEAD = %q, want %q", got, c2)
	}
	if _, err := os.Stat(filepath.Join(dir2, "extra.go")); err != nil {
		t.Fatalf("call 2 missing extra.go from c2: %v", err)
	}

	info2, err := os.Stat(filepath.Join(dir2, "main.go"))
	if err != nil {
		t.Fatalf("stat main.go after call 2: %v", err)
	}
	if !info2.ModTime().Equal(mtime1) {
		t.Fatalf("unchanged main.go mtime changed: before=%v after=%v", mtime1, info2.ModTime())
	}

	for _, gone := range []string{leftover, nestedLeftover} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("leftover %q should have been cleaned, stat err=%v", gone, err)
		}
	}
}

func TestLandWorktreeDirRecoveryAndFallbacks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("recovers stale non-worktree directory", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		head := runGit(t, repo, "rev-parse", "HEAD")
		wtDir := filepath.Join(repo, ".agents", "scratch", "land-wt")
		writeFile(t, filepath.Join(wtDir, "junk.txt"), "stale non-worktree")

		dir, release, err := landWorktreeDir(ctx, repo, head)
		if err != nil {
			t.Fatalf("landWorktreeDir after stale dir failed: %v", err)
		}
		defer release()
		if dir != wtDir {
			t.Fatalf("dir = %q, want %q", dir, wtDir)
		}
		if _, err := os.Stat(filepath.Join(dir, "junk.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale junk.txt should be gone, err=%v", err)
		}
		if got := runGit(t, dir, "rev-parse", "HEAD"); got != head {
			t.Fatalf("HEAD = %q, want %q", got, head)
		}
	})

	t.Run("recovers manually deleted persistent worktree via prune", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		head := runGit(t, repo, "rev-parse", "HEAD")
		dir1, rel1, err := landWorktreeDir(ctx, repo, head)
		if err != nil {
			t.Fatalf("first call failed: %v", err)
		}
		rel1()
		if err := os.RemoveAll(dir1); err != nil {
			t.Fatalf("remove persistent dir: %v", err)
		}

		dir2, rel2, err := landWorktreeDir(ctx, repo, head)
		if err != nil {
			t.Fatalf("recovery call failed: %v", err)
		}
		defer rel2()
		if dir2 != dir1 {
			t.Fatalf("dir2 = %q, want %q", dir2, dir1)
		}
		if got := runGit(t, dir2, "rev-parse", "HEAD"); got != head {
			t.Fatalf("HEAD = %q, want %q", got, head)
		}
	})

	t.Run("falls back to temp worktree when persistent checkout fails", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		head := runGit(t, repo, "rev-parse", "HEAD")
		dir1, rel1, err := landWorktreeDir(ctx, repo, head)
		if err != nil {
			t.Fatalf("seed persistent worktree: %v", err)
		}
		rel1()

		// Plant index.lock in the persistent worktree's gitdir so checkout -f fails.
		gitDir := runGit(t, dir1, "rev-parse", "--git-dir")
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir1, gitDir)
		}
		lockFile := filepath.Join(gitDir, "index.lock")
		writeFile(t, lockFile, "locked")
		t.Cleanup(func() { _ = os.Remove(lockFile) })

		dir2, rel2, err := landWorktreeDir(ctx, repo, head)
		if err != nil {
			t.Fatalf("fallback call failed: %v", err)
		}
		if dir2 == dir1 {
			t.Fatalf("expected temp fallback dir, got persistent %q", dir2)
		}
		if !strings.HasPrefix(filepath.Base(dir2), "land-wt-") {
			t.Fatalf("fallback dir = %q, want land-wt-*", dir2)
		}
		if got := runGit(t, dir2, "rev-parse", "HEAD"); got != head {
			t.Fatalf("fallback HEAD = %q, want %q", got, head)
		}
		rel2()
		if _, err := os.Stat(dir2); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fallback dir %q should be cleaned up on release, err=%v", dir2, err)
		}
	})

	t.Run("must-fail invalid commit", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		if _, _, err := landWorktreeDir(ctx, repo, "0000000000000000000000000000000000000000"); err == nil {
			t.Fatalf("expected error for invalid commit")
		}
	})

	t.Run("must-fail symlink lock path", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		head := runGit(t, repo, "rev-parse", "HEAD")
		scratchDir := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.lock")
		writeFile(t, outside, "do-not-touch")
		if err := os.Symlink(outside, filepath.Join(scratchDir, "land-wt.lock")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, _, err := landWorktreeDir(ctx, repo, head); !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for symlink lock, got %v", err)
		}
	})

	t.Run("must-fail symlink persistent worktree path", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		head := runGit(t, repo, "rev-parse", "HEAD")
		scratchDir := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(scratchDir, "land-wt")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, _, err := landWorktreeDir(ctx, repo, head); !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for symlink worktree dir, got %v", err)
		}
	})
}

// TestLandSequentialReusesPersistentWorktree calls stubFakeGoTools (t.Setenv on
// PATH), so it intentionally omits t.Parallel() to run sequentially before
// parallel tests under -race.
func TestLandSequentialReusesPersistentWorktree(t *testing.T) {
	stubFakeGoTools(t, false)
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home := t.TempDir()

	for i, name := range []string{"first", "second"} {
		branch := "feat-" + name
		wt := filepath.Join(t.TempDir(), "wt-"+name)
		runGit(t, repo, "worktree", "add", "-b", branch, wt, "main")
		file := name + ".go"
		writeFile(t, filepath.Join(wt, file), "package main\n\nfunc Fn"+strings.ToUpper(name[:1])+name[1:]+"() int { return "+string(rune('1'+i))+" }\n")
		runGit(t, wt, "add", file)
		runGit(t, wt, "commit", "-m", "add "+file)
		runGit(t, repo, "worktree", "remove", wt)

		rep, err := Land(ctx, LandOptions{Dir: repo, Branch: branch, Home: home, Lease: []string{file}})
		if err != nil || !rep.OK || !rep.BranchDel {
			t.Fatalf("Land %s failed: err=%v rep=%+v", name, err, rep)
		}
	}

	wtDir := filepath.Join(repo, ".agents", "scratch", "land-wt")
	if _, err := os.Stat(wtDir); err != nil {
		t.Fatalf("expected persistent worktree %q to remain after sequential lands: %v", wtDir, err)
	}
}

func TestTryLockLandWorktreeRefusesSymlink(t *testing.T) {
	t.Parallel()
	t.Run("refuses symlink lock pointing outside", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		scratchDir := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.lock")
		writeFile(t, outside, "do-not-touch")
		if err := os.Symlink(outside, filepath.Join(scratchDir, landWorktreeLockName)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		f, locked, err := tryLockLandWorktree(repo)
		if f != nil {
			releaseLandLock(f)
		}
		if !errors.Is(err, ErrRefused) || locked || f != nil {
			t.Fatalf("tryLockLandWorktree(symlink outside) = (f=%v, locked=%v, err=%v), want (nil, false, ErrRefused)", f, locked, err)
		}
		if got, rerr := os.ReadFile(outside); rerr != nil || string(got) != "do-not-touch" {
			t.Fatalf("outside target altered: content=%q err=%v", string(got), rerr)
		}
	})

	t.Run("refuses dangling symlink lock pointing outside", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		scratchDir := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideMissing := filepath.Join(t.TempDir(), "must-not-create.lock")
		if err := os.Symlink(outsideMissing, filepath.Join(scratchDir, landWorktreeLockName)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		f, locked, err := tryLockLandWorktree(repo)
		if f != nil {
			releaseLandLock(f)
		}
		if !errors.Is(err, ErrRefused) || locked || f != nil {
			t.Fatalf("tryLockLandWorktree(dangling symlink) = (f=%v, locked=%v, err=%v), want (nil, false, ErrRefused)", f, locked, err)
		}
		if _, serr := os.Lstat(outsideMissing); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("dangling symlink target should not exist, lstat err=%v", serr)
		}
	})

	t.Run("refuses symlink lock pointing inside scratch", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		scratchDir := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(scratchDir, "target.txt"), "keep")
		if err := os.Symlink("target.txt", filepath.Join(scratchDir, landWorktreeLockName)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		f, locked, err := tryLockLandWorktree(repo)
		if f != nil {
			releaseLandLock(f)
		}
		if !errors.Is(err, ErrRefused) || locked || f != nil {
			t.Fatalf("tryLockLandWorktree(in-root symlink) = (f=%v, locked=%v, err=%v), want (nil, false, ErrRefused)", f, locked, err)
		}
	})

	t.Run("refuses symlinked scratch directory", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		agentsDir := filepath.Join(repo, ".agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideDir := t.TempDir()
		if err := os.Symlink(outsideDir, filepath.Join(agentsDir, "scratch")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		f, locked, err := tryLockLandWorktree(repo)
		if f != nil {
			releaseLandLock(f)
		}
		if !errors.Is(err, ErrRefused) || locked || f != nil {
			t.Fatalf("tryLockLandWorktree(symlink scratch dir) = (f=%v, locked=%v, err=%v), want (nil, false, ErrRefused)", f, locked, err)
		}
		if _, serr := os.Lstat(filepath.Join(outsideDir, landWorktreeLockName)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("lock file created through symlinked scratch dir, lstat err=%v", serr)
		}
	})

	t.Run("locks regular scratch lock file and blocks concurrent caller", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		f1, locked1, err := tryLockLandWorktree(repo)
		if err != nil || !locked1 || f1 == nil {
			t.Fatalf("tryLockLandWorktree(clean) = (f=%v, locked=%v, err=%v), want non-nil locked", f1, locked1, err)
		}
		defer releaseLandLock(f1)

		lockPath := filepath.Join(repo, ".agents", "scratch", landWorktreeLockName)
		info, err := os.Lstat(lockPath)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("expected regular lock file at %s, info=%v err=%v", lockPath, info, err)
		}
		f2, locked2, err := tryLockLandWorktree(repo)
		if f2 != nil {
			releaseLandLock(f2)
		}
		if err != nil || locked2 || f2 != nil {
			t.Fatalf("concurrent tryLockLandWorktree = (f=%v, locked=%v, err=%v), want (nil, false, nil)", f2, locked2, err)
		}
	})
}
