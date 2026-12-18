package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type guidanceCase struct {
	name      string
	rel       string
	required  []string
	forbidden []string
}

var proposalGuidanceCases = []guidanceCase{
	{
		name:     "release_gate_search_first",
		rel:      filepath.Join("workflows", "release_gate.py"),
		required: []string{"fyr ast --slice", "--contracts", "--skeleton", "--symbol", "fyr search --refs", "StartLine", "EndLine"},
	},
	{
		name:     "review_parallel_search_first",
		rel:      filepath.Join("workflows", "review_parallel.py"),
		required: []string{"fyr ast --slice", "--contracts", "--skeleton", "--symbol", "fyr search --refs", "StartLine", "EndLine"},
	},
	{
		name:      "review_lens_briefs_no_git_grep",
		rel:       filepath.Join("skills", "fyr-review", "references", "lens-briefs.md"),
		required:  []string{"fyr search", "fyr ast"},
		forbidden: []string{"git grep"},
	},
	{
		name:     "review_skill_search_first",
		rel:      filepath.Join("skills", "fyr-review", "SKILL.md"),
		required: []string{"fyr ast", "fyr search --refs", "StartLine", "EndLine"},
	},
	{
		name:      "release_gates_search_first",
		rel:       filepath.Join("skills", "fyr-release", "references", "verification-and-gates.md"),
		required:  []string{"fyr ast --slice", "fyr search --refs", "StartLine", "EndLine"},
		forbidden: []string{"$("},
	},
	{
		name:     "release_skill_search_first_pointer",
		rel:      filepath.Join("skills", "fyr-release", "SKILL.md"),
		required: []string{"fyr ast", "fyr search", "verification-and-gates.md"},
	},
	{
		name:     "feature_pre_cold_read_checklist",
		rel:      filepath.Join("skills", "fyr-feature", "references", "cold-reader-and-gates.md"),
		required: []string{"## Pre-Cold-Read Checklist", "D-row", "Open:", "--json", "verify:"},
	},
	{
		name:     "feature_closing_docs_parity",
		rel:      filepath.Join("skills", "fyr-feature", "references", "closing-docs-parity.md"),
		required: []string{"fyr search", "README.md", "features/*.md", "Usage", "skills/*/SKILL.md", "reviewer --docs"},
	},
	{
		name:     "feature_skill_links_parity",
		rel:      filepath.Join("skills", "fyr-feature", "SKILL.md"),
		required: []string{"references/closing-docs-parity.md", "fyr close", "LOG.md"},
	},
	{
		name:      "swarm_slice_leases_and_landing",
		rel:       filepath.Join("skills", "fyr-swarm", "references", "slice-leases-and-landing.md"),
		required:  []string{"Files:", "after:", "go test -count=1 .", "fyr gate", "fyr land"},
		forbidden: []string{"go run ./cmd/fyr verify", "git merge --squash"},
	},
	{
		name:      "swarm_skill_baseline_check_and_ref",
		rel:       filepath.Join("skills", "fyr-swarm", "SKILL.md"),
		required:  []string{"baseline `fyr check`", "references/slice-leases-and-landing.md"},
		forbidden: []string{"go run ./cmd/fyr verify", "git merge --squash"},
	},
	{
		name:     "builder_agent_no_test_commit_chaining",
		rel:      filepath.Join("agents", "builder", "agent.md"),
		required: []string{"bare command", "never chain", "&& git add", "&& git commit"},
	},
}

func checkGuidanceTokens(path, text string, required, forbidden []string) error {
	var missing, found []string
	for _, tok := range required {
		if !strings.Contains(text, tok) {
			missing = append(missing, tok)
		}
	}
	for _, tok := range forbidden {
		if strings.Contains(text, tok) {
			found = append(found, tok)
		}
	}
	if len(missing) > 0 || len(found) > 0 {
		return fmt.Errorf("%s guidance check failed: missing=[%s] forbidden=[%s]",
			path, strings.Join(missing, ", "), strings.Join(found, ", "))
	}
	return nil
}

func checkOrderBefore(path, text, first, second string) error {
	i := strings.Index(text, first)
	if i < 0 {
		return fmt.Errorf("%s missing %q", path, first)
	}
	if strings.Index(text[i+len(first):], second) < 0 {
		return fmt.Errorf("%s does not order %q before %q", path, first, second)
	}
	return nil
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatalf("reading %s: %v", rel, err)
	}
	return string(raw)
}

func TestProposalDeliveryAndWorkflowGuidance(t *testing.T) {
	t.Parallel()

	t.Run("helpers_must_fail", func(t *testing.T) {
		t.Parallel()
		if err := checkGuidanceTokens("sample", "use fyr ast", []string{"fyr search"}, nil); err == nil {
			t.Fatal("expected error for missing required token")
		}
		if err := checkGuidanceTokens("sample", "run git grep old", nil, []string{"git grep"}); err == nil {
			t.Fatal("expected error for forbidden token")
		}
		if err := checkOrderBefore("sample", "commit and push, then fyr close", "fyr close", "commit"); err == nil {
			t.Fatal("expected error when first token appears after second")
		}
	})

	for _, tc := range proposalGuidanceCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			text := readRepoFile(t, tc.rel)
			if err := checkGuidanceTokens(tc.rel, text, tc.required, tc.forbidden); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("feature_skill_close_before_commit_and_budget", func(t *testing.T) {
		t.Parallel()
		rel := filepath.Join("skills", "fyr-feature", "SKILL.md")
		text := readRepoFile(t, rel)
		if len(text) > 13*1024 {
			t.Errorf("%s is %d B, want <= %d B", rel, len(text), 13*1024)
		}
		_, singleTask, ok := strings.Cut(text, "**Single task**")
		if !ok {
			t.Fatalf("%s missing **Single task** clause", rel)
		}
		line, _, _ := strings.Cut(singleTask, "\n")
		if err := checkOrderBefore(rel, line, "fyr close", "commit and push"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("release_skill_budget", func(t *testing.T) {
		t.Parallel()
		rel := filepath.Join("skills", "fyr-release", "SKILL.md")
		if n := len(readRepoFile(t, rel)); n > 13*1024 {
			t.Errorf("%s is %d B, want <= %d B", rel, n, 13*1024)
		}
	})
}
