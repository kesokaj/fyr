package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fyrisolate "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
)

type loopbackOnlyRankTransport struct{}

func (loopbackOnlyRankTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil, errors.New("test guard: live external Rank feed blocked")
	}
	return http.DefaultTransport.RoundTrip(req)
}

func init() {
	modelsRankFeedHTTPClient = &http.Client{Transport: loopbackOnlyRankTransport{}}
}

func setModelsTestOverride(home string, ov modelsTestOverride) func() {
	key := convHomeKey(home)
	modelsTestHomes.Store(key, ov)
	return func() { modelsTestHomes.Delete(key) }
}

type modelsTestEnv struct {
	t           *testing.T
	home        string
	agyPath     string
	benchRunner func(context.Context, string, string, string, string, time.Duration) (string, error)
}

func newModelsTestEnv(t *testing.T, home, agyPath string) *modelsTestEnv {
	t.Helper()
	e := &modelsTestEnv{t: t, home: home, agyPath: agyPath}
	t.Cleanup(setModelsTestOverride(home, modelsTestOverride{agySet: true, agyPath: agyPath, stderr: io.Discard}))
	return e
}

func (e *modelsTestEnv) setBenchRunner(fn func(context.Context, string, string, string, string, time.Duration) (string, error)) {
	e.benchRunner = fn
	setModelsTestOverride(e.home, modelsTestOverride{agySet: true, agyPath: e.agyPath, stderr: io.Discard, benchRunner: fn})
}

func (e *modelsTestEnv) runCLIWithErr(args ...string) (string, string, int) {
	e.t.Helper()
	var outBuf, errBuf bytes.Buffer
	setModelsTestOverride(e.home, modelsTestOverride{agySet: true, agyPath: e.agyPath, stderr: &errBuf, benchRunner: e.benchRunner})
	defer setModelsTestOverride(e.home, modelsTestOverride{agySet: true, agyPath: e.agyPath, stderr: io.Discard, benchRunner: e.benchRunner})
	err := run(args, &outBuf)
	return outBuf.String(), errBuf.String(), exitOf(err)
}

func TestVerbModelsCLI(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	bin := filepath.Join(tmp, "bin")
	listPath := filepath.Join(tmp, "models.txt")
	usagePath := filepath.Join(tmp, "usage.txt")
	failPath := filepath.Join(tmp, "fail")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	agyScript := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  [ -e \"" + failPath + "\" ] && { echo 'offline' >&2; exit 1; }\n" +
		"  cat \"" + listPath + "\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  cat \"" + usagePath + "\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 0\n"
	agyPath := filepath.Join(bin, "agy")
	if err := os.WriteFile(agyPath, []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	newModelsTestEnv(t, home, agyPath)

	initialModels := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n"
	if err := os.WriteFile(listPath, []byte(initialModels), 0o600); err != nil {
		t.Fatal(err)
	}
	healthyUsage := "Gemini\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini\tFive Hour Limit Remaining\t90%\tx\n" +
		"Claude\tWeekly Limit Remaining\t50%\tx\n" +
		"Claude\tFive Hour Limit Remaining\t70%\tx\n"
	if err := os.WriteFile(usagePath, []byte(healthyUsage), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Cold cache: `fyr models` refreshes automatically and mirrors agy models.
	var out bytes.Buffer
	if err := run([]string{"models", "--home", home}, &out); err != nil {
		t.Fatalf("fyr models: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"gemini-4-carbon-high",
		"gemini-3.8-flash-high",
		"claude-opus-5-5-high",
		"claude-sonnet-5-5-high",
		"Role picks:",
		"builder: gemini-4-carbon-high",
		"judge: claude-opus-5-5-high",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("fyr models missing %q:\n%s", want, out.String())
		}
	}

	// 2. `--pick` selects builder Carbon and Anthropic judge when quota is above floor.
	out.Reset()
	if err := run([]string{"models", "--pick", "builder", "--home", home}, &out); err != nil {
		t.Fatalf("--pick builder: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "gemini-4-carbon-high" {
		t.Errorf("--pick builder = %q, want gemini-4-carbon-high", got)
	}

	out.Reset()
	if err := run([]string{"models", "--pick", "judge", "--tier", "pro", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("--pick judge --json: %v", err)
	}
	var jp models.RolePick
	if err := json.Unmarshal(out.Bytes(), &jp); err != nil {
		t.Fatalf("unmarshal RolePick: %v\n%s", err, out.String())
	}
	if jp.Model != "claude-opus-5-5-high" {
		t.Errorf("judge pick = %+v, want claude-opus-5-5-high", jp)
	}

	// 3. Remove claude-opus-5-5-high and claude-sonnet-5-5-high, run --refresh: marks gone and prints fallback reason.
	reducedModels := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)\n"
	if err := os.WriteFile(listPath, []byte(reducedModels), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"models", "--refresh", "--home", home}, &out); err != nil {
		t.Fatalf("fyr models --refresh: %v\n%s", err, out.String())
	}
	for _, want := range []string{"claude-opus-5-5-high", "gone", "fallback to Gemini"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("after removal, fyr models --refresh missing %q:\n%s", want, out.String())
		}
	}

	// 4. Failed --refresh exits 1 and keeps existing models.json intact.
	beforeBytes, err := os.ReadFile(models.CatalogPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failPath, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = run([]string{"models", "--refresh", "--home", home}, &out)
	var code exitCode
	if !errors.As(err, &code) || code != 1 {
		t.Fatalf("failed refresh: err=%v, want exit 1", err)
	}
	afterBytes, err := os.ReadFile(models.CatalogPath(home))
	if err != nil || string(afterBytes) != string(beforeBytes) {
		t.Errorf("failed refresh altered models.json")
	}

	// 5. Usage errors exit 2 (`--tier` without `--pick`, unknown role).
	for _, badArgs := range [][]string{
		{"models", "--tier", "pro", "--home", home},
		{"models", "--pick", "unknown-role", "--home", home},
	} {
		out.Reset()
		err := run(badArgs, &out)
		if !errors.As(err, &code) || code != 2 {
			t.Errorf("%v: err=%v, want exit 2\n%s", badArgs, err, out.String())
		}
	}
}

// TestVerbModelsReadsMetricsEvidence verifies that cmd/fyr feeds
// metrics.Store.ModelEvidence (including schema-7 work_waves setup_s, agy_s
// and check_s) into both `fyr models --refresh` and refreshModelsBestEffort,
// even after raw work/*/status.json directories are absent.
func TestVerbModelsReadsMetricsEvidence(t *testing.T) {
	t.Parallel()
	// Must live outside every git checkout so refreshModelsBestEffort's CheckWorkDir passes.
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	bin := filepath.Join(tmp, "bin")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}

	modelsList := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-3.9-carbon-high\tGemini 3.9 Carbon (High)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
	usageOut := "Gemini\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini\tFive Hour Limit Remaining\t90%\tx\n" +
		"Claude\tWeekly Limit Remaining\t80%\tx\n" +
		"Claude\tFive Hour Limit Remaining\t90%\tx\n"
	agyScript := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then printf '%s' '" + modelsList + "'; exit 0; fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then printf '%s' '" + usageOut + "'; exit 0; fi\n" +
		"exit 0\n"
	agyPath := filepath.Join(bin, "agy")
	if err := os.WriteFile(agyPath, []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	newModelsTestEnv(t, home, agyPath)

	// Write 6 graded runs per Carbon model into work/*/status.json, ingest into metrics.db,
	// then delete work/ completely so ONLY metrics.db holds the evidence!
	now := time.Now().UTC().Truncate(time.Second)
	waveDir := filepath.Join(fyrisolate.Root(home, "work"), "2026-11-11-120000-7")
	if err := os.MkdirAll(waveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	type workerSnap struct {
		Name     string `json:"name"`
		State    string `json:"state"`
		Model    string `json:"model"`
		SetupSec int64  `json:"setup_s"`
		AgySec   int64  `json:"agy_s"`
		CheckSec int64  `json:"check_s"`
	}
	type waveSnap struct {
		Stamp       string       `json:"stamp"`
		ProjectRoot string       `json:"project_root"`
		UpdatedAt   string       `json:"updated_at"`
		Workers     []workerSnap `json:"workers"`
	}
	var workers []workerSnap
	for i := 0; i < 6; i++ {
		st4 := "FAIL"
		if i == 0 {
			st4 = "PASS" // gemini-4-carbon-high: 1/6 PASS
		}
		workers = append(workers,
			workerSnap{
				Name: "c4-" + string(rune('a'+i)), State: st4, Model: "gemini-4-carbon-high",
				SetupSec: 10, AgySec: 80, CheckSec: 10,
			},
			workerSnap{
				Name: "c39-" + string(rune('a'+i)), State: "PASS", Model: "gemini-3.9-carbon-high",
				SetupSec: 5, AgySec: 35, CheckSec: 10,
			},
		)
	}
	rawSnap, err := json.Marshal(waveSnap{
		Stamp: "2026-11-11-120000-7", ProjectRoot: "/repo",
		UpdatedAt: now.Format(time.RFC3339), Workers: workers,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(waveDir, "status.json"), rawSnap, 0o600); err != nil {
		t.Fatal(err)
	}
	var ingestOut bytes.Buffer
	if err := run([]string{"metrics", "ingest", "--home", home}, &ingestOut); err != nil {
		t.Fatalf("metrics ingest: %v\n%s", err, ingestOut.String())
	}
	if err := os.RemoveAll(fyrisolate.Root(home, "work")); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run([]string{"models", "--refresh", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("fyr models --refresh --json: %v\n%s", err, out.String())
	}
	var cat models.Catalog
	if err := json.Unmarshal(out.Bytes(), &cat); err != nil {
		t.Fatalf("unmarshal catalog: %v\n%s", err, out.String())
	}
	var got39 *models.CatalogEntry
	for i := range cat.Entries {
		if cat.Entries[i].ID == "gemini-3.9-carbon-high" {
			got39 = &cat.Entries[i]
		}
	}
	if got39 == nil || got39.Evidence.WorkRuns != 6 || got39.Evidence.WorkPass != 6 || got39.Evidence.WorkMeanSeconds != 50 {
		t.Fatalf("gemini-3.9-carbon-high entry = %+v, want 6/6 runs and 50s mean from metrics.db", got39)
	}
	if bp := cat.Picks["builder"]; bp.Model != "gemini-3.9-carbon-high" {
		t.Errorf("builder pick = %+v, want evidence-backed gemini-3.9-carbon-high (6/6 > 1/6)", bp)
	}

	// Verify refreshModelsBestEffort also feeds metrics.Store.ModelEvidence.
	_ = os.Remove(models.CatalogPath(home))
	refreshModelsBestEffort(context.Background(), home)
	cat2, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog after refreshModelsBestEffort: ok=%v err=%v", ok, err)
	}
	if bp := cat2.Picks["builder"]; bp.Model != "gemini-3.9-carbon-high" {
		t.Errorf("refreshModelsBestEffort builder pick = %+v, want gemini-3.9-carbon-high", bp)
	}

	// Verify --explain and --pick planner CLI flags work cleanly and reject invalid combinations.
	out.Reset()
	if err := run([]string{"models", "--explain", "gemini-4-carbon-high", "--home", home}, &out); err != nil {
		t.Fatalf("fyr models --explain: %v\n%s", err, out.String())
	}
	for _, want := range []string{"ID: gemini-4-carbon-high", "Subfamily:", "architecture", "Best-for:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("--explain missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := run([]string{"models", "--pick", "planner", "--home", home}, &out); err != nil {
		t.Fatalf("fyr models --pick planner: %v\n%s", err, out.String())
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Errorf("--pick planner returned empty model")
	}
	out.Reset()
	if err := run([]string{"models", "--explain", "gemini-4-carbon-high", "--pick", "builder", "--home", home}, &out); exitOf(err) != 2 {
		t.Errorf("--explain + --pick exit = %d (%v), want 2", exitOf(err), err)
	}
}

func TestVerbModelsColdCacheEnrichesPoolsOnly(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	bin := filepath.Join(tmp, "bin")
	callsPath := filepath.Join(tmp, "calls.log")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	agyScript := "#!/bin/sh\n" +
		"echo \"$1 $2\" >> \"" + callsPath + "\"\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  printf 'gemini-4-carbon-high\\tGemini 4 Carbon (High)\\nclaude-opus-5-5-high\\tClaude Opus 5.5 (High)\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  printf 'Gemini Models\\tWeekly Limit Remaining\\t80%%\\tx\\nGemini Models\\tFive Hour Limit Remaining\\t90%%\\tx\\nClaude and GPT models\\tWeekly Limit Remaining\\t55%%\\tx\\nClaude and GPT models\\tFive Hour Limit Remaining\\t75%%\\tx\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"changelog\" ]; then\n" +
		"  printf '1.6.0:\\n· Added Gemini 4 Carbon\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 0\n"
	agyPath := filepath.Join(bin, "agy")
	if err := os.WriteFile(agyPath, []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	newModelsTestEnv(t, home, agyPath)

	// Cold cache: `fyr models --json` enriches pools, keeps changelog gated on --refresh.
	var out bytes.Buffer
	if err := run([]string{"models", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("cold fyr models --json: %v\n%s", err, out.String())
	}
	var coldCat models.Catalog
	if err := json.Unmarshal(out.Bytes(), &coldCat); err != nil {
		t.Fatalf("unmarshal cold catalog: %v\n%s", err, out.String())
	}
	if len(coldCat.Pools) != 2 || coldCat.QuotaUpdatedAt == "" {
		t.Fatalf("cold cache did not enrich pools: pools=%+v quotaUpdatedAt=%q", coldCat.Pools, coldCat.QuotaUpdatedAt)
	}
	savedCold, ok, err := models.LoadCatalog(home)
	if err != nil || !ok || len(savedCold.Pools) != 2 {
		t.Fatalf("cold cache models.json missing pools: ok=%v err=%v pools=%+v", ok, err, savedCold.Pools)
	}
	callsRaw, _ := os.ReadFile(callsPath)
	if strings.Contains(string(callsRaw), "changelog") {
		t.Errorf("cold cache unexpectedly ran changelog:\n%s", callsRaw)
	}
	for _, e := range savedCold.Entries {
		if e.ChangelogNote != "" {
			t.Errorf("cold cache unexpectedly set ChangelogNote on %s: %q", e.ID, e.ChangelogNote)
		}
	}

	// Explicit --refresh enriches both changelog and pools.
	out.Reset()
	if err := run([]string{"models", "--refresh", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("refresh fyr models --json: %v\n%s", err, out.String())
	}
	callsRaw2, _ := os.ReadFile(callsPath)
	if !strings.Contains(string(callsRaw2), "changelog") {
		t.Errorf("--refresh did not invoke changelog:\n%s", callsRaw2)
	}
	var refCat models.Catalog
	if err := json.Unmarshal(out.Bytes(), &refCat); err != nil {
		t.Fatalf("unmarshal refreshed catalog: %v", err)
	}
	var gotCarbonNote string
	for _, e := range refCat.Entries {
		if e.ID == "gemini-4-carbon-high" {
			gotCarbonNote = e.ChangelogNote
		}
	}
	if !strings.Contains(gotCarbonNote, "Added Gemini 4 Carbon") || len(refCat.Pools) != 2 {
		t.Errorf("--refresh catalog mismatch: carbonNote=%q pools=%+v", gotCarbonNote, refCat.Pools)
	}
}

func TestVerbModelsPickWithoutAgyAndStderrErrors(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := newModelsTestEnv(t, home, "")

	mixed := models.Catalog{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-carbon-high", Family: "google", Tier: "pro", Status: "active"},
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, mixed); err != nil {
		t.Fatal(err)
	}
	catPath := models.CatalogPath(home)
	before, err := os.ReadFile(catPath)
	if err != nil {
		t.Fatal(err)
	}

	// Cross-family --pick without agy on PATH falls back to Gemini with FallbackReason and leaves models.json untouched.
	outStr, errStr, code := env.runCLIWithErr("models", "--pick", "judge", "--home", home)
	if code != 0 || strings.TrimSpace(outStr) != "gemini-4-carbon-high" {
		t.Fatalf("--pick judge without agy: code=%d out=%q err=%q", code, outStr, errStr)
	}
	if !strings.Contains(errStr, "agy not found on PATH") {
		t.Errorf("expected fallback reason on stderr, got %q", errStr)
	}
	outStr, errStr, code = env.runCLIWithErr("models", "--pick", "reviewer", "--json", "--home", home)
	if code != 0 || errStr != "" {
		t.Fatalf("--pick reviewer --json without agy: code=%d out=%q err=%q", code, outStr, errStr)
	}
	var rp models.RolePick
	if err := json.Unmarshal([]byte(outStr), &rp); err != nil || rp.Model != "gemini-4-carbon-high" || rp.FallbackReason == "" {
		t.Fatalf("unexpected RolePick json: err=%v rp=%+v out=%q", err, rp, outStr)
	}
	after, err := os.ReadFile(catPath)
	if err != nil || string(after) != string(before) {
		t.Errorf("read-only --pick mutated models.json")
	}

	// Explain error goes to stderr, leaving stdout clean even with --json.
	outStr, errStr, code = env.runCLIWithErr("models", "--explain", "no-such-model", "--json", "--home", home)
	if code != 1 || outStr != "" || !strings.Contains(errStr, "no entry matching") {
		t.Errorf("--explain missing: code=%d out=%q err=%q", code, outStr, errStr)
	}

	// Anthropic-only catalog without agy fails closed to stderr.
	anthOnly := models.Catalog{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Entries: []models.CatalogEntry{
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, anthOnly); err != nil {
		t.Fatal(err)
	}
	outStr, errStr, code = env.runCLIWithErr("models", "--pick", "verifier", "--json", "--home", home)
	if code != 1 || outStr != "" || !strings.Contains(errStr, "agy not found on PATH") {
		t.Errorf("Anthropic-only --pick without agy: code=%d out=%q err=%q", code, outStr, errStr)
	}

	// writesState() parity for models.
	cJudge := newCtx("models", allVerbs()["models"], &bytes.Buffer{})
	cJudge.home = home
	modelsOptsOf(cJudge).pick = "judge"
	if !cJudge.writesState() {
		t.Errorf("writesState() = false for cross-family --pick judge")
	}
	cBuilder := newCtx("models", allVerbs()["models"], &bytes.Buffer{})
	cBuilder.home = home
	modelsOptsOf(cBuilder).pick = "builder"
	if cBuilder.writesState() {
		t.Errorf("writesState() = true for read-only --pick builder with existing catalog")
	}
}

func TestVerbModelsBenchAndScoreBreakdownCLI(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := newModelsTestEnv(t, home, "")
	validResp := `{"sum":44,"go_func":"func ClampScore(v int) int { if v < 0 { return 0 }; return v }","ok":true}`
	env.setBenchRunner(func(ctx context.Context, h, agy, modelID, prompt string, timeout time.Duration) (string, error) {
		if strings.Contains(modelID, "nova") {
			return `{"sum":0,"go_func":"bad","ok":true}`, nil
		}
		return validResp, nil
	})
	seed := models.Catalog{
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
		QuotaUpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Pools:          []models.Pool{{Name: "Gemini Models", Five: 35, Week: 80}},
		Entries: []models.CatalogEntry{
			{ID: "gemini-pro-orchestrator", Family: "gemini", Tier: "pro", Status: "active", InteractiveOnly: true},
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Status: "new"},
			{ID: "gemini-5-nova-high", DisplayName: "Gemini 5 Nova (High)", Status: "new"},
			{ID: "gemini-3.8-flash-high", DisplayName: "Gemini 3.8 Flash (High)", Status: "active"},
			{ID: "gemini-2.5-flash-lite-low", DisplayName: "Gemini 2.5 Flash Lite (Low)", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, seed); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"models", "--bench", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("fyr models --bench --json: %v\n%s", err, out.String())
	}
	var rep models.BenchReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.Probed != 3 || rep.Passed != 2 || rep.Failed != 1 {
		t.Fatalf("BenchReport: err=%v rep=%+v", err, rep)
	}
	if got := rep.Picks["builder"].Model; got != "gemini-4-neon-high" {
		t.Errorf("post-bench builder = %q, want gemini-4-neon-high", got)
	}
	ms, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatalf("open metrics.db: %v", err)
	}
	evMap, err := ms.ModelEvidence(time.Time{}, time.Time{})
	_ = ms.Close()
	if err != nil || evMap["gemini-4-neon-high"].TrialRuns != 1 || evMap["gemini-4-neon-high"].TrialPass != 1 || evMap["gemini-4-neon-high"].DecayedRuns <= 0 || evMap["gemini-4-neon-high"].DecayedRuns > 0.25 {
		t.Fatalf("metrics.db neon bench evidence = %+v (err=%v)", evMap["gemini-4-neon-high"], err)
	}
	// Verify --bench stamped trials.policy_model in metrics.db (exported JSONL includes policy_model).
	expPath := filepath.Join(t.TempDir(), "export.jsonl")
	out.Reset()
	if err := run([]string{"metrics", "export", expPath, "--home", home}, &out); err != nil {
		t.Fatalf("metrics export: %v", err)
	}
	expRaw, err := os.ReadFile(expPath)
	if err != nil || !strings.Contains(string(expRaw), `"policy_model":"gemini-4-neon-high"`) {
		t.Fatalf("bench trial missing policy_model in metrics export: err=%v\n%s", err, string(expRaw))
	}
	out.Reset()
	if err := run([]string{"models", "--bench", "--model", "gemini-2.5-flash-lite-low", "--home", home}, &out); err != nil || !strings.Contains(out.String(), "PASS") || !strings.Contains(out.String(), "post=") {
		t.Fatalf("fyr models --bench --model: err=%v\n%s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"models", "--pick", "builder", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("--pick builder --json: %v", err)
	}
	var pick models.RolePick
	if err := json.Unmarshal(out.Bytes(), &pick); err != nil || pick.Model != "gemini-4-neon-high" || pick.PosteriorMean <= 0 || pick.ExploreBonus <= 0 || pick.HeadroomPenalty <= 0 || pick.DecayedRuns <= 0 {
		t.Errorf("pick JSON missing score breakdown: err=%v pick=%+v", err, pick)
	}
	out.Reset()
	if err := run([]string{"models", "--explain", "neon", "--home", home}, &out); err != nil {
		t.Fatalf("--explain neon: %v", err)
	}
	for _, want := range []string{"posterior=", "ucb1=", "headroom_penalty=", "decayed_runs="} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("--explain missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := run([]string{"models", "--home", home}, &out); err != nil || !strings.Contains(out.String(), "SCORE (POST/UCB/PEN)") {
		t.Fatalf("fyr models table: err=%v\n%s", err, out.String())
	}
	for _, bad := range [][]string{
		{"models", "--model", "gemini-4-neon-high", "--home", home},
		{"models", "--max", "2", "--home", home},
		{"models", "--bench", "--max", "0", "--home", home},
		{"models", "--bench", "--pick", "builder", "--home", home},
	} {
		out.Reset()
		if code := exitOf(run(bad, &out)); code != 2 {
			t.Errorf("%v: exit=%d, want 2", bad, code)
		}
	}
	if _, errStr, code := env.runCLIWithErr("models", "--bench", "--model", "gemini-pro-orchestrator", "--home", home); code != 1 || !strings.Contains(errStr, "interactive-only") {
		t.Errorf("--bench interactive orchestrator: code=%d err=%q, want exit 1", code, errStr)
	}
}

func TestVerbModelsDeprecatedTierWarning(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := newModelsTestEnv(t, home, "")
	now := time.Now().UTC().Truncate(time.Second)

	seed := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Add(-time.Minute).Format(time.RFC3339),
		Pools: []models.Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
		},
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-carbon-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.8-flash-high", Family: "gemini", Tier: "flash", Effort: "high", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, seed); err != nil {
		t.Fatal(err)
	}

	// 1. `--pick builder --tier flash` succeeds, ignores --tier (picks role-only gemini-4-carbon-high),
	// and prints a single-line deprecation warning to stderr.
	outStr, errStr, code := env.runCLIWithErr("models", "--pick", "builder", "--tier", "flash", "--home", home)
	if code != 0 {
		t.Fatalf("--pick builder --tier flash: code=%d out=%q err=%q, want exit 0", code, outStr, errStr)
	}
	if got := strings.TrimSpace(outStr); got != "gemini-4-carbon-high" {
		t.Fatalf("--pick builder --tier flash stdout = %q, want gemini-4-carbon-high", got)
	}
	errLines := strings.Split(strings.TrimSpace(errStr), "\n")
	if len(errLines) != 1 || !strings.Contains(strings.ToLower(errLines[0]), "deprecated") || !strings.Contains(errLines[0], "--tier") {
		t.Fatalf("expected 1-line --tier deprecation warning on stderr, got %q", errStr)
	}

	// 2. `--json` keeps stdout clean JSON while still writing the 1-line warning to stderr.
	outStr, errStr, code = env.runCLIWithErr("models", "--pick", "builder", "--tier", "flash", "--json", "--home", home)
	if code != 0 {
		t.Fatalf("--pick builder --tier flash --json: code=%d out=%q err=%q", code, outStr, errStr)
	}
	var rp models.RolePick
	if err := json.Unmarshal([]byte(outStr), &rp); err != nil || rp.Model != "gemini-4-carbon-high" {
		t.Fatalf("json RolePick mismatch: err=%v rp=%+v out=%q", err, rp, outStr)
	}
	if !strings.Contains(strings.ToLower(errStr), "deprecated") {
		t.Fatalf("expected deprecation warning on stderr with --json, got %q", errStr)
	}

	// 3. Omitting `--tier` produces no deprecation warning on stderr.
	outStr, errStr, code = env.runCLIWithErr("models", "--pick", "builder", "--home", home)
	if code != 0 || strings.TrimSpace(outStr) != "gemini-4-carbon-high" || errStr != "" {
		t.Fatalf("--pick builder without --tier: code=%d out=%q err=%q", code, outStr, errStr)
	}
}

type mockRankFeedState struct {
	mu          sync.Mutex
	etag        string
	statusCode  int
	novaPrior   float64
	novaInput   float64
	novaOutput  float64
	novaContext int64
	sleep       time.Duration
	changesHits atomic.Int32
	compHits    atomic.Int32
	rankIdxHits atomic.Int32
	totalHits   atomic.Int32
}

func newMockRankFeedServer(t *testing.T, st *mockRankFeedState) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.totalHits.Add(1)
		st.mu.Lock()
		etag, status, prior, inP, outP, ctxWin, delay := st.etag, st.statusCode, st.novaPrior, st.novaInput, st.novaOutput, st.novaContext, st.sleep
		st.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 && status != http.StatusOK {
			http.Error(w, "upstream failure", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/changes":
			st.changesHits.Add(1)
			if etag != "" {
				w.Header().Set("ETag", etag)
				if r.Header.Get("If-None-Match") == etag {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
			_, _ = w.Write([]byte(`{"schemaVersion":1}`))
		case "/api/models/comparison":
			st.compHits.Add(1)
			payload := map[string]any{
				"models": []map[string]any{
					{
						"id": "self-nova", "modelId": "gemini-5-nova", "creatorId": "google",
						"hostingProviderId": "google", "provider": "Google",
						"input": inP, "output": outP, "speed": 140.0, "context": ctxWin,
					},
					{
						"id": "self-zephyr", "modelId": "gemini-5-zephyr", "creatorId": "google",
						"hostingProviderId": "google", "provider": "Google",
						"input": 3.0, "output": 15.0, "speed": 140.0, "context": 1000000,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(payload)
		case "/api/rank-index":
			st.rankIdxHits.Add(1)
			payload := map[string]any{
				"version": "2026-12", "calculatedAt": "2026-12-20T00:00:00Z",
				"scores": []map[string]any{
					{"modelId": "gemini-5-nova", "score": prior * 100, "rank": 1, "coverage": 4, "status": "complete"},
					{"modelId": "gemini-5-zephyr", "score": 45.0, "rank": 5, "coverage": 4, "status": "complete"},
				},
				"components": []map[string]any{
					{"modelId": "gemini-5-nova", "key": "agentic", "weight": 0.20, "normalizedScore": prior * 100},
					{"modelId": "gemini-5-nova", "key": "terminal", "weight": 0.15, "normalizedScore": prior * 100},
					{"modelId": "gemini-5-nova", "key": "reasoning", "weight": 0.10, "normalizedScore": prior * 100},
					{"modelId": "gemini-5-nova", "key": "coding", "weight": 0.05, "normalizedScore": prior * 100},
					{"modelId": "gemini-5-zephyr", "key": "agentic", "weight": 0.20, "normalizedScore": 45.0},
					{"modelId": "gemini-5-zephyr", "key": "terminal", "weight": 0.15, "normalizedScore": 45.0},
					{"modelId": "gemini-5-zephyr", "key": "reasoning", "weight": 0.10, "normalizedScore": 45.0},
					{"modelId": "gemini-5-zephyr", "key": "coding", "weight": 0.05, "normalizedScore": 45.0},
				},
			}
			_ = json.NewEncoder(w).Encode(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setupRankFeedTestEnv(t *testing.T, srvURL string, nowFn func() time.Time) (home, bin string) {
	t.Helper()
	tmp := t.TempDir()
	home = filepath.Join(tmp, "home")
	bin = filepath.Join(tmp, "bin")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	modelsList := "gemini-5-nova-high\tGemini 5 Nova (High)\n" +
		"gemini-5-zephyr-high\tGemini 5 Zephyr (High)\n"
	usageOut := "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n"
	agyScript := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then printf '%s' '" + modelsList + "'; exit 0; fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then printf '%s' '" + usageOut + "'; exit 0; fi\n" +
		"exit 0\n"
	agyPath := filepath.Join(bin, "agy")
	if err := os.WriteFile(agyPath, []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	newModelsTestEnv(t, home, agyPath)
	t.Cleanup(withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{models.EnvOffline: ""}
	}))
	withOpsTestOverride(t, home, opsTestOverride{
		rankFeedBaseURL: srvURL,
		rankFeedNow:     nowFn,
		rankFeedTTL:     24 * time.Hour,
	})
	return home, bin
}

func findCatalogEntryByID(t *testing.T, entries []models.CatalogEntry, id string) models.CatalogEntry {
	t.Helper()
	for _, e := range entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("entry %q not found in %d catalog entries", id, len(entries))
	return models.CatalogEntry{}
}

func TestVerbModelsRankFeedAndOfflineCLI(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := &mockRankFeedState{
		etag: `"v1"`, novaPrior: 0.90, novaInput: 3.0, novaOutput: 15.0, novaContext: 1000000,
	}
	srv := newMockRankFeedServer(t, st)
	home, _ := setupRankFeedTestEnv(t, srv.URL, func() time.Time { return now })

	// 1. Cold --pick builder (!CatalogExists): ZERO Rank HTTP hits.
	var out bytes.Buffer
	if err := run([]string{"models", "--pick", "builder", "--home", home}, &out); err != nil {
		t.Fatalf("cold --pick builder: %v\n%s", err, out.String())
	}
	if hits := st.totalHits.Load(); hits != 0 {
		t.Fatalf("cold --pick made %d HTTP hits, want 0", hits)
	}

	// 2. Warm --pick builder (even without rank cache or with --refresh): ZERO Rank HTTP hits.
	out.Reset()
	if err := run([]string{"models", "--pick", "builder", "--home", home}, &out); err != nil {
		t.Fatalf("warm --pick builder: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"models", "--pick", "builder", "--refresh", "--home", home}, &out); err != nil {
		t.Fatalf("--pick builder --refresh: %v\n%s", err, out.String())
	}
	if hits := st.totalHits.Load(); hits != 0 {
		t.Fatalf("warm/--refresh --pick made %d HTTP hits, want 0", hits)
	}

	// 3. --refresh --offline and FYR_OFFLINE=1: ZERO Rank HTTP hits.
	out.Reset()
	if err := run([]string{"models", "--refresh", "--offline", "--home", home}, &out); err != nil {
		t.Fatalf("--refresh --offline: %v\n%s", err, out.String())
	}
	if hits := st.totalHits.Load(); hits != 0 {
		t.Fatalf("--refresh --offline made %d HTTP hits, want 0", hits)
	}
	restoreOffline := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{models.EnvOffline: "1"}
	})
	out.Reset()
	if err := run([]string{"models", "--refresh", "--home", home}, &out); err != nil {
		restoreOffline()
		t.Fatalf("--refresh with FYR_OFFLINE=1: %v\n%s", err, out.String())
	}
	restoreOffline()
	if hits := st.totalHits.Load(); hits != 0 {
		t.Fatalf("FYR_OFFLINE=1 made %d HTTP hits, want 0", hits)
	}

	// 4. --refresh populates models-rank-cache.json and models.json with Rank prior & metadata.
	out.Reset()
	if err := run([]string{"models", "--refresh", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("--refresh --json: %v\n%s", err, out.String())
	}
	if st.changesHits.Load() != 1 || st.compHits.Load() != 1 || st.rankIdxHits.Load() != 1 {
		t.Fatalf("expected 1 hit each to changes/comparison/rank-index, got %d/%d/%d",
			st.changesHits.Load(), st.compHits.Load(), st.rankIdxHits.Load())
	}
	var cat models.Catalog
	if err := json.Unmarshal(out.Bytes(), &cat); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	nova := findCatalogEntryByID(t, cat.Entries, "gemini-5-nova-high")
	if nova.MetadataSource != "rank" || nova.ContextWindow != 1000000 || nova.ExternalPrior == nil || *nova.ExternalPrior < 0.80 {
		t.Fatalf("nova after --refresh = %+v, want rank metadata + 1M ctx + ~0.82 prior", nova)
	}

	// 5. Interactive `fyr models` within 24h TTL: ZERO additional HTTP hits (TTL skip).
	now = now.Add(6 * time.Hour)
	hitsBefore := st.totalHits.Load()
	out.Reset()
	if err := run([]string{"models", "--home", home}, &out); err != nil {
		t.Fatalf("interactive fyr models within TTL: %v\n%s", err, out.String())
	}
	if st.totalHits.Load() != hitsBefore {
		t.Fatalf("TTL skip failed: hits grew from %d to %d", hitsBefore, st.totalHits.Load())
	}

	// 6. Advance >24h with same ETag -> 304 Not Modified (1 hit to /api/changes, 0 to comparison/rank-index).
	now = now.Add(25 * time.Hour)
	compBefore, idxBefore := st.compHits.Load(), st.rankIdxHits.Load()
	out.Reset()
	if err := run([]string{"models", "--home", home}, &out); err != nil {
		t.Fatalf("interactive fyr models 304: %v\n%s", err, out.String())
	}
	if st.changesHits.Load() != 2 || st.compHits.Load() != compBefore || st.rankIdxHits.Load() != idxBefore {
		t.Fatalf("304 check mismatch: changes=%d comp=%d (was %d) idx=%d (was %d)",
			st.changesHits.Load(), st.compHits.Load(), compBefore, st.rankIdxHits.Load(), idxBefore)
	}

	// 7. Advance >24h with new ETag & updated prior -> interactive `fyr models` persists fresh priors to models.json
	// so a subsequent zero-network `--pick` sees the updated prior!
	now = now.Add(25 * time.Hour)
	st.mu.Lock()
	st.etag = `"v2"`
	st.novaPrior = 0.25 // drop nova below zephyr (0.45)
	st.mu.Unlock()
	out.Reset()
	if err := run([]string{"models", "--home", home}, &out); err != nil {
		t.Fatalf("interactive fyr models v2 refresh: %v\n%s", err, out.String())
	}
	savedCat, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog after interactive refresh: ok=%v err=%v", ok, err)
	}
	novaV2 := findCatalogEntryByID(t, savedCat.Entries, "gemini-5-nova-high")
	if novaV2.ExternalPrior == nil || *novaV2.ExternalPrior > 0.65 {
		t.Fatalf("persisted models.json did not update nova prior: %+v", novaV2)
	}
	// Verify zero-network --pick uses persisted priors with zero HTTP hits.
	hitsBeforePick := st.totalHits.Load()
	out.Reset()
	if err := run([]string{"models", "--pick", "builder", "--home", home}, &out); err != nil {
		t.Fatalf("zero-network --pick after interactive persist: %v", err)
	}
	if st.totalHits.Load() != hitsBeforePick {
		t.Fatalf("--pick after interactive persist made HTTP hits")
	}
	if got := strings.TrimSpace(out.String()); got != "gemini-5-zephyr-high" {
		t.Errorf("--pick builder after interactive persist = %q, want gemini-5-zephyr-high", got)
	}

	// 8. 500 error fail-open + failure backoff: --refresh succeeds via agy, preserves cached models,
	// records last_error, and subsequent interactive `fyr models` within 24h makes 0 HTTP hits.
	now = now.Add(25 * time.Hour)
	st.mu.Lock()
	st.statusCode = http.StatusInternalServerError
	st.mu.Unlock()
	out.Reset()
	if err := run([]string{"models", "--refresh", "--home", home}, &out); err != nil {
		t.Fatalf("--refresh on 500 should fail-open: %v\n%s", err, out.String())
	}
	rcAfter500, ok, err := models.LoadRankCache(home)
	if err != nil || !ok || len(rcAfter500.Models) == 0 || rcAfter500.LastError == "" {
		t.Fatalf("rank cache after 500 mismatch: ok=%v err=%v models=%d lastErr=%q",
			ok, err, len(rcAfter500.Models), rcAfter500.LastError)
	}
	hitsAfter500 := st.totalHits.Load()
	now = now.Add(2 * time.Hour)
	out.Reset()
	if err := run([]string{"models", "--home", home}, &out); err != nil {
		t.Fatalf("interactive fyr models during failure backoff: %v", err)
	}
	if st.totalHits.Load() != hitsAfter500 {
		t.Fatalf("failure backoff violated: hits grew from %d to %d", hitsAfter500, st.totalHits.Load())
	}

	// 9. Timeout fail-open: short client timeout still succeeds via agy without failing --refresh.
	opsKey := cliHomeKey(home)
	prevOps, _ := opsTestHomes.Load(opsKey)
	shortOv := prevOps.(opsTestOverride)
	shortOv.rankFeedHTTPClient = &http.Client{Timeout: 50 * time.Millisecond}
	opsTestHomes.Store(opsKey, shortOv)
	st.mu.Lock()
	st.statusCode = http.StatusOK
	st.sleep = 300 * time.Millisecond
	st.mu.Unlock()
	out.Reset()
	if err := run([]string{"models", "--refresh", "--home", home}, &out); err != nil {
		opsTestHomes.Store(opsKey, prevOps)
		t.Fatalf("--refresh on timeout should fail-open: %v\n%s", err, out.String())
	}
	opsTestHomes.Store(opsKey, prevOps)
	st.mu.Lock()
	st.sleep = 0
	st.etag = `"v3"`
	st.novaPrior = 0.88
	st.mu.Unlock()

	// 10. Local models-overrides.json precedence survives --refresh above Rank feed.
	ovPath := models.OverridesPath(home)
	ovJSON := `{"models":{"gemini-5-nova-high":{"class":"light","context_window":128000,"external_prior":0.94}}}`
	if err := os.WriteFile(ovPath, []byte(ovJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"models", "--refresh", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("--refresh with overrides: %v\n%s", err, out.String())
	}
	var ovCat models.Catalog
	if err := json.Unmarshal(out.Bytes(), &ovCat); err != nil {
		t.Fatalf("unmarshal override catalog: %v", err)
	}
	novaOv := findCatalogEntryByID(t, ovCat.Entries, "gemini-5-nova-high")
	if novaOv.MetadataSource != "override" || novaOv.Class != "light" || novaOv.ContextWindow != 128000 || novaOv.ExternalPrior == nil || *novaOv.ExternalPrior != 0.94 {
		t.Fatalf("override precedence lost across --refresh: %+v", novaOv)
	}

	// 10b. Warm-cache --offline honors live models-overrides.json edits and fails closed on invalid/0644 overrides.
	hitsWarm := st.totalHits.Load()
	warmOvJSON := `{"models":{"gemini-5-nova-high":{"class":"frontier","context_window":320000,"external_prior":0.91}}}`
	if err := os.WriteFile(ovPath, []byte(warmOvJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"models", "--offline", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("warm --offline with updated override: %v\n%s", err, out.String())
	}
	if st.totalHits.Load() != hitsWarm {
		t.Fatalf("warm --offline made HTTP hits")
	}
	var warmCat models.Catalog
	if err := json.Unmarshal(out.Bytes(), &warmCat); err != nil {
		t.Fatalf("unmarshal warm override catalog: %v", err)
	}
	novaWarm := findCatalogEntryByID(t, warmCat.Entries, "gemini-5-nova-high")
	if novaWarm.MetadataSource != "override" || novaWarm.Class != "frontier" || novaWarm.ContextWindow != 320000 || novaWarm.ExternalPrior == nil || *novaWarm.ExternalPrior != 0.91 {
		t.Fatalf("warm --offline ignored live override edit: %+v", novaWarm)
	}
	if err := os.Chmod(ovPath, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := exitOf(run([]string{"models", "--offline", "--home", home}, &out)); code != 1 {
		t.Fatalf("warm --offline with 0644 models-overrides.json: exit=%d, want 1", code)
	}
	out.Reset()
	if code := exitOf(run([]string{"models", "--pick", "builder", "--home", home}, &out)); code != 1 {
		t.Fatalf("warm --pick with 0644 models-overrides.json: exit=%d, want 1", code)
	}
	out.Reset()
	if code := exitOf(run([]string{"models", "--pick", "judge", "--panel", "3", "--home", home}, &out)); code != 1 {
		t.Fatalf("warm --pick --panel 3 with 0644 models-overrides.json: exit=%d, want 1", code)
	}

	// 10c. Warm --pick honors live models-overrides.json edits with zero HTTP hits
	// and preserves persisted empirical evidence from models.json.
	livePickOv := `{"models":{"gemini-5-nova-high":{"class":"frontier","external_prior":0.95,"best_for":["coding","builder"],"avoid_for":[]},"gemini-4-neon-high":{"avoid_for":["builder"]}}}`
	if err := os.WriteFile(ovPath, []byte(livePickOv), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ovPath, 0o600); err != nil {
		t.Fatal(err)
	}
	// Seed non-zero persisted evidence on gemini-5-nova-high in models.json to confirm warm --pick preserves it.
	persistedCat, okCat, errCat := models.LoadCatalog(home)
	if errCat != nil || !okCat {
		t.Fatalf("LoadCatalog before warm --pick evidence check: ok=%v err=%v", okCat, errCat)
	}
	for i := range persistedCat.Entries {
		if persistedCat.Entries[i].ID == "gemini-5-nova-high" {
			persistedCat.Entries[i].Evidence = models.ModelEvidence{DecayedRuns: 5.0, DecayedSuccesses: 4.5, EvalRuns: 5, EvalPass: 5}
		}
	}
	if err := models.SaveCatalog(home, persistedCat); err != nil {
		t.Fatal(err)
	}
	hitsBeforeWarmPick := st.totalHits.Load()
	out.Reset()
	if err := run([]string{"models", "--pick", "builder", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("warm --pick builder with live override: %v\n%s", err, out.String())
	}
	if st.totalHits.Load() != hitsBeforeWarmPick {
		t.Fatalf("warm --pick made HTTP hits")
	}
	var warmPick models.RolePick
	if err := json.Unmarshal(out.Bytes(), &warmPick); err != nil {
		t.Fatalf("unmarshal warm --pick JSON: %v\n%s", err, out.String())
	}
	if warmPick.Model != "gemini-5-nova-high" || warmPick.DecayedRuns < 4.9 {
		t.Fatalf("warm --pick did not apply live override or dropped cached evidence: %+v", warmPick)
	}

	if err := os.WriteFile(ovPath, []byte(ovJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ovPath, 0o600); err != nil {
		t.Fatal(err)
	}

	// 11. Interactive --explain honors --offline (0 hits) and triggers due refresh when online.
	now = now.Add(25 * time.Hour)
	hitsBeforeExplain := st.totalHits.Load()
	out.Reset()
	if err := run([]string{"models", "--explain", "gemini-5-nova-high", "--offline", "--home", home}, &out); err != nil {
		t.Fatalf("--explain --offline: %v\n%s", err, out.String())
	}
	if st.totalHits.Load() != hitsBeforeExplain {
		t.Fatalf("--explain --offline made HTTP hits")
	}
	out.Reset()
	if err := run([]string{"models", "--explain", "gemini-5-nova-high", "--home", home}, &out); err != nil {
		t.Fatalf("--explain due refresh: %v\n%s", err, out.String())
	}
	if st.totalHits.Load() <= hitsBeforeExplain {
		t.Fatalf("--explain past 24h TTL did not check Rank feed")
	}

	// 12. Real-home guard stays intact for dev builds without --home (exit 2).
	for _, unflagged := range [][]string{
		{"models", "--offline"},
		{"models", "policy", "set", "--rank-feed", "off"},
	} {
		out.Reset()
		if code := exitOf(run(unflagged, &out)); code != 2 {
			t.Errorf("unflagged %v: exit=%d, want 2\n%s", unflagged, code, out.String())
		}
	}
}

func TestRefreshModelsBestEffortRankFeedPolicyAndOffline(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := &mockRankFeedState{
		etag: `"auto-v1"`, novaPrior: 0.91, novaInput: 0.4, novaOutput: 1.6, novaContext: 1000000,
	}
	srv := newMockRankFeedServer(t, st)
	home, _ := setupRankFeedTestEnv(t, srv.URL, func() time.Time { return now })

	// 1. FYR_OFFLINE=1 suppresses Rank HTTP while still refreshing models.json via agy.
	restoreOffline := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{models.EnvOffline: "1"}
	})
	refreshModelsBestEffort(context.Background(), home)
	restoreOffline()
	if st.totalHits.Load() != 0 {
		t.Fatalf("refreshModelsBestEffort under FYR_OFFLINE=1 made %d HTTP hits, want 0", st.totalHits.Load())
	}
	if !models.CatalogExists(home) {
		t.Fatalf("refreshModelsBestEffort under FYR_OFFLINE=1 did not create models.json")
	}

	// 2. rank_feed: "off" in models-policy.json suppresses Rank HTTP.
	var out bytes.Buffer
	if err := run([]string{"models", "policy", "set", "--rank-feed", "off", "--home", home}, &out); err != nil {
		t.Fatalf("policy set --rank-feed off: %v", err)
	}
	refreshModelsBestEffort(context.Background(), home)
	if st.totalHits.Load() != 0 {
		t.Fatalf("refreshModelsBestEffort with rank_feed:off made %d HTTP hits, want 0", st.totalHits.Load())
	}

	// 3. Corrupt models-policy.json skips fail-closed (0 HTTP hits).
	if err := os.WriteFile(models.PolicyPath(home), []byte(`{"bad_field":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	refreshModelsBestEffort(context.Background(), home)
	if st.totalHits.Load() != 0 {
		t.Fatalf("refreshModelsBestEffort with corrupt policy made %d HTTP hits, want 0", st.totalHits.Load())
	}

	// 4. Valid policy (auto) with due Rank cache fetches Rank feed and writes Rank metadata into models.json.
	if err := models.ResetPolicy(home); err != nil {
		t.Fatal(err)
	}
	refreshModelsBestEffort(context.Background(), home)
	if st.changesHits.Load() != 1 || st.compHits.Load() != 1 || st.rankIdxHits.Load() != 1 {
		t.Fatalf("refreshModelsBestEffort normal run hits=%d/%d/%d, want 1/1/1",
			st.changesHits.Load(), st.compHits.Load(), st.rankIdxHits.Load())
	}
	cat, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		t.Fatalf("LoadCatalog after refreshModelsBestEffort: ok=%v err=%v", ok, err)
	}
	nova := findCatalogEntryByID(t, cat.Entries, "gemini-5-nova-high")
	if nova.MetadataSource != "rank" || nova.ContextWindow != 1000000 {
		t.Fatalf("nova after refreshModelsBestEffort = %+v, want rank metadata", nova)
	}
}

func TestModelsHomeTestOverrideIsolation(t *testing.T) {
	t.Parallel()
	homeA, homeB, homeUnset := t.TempDir(), t.TempDir(), t.TempDir()
	var bufA bytes.Buffer
	cleanupA := setModelsTestOverride(homeA, modelsTestOverride{
		agySet:  true,
		agyPath: "/fake/bin/agy-a",
		stderr:  &bufA,
	})
	cleanupB := setModelsTestOverride(homeB, modelsTestOverride{
		agySet:  true,
		agyPath: "",
	})
	defer cleanupB()

	// Must-pass: homeA resolves injected agyPath and per-home stderr writer.
	if got := resolveModelsAgy(homeA); got != "/fake/bin/agy-a" {
		t.Fatalf("resolveModelsAgy(homeA) = %q, want /fake/bin/agy-a", got)
	}
	if got := modelsStderr(homeA); got != &bufA {
		t.Fatalf("modelsStderr(homeA) did not return injected buffer")
	}

	// Must-fail / isolation: homeB resolves empty agyPath regardless of ambient PATH,
	// and unregistered home does not inherit homeA's overrides.
	if got := resolveModelsAgy(homeB); got != "" {
		t.Fatalf("resolveModelsAgy(homeB) = %q, want empty", got)
	}
	if got := resolveModelsAgy(homeUnset); got == "/fake/bin/agy-a" {
		t.Fatalf("unregistered home leaked homeA agyPath: %q", got)
	}
	if got := modelsStderr(homeUnset); got == &bufA {
		t.Fatalf("unregistered home leaked homeA stderr writer")
	}

	// Cleanup removes override cleanly.
	cleanupA()
	if got := resolveModelsAgy(homeA); got == "/fake/bin/agy-a" {
		t.Fatalf("homeA override survived cleanup: %q", got)
	}
}
