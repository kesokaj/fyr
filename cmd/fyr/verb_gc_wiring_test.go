package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/gate"
	"github.com/kesokaj/fyr/internal/gc"
)

func TestCloseClearsConversationCompactLedger(t *testing.T) {
	t.Parallel()
	repo := recordRepoDir(t)
	home := t.TempDir()
	// Create a valid fresh verify.stamp for the clean repo.
	if _, err := gate.Verify(t.Context(), gate.VerifyOptions{Dir: repo, TestCmd: "true"}); err != nil {
		t.Fatalf("gate.Verify: %v", err)
	}
	convA := "11111111-1111-4111-8111-111111111111"
	convB := "22222222-2222-4222-8222-222222222222"
	for _, cid := range []string{convA, convB} {
		if _, err := gate.SaveCheckpoint(gate.CheckpointSaveOptions{
			Dir: repo, Home: home, ConvID: cid, Next: "continue work",
		}); err != nil {
			t.Fatalf("SaveCheckpoint(%s): %v", cid, err)
		}
	}
	ledgerA := filepath.Join(repo, ".agents", "scratch", "compact-ledger-"+convA+".md")
	ledgerB := filepath.Join(repo, ".agents", "scratch", "compact-ledger-"+convB+".md")
	if _, err := os.Lstat(ledgerA); err != nil {
		t.Fatalf("ledgerA missing before close: %v", err)
	}

	bodyFile := filepath.Join(repo, ".agents", "scratch", "close-handoff.md")
	if err := os.WriteFile(bodyFile, []byte("# Handoff\n\nDone.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreEnv := withCLITestOverride(home, func(ov *cliTestOverride) {
		env := make(map[string]string, len(ov.env)+1)
		for k, v := range ov.env {
			env[k] = v
		}
		env[convEnvConvID] = convA
		ov.env = env
	})
	t.Cleanup(restoreEnv)
	var out bytes.Buffer
	if err := run([]string{"close", "--title", "Close with convID", "--body-file", bodyFile, "--home", home, "--dir", repo}, &out); err != nil {
		t.Fatalf("fyr close: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(ledgerA); !os.IsNotExist(err) {
		t.Errorf("active conversation ledger %s still exists after close: %v", ledgerA, err)
	}
	if _, err := os.Lstat(ledgerB); err != nil {
		t.Errorf("other conversation ledger %s was removed by close: %v", ledgerB, err)
	}
}

func TestSessionStartGC(t *testing.T) {
	t.Parallel()
	runSessionStartHook := func(t *testing.T, home, repo string) {
		t.Helper()
		restoreIn := withCLITestOverride(home, func(ov *cliTestOverride) {
			ov.stdin = strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"sess-gc-1","cwd":` + `"` + repo + `"}`)
		})
		defer restoreIn()
		var out bytes.Buffer
		if err := run([]string{"hook", "session-start", "--home", home, "--dir", repo}, &out); err != nil {
			t.Fatalf("hook session-start: %v\n%s", err, out.String())
		}
	}

	t.Run("spawns once and throttles within hook_interval", func(t *testing.T) {
		t.Parallel()
		repo, home := makeGCScratchRepo(t)
		var spawns [][2]string
		withGCTestOverride(t, home, func(ov *gcTestOverride) {
			ov.spawnDetached = func(h, r string) error {
				spawns = append(spawns, [2]string{h, r})
				return nil
			}
		})

		runSessionStartHook(t, home, repo)
		if len(spawns) != 1 || spawns[0][0] != home || spawns[0][1] != repo {
			t.Fatalf("first session-start spawns = %v, want 1 spawn for (%s, %s)", spawns, home, repo)
		}
		st, found, err := gc.LoadState(home)
		if err != nil || !found || st.LastAttempt.IsZero() {
			t.Fatalf("gc state after spawn: found=%v err=%v st=%+v", found, err, st)
		}

		// Immediate second call within 24h must throttle.
		runSessionStartHook(t, home, repo)
		if len(spawns) != 1 {
			t.Errorf("second session-start spawned again: %d spawns", len(spawns))
		}
	})

	t.Run("suppresses under FYR_NO_AUTO_GC, kill switches, and gc off", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			setup func(t *testing.T, home, repo string)
		}{
			{"env", func(t *testing.T, home, _ string) {
				withGCTestOverride(t, home, func(ov *gcTestOverride) {
					ov.env = func(k string) string {
						if k == gc.EnvNoAutoGC {
							return "1"
						}
						return os.Getenv(k)
					}
				})
			}},
			{"global_no_gc", func(t *testing.T, home, _ string) {
				p := gc.GlobalKillSwitchPath(home)
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.WriteFile(p, []byte("1\n"), 0o600)
			}},
			{"project_no_gc", func(t *testing.T, _, repo string) {
				_ = os.WriteFile(gc.ProjectKillSwitchPath(repo), []byte("1\n"), 0o600)
			}},
			{"gc_off", func(t *testing.T, home, _ string) {
				cfg := gc.DefaultConfig()
				cfg.Enabled = false
				if err := gc.SaveConfig(home, cfg); err != nil {
					t.Fatal(err)
				}
			}},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo, home := makeGCScratchRepo(t)
				tc.setup(t, home, repo)
				spawned := 0
				withGCTestOverride(t, home, func(ov *gcTestOverride) {
					ov.spawnDetached = func(string, string) error { spawned++; return nil }
				})

				runSessionStartHook(t, home, repo)
				if spawned != 0 {
					t.Errorf("session-start spawned %d times despite %s suppression", spawned, tc.name)
				}
			})
		}
	})
}

func TestAutoDailyGC(t *testing.T) {
	t.Run("runs daily GC once per 24h while holding auto.lock", func(t *testing.T) {
		repo := scratchClone(t)
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, ".agents", "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, _ = autoHome(t)
		// Enable auto in this home with empty/clean config.
		if err := os.MkdirAll(filepath.Dir(auto.ConfigPath(home)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(auto.ConfigPath(home), []byte(`{"enabled":true,"conversation_idle":"1h"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Create an expired labeled scratch file in repo.
		expired := filepath.Join(repo, ".agents", "scratch", "auto-expired.md")
		if err := os.WriteFile(expired, []byte("old draft\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTS := time.Now().UTC().Add(-48 * time.Hour)
		if err := gc.MarkFile(repo, expired, gc.ManifestEntry{
			Producer: "record-get", CreatedAt: oldTS.Format(time.RFC3339), TTL: "1h",
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(expired, oldTS, oldTS); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		ctx := &runtimeCtx{home: home, repoFlag: repo, out: &out}
		opts := ctx.autoRunOptions(auto.Options{
			Home: home, Out: &out, Now: func() time.Time { return time.Now().UTC() },
		})
		// Disable heavy pre-sweep/dream/install/metrics callbacks so this focuses on finishSweep + daily GC under auto.lock.
		opts.Ingest = nil
		opts.Dream = nil
		opts.Report = nil
		opts.Install = nil
		opts.Metrics = nil
		if err := auto.Run(opts, false); err != nil {
			t.Fatalf("first auto.Run: %v\n%s", err, out.String())
		}
		if _, err := os.Lstat(expired); !os.IsNotExist(err) {
			t.Errorf("expired labeled scratch file still exists after first auto.Run: %v", err)
		}
		st, found, err := gc.LoadState(home)
		if err != nil || !found || st.LastRun.IsZero() {
			t.Fatalf("gc state after first auto.Run: found=%v err=%v st=%+v", found, err, st)
		}

		// Second auto.Run within 24h must skip daily GC (newly planted expired file stays).
		second := filepath.Join(repo, ".agents", "scratch", "auto-second.md")
		if err := os.WriteFile(second, []byte("second draft\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := gc.MarkFile(repo, second, gc.ManifestEntry{
			Producer: "record-get", CreatedAt: oldTS.Format(time.RFC3339), TTL: "1h",
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(second, oldTS, oldTS); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := auto.Run(opts, false); err != nil {
			t.Fatalf("second auto.Run: %v\n%s", err, out.String())
		}
		if _, err := os.Lstat(second); err != nil {
			t.Errorf("second auto.Run within 24h unexpectedly ran GC and deleted %s: %v", second, err)
		}
	})

	t.Run("skips daily GC when FYR_NO_AUTO_GC=1", func(t *testing.T) {
		repo, home := makeGCScratchRepo(t)
		t.Setenv(gc.EnvNoAutoGC, "1")
		expired := filepath.Join(repo, ".agents", "scratch", "suppressed.md")
		if err := os.WriteFile(expired, []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTS := time.Now().UTC().Add(-48 * time.Hour)
		if err := gc.MarkFile(repo, expired, gc.ManifestEntry{
			Producer: "record-get", CreatedAt: oldTS.Format(time.RFC3339), TTL: "1h",
		}); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(expired, oldTS, oldTS)

		if err := autoRunDailyGC(home, repo, time.Now().UTC()); err != nil {
			t.Fatalf("autoRunDailyGC with FYR_NO_AUTO_GC=1: %v", err)
		}
		if _, err := os.Lstat(expired); err != nil {
			t.Errorf("autoRunDailyGC deleted file despite FYR_NO_AUTO_GC=1: %v", err)
		}
	})
}

func TestGCFromHookRepoRootErrorFailOpen(t *testing.T) {
	home := t.TempDir()
	missingDir := filepath.Join(t.TempDir(), "removed-repo")
	notADir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Must-fail: manual run, status, and adopt exit 1 on missing/non-dir --dir.
	for _, tc := range [][]string{
		{"gc", "run", "--scope", "project", "--home", home, "--dir", missingDir},
		{"gc", "run", "--scope", "project", "--home", home, "--dir", notADir},
		{"gc", "status", "--home", home, "--dir", missingDir},
		{"gc", "adopt", "--scope", "project", "--home", home, "--dir", missingDir},
	} {
		if out, c := runGCCmd(t, tc...); c != 1 {
			t.Errorf("%v: exit %d, want 1\n%s", tc, c, out)
		}
	}
	if out, c := runGCCmd(t, "gc", "run", "--scope", "project", "--json", "--home", home, "--dir", missingDir); c != 1 {
		t.Fatalf("manual --json missing --dir: exit %d, want 1\n%s", c, out)
	} else if obj := mustJSONObject(t, "manual missing --dir", out); obj["ok"] != false || obj["error"] == "" {
		t.Errorf("manual --json missing --dir = %v, want ok=false with error", obj)
	}

	// Fail-open: --from-hook exits 0 on missing/non-dir --dir (silent text, skipped=true JSON).
	for _, dir := range []string{missingDir, notADir} {
		if out, c := runGCCmd(t, "gc", "run", "--from-hook", "--scope", "project", "--home", home, "--dir", dir); c != 0 || strings.TrimSpace(out) != "" {
			t.Errorf("--from-hook dir=%s: exit=%d out=%q, want exit 0 empty output", dir, c, out)
		}
		out, c := runGCCmd(t, "gc", "run", "--from-hook", "--scope", "project", "--json", "--home", home, "--dir", dir)
		if c != 0 {
			t.Fatalf("--from-hook --json dir=%s: exit %d, want 0\n%s", dir, c, out)
		}
		obj := mustJSONObject(t, "--from-hook --json bad --dir", out)
		if obj["ok"] != true || obj["skipped"] != true || obj["error"] == "" {
			t.Errorf("--from-hook --json dir=%s = %v, want ok=true skipped=true non-empty error", dir, obj)
		}
	}

	// Usage errors still exit 2 even when --from-hook and missing --dir are combined.
	for _, bad := range [][]string{
		{"gc", "run", "--from-hook", "--scope", "project,", "--home", home, "--dir", missingDir},
		{"gc", "run", "--from-hook", "--scope", "tmp", "--home", home, "--dir", missingDir},
		{"gc", "run", "--from-hook", "--scope", "bogus", "--home", home, "--dir", missingDir},
		{"gc", "run", "--from-hook", "--eval-home", "", "--home", home, "--dir", missingDir},
	} {
		if out, c := runGCCmd(t, bad...); c != 2 {
			t.Errorf("%v: exit %d, want 2\n%s", bad, c, out)
		}
	}

	// Deleted cwd without --dir: manual exits 1, --from-hook fails open exit 0.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	goneDir := filepath.Join(t.TempDir(), "gone-cwd")
	if err := os.MkdirAll(goneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(goneDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Remove(goneDir); err != nil {
		t.Fatal(err)
	}
	if _, wdErr := os.Getwd(); wdErr != nil {
		if out, c := runGCCmd(t, "gc", "run", "--scope", "project", "--home", home); c != 1 {
			t.Errorf("manual deleted cwd: exit %d, want 1\n%s", c, out)
		}
		out, c := runGCCmd(t, "gc", "run", "--from-hook", "--scope", "project", "--json", "--home", home)
		if c != 0 {
			t.Fatalf("--from-hook deleted cwd: exit %d, want 0\n%s", c, out)
		}
		if obj := mustJSONObject(t, "--from-hook deleted cwd", out); obj["ok"] != true || obj["skipped"] != true {
			t.Errorf("--from-hook deleted cwd json = %v, want ok=true skipped=true", obj)
		}
	}
}
