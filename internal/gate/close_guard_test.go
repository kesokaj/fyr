package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
)

func closeDateNow(year, month, day int) func() time.Time {
	return func() time.Time {
		return time.Date(year, time.Month(month), day, 12, 0, 0, 0, time.UTC)
	}
}

func assertCloseOutcome(t *testing.T, err error, wantRefuse bool, wantSubstrs ...string) {
	t.Helper()
	if wantRefuse {
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused, got %v", err)
		}
		for _, sub := range wantSubstrs {
			if !strings.Contains(err.Error(), sub) {
				t.Fatalf("error %q missing %q", err.Error(), sub)
			}
		}
		return
	}
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
}

func TestCloseKickoffGuardTagsAndDates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	runGit(t, repo, "tag", "v9.2.0")
	nov20 := closeDateNow(2026, 11, 20)
	nov23 := closeDateNow(2026, 11, 23)
	if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: nov20}); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	cases := []struct {
		name       string
		now        func() time.Time
		body       string
		wantRefuse bool
		wantSub    []string
	}{
		{
			name: "no kickoff section passes",
			now:  nov20,
			body: "Summary line only.\n\n## Next Steps\n\n1. Run /fyr-preflight v9.2.0 later.\n",
		},
		{
			name: "never inline clause hides existing tag and future date",
			now:  nov20,
			body: "## Kickoff\n\n```text\nProject: /repo. Do Phase 1.\nStanding approvals (closed set): tests. Never: /fyr-preflight v9.2.0; earliest 2026-11-23.\nDone when: go test passes.\n```\n",
		},
		{
			name: "never multiline bullet list hides existing tag and future date",
			now:  nov20,
			body: "## Kickoff\n\nNever:\n- /fyr-preflight v9.2.0\n- earliest 2026-11-23\nDone when: go test passes.\n",
		},
		{
			name:       "never on same line before Done when still checks Done when",
			now:        nov20,
			body:       "## Kickoff\n\nStanding approvals: tests. Never: /fyr-preflight v9.3.0. Done when: /fyr-preflight v9.2.0\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0", "git tag"},
		},
		{
			name:       "actionable line after standalone Never is not swallowed",
			now:        nov20,
			body:       "## Kickoff\n\nNever: /fyr-preflight v9.3.0\n/fyr-preflight v9.2.0\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0"},
		},
		{
			name: "quoted prose tag passes",
			now:  nov20,
			body: "## Kickoff\n\nDone when: note \"newest tag v9.2.0,\" and \"release tag v9.2.0\" without tagging.\n",
		},
		{
			name:       "actionable preflight existing tag refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: run `/fyr-preflight v9.2.0`.\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0", "git tag"},
		},
		{
			name:       "actionable release existing tag refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: run `/fyr-release v9.2.0`.\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0", "git tag"},
		},
		{
			name:       "never on same line before Done when still checks Done when for fyr-release",
			now:        nov20,
			body:       "## Kickoff\n\nStanding approvals: tests. Never: /fyr-release v9.3.0. Done when: /fyr-release v9.2.0\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0", "git tag"},
		},
		{
			name: "never clause hides fyr-release existing tag",
			now:  nov20,
			body: "## Kickoff\n\nStanding approvals: tests. Never: /fyr-release v9.2.0.\nDone when: go test passes.\n",
		},
		{
			name: "actionable release untagged passes",
			now:  nov20,
			body: "## Kickoff\n\nDone when: run `/fyr-release v9.3.0`.\n",
		},
		{
			name:       "actionable git tag -a existing refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: git tag -a v9.2.0\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0"},
		},
		{
			name:       "actionable cut existing tag refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: cut v9.2.0\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0"},
		},
		{
			name:       "actionable release tag existing refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: release tag v9.2.0\n",
			wantRefuse: true,
			wantSub:    []string{"v9.2.0"},
		},
		{
			name: "actionable preflight untagged passes",
			now:  nov20,
			body: "## Kickoff\n\nDone when: run `/fyr-preflight v9.3.0`.\n",
		},
		{
			name:       "non-never future earliest date refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: execute phase (earliest 2026-11-23).\n",
			wantRefuse: true,
			wantSub:    []string{"2026-11-23", "2026-11-20"},
		},
		{
			name:       "past earliest followed by future earliest refuses",
			now:        nov20,
			body:       "## Kickoff\n\nDone when: step A (earliest 2026-11-10) and step B (earliest 2026-11-23).\n",
			wantRefuse: true,
			wantSub:    []string{"2026-11-23", "2026-11-20"},
		},
		{
			name: "non-never earliest date equal to today passes",
			now:  nov23,
			body: "## Kickoff\n\nDone when: execute phase (earliest 2026-11-23).\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			_, err := Close(ctx, CloseOptions{
				Dir:   repo,
				Home:  home,
				Title: "guard-test",
				Body:  tc.body,
				Now:   tc.now,
			})
			assertCloseOutcome(t, err, tc.wantRefuse, tc.wantSub...)
		})
	}

	if got := tagDirectiveRe.FindString("/fyr-release v9.2.0"); got != "/fyr-release v9.2.0" {
		t.Fatalf("tagDirectiveRe match for /fyr-release = %q, want %q", got, "/fyr-release v9.2.0")
	}
	if got := tagDirectiveRe.FindString("/fyr-preflight v9.2.0"); got != "/fyr-preflight v9.2.0" {
		t.Fatalf("tagDirectiveRe match for /fyr-preflight = %q, want %q", got, "/fyr-preflight v9.2.0")
	}
}

func TestCloseKickoffGuardOpenPlanEarliest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home := t.TempDir()
	nov20 := closeDateNow(2026, 11, 20)
	nov23 := closeDateNow(2026, 11, 23)
	if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: home, Now: nov20}); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	openBody := "# Plan — release schedule\n\n## Phases\n\n" +
		"### Phase 1 — Setup\n- [ ] Prepare fixtures\n\n" +
		"### Phase 7 — Release (after: Phase 1)\n- [ ] Cut v9.3.0 release — verify: go test (earliest 2026-11-23)\n"
	planID, err := brain.Add(
		brain.Options{Home: home, Dir: repo, Now: nov20},
		brain.AddInput{Kind: "plan", Title: "Release schedule", Body: strings.NewReader(openBody)},
	)
	if err != nil {
		t.Fatalf("seed plan: %v", err)
	}

	t.Run("refuses when kickoff schedules future phase by phase label", func(t *testing.T) {
		body := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do Phase 7 only.\n"
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "p7", Body: body, Now: nov20})
		assertCloseOutcome(t, err, true, planID, "Phase 7", "2026-11-23", "2026-11-20")
	})

	t.Run("refuses when kickoff schedules future phase by box text", func(t *testing.T) {
		body := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do: Cut v9.3.0 release.\n"
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "box", Body: body, Now: nov20})
		assertCloseOutcome(t, err, true, planID, "Phase 7", "2026-11-23", "2026-11-20")
	})

	t.Run("passes when kickoff schedules earlier phase without future date", func(t *testing.T) {
		body := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do Phase 1 — Setup only.\nNever: Phase 7.\n"
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "p1", Body: body, Now: nov20})
		assertCloseOutcome(t, err, false)
	})

	t.Run("passes when today reaches earliest date", func(t *testing.T) {
		body := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do Phase 7 only.\n"
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "p7-ready", Body: body, Now: nov23})
		assertCloseOutcome(t, err, false)
	})

	t.Run("passes when future box is already ticked", func(t *testing.T) {
		ticked := strings.Replace(openBody, "- [ ] Cut v9.3.0 release", "- [x] Cut v9.3.0 release", 1)
		if err := brain.Edit(brain.Options{Home: home, Dir: repo, Now: nov20}, brain.EditInput{ID: planID, Body: strings.NewReader(ticked)}); err != nil {
			t.Fatalf("edit plan: %v", err)
		}
		body := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do Phase 7 only.\n"
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "p7-ticked", Body: body, Now: nov20})
		assertCloseOutcome(t, err, false)
	})
}

func TestUnwrapKickoffFenceMixedProseAndPureOuter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "pure backtick outer fence unwraps",
			in:   "\n```text\nDo Phase 1.\nNever: /fyr-release v1.0.0\n```\n  ",
			want: "Do Phase 1.\nNever: /fyr-release v1.0.0",
		},
		{
			name: "pure tilde outer fence with whitespace around it unwraps",
			in:   "\n\n  ~~~md\nDo Phase 2.\n~~~\n\t\n",
			want: "Do Phase 2.",
		},
		{
			name: "four-backtick outer fence containing inner three-backtick fence unwraps",
			in:   "````md\n```bash\necho hi\n```\n````",
			want: "```bash\necho hi\n```",
		},
		{
			name: "plain prose without fence returns trimmed",
			in:   "  Plain kickoff prose.\nLine two.  ",
			want: "Plain kickoff prose.\nLine two.",
		},
		{
			name: "prose before embedded fence preserved intact",
			in:   "Project: /repo.\n\n```bash\ngo test ./...\n```\n",
			want: "Project: /repo.\n\n```bash\ngo test ./...\n```",
		},
		{
			name: "trailing prose after closing fence preserved intact",
			in:   "```text\nSafe command\n```\n\nDone when: /fyr-release v9.2.0\n",
			want: "```text\nSafe command\n```\n\nDone when: /fyr-release v9.2.0",
		},
		{
			name: "prose before and after embedded fence preserved intact",
			in:   "Intro line.\n```bash\necho ok\n```\nDone when: /fyr-release v9.2.0\n",
			want: "Intro line.\n```bash\necho ok\n```\nDone when: /fyr-release v9.2.0",
		},
		{
			name: "two consecutive fences preserved intact",
			in:   "```\nfirst\n```\n\n```\nsecond\n```",
			want: "```\nfirst\n```\n\n```\nsecond\n```",
		},
		{
			name: "unclosed opening fence preserved intact",
			in:   "```text\nhello\nworld",
			want: "```text\nhello\nworld",
		},
		{
			name: "inline backtick code span on first line plus embedded fence preserved intact",
			in:   "```/fyr-release v9.2.0``` is disallowed.\n\n```bash\ngo test ./...\n```",
			want: "```/fyr-release v9.2.0``` is disallowed.\n\n```bash\ngo test ./...\n```",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := unwrapKickoffFence(tc.in); got != tc.want {
				t.Fatalf("unwrapKickoffFence(%q):\ngot:  %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCloseGuardUnclosedFenceEOF(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	runGit(t, repo, "tag", "v9.2.0")
	nov20 := closeDateNow(2026, 11, 20)
	if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: nov20}); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	t.Run("extractKickoffSection rescans after unclosed fence at EOF", func(t *testing.T) {
		t.Parallel()
		body := "## Notes\n```markdown\nexample\n## Kickoff\n\nDone when: /fyr-release v9.2.0\n"
		got := extractKickoffSection(body)
		if !strings.Contains(got, "/fyr-release v9.2.0") {
			t.Fatalf("extractKickoffSection(unclosed fence) = %q, want /fyr-release v9.2.0", got)
		}
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: t.TempDir(), Title: "unclosed-kickoff", Body: body, Now: nov20})
		assertCloseOutcome(t, err, true, "v9.2.0", "git tag")
	})

	t.Run("extractKickoffSection rescans across chained unclosed fences at EOF", func(t *testing.T) {
		t.Parallel()
		body := "```markdown\n~~~\n## Kickoff\nDone when: /fyr-release v9.2.0\n"
		got := extractKickoffSection(body)
		if !strings.Contains(got, "/fyr-release v9.2.0") {
			t.Fatalf("extractKickoffSection(chained unclosed fences) = %q, want /fyr-release v9.2.0", got)
		}
	})

	t.Run("extractKickoffSection ignores ## Kickoff inside closed fence", func(t *testing.T) {
		t.Parallel()
		body := "## Notes\n```markdown\n## Kickoff\nDone when: /fyr-release v9.2.0\n```\n"
		if got := extractKickoffSection(body); got != "" {
			t.Fatalf("extractKickoffSection(closed fence) = %q, want empty", got)
		}
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: t.TempDir(), Title: "closed-fence-example", Body: body, Now: nov20})
		assertCloseOutcome(t, err, false)
	})

	t.Run("checkOpenPlansEarliest inspects plans with unclosed fence hiding future earliest box", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		unclosedBody := "# Plan — unclosed fence\n\n## Phases\n\n" +
			"```markdown\n" +
			"### Phase 7 — Release\n" +
			"- [ ] Cut v9.3.0 release (earliest 2026-11-23)\n"
		planID, err := brain.Add(
			brain.Options{Home: home, Dir: repo, Now: nov20},
			brain.AddInput{Kind: "plan", Title: "Unclosed fence plan", Body: strings.NewReader(unclosedBody)},
		)
		if err != nil {
			t.Fatalf("seed plan: %v", err)
		}
		kickoff := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do Phase 7 only.\n"
		_, err = Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "unclosed-plan-earliest", Body: kickoff, Now: nov20})
		assertCloseOutcome(t, err, true, planID, "Phase 7", "2026-11-23", "2026-11-20")
	})

	t.Run("checkOpenPlansEarliest ignores future earliest box inside closed fence", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		closedBody := "# Plan — closed fence\n\n## Phases\n\n" +
			"### Phase 1 — Setup\n- [ ] Do setup\n\n" +
			"```markdown\n" +
			"### Phase 7 — Example\n" +
			"- [ ] Cut v9.3.0 release (earliest 2026-11-23)\n" +
			"```\n"
		planID, err := brain.Add(
			brain.Options{Home: home, Dir: repo, Now: nov20},
			brain.AddInput{Kind: "plan", Title: "Closed fence plan", Body: strings.NewReader(closedBody)},
		)
		if err != nil {
			t.Fatalf("seed plan: %v", err)
		}
		kickoff := "## Kickoff\n\nProject: /repo. Run fyr resume (plan " + planID + "); do Phase 7 only.\n"
		_, err = Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "closed-plan-earliest", Body: kickoff, Now: nov20})
		assertCloseOutcome(t, err, false)
	})

	t.Run("extractKickoffSection skips closed inner fence under unclosed outer fence in linear time", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		for n := 203; n >= 4; n-- {
			b.WriteString(strings.Repeat("`", n))
			b.WriteByte('\n')
		}
		b.WriteString("```text\n## Kickoff\nIgnored example\n```\n## Kickoff\nDone when: /fyr-release v9.2.0\n")
		got := extractKickoffSection(b.String())
		if !strings.Contains(got, "/fyr-release v9.2.0") || strings.Contains(got, "Ignored example") {
			t.Fatalf("extractKickoffSection(nested+decreasing) = %q, want real kickoff only", got)
		}
	})

	t.Run("checkOpenPlansEarliest fails closed on corrupt brain.db when kickoff references a plan", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dbPath := brain.Path(home)
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, []byte("not a sqlite database"), 0o600); err != nil {
			t.Fatal(err)
		}
		refKickoff := "## Kickoff\n\nProject: /repo. Run fyr resume (plan PLAN-2026-11-20-1000-demo); do Phase 1 only.\n"
		_, err := Close(ctx, CloseOptions{Dir: repo, Home: home, Title: "corrupt-brain-ref", Body: refKickoff, Now: nov20})
		assertCloseOutcome(t, err, true, "cannot inspect referenced plan in brain.db")

		noRefKickoff := "## Kickoff\n\nProject: /repo. Nothing queued.\n"
		if err := checkOpenPlansEarliest(home, repo, noRefKickoff, "2026-11-20"); err != nil {
			t.Fatalf("checkOpenPlansEarliest(no plan ref) = %v, want nil", err)
		}
	})
}
