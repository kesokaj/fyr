package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestProcessModelRoutingNeutralDefaultAndPolicy(t *testing.T) {
	t.Parallel()

	// 1. Default without catalog or policy must not hardcode Anthropic assumptions.
	emptyHome := t.TempDir()
	md := RenderProcessTelemetryMarkdownWithCatalog(emptyHome, ModelsCatalogFile{}, false, "conv-1", "BUILD", nil, nil)
	if strings.Contains(md, "Anthropic (Opus/pro") || strings.Contains(md, "Builder -> Gemini") {
		t.Fatalf("default policy still hardcodes legacy Anthropic/Gemini assumption:\n%s", md)
	}
	if !strings.Contains(md, "diversity_mode=cross_family") || !strings.Contains(md, "disabled_families=none") {
		t.Fatalf("default policy missing neutral diversity/disabled summary:\n%s", md)
	}

	// 2. Active models-policy.json reports diversity_mode and disabled_families (both without and with picks).
	polHome := t.TempDir()
	pol := models.DefaultPolicy()
	pol.DiversityMode = "cross_subfamily"
	pol.DisabledFamilies = []string{"anthropic"}
	if err := models.SavePolicy(polHome, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	mdNoCat := RenderProcessTelemetryMarkdownWithCatalog(polHome, ModelsCatalogFile{}, false, "conv-2", "BUILD", nil, nil)
	for _, want := range []string{"diversity_mode=cross_subfamily", "disabled_families=anthropic"} {
		if !strings.Contains(mdNoCat, want) {
			t.Errorf("policy without catalog missing %q:\n%s", want, mdNoCat)
		}
	}

	cat := ModelsCatalogFile{
		UpdatedAt: "2026-12-05T00:00:00Z",
		Picks: map[string]ModelRoutingPick{
			"builder:pro": {Model: "gemini-4-carbon-high"},
			"judge:pro":   {Model: "gemini-4-argon-high"},
		},
	}
	mdWithCat := RenderProcessTelemetryMarkdownWithCatalog(polHome, cat, true, "conv-3", "BUILD", nil, nil)
	for _, want := range []string{"gemini-4-carbon-high", "gemini-4-argon-high", "diversity_mode=cross_subfamily", "disabled_families=anthropic"} {
		if !strings.Contains(mdWithCat, want) {
			t.Errorf("policy with catalog missing %q:\n%s", want, mdWithCat)
		}
	}

	// 3. Invalid models-policy.json fails safely without crashing render.
	badHome := t.TempDir()
	stateDir := filepath.Join(badHome, harness.StateDir)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "models-policy.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	mdBad := RenderProcessTelemetryMarkdownWithCatalog(badHome, ModelsCatalogFile{}, false, "conv-4", "BUILD", nil, nil)
	if !strings.Contains(mdBad, "## Model Routing") || strings.Contains(mdBad, "Anthropic (Opus/pro") {
		t.Fatalf("corrupt policy telemetry render unexpected:\n%s", mdBad)
	}
}
