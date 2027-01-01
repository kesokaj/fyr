package dream

import (
	"testing"

	"github.com/kesokaj/fyr/internal/metrics"
)

func TestExplicitProposalsCiteSessionScopedToHarnessTarget(t *testing.T) {
	t.Parallel()
	sid := "11111111-2222-3333-4444-555555555555"
	o := Options{Home: t.TempDir()}
	rt := metrics.SessionRating{
		SessionID:       sid,
		OutcomeScore:    2,
		TokenEfficiency: 2,
		PlanAlignment:   "partial",
		SkillAction:     "rewrite-skill",
		TargetSkill:     "skills/golang/SKILL.md",
		Summary:         "Update skills/golang/SKILL.md to require explicit -race flags in Go test commands.",
	}

	// Unrelated Target: "project" proposal citing the session must NOT suppress Target: "harness" skill-rating proposal.
	projProps := []proposal{{
		Target:            "project",
		Kind:              "memory",
		Title:             "Remember repo rule",
		Text:              "Observed in session 11111111 during build",
		Evidence:          "session " + sid,
		RecommendedAction: "Record preference",
	}}
	built := o.buildProposals("Head\n\n", projProps, []metrics.SessionRating{rt})
	if len(built) != 2 {
		t.Fatalf("buildProposals with project-target proposal len = %d, want 2 (project + harness rating): %+v", len(built), built)
	}

	// Target: "harness" proposal citing the same session SHOULD suppress duplicate harness skill-rating proposal.
	harnessProps := []proposal{{
		Target:            "harness",
		Kind:              "skill",
		Title:             "Tighten golang skill",
		Text:              "Observed in session 11111111 during build",
		Evidence:          "session " + sid,
		RecommendedAction: "Update skills/golang/SKILL.md",
	}}
	builtHarness := o.buildProposals("Head\n\n", harnessProps, []metrics.SessionRating{rt})
	if len(builtHarness) != 1 {
		t.Fatalf("buildProposals with harness-target proposal len = %d, want 1 (deduped): %+v", len(builtHarness), builtHarness)
	}
}

func TestStripRedactedPlaceholderHandlesBlockMarkers(t *testing.T) {
	t.Parallel()
	if got := stripRedactedPlaceholder("Add [redacted by fyr: private key block]"); got != "Add" {
		t.Errorf("stripRedactedPlaceholder = %q, want %q", got, "Add")
	}
	if hasConcreteEditBody("Add [redacted by fyr: private key block]") {
		t.Error("hasConcreteEditBody should reject summary whose only substance was a redacted block marker")
	}
}
