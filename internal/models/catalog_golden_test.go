package models

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCatalogGoldenCLIOutputs(t *testing.T) {
	t.Run("agy_models_known_unknown_ansi_and_footer", testGoldenAgyModelsMixedLineup)
	t.Run("agy_models_empty_and_malformed", testGoldenAgyModelsEdgeCases)
	t.Run("agy_changelog_ansi_clauses_precedence_and_footer", testGoldenAgyChangelogEnrichment)
	t.Run("agy_changelog_empty_malformed_and_error", testGoldenAgyChangelogEdgeCases)
	t.Run("agy_usage_quota_lines_valid_and_noise", testGoldenAgyUsageValid)
	t.Run("agy_usage_quota_lines_empty_and_malformed", testGoldenAgyUsageMalformed)
}

func goldenModelsOutput() string {
	return "\x1b]0;agy models\x07Fetching available models...\r\x1b[2KLoading catalog...\r" +
		"\x1b[1mID\x1b[0m  \x1b[1mDISPLAY NAME\x1b[0m\r\n" +
		"----  ------------\r\n" +
		"\x1b[32mgemini-4-neon-high\x1b[0m\tGemini 4 Neon (High)\r\n" +
		"gemini-4-carbon-high    Gemini 4 Carbon (High)\r\n" +
		"gemini-4-argon-medium\tGemini 4 Argon (Medium)\n" +
		"gemini-4-hydrogen-xhigh  Gemini 4 Hydrogen (XHigh)\n" +
		"gemini-4-hydrogen-low\tGemini 4 Hydrogen (Low)\n" +
		"gemini-helium-medium\tGemini Helium (Medium)\n" +
		"gemini-pro-orchestrator\tOrchestrator (Carbon)\n" +
		"claude-opus-5-5-high    Claude Opus 5.5 (High, 500K context)\n" +
		"claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)\n" +
		"claude-haiku-4-5-low\tClaude Haiku 4.5 (Low)\n" +
		"gpt-oss-120b-medium\tGPT-OSS 120B (Medium, Retiring 2026-12-31)\n" +
		"gemini-5-xenon-high\tGemini 5 Xenon (High)\n" +
		"gemini-5-xenon-low\tGemini 5 Xenon (Low)\n" +
		"acme-spark-v2-medium    Acme Spark v2 (Medium)\n" +
		"gemini-prototype-high\tGemini Prototype (High)\n" +
		"gemini-4-neon-high\tGemini 4 Neon (High Duplicate Ignored)\n" +
		"\n" +
		"Total: 15 models available.\n" +
		"Run 'agy changelog' to inspect recent model updates.\n" +
		"\x1b[33mNotice: CLI update v1.9.0 available.\x1b[0m\n"
}

type goldenModelExpect struct {
	id          string
	family      string
	subfamily   string
	tier        string
	class       string
	effort      string
	speed       string
	interactive bool
	retiringOn  string
	unknown     bool
}

func testGoldenAgyModelsMixedLineup(t *testing.T) {
	t.Parallel()
	entries := ParseModelsOutput(goldenModelsOutput())
	if len(entries) != 15 {
		t.Fatalf("ParseModelsOutput len = %d, want 15: %+v", len(entries), entries)
	}
	byID := make(map[string]CatalogEntry, len(entries))
	for _, e := range entries {
		byID[e.ID] = e
	}
	if byID["gemini-4-neon-high"].DisplayName != "Gemini 4 Neon (High)" {
		t.Errorf("duplicate row overwrote first display name: got %q", byID["gemini-4-neon-high"].DisplayName)
	}
	checks := []goldenModelExpect{
		{id: "gemini-4-neon-high", family: "gemini", subfamily: "neon", tier: "pro", class: "frontier", effort: "high", speed: "deep"},
		{id: "gemini-4-carbon-high", family: "gemini", subfamily: "carbon", tier: "pro", class: "frontier", effort: "high", speed: "deep"},
		{id: "gemini-4-hydrogen-xhigh", family: "gemini", subfamily: "hydrogen", tier: "flash", class: "fast", effort: "xhigh", speed: "balanced"},
		{id: "gemini-4-hydrogen-low", family: "gemini", subfamily: "hydrogen", tier: "flash", class: "fast", effort: "low", speed: "fast"},
		{id: "gemini-pro-orchestrator", family: "gemini", subfamily: "orchestrator", tier: "pro", class: "frontier", effort: "orchestrator", speed: "balanced", interactive: true},
		{id: "claude-opus-5-5-high", family: "anthropic", subfamily: "opus", tier: "pro", class: "frontier", effort: "high", speed: "deep"},
		{id: "claude-haiku-4-5-low", family: "anthropic", subfamily: "haiku", tier: "light", class: "light", effort: "low", speed: "fast"},
		{id: "gpt-oss-120b-medium", family: "other", subfamily: "gpt-oss", tier: "flash", class: "fast", effort: "medium", speed: "fast", retiringOn: "2026-12-31"},
		{id: "gemini-5-xenon-high", family: "gemini", subfamily: "xenon", tier: "unknown", class: "unknown", effort: "high", speed: "balanced", unknown: true},
		{id: "gemini-5-xenon-low", family: "gemini", subfamily: "xenon", tier: "unknown", class: "unknown", effort: "low", speed: "fast", unknown: true},
		{id: "acme-spark-v2-medium", family: "other", subfamily: "acme-spark-v2", tier: "unknown", class: "unknown", effort: "medium", speed: "balanced", unknown: true},
		{id: "gemini-prototype-high", family: "gemini", subfamily: "prototype", tier: "unknown", class: "unknown", effort: "high", speed: "balanced", unknown: true},
	}
	assertGoldenModelExpects(t, byID, checks)
	assertGoldenCatalogTransitions(t, entries)
}

func assertGoldenModelExpects(t *testing.T, byID map[string]CatalogEntry, checks []goldenModelExpect) {
	t.Helper()
	for _, want := range checks {
		got, ok := byID[want.id]
		if !ok {
			t.Fatalf("missing parsed model %q", want.id)
		}
		if got.Family != want.family || got.Subfamily != want.subfamily || got.Tier != want.tier ||
			got.Class != want.class || got.Effort != want.effort || got.Speed != want.speed ||
			got.InteractiveOnly != want.interactive || got.RetiringOn != want.retiringOn {
			t.Errorf("%s: got (fam=%s sub=%s tier=%s class=%s eff=%s speed=%s inter=%v ret=%q), want (fam=%s sub=%s tier=%s class=%s eff=%s speed=%s inter=%v ret=%q)",
				want.id, got.Family, got.Subfamily, got.Tier, got.Class, got.Effort, got.Speed, got.InteractiveOnly, got.RetiringOn,
				want.family, want.subfamily, want.tier, want.class, want.effort, want.speed, want.interactive, want.retiringOn)
		}
		if want.unknown {
			if len(got.AvoidFor) != 0 || !strings.Contains(got.Summary, "(unclassified)") {
				t.Errorf("%s: unknown model got AvoidFor=%v Summary=%q, want empty AvoidFor and (unclassified)", want.id, got.AvoidFor, got.Summary)
			}
		}
	}
}

func assertGoldenCatalogTransitions(t *testing.T, parsed []CatalogEntry) {
	t.Helper()
	prev := Catalog{
		Entries: []CatalogEntry{
			{ID: "gemini-4-neon-high", Status: "active", FirstSeen: "2026-12-01", LastSeen: "2026-12-20"},
			{ID: "gemini-3.0-retired-high", Status: "active", FirstSeen: "2026-10-01", LastSeen: "2026-12-20"},
		},
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cat := BuildCatalog(now, parsed, &prev, nil)
	statusByID := make(map[string]string, len(cat.Entries))
	for _, e := range cat.Entries {
		statusByID[e.ID] = e.Status
	}
	if statusByID["gemini-4-neon-high"] != "active" {
		t.Errorf("retained model status = %q, want active", statusByID["gemini-4-neon-high"])
	}
	if statusByID["gemini-5-xenon-high"] != "new" {
		t.Errorf("newly listed unknown model status = %q, want new", statusByID["gemini-5-xenon-high"])
	}
	if statusByID["gemini-3.0-retired-high"] != "gone" {
		t.Errorf("dropped model status = %q, want gone", statusByID["gemini-3.0-retired-high"])
	}
}

func testGoldenAgyModelsEdgeCases(t *testing.T) {
	t.Parallel()
	emptyCases := []struct {
		name string
		raw  string
	}{
		{name: "empty_string", raw: ""},
		{name: "whitespace_and_ansi_only", raw: "\x1b[32m   \r\n\t\x1b[0m\n"},
		{name: "headers_and_footer_only", raw: "MODEL\tDISPLAY NAME\n----\t------------\nNAME  DISPLAY\nTotal: 0 models\n"},
		{name: "single_column_and_single_space_lines", raw: "gemini-4-neon-high\ngemini-4-carbon-high Gemini 4 Carbon\n"},
		{name: "invalid_id_syntax_and_overlong_id", raw: "-leading-dash\tBad\n.dotfile\tBad\n" + strings.Repeat("a", 65) + "\tToo Long\n"},
	}
	for _, tc := range emptyCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ParseModelsOutput(tc.raw); len(got) != 0 {
				t.Errorf("ParseModelsOutput(%s) = %+v, want empty", tc.name, got)
			}
		})
	}
	t.Run("valid_row_survives_malformed_neighbors", func(t *testing.T) {
		t.Parallel()
		raw := "bad single space line\n-invalid-id\tIgnored\n" +
			strings.Repeat("m", 65) + "\tTooLong\n" +
			"gemini-5-xenon-high\tGemini 5 Xenon (High)\n" +
			"Footer: 1 valid row\n"
		got := ParseModelsOutput(raw)
		if len(got) != 1 || got[0].ID != "gemini-5-xenon-high" {
			t.Fatalf("ParseModelsOutput = %+v, want only gemini-5-xenon-high", got)
		}
	})
}

func goldenChangelogBody() string {
	return "\x1b]0;agy changelog\x07\x1b[1;36m1.8.4 (2026-12-28):\x1b[0m\r\n" +
		"· Gemini 4 Carbon upgraded to 2M context window; improved long-horizon reasoning.\r\n" +
		"· Added Gemini 5 Xenon (High) preview for general testing.\r\n" +
		"- gpt-oss-120b retiring on 2026-12-31; migrate to Gemini 4 Hydrogen.\r\n" +
		"* custom-legacy-v1 deprecated on 2027-01-15 in favor of custom-v2.\r\n" +
		"\r\n" +
		"\x1b[1;36m1.8.0 (2026-11-10):\x1b[0m\r\n" +
		"· Gemini 4 Carbon launched with 512K context window.\r\n" +
		"· Claude Opus 5.5 supports 200K context window.\r\n" +
		"\r\n" +
		"---\r\n" +
		"Showing latest 2 releases. Run 'agy changelog --all' for full history.\r\n"
}

func writeFakeChangelogAgy(t *testing.T, fixturePath string, exitCode int) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "agy")
	body := "#!/bin/sh\ncase \"$1\" in\n  changelog)\n"
	if fixturePath != "" {
		body += "    cat \"" + fixturePath + "\"\n"
	}
	if exitCode != 0 {
		body += "    echo 'upstream changelog unavailable' >&2\n"
		body += "    exit 1\n"
	}
	body += "    ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func testGoldenAgyChangelogEnrichment(t *testing.T) {
	home := t.TempDir()
	fixture := filepath.Join(t.TempDir(), "changelog.txt")
	if err := os.WriteFile(fixture, []byte(goldenChangelogBody()), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeAgy := writeFakeChangelogAgy(t, fixture, 0)

	stripped := runAgyChangelogForHome(context.Background(), home, fakeAgy)
	if !strings.Contains(stripped, "1.8.4 (2026-12-28):") || strings.Contains(stripped, "\x1b[") || strings.Contains(stripped, "\x1b]") {
		t.Fatalf("runAgyChangelogForHome did not strip ANSI CSI/OSC: %q", stripped)
	}

	entries := []CatalogEntry{
		{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Status: "active"},
		{ID: "gemini-4-hydrogen-low", DisplayName: "Gemini 4 Hydrogen (Low)", Status: "active"},
		{ID: "gemini-5-xenon-high", DisplayName: "Gemini 5 Xenon (High)", Status: "new"},
		{ID: "gpt-oss-120b-medium", DisplayName: "GPT-OSS 120B (Medium)", Status: "active"},
		{ID: "custom-legacy-v1", DisplayName: "Custom Legacy v1", Status: "active"},
		{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High, 500K context)", Status: "active"},
		{ID: "gemini-pro-orchestrator", DisplayName: "Orchestrator (Carbon)", Status: "active"},
		{ID: "acme-unrelated-v1", DisplayName: "Acme Unrelated v1", Status: "active"},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	cat := EnrichCatalogChangelog(context.Background(), home, fakeAgy, Catalog{Entries: entries})
	byID := make(map[string]CatalogEntry, len(cat.Entries))
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}

	if got := byID["gemini-4-carbon-high"]; got.ContextWindow != 2_000_000 || got.ChangelogNote == "" || strings.Contains(got.ChangelogNote, "improved long-horizon reasoning") {
		t.Errorf("carbon changelog enrichment = (ctx=%d note=%q), want ctx=2000000 and first-clause note only", got.ContextWindow, got.ChangelogNote)
	}
	if got := byID["gemini-4-hydrogen-low"]; got.RetiringOn != "" || got.ChangelogNote != "migrate to Gemini 4 Hydrogen." {
		t.Errorf("hydrogen clause isolation = (ret=%q note=%q), want empty RetiringOn and second-clause note", got.RetiringOn, got.ChangelogNote)
	}
	if got := byID["gemini-5-xenon-high"]; got.ChangelogNote == "" || got.RetiringOn != "" {
		t.Errorf("unknown xenon changelog enrichment = (note=%q ret=%q), want note and empty RetiringOn", got.ChangelogNote, got.RetiringOn)
	}
	if got := byID["gpt-oss-120b-medium"]; got.RetiringOn != "2026-12-31" || got.ChangelogNote == "" {
		t.Errorf("gpt-oss changelog enrichment = (ret=%q note=%q), want 2026-12-31 and note", got.RetiringOn, got.ChangelogNote)
	}
	if got := byID["custom-legacy-v1"]; got.RetiringOn != "2027-01-15" {
		t.Errorf("custom-legacy-v1 RetiringOn = %q, want 2027-01-15", got.RetiringOn)
	}
	if got := byID["claude-opus-5-5-high"]; got.ContextWindow != 500_000 {
		t.Errorf("claude-opus DisplayName hint overwritten by changelog: ctx=%d, want 500000", got.ContextWindow)
	}
	for _, id := range []string{"gemini-pro-orchestrator", "acme-unrelated-v1"} {
		if got := byID[id]; got.RetiringOn != "" || got.ChangelogNote != "" {
			t.Errorf("%s falsely matched changelog/footer noise: ret=%q note=%q", id, got.RetiringOn, got.ChangelogNote)
		}
	}

	// Explicit override context window must take precedence over changelog context hint.
	ovCtx := int64(750_000)
	ovEntries := []CatalogEntry{{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", ContextWindow: ovCtx}}
	ApplyModelProfile(&ovEntries[0])
	applyChangelogTextWithOverrides(stripped, ovEntries, &Overrides{
		Models: map[string]ModelOverride{"gemini-4-carbon-high": {ContextWindow: &ovCtx}},
	})
	if ovEntries[0].ContextWindow != ovCtx {
		t.Errorf("changelog overwrote explicit override context window: got %d, want %d", ovEntries[0].ContextWindow, ovCtx)
	}
}

func testGoldenAgyChangelogEdgeCases(t *testing.T) {
	entries := []CatalogEntry{{ID: "gemini-5-xenon-high", DisplayName: "Gemini 5 Xenon (High)", Status: "active"}}
	ApplyModelProfile(&entries[0])
	origCtx := entries[0].ContextWindow

	for _, raw := range []string{"", "   \r\n\t ", "---\nShowing latest 0 releases.\n;;; . . "} {
		applyChangelogText(raw, entries)
		if entries[0].RetiringOn != "" || entries[0].ChangelogNote != "" || entries[0].ContextWindow != origCtx {
			t.Fatalf("garbage changelog %q mutated entry: %+v", raw, entries[0])
		}
	}
	if got := RunAgyChangelog(context.Background(), ""); got != "" {
		t.Fatalf("RunAgyChangelog empty path = %q, want empty", got)
	}
	home := t.TempDir()
	failAgy := writeFakeChangelogAgy(t, "", 1)
	if got := runAgyChangelogForHome(context.Background(), home, failAgy); got != "" {
		t.Fatalf("failing agy changelog = %q, want empty", got)
	}
	enriched := EnrichCatalogChangelog(context.Background(), home, failAgy, Catalog{Entries: entries})
	if len(enriched.Entries) != 1 || enriched.Entries[0].RetiringOn != "" || enriched.Entries[0].ChangelogNote != "" {
		t.Fatalf("EnrichCatalogChangelog mutated entry on failing probe: %+v", enriched.Entries)
	}
}

func testGoldenAgyUsageValid(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want []Pool
	}{
		{
			name: "sanitized_multi_pool_with_headers_breakdown_crlf_and_footer",
			raw: "Account Quota Summary\r\n" +
				"Pool\tWindow\tRemaining\tResets\r\n" +
				"Gemini Models\tWeekly Limit Remaining\t74%\t2027-01-05T00:00:00Z\r\n" +
				"Gemini Models\tFive Hour Limit Remaining\t92%\t2026-12-30T19:00:00Z\r\n" +
				"Gemini Models\tGemini 5 Xenon (High)\t100%\t2026-12-30T19:00:00Z\r\n" +
				"Claude and GPT models\tWeekly Limit Remaining\t41%\t2027-01-05T00:00:00Z\r\n" +
				"Claude and GPT models\tFive Hour Limit Remaining\tdisabled\t\r\n" +
				"Model Breakdown\tClaude Opus 5.5 (High)\tactive\t\r\n" +
				"\r\n" +
				"Quota windows refresh automatically.\r\n" +
				"Notice: CLI update v1.9.0 available.\r\n",
			want: []Pool{
				{Name: "Gemini Models", Five: 92, Week: 74},
				{Name: "Claude and GPT models", Five: DisabledWindow, Week: 41},
			},
		},
		{
			name: "boundary_percentages_zero_and_hundred",
			raw: "Gemini Models\tWeekly Limit Remaining\t0%\t2027-01-05T00:00:00Z\n" +
				"Gemini Models\tFive Hour Limit Remaining\t100%\t2026-12-30T19:00:00Z\n",
			want: []Pool{{Name: "Gemini Models", Five: 100, Week: 0}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseUsage(tc.raw)
			if err != nil {
				t.Fatalf("ParseUsage unexpected error: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("ParseUsage len = %d (%+v), want %d (%+v)", len(got), got, len(tc.want), tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("pool[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func testGoldenAgyUsageMalformed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		wantSub string
	}{
		{
			name:    "empty_output",
			raw:     "  \r\n ",
			wantSub: "no pool",
		},
		{
			name:    "header_and_footer_noise_only",
			raw:     "Account Quota Summary\nPool\tWindow\tRemaining\tResets\nNotice: not signed in\n",
			wantSub: "no pool",
		},
		{
			name:    "ansi_wrapped_window_names_ignored_as_no_pool",
			raw:     "Gemini Models\t\x1b[32mWeekly Limit Remaining\x1b[0m\t80%\tx\nGemini Models\t\x1b[32mFive Hour Limit Remaining\x1b[0m\t90%\tx\n",
			wantSub: "no pool",
		},
		{
			name:    "ansi_wrapped_percentage_fails_closed",
			raw:     "Gemini Models\tWeekly Limit Remaining\t\x1b[32m80%\x1b[0m\tx\nGemini Models\tFive Hour Limit Remaining\t90%\tx\n",
			wantSub: "no percentage",
		},
		{
			name:    "truncated_missing_five_hour_window",
			raw:     "Gemini Models\tWeekly Limit Remaining\t74%\t2027-01-05T00:00:00Z\n",
			wantSub: "lacks a window",
		},
		{
			name: "duplicate_weekly_window",
			raw: "Gemini Models\tWeekly Limit Remaining\t74%\tx\n" +
				"Gemini Models\tFive Hour Limit Remaining\t92%\tx\n" +
				"Gemini Models\tWeekly Limit Remaining\t50%\tx\n",
			wantSub: "twice",
		},
		{
			name: "out_of_range_percentage_101",
			raw: "Gemini Models\tWeekly Limit Remaining\t101%\tx\n" +
				"Gemini Models\tFive Hour Limit Remaining\t92%\tx\n",
			wantSub: "no percentage",
		},
		{
			name: "malformed_column_count_three_fields",
			raw: "Gemini Models\tWeekly Limit Remaining\t74%\n" +
				"Gemini Models\tFive Hour Limit Remaining\t92%\tx\n",
			wantSub: "not a pool",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseUsage(tc.raw)
			if err == nil {
				t.Fatalf("ParseUsage(%s) succeeded with %+v, want error containing %q", tc.name, got, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("err = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
