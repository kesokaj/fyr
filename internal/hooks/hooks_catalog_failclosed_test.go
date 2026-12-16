package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/models"
)

type catalogFixtureMode string

const (
	catalogMissing catalogFixtureMode = "missing"
	catalogCorrupt catalogFixtureMode = "corrupt"
	catalogSymlink catalogFixtureMode = "symlink"
)

func TestHooksLoadCatalogFailClosedParity(t *testing.T) {
	t.Parallel()
	t.Run("evaluatePreInvocationModelPolicy", testPreInvocationCatalogFailClosed)
	t.Run("checkSwarmModelPolicy", testSwarmCatalogFailClosed)
	t.Run("evaluateSubagentConcreteModel", testSubagentCatalogFailClosed)
}

func setupCatalogFixtureHome(t *testing.T, withPolicy bool, mode catalogFixtureMode) string {
	t.Helper()
	home := t.TempDir()
	catPath := models.CatalogPath(home)
	if err := os.MkdirAll(filepath.Dir(catPath), 0o700); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if withPolicy {
		pol := models.DefaultPolicy()
		pol.AllowedModels = []string{"gemini-2.5-pro"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
	}
	switch mode {
	case catalogMissing:
		// Leave models.json absent.
	case catalogCorrupt:
		if err := os.WriteFile(catPath, []byte("{corrupt-json"), 0o600); err != nil {
			t.Fatalf("write corrupt catalog: %v", err)
		}
	case catalogSymlink:
		target := filepath.Join(t.TempDir(), "real-models.json")
		if err := os.WriteFile(target, []byte(`{"entries":[]}`), 0o600); err != nil {
			t.Fatalf("write symlink target: %v", err)
		}
		if err := os.Symlink(target, catPath); err != nil {
			t.Fatalf("symlink catalog: %v", err)
		}
	default:
		t.Fatalf("unknown catalogFixtureMode %q", mode)
	}
	return home
}

func testPreInvocationCatalogFailClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		withPolicy bool
		mode       catalogFixtureMode
		wantPrefix string
	}{
		{name: "hasPol_corrupt_warns", withPolicy: true, mode: catalogCorrupt, wantPrefix: "[MODEL_POLICY_VIOLATION] models.json unreadable ("},
		{name: "hasPol_symlink_warns", withPolicy: true, mode: catalogSymlink, wantPrefix: "[MODEL_POLICY_VIOLATION] models.json unreadable ("},
		{name: "hasPol_missing_allows", withPolicy: true, mode: catalogMissing},
		{name: "noPol_corrupt_empty", withPolicy: false, mode: catalogCorrupt},
		{name: "noPol_symlink_empty", withPolicy: false, mode: catalogSymlink},
		{name: "noPol_missing_empty", withPolicy: false, mode: catalogMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := setupCatalogFixtureHome(t, tc.withPolicy, tc.mode)
			got := evaluatePreInvocationModelPolicy(home, "gemini-2.5-pro")
			if tc.wantPrefix == "" {
				if got != "" {
					t.Fatalf("got %q, want empty", got)
				}
				return
			}
			if !strings.HasPrefix(got, tc.wantPrefix) || !strings.HasSuffix(got, ")") {
				t.Fatalf("got %q, want prefix %q and closing ')'", got, tc.wantPrefix)
			}
		})
	}
}

func testSwarmCatalogFailClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		withPolicy bool
		mode       catalogFixtureMode
		action     string
		wantDeny   bool
	}{
		{name: "policy_present_corrupt_denies", withPolicy: true, mode: catalogCorrupt, action: "add", wantDeny: true},
		{name: "policy_present_symlink_denies", withPolicy: true, mode: catalogSymlink, action: "model", wantDeny: true},
		{name: "policy_present_missing_allows", withPolicy: true, mode: catalogMissing, action: "add", wantDeny: false},
		{name: "policy_absent_corrupt_denies", withPolicy: false, mode: catalogCorrupt, action: "add", wantDeny: true},
		{name: "policy_absent_symlink_denies", withPolicy: false, mode: catalogSymlink, action: "model", wantDeny: true},
		{name: "policy_absent_missing_allows", withPolicy: false, mode: catalogMissing, action: "add", wantDeny: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := setupCatalogFixtureHome(t, tc.withPolicy, tc.mode)
			deny, hasExplicit := checkSwarmModelPolicy(home, tc.action, "builder", []string{"gemini-2.5-pro"})
			if !hasExplicit {
				t.Fatalf("expected hasExplicit=true, got false (deny=%q)", deny)
			}
			if !tc.wantDeny {
				if deny != "" {
					t.Fatalf("unexpected deny: %q", deny)
				}
				return
			}
			wantPrefix := "[MODEL_POLICY] models.json unreadable ("
			wantSuffix := "); refusing swarm " + tc.action
			if !strings.HasPrefix(deny, wantPrefix) || !strings.HasSuffix(deny, wantSuffix) {
				t.Fatalf("deny=%q, want prefix %q and suffix %q", deny, wantPrefix, wantSuffix)
			}
		})
	}
}

func testSubagentCatalogFailClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		withPolicy bool
		mode       catalogFixtureMode
		wantDeny   bool
	}{
		{name: "policy_present_corrupt_denies", withPolicy: true, mode: catalogCorrupt, wantDeny: true},
		{name: "policy_present_symlink_denies", withPolicy: true, mode: catalogSymlink, wantDeny: true},
		{name: "policy_present_missing_allows", withPolicy: true, mode: catalogMissing, wantDeny: false},
		{name: "policy_absent_corrupt_denies", withPolicy: false, mode: catalogCorrupt, wantDeny: true},
		{name: "policy_absent_symlink_denies", withPolicy: false, mode: catalogSymlink, wantDeny: true},
		{name: "policy_absent_missing_allows", withPolicy: false, mode: catalogMissing, wantDeny: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := setupCatalogFixtureHome(t, tc.withPolicy, tc.mode)
			deny := evaluateSubagentConcreteModel(home, "builder", "gemini-2.5-pro")
			if !tc.wantDeny {
				if deny != "" {
					t.Fatalf("unexpected deny: %q", deny)
				}
				return
			}
			wantPrefix := "[MODEL_POLICY] models.json unreadable ("
			wantSuffix := `); refusing subagent "builder" Model="gemini-2.5-pro"`
			if !strings.HasPrefix(deny, wantPrefix) || !strings.HasSuffix(deny, wantSuffix) {
				t.Fatalf("deny=%q, want prefix %q and suffix %q", deny, wantPrefix, wantSuffix)
			}
		})
	}
}
