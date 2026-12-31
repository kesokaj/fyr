package fyr_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func readSkill(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// section returns the text from the heading line that starts with head up to
// the next heading of the same or a higher level.
func section(t *testing.T, text, head string) string {
	t.Helper()
	i := strings.Index(text, "\n"+head)
	if i < 0 {
		t.Fatalf("no heading %q", head)
	}
	rest := text[i+1:]
	level := len(head) - len(strings.TrimLeft(head, "#"))
	next := regexp.MustCompile(`(?m)^#{1,` + string(rune('0'+level)) + `} `)
	if loc := next.FindStringIndex(rest[len(head):]); loc != nil {
		return rest[:len(head)+loc[0]]
	}
	return rest
}

// TestPushStepsRunTheTrailerCheck: BUG-177's rule graduated into a script
// (plan 2026-10-25-harness-audit-fix D13); both skills that push run it
// before the push, by its installed path.
func TestPushStepsRunTheTrailerCheck(t *testing.T) {
	t.Parallel()
	for path, head := range map[string]string{
		"skills/fyr-handoff/SKILL.md": "## Step 6",
		"skills/fyr-release/SKILL.md": "## Step 6",
	} {
		step := section(t, readSkill(t, path), head)
		if !strings.Contains(step, "scripts/check-trailers.sh") || !strings.Contains(step, "~/.gemini/config/skills/fyr-handoff") {
			t.Errorf("%s %s does not run check-trailers.sh by its installed path", path, head)
		}
		run, push := strings.Index(step, "check-trailers.sh"), strings.LastIndex(step, "push")
		if run < 0 || push < run {
			t.Errorf("%s %s: the trailer check must come before the push", path, head)
		}
	}
}

// TestWorkflowSkillsCarryNoStaleNames pins structural format contracts (ADR-062
// agent paths, one Session form, folded feedback-log retirement under ADR-537 D6,
// retired fyr-harness-audit under ADR-542, and research/spec/requirements
// ownership boundaries).
func TestWorkflowSkillsCarryNoStaleNames(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("skills/fyr-feedback-log/SKILL.md"); !os.IsNotExist(err) {
		t.Errorf("skills/fyr-feedback-log/SKILL.md must be removed after folding into fyr-project-memory (err=%v)", err)
	}
	if _, err := os.Stat("skills/fyr-harness-audit/SKILL.md"); !os.IsNotExist(err) {
		t.Errorf("skills/fyr-harness-audit/SKILL.md must be removed after retiring into fyr-audit (err=%v)", err)
	}
	if _, err := os.Stat("skills/fyr-preflight/SKILL.md"); !os.IsNotExist(err) {
		t.Errorf("skills/fyr-preflight/SKILL.md must be removed after renaming to fyr-release (err=%v)", err)
	}
	gone := map[string][]string{
		"skills/fyr-retro/SKILL.md":                   {"`agents/<name>.md`", "`.agents/agents/<name>.md`", "fyr-feedback-log"},
		"skills/fyr-audit/references/harness-pack.md": {"derive.go", "`agents/*.md`", "fyr-feedback-log", "fyr-harness-audit"},
		"skills/fyr-handoff/SKILL.md":                 {"Resume Protocol", "either vendor", "Session ID", "fyr-feedback-log"},
		"skills/fyr-dream/SKILL.md":                   {"fyr-feedback-log"},
		"skills/fyr-project-memory/SKILL.md":          {"fyr-feedback-log"},
		"skills/fyr-review/SKILL.md":                  {"fyr-harness-audit"},
		"skills/fyr-release/SKILL.md":                 {"fyr-preflight", "preflight_gate.py", "preflight.lock", "max-parents=0"},
		"skills/fyr-swarm/SKILL.md":                   {"VET_FIRST", "EXECUTE_IMPROVED_PROMPT", "SkillDigests", "ImprovedPrompt", "`deny` (`[COORDINATOR_GUARD]`)"},
		"context/AGENTS.md":                           {"fyr-feedback-log", "fyr-preflight"},
		"README.md":                                   {"fyr-feedback-log"},
		"features/workflows-and-build-control.md":     {"fyr-feedback-log"},
	}
	for path, words := range gone {
		text := readSkill(t, path)
		for _, w := range words {
			if strings.Contains(text, w) {
				t.Errorf("%s still contains stale reference %q", path, w)
			}
		}
	}
	const form = "<first 8 chars of the conversation id>"
	for _, path := range []string{"skills/fyr-handoff/SKILL.md", "skills/fyr-project-memory/SKILL.md", "skills/fyr-retro/SKILL.md"} {
		if !strings.Contains(readSkill(t, path), form) {
			t.Errorf("%s does not use the one Session form %s", path, form)
		}
	}
	memText := readSkill(t, "skills/fyr-project-memory/SKILL.md")
	for _, want := range []string{
		"When to Log", "When NOT to Log", "Log Format", "Categories", "Signal Types", "Behavior Rules",
		"fyr record add feedback --global", "fyr memory add --type procedural", "rule_ref",
	} {
		if !strings.Contains(memText, want) {
			t.Errorf("skills/fyr-project-memory/SKILL.md missing folded passive logging contract %q", want)
		}
	}
	for _, path := range []string{
		"skills/fyr-research/SKILL.md",
		"skills/fyr-spec/SKILL.md",
		"skills/fyr-requirements/SKILL.md",
	} {
		text := readSkill(t, path)
		if !strings.Contains(text, "**Owns:**") || !strings.Contains(text, "**Does not own:**") {
			t.Errorf("%s missing explicit **Owns:** / **Does not own:** trigger boundary", path)
		}
	}
	if !strings.Contains(readSkill(t, "skills/fyr-retro/SKILL.md"), "<name>/agent.md") {
		t.Error("retro's subagent row does not name <name>/agent.md")
	}
	if !strings.Contains(readSkill(t, "skills/fyr-review/SKILL.md"), "/fyr-audit") {
		t.Error("skills/fyr-review/SKILL.md missing routing note distinguishing /fyr-review from /fyr-audit")
	}
}

// TestFeatureSkillEmptyRepoAndWorkersDRow pins structural Step 1 explorer gate
// and Step 3 machine-parsed workers D-row format in skills/fyr-feature/SKILL.md.
func TestFeatureSkillEmptyRepoAndWorkersDRow(t *testing.T) {
	t.Parallel()
	text := readSkill(t, "skills/fyr-feature/SKILL.md")
	step1 := section(t, text, "## Step 1: Scope")
	if !strings.Contains(step1, "`explorer`") {
		t.Errorf("skills/fyr-feature/SKILL.md ## Step 1: Scope missing `explorer` gate")
	}
	step3 := section(t, text, "## Step 3: Cold-reader check")
	if !strings.Contains(step3, "workers: yes | no") {
		t.Errorf("skills/fyr-feature/SKILL.md ## Step 3: Cold-reader check missing `workers: yes | no` D-row marker")
	}
}

// TestColdReaderBudget pins the cold-reader numeric caps (15 tool calls,
// 10 findings, 80 lines; not 30 tool calls) across fyr-feature and reviewer.
func TestColdReaderBudget(t *testing.T) {
	t.Parallel()
	step3 := section(t, readSkill(t, "skills/fyr-feature/SKILL.md"), "## Step 3: Cold-reader check")
	for _, want := range []string{"15 tool calls", "10 findings", "80 lines"} {
		if !strings.Contains(step3, want) {
			t.Errorf("skills/fyr-feature/SKILL.md ## Step 3: Cold-reader check missing budget %q", want)
		}
	}
	if strings.Contains(step3, "30 tool calls") {
		t.Error("skills/fyr-feature/SKILL.md ## Step 3: Cold-reader check still says 30 tool calls")
	}
	rev := readSkill(t, "agents/reviewer/agent.md")
	for _, want := range []string{"15 tool calls", "10 findings", "80 lines"} {
		if !strings.Contains(rev, want) {
			t.Errorf("agents/reviewer/agent.md missing budget %q", want)
		}
	}
}

// TestResumeAndGitCheckAndSingleCommit pins structural CLI/skill references
// (fyr resume, fyr git-check, /fyr-handoff, fyr metrics ingest) across context,
// fyr-feature, and fyr-handoff.
func TestResumeAndGitCheckAndSingleCommit(t *testing.T) {
	t.Parallel()
	ctx := readSkill(t, "context/AGENTS.md")
	for _, want := range []string{"`fyr resume`", "`fyr git-check`", "`/fyr-handoff`", "`fyr metrics ingest`"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("context/AGENTS.md missing structural CLI/skill reference %q", want)
		}
	}
	feat := readSkill(t, "skills/fyr-feature/SKILL.md")
	for _, want := range []string{"/fyr-handoff", "`fyr metrics ingest`"} {
		if !strings.Contains(feat, want) {
			t.Errorf("skills/fyr-feature/SKILL.md missing structural reference %q", want)
		}
	}
	handoff := section(t, readSkill(t, "skills/fyr-handoff/SKILL.md"), "## Step 6")
	for _, want := range []string{"fyr metrics ingest", "push"} {
		if !strings.Contains(handoff, want) {
			t.Errorf("skills/fyr-handoff/SKILL.md Step 6 missing structural step %q", want)
		}
	}
}

func TestCombinedContextRulesAndRepoAgentsUnder15KB(t *testing.T) {
	t.Parallel()
	const budget = 15000
	var paths []string
	for _, pat := range []string{"context/*.md", "rules/*.md"} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, m...)
	}
	paths = append(paths, "AGENTS.md")
	var total int
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		total += len(b)
	}
	if total == 0 || total > budget {
		t.Fatalf("combined context/*.md + rules/*.md + AGENTS.md = %d B, want 1..%d B", total, budget)
	}
	t.Logf("combined context/*.md + rules/*.md + AGENTS.md = %d B (budget %d B)", total, budget)
}

func parseSkillFrontmatterDescription(t *testing.T, path string) string {
	t.Helper()
	raw := readSkill(t, path)
	if !strings.HasPrefix(raw, "---\n") {
		t.Fatalf("%s: missing opening frontmatter fence", path)
	}
	front, _, ok := strings.Cut(raw[4:], "\n---\n")
	if !ok {
		t.Fatalf("%s: missing closing frontmatter fence", path)
	}
	lines := strings.Split(front, "\n")
	for i := 0; i < len(lines); i++ {
		rest, ok := strings.CutPrefix(lines[i], "description:")
		if !ok {
			continue
		}
		val := strings.TrimSpace(rest)
		if val == "|" || val == "|-" || val == ">" || val == ">-" {
			var cont []string
			for j := i + 1; j < len(lines) && (strings.HasPrefix(lines[j], "  ") || lines[j] == ""); j++ {
				if trimmed := strings.TrimSpace(lines[j]); trimmed != "" {
					cont = append(cont, trimmed)
				}
			}
			return strings.Join(cont, " ")
		}
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			if u, err := strconv.Unquote(val); err == nil {
				return u
			}
		}
		if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
			return strings.ReplaceAll(val[1:len(val)-1], "''", "'")
		}
		return val
	}
	t.Fatalf("%s: missing description in frontmatter", path)
	return ""
}

func TestSkillFrontmatterDescriptionsUnder140Chars(t *testing.T) {
	t.Parallel()
	const maxChars = 140
	skills, err := filepath.Glob("skills/*/SKILL.md")
	if err != nil || len(skills) == 0 {
		t.Fatalf("glob skills/*/SKILL.md: %v (n=%d)", err, len(skills))
	}
	for _, p := range skills {
		desc := parseSkillFrontmatterDescription(t, p)
		if desc == "" {
			t.Errorf("%s: empty description", p)
		}
		if n := utf8.RuneCountInString(desc); n > maxChars || len(desc) > maxChars {
			t.Errorf("%s: description is %d chars (%d bytes), want <= %d: %q", p, n, len(desc), maxChars, desc)
		}
	}
}

func TestNoForbiddenStaticCodenamesOrWarningEmoji(t *testing.T) {
	t.Parallel()
	for _, root := range []string{"context", "rules", "agents", "skills"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := string(b)
			for _, bad := range []string{"Claude Opus 5.5", "⚠"} {
				if strings.Contains(text, bad) {
					t.Errorf("%s contains forbidden token %q", path, bad)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	searchGoRe := regexp.MustCompile(`internal/search/[^` + "`" + `\s)]*\.go`)
	for _, path := range []string{"skills/fyr-review/SKILL.md", "skills/fyr-swarm/SKILL.md"} {
		text := readSkill(t, path)
		if m := searchGoRe.FindString(text); m != "" {
			t.Errorf("%s leaks internal/search implementation path %q", path, m)
		}
		if strings.Contains(text, "gpt-oss") {
			t.Errorf("%s contains stale static codename \"gpt-oss\"", path)
		}
	}
}

type skillTextCase struct {
	name, path, sec string
	want, forbid    []string
}

func assertSkillTextCases(t *testing.T, cases []skillTextCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := readSkill(t, tc.path)
			if tc.sec != "" {
				text = section(t, text, tc.sec)
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("%s missing %q", tc.path, w)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(text, bad) {
					t.Errorf("%s still contains %q", tc.path, bad)
				}
			}
		})
	}
}

// TestV910SkillTemplatesAndR7Alignment pins structural template guarantees
// (runnable distroless + imagetools inspect in docker, ignore_changes + var.git_sha
// in terraform) and PRD.md R7 optional-change / single-handoff markers.
func TestV910SkillTemplatesAndR7Alignment(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name:   "docker-distroless-runnable",
			path:   "skills/docker/SKILL.md",
			want:   []string{"gcr.io/distroless/static-debian12:nonroot", "docker buildx imagetools inspect gcr.io/distroless/static-debian12:nonroot"},
			forbid: []string{"@sha256:<digest>"},
		},
		{
			name: "terraform-first-apply-bootstrap",
			path: "skills/terraform/SKILL.md",
			want: []string{"ignore_changes = [template[0].containers[0].image]", "var.git_sha"},
		},
		{
			name: "context-r7-single-handoff",
			path: "context/AGENTS.md",
			want: []string{"`change` optional", "handoff"},
		},
		{
			name:   "fyr-bug-r7-single-handoff",
			path:   "skills/fyr-bug/SKILL.md",
			sec:    "## Step 5",
			want:   []string{"handoff", "optional"},
			forbid: []string{"Store `change` (`fyr record add change"},
		},
		{
			name: "fyr-handoff-r7-single-handoff",
			path: "skills/fyr-handoff/SKILL.md",
			want: []string{"`fyr record add change`", "optional"},
		},
	})
}

func TestPreflightAndRetroSkillRemediationPins(t *testing.T) {
	t.Parallel()
	gatesPath := "skills/fyr-release/references/verification-and-gates.md"
	gates := readSkill(t, gatesPath)
	for _, want := range []string{"O_NOFOLLOW | O_EXCL", "set -C"} {
		if !strings.Contains(gates, want) {
			t.Errorf("%s missing %q", gatesPath, want)
		}
	}
	if !strings.Contains(gates, "[ ! -L .agents/scratch/release.lock ]") {
		t.Errorf("%s missing symlink guard for release.lock", gatesPath)
	}
	if strings.Contains(gates, "$(") {
		t.Errorf("%s must not contain $() command substitution", gatesPath)
	}

	releaseSkillPath := "skills/fyr-release/SKILL.md"
	releaseSkill := readSkill(t, releaseSkillPath)
	var noShipLine string
	for _, ln := range strings.Split(releaseSkill, "\n") {
		if strings.Contains(ln, "**NO-SHIP:**") {
			noShipLine = ln
			break
		}
	}
	if !strings.Contains(noShipLine, "fyr auto resume") {
		t.Errorf("%s NO-SHIP line missing fyr auto resume: %q", releaseSkillPath, noShipLine)
	}

	retro := readSkill(t, "skills/fyr-retro/references/record-and-apply.md")
	if strings.Contains(retro, "printf '%s\\n' '{") {
		t.Errorf("record-and-apply.md still uses single-quoted printf JSON interpolation")
	}
	if !strings.Contains(retro, "fyr auto sim record --json-in < .agents/scratch/sim-record.json") {
		t.Errorf("record-and-apply.md missing scratch JSON file redirection for fyr auto sim record --json-in")
	}
}

// TestW4ReviewChecklistAndGoReviewPins pins W4 (PLAN-2026-12-06-0007):
// security-checklist.md adds Python \Z vs $ anchoring, shutil.which
// untrusted-cwd safety, static-lexer threat-model boundary, and batched
// bash/dash empirical probing; go-review.md and golang/SKILL.md require
// runtime non-constant assembly instead of constant-folded string literals.
func TestW4ReviewChecklistAndGoReviewPins(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "security-checklist-python-and-host-tool",
			path: "skills/fyr-review/references/security-checklist.md",
			sec:  "## Python & host-tool boundary checks",
			want: []string{
				`\Z`,
				`$`,
				`re.MULTILINE`,
				`shutil.which`,
				`.expanduser()`,
				`cwd`,
				`canonical`,
				`absolute path`,
			},
		},
		{
			name: "security-checklist-static-lexer-threat-model",
			path: "skills/fyr-review/references/security-checklist.md",
			sec:  "## Static-lexer & best-effort guard threat-model boundary",
			want: []string{
				`HIGH`,
				`CRITICAL`,
				`INFO`,
				`fail-open`,
				`Turing-complete`,
				`2–3`,
			},
		},
		{
			name: "security-checklist-shell-parser-probing",
			path: "skills/fyr-review/references/security-checklist.md",
			sec:  "## Shell parser & command-guard review verification",
			want: []string{
				`bash`,
				`/bin/sh`,
				`dash`,
				`-n`,
				`[[ ... ]]`,
				`${var:offset:len}`,
				`declare -i`,
			},
		},
		{
			name: "go-review-runtime-non-constant-credentials",
			path: "skills/review-standards/references/go-review.md",
			sec:  "## Tests",
			want: []string{
				`EXAMPLE`,
				`strings.Repeat`,
				`runtime`,
				`non-constant`,
				`constant-fold`,
				`strings.Join`,
				`XOR`,
				`never rely on compile-time`,
				`stop on real secrets`,
			},
			forbid: []string{
				`built via string concatenation`,
			},
		},
		{
			name: "golang-skill-runtime-non-constant-credentials",
			path: "skills/golang/SKILL.md",
			sec:  "### Testing HTTP shutdown and OS-specific symbols",
			want: []string{
				`EXAMPLE`,
				`strings.Repeat`,
				`runtime`,
				`non-constant`,
				`constant-fold`,
				`strings.Join`,
				`XOR`,
				`never rely on compile-time`,
				`stop on real secrets`,
			},
			forbid: []string{
				`build them via string concatenation`,
				`"gh" + "p_"`,
			},
		},
	})
}

// TestCleanRoomSkillContracts pins Memory-as-Inbox contracts across memory,
// retro, dream, and dreamer prompts alongside global/project release-nudge and
// docs/deploy.md pins (PLAN-2026-12-06-1230 Phase 3B, D5, D12, ADR-547).
func TestCleanRoomSkillContracts(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "fyr-project-memory-inbox",
			path: "skills/fyr-project-memory/SKILL.md",
			want: []string{"### Memory-as-Inbox (Clean-Room Rule)", "staging inbox", "recall cache", "/fyr-retro", "/fyr-dream", "docs/deploy.md"},
		},
		{
			name: "fyr-retro-inbox",
			path: "skills/fyr-retro/SKILL.md",
			want: []string{"Memory-as-Inbox", "Git-graduation", "docs/deploy.md", "retiring"},
		},
		{
			name: "fyr-retro-sources-inbox",
			path: "skills/fyr-retro/references/sources-and-harness.md",
			want: []string{"Memory-as-Inbox", "Git-graduation", "docs/deploy.md"},
		},
		{
			name: "fyr-dream-step3-inbox",
			path: "skills/fyr-dream/SKILL.md",
			sec:  "## Step 3: One verdict per memory",
			want: []string{"Memory-as-Inbox", "docs/deploy.md", "inline code comment", "regression test", "Git-graduation"},
		},
		{
			name: "dreamer-inbox-target-guard",
			path: "agents/dreamer/agent.md",
			sec:  "## Candidate tests",
			want: []string{"Memory-as-Inbox", "memory-consolidate", "MEMORY-<slug>", "Target", "NEVER put `AGENTS.md`, `rules/`, or `agents/` in the `Target`"},
		},
		{
			name: "context-agents-clean-room",
			path: "context/AGENTS.md",
			want: []string{"Time for a new release", "docs/deploy.md"},
		},
		{
			name: "repo-agents-clean-room",
			path: "AGENTS.md",
			want: []string{"Time for a new release", "docs/deploy.md"},
		},
	})
	assertDreamerCandidatesSafe(t)
}

func isMarkdownSepRow(cols []string) bool {
	if len(cols) < 3 {
		return false
	}
	for _, raw := range cols[1 : len(cols)-1] {
		c := strings.TrimSpace(raw)
		if !strings.Contains(c, "-") || strings.Trim(c, "-:") != "" {
			return false
		}
	}
	return true
}

func dreamerCandidatesBadTargets(block string) []string {
	var errs []string
	for _, ln := range strings.Split(block, "\n") {
		cols := strings.Split(ln, "|")
		if !strings.HasPrefix(ln, "| ") || len(cols) < 5 {
			continue
		}
		if strings.TrimSpace(cols[1]) == "#" || isMarkdownSepRow(cols) {
			continue
		}
		kind := strings.Trim(strings.TrimSpace(cols[2]), "`")
		if kind != "skill-edit" && kind != "skill-create" && kind != "memory-consolidate" {
			errs = append(errs, "invalid Kind "+cols[2])
		}
		for _, bad := range []string{"AGENTS.md", "rules/", "agents/"} {
			if strings.Contains(cols[3], bad) {
				errs = append(errs, "forbidden Target "+cols[3]+" names "+bad)
			}
		}
	}
	return errs
}

func assertDreamerCandidatesSafe(t *testing.T) {
	t.Helper()
	if got := dreamerCandidatesBadTargets("| 1 | memory-consolidate | `AGENTS.md` | \"grad\" | `MEMORY-x` |"); len(got) == 0 {
		t.Fatal("dreamerCandidatesBadTargets self-check failed to reject AGENTS.md Target")
	}
	if got := dreamerCandidatesBadTargets("| 1 | git-grad | `MEMORY-x` | \"grad\" | `MEMORY-x` |"); len(got) == 0 {
		t.Fatal("dreamerCandidatesBadTargets self-check failed to reject non-standard Kind")
	}
	if got := dreamerCandidatesBadTargets("| --- | :---: | ---: | --- | --- |"); len(got) != 0 {
		t.Fatalf("dreamerCandidatesBadTargets self-check rejected padded separator row: %v", got)
	}
	if got := dreamerCandidatesBadTargets("|  | memory-consolidate | `AGENTS.md` | \"grad\" | `MEMORY-x` |"); len(got) == 0 {
		t.Fatal("dreamerCandidatesBadTargets self-check skipped blank col-1 data row")
	}
	if got := dreamerCandidatesBadTargets("| - | memory-consolidate | `AGENTS.md` | \"grad\" | `MEMORY-x` |"); len(got) == 0 {
		t.Fatal("dreamerCandidatesBadTargets self-check skipped dash col-1 data row")
	}
	raw := readSkill(t, "agents/dreamer/agent.md")
	_, rest, ok := strings.Cut(raw, "\n## Candidates\n")
	if !ok {
		t.Fatal("agents/dreamer/agent.md missing ## Candidates block")
	}
	block, _, _ := strings.Cut(rest, "\n## Left alone\n")
	if !strings.Contains(block, "Kind (skill-edit / skill-create / memory-consolidate)") {
		t.Error("agents/dreamer/agent.md missing strict Candidates Kind header")
	}
	for _, msg := range dreamerCandidatesBadTargets(block) {
		t.Errorf("agents/dreamer/agent.md Candidates sample violation: %s", msg)
	}
}

// TestDispatchThresholdRestatementParity pins AG1 (PLAN-2026-12-27-2335 D2):
// routine reviewer (200+ LOC / 8+ files) and documentation (> 100 LOC)
// thresholds match context/AGENTS.md, while fyr-release labels its 50+ lines /
// 5+ files threshold explicitly as a stricter release-gate threshold.
func TestDispatchThresholdRestatementParity(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "context-agents-dod-thresholds",
			path: "context/AGENTS.md",
			sec:  "## Definition of Done",
			want: []string{"200+ LOC/8+ files", "Docs `<= 100` LOC self, else `documentation`"},
		},
		{
			name: "fyr-release-stricter-threshold-labeled",
			path: "skills/fyr-release/SKILL.md",
			sec:  "## Step 2",
			want: []string{"50+ lines or 5+ files", "stricter release-gate threshold", "200+ LOC / 8+ files"},
		},
	})
	revDesc := parseSkillFrontmatterDescription(t, "agents/reviewer/agent.md")
	if !strings.Contains(revDesc, "200+ LOC / 8+ files") {
		t.Errorf("agents/reviewer/agent.md description missing %q: %q", "200+ LOC / 8+ files", revDesc)
	}
	for _, bad := range []string{"50+ line", "5+ file"} {
		if strings.Contains(revDesc, bad) {
			t.Errorf("agents/reviewer/agent.md description retains stale threshold %q: %q", bad, revDesc)
		}
	}
	docDesc := parseSkillFrontmatterDescription(t, "agents/documentation/agent.md")
	if !strings.Contains(docDesc, "> 100 LOC") {
		t.Errorf("agents/documentation/agent.md description missing %q: %q", "> 100 LOC", docDesc)
	}
	if strings.Contains(docDesc, "30-line") {
		t.Errorf("agents/documentation/agent.md description retains stale threshold %q: %q", "30-line", docDesc)
	}
}

func agentHasOwnScratchArtifactPath(name, text string) bool {
	return strings.Contains(text, ".agents/scratch/agents/"+name+"-")
}

// TestAllAgentsDeclareScratchAgentsArtifactPath pins AG2: every
// agents/*/agent.md declares its own scratch artifact under
// .agents/scratch/agents/<name>- (never an unstamped root scratch file).
func TestAllAgentsDeclareScratchAgentsArtifactPath(t *testing.T) {
	t.Parallel()
	if !agentHasOwnScratchArtifactPath("documentation", "write `.agents/scratch/agents/documentation-<stamp>.md`") {
		t.Fatal("self-check rejected valid .agents/scratch/agents/documentation-<stamp>.md path")
	}
	for _, bad := range []string{
		"write `.agents/scratch/documentation-progress.md`",
		"stage `.agents/scratch/agents/records/<ID>.md` only",
	} {
		if agentHasOwnScratchArtifactPath("documentation", bad) {
			t.Fatalf("self-check accepted non-artifact text %q", bad)
		}
	}
	paths, err := filepath.Glob("agents/*/agent.md")
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob agents/*/agent.md: err=%v n=%d", err, len(paths))
	}
	for _, p := range paths {
		name := filepath.Base(filepath.Dir(p))
		text := readSkill(t, p)
		if !agentHasOwnScratchArtifactPath(name, text) {
			t.Errorf("%s missing artifact path under .agents/scratch/agents/%s-", p, name)
		}
		if strings.Contains(text, ".agents/scratch/documentation-progress.md") {
			t.Errorf("%s still references legacy .agents/scratch/documentation-progress.md", p)
		}
	}
}

// TestSubagentShellHygieneSingleSource pins AG3: one canonical isolated-git-
// probe shell hygiene pattern in skills/review-standards/SKILL.md § 9 (scratch
// root outside checkouts + env -u, not bare mktemp -d / unset), referenced
// concisely from agents/{reviewer,security,verifier}/agent.md.
func TestSubagentShellHygieneSingleSource(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "review-standards-sec9-canonical-probe",
			path: "skills/review-standards/SKILL.md",
			sec:  "## 9. Subagent review hygiene",
			want: []string{
				"${XDG_CACHE_HOME:-$HOME/.cache}/fyr-probe-",
				"env -u GIT_DIR",
				"GIT_CEILING_DIRECTORIES",
			},
		},
		{
			name:   "reviewer-concise-sec9-pointer",
			path:   "agents/reviewer/agent.md",
			sec:    "## Shared review hygiene",
			want:   []string{"review-standards", "§ 9", "~/.gemini/config/skills/review-standards/SKILL.md", "isolated-git-probe"},
			forbid: []string{"warns at 25", "mktemp", "unset"},
		},
		{
			name:   "security-concise-sec9-pointer",
			path:   "agents/security/agent.md",
			sec:    "## Shared review hygiene",
			want:   []string{"review-standards", "§ 9", "~/.gemini/config/skills/review-standards/SKILL.md", "isolated-git-probe"},
			forbid: []string{"warns at 25", "mktemp", "unset"},
		},
		{
			name:   "verifier-aligned-sec9-pointer",
			path:   "agents/verifier/agent.md",
			want:   []string{"review-standards", "§ 9", "~/.gemini/config/skills/review-standards/SKILL.md", "env -u", "GIT_CEILING_DIRECTORIES"},
			forbid: []string{"mktemp", "unset"},
		},
	})
}

// TestUnifiedTriageAndQueueSkillContracts pins ADR-552 (PLAN-2026-12-30-2319
// Phase 2): unified /fyr-triage modes (backlog/dream/all) with dream-mode.md,
// intact /fyr-dream engine with Step 5 triage handoff bullet, and /fyr-retro
// pre-triaged apply handoff using non-cursor-moving Triage Dream — titles.
func TestUnifiedTriageAndQueueSkillContracts(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "fyr-triage-modes-and-reference",
			path: "skills/fyr-triage/SKILL.md",
			want: []string{
				`argument-hint: "[#n | backlog | dream | all | bugs | ready | <ID>]"`,
				"backlog",
				"dream",
				"all",
				"references/dream-mode.md",
				"PROPOSAL-*",
				"Triage — ",
			},
		},
		{
			name: "fyr-triage-dream-mode-reference",
			path: "skills/fyr-triage/references/dream-mode.md",
			want: []string{
				"DREAM.md",
				"## Auto / Proposals",
				"fyr record list --global --kind proposal --open --project <root>",
				"MEMORY-*",
				"derived",
				"fyr list",
				"~/.config/fyr/proposals/dream/drafts/",
				"/fyr-dream",
				"fyr memory show --include-low",
				"fyr memory show --global --include-low",
				"Memory-as-Inbox",
				"dreamer",
				"[*/rule]",
				"[*/skill]",
				"[*/procedure]",
				"[*/memory]",
				"[project/proposal]",
				"[harness/proposal]",
				"test -f context/AGENTS.md",
				"fyr status",
				"/fyr-retro --harness",
				"ADR-070",
				"Dream — <project> (<date>)",
				"## Pre-triaged apply handoff",
				"fyr record edit <ID> --global --status rejected",
				"fyr auto sim record --json-in",
				"fyr record sync-todo",
			},
			forbid: []string{"or an explicit `--harness` argument"},
		},
		{
			name: "fyr-triage-agent-brief-proposal-scope",
			path: "skills/fyr-triage/references/agent-brief.md",
			want: []string{"[project/proposal]", "[harness/proposal]", "PROPOSAL-*"},
		},
		{
			name: "fyr-dream-step5-triage-handoff",
			path: "skills/fyr-dream/SKILL.md",
			sec:  "## Step 5: The record",
			want: []string{"From /fyr-triage dream"},
		},
		{
			name: "fyr-retro-pre-triaged-handoff",
			path: "skills/fyr-retro/SKILL.md",
			sec:  "## Pre-triaged apply handoff",
			want: []string{
				"from /fyr-triage dream",
				"Triage Dream —",
				"Retro — ",
				"dreamer",
				"ADR-070",
				"size_test.go",
				"/fyr-review --prompts",
				"fyr record sync-todo",
			},
		},
		{
			name: "fyr-retro-record-apply-pre-triaged-handoff",
			path: "skills/fyr-retro/references/record-and-apply.md",
			sec:  "## Pre-triaged apply handoff",
			want: []string{
				"from /fyr-triage dream",
				"Triage Dream —",
				"Retro — ",
				"size_test.go",
				"/fyr-review --prompts",
				"fyr auto sim record --json-in",
				"fyr record sync-todo",
			},
		},
	})
}
