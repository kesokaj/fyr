package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesignRef(t *testing.T) {
	t.Parallel()
	t.Run("absent_noop", testDesignRefAbsent)
	t.Run("valid_tracked_refs_and_omitted_token_source", testDesignRefValid)
	t.Run("placeholders_external_urls_and_fences_ignored", testDesignRefIgnored)
	t.Run("missing_untracked_and_invalid_paths", testDesignRefInvalidPaths)
	t.Run("symlinks_and_non_regular_files", testDesignRefSymlinks)
	t.Run("oversize_image_advisory_note", testDesignRefOversizeNote)
	t.Run("track1_frontmatter_and_docs_rule", testDesignRefTrack1AndDocsRule)
	t.Run("dedup_and_section_scope", testDesignRefDedupAndSectionScope)
}

func testDesignRefAbsent(t *testing.T) {
	rep := run(t, repo(t, map[string]string{
		"internal/a.go": "package a\n",
	}))
	same(t, rep.Findings)
	if strings.Contains(strings.Join(rep.Notes, "\n"), "design-ref") {
		t.Errorf("unexpected design-ref note when DESIGN.md is absent: %v", rep.Notes)
	}
}

func testDesignRefValid(t *testing.T) {
	design := strings.Join([]string{
		"# Design",
		"",
		"Status: current · Last updated: 2026-12-19",
		"Token source: `src/styles.css` · Tailwind v4",
		"",
		"![Home baseline](docs/design/references/home.png)",
		"",
		"## Reference screenshots",
		"",
		"| Screen / state | Mode / width | File | Kind | What to match | Updated |",
		"| --- | --- | --- | --- | --- | --- |",
		"| Home | light 1440 | `docs/design/references/home.png` | baseline | Layout and spacing | 2026-12-19 |",
		"| Pricing | dark 1440 | docs/design/inspiration/pricing.webp | inspiration | Card rhythm | 2026-12-19 |",
		"",
		"## Capture and baseline updates",
		"",
		"- **Capture command:** `node capture.mjs`",
		"",
	}, "\n")
	rep := run(t, repo(t, map[string]string{
		"DESIGN.md":                            design,
		"src/styles.css":                       ":root { --bg: #fff; }\n",
		"docs/design/references/home.png":      "png",
		"docs/design/inspiration/pricing.webp": "webp",
	}))
	same(t, rep.Findings)
	if strings.Contains(strings.Join(rep.Notes, "\n"), "design-ref-note") {
		t.Errorf("unexpected advisory note for small valid images: %v", rep.Notes)
	}

	// Omitting Token source: is valid.
	noToken := strings.Replace(design, "Token source: `src/styles.css` · Tailwind v4\n", "", 1)
	repNoTok := run(t, repo(t, map[string]string{
		"DESIGN.md":                            noToken,
		"docs/design/references/home.png":      "png",
		"docs/design/inspiration/pricing.webp": "webp",
	}))
	same(t, repNoTok.Findings)
}

func testDesignRefIgnored(t *testing.T) {
	design := strings.Join([]string{
		"# Design",
		"",
		"Status: draft · Last updated: 2026-12-19",
		"Token source: `<path/to/tokens.css>`",
		"",
		"![Remote](https://example.invalid/home.png)",
		"![HTTP](http://example.invalid/card.png)",
		"![Inline](data:image/png;base64,AAAA)",
		"![Placeholder](<docs/design/references/todo.png>)",
		"",
		"Inline code example: `![Example](docs/design/references/never-exists.png)`.",
		"",
		"```md",
		"Token source: missing/tokens.css",
		"![Fenced](docs/design/references/fenced.png)",
		"## Reference screenshots",
		"| Screen / state | Mode / width | File | Kind | What to match | Updated |",
		"| --- | --- | --- | --- | --- | --- |",
		"| Fenced | light | docs/design/references/fenced-table.png | baseline | None | 2026-12-19 |",
		"```",
		"",
		"## Reference screenshots",
		"",
		"| Screen / state | Mode / width | File | Kind | What to match | Updated |",
		"| --- | --- | --- | --- | --- | --- |",
		"| Pending | light 1440 | `<docs/design/references/home.png>` | baseline | TBD | — |",
		"| NoneRow | light 1440 | none | baseline | TBD | — |",
		"| DashRow | light 1440 | — | inspiration | TBD | — |",
		"",
	}, "\n")
	for _, tok := range []string{"<path/to/tokens.css>", "none", "—"} {
		body := strings.Replace(design, "<path/to/tokens.css>", tok, 1)
		rep := run(t, repo(t, map[string]string{"DESIGN.md": body}))
		same(t, rep.Findings)
	}
}

func testDesignRefInvalidPaths(t *testing.T) {
	design := strings.Join([]string{
		"# Design",
		"",
		"Token source: `src/missing.css`",
		"",
		"![Untracked](docs/design/references/untracked.png)",
		"![Traversal](../../etc/passwd)",
		"![Absolute](/etc/passwd)",
		"![Backslash](docs\\design\\references\\win.png)",
		"",
		"## Reference screenshots",
		"",
		"| Screen / state | Mode / width | File | Kind | What to match | Updated |",
		"| --- | --- | --- | --- | --- | --- |",
		"| Missing | light | `docs/design/references/missing.png` | baseline | Layout | 2026-12-19 |",
		"| Insp | light | docs/design/inspiration/missing.webp | inspiration | Layout | 2026-12-19 |",
		"| NestedDot | light | docs/design/references/../../secret.png | baseline | Layout | 2026-12-19 |",
		"",
	}, "\n")
	dir := repo(t, map[string]string{"DESIGN.md": design})
	untracked := filepath.Join(dir, "docs", "design", "references", "untracked.png")
	if err := os.MkdirAll(filepath.Dir(untracked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(untracked, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := run(t, dir)
	same(t, rep.Findings,
		"DESIGN.md:3 design-ref",
		"DESIGN.md:5 design-ref",
		"DESIGN.md:6 design-ref",
		"DESIGN.md:7 design-ref",
		"DESIGN.md:8 design-ref",
		"DESIGN.md:14 design-ref",
		"DESIGN.md:15 design-ref",
		"DESIGN.md:16 design-ref",
	)
	if d, s, r, tr := Counts(rep.Findings); d != 8 || s != 0 || r != 0 || tr != 0 {
		t.Errorf("Counts = (%d,%d,%d,%d), want (8,0,0,0)", d, s, r, tr)
	}
	// Verify untracked message explicitly mentions git tracking.
	foundUntracked := false
	for _, f := range rep.Findings {
		if f.Line == 5 && strings.Contains(f.Text, "not tracked by git") {
			foundUntracked = true
		}
	}
	if !foundUntracked {
		t.Errorf("expected untracked finding at line 5, got: %+v", rep.Findings)
	}
}

func testDesignRefSymlinks(t *testing.T) {
	// 1. Symlinked DESIGN.md.
	dir1 := repo(t, map[string]string{"real.md": "# Design\n"})
	if err := os.Symlink("real.md", filepath.Join(dir1, "DESIGN.md")); err != nil {
		t.Fatal(err)
	}
	git(t, dir1, "add", "DESIGN.md")
	git(t, dir1, "commit", "-q", "-m", "symlink design")
	same(t, run(t, dir1).Findings, "DESIGN.md:1 design-ref")

	// 2. Symlinked target file + directory target.
	dir2 := repo(t, map[string]string{
		"DESIGN.md": "# Design\n\n![Sym](docs/design/references/sym.png)\n![Dir](docs/design/references)\n",
		"real.png":  "png",
	})
	refsDir := filepath.Join(dir2, "docs", "design", "references")
	if err := os.MkdirAll(refsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../real.png", filepath.Join(refsDir, "sym.png")); err != nil {
		t.Fatal(err)
	}
	git(t, dir2, "add", "-A")
	git(t, dir2, "commit", "-q", "-m", "symlink img")
	same(t, run(t, dir2).Findings, "DESIGN.md:3 design-ref", "DESIGN.md:4 design-ref")

	// 3. Intermediate directory symlink (docs/design/references -> real_refs).
	dir3 := repo(t, map[string]string{
		"DESIGN.md":          "# Design\n\n![ViaDirSym](docs/design/references/home.png)\n",
		"real_refs/home.png": "png",
	})
	if err := os.MkdirAll(filepath.Join(dir3, "docs", "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../real_refs", filepath.Join(dir3, "docs", "design", "references")); err != nil {
		t.Fatal(err)
	}
	git(t, dir3, "add", "-A")
	git(t, dir3, "commit", "-q", "-m", "intermediate dir symlink")
	same(t, run(t, dir3).Findings, "DESIGN.md:3 design-ref")
}

func testDesignRefOversizeNote(t *testing.T) {
	big := strings.Repeat("x", 500*1024+1)
	rep := run(t, repo(t, map[string]string{
		"DESIGN.md":                      "# Design\n\n![Big](docs/design/references/big.png)\n",
		"docs/design/references/big.png": big,
	}))
	same(t, rep.Findings)
	joined := strings.Join(rep.Notes, "\n")
	want := "design-ref-note: DESIGN.md:3: docs/design/references/big.png is 501 KiB (> 500 KiB target)"
	if !strings.Contains(joined, want) {
		t.Errorf("notes = %q, want %q", joined, want)
	}
}

func testDesignRefTrack1AndDocsRule(t *testing.T) {
	design := "---\ntitle: bad\n---\n\n# Design\n\nRun `fyr nosuchverb`.\n"
	rep := run(t, repo(t, map[string]string{"DESIGN.md": design}))
	same(t, rep.Findings, "DESIGN.md:1 docs-style", "DESIGN.md:7 verb")
}

func testDesignRefDedupAndSectionScope(t *testing.T) {
	big := strings.Repeat("x", 500*1024+1)
	design := strings.Join([]string{
		"# Design",
		"",
		"## Reference screenshots",
		"",
		"| Screen | Mode | File | Kind | What to match | Updated |",
		"| --- | --- | --- | --- | --- | --- |",
		"| ![Big](docs/design/references/big.png) | light | `docs/design/references/big.png` | baseline | Match | 2026-12-19 |",
		"",
		"## Other table",
		"",
		"| Col1 | Col2 | File |",
		"| --- | --- | --- |",
		"| a | b | docs/design/references/not-in-section.png |",
		"",
	}, "\n")
	rep := run(t, repo(t, map[string]string{
		"DESIGN.md":                      design,
		"docs/design/references/big.png": big,
	}))
	same(t, rep.Findings)
	count := 0
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, "design-ref-note:") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected 1 deduplicated design-ref-note, got %d: %v", count, rep.Notes)
	}
	t.Run("dot_slash_table_and_spaced_token_source", func(t *testing.T) {
		doc := strings.Join([]string{
			"# Design",
			"Token source: `src/my styles.css`",
			"## Reference screenshots",
			"| Screen | Mode | File | Kind | What to match | Updated |",
			"| --- | --- | --- | --- | --- | --- |",
			"| Home | light | `./docs/design/references/missing.png` | baseline | Match | 2026-12-19 |",
		}, "\n") + "\n"
		rep2 := run(t, repo(t, map[string]string{
			"DESIGN.md":         doc,
			"src/my styles.css": ":root{}\n",
		}))
		same(t, rep2.Findings, "DESIGN.md:6 design-ref")
	})
}
