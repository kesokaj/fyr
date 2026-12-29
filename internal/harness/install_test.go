package harness

import (
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInventoryAndRender(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	skills, err := loadSkills(DirSource(repo))
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 2 || skills[0].Name != "alpha" || skills[1].Name != "beta" {
		t.Fatalf("skills = %+v", skills)
	}
	if !skills[1].SlashOnly || skills[0].SlashOnly {
		t.Errorf("SlashOnly wrong: %+v", skills)
	}
	inv, err := LoadInventory(DirSource(repo))
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Commands) != 1 || inv.Commands[0].Name != "deploy" || inv.Commands[0].Description != "Deploy the thing" {
		t.Errorf("commands = %+v", inv.Commands)
	}
	if len(inv.Rules) != 1 || inv.Rules[0].Description != "Go style" {
		t.Errorf("rules = %+v", inv.Rules)
	}
	ctx, err := RenderContext(DirSource(repo))
	if err != nil {
		t.Fatal(err)
	}
	s := string(ctx)
	if !strings.HasPrefix(s, Marker+"\n# AGENTS.md") {
		t.Errorf("context should start with the marker and AGENTS.md:\n%s", s[:80])
	}
	for _, want := range []string{"## Environment & Stack", Canary} {
		if !strings.Contains(s, want) {
			t.Errorf("context missing %q", want)
		}
	}
	for _, unwanted := range []string{"## Installed", "Alpha does things"} {
		if strings.Contains(s, unwanted) {
			t.Errorf("deployed context should omit inventory/descriptions (%q)", unwanted)
		}
	}
	// The canary is the LAST line: a check that reads it proves the whole
	// file loaded (BUG-085). Anything after it would be unproven.
	if !strings.HasSuffix(s, "\n"+Canary+"\n") {
		t.Errorf("context should end with the canary line %q, ends with %q", Canary, s[max(0, len(s)-80):])
	}
	full := RenderInventory(inv)
	for _, want := range []string{"| `alpha` | auto |", "| `beta` | `/beta` |", "| `reviewer` | pro |", "| `/deploy` |", "| `go-style` |", "Beta: slash only"} {
		if !strings.Contains(full, want) {
			t.Errorf("full inventory missing %q", want)
		}
	}
}

func TestInstallStatusResyncUninstall(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	home := t.TempDir()
	self := []byte("#!/bin/sh\necho fyr\n")

	// A file the operator keeps under ~/.claude is not the installer's: it
	// survives install and uninstall, and no file is written beside it.
	claudeMD := filepath.Join(home, ".claude", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(claudeMD), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeMD, []byte("my own notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	files, err := Plan(DirSource(repo), self)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Install(DirSource(repo), home, files, false, &out); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		".gemini/config/hooks.json",
		".gemini/config/rules/AGENTS.md",
		".gemini/config/skills/alpha/SKILL.md",
		".gemini/config/skills/alpha/references/notes.md",
		".gemini/config/skills/beta/SKILL.md",
		".gemini/config/agents/reviewer/agent.md",
		".gemini/config/workflows/deploy.md",
		".gemini/config/rules/go-style.md",
		".local/bin/fyr",
		StateDir + "/state.json",
	} {
		if _, err := os.Stat(filepath.Join(home, rel)); err != nil {
			t.Errorf("expected %s after install: %v", rel, err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(home, ".claude")); len(entries) != 1 {
		t.Errorf("install wrote under ~/.claude: %v", entries)
	}
	if got, _ := os.ReadFile(claudeMD); string(got) != "my own notes\n" {
		t.Errorf("the operator's CLAUDE.md was touched: %q", got)
	}
	if info, _ := os.Stat(filepath.Join(home, BinPath)); info.Mode().Perm()&0o100 == 0 {
		t.Errorf("binary should be executable, mode %v", info.Mode())
	}

	report, err := Status(home, files)
	if err != nil {
		t.Fatal(err)
	}
	if report.Drift() || report.Counts["foreign"] != 0 {
		t.Errorf("fresh install should be clean: %+v", report.Counts)
	}
	// status and diff plan without the binary; the installed one is not stale.
	noSelf, err := Plan(DirSource(repo), nil)
	if err != nil {
		t.Fatal(err)
	}
	if report, _ := Status(home, noSelf); report.Drift() {
		t.Errorf("installed binary must not count as stale: %+v", report.Counts)
	}

	// Edit a deployed file, delete another: both show up as drift.
	if err := os.WriteFile(filepath.Join(home, ".gemini/config/skills/alpha/SKILL.md"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, ".gemini/config/agents/reviewer/agent.md")); err != nil {
		t.Fatal(err)
	}
	report, _ = Status(home, files)
	if report.Counts["differs"] != 1 || report.Counts["missing"] != 1 {
		t.Errorf("drift not detected: %+v", report.Counts)
	}

	// Remove a skill from the repo and reinstall: the deployed copy goes away.
	if err := os.RemoveAll(filepath.Join(repo, "skills", "beta")); err != nil {
		t.Fatal(err)
	}
	files, err = Plan(DirSource(repo), self)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Install(DirSource(repo), home, files, false, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini/config/skills/beta")); err == nil {
		t.Error("stale .gemini/config/skills/beta should have been removed")
	}
	if !strings.Contains(out.String(), "1 removed") {
		t.Errorf("resync should report removals:\n%s", out.String())
	}
	report, _ = Status(home, files)
	if report.Drift() {
		t.Errorf("after resync there should be no drift: %+v", report.Counts)
	}

	// Dry-run changes nothing.
	if err := Uninstall(home, true, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini/config/rules/AGENTS.md")); err != nil {
		t.Errorf("dry-run uninstall removed a file")
	}

	if err := Uninstall(home, false, &out); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".gemini/config/skills", ".gemini/config/rules", ".gemini/config/agents", ".local/bin/fyr", StateDir} {
		if _, err := os.Lstat(filepath.Join(home, rel)); err == nil {
			t.Errorf("%s should be gone after uninstall", rel)
		}
	}
	for _, rel := range []string{".gemini/config", ".claude/CLAUDE.md"} {
		if _, err := os.Lstat(filepath.Join(home, rel)); err != nil {
			t.Errorf("%s must survive uninstall: %v", rel, err)
		}
	}
}

func TestInstallMarksDirtyTree(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "fixture")
	short := gitIn(t, repo, "rev-parse", "--short", "HEAD")
	home := t.TempDir()
	files, err := Plan(DirSource(repo), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Install(DirSource(repo), home, files, false, &out); err != nil {
		t.Fatal(err)
	}
	st, _, err := LoadState(home)
	if err != nil {
		t.Fatal(err)
	}
	if st.Commit != short {
		t.Errorf("clean tree: commit = %q, want %q", st.Commit, short)
	}
	if err := os.WriteFile(filepath.Join(repo, "context", "AGENTS.md"), []byte("# AGENTS.md\n\nBe honest and brief.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err = Plan(DirSource(repo), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Install(DirSource(repo), home, files, false, &out); err != nil {
		t.Fatal(err)
	}
	st, _, err = LoadState(home)
	if err != nil {
		t.Fatal(err)
	}
	if st.Commit != short+"+dirty" {
		t.Errorf("dirty tree: commit = %q, want %q", st.Commit, short+"+dirty")
	}
}

// TestReinstallBuildsAndInstalls runs the real rebuild path against this
// checkout: go build into an isolated test build root, then that build installs
// into a scratch home and copies itself there, stamped with the revision.
func TestReinstallBuildsAndInstalls(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	buildRoot := t.TempDir()
	prev := reinstallBuildDirRoot
	reinstallBuildDirRoot = func(string) string { return buildRoot }
	t.Cleanup(func() { reinstallBuildDirRoot = prev })

	home := t.TempDir()
	var out bytes.Buffer
	if err := Reinstall(repo, []string{"--home", home}, &out); err != nil {
		t.Fatalf("Reinstall: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "files managed") {
		t.Errorf("child install output missing:\n%s", out.String())
	}
	bin := filepath.Join(home, BinPath)
	ver, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatalf("installed binary does not run: %v", err)
	}
	if v := strings.TrimSpace(string(ver)); strings.Contains(v, "(devel)") || strings.Contains(v, "unknown") {
		t.Errorf("installed binary is unstamped: %q", v)
	}
	assertBuildSetting(t, bin, "CGO_ENABLED", "0")
	// Reinstall uses os.MkdirTemp under .agents/scratch; an isolated repo
	// check for no leftover fyr-build-* dirs runs in TestReinstallNeverNeedsToDownloadAToolchain.
}

// TestReinstallNeverNeedsToDownloadAToolchain exercises Reinstall in the
// environment that broke it: a module whose go.mod asks for a toolchain that
// is not present, with no proxy to fetch it from. Under the default
// GOTOOLCHAIN=auto that build exits 1 with "toolchain not available"; the
// same build must succeed through Reinstall, which pins GOTOOLCHAIN=local.
// Asserted by running it, not by grepping the source (round-2 release review).
func TestReinstallNeverNeedsToDownloadAToolchain(t *testing.T) {
	for _, bin := range []string{"go", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH", bin)
		}
	}
	repo := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A toolchain that will never exist locally, so auto must try to fetch it.
	write("go.mod", "module fixture\n\ngo 1.24.4\n\ntoolchain go1.99.0\n")
	write("cmd/fyr/main.go", "package main\n\nfunc main() {}\n")
	// A real repository: IsCheckout needs .git, and `go build` stamps VCS
	// information, which fails on a .git that is not one.
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"},
		{"config", "user.email", "fixture@example.invalid"},
		{"config", "user.name", "fixture"},
		{"add", "-A"},
		{"commit", "--quiet", "-m", "fixture"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "gitconfig"), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cache := t.TempDir()
	t.Setenv("GOMODCACHE", cache)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "")

	// Must-fail: the same build under the default auto.
	t.Setenv("GOTOOLCHAIN", "auto")
	probe := exec.Command("go", "build", "-o", filepath.Join(t.TempDir(), "probe"), "./cmd/fyr")
	probe.Dir = repo
	if out, err := probe.CombinedOutput(); err == nil {
		t.Skipf("this environment resolved go1.99.0, so the failure cannot be staged: %s", out)
	}

	// Must-pass: through Reinstall, which forces the local toolchain. The
	// child install is the fixture's own no-op main, so success means the
	// BUILD succeeded, which is what this test is about.
	var out bytes.Buffer
	if err := Reinstall(repo, []string{"--home", t.TempDir()}, &out); err != nil {
		t.Fatalf("Reinstall must not need to download a toolchain: %v\n%s", err, out.String())
	}
	if left, _ := filepath.Glob(filepath.Join(repo, ".agents", "scratch", "fyr-build-*")); len(left) != 0 {
		t.Errorf("build directories left behind: %v", left)
	}
}

func assertBuildSetting(t *testing.T, bin, key, want string) {
	t.Helper()
	info, err := buildinfo.ReadFile(bin)
	if err != nil {
		t.Fatalf("buildinfo.ReadFile(%s): %v", bin, err)
	}
	for _, s := range info.Settings {
		if s.Key == key {
			if s.Value != want {
				t.Errorf("%s build setting %s = %q, want %q", bin, key, s.Value, want)
			}
			return
		}
	}
	t.Errorf("%s buildinfo missing %s setting", bin, key)
}

// TestReinstallPinsCGOEnabledZero verifies Reinstall builds with CGO_ENABLED=0
// even when the caller exports CGO_ENABLED=1.
func TestReinstallPinsCGOEnabledZero(t *testing.T) {
	for _, bin := range []string{"go", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH", bin)
		}
	}
	repo := initFixtureReinstallRepo(t, `package main

import (
	"os"
	"path/filepath"
)

func main() {
	home := ""
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] == "--home" {
			home = os.Args[i+1]
		}
	}
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(home, "built-fyr"), data, 0o755); err != nil {
		panic(err)
	}
}
`)
	t.Setenv("CGO_ENABLED", "1")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")

	// Must-fail control when a C compiler is present: ambient CGO_ENABLED=1
	// would leak into go build unless Reinstall overrides it.
	probeBin := filepath.Join(t.TempDir(), "probe")
	probe := exec.Command("go", "build", "-o", probeBin, "./cmd/fyr")
	probe.Dir = repo
	if err := probe.Run(); err == nil {
		assertBuildSetting(t, probeBin, "CGO_ENABLED", "1")
	}

	home := t.TempDir()
	var out bytes.Buffer
	if err := Reinstall(repo, []string{"--home", home}, &out); err != nil {
		t.Fatalf("Reinstall with ambient CGO_ENABLED=1: %v\n%s", err, out.String())
	}
	assertBuildSetting(t, filepath.Join(home, "built-fyr"), "CGO_ENABLED", "0")
}

func initFixtureReinstallRepo(t *testing.T, mainSrc string) string {
	t.Helper()
	repo := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module fixture\n\ngo 1.24.4\n")
	write("cmd/fyr/main.go", mainSrc)
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"},
		{"config", "user.email", "fixture@example.invalid"},
		{"config", "user.name", "fixture"},
		{"add", "-A"},
		{"commit", "--quiet", "-m", "fixture"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "gitconfig"), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return repo
}

// TestReinstallBuildDirGCAndTestOverride verifies that Reinstall honors the
// package-private reinstallBuildDirRoot test override without touching
// <repo>/.agents/scratch/, writes a 0600 .fyr-gc.json directory marker inside
// fyr-build-* matching internal/gc.DirMarker, and removes fyr-build-* on exit.
func TestReinstallBuildDirGCAndTestOverride(t *testing.T) {
	for _, bin := range []string{"go", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH", bin)
		}
	}
	repo := initFixtureReinstallRepo(t, `package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func main() {
	home := ""
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] == "--home" {
			home = os.Args[i+1]
		}
	}
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	buildDir := filepath.Dir(exe)
	markerPath := filepath.Join(buildDir, ".fyr-gc.json")
	info, lstatErr := os.Lstat(markerPath)
	raw, readErr := os.ReadFile(markerPath)
	obs := map[string]any{
		"build_dir": buildDir,
		"raw":       string(raw),
	}
	if lstatErr != nil {
		obs["err"] = lstatErr.Error()
	} else {
		obs["exists"] = true
		obs["is_regular"] = info.Mode().IsRegular()
		obs["mode"] = uint32(info.Mode().Perm())
	}
	if readErr != nil && obs["err"] == nil {
		obs["err"] = readErr.Error()
	}
	out, err := json.Marshal(obs)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(home, "observed.json"), out, 0o600); err != nil {
		panic(err)
	}
}
`)

	wantDefault := filepath.Join(repo, ".agents", "scratch")
	if got := reinstallBuildDirRoot(repo); got != wantDefault {
		t.Fatalf("default reinstallBuildDirRoot(%q) = %q, want %q", repo, got, wantDefault)
	}

	customRoot := t.TempDir()
	prev := reinstallBuildDirRoot
	reinstallBuildDirRoot = func(string) string { return customRoot }
	t.Cleanup(func() { reinstallBuildDirRoot = prev })

	home := t.TempDir()
	var out bytes.Buffer
	if err := Reinstall(repo, []string{"--home", home}, &out); err != nil {
		t.Fatalf("Reinstall with build-dir override: %v\n%s", err, out.String())
	}

	// Must not create or touch <repo>/.agents/scratch/.
	if _, err := os.Lstat(filepath.Join(repo, ".agents", "scratch")); !os.IsNotExist(err) {
		t.Fatalf("<repo>/.agents/scratch should not exist under override, lstat err=%v", err)
	}

	// Inspect the observed build directory and .fyr-gc.json captured during Reinstall.
	obsBytes, err := os.ReadFile(filepath.Join(home, "observed.json"))
	if err != nil {
		t.Fatalf("read observed.json: %v", err)
	}
	var obs struct {
		BuildDir  string `json:"build_dir"`
		Exists    bool   `json:"exists"`
		IsRegular bool   `json:"is_regular"`
		Mode      uint32 `json:"mode"`
		Raw       string `json:"raw"`
		Err       string `json:"err"`
	}
	if err := json.Unmarshal(obsBytes, &obs); err != nil {
		t.Fatalf("unmarshal observed.json: %v", err)
	}
	if filepath.Dir(obs.BuildDir) != customRoot || !strings.HasPrefix(filepath.Base(obs.BuildDir), "fyr-build-") {
		t.Errorf("build_dir = %q, want %s/fyr-build-*", obs.BuildDir, customRoot)
	}
	if !obs.Exists || obs.Err != "" {
		t.Fatalf(".fyr-gc.json missing or unreadable in %q: err=%q", obs.BuildDir, obs.Err)
	}
	if !obs.IsRegular {
		t.Errorf(".fyr-gc.json is not a regular file")
	}
	if obs.Mode != 0o600 {
		t.Errorf(".fyr-gc.json mode = %#o, want 0600", obs.Mode)
	}
	var marker struct {
		Version   int    `json:"version"`
		Mode      string `json:"mode"`
		Producer  string `json:"producer"`
		CreatedAt string `json:"created_at"`
		TTL       string `json:"ttl"`
		OwnerPID  int    `json:"owner_pid"`
	}
	if err := json.Unmarshal([]byte(obs.Raw), &marker); err != nil {
		t.Fatalf("unmarshal .fyr-gc.json %q: %v", obs.Raw, err)
	}
	if marker.Version != 1 || marker.Mode != "dir" || marker.Producer != "reinstall" || marker.TTL != "24h" || marker.OwnerPID != os.Getpid() {
		t.Errorf("unexpected .fyr-gc.json fields: %+v (want pid=%d)", marker, os.Getpid())
	}
	if _, err := time.Parse(time.RFC3339, marker.CreatedAt); err != nil {
		t.Errorf(".fyr-gc.json created_at %q is not RFC3339: %v", marker.CreatedAt, err)
	}

	// Build directory must be removed after Reinstall completes.
	if left, _ := filepath.Glob(filepath.Join(customRoot, "fyr-build-*")); len(left) != 0 {
		t.Errorf("build directories left behind in override root: %v", left)
	}
}
