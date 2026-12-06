package trail

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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
