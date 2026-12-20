package hooks

import (
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/vet"
)

func seedHookClassificationCatalog(t *testing.T, home string) models.Catalog {
	t.Helper()
	cat := models.Catalog{
		Entries: []models.CatalogEntry{
			{
				ID:               "custom-catalog-unknown-medium",
				DisplayName:      "Custom Unknown (medium)",
				Family:           "gemini",
				Class:            "unknown",
				Tier:             "unknown",
				Effort:           "medium",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-fast-empty",
				DisplayName:      "Custom Fast",
				Family:           "other",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-fast-medium",
				DisplayName:      "Custom Fast (medium)",
				Family:           "other",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "medium",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-fast-low",
				DisplayName:      "Custom Fast (low)",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "low",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-fast-high",
				DisplayName:      "Custom Fast (high)",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "high",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-light-high",
				DisplayName:      "Custom Light (high)",
				Family:           "gemini",
				Class:            "light",
				Tier:             "light",
				Effort:           "high",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-frontier-medium",
				DisplayName:      "Custom Frontier (medium)",
				Family:           "gemini",
				Class:            "frontier",
				Tier:             "pro",
				Effort:           "medium",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "custom-catalog-orch",
				DisplayName:      "Custom Orchestrator",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "medium",
				Mode:             "orchestrator",
				InteractiveOnly:  true,
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "gemini-helium-medium",
				DisplayName:      "Gemini Helium (medium)",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "medium",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "gemini-helium-high",
				DisplayName:      "Gemini Helium (high)",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "high",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "gemini-4-hydrogen-medium",
				DisplayName:      "Gemini 4 Hydrogen (medium)",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "medium",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "claude-sonnet-5-5-low",
				DisplayName:      "Claude Sonnet 5.5 (low)",
				Family:           "anthropic",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "low",
				Status:           "active",
				MetadataResolved: true,
			},
			{
				ID:               "gemini-2.5-flash-lite-high",
				DisplayName:      "Gemini 2.5 Flash-Lite (high)",
				Family:           "gemini",
				Class:            "light",
				Tier:             "light",
				Effort:           "high",
				Status:           "active",
				MetadataResolved: true,
			},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
	return cat
}

func TestFastExecutionModelForHome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	seedHookClassificationCatalog(t, home)

	cases := []struct {
		name        string
		home        string
		model       string
		wantFast    bool
		wantUpgrade bool
	}{
		// Unknown models are never treated as fast or pro-upgraded.
		{"unknown gemini nova", "", "gemini-5-nova-medium", false, false},
		{"unknown gemini lithium", "", "gemini-lithium-medium", false, false},
		{"unknown other acme", "", "custom-acme-model-medium", false, false},
		{"unknown catalog entry", home, "custom-catalog-unknown-medium", false, false},

		// Light class is always fast even at high effort.
		{"light flash-lite high", "", "gemini-2.5-flash-lite-high", true, true},
		{"light haiku high", "", "claude-haiku-4-5-high", true, true},
		{"light catalog high", home, "custom-catalog-light-high", true, true},

		// Anthropic fast class: low only.
		{"anthropic sonnet low", "", "claude-sonnet-5-5-low", true, true},
		{"anthropic sonnet medium", "", "claude-sonnet-5-5-medium", false, false},
		{"anthropic sonnet high", "", "claude-sonnet-5-5-high", false, false},

		// Non-Anthropic fast class: medium/low/empty -> true; high/xhigh/max -> false.
		{"helium medium", "", "gemini-helium-medium", true, true},
		{"helium low", "", "gemini-helium-low", true, true},
		{"helium empty effort", "", "gemini-helium", true, true},
		{"hydrogen medium", "", "gemini-4-hydrogen-medium", true, true},
		{"hydrogen low", "", "gemini-4-hydrogen-low", true, true},
		{"flash medium", "", "gemini-3.8-flash-medium", true, true},
		{"flash empty effort", "", "gemini-2.5-flash", true, true},
		{"gpt-oss medium", "", "gpt-oss-120b-medium", true, true},
		{"catalog fast empty effort", home, "custom-catalog-fast-empty", true, true},
		{"catalog fast medium", home, "custom-catalog-fast-medium", true, true},
		{"catalog fast low", home, "custom-catalog-fast-low", true, true},
		{"catalog fast models prefix", home, "models/custom-catalog-fast-medium", true, true},
		{"catalog fast display name", home, "Gemini Helium (medium)", true, true},

		{"hydrogen high", "", "gemini-4-hydrogen-high", false, false},
		{"hydrogen xhigh", "", "gemini-4-hydrogen-xhigh", false, false},
		{"hydrogen max", "", "gemini-4-hydrogen-max", false, false},
		{"helium high", "", "gemini-helium-high", false, false},
		{"helium high catalog", home, "gemini-helium-high", false, false},
		{"flash high", "", "gemini-3.8-flash-high", false, false},
		{"catalog fast high", home, "custom-catalog-fast-high", false, false},

		// Frontier, orchestrators, empty, and auto.
		{"frontier neon high", "", "gemini-4-neon-high", false, false},
		{"frontier neon medium", "", "gemini-4-neon-medium", false, false},
		{"frontier opus high", "", "claude-opus-5-5-high", false, false},
		{"catalog frontier medium", home, "custom-catalog-frontier-medium", false, false},
		{"orchestrator bare", "", "gemini-pro-orchestrator", false, false},
		{"orchestrator neon", "", "gemini-pro-orchestrator-neon", false, false},
		{"catalog orchestrator", home, "custom-catalog-orch", false, false},
		{"empty model", "", "", false, false},
		{"auto alias", "", "auto", false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFastExecutionModelForHome(tc.home, tc.model); got != tc.wantFast {
				t.Errorf("isFastExecutionModelForHome(%q, %q) = %v, want %v", tc.home, tc.model, got, tc.wantFast)
			}
			if got := NeedsGuardedProUpgradeForHome(tc.home, tc.model); got != tc.wantUpgrade {
				t.Errorf("NeedsGuardedProUpgradeForHome(%q, %q) = %v, want %v", tc.home, tc.model, got, tc.wantUpgrade)
			}
		})
	}
}

func TestClassifyModelNudge(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	seedHookClassificationCatalog(t, home)

	cases := []struct {
		name     string
		home     string
		model    string
		fam      string
		class    string
		eff      string
		res      vet.Result
		wantSent string
	}{
		{
			name:     "frontier heavy trivial nudges fast",
			home:     home,
			model:    "gemini-4-neon-high",
			fam:      "gemini",
			class:    "frontier",
			eff:      "high",
			res:      vet.Result{Intent: vet.IntentTrivial},
			wantSent: "__model_nudge__:fast",
		},
		{
			name:     "legacy pro heavy trivial nudges fast",
			home:     home,
			model:    "gemini-4-neon-high",
			fam:      "gemini",
			class:    "pro",
			eff:      "high",
			res:      vet.Result{Intent: vet.IntentTrivial},
			wantSent: "__model_nudge__:fast",
		},
		{
			name:     "anthropic frontier medium trivial nudges fast",
			home:     home,
			model:    "claude-opus-5-5-medium",
			fam:      "anthropic",
			class:    "frontier",
			eff:      "medium",
			res:      vet.Result{Intent: vet.IntentTrivial},
			wantSent: "__model_nudge__:fast",
		},
		{
			name:     "unknown model feature never nudges pro",
			home:     home,
			model:    "gemini-5-nova-medium",
			fam:      "gemini",
			class:    "unknown",
			eff:      "medium",
			res:      vet.Result{Intent: vet.IntentFeature},
			wantSent: "",
		},
		{
			name:     "unknown catalog model low-score bug never nudges pro",
			home:     home,
			model:    "custom-catalog-unknown-medium",
			fam:      "gemini",
			class:    "unknown",
			eff:      "medium",
			res:      vet.Result{Intent: vet.IntentBug, Score: 40},
			wantSent: "",
		},
		{
			name:     "high-effort fast model feature never nudges pro",
			home:     home,
			model:    "gemini-4-hydrogen-high",
			fam:      "gemini",
			class:    "fast",
			eff:      "high",
			res:      vet.Result{Intent: vet.IntentFeature},
			wantSent: "",
		},
		{
			name:     "medium-effort fast model feature nudges pro",
			home:     home,
			model:    "gemini-helium-medium",
			fam:      "gemini",
			class:    "fast",
			eff:      "medium",
			res:      vet.Result{Intent: vet.IntentFeature},
			wantSent: "__model_nudge__:pro",
		},
		{
			name:     "light model low-score bug nudges pro",
			home:     home,
			model:    "gemini-2.5-flash-lite-high",
			fam:      "gemini",
			class:    "light",
			eff:      "high",
			res:      vet.Result{Intent: vet.IntentBug, Score: 50},
			wantSent: "__model_nudge__:pro",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sent, tip := classifyModelNudge(tc.home, tc.model, tc.fam, tc.class, tc.eff, tc.res)
			if sent != tc.wantSent {
				t.Fatalf("classifyModelNudge(%q, class=%q) = (%q, %q), want sentinel %q", tc.model, tc.class, sent, tip, tc.wantSent)
			}
			if tc.wantSent != "" && tip == "" {
				t.Errorf("expected non-empty tip for sentinel %q", tc.wantSent)
			}
		})
	}
}

func TestSwarmEvaluateSingleModelPolicyPreferences(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cat := seedHookClassificationCatalog(t, home)

	guardedRoles := []string{"reviewer", "security", "judge", "verifier", "dreamer"}

	t.Run("explicit Model and FallbackModels allow fast model on guarded roles", func(t *testing.T) {
		for _, role := range guardedRoles {
			pol := models.DefaultPolicy()
			pol.RolePreferences = map[string]models.RolePreference{
				role: {
					Model:          "gemini-4-hydrogen-medium",
					FallbackModels: []string{"gemini-helium-medium"},
				},
			}
			for _, raw := range []string{
				"gemini-4-hydrogen-medium",
				"models/gemini-4-hydrogen-medium",
				"Gemini 4 Hydrogen (medium)",
				"gemini-helium-medium",
				"Gemini Helium (medium)",
			} {
				if deny := evaluateSingleSwarmModel(home, "add", role, raw, pol, cat); deny != "" {
					t.Errorf("role=%s raw=%q with explicit role_preference: got deny %q, want allow", role, raw, deny)
				}
			}
		}
	})

	t.Run("models prefix and display name in role_preferences resolve cleanly", func(t *testing.T) {
		pol := models.DefaultPolicy()
		pol.RolePreferences = map[string]models.RolePreference{
			"reviewer": {
				Model:          "models/gemini-4-hydrogen-medium",
				FallbackModels: []string{"Gemini Helium (medium)"},
			},
			"dreamer": {
				Model: "models/claude-sonnet-5-5-low",
			},
		}
		if deny := evaluateSingleSwarmModel(home, "add", "reviewer", "gemini-4-hydrogen-medium", pol, cat); deny != "" {
			t.Errorf("reviewer prefixed Model in policy: got deny %q, want allow", deny)
		}
		if deny := evaluateSingleSwarmModel(home, "add", "reviewer", "gemini-helium-medium", pol, cat); deny != "" {
			t.Errorf("reviewer DisplayName FallbackModel in policy: got deny %q, want allow", deny)
		}
		// Works with empty catalog when both sides use raw or models/-prefixed ID.
		if deny := evaluateSingleSwarmModel("", "add", "dreamer", "claude-sonnet-5-5-low", pol, models.Catalog{}); deny != "" {
			t.Errorf("dreamer prefixed Model without catalog: got deny %q, want allow", deny)
		}
		if deny := evaluateSingleSwarmModel("", "add", "reviewer", "models/gemini-4-hydrogen-medium", pol, models.Catalog{}); deny != "" {
			t.Errorf("reviewer prefixed raw without catalog: got deny %q, want allow", deny)
		}
	})

	t.Run("unlisted weak models remain denied on guarded roles", func(t *testing.T) {
		pol := models.DefaultPolicy()
		pol.RolePreferences = map[string]models.RolePreference{
			"reviewer": {
				Model:          "gemini-helium-medium",
				FallbackModels: []string{"gemini-4-hydrogen-high"},
			},
			"security": {
				Subfamily: "hydrogen",
				Effort:    "medium",
			},
		}
		cases := []struct {
			role, model string
		}{
			{"reviewer", "gemini-4-hydrogen-medium"},
			{"reviewer", "claude-sonnet-5-5-low"},
			{"security", "gemini-4-hydrogen-medium"},
			{"judge", "gemini-helium-medium"},
			{"verifier", "gemini-2.5-flash-lite-high"},
			{"dreamer", "claude-sonnet-5-5-low"},
		}
		for _, tc := range cases {
			deny := evaluateSingleSwarmModel(home, "add", tc.role, tc.model, pol, cat)
			if !strings.Contains(deny, "[MODEL_OVERRIDE]") {
				t.Errorf("role=%s unlisted weak model=%q: got %q, want [MODEL_OVERRIDE] deny", tc.role, tc.model, deny)
			}
		}
	})

	t.Run("policy-blocked models remain denied even if explicitly listed", func(t *testing.T) {
		pol := models.DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pol.DisabledModels = []string{"gemini-4-hydrogen-*"}
		pol.RolePreferences = map[string]models.RolePreference{
			"reviewer": {
				Model:          "claude-sonnet-5-5-low",
				FallbackModels: []string{"gemini-4-hydrogen-medium"},
			},
		}
		for _, m := range []string{"claude-sonnet-5-5-low", "gemini-4-hydrogen-medium"} {
			deny := evaluateSingleSwarmModel(home, "add", "reviewer", m, pol, cat)
			if !strings.Contains(deny, "[MODEL_POLICY]") {
				t.Errorf("policy-blocked listed model=%q: got %q, want [MODEL_POLICY] deny", m, deny)
			}
		}
	})
}
