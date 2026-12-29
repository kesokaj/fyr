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

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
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
	t.Parallel()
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
			t.Parallel()
			called := false
			opts := tc.opts
			opts.RecordVerdict = func(JudgeVerdictRecord) error { called = true; return nil }
			_, err := Gate(ctx, opts)
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("Gate() err = %v, want ErrRefused", err)
			}
			if called {
				t.Errorf("RecordVerdict must not be called on ErrRefused")
			}
		})
	}

	t.Run("Land refuses invalid panel option combos upfront", func(t *testing.T) {
		t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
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
	agyPath := writeFakeGateAgy(t, binDir, modelsText, healthyUsage, `{"verdict":"PASS","reason":"sandbox ok"}`)

	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome, AgyPath: agyPath, Lease: []string{"pkg/**"},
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
	t.Parallel()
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
	t.Parallel()
	ctx := context.Background()

	t.Run("Land PASS with 2/3 panel lands branch and populates Gate.JudgePanel", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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

func TestJudgePanelDissentArtifactEnsuresAgentsGCMarker(t *testing.T) {
	t.Parallel()
	rep := JudgePanelReport{
		PanelID:   "a1b2c3d4e5f60708",
		Consensus: ConsensusThreeOfThree,
		Verdict:   "ESCALATE",
		Tries:     2,
		MaxTries:  2,
		Rounds: []PanelRoundOutcome{{
			Round: 2,
			Seats: []PanelSeatOutcome{{Seat: 1, Model: "m1", Verdict: "FAIL", Reason: "dissent"}},
		}},
	}

	t.Run("creates 0600 children marker alongside dissent artifact", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		artPath, err := panelWriteDissentArtifact(repo, "pkg/mul.go", "hash123", rep, fixedNow())
		if err != nil {
			t.Fatalf("panelWriteDissentArtifact: %v", err)
		}
		if _, err := os.Lstat(artPath); err != nil {
			t.Fatalf("dissent artifact missing: %v", err)
		}
		agentsDir := filepath.Join(repo, ".agents", "scratch", "agents")
		info, err := os.Lstat(gc.DirMarkerPath(agentsDir))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("marker stat/perm = (%v, %v), want 0600", info, err)
		}
		m, err := gc.ReadDirMarker(agentsDir)
		if err != nil {
			t.Fatalf("ReadDirMarker: %v", err)
		}
		if m.Version != gc.MarkerVersion || m.Mode != gc.ModeChildren || m.Producer != "agents" || m.TTL != gc.TTLDraft {
			t.Fatalf("unexpected agents marker: %+v", m)
		}
	})

	t.Run("preserves existing valid marker idempotently", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		agentsDir := filepath.Join(repo, ".agents", "scratch", "agents")
		if err := os.MkdirAll(agentsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		const past = "2025-01-01T00:00:00Z"
		if err := gc.WriteDirMarker(agentsDir, gc.DirMarker{
			Version: gc.MarkerVersion, Mode: gc.ModeChildren, Producer: "agents", CreatedAt: past, TTL: gc.TTLDraft,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := panelWriteDissentArtifact(repo, "pkg/mul.go", "hash123", rep, fixedNow()); err != nil {
			t.Fatalf("panelWriteDissentArtifact: %v", err)
		}
		m, err := gc.ReadDirMarker(agentsDir)
		if err != nil || m.CreatedAt != past {
			t.Fatalf("existing marker overwritten: got=(%+v, %v) want CreatedAt=%q", m, err, past)
		}
	})

	t.Run("fails open when marker is symlink or invalid", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		agentsDir := filepath.Join(repo, ".agents", "scratch", "agents")
		if err := os.MkdirAll(agentsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.json")
		writeFile(t, outside, "untouched")
		if err := os.Symlink(outside, gc.DirMarkerPath(agentsDir)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		artPath, err := panelWriteDissentArtifact(repo, "pkg/mul.go", "hash123", rep, fixedNow())
		if err != nil {
			t.Fatalf("panelWriteDissentArtifact(symlink marker) failed, want fail-open: %v", err)
		}
		if _, err := os.Lstat(artPath); err != nil {
			t.Fatalf("dissent artifact missing: %v", err)
		}
		if b, _ := os.ReadFile(outside); string(b) != "untouched" {
			t.Fatalf("outside marker target modified via symlink: %q", string(b))
		}

		// Wrong-mode marker must also fail open without aborting dissent write or overwriting wrong marker.
		repoWrong := t.TempDir()
		agentsWrong := filepath.Join(repoWrong, ".agents", "scratch", "agents")
		if err := os.MkdirAll(agentsWrong, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := gc.WriteDirMarker(agentsWrong, gc.DirMarker{
			Version: gc.MarkerVersion, Mode: gc.ModeDir, Producer: "agents", CreatedAt: "2025-01-01T00:00:00Z", TTL: gc.TTLDraft,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := panelWriteDissentArtifact(repoWrong, "pkg/mul.go", "hash123", rep, fixedNow()); err != nil {
			t.Fatalf("panelWriteDissentArtifact(wrong-mode marker) failed, want fail-open: %v", err)
		}
		if m, err := gc.ReadDirMarker(agentsWrong); err != nil || m.Mode != gc.ModeDir {
			t.Fatalf("wrong-mode marker modified: (%+v, %v)", m, err)
		}
	})
}

func TestJudgePanelEnforcesPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, wt, home := setupPanelTestRepo(t, "feat-panel-policy")

	if err := models.SavePolicy(home, models.Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-3*"},
		AllowedModels:    []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		FailoverPolicy:   "warn",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err != nil {
		t.Fatal(err)
	}

	// Must-fail: explicit --judge-models containing tier alias, blocked model, disabled family, or interactive-only ID.
	badSets := [][]string{
		{"pro", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		{"gemini-3.1-pro-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		{"gemini-pro-orchestrator-neon", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
	}
	for _, set := range badSets {
		called := false
		_, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
			Judge: "Mul ok", JudgePanel: true, JudgeModels: set,
			JudgeRunner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				called = true
				return JudgeResult{Verdict: "PASS"}, nil
			},
		})
		if !errors.Is(err, ErrRefused) || called {
			t.Errorf("JudgeModels=%v: err=%v called=%v, want ErrRefused with runner not called", set, err, called)
		}
	}

	// Must-fail: custom PanelResolver returning a blocked seat is also refused by policy check.
	if _, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
		Judge: "Mul ok", JudgePanel: true,
		PanelResolver: mockPanelResolver(), // seat 1 is claude-opus-5-5-high (disabled)
		JudgeRunner: func(context.Context, JudgeRequest) (JudgeResult, error) {
			t.Fatal("JudgeRunner must not run when resolved seat violates policy")
			return JudgeResult{}, nil
		},
	}); !errors.Is(err, ErrRefused) {
		t.Fatalf("custom PanelResolver blocked seat err=%v, want ErrRefused", err)
	}

	// Must-pass: 3 distinct allowed Gemini 4 models pass.
	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
		Judge: "Mul ok", JudgePanel: true,
		JudgeModels: []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			return JudgeResult{Verdict: "PASS", Reason: "ok"}, nil
		},
	})
	if err != nil || !rep.OK {
		t.Fatalf("allowed Gemini 4 panel failed: err=%v rep=%+v", err, rep)
	}
}

func TestJudgePanelRefusesOversizedDiffBeforeModelResolution(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wtOver := addWorktreeBranch(t, repo, "feat-panel-over-96k")
	big := "package pkg\n\nconst PanelHuge = `" + strings.Repeat("p", maxGateJudgeDiffBytes+4096) + "`\n"
	writeFile(t, filepath.Join(wtOver, "pkg", "panel_huge.go"), big)
	runGit(t, wtOver, "add", "pkg/panel_huge.go")
	runGit(t, wtOver, "commit", "-m", "add >96 KiB panel diff")

	tgt, err := resolveGateTarget(ctx, GateOptions{Dir: repo, Target: wtOver})
	if err != nil {
		t.Fatalf("resolveGateTarget: %v", err)
	}

	t.Run("custom resolver and runner are not invoked on >96 KiB diff", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		resolverCalled := false
		runnerCalled := false
		_, _, _, err := EvaluateJudgePanel(ctx, GateOptions{
			Dir: repo, Target: wtOver, Home: home, Judge: "check oversized panel", JudgePanel: true,
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				resolverCalled = true
				return mockPanelResolver()(ctx, models.ResolveRoleOptions{}, JudgePanelSize, nil)
			},
			JudgeRunner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				runnerCalled = true
				return JudgeResult{Verdict: "PASS"}, nil
			},
		}, tgt)
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "96 KiB") {
			t.Fatalf("EvaluateJudgePanel err = %v, want ErrRefused mentioning 96 KiB", err)
		}
		if resolverCalled {
			t.Fatalf("PanelResolver was invoked before >96 KiB diff refusal")
		}
		if runnerCalled {
			t.Fatalf("JudgeRunner was invoked before >96 KiB diff refusal")
		}
	})

	t.Run("default resolver does not invoke agy or write models.json on >96 KiB diff", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		marker := filepath.Join(t.TempDir(), "agy.called")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		agyPath := filepath.Join(binDir, "agy")
		script := "#!/bin/sh\necho called > " + shSingleQuote(marker) + "\nexit 99\n"
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		_, _, _, err := EvaluateJudgePanel(ctx, GateOptions{
			Dir: repo, Target: wtOver, Home: home, RealHome: t.TempDir(), AgyPath: agyPath,
			Judge: "check oversized panel default resolver", JudgePanel: true,
		}, tgt)
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "96 KiB") {
			t.Fatalf("EvaluateJudgePanel err = %v, want ErrRefused mentioning 96 KiB", err)
		}
		if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("agy was invoked before >96 KiB panel diff refusal (stat err=%v)", statErr)
		}
		modelsPath := filepath.Join(home, harness.StateDir, "models.json")
		if _, statErr := os.Stat(modelsPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("models.json was written before >96 KiB panel diff refusal (stat err=%v)", statErr)
		}
	})
}
