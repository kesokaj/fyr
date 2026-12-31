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
		if strings.HasPrefix(n, "dream-proposal-sync:") {
			out = append(out, n)
		}
	}
	return out
}

func todoOrphanNoteLines(rep Report) []string {
	var out []string
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, "dream-proposal-orphan:") {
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
			t.Fatalf("expected 1 dream-proposal-sync note, got %v", pNotes)
		}
		if !strings.Contains(pNotes[0], propMatch) || !strings.Contains(pNotes[0], "fyr record sync-todo") {
			t.Fatalf("unexpected note: %q", pNotes[0])
		}
		if strings.Contains(pNotes[0], propOther) || strings.Contains(pNotes[0], propRejected) || strings.Contains(pNotes[0], propHarness) {
			t.Fatalf("note leaked non-matching/rejected/harness proposal: %q", pNotes[0])
		}

		// Proposal ID hidden inside HTML comment or fence within DREAM.md markers still emits note.
		writeRepoFile(t, dir, "DREAM.md", "# DREAM\n\n## Auto / Proposals\n\n"+trail.TodoProposalsStart+"\n<!-- "+propMatch+" -->\n```\n"+propMatch+"\n```\n"+trail.TodoProposalsEnd+"\n")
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
			t.Fatalf("expected 0 dream-proposal-sync notes after sync, got %v", repSynced.Notes)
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

		// Malformed markers in DREAM.md emit an advisory note naming the marker error and 0 findings.
		malformedCases := map[string]string{
			"unmatched_start": "# DREAM\n\n" + trail.TodoProposalsStart + "\n",
			"duplicate_start": "# DREAM\n\n" + trail.TodoProposalsStart + "\n" + trail.TodoProposalsStart + "\n" + trail.TodoProposalsEnd + "\n",
			"end_before":      "# DREAM\n\n" + trail.TodoProposalsEnd + "\n" + trail.TodoProposalsStart + "\n",
		}
		for name, body := range malformedCases {
			t.Run("malformed_"+name, func(t *testing.T) {
				mDir := repo(t, map[string]string{"TODO.md": "# TODO\n", "DREAM.md": body})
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
		files := fullScaffoldFiles()
		files["TODO.md"] = "# TODO\n\n## Now\n\nNone.\n"
		files[".agents/trail.jsonl"] = trailLine(t, planID, "plan", "open", "- [ ] Task\n")
		dir := repo(t, files)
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
			t.Fatalf("unexpected dream-proposal-sync notes: %v\nTODO.md:\n%s", notes, updatedTodo)
		}
	})

	t.Run("backticked_dream_proposal_id_sync_parity", func(t *testing.T) {
		home := t.TempDir()
		liveID := "PROPOSAL-2026-12-30-1200-backtick-live"
		orphanID := "PROPOSAL-2026-12-30-1200-backtick-orphan"
		dir := repo(t, map[string]string{
			"TODO.md": "# TODO\n\n## Now\n\nNone.\n",
			"DREAM.md": "# DREAM\n\n## Auto / Proposals\n\n" + trail.TodoProposalsStart + "\n" +
				"- 2026-12-30 · [project/rule] live backticked row (`" + liveID + "`)\n" +
				"- 2026-12-30 · [project/rule] stale backticked row (`" + orphanID + "`)\n" +
				trail.TodoProposalsEnd + "\n",
		})
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		if _, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      liveID,
			Title:   "Dream, project — live backticked row with a long summary exceeding eighty characters for clamp parity verification",
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add live: %v", err)
		}

		// Existing todo_sync.go parses backticked (`PROPOSAL-...`) IDs: liveID matches (0 missing), orphanID flagged.
		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		if syncNotes := todoSyncNoteLines(rep); len(syncNotes) != 0 {
			t.Fatalf("expected 0 missing-proposal notes for backticked live ID, got %v", syncNotes)
		}
		orphanNotes := todoOrphanNoteLines(rep)
		if len(orphanNotes) != 1 || !strings.Contains(orphanNotes[0], orphanID) || strings.Contains(orphanNotes[0], liveID) {
			t.Fatalf("orphan notes = %v, want only %s", orphanNotes, orphanID)
		}

		// Round-trip via SyncRepoTodoAndLog writes backticked (`ID`) and checks clean.
		if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: dir}, nil); err != nil {
			t.Fatalf("SyncRepoTodoAndLog: %v", err)
		}
		dreamBytes, err := os.ReadFile(filepath.Join(dir, "DREAM.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(dreamBytes), "(`"+liveID+"`)") {
			t.Fatalf("DREAM.md missing backticked ID (`%s`):\n%s", liveID, string(dreamBytes))
		}
		repSynced := runWithHome(t, dir, home)
		same(t, repSynced.Findings)
		if len(todoSyncNoteLines(repSynced)) != 0 || len(todoOrphanNoteLines(repSynced)) != 0 {
			t.Fatalf("expected 0 proposal notes after synced backticked DREAM.md, got %v", repSynced.Notes)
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
		t.Fatalf("expected 0 dream-proposal-sync notes for capped DREAM.md, got %v", notes)
	}

	// 2. Uncapped 25-row DREAM.md -> emits non-blocking surplus advisory note (0 findings).
	var uncappedRows []string
	for _, id := range topIDs {
		uncappedRows = append(uncappedRows, "- 2026-11-30 · [project/rule] row ("+id+")")
	}
	for _, id := range omittedIDs {
		uncappedRows = append(uncappedRows, "- 2026-11-20 · [project/rule] row ("+id+")")
	}
	writeRepoFile(t, dir, "DREAM.md", "# DREAM\n\n## Auto / Proposals\n\n"+trail.TodoProposalsStart+"\n"+strings.Join(uncappedRows, "\n")+"\n"+trail.TodoProposalsEnd+"\n")
	repUncapped := runWithHome(t, dir, home)
	same(t, repUncapped.Findings)
	uncappedNotes := todoSyncNoteLines(repUncapped)
	wantCapNote := "dream-proposal-sync: DREAM.md lists 25 proposals (display cap 20); run fyr record sync-todo"
	if len(uncappedNotes) != 1 || uncappedNotes[0] != wantCapNote {
		t.Fatalf("uncapped notes = %v, want [%q]", uncappedNotes, wantCapNote)
	}

	// 3. Missing one of the top-20 IDs flags missing ID, while omitted 21st-25th IDs are NOT flagged.
	var missingTopRows []string
	for _, id := range topIDs[1:] {
		missingTopRows = append(missingTopRows, "- 2026-11-30 · [project/rule] row ("+id+")")
	}
	writeRepoFile(t, dir, "DREAM.md", "# DREAM\n\n## Auto / Proposals\n\n"+trail.TodoProposalsStart+"\n"+strings.Join(missingTopRows, "\n")+"\n"+trail.TodoProposalsEnd+"\n")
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
	if orphans := todoOrphanNoteLines(repUncapped); len(orphans) != 0 {
		t.Fatalf("25 queued proposals beyond display cap falsely flagged as orphans: %v", orphans)
	}
}

func TestTodoSyncProposalOrphanAdvisory(t *testing.T) {
	t.Parallel()
	fixedNow := func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }
	addProposal := func(t *testing.T, home, dir, id, status string) {
		t.Helper()
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		if _, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			ID:      id,
			Title:   "Auto, project — " + id,
			Status:  status,
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("brain.Add %s (%s): %v", id, status, err)
		}
	}
	dreamWithProposals := func(ids []string, extra string) string {
		rows := make([]string, 0, len(ids))
		for _, id := range ids {
			rows = append(rows, "- 2026-11-30 · [project/rule] row ("+id+")")
		}
		return "# DREAM\n\n## Auto / Proposals\n\n" +
			trail.TodoProposalsStart + "\n" + strings.Join(rows, "\n") + extra + "\n" + trail.TodoProposalsEnd + "\n"
	}

	t.Run("missing_from_brain_db_advisory_only", func(t *testing.T) {
		home := t.TempDir()
		validID := "PROPOSAL-2026-11-30-1200-valid"
		orphanB := "PROPOSAL-2026-11-30-1200-orphan-b"
		orphanA := "PROPOSAL-2026-11-30-1200-orphan-a"
		dir := repo(t, map[string]string{
			"TODO.md":  "# TODO\n\n## Now\n\nNone.\n",
			"DREAM.md": dreamWithProposals([]string{orphanB, validID, orphanA}, ""),
		})
		addProposal(t, home, dir, validID, "queued")

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		if got := todoSyncNoteLines(rep); len(got) != 0 {
			t.Fatalf("unexpected dream-proposal-sync notes: %v", got)
		}
		orphans := todoOrphanNoteLines(rep)
		if len(orphans) != 1 {
			t.Fatalf("todoOrphanNoteLines = %v, want 1 note", orphans)
		}
		idxA := strings.Index(orphans[0], orphanA)
		idxB := strings.Index(orphans[0], orphanB)
		if idxA < 0 || idxB < 0 || idxA > idxB {
			t.Fatalf("orphan note missing sorted IDs (%s, %s): %q", orphanA, orphanB, orphans[0])
		}
		if strings.Contains(orphans[0], validID) {
			t.Fatalf("orphan note falsely included live proposal %s: %q", validID, orphans[0])
		}
	})

	t.Run("closed_non_open_proposals_are_orphans", func(t *testing.T) {
		home := t.TempDir()
		liveID := "PROPOSAL-2026-11-30-1200-live"
		rejectedID := "PROPOSAL-2026-11-30-1200-rejected"
		appliedID := "PROPOSAL-2026-11-30-1200-applied"
		dir := repo(t, map[string]string{
			"TODO.md":  "# TODO\n\n## Now\n\nNone.\n",
			"DREAM.md": dreamWithProposals([]string{rejectedID, liveID, appliedID}, ""),
		})
		addProposal(t, home, dir, liveID, "queued")
		addProposal(t, home, dir, rejectedID, "rejected")
		addProposal(t, home, dir, appliedID, "applied:deadbeef")

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		orphans := todoOrphanNoteLines(rep)
		if len(orphans) != 1 {
			t.Fatalf("todoOrphanNoteLines = %v, want 1 note", orphans)
		}
		if !strings.Contains(orphans[0], appliedID) || !strings.Contains(orphans[0], rejectedID) || strings.Contains(orphans[0], liveID) {
			t.Fatalf("unexpected closed-proposal orphan note: %q", orphans[0])
		}
	})

	t.Run("outside_markers_and_masked_ids_ignored", func(t *testing.T) {
		home := t.TempDir()
		dir := repo(t, map[string]string{
			"TODO.md": "# TODO\n\n## Backlog\n\n- PROPOSAL-2026-11-30-1200-backlog\n",
			"DREAM.md": "# DREAM\n\n## Auto / Proposals\n\n" +
				trail.TodoProposalsStart + "\n<!-- PROPOSAL-2026-11-30-1200-commented -->\n```\nPROPOSAL-2026-11-30-1200-fenced\n```\n" +
				trail.TodoProposalsEnd + "\n",
		})
		if _, err := brain.Add(brain.Options{Home: home, Dir: dir, Now: fixedNow}, brain.AddInput{
			Kind: "plan", ID: "PLAN-2026-11-30-unrelated", Title: "Plan", Body: strings.NewReader("- [x] Done\n"),
		}); err != nil {
			t.Fatalf("Add plan: %v", err)
		}
		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		if orphans := todoOrphanNoteLines(rep); len(orphans) != 0 {
			t.Fatalf("expected 0 orphan notes for non-block/masked IDs, got %v", orphans)
		}
	})

	t.Run("redacts_sorts_and_caps_at_max_ids", func(t *testing.T) {
		home := t.TempDir()
		tok := strings.Join([]string{"gh", "p_fakesecretid12345"}, "")
		ids := []string{
			"PROPOSAL-2026-11-30-1200-g",
			"PROPOSAL-2026-11-30-1200-f",
			"PROPOSAL-2026-11-30-1200-e",
			"PROPOSAL-2026-11-30-1200-d",
			"PROPOSAL-2026-11-30-1200-c",
			"PROPOSAL-2026-11-30-1200-b",
			"PROPOSAL-2026-11-30-1200-a-" + tok,
		}
		dir := repo(t, map[string]string{"TODO.md": "# TODO\n", "DREAM.md": dreamWithProposals(ids, "")})
		if _, err := brain.Add(brain.Options{Home: home, Dir: dir, Now: fixedNow}, brain.AddInput{
			Kind: "plan", ID: "PLAN-2026-11-30-init", Title: "Init", Body: strings.NewReader("- [x] Done\n"),
		}); err != nil {
			t.Fatalf("Add plan: %v", err)
		}

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		orphans := todoOrphanNoteLines(rep)
		if len(orphans) != 1 {
			t.Fatalf("todoOrphanNoteLines = %v, want 1 note", orphans)
		}
		note := orphans[0]
		if strings.Contains(note, tok) || !strings.Contains(note, "[redacted by fyr]") {
			t.Fatalf("orphan note leaked or missed redaction: %q", note)
		}
		wantPrefix := "dream-proposal-orphan: 7 DREAM.md proposals absent or not open in brain.db ([redacted by fyr], PROPOSAL-2026-11-30-1200-b, PROPOSAL-2026-11-30-1200-c, PROPOSAL-2026-11-30-1200-d, PROPOSAL-2026-11-30-1200-e, +2 more)"
		if !strings.HasPrefix(note, wantPrefix) {
			t.Fatalf("orphan note = %q, want prefix %q", note, wantPrefix)
		}
		for _, hidden := range []string{"PROPOSAL-2026-11-30-1200-f", "PROPOSAL-2026-11-30-1200-g"} {
			if strings.Contains(note, hidden) {
				t.Fatalf("orphan note exceeded display cap by showing %s: %q", hidden, note)
			}
		}
	})

	t.Run("missing_unreadable_or_empty_brain_db_no_false_positive", func(t *testing.T) {
		orphanID := "PROPOSAL-2026-11-30-1200-ghost"
		dir := repo(t, map[string]string{
			"TODO.md":  "# TODO\n",
			"DREAM.md": dreamWithProposals([]string{orphanID}, ""),
		})

		// Missing brain.db: no orphan note and brain.db is never created.
		missingHome := t.TempDir()
		repMissing := runWithHome(t, dir, missingHome)
		same(t, repMissing.Findings)
		if orphans := todoOrphanNoteLines(repMissing); len(orphans) != 0 {
			t.Fatalf("missing brain.db emitted false orphan note: %v", orphans)
		}
		if _, err := os.Stat(brain.Path(missingHome)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("brain.db stat = %v, want ErrNotExist", err)
		}

		// Empty home: no orphan note.
		repEmptyHome := runWithHome(t, dir, "")
		same(t, repEmptyHome.Findings)
		if orphans := todoOrphanNoteLines(repEmptyHome); len(orphans) != 0 {
			t.Fatalf("empty home emitted false orphan note: %v", orphans)
		}

		// Corrupt brain.db: Run refuses (ReadScope fails closed), and direct dreamProposalSyncNotes
		// emits only the read-error note with zero false orphan notes.
		corruptHome := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(brain.Path(corruptHome)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(brain.Path(corruptHome), []byte("corrupt sqlite"), 0o600); err != nil {
			t.Fatal(err)
		}
		if repCorrupt, err := Run(dir, vocab, corruptHome); err == nil {
			t.Fatalf("Run with corrupt brain.db succeeded unexpectedly: %+v", repCorrupt)
		}
		k := &checker{top: dir}
		propSet := map[string]bool{orphanID: true}
		corruptNotes := k.dreamProposalSyncNotes(corruptHome, propSet, "")
		if orphans := todoOrphanNoteLines(Report{Notes: corruptNotes}); len(orphans) != 0 {
			t.Fatalf("corrupt brain.db emitted false orphan note: %v", orphans)
		}
		if syncNotes := todoSyncNoteLines(Report{Notes: corruptNotes}); len(syncNotes) != 1 || !strings.Contains(syncNotes[0], "could not read open proposals") {
			t.Fatalf("corrupt brain.db notes = %v, want read error note", corruptNotes)
		}

		// Zero-byte placeholder brain.db: no false orphan note.
		zeroHome := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(brain.Path(zeroHome)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(brain.Path(zeroHome), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		repZero := runWithHome(t, dir, zeroHome)
		same(t, repZero.Findings)
		if orphans := todoOrphanNoteLines(repZero); len(orphans) != 0 {
			t.Fatalf("zero-byte brain.db emitted false orphan note: %v", orphans)
		}

		// Symlinked brain.db: Run refuses and direct dreamProposalSyncNotes emits no false orphan note.
		symHome := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(brain.Path(symHome)), 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "real.db")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, brain.Path(symHome)); err != nil {
			t.Fatal(err)
		}
		if repSym, err := Run(dir, vocab, symHome); err == nil {
			t.Fatalf("Run with symlinked brain.db succeeded unexpectedly: %+v", repSym)
		}
		symNotes := k.dreamProposalSyncNotes(symHome, propSet, "")
		if orphans := todoOrphanNoteLines(Report{Notes: symNotes}); len(orphans) != 0 {
			t.Fatalf("symlinked brain.db emitted false orphan note: %v", orphans)
		}

		// Unreadable chmod 0000 brain.db: Run refuses and direct dreamProposalSyncNotes emits read-error note only.
		if os.Geteuid() != 0 {
			chmodHome := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(brain.Path(chmodHome)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(brain.Path(chmodHome), []byte("locked"), 0o000); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(brain.Path(chmodHome), 0o600)
			if repChmod, err := Run(dir, vocab, chmodHome); err == nil {
				t.Fatalf("Run with unreadable brain.db succeeded unexpectedly: %+v", repChmod)
			}
			chmodNotes := k.dreamProposalSyncNotes(chmodHome, propSet, "")
			if orphans := todoOrphanNoteLines(Report{Notes: chmodNotes}); len(orphans) != 0 {
				t.Fatalf("unreadable brain.db emitted false orphan note: %v", orphans)
			}
			if syncNotes := todoSyncNoteLines(Report{Notes: chmodNotes}); len(syncNotes) != 1 || !strings.Contains(syncNotes[0], "could not read open proposals") {
				t.Fatalf("unreadable brain.db notes = %v, want read error note", chmodNotes)
			}
		}
	})

	t.Run("beyond_display_cap_not_flagged_as_orphan", func(t *testing.T) {
		home := t.TempDir()
		dir := repo(t, map[string]string{"TODO.md": "# TODO\n\n## Now\n\nNone.\n"})
		var topIDs []string
		for i := 1; i <= trail.MaxTodoProposals; i++ {
			id := fmt.Sprintf("PROPOSAL-2026-11-30-0001-top%02d", i)
			ts := time.Date(2026, 11, 30, 12, i, 0, 0, time.UTC)
			g := brain.Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return ts }}
			if _, err := brain.Add(g, brain.AddInput{
				Kind:    "proposal",
				ID:      id,
				Title:   "Auto, project — " + id,
				Project: dir,
				Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
			}); err != nil {
				t.Fatalf("brain.Add %s: %v", id, err)
			}
			topIDs = append(topIDs, id)
		}
		omittedID := "PROPOSAL-2026-11-20-0001-beyond-cap"
		tsOld := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
		if _, err := brain.Add(brain.Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return tsOld }}, brain.AddInput{
			Kind:    "proposal",
			ID:      omittedID,
			Title:   "Auto, project — beyond cap",
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("brain.Add %s: %v", omittedID, err)
		}

		// DREAM.md includes top-20, the 21st queued proposal (beyond MaxTodoProposals), and 1 real orphan.
		realOrphan := "PROPOSAL-2026-11-30-1200-real-orphan"
		listed := append(append([]string{}, topIDs...), omittedID, realOrphan)
		writeRepoFile(t, dir, "DREAM.md", dreamWithProposals(listed, ""))

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		orphans := todoOrphanNoteLines(rep)
		if len(orphans) != 1 {
			t.Fatalf("todoOrphanNoteLines = %v, want 1 note", orphans)
		}
		if !strings.Contains(orphans[0], realOrphan) {
			t.Fatalf("orphan note missing %s: %q", realOrphan, orphans[0])
		}
		if strings.Contains(orphans[0], omittedID) {
			t.Fatalf("beyond-cap queued proposal %s falsely flagged as orphan: %q", omittedID, orphans[0])
		}
	})
}

func TestDreamProposalSyncCheck(t *testing.T) {
	t.Parallel()
	fixedNow := func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

	t.Run("dream_md_sync_and_orphans", func(t *testing.T) {
		home := t.TempDir()
		liveID := "PROPOSAL-2026-12-01-1200-live"
		orphanID := "PROPOSAL-2026-12-01-1200-stale"
		dir := repo(t, map[string]string{
			"TODO.md":  "# TODO\n\n## Now\n\nNone.\n",
			"DREAM.md": "# DREAM\n\n## Auto / Proposals\n\n" + trail.TodoProposalsStart + "\n- 2026-12-01 · [project/rule] stale (" + orphanID + ")\n" + trail.TodoProposalsEnd + "\n",
		})
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		if _, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", ID: liveID, Title: "Dream, project — live rule", Project: dir,
			Body: strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add live: %v", err)
		}

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		syncNotes := todoSyncNoteLines(rep)
		if len(syncNotes) != 1 || !strings.Contains(syncNotes[0], liveID) || !strings.Contains(syncNotes[0], "DREAM.md") {
			t.Fatalf("dream-proposal-sync notes = %v, want missing %s in DREAM.md", syncNotes, liveID)
		}
		orphanNotes := todoOrphanNoteLines(rep)
		if len(orphanNotes) != 1 || !strings.Contains(orphanNotes[0], orphanID) || !strings.Contains(orphanNotes[0], "DREAM.md") {
			t.Fatalf("dream-proposal-orphan notes = %v, want orphan %s in DREAM.md", orphanNotes, orphanID)
		}

		if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: dir}, nil); err != nil {
			t.Fatalf("SyncRepoTodoAndLog: %v", err)
		}
		repSynced := runWithHome(t, dir, home)
		same(t, repSynced.Findings)
		if len(todoSyncNoteLines(repSynced)) != 0 || len(todoOrphanNoteLines(repSynced)) != 0 {
			t.Fatalf("expected 0 dream proposal notes after sync, got %v", repSynced.Notes)
		}
	})

	t.Run("symlink_dream_md_fails_closed", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside-dream.md")
		if err := os.WriteFile(outside, []byte("# DREAM\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dir := repo(t, map[string]string{"TODO.md": "# TODO\n"})
		if err := os.Symlink(outside, filepath.Join(dir, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		rep := runWithHome(t, dir, t.TempDir())
		same(t, rep.Findings, "DREAM.md:0 todo-sync")

		dirOnly := repo(t, map[string]string{"README.md": "# Repo\n"})
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing.md"), filepath.Join(dirOnly, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		repDangling := runWithHome(t, dirOnly, t.TempDir())
		same(t, repDangling.Findings, "DREAM.md:0 todo-sync")
	})

	t.Run("legacy_todo_markers_emit_advisory_note_not_finding", func(t *testing.T) {
		home := t.TempDir()
		dir := repo(t, map[string]string{
			"TODO.md": "# TODO\n\n## Now\n\nNone.\n\n## Auto / Proposals\n\n" +
				trail.TodoProposalsStart + "\n" + trail.TodoProposalsEnd + "\n",
			"DREAM.md": trail.DreamProposalsHeader,
		})
		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		notes := todoSyncNoteLines(rep)
		if len(notes) != 1 || !strings.Contains(notes[0], "legacy") || !strings.Contains(notes[0], "TODO.md") {
			t.Fatalf("expected 1 legacy TODO.md advisory note, got %v", rep.Notes)
		}

		if _, err := brain.SyncRepoTodoAndLog(brain.Options{Home: home, Dir: dir}, nil); err != nil {
			t.Fatalf("SyncRepoTodoAndLog: %v", err)
		}
		repAfter := runWithHome(t, dir, home)
		same(t, repAfter.Findings)
		if got := todoSyncNoteLines(repAfter); len(got) != 0 {
			t.Fatalf("expected 0 notes after migration, got %v", got)
		}
	})
}

func TestDreamExemptFromRuleA(t *testing.T) {
	t.Parallel()
	fixedNow := func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }
	unbuiltRef := "`fyr search --fake-flag` and `internal/unbuilt/ghost.go`"

	t.Run("must_pass_dream_md_exempt_with_advisories_active", func(t *testing.T) {
		home := t.TempDir()
		liveID := "PROPOSAL-2026-12-01-1200-live"
		orphanID := "PROPOSAL-2026-12-01-1200-orphan"
		dreamBody := "# DREAM\n\n## Auto / Proposals\n\n" + trail.TodoProposalsStart + "\n" +
			"- 2026-12-01 · [project/rule] Add " + unbuiltRef + " (" + orphanID + ")\n" +
			trail.TodoProposalsEnd + "\n"
		dir := repo(t, map[string]string{
			"internal/existing.go": "package internal\n",
			"TODO.md":              "# TODO\n\n## Now\n\nNone.\n",
			"DREAM.md":             dreamBody,
		})
		g := brain.Options{Home: home, Dir: dir, Global: true, Now: fixedNow}
		if _, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", ID: liveID, Title: "Dream, project — add unbuilt feature", Project: dir,
			Body: strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add live: %v", err)
		}

		rep := runWithHome(t, dir, home)
		same(t, rep.Findings)
		if syncNotes := todoSyncNoteLines(rep); len(syncNotes) != 1 || !strings.Contains(syncNotes[0], liveID) {
			t.Fatalf("dream-proposal-sync notes = %v, want missing %s", syncNotes, liveID)
		}
		if orphanNotes := todoOrphanNoteLines(rep); len(orphanNotes) != 1 || !strings.Contains(orphanNotes[0], orphanID) {
			t.Fatalf("dream-proposal-orphan notes = %v, want orphan %s", orphanNotes, orphanID)
		}
	})

	t.Run("must_fail_non_exempt_doc_with_same_unbuilt_refs", func(t *testing.T) {
		dir := repo(t, map[string]string{
			"internal/existing.go": "package internal\n",
			"README.md":            "# Repo\n\nSee " + unbuiltRef + ".\n",
		})
		rep := runWithHome(t, dir, t.TempDir())
		same(t, rep.Findings, "README.md:3 flag", "README.md:3 path")
	})
}
