package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
)

// TestRunInstallStatusUninstall drives the CLI end to end against a plain-copy
// repo and a fixture-seeded scratch home so install takes the plain path
// without rebuilding or fsyncing every unchanged file.
func TestRunInstallStatusUninstall(t *testing.T) {
	t.Parallel()
	repo := fixturePlainRepo(t)
	home := copyInstallFixture(t)
	for _, rel := range []string{
		harness.BinPath,
		filepath.Join(harness.AgyRoot, "rules", "AGENTS.md"),
		filepath.Join(harness.StateDir, "state.json"),
	} {
		if err := os.Remove(filepath.Join(home, rel)); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"install", "--repo", repo, "--home", home}, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "files managed") {
		t.Errorf("install output:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, harness.BinPath)); err != nil {
		t.Errorf("binary not installed: %v", err)
	}
	out.Reset()
	if err := run([]string{"status", "--repo", repo, "--home", home}, &out); err != nil {
		t.Fatalf("status: %v\n%s", err, out.String())
	}
	for _, want := range []string{"binary     ", "drift      none"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status missing %q:\n%s", want, out.String())
		}
	}
	// The binary line reads the installed file's build info: the test binary
	// was copied there, so the line must carry its version, never "unknown".
	if strings.Contains(out.String(), "binary     unknown") {
		t.Errorf("status could not read the installed binary's build info:\n%s", out.String())
	}
	out.Reset()
	if err := run([]string{"uninstall", "--home", home}, &out); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	// The vendor roots themselves are kept on purpose (pruneEmptyDirs stops
	// there); everything the manifest listed under them is gone.
	for _, rel := range []string{filepath.Join(harness.AgyRoot, "rules", "AGENTS.md"), filepath.Join(harness.AgyRoot, "skills"), filepath.Join(harness.AgyRoot, "agents"), harness.BinPath} {
		if _, err := os.Stat(filepath.Join(home, rel)); !os.IsNotExist(err) {
			t.Errorf("~/%s should be gone after uninstall, stat err = %v", rel, err)
		}
	}
	out.Reset()
	if err := run([]string{"status", "--repo", repo, "--home", home}, &out); err == nil {
		t.Error("status after uninstall should report exit 1")
	}
}

// TestInstallLeavesClaudeCodeAlone: the files an operator keeps under
// ~/.claude — the settings an install before ADR-062 wrote two keys into, a
// hand-written CLAUDE.md — are read by no verb: install and status leave
// their bytes as they are, write nothing beside them, and print no line about
// them (plan fyr Phase 2, D2).
func TestInstallLeavesClaudeCodeAlone(t *testing.T) {
	t.Parallel()
	repo := fixturePlainRepo(t)
	home := copyInstallFixture(t)
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := map[string]string{
		"settings.json": `{"attribution": {"commit": ""}, "autoCompactWindow": 300000, "theme": "dark"}` + "\n",
		"CLAUDE.md":     "my own notes\n",
	}
	for name, body := range mine {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	for _, args := range [][]string{{"install"}, {"status"}} {
		if err := run(append(args, "--repo", repo, "--home", home), &out); err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out.String())
		}
	}
	for name, body := range mine {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != body {
			t.Errorf("~/.claude/%s changed: %q", name, got)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != len(mine) {
		t.Errorf("a verb wrote under ~/.claude: %v", entries)
	}
	if s := strings.ReplaceAll(out.String(), repo, "<repo>"); strings.Contains(s, ".claude") || strings.Contains(s, "settings.json") { // the repo path of a worktree under .claude/ is not a line about ~/.claude; a skill's *-settings-*.png is not one either
		t.Errorf("install or status printed a line about ~/.claude:\n%s", out.String())
	}
}

func TestSyncVerbRetired(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Cleanup(withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{harness.ChildEnv: "1"}
	}))
	for _, args := range [][]string{
		{"sync"},
		{"sync", "--repo", repo, "--home", home},
		{"sync", "--dry-run", "--repo", repo, "--home", home},
	} {
		var out bytes.Buffer
		err := run(args, &out)
		if exitOf(err) != 2 || !strings.Contains(out.String(), `fyr: unknown command "sync"`) {
			t.Errorf("run(%v): exit=%d out=%q; want exit 2 unknown command \"sync\"", args, exitOf(err), out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(home, harness.StateDir, "state.json")); !os.IsNotExist(err) {
		t.Errorf("retired sync wrote state.json: %v", err)
	}
	var helpOut bytes.Buffer
	if err := run([]string{"help", "sync"}, &helpOut); exitOf(err) != 2 || !strings.Contains(helpOut.String(), `unknown command "sync"`) {
		t.Errorf("help sync: exit=%d out=%q; want exit 2 unknown command \"sync\"", exitOf(err), helpOut.String())
	}
	// Positive check: canonical install still works.
	var instOut bytes.Buffer
	if err := run([]string{"install", "--dry-run", "--repo", repo, "--home", home}, &instOut); err != nil {
		t.Fatalf("install --dry-run: %v\n%s", err, instOut.String())
	}
}

func TestDiffVerbShowsDrift(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Cleanup(withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{harness.ChildEnv: "1"}
	}))
	var out bytes.Buffer
	if err := run([]string{"install", "--repo", repo, "--home", home}, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	victim := filepath.Join(home, harness.AgyRoot, "rules", "AGENTS.md")
	if err := os.WriteFile(victim, []byte("drifted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	_ = run([]string{"diff", "--repo", repo, "--home", home}, &out)
	if !strings.Contains(out.String(), "-drifted") || !strings.Contains(out.String(), "AGENTS.md") {
		t.Errorf("diff printed no hunk for the drifted file:\n%s", out.String())
	}
}

// BUG-080: a relative --home beside --repo resolved against the repo
// directory on a real install (Reinstall runs the build's install with
// cmd.Dir = repo) and against the invoking directory on --dry-run. --home is
// made absolute before anything runs.
func TestRelativeHomeResolvesAgainstTheInvokingDirectory(t *testing.T) {
	repo := scratchClone(t) // the rebuild's child runs with cmd.Dir = repo
	cwd := t.TempDir()
	t.Chdir(cwd)
	want := filepath.Join(cwd, "rel-home")
	copyInstallFixtureInto(t, want)
	if err := os.Remove(filepath.Join(want, harness.StateDir, "state.json")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"install", "--repo", repo, "--home", "rel-home"}, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(want, harness.StateDir, "state.json")); err != nil {
		t.Errorf("the install did not land under the invoking directory's rel-home: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "rel-home")); err == nil {
		t.Errorf("a rel-home directory appeared inside the repository (the child install resolved it against cmd.Dir)")
	}
}

func TestInstallDryRunWithoutGoOnPath(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	bin := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	repo := scratchClone(t)
	home := t.TempDir()
	t.Setenv(harness.ChildEnv, "")
	t.Setenv("PATH", bin)

	var out bytes.Buffer
	if err := run([]string{"install", "--dry-run", "--repo", repo, "--home", home}, &out); err != nil {
		t.Fatalf("install --dry-run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "[dry-run]") || !strings.Contains(out.String(), "would be copied, not rebuilt") || strings.Contains(out.String(), "was copied") {
		t.Errorf("unexpected dry-run no-go output:\n%s", out.String())
	}
}

func TestInstallScratchLabel(t *testing.T) {
	t.Parallel()
	repo := fixturePlainRepo(t)
	ws := t.TempDir()
	scratch := filepath.Join(ws, ".agents", "scratch")
	scratchHome := filepath.Join(scratch, "test-home")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}

	// Dry-run writes no .fyr-gc.json marker.
	var out bytes.Buffer
	if err := run([]string{"install", "--dry-run", "--repo", repo, "--home", scratchHome}, &out); err != nil {
		t.Fatalf("install --dry-run: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(gc.DirMarkerPath(scratchHome)); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly created marker: %v", err)
	}

	// Real install strictly inside .agents/scratch/ stamps 24h dir marker.
	copyInstallFixtureInto(t, scratchHome)
	out.Reset()
	if err := run([]string{"install", "--repo", repo, "--home", scratchHome}, &out); err != nil {
		t.Fatalf("install scratch home: %v\n%s", err, out.String())
	}
	m, err := gc.ReadDirMarker(scratchHome)
	if err != nil {
		t.Fatalf("ReadDirMarker(%s): %v", scratchHome, err)
	}
	if m.Mode != gc.ModeDir || m.Producer != "install-scratch-home" || m.TTL != gc.TTLSandbox || m.OwnerPID != 0 {
		t.Errorf("unexpected scratch marker: %+v", m)
	}

	// Non-scratch --home gets NO marker.
	nonScratch := copyInstallFixture(t)
	out.Reset()
	if err := run([]string{"install", "--repo", repo, "--home", nonScratch}, &out); err != nil {
		t.Fatalf("install non-scratch home: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(gc.DirMarkerPath(nonScratch)); !os.IsNotExist(err) {
		t.Errorf("non-scratch home unexpectedly got marker: %v", err)
	}

	// Installing directly into .agents/scratch container itself never stamps .agents/scratch/.fyr-gc.json.
	copyInstallFixtureInto(t, scratch)
	out.Reset()
	if err := run([]string{"install", "--repo", repo, "--home", scratch}, &out); err != nil {
		t.Fatalf("install into scratch container: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(gc.DirMarkerPath(scratch)); !os.IsNotExist(err) {
		t.Errorf(".agents/scratch container unexpectedly got marker: %v", err)
	}

	// Symlink inside .agents/scratch/ is never followed to stamp a marker outside scratch.
	outside := t.TempDir()
	symHome := filepath.Join(scratch, "sym-home")
	if err := os.Symlink(outside, symHome); err != nil {
		t.Fatal(err)
	}
	labelInstallScratchHome(symHome)
	if _, err := os.Lstat(gc.DirMarkerPath(outside)); !os.IsNotExist(err) {
		t.Errorf("symlink scratch home unexpectedly stamped target outside scratch: %v", err)
	}

	// Pinned scratch home (.fyr-keep) is never stamped with .fyr-gc.json.
	pinnedHome := filepath.Join(scratch, "pinned-home")
	copyInstallFixtureInto(t, pinnedHome)
	if err := gc.PinPath(pinnedHome); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"install", "--repo", repo, "--home", pinnedHome}, &out); err != nil {
		t.Fatalf("install pinned scratch home: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(gc.DirMarkerPath(pinnedHome)); !os.IsNotExist(err) {
		t.Errorf("pinned scratch home unexpectedly got marker: %v", err)
	}
}
