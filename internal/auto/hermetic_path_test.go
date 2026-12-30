package auto

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/dream"
)

// TestHermeticEmptyPathAutoTimerAndStatus verifies that auto timer, on/off,
// dry-run, pause/resume, and status flows behave deterministically under an
// empty PATH="" with zero host systemctl/launchctl/pmset dependency (PRD R10).
func TestHermeticEmptyPathAutoTimerAndStatus(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("HOME", t.TempDir())
	if got := os.Getenv("PATH"); got != "" {
		t.Fatalf("PATH = %q, want empty", got)
	}

	t.Run("missing-manager-refuses-on-and-dry-run", testHermeticAutoMissingManager)
	t.Run("injected-timerLookPath-on-dry-run-and-timer-lifecycle", testHermeticAutoInjectedTimerLookPath)
	t.Run("degraded-off-under-empty-path", testHermeticAutoDegradedOff)
	t.Run("injected-env-dry-run", testHermeticAutoEnvDryRun)
	t.Run("pause-resume-and-resolve-under-empty-path", testHermeticAutoPauseResumeAndResolve)
	t.Run("empty-path-darwin-power-fails-closed", testHermeticAutoDarwinPowerFailClosed)
}

func hermeticFakeManager(t *testing.T, name string, code string) (func(string) (string, error), string) {
	t.Helper()
	calls := filepath.Join(t.TempDir(), name+".calls")
	// Use only POSIX /bin/sh builtins (printf, exit) so the script works with PATH="".
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + calls + "\"\nexit " + code + "\n"
	bin := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	lp := func(file string) (string, error) {
		if file == name {
			return bin, nil
		}
		return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
	}
	return lp, calls
}

func testHermeticAutoMissingManager(t *testing.T) {
	for _, tc := range []struct{ goos, manager string }{
		{goos: "linux", manager: "systemctl"},
		{goos: "darwin", manager: "launchctl"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			assertHermeticAutoMissingManager(t, tc.goos, tc.manager)
		})
	}
}

func assertHermeticAutoMissingManager(t *testing.T, goos, manager string) {
	t.Helper()
	home := homeWithBinary(t)
	var out bytes.Buffer

	err := On(Options{Home: home, Out: &out, DryRun: true, GOOS: goos}, Request{})
	if exit(err) != 2 || !strings.Contains(err.Error(), "no "+manager+" on PATH") {
		t.Fatalf("On(dry-run) = %v, want exit 2 naming %s", err, manager)
	}
	if _, found, lerr := Load(home); lerr != nil || found || TimerInstalledHere(home, goos) {
		t.Fatalf("dry-run mutated state: found=%v err=%v installed=%v", found, lerr, TimerInstalledHere(home, goos))
	}

	err = On(Options{Home: home, Out: &out, GOOS: goos, Path: "/usr/bin:/bin"}, Request{ConversationIdle: "2h"})
	if exit(err) != 2 || !strings.Contains(err.Error(), "no "+manager+" on PATH") {
		t.Fatalf("On(real) = %v, want exit 2 naming %s", err, manager)
	}
	if c, found, lerr := Load(home); lerr != nil || !found || c.Enabled || TimerInstalledHere(home, goos) {
		t.Fatalf("refused On state = (%+v, found=%v, err=%v, installed=%v)", c, found, lerr, TimerInstalledHere(home, goos))
	}

	out.Reset()
	stOpts := Options{Home: home, Out: &out, GOOS: goos, Now: func() time.Time { return runAt }}
	if err := Status(stOpts); err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !strings.Contains(out.String(), "auto       off; timer not installed") || StatusLine(stOpts) != "off" {
		t.Errorf("Status=%q StatusLine=%q", out.String(), StatusLine(stOpts))
	}
	out.Reset()
	if err := Off(Options{Home: home, Out: &out, GOOS: goos}); err != nil || out.String() != "auto: already off\n" {
		t.Errorf("Off = (%v, %q), want already off", err, out.String())
	}
}

func testHermeticAutoInjectedTimerLookPath(t *testing.T) {
	for _, tc := range []struct {
		goos, manager, wantStart, wantStop string
	}{
		{goos: "linux", manager: "systemctl", wantStart: "--user enable --now", wantStop: "--user disable --now"},
		{goos: "darwin", manager: "launchctl", wantStart: "bootstrap gui/", wantStop: "bootout gui/"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			assertHermeticAutoInjectedTimer(t, tc.goos, tc.manager, tc.wantStart, tc.wantStop)
		})
	}
}

func assertHermeticAutoInjectedTimer(t *testing.T, goos, manager, wantStart, wantStop string) {
	t.Helper()
	home := homeWithBinary(t)
	lp, calls := hermeticFakeManager(t, manager, "0")
	var out bytes.Buffer

	dryOpts := Options{Home: home, Out: &out, DryRun: true, GOOS: goos, timerLookPath: lp}
	if err := On(dryOpts, Request{ConversationIdle: "2h"}); err != nil {
		t.Fatalf("On(dry-run) with timerLookPath: %v", err)
	}
	if !strings.Contains(out.String(), "[dry-run] would turn auto on: stale after 2h") {
		t.Errorf("On(dry-run) output = %q", out.String())
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatalf("dry-run invoked fake manager: %v", err)
	}

	tm := unit
	tm.LookPath = lp
	if err := tm.Check(home, "", goos); err != nil {
		t.Fatalf("tm.Check: %v", err)
	}
	if err := tm.Install(home, "", goos); err != nil {
		t.Fatalf("tm.Install: %v", err)
	}
	if !TimerInstalledHere(home, goos) || !strings.Contains(readFile(t, calls), wantStart) {
		t.Fatalf("install failed: installed=%v calls=%q", TimerInstalledHere(home, goos), readFile(t, calls))
	}
	assertHermeticAutoInstalledStatusAndOff(t, home, goos)
	removed, err := tm.Remove(home, goos)
	if err != nil || !removed || TimerInstalledHere(home, goos) || !strings.Contains(readFile(t, calls), wantStop) {
		t.Fatalf("tm.Remove = (%v, %v), installed=%v calls=%q", removed, err, TimerInstalledHere(home, goos), readFile(t, calls))
	}
}

func assertHermeticAutoInstalledStatusAndOff(t *testing.T, home, goos string) {
	t.Helper()
	if err := save(home, Config{Enabled: true, ConversationIdle: "2h"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	var out bytes.Buffer
	stOpts := Options{Home: home, Out: &out, GOOS: goos, Now: func() time.Time { return runAt }}
	if err := Status(stOpts); err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !strings.Contains(out.String(), "auto       on; timer installed") {
		t.Errorf("Status = %q", out.String())
	}
	if got := StatusLine(stOpts); !strings.HasPrefix(got, "on, stale after 2h; timer installed") {
		t.Errorf("StatusLine = %q", got)
	}
	out.Reset()
	if err := Off(Options{Home: home, Out: &out, DryRun: true, GOOS: goos}); err != nil {
		t.Fatalf("Off(dry-run): %v", err)
	}
	if !strings.Contains(out.String(), "[dry-run] would remove the auto timer") {
		t.Errorf("Off(dry-run) = %q", out.String())
	}
}

func testHermeticAutoDegradedOff(t *testing.T) {
	// Linux Off under PATH="" removes unit files, disables config, and exits 1 (StrictStop).
	linuxHome := homeWithBinary(t)
	lpLinux, _ := hermeticFakeManager(t, "systemctl", "0")
	tmLinux := unit
	tmLinux.LookPath = lpLinux
	if err := tmLinux.Install(linuxHome, "/p", "linux"); err != nil {
		t.Fatalf("tmLinux.Install: %v", err)
	}
	if err := save(linuxHome, Config{Enabled: true, ConversationIdle: "1h"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	var out bytes.Buffer
	err := Off(Options{Home: linuxHome, Out: &out, GOOS: "linux"})
	if exit(err) != 1 || !strings.Contains(err.Error(), "may still hold the timer") {
		t.Fatalf("linux Off under PATH=\"\" = %v, want exit 1", err)
	}
	if TimerInstalledHere(linuxHome, "linux") {
		t.Error("linux unit files remained after Off")
	}
	if c, _, lerr := Load(linuxHome); lerr != nil || c.Enabled {
		t.Errorf("linux config after Off = (%+v, %v), want disabled", c, lerr)
	}

	// macOS Off under PATH="" removes the plist and succeeds (non-strict bootout).
	macHome := homeWithBinary(t)
	lpMac, _ := hermeticFakeManager(t, "launchctl", "0")
	tmMac := unit
	tmMac.LookPath = lpMac
	if err := tmMac.Install(macHome, "/p", "darwin"); err != nil {
		t.Fatalf("tmMac.Install: %v", err)
	}
	if err := save(macHome, Config{Enabled: true, ConversationIdle: "1h"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	out.Reset()
	if err := Off(Options{Home: macHome, Out: &out, GOOS: "darwin"}); err != nil {
		t.Fatalf("darwin Off under PATH=\"\" = %v, want nil", err)
	}
	if TimerInstalledHere(macHome, "darwin") {
		t.Error("darwin plist remained after Off")
	}
}

func testHermeticAutoEnvDryRun(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, validConfig)

	var out bytes.Buffer
	o := Options{
		Home: home,
		Out:  &out,
		GOOS: "linux",
		Now:  func() time.Time { return runAt },
		Env:  &fakeEnv{targets: []dream.Target{{Root: filepath.Join(t.TempDir(), "missing"), Skip: "gone"}}},
	}
	if err := Run(o, true); err != nil {
		t.Fatalf("Run(dry-run, AC): %v", err)
	}
	for _, want := range []string{
		"G1 switch: on, stale after 1h",
		"G2 lock: not taken in a dry run",
		"skipped: gone",
		"budget: not read in a dry run",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry-run AC output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	o.Env = &fakeEnv{supplies: []Supply{{Name: "BAT0", Type: "Battery", Online: "0"}}}
	if err := Run(o, true); err != nil || !strings.Contains(out.String(), "G3 power: on battery") {
		t.Errorf("dry-run battery = (%v, %q)", err, out.String())
	}

	out.Reset()
	o.GOOS = "darwin"
	o.Env = &fakeEnv{batt: "Now drawing from 'AC Power'\n", all: "lowpowermode 0\n"}
	if err := Run(o, true); err != nil || !strings.Contains(out.String(), "no workspaces discovered") {
		t.Errorf("dry-run darwin AC = (%v, %q)", err, out.String())
	}
}

func testHermeticAutoPauseResumeAndResolve(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	if _, err := Pause(home, runAt, 2*time.Hour); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	var out bytes.Buffer
	o := Options{Home: home, Out: &out, GOOS: "linux", Now: func() time.Time { return runAt }, Env: &fakeEnv{}}
	if err := Run(o, true); err != nil || !strings.Contains(out.String(), "G1 paused: until 2026-11-01T14:00:00Z") {
		t.Errorf("paused dry-run = (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := Status(o); err != nil || !strings.Contains(out.String(), "on (paused until 2026-11-01T14:00:00Z)") {
		t.Errorf("Status(paused) = (%v, %q)", err, out.String())
	}
	if err := Resume(home); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := resolveAgyBinaryWith(exec.LookPath, nil); got != "agy" {
		t.Errorf("resolveAgyBinaryWith(PATH=\"\", nil) = %q, want %q", got, "agy")
	}
}

func testHermeticAutoDarwinPowerFailClosed(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	var out bytes.Buffer
	// With Env == nil (real machine{}), darwin pmset lookup fails under PATH=""
	// and G3 fails closed instead of assuming AC power.
	o := Options{Home: home, Out: &out, GOOS: "darwin", Now: func() time.Time { return runAt }}
	if err := Run(o, true); err != nil {
		t.Fatalf("Run(dry-run, darwin real machine): %v", err)
	}
	if !strings.Contains(out.String(), "G3 power: unreadable:") {
		t.Errorf("darwin real machine under PATH=\"\" = %q, want G3 power unreadable", out.String())
	}
}
