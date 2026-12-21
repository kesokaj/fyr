package search

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

func initIndexHookTestRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".agents/scratch/*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package demo\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "-A"},
		{"-c", "user.email=t@example.invalid", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func TestIndexHookLockDebounceAndSymlinkSafety(t *testing.T) {
	t.Setenv(EnvNoAutoIndex, "")

	t.Run("symlinked_scratch_dir_refused_by_debounced_lock_and_stamp", func(t *testing.T) {
		root := initIndexHookTestRepo(t, t.TempDir())
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, ".agents", "scratch")); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		if !IndexHookDebounced(root, now) {
			t.Fatal("IndexHookDebounced followed symlinked .agents/scratch, want fail-closed true")
		}
		if !IndexLockHeld(root) {
			t.Fatal("IndexLockHeld followed symlinked .agents/scratch, want fail-closed true")
		}
		if err := StampIndexHook(root, now); err == nil {
			t.Fatal("StampIndexHook succeeded through symlinked .agents/scratch, want error")
		}
		if _, _, err := AcquireIndexLock(root); err == nil {
			t.Fatal("AcquireIndexLock succeeded through symlinked .agents/scratch, want error")
		}
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
			t.Fatalf("outside symlink target polluted: entries=%v err=%v", entries, err)
		}
	})

	t.Run("direct_stamp_refuses_symlink_file", func(t *testing.T) {
		root := initIndexHookTestRepo(t, t.TempDir())
		outside := filepath.Join(t.TempDir(), "outside.txt")
		if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, IndexHookStampPath(root)); err != nil {
			t.Fatal(err)
		}
		if err := StampIndexHook(root, time.Now()); err == nil {
			t.Fatal("StampIndexHook succeeded on symlinked stamp file, want error")
		}
		got, err := os.ReadFile(outside)
		if err != nil || string(got) != "keep" {
			t.Fatalf("outside target mutated: %q err=%v", got, err)
		}
	})

	t.Run("shared_probe_allows_concurrent_readers_but_blocks_on_writer", func(t *testing.T) {
		root := initIndexHookTestRepo(t, t.TempDir())
		unlock, held, err := AcquireIndexLock(root)
		if err != nil || held {
			t.Fatalf("AcquireIndexLock: held=%v err=%v", held, err)
		}
		if !IndexLockHeld(root) {
			unlock()
			t.Fatal("IndexLockHeld = false while LOCK_EX held, want true")
		}
		unlock()

		// Hold a shared lock (simulating another concurrent read-only hook probe);
		// IndexLockHeld must still return false because LOCK_SH does not contend with LOCK_SH.
		f, err := os.OpenFile(IndexLockPath(root), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
			t.Fatalf("LOCK_SH: %v", err)
		}
		defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		if IndexLockHeld(root) {
			t.Fatal("IndexLockHeld = true under concurrent LOCK_SH probe, want false")
		}
	})

	t.Run("index_from_hook_returns_real_error_when_index_fails", func(t *testing.T) {
		root := initIndexHookTestRepo(t, t.TempDir())
		home := t.TempDir()
		// Place a directory where search.db belongs so Index fails mid-run.
		if err := os.MkdirAll(projectDB(root), 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		ran, err := IndexFromHook(Options{Dir: root, Home: home}, &buf)
		if ran || err == nil {
			t.Fatalf("IndexFromHook on corrupt search.db dir = (ran=%v, err=%v), want (false, non-nil)", ran, err)
		}
	})
}

func TestRefreshRegisteredProjects(t *testing.T) {
	t.Setenv(EnvNoAutoIndex, "")
	base := t.TempDir()
	home := t.TempDir()
	stateDir := filepath.Join(home, harness.StateDir)

	repoRegistered := initIndexHookTestRepo(t, filepath.Join(base, "reg-a"))
	repoUnregistered := initIndexHookTestRepo(t, filepath.Join(base, "unreg-b"))
	repoLocked := initIndexHookTestRepo(t, filepath.Join(base, "locked-c"))
	repoExtra := initIndexHookTestRepo(t, filepath.Join(base, "extra-d"))

	for _, r := range []string{repoRegistered, repoLocked} {
		if _, err := trail.Register(stateDir, r, time.Now()); err != nil {
			t.Fatalf("trail.Register(%s): %v", r, err)
		}
	}

	// Seed global search.db projects table with registered, unregistered, locked, and GlobalWorkspace.
	gdbPath := globalDB(home)
	if err := os.MkdirAll(filepath.Dir(gdbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", gdbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE projects(root TEXT PRIMARY KEY, name TEXT, last_seen INTEGER);
INSERT INTO projects(root, name, last_seen) VALUES (?, 'reg-a', 1), (?, 'unreg-b', 2), (?, 'locked-c', 3), (?, 'global', 4);`,
		repoRegistered, repoUnregistered, repoLocked, GlobalWorkspace)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Seed repoExtra with an existing search.db so RefreshRegisteredProjects
	// refreshes already-indexed extraRepo without cold-indexing unregistered clones.
	if err := Index(Options{Dir: repoExtra, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("seed repoExtra Index: %v", err)
	}
	extraMarker := filepath.Join(repoExtra, "extra_new.go")
	if err := os.WriteFile(extraMarker, []byte("package demo\n\nfunc ExtraNew() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repoColdUnregisteredExtra := initIndexHookTestRepo(t, filepath.Join(base, "cold-extra-f"))

	// Hold index.lock on repoLocked so RefreshRegisteredProjects skips it cleanly.
	unlock, held, err := AcquireIndexLock(repoLocked)
	if err != nil || held {
		t.Fatalf("AcquireIndexLock(locked): held=%v err=%v", held, err)
	}
	defer unlock()

	// Refresh updates registered repos + already-indexed extraRepo, skipping unregistered/locked ones.
	if err := RefreshRegisteredProjects(context.Background(), home, repoExtra); err != nil {
		t.Fatalf("RefreshRegisteredProjects: %v", err)
	}
	if _, err := os.Stat(projectDB(repoRegistered)); err != nil {
		t.Fatalf("registered repo not indexed: %v", err)
	}
	var searchOut bytes.Buffer
	if err := Search(Options{Dir: repoExtra, Home: home, Words: []string{"ExtraNew"}}, &searchOut); err != nil || !bytes.Contains(searchOut.Bytes(), []byte("extra_new.go")) {
		t.Fatalf("already-indexed extraRepo not refreshed with ExtraNew: err=%v out=%q", err, searchOut.String())
	}
	if _, err := os.Stat(projectDB(repoUnregistered)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unregistered repo unexpectedly indexed: err=%v", err)
	}
	if _, err := os.Stat(projectDB(repoLocked)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("locked repo unexpectedly indexed: err=%v", err)
	}

	// Unregistered extraRepo without an existing search.db is NOT cold-indexed.
	if err := RefreshRegisteredProjects(context.Background(), home, repoColdUnregisteredExtra); err != nil {
		t.Fatalf("RefreshRegisteredProjects(cold extra): %v", err)
	}
	if _, err := os.Stat(projectDB(repoColdUnregisteredExtra)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cold unregistered extraRepo unexpectedly indexed: err=%v", err)
	}

	// Canceled context stops early and surfaces context.Canceled.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RefreshRegisteredProjects(cctx, home, repoExtra); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled RefreshRegisteredProjects err = %v, want context.Canceled", err)
	}

	// Kill switches skip all refreshes cleanly.
	repoSkipped := initIndexHookTestRepo(t, filepath.Join(base, "skip-e"))
	t.Setenv(EnvNoAutoIndex, "1")
	if err := RefreshRegisteredProjects(context.Background(), home, repoSkipped); err != nil {
		t.Fatalf("kill-switch RefreshRegisteredProjects: %v", err)
	}
	if _, err := os.Stat(projectDB(repoSkipped)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("FYR_NO_AUTO_INDEX=1 still indexed %s", repoSkipped)
	}
}
