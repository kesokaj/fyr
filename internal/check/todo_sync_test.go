package check

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/trail"
)

func runWithHome(t *testing.T, dir, home string) Report {
	t.Helper()
	rep, err := Run(dir, vocab, home)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return rep
}

func todoSyncNoteLines(rep Report) []string {
	var out []string
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, "todo-proposal-sync:") {
			out = append(out, n)
		}
	}
	return out
}

func writeRepoFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTodoSyncCheck(t *testing.T) {
	t.Parallel()
	fixedNow := func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }

	t.Run("missing_open_plan", func(t *testing.T) {
		t.Run("brain_db", func(t *testing.T) {
			home := t.TempDir()
			dir := repo(t, map[string]string{"TODO.md": "# TODO\n\n## Now\n\n- [ ] Something else\n"})
			openID, err := brain.Add(brain.Options{Home: home, Dir: dir, Now: fixedNow}, brain.AddInput{
				Kind:  "plan",
				ID:    "PLAN-2026-11-30-open-plan",
				Title: "Open plan",
				Body:  strings.NewReader("- [ ] Unticked step\n"),
			})
			if err != nil {
				t.Fatalf("brain.Add open plan: %v", err)
			}
			closedID, err := brain.Add(brain.Options{Home: home, Dir: dir, Now: fixedNow}, brain.AddInput{
				Kind:  "plan",
				ID:    "PLAN-2026-11-30-closed-plan",
				Title: "Closed plan",
				Body:  strings.NewReader("- [x] Done step\n"),
			})
			if err != nil {
				t.Fatalf("brain.Add closed plan: %v", err)
			}

			rep := runWithHome(t, dir, home)
			same(t, rep.Findings, "TODO.md:0 todo-sync")
			if len(rep.Findings) == 1 && (!strings.Contains(rep.Findings[0].Text, openID) || strings.Contains(rep.Findings[0].Text, closedID)) {
				t.Fatalf("unexpected todo-sync finding text: %q", rep.Findings[0].Text)
			}
			if d, s, r, tr := Counts(rep.Findings); d != 1 || s != 0 || r != 0 || tr != 0 {
				t.Fatalf("Counts = (%d,%d,%d,%d), want (1,0,0,0)", d, s, r, tr)
			}

			// HTML comment or fenced code block must NOT satisfy open plan presence.
			writeRepoFile(t, dir, "TODO.md", "# TODO\n\n<!-- "+openID+" -->\n\n```text\n"+openID+"\n```\n")
			repHidden := runWithHome(t, dir, home)
			same(t, repHidden.Findings, "TODO.md:0 todo-sync")

			// Visible inline code/prose reference satisfies presence; closed plan omitted is clean.
			writeRepoFile(t, dir, "TODO.md", "# TODO\n\n## Now\n\n- [ ] Fix `<!--` handling (`"+openID+"`)\n")
			same(t, runWithHome(t, dir, home).Findings)
		})

		t.Run("trail_jsonl", func(t *testing.T) {
			home := t.TempDir()
			trailData := trailLine(t, "PLAN-2026-11-30-open-plan", "plan", "open", "- [ ] Task\n") +
				trailLine(t, "PLAN-2026-11-30-closed-plan", "plan", "closed", "- [x] Done\n")
			dir := repo(t, map[string]string{
				"TODO.md":             "# TODO\n\n## Now\n\n- [ ] Unrelated item\n",
				".agents/trail.jsonl": trailData,
			})
			rep := runWithHome(t, dir, home)
			same(t, rep.Findings, "TODO.md:0 todo-sync")
			if len(rep.Findings) == 1 && (!strings.Contains(rep.Findings[0].Text, "PLAN-2026-11-30-open-plan") || strings.Contains(rep.Findings[0].Text, "PLAN-2026-11-30-closed-plan")) {
				t.Fatalf("unexpected trail.jsonl todo-sync finding: %q", rep.Findings[0].Text)
			}

			writeRepoFile(t, dir, "TODO.md", "# TODO\n\n## Now\n\n- Working on PLAN-2026-11-30-open-plan.\n")
			same(t, runWithHome(t, dir, home).Findings)
		})
	})

	t.Run("missing_open_bug", func(t *testing.T) {
		home := t.TempDir()
		trailData := trailLine(t, "BUG-001", "bug", "open", "Broken path") +
			trailLine(t, "BUG-002", "bug", "fixed", "Fixed path")
		dir := repo(t, map[string]string{
			"TODO.md":             "# TODO\n\n## Now\n\n- Watch BUG-0010 regression\n",
			".agents/trail.jsonl": trailData,
		})
		rep := runWithHome(t, dir, home)
		same(t, rep.Findings, "TODO.md:0 todo-sync")
		if len(rep.Findings) == 1 && (!strings.Contains(rep.Findings[0].Text, "BUG-001") || strings.Contains(rep.Findings[0].Text, "BUG-002")) {
			t.Fatalf("unexpected bug todo-sync finding: %q", rep.Findings[0].Text)
		}

		// Trailing period punctuation must match BUG-001 cleanly.
		writeRepoFile(t, dir, "TODO.md", "# TODO\n\n## Now\n\n- Fix BUG-001.\n")
		same(t, runWithHome(t, dir, home).Findings)
	})

	t.Run("missing_open_repo_proposal_advisory_note", func(t *testing.T) {
		home := t.TempDir()
		dir := repo(t, map[string]string{
			"TODO.md": "# TODO\n\n## Now\n\nNone.\n\n## Backlog\n\n- PROPOSAL-2026-11-30-1200-match\n",
		})
		otherDir := repo(t, map[string]string{"TODO.md": "# TODO\n"})

		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		propMatch, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      "PROPOSAL-2026-11-30-1200-match",
			Title:   "Auto, project — add check parity",
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		})
		if err != nil {
			t.Fatalf("add matching proposal: %v", err)
		}
		propOther, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      "PROPOSAL-2026-11-30-1200-other",
			Title:   "Auto, project — other repo proposal",
			Project: otherDir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		})
		if err != nil {
			t.Fatalf("add other proposal: %v", err)
		}
		propRejected, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      "PROPOSAL-2026-11-30-1200-rejected",
			Title:   "Auto, project — rejected proposal",
			Status:  "rejected",
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		})
		if err != nil {
			t.Fatalf("add rejected proposal: %v", err)
		}
		propHarness, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      "PROPOSAL-2026-11-30-1200-harness",
			Title:   "Dream, harness — tighten skill rule",
			Project: otherDir,
			Body:    strings.NewReader("Target: harness   Kind: skill\n\n    Body\n"),
		})
		if err != nil {
			t.Fatalf("add harness proposal: %v", err)
		}

		// Mentioning proposal ID only in Backlog (outside fenced markers) still triggers advisory note, with 0 findings.
		repOutside := runWithHome(t, dir, home)
		same(t, repOutside.Findings)
		pNotes := todoSyncNoteLines(repOutside)
		if len(pNotes) != 1 {
			t.Fatalf("expected 1 todo-proposal-sync note, got %v", pNotes)
		}
		if !strings.Contains(pNotes[0], propMatch) || !strings.Contains(pNotes[0], "fyr record sync-todo") {
			t.Fatalf("unexpected note: %q", pNotes[0])
		}
		if strings.Contains(pNotes[0], propOther) || strings.Contains(pNotes[0], propRejected) || strings.Contains(pNotes[0], propHarness) {
			t.Fatalf("note leaked non-matching/rejected/harness proposal: %q", pNotes[0])
		}

		// Proposal ID hidden inside HTML comment or fence within markers still emits note.
		writeRepoFile(t, dir, "TODO.md", "# TODO\n\n## Auto / Proposals\n\n"+trail.TodoProposalsStart+"\n<!-- "+propMatch+" -->\n```\n"+propMatch+"\n```\n"+trail.TodoProposalsEnd+"\n")
		repMasked := runWithHome(t, dir, home)
		same(t, repMasked.Findings)
		if len(todoSyncNoteLines(repMasked)) != 1 {
			t.Fatalf("expected advisory note when ID is commented/fenced inside markers, got %v", repMasked.Notes)
		}

		// Sync via brain.SyncRepoTodoAndLog clears advisory note.
		if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: dir}, nil); err != nil {
			t.Fatalf("SyncRepoTodoAndLog: %v", err)
		}
		repSynced := runWithHome(t, dir, home)
		same(t, repSynced.Findings)
		if len(todoSyncNoteLines(repSynced)) != 0 {
			t.Fatalf("expected 0 todo-proposal-sync notes after sync, got %v", repSynced.Notes)
		}

		// Harness-tree repo sees harness proposal note until synced.
		harnessDir := repo(t, map[string]string{
			"TODO.md":           "# TODO\n\n## Now\n\nNone.\n",
			"context/AGENTS.md": "# AGENTS\n",
			"skills/x/SKILL.md": "---\nname: x\ndescription: x skill\n---\nbody\n",
		})
		repHarness := runWithHome(t, harnessDir, home)
		same(t, repHarness.Findings)
		hNotes := todoSyncNoteLines(repHarness)
		if len(hNotes) != 1 || !strings.Contains(hNotes[0], propHarness) {
			t.Fatalf("harness repo notes = %v, want %s", hNotes, propHarness)
		}
		if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: harnessDir}, nil); err != nil {
			t.Fatalf("SyncRepoTodoAndLog harness: %v", err)
		}
		if got := todoSyncNoteLines(runWithHome(t, harnessDir, home)); len(got) != 0 {
			t.Fatalf("expected 0 harness notes after sync, got %v", got)
		}

		// Bounded note: 7 unsynced proposals include "+2 more".
		manyHome := t.TempDir()
		manyDir := repo(t, map[string]string{"TODO.md": "# TODO\n\n## Now\n\nNone.\n"})
		mg := brain.Options{Home: manyHome, Dir: manyDir, Global: true, Now: fixedNow}
		for i := 1; i <= 7; i++ {
			id := "PROPOSAL-2026-11-30-1200-p" + string(rune('a'+i-1))
			if _, err := brain.Add(mg, brain.AddInput{
				Kind:    "proposal",
				ID:      id,
				Title:   "Auto, project — proposal " + id,
				Project: manyDir,
				Body:    strings.NewReader("Target: project\n"),
			}); err != nil {
				t.Fatalf("add %s: %v", id, err)
			}
		}
		manyNotes := todoSyncNoteLines(runWithHome(t, manyDir, manyHome))
		if len(manyNotes) != 1 || !strings.Contains(manyNotes[0], "+2 more") || !strings.Contains(manyNotes[0], "7 open") {
			t.Fatalf("bounded note = %v, want 7 open and +2 more", manyNotes)
		}

		// Malformed markers emit an advisory note naming the marker error and 0 findings.
		malformedCases := map[string]string{
			"unmatched_start": "# TODO\n\n" + trail.TodoProposalsStart + "\n",
			"duplicate_start": "# TODO\n\n" + trail.TodoProposalsStart + "\n" + trail.TodoProposalsStart + "\n" + trail.TodoProposalsEnd + "\n",
			"end_before":      "# TODO\n\n" + trail.TodoProposalsEnd + "\n" + trail.TodoProposalsStart + "\n",
		}
		for name, body := range malformedCases {
			t.Run("malformed_"+name, func(t *testing.T) {
				mDir := repo(t, map[string]string{"TODO.md": body})
				repM := runWithHome(t, mDir, t.TempDir())
				same(t, repM.Findings)
				mNotes := todoSyncNoteLines(repM)
				if len(mNotes) != 1 || !strings.Contains(mNotes[0], "marker") {
					t.Fatalf("%s notes = %v, want marker error note", name, repM.Notes)
				}
			})
		}
	})

	t.Run("log_md_exempt_from_rule_a_and_style", func(t *testing.T) {
		longSentence := "This intentionally long sentence inside LOG.md has far more than twenty five words with seamless foundational zero-ops e.g. etc. wording so it would fail Track 1 if ever checked."
		logBody := strings.Join([]string{
			"---",
			"title: frontmatter",
			"---",
			"# LOG",
			"",
			"## 2026-11-30",
			"",
			"- 13:00 · [auto] " + longSentence + " `fyr nonexistent-verb --fake-flag` `internal/deleted/ghost.go` (CHANGE-1)",
			"",
			"```bash",
			"rm -rf ./scratch",
			"```",
			"",
		}, "\n")
		dir := repo(t, map[string]string{
			"LOG.md": logBody,
		})
		rep := runWithHome(t, dir, t.TempDir())
		same(t, rep.Findings)
		for _, n := range rep.Notes {
			if strings.HasPrefix(n, "docs-style-note:") && strings.Contains(n, "LOG.md") {
				t.Fatalf("unexpected docs-style-note for LOG.md: %q", n)
			}
		}
	})

	t.Run("clean_state_and_missing_todo_skip", func(t *testing.T) {
		home := t.TempDir()
		cleanDir := repo(t, map[string]string{"TODO.md": "# TODO\n\n## Now\n\nNone.\n"})
		repClean := runWithHome(t, cleanDir, home)
		same(t, repClean.Findings)
		if got := todoSyncNoteLines(repClean); len(got) != 0 {
			t.Fatalf("clean state notes = %v", got)
		}

		// Missing TODO.md skips cleanly even when open PLAN, open BUG, and queued PROPOSAL exist.
		noTodoHome := t.TempDir()
		noTodoDir := repo(t, map[string]string{
			"README.md":           "# Clean\n",
			".agents/trail.jsonl": trailLine(t, "PLAN-2026-11-30-open", "plan", "open", "- [ ] Task\n") + trailLine(t, "BUG-001", "bug", "open", "Broken"),
		})
		if _, err := brain.Add(brain.Options{Home: noTodoHome, Dir: noTodoDir, Global: true, Now: fixedNow}, brain.AddInput{
			Kind:    "proposal",
			ID:      "PROPOSAL-2026-11-30-1200-missing-todo",
			Title:   "Auto, project — ignored when no TODO.md",
			Project: noTodoDir,
			Body:    strings.NewReader("Target: project\n"),
		}); err != nil {
			t.Fatalf("add proposal: %v", err)
		}
		repNoTodo := runWithHome(t, noTodoDir, noTodoHome)
		same(t, repNoTodo.Findings)
		if got := todoSyncNoteLines(repNoTodo); len(got) != 0 {
			t.Fatalf("missing TODO.md emitted proposal notes: %v", got)
		}
	})

	t.Run("symlink_todo_fails_closed", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside.md")
		if err := os.WriteFile(outside, []byte("# Outside\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dirValid := repo(t, map[string]string{"README.md": "# Repo\n"})
		if err := os.Symlink(outside, filepath.Join(dirValid, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		repValid := runWithHome(t, dirValid, t.TempDir())
		same(t, repValid.Findings, "TODO.md:0 todo-sync")

		dirDangling := repo(t, map[string]string{"README.md": "# Repo\n"})
		if err := os.Symlink(filepath.Join(t.TempDir(), "does-not-exist.md"), filepath.Join(dirDangling, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		repDangling := runWithHome(t, dirDangling, t.TempDir())
		same(t, repDangling.Findings, "TODO.md:0 todo-sync")
	})

	t.Run("nonexistent_brain_db_never_created", func(t *testing.T) {
		home := t.TempDir()
		dir := repo(t, map[string]string{"TODO.md": "# TODO\n\n## Now\n\nNone.\n"})
		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		if got := todoSyncNoteLines(rep); len(got) != 0 {
			t.Fatalf("unexpected notes on empty home: %v", got)
		}
		if _, err := os.Stat(brain.Path(home)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("brain.db stat err = %v, want os.ErrNotExist (check.Run must not create brain.db)", err)
		}
	})

	t.Run("redacts_secret_bearing_record_ids_in_output", func(t *testing.T) {
		home := t.TempDir()
		tok := "gh" + "p_fakesecretid12345"
		badPlanID := "PLAN-2026-11-30-" + tok
		badPropID := "PROPOSAL-2026-11-30-" + tok
		dir := repo(t, map[string]string{
			"TODO.md":             "# TODO\n\n## Now\n\nNone.\n",
			".agents/trail.jsonl": trailLine(t, badPlanID, "plan", "open", "- [ ] Task\n"),
		})
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		if _, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      badPropID,
			Title:   "Auto, project — safe",
			Project: dir,
			Body:    strings.NewReader("Target: project\n"),
		}); err != nil {
			t.Fatalf("Add proposal: %v", err)
		}
		rep := runWithHome(t, dir, home)
		same(t, rep.Findings, "TODO.md:0 todo-sync")
		if len(rep.Findings) == 1 && (strings.Contains(rep.Findings[0].Text, tok) || !strings.Contains(rep.Findings[0].Text, "[redacted by fyr]")) {
			t.Fatalf("finding text leaked or missed redaction: %q", rep.Findings[0].Text)
		}
		pNotes := todoSyncNoteLines(rep)
		if len(pNotes) != 1 || strings.Contains(pNotes[0], tok) || !strings.Contains(pNotes[0], "[redacted by fyr]") {
			t.Fatalf("proposal note leaked or missed redaction: %v", pNotes)
		}
	})

	t.Run("unclosed_html_comment_in_proposal_title_preserves_end_marker_and_later_ids", func(t *testing.T) {
		home := t.TempDir()
		planID := "PLAN-2026-11-30-after-proposal"
		dir := repo(t, map[string]string{
			"TODO.md":             "# TODO\n\n## Now\n\nNone.\n",
			".agents/trail.jsonl": trailLine(t, planID, "plan", "open", "- [ ] Task\n"),
		})
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		for _, spec := range []struct{ id, title string }{
			{"PROPOSAL-2026-11-30-1200-html-a", "Auto, project — guard <!-- unclosed comment"},
			{"PROPOSAL-2026-11-30-1200-html-b", "Auto, project — second proposal"},
		} {
			if _, err := brain.Add(g, brain.AddInput{
				Kind:    "proposal",
				ID:      spec.id,
				Title:   spec.title,
				Project: dir,
				Body:    strings.NewReader("Target: project\n"),
			}); err != nil {
				t.Fatalf("Add %s: %v", spec.id, err)
			}
		}
		if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: dir}, nil); err != nil {
			t.Fatalf("SyncRepoTodoAndLog: %v", err)
		}
		todoBytes, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
		updatedTodo := string(todoBytes) + "\n## Backlog\n\n- " + planID + " tracked below proposals\n"
		writeRepoFile(t, dir, "TODO.md", updatedTodo)

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		if notes := todoSyncNoteLines(rep); len(notes) != 0 {
			t.Fatalf("unexpected todo-proposal-sync notes: %v\nTODO.md:\n%s", notes, updatedTodo)
		}
	})
}

func TestTodoSyncCheckCapParity(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := repo(t, map[string]string{"TODO.md": "# TODO\n\n## Now\n\nNone.\n"})

	var topIDs, omittedIDs []string
	topDate := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 20; i++ {
		ts := topDate.Add(time.Duration(i) * time.Minute)
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return ts }}
		id := fmt.Sprintf("PROPOSAL-2026-11-30-0001-top%02d", i)
		if _, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      id,
			Title:   fmt.Sprintf("Auto, project — top proposal %02d", i),
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add %s: %v", id, err)
		}
		topIDs = append(topIDs, id)
	}
	oldDate := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 5; i++ {
		ts := oldDate.Add(time.Duration(i) * time.Minute)
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return ts }}
		id := fmt.Sprintf("PROPOSAL-2026-11-20-0001-old%02d", i)
		if _, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      id,
			Title:   fmt.Sprintf("Auto, project — old proposal %02d", i),
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add %s: %v", id, err)
		}
		omittedIDs = append(omittedIDs, id)
	}

	// 1. Capped 20-row sync -> 0 findings, 0 advisory notes (21st-25th IDs omitted and NOT flagged).
	if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: dir}, nil); err != nil {
		t.Fatalf("SyncRepoTodoAndLog: %v", err)
	}
	repSynced := runWithHome(t, dir, home)
	same(t, repSynced.Findings)
	if notes := todoSyncNoteLines(repSynced); len(notes) != 0 {
		t.Fatalf("expected 0 todo-proposal-sync notes for capped TODO.md, got %v", notes)
	}

	// 2. Uncapped 25-row TODO.md -> emits non-blocking surplus advisory note (0 findings).
	var uncappedRows []string
	for _, id := range topIDs {
		uncappedRows = append(uncappedRows, "- 2026-11-30 · [project/rule] row ("+id+")")
	}
	for _, id := range omittedIDs {
		uncappedRows = append(uncappedRows, "- 2026-11-20 · [project/rule] row ("+id+")")
	}
	writeRepoFile(t, dir, "TODO.md", "# TODO\n\n## Auto / Proposals\n\n"+trail.TodoProposalsStart+"\n"+strings.Join(uncappedRows, "\n")+"\n"+trail.TodoProposalsEnd+"\n")
	repUncapped := runWithHome(t, dir, home)
	same(t, repUncapped.Findings)
	uncappedNotes := todoSyncNoteLines(repUncapped)
	wantCapNote := "todo-proposal-sync: TODO.md lists 25 proposals (display cap 20); run fyr record sync-todo"
	if len(uncappedNotes) != 1 || uncappedNotes[0] != wantCapNote {
		t.Fatalf("uncapped notes = %v, want [%q]", uncappedNotes, wantCapNote)
	}

	// 3. Missing one of the top-20 IDs flags missing ID, while omitted 21st-25th IDs are NOT flagged.
	var missingTopRows []string
	for _, id := range topIDs[1:] {
		missingTopRows = append(missingTopRows, "- 2026-11-30 · [project/rule] row ("+id+")")
	}
	writeRepoFile(t, dir, "TODO.md", "# TODO\n\n## Auto / Proposals\n\n"+trail.TodoProposalsStart+"\n"+strings.Join(missingTopRows, "\n")+"\n"+trail.TodoProposalsEnd+"\n")
	repMissingTop := runWithHome(t, dir, home)
	same(t, repMissingTop.Findings)
	missingNotes := todoSyncNoteLines(repMissingTop)
	if len(missingNotes) != 1 || !strings.Contains(missingNotes[0], topIDs[0]) {
		t.Fatalf("missing top-20 notes = %v, want %s flagged", missingNotes, topIDs[0])
	}
	for _, oid := range omittedIDs {
		if strings.Contains(missingNotes[0], oid) {
			t.Errorf("omitted proposal %s unexpectedly flagged as missing in %q", oid, missingNotes[0])
		}
	}
}
