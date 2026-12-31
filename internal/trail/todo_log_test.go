package trail

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHasHarnessTree(t *testing.T) {
	t.Parallel()

	t.Run("valid harness tree", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "context"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "context", "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if !HasHarnessTree(root) {
			t.Fatal("HasHarnessTree = false, want true")
		}
	})

	t.Run("missing context or skills", func(t *testing.T) {
		root := t.TempDir()
		if HasHarnessTree("") {
			t.Error("HasHarnessTree empty = true, want false")
		}
		if HasHarnessTree(root) {
			t.Error("HasHarnessTree bare dir = true, want false")
		}
		if err := os.MkdirAll(filepath.Join(root, "context"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "context", "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if HasHarnessTree(root) {
			t.Error("HasHarnessTree without skills = true, want false")
		}
		if err := os.WriteFile(filepath.Join(root, "skills"), []byte("not a dir"), 0o644); err != nil {
			t.Fatal(err)
		}
		if HasHarnessTree(root) {
			t.Error("HasHarnessTree with file skills = true, want false")
		}
	})

	t.Run("symlinks rejected", func(t *testing.T) {
		root := t.TempDir()
		ext := t.TempDir()
		if err := os.WriteFile(filepath.Join(ext, "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "context"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(ext, "AGENTS.md"), filepath.Join(root, "context", "AGENTS.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if HasHarnessTree(root) {
			t.Error("HasHarnessTree with symlinked AGENTS.md = true, want false")
		}

		// Regular AGENTS.md, symlinked skills dir.
		_ = os.Remove(filepath.Join(root, "context", "AGENTS.md"))
		if err := os.WriteFile(filepath.Join(root, "context", "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(root, "skills"))
		if err := os.Symlink(ext, filepath.Join(root, "skills")); err != nil {
			t.Fatal(err)
		}
		if HasHarnessTree(root) {
			t.Error("HasHarnessTree with symlinked skills = true, want false")
		}

		// Symlinked context directory pointing inside root.
		_ = os.RemoveAll(filepath.Join(root, "skills"))
		_ = os.MkdirAll(filepath.Join(root, "skills"), 0o755)
		_ = os.MkdirAll(filepath.Join(root, "real_ctx"), 0o755)
		_ = os.WriteFile(filepath.Join(root, "real_ctx", "AGENTS.md"), []byte("# AGENTS\n"), 0o644)
		_ = os.RemoveAll(filepath.Join(root, "context"))
		if err := os.Symlink("real_ctx", filepath.Join(root, "context")); err != nil {
			t.Fatal(err)
		}
		if HasHarnessTree(root) {
			t.Error("HasHarnessTree with symlinked context dir = true, want false")
		}
	})
}

func TestReplaceTodoProposalsBlock(t *testing.T) {
	t.Parallel()

	t.Run("missing TODO.md fails with ErrNotExist", func(t *testing.T) {
		root := t.TempDir()
		changed, err := ReplaceTodoProposalsBlock(root, nil)
		if changed || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("got (%v, %v), want (false, os.ErrNotExist)", changed, err)
		}
	})

	t.Run("symlink and non-regular TODO.md refuse fail-closed", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "elsewhere.md")
		const origTarget = "## Now\n\n- [ ] keep untouched\n"
		if err := os.WriteFile(target, []byte(origTarget), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		changed, err := ReplaceTodoProposalsBlock(root, []TodoProposalEntry{{Date: "2026-11-30", Summary: "x", ID: "PROPOSAL-1"}})
		if changed || !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("symlink TODO.md: got (%v, %v), want ErrStampSymlink", changed, err)
		}
		if b, _ := os.ReadFile(target); string(b) != origTarget {
			t.Fatalf("symlink target was modified: %q", string(b))
		}

		dirRoot := t.TempDir()
		if err := os.Mkdir(filepath.Join(dirRoot, "TODO.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		changed, err = ReplaceTodoProposalsBlock(dirRoot, nil)
		if changed || !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("dir TODO.md: got (%v, %v), want ErrStampNotRegular", changed, err)
		}
	})

	t.Run("missing markers with empty entries is no-op", func(t *testing.T) {
		root := t.TempDir()
		const orig = "# TODO\n\n## Now\n\n- [ ] Item\n"
		p := filepath.Join(root, "TODO.md")
		if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		changed, err := ReplaceTodoProposalsBlock(root, nil)
		if err != nil || changed {
			t.Fatalf("got (%v, %v), want (false, nil)", changed, err)
		}
		got, _ := os.ReadFile(p)
		if string(got) != orig {
			t.Fatalf("content changed:\ngot:\n%q\nwant:\n%q", string(got), orig)
		}
	})

	t.Run("missing markers append, sort, sanitize, update, idempotent, clear", func(t *testing.T) {
		root := t.TempDir()
		const prefix = "# TODO\n\n## Now\n\n- [ ] Keep  exact\tspacing\n\n## Next\n\n- Next phase\n\n## Backlog\n\n- 2026-11-29 — idea\n"
		p := filepath.Join(root, "TODO.md")
		if err := os.WriteFile(p, []byte(prefix), 0o644); err != nil {
			t.Fatal(err)
		}

		entries := []TodoProposalEntry{
			{Date: "2026-11-28", Target: "", Kind: "", Summary: "older\nline\x1b[31m  item", ID: "PROPOSAL-1"},
			{Date: "2026-11-30", Target: "harness", Kind: "skill", Summary: "newer second", ID: "PROPOSAL-2"},
			{Date: "2026-11-30", Target: "project", Kind: "rule", Summary: "newer first", ID: "PROPOSAL-3"},
		}
		changed, err := ReplaceTodoProposalsBlock(root, entries)
		if err != nil || !changed {
			t.Fatalf("append: got (%v, %v), want (true, nil)", changed, err)
		}
		gotBytes, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		want := prefix + "\n" + TodoProposalsHeading + "\n\n" + TodoProposalsStart + "\n" +
			"- 2026-11-30 · [project/rule] newer first (`PROPOSAL-3`)\n" +
			"- 2026-11-30 · [harness/skill] newer second (`PROPOSAL-2`)\n" +
			"- 2026-11-28 · [project/proposal] older line[31m item (`PROPOSAL-1`)\n" +
			TodoProposalsEnd + "\n"
		if got != want {
			t.Fatalf("after append:\ngot:\n%s\nwant:\n%s", got, want)
		}
		if !strings.HasPrefix(got, prefix) {
			t.Fatal("prefix outside block was not preserved byte-for-byte")
		}

		// Repeat in different input order -> unchanged.
		changed, err = ReplaceTodoProposalsBlock(root, []TodoProposalEntry{entries[2], entries[0], entries[1]})
		if err != nil || changed {
			t.Fatalf("idempotent repeat: got (%v, %v), want (false, nil)", changed, err)
		}

		// Add trailing custom section after end marker and ensure it stays byte-exact on update and clear.
		const suffix = "\n## Custom Footer\n\nKeep me  byte-exact!\n"
		if err := os.WriteFile(p, []byte(got+suffix), 0o644); err != nil {
			t.Fatal(err)
		}
		changed, err = ReplaceTodoProposalsBlock(root, []TodoProposalEntry{
			{Date: "2026-11-30", Target: "project", Kind: "rule", Summary: "only one", ID: "PROPOSAL-9"},
		})
		if err != nil || !changed {
			t.Fatalf("update with footer: got (%v, %v), want (true, nil)", changed, err)
		}
		got2Bytes, _ := os.ReadFile(p)
		got2 := string(got2Bytes)
		want2 := prefix + "\n" + TodoProposalsHeading + "\n\n" + TodoProposalsStart + "\n" +
			"- 2026-11-30 · [project/rule] only one (`PROPOSAL-9`)\n" +
			TodoProposalsEnd + "\n" + suffix
		if got2 != want2 {
			t.Fatalf("after update:\ngot:\n%q\nwant:\n%q", got2, want2)
		}

		// Clear entries -> empty fenced block, idempotent second clear.
		changed, err = ReplaceTodoProposalsBlock(root, nil)
		if err != nil || !changed {
			t.Fatalf("clear: got (%v, %v), want (true, nil)", changed, err)
		}
		got3Bytes, _ := os.ReadFile(p)
		want3 := prefix + "\n" + TodoProposalsHeading + "\n\n" + TodoProposalsStart + "\n" + TodoProposalsEnd + "\n" + suffix
		if string(got3Bytes) != want3 {
			t.Fatalf("after clear:\ngot:\n%q\nwant:\n%q", string(got3Bytes), want3)
		}
		changed, err = ReplaceTodoProposalsBlock(root, nil)
		if err != nil || changed {
			t.Fatalf("second clear: got (%v, %v), want (false, nil)", changed, err)
		}
	})

	t.Run("missing trailing newline handled cleanly", func(t *testing.T) {
		root := t.TempDir()
		p := filepath.Join(root, "TODO.md")
		if err := os.WriteFile(p, []byte("## Now\n\n- [ ] task"), 0o644); err != nil {
			t.Fatal(err)
		}
		changed, err := ReplaceTodoProposalsBlock(root, []TodoProposalEntry{
			{Date: "2026-11-30", Target: "project", Kind: "rule", Summary: "add rule", ID: "PROPOSAL-1"},
		})
		if err != nil || !changed {
			t.Fatalf("got (%v, %v)", changed, err)
		}
		got, _ := os.ReadFile(p)
		want := "## Now\n\n- [ ] task\n\n## Auto / Proposals\n\n" + TodoProposalsStart + "\n- 2026-11-30 · [project/rule] add rule (`PROPOSAL-1`)\n" + TodoProposalsEnd + "\n"
		if string(got) != want {
			t.Fatalf("got:\n%q\nwant:\n%q", string(got), want)
		}
	})

	t.Run("malformed markers return error without writing", func(t *testing.T) {
		cases := map[string]string{
			"start only":      "# TODO\n\n" + TodoProposalsStart + "\n- x\n",
			"end only":        "# TODO\n\n" + TodoProposalsEnd + "\n",
			"reversed":        "# TODO\n\n" + TodoProposalsEnd + "\n" + TodoProposalsStart + "\n",
			"duplicate start": "# TODO\n" + TodoProposalsStart + "\n" + TodoProposalsStart + "\n" + TodoProposalsEnd + "\n",
			"duplicate end":   "# TODO\n" + TodoProposalsStart + "\n" + TodoProposalsEnd + "\n" + TodoProposalsEnd + "\n",
		}
		for name, body := range cases {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				p := filepath.Join(root, "TODO.md")
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
				changed, err := ReplaceTodoProposalsBlock(root, []TodoProposalEntry{{Date: "2026-11-30", Summary: "s", ID: "PROPOSAL-1"}})
				if err == nil || changed {
					t.Fatalf("got (%v, %v), want (false, error)", changed, err)
				}
				got, _ := os.ReadFile(p)
				if string(got) != body {
					t.Fatalf("file modified on error")
				}
			})
		}
	})
}

func TestNormalizeProposalTokensAndSimilarity(t *testing.T) {
	t.Parallel()

	prefixes := []string{
		"Dream, harness — ",
		"Dream, harness - ",
		"Dream, project — ",
		"Dream, project - ",
		"Auto, harness — ",
		"Auto, harness - ",
		"Auto, project — ",
		"Auto, project - ",
	}
	wantPrefix := []string{"check", "class", "enforce", "rule", "vet"}
	for _, pref := range prefixes {
		got := NormalizeProposalTokens(pref + "Enforce go-vet/checks for 2026 rules class")
		if !slices.Equal(got, wantPrefix) {
			t.Errorf("prefix %q -> %v, want %v", pref, got, wantPrefix)
		}
	}

	got := NormalizeProposalTokens("Dream, harness — Enforce go-vet/checks for 2026 rules, [class] (cars) and tests")
	want := []string{"cars", "check", "class", "enforce", "rule", "test", "vet"}
	if !slices.Equal(got, want) {
		t.Fatalf("NormalizeProposalTokens = %v, want %v", got, want)
	}

	// < 3 tokens on min side: exact equality -> 1.0, otherwise 0.0.
	if s := ProposalSimilarity("alpha beta", "Dream, project — beta alpha"); s != 1.0 {
		t.Errorf("short equal similarity = %v, want 1.0", s)
	}
	if s := ProposalSimilarity("alpha beta", "alpha beta gamma"); s != 0.0 {
		t.Errorf("short subset similarity = %v, want 0.0", s)
	}

	// >= 3 tokens: overlap coefficient.
	if s := ProposalSimilarity("Dream, harness — enforce vet checks before commit", "Auto, harness - enforce vet checks before commit now"); s != 1.0 {
		t.Errorf("subset overlap = %v, want 1.0", s)
	}
	// {alpha, beta, gamma, delta} vs {alpha, beta, gamma, epsilon} -> 3 / 4 = 0.75
	if s := ProposalSimilarity("alpha beta gamma delta", "alpha beta gamma epsilon"); s != 0.75 {
		t.Errorf("overlap 3/4 = %v, want 0.75", s)
	}
	if s := ProposalSimilarity("alpha beta gamma", "delta epsilon zeta"); s != 0.0 {
		t.Errorf("disjoint = %v, want 0.0", s)
	}
}

func TestValidateTodoAndDreamFiles(t *testing.T) {
	t.Parallel()

	t.Run("invalid root rejected", func(t *testing.T) {
		if err := ValidateTodoAndDreamFiles(""); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("empty root err = %v, want os.ErrInvalid", err)
		}
		if err := ValidateTodoAndDreamFiles("   "); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("whitespace root err = %v, want os.ErrInvalid", err)
		}
		if err := ValidateTodoAndDreamFiles(filepath.Join(t.TempDir(), "missing")); err == nil {
			t.Fatal("nonexistent root: got nil, want error")
		}
	})

	t.Run("single present valid TODO or DREAM passes", func(t *testing.T) {
		todoOnly := t.TempDir()
		if err := os.WriteFile(filepath.Join(todoOnly, "TODO.md"), []byte("# TODO\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(todoOnly); err != nil {
			t.Fatalf("TODO.md only: %v", err)
		}
		dreamOnly := t.TempDir()
		if err := os.WriteFile(filepath.Join(dreamOnly, "DREAM.md"), []byte(DreamProposalsHeader), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(dreamOnly); err != nil {
			t.Fatalf("DREAM.md only: %v", err)
		}
	})

	t.Run("missing or valid TODO and DREAM pass and ignore LOG.md", func(t *testing.T) {
		root := t.TempDir()
		if err := ValidateTodoAndDreamFiles(root); err != nil {
			t.Fatalf("both absent: %v", err)
		}
		todoBody := "# TODO\n\n" + TodoProposalsStart + "\n" + TodoProposalsEnd + "\n"
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte(todoBody), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "DREAM.md"), []byte(DreamProposalsHeader), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(root); err != nil {
			t.Fatalf("valid files without LOG.md: %v", err)
		}
		// Symlinked LOG.md must be ignored.
		ext := filepath.Join(t.TempDir(), "ext-log.md")
		if err := os.WriteFile(ext, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ext, filepath.Join(root, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(root); err != nil {
			t.Fatalf("symlinked LOG.md should be ignored, got: %v", err)
		}
		// Directory LOG.md must be ignored.
		_ = os.Remove(filepath.Join(root, "LOG.md"))
		if err := os.Mkdir(filepath.Join(root, "LOG.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(root); err != nil {
			t.Fatalf("directory LOG.md should be ignored, got: %v", err)
		}
		// Corrupt/binary LOG.md must be ignored.
		_ = os.RemoveAll(filepath.Join(root, "LOG.md"))
		if err := os.WriteFile(filepath.Join(root, "LOG.md"), []byte{0xff, 0x00, 0xfe}, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(root); err != nil {
			t.Fatalf("corrupt LOG.md should be ignored, got: %v", err)
		}
	})

	t.Run("must-fail on symlink, non-regular, or bad markers in TODO or DREAM", func(t *testing.T) {
		for _, target := range []string{"TODO.md", "DREAM.md"} {
			t.Run(target+"-symlink", func(t *testing.T) {
				root := t.TempDir()
				ext := filepath.Join(t.TempDir(), "ext.md")
				if err := os.WriteFile(ext, []byte("# x\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(ext, filepath.Join(root, target)); err != nil {
					t.Fatal(err)
				}
				if err := ValidateTodoAndDreamFiles(root); !errors.Is(err, ErrStampSymlink) {
					t.Fatalf("symlink %s err = %v, want ErrStampSymlink", target, err)
				}
			})
			t.Run(target+"-dir", func(t *testing.T) {
				root := t.TempDir()
				if err := os.Mkdir(filepath.Join(root, target), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := ValidateTodoAndDreamFiles(root); !errors.Is(err, ErrStampNotRegular) {
					t.Fatalf("dir %s err = %v, want ErrStampNotRegular", target, err)
				}
			})
			t.Run(target+"-bad-markers", func(t *testing.T) {
				root := t.TempDir()
				if err := os.WriteFile(filepath.Join(root, target), []byte("# bad\n"+TodoProposalsStart+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := ValidateTodoAndDreamFiles(root); err == nil {
					t.Fatalf("malformed markers in %s: got nil, want error", target)
				}
			})
		}
	})
}

func TestTodoLogSanitizeStripsHTMLCommentTokens(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
	}{
		{"unclosed", "Fix <!-- unclosed comment in title"},
		{"closed", "Keep <!-- middle --> text"},
		{"bidi-split", "Split <!\u200e-- marker and --\u200f> end"},
		{"nested", "Nested <!<!--inner-->--> text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := todoLogSanitizeLine(tc.in)
			if strings.Contains(got, "<!--") || strings.Contains(got, "-->") {
				t.Fatalf("todoLogSanitizeLine(%q) retained comment token: %q", tc.in, got)
			}
		})
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := ReplaceTodoProposalsBlock(root, []TodoProposalEntry{{
		Date:    "2026-11-30",
		Target:  "project",
		Kind:    "rule",
		Summary: "Watch <!<!--nested--> unclosed <!-- comment",
		ID:      "PROPOSAL-2026-11-30-1200-html",
	}})
	if err != nil || !changed {
		t.Fatalf("ReplaceTodoProposalsBlock: changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "TODO.md"))
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "PROPOSAL-2026-11-30-1200-html") {
			if strings.Contains(line, "<!--") || strings.Contains(line, "-->") {
				t.Fatalf("rendered proposal row contains HTML comment tokens: %q", line)
			}
		}
	}
}

func TestTodoLogSanitizeStripsZeroWidthChars(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"zwsp", "alpha\u200bbeta", "alphabeta"},
		{"zwnj", "alpha\u200cbeta", "alphabeta"},
		{"zwj", "alpha\u200dbeta", "alphabeta"},
		{"bom-feff", "\ufeffalpha\ufeffbeta", "alphabeta"},
		{"zwsp-split-open", "Keep <!\u200b-- hidden", "Keep hidden"},
		{"zwsp-split-close", "Keep -\u200b-> end", "Keep end"},
		{"zwnj-zwj-split-pair", "Keep <!\u200c-- mid -\u200d-> tail", "Keep mid tail"},
		{"bom-split-pair", "Keep <!\ufeff-- mid -\ufeff-> end", "Keep mid end"},
		{"mixed-zw-split", "Keep <!\u200b\u200c-\u200d- mid -\ufeff-\u200b> tail", "Keep mid tail"},
		{"nested-zw-markers", "Keep <!--\u200b<!--mid-\u200c->-\u200d-> tail", "Keep mid tail"},
		{"word-joiner-and-soft-hyphen", "Keep\u2060 soft\u00ad joiner", "Keep soft joiner"},
		{"unicode-tag-smuggling", "Keep \U000e0041\U000e0042hidden tag", "Keep hidden tag"},
		{"benign-unicode", "Keep café — 日本語 42", "Keep café — 日本語 42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := todoLogSanitizeLine(tc.in)
			if got != tc.want {
				t.Fatalf("todoLogSanitizeLine(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if strings.ContainsAny(got, "\u200b\u200c\u200d\ufeff\u2060\u00ad\U000e0041") || strings.Contains(got, "<!--") || strings.Contains(got, "-->") {
				t.Fatalf("todoLogSanitizeLine(%q) retained forbidden token: %q", tc.in, got)
			}
		})
	}
}

func TestDreamProposalRowClampAndBacktickID(t *testing.T) {
	t.Parallel()

	t.Run("todoLogClampSummary_cases", func(t *testing.T) {
		if MaxProposalSummaryRunes != 80 {
			t.Fatalf("MaxProposalSummaryRunes = %d, want 80", MaxProposalSummaryRunes)
		}
		exact80 := strings.Repeat("a", 80)
		over80Words := strings.Repeat("word ", 20) // 100 runes, 99 after TrimSpace
		continuous90 := strings.Repeat("x", 90)
		multiByteOver := strings.Repeat("日本語テスト ", 15) // > 80 runes with spaces
		multiByteToken := strings.Repeat("α", 95)      // 95 multibyte runes without spaces

		cases := []struct {
			name     string
			in       string
			maxRunes int
			want     string
		}{
			{"ascii_under_80", "short ascii summary", MaxProposalSummaryRunes, "short ascii summary"},
			{"ascii_at_80", exact80, MaxProposalSummaryRunes, exact80},
			{"ascii_over_80_word_boundary", over80Words, MaxProposalSummaryRunes, strings.TrimSpace(strings.Repeat("word ", 16)) + "…"},
			{"word_boundary_at_limit_index", "a " + strings.Repeat("b", 77) + " more", MaxProposalSummaryRunes, "a " + strings.Repeat("b", 77) + "…"},
			{"max_runes_one_over", "hello", 1, "…"},
			{"max_runes_one_at", "a", 1, "a"},
			{"max_runes_zero_passthrough", "  keep untouched  ", 0, "keep untouched"},
			{"leading_trailing_spaces", "   trimmed summary   ", MaxProposalSummaryRunes, "trimmed summary"},
			{"multibyte_utf8_word_boundary", multiByteOver, MaxProposalSummaryRunes, strings.TrimSpace(strings.Repeat("日本語テスト ", 11)) + "…"},
			{"multibyte_utf8_continuous", multiByteToken, MaxProposalSummaryRunes, strings.Repeat("α", 79) + "…"},
			{"single_continuous_overlong_token", continuous90, MaxProposalSummaryRunes, strings.Repeat("x", 79) + "…"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := todoLogClampSummary(tc.in, tc.maxRunes)
				if !utf8.ValidString(got) {
					t.Fatalf("todoLogClampSummary(%q, %d) produced invalid UTF-8: %q", tc.in, tc.maxRunes, got)
				}
				if tc.maxRunes > 0 && utf8.RuneCountInString(got) > tc.maxRunes {
					t.Fatalf("todoLogClampSummary(%q, %d) rune count = %d > %d: %q", tc.in, tc.maxRunes, utf8.RuneCountInString(got), tc.maxRunes, got)
				}
				if got != tc.want {
					t.Fatalf("todoLogClampSummary(%q, %d) = %q (%d runes), want %q (%d runes)",
						tc.in, tc.maxRunes, got, utf8.RuneCountInString(got), tc.want, utf8.RuneCountInString(tc.want))
				}
			})
		}
	})

	t.Run("todoLogFormatProposalRow_clamp_sanitize_and_backtick_id", func(t *testing.T) {
		longSummary := "Inline subagent send_message findings and filter thinking blocks in SessionDigest extraction pipeline with extra words"
		cases := []struct {
			name    string
			entry   TodoProposalEntry
			wantRow string
		}{
			{
				name: "backticked_id_and_clamped_summary",
				entry: TodoProposalEntry{
					Date:    "2026-12-30",
					Target:  "harness",
					Kind:    "proposal",
					Summary: longSummary,
					ID:      "PROPOSAL-2026-12-30-1200-short",
				},
				wantRow: "- 2026-12-30 · [harness/proposal] Inline subagent send_message findings and filter thinking blocks in… (`PROPOSAL-2026-12-30-1200-short`)",
			},
			{
				name: "html_comment_and_control_chars_stripped",
				entry: TodoProposalEntry{
					Date:    "2026-12-30",
					Target:  "project",
					Kind:    "rule",
					Summary: "Keep <!-- hidden -->\x00\u200b clean\nline",
					ID:      "PROPOSAL-1",
				},
				wantRow: "- 2026-12-30 · [project/rule] Keep hidden clean line (`PROPOSAL-1`)",
			},
			{
				name: "backtick_stripped_from_id",
				entry: TodoProposalEntry{
					Date:    "2026-12-30",
					Target:  "project",
					Kind:    "rule",
					Summary: "strip ticks",
					ID:      "PROPOSAL-`2026`-`01`",
				},
				wantRow: "- 2026-12-30 · [project/rule] strip ticks (`PROPOSAL-2026-01`)",
			},
			{
				name: "empty_id_fallback_dash",
				entry: TodoProposalEntry{
					Date:    "2026-12-30",
					Target:  "project",
					Kind:    "rule",
					Summary: "missing id",
					ID:      "",
				},
				wantRow: "- 2026-12-30 · [project/rule] missing id (`-`)",
			},
			{
				name: "only_backticks_id_fallback_dash",
				entry: TodoProposalEntry{
					Date:    "2026-12-30",
					Target:  "project",
					Kind:    "rule",
					Summary: "backticks only id",
					ID:      "  ``` \u200b ` ",
				},
				wantRow: "- 2026-12-30 · [project/rule] backticks only id (`-`)",
			},
			{
				name: "backtick_split_html_comment_in_id_stripped",
				entry: TodoProposalEntry{
					Date:    "2026-12-30",
					Target:  "project",
					Kind:    "rule",
					Summary: "id comment guard",
					ID:      "<!`--PROPOSAL-9--`>",
				},
				wantRow: "- 2026-12-30 · [project/rule] id comment guard (`PROPOSAL-9`)",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := todoLogFormatProposalRow(tc.entry)
				if strings.Contains(got, "<!--") || strings.Contains(got, "-->") || strings.Contains(got, "(``)") {
					t.Fatalf("todoLogFormatProposalRow emitted forbidden token: %q", got)
				}
				if got != tc.wantRow {
					t.Fatalf("todoLogFormatProposalRow =\n%q\nwant:\n%q", got, tc.wantRow)
				}
			})
		}
	})
}
