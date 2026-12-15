package models

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func panelTestEntry(id string) CatalogEntry {
	fam, tier, eff := ClassifyModel(id, "")
	e := CatalogEntry{
		ID:     id,
		Family: fam,
		Tier:   tier,
		Effort: eff,
		Status: "active",
	}
	ApplyModelProfile(&e)
	return e
}

func panelTestEntries(ids ...string) []CatalogEntry {
	out := make([]CatalogEntry, 0, len(ids))
	for _, id := range ids {
		out = append(out, panelTestEntry(id))
	}
	return out
}

func healthyStandardPools() []Pool {
	return []Pool{
		{Name: "Gemini Models", Five: 90, Week: 80},
		{Name: "Claude and GPT models", Five: 70, Week: 60},
	}
}

func TestPickPanelExclude(t *testing.T) {
	t.Parallel()

	entries := panelTestEntries(
		"claude-opus-5-5-high", "claude-opus-5-5-medium", "claude-sonnet-5-5-high",
		"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high",
	)
	pools := healthyStandardPools()

	t.Run("exclude specific model ID keeps same-subfamily sibling", func(t *testing.T) {
		t.Parallel()
		opusOnly := panelTestEntries("claude-opus-5-5-high", "claude-opus-5-5-medium", "gemini-4-neon-high")
		pick, err := PickFromEntriesWithPolicy(opusOnly, nil, pools, "judge", "pro", PickRequest{
			ExcludeModels: []string{"CLAUDE-OPUS-5-5-HIGH"},
		})
		if err != nil {
			t.Fatalf("PickFromEntriesWithPolicy: %v", err)
		}
		if pick.Model != "claude-opus-5-5-medium" {
			t.Fatalf("got %q, want claude-opus-5-5-medium", pick.Model)
		}
	})

	t.Run("exclude bare subfamily skips entire subfamily", func(t *testing.T) {
		t.Parallel()
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "judge", "pro", PickRequest{
			ExcludeSubfamilies: []string{"opus"},
		})
		if err != nil {
			t.Fatalf("PickFromEntriesWithPolicy: %v", err)
		}
		if pick.Model != "claude-sonnet-5-5-high" {
			t.Fatalf("got %q, want claude-sonnet-5-5-high", pick.Model)
		}
	})

	t.Run("exclude family:subfamily scopes to that family", func(t *testing.T) {
		t.Parallel()
		pol := DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "builder", "pro", PickRequest{
			Policy:             &pol,
			ExcludeSubfamilies: []string{"gemini:neon", "gemini:carbon"},
		})
		if err != nil {
			t.Fatalf("PickFromEntriesWithPolicy: %v", err)
		}
		if pick.Model != "gemini-4-hydrogen-high" {
			t.Fatalf("got %q, want gemini-4-hydrogen-high", pick.Model)
		}
	})

	t.Run("excluding all enabled models fails closed under strict", func(t *testing.T) {
		t.Parallel()
		pol := DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pol.FailoverPolicy = "strict"
		_, err := PickFromEntriesWithPolicy(entries, nil, pools, "judge", "pro", PickRequest{
			Policy:             &pol,
			ExcludeSubfamilies: []string{"neon", "carbon", "hydrogen"},
		})
		if !errors.Is(err, ErrAllPoolsExhausted) {
			t.Fatalf("got err=%v, want ErrAllPoolsExhausted", err)
		}
	})

	t.Run("excluding all enabled models falls back to disabled family under warn", func(t *testing.T) {
		t.Parallel()
		pol := DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pol.FailoverPolicy = "warn"
		pick, err := PickFromEntriesWithPolicy(entries, nil, pools, "judge", "pro", PickRequest{
			Policy:             &pol,
			ExcludeSubfamilies: []string{"neon", "carbon", "hydrogen"},
			ExcludeModels:      []string{"claude-opus-5-5-high"},
		})
		if err != nil {
			t.Fatalf("warn fallback failed: %v", err)
		}
		if pick.Model != "claude-sonnet-5-5-high" {
			t.Fatalf("got %q, want claude-sonnet-5-5-high", pick.Model)
		}
		if !strings.Contains(pick.FallbackReason, "failover_policy=warn") {
			t.Fatalf("FallbackReason=%q, want failover_policy=warn", pick.FallbackReason)
		}
	})
}

func TestPickPanelHierarchyAndPolicies(t *testing.T) {
	t.Parallel()

	live2Fam5Sub := panelTestEntries(
		"claude-opus-5-5-high", "claude-sonnet-5-5-high",
		"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high", "gemini-3.8-flash-high",
	)
	threeFam := panelTestEntries("claude-opus-5-5-high", "gpt-5-pro-high", "gemini-4-neon-high", "gemini-4-carbon-high")
	threeProWithCallerSub := panelTestEntries("claude-opus-5-5-high", "claude-sonnet-5-5-high", "gemini-4-neon-high", "gemini-4-carbon-high")
	tierSpillCatalog := panelTestEntries("claude-opus-5-5-high", "claude-opus-5-5-medium", "gemini-4-carbon-high", "claude-sonnet-5-5-high", "gemini-3.8-flash-high")
	subfamilyReuseCatalog := panelTestEntries("claude-opus-5-5-high", "claude-opus-5-5-medium", "gemini-4-carbon-high")
	twoModelCatalog := panelTestEntries("claude-opus-5-5-high", "gemini-4-carbon-high")
	anthPlusTwoGem := panelTestEntries("claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high")

	strictPol := DefaultPolicy()
	warnPol := DefaultPolicy()
	warnPol.FailoverPolicy = "warn"
	disabledAnthStrict := DefaultPolicy()
	disabledAnthStrict.DisabledFamilies = []string{"anthropic"}
	disabledAnthStrict.FailoverPolicy = "strict"
	disabledAnthWarn := DefaultPolicy()
	disabledAnthWarn.DisabledFamilies = []string{"anthropic"}
	disabledAnthWarn.FailoverPolicy = "warn"

	tests := []struct {
		name           string
		entries        []CatalogEntry
		pools          []Pool
		role, tier     string
		req            PickRequest
		seats          int
		wantModels     []string
		wantDistinct   bool
		wantFBContains string
		wantNoFB       bool
		wantErrIs      error
		wantErr        bool
	}{
		{
			name:    "3-family catalog spans all 3 families in pro excluding callerSub",
			entries: threeFam, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{CallerModel: "gemini-4-neon-high"}, seats: DefaultJudgePanelSeats,
			wantModels: []string{"claude-opus-5-5-high", "gpt-5-pro-high", "gemini-4-carbon-high"}, wantDistinct: true, wantNoFB: true,
		},
		{
			name:    "2-family 5-subfamily stays in pro excluding callerSub",
			entries: live2Fam5Sub, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{CallerModel: "gemini-4-neon-high"}, seats: DefaultJudgePanelSeats,
			wantModels: []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"}, wantDistinct: true, wantNoFB: true,
		},
		{
			name:    "3 pro subfamilies includes callerSub before spilling to flash",
			entries: threeProWithCallerSub, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{CallerModel: "gemini-4-neon-high"}, seats: DefaultJudgePanelSeats,
			wantModels: []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-neon-high"}, wantDistinct: true, wantNoFB: true,
		},
		{
			name:    "tier spill to flash when fewer than 3 pro subfamilies exist",
			entries: tierSpillCatalog, pools: healthyStandardPools(), role: "judge", tier: "pro", seats: DefaultJudgePanelSeats,
			wantModels: []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "claude-sonnet-5-5-high"}, wantDistinct: true, wantFBContains: "spilled from tier pro to flash",
		},
		{
			name:    "distinct healthy model IDs when fewer than 3 subfamilies across all tiers",
			entries: subfamilyReuseCatalog, pools: healthyStandardPools(), role: "judge", tier: "pro", seats: DefaultJudgePanelSeats,
			wantModels: []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "claude-opus-5-5-medium"}, wantDistinct: true, wantFBContains: "reused subfamily",
		},
		{
			name:    "anthropic below 30/20 floor shifts all 3 seats to healthy gemini subfamilies",
			entries: live2Fam5Sub,
			pools:   []Pool{{Name: "Gemini Models", Five: 85, Week: 80}, {Name: "Claude and GPT models", Five: 25, Week: 50}},
			role:    "judge", tier: "pro", req: PickRequest{CallerModel: "gemini-4-neon-high"}, seats: DefaultJudgePanelSeats,
			wantDistinct: true, wantFBContains: "floor 30%/20%",
		},
		{
			name:    "anthropic below floor falls back to below-floor non-exhausted model when only 2 gemini models exist",
			entries: anthPlusTwoGem,
			pools:   []Pool{{Name: "Gemini Models", Five: 85, Week: 80}, {Name: "Claude and GPT models", Five: 15, Week: 15}},
			role:    "judge", tier: "pro", seats: DefaultJudgePanelSeats,
			wantDistinct: true, wantFBContains: "below-floor",
		},
		{
			name:    "strict fails closed with ErrInsufficientPanelModels when fewer than 3 healthy models exist",
			entries: twoModelCatalog, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{Policy: &strictPol}, seats: DefaultJudgePanelSeats, wantErrIs: ErrInsufficientPanelModels,
		},
		{
			name:    "warn fills remaining seat reusing highest-ranked healthy model with FallbackReason",
			entries: twoModelCatalog, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{Policy: &warnPol}, seats: DefaultJudgePanelSeats,
			wantModels: []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "claude-opus-5-5-high"}, wantFBContains: "failover_policy=warn",
		},
		{
			name:    "disabled anthropic under strict with only 2 gemini models fails closed",
			entries: anthPlusTwoGem, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{Policy: &disabledAnthStrict}, seats: DefaultJudgePanelSeats, wantErrIs: ErrInsufficientPanelModels,
		},
		{
			name:    "disabled anthropic under warn falls back to disabled family for seat 3",
			entries: anthPlusTwoGem, pools: healthyStandardPools(), role: "judge", tier: "pro",
			req: PickRequest{Policy: &disabledAnthWarn}, seats: DefaultJudgePanelSeats, wantDistinct: true, wantFBContains: "failover_policy=warn",
		},
		{
			name:    "exhausted pool excludes anthropic and fails strict with ErrInsufficientPanelModels",
			entries: anthPlusTwoGem,
			pools:   []Pool{{Name: "Gemini Models", Five: 80, Week: 80}, {Name: "Claude and GPT models", Five: 0, Week: 0}},
			role:    "judge", tier: "pro", req: PickRequest{Policy: &strictPol}, seats: DefaultJudgePanelSeats, wantErrIs: ErrInsufficientPanelModels,
		},
		{
			name:    "all pools exhausted returns ErrAllPoolsExhausted",
			entries: live2Fam5Sub,
			pools:   []Pool{{Name: "Gemini Models", Five: 0, Week: 0}, {Name: "Claude and GPT models", Five: 0, Week: 0}},
			role:    "judge", tier: "pro", seats: DefaultJudgePanelSeats, wantErrIs: ErrAllPoolsExhausted,
		},
		{name: "invalid seat count fails", entries: live2Fam5Sub, pools: healthyStandardPools(), role: "judge", tier: "pro", seats: 0, wantErr: true},
		{name: "empty catalog fails", entries: nil, pools: healthyStandardPools(), role: "judge", tier: "pro", seats: DefaultJudgePanelSeats, wantErr: true},
		{name: "unknown role fails", entries: live2Fam5Sub, pools: healthyStandardPools(), role: "bogus", tier: "pro", seats: DefaultJudgePanelSeats, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := PickPanelFromEntriesWithPolicy(tc.entries, tc.pools, tc.role, tc.tier, tc.req, tc.seats)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("err = %v, want errors.Is(_, %v)", err, tc.wantErrIs)
				}
				return
			}
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if len(got.Seats) != tc.seats {
				t.Fatalf("len(Seats) = %d, want %d", len(got.Seats), tc.seats)
			}
			seen := map[string]bool{}
			gotModels := make([]string, len(got.Seats))
			for i, s := range got.Seats {
				if s.Seat != i+1 {
					t.Fatalf("seat[%d].Seat = %d, want %d", i, s.Seat, i+1)
				}
				gotModels[i] = s.Pick.Model
				if tc.wantDistinct && seen[s.Pick.Model] {
					t.Fatalf("duplicate model %q in distinct panel %v", s.Pick.Model, gotModels)
				}
				seen[s.Pick.Model] = true
			}
			if len(tc.wantModels) > 0 {
				for i, want := range tc.wantModels {
					if gotModels[i] != want {
						t.Fatalf("models = %v, want %v", gotModels, tc.wantModels)
					}
				}
			}
			if tc.wantNoFB && got.FallbackReason != "" {
				t.Fatalf("FallbackReason = %q, want empty", got.FallbackReason)
			}
			if tc.wantFBContains != "" && !strings.Contains(got.FallbackReason, tc.wantFBContains) {
				t.Fatalf("FallbackReason = %q, want substring %q", got.FallbackReason, tc.wantFBContains)
			}
			// Verify Anthropic 30%/20% floor case never picks Anthropic when 3 healthy Gemini models exist.
			if strings.Contains(tc.name, "shifts all 3 seats to healthy gemini") {
				for _, s := range got.Seats {
					if s.Pick.Family != "gemini" {
						t.Fatalf("expected all gemini seats under low anthropic quota, got %v", gotModels)
					}
				}
			}
		})
	}
}

func TestPickPanelQuotaSheddingAndExcludesGoneAndOrchestrator(t *testing.T) {
	t.Parallel()

	gone := panelTestEntry("claude-opus-5-5-high")
	gone.Status = "gone"
	orch := panelTestEntry("gemini-4-orchestrator")

	entries := []CatalogEntry{
		gone,
		orch,
		panelTestEntry("claude-opus-5-5-medium"),
		panelTestEntry("gemini-4-carbon-high"),
		panelTestEntry("gemini-4-carbon-medium"),
		panelTestEntry("gemini-4-hydrogen-high"),
		panelTestEntry("gemini-4-hydrogen-medium"),
	}
	pools := []Pool{
		{Name: "Gemini Models", Five: 35, Week: 35}, // soft shedding (<40%)
		{Name: "Claude and GPT models", Five: 70, Week: 70},
	}
	pol := DefaultPolicy()
	pol.RolePreferences = map[string]RolePreference{
		"judge": {Effort: "high"},
	}

	got, err := PickPanelFromEntriesWithPolicy(entries, pools, "judge", "pro", PickRequest{Policy: &pol}, DefaultJudgePanelSeats)
	if err != nil {
		t.Fatalf("PickPanelFromEntriesWithPolicy: %v", err)
	}
	want := []string{"claude-opus-5-5-medium", "gemini-4-carbon-medium", "gemini-4-hydrogen-medium"}
	for i, w := range want {
		if got.Seats[i].Pick.Model != w {
			t.Fatalf("seat %d = %q, want %q (all: %+v)", i+1, got.Seats[i].Pick.Model, w, got.Seats)
		}
	}
	if got.Seats[1].Pick.ShedTier != "soft" || got.Seats[2].Pick.ShedTier != "soft" {
		t.Fatalf("expected soft shedding on Gemini seats, got %q and %q", got.Seats[1].Pick.ShedTier, got.Seats[2].Pick.ShedTier)
	}
}

func TestPickPanelResolveRoleWithOptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("explicit models bypass agy probes", func(t *testing.T) {
		t.Parallel()
		called := false
		res, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
			Role: "judge",
			Tier: "pro",
			ListModels: func(context.Context, string) ([]string, error) {
				called = true
				return nil, errors.New("should not call ListModels")
			},
			UsageProbe: func(context.Context, string) (string, error) {
				called = true
				return "", errors.New("should not call UsageProbe")
			},
		}, DefaultJudgePanelSeats, []string{" claude-opus-5-5-high ", "gemini-4-carbon-high", "gemini-4-hydrogen-high"})
		if err != nil {
			t.Fatalf("ResolveRolePanelWithOptions explicit: %v", err)
		}
		if called {
			t.Fatal("ListModels/UsageProbe should not be called for explicit models")
		}
		if res.FallbackReason != "" {
			t.Fatalf("FallbackReason = %q, want empty", res.FallbackReason)
		}
		if len(res.Seats) != 3 || res.Seats[0].Pick.Model != "claude-opus-5-5-high" || res.Seats[0].Pick.Family != "anthropic" || res.Seats[0].Pick.Subfamily != "opus" {
			t.Fatalf("unexpected seats: %+v", res.Seats)
		}
	})

	t.Run("explicit duplicate models are refused case-insensitively", func(t *testing.T) {
		t.Parallel()
		for _, dup := range [][]string{
			{"claude-opus-5-5-high", "claude-opus-5-5-high", "gemini-4-carbon-high"},
			{"claude-opus-5-5-high", "CLAUDE-OPUS-5-5-HIGH", "gemini-4-carbon-high"},
		} {
			_, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
				Role: "judge", Tier: "pro",
			}, DefaultJudgePanelSeats, dup)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
				t.Fatalf("explicit duplicates %v: got err=%v, want duplicate refusal", dup, err)
			}
		}
	})

	t.Run("explicit models validation errors", func(t *testing.T) {
		t.Parallel()
		badCases := [][]string{
			{"claude-opus-5-5-high"},
			{"claude-opus-5-5-high", "gemini-4-carbon-high"},
			{"a", "b", "c", "d"},
			{"claude-opus-5-5-high", "  ", "gemini-4-carbon-high"},
			{"claude-opus-5-5-high", "bad model!", "gemini-4-carbon-high"},
			{"claude-opus-5-5-high", "../evil", "gemini-4-carbon-high"},
		}
		for _, exp := range badCases {
			if _, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{Role: "judge", Tier: "pro"}, DefaultJudgePanelSeats, exp); err == nil {
				t.Fatalf("expected error for explicitModels=%v", exp)
			}
		}
		if _, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{Role: "judge", Tier: "pro", ExplicitModel: "claude-opus-5-5-high", AgyPath: "agy"}, DefaultJudgePanelSeats, nil); err == nil {
			t.Fatal("expected error when opts.ExplicitModel is set on panel resolve")
		}
	})

	t.Run("dynamic resolve probes usage persists pools and reuses fresh cache", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
		parsed := ParseModelsOutput(
			"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
				"gemini-4-neon-high\tGemini 4 Neon (High)\n" +
				"gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
				"gemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\n",
		)
		cat := BuildCatalog(now, parsed, nil, nil)
		if err := SaveCatalog(home, cat); err != nil {
			t.Fatal(err)
		}

		listFn := func(context.Context, string) ([]string, error) {
			return []string{"claude-opus-5-5-high", "gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"}, nil
		}
		usageCalls := 0
		usageFn := func(context.Context, string) (string, error) {
			usageCalls++
			return "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
				"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
				"Claude and GPT models\tWeekly Limit Remaining\t50%\tx\n" +
				"Claude and GPT models\tFive Hour Limit Remaining\t60%\tx\n", nil
		}
		opts := ResolveRoleOptions{
			Home: home, AgyPath: "agy", Role: "judge", Tier: "pro",
			CallerModel: "gemini-4-neon-high", PersistPools: true,
			ListModels: listFn, UsageProbe: usageFn,
			Now: func() time.Time { return now },
		}
		res1, err := ResolveRolePanelWithOptions(ctx, opts, DefaultJudgePanelSeats, nil)
		if err != nil {
			t.Fatalf("first dynamic resolve: %v", err)
		}
		if usageCalls != 1 {
			t.Fatalf("usageCalls = %d, want 1", usageCalls)
		}
		want := []string{"claude-opus-5-5-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"}
		for i, w := range want {
			if res1.Seats[i].Pick.Model != w {
				t.Fatalf("seat %d = %q, want %q", i+1, res1.Seats[i].Pick.Model, w)
			}
		}

		// Second call within TTL reuses persisted fresh pools without calling UsageProbe again.
		opts.Now = func() time.Time { return now.Add(time.Minute) }
		res2, err := ResolveRolePanelWithOptions(ctx, opts, DefaultJudgePanelSeats, nil)
		if err != nil {
			t.Fatalf("second dynamic resolve: %v", err)
		}
		if usageCalls != 1 {
			t.Fatalf("usageCalls after fresh cache = %d, want 1", usageCalls)
		}
		for i, w := range want {
			if res2.Seats[i].Pick.Model != w {
				t.Fatalf("cached seat %d = %q, want %q", i+1, res2.Seats[i].Pick.Model, w)
			}
		}
	})

	t.Run("dynamic resolve fails closed on corrupt policy or missing agy", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeRawPolicy(t, home, `{"unknown_key": true}`)
		_, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
			Home: home, AgyPath: "agy", Role: "judge", Tier: "pro",
		}, DefaultJudgePanelSeats, nil)
		if err == nil {
			t.Fatal("expected error for corrupt models-policy.json")
		}
		if _, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
			Role: "judge", Tier: "pro",
		}, DefaultJudgePanelSeats, nil); err == nil {
			t.Fatal("expected error when AgyPath is empty")
		}
	})
}

func TestPickPanelDeterminismAndDuplicateEntries(t *testing.T) {
	t.Parallel()

	entries := []CatalogEntry{
		panelTestEntry("claude-opus-5-5-high"),
		panelTestEntry("claude-sonnet-5-5-high"),
		panelTestEntry("gemini-4-neon-high"),
		panelTestEntry("gemini-4-carbon-high"),
		panelTestEntry("gemini-4-hydrogen-high"),
	}
	pools := healthyStandardPools()
	req := PickRequest{
		CallerModel:   "gemini-4-neon-high",
		ExcludeModels: []string{"gemini-4-carbon-high"},
	}

	first, err := PickPanelFromEntriesWithPolicy(entries, pools, "judge", "pro", req, DefaultJudgePanelSeats)
	if err != nil {
		t.Fatalf("PickPanelFromEntriesWithPolicy: %v", err)
	}
	for _, s := range first.Seats {
		if s.Pick.Model == "gemini-4-carbon-high" {
			t.Fatalf("excluded model gemini-4-carbon-high was selected in %+v", first.Seats)
		}
	}
	for i := 0; i < 10; i++ {
		again, err := PickPanelFromEntriesWithPolicy(entries, pools, "judge", "pro", req, DefaultJudgePanelSeats)
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		for seatIdx := range first.Seats {
			if again.Seats[seatIdx].Pick.Model != first.Seats[seatIdx].Pick.Model {
				t.Fatalf("non-deterministic seat %d: run %d got %q, want %q", seatIdx+1, i, again.Seats[seatIdx].Pick.Model, first.Seats[seatIdx].Pick.Model)
			}
		}
	}

	dupEntries := []CatalogEntry{
		panelTestEntry("claude-opus-5-5-high"),
		panelTestEntry("claude-opus-5-5-high"),
		panelTestEntry("gemini-4-carbon-high"),
	}
	if _, err := PickPanelFromEntriesWithPolicy(dupEntries, pools, "judge", "pro", PickRequest{}, DefaultJudgePanelSeats); !errors.Is(err, ErrInsufficientPanelModels) {
		t.Fatalf("duplicate catalog entries under strict: got err=%v, want ErrInsufficientPanelModels", err)
	}
}

func TestPickPanelRejectsInteractiveOnlyExplicit(t *testing.T) {
	t.Parallel()
	_, err := ResolveRolePanelWithOptions(context.Background(), ResolveRoleOptions{
		Role: "judge",
		Tier: "pro",
	}, DefaultJudgePanelSeats, []string{"claude-opus-5-5-high", "gemini-pro-orchestrator-neon", "gemini-4-carbon-high"})
	if err == nil || !strings.Contains(err.Error(), "interactive-only") {
		t.Fatalf("expected interactive-only explicit model rejection, got err=%v", err)
	}
}
