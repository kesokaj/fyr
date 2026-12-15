package auto

import (
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/models"
)

func TestAutoPickWorkerModelRoutesMechanicalFlashAndHonorsPolicy(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cat := models.BuildCatalog(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), []models.CatalogEntry{
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-3.8-flash-medium", Family: "gemini", Subfamily: "flash", Tier: "flash", Effort: "medium", Status: "active"},
		{ID: "claude-sonnet-5-5-medium", Family: "anthropic", Subfamily: "sonnet", Tier: "flash", Effort: "medium", Status: "active"},
	}, nil, nil)
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}

	var gotRole string
	r := &run{o: Options{
		Home: home,
		Ports: Ports{
			PickModel: func(h, role string) string {
				gotRole = role
				return testDefaultPorts().PickModel(h, role)
			},
		},
	}}

	// Non-DraftsOnly task routes to mechanical and picks highest-scoring non-xhigh Gemini model (role-only, no tier bucket).
	if m := r.pickWorkerModel(Task{Class: ClassHarnessEdit, DraftsOnly: false}); m != "gemini-4-carbon-high" {
		t.Fatalf("pickWorkerModel(non-drafts) = %q (role=%q), want gemini-4-carbon-high", m, gotRole)
	}
	if gotRole != "mechanical" {
		t.Fatalf("pickWorkerModel requested role %q, want mechanical", gotRole)
	}

	// DraftsOnly task also routes to mechanical.
	if m := r.pickWorkerModel(Task{Class: ClassRetroLite, DraftsOnly: true}); m != "gemini-4-carbon-high" {
		t.Fatalf("pickWorkerModel(drafts) = %q, want gemini-4-carbon-high", m)
	}

	// models-policy.json disabled_models skips blocked Gemini models cleanly.
	polModel := models.DefaultPolicy()
	polModel.DisabledModels = []string{"gemini-4-*"}
	if err := models.SavePolicy(home, polModel); err != nil {
		t.Fatalf("SavePolicy disabled_models: %v", err)
	}
	if m := r.pickWorkerModel(Task{Class: ClassHarnessEdit}); m != "gemini-3.8-flash-medium" {
		t.Fatalf("pickWorkerModel with disabled gemini-4-* = %q, want gemini-3.8-flash-medium", m)
	}

	// models-policy.json disabling gemini shifts auto worker to allowed family.
	pol := models.DefaultPolicy()
	pol.DisabledFamilies = []string{"gemini"}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	if m := r.pickWorkerModel(Task{Class: ClassHarnessEdit}); m != "claude-sonnet-5-5-medium" {
		t.Fatalf("pickWorkerModel with disabled gemini = %q, want claude-sonnet-5-5-medium", m)
	}

	// G9 50% 5h / 30% weekly quota floor stays intact for the picked model's pool.
	lowFivePool := "Claude and GPT models\tWeekly Limit Remaining\t80%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t49%\tx\n"
	if _, stop := gateBudgetForModel(0, "claude-sonnet-5-5-medium", lowFivePool, nil); !stop {
		t.Fatalf("G9 50%% 5h floor failed to stop at 49%% five-hour quota")
	}
	lowWeekPool := "Claude and GPT models\tWeekly Limit Remaining\t29%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t80%\tx\n"
	if _, stop := gateBudgetForModel(0, "claude-sonnet-5-5-medium", lowWeekPool, nil); !stop {
		t.Fatalf("G9 30%% weekly floor failed to stop at 29%% weekly quota")
	}
	okPool := "Claude and GPT models\tWeekly Limit Remaining\t55%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t80%\tx\n"
	if why, stop := gateBudgetForModel(0, "claude-sonnet-5-5-medium", okPool, nil); stop {
		t.Fatalf("G9 floor unexpectedly stopped at 55%% weekly / 80%% 5h quota: %q", why)
	}
}
