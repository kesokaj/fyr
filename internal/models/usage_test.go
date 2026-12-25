package models

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestProbeWorkDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wantRoot := filepath.Join(home, harness.StateDir, "sandbox")

	dir, cleanup, err := probeWorkDir("")
	if err != nil {
		t.Fatalf("probeWorkDir() error = %v", err)
	}
	if dir == "/" || dir == os.TempDir() || filepath.Dir(dir) != wantRoot {
		cleanup()
		t.Fatalf("probeWorkDir() = %q, want under %q", dir, wantRoot)
	}
	if !strings.HasPrefix(filepath.Base(dir), "fyr-agy-probes-") {
		cleanup()
		t.Fatalf("probeWorkDir() = %q, want prefix fyr-agy-probes-", dir)
	}
	st, err := os.Lstat(dir)
	if err != nil {
		cleanup()
		t.Fatalf("Lstat(%q): %v", dir, err)
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		cleanup()
		t.Fatalf("probeWorkDir %q is not a regular directory: mode=%v", dir, st.Mode())
	}
	if st.Mode().Perm()&0o077 != 0 {
		cleanup()
		t.Fatalf("probeWorkDir %q permissions %v expose group/other bits", dir, st.Mode().Perm())
	}
	dir2, cleanup2, err2 := probeWorkDir("")
	if err2 != nil {
		cleanup()
		t.Fatalf("second probeWorkDir() error = %v", err2)
	}
	defer cleanup2()
	if dir2 == dir {
		cleanup()
		t.Fatalf("two probeWorkDir calls shared path %q", dir)
	}
	cleanup()
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Fatalf("cleanup left probeWorkDir %q behind (err=%v)", dir, statErr)
	}

	symHome := t.TempDir()
	symState := filepath.Join(symHome, harness.StateDir)
	if err := os.MkdirAll(symState, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(symState, "sandbox")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", symHome)
	if _, _, err := probeWorkDir(""); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlinked sandbox to fail closed, got err=%v", err)
	}
}

func TestProbeWorkDirUsedByAgyProbes(t *testing.T) {
	oldTimeout := ModelsTimeout
	ModelsTimeout = 2 * time.Second
	t.Cleanup(func() { ModelsTimeout = oldTimeout })

	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, harness.StateDir, "sandbox")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		rootReal = filepath.Clean(root)
	}

	cwdLog := filepath.Join(t.TempDir(), "cwds.txt")
	fakeAgy := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
here="$(pwd -P)"
if [ "$here" = "/" ]; then
  echo "refusing root cwd /" >&2
  exit 9
fi
printf '%s:%s\n' "$1" "$here" >> "` + cwdLog + `"
case "$1" in
  models) printf 'gemini-4-carbon-high\tGemini 4 Carbon (High)\n' ;;
  changelog) printf '1.5.8:\n· Added Gemini 4 Carbon\n' ;;
  -p)
    if [ "$2" = "/usage" ]; then
      printf 'Gemini Models\tWeekly Limit Remaining\t80%%\tx\nGemini Models\tFive Hour Limit Remaining\t90%%\tx\n'
    fi
    ;;
esac
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if out, err := RunAgyModels(ctx, fakeAgy); err != nil || !strings.Contains(out, "gemini-4-carbon-high") {
		t.Fatalf("RunAgyModels failed: out=%q err=%v", out, err)
	}
	if out := RunAgyChangelog(ctx, fakeAgy); !strings.Contains(out, "Added Gemini 4 Carbon") {
		t.Fatalf("RunAgyChangelog failed: out=%q", out)
	}
	if out, err := RunUsage(ctx, fakeAgy); err != nil || !strings.Contains(out, "Gemini Models") {
		t.Fatalf("RunUsage failed: out=%q err=%v", out, err)
	}

	raw, err := os.ReadFile(cwdLog)
	if err != nil {
		t.Fatalf("read cwd log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 probe invocations, got %d:\n%s", len(lines), string(raw))
	}
	seen := make(map[string]bool, 3)
	for _, line := range lines {
		_, got, ok := strings.Cut(line, ":")
		if !ok || filepath.Dir(got) != rootReal || !strings.HasPrefix(filepath.Base(got), "fyr-agy-probes-") {
			t.Errorf("probe ran in %q, want %s/fyr-agy-probes-* (line %q)", got, rootReal, line)
			continue
		}
		if seen[got] {
			t.Errorf("probeWorkDir reused %q across calls", got)
		}
		seen[got] = true
		if _, statErr := os.Stat(got); !os.IsNotExist(statErr) {
			t.Errorf("probeWorkDir %q not removed after probe return (err=%v)", got, statErr)
		}
	}
}

func TestResolveRoleModelWithOptionsCallerModelCrossSubfamily(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	pol := DefaultPolicy()
	pol.DiversityMode = "cross_subfamily"
	pol.DisabledFamilies = []string{"anthropic"}
	if err := SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	listFn := func(context.Context, string) ([]string, error) {
		return []string{
			"gemini-4-carbon-high",
			"gemini-4-argon-high",
			"claude-opus-5-5-high",
		}, nil
	}
	usageFn := func(context.Context, string) (string, error) {
		return "Gemini Models\tWeekly Limit Remaining\t80%\tx\nGemini Models\tFive Hour Limit Remaining\t90%\tx\n", nil
	}

	m1, _, err := ResolveRoleModelWithOptions(context.Background(), ResolveRoleOptions{
		Home: home, AgyPath: "/bin/true", Role: "judge", Tier: "pro",
		CallerModel: "gemini-4-carbon-high", ListModels: listFn, UsageProbe: usageFn,
	})
	if err != nil || m1 != "gemini-4-argon-high" {
		t.Fatalf("caller carbon -> judge = (%q, %v), want gemini-4-argon-high", m1, err)
	}

	m2, _, err := ResolveRoleModelWithOptions(context.Background(), ResolveRoleOptions{
		Home: home, AgyPath: "/bin/true", Role: "judge", Tier: "pro",
		CallerModel: "gemini-4-argon-high", ListModels: listFn, UsageProbe: usageFn,
	})
	if err != nil || m2 != "gemini-4-carbon-high" {
		t.Fatalf("caller argon -> judge = (%q, %v), want gemini-4-carbon-high", m2, err)
	}
}

func TestExplicitOverridePolicyRefusal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	pol := DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.DisabledModels = []string{"gemini-3*"}
	pol.AllowedModels = []string{"gemini-4-*", "gemini-pro-orchestrator*"}
	pol.FailoverPolicy = "warn" // warn must NEVER bypass EvaluateModel on explicit overrides

	home := t.TempDir()
	if err := SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}

	cat := Catalog{
		UpdatedAt: "2026-12-15T00:00:00Z",
		Entries: []CatalogEntry{
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.1-pro-high", DisplayName: "Gemini 3.1 Pro (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-pro-orchestrator-neon", DisplayName: "Gemini Pro Orchestrator Neon", Family: "gemini", Tier: "pro", Status: "active", InteractiveOnly: true},
		},
	}
	if err := SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}

	blockedCases := []struct {
		name     string
		model    string
		wantRule string
	}{
		{name: "disabled family claude", model: "claude-opus-5-5-high", wantRule: "disabled_family"},
		{name: "disabled family display name", model: "Claude Opus 5.5 (High)", wantRule: "disabled_family"},
		{name: "disabled model glob gemini-3*", model: "gemini-3.1-pro-high", wantRule: "disabled_model"},
		{name: "tier alias pro", model: "pro", wantRule: "tier_alias"},
		{name: "tier alias flash", model: "flash", wantRule: "tier_alias"},
		{name: "interactive-only orchestrator", model: "gemini-pro-orchestrator-neon", wantRule: "interactive_only"},
	}

	for _, tc := range blockedCases {
		t.Run("ResolveRoleModelWithOptions/"+tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{
				Home:          home,
				Role:          "builder",
				ExplicitModel: tc.model,
			})
			if !errors.Is(err, ErrPolicyBlocked) || !strings.Contains(err.Error(), tc.wantRule) {
				t.Fatalf("ResolveRoleModelWithOptions(%q): got err=%v, want ErrPolicyBlocked with rule %q", tc.model, err, tc.wantRule)
			}
		})

		t.Run("ResolveRolePanelWithOptions/"+tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
				Home: home,
				Role: "judge",
			}, DefaultJudgePanelSeats, []string{"gemini-4-neon-high", tc.model, "gemini-4-hydrogen-high"})
			if !errors.Is(err, ErrPolicyBlocked) || !strings.Contains(err.Error(), tc.wantRule) {
				t.Fatalf("ResolveRolePanelWithOptions(%q): got err=%v, want ErrPolicyBlocked with rule %q", tc.model, err, tc.wantRule)
			}
		})

		t.Run("SelectBenchTargetsWithPolicy/"+tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := SelectBenchTargetsWithPolicy(cat, tc.model, 1, &pol)
			if !errors.Is(err, ErrPolicyBlocked) || !strings.Contains(err.Error(), tc.wantRule) {
				t.Fatalf("SelectBenchTargetsWithPolicy(%q): got err=%v, want ErrPolicyBlocked with rule %q", tc.model, err, tc.wantRule)
			}
		})
	}

	t.Run("allowed concrete gemini-4-* succeeds across all three entrypoints", func(t *testing.T) {
		t.Parallel()
		got, _, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{
			Home:          home,
			Role:          "builder",
			ExplicitModel: "gemini-4-neon-high",
		})
		if err != nil || got != "gemini-4-neon-high" {
			t.Fatalf("ResolveRoleModelWithOptions allowed: got (%q, %v)", got, err)
		}

		panelRes, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
			Home: home,
			Role: "judge",
		}, DefaultJudgePanelSeats, []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"})
		if err != nil || len(panelRes.Seats) != 3 {
			t.Fatalf("ResolveRolePanelWithOptions allowed: got (%+v, %v)", panelRes, err)
		}

		targets, err := SelectBenchTargetsWithPolicy(cat, "gemini-4-carbon-high", 1, &pol)
		if err != nil || len(targets) != 1 || targets[0].ID != "gemini-4-carbon-high" {
			t.Fatalf("SelectBenchTargetsWithPolicy allowed: got (%+v, %v)", targets, err)
		}
	})

	t.Run("SelectBenchTargetsWithPolicy automatic targets honor disabled_models and allowed_models", func(t *testing.T) {
		t.Parallel()
		targets, err := SelectBenchTargetsWithPolicy(cat, "", 10, &pol)
		if err != nil {
			t.Fatalf("SelectBenchTargetsWithPolicy auto: %v", err)
		}
		for _, tg := range targets {
			if !pol.EvaluateModel(tg.ID, ModeHeadless).Allowed {
				t.Fatalf("auto bench selected policy-blocked model %q", tg.ID)
			}
		}
	})
}

func TestParseUsage(t *testing.T) {
	t.Parallel()

	const (
		geminiValid = "Gemini Models\tWeekly Limit Remaining\t71%\t2026-12-30T08:00:00Z\n" +
			"Gemini Models\tFive Hour Limit Remaining\t88%\t2026-12-25T20:00:00Z\n"
		claudeValid = "Claude and GPT models\tWeekly Limit Remaining\t45%\t2026-12-30T08:00:00Z\n" +
			"Claude and GPT models\tFive Hour Limit Remaining\tdisabled\t\n"
	)

	t.Run("tolerates_unknown_rows_and_non_pool_lines", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			text string
			want []Pool
		}{
			{
				name: "mixed_with_gemini_4_carbon_medium_row",
				text: geminiValid +
					"Gemini Models\tGemini 4 Carbon (Medium)\t100%\t2026-12-25T20:00:00Z\n" +
					"Model Breakdown\tGemini 4 Carbon (Medium)\tactive\t\n" +
					claudeValid,
				want: []Pool{
					{Name: "Gemini Models", Five: 88, Week: 71},
					{Name: "Claude and GPT models", Five: DisabledWindow, Week: 45},
				},
			},
			{
				name: "header_and_trailing_notes_ignored",
				text: "Usage Summary\n" +
					"Pool\tWindow\tRemaining\tResets\n" +
					geminiValid +
					"Note: quotas refresh automatically.\n" +
					"warning: update available\n",
				want: []Pool{
					{Name: "Gemini Models", Five: 88, Week: 71},
				},
			},
			{
				name: "unknown_rows_do_not_consume_pool_limit",
				text: func() string {
					var b strings.Builder
					for i := 0; i < poolsLimit; i++ {
						p := "Pool-" + string(rune('A'+i))
						b.WriteString(p + "\tWeekly Limit Remaining\t80%\tx\n")
						b.WriteString(p + "\tFive Hour Limit Remaining\t90%\tx\n")
					}
					for i := 0; i < 20; i++ {
						b.WriteString("ExtraModel-" + string(rune('A'+(i%26))) + "\tGemini 4 Carbon (Medium)\t100%\tx\n")
					}
					return b.String()
				}(),
				want: func() []Pool {
					out := make([]Pool, 0, poolsLimit)
					for i := 0; i < poolsLimit; i++ {
						out = append(out, Pool{Name: "Pool-" + string(rune('A'+i)), Five: 90, Week: 80})
					}
					return out
				}(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got, err := ParseUsage(tc.text)
				if err != nil {
					t.Fatalf("ParseUsage() unexpected error: %v", err)
				}
				if len(got) != len(tc.want) {
					t.Fatalf("ParseUsage() len=%d (%+v), want %d (%+v)", len(got), got, len(tc.want), tc.want)
				}
				for i := range tc.want {
					if got[i] != tc.want[i] {
						t.Errorf("pool[%d] = %+v, want %+v", i, got[i], tc.want[i])
					}
				}
			})
		}
	})

	t.Run("fails_closed_on_invalid_or_incomplete_inputs", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			text string
		}{
			{name: "empty", text: ""},
			{name: "only_notes", text: "Usage Summary\nNote: not logged in\n"},
			{name: "only_unknown_model_rows", text: "Gemini Models\tGemini 4 Carbon (Medium)\t100%\tx\n"},
			{name: "missing_five_hour_with_unknown_row", text: "Gemini Models\tWeekly Limit Remaining\t71%\tx\nGemini Models\tGemini 4 Carbon (Medium)\t100%\tx\n"},
			{name: "missing_weekly_window", text: "Gemini Models\tFive Hour Limit Remaining\t88%\tx\n"},
			{name: "duplicate_weekly_window", text: geminiValid + "Gemini Models\tWeekly Limit Remaining\t50%\tx\n"},
			{name: "duplicate_five_hour_window", text: geminiValid + "Gemini Models\tFive Hour Limit Remaining\t50%\tx\n"},
			{name: "bad_percent_over_100", text: "Gemini Models\tWeekly Limit Remaining\t101%\tx\nGemini Models\tFive Hour Limit Remaining\t50%\tx\n"},
			{name: "bad_percent_non_numeric", text: "Gemini Models\tWeekly Limit Remaining\tN/A\tx\nGemini Models\tFive Hour Limit Remaining\t50%\tx\n"},
			{name: "empty_pool_name_on_recognized_window", text: geminiValid + "\tWeekly Limit Remaining\t50%\tx\n"},
			{name: "overlong_pool_name_on_recognized_window", text: geminiValid + strings.Repeat("x", poolLimit+1) + "\tWeekly Limit Remaining\t50%\tx\n"},
			{name: "malformed_fields_on_recognized_window", text: geminiValid + "Gemini Models\tWeekly Limit Remaining\t50%\tx\textra\n"},
			{
				name: "more_than_pools_limit",
				text: func() string {
					var b strings.Builder
					for i := 0; i <= poolsLimit; i++ {
						p := "Pool-" + string(rune('A'+i))
						b.WriteString(p + "\tWeekly Limit Remaining\t80%\tx\n")
						b.WriteString(p + "\tFive Hour Limit Remaining\t90%\tx\n")
					}
					return b.String()
				}(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got, err := ParseUsage(tc.text); err == nil {
					t.Fatalf("ParseUsage(%s) succeeded with %+v, want error", tc.name, got)
				}
			})
		}
	})
}
