package dream

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

func TestDreamSyncTargetRootRejectsRelativeGlobalDir(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, search.GlobalWorkspace)
	if err := os.MkdirAll(filepath.Join(globalDir, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(globalDir, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalDir, "context", "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmp)

	if !trail.HasHarnessTree(search.GlobalWorkspace) {
		t.Fatalf("fixture sanity failed: expected CWD-relative %q to look like a harness tree", search.GlobalWorkspace)
	}

	o := Options{Home: t.TempDir(), HarnessRepo: ""}
	harnessProp := brain.Proposal{
		Title: "Dream, harness — Tighten harness guidance",
		Body:  "Target: harness   Kind: rule\n\n    Body.\n",
	}
	projectProp := brain.Proposal{
		Title: "Dream, project — Project rule",
		Body:  "Target: project   Kind: rule\n\n    Body.\n",
	}

	if got := o.dreamSyncTargetRoot(search.GlobalWorkspace, harnessProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(GlobalWorkspace, harness) with empty HarnessRepo = %q, want empty", got)
	}
	if got := o.dreamSyncTargetRoot("./"+search.GlobalWorkspace, harnessProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(./__global__, harness) = %q, want empty", got)
	}
	if got := o.dreamSyncTargetRoot("./relative-repo", projectProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(./relative-repo, project) = %q, want empty", got)
	}
	if got := o.dreamSyncTargetRoot(globalDir, harnessProp); got != globalDir {
		t.Errorf("dreamSyncTargetRoot(abs harness dir, harness) = %q, want %q", got, globalDir)
	}
	// Symlink or trailing-slash alias of o.Home must be rejected for both harness and project proposals.
	homeHarness := filepath.Join(tmp, "home-as-harness")
	if err := os.MkdirAll(filepath.Join(homeHarness, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(homeHarness, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeHarness, "context", "AGENTS.md"), []byte("# agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	homeLink := filepath.Join(tmp, "home-link")
	if err := os.Symlink(homeHarness, homeLink); err != nil {
		t.Fatal(err)
	}
	homeOpt := Options{Home: homeHarness, HarnessRepo: ""}
	if got := homeOpt.dreamSyncTargetRoot(homeLink, harnessProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(symlink to Home, harness) = %q, want empty", got)
	}
	if got := homeOpt.dreamSyncTargetRoot(homeHarness+string(os.PathSeparator), projectProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(Home with trailing slash, project) = %q, want empty", got)
	}
	relHarnessOpt := Options{Home: homeHarness, HarnessRepo: "./" + search.GlobalWorkspace}
	if got := relHarnessOpt.dreamSyncTargetRoot(globalDir, harnessProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(relative HarnessRepo, harness) = %q, want empty", got)
	}
}
