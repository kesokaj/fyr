package trail

import (
	"errors"
	"fmt"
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
			"- 2026-11-30 · [project/rule] newer first (PROPOSAL-3)\n" +
			"- 2026-11-30 · [harness/skill] newer second (PROPOSAL-2)\n" +
			"- 2026-11-28 · [project/proposal] older line[31m item (PROPOSAL-1)\n" +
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
			"- 2026-11-30 · [project/rule] only one (PROPOSAL-9)\n" +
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
		want := "## Now\n\n- [ ] task\n\n## Auto / Proposals\n\n" + TodoProposalsStart + "\n- 2026-11-30 · [project/rule] add rule (PROPOSAL-1)\n" + TodoProposalsEnd + "\n"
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

func TestPrependLogEntry(t *testing.T) {
	t.Parallel()

	t.Run("validates ID and Date", func(t *testing.T) {
		root := t.TempDir()
		for _, bad := range []LogEntry{
			{Date: "", ID: "H-1", Summary: "x"},
			{Date: "2026-11-30", ID: "", Summary: "x"},
			{Date: "not-a-date", ID: "H-1", Summary: "x"},
		} {
			if changed, err := PrependLogEntry(root, bad); err == nil || changed {
				t.Errorf("PrependLogEntry(%+v) = (%v, %v), want (false, err)", bad, changed, err)
			}
		}
	})

	t.Run("symlink and non-regular LOG.md refuse fail-closed", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "elsewhere.md")
		if err := os.WriteFile(target, []byte("untouched"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		changed, err := PrependLogEntry(root, LogEntry{Date: "2026-11-30", Time: "12:00", Tag: "close", Summary: "x", ID: "HANDOFF-1"})
		if changed || !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("symlink LOG.md: got (%v, %v), want ErrStampSymlink", changed, err)
		}
		if b, _ := os.ReadFile(target); string(b) != "untouched" {
			t.Fatalf("symlink target modified: %q", string(b))
		}

		dirRoot := t.TempDir()
		if err := os.Mkdir(filepath.Join(dirRoot, "LOG.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		changed, err = PrependLogEntry(dirRoot, LogEntry{Date: "2026-11-30", ID: "HANDOFF-1", Summary: "x"})
		if changed || !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("dir LOG.md: got (%v, %v), want ErrStampNotRegular", changed, err)
		}
	})

	t.Run("create, prepend same day, reverse-chronological dates, dedup", func(t *testing.T) {
		root := t.TempDir()
		p := filepath.Join(root, "LOG.md")

		// 1. Create new LOG.md with 2026-11-28.
		changed, err := PrependLogEntry(root, LogEntry{Date: "2026-11-28", Time: "09:15", Tag: "close", Summary: "first\nentry", ID: "HANDOFF-1"})
		if err != nil || !changed {
			t.Fatalf("create: (%v, %v)", changed, err)
		}
		// Duplicate ID -> false, nil.
		changed, err = PrependLogEntry(root, LogEntry{Date: "2026-11-28", Time: "09:20", Tag: "close", Summary: "dup", ID: "HANDOFF-1"})
		if err != nil || changed {
			t.Fatalf("dedup: (%v, %v), want (false, nil)", changed, err)
		}

		// 2. Newer date 2026-11-30 -> inserted above 2026-11-28.
		changed, err = PrependLogEntry(root, LogEntry{Date: "2026-11-30", Time: "18:00", Tag: "dream", Summary: "newest", ID: "PROPOSAL-2"})
		if err != nil || !changed {
			t.Fatalf("newer date: (%v, %v)", changed, err)
		}

		// 3. Same date 2026-11-30 -> prepended at top of 2026-11-30 section.
		changed, err = PrependLogEntry(root, LogEntry{Date: "2026-11-30", Time: "19:05", Tag: "auto", Summary: "same day top", ID: "CHANGE-3"})
		if err != nil || !changed {
			t.Fatalf("same date prepend: (%v, %v)", changed, err)
		}

		// 4. Middle date 2026-11-29 -> inserted between 2026-11-30 and 2026-11-28.
		changed, err = PrependLogEntry(root, LogEntry{Date: "2026-11-29", Summary: "middle default time/tag", ID: "BUG-4"})
		if err != nil || !changed {
			t.Fatalf("middle date: (%v, %v)", changed, err)
		}

		// 5. Older date 2026-11-25 -> appended below 2026-11-28.
		changed, err = PrependLogEntry(root, LogEntry{Date: "2026-11-25", Time: "08:00", Tag: "close", Summary: "oldest", ID: "HANDOFF-0"})
		if err != nil || !changed {
			t.Fatalf("older date: (%v, %v)", changed, err)
		}

		gotBytes, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		want := "# LOG\n\n" +
			"<!-- Reverse-chronological activity ledger managed deterministically by fyr. -->\n\n" +
			"## 2026-11-30\n\n" +
			"- 19:05 · [auto] same day top (CHANGE-3)\n" +
			"- 18:00 · [dream] newest (PROPOSAL-2)\n\n" +
			"## 2026-11-29\n\n" +
			"- 00:00 · [log] middle default time/tag (BUG-4)\n\n" +
			"## 2026-11-28\n\n" +
			"- 09:15 · [close] first entry (HANDOFF-1)\n\n" +
			"## 2026-11-25\n\n" +
			"- 08:00 · [close] oldest (HANDOFF-0)\n"
		if got != want {
			t.Fatalf("LOG.md mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("240-rune clamp preserves UTF-8 and trailing ID", func(t *testing.T) {
		root := t.TempDir()
		longSummary := strings.Repeat("é中a", 120) // 360 runes
		id := "PROPOSAL-2026-11-30-1200-very-long-id-suffix"
		changed, err := PrependLogEntry(root, LogEntry{
			Date:    "2026-11-30",
			Time:    "12:34",
			Tag:     "dream",
			Summary: longSummary,
			ID:      id,
		})
		if err != nil || !changed {
			t.Fatalf("got (%v, %v)", changed, err)
		}
		gotBytes, _ := os.ReadFile(filepath.Join(root, "LOG.md"))
		got := string(gotBytes)
		if !utf8.ValidString(got) {
			t.Fatal("LOG.md is not valid UTF-8")
		}
		var bullet string
		for _, ln := range strings.Split(got, "\n") {
			if strings.HasPrefix(ln, "- 12:34") {
				bullet = ln
			}
		}
		if bullet == "" {
			t.Fatalf("missing bullet line in:\n%s", got)
		}
		if n := utf8.RuneCountInString(bullet); n > MaxLogEntryRunes {
			t.Errorf("bullet rune length = %d, want <= %d: %q", n, MaxLogEntryRunes, bullet)
		}
		if !strings.HasSuffix(bullet, " ("+id+")") {
			t.Errorf("bullet lost trailing ID suffix: %q", bullet)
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

func TestValidateTodoAndLogFiles(t *testing.T) {
	t.Parallel()

	t.Run("missing-or-valid-files-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := ValidateTodoAndLogFiles(root); err != nil {
			t.Fatalf("missing TODO.md: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n\n<!-- fyr:auto-proposals:start -->\n<!-- fyr:auto-proposals:end -->\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndLogFiles(root); err != nil {
			t.Fatalf("valid TODO.md without LOG.md: %v", err)
		}
	})

	t.Run("symlink-and-bad-markers-refuse", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n\n<!-- fyr:auto-proposals:start -->\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndLogFiles(root); err == nil {
			t.Fatal("expected error for unmatched markers")
		}
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "log.md")
		if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndLogFiles(root); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("symlink LOG.md err = %v, want ErrStampSymlink", err)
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

func TestReplaceTodoProposalsBlockCap(t *testing.T) {
	t.Parallel()

	extractBlockLines := func(t *testing.T, body string) []string {
		t.Helper()
		_, afterStart, ok := strings.Cut(body, TodoProposalsStart+"\n")
		if !ok {
			t.Fatalf("missing start marker in:\n%s", body)
		}
		inside, _, ok := strings.Cut(afterStart, "\n"+TodoProposalsEnd)
		if !ok {
			t.Fatalf("missing end marker in:\n%s", body)
		}
		if inside == "" {
			return nil
		}
		return strings.Split(inside, "\n")
	}

	t.Run("20 entries renders all without overflow footer", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var entries []TodoProposalEntry
		for i := 1; i <= 20; i++ {
			idx := 21 - i // shuffled order
			entries = append(entries, TodoProposalEntry{
				Date:    fmt.Sprintf("2026-11-%02d", idx),
				Target:  "project",
				Kind:    "rule",
				Summary: fmt.Sprintf("item %02d", idx),
				ID:      fmt.Sprintf("PROPOSAL-2026-11-%02d-0001-p%02d", idx, idx),
			})
		}
		changed, err := ReplaceTodoProposalsBlock(root, entries)
		if err != nil || !changed {
			t.Fatalf("ReplaceTodoProposalsBlock(20) = (%v, %v), want (true, nil)", changed, err)
		}
		b, err := os.ReadFile(filepath.Join(root, "TODO.md"))
		if err != nil {
			t.Fatal(err)
		}
		lines := extractBlockLines(t, string(b))
		if len(lines) != 20 {
			t.Fatalf("line count = %d, want 20:\n%s", len(lines), string(b))
		}
		if strings.Contains(string(b), "omitted") {
			t.Fatalf("unexpected overflow footer for 20 entries:\n%s", string(b))
		}
		if !strings.Contains(lines[0], "PROPOSAL-2026-11-20-0001-p20") || !strings.Contains(lines[19], "PROPOSAL-2026-11-01-0001-p01") {
			t.Fatalf("unexpected sort bounds: first=%q last=%q", lines[0], lines[19])
		}
	})

	t.Run("25 entries caps at 20 in Date DESC ID DESC Summary ASC order with 1 footer", func(t *testing.T) {
		root := t.TempDir()
		p := filepath.Join(root, "TODO.md")
		if err := os.WriteFile(p, []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Build 25 entries in scrambled order including tie-breakers on Date and ID.
		entries := []TodoProposalEntry{
			{Date: "2026-11-01", Target: "project", Kind: "rule", Summary: "drop 5", ID: "PROPOSAL-2026-11-01-0001-old01"},
			{Date: "2026-11-02", Target: "project", Kind: "rule", Summary: "drop 4", ID: "PROPOSAL-2026-11-02-0001-old02"},
			{Date: "2026-11-03", Target: "project", Kind: "rule", Summary: "drop 3", ID: "PROPOSAL-2026-11-03-0001-old03"},
			{Date: "2026-11-04", Target: "project", Kind: "rule", Summary: "drop 2", ID: "PROPOSAL-2026-11-04-0001-old04"},
			{Date: "2026-11-05", Target: "project", Kind: "rule", Summary: "drop 1", ID: "PROPOSAL-2026-11-05-0001-old05"},
			{Date: "2026-11-25", Target: "project", Kind: "rule", Summary: "zebra summary", ID: "PROPOSAL-2026-11-25-0001-tie"},
			{Date: "2026-11-25", Target: "project", Kind: "rule", Summary: "alpha summary", ID: "PROPOSAL-2026-11-25-0001-tie"},
		}
		for i := 1; i <= 18; i++ {
			entries = append(entries, TodoProposalEntry{
				Date:    "2026-11-20",
				Target:  "harness",
				Kind:    "skill",
				Summary: fmt.Sprintf("mid %02d", i),
				ID:      fmt.Sprintf("PROPOSAL-2026-11-20-0001-m%02d", i),
			})
		}
		origOrder := slices.Clone(entries)

		changed, err := ReplaceTodoProposalsBlock(root, entries)
		if err != nil || !changed {
			t.Fatalf("ReplaceTodoProposalsBlock(25) = (%v, %v), want (true, nil)", changed, err)
		}
		if !slices.Equal(entries, origOrder) {
			t.Fatal("ReplaceTodoProposalsBlock mutated caller slice")
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		lines := extractBlockLines(t, text)
		if len(lines) != MaxTodoProposals+1 {
			t.Fatalf("block lines = %d, want %d:\n%s", len(lines), MaxTodoProposals+1, text)
		}
		// Top 2: alpha before zebra on identical Date+ID (Summary ASC).
		if !strings.Contains(lines[0], "alpha summary (PROPOSAL-2026-11-25-0001-tie)") {
			t.Errorf("line[0] = %q, want alpha summary first", lines[0])
		}
		if !strings.Contains(lines[1], "zebra summary (PROPOSAL-2026-11-25-0001-tie)") {
			t.Errorf("line[1] = %q, want zebra summary second", lines[1])
		}
		// Lines 2..19: ID DESC from m18 down to m01.
		if !strings.Contains(lines[2], "(PROPOSAL-2026-11-20-0001-m18)") || !strings.Contains(lines[19], "(PROPOSAL-2026-11-20-0001-m01)") {
			t.Errorf("mid bounds: line[2]=%q line[19]=%q", lines[2], lines[19])
		}
		wantFooter := "- … +5 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)"
		if lines[20] != wantFooter {
			t.Fatalf("footer = %q, want %q", lines[20], wantFooter)
		}
		if strings.Contains(lines[20], "PROPOSAL-") {
			t.Fatalf("overflow footer must not contain PROPOSAL- token: %q", lines[20])
		}
		for _, droppedID := range []string{"old01", "old02", "old03", "old04", "old05"} {
			if strings.Contains(text, droppedID) {
				t.Errorf("omitted entry %q leaked into TODO.md", droppedID)
			}
		}

		// Repeat call is idempotent.
		changed, err = ReplaceTodoProposalsBlock(root, entries)
		if err != nil || changed {
			t.Fatalf("repeat ReplaceTodoProposalsBlock = (%v, %v), want (false, nil)", changed, err)
		}

		// Limit <= 0 returns all sorted entries with omitted == 0.
		all, omitted := SortAndCapTodoProposalEntries(entries, 0)
		if omitted != 0 || len(all) != 25 {
			t.Fatalf("SortAndCapTodoProposalEntries(0) = (%d, %d), want (25, 0)", len(all), omitted)
		}
		shown21, omitted21 := SortAndCapTodoProposalEntries(entries[:21], MaxTodoProposals)
		if len(shown21) != 20 || omitted21 != 1 {
			t.Fatalf("SortAndCapTodoProposalEntries(21) = (%d, %d), want (20, 1)", len(shown21), omitted21)
		}
	})
}

func TestNormalizeProposalFilePath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"whitespace_only", "  \t\r\n ", ""},
		{"quotes_and_backticks_only", "`'\"  \"'`", ""},
		{"single_backticked", "`skills/golang/SKILL.md`", "skills/golang/skill.md"},
		{"backslashes_and_slashes", "  .\\Skills//Golang///SKILL.md/  ", "skills/golang/skill.md"},
		{"leading_dot_slash_chain", "././rules/./Go-Review.md/", "rules/go-review.md"},
		{"multi_comma_sorted_deduped", "'workflows/z.py', \"./WORKFLOWS/a.py/\", `workflows\\z.py/`", "workflows/a.py,workflows/z.py"},
		{"wrapped_comma_list", "\"skills/b.md, skills/a.md\"", "skills/a.md,skills/b.md"},
		{"drops_all_generic_roots", " , . , ./ , '/' , skills , ./skills/ , RULES , workflows/ , agents , commands ", ""},
		{"drops_generic_keeps_concrete", "skills, ./rules/go-review.md, agents/, .", "rules/go-review.md"},
		{"keeps_subpath_of_generic_root", "skills/golang/", "skills/golang"},
		{"rejects_parent_traversal", "../etc/passwd", ""},
		{"rejects_nested_parent_traversal", "skills/../../x", ""},
		{"rejects_collapsing_parent_traversal", "skills/../x", ""},
		{"rejects_dotdot_only", "..", ""},
		{"rejects_unix_absolute", "/etc/passwd", ""},
		{"rejects_backslash_absolute", `\etc\passwd`, ""},
		{"rejects_windows_drive_path", `C:\foo\bar`, ""},
		{"rejects_windows_drive_only_and_dot_slash_drive", "c:, c:/foo/bar, ./c:/foo/bar", ""},
		{"mixed_traversal_and_valid", "../bad, skills/golang/SKILL.md", "skills/golang/skill.md"},
		{"keeps_double_dot_inside_filename", "docs/v1..v2.md", "docs/v1..v2.md"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeProposalFilePath(tc.in); got != tc.want {
				t.Errorf("NormalizeProposalFilePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
