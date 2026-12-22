package check

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/trail"
)

func fullScaffoldFiles() map[string]string {
	return map[string]string{
		"README.md":           "# Demo\n\nDemo project.\n",
		"AGENTS.md":           "# AGENTS\n\nFollow repo rules.\n",
		"PRD.md":              "# PRD\n\nProduct scope.\n",
		"SDD.md":              "# SDD\n\nDesign overview.\n",
		"TDD.md":              "# TDD\n\nTest overview.\n",
		"TODO.md":             "# TODO\n\n## Now\n\nNone.\n",
		"ROADMAP.md":          "# ROADMAP\n\n## Planned\n\nNone.\n",
		"DREAM.md":            "# DREAM\n\n## Auto / Proposals\n\nNone.\n",
		"docs/README.md":      "# Docs\n\nProject docs.\n",
		".agents/trail.jsonl": "",
	}
}

func notesWithPrefix(rep Report, prefix string) []string {
	var out []string
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	return out
}

func TestScaffoldDocsCheck(t *testing.T) {
	t.Parallel()
	const (
		wantFindingText = "mandatory scaffold doc missing (run /fyr-init-project)"
		wantLogNote     = "scaffold-log-note: LOG.md is retired; activity log lives in brain.db (query via fyr record log; remove LOG.md with git rm LOG.md)"
	)

	t.Run("full_9_item_scaffold_clean", func(t *testing.T) {
		dir := repo(t, fullScaffoldFiles())
		rep := runWithHome(t, dir, t.TempDir())
		same(t, rep.Findings)
		if got := notesWithPrefix(rep, "scaffold-docs-note:"); len(got) != 0 {
			t.Fatalf("unexpected scaffold-docs-note: %v", got)
		}
		if got := notesWithPrefix(rep, "scaffold-log-note:"); len(got) != 0 {
			t.Fatalf("unexpected scaffold-log-note: %v", got)
		}
	})

	t.Run("each_missing_mandatory_file_fails_closed", func(t *testing.T) {
		for _, missing := range trail.MandatoryScaffoldFiles {
			t.Run("missing_"+missing, func(t *testing.T) {
				files := fullScaffoldFiles()
				delete(files, missing)
				dir := repo(t, files)
				rep := runWithHome(t, dir, t.TempDir())
				same(t, rep.Findings, missing+":0 scaffold-docs")
				if len(rep.Findings) == 1 && rep.Findings[0].Text != wantFindingText {
					t.Fatalf("finding text = %q, want %q", rep.Findings[0].Text, wantFindingText)
				}
				if d, s, r, tr := Counts(rep.Findings); d != 1 || s != 0 || r != 0 || tr != 0 {
					t.Fatalf("Counts = (%d,%d,%d,%d), want (1,0,0,0)", d, s, r, tr)
				}
				if got := notesWithPrefix(rep, "scaffold-docs-note:"); len(got) != 0 {
					t.Fatalf("enforced scaffold emitted advisory note: %v", got)
				}
			})
		}
	})

	t.Run("enforced_via_three_regular_mandatory_files", func(t *testing.T) {
		dir := repo(t, map[string]string{
			".agents/trail.jsonl": "",
			"README.md":           "# Demo\n\nDemo project.\n",
			"AGENTS.md":           "# AGENTS\n\nFollow repo rules.\n",
			"TODO.md":             "# TODO\n\n## Now\n\nNone.\n",
		})
		rep := runWithHome(t, dir, t.TempDir())
		same(t, rep.Findings,
			"PRD.md:0 scaffold-docs",
			"SDD.md:0 scaffold-docs",
			"TDD.md:0 scaffold-docs",
			"ROADMAP.md:0 scaffold-docs",
			"DREAM.md:0 scaffold-docs",
			"docs/:0 scaffold-docs",
		)
		if got := notesWithPrefix(rep, "scaffold-docs-note:"); len(got) != 0 {
			t.Fatalf("enforced 3-file scaffold emitted advisory note: %v", got)
		}
	})

	t.Run("missing_and_symlinked_docs_dir", func(t *testing.T) {
		t.Run("missing_docs", func(t *testing.T) {
			files := fullScaffoldFiles()
			delete(files, "docs/README.md")
			dir := repo(t, files)
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings, "docs/:0 scaffold-docs")
			if len(rep.Findings) == 1 && rep.Findings[0].Text != wantFindingText {
				t.Fatalf("finding text = %q, want %q", rep.Findings[0].Text, wantFindingText)
			}
		})

		t.Run("symlinked_docs", func(t *testing.T) {
			files := fullScaffoldFiles()
			delete(files, "docs/README.md")
			dir := repo(t, files)
			outside := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(dir, "docs")); err != nil {
				t.Fatal(err)
			}
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings, "docs/:0 scaffold-docs")
		})

		t.Run("regular_file_named_docs", func(t *testing.T) {
			files := fullScaffoldFiles()
			delete(files, "docs/README.md")
			files["docs"] = "not a dir\n"
			dir := repo(t, files)
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings, "docs/:0 scaffold-docs")
		})
	})

	t.Run("symlinked_mandatory_file_fails_closed", func(t *testing.T) {
		t.Run("valid_symlink", func(t *testing.T) {
			files := fullScaffoldFiles()
			delete(files, "ROADMAP.md")
			dir := repo(t, files)
			outside := filepath.Join(t.TempDir(), "outside-roadmap.md")
			if err := os.WriteFile(outside, []byte("# ROADMAP\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, "ROADMAP.md")); err != nil {
				t.Fatal(err)
			}
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings, "ROADMAP.md:0 scaffold-docs")
		})

		t.Run("dangling_symlink", func(t *testing.T) {
			files := fullScaffoldFiles()
			delete(files, "ROADMAP.md")
			dir := repo(t, files)
			if err := os.Symlink(filepath.Join(t.TempDir(), "missing.md"), filepath.Join(dir, "ROADMAP.md")); err != nil {
				t.Fatal(err)
			}
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings, "ROADMAP.md:0 scaffold-docs")
		})
	})

	t.Run("unscaffolded_and_standalone_agents_md_silent", func(t *testing.T) {
		t.Run("unscaffolded_repo", func(t *testing.T) {
			dir := repo(t, map[string]string{
				"README.md": "# Plain repo\n",
				"LOG.md":    "# LOG\n",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			if got := notesWithPrefix(rep, "scaffold-"); len(got) != 0 {
				t.Fatalf("unscaffolded repo emitted scaffold notes: %v", got)
			}
		})

		t.Run("standalone_agents_md", func(t *testing.T) {
			dir := repo(t, map[string]string{
				"README.md": "# Plain repo\n",
				"AGENTS.md": "# AGENTS\n\nStandalone instructions.\n",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			if got := notesWithPrefix(rep, "scaffold-"); len(got) != 0 {
				t.Fatalf("standalone AGENTS.md repo emitted scaffold notes: %v", got)
			}
		})

		t.Run("symlinked_agents_dir", func(t *testing.T) {
			dir := repo(t, map[string]string{"README.md": "# Repo\n"})
			if err := os.Symlink(t.TempDir(), filepath.Join(dir, ".agents")); err != nil {
				t.Fatal(err)
			}
			if _, err := Run(dir, vocab, t.TempDir()); !errors.Is(err, ErrRefused) {
				t.Fatalf("Run err = %v, want ErrRefused", err)
			}
			fs, notes := (&checker{top: dir}).scaffoldDocsRule()
			if len(fs) != 0 || len(notes) != 0 {
				t.Fatalf("scaffoldDocsRule on symlinked .agents = (%v, %v), want empty", fs, notes)
			}
		})
	})

	t.Run("minimal_agents_dir_emits_note_only", func(t *testing.T) {
		t.Run("only_trail_jsonl", func(t *testing.T) {
			dir := repo(t, map[string]string{
				".agents/trail.jsonl": "",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			got := notesWithPrefix(rep, "scaffold-docs-note:")
			wantMissing := strings.Join(append(append([]string{}, trail.MandatoryScaffoldFiles...), "docs/"), ", ")
			wantNote := "scaffold-docs-note: .agents/ exists with incomplete scaffold (missing: " + wantMissing + ") — run /fyr-init-project"
			if len(got) != 1 || got[0] != wantNote {
				t.Fatalf("scaffold-docs-note = %v, want [%q]", got, wantNote)
			}
		})

		t.Run("trail_jsonl_plus_one_doc", func(t *testing.T) {
			dir := repo(t, map[string]string{
				".agents/trail.jsonl": "",
				"README.md":           "# Minimal\n",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			got := notesWithPrefix(rep, "scaffold-docs-note:")
			if len(got) != 1 || strings.Contains(got[0], "README.md") || !strings.Contains(got[0], "ROADMAP.md") || !strings.Contains(got[0], "docs/") {
				t.Fatalf("unexpected scaffold-docs-note = %v", got)
			}
		})

		t.Run("agents_scratch_alone_emits_note_only", func(t *testing.T) {
			dir := repo(t, map[string]string{
				".agents/scratch/verify.lock": "",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			got := notesWithPrefix(rep, "scaffold-docs-note:")
			if len(got) != 1 || !strings.Contains(got[0], "README.md") || !strings.Contains(got[0], "docs/") {
				t.Fatalf("unexpected scaffold-docs-note = %v", got)
			}
		})

		t.Run("agents_plus_two_docs_emits_note_only", func(t *testing.T) {
			dir := repo(t, map[string]string{
				".agents/trail.jsonl": "",
				"README.md":           "# Minimal\n",
				"AGENTS.md":           "# AGENTS\n\nFollow repo rules.\n",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			got := notesWithPrefix(rep, "scaffold-docs-note:")
			if len(got) != 1 || strings.Contains(got[0], "README.md") || strings.Contains(got[0], "AGENTS.md") || !strings.Contains(got[0], "PRD.md") {
				t.Fatalf("unexpected scaffold-docs-note = %v", got)
			}
		})
	})

	t.Run("legacy_log_md_note_and_rule_a_exempt", func(t *testing.T) {
		t.Run("regular_log_md", func(t *testing.T) {
			files := fullScaffoldFiles()
			files["LOG.md"] = "# LOG\n\n- 12:00 · [change] Old `fyr nonexistent-verb --fake-flag` `internal/deleted/ghost.go`\n"
			dir := repo(t, files)
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			if got := notesWithPrefix(rep, "scaffold-docs-note:"); len(got) != 0 {
				t.Fatalf("unexpected scaffold-docs-note: %v", got)
			}
			got := notesWithPrefix(rep, "scaffold-log-note:")
			if len(got) != 1 || got[0] != wantLogNote {
				t.Fatalf("scaffold-log-note = %v, want [%q]", got, wantLogNote)
			}
		})

		t.Run("symlinked_log_md", func(t *testing.T) {
			dir := repo(t, fullScaffoldFiles())
			outside := filepath.Join(t.TempDir(), "legacy-log.md")
			if err := os.WriteFile(outside, []byte("# LOG\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, "LOG.md")); err != nil {
				t.Fatal(err)
			}
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			got := notesWithPrefix(rep, "scaffold-log-note:")
			if len(got) != 1 || got[0] != wantLogNote {
				t.Fatalf("scaffold-log-note = %v, want [%q]", got, wantLogNote)
			}
		})

		t.Run("minimal_agents_plus_legacy_log_md", func(t *testing.T) {
			dir := repo(t, map[string]string{
				".agents/trail.jsonl": "",
				"LOG.md":              "# LOG\n",
			})
			rep := runWithHome(t, dir, t.TempDir())
			same(t, rep.Findings)
			if got := notesWithPrefix(rep, "scaffold-docs-note:"); len(got) != 1 {
				t.Fatalf("scaffold-docs-note = %v, want 1 note", got)
			}
			if got := notesWithPrefix(rep, "scaffold-log-note:"); len(got) != 1 || got[0] != wantLogNote {
				t.Fatalf("scaffold-log-note = %v, want [%q]", got, wantLogNote)
			}
		})
	})
}
