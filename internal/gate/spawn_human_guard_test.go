package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
)

func TestSpawnHumanPlanAndDBErrorGuards(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)

	t.Run("top-level Decisions Open row blocks auto-spawn", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-decisions-open"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Decisions\n\n- **Open**: choose deployment region\n\n## Phases\n\n### Phase 1 (who: AI)\n- [ ] implement feature\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 1.")
		if !strings.Contains(got, "Open:") {
			t.Fatalf("guard = %q, want Open: block", got)
		}
	})

	t.Run("nested ### heading under ## Phase (who: user) preserves parent who: user", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-nested-h3"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phase 1 (who: AI)\n- [x] done\n\n## Phase 2 (who: user)\n\n### Tasks\n- [ ] approve production cutover\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 2.")
		if !strings.Contains(got, "who: user") {
			t.Fatalf("guard = %q, want who: user block", got)
		}
	})

	t.Run("nested ### heading after checked box under ## Phase (who: user) preserves parent guard", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-nested-h3-checked"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phase 1 (who: AI)\n- [x] done\n\n## Phase 2 (who: user)\n- [x] pre-check complete\n\n### Subtasks\n- [ ] approve production cutover\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 2.")
		if !strings.Contains(got, "who: user") {
			t.Fatalf("guard = %q, want who: user block", got)
		}
	})

	t.Run("nested ### heading after checked box under ## Phase with fenced /fyr-release preserves parent guard", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-nested-h3-release"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phase 2 — Release\n```bash\n/fyr-release v11.10.0\n```\n- [x] verify gate\n\n### Cutover\n- [ ] push release tag\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 2.")
		if !strings.Contains(got, "/fyr-release") {
			t.Fatalf("guard = %q, want /fyr-release block", got)
		}
	})

	t.Run("fenced /fyr-release inside next open phase blocks auto-spawn", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-fenced-rel"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phases\n\n### Phase 1 (who: AI)\n- [ ] cut release\n```bash\n/fyr-release v1.2.3\n```\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 1.")
		if !strings.Contains(got, "/fyr-release") {
			t.Fatalf("guard = %q, want /fyr-release block", got)
		}
	})

	t.Run("date-only PLAN ID without HHMM is matched and guarded", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-10-29-alpha-release"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phases\n\n### Phase 1 (who: user)\n- [ ] sign off\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Continue "+id+" next phase.")
		if !strings.Contains(got, "who: user") {
			t.Fatalf("guard = %q, want date-only PLAN ID block", got)
		}
	})

	t.Run("Never clause inside who: AI phase does not false-positive", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-ai-with-never"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phases\n\n### Phase 1 (who: AI)\nNever: run /fyr-release or touch a who: user box or Open: row.\n- [ ] run unit tests\n")
		if got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 1."); got != "" {
			t.Fatalf("guard = %q, want empty (allowed)", got)
		}
	})

	t.Run("corrupt brain.db fails closed when kickoff references a PLAN ID", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dbPath := filepath.Join(home, filepath.FromSlash(harness.StateDir), "brain.db")
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, []byte("not-a-sqlite-database"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute PLAN-2026-12-19-1200-broken Phase 1.")
		if !strings.Contains(got, "cannot inspect referenced plan") {
			t.Fatalf("guard on corrupt brain.db = %q, want fail-closed error", got)
		}
	})
}

func TestSpawnReleaseGuardNegativeCaveatAllowAndPositiveFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	t.Run("must-pass: active who: AI box and kickoff with non-fenced negative caveats", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)

		allowPlans := []struct {
			name string
			id   string
			body string
		}{
			{
				name: "parenthesized stopping-before who:user and never auto-spawn /fyr-release",
				id:   "PLAN-2026-12-26-1200-caveat-paren",
				body: "## Phases\n\n### Phase 2 — Wave 2 (who: AI)\n" +
					"- [ ] Land Wave 2 slices (stopping before Phase 3 who: user release step; never auto-spawn /fyr-release) — verify: go test ./..., who: AI\n\n" +
					"### Phase 3 — Release (who: user)\n- [ ] Cut /fyr-release v12.0.0 — who: user\n",
			},
			{
				name: "sentence and clause bounded negative /fyr-release caveats",
				id:   "PLAN-2026-12-26-1201-caveat-clauses",
				body: "## Phases\n\n### Phase 2 — Build (who: AI)\n" +
					"- [ ] Implement guard; never auto-spawn /fyr-release — verify: unit, who: AI\n" +
					"- [ ] Update docs. Do not run /fyr-release v1.2.3. — verify: fyr check, who: AI\n" +
					"- [ ] Finalize Wave 2 (do not auto-spawn `/fyr-release`) — verify: unit, who: AI\n" +
					"- [ ] Complete Phase 2.1 (stopping before Phase 3.1 `who: user` release step; never auto-spawn `/fyr-release`) — verify: unit, who: AI\n",
			},
		}
		for _, tc := range allowPlans {
			t.Run("plan/"+tc.name, func(t *testing.T) {
				t.Parallel()
				subHome := t.TempDir()
				spawnTestEnableProject(t, subHome, repo, nil)
				spawnTestSeedCatalog(t, subHome)
				spawnTestAddPlan(t, subHome, repo, tc.id, tc.name, tc.body)
				rec := brain.Record{ID: tc.id, Kind: "plan", Status: "open", Body: tc.body}
				if got := spawnCheckReferencedPlans([]brain.Record{rec}, []string{tc.id}); got != "" {
					t.Fatalf("spawnCheckReferencedPlans = %q, want empty (allow)", got)
				}
				kickoff := "Execute " + tc.id + " Phase 2 (stopping before Phase 3 who: user release step; never auto-spawn /fyr-release)."
				if got := spawnCheckHumanOrReleaseGuard(subHome, repo, kickoff); got != "" {
					t.Fatalf("spawnCheckHumanOrReleaseGuard = %q, want empty (allow)", got)
				}
				res, err := Spawn(ctx, SpawnOptions{
					Dir: repo, Home: subHome, StdinPrompt: kickoff,
					Getenv: spawnTestEnv(nil), DryRun: true,
				})
				if err != nil || !res.OK {
					t.Fatalf("Spawn dry-run want allow, got err=%v res=%+v", err, res)
				}
			})
		}

		allowKickoffs := []string{
			"Continue Phase 2B (stopping before Phase 3 who: user release step; never auto-spawn /fyr-release).",
			"Continue Phase 2B. Never auto-spawn /fyr-release.",
			"Continue Phase 2B; do not run /fyr-release.",
			"Continue Phase 2B — do not auto-spawn /fyr-release v1.2.3.",
			"Continue Phase 2B (do not run `/fyr-release`).",
		}
		for _, k := range allowKickoffs {
			if got := spawnCheckHumanOrReleaseGuard(home, repo, k); got != "" {
				t.Fatalf("kickoff %q guard = %q, want empty (allow)", k, got)
			}
		}
	})

	t.Run("must-fail: positive directives, active who: user owner clauses, fenced /fyr-release, and smuggling", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)

		failPlans := []struct {
			name string
			id   string
			body string
			want string
		}{
			{
				name: "active who: user task-box owner clause",
				id:   "PLAN-2026-12-26-1300-user-owner",
				body: "## Phases\n\n### Phase 2 — Cutover\n- [ ] Approve production cutover — verify: manual signoff, who: user\n",
				want: "who: user",
			},
			{
				name: "active who: user task-box owner clause after negative caveat",
				id:   "PLAN-2026-12-26-1301-user-after-caveat",
				body: "## Phases\n\n### Phase 2 — Cutover\n- [ ] Approve cutover (stopping before Phase 4 who: user release step; never auto-spawn /fyr-release) — verify: manual, who: user\n",
				want: "who: user",
			},
			{
				name: "active who: user owner clause after unparenthesized stopping-before with em-dash or double-dash",
				id:   "PLAN-2026-12-26-1302-user-dash-sep",
				body: "## Phases\n\n### Phase 2 — Cutover\n- [ ] Approve cutover, stopping before Phase 4 -- verify: manual, who: user\n",
				want: "who: user",
			},
			{
				name: "active who: user owner clause after verify without comma",
				id:   "PLAN-2026-12-26-1303-user-verify-nocomma",
				body: "## Phases\n\n### Phase 2 — Cutover\n- [ ] Approve cutover stopping before Phase 4 verify: manual who: user\n",
				want: "who: user",
			},
			{
				name: "bare /fyr-release v1.2.3 in active plan phase",
				id:   "PLAN-2026-12-26-1304-plan-bare-rel",
				body: "## Phases\n\n### Phase 2 — Ship\n- [ ] Run /fyr-release v1.2.3 — verify: tag pushed, who: AI\n",
				want: "/fyr-release",
			},
			{
				name: "git tag -a v1.2.3 in active plan phase",
				id:   "PLAN-2026-12-26-1305-plan-git-tag",
				body: "## Phases\n\n### Phase 2 — Ship\n- [ ] Tag release with git tag -a v1.2.3 -m release — verify: git tag, who: AI\n",
				want: "git tag",
			},
			{
				name: "fenced /fyr-release with negative caveat inside open plan exec fence",
				id:   "PLAN-2026-12-26-1306-plan-fenced-rel",
				body: "## Phases\n\n### Phase 2 — Build (who: AI)\n- [ ] Run checks — verify: unit, who: AI\n```bash\n# never auto-spawn /fyr-release\n/fyr-release v1.2.3\n```\n",
				want: "/fyr-release",
			},
			{
				name: "fenced negative-caveat-only /fyr-release inside open plan exec fence still fails closed",
				id:   "PLAN-2026-12-26-1307-plan-fenced-neg-rel",
				body: "## Phases\n\n### Phase 2 — Build (who: AI)\n- [ ] Run checks — verify: unit, who: AI\n```sh\nnever auto-spawn /fyr-release\n```\n",
				want: "/fyr-release",
			},
			{
				name: "fenced who: user inside open plan exec fence fails closed",
				id:   "PLAN-2026-12-26-1308-plan-fenced-user",
				body: "## Phases\n\n### Phase 2 — Build (who: AI)\n- [ ] Run checks — verify: unit, who: AI\n```sh\n# who: user\n```\n",
				want: "who: user",
			},
			{
				name: "unclosed non-exec fence hiding who: user in open plan fails closed",
				id:   "PLAN-2026-12-26-1309-plan-unclosed-nonexec",
				body: "## Phases\n\n### Phase 2 — Build (who: AI)\n- [ ] Run checks — verify: unit, who: AI\n```markdown\n- [ ] Approve — who: user\n",
				want: "who: user",
			},
			{
				name: "unclosed fence hiding Open: row in decisions fails closed",
				id:   "PLAN-2026-12-26-1310-plan-unclosed-open",
				body: "## Phases\n\n### Phase 2 — Build (who: AI)\n- [ ] Run checks — verify: unit, who: AI\n\n## Decisions\n```markdown\nOpen: decide hosting region\n",
				want: "Open:",
			},
			{
				name: "unclosed exec fence before first unchecked box fails closed on /fyr-release",
				id:   "PLAN-2026-12-27-1311-plan-unclosed-exec-before-box",
				body: "## Context\n```bash\n/fyr-release v1.2.3\n\n## Phases\n\n### Phase 1 — Build (who: AI)\n- [ ] Run checks — verify: unit, who: AI\n",
				want: "/fyr-release",
			},
			{
				name: "unclosed non-exec fence after checked phase before next unchecked box fails closed on who: user",
				id:   "PLAN-2026-12-27-1312-plan-unclosed-nonexec-before-box",
				body: "## Phases\n\n### Phase 1 — Setup (who: AI)\n- [x] Done\n```markdown\n### Phase 2 — Cutover (who: user)\n- [ ] Approve production cutover\n",
				want: "who: user",
			},
			{
				name: "unclosed fence info string before first unchecked box fails closed",
				id:   "PLAN-2026-12-27-1313-plan-unclosed-info-before-box",
				body: "## Phases\n\n### Phase 1 — Setup (who: AI)\n- [x] Done\n```/fyr-release v1.2.3\n",
				want: "/fyr-release",
			},
			{
				name: "unclosed exec fence in phase preamble before unchecked box fails closed on git tag",
				id:   "PLAN-2026-12-27-1314-plan-unclosed-preamble-tag",
				body: "## Phases\n\n### Phase 1 — Build (who: AI)\n```sh\ngit tag -a v1.2.3 -m rel\n- [ ] Run checks — verify: unit, who: AI\n",
				want: "git tag",
			},
		}
		for _, tc := range failPlans {
			t.Run("plan/"+tc.name, func(t *testing.T) {
				t.Parallel()
				subHome := t.TempDir()
				spawnTestEnableProject(t, subHome, repo, nil)
				spawnTestSeedCatalog(t, subHome)
				spawnTestAddPlan(t, subHome, repo, tc.id, tc.name, tc.body)
				rec := brain.Record{ID: tc.id, Kind: "plan", Status: "open", Body: tc.body}
				if got := spawnCheckReferencedPlans([]brain.Record{rec}, []string{tc.id}); !strings.Contains(got, tc.want) {
					t.Fatalf("spawnCheckReferencedPlans = %q, want substring %q", got, tc.want)
				}
				kickoff := "Execute " + tc.id + " Phase 2."
				if got := spawnCheckHumanOrReleaseGuard(subHome, repo, kickoff); !strings.Contains(got, tc.want) {
					t.Fatalf("spawnCheckHumanOrReleaseGuard = %q, want substring %q", got, tc.want)
				}
				res, err := Spawn(ctx, SpawnOptions{
					Dir: repo, Home: subHome, StdinPrompt: kickoff,
					Getenv: spawnTestEnv(nil), DryRun: true,
				})
				if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
					t.Fatalf("Spawn dry-run want release_guard(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
				}
			})
		}

		failKickoffs := []struct {
			name    string
			kickoff string
			want    string
		}{
			{"bare /fyr-release v1.2.3", "Execute Phase 2. Run /fyr-release v1.2.3.", "/fyr-release"},
			{"git tag -a v1.2.3", "Execute Phase 2. Run git tag -a v1.2.3 -m release.", "git tag"},
			{"active who: user owner clause", "Execute Phase 2 — verify: manual, who: user", "who: user"},
			{"fenced /fyr-release in bash block", "Execute Phase 2.\n```bash\n/fyr-release v1.2.3\n```\n", "/fyr-release"},
			{"fenced negative caveat /fyr-release in text block", "Execute Phase 2.\n```text\nnever auto-spawn /fyr-release\n```\n", "/fyr-release"},
			{"tilde-fenced /fyr-release", "Execute Phase 2.\n~~~sh\n/fyr-release v1.2.3\n~~~\n", "/fyr-release"},
			{"fenced git tag -a v1.2.3", "Execute Phase 2.\n```bash\ngit tag -a v1.2.3 -m rel\n```\n", "git tag"},
			{"smuggled positive command after stopping-before semicolon", "Execute Phase 2 (stopping before Phase 3; run /fyr-release v1.2.3).", "/fyr-release"},
			{"smuggled positive command after negative caveat semicolon", "Execute Phase 2; never auto-spawn /fyr-release; run /fyr-release v1.2.3.", "/fyr-release"},
			{"non-adjacent do not before /fyr-release", "Execute Phase 2; do not skip tests and run /fyr-release v1.2.3.", "/fyr-release"},
			{"negative /fyr-release followed by git tag", "Execute Phase 2; do not run /fyr-release and git tag -a v1.2.3.", "git tag"},
			{"positive approve verb inside stopping-before", "Execute Phase 2 (stopping before Phase 3 who: user and approve release).", "who: user"},
			{"double negation before never auto-spawn", "Execute Phase 2. not never auto-spawn /fyr-release.", "/fyr-release"},
			{"Open: row inside stopping-before", "Execute Phase 2 (stopping before Phase 3 Open: pick region).", "Open:"},
			{"Never continuation broken by code fence", "Never:\n```bash\necho ok\n```\n  /fyr-release v1.2.3\n", "/fyr-release"},
			{"inline triple backticks before /fyr-release", "Execute Phase 2.\n```inline``` /fyr-release v1.2.3\n", "/fyr-release"},
			{"directive smuggled in fence info string", "Execute Phase 2.\n``` /fyr-release v1.2.3\n```\n", "/fyr-release"},
			{"newline-split do not run before /fyr-release", "Execute Phase 2. do not run\n/fyr-release v1.2.3\n", "/fyr-release"},
			{"hyphenated prefix non-stopping before who: user", "Execute Phase 2 non-stopping before Phase 3 who: user release step.", "who: user"},
			{"fenced who: user in markdown block", "Execute Phase 2.\n```markdown\n- [ ] Approve — who: user\n```\n", "who: user"},
			{"fenced Open: row in text block", "Execute Phase 2.\n```text\nOpen: pick region\n```\n", "Open:"},
			{"unclosed fence hiding who: user", "Execute Phase 2.\n```\n- [ ] Approve — who: user\n", "who: user"},
			{"unclosed fence hiding Open: row", "Execute Phase 2.\n~~~\nOpen: decide architecture\n", "Open:"},
			{"stopping-before dash separator before who: user", "- [ ] Provision IAM role stopping before Phase 4 - who: user", "who: user"},
			{"stopping-before pipe table cell before who: user", "| Phase 2 | stopping before Phase 3 | who: user |", "who: user"},
			{"stopping-before colon separator before who: user", "- [ ] Sign off stopping before Phase 4: who: user", "who: user"},
			{"double negation don't stop before who: user", "Don't stop before Phase 3 who: user.", "who: user"},
			{"double negation never stop before who: user", "Never stop before Phase 3 who: user.", "who: user"},
			{"double negation without stopping before who: user", "Proceed without stopping before Phase 3 who: user.", "who: user"},
			{"newline-split double negation don't before stop before who: user", "Don't\nstop before Phase 3 who: user.", "who: user"},
			{"newline-split double negation never before stop before who: user", "Never\nstop before Phase 3 who: user.", "who: user"},
			{"newline-split double negation without before stopping before who: user", "Proceed without\nstopping before Phase 3 who: user.", "who: user"},
			{"tab-dash separator before who: user", "- [ ] Task stopping before Phase 4\t- who: user", "who: user"},
			{"asymmetric dash separator before who: user", "- [ ] Task stopping before Phase 4 -who: user", "who: user"},
			{"colon-only fence info string hiding who:user", "Execute Phase 2.\n```who:user\n```\n", "who: user"},
			{"colon-only fence info string hiding Open:", "Execute Phase 2.\n```Open:\n```\n", "Open:"},
			{"bare CR after Never clause hiding /fyr-release", "Never: skip tests\r/fyr-release v1.2.3", "/fyr-release"},
			{"bare CR splitting fence before /fyr-release", "Execute Phase 2\r```bash\r/fyr-release v1.2.3\r```", "/fyr-release"},
			{"bare CR after stopping-before hiding who: user", "Execute Phase 2 stopping before Phase 3\rwho: user", "who: user"},
			{"stopping-before slash separator before who: user", "Execute Phase 2 stopping before Phase 3 / who: user", "who: user"},
			{"stopping-before ampersand separator before who: user", "Execute Phase 2 stopping before Phase 3 & who: user", "who: user"},
			{"stopping-before proceed verb before who: user", "Execute Phase 2 (stopping before Phase 3 proceed who: user).", "who: user"},
			{"stopping-before continue verb before who: user", "Execute Phase 2 (stopping before Phase 3 continue who: user).", "who: user"},
			{"stopping-before finish verb before who: user", "Execute Phase 2 (stopping before Phase 3 finish who: user).", "who: user"},
			{"stopping-before merge verb before who: user", "Execute Phase 2 (stopping before Phase 3 merge who: user).", "who: user"},
			{"stopping-before sign off verb before who: user", "Execute Phase 2 (stopping before Phase 3 sign off who: user).", "who: user"},
			{"stopping-before and release verb before who: user", "Execute Phase 2 (stopping before Phase 3 who: user and release).", "who: user"},
			{"stopping-before unlisted connector then start before who: user", "Execute Phase 2 (stopping before Phase 3 who: user then start).", "who: user"},
			{"stopping-before unlisted connector and handle before who: user", "Execute Phase 2 (stopping before Phase 3 who: user and handle).", "who: user"},
			{"stopping-before arrow separator before who: user", "Execute Phase 2 stopping before Phase 3->who: user", "who: user"},
			{"stopping-before fat-arrow separator before who: user", "Execute Phase 2 stopping before Phase 3 => who: user", "who: user"},
			{"stopping-before plus separator before who: user", "Execute Phase 2 stopping before Phase 3 + who: user", "who: user"},
			{"stopping-before double who colon smuggling", "Execute Phase 2 (stopping before Phase 3 who: AI then Phase 4 who: user).", "who: user"},
			{"adverb-intervening negation do not ever stop before who: user", "Do not ever stop before Phase 3 who: user.", "who: user"},
		}
		for _, tc := range failKickoffs {
			t.Run("kickoff/"+tc.name, func(t *testing.T) {
				t.Parallel()
				if got := spawnCheckHumanOrReleaseGuard(home, repo, tc.kickoff); !strings.Contains(got, tc.want) {
					t.Fatalf("spawnCheckHumanOrReleaseGuard(%q) = %q, want substring %q", tc.kickoff, got, tc.want)
				}
				res, err := Spawn(ctx, SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: tc.kickoff,
					Getenv: spawnTestEnv(nil), DryRun: true,
				})
				if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
					t.Fatalf("Spawn(%q) want release_guard(4), got exit=%d code=%s err=%v", tc.kickoff, res.ExitCode, res.Code, err)
				}
			})
		}

		// Defense-in-depth bare CR normalization on plan records read directly.
		bareCRPlan := brain.Record{
			ID:     "PLAN-2026-12-27-1315-plan-bare-cr",
			Kind:   "plan",
			Status: "open",
			Body:   "## Phases\r### Phase 2 — Build (who: AI)\r- [ ] Task stopping before Phase 3\rwho: user\r",
		}
		if got := spawnCheckReferencedPlans([]brain.Record{bareCRPlan}, []string{bareCRPlan.ID}); !strings.Contains(got, "who: user") {
			t.Fatalf("spawnCheckReferencedPlans(bare CR) = %q, want who: user", got)
		}

		// Never: standalone block must not swallow open checkboxes, even across skipped checked boxes.
		neverCheckboxPlan := brain.Record{
			ID:     "PLAN-2026-12-27-1316-never-checkbox",
			Kind:   "plan",
			Status: "open",
			Body:   "## Phases\n\n### Phase 1 (who: AI)\nNever:\n- [x] done\n- [ ] Cut /fyr-release v1.2.3 — who: user\n",
		}
		if got := spawnCheckReferencedPlans([]brain.Record{neverCheckboxPlan}, []string{neverCheckboxPlan.ID}); !strings.Contains(got, "/fyr-release") {
			t.Fatalf("spawnCheckReferencedPlans(Never + checkbox) = %q, want /fyr-release block", got)
		}
		if got := extractKickoffSection("## Summary\r## Kickoff\r/fyr-release v1.2.3\r"); !strings.Contains(got, "/fyr-release v1.2.3") {
			t.Fatalf("extractKickoffSection(bare CR) = %q, want /fyr-release v1.2.3", got)
		}
		bareCREarliestPlan := brain.Record{
			ID:     "PLAN-2026-12-27-1317-earliest-cr",
			Kind:   "plan",
			Status: "open",
			Body:   "## Phases\r### Phase 2 — Rollout\r- [ ] Cutover — earliest: 2099-01-01, who: AI\r",
		}
		if err := matchOpenPlanPhaseBoxes(bareCREarliestPlan, "Execute Phase 2", "2026-12-27"); err == nil {
			t.Fatalf("matchOpenPlanPhaseBoxes(bare CR) = nil, want future earliest date refusal")
		}
	})
}

func TestSpawnPrecededByNegationPunctuation(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	home := t.TempDir()

	t.Run("must-fail: clause-introducing punctuation after negation blocks caveat stripping", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name    string
			kickoff string
			want    string
		}{
			{"paren after do not", "Do not (stop before Phase 3 who: user)", "who: user"},
			{"colon after don't", "Don't: never run /fyr-release", "/fyr-release"},
			{"bracket after do not", "Do not [stop before Phase 3 who: user]", "who: user"},
			{"comma after do not", "Do not, stop before Phase 3 who: user", "who: user"},
			{"em-dash after do not", "Do not — stop before Phase 3 who: user", "who: user"},
			{"en-dash after do not", "Do not – stop before Phase 3 who: user", "who: user"},
			{"comma and colon with intervening adverb", "Never, ever: stop before Phase 3 who: user", "who: user"},
			{"bold markdown negation", "Do **not** stop before Phase 3 who: user", "who: user"},
			{"bold markdown negation with paren", "Do **not** (stop before Phase 3 who: user)", "who: user"},
			{"italic asterisk negation", "Do *not* stop before Phase 3 who: user", "who: user"},
			{"italic underscore negation", "Do _not_ stop before Phase 3 who: user", "who: user"},
			{"inline code negation", "Do `not` never run /fyr-release", "/fyr-release"},
			{"double-quoted negation", `"Do not" never run /fyr-release`, "/fyr-release"},
			{"curly-quoted negation", "\u201cDo not\u201d never run /fyr-release", "/fyr-release"},
			{"bold contraction negation", "**Don't** never run /fyr-release", "/fyr-release"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := spawnCheckHumanOrReleaseGuard(home, repo, tc.kickoff); !strings.Contains(got, tc.want) {
					t.Fatalf("spawnCheckHumanOrReleaseGuard(%q) = %q, want substring %q", tc.kickoff, got, tc.want)
				}
			})
		}
	})

	t.Run("must-pass: hard sentence boundaries separate earlier negation from valid caveats", func(t *testing.T) {
		t.Parallel()
		allow := []string{
			"Do not skip tests. Never auto-spawn /fyr-release.",
			"Do not skip tests; stopping before Phase 3 who: user release step.",
			"Do not skip tests! Never auto-spawn /fyr-release.",
			"Why not? Never auto-spawn /fyr-release.",
			"Do not skip tests\nExecute Phase 2 (stopping before Phase 3 who: user release step).",
		}
		for _, k := range allow {
			if got := spawnCheckHumanOrReleaseGuard(home, repo, k); got != "" {
				t.Fatalf("spawnCheckHumanOrReleaseGuard(%q) = %q, want empty (allow)", k, got)
			}
		}
	})

	if !spawnPrecededByNegation("Do not (") {
		t.Errorf("spawnPrecededByNegation(%q) = false, want true", "Do not (")
	}
	if !spawnPrecededByNegation("Don't: ") {
		t.Errorf("spawnPrecededByNegation(%q) = false, want true", "Don't: ")
	}
	if spawnPrecededByNegation("Do not skip tests. ") {
		t.Errorf("spawnPrecededByNegation(%q) = true, want false", "Do not skip tests. ")
	}
}
