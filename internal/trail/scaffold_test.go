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

func TestInspectScaffold(t *testing.T) {
	t.Parallel()

	t.Run("empty, nonexistent, and unscaffolded roots return zero value", func(t *testing.T) {
		for _, root := range []string{"", "   ", filepath.Join(t.TempDir(), "missing"), t.TempDir()} {
			if st := InspectScaffold(root); st.HasAgentsDir || st.Enforced || len(st.Missing) != 0 || st.HasLegacyLog {
				t.Fatalf("InspectScaffold(%q) = %+v, want zero value", root, st)
			}
		}
		root := t.TempDir()
		for _, name := range MandatoryScaffoldFiles {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "LOG.md"), []byte("# LOG\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if st := InspectScaffold(root); st.HasAgentsDir || st.Enforced || len(st.Missing) != 0 || st.HasLegacyLog {
			t.Fatalf("repo without .agents/ = %+v, want zero value", st)
		}
	})

	t.Run("symlinked .agents refused even with scratch, all files, and LOG.md", func(t *testing.T) {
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
		if err := os.WriteFile(filepath.Join(root, "LOG.md"), []byte("# LOG\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if st := InspectScaffold(root); st.HasAgentsDir || st.Enforced || len(st.Missing) != 0 || st.HasLegacyLog {
			t.Fatalf("symlinked .agents = %+v, want zero value", st)
		}
	})

	t.Run("partial .agents tree and symlink/dir mandatory files stay non-enforced", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".agents", "trail.jsonl"), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"AGENTS.md", "README.md"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		extFile := filepath.Join(t.TempDir(), "PRD.md")
		if err := os.WriteFile(extFile, []byte("# PRD\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extFile, filepath.Join(root, "PRD.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "TODO.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		st := InspectScaffold(root)
		if !st.HasAgentsDir || st.Enforced || st.HasLegacyLog {
			t.Fatalf("partial .agents = %+v, want HasAgentsDir=true Enforced=false HasLegacyLog=false", st)
		}
		if len(st.Missing) != 7 {
			t.Fatalf("partial .agents Missing = %v, want 7 missing items", st.Missing)
		}
	})

	t.Run("enforced via 3+ regular mandatory files and full 9-item scaffold", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"AGENTS.md", "README.md", "TODO.md"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte("# "+name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		st := InspectScaffold(root)
		if !st.HasAgentsDir || !st.Enforced || st.HasLegacyLog {
			t.Fatalf("3-file scaffold = %+v, want HasAgentsDir=true Enforced=true HasLegacyLog=false", st)
		}

		full := t.TempDir()
		writeFullScaffold(t, full)
		if st := InspectScaffold(full); !st.HasAgentsDir || !st.Enforced || len(st.Missing) != 0 || st.HasLegacyLog {
			t.Fatalf("full scaffold = %+v, want HasAgentsDir=true Enforced=true Missing=[] HasLegacyLog=false", st)
		}
	})

	t.Run("legacy LOG.md regular, symlink, dangling symlink, and directory", func(t *testing.T) {
		regular := t.TempDir()
		writeFullScaffold(t, regular)
		if err := os.Remove(filepath.Join(regular, "ROADMAP.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(regular, "LOG.md"), []byte("# legacy\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		st := InspectScaffold(regular)
		if !st.HasAgentsDir || !st.Enforced || !st.HasLegacyLog || !slices.Equal(st.Missing, []string{"ROADMAP.md"}) {
			t.Fatalf("regular LOG.md = %+v, want HasAgentsDir=true Enforced=true HasLegacyLog=true Missing=[ROADMAP.md]", st)
		}

		symRoot := t.TempDir()
		writeFullScaffold(t, symRoot)
		target := filepath.Join(t.TempDir(), "real-log.md")
		if err := os.WriteFile(target, []byte("# LOG\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(symRoot, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if st := InspectScaffold(symRoot); !st.HasLegacyLog {
			t.Fatalf("symlinked LOG.md = %+v, want HasLegacyLog=true", st)
		}

		danglingRoot := t.TempDir()
		writeFullScaffold(t, danglingRoot)
		if err := os.Symlink(filepath.Join(t.TempDir(), "nonexistent.md"), filepath.Join(danglingRoot, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if st := InspectScaffold(danglingRoot); !st.HasLegacyLog {
			t.Fatalf("dangling symlink LOG.md = %+v, want HasLegacyLog=true", st)
		}

		dirRoot := t.TempDir()
		writeFullScaffold(t, dirRoot)
		if err := os.Mkdir(filepath.Join(dirRoot, "LOG.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if st := InspectScaffold(dirRoot); st.HasLegacyLog {
			t.Fatalf("directory LOG.md = %+v, want HasLegacyLog=false", st)
		}
	})
}
