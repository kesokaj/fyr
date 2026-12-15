package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
)

// BUG-507: a development build (`go run`, a scratch `go build`) run with no
// --home wrote the real home's stores. The guard refuses every verb but
// install, update, version, list, render and diff unless the running
// fyr is the home's installed binary or --home was given (ADR-505).

// guardHome is a temporary $HOME with an installed binary, and the running
// fyr set to self: "installed" for that binary, "" for a separate dev build.
func guardHome(t *testing.T, self string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	installed := filepath.Join(home, harness.BinPath)
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	switch self {
	case "installed":
		self = installed
	case "":
		self = filepath.Join(t.TempDir(), "fyr")
		if err := os.WriteFile(self, []byte("dev build"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := guardSelf
	guardSelf = func() (string, error) { return self, nil }
	t.Cleanup(func() { guardSelf = old })
	return home
}

// asInstalled makes the running fyr the installed binary of home, for a
// test of a verb's own behaviour on an unflagged home, past the guard.
func asInstalled(t *testing.T, home string) {
	t.Helper()
	installed := filepath.Join(home, harness.BinPath)
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := guardSelf
	guardSelf = func() (string, error) { return installed, nil }
	t.Cleanup(func() { guardSelf = old })
}

// guardFor parses args as run does and returns the guard's verdict.
func guardFor(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	c := newCtx(args[0], allVerbs()[args[0]], &out)
	if stop, err := c.parse(allVerbs()[args[0]], args[1:]); stop {
		t.Fatalf("%v: parse stopped: %v %s", args, err, out.String())
	}
	if err := c.resolveHome(); err != nil {
		t.Fatal(err)
	}
	err := c.refuseRealHomeWrite()
	return out.String(), err
}

func isGuardRefusal(err error, out string) bool {
	var code exitCode
	return errors.As(err, &code) && code == 2 && strings.Contains(out, "BUG-507")
}

// Writing invocations, all guarded.
var guardedInvocations = [][]string{
	{"record", "list"},
	{"record", "get", "BUG-1"},
	{"record", "add", "bug", "--title", "x"},
	{"memory", "add", "--type", "project", "--name", "n", "--description", "d"},
	{"metrics", "ingest"},
	{"index"},
	{"index", "--global"},
	{"search", "words"},
	{"hook", "session-start"},
	{"ast", "--map"},
	{"vet", "prompt"},
	{"dream"},
	{"auto", "on"},
	{"auto", "run"},
	{"eval", "row"},
	{"models", "--refresh"},
	{"gc"},
	{"gc", "run"},
	{"gc", "on"},
	{"gc", "off"},
	{"gc", "adopt"},
	{"gc", "mark", "x"},
	{"gc", "keep", "x"},
	{"uninstall"},
	{"adopt", "skill"},
}

func TestRealHomeGuardRefusesDevBuild(t *testing.T) {
	guardHome(t, "")
	for _, args := range guardedInvocations {
		if out, err := guardFor(t, args...); !isGuardRefusal(err, out) {
			t.Errorf("%v: err = %v, out %q; want the BUG-507 refusal", args, err, out)
		}
	}
}

func TestRealHomeGuardPassesInstalledBinary(t *testing.T) {
	guardHome(t, "installed")
	for _, args := range guardedInvocations {
		if out, err := guardFor(t, args...); err != nil {
			t.Errorf("%v: err = %v, out %q; the installed binary passes", args, err, out)
		}
	}
}

// A link to the installed binary is that binary (file identity, not path).
func TestRealHomeGuardPassesLinkToInstalled(t *testing.T) {
	home := guardHome(t, "")
	link := filepath.Join(t.TempDir(), "fyr")
	if err := os.Symlink(filepath.Join(home, harness.BinPath), link); err != nil {
		t.Fatal(err)
	}
	guardSelf = func() (string, error) { return link, nil }
	if out, err := guardFor(t, "record", "list"); err != nil {
		t.Errorf("err = %v, out %q", err, out)
	}
}

// An explicit --home is the opt-in, the real home included.
func TestRealHomeGuardPassesExplicitHome(t *testing.T) {
	home := guardHome(t, "")
	for _, h := range []string{home, t.TempDir()} {
		for _, args := range guardedInvocations {
			args = append(append([]string{}, args...), "--home", h)
			if out, err := guardFor(t, args...); err != nil {
				t.Errorf("%v: err = %v, out %q", args, err, out)
			}
		}
	}
}

// install and update place the binary, so a build that is not it yet
// runs them, dry runs and --check included; version, list, render and diff
// open no store under the home.
func TestRealHomeGuardExemptions(t *testing.T) {
	guardHome(t, "")
	for _, args := range [][]string{
		{"install"}, {"update"},
		{"install", "--dry-run"}, {"update", "--check"},
		{"list"}, {"render"}, {"diff"}, {"version"},
	} {
		if out, err := guardFor(t, args...); err != nil {
			t.Errorf("%v: err = %v, out %q; not guarded", args, err, out)
		}
	}
}

// Reads and dry runs are guarded too: a read opens a store, and opening one
// migrates it forward (the review of BUG-507's fix, finding 1).
func TestRealHomeGuardRefusesReads(t *testing.T) {
	guardHome(t, "")
	for _, args := range [][]string{
		{"status"}, {"memory", "show"}, {"metrics", "show"}, {"report"},
		{"metrics", "evals"}, {"record", "import", "--dry-run"}, {"auto", "status"},
		{"auto", "run", "--dry-run"}, {"dream", "--dry-run"}, {"uninstall", "--dry-run"},
		{"eval", "--list"}, {"models"}, {"resume"}, {"git-check"},
		{"gc", "status"}, {"gc", "run", "--dry-run"}, {"gc", "log"}, {"gc", "adopt", "--dry-run"},
		{"gc", "on", "--dry-run"}, {"gc", "off", "--dry-run"},
	} {
		if out, err := guardFor(t, args...); !isGuardRefusal(err, out) {
			t.Errorf("%v: err = %v, out %q; want the BUG-507 refusal", args, err, out)
		}
	}
}

// A store at schema 0 (an empty file is an empty SQLite database) is what
// a read by a newer build migrates: refused through run, both stay empty.
func TestRealHomeGuardReadsLeaveOlderStores(t *testing.T) {
	home := guardHome(t, "")
	stores := []string{metrics.Path(home), brain.Path(home)}
	for _, p := range stores {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"metrics", "show"}, {"memory", "show"}, {"status"}} {
		var out bytes.Buffer
		if err := run(args, &out); !isGuardRefusal(err, out.String()) {
			t.Errorf("%v: err = %v, out %q", args, err, out.String())
		}
	}
	for _, p := range stores {
		if fi, err := os.Stat(p); err != nil || fi.Size() != 0 {
			t.Errorf("%s changed: %v %v", p, fi, err)
		}
	}
}

// The check failing is not evidence the running fyr is the installed one:
// no installed binary, or an unreadable executable path, refuses.
func TestRealHomeGuardRefusesWhenUnsure(t *testing.T) {
	home := guardHome(t, "installed")
	guardSelf = func() (string, error) { return "", errors.New("no executable") }
	if out, err := guardFor(t, "record", "list"); !isGuardRefusal(err, out) {
		t.Errorf("unreadable self: err = %v, out %q", err, out)
	}
	guardSelf = func() (string, error) { return filepath.Join(home, harness.BinPath), nil }
	if err := os.Remove(filepath.Join(home, harness.BinPath)); err != nil {
		t.Fatal(err)
	}
	if out, err := guardFor(t, "record", "list"); !isGuardRefusal(err, out) {
		t.Errorf("no installed binary: err = %v, out %q", err, out)
	}
}

// End to end through run: the refusal comes before any store opens, so the
// real home is untouched.
func TestRealHomeGuardRunWritesNothing(t *testing.T) {
	home := guardHome(t, "")
	for _, args := range [][]string{{"metrics", "ingest"}, {"record", "list"}, {"memory", "add", "--type", "project", "--name", "n", "--description", "d"}} {
		var out bytes.Buffer
		err := run(args, &out)
		if !isGuardRefusal(err, out.String()) {
			t.Errorf("%v: err = %v, out %q", args, err, out.String())
		}
	}
	if _, err := os.Lstat(filepath.Join(home, harness.StateDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists after the refusals: %v", harness.StateDir, err)
	}
}

// resolveHome expands a leading "~" or "~/" (and "~" + PathSeparator) via
// os.UserHomeDir before filepath.Abs so non-shell --home=~ or --home=~/sub
// never creates ./~ in cwd; ~otheruser stays unexpanded.
func TestResolveHomeTildeExpansion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)

	cases := []struct {
		name     string
		homeFlag string
		want     string
	}{
		{name: "empty defaults to HOME", homeFlag: "", want: home},
		{name: "bare tilde", homeFlag: "~", want: home},
		{name: "tilde slash", homeFlag: "~/", want: home},
		{name: "tilde sub", homeFlag: "~/sub", want: filepath.Join(home, "sub")},
		{name: "tilde nested", homeFlag: "~/a/b", want: filepath.Join(home, "a", "b")},
		{name: "tilde os sep sub", homeFlag: "~" + string(os.PathSeparator) + "sub", want: filepath.Join(home, "sub")},
		{name: "tilde otheruser unexpanded", homeFlag: "~other", want: filepath.Join(cwd, "~other")},
		{name: "tilde otheruser sub unexpanded", homeFlag: "~other/sub", want: filepath.Join(cwd, "~other", "sub")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			c := newCtx("record", allVerbs()["record"], &out)
			c.homeFlag = tc.homeFlag
			if err := c.resolveHome(); err != nil {
				t.Fatalf("resolveHome(%q) error: %v", tc.homeFlag, err)
			}
			if c.home != tc.want {
				t.Errorf("resolveHome(%q) = %q, want %q", tc.homeFlag, c.home, tc.want)
			}
			if c.homeFlag != tc.homeFlag {
				t.Errorf("resolveHome mutated homeFlag: got %q, want %q", c.homeFlag, tc.homeFlag)
			}
		})
	}
	if _, err := os.Lstat(filepath.Join(cwd, "~")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cwd/~ unexpectedly exists after resolveHome: %v", err)
	}
}

// Non-shell --home=~ and --home=~/sub through run() expand via HOME without
// creating ./~ in cwd, while preserving ADR-505 guard semantics (explicit
// --home passes; unflagged dev build still refuses; eval catches expanded ~).
func TestResolveHomeTildeGuardAndNoCwdTilde(t *testing.T) {
	home := guardHome(t, "")
	cwd := t.TempDir()
	t.Chdir(cwd)

	// Unflagged dev build is still refused under ADR-505.
	if out, err := guardFor(t, "record", "list"); !isGuardRefusal(err, out) {
		t.Errorf("unflagged dev build: err = %v, out %q; want BUG-507 refusal", err, out)
	}

	// Explicit --home=~ and --home=~/sub resolve under HOME and pass the
	// explicit-home opt-in of refuseRealHomeWrite (ADR-505).
	for _, tc := range []struct {
		flag string
		want string
	}{
		{flag: "--home=~", want: home},
		{flag: "--home=~/sub", want: filepath.Join(home, "sub")},
	} {
		var out bytes.Buffer
		c := newCtx("record", allVerbs()["record"], &out)
		if stop, err := c.parse(allVerbs()["record"], []string{"list", tc.flag}); stop {
			t.Fatalf("%s: parse stopped: %v %s", tc.flag, err, out.String())
		}
		if err := c.resolveGuardedHome(); err != nil {
			t.Fatalf("%s: resolveGuardedHome: %v (%s)", tc.flag, err, out.String())
		}
		if c.home != tc.want {
			t.Errorf("%s: c.home = %q, want %q", tc.flag, c.home, tc.want)
		}
	}

	// evalHomeRefused sees the expanded real home for --home=~.
	var evalOut bytes.Buffer
	ce := newCtx("eval", allVerbs()["eval"], &evalOut)
	if stop, err := ce.parse(allVerbs()["eval"], []string{"--home=~"}); stop {
		t.Fatalf("eval parse stopped: %v %s", err, evalOut.String())
	}
	if err := ce.resolveHome(); err != nil {
		t.Fatalf("eval resolveHome: %v", err)
	}
	if why := evalHomeRefused(ce.homeFlag, ce.home); why == "" {
		t.Errorf("evalHomeRefused(--home=~ -> %q) = empty, want real-home refusal", ce.home)
	}

	// End-to-end through run(): --home=~/sub and --home=~ must not create ./~ in cwd.
	for _, flag := range []string{"--home=~/sub", "--home=~"} {
		var out bytes.Buffer
		if err := run([]string{"record", "list", "--global", flag}, &out); err != nil {
			t.Errorf("run record list --global %s: %v (%s)", flag, err, out.String())
		}
	}
	if _, err := os.Lstat(filepath.Join(cwd, "~")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cwd/~ created by run with --home=~/sub or --home=~: %v", err)
	}
}

// Must-fail: when HOME is unset, leading-tilde --home fails closed rather than
// falling back to a literal ./~ path.
func TestResolveHomeTildeUnsetHomeFails(t *testing.T) {
	t.Setenv("HOME", "")
	t.Chdir(t.TempDir())
	for _, hf := range []string{"~", "~/sub"} {
		var out bytes.Buffer
		c := newCtx("record", allVerbs()["record"], &out)
		c.homeFlag = hf
		if err := c.resolveHome(); err == nil {
			t.Errorf("resolveHome(%q) with unset HOME = %q, nil; want error", hf, c.home)
		}
	}
}

func TestRealHomeGuardExemptsAutoCheckDrafts(t *testing.T) {
	home := guardHome(t, "")
	work := t.TempDir()
	t.Chdir(work)
	draftsPath := filepath.Join(work, "drafts.jsonl")
	if err := os.WriteFile(draftsPath, []byte(`{"kind":"finding","body":"ok"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"auto", "check-drafts"},
		{"auto", "check-drafts", "--file", draftsPath, "--class", "harness-edit", "--json"},
	} {
		if out, err := guardFor(t, args...); err != nil {
			t.Errorf("%v without --home: err=%v out=%q; want exempted", args, err, out)
		}
	}

	var out bytes.Buffer
	if err := run([]string{"auto", "check-drafts", "--file", draftsPath}, &out); err != nil {
		t.Fatalf("run auto check-drafts without --home failed: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(filepath.Join(home, harness.StateDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s created under real home by auto check-drafts: %v", harness.StateDir, err)
	}

	// Other auto subcommands remain guarded without --home.
	for _, args := range [][]string{
		{"auto", "on"},
		{"auto", "status"},
		{"auto", "run"},
		{"auto", "sim", "status"},
	} {
		if out, err := guardFor(t, args...); !isGuardRefusal(err, out) {
			t.Errorf("%v without --home: err=%v out=%q; want BUG-507 refusal", args, err, out)
		}
	}
}
