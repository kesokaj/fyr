package guard

import (
	"testing"

	"github.com/kesokaj/fyr/internal/models"
)

func TestFlashAliasActiveCatalogEntryAndPolicy(t *testing.T) {
	t.Parallel()

	t.Run("isActiveCatalogFlashEntry matches class fast, tier flash, or id flash and skips inactive/interactive", func(t *testing.T) {
		cases := []struct {
			name  string
			entry models.CatalogEntry
			want  bool
		}{
			{
				name:  "class fast without flash substring and empty tier",
				entry: models.CatalogEntry{ID: "gemini-helium-high", Class: "fast", Tier: "", Status: "active"},
				want:  true,
			},
			{
				name:  "class FAST case-insensitive empty status",
				entry: models.CatalogEntry{ID: "gemini-4-hydrogen-medium", Class: "FAST", Tier: "", Status: ""},
				want:  true,
			},
			{
				name:  "legacy tier flash without class",
				entry: models.CatalogEntry{ID: "custom-fast-model", Class: "", Tier: "flash", Status: "active"},
				want:  true,
			},
			{
				name:  "id contains flash without class or tier",
				entry: models.CatalogEntry{ID: "gemini-3.8-flash-medium", Class: "", Tier: "", Status: "active"},
				want:  true,
			},
			{
				name:  "frontier class is not flash",
				entry: models.CatalogEntry{ID: "gemini-4-neon-high", Class: "frontier", Tier: "pro", Status: "active"},
				want:  false,
			},
			{
				name:  "unknown class is not flash",
				entry: models.CatalogEntry{ID: "gemini-5-nova-medium", Class: "unknown", Tier: "unknown", Status: "active"},
				want:  false,
			},
			{
				name:  "retired class fast entry skipped",
				entry: models.CatalogEntry{ID: "gemini-helium-high", Class: "fast", Tier: "", Status: "retired"},
				want:  false,
			},
			{
				name:  "removed class fast entry skipped",
				entry: models.CatalogEntry{ID: "gemini-helium-high", Class: "fast", Tier: "", Status: "removed"},
				want:  false,
			},
			{
				name:  "interactive_only class fast entry skipped",
				entry: models.CatalogEntry{ID: "gemini-helium-high", Class: "fast", Tier: "", Status: "active", InteractiveOnly: true},
				want:  false,
			},
			{
				name:  "orchestrator id skipped",
				entry: models.CatalogEntry{ID: "gemini-pro-orchestrator", Class: "fast", Tier: "", Status: "active"},
				want:  false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := isActiveCatalogFlashEntry(tc.entry); got != tc.want {
					t.Errorf("isActiveCatalogFlashEntry(%+v) = %v, want %v", tc.entry, got, tc.want)
				}
			})
		}
	})

	t.Run("IsFlashAliasBlockedByPolicy honors class fast catalog entry without flash substring", func(t *testing.T) {
		blockedHome := t.TempDir()
		cat := models.Catalog{
			Entries: []models.CatalogEntry{
				{
					ID:               "gemini-helium-high",
					Family:           "gemini",
					Class:            "fast",
					Tier:             "",
					Effort:           "high",
					Status:           "active",
					MetadataResolved: true,
				},
			},
		}
		if err := models.SaveCatalog(blockedHome, cat); err != nil {
			t.Fatalf("SaveCatalog blockedHome: %v", err)
		}
		blockPol := models.DefaultPolicy()
		blockPol.DisabledModels = []string{"gemini-helium-*"}
		if err := models.SavePolicy(blockedHome, blockPol); err != nil {
			t.Fatalf("SavePolicy blockedHome: %v", err)
		}
		if blocked, rule := IsFlashAliasBlockedByPolicy(blockedHome); !blocked || rule != "disabled_model" {
			t.Errorf("IsFlashAliasBlockedByPolicy(blocked helium) = (%v, %q), want (true, disabled_model)", blocked, rule)
		}

		allowedHome := t.TempDir()
		if err := models.SaveCatalog(allowedHome, cat); err != nil {
			t.Fatalf("SaveCatalog allowedHome: %v", err)
		}
		allowPol := models.DefaultPolicy()
		allowPol.AllowedModels = []string{"gemini-helium-*"}
		if err := models.SavePolicy(allowedHome, allowPol); err != nil {
			t.Fatalf("SavePolicy allowedHome: %v", err)
		}
		if blocked, rule := IsFlashAliasBlockedByPolicy(allowedHome); blocked || rule != "" {
			t.Errorf("IsFlashAliasBlockedByPolicy(allowed helium) = (%v, %q), want (false, \"\")", blocked, rule)
		}
	})

	t.Run("IsFlashAliasBlockedByPolicy skips inactive and interactive_only fast entries", func(t *testing.T) {
		home := t.TempDir()
		cat := models.Catalog{
			Entries: []models.CatalogEntry{
				{
					ID:               "gemini-helium-high",
					Family:           "gemini",
					Class:            "fast",
					Status:           "retired",
					MetadataResolved: true,
				},
				{
					ID:               "gemini-helium-orch",
					Family:           "gemini",
					Class:            "fast",
					Status:           "active",
					InteractiveOnly:  true,
					MetadataResolved: true,
				},
			},
		}
		if err := models.SaveCatalog(home, cat); err != nil {
			t.Fatalf("SaveCatalog: %v", err)
		}
		pol := models.DefaultPolicy()
		pol.DisabledModels = []string{"gemini-helium-*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		if blocked, rule := IsFlashAliasBlockedByPolicy(home); blocked || rule != "" {
			t.Errorf("IsFlashAliasBlockedByPolicy(inactive/interactive helium) = (%v, %q), want (false, \"\")", blocked, rule)
		}
	})
}
