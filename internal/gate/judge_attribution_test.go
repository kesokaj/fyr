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
