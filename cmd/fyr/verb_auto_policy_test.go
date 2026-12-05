package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestAutoPickModelHonorsPolicyAndFailsClosed(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cat := models.BuildCatalog(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), []models.CatalogEntry{
		{ID: "gemini-3.8-flash-medium", Family: "gemini", Subfamily: "flash", Tier: "flash", Effort: "medium", Status: "active"},
		{ID: "claude-sonnet-5-5-medium", Family: "anthropic", Subfamily: "sonnet", Tier: "flash", Effort: "medium", Status: "active"},
	}, nil, nil)
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}

	if got := autoPickModel(home, "mechanical", "flash"); got != "gemini-3.8-flash-medium" {
		t.Fatalf("autoPickModel default = %q, want gemini-3.8-flash-medium", got)
	}

	pol := models.DefaultPolicy()
	pol.DisabledFamilies = []string{"gemini"}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	if got := autoPickModel(home, "mechanical", "flash"); got != "claude-sonnet-5-5-medium" {
		t.Fatalf("autoPickModel disabled gemini = %q, want claude-sonnet-5-5-medium", got)
	}

	// Corrupt policy fails closed (returns empty string).
	badHome := t.TempDir()
	if err := models.SaveCatalog(badHome, cat); err != nil {
		t.Fatalf("SaveCatalog badHome: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badHome, harness.StateDir, "models-policy.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := autoPickModel(badHome, "mechanical", "flash"); got != "" {
		t.Fatalf("autoPickModel corrupt policy = %q, want empty", got)
	}
}
