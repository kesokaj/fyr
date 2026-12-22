package trail

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFullScaffold(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range MandatoryScaffoldDirs {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range MandatoryScaffoldFiles {
		if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMissingScaffoldDocs(t *testing.T) {
	t.Parallel()

	wantFiles := []string{
		"README.md", "AGENTS.md", "PRD.md", "SDD.md", "TDD.md",
		"TODO.md", "ROADMAP.md", "DREAM.md",
	}
	if !slices.Equal(MandatoryScaffoldFiles, wantFiles) {
		t.Fatalf("MandatoryScaffoldFiles = %v, want %v", MandatoryScaffoldFiles, wantFiles)
	}
	if !slices.Equal(MandatoryScaffoldDirs, []string{"docs"}) {
		t.Fatalf("MandatoryScaffoldDirs = %v, want [docs]", MandatoryScaffoldDirs)
	}

	t.Run("empty and nonexistent root bypass", func(t *testing.T) {
		for _, root := range []string{"", "   ", filepath.Join(t.TempDir(), "does-not-exist")} {
			hasAgents, missing := MissingScaffoldDocs(root)
			if hasAgents || len(missing) != 0 {
				t.Errorf("MissingScaffoldDocs(%q) = (%v, %v), want (false, nil)", root, hasAgents, missing)
			}
		}
	})

	t.Run("unscaffolded and standalone AGENTS.md bypass", func(t *testing.T) {
		root := t.TempDir()
		hasAgents, missing := MissingScaffoldDocs(root)
		if hasAgents || len(missing) != 0 {
			t.Fatalf("unscaffolded: got (%v, %v), want (false, nil)", hasAgents, missing)
		}
		if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# README\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hasAgents, missing = MissingScaffoldDocs(root)
		if hasAgents || len(missing) != 0 {
			t.Fatalf("standalone AGENTS.md: got (%v, %v), want (false, nil)", hasAgents, missing)
		}
	})

	t.Run("symlinked or regular-file .agents refused", func(t *testing.T) {
		root := t.TempDir()
		ext := t.TempDir()
		if err := os.Symlink(ext, filepath.Join(root, ".agents")); err != nil {
			t.Fatal(err)
		}
		hasAgents, missing := MissingScaffoldDocs(root)
		if hasAgents || len(missing) != 0 {
			t.Fatalf("symlink .agents: got (%v, %v), want (false, nil)", hasAgents, missing)
		}

		fileRoot := t.TempDir()
		if err := os.WriteFile(filepath.Join(fileRoot, ".agents"), []byte("not a dir"), 0o644); err != nil {
			t.Fatal(err)
		}
		hasAgents, missing = MissingScaffoldDocs(fileRoot)
		if hasAgents || len(missing) != 0 {
			t.Fatalf("file .agents: got (%v, %v), want (false, nil)", hasAgents, missing)
		}
	})

	t.Run("full 9-item scaffold passes with no missing items", func(t *testing.T) {
		root := t.TempDir()
		writeFullScaffold(t, root)
		hasAgents, missing := MissingScaffoldDocs(root)
		if !hasAgents || len(missing) != 0 {
			t.Fatalf("full scaffold: got (%v, %v), want (true, nil)", hasAgents, missing)
		}
	})

	t.Run("bare .agents reports all 9 mandatory items", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		hasAgents, missing := MissingScaffoldDocs(root)
		wantAll := append(slices.Clone(wantFiles), "docs/")
		if !hasAgents || !slices.Equal(missing, wantAll) {
			t.Fatalf("bare .agents: got (%v, %v), want (true, %v)", hasAgents, missing, wantAll)
		}
	})

	t.Run("each missing mandatory file reported", func(t *testing.T) {
		for _, name := range MandatoryScaffoldFiles {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				writeFullScaffold(t, root)
				if err := os.Remove(filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
				hasAgents, missing := MissingScaffoldDocs(root)
				if !hasAgents || !slices.Equal(missing, []string{name}) {
					t.Fatalf("missing %s: got (%v, %v), want (true, [%s])", name, hasAgents, missing, name)
				}
			})
		}
	})

	t.Run("missing or non-directory docs reported as docs/", func(t *testing.T) {
		root := t.TempDir()
		writeFullScaffold(t, root)
		if err := os.RemoveAll(filepath.Join(root, "docs")); err != nil {
			t.Fatal(err)
		}
		hasAgents, missing := MissingScaffoldDocs(root)
		if !hasAgents || !slices.Equal(missing, []string{"docs/"}) {
			t.Fatalf("missing docs: got (%v, %v), want (true, [docs/])", hasAgents, missing)
		}

		if err := os.WriteFile(filepath.Join(root, "docs"), []byte("file"), 0o644); err != nil {
			t.Fatal(err)
		}
		hasAgents, missing = MissingScaffoldDocs(root)
		if !hasAgents || !slices.Equal(missing, []string{"docs/"}) {
			t.Fatalf("file docs: got (%v, %v), want (true, [docs/])", hasAgents, missing)
		}
	})

	t.Run("symlinked mandatory file or docs refused as missing", func(t *testing.T) {
		root := t.TempDir()
		ext := t.TempDir()
		writeFullScaffold(t, root)

		targetFile := filepath.Join(ext, "ROADMAP.md")
		if err := os.WriteFile(targetFile, []byte("# ROADMAP\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, "ROADMAP.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetFile, filepath.Join(root, "ROADMAP.md")); err != nil {
			t.Fatal(err)
		}

		targetDir := filepath.Join(ext, "docs")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(root, "docs")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetDir, filepath.Join(root, "docs")); err != nil {
			t.Fatal(err)
		}

		// Directory in place of a mandatory file is also rejected.
		if err := os.Remove(filepath.Join(root, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "DREAM.md"), 0o755); err != nil {
			t.Fatal(err)
		}

		hasAgents, missing := MissingScaffoldDocs(root)
		want := []string{"ROADMAP.md", "DREAM.md", "docs/"}
		if !hasAgents || !slices.Equal(missing, want) {
			t.Fatalf("symlink/dir rejection: got (%v, %v), want (true, %v)", hasAgents, missing, want)
		}
	})
}

func TestIsEnforcedScaffoldRepo(t *testing.T) {
	t.Parallel()

	t.Run("empty, nonexistent, unscaffolded, standalone AGENTS.md return false", func(t *testing.T) {
		if IsEnforcedScaffoldRepo("") || IsEnforcedScaffoldRepo("   ") {
			t.Fatal("empty root returned true")
		}
		if IsEnforcedScaffoldRepo(filepath.Join(t.TempDir(), "missing")) {
			t.Fatal("nonexistent root returned true")
		}
		root := t.TempDir()
		for _, name := range MandatoryScaffoldFiles {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal("repo without .agents/ returned true")
		}
	})

	t.Run("symlinked .agents refused even with scratch and all files", func(t *testing.T) {
		root := t.TempDir()
		extAgents := filepath.Join(t.TempDir(), "agents-target")
		if err := os.MkdirAll(filepath.Join(extAgents, "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extAgents, filepath.Join(root, ".agents")); err != nil {
			t.Fatal(err)
		}
		for _, name := range MandatoryScaffoldFiles {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal("symlinked .agents returned true")
		}
	})

	t.Run("partial .agents tree and scratch alone are not enforced", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".agents", "trail.jsonl"), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal("minimal .agents/trail.jsonl returned true")
		}

		// .agents/scratch/ alone (0 mandatory files) stays unscaffolded for fyr verify.
		if err := os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal(".agents/scratch alone returned true")
		}

		// .agents/scratch + 1 mandatory file stays partial.
		if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal(".agents/scratch + 1 mandatory file returned true")
		}

		// .agents/scratch + 2 mandatory files stays partial.
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# README\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal(".agents/scratch + 2 mandatory files returned true")
		}

		// Symlinked and directory mandatory files do not count toward the 3-file threshold.
		ext := t.TempDir()
		extFile := filepath.Join(ext, "PRD.md")
		if err := os.WriteFile(extFile, []byte("# PRD\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extFile, filepath.Join(root, "PRD.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "TODO.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal("symlink/dir mandatory files promoted 2-file repo to enforced")
		}
	})

	t.Run(".agents plus 2 regular mandatory files returns false", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"AGENTS.md", "TODO.md"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if IsEnforcedScaffoldRepo(root) {
			t.Fatal(".agents + 2 regular mandatory files returned true, want false")
		}
	})

	t.Run("enforced via at least 3 regular mandatory files", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"AGENTS.md", "README.md", "TODO.md"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if !IsEnforcedScaffoldRepo(root) {
			t.Fatal(".agents + 3 regular mandatory files returned false, want true")
		}
	})

	t.Run("full 9-item scaffold is enforced", func(t *testing.T) {
		root := t.TempDir()
		writeFullScaffold(t, root)
		if !IsEnforcedScaffoldRepo(root) {
			t.Fatal("full scaffold returned false, want true")
		}
	})
}

func TestHasLegacyLogFile(t *testing.T) {
	t.Parallel()

	if HasLegacyLogFile("") || HasLegacyLogFile("   ") {
		t.Fatal("empty root returned true")
	}
	if HasLegacyLogFile(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("nonexistent root returned true")
	}

	t.Run("absent LOG.md returns false", func(t *testing.T) {
		if HasLegacyLogFile(t.TempDir()) {
			t.Fatal("absent LOG.md returned true")
		}
	})

	t.Run("regular LOG.md returns true", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "LOG.md"), []byte("# LOG\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyLogFile(root) {
			t.Fatal("regular LOG.md returned false, want true")
		}
	})

	t.Run("symlinked LOG.md returns true including dangling", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "real-log.md")
		if err := os.WriteFile(target, []byte("# LOG\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyLogFile(root) {
			t.Fatal("symlinked LOG.md returned false, want true")
		}

		danglingRoot := t.TempDir()
		if err := os.Symlink(filepath.Join(t.TempDir(), "nonexistent.md"), filepath.Join(danglingRoot, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyLogFile(danglingRoot) {
			t.Fatal("dangling symlink LOG.md returned false, want true")
		}
	})

	t.Run("directory LOG.md returns false", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "LOG.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if HasLegacyLogFile(root) {
			t.Fatal("directory LOG.md returned true, want false")
		}
	})
}

func TestInspectScaffold(t *testing.T) {
	t.Parallel()
	if st := InspectScaffold(t.TempDir()); st.HasAgentsDir || st.Enforced || len(st.Missing) != 0 || st.HasLegacyLog {
		t.Fatalf("unscaffolded = %+v, want zero value", st)
	}
	root := t.TempDir()
	writeFullScaffold(t, root)
	if err := os.Remove(filepath.Join(root, "ROADMAP.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "LOG.md"), []byte("# legacy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := InspectScaffold(root)
	if !st.HasAgentsDir || !st.Enforced || !st.HasLegacyLog || !slices.Equal(st.Missing, []string{"ROADMAP.md"}) {
		t.Fatalf("InspectScaffold = %+v, want HasAgentsDir=true Enforced=true HasLegacyLog=true Missing=[ROADMAP.md]", st)
	}
}
