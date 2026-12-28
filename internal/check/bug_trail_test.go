package check

import (
	"strings"
	"testing"
)

func bugTrailFixtureFiles(trailBody string, withGoTests bool) map[string]string {
	files := map[string]string{
		"README.md":           "# fixture\n",
		".agents/trail.jsonl": trailBody,
	}
	if withGoTests {
		files["pkg_test.go"] = strings.Join([]string{
			"package fixture",
			"",
			"import \"testing\"",
			"",
			"func TestExistingFix(t *testing.T) {}",
			"func TestSubtestParent(t *testing.T) {}",
			"func TestSecondValid(t *testing.T) {}",
			"",
		}, "\n")
	}
	return files
}

func bugTrailFilterFindings(fs []Finding) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule == "bug-trail" {
			out = append(out, f)
		}
	}
	return out
}

func TestBugTrailValidGraduatedBugsPass(t *testing.T) {
	t.Parallel()
	trail := strings.Join([]string{
		trailLine(t, "BUG-001", "bug", "graduated",
			"# Bug 1\n\n## Fix\nFixed it.\n\n## Graduation\nPinned by `TestExistingFix`.\n"),
		trailLine(t, "BUG-002", "bug", "graduated",
			"# Bug 2\n\n## Fix (`d0489380`)\nPatched parser.\n\n## Prevention Rule\nRun `go test -run 'TestSubtestParent/sub_case|TestSubtestParent/TestNestedSub'`.\n"),
		trailLine(t, "BUG-003", "bug", "graduated",
			"# Bug 3\n\n- **Fix:** Updated guard.\n- **Prevention rule:** Keep `TestSecondValid` green and avoid `TestPrefix*` or `<TestPlaceholder>` or `https://example.com/TestPage`.\n"),
		trailLine(t, "BUG-004", "bug", "graduated",
			"# Bug 4\n\n**Fix:** Adjusted lock.\n\n**Prevention:** Always assert `TestExistingFix`.\n"),
	}, "")
	dir := repo(t, bugTrailFixtureFiles(trail, true))
	rep := run(t, dir)
	if got := bugTrailFilterFindings(rep.Findings); len(got) != 0 {
		t.Fatalf("expected 0 bug-trail findings, got %+v", got)
	}
}

func TestBugTrailMissingFixFails(t *testing.T) {
	t.Parallel()
	// Includes a fenced "## Fix" and plain prose "fix" which must not satisfy the rule.
	body := strings.Join([]string{
		"# Bug missing fix",
		"",
		"We will fix this later.",
		"",
		"```markdown",
		"## Fix",
		"```",
		"",
		"## Prevention Rule",
		"Verified by `TestExistingFix`.",
		"",
	}, "\n")
	dir := repo(t, bugTrailFixtureFiles(trailLine(t, "BUG-010", "bug", "graduated", body), true))
	rep := run(t, dir)
	got := bugTrailFilterFindings(rep.Findings)
	if len(got) != 1 {
		t.Fatalf("expected 1 bug-trail finding, got %+v", got)
	}
	if got[0].Where != "BUG-010" || !strings.Contains(strings.ToLower(got[0].Text), "fix") {
		t.Fatalf("unexpected finding: %+v", got[0])
	}
}

func TestBugTrailMissingPreventionOrGraduationFails(t *testing.T) {
	t.Parallel()
	// Includes a fenced "## Prevention" and plain prose "prevention" which must not satisfy the rule.
	body := strings.Join([]string{
		"# Bug missing prevention",
		"",
		"## Fix",
		"Fixed via `TestExistingFix`.",
		"",
		"Prevention is important in prose.",
		"",
		"```markdown",
		"## Prevention",
		"```",
		"",
	}, "\n")
	dir := repo(t, bugTrailFixtureFiles(trailLine(t, "BUG-011", "bug", "graduated", body), true))
	rep := run(t, dir)
	got := bugTrailFilterFindings(rep.Findings)
	if len(got) != 1 {
		t.Fatalf("expected 1 bug-trail finding, got %+v", got)
	}
	if got[0].Where != "BUG-011" || !strings.Contains(strings.ToLower(got[0].Text), "prevention") {
		t.Fatalf("unexpected finding: %+v", got[0])
	}
}

func TestBugTrailMissingOrRenamedCitedTestFails(t *testing.T) {
	t.Parallel()
	trail := strings.Join([]string{
		trailLine(t, "BUG-012", "bug", "graduated",
			"# Renamed test\n\n## Fix\nFixed.\n\n## Prevention Rule\nPinned by `TestRenamedAway/sub_case` and `TestRenamedAway` and `TestExistingFix`.\n"),
		trailLine(t, "BUG-013", "bug", "graduated",
			"# Zero tests\n\n## Fix\nFixed.\n\n## Prevention Rule\nNo test symbol cited here.\n"),
	}, "")
	dir := repo(t, bugTrailFixtureFiles(trail, true))
	rep := run(t, dir)
	got := bugTrailFilterFindings(rep.Findings)
	if len(got) != 2 {
		t.Fatalf("expected 2 bug-trail findings, got %+v", got)
	}
	if got[0].Where != "BUG-012" || !strings.Contains(got[0].Text, "TestRenamedAway") {
		t.Fatalf("expected BUG-012 missing TestRenamedAway finding, got %+v", got[0])
	}
	if got[1].Where != "BUG-013" || !strings.Contains(strings.ToLower(got[1].Text), "test") {
		t.Fatalf("expected BUG-013 zero-test finding, got %+v", got[1])
	}
}

func TestBugTrailMarkdownEmphasisCitations(t *testing.T) {
	t.Parallel()
	trail := strings.Join([]string{
		trailLine(t, "BUG-014", "bug", "graduated",
			"# Bold existing test\n\n## Fix\nFixed.\n\n## Prevention Rule\nPinned by **TestExistingFix** and *TestSecondValid*.\n"),
		trailLine(t, "BUG-015", "bug", "graduated",
			"# Bold missing test\n\n## Fix\nFixed.\n\n## Prevention Rule\nPinned by **TestMissingBold**.\n"),
		trailLine(t, "BUG-016", "bug", "graduated",
			"# Glob wildcard still skipped\n\n## Fix\nFixed.\n\n## Prevention Rule\nRuns TestExistingFix and TestFoo*.\n"),
	}, "")
	dir := repo(t, bugTrailFixtureFiles(trail, true))
	rep := run(t, dir)
	got := bugTrailFilterFindings(rep.Findings)
	if len(got) != 1 || got[0].Where != "BUG-015" || !strings.Contains(got[0].Text, "TestMissingBold") {
		t.Fatalf("expected only BUG-015 missing TestMissingBold finding, got %+v", got)
	}
}

func TestBugTrailNonGraduatedBugsIgnored(t *testing.T) {
	t.Parallel()
	trail := strings.Join([]string{
		trailLine(t, "BUG-020", "bug", "open",
			"# Open bug\n\n## Symptom\nBroken, cites `TestDoesNotExist`.\n"),
		trailLine(t, "BUG-021", "bug", "fixed",
			"# Fixed bug not yet graduated\n\n## Symptom\nNo prevention section.\n"),
		trailLine(t, "ADR-001", "adr", "accepted",
			"# Decision\n\nMentions `TestDoesNotExist`.\n"),
	}, "")
	dir := repo(t, bugTrailFixtureFiles(trail, true))
	rep := run(t, dir)
	if got := bugTrailFilterFindings(rep.Findings); len(got) != 0 {
		t.Fatalf("expected 0 bug-trail findings for non-graduated records, got %+v", got)
	}
}

func TestBugTrailNonGoRepoWithoutTests(t *testing.T) {
	t.Parallel()
	trail := strings.Join([]string{
		trailLine(t, "BUG-030", "bug", "graduated",
			"# Python bug\n\n## Fix\nPatched parser.\n\n## Prevention Rule\nPinned by pytest `test_parser_edge`.\n"),
		trailLine(t, "BUG-031", "bug", "graduated",
			"# Python bug missing fix\n\n## Prevention Rule\nPinned by pytest.\n"),
	}, "")
	dir := repo(t, bugTrailFixtureFiles(trail, false))
	rep := run(t, dir)
	got := bugTrailFilterFindings(rep.Findings)
	if len(got) != 1 {
		t.Fatalf("expected 1 bug-trail finding (BUG-031 missing fix only), got %+v", got)
	}
	if got[0].Where != "BUG-031" || !strings.Contains(strings.ToLower(got[0].Text), "fix") {
		t.Fatalf("unexpected finding: %+v", got[0])
	}
}
