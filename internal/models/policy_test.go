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

	"github.com/kesokaj/fyr/internal/trail"
)

func TestPolicyLoadSaveResetStrictValidation(t *testing.T) {
	t.Parallel()

	// 1. Empty home or missing file returns DefaultPolicy with exists=false.
	defEmpty, ok, err := LoadPolicy("")
	if err != nil || ok || defEmpty.FailoverPolicy != "strict" || defEmpty.DiversityMode != "cross_family" ||
		defEmpty.QuotaShedding.SoftHeadroomPct != DefaultSoftShedHeadroomPct ||
		defEmpty.QuotaShedding.HardHeadroomPct != DefaultHardShedHeadroomPct ||
		defEmpty.DisabledFamilies == nil || len(defEmpty.DisabledFamilies) != 0 {
		t.Fatalf("LoadPolicy(empty) = (%+v, %v, %v)", defEmpty, ok, err)
	}
	home := t.TempDir()
	defMissing, ok, err := LoadPolicy(home)
	if err != nil || ok || defMissing.FailoverPolicy != "strict" || defMissing.DiversityMode != "cross_family" {
		t.Fatalf("LoadPolicy(missing) = (%+v, %v, %v)", defMissing, ok, err)
	}

	// 2. Round-trip SavePolicy -> 0600 -> LoadPolicy (including dream->dreamer alias).
	want := Policy{
		DisabledFamilies: []string{"Anthropic"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    QuotaSheddingPolicy{SoftHeadroomPct: 45, HardHeadroomPct: 15},
		RolePreferences: map[string]RolePreference{
			"builder": {Subfamily: "alpha", Effort: "high"},
			"dream":   {Subfamily: "beta", Effort: "medium"},
		},
	}
	if err := SavePolicy(home, want); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	fi, err := os.Stat(PolicyPath(home))
	if err != nil {
		t.Fatalf("stat policy: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("policy mode = %o, want 0600", perm)
	}
	got, ok, err := LoadPolicy(home)
	if err != nil || !ok {
		t.Fatalf("LoadPolicy(saved) = (%+v, %v, %v)", got, ok, err)
	}
	if len(got.DisabledFamilies) != 1 || got.DisabledFamilies[0] != "anthropic" ||
		got.DiversityMode != "cross_subfamily" || got.QuotaShedding.SoftHeadroomPct != 45 ||
		got.QuotaShedding.HardHeadroomPct != 15 ||
		got.RolePreferences["builder"].Subfamily != "alpha" || got.RolePreferences["builder"].Effort != "high" ||
		got.RolePreferences["dreamer"].Subfamily != "beta" || got.RolePreferences["dreamer"].Effort != "medium" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}

	// 3. Partial JSON inherits defaults for omitted optional keys.
	partialHome := t.TempDir()
	writeRawPolicy(t, partialHome, `{"disabled_families":["anthropic"]}`)
	partial, ok, err := LoadPolicy(partialHome)
	if err != nil || !ok || partial.FailoverPolicy != "strict" || partial.DiversityMode != "cross_family" ||
		partial.QuotaShedding.SoftHeadroomPct != 40 || partial.QuotaShedding.HardHeadroomPct != 20 {
		t.Fatalf("partial policy load = (%+v, %v, %v)", partial, ok, err)
	}

	// 4. Must-fail JSON validation cases.
	badPayloads := map[string]string{
		"empty":                  ``,
		"array top-level":        `[]`,
		"null top-level":         `null`,
		"trailing token":         `{} {}`,
		"unknown top key":        `{"unknown_key": true}`,
		"duplicate top key":      `{"failover_policy":"strict","failover_policy":"warn"}`,
		"unknown nested quota":   `{"quota_shedding":{"soft_headroom_pct":40,"extra":1}}`,
		"duplicate nested quota": `{"quota_shedding":{"soft_headroom_pct":40,"soft_headroom_pct":30}}`,
		"unknown nested pref":    `{"role_preferences":{"builder":{"subfamily":"alpha","bad":1}}}`,
		"duplicate nested pref":  `{"role_preferences":{"builder":{"effort":"high","effort":"low"}}}`,
		"duplicate role key":     `{"role_preferences":{"builder":{"effort":"high"},"builder":{"effort":"low"}}}`,
		"alias collision":        `{"role_preferences":{"dream":{"effort":"high"},"dreamer":{"effort":"medium"}}}`,
		"null disabled":          `{"disabled_families":null}`,
		"null failover":          `{"failover_policy":null}`,
		"null diversity":         `{"diversity_mode":null}`,
		"null quota":             `{"quota_shedding":null}`,
		"null soft":              `{"quota_shedding":{"soft_headroom_pct":null}}`,
		"null role prefs":        `{"role_preferences":null}`,
		"null role entry":        `{"role_preferences":{"builder":null}}`,
		"null subfamily":         `{"role_preferences":{"builder":{"subfamily":null}}}`,
		"null effort":            `{"role_preferences":{"builder":{"effort":null}}}`,
		"float headroom":         `{"quota_shedding":{"soft_headroom_pct":40.5}}`,
		"invalid family":         `{"disabled_families":["google"]}`,
		"duplicate family":       `{"disabled_families":["anthropic","ANTHROPIC"]}`,
		"invalid failover":       `{"failover_policy":"allow"}`,
		"invalid diversity":      `{"diversity_mode":"random"}`,
		"hard > soft":            `{"quota_shedding":{"soft_headroom_pct":20,"hard_headroom_pct":30}}`,
		"negative hard":          `{"quota_shedding":{"soft_headroom_pct":40,"hard_headroom_pct":-1}}`,
		"soft > 100":             `{"quota_shedding":{"soft_headroom_pct":101,"hard_headroom_pct":20}}`,
		"invalid role":           `{"role_preferences":{"eval":{"effort":"high"}}}`,
		"invalid subfamily":      `{"role_preferences":{"builder":{"subfamily":"../evil"}}}`,
		"invalid effort":         `{"role_preferences":{"builder":{"effort":"turbo"}}}`,
		"empty role pref":        `{"role_preferences":{"builder":{}}}`,
	}
	for name, body := range badPayloads {
		t.Run("reject_"+name, func(t *testing.T) {
			h := t.TempDir()
			writeRawPolicy(t, h, body)
			if p, ok, err := LoadPolicy(h); err == nil {
				t.Errorf("%s: LoadPolicy succeeded (%+v, ok=%v), want error", name, p, ok)
			}
		})
	}

	// 5. Oversized > 16 KiB refused.
	overHome := t.TempDir()
	writeRawPolicy(t, overHome, `{"failover_policy":"strict"`+strings.Repeat(" ", PolicyMaxBytes)+`}`)
	if _, _, err := LoadPolicy(overHome); err == nil {
		t.Errorf("oversized policy accepted, want error")
	}

	// 6. Symlink refused by LoadPolicy & SavePolicy; ResetPolicy removes symlink without touching target.
	symHome := t.TempDir()
	targetPath := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(targetPath, []byte(`{"failover_policy":"strict"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(PolicyPath(symHome)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetPath, PolicyPath(symHome)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPolicy(symHome); !errors.Is(err, trail.ErrStampSymlink) {
		t.Errorf("LoadPolicy(symlink) err = %v, want ErrStampSymlink", err)
	}
	if err := SavePolicy(symHome, DefaultPolicy()); err == nil {
		t.Errorf("SavePolicy(symlink) succeeded, want error")
	}
	if err := ResetPolicy(symHome); err != nil {
		t.Fatalf("ResetPolicy(symlink): %v", err)
	}
	if _, err := os.Lstat(PolicyPath(symHome)); !os.IsNotExist(err) {
		t.Errorf("ResetPolicy did not remove symlink: err=%v", err)
	}
	if _, err := os.Stat(targetPath); err != nil {
		t.Errorf("ResetPolicy removed symlink target: %v", err)
	}

	// 7. Non-regular file (directory) refused by LoadPolicy, SavePolicy, ResetPolicy.
	dirHome := t.TempDir()
	if err := os.MkdirAll(PolicyPath(dirHome), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPolicy(dirHome); !errors.Is(err, trail.ErrStampNotRegular) {
		t.Errorf("LoadPolicy(dir) err = %v, want ErrStampNotRegular", err)
	}
	if err := SavePolicy(dirHome, DefaultPolicy()); err == nil {
		t.Errorf("SavePolicy(dir) succeeded, want error")
	}
	if err := ResetPolicy(dirHome); err == nil {
		t.Errorf("ResetPolicy(dir) succeeded, want error")
	}

	// 8. ResetPolicy recovers corrupt file and is idempotent on missing file.
	corruptHome := t.TempDir()
	writeRawPolicy(t, corruptHome, "{corrupt")
	if err := ResetPolicy(corruptHome); err != nil {
		t.Fatalf("ResetPolicy(corrupt): %v", err)
	}
	if err := ResetPolicy(corruptHome); err != nil {
		t.Fatalf("ResetPolicy(missing): %v", err)
	}
	if _, ok, err := LoadPolicy(corruptHome); err != nil || ok {
		t.Fatalf("LoadPolicy after ResetPolicy = (%v, %v), want (false, nil)", ok, err)
	}

	// 9. NormalizeRoleTier supports "dream" -> "dreamer" while rejecting "eval".
	if r, tr, err := NormalizeRoleTier("dream", ""); err != nil || r != "dreamer" || tr != "pro" {
		t.Errorf("NormalizeRoleTier(dream) = (%q,%q,%v), want (dreamer,pro,nil)", r, tr, err)
	}
	if _, _, err := NormalizeRoleTier("eval", ""); err == nil {
		t.Errorf("NormalizeRoleTier(eval) succeeded, want error")
	}
}

func TestPolicyRoutingDiversityPreferencesAndShedding(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-alpha-medium", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-4-beta-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-beta-medium", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-medium", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	healthyPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}

	// 1. disabled_families + strict: never dispatches disabled family; exhausted enabled -> ErrAllPoolsExhausted.
	strictPol := Policy{
		DisabledFamilies: []string{"anthropic"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
		RolePreferences: map[string]RolePreference{
			"judge": {Subfamily: "alpha", Effort: "xhigh"},
		},
	}
	gemZero := []Pool{
		{Name: "Gemini Models", Five: 0, Week: 0},
		{Name: "Claude and GPT models", Five: 90, Week: 90},
	}
	if pick, err := PickFromEntriesWithPolicy(entries, nil, gemZero, "judge", "pro", PickRequest{Policy: &strictPol}); !errors.Is(err, ErrAllPoolsExhausted) {
		t.Fatalf("strict disabled_families exhausted: got (%+v, %v), want ErrAllPoolsExhausted", pick, err)
	}

	// 2. disabled_families + warn: falls back to healthy disabled family with FallbackReason.
	warnPol := strictPol
	warnPol.FailoverPolicy = "warn"
	warnPick, err := PickFromEntriesWithPolicy(entries, nil, gemZero, "judge", "pro", PickRequest{Policy: &warnPol})
	if err != nil || warnPick.Family != "anthropic" || warnPick.FallbackReason == "" {
		t.Fatalf("warn disabled_families fallback: got (%+v, %v), want anthropic with FallbackReason", warnPick, err)
	}
	// Even under warn, ExcludeFamilies is still enforced hard.
	if _, err := PickFromEntriesWithPolicy(entries, nil, gemZero, "judge", "pro", PickRequest{Policy: &warnPol, ExcludeFamilies: []string{"anthropic"}}); !errors.Is(err, ErrAllPoolsExhausted) {
		t.Fatalf("warn + ExcludeFamilies: err=%v, want ErrAllPoolsExhausted", err)
	}

	// 3. cross_subfamily bidirectional flipping (alpha -> beta AND beta -> alpha, even when role_pref matches caller).
	flipToBeta, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-alpha-high",
		Policy:      &strictPol,
	})
	if err != nil || flipToBeta.Model != "gemini-4-beta-xhigh" ||
		flipToBeta.Family != "gemini" || flipToBeta.Subfamily != "beta" ||
		flipToBeta.DiversityMode != "cross_subfamily" || flipToBeta.DiversitySatisfied != "cross_subfamily" ||
		flipToBeta.ShedTier != "none" {
		t.Fatalf("alpha->beta flip: got (%+v, %v), want gemini-4-beta-xhigh", flipToBeta, err)
	}
	flipToAlpha, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-beta-high",
		Policy:      &strictPol,
	})
	if err != nil || flipToAlpha.Model != "gemini-4-alpha-xhigh" ||
		flipToAlpha.Subfamily != "alpha" || flipToAlpha.DiversitySatisfied != "cross_subfamily" {
		t.Fatalf("beta->alpha flip: got (%+v, %v), want gemini-4-alpha-xhigh", flipToAlpha, err)
	}

	// 4. quota_shedding: 40% soft (-1 notch -> high), 20% hard (-2 notches -> medium).
	softPools := []Pool{{Name: "Gemini Models", Five: 35, Week: 80}}
	softPick, err := PickFromEntriesWithPolicy(entries, nil, softPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-alpha-high",
		Policy:      &strictPol,
	})
	if err != nil || softPick.Model != "gemini-4-beta-high" || softPick.ShedTier != "soft" {
		t.Fatalf("soft shedding pick = (%+v, %v), want gemini-4-beta-high shed=soft", softPick, err)
	}
	hardPools := []Pool{{Name: "Gemini Models", Five: 15, Week: 80}}
	hardPick, err := PickFromEntriesWithPolicy(entries, nil, hardPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-alpha-high",
		Policy:      &strictPol,
	})
	if err != nil || hardPick.Model != "gemini-4-beta-medium" || hardPick.ShedTier != "hard" {
		t.Fatalf("hard shedding pick = (%+v, %v), want gemini-4-beta-medium shed=hard", hardPick, err)
	}

	// 5. Single-subfamily catalog degrades to diversity_satisfied="same_subfamily" + FallbackReason.
	singleSub := []CatalogEntry{
		{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
	}
	degPick, err := PickFromEntriesWithPolicy(singleSub, nil, healthyPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-alpha-high",
		Policy:      &strictPol,
	})
	if err != nil || degPick.DiversitySatisfied != "same_subfamily" || degPick.FallbackReason == "" {
		t.Fatalf("single-subfamily fallback = (%+v, %v), want same_subfamily + FallbackReason", degPick, err)
	}

	// 6. Unavailable role_preference falls back deterministically with FallbackReason.
	missPrefPol := DefaultPolicy()
	missPrefPol.RolePreferences = map[string]RolePreference{
		"builder": {Subfamily: "nonexistent", Effort: "low"},
	}
	missPick, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "builder", "pro", PickRequest{Policy: &missPrefPol})
	if err != nil || missPick.Model == "" || missPick.FallbackReason == "" {
		t.Fatalf("missing role_preference fallback = (%+v, %v), want non-empty FallbackReason", missPick, err)
	}

	// 7. diversity_mode="none" does not flip family/subfamily.
	nonePol := DefaultPolicy()
	nonePol.DiversityMode = "none"
	nonePol.RolePreferences = map[string]RolePreference{
		"judge": {Subfamily: "alpha", Effort: "high"},
	}
	nonePick, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-alpha-high",
		Policy:      &nonePol,
	})
	if err != nil || nonePick.Model != "gemini-4-alpha-high" || nonePick.DiversityMode != "none" {
		t.Fatalf("diversity_mode=none pick = (%+v, %v), want gemini-4-alpha-high", nonePick, err)
	}

	// 8. PickRoleFromCatalogForHome fails closed on corrupt policy and honors disabled_families without probing Anthropic.
	corruptHome := t.TempDir()
	writeRawPolicy(t, corruptHome, `{"bad": 1}`)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cat := Catalog{UpdatedAt: now.Format(time.RFC3339), QuotaUpdatedAt: now.Format(time.RFC3339), Entries: entries, Pools: healthyPools}
	if _, _, err := PickRoleFromCatalogForHome(context.Background(), cat, PickRoleOptions{Home: corruptHome, Now: func() time.Time { return now }}, "judge", "pro"); err == nil {
		t.Fatalf("PickRoleFromCatalogForHome succeeded on corrupt policy, want fail-closed error")
	}

	// PickFromListedIDs fails closed on corrupt policy and obeys disabled_families.
	ids := []string{"gemini-4-alpha-high", "claude-opus-5-5-high"}
	listed := map[string]bool{"gemini-4-alpha-high": true, "claude-opus-5-5-high": true}
	if got := PickFromListedIDs(corruptHome, listed, ids, "judge", "pro"); got != "" {
		t.Errorf("PickFromListedIDs(corrupt policy) = %q, want empty", got)
	}
	polHome := t.TempDir()
	if err := SavePolicy(polHome, strictPol); err != nil {
		t.Fatal(err)
	}
	if got := PickFromListedIDs(polHome, listed, ids, "judge", "pro"); got != "gemini-4-alpha-high" {
		t.Errorf("PickFromListedIDs(disabled anthropic) = %q, want gemini-4-alpha-high", got)
	}

	// 9. Default quota_shedding (no role_preferences) and closest non-upgraded shed effort fallback.
	noPrefPol := DefaultPolicy()
	noPrefPol.DisabledFamilies = []string{"anthropic"}
	noPrefSoft, err := PickFromEntriesWithPolicy(entries, nil, softPools, "builder", "pro", PickRequest{Policy: &noPrefPol})
	if err != nil || noPrefSoft.ShedTier != "soft" || strings.HasSuffix(noPrefSoft.Model, "-xhigh") {
		t.Fatalf("default soft shedding = (%+v, %v), want non-xhigh soft", noPrefSoft, err)
	}
	noPrefHard, err := PickFromEntriesWithPolicy(entries, nil, hardPools, "builder", "pro", PickRequest{Policy: &noPrefPol})
	if err != nil || noPrefHard.ShedTier != "hard" || !strings.HasSuffix(noPrefHard.Model, "-medium") {
		t.Fatalf("default hard shedding = (%+v, %v), want medium hard", noPrefHard, err)
	}
	stepFallbackEntries := []CatalogEntry{
		{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-alpha-medium", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
	}
	highPrefPol := DefaultPolicy()
	highPrefPol.RolePreferences = map[string]RolePreference{"builder": {Subfamily: "alpha", Effort: "high"}}
	steppedPick, err := PickFromEntriesWithPolicy(stepFallbackEntries, nil, hardPools, "builder", "pro", PickRequest{Policy: &highPrefPol})
	if err != nil || steppedPick.Model != "gemini-4-alpha-medium" || steppedPick.ShedTier != "hard" {
		t.Fatalf("hard shed high->closest(medium) = (%+v, %v), want gemini-4-alpha-medium", steppedPick, err)
	}
	onlyXHigh := []CatalogEntry{{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"}}
	unavailShed, err := PickFromEntriesWithPolicy(onlyXHigh, nil, hardPools, "builder", "pro", PickRequest{Policy: &highPrefPol})
	if err != nil || unavailShed.Model != "gemini-4-alpha-xhigh" || unavailShed.FallbackReason == "" {
		t.Fatalf("unavailable shed fallback = (%+v, %v), want FallbackReason", unavailShed, err)
	}

	// 10. PickRoleFromCatalogForHome with disabled anthropic uses policy-aware quota path (0 probes on fresh cache).
	probeCalls := 0
	probeFn := func(context.Context, string) (string, error) {
		probeCalls++
		return "", errors.New("should not probe fresh cache")
	}
	softCat := Catalog{UpdatedAt: now.Format(time.RFC3339), QuotaUpdatedAt: now.Format(time.RFC3339), Entries: entries, Pools: softPools}
	polPick, _, err := PickRoleFromCatalogForHome(context.Background(), softCat, PickRoleOptions{
		AgyPath: "agy", CallerModel: "gemini-4-alpha-high", Policy: &strictPol, UsageProbe: probeFn, Now: func() time.Time { return now },
	}, "judge", "pro")
	if err != nil || probeCalls != 0 || polPick.Model != "gemini-4-beta-high" || polPick.ShedTier != "soft" {
		t.Fatalf("PickRoleFromCatalogForHome disabled anthropic soft shed = (%+v, calls=%d, err=%v)", polPick, probeCalls, err)
	}
	zeroCat := softCat
	zeroCat.Pools = gemZero
	if _, _, err := PickRoleFromCatalogForHome(context.Background(), zeroCat, PickRoleOptions{
		AgyPath: "agy", Policy: &strictPol, UsageProbe: probeFn, Now: func() time.Time { return now },
	}, "judge", "pro"); !errors.Is(err, ErrAllPoolsExhausted) {
		t.Fatalf("PickRoleFromCatalogForHome strict exhausted = %v, want ErrAllPoolsExhausted", err)
	}

	// 11. ApplyPolicyMutations conflict checks and FormatPolicyText.
	if _, err := ApplyPolicyMutations(DefaultPolicy(), PolicyMutation{DisableFamilies: []string{"anthropic"}, EnableFamilies: []string{"anthropic"}}); err == nil {
		t.Errorf("conflicting disable+enable succeeded, want error")
	}
	sub := "alpha"
	if _, err := ApplyPolicyMutations(DefaultPolicy(), PolicyMutation{Role: "dream", Subfamily: &sub, ClearRole: "dreamer"}); err == nil {
		t.Errorf("conflicting set+clear dream/dreamer succeeded, want error")
	}
	if txt := FormatPolicyText(strictPol, true, "/tmp/p"); !strings.Contains(txt, "anthropic") || !strings.Contains(txt, "judge:") {
		t.Errorf("FormatPolicyText unexpected:\n%s", txt)
	}
}

func TestColdStartHyperPriorExploreBonusNonXHighSkewAndBenchCalibration(t *testing.T) {
	t.Parallel()

	// 1. ExploreBonus(total, 0) > 0 while 1/1 newcomer still ranks strictly below 94/100 proven peer.
	if b := ExploreBonus(100, 0); b <= 0 {
		t.Fatalf("ExploreBonus(100, 0) = %v, want > 0", b)
	}
	proven := CatalogEntry{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
		Evidence: ModelEvidence{DecayedRuns: 100, DecayedSuccesses: 94, MeanTokenEfficiency: 4.5, WorkMeanSeconds: 20,
			BuilderEvidence: RoleEvidence{Runs: 100, Pass: 94, DecayedRuns: 100, DecayedSuccesses: 94}}}
	oneOfOne := CatalogEntry{ID: "gemini-4-gamma-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
		Evidence: ModelEvidence{DecayedRuns: 1, DecayedSuccesses: 1,
			BuilderEvidence: RoleEvidence{Runs: 1, Pass: 1, DecayedRuns: 1, DecayedSuccesses: 1}}}
	if ScoreCandidate(oneOfOne, "builder", "pro", 101, nil).RankScore >= ScoreCandidate(proven, "builder", "pro", 101, nil).RankScore {
		t.Fatalf("1/1 newcomer outranked 94/100 proven peer")
	}

	// 2. Family-subfamily hyper-prior boosts same-subfamily cold-start sibling toward peerMean-0.05 (clamped [0.65, 0.85]) + 0.5*peerEffBonus,
	//    while leaving unrelated subfamilies at their neutral RoleBaseline.
	coldSameSub := CatalogEntry{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"}
	coldOtherSub := CatalogEntry{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"}
	entries := []CatalogEntry{proven, coldSameSub, coldOtherSub}
	populateEntryScores(entries, nil)
	if entries[1].Score == nil || entries[2].Score == nil {
		t.Fatal("cold peer score is nil")
	}
	// peerMean = 0.94 -> clamp(0.94-0.05, 0.65, 0.85) = 0.85 + 0.01 (xhigh effort) = 0.86.
	if math.Abs(entries[1].Score.PriorMean-0.86) > 1e-3 {
		t.Errorf("coldSameSub hyper-prior PriorMean = %v, want 0.86", entries[1].Score.PriorMean)
	}
	wantEff := roundScore(0.5 * EfficiencyBonus(proven.Evidence))
	if math.Abs(entries[1].Score.EfficiencyBonus-wantEff) > 1e-3 {
		t.Errorf("coldSameSub inherited EfficiencyBonus = %v, want %v", entries[1].Score.EfficiencyBonus, wantEff)
	}
	if math.Abs(entries[2].Score.PriorMean-0.66) > 1e-3 || entries[2].Score.EfficiencyBonus != 0 {
		t.Errorf("coldOtherSub unexpectedly inherited alpha hyper-prior: %+v", entries[2].Score)
	}

	// 3. verifier:flash / mechanical:flash sample-skew fix: 100/100 xhigh must NOT beat healthy high/medium peer,
	//    while still rescuing when non-xhigh peer has poor pass rate (< 65%).
	flashSkew := []CatalogEntry{
		{ID: "gemini-3.8-flash-xhigh", Family: "gemini", Tier: "flash", Effort: "xhigh", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 100, DecayedSuccesses: 100}},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-medium", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
	}
	for _, role := range []string{"verifier", "mechanical"} {
		pick, err := PickFromEntries(flashSkew, nil, role, "flash")
		if err != nil || strings.HasSuffix(pick.Model, "-xhigh") {
			t.Errorf("role=%s flash under 100/100 xhigh skew picked (%+v, %v), want non-xhigh", role, pick, err)
		}
	}
	brokenHigh := []CatalogEntry{
		{ID: "gemini-3.8-flash-xhigh", Family: "gemini", Tier: "flash", Effort: "xhigh", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 100, DecayedSuccesses: 100}},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 20, DecayedSuccesses: 8}}, // 40% < 65%
	}
	if pick, err := PickFromEntries(brokenHigh, nil, "mechanical", "flash"); err != nil || pick.Model != "gemini-3.8-flash-xhigh" {
		t.Errorf("mechanical:flash rescue over 40%% broken high = (%+v, %v), want xhigh rescue", pick, err)
	}

	// 4. NeedsBenchCalibration + SelectBenchTargetsWithPolicy + RunBenchWithOptions(Runs: 2).
	if !NeedsBenchCalibration(ModelEvidence{DecayedRuns: 0.2, TrialRuns: 1}) {
		t.Errorf("NeedsBenchCalibration(0.2) = false, want true")
	}
	if NeedsBenchCalibration(ModelEvidence{DecayedRuns: 1.0, TrialRuns: 1}) {
		t.Errorf("NeedsBenchCalibration(1.0) = true, want false")
	}
	benchCat := Catalog{Entries: []CatalogEntry{
		{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 0.2, TrialRuns: 1}},
		{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: ModelEvidence{DecayedRuns: 1.0, TrialRuns: 5}},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
	}}
	noAnth := DefaultPolicy()
	noAnth.DisabledFamilies = []string{"anthropic"}
	targets, err := SelectBenchTargetsWithPolicy(benchCat, "", 5, &noAnth)
	if err != nil || len(targets) != 1 || targets[0].ID != "gemini-4-alpha-high" {
		t.Fatalf("SelectBenchTargetsWithPolicy = (%+v, %v), want only gemini-4-alpha-high", targets, err)
	}
	validJSON := `{"sum":44,"go_func":"func ClampScore(v int) int { if v < 0 { return 0 }; return v }","ok":true}`
	var runIDs []string
	rep, err := RunBenchWithOptions(context.Background(), t.TempDir(), "", targets, func(rec BenchTrialRecord) error {
		runIDs = append(runIDs, rec.Run)
		return nil
	}, BenchOptions{
		Runs: 2,
		Runner: func(context.Context, string, string, string, string, time.Duration) (string, error) {
			return validJSON, nil
		},
	})
	if err != nil || rep.Probed != 2 || rep.Passed != 2 || len(runIDs) != 2 || runIDs[0] == runIDs[1] {
		t.Fatalf("RunBenchWithOptions(Runs:2) = rep=%+v runIDs=%v err=%v", rep, runIDs, err)
	}
}

func writeRawPolicy(t *testing.T, home, body string) {
	t.Helper()
	p := PolicyPath(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRound2PolicyStoreSecurityAndCatalogFailClosed(t *testing.T) {
	t.Parallel()

	// 1. Symlinked config parent and symlinked state dir rejected by LoadPolicy/SavePolicy/ResetPolicy/UpdatePolicy.
	outside := t.TempDir()
	symCfgHome := t.TempDir()
	cfgParent := filepath.Dir(filepath.Dir(PolicyPath(symCfgHome)))
	if err := os.Symlink(outside, cfgParent); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"LoadPolicy(cfg parent sym)":  func() error { _, _, e := LoadPolicy(symCfgHome); return e }(),
		"SavePolicy(cfg parent sym)":  SavePolicy(symCfgHome, DefaultPolicy()),
		"ResetPolicy(cfg parent sym)": ResetPolicy(symCfgHome),
		"UpdatePolicy(cfg parent sym)": func() error {
			_, e := UpdatePolicy(symCfgHome, func(p Policy) (Policy, error) { return p, nil })
			return e
		}(),
	} {
		if err == nil {
			t.Errorf("%s succeeded, want fail-closed error", name)
		}
	}

	symFyrHome := t.TempDir()
	stateDirPath := filepath.Dir(PolicyPath(symFyrHome))
	if err := os.MkdirAll(filepath.Dir(stateDirPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, stateDirPath); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"LoadPolicy(state dir sym)":  func() error { _, _, e := LoadPolicy(symFyrHome); return e }(),
		"SavePolicy(state dir sym)":  SavePolicy(symFyrHome, DefaultPolicy()),
		"ResetPolicy(state dir sym)": ResetPolicy(symFyrHome),
		"UpdatePolicy(state dir sym)": func() error {
			_, e := UpdatePolicy(symFyrHome, func(p Policy) (Policy, error) { return p, nil })
			return e
		}(),
	} {
		if err == nil {
			t.Errorf("%s succeeded, want fail-closed error", name)
		}
	}

	// 2. Group/world-accessible (0644, 0666) models-policy.json rejected fail-closed by LoadPolicy & UpdatePolicy,
	//    while ResetPolicy recovers cleanly and symlinked dirs never touch outside targets.
	if entriesOut, err := os.ReadDir(outside); err != nil || len(entriesOut) != 0 {
		t.Fatalf("symlinked state dir leaked files into outside target: entries=%v err=%v", entriesOut, err)
	}
	for _, perm := range []os.FileMode{0o644, 0o666} {
		permHome := t.TempDir()
		writeRawPolicy(t, permHome, `{"failover_policy":"strict"}`)
		if err := os.Chmod(PolicyPath(permHome), perm); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadPolicy(permHome); err == nil || !strings.Contains(err.Error(), "insecure permissions") {
			t.Errorf("LoadPolicy(mode %04o) err = %v, want insecure permissions error", perm, err)
		}
		if _, err := UpdatePolicy(permHome, func(p Policy) (Policy, error) { return p, nil }); err == nil {
			t.Errorf("UpdatePolicy(mode %04o) succeeded, want error", perm)
		}
		if err := ResetPolicy(permHome); err != nil {
			t.Errorf("ResetPolicy(mode %04o) failed to recover: %v", perm, err)
		}
	}

	// 3. EnrichCatalogPoolsWithOptions and EnrichCatalogChangelog fail closed on corrupt policy without overwriting models.json.
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	entries := []CatalogEntry{
		{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
	}
	seed := Catalog{
		UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339),
		Entries:   entries,
		Picks:     map[string]RolePick{"judge": {Role: "judge", Model: "gemini-4-alpha-high", Reason: "sentinel"}},
	}
	corrHome := t.TempDir()
	if err := SaveCatalog(corrHome, seed); err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(CatalogPath(corrHome))
	if err != nil {
		t.Fatal(err)
	}
	writeRawPolicy(t, corrHome, `{"unknown_key": true}`)

	probeOut := "Gemini Models\tWeekly Limit Remaining\t80%\tx\nGemini Models\tFive Hour Limit Remaining\t90%\tx\n"
	_, probed := EnrichCatalogPoolsWithOptions(context.Background(), corrHome, "agy", seed, PoolOptions{
		UsageProbe: func(context.Context, string) (string, error) { return probeOut, nil },
		Now:        func() time.Time { return now },
	})
	if probed {
		t.Fatalf("EnrichCatalogPoolsWithOptions reported probed=true on corrupt policy")
	}
	afterPoolsBytes, _ := os.ReadFile(CatalogPath(corrHome))
	if string(afterPoolsBytes) != string(beforeBytes) {
		t.Fatalf("EnrichCatalogPoolsWithOptions overwrote models.json on corrupt policy")
	}

	gotChangelog := EnrichCatalogChangelog(context.Background(), corrHome, "", seed)
	if gotChangelog.Picks["judge"].Model != "gemini-4-alpha-high" || gotChangelog.Picks["judge"].Reason != "sentinel" {
		t.Fatalf("EnrichCatalogChangelog recomputed picks with default policy on corrupt policy: %+v", gotChangelog.Picks["judge"])
	}
	afterChangelogBytes, _ := os.ReadFile(CatalogPath(corrHome))
	if string(afterChangelogBytes) != string(beforeBytes) {
		t.Fatalf("EnrichCatalogChangelog overwrote models.json on corrupt policy")
	}

	// 4. EnrichCatalogChangelog honors valid disabled_families policy, and PickFromCatalogForHome honors policy / fails closed.
	polHome := t.TempDir()
	noAnth := DefaultPolicy()
	noAnth.DisabledFamilies = []string{"anthropic"}
	if err := SavePolicy(polHome, noAnth); err != nil {
		t.Fatal(err)
	}
	enriched := EnrichCatalogChangelog(context.Background(), polHome, "", seed)
	if enriched.Picks["judge"].Model != "gemini-4-alpha-high" {
		t.Errorf("EnrichCatalogChangelog ignored disabled_families: judge = %+v", enriched.Picks["judge"])
	}
	if pick, err := PickFromCatalogForHome(polHome, seed, "judge", "pro"); err != nil || pick.Model != "gemini-4-alpha-high" {
		t.Errorf("PickFromCatalogForHome(disabled anthropic) = (%+v, %v), want gemini-4-alpha-high", pick, err)
	}
	if _, err := PickFromCatalogForHome(corrHome, seed, "judge", "pro"); err == nil {
		t.Errorf("PickFromCatalogForHome(corrupt policy) succeeded, want error")
	}
}

func TestRound2ScoringMonotonicityPolicyPickAndStrictBench(t *testing.T) {
	t.Parallel()

	// 1. Monotonicity: n=1, s=1 (0 work latency) scores >= identical n=0 same-subfamily peer, while staying < 94/100 proven peer.
	proven := CatalogEntry{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
		Evidence: ModelEvidence{DecayedRuns: 100, DecayedSuccesses: 94, MeanTokenEfficiency: 5.0, WorkMeanSeconds: 10,
			BuilderEvidence: RoleEvidence{Runs: 100, Pass: 94, DecayedRuns: 100, DecayedSuccesses: 94}}}
	coldZero := CatalogEntry{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"}
	oneOfOne := CatalogEntry{ID: "gemini-4-alpha-max", Family: "gemini", Tier: "pro", Effort: "max", Status: "active",
		Evidence: ModelEvidence{DecayedRuns: 1, DecayedSuccesses: 1}}
	peers := computePeerSubfamilyStats([]CatalogEntry{proven, coldZero, oneOfOne})
	sZero := scoreCandidateWithPeers(coldZero, "builder", "pro", 101, nil, peers)
	sOne := scoreCandidateWithPeers(oneOfOne, "builder", "pro", 101, nil, peers)
	sProven := scoreCandidateWithPeers(proven, "builder", "pro", 101, nil, peers)
	if sOne.RankScore < sZero.RankScore {
		t.Fatalf("monotonicity drop cliff: n=1,s=1 (%+v) < n=0 (%+v)", sOne, sZero)
	}
	if sOne.RankScore >= sProven.RankScore {
		t.Fatalf("1/1 newcomer (%+v) outranked 94/100 proven peer (%+v)", sOne, sProven)
	}

	entries := []CatalogEntry{
		{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-alpha-medium", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-4-beta-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-beta-medium", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "claude-opus-5-5-xhigh", Family: "anthropic", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "claude-opus-5-5-medium", Family: "anthropic", Tier: "pro", Effort: "medium", Status: "active"},
	}
	healthyPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}

	// 2. cross_subfamily without --caller-model (same family only) reports same_subfamily + FallbackReason.
	noAnthSub := DefaultPolicy()
	noAnthSub.DisabledFamilies = []string{"anthropic"}
	noAnthSub.DiversityMode = "cross_subfamily"
	noCallerPick, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "judge", "pro", PickRequest{Policy: &noAnthSub})
	if err != nil || noCallerPick.DiversitySatisfied != "same_subfamily" || noCallerPick.FallbackReason == "" {
		t.Fatalf("cross_subfamily without --caller-model = (%+v, %v), want same_subfamily + FallbackReason", noCallerPick, err)
	}

	// 3. cross_subfamily without --caller-model: healthy opposite family beats soft pref.Subfamily.
	oppBeatsPref := DefaultPolicy()
	oppBeatsPref.DiversityMode = "cross_subfamily"
	oppBeatsPref.RolePreferences = map[string]RolePreference{"judge": {Subfamily: "alpha"}}
	oppPick, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "judge", "pro", PickRequest{Policy: &oppBeatsPref})
	if err != nil || oppPick.Family != "anthropic" || oppPick.DiversitySatisfied != "cross_family" {
		t.Fatalf("cross_subfamily opposite family vs soft pref = (%+v, %v), want anthropic cross_family", oppPick, err)
	}

	// 4. cross_subfamily with --caller-model filters out below-floor families from diff when healthy diff exists.
	lowAnthPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 15, Week: 50},
	}
	preferOpus := DefaultPolicy()
	preferOpus.DiversityMode = "cross_subfamily"
	preferOpus.RolePreferences = map[string]RolePreference{"judge": {Subfamily: "opus", Effort: "xhigh"}}
	floorPick, err := PickFromEntriesWithPolicy(entries, nil, lowAnthPools, "judge", "pro", PickRequest{
		CallerModel: "gemini-4-alpha-high",
		Policy:      &preferOpus,
	})
	if err != nil || floorPick.Family != "gemini" || floorPick.Subfamily != "beta" || floorPick.DiversitySatisfied != "cross_subfamily" {
		t.Fatalf("cross_subfamily below-floor filter = (%+v, %v), want healthy gemini beta cross_subfamily", floorPick, err)
	}

	// 5. Per-entry shedding: unrelated low Claude pool must NOT shed effort on healthy Gemini pool.
	noneEffort := DefaultPolicy()
	noneEffort.DiversityMode = "none"
	noneEffort.RolePreferences = map[string]RolePreference{"judge": {Effort: "xhigh"}}
	shedPick, err := PickFromEntriesWithPolicy(entries, nil, lowAnthPools, "judge", "pro", PickRequest{Policy: &noneEffort})
	if err != nil || shedPick.Family != "gemini" || !strings.HasSuffix(shedPick.Model, "-xhigh") || shedPick.ShedTier != "none" {
		t.Fatalf("per-entry shedding leaked low Claude pool onto Gemini: got (%+v, %v), want gemini-*-xhigh shed=none", shedPick, err)
	}

	// 6. Standard role low-headroom failover triggers before soft pref.Subfamily.
	lowGemPools := []Pool{
		{Name: "Gemini Models", Five: 4, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}
	builderAlpha := DefaultPolicy()
	builderAlpha.RolePreferences = map[string]RolePreference{"builder": {Subfamily: "alpha"}}
	failoverPick, err := PickFromEntriesWithPolicy(entries, nil, lowGemPools, "builder", "pro", PickRequest{Policy: &builderAlpha})
	if err != nil || failoverPick.Family != "anthropic" || failoverPick.FallbackReason == "" {
		t.Fatalf("standard failover before soft pref.Subfamily = (%+v, %v), want anthropic with FallbackReason", failoverPick, err)
	}

	// 7. Explicit --bench --model enforces EvaluateModel fail-closed even under failover_policy=warn (ADR-006 § 2 & § 4).
	benchCat := Catalog{Entries: entries}
	strictNoAnth := DefaultPolicy()
	strictNoAnth.DisabledFamilies = []string{"anthropic"}
	if _, err := SelectBenchTargetsWithPolicy(benchCat, "claude-opus-5-5-high", 1, &strictNoAnth); !errors.Is(err, ErrPolicyBlocked) {
		t.Errorf("SelectBenchTargetsWithPolicy strict disabled --model err = %v, want ErrPolicyBlocked", err)
	}
	warnNoAnth := strictNoAnth
	warnNoAnth.FailoverPolicy = "warn"
	if _, err := SelectBenchTargetsWithPolicy(benchCat, "claude-opus-5-5-high", 1, &warnNoAnth); !errors.Is(err, ErrPolicyBlocked) {
		t.Errorf("SelectBenchTargetsWithPolicy warn disabled --model err = %v, want ErrPolicyBlocked", err)
	}
}

func TestPolicyModelGlobsAndRolePins(t *testing.T) {
	t.Parallel()

	// 1. Round-trip save/load with DisabledModels, AllowedModels, RolePreference.{Model,FallbackModels}, sorting & dedup.
	home := t.TempDir()
	want := Policy{
		DisabledFamilies: []string{"other", "Anthropic"},
		DisabledModels:   []string{"Gemini-3*", "gemini-2*", "gemini-3*"},
		AllowedModels:    []string{"gemini-pro-orchestrator*", "Gemini-4-*", "gemini-4-*"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
		RolePreferences: map[string]RolePreference{
			"planner": {
				Model:          "Gemini-4-Neon-XHigh",
				FallbackModels: []string{"gemini-4-carbon-high", "gemini-4-hydrogen-high"},
				Subfamily:      "neon",
				Effort:         "xhigh",
			},
			"builder": {
				Model: "gemini-4-hydrogen-high",
			},
		},
	}
	if err := SavePolicy(home, want); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	got, ok, err := LoadPolicy(home)
	if err != nil || !ok {
		t.Fatalf("LoadPolicy = (%+v, %v, %v)", got, ok, err)
	}
	if !slices.Equal(got.DisabledModels, []string{"gemini-2*", "gemini-3*"}) {
		t.Errorf("DisabledModels = %v, want [gemini-2* gemini-3*]", got.DisabledModels)
	}
	if !slices.Equal(got.AllowedModels, []string{"gemini-4-*", "gemini-pro-orchestrator*"}) {
		t.Errorf("AllowedModels = %v, want [gemini-4-* gemini-pro-orchestrator*]", got.AllowedModels)
	}
	pl := got.RolePreferences["planner"]
	if pl.Model != "gemini-4-neon-xhigh" || !slices.Equal(pl.FallbackModels, []string{"gemini-4-carbon-high", "gemini-4-hydrogen-high"}) || pl.Subfamily != "neon" || pl.Effort != "xhigh" {
		t.Errorf("planner pref = %+v", pl)
	}
	if bld := got.RolePreferences["builder"]; bld.Model != "gemini-4-hydrogen-high" || len(bld.FallbackModels) != 0 {
		t.Errorf("builder pref = %+v", bld)
	}

	// 2. ApplyPolicyMutations: add/remove globs, clear allowlist, role model/fallbacks, conflicts, self-contradiction.
	m1, err := ApplyPolicyMutations(DefaultPolicy(), PolicyMutation{
		DisableFamilies: []string{"anthropic"},
		DisableModels:   []string{"gemini-3*", "gemini-2*"},
		AllowModels:     []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		Role:            "builder",
		Model:           strPtr("gemini-4-hydrogen-high"),
		FallbackModels:  &[]string{"gemini-4-carbon-high", "gemini-4-neon-high"},
	})
	if err != nil {
		t.Fatalf("ApplyPolicyMutations valid: %v", err)
	}
	if !slices.Equal(m1.DisabledModels, []string{"gemini-2*", "gemini-3*"}) ||
		!slices.Equal(m1.AllowedModels, []string{"gemini-4-*", "gemini-pro-orchestrator*"}) ||
		m1.RolePreferences["builder"].Model != "gemini-4-hydrogen-high" {
		t.Fatalf("ApplyPolicyMutations result mismatch: %+v", m1)
	}
	m2, err := ApplyPolicyMutations(m1, PolicyMutation{
		EnableModels:       []string{"gemini-2*"},
		UnallowModels:      []string{"gemini-pro-orchestrator*"},
		ClearAllowedModels: false,
	})
	if err != nil || !slices.Equal(m2.DisabledModels, []string{"gemini-3*"}) || !slices.Equal(m2.AllowedModels, []string{"gemini-4-*"}) {
		t.Fatalf("ApplyPolicyMutations remove globs: (%+v, %v)", m2, err)
	}
	m3, err := ApplyPolicyMutations(m2, PolicyMutation{ClearAllowedModels: true})
	if err != nil || len(m3.AllowedModels) != 0 {
		t.Fatalf("ApplyPolicyMutations clear allowlist: (%+v, %v)", m3, err)
	}
	// Self-contradiction: disabling a model currently pinned on builder must fail closed.
	if _, err := ApplyPolicyMutations(m1, PolicyMutation{DisableModels: []string{"gemini-4-hydrogen-*"}}); err == nil {
		t.Errorf("ApplyPolicyMutations allowed self-contradictory disable over pinned role model, want error")
	}
	// Conflict: disable and enable same pattern.
	if _, err := ApplyPolicyMutations(DefaultPolicy(), PolicyMutation{DisableModels: []string{"gemini-3*"}, EnableModels: []string{"GEMINI-3*"}}); err == nil {
		t.Errorf("ApplyPolicyMutations disable+enable conflict succeeded, want error")
	}
	// Conflict: allow and unallow same pattern.
	if _, err := ApplyPolicyMutations(DefaultPolicy(), PolicyMutation{AllowModels: []string{"gemini-4-*"}, UnallowModels: []string{"gemini-4-*"}}); err == nil {
		t.Errorf("ApplyPolicyMutations allow+unallow conflict succeeded, want error")
	}

	// 3. Must-fail JSON and schema validation cases.
	over64 := make([]string, PolicyMaxModelPatterns+1)
	for i := range over64 {
		over64[i] = "gemini-" + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))
	}
	if _, err := ValidateAndNormalizePolicy(Policy{
		DisabledModels: over64, FailoverPolicy: "strict", DiversityMode: "cross_family",
		QuotaShedding: QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err == nil {
		t.Errorf(">64 disabled_models accepted, want error")
	}
	if _, err := ValidateAndNormalizePolicy(Policy{
		AllowedModels: over64, FailoverPolicy: "strict", DiversityMode: "cross_family",
		QuotaShedding: QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err == nil {
		t.Errorf(">64 allowed_models accepted, want error")
	}
	badJSON := map[string]string{
		"null disabled_models":        `{"disabled_models":null}`,
		"null allowed_models":         `{"allowed_models":null}`,
		"null role model":             `{"role_preferences":{"builder":{"model":null}}}`,
		"null role fallbacks":         `{"role_preferences":{"builder":{"fallback_models":null}}}`,
		"invalid glob slash":          `{"disabled_models":["../evil"]}`,
		"invalid glob brackets":       `{"disabled_models":["gemini-[34]"]}`,
		"invalid glob space":          `{"allowed_models":["gemini 4"]}`,
		"invalid glob leading dash":   `{"disabled_models":["-gemini-3*"]}`,
		"invalid glob empty":          `{"disabled_models":[""]}`,
		"invalid glob too long":       `{"disabled_models":["` + strings.Repeat("a", 65) + `"]}`,
		"role model tier alias":       `{"role_preferences":{"builder":{"model":"pro"}}}`,
		"role model interactive only": `{"role_preferences":{"builder":{"model":"gemini-pro-orchestrator-neon"}}}`,
		"role model glob rejected":    `{"role_preferences":{"builder":{"model":"gemini-4-*"}}}`,
		"role fallback tier alias":    `{"role_preferences":{"builder":{"fallback_models":["flash"]}}}`,
		"role fallback interactive":   `{"role_preferences":{"builder":{"fallback_models":["gemini-pro-orchestrator"]}}}`,
		"role fallback duplicate":     `{"role_preferences":{"builder":{"fallback_models":["gemini-4-neon-high","gemini-4-neon-high"]}}}`,
		"role fallback repeats model": `{"role_preferences":{"builder":{"model":"gemini-4-neon-high","fallback_models":["gemini-4-neon-high"]}}}`,
		"role fallback >8":            `{"role_preferences":{"builder":{"fallback_models":["m1","m2","m3","m4","m5","m6","m7","m8","m9"]}}}`,
		"self-contradictory family":   `{"disabled_families":["anthropic"],"role_preferences":{"builder":{"model":"claude-opus-5-5-high"}}}`,
		"self-contradictory disabled": `{"disabled_models":["gemini-3*"],"role_preferences":{"builder":{"model":"gemini-3.1-pro-high"}}}`,
		"self-contradictory allow":    `{"allowed_models":["gemini-4-*"],"role_preferences":{"builder":{"model":"claude-opus-5-5-high"}}}`,
		"self-contradictory fallback": `{"allowed_models":["gemini-4-*"],"role_preferences":{"builder":{"model":"gemini-4-neon-high","fallback_models":["gemini-3.1-pro-high"]}}}`,
	}
	for name, body := range badJSON {
		t.Run("reject_"+name, func(t *testing.T) {
			h := t.TempDir()
			writeRawPolicy(t, h, body)
			if p, ok, err := LoadPolicy(h); err == nil {
				t.Errorf("%s: LoadPolicy succeeded (%+v, ok=%v), want error", name, p, ok)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func TestPolicyNoGemini3FlashLeak(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-medium", DisplayName: "Gemini 4 Carbon (Medium)", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
		{ID: "gemini-3.8-flash-high", DisplayName: "Gemini 3.8 Flash (High)", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
		{ID: "gemini-3.1-pro-low", DisplayName: "Gemini 3.1 Pro (Low)", Family: "gemini", Tier: "pro", Effort: "low", Status: "active"},
		{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "claude-sonnet-5-5-high", DisplayName: "Claude Sonnet 5.5 (High)", Family: "anthropic", Tier: "flash", Effort: "high", Status: "active"},
		{ID: "gemini-pro-orchestrator-neon", DisplayName: "Orchestrator (Neon)", Family: "gemini", Tier: "pro", Effort: "orchestrator", InteractiveOnly: true, Status: "active"},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	healthyPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}
	strictGem4Pol := Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-1*", "gemini-2*", "gemini-3*"},
		AllowedModels:    []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
		RolePreferences: map[string]RolePreference{
			"reviewer": {Subfamily: "neon", Effort: "high"},
		},
	}

	// 1. Even when caller passes legacy tier="flash" and cross_subfamily skips preferred subfamily "neon",
	//    reviewer picks an allowed Gemini 4 non-neon peer — NEVER gemini-3.8-flash-medium or Claude.
	for _, legacyTier := range []string{"", "pro", "flash"} {
		pick, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "reviewer", legacyTier, PickRequest{
			CallerModel: "gemini-4-neon-xhigh",
			Policy:      &strictGem4Pol,
		})
		if err != nil {
			t.Fatalf("tier=%q strictGem4Pol pick failed: %v", legacyTier, err)
		}
		if !strings.HasPrefix(pick.Model, "gemini-4-") || strings.Contains(pick.Model, "neon") {
			t.Fatalf("tier=%q leaked model %q (sub=%q), want non-neon gemini-4-*", legacyTier, pick.Model, pick.Subfamily)
		}
	}

	// 2. Under failover_policy="warn" with Gemini exhausted, disabled_models & allowed_models are NEVER bypassed.
	warnGem4Pol := strictGem4Pol
	warnGem4Pol.FailoverPolicy = "warn"
	gemZero := []Pool{
		{Name: "Gemini Models", Five: 0, Week: 0},
		{Name: "Claude and GPT models", Five: 90, Week: 90},
	}
	if pick, err := PickFromEntriesWithPolicy(entries, nil, gemZero, "reviewer", "flash", PickRequest{
		CallerModel: "gemini-4-neon-xhigh",
		Policy:      &warnGem4Pol,
	}); err == nil || (!errors.Is(err, ErrAllPoolsExhausted) && !errors.Is(err, ErrPolicyBlocked)) {
		t.Fatalf("warn with exhausted gemini and gemini-4-* allowlist: got (%+v, %v), want fail-closed error", pick, err)
	}

	// 3. Even when all Gemini 4 models are absent and failover_policy="warn", gemini-3.8-flash-medium is NEVER picked.
	onlyLegacyEntries := []CatalogEntry{
		{ID: "gemini-3.8-flash-medium", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
		{ID: "gemini-3.1-pro-low", Family: "gemini", Tier: "pro", Effort: "low", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-pro-orchestrator-neon", Family: "gemini", Tier: "pro", Effort: "orchestrator", InteractiveOnly: true, Status: "active"},
	}
	if pick, err := PickFromEntriesWithPolicy(onlyLegacyEntries, nil, healthyPools, "reviewer", "flash", PickRequest{
		CallerModel: "gemini-4-neon-xhigh",
		Policy:      &warnGem4Pol,
	}); err == nil {
		t.Fatalf("warn on only-blocked catalog picked %+v, want fail-closed error", pick)
	}

	// 4. Without disabled_models/allowed_models, dropping e.Tier==ctx.tier prevents leaking gemini-3.8-flash-medium
	//    when legacy tier="flash" is passed on a mixed Gemini 4 + Gemini 3.8 catalog.
	noAnthOnly := DefaultPolicy()
	noAnthOnly.DisabledFamilies = []string{"anthropic"}
	noAnthOnly.DiversityMode = "cross_subfamily"
	noAnthOnly.RolePreferences = map[string]RolePreference{"reviewer": {Subfamily: "neon", Effort: "high"}}
	pickNoTierFilter, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "reviewer", "flash", PickRequest{
		CallerModel: "gemini-4-neon-xhigh",
		Policy:      &noAnthOnly,
	})
	if err != nil {
		t.Fatalf("noAnthOnly reviewer pick failed: %v", err)
	}
	if !strings.HasPrefix(pickNoTierFilter.Model, "gemini-4-") {
		t.Fatalf("tier=flash leaked %q instead of Gemini 4 peer", pickNoTierFilter.Model)
	}
}

func TestRoleOnlyPicksAndFallbackOrder(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-neon-medium", DisplayName: "Gemini 4 Neon (Medium)", Family: "gemini", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active",
			Evidence: ModelEvidence{DecayedRuns: 20, DecayedSuccesses: 20}},
		{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	healthyPools := []Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}

	// 1. StandardRoles has 10 roles and BuildCatalog populates exactly 10 plain-role keys in Catalog.Picks (zero "role:tier" keys).
	if len(StandardRoles) != 10 {
		t.Fatalf("len(StandardRoles) = %d, want 10", len(StandardRoles))
	}
	cat := BuildCatalog(time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), entries, nil, nil)
	if len(cat.Picks) != 10 {
		t.Fatalf("len(cat.Picks) = %d, want 10 plain-role keys: %v", len(cat.Picks), cat.Picks)
	}
	for _, role := range StandardRoles {
		if p, ok := cat.Picks[role]; !ok || p.Model == "" {
			t.Errorf("cat.Picks missing plain role %q: %+v", role, p)
		}
	}
	for k := range cat.Picks {
		if strings.Contains(k, ":") {
			t.Errorf("cat.Picks still contains legacy role:tier key %q", k)
		}
	}

	// 2. LoadCatalog strips legacy "role:tier" keys cleanly on load while keeping plain-role picks.
	home := t.TempDir()
	catPath := CatalogPath(home)
	if err := os.MkdirAll(filepath.Dir(catPath), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyJSON := `{"entries":[{"id":"gemini-4-carbon-high","family":"gemini","tier":"pro","effort":"high","status":"active"}],"picks":{"builder:pro":{"role":"builder","tier":"pro","model":"gemini-4-carbon-high"},"builder":{"role":"builder","model":"gemini-4-carbon-high"}}}`
	if err := os.WriteFile(catPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, ok, err := LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog legacy picks: ok=%v err=%v", ok, err)
	}
	if _, hasLegacy := loaded.Picks["builder:pro"]; hasLegacy {
		t.Errorf("LoadCatalog retained legacy builder:pro key: %+v", loaded.Picks)
	}
	if loaded.Picks["builder"].Model != "gemini-4-carbon-high" {
		t.Errorf("LoadCatalog dropped plain builder pick: %+v", loaded.Picks)
	}

	// 3. Priority 1: concrete Model pin wins over higher-evidence peer (carbon 20/20).
	pol := Policy{
		DisabledFamilies: []string{"anthropic"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
		RolePreferences: map[string]RolePreference{
			"planner": {
				Model:          "gemini-4-neon-xhigh",
				FallbackModels: []string{"gemini-4-hydrogen-high", "gemini-4-carbon-high"},
				Subfamily:      "carbon",
				Effort:         "high",
			},
			"reviewer": {
				Model:          "gemini-4-neon-xhigh",
				FallbackModels: []string{"gemini-4-hydrogen-high", "gemini-4-carbon-high"},
				Subfamily:      "carbon",
				Effort:         "high",
			},
		},
	}
	pExact, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "planner", "", PickRequest{Policy: &pol})
	if err != nil || pExact.Model != "gemini-4-neon-xhigh" {
		t.Fatalf("priority 1 exact Model = (%+v, %v), want gemini-4-neon-xhigh", pExact, err)
	}

	// 4. Same-stem effort shedding: soft (<40%) sheds neon-xhigh -> neon-high; hard (<20%) sheds -> neon-medium.
	softPools := []Pool{{Name: "Gemini Models", Five: 35, Week: 80}}
	pSoft, err := PickFromEntriesWithPolicy(entries, nil, softPools, "planner", "", PickRequest{Policy: &pol})
	if err != nil || pSoft.Model != "gemini-4-neon-high" || pSoft.ShedTier != "soft" {
		t.Fatalf("same-stem soft shed = (%+v, %v), want gemini-4-neon-high shed=soft", pSoft, err)
	}
	hardPools := []Pool{{Name: "Gemini Models", Five: 15, Week: 80}}
	pHard, err := PickFromEntriesWithPolicy(entries, nil, hardPools, "planner", "", PickRequest{Policy: &pol})
	if err != nil || pHard.Model != "gemini-4-neon-medium" || pHard.ShedTier != "hard" {
		t.Fatalf("same-stem hard shed = (%+v, %v), want gemini-4-neon-medium shed=hard", pHard, err)
	}

	// Same-stem shedding NEVER selects a policy-blocked shed target.
	polBlockHigh := pol
	polBlockHigh.DisabledModels = []string{"gemini-4-neon-high"}
	pBlockedShed, err := PickFromEntriesWithPolicy(entries, nil, softPools, "planner", "", PickRequest{Policy: &polBlockHigh})
	if err != nil || pBlockedShed.Model == "gemini-4-neon-high" || pBlockedShed.Model != "gemini-4-neon-medium" {
		t.Fatalf("same-stem shed with neon-high disabled = (%+v, %v), want gemini-4-neon-medium", pBlockedShed, err)
	}

	// 5. Priority 2: FallbackModels in declared order when Model is diversity-incompatible or absent.
	pDivFB, err := PickFromEntriesWithPolicy(entries, nil, healthyPools, "reviewer", "", PickRequest{
		CallerModel: "gemini-4-neon-xhigh",
		Policy:      &pol,
	})
	if err != nil || pDivFB.Model != "gemini-4-hydrogen-high" || pDivFB.DiversitySatisfied != "cross_subfamily" {
		t.Fatalf("priority 2 diversity FallbackModels[0] = (%+v, %v), want gemini-4-hydrogen-high (declared before higher-evidence carbon)", pDivFB, err)
	}
	noNeon := filterEntries(entries, func(e CatalogEntry) bool { return !strings.Contains(e.ID, "neon") })
	pGoneFB, err := PickFromEntriesWithPolicy(noNeon, nil, healthyPools, "planner", "", PickRequest{Policy: &pol})
	if err != nil || pGoneFB.Model != "gemini-4-hydrogen-high" || pGoneFB.FallbackReason == "" {
		t.Fatalf("priority 2 absent-Model FallbackModels[0] = (%+v, %v), want gemini-4-hydrogen-high with FallbackReason", pGoneFB, err)
	}

	// 6. Priority 3 -> 4: when Model and all FallbackModels are unavailable, fall through to Subfamily/Effort -> score.
	onlyCarbon := filterEntries(entries, func(e CatalogEntry) bool { return strings.Contains(e.ID, "carbon") })
	polSubFallthrough := pol
	polSubFallthrough.RolePreferences = map[string]RolePreference{
		"planner": {
			Model:          "gemini-4-neon-xhigh",
			FallbackModels: []string{"gemini-4-hydrogen-high"},
			Subfamily:      "carbon",
			Effort:         "high",
		},
	}
	pSub, err := PickFromEntriesWithPolicy(onlyCarbon, nil, healthyPools, "planner", "", PickRequest{Policy: &polSubFallthrough})
	if err != nil || pSub.Model != "gemini-4-carbon-high" {
		t.Fatalf("priority 3 subfamily/effort fallthrough = (%+v, %v), want gemini-4-carbon-high", pSub, err)
	}
	if strings.Contains(pSub.Reason, "unavailable") || strings.Contains(pSub.Reason, "pinned") {
		t.Errorf("pin-miss text leaked into RolePick.Reason: %q", pSub.Reason)
	}
	if pSub.FallbackReason == "" {
		t.Errorf("expected pin-miss detail in FallbackReason, got empty")
	}

	// 7. Standard role pin-miss fallthrough to score bucket must not duplicate pin-miss clauses or pollute Reason.
	polScoreFallthrough := pol
	polScoreFallthrough.RolePreferences = map[string]RolePreference{
		"planner": {
			Model:          "gemini-4-neon-xhigh",
			FallbackModels: []string{"gemini-4-hydrogen-high"},
		},
	}
	pScore, err := PickFromEntriesWithPolicy(onlyCarbon, nil, healthyPools, "planner", "", PickRequest{Policy: &polScoreFallthrough})
	if err != nil || pScore.Model != "gemini-4-carbon-high" {
		t.Fatalf("priority 4 score fallthrough = (%+v, %v), want gemini-4-carbon-high", pScore, err)
	}
	if strings.Contains(pScore.Reason, "unavailable") || strings.Contains(pScore.Reason, "pinned") {
		t.Errorf("pin-miss text polluted RolePick.Reason: %q", pScore.Reason)
	}
	parts := strings.Split(pScore.FallbackReason, "; ")
	seenPart := map[string]bool{}
	for _, part := range parts {
		if seenPart[part] {
			t.Errorf("duplicate clause %q in FallbackReason: %q", part, pScore.FallbackReason)
		}
		seenPart[part] = true
	}
	if got := policyJoinFallback("a; b", "b; c; a"); got != "a; b; c" {
		t.Errorf("policyJoinFallback dedup = %q, want %q", got, "a; b; c")
	}
}

func TestCheckPolicyForHomeCatalogErrorsAndModelIDRe(t *testing.T) {
	t.Parallel()

	// 1. Missing catalog: valid concrete ID and models/-prefixed ID succeed;
	// unresolved DisplayName and non-ModelIDRe strings fail closed with rule=invalid_model.
	noCatHome := t.TempDir()
	pol := DefaultPolicy()
	pol.DisabledModels = []string{"gemini-3*"}
	if err := SavePolicy(noCatHome, pol); err != nil {
		t.Fatal(err)
	}
	for _, okID := range []string{"gemini-4-neon-high", "models/Gemini-4-Neon-High"} {
		dec, err := CheckPolicyForHome(noCatHome, okID, ModeHeadless)
		if err != nil || !dec.Allowed || dec.Model != "gemini-4-neon-high" {
			t.Errorf("CheckPolicyForHome(no-cat, %q) = (%+v, %v), want allowed gemini-4-neon-high", okID, dec, err)
		}
	}
	for _, badID := range []string{
		"Gemini 3.8 Flash (Medium)",
		"--flag-like",
		"gemini 4 neon",
		strings.Repeat("a", 65),
	} {
		dec, err := CheckPolicyForHome(noCatHome, badID, ModeHeadless)
		if err != nil || dec.Allowed || dec.Rule != "invalid_model" {
			t.Errorf("CheckPolicyForHome(no-cat, %q) = (%+v, %v), want denied rule=invalid_model err=nil", badID, dec, err)
		}
	}
	// Control chars and tier aliases keep their specific EvaluateModel rules.
	if dec, err := CheckPolicyForHome(noCatHome, "\x1b[31mevil", ModeHeadless); err != nil || dec.Allowed || dec.Rule != "empty" || dec.Model != "" {
		t.Errorf("CheckPolicyForHome(control) = (%+v, %v), want rule=empty Model=\"\"", dec, err)
	}
	if dec, err := CheckPolicyForHome(noCatHome, "pro", ModeHeadless); err != nil || dec.Allowed || dec.Rule != "tier_alias" {
		t.Errorf("CheckPolicyForHome(pro) = (%+v, %v), want rule=tier_alias", dec, err)
	}

	// 2. Present valid catalog: DisplayName resolves to concrete ID before ModelIDRe & EvaluateModel.
	catHome := t.TempDir()
	if err := SavePolicy(catHome, pol); err != nil {
		t.Fatal(err)
	}
	if err := SaveCatalog(catHome, Catalog{
		UpdatedAt: "2026-12-16T00:00:00Z",
		Entries: []CatalogEntry{
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Status: "active"},
			{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)", Family: "gemini", Status: "active"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if dec, err := CheckPolicyForHome(catHome, "Gemini 4 Neon (High)", ModeHeadless); err != nil || !dec.Allowed || dec.Model != "gemini-4-neon-high" {
		t.Errorf("CheckPolicyForHome(valid-cat allowed display) = (%+v, %v), want allowed gemini-4-neon-high", dec, err)
	}
	if dec, err := CheckPolicyForHome(catHome, "Gemini 3.8 Flash (Medium)", ModeHeadless); err != nil || dec.Allowed || dec.Rule != "disabled_model" {
		t.Errorf("CheckPolicyForHome(valid-cat blocked display) = (%+v, %v), want denied disabled_model", dec, err)
	}

	// 3. Corrupt models.json fails closed with a non-nil error.
	corruptHome := t.TempDir()
	if err := SavePolicy(corruptHome, pol); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CatalogPath(corruptHome), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dec, err := CheckPolicyForHome(corruptHome, "gemini-4-neon-high", ModeHeadless); err == nil {
		t.Errorf("CheckPolicyForHome(corrupt models.json) = (%+v, nil), want non-nil fail-closed error", dec)
	}

	// 4. Symlink models.json fails closed with a non-nil error.
	symHome := t.TempDir()
	if err := SavePolicy(symHome, pol); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(target, []byte(`{"entries":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, CatalogPath(symHome)); err != nil {
		t.Fatal(err)
	}
	if dec, err := CheckPolicyForHome(symHome, "gemini-4-neon-high", ModeHeadless); err == nil {
		t.Errorf("CheckPolicyForHome(symlink models.json) = (%+v, nil), want non-nil fail-closed error", dec)
	}
}

func TestPolicyRankFeed(t *testing.T) {
	t.Parallel()
	testPolicyRankFeedPersistAndFormat(t)
	testPolicyRankFeedStrictValidation(t)
	testPolicyRankFeedMutations(t)
	testPolicyRankFeedCLIFlags(t)
}

func testPolicyRankFeedPersistAndFormat(t *testing.T) {
	t.Helper()
	if DefaultPolicy().RankFeedDisabled() || (Policy{RankFeed: ""}).RankFeedDisabled() ||
		(Policy{RankFeed: " AUTO "}).RankFeedDisabled() {
		t.Fatalf("default/empty/auto RankFeedDisabled() = true, want false")
	}
	if !(Policy{RankFeed: "off"}).RankFeedDisabled() || !(Policy{RankFeed: "  OFF  "}).RankFeedDisabled() {
		t.Fatalf("off RankFeedDisabled() = false, want true")
	}
	for _, tc := range []struct {
		name, in, wantStored, wantText string
		wantDisabled                   bool
	}{
		{"default_empty", "", "", "rank_feed:         auto", false},
		{"auto_upper", "  AUTO  ", "auto", "rank_feed:         auto", false},
		{"off_mixed", " Off ", "off", "rank_feed:         off", true},
	} {
		t.Run("persist_"+tc.name, func(t *testing.T) {
			home := t.TempDir()
			pol := DefaultPolicy()
			pol.RankFeed = tc.in
			if err := SavePolicy(home, pol); err != nil {
				t.Fatalf("SavePolicy(%q): %v", tc.in, err)
			}
			got, ok, err := LoadPolicy(home)
			if err != nil || !ok || got.RankFeed != tc.wantStored || got.RankFeedDisabled() != tc.wantDisabled {
				t.Fatalf("LoadPolicy(%q) = (%+v, %v, %v)", tc.in, got, ok, err)
			}
			if txt := FormatPolicyText(got, true, PolicyPath(home)); !strings.Contains(txt, tc.wantText) {
				t.Errorf("FormatPolicyText missing %q:\n%s", tc.wantText, txt)
			}
		})
	}
}

func testPolicyRankFeedStrictValidation(t *testing.T) {
	t.Helper()
	badPayloads := map[string]string{
		"invalid_value": `{"rank_feed":"on"}`,
		"invalid_true":  `{"rank_feed":"true"}`,
		"null_value":    `{"rank_feed":null}`,
		"bool_value":    `{"rank_feed":false}`,
		"int_value":     `{"rank_feed":0}`,
		"array_value":   `{"rank_feed":["off"]}`,
		"object_value":  `{"rank_feed":{"mode":"off"}}`,
		"duplicate_key": `{"rank_feed":"auto","rank_feed":"off"}`,
	}
	for name, body := range badPayloads {
		t.Run("reject_json_"+name, func(t *testing.T) {
			home := t.TempDir()
			writeRawPolicy(t, home, body)
			if got, ok, err := LoadPolicy(home); err == nil {
				t.Errorf("%s: LoadPolicy succeeded (%+v, ok=%v), want error", name, got, ok)
			}
		})
	}
	if _, err := ValidateAndNormalizePolicy(Policy{
		FailoverPolicy: "strict", DiversityMode: "cross_family", RankFeed: "disabled",
	}); err == nil {
		t.Errorf("ValidateAndNormalizePolicy accepted invalid rank_feed, want error")
	}
}

func testPolicyRankFeedMutations(t *testing.T) {
	t.Helper()
	mutOff := BuildPolicyMutation(PolicySetFlags{RankFeed: "OFF"}, map[string]bool{"rank-feed": true})
	polOff, err := ApplyPolicyMutations(DefaultPolicy(), mutOff)
	if err != nil || polOff.RankFeed != "off" || !polOff.RankFeedDisabled() {
		t.Fatalf("ApplyPolicyMutations(OFF) = (%+v, %v), want rank_feed=off", polOff, err)
	}
	polPreserved, err := ApplyPolicyMutations(polOff, PolicyMutation{FailoverPolicy: "warn"})
	if err != nil || polPreserved.RankFeed != "off" || !polPreserved.RankFeedDisabled() {
		t.Fatalf("ApplyPolicyMutations(unrelated) clobbered rank_feed: (%+v, %v)", polPreserved, err)
	}
	polAuto, err := ApplyPolicyMutations(polOff, PolicyMutation{RankFeed: " auto "})
	if err != nil || polAuto.RankFeed != "auto" || polAuto.RankFeedDisabled() {
		t.Fatalf("ApplyPolicyMutations(auto) = (%+v, %v), want rank_feed=auto", polAuto, err)
	}
	for _, bad := range []string{"   ", "on", "yes", "manual"} {
		if got, err := ApplyPolicyMutations(DefaultPolicy(), PolicyMutation{RankFeed: bad}); err == nil {
			t.Errorf("ApplyPolicyMutations(RankFeed=%q) succeeded (%+v), want error", bad, got)
		}
	}
}

type policyFlagCheckCase struct {
	name string
	chk  ModelsCLIFlagCheck
}

func testPolicyRankFeedCLIFlags(t *testing.T) {
	t.Helper()
	for _, tc := range policyRankFeedValidFlagCases() {
		t.Run("flags_ok_"+tc.name, func(t *testing.T) {
			if err := ValidateModelsCLIFlags(tc.chk, nil); err != nil {
				t.Errorf("ValidateModelsCLIFlags(%s) unexpected error: %v", tc.name, err)
			}
		})
	}
	for _, tc := range policyRankFeedInvalidFlagCases() {
		t.Run("flags_reject_"+tc.name, func(t *testing.T) {
			if err := ValidateModelsCLIFlags(tc.chk, nil); err == nil {
				t.Errorf("ValidateModelsCLIFlags(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func policyRankFeedValidFlagCases() []policyFlagCheckCase {
	return []policyFlagCheckCase{
		{"set_rank_feed_off", ModelsCLIFlagCheck{PolicySub: "set", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "off"}},
		{"set_rank_feed_auto", ModelsCLIFlagCheck{PolicySub: "set", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: " AUTO "}},
		{"models_offline", ModelsCLIFlagCheck{SetFlags: map[string]bool{"offline": true}, Offline: true}},
		{"models_offline_refresh_json", ModelsCLIFlagCheck{SetFlags: map[string]bool{"offline": true, "refresh": true, "json": true}, Offline: true}},
		{"models_offline_explain", ModelsCLIFlagCheck{SetFlags: map[string]bool{"offline": true, "explain": true}, Explain: "gemini-4-neon-high", Offline: true}},
		{"models_offline_pick", ModelsCLIFlagCheck{SetFlags: map[string]bool{"offline": true, "pick": true}, Pick: "builder", Offline: true}},
		{"models_offline_bench", ModelsCLIFlagCheck{SetFlags: map[string]bool{"offline": true, "bench": true}, Bench: true, Max: 3, Runs: 1, Offline: true}},
	}
}

func policyRankFeedInvalidFlagCases() []policyFlagCheckCase {
	return []policyFlagCheckCase{
		{"top_level_rank_feed", ModelsCLIFlagCheck{SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "off"}},
		{"policy_show_rank_feed", ModelsCLIFlagCheck{PolicySub: "show", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "off"}},
		{"policy_reset_rank_feed", ModelsCLIFlagCheck{PolicySub: "reset", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "off"}},
		{"policy_suggest_rank_feed", ModelsCLIFlagCheck{PolicySub: "suggest", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "off"}},
		{"policy_check_rank_feed", ModelsCLIFlagCheck{PolicySub: "check", CheckTarget: "gemini-4-neon-high", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "off"}},
		{"policy_set_rank_feed_empty", ModelsCLIFlagCheck{PolicySub: "set", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: ""}},
		{"policy_set_rank_feed_spaces", ModelsCLIFlagCheck{PolicySub: "set", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "   "}},
		{"policy_set_rank_feed_invalid", ModelsCLIFlagCheck{PolicySub: "set", SetFlags: map[string]bool{"rank-feed": true}, RankFeed: "enabled"}},
		{"policy_show_offline_flag", ModelsCLIFlagCheck{PolicySub: "show", SetFlags: map[string]bool{"offline": true}, Offline: true}},
		{"policy_show_offline_bool_only", ModelsCLIFlagCheck{PolicySub: "show", Offline: true}},
		{"policy_set_offline", ModelsCLIFlagCheck{PolicySub: "set", SetFlags: map[string]bool{"rank-feed": true, "offline": true}, RankFeed: "off", Offline: true}},
		{"policy_reset_offline", ModelsCLIFlagCheck{PolicySub: "reset", SetFlags: map[string]bool{"offline": true}, Offline: true}},
		{"policy_suggest_offline", ModelsCLIFlagCheck{PolicySub: "suggest", SetFlags: map[string]bool{"offline": true}, Offline: true}},
		{"policy_check_offline", ModelsCLIFlagCheck{PolicySub: "check", CheckTarget: "gemini-4-neon-high", SetFlags: map[string]bool{"offline": true}, Offline: true}},
	}
}

func TestPolicyExcludesRankModels(t *testing.T) {
	t.Parallel()
	pol, entries, pools, evMap := policyExcludesRankFixture()
	for _, id := range []string{"gemini-1.5-pro-high", "gemini-2.5-pro-high", "gemini-3.8-flash-high", "claude-opus-5-5-high", "claude-sonnet-5-5-high"} {
		if dec := pol.EvaluateModel(id, ModeHeadless); dec.Allowed {
			t.Errorf("EvaluateModel(%q) allowed, want blocked", id)
		}
	}
	for _, id := range []string{"gemini-4-carbon-high", "gemini-4-hydrogen-high"} {
		if dec := pol.EvaluateModel(id, ModeHeadless); !dec.Allowed {
			t.Errorf("EvaluateModel(%q) blocked (%+v), want allowed", id, dec)
		}
	}
	// Sanity check: without policy restrictions, a high-evidence blocked model wins ranking.
	unrestricted := DefaultPolicy()
	if rawPick, err := PickFromEntriesWithPolicy(entries, nil, pools, "builder", "", PickRequest{Policy: &unrestricted}); err != nil {
		t.Fatalf("unrestricted pick failed: %v", err)
	} else if pol.EvaluateModel(rawPick.Model, ModeHeadless).Allowed {
		t.Fatalf("expected high-evidence blocked model to outrank weak allowed models, got %q", rawPick.Model)
	}
	assertPolicyExcludesBlockedPicks(t, pol, entries, pools, evMap)
}

func policyExcludesRankFixture() (Policy, []CatalogEntry, []Pool, map[string]ModelEvidence) {
	pol := Policy{
		DisabledFamilies: []string{"anthropic"},
		DisabledModels:   []string{"gemini-1*", "gemini-2*", "gemini-3*"},
		FailoverPolicy:   "strict",
		DiversityMode:    "cross_subfamily",
		RankFeed:         "auto",
		QuotaShedding:    QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}
	strongEv := ModelEvidence{
		WorkRuns: 30, WorkPass: 30, EvalRuns: 20, EvalPass: 20, JudgeRuns: 20, JudgePass: 20,
		DecayedRuns: 50, DecayedSuccesses: 50,
		BuilderEvidence: RoleEvidence{Runs: 20, Pass: 20, DecayedRuns: 20, DecayedSuccesses: 20},
		JudgeEvidence:   RoleEvidence{Runs: 20, Pass: 20, DecayedRuns: 20, DecayedSuccesses: 20},
	}
	weakEv := ModelEvidence{DecayedRuns: 2, DecayedSuccesses: 1}
	entries := []CatalogEntry{
		{ID: "gemini-1.5-pro-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: strongEv},
		{ID: "gemini-2.5-pro-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: strongEv},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active", Evidence: strongEv},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active", Evidence: strongEv},
		{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: weakEv},
		{ID: "gemini-4-hydrogen-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active", Evidence: weakEv},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	pools := []Pool{{Name: "Gemini Models", Five: 80, Week: 80}, {Name: "Claude and GPT models", Five: 95, Week: 95}}
	evMap := map[string]ModelEvidence{
		"gemini-1.5-pro-high": strongEv, "gemini-2.5-pro-high": strongEv,
		"gemini-3.8-flash-high": strongEv, "claude-opus-5-5-high": strongEv,
		"gemini-4-carbon-high": weakEv, "gemini-4-hydrogen-high": weakEv,
	}
	return pol, entries, pools, evMap
}

func assertPolicyExcludesBlockedPicks(t *testing.T, pol Policy, entries []CatalogEntry, pools []Pool, evMap map[string]ModelEvidence) {
	t.Helper()
	warnPol := pol
	warnPol.FailoverPolicy = "warn"
	for _, p := range []*Policy{&pol, &warnPol} {
		for _, role := range []string{"builder", "planner", "reviewer", "mechanical", "judge"} {
			pick, err := PickFromEntriesWithPolicy(entries, nil, pools, role, "", PickRequest{Policy: p})
			if err != nil {
				t.Fatalf("failover=%s role=%s pick failed: %v", p.FailoverPolicy, role, err)
			}
			if dec := p.EvaluateModel(pick.Model, ModeHeadless); !dec.Allowed {
				t.Errorf("failover=%s role=%s picked blocked model %q (%s)", p.FailoverPolicy, role, pick.Model, dec.Rule)
			}
		}
	}
	rebuilt := RebuildCatalogWithEvidenceAndPolicy(
		time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
		Catalog{Entries: entries, Pools: pools}, evMap, &pol,
	)
	for role, pick := range rebuilt.Picks {
		if dec := pol.EvaluateModel(pick.Model, ModeHeadless); !dec.Allowed {
			t.Errorf("RebuildCatalogWithEvidenceAndPolicy role=%s picked blocked model %q (%s)", role, pick.Model, dec.Rule)
		}
	}
	if pick, err := PickFromEntriesWithPolicy(entries[:4], nil, pools, "builder", "", PickRequest{Policy: &pol}); err == nil {
		t.Errorf("only-blocked catalog failover=strict picked %+v, want fail-closed error", pick)
	}
	for _, p := range []*Policy{&pol, &warnPol} {
		if pick, err := PickFromEntriesWithPolicy(entries[:3], nil, pools, "builder", "", PickRequest{Policy: p}); err == nil {
			t.Errorf("only-disabled-models catalog failover=%s picked %+v, want fail-closed error", p.FailoverPolicy, pick)
		}
	}
}

func TestCrossFamilyFallbackPrefersCrossSubfamily(t *testing.T) {
	t.Parallel()
	mk := func(ids ...string) []CatalogEntry {
		out := make([]CatalogEntry, 0, len(ids))
		for _, id := range ids {
			e := CatalogEntry{ID: id, Status: "active"}
			ApplyModelProfile(&e)
			out = append(out, e)
		}
		return out
	}

	pol := DefaultPolicy()
	pol.DiversityMode = "cross_family"

	t.Run("low Anthropic quota falls back to non-caller Gemini subfamily", func(t *testing.T) {
		t.Parallel()
		entries := mk("gemini-4-neon-xhigh", "gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high", "claude-opus-5-5-high")
		pools := []Pool{
			{Name: "Gemini Models", Five: 85, Week: 85},
			{Name: "Claude and GPT models", Five: 15, Week: 10},
		}
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "judge", "", PickRequest{
			Policy:       &pol,
			CallerFamily: "gemini",
			CallerModel:  "gemini-4-neon-high",
		})
		if err != nil {
			t.Fatalf("pick failed: %v", err)
		}
		if pick.Family != "gemini" || pick.Subfamily == "neon" || pick.DiversitySatisfied != "cross_subfamily" {
			t.Fatalf("low-Anthropic fallback = %+v, want non-neon Gemini cross_subfamily", pick)
		}
	})

	t.Run("no active Anthropic model falls back to non-caller Gemini subfamily", func(t *testing.T) {
		t.Parallel()
		entries := mk("gemini-4-neon-xhigh", "gemini-4-neon-high", "gemini-4-carbon-high")
		pools := []Pool{{Name: "Gemini Models", Five: 85, Week: 85}}
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "reviewer", "", PickRequest{
			Policy:       &pol,
			CallerFamily: "gemini",
			CallerModel:  "gemini-4-neon-high",
		})
		if err != nil {
			t.Fatalf("pick failed: %v", err)
		}
		if pick.Family != "gemini" || pick.Subfamily == "neon" || pick.DiversitySatisfied != "cross_subfamily" {
			t.Fatalf("no-Anthropic fallback = %+v, want non-neon Gemini cross_subfamily", pick)
		}
	})

	t.Run("low Gemini quota with Anthropic caller falls back to non-caller Anthropic subfamily", func(t *testing.T) {
		t.Parallel()
		entries := mk("gemini-4-neon-high", "claude-opus-5-5-high", "claude-sonnet-5-5-high")
		pools := []Pool{
			{Name: "Gemini Models", Five: 5, Week: 5},
			{Name: "Claude and GPT models", Five: 90, Week: 90},
		}
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "judge", "", PickRequest{
			Policy:       &pol,
			CallerFamily: "anthropic",
			CallerModel:  "claude-opus-5-5-high",
		})
		if err != nil {
			t.Fatalf("pick failed: %v", err)
		}
		if pick.Family != "anthropic" || pick.Subfamily == "opus" || pick.DiversitySatisfied != "cross_subfamily" {
			t.Fatalf("low-Gemini fallback = %+v, want non-opus Anthropic cross_subfamily", pick)
		}
	})

	t.Run("no active Gemini model with Anthropic caller falls back to non-caller Anthropic subfamily", func(t *testing.T) {
		t.Parallel()
		entries := mk("claude-opus-5-5-high", "claude-sonnet-5-5-high")
		pools := []Pool{{Name: "Claude and GPT models", Five: 90, Week: 90}}
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "verifier", "", PickRequest{
			Policy:       &pol,
			CallerFamily: "anthropic",
			CallerModel:  "claude-opus-5-5-high",
		})
		if err != nil {
			t.Fatalf("pick failed: %v", err)
		}
		if pick.Family != "anthropic" || pick.Subfamily == "opus" || pick.DiversitySatisfied != "cross_subfamily" {
			t.Fatalf("no-Gemini fallback = %+v, want non-opus Anthropic cross_subfamily", pick)
		}
	})

	t.Run("single subfamily falls back cleanly to same_subfamily", func(t *testing.T) {
		t.Parallel()
		entries := mk("gemini-4-neon-high", "claude-opus-5-5-high")
		pools := []Pool{
			{Name: "Gemini Models", Five: 85, Week: 85},
			{Name: "Claude and GPT models", Five: 10, Week: 10},
		}
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "judge", "", PickRequest{
			Policy:       &pol,
			CallerFamily: "gemini",
			CallerModel:  "gemini-4-neon-high",
		})
		if err != nil {
			t.Fatalf("pick failed: %v", err)
		}
		if pick.Model != "gemini-4-neon-high" || pick.DiversitySatisfied != "same_subfamily" {
			t.Fatalf("single-subfamily fallback = %+v, want gemini-4-neon-high same_subfamily", pick)
		}
	})
}
