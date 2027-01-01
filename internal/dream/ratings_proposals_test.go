package dream

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
)

func TestRatingProposalsDistinctSessionsAndTargetSanitization(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	o := Options{Home: home}

	if got := cleanTargetSkill("AGENTS.md"); got != "" {
		t.Errorf("cleanTargetSkill(AGENTS.md) = %q, want empty", got)
	}
	if got := cleanTargetSkill("cmd/fyr/main.go"); got != "" {
		t.Errorf("cleanTargetSkill(cmd/fyr/main.go) = %q, want empty", got)
	}
	if got := cleanTargetSkill("skills"); got != "skills/" {
		t.Errorf("cleanTargetSkill(skills) = %q, want skills/", got)
	}
	if got := cleanTargetSkill("skills/golang/SKILL.md"); got != "skills/golang/SKILL.md" {
		t.Errorf("cleanTargetSkill(skills/golang/SKILL.md) = %q", got)
	}

	// Non-skills/ TargetSkill sanitizes to skills/ via validateRating and ratingProposal.
	col := Collected{
		Root: "/proj",
		Inputs: []Input{
			{Kind: kindTranscript, Label: "antigravity s1"},
			{Kind: kindTranscript, Label: "antigravity s2"},
			{Kind: kindTranscript, Label: "antigravity s3"},
			{Kind: kindTranscript, Label: "antigravity s4"},
			{Kind: kindTranscript, Label: "antigravity s5"},
		},
	}
	ratings := o.validRatings(col, []sessionRating{
		{ConversationID: "s1", OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "partial", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", Summary: "Add a pre-commit checklist step in skills/golang/SKILL.md requiring go vet ./... before commits."},
		{ConversationID: "s2", OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", Summary: "Update skills/golang/SKILL.md to require wrapping returned errors with fmt.Errorf %w."},
		{ConversationID: "s3", OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "missed", SkillAction: "rewrite-skill", TargetSkill: "AGENTS.md", Summary: "Add a boundary-check rule to skills/ covering target path sanitization before queuing proposals."},
		{ConversationID: "s4", OutcomeScore: 5, TokenEfficiency: 5, PlanAlignment: "matched", SkillAction: "none", TargetSkill: "", Summary: "healthy session"},
		{ConversationID: "s5", OutcomeScore: 1, TokenEfficiency: 1, PlanAlignment: "missed", SkillAction: "none", TargetSkill: "", Summary: "low score with none action"},
	}, now)
	if len(ratings) != 5 {
		t.Fatalf("validRatings len = %d, want 5", len(ratings))
	}
	if ratings[2].TargetSkill != "" {
		t.Errorf("AGENTS.md TargetSkill not cleared: %q", ratings[2].TargetSkill)
	}

	props := o.buildProposals("HEAD\n\n", nil, ratings)
	if len(props) != 3 {
		t.Fatalf("buildProposals len = %d, want 3: %+v", len(props), props)
	}
	// s1 and s2 share skills/golang/SKILL.md -> Sessions: 2.
	for _, i := range []int{0, 1} {
		if !strings.Contains(props[i].Body, "File: skills/golang/SKILL.md\nSessions: 2\n") {
			t.Errorf("proposal %d missing Sessions: 2 for skills/golang/SKILL.md:\n%s", i, props[i].Body)
		}
	}
	// s3 sanitized AGENTS.md -> skills/, and only 1 session (s4/s5 had skill_action=none) -> Sessions: 1.
	if !strings.Contains(props[2].Body, "File: skills/\nSessions: 1\n") {
		t.Errorf("proposal 2 missing File: skills/ and Sessions: 1:\n%s", props[2].Body)
	}
}

func TestProposalDeduplicationAndDraftAtomicity(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()
	o := Options{Home: home, Now: func() time.Time { return now }}
	conf := filepath.Join(home, harness.StateDir)
	colA := Collected{
		Root: projA, Name: "proj-a",
		Inputs: []Input{
			{Kind: kindTranscript, Label: "antigravity s1"},
			{Kind: kindTranscript, Label: "antigravity s2"},
		},
	}
	respA := response{
		Proposals: []proposal{{Title: "Vet first", Kind: "rule", Target: "project", File: "AGENTS.md", Text: "Run go vet", Evidence: "metrics"}},
		Skills:    []draft{{Name: "new-check", Description: "d", Body: "body"}},
		Ratings: []sessionRating{
			{ConversationID: "s1", OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "partial", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", Summary: "Add a pre-commit checklist step in skills/golang/SKILL.md to run go vet ./... before commits."},
			{ConversationID: "s2", OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", Summary: "Update skills/golang/SKILL.md to verify table-driven tests fail before implementing production code."},
		},
	}

	// Failing propose() leaves zero draft directories and zero ratings.
	o.hooks = &dreamHooks{
		Propose: func(string, string, []brain.Proposal, time.Time) ([]string, error) {
			return nil, errors.New("propose failed")
		},
	}
	ratingsCalled := false
	o.WriteRatings = func(string, string, []metrics.SessionRating) error { ratingsCalled = true; return nil }
	if _, _, err := o.writeCounts(conf, colA, respA, "agy", now); err == nil {
		t.Fatal("expected propose error")
	}
	o.hooks = nil
	if ratingsCalled {
		t.Error("WriteRatings ran despite propose failure")
	}
	if entries, _ := os.ReadDir(filepath.Join(conf, "proposals", "dream", "drafts")); len(entries) != 0 {
		t.Errorf("drafts written despite propose failure: %v", entries)
	}

	// Failing WriteRatings leaves zero draft directories on disk.
	o.WriteRatings = func(string, string, []metrics.SessionRating) error { return errors.New("ratings err") }
	if _, _, err := o.writeCounts(conf, colA, respA, "agy", now); err == nil {
		t.Fatal("expected WriteRatings error")
	}
	if entries, _ := os.ReadDir(filepath.Join(conf, "proposals", "dream", "drafts")); len(entries) != 0 {
		t.Errorf("drafts written despite WriteRatings failure: %v", entries)
	}

	// Recovery: batch collapses s1/s2 -> 1 skill proposal; rule + draft wrapper = 3 queued;
	// draft directory has no -2 suffix.
	o.WriteRatings = nil
	if _, _, err := o.writeCounts(conf, colA, respA, "agy", now); err != nil {
		t.Fatalf("recovery write failed: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(conf, "proposals", "dream", "drafts"))
	if err != nil || len(entries) != 1 || strings.HasSuffix(entries[0].Name(), "-2") {
		t.Fatalf("draft dirs = %v, err=%v; want single non-suffixed draft", entries, err)
	}
	if recs := dreamProposals(t, home); len(recs) != 3 {
		t.Fatalf("queued recs = %d, want 3: %+v", len(recs), recs)
	}

	// Cross-project run targeting same queued skill (skills/golang/SKILL.md) deduplicates;
	// marking proposals applied also blocks re-proposing the same target/title.
	colB := Collected{Root: projB, Name: "proj-b", Inputs: []Input{{Kind: kindTranscript, Label: "antigravity s3"}}}
	respB := response{
		Proposals: []proposal{{Title: "Vet first", Kind: "rule", Target: "project", File: "AGENTS.md", Text: "Run go vet", Evidence: "metrics"}},
		Ratings:   []sessionRating{{ConversationID: "s3", OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", Summary: "Update skills/golang/SKILL.md to require running gofmt -l on every edited Go file."}},
	}
	n, _, err := o.writeCounts(conf, colB, respB, "agy", now)
	if err != nil || n != 1 {
		t.Fatalf("projB write n=%d err=%v, want n=1", n, err)
	}
	applied := "applied:abc1234"
	for _, rec := range dreamProposals(t, home) {
		if err := brain.Edit(brain.Options{Home: home, Global: true}, brain.EditInput{ID: rec.ID, Status: &applied}); err != nil {
			t.Fatal(err)
		}
	}
	colB.Inputs = []Input{{Kind: kindTranscript, Label: "antigravity s4"}}
	respB.Ratings[0].ConversationID = "s4"
	if n, _, err := o.writeCounts(conf, colB, respB, "agy", now); err != nil || n != 0 {
		t.Fatalf("against applied proposals n=%d err=%v, want n=0", n, err)
	}
}

func TestRecordSuccessAdvancesPastBoundaryAndContextTime(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := t.TempDir()
	run(t, root, "git", "init", "-q")
	sinceT := now.Add(-2 * time.Hour)
	cutoffT := now.Add(-time.Hour)
	if _, err := brain.Add(brain.Options{Home: home, Dir: root, Now: func() time.Time { return sinceT.Add(-time.Hour) }}, brain.AddInput{
		Kind: "plan", ID: "PLAN-2026-09-30-big", Title: "Big plan", Body: strings.NewReader(strings.Repeat("p", 3000)),
	}); err != nil {
		t.Fatal(err)
	}
	c := Collected{
		Root: root, Name: "proj", Changed: true,
		Inputs: []Input{
			{Kind: kindMemory, Label: "memory/m.md", Text: "m"},
			{Kind: kindTranscript, Label: "antigravity t1", Text: strings.Repeat("x", 1500), Time: sinceT.Add(time.Minute)},
		},
	}
	addOptionalPlanAndHandoff(home, root, sinceT, cutoffT, &c, c.adder(sinceT))
	if err := c.fit(len(prompt(Collected{Root: root, Name: "proj", Inputs: c.Inputs[:2]})) + 300); err != nil {
		t.Fatal(err)
	}
	if !c.Through.IsZero() {
		t.Errorf("untimed context plan held Through=%v, want zero", c.Through)
	}
	if len(c.Inputs) != 2 || c.Inputs[1].Label != "antigravity t1" {
		t.Errorf("dropped dated news instead of untimed plan context: %s", labels(c))
	}

	// recordSuccess advances strictly past since even if Through stopped at since.
	r := &dreamRun{
		o:  Options{Home: home, ConversationIdle: time.Hour},
		st: state{Projects: map[string]time.Time{root: sinceT}, Attempts: map[string]time.Time{root: now}, FailedAttempts: map[string]time.Time{root: now}},
		t0: now,
	}
	r.recordSuccess(root, Collected{Through: sinceT}, sinceT, cutoffT)
	if !r.st.Projects[root].After(sinceT) {
		t.Errorf("watermark did not advance past since: got %v, since %v", r.st.Projects[root], sinceT)
	}
}

func TestRatingProposalNoiseFilterBareSummariesSuppressed(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	o := Options{Home: home}
	ghCanary := strings.Join([]string{"gh", "p_", strings.Repeat("Z9y8", 9)}, "")

	bareCases := []struct {
		name    string
		action  string
		target  string
		summary string
	}{
		{name: "empty", action: "rewrite-skill", target: "skills/golang/SKILL.md", summary: ""},
		{name: "whitespace", action: "new-skill", target: "skills/", summary: "   \t  "},
		{name: "single-char", action: "new-skill", target: "skills/x/SKILL.md", summary: "s"},
		{name: "terse-gap", action: "rewrite-skill", target: "skills/golang/SKILL.md", summary: "gap 1"},
		{name: "vague-wish", action: "new-skill", target: "skills/", summary: "Should use a new skill"},
		{name: "retrospective-one-liner", action: "rewrite-skill", target: "skills/fyr-swarm/SKILL.md", summary: "Shipped v11.10.0 end-to-end and auto-spawned a cold-read-verified eight-phase backlog plan, though initial slice leases missed a sibling package test file and _unix_test.go build-tag parity."},
		{name: "short-verb-only", action: "rewrite-skill", target: "skills/golang/SKILL.md", summary: "Update skills/golang/SKILL.md."},
		{name: "short-recommended-action", action: "rewrite-skill", target: "skills/golang/SKILL.md", summary: "RecommendedAction: fix it"},
		{name: "redacted-secret-only", action: "rewrite-skill", target: "skills/golang/SKILL.md", summary: "Add " + ghCanary},
		{name: "non-edit-key-prefix", action: "rewrite-skill", target: "skills/golang/SKILL.md", summary: "skill_action: rewrite-skill on skills/golang/SKILL.md after retries"},
	}

	var inputs []Input
	var raw []sessionRating
	for i, tc := range bareCases {
		id := "bare-" + string(rune('a'+i))
		inputs = append(inputs, Input{Kind: kindTranscript, Label: "antigravity " + id})
		raw = append(raw, sessionRating{
			ConversationID:  id,
			OutcomeScore:    2,
			TokenEfficiency: 2,
			PlanAlignment:   "partial",
			SkillAction:     tc.action,
			TargetSkill:     tc.target,
			Summary:         tc.summary,
		})
	}
	ratings := o.validRatings(Collected{Root: "/proj", Inputs: inputs}, raw, now)
	if len(ratings) != len(bareCases) {
		t.Fatalf("validRatings len = %d, want %d (ratings must still persist to metrics.db)", len(ratings), len(bareCases))
	}
	for i, rt := range ratings {
		if needsSkillProposal(rt) {
			t.Errorf("case %q: needsSkillProposal = true, want false (summary=%q)", bareCases[i].name, rt.Summary)
		}
		if prop, ok := o.ratingProposal("HEAD\n\n", rt, 1); ok {
			t.Errorf("case %q: ratingProposal emitted %+v, want suppressed", bareCases[i].name, prop)
		}
	}
	if prop, ok := o.ratingProposal("HEAD\n\n", metrics.SessionRating{
		SessionID: "raw-secret", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md",
		Summary: "Add " + ghCanary,
	}, 1); ok {
		t.Errorf("ratingProposal emitted unvalidated secret-only summary: %+v", prop)
	}
	if props := o.buildProposals("HEAD\n\n", nil, ratings); len(props) != 0 {
		t.Fatalf("buildProposals emitted %d bare 1-line rating proposals, want 0: %+v", len(props), props)
	}
}

func TestRatingProposalNoiseFilterSameRunExplicitCitationSuppressed(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	o := Options{Home: home}
	uuidSess := "d101aec7-b490-4149-a589-570681167ba5"
	concrete := "Add a pre-land checklist step in skills/fyr-swarm/SKILL.md requiring auditing sibling *_test.go callers before freezing a slice lease."

	t.Run("full-uuid-and-prefix-and-text-citations-suppress", func(t *testing.T) {
		t.Parallel()
		ratings := []metrics.SessionRating{
			{SessionID: uuidSess, SkillAction: "rewrite-skill", TargetSkill: "skills/fyr-swarm/SKILL.md", OutcomeScore: 4, TokenEfficiency: 4, PlanAlignment: "matched", Summary: concrete},
			{SessionID: "s1", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "partial", Summary: concrete},
			{SessionID: "s2", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "partial", Summary: concrete},
			{SessionID: "s3", SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md", OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "partial", Summary: concrete},
		}
		explicit := []proposal{
			// Valid proposal citing full UUID in Evidence -> suppresses uuidSess.
			{Title: "Audit package-wide test callers", Kind: "procedure", Target: "harness", File: "skills/fyr-swarm/references/slice-leases-and-landing.md", Text: "Audit all sibling *_test.go files.", Evidence: "trail: REVIEW-1, transcript: antigravity " + uuidSess},
			// Valid proposal citing s10 (NOT s1) -> must NOT suppress s1.
			{Title: "Separate session rule", Kind: "rule", Target: "project", File: "AGENTS.md", Text: "Run go vet before commit.", Evidence: "antigravity s10"},
			// Invalid proposal (empty Text) citing s2 -> must NOT suppress s2.
			{Title: "Broken empty proposal", Kind: "skill", Target: "harness", File: "skills/golang/SKILL.md", Text: "   ", Evidence: "antigravity s2"},
			// Valid proposal citing s3 in Text -> suppresses s3.
			{Title: "Check error wrapping", Kind: "skill", Target: "harness", File: "skills/golang/SKILL.md", Text: "From session s3, require %w error wrapping.", Evidence: "metrics"},
		}
		got := o.buildProposals("HEAD\n\n", explicit, ratings)
		// Expect 3 explicit valid proposals + 2 rating proposals (s1 and s2); uuidSess and s3 suppressed.
		if len(got) != 5 {
			t.Fatalf("buildProposals len = %d, want 5: %+v", len(got), got)
		}
		var ratingTitles []string
		for _, p := range got[3:] {
			ratingTitles = append(ratingTitles, p.Title)
		}
		joined := strings.Join(ratingTitles, "\n")
		for _, want := range []string{"(s1)", "(s2)"} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected rating proposal %s in %v", want, ratingTitles)
			}
		}
		for _, bad := range []string{uuidSess, "(s3)"} {
			if strings.Contains(joined, bad) {
				t.Errorf("suppressed session %s still emitted rating proposal: %v", bad, ratingTitles)
			}
		}
	})

	t.Run("uuid-8-char-prefix-citation-suppresses", func(t *testing.T) {
		t.Parallel()
		ratings := []metrics.SessionRating{
			{SessionID: uuidSess, SkillAction: "rewrite-skill", TargetSkill: "skills/fyr-swarm/SKILL.md", OutcomeScore: 4, TokenEfficiency: 4, PlanAlignment: "matched", Summary: concrete},
		}
		explicit := []proposal{
			{Title: "Audit sibling tests", Kind: "procedure", Target: "harness", File: "skills/fyr-swarm/SKILL.md", Text: "Check sibling tests.", Evidence: "antigravity d101aec7"},
		}
		got := o.buildProposals("HEAD\n\n", explicit, ratings)
		if len(got) != 1 {
			t.Fatalf("buildProposals len = %d, want 1 (only explicit proposal): %+v", len(got), got)
		}
	})
}

func TestRatingProposalNoiseFilterActionablePersists(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	o := Options{Home: home}
	ratings := []metrics.SessionRating{
		{
			SessionID: "act-imperative", OutcomeScore: 2, TokenEfficiency: 3, PlanAlignment: "partial",
			SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md",
			Summary: "Add a pre-land checklist step to skills/golang/SKILL.md requiring go test -count=1 on all package callers before committing.",
		},
		{
			SessionID: "act-recommended", OutcomeScore: 3, TokenEfficiency: 2, PlanAlignment: "partial",
			SkillAction: "rewrite-skill", TargetSkill: "skills/fyr-swarm/SKILL.md",
			Summary: "RecommendedAction: append a lease-completeness checklist to skills/fyr-swarm/SKILL.md covering sibling test files.",
		},
		{
			SessionID: "act-labeled-edit", OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed",
			SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md",
			Summary: "Session hit retries; Edit: require running go vet ./... before staging files in skills/golang/SKILL.md.",
		},
		{
			SessionID: "act-scoped", OutcomeScore: 3, TokenEfficiency: 3, PlanAlignment: "partial",
			SkillAction: "new-skill", TargetSkill: "skills/docs-ste100-80/SKILL.md",
			Summary: "In skills/docs-ste100-80/SKILL.md, replace raw grep examples with fyr search --refs and fyr check.",
		},
		{
			SessionID: "act-diff", OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed",
			SkillAction: "rewrite-skill", TargetSkill: "skills/golang/SKILL.md",
			Summary: "--- a/skills/golang/SKILL.md\n+++ b/skills/golang/SKILL.md\n@@ -10,1 +10,2 @@\n+Run go vet ./... before committing.",
		},
	}
	got := o.buildProposals("HEAD\n\n", nil, ratings)
	if len(got) != len(ratings) {
		t.Fatalf("buildProposals len = %d, want %d: %+v", len(got), len(ratings), got)
	}
	for i, rt := range ratings {
		if !strings.Contains(got[i].Title, "("+rt.SessionID+")") {
			t.Errorf("proposal %d title = %q, want session %s", i, got[i].Title, rt.SessionID)
		}
		if !strings.Contains(got[i].Body, "Evidence: conversation "+rt.SessionID) {
			t.Errorf("proposal %d body missing Evidence for %s:\n%s", i, rt.SessionID, got[i].Body)
		}
	}
}
