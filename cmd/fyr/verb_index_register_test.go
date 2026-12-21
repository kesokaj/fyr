package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/harness"
	workisolate "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

func initRegisterCheckoutAt(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".agents/scratch/*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".agents", "trail.jsonl"), []byte("{\"kind\":\"bug\",\"id\":\"BUG-001\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "-A"},
		{"-c", "user.email=t@example.invalid", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func runIndexRegister(t *testing.T, root string) (home, out string) {
	t.Helper()
	home = t.TempDir()
	var buf bytes.Buffer
	if err := run([]string{"index", "--register", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("index --register %s: %v\n%s", root, err, buf.String())
	}
	return home, buf.String()
}

func TestIndexRegisterSkipsEphemeralPaths(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}

	ephemeralRelPaths := []string{
		"real-home-smoke-20261121",
		"fyr-smoke-999",
		filepath.Join(harness.StateDir, "dev", "smoke-42"),
		filepath.Join("sandbox", "smoke-77"),
		filepath.Join("sandbox", "fyr-eval", "trial-1"),
		filepath.Join("sandbox", "fyr-auto", "run-1"),
		filepath.Join("host-repo", ".agents", "scratch", "e2e-home"),
	}
	for _, rel := range ephemeralRelPaths {
		t.Run(rel, func(t *testing.T) {
			root := initRegisterCheckoutAt(t, filepath.Join(base, rel))
			if !auto.IsEphemeralPath(root) {
				t.Fatalf("auto.IsEphemeralPath(%q) = false, want true", root)
			}
			home, got := runIndexRegister(t, root)
			if !strings.Contains(got, "note: skipping registration for ephemeral path") ||
				strings.Contains(got, "\nregistered ") || strings.HasPrefix(got, "registered ") {
				t.Errorf("unexpected ephemeral register output:\n%s", got)
			}
			if trail.Registered(filepath.Join(home, harness.StateDir), root) {
				t.Errorf("ephemeral path %s received a registration marker", root)
			}
			if ps, err := search.ListProjects(home); err != nil || len(ps) != 0 {
				t.Errorf("ephemeral path polluted search registry: projects=%v err=%v", ps, err)
			}
		})
	}

	t.Run("linked worktree under worktrees dir skips without polluting main", func(t *testing.T) {
		mainRepo := initRegisterCheckoutAt(t, filepath.Join(base, "normal-main"))
		wtDir := filepath.Join(base, ".gemini", "antigravity-cli", "worktrees", "conv-123", "subagent-1")
		if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", mainRepo, "worktree", "add", "-q", "-b", "wt-branch", wtDir).CombinedOutput(); err != nil {
			t.Fatalf("git worktree add: %v\n%s", err, out)
		}
		t.Cleanup(func() {
			_ = exec.Command("git", "-C", mainRepo, "worktree", "remove", "--force", wtDir).Run()
		})
		home, got := runIndexRegister(t, wtDir)
		if !strings.Contains(got, "note: skipping registration for ephemeral path") {
			t.Errorf("expected skip note for worktree, got:\n%s", got)
		}
		if trail.Registered(filepath.Join(home, harness.StateDir), mainRepo) {
			t.Errorf("worktree registration polluted main repo %s with marker", mainRepo)
		}
		if ps, err := search.ListProjects(home); err != nil || len(ps) != 0 {
			t.Errorf("worktree polluted search registry: projects=%v err=%v", ps, err)
		}
	})

	t.Run("non-ephemeral lookalike repos still register", func(t *testing.T) {
		for _, rel := range []string{filepath.Join("code", "smoke-detector"), filepath.Join("sandbox", "my-app")} {
			root := initRegisterCheckoutAt(t, filepath.Join(base, rel))
			if auto.IsEphemeralPath(root) {
				t.Fatalf("auto.IsEphemeralPath(%q) = true, want false", root)
			}
			home, got := runIndexRegister(t, root)
			if !strings.Contains(got, "registered "+root) {
				t.Errorf("non-ephemeral repo %s did not register:\n%s", rel, got)
			}
			if ps, err := search.ListProjects(home); err != nil || len(ps) != 1 || ps[0].Root != root {
				t.Errorf("non-ephemeral repo %s registry = %v (err=%v)", rel, ps, err)
			}
		}
	})
}

func TestIndexFromHook(t *testing.T) {
	t.Setenv(search.EnvNoAutoIndex, "")
	if workisolate.EnvNoAutoIndex != search.EnvNoAutoIndex {
		t.Fatalf("EnvNoAutoIndex mismatch: isolate=%q search=%q", workisolate.EnvNoAutoIndex, search.EnvNoAutoIndex)
	}

	t.Run("incompatible_flags_exit_2", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()
		for _, flagName := range []string{"--global", "--rebuild", "--register"} {
			var buf bytes.Buffer
			err := run([]string{"index", "--from-hook", flagName, "-C", root, "--home", home}, &buf)
			var ec exitCode
			if !errors.As(err, &ec) || ec != 2 {
				t.Fatalf("index --from-hook %s: err = %v, want exitCode(2); out=%q", flagName, err, buf.String())
			}
		}
	})

	t.Run("realhome_guard_refuses_without_home", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		t.Setenv("HOME", t.TempDir())
		var buf bytes.Buffer
		err := run([]string{"index", "--from-hook", "-C", root}, &buf)
		var ec exitCode
		if !errors.As(err, &ec) || ec != 2 {
			t.Fatalf("index --from-hook without --home: err = %v, want exitCode(2); out=%q", err, buf.String())
		}
	})

	t.Run("runs_debounces_30s_and_reruns_after_window", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()

		var buf bytes.Buffer
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("first index --from-hook: %v\n%s", err, buf.String())
		}
		if !strings.Contains(buf.String(), "files") {
			t.Fatalf("first run expected index counts, got %q", buf.String())
		}
		if _, err := os.Stat(search.IndexHookStampPath(root)); err != nil {
			t.Fatalf("missing index-hook.stamp: %v", err)
		}

		// Immediate second call is debounced (silent exit 0, JSON reports skipped=true).
		buf.Reset()
		if err := run([]string{"index", "--from-hook", "--json", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("debounced index --from-hook: %v\n%s", err, buf.String())
		}
		var res struct {
			OK      bool `json:"ok"`
			Skipped bool `json:"skipped"`
		}
		if err := json.Unmarshal(buf.Bytes(), &res); err != nil || !res.OK || !res.Skipped {
			t.Fatalf("debounced JSON = %q (err=%v), want ok=true skipped=true", buf.String(), err)
		}

		// Backdate stamp past 30s debounce window -> runs again.
		oldTS := time.Now().Add(-31*time.Second).UTC().Format(time.RFC3339Nano) + "\n"
		if err := os.WriteFile(search.IndexHookStampPath(root), []byte(oldTS), 0o600); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"index", "--from-hook", "--json", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("post-debounce index --from-hook: %v\n%s", err, buf.String())
		}
		res.Skipped = true
		if err := json.Unmarshal(buf.Bytes(), &res); err != nil || !res.OK || res.Skipped {
			t.Fatalf("post-debounce JSON = %q (err=%v), want ok=true skipped=false", buf.String(), err)
		}
	})

	t.Run("held_flock_skips_silently", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()
		unlock, held, err := search.AcquireIndexLock(root)
		if err != nil || held {
			t.Fatalf("AcquireIndexLock: held=%v err=%v", held, err)
		}
		defer unlock()

		var buf bytes.Buffer
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("held lock index --from-hook: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("held lock expected silent output, got %q", buf.String())
		}
	})

	t.Run("symlink_lock_and_stamp_refused_fail_open", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()
		outside := filepath.Join(t.TempDir(), "sentinel.txt")
		if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
		scratchDir := filepath.Join(root, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, search.IndexLockPath(root)); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("symlink lock: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("symlink lock expected silent skip, got %q", buf.String())
		}
		_ = os.Remove(search.IndexLockPath(root))
		if err := os.Symlink(outside, search.IndexHookStampPath(root)); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("symlink stamp: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("symlink stamp expected silent skip, got %q", buf.String())
		}
		got, err := os.ReadFile(outside)
		if err != nil || string(got) != "untouched" {
			t.Fatalf("outside symlink target mutated: %q (err=%v)", got, err)
		}

		// Symlinked .agents/scratch parent directory is refused fail-open.
		root2 := initRegisterCheckoutAt(t, t.TempDir())
		outsideDir := t.TempDir()
		if err := os.Symlink(outsideDir, filepath.Join(root2, ".agents", "scratch")); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"index", "--from-hook", "-C", root2, "--home", home}, &buf); err != nil {
			t.Fatalf("symlink scratch dir: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("symlink scratch dir expected silent skip, got %q", buf.String())
		}
		if entries, err := os.ReadDir(outsideDir); err != nil || len(entries) != 0 {
			t.Fatalf("symlink scratch target polluted: entries=%v err=%v", entries, err)
		}
	})

	t.Run("mid_index_failure_stays_exit_0_and_reports_error_in_json", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, ".agents", "scratch", "search.db"), 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := run([]string{"index", "--from-hook", "--json", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("index --from-hook --json on corrupt DB dir: err=%v, want fail-open nil", err)
		}
		var res struct {
			OK      bool   `json:"ok"`
			Skipped bool   `json:"skipped"`
			Error   string `json:"error"`
			Output  string `json:"output"`
		}
		if err := json.Unmarshal(buf.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		if res.OK || res.Skipped || res.Error == "" || res.Output != "" {
			t.Fatalf("unexpected error JSON = %+v (raw=%s), want ok=false skipped=false non-empty error", res, buf.String())
		}
	})

	t.Run("kill_switches_disable_index_from_hook", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()
		t.Setenv(search.EnvNoAutoIndex, "1")
		var buf bytes.Buffer
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("env kill switch: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("env kill switch expected silent skip, got %q", buf.String())
		}
		t.Setenv(search.EnvNoAutoIndex, "")

		globalNoHooks := filepath.Join(home, harness.StateDir, "no-hooks")
		if err := os.MkdirAll(filepath.Dir(globalNoHooks), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(globalNoHooks, []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("global no-hooks: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("global no-hooks expected silent skip, got %q", buf.String())
		}
		_ = os.Remove(globalNoHooks)

		projNoHooks := filepath.Join(root, ".agents", "scratch", "no-hooks")
		if err := os.MkdirAll(filepath.Dir(projNoHooks), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projNoHooks, []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"index", "--from-hook", "-C", root, "--home", home}, &buf); err != nil {
			t.Fatalf("project no-hooks: %v", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("project no-hooks expected silent skip, got %q", buf.String())
		}
	})

	t.Run("clean_tree_refresh_skips_dirty_and_runs_clean", func(t *testing.T) {
		root := initRegisterCheckoutAt(t, t.TempDir())
		home := t.TempDir()
		dbPath := filepath.Join(root, ".agents", "scratch", "search.db")

		// Dirty tree skips without creating search.db.
		if err := os.WriteFile(filepath.Join(root, "dirty.txt"), []byte("dirty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		search.RefreshIndexCleanTree(root, home)
		if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dirty tree unexpectedly created search.db: err=%v", err)
		}
		_ = os.Remove(filepath.Join(root, "dirty.txt"))

		// Clean tree builds search.db.
		search.RefreshIndexCleanTree(root, home)
		if _, err := os.Stat(dbPath); err != nil {
			t.Fatalf("clean tree refresh did not create search.db: %v", err)
		}
	})
}

func TestSessionStartIndexSpawnCLI(t *testing.T) {
	t.Setenv(search.EnvNoAutoIndex, "")
	root := initRegisterCheckoutAt(t, t.TempDir())
	home := t.TempDir()

	origSpawn := indexSpawnDetached
	origStdin := stdin
	t.Cleanup(func() {
		indexSpawnDetached = origSpawn
		stdin = origStdin
	})

	var calls int
	var gotHome, gotRoot string
	indexSpawnDetached = func(h, r string) error {
		calls++
		gotHome, gotRoot = h, r
		return nil
	}
	stdin = strings.NewReader(`{"conversationId":"conv-cli-ss","workspacePaths":["` + root + `"]}`)
	var buf bytes.Buffer
	start := time.Now()
	if err := run([]string{"hook", "session-start", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("hook session-start: %v\n%s", err, buf.String())
	}
	if calls != 1 || gotHome != home || !trail.SameDir(gotRoot, root) {
		t.Fatalf("SessionStart spawn = (calls=%d home=%q root=%q), want (1, %q, %q)", calls, gotHome, gotRoot, home, root)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("hook session-start took %v, want fast detached spawn", elapsed)
	}

	// Held lock skips detached spawn.
	unlock, held, err := search.AcquireIndexLock(root)
	if err != nil || held {
		t.Fatalf("AcquireIndexLock: held=%v err=%v", held, err)
	}
	defer unlock()
	calls = 0
	stdin = strings.NewReader(`{"conversationId":"conv-cli-ss2","workspacePaths":["` + root + `"]}`)
	buf.Reset()
	if err := run([]string{"hook", "session-start", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("hook session-start (held lock): %v", err)
	}
	if calls != 0 {
		t.Fatalf("SessionStart spawned %d times under held lock, want 0", calls)
	}
}

func TestStopIndexSpawnCLI(t *testing.T) {
	t.Setenv(search.EnvNoAutoIndex, "")
	root := initRegisterCheckoutAt(t, t.TempDir())
	home := t.TempDir()

	// Seed search.db and record a non-Go write row in read_ledger via PreToolUse write hook.
	var buf bytes.Buffer
	if err := run([]string{"index", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("index: %v\n%s", err, buf.String())
	}
	origSpawn := indexSpawnDetached
	origStdin := stdin
	t.Cleanup(func() {
		indexSpawnDetached = origSpawn
		stdin = origStdin
	})

	var calls int
	indexSpawnDetached = func(h, r string) error {
		calls++
		return nil
	}

	// Read-only conversation (no write rows) -> Stop does NOT spawn.
	stdin = strings.NewReader(`{"conversationId":"conv-stop-ro","workspacePaths":["` + root + `"]}`)
	buf.Reset()
	if err := run([]string{"hook", "stop", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("hook stop (read-only): %v\n%s", err, buf.String())
	}
	if calls != 0 {
		t.Fatalf("Stop spawned %d times for read-only conv, want 0", calls)
	}

	// Write a non-Go file via PreToolUse write_file -> records write row in read_ledger.
	docPath := filepath.Join(root, "docs", "api.md")
	stdin = strings.NewReader(`{"conversationId":"conv-stop-wr","workspacePaths":["` + root + `"],"tool_call":{"tool_name":"write_file","tool_input":"{\"Path\":\"` + docPath + `\",\"Content\":\"# API\\n\"}"}}`)
	buf.Reset()
	if err := run([]string{"hook", "pre-tool-use", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("hook pre-tool-use: %v\n%s", err, buf.String())
	}

	// Now Stop on conv-stop-wr spawns once.
	stdin = strings.NewReader(`{"conversationId":"conv-stop-wr","workspacePaths":["` + root + `"]}`)
	buf.Reset()
	if err := run([]string{"hook", "stop", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("hook stop (write-bearing): %v\n%s", err, buf.String())
	}
	if calls != 1 {
		t.Fatalf("Stop spawned %d times for write-bearing non-Go conv, want 1", calls)
	}
}

func TestIndexDefaultSpawnDetachedCmd(t *testing.T) {
	t.Parallel()
	cmd := cliIndexSpawnCmd("/usr/local/bin/fyr", "/tmp/home-a", "/tmp/repo-b")
	wantArgs := []string{"/usr/local/bin/fyr", "index", "--from-hook", "--home", "/tmp/home-a", "--dir", "/tmp/repo-b"}
	if !slices.Equal(cmd.Args, wantArgs) {
		t.Fatalf("cmd.Args = %v, want %v", cmd.Args, wantArgs)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatalf("cmd.SysProcAttr = %+v, want Setpgid=true", cmd.SysProcAttr)
	}
	if !slices.Contains(cmd.Env, harness.ChildEnv+"=1") {
		t.Fatalf("cmd.Env missing %s=1", harness.ChildEnv)
	}
	if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil {
		t.Fatalf("detached command must leave stdio nil (devnull)")
	}
}

func TestAutoRunOptionsWiresIndexRefresh(t *testing.T) {
	t.Setenv(search.EnvNoAutoIndex, "")
	root := initRegisterCheckoutAt(t, t.TempDir())
	home := t.TempDir()
	var buf bytes.Buffer
	if err := run([]string{"index", "--register", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("index --register: %v\n%s", err, buf.String())
	}
	dbPath := filepath.Join(root, ".agents", "scratch", "search.db")
	_ = os.Remove(dbPath)
	c := &runtimeCtx{home: home}
	ao := c.autoRunOptions(auto.Options{Home: home})
	if ao.Ports.IndexRefresh == nil {
		t.Fatal("autoRunOptions left Ports.IndexRefresh nil")
	}
	if err := ao.Ports.IndexRefresh(context.Background()); err != nil {
		t.Fatalf("Ports.IndexRefresh: %v", err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("auto Ports.IndexRefresh did not index registered repo: %v", err)
	}
}

func TestVerifyAndCloseRefreshIndexOnCleanTree(t *testing.T) {
	t.Setenv(search.EnvNoAutoIndex, "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".agents/scratch/*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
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
	root := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		root = resolved
	}
	home := t.TempDir()
	dbPath := filepath.Join(root, ".agents", "scratch", "search.db")

	// Clean checkout: `fyr verify --test "go version"` passes and refreshes search.db.
	var buf bytes.Buffer
	if err := run([]string{"verify", "--test", "go version", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("verify clean: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("verify on clean tree did not build search.db: %v", err)
	}

	// Remove search.db and run `fyr close` on clean tree -> refreshes search.db.
	_ = os.Remove(dbPath)
	bodyFile := filepath.Join(root, ".agents", "scratch", "close-body.md")
	if err := os.WriteFile(bodyFile, []byte("Summary of verified task.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"close", "--title", "Close test", "--body-file", bodyFile, "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("close clean: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("close on clean tree did not build search.db: %v", err)
	}

	// Dirty checkout: remove search.db and dirty tree -> verify skips index refresh.
	_ = os.Remove(dbPath)
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"verify", "--test", "go version", "-C", root, "--home", home}, &buf); err != nil {
		t.Fatalf("verify dirty: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verify on dirty tree unexpectedly created search.db: err=%v", err)
	}
}
