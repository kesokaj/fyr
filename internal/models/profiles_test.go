package models

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelClassification22Lineup(t *testing.T) {
	t.Parallel()
	lines := []string{
		"gemini-4-neon-high\tGemini 4 Neon (High)",
		"gemini-5-nova-medium\tGemini 5 Nova (Medium)",
		"gemini-4-carbon-high\tGemini 4 Carbon (High)",
		"gemini-4-carbon-medium\tGemini 4 Carbon (Medium)",
		"gemini-4-carbon-low\tGemini 4 Carbon (Low)",
		"gemini-4-argon-high\tGemini 4 Argon (High)",
		"gemini-4-hydrogen-xhigh\tGemini 4 Hydrogen (XHigh)",
		"gemini-4-hydrogen-medium\tGemini 4 Hydrogen (Medium)",
		"gemini-pro-orchestrator\tOrchestrator (Carbon)",
		"gemini-pro-orchestrator-neon\tOrchestrator (Neon)",
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)",
		"gemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)",
		"gemini-2.5-flash-lite-low\tGemini 2.5 Flash Lite (Low)",
		"claude-opus-5-5-xhigh\tClaude Opus 5.5 (XHigh)",
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)",
		"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)",
		"claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)",
		"claude-haiku-4-5-low\tClaude Haiku 4.5 (Low)",
		"gpt-oss-120b-medium\tGPT-OSS 120B (Medium, Retiring 2026-11-18)",
	}
	entries := ParseModelsOutput(strings.Join(lines, "\n") + "\n")
	if len(entries) != len(lines) {
		t.Fatalf("parsed %d entries, want %d", len(entries), len(lines))
	}
	byID := map[string]CatalogEntry{}
	for i := range entries {
		ApplyModelProfile(&entries[i])
		entries[i].Status = "active"
		byID[entries[i].ID] = entries[i]
	}

	checks := []struct {
		id          string
		family      string
		subfamily   string
		tier        string
		effort      string
		interactive bool
		retiring    bool
	}{
		{"gemini-4-neon-high", "gemini", "neon", "pro", "high", false, false},
		{"gemini-5-nova-medium", "gemini", "nova", "unknown", "medium", false, false},
		{"gemini-4-hydrogen-xhigh", "gemini", "hydrogen", "flash", "xhigh", false, false},
		{"gemini-4-hydrogen-medium", "gemini", "hydrogen", "flash", "medium", false, false},
		{"gemini-4-argon-high", "gemini", "argon", "pro", "high", false, false},
		{"gemini-4-carbon-high", "gemini", "carbon", "pro", "high", false, false},
		{"gemini-pro-orchestrator", "gemini", "orchestrator", "pro", "orchestrator", true, false},
		{"gemini-pro-orchestrator-neon", "gemini", "orchestrator", "pro", "orchestrator", true, false},
		{"gemini-3.8-flash-medium", "gemini", "flash", "flash", "medium", false, false},
		{"gemini-2.5-flash-lite-low", "gemini", "flash-lite", "light", "low", false, false},
		{"claude-opus-5-5-xhigh", "anthropic", "opus", "pro", "xhigh", false, false},
		{"claude-sonnet-5-5-medium", "anthropic", "sonnet", "flash", "medium", false, false},
		{"claude-haiku-4-5-low", "anthropic", "haiku", "light", "low", false, false},
		{"gpt-oss-120b-medium", "other", "gpt-oss", "flash", "medium", false, true},
	}
	for _, c := range checks {
		got, ok := byID[c.id]
		if !ok {
			t.Fatalf("missing model %s", c.id)
		}
		if got.Family != c.family || got.Subfamily != c.subfamily || got.Tier != c.tier || got.Effort != c.effort || got.InteractiveOnly != c.interactive || (got.RetiringOn != "") != c.retiring {
			t.Errorf("%s: got (fam=%s sub=%s tier=%s eff=%s inter=%v ret=%q), want (fam=%s sub=%s tier=%s eff=%s inter=%v ret=%v)",
				c.id, got.Family, got.Subfamily, got.Tier, got.Effort, got.InteractiveOnly, got.RetiringOn,
				c.family, c.subfamily, c.tier, c.effort, c.interactive, c.retiring)
		}
	}

	builderPick, err := PickFromEntries(entries, nil, "builder", "flash")
	if err != nil || !strings.HasPrefix(builderPick.Model, "gemini-") {
		t.Errorf("builder (legacy flash tier ignored) = %+v (err=%v), want Gemini model", builderPick, err)
	}
	mechPick, err := PickFromEntries(entries, nil, "mechanical", "light")
	if err != nil || strings.HasSuffix(mechPick.Model, "-xhigh") || strings.Contains(mechPick.Model, "orchestrator") {
		t.Errorf("mechanical = %+v (err=%v), want non-xhigh non-orchestrator model", mechPick, err)
	}
	for _, role := range StandardRoles {
		p, err := PickFromEntries(entries, nil, role, "")
		if err != nil {
			t.Fatalf("pick(%s): %v", role, err)
		}
		if strings.Contains(p.Model, "orchestrator") || strings.Contains(p.Model, "gpt-oss") {
			t.Errorf("pick(%s) chose forbidden model %q", role, p.Model)
		}
	}
}

func TestChangelogEnrichment(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-carbon-medium", Family: "gemini", Tier: "pro", Status: "active"},
		{ID: "gemini-4-neon-high", Family: "gemini", Tier: "pro", Status: "active", Evidence: ModelEvidence{WorkRuns: 3}},
		{ID: "gemini-pro-orchestrator", Family: "gemini", Tier: "pro", Status: "active"},
		{ID: "gpt-oss-120b-medium", Family: "other", Tier: "flash", Status: "active"},
		{ID: "custom-bare-v1", Family: "other", Tier: "pro", Status: "active"},
		{ID: "custom-retire-v1", Family: "other", Tier: "pro", Status: "active", Evidence: ModelEvidence{WorkRuns: 1}},
		{ID: "custom-deprecate-v1", Family: "other", Tier: "pro", Status: "active", Evidence: ModelEvidence{WorkRuns: 1}},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	applyChangelogText(
		"2026-11-01 Notice: gpt-oss-120b retiring on 2026-11-18\n"+
			"2026-11-02 Release: Gemini 4 Carbon excels at deep coding.\n"+
			"2026-11-03 Release: Gemini 4 Neon adds fast reasoning.\n"+
			"2026-11-01 Notice: custom-retire-v1 retiring on 2026-11-25\n"+
			"2026-11-01 Notice: custom-deprecate-v1 deprecated in favor of v2",
		entries,
	)
	if entries[0].ChangelogNote == "" || entries[1].ChangelogNote == "" {
		t.Errorf("expected ChangelogNote on carbon and neon entries: %+v / %+v", entries[0], entries[1])
	}
	if entries[3].RetiringOn != "2026-11-18" {
		t.Errorf("gpt-oss RetiringOn = %q, want 2026-11-18", entries[3].RetiringOn)
	}
	if entries[5].RetiringOn != "2026-11-25" {
		t.Errorf("custom-retire-v1 RetiringOn = %q, want 2026-11-25", entries[5].RetiringOn)
	}
	if entries[6].RetiringOn != "" || entries[6].ChangelogNote == "" {
		t.Errorf("non-dated deprecation falsely populated RetiringOn or dropped note: %+v", entries[6])
	}
	if entries[2].RetiringOn != "" || entries[4].RetiringOn != "" || entries[4].ChangelogNote != "" {
		t.Errorf("bare model IDs falsely matched unrelated changelog line: orch=%+v bare=%+v", entries[2], entries[4])
	}
}

func TestChangelogContextWindowPrecedence(t *testing.T) {
	t.Parallel()
	entries := []CatalogEntry{
		{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Status: "active"},
		{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High, 500K context)", Family: "anthropic", Tier: "pro", Status: "active"},
	}
	for i := range entries {
		ApplyModelProfile(&entries[i])
	}
	// Newest changelog entries appear first; older lines below must NOT overwrite newer ContextWindow,
	// and DisplayName context hints must never be overwritten by changelog lines.
	applyChangelogText(
		"2026-11-20: Gemini 4 Carbon upgraded to 2M context window.\n"+
			"2026-10-01: Gemini 4 Carbon launched with 500K context window.\n"+
			"2026-11-15: Claude Opus 5.5 supports 200K context window.\n",
		entries,
	)
	if entries[0].ContextWindow != 2_000_000 {
		t.Errorf("older changelog line overwrote newer ContextWindow: got %d, want 2000000", entries[0].ContextWindow)
	}
	if entries[1].ContextWindow != 500_000 {
		t.Errorf("changelog line overwrote DisplayName ContextWindow hint: got %d, want 500000", entries[1].ContextWindow)
	}
}

func TestResolveScopeRole(t *testing.T) {
	t.Parallel()
	docsRole, _ := ResolveScopeRole([]string{"README.md", "SDD.md"}, "clarify section")
	if docsRole != "mechanical" {
		t.Errorf("docs scope = %s, want mechanical", docsRole)
	}
	secRole, _ := ResolveScopeRole([]string{"internal/search/hook.go"}, "update guard")
	if secRole != "builder" {
		t.Errorf("hook scope = %s, want builder", secRole)
	}
	archRole, _ := ResolveScopeRole([]string{"cmd/fyr/a.go"}, "architecture refactor")
	if archRole != "builder" {
		t.Errorf("architecture scope = %s, want builder", archRole)
	}
	smallRole, _ := ResolveScopeRole([]string{"cmd/fyr/a.go", "cmd/fyr/b.go"}, "add flag")
	if smallRole != "builder" {
		t.Errorf("small code scope = %s, want builder", smallRole)
	}
}

func TestUnknownModelFallback(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id        string
		disp      string
		wantFam   string
		wantSpeed string
	}{
		{"gemini-lithium-high", "Gemini Lithium (High)", "gemini", "balanced"},
		{"gemini-lithium-low", "Gemini Lithium (Low)", "gemini", "fast"},
		{"acme-future-xhigh", "Acme Future (XHigh)", "other", "balanced"},
		{"gemini-5-nova-medium", "Gemini 5 Nova (Medium)", "gemini", "balanced"},
		// Arbitrary substrings containing element or tier names must NOT false-match.
		{"gemini-neonic-high", "Gemini Neonic (High)", "gemini", "balanced"},
		{"gemini-superhelium-medium", "Gemini Superhelium (Medium)", "gemini", "balanced"},
		{"gemini-carbonated-high", "Gemini Carbonated (High)", "gemini", "balanced"},
		{"gemini-prototype-high", "Gemini Prototype (High)", "gemini", "balanced"},
	}
	for _, tc := range cases {
		e := CatalogEntry{ID: tc.id, DisplayName: tc.disp}
		ApplyModelProfile(&e)
		if e.Family != tc.wantFam {
			t.Errorf("%s: Family = %q, want %q", tc.id, e.Family, tc.wantFam)
		}
		if e.Tier != "unknown" {
			t.Errorf("%s: Tier = %q, want unknown", tc.id, e.Tier)
		}
		if e.Speed != tc.wantSpeed || e.Speed == "deep" {
			t.Errorf("%s: Speed = %q, want %q (never deep)", tc.id, e.Speed, tc.wantSpeed)
		}
		if len(e.BestFor) != 0 {
			t.Errorf("%s: BestFor = %v, want empty", tc.id, e.BestFor)
		}
		if len(e.AvoidFor) != 0 {
			t.Errorf("%s: AvoidFor = %v, want empty (never [mechanical])", tc.id, e.AvoidFor)
		}
		if !strings.Contains(e.Summary, "(unclassified)") {
			t.Errorf("%s: Summary = %q, want (unclassified)", tc.id, e.Summary)
		}
	}
}

func TestCuratedDefaults(t *testing.T) {
	t.Parallel()
	profileCases := []struct {
		id          string
		disp        string
		wantTier    string
		wantSpeed   string
		wantCtx     int64
		forbidAvoid string
	}{
		{"gemini-helium-high", "Gemini Helium (High)", "flash", "fast", 512000, "mechanical"},
		{"gemini-helium-low", "Gemini Helium (Low)", "flash", "fast", 512000, "mechanical"},
		{"gemini-4-hydrogen-low", "Gemini 4 Hydrogen (Low)", "flash", "fast", 1000000, "mechanical"},
		{"gemini-4-hydrogen-xhigh", "Gemini 4 Hydrogen (XHigh)", "flash", "balanced", 1000000, "mechanical"},
		{"gemini-4-neon-high", "Gemini 4 Neon (High)", "pro", "deep", 512000, ""},
		{"gemini-4-carbon-high", "Gemini 4 Carbon (High)", "pro", "deep", 1000000, ""},
		{"gemini-4-argon-high", "Gemini 4 Argon (High)", "pro", "deep", 1000000, ""},
	}
	for _, tc := range profileCases {
		e := CatalogEntry{ID: tc.id, DisplayName: tc.disp}
		ApplyModelProfile(&e)
		if e.Tier != tc.wantTier {
			t.Errorf("%s: Tier = %q, want %q", tc.id, e.Tier, tc.wantTier)
		}
		if e.Speed != tc.wantSpeed {
			t.Errorf("%s: Speed = %q, want %q", tc.id, e.Speed, tc.wantSpeed)
		}
		if e.ContextWindow != tc.wantCtx {
			t.Errorf("%s: ContextWindow = %d, want %d", tc.id, e.ContextWindow, tc.wantCtx)
		}
		if tc.forbidAvoid != "" {
			for _, a := range e.AvoidFor {
				if a == tc.forbidAvoid {
					t.Errorf("%s: AvoidFor = %v must not contain %q", tc.id, e.AvoidFor, tc.forbidAvoid)
				}
			}
		}
	}

	// CuratedModelDefault must-pass and must-fail cases.
	if d, ok := CuratedModelDefault("gemini-helium-high", "helium"); !ok || d.Tier != "flash" || d.ContextWindow != 512000 || d.Generation != 4 {
		t.Errorf("CuratedModelDefault(helium) = (%+v, %v), want flash/512000/gen4", d, ok)
	}
	if d, ok := CuratedModelDefault("gemini-4-neon-high", ""); !ok || d.Tier != "pro" || d.ContextWindow != 512000 || d.Generation != 4 {
		t.Errorf("CuratedModelDefault(neon) = (%+v, %v), want pro/512000/gen4", d, ok)
	}
	if d, ok := CuratedModelDefault("gemini-4-hydrogen-low", "hydrogen"); !ok || d.Tier != "flash" || d.ContextWindow != 0 || d.Generation != 4 {
		t.Errorf("CuratedModelDefault(hydrogen) = (%+v, %v), want flash/0/gen4", d, ok)
	}
	for _, neg := range [][2]string{
		{"gemini-pro-orchestrator-neon", "orchestrator"},
		{"gemini-pro-orchestrator-neon", ""},
		{"acme-neon-high", "neon"},
		{"gemini-neonic-high", "neonic"},
		{"gemini-lithium-high", "lithium"},
	} {
		if d, ok := CuratedModelDefault(neg[0], neg[1]); ok {
			t.Errorf("CuratedModelDefault(%q, %q) = (%+v, true), want false", neg[0], neg[1], d)
		}
	}

	for _, sub := range []string{"helium", "hydrogen", "neon", "carbon", "argon"} {
		if !IsCuratedGen4Subfamily(sub) {
			t.Errorf("IsCuratedGen4Subfamily(%q) = false, want true", sub)
		}
	}
	for _, sub := range []string{"nova", "lithium", "flash", "orchestrator", ""} {
		if IsCuratedGen4Subfamily(sub) {
			t.Errorf("IsCuratedGen4Subfamily(%q) = true, want false", sub)
		}
	}

	// Lossless profile application when metadata is already resolved.
	priorVal := 0.81
	resolved := CatalogEntry{
		ID:               "gemini-helium-high",
		DisplayName:      "Gemini Helium (High, Retiring 2027-01-15)",
		Class:            "frontier",
		Tier:             "pro",
		Speed:            "deep",
		BestFor:          []string{"custom-role"},
		AvoidFor:         []string{"custom-avoid"},
		Summary:          "Operator override summary",
		ContextWindow:    256000,
		ExternalPrior:    &priorVal,
		MetadataResolved: true,
	}
	ApplyModelProfile(&resolved)
	if resolved.Family != "gemini" || resolved.Subfamily != "helium" || resolved.Effort != "high" || resolved.Mode != "standard" || resolved.RetiringOn != "2027-01-15" {
		t.Errorf("structural fields not normalized on resolved entry: %+v", resolved)
	}
	if resolved.Class != "frontier" || resolved.Tier != "pro" || resolved.Speed != "deep" || resolved.ContextWindow != 256000 || resolved.Summary != "Operator override summary" ||
		len(resolved.BestFor) != 1 || resolved.BestFor[0] != "custom-role" || len(resolved.AvoidFor) != 1 || resolved.AvoidFor[0] != "custom-avoid" ||
		resolved.ExternalPrior == nil || *resolved.ExternalPrior != 0.81 {
		t.Errorf("ApplyModelProfile(MetadataResolved=true) clobbered resolved metadata: %+v", resolved)
	}
}

func TestCanonicalClassAndZeroStaticAvoidFor(t *testing.T) {
	t.Parallel()
	// NormalizeModelClass must-pass & fallback cases.
	for _, tc := range []struct {
		class, tier, want string
	}{
		{"frontier", "", "frontier"},
		{"pro", "", "frontier"},
		{"fast", "", "fast"},
		{"flash", "", "fast"},
		{"light", "", "light"},
		{"unknown", "", "unknown"},
		{"", "pro", "frontier"},
		{"", "flash", "fast"},
		{"", "light", "light"},
		{"", "unknown", "unknown"},
		{"", "", "unknown"},
		{"bogus", "flash", "fast"},
		{"bogus", "bogus", "unknown"},
		{"unknown", "pro", "unknown"},
	} {
		if got := NormalizeModelClass(tc.class, tc.tier); got != tc.want {
			t.Errorf("NormalizeModelClass(%q, %q) = %q, want %q", tc.class, tc.tier, got, tc.want)
		}
	}

	// TierForClass compat mirror.
	for _, tc := range []struct {
		class, want string
	}{
		{"frontier", "pro"},
		{"fast", "flash"},
		{"light", "light"},
		{"unknown", "unknown"},
		{"pro", "pro"},
		{"flash", "flash"},
		{"", "unknown"},
		{"bogus", "unknown"},
	} {
		if got := TierForClass(tc.class); got != tc.want {
			t.Errorf("TierForClass(%q) = %q, want %q", tc.class, got, tc.want)
		}
	}

	// CuratedDefault exposes canonical Class alongside compat Tier.
	for id, wantClass := range map[string]string{
		"gemini-helium-high":    "fast",
		"gemini-4-hydrogen-low": "fast",
		"gemini-4-neon-high":    "frontier",
		"gemini-4-carbon-high":  "frontier",
		"gemini-4-argon-high":   "frontier",
	} {
		d, ok := CuratedModelDefault(id, "")
		if !ok || d.Class != wantClass || d.Tier != TierForClass(wantClass) {
			t.Errorf("CuratedModelDefault(%q) = (%+v, %v), want Class=%q Tier=%q", id, d, ok, wantClass, TierForClass(wantClass))
		}
	}

	// ADR-008: zero static avoid_for on Gemini fast/light models (helium, hydrogen, flash, flash-lite).
	for _, id := range []string{
		"gemini-helium-high",
		"gemini-4-hydrogen-medium",
		"gemini-3.8-flash-high",
		"gemini-2.5-flash-lite-low",
	} {
		e := CatalogEntry{ID: id}
		ApplyModelProfile(&e)
		if e.AvoidFor != nil {
			t.Errorf("%s: AvoidFor = %v, want nil per ADR-008", id, e.AvoidFor)
		}
		if len(e.BestFor) != 2 || e.BestFor[0] != "mechanical" || e.BestFor[1] != "builder" {
			t.Errorf("%s: BestFor = %v, want [mechanical builder]", id, e.BestFor)
		}
		if e.Class != "fast" && e.Class != "light" {
			t.Errorf("%s: Class = %q, want fast or light", id, e.Class)
		}
	}

	// Explicit frontier models keep AvoidFor=["mechanical"], unknown keeps nil, orchestrator keeps headless exclusions.
	neon := CatalogEntry{ID: "gemini-4-neon-high"}
	ApplyModelProfile(&neon)
	if neon.Class != "frontier" || neon.Tier != "pro" || len(neon.AvoidFor) != 1 || neon.AvoidFor[0] != "mechanical" {
		t.Errorf("gemini-4-neon-high: got class=%q tier=%q avoid=%v", neon.Class, neon.Tier, neon.AvoidFor)
	}
	lithium := CatalogEntry{ID: "gemini-lithium-high"}
	ApplyModelProfile(&lithium)
	if lithium.Class != "unknown" || lithium.Tier != "unknown" || lithium.AvoidFor != nil || lithium.BestFor != nil {
		t.Errorf("gemini-lithium-high: got class=%q tier=%q best=%v avoid=%v", lithium.Class, lithium.Tier, lithium.BestFor, lithium.AvoidFor)
	}
	orch := CatalogEntry{ID: "gemini-pro-orchestrator"}
	ApplyModelProfile(&orch)
	if !orch.InteractiveOnly || len(orch.AvoidFor) == 0 {
		t.Errorf("orchestrator lost headless avoid_for: %+v", orch)
	}
}

func TestEnrichCatalogChangelogRespectsOverrides(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	writeMockAgy := func(t *testing.T, changelog string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "agy")
		script := "#!/bin/sh\nif [ \"$1\" = \"changelog\" ]; then\n  cat <<'EOF'\n" + changelog + "\nEOF\n  exit 0\nfi\nexit 0\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	changelog := strings.Join([]string{
		"2026-12-20: Gemini 4 Neon now supports a 1M context window.",
		"2026-12-20: Gemini 4 Carbon now supports a 2M context window.",
		"2026-12-20: Gemini 4 Argon now supports a 2M context window.",
	}, "\n")
	agyPath := writeMockAgy(t, changelog)

	t.Run("Layer 1 overrides survive changelog context hints while non-overridden entries enrich", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		ovPath := OverridesPath(home)
		if err := os.MkdirAll(filepath.Dir(ovPath), 0o700); err != nil {
			t.Fatal(err)
		}
		ovBody := `{"models":{"gemini-4-neon-high":{"context_window":777000},"gemini-4-carbon":{"context_window":654000}}}` + "\n"
		if err := os.WriteFile(ovPath, []byte(ovBody), 0o600); err != nil {
			t.Fatal(err)
		}

		entries := []CatalogEntry{
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Status: "active"},
			{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Status: "active"},
			{ID: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon (High)", Status: "active"},
		}
		ov, ok, err := LoadOverrides(home)
		if err != nil || !ok {
			t.Fatalf("LoadOverrides: ok=%v err=%v", ok, err)
		}
		EnrichCatalogMetadata(entries, &ov, nil)
		cat := Catalog{Entries: entries}

		got := EnrichCatalogChangelog(ctx, home, agyPath, cat)
		byID := map[string]CatalogEntry{}
		for _, e := range got.Entries {
			byID[e.ID] = e
		}
		if byID["gemini-4-neon-high"].ContextWindow != 777000 {
			t.Errorf("exact override ContextWindow clobbered: got %d, want 777000", byID["gemini-4-neon-high"].ContextWindow)
		}
		if byID["gemini-4-neon-high"].ChangelogNote == "" {
			t.Errorf("expected ChangelogNote to still populate on overridden neon entry")
		}
		if byID["gemini-4-carbon-high"].ContextWindow != 654000 {
			t.Errorf("stem override ContextWindow clobbered: got %d, want 654000", byID["gemini-4-carbon-high"].ContextWindow)
		}
		if byID["gemini-4-argon-high"].ContextWindow != 2_000_000 {
			t.Errorf("non-overridden argon ContextWindow = %d, want 2000000", byID["gemini-4-argon-high"].ContextWindow)
		}

		// Persisted models.json must also preserve Layer 1 overrides.
		loaded, ok, err := LoadCatalog(home)
		if err != nil || !ok {
			t.Fatalf("LoadCatalog: ok=%v err=%v", ok, err)
		}
		for _, e := range loaded.Entries {
			if e.ID == "gemini-4-neon-high" && e.ContextWindow != 777000 {
				t.Errorf("persisted neon ContextWindow = %d, want 777000", e.ContextWindow)
			}
			if e.ID == "gemini-4-carbon-high" && e.ContextWindow != 654000 {
				t.Errorf("persisted carbon ContextWindow = %d, want 654000", e.ContextWindow)
			}
		}
	})

	t.Run("invalid models-overrides.json fails closed without mutating or saving catalog", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			body string
			perm os.FileMode
		}{
			{"corrupt json", `{"models": broken`, 0o600},
			{"insecure permissions 0644", `{"models":{"gemini-4-neon-high":{"context_window":777000}}}`, 0o644},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				ovPath := OverridesPath(home)
				if err := os.MkdirAll(filepath.Dir(ovPath), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(ovPath, []byte(tc.body), tc.perm); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(ovPath, tc.perm); err != nil {
					t.Fatal(err)
				}
				cat := Catalog{
					Entries: []CatalogEntry{
						{ID: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon (High)", Status: "active", ContextWindow: 1_000_000},
					},
				}
				got := EnrichCatalogChangelog(ctx, home, agyPath, cat)
				if got.Entries[0].ContextWindow != 1_000_000 || got.Entries[0].ChangelogNote != "" {
					t.Errorf("fail-closed violated: entry mutated to %+v", got.Entries[0])
				}
				if _, err := os.Stat(CatalogPath(home)); !os.IsNotExist(err) {
					t.Errorf("fail-closed violated: models.json should not be saved, stat err=%v", err)
				}
			})
		}
	})
}

func TestParseModelTierElementGatingAndOrchestratorPrecedence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id, disp  string
		wantFam   string
		wantTier  string
		wantClass string
		wantSrc   string
	}{
		{"acme-neon-high", "Acme Neon (High)", "other", "unknown", "unknown", "unknown"},
		{"acme-helium-high", "Acme Helium (High)", "other", "unknown", "unknown", "unknown"},
		{"acme-hydrogen-medium", "Acme Hydrogen (Medium)", "other", "unknown", "unknown", "unknown"},
		{"acme-carbon-high", "Acme Carbon (High)", "other", "unknown", "unknown", "unknown"},
		{"acme-argon-high", "Acme Argon (High)", "other", "unknown", "unknown", "unknown"},
		{"acme-pro-high", "Acme Pro (High)", "other", "pro", "frontier", "curated"},
		{"gemini-pro-orchestrator-helium", "Orchestrator (Helium)", "gemini", "pro", "frontier", "curated"},
		{"gemini-pro-orchestrator-hydrogen", "Orchestrator (Hydrogen)", "gemini", "pro", "frontier", "curated"},
		{"gemini-4-neon-high", "Gemini 4 Neon (High)", "gemini", "pro", "frontier", "curated"},
		{"gemini-helium-high", "Gemini Helium (High)", "gemini", "flash", "fast", "curated"},
	}
	for _, tc := range cases {
		fam, tier, _ := ClassifyModel(tc.id, tc.disp)
		if fam != tc.wantFam || tier != tc.wantTier {
			t.Errorf("ClassifyModel(%q) = (fam=%q tier=%q), want (%q, %q)", tc.id, fam, tier, tc.wantFam, tc.wantTier)
		}
		entries := []CatalogEntry{{ID: tc.id, DisplayName: tc.disp, Status: "active"}}
		EnrichCatalogMetadata(entries, nil, nil)
		if entries[0].Class != tc.wantClass || entries[0].Tier != tc.wantTier || entries[0].MetadataSource != tc.wantSrc {
			t.Errorf("EnrichCatalogMetadata(%q) = (class=%q tier=%q src=%q), want (%q, %q, %q)",
				tc.id, entries[0].Class, entries[0].Tier, entries[0].MetadataSource, tc.wantClass, tc.wantTier, tc.wantSrc)
		}
	}
}
