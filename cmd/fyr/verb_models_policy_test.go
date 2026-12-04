package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func TestVerbModelsPolicyCLIAndBenchRuns(t *testing.T) {
	home, emptyBin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)
	now := time.Now().UTC().Truncate(time.Second)

	// 1. writesState parity for policy subcommands and --bench.
	checkWrites := func(args []string, want bool) {
		t.Helper()
		c := newCtx("models", allVerbs()["models"], &bytes.Buffer{})
		c.home = home
		if stop, err := c.parse(allVerbs()["models"], args); stop || err != nil {
			t.Fatalf("parse %v: stop=%v err=%v", args, stop, err)
		}
		if got := c.writesState(); got != want {
			t.Errorf("writesState(%v) = %v, want %v", args, got, want)
		}
	}
	checkWrites([]string{"policy", "show"}, false)
	checkWrites([]string{"policy", "set", "--failover", "warn"}, true)
	checkWrites([]string{"policy", "reset"}, true)
	checkWrites([]string{"--bench"}, true)

	// 2. policy show defaults (text + JSON) without models.json present.
	var out bytes.Buffer
	if err := run([]string{"models", "policy", "show", "--home", home}, &out); err != nil {
		t.Fatalf("policy show text: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "defaults") || !strings.Contains(out.String(), "cross_family") {
		t.Errorf("policy show text unexpected:\n%s", out.String())
	}
	out.Reset()
	if err := run([]string{"models", "policy", "show", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("policy show json: %v\n%s", err, out.String())
	}
	var gotPol models.Policy
	if err := json.Unmarshal(out.Bytes(), &gotPol); err != nil || gotPol.FailoverPolicy != "strict" || gotPol.DiversityMode != "cross_family" {
		t.Fatalf("policy show json = (%+v, %v)", gotPol, err)
	}

	// 3. policy set round-trip (disable/enable, diversity, shedding, role preference, clear-role).
	out.Reset()
	if err := run([]string{
		"models", "policy", "set",
		"--disable-family", "anthropic",
		"--diversity", "cross_subfamily",
		"--soft-shed", "45", "--hard-shed", "15",
		"--role", "judge", "--subfamily", "alpha", "--effort", "xhigh",
		"--json", "--home", home,
	}, &out); err != nil {
		t.Fatalf("policy set: %v\n%s", err, out.String())
	}
	if err := json.Unmarshal(out.Bytes(), &gotPol); err != nil ||
		len(gotPol.DisabledFamilies) != 1 || gotPol.DisabledFamilies[0] != "anthropic" ||
		gotPol.DiversityMode != "cross_subfamily" ||
		gotPol.QuotaShedding.SoftHeadroomPct != 45 || gotPol.QuotaShedding.HardHeadroomPct != 15 ||
		gotPol.RolePreferences["judge"] != (models.RolePreference{Subfamily: "alpha", Effort: "xhigh"}) {
		t.Fatalf("policy set json mismatch: err=%v pol=%+v", err, gotPol)
	}

	// Seed catalog with two Gemini subfamilies, flash xhigh, and Anthropic.
	seed := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Add(-time.Minute).Format(time.RFC3339),
		Pools: []models.Pool{
			{Name: "Gemini Models", Five: 80, Week: 80},
			{Name: "Claude and GPT models", Five: 80, Week: 80},
		},
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
			{ID: "gemini-4-alpha-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-4-beta-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active"},
			{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.8-flash-xhigh", Family: "gemini", Tier: "flash", Effort: "xhigh", Status: "active"},
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, seed); err != nil {
		t.Fatal(err)
	}

	// 4. --pick --caller-model --json flips cross_subfamily and emits extended provenance fields.
	out.Reset()
	if err := run([]string{"models", "--pick", "judge", "--caller-model", "gemini-4-alpha-high", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("--pick judge --caller-model: %v\n%s", err, out.String())
	}
	var rp models.RolePick
	if err := json.Unmarshal(out.Bytes(), &rp); err != nil ||
		rp.Model != "gemini-4-beta-xhigh" || rp.Family != "gemini" || rp.Subfamily != "beta" ||
		rp.DiversityMode != "cross_subfamily" || rp.DiversitySatisfied != "cross_subfamily" || rp.ShedTier != "none" {
		t.Fatalf("--pick extended RolePick mismatch: err=%v rp=%+v", err, rp)
	}

	// --exclude-family gemini with anthropic already disabled -> strict ErrAllPoolsExhausted exit 1.
	if outStr, errStr, code := runCLIWithErr("models", "--pick", "builder", "--exclude-family", "gemini", "--home", home); code != 1 || outStr != "" || !strings.Contains(errStr, "exhausted") {
		t.Errorf("--exclude-family all blocked: code=%d out=%q err=%q", code, outStr, errStr)
	}

	// Strict --bench --model on disabled family -> exit 1.
	if outStr, errStr, code := runCLIWithErr("models", "--bench", "--model", "claude-opus-5-5-high", "--home", home); code != 1 || outStr != "" || !strings.Contains(errStr, "disabled family") {
		t.Errorf("--bench --model disabled under strict: code=%d out=%q err=%q", code, outStr, errStr)
	}

	// --explain prints role_effort_penalty when > 0 and omits it when == 0.
	out.Reset()
	if err := run([]string{"models", "--explain", "gemini-3.8-flash-xhigh", "--home", home}, &out); err != nil {
		t.Fatalf("--explain flash xhigh: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "role_effort_penalty=0.200") {
		t.Errorf("--explain flash xhigh missing role_effort_penalty=0.200:\n%s", out.String())
	}
	out.Reset()
	if err := run([]string{"models", "--explain", "gemini-4-alpha-high", "--home", home}, &out); err != nil {
		t.Fatalf("--explain alpha high: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "role_effort_penalty") {
		t.Errorf("--explain alpha high unexpectedly printed role_effort_penalty:\n%s", out.String())
	}

	// Clear role + re-enable anthropic.
	out.Reset()
	if err := run([]string{"models", "policy", "set", "--clear-role", "judge", "--enable-family", "anthropic", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("policy set clear/enable: %v\n%s", err, out.String())
	}
	var clearedPol models.Policy
	if err := json.Unmarshal(out.Bytes(), &clearedPol); err != nil || len(clearedPol.DisabledFamilies) != 0 || len(clearedPol.RolePreferences) != 0 {
		t.Fatalf("after clear/enable: err=%v pol=%+v", err, clearedPol)
	}
	if loaded, ok, err := models.LoadPolicy(home); err != nil || !ok || len(loaded.DisabledFamilies) != 0 || len(loaded.RolePreferences) != 0 {
		t.Fatalf("LoadPolicy after clear/enable = (%+v, %v, %v)", loaded, ok, err)
	}

	// 5. --bench --runs 2 executes 2 probes per target.
	oldBench := models.BenchRunnerFunc
	t.Cleanup(func() { models.BenchRunnerFunc = oldBench })
	validResp := `{"sum":44,"go_func":"func ClampScore(v int) int { if v < 0 { return 0 }; return v }","ok":true}`
	models.BenchRunnerFunc = func(context.Context, string, string, string, string, time.Duration) (string, error) {
		return validResp, nil
	}
	out.Reset()
	if err := run([]string{"models", "--bench", "--model", "gemini-4-alpha-high", "--runs", "2", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("--bench --runs 2: %v\n%s", err, out.String())
	}
	var rep models.BenchReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.Probed != 2 || rep.Passed != 2 {
		t.Fatalf("--bench --runs 2 report = (%+v, %v)", rep, err)
	}

	// 6. Usage errors exit 2 (including empty-string policy flags and invalid --caller-model).
	for _, bad := range [][]string{
		{"models", "stray", "--home", home},
		{"models", "policy", "--home", home},
		{"models", "policy", "bogus", "--home", home},
		{"models", "policy", "show", "extra", "--home", home},
		{"models", "policy", "show", "--disable-family", "anthropic", "--home", home},
		{"models", "policy", "show", "--pick", "builder", "--home", home},
		{"models", "policy", "reset", "--failover", "warn", "--home", home},
		{"models", "policy", "set", "--home", home},
		{"models", "policy", "set", "--subfamily", "alpha", "--home", home},
		{"models", "policy", "set", "--effort", "high", "--home", home},
		{"models", "policy", "set", "--role", "builder", "--home", home},
		{"models", "policy", "set", "--failover", "", "--home", home},
		{"models", "policy", "set", "--diversity", "", "--home", home},
		{"models", "policy", "set", "--clear-role", "", "--home", home},
		{"models", "policy", "set", "--role", "", "--effort", "high", "--home", home},
		{"models", "policy", "set", "--failover", "invalid", "--home", home},
		{"models", "policy", "set", "--soft-shed", "10", "--hard-shed", "30", "--home", home},
		{"models", "--disable-family", "anthropic", "--home", home},
		{"models", "--caller-model", "gemini-4-alpha-high", "--home", home},
		{"models", "--pick", "judge", "--caller-model", "", "--home", home},
		{"models", "--pick", "judge", "--caller-model", "../evil", "--home", home},
		{"models", "--pick", "judge", "--caller-model", "bad model", "--home", home},
		{"models", "--exclude-family", "anthropic", "--home", home},
		{"models", "--runs", "2", "--home", home},
		{"models", "--bench", "--runs", "0", "--home", home},
		{"models", "--bench", "--runs", "6", "--home", home},
	} {
		var errOut bytes.Buffer
		if code := exitOf(run(bad, &errOut)); code != 2 {
			t.Errorf("%v: exit=%d, want 2\n%s", bad, code, errOut.String())
		}
	}

	// 7. Corrupt models-policy.json fails closed exit 1 on show/set/pick/bench, while policy reset recovers exit 0.
	if err := os.WriteFile(models.PolicyPath(home), []byte(`{"unknown":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, failArgs := range [][]string{
		{"models", "policy", "show", "--home", home},
		{"models", "policy", "set", "--failover", "warn", "--home", home},
		{"models", "--pick", "builder", "--home", home},
		{"models", "--bench", "--home", home},
	} {
		if _, errStr, code := runCLIWithErr(failArgs...); code != 1 || errStr == "" {
			t.Errorf("corrupt policy %v: code=%d err=%q, want exit 1", failArgs, code, errStr)
		}
	}
	out.Reset()
	if err := run([]string{"models", "policy", "reset", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("policy reset recovery: %v\n%s", err, out.String())
	}
	if _, ok, err := models.LoadPolicy(home); err != nil || ok {
		t.Fatalf("LoadPolicy after CLI reset = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestVerbModelsPolicySuggestCLIAndReportPointer(t *testing.T) {
	home, emptyBin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)
	now := time.Now().UTC().Truncate(time.Second)

	// 1. writesState must be false for `policy suggest`.
	c := newCtx("models", allVerbs()["models"], &bytes.Buffer{})
	c.home = home
	if stop, err := c.parse(allVerbs()["models"], []string{"policy", "suggest", "--json"}); stop || err != nil {
		t.Fatalf("parse policy suggest: stop=%v err=%v", stop, err)
	}
	if c.writesState() {
		t.Fatal("writesState(policy suggest) = true, want false")
	}

	// 2. Empty home (no catalog, no metrics.db, no policy) exits 0 and creates zero files.
	var out bytes.Buffer
	if err := run([]string{"models", "policy", "suggest", "--json", "--home", home}, &out); err != nil {
		t.Fatalf("policy suggest empty home: %v\n%s", err, out.String())
	}
	var emptyRep models.PolicySuggestReport
	if err := json.Unmarshal(out.Bytes(), &emptyRep); err != nil || !emptyRep.ReadOnly || emptyRep.HasCatalog || emptyRep.HasMetricsStore || emptyRep.ActionableCount != 0 {
		t.Fatalf("empty suggest json = (%+v, %v)", emptyRep, err)
	}
	if _, err := os.Stat(filepath.Join(home, harness.StateDir)); !os.IsNotExist(err) {
		t.Fatalf("policy suggest created state dir on empty home: %v", err)
	}

	// 3. Seed policy, catalog, and metrics.db with matched Tier 1 evals proving UPGRADE for builder.
	pol := models.DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.RolePreferences = map[string]models.RolePreference{"builder": {Subfamily: "alpha", Effort: "xhigh"}}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatal(err)
	}
	cat := models.Catalog{
		UpdatedAt: now.Format(time.RFC3339),
		Pools:     []models.Pool{{Name: "Gemini Models", Five: 80, Week: 80}},
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-alpha-xhigh", Family: "gemini", Tier: "pro", Effort: "xhigh", Status: "active", Evidence: models.ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 6}},
			{ID: "gemini-4-beta-high", Family: "gemini", Tier: "pro", Effort: "high", Status: "active", Evidence: models.ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 10}},
			{ID: "claude-opus-5-5-high", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active", Evidence: models.ModelEvidence{DecayedRuns: 10, DecayedSuccesses: 10}},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatal(err)
	}
	ms, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	sec := func(v int64) *int64 { return &v }
	for i := 0; i < 6; i++ {
		st, cause := "pass", ""
		if i >= 3 {
			st, cause = "fail", "wrong"
		}
		if err := ms.RecordTrial(metrics.Trial{
			Run: "a-" + string(rune('a'+i)), Label: "eval=builder", Kind: "capability", Harness: "v11",
			Status: st, Cause: cause, StartedAt: now.Add(-time.Duration(i+1) * time.Hour),
			Seconds: 90, SessionSeconds: sec(80), PolicyModel: "gemini-4-alpha-xhigh", Tokens: 20000,
		}); err != nil {
			t.Fatal(err)
		}
		if err := ms.RecordTrial(metrics.Trial{
			Run: "b-" + string(rune('a'+i)), Label: "eval=builder", Kind: "capability", Harness: "v11",
			Status: "pass", StartedAt: now.Add(-time.Duration(i+1) * time.Hour),
			Seconds: 50, SessionSeconds: sec(45), PolicyModel: "gemini-4-beta-high", Tokens: 10000,
		}); err != nil {
			t.Fatal(err)
		}
	}
	ms.Close()

	// Record checksums before running policy suggest.
	hashOf := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}
	polHash, catHash, dbHash := hashOf(models.PolicyPath(home)), hashOf(models.CatalogPath(home)), hashOf(metrics.Path(home))

	// Run JSON + text suggest with --role and --since.
	out.Reset()
	sinceStr := now.AddDate(0, 0, -7).Format("2006-01-02")
	if err := run([]string{"models", "policy", "suggest", "--role", "builder", "--since", sinceStr, "--json", "--home", home}, &out); err != nil {
		t.Fatalf("policy suggest json: %v\n%s", err, out.String())
	}
	var gotRep models.PolicySuggestReport
	if err := json.Unmarshal(out.Bytes(), &gotRep); err != nil || !gotRep.ReadOnly || gotRep.ActionableCount != 1 ||
		len(gotRep.Suggestions) != 1 || gotRep.Suggestions[0].Action != models.SuggestActionUpgrade ||
		gotRep.Suggestions[0].RecommendedModel != "gemini-4-beta-high" ||
		gotRep.Suggestions[0].Command != "fyr models policy set --role builder --subfamily beta --effort high" {
		t.Fatalf("policy suggest json mismatch: err=%v rep=%+v", err, gotRep)
	}
	out.Reset()
	if err := run([]string{"models", "policy", "suggest", "--role", "builder", "--home", home}, &out); err != nil {
		t.Fatalf("policy suggest text: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "UPGRADE") || !strings.Contains(out.String(), "apply: fyr models policy set --role builder") {
		t.Errorf("policy suggest text unexpected:\n%s", out.String())
	}

	// Verify zero mutation of models-policy.json, models.json, and metrics.db.
	if hashOf(models.PolicyPath(home)) != polHash || hashOf(models.CatalogPath(home)) != catHash || hashOf(metrics.Path(home)) != dbHash {
		t.Fatal("policy suggest mutated on-disk state")
	}

	// 4. `fyr report --md --no-ingest --global` prints the 1-line advisory pointer.
	out.Reset()
	if err := run([]string{"report", "--md", "--no-ingest", "--global", "--home", home}, &out); err != nil {
		t.Fatalf("fyr report --md: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "> Model policy:") || !strings.Contains(out.String(), "UPGRADE builder") {
		t.Errorf("fyr report --md missing 1-line policy suggest pointer:\n%s", out.String())
	}

	// 5. Usage errors exit 2.
	for _, bad := range [][]string{
		{"models", "policy", "suggest", "--since", "not-a-date", "--home", home},
		{"models", "policy", "suggest", "--since", "", "--home", home},
		{"models", "policy", "suggest", "--role", "", "--home", home},
		{"models", "policy", "suggest", "--role", "bogus", "--home", home},
		{"models", "policy", "suggest", "--failover", "warn", "--home", home},
		{"models", "policy", "suggest", "extra", "--home", home},
		{"models", "policy", "show", "--since", "2026-12-01", "--home", home},
		{"models", "policy", "set", "--include-disabled", "--failover", "warn", "--home", home},
		{"models", "--include-disabled", "--home", home},
		{"models", "--since", "2026-12-01", "--home", home},
	} {
		var errOut bytes.Buffer
		if code := exitOf(run(bad, &errOut)); code != 2 {
			t.Errorf("%v: exit=%d, want 2\n%s", bad, code, errOut.String())
		}
	}

	// 6. Corrupt models-policy.json fails closed exit 1 on policy suggest, while fyr report --md stays fail-open.
	if err := os.WriteFile(models.PolicyPath(home), []byte(`{"bad":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errStr, code := runCLIWithErr("models", "policy", "suggest", "--home", home); code != 1 || errStr == "" {
		t.Errorf("corrupt policy suggest: code=%d err=%q, want exit 1", code, errStr)
	}
	out.Reset()
	if err := run([]string{"report", "--md", "--no-ingest", "--global", "--home", home}, &out); err != nil {
		t.Fatalf("fyr report --md should stay fail-open on corrupt policy: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "> Model policy:") {
		t.Errorf("fyr report --md emitted pointer on corrupt policy:\n%s", out.String())
	}

	// 7. Symlinked metrics.db fails closed exit 1 on CLI policy suggest.
	symHome := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(metrics.Path(symHome)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(metrics.Path(home), metrics.Path(symHome)); err != nil {
		t.Fatal(err)
	}
	if _, errStr, code := runCLIWithErr("models", "policy", "suggest", "--home", symHome); code != 1 || !strings.Contains(errStr, "symlink") {
		t.Errorf("symlink metrics.db CLI policy suggest: code=%d err=%q, want exit 1 symlink error", code, errStr)
	}
}
