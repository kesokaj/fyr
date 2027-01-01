package auto

import (
	"bytes"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
)

func TestAutoDiagnosticTriggerAndInput(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := idleProject(t)
	now := runAt
	seedAutoKneeMetrics(t, home, root, now)

	r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
	var p Project
	task := r.pickProjectTask(root, &p, nil)
	if task == nil || task.Class != ClassRetroLite || task.Count == 0 {
		t.Fatalf("pickProjectTask = %+v, want ClassRetroLite from diagnostic signal", task)
	}
	sigID := assertAutoDiagnosticLearningInput(t, r, root, &p, *task, home)
	assertAutoDiagnosticDedupAndBgRun(t, home, root, now, sigID)
}

func seedAutoKneeMetrics(t *testing.T, home, root string, now time.Time) {
	t.Helper()
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, win := range []struct {
		pfx string
		ts  int64
	}{
		{"ak-prev", now.AddDate(0, 0, -8).UnixMilli()},
		{"ak", now.Add(-2 * time.Hour).UnixMilli()},
	} {
		for i := 0; i < 5; i++ {
			sid := fmt.Sprintf("%s-%d", win.pfx, i)
			if _, err := db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?)`, sid, root, win.ts+int64(i)*1000, win.ts+int64(i)*1000+500); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, context) VALUES (?, '1', ?, 'model', 210000)`, sid, win.ts+int64(i)*1000+10); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func assertAutoDiagnosticLearningInput(t *testing.T, r *run, root string, p *Project, task Task, home string) string {
	t.Helper()
	plan, err := r.writeLearningInputPlan(root, p, task, r.sweepConversationCutoff())
	if err != nil {
		t.Fatalf("writeLearningInputPlan: %v", err)
	}
	scrubbed := plan.payload
	if !strings.Contains(scrubbed, "## Diagnostic signals") || !strings.Contains(scrubbed, "[high]") || !strings.Contains(scrubbed, "context_knee_rate") {
		t.Fatalf("learning input missing Diagnostic signals section:\n%s", scrubbed)
	}
	if strings.Contains(scrubbed, home) {
		t.Fatalf("learning input leaked home %q:\n%s", home, scrubbed)
	}
	idx := strings.Index(scrubbed, "sig:proj-")
	if idx < 0 {
		t.Fatalf("learning input missing sig:proj-:\n%s", scrubbed)
	}
	end := strings.IndexByte(scrubbed[idx:], ' ')
	return scrubbed[idx : idx+end]
}

func assertAutoDiagnosticDedupAndBgRun(t *testing.T, home, root string, now time.Time, sigID string) {
	t.Helper()
	bo := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
	if _, err := brain.Add(bo, brain.AddInput{
		Kind: "proposal", Title: "Dream, project — knee fix", Project: root, Status: "queued",
		Body: strings.NewReader("Signal: " + sigID + "\n"),
	}); err != nil {
		t.Fatal(err)
	}
	r2 := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
	var p Project
	if got := r2.pickProjectTask(root, &p, nil); got != nil {
		t.Fatalf("expected queued signal_id %s to dedup RetroLite trigger, got %+v", sigID, got)
	}

	writeConfig(t, home, validConfig)
	var bgRows []metrics.BackgroundRunRow
	var out bytes.Buffer
	o := runOpts(home, &out)
	o.Env = &fakeEnv{targets: targetsOf(root), usage: usageText("90%", "90%")}
	o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
		bgRows = append(bgRows, row)
		return nil
	}
	if err := Run(o, true); err != nil || len(bgRows) != 0 {
		t.Fatalf("dry Run err=%v bgRows=%+v", err, bgRows)
	}
	if err := Run(o, false); err != nil || len(bgRows) != 1 || bgRows[0].Kind != "auto" || bgRows[0].Outcome != "pass" || bgRows[0].ProjectsChecked != 1 {
		t.Fatalf("real Run err=%v bgRows=%+v\n%s", err, bgRows, out.String())
	}
}

func TestProjectSummaryUses7dRollingWindowAndPopulatesDeltas(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := idleProject(t)
	now := runAt
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	insertSess := func(sid string, at time.Time) {
		ts := at.UnixMilli()
		if _, err := db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?)`, sid, root, ts, ts+500); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, context) VALUES (?, '1', ?, 'model', 1000)`, sid, ts+10); err != nil {
			t.Fatal(err)
		}
	}
	// 1 session in current 7d, 2 in prior 7d (-14d..-7d), and 1 outside both (-20d).
	insertSess("cur-1", now.Add(-24*time.Hour))
	insertSess("prev-1", now.AddDate(0, 0, -9))
	insertSess("prev-2", now.AddDate(0, 0, -11))
	insertSess("old-1", now.AddDate(0, 0, -20))

	r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
	sum := r.projectSummary(root)
	if sum == nil {
		t.Fatal("projectSummary returned nil")
	}
	wantSince := now.AddDate(0, 0, -7).UTC().Format("2006-01-02")
	wantUntil := now.UTC().Format("2006-01-02")
	if sum.Window["since"] != wantSince || sum.Window["until"] != wantUntil {
		t.Errorf("sum.Window = %v, want since=%s until=%s (7d window)", sum.Window, wantSince, wantUntil)
	}
	if sum.Sessions["agy"] != 1 {
		t.Errorf("current 7d agy sessions = %d, want 1", sum.Sessions["agy"])
	}
	if sum.Deltas == nil || sum.Deltas.PreviousSessions != 2 {
		t.Fatalf("sum.Deltas = %+v, want PreviousSessions=2", sum.Deltas)
	}
	if sum.Deltas.Sessions == nil || sum.Deltas.Sessions.Current != 1 || sum.Deltas.Sessions.Previous != 2 || sum.Deltas.Sessions.Delta != -1 {
		t.Errorf("sum.Deltas.Sessions = %+v, want cur=1 prev=2 delta=-1", sum.Deltas.Sessions)
	}
}

func TestAutoDiagnosticTriggerAndInputProjectScopeFilter(t *testing.T) {
	t.Parallel()
	now := runAt

	setup := func(t *testing.T) (string, string, string, *run) {
		t.Helper()
		home := t.TempDir()
		root := idleProject(t)
		seedAutoKneeMetrics(t, home, root, now)
		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
		sigs := r.unaddressedDiagnosticSignals(root)
		if len(sigs) == 0 {
			t.Fatal("expected seeded diagnostic signal")
		}
		return home, root, sigs[0].SignalID, r
	}

	t.Run("non_remediation_and_rejected_records_do_not_suppress", func(t *testing.T) {
		t.Parallel()
		home, root, sigID, r := setup(t)
		po := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
		for _, in := range []brain.AddInput{
			{Kind: "review", Title: "Review mentioning " + sigID, Body: strings.NewReader("Signal: " + sigID + "\n")},
			{Kind: "handoff", Title: "Handoff mentioning " + sigID, Body: strings.NewReader("Next: inspect " + sigID + "\n")},
			{Kind: "memory", Title: "Memory noting " + sigID, Body: strings.NewReader("Observed " + sigID + "\n")},
			{Kind: "change", Title: "Change noting " + sigID, Body: strings.NewReader("Saw " + sigID + "\n")},
		} {
			if _, err := brain.Add(po, in); err != nil {
				t.Fatalf("add %s: %v", in.Kind, err)
			}
		}
		// Global rejected proposal mentioning sigID must not suppress.
		goOpts := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
		if _, err := brain.Add(goOpts, brain.AddInput{
			Kind: "proposal", Title: "Rejected global proposal", Project: root, Status: "rejected",
			Body: strings.NewReader("Signal: " + sigID + "\n"),
		}); err != nil {
			t.Fatalf("add rejected global proposal: %v", err)
		}
		// Project-scope rejected proposal and rejected bug rows must not suppress.
		insertProjectRecordRow(t, home, root, "PROPOSAL-2027-01-01-0001-rej", "proposal", "rejected", now, "Rejected project proposal", "Signal: "+sigID)
		insertProjectRecordRow(t, home, root, "BUG-901", "bug", "rejected", now, "Rejected bug", "Signal: "+sigID)

		if addressed := r.addressedSignalIDs(root); addressed[sigID] {
			t.Fatalf("addressedSignalIDs[%s] = true after non-remediation and rejected records, want false", sigID)
		}
		var p Project
		task := r.pickProjectTask(root, &p, nil)
		if task == nil || task.Class != ClassRetroLite || task.Count == 0 {
			t.Fatalf("pickProjectTask = %+v, want active ClassRetroLite trigger", task)
		}
	})

	t.Run("active_project_bug_suppresses", func(t *testing.T) {
		t.Parallel()
		home, root, sigID, r := setup(t)
		po := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
		if _, err := brain.Add(po, brain.AddInput{
			Kind: "bug", Status: "open", Title: "Active bug for " + sigID,
			Body: strings.NewReader("Tracking " + sigID + "\n"),
		}); err != nil {
			t.Fatalf("add bug: %v", err)
		}
		if addressed := r.addressedSignalIDs(root); !addressed[sigID] {
			t.Fatalf("addressedSignalIDs[%s] = false for open bug, want true", sigID)
		}
		var p Project
		if got := r.pickProjectTask(root, &p, nil); got != nil {
			t.Fatalf("pickProjectTask = %+v, want nil (suppressed by open bug)", got)
		}
	})

	t.Run("active_project_plan_suppresses", func(t *testing.T) {
		t.Parallel()
		home, root, sigID, r := setup(t)
		po := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
		if _, err := brain.Add(po, brain.AddInput{
			Kind: "plan", Title: "Remediation plan for " + sigID,
			Body: strings.NewReader("- [ ] Fix " + sigID + "\n"),
		}); err != nil {
			t.Fatalf("add plan: %v", err)
		}
		if addressed := r.addressedSignalIDs(root); !addressed[sigID] {
			t.Fatalf("addressedSignalIDs[%s] = false for open plan, want true", sigID)
		}
		var p Project
		if got := r.pickProjectTask(root, &p, nil); got != nil {
			t.Fatalf("pickProjectTask = %+v, want nil (suppressed by open plan)", got)
		}
	})

	t.Run("active_project_proposal_suppresses", func(t *testing.T) {
		t.Parallel()
		home, root, sigID, r := setup(t)
		po := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
		// Seed brain.db for project scope, then insert a project-scope queued proposal row.
		if _, err := brain.Add(po, brain.AddInput{Kind: "handoff", Title: "Seed project scope", Body: strings.NewReader("seed\n")}); err != nil {
			t.Fatalf("seed handoff: %v", err)
		}
		insertProjectRecordRow(t, home, root, "PROPOSAL-2027-01-01-0002-act", "proposal", "queued", now, "Queued project proposal", "Signal: "+sigID)
		if addressed := r.addressedSignalIDs(root); !addressed[sigID] {
			t.Fatalf("addressedSignalIDs[%s] = false for queued project proposal, want true", sigID)
		}
		var p Project
		if got := r.pickProjectTask(root, &p, nil); got != nil {
			t.Fatalf("pickProjectTask = %+v, want nil (suppressed by queued project proposal)", got)
		}
	})

	t.Run("stale_fixed_bug_does_not_suppress_while_recent_fixed_bug_does", func(t *testing.T) {
		t.Parallel()
		home, root, sigID, r := setup(t)
		staleNow := now.Add(-10 * 24 * time.Hour)
		poStale := brain.Options{Home: home, Dir: root, Now: func() time.Time { return staleNow }}
		if _, err := brain.Add(poStale, brain.AddInput{
			Kind: "bug", Status: "fixed", Title: "Old fixed bug",
			Body: strings.NewReader("Fixed " + sigID + "\n"),
		}); err != nil {
			t.Fatalf("add stale fixed bug: %v", err)
		}
		if addressed := r.addressedSignalIDs(root); addressed[sigID] {
			t.Fatalf("addressedSignalIDs[%s] = true for stale fixed bug, want false", sigID)
		}
		poRecent := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now.Add(-2 * time.Hour) }}
		if _, err := brain.Add(poRecent, brain.AddInput{
			Kind: "bug", Status: "fixed", Title: "Recent fixed bug",
			Body: strings.NewReader("Fixed " + sigID + "\n"),
		}); err != nil {
			t.Fatalf("add recent fixed bug: %v", err)
		}
		if addressed := r.addressedSignalIDs(root); !addressed[sigID] {
			t.Fatalf("addressedSignalIDs[%s] = false for recent fixed bug, want true", sigID)
		}
	})
}

func insertProjectRecordRow(t *testing.T, home, root, id, kind, status string, at time.Time, title, body string) {
	t.Helper()
	db, err := sql.Open("sqlite", brain.Path(home))
	if err != nil {
		t.Fatalf("open brain.db: %v", err)
	}
	defer db.Close()
	var scope string
	if err := db.QueryRow(`SELECT scope FROM records WHERE scope != '' LIMIT 1`).Scan(&scope); err != nil {
		t.Fatalf("read project scope for %s: %v", root, err)
	}
	ts := at.UTC().Format(time.RFC3339)
	day := at.UTC().Format("2006-01-02")
	if _, err := db.Exec(
		`INSERT INTO records(scope, id, kind, status, date, title, body, project, updated) VALUES (?, ?, ?, ?, ?, ?, ?, '', ?)`,
		scope, id, kind, status, day, title, body, ts,
	); err != nil {
		t.Fatalf("insert project %s %s: %v", kind, id, err)
	}
}
