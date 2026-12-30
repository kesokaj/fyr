package auto

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
)

func bugProject(t *testing.T, lines string) string {
	t.Helper()
	root := idleProject(t)
	writeTree(t, root, ".agents/trail.jsonl", lines)
	git(t, root, "add", ".")
	git(t, root, "commit", "-q", "-m", "a bug")
	git(t, root, "push", "-q")
	backdate(t, root)
	return root
}

func TestGatePartialCloneIsNotRead(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	e := &fakeEnv{targets: targetsOf(idleProject(t))}
	e.onUsage = func() { t.Error("usage ran for skipped partial clone") }
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env = e
	o.Ports.Readable = func(string) bool { return false }
	if err := Run(o, false); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "partial clone") {
		t.Errorf("%s", out.String())
	}
}

// `Ports.Readable` runs git by default, so a hostile config can hang it as it can any read.
func TestGateHungReadableIsLeftBehind(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env, o.ReadLimit = &fakeEnv{targets: targetsOf(idleProject(t))}, 200*time.Millisecond
	o.Ports.Readable = func(string) bool { <-release; return true }
	if exit(Run(o, false)) != 1 || !strings.Contains(out.String(), "a read took over") {
		t.Errorf("%s", out.String())
	}
}

func TestGateHungTargetsIsLeftBehind(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	e := &fakeEnv{onTargets: func() { <-release }}
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env, o.ReadLimit = e, 200*time.Millisecond
	if exit(Run(o, false)) != 1 || !strings.Contains(out.String(), "targets: a read took over") {
		t.Errorf("%s", out.String())
	}
}

// off during the install check, past the re-read before it.
func TestGateRereadRightBeforeUsage(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	e := &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")}
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env = e
	o.Install = func() []Finding {
		writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
		return nil
	}
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := loadState(home); e.usageCalls != 1 || st.Budget != "" || !strings.Contains(out.String(), "G1 switch: off, stopped before the quota") {
		t.Errorf("%d calls, budget=%q: %s", e.usageCalls, st.Budget, out.String())
	}
}

// finishingLimit is the read limit of a test where one read hangs and another
// must finish: 200ms was too short for a real git read while the whole suite
// ran under -race on a Mac (PLAN-2026-11-02-1806-fyr-speed item 3).
const finishingLimit = 3 * time.Second

// A read that hangs is left behind: the run goes on and exits 1.
func TestGateHungReadIsLeftBehind(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	first, second := idleProject(t), idleProject(t)
	e := &fakeEnv{targets: targetsOf(first, second), usage: usageText("90%", "90%")}
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env, o.ReadLimit = e, finishingLimit
	o.Ports.Readable = func(root string) bool {
		if root == first {
			<-release
		}
		return true
	}
	if exit(Run(o, false)) != 1 {
		t.Errorf("%s", out.String())
	}
	if !strings.Contains(out.String(), first+": read project: a read took over") || !strings.Contains(out.String(), second+": health:") {
		t.Errorf("%s", out.String())
	}
}

func TestChecksHungInstallIsAFinding(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env, o.ReadLimit = &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")}, finishingLimit
	o.Install = func() []Finding { <-release; return nil }
	if exit(Run(o, false)) != 1 {
		t.Errorf("%s", out.String())
	}
	if got := reports(t, home); len(got) != 1 || !strings.Contains(got[0].Body, "status/failed") {
		t.Errorf("%+v", got)
	}
}

func TestReportIsRedacted(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	secret := "ghp_" + strings.Repeat("a1", 18)
	e := &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")}
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env = e
	o.Install = func() []Finding { return []Finding{{"status", "x", "fyr", "a line with " + secret}} }
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	got := reports(t, home)
	if len(got) != 1 || strings.Contains(got[0].Body, secret) {
		t.Errorf("%+v", got)
	}
}

func TestReportOneLongLineKeepsTheReport(t *testing.T) {
	t.Parallel()

	fs := []Finding{{"check", "path", "x", strings.Repeat("y", 1<<20)}, {"check", "path", "z", "short"}}
	body := reportBody("p", fs)
	if len(body) > 4*lineLimit || !strings.Contains(body, "short") {
		t.Errorf("%d bytes", len(body))
	}
}

// off written while the only project is read: no `/usage`, no machine checks.
func TestGateRereadBeforeUsage(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	e := &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")}
	installs := 0
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env = e
	o.Ports.Readable = func(string) bool {
		writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
		return true
	}
	o.Install = func() []Finding { installs++; return nil }
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if e.usageCalls != 0 || installs != 0 || !strings.Contains(out.String(), "G1 switch: off, stopped before") {
		t.Errorf("%d calls, %d installs: %s", e.usageCalls, installs, out.String())
	}
}

// A stop before the second project keeps the first's mark: three such runs
// file one report.
func TestReportMarkSurvivesAStop(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	first := bugProject(t, trailLine(t, "bug", "BUG-001", "open", "no rule"))
	second := idleProject(t)
	for range 3 {
		e := &fakeEnv{targets: targetsOf(first, second), usage: usageText("90%", "90%")}
		e.onUsage = func() { e.supplies = []Supply{{Type: "Battery"}} }
		reportRun(t, home, e)
	}
	if got := reports(t, home); len(got) != 1 {
		t.Errorf("%d reports", len(got))
	}
	if st, _, _ := loadState(home); st.Projects[first].Mark.Report == "" {
		t.Errorf("%+v", st)
	}
}

func TestReportGoneProjectLeavesTheState(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	root := idleProject(t)
	reportRun(t, home, &fakeEnv{targets: targetsOf(root), usage: usageText("90%", "90%")})
	reportRun(t, home, &fakeEnv{usage: usageText("90%", "90%")})
	if st, _, _ := loadState(home); len(st.Projects) != 0 {
		t.Errorf("%+v", st.Projects)
	}
}

func TestChecksQueuedProposal(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	add := func(title string, at time.Time) {
		o := brain.Options{Home: home, Global: true, Now: func() time.Time { return at }}
		if _, err := brain.Add(o, brain.AddInput{Kind: "proposal", Title: title, Status: "queued", Body: strings.NewReader("x")}); err != nil {
			t.Fatal(err)
		}
	}
	add("old one", runAt.Add(-31*24*time.Hour))
	add("fresh one", runAt.Add(-29*24*time.Hour))
	reportRun(t, home, &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")})
	got := reports(t, home)
	if len(got) != 1 || strings.Count(got[0].Body, "proposal-queued") != 1 || !strings.Contains(got[0].Body, "old-one") {
		t.Errorf("%+v", got)
	}
}

func writeFakeToolScript(t *testing.T, name, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeTool(t *testing.T, name, script string) {
	t.Helper()
	path := writeFakeToolScript(t, name, script)
	t.Setenv("PATH", filepath.Dir(path)+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestGateToolKillsItsGroupAtTheDeadline(t *testing.T) {
	t.Parallel()

	pidFile := filepath.Join(t.TempDir(), "pid")
	hang := writeFakeToolScript(t, "hang", "sleep 60 &\necho $! > "+pidFile+"\nwait\n")
	start := time.Now()
	if _, err := tool(300*time.Millisecond, "", nil, hang); err == nil {
		t.Fatal("no error")
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the tool outlived its deadline")
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	for i := 0; i < 100 && syscall.Kill(pid, 0) == nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output(); len(out) > 0 && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
		t.Errorf("the child survived: %s", out)
	}
}

func TestGateToolRefusesOutputPastItsLimit(t *testing.T) {
	t.Parallel()

	loud := writeFakeToolScript(t, "loud", "head -c 5000000 /dev/zero\n")
	if _, err := tool(10*time.Second, "", nil, loud); err == nil {
		t.Error("no error")
	}
}

func TestGateRealUsageRunsInDirWithHome(t *testing.T) {
	fakeTool(t, "agy", `printf '%s\n%s\n%s\n' "$PWD" "$HOME" "$*"`+"\n")
	home, work := t.TempDir(), t.TempDir()
	got, err := machine{}.Usage(home, work)
	want := work + "\n" + home + "\n-p /usage\n"
	if err != nil || got != want {
		t.Errorf("%q, %v", got, err)
	}
}

func TestAutoPortsReadablePathParallelSeam(t *testing.T) {
	t.Parallel()

	t.Run("concurrent-ports-readable-isolation", func(t *testing.T) {
		t.Parallel()

		t.Run("false-skips-partial-clone", func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			proj := idleProject(t)
			e := &fakeEnv{targets: targetsOf(proj), usage: usageText("90%", "90%")}
			e.onUsage = func() { t.Error("usage ran for skipped partial clone") }
			var out bytes.Buffer
			o := runOpts(home, &out)
			o.Env = e
			var seen string
			o.Ports.Readable = func(root string) bool {
				seen = root
				return false
			}
			if err := Run(o, false); err != nil {
				t.Fatalf("Run: %v\n%s", err, out.String())
			}
			if seen != proj {
				t.Errorf("Ports.Readable got %q, want %q", seen, proj)
			}
			if !strings.Contains(out.String(), "partial clone") {
				t.Errorf("expected partial clone skip, got:\n%s", out.String())
			}
		})

		t.Run("true-allows-health", func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			proj := idleProject(t)
			var out bytes.Buffer
			o := runOpts(home, &out)
			o.Env = &fakeEnv{targets: targetsOf(proj), usage: usageText("90%", "90%")}
			var seen string
			o.Ports.Readable = func(root string) bool {
				seen = root
				return true
			}
			if err := Run(o, false); err != nil {
				t.Fatalf("Run: %v\n%s", err, out.String())
			}
			if seen != proj {
				t.Errorf("Ports.Readable got %q, want %q", seen, proj)
			}
			if !strings.Contains(out.String(), "1 of 1 projects checked") {
				t.Errorf("expected project checked, got:\n%s", out.String())
			}
		})
	})

	t.Run("fallback-when-readable-unset", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		proj := idleProject(t)
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Env = &fakeEnv{targets: targetsOf(proj), usage: usageText("90%", "90%")}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "1 of 1 projects checked") {
			t.Errorf("expected fallback trail.Readable to allow checkout, got:\n%s", out.String())
		}
	})

	t.Run("concurrent-options-path-isolation-and-fallback", func(t *testing.T) {
		t.Parallel()
		fakeLook := func(file string) (string, error) { return "/fake/" + file, nil }

		t.Run("valid-custom-path", func(t *testing.T) {
			t.Parallel()
			home := homeWithBinary(t)
			var out bytes.Buffer
			o := Options{Home: home, Out: &out, GOOS: "linux", Path: "/custom/a:/custom/b", DryRun: true, timerLookPath: fakeLook}
			if got := o.path(); got != "/custom/a:/custom/b" {
				t.Fatalf("o.path() = %q, want %q", got, "/custom/a:/custom/b")
			}
			if err := On(o, Request{}); err != nil {
				t.Fatalf("On dry-run with custom Options.Path: %v\n%s", err, out.String())
			}
		})

		t.Run("invalid-quoted-path-refused", func(t *testing.T) {
			t.Parallel()
			home := homeWithBinary(t)
			var out bytes.Buffer
			o := Options{Home: home, Out: &out, GOOS: "linux", Path: `/bad"quote`, DryRun: true, timerLookPath: fakeLook}
			if got := o.path(); got != `/bad"quote` {
				t.Fatalf("o.path() = %q, want %q", got, `/bad"quote`)
			}
			err := On(o, Request{})
			if exit(err) != 2 || err == nil || strings.Contains(err.Error(), "no systemctl") {
				t.Fatalf("On dry-run with quoted Options.Path = %v (exit %d), want exit 2 PATH refusal", err, exit(err))
			}
		})

		t.Run("unset-path-falls-back-to-env", func(t *testing.T) {
			t.Parallel()
			o := Options{}
			if got, want := o.path(), os.Getenv("PATH"); got != want {
				t.Errorf("Options{}.path() = %q, want os.Getenv(PATH) = %q", got, want)
			}
		})
	})
}
