package brain

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/search"
)

func TestCanonicalProjectPreservesGlobalWorkspace(t *testing.T) {
	t.Parallel()

	if got := canonicalProject(search.GlobalWorkspace); got != search.GlobalWorkspace {
		t.Fatalf("canonicalProject(%q) = %q, want %q", search.GlobalWorkspace, got, search.GlobalWorkspace)
	}
	if got := canonicalProject("  " + search.GlobalWorkspace + "  "); got != search.GlobalWorkspace {
		t.Fatalf("canonicalProject(padded GlobalWorkspace) = %q, want %q", got, search.GlobalWorkspace)
	}

	home := t.TempDir()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ids, err := ProposeAll(home, search.GlobalWorkspace, []Proposal{{
		Title: "Dream, project — Global workstation note",
		Body:  "Target: project   Kind: rule\n\n    Note.\n",
	}}, now)
	if err != nil || len(ids) != 1 {
		t.Fatalf("ProposeAll(GlobalWorkspace): ids=%v err=%v", ids, err)
	}

	recs, err := List(Options{Home: home, Global: true}, ListFilter{Kind: "proposal", Project: search.GlobalWorkspace})
	if err != nil {
		t.Fatalf("List(Project: GlobalWorkspace): %v", err)
	}
	if len(recs) != 1 || recs[0].Project != search.GlobalWorkspace {
		t.Fatalf("List(GlobalWorkspace) = %+v, want 1 record with Project=%q", recs, search.GlobalWorkspace)
	}
}

func TestSyncRepoTodoAndLogAnonymizesExternalRepoNames(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	baseTmp := t.TempDir()
	harnessDir := filepath.Join(baseTmp, "fyr-harness")
	if err := os.MkdirAll(filepath.Join(harnessDir, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(harnessDir, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, harnessDir, "init", "-q")
	if err := os.WriteFile(filepath.Join(harnessDir, "context", "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harnessDir, "TODO.md"), []byte("# TODO\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	homeAutoDir := filepath.Join(baseTmp, "home-automation")
	bobDaveDir := filepath.Join(baseTmp, "bob-dave-bootstrap")
	shortDir := filepath.Join(baseTmp, "ab")
	for _, d := range []string{homeAutoDir, bobDaveDir, shortDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	g := Options{Home: home, Global: true, Now: func() time.Time { return fixed }}
	extHomeTitle := "Dream, harness — Harden Home-Automation and home-automation/deploy plus (home-automation) without home-automation2 or prehome-automation"
	extHomeID := add(t, g, "proposal", extHomeTitle, "Target: harness   Kind: skill\n\n    Body.\n", "status", "queued", "project", homeAutoDir)
	add(t, g, "proposal", "Dream, harness — Reuse bob-dave-bootstrap/bob-dave-bootstrap setup", "Target: harness   Kind: rule\n\n    Body.\n", "status", "queued", "project", bobDaveDir)
	add(t, g, "proposal", "Dream, harness — Keep fyr-harness title intact", "Target: harness   Kind: rule\n\n    Body.\n", "status", "queued", "project", harnessDir)
	add(t, g, "proposal", "Dream, harness — Keep __global__ harness guidance intact", "Target: harness   Kind: rule\n\n    Body.\n", "status", "queued", "project", search.GlobalWorkspace)
	add(t, g, "proposal", "Dream, project — Global workstation note stays out of DREAM", "Target: project   Kind: rule\n\n    Body.\n", "status", "queued", "project", search.GlobalWorkspace)
	add(t, g, "proposal", "Dream, harness — Keep ab short token intact", "Target: harness   Kind: rule\n\n    Body.\n", "status", "queued", "project", shortDir)

	res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: harnessDir, Now: func() time.Time { return fixed }}, nil)
	if err != nil {
		t.Fatalf("SyncRepoTodoAndLog: %v", err)
	}
	if res.ProposalCount != 5 {
		t.Fatalf("ProposalCount = %d, want 5 (4 external/current/global harness + 1 short harness; excluding global project)", res.ProposalCount)
	}

	rawDream, err := os.ReadFile(filepath.Join(harnessDir, "DREAM.md"))
	if err != nil {
		t.Fatalf("read DREAM.md: %v", err)
	}
	dream := string(rawDream)

	var summaryLines []string
	for _, ln := range strings.Split(dream, "\n") {
		if strings.HasPrefix(ln, "- ") {
			if idx := strings.LastIndex(ln, " (`PROPOSAL-"); idx >= 0 {
				ln = ln[:idx]
			}
			summaryLines = append(summaryLines, ln)
		}
	}
	summaries := strings.Join(summaryLines, "\n")

	wantSubstrings := []string{
		"Harden <external-repo> and <external-repo>/deploy plus (<external-repo>)…",
		"Reuse <external-repo>/<external-repo> setup",
		"Keep fyr-harness title intact",
		"Keep __global__ harness guidance intact",
		"Keep ab short token intact",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(summaries, want) {
			t.Errorf("DREAM.md summaries missing expected substring %q:\n%s", want, summaries)
		}
	}
	for _, forbidden := range []string{"Home-Automation", "home-automation/deploy", "(home-automation)", "bob-dave-bootstrap", "Global workstation note stays out of DREAM"} {
		if strings.Contains(summaries, forbidden) {
			t.Errorf("DREAM.md summaries leaked %q:\n%s", forbidden, summaries)
		}
	}

	if strings.Contains(strings.ToLower(extHomeID), "home-automation") {
		t.Errorf("external harness proposal ID leaked repo basename: %s", extHomeID)
	}
	if strings.Contains(strings.ToLower(dream), "bob-dave-bootstrap") {
		t.Errorf("DREAM.md (including PROPOSAL IDs) leaked bob-dave-bootstrap:\n%s", dream)
	}
	for _, ln := range strings.Split(dream, "\n") {
		if strings.HasPrefix(ln, "- ") {
			idx := strings.LastIndex(ln, " (`PROPOSAL-")
			if idx < 0 {
				t.Errorf("DREAM.md proposal row missing backticked PROPOSAL ID: %s", ln)
				continue
			}
			if strings.Contains(strings.ToLower(ln[idx:]), "home-automation") {
				t.Errorf("DREAM.md proposal ID leaked home-automation: %s", ln)
			}
		}
	}

	// brain.db must never be mutated by DREAM.md projection.
	gotRecs, missing, err := Get(g, []string{extHomeID})
	if err != nil || len(missing) != 0 || len(gotRecs) != 1 {
		t.Fatalf("Get(%s): recs=%v missing=%v err=%v", extHomeID, gotRecs, missing, err)
	}
	if gotRecs[0].Title != extHomeTitle {
		t.Errorf("brain.db Title mutated = %q, want %q", gotRecs[0].Title, extHomeTitle)
	}

	// DisplayedRepoProposals matches the projected count and leaves Record.Title unmutated.
	displayed, err := DisplayedRepoProposals(home, harnessDir)
	if err != nil {
		t.Fatalf("DisplayedRepoProposals: %v", err)
	}
	if len(displayed) != 5 {
		t.Fatalf("DisplayedRepoProposals len = %d, want 5", len(displayed))
	}
	foundExtHome := false
	scope := syncTodoCleanAbs(harnessDir)
	repoID := ResolveRepoID(scope)
	for _, r := range displayed {
		if r.ID == extHomeID {
			foundExtHome = true
			if r.Title != extHomeTitle {
				t.Errorf("DisplayedRepoProposals mutated Title = %q, want %q", r.Title, extHomeTitle)
			}
			gotFull := syncTodoAnonymizeExternalSummary(syncTodoStripPrefix(r.Title), r, scope, repoID, home)
			wantFull := "Harden <external-repo> and <external-repo>/deploy plus (<external-repo>) without home-automation2 or prehome-automation"
			if gotFull != wantFull {
				t.Errorf("unclamped anonymized summary = %q, want %q", gotFull, wantFull)
			}
		}
	}
	if !foundExtHome {
		t.Errorf("DisplayedRepoProposals missing %s", extHomeID)
	}

	// ProposeAll also scrubs external repo basenames and full paths from harness proposal IDs.
	propIDs, err := ProposeAll(home, homeAutoDir, []Proposal{{
		Title: "Dream, harness — draft skills for home-automation",
		Body:  "Target: harness   Kind: skill\n\n    Draft.\n",
	}}, fixed.Add(time.Minute))
	if err != nil || len(propIDs) != 1 {
		t.Fatalf("ProposeAll(external harness): ids=%v err=%v", propIDs, err)
	}
	if strings.Contains(strings.ToLower(propIDs[0]), "home-automation") {
		t.Errorf("ProposeAll external harness ID leaked repo basename: %s", propIDs[0])
	}
}

func TestSyncTodoAnonymizeExternalSummaryEdges(t *testing.T) {
	t.Parallel()

	scope := "/work/fyr"
	cases := []struct {
		name    string
		summary string
		project string
		want    string
	}{
		{
			name:    "empty-project-untouched",
			summary: "Keep repo-name untouched",
			project: "",
			want:    "Keep repo-name untouched",
		},
		{
			name:    "global-workspace-untouched",
			summary: "Keep __global__ untouched",
			project: search.GlobalWorkspace,
			want:    "Keep __global__ untouched",
		},
		{
			name:    "current-repo-untouched",
			summary: "Keep fyr untouched",
			project: scope,
			want:    "Keep fyr untouched",
		},
		{
			name:    "short-basename-ignored",
			summary: "Keep ab and x untouched",
			project: "/work/ab",
			want:    "Keep ab and x untouched",
		},
		{
			name:    "dot-and-dotdot-ignored",
			summary: "Keep .. and . untouched",
			project: "..",
			want:    "Keep .. and . untouched",
		},
		{
			name:    "literal-regex-metachars",
			summary: "Replace foo.bar but not fooXbar",
			project: "/work/foo.bar/",
			want:    "Replace <external-repo> but not fooXbar",
		},
		{
			name:    "utf8-delimiters-and-case-fold",
			summary: "Fix—HOME-AUTOMATION—now and home-automation",
			project: "/work/home-automation",
			want:    "Fix—<external-repo>—now and <external-repo>",
		},
		{
			name:    "alnum-boundaries-not-replaced",
			summary: "0home-automation xhome-automation home-automation9 home-automationz",
			project: "/work/home-automation",
			want:    "0home-automation xhome-automation home-automation9 home-automationz",
		},
		{
			name:    "full-external-path-and-parent-dir-scrubbed",
			summary: "Fix /work/private-client/service-a/deploy and service-a config",
			project: "/work/private-client/service-a",
			want:    "Fix <external-repo>/deploy and <external-repo> config",
		},
		{
			name:    "home-tilde-external-path-scrubbed",
			summary: "Fix ~/private-client/service-a/deploy and ~/private-client/ui",
			project: "/home/alice/private-client/service-a",
			want:    "Fix <external-repo>/deploy and ~/private-client/ui",
		},
		{
			name:    "home-tilde-short-basename-scrubbed",
			summary: "Fix ~/private-client/ui/config",
			project: "/home/alice/private-client/ui",
			want:    "Fix <external-repo>/config",
		},
		{
			name:    "home-tilde-dotdot-prefix-child-dir-scrubbed",
			summary: "Fix ~/..secret-repo/deploy",
			project: "/home/alice/..secret-repo",
			want:    "Fix <external-repo>/deploy",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := syncTodoAnonymizeExternalSummary(tc.summary, Record{Project: tc.project}, scope, "", "/home/alice")
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	// ProposeAll scrubs home-tilde external repo paths (including short basenames) out of PROPOSAL-* IDs.
	homeDir := t.TempDir()
	shortExt := filepath.Join(homeDir, "private-client", "ui")
	if err := os.MkdirAll(shortExt, 0o755); err != nil {
		t.Fatal(err)
	}
	ids, err := ProposeAll(homeDir, shortExt, []Proposal{{
		Title: "Dream, harness — Fix ~/private-client/ui/deploy",
		Body:  "Target: harness   Kind: rule\n\n    Body.\n",
	}}, fixed)
	if err != nil || len(ids) != 1 {
		t.Fatalf("ProposeAll(tilde external): ids=%v err=%v", ids, err)
	}
	if strings.Contains(strings.ToLower(ids[0]), "private-client") {
		t.Errorf("ProposeAll external tilde ID leaked private parent dir: %s", ids[0])
	}
}

func TestSyncRepoTodoAndLogLinkedWorktreeWithoutRemotePreservesOwnName(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	baseTmp := t.TempDir()
	mainDir := filepath.Join(baseTmp, "fyr-harness")
	wtDir := filepath.Join(baseTmp, "fyr-harness-wt")
	if err := os.MkdirAll(filepath.Join(mainDir, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mainDir, "skills", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, mainDir, "init", "-q")
	if err := os.WriteFile(filepath.Join(mainDir, "context", "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "skills", "demo", "SKILL.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "TODO.md"), []byte("# TODO\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, mainDir, "add", "context/AGENTS.md", "skills/demo/SKILL.md", "TODO.md")
	git(t, mainDir, "commit", "-q", "-m", "init")
	git(t, mainDir, "worktree", "add", "-q", "-b", "wt-branch", wtDir)

	g := Options{Home: home, Global: true, Now: func() time.Time { return fixed }}
	add(t, g, "proposal", "Dream, harness — Keep fyr-harness title intact in linked worktree", "Target: harness   Kind: rule\n\n    Body.\n", "status", "queued", "project", mainDir)

	res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: wtDir, Now: func() time.Time { return fixed }}, nil)
	if err != nil {
		t.Fatalf("SyncRepoTodoAndLog(linked worktree): %v", err)
	}
	if res.ProposalCount != 1 {
		t.Fatalf("ProposalCount = %d, want 1", res.ProposalCount)
	}
	rawDream, err := os.ReadFile(filepath.Join(wtDir, "DREAM.md"))
	if err != nil {
		t.Fatalf("read worktree DREAM.md: %v", err)
	}
	dream := string(rawDream)
	if !strings.Contains(dream, "Keep fyr-harness title intact in linked worktree") || strings.Contains(dream, externalRepoPlaceholder) {
		t.Fatalf("linked worktree without remote falsely anonymized own repo name:\n%s", dream)
	}
}

func TestProposalAllocTitleIgnoresRelativeHarnessTree(t *testing.T) {
	tmp := t.TempDir()
	relDir := filepath.Join(tmp, "secret-harness")
	if err := os.MkdirAll(filepath.Join(relDir, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(relDir, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relDir, "context", "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmp)

	got := proposalAllocTitle(Record{
		Project: "secret-harness",
		Title:   "Dream, harness — Harden secret-harness deploy",
		Body:    "Target: harness   Kind: rule\n\n    Body.\n",
	}, tmp)
	if strings.Contains(strings.ToLower(got), "secret-harness") {
		t.Fatalf("proposalAllocTitle skipped anonymization for CWD-relative harness dir: %q", got)
	}
}

func makeTestHarnessDir(t *testing.T, dir string) {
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

func TestSyncTodoProjectMatchRejectsGlobalSymlink(t *testing.T) {
	tmp := t.TempDir()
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
	t.Chdir(tmp)

	cases := []struct {
		name string
		rec  Record
		want bool
	}{
		{name: "empty", rec: Record{Project: ""}, want: false},
		{name: "whitespace", rec: Record{Project: "   "}, want: false},
		{name: "global-symlink-in-cwd", rec: Record{Project: search.GlobalWorkspace, RepoID: "same-id"}, want: false},
		{name: "padded-global-symlink", rec: Record{Project: "  " + search.GlobalWorkspace + "  ", RepoID: "same-id"}, want: false},
		{name: "relative-symlink", rec: Record{Project: "rel-repo", RepoID: "same-id"}, want: false},
		{name: "dot-relative-symlink", rec: Record{Project: "./rel-repo", RepoID: "same-id"}, want: false},
		{name: "root-slash", rec: Record{Project: "/", RepoID: "same-id"}, want: false},
		{name: "multi-root-slash", rec: Record{Project: "///", RepoID: "same-id"}, want: false},
		{name: "abs-exact", rec: Record{Project: repoDir}, want: true},
		{name: "abs-padded", rec: Record{Project: "  " + repoDir + "  "}, want: true},
		{name: "abs-symlink-to-repo", rec: Record{Project: absLink}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := syncTodoProjectMatch(tc.rec, repoDir, "same-id"); got != tc.want {
				t.Errorf("syncTodoProjectMatch(%+v) = %v, want %v", tc.rec, got, tc.want)
			}
		})
	}
}

func TestProposalAllocTitleAndRootSlashGuard(t *testing.T) {
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "secret-home")
	realHarness := filepath.Join(tmp, "real-harness")
	relHarness := filepath.Join(tmp, "rel-secret-harness")
	for _, d := range []string{fakeHome, realHarness, relHarness} {
		makeTestHarnessDir(t, d)
	}
	homeLink := filepath.Join(tmp, "home-link")
	if err := os.Symlink(fakeHome, homeLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHarness, filepath.Join(tmp, search.GlobalWorkspace)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmp)

	body := "Target: harness   Kind: rule\n\n    Body.\n"
	cases := []struct {
		name    string
		project string
		title   string
		want    string
	}{
		{
			name:    "global-keeps-title",
			project: search.GlobalWorkspace,
			title:   "Dream, harness — Keep __global__ intact",
			want:    "Dream, harness — Keep __global__ intact",
		},
		{
			name:    "relative-harness-still-anonymized",
			project: "rel-secret-harness",
			title:   "Dream, harness — Harden rel-secret-harness deploy",
			want:    "Dream, harness — Harden external-repo deploy",
		},
		{
			name:    "dot-relative-harness-still-anonymized",
			project: "./rel-secret-harness",
			title:   "Dream, harness — Harden rel-secret-harness deploy",
			want:    "Dream, harness — Harden external-repo deploy",
		},
		{
			name:    "home-dir-with-harness-tree-still-anonymized",
			project: fakeHome,
			title:   "Dream, harness — Harden secret-home deploy",
			want:    "Dream, harness — Harden external-repo deploy",
		},
		{
			name:    "home-symlink-with-harness-tree-still-anonymized",
			project: homeLink,
			title:   "Dream, harness — Harden home-link deploy",
			want:    "Dream, harness — Harden external-repo deploy",
		},
		{
			name:    "real-harness-preserves-title",
			project: realHarness,
			title:   "Dream, harness — Keep real-harness intact",
			want:    "Dream, harness — Keep real-harness intact",
		},
		{
			name:    "degenerate-root-slash-preserves-slashes",
			project: "/",
			title:   "Dream, harness — Harden read / write and (/) paths",
			want:    "Dream, harness — Harden read / write and (/) paths",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := proposalAllocTitle(Record{Project: tc.project, Title: tc.title, Body: body}, fakeHome)
			if got != tc.want {
				t.Errorf("proposalAllocTitle(proj=%q) = %q, want %q", tc.project, got, tc.want)
			}
		})
	}

	for _, rootProj := range []string{"/", "///"} {
		const raw = "Fix read / write and (/) and a/b"
		if got := anonymizeProjectPathAndBase(raw, rootProj, fakeHome, externalRepoPlaceholder); got != raw {
			t.Errorf("anonymizeProjectPathAndBase(%q, %q) = %q, want %q", raw, rootProj, got, raw)
		}
	}
	if got := anonymizeProjectPathAndBase("Fix /work/client-app/deploy", "/work/client-app", fakeHome, externalRepoPlaceholder); got != "Fix <external-repo>/deploy" {
		t.Errorf("anonymizeProjectPathAndBase(normal) = %q, want %q", got, "Fix <external-repo>/deploy")
	}
}

func TestRecordRepoIDRejectsGlobalAndRelativeSymlinks(t *testing.T) {
	tmp := t.TempDir()
	victim := filepath.Join(tmp, "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "https://github.com/org/victim.git"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", victim}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.Symlink(victim, filepath.Join(tmp, search.GlobalWorkspace)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(tmp, "rel-victim")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmp)

	home := t.TempDir()
	now := time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC)
	gOpts := Options{Home: home, Global: true, Now: func() time.Time { return now }}
	for _, tc := range []struct {
		name       string
		project    string
		wantRepoID string
		testAdd    bool
	}{
		{name: "global-symlink", project: search.GlobalWorkspace, wantRepoID: "", testAdd: true},
		{name: "padded-global-symlink", project: "  " + search.GlobalWorkspace + "  ", wantRepoID: "", testAdd: true},
		{name: "relative-symlink", project: "rel-victim", wantRepoID: "", testAdd: false},
		{name: "dot-relative-symlink", project: "./rel-victim", wantRepoID: "", testAdd: false},
		{name: "root-slash", project: "/", wantRepoID: "", testAdd: true},
		{name: "valid-abs-repo", project: victim, wantRepoID: "git:github.com/org/victim", testAdd: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordRepoID("", tc.project); got != tc.wantRepoID {
				t.Errorf("recordRepoID(%q) = %q, want %q", tc.project, got, tc.wantRepoID)
			}
			if !tc.testAdd {
				return
			}
			id, err := Add(gOpts, AddInput{
				Kind:    "proposal",
				Title:   "Auto, project — Guard " + tc.name,
				Project: tc.project,
				Body:    strings.NewReader("Target: project\n\nBody.\n"),
			})
			if err != nil {
				t.Fatalf("Add(%q): %v", tc.project, err)
			}
			recs, _, err := Get(gOpts, []string{id})
			if err != nil || len(recs) != 1 {
				t.Fatalf("Get(%s): recs=%d err=%v", id, len(recs), err)
			}
			if recs[0].RepoID != tc.wantRepoID {
				t.Errorf("stored RepoID(%q) = %q, want %q", tc.project, recs[0].RepoID, tc.wantRepoID)
			}
		})
	}
}
