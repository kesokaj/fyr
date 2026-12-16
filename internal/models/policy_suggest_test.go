package models

import (
	"reflect"
	"strings"
	"testing"
)

func suggestFixtureCatalog() Catalog {
	return Catalog{
		UpdatedAt: "2026-12-05T00:00:00Z",
		Pools: []Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
			{Name: "Claude and GPT models", Five: 80, Week: 80},
		},
		Entries: []CatalogEntry{
			{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active", Evidence: ModelEvidence{DecayedRuns: 12, DecayedSuccesses: 10}},
			{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 8}},
			{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 8}},
			{ID: "gemini-4-beta-medium", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active", Evidence: ModelEvidence{DecayedRuns: 8, DecayedSuccesses: 7}},
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 9}},
		},
	}
}

func TestSuggestPolicyAllFiveActionsAndSampleFloor(t *testing.T) {
	t.Parallel()
	cat := suggestFixtureCatalog()
	pol := DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.DiversityMode = "cross_subfamily"
	pol.RolePreferences = map[string]RolePreference{
		"builder":       {Subfamily: "alpha", Effort: "xhigh"},
		"documentation": {Subfamily: "alpha", Effort: "high"},
	}

	// 1. UPGRADE on Tier 1 matched evals (n >= 5, >= +5 pp).
	ev := PolicyEvidence{
		HasStore: true, Since: "2026-11-01",
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder", Model: "gemini-4-alpha-xhigh", Runs: 8, Pass: 5, PassRate: 0.625, WilsonLow: 0.30, WilsonHigh: 0.86, MedianSeconds: 90},
			{Label: "eval=builder", Model: "gemini-4-beta-high", Runs: 8, Pass: 8, PassRate: 1.0, WilsonLow: 0.67, WilsonHigh: 1.0, MedianSeconds: 50},
		},
	}
	rep, err := SuggestPolicy(cat, pol, ev, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("UPGRADE: %v", err)
	}
	if !rep.ReadOnly || rep.ActionableCount != 1 || len(rep.Suggestions) != 1 {
		t.Fatalf("UPGRADE report header mismatch: %+v", rep)
	}
	sg := rep.Suggestions[0]
	if sg.Action != SuggestActionUpgrade || sg.RecommendedModel != "gemini-4-beta-high" ||
		sg.PassDeltaPP < 30 || sg.Command != "fyr models policy set --role builder --subfamily beta --effort high" {
		t.Fatalf("UPGRADE suggestion = %+v", sg)
	}

	// 2. Sample floor n < 5 -> KEEP even if 4/4 vs 0/4.
	evSmall := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder", Model: "gemini-4-alpha-xhigh", Runs: 4, Pass: 0, PassRate: 0.0},
			{Label: "eval=builder", Model: "gemini-4-beta-high", Runs: 4, Pass: 4, PassRate: 1.0},
		},
	}
	repSmall, err := SuggestPolicy(cat, pol, evSmall, SuggestOptions{Role: "builder"})
	if err != nil || repSmall.Suggestions[0].Action != SuggestActionKeep || repSmall.ActionableCount != 0 {
		t.Fatalf("n<5 floor: err=%v rep=%+v", err, repSmall)
	}

	// 3. DOWNSHIFT on Tier 2 telemetry (within <= 2 pp pass rate, >= 20% faster).
	evDown := PolicyEvidence{
		HasStore: true,
		RoleRows: []RoleTelemetryRow{
			{Role: "documentation", Model: "gemini-4-alpha-high", OutcomeRuns: 10, OutcomePass: 9, PassRate: 0.90, MedianSeconds: 100, MedianTokens: 20000},
			{Role: "documentation", Model: "gemini-4-beta-medium", OutcomeRuns: 10, OutcomePass: 9, PassRate: 0.90, MedianSeconds: 50, MedianTokens: 12000},
		},
	}
	repDown, err := SuggestPolicy(cat, pol, evDown, SuggestOptions{Role: "documentation"})
	if err != nil {
		t.Fatalf("DOWNSHIFT: %v", err)
	}
	if ds := repDown.Suggestions[0]; ds.Action != SuggestActionDownshift || ds.RecommendedModel != "gemini-4-beta-medium" ||
		ds.LatencyReductionPct != 50 || ds.TokenReductionPct != 40 ||
		ds.Command != "fyr models policy set --role documentation --subfamily beta --effort medium" {
		t.Fatalf("DOWNSHIFT suggestion = %+v", ds)
	}

	// 4. REPLACE when configured/picked model is retiring_on or gone.
	catRet := suggestFixtureCatalog()
	catRet.Entries[0].RetiringOn = "2026-12-31"
	repRet, err := SuggestPolicy(catRet, pol, PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("REPLACE retiring: %v", err)
	}
	if rs := repRet.Suggestions[0]; rs.Action != SuggestActionReplace || rs.CurrentModel != "gemini-4-alpha-xhigh" ||
		rs.RecommendedModel == "gemini-4-alpha-xhigh" || !strings.HasPrefix(rs.Command, "fyr models policy set --role builder ") {
		t.Fatalf("REPLACE retiring suggestion = %+v", rs)
	}

	catGone := suggestFixtureCatalog()
	catGone.Entries[0].Status = "gone"
	repGone, err := SuggestPolicy(catGone, pol, PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"})
	if err != nil || repGone.Suggestions[0].Action != SuggestActionReplace {
		t.Fatalf("REPLACE gone: err=%v sg=%+v", err, repGone.Suggestions)
	}

	// 5. PROBE_NEW when an active eligible newcomer has DecayedRuns < 1.0.
	catNew := suggestFixtureCatalog()
	catNew.Entries = append(catNew.Entries, CatalogEntry{
		ID: "gemini-4-gamma-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "new",
		Evidence: ModelEvidence{DecayedRuns: 0},
	})
	repNew, err := SuggestPolicy(catNew, pol, PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("PROBE_NEW: %v", err)
	}
	if pn := repNew.Suggestions[0]; pn.Action != SuggestActionProbeNew || pn.RecommendedModel != "gemini-4-gamma-high" ||
		pn.Command != "fyr models --bench --model gemini-4-gamma-high --runs 3" {
		t.Fatalf("PROBE_NEW suggestion = %+v", pn)
	}
}

func TestSuggestPolicySimpsonsParadoxTrapAndDisjointLabels(t *testing.T) {
	t.Parallel()
	cat := suggestFixtureCatalog()
	pol := DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.RolePreferences = map[string]RolePreference{
		"builder": {Subfamily: "beta", Effort: "high"},
	}

	// Naive pooling: alpha = (20 + 1) / 25 = 84%, beta = (2 + 8) / 22 = 45.5%.
	// Stratified matched (w_easy=2, w_hard=5): alpha = (2*1.0 + 5*0.2)/7 = 42.9%, beta = (2*1.0 + 5*0.4)/7 = 57.1%.
	// Suggester must NEVER suggest upgrading from beta to alpha!
	evTrap := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder-easy", Model: "gemini-4-alpha-high", Runs: 20, Pass: 20, PassRate: 1.0},
			{Label: "eval=builder-hard", Model: "gemini-4-alpha-high", Runs: 5, Pass: 1, PassRate: 0.20},
			{Label: "eval=builder-easy", Model: "gemini-4-beta-high", Runs: 2, Pass: 2, PassRate: 1.0},
			{Label: "eval=builder-hard", Model: "gemini-4-beta-high", Runs: 20, Pass: 8, PassRate: 0.40},
		},
	}
	rep, err := SuggestPolicy(cat, pol, evTrap, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("Simpson trap: %v", err)
	}
	if rep.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("Simpson paradox fooled suggester: got %+v, want KEEP", rep.Suggestions[0])
	}

	// Disjoint labels (alpha only on easy, beta only on hard) -> matchedN == 0 -> KEEP.
	evDisjoint := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder-easy", Model: "gemini-4-alpha-high", Runs: 20, Pass: 20, PassRate: 1.0},
			{Label: "eval=builder-hard", Model: "gemini-4-beta-high", Runs: 20, Pass: 4, PassRate: 0.20},
		},
	}
	repDis, err := SuggestPolicy(cat, pol, evDisjoint, SuggestOptions{Role: "builder"})
	if err != nil || repDis.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("disjoint labels: err=%v sg=%+v, want KEEP", err, repDis.Suggestions)
	}
}

func TestSuggestPolicyJudgeAttributionAndPolicyConstraints(t *testing.T) {
	t.Parallel()
	cat := suggestFixtureCatalog()
	pol := DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.DiversityMode = "cross_subfamily"
	pol.RolePreferences = map[string]RolePreference{
		"builder": {Subfamily: "beta", Effort: "high"},
		"judge":   {Subfamily: "alpha", Effort: "xhigh"},
	}

	// 1. Current judge (alpha) caught 10/10 bugs (FailVerdicts=10, Completed=10, ErrorVerdicts=0);
	// challenger (beta) had 2 errors (Completed=8/10). Must KEEP current judge!
	evJudge := PolicyEvidence{
		HasStore: true,
		JudgeRows: []JudgeTelemetryRow{
			{Model: "gemini-4-alpha-xhigh", Runs: 10, Completed: 10, FailVerdicts: 10, ErrorVerdicts: 0},
			{Model: "gemini-4-beta-high", Runs: 10, Completed: 8, PassVerdicts: 8, ErrorVerdicts: 2},
		},
	}
	repJ, err := SuggestPolicy(cat, pol, evJudge, SuggestOptions{Role: "judge"})
	if err != nil || repJ.Suggestions[0].Action != SuggestActionKeep || repJ.Suggestions[0].CurrentModel != "gemini-4-alpha-xhigh" {
		t.Fatalf("judge catch verdicts penalized: err=%v sg=%+v", err, repJ.Suggestions)
	}

	// 2. Disabled family challenger (claude) beats current on matched evals:
	// excluded by default, surfaced with --enable-family when IncludeDisabled=true.
	evDis := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=reviewer", Model: "gemini-4-alpha-xhigh", Runs: 10, Pass: 6, PassRate: 0.60},
			{Label: "eval=reviewer", Model: "claude-opus-5-5-high", Runs: 10, Pass: 10, PassRate: 1.00},
		},
	}
	polRev := policyClone(pol)
	polRev.RolePreferences = map[string]RolePreference{
		"builder":  {Subfamily: "beta", Effort: "high"},
		"reviewer": {Subfamily: "alpha", Effort: "xhigh"},
	}
	polBefore := policyClone(polRev)

	repNoDis, err := SuggestPolicy(cat, polRev, evDis, SuggestOptions{Role: "reviewer"})
	if err != nil || repNoDis.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("disabled family leaked without IncludeDisabled: err=%v sg=%+v", err, repNoDis.Suggestions)
	}
	repWithDis, err := SuggestPolicy(cat, polRev, evDis, SuggestOptions{Role: "reviewer", IncludeDisabled: true})
	if err != nil || repWithDis.Suggestions[0].Action != SuggestActionUpgrade ||
		!strings.Contains(repWithDis.Suggestions[0].Command, "--enable-family anthropic") {
		t.Fatalf("IncludeDisabled failed: err=%v sg=%+v", err, repWithDis.Suggestions)
	}
	// Verify zero mutation of caller's policy struct.
	if !reflect.DeepEqual(polRev, polBefore) {
		t.Fatalf("SuggestPolicy mutated input Policy: got %+v, want %+v", polRev, polBefore)
	}

	// 3. cross_subfamily with CallerModel="gemini-4-beta-high" blocks beta challenger for judge.
	evSub := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=judge", Model: "gemini-4-alpha-xhigh", Runs: 10, Pass: 6, PassRate: 0.60},
			{Label: "eval=judge", Model: "gemini-4-beta-high", Runs: 10, Pass: 10, PassRate: 1.00},
		},
	}
	repSub, err := SuggestPolicy(cat, pol, evSub, SuggestOptions{Role: "judge", CallerModel: "gemini-4-beta-high"})
	if err != nil || repSub.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("cross_subfamily failed to exclude caller subfamily: err=%v sg=%+v", err, repSub.Suggestions)
	}

	// 4. Text formatter and 1-line ReportPointer.
	txt := FormatPolicySuggestText(repWithDis)
	if !strings.Contains(txt, "UPGRADE") || !strings.Contains(txt, "apply: fyr models policy set") {
		t.Errorf("FormatPolicySuggestText unexpected:\n%s", txt)
	}
	if ptr := repWithDis.ReportPointer(); !strings.Contains(ptr, "UPGRADE reviewer") {
		t.Errorf("ReportPointer = %q", ptr)
	}
	if ptr := repNoDis.ReportPointer(); ptr != "" {
		t.Errorf("non-actionable ReportPointer = %q, want empty", ptr)
	}
}

func TestSuggestPolicyReviewerRegressionGuards(t *testing.T) {
	t.Parallel()
	cat := suggestFixtureCatalog()
	pol := DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.RolePreferences = map[string]RolePreference{"builder": {Subfamily: "alpha", Effort: "xhigh"}}

	// 1. Authoritative Tier 1 KEEP must NOT fall through to noisy Tier 2 UPGRADE.
	evNoFallthrough := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder", Model: "gemini-4-alpha-xhigh", Runs: 8, Pass: 8, PassRate: 1.0, MedianSeconds: 60},
			{Label: "eval=builder", Model: "gemini-4-beta-high", Runs: 8, Pass: 6, PassRate: 0.75, MedianSeconds: 55},
		},
		RoleRows: []RoleTelemetryRow{
			{Role: "builder", Model: "gemini-4-alpha-xhigh", OutcomeRuns: 10, OutcomePass: 5, PassRate: 0.50},
			{Role: "builder", Model: "gemini-4-beta-high", OutcomeRuns: 10, OutcomePass: 10, PassRate: 1.00},
		},
	}
	rep, err := SuggestPolicy(cat, pol, evNoFallthrough, SuggestOptions{Role: "builder"})
	if err != nil || rep.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("Tier 1 KEEP fell through to Tier 2: err=%v sg=%+v", err, rep.Suggestions)
	}

	// 2. Active RolePreferences overrides stale retiring cat.Picks (no sticky REPLACE).
	catStale := suggestFixtureCatalog()
	catStale.Entries = append(catStale.Entries, CatalogEntry{
		ID: "gemini-3-old-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "gone",
	})
	catStale.Picks = map[string]RolePick{"builder:pro": {Role: "builder", Tier: "pro", Model: "gemini-3-old-high"}}
	repStale, err := SuggestPolicy(catStale, pol, PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"})
	if err != nil || repStale.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("stale cat.Picks overrode active RolePreferences: err=%v sg=%+v", err, repStale.Suggestions)
	}

	// 3. Dynamic retiring-only pick (absent from both RolePreferences and cat.Picks) emits REPLACE.
	catOnlyRet := Catalog{
		Entries: []CatalogEntry{
			{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", RetiringOn: "2026-12-31"},
		},
	}
	repRet, err := SuggestPolicy(catOnlyRet, DefaultPolicy(), PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"})
	if err != nil || repRet.Suggestions[0].Action != SuggestActionReplace {
		t.Fatalf("dynamic retiring pick missed REPLACE: err=%v sg=%+v", err, repRet.Suggestions)
	}

	// 4. Duplicate non-bench EvalStratifiedRows for same (label, model) merge instead of overwriting.
	evDup := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder", Kind: "", Model: "gemini-4-alpha-xhigh", Runs: 3, Pass: 1, PassRate: 0.3333},
			{Label: "eval=builder", Kind: "capability", Model: "gemini-4-alpha-xhigh", Runs: 3, Pass: 1, PassRate: 0.3333},
			{Label: "eval=builder", Kind: "", Model: "gemini-4-beta-high", Runs: 3, Pass: 3, PassRate: 1.0},
			{Label: "eval=builder", Kind: "capability", Model: "gemini-4-beta-high", Runs: 3, Pass: 3, PassRate: 1.0},
		},
	}
	repDup, err := SuggestPolicy(cat, pol, evDup, SuggestOptions{Role: "builder"})
	if err != nil || repDup.Suggestions[0].Action != SuggestActionUpgrade || repDup.Suggestions[0].MatchedSamples != 6 {
		t.Fatalf("mixed-kind EvalRows overwrite bug: err=%v sg=%+v", err, repDup.Suggestions)
	}

	// 5. suggestPolicySetCommand never emits invalid `--role <r>` without --subfamily or --effort.
	if got := suggestPolicySetCommand(DefaultPolicy(), "builder", CatalogEntry{ID: "bad", Subfamily: "!!!", Effort: ""}); got != "" {
		t.Errorf("invalid policy set command emitted: %q", got)
	}

	// 6. DOWNSHIFT requires >= 5 latency/token samples (not just n >= 5 pass/fail).
	evSparseTiming := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=builder-a", Model: "gemini-4-alpha-xhigh", Runs: 4, Pass: 4, PassRate: 1.0, MedianSeconds: 0},
			{Label: "eval=builder-a", Model: "gemini-4-beta-high", Runs: 4, Pass: 4, PassRate: 1.0, MedianSeconds: 0},
			{Label: "eval=builder-b", Model: "gemini-4-alpha-xhigh", Runs: 1, Pass: 1, PassRate: 1.0, MedianSeconds: 100},
			{Label: "eval=builder-b", Model: "gemini-4-beta-high", Runs: 1, Pass: 1, PassRate: 1.0, MedianSeconds: 20},
		},
	}
	if r, err := SuggestPolicy(cat, pol, evSparseTiming, SuggestOptions{Role: "builder"}); err != nil || r.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("sparse timing triggered DOWNSHIFT: err=%v sg=%+v", err, r.Suggestions)
	}

	// 7. cross_subfamily with CallerModel == "" derives builder subfamily (alpha) and blocks alpha challenger for judge.
	polSub := DefaultPolicy()
	polSub.DisabledFamilies = []string{"anthropic"}
	polSub.DiversityMode = "cross_subfamily"
	polSub.RolePreferences = map[string]RolePreference{
		"builder": {Subfamily: "alpha", Effort: "xhigh"},
		"judge":   {Subfamily: "beta", Effort: "high"},
	}
	evSameAsBuilder := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "eval=judge", Model: "gemini-4-beta-high", Runs: 6, Pass: 4, PassRate: 0.6667},
			{Label: "eval=judge", Model: "gemini-4-alpha-xhigh", Runs: 6, Pass: 6, PassRate: 1.0},
		},
	}
	if r, err := SuggestPolicy(cat, polSub, evSameAsBuilder, SuggestOptions{Role: "judge"}); err != nil || r.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("CLI cross_subfamily allowed builder subfamily for judge: err=%v sg=%+v", err, r.Suggestions)
	}

	// 8. Pruned subfamily in RolePreferences emits REPLACE; bench trials ignored by SuggestPolicy.
	polPruned := policyClone(pol)
	polPruned.RolePreferences = map[string]RolePreference{"builder": {Subfamily: "vanished", Effort: "high"}}
	if r, err := SuggestPolicy(cat, polPruned, PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"}); err != nil || r.Suggestions[0].Action != SuggestActionReplace {
		t.Fatalf("pruned subfamily missed REPLACE: err=%v sg=%+v", err, r.Suggestions)
	}
	evBenchOnly := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			{Label: "bench=sanity", Kind: "bench", Model: "gemini-4-alpha-xhigh", Runs: 10, Pass: 2, PassRate: 0.2},
			{Label: "bench=sanity", Kind: "bench", Model: "gemini-4-beta-high", Runs: 10, Pass: 10, PassRate: 1.0},
		},
	}
	if r, err := SuggestPolicy(cat, pol, evBenchOnly, SuggestOptions{Role: "builder"}); err != nil || r.Suggestions[0].Action != SuggestActionKeep {
		t.Fatalf("bench trials influenced SuggestPolicy: err=%v sg=%+v", err, r.Suggestions)
	}

	// 9. suggestBuildProbeNew suppresses command when newcomer.ID fails ModelIDRe, and conflicting CallerFamily/CallerModel is rejected.
	badProbe := suggestBuildProbeNew(suggestEvalContext{pol: pol}, "builder", "pro", "gemini-4-alpha-xhigh", CatalogEntry{ID: "bad; rm -rf /", Family: "gemini", Subfamily: "alpha", Tier: "pro", Effort: "medium", Status: "active"})
	if badProbe.Command != "" {
		t.Fatalf("suggestBuildProbeNew emitted command for unsafe ID: %q", badProbe.Command)
	}
	if _, _, _, _, _, err := resolvePickPolicyInputs(PickRequest{CallerFamily: "gemini", CallerModel: "claude-opus-4-6"}); err == nil {
		t.Fatalf("resolvePickPolicyInputs accepted conflicting CallerFamily/CallerModel")
	}
}

func makeEvalRow(label, model string, runs, okCount int, rate float64) EvalStratifiedRow {
	return EvalStratifiedRow{label, "", model, runs, okCount, rate, 0, 0, 0, 0}
}

func TestSuggestPolicyHonorsEvaluateModelAndConcreteModelCommand(t *testing.T) {
	t.Parallel()
	cat := Catalog{
		UpdatedAt: "2026-12-15T00:00:00Z",
		Pools: []Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
			{Name: "Claude and GPT models", Five: 80, Week: 80},
		},
		Entries: []CatalogEntry{
			{ID: "gemini-4-neon-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 6}},
			{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 9}},
			{ID: "gemini-3.1-pro-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 10}},
			{ID: "gemini-3.8-flash-medium", Family: "gemini", Tier: "flash", Effort: "medium", Status: "new", Evidence: ModelEvidence{DecayedRuns: 0}},
		},
	}
	pol := DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.DisabledModels = []string{"gemini-3*"}
	pol.AllowedModels = []string{"gemini-4-*"}
	pol.RolePreferences = map[string]RolePreference{
		"builder": {Model: "gemini-4-neon-xhigh"},
	}

	// 1. Blocked gemini-3.1-pro-high beats current on evals, and blocked gemini-3.8-flash-medium is unprobed:
	// neither may be suggested for UPGRADE or PROBE_NEW (even with IncludeDisabled=true).
	evBlockedWin := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			makeEvalRow("eval=builder", "gemini-4-neon-xhigh", 8, 5, 0.625),
			makeEvalRow("eval=builder", "gemini-3.1-pro-high", 8, 8, 1.0),
		},
	}
	for _, incDis := range []bool{false, true} {
		rep, err := SuggestPolicy(cat, pol, evBlockedWin, SuggestOptions{Role: "builder", IncludeDisabled: incDis})
		if err != nil {
			t.Fatalf("SuggestPolicy(includeDisabled=%v): %v", incDis, err)
		}
		if sg := rep.Suggestions[0]; sg.Action != SuggestActionKeep {
			t.Fatalf("includeDisabled=%v leaked blocked gemini-3* model: %+v", incDis, sg)
		}
	}

	// 2. Allowed challenger gemini-4-carbon-high beats pinned gemini-4-neon-xhigh -> emits concrete --model command.
	evAllowedWin := PolicyEvidence{
		HasStore: true,
		EvalRows: []EvalStratifiedRow{
			makeEvalRow("eval=builder", "gemini-4-neon-xhigh", 8, 5, 0.625),
			makeEvalRow("eval=builder", "gemini-4-carbon-high", 8, 8, 1.0),
		},
	}
	rep, err := SuggestPolicy(cat, pol, evAllowedWin, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("SuggestPolicy allowed win: %v", err)
	}
	sg := rep.Suggestions[0]
	if sg.Action != SuggestActionUpgrade || sg.RecommendedModel != "gemini-4-carbon-high" ||
		sg.Command != "fyr models policy set --role builder --model gemini-4-carbon-high" {
		t.Fatalf("expected concrete --model UPGRADE command, got %+v", sg)
	}

	// 3. Promoting a model already present in role_preferences.<role>.fallback_models:
	// - with other fallbacks remaining, emits --fallback-models without the promoted ID;
	// - when it was the sole fallback, omits --fallback-models and ApplyPolicyMutations prunes it cleanly.
	polWithFB := policyClone(pol)
	polWithFB.RolePreferences["builder"] = RolePreference{
		Model:          "gemini-4-neon-xhigh",
		FallbackModels: []string{"gemini-4-carbon-high", "gemini-4-hydrogen-high"},
	}
	repFB, err := SuggestPolicy(cat, polWithFB, evAllowedWin, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("SuggestPolicy promote from fallback_models: %v", err)
	}
	wantCmd := "fyr models policy set --role builder --model gemini-4-carbon-high --fallback-models gemini-4-hydrogen-high"
	if got := repFB.Suggestions[0].Command; got != wantCmd {
		t.Fatalf("promote from multi-fallback command = %q, want %q", got, wantCmd)
	}
	polSoleFB := policyClone(pol)
	polSoleFB.RolePreferences["builder"] = RolePreference{
		Model:          "gemini-4-neon-xhigh",
		FallbackModels: []string{"gemini-4-carbon-high"},
	}
	repSole, err := SuggestPolicy(cat, polSoleFB, evAllowedWin, SuggestOptions{Role: "builder"})
	if err != nil {
		t.Fatalf("SuggestPolicy promote sole fallback: %v", err)
	}
	wantSole := "fyr models policy set --role builder --model gemini-4-carbon-high"
	if got := repSole.Suggestions[0].Command; got != wantSole {
		t.Fatalf("promote sole fallback command = %q, want %q", got, wantSole)
	}
	promoted := "gemini-4-carbon-high"
	applied, err := ApplyPolicyMutations(polSoleFB, PolicyMutation{Role: "builder", Model: &promoted})
	if err != nil {
		t.Fatalf("ApplyPolicyMutations promoting sole fallback failed: %v", err)
	}
	if applied.RolePreferences["builder"].Model != promoted || len(applied.RolePreferences["builder"].FallbackModels) != 0 {
		t.Fatalf("promoted sole fallback pref = %+v, want Model=%q FallbackModels=[]", applied.RolePreferences["builder"], promoted)
	}
}

func TestSuggestPolicyFallbackOnlyRolePreferenceLifecycle(t *testing.T) {
	t.Parallel()
	cat := Catalog{
		UpdatedAt: "2026-12-16T00:00:00Z",
		Pools: []Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
		},
		Entries: []CatalogEntry{
			{ID: "gemini-4-neon-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active", Evidence: ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 9}},
			{ID: "gemini-4-gone-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "gone"},
			{ID: "gemini-4-retiring-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", RetiringOn: "2026-12-31"},
		},
	}

	cases := []struct {
		name       string
		fallbacks  []string
		wantAction string
		wantCur    string
	}{
		{"all_gone", []string{"gemini-4-gone-high"}, SuggestActionReplace, "gemini-4-gone-high"},
		{"all_retiring", []string{"gemini-4-retiring-high"}, SuggestActionReplace, "gemini-4-retiring-high"},
		{"all_absent", []string{"gemini-4-vanished-high"}, SuggestActionReplace, "gemini-4-vanished-high"},
		{"mixed_gone_and_active_keeps", []string{"gemini-4-gone-high", "gemini-4-neon-xhigh"}, SuggestActionKeep, "gemini-4-neon-xhigh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pol := DefaultPolicy()
			pol.DisabledFamilies = []string{"anthropic"}
			pol.RolePreferences = map[string]RolePreference{
				"builder": {FallbackModels: tc.fallbacks},
			}
			rep, err := SuggestPolicy(cat, pol, PolicyEvidence{HasStore: true}, SuggestOptions{Role: "builder"})
			if err != nil {
				t.Fatalf("SuggestPolicy(%s): %v", tc.name, err)
			}
			sg := rep.Suggestions[0]
			if sg.Action != tc.wantAction || sg.CurrentModel != tc.wantCur {
				t.Fatalf("SuggestPolicy(%s) = %+v, want Action=%s CurrentModel=%q", tc.name, sg, tc.wantAction, tc.wantCur)
			}
			if tc.wantAction == SuggestActionReplace && sg.RecommendedModel != "gemini-4-neon-xhigh" {
				t.Fatalf("SuggestPolicy(%s) RecommendedModel = %q, want gemini-4-neon-xhigh", tc.name, sg.RecommendedModel)
			}
		})
	}
}
