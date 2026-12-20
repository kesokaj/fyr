package models

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestModelCatalogRefreshAndRoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	listFile := filepath.Join(tmp, "models.txt")
	failFlag := filepath.Join(tmp, "fail")
	agyScript := filepath.Join(tmp, "agy")

	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  [ -e \"" + failFlag + "\" ] && { echo 'network down' >&2; exit 1; }\n" +
		"  cat \"" + listFile + "\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 0\n"
	if err := os.WriteFile(agyScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	waveDir := filepath.Join(home, harness.StateDir, "work", "2026-11-10-120000-1")
	if err := os.MkdirAll(waveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statusJSON := `{
		"stamp": "2026-11-10-120000-1",
		"workers": [
			{"name": "w1", "state": "PASS", "model": "claude-sonnet-5-5-high", "agy_s": 20},
			{"name": "w2", "state": "PASS", "model": "claude-sonnet-5-5-high", "agy_s": 30},
			{"name": "w3", "state": "PASS", "model": "claude-sonnet-5-5-high", "agy_s": 25},
			{"name": "w4", "state": "PASS", "model": "claude-sonnet-5-6-high", "agy_s": 15},
			{"name": "w5", "state": "FAIL", "model": "claude-sonnet-5-6-high", "agy_s": 20},
			{"name": "w6", "state": "FAIL", "model": "claude-sonnet-5-6-high", "agy_s": 25}
		]
	}`
	if err := os.WriteFile(filepath.Join(waveDir, "status.json"), []byte(statusJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	extra := map[string]ModelEvidence{
		"claude-sonnet-5-5-high": {EvalRuns: 3, EvalPass: 3},
		"claude-sonnet-5-6-high": {EvalRuns: 3, EvalPass: 1},
	}

	initialOut := "Fetching available models...\r\x1b[32mgemini-4-carbon-high\x1b[0m\tGemini 4 Carbon (High)\n" +
		"gemini-4-argon-high  Gemini 4 Argon (High)\n" +
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)\n" +
		"claude-opus-5-5-high    Claude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n" +
		"claude-sonnet-5-6-high\tClaude Sonnet 5.6 (High)\n" +
		"gpt-oss-120b-medium\tGPT-OSS 120B (Medium)\n"
	if err := os.WriteFile(listFile, []byte(initialOut), 0o600); err != nil {
		t.Fatal(err)
	}

	day1 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	cat1, err := refreshCatalogAt(ctx, home, agyScript, extra, day1)
	if err != nil {
		t.Fatalf("initial refresh: %v", err)
	}
	if len(cat1.Entries) != 7 {
		t.Fatalf("got %d entries, want 7: %+v", len(cat1.Entries), cat1.Entries)
	}
	for _, e := range cat1.Entries {
		if e.Status != "active" || e.FirstSeen != "2026-11-10" || e.LastSeen != "2026-11-10" {
			t.Errorf("initial entry %s: status=%q first=%q last=%q", e.ID, e.Status, e.FirstSeen, e.LastSeen)
		}
	}

	info, err := os.Stat(CatalogPath(home))
	if err != nil {
		t.Fatalf("stat models.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("models.json perm = %o, want 0600", perm)
	}

	if got := cat1.Picks["builder"].Model; got != "gemini-4-carbon-high" {
		t.Errorf("builder = %q, want gemini-4-carbon-high", got)
	}
	if got := cat1.Picks["judge"].Model; got != "claude-sonnet-5-5-high" {
		t.Errorf("judge (evidence override) = %q, want claude-sonnet-5-5-high", got)
	}
	if got := cat1.Picks["mechanical"].Model; got != "gemini-4-carbon-high" {
		t.Errorf("mechanical = %q, want gemini-4-carbon-high", got)
	}

	usageFn := func(ctx context.Context, agy string) (string, error) {
		return "Gemini\tWeekly Limit Remaining\t80%\tx\nGemini\tFive Hour Limit Remaining\t90%\tx\n" +
			"Claude\tWeekly Limit Remaining\t50%\tx\nClaude\tFive Hour Limit Remaining\t70%\tx\n", nil
	}
	roleHome := t.TempDir()
	jModel, jNote, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{Home: roleHome, AgyPath: agyScript, Role: "judge", Tier: "pro", PersistPools: true, UsageProbe: usageFn})
	if err != nil || jModel != "claude-sonnet-5-6-high" || !strings.Contains(jNote, "Anthropic") {
		t.Fatalf("ResolveRoleModelForHome judge healthy: m=%q note=%q err=%v", jModel, jNote, err)
	}

	usageFn = func(ctx context.Context, agy string) (string, error) {
		return "Claude\tWeekly Limit Remaining\t12%\tx\nClaude\tFive Hour Limit Remaining\t80%\tx\n", nil
	}
	fbModel, fbNote, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{Home: roleHome, AgyPath: agyScript, Role: "judge", Tier: "pro", PersistPools: true, UsageProbe: usageFn})
	if err != nil || fbModel != "gemini-4-carbon-high" || !strings.Contains(fbNote, "fallback to Gemini") {
		t.Fatalf("ResolveRoleModelForHome judge low quota: m=%q note=%q err=%v", fbModel, fbNote, err)
	}

	secondOut := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-4-carbon-medium\tGemini 4 Carbon (Medium)\n" +
		"gemini-4-argon-high\tGemini 4 Argon (High)\n" +
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)\n" +
		"gpt-oss-120b-medium\tGPT-OSS 120B (Medium)\n"
	if err := os.WriteFile(listFile, []byte(secondOut), 0o600); err != nil {
		t.Fatal(err)
	}
	listedNow := []string{"gemini-4-carbon-high", "gemini-4-carbon-medium", "gemini-4-argon-high", "gemini-3.8-flash-high", "gpt-oss-120b-medium"}

	day2 := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	cat2, err := refreshCatalogAt(ctx, home, agyScript, extra, day2)
	if err != nil {
		t.Fatalf("second refresh: %v", err)
	}

	statusByID := map[string]CatalogEntry{}
	for _, e := range cat2.Entries {
		statusByID[e.ID] = e
	}
	if e := statusByID["gemini-4-carbon-medium"]; e.Status != "new" || e.FirstSeen != "2026-11-11" {
		t.Errorf("added model: %+v, want status=new first_seen=2026-11-11", e)
	}
	if e := statusByID["claude-opus-5-5-high"]; e.Status != "gone" || e.FirstSeen != "2026-11-10" || e.LastSeen != "2026-11-10" {
		t.Errorf("removed model: %+v, want status=gone preserving 2026-11-10", e)
	}
	if e := statusByID["gemini-4-carbon-high"]; e.Status != "active" || e.FirstSeen != "2026-11-10" || e.LastSeen != "2026-11-11" {
		t.Errorf("kept model: %+v, want status=active first=2026-11-10 last=2026-11-11", e)
	}

	jp := cat2.Picks["judge"]
	if !slices.Contains(listedNow, jp.Model) {
		t.Errorf("judge picked unlisted model %q; listed=%v", jp.Model, listedNow)
	}
	if jp.FallbackReason == "" || !strings.Contains(jp.FallbackReason, "claude-sonnet-5-5-high") {
		t.Errorf("judge FallbackReason = %q, want mention of gone claude-sonnet-5-5-high", jp.FallbackReason)
	}

	usageFn = func(ctx context.Context, agy string) (string, error) {
		return "Claude\tWeekly Limit Remaining\t80%\tx\nClaude\tFive Hour Limit Remaining\t80%\tx\n", nil
	}
	for _, role := range []string{"builder", "judge", "reviewer", "verifier", "mechanical"} {
		gotID, _, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{Home: roleHome, AgyPath: agyScript, Role: role, Tier: "pro", PersistPools: true, UsageProbe: usageFn})
		if err != nil {
			t.Fatalf("ResolveRoleModelForHome(%s): %v", role, err)
		}
		if !slices.Contains(listedNow, gotID) {
			t.Errorf("ResolveRoleModelForHome(%s) returned unlisted ID %q (listed=%v)", role, gotID, listedNow)
		}
	}

	savedBefore, err := os.ReadFile(CatalogPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RefreshCatalog(ctx, home, agyScript, nil); err == nil {
		t.Fatal("RefreshCatalog succeeded when agy models failed; want error")
	}
	savedAfter, err := os.ReadFile(CatalogPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if string(savedAfter) != string(savedBefore) {
		t.Errorf("failed RefreshCatalog modified existing models.json")
	}
	var decoded Catalog
	if err := json.Unmarshal(savedAfter, &decoded); err != nil || len(decoded.Entries) != len(cat2.Entries) {
		t.Errorf("models.json corrupted after failed refresh: %v", err)
	}
}

func TestCatalogJoinsBareEvalEvidenceOntoHighestEffort(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	parsed := ParseModelsOutput(
		"gemini-4-argon-low\tGemini 4 Argon (Low)\n" +
			"gemini-4-argon-medium\tGemini 4 Argon (Medium)\n" +
			"gemini-4-argon-high\tGemini 4 Argon (High)\n" +
			"gpt-oss-120b-low\tGPT-OSS 120B (Low)\n" +
			"gpt-oss-120b-medium\tGPT-OSS 120B (Medium)\n" +
			"claude-opus-5-5-medium\tClaude Opus 5.5 (Medium)\n" +
			"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
			"claude-sonnet-4-6\tClaude Sonnet 4.6\n" +
			"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n" +
			"gemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)\n",
	)
	prev := &Catalog{
		Entries: []CatalogEntry{
			{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active", FirstSeen: "2026-11-10", LastSeen: "2026-11-10"},
		},
	}
	evidence := map[string]ModelEvidence{
		"gemini-4-argon":        {EvalRuns: 34, EvalPass: 31},
		"gpt-oss-120b":          {EvalRuns: 6, EvalPass: 5},
		"claude-opus-5-5-high":  {WorkRuns: 3, WorkPass: 3, WorkMeanSeconds: 42, EvalRuns: 2, EvalPass: 2},
		"claude-opus-5-5":       {EvalRuns: 5, EvalPass: 4},
		"claude-sonnet-4-6":     {EvalRuns: 8, EvalPass: 7},
		"claude-sonnet-5-5-low": {EvalRuns: 9, EvalPass: 9},
		"gemini-3.8-flash":      {EvalRuns: 7, EvalPass: 6},
	}

	cat := BuildCatalog(now, parsed, prev, evidence)
	byID := map[string]CatalogEntry{}
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}

	if got := byID["gemini-4-argon-high"].Evidence; got.EvalRuns != 34 || got.EvalPass != 31 {
		t.Errorf("gemini-4-argon-high evidence = %+v, want EvalRuns=34 EvalPass=31", got)
	}
	if got := byID["gemini-4-argon-medium"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("gemini-4-argon-medium evidence = %+v, want zero", got)
	}
	if got := byID["gemini-4-argon-low"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("gemini-4-argon-low evidence = %+v, want zero", got)
	}
	if got := byID["gpt-oss-120b-medium"].Evidence; got.EvalRuns != 6 || got.EvalPass != 5 {
		t.Errorf("gpt-oss-120b-medium evidence = %+v, want EvalRuns=6 EvalPass=5", got)
	}
	if got := byID["gpt-oss-120b-low"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("gpt-oss-120b-low evidence = %+v, want zero", got)
	}
	wantOpus := ModelEvidence{WorkRuns: 3, WorkPass: 3, WorkMeanSeconds: 42, EvalRuns: 7, EvalPass: 6}
	if got := byID["claude-opus-5-5-high"].Evidence; got != wantOpus {
		t.Errorf("claude-opus-5-5-high evidence = %+v, want %+v", got, wantOpus)
	}
	if got := byID["claude-opus-5-5-medium"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("claude-opus-5-5-medium evidence = %+v, want zero", got)
	}
	if got := byID["claude-sonnet-4-6"].Evidence; got.EvalRuns != 8 || got.EvalPass != 7 {
		t.Errorf("claude-sonnet-4-6 exact bare entry = %+v, want EvalRuns=8 EvalPass=7 (no double count)", got)
	}
	if got := byID["claude-sonnet-5-5-high"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("claude-sonnet-5-5-high evidence = %+v, want zero (suffixed -low must not join)", got)
	}
	if got := byID["gemini-3.8-flash-medium"].Evidence; got.EvalRuns != 7 || got.EvalPass != 6 {
		t.Errorf("gemini-3.8-flash-medium active fallback = %+v, want EvalRuns=7 EvalPass=6", got)
	}
	if got := byID["gemini-3.8-flash-high"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("gemini-3.8-flash-high gone entry = %+v, want zero", got)
	}
}

func TestCatalogEvalPassDoesNotMaskFailingWorkPass(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	parsed := ParseModelsOutput(
		"gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
			"gemini-4-carbon-medium\tGemini 4 Carbon (Medium)\n",
	)

	catUntestedPeer := BuildCatalog(now, parsed, nil, map[string]ModelEvidence{
		"gemini-4-carbon-high": {WorkRuns: 16, WorkPass: 7, WorkMeanSeconds: 90},
		"gemini-4-carbon":      {EvalRuns: 35, EvalPass: 31},
	})
	byID := map[string]CatalogEntry{}
	for _, e := range catUntestedPeer.Entries {
		byID[e.ID] = e
	}
	if got := byID["gemini-4-carbon-high"].Evidence; got.WorkRuns != 16 || got.WorkPass != 7 || got.EvalRuns != 35 || got.EvalPass != 31 {
		t.Fatalf("joined carbon-high evidence = %+v, want Work=7/16 Eval=31/35", got)
	}
	// Under conservative dampened UCB, an untested 0-run peer does not hijack a 74.5% (38/51) proven model.
	if got := catUntestedPeer.Picks["builder"].Model; got != "gemini-4-carbon-high" {
		t.Errorf("builder with conservative UCB = %q, want proven gemini-4-carbon-high", got)
	}

	catDecayedFailure := BuildCatalog(now, parsed, nil, map[string]ModelEvidence{
		"gemini-4-carbon-high":   {WorkRuns: 6, WorkPass: 1, DecayedRuns: 6.0, DecayedSuccesses: 1.0},
		"gemini-4-carbon-medium": {WorkRuns: 5, WorkPass: 4, DecayedRuns: 5.0, DecayedSuccesses: 4.0},
	})
	if got := catDecayedFailure.Picks["builder"].Model; got != "gemini-4-carbon-medium" {
		t.Errorf("builder against 4/5 decayed peer = %q, want gemini-4-carbon-medium", got)
	}

	catStrongHigh := BuildCatalog(now, parsed, nil, map[string]ModelEvidence{
		"gemini-4-carbon-high":   {DecayedRuns: 12.0, DecayedSuccesses: 11.5},
		"gemini-4-carbon-medium": {DecayedRuns: 6.0, DecayedSuccesses: 3.0},
	})
	if got := catStrongHigh.Picks["builder"].Model; got != "gemini-4-carbon-high" {
		t.Errorf("builder strong decayed high = %q, want gemini-4-carbon-high", got)
	}
}

func TestCatalogEvidenceEdgeCases(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	parsed := ParseModelsOutput(
		"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n" +
			"gemini-4-carbon-high\tGemini 4 Carbon (High)\n",
	)
	prev := &Catalog{
		Entries: []CatalogEntry{
			{ID: "claude-opus-5-4-low", Family: "anthropic", Tier: "pro", Effort: "low", Status: "active", FirstSeen: "2026-11-01", LastSeen: "2026-11-01"},
			{ID: "claude-opus-5-4-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active", FirstSeen: "2026-11-01", LastSeen: "2026-11-01"},
		},
	}
	cat := BuildCatalog(now, parsed, prev, map[string]ModelEvidence{
		"claude-sonnet-5.5":      {EvalRuns: 5, EvalPass: 5},
		"models/gemini-4-carbon": {EvalRuns: 6, EvalPass: 5},
		"claude-opus-5-4":        {EvalRuns: 4, EvalPass: 3},
		"unlisted-model":         {EvalRuns: 9, EvalPass: 9},
	})
	byID := map[string]CatalogEntry{}
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}
	if got := byID["claude-sonnet-5-5-high"].Evidence; got.EvalRuns != 5 || got.EvalPass != 5 {
		t.Errorf("dot-folded bare stem = %+v, want 5/5", got)
	}
	if got := byID["gemini-4-carbon-high"].Evidence; got.EvalRuns != 6 || got.EvalPass != 5 {
		t.Errorf("models/ prefixed bare stem = %+v, want 5/6", got)
	}
	if got := byID["claude-opus-5-4-high"].Evidence; got.EvalRuns != 4 || got.EvalPass != 3 {
		t.Errorf("gone highest-effort fallback = %+v, want 3/4", got)
	}
	if got := byID["claude-opus-5-4-low"].Evidence; got != (ModelEvidence{}) {
		t.Errorf("gone lower-effort = %+v, want zero", got)
	}
	if _, ok := byID["unlisted-model"]; ok {
		t.Errorf("unlisted bare key created a phantom catalog entry")
	}
}

func TestLoadCatalogHydratesLegacyModelProfiles(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := CatalogPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"entries":[{"id":"gemini-pro-orchestrator","display_name":"Gemini Pro (Orchestrator)","family":"gemini","tier":"pro","status":"active"},{"id":"gpt-oss-120b-medium","display_name":"GPT-OSS 120B (Medium, Retiring 2026-11-18)","family":"other","tier":"flash","status":"active"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, ok, err := LoadCatalog(home)
	if err != nil || !ok || len(cat.Entries) != 2 {
		t.Fatalf("LoadCatalog legacy: ok=%v len=%d err=%v", ok, len(cat.Entries), err)
	}
	if !cat.Entries[0].InteractiveOnly || cat.Entries[0].Subfamily != "orchestrator" {
		t.Errorf("legacy orchestrator not hydrated on LoadCatalog: %+v", cat.Entries[0])
	}
	if cat.Entries[1].Subfamily != "gpt-oss" || cat.Entries[1].RetiringOn != "2026-11-18" {
		t.Errorf("legacy retiring entry not hydrated on LoadCatalog: %+v", cat.Entries[1])
	}
}

func TestCatalogPersistsQuotaPoolsBestEffort(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	agyScript := filepath.Join(tmp, "agy")
	body := "#!/bin/sh\nif [ \"$1\" = \"models\" ]; then\n  printf 'gemini-4-carbon-high\\tGemini 4 Carbon (High)\\nclaude-opus-5-5-high\\tClaude Opus 5.5 (High)\\n'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(agyScript, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	usageCalls := 0
	usageFn := func(context.Context, string) (string, error) {
		usageCalls++
		return "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
			"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
			"Claude and GPT models\tWeekly Limit Remaining\t55%\tx\n" +
			"Claude and GPT models\tFive Hour Limit Remaining\t70%\tx\n", nil
	}
	cat1, err := RefreshCatalog(ctx, home, agyScript, nil)
	if err != nil {
		t.Fatalf("RefreshCatalog initial: %v", err)
	}
	if usageCalls != 0 {
		t.Fatalf("RefreshCatalog must not invoke UsageProbeFunc (got %d calls)", usageCalls)
	}
	cat1, _ = EnrichCatalogPoolsWithOptions(ctx, home, agyScript, cat1, PoolOptions{UsageProbe: usageFn})
	if usageCalls != 1 || cat1.QuotaUpdatedAt == "" || len(cat1.Pools) != 2 {
		t.Fatalf("expected persisted pools on EnrichCatalogPools, got calls=%d cat=%+v", usageCalls, cat1)
	}

	usageFn = func(context.Context, string) (string, error) {
		usageCalls++
		return "", os.ErrNotExist
	}
	cat2, err := RefreshCatalog(ctx, home, agyScript, nil)
	if err != nil {
		t.Fatalf("RefreshCatalog failed: %v", err)
	}
	if usageCalls != 1 {
		t.Fatalf("subsequent RefreshCatalog invoked UsageProbeFunc (%d calls)", usageCalls)
	}
	if len(cat2.Pools) != 2 || cat2.QuotaUpdatedAt != cat1.QuotaUpdatedAt {
		t.Errorf("expected preserved pools after RefreshCatalog; got %+v vs %+v", cat2, cat1)
	}
	cat2, _ = EnrichCatalogPoolsWithOptions(ctx, home, agyScript, cat2, PoolOptions{UsageProbe: usageFn})
	if len(cat2.Pools) != 2 || cat2.QuotaUpdatedAt != cat1.QuotaUpdatedAt {
		t.Errorf("EnrichCatalogPools should keep previous pools intact on /usage error; got %+v vs %+v", cat2, cat1)
	}

	listFn := func(context.Context, string) ([]string, error) {
		return []string{"gemini-4-carbon-high", "claude-opus-5-5-high"}, nil
	}
	usageFn = func(context.Context, string) (string, error) {
		return "Claude and GPT models\tWeekly Limit Remaining\t15%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t25%\tx\n", nil
	}
	chosen, _, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{Home: home, AgyPath: agyScript, Role: "judge", Tier: "pro", PersistPools: true, ListModels: listFn, UsageProbe: usageFn})
	if err != nil || chosen != "gemini-4-carbon-high" {
		t.Fatalf("ResolveRoleModelForHome low quota: chosen=%q err=%v", chosen, err)
	}
	reloaded, ok, err := LoadCatalog(home)
	if err != nil || !ok || len(reloaded.Pools) != 1 || reloaded.Pools[0].Week != 15 || reloaded.Pools[0].Five != 25 {
		t.Fatalf("expected updated pools in models.json, got ok=%v err=%v pools=%+v", ok, err, reloaded.Pools)
	}
}

func f64Ptr(v float64) *float64 { return &v }
func i64Ptr(v int64) *int64     { return &v }

func TestMetadataPrecedence4LayersAndRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	agyScript := filepath.Join(tmp, "agy")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  printf 'gemini-4-neon-high\\tGemini 4 Neon (High)\\n" +
		"gemini-helium-high\\tGemini Helium (High)\\n" +
		"gemini-3.8-flash-high\\tGemini 3.8 Flash (High)\\n" +
		"gemini-5-nova-high\\tGemini 5 Nova (High)\\n" +
		"gemini-lithium-high\\tGemini Lithium (High)\\n" +
		"gemini-override-high\\tGemini Override (High)\\n'\n" +
		"  exit 0\n" +
		"fi\nexit 1\n"
	if err := os.WriteFile(agyScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	nMax, hMax, vMax := int64(64_000), int64(65_536), int64(32_000)
	hTPS, vTPS := 180.0, 210.0
	rank := RankCache{
		SchemaVersion: 1,
		Source:        DefaultRankBaseURL,
		Models: map[string]RankModelSnapshot{
			"gemini-4-neon": {
				ModelID:          "gemini-4-neon",
				InputPricePer1M:  f64Ptr(3.5),
				OutputPricePer1M: f64Ptr(14.0),
				TokensPerSec:     95,
				LatencySeconds:   0.85,
				ContextWindow:    1_000_000,
				MaxOutputTokens:  nMax,
				KnowledgeCutoff:  "2026-02",
				CodingPrior:      f64Ptr(0.81),
			},
			"gemini-helium": {
				ModelID:          "gemini-helium",
				InputPricePer1M:  f64Ptr(4.0),
				OutputPricePer1M: f64Ptr(15.0),
				TokensPerSec:     hTPS,
				LatencySeconds:   0.35,
				ContextWindow:    1_000_000,
				MaxOutputTokens:  hMax,
				KnowledgeCutoff:  "2026-03",
				CodingPrior:      f64Ptr(0.79),
			},
			"gemini-3-8-flash": {
				ModelID:          "gemini-3-8-flash",
				InputPricePer1M:  f64Ptr(5.0),
				OutputPricePer1M: f64Ptr(20.0),
				ContextWindow:    1_000_000,
				CodingPrior:      f64Ptr(0.74),
			},
			"gemini-5-nova": {
				ModelID:          "gemini-5-nova",
				InputPricePer1M:  f64Ptr(0.30),
				OutputPricePer1M: f64Ptr(1.20),
				TokensPerSec:     vTPS,
				LatencySeconds:   0.25,
				ContextWindow:    200_000,
				MaxOutputTokens:  vMax,
				KnowledgeCutoff:  "2026-04",
				CodingPrior:      f64Ptr(0.77),
			},
		},
	}
	if err := SaveRankCache(home, rank); err != nil {
		t.Fatalf("SaveRankCache: %v", err)
	}
	// Layer 1 override: clear avoid_for on gemini-4-neon-high while omitting best_for,
	// and fully override gemini-override-high with legacy tier alias + explicit prior.
	writeOverridesFixture(t, home, `{
  "models": {
    "gemini-4-neon-high": {
      "avoid_for": []
    },
    "gemini-override-high": {
      "tier": "flash",
      "context_window": 256000,
      "summary": "Custom operator override",
      "external_prior": 0.88
    }
  }
}`, 0o600)

	cat, err := RefreshCatalog(ctx, home, agyScript, nil)
	if err != nil {
		t.Fatalf("RefreshCatalog: %v", err)
	}
	byID := map[string]CatalogEntry{}
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}

	// 1. Layer 1 override on gemini-4-neon-high: avoid_for cleared, best_for kept, Antigravity 512K beats Rank 1M, Rank prior preserved.
	neon := byID["gemini-4-neon-high"]
	if neon.Class != "frontier" || neon.Tier != "pro" || neon.MetadataSource != "override" || !neon.MetadataResolved {
		t.Errorf("neon metadata = %+v, want class=frontier tier=pro source=override resolved=true", neon)
	}
	if neon.ContextWindow != 512_000 {
		t.Errorf("neon ContextWindow = %d, want 512000 (Antigravity 512K beats Rank 1M)", neon.ContextWindow)
	}
	if len(neon.AvoidFor) != 0 {
		t.Errorf("neon AvoidFor = %v, want empty (cleared by explicit avoid_for: [])", neon.AvoidFor)
	}
	if len(neon.BestFor) == 0 || neon.BestFor[0] != "builder" {
		t.Errorf("neon BestFor = %v, want lower-layer [builder planner architecture] preserved", neon.BestFor)
	}
	if neon.ExternalPrior == nil || *neon.ExternalPrior != 0.81 || neon.ExternalPriorSource != "rank" {
		t.Errorf("neon ExternalPrior = (%v, %q), want (0.81, rank)", neon.ExternalPrior, neon.ExternalPriorSource)
	}

	// 2. Layer 2 curated Antigravity default on gemini-helium-high: 512K beats Rank 1M, fast class beats Rank pro pricing, Rank prior/pricing retained.
	helium := byID["gemini-helium-high"]
	if helium.Class != "fast" || helium.Tier != "flash" || helium.MetadataSource != "curated" || !helium.MetadataResolved {
		t.Errorf("helium metadata = %+v, want class=fast tier=flash source=curated resolved=true", helium)
	}
	if helium.ContextWindow != 512_000 {
		t.Errorf("helium ContextWindow = %d, want 512000 (Antigravity 512K beats Rank 1M)", helium.ContextWindow)
	}
	if helium.AvoidFor != nil {
		t.Errorf("helium AvoidFor = %v, want nil per ADR-008", helium.AvoidFor)
	}
	if helium.ExternalPrior == nil || *helium.ExternalPrior != 0.79 || helium.ExternalPriorSource != "rank" {
		t.Errorf("helium ExternalPrior = (%v, %q), want (0.79, rank)", helium.ExternalPrior, helium.ExternalPriorSource)
	}
	if helium.InputPricePer1M == nil || *helium.InputPricePer1M != 4.0 || helium.TokensPerSec != 180.0 || helium.MaxOutputTokens != 65_536 || helium.KnowledgeCutoff != "2026-03" {
		t.Errorf("helium did not inherit Rank numeric/cutoff fields: %+v", helium)
	}

	// 3. Layer 2 explicit ID ("flash") beats Rank ClassifyCostTier ("pro") while dot-to-dash Rank lookup still supplies prior.
	flash := byID["gemini-3.8-flash-high"]
	if flash.Class != "fast" || flash.Tier != "flash" || flash.ExternalPrior == nil || *flash.ExternalPrior != 0.74 {
		t.Errorf("gemini-3.8-flash-high = %+v, want class=fast tier=flash prior=0.74", flash)
	}

	// 4. Layer 3 Rank cache classifies unknown model (gemini-5-nova-high) via ClassifyCostTier -> light.
	nova := byID["gemini-5-nova-high"]
	if nova.Class != "light" || nova.Tier != "light" || nova.MetadataSource != "rank" || !nova.MetadataResolved {
		t.Errorf("nova metadata = %+v, want class=light tier=light source=rank resolved=true", nova)
	}
	if nova.ContextWindow != 200_000 || nova.ExternalPrior == nil || *nova.ExternalPrior != 0.77 || nova.ExternalPriorSource != "rank" {
		t.Errorf("nova Rank fields = %+v", nova)
	}

	// 5. Layer 4 unknown fallback on gemini-lithium-high.
	lithium := byID["gemini-lithium-high"]
	if lithium.Class != "unknown" || lithium.Tier != "unknown" || lithium.MetadataSource != "unknown" || !lithium.MetadataResolved || lithium.AvoidFor != nil {
		t.Errorf("lithium unknown fallback = %+v", lithium)
	}

	// 6. Layer 1 override with legacy tier alias + external_prior -> ExternalPriorSource="override".
	ovEntry := byID["gemini-override-high"]
	if ovEntry.Class != "fast" || ovEntry.Tier != "flash" || ovEntry.ContextWindow != 256_000 || ovEntry.MetadataSource != "override" ||
		ovEntry.ExternalPrior == nil || *ovEntry.ExternalPrior != 0.88 || ovEntry.ExternalPriorSource != "override" || ovEntry.Summary != "Custom operator override" {
		t.Errorf("gemini-override-high = %+v", ovEntry)
	}

	// 7. Precedence survives LoadCatalog without clobbering.
	loaded, ok, err := LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog: ok=%v err=%v", ok, err)
	}
	loadedByID := map[string]CatalogEntry{}
	for _, e := range loaded.Entries {
		loadedByID[e.ID] = e
	}
	if got := loadedByID["gemini-helium-high"]; got.Class != "fast" || got.ContextWindow != 512_000 || got.ExternalPrior == nil || *got.ExternalPrior != 0.79 {
		t.Errorf("LoadCatalog clobbered helium: %+v", got)
	}
	if got := loadedByID["gemini-override-high"]; got.Class != "fast" || got.ContextWindow != 256_000 || got.ExternalPrior == nil || *got.ExternalPrior != 0.88 || got.ExternalPriorSource != "override" {
		t.Errorf("LoadCatalog clobbered override entry: %+v", got)
	}

	// 8. RefreshCatalogWithOptions & RebuildCatalogWithOptions apply explicit overrides/rank cache cleanly.
	explicitOv := Overrides{Models: map[string]ModelOverride{"gemini-lithium-high": {Class: strPtr("frontier"), ContextWindow: i64Ptr(400_000)}}}
	refWithOpts, err := RefreshCatalogWithOptions(ctx, t.TempDir(), agyScript, nil, CatalogOptions{Overrides: &explicitOv, RankCache: &rank})
	if err != nil {
		t.Fatalf("RefreshCatalogWithOptions: %v", err)
	}
	for _, e := range refWithOpts.Entries {
		if e.ID == "gemini-lithium-high" && (e.Class != "frontier" || e.Tier != "pro" || e.ContextWindow != 400_000 || e.MetadataSource != "override") {
			t.Errorf("RefreshCatalogWithOptions lithium = %+v", e)
		}
	}
	rebuilt, err := RebuildCatalogWithOptions(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), loaded, nil, nil, CatalogOptions{
		Overrides: &explicitOv,
		RankCache: &rank,
	})
	if err != nil {
		t.Fatalf("RebuildCatalogWithOptions: %v", err)
	}
	for _, e := range rebuilt.Entries {
		if e.ID == "gemini-lithium-high" {
			if e.Class != "frontier" || e.Tier != "pro" || e.ContextWindow != 400_000 || e.MetadataSource != "override" {
				t.Errorf("RebuildCatalogWithOptions lithium = %+v", e)
			}
		}
	}
	// Conflicting class+tier in explicit Overrides fails closed in RebuildCatalogWithOptions.
	badOv := Overrides{Models: map[string]ModelOverride{"gemini-lithium-high": {Class: strPtr("fast"), Tier: strPtr("pro")}}}
	if _, err := RebuildCatalogWithOptions(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), loaded, nil, nil, CatalogOptions{Overrides: &badOv}); err == nil {
		t.Fatal("RebuildCatalogWithOptions succeeded with conflicting class+tier override, want error")
	}

	// 9. Corrupt models-overrides.json causes RefreshCatalog to fail closed without modifying models.json.
	beforeBytes, err := os.ReadFile(CatalogPath(home))
	if err != nil {
		t.Fatal(err)
	}
	writeOverridesFixture(t, home, `{"models":{"gemini-helium":{"class":"fast","tier":"pro"}}}`, 0o600)
	if _, err := RefreshCatalog(ctx, home, agyScript, nil); err == nil {
		t.Fatal("RefreshCatalog succeeded with conflicting models-overrides.json, want fail-closed error")
	}
	afterBytes, err := os.ReadFile(CatalogPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(beforeBytes) {
		t.Errorf("RefreshCatalog modified models.json after override error")
	}
}

func TestLoadCatalogReenrichesLegacyEntries(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := CatalogPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// Pre-upgrade models.json where MetadataResolved is absent (false) and helium/lithium were guessed as pro/300k.
	legacy := `{"entries":[
		{"id":"gemini-helium-high","display_name":"Gemini Helium (High)","family":"gemini","tier":"pro","speed":"deep","avoid_for":["mechanical"],"context_window":300000,"status":"active"},
		{"id":"gemini-lithium-high","display_name":"Gemini Lithium (High)","family":"gemini","tier":"pro","speed":"deep","avoid_for":["mechanical"],"context_window":300000,"status":"active"},
		{"id":"gemini-4-neon-high","display_name":"Gemini 4 Neon (High)","family":"gemini","tier":"pro","context_window":1000000,"status":"active"}
	]}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveRankCache(home, RankCache{
		SchemaVersion: 1,
		Source:        DefaultRankBaseURL,
		Models: map[string]RankModelSnapshot{
			"gemini-lithium": {
				ModelID:           "gemini-lithium",
				InputPricePer1M:   f64Ptr(1.0),
				OutputPricePer1M:  f64Ptr(5.0),
				ContextWindow:     250_000,
				CodingPrior:       f64Ptr(0.75),
				CodingPriorSource: "rank:v1 (4/4 coding)",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	cat, ok, err := LoadCatalog(home)
	if err != nil || !ok || len(cat.Entries) != 3 {
		t.Fatalf("LoadCatalog legacy: ok=%v len=%d err=%v", ok, len(cat.Entries), err)
	}
	byID := map[string]CatalogEntry{}
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}
	helium := byID["gemini-helium-high"]
	if helium.Class != "fast" || helium.Tier != "flash" || helium.ContextWindow != 512_000 || helium.Speed != "fast" || helium.AvoidFor != nil || !helium.MetadataResolved {
		t.Errorf("legacy helium not re-enriched: %+v", helium)
	}
	lithium := byID["gemini-lithium-high"]
	if lithium.Class != "fast" || lithium.Tier != "flash" || lithium.ContextWindow != 250_000 || lithium.MetadataSource != "rank" || lithium.ExternalPrior == nil || *lithium.ExternalPrior != 0.75 || lithium.ExternalPriorSource != "rank:v1 (4/4 coding)" {
		t.Errorf("legacy lithium not re-enriched from Rank cache: %+v", lithium)
	}
	neon := byID["gemini-4-neon-high"]
	if neon.Class != "frontier" || neon.Tier != "pro" || neon.ContextWindow != 512_000 || !neon.MetadataResolved {
		t.Errorf("legacy neon not re-enriched to 512K: %+v", neon)
	}

	// Corrupt/insecure models-overrides.json fails closed during legacy re-enrichment.
	writeOverridesFixture(t, home, `{"models":{"gemini-helium":{"class":"fast"}}}`, 0o644)
	if _, _, err := LoadCatalog(home); err == nil {
		t.Fatal("LoadCatalog legacy re-enrichment succeeded with 0644 models-overrides.json, want fail-closed error")
	}

	// In-memory applyRankLayer sanitizes control characters in CodingPriorSource.
	memEntries := []CatalogEntry{{ID: "gemini-lithium-high", Family: "gemini", Status: "active"}}
	EnrichCatalogMetadata(memEntries, nil, &RankCache{
		SchemaVersion: 1,
		Source:        DefaultRankBaseURL,
		Models: map[string]RankModelSnapshot{
			"gemini-lithium": {
				ModelID:           "gemini-lithium",
				CodingPrior:       f64Ptr(0.75),
				CodingPriorSource: "rank:v1\x1b[31m\n(4/4)",
			},
		},
	})
	if strings.ContainsAny(memEntries[0].ExternalPriorSource, "\x1b\n") || memEntries[0].ExternalPriorSource == "" {
		t.Fatalf("EnrichCatalogMetadata did not sanitize in-memory CodingPriorSource: %q", memEntries[0].ExternalPriorSource)
	}
}

func TestPolicyExcludesHighExternalPriorBeforeRanking(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{
			ID: "gemini-helium-high", DisplayName: "Gemini Helium (High)", Family: "gemini",
			Class: "fast", Tier: "flash", Effort: "high", Status: "active",
			ExternalPrior: f64Ptr(0.85), ExternalPriorSource: "rank", MetadataResolved: true,
		},
		{
			ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini",
			Class: "frontier", Tier: "pro", Effort: "high", Status: "active",
			ExternalPrior: f64Ptr(0.65), ExternalPriorSource: "rank", MetadataResolved: true,
		},
	}
	// Sanity check: without policy block, high Rank ExternalPrior wins.
	unblocked, err := PickFromEntriesWithPolicy(entries, nil, nil, "builder", "", PickRequest{})
	if err != nil || unblocked.Model != "gemini-helium-high" {
		t.Fatalf("unblocked pick = (%+v, %v), want gemini-helium-high", unblocked, err)
	}
	// With DisabledModels blocking gemini-helium-*, policy excludes it strictly BEFORE ranking.
	pol := DefaultPolicy()
	pol.DisabledModels = []string{"gemini-helium-*"}
	picked, err := PickFromEntriesWithPolicy(entries, nil, nil, "builder", "", PickRequest{Policy: &pol})
	if err != nil || picked.Model != "gemini-4-neon-high" {
		t.Fatalf("policy-blocked pick = (%+v, %v), want gemini-4-neon-high", picked, err)
	}
	// AllowedModels exclusion also filters strictly before ranking.
	allowPol := DefaultPolicy()
	allowPol.AllowedModels = []string{"gemini-4-*"}
	picked, err = PickFromEntriesWithPolicy(entries, nil, nil, "builder", "", PickRequest{Policy: &allowPol})
	if err != nil || picked.Model != "gemini-4-neon-high" {
		t.Fatalf("allowed_models pick = (%+v, %v), want gemini-4-neon-high", picked, err)
	}
	// When only the blocked high-prior model is present, fail closed with error.
	if _, err := PickFromEntriesWithPolicy(entries[:1], nil, nil, "builder", "", PickRequest{Policy: &pol}); err == nil {
		t.Fatal("expected error when only policy-blocked high-prior model exists")
	}
}

func TestCatalogFormattingClassAndExplain(t *testing.T) {
	t.Parallel()
	tps, maxO := 120.5, int64(64_000)
	cat := Catalog{
		Entries: []CatalogEntry{
			{
				ID: "gemini-4-neon-high", Family: "gemini", Subfamily: "neon",
				Class: "frontier", Tier: "pro", Effort: "high", Speed: "deep", Mode: "standard", Status: "active",
				ContextWindow: 512_000, MetadataSource: "curated",
				InputPricePer1M: f64Ptr(2.5), OutputPricePer1M: f64Ptr(10.0),
				TokensPerSec: tps, LatencySeconds: 0.65, MaxOutputTokens: maxO, KnowledgeCutoff: "2026-02",
				ExternalPrior: f64Ptr(0.82), ExternalPriorSource: "rank", MetadataResolved: true,
			},
			{
				ID: "gemini-helium-high", Family: "gemini", Subfamily: "helium",
				Class: "fast", Tier: "flash", Effort: "high", Speed: "fast", Mode: "standard", Status: "active",
				ContextWindow: 512_000, MetadataSource: "curated", MetadataResolved: true,
			},
			{
				ID: "gemini-lithium-high", Family: "gemini", Subfamily: "lithium",
				Class: "unknown", Tier: "unknown", Effort: "high", Speed: "balanced", Mode: "standard", Status: "active",
				MetadataSource: "unknown", MetadataResolved: true,
			},
		},
	}
	tbl := FormatCatalogText(cat)
	if !strings.Contains(tbl, "CLASS") || strings.Contains(tbl, "TIER") {
		t.Errorf("FormatCatalogText header should use CLASS, not TIER:\n%s", tbl)
	}
	for _, want := range []string{"frontier", "fast", "unknown"} {
		if !strings.Contains(tbl, want) {
			t.Errorf("FormatCatalogText missing class %q:\n%s", want, tbl)
		}
	}
	for _, line := range strings.Split(tbl, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && strings.HasPrefix(fields[0], "gemini-") {
			if fields[3] == "pro" || fields[3] == "flash" {
				t.Errorf("FormatCatalogText rendered legacy tier %q in CLASS column: %s", fields[3], line)
			}
		}
	}

	detail := FormatCatalogEntryDetail(cat.Entries[0])
	for _, want := range []string{"Class: frontier", "curated", "512K", "$2.50/$10.00", "120.5 tok/s", "0.820", "rank"} {
		if !strings.Contains(detail, want) {
			t.Errorf("FormatCatalogEntryDetail missing %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "Tier:") {
		t.Errorf("FormatCatalogEntryDetail should render Class:, not Tier::\n%s", detail)
	}
}

func TestJoinCatalogEvidenceStemWorkWaves(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-neon-high", Family: "gemini", Effort: "high", Status: "active"},
		{ID: "gemini-4-neon-low", Family: "gemini", Effort: "low", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "claude", Effort: "high", Status: "active"},
		{ID: "claude-sonnet-5-high", Family: "claude", Effort: "high", Status: "active"},
		{ID: "gpt-5-codex-high", Family: "openai", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Effort: "high", Status: "active"},
	}
	ev := map[string]ModelEvidence{
		// Bare-stem only: must propagate WorkRuns/WorkPass/WorkMeanSeconds to canonical highest-effort entry.
		"gemini-4-neon": {
			WorkRuns: 4, WorkPass: 3, WorkMeanSeconds: 32,
			DecayedRuns: 3.5, DecayedSuccesses: 2.6,
			BuilderEvidence: RoleEvidence{Runs: 4, Pass: 3, DecayedRuns: 3.5, DecayedSuccesses: 2.6},
		},
		// Exact has higher WorkRuns than bare stem: max-WorkRuns keeps exact (3/2 @ 40s), never double-counts to 5.
		"claude-opus-5-5": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 50,
		},
		"claude-opus-5-5-high": {
			WorkRuns: 3, WorkPass: 2, WorkMeanSeconds: 40,
		},
		// Bare stem has higher WorkRuns than exact: max-WorkRuns keeps stem (5/4 @ 35s), never double-counts to 7.
		"claude-sonnet-5": {
			WorkRuns: 5, WorkPass: 4, WorkMeanSeconds: 35,
		},
		"claude-sonnet-5-high": {
			WorkRuns: 2, WorkPass: 1, WorkMeanSeconds: 60,
		},
		// Equal WorkRuns where stem lacks timing: exact fills WorkMeanSeconds without double-counting WorkRuns.
		"gpt-5-codex": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 0,
		},
		"gpt-5-codex-high": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 42,
		},
		// Both bare-stem and exact keys carry decayed metrics.db wave evidence: sum WorkRuns/WorkPass + weighted mean so TotalEvidenceRuns >= DecayedRuns.
		"gemini-4-carbon": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 20,
			DecayedRuns: 1.8, DecayedSuccesses: 1.8,
			BuilderEvidence: RoleEvidence{Runs: 2, Pass: 2, DecayedRuns: 1.8, DecayedSuccesses: 1.8},
			WorkFromMetrics: true,
		},
		"gemini-4-carbon-high": {
			WorkRuns: 1, WorkPass: 1, WorkMeanSeconds: 50,
			DecayedRuns: 0.9, DecayedSuccesses: 0.9,
			BuilderEvidence: RoleEvidence{Runs: 1, Pass: 1, DecayedRuns: 0.9, DecayedSuccesses: 0.9},
			WorkFromMetrics: true,
		},
	}

	joined := joinCatalogEvidence(entries, ev)

	neonHigh := joined["gemini-4-neon-high"]
	if neonHigh.WorkRuns != 4 || neonHigh.WorkPass != 3 || neonHigh.WorkMeanSeconds != 32 || neonHigh.DecayedRuns != 3.5 {
		t.Errorf("bare-stem work_waves did not join onto gemini-4-neon-high: %+v", neonHigh)
	}
	if neonLow := joined["gemini-4-neon-low"]; neonLow.WorkRuns != 0 {
		t.Errorf("bare-stem work_waves leaked onto non-canonical gemini-4-neon-low: %+v", neonLow)
	}
	opus := joined["claude-opus-5-5-high"]
	if opus.WorkRuns != 3 || opus.WorkPass != 2 || opus.WorkMeanSeconds != 40 {
		t.Errorf("exact+stem dedup (exact>stem) = %+v, want WorkRuns=3 WorkPass=2 WorkMeanSeconds=40", opus)
	}
	sonnet := joined["claude-sonnet-5-high"]
	if sonnet.WorkRuns != 5 || sonnet.WorkPass != 4 || sonnet.WorkMeanSeconds != 35 {
		t.Errorf("exact+stem dedup (stem>exact) = %+v, want WorkRuns=5 WorkPass=4 WorkMeanSeconds=35", sonnet)
	}
	codex := joined["gpt-5-codex-high"]
	if codex.WorkRuns != 2 || codex.WorkPass != 2 || codex.WorkMeanSeconds != 42 {
		t.Errorf("exact+stem dedup (equal WorkRuns timing fallback) = %+v, want WorkRuns=2 WorkPass=2 WorkMeanSeconds=42", codex)
	}
	carbon := joined["gemini-4-carbon-high"]
	if carbon.WorkRuns != 3 || carbon.WorkPass != 3 || carbon.WorkMeanSeconds != 30 || math.Abs(carbon.DecayedRuns-2.7) > 1e-9 || carbon.BuilderEvidence.Runs != 3 {
		t.Errorf("distinct metrics.db stem+exact merge = %+v, want WorkRuns=3 WorkPass=3 WorkMeanSeconds=30 DecayedRuns=2.7 BuilderRuns=3", carbon)
	}
	if float64(TotalEvidenceRuns(carbon)) < carbon.DecayedRuns {
		t.Errorf("TotalEvidenceRuns(%d) < DecayedRuns(%v)", TotalEvidenceRuns(carbon), carbon.DecayedRuns)
	}
	if carbon.WorkFromMetrics {
		t.Errorf("joinCatalogEvidence leaked internal WorkFromMetrics flag on returned entry")
	}
}

func TestJoinCatalogEvidenceWorkFromMetricsProvenance(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-neon-high", Family: "gemini", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Effort: "high", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "claude", Effort: "high", Status: "active"},
	}

	// End-to-end AggregateWorkEvidence + joinCatalogEvidence with real work/*/status.json:
	// 1. gemini-4-neon: status.json bare-stem (2 runs) + metrics.db bare-stem trial only (DecayedRuns>0, BuilderEvidence>0, WorkRuns=0)
	//    + metrics.db exact work_waves (3 runs) MUST deduplicate WorkRuns to 3, NOT over-add to 5.
	// 2. gemini-4-carbon: status.json bare-stem (2 runs) + metrics.db bare-stem work_waves (2 runs)
	//    + metrics.db exact work_waves (1 run) MUST sum the two disjoint metrics.db wave keys to 3 @ 30s.
	// 3. claude-opus-5-5: status.json exact (4 runs) + metrics.db bare-stem work_waves (2 runs)
	//    MUST deduplicate to 4, NOT double-count to 6.
	home := t.TempDir()
	waveDir := filepath.Join(home, harness.StateDir, "work", "2026-12-20-wave")
	if err := os.MkdirAll(waveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statusJSON := `{
  "workers": [
    {"model": "gemini-4-neon", "state": "PASS", "elapsed_sec": 25},
    {"model": "gemini-4-neon", "state": "PASS", "elapsed_sec": 35},
    {"model": "gemini-4-carbon", "state": "PASS", "elapsed_sec": 20},
    {"model": "gemini-4-carbon", "state": "PASS", "elapsed_sec": 20},
    {"model": "claude-opus-5-5-high", "state": "PASS", "elapsed_sec": 50},
    {"model": "claude-opus-5-5-high", "state": "PASS", "elapsed_sec": 50},
    {"model": "claude-opus-5-5-high", "state": "PASS", "elapsed_sec": 50},
    {"model": "claude-opus-5-5-high", "state": "FAIL", "elapsed_sec": 50}
  ]
}`
	if err := os.WriteFile(filepath.Join(waveDir, "status.json"), []byte(statusJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	metricsExtra := map[string]ModelEvidence{
		"gemini-4-neon": {
			TrialRuns: 1, TrialPass: 1, EvalRuns: 1, EvalPass: 1,
			DecayedRuns: 0.9, DecayedSuccesses: 0.9,
			BuilderEvidence: RoleEvidence{Runs: 1, Pass: 1, DecayedRuns: 0.9, DecayedSuccesses: 0.9},
		},
		"gemini-4-neon-high": {
			WorkRuns: 3, WorkPass: 2, WorkMeanSeconds: 40,
			DecayedRuns: 2.7, DecayedSuccesses: 1.8,
			BuilderEvidence: RoleEvidence{Runs: 3, Pass: 2, DecayedRuns: 2.7, DecayedSuccesses: 1.8},
		},
		"gemini-4-carbon": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 20,
			DecayedRuns: 1.8, DecayedSuccesses: 1.8,
			BuilderEvidence: RoleEvidence{Runs: 2, Pass: 2, DecayedRuns: 1.8, DecayedSuccesses: 1.8},
		},
		"gemini-4-carbon-high": {
			WorkRuns: 1, WorkPass: 1, WorkMeanSeconds: 50,
			DecayedRuns: 0.9, DecayedSuccesses: 0.9,
			BuilderEvidence: RoleEvidence{Runs: 1, Pass: 1, DecayedRuns: 0.9, DecayedSuccesses: 0.9},
		},
		"claude-opus-5-5": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 30,
			DecayedRuns: 1.8, DecayedSuccesses: 1.8,
			BuilderEvidence: RoleEvidence{Runs: 2, Pass: 2, DecayedRuns: 1.8, DecayedSuccesses: 1.8},
		},
	}

	agg := AggregateWorkEvidence(home, metricsExtra)
	if agg["gemini-4-neon"].WorkFromMetrics {
		t.Errorf("status.json WorkRuns + metrics.db trial-only must keep WorkFromMetrics=false")
	}
	if !agg["gemini-4-carbon"].WorkFromMetrics || !agg["gemini-4-carbon-high"].WorkFromMetrics {
		t.Errorf("metrics.db work_waves keys must carry WorkFromMetrics=true: stem=%+v exact=%+v", agg["gemini-4-carbon"], agg["gemini-4-carbon-high"])
	}

	joined := joinCatalogEvidence(entries, agg)

	neon := joined["gemini-4-neon-high"]
	if neon.WorkRuns != 3 || neon.WorkPass != 2 || neon.WorkMeanSeconds != 40 || neon.TrialRuns != 1 || math.Abs(neon.DecayedRuns-3.6) > 1e-9 || neon.WorkFromMetrics {
		t.Errorf("status.json+trial stem merged with metrics exact = %+v, want Work=2/3@40s Trial=1 Decayed=3.6 WorkFromMetrics=false", neon)
	}
	carbon := joined["gemini-4-carbon-high"]
	if carbon.WorkRuns != 3 || carbon.WorkPass != 3 || carbon.WorkMeanSeconds != 30 || math.Abs(carbon.DecayedRuns-2.7) > 1e-9 || carbon.WorkFromMetrics {
		t.Errorf("both metrics.db work_waves keys = %+v, want Work=3/3@30s Decayed=2.7 WorkFromMetrics=false", carbon)
	}
	opus := joined["claude-opus-5-5-high"]
	if opus.WorkRuns != 4 || opus.WorkPass != 3 || opus.WorkMeanSeconds != 50 || math.Abs(opus.DecayedRuns-1.8) > 1e-9 || opus.WorkFromMetrics {
		t.Errorf("status.json exact + metrics.db stem = %+v, want Work=3/4@50s Decayed=1.8 WorkFromMetrics=false", opus)
	}
}

func TestFormatCatalogEntryDetailOmitsZeroWork(t *testing.T) {
	t.Parallel()
	noWork := CatalogEntry{
		ID: "gemini-4-neon-high", Family: "gemini", Class: "frontier", Tier: "pro",
		Effort: "high", Status: "active", MetadataResolved: true,
		Evidence: ModelEvidence{
			TrialRuns: 12, TrialPass: 10, JudgeRuns: 2, JudgePass: 2, RatingRuns: 3,
			DecayedRuns: 15.0, DecayedSuccesses: 12.5,
		},
	}
	detailNoWork := FormatCatalogEntryDetail(noWork)
	if strings.Contains(detailNoWork, "work ") || strings.Contains(detailNoWork, "work 0/0 @ 0s") {
		t.Errorf("detail with WorkRuns==0 should omit work clause:\n%s", detailNoWork)
	}
	for _, want := range []string{"Evidence: 17 runs (decayed 12.50/15.00, trials 10/12, judge 2/2, ratings 3)"} {
		if !strings.Contains(detailNoWork, want) {
			t.Errorf("detail with WorkRuns==0 missing %q:\n%s", want, detailNoWork)
		}
	}

	withWork := noWork
	withWork.Evidence.WorkRuns = 4
	withWork.Evidence.WorkPass = 3
	withWork.Evidence.WorkMeanSeconds = 45
	detailWithWork := FormatCatalogEntryDetail(withWork)
	wantWithWork := "Evidence: 21 runs (decayed 12.50/15.00, work 3/4 @ 45s, trials 10/12, judge 2/2, ratings 3)"
	if !strings.Contains(detailWithWork, wantWithWork) {
		t.Errorf("detail with WorkRuns>0 missing %q:\n%s", wantWithWork, detailWithWork)
	}

	zeroAll := CatalogEntry{
		ID: "gemini-lithium-high", Family: "gemini", Class: "unknown", Tier: "unknown",
		Effort: "high", Status: "active", MetadataResolved: true,
	}
	if detailZero := FormatCatalogEntryDetail(zeroAll); !strings.Contains(detailZero, "Evidence: 0 runs (unprobed --bench candidate)") {
		t.Errorf("detail with zero evidence missing unprobed line:\n%s", detailZero)
	}
}
