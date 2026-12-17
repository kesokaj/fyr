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

	// Default (no policy): picks role-only highest-ranked active Gemini model cleanly.
	if got, err := (Options{Home: home}).resolveModel(); err != nil || got != "gemini-4-carbon-high" {
		t.Fatalf("resolveModel default = (%q, %v), want gemini-4-carbon-high nil", got, err)
	}

	// Policy role_preferences.dreamer overrides subfamily/effort cleanly.
	pol := models.DefaultPolicy()
	pol.RolePreferences = map[string]models.RolePreference{
		"dreamer": {Subfamily: "argon", Effort: "medium"},
	}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	if got, err := (Options{Home: home}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
		t.Fatalf("resolveModel with dreamer role_preferences = (%q, %v), want gemini-4-argon-medium nil", got, err)
	}

	// Policy disabled_families removes gemini and routes dreamer to allowed family.
	polDisabled := models.DefaultPolicy()
	polDisabled.DisabledFamilies = []string{"gemini"}
	if err := models.SavePolicy(home, polDisabled); err != nil {
		t.Fatalf("SavePolicy disabled: %v", err)
	}
	if got, err := (Options{Home: home}).resolveModel(); err != nil || got != "claude-sonnet-5-5-medium" {
		t.Fatalf("resolveModel with disabled gemini = (%q, %v), want claude-sonnet-5-5-medium nil", got, err)
	}

	// Corrupt models-policy.json fails closed with an error in both resolveModel and prepareAgy.
	badHome := t.TempDir()
	if err := models.SaveCatalog(badHome, cat); err != nil {
		t.Fatalf("SaveCatalog badHome: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badHome, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := (Options{Home: badHome}).resolveModel(); err == nil || got != "" {
		t.Fatalf("resolveModel with corrupt policy = (%q, %v), want non-nil error", got, err)
	}
	// Strict failover with all active families disabled fails closed with an error.
	allOffHome := t.TempDir()
	if err := models.SaveCatalog(allOffHome, cat); err != nil {
		t.Fatalf("SaveCatalog allOffHome: %v", err)
	}
	polAllOff := models.DefaultPolicy()
	polAllOff.DisabledFamilies = []string{"gemini", "anthropic"}
	polAllOff.FailoverPolicy = "strict"
	if err := models.SavePolicy(allOffHome, polAllOff); err != nil {
		t.Fatalf("SavePolicy allOff: %v", err)
	}
	if got, err := (Options{Home: allOffHome}).resolveModel(); err == nil || got != "" {
		t.Fatalf("resolveModel with strict all-disabled policy = (%q, %v), want non-nil error", got, err)
	}
}

func TestDreamPrepareAgyFailsClosedOnPolicyErrors(t *testing.T) {
	_ = fakeAgy(t, `{"proposals":[],"skills":[]}`, 0)
	cat := models.BuildCatalog(now, []models.CatalogEntry{
		{ID: "gemini-4-argon-medium", Family: "gemini", Subfamily: "argon", Tier: "flash", Effort: "medium", Status: "active"},
	}, nil, nil)

	// 1. Corrupt models-policy.json stops prepareAgy before invoking agy.
	badHome := t.TempDir()
	if err := models.SaveCatalog(badHome, cat); err != nil {
		t.Fatalf("SaveCatalog badHome: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badHome, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	rBad := &dreamRun{o: Options{Home: badHome}}
	if err := rBad.prepareAgy(); err == nil || len(rBad.argv) != 0 {
		t.Fatalf("prepareAgy with corrupt policy = (err=%v, argv=%v), want error and empty argv", err, rBad.argv)
	}

	// 2. Strict failover with all catalog families disabled stops prepareAgy.
	allOffHome := t.TempDir()
	if err := models.SaveCatalog(allOffHome, cat); err != nil {
		t.Fatalf("SaveCatalog allOffHome: %v", err)
	}
	pol := models.DefaultPolicy()
	pol.DisabledFamilies = []string{"gemini"}
	pol.FailoverPolicy = "strict"
	if err := models.SavePolicy(allOffHome, pol); err != nil {
		t.Fatalf("SavePolicy allOff: %v", err)
	}
	rOff := &dreamRun{o: Options{Home: allOffHome}}
	if err := rOff.prepareAgy(); err == nil || len(rOff.argv) != 0 {
		t.Fatalf("prepareAgy with strict disabled family = (err=%v, argv=%v), want error and empty argv", err, rOff.argv)
	}

	// 3. Corrupt models-policy.json fails closed even when models.json is absent.
	noCatBad := t.TempDir()
	if err := os.MkdirAll(filepath.Join(noCatBad, harness.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noCatBad, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	rNoCat := &dreamRun{o: Options{Home: noCatBad}}
	if err := rNoCat.prepareAgy(); err == nil || len(rNoCat.argv) != 0 {
		t.Fatalf("prepareAgy without catalog + corrupt policy = (err=%v, argv=%v), want error and empty argv", err, rNoCat.argv)
	}
}

func TestDreamResolveModelHonorsDreamerPinWithoutCatalog(t *testing.T) {
	t.Parallel()

	// 1. models.json absent, no blocklists, role_preferences.dreamer.model set -> honored.
	home := t.TempDir()
	pol := models.DefaultPolicy()
	pol.RolePreferences = map[string]models.RolePreference{
		"dreamer": {Model: "gemini-4-argon-medium"},
	}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	if got, err := (Options{Home: home}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
		t.Fatalf("resolveModel without catalog + dreamer pin = (%q, %v), want gemini-4-argon-medium nil", got, err)
	}

	// 2. models.json absent, restrictive policy WITH allowed dreamer pin -> honored.
	homeRestrictOK := t.TempDir()
	polRestrictOK := models.DefaultPolicy()
	polRestrictOK.DisabledFamilies = []string{"anthropic"}
	polRestrictOK.RolePreferences = map[string]models.RolePreference{
		"dreamer": {Model: "gemini-4-argon-medium"},
	}
	if err := models.SavePolicy(homeRestrictOK, polRestrictOK); err != nil {
		t.Fatalf("SavePolicy restrict ok: %v", err)
	}
	if got, err := (Options{Home: homeRestrictOK}).resolveModel(); err != nil || got != "gemini-4-argon-medium" {
		t.Fatalf("resolveModel without catalog + restrictive policy + allowed pin = (%q, %v), want gemini-4-argon-medium nil", got, err)
	}

	// 3. models.json absent, restrictive policy WITHOUT dreamer pin -> still fails closed.
	homeRestrictNoPin := t.TempDir()
	polRestrictNoPin := models.DefaultPolicy()
	polRestrictNoPin.DisabledFamilies = []string{"anthropic"}
	if err := models.SavePolicy(homeRestrictNoPin, polRestrictNoPin); err != nil {
		t.Fatalf("SavePolicy restrict no pin: %v", err)
	}
	if got, err := (Options{Home: homeRestrictNoPin}).resolveModel(); err == nil || got != "" {
		t.Fatalf("resolveModel without catalog + restrictive policy without pin = (%q, %v), want error", got, err)
	}

	// 4. models.json absent, no policy -> returns "", nil (unchanged default).
	emptyHome := t.TempDir()
	if got, err := (Options{Home: emptyHome}).resolveModel(); err != nil || got != "" {
		t.Fatalf("resolveModel without catalog or policy = (%q, %v), want empty nil", got, err)
	}

	// 5. Must-fail: validateDreamModel rejects unsafe runes, bare tier aliases, and blocked models.
	polBlocked := models.DefaultPolicy()
	polBlocked.DisabledModels = []string{"gemini-4-argon-*"}
	for _, bad := range []string{"gemini-4-argon-medium", "flash", "gemini-4-argon\x00", "bad model id!"} {
		if got, err := validateDreamModel(polBlocked, bad, "policy role_preferences.dreamer.model"); err == nil || got != "" {
			t.Errorf("validateDreamModel(%q) = (%q, %v), want error", bad, got, err)
		}
	}
}
