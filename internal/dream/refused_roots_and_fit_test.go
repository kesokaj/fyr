package dream

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
)

func TestV910Ephemeral(t *testing.T) {
	t.Parallel()
	fakeHome := filepath.Join(t.TempDir(), "user-home")
	o := Options{hooks: &dreamHooks{RealHome: fakeHome}}

	blocked := []string{
		"/",
		"/tmp",
		fakeHome,
		fakeHome + "/",
		"/home/u/.config/fyr/auto/wt-1",
		"/home/u/.config/fyr/eval/r1",
		"/home/u/.config/fyr/sandbox/s1",
		"/home/u/.config/fyr/dev",
		"/home/u/.config/fyr/dev/fyr-eval",
		"/home/u/.config/fyr/dream-agy-home-1234",
		"/tmp/real-home-smoke",
		"/tmp/real-home-smoke-20261122",
		"/home/u/.gemini/antigravity-cli/brain/conv-1/scratch",
		"/home/u/.gemini/antigravity-cli/brain/conv-1/scratch/file",
	}
	for _, p := range blocked {
		if !o.isEphemeralPath(p) {
			t.Errorf("isEphemeralPath(%q) = false, want true", p)
		}
		if !o.isRefusedWorkspace(p, fakeHome) {
			t.Errorf("isRefusedWorkspace(%q, %q) = false, want true", p, fakeHome)
		}
	}

	allowed := []string{
		"",
		".",
		search.GlobalWorkspace,
		filepath.Join(fakeHome, "workspace", "fyr"),
		"/tmp/TestDreamFixture123/repo",
	}
	for _, p := range allowed {
		if o.isEphemeralPath(p) {
			t.Errorf("isEphemeralPath(%q) = true, want false", p)
		}
		if o.isRefusedWorkspace(p, fakeHome) {
			t.Errorf("isRefusedWorkspace(%q, %q) = true, want false", p, fakeHome)
		}
	}
}

func TestDefaultProjectsFiltersRefusedRoots(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	realRepo := t.TempDir()
	sumDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(sumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(sumDir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL)")
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	badRoots := []string{
		"/",
		"/tmp",
		home,
		filepath.Join(home, harness.StateDir, "dev", "fyr-eval"),
		filepath.Join(home, harness.StateDir, "dream-agy-home-999"),
		filepath.Join(home, harness.StateDir, "auto", "wt-1"),
		"/tmp/real-home-smoke-20261122",
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", "abc", "scratch"),
	}
	for i, root := range append(badRoots, realRepo) {
		_, err = db.Exec(`INSERT INTO conversation_summaries VALUES (?, '2026-11-22 10:00:00+00:00', ?)`,
			"c"+string(rune('0'+i)), `["file://`+root+`"]`)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	db.Close()

	got, err := defaultProjects(home)
	if err != nil {
		t.Fatalf("defaultProjects: %v", err)
	}
	if len(got) != 1 || got[0].Root != realRepo {
		t.Fatalf("defaultProjects = %+v, want only %q", got, realRepo)
	}
}

func TestV910DreamFit328KBWithSIM(t *testing.T) {
	t.Parallel()

	// 328 KB transcript + 6 KB kindSIM + memory + skill + metrics under 256 KB maxPrompt.
	huge := "HEAD_USER_GOAL: verify 328KB transcript chunking with kindSIM\n" +
		strings.Repeat("intermediate step log payload 0123456789abcdef\n", 3700) +
		"DECISION_MARKER: keep tail and session ratings intact\n" +
		strings.Repeat("trailing tool output payload abcdef0123456789\n", 3700) +
		"TAIL_OUTCOME_MARKER: session_ratings preserved cleanly"
	if len(huge) < 328*1024 {
		t.Fatalf("fixture transcript size = %d, want >= 328 KiB", len(huge))
	}
	simBlock := "SIM_HEADER: prior attempts\n" + strings.Repeat("SIM-P001 attempt summary line\n", 200)
	ts := day(2)
	c := Collected{Name: "fyr", Inputs: []Input{
		{Kind: kindMemory, Label: "memory/a.md", Text: strings.Repeat("m", 4096)},
		{Kind: kindSkill, Label: "skill fyr-feature", Text: strings.Repeat("s", 2048)},
		{Kind: kindSIM, Label: "optimizer-memory", Text: simBlock},
		{Kind: kindMetrics, Label: "metrics", Text: strings.Repeat("9", 1024)},
		{Kind: kindTranscript, Label: "antigravity conv-328k", Text: huge, Time: ts},
	}}
	if err := c.fit(maxPrompt); err != nil {
		t.Fatalf("fit(maxPrompt): %v", err)
	}
	if rendered := prompt(c); len(rendered) > maxPrompt {
		t.Fatalf("rendered prompt %d > maxPrompt %d", len(rendered), maxPrompt)
	}
	var gotTranscript *Input
	for i := range c.Inputs {
		if c.Inputs[i].Kind == kindTranscript {
			gotTranscript = &c.Inputs[i]
			break
		}
	}
	if gotTranscript == nil {
		t.Fatalf("328 KB transcript was dropped instead of chunked; Dropped=%v", c.Dropped)
	}
	for _, marker := range []string{"HEAD_USER_GOAL", "DECISION_MARKER", "TAIL_OUTCOME_MARKER"} {
		if !strings.Contains(gotTranscript.Text, marker) {
			t.Errorf("chunked transcript missing %q", marker)
		}
	}

	// Tight room with oversized kindSIM triggers bounded trimSIMBlock fallback so transcript still chunks cleanly.
	cTight := Collected{Name: "fyr", Inputs: []Input{
		{Kind: kindMemory, Label: "memory/a.md", Text: "mem"},
		{Kind: kindSIM, Label: "optimizer-memory", Text: simBlock},
		{Kind: kindTranscript, Label: "antigravity conv-tight", Text: huge, Time: ts},
	}}
	tightLimit := len(head(cTight)) + len(block(cTight.Inputs[0])) + len(block(cTight.Inputs[1])) + 200
	if err := cTight.fit(tightLimit); err != nil {
		t.Fatalf("fit(tightLimit): %v", err)
	}
	if rendered := prompt(cTight); len(rendered) > tightLimit {
		t.Fatalf("tight rendered prompt %d > tightLimit %d", len(rendered), tightLimit)
	}
	hasTranscript := false
	for _, in := range cTight.Inputs {
		if in.Kind == kindTranscript && strings.Contains(in.Text, "TAIL_OUTCOME_MARKER") {
			hasTranscript = true
		}
	}
	if !hasTranscript {
		t.Fatalf("trimSIMBlock fallback failed to preserve chunked transcript tail; inputs=%s dropped=%v", labels(cTight), cTight.Dropped)
	}
}

func TestV910DreamAgyRemoteControlServe(t *testing.T) {
	t.Parallel()
	const me = 1000
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"remote-control serve", []string{"/home/u/.local/bin/agy", "remote-control", "serve"}, true},
		{"remote-control serve with flags", []string{"agy", "remote-control", "serve", "--host", "127.0.0.1"}, true},
		{"remote-control start", []string{"agy", "remote-control", "start"}, false},
		{"remote-control bare", []string{"agy", "remote-control"}, false},
		{"remote-control serve headless -p", []string{"agy", "remote-control", "serve", "-p", "hi"}, false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run("linux/"+tc.name, func(t *testing.T) {
			t.Parallel()
			o := Options{hooks: &dreamHooks{ProcRoot: makeFakeProcDir(t, proc{uid: me, args: tc.args})}}
			got, err := o.agySession("linux", me)
			if err != nil || got != tc.want {
				t.Errorf("agySession(linux, %v) = %v, %v; want %v", tc.args, got, err, tc.want)
			}
		})
	}
	macOpts := Options{hooks: &dreamHooks{PsArgs: func(int) ([]byte, error) {
		return []byte("/Users/u/.local/bin/agy remote-control serve --port 8080\n"), nil
	}}}
	if got, err := macOpts.agySession("darwin", 501); err != nil || !got {
		t.Errorf("agySession(darwin, remote-control serve) = %v, %v; want true", got, err)
	}
}

func TestV910ResolveBinaryLocalBin(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	envHome := t.TempDir()
	siblingDir := t.TempDir()
	o := Options{hooks: &dreamHooks{
		RealHome:        envHome,
		LookPath:        func(string) (string, error) { return "", exec.ErrNotFound },
		DreamExecutable: func() (string, error) { return filepath.Join(siblingDir, "fyr"), nil },
	}}

	// Nothing installed yet: must return false (never leaks real operator $HOME).
	if p, ok := o.resolveBinary("agy", home); ok {
		t.Fatalf("ResolveBinary with bare PATH/HOME leaked %q", p)
	}
	// Non-executable file in home/.local/bin must be ignored.
	homeBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(homeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	nonExec := filepath.Join(homeBin, "agy")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, ok := o.resolveBinary("agy", home); ok {
		t.Fatalf("ResolveBinary accepted non-executable %q", p)
	}
	// Executable in $HOME/.local/bin resolves when home/.local/bin is not executable.
	envBin := filepath.Join(envHome, ".local", "bin")
	if err := os.MkdirAll(envBin, 0o755); err != nil {
		t.Fatal(err)
	}
	envAgy := filepath.Join(envBin, "agy")
	if err := os.WriteFile(envAgy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p, ok := o.resolveBinary("agy", home); !ok || p != envAgy {
		t.Fatalf("ResolveBinary($HOME/.local/bin) = (%q, %v), want (%q, true)", p, ok, envAgy)
	}
	// Executable in home/.local/bin takes precedence over $HOME/.local/bin.
	if err := os.Chmod(nonExec, 0o755); err != nil {
		t.Fatal(err)
	}
	if p, ok := o.resolveBinary("agy", home); !ok || p != nonExec {
		t.Fatalf("ResolveBinary(home/.local/bin) = (%q, %v), want (%q, true)", p, ok, nonExec)
	}
	// Executable sibling dir takes precedence over home/.local/bin.
	sibAgy := filepath.Join(siblingDir, "agy")
	if err := os.WriteFile(sibAgy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p, ok := o.resolveBinary("agy", home); !ok || p != sibAgy {
		t.Fatalf("ResolveBinary(sibling) = (%q, %v), want (%q, true)", p, ok, sibAgy)
	}
	// Bare-PATH dream --dry-run locates home/.local/bin/agy cleanly.
	f := newFixture(t)
	fBin := filepath.Join(f.home, ".local", "bin")
	if err := os.MkdirAll(fBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fBin, "agy"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	dryOpts := Options{
		Home: f.home, All: true, DryRun: true, Out: &out, Now: func() time.Time { return now }, Active: idle, Scopes: noScopes,
		Projects: func(string) ([]search.Project, error) { return []search.Project{project(f)}, nil },
		hooks: &dreamHooks{
			RealHome:        t.TempDir(),
			LookPath:        func(string) (string, error) { return "", exec.ErrNotFound },
			DreamExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "fyr"), nil },
		},
	}
	if err := Run(dryOpts); err != nil {
		t.Fatalf("bare-PATH dry-run with home/.local/bin/agy: %v\n%s", err, out.String())
	}
}

func TestIsRefusedWorkspaceDesktopDownloadsAndGeminiBrain(t *testing.T) {
	t.Parallel()
	envHome := filepath.Join(t.TempDir(), "env-home")
	explicitHome := filepath.Join(t.TempDir(), "explicit-home")
	o := Options{hooks: &dreamHooks{RealHome: envHome}}

	userHome, _ := os.UserHomeDir()

	refused := []string{
		// Desktop & Downloads under explicit home.
		filepath.Join(explicitHome, "Desktop"),
		filepath.Join(explicitHome, "Desktop") + "/",
		filepath.Join(explicitHome, "Desktop", "notes"),
		filepath.Join(explicitHome, "Desktop", "nested", "proj"),
		filepath.Join(explicitHome, "Downloads"),
		filepath.Join(explicitHome, "Downloads") + "/",
		filepath.Join(explicitHome, "Downloads", "archive", "repo"),
		// Desktop & Downloads under $HOME.
		filepath.Join(envHome, "Desktop"),
		filepath.Join(envHome, "Desktop", "scratch-proj"),
		filepath.Join(envHome, "Downloads"),
		filepath.Join(envHome, "Downloads", "zip-dir"),
		// Literal tilde Desktop & Downloads.
		"~/Desktop",
		"~/Desktop/foo",
		"~/Downloads",
		"~/Downloads/bar/baz",
		// .gemini/<any>/brain/<uuid> with AND without /scratch.
		filepath.Join(envHome, ".gemini", "antigravity-cli", "brain", "c56db315-bbeb-4a64-afee-7a370ab7c303"),
		filepath.Join(envHome, ".gemini", "antigravity-cli", "brain", "c56db315-bbeb-4a64-afee-7a370ab7c303", "artifacts"),
		filepath.Join(envHome, ".gemini", "antigravity-cli", "brain", "c56db315-bbeb-4a64-afee-7a370ab7c303", "scratch"),
		"/home/u/.gemini/antigravity/brain/conv-uuid-1234",
		"/home/u/.gemini/other-client/brain/session-42/notes",
		"~/.gemini/antigravity-cli/brain/11111111-2222-3333-4444-555555555555",
	}
	for _, p := range refused {
		if !o.isRefusedWorkspace(p, explicitHome) {
			t.Errorf("isRefusedWorkspace(%q, %q) = false, want true", p, explicitHome)
		}
	}
	if userHome != "" {
		for _, p := range []string{
			filepath.Join(userHome, "Desktop"),
			filepath.Join(userHome, "Desktop", "sub"),
			filepath.Join(userHome, "Downloads"),
			filepath.Join(userHome, "Downloads", "sub"),
		} {
			if !IsRefusedWorkspace(p, explicitHome) {
				t.Errorf("IsRefusedWorkspace(%q, %q) = false, want true", p, explicitHome)
			}
		}
	}

	// Must-allow: real git repos and lookalike names that are NOT ~/Desktop, ~/Downloads, or .gemini/*/brain/<id>.
	allowed := []string{
		filepath.Join(explicitHome, "workspace", "fyr"),
		filepath.Join(explicitHome, "workspace", "Desktop"),
		filepath.Join(explicitHome, "workspace", "Downloads"),
		filepath.Join(explicitHome, "Desktop-app"),
		filepath.Join(explicitHome, "Downloads-sync"),
		filepath.Join(envHome, "src", "my-repo"),
		filepath.Join(envHome, ".gemini", "config", "rules"),
		filepath.Join(envHome, "brain", "project-1"),
		search.GlobalWorkspace,
		"",
	}
	for _, p := range allowed {
		if o.isRefusedWorkspace(p, explicitHome) {
			t.Errorf("isRefusedWorkspace(%q, %q) = true, want false", p, explicitHome)
		}
	}
}

func TestRefusedAndGhostTargetsSkippedCleanly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	// Real git repo MUST survive --all discovery unaffected.
	realRepo := filepath.Join(home, "workspace", "real-repo")
	if err := os.MkdirAll(realRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, realRepo, "git", "init", "-q")

	// Refused workspaces that actually exist on disk MUST be skipped cleanly (not in out, not in skips).
	desktopDir := filepath.Join(home, "Desktop", "some-folder")
	downloadsDir := filepath.Join(home, "Downloads", "unpacked")
	brainDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c56db315-bbeb-4a64-afee-7a370ab7c303")
	for _, d := range []string{desktopDir, downloadsDir, brainDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Symlink pointing to a refused workspace MUST also be skipped cleanly.
	symlinkToDesktop := filepath.Join(home, "workspace", "desk-link")
	if err := os.Symlink(desktopDir, symlinkToDesktop); err != nil {
		t.Fatal(err)
	}

	// Non-existent refused ghost paths MUST be dropped cleanly (not cluttering skips).
	ghostDesktop := filepath.Join(home, "Desktop", "deleted-proj")
	ghostBrain := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "dead-uuid")

	// Non-existent regular ghost path MUST be excluded from out and reported in skips as "gone".
	regularGhost := filepath.Join(home, "workspace", "deleted-repo")

	listed := []search.Project{
		{Root: realRepo, Name: "real-repo"},
		{Root: desktopDir},
		{Root: downloadsDir},
		{Root: brainDir},
		{Root: symlinkToDesktop},
		{Root: ghostDesktop},
		{Root: ghostBrain},
		{Root: "   "},
		{Root: regularGhost},
	}
	o := Options{
		Home:     home,
		All:      true,
		Projects: func(string) ([]search.Project, error) { return listed, nil },
		Scopes:   func(string) ([]string, error) { return []string{desktopDir, brainDir, regularGhost + "/"}, nil },
	}
	got, skips, err := o.targets()
	if err != nil {
		t.Fatalf("targets(): %v", err)
	}
	if len(got) != 1 || !sameDir(got[0].Root, realRepo) {
		t.Fatalf("targets() out = %+v, want only [%s]", got, realRepo)
	}
	wantSkips := []skipped{{root: regularGhost, why: "gone"}}
	if len(skips) != 1 || skips[0] != wantSkips[0] {
		t.Fatalf("targets() skips = %+v, want %+v", skips, wantSkips)
	}
}

func TestIsRefusedWorkspaceSymlinkedHomeAndCaseVariants(t *testing.T) {
	t.Parallel()
	physBase := t.TempDir()
	physHome := filepath.Join(physBase, "real-home")
	linkHome := filepath.Join(physBase, "link-home")
	physDesktop := filepath.Join(physHome, "Desktop", "proj")
	physAltDownloads := filepath.Join(physBase, "ext-vol", "downloads-target")
	if err := os.MkdirAll(physDesktop, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(physAltDownloads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(physAltDownloads, filepath.Join(physHome, "Downloads")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(physHome, linkHome); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"literal_tilde", "~", true},
		{"tilde_lowercase_desktop", "~/desktop/sub", true},
		{"tilde_lowercase_downloads", "~/downloads/file", true},
		{"physical_home_via_symlinked_home", physHome, true},
		{"physical_desktop_via_symlinked_home", physDesktop, true},
		{"case_variant_desktop_under_home", filepath.Join(linkHome, "desktop", "proj"), true},
		{"case_variant_downloads_under_home", filepath.Join(linkHome, "DOWNLOADS", "pkg"), true},
		{"symlinked_downloads_physical_target", filepath.Join(physAltDownloads, "sub"), true},
		{"sibling_workspace_allowed", filepath.Join(physHome, "workspace", "app"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsRefusedWorkspace(tc.raw, linkHome); got != tc.want {
				t.Errorf("IsRefusedWorkspace(%q, %q) = %v, want %v", tc.raw, linkHome, got, tc.want)
			}
		})
	}
}
