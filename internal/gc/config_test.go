package gc

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestGCConfigParseSpanAndDefaults(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	if !cfg.Enabled || cfg.HookInterval != "24h" || cfg.GraceWindow != "15m" || cfg.KeepEvalRuns != 3 {
		t.Fatalf("DefaultConfig() = %+v", cfg)
	}

	ttlChecks := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{"TTLSandbox", TTLSandbox, 24 * time.Hour},
		{"TTLRelease", TTLRelease, 24 * time.Hour},
		{"TTLDraft", TTLDraft, 7 * 24 * time.Hour},
		{"TTLEval", TTLEval, 7 * 24 * time.Hour},
		{"TTLPrepareSelf", TTLPrepareSelf, time.Hour},
		{"TTLTmp", TTLTmp, time.Hour},
	}
	for _, tc := range ttlChecks {
		got, err := ParseSpan(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("%s: ParseSpan(%q) = (%v, %v), want (%v, nil)", tc.name, tc.raw, got, err, tc.want)
		}
	}

	good := map[string]time.Duration{
		"0":     0,
		"0s":    0,
		"45s":   45 * time.Second,
		"15m":   15 * time.Minute,
		"24h":   24 * time.Hour,
		"7d":    7 * 24 * time.Hour,
		"3650d": 3650 * 24 * time.Hour,
	}
	for in, want := range good {
		got, err := ParseSpan(in)
		if err != nil || got != want {
			t.Errorf("ParseSpan(%q) = (%v, %v), want (%v, nil)", in, got, err, want)
		}
	}

	for _, bad := range []string{"", " 1h", "-1s", "-1d", "+1d", "+1h", "1.5d", "3651d", "abc", "7x"} {
		if _, err := ParseSpan(bad); err == nil {
			t.Errorf("ParseSpan(%q) succeeded, want error", bad)
		}
	}
	for _, tc := range []struct {
		name string
		fn   func(string) error
		ok   []string
		bad  []string
	}{
		{"ValidHookInterval", ValidHookInterval, []string{"15m", "24h", "7d"}, []string{"14m", "8d", "0s", "-1h"}},
		{"ValidGraceWindow", ValidGraceWindow, []string{"1m", "15m", "24h"}, []string{"59s", "25h", "0s", "-1m"}},
	} {
		for _, s := range tc.ok {
			if err := tc.fn(s); err != nil {
				t.Errorf("%s(%q) = %v", tc.name, s, err)
			}
		}
		for _, s := range tc.bad {
			if err := tc.fn(s); err == nil {
				t.Errorf("%s(%q) succeeded, want error", tc.name, s)
			}
		}
	}

	for _, ok := range []int{0, 3, 50} {
		if err := ValidKeepEvalRuns(ok); err != nil {
			t.Errorf("ValidKeepEvalRuns(%d) = %v", ok, err)
		}
	}
	for _, bad := range []int{-1, 51} {
		if err := ValidKeepEvalRuns(bad); err == nil {
			t.Errorf("ValidKeepEvalRuns(%d) succeeded, want error", bad)
		}
	}
}

func TestGCConfigLoadSaveStrict(t *testing.T) {
	t.Parallel()

	t.Run("missing returns not found", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cfg, found, err := LoadConfig(home)
		if err != nil || found || cfg.Enabled || len(cfg.EvalHomes) != 0 {
			t.Fatalf("LoadConfig(missing) = (%+v, %v, %v)", cfg, found, err)
		}
		if want := filepath.Join(home, harness.StateDir, "gc.json"); ConfigPath(home) != want {
			t.Errorf("ConfigPath = %s, want %s", ConfigPath(home), want)
		}
		if want := filepath.Join(home, harness.StateDir, "gc"); Dir(home) != want {
			t.Errorf("Dir = %s, want %s", Dir(home), want)
		}
	})

	t.Run("roundtrip and mode 0600", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		want := Config{
			Enabled:      false,
			HookInterval: "12h",
			GraceWindow:  "30m",
			KeepEvalRuns: 5,
			EvalHomes:    []string{filepath.Join(home, "extra-eval")},
		}
		gcMust(t, SaveConfig(home, want))
		info, err := os.Lstat(ConfigPath(home))
		gcMust(t, err)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("perm = %o, want 0600", info.Mode().Perm())
		}
		got, found, err := LoadConfig(home)
		if err != nil || !found {
			t.Fatalf("LoadConfig = (%+v, %v, %v)", got, found, err)
		}
		if got.Enabled != want.Enabled || got.HookInterval != want.HookInterval ||
			got.GraceWindow != want.GraceWindow || got.KeepEvalRuns != want.KeepEvalRuns ||
			len(got.EvalHomes) != 1 || got.EvalHomes[0] != want.EvalHomes[0] {
			t.Fatalf("LoadConfig = %+v, want %+v", got, want)
		}
	})

	t.Run("rejects malformed json cases", func(t *testing.T) {
		t.Parallel()
		badCases := []struct {
			name string
			body string
		}{
			{"duplicate key", `{"enabled":true,"enabled":false}`},
			{"unknown key", `{"enabled":true,"extra":1}`},
			{"missing enabled", `{"hook_interval":"24h"}`},
			{"null enabled", `{"enabled":null}`},
			{"null hook_interval", `{"enabled":true,"hook_interval":null}`},
			{"null grace_window", `{"enabled":true,"grace_window":null}`},
			{"null keep_eval_runs", `{"enabled":true,"keep_eval_runs":null}`},
			{"null eval_homes", `{"enabled":true,"eval_homes":null}`},
			{"null eval_homes element", `{"enabled":true,"eval_homes":["/tmp/ok",null]}`},
			{"empty eval_homes element", `{"enabled":true,"eval_homes":[""]}`},
			{"leading space eval_homes", `{"enabled":true,"eval_homes":[" /tmp/ok"]}`},
			{"trailing space eval_homes", `{"enabled":true,"eval_homes":["/tmp/ok "]}`},
			{"non-ascii space eval_homes", "{\"enabled\":true,\"eval_homes\":[\"/tmp/ok\u00a0\"]}"},
			{"relative eval_homes", `{"enabled":true,"eval_homes":["relative/path"]}`},
			{"ctrl eval_homes", `{"enabled":true,"eval_homes":["/tmp/bad\nline"]}`},
			{"float keep_eval_runs", `{"enabled":true,"keep_eval_runs":1.5}`},
			{"trailing token", `{"enabled":true}{}`},
			{"not object", `[]`},
			{"bad hook_interval", `{"enabled":true,"hook_interval":"10m"}`},
			{"bad grace_window", `{"enabled":true,"grace_window":"30s"}`},
			{"keep_eval_runs over max", `{"enabled":true,"keep_eval_runs":51}`},
			{"keep_eval_runs negative", `{"enabled":true,"keep_eval_runs":-1}`},
			{"oversized", `{"enabled":true,"hook_interval":"` + strings.Repeat("a", 5000) + `"}`},
		}
		for _, tc := range badCases {
			home := t.TempDir()
			p := ConfigPath(home)
			gcMust(t, os.MkdirAll(filepath.Dir(p), 0o700))
			gcMust(t, os.WriteFile(p, []byte(tc.body), 0o600))
			if _, _, err := LoadConfig(home); err == nil {
				t.Errorf("%s: LoadConfig succeeded, want error", tc.name)
			}
		}
	})

	t.Run("refuses symlinks on load and save", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		p := ConfigPath(home)
		gcMust(t, os.MkdirAll(filepath.Dir(p), 0o700))
		target := filepath.Join(home, "target.json")
		gcMust(t, os.WriteFile(target, []byte(`{"enabled":true}`), 0o600))
		if err := os.Symlink(target, p); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, _, err := LoadConfig(home); err == nil {
			t.Fatal("LoadConfig(symlink) succeeded, want error")
		}
		if err := SaveConfig(home, DefaultConfig()); err == nil {
			t.Fatal("SaveConfig(symlink) succeeded, want error")
		}
	})

	t.Run("refuses symlinked state dir and config parent", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"/tmp/ok ", "/tmp/ok\u00a0"} {
			if err := SaveConfig(t.TempDir(), Config{Enabled: true, HookInterval: "24h", GraceWindow: "15m", EvalHomes: []string{bad}}); err == nil {
				t.Errorf("SaveConfig(eval_homes=%q) succeeded, want error", bad)
			}
		}
		for _, useParent := range []bool{false, true} {
			home := t.TempDir()
			linkAt := filepath.Dir(ConfigPath(home))
			if useParent {
				linkAt = filepath.Dir(linkAt)
			} else {
				gcMust(t, os.MkdirAll(filepath.Dir(linkAt), 0o700))
			}
			if err := os.Symlink(t.TempDir(), linkAt); err != nil {
				t.Skipf("symlink unsupported: %v", err)
			}
			if err := SaveConfig(home, DefaultConfig()); err == nil {
				t.Fatalf("SaveConfig(symlink parent=%v) succeeded, want error", useParent)
			}
			if _, _, err := LoadConfig(home); err == nil {
				t.Fatalf("LoadConfig(symlink parent=%v) succeeded, want error", useParent)
			}
		}
	})

	t.Run("refuses fifo without blocking", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		p := ConfigPath(home)
		gcMust(t, os.MkdirAll(filepath.Dir(p), 0o700))
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		if _, _, err := LoadConfig(home); err == nil {
			t.Fatal("LoadConfig(fifo) succeeded, want error")
		}
		if err := SaveConfig(home, DefaultConfig()); err == nil {
			t.Fatal("SaveConfig(fifo) succeeded, want error")
		}
	})
}

func TestGCConfigKillSwitch(t *testing.T) {
	t.Run("env FYR_NO_AUTO_GC=1", func(t *testing.T) {
		home, repo := t.TempDir(), t.TempDir()
		t.Setenv(EnvNoAutoGC, "1")
		if !KillSwitchActive(home, repo) {
			t.Fatal("KillSwitchActive = false with FYR_NO_AUTO_GC=1")
		}
		t.Setenv(EnvNoAutoGC, "0")
		if KillSwitchActive(home, repo) {
			t.Fatal("KillSwitchActive = true with FYR_NO_AUTO_GC=0")
		}
	})

	t.Run("global and repo no-gc sentinels", func(t *testing.T) {
		t.Setenv(EnvNoAutoGC, "")
		home, repo := t.TempDir(), t.TempDir()
		if KillSwitchActive(home, repo) {
			t.Fatal("KillSwitchActive = true with no sentinels")
		}
		gcMust(t, os.MkdirAll(filepath.Dir(GlobalKillSwitchPath(home)), 0o700))
		gcMust(t, os.WriteFile(GlobalKillSwitchPath(home), []byte("1\n"), 0o600))
		if !KillSwitchActive(home, repo) {
			t.Fatal("KillSwitchActive = false with global no-gc")
		}
		home2 := t.TempDir()
		gcMust(t, os.MkdirAll(filepath.Dir(ProjectKillSwitchPath(repo)), 0o700))
		gcMust(t, os.WriteFile(ProjectKillSwitchPath(repo), []byte("1\n"), 0o600))
		if !KillSwitchActive(home2, repo) {
			t.Fatal("KillSwitchActive = false with project no-gc")
		}
	})

	t.Run("fails closed on symlink, non-dir, or unreadable state or scratch", func(t *testing.T) {
		t.Setenv(EnvNoAutoGC, "")
		checkFail := func(name, home, repo string) {
			t.Helper()
			if reason := KillSwitchReason(home, repo); reason == "" {
				t.Errorf("%s: KillSwitchReason = \"\", want non-empty fail-closed reason", name)
			}
		}
		for _, kind := range []string{"config-link", "state-link", "config-file", "state-file", "scratch-link", "repo-link"} {
			h, r := t.TempDir(), t.TempDir()
			stateDir := filepath.Join(h, harness.StateDir)
			cfgDir := filepath.Dir(stateDir)
			switch kind {
			case "config-link":
				if os.Symlink(t.TempDir(), cfgDir) != nil {
					continue
				}
			case "state-link":
				gcMust(t, os.MkdirAll(cfgDir, 0o700))
				if os.Symlink(t.TempDir(), stateDir) != nil {
					continue
				}
			case "config-file":
				gcMust(t, os.WriteFile(cfgDir, []byte("x"), 0o600))
			case "state-file":
				gcMust(t, os.MkdirAll(cfgDir, 0o700))
				gcMust(t, os.WriteFile(stateDir, []byte("x"), 0o600))
			case "scratch-link":
				gcMust(t, os.MkdirAll(filepath.Join(r, ".agents"), 0o700))
				if os.Symlink(t.TempDir(), filepath.Join(r, ".agents", "scratch")) != nil {
					continue
				}
			case "repo-link":
				r = filepath.Join(t.TempDir(), "repo-link")
				if os.Symlink(t.TempDir(), r) != nil {
					continue
				}
			}
			checkFail(kind, h, r)
		}
		if os.Geteuid() != 0 {
			for _, pair := range []struct {
				name, dir string
				isHome    bool
			}{
				{"unreadable-config", filepath.Dir(filepath.Join(t.TempDir(), harness.StateDir)), true},
				{"unreadable-agents", filepath.Join(t.TempDir(), ".agents"), false},
			} {
				gcMust(t, os.MkdirAll(pair.dir, 0o700))
				gcMust(t, os.Chmod(pair.dir, 0))
				defer func(d string) { _ = os.Chmod(d, 0o700) }(pair.dir)
				if pair.isHome {
					checkFail(pair.name, filepath.Dir(pair.dir), t.TempDir())
				} else {
					checkFail(pair.name, t.TempDir(), filepath.Dir(pair.dir))
				}
			}
		}
	})
}

func TestGCLockAndStateAndLog(t *testing.T) {
	t.Parallel()

	t.Run("state roundtrip and symlink refusal", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		st, found, err := LoadState(home)
		if err != nil || found || !st.LastAttempt.IsZero() {
			t.Fatalf("LoadState(missing) = (%+v, %v, %v)", st, found, err)
		}
		t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		want := State{LastRun: t1, LastReclaimedBytes: 4096, LastDeletedCount: 7}
		gcMust(t, SaveState(home, want))
		t2 := t1.Add(15 * time.Minute)
		gcMust(t, StampAttempt(home, t2))
		got, found, err := LoadState(home)
		if err != nil || !found {
			t.Fatalf("LoadState = (%+v, %v, %v)", got, found, err)
		}
		if !got.LastAttempt.Equal(t2) || !got.LastRun.Equal(t1) || got.LastReclaimedBytes != 4096 || got.LastDeletedCount != 7 {
			t.Fatalf("unexpected state: %+v", got)
		}

		badHome := t.TempDir()
		gcMust(t, os.MkdirAll(Dir(badHome), 0o700))
		gcMust(t, os.WriteFile(StatePath(badHome), []byte(`{"last_deleted_count":-1}`), 0o600))
		if _, _, err := LoadState(badHome); err == nil {
			t.Error("LoadState(negative count) succeeded, want error")
		}
	})

	t.Run("flock non-blocking lock", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		unlock, held, err := AcquireLock(home)
		if err != nil || held || unlock == nil {
			t.Fatalf("AcquireLock #1 = (%v, %v, %v)", unlock != nil, held, err)
		}
		defer unlock()

		unlock2, held2, err2 := AcquireLock(home)
		if err2 != nil || !held2 || unlock2 != nil {
			t.Fatalf("AcquireLock #2 = (%v, %v, %v), want (nil, true, nil)", unlock2 != nil, held2, err2)
		}

		unlock()
		unlock3, held3, err3 := AcquireLock(home)
		if err3 != nil || held3 || unlock3 == nil {
			t.Fatalf("AcquireLock #3 = (%v, %v, %v)", unlock3 != nil, held3, err3)
		}
		unlock3()
	})

	t.Run("symlinked config/gc dir and fifo lock refused", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		target := filepath.Join(home, "outside")
		gcMust(t, os.MkdirAll(target, 0o700))
		gcMust(t, os.MkdirAll(filepath.Dir(Dir(home)), 0o700))
		if err := os.Symlink(target, Dir(home)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, _, err := AcquireLock(home); err == nil {
			t.Error("AcquireLock(symlink gc dir) succeeded")
		}
		if err := SaveState(home, State{}); err == nil {
			t.Error("SaveState(symlink gc dir) succeeded")
		}

		// Symlinked <home>/.config refused across read-only and write paths.
		cfgHome := t.TempDir()
		if err := os.Symlink(t.TempDir(), filepath.Dir(filepath.Join(cfgHome, harness.StateDir))); err == nil {
			checks := []struct {
				name string
				err  error
			}{
				{"LoadState", func() error { _, _, e := LoadState(cfgHome); return e }()},
				{"ReadLog", func() error { _, _, e := ReadLog(cfgHome, 5, false); return e }()},
				{"PruneLog", PruneLog(cfgHome, time.Now())},
				{"SaveState", SaveState(cfgHome, State{})},
				{"AcquireLock", func() error { _, _, e := AcquireLock(cfgHome); return e }()},
			}
			for _, c := range checks {
				if c.err == nil {
					t.Errorf("%s(symlink .config) succeeded", c.name)
				}
			}
		}

		home2 := t.TempDir()
		gcMust(t, os.MkdirAll(Dir(home2), 0o700))
		if err := syscall.Mkfifo(LockPath(home2), 0o600); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		if _, _, err := AcquireLock(home2); err == nil {
			t.Error("AcquireLock(fifo) succeeded")
		}
	})

	t.Run("log append sanitize prune read and 16MiB cap", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if lines, found, err := ReadLog(home, 10, false); err != nil || found || len(lines) != 0 {
			t.Fatalf("ReadLog(missing) = (%v, %v, %v)", lines, found, err)
		}
		now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		gcMust(t, AppendLogAt(home, now.Add(-31*24*time.Hour), "old entry"))
		gcMust(t, AppendLogAt(home, now.Add(-time.Hour), "bad\x1b[31m\nline\x00\u202eok"))
		gcMust(t, AppendLog(home, "recent entry"))
		info, err := os.Lstat(LogPath(home))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("gc.log stat/perm = (%v, %v)", info, err)
		}
		gcMust(t, PruneLog(home, now))
		all, found, err := ReadLog(home, 0, true)
		if err != nil || !found || len(all) != 2 {
			t.Fatalf("ReadLog(all) = (%v, %v, %v), want 2", all, found, err)
		}
		for i, r := range all[0] {
			if r < 0x20 || r > 0x7e {
				t.Errorf("non-printable ASCII rune at %d: %q in %q", i, r, all[0])
			}
		}
		tail, found, err := ReadLog(home, 1, false)
		if err != nil || !found || len(tail) != 1 || !strings.Contains(tail[0], "recent entry") {
			t.Fatalf("ReadLog(tail=1) = (%v, %v, %v)", tail, found, err)
		}

		// Oversized > 16 MiB file must be refused by ReadLog/PruneLog/AppendLog.
		bigHome := t.TempDir()
		gcMust(t, os.MkdirAll(Dir(bigHome), 0o700))
		f, err := os.OpenFile(LogPath(bigHome), os.O_CREATE|os.O_WRONLY, 0o600)
		gcMust(t, err)
		gcMust(t, f.Truncate((16<<20)+1))
		_ = f.Close()
		if _, _, err := ReadLog(bigHome, 10, false); err == nil {
			t.Error("ReadLog(>16MiB) succeeded, want error")
		}
		if err := AppendLog(bigHome, "more"); err == nil {
			t.Error("AppendLog(>16MiB) succeeded, want error")
		}

		// Crossing 16 MiB cap from <= 16 MiB trims oldest lines to stay <= 16 MiB.
		capHome := t.TempDir()
		gcMust(t, os.MkdirAll(Dir(capHome), 0o700))
		seedLine := strings.Repeat("a", 1023) + "\n" // 1024 B/line
		seedData := strings.Repeat(seedLine, (16<<10)-1) + strings.Repeat("b", 900) + "\n"
		gcMust(t, os.WriteFile(LogPath(capHome), []byte(seedData), 0o600))
		gcMust(t, AppendLog(capHome, "trimmed-ok"))
		capInfo, err := os.Lstat(LogPath(capHome))
		if err != nil || capInfo.Size() > (16<<20) {
			t.Fatalf("capped log size = (%v, %v), want <= 16MiB", capInfo, err)
		}

		// Crossing 16 MiB cap without trailing newline inserts '\n' before newLine.
		nlHome := t.TempDir()
		gcMust(t, os.MkdirAll(Dir(nlHome), 0o700))
		noNL := strings.Repeat(seedLine, (16<<10)-1) + strings.Repeat("c", 1020) // no trailing \n
		gcMust(t, os.WriteFile(LogPath(nlHome), []byte(noNL), 0o600))
		gcMust(t, AppendLog(nlHome, "after-no-nl"))
		nlLines, found, err := ReadLog(nlHome, 2, false)
		if err != nil || !found || len(nlLines) != 2 || !strings.HasPrefix(nlLines[0], "cccc") || !strings.Contains(nlLines[1], "after-no-nl") {
			t.Fatalf("ReadLog(no-nl rewrite) = (%q, %v, %v)", nlLines, found, err)
		}

		// gcWriteAtomic refuses missing dir and symlinked dest.
		atomicDir := t.TempDir()
		if err := gcWriteAtomic(filepath.Join(atomicDir, "missing-sub", "f.txt"), []byte("x")); err == nil {
			t.Error("gcWriteAtomic(missing dir) succeeded, want error")
		}
		symDest := filepath.Join(atomicDir, "sym.txt")
		if err := os.Symlink(filepath.Join(atomicDir, "real.txt"), symDest); err == nil {
			if err := gcWriteAtomic(symDest, []byte("x")); err == nil {
				t.Error("gcWriteAtomic(symlink dest) succeeded, want error")
			}
		}
	})
}

func gcMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestGCHookThrottleAndDaily(t *testing.T) {
	t.Setenv(EnvNoAutoGC, "")
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	t.Run("missing config defaults ON", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		cfg, ok := ShouldRunFromHook(home, repo, now)
		if !ok || !cfg.Enabled || cfg.HookInterval != "24h" {
			t.Fatalf("ShouldRunFromHook(missing config) = (%+v, %v), want enabled default", cfg, ok)
		}
		if !ShouldRunDaily(home, repo, now) {
			t.Fatal("ShouldRunDaily(missing config/state) = false, want true")
		}
	})

	t.Run("hook throttle respects StampAttempt and hook_interval", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		gcMust(t, StampAttempt(home, now.Add(-23*time.Hour)))
		if _, ok := ShouldRunFromHook(home, repo, now); ok {
			t.Fatal("ShouldRunFromHook allowed within 24h interval")
		}
		if _, ok := ShouldRunFromHook(home, repo, now.Add(2*time.Hour)); !ok {
			t.Fatal("ShouldRunFromHook denied after 24h interval elapsed")
		}
		// Future LastAttempt throttles fail-closed.
		gcMust(t, StampAttempt(home, now.Add(time.Hour)))
		if _, ok := ShouldRunFromHook(home, repo, now); ok {
			t.Fatal("ShouldRunFromHook allowed with future LastAttempt")
		}
	})

	t.Run("daily check respects state.last_run >= 24h", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		gcMust(t, SaveState(home, State{LastRun: now.Add(-23 * time.Hour)}))
		if ShouldRunDaily(home, repo, now) {
			t.Fatal("ShouldRunDaily allowed before 24h")
		}
		if !ShouldRunDaily(home, repo, now.Add(time.Hour)) {
			t.Fatal("ShouldRunDaily denied at 24h")
		}
	})

	t.Run("corrupt config, disabled config, kill switch, corrupt state fail closed", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		p := ConfigPath(home)
		gcMust(t, os.MkdirAll(filepath.Dir(p), 0o700))
		gcMust(t, os.WriteFile(p, []byte("{corrupt"), 0o600))
		if _, ok := ShouldRunFromHook(home, repo, now); ok || ShouldRunDaily(home, repo, now) {
			t.Fatal("allowed with corrupt gc.json")
		}
		disabled := DefaultConfig()
		disabled.Enabled = false
		gcMust(t, SaveConfig(home, disabled))
		if _, ok := ShouldRunFromHook(home, repo, now); ok || ShouldRunDaily(home, repo, now) {
			t.Fatal("allowed when disabled")
		}
		gcMust(t, SaveConfig(home, DefaultConfig()))
		gcMust(t, os.WriteFile(GlobalKillSwitchPath(home), []byte("1"), 0o600))
		if _, ok := ShouldRunFromHook(home, repo, now); ok || ShouldRunDaily(home, repo, now) {
			t.Fatal("allowed with kill switch")
		}

		// Clear kill switch, corrupt state.json.
		gcMust(t, os.Remove(GlobalKillSwitchPath(home)))
		gcMust(t, os.MkdirAll(Dir(home), 0o700))
		gcMust(t, os.WriteFile(StatePath(home), []byte("{corrupt"), 0o600))
		if _, ok := ShouldRunFromHook(home, repo, now); ok || ShouldRunDaily(home, repo, now) {
			t.Fatal("allowed with corrupt state.json")
		}
	})
}
