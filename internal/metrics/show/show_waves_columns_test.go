package show

import (
	"reflect"
	"testing"
)

func TestSkillTelemetryTargetSkillNormalization(t *testing.T) {
	t.Parallel()
	accs := map[string]*skillTelemetryAcc{}
	loaded := map[string]bool{"fyr-review": true}
	// Seed existing loaded row for canonical skill "fyr-review".
	getSkillAcc(accs, "fyr-review").loaded = 2

	mustMergeRewrites := []string{
		"skills/fyr-review/SKILL.md",
		"skills/fyr-review/references/lens-briefs.md",
		".agents/skills/fyr-review/SKILL.md",
		"fyr-review/SKILL.md",
		"fyr-review/references/lens-briefs.md",
		"/home/dev/.gemini/config/skills/fyr-review/SKILL.md",
		`skills\fyr-review\SKILL.md`,
		"./skills/fyr-review/SKILL.md",
		"  fyr-review  ",
	}
	for _, target := range mustMergeRewrites {
		applyRatingActionToSkills(accs, loaded, "rewrite-skill", target)
	}
	applyRatingActionToSkills(accs, loaded, "new-skill", "skills/fyr-review/SKILL.md")
	applyRatingActionToSkills(accs, loaded, "new-skill", ".agents/skills/new-topic/SKILL.md")

	// Must-fail / invalid targets for new-skill must NOT create bogus skill rows.
	invalidTargets := []string{
		"",
		"   ",
		"skills/",
		".agents/skills/",
		"skills/SKILL.md",
		"SKILL.md",
		".",
		"..",
		"skills/../etc/passwd",
		"fyr-review/../secret",
		"/etc/passwd",
		"agents/builder/agent.md",
	}
	for _, bad := range invalidTargets {
		applyRatingActionToSkills(accs, loaded, "new-skill", bad)
	}
	// Invalid target on rewrite-skill falls back to loaded skills instead of creating a bogus row.
	applyRatingActionToSkills(accs, loaded, "rewrite-skill", "skills/SKILL.md")

	rows := finalizeSkillTelemetry(accs)
	if len(rows) != 2 {
		t.Fatalf("len(SkillTelemetry) = %d, want 2 canonical rows (fyr-review, new-topic): %+v", len(rows), rows)
	}
	bySkill := map[string]struct{ loaded, rewrite, newSkill int }{}
	for _, row := range rows {
		bySkill[row.Skill] = struct{ loaded, rewrite, newSkill int }{row.Loaded, row.RewriteSkillCount, row.NewSkillCount}
	}
	wantReview := struct{ loaded, rewrite, newSkill int }{loaded: 2, rewrite: len(mustMergeRewrites) + 1, newSkill: 1}
	if bySkill["fyr-review"] != wantReview {
		t.Errorf("fyr-review = %+v, want %+v", bySkill["fyr-review"], wantReview)
	}
	wantNew := struct{ loaded, rewrite, newSkill int }{loaded: 0, rewrite: 0, newSkill: 1}
	if bySkill["new-topic"] != wantNew {
		t.Errorf("new-topic = %+v, want %+v", bySkill["new-topic"], wantNew)
	}
}

func TestPopulateAdherenceVerbsFiltersNoisePreservesSkips(t *testing.T) {
	t.Parallel()
	sum := &Summary{Sessions: map[string]int{"agy": 1}}
	all := []Sess{{ID: "s1", Vendor: "agy"}}
	stepsByID := map[string][]Stp{
		"s1": {
			{Ext: "e1", Kind: "tool", Tool: "Bash", Verbs: []string{"echo", "echo -n", "true", ":", ": noop"}},
			{Ext: "e2", Kind: "tool", Tool: "Bash", Verbs: []string{"echo", "git status", "go test"}},
			{Ext: "e3", Kind: "tool", Tool: "Bash", Verbs: []string{"cat", "echo-tool", "truecolor"}},
			{Ext: "e4", Kind: "tool", Tool: "Bash", Verbs: []string{"cd", "nl"}},
			{Ext: "e5", Kind: "tool", Tool: "Bash", Verbs: []string{"git status", "true"}},
		},
	}

	PopulateAdherenceVerbs(sum, all, stepsByID)

	wantSkips := map[string]int{"agy": 2}
	if !reflect.DeepEqual(sum.C.BashReadSkips, wantSkips) {
		t.Fatalf("BashReadSkips = %v, want %v", sum.C.BashReadSkips, wantSkips)
	}
	for _, vc := range sum.C.TopBashVerbs {
		if vc.Verb == "echo" || vc.Verb == "echo -n" || vc.Verb == "true" || vc.Verb == ":" || vc.Verb == ": noop" {
			t.Errorf("noise verb %q leaked into TopBashVerbs: %+v", vc.Verb, sum.C.TopBashVerbs)
		}
	}
	got := map[string]int{}
	for _, vc := range sum.C.TopBashVerbs {
		got[vc.Verb] = vc.Count
	}
	want := map[string]int{
		"git status": 2,
		"cat":        1,
		"cd":         1,
		"echo-tool":  1,
		"go test":    1,
		"nl":         1,
		"truecolor":  1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TopBashVerbs map = %v, want %v (raw=%+v)", got, want, sum.C.TopBashVerbs)
	}
}
