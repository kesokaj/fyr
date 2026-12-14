package auto

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/sim"
)

func TestSIMAutoEvalGateEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("dominant-model-7d-fallback-and-operator-problem-id", testSIMEvalGateDominantModelAndOperatorID)
	t.Run("sim-record-failure-fails-open-preserving-applied-sha", testSIMEvalGateRecordFailOpen)
	t.Run("predicted-rows-respect-session-cap", testSIMEvalGatePredictedRowsCap)
	t.Run("session-cap-stop-verdicts", testSIMEvalGateSessionCapVerdicts)
}

func seedDominantModelMetrics(t *testing.T, home, root, model string, now time.Time) {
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
	ts := now.Add(-48 * time.Hour).UnixMilli()
	if _, err := db.Exec(`INSERT INTO sessions(id, vendor, project_root, model, started_at, ended_at) VALUES ('dom-1', 'agy', ?, ?, ?, ?)`, root, model, ts, ts+500); err != nil {
		t.Fatal(err)
	}
}

func testSIMEvalGateDominantModelAndOperatorID(t *testing.T) {
	t.Parallel()
	home, realHome := t.TempDir(), t.TempDir()
	root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
	seedDominantModelMetrics(t, home, root, "gemini-fallback-model", runAt)
	if err := ensureDir(home); err != nil {
		t.Fatal(err)
	}
	if err := saveState(home, State{Date: runAt.Format("2006-01-02"), Projects: map[string]Project{root: {LastClass: ClassRetroLite}}}); err != nil {
		t.Fatal(err)
	}
	opRes, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
		RootCause: "operator authored root cause", What: "operator baseline",
		SourceKind: "retro_harness", EvalVerdict: "none", FieldStatus: "n/a",
		Provenance: "operator", Now: runAt.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest := `{"kind":"sim_manifest","problem_id":"` + opRes.ProblemID + `","root_cause":"worker rephrased cause","rationale":"tighten alpha wording"}`
	var out bytes.Buffer
	o := gateOpts(home, realHome, root, &out)
	o.Work = makeManifestBranchWork(t, root, "---\nname: alpha\ndescription: alpha\n---\n# alpha v2\n", manifest)
	o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
		return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs}, nil
	}
	if err := Run(o, false); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	det, err := brain.GetSIMProblem(home, opRes.ProblemID)
	if err != nil || len(det.Attempts) != 2 {
		t.Fatalf("GetSIMProblem = %+v (err=%v), want 2 attempts", det, err)
	}
	if det.Problem.RootCause != "operator authored root cause" || det.Problem.Provenance != "operator" {
		t.Errorf("operator problem mutated: %+v", det.Problem)
	}
	if det.Attempts[0].PolicyModel != "gemini-fallback-model" || det.Attempts[0].EvalVerdict != "kept" {
		t.Errorf("latest attempt = %+v, want fallback PolicyModel + kept", det.Attempts[0])
	}
}

func testSIMEvalGateRecordFailOpen(t *testing.T) {
	t.Parallel()
	home, realHome := t.TempDir(), t.TempDir()
	root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
	parentSHA := git(t, root, "rev-parse", "HEAD")
	manifest := `{"kind":"sim_manifest","problem_id":"SIM-P999","rationale":"points at nonexistent problem"}`
	var out bytes.Buffer
	o := gateOpts(home, realHome, root, &out)
	o.Work = makeManifestBranchWork(t, root, "---\nname: alpha\ndescription: alpha\n---\n# alpha v2\n", manifest)
	o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
		return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs, PolicyModel: "gemini-4-neon-xhigh"}, nil
	}
	if err := Run(o, false); err != nil {
		t.Fatalf("Run should fail open on SIM record error: %v\n%s", err, out.String())
	}
	if head := git(t, root, "rev-parse", "HEAD"); head == parentSHA {
		t.Errorf("applied commit was lost when SIM record failed")
	}
	reps := reports(t, home)
	if len(reps) == 0 || !strings.Contains(reps[0].Body, "sim/record-failed") {
		t.Errorf("report missing sim/record-failed finding: %+v", reps)
	}
}

func testSIMEvalGatePredictedRowsCap(t *testing.T) {
	t.Parallel()
	extra := "| `extra-2` |  | use skills/beta/SKILL.md |  | `true` |  | named | 1 | capability | extra |  |\n"
	home, realHome := t.TempDir(), t.TempDir()
	root, holdoutPath, _ := initHarnessEvalGateFixture(t, home, realHome, extra)
	base, err := collectGateRows(home, root, holdoutPath, []string{"alpha"}, ClassHarnessEdit)
	if err != nil || len(base) != 3 {
		t.Fatalf("collectGateRows = %+v (err=%v), want 3", base, err)
	}
	m := &simManifest{PredictedRows: []string{"alpha", "untouched", "extra-2", "nonexistent"}}
	got := appendPredictedGateRows(home, root, base, m)
	if len(got) != 4 || got[3].ID != "untouched" {
		t.Errorf("appendPredictedGateRows = %+v, want 4 rows capped at maxEvalGateSessions with untouched appended", got)
	}
}

func testSIMEvalGateSessionCapVerdicts(t *testing.T) {
	t.Parallel()
	home, realHome := t.TempDir(), t.TempDir()
	root, holdoutPath, propID := initHarnessEvalGateFixture(t, home, realHome, "")
	parentSHA := git(t, root, "rev-parse", "HEAD")
	candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", "---\nname: alpha\ndescription: alpha\n---\n# alpha v2\n", "cand")
	git(t, root, "update-ref", "refs/heads/work/auto-sim-cap", candSHA)
	manifest := &simManifest{RootCause: "cap hit with scores", MechanismClass: "prompt_guidance", Rationale: "hit 24 session cap", PredictedRows: []string{"alpha", "alpha-4"}}

	var out bytes.Buffer
	o := gateOpts(home, realHome, root, &out)
	o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
		return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs}, nil
	}
	r := &run{ctx: context.Background(), o: o, env: o.env(), cfg: Config{Enabled: true, ConversationIdle: "1h"}, say: func(string) {}}
	snap, err := takeCheckoutSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	overRows := []gateRow{
		{ID: "alpha"}, {ID: "alpha-2"}, {ID: "alpha-3"}, {ID: "alpha-4"},
		{ID: "secret-holdout", SuiteFile: holdoutPath, IsHoldout: true},
	}
	task := Task{ID: propID, Class: ClassHarnessEdit, Outcome: OutcomeEvalGate}
	simCtx := newGateSIMCtx(root, task, parentSHA, candSHA, []string{"alpha"}, manifest, "")
	r.runEvalGateRows(context.Background(), root, task, Kickoff{Name: "auto-sim-cap", Branch: "work/auto-sim-cap"}, isolate.RunnerIsolate, isolate.RunnerIsolate, snap, nil, isolate.WorkerResult{Base: parentSHA, Head: candSHA, Verdict: "PASS"}, simCtx, overRows)

	att := mustSingleSIMDetail(t, home).Attempts[0]
	if att.EvalVerdict != "not_kept" || att.FieldStatus != "n/a" || att.EvalTotal != 4 {
		t.Errorf("session-cap with scores attempt = %+v, want not_kept with 4 evaluated rows", att)
	}
}

func TestAutoPreEvalDupDiffShortCircuit(t *testing.T) {
	t.Parallel()

	alphaV2 := "---\nname: alpha\ndescription: alpha\n---\n# alpha v2\n- step 1\n- step 2\n- step 3\n- step 4\n- step 5\n- step 6\n- step 7\n- step 8\n- step 9\n- step 10\n"
	alphaV2Dup := alphaV2 + "- step 11\n" // 12/13 lines match -> Jaccard >= 0.85

	t.Run("problem-id-match-not-kept-short-circuits", func(t *testing.T) {
		home, realHome := t.TempDir(), t.TempDir()
		root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
		seedDominantModelMetrics(t, home, root, "gemini-4-neon-xhigh", runAt)
		parentSHA := git(t, root, "rev-parse", "HEAD")
		candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", alphaV2, "prior")
		rawDiff, err := applyGitBytes(root, nil, "diff", "--unified=0", "--no-color", "--end-of-options", parentSHA, candSHA, "--", "skills/")
		if err != nil {
			t.Fatal(err)
		}
		priorSig := sim.NormalizeDiffSignature(string(rawDiff))
		prior, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "dup alpha root cause", SourceKind: "auto_harness_edit",
			PolicyModel: "gemini-4-neon-xhigh", Files: []string{"skills/alpha/SKILL.md"},
			What: "prior failed attempt", EvalVerdict: "not_kept", FieldStatus: "n/a",
			DiffSig: priorSig, Provenance: "derived", Now: runAt.Add(-time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		evalCalls := 0
		manifest := `{"kind":"sim_manifest","problem_id":"` + prior.ProblemID + `","rationale":"re-try alpha","cue":"when editing alpha"}`
		var out bytes.Buffer
		o := gateOpts(home, realHome, root, &out)
		o.Work = makeManifestBranchWork(t, root, alphaV2Dup, manifest)
		o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
			evalCalls++
			return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs}, nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if evalCalls != 0 {
			t.Errorf("evalCalls = %d, want 0 on duplicate-diff short-circuit", evalCalls)
		}
		if head := git(t, root, "rev-parse", "HEAD"); head != parentSHA {
			t.Errorf("HEAD moved on duplicate-diff short-circuit")
		}
		if branches := git(t, root, "branch", "--list", "work/*"); branches == "" {
			t.Errorf("worker branch was not kept")
		}
		det, err := brain.GetSIMProblem(home, prior.ProblemID)
		if err != nil || len(det.Attempts) != 2 {
			t.Fatalf("GetSIMProblem = %+v (err=%v), want 2 attempts", det, err)
		}
		newest := det.Attempts[0]
		if newest.EvalVerdict != "not_kept" || newest.Attribution != sim.AttributionDuplicateDiff || newest.DiffSig == "" || newest.Cue != "when editing alpha" {
			t.Errorf("newest SIM attempt = %+v", newest)
		}
		s, err := metrics.Open(metrics.Path(home))
		if err != nil {
			t.Fatal(err)
		}
		bgRuns, err := s.QueryBackgroundRuns(time.Time{}, time.Time{})
		s.Close()
		if err != nil || len(bgRuns) != 1 || bgRuns[0].DupShortCircuits != 1 || bgRuns[0].EvalSessionsSaved != 18 {
			t.Fatalf("background_runs = %+v (err=%v), want DupShortCircuits=1 EvalSessionsSaved=18", bgRuns, err)
		}
		reps := reports(t, home)
		if len(reps) == 0 || !strings.Contains(reps[0].Body, "eval-gate/duplicate-diff") {
			t.Errorf("report missing eval-gate/duplicate-diff finding: %+v", reps)
		}
	})

	t.Run("reverted-match-and-empty-problem-id-prefix-fallback", func(t *testing.T) {
		home, realHome := t.TempDir(), t.TempDir()
		root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
		parentSHA := git(t, root, "rev-parse", "HEAD")
		candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", alphaV2, "prior")
		rawDiff, err := applyGitBytes(root, nil, "diff", "--unified=0", "--no-color", "--end-of-options", parentSHA, candSHA, "--", "skills/")
		if err != nil {
			t.Fatal(err)
		}
		priorSig := sim.NormalizeDiffSignature(string(rawDiff))
		// Unrelated beta attempt with same diff_sig must NOT trigger alpha fallback;
		// reverted alpha attempt with empty policy_model MUST trigger when current policy_model == "".
		if _, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "beta problem", SourceKind: "auto_harness_edit",
			Files: []string{"skills/beta/SKILL.md"}, What: "beta failed",
			EvalVerdict: "not_kept", FieldStatus: "n/a", DiffSig: priorSig,
			Provenance: "derived", Now: runAt.Add(-2 * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		evalCalls := 0
		var out bytes.Buffer
		o := gateOpts(home, realHome, root, &out)
		o.Work = makeCandidateBranchWork(t, root, alphaV2)
		o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
			evalCalls++
			return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs}, nil
		}
		// Only beta prior attempt exists -> novel for alpha, eval runs (and passes, applying alphaV2!).
		// Wait: test against reverted alpha attempt directly before running eval.
		if _, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "alpha reverted problem", SourceKind: "auto_harness_edit",
			PolicyModel: "", Files: []string{"skills/alpha/SKILL.md"},
			What: "alpha reverted", EvalVerdict: "kept", FieldStatus: "reverted",
			DiffSig: priorSig, Provenance: "derived", Now: runAt.Add(-time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if evalCalls != 0 {
			t.Errorf("evalCalls = %d, want 0 via skills/alpha/ fallback + reverted + empty policy_model", evalCalls)
		}
	})

	t.Run("empty-policy-model-does-not-wildcard-nonempty-prior", func(t *testing.T) {
		home, realHome := t.TempDir(), t.TempDir()
		root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
		parentSHA := git(t, root, "rev-parse", "HEAD")
		candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", alphaV2, "prior")
		rawDiff, err := applyGitBytes(root, nil, "diff", "--unified=0", "--no-color", "--end-of-options", parentSHA, candSHA, "--", "skills/")
		if err != nil {
			t.Fatal(err)
		}
		priorSig := sim.NormalizeDiffSignature(string(rawDiff))
		if _, matched := matchDuplicateSIMDiff(priorSig, "", nil, []string{"alpha"}, false, time.Time{}, []brain.SIMAttempt{{
			EvalVerdict: "not_kept", PolicyModel: "gemini-4-neon-xhigh", DiffSig: priorSig,
		}}); matched {
			t.Fatalf("empty policyModel wildcarded non-empty prior PolicyModel")
		}
		prior, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "alpha model-scoped failure", SourceKind: "auto_harness_edit",
			PolicyModel: "gemini-4-neon-xhigh", Files: []string{"skills/alpha/SKILL.md"},
			What: "failed under gemini-4-neon-xhigh", EvalVerdict: "not_kept", FieldStatus: "n/a",
			DiffSig: priorSig, Provenance: "derived", Now: runAt.Add(-time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		evalCalls := 0
		manifest := `{"kind":"sim_manifest","problem_id":"` + prior.ProblemID + `","rationale":"re-try on cold metrics"}`
		var out bytes.Buffer
		o := gateOpts(home, realHome, root, &out)
		o.Work = makeManifestBranchWork(t, root, alphaV2Dup, manifest)
		o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
			evalCalls++
			return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs}, nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if evalCalls == 0 {
			t.Errorf("empty policyModel on cold metrics.db wrongly short-circuited prior non-empty PolicyModel attempt")
		}
	})

	t.Run("novel-diff-below-0.85-runs-eval-and-bounded-sessions", func(t *testing.T) {
		home, realHome := t.TempDir(), t.TempDir()
		root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
		seedDominantModelMetrics(t, home, root, "gemini-4-neon-xhigh", runAt)
		parentSHA := git(t, root, "rev-parse", "HEAD")
		candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", alphaV2, "prior")
		rawDiff, _ := applyGitBytes(root, nil, "diff", "--unified=0", "--no-color", "--end-of-options", parentSHA, candSHA, "--", "skills/")
		priorSig := sim.NormalizeDiffSignature(string(rawDiff))
		prior, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "novel test problem", SourceKind: "auto_harness_edit",
			PolicyModel: "gemini-4-neon-xhigh", Files: []string{"skills/alpha/SKILL.md"},
			What: "prior attempt", EvalVerdict: "not_kept", FieldStatus: "n/a",
			DiffSig: priorSig, Provenance: "derived", Now: runAt.Add(-time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		novelAlpha := "---\nname: alpha\ndescription: alpha\n---\n# alpha completely different\n- rule A\n- rule B\n- rule C\n"
		evalCalls := 0
		manifest := `{"kind":"sim_manifest","problem_id":"` + prior.ProblemID + `","rationale":"novel rewrite","cue":"novel cue"}`
		var out bytes.Buffer
		o := gateOpts(home, realHome, root, &out)
		o.Work = makeManifestBranchWork(t, root, novelAlpha, manifest)
		o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
			evalCalls++
			p := 3
			if req.Row == "alpha" && req.Commit == parentSHA {
				p = 2
			}
			return EvalOutcome{Row: req.Row, Passed: p, Graded: req.Runs, PolicyModel: "gemini-4-neon-xhigh"}, nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if evalCalls == 0 {
			t.Fatalf("novel diff (< 0.85 Jaccard) was wrongly short-circuited")
		}
		det, err := brain.GetSIMProblem(home, prior.ProblemID)
		if err != nil || len(det.Attempts) != 2 {
			t.Fatalf("GetSIMProblem = %+v (err=%v)", det, err)
		}
		newest := det.Attempts[0]
		if newest.EvalVerdict != "kept" || newest.Attribution != sim.AttributionIsolated || newest.Cue != "novel cue" || newest.DiffSig == "" {
			t.Errorf("novel kept attempt = %+v", newest)
		}

		// Verify eval_sessions_saved bound for > 4 rows: min(6*2*3, 24) == 24.
		if got := boundedEvalSessionsSaved(6); got != maxEvalGateSessions {
			t.Errorf("boundedEvalSessionsSaved(6) = %d, want %d", got, maxEvalGateSessions)
		}
		if got := boundedEvalSessionsSaved(3); got != 18 {
			t.Errorf("boundedEvalSessionsSaved(3) = %d, want 18", got)
		}
		// Check policy_model mismatch does NOT match.
		if _, matched := matchDuplicateSIMDiff(priorSig, "different-model", nil, []string{"alpha"}, false, time.Time{}, []brain.SIMAttempt{{
			EvalVerdict: "not_kept", PolicyModel: "gemini-4-neon-xhigh", DiffSig: priorSig,
		}}); matched {
			t.Errorf("mismatched policy_model unexpectedly matched duplicate diff")
		}
	})
}

func BenchmarkPreEvalDupGate(b *testing.B) {
	var diffLines []string
	diffLines = append(diffLines, "diff --git a/skills/alpha/SKILL.md b/skills/alpha/SKILL.md", "--- a/skills/alpha/SKILL.md", "+++ b/skills/alpha/SKILL.md", "@@ -1,3 +1,12 @@")
	var sigLines []string
	for i := 0; i < 20; i++ {
		ln := fmt.Sprintf("guidance line %02d for benchmark", i)
		diffLines = append(diffLines, "+"+ln)
		sigLines = append(sigLines, "+"+ln)
	}
	slices.Sort(sigLines)
	candDiff := strings.Join(diffLines, "\n") + "\n"
	priorSig := strings.Join(sigLines, "\n")
	attempts := make([]brain.SIMAttempt, 25)
	for i := range attempts {
		attempts[i] = brain.SIMAttempt{
			ID: int64(i + 1), EvalVerdict: "not_kept", PolicyModel: "gemini-4-neon-xhigh",
			Files: []string{"skills/alpha/SKILL.md"}, DiffSig: "+unrelated line\n",
		}
	}
	attempts[24].DiffSig = priorSig

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		candSig := sim.NormalizeDiffSignature(candDiff)
		if _, ok := matchDuplicateSIMDiff(candSig, "gemini-4-neon-xhigh", nil, []string{"alpha"}, true, time.Time{}, attempts); !ok {
			b.Fatal("expected duplicate diff match")
		}
	}
}

func TestSIMGateRecencyAndMixedPathDiff(t *testing.T) {
	t.Parallel()

	alphaV2 := "---\nname: alpha\ndescription: alpha\n---\n# alpha v2\n- step 1\n- step 2\n- step 3\n- step 4\n- step 5\n"

	t.Run("expired-30d-attempt-ignored-with-clock-hook", func(t *testing.T) {
		home, realHome := t.TempDir(), t.TempDir()
		root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
		seedDominantModelMetrics(t, home, root, "gemini-4-neon-xhigh", runAt)
		parentSHA := git(t, root, "rev-parse", "HEAD")
		candSHA := commitPlumbing(t, root, parentSHA, "100644", "skills/alpha/SKILL.md", alphaV2, "prior")
		rawDiff, err := applyGitBytes(root, nil, "diff", "--unified=0", "--no-color", "--end-of-options", parentSHA, candSHA, "--", "skills/")
		if err != nil {
			t.Fatal(err)
		}
		priorSig := sim.NormalizeDiffSignature(string(rawDiff))
		staleAt := runAt.Add(-(30*24*time.Hour + time.Minute))
		prior, err := brain.RecordSIMAttempt(home, brain.SIMRecordInput{
			RootCause: "stale alpha root cause", SourceKind: "auto_harness_edit",
			PolicyModel: "gemini-4-neon-xhigh", Files: []string{"skills/alpha/SKILL.md"},
			What: "stale failed attempt", EvalVerdict: "not_kept", FieldStatus: "n/a",
			DiffSig: priorSig, Provenance: "derived", Now: staleAt,
		})
		if err != nil {
			t.Fatal(err)
		}
		cutoff := runAt.Add(-dupDiffRecencyWindow)
		if got := loadDupDiffCandidates(home, "", cutoff); len(got) != 0 {
			t.Fatalf("loadDupDiffCandidates(empty problemID, cutoff) = %+v, want 0 expired attempts", got)
		}
		if got := loadDupDiffCandidates(home, "", staleAt); len(got) != 1 {
			t.Fatalf("loadDupDiffCandidates(empty problemID, staleAt) = %+v, want 1 attempt", got)
		}
		evalCalls := 0
		manifest := `{"kind":"sim_manifest","problem_id":"` + prior.ProblemID + `","rationale":"retry after 30d"}`
		var out bytes.Buffer
		o := gateOpts(home, realHome, root, &out)
		o.Now = func() time.Time { return runAt }
		o.Work = makeManifestBranchWork(t, root, alphaV2, manifest)
		o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
			evalCalls++
			return EvalOutcome{Row: req.Row, Passed: 3, Graded: req.Runs, PolicyModel: "gemini-4-neon-xhigh"}, nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if evalCalls == 0 {
			t.Errorf("evalCalls = 0, want > 0 when matching SIM attempt is older than 30d")
		}
		// Fallback without problem_id must also ignore >30d attempt even if UpdatedAt is recent.
		if _, matched := matchDuplicateSIMDiff(priorSig, "gemini-4-neon-xhigh", []string{"skills/alpha/SKILL.md"}, []string{"alpha"}, true, cutoff, []brain.SIMAttempt{{
			EvalVerdict: "not_kept", PolicyModel: "gemini-4-neon-xhigh", Files: []string{"skills/alpha/SKILL.md"},
			DiffSig: priorSig, CreatedAt: staleAt.UTC().Format(time.RFC3339), UpdatedAt: runAt.Add(-time.Hour).UTC().Format(time.RFC3339),
		}}); matched {
			t.Errorf("matchDuplicateSIMDiff matched >30d CreatedAt despite cutoff")
		}
		// Boundary: exactly 30d old attempt is still eligible.
		if _, matched := matchDuplicateSIMDiff(priorSig, "gemini-4-neon-xhigh", []string{"skills/alpha/SKILL.md"}, []string{"alpha"}, true, cutoff, []brain.SIMAttempt{{
			EvalVerdict: "not_kept", PolicyModel: "gemini-4-neon-xhigh", Files: []string{"skills/alpha/SKILL.md"},
			DiffSig: priorSig, CreatedAt: cutoff.UTC().Format(time.RFC3339),
		}}); !matched {
			t.Errorf("matchDuplicateSIMDiff missed attempt created at exact 30d cutoff")
		}
	})

	t.Run("changed-harness-files-and-mixed-diff-scope", func(t *testing.T) {
		root := idleProject(t)
		writeTree(t, root, "skills/alpha/SKILL.md", "# alpha v1\n- s1\n- s2\n- s3\n")
		writeTree(t, root, "rules/check.md", "# rule v1\n")
		writeTree(t, root, ".agents/trail.jsonl", "{}\n")
		git(t, root, "add", ".")
		git(t, root, "commit", "-q", "-m", "base")
		baseSHA := git(t, root, "rev-parse", "HEAD")

		writeTree(t, root, "skills/alpha/SKILL.md", "# alpha v2\n- s4\n- s5\n- s6\n")
		git(t, root, "add", "skills/alpha/SKILL.md")
		git(t, root, "commit", "-q", "-m", "skill only")
		skillOnlySHA := git(t, root, "rev-parse", "HEAD")
		skillOnlySig := candidateHarnessDiffSig(root, baseSHA, skillOnlySHA, []string{"skills/alpha/SKILL.md"})

		writeTree(t, root, "rules/check.md", "# rule v2\n- r1\n- r2\n- r3\n- r4\n- r5\n")
		writeTree(t, root, "agents/reviewer/agent.md", "# reviewer v2\n- a1\n- a2\n")
		writeTree(t, root, ".agents/trail.jsonl", "{\"id\":1}\n")
		git(t, root, "add", ".")
		git(t, root, "commit", "-q", "-m", "mixed")
		mixedSHA := git(t, root, "rev-parse", "HEAD")

		files := changedHarnessFiles(root, baseSHA, mixedSHA, []string{"alpha"})
		wantFiles := []string{"agents/reviewer/agent.md", "rules/check.md", "skills/alpha/SKILL.md"}
		if !slices.Equal(files, wantFiles) {
			t.Fatalf("changedHarnessFiles = %v, want %v", files, wantFiles)
		}
		if slugs := changedSkillMDSlugs(files); !slices.Equal(slugs, []string{"alpha"}) {
			t.Fatalf("changedSkillMDSlugs = %v, want [alpha]", slugs)
		}
		mixedSig := candidateHarnessDiffSig(root, baseSHA, mixedSHA, files)
		if !strings.Contains(mixedSig, "+# rule v2") || strings.Contains(mixedSig, `"id":1`) {
			t.Fatalf("candidateHarnessDiffSig = %q, want rule v2 and no trail.jsonl", mixedSig)
		}
		if fallbackSig := candidateHarnessDiffSig(root, baseSHA, mixedSHA, nil); fallbackSig != mixedSig {
			t.Fatalf("candidateHarnessDiffSig(nil files) = %q, want %q", fallbackSig, mixedSig)
		}
		// Mixed candidate diff must NOT falsely short-circuit against skills-only rejected attempt.
		if _, matched := matchDuplicateSIMDiff(mixedSig, "", files, []string{"alpha"}, true, time.Time{}, []brain.SIMAttempt{{
			EvalVerdict: "not_kept", Files: []string{"skills/alpha/SKILL.md"}, DiffSig: skillOnlySig,
		}}); matched {
			t.Errorf("mixed candidate diff falsely matched skills-only prior diff (jaccard=%v)", sim.DiffJaccard(mixedSig, skillOnlySig))
		}
		// Exact non-skill path matching and skill prefix matching.
		if !simFilesMatchSkillPrefix([]string{"./rules/check.md"}, []string{"rules/check.md"}, nil) {
			t.Errorf("expected exact non-skill path match")
		}
		if !simFilesMatchSkillPrefix([]string{"skills/alpha/notes.md"}, []string{"skills/alpha/SKILL.md"}, []string{"alpha"}) {
			t.Errorf("expected skills/<slug>/ prefix match")
		}
		if simFilesMatchSkillPrefix([]string{"rules/other.md"}, []string{"rules/check.md"}, nil) {
			t.Errorf("unrelated non-skill path unexpectedly matched")
		}
		if simFilesMatchSkillPrefix([]string{"skills/beta/SKILL.md"}, []string{"skills/alpha/SKILL.md"}, []string{"alpha"}) {
			t.Errorf("unrelated skill prefix unexpectedly matched")
		}
	})
}
