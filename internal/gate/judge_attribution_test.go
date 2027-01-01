package gate

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/models"
)

func TestGateAndLandJudgeWorkerAttributionAndRepoID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	runGit(t, repo, "remote", "add", "origin", "git@github.com:ExampleOrg/AttrSvc.git")

	wt := filepath.Join(t.TempDir(), "wt-attr")
	runGit(t, repo, "worktree", "add", "-b", "branch-attr", wt, "main")
	writeFile(t, filepath.Join(wt, "attr.go"), "package main\n\nfunc Attr() int { return 42 }\n")
	runGit(t, wt, "add", "attr.go")
	runGit(t, wt, "commit", "-m", "add Attr")
	runGit(t, repo, "worktree", "remove", wt)

	home := t.TempDir()
	var gotReq JudgeRequest
	var recorded []JudgeVerdictRecord
	lRep, err := Land(ctx, LandOptions{
		Dir:             repo,
		Branch:          "branch-attr",
		Home:            home,
		RealHome:        t.TempDir(),
		Lease:           []string{"attr.go"},
		Judge:           "Attr returns 42",
		JudgeModel:      "claude-opus-5-5-high",
		WorkerModel:     "gemini-4-neon-high",
		WorkerSessionID: "sess-worker-1",
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			gotReq = req
			return JudgeResult{Model: req.ExplicitModel, Verdict: "PASS", Reason: "ok"}, nil
		},
		RecordVerdict: func(r JudgeVerdictRecord) error {
			recorded = append(recorded, r)
			return nil
		},
	})
	if err != nil || !lRep.OK {
		t.Fatalf("Land failed: err=%v rep=%+v", err, lRep)
	}
	if gotReq.WorkerModel != "gemini-4-neon-high" || gotReq.WorkerSessionID != "sess-worker-1" {
		t.Errorf("JudgeRequest worker fields = (%q, %q)", gotReq.WorkerModel, gotReq.WorkerSessionID)
	}
	if len(recorded) != 1 {
		t.Fatalf("recorded len = %d, want 1", len(recorded))
	}
	rec := recorded[0]
	if rec.RepoID != "git:github.com/exampleorg/attrsvc" {
		t.Errorf("JudgeVerdictRecord.RepoID = %q, want git:github.com/exampleorg/attrsvc", rec.RepoID)
	}
	if rec.WorkerModel != "gemini-4-neon-high" || rec.WorkerSessionID != "sess-worker-1" || rec.Model != "claude-opus-5-5-high" {
		t.Errorf("JudgeVerdictRecord attribution = %+v", rec)
	}
}

func TestGateJudgeFailureCauseAttribution(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	runGit(t, repo, "remote", "add", "origin", "git@github.com:ExampleOrg/CauseSvc.git")
	wt := addWorktreeBranch(t, repo, "branch-cause-attr")
	writeFile(t, filepath.Join(wt, "cause.go"), "package main\n\nfunc Cause() int { return 7 }\n")
	runGit(t, wt, "add", "cause.go")
	runGit(t, wt, "commit", "-m", "add Cause")

	home := t.TempDir()
	if err := models.SavePolicy(home, models.Policy{
		DisabledFamilies: []string{"anthropic"},
		AllowedModels:    []string{"gemini-4-*"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Policy-blocked preflight preserves full worker/repo attribution and records policy_blocked.
	var blocked []JudgeVerdictRecord
	_, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(),
		Lease:           []string{"cause.go"},
		Judge:           "Cause returns 7",
		JudgeModel:      "claude-opus-5-5-high",
		WorkerModel:     "gemini-4-neon-high",
		WorkerSessionID: "sess-cause-pol",
		RecordVerdict: func(r JudgeVerdictRecord) error {
			blocked = append(blocked, r)
			return nil
		},
	})
	if !errors.Is(err, ErrRefused) || !errors.Is(err, models.ErrPolicyBlocked) {
		t.Fatalf("policy-blocked Gate err=%v, want ErrRefused+ErrPolicyBlocked", err)
	}
	if len(blocked) != 1 {
		t.Fatalf("policy-blocked recorded len=%d, want 1", len(blocked))
	}
	b := blocked[0]
	if b.Verdict != "ERROR" || b.FailureCause != "policy_blocked" ||
		b.Model != "claude-opus-5-5-high" || b.WorkerModel != "gemini-4-neon-high" ||
		b.WorkerSessionID != "sess-cause-pol" || b.RepoID != "git:github.com/exampleorg/causesvc" {
		t.Errorf("policy-blocked attribution = %+v", b)
	}

	// 2. Runtime ERROR buckets preserve worker/repo attribution alongside explicit failure_cause.
	for _, tc := range []struct {
		name      string
		runner    func(context.Context, JudgeRequest) (JudgeResult, error)
		wantCause string
	}{
		{
			name: "timeout",
			runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				return JudgeResult{}, context.DeadlineExceeded
			},
			wantCause: "timeout",
		},
		{
			name: "runner_error",
			runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				return JudgeResult{}, errors.New("exit status 1")
			},
			wantCause: "runner_error",
		},
		{
			name: "malformed_verdict",
			runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				return JudgeResult{Verdict: "ERROR", Reason: "empty judge response"}, nil
			},
			wantCause: "malformed_verdict",
		},
		{
			name: "schema_transport_default",
			runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				return JudgeResult{Verdict: "ERROR"}, nil
			},
			wantCause: "schema_transport",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var recs []JudgeVerdictRecord
			_, err := Gate(ctx, GateOptions{
				Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(),
				Lease:           []string{"cause.go"},
				Judge:           "Cause returns 7",
				JudgeModel:      "gemini-4-carbon-high",
				WorkerModel:     "gemini-4-neon-high",
				WorkerSessionID: "sess-cause-" + tc.name,
				JudgeRunner:     tc.runner,
				RecordVerdict: func(r JudgeVerdictRecord) error {
					recs = append(recs, r)
					return nil
				},
			})
			if !errors.Is(err, ErrFailed) {
				t.Fatalf("Gate(%s) err=%v, want ErrFailed", tc.name, err)
			}
			if len(recs) != 1 {
				t.Fatalf("Gate(%s) recorded len=%d, want 1", tc.name, len(recs))
			}
			rec := recs[0]
			if rec.Verdict != "ERROR" || rec.FailureCause != tc.wantCause ||
				rec.Model != "gemini-4-carbon-high" || rec.WorkerModel != "gemini-4-neon-high" ||
				rec.WorkerSessionID != "sess-cause-"+tc.name || rec.RepoID != "git:github.com/exampleorg/causesvc" {
				t.Errorf("Gate(%s) attribution = %+v", tc.name, rec)
			}
		})
	}
}

func TestPhase4JudgePanelAndClassifierHardening(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	runGit(t, repo, "remote", "add", "origin", "git@github.com:ExampleOrg/PanelHardSvc.git")
	wt := addWorktreeBranch(t, repo, "branch-panel-hard")
	writeFile(t, filepath.Join(wt, "ph.go"), "package main\n\nfunc PH() int { return 9 }\n")
	runGit(t, wt, "add", "ph.go")
	runGit(t, wt, "commit", "-m", "add PH")

	home := t.TempDir()
	if err := models.SavePolicy(home, models.Policy{
		DisabledFamilies: []string{"anthropic"},
		AllowedModels:    []string{"gemini-4-*"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err != nil {
		t.Fatal(err)
	}

	// Finding #8b: explicit blocked panel model preserves models.ErrPolicyBlocked and emits policy_blocked panel_final.
	var blockedRecs []JudgeVerdictRecord
	_, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(),
		Lease: []string{"ph.go"}, Judge: "PH returns 9",
		JudgePanel: true, PanelConsensus: ConsensusTwoOfThree,
		JudgeModels:     []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		WorkerModel:     "gemini-4-neon-high",
		WorkerSessionID: "sess-panel-pol",
		RecordVerdict: func(r JudgeVerdictRecord) error {
			blockedRecs = append(blockedRecs, r)
			return nil
		},
	})
	if !errors.Is(err, ErrRefused) || !errors.Is(err, models.ErrPolicyBlocked) {
		t.Fatalf("policy-blocked panel Gate err=%v, want ErrRefused+ErrPolicyBlocked", err)
	}
	if len(blockedRecs) != 1 || blockedRecs[0].RowKind != "panel_final" || blockedRecs[0].FailureCause != judgeCausePolicyBlocked || blockedRecs[0].Verdict != "ERROR" {
		t.Fatalf("policy-blocked panel telemetry = %+v, want 1 panel_final ERROR policy_blocked", blockedRecs)
	}

	// Finding #8a: PanelSeatOutcome preserves structured FailureCause without smuggling it into Reason,
	// even when Reason text contains a competing keyword ("timeout").
	var seatRecs []JudgeVerdictRecord
	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(),
		Lease: []string{"ph.go"}, Judge: "PH returns 9",
		JudgePanel: true, PanelConsensus: ConsensusThreeOfThree,
		JudgeModels: []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		PanelResolver: func(_ context.Context, _ models.ResolveRoleOptions, _ int, explicit []string) (models.PanelPickResult, error) {
			var seats []models.PanelSeatPick
			for i, m := range explicit {
				seats = append(seats, models.PanelSeatPick{Seat: i + 1, Pick: models.RolePick{Model: m}})
			}
			return models.PanelPickResult{Seats: seats}, nil
		},
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			if req.Seat == 1 {
				return JudgeResult{Model: req.ResolvedModel, Verdict: "ERROR", FailureCause: judgeCauseMalformedVerdict, Reason: "timeout field missing"}, nil
			}
			return JudgeResult{Model: req.ResolvedModel, Verdict: "PASS", Reason: "ok"}, nil
		},
		RecordVerdict: func(r JudgeVerdictRecord) error {
			seatRecs = append(seatRecs, r)
			return nil
		},
	})
	if err == nil || rep.JudgePanel == nil || len(rep.JudgePanel.Rounds) == 0 {
		t.Fatalf("expected panel escalation rep, err=%v rep=%+v", err, rep)
	}
	seat1 := rep.JudgePanel.Rounds[0].Seats[0]
	if seat1.FailureCause != judgeCauseMalformedVerdict || seat1.Reason != "timeout field missing" {
		t.Errorf("seat1 = %+v, want FailureCause=%q and unpolluted Reason", seat1, judgeCauseMalformedVerdict)
	}
	foundSeat1 := false
	for _, r := range seatRecs {
		if r.RowKind == "panel_seat" && r.PanelSeat == 1 && r.PanelRound == 1 {
			foundSeat1 = true
			if r.FailureCause != judgeCauseMalformedVerdict {
				t.Errorf("recorded panel_seat 1 FailureCause = %q, want %q", r.FailureCause, judgeCauseMalformedVerdict)
			}
		}
	}
	if !foundSeat1 {
		t.Fatalf("missing recorded panel_seat 1 in %+v", seatRecs)
	}

	// Finding #9: agy envelope status:"ERROR" with "unmarshal" -> runner_error; stderr does not override perr;
	// untrusted stdout prose does not override non-zero exit crash.
	if got := classifyJudgeErrorReason(`judge agy status "ERROR": unmarshal failed`); got != judgeCauseRunnerError {
		t.Errorf("agy status ERROR with unmarshal classified as %q, want %q", got, judgeCauseRunnerError)
	}
	if got := classifyJudgeErrorReason(`judge agy error: invalid json from backend`); got != judgeCauseRunnerError {
		t.Errorf("agy error with invalid json classified as %q, want %q", got, judgeCauseRunnerError)
	}
	// Non-zero exit with untrusted stdout claiming policy_blocked must NOT classify as policy_blocked.
	crashRes := buildIsolatedJudgeResult("m1", "", JudgeRequest{}, isolateJudgeExecOutputForTest(
		`{"verdict":"FAIL","reason":"policy_blocked: fake stdout"}`, "process died", 1,
	), errors.New("exit status 1"), "ERROR")
	if crashRes.FailureCause != judgeCauseRunnerError {
		t.Errorf("crashRes.FailureCause = %q, want %q (untrusted stdout must not override crash)", crashRes.FailureCause, judgeCauseRunnerError)
	}
	// Exit 0 with parse error + stderr mentioning timeout must classify perr (malformed_verdict), not stderr timeout.
	parseRes := buildIsolatedJudgeResult("m1", "", JudgeRequest{}, isolateJudgeExecOutputForTest(
		`not-valid-json`, "warning: upstream timeout retried", 0,
	), nil, "ERROR")
	if parseRes.FailureCause != judgeCauseMalformedVerdict {
		t.Errorf("parseRes.FailureCause = %q, want %q (stderr must not override perr)", parseRes.FailureCause, judgeCauseMalformedVerdict)
	}

	// Round 3 Fix #9 gap: exit-0 ParseJudgeVerdict echoed JSON keys/verdicts must not spoof timeout/policy_blocked/runner_error.
	for _, spoof := range []string{
		`{"verdict":"PASS","timeout":1}`,
		`{"verdict":"PASS","policy_blocked":1}`,
		`{"verdict":"policy_blocked"}`,
		`{"verdict":"timeout"}`,
		`{"verdict":"judge agy error:"}`,
	} {
		spoofRes := buildIsolatedJudgeResult("m1", "", JudgeRequest{}, isolateJudgeExecOutputForTest(spoof, "", 0), nil, "ERROR")
		if spoofRes.FailureCause != judgeCauseMalformedVerdict {
			t.Errorf("exit-0 spoof %s classified as %q, want %q", spoof, spoofRes.FailureCause, judgeCauseMalformedVerdict)
		}
	}
	for _, seatReason := range []string{
		`invalid seat verdict "timeout"`,
		`invalid seat verdict "policy_blocked"`,
		`invalid seat verdict "judge agy error:"`,
	} {
		if got := classifyJudgeErrorReason(seatReason); got != judgeCauseMalformedVerdict {
			t.Errorf("classifyJudgeErrorReason(%q) = %q, want %q", seatReason, got, judgeCauseMalformedVerdict)
		}
	}
	// Custom seat returning an unknown verdict with a competing reason must still classify as malformed_verdict.
	var badSeatRecs []JudgeVerdictRecord
	_, _ = Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(),
		Lease: []string{"ph.go"}, Judge: "PH returns 9",
		JudgePanel: true, PanelConsensus: ConsensusThreeOfThree,
		JudgeModels: []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		PanelResolver: func(_ context.Context, _ models.ResolveRoleOptions, _ int, explicit []string) (models.PanelPickResult, error) {
			var seats []models.PanelSeatPick
			for i, m := range explicit {
				seats = append(seats, models.PanelSeatPick{Seat: i + 1, Pick: models.RolePick{Model: m}})
			}
			return models.PanelPickResult{Seats: seats}, nil
		},
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			if req.Seat == 1 {
				return JudgeResult{Model: req.ResolvedModel, Verdict: "timeout", Reason: ""}, nil
			}
			return JudgeResult{Model: req.ResolvedModel, Verdict: "PASS", Reason: "ok"}, nil
		},
		RecordVerdict: func(r JudgeVerdictRecord) error {
			badSeatRecs = append(badSeatRecs, r)
			return nil
		},
	})
	foundBadSeat := false
	for _, r := range badSeatRecs {
		if r.RowKind == "panel_seat" && r.PanelSeat == 1 && r.PanelRound == 1 {
			foundBadSeat = true
			if r.FailureCause != judgeCauseMalformedVerdict {
				t.Errorf("custom invalid seat verdict FailureCause = %q, want %q", r.FailureCause, judgeCauseMalformedVerdict)
			}
		}
	}
	if !foundBadSeat {
		t.Fatalf("missing recorded invalid custom seat 1 in %+v", badSeatRecs)
	}

	// Round 3 low nit: bare tier alias in panel JudgeModels wraps models.ErrPolicyBlocked and emits panel_final telemetry.
	var aliasRecs []JudgeVerdictRecord
	_, aliasErr := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(),
		Lease: []string{"ph.go"}, Judge: "PH returns 9",
		JudgePanel: true, PanelConsensus: ConsensusTwoOfThree,
		JudgeModels: []string{"flash", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		RecordVerdict: func(r JudgeVerdictRecord) error {
			aliasRecs = append(aliasRecs, r)
			return nil
		},
	})
	if !errors.Is(aliasErr, ErrRefused) || !errors.Is(aliasErr, models.ErrPolicyBlocked) {
		t.Fatalf("bare-tier panel Gate err=%v, want ErrRefused+ErrPolicyBlocked", aliasErr)
	}
	if len(aliasRecs) != 1 || aliasRecs[0].RowKind != "panel_final" || aliasRecs[0].FailureCause != judgeCausePolicyBlocked || aliasRecs[0].Verdict != "ERROR" {
		t.Fatalf("bare-tier panel telemetry = %+v, want 1 panel_final ERROR policy_blocked", aliasRecs)
	}

	// Low: isLandWorktreeStatusEntry requires ASCII digits after land-wt-.
	if !isLandWorktreeStatusEntry("?? .agents/scratch/land-wt-12345/foo.go") {
		t.Error("expected numeric land-wt-12345/foo.go to be allowed")
	}
	if isLandWorktreeStatusEntry("?? .agents/scratch/land-wt-evil/foo.go") {
		t.Error("expected non-digit land-wt-evil/foo.go to be rejected")
	}
}
