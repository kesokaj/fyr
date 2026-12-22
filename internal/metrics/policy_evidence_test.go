package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestPolicyEvidenceTier1StratifiedAndSimpsonIsolation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	s, err := Open(Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Seed matched Tier 1 eval trials across two labels (easy + hard) with
	// different run counts per model so pooling would trigger Simpson's paradox.
	sec := func(v int64) *int64 { return &v }
	recordN := func(prefix, label, model string, passN, failN int, durS, toks int64) {
		for i := 0; i < passN+failN; i++ {
			st, cause := "pass", ""
			if i >= passN {
				st, cause = "fail", "wrong"
			}
			if err := s.RecordTrial(Trial{
				Run:   prefix + "-" + label + "-" + model + "-" + string(rune('a'+i)),
				Label: label, Kind: "capability", Harness: "v11", Status: st, Cause: cause,
				StartedAt: now.Add(-time.Duration(i+1) * time.Hour),
				Seconds:   durS + 5, SessionSeconds: sec(durS), PolicyModel: model, Tokens: toks,
			}); err != nil {
				t.Fatalf("RecordTrial: %v", err)
			}
		}
	}
	recordN("r1", "eval=builder-easy", "gemini-4-alpha-high", 6, 0, 40, 8000)
	recordN("r2", "eval=builder-hard", "gemini-4-alpha-high", 1, 4, 120, 30000)
	recordN("r3", "eval=builder-easy", "gemini-4-beta-high", 2, 0, 20, 4000)
	recordN("r4", "eval=builder-hard", "gemini-4-beta-high", 4, 1, 60, 15000)
	// Also record a bench trial (distinct kind & label) and a duplicate run in dev-eval store.
	if err := s.RecordTrial(Trial{
		Run: "bench-1", Label: "bench=sanity", Kind: "bench", Harness: "v11",
		Status: "pass", StartedAt: now.Add(-time.Hour), Seconds: 10, PolicyModel: "gemini-4-alpha-high",
	}); err != nil {
		t.Fatal(err)
	}

	// Dev eval fallback adds one new trial and duplicates one existing run (must dedup).
	devPath := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "metrics.db")
	devS, err := Open(devPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := devS.RecordTrial(Trial{
		Run: "r1-eval=builder-easy-gemini-4-alpha-high-a", Label: "eval=builder-easy", Kind: "capability",
		Harness: "v11", Status: "pass", StartedAt: now.Add(-time.Hour), Seconds: 40, SessionSeconds: sec(40),
		PolicyModel: "gemini-4-alpha-high", Tokens: 8000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := devS.RecordTrial(Trial{
		Run: "dev-only-1", Label: "eval=reviewer", Kind: "capability",
		Harness: "v11", Status: "pass", StartedAt: now.Add(-2 * time.Hour), Seconds: 50, SessionSeconds: sec(45),
		PolicyModel: "gemini-4-beta-high", Tokens: 9000,
	}); err != nil {
		t.Fatal(err)
	}
	devS.Close()

	ev, err := LoadPolicyEvidenceRO(home, now.AddDate(0, 0, -14), now)
	if err != nil {
		t.Fatalf("LoadPolicyEvidenceRO: %v", err)
	}
	if !ev.HasStore {
		t.Fatal("HasStore = false, want true")
	}
	findEval := func(label, model string) (models.EvalStratifiedRow, bool) {
		for _, r := range ev.EvalRows {
			if r.Label == label && r.Model == model {
				return r, true
			}
		}
		return models.EvalStratifiedRow{}, false
	}
	// Verify separate strata (NOT pooled) and deduplication of r1-...-a.
	easyA, ok := findEval("eval=builder-easy", "gemini-4-alpha-high")
	if !ok || easyA.Runs != 6 || easyA.Pass != 6 || easyA.MedianSeconds != 40 || easyA.MedianTokens != 8000 {
		t.Fatalf("easyA = (%+v, %v), want 6/6 @ 40s / 8000 tok", easyA, ok)
	}
	if easyA.WilsonLow <= 0.5 || easyA.WilsonHigh != 1.0 {
		t.Errorf("easyA Wilson95 = [%.4f, %.4f], want (0.5..1.0]", easyA.WilsonLow, easyA.WilsonHigh)
	}
	hardA, ok := findEval("eval=builder-hard", "gemini-4-alpha-high")
	if !ok || hardA.Runs != 5 || hardA.Pass != 1 || hardA.PassRate != 0.2 {
		t.Fatalf("hardA = (%+v, %v), want 1/5 (0.2)", hardA, ok)
	}
	hardB, ok := findEval("eval=builder-hard", "gemini-4-beta-high")
	if !ok || hardB.Runs != 5 || hardB.Pass != 4 || hardB.PassRate != 0.8 || hardB.MedianSeconds != 60 {
		t.Fatalf("hardB = (%+v, %v), want 4/5 (0.8) @ 60s", hardB, ok)
	}
	devRev, ok := findEval("eval=reviewer", "gemini-4-beta-high")
	if !ok || devRev.Runs != 1 || devRev.MedianSeconds != 45 || devRev.MedianTokens != 9000 {
		t.Fatalf("dev-eval fallback row = (%+v, %v), want 1/1 @ 45s / 9000 tok", devRev, ok)
	}
}

func TestPolicyEvidenceTier2SeparateJudgeVsWorkerCredit(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	s, err := Open(Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Seed 2 rated production sessions + steps for reviewer role, plus 1 eval session (must be excluded from Tier 2).
	ts := now.Add(-2 * time.Hour).UnixMilli()
	for _, q := range []string{
		`INSERT INTO sessions(id, vendor, project_root, agent_type, model, label, started_at, ended_at, duration_ms)
		 VALUES ('s1', 'agy', '/repo', 'reviewer', 'gemini-4-beta-high', '', ?, ?, 30000)`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type, model, label, started_at, ended_at, duration_ms)
		 VALUES ('s2', 'agy', '/repo', 'reviewer', 'gemini-4-beta-high', '', ?, ?, 50000)`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type, model, label, started_at, ended_at, duration_ms)
		 VALUES ('s-eval', 'agy', '/repo', 'reviewer', 'gemini-4-beta-high', 'eval=reviewer', ?, ?, 99000)`,
		`INSERT INTO steps(session_id, ext_id, ts, kind, tok_in, tok_out, cache_read, cache_write)
		 VALUES ('s1', 'e1', ?, 'model', 1000, 500, 500, 0)`,
		`INSERT INTO steps(session_id, ext_id, ts, kind, tok_in, tok_out, cache_read, cache_write)
		 VALUES ('s2', 'e1', ?, 'model', 3000, 1000, 0, 0)`,
	} {
		if strings.Contains(q, "sessions") {
			if _, err := s.db.Exec(q, ts, ts+30000); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := s.db.Exec(q, ts); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.UpsertSessionRatings([]SessionRating{
		{SessionID: "s1", ProjectRoot: "/repo", EvaluatedAt: ts, OutcomeScore: 5, TokenEfficiency: 4, PlanAlignment: "matched"},
		{SessionID: "s2", ProjectRoot: "/repo", EvaluatedAt: ts, OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "partial"},
	}); err != nil {
		t.Fatal(err)
	}

	// Judge catches 3 worker bugs (FAIL) + 1 worker PASS -> worker gets 1/4, judge gets 4/4 completed (0 errors).
	for i, verd := range []string{"FAIL", "FAIL", "FAIL", "PASS"} {
		if err := s.RecordJudgeVerdict(JudgeVerdictRow{
			TS: now.Add(-time.Duration(i+1) * time.Hour).UnixMilli(), ProjectRoot: "/repo", Target: "work/s",
			Model: "gemini-4-judge-xhigh", WorkerModel: "gemini-4-worker-high",
			CriterionHash: "h1", Verdict: verd,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Orchestration run where worker ESCALATED and judge issued FAIL -> worker gets fail, judge gets completed catch.
	if err := s.InsertOrchestrationRun(OrchestrationRunRow{
		ID: "orch-1", TS: now.Add(-30 * time.Minute).Format(time.RFC3339), Kind: "phase_loop",
		Status: "ESCALATE", DurationMS: 120000, WorkerModel: "gemini-4-worker-high",
		JudgeModel: "gemini-4-judge-xhigh", Verdict: "FAIL",
	}); err != nil {
		t.Fatal(err)
	}
	// Timed-out orchestration run with empty verdict -> judge gets ErrorVerdicts (NOT Completed).
	if err := s.InsertOrchestrationRun(OrchestrationRunRow{
		ID: "orch-2", TS: now.Add(-20 * time.Minute).Format(time.RFC3339), Kind: "phase_loop",
		Status: "timeout", DurationMS: 180000, WorkerModel: "gemini-4-worker-high",
		JudgeModel: "gemini-4-judge-xhigh", Verdict: "",
	}); err != nil {
		t.Fatal(err)
	}

	ev, err := s.PolicyEvidence(now.AddDate(0, 0, -7), now)
	if err != nil {
		t.Fatalf("PolicyEvidence: %v", err)
	}
	var revRow, workerRow models.RoleTelemetryRow
	for _, r := range ev.RoleRows {
		switch {
		case r.Role == "reviewer" && r.Model == "gemini-4-beta-high":
			revRow = r
		case r.Role == "builder" && r.Model == "gemini-4-worker-high":
			workerRow = r
		case r.Model == "gemini-4-judge-xhigh":
			t.Errorf("judge verdict leaked into RoleRows: %+v", r)
		}
	}
	if revRow.Sessions != 2 || revRow.RatingRuns != 2 || revRow.OutcomePass != 1 || revRow.MedianSeconds != 40 || revRow.MedianTokens != 3000 {
		t.Errorf("revRow = %+v, want 2 sessions (eval excluded), 1/2 pass, 40s, 3000 tok", revRow)
	}
	if workerRow.OutcomeRuns != 5 || workerRow.OutcomePass != 1 || workerRow.WorkerJudgeRuns != 4 || workerRow.WorkerOrchRuns != 1 {
		t.Errorf("workerRow = %+v, want 1/5 (4 judge + 1 orch)", workerRow)
	}
	if len(ev.JudgeRows) != 1 || ev.JudgeRows[0].Model != "gemini-4-judge-xhigh" ||
		ev.JudgeRows[0].Runs != 6 || ev.JudgeRows[0].Completed != 5 ||
		ev.JudgeRows[0].FailVerdicts != 4 || ev.JudgeRows[0].PassVerdicts != 1 || ev.JudgeRows[0].ErrorVerdicts != 1 {
		t.Errorf("JudgeRows = %+v, want 6 runs (5 completed: 4 FAIL catches, 1 PASS; 1 timeout error)", ev.JudgeRows)
	}
}

func TestLoadPolicyEvidenceROReadOnlyAndSymlinkRefusal(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// 1. Missing store -> HasStore=false, nil error, zero files/dirs created.
	emptyHome := t.TempDir()
	ev, err := LoadPolicyEvidenceRO(emptyHome, now.AddDate(0, 0, -7), now)
	if err != nil || ev.HasStore {
		t.Fatalf("missing store: (%+v, %v), want HasStore=false nil", ev, err)
	}
	if _, err := os.Stat(filepath.Join(emptyHome, harness.StateDir)); !os.IsNotExist(err) {
		t.Fatalf("missing store created state dir: err=%v", err)
	}

	// 2. Symlinked metrics.db -> fail closed error.
	symHome := t.TempDir()
	targetHome := t.TempDir()
	ts, err := Open(Path(targetHome))
	if err != nil {
		t.Fatal(err)
	}
	ts.Close()
	if err := os.MkdirAll(filepath.Dir(Path(symHome)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(Path(targetHome), Path(symHome)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPolicyEvidenceRO(symHome, now.AddDate(0, 0, -7), now); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink metrics.db err = %v, want symlink refusal", err)
	}

	// 2b. Symlinked metrics.db-wal companion -> fail closed error (never falls through to open).
	walSymHome := t.TempDir()
	ws, err := Open(Path(walSymHome))
	if err != nil {
		t.Fatal(err)
	}
	ws.Close()
	walTarget := filepath.Join(t.TempDir(), "evil-wal")
	if err := os.WriteFile(walTarget, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(Path(walSymHome) + "-wal")
	if err := os.Symlink(walTarget, Path(walSymHome)+"-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPolicyEvidenceRO(walSymHome, now.AddDate(0, 0, -7), now); err == nil {
		t.Fatal("symlink metrics.db-wal succeeded, want fail-closed error")
	}

	// 3. Regular metrics.db -> untouched checksum + PolicySuggestPointer works read-only.
	dbBytesBefore, err := os.ReadFile(Path(targetHome))
	if err != nil {
		t.Fatal(err)
	}
	sumBefore := sha256HexBytes(dbBytesBefore)
	if _, err := LoadPolicyEvidenceRO(targetHome, now.AddDate(0, 0, -7), now); err != nil {
		t.Fatalf("LoadPolicyEvidenceRO regular: %v", err)
	}
	dbBytesAfter, err := os.ReadFile(Path(targetHome))
	if err != nil {
		t.Fatal(err)
	}
	if sha256HexBytes(dbBytesAfter) != sumBefore {
		t.Fatal("LoadPolicyEvidenceRO modified metrics.db bytes")
	}

	// PolicySuggestPointer: returns "" without catalog, returns 1-line pointer with retiring model.
	openS, err := Open(Path(targetHome))
	if err != nil {
		t.Fatal(err)
	}
	defer openS.Close()
	if got := PolicySuggestPointer(openS, targetHome, now.AddDate(0, 0, -7), now); got != "" {
		t.Errorf("pointer without catalog = %q, want empty", got)
	}
	cat := models.Catalog{
		UpdatedAt: now.Format(time.RFC3339),
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", RetiringOn: "2026-12-31"},
			{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: models.ModelEvidence{DecayedRuns: 5, DecayedSuccesses: 5}},
		},
		Picks: map[string]models.RolePick{"builder": {Role: "builder", Model: "gemini-4-alpha-high"}},
	}
	if err := models.SaveCatalog(targetHome, cat); err != nil {
		t.Fatal(err)
	}
	ptr := PolicySuggestPointer(openS, targetHome, now.AddDate(0, 0, -7), now)
	if !strings.Contains(ptr, "Model policy:") || !strings.Contains(ptr, "REPLACE builder") || !strings.Contains(ptr, "fyr models policy suggest") {
		t.Errorf("PolicySuggestPointer = %q, want REPLACE builder pointer", ptr)
	}

	// 4. Missing primary metrics.db with dev/fyr-eval DB loads Tier 1 evals ONLY (zero Tier 2 production leak).
	devOnlyHome := t.TempDir()
	devPath := filepath.Join(devOnlyHome, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "metrics.db")
	ds, err := Open(devPath)
	if err != nil {
		t.Fatal(err)
	}
	tsMS := now.Add(-time.Hour).UnixMilli()
	if _, err := ds.db.Exec(`INSERT INTO sessions(id, vendor, project_root, agent_type, model, label, started_at, ended_at) VALUES ('dev-s1', 'agy', '/sb', 'builder', 'gemini-4-alpha-high', '', ?, ?)`, tsMS, tsMS+1000); err != nil {
		t.Fatal(err)
	}
	if err := ds.RecordTrial(Trial{
		Run: "dev-t1", Label: "eval=builder", Kind: "capability", Harness: "v11", Status: "pass",
		StartedAt: now.Add(-time.Hour), Seconds: 20, PolicyModel: "gemini-4-alpha-high",
	}); err != nil {
		t.Fatal(err)
	}
	ds.Close()
	devEv, err := LoadPolicyEvidenceRO(devOnlyHome, now.AddDate(0, 0, -7), now)
	if err != nil || !devEv.HasStore || len(devEv.EvalRows) != 1 || len(devEv.RoleRows) != 0 || len(devEv.JudgeRows) != 0 {
		t.Fatalf("dev-only fallback leaked Tier 2 telemetry: err=%v ev=%+v", err, devEv)
	}
}

func sha256HexBytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestPolicyEvidenceOrchNonPassStatusesNotJudgeErrors(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	s, err := Open(Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Legitimate non-passing orchestration outcomes with empty verdict must count as
	// judge Completed (not ErrorVerdicts).
	for i, st := range []string{"no-ship", "no_ship", "fail", "failed", "escalate", "escalated"} {
		if err := s.InsertOrchestrationRun(OrchestrationRunRow{
			ID:          "orch-nonpass-" + st,
			TS:          now.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339),
			Kind:        "release",
			Status:      st,
			DurationMS:  10000,
			WorkerModel: "gemini-4-worker-high",
			JudgeModel:  "gemini-4-judge-xhigh",
			Verdict:     "",
		}); err != nil {
			t.Fatalf("InsertOrchestrationRun(%s): %v", st, err)
		}
	}
	// True error statuses with empty verdict must still count as judge ErrorVerdicts.
	for i, st := range []string{"error", "timeout", "parse_error"} {
		if err := s.InsertOrchestrationRun(OrchestrationRunRow{
			ID:          "orch-err-" + st,
			TS:          now.Add(-time.Duration(i+10) * time.Minute).Format(time.RFC3339),
			Kind:        "phase_loop",
			Status:      st,
			DurationMS:  15000,
			WorkerModel: "gemini-4-worker-high",
			JudgeModel:  "gemini-4-judge-xhigh",
			Verdict:     "",
		}); err != nil {
			t.Fatalf("InsertOrchestrationRun(%s): %v", st, err)
		}
	}

	ev, err := s.PolicyEvidence(now.AddDate(0, 0, -7), now)
	if err != nil {
		t.Fatalf("PolicyEvidence: %v", err)
	}
	if len(ev.JudgeRows) != 1 {
		t.Fatalf("JudgeRows = %+v, want 1 row", ev.JudgeRows)
	}
	jr := ev.JudgeRows[0]
	if jr.Runs != 9 || jr.Completed != 6 || jr.ErrorVerdicts != 3 {
		t.Fatalf("JudgeRow = %+v, want Runs=9 Completed=6 ErrorVerdicts=3", jr)
	}
}

func TestPolicyEvidenceRefusesSymlinkedCompanionFiles(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, suffix := range []string{"-wal", "-shm"} {
		t.Run("symlink"+suffix, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			s, err := Open(Path(home))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			decoy := filepath.Join(t.TempDir(), "decoy")
			if err := os.WriteFile(decoy, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			comp := Path(home) + suffix
			_ = os.Remove(comp)
			if err := os.Symlink(decoy, comp); err != nil {
				t.Fatal(err)
			}
			_, err = LoadPolicyEvidenceRO(home, now.AddDate(0, 0, -7), now)
			if err == nil {
				t.Fatalf("LoadPolicyEvidenceRO succeeded with symlinked %s, want error", suffix)
			}
			if !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("LoadPolicyEvidenceRO(%s) err = %q, want regular-file refusal (not masked snapshot error)", suffix, err)
			}
		})
	}
}
