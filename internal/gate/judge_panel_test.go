package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/models"
)

func mockPanelResolver(seats ...models.PanelSeatPick) func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
	if len(seats) == 0 {
		seats = []models.PanelSeatPick{
			{Seat: 1, Pick: models.RolePick{Role: "judge", Tier: "pro", Model: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "claude-opus"}},
			{Seat: 2, Pick: models.RolePick{Role: "judge", Tier: "pro", Model: "gemini-4-carbon-high", Family: "gemini", Subfamily: "gemini-carbon"}},
			{Seat: 3, Pick: models.RolePick{Role: "judge", Tier: "pro", Model: "gemini-4-hydrogen-high", Family: "gemini", Subfamily: "gemini-hydrogen"}},
		}
	}
	return func(_ context.Context, _ models.ResolveRoleOptions, n int, _ []string) (models.PanelPickResult, error) {
		return models.PanelPickResult{Role: "judge", Tier: "pro", Seats: seats[:min(n, len(seats))]}, nil
	}
}

func setupPanelTestRepo(t *testing.T, branch string) (repo, wt, home string) {
	t.Helper()
	repo = initTestGoRepo(t)
	wt = addWorktreeBranch(t, repo, branch)
	writeFile(t, filepath.Join(wt, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
	runGit(t, wt, "add", "pkg/mul.go")
	runGit(t, wt, "commit", "-m", "add Mul")
	return repo, wt, t.TempDir()
}

func TestJudgePanelValidation(t *testing.T) {
	ctx := context.Background()
	repo, wt, home := setupPanelTestRepo(t, "feat-panel-val")

	cases := []struct {
		name string
		opts GateOptions
	}{
		{
			name: "JudgePanel with JudgeModel",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgePanel: true, JudgeModel: "claude-opus-5-5-high"},
		},
		{
			name: "invalid PanelConsensus",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgePanel: true, PanelConsensus: "1/3"},
		},
		{
			name: "PanelConsensus without JudgePanel",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", PanelConsensus: "2/3"},
		},
		{
			name: "JudgeModels without JudgePanel",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgeModels: []string{"a", "b", "c"}},
		},
		{
			name: "JudgePanel without Judge criterion",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, JudgePanel: true},
		},
		{
			name: "JudgeModels count 2",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgePanel: true, JudgeModels: []string{"a", "b"}},
		},
		{
			name: "JudgeModels count 4",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgePanel: true, JudgeModels: []string{"a", "b", "c", "d"}},
		},
		{
			name: "JudgeModels empty entry",
			opts: GateOptions{Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgePanel: true, JudgeModels: []string{"a", "  ", "c"}},
		},
		{
			name: "PanelResolver insufficient models",
			opts: GateOptions{
				Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"}, Judge: "crit", JudgePanel: true,
				PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
					return models.PanelPickResult{}, models.ErrInsufficientPanelModels
				},
				JudgeRunner: func(context.Context, JudgeRequest) (JudgeResult, error) {
					t.Fatal("JudgeRunner must not run when resolver fails")
					return JudgeResult{}, nil
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			tc.opts.RecordVerdict = func(JudgeVerdictRecord) error { called = true; return nil }
			_, err := Gate(ctx, tc.opts)
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("Gate() err = %v, want ErrRefused", err)
			}
			if called {
				t.Errorf("RecordVerdict must not be called on ErrRefused")
			}
		})
	}

	t.Run("Land refuses invalid panel option combos upfront", func(t *testing.T) {
		_, err := Land(ctx, LandOptions{
			Dir: repo, Branch: "feat-panel-val", Home: home,
			Judge: "crit", JudgePanel: true, JudgeModel: "claude-opus-5-5-high",
		})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("Land() err = %v, want ErrRefused", err)
		}
	})
}

func TestJudgePanelParallelExecution(t *testing.T) {
	ctx := context.Background()
	repo, wt, home := setupPanelTestRepo(t, "feat-panel-par")

	var active atomic.Int32
	var maxActive atomic.Int32
	allStarted := make(chan struct{})
	var closeOnce sync.Once

	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
		Judge:         "Mul multiplies a and b",
		JudgePanel:    true,
		PanelResolver: mockPanelResolver(),
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= JudgePanelSize {
				closeOnce.Do(func() { close(allStarted) })
			}
			select {
			case <-allStarted:
			case <-time.After(3 * time.Second):
				return JudgeResult{}, errors.New("timed out waiting for parallel seats")
			}
			active.Add(-1)
			return JudgeResult{Verdict: "PASS", Reason: fmt.Sprintf("seat %d ok", req.Seat)}, nil
		},
	})
	if err != nil || !rep.OK {
		t.Fatalf("parallel panel failed: err=%v rep=%+v", err, rep)
	}
	if maxActive.Load() < JudgePanelSize {
		t.Fatalf("expected %d concurrent seats, maxActive=%d", JudgePanelSize, maxActive.Load())
	}
}

func TestJudgePanelConcurrentIsolatedSandboxes(t *testing.T) {
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	t.Setenv("HOME", realHome)
	ctx := context.Background()
	repo, wt, home := setupPanelTestRepo(t, "feat-panel-iso")

	modelsText := "claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
		"gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\n"
	healthyUsage := "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
		"Claude and GPT models\tWeekly Limit Remaining\t50%\tx\n" +
		"Claude and GPT models\tFive Hour Limit Remaining\t70%\tx\n"
	binDir := filepath.Join(t.TempDir(), "bin")
	writeFakeGateAgy(t, binDir, modelsText, healthyUsage, `{"verdict":"PASS","reason":"sandbox ok"}`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome, Lease: []string{"pkg/**"},
		Judge:      "Mul returns a * b in pkg/mul.go",
		JudgePanel: true,
	})
	if err != nil || !rep.OK {
		t.Fatalf("concurrent isolated panel failed: err=%v rep=%+v", err, rep)
	}
	if rep.JudgePanel == nil || len(rep.JudgePanel.Rounds) != 1 || rep.JudgePanel.Rounds[0].PassCount != JudgePanelSize {
		t.Fatalf("unexpected concurrent panel report: %+v", rep.JudgePanel)
	}
}

func TestJudgePanelExplicitModelsAndDuplicateRefusal(t *testing.T) {
	ctx := context.Background()
	repo, wt, home := setupPanelTestRepo(t, "feat-panel-explicit")

	// Duplicate explicit --judge-models are refused case-insensitively.
	_, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
		Judge:       "Mul ok",
		JudgePanel:  true,
		JudgeModels: []string{"claude-opus-5-5-high", "CLAUDE-OPUS-5-5-HIGH", "gemini-4-carbon-high"},
	})
	if !errors.Is(err, ErrRefused) || !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
		t.Fatalf("expected ErrRefused for duplicate explicit models, got %v", err)
	}

	// Distinct explicit --judge-models pass cleanly.
	var mu sync.Mutex
	seenModels := map[int]string{}
	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
		Judge:       "Mul ok",
		JudgePanel:  true,
		JudgeModels: []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			mu.Lock()
			seenModels[req.Seat] = req.ResolvedModel
			mu.Unlock()
			return JudgeResult{Verdict: "PASS", Reason: "ok"}, nil
		},
	})
	if err != nil || !rep.OK {
		t.Fatalf("explicit distinct models panel failed: err=%v rep=%+v", err, rep)
	}
	if seenModels[1] != "claude-opus-5-5-high" || seenModels[2] != "gemini-4-carbon-high" || seenModels[3] != "gemini-4-hydrogen-high" {
		t.Errorf("unexpected resolved seat models: %v", seenModels)
	}
}

func TestJudgePanelLandIntegration(t *testing.T) {
	ctx := context.Background()
	stubFakeGoTools(t, false)

	t.Run("Land PASS with 2/3 panel lands branch and populates Gate.JudgePanel", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		wt := filepath.Join(t.TempDir(), "wt-land-pass")
		runGit(t, repo, "worktree", "add", "-b", "br-panel-pass", wt, "main")
		writeFile(t, filepath.Join(wt, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b }\n")
		runGit(t, wt, "add", "pkg/add.go")
		runGit(t, wt, "commit", "-m", "add Add")
		runGit(t, repo, "worktree", "remove", wt)

		rep, err := Land(ctx, LandOptions{
			Dir: repo, Branch: "br-panel-pass", Home: home, Lease: []string{"pkg/**"},
			Judge: "Add returns a + b", JudgePanel: true, PanelConsensus: ConsensusTwoOfThree,
			PanelResolver: mockPanelResolver(),
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				if req.Seat == 3 {
					return JudgeResult{Verdict: "FAIL", Reason: "minor"}, nil
				}
				return JudgeResult{Verdict: "PASS", Reason: "good"}, nil
			},
		})
		if err != nil || !rep.OK {
			t.Fatalf("Land PASS failed: err=%v rep=%+v", err, rep)
		}
		if rep.Gate == nil || rep.Gate.JudgePanel == nil || rep.Gate.JudgePanel.Verdict != "PASS" {
			t.Fatalf("expected LandReport.Gate.JudgePanel PASS, got %+v", rep.Gate)
		}
		if rep.Gate.JudgeModel != "panel:2/3" || rep.Gate.JudgeVerdict != "PASS" {
			t.Errorf("unexpected Gate judge fields: %+v", rep.Gate)
		}
	})

	t.Run("Land ESCALATE with 3/3 split preserves branch and writes dissent artifact", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		wt := filepath.Join(t.TempDir(), "wt-land-esc")
		runGit(t, repo, "worktree", "add", "-b", "br-panel-esc", wt, "main")
		writeFile(t, filepath.Join(wt, "pkg", "sub.go"), "package pkg\n\nfunc Sub(a, b int) int { return a - b }\n")
		runGit(t, wt, "add", "pkg/sub.go")
		runGit(t, wt, "commit", "-m", "add Sub")
		runGit(t, repo, "worktree", "remove", wt)

		headBefore := runGit(t, repo, "rev-parse", "HEAD")
		rep, err := Land(ctx, LandOptions{
			Dir: repo, Branch: "br-panel-esc", Home: home, Lease: []string{"pkg/**"},
			Judge: "Sub returns a - b", JudgePanel: true, PanelConsensus: ConsensusThreeOfThree,
			PanelResolver: mockPanelResolver(),
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				if req.Seat == 3 {
					return JudgeResult{Verdict: "FAIL", Reason: "needs edge check"}, nil
				}
				return JudgeResult{Verdict: "PASS", Reason: "good"}, nil
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("Land ESCALATE expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if runGit(t, repo, "rev-parse", "HEAD") != headBefore {
			t.Fatalf("main HEAD moved on escalated land")
		}
		if rep.Gate == nil || rep.Gate.JudgePanel == nil || rep.Gate.JudgePanel.Verdict != "ESCALATE" {
			t.Fatalf("expected LandReport.Gate.JudgePanel ESCALATE, got %+v", rep.Gate)
		}
		if rep.Gate.JudgePanel.ArtifactPath == "" {
			t.Errorf("expected dissent artifact on escalated land")
		}
		if !strings.Contains(rep.Detail, "[judge-panel]") {
			t.Errorf("expected [judge-panel] in LandReport.Detail, got %q", rep.Detail)
		}
	})
}
