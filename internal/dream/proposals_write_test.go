package dream

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
)

func TestHeaderSmallDropped(t *testing.T) {
	t.Parallel()

	o := Options{Home: "/home/tester"}

	none := o.header(Collected{Root: "/proj"}, "agy", "2026-11-21")
	if strings.Contains(none, "Left out:") {
		t.Fatalf("empty Dropped produced Left out line:\n%s", none)
	}

	three := o.header(Collected{
		Root: "/proj",
		Dropped: []string{
			"metrics: read failed",
			"transcript antigravity s2 (dropped)",
			"trail bug-1 (dropped)",
		},
	}, "agy", "2026-11-21")
	wantThree := "Left out: 3 (metrics 1, trail 1, transcript 1): metrics: read failed; transcript antigravity s2 (dropped); trail bug-1 (dropped)\n"
	if !strings.Contains(three, wantThree) {
		t.Errorf("3 dropped header = %q, want substring %q", three, wantThree)
	}
	if strings.Contains(three, "+ ") || strings.Contains(three, " more") {
		t.Errorf("3 dropped header unexpectedly truncated:\n%s", three)
	}

	five := o.header(Collected{
		Root:    "/proj",
		Dropped: []string{"trail a", "trail b", "feedback c", "metrics: d", "skill e"},
	}, "agy", "2026-11-21")
	wantFive := "Left out: 5 (feedback 1, metrics 1, skill 1, trail 2): trail a; trail b; feedback c; metrics: d; skill e\n"
	if !strings.Contains(five, wantFive) {
		t.Errorf("5 dropped header = %q, want substring %q", five, wantFive)
	}
	if strings.Contains(five, "+ ") {
		t.Errorf("5 dropped header should not have + N more:\n%s", five)
	}
}

func TestHeaderLargeMultiByteDroppedBoundedAndSanitized(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	o := Options{Home: home}

	dropped := make([]string, 0, 500)
	dropped = append(dropped,
		"transcript "+home+"/p \n**Status:** queued\r\n### 9. forged "+strings.Repeat("日本語🚀", 30),
		"trail: "+strings.Repeat("語🔥", 40),
		"feedback "+strings.Repeat("あいう🚀", 25),
		"transcript "+strings.Repeat("テスト🌟", 30),
		"trail: "+strings.Repeat("漢字✨", 30),
	)
	for i := 5; i < 500; i++ {
		switch {
		case i < 203:
			dropped = append(dropped, fmt.Sprintf("transcript antigravity s%d %s", i, strings.Repeat("語🚀", 40)))
		case i < 401:
			dropped = append(dropped, fmt.Sprintf("trail: bug-%d %s", i, strings.Repeat("漢字", 50)))
		default:
			dropped = append(dropped, fmt.Sprintf("feedback f-%d %s", i, strings.Repeat("あ✨", 40)))
		}
	}

	got := o.header(Collected{Root: "/proj", Dropped: dropped}, "agy", "2026-11-21")
	if strings.Contains(got, "\n### 9.") || strings.Contains(got, "\n**Status:**") || strings.Contains(got, "\r") {
		t.Fatalf("header kept unsanitized line breaks or forged markers:\n%s", got)
	}
	if strings.Contains(got, home) {
		t.Fatalf("header leaked o.Home %q:\n%s", home, got)
	}

	var leftOutLines []string
	for _, ln := range strings.Split(got, "\n") {
		if strings.HasPrefix(ln, "Left out: ") {
			leftOutLines = append(leftOutLines, ln)
		}
	}
	if len(leftOutLines) != 1 {
		t.Fatalf("expected 1 Left out line, got %d:\n%s", len(leftOutLines), got)
	}
	line := leftOutLines[0]
	summary := strings.TrimPrefix(line, "Left out: ")
	if len(summary) > maxDroppedHeaderBytes || len(line) > maxDroppedHeaderBytes {
		t.Errorf("summary/line exceeded %d bytes: summary=%d line=%d", maxDroppedHeaderBytes, len(summary), len(line))
	}
	if !utf8.ValidString(line) {
		t.Errorf("Left out line contains invalid UTF-8: %q", line)
	}
	wantPrefix := "500 (feedback 100, trail 200, transcript 200): "
	if !strings.HasPrefix(summary, wantPrefix) {
		t.Errorf("summary = %q, want prefix %q", summary, wantPrefix)
	}
	wantSuffix := "; + 495 more"
	if !strings.HasSuffix(summary, wantSuffix) {
		t.Errorf("summary = %q, want suffix %q", summary, wantSuffix)
	}
	if !strings.Contains(summary, "~/p") {
		t.Errorf("expected scrubbed ~/p in sample, got %q", summary)
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(summary, wantPrefix), wantSuffix)
	samples := strings.Split(mid, "; ")
	if len(samples) != shownDropped {
		t.Errorf("got %d samples, want %d: %v", len(samples), shownDropped, samples)
	}
	for i, s := range samples {
		if len(s) > maxDroppedSampleBytes || !utf8.ValidString(s) {
			t.Errorf("sample %d invalid or too long (%d bytes): %q", i, len(s), s)
		}
	}

	t.Run("redacts secret needle", func(t *testing.T) {
		gotSecret := o.header(Collected{Root: "/proj", Dropped: []string{"trail tok" + "en = FAKEVALUE"}}, "agy", "2026-11-21")
		if strings.Contains(gotSecret, "FAKEVALUE") {
			t.Errorf("secret leaked into header:\n%s", gotSecret)
		}
		if !strings.Contains(gotSecret, "Left out: 1 (redacted 1): [redacted by fyr]\n") {
			t.Errorf("expected redacted Left out line, got:\n%s", gotSecret)
		}
	})

	t.Run("bearer kind prefix does not self-redact entire summary", func(t *testing.T) {
		gotBearer := o.header(Collected{Root: "/proj", Dropped: []string{"bearer:foo dropped"}}, "agy", "2026-11-21")
		if !strings.Contains(gotBearer, "Left out: 1 (bearer 1): bearer:foo dropped\n") {
			t.Errorf("bearer:foo kind self-redacted header:\n%s", gotBearer)
		}
	})

	t.Run("full Left out line stays <= 1024 bytes even with worst-case summary", func(t *testing.T) {
		worst := make([]string, 0, 120)
		for i := 0; i < 60; i++ {
			worst = append(worst, fmt.Sprintf("kind%02dlongprefix: %s", i, strings.Repeat("Z", 150)))
		}
		gotWorst := o.header(Collected{Root: "/proj", Dropped: worst}, "agy", "2026-11-21")
		var leftLine string
		for _, ln := range strings.Split(gotWorst, "\n") {
			if strings.HasPrefix(ln, "Left out: ") {
				leftLine = ln
				break
			}
		}
		if leftLine == "" {
			t.Fatalf("missing Left out line:\n%s", gotWorst)
		}
		if len(leftLine) > maxDroppedHeaderBytes || !utf8.ValidString(leftLine) {
			t.Errorf("full Left out line exceeded %d bytes or broke UTF-8: len=%d line=%q", maxDroppedHeaderBytes, len(leftLine), leftLine)
		}
	})

	t.Run("scrubs home path and secret crossing sample boundary", func(t *testing.T) {
		boundaryHome := filepath.Join(t.TempDir(), "home-boundary-marker")
		oBoundary := Options{Home: boundaryHome}
		ghTok := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
		got := oBoundary.header(Collected{
			Root: "/proj",
			Dropped: []string{
				"transcript " + strings.Repeat("a", 85) + boundaryHome + "/nested/file",
				"trail " + strings.Repeat("b", 80) + ghTok,
			},
		}, "agy", "2026-11-21")
		if strings.Contains(got, "home-boundary-marker") {
			t.Errorf("boundaryHome leaked across 100-byte cut:\n%s", got)
		}
		if strings.Contains(got, "gh"+"p_") {
			t.Errorf("secret prefix leaked across 100-byte cut:\n%s", got)
		}
		if !strings.Contains(got, "~") {
			t.Errorf("expected scrubbed ~ in bounded sample, got:\n%s", got)
		}
		if !strings.Contains(got, "[redacted by fyr]") {
			t.Errorf("expected redacted secret marker in header, got:\n%s", got)
		}
		if !strings.Contains(got, "2 (redacted 1, transcript 1): ") {
			t.Errorf("expected per-kind count for redacted+transcript, got:\n%s", got)
		}
	})

	t.Run("many distinct long multi-byte kinds stay bounded", func(t *testing.T) {
		manyKinds := make([]string, 500)
		for i := range manyKinds {
			manyKinds[i] = fmt.Sprintf("種%03d%s: %s", i, strings.Repeat("長", 20), strings.Repeat("語🚀", 50))
		}
		res := formatDroppedHeader(manyKinds)
		if len(res) > maxDroppedHeaderBytes || !utf8.ValidString(res) {
			t.Fatalf("formatDroppedHeader exceeded cap or broke UTF-8: len=%d valid=%v", len(res), utf8.ValidString(res))
		}
		if !strings.HasPrefix(res, "500 (") || !strings.Contains(res, " kinds)") || !strings.Contains(res, "+ 495 more") {
			t.Errorf("unexpected bounded summary for 500 distinct kinds: %q", res)
		}
	})
}

func TestDroppedKindAndSampleHelpers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in, want string
	}{
		{"metrics: err", "metrics"},
		{"transcript antigravity 123", "transcript"},
		{"trail\tfoo", "trail"},
		{"z\n<<<data", "z"},
		{":missing", "unknown"},
		{"   \t\n ", "unknown"},
		{"[redacted by fyr]", "redacted"},
		{"[redacted by fyr] details", "redacted"},
		{strings.Repeat("世", 20), strings.Repeat("世", 10)},
	} {
		if got := droppedKind(tc.in); got != tc.want {
			t.Errorf("droppedKind(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := formatDroppedSample("  \n\t "); got != "(empty)" {
		t.Errorf("empty sample = %q, want (empty)", got)
	}
	if got := formatDroppedSample("a\n  b\t c"); got != "a b c" {
		t.Errorf("collapsed sample = %q", got)
	}
	long := formatDroppedSample(strings.Repeat("🚀", 30))
	if len(long) > maxDroppedSampleBytes || !utf8.ValidString(long) || !strings.HasSuffix(long, "...") {
		t.Errorf("truncated emoji sample = %q (len=%d, valid=%v)", long, len(long), utf8.ValidString(long))
	}
	invalidShort := formatDroppedSample("ok\xff")
	if !utf8.ValidString(invalidShort) || strings.HasSuffix(invalidShort, "...") {
		t.Errorf("invalid short sample = %q", invalidShort)
	}
}

func TestValidProposalAndSectionOptionalDigestMeta(t *testing.T) {
	t.Parallel()

	o := Options{Home: "/home/tester"}

	t.Run("valid-optional-fields-accepted-and-rendered", func(t *testing.T) {
		raw := proposal{
			Title:             "Tighten grep skill",
			Kind:              "rule",
			Target:            "harness",
			File:              "skills/fyr-auto/SKILL.md",
			Text:              "Always use fyr search first.",
			Evidence:          "daily_digest",
			SignalID:          "sig:global:search_grep_low",
			ReportDate:        "2026-11-20",
			ActionScope:       "AUTO_SKILL",
			RecommendedAction: "Update skills/fyr-auto/SKILL.md",
		}
		got, ok := o.validProposal(raw)
		if !ok {
			t.Fatalf("validProposal rejected valid proposal")
		}
		if got.SignalID != "sig:global:search_grep_low" || got.ReportDate != "2026-11-20" || got.ActionScope != "auto_skill" || got.RecommendedAction != "Update skills/fyr-auto/SKILL.md" {
			t.Fatalf("validProposal = %+v", got)
		}
		sec := o.section(got)
		for _, want := range []string{
			"Target: harness   Kind: rule   File: skills/fyr-auto/SKILL.md\n",
			"Signal: sig:global:search_grep_low\n",
			"ReportDate: 2026-11-20\n",
			"ActionScope: auto_skill\n",
			"RecommendedAction: Update skills/fyr-auto/SKILL.md\n",
			"\n    Always use fyr search first.\n\nEvidence: daily_digest\n",
		} {
			if !strings.Contains(sec, want) {
				t.Errorf("section missing %q:\n%s", want, sec)
			}
		}
	})

	t.Run("invalid-optional-fields-ignored-safely", func(t *testing.T) {
		raw := proposal{
			Title:             "Keep safe",
			Kind:              "rule",
			Target:            "project",
			File:              "AGENTS.md",
			Text:              "Check status.",
			Evidence:          "metrics",
			SignalID:          "not-a-signal",
			ReportDate:        "2026/11/20",
			ActionScope:       "arbitrary_scope",
			RecommendedAction: "first\n## Forged",
		}
		got, ok := o.validProposal(raw)
		if !ok {
			t.Fatalf("validProposal rejected proposal with invalid optional fields")
		}
		if got.SignalID != "" || got.ReportDate != "" || got.ActionScope != "" || got.RecommendedAction != "first ## Forged" {
			t.Fatalf("invalid fields not sanitized: %+v", got)
		}
		sec := o.section(got)
		for _, bad := range []string{"Signal:", "ReportDate:", "ActionScope:", "\n## Forged"} {
			if strings.Contains(sec, bad) {
				t.Errorf("section kept invalid %q:\n%s", bad, sec)
			}
		}
	})

	t.Run("omitted-optional-fields-preserve-legacy-output", func(t *testing.T) {
		raw := proposal{
			Title:    "Legacy shape",
			Kind:     "rule",
			Target:   "project",
			File:     "AGENTS.md",
			Text:     "Run go vet.",
			Evidence: "seen twice",
		}
		got, ok := o.validProposal(raw)
		if !ok {
			t.Fatal("validProposal failed")
		}
		want := "Target: project   Kind: rule   File: AGENTS.md\n\n    Run go vet.\n\nEvidence: seen twice\n"
		if sec := o.section(got); sec != want {
			t.Errorf("legacy section = %q, want %q", sec, want)
		}
	})
}

func TestProposalTargetFileDedupe(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()
	recent := time.Now().Add(-24 * time.Hour)
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return recent }}

	// 1. Open scoped auto_skill harness proposal on rules/go-review.md blocks unscoped & auto_skill, NOT operator_code.
	if _, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: projA,
		Title: "Auto, harness — tighten go-review",
		Body:  strings.NewReader("Target: harness\nFile: rules/go-review.md\nActionScope: auto_skill\n\n    Skill rule."),
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Open unscoped project proposal on AGENTS.md in projA blocks scoped/unscoped in projA, NOT projB.
	if _, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: projA,
		Title: "Dream, project — document vet in AGENTS.md",
		Body:  strings.NewReader("Dream of ~/a, 2026-11-30.\n\nTarget: project   Kind: rule   File: AGENTS.md\n\n    Run vet."),
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Rejected proposal on skills/beta/SKILL.md does NOT block a fresh proposal with a different title.
	if _, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "rejected", Project: projA,
		Title: "Dream, harness — rejected wording change for beta",
		Body:  strings.NewReader("Target: harness   Kind: skill   File: skills/beta/SKILL.md\n\n    Rejected."),
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Generic root File: skills/ does NOT populate fileTargets.
	if _, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: projA,
		Title: "Dream, harness — generic skill note",
		Body:  strings.NewReader("Target: harness   Kind: skill   File: skills/\n\n    Generic."),
	}); err != nil {
		t.Fatal(err)
	}

	cands := []brain.Proposal{
		// Blocked: unscoped wildcard matches open auto_skill on rules/go-review.md
		{Title: "Dream, harness — unrelated go-review title", Body: "Target: harness   Kind: rule   File: `./rules/Go-Review.md/`\n\n    Unscoped."},
		// Blocked: exact actionScope auto_skill on rules/go-review.md
		{Title: "Dream, harness — another auto_skill go-review", Body: "Target: harness   Kind: rule   File: rules/go-review.md\nActionScope: auto_skill\n\n    Same scope."},
		// Kept: distinct actionScope operator_code does NOT collide with auto_skill
		{Title: "Dream, harness — go-review code fix", Body: "Target: harness   Kind: rule   File: rules/go-review.md\nActionScope: operator_code\n\n    Distinct scope."},
		// Blocked: same project projA + normalized AGENTS.md (even with ActionScope: operator_rule against unscoped open)
		{Title: "Dream, project — completely different AGENTS title", Body: "Target: project   Kind: rule   File: ./agents.md/\nActionScope: operator_rule\n\n    Same project file."},
		// Kept: rejected proposal on skills/beta/SKILL.md stays title/session-only, does NOT block fresh file proposal
		{Title: "Dream, harness — fresh beta verification checklist", Body: "Target: harness   Kind: skill   File: skills/beta/SKILL.md\n\n    New issue."},
		// Kept: generic skills/ does not over-dedupe
		{Title: "Dream, harness — standalone capability checklist", Body: "Target: harness   Kind: skill   File: skills/\n\n    Distinct."},
	}
	gotA, err := dedupeProposals(home, projA, cands)
	if err != nil {
		t.Fatalf("dedupeProposals(projA): %v", err)
	}
	wantTitlesA := []string{
		"Dream, harness — go-review code fix",
		"Dream, harness — fresh beta verification checklist",
		"Dream, harness — standalone capability checklist",
	}
	if len(gotA) != len(wantTitlesA) {
		t.Fatalf("projA kept %d proposals (%+v), want %d (%v)", len(gotA), gotA, len(wantTitlesA), wantTitlesA)
	}
	for i, w := range wantTitlesA {
		if gotA[i].Title != w {
			t.Errorf("projA got[%d] = %q, want %q", i, gotA[i].Title, w)
		}
	}

	// Same AGENTS.md project proposal in projB MUST be kept (project isolation).
	gotB, err := dedupeProposals(home, projB, []brain.Proposal{
		{Title: "Dream, project — completely different AGENTS title", Body: "Target: project   Kind: rule   File: AGENTS.md\n\n    ProjB."},
	})
	if err != nil || len(gotB) != 1 {
		t.Fatalf("projB AGENTS.md blocked by projA: len=%d err=%v", len(gotB), err)
	}
}

func TestParseProposalMetaHeaderBoundsAndNoOverwrite(t *testing.T) {
	t.Parallel()

	t.Run("body-prose-target-cannot-overwrite-top-header", func(t *testing.T) {
		body := "Dream of ~/repo, 2026-12-01, by agy with no tool granted, from redacted inputs: trail 1.\n" +
			"Left out: 1 (metrics 1): read failed\n\n" +
			"Target: project   Kind: rule   File: AGENTS.md\n" +
			"ActionScope: operator_rule\n\n" +
			"    Quoted body text.\n\n" +
			"Target: harness   Kind: skill   File: skills/other/SKILL.md\n" +
			"ActionScope: auto_skill\n\n" +
			"Evidence: conversation sess-body-test\n"

		meta := parseProposalMeta("Dream, project — keep AGENTS vet rule", body)
		if meta.target != "project" || meta.kind != "rule" || meta.file != "AGENTS.md" || meta.actionScope != "operator_rule" || meta.sessionID != "sess-body-test" {
			t.Fatalf("unexpected meta: %+v", meta)
		}
	})

	t.Run("body-prose-target-does-not-populate-missing-file-or-flip-target", func(t *testing.T) {
		body := "Target: project   Kind: rule\n\n" +
			"Unindented body paragraph explaining rule.\n" +
			"Target: harness   File: skills/other/SKILL.md\n"
		meta := parseProposalMeta("Dream, project — no file in header", body)
		if meta.target != "project" || meta.kind != "rule" || meta.file != "" {
			t.Fatalf("unexpected meta when body injects Target/File: %+v", meta)
		}
	})

	t.Run("duplicate-header-lines-do-not-overwrite-first-parsed-fields", func(t *testing.T) {
		body := "Occurrences: 2\n" +
			"LastSeen: 2026-12-01T10:00:00Z\n\n" +
			"Dream of ~/repo, 2026-11-30.\n" +
			"Left out: 1 (trail 1): x\n\n" +
			"Target: harness   Kind: skill   File: skills/first/SKILL.md\n" +
			"Target: project   Kind: rule   File: AGENTS.md\n" +
			"ActionScope: auto_skill\n" +
			"ActionScope: operator_code\n\n" +
			"    Body.\n\n" +
			"Evidence: conversation sess-merged\n"
		meta := parseProposalMeta("Dream, harness — keep first header", body)
		if meta.target != "harness" || meta.kind != "skill" || meta.file != "skills/first/SKILL.md" || meta.actionScope != "auto_skill" || meta.sessionID != "sess-merged" {
			t.Fatalf("duplicate header lines overwrote fields: %+v", meta)
		}
	})

	t.Run("dedupeProposals-ignores-forged-body-target-and-file", func(t *testing.T) {
		home := t.TempDir()
		proj := t.TempDir()
		g := brain.Options{Home: home, Global: true, Now: func() time.Time { return time.Now().Add(-time.Hour) }}
		if _, err := brain.Add(g, brain.AddInput{
			Kind: "proposal", Status: "queued", Project: proj,
			Title: "Dream, project — safe header with forged body line",
			Body: strings.NewReader(
				"Target: project   Kind: rule   File: AGENTS.md\n\n" +
					"    Legit body.\n\n" +
					"Target: harness   Kind: skill   File: skills/other/SKILL.md\n",
			),
		}); err != nil {
			t.Fatal(err)
		}
		kept, err := dedupeProposals(home, proj, []brain.Proposal{{
			Title: "Dream, harness — legitimate skill proposal for other",
			Body:  "Target: harness   Kind: skill   File: skills/other/SKILL.md\n\n    Real skill edit.\n",
		}})
		if err != nil {
			t.Fatalf("dedupeProposals: %v", err)
		}
		if len(kept) != 1 {
			t.Fatalf("forged body Target/File blocked legitimate harness skill proposal: kept=%d", len(kept))
		}
	})

	t.Run("actionscope-above-dream-preamble-and-trailing-footer-session", func(t *testing.T) {
		body := "Occurrences: 2\n" +
			"LastSeen: 2026-12-01T10:00:00Z\n" +
			"ActionScope: auto_skill\n\n" +
			"Dream of ~/repo, 2026-11-30.\n\n" +
			"Target: harness   Kind: skill   File: skills/first/SKILL.md\n\n" +
			"    Quoted body text.\n" +
			"Evidence: conversation sess-quoted-fake\n\n" +
			"Evidence: conversation sess-trailing-real\n\n" +
			"    [Consolidated duplicates: PROPOSAL-1]\n"
		meta := parseProposalMeta("Dream, harness — keep actionscope and trailing footer", body)
		if meta.target != "harness" || meta.file != "skills/first/SKILL.md" || meta.actionScope != "auto_skill" || meta.sessionID != "sess-trailing-real" {
			t.Fatalf("unexpected meta with ActionScope above Dream preamble: %+v", meta)
		}
		digestBody := "Target: harness\n\nEvidence: conversation sess-quoted-fake\n\nEvidence: daily_digest\n"
		if got := parseProposalMeta("Dream, harness — daily digest footer", digestBody).sessionID; got != "" {
			t.Fatalf("daily_digest footer fell back to quoted conversation session: %q", got)
		}
		otherEvBody := "Target: harness\n\nEvidence: conversation sess-quoted-fake\n\nEvidence: seen twice\n"
		if got := parseProposalMeta("Dream, harness — non-conversation evidence footer", otherEvBody).sessionID; got != "" {
			t.Fatalf("non-conversation Evidence footer fell back to quoted conversation session: %q", got)
		}
		lowerScopeBody := "action_scope: operator_code\n\nDream of ~/repo, 2026-11-30.\n\ntarget: harness   Kind: skill   file: skills/first/SKILL.md\nsignal: sig:global:search_grep_low\n"
		lowerMeta := parseProposalMeta("Dream, harness — lowercase headers", lowerScopeBody)
		if lowerMeta.actionScope != "operator_code" || lowerMeta.target != "harness" || lowerMeta.file != "skills/first/SKILL.md" || lowerMeta.signalID != "sig:global:search_grep_low" {
			t.Fatalf("case-insensitive header parsing failed: %+v", lowerMeta)
		}
		lowerHdr := "Target: harness\nevidence: conversation sess-lower-hdr\n\n    Body.\n"
		if got := parseProposalMeta("Dream, harness — lower header evidence", lowerHdr).sessionID; got != "sess-lower-hdr" {
			t.Fatalf("lowercase header evidence missed session: %q", got)
		}
	})
}

func TestGlobalWorkspaceProposalProjectAndSyncRouting(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	harnessRepo := t.TempDir()
	o := Options{
		Home:        home,
		HarnessRepo: harnessRepo,
		DryRun:      true,
		Now:         func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
	}

	if got := proposalProject(o, search.GlobalWorkspace); got != search.GlobalWorkspace {
		t.Fatalf("proposalProject(GlobalWorkspace) = %q, want %q", got, search.GlobalWorkspace)
	}
	if got := proposalProject(o, "/some/repo"); got != "/some/repo" {
		t.Fatalf("proposalProject(/some/repo) = %q, want /some/repo", got)
	}

	c := Collected{Root: search.GlobalWorkspace, Name: "global"}
	resp := response{
		Proposals: []proposal{
			{
				Target:   "project",
				Kind:     "rule",
				Title:    "Keep workstation BIOS note out of harness DREAM",
				Text:     "Host-specific note.",
				Evidence: "seen in global session",
			},
			{
				Target:   "harness",
				Kind:     "skill",
				File:     "skills/golang/SKILL.md",
				Title:    "Tighten harness golang checklist",
				Text:     "Apply across harness.",
				Evidence: "seen in global session",
			},
		},
	}
	nProps, _, err := o.writeCounts(t.TempDir(), c, resp, "agy", o.Now())
	if err != nil {
		t.Fatalf("writeCounts(GlobalWorkspace): %v", err)
	}
	if nProps != 2 {
		t.Fatalf("nProps = %d, want 2", nProps)
	}

	recs, err := brain.List(brain.Options{Home: home, Global: true}, brain.ListFilter{Kind: "proposal"})
	if err != nil {
		t.Fatalf("brain.List: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("stored proposals = %d, want 2: %+v", len(recs), recs)
	}
	for _, r := range recs {
		if r.Project != search.GlobalWorkspace {
			t.Errorf("proposal %s (%q) Project = %q, want %q", r.ID, r.Title, r.Project, search.GlobalWorkspace)
		}
	}

	harnessProp := brain.Proposal{
		Title: "Dream, harness — Tighten harness golang checklist",
		Body:  "Target: harness   Kind: skill   File: skills/golang/SKILL.md\n\n    Body.\n",
	}
	projectProp := brain.Proposal{
		Title: "Dream, project — Keep workstation BIOS note out of harness DREAM",
		Body:  "Target: project   Kind: rule\n\n    Body.\n",
	}
	if got := o.dreamSyncTargetRoot(search.GlobalWorkspace, harnessProp); got != harnessRepo {
		t.Errorf("dreamSyncTargetRoot(GlobalWorkspace, harness) = %q, want %q", got, harnessRepo)
	}
	if got := o.dreamSyncTargetRoot(search.GlobalWorkspace, projectProp); got != "" {
		t.Errorf("dreamSyncTargetRoot(GlobalWorkspace, project) = %q, want empty", got)
	}
}
