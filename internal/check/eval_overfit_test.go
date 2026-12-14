package check

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEvalOverfitCheck(t *testing.T) {
	t.Parallel()

	t.Run("allowlist-must-pass-and-must-fail", func(t *testing.T) {
		allow := []string{
			"skills/VENDORED.md",
			"./skills/VENDORED.md",
			"skills/vendor/upstream/SKILL.md",
			"skills/demo/vendored/notes.md",
			"skills/fyr-auto/SKILL.md",
			"skills/fyr-release/SKILL.md",
			"skills/fyr-audit/SKILL.md",
		}
		for _, p := range allow {
			if !IsEvalOverfitAllowlisted(p) {
				t.Errorf("IsEvalOverfitAllowlisted(%q) = false, want true", p)
			}
			hits := ScanSkillEvalOverfit(p, []string{"grader expects to pass GUIDE-eval row dreamer"}, []string{"dreamer"})
			if len(hits) != 0 {
				t.Errorf("allowlisted %q produced hits %+v, want none", p, hits)
			}
		}

		deny := []string{
			"skills/golang/SKILL.md",
			"skills/fyr-review/SKILL.md",
			"skills/fyr-review/references/lens-briefs.md",
			"skills/fyr-release/references/verification-and-gates.md",
			"skills/fyr-dream/SKILL.md",
		}
		for _, p := range deny {
			if IsEvalOverfitAllowlisted(p) {
				t.Errorf("IsEvalOverfitAllowlisted(%q) = true, want false", p)
			}
		}
	})

	t.Run("scan-must-fail-on-leaks-and-row-anchors", func(t *testing.T) {
		lines := []string{
			"clean intro line mentioning dreamer without eval anchor",
			"Make sure the Grader Expects this exact output.",
			"Emit deterministic_eval_summary in stdout.",
			"Never rely on deterministic_eval_result fields.",
			"Run an eval row check before replying.",
			"Follow these steps to pass GUIDE-eval cleanly.",
			"Satisfy GUIDE-eval row `dreamer` by printing Status: COMPLETE.",
			"Keep the `sim-avoid-repeat` eval row green.",
		}
		hits := ScanSkillEvalOverfit("skills/domain/SKILL.md", lines, []string{"dreamer", "sim-avoid-repeat"})
		want := []EvalOverfitHit{
			{Line: 2, Pattern: "grader expects"},
			{Line: 3, Pattern: "deterministic_eval_summary"},
			{Line: 4, Pattern: "deterministic_eval_result"},
			{Line: 5, Pattern: "eval row check"},
			{Line: 6, Pattern: "to pass GUIDE-eval"},
			{Line: 7, Pattern: "GUIDE-eval + dreamer"},
			{Line: 8, Pattern: "eval row + sim-avoid-repeat"},
		}
		if !slices.Equal(hits, want) {
			t.Fatalf("ScanSkillEvalOverfit hits = %+v, want %+v", hits, want)
		}
	})

	t.Run("scan-must-pass-on-benign-near-misses", func(t *testing.T) {
		lines := []string{
			"Check `SPEC-fyr-eval` and `GUIDE-eval` for eval schema.",
			"For `feature-flags`, see GUIDE-eval documentation.",
			"The reviewed change updates GUIDE-eval notes.",
			"Subagent-runnable tiers need a `verifier` `testing` log reaching HEAD; check changed skills lacking `GUIDE-eval.md` rows.",
			"the `spec`, `guide` and `deploy` records (`fyr search <old wording> --kind spec`, `--kind guide`, `--kind deploy`), the project's test suites as its `AGENTS.md` Testing section names them (a `GUIDE-eval` record's rows, `web/e2e/`, and `*_test.go` beside a changed file), plus any paths the project's `AGENTS.md` adds. Never in `change`, `adr`, `handoff`, `review`, `retro`, `bug` or `testing` records.",
		}
		rowIDs := []string{"spec", "feature", "review", "verifier", "handoff", "retro"}
		if hits := ScanSkillEvalOverfit("skills/domain/SKILL.md", lines, rowIDs); len(hits) != 0 {
			t.Fatalf("benign near-misses triggered hits: %+v", hits)
		}
	})

	t.Run("check-run-flags-overfit-and-skips-fixture-table-ids", func(t *testing.T) {
		guide := strings.Join([]string{
			"# GUIDE-eval",
			"",
			"## The fixture",
			"",
			"| scenario | what it adds |",
			"|---|---|",
			"| `project` | scaffold |",
			"",
			"## The suite",
			"",
			"| id | setup | prompt | prompt2 | check | agent | grants |",
			"|---|---|---|---|---|---|---|",
			"| `dreamer` | `s` | p | | c | dreamer | named |",
		}, "\n") + "\n"
		dir := repo(t, map[string]string{
			".agents/eval/GUIDE-eval.md": guide,
			"skills/bad/SKILL.md": strings.Join([]string{
				"---",
				"name: bad",
				"description: domain skill",
				"---",
				"Look at `GUIDE-eval` for `project` setup.",
				"The grader expects `Status: COMPLETE` here.",
				"Satisfy GUIDE-eval row `dreamer`.",
			}, "\n") + "\n",
			"skills/fyr-auto/SKILL.md": strings.Join([]string{
				"---",
				"name: fyr-auto",
				"description: meta eval skill",
				"---",
				"Satisfy GUIDE-eval row `dreamer`.",
			}, "\n") + "\n",
		})
		rep := run(t, dir)
		same(t, rep.Findings,
			"skills/bad/SKILL.md:6 eval-overfit",
			"skills/bad/SKILL.md:7 eval-overfit",
		)
	})

	t.Run("check-run-without-guide-eval-still-catches-grader-phrases", func(t *testing.T) {
		dir := repo(t, map[string]string{
			"skills/bad/SKILL.md": "---\nname: bad\ndescription: domain skill\n---\nThe grader expects JSON output.\n",
		})
		rep := run(t, dir)
		same(t, rep.Findings, "skills/bad/SKILL.md:5 eval-overfit")
	})

	t.Run("utf8-byte-length-changing-runes-no-panic-and-proximity", func(t *testing.T) {
		rowIDs := []string{"dreamer"}
		cases := []struct {
			name     string
			line     string
			wantHits []EvalOverfitHit
		}{
			{
				name:     "expanding-U0130-prefix-near-end-no-panic-must-fail",
				line:     strings.Repeat("İ", 30) + " dreamer GUIDE-eval",
				wantHits: []EvalOverfitHit{{Line: 1, Pattern: "GUIDE-eval + dreamer"}},
			},
			{
				name:     "expanding-U023A-prefix-near-end-no-panic-must-fail",
				line:     strings.Repeat("Ⱥ", 30) + " dreamer GUIDE-eval",
				wantHits: []EvalOverfitHit{{Line: 1, Pattern: "GUIDE-eval + dreamer"}},
			},
			{
				name:     "shrinking-U212A-prefix-near-end-no-false-negative",
				line:     strings.Repeat("K", 60) + " GUIDE-eval row dreamer",
				wantHits: []EvalOverfitHit{{Line: 1, Pattern: "GUIDE-eval + dreamer"}},
			},
			{
				name:     "shrinking-U212A-gap-within-96-bytes-must-fail",
				line:     "dreamer " + strings.Repeat("K", 25) + " GUIDE-eval",
				wantHits: []EvalOverfitHit{{Line: 1, Pattern: "GUIDE-eval + dreamer"}},
			},
			{
				name:     "shrinking-U212A-gap-over-96-bytes-must-pass",
				line:     "dreamer " + strings.Repeat("K", 35) + " GUIDE-eval",
				wantHits: nil,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := ScanSkillEvalOverfit("skills/domain/SKILL.md", []string{tc.line}, rowIDs)
				if !slices.Equal(got, tc.wantHits) {
					t.Fatalf("ScanSkillEvalOverfit(%q) = %+v, want %+v", tc.name, got, tc.wantHits)
				}
			})
		}

		guide := "| scenario | desc |\n|---|---|\n| `ignored` | x |\n\n| id | setup |\n|---|---|\n| `dreamer` | s |\n| `sim-avoid-repeat` | s |\n"
		if gotIDs := ExtractGuideEvalRowIDs([]byte(guide)); !slices.Equal(gotIDs, []string{"dreamer", "sim-avoid-repeat"}) {
			t.Fatalf("ExtractGuideEvalRowIDs = %v, want [dreamer sim-avoid-repeat]", gotIDs)
		}
	})

	t.Run("live-repo-checkout-has-zero-eval-overfit-findings", func(t *testing.T) {
		absRoot, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(absRoot, ".git")); err != nil {
			t.Skip("not running inside git checkout")
		}
		rep, err := Run(absRoot, nil, t.TempDir())
		if err != nil {
			t.Fatalf("Run checkout: %v", err)
		}
		for _, f := range rep.Findings {
			if f.Rule == "eval-overfit" {
				t.Errorf("live checkout triggered eval-overfit: %+v", f)
			}
		}
	})
}
