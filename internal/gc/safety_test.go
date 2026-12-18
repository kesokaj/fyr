package gc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestGCRemoveSafe(t *testing.T) {
	t.Parallel()

	t.Run("removes tree and unlinks harmless child symlinks without following", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		outside := filepath.Join(base, "outside-skills")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		outsideFile := filepath.Join(outside, "SKILL.md")
		if err := os.WriteFile(outsideFile, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}

		root := filepath.Join(base, "scratch")
		target := filepath.Join(root, "eval-1", "app")
		if err := os.MkdirAll(filepath.Join(target, ".agents"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "a.txt"), []byte("12345"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(target, ".agents", "skills")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		bytes, count, err := RemoveTreeSafe(root, "eval-1")
		if err != nil {
			t.Fatalf("RemoveTreeSafe: %v", err)
		}
		if bytes != 5 || count < 2 {
			t.Fatalf("RemoveTreeSafe = (bytes=%d, count=%d), want (5, >=2)", bytes, count)
		}
		if _, err := os.Lstat(filepath.Join(root, "eval-1")); !os.IsNotExist(err) {
			t.Fatalf("eval-1 still exists: %v", err)
		}
		if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "keep me" {
			t.Fatalf("outside symlink target was modified/deleted: (%q, %v)", data, err)
		}
	})

	t.Run("refuses symlink ancestor, symlink target, traversal, and missing", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "victim.txt"), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(base, "root")
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "link-ancestor")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, _, err := RemoveTreeSafe(root, filepath.Join("link-ancestor", "victim.txt")); err == nil {
			t.Error("RemoveTreeSafe followed symlink ancestor")
		}
		if _, _, err := RemoveTreeSafe(root, "link-ancestor"); err == nil {
			t.Error("RemoveTreeSafe deleted symlink target")
		}
		if _, _, err := RemoveTreeSafe(root, "../outside"); err == nil {
			t.Error("RemoveTreeSafe allowed .. traversal")
		}
		if _, _, err := RemoveTreeSafe(root, "."); err == nil {
			t.Error("RemoveTreeSafe allowed '.'")
		}
		if _, _, err := RemoveTreeSafe(root, "missing"); err == nil {
			t.Error("RemoveTreeSafe succeeded on missing")
		}
		rootLink := filepath.Join(base, "root-link")
		if err := os.Symlink(outside, rootLink); err == nil {
			if _, _, err := RemoveTreeSafe(rootLink, "victim.txt"); err == nil {
				t.Error("RemoveTreeSafe followed symlink root")
			}
		}
		if _, err := os.Stat(filepath.Join(outside, "victim.txt")); err != nil {
			t.Fatalf("victim.txt missing: %v", err)
		}
	})

	t.Run("RemoveFileSafe removes regular file and refuses symlink/dir/fifo", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		sub := filepath.Join(root, "sub")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(sub, "draft.md")
		if err := os.WriteFile(f, []byte("abcdef"), 0o600); err != nil {
			t.Fatal(err)
		}
		n, err := RemoveFileSafe(root, filepath.Join("sub", "draft.md"))
		if err != nil || n != 6 {
			t.Fatalf("RemoveFileSafe = (%d, %v), want (6, nil)", n, err)
		}
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Fatalf("draft.md still exists: %v", err)
		}
		if _, err := RemoveFileSafe(root, "sub"); err == nil {
			t.Error("RemoveFileSafe removed directory")
		}
		keep := filepath.Join(t.TempDir(), "keep.txt")
		if err := os.WriteFile(keep, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(root, "sym.md")
		if err := os.Symlink(keep, sym); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := RemoveFileSafe(root, "sym.md"); err == nil {
			t.Error("RemoveFileSafe removed symlink")
		}
		if _, err := os.Lstat(sym); err != nil {
			t.Fatalf("symlink was removed: %v", err)
		}
		if data, err := os.ReadFile(keep); err != nil || string(data) != "keep me" {
			t.Fatalf("symlink target was modified/deleted: (%q, %v)", data, err)
		}
		fifo := filepath.Join(root, "pipe")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		if _, err := RemoveFileSafe(root, "pipe"); err == nil {
			t.Error("RemoveFileSafe removed fifo")
		}
	})
}

func TestGCSafetyMtimeAndPIDAndUID(t *testing.T) {
	t.Parallel()

	t.Run("MaxMtimeRecursive uses Lstat and traverses up to MaxMtimeDepth 64", func(t *testing.T) {
		t.Parallel()
		if gotDepth, wantDepth := MaxMtimeDepth, gcMaxRemoveDepth; gotDepth != wantDepth || gotDepth != 64 {
			t.Fatalf("MaxMtimeDepth = %d, gcMaxRemoveDepth = %d, want both 64", gotDepth, wantDepth)
		}
		base := t.TempDir()
		oldTime := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		newTime := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

		// Outside newer file referenced by symlink must NOT raise mtime.
		ext := filepath.Join(base, "external-new.txt")
		if err := os.WriteFile(ext, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(ext, newTime, newTime); err != nil {
			t.Fatal(err)
		}

		dir := filepath.Join(base, "box")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		child := filepath.Join(dir, "old.txt")
		if err := os.WriteFile(child, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(child, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(ext, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		// Backdate dir itself after creating children.
		if err := os.Chtimes(dir, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		//Note: on Linux os.Chtimes follows symlink, so link's own mtime is creation time (now).
		// Check instead that ext's future mtime (+24h) is NOT read through link!
		future := time.Now().Add(24 * time.Hour).Truncate(time.Second)
		if err := os.Chtimes(ext, future, future); err != nil {
			t.Fatal(err)
		}
		got, err := MaxMtimeRecursive(dir)
		if err != nil {
			t.Fatalf("MaxMtimeRecursive: %v", err)
		}
		if !got.Before(future) {
			t.Fatalf("MaxMtimeRecursive followed symlink: got %v >= future %v", got, future)
		}
		symDir := filepath.Join(base, "dir-link")
		extDir := filepath.Join(base, "ext-dir")
		if err := os.MkdirAll(extDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(extDir, "future.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(extDir, "future.txt"), future, future); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extDir, symDir); err == nil {
			gotSym, err := MaxMtimeRecursive(symDir)
			if err != nil || !gotSym.Before(future) {
				t.Fatalf("MaxMtimeRecursive(symlink root) = (%v, %v), want < %v", gotSym, err, future)
			}
		}

		// Depth 18 and boundary depth MaxMtimeDepth (64): must traverse and find future leaf mtime.
		for _, depth := range []int{18, MaxMtimeDepth} {
			deep := makeNestedMtimeTreeT(t, t.TempDir(), depth, oldTime, future)
			gotDeep, err := MaxMtimeRecursive(deep)
			if err != nil {
				t.Fatalf("MaxMtimeRecursive(depth=%d): %v", depth, err)
			}
			if !gotDeep.Equal(future) {
				t.Fatalf("MaxMtimeRecursive(depth=%d) = %v, want %v", depth, gotDeep, future)
			}
		}
	})

	t.Run("MaxMtimeRecursive fails closed on depth overflow", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		oldTime := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		future := time.Now().Add(24 * time.Hour).Truncate(time.Second)
		tooDeep := makeNestedMtimeTreeT(t, filepath.Join(base, "overflow"), MaxMtimeDepth+1, oldTime, future)
		got, err := MaxMtimeRecursive(tooDeep)
		if err == nil {
			t.Fatalf("MaxMtimeRecursive(depth=%d) = (%v, nil), want depth-overflow error", MaxMtimeDepth+1, got)
		}
		if !strings.Contains(err.Error(), "depth exceeded") {
			t.Fatalf("MaxMtimeRecursive(depth=%d) err = %v, want 'depth exceeded'", MaxMtimeDepth+1, err)
		}
		if !got.IsZero() {
			t.Fatalf("MaxMtimeRecursive(depth=%d) time = %v, want zero time on error", MaxMtimeDepth+1, got)
		}
	})

	t.Run("OwnerPIDAlive and IsOwnedByCurrentUID", func(t *testing.T) {
		t.Parallel()
		if !OwnerPIDAlive(os.Getpid()) {
			t.Error("OwnerPIDAlive(self) = false")
		}
		if OwnerPIDAlive(0) || OwnerPIDAlive(-1) {
			t.Error("OwnerPIDAlive(0/-1) = true")
		}
		cmd := exec.Command("true")
		if err := cmd.Start(); err != nil {
			t.Skipf("cannot start true: %v", err)
		}
		deadPID := cmd.Process.Pid
		_ = cmd.Wait()
		if OwnerPIDAlive(deadPID) {
			t.Errorf("OwnerPIDAlive(reaped %d) = true", deadPID)
		}

		f := filepath.Join(t.TempDir(), "own.txt")
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(f)
		if err != nil {
			t.Fatal(err)
		}
		if !IsOwnedByCurrentUID(info) {
			t.Error("IsOwnedByCurrentUID(own) = false")
		}
		if IsOwnedByCurrentUID(nil) {
			t.Error("IsOwnedByCurrentUID(nil) = true")
		}
	})

	t.Run("ScratchHomeUnderRepo", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")
		sub := filepath.Join(scratch, "home")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		rel, ok := ScratchHomeUnderRepo(sub, repo)
		if !ok || rel != "home" {
			t.Fatalf("ScratchHomeUnderRepo(sub) = (%q, %v), want (home, true)", rel, ok)
		}
		if _, ok := ScratchHomeUnderRepo(scratch, repo); ok {
			t.Error("ScratchHomeUnderRepo(scratch itself) = true, want false")
		}
		if _, ok := ScratchHomeUnderRepo(t.TempDir(), repo); ok {
			t.Error("ScratchHomeUnderRepo(outside) = true, want false")
		}
		link := filepath.Join(scratch, "link-home")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, ok := ScratchHomeUnderRepo(link, repo); ok {
			t.Error("ScratchHomeUnderRepo(symlink) = true, want false")
		}
		regFile := filepath.Join(scratch, "file-home")
		if err := os.WriteFile(regFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := ScratchHomeUnderRepo(regFile, repo); ok {
			t.Error("ScratchHomeUnderRepo(regular file) = true, want false")
		}
	})
}

func TestGCLocksSafety(t *testing.T) {
	t.Parallel()

	t.Run("ReleaseLockActive checks release.lock and preflight.lock fail-closed", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		repo := t.TempDir()
		if active, _ := ReleaseLockActive(repo, now); active {
			t.Fatal("ReleaseLockActive(missing) = true")
		}
		scratch := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, lockName := range []string{"release.lock", "preflight.lock"} {
			p := filepath.Join(scratch, lockName)
			if err := os.WriteFile(p, []byte("v1"), 0o600); err != nil {
				t.Fatal(err)
			}
			activeTime := now.Add(-30 * time.Minute)
			if err := os.Chtimes(p, activeTime, activeTime); err != nil {
				t.Fatal(err)
			}
			active, reason := ReleaseLockActive(repo, now)
			if !active || !strings.Contains(reason, lockName) {
				t.Fatalf("ReleaseLockActive(%s active) = (%v, %q)", lockName, active, reason)
			}
			expiredTime := now.Add(-2*time.Hour - time.Minute)
			if err := os.Chtimes(p, expiredTime, expiredTime); err != nil {
				t.Fatal(err)
			}
			if active, _ := ReleaseLockActive(repo, now); active {
				t.Fatalf("ReleaseLockActive(%s expired) = true", lockName)
			}
			_ = os.Remove(p)
		}

		// Symlinked lock fails closed.
		if err := os.Symlink("/nonexistent", filepath.Join(scratch, "release.lock")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if active, _ := ReleaseLockActive(repo, now); !active {
			t.Fatal("ReleaseLockActive(symlink) = false, want fail-closed true")
		}
	})

	t.Run("AutoLockHeld probes without creating and detects flock", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if AutoLockHeld(home) {
			t.Fatal("AutoLockHeld(missing) = true")
		}
		autoDir := filepath.Join(home, harness.StateDir, "auto")
		if _, err := os.Lstat(autoDir); !os.IsNotExist(err) {
			t.Fatalf("AutoLockHeld created %s", autoDir)
		}
		if err := os.MkdirAll(autoDir, 0o700); err != nil {
			t.Fatal(err)
		}
		lockFile := filepath.Join(autoDir, "auto.lock")
		f, err := os.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()

		if AutoLockHeld(home) {
			t.Fatal("AutoLockHeld(unlocked) = true")
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("flock: %v", err)
		}
		if !AutoLockHeld(home) {
			t.Fatal("AutoLockHeld(locked) = false")
		}
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		if AutoLockHeld(home) {
			t.Fatal("AutoLockHeld(after unlock) = true")
		}

		// Symlinked auto.lock and symlinked <home>/.config fail closed (true).
		badHome := t.TempDir()
		badAutoDir := filepath.Join(badHome, harness.StateDir, "auto")
		if err := os.MkdirAll(badAutoDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nonexistent", filepath.Join(badAutoDir, "auto.lock")); err == nil {
			if !AutoLockHeld(badHome) {
				t.Error("AutoLockHeld(symlink) = false, want fail-closed true")
			}
		}
		cfgLinkHome := t.TempDir()
		if err := os.Symlink(t.TempDir(), filepath.Dir(filepath.Join(cfgLinkHome, harness.StateDir))); err == nil {
			if !AutoLockHeld(cfgLinkHome) {
				t.Error("AutoLockHeld(symlink .config) = false, want fail-closed true")
			}
		}
	})
}

func makeNestedMtimeTreeT(t *testing.T, root string, depth int, dirTime, leafTime time.Time) string {
	t.Helper()
	cur := root
	chain := []string{cur}
	for range depth {
		cur = filepath.Join(cur, "d")
		chain = append(chain, cur)
	}
	if err := os.MkdirAll(cur, 0o700); err != nil {
		t.Fatal(err)
	}
	leaf := filepath.Join(cur, "leaf.txt")
	if err := os.WriteFile(leaf, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(leaf, leafTime, leafTime); err != nil {
		t.Fatal(err)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if err := os.Chtimes(chain[i], dirTime, dirTime); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
