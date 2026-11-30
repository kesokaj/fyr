package auto

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/trail"
)

func TestDraftsProposalDeduplicatesStillRegressingInPlace(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := initGitRepo(t)
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	r := &run{o: Options{Home: home, Now: func() time.Time { return now }}}

	feed := func(label, lines string) {
		t.Helper()
		if fs, _ := r.processDraftLines(root, ClassRetroLite, []byte(lines)); len(fs) != 0 {
			t.Fatalf("%s findings: %+v", label, fs)
		}
	}

	// First occurrence: creates 1 queued proposal.
	feed("line1", `{"kind":"proposal","target":"harness","title":"still_regressing: bash_read_bypass (2026-11-20)","body":"Day 1 observation.","signal_id":"sig:global:bash_read_bypass","report_date":"2026-11-20","action_scope":"auto_skill","recommended_action":"Tighten skill"}`+"\n")
	if r.st.OpenAsks != 1 {
		t.Fatalf("OpenAsks after first = %d, want 1", r.st.OpenAsks)
	}

	// Second & third occurrences on later dates with rephrased titles: MUST update in place, never pile up duplicates.
	now = now.Add(24 * time.Hour)
	feed("line2", `{"kind":"proposal","target":"harness","title":"bash_read_bypass still_regressing on 2026-11-21","body":"Day 2 observation.\nTarget: project\nSeverity: high","signal_id":"sig:global:bash_read_bypass","report_date":"2026-11-21","action_scope":"auto_skill","recommended_action":"Tighten skill"}`+"\n")
	now = now.Add(24 * time.Hour)
	feed("line3", `{"kind":"proposal","target":"harness","title":"Repeated still_regressing bash_read_bypass (2026-11-22)","body":"Day 3 observation.","signal_id":"sig:global:bash_read_bypass","report_date":"2026-11-22","action_scope":"auto_skill","recommended_action":"Tighten skill"}`+"\n")

	// Same signal_id with a DIFFERENT action_scope stays distinct (must-not-over-dedupe).
	feed("lineDiffScope", `{"kind":"proposal","target":"harness","title":"Operator code fix for bash_read_bypass","body":"Hook code change needed.","signal_id":"sig:global:bash_read_bypass","report_date":"2026-11-22","action_scope":"operator_code"}`+"\n")

	// Recurring still_regressing WITHOUT signal_id (only title dates differ): also deduplicates in place.
	feed("noSig", `{"kind":"proposal","target":"harness","title":"still_regressing search_grep_low (2026-11-20)","body":"Metric still_regressing day 1."}`+"\n"+
		`{"kind":"proposal","target":"harness","title":"still_regressing search_grep_low (2026-11-22)","body":"Metric still_regressing day 3."}`+"\n")

	if r.st.OpenAsks != 3 {
		t.Errorf("OpenAsks = %d, want 3 (auto_skill + operator_code + no-sig)", r.st.OpenAsks)
	}
	g := brain.Options{Home: home, Global: true, Now: r.o.Now}
	props, err := brain.List(g, brain.ListFilter{Kind: "proposal"})
	if err != nil || len(props) != 3 {
		t.Fatalf("total proposals = %d (%v), want 3", len(props), err)
	}
	var autoSkillProp *brain.Record
	for i := range props {
		if strings.Contains(props[i].Body, "ActionScope: auto_skill\n") {
			autoSkillProp = &props[i]
			break
		}
	}
	if autoSkillProp == nil {
		t.Fatalf("missing auto_skill proposal in %+v", props)
	}
	for _, want := range []string{
		"Occurrences: 3\n",
		"LastSeen: 2026-11-22T10:00:00Z\n",
		"ReportDate: 2026-11-22\n",
		"    [latest occurrence 2026-11-22T10:00:00Z, count 3]\n    Day 3 observation.",
	} {
		if !strings.Contains(autoSkillProp.Body, want) {
			t.Errorf("updated proposal missing %q:\n%s", want, autoSkillProp.Body)
		}
	}
	// Prior occurrence footer must be replaced, not accumulated unboundedly.
	if strings.Contains(autoSkillProp.Body, "Day 2 observation.") {
		t.Errorf("prior latest occurrence was not replaced:\n%s", autoSkillProp.Body)
	}
	// Body indentation must still prevent forged headers in derived updates.
	if !isHarnessTargetProposal(root, *autoSkillProp) {
		t.Errorf("derived update broke harness target classification:\n%s", autoSkillProp.Body)
	}
}

func TestSystemAsksAndEvalGateProposalsDeduplicateInPlace(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := idleProject(t)
	now := runAt
	r := &run{o: runOpts(home, &bytes.Buffer{}), st: State{Date: now.Format("2006-01-02")}}
	r.o.Now = func() time.Time { return now }

	// fileNoTestAsk across two different branches updates one proposal.
	id1, _ := r.fileNoTestAsk(root, Task{Class: ClassDistill}, "work/auto-1")
	now = now.Add(time.Hour)
	id2, _ := r.fileNoTestAsk(root, Task{Class: ClassDistill}, "work/auto-2")
	if id1 == "failed" || id1 != id2 {
		t.Fatalf("fileNoTestAsk created duplicate: id1=%q id2=%q", id1, id2)
	}

	// fileAsk twice for same denied targets updates one proposal.
	a1, _ := r.fileAsk(root, Task{Class: ClassDistill, Denied: []string{"AGENTS.md"}})
	a2, _ := r.fileAsk(root, Task{Class: ClassDistill, Denied: []string{"AGENTS.md"}})
	if a1 == "failed" || a1 != a2 {
		t.Fatalf("fileAsk created duplicate: a1=%q a2=%q", a1, a2)
	}

	// fileEvalGateProposal without Task.ID twice for same class updates one proposal.
	e1 := r.fileEvalGateProposal(root, Task{Class: ClassDistill}, "work/auto-1", nil, 6, "holdout regressed")
	e2 := r.fileEvalGateProposal(root, Task{Class: ClassDistill}, "work/auto-2", nil, 6, "still regressed")
	if e1 == "failed" || e1 != e2 {
		t.Fatalf("fileEvalGateProposal created duplicate: e1=%q e2=%q", e1, e2)
	}

	if r.st.OpenAsks != 3 {
		t.Errorf("OpenAsks = %d, want 3", r.st.OpenAsks)
	}
	g := brain.Options{Home: home, Global: true}
	all, err := brain.List(g, brain.ListFilter{Kind: "proposal"})
	if err != nil || len(all) != 3 {
		t.Fatalf("stored proposals = %d (%v), want 3", len(all), err)
	}
}

func TestSweepConsolidatesDuplicatesAndRetiresStaleStillRegressingWithoutDeleting(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	now := runAt
	addAt := func(at time.Time, title, body string) string {
		t.Helper()
		id, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return at }}, brain.AddInput{
			Kind: "proposal", Status: "queued", Title: title, Body: strings.NewReader(body),
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	// Seed 5 duplicate still_regressing proposals for the same signal (simulating pre-fix accumulation).
	for i := 0; i < 5; i++ {
		day := now.Add(-time.Duration(5-i) * 24 * time.Hour)
		addAt(day,
			fmt.Sprintf("Auto, harness — still_regressing search_grep_low (%s)", day.Format("2006-01-02")),
			fmt.Sprintf("Target: harness\nClass: retro-lite\nProvenance: derived\nSignal: sig:global:search_grep_low\nActionScope: auto_skill\n\n    Observed still_regressing #%d.", i+1),
		)
	}
	// Seed 1 stale derived still_regressing proposal (>14d without recurrence -> TTL-retired).
	staleID := addAt(now.Add(-20*24*time.Hour),
		"Auto, harness — still_regressing retry_loops_elevated (2026-10-12)",
		"Target: harness\nClass: retro-lite\nProvenance: derived\nSignal: sig:global:retry_loops_elevated\nActionScope: auto_skill\n\n    Old still_regressing.",
	)
	// Seed 1 derived still_regressing proposal whose signal recovered in latest daily digest.
	recoveredID := addAt(now.Add(-2*24*time.Hour),
		"Auto, harness — still_regressing context_knee_rate",
		"Target: harness\nClass: retro-lite\nProvenance: derived\nSignal: sig:global:context_knee_rate\nActionScope: auto_skill\n\n    Recent still_regressing now recovered.",
	)
	if err := metrics.WriteLatestDailyDigest(home, metrics.DailyDigest{
		Day: now.Format("2006-01-02"),
		Actions: []metrics.DigestAppliedAction{{
			SignalID: "sig:global:context_knee_rate",
			Status:   metrics.StatusRecovered,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	// Seed 1 old (>30d) non-still_regressing operator proposal: MUST stay queued (negative control).
	operatorOldID := addAt(now.Add(-35*24*time.Hour),
		"Operator queued rule tweak",
		"Target: harness\n\nKeep operator proposals open.",
	)

	const totalSeeded = 8
	// Dry-run MUST NOT mutate brain.db.
	var dryOut bytes.Buffer
	dryOpts := runOpts(home, &dryOut)
	dryOpts.Env = &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")}
	if err := Run(dryOpts, true); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	g := brain.Options{Home: home, Global: true}
	if openBefore, _ := brain.List(g, brain.ListFilter{Kind: "proposal", Open: true}); len(openBefore) != totalSeeded {
		t.Fatalf("dry-run mutated open proposals: got %d, want %d", len(openBefore), totalSeeded)
	}

	// Real sweep consolidates duplicates and retires stale/recovered still_regressing without deleting rows.
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env = &fakeEnv{targets: targetsOf(idleProject(t)), usage: usageText("90%", "90%")}
	if err := Run(o, false); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "proposals: consolidated 4 duplicate(s), retired 2 stale still_regressing") {
		t.Errorf("missing consolidation summary in:\n%s", out.String())
	}

	// PRD R7: NEVER delete rows from brain.db — all 8 proposal records still exist.
	allAfter, err := brain.List(g, brain.ListFilter{Kind: "proposal"})
	if err != nil || len(allAfter) != totalSeeded {
		t.Fatalf("total proposals after consolidation = %d (%v), want %d (no deletes per R7)", len(allAfter), err, totalSeeded)
	}
	// Only 2 open proposals remain: 1 canonical search_grep_low survivor + 1 operatorOldID.
	openAfter, err := brain.List(g, brain.ListFilter{Kind: "proposal", Open: true})
	if err != nil || len(openAfter) != 2 {
		t.Fatalf("open proposals after consolidation = %d (%v), want 2: %+v", len(openAfter), err, openAfter)
	}
	var survivor *brain.Record
	foundOp := false
	for i := range openAfter {
		if openAfter[i].ID == operatorOldID {
			foundOp = true
		} else {
			survivor = &openAfter[i]
		}
	}
	if !foundOp || survivor == nil {
		t.Fatalf("unexpected surviving open proposals: %+v", openAfter)
	}
	if !strings.Contains(survivor.Body, "Occurrences: 5\n") || !strings.Contains(survivor.Body, "Consolidated duplicates:") {
		t.Errorf("canonical survivor missing summed occurrences/note:\n%s", survivor.Body)
	}
	for _, retiredID := range []string{staleID, recoveredID} {
		recs, _, err := brain.Get(g, []string{retiredID})
		if err != nil || len(recs) != 1 || recs[0].Status != "rejected" || !strings.Contains(recs[0].Body, "## Auto-consolidated") {
			t.Errorf("retired proposal %s = %+v (err=%v), want status=rejected with Auto-consolidated note", retiredID, recs, err)
		}
	}
}

func setAutoRecordColumn(t *testing.T, home, id, col, val string) {
	t.Helper()
	db, err := sql.Open("sqlite", brain.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE records SET `+col+` = ? WHERE id = ?`, val, id); err != nil {
		t.Fatal(err)
	}
}

func TestProposalDedupeClosedAndMemory(t *testing.T) {
	t.Parallel()

	refNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
	seedProposal := func(home, proj, title, body, status string, when time.Time) string {
		t.Helper()
		addStatus := status
		if strings.HasPrefix(status, "applied:") {
			addStatus = "queued"
		}
		id, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return when }}, brain.AddInput{
			Kind: "proposal", Status: addStatus, Title: title, Project: proj, Body: strings.NewReader(body),
		})
		if err != nil {
			t.Fatalf("seed proposal %q: %v", title, err)
		}
		if strings.HasPrefix(status, "applied:") {
			setAutoRecordColumn(t, home, id, "status", status)
		}
		return id
	}

	t.Run("active-memory-suppresses-1005-churn-while-retired-and-low-validity-do-not", func(t *testing.T) {
		home := t.TempDir()
		root := initGitRepo(t)
		memID, err := brain.MemoryAdd(
			brain.Options{Home: home, Dir: root, Now: func() time.Time { return refNow.Add(-2 * time.Hour) }},
			brain.MemoryEntry{
				Type:        "procedural",
				Name:        "preflight-gate-directory-sharding",
				Description: "In workflows/preflight_gate.py, preflight gate review and security subagents are automatically partitioned into directory-based shards (at most 20 files per shard) when base..HEAD diff exceeds 20 files. Non-first shards without markdown files run with --code, and workers in these shards must avoid running tests or builds.",
				Provenance:  "derived",
			},
			strings.NewReader("Directory sharding memory."),
		)
		if err != nil {
			t.Fatal(err)
		}
		retID, err := brain.MemoryAdd(
			brain.Options{Home: home, Dir: root, Now: func() time.Time { return refNow.Add(-2 * time.Hour) }},
			brain.MemoryEntry{
				Type:        "procedural",
				Name:        "retired-fastpath",
				Description: "Optimize PreInvocation hook latency fast-paths in internal/search to avoid full transcript copies",
				Provenance:  "derived",
			},
			strings.NewReader("Retired."),
		)
		if err != nil {
			t.Fatal(err)
		}
		retired := "retired"
		if err := brain.Edit(brain.Options{Home: home, Dir: root, Now: func() time.Time { return refNow }}, brain.EditInput{ID: retID, Status: &retired}); err != nil {
			t.Fatal(err)
		}
		lowID, err := brain.MemoryAdd(
			brain.Options{Home: home, Dir: root, Now: func() time.Time { return refNow.Add(-2 * time.Hour) }},
			brain.MemoryEntry{
				Type:        "procedural",
				Name:        "low-validity-add",
				Description: "Exempt git add with explicit pathspec and forbid git add all or dot in pre-commit hooks",
				Provenance:  "derived",
			},
			strings.NewReader("Low validity."),
		)
		if err != nil {
			t.Fatal(err)
		}
		setAutoRecordColumn(t, home, lowID, "validity", "0.25")

		r := &run{o: Options{Home: home, Now: func() time.Time { return refNow }}}
		gotID, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Update preflight gate review and security subagent directory sharding with --code",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Sharding rule.\n",
			Derived: true,
		})
		if err != nil || created || gotID != memID || r.st.OpenAsks != 0 {
			t.Fatalf("active memory suppression: gotID=%q want=%q created=%v openAsks=%d err=%v", gotID, memID, created, r.st.OpenAsks, err)
		}

		// Retired and low-validity memories do NOT suppress.
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Optimize PreInvocation hook latency fast-paths in internal/search",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Fast-path.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("retired memory suppressed proposal: created=%v err=%v", created, err)
		}
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Exempt git add with explicit pathspec and forbid git add all or dot",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Explicit pathspec.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("low-validity memory suppressed proposal: created=%v err=%v", created, err)
		}
		// Unrelated short 4-token title sharing common words with long MEMORY-* description stays kept.
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Review builds on markdown files",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Check markdown.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("unrelated short proposal false-suppressed by long memory description: created=%v err=%v", created, err)
		}
	})

	t.Run("rejected-applied-sim-and-open-dream-dedup", func(t *testing.T) {
		home := t.TempDir()
		root := initGitRepo(t)
		r := &run{o: Options{Home: home, Now: func() time.Time { return refNow }}}

		// 1. Rejected within 14d suppresses without inserting; >= 14d unlocks.
		rejRecent := seedProposal(home, root,
			"Dream, project — Auto-shard preflight gate review and security subagents by directory for large diffs",
			"Target: project\n\n    Auto shard.\n", "rejected", refNow.Add(-13*24*time.Hour),
		)
		id1, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Update preflight gate review and security subagent directory sharding with --code",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Directory sharding.\n",
			Derived: true,
		})
		if err != nil || created || id1 != rejRecent {
			t.Fatalf("recent rejected did not suppress: id=%q want=%q created=%v err=%v", id1, rejRecent, created, err)
		}

		seedProposal(home, root,
			"Dream, project — Configure cloud run concurrency flags for staging",
			"Target: project\n\n    Set concurrency.\n", "rejected", refNow.Add(-14*24*time.Hour),
		)
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Configure cloud run concurrency flags for staging deployment",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Set concurrency.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("expired rejected (14d) still suppressed: created=%v err=%v", created, err)
		}

		// 2. Project applied:<sha> suppresses for 14d and unlocks at >= 14d.
		appProj := seedProposal(home, root,
			"Dream, project — Preflight gate documentation for directory auto-sharding over 20 files",
			"Target: project\n\n    Doc sharding.\n", "applied:3b263323", refNow.Add(-10*24*time.Hour),
		)
		id2, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Document preflight gate directory auto-sharding over 20 files",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Doc sharding.\n",
			Derived: true,
		})
		if err != nil || created || id2 != appProj {
			t.Fatalf("recent applied project did not suppress: id=%q want=%q created=%v err=%v", id2, appProj, created, err)
		}
		seedProposal(home, root,
			"Dream, project — Prune expired local artifact directories weekly",
			"Target: project\n\n    Prune.\n", "applied:deadbeef", refNow.Add(-14*24*time.Hour),
		)
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — Prune expired local artifact directories weekly on linux",
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Prune.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("expired applied project (14d) suppressed: created=%v err=%v", created, err)
		}

		// 3. Harness applied:<sha> suppresses under 7d, unlocks at >= 7d or on SIM still_regressing.
		appHarn := seedProposal(home, root,
			"Dream, harness — Cap parallel builder slice size to prevent budget exhaust",
			"Target: harness\n\n    Cap slice.\n", "applied:3b263323", refNow.Add(-6*24*time.Hour),
		)
		id3, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, harness — Cap parallel builder slice size to avoid budget exhaustion",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\n\n    Cap slice.\n",
			Derived: true,
		})
		if err != nil || created || id3 != appHarn {
			t.Fatalf("recent applied harness did not suppress: id=%q want=%q created=%v err=%v", id3, appHarn, created, err)
		}
		appHarnSim := seedProposal(home, root,
			"Dream, harness — Tighten watchdog timeout recovery guidance",
			"Target: harness\nSignal: sig:global:wd_timeout\n\n    Watchdog.\n", "applied:1122334", refNow.Add(-24*time.Hour),
		)
		if _, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "watchdog timeout", MechanismClass: "prompt_guidance", SourceKind: "auto_harness_edit",
			ProposalID: appHarnSim, CommitSHA: "1122334", PolicyModel: "gemini-4-neon-high",
			What: "tighten watchdog", EvalVerdict: "kept", FieldStatus: "still_regressing", Provenance: "derived", Now: refNow,
		}); err != nil {
			t.Fatal(err)
		}
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, harness — Tighten watchdog timeout recovery guidance",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\n\n    Retry watchdog.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("SIM still_regressing did not unlock harness applied proposal: created=%v err=%v", created, err)
		}

		// 4. Existing open "Dream, ..." proposal suppresses WITHOUT mutating Dream proposal body.
		dreamOrigBody := "Dream of ~/repo, 2026-11-30.\n\nTarget: harness   Kind: rule   File: rules/git.md\n\n    Original dream body."
		dreamID := seedProposal(home, root,
			"Dream, harness — Enforce ranged reads and honor read-ledger hints",
			dreamOrigBody, "queued", refNow.Add(-time.Hour),
		)
		id4, created, err := r.upsertProposal(proposalSpec{
			Project:    root,
			Title:      "Auto, harness — Enforce ranged reads and honor read-ledger hints across sessions",
			Body:       "Target: harness\nClass: retro-lite\nProvenance: derived\n\n    Should not mutate dream.\n",
			UpdateBody: "Should not mutate dream.",
			Derived:    true,
		})
		if err != nil || created || id4 != dreamID {
			t.Fatalf("open dream proposal did not suppress: id=%q want=%q created=%v err=%v", id4, dreamID, created, err)
		}
		recs, _, gerr := brain.Get(brain.Options{Home: home, Global: true}, []string{dreamID})
		if gerr != nil || len(recs) != 1 || recs[0].Body != dreamOrigBody {
			t.Fatalf("open dream proposal was mutated: err=%v body=%q", gerr, recs[0].Body)
		}

		// 5. Distinct ActionScope stays separate (must not over-dedupe).
		seedProposal(home, root,
			"Auto, harness — Fix structural regression in code files",
			"Target: harness\nActionScope: propose_only\n\n    Propose only.\n", "rejected", refNow.Add(-24*time.Hour),
		)
		if _, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, harness — Fix structural regression in code files",
			Body:    "Target: harness\nActionScope: auto_skill\nProvenance: derived\n\n    Skill edit.\n",
			Derived: true,
		}); err != nil || !created {
			t.Fatalf("different ActionScope should not be suppressed: created=%v err=%v", created, err)
		}
	})
}

func TestTodoLogSyncCleanVsDirtyGitBehavior(t *testing.T) {
	t.Parallel()

	t.Run("clean-main-syncs-and-commits-auto-log-while-dirty-and-non-main-skip", func(t *testing.T) {
		home := t.TempDir()
		writeConfig(t, home, validConfig)

		// Clean main repo with TODO.md and an open proposal.
		cleanRepo := idleProject(t)
		git(t, cleanRepo, "config", "user.name", "Auto Tester")
		git(t, cleanRepo, "config", "user.email", "auto@example.com")
		writeTree(t, cleanRepo, "TODO.md", "# TODO\n\n## Now\n\n- [ ] Keep human item\n\n## Next\n\n## Backlog\n")
		git(t, cleanRepo, "add", "TODO.md")
		git(t, cleanRepo, "commit", "-q", "-m", "add TODO")
		git(t, cleanRepo, "push", "-q")
		backdate(t, cleanRepo)

		// Dirty main repo with TODO.md and an open proposal.
		dirtyRepo := idleProject(t)
		writeTree(t, dirtyRepo, "TODO.md", "# TODO\n\n## Now\n\n- [ ] Dirty repo item\n\n## Next\n\n## Backlog\n")
		git(t, dirtyRepo, "add", "TODO.md")
		git(t, dirtyRepo, "commit", "-q", "-m", "add TODO")
		git(t, dirtyRepo, "push", "-q")
		backdate(t, dirtyRepo)
		writeTree(t, dirtyRepo, "main.go", "package main\n// dirty\n")

		// Non-main branch repo with TODO.md and an open proposal.
		branchRepo := idleProject(t)
		writeTree(t, branchRepo, "TODO.md", "# TODO\n\n## Now\n\n- [ ] Branch repo item\n\n## Next\n\n## Backlog\n")
		git(t, branchRepo, "add", "TODO.md")
		git(t, branchRepo, "commit", "-q", "-m", "add TODO")
		git(t, branchRepo, "push", "-q")
		git(t, branchRepo, "checkout", "-q", "-b", "feat/topic")
		backdate(t, branchRepo)

		for _, rp := range []string{cleanRepo, dirtyRepo, branchRepo} {
			if _, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt.Add(-time.Hour) }}, brain.AddInput{
				Kind: "proposal", Status: "queued", Project: rp,
				Title: "Auto, project — Verify inputs in " + filepath.Base(rp),
				Body:  strings.NewReader("Target: project\nClass: retro-lite\nProvenance: derived\n\n    Verify.\n"),
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Record an auto applied log entry on cleanRepo via run + sweep, exercising Run end-to-end.
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Env = &fakeEnv{targets: targetsOf(cleanRepo, dirtyRepo, branchRepo), usage: usageText("90%", "90%")}
		// Also test noteAutoAppliedLog directly by simulating apply on cleanRepo inside a sweep, or run sweep directly:
		r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(line string) { out.WriteString(line + "\n") }, st: State{Date: runAt.Format("2006-01-02")}}
		r.noteAutoAppliedLog(cleanRepo, Task{Class: ClassDistill, ID: "PROPOSAL-2026-11-01-0900-test"}, isolate.WorkerResult{}, "abc1234")
		r.sweep()
		if r.failed {
			t.Fatalf("sweep failed unexpectedly:\n%s", out.String())
		}

		// cleanRepo has updated TODO.md, [auto] LOG.md, and clean git commit chore(fyr): sync TODO and LOG.
		todoClean, _ := os.ReadFile(filepath.Join(cleanRepo, "TODO.md"))
		if !strings.Contains(string(todoClean), "- [ ] Keep human item") || !strings.Contains(string(todoClean), "Auto / Proposals") {
			t.Errorf("cleanRepo TODO.md not synced:\n%s", string(todoClean))
		}
		logClean, _ := os.ReadFile(filepath.Join(cleanRepo, "LOG.md"))
		if !strings.Contains(string(logClean), "[auto]") || !strings.Contains(string(logClean), "abc1234") {
			t.Errorf("cleanRepo LOG.md missing [auto] entry:\n%s", string(logClean))
		}
		if subj := git(t, cleanRepo, "log", "-1", "--format=%s"); subj != "chore(fyr): sync TODO and LOG" {
			t.Errorf("cleanRepo commit subject = %q", subj)
		}
		if tr := git(t, cleanRepo, "log", "-1", "--format=%(trailers)"); tr != "" {
			t.Errorf("cleanRepo commit had trailers: %q", tr)
		}
		if dirty, err := trail.Dirty(cleanRepo); err != nil || dirty {
			t.Errorf("cleanRepo dirty after sync: dirty=%v err=%v", dirty, err)
		}

		// dirtyRepo and branchRepo stayed untouched.
		todoDirty, _ := os.ReadFile(filepath.Join(dirtyRepo, "TODO.md"))
		if strings.Contains(string(todoDirty), "Auto / Proposals") {
			t.Errorf("dirtyRepo TODO.md was mutated:\n%s", string(todoDirty))
		}
		if _, err := os.Stat(filepath.Join(dirtyRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("dirtyRepo LOG.md should not exist")
		}
		todoBranch, _ := os.ReadFile(filepath.Join(branchRepo, "TODO.md"))
		if strings.Contains(string(todoBranch), "Auto / Proposals") {
			t.Errorf("branchRepo TODO.md was mutated:\n%s", string(todoBranch))
		}
		if _, err := os.Stat(filepath.Join(branchRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("branchRepo LOG.md should not exist")
		}
	})

	t.Run("symlink-refusal-isolated-per-workspace", func(t *testing.T) {
		home := t.TempDir()
		writeConfig(t, home, validConfig)

		symRepo := idleProject(t)
		outside := filepath.Join(t.TempDir(), "outside.md")
		if err := os.WriteFile(outside, []byte("untouched\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(symRepo, "TODO.md")); err != nil {
			t.Fatal(err)
		}

		cleanRepo := idleProject(t)
		writeTree(t, cleanRepo, "TODO.md", "# TODO\n\n## Now\n\n- [ ] Clean task\n\n## Next\n\n## Backlog\n")
		git(t, cleanRepo, "add", "TODO.md")
		git(t, cleanRepo, "commit", "-q", "-m", "add TODO")
		git(t, cleanRepo, "push", "-q")
		backdate(t, cleanRepo)
		if _, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt.Add(-time.Hour) }}, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: cleanRepo,
			Title: "Auto, project — Clean repo rule",
			Body:  strings.NewReader("Target: project\n\n    Clean.\n"),
		}); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Env = &fakeEnv{targets: targetsOf(symRepo, cleanRepo), usage: usageText("90%", "90%")}
		err := Run(o, false)
		if err == nil {
			t.Fatalf("expected non-nil error when symlink workspace failed; out=\n%s", out.String())
		}
		data, _ := os.ReadFile(outside)
		if string(data) != "untouched\n" {
			t.Errorf("symlink target mutated: %q", string(data))
		}
		// Other clean workspace MUST still sync and commit cleanly!
		todoClean, _ := os.ReadFile(filepath.Join(cleanRepo, "TODO.md"))
		if !strings.Contains(string(todoClean), "Clean repo rule") {
			t.Errorf("cleanRepo failed to sync after earlier symlink refusal:\n%s\nout:\n%s", string(todoClean), out.String())
		}
		if subj := git(t, cleanRepo, "log", "-1", "--format=%s"); subj != "chore(fyr): sync TODO and LOG" {
			t.Errorf("cleanRepo commit subject = %q", subj)
		}
	})
}

func TestUpsertProposalRedactsTitleAndFailsClosedOnListError(t *testing.T) {
	t.Parallel()

	refNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)

	t.Run("redacts secret in proposal title and auto log entry", func(t *testing.T) {
		home := t.TempDir()
		root := initGitRepo(t)
		tok := "gh" + "p_FAKEPROPOSALTITLE12345"
		r := &run{o: Options{Home: home, Now: func() time.Time { return refNow }}}
		id, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — avoid token " + tok,
			Body:    "Target: project\nClass: retro-lite\nProvenance: derived\n\n    Safe body.\n",
			Derived: true,
		})
		if err != nil || !created {
			t.Fatalf("upsertProposal: id=%q created=%v err=%v", id, created, err)
		}
		recs, _, err := brain.Get(brain.Options{Home: home, Global: true}, []string{id})
		if err != nil || len(recs) != 1 {
			t.Fatalf("brain.Get: recs=%+v err=%v", recs, err)
		}
		if strings.Contains(recs[0].Title, tok) || !strings.Contains(recs[0].Title, "[redacted by fyr]") {
			t.Fatalf("stored proposal title leaked secret or missed redaction: %q", recs[0].Title)
		}
		if entry := r.autoLogs[filepath.Clean(root)]; entry == nil || strings.Contains(entry.Summary, tok) {
			t.Fatalf("autoLogs summary leaked secret or nil: %+v", entry)
		}
	})

	t.Run("corrupt brain.db fails closed instead of inserting duplicate", func(t *testing.T) {
		home := t.TempDir()
		root := initGitRepo(t)
		dbPath := brain.Path(home)
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, []byte("not-a-sqlite-db"), 0o600); err != nil {
			t.Fatal(err)
		}
		g := brain.Options{Home: home, Global: true, Now: func() time.Time { return refNow }}
		if _, _, err := autoDedupeAllProposals(home, g); err == nil {
			t.Fatal("autoDedupeAllProposals swallowed corrupt brain.db error")
		}
		r := &run{o: Options{Home: home, Now: func() time.Time { return refNow }}}
		_, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, project — handle corrupt store",
			Body:    "Target: project\n",
			Derived: true,
		})
		if err == nil || created {
			t.Fatalf("expected error on corrupt brain.db, got created=%v err=%v", created, err)
		}
	})
}
