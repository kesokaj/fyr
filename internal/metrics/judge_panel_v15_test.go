package metrics

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestJudgePanelMetricsV15Migration(t *testing.T) {
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	if len(saved) < 15 {
		t.Fatalf("len(migrations) = %d, want >= 15", len(saved))
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "metrics.db")

	migrations = saved[:14]
	s14 := openT(t, dbPath)
	if got := s14.meta(t, "schema"); got != "14" {
		t.Fatalf("v14 schema = %q, want 14", got)
	}
	if _, err := s14.db.Exec(
		`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict)
		 VALUES (1700000001000, '/repo/a', 'git:github.com/org/a', 'work/s1', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-1', '', 'hash-v14', 'PASS')`,
	); err != nil {
		t.Fatalf("seed v14 judge_verdicts: %v", err)
	}
	if _, err := s14.db.Exec(`SELECT panel_id, panel_round, panel_seat, consensus_policy, row_kind FROM judge_verdicts`); err == nil {
		t.Fatal("v14 fixture unexpectedly has v15 panel columns")
	}
	s14.Close()

	migrations = saved
	s15 := openT(t, dbPath)
	if got := s15.meta(t, "schema"); got != "15" {
		t.Fatalf("v15 schema = %q, want 15", got)
	}

	var idxCnt int
	if err := s15.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name='judge_verdicts_panel_id'`).Scan(&idxCnt); err != nil || idxCnt != 1 {
		t.Fatalf("judge_verdicts_panel_id index cnt=%d err=%v, want 1", idxCnt, err)
	}

	rows, err := s15.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("JudgeVerdicts after migration = (%+v, %v), want 1 row", rows, err)
	}
	r0 := rows[0]
	if r0.PanelID != "" || r0.PanelRound != 0 || r0.PanelSeat != 0 || r0.ConsensusPolicy != "" || r0.RowKind != "single" {
		t.Fatalf("migrated v14 row defaults = %+v, want empty panel fields and row_kind='single'", r0)
	}

	// Record panel_seat and panel_final rows and verify round-trip.
	seat := JudgeVerdictRow{
		TS: 1700000002000, ProjectRoot: "/repo/a", RepoID: "git:github.com/org/a", Target: "work/s2",
		Model: "gemini-4-carbon-high", CriterionHash: "hash-p1", Verdict: "PASS",
		PanelID: "panel-abc", PanelRound: 2, PanelSeat: 3, ConsensusPolicy: "2/3", RowKind: "panel_seat",
	}
	final := JudgeVerdictRow{
		TS: 1700000003000, ProjectRoot: "/repo/a", RepoID: "git:github.com/org/a", Target: "work/s2",
		Model: "panel:2/3", WorkerModel: "gemini-4-neon-high", WorkerSessionID: "sess-2",
		CriterionHash: "hash-p1", Verdict: "PASS",
		PanelID: "panel-abc", PanelRound: 2, PanelSeat: 0, ConsensusPolicy: "2/3", RowKind: "panel_final",
	}
	if err := s15.RecordJudgeVerdict(seat); err != nil {
		t.Fatalf("RecordJudgeVerdict seat: %v", err)
	}
	if err := s15.RecordJudgeVerdict(final); err != nil {
		t.Fatalf("RecordJudgeVerdict final: %v", err)
	}

	got, err := s15.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(got) != 3 {
		t.Fatalf("JudgeVerdicts = (%d rows, %v), want 3", len(got), err)
	}
	if got[0].PanelID != "panel-abc" || got[0].PanelRound != 2 || got[0].PanelSeat != 0 || got[0].ConsensusPolicy != "2/3" || got[0].RowKind != "panel_final" {
		t.Errorf("panel_final round-trip mismatch: %+v", got[0])
	}
	if got[1].PanelID != "panel-abc" || got[1].PanelRound != 2 || got[1].PanelSeat != 3 || got[1].ConsensusPolicy != "2/3" || got[1].RowKind != "panel_seat" {
		t.Errorf("panel_seat round-trip mismatch: %+v", got[1])
	}

	if _, err := s15.db.Exec(`UPDATE meta SET value = '16' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	s15.Close()
	if s16, err := Open(dbPath); err == nil {
		s16.Close()
		t.Fatal("Open accepted schema 16")
	} else if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("schema 16 err = %v, want ErrNewerSchema", err)
	}
}

func TestJudgePanelMetricsV15Validation(t *testing.T) {
	t.Parallel()
	s := openT(t, Path(t.TempDir()))
	base := JudgeVerdictRow{
		TS: 1700000000000, Target: "work/v", Model: "claude-opus-5-5-high",
		CriterionHash: "h1", Verdict: "PASS",
	}

	// Must-fail: negative round/seat or unknown row_kind.
	for name, bad := range map[string]JudgeVerdictRow{
		"neg_round": func() JudgeVerdictRow { r := base; r.PanelRound = -1; return r }(),
		"neg_seat":  func() JudgeVerdictRow { r := base; r.PanelSeat = -1; return r }(),
		"bad_kind":  func() JudgeVerdictRow { r := base; r.RowKind = "panel"; return r }(),
		"junk_kind": func() JudgeVerdictRow { r := base; r.RowKind = "bogus"; return r }(),
	} {
		if err := s.RecordJudgeVerdict(bad); err == nil {
			t.Errorf("%s: RecordJudgeVerdict(%+v) succeeded, want validation error", name, bad)
		}
	}

	// Must-pass: empty row_kind normalizes to "single", mixed-case valid kinds normalize lowercase.
	for _, tc := range []struct {
		in, want string
		ts       int64
	}{
		{"", "single", 1700000001000},
		{"  PANEL_SEAT ", "panel_seat", 1700000002000},
		{"Panel_Final", "panel_final", 1700000003000},
	} {
		r := base
		r.TS, r.RowKind = tc.ts, tc.in
		if err := s.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("RecordJudgeVerdict(%q): %v", tc.in, err)
		}
	}
	got, err := s.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(got) != 3 {
		t.Fatalf("JudgeVerdicts = (%d, %v), want 3", len(got), err)
	}
	if got[0].RowKind != "panel_final" || got[1].RowKind != "panel_seat" || got[2].RowKind != "single" {
		t.Fatalf("normalized row kinds = [%q, %q, %q], want [panel_final, panel_seat, single]", got[0].RowKind, got[1].RowKind, got[2].RowKind)
	}
}

func TestJudgePanelMetricsV15AttributionSplit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	s := openT(t, Path(t.TempDir()))

	// 3 seats x 3 rounds = 9 panel_seat rows across 3 judge models.
	seatModels := []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"}
	roundVerdicts := [][]string{
		{"PASS", "FAIL", "ERROR"},
		{"PASS", "FAIL", "PASS"},
		{"PASS", "PASS", "FAIL"},
	}
	for round := 1; round <= 3; round++ {
		for seatIdx, mod := range seatModels {
			fb := ""
			if round == 1 && seatIdx == 2 {
				fb = "quota shed"
			}
			// Deliberately set WorkerModel on round 1 seat 1 to prove panel_seat never inflates worker credit.
			wm := ""
			if round == 1 && seatIdx == 0 {
				wm = "gemini-4-neon-high"
			}
			if err := s.RecordJudgeVerdict(JudgeVerdictRow{
				TS:              now.Add(-time.Duration(30-round*3-seatIdx) * time.Minute).UnixMilli(),
				ProjectRoot:     "/repo/p",
				Target:          "work/p2",
				Model:           mod,
				WorkerModel:     wm,
				FallbackReason:  fb,
				CriterionHash:   "h-panel",
				Verdict:         roundVerdicts[round-1][seatIdx],
				PanelID:         "pnl-1",
				PanelRound:      round,
				PanelSeat:       seatIdx + 1,
				ConsensusPolicy: "2/3",
				RowKind:         "panel_seat",
			}); err != nil {
				t.Fatalf("seat r=%d s=%d: %v", round, seatIdx+1, err)
			}
		}
	}
	// One panel_final PASS row for the worker.
	if err := s.RecordJudgeVerdict(JudgeVerdictRow{
		TS: now.Add(-10 * time.Minute).UnixMilli(), ProjectRoot: "/repo/p", Target: "work/p2",
		Model: "panel:2/3", WorkerModel: "gemini-4-neon-high", CriterionHash: "h-panel",
		Verdict: "PASS", PanelID: "pnl-1", PanelRound: 3, PanelSeat: 0, ConsensusPolicy: "2/3", RowKind: "panel_final",
	}); err != nil {
		t.Fatal(err)
	}
	// One panel_final ESCALATE row (neither PASS nor FAIL, and must not appear in JudgeRows).
	if err := s.RecordJudgeVerdict(JudgeVerdictRow{
		TS: now.Add(-8 * time.Minute).UnixMilli(), ProjectRoot: "/repo/p", Target: "work/p2b",
		Model: "panel:3/3", WorkerModel: "gemini-4-neon-high", CriterionHash: "h-panel-2",
		Verdict: "ESCALATE", PanelID: "pnl-2", PanelRound: 3, PanelSeat: 0, ConsensusPolicy: "3/3", RowKind: "panel_final",
	}); err != nil {
		t.Fatal(err)
	}
	// One legacy single-judge FAIL row.
	if err := s.RecordJudgeVerdict(JudgeVerdictRow{
		TS: now.Add(-5 * time.Minute).UnixMilli(), ProjectRoot: "/repo/p", Target: "work/s1",
		Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h-single",
		Verdict: "FAIL", RowKind: "single",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. PolicyEvidence checks.
	ev, err := s.PolicyEvidence(now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("PolicyEvidence: %v", err)
	}
	var workerRow models.RoleTelemetryRow
	var foundWorker bool
	for _, r := range ev.RoleRows {
		if r.Role == "builder" && r.Model == "gemini-4-neon-high" {
			workerRow, foundWorker = r, true
		}
	}
	if !foundWorker || workerRow.WorkerJudgeRuns != 2 || workerRow.WorkerJudgePass != 1 || workerRow.OutcomeRuns != 2 || workerRow.OutcomePass != 1 {
		t.Fatalf("worker RoleTelemetryRow = (%+v, found=%v), want 2 runs / 1 pass (1 panel_final + 1 single, zero panel_seat inflation)", workerRow, foundWorker)
	}
	judgeByModel := map[string]models.JudgeTelemetryRow{}
	for _, j := range ev.JudgeRows {
		judgeByModel[j.Model] = j
	}
	if _, leaked := judgeByModel["panel:2/3"]; leaked {
		t.Errorf("panel_final leaked into JudgeRows: %+v", judgeByModel["panel:2/3"])
	}
	if _, leaked := judgeByModel["panel:3/3"]; leaked {
		t.Errorf("panel_final ESCALATE leaked into JudgeRows: %+v", judgeByModel["panel:3/3"])
	}
	if opus := judgeByModel["claude-opus-5-5-high"]; opus.Runs != 4 || opus.PassVerdicts != 3 || opus.FailVerdicts != 1 || opus.ErrorVerdicts != 0 {
		t.Errorf("opus JudgeRow = %+v, want 4 runs (3 PASS seats + 1 FAIL single)", opus)
	}
	if carb := judgeByModel["gemini-4-carbon-high"]; carb.Runs != 3 || carb.PassVerdicts != 1 || carb.FailVerdicts != 2 || carb.ErrorVerdicts != 0 {
		t.Errorf("carbon JudgeRow = %+v, want 3 runs (1 PASS, 2 FAIL)", carb)
	}
	if hyd := judgeByModel["gemini-4-hydrogen-high"]; hyd.Runs != 3 || hyd.Completed != 2 || hyd.PassVerdicts != 1 || hyd.FailVerdicts != 1 || hyd.ErrorVerdicts != 1 || hyd.FallbackCount != 1 {
		t.Errorf("hydrogen JudgeRow = %+v, want 3 runs (2 completed: 1 PASS, 1 FAIL; 1 ERROR; 1 fallback)", hyd)
	}

	// 2. ModelEvidence checks.
	mev, err := s.ModelEvidence(now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("ModelEvidence: %v", err)
	}
	neon := mev["gemini-4-neon-high"]
	if neon.JudgeRuns != 2 || neon.JudgePass != 1 {
		t.Errorf("ModelEvidence[gemini-4-neon-high] = %+v, want JudgeRuns=2 JudgePass=1", neon)
	}
	for _, seatMod := range seatModels {
		if mev[seatMod].JudgeRuns != 0 {
			t.Errorf("seat judge model %s got worker ModelEvidence.JudgeRuns=%d, want 0", seatMod, mev[seatMod].JudgeRuns)
		}
	}
}

func TestJudgePanelMetricsV15LegacyV14ReadSafety(t *testing.T) {
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	if len(saved) < 15 {
		t.Fatalf("len(migrations) = %d, want >= 15", len(saved))
	}

	home := t.TempDir()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)

	migrations = saved[:14]
	s14 := openT(t, Path(home))
	if _, err := s14.db.Exec(
		`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict)
		 VALUES (?, '/repo/v14', 'git:github.com/org/v14', 'work/leg', 'claude-opus-5-5-high', 'gemini-4-neon-high', '', '', 'h-v14', 'PASS')`,
		now.Add(-time.Hour).UnixMilli(),
	); err != nil {
		t.Fatalf("seed v14 verdict: %v", err)
	}
	s14.Close()

	// Restore v15 migrations and read the unmigrated v14 store read-only.
	migrations = saved
	ev, err := LoadPolicyEvidenceRO(home, now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("LoadPolicyEvidenceRO on v14 store: %v", err)
	}
	if len(ev.JudgeRows) != 1 || ev.JudgeRows[0].Model != "claude-opus-5-5-high" || ev.JudgeRows[0].PassVerdicts != 1 {
		t.Errorf("v14 RO JudgeRows = %+v, want 1 PASS for claude-opus-5-5-high", ev.JudgeRows)
	}
	if len(ev.RoleRows) != 1 || ev.RoleRows[0].Model != "gemini-4-neon-high" || ev.RoleRows[0].WorkerJudgePass != 1 {
		t.Errorf("v14 RO RoleRows = %+v, want 1/1 for gemini-4-neon-high", ev.RoleRows)
	}

	// Open raw v14 sqlite DB without migrating to verify ModelEvidence + JudgeVerdicts v14 safety.
	rawDB, err := sql.Open("sqlite", sqliteutil.DSN(Path(home))+"&mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	roStore := &Store{db: rawDB, path: Path(home)}
	mev, err := roStore.ModelEvidence(now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("ModelEvidence on v14 store: %v", err)
	}
	if got := mev["gemini-4-neon-high"]; got.JudgeRuns != 1 || got.JudgePass != 1 {
		t.Errorf("v14 ModelEvidence = %+v, want JudgeRuns=1 JudgePass=1", got)
	}
	jrows, err := roStore.JudgeVerdicts("", now.Add(-24*time.Hour), now)
	if err != nil || len(jrows) != 1 || jrows[0].RowKind != "single" {
		t.Errorf("v14 JudgeVerdicts = (%+v, %v), want 1 row with RowKind=single", jrows, err)
	}
}

func TestJudgePanelMetricsV15StateIORoundTripAndDedup(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	ts := now.Add(-time.Hour).UnixMilli()
	const repo = "git:github.com/org/panel"

	src := openT(t, filepath.Join(t.TempDir(), "src.db"))
	seed := []JudgeVerdictRow{
		{TS: ts, RepoID: repo, Target: "work/p", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h1", Verdict: "PASS", RowKind: "single"},
		// Same ts, model, target, criterion_hash, verdict, panel_id — distinct seats & rounds must NOT collapse!
		{TS: ts, RepoID: repo, Target: "work/p", Model: "claude-opus-5-5-high", CriterionHash: "h1", Verdict: "PASS", PanelID: "p-01", PanelRound: 1, PanelSeat: 1, ConsensusPolicy: "2/3", RowKind: "panel_seat"},
		{TS: ts, RepoID: repo, Target: "work/p", Model: "claude-opus-5-5-high", CriterionHash: "h1", Verdict: "PASS", PanelID: "p-01", PanelRound: 1, PanelSeat: 2, ConsensusPolicy: "2/3", RowKind: "panel_seat"},
		{TS: ts, RepoID: repo, Target: "work/p", Model: "claude-opus-5-5-high", CriterionHash: "h1", Verdict: "PASS", PanelID: "p-01", PanelRound: 2, PanelSeat: 1, ConsensusPolicy: "2/3", RowKind: "panel_seat"},
		{TS: ts, RepoID: repo, Target: "work/p", Model: "panel:2/3", WorkerModel: "gemini-4-neon-high", CriterionHash: "h1", Verdict: "PASS", PanelID: "p-01", PanelRound: 2, PanelSeat: 0, ConsensusPolicy: "2/3", RowKind: "panel_final"},
	}
	for _, r := range seed {
		if err := src.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("seed %+v: %v", r, err)
		}
	}

	exp, err := ExportSanitizedState(src, repo, now.Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	if exp.Schema != 15 {
		t.Fatalf("exp.Schema = %d, want 15", exp.Schema)
	}
	if len(exp.JudgeVerdicts) != 5 {
		t.Fatalf("exported JudgeVerdicts = %d, want 5", len(exp.JudgeVerdicts))
	}

	dest := openT(t, filepath.Join(t.TempDir(), "dest.db"))
	// Must-fail: schema 16 refused.
	if _, err := ImportSanitizedState(dest, SanitizedMetricsExport{Schema: 16}, false); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("ImportSanitizedState(schema 16) = %v, want ErrNewerSchema", err)
	}

	c1, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c1.JudgeVerdicts != 5 || c1.Inserted != 5 {
		t.Fatalf("first import = (%+v, %v), want 5 inserted", c1, err)
	}
	c2, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c2.Inserted != 0 || c2.Skipped != 5 {
		t.Fatalf("idempotent re-import = (%+v, %v), want 0 inserted, 5 skipped", c2, err)
	}

	// Legacy v14 export (empty RowKind): duplicates existing single row -> skipped; new v14 row -> inserted as 'single'.
	v14Payload := SanitizedMetricsExport{
		Schema: 14,
		JudgeVerdicts: []JudgeVerdictRow{
			{TS: ts, RepoID: repo, Target: "work/p", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h1", Verdict: "PASS"},
			{TS: ts + 5000, RepoID: repo, Target: "work/legacy", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", CriterionHash: "h-leg", Verdict: "FAIL"},
			// Invalid rows in import payload are skipped cleanly.
			{TS: ts + 6000, RepoID: repo, Target: "work/bad", Model: "claude-opus-5-5-high", CriterionHash: "h-bad", Verdict: "PASS", RowKind: "bogus"},
			{TS: ts + 7000, RepoID: repo, Target: "work/bad2", Model: "claude-opus-5-5-high", CriterionHash: "h-bad2", Verdict: "PASS", PanelSeat: -1},
		},
	}
	c3, err := ImportSanitizedState(dest, v14Payload, false)
	if err != nil || c3.Inserted != 1 || c3.Skipped != 3 {
		t.Fatalf("v14 compat import = (%+v, %v), want 1 inserted, 3 skipped", c3, err)
	}

	got, err := dest.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(got) != 6 {
		t.Fatalf("dest JudgeVerdicts = (%d, %v), want 6", len(got), err)
	}
	if got[0].Target != "work/legacy" || got[0].RowKind != "single" {
		t.Errorf("newest imported v14 row = %+v, want target=work/legacy row_kind=single", got[0])
	}
	type panelKey struct {
		kind, panelID string
		round, seat   int
	}
	gotByKey := make(map[panelKey]JudgeVerdictRow, len(got))
	for _, r := range got {
		if r.Target == "work/legacy" {
			continue
		}
		gotByKey[panelKey{r.RowKind, r.PanelID, r.PanelRound, r.PanelSeat}] = r
	}
	for _, want := range seed {
		k := panelKey{want.RowKind, want.PanelID, want.PanelRound, want.PanelSeat}
		act, ok := gotByKey[k]
		if !ok {
			t.Fatalf("round-tripped row missing for key %+v (got keys=%d)", k, len(gotByKey))
		}
		if act.RepoID != want.RepoID || act.Target != want.Target || act.Model != want.Model ||
			act.WorkerModel != want.WorkerModel || act.CriterionHash != want.CriterionHash ||
			act.Verdict != want.Verdict || act.PanelID != want.PanelID ||
			act.PanelRound != want.PanelRound || act.PanelSeat != want.PanelSeat ||
			act.ConsensusPolicy != want.ConsensusPolicy || act.RowKind != want.RowKind {
			t.Errorf("round-tripped row %+v != want %+v", act, want)
		}
	}
}

func TestJudgePanelTriggerCoverageSkipsPanelSeatRows(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	ts := now.Add(-time.Hour).UnixMilli()
	s := openT(t, filepath.Join(t.TempDir(), "cov.db"))
	for _, r := range []JudgeVerdictRow{
		{TS: ts, ProjectRoot: "/p", RepoID: "r", Target: "work/a", Model: "m1", CriterionHash: "h", Verdict: "PASS", PanelID: "p1", PanelRound: 1, PanelSeat: 1, ConsensusPolicy: "2/3", RowKind: "panel_seat"},
		{TS: ts, ProjectRoot: "/p", RepoID: "r", Target: "work/a", Model: "m2", CriterionHash: "h", Verdict: "PASS", PanelID: "p1", PanelRound: 1, PanelSeat: 2, ConsensusPolicy: "2/3", RowKind: "panel_seat"},
		{TS: ts, ProjectRoot: "/p", RepoID: "r", Target: "work/a", Model: "m3", CriterionHash: "h", Verdict: "FAIL", PanelID: "p1", PanelRound: 1, PanelSeat: 3, ConsensusPolicy: "2/3", RowKind: "panel_seat"},
		{TS: ts, ProjectRoot: "/p", RepoID: "r", Target: "work/a", Model: "panel:2/3", WorkerModel: "w1", CriterionHash: "h", Verdict: "PASS", PanelID: "p1", PanelRound: 1, PanelSeat: 0, ConsensusPolicy: "2/3", RowKind: "panel_final"},
	} {
		if err := s.RecordJudgeVerdict(r); err != nil {
			t.Fatalf("seed %+v: %v", r, err)
		}
	}
	var sum Summary
	if err := s.populateJudgeVerdictsHealth(&sum, ShowOptions{Project: "/p"}, nil, now.Add(-2*time.Hour), now); err != nil {
		t.Fatalf("populateJudgeVerdictsHealth: %v", err)
	}
	if sum.Health.JudgePassed != 1 || sum.Health.JudgeFailed != 0 || sum.TriggerCoverage.JudgePassed != 1 || sum.TriggerCoverage.JudgeFailed != 0 {
		t.Fatalf("panel_seat rows inflated health/coverage: health=(%d,%d) cov=(%d,%d), want (1,0)/(1,0)",
			sum.Health.JudgePassed, sum.Health.JudgeFailed, sum.TriggerCoverage.JudgePassed, sum.TriggerCoverage.JudgeFailed)
	}
}
