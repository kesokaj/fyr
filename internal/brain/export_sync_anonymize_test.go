package brain

import (
	"os"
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
			if idx := strings.LastIndex(ln, " (PROPOSAL-"); idx >= 0 {
				ln = ln[:idx]
			}
			summaryLines = append(summaryLines, ln)
		}
	}
	summaries := strings.Join(summaryLines, "\n")

	wantSubstrings := []string{
		"Harden <external-repo> and <external-repo>/deploy plus (<external-repo>) without home-automation2 or prehome-automation",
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
	for _, r := range displayed {
		if r.ID == extHomeID {
			foundExtHome = true
			if r.Title != extHomeTitle {
				t.Errorf("DisplayedRepoProposals mutated Title = %q, want %q", r.Title, extHomeTitle)
			}
		}
	}
	if !foundExtHome {
		t.Errorf("DisplayedRepoProposals missing %s", extHomeID)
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
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := syncTodoAnonymizeExternalSummary(tc.summary, Record{Project: tc.project}, scope, "")
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
