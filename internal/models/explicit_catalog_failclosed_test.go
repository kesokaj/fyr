package models

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitModelAndPanelLoadCatalogFailClosed(t *testing.T) {
	t.Parallel()

	for _, withPolicy := range []bool{false, true} {
		polName := "policy_absent"
		if withPolicy {
			polName = "policy_present"
		}
		t.Run(polName, func(t *testing.T) {
			t.Parallel()
			t.Run("corrupt_json", func(t *testing.T) {
				t.Parallel()
				home := setupExplicitCatalogTestHome(t, withPolicy, "corrupt")
				assertExplicitCatalogFailClosed(t, home, true)
			})
			t.Run("symlink_catalog", func(t *testing.T) {
				t.Parallel()
				home := setupExplicitCatalogTestHome(t, withPolicy, "symlink")
				assertExplicitCatalogFailClosed(t, home, false)
			})
			t.Run("missing_catalog", func(t *testing.T) {
				t.Parallel()
				home := setupExplicitCatalogTestHome(t, withPolicy, "missing")
				assertExplicitMissingCatalogAllowed(t, home)
			})
		})
	}
}

func setupExplicitCatalogTestHome(t *testing.T, withPolicy bool, mode string) string {
	t.Helper()
	home := t.TempDir()
	if withPolicy {
		pol := DefaultPolicy()
		pol.DisabledModels = []string{"gemini-3*"}
		if err := SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
	}
	catPath := CatalogPath(home)
	switch mode {
	case "missing":
		return home
	case "corrupt":
		if err := os.MkdirAll(filepath.Dir(catPath), 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(catPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("WriteFile corrupt catalog: %v", err)
		}
	case "symlink":
		if err := os.MkdirAll(filepath.Dir(catPath), 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		target := filepath.Join(t.TempDir(), "real-models.json")
		if err := os.WriteFile(target, []byte(`{"entries":[]}`), 0o600); err != nil {
			t.Fatalf("WriteFile symlink target: %v", err)
		}
		if err := os.Symlink(target, catPath); err != nil {
			t.Fatalf("Symlink catalog: %v", err)
		}
	default:
		t.Fatalf("unknown catalog test mode %q", mode)
	}
	return home
}

func assertExplicitCatalogFailClosed(t *testing.T, home string, wantSyntaxErr bool) {
	t.Helper()
	ctx := context.Background()

	gotModel, _, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{
		Home:          home,
		Role:          "builder",
		ExplicitModel: "gemini-4-neon-high",
	})
	checkWrappedLoadCatalogErr(t, "ResolveRoleModelWithOptions", gotModel, err, wantSyntaxErr)

	gotPanel, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
		Home: home,
		Role: "judge",
	}, 2, []string{"gemini-4-neon-high", "gemini-4-hydrogen-high"})
	checkWrappedLoadCatalogErr(t, "ResolveRolePanelWithOptions", gotPanel, err, wantSyntaxErr)
}

func checkWrappedLoadCatalogErr(t *testing.T, label string, got any, err error, wantSyntaxErr bool) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: got (%+v, nil), want wrapped load catalog error", label, got)
		return
	}
	if !strings.Contains(err.Error(), "load catalog:") {
		t.Errorf("%s: err = %q, want substring %q", label, err.Error(), "load catalog:")
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("%s: err = %q is not wrapped (errors.Unwrap == nil)", label, err.Error())
	}
	if wantSyntaxErr {
		var synErr *json.SyntaxError
		if !errors.As(err, &synErr) {
			t.Errorf("%s: err = %q does not wrap *json.SyntaxError", label, err.Error())
		}
		return
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("%s: err = %q, want substring %q", label, err.Error(), "not a regular file")
	}
}

func assertExplicitMissingCatalogAllowed(t *testing.T, home string) {
	t.Helper()
	ctx := context.Background()

	model, _, err := ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{
		Home:          home,
		Role:          "builder",
		ExplicitModel: "gemini-4-neon-high",
	})
	if err != nil || model != "gemini-4-neon-high" {
		t.Fatalf("ResolveRoleModelWithOptions(missing catalog) = (%q, %v), want (%q, nil)", model, err, "gemini-4-neon-high")
	}

	panel, err := ResolveRolePanelWithOptions(ctx, ResolveRoleOptions{
		Home: home,
		Role: "judge",
	}, 2, []string{"gemini-4-neon-high", "gemini-4-hydrogen-high"})
	if err != nil {
		t.Fatalf("ResolveRolePanelWithOptions(missing catalog) err = %v, want nil", err)
	}
	if len(panel.Seats) != 2 || panel.Seats[0].Pick.Model != "gemini-4-neon-high" || panel.Seats[1].Pick.Model != "gemini-4-hydrogen-high" {
		t.Fatalf("ResolveRolePanelWithOptions(missing catalog) seats = %+v, want [gemini-4-neon-high, gemini-4-hydrogen-high]", panel.Seats)
	}
}
