package dream

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestDreamExplicitModelEnforcesPolicy(t *testing.T) {
	t.Parallel()

	t.Run("no policy file still denies tier aliases and interactive-only IDs", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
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

func TestDreamExplicitModelCatalogAndFormatHardening(t *testing.T) {
	t.Parallel()

	t.Run("corrupt and symlinked models.json fail closed on explicit model", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, harness.StateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		catPath := models.CatalogPath(home)
		if err := os.WriteFile(catPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := (Options{Home: home, Model: "gemini-4-argon-medium"}).resolveModel(); err == nil || got != "" || !strings.Contains(err.Error(), "load model catalog") {
			t.Fatalf("corrupt catalog = (%q, %v), want load model catalog error", got, err)
		}

		symHome := t.TempDir()
		if err := os.MkdirAll(filepath.Join(symHome, harness.StateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		realCat := filepath.Join(t.TempDir(), "real-models.json")
		if err := os.WriteFile(realCat, []byte(`{"entries":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realCat, models.CatalogPath(symHome)); err != nil {
			t.Fatalf("os.Symlink: %v", err)
		}
		if got, err := (Options{Home: symHome, Model: "gemini-4-argon-medium"}).resolveModel(); err == nil || got != "" || !strings.Contains(err.Error(), "load model catalog") {
			t.Fatalf("symlink catalog = (%q, %v), want load model catalog error", got, err)
		}
	})

	t.Run("missing catalog rejects unresolved DisplayName and non-ModelIDRe strings", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.DisabledModels = []string{"gemini-3*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		for _, bad := range []string{
			"Gemini 3.8 Flash (Medium)",
			"--flag-inject",
			"-x",
			"bad model",
			"models/gemini-4-argon-medium",
			strings.Repeat("a", 65),
		} {
			got, err := (Options{Home: home, Model: bad}).resolveModel()
			if err == nil || got != "" {
				t.Errorf("resolveModel(Model=%q) = (%q, %v), want non-nil error", bad, got, err)
			}
		}
		if got, err := (Options{Home: home, Model: "gemini-4-argon-medium\u202e"}).resolveModel(); !errors.Is(err, models.ErrPolicyBlocked) || got != "" {
			t.Errorf("resolveModel(bidi rune) = (%q, %v), want ErrPolicyBlocked", got, err)
		}
		// Must-pass: concrete allowed model succeeds when catalog is simply absent.
		if got, err := (Options{Home: home, Model: "gemini-4-argon-medium"}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
			t.Fatalf("resolveModel(missing catalog, valid ID) = (%q, %v), want gemini-4-argon-medium nil", got, err)
		}
	})

	t.Run("valid catalog resolves DisplayName and models/ prefix to valid ModelIDRe ID", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cat := models.BuildCatalog(now, []models.CatalogEntry{
			{ID: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon (Medium)", Family: "gemini", Subfamily: "argon", Tier: "pro", Effort: "medium", Status: "active"},
		}, nil, nil)
		if err := models.SaveCatalog(home, cat); err != nil {
			t.Fatalf("SaveCatalog: %v", err)
		}
		for _, in := range []string{"Gemini 4 Argon (Medium)", "models/gemini-4-argon-medium"} {
			if got, err := (Options{Home: home, Model: in}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
				t.Errorf("resolveModel(Model=%q) = (%q, %v), want gemini-4-argon-medium nil", in, got, err)
			}
		}
	})
}

func TestDreamExplicitModelControlWhitespace(t *testing.T) {
	t.Parallel()
	badInputs := []string{
		"gemini-4-argon-medium\n",
		"\ngemini-4-argon-medium",
		"\tgemini-4-argon-medium",
		"\n",
		"\r",
	}
	homes := []struct {
		name        string
		withCatalog bool
	}{
		{name: "catalog-absent", withCatalog: false},
		{name: "catalog-present", withCatalog: true},
	}
	for _, tc := range homes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			if tc.withCatalog {
				cat := models.BuildCatalog(now, []models.CatalogEntry{
					{ID: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon (Medium)", Family: "gemini", Subfamily: "argon", Tier: "pro", Effort: "medium", Status: "active"},
				}, nil, nil)
				if err := models.SaveCatalog(home, cat); err != nil {
					t.Fatalf("SaveCatalog: %v", err)
				}
			}
			for _, bad := range badInputs {
				got, err := (Options{Home: home, Model: bad}).resolveModel()
				if !errors.Is(err, models.ErrPolicyBlocked) || got != "" {
					t.Errorf("resolveModel(Model=%q) = (%q, %v), want (\"\", ErrPolicyBlocked)", bad, got, err)
				}
			}
			got, err := (Options{Home: home, Model: " gemini-4-argon-medium "}).resolveModel()
			if err != nil || got != "gemini-4-argon-medium" {
				t.Errorf("resolveModel(ASCII-padded) = (%q, %v), want (\"gemini-4-argon-medium\", nil)", got, err)
			}
		})
	}
}
