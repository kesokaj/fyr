package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/trail"
)

// stubAutoManagers puts recording systemctl/launchctl shims first on PATH so
// the real user service manager is never reached (R6).
func stubAutoManagers(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	for _, m := range []string{"systemctl", "launchctl"} {
		if err := os.WriteFile(filepath.Join(bin, m), []byte("#!/bin/sh\necho \"$*\" >> \""+calls+"\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return calls
}

// autoHome is a scratch home with a binary and recording service managers
// first on PATH: the real user manager is never reached (R6).
func autoHome(t *testing.T) (home, calls string) {
	t.Helper()
	home = t.TempDir()
	calls = stubAutoManagers(t)
	binPath := filepath.Join(home, harness.BinPath)
	os.MkdirAll(filepath.Dir(binPath), 0o755)
	os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755)
	return home, calls
}

func TestAutoVerbOnStatusRunOff(t *testing.T) {
	home, _ := autoHome(t)
	var out bytes.Buffer
	if err := run([]string{"auto", "on", "--conversation-idle", "7d", "--home", home}, &out); err != nil {
		t.Fatalf("on: %v, %s", err, out.String())
	}
	c, found, err := auto.Load(home)
	if err != nil || !found || c != (auto.Config{Enabled: true, ConversationIdle: "7d"}) {
		t.Fatalf("%+v, %v, %v", c, found, err)
	}
	out.Reset()
	if err := run([]string{"auto", "run", "--home", home}, &out); err != nil {
		t.Fatalf("run: %v, %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "status", "--home", home}, &out); err != nil || !strings.Contains(out.String(), "auto       on; timer installed\n") || !strings.Contains(out.String(), "stale after 7d") {
		t.Fatalf("status: %v, %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "off", "--home", home}, &out); err != nil || out.String() != "auto off\n" {
		t.Fatalf("off: %v, %q", err, out.String())
	}
}

func TestAutoVerbUsage(t *testing.T) {
	home, calls := autoHome(t)
	for name, args := range map[string][]string{
		"bare":                 {"auto"},
		"unknown":              {"auto", "maybe"},
		"two":                  {"auto", "on", "off"},
		"conv-idle on off":     {"auto", "off", "--conversation-idle", "2h"},
		"conv-idle on run":     {"auto", "run", "--conversation-idle", "2h"},
		"conv-idle bare dry":   {"auto", "--dry-run", "--conversation-idle", "2h"},
		"dry-run on status":    {"auto", "status", "--dry-run"},
		"force on status":      {"auto", "status", "--force"},
		"force on on":          {"auto", "on", "--force"},
		"force on off":         {"auto", "off", "--force"},
		"force on log":         {"auto", "log", "--force"},
		"short idle":           {"auto", "on", "--conversation-idle", "4m"},
		"long idle":            {"auto", "on", "--conversation-idle", "8d"},
		"empty idle":           {"auto", "on", "--conversation-idle="},
		"bad idle":             {"auto", "on", "--conversation-idle", "soon"},
		"log neg lines":        {"auto", "log", "--lines", "-1"},
		"log zero lines":       {"auto", "log", "--lines", "0"},
		"log lines and all":    {"auto", "log", "--lines", "10", "--all"},
		"log dry-run":          {"auto", "log", "--dry-run"},
		"status with lines":    {"auto", "status", "--lines", "5"},
		"retired level":        {"auto", "on", "--level", "harness"},
		"retired project-idle": {"auto", "on", "--project-idle", "6h"},
		"retired user-idle":    {"auto", "on", "--user-idle", "15m"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(append(args, "--home", home), &out)
			if exitOf(err) != 2 || !strings.Contains(out.String(), "fyr auto") {
				t.Errorf("exit %d, %q", exitOf(err), out.String())
			}
		})
	}
	if _, found, _ := auto.Load(home); found {
		t.Error("a usage error wrote the config")
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Error("a usage error reached the service manager")
	}
}

// Retired --level / --project-idle / --user-idle flags are refused with exit 2
// (ADR-537 D5), canonical --conversation-idle succeeds, and auto on requires
// no harness checkout.
func TestAutoVerbRetiredFlagsAndNoCheckoutGate(t *testing.T) {
	home, calls := autoHome(t)
	for _, tc := range []struct {
		name string
		flag string
		val  string
	}{
		{"level", "level", "harness"},
		{"project-idle", "project-idle", "6h"},
		{"user-idle", "user-idle", "15m"},
	} {
		t.Run("rejects_"+tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run([]string{"auto", "on", "--" + tc.flag, tc.val, "--home", home}, &out)
			wantMsg := "flag provided but not defined: -" + tc.flag
			if exitOf(err) != 2 || !strings.Contains(out.String(), wantMsg) {
				t.Fatalf("auto on --%s: exit %d, want 2 with %q:\n%s", tc.flag, exitOf(err), wantMsg, out.String())
			}
		})
	}
	if _, found, _ := auto.Load(home); found {
		t.Fatal("retired auto flag wrote auto.json")
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("retired auto flag reached the service manager")
	}

	var out bytes.Buffer
	if err := run([]string{"auto", "on", "--conversation-idle", "2h", "--home", home}, &out); err != nil {
		t.Fatalf("canonical auto on: %v, %s", err, out.String())
	}
	if c, found, err := auto.Load(home); err != nil || !found || c != (auto.Config{Enabled: true, ConversationIdle: "2h"}) {
		t.Fatalf("config after canonical auto on: %+v, %v, %v", c, found, err)
	}
	for name, args := range map[string][]string{
		"plain dir": {"--repo", t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			out.Reset()
			if err := run(append([]string{"auto", "on", "--home", home}, args...), &out); err != nil {
				t.Fatalf("auto on without harness checkout: %v\n%s", err, out.String())
			}
		})
	}
	t.Run("release binary", func(t *testing.T) {
		restore := withCLITestOverride(home, func(ov *cliTestOverride) {
			ov.version = "v9.9.9"
		})
		defer restore()
		out.Reset()
		if err := run([]string{"auto", "on", "--home", home}, &out); err != nil {
			t.Fatalf("auto on in release binary: %v\n%s", err, out.String())
		}
	})
}

func TestAutoVerbCorruptConfig(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	os.MkdirAll(filepath.Dir(auto.ConfigPath(home)), 0o700)
	os.WriteFile(auto.ConfigPath(home), []byte("garbage"), 0o600)
	for _, sub := range []string{"run", "status"} {
		var out bytes.Buffer
		if err := run([]string{"auto", sub, "--home", home}, &out); exitOf(err) != 1 || !strings.Contains(out.String(), "; run fyr auto off or on") {
			t.Errorf("%s: exit %d, %q", sub, exitOf(err), out.String())
		}
	}
	var out bytes.Buffer
	if err := run([]string{"auto", "off", "--home", home}, &out); err != nil {
		t.Errorf("off: %v, %q", err, out.String())
	}
}

// R4: uninstall takes the timer and leaves the config and the data, and a dry
// run only says so. The dream's timer goes on its own terms.
func TestUninstallRemovesAutoTimerKeepsItsFiles(t *testing.T) {
	home, calls := autoHome(t)
	var out bytes.Buffer
	if err := run([]string{"auto", "on", "--conversation-idle", "2h", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"auto", "run", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	os.Remove(calls)
	out.Reset()
	run([]string{"uninstall", "--dry-run", "--home", home}, &out)
	if !strings.Contains(out.String(), "would remove the auto timer") {
		t.Errorf("dry run: %s", out.String())
	}
	if !auto.TimerInstalledHere(home, runtime.GOOS) {
		t.Error("a dry run removed the timer")
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Error("a dry run called the service manager")
	}
	out.Reset()
	run([]string{"uninstall", "--home", home}, &out)
	if !strings.Contains(out.String(), "removed the auto timer") {
		t.Errorf("uninstall: %s", out.String())
	}
	if auto.TimerInstalledHere(home, runtime.GOOS) {
		t.Error("the timer stayed")
	}
	if c, found, err := auto.Load(home); err != nil || !found || c.ConversationIdle != "2h" {
		t.Errorf("auto.json: %+v, %v, %v", c, found, err)
	}
	if _, err := os.Stat(filepath.Join(home, harness.StateDir, "auto", "auto.log")); err != nil {
		t.Errorf("auto/ went: %v", err)
	}
}

func TestStatusAutoLine(t *testing.T) {
	stubAutoManagers(t)
	home := copyInstallFixture(t)
	var out bytes.Buffer
	run([]string{"status", "--home", home}, &out)
	if !strings.Contains(out.String(), "\nauto       off\n") {
		t.Errorf("off:\n%s", out.String())
	}
	if err := run([]string{"auto", "on", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	run([]string{"status", "--home", home}, &out)
	if !strings.Contains(out.String(), "\nauto       on, stale after 1h; timer installed; never run\n") {
		t.Errorf("on:\n%s", out.String())
	}
}

// A failed stop of auto's timer or a legacy dream timer stops nothing else,
// and the exit status says so.
func TestUninstallGoesOnWhenTheAutoTimerFails(t *testing.T) {
	t.Setenv(harness.ChildEnv, "1")
	home, _ := autoHome(t)
	var out bytes.Buffer
	if err := run([]string{"install", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"auto", "on", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	timerFilesFor(t, home)
	bin := t.TempDir()
	for _, m := range []string{"systemctl", "launchctl"} {
		os.WriteFile(filepath.Join(bin, m), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out.Reset()
	err := run([]string{"uninstall", "--home", home}, &out)
	if runtime.GOOS == "linux" && err == nil {
		t.Error("a failed stop went unsaid")
	}
	if _, serr := os.Stat(filepath.Join(home, harness.BinPath)); !os.IsNotExist(serr) {
		t.Error("the rest of the uninstall did not run")
	}
}

func TestUninstallJoinsTimerAndHarnessErrors(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("StrictStop timer failure applies on linux")
	}
	t.Setenv(harness.ChildEnv, "1")
	home, _ := autoHome(t)
	var out bytes.Buffer
	if err := run([]string{"install", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"auto", "on", "--home", home}, &out); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, harness.StateDir, "state.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out.Reset()
	err := run([]string{"uninstall", "--home", home}, &out)
	if err == nil || !strings.Contains(err.Error(), "systemctl") {
		t.Fatalf("uninstall err = %v, want joined error naming both systemctl and state.json", err)
	}
}

func TestAutoDreamHarnessRepoResolution(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := t.TempDir()
	if got := autoDreamHarnessRepo("", home, repo); got != "" {
		t.Fatalf("uninstalled home leaked %q, want empty", got)
	}
	if opts := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home}); opts.Repo != "" {
		t.Fatalf("uninstalled autoRunOptions().Repo = %q, want empty", opts.Repo)
	}
	if got := autoDreamHarnessRepo(repo, home, repo); got != repo {
		t.Fatalf("explicit --repo = %q, want %q", got, repo)
	}
	checkout := repoRoot(t)
	if opts := (&runtimeCtx{home: home, repoFlag: checkout}).autoRunOptions(auto.Options{Home: home}); opts.Repo == "" {
		t.Fatalf("explicit --repo autoRunOptions().Repo is empty")
	}
	restoreRepo := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{"FYR_REPO": repo}
	})
	defer restoreRepo()
	if got := autoDreamHarnessRepo("", home, repo); got != repo {
		t.Fatalf("FYR_REPO = %q, want %q", got, repo)
	}
	restoreCheckout := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{"FYR_REPO": checkout}
	})
	defer restoreCheckout()
	if opts := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home}); opts.Repo == "" {
		t.Fatalf("FYR_REPO autoRunOptions().Repo is empty")
	}
}

func TestAutoDreamHarnessRepoIgnoresUnrelatedCWDCheckout(t *testing.T) {
	home := t.TempDir()
	legitRepo := checkoutShaped(t)
	unrelatedRepo := checkoutShaped(t)
	if err := harness.SaveState(home, harness.State{Repo: legitRepo}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	t.Setenv("FYR_REPO", "")
	t.Chdir(unrelatedRepo)

	if got := autoDreamHarnessRepo("", home, unrelatedRepo); got != "" {
		t.Fatalf("autoDreamHarnessRepo leaked unrelated CWD repo %q, want empty", got)
	}
	opts := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home})
	if !trail.SameDir(opts.Repo, legitRepo) || trail.SameDir(opts.Repo, unrelatedRepo) {
		t.Fatalf("autoRunOptions().Repo = %q, want %q (not %q)", opts.Repo, legitRepo, unrelatedRepo)
	}

	// Missing/invalid st.Repo must return "" and never fall back to unrelated CWD checkout.
	if err := harness.SaveState(home, harness.State{Repo: filepath.Join(t.TempDir(), "missing")}); err != nil {
		t.Fatalf("SaveState missing: %v", err)
	}
	if opts := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home}); opts.Repo != "" {
		t.Fatalf("missing st.Repo leaked CWD repo %q, want empty", opts.Repo)
	}
	for _, repoVal := range []string{"", harness.ZipPrefix + "sha256:abcd;verified v1.0.0"} {
		if err := harness.SaveState(home, harness.State{Repo: repoVal}); err != nil {
			t.Fatalf("SaveState(%q): %v", repoVal, err)
		}
		if opts := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home}); opts.Repo != "" {
			t.Fatalf("origin %q leaked CWD repo %q, want empty", repoVal, opts.Repo)
		}
	}
}

func TestAutoLogSubverb(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	var out bytes.Buffer
	if err := run([]string{"auto", "log", "--home", home}, &out); err != nil || out.String() != "no auto log yet\n" {
		t.Fatalf("absent log: err=%v out=%q", err, out.String())
	}

	logPath := filepath.Join(home, harness.StateDir, "auto", "auto.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	var content strings.Builder
	for i := 1; i <= 60; i++ {
		content.WriteString("2026-11-20T10:00:00Z item-")
		if i < 10 {
			content.WriteByte('0')
		} else {
			content.WriteByte(byte('0' + i/10))
		}
		content.WriteByte(byte('0' + i%10))
		content.WriteByte('\n')
	}
	if err := os.WriteFile(logPath, []byte(content.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := run([]string{"auto", "log", "--home", home}, &out); err != nil {
		t.Fatalf("auto log default: %v", err)
	}
	got50 := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(got50) != 50 || !strings.HasSuffix(got50[0], "item-11") || !strings.HasSuffix(got50[49], "item-60") {
		t.Fatalf("default count=%d first=%q last=%q", len(got50), got50[0], got50[len(got50)-1])
	}

	out.Reset()
	if err := run([]string{"auto", "log", "--lines", "5", "--home", home}, &out); err != nil {
		t.Fatalf("auto log --lines 5: %v", err)
	}
	if got5 := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n"); len(got5) != 5 || !strings.HasSuffix(got5[0], "item-56") {
		t.Fatalf("--lines 5 = %v", got5)
	}

	out.Reset()
	if err := run([]string{"auto", "log", "--all", "--home", home}, &out); err != nil {
		t.Fatalf("auto log --all: %v", err)
	}
	if gotAll := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n"); len(gotAll) != 60 {
		t.Fatalf("--all count = %d, want 60", len(gotAll))
	}

	// Symlinked auto.log is refused via O_NOFOLLOW (exit 1).
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	sec := filepath.Join(t.TempDir(), "secret.log")
	if err := os.WriteFile(sec, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sec, logPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"auto", "log", "--home", home}, &out); exitOf(err) != 1 || strings.Contains(out.String(), "secret") {
		t.Fatalf("symlinked log: exit=%d out=%q, want exit 1", exitOf(err), out.String())
	}
}

func TestAutoRunForceAndHelp(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	var out bytes.Buffer
	if err := run([]string{"auto", "run", "--force", "--dry-run", "--home", home}, &out); err != nil {
		t.Fatalf("auto run --force --dry-run: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "--help"}, &out); err != nil {
		t.Fatalf("auto --help: %v", err)
	}
	if !strings.Contains(out.String(), "[--force]") || !strings.Contains(out.String(), "cooldown") {
		t.Errorf("auto --help missing --force/cooldown docs:\n%s", out.String())
	}
}

func TestVerbAutoStatusInstallPendingBanner(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeAutoEnabledConfig(t, home, "1h")
	var out bytes.Buffer
	autoDir := filepath.Join(home, harness.StateDir, "auto")
	if err := os.MkdirAll(autoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	runsJSON := `{"date":"2026-11-22","model_runs":1,"install_pending":true,"install_pending_sha":"abc1234"}`
	if err := os.WriteFile(filepath.Join(autoDir, "runs.json"), []byte(runsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"auto", "status", "--home", home}, &out); err != nil {
		t.Fatalf("auto status: %v\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "install") || !strings.Contains(got, "pending") || !strings.Contains(got, "abc1234") || !strings.Contains(got, "fyr install") {
		t.Fatalf("fyr auto status missing install pending banner:\n%s", got)
	}
	if err := harness.SaveState(home, harness.State{Commit: "abc123456789"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"auto", "status", "--home", home}, &out); err != nil {
		t.Fatalf("auto status after matching install: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "install    pending") {
		t.Fatalf("fyr auto status kept install pending banner after matching InstalledCommit:\n%s", out.String())
	}
}

func TestAutoPortsWiring(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	ports := autoPorts(vocabulary())
	if ports.CheckRepo == nil || ports.InstalledCommit == nil || ports.ParseUsage == nil ||
		ports.PickModel == nil || ports.ReadTrackedSuite == nil || ports.ReadSuiteFile == nil ||
		ports.ParseSuite == nil || ports.CapsuleDeps == nil || ports.ReadAgyConversations == nil ||
		ports.NewFence == nil {
		t.Fatalf("autoPorts returned nil adapter(s): %+v", ports)
	}
	if got := ports.InstalledCommit(home); got != "" {
		t.Errorf("InstalledCommit(empty) = %q, want empty", got)
	}
	if err := harness.SaveState(home, harness.State{Commit: "deadbeef"}); err != nil {
		t.Fatal(err)
	}
	if got := ports.InstalledCommit(home); got != "deadbeef" {
		t.Errorf("InstalledCommit = %q, want deadbeef", got)
	}
	if got := ports.PickModel(home, "builder"); got != "" {
		t.Errorf("PickModel(empty) = %q, want empty", got)
	}
	if _, err := ports.ParseUsage("not valid usage output"); err == nil {
		t.Error("ParseUsage(invalid) = nil, want error")
	}
	pools, err := ports.ParseUsage("Gemini\tWeekly Limit Remaining\t70%\t2026-11-29T00:00:00Z\nGemini\tFive Hour Limit Remaining\t80%\t2026-11-22T23:00:00Z\n")
	if err != nil || len(pools) != 1 || pools[0].Five != 80 || pools[0].Week != 70 {
		t.Fatalf("ParseUsage(valid) = %+v, %v", pools, err)
	}
	if _, err := ports.ReadSuiteFile(filepath.Join(home, "missing.md")); err == nil {
		t.Error("ReadSuiteFile(missing) = nil, want error")
	}
	deps := ports.CapsuleDeps("s1", "p1")
	if deps.SliceFn == nil || deps.PreseedFn == nil {
		t.Fatalf("CapsuleDeps returned nil callback(s): %+v", deps)
	}
	fenced := ports.NewFence("body")("sample", "auto", "body")
	if !strings.Contains(fenced, "BEGIN DATA sample") || !strings.Contains(fenced, "END DATA sample") {
		t.Errorf("NewFence output missing markers:\n%s", fenced)
	}
	ro := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home})
	if ro.Ports.CheckRepo == nil || ro.Ports.ParseUsage == nil {
		t.Fatalf("autoRunOptions did not attach Ports: %+v", ro.Ports)
	}
}

func TestAutoVerbPauseAndResume(t *testing.T) {
	home, _ := autoHome(t)
	var out bytes.Buffer

	// Refused when auto is off (exit 1).
	if err := run([]string{"auto", "pause", "--home", home}, &out); exitOf(err) != 1 || !strings.Contains(out.String(), "auto is off") {
		t.Fatalf("pause when off: exit=%d out=%q", exitOf(err), out.String())
	}

	// Usage errors (exit 2).
	for name, args := range map[string][]string{
		"pause short":      {"auto", "pause", "10m"},
		"pause long":       {"auto", "pause", "31d"},
		"pause bogus":      {"auto", "pause", "later"},
		"pause extra arg":  {"auto", "pause", "2h", "extra"},
		"pause dry-run":    {"auto", "pause", "--dry-run"},
		"pause force":      {"auto", "pause", "--force"},
		"resume extra arg": {"auto", "resume", "2h"},
		"resume force":     {"auto", "resume", "--force"},
	} {
		t.Run(name, func(t *testing.T) {
			var uout bytes.Buffer
			err := run(append(args, "--home", home), &uout)
			if exitOf(err) != 2 || !strings.Contains(uout.String(), "fyr auto") {
				t.Errorf("%s: exit=%d out=%q", name, exitOf(err), uout.String())
			}
		})
	}

	// Turn on, pause with default 24h, pause with custom 2h, verify status and run halt, then resume.
	out.Reset()
	if err := run([]string{"auto", "on", "--home", home}, &out); err != nil {
		t.Fatalf("on: %v %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "pause", "--home", home}, &out); err != nil || !strings.Contains(out.String(), "auto paused until ") {
		t.Fatalf("pause default: err=%v out=%q", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "pause", "2h", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("pause 2h --json: err=%v out=%q", err, out.String())
	}
	obj := mustJSONObject(t, "auto pause --json", out.String())
	if obj["ok"] != true || obj["subcommand"] != "pause" || !strings.Contains(obj["output"].(string), "auto paused until ") {
		t.Errorf("auto pause --json = %v", obj)
	}
	out.Reset()
	if err := run([]string{"auto", "status", "--home", home}, &out); err != nil || !strings.Contains(out.String(), "paused until ") {
		t.Fatalf("status while paused: err=%v out=%q", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "run", "--home", home}, &out); err != nil || !strings.Contains(out.String(), "G1 paused: until ") {
		t.Fatalf("run while paused: err=%v out=%q", err, out.String())
	}
	out.Reset()
	if err := run([]string{"auto", "resume", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("resume --json: err=%v out=%q", err, out.String())
	}
	obj = mustJSONObject(t, "auto resume --json", out.String())
	if obj["ok"] != true || obj["subcommand"] != "resume" {
		t.Errorf("auto resume --json = %v", obj)
	}
	out.Reset()
	if err := run([]string{"auto", "status", "--home", home}, &out); err != nil || strings.Contains(out.String(), "paused until ") {
		t.Fatalf("status after resume: err=%v out=%q", err, out.String())
	}
}

func TestAutoCheckDraftsCLI(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	t.Chdir(work)

	defaultPath := filepath.Join(".agents", "scratch", "agents", "auto-drafts.jsonl")
	if err := os.MkdirAll(filepath.Dir(defaultPath), 0o700); err != nil {
		t.Fatal(err)
	}
	validJSONL := strings.Join([]string{
		`{"kind":"sim_manifest","problem_id":"SIM-P001","rationale":"tighten skill","cue":"when editing skills"}`,
		`{"kind":"finding","body":"clean note"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(defaultPath, []byte(validJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := run([]string{"auto", "check-drafts", "--home", home}, &out)
	if err != nil {
		t.Fatalf("check-drafts default valid failed: %v\n%s", err, out.String())
	}
	if _, serr := os.Stat(brain.Path(home)); !os.IsNotExist(serr) {
		t.Errorf("check-drafts created brain.db: %v", serr)
	}
	if _, serr := os.Stat(metrics.Path(home)); !os.IsNotExist(serr) {
		t.Errorf("check-drafts created metrics.db: %v", serr)
	}

	out.Reset()
	if err := run([]string{"auto", "check-drafts", "--class", "harness-edit", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("check-drafts --json valid failed: %v\n%s", err, out.String())
	}
	obj := mustJSONObject(t, "check-drafts valid --json", out.String())
	if obj["ok"] != true || obj["subcommand"] != "check-drafts" || obj["valid"] != float64(2) || obj["invalid"] != float64(0) || obj["total"] != float64(2) {
		t.Errorf("unexpected valid --json payload: %v", obj)
	}

	badFile := filepath.Join(work, "bad.jsonl")
	badJSONL := strings.Join([]string{
		`{"kind":"finding","body":"ok"}`,
		`{"kind":"memory","action":"add","id":"BAD_SLUG","body":"bad"}`,
		`{"kind":"sim_manifest","problem_id":"SIM-P001","rationale":"ok","cue":"` + strings.Repeat("x", 161) + `"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(badFile, []byte(badJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	err = run([]string{"auto", "check-drafts", "--file", badFile, "--home", home}, &out)
	if exitOf(err) != 1 || !strings.Contains(out.String(), "line 2:") || !strings.Contains(out.String(), "line 3:") {
		t.Fatalf("check-drafts invalid text: exit=%d err=%v\n%s", exitOf(err), err, out.String())
	}

	out.Reset()
	err = run([]string{"auto", "check-drafts", "--file", badFile, "--json", "--home", home}, &out)
	if exitOf(err) != 1 {
		t.Fatalf("check-drafts invalid --json exit=%d, want 1\n%s", exitOf(err), out.String())
	}
	badObj := mustJSONObject(t, "check-drafts invalid --json", out.String())
	if badObj["ok"] != false || badObj["valid"] != float64(1) || badObj["invalid"] != float64(2) || badObj["total"] != float64(3) {
		t.Errorf("unexpected invalid --json payload: %v", badObj)
	}
	issues, _ := badObj["issues"].([]any)
	if len(issues) != 2 {
		t.Errorf("issues len = %d, want 2: %v", len(issues), badObj)
	}

	for name, args := range map[string][]string{
		"missing file":  {"auto", "check-drafts", "--file", filepath.Join(work, "missing.jsonl"), "--home", home},
		"unknown class": {"auto", "check-drafts", "--file", badFile, "--class", "bogus", "--home", home},
		"extra arg":     {"auto", "check-drafts", "extra", "--home", home},
		"bad flag":      {"auto", "check-drafts", "--force", "--home", home},
	} {
		t.Run(name, func(t *testing.T) {
			var uout bytes.Buffer
			uerr := run(args, &uout)
			if exitOf(uerr) != 2 {
				t.Errorf("%s: exit=%d out=%q, want 2", name, exitOf(uerr), uout.String())
			}
		})
	}

	// Missing file with --json also exits 2 and emits valid JSON error envelope.
	out.Reset()
	err = run([]string{"auto", "check-drafts", "--file", filepath.Join(work, "missing.jsonl"), "--json", "--home", home}, &out)
	if exitOf(err) != 2 {
		t.Fatalf("missing file --json exit=%d, want 2\n%s", exitOf(err), out.String())
	}
	var errDoc map[string]any
	if jerr := json.Unmarshal(out.Bytes(), &errDoc); jerr != nil || errDoc["ok"] != false {
		t.Errorf("missing file --json invalid: %v\n%s", jerr, out.String())
	}

	// Must-pass with -C pointing to a separate valid project directory.
	otherDir := t.TempDir()
	otherDrafts := filepath.Join(otherDir, ".agents", "scratch", "agents", "auto-drafts.jsonl")
	if err := os.MkdirAll(filepath.Dir(otherDrafts), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherDrafts, []byte(`{"kind":"finding","body":"in otherDir"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"auto", "check-drafts", "--json", "-C", otherDir, "--home", home}, &out); err != nil {
		t.Fatalf("check-drafts --json -C validDir failed: %v\n%s", err, out.String())
	}
	dirObj := mustJSONObject(t, "check-drafts -C validDir --json", out.String())
	if dirObj["ok"] != true || dirObj["valid"] != float64(1) || dirObj["total"] != float64(1) {
		t.Errorf("unexpected -C validDir payload: %v", dirObj)
	}

	// Must-fail: check-drafts --json -C /nonexistent emits JSON error envelope (ok: false) and exits 2.
	out.Reset()
	err = run([]string{"auto", "check-drafts", "--json", "-C", "/nonexistent", "--home", home}, &out)
	if exitOf(err) != 2 {
		t.Fatalf("check-drafts --json -C /nonexistent exit=%d, want 2\n%s", exitOf(err), out.String())
	}
	nonExObj := mustJSONObject(t, "check-drafts -C /nonexistent --json", out.String())
	if nonExObj["ok"] != false || nonExObj["verb"] != "auto" {
		t.Errorf("unexpected -C /nonexistent JSON envelope: %v", nonExObj)
	}
	if msg, _ := nonExObj["error"].(string); !strings.Contains(msg, "fyr auto check-drafts:") {
		t.Errorf("expected sanitized check-drafts error message, got %v", nonExObj)
	}

	// Must-fail: resolveDraftsCheckPath error (relative -C when cwd is removed) uses the same exit 2 + JSON envelope.
	gone := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(gone); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = run([]string{"auto", "check-drafts", "--json", "-C", "sub", "--home", home}, &out)
	if exitOf(err) != 2 {
		t.Fatalf("resolveDraftsCheckPath failure --json exit=%d (err=%v), want 2\n%s", exitOf(err), err, out.String())
	}
	pathErrObj := mustJSONObject(t, "resolveDraftsCheckPath failure --json", out.String())
	if pathErrObj["ok"] != false || pathErrObj["verb"] != "auto" {
		t.Errorf("unexpected resolveDraftsCheckPath JSON envelope: %v", pathErrObj)
	}
	if msg, _ := pathErrObj["error"].(string); !strings.Contains(msg, "fyr auto check-drafts:") {
		t.Errorf("expected sanitized path error message, got %v", pathErrObj)
	}
	out.Reset()
	err = run([]string{"auto", "check-drafts", "-C", "sub", "--home", home}, &out)
	if exitOf(err) != 2 || !strings.Contains(out.String(), "fyr auto check-drafts:") {
		t.Fatalf("resolveDraftsCheckPath failure text exit=%d err=%v out=%q, want 2", exitOf(err), err, out.String())
	}
	_ = os.Chdir(origWD)

	c := newCtx("auto", allVerbs()["auto"], &bytes.Buffer{})
	if stop, err := c.parse(allVerbs()["auto"], []string{"check-drafts", "--file", defaultPath}); stop || err != nil || c.writesState() {
		t.Fatalf("check-drafts writesState/parse = (stop=%v err=%v writes=%v)", stop, err, c.writesState())
	}
}

func withAutoTestOverride(t *testing.T, home string, ov autoTestOverride) {
	t.Helper()
	key := cliHomeKey(home)
	if key == "" {
		return
	}
	prev, hadPrev := autoTestHomes.Load(key)
	autoTestHomes.Store(key, ov)
	t.Cleanup(func() {
		if hadPrev {
			autoTestHomes.Store(key, prev)
		} else {
			autoTestHomes.Delete(key)
		}
	})
}

func writeAutoEnabledConfig(t *testing.T, home, idle string) {
	t.Helper()
	if idle == "" {
		idle = "1h"
	}
	cfgPath := auto.ConfigPath(home)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"enabled":true,"conversation_idle":%q}`, idle)
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

type seamAutoEnv struct {
	quietEnv
	tag string
}

func assertAutoSeamFallback(t *testing.T) {
	t.Helper()
	unsetHome := t.TempDir()
	wantReal, wantRealErr := os.UserHomeDir()
	for _, h := range []string{"", unsetHome} {
		if got := autoEnvFor(h); got != autoEnv {
			t.Errorf("autoEnvFor(%q) = %#v, want package autoEnv", h, got)
		}
		if got, err := autoUserHomeDir(h); (err != nil) != (wantRealErr != nil) || got != wantReal {
			t.Errorf("autoUserHomeDir(%q) = (%q, %v), want (%q, %v)", h, got, err, wantReal, wantRealErr)
		}
	}
	if got := autoDreamHarnessRepo("", unsetHome, t.TempDir()); got != "" {
		t.Errorf("autoDreamHarnessRepo(unset) = %q, want empty", got)
	}
}

func assertAutoSeamNormAndEmptyHome(t *testing.T) {
	t.Helper()
	normHome := t.TempDir()
	wantEnv := seamAutoEnv{tag: "norm"}
	key := cliHomeKey(normHome + string(filepath.Separator) + ".")
	autoTestHomes.Store(key, autoTestOverride{env: wantEnv})
	if got := autoEnvFor(normHome); got != wantEnv {
		autoTestHomes.Delete(key)
		t.Fatalf("normalized key lookup failed: got %#v, want %#v", got, wantEnv)
	}
	autoTestHomes.Delete(key)
	if got := autoEnvFor(normHome); got != autoEnv {
		t.Fatalf("fallback after delete failed: got %#v, want package autoEnv", got)
	}
	restoreEmpty := withCLITestOverride(normHome, func(ov *cliTestOverride) {
		ov.env = map[string]string{"HOME": ""}
	})
	defer restoreEmpty()
	if got, err := autoUserHomeDir(normHome); err == nil || got != "" {
		t.Fatalf("autoUserHomeDir(empty HOME override) = (%q, %v), want error", got, err)
	}
}

func runAutoSeamWorker(id int, home, realHome, checkout string, errCh chan<- string) {
	wantEnv := seamAutoEnv{tag: fmt.Sprintf("w-%d", id)}
	wantCause := fmt.Sprintf("seam-worker-root-cause-%d", id)
	key := cliHomeKey(home)
	autoTestHomes.Store(key, autoTestOverride{env: wantEnv})
	defer autoTestHomes.Delete(key)

	wantVer, wantRepo := "", checkout
	if id%2 == 1 {
		wantVer, wantRepo = "v9.9.9", ""
	}
	payload := fmt.Sprintf(`{"root_cause":%q,"what":"record isolated seam attempt"}`, wantCause)
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.stdin = strings.NewReader(payload)
		ov.version = wantVer
		ov.env = map[string]string{"FYR_REPO": wantRepo, "HOME": realHome}
	})
	defer restore()

	if got := autoEnvFor(home); got != wantEnv {
		errCh <- fmt.Sprintf("worker %d: autoEnvFor=%#v want %#v", id, got, wantEnv)
	}
	opts := (&runtimeCtx{home: home}).autoRunOptions(auto.Options{Home: home})
	if opts.Env != wantEnv || opts.RealHome != realHome {
		errCh <- fmt.Sprintf("worker %d: opts=(env=%#v real=%q) want (%#v, %q)", id, opts.Env, opts.RealHome, wantEnv, realHome)
	}
	if wantRepo != "" && !trail.SameDir(opts.Repo, wantRepo) {
		errCh <- fmt.Sprintf("worker %d: opts.Repo=%q want %q", id, opts.Repo, wantRepo)
	}
	if wantRepo == "" && opts.Repo != "" {
		errCh <- fmt.Sprintf("worker %d: release opts.Repo=%q want empty", id, opts.Repo)
	}
	var simOut, dryOut bytes.Buffer
	if err := run([]string{"auto", "sim", "record", "--json-in", "--json", "--home", home}, &simOut); err != nil {
		errCh <- fmt.Sprintf("worker %d: sim record err=%v out=%q", id, err, simOut.String())
		return
	}
	if det, err := brain.GetSIMProblem(home, "SIM-P001"); err != nil || det.Problem.RootCause != wantCause {
		errCh <- fmt.Sprintf("worker %d: sim root_cause=%q err=%v want %q", id, det.Problem.RootCause, err, wantCause)
	}
	if err := run([]string{"auto", "run", "--dry-run", "--home", home}, &dryOut); err != nil || !strings.Contains(dryOut.String(), "G1 switch: on") {
		errCh <- fmt.Sprintf("worker %d: auto run --dry-run err=%v out=%q", id, err, dryOut.String())
	}
}

func TestAutoHomeOverrideParallelSeam(t *testing.T) {
	t.Parallel()
	assertAutoSeamFallback(t)
	assertAutoSeamNormAndEmptyHome(t)

	checkout := repoRoot(t)
	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan string, workers*4)
	for i := range workers {
		home := t.TempDir()
		realHome := t.TempDir()
		writeAutoEnabledConfig(t, home, "1h")
		wg.Add(1)
		go func(id int, home, realHome string) {
			defer wg.Done()
			<-start
			runAutoSeamWorker(id, home, realHome, checkout, errCh)
		}(i, home, realHome)
	}
	close(start)
	go func() {
		wg.Wait()
		close(errCh)
	}()
	for msg := range errCh {
		t.Error(msg)
	}
}
