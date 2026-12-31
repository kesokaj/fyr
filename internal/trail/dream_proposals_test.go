package trail

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceDreamProposalsBlock(t *testing.T) {
	t.Parallel()

	t.Run("creates DREAM.md when absent even with zero entries", func(t *testing.T) {
		root := t.TempDir()
		dreamChanged, todoCleaned, err := ReplaceDreamProposalsBlock(root, nil)
		if err != nil || !dreamChanged || todoCleaned {
			t.Fatalf("got (%v, %v, %v), want (true, false, nil)", dreamChanged, todoCleaned, err)
		}
		got, err := os.ReadFile(filepath.Join(root, "DREAM.md"))
		if err != nil {
			t.Fatalf("read DREAM.md: %v", err)
		}
		if string(got) != DreamProposalsHeader {
			t.Fatalf("DREAM.md =\n%q\nwant:\n%q", string(got), DreamProposalsHeader)
		}
		// Repeat with zero entries is idempotent.
		dreamChanged, todoCleaned, err = ReplaceDreamProposalsBlock(root, nil)
		if err != nil || dreamChanged || todoCleaned {
			t.Fatalf("repeat got (%v, %v, %v), want (false, false, nil)", dreamChanged, todoCleaned, err)
		}
	})

	t.Run("replaces only fenced block in DREAM.md preserving outside bytes and capping at 20", func(t *testing.T) {
		root := t.TempDir()
		prefix := "# DREAM\n\nCustom  header\tspacing\n\n## Auto / Proposals\n\n"
		suffix := "\n## Custom Footer\n\nKeep  byte-exact!\n"
		initial := prefix + TodoProposalsStart + "\n- old row\n" + TodoProposalsEnd + "\n" + suffix
		if err := os.WriteFile(filepath.Join(root, "DREAM.md"), []byte(initial), 0o644); err != nil {
			t.Fatal(err)
		}
		entries := make([]TodoProposalEntry, 0, 23)
		for i := 1; i <= 23; i++ {
			entries = append(entries, TodoProposalEntry{
				Date:    fmt.Sprintf("2026-11-%02d", i),
				Target:  "project",
				Kind:    "rule",
				Summary: fmt.Sprintf("proposal %02d", i),
				ID:      fmt.Sprintf("PROPOSAL-2026-11-%02d-0001-p%02d", i, i),
			})
		}
		dreamChanged, todoCleaned, err := ReplaceDreamProposalsBlock(root, entries)
		if err != nil || !dreamChanged || todoCleaned {
			t.Fatalf("got (%v, %v, %v), want (true, false, nil)", dreamChanged, todoCleaned, err)
		}
		gotBytes, err := os.ReadFile(filepath.Join(root, "DREAM.md"))
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		if !strings.HasPrefix(got, prefix+TodoProposalsStart+"\n") {
			t.Fatalf("prefix outside markers not preserved:\n%q", got)
		}
		if !strings.HasSuffix(got, TodoProposalsEnd+"\n"+suffix) {
			t.Fatalf("suffix outside markers not preserved:\n%q", got)
		}
		if !strings.Contains(got, "PROPOSAL-2026-11-23-0001-p23") || !strings.Contains(got, "PROPOSAL-2026-11-04-0001-p04") {
			t.Fatalf("expected top 20 proposals in DREAM.md:\n%s", got)
		}
		if strings.Contains(got, "PROPOSAL-2026-11-03-0001-p03") {
			t.Fatalf("21st+ proposal leaked into DREAM.md:\n%s", got)
		}
		if !strings.Contains(got, "+3 older queued proposals omitted") {
			t.Fatalf("missing cap overflow footer:\n%s", got)
		}
	})

	t.Run("strips legacy fenced block and heading from TODO.md preserving outside bytes", func(t *testing.T) {
		root := t.TempDir()
		todoPrefix := "# TODO\n\n## Now\n\n- [ ] Keep  exact\tspacing\n\n## Next\n\nNone.\n"
		legacyTodo := todoPrefix + "\n" + TodoProposalsHeading + "\n\n" +
			TodoProposalsStart + "\n- 2026-11-30 · [project/rule] old (PROPOSAL-OLD)\n" + TodoProposalsEnd + "\n"
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte(legacyTodo), 0o644); err != nil {
			t.Fatal(err)
		}
		entries := []TodoProposalEntry{{
			Date: "2026-12-01", Target: "project", Kind: "rule", Summary: "migrated item", ID: "PROPOSAL-NEW",
		}}
		dreamChanged, todoCleaned, err := ReplaceDreamProposalsBlock(root, entries)
		if err != nil || !dreamChanged || !todoCleaned {
			t.Fatalf("migration got (%v, %v, %v), want (true, true, nil)", dreamChanged, todoCleaned, err)
		}
		gotTodo, _ := os.ReadFile(filepath.Join(root, "TODO.md"))
		if string(gotTodo) != todoPrefix {
			t.Fatalf("cleaned TODO.md =\n%q\nwant:\n%q", string(gotTodo), todoPrefix)
		}
		gotDream, _ := os.ReadFile(filepath.Join(root, "DREAM.md"))
		if !strings.Contains(string(gotDream), "(`PROPOSAL-NEW`)") || strings.Contains(string(gotDream), "PROPOSAL-OLD") {
			t.Fatalf("unexpected DREAM.md:\n%s", string(gotDream))
		}
		// Repeat is idempotent.
		dreamChanged, todoCleaned, err = ReplaceDreamProposalsBlock(root, entries)
		if err != nil || dreamChanged || todoCleaned {
			t.Fatalf("repeat got (%v, %v, %v), want (false, false, nil)", dreamChanged, todoCleaned, err)
		}
	})

	t.Run("strips legacy block in middle of TODO.md preserving following section", func(t *testing.T) {
		root := t.TempDir()
		before := "# TODO\n\n## Now\n\n- [ ] Task\n\n"
		after := "## Backlog\n\n- Keep  footer\n"
		legacy := before + TodoProposalsHeading + "\n\n" + TodoProposalsStart + "\n- x\n" + TodoProposalsEnd + "\n\n" + after
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte(legacy), 0o644); err != nil {
			t.Fatal(err)
		}
		_, todoCleaned, err := ReplaceDreamProposalsBlock(root, nil)
		if err != nil || !todoCleaned {
			t.Fatalf("got (todoCleaned=%v, err=%v), want (true, nil)", todoCleaned, err)
		}
		gotTodo, _ := os.ReadFile(filepath.Join(root, "TODO.md"))
		if string(gotTodo) != before+after {
			t.Fatalf("cleaned mid-block TODO.md =\n%q\nwant:\n%q", string(gotTodo), before+after)
		}
	})

	t.Run("refuses symlink, non-regular, and malformed markers fail-closed", func(t *testing.T) {
		// 1. Symlink DREAM.md refuses without touching target.
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "outside.md")
		if err := os.WriteFile(target, []byte("untouched\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		if dc, tc, err := ReplaceDreamProposalsBlock(root, nil); dc || tc || !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("symlink DREAM.md: got (%v, %v, %v), want ErrStampSymlink", dc, tc, err)
		}
		if b, _ := os.ReadFile(target); string(b) != "untouched\n" {
			t.Fatalf("symlink DREAM.md target modified: %q", string(b))
		}

		// 2. Directory DREAM.md refuses with ErrStampNotRegular.
		dirRoot := t.TempDir()
		if err := os.Mkdir(filepath.Join(dirRoot, "DREAM.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if dc, tc, err := ReplaceDreamProposalsBlock(dirRoot, nil); dc || tc || !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("dir DREAM.md: got (%v, %v, %v), want ErrStampNotRegular", dc, tc, err)
		}

		// 3. Symlink TODO.md refuses fail-closed before creating DREAM.md.
		symTodoRoot := t.TempDir()
		todoTarget := filepath.Join(t.TempDir(), "todo-outside.md")
		if err := os.WriteFile(todoTarget, []byte("keep-todo\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(todoTarget, filepath.Join(symTodoRoot, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		if dc, tc, err := ReplaceDreamProposalsBlock(symTodoRoot, nil); dc || tc || !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("symlink TODO.md: got (%v, %v, %v), want ErrStampSymlink", dc, tc, err)
		}
		if _, err := os.Lstat(filepath.Join(symTodoRoot, "DREAM.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("DREAM.md created despite symlink TODO.md refusal: err=%v", err)
		}

		// 4. Malformed legacy TODO.md markers refuse before creating DREAM.md.
		badTodoRoot := t.TempDir()
		if err := os.WriteFile(filepath.Join(badTodoRoot, "TODO.md"), []byte("# TODO\n\n"+TodoProposalsStart+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if dc, tc, err := ReplaceDreamProposalsBlock(badTodoRoot, nil); dc || tc || err == nil {
			t.Fatalf("malformed TODO.md: got (%v, %v, %v), want error", dc, tc, err)
		}
		if _, err := os.Lstat(filepath.Join(badTodoRoot, "DREAM.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("DREAM.md created despite malformed TODO.md markers: err=%v", err)
		}

		// 5. Malformed DREAM.md markers refuse without modifying DREAM.md or TODO.md.
		badDreamRoot := t.TempDir()
		origDream := "# DREAM\n\n" + TodoProposalsEnd + "\n" + TodoProposalsStart + "\n"
		if err := os.WriteFile(filepath.Join(badDreamRoot, "DREAM.md"), []byte(origDream), 0o644); err != nil {
			t.Fatal(err)
		}
		if dc, tc, err := ReplaceDreamProposalsBlock(badDreamRoot, nil); dc || tc || err == nil {
			t.Fatalf("malformed DREAM.md: got (%v, %v, %v), want error", dc, tc, err)
		}
		if b, _ := os.ReadFile(filepath.Join(badDreamRoot, "DREAM.md")); string(b) != origDream {
			t.Fatal("malformed DREAM.md was modified on error")
		}
	})

	t.Run("ValidateTodoAndDreamFiles rejects symlink and malformed DREAM.md", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "DREAM.md"), []byte("# DREAM\n\n"+TodoProposalsStart+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(root); err == nil {
			t.Fatal("ValidateTodoAndDreamFiles accepted malformed DREAM.md")
		}
		if err := os.Remove(filepath.Join(root, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "dream-ext.md")
		if err := os.WriteFile(target, []byte("# DREAM\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		if err := ValidateTodoAndDreamFiles(root); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("ValidateTodoAndDreamFiles symlink DREAM.md = %v, want ErrStampSymlink", err)
		}
	})
}
