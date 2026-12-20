package metrics

import (
	"math"
	"testing"
	"time"
)

func TestModelEvidenceV910PolicyModelWeightsDecayAndRoles(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	s := openT(t, Path(t.TempDir()))

	// 1. PolicyModel takes precedence over session model, and works without a session row.
	if err := s.RecordTrialInput(TrialInput{
		Run: "eval/pm-override/1", Label: "eval=builder-task", Kind: "capability",
		Status: "pass", StartedAt: now.Add(-2 * time.Hour), Seconds: 12,
		Model: "session-fallback-model", PolicyModel: "gemini-4-neon-high",
	}); err != nil {
		t.Fatalf("RecordTrialInput pm-override: %v", err)
	}
	if err := s.RecordTrial(Trial{
		Run: "eval/pm-only/1", Label: "eval=reviewer-audit", Kind: "capability",
		Harness: "v9.10.0", Status: "pass", StartedAt: now.Add(-2 * time.Hour),
		Seconds: 8, PolicyModel: "claude-opus-5-5-high",
	}); err != nil {
		t.Fatalf("RecordTrial pm-only: %v", err)
	}
	// Fallback to session model when policy_model is empty.
	if err := s.RecordTrialInput(TrialInput{
		Run: "eval/session-fallback/1", Label: "eval=coding", Kind: "capability",
		Status: "fail", StartedAt: now.Add(-2 * time.Hour), Seconds: 10,
		Model: "gemini-4-carbon-high",
	}); err != nil {
		t.Fatalf("RecordTrialInput session-fallback: %v", err)
	}

	// 2. kind='bench' weighted at 0.20 vs real eval at 1.0.
	if err := s.RecordTrialInput(TrialInput{
		Run: "bench/20261122/1/gemini-5-nova-high", Label: "bench=sanity", Kind: "bench",
		Status: "pass", StartedAt: now, Seconds: 2,
		Model: "gemini-5-nova-high", PolicyModel: "gemini-5-nova-high",
	}); err != nil {
		t.Fatalf("RecordTrialInput bench: %v", err)
	}

	// 3. 56-day decay window: 45d-old trial included, 60d-old trial excluded.
	if err := s.RecordTrial(Trial{
		Run: "eval/old-45d/1", Label: "eval=builder-45d", Kind: "capability",
		Harness: "v9.10.0", Status: "pass", StartedAt: now.AddDate(0, 0, -45),
		Seconds: 5, PolicyModel: "gemini-4-window-high",
	}); err != nil {
		t.Fatalf("RecordTrial 45d: %v", err)
	}
	if err := s.RecordTrial(Trial{
		Run: "eval/old-60d/1", Label: "eval=builder-60d", Kind: "capability",
		Harness: "v9.10.0", Status: "pass", StartedAt: now.AddDate(0, 0, -60),
		Seconds: 5, PolicyModel: "gemini-4-expired-high",
	}); err != nil {
		t.Fatalf("RecordTrial 60d: %v", err)
	}

	// 4. Judge verdict (weight 0.9) and session rating (weight 0.75 + MeanTokenEfficiency + role partition).
	if _, err := s.db.Exec(
		`INSERT INTO judge_verdicts(ts, target, model, criterion_hash, verdict, worker_model) VALUES (?, 't1', 'claude-opus-5-5-high', 'h1', 'PASS', 'gemini-4-neon-high')`,
		now.UnixMilli(),
	); err != nil {
		t.Fatalf("insert judge_verdict: %v", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO sessions(id, vendor, agent_type, model, started_at, ended_at) VALUES
			('s-rev', 'agy', 'reviewer', 'claude-opus-5-5-high', ?, ?),
			('s-bld', 'agy', 'builder', 'gemini-4-neon-high', ?, ?)`,
		now.Add(-time.Hour).UnixMilli(), now.UnixMilli(),
		now.Add(-time.Hour).UnixMilli(), now.UnixMilli(),
	); err != nil {
		t.Fatalf("insert sessions: %v", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO session_ratings(session_id, evaluated_at, outcome_score, token_efficiency, plan_alignment, skill_action) VALUES
			('s-rev', ?, 5, 5, 'matched', 'none'),
			('s-bld', ?, 4, 3, 'matched', 'none')`,
		now.UnixMilli(), now.UnixMilli(),
	); err != nil {
		t.Fatalf("insert session_ratings: %v", err)
	}

	ev, err := s.ModelEvidence(time.Time{}, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("ModelEvidence: %v", err)
	}
	if _, leaked := ev["session-fallback-model"]; leaked {
		t.Errorf("policy_model did not override session model: %+v", ev["session-fallback-model"])
	}
	if got := ev["gemini-4-carbon-high"]; got.TrialRuns != 1 || got.TrialPass != 0 {
		t.Errorf("session fallback model mismatch: %+v", got)
	}
	nova := ev["gemini-5-nova-high"]
	if math.Abs(nova.DecayedRuns-0.20) > 0.01 || math.Abs(nova.DecayedSuccesses-0.20) > 0.01 {
		t.Errorf("bench trial weight = (%.4f, %.4f), want ~0.20", nova.DecayedRuns, nova.DecayedSuccesses)
	}
	if _, ok := ev["gemini-4-window-high"]; !ok {
		t.Errorf("45d-old trial excluded; expected 56d window")
	}
	if _, ok := ev["gemini-4-expired-high"]; ok {
		t.Errorf("60d-old trial included; expected 56d cutoff")
	}
	neon := ev["gemini-4-neon-high"]
	// 1.0 (eval) + 0.9 (judge verdict) + 0.75 (rating) = ~2.65 decayed runs, all in BuilderEvidence.
	if math.Abs(neon.DecayedRuns-2.65) > 0.05 || neon.BuilderEvidence.Runs != 3 || neon.JudgeEvidence.Runs != 0 || math.Abs(neon.MeanTokenEfficiency-3.0) > 1e-4 {
		t.Errorf("neon evidence = %+v", neon)
	}
	opus := ev["claude-opus-5-5-high"]
	// 1.0 (reviewer eval) + 0.75 (reviewer rating) = ~1.75 decayed runs, all in JudgeEvidence.
	if math.Abs(opus.DecayedRuns-1.75) > 0.05 || opus.JudgeEvidence.Runs != 2 || opus.BuilderEvidence.Runs != 0 || math.Abs(opus.MeanTokenEfficiency-5.0) > 1e-4 {
		t.Errorf("opus evidence = %+v", opus)
	}
}

func TestModelEvidenceEvalEmptyAndDefaultSessionCoexistence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	s := openT(t, Path(t.TempDir()))
	ts := now.Add(-time.Hour).UnixMilli()

	// Trial 1: empty-model session row inserted BEFORE valid-model session row for same run.
	if err := s.RecordTrial(Trial{
		Run: "eval/coexist-empty/1", Label: "eval=builder", Kind: "capability",
		Harness: "v9.10.0", Status: "pass", StartedAt: now.Add(-time.Hour), Seconds: 9,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, run, model, started_at, ended_at) VALUES
		('s-empty-first', 'agy', 'eval/coexist-empty/1', '', ?, ?),
		('s-valid-second', 'agy', 'eval/coexist-empty/1', 'gemini-4-coexist-high', ?, ?)`,
		ts-5000, ts-4000, ts, ts+1000); err != nil {
		t.Fatal(err)
	}

	// Trial 2: "default" session row inserted BEFORE valid-model session row for same run.
	if err := s.RecordTrial(Trial{
		Run: "eval/coexist-default/1", Label: "eval=builder", Kind: "capability",
		Harness: "v9.10.0", Status: "pass", StartedAt: now.Add(-time.Hour), Seconds: 7,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, run, model, started_at, ended_at) VALUES
		('s-default-first', 'agy', 'eval/coexist-default/1', 'default', ?, ?),
		('s-valid-after-def', 'agy', 'eval/coexist-default/1', 'claude-opus-coexist-high', ?, ?)`,
		ts-5000, ts-4000, ts, ts+1000); err != nil {
		t.Fatal(err)
	}

	ev, err := s.ModelEvidence(time.Time{}, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("ModelEvidence: %v", err)
	}
	if got := ev["gemini-4-coexist-high"]; got.EvalRuns != 1 || got.EvalPass != 1 {
		t.Errorf("empty-model sibling shadowed valid-model session: got %+v, want EvalRuns=1 EvalPass=1", got)
	}
	if got := ev["claude-opus-coexist-high"]; got.EvalRuns != 1 || got.EvalPass != 1 {
		t.Errorf("default-model sibling shadowed valid-model session: got %+v, want EvalRuns=1 EvalPass=1", got)
	}
}

func TestWaveModelEvidenceDecayedAndBuilder(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	s := openT(t, Path(t.TempDir()))

	// Wave-only model: 1 PASS (1d ago, seconds), 1 FAIL (14d ago, ms), plus ignored RUNNING & default rows.
	if _, err := s.db.Exec(
		`INSERT INTO work_waves(stamp, worker, project_root, state, model, updated_at, setup_s, agy_s, check_s) VALUES
			('w1', 'a', '/repo', 'PASS', 'gemini-wave-only', ?, 5, 20, 5),
			('w1', 'b', '/repo', 'FAIL', 'gemini-wave-only', ?, 2, 8, 0),
			('w1', 'c', '/repo', 'RUNNING', 'gemini-wave-only', ?, 1, 1, 1),
			('w1', 'd', '/repo', 'PASS', 'default', ?, 1, 1, 1)`,
		now.Add(-day).Unix(),
		now.Add(-14*day).UnixMilli(),
		now.Add(-time.Hour).Unix(),
		now.Add(-time.Hour).Unix(),
	); err != nil {
		t.Fatalf("insert wave-only rows: %v", err)
	}

	// Coexisting wave + trial model: 1 PASS wave (7d ago), 1 FAIL wave (14d ago), 1 PASS trial (1d ago).
	if _, err := s.db.Exec(
		`INSERT INTO work_waves(stamp, worker, project_root, state, model, updated_at, setup_s, agy_s, check_s) VALUES
			('w2', 'a', '/repo', 'PASS', 'gemini-wave-trial-high', ?, 10, 30, 10),
			('w2', 'b', '/repo', 'FAIL', 'gemini-wave-trial-high', ?, 5, 15, 0)`,
		now.Add(-7*day).Unix(),
		now.Add(-14*day).Unix(),
	); err != nil {
		t.Fatalf("insert wave+trial wave rows: %v", err)
	}
	if err := s.RecordTrialInput(TrialInput{
		Run: "eval/wave-coexist/1", Label: "eval=builder", Kind: "capability",
		Status: "pass", StartedAt: now.Add(-day), Seconds: 15,
		Model: "gemini-wave-trial-high", PolicyModel: "gemini-wave-trial-high",
	}); err != nil {
		t.Fatalf("RecordTrialInput: %v", err)
	}

	ev, err := s.ModelEvidence(now.AddDate(0, 0, -30), now)
	if err != nil {
		t.Fatalf("ModelEvidence: %v", err)
	}
	if _, leaked := ev["default"]; leaked {
		t.Errorf("default model leaked into ModelEvidence: %+v", ev["default"])
	}

	w1 := math.Pow(0.5, 1.0/14.0)
	w7 := math.Pow(0.5, 7.0/14.0)
	w14 := 0.5

	only := ev["gemini-wave-only"]
	if only.WorkRuns != 2 || only.WorkPass != 1 || only.WorkMeanSeconds != 20 {
		t.Errorf("wave-only work stats = %+v, want WorkRuns=2 WorkPass=1 WorkMeanSeconds=20", only)
	}
	wantOnlyRuns := w1 + w14
	wantOnlySucc := w1
	if math.Abs(only.DecayedRuns-wantOnlyRuns) > 1e-9 || math.Abs(only.DecayedSuccesses-wantOnlySucc) > 1e-9 {
		t.Errorf("wave-only decayed = (%v, %v), want (%v, %v)", only.DecayedRuns, only.DecayedSuccesses, wantOnlyRuns, wantOnlySucc)
	}
	if only.BuilderEvidence.Runs != 2 || only.BuilderEvidence.Pass != 1 ||
		math.Abs(only.BuilderEvidence.DecayedRuns-wantOnlyRuns) > 1e-9 ||
		math.Abs(only.BuilderEvidence.DecayedSuccesses-wantOnlySucc) > 1e-9 ||
		only.JudgeEvidence.Runs != 0 {
		t.Errorf("wave-only role evidence = (builder=%+v, judge=%+v), want builder Runs=2 Pass=1 Decayed=(%v,%v)",
			only.BuilderEvidence, only.JudgeEvidence, wantOnlyRuns, wantOnlySucc)
	}

	both := ev["gemini-wave-trial-high"]
	if both.WorkRuns != 2 || both.WorkPass != 1 || both.TrialRuns != 1 || both.TrialPass != 1 {
		t.Errorf("wave+trial counts = %+v, want Work=2/1 Trial=1/1", both)
	}
	wantBothRuns := w7 + w14 + w1
	wantBothSucc := w7 + w1
	if math.Abs(both.DecayedRuns-wantBothRuns) > 1e-9 || math.Abs(both.DecayedSuccesses-wantBothSucc) > 1e-9 {
		t.Errorf("wave+trial decayed = (%v, %v), want (%v, %v)", both.DecayedRuns, both.DecayedSuccesses, wantBothRuns, wantBothSucc)
	}
	if both.BuilderEvidence.Runs != 3 || both.BuilderEvidence.Pass != 2 ||
		math.Abs(both.BuilderEvidence.DecayedRuns-wantBothRuns) > 1e-9 ||
		math.Abs(both.BuilderEvidence.DecayedSuccesses-wantBothSucc) > 1e-9 {
		t.Errorf("wave+trial BuilderEvidence = %+v, want Runs=3 Pass=2 Decayed=(%v,%v)",
			both.BuilderEvidence, wantBothRuns, wantBothSucc)
	}
}
