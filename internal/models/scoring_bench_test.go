package models

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScoreCandidateMathAndHeadroomCurve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		role, effort string
		want         float64
	}{
		{"builder", "xhigh", 0.66},
		{"builder", "high", 0.66},
		{"builder", "medium", 0.65},
		{"mechanical", "low", 0.64},
	} {
		if got := RoleBaseline(tc.role, tc.effort); math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("RoleBaseline(%s,%s) = %v, want %v", tc.role, tc.effort, got, tc.want)
		}
	}
	if RoleBaseline("mechanical", "xhigh") >= RoleBaseline("mechanical", "high") {
		t.Errorf("mechanical xhigh baseline must rank below high")
	}
	for _, tc := range []struct {
		pct  int
		want float64
	}{{80, 0}, {50, 0}, {35, 0.09}, {20, 0.36}, {19, 0.3844}, {0, 1.0}, {DisabledWindow, 0}} {
		if got := HeadroomPenaltyForPct(tc.pct); math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("HeadroomPenaltyForPct(%d) = %v, want %v", tc.pct, got, tc.want)
		}
	}
	if pct, ok := PoolHeadroomPct(Pool{Name: "Gemini", Five: DisabledWindow, Week: 35}); !ok || pct != 35 {
		t.Errorf("PoolHeadroomPct(disabled, 35) = (%d, %v), want (35, true)", pct, ok)
	}
	neon := CatalogEntry{ID: "gemini-4-neon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 6.0, DecayedSuccesses: 5.4}}
	sc := ScoreCandidate(neon, "builder", "pro", 10.0, []Pool{{Name: "Gemini Models", Five: 35, Week: 80}})
	wantPost := (5.4 + 4.0*0.66) / 10.0
	wantUCB := min(UCBExploreCap, UCBExploreCoeff*math.Sqrt(math.Log(10.0+math.E)/7.0))
	if math.Abs(sc.PosteriorMean-wantPost) > 1e-3 || math.Abs(sc.ExploreBonus-wantUCB) > 1e-3 || math.Abs(sc.HeadroomPenalty-0.09) > 1e-3 || sc.HeadroomPct != 35 {
		t.Fatalf("ScoreCandidate mismatch: got %+v", sc)
	}
}

func TestPhase1EvidenceMergeAndUnseenModelsCompete(t *testing.T) {
	t.Parallel()
	parsed := ParseModelsOutput("gemini-4-neon-high\tGemini 4 Neon (High)\ngemini-4-neon-medium\tGemini 4 Neon (Medium)\ngemini-5-nova-medium\tGemini 5 Nova (Medium)\nclaude-6-titan-high\tClaude 6 Titan (High)\n")
	ev := map[string]ModelEvidence{
		"gemini-4-neon":        {EvalRuns: 2, EvalPass: 2, TrialRuns: 2, TrialPass: 2, JudgeRuns: 3, JudgePass: 3, RatingRuns: 2, RatingScoreSum: 1.8, DecayedRuns: 5.5, DecayedSuccesses: 5.3},
		"gemini-4-neon-high":   {WorkRuns: 1, WorkPass: 1, WorkMeanSeconds: 32, TrialRuns: 1, TrialPass: 1, EvalRuns: 1, EvalPass: 1, DecayedRuns: 1.0, DecayedSuccesses: 1.0},
		"gemini-5-nova-medium": {TrialRuns: 6, TrialPass: 1, EvalRuns: 6, EvalPass: 1, JudgeRuns: 2, JudgePass: 0, DecayedRuns: 7.8, DecayedSuccesses: 1.0},
	}
	cat := BuildCatalog(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), parsed, nil, ev)
	byID := map[string]CatalogEntry{}
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}
	gotNeon := byID["gemini-4-neon-high"].Evidence
	if gotNeon.TrialRuns != 3 || gotNeon.JudgeRuns != 3 || gotNeon.RatingRuns != 2 || math.Abs(gotNeon.DecayedRuns-6.5) > 1e-6 || math.Abs(gotNeon.DecayedSuccesses-6.3) > 1e-6 {
		t.Fatalf("merged neon-high evidence = %+v", gotNeon)
	}
	if byID["gemini-4-neon-medium"].Evidence != (ModelEvidence{}) {
		t.Errorf("neon-medium received bare-stem evidence: %+v", byID["gemini-4-neon-medium"].Evidence)
	}
	if got := cat.Picks["builder"].Model; !strings.HasPrefix(got, "gemini-4-neon-") {
		t.Errorf("builder picked %q, want neon over failing nova", got)
	}
	if got := cat.Picks["judge"].Model; got != "claude-6-titan-high" {
		t.Errorf("judge = %q, want claude-6-titan-high", got)
	}
	cat.Pools = []Pool{{Name: "Claude", Five: 25, Week: 60}}
	if fb, err := PickFromCatalog(cat, "judge", "pro"); err != nil || !strings.HasPrefix(fb.Model, "gemini-") || !strings.Contains(fb.FallbackReason, "fallback to Gemini") {
		t.Fatalf("PickFromCatalog low Claude 5h pool = %+v (err=%v)", fb, err)
	}
}

func TestVerifyBenchResponseAndRunBench(t *testing.T) {
	t.Parallel()
	if args := benchProbeArgs("gemini-3.8-flash-high", BenchPrompt); slices.Contains(args, "--json-schema") {
		t.Errorf("gemini bench args unexpectedly included --json-schema: %v", args)
	}
	if args := benchProbeArgs("claude-sonnet-5-5-high", BenchPrompt); !slices.Contains(args, "--json-schema") {
		t.Errorf("claude bench args missing --json-schema: %v", args)
	}
	validJSON := `{"sum":44,"go_func":"func ClampScore(v int) int { if v < 0 { return 0 }; if v > 100 { return 100 }; return v }","ok":true}`
	for _, good := range []string{
		validJSON,
		`{"status":"SUCCESS","structuredOutput":` + validJSON + `}`,
		`{"status":"SUCCESS","response":"` + "```json\\n" + strings.ReplaceAll(validJSON, `"`, `\"`) + "\\n```" + `"}`,
	} {
		if why, ok := VerifyBenchResponse(good); !ok || why != "" {
			t.Fatalf("VerifyBenchResponse(%q) = (%q, %v), want ok", good, why, ok)
		}
	}
	for wantWhy, raw := range map[string]string{
		"empty_output": "", "invalid_json": "{bad",
		"wrong_sum":      `{"sum":42,"go_func":"func ClampScore(v int) int { return v }","ok":true}`,
		"not_ok":         `{"sum":44,"go_func":"func ClampScore(v int) int { return v }","ok":false}`,
		"invalid_go_ast": `{"sum":44,"go_func":"func Wrong(v string) int { return 0 }","ok":true}`,
		"tool_attempted": `{"status":"SUCCESS","deniedActions":[{"tool":"run_command"}]}`,
	} {
		if why, ok := VerifyBenchResponse(raw); ok || why != wantWhy {
			t.Errorf("VerifyBenchResponse(%q) = (%q, %v), want %q", raw, why, ok, wantWhy)
		}
	}
	runner := func(ctx context.Context, home, agyPath, modelID, prompt string, timeout time.Duration) (string, error) {
		if timeout != 45*time.Second {
			t.Errorf("timeout = %s, want 45s", timeout)
		}
		if strings.Contains(modelID, "nova") {
			return "", context.DeadlineExceeded
		}
		return validJSON, nil
	}
	cat := Catalog{Entries: []CatalogEntry{
		{ID: "gemini-pro-orchestrator", Family: "gemini", Tier: "pro", Status: "active", InteractiveOnly: true},
		{ID: "gemini-4-tested-high", Family: "gemini", Tier: "pro", Status: "active", Evidence: ModelEvidence{TrialRuns: 1, DecayedRuns: 1.0}},
		{ID: "gemini-4-gone-high", Family: "gemini", Tier: "pro", Status: "gone"},
		{ID: "gemini-4-neon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "new"},
		{ID: "gemini-5-nova-medium", Family: "gemini", Tier: "pro", Effort: "medium", Status: "new"},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
	}}
	targets, err := SelectBenchTargets(cat, "", DefaultBenchMax)
	if err != nil || len(targets) != 3 {
		t.Fatalf("SelectBenchTargets: got %d, err=%v", len(targets), err)
	}
	if _, err := SelectBenchTargets(cat, "gemini-pro-orchestrator", 1); err == nil {
		t.Errorf("expected error on interactive orchestrator")
	}
	rep, err := RunBenchWithOptions(context.Background(), t.TempDir(), "", targets, func(BenchTrialRecord) error { return nil }, BenchOptions{Runner: runner})
	if err != nil || rep.Probed != 3 || rep.Passed != 2 || rep.Failed != 1 {
		t.Fatalf("RunBench = %+v (err=%v)", rep, err)
	}
}

func TestV910ModelScoringFailoverChangelogAndBudgets(t *testing.T) {
	t.Run("TestV910Changelog", func(t *testing.T) {
		if MaxModelsOut != 64<<10 || MaxChangelogOut != 1<<20 || ChangelogTimeout != 5*time.Second {
			t.Fatalf("limits = (%d, %d, %s)", MaxModelsOut, MaxChangelogOut, ChangelogTimeout)
		}
		home := t.TempDir()
		t.Setenv("HOME", home)
		// 90 KiB changelog (> 64 KiB MaxModelsOut, < 1 MiB MaxChangelogOut) must succeed.
		med := filepath.Join(t.TempDir(), "agy-med")
		medBody := "#!/bin/sh\nprintf '1.9.0: Added gemini-4-neon (1M context); retiring gpt-oss-120b on 2026-11-25\\n'\nhead -c 90000 /dev/zero | tr '\\0' 'x'\nprintf '\\n'\n"
		if err := os.WriteFile(med, []byte(medBody), 0o755); err != nil {
			t.Fatal(err)
		}
		got := RunAgyChangelog(context.Background(), med)
		if len(got) < 90000 || !strings.Contains(got, "gemini-4-neon") {
			t.Fatalf("90 KiB changelog truncated or empty: len=%d", len(got))
		}
		// > 1 MiB changelog returns empty cleanly.
		huge := filepath.Join(t.TempDir(), "agy-huge")
		hugeBody := "#!/bin/sh\nhead -c 1100000 /dev/zero | tr '\\0' 'x'\n"
		if err := os.WriteFile(huge, []byte(hugeBody), 0o755); err != nil {
			t.Fatal(err)
		}
		if over := RunAgyChangelog(context.Background(), huge); over != "" {
			t.Fatalf(">1 MiB changelog = %d bytes, want empty", len(over))
		}

		// Per-clause retirement parsing on ';' and '. ' never mis-tags siblings.
		entries := []CatalogEntry{
			{ID: "gemini-4-neon-high", Family: "gemini", Tier: "pro", Status: "active"},
			{ID: "gpt-oss-120b-medium", Family: "other", Tier: "flash", Status: "active"},
			{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Status: "active"},
			{ID: "legacy-alpha-v1", Family: "other", Tier: "pro", Status: "active"},
		}
		for i := range entries {
			ApplyModelProfile(&entries[i])
		}
		applyChangelogText(
			"2026-11-20: Added gemini-4-neon (1M context); retiring gpt-oss-120b on 2026-11-25\n"+
				"2026-11-21: Updated gemini-4-carbon with faster reasoning. Deprecated legacy-alpha-v1 on 2026-12-10.\n",
			entries,
		)
		if entries[0].RetiringOn != "" || entries[0].ContextWindow != 1_000_000 {
			t.Errorf("sibling gemini-4-neon mis-tagged or missing 1M context: %+v", entries[0])
		}
		if entries[1].RetiringOn != "2026-11-25" {
			t.Errorf("gpt-oss RetiringOn = %q, want 2026-11-25", entries[1].RetiringOn)
		}
		if entries[2].RetiringOn != "" {
			t.Errorf("sibling gemini-4-carbon mis-tagged retiring: %+v", entries[2])
		}
		if entries[3].RetiringOn != "2026-12-10" {
			t.Errorf("legacy-alpha-v1 RetiringOn = %q, want 2026-12-10", entries[3].RetiringOn)
		}
	})

	t.Run("TestV910ModelScoringFailover", func(t *testing.T) {
		if UCBExploreCoeff != 0.04 || UCBExploreCap != 0.06 || PriorStrength != 4.0 {
			t.Fatalf("scoring constants = (%v, %v, %v)", UCBExploreCoeff, UCBExploreCap, PriorStrength)
		}
		// 1/1 newcomer must never outrank 94/100 proven peer.
		proven := CatalogEntry{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 100, DecayedSuccesses: 94, BuilderEvidence: RoleEvidence{Runs: 100, Pass: 94, DecayedRuns: 100, DecayedSuccesses: 94}}}
		newcomer := CatalogEntry{ID: "gemini-5-nova-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 1, DecayedSuccesses: 1, BuilderEvidence: RoleEvidence{Runs: 1, Pass: 1, DecayedRuns: 1, DecayedSuccesses: 1}}}
		sp := ScoreCandidate(proven, "builder", "pro", 101, nil)
		sn := ScoreCandidate(newcomer, "builder", "pro", 101, nil)
		if sn.RankScore >= sp.RankScore {
			t.Fatalf("1/1 newcomer (%+v) outranked 94/100 proven peer (%+v)", sn, sp)
		}

		// Role-partitioned shrinkage: builder specialist vs judge specialist.
		buildSpec := CatalogEntry{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{
				DecayedRuns: 20, DecayedSuccesses: 10,
				BuilderEvidence: RoleEvidence{Runs: 10, Pass: 9, DecayedRuns: 10, DecayedSuccesses: 9},
				JudgeEvidence:   RoleEvidence{Runs: 10, Pass: 1, DecayedRuns: 10, DecayedSuccesses: 1},
			}}
		judgeSpec := CatalogEntry{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{
				DecayedRuns: 20, DecayedSuccesses: 10,
				BuilderEvidence: RoleEvidence{Runs: 10, Pass: 1, DecayedRuns: 10, DecayedSuccesses: 1},
				JudgeEvidence:   RoleEvidence{Runs: 10, Pass: 9, DecayedRuns: 10, DecayedSuccesses: 9},
			}}
		if ScoreCandidate(buildSpec, "builder", "pro", 40, nil).RankScore <= ScoreCandidate(judgeSpec, "builder", "pro", 40, nil).RankScore {
			t.Errorf("builder specialist did not outrank judge specialist on builder role")
		}
		if ScoreCandidate(judgeSpec, "judge", "pro", 40, nil).RankScore <= ScoreCandidate(buildSpec, "judge", "pro", 40, nil).RankScore {
			t.Errorf("judge specialist did not outrank builder specialist on judge role")
		}

		// Bounded EfficiencyBonus (<= 0.08).
		fastEff := CatalogEntry{ID: "gemini-4-fast-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 20, DecayedSuccesses: 18, MeanTokenEfficiency: 5.0, WorkMeanSeconds: 15}}
		slowHeavy := CatalogEntry{ID: "gemini-4-slow-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 20, DecayedSuccesses: 18, MeanTokenEfficiency: 1.2, WorkMeanSeconds: 300}}
		sf := ScoreCandidate(fastEff, "builder", "pro", 40, nil)
		ss := ScoreCandidate(slowHeavy, "builder", "pro", 40, nil)
		if sf.EfficiencyBonus <= 0 || sf.EfficiencyBonus > 0.08 || sf.RankScore <= ss.RankScore {
			t.Fatalf("efficiency bonus mismatch: fast=%+v slow=%+v", sf, ss)
		}

		// Smooth convex HeadroomPenaltyForPct: ((50-pct)/50)^2.
		for _, tc := range []struct {
			pct  int
			want float64
		}{{80, 0}, {50, 0}, {35, 0.09}, {25, 0.25}, {20, 0.36}, {5, 0.81}, {0, 1.0}, {DisabledWindow, 0}} {
			if got := HeadroomPenaltyForPct(tc.pct); math.Abs(got-tc.want) > 1e-6 {
				t.Errorf("HeadroomPenaltyForPct(%d) = %v, want %v", tc.pct, got, tc.want)
			}
		}

		// Symmetric failover & ErrAllPoolsExhausted & caller-family & all roles.
		entries := []CatalogEntry{
			{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "claude-sonnet-5-5-high", Family: "anthropic", Tier: "flash", Effort: "high", Status: "active"},
		}
		// 0% Gemini -> builder fails over symmetrically to healthy Claude.
		bFail, err := PickFromEntriesWithPools(entries, nil, []Pool{
			{Name: "Gemini Models", Five: 0, Week: 50},
			{Name: "Claude and GPT models", Five: 80, Week: 75},
		}, "builder", "pro")
		if err != nil || bFail.Model != "claude-opus-5-5-high" || bFail.FallbackReason == "" {
			t.Fatalf("builder 0%% Gemini failover = (%+v, %v), want claude-opus-5-5-high", bFail, err)
		}
		// All pools <= 0% -> explicit ErrAllPoolsExhausted.
		if _, err := PickFromEntriesWithPools(entries, nil, []Pool{
			{Name: "Gemini Models", Five: 0, Week: 0},
			{Name: "Claude and GPT models", Five: 0, Week: 50},
		}, "builder", "pro"); !errors.Is(err, ErrAllPoolsExhausted) {
			t.Fatalf("all pools exhausted err = %v, want ErrAllPoolsExhausted", err)
		}
		// --caller-family anthropic picks Gemini for cross-family roles when healthy.
		healthy := []Pool{{Name: "Gemini Models", Five: 80, Week: 80}, {Name: "Claude and GPT models", Five: 80, Week: 80}}
		secPick, err := PickFromEntriesWithPoolsAndCaller(entries, nil, healthy, "security", "pro", "anthropic")
		if err != nil || secPick.Model != "gemini-4-carbon-high" {
			t.Fatalf("security caller=anthropic = (%+v, %v), want gemini-4-carbon-high", secPick, err)
		}
		// All 7+ agent roles normalized cleanly; unknown role & caller-family rejected.
		for _, role := range []string{"builder", "worker", "planner", "judge", "reviewer", "verifier", "security", "explorer", "documentation", "dreamer", "mechanical"} {
			if _, _, err := NormalizeRoleTier(role, ""); err != nil {
				t.Errorf("NormalizeRoleTier(%q) unexpected error: %v", role, err)
			}
		}
		if _, _, err := NormalizeRoleTier("bogus-role", ""); err == nil {
			t.Errorf("NormalizeRoleTier(bogus-role) succeeded, want error")
		}
		if _, err := NormalizeCallerFamily("bogus-fam"); err == nil {
			t.Errorf("NormalizeCallerFamily(bogus-fam) succeeded, want error")
		}
		// Quota-adaptive TTL: 2m when min pool < 30%, 10m otherwise.
		if got := AdaptivePoolQuotaTTL([]Pool{{Name: "Gemini", Five: 80, Week: 80}, {Name: "Claude", Five: 25, Week: 60}}); got != 2*time.Minute {
			t.Errorf("AdaptivePoolQuotaTTL(25%%) = %s, want 2m", got)
		}
		if got := AdaptivePoolQuotaTTL(healthy); got != 10*time.Minute {
			t.Errorf("AdaptivePoolQuotaTTL(80%%) = %s, want 10m", got)
		}
	})

	t.Run("TestV910ContextBudget", func(t *testing.T) {
		e := CatalogEntry{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"}
		ApplyModelProfile(&e)
		if e.ContextWindow != 512_000 {
			t.Errorf("gemini-4-neon ContextWindow = %d, want 512000", e.ContextWindow)
		}
		carb := CatalogEntry{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)"}
		ApplyModelProfile(&carb)
		if carb.ContextWindow != 1_000_000 {
			t.Errorf("gemini-4-carbon ContextWindow = %d, want 1000000", carb.ContextWindow)
		}
		orch := CatalogEntry{ID: "gemini-pro-orchestrator", DisplayName: "Orchestrator"}
		ApplyModelProfile(&orch)
		if orch.ContextWindow != 1_000_000 {
			t.Errorf("orchestrator ContextWindow = %d, want 1000000", orch.ContextWindow)
		}
		hint := CatalogEntry{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (200K context)"}
		ApplyModelProfile(&hint)
		if hint.ContextWindow != 200_000 {
			t.Errorf("hinted ContextWindow = %d, want 200000", hint.ContextWindow)
		}
		// Parameter size 120B must NOT be misparsed as context window.
		oss := CatalogEntry{ID: "gpt-oss-120b-medium", DisplayName: "GPT-OSS 120B (Medium)"}
		ApplyModelProfile(&oss)
		if oss.ContextWindow != 128_000 {
			t.Errorf("gpt-oss ContextWindow = %d, want 128000", oss.ContextWindow)
		}
		// Calibrated knee capped at empirical degradation onset (180k-300k).
		if k := CalibratedContextKnee(1_000_000); k != 300_000 {
			t.Errorf("CalibratedContextKnee(1M) = %d, want 300000", k)
		}
		if k := CalibratedContextKnee(2_000_000); k != 300_000 {
			t.Errorf("CalibratedContextKnee(2M) = %d, want 300000", k)
		}
		if k := CalibratedContextKnee(300_000); k != 180_000 {
			t.Errorf("CalibratedContextKnee(300k) = %d, want 180000", k)
		}
		if k := CalibratedContextKnee(200_000); k != 120_000 {
			t.Errorf("CalibratedContextKnee(200k) = %d, want 120000", k)
		}
	})
}

func TestModelsPreferNonXHighForVerifierAndMechanical(t *testing.T) {
	t.Parallel()

	// 1. RoleBaseline: verifier and mechanical rank high (+0.02 -> 0.67) > medium (+0.01 -> 0.66) > xhigh/max (-0.04 -> 0.61) regardless of legacy tier.
	for _, tc := range []struct {
		role, effort string
		want         float64
	}{
		{"verifier", "high", 0.67},
		{"verifier", "medium", 0.66},
		{"verifier", "xhigh", 0.61},
		{"verifier", "max", 0.61},
		{"mechanical", "high", 0.67},
		{"mechanical", "medium", 0.66},
		{"mechanical", "xhigh", 0.61},
		{"mechanical", "max", 0.61},
	} {
		if got := RoleBaseline(tc.role, tc.effort); math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("RoleBaseline(%s,%s) = %v, want %v", tc.role, tc.effort, got, tc.want)
		}
	}

	// 2. planner/builder/reviewer/judge/security treat high, xhigh, and max equally (+0.01).
	for _, role := range []string{"planner", "builder", "reviewer", "judge", "security"} {
		highB := RoleBaseline(role, "high")
		xhighB := RoleBaseline(role, "xhigh")
		maxB := RoleBaseline(role, "max")
		if math.Abs(highB-0.66) > 1e-6 || math.Abs(xhighB-0.66) > 1e-6 || math.Abs(maxB-0.66) > 1e-6 {
			t.Errorf("role=%s baselines high=%v xhigh=%v max=%v, want all 0.66", role, highB, xhighB, maxB)
		}
	}

	// 3. Must-fail D5 check: "eval" must NOT be added as a NormalizeRoleTier role.
	if _, _, err := NormalizeRoleTier("eval", ""); err == nil {
		t.Errorf("NormalizeRoleTier(eval) succeeded, want unknown-role error per D5")
	}

	// 4. Live-shaped catalog fixtures with xhigh peers listed ahead of high/medium.
	liveParsed := ParseModelsOutput(strings.Join([]string{
		"claude-opus-5-5-xhigh\tClaude Opus 5.5 (XHigh)",
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)",
		"claude-opus-5-5-medium\tClaude Opus 5.5 (Medium)",
		"claude-sonnet-5-5-xhigh\tClaude Sonnet 5.5 (XHigh)",
		"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)",
		"claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)",
		"gemini-5-nova-xhigh\tGemini 5 Nova (XHigh)",
		"gemini-4-hydrogen-xhigh\tGemini 4 Hydrogen (XHigh)",
		"gemini-4-neon-high\tGemini 4 Neon (High)",
		"gemini-4-neon-medium\tGemini 4 Neon (Medium)",
		"gemini-3.8-flash-xhigh\tGemini 3.8 Flash (XHigh)",
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)",
		"gemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)",
		"gemini-2.5-flash-lite-low\tGemini 2.5 Flash Lite (Low)",
	}, "\n") + "\n")
	for i := range liveParsed {
		ApplyModelProfile(&liveParsed[i])
		liveParsed[i].Status = "active"
	}
	healthyPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 75, Week: 70},
	}
	lowAnthropicPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 17},
	}

	// verifier selects high over xhigh on healthy Anthropic and on low-quota Gemini fallback (ignoring legacy tier).
	if pick, err := PickFromEntriesWithPools(liveParsed, nil, healthyPools, "verifier", "pro"); err != nil || pick.Model != "claude-opus-5-5-high" {
		t.Errorf("verifier healthy = (%+v, %v), want claude-opus-5-5-high", pick, err)
	}
	if pick, err := PickFromEntriesWithPools(liveParsed, nil, healthyPools, "verifier", "flash"); err != nil || pick.Model != "claude-opus-5-5-high" {
		t.Errorf("verifier (legacy flash tier ignored) = (%+v, %v), want claude-opus-5-5-high", pick, err)
	}
	if pick, err := PickFromEntriesWithPools(liveParsed, nil, lowAnthropicPools, "verifier", "pro"); err != nil || pick.Model != "gemini-4-neon-high" {
		t.Errorf("verifier low Anthropic fallback = (%+v, %v), want gemini-4-neon-high", pick, err)
	}
	if pick, err := PickFromEntriesWithPoolsAndCaller(liveParsed, nil, healthyPools, "verifier", "pro", "anthropic"); err != nil || pick.Model != "gemini-4-neon-high" {
		t.Errorf("verifier caller=anthropic = (%+v, %v), want gemini-4-neon-high", pick, err)
	}
	now := time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC)
	catLowAnth := Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Format(time.RFC3339),
		Pools:          lowAnthropicPools,
		Entries:        liveParsed,
	}
	if pick, _, err := PickRoleFromCatalogForHome(context.Background(), catLowAnth, PickRoleOptions{Now: func() time.Time { return now }}, "verifier", "pro"); err != nil || pick.Model != "gemini-4-neon-high" {
		t.Errorf("PickRoleFromCatalogForHome verifier low Anthropic = (%+v, %v), want gemini-4-neon-high", pick, err)
	}

	// mechanical selects non-xhigh Gemini 4 (gemini-4-neon-high) over xhigh (gemini-5-nova-xhigh / gemini-4-hydrogen-xhigh)
	// without forcing a flash tier bucket over higher-scoring Gemini 4 non-xhigh models.
	if pick, err := PickFromEntriesWithPools(liveParsed, nil, healthyPools, "mechanical", "flash"); err != nil || pick.Model != "gemini-4-neon-high" {
		t.Errorf("mechanical = (%+v, %v), want gemini-4-neon-high", pick, err)
	}

	// When only medium and xhigh/max peers exist, verifier and mechanical select medium ahead of xhigh/max.
	medVsXHigh := []CatalogEntry{
		{ID: "claude-opus-5-5-max", Family: "anthropic", Tier: "pro", Effort: "max", Status: "active"},
		{ID: "claude-opus-5-5-xhigh", Family: "anthropic", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "claude-opus-5-5-medium", Family: "anthropic", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-3.8-flash-max", Family: "gemini", Tier: "flash", Effort: "max", Status: "active"},
		{ID: "gemini-3.8-flash-xhigh", Family: "gemini", Tier: "flash", Effort: "xhigh", Status: "active"},
		{ID: "gemini-3.8-flash-medium", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
	}
	if pick, err := PickFromEntriesWithPools(medVsXHigh, nil, healthyPools, "verifier", "pro"); err != nil || pick.Model != "claude-opus-5-5-medium" {
		t.Errorf("verifier:pro medium vs xhigh/max = (%+v, %v), want claude-opus-5-5-medium", pick, err)
	}
	if pick, err := PickFromEntriesWithPools(medVsXHigh, nil, healthyPools, "mechanical", "flash"); err != nil || pick.Model != "gemini-3.8-flash-medium" {
		t.Errorf("mechanical:flash medium vs xhigh/max = (%+v, %v), want gemini-3.8-flash-medium", pick, err)
	}

	// 5. planner/builder/reviewer/judge/security must not bias xhigh over high when peers are otherwise equal.
	highPeerGem := CatalogEntry{ID: "gemini-4-neon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"}
	xhighPeerGem := CatalogEntry{ID: "gemini-4-neon-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"}
	highPeerAnth := CatalogEntry{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"}
	xhighPeerAnth := CatalogEntry{ID: "claude-opus-5-5-xhigh", Family: "anthropic", Tier: "pro", Effort: "xhigh", Status: "active"}
	for _, tc := range []struct {
		role  string
		high  CatalogEntry
		xhigh CatalogEntry
	}{
		{"planner", highPeerGem, xhighPeerGem},
		{"builder", highPeerGem, xhighPeerGem},
		{"reviewer", highPeerAnth, xhighPeerAnth},
		{"judge", highPeerAnth, xhighPeerAnth},
		{"security", highPeerAnth, xhighPeerAnth},
	} {
		sh := ScoreCandidate(tc.high, tc.role, "pro", 0, healthyPools)
		sx := ScoreCandidate(tc.xhigh, tc.role, "pro", 0, healthyPools)
		if math.Abs(sh.RankScore-sx.RankScore) > 1e-6 {
			t.Errorf("role=%s ScoreCandidate high=%v != xhigh=%v", tc.role, sh.RankScore, sx.RankScore)
		}
		// Preserves input order when equal: [high, xhigh] picks high, [xhigh, high] picks xhigh.
		if best, _ := rankCandidates([]CatalogEntry{tc.high, tc.xhigh}, tc.role, "pro", healthyPools); best.ID != tc.high.ID {
			t.Errorf("role=%s [high,xhigh] biased toward %q, want %q", tc.role, best.ID, tc.high.ID)
		}
		if best, _ := rankCandidates([]CatalogEntry{tc.xhigh, tc.high}, tc.role, "pro", healthyPools); best.ID != tc.xhigh.ID {
			t.Errorf("role=%s [xhigh,high] biased toward %q, want %q", tc.role, best.ID, tc.xhigh.ID)
		}
		tie := ScoreBreakdown{RankScore: 0.80}
		if betterScoredCandidate(tc.role, tc.xhigh, tie, tc.high, tie) || betterScoredCandidate(tc.role, tc.high, tie, tc.xhigh, tie) {
			t.Errorf("role=%s betterScoredCandidate biased between high and xhigh on exact score tie", tc.role)
		}
	}

	// 6. Direct betterScoredCandidate exact-tie checks for verifier and mechanical: lower effort wins.
	tie := ScoreBreakdown{RankScore: 0.80}
	medPeer := CatalogEntry{ID: "claude-opus-5-5-medium", Family: "anthropic", Tier: "pro", Effort: "medium", Status: "active"}
	maxPeer := CatalogEntry{ID: "claude-opus-5-5-max", Family: "anthropic", Tier: "pro", Effort: "max", Status: "active"}
	for _, role := range []string{"verifier", "mechanical"} {
		for _, pair := range []struct {
			winner, loser CatalogEntry
		}{
			{medPeer, highPeerAnth},
			{highPeerAnth, xhighPeerAnth},
			{medPeer, xhighPeerAnth},
			{highPeerAnth, maxPeer},
			{medPeer, maxPeer},
		} {
			if !betterScoredCandidate(role, pair.winner, tie, pair.loser, tie) {
				t.Errorf("role=%s exact-tie: %s did not beat %s", role, pair.winner.ID, pair.loser.ID)
			}
			if betterScoredCandidate(role, pair.loser, tie, pair.winner, tie) {
				t.Errorf("role=%s exact-tie: %s unexpectedly beat %s", role, pair.loser.ID, pair.winner.ID)
			}
		}
	}
}

func assertStrictWeakOrder[T any](t *testing.T, label string, items []T, less func(a, b T) bool) {
	t.Helper()
	equiv := func(a, b T) bool { return !less(a, b) && !less(b, a) }
	for i, a := range items {
		if less(a, a) {
			t.Errorf("%s: irreflexivity violated at idx=%d", label, i)
		}
		for j, b := range items {
			if less(a, b) && less(b, a) {
				t.Errorf("%s: asymmetry violated for (%d, %d)", label, i, j)
			}
			for k, c := range items {
				if less(a, b) && less(b, c) && !less(a, c) {
					t.Errorf("%s: transitivity violated for (%d < %d < %d)", label, i, j, k)
				}
				if equiv(a, b) && equiv(b, c) && !equiv(a, c) {
					t.Errorf("%s: equivalence transitivity violated for (%d ~ %d ~ %d)", label, i, j, k)
				}
			}
		}
	}
}

func TestRankingStrictWeakOrderingAndEmptyEffortTieBreak(t *testing.T) {
	t.Parallel()

	// 1. betterBenchTarget: 3-element transitivity counterexample where old ra==rb role flip broke <.
	// Pools give Gemini a 0.01 penalty so all three tie at RankScore=0.56 and version=[4].
	pools := []Pool{{Name: "Gemini Models", Five: 45, Week: 80}}
	benchItems := []CatalogEntry{
		{ID: "other-4-a-medium", Family: "other", Tier: "flash", Effort: "medium", Status: "new"},
		{ID: "gemini-4-b-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "new"},
		{ID: "claude-4-c-high", Family: "anthropic", Tier: "flash", Effort: "high", Status: "new"},
		{ID: "gemini-4-d-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "new"},
		{ID: "claude-4-e-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "other-4-f-bare", Family: "other", Tier: "flash", Effort: "", Status: "active"},
	}
	assertStrictWeakOrder(t, "betterBenchTarget", benchItems, func(a, b CatalogEntry) bool {
		return betterBenchTarget(a, b, pools)
	})
	// Across all 6 permutations of the 3 counterexample entries, the lower-effort entry always ranks last.
	for _, perm := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		cat := Catalog{Pools: pools, Entries: []CatalogEntry{benchItems[perm[0]], benchItems[perm[1]], benchItems[perm[2]]}}
		got, err := SelectBenchTargets(cat, "", 3)
		if err != nil || len(got) != 3 || got[2].ID != "other-4-a-medium" {
			t.Errorf("SelectBenchTargets perm=%v got=%v err=%v, want other-4-a-medium last", perm, got, err)
		}
	}

	// 2. betterScoredCandidate: 3-cycle counterexample with measured vs unmeasured WorkMeanSeconds.
	type candScore struct {
		e CatalogEntry
		s ScoreBreakdown
	}
	tie := ScoreBreakdown{RankScore: 0.80}
	cycleItems := []candScore{
		{CatalogEntry{ID: "gemini-5-slow-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{WorkMeanSeconds: 20}}, tie},
		{CatalogEntry{ID: "gemini-4-fast-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{WorkMeanSeconds: 10}}, tie},
		{CatalogEntry{ID: "gemini-4.5-unmeasured-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{WorkMeanSeconds: 0}}, tie},
		{CatalogEntry{ID: "gemini-4-near-a", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"}, ScoreBreakdown{RankScore: 0.8000000}},
		{CatalogEntry{ID: "gemini-4-near-b", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"}, ScoreBreakdown{RankScore: 0.8000006}},
		{CatalogEntry{ID: "gemini-4-near-c", Family: "gemini", Tier: "pro", Effort: "low", Status: "active"}, ScoreBreakdown{RankScore: 0.8000012}},
	}
	for _, role := range []string{"", "builder", "judge", "verifier", "mechanical"} {
		assertStrictWeakOrder(t, "betterScoredCandidate/"+role, cycleItems, func(a, b candScore) bool {
			return betterScoredCandidate(role, a.e, a.s, b.e, b.s)
		})
	}
	// Measured latency must consistently rank ahead of unmeasured on an exact score tie.
	if !betterScoredCandidate("builder", cycleItems[1].e, tie, cycleItems[0].e, tie) ||
		!betterScoredCandidate("builder", cycleItems[0].e, tie, cycleItems[2].e, tie) ||
		!betterScoredCandidate("builder", cycleItems[1].e, tie, cycleItems[2].e, tie) {
		t.Errorf("expected fast measured (10s) < slow measured (20s) < unmeasured (0s) on exact score tie")
	}

	// 3. betterEffortTieBreak: empty/unknown effort ranks AFTER low/medium/high for verifier/mechanical.
	efforts := []string{"low", "medium", "high", "", "unknown", "xhigh", "max"}
	for _, role := range []string{"verifier", "mechanical", "builder", ""} {
		assertStrictWeakOrder(t, "betterEffortTieBreak/"+role, efforts, func(a, b string) bool {
			return betterEffortTieBreak(role, a, b)
		})
	}
	for _, role := range []string{"verifier", "mechanical"} {
		for _, known := range []string{"low", "medium", "high"} {
			for _, emptyOrUnknown := range []string{"", "unknown"} {
				if !betterEffortTieBreak(role, known, emptyOrUnknown) {
					t.Errorf("role=%s: known non-xhigh effort %q must beat %q", role, known, emptyOrUnknown)
				}
				if betterEffortTieBreak(role, emptyOrUnknown, known) {
					t.Errorf("role=%s: %q unexpectedly beat known non-xhigh effort %q", role, emptyOrUnknown, known)
				}
			}
		}
		for _, heavy := range []string{"xhigh", "max"} {
			if !betterEffortTieBreak(role, "", heavy) || betterEffortTieBreak(role, heavy, "") {
				t.Errorf("role=%s: empty effort must beat heavy effort %q", role, heavy)
			}
		}
	}
}

func TestExternalPriorPrecedenceAndEmpiricalDominance(t *testing.T) {
	t.Parallel()
	// 1. Override ExternalPrior skips applyPeerHyperPrior even with abundant peer evidence (sumN >= PriorStrength).
	ovPrior := 0.88
	ovEntry := CatalogEntry{
		ID: "gemini-helium-medium", Family: "gemini", Subfamily: "helium",
		Class: "fast", Tier: "flash", Effort: "medium", Status: "active",
		ExternalPrior: &ovPrior, ExternalPriorSource: "override", MetadataResolved: true,
	}
	strongPeer := CatalogEntry{
		ID: "gemini-helium-high", Family: "gemini", Subfamily: "helium",
		Class: "fast", Tier: "flash", Effort: "high", Status: "active",
		Evidence: ModelEvidence{DecayedRuns: 20, DecayedSuccesses: 10}, MetadataResolved: true,
	}
	peers := computePeerSubfamilyStats([]CatalogEntry{strongPeer})
	scOv := scoreCandidateWithPeers(ovEntry, "builder", "", 20, nil, peers)
	if math.Abs(scOv.PriorMean-0.88) > 1e-4 {
		t.Errorf("override ExternalPrior was overwritten by peer hyper-prior: got PriorMean=%v, want 0.88", scOv.PriorMean)
	}

	// 2. Rank ExternalPrior keeps its prior when peer sumN < PriorStrength (4.0),
	//    and yields to peer hyper-prior when peer sumN >= PriorStrength.
	rankPrior := 0.80
	rankEntry := CatalogEntry{
		ID: "gemini-helium-high", Family: "gemini", Subfamily: "helium",
		Class: "fast", Tier: "flash", Effort: "high", Status: "active",
		ExternalPrior: &rankPrior, ExternalPriorSource: "rank", MetadataResolved: true,
	}
	weakPeers := computePeerSubfamilyStats([]CatalogEntry{
		{ID: "gemini-helium-low", Family: "gemini", Subfamily: "helium", Effort: "low", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 2.0, DecayedSuccesses: 1.0}},
	})
	scWeak := scoreCandidateWithPeers(rankEntry, "builder", "", 2, nil, weakPeers)
	// builder high effort adj is +0.01 => 0.81
	if math.Abs(scWeak.PriorMean-0.81) > 1e-4 {
		t.Errorf("rank ExternalPrior yielded to weak peer (sumN=2 < 4): got PriorMean=%v, want 0.81", scWeak.PriorMean)
	}
	strongPeers := computePeerSubfamilyStats([]CatalogEntry{
		{ID: "gemini-helium-low", Family: "gemini", Subfamily: "helium", Effort: "low", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 6.0, DecayedSuccesses: 4.5}},
	})
	scStrong := scoreCandidateWithPeers(rankEntry, "builder", "", 6, nil, strongPeers)
	// peerMean = 0.75 => base = 0.70 + 0.01 = 0.71 (replaces 0.81 rank prior).
	if math.Abs(scStrong.PriorMean-0.71) > 1e-4 {
		t.Errorf("rank ExternalPrior did not yield to strong peer (sumN=6 >= 4): got PriorMean=%v, want 0.71", scStrong.PriorMean)
	}

	// 3. Cold-start lift vs empirical dominance (PriorStrength = 4.0).
	coldNeutral := CatalogEntry{
		ID: "gemini-4-argon-high", Family: "gemini", Subfamily: "argon",
		Class: "frontier", Tier: "pro", Effort: "high", Status: "active", MetadataResolved: true,
	}
	if ScoreCandidate(rankEntry, "builder", "", 0, nil).RankScore <= ScoreCandidate(coldNeutral, "builder", "", 0, nil).RankScore {
		t.Errorf("Rank ExternalPrior 0.80 did not lift cold-start model over neutral 0.66 peer")
	}
	// Failing local runs pull high-Rank-prior model below a proven peer.
	failingRanked := rankEntry
	failingRanked.Evidence = ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 2}
	provenNeutral := coldNeutral
	provenNeutral.Evidence = ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 9}
	if ScoreCandidate(failingRanked, "builder", "", 20, nil).RankScore >= ScoreCandidate(provenNeutral, "builder", "", 20, nil).RankScore {
		t.Errorf("empirical evidence did not dominate over Rank cold-start prior")
	}

	// 4. Clamping bounds [0.05, 0.95] with effort adjustment.
	hi := 0.95
	hiEntry := ovEntry
	hiEntry.Effort = "high"
	hiEntry.ExternalPrior = &hi
	if got := ScoreCandidate(hiEntry, "builder", "", 0, nil).PriorMean; math.Abs(got-0.95) > 1e-4 {
		t.Errorf("upper clamp prior = %v, want 0.95", got)
	}
	lo := 0.05
	loEntry := ovEntry
	loEntry.Effort = "xhigh"
	loEntry.ExternalPrior = &lo
	if got := ScoreCandidate(loEntry, "mechanical", "", 0, nil).PriorMean; math.Abs(got-0.05) > 1e-4 {
		t.Errorf("lower clamp prior = %v, want 0.05", got)
	}
}

func TestHeliumVersionParity(t *testing.T) {
	t.Parallel()
	if cmp := compareModelVersions("gemini-helium-high", "gemini-4-neon-high"); cmp != 0 {
		t.Errorf("compareModelVersions(helium, gemini-4-neon) = %d, want 0 (gen-4 parity)", cmp)
	}
	if cmp := compareModelVersions("gemini-helium-high", "gemini-4-hydrogen-high"); cmp != 0 {
		t.Errorf("compareModelVersions(helium, gemini-4-hydrogen) = %d, want 0 (gen-4 parity)", cmp)
	}
	if cmp := compareModelVersions("gemini-helium-high", "gemini-3.8-flash-high"); cmp <= 0 {
		t.Errorf("compareModelVersions(helium, gemini-3.8-flash) = %d, want >0", cmp)
	}
	if cmp := compareModelVersions("gemini-5-nova-high", "gemini-helium-high"); cmp <= 0 {
		t.Errorf("compareModelVersions(gemini-5-nova, helium) = %d, want >0", cmp)
	}
	if cmp := compareModelVersions("gemini-lithium-high", "gemini-4-neon-high"); cmp >= 0 {
		t.Errorf("compareModelVersions(lithium, gemini-4-neon) = %d, want <0", cmp)
	}
	ids := []string{
		"gemini-5-nova-high",
		"gemini-4-neon-high",
		"gemini-helium-high",
		"gemini-3.8-flash-high",
		"gemini-lithium-high",
	}
	assertStrictWeakOrder(t, "compareModelVersions", ids, func(a, b string) bool {
		return compareModelVersions(a, b) > 0
	})
}
