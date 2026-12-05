package dream

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestDreamResolveModelHonorsPolicyAndDreamerRole(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cat := models.BuildCatalog(now, []models.CatalogEntry{
		{ID: "gemini-4-carbon-high", Family: "gemini", Subfamily: "carbon", Tier: "pro", Effort: "high", Status: "active"},
		{ID: "gemini-4-argon-medium", Family: "gemini", Subfamily: "argon", Tier: "flash", Effort: "medium", Status: "active"},
		{ID: "claude-sonnet-5-5-medium", Family: "anthropic", Subfamily: "sonnet", Tier: "flash", Effort: "medium", Status: "active"},
	}, nil, nil)
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}

	// Default (no policy): picks flash tier model cleanly.
	if got := (Options{Home: home}).resolveModel(); got != "gemini-4-argon-medium" {
		t.Fatalf("resolveModel default = %q, want gemini-4-argon-medium", got)
	}

	// Policy role_preferences.dreamer overrides subfamily/effort cleanly.
	pol := models.DefaultPolicy()
	pol.RolePreferences = map[string]models.RolePreference{
		"dreamer": {Subfamily: "carbon", Effort: "high"},
	}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	if got := (Options{Home: home}).resolveModel(); got != "gemini-4-carbon-high" {
		t.Fatalf("resolveModel with dreamer role_preferences = %q, want gemini-4-carbon-high", got)
	}

	// Policy disabled_families removes gemini and routes dreamer to allowed family.
	polDisabled := models.DefaultPolicy()
	polDisabled.DisabledFamilies = []string{"gemini"}
	if err := models.SavePolicy(home, polDisabled); err != nil {
		t.Fatalf("SavePolicy disabled: %v", err)
	}
	if got := (Options{Home: home}).resolveModel(); got != "claude-sonnet-5-5-medium" {
		t.Fatalf("resolveModel with disabled gemini = %q, want claude-sonnet-5-5-medium", got)
	}

	// Corrupt models-policy.json fails closed (returns empty, never ignores policy).
	badHome := t.TempDir()
	if err := models.SaveCatalog(badHome, cat); err != nil {
		t.Fatalf("SaveCatalog badHome: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badHome, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (Options{Home: badHome}).resolveModel(); got != "" {
		t.Fatalf("resolveModel with corrupt policy = %q, want empty (fail-closed)", got)
	}
}
