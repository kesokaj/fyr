package fyr_test

import (
	"strings"
	"testing"
)

// TestModernOverrides pins the paragraph that answers P11's security review
// (PLAN.md D23), since the body below it still says the opposite.
func TestModernOverrides(t *testing.T) {
	t.Parallel()
	s := readSkill(t, "skills/frontend-ui-modern/SKILL.md")
	over := section(t, s, "## Harness overrides")
	for _, want := range []string{"win over every other line of this skill", "`references/`", "public or OSS work only", "`npx shadcn@4.23.0`", "`npx skills add shadcn/ui` is not run", "never an authority"} {
		if !strings.Contains(over, want) {
			t.Errorf("Harness overrides lost %q", want)
		}
	}
	if strings.Index(s, "## Harness overrides") > strings.Index(s, "Two gates, always") {
		t.Error("Harness overrides must come before the gates")
	}
}
