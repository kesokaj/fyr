package dream

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestDreamExplicitModelEnforcesPolicy(t *testing.T) {
	t.Parallel()

	t.Run("no policy file still denies tier aliases and interactive-only IDs", func(t *testing.T) {
		home := t.TempDir()
		for _, bad := range []string{"pro", "flash", "flash_lite", "flash-lite", "auto", "inherit", "gemini-pro-orchestrator-neon"} {
			got, err := (Options{Home: home, Model: bad}).resolveModel()
			if !errors.Is(err, models.ErrPolicyBlocked) || got != "" {
				t.Errorf("resolveModel(Model=%q) = (%q, %v), want (\"\", ErrPolicyBlocked)", bad, got, err)
			}
		}
		if got, err := (Options{Home: home, Model: "gemini-4-argon-medium"}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
			t.Fatalf("resolveModel(allowed concrete without policy) = (%q, %v), want gemini-4-argon-medium nil", got, err)
		}
	})

	t.Run("policy disabled_families, disabled_models, and allowed_models block explicit model", func(t *testing.T) {
		home := t.TempDir()
		cat := models.BuildCatalog(now, []models.CatalogEntry{
			{ID: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon (Medium)", Family: "gemini", Subfamily: "argon", Tier: "pro", Effort: "medium", Status: "active"},
			{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)", Family: "gemini", Subfamily: "flash", Tier: "flash", Effort: "medium", Status: "active"},
			{ID: "claude-sonnet-5-5-medium", DisplayName: "Claude Sonnet 5.5 (Medium)", Family: "anthropic", Subfamily: "sonnet", Tier: "flash", Effort: "medium", Status: "active"},
		}, nil, nil)
		if err := models.SaveCatalog(home, cat); err != nil {
			t.Fatalf("SaveCatalog: %v", err)
		}
		pol := models.DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pol.DisabledModels = []string{"gemini-3.*"}
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}

		for _, blocked := range []string{
			"claude-sonnet-5-5-medium",
			"gemini-3.8-flash-medium",
			"Gemini 3.8 Flash (Medium)",
			"other-model-1",
		} {
			got, err := (Options{Home: home, Model: blocked}).resolveModel()
			if !errors.Is(err, models.ErrPolicyBlocked) || got != "" {
				t.Errorf("resolveModel(Model=%q) = (%q, %v), want (\"\", ErrPolicyBlocked)", blocked, got, err)
			}
		}

		if got, err := (Options{Home: home, Model: "gemini-4-argon-medium"}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
			t.Fatalf("resolveModel(allowed) = (%q, %v), want gemini-4-argon-medium nil", got, err)
		}
	})

	t.Run("corrupt models-policy.json fails closed even with explicit model", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, harness.StateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := (Options{Home: home, Model: "gemini-4-argon-medium"}).resolveModel(); err == nil || got != "" {
			t.Fatalf("resolveModel(corrupt policy) = (%q, %v), want error", got, err)
		}
	})

	t.Run("unpinned dream with missing catalog fails closed under restrictive policy", func(t *testing.T) {
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		if got, err := (Options{Home: home}).resolveModel(); err == nil || got != "" {
			t.Fatalf("resolveModel(unpinned, missing catalog, restrictive policy) = (%q, %v), want error", got, err)
		}
	})
}
