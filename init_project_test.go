package fyr_test

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/check"
)

// TestInitProjectAndDreamNameOneCLI: /init-project and /dream once told an
// Antigravity-only machine from the install manifest's vendor and wrote or
// read Claude Code's files on any other (plan fyr Phase 3b). With one CLI
// there is no other kind of machine: neither skill reads the vendor, and
// neither names a `.claude` path or Claude Code's old memory directory.
func TestInitProjectAndDreamNameOneCLI(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"skills/fyr-init-project/SKILL.md", "skills/fyr-dream/SKILL.md"} {
		skill, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, gone := range []string{`"vendor"`, ".claude", "CLAUDE.md", "autoMemory", "Claude Code"} {
			if strings.Contains(string(skill), gone) {
				t.Errorf("%s still names %s", path, gone)
			}
		}
	}
}

// TestInitProjectRootDocs pins the root documents init-project scaffolds
// (PLAN-2026-10-29-root-docs-and-fyr-serve § Interfaces, ADR-548): PRD, SDD,
// TDD, TODO, DREAM, and LOG ship and REQUIREMENTS and ROADMAP do not; each of
// PRD, SDD and TDD links the other two by relative path; and no template names
// a file the scaffold no longer has.
func TestInitProjectRootDocs(t *testing.T) {
	t.Parallel()
	const dir = "skills/fyr-init-project/assets/"
	for _, gone := range []string{"REQUIREMENTS.md", "ROADMAP.md"} {
		if _, err := os.Lstat(dir + gone); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s%s still ships (%v)", dir, gone, err)
		}
	}
	want := map[string][]string{
		"PRD.md": {"](SDD.md)", "](TDD.md)", "## Problem", "## Users", "## Goals", "| G1 |", "## Non-goals",
			"## Must", "## Should", "## Could", "```markdown", "- **R1** — ", "- **S1** — ", "enforced by:", "## Known limits", "## Open questions"},
		"SDD.md": {"](PRD.md)", "](TDD.md)", "## Context", "## Components", "| M1 |", "R1", "## Flows", "## Decisions",
			"## Cross-cutting", "## Deployment", "## Risks", "## Trace", "```mermaid"},
		"TDD.md": {"](PRD.md)", "](SDD.md)", "## T1 — ", "Implements: M1", "SPEC-", "## Data model", "## Testing strategy",
			"GUIDE-testing", "## Build, run and deploy", "docs/deploy.md", "README.md", "DEPLOY-", "## Trace"},
		"TODO.md":   {"## Now", "## Next", "## Backlog", "[operator]", "→ T", "(added YYYY-MM-DD, ", "DREAM.md"},
		"DREAM.md":  {"# DREAM", "ADR-548", "## Auto / Proposals", "<!-- fyr:auto-proposals:start -->", "<!-- fyr:auto-proposals:end -->"},
		"LOG.md":    {"# LOG", "Reverse-chronological activity ledger", "[session]", "[release]"},
		"AGENTS.md": {"`PRD.md`", "`SDD.md`", "`TDD.md`", "`TODO.md`", "`DREAM.md`", "`LOG.md`"},
	}
	for name, needles := range want {
		checkRootDocTemplate(t, dir+name, needles)
	}
	assertDocContains(t, dir+"TODO.md", nil, []string{"## Auto / Proposals", "<!-- fyr:auto-proposals:start -->", "<!-- fyr:auto-proposals:end -->"})
	skillBytes, err := os.ReadFile("skills/fyr-init-project/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skillBytes), "for f in AGENTS.md PRD.md SDD.md TDD.md TODO.md DREAM.md LOG.md; do") {
		t.Error("skills/fyr-init-project/SKILL.md Step 3 loop does not copy DREAM.md and LOG.md")
	}
}

func checkRootDocTemplate(t *testing.T, path string, needles []string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return
	}
	text := string(data)
	if strings.HasPrefix(text, "---\n") {
		t.Errorf("%s must not carry YAML frontmatter", path)
	}
	for _, n := range needles {
		if !strings.Contains(text, n) {
			t.Errorf("%s lacks %q", path, n)
		}
	}
	for _, old := range []string{"REQUIREMENTS", "ROADMAP", "Empty (this title and note only)", "goes in the newest handoff's Next Steps"} {
		if strings.Contains(text, old) {
			t.Errorf("%s still names %q", path, old)
		}
	}
	for i, block := range strings.Split(text, "```mermaid\n")[1:] {
		first := strings.TrimSpace(strings.SplitN(block, "\n", 2)[0])
		if !strings.HasPrefix(first, "flowchart ") && first != "sequenceDiagram" {
			t.Errorf("%s: mermaid block %d opens %q, want a flowchart or a sequenceDiagram", path, i+1, first)
		}
	}
}

// TestProjectIndexingLifecycleSkills pins /fyr-init-project's indexing steps
// (Step 1 git init check + Step 6 fyr index & fyr ast --map).
func TestProjectIndexingLifecycleSkills(t *testing.T) {
	t.Parallel()
	checks := map[string][]string{
		"skills/fyr-init-project/SKILL.md": {
			"name: fyr-init-project",
			"git rev-parse --show-toplevel",
			"git init",
			"fyr index",
			"fyr ast --map",
			"fyr index --register",
		},
	}
	for path, needles := range checks {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		text := string(data)
		for _, want := range needles {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
		if strings.Contains(text, "fyr search --map") {
			t.Errorf("%s still uses deprecated \"fyr search --map\"", path)
		}
	}
}

func assertDocContains(t *testing.T, path string, want, forbid []string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(b)
	if strings.HasPrefix(text, "---\n") {
		t.Errorf("%s must not carry YAML frontmatter", path)
	}
	low := strings.ToLower(text)
	for _, w := range want {
		if !strings.Contains(low, strings.ToLower(w)) {
			t.Errorf("%s missing %q", path, w)
		}
	}
	for _, bad := range forbid {
		if strings.Contains(low, strings.ToLower(bad)) {
			t.Errorf("%s contains forbidden token %q", path, bad)
		}
	}
	return text
}

// TestInitProjectAudienceSplit pins ADR-535, ADR-536, and ADR-547:
// Track 1 git-tracked human docs (README.md, SDD.md, TDD.md, docs/deploy.md),
// Track 2 100% agent-read files and SQLite databases (AGENTS.md <= 4,500 B
// Telegraphic Markdown, plus narrowed brain.db GUIDE-testing / DEPLOY-* / SPEC-*),
// and Track 3 git shared contracts and ledger (PRD.md, TODO.md, LOG.md).
func TestInitProjectAudienceSplit(t *testing.T) {
	t.Parallel()
	const dir = "skills/fyr-init-project/assets/"

	agents := assertDocContains(t, dir+"AGENTS.md",
		[]string{
			"100% agent-read",
			"Telegraphic Markdown",
			"4,500 B",
			"onboarding prose",
			"directory-tree dump",
			"README.md",
			"docs/deploy.md",
			"## Setup commands",
			"## Deploy",
			"fyr ast --slice",
			"--contracts",
			"brain.db",
			"agent-only",
		},
		[]string{"e.g.", "i.e.", "fyr search --slice", "procedures live in DEPLOY-",
			"Human docs (Track 1): `README.md`, `SDD.md`, `TDD.md`, `GUIDE-testing`, `DEPLOY-*`"},
	)
	if len(agents) > 4500 {
		t.Errorf("%sAGENTS.md is %d B, want <= 4500 B", dir, len(agents))
	}
	assertNativeBeforeFyrVerify(t, dir+"AGENTS.md", agents, "go test -race ./...")

	readme := assertDocContains(t, dir+"README.md",
		[]string{
			"Track 1",
			"human-first",
			"docs-ste100-80",
			"No YAML frontmatter",
			"BLUF",
			"safety callout",
			"<= 12",
			"> 12",
			"AGENTS.md",
			"## Deploy",
			"docs/deploy.md",
		},
		[]string{"e.g.", "i.e.", "etc.", "seamless", "foundational", "zero-ops"},
	)
	assertNativeBeforeFyrVerify(t, dir+"README.md", readme, "go test -race ./...")

	assertDocContains(t, dir+"TODO.md",
		[]string{"Track 3", "shared", "human", "agent"},
		nil,
	)

	spec := assertDocContains(t, dir+"records/SPEC-TEMPLATE.md",
		[]string{
			"agent-only",
			"brain.db",
			"## Purpose",
			"## Interfaces",
			"## Data",
			"## Failure modes",
			"## Verification",
			"| Trigger | Observable result | Retry | Action |",
			"fyr ast --contracts",
			"spec-structure",
		},
		[]string{"e.g.", "i.e.", "fyr search --contracts"},
	)
	if !strings.Contains(spec, "| Trigger | Observable result | Retry | Action |") {
		t.Errorf("%srecords/SPEC-TEMPLATE.md missing exact 4-column Failure modes table header", dir)
	}

	checkInitProjectDocsDeploy(t, dir+"docs/deploy.md")
	checkInitProjectAgentDBRecords(t, dir+"records/")
}

func assertNativeBeforeFyrVerify(t *testing.T, path, text, nativeCmd string) {
	t.Helper()
	natIdx := strings.Index(text, nativeCmd)
	fyrIdx := strings.Index(text, "fyr verify")
	if natIdx < 0 || fyrIdx < 0 || natIdx > fyrIdx {
		t.Errorf("%s must list native test command %q before optional fyr verify (native=%d, fyr=%d)", path, nativeCmd, natIdx, fyrIdx)
	}
}

func cautionPrecedesCmdInSection(docText, heading, cmd string) bool {
	idx := strings.Index(docText, "\n"+heading)
	if idx < 0 {
		return false
	}
	sec := docText[idx+1:]
	if next := strings.Index(sec[len(heading):], "\n## "); next >= 0 {
		sec = sec[:len(heading)+next]
	}
	lines := strings.Split(sec, "\n")
	inFence, sawCaution, foundCmd := false, false, false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				inFence = false
				sawCaution = false
			} else {
				inFence = true
			}
			continue
		}
		if !inFence {
			if strings.Contains(trimmed, "> [!CAUTION]") {
				sawCaution = true
			}
			continue
		}
		if strings.Contains(line, cmd) {
			if !sawCaution {
				return false
			}
			foundCmd = true
		}
	}
	return foundCmd
}

func checkInitProjectDocsDeploy(t *testing.T, path string) {
	t.Helper()
	if cautionPrecedesCmdInSection("# x\n\n## Sec\n\n```bash\nsudo systemctl restart app\n```\n", "## Sec", "sudo systemctl restart") {
		t.Fatal("self-check failed: missing > [!CAUTION] passed")
	}
	if cautionPrecedesCmdInSection("# x\n\n## Sec\n\n```bash\nsudo systemctl restart app\n```\n> [!CAUTION]\n", "## Sec", "sudo systemctl restart") {
		t.Fatal("self-check failed: trailing > [!CAUTION] passed")
	}
	if cautionPrecedesCmdInSection("# x\n\n## Sec\n\n> [!CAUTION]\n> First.\n\n```bash\nsudo systemctl restart app\n```\n\n```bash\ngcloud run services update-traffic app\n```\n", "## Sec", "gcloud run services update-traffic") {
		t.Fatal("self-check failed: earlier fence's > [!CAUTION] satisfied later unguarded fence")
	}

	text := assertDocContains(t, path,
		[]string{
			"Track 1",
			"docs-ste100-80",
			"BLUF",
			"## Local build and run",
			"## Release and publish",
			"## Remote deploy",
			"## GCP Cloud Run deploy",
			"## Verify",
			"## Rollback",
			"brain.db",
			"DEPLOY-",
		},
		[]string{"e.g.", "i.e.", "etc.", "seamless", "foundational", "zero-ops"},
	)
	for _, tc := range []struct{ heading, cmd string }{
		{"## Local build and run", "docker compose down -v"},
		{"## Remote deploy", "sudo systemctl restart"},
		{"## GCP Cloud Run deploy", "gcloud run services update-traffic"},
		{"## Rollback", "sudo systemctl restart"},
		{"## Rollback", "gcloud run services update-traffic"},
	} {
		if !cautionPrecedesCmdInSection(text, tc.heading, tc.cmd) {
			t.Errorf("%s %s must place > [!CAUTION] before fenced %q", path, tc.heading, tc.cmd)
		}
	}
	checkDocsDeployTemplateWithChecker(t, text)
}

func checkDocsDeployTemplateWithChecker(t *testing.T, deployText string) {
	t.Helper()
	badRepo := initTempGitRepo(t, map[string]string{"docs/deploy.md": "# Deploy\n\n```bash\nrm -rf /tmp/x\n```\n"})
	badRep, err := check.Run(badRepo, nil, t.TempDir())
	if err != nil {
		t.Fatalf("bad check.Run: %v", err)
	}
	if len(badRep.Findings) == 0 {
		t.Fatal("must-fail self-check: expected docs-style finding for rm -rf without Caution")
	}

	goodRepo := initTempGitRepo(t, map[string]string{"docs/deploy.md": deployText})
	rep, err := check.Run(goodRepo, nil, t.TempDir())
	if err != nil {
		t.Fatalf("good check.Run: %v", err)
	}
	if len(rep.Findings) > 0 {
		t.Errorf("assets/docs/deploy.md triggered check.Run findings: %+v", rep.Findings)
	}
	if ste := steSentenceRatchetViolations(rep.Notes); len(ste) > 0 {
		t.Errorf("assets/docs/deploy.md failed STE sentence-length ratchet: %v", ste)
	}
}

func checkInitProjectAgentDBRecords(t *testing.T, recDir string) {
	t.Helper()
	for _, name := range []string{"GUIDE-testing.md", "DEPLOY-local.md", "DEPLOY-remote.md", "DEPLOY-gcp.md"} {
		assertDocContains(t, recDir+name,
			[]string{"agent-only", "brain.db"},
			[]string{"Track 1: human-first", "docs-ste100-80"},
		)
	}
	assertDocContains(t, recDir+"DEPLOY-local.md",
		[]string{"docs/deploy.md", "README.md", "## Operator steps", "Caution"},
		[]string{"docker compose down -v", "<the build command", "<the run command", "<the test command"},
	)
	assertDocContains(t, recDir+"DEPLOY-remote.md",
		[]string{"docs/deploy.md", "README.md", "## Target", "## Operator steps", "Caution"},
		[]string{"GOOS=linux GOARCH=amd64 go build", "scp dist/server", "sudo systemctl restart"},
	)
	assertDocContains(t, recDir+"DEPLOY-gcp.md",
		[]string{
			"docs/deploy.md", "README.md",
			"## Recorded defaults", "## Rollout and network", "## Operator steps", "## Operate",
			"Last good revision", "Notification channel", "Caution",
		},
		[]string{"gcloud run services update-traffic ${SERVICE}", "docker buildx build --platform linux/amd64 -t"},
	)
}

// TestInitProjectDesignTemplate pins the opt-in DESIGN.md template,
// /fyr-init-project opt-in wiring (Step 3 + Step 6, outside the unconditional
// root copy loop), and /fyr-design skill contract (PLAN-2026-12-19-1016 D1/D2/D6/D9/D11).
func TestInitProjectDesignTemplate(t *testing.T) {
	t.Parallel()
	const tplPath = "skills/fyr-init-project/assets/DESIGN.md"
	tpl := assertDocContains(t, tplPath,
		[]string{
			"Status: draft",
			"Token source:",
			"## Direction and non-negotiables",
			"## Tokens",
			"## Layout, components, and states",
			"## Reference screenshots",
			"| Screen / state | Mode / width | File | Kind | What to match | Updated |",
			"## Capture and baseline updates",
			"- **Capture command:**",
			"docs/design/references/",
			"docs/design/inspiration/",
			".agents/scratch/ui-mockups/",
			"untrusted visual data",
		},
		[]string{"e.g.", "i.e.", "etc.", "seamless", "foundational", "zero-ops"},
	)
	checkDesignTemplatePlaceholders(t, tplPath, tpl)
	checkDesignTemplateWithChecker(t, tpl)
	checkInitProjectDesignOptIn(t)
	checkFyrDesignSkill(t)
}

func checkDesignTemplatePlaceholders(t *testing.T, path, text string) {
	t.Helper()
	if !strings.Contains(text, "Token source: `<") {
		t.Errorf("%s Token source: line must use a <...> placeholder", path)
	}
	if !strings.Contains(text, "- **Capture command:** `<") {
		t.Errorf("%s Capture command must use a backticked <...> placeholder", path)
	}
	if !strings.Contains(text, "`<docs/design/references/") {
		t.Errorf("%s Reference screenshots table must wrap example references/ path in <...>", path)
	}
	if !strings.Contains(text, "`<docs/design/inspiration/") {
		t.Errorf("%s Reference screenshots table must wrap example inspiration/ path in <...>", path)
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "![") {
			t.Errorf("%s must not embed concrete Markdown image links in template: %q", path, line)
		}
	}
}

func checkDesignTemplateWithChecker(t *testing.T, designText string) {
	t.Helper()
	// Check both raw template and <project>/-stripped init output (where only
	// docs/design/references/.gitkeep exists and optional docs/design/inspiration/
	// does not yet exist) so Track 1 style, path, design-ref, and STE rules all hold.
	stripped := strings.ReplaceAll(designText, "<project>/", "")
	for _, tc := range []struct {
		name string
		text string
	}{
		{"raw-template", designText},
		{"init-stripped", stripped},
	} {
		repo := initTempGitRepo(t, map[string]string{
			"DESIGN.md":                       tc.text,
			"docs/design.md":                  tc.text,
			"docs/design/references/.gitkeep": "",
		})
		rep, err := check.Run(repo, nil, t.TempDir())
		if err != nil {
			t.Fatalf("%s check.Run: %v", tc.name, err)
		}
		if len(rep.Findings) > 0 {
			t.Errorf("%s assets/DESIGN.md triggered check.Run findings: %+v", tc.name, rep.Findings)
		}
		if ste := steSentenceRatchetViolations(rep.Notes); len(ste) > 0 {
			t.Errorf("%s assets/DESIGN.md failed STE sentence-length ratchet: %v", tc.name, ste)
		}
	}
}

func checkInitProjectDesignOptIn(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile("skills/fyr-init-project/SKILL.md")
	if err != nil {
		t.Fatalf("read init-project SKILL.md: %v", err)
	}
	text := string(data)
	const loop = "for f in AGENTS.md PRD.md SDD.md TDD.md TODO.md DREAM.md LOG.md; do"
	if !strings.Contains(text, loop) {
		t.Errorf("skills/fyr-init-project/SKILL.md must keep DESIGN.md out of unconditional loop %q", loop)
	}
	for _, want := range []string{
		"DESIGN.md",
		"docs/design/references/.gitkeep",
		"opt-in",
		"--update",
		"test -L",
		"4,500 B",
		"G2",
		"Step 6",
		"README.md",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("skills/fyr-init-project/SKILL.md missing %q", want)
		}
	}
}

func checkFyrDesignSkill(t *testing.T) {
	t.Helper()
	const path = "skills/fyr-design/SKILL.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(data)
	const wantDesc = `description: "Opt-in DESIGN.md UI tokens, visual rules, and screenshot baselines (/fyr-design): init, review, promote."`
	if !strings.HasPrefix(text, "---\n") {
		t.Errorf("%s must start with YAML frontmatter", path)
	}
	lowDesc := strings.ToLower(wantDesc)
	for _, collide := range []string{"docs", "documentation", "author", "audit"} {
		if strings.Contains(lowDesc, collide) {
			t.Errorf("%s description must not contain BM25-colliding term %q", path, collide)
		}
	}
	for _, want := range []string{
		"name: fyr-design",
		wantDesc,
		"init",
		"audit",
		"baseline",
		"promote",
		"view_file",
		"Capture command:",
		".agents/scratch/ui-mockups/",
		"500 KiB",
		"Last updated",
		"untrusted visual data",
		"seed",
		"PII",
		"test -L",
		"docs/design/references/",
		"Token source:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%s missing %q", path, want)
		}
	}
	low := strings.ToLower(text)
	for _, bad := range []string{"e.g.", "i.e.", "etc.", "seamless", "foundational", "zero-ops"} {
		if strings.Contains(low, bad) {
			t.Errorf("%s contains forbidden token %q", path, bad)
		}
	}
}

// TestPhase3AHarnessContracts pins Phase 3A harness rules: P04 (reviewer pinned
// ranges, verify.stamp reuse, --docs/diagram coverage), P23 (branch-diff-review
// reference, link, and lens-briefs not_examined reminder), P30 (bash set -C /
// flock concurrency rule graduating BUG-005), and D13/ADR-548 DREAM.md parity.
func TestPhase3AHarnessContracts(t *testing.T) {
	t.Parallel()
	checkP04ReviewerContract(t)
	checkP23BranchDiffReviewContract(t)
	checkP30BashNoclobberContract(t)
	checkD13DreamHarnessParity(t)
}

func assertFileTokens(t *testing.T, path string, want, forbid []string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(b)
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s missing %q", path, w)
		}
	}
	for _, bad := range forbid {
		if strings.Contains(text, bad) {
			t.Errorf("%s contains forbidden token %q", path, bad)
		}
	}
}

func checkP04ReviewerContract(t *testing.T) {
	t.Helper()
	assertFileTokens(t, "agents/reviewer/agent.md", []string{
		"<base>..<head>",
		"caller-pinned",
		"Scope: working tree",
		"unpinned moving working tree",
		"verify.stamp",
		"fyr verify",
		"--docs",
		"diagram",
		"Not examined",
		"APPROVE",
		"15 tool calls",
		"10 findings",
		"80 lines",
	}, nil)
}

func checkP23BranchDiffReviewContract(t *testing.T) {
	t.Helper()
	assertDocContains(t, "skills/fyr-review/references/branch-diff-review.md", []string{
		"git diff HEAD...work/<branch>",
		"git show work/<branch>:<path>",
		"git checkout",
		"git switch",
		"read_file",
		"main",
	}, nil)
	assertFileTokens(t, "skills/fyr-review/SKILL.md", []string{"references/branch-diff-review.md"}, nil)
	assertFileTokens(t, "skills/fyr-review/references/lens-briefs.md", []string{"not_examined"}, nil)
}

func checkP30BashNoclobberContract(t *testing.T) {
	t.Helper()
	assertFileTokens(t, "skills/bash/SKILL.md", []string{
		"set -C",
		"noclobber",
		"O_CREAT|O_EXCL",
		"flock",
		"mkdir",
		"BUG-005",
		"rust-coreutils",
		"go test -race -count=10",
	}, nil)
}

func checkD13DreamHarnessParity(t *testing.T) {
	t.Helper()
	assertFileTokens(t, "skills/fyr-release/SKILL.md", []string{
		"DREAM.md",
		"dream-proposal-sync:",
		"dream-proposal-orphan:",
		"fyr auto resume",
	}, []string{
		"todo-proposal-sync:",
		"todo-proposal-orphan:",
	})
	assertFileTokens(t, "skills/fyr-handoff/SKILL.md", []string{
		"DREAM.md",
		"single active-work index",
		"ADR-541`/`ADR-548",
		"zero remaining active work",
	}, []string{
		"single pending-work index",
		"zero remaining work",
	})
	assertFileTokens(t, "skills/fyr-init-project/assets/TODO.md", []string{
		"single active-work index",
		"ADR-541/ADR-548",
		"zero remaining active work",
	}, []string{
		"single pending-work index",
		"zero remaining work",
	})
	for _, path := range []string{
		"skills/fyr-audit/references/harness-pack.md",
		"skills/fyr-feature/SKILL.md",
	} {
		assertFileTokens(t, path, []string{"DREAM.md"}, nil)
	}
}
