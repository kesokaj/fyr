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
	seedProposal := func(t *testing.T, home, proj, title, body, status string, when time.Time) string {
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
		t.Parallel()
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
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		r := &run{o: Options{Home: home, Now: func() time.Time { return refNow }}}

		// 1. Rejected within 14d suppresses without inserting; >= 14d unlocks.
		rejRecent := seedProposal(t, home, root,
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

		seedProposal(t, home, root,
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
		appProj := seedProposal(t, home, root,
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
		seedProposal(t, home, root,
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
		appHarn := seedProposal(t, home, root,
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
		appHarnSim := seedProposal(t, home, root,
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
		dreamID := seedProposal(t, home, root,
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
		seedProposal(t, home, root,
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
		t.Parallel()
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
		// Also test noteAutoAppliedLog directly by simulating apply on cleanRepo and dirtyRepo inside a sweep:
		r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(line string) { out.WriteString(line + "\n") }, st: State{Date: runAt.Format("2006-01-02")}}
		r.noteAutoAppliedLog(cleanRepo, Task{Class: ClassDistill, ID: "PROPOSAL-2026-11-01-0900-test"}, isolate.WorkerResult{}, "abc1234")
		r.noteAutoAppliedLog(dirtyRepo, Task{Class: ClassDistill, ID: "PROPOSAL-2026-11-01-0901-dirty"}, isolate.WorkerResult{}, "def5678")
		r.sweep()
		if r.failed {
			t.Fatalf("sweep failed unexpectedly:\n%s", out.String())
		}

		// cleanRepo has DREAM.md, untouched TODO.md, zero LOG.md on disk, [auto] DB activity_log row, and clean git commit chore(fyr): sync DREAM and TODO.
		todoClean, _ := os.ReadFile(filepath.Join(cleanRepo, "TODO.md"))
		if !strings.Contains(string(todoClean), "- [ ] Keep human item") || strings.Contains(string(todoClean), "Auto / Proposals") {
			t.Errorf("cleanRepo TODO.md unexpected:\n%s", string(todoClean))
		}
		dreamClean, _ := os.ReadFile(filepath.Join(cleanRepo, "DREAM.md"))
		if !strings.Contains(string(dreamClean), "Auto / Proposals") || !strings.Contains(string(dreamClean), "Verify inputs") {
			t.Errorf("cleanRepo DREAM.md not synced:\n%s", string(dreamClean))
		}
		if _, err := os.Stat(filepath.Join(cleanRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("cleanRepo LOG.md should not exist on disk")
		}
		cleanLogs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: cleanRepo}, brain.ActivityLogQuery{})
		if err != nil || len(cleanLogs) != 1 || cleanLogs[0].Tag != "auto" || !strings.Contains(cleanLogs[0].Summary, "abc1234") {
			t.Errorf("cleanRepo activity_log missing [auto] entry: logs=%+v err=%v", cleanLogs, err)
		}
		if subj := git(t, cleanRepo, "log", "-1", "--format=%s"); subj != "chore(fyr): sync DREAM and TODO" {
			t.Errorf("cleanRepo commit subject = %q", subj)
		}
		if !strings.Contains(out.String(), "todo-sync: committed DREAM/TODO") || strings.Contains(out.String(), "committed DREAM/TODO/LOG") {
			t.Errorf("unexpected sweep log output:\n%s", out.String())
		}
		if tr := git(t, cleanRepo, "log", "-1", "--format=%(trailers)"); tr != "" {
			t.Errorf("cleanRepo commit had trailers: %q", tr)
		}
		if dirty, err := trail.Dirty(cleanRepo); err != nil || dirty {
			t.Errorf("cleanRepo dirty after sync: dirty=%v err=%v", dirty, err)
		}

		// dirtyRepo and branchRepo stayed untouched in Git; dirtyRepo persisted its [auto] activity_log row in brain.db.
		if _, err := os.Stat(filepath.Join(dirtyRepo, "DREAM.md")); !os.IsNotExist(err) {
			t.Error("dirtyRepo DREAM.md should not exist")
		}
		if _, err := os.Stat(filepath.Join(dirtyRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("dirtyRepo LOG.md should not exist")
		}
		dirtyLogs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: dirtyRepo}, brain.ActivityLogQuery{})
		if err != nil || len(dirtyLogs) != 1 || dirtyLogs[0].Tag != "auto" || !strings.Contains(dirtyLogs[0].Summary, "def5678") {
			t.Errorf("dirtyRepo activity_log missing [auto] entry: logs=%+v err=%v", dirtyLogs, err)
		}
		if _, err := os.Stat(filepath.Join(branchRepo, "DREAM.md")); !os.IsNotExist(err) {
			t.Error("branchRepo DREAM.md should not exist")
		}
		if _, err := os.Stat(filepath.Join(branchRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("branchRepo LOG.md should not exist")
		}
	})

	t.Run("symlink-refusal-isolated-per-workspace", func(t *testing.T) {
		t.Parallel()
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
		dreamClean, _ := os.ReadFile(filepath.Join(cleanRepo, "DREAM.md"))
		if !strings.Contains(string(dreamClean), "Clean repo rule") {
			t.Errorf("cleanRepo failed to sync after earlier symlink refusal:\n%s\nout:\n%s", string(dreamClean), out.String())
		}
		if subj := git(t, cleanRepo, "log", "-1", "--format=%s"); subj != "chore(fyr): sync DREAM and TODO" {
			t.Errorf("cleanRepo commit subject = %q", subj)
		}
		if _, err := os.Stat(filepath.Join(cleanRepo, "LOG.md")); !os.IsNotExist(err) {
			t.Error("cleanRepo LOG.md should not exist on disk")
		}
	})
}

func TestUpsertProposalRedactsTitleAndFailsClosedOnListError(t *testing.T) {
	t.Parallel()

	refNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)

	t.Run("redacts secret in proposal title and auto log entry", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		tok := strings.Join([]string{"gh", "p_FAKEPROPOSALTITLE12345"}, "")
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
		t.Parallel()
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

func TestConsolidateProposalsGeneralTTLAndRetiredTargets(t *testing.T) {
	t.Parallel()

	t.Run("general-TTL-operator-isolation-unified-dream-auto-and-R7", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		harnessRepo := idleProject(t)
		writeTree(t, harnessRepo, "context/AGENTS.md", "# AGENTS\n")
		writeTree(t, harnessRepo, "skills/live-skill/SKILL.md", "---\nname: live-skill\ndescription: live\n---\n")
		git(t, harnessRepo, "add", ".")
		git(t, harnessRepo, "commit", "-q", "-m", "harness layout")
		git(t, harnessRepo, "push", "-q")
		backdate(t, harnessRepo)

		now := runAt
		addAt := func(at time.Time, title, body string) string {
			t.Helper()
			id, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return at }}, brain.AddInput{
				Kind: "proposal", Status: "queued", Project: harnessRepo, Title: title, Body: strings.NewReader(body),
			})
			if err != nil {
				t.Fatal(err)
			}
			return id
		}

		// 1. >30d stale Auto, Dream, and auto ask proposals expire; Date-only fallback expires at UTC midnight >30d.
		staleAutoID := addAt(now.Add(-31*24*time.Hour),
			"Auto, project — old unused rule",
			"Target: project\nClass: retro-lite\nProvenance: derived\n\n    Old auto.",
		)
		staleDreamID := addAt(now.Add(-35*24*time.Hour),
			"Dream, project — old dream insight",
			"Dream of ~/repo, 2026-09-20.\n\nTarget: project   Kind: rule   File: docs/old.md\n\n    Old dream.",
		)
		staleAskID := addAt(now.Add(-32*24*time.Hour),
			"auto ask: distill missing test",
			"Target: project\n\n    Ask.",
		)
		staleDateFallbackID := addAt(now.Add(-5*24*time.Hour),
			"Auto, project — date fallback stale",
			"Target: project\nProvenance: derived\n\n    Date fallback.",
		)
		setAutoRecordColumn(t, home, staleDateFallbackID, "updated", "")
		setAutoRecordColumn(t, home, staleDateFallbackID, "date", now.Add(-31*24*time.Hour).UTC().Format("2006-01-02"))

		// 2. LastSeen header overrides old Updated/Date (fresh LastSeen stays queued); zero time skips expiry fail-safely.
		freshLastSeenID := addAt(now.Add(-45*24*time.Hour),
			"Auto, project — recent LastSeen overrides old Created",
			fmt.Sprintf("Target: project\nProvenance: derived\nLastSeen: %s\n\n    Still recurring.", now.Add(-5*24*time.Hour).UTC().Format(time.RFC3339)),
		)
		zeroTimeID := addAt(now.Add(-45*24*time.Hour),
			"Auto, project — zero timestamp fail-safe",
			"Target: project\nProvenance: derived\n\n    No time.",
		)
		setAutoRecordColumn(t, home, zeroTimeID, "updated", "")
		setAutoRecordColumn(t, home, zeroTimeID, "date", "")

		// 3. Operator-authored proposals NEVER TTL-expire and NEVER merge into Auto/Dream groups.
		opRuleID := addAt(now.Add(-60*24*time.Hour),
			"Operator tighten live-skill rule",
			"Target: harness\nFile: skills/live-skill/SKILL.md\n\nOperator copy.",
		)

		// 4. Unified Auto + Dream consolidation bucket (matching Dream and Auto proposals consolidate cleanly, while operator stays separate).
		dreamDupID := addAt(now.Add(-4*24*time.Hour),
			"Dream, harness — tighten live-skill",
			"Dream of ~/repo, 2026-10-28.\n\nTarget: harness   Kind: skill   File: skills/live-skill/SKILL.md\nActionScope: auto_skill\n\n    Dream insight.",
		)
		autoDupID := addAt(now.Add(-2*24*time.Hour),
			"Auto, harness — improve live-skill workflow",
			"Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: auto_skill\nFile: ./skills/live-skill/SKILL.md/\n\n    Auto insight.",
		)

		// 5. Missing File skill/workflow under harnessRoot expires (<30d), while skill-creation proposal stays open.
		missingSkillFileID := addAt(now.Add(-2*24*time.Hour),
			"Dream, harness — fix deleted skill",
			"Dream of ~/repo, 2026-10-30.\n\nTarget: harness   Kind: skill   File: skills/deleted-skill/SKILL.md\n\n    Also cites skills/live-skill/SKILL.md.",
		)
		missingWorkflowFileID := addAt(now.Add(-2*24*time.Hour),
			"Auto, harness — fix deleted workflow",
			"Target: harness\nProvenance: derived\nFile: workflows/deleted_gate.py\n\n    Also cites skills/live-skill/SKILL.md.",
		)
		draftSkillID := addAt(now.Add(-2*24*time.Hour),
			"Dream, harness — draft skills for repo",
			"Dream of ~/repo, 2026-10-30.\n\nTarget: harness   Kind: skill   File: skills/brand-new/SKILL.md\n\n    Draft new skill.",
		)

		const totalSeeded = 12
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Env = &fakeEnv{targets: targetsOf(harnessRepo), usage: usageText("90%", "90%")}
		r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(s string) { out.WriteString(s + "\n") }, st: State{Date: now.Format("2006-01-02")}}
		r.consolidateProposals(targetsOf(harnessRepo))

		g := brain.Options{Home: home, Global: true}
		allAfter, err := brain.List(g, brain.ListFilter{Kind: "proposal"})
		if err != nil || len(allAfter) != totalSeeded {
			t.Fatalf("PRD R7 violation: total proposals = %d (%v), want %d", len(allAfter), err, totalSeeded)
		}

		// Expect rejected with ## Auto-consolidated + R7 note.
		for _, id := range []string{staleAutoID, staleDreamID, staleAskID, staleDateFallbackID, missingSkillFileID, missingWorkflowFileID, dreamDupID} {
			recs, _, gerr := brain.Get(g, []string{id})
			if gerr != nil || len(recs) != 1 || recs[0].Status != "rejected" || !strings.Contains(recs[0].Body, "## Auto-consolidated") || !strings.Contains(recs[0].Body, "preserved per R7") {
				t.Errorf("proposal %s = %+v (err=%v), want rejected with ## Auto-consolidated ... preserved per R7", id, recs, gerr)
			}
		}
		// Expect still queued.
		for _, id := range []string{freshLastSeenID, zeroTimeID, opRuleID, autoDupID, draftSkillID} {
			recs, _, gerr := brain.Get(g, []string{id})
			if gerr != nil || len(recs) != 1 || recs[0].Status != "queued" {
				t.Errorf("proposal %s = %+v (err=%v), want queued", id, recs, gerr)
			}
		}
		if !strings.Contains(out.String(), "retired 4 stale (>30d)") || !strings.Contains(out.String(), "retired 2 missing/retired target(s)") {
			t.Errorf("consolidation log missing general TTL / missing target counts:\n%s", out.String())
		}
	})

	t.Run("retired-targets-always-expire-even-without-harnessRoot", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		proj := idleProject(t)
		now := runAt
		g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now.Add(-time.Hour) }}
		var retiredIDs []string
		for _, tgt := range []string{"skills/fyr-preflight", "workflows/preflight_gate.py", "skills/fyr-feedback-log", "skills/fyr-harness-audit"} {
			id, err := brain.Add(g, brain.AddInput{
				Kind: "proposal", Status: "queued", Project: proj,
				Title: "Dream, harness — update " + tgt,
				Body:  strings.NewReader("Target: harness\n\nUpdate `" + tgt + "`."),
			})
			if err != nil {
				t.Fatal(err)
			}
			retiredIDs = append(retiredIDs, id)
		}
		nonRetiredID, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: proj,
			Title: "Dream, harness — update skills/custom-only/SKILL.md",
			Body:  strings.NewReader("Target: harness\n\nUpdate `skills/custom-only/SKILL.md`."),
		})
		if err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		o := runOpts(home, &out)
		r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(s string) { out.WriteString(s + "\n") }, st: State{Date: now.Format("2006-01-02")}}
		r.consolidateProposals(targetsOf(proj)) // proj has NO harness tree -> harnessRoot == ""

		for _, id := range retiredIDs {
			recs, _, _ := brain.Get(g, []string{id})
			if len(recs) != 1 || recs[0].Status != "rejected" {
				t.Errorf("retired target proposal %s = %+v, want rejected without harnessRoot", id, recs)
			}
		}
		if recs, _, _ := brain.Get(g, []string{nonRetiredID}); len(recs) != 1 || recs[0].Status != "queued" {
			t.Errorf("non-retired missing skill expired without harnessRoot: %+v", recs)
		}
	})
}

func TestProposalTargetFileDedupe(t *testing.T) {
	t.Parallel()

	// 1. Key precedence: systemAskDedupeKey -> evalGateDedupeKey -> file -> signal -> still-regressing -> title.
	askRec := brain.Record{
		Project: "/repo",
		Title:   "auto ask: distill in repo denied (AGENTS.md)",
		Body:    "Target: harness\nFile: skills/alpha/SKILL.md\n",
	}
	if k := proposalDedupeKey(askRec); !strings.HasPrefix(k, "ask:denied|") {
		t.Errorf("systemAskDedupeKey precedence broken: got %q", k)
	}
	gateRec := brain.Record{
		Title: "Auto, harness — harness-edit not kept (work/auto-1)",
		Body:  "Target: harness\nFile: skills/alpha/SKILL.md\n",
	}
	if k := proposalDedupeKey(gateRec); !strings.HasPrefix(k, "eval-gate|") {
		t.Errorf("evalGateDedupeKey precedence broken: got %q", k)
	}
	fileBeatsSig := brain.Record{
		Title: "Auto, harness — different title 1",
		Body:  "Dream of ~/repo, 2026-11-30.\n\nTarget: harness   Kind: skill   File: `./Skills/Golang/SKILL.md/`\nActionScope: auto_skill\nSignal: sig:global:search_grep_low\n\n    still_regressing.",
	}
	fileBeatsSig2 := brain.Record{
		Title: "Dream, harness — completely different title 2",
		Body:  "Target: harness\nFile: `skills/golang/SKILL.md`\nActionScope: auto_skill\nSignal: sig:global:other_signal\n\n    Body.",
	}
	k1, k2 := proposalDedupeKey(fileBeatsSig), proposalDedupeKey(fileBeatsSig2)
	if k1 != "file|harness|auto_skill|skills/golang/skill.md" || k1 != k2 {
		t.Errorf("file precedence keys = (%q, %q), want equal file|harness|auto_skill|skills/golang/skill.md", k1, k2)
	}
	// Different actionScope stays distinct.
	opCode := brain.Record{
		Title: "Auto, harness — operator code",
		Body:  "Target: harness\nFile: skills/golang/SKILL.md\nActionScope: operator_code\n",
	}
	if k3 := proposalDedupeKey(opCode); k3 == k1 || k3 != "file|harness|operator_code|skills/golang/skill.md" {
		t.Errorf("operator_code file key = %q, want distinct from %q", k3, k1)
	}
	// Generic root falls through to signal/title.
	genericFile := brain.Record{
		Title: "Auto, harness — generic skills",
		Body:  "Target: harness\nFile: skills/\nSignal: sig:global:search_grep_low\n",
	}
	if kg := proposalDedupeKey(genericFile); !strings.HasPrefix(kg, "signal|harness|sig:global:search_grep_low|") {
		t.Errorf("generic File: skills/ did not fall through to signal: %q", kg)
	}

	// 2. upsertProposal: open Dream proposal suppresses matching File without mutating Dream body;
	// rejected proposal targeting same File does NOT block a fresh proposal with different title.
	home := t.TempDir()
	root := initGitRepo(t)
	now := runAt
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
	dreamBody := "Dream of ~/repo, 2026-11-30.\n\nTarget: harness   Kind: skill   File: skills/alpha/SKILL.md\nActionScope: auto_skill\n\n    Original dream."
	dreamID, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: root,
		Title: "Dream, harness — alpha skill improvements",
		Body:  strings.NewReader(dreamBody),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &run{o: Options{Home: home, Repo: root, Now: func() time.Time { return now }}}
	gotID, created, err := r.upsertProposal(proposalSpec{
		Project: root,
		Title:   "Auto, harness — completely reworded alpha observation",
		Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: auto_skill\nFile: ./skills/alpha/SKILL.md/\n\n    Auto body.",
		Derived: true,
	})
	if err != nil || created || gotID != dreamID {
		t.Fatalf("open Dream file dedupe: gotID=%q want=%q created=%v err=%v", gotID, dreamID, created, err)
	}
	if recs, _, _ := brain.Get(g, []string{dreamID}); len(recs) != 1 || recs[0].Body != dreamBody {
		t.Errorf("open Dream body mutated: %+v", recs)
	}

	// Rejected proposal for skills/beta/SKILL.md must NOT block a fresh proposal with a different title targeting skills/beta/SKILL.md.
	if _, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "rejected", Project: root,
		Title: "Dream, harness — old beta formatting idea",
		Body:  strings.NewReader("Target: harness\nFile: skills/beta/SKILL.md\n\n    Old idea."),
	}); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.upsertProposal(proposalSpec{
		Project: root,
		Title:   "Auto, harness — fix beta command validation failure",
		Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nFile: skills/beta/SKILL.md\n\n    Fresh distinct issue.",
		Derived: true,
	}); err != nil || !created {
		t.Fatalf("rejected proposal blocked fresh proposal on same file: created=%v err=%v", created, err)
	}
}

func TestConsolidateProposalsOperatorAndProjectIsolation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeConfig(t, home, validConfig)
	harnessRepo := idleProject(t)
	writeTree(t, harnessRepo, "context/AGENTS.md", "# AGENTS\n")
	writeTree(t, harnessRepo, "skills/golang/SKILL.md", "---\nname: golang\ndescription: go\n---\n")
	git(t, harnessRepo, "add", ".")
	git(t, harnessRepo, "commit", "-q", "-m", "harness")
	git(t, harnessRepo, "push", "-q")
	backdate(t, harnessRepo)

	consumerRepo := idleProject(t)
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt.Add(-time.Hour) }}

	// (a) Operator proposal with missing AND retired target stays queued.
	opMissingID, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: harnessRepo,
		Title: "Operator migrate legacy preflight gate",
		Body:  strings.NewReader("Target: harness\nFile: workflows/preflight_gate.py\n\nKeep operator task open."),
	})
	if err != nil {
		t.Fatal(err)
	}
	// (b) Consumer Target: project proposal naming consumer-only workflows/custom.py & skills/custom stays queued.
	projCustomID, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: consumerRepo,
		Title: "Auto, project — update consumer custom workflow",
		Body:  strings.NewReader("Target: project\nClass: retro-lite\nProvenance: derived\nFile: workflows/custom.py\n\nAlso inspect skills/custom/SKILL.md and workflows/preflight_gate.py."),
	})
	if err != nil {
		t.Fatal(err)
	}
	// (c) Two distinct operator proposals sharing File: skills/golang/SKILL.md both stay open.
	opGo1, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: harnessRepo,
		Title: "Operator golang error wrapping rule",
		Body:  strings.NewReader("Target: harness\nFile: skills/golang/SKILL.md\n\nFirst operator proposal."),
	})
	if err != nil {
		t.Fatal(err)
	}
	opGo2, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: harnessRepo,
		Title: "Operator golang race flag reminder",
		Body:  strings.NewReader("Target: harness\nFile: skills/golang/SKILL.md\n\nSecond distinct operator proposal."),
	})
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	o := runOpts(home, &out)
	r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(s string) { out.WriteString(s + "\n") }, st: State{Date: runAt.Format("2006-01-02")}}
	r.consolidateProposals(targetsOf(harnessRepo, consumerRepo))

	for _, id := range []string{opMissingID, projCustomID, opGo1, opGo2} {
		recs, _, err := brain.Get(g, []string{id})
		if err != nil || len(recs) != 1 || recs[0].Status != "queued" {
			t.Errorf("proposal %s was unexpectedly closed/merged: %+v (err=%v)", id, recs, err)
		}
	}
}

func TestProposalFileWildcardActionScopeAndReverseClosedFallback(t *testing.T) {
	t.Parallel()

	t.Run("wildcard actionScope merges open Auto/Dream on same file while distinct scopes stay separate", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		harnessRepo := idleProject(t)
		writeTree(t, harnessRepo, "context/AGENTS.md", "# AGENTS\n")
		writeTree(t, harnessRepo, "skills/golang/SKILL.md", "---\nname: golang\ndescription: go\n---\n")
		writeTree(t, harnessRepo, "skills/alpha/SKILL.md", "---\nname: alpha\ndescription: alpha\n---\n")
		git(t, harnessRepo, "add", ".")
		git(t, harnessRepo, "commit", "-q", "-m", "harness")
		git(t, harnessRepo, "push", "-q")
		backdate(t, harnessRepo)

		now := runAt
		g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
		r := &run{o: Options{Home: home, Repo: harnessRepo, Now: func() time.Time { return now }}}

		// 1. autoDedupeMergeableOpen: open Auto omitting ActionScope merges with Auto carrying ActionScope: auto_skill.
		openAutoID, created, err := r.upsertProposal(proposalSpec{
			Project: harnessRepo,
			Title:   "Auto, harness — initial golang observation",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nFile: skills/golang/SKILL.md\n\n    First.",
			Derived: true,
		})
		if err != nil || !created {
			t.Fatalf("seed openAuto: %v", err)
		}
		mergedID, created, err := r.upsertProposal(proposalSpec{
			Project: harnessRepo,
			Title:   "Auto, harness — completely rephrased golang skill note",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: auto_skill\nFile: ./skills/golang/SKILL.md/\n\n    Second.",
			Derived: true,
		})
		if err != nil || created || mergedID != openAutoID {
			t.Fatalf("wildcard ActionScope failed to merge open Auto: got=%q want=%q created=%v err=%v", mergedID, openAutoID, created, err)
		}

		// Distinct non-empty ActionScope (operator_code) stays separate!
		opCodeID, created, err := r.upsertProposal(proposalSpec{
			Project: harnessRepo,
			Title:   "Auto, harness — golang code change",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: operator_code\nFile: skills/golang/SKILL.md\n\n    Code change.",
			Derived: true,
		})
		if err != nil || !created || opCodeID == openAutoID {
			t.Fatalf("operator_code wrongly merged with auto_skill/empty: id=%q created=%v err=%v", opCodeID, created, err)
		}

		// 2. autoDedupeProposalMatch (open Dream omitting ActionScope suppresses Auto carrying ActionScope: auto_skill).
		dreamAlphaBody := "Dream of ~/repo, 2026-11-30.\n\nTarget: harness   Kind: skill   File: skills/alpha/SKILL.md\n\n    Dream alpha."
		dreamAlphaID, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: harnessRepo,
			Title: "Dream, harness — tighten alpha",
			Body:  strings.NewReader(dreamAlphaBody),
		})
		if err != nil {
			t.Fatal(err)
		}
		gotAlphaID, created, err := r.upsertProposal(proposalSpec{
			Project: harnessRepo,
			Title:   "Auto, harness — reworded alpha insight",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: auto_skill\nFile: skills/alpha/SKILL.md\n\n    Auto alpha.",
			Derived: true,
		})
		if err != nil || created || gotAlphaID != dreamAlphaID {
			t.Fatalf("open Dream wildcard ActionScope did not suppress Auto: got=%q want=%q created=%v err=%v", gotAlphaID, dreamAlphaID, created, err)
		}

		// 3. consolidateDuplicateGroups: open Dream omitting ActionScope + open Auto with auto_skill consolidate,
		// while open Auto with operator_code on same file stays separate!
		autoAlphaDupID, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: harnessRepo,
			Title: "Auto, harness — second alpha auto insight",
			Body:  strings.NewReader("Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: auto_skill\nFile: skills/alpha/SKILL.md\n\n    Auto alpha 2."),
		})
		if err != nil {
			t.Fatal(err)
		}
		opAlphaID, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: harnessRepo,
			Title: "Auto, harness — alpha operator code fix",
			Body:  strings.NewReader("Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: operator_code\nFile: skills/alpha/SKILL.md\n\n    Op code alpha."),
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		o := runOpts(home, &out)
		rCons := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(s string) { out.WriteString(s + "\n") }, st: State{Date: now.Format("2006-01-02")}}
		rCons.consolidateProposals(targetsOf(harnessRepo))

		alphaOpen := 0
		for _, id := range []string{dreamAlphaID, autoAlphaDupID} {
			if recs, _, _ := brain.Get(g, []string{id}); len(recs) == 1 && recs[0].Status == "queued" {
				alphaOpen++
			}
		}
		if alphaOpen != 1 {
			t.Errorf("Dream('') + Auto(auto_skill) alpha open count = %d, want 1 consolidated survivor", alphaOpen)
		}
		if recs, _, _ := brain.Get(g, []string{opAlphaID}); len(recs) != 1 || recs[0].Status != "queued" {
			t.Errorf("operator_code alpha proposal = %+v, want still queued", recs)
		}
	})

	t.Run("reverse closed-proposal fallback suppresses when closed rec has file| and candidate lacks file", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		now := runAt
		g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now.Add(-24 * time.Hour) }}

		closedID, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "rejected", Project: root,
			Title: "Dream, harness — old beta search guidance",
			Body:  strings.NewReader("Target: harness\nFile: skills/beta/SKILL.md\nSignal: sig:global:search_grep_low\n\n    Old beta."),
		})
		if err != nil {
			t.Fatal(err)
		}
		r := &run{o: Options{Home: home, Repo: root, Now: func() time.Time { return now }}}
		gotID, created, err := r.upsertProposal(proposalSpec{
			Project: root,
			Title:   "Auto, harness — completely rephrased search observation",
			Body:    "Target: harness\nClass: retro-lite\nProvenance: derived\nSignal: sig:global:search_grep_low\n\n    No file header.",
			Derived: true,
		})
		if err != nil || created || gotID != closedID {
			t.Fatalf("reverse closed file| fallback failed: gotID=%q want=%q created=%v err=%v", gotID, closedID, created, err)
		}
	})

	t.Run("multi-sweep consolidation persists narrowed ActionScope on Dream survivor and preserves headers", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		harnessRepo := idleProject(t)
		writeTree(t, harnessRepo, "context/AGENTS.md", "# AGENTS\n")
		writeTree(t, harnessRepo, "skills/alpha/SKILL.md", "---\nname: alpha\ndescription: alpha\n---\n")
		git(t, harnessRepo, "add", ".")
		git(t, harnessRepo, "commit", "-q", "-m", "harness")
		git(t, harnessRepo, "push", "-q")
		backdate(t, harnessRepo)

		now := runAt
		// 1. Seed a derived Dream survivor NEWER than a scoped auto_skill duplicate, plus a distinct operator_code proposal.
		dreamBody := "Dream of ~/repo, 2026-12-01.\n\nTarget: harness   Kind: skill   File: skills/alpha/SKILL.md\nProvenance: derived\nSignal: sig:global:search_grep_low\n\n    Dream alpha body."
		dreamID, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return now.Add(-1 * time.Hour) }}, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: harnessRepo,
			Title: "Dream, harness — newer unscoped alpha",
			Body:  strings.NewReader(dreamBody),
		})
		if err != nil {
			t.Fatal(err)
		}
		autoDupID, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return now.Add(-2 * time.Hour) }}, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: harnessRepo,
			Title: "Auto, harness — older auto_skill alpha",
			Body:  strings.NewReader("Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: auto_skill\nFile: skills/alpha/SKILL.md\n\n    Auto dup."),
		})
		if err != nil {
			t.Fatal(err)
		}
		opCodeID, err := brain.Add(brain.Options{Home: home, Global: true, Now: func() time.Time { return now.Add(-3 * time.Hour) }}, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: harnessRepo,
			Title: "Auto, harness — distinct operator_code alpha",
			Body:  strings.NewReader("Target: harness\nClass: retro-lite\nProvenance: derived\nActionScope: operator_code\nFile: skills/alpha/SKILL.md\n\n    Operator code."),
		})
		if err != nil {
			t.Fatal(err)
		}

		// Sweep 1: Dream survivor wins (newer) and MUST persist ActionScope: auto_skill without losing Dream headers.
		var out bytes.Buffer
		o := runOpts(home, &out)
		r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(s string) { out.WriteString(s + "\n") }, st: State{Date: now.Format("2006-01-02")}}
		r.consolidateProposals(targetsOf(harnessRepo))

		g := brain.Options{Home: home, Global: true}
		recs, _, err := brain.Get(g, []string{dreamID})
		if err != nil || len(recs) != 1 || recs[0].Status != "queued" {
			t.Fatalf("dream survivor after sweep 1 = %+v (err=%v)", recs, err)
		}
		if gotAS := proposalActionScopeHeader(recs[0]); gotAS != "auto_skill" {
			t.Fatalf("dream survivor ActionScope = %q, want auto_skill;\nbody:\n%s", gotAS, recs[0].Body)
		}
		if gotFile := proposalNormalizedFile(recs[0]); gotFile != "skills/alpha/skill.md" {
			t.Fatalf("dream survivor lost File header after ActionScope prepend: got %q;\nbody:\n%s", gotFile, recs[0].Body)
		}
		if !isDerivedProposal(recs[0]) || !isHarnessTargetProposal(harnessRepo, recs[0]) {
			t.Fatalf("dream survivor lost Provenance/Target headers after ActionScope prepend:\n%s", recs[0].Body)
		}
		if dups, _, _ := brain.Get(g, []string{autoDupID}); len(dups) != 1 || dups[0].Status != "rejected" {
			t.Fatalf("autoDupID after sweep 1 = %+v, want rejected", dups)
		}

		// Sweep 2: persisted ActionScope: auto_skill MUST keep distinct operator_code open!
		r.consolidateProposals(targetsOf(harnessRepo))
		if opRecs, _, _ := brain.Get(g, []string{opCodeID}); len(opRecs) != 1 || opRecs[0].Status != "queued" {
			t.Fatalf("operator_code proposal was wrongly absorbed on sweep 2: %+v", opRecs)
		}

		// Direct mergeRecurringProposalBody into derived Dream survivor preserves below-preamble headers too.
		merged := mergeRecurringProposalBody(dreamBody, proposalSpec{
			Body:    "Target: harness\nActionScope: auto_skill\nFile: skills/alpha/SKILL.md\n\n    Second.",
			Derived: true,
		}, now)
		mRec := brain.Record{Body: merged}
		if proposalActionScopeHeader(mRec) != "auto_skill" || proposalNormalizedFile(mRec) != "skills/alpha/skill.md" || !isDerivedProposal(mRec) {
			t.Fatalf("mergeRecurringProposalBody broke Dream headers:\n%s", merged)
		}
	})

	t.Run("pipe in file or project preserves file key parsing and skills/VENDORED.md prose is not retired", func(t *testing.T) {
		t.Parallel()
		a := brain.Record{Project: "/tmp/proj|pipe", Body: "Target: project\nFile: docs/a|b.md\n\n    Unscoped."}
		b := brain.Record{Project: "/tmp/proj|pipe", Body: "Target: project\nActionScope: auto_skill\nFile: docs/a|b.md\n\n    Scoped."}
		ka, kb := proposalDedupeKey(a), proposalDedupeKey(b)
		if !proposalKeysMatch(ka, kb) {
			t.Fatalf("pipe-containing file keys failed wildcard match: ka=%q kb=%q", ka, kb)
		}
		root := t.TempDir()
		writeTree(t, root, "skills/golang/SKILL.md", "---\nname: golang\ndescription: go\n---\n")
		if got := missingProposalTargets(root, brain.Record{
			Title: "Auto, harness — check docs under skills/VENDORED.md and skills/README.md",
			Body:  "Target: harness\n\n    Review skills/VENDORED.md and skills/README.md.",
		}); len(got) != 0 {
			t.Fatalf("missingProposalTargets(skills/VENDORED.md) = %v, want empty", got)
		}
		if got := missingProposalTargets(root, brain.Record{
			Title: "Auto, harness — check docs under skills/VENDORED.md",
			Body:  "Target: harness\n\n    Review skills/VENDORED.md and skills/fyr-preflight.",
		}); len(got) != 1 || got[0] != "skills/fyr-preflight" {
			t.Fatalf("missingProposalTargets(skills/VENDORED.md + retired sentence-end) = %v, want [skills/fyr-preflight]", got)
		}
	})
}

func TestNoteAutoProposalLogCountsPerRoot(t *testing.T) {
	t.Parallel()

	t.Run("single-proposal-uses-queued-short", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		repo := idleProject(t)
		now := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
		r := &run{o: Options{Home: home, Now: func() time.Time { return now }}}

		r.noteAutoProposalLog(proposalSpec{
			Project: repo,
			Title:   "Auto, project — Verify inputs",
			Body:    "Target: project\n\n    Verify.\n",
		}, "PROPOSAL-2026-11-30-1005-first")

		entry := r.autoSyncLookupLog(repo)
		if entry == nil {
			t.Fatal("autoSyncLookupLog returned nil")
		}
		if entry.Summary != "queued Verify inputs" {
			t.Errorf("Summary = %q, want %q", entry.Summary, "queued Verify inputs")
		}
		if entry.ID != "PROPOSAL-2026-11-30-1005-first" || entry.Date != "2026-11-30" || entry.Time != "10:05" || entry.Tag != "auto" {
			t.Errorf("unexpected entry metadata: %+v", *entry)
		}
	})

	t.Run("multiple-proposals-same-root-and-samedir-preserve-first-and-count", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		repoA := idleProject(t)
		git(t, repoA, "config", "user.name", "Auto Tester")
		git(t, repoA, "config", "user.email", "auto@example.com")
		writeTree(t, repoA, "TODO.md", "# TODO\n\n## Now\n\n- [ ] Keep human item\n\n## Next\n\n## Backlog\n")
		git(t, repoA, "add", "TODO.md")
		git(t, repoA, "commit", "-q", "-m", "add TODO")
		git(t, repoA, "push", "-q")
		backdate(t, repoA)

		repoB := idleProject(t)
		linkA := filepath.Join(t.TempDir(), "repoA-link")
		if err := os.Symlink(repoA, linkA); err != nil {
			t.Fatal(err)
		}

		cur := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
		var out bytes.Buffer
		o := runOpts(home, &out)
		o.Now = func() time.Time { return cur }
		o.Repo = repoA
		r := &run{
			ctx: context.Background(),
			o:   o,
			env: o.env(),
			cfg: Config{Enabled: true, ConversationIdle: "1h"},
			say: func(line string) { out.WriteString(line + "\n") },
			st:  State{Date: cur.Format("2006-01-02")},
		}

		// Queue first proposal on repoA, second via harness target resolving to r.o.Repo,
		// third via symlinked path matching trail.SameDir, and one on repoB.
		id1, c1, err := r.upsertProposal(proposalSpec{
			Project: repoA,
			Title:   "Auto, project — First project rule",
			Body:    "Target: project\nClass: retro-lite\nFile: AGENTS.md\n\n    First.\n",
		})
		if err != nil || !c1 {
			t.Fatalf("upsert 1: id=%q created=%v err=%v", id1, c1, err)
		}

		// Duplicate of first proposal updates in place (created=false) and must NOT increment count.
		if _, cDup, err := r.upsertProposal(proposalSpec{
			Project: repoA,
			Title:   "Auto, project — Duplicate project rule",
			Body:    "Target: project\nClass: retro-lite\nFile: AGENTS.md\n\n    Duplicate.\n",
		}); err != nil || cDup {
			t.Fatalf("upsert dup: created=%v err=%v", cDup, err)
		}

		cur = cur.Add(2 * time.Minute)
		id2, c2, err := r.upsertProposal(proposalSpec{
			Project: repoA,
			Title:   "Auto, harness — Second harness rule",
			Body:    "Target: harness\nClass: retro-lite\nFile: rules/a.md\n\n    Second.\n",
		})
		if err != nil || !c2 {
			t.Fatalf("upsert 2: id=%q created=%v err=%v", id2, c2, err)
		}

		cur = cur.Add(3 * time.Minute)
		id3, c3, err := r.upsertProposal(proposalSpec{
			Project: linkA,
			Title:   "Auto, project — Third symlinked rule",
			Body:    "Target: project\nClass: retro-lite\nFile: docs/b.md\n\n    Third.\n",
		})
		if err != nil || !c3 {
			t.Fatalf("upsert 3: id=%q created=%v err=%v", id3, c3, err)
		}

		if _, cB, err := r.upsertProposal(proposalSpec{
			Project: repoB,
			Title:   "Auto, project — Isolated repoB rule",
			Body:    "Target: project\nClass: retro-lite\nFile: README.md\n\n    Other.\n",
		}); err != nil || !cB {
			t.Fatalf("upsert repoB: created=%v err=%v", cB, err)
		}

		entryA := r.autoSyncLookupLog(repoA)
		if entryA == nil {
			t.Fatal("autoSyncLookupLog(repoA) returned nil")
		}
		wantSummaryA := "queued 3 proposals (First project rule)"
		if entryA.Summary != wantSummaryA {
			t.Errorf("repoA Summary = %q, want %q", entryA.Summary, wantSummaryA)
		}
		if entryA.ID != id1 || entryA.Date != "2026-11-30" || entryA.Time != "10:05" || entryA.Tag != "auto" {
			t.Errorf("repoA entry metadata changed from first proposal %q: %+v", id1, *entryA)
		}
		if len(r.autoLogs) != 2 {
			t.Errorf("len(r.autoLogs) = %d, want 2 (repoA + repoB)", len(r.autoLogs))
		}

		entryB := r.autoSyncLookupLog(repoB)
		if entryB == nil || entryB.Summary != "queued Isolated repoB rule" {
			t.Errorf("repoB entry = %+v, want Summary %q", entryB, "queued Isolated repoB rule")
		}

		// Syncing clean main repoA writes the counted [auto] entry into brain.db without creating LOG.md.
		r.syncSweepTodoAndLog(targetsOf(repoA))
		if r.failed {
			t.Fatalf("syncSweepTodoAndLog failed:\n%s", out.String())
		}
		if _, err := os.Stat(filepath.Join(repoA, "LOG.md")); !os.IsNotExist(err) {
			t.Fatalf("syncSweepTodoAndLog created LOG.md on disk")
		}
		logsA, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repoA}, brain.ActivityLogQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(logsA) != 1 || logsA[0].Date != "2026-11-30" || logsA[0].Time != "10:05" || logsA[0].Tag != "auto" || logsA[0].Summary != wantSummaryA || logsA[0].RefID != id1 {
			t.Errorf("repoA activity_log = %+v, want [auto] %q (%s)", logsA, wantSummaryA, id1)
		}
	})

	t.Run("does-not-overwrite-existing-applied-entry", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		repo := idleProject(t)
		link := filepath.Join(t.TempDir(), "repo-link")
		if err := os.Symlink(repo, link); err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
		r := &run{o: Options{Home: home, Now: func() time.Time { return now }}}
		r.noteAutoAppliedLog(repo, Task{Class: ClassDistill, ID: "PROPOSAL-APPLIED"}, isolate.WorkerResult{}, "deadbee")
		r.noteAutoProposalLog(proposalSpec{
			Project: link,
			Title:   "Auto, project — Later proposal",
			Body:    "Target: project\n\n    Later.\n",
		}, "PROPOSAL-LATER")
		entry := r.autoSyncLookupLog(repo)
		if entry == nil || !strings.HasPrefix(entry.Summary, "applied ") {
			t.Fatalf("applied entry was overwritten or missing: %+v", entry)
		}
		if len(r.autoLogs) != 1 {
			t.Errorf("len(r.autoLogs) = %d, want 1", len(r.autoLogs))
		}

		// Reverse order across symlinked paths: queued first on link, applied on repo, then another proposal on link.
		r2 := &run{o: Options{Home: home, Now: func() time.Time { return now }}}
		r2.noteAutoProposalLog(proposalSpec{
			Project: link,
			Title:   "Auto, project — First proposal",
			Body:    "Target: project\n\n    First.\n",
		}, "PROPOSAL-FIRST")
		r2.noteAutoAppliedLog(repo, Task{Class: ClassDistill, ID: "PROPOSAL-APPLIED-2"}, isolate.WorkerResult{}, "cafebabe")
		r2.noteAutoProposalLog(proposalSpec{
			Project: link,
			Title:   "Auto, project — Second proposal",
			Body:    "Target: project\n\n    Second.\n",
		}, "PROPOSAL-SECOND")
		for _, lookupRoot := range []string{repo, link} {
			if got := r2.autoSyncLookupLog(lookupRoot); got == nil || !strings.HasPrefix(got.Summary, "applied ") {
				t.Errorf("autoSyncLookupLog(%q) = %+v, want applied entry", lookupRoot, got)
			}
		}
		if queued := r2.autoLogs[filepath.Clean(link)]; queued == nil || queued.Summary != "queued First proposal" {
			t.Errorf("queued entry mutated after applied override: %+v", queued)
		}
	})
}
