package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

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
