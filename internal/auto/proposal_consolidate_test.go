package auto

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/search"
)

func makeConsolidateHarnessDir(t *testing.T, dir string) {
	t.Helper()
	for _, sub := range []string{"context", "skills"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "context", "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMissingSkillProposalRejectsGlobalSymlink(t *testing.T) {
	home := t.TempDir()
	tmp := t.TempDir()
	t.Chdir(tmp)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	absLink := filepath.Join(tmp, "abs-repo-link")
	for _, ln := range [][2]string{
		{repoDir, filepath.Join(tmp, search.GlobalWorkspace)},
		{repoDir, filepath.Join(tmp, "rel-repo")},
		{repoDir, absLink},
	} {
		if err := os.Symlink(ln[0], ln[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(search.GlobalWorkspace); err != nil {
		t.Fatalf("decoy %s symlink missing from CWD: %v", search.GlobalWorkspace, err)
	}

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
	if _, err := brain.Add(g, brain.AddInput{
		Kind:    "proposal",
		Status:  "queued",
		Title:   "Auto, project — missing skill for global",
		Body:    strings.NewReader("missing-skill: global-skill\n"),
		Project: search.GlobalWorkspace,
	}); err != nil {
		t.Fatalf("brain.Add(global): %v", err)
	}

	r := &run{o: Options{Home: home, Now: func() time.Time { return now }}}
	if id, n := r.missingSkillProposal(repoDir); id != "" || n != 0 {
		t.Fatalf("missingSkillProposal(real DB with __global__ symlink) = (%q, %d), want (\"\", 0)", id, n)
	}

	// Verify cached raw records covering empty, padded __global__, and relative symlinks are rejected.
	r.sweepCache = &projectPassCache{
		propsLoaded: true,
		props: []brain.Record{
			{ID: "PROPOSAL-empty", Project: "", Title: "missing skill", Body: "missing-skill: a"},
			{ID: "PROPOSAL-global", Project: search.GlobalWorkspace, Title: "missing skill", Body: "missing-skill: b"},
			{ID: "PROPOSAL-global-pad", Project: "  " + search.GlobalWorkspace + "  ", Title: "missing skill", Body: "missing-skill: c"},
			{ID: "PROPOSAL-rel", Project: "rel-repo", Title: "missing skill", Body: "missing-skill: d"},
			{ID: "PROPOSAL-dotrel", Project: "./rel-repo", Title: "missing skill", Body: "missing-skill: e"},
			{ID: "PROPOSAL-root", Project: "/", Title: "missing skill", Body: "missing-skill: root"},
			{ID: "PROPOSAL-multi-root", Project: "///", Title: "missing skill", Body: "missing-skill: multi-root"},
		},
	}
	if id, n := r.missingSkillProposal(repoDir); id != "" || n != 0 {
		t.Fatalf("missingSkillProposal(poisoned cache) = (%q, %d), want (\"\", 0)", id, n)
	}

	// Must-pass: valid absolute path (and absolute symlink) to repoDir still matches.
	r.sweepCache.props = append(r.sweepCache.props,
		brain.Record{ID: "PROPOSAL-abs", Project: absLink, Title: "missing skill", Body: "missing-skill: ok"},
	)
	if id, n := r.missingSkillProposal(repoDir); id != "PROPOSAL-abs" || n != 1 {
		t.Fatalf("missingSkillProposal(abs symlink) = (%q, %d), want (%q, 1)", id, n, "PROPOSAL-abs")
	}

	// Poisoned caller roots (including degenerate "/") are also rejected.
	for _, badRoot := range []string{"", search.GlobalWorkspace, "rel-repo", "./rel-repo", "/", "///"} {
		if id, n := r.missingSkillProposal(badRoot); id != "" || n != 0 {
			t.Errorf("missingSkillProposal(badRoot=%q) = (%q, %d), want (\"\", 0)", badRoot, id, n)
		}
	}
}

func TestResolveConsolidateHarnessRootGuards(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	fakeHome := filepath.Join(tmp, "home-dir")
	realHarness := filepath.Join(tmp, "real-harness")
	makeConsolidateHarnessDir(t, fakeHome)
	makeConsolidateHarnessDir(t, realHarness)

	homeLink := filepath.Join(tmp, "home-link")
	absHarnessLink := filepath.Join(tmp, "abs-harness-link")
	for _, ln := range [][2]string{
		{fakeHome, homeLink},
		{realHarness, absHarnessLink},
		{realHarness, filepath.Join(tmp, search.GlobalWorkspace)},
		{realHarness, filepath.Join(tmp, "rel-harness")},
	} {
		if err := os.Symlink(ln[0], ln[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(search.GlobalWorkspace); err != nil {
		t.Fatalf("decoy %s symlink missing from CWD: %v", search.GlobalWorkspace, err)
	}

	cases := []struct {
		name    string
		repo    string
		targets []dream.Target
		want    string
	}{
		{name: "empty", repo: "", want: ""},
		{name: "global-symlink-repo", repo: search.GlobalWorkspace, want: ""},
		{name: "padded-global-repo", repo: "  " + search.GlobalWorkspace + "  ", want: ""},
		{name: "relative-symlink-repo", repo: "rel-harness", want: ""},
		{name: "dot-relative-symlink-repo", repo: "./rel-harness", want: ""},
		{name: "home-as-repo", repo: fakeHome, want: ""},
		{name: "home-symlink-as-repo", repo: homeLink, want: ""},
		{name: "root-slash-repo", repo: "/", want: ""},
		{name: "multi-root-slash-repo", repo: "///", want: ""},
		{
			name: "all-poisoned-targets-rejected",
			targets: []dream.Target{
				{Root: ""},
				{Root: search.GlobalWorkspace},
				{Root: "rel-harness"},
				{Root: "./rel-harness"},
				{Root: fakeHome},
				{Root: homeLink},
				{Root: "/"},
				{Root: "///"},
			},
			want: "",
		},
		{
			name: "skips-poisoned-repo-and-home-picks-real-target",
			repo: search.GlobalWorkspace,
			targets: []dream.Target{
				{Root: fakeHome},
				{Root: "rel-harness"},
				{Root: realHarness},
			},
			want: realHarness,
		},
		{name: "valid-abs-repo", repo: realHarness, want: realHarness},
		{name: "valid-abs-symlink-repo", repo: absHarnessLink, want: absHarnessLink},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveConsolidateHarnessRoot(tc.repo, fakeHome, tc.targets); got != tc.want {
				t.Errorf("resolveConsolidateHarnessRoot(%q, %q, targets) = %q, want %q", tc.repo, fakeHome, got, tc.want)
			}
		})
	}
}

func TestAutoSyncProposalRootGuards(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	realHarness := filepath.Join(tmp, "real-harness")
	writeTree(t, realHarness, "context/AGENTS.md", "# ctx\n")
	writeTree(t, realHarness, "skills/golang/SKILL.md", "---\nname: golang\ndescription: go\n---\n")

	realProject := filepath.Join(tmp, "real-project")
	if err := os.MkdirAll(realProject, 0o755); err != nil {
		t.Fatal(err)
	}

	fakeHome := filepath.Join(tmp, "home")
	writeTree(t, fakeHome, "context/AGENTS.md", "# decoy\n")
	writeTree(t, fakeHome, "skills/decoy/SKILL.md", "---\nname: decoy\ndescription: decoy\n---\n")

	if err := os.Symlink(realHarness, filepath.Join(tmp, search.GlobalWorkspace)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHarness, filepath.Join(tmp, "rel-harness")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(search.GlobalWorkspace); err != nil {
		t.Fatalf("decoy %s symlink missing from CWD: %v", search.GlobalWorkspace, err)
	}

	harnessSpec := func(proj string) proposalSpec {
		return proposalSpec{Title: "Auto, harness — Fix skill", Body: "Target: harness\n\nBody.\n", Project: proj}
	}
	projectSpec := func(proj string) proposalSpec {
		return proposalSpec{Title: "Auto, project — Fix app", Body: "Target: project\n\nBody.\n", Project: proj}
	}

	cases := []struct {
		name string
		repo string
		spec proposalSpec
		want string
	}{
		{name: "harness-global-symlink-project", spec: harnessSpec(search.GlobalWorkspace), want: ""},
		{name: "harness-padded-global-project", spec: harnessSpec("  " + search.GlobalWorkspace + "  "), want: ""},
		{name: "harness-relative-symlink-project", spec: harnessSpec("rel-harness"), want: ""},
		{name: "harness-dot-relative-project", spec: harnessSpec("./rel-harness"), want: ""},
		{name: "harness-home-project", spec: harnessSpec(fakeHome), want: ""},
		{name: "harness-root-slash-project", spec: harnessSpec("/"), want: ""},
		{name: "harness-poisoned-repo-global", repo: search.GlobalWorkspace, spec: harnessSpec(""), want: ""},
		{name: "harness-poisoned-repo-relative", repo: "rel-harness", spec: harnessSpec(""), want: ""},
		{name: "harness-poisoned-repo-home", repo: fakeHome, spec: harnessSpec(""), want: ""},
		{name: "harness-poisoned-repo-slash", repo: "/", spec: harnessSpec(""), want: ""},
		{name: "harness-valid-repo-override", repo: realProject, spec: harnessSpec(search.GlobalWorkspace), want: realProject},
		{name: "harness-valid-abs-project", spec: harnessSpec(realHarness), want: realHarness},
		{name: "project-global-symlink", spec: projectSpec(search.GlobalWorkspace), want: ""},
		{name: "project-padded-global", spec: projectSpec("  " + search.GlobalWorkspace + "  "), want: ""},
		{name: "project-relative-symlink", spec: projectSpec("rel-harness"), want: ""},
		{name: "project-dot-relative", spec: projectSpec("./rel-harness"), want: ""},
		{name: "project-home", spec: projectSpec(fakeHome), want: ""},
		{name: "project-root-slash", spec: projectSpec("/"), want: ""},
		{name: "project-valid-abs", spec: projectSpec(realProject), want: realProject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &run{o: Options{Home: fakeHome, Repo: tc.repo}}
			if got := r.autoSyncProposalRoot(tc.spec); got != tc.want {
				t.Errorf("autoSyncProposalRoot(repo=%q, proj=%q) = %q, want %q", tc.repo, tc.spec.Project, got, tc.want)
			}
		})
	}
}
