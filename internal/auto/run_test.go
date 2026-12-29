package auto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/sim"
)

var runAt = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func runOpts(home string, out *bytes.Buffer) Options {
	o := opts(home, out)
	o.Now = func() time.Time { return runAt }
	o.Env = &fakeEnv{}
	return o
}

func logOf(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir(home), "auto.log"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAutoRunOffIsOneLine(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{"missing": "", "disabled": `{"enabled": false, "conversation_idle": "1h"}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			if text != "" {
				writeConfig(t, home, text)
			}
			var out bytes.Buffer
			if err := Run(runOpts(home, &out), false); err != nil {
				t.Fatal(err)
			}
			got := logOf(t, home)
			if got != "2026-11-01T12:00:00Z G1 switch: off\n" {
				t.Errorf("%q", got)
			}
			if _, err := os.Stat(filepath.Join(dir(home), "runs.json")); err == nil {
				t.Error("a stop at G1 wrote the state")
			}
		})
	}
}

func TestAutoRunCorruptFailsClosed(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, "garbage\x07")
	var out bytes.Buffer
	err := Run(runOpts(home, &out), false)
	if exit(err) != 1 {
		t.Errorf("%v", err)
	}
	if !strings.HasPrefix(out.String(), "auto: config: ") || !strings.Contains(out.String(), "; run fyr auto off or on\n") {
		t.Errorf("%q", out.String())
	}
	if !strings.Contains(logOf(t, home), "auto: config: ") {
		t.Error("not logged")
	}
}

func TestAutoRunHeldLockStops(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	if err := ensureDir(home); err != nil {
		t.Fatal(err)
	}
	unlock, held, err := lock(home)
	if err != nil || held {
		t.Fatal(held, err)
	}
	defer unlock()
	var out bytes.Buffer
	if err := Run(runOpts(home, &out), false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logOf(t, home), "G2 lock: held by another run") {
		t.Errorf("%q", logOf(t, home))
	}
	if _, err := os.Stat(filepath.Join(dir(home), "runs.json")); err == nil {
		t.Error("a stop at G2 wrote the state")
	}
}

func TestAutoRunPassesG1AndG2(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	var out bytes.Buffer
	if err := Run(runOpts(home, &out), false); err != nil {
		t.Fatal(err)
	}
	st, found, err := loadState(home)
	if err != nil || !found || st.Date != "2026-11-01" || !st.LastRun.Equal(runAt) || !strings.Contains(st.Verdict, "0 of 0 projects checked") {
		t.Fatalf("%+v, %v, %v", st, found, err)
	}
	for _, name := range []string{"auto.log", "auto.lock", "runs.json"} {
		if info, err := os.Stat(filepath.Join(dir(home), name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}
	if info, _ := os.Stat(dir(home)); info.Mode().Perm() != 0o700 {
		t.Errorf("auto/ is %v", info.Mode())
	}
	if strings.Count(logOf(t, home), "0 of 0 projects checked") != 1 {
		t.Errorf("no verdict line: %q", logOf(t, home))
	}
	// The lock is free again: a second run passes too.
	if err := Run(runOpts(home, &out), false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(logOf(t, home), "0 of 0 projects checked") != 2 {
		t.Error("the second run held at the first's lock")
	}
}

// A day's model count is kept within the day and starts over on the next.
func TestAutoRunKeepsTheDaysCount(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	if err := ensureDir(home); err != nil {
		t.Fatal(err)
	}
	if err := saveState(home, State{Date: "2026-11-01", ModelRuns: 3, OpenAsks: 2}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	o := runOpts(home, &out)
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := loadState(home); st.ModelRuns != 3 || st.OpenAsks != 2 {
		t.Errorf("same day: %+v", st)
	}
	o.Now = func() time.Time { return runAt.Add(24 * time.Hour) }
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := loadState(home); st.ModelRuns != 0 || st.OpenAsks != 2 {
		t.Errorf("next day: %+v", st)
	}
}

// A corrupt state stops the run and stays: resetting it would hand the day's
// budget back.
func TestAutoRunCorruptStateIsKept(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{"garbage": "garbage", "negative": `{"model_runs": -1}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			if err := ensureDir(home); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir(home), "runs.json")
			os.WriteFile(p, []byte(text), 0o600)
			var out bytes.Buffer
			if err := Run(runOpts(home, &out), false); exit(err) != 1 {
				t.Errorf("%v", err)
			}
			if readFile(t, p) != text {
				t.Error("the state was rewritten")
			}
		})
	}
}

func TestAutoRunRefusesLinks(t *testing.T) {
	t.Parallel()

	t.Run("the directory", func(t *testing.T) {
		t.Parallel()
		home, other := t.TempDir(), t.TempDir()
		writeConfig(t, home, validConfig)
		if err := os.Symlink(other, dir(home)); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Run(runOpts(home, &out), false); exit(err) != 1 {
			t.Errorf("%v", err)
		}
		if entries, _ := os.ReadDir(other); len(entries) != 0 {
			t.Errorf("wrote through the link: %v", entries)
		}
	})
	for _, name := range []string{"auto.lock", "runs.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			if err := ensureDir(home); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "t")
			os.WriteFile(target, []byte("keep"), 0o600)
			if err := os.Symlink(target, filepath.Join(dir(home), name)); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := Run(runOpts(home, &out), false); exit(err) != 1 {
				t.Errorf("%v", err)
			}
			if readFile(t, target) != "keep" {
				t.Error("written through the link")
			}
		})
	}
	t.Run("auto.log", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if err := ensureDir(home); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "t")
		os.WriteFile(target, []byte("keep"), 0o600)
		os.Symlink(target, filepath.Join(dir(home), "auto.log"))
		var out bytes.Buffer
		if err := Run(runOpts(home, &out), false); err != nil {
			t.Fatal(err)
		}
		if readFile(t, target) != "keep" {
			t.Error("appended through the link")
		}
		if !strings.Contains(out.String(), "auto: log:") {
			t.Errorf("the failed log went unsaid: %q", out.String())
		}
	})
}

// treeOf is every path under the state directory with its mode and bytes.
func treeOf(t *testing.T, home string) string {
	t.Helper()
	var b strings.Builder
	root := filepath.Join(home, harness.StateDir)
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, _ := d.Info()
		data, _ := os.ReadFile(p)
		fmt.Fprintf(&b, "%s %v %s\n", p, info.Mode(), data)
		return nil
	})
	return b.String()
}

// A dry run changes nothing, in any of the states a real run writes in.
func TestAutoDryRunWritesNothing(t *testing.T) {
	t.Parallel()

	for name, prep := range map[string]func(*testing.T, string){
		"no state dir": func(*testing.T, string) {},
		"on":           func(t *testing.T, h string) { writeConfig(t, h, validConfig) },
		"off": func(t *testing.T, h string) {
			writeConfig(t, h, `{"enabled": false, "conversation_idle": "1h"}`)
		},
		"corrupt": func(t *testing.T, h string) { writeConfig(t, h, "garbage") },
		"ran before": func(t *testing.T, h string) {
			writeConfig(t, h, validConfig)
			var out bytes.Buffer
			Run(runOpts(h, &out), false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			prep(t, home)
			before := treeOf(t, home)
			var out bytes.Buffer
			Run(runOpts(home, &out), true)
			if after := treeOf(t, home); after != before {
				t.Errorf("before:\n%s\nafter:\n%s", before, after)
			}
			if out.Len() == 0 {
				t.Error("a dry run said nothing")
			}
		})
	}
}

func TestAutoDryRunNamesWhatItSkipped(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	var out bytes.Buffer
	if err := Run(runOpts(home, &out), true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"G1 switch: on, stale after 1h", "G2 lock: not taken in a dry run", "budget: not read in a dry run"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %q", want, out.String())
		}
	}
}

func TestAutoLogPrunedAtThirtyDays(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	if err := ensureDir(home); err != nil {
		t.Fatal(err)
	}
	old := runAt.Add(-31*24*time.Hour).Format(time.RFC3339) + " old\n"
	edge := runAt.Add(-29*24*time.Hour).Format(time.RFC3339) + " young\n"
	os.WriteFile(filepath.Join(dir(home), "auto.log"), []byte(old+"undated line\n"+edge), 0o600)
	var out bytes.Buffer
	if err := Run(runOpts(home, &out), false); err != nil {
		t.Fatal(err)
	}
	got := logOf(t, home)
	if strings.Contains(got, " old") || !strings.Contains(got, "undated line") || !strings.Contains(got, " young") {
		t.Errorf("%q", got)
	}
}

func TestAutoStatus(t *testing.T) {
	home := homeWithBinary(t)
	fakeManagers(t, "0")
	var out bytes.Buffer
	o := runOpts(home, &out)
	if err := Status(o); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"auto       off; timer not installed\n", "mode       stale after 1h; scope all conversations, projects & harness\n", "last run   never\n", "today      0 of 4 model runs\n", "asks       0 open\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("off: missing %q in:\n%s", want, out.String())
		}
	}
	if err := On(o, Request{ConversationIdle: "2h"}); err != nil {
		t.Fatal(err)
	}
	if err := ensureDir(home); err != nil {
		t.Fatal(err)
	}
	st := State{Date: "2026-11-01", ModelRuns: 2, OpenAsks: 3, LastRun: runAt, Verdict: "v\nw",
		Projects: map[string]Project{"/b": {Verdict: "G7 idle"}, "/a": {Verdict: "G8 dirty"}}}
	if err := saveState(home, st); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Status(o); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"auto       on; timer installed\n", "mode       stale after 2h;", "last run   2026-11-01T12:00:00Z: v w\n", "project    /a: G8 dirty\nproject    /b: G7 idle\n", "today      2 of 4 model runs\n", "asks       3 open\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("on: missing %q in:\n%s", want, out.String())
		}
	}
	// Yesterday's count is not today's.
	o.Now = func() time.Time { return runAt.Add(24 * time.Hour) }
	out.Reset()
	Status(o)
	if !strings.Contains(out.String(), "today      0 of 4 model runs\n") {
		t.Errorf("next day:\n%s", out.String())
	}
}

func TestAutoStatusSaysWhatDisagrees(t *testing.T) {
	home := homeWithBinary(t)
	fakeManagers(t, "0")
	var out bytes.Buffer
	o := runOpts(home, &out)
	writeConfig(t, home, validConfig)
	Status(o)
	if !strings.Contains(out.String(), "timer not installed, so nothing runs: run fyr auto on") {
		t.Errorf("on with no timer:\n%s", out.String())
	}
	if err := unit.Install(home, "/p", "linux"); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
	out.Reset()
	Status(o)
	if !strings.Contains(out.String(), "timer installed, and nothing runs while auto is off") {
		t.Errorf("off with a timer:\n%s", out.String())
	}
}

func TestAutoStatusCorrupt(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, "garbage")
	var out bytes.Buffer
	o := runOpts(home, &out)
	if err := Status(o); exit(err) != 1 || !strings.Contains(out.String(), "; run fyr auto off or on") {
		t.Errorf("%v, %q", err, out.String())
	}
	writeConfig(t, home, validConfig)
	ensureDir(home)
	os.WriteFile(filepath.Join(dir(home), "runs.json"), []byte("garbage"), 0o600)
	out.Reset()
	if err := Status(o); exit(err) != 1 || !strings.Contains(out.String(), "state      unreadable") {
		t.Errorf("%v, %q", err, out.String())
	}
}

func TestAutoStatusLine(t *testing.T) {
	home := homeWithBinary(t)
	fakeManagers(t, "0")
	var out bytes.Buffer
	o := runOpts(home, &out)
	if got := StatusLine(o); got != "off" {
		t.Errorf("%q", got)
	}
	if err := On(o, Request{}); err != nil {
		t.Fatal(err)
	}
	if got := StatusLine(o); got != "on, stale after 1h; timer installed; never run" {
		t.Errorf("%q", got)
	}
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if got := StatusLine(o); got != "on, stale after 1h; timer installed; last run 2026-11-01" {
		t.Errorf("%q", got)
	}
	os.WriteFile(filepath.Join(dir(home), "runs.json"), []byte("garbage"), 0o600)
	if got := StatusLine(o); !strings.Contains(got, "state unreadable") {
		t.Errorf("%q", got)
	}
	writeConfig(t, home, "garbage")
	if got := StatusLine(o); !strings.HasPrefix(got, "config unreadable: ") {
		t.Errorf("%q", got)
	}
}

// runs.json is what the plan names, in JSON a later phase can read.
func TestAutoStateShape(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(State{Projects: map[string]Project{"/a": {LastClass: "health"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"date"`, `"model_runs"`, `"last_run"`, `"projects"`, `"last_class"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("no %s in %s", key, data)
		}
	}
}

// A state a run did not write stops the run; each of these would otherwise
// reset the day's count. A day that rolled over does not stop it.
func TestAutoStateValidated(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"null":        `null`,
		"no date":     `{}`,
		"junk date":   `{"date":"junk","model_runs":99}`,
		"unknown key": `{"date":"2026-11-01","bogus":1}`,
		"ahead":       `{"date":"2026-11-03","model_runs":4}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			ensureDir(home)
			p := filepath.Join(dir(home), "runs.json")
			os.WriteFile(p, []byte(text), 0o600)
			var out bytes.Buffer
			if err := Run(runOpts(home, &out), false); exit(err) != 1 {
				t.Errorf("%v, %q", err, out.String())
			}
			if readFile(t, p) != text {
				t.Error("the state was rewritten")
			}
		})
	}
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	ensureDir(home)
	os.WriteFile(filepath.Join(dir(home), "runs.json"), []byte(`{"date":"2026-11-02","model_runs":1}`), 0o600)
	var out bytes.Buffer
	if err := Run(runOpts(home, &out), false); err != nil {
		t.Errorf("one day of grace: %v, %q", err, out.String())
	}
	if st, _, _ := loadState(home); st.ModelRuns != 1 {
		t.Errorf("the grace handed the budget back: %+v", st)
	}
}

// A dry run refuses what the real run refuses, and writes nothing doing it.
func TestAutoDryRunResolvesTheGuards(t *testing.T) {
	t.Parallel()

	t.Run("corrupt state", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		ensureDir(home)
		os.WriteFile(filepath.Join(dir(home), "runs.json"), []byte("garbage"), 0o600)
		before := treeOf(t, home)
		var out bytes.Buffer
		if err := Run(runOpts(home, &out), true); exit(err) != 1 || !strings.Contains(out.String(), "auto: state:") {
			t.Errorf("%v, %q", err, out.String())
		}
		if treeOf(t, home) != before {
			t.Error("the dry run wrote")
		}
	})
	t.Run("state ahead", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		ensureDir(home)
		os.WriteFile(filepath.Join(dir(home), "runs.json"), []byte(`{"date":"2026-11-03"}`), 0o600)
		var out bytes.Buffer
		if err := Run(runOpts(home, &out), true); exit(err) != 1 {
			t.Errorf("%v, %q", err, out.String())
		}
		out.Reset()
		if err := Status(runOpts(home, &out)); exit(err) != 1 {
			t.Errorf("status: %v, %q", err, out.String())
		}
	})
	t.Run("auto/ a link", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		if err := os.Symlink(t.TempDir(), dir(home)); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Run(runOpts(home, &out), true); exit(err) != 1 {
			t.Errorf("%v, %q", err, out.String())
		}
	})
}

// A fifo at either file must not hang the timer's run.
func TestAutoRunFifoRefused(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"auto.log", "auto.lock"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			ensureDir(home)
			if err := syscall.Mkfifo(filepath.Join(dir(home), name), 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				var out bytes.Buffer
				done <- Run(runOpts(home, &out), false)
			}()
			select {
			case err := <-done:
				if name == "auto.lock" && exit(err) != 1 {
					t.Errorf("a fifo for a lock: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the run hung on a fifo")
			}
		})
	}
}

func TestAutoRunTracksKickoffBytesAndEvidenceDropped(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := initGitRepo(t)
	writeTree(t, root, ".gitignore", ".agents/scratch/\n")
	for i := 0; i < 6; i++ {
		seedDiskTreeConversation(t, home, root, fmt.Sprintf("run-conv-%02d", i), strings.Repeat("r", 55<<10), "")
	}

	r := &run{o: Options{Home: home, RealHome: home, Repo: root, Now: func() time.Time { return runAt }}, cfg: Config{ConversationIdle: "1h"}}
	task := Task{Class: ClassHarnessEdit, Outcome: OutcomeEvalGate, ID: "PROPOSAL-1", Kept: []string{"skills/alpha/"}, Count: 6}
	k, err := writeKickoff(home, runAt, task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.prepareLearningWorker(root, &Project{}, task, k.Path); err != nil {
		t.Fatalf("prepareLearningWorker: %v", err)
	}
	defer cleanLearningInput(root)

	kBytes, err := os.ReadFile(k.Path)
	if err != nil {
		t.Fatal(err)
	}
	if r.kickoffBytes != len(kBytes) || r.kickoffBytes <= 0 || r.kickoffBytes > 8192 {
		t.Errorf("r.kickoffBytes = %d, file len = %d (want match and <= 8192)", r.kickoffBytes, len(kBytes))
	}
	if r.evidenceDropped <= 0 {
		t.Errorf("r.evidenceDropped = %d, want > 0 when 6x55KiB exceeds 256 KiB cap", r.evidenceDropped)
	}

	// Inline class also records kickoffBytes and evidenceDropped on *run.
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt }}
	for i := 0; i < 16; i++ {
		if _, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: root,
			Title: fmt.Sprintf("Inline Prop %02d", i),
			Body:  strings.NewReader(strings.Repeat("proposal-line\n", 180)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	rInline := &run{o: Options{Home: home, RealHome: home, Repo: root, Now: func() time.Time { return runAt }}, cfg: Config{ConversationIdle: "1h"}}
	tInline := Task{Class: ClassRetroLite, Outcome: OutcomeDrafts, DraftsOnly: true, Count: 6}
	kInline, err := writeKickoff(home, runAt.Add(time.Minute), tInline)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rInline.prepareLearningWorker(root, &Project{}, tInline, kInline.Path); err != nil {
		t.Fatalf("prepareLearningWorker(inline): %v", err)
	}
	kInlineBytes, err := os.ReadFile(kInline.Path)
	if err != nil {
		t.Fatal(err)
	}
	if rInline.kickoffBytes != len(kInlineBytes) || rInline.kickoffBytes <= 0 {
		t.Errorf("rInline.kickoffBytes = %d, file len = %d", rInline.kickoffBytes, len(kInlineBytes))
	}
	if rInline.evidenceDropped <= 0 {
		t.Errorf("rInline.evidenceDropped = %d, want > 0 on oversized inline corpus", rInline.evidenceDropped)
	}
}

func TestAutoBackgroundRunHarness2Telemetry(t *testing.T) {
	t.Parallel()

	home, realHome := t.TempDir(), t.TempDir()
	root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
	writeTree(t, root, ".gitignore", ".agents/scratch/\n")
	git(t, root, "add", ".gitignore")
	git(t, root, "commit", "-q", "-m", "ignore scratch")
	git(t, root, "push", "-q")
	backdate(t, root)
	for i := 0; i < 6; i++ {
		seedDiskTreeConversation(t, home, root, fmt.Sprintf("tel-conv-%02d", i), strings.Repeat("r", 55<<10), "")
	}
	if err := ensureDir(home); err != nil {
		t.Fatal(err)
	}
	if err := saveState(home, State{Date: runAt.Format("2006-01-02"), Projects: map[string]Project{root: {LastClass: ClassRetroLite}}}); err != nil {
		t.Fatal(err)
	}

	alphaV2 := "---\nname: alpha\ndescription: alpha\n---\n# alpha telemetry\n- step 1\n- step 2\n"
	parentSHA := git(t, root, "rev-parse", "HEAD")
	candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", alphaV2, "prior")
	rawDiff, err := applyGitBytes(root, nil, "diff", "--unified=0", "--no-color", "--end-of-options", parentSHA, candSHA, "--", "skills/")
	if err != nil {
		t.Fatal(err)
	}
	priorSig := sim.NormalizeDiffSignature(string(rawDiff))
	if _, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
		RootCause: "telemetry prior dup", SourceKind: "auto_harness_edit",
		Files: []string{"skills/alpha/SKILL.md"}, What: "prior not_kept",
		EvalVerdict: "not_kept", FieldStatus: "n/a", DiffSig: priorSig,
		Provenance: "derived", Now: runAt.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	o := gateOpts(home, realHome, root, &out)
	baseWork := makeCandidateBranchWork(t, root, alphaV2)
	o.Work = func(ctx context.Context, wo isolate.WorkerOptions, kickoffs ...string) ([]isolate.WorkerResult, error) {
		res, err := baseWork(ctx, wo, kickoffs...)
		if err != nil || len(res) == 0 {
			return res, err
		}
		relDir := filepath.ToSlash(filepath.Join(".agents", "scratch", "work", "tel-test", res[0].Name))
		absDir := filepath.Join(root, filepath.FromSlash(relDir))
		if err := os.MkdirAll(absDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(absDir, "auto-drafts.jsonl"), []byte(`{"kind":"bogus_kind","body":"invalid line"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		res[0].Drafts, res[0].DraftsDir = 1, relDir
		return res, nil
	}
	evalCalls := 0
	o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
		evalCalls++
		return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs}, nil
	}
	if err := Run(o, false); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	if evalCalls != 0 {
		t.Fatalf("evalCalls = %d, want 0 on dup short-circuit", evalCalls)
	}

	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
	s.Close()
	if err != nil || len(rows) != 1 {
		t.Fatalf("QueryBackgroundRuns = (%+v, %v), want 1 row", rows, err)
	}
	row := rows[0]
	if row.KickoffBytes <= 0 || row.EvidenceDropped <= 0 || row.DraftsInvalid != 1 || row.EvalSessionsSaved != 18 || row.DupShortCircuits != 1 {
		t.Fatalf("background_runs v16 telemetry = %+v, want KickoffBytes>0, EvidenceDropped>0, DraftsInvalid=1, EvalSessionsSaved=18, DupShortCircuits=1", row)
	}
}

func TestAutoDailyGC(t *testing.T) {
	t.Parallel()

	t.Run("normal_invocation_leaves_runs_json_untouched", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		runsPath := filepath.Join(dir(home), "runs.json")
		var gotNow time.Time
		var calls int
		var runsBeforeGC []byte
		o.GC = func(now time.Time) error {
			calls++
			gotNow = now
			var err error
			runsBeforeGC, err = os.ReadFile(runsPath)
			if err != nil {
				t.Fatalf("read runs.json during GC: %v", err)
			}
			return nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\nout=%s", err, out.String())
		}
		if calls != 1 || !gotNow.Equal(runAt) {
			t.Fatalf("GC calls=%d gotNow=%v, want 1 and %v", calls, gotNow, runAt)
		}
		runsAfterGC, err := os.ReadFile(runsPath)
		if err != nil {
			t.Fatalf("read runs.json after GC: %v", err)
		}
		if !bytes.Equal(runsBeforeGC, runsAfterGC) {
			t.Fatalf("runs.json changed during GC:\nbefore: %s\nafter:  %s", runsBeforeGC, runsAfterGC)
		}
		if strings.Contains(strings.ToLower(string(runsAfterGC)), "gc") {
			t.Fatalf("runs.json unexpectedly contains gc field: %s", runsAfterGC)
		}
	})

	t.Run("dry_run_and_nil_skip", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		calls := 0
		o.GC = func(time.Time) error {
			calls++
			return nil
		}
		if err := Run(o, true); err != nil {
			t.Fatalf("dryRun=true: %v", err)
		}
		if calls != 0 {
			t.Fatalf("dryRun=true invoked GC %d times, want 0", calls)
		}
		oDry := o
		oDry.DryRun = true
		if err := Run(oDry, false); err != nil {
			t.Fatalf("Options.DryRun=true: %v", err)
		}
		if calls != 0 {
			t.Fatalf("Options.DryRun=true invoked GC %d times, want 0", calls)
		}
		oNil := runOpts(home, &out)
		oNil.GC = nil
		if err := Run(oNil, false); err != nil {
			t.Fatalf("nil GC: %v", err)
		}
	})

	t.Run("error_logged_without_failing_sweep", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.GC = func(time.Time) error {
			return errors.New("gc failed\nsecond line")
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run failed on GC error: %v", err)
		}
		const wantMsg = "gc: gc failed second line"
		if !strings.Contains(out.String(), wantMsg) {
			t.Fatalf("stdout missing %q:\n%s", wantMsg, out.String())
		}
		if logBody := logOf(t, home); !strings.Contains(logBody, wantMsg) {
			t.Fatalf("auto.log missing %q:\n%s", wantMsg, logBody)
		}
	})
}

func TestRecordSweepRunPersistsProposalsWritten(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := initGitRepo(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	r := &run{
		o: Options{Home: home, Now: func() time.Time { return now }},
	}
	draftsDir := filepath.Join(isolate.Root(home, "sandbox"), "drafts", "prop-run")
	if err := os.MkdirAll(draftsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	jsonl := strings.Join([]string{
		`{"kind":"proposal","target":"project","title":"Persist count one","body":"Body 1."}`,
		`{"kind":"proposal","target":"harness","title":"Persist count two","body":"Body 2."}`,
		`{"kind":"finding","body":"Does not count as proposal"}`,
		`{"kind":"proposal","target":"invalid","title":"Invalid","body":"Does not count."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(draftsDir, "auto-drafts.jsonl"), []byte(jsonl), 0o600); err != nil {
		t.Fatal(err)
	}
	res := isolate.WorkerResult{Name: "prop-run", Verdict: "PASS", Drafts: 1, DraftsDir: draftsDir}
	if _, _, _, err := r.collectAutoDrafts(root, "prop-run", ClassRetroLite, res); err != nil {
		t.Fatalf("collectAutoDrafts: %v", err)
	}
	r.recordSweepRun(now, false, func(string) {})

	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
	s.Close()
	if err != nil || len(rows) != 1 {
		t.Fatalf("QueryBackgroundRuns = (%+v, %v), want 1 row", rows, err)
	}
	if rows[0].ProposalsWritten != 2 || rows[0].DraftsInvalid != 1 {
		t.Fatalf("background_runs row = %+v, want ProposalsWritten=2 DraftsInvalid=1", rows[0])
	}
}

func TestAutoIndexRefresh(t *testing.T) {
	t.Parallel()

	t.Run("runs_after_daily_gc_without_mutating_runs_json", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		var order []string
		var stateBefore []byte
		o.GC = func(time.Time) error {
			order = append(order, "gc")
			var err error
			stateBefore, err = os.ReadFile(filepath.Join(dir(home), "runs.json"))
			return err
		}
		o.Ports.IndexRefresh = func(ctx context.Context) error {
			if ctx == nil {
				t.Error("IndexRefresh received nil context")
			}
			order = append(order, "index")
			return nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(order) != 2 || order[0] != "gc" || order[1] != "index" {
			t.Fatalf("order = %v, want [gc index]", order)
		}
		stateAfter, err := os.ReadFile(filepath.Join(dir(home), "runs.json"))
		if err != nil {
			t.Fatalf("read runs.json: %v", err)
		}
		if !bytes.Equal(stateBefore, stateAfter) {
			t.Fatalf("IndexRefresh mutated runs.json:\nbefore=%s\nafter=%s", stateBefore, stateAfter)
		}
	})

	t.Run("dry_run_skips_index_refresh", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		called := false
		o.Ports.IndexRefresh = func(context.Context) error {
			called = true
			return nil
		}
		if err := Run(o, true); err != nil {
			t.Fatalf("Run(dry): %v", err)
		}
		if called {
			t.Fatal("IndexRefresh ran during --dry-run")
		}
	})

	t.Run("nil_index_refresh_is_noop", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Ports.IndexRefresh = nil
		if err := Run(o, false); err != nil {
			t.Fatalf("Run(nil IndexRefresh): %v", err)
		}
	})

	t.Run("error_logged_without_failing_sweep", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Ports.IndexRefresh = func(context.Context) error {
			return errors.New("index failed\nsecond line")
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run failed on IndexRefresh error: %v", err)
		}
		const wantMsg = "index: index failed second line"
		if !strings.Contains(out.String(), wantMsg) {
			t.Fatalf("stdout missing %q:\n%s", wantMsg, out.String())
		}
		if logBody := logOf(t, home); !strings.Contains(logBody, wantMsg) {
			t.Fatalf("auto.log missing %q:\n%s", wantMsg, logBody)
		}
	})
}

func TestRecordSweepRunBlockedOutcomes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name        string
		haltReason  string
		workerRan   bool
		failed      bool
		extraFail   bool
		wantOutcome string
	}{
		{name: "g9_usage_unreadable_zero_workers", haltReason: "G9_USAGE_UNREADABLE", wantOutcome: "blocked"},
		{name: "g9_pool_unreadable_zero_workers", haltReason: "G9_POOL_UNREADABLE", wantOutcome: "blocked"},
		{name: "g3_power_zero_workers", haltReason: "G3_POWER", wantOutcome: "blocked"},
		{name: "g9_usage_unreadable_after_worker", haltReason: "G9_USAGE_UNREADABLE", workerRan: true, wantOutcome: "pass"},
		{name: "g9_usage_unreadable_with_run_failed", haltReason: "G9_USAGE_UNREADABLE", failed: true, wantOutcome: "fail"},
		{name: "g9_usage_unreadable_with_extra_fail", haltReason: "G9_USAGE_UNREADABLE", extraFail: true, wantOutcome: "fail"},
		{name: "g9_cooldown", haltReason: "G9_COOLDOWN", wantOutcome: "pass"},
		{name: "g9_daily_cap", haltReason: "G9_DAILY_CAP", wantOutcome: "pass"},
		{name: "g9_budget_floor", haltReason: "G9_BUDGET_FLOOR", wantOutcome: "pass"},
		{name: "g1_switch_off", haltReason: "G1_SWITCH_OFF", wantOutcome: "pass"},
		{name: "normal_no_tasks_due", haltReason: "", wantOutcome: "pass"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			r := &run{
				o:          Options{Home: home, Now: func() time.Time { return now }},
				haltReason: tc.haltReason,
				workerRan:  tc.workerRan,
				failed:     tc.failed,
			}
			r.recordSweepRun(now, tc.extraFail, func(string) {})
			s, err := metrics.Open(metrics.Path(home))
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
			s.Close()
			if err != nil || len(rows) != 1 {
				t.Fatalf("QueryBackgroundRuns = (%+v, %v), want 1 row", rows, err)
			}
			if rows[0].Outcome != tc.wantOutcome {
				t.Errorf("Outcome = %q, want %q (haltReason=%q)", rows[0].Outcome, tc.wantOutcome, rows[0].HaltReason)
			}
		})
	}
}

func TestAutoG9UnreadableShortCircuitsSelectModelTaskAndRecordsBlocked(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		env             *fakeEnv
		wantSelectCalls int
		wantHalt        string
		wantOutcome     string
	}{
		{
			name:            "usage_command_error_short_circuits_and_blocks",
			env:             &fakeEnv{usageErr: errors.New("agy: exit status 1 (stderr: not logged in)")},
			wantSelectCalls: 1,
			wantHalt:        "G9_USAGE_UNREADABLE",
			wantOutcome:     "blocked",
		},
		{
			name:            "usage_parse_error_short_circuits_and_blocks",
			env:             &fakeEnv{usage: "not logged in\n"},
			wantSelectCalls: 1,
			wantHalt:        "G9_USAGE_UNREADABLE",
			wantOutcome:     "blocked",
		},
		{
			name:            "usage_low_quota_still_evaluates_subsequent_projects",
			env:             &fakeEnv{usage: usageText("10%", "90%")},
			wantSelectCalls: 3,
			wantHalt:        "G9_BUDGET_FLOOR",
			wantOutcome:     "pass",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			o := runOpts(home, &bytes.Buffer{})
			o.Env = tc.env

			selectCalls := 0
			r := &run{
				o:   o,
				env: tc.env,
				say: func(string) {},
				selectTaskFn: func(string, *Project, []Finding) (*Task, string) {
					selectCalls++
					return &Task{Class: ClassRetroLite, DraftsOnly: true}, ""
				},
			}
			for i := 0; i < 3; i++ {
				var p Project
				verdict := r.health(t.TempDir(), &p, projectRead{})
				if !strings.Contains(verdict, "G9 ") {
					t.Errorf("project %d verdict = %q, want G9 stop line", i, verdict)
				}
			}
			if selectCalls != tc.wantSelectCalls {
				t.Errorf("selectModelTask calls = %d, want %d", selectCalls, tc.wantSelectCalls)
			}
			if tc.env.usageCalls != 1 {
				t.Errorf("env.Usage calls = %d, want 1", tc.env.usageCalls)
			}
			if r.haltReason != tc.wantHalt {
				t.Errorf("haltReason = %q, want %q", r.haltReason, tc.wantHalt)
			}

			r.recordSweepRun(runAt, false, func(string) {})
			s, err := metrics.Open(metrics.Path(home))
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
			s.Close()
			if err != nil || len(rows) != 1 {
				t.Fatalf("QueryBackgroundRuns = (%+v, %v), want 1 row", rows, err)
			}
			if rows[0].Outcome != tc.wantOutcome || rows[0].HaltReason != tc.wantHalt {
				t.Errorf("row = (outcome=%q halt=%q), want (%q, %q)", rows[0].Outcome, rows[0].HaltReason, tc.wantOutcome, tc.wantHalt)
			}
		})
	}

	t.Run("end_to_end_g3_power_records_blocked", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.GOOS = "linux"
		o.Env = &fakeEnv{supplies: []Supply{{Name: "BAT0", Type: "Battery", Online: "0"}}}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v", err)
		}
		s, err := metrics.Open(metrics.Path(home))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
		s.Close()
		if err != nil || len(rows) != 1 {
			t.Fatalf("QueryBackgroundRuns = (%+v, %v), want 1 row", rows, err)
		}
		if rows[0].Outcome != "blocked" || rows[0].HaltReason != "G3_POWER" {
			t.Errorf("G3 row = (outcome=%q halt=%q), want (blocked, G3_POWER)", rows[0].Outcome, rows[0].HaltReason)
		}
	})

	t.Run("task_nil_unreadable_usage_consistent_across_1_and_2_projects", func(t *testing.T) {
		t.Parallel()
		for _, numProjects := range []int{1, 2} {
			home := t.TempDir()
			writeConfig(t, home, validConfig)
			env := &fakeEnv{usageErr: errors.New("agy: exit status 1 (stderr: auth expired)")}
			o := runOpts(home, &bytes.Buffer{})
			o.Env = env
			r := &run{
				o:            o,
				env:          env,
				say:          func(string) {},
				selectTaskFn: func(string, *Project, []Finding) (*Task, string) { return nil, "no model task due" },
			}
			for i := 0; i < numProjects; i++ {
				var p Project
				_ = r.health(t.TempDir(), &p, projectRead{})
			}
			if r.haltReason != "G9_USAGE_UNREADABLE" {
				t.Errorf("numProjects=%d haltReason = %q, want G9_USAGE_UNREADABLE", numProjects, r.haltReason)
			}
			r.recordSweepRun(runAt, false, func(string) {})
			s, err := metrics.Open(metrics.Path(home))
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
			s.Close()
			if err != nil || len(rows) != 1 {
				t.Fatalf("numProjects=%d QueryBackgroundRuns = (%+v, %v)", numProjects, rows, err)
			}
			if rows[0].Outcome != "blocked" || rows[0].HaltReason != "G9_USAGE_UNREADABLE" {
				t.Errorf("numProjects=%d row = (outcome=%q halt=%q), want (blocked, G9_USAGE_UNREADABLE)", numProjects, rows[0].Outcome, rows[0].HaltReason)
			}
		}
	})
}

func TestAutoSubtestsParallelSeam(t *testing.T) {
	t.Parallel()

	t.Run("readable-true-and-index-refresh", func(t *testing.T) {
		t.Parallel()
		runSubtestParallelReadableCase(t, true, "/seam/a:/usr/bin", "1 of 1 projects checked")
	})

	t.Run("readable-false-skips-partial-clone", func(t *testing.T) {
		t.Parallel()
		runSubtestParallelReadableCase(t, false, "/seam/b:/usr/bin", "partial clone")
	})

	t.Run("paused-isolated-home-halts-g1", func(t *testing.T) {
		t.Parallel()
		runSubtestParallelPausedCase(t)
	})

	t.Run("quoted-options-path-refused-dry-run", func(t *testing.T) {
		t.Parallel()
		home := homeWithBinary(t)
		var out bytes.Buffer
		o := Options{Home: home, Out: &out, GOOS: "linux", Path: `/bad"seam`, DryRun: true}
		if err := On(o, Request{}); exit(err) != 2 {
			t.Fatalf("On dry-run with quoted Path = %v (exit %d), want exit 2", err, exit(err))
		}
	})
}

func runSubtestParallelReadableCase(t *testing.T, allow bool, customPath, wantSubstr string) {
	t.Helper()
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	proj := idleProject(t)
	env := &fakeEnv{targets: targetsOf(proj), usage: usageText("90%", "90%")}
	if !allow {
		env.onUsage = func() { t.Error("usage ran for skipped partial clone") }
	}
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Path = customPath
	o.Env = env
	var seenRoot string
	var refreshed int
	o.Ports.Readable = func(root string) bool {
		seenRoot = root
		return allow
	}
	o.Ports.IndexRefresh = func(context.Context) error {
		refreshed++
		return nil
	}
	if err := Run(o, false); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	if seenRoot != proj || refreshed != 1 || o.path() != customPath {
		t.Errorf("isolation mismatch: seenRoot=%q want=%q refreshed=%d path=%q", seenRoot, proj, refreshed, o.path())
	}
	if !strings.Contains(out.String(), wantSubstr) {
		t.Errorf("output missing %q:\n%s", wantSubstr, out.String())
	}
}

func runSubtestParallelPausedCase(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	writeConfig(t, home, validConfig)
	if _, err := Pause(home, runAt, 2*time.Hour); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Path = "/seam/paused:/usr/bin"
	o.Dream = func() error { t.Error("Dream ran while paused"); return nil }
	o.Ports.IndexRefresh = func(context.Context) error { t.Error("IndexRefresh ran while paused"); return nil }
	if err := Run(o, false); err != nil {
		t.Fatalf("Run(paused): %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "G1 paused: until ") {
		t.Errorf("paused output missing G1 paused:\n%s", out.String())
	}
}
