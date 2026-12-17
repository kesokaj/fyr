package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkASTGuidance(path, text string, required []string) error {
	var missing []string
	for _, flag := range required {
		if !strings.Contains(text, flag) {
			missing = append(missing, flag)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s missing required AST guidance flags: %s", path, strings.Join(missing, ", "))
	}
	return nil
}

func TestBuilderAndRulesASTGuidance(t *testing.T) {
	t.Parallel()

	files := []struct {
		rel      string
		required []string
	}{
		{filepath.Join("agents", "builder", "agent.md"), []string{"--contracts", "--skeleton", "--symbol"}},
		{filepath.Join("rules", "fyr-features.md"), []string{"--contracts"}},
	}
	for _, tc := range files {
		t.Run(tc.rel, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("..", "..", tc.rel))
			if err != nil {
				t.Fatalf("reading %s: %v", tc.rel, err)
			}
			if err := checkASTGuidance(tc.rel, string(raw), tc.required); err != nil {
				t.Fatal(err)
			}
		})
	}

	negatives := []struct {
		name, text string
		required   []string
	}{
		{"missing_contracts", "Use fyr ast --slice, --affected, --skeleton, and --symbol.", []string{"--contracts", "--skeleton", "--symbol"}},
		{"missing_symbol", "Use fyr ast --contracts, --slice, --affected, and --skeleton.", []string{"--contracts", "--skeleton", "--symbol"}},
		{"rules_missing_contracts", "`fyr ast --slice`/`--affected`/`--skeleton`/`--symbol`", []string{"--contracts"}},
	}
	for _, tc := range negatives {
		t.Run("must_fail_"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkASTGuidance(tc.name, tc.text, tc.required); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
