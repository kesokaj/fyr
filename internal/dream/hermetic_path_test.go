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
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
)

// TestHermeticEmptyPathDreamTimerAndRun verifies that dream timer, dry-run,
// refusal, and real-run paths operate deterministically under PATH="" using
// injected LookPath and Env seams with zero host OS binary dependency (PRD R10).
func TestHermeticEmptyPathDreamTimerAndRun(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("HOME", t.TempDir())
	if got := os.Getenv("PATH"); got != "" {
		t.Fatalf("PATH = %q, want empty", got)
	}

	t.Run("missing-manager-timer-refusal", testHermeticDreamMissingManager)
	t.Run("injected-timer-lookpath-lifecycle", testHermeticDreamTimerLifecycle)
	t.Run("missing-agy-refusal-paths", testHermeticDreamMissingAgyRefusals)
	t.Run("injected-lookpath-and-env-dry-run", testHermeticDreamDryRunWithSeams)
	t.Run("injected-lookpath-and-env-real-run", testHermeticDreamRealRunWithSeams)
	t.Run("no-secret-needle-in-test-source", testHermeticDreamNoSecretNeedles)
}

func hermeticManagerScript(t *testing.T, name string) (func(string) (string, error), string) {
	t.Helper()
	calls := filepath.Join(t.TempDir(), name+".calls")
	// Use only POSIX /bin/sh builtins (printf, exit) so it executes under PATH="".
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + calls + "\"\nexit 0\n"
	bin := writeManagerScript(t, name, script)
	return lookPathOnly(name, bin), calls
}

func hermeticFakeAgy(t *testing.T, payload string) (func(string) (string, error), string) {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "agy.env")
	outLine := strings.ReplaceAll(agyResult(payload, false), "'", "'\\''")
	// Drain stdin and emit recorded env + JSON lines using only /bin/sh builtins.
	script := "#!/bin/sh\n" +
		"while IFS= read -r _line; do :; done\n" +
		"printf 'HOME=%s\\nPATH=%s\\nLC_TIME=%s\\nSMUGGLED=%s\\n' \"$HOME\" \"$PATH\" \"$LC_TIME\" \"$LC_SMUGGLED\" > \"" + rec + "\"\n" +
		"printf '%s' '" + outLine + "'\n" +
		"exit 0\n"
	bin := writeManagerScript(t, "agy", script)
	return lookPathOnly("agy", bin), rec
}

func testHermeticDreamMissingManager(t *testing.T) {
	for _, tc := range []struct{ goos, manager string }{
		{goos: "linux", manager: "systemctl"},
		{goos: "darwin", manager: "launchctl"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			home := makeTimerHome(t)
			tm := timerForHome(home, nil)
			var ee *ExitError
			if err := tm.Check(home, "/usr/bin:/bin", tc.goos); !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Msg, "no "+tc.manager+" on PATH") {
				t.Fatalf("Check(%s) = %v, want exit 2 naming %s", tc.goos, err, tc.manager)
			}
			if err := tm.Install(home, "/usr/bin:/bin", tc.goos); !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Msg, "no "+tc.manager+" on PATH") {
				t.Fatalf("Install(%s) = %v, want exit 2 naming %s", tc.goos, err, tc.manager)
			}
			if tm.InstalledHere(home, tc.goos) {
				t.Fatalf("InstalledHere(%s) = true after refused Install", tc.goos)
			}
		})
	}
}

func testHermeticDreamTimerLifecycle(t *testing.T) {
	for _, tc := range []struct {
		goos, manager, wantStart, wantStop string
	}{
		{goos: "linux", manager: "systemctl", wantStart: "--user enable --now", wantStop: "--user disable --now"},
		{goos: "darwin", manager: "launchctl", wantStart: "bootstrap gui/", wantStop: "bootout gui/"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			home := makeTimerHome(t)
			lp, calls := hermeticManagerScript(t, tc.manager)
			tm := dreamTimer
			tm.LookPath = lp
			if err := tm.Check(home, "", tc.goos); err != nil {
				t.Fatalf("Check(%s): %v", tc.goos, err)
			}
			if err := tm.Install(home, "", tc.goos); err != nil {
				t.Fatalf("Install(%s): %v", tc.goos, err)
			}
			if !tm.InstalledHere(home, tc.goos) || !strings.Contains(callsOf(t, calls), tc.wantStart) {
				t.Fatalf("Install(%s) state: installed=%v calls=%q", tc.goos, tm.InstalledHere(home, tc.goos), callsOf(t, calls))
			}
			if got := StatusLine(home); !strings.Contains(got, "legacy dream timer installed") || !strings.Contains(got, "--home") {
				t.Errorf("StatusLine = %q, want legacy timer notice with --home", got)
			}
			removed, err := tm.Remove(home, tc.goos)
			if err != nil || !removed || !strings.Contains(callsOf(t, calls), tc.wantStop) {
				t.Fatalf("Remove(%s) = (%v, %v), calls=%q", tc.goos, removed, err, callsOf(t, calls))
			}
			if removed2, err2 := tm.Remove(home, tc.goos); err2 != nil || removed2 {
				t.Fatalf("second Remove(%s) = (%v, %v), want (false, nil)", tc.goos, removed2, err2)
			}
		})
	}
}

func hermeticDreamInput() func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
	return func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
		return brain.DreamInput{
			Memory: []brain.Record{{ID: "MEMORY-hermetic", Title: "deploy rule", Body: "We deploy on Fridays.", Updated: old.Format(time.RFC3339)}},
			Trail:  []brain.Record{{ID: "BUG-hermetic", Title: "empty path check", Body: "Keep tests hermetic.", Updated: fresh.Format(time.RFC3339)}},
			Last:   fresh,
		}, nil
	}
}

func hermeticDreamOpts(t *testing.T, home, root string, out *bytes.Buffer, dry, hasSession bool, h *dreamHooks) Options {
	t.Helper()
	return Options{
		Home:       home,
		All:        true,
		DryRun:     dry,
		SkipIngest: true,
		Out:        out,
		Now:        func() time.Time { return now },
		Active:     idle,
		Scopes:     noScopes,
		Session:    func() (bool, error) { return hasSession, nil },
		Projects:   func(string) ([]search.Project, error) { return []search.Project{projectAt(root)}, nil },
		hooks:      h,
	}
}

func testHermeticDreamMissingAgyRefusals(t *testing.T) {
	var ee *ExitError
	if err := Run(Options{Home: t.TempDir(), Out: &bytes.Buffer{}}); !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("Run(neither) = %v, want exit 2", err)
	}

	home, root := t.TempDir(), t.TempDir()
	h := &dreamHooks{
		RealHome:        makeAgyLoginDir(t),
		DreamExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "fyr"), nil },
		ForDream:        hermeticDreamInput(),
	}

	var out bytes.Buffer
	before := tree(t, home)
	if err := Run(hermeticDreamOpts(t, home, root, &out, true, true, h)); !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Msg, "no agy on PATH") {
		t.Fatalf("DryRun(active session, PATH=\"\") = %v, want exit 2 no agy on PATH", err)
	}
	if after := tree(t, home); after != before {
		t.Fatalf("refused dry-run wrote to home:\nbefore %s\nafter  %s", before, after)
	}

	out.Reset()
	if err := Run(hermeticDreamOpts(t, home, root, &out, true, false, h)); err != nil {
		t.Fatalf("DryRun(inactive session, PATH=\"\") = %v, want nil", err)
	}
	if !strings.Contains(out.String(), "[dry-run] warning: no agy on PATH") || tree(t, home) != before {
		t.Errorf("inactive dry-run output = %q", out.String())
	}

	out.Reset()
	realO := hermeticDreamOpts(t, home, root, &out, false, true, h)
	realO.RecordBackgroundRun = func(metrics.BackgroundRunRow) error { return nil }
	if err := Run(realO); !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Msg, "no agy on PATH") {
		t.Fatalf("real Run(PATH=\"\") = %v, want exit 2 no agy on PATH", err)
	}
}

func testHermeticDreamDryRunWithSeams(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	loginHome := makeAgyLoginDir(t)
	lp, _ := hermeticFakeAgy(t, `{"proposals":[],"skills":[]}`)
	fakeExe := func() (string, error) { return filepath.Join(t.TempDir(), "fyr"), nil }
	hooksFor := func(h string) *dreamHooks {
		return &dreamHooks{
			Env:             func() []string { return []string{"HOME=" + h, "PATH=", "LC_TIME=C", "LC_SMUGGLED=canary-lc"} },
			LookPath:        lp,
			DreamExecutable: fakeExe,
			ForDream:        hermeticDreamInput(),
		}
	}

	// Before dream-work exists, dry-run skips oracle and writes nothing.
	var out bytes.Buffer
	before := tree(t, home)
	if err := Run(hermeticDreamOpts(t, home, root, &out, true, true, hooksFor(loginHome))); err != nil {
		t.Fatalf("DryRun(--all, no dream-work): %v", err)
	}
	if !strings.Contains(out.String(), "would dream") || !strings.Contains(out.String(), "no dream-work yet") || tree(t, home) != before {
		t.Errorf("DryRun(no dream-work) output:\n%s", out.String())
	}

	// Once dream-work exists, dry-run exercises private branch and login check.
	if err := os.MkdirAll(harness.DreamWork(home), 0o700); err != nil {
		t.Fatal(err)
	}
	before = tree(t, home)
	out.Reset()
	if err := Run(hermeticDreamOpts(t, home, root, &out, true, true, hooksFor(loginHome))); err != nil {
		t.Fatalf("DryRun(--all, seams): %v", err)
	}
	for _, want := range []string{"would dream", "would run: agy --input-format stream-json", "agy home private"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("DryRun(--all) missing %q:\n%s", want, out.String())
		}
	}
	if tree(t, home) != before {
		t.Fatalf("DryRun(--all) wrote to home")
	}

	out.Reset()
	projO := hermeticDreamOpts(t, home, root, &out, true, true, hooksFor(loginHome))
	projO.All, projO.Project = false, root
	if err := Run(projO); err != nil || !strings.Contains(out.String(), "[dry-run] prompt:") || !strings.Contains(out.String(), "We deploy on Fridays.") {
		t.Errorf("DryRun(--project) = (%v, %q)", err, out.String())
	}

	out.Reset()
	if err := Run(hermeticDreamOpts(t, home, root, &out, true, true, hooksFor(t.TempDir()))); err != nil || !strings.Contains(out.String(), "would fail: no Antigravity login") {
		t.Errorf("DryRun(no login) = (%v, %q)", err, out.String())
	}
}

func testHermeticDreamRealRunWithSeams(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	loginHome := makeAgyLoginDir(t)
	lp, rec := hermeticFakeAgy(t, `{"proposals":[],"skills":[]}`)
	var out bytes.Buffer
	var recorded []metrics.BackgroundRunRow
	h := &dreamHooks{
		Env: func() []string {
			return []string{"HOME=" + loginHome, "PATH=", "LC_TIME=C", "LC_SMUGGLED=canary-lc"}
		},
		LookPath:        lp,
		DreamExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "fyr"), nil },
		ForDream:        hermeticDreamInput(),
	}
	o := hermeticDreamOpts(t, home, root, &out, false, true, h)
	o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error { recorded = append(recorded, row); return nil }
	if err := Run(o); err != nil {
		t.Fatalf("real Run under PATH=\"\" with seams: %v\nout:\n%s", err, out.String())
	}
	gotEnv := read(t, rec)
	if !strings.Contains(gotEnv, "dream-agy-home-") || !strings.Contains(gotEnv, "PATH=\n") || !strings.Contains(gotEnv, "LC_TIME=C\n") {
		t.Errorf("child env unexpected:\n%s", gotEnv)
	}
	if strings.Contains(gotEnv, "canary-lc") {
		t.Errorf("unlisted env leaked into child env:\n%s", gotEnv)
	}
	if len(recorded) != 1 || recorded[0].Outcome != "pass" {
		t.Errorf("background_runs = %+v, want 1 pass row", recorded)
	}
	if _, err := exec.LookPath("sh"); err == nil {
		t.Error("exec.LookPath(sh) succeeded despite PATH=\"\"")
	}
}

func testHermeticDreamNoSecretNeedles(t *testing.T) {
	data, err := os.ReadFile("hermetic_path_test.go")
	if err != nil {
		t.Fatalf("read hermetic_path_test.go: %v", err)
	}
	for idx, line := range strings.Split(string(data), "\n") {
		if needle, ok := redact.FirstNeedle(line); ok {
			t.Errorf("hermetic_path_test.go:%d matched secret needle %q", idx+1, needle)
		}
	}
}
