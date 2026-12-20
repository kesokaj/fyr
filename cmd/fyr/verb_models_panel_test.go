package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
)

func TestV910ModelsCallerFamilyRolesExhaustedAndDevEval(t *testing.T) {
	home, emptyBin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)
	now := time.Now().UTC().Truncate(time.Second)

	// 1. Seed catalog with fresh healthy pools and test all 7+ agent roles + --caller-family.
	seed := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Add(-time.Minute).Format(time.RFC3339),
		Pools: []models.Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
			{Name: "Claude and GPT models", Five: 75, Week: 70},
		},
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "claude-sonnet-5-5-high", Family: "anthropic", Tier: "flash", Effort: "high", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, seed); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"models", "--pick", "security", "--caller-family", "anthropic", "--home", home}, "gemini-4-carbon-high"},
		{[]string{"models", "--pick", "security", "--caller-family", "gemini", "--home", home}, "claude-opus-5-5-high"},
		{[]string{"models", "--pick", "explorer", "--home", home}, "gemini-4-carbon-high"},
		{[]string{"models", "--pick", "documentation", "--home", home}, "gemini-4-carbon-high"},
		{[]string{"models", "--pick", "dreamer", "--home", home}, "gemini-4-carbon-high"},
	} {
		var out bytes.Buffer
		if err := run(tc.args, &out); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if got := strings.TrimSpace(out.String()); got != tc.want {
			t.Errorf("%v = %q, want %q", tc.args, got, tc.want)
		}
	}
	// Must-fail: invalid --caller-family or --caller-family without --pick exits 2.
	for _, bad := range [][]string{
		{"models", "--caller-family", "anthropic", "--home", home},
		{"models", "--pick", "judge", "--caller-family", "unknown", "--home", home},
	} {
		var out bytes.Buffer
		if code := exitOf(run(bad, &out)); code != 2 {
			t.Errorf("%v: exit=%d, want 2", bad, code)
		}
	}

	// 2. All active pools <= 0% exits non-zero from --pick.
	exhausted := seed
	exhausted.Pools = []models.Pool{
		{Name: "Gemini Models", Five: 0, Week: 0},
		{Name: "Claude and GPT models", Five: 0, Week: 50},
	}
	if err := models.SaveCatalog(home, exhausted); err != nil {
		t.Fatal(err)
	}
	if outStr, errStr, code := runCLIWithErr("models", "--pick", "builder", "--home", home); code == 0 || outStr != "" || !strings.Contains(errStr, "exhausted") {
		t.Errorf("exhausted --pick builder: code=%d out=%q err=%q", code, outStr, errStr)
	}
	if outStr, errStr, code := runCLIWithErr("models", "--pick", "judge", "--home", home); code == 0 || outStr != "" || !strings.Contains(errStr, "exhausted") {
		t.Errorf("exhausted --pick judge: code=%d out=%q err=%q", code, outStr, errStr)
	}

	// 3. dev/fyr-eval fallback feeds loadMetricsModelEvidence even without main metrics.db.
	devPath := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "metrics.db")
	devStore, err := metrics.Open(devPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := devStore.RecordTrial(metrics.Trial{
		Run: "dev/ev/1", Label: "eval=builder-smoke", Kind: "capability", Harness: "v9.10.0",
		Status: "pass", StartedAt: now.Add(-time.Hour), Seconds: 4, PolicyModel: "gemini-4-carbon-high",
	}); err != nil {
		t.Fatal(err)
	}
	devStore.Close()

	ev := loadMetricsModelEvidence(home)
	if got := ev["gemini-4-carbon-high"]; got.TrialRuns != 1 || got.TrialPass != 1 {
		t.Fatalf("loadMetricsModelEvidence missed dev/fyr-eval trial: %+v", got)
	}
}

func TestMergeMetricsEvidenceWeightedMeans(t *testing.T) {
	t.Parallel()
	out := map[string]models.ModelEvidence{}
	mergeMetricsEvidenceInto(out, map[string]metrics.ModelEvidence{
		"gemini-4-carbon-high": {
			WorkRuns: 2, WorkPass: 2, WorkMeanSeconds: 10.0,
			EvalRuns: 2, EvalPass: 2, TrialRuns: 2, TrialPass: 2,
			MeanLatencySeconds: 10.0,
		},
	})
	mergeMetricsEvidenceInto(out, map[string]metrics.ModelEvidence{
		"gemini-4-carbon-high": {
			WorkRuns: 6, WorkPass: 6, WorkMeanSeconds: 50.0,
			EvalRuns: 0, EvalPass: 0,
			MeanLatencySeconds: 50.0,
		},
	})
	got := out["gemini-4-carbon-high"]
	// WorkMeanSeconds: (10*2 + 50*6) / (2+6) = 320 / 8 = 40.0
	if got.WorkMeanSeconds != 40.0 {
		t.Errorf("WorkMeanSeconds = %.4f, want 40.0", got.WorkMeanSeconds)
	}
	// MeanLatencySeconds: (10*(2+2) + 50*(6+0)) / (4+6) = (40 + 300) / 10 = 34.0
	if got.MeanLatencySeconds != 34.0 {
		t.Errorf("MeanLatencySeconds = %.4f, want 34.0", got.MeanLatencySeconds)
	}
	if got.WorkRuns != 8 || got.EvalRuns != 2 || !got.WorkFromMetrics {
		t.Errorf("counts/provenance mismatch: WorkRuns=%d EvalRuns=%d WorkFromMetrics=%v", got.WorkRuns, got.EvalRuns, got.WorkFromMetrics)
	}
}

func TestVerbModelsPickNonXHighForVerifierAndMechanical(t *testing.T) {
	home, emptyBin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)
	now := time.Now().UTC().Truncate(time.Second)

	entries := []models.CatalogEntry{
		{ID: "claude-opus-5-5-xhigh", Family: "anthropic", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-hydrogen-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
		{ID: "gemini-4-neon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-xhigh", Family: "gemini", Tier: "flash", Effort: "xhigh", Status: "active"},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
	}
	seed := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Add(-time.Minute).Format(time.RFC3339),
		Pools: []models.Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
			{Name: "Claude and GPT models", Five: 75, Week: 70},
		},
		Entries: entries,
	}
	if err := models.SaveCatalog(home, seed); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"models", "--pick", "verifier", "--home", home}, "claude-opus-5-5-high"},
		{[]string{"models", "--pick", "mechanical", "--home", home}, "gemini-4-neon-high"},
	} {
		var out bytes.Buffer
		if err := run(tc.args, &out); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if got := strings.TrimSpace(out.String()); got != tc.want {
			t.Errorf("%v = %q, want %q", tc.args, got, tc.want)
		}
	}

	// Low Anthropic weekly quota falls back to non-xhigh Gemini for verifier.
	lowAnth := seed
	lowAnth.Pools = []models.Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 17},
	}
	if err := models.SaveCatalog(home, lowAnth); err != nil {
		t.Fatal(err)
	}
	var fbOut bytes.Buffer
	if err := run([]string{"models", "--pick", "verifier", "--home", home}, &fbOut); err != nil {
		t.Fatalf("--pick verifier low-quota fallback: %v", err)
	}
	if got := strings.TrimSpace(fbOut.String()); got != "gemini-4-neon-high" {
		t.Errorf("--pick verifier low-quota = %q, want gemini-4-neon-high", got)
	}

	// Must-fail D5: "eval" is not a valid --pick role.
	var badOut bytes.Buffer
	if code := exitOf(run([]string{"models", "--pick", "eval", "--home", home}, &badOut)); code != 2 {
		t.Errorf("--pick eval exit=%d, want 2", code)
	}
}

func seedPanelTestCatalog(t *testing.T, home string, entries []models.CatalogEntry, pools []models.Pool, quotaAt time.Time) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	cat := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: quotaAt.UTC().Truncate(time.Second).Format(time.RFC3339),
		Pools:          pools,
		Entries:        entries,
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
}

func TestModelsPickPanelJSONAndText(t *testing.T) {
	home, emptyBin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)
	now := time.Now().UTC()

	entries := []models.CatalogEntry{
		{ID: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-hydrogen-high", Family: "gemini", Subfamily: "hydrogen", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-high", Family: "gemini", Subfamily: "flash", Tier: "flash", Effort: "high", Status: "active"},
	}
	pools := []models.Pool{
		{Name: "Gemini Models", Five: 85, Week: 80},
		{Name: "Claude and GPT models", Five: 75, Week: 70},
	}
	seedPanelTestCatalog(t, home, entries, pools, now.Add(-time.Minute))

	// 1. JSON output returns deterministic 3-seat PanelPickResult.
	var out1, out2 bytes.Buffer
	if err := run([]string{"models", "--pick", "judge", "--panel", "3", "--json", "--home", home}, &out1); err != nil {
		t.Fatalf("--pick judge --panel 3 --json: %v\n%s", err, out1.String())
	}
	if err := run([]string{"models", "--pick", "judge", "--panel", "3", "--json", "--home", home}, &out2); err != nil {
		t.Fatalf("repeat --pick judge --panel 3 --json: %v", err)
	}
	if out1.String() != out2.String() {
		t.Fatalf("non-deterministic panel JSON:\n1:\n%s\n2:\n%s", out1.String(), out2.String())
	}
	var res models.PanelPickResult
	if err := json.Unmarshal(out1.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal PanelPickResult: %v\n%s", err, out1.String())
	}
	if res.Role != "judge" || res.Tier != "pro" || len(res.Seats) != 3 {
		t.Fatalf("unexpected panel result: %+v", res)
	}
	seenModels := map[string]bool{}
	seenSub := map[string]bool{}
	for i, s := range res.Seats {
		if s.Seat != i+1 {
			t.Errorf("seat[%d].Seat = %d, want %d", i, s.Seat, i+1)
		}
		if seenModels[s.Pick.Model] {
			t.Errorf("duplicate model in panel: %+v", res.Seats)
		}
		seenModels[s.Pick.Model] = true
		subKey := s.Pick.Family + "/" + s.Pick.Subfamily
		if seenSub[subKey] {
			t.Errorf("duplicate subfamily %q in panel: %+v", subKey, res.Seats)
		}
		seenSub[subKey] = true
	}

	// 2. Text output renders 3 concise seat lines.
	var textOut bytes.Buffer
	if err := run([]string{"models", "--pick", "judge", "--panel", "3", "--home", home}, &textOut); err != nil {
		t.Fatalf("--pick judge --panel 3 text: %v", err)
	}
	txt := textOut.String()
	for _, s := range res.Seats {
		wantPrefix := "seat " + string(rune('0'+s.Seat)) + ": " + s.Pick.Model + " (" + s.Pick.Family + "/" + s.Pick.Subfamily + ") — "
		if !strings.Contains(txt, wantPrefix) {
			t.Errorf("text output missing %q:\n%s", wantPrefix, txt)
		}
	}

	// 3. Subfamily reuse populates FallbackReason in both JSON and text output.
	reuseEntries := []models.CatalogEntry{
		{ID: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "claude-opus-5-5-medium", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
	}
	seedPanelTestCatalog(t, home, reuseEntries, pools, now.Add(-time.Minute))
	var reuseJSON, reuseText bytes.Buffer
	if err := run([]string{"models", "--pick", "judge", "--panel", "3", "--json", "--home", home}, &reuseJSON); err != nil {
		t.Fatalf("reuse --json: %v", err)
	}
	var reuseRes models.PanelPickResult
	if err := json.Unmarshal(reuseJSON.Bytes(), &reuseRes); err != nil {
		t.Fatalf("unmarshal reuse PanelPickResult: %v", err)
	}
	if !strings.Contains(reuseRes.FallbackReason, "reused subfamily") {
		t.Fatalf("expected reused subfamily FallbackReason, got %+v", reuseRes)
	}
	if err := run([]string{"models", "--pick", "judge", "--panel", "3", "--home", home}, &reuseText); err != nil {
		t.Fatalf("reuse text: %v", err)
	}
	if !strings.Contains(reuseText.String(), "fallback:") {
		t.Errorf("reuse text output missing fallback note:\n%s", reuseText.String())
	}
}

func TestModelsPickPanelPolicyAndLivePools(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	bin := filepath.Join(tmp, "bin")
	usageLog := filepath.Join(tmp, "usage.log")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Fake agy reports Anthropic below floor (10%) and Gemini healthy (85%).
	agyScript := "#!/bin/sh\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  echo probed >> \"" + usageLog + "\"\n" +
		"  printf 'Gemini\\tWeekly Limit Remaining\\t85%%\\tx\\n'\n" +
		"  printf 'Gemini\\tFive Hour Limit Remaining\\t90%%\\tx\\n'\n" +
		"  printf 'Claude\\tWeekly Limit Remaining\\t10%%\\tx\\n'\n" +
		"  printf 'Claude\\tFive Hour Limit Remaining\\t10%%\\tx\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}

	entries := []models.CatalogEntry{
		{ID: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-hydrogen-high", Family: "gemini", Subfamily: "hydrogen", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-neon-high", Family: "gemini", Subfamily: "neon", Tier: "pro", Effort: "high", Status: "active"},
	}
	stalePools := []models.Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}
	// Seed with stale QuotaUpdatedAt (2 hours old) so panel pick must probe live /usage.
	seedPanelTestCatalog(t, home, entries, stalePools, time.Now().UTC().Add(-2*time.Hour))

	var out bytes.Buffer
	if err := run([]string{"models", "--pick", "judge", "--panel", "3", "--caller-model", "gemini-4-carbon-high", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("live pool panel pick: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(usageLog); err != nil {
		t.Fatalf("expected stale cache to trigger live /usage probe: %v", err)
	}
	var res models.PanelPickResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal live PanelPickResult: %v", err)
	}
	if len(res.Seats) != 3 {
		t.Fatalf("got %d seats, want 3", len(res.Seats))
	}
	for _, s := range res.Seats {
		if s.Pick.Family == "anthropic" {
			t.Errorf("expected below-floor anthropic to be avoided when 3 healthy gemini subfamilies exist, got %+v", res.Seats)
		}
	}

	// --exclude-family gemini leaves only 1 model; failover_policy=strict must exit 1.
	strictPol := models.DefaultPolicy()
	strictPol.FailoverPolicy = "strict"
	if err := models.SavePolicy(home, strictPol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	_, errStr, code := runCLIWithErr("models", "--pick", "judge", "--panel", "3", "--exclude-family", "gemini", "--home", home)
	if code != 1 {
		t.Errorf("strict insufficient models exit = %d, want 1 (stderr=%q)", code, errStr)
	}
}

func TestModelsPickPanelUsageErrors(t *testing.T) {
	home, emptyBin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)
	seedPanelTestCatalog(t, home, []models.CatalogEntry{
		{ID: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-hydrogen-high", Family: "gemini", Subfamily: "hydrogen", Tier: "pro", Effort: "high", Status: "active"},
	}, []models.Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}, time.Now().UTC().Add(-time.Minute))

	badCases := [][]string{
		{"models", "--panel", "3", "--home", home},
		{"models", "--panel", "0", "--home", home},
		{"models", "--pick", "judge", "--panel", "0", "--home", home},
		{"models", "--pick", "judge", "--panel", "-1", "--home", home},
		{"models", "--pick", "judge", "--panel", "2", "--home", home},
		{"models", "--pick", "judge", "--panel", "4", "--home", home},
		{"models", "--bench", "--panel", "3", "--home", home},
		{"models", "--pick", "judge", "--bench", "--panel", "3", "--home", home},
		{"models", "--explain", "all", "--panel", "3", "--home", home},
		{"models", "--explain", "--panel", "3", "--home", home},
		{"models", "--pick", "judge", "--explain", "all", "--panel", "3", "--home", home},
		{"models", "policy", "show", "--panel", "3", "--home", home},
	}
	for _, args := range badCases {
		var out bytes.Buffer
		if code := exitOf(run(args, &out)); code != 2 {
			t.Errorf("%v: exit=%d, want 2\n%s", args, code, out.String())
		}
		if strings.Contains(out.String(), "flag provided but not defined") {
			t.Errorf("%v: rejected as unknown flag instead of validation error:\n%s", args, out.String())
		}
	}
}

func TestModelsPickPanelPersistsPoolsAndStderrFallback(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	bin := filepath.Join(tmp, "bin")
	usageLog := filepath.Join(tmp, "usage.log")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	agyPath := filepath.Join(bin, "agy")
	agyScript := "#!/bin/sh\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  echo probed >> \"" + usageLog + "\"\n" +
		"  printf 'Gemini\\tWeekly Limit Remaining\\t85%%\\tx\\n'\n" +
		"  printf 'Gemini\\tFive Hour Limit Remaining\\t90%%\\tx\\n'\n" +
		"  printf 'Claude\\tWeekly Limit Remaining\\t10%%\\tx\\n'\n" +
		"  printf 'Claude\\tFive Hour Limit Remaining\\t10%%\\tx\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 0\n"
	if err := os.WriteFile(agyPath, []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}

	entries := []models.CatalogEntry{
		{ID: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-hydrogen-high", Family: "gemini", Subfamily: "hydrogen", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-neon-high", Family: "gemini", Subfamily: "neon", Tier: "pro", Effort: "high", Status: "active"},
	}
	stalePools := []models.Pool{
		{Name: "Gemini Models", Five: 80, Week: 80},
		{Name: "Claude and GPT models", Five: 80, Week: 80},
	}
	staleAt := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	seedPanelTestCatalog(t, home, entries, stalePools, staleAt)

	// 1. Direct ResolvePanelPoolsWithStatus check: stale cache + agy probes live pools (probed=true);
	// stale cache without agy returns (nil, false).
	catBefore, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog: ok=%v err=%v", ok, err)
	}
	if poolsNoAgy, probedNoAgy := models.ResolvePanelPoolsWithStatus(context.Background(), home, "", catBefore, false); poolsNoAgy != nil || probedNoAgy {
		t.Fatalf("ResolvePanelPoolsWithStatus(no agy, stale) = (%+v, %v), want (nil, false)", poolsNoAgy, probedNoAgy)
	}
	if probedPools, probed := models.ResolvePanelPoolsWithStatus(context.Background(), home, agyPath, catBefore, false); !probed || len(probedPools) == 0 {
		t.Fatalf("ResolvePanelPoolsWithStatus(agy, stale) = (%+v, %v), want non-empty pools with probed=true", probedPools, probed)
	}
	// Re-seed stale catalog and reset usageLog so step 2 exercises the CLI cold-probe path cleanly.
	seedPanelTestCatalog(t, home, entries, stalePools, staleAt)
	_ = os.Remove(usageLog)

	// 2. Stale cache via CLI: probes live pools once and persists updated pools + QuotaUpdatedAt to models.json.
	outStr, _, code := runCLIWithErr("models", "--pick", "judge", "--panel", "3", "--home", home)
	if code != 0 || !strings.Contains(outStr, "seat 1:") {
		t.Fatalf("stale panel pick: code=%d out=%q", code, outStr)
	}
	logBytes, err := os.ReadFile(usageLog)
	if err != nil {
		t.Fatalf("expected live /usage probe log: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n"); len(lines) != 1 {
		t.Fatalf("usage probe count = %d, want 1", len(lines))
	}
	catAfter, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog after probe: ok=%v err=%v", ok, err)
	}
	if catAfter.QuotaUpdatedAt == staleAt.Format(time.RFC3339) {
		t.Fatalf("models.json QuotaUpdatedAt was not persisted after live probe (still %s)", catAfter.QuotaUpdatedAt)
	}
	var gotClaudeWeek = -1
	for _, p := range catAfter.Pools {
		if strings.Contains(strings.ToLower(p.Name), "claude") {
			gotClaudeWeek = p.Week
		}
	}
	if gotClaudeWeek != 10 {
		t.Fatalf("persisted pools did not reflect live probe (Claude Week=%d, pools=%+v)", gotClaudeWeek, catAfter.Pools)
	}

	// 3. Warm cached hit: must NOT probe again and must NOT rewrite models.json.
	if cachedPools, probed := models.ResolvePanelPoolsWithStatus(context.Background(), home, agyPath, catAfter, false); probed || len(cachedPools) == 0 {
		t.Fatalf("ResolvePanelPoolsWithStatus(fresh cache) = (%+v, %v), want cached pools with probed=false", cachedPools, probed)
	}
	catPath := models.CatalogPath(home)
	sentinelMtime := time.Now().UTC().Add(-5 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(catPath, sentinelMtime, sentinelMtime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if _, _, code := runCLIWithErr("models", "--pick", "judge", "--panel", "3", "--home", home); code != 0 {
		t.Fatalf("cached panel pick failed with code %d", code)
	}
	logBytes2, err := os.ReadFile(usageLog)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(logBytes2)), "\n"); len(lines) != 1 {
		t.Fatalf("cached panel pick triggered extra /usage probe: count=%d", len(lines))
	}
	fi, err := os.Stat(catPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().UTC().Truncate(time.Second).Equal(sentinelMtime) {
		t.Fatalf("cached panel pick rewrote models.json: mtime=%v want %v", fi.ModTime().UTC(), sentinelMtime)
	}

	// 4. Text mode emits res.FallbackReason to package stderr; --json keeps stderr silent.
	reuseEntries := []models.CatalogEntry{
		{ID: "claude-opus-5-5-high", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "claude-opus-5-5-medium", Family: "anthropic", Subfamily: "opus", Tier: "pro", Effort: "medium", Status: "active"},
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
	}
	seedPanelTestCatalog(t, home, reuseEntries, stalePools, time.Now().UTC().Add(-time.Minute))
	txtOut, txtErr, txtCode := runCLIWithErr("models", "--pick", "judge", "--panel", "3", "--home", home)
	if txtCode != 0 {
		t.Fatalf("reuse text mode: code=%d out=%q err=%q", txtCode, txtOut, txtErr)
	}
	if !strings.Contains(txtErr, "fyr models:") || !strings.Contains(txtErr, "reused subfamily") {
		t.Errorf("text mode stderr = %q, want 'fyr models:' + 'reused subfamily'", txtErr)
	}
	if !strings.Contains(txtOut, "seat 1:") || !strings.Contains(txtOut, "fallback:") {
		t.Errorf("text mode stdout missing seat/fallback lines:\n%s", txtOut)
	}
	jsonOut, jsonErr, jsonCode := runCLIWithErr("models", "--pick", "judge", "--panel", "3", "--json", "--home", home)
	if jsonCode != 0 || jsonErr != "" {
		t.Fatalf("reuse json mode: code=%d err=%q (want silent stderr)", jsonCode, jsonErr)
	}
	var parsed models.PanelPickResult
	if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil || !strings.Contains(parsed.FallbackReason, "reused subfamily") {
		t.Fatalf("reuse json FallbackReason = %+v (err=%v)", parsed, err)
	}
}
