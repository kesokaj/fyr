---
name: fyr-review
description: "Multi-lens review (/fyr-review): --code, --security, --simplify, --docs, --prompts, --tests, --resume, --judge, --fix."
argument-hint: "[target] [--code|--security|--simplify|--docs|--prompts|--tests|--all|--resume|--judge <criterion>] [--fix] [--high]"
---

# Review

- **Never self-review or edit without `--fix`:** Parse one scope class, check for shadowing project review agents, pre-shard large diffs (`> 20` files or `> 1,500` lines) before dispatch, run independent read-only subagents in parallel (`review_parallel.py` for 2+ lenses), and merge findings FAIL-first.
- **Cross-family & policy-checked routing:** `PreToolUse` keeps allowed concrete/orchestrator `invoke_subagent` lenses (`reviewer`, `security`, `verifier`) on omitted/`"inherit"` (denying policy-blocked `flash`/`flash_lite` aliases with `[MODEL_POLICY]`); `review_parallel.py` routes concrete cross-family/cross-subfamily models via `fyr models --pick judge --json` (validating overrides via `fyr models policy check` and falling back to `"inherit"` when headless is unavailable); `--code` and `--docs` share one bundled dispatch (DoD requires bundled review on `200+` LOC, `8+` files, or `/fyr-bug`; self-review smaller diffs in `handoff`).
- **Fix loop (`--fix`):** Main agent applies edits (capped at 2 rounds); security medium+ findings require Round 2 resume; every acted report gets `## Outcome`.
- **Routing:** Use `/fyr-review` for diffs, PRs, named paths, `--fix`, `--judge`, and `--resume`; use `/fyr-audit` for whole-repo deep audits with adaptive depth, Harness Pack, and cross-family Disprover.
- **References (conditional load):** Always load `references/lens-briefs.md` (`--docs`/`--prompts`/`--resume` briefs, `review_parallel.py`). Load others only when triggered: `references/security-checklist.md` only on `--security`; `references/branch-diff-review.md` only on branch reviews (`HEAD...work/<branch>` from `main`); `references/fix-and-record.md` when `--fix`, Round 2, or acting on findings (`rebutted`/`## Outcome`).

```
/fyr-review                          # working tree, code lens
/fyr-review --security --docs        # working tree, two lenses, merged record
/fyr-review main..HEAD --all         # range, every lens (except --resume, --judge)
/fyr-review #42 --fix                # PR, code lens, apply findings
/fyr-review internal/api --simplify  # named paths, read whole, simplicity lens
/fyr-review AGENTS.md .agents/rules --prompts   # instruction files, prompt-audit lens
/fyr-review --project --all          # whole repo, every lens
/fyr-review --resume                 # trail-only cold-reader resume check (runs alone)
/fyr-review --judge "<criterion>"    # isolated cross-family judge over diff + verify output
/fyr-review --high                   # strongest model for reviewer and security
```

**Trail:** `~/.gemini/config/skills/fyr-init-project/references/trail.md`; dates via `date +%F`.

## Step 1: Parse

Flags start with `--`: lenses `--code` (default), `--security`, `--simplify`, `--docs`, `--prompts`, `--tests`, `--all` (all except `--resume` and `--judge`), `--resume` (runs alone — any scope token, extra lens, `--all`, `--judge`, or `--fix` is error `"--resume runs alone"`), `--judge "<criterion>"` (consumes the next argument as `<criterion>`; missing `<criterion>` errors); plus `--fix`, `--high`, `--project`.

Non-flag tokens define the scope: `#<digits>` = PR (requires `gh` on PATH), `..` or `git rev-parse --verify` = range/ref (single ref -> `<ref>..HEAD`), existing path = path (checked last so path wins over ref), else error. Allow exactly one scope class (paths, one range/ref, one PR, or `--project`; mixing errors `"one scope per run"`). No scope token -> working tree. Refuse `--fix` with `--project` (`"repo-wide edits need a plan — run the review, then fix per finding as a task"`).

## Step 2: Compute the scope text

Pass this text verbatim to every agent (which echoes it on `Range reviewed:`):
- **Working tree:** `Scope: working tree — changed files: <git diff HEAD --name-only>; untracked, not ignored: <untracked from git status --porcelain, minus .agents/scratch/>; read the diff with git diff HEAD -- <files> and read each untracked file whole.` (Empty lists -> `"nothing to review"`, stop.)
- **Range:** `Scope: commits <a>..<b> (git log <a>..<b>); the diff is git diff <a>...<b>.` Query exact SHAs via `git rev-parse` or pass verified short SHAs verbatim (never manually expand short SHAs to 40 chars); if a target range fails to resolve or `git diff` is unexpectedly empty on a clean/detached `HEAD`, fail closed (`BLOCKED`, `blocking: true`) rather than guessing `HEAD~1..HEAD` or issuing `APPROVE`. For unmerged `work/<branch>` ranges audited from `main`, load and follow `references/branch-diff-review.md`.
- **PR:** `Scope: PR #<n> — files: <gh pr diff <n> --name-only>; the diff is gh pr diff <n>.` (`--fix` requires the PR branch checked out.)
- **Paths:** `Scope: the named files as they are in the working tree, read whole — not a diff: <paths>.`
- **`--project`:** `Scope: the whole repository at HEAD (<git rev-parse --short HEAD>), no diff.`

`<scope>` slug for artifacts: `worktree`, `pr-<n>`, `<a>-<b>` (`/` -> `-`), `project`, or first path basename.

## Step 3: Dispatch — parallel lenses (`--code` and `--docs` share one)

Before dispatching, check `<project>/.agents/agents/` for any `reviewer`, `security`, `verifier`, or `explorer` file/directory or frontmatter `name:` shadowing a harness review agent; if found, stop immediately without writing anything and name the shadowing file.

Every dispatch gets: verbatim scope text, today's date, slug, lens brief, `"Write your artifact under .agents/scratch/agents/; report only means no source edits."`, and a 30-call working budget against the 40-call ceiling (15 for fix re-dispatches) with `"write the artifact early, track tool calls, and call finish with headroom before call 40"`. Subagents follow `review-standards` § 9: invoke `"$HOME/.local/bin/fyr"` by absolute path (avoiding `PATH` shadowing of system `git`/`go`), run upfront `wc -l` + `git diff --stat`, and plan sufficient non-overlapping `read_file` slices (`<= 400–600` lines for source/docs; `<= 800` lines for symlink-free spilled `.system_generated/steps/*/output.txt` or `.agents/scratch/` diffs) because `PreToolUse` read-deduplication tracks file identity. `PreToolUse` preserves omitted/`"inherit"` `Model` on allowed concrete/orchestrator `invoke_subagent` sessions (`reviewer`, `security`, `verifier`, `dreamer`) without forcing `Model="pro"` and denies policy-blocked `flash`/`flash_lite` aliases with `[MODEL_POLICY]` (pin concrete cross-family models via `swarm` or `review_parallel.py`). For 2+ lenses, run `run_workflow` with `<HOME>/.gemini/config/workflows/review_parallel.py` (expanded `$HOME`, never `~`; see `references/lens-briefs.md` for args and `fyr gate --judge` / `fyr land --judge`).
- **Pre-shard large diffs (`> 20` files or `> 1,500` lines):** Run `git diff --numstat` before dispatch; if the diff exceeds `20` files or `1,500` changed lines, partition files by package/subsystem into disjoint shards (`<= 15` files / `<= 1,200` lines each) with explicit file lists in `scope_text` and merge shard findings FAIL-first in Step 4.
- **Search-first & bounded reads (no `[GREP_GUARD]` fallbacks):** Run `fyr search --refs <sym>`, `fyr ast --slice <symbol>` / `--contracts` / `--skeleton <path>` / `--symbol <path>` (via `"$HOME/.local/bin/fyr"`; pass one mutually exclusive mode per call, never `<path>:<line>`), and bounded `read_file` (`StartLine`/`EndLine`). Explicitly forbid shell `rg`, `git grep`, `sed`, `head`, and `nl` fallbacks that trip `[GREP_GUARD]` or burn calls on clamped reads.
- **Tool-call budget & `finish` headroom:** Direct lenses to track their call count, write their artifact by call 12–15, stop opening new files by call 32 (keeping headroom before the 40-call ceiling), list any unread assigned files under `## Not examined` (`not_examined`), and call `finish` cleanly before hitting the cap.
- **Pre-flight budget hygiene:** Direct sharded review/security subagents to follow `references/lens-briefs.md` (`### Sharded Review Pre-Flight Budget Hygiene`): short-circuit zero-match bug-trail queries, dereference annotated tags with `git rev-parse <tag>^{commit}` (or pre-resolved commit SHAs), and run independent pre-flight commands without `&&` chaining.
- **Pre-commit Go diffs:** Run `fyr verify` before dispatching pre-commit review subagents on uncommitted Go changes so `.agents/scratch/verify.stamp` is current and the parent coordinator can end its turn cleanly to await reactive wakeups without a `Stop`-hook block.
- **Lens errors and timeouts:** Retry a lens that errors or times out once; if the retry fails, report it as `not run` (never 0 findings).
- `--high`: Route `reviewer` cross-family via `fyr models --pick judge` (concrete role-only routing with cross-subfamily fallback when Anthropic quota is below floor, checked against `models-policy.json`); `security` inherits the session model.

| Lens | Agent | Slug | Brief |
|---|---|---|---|
| `--code` | `reviewer` | `<scope>-code` | `"Review the scope against review-standards, criteria 1–6 and the rules in §§ 7–8; correctness, security, and rule findings only."` |
| `--security` | `security` | `<scope>` | `"Defensive review of the scope and its blast radius (apply ~/.gemini/config/skills/fyr-review/references/security-checklist.md or .agents/skills/fyr-review/references/security-checklist.md, whichever exists first, on untrusted-repo git, redaction, Python boundary, or shell-guard paths)."` (`--project`: `"every trust boundary in the repository, not a diff's blast radius."`) |
| `--simplify` | `reviewer` | `<scope>-simplify` | `"Keep your report template; findings come only from criteria 1, 5 and 6 (dead code, simplicity, decoupling) plus reuse and efficiency; write not in this lens on criteria 2, 3 and 4; propose the shorter version for each finding; style is not a finding."` |
| `--docs` | `reviewer` | `<scope>-docs` | Verbatim Docs brief in `references/lens-briefs.md` (with `--code`, bundle as ONE dispatch `<scope>-code-docs` under `## Docs lens`; `--project` activates item 9). Do not treat `fyr check` exit `0` as proof of symbol identity on `path:start-end` citations — `fyr check` checks line bounds against file length only, so verify moved/edited declarations cited by `TDD.md` or `SPEC-*`. |
| `--prompts` | `reviewer` | `<scope>-prompts` | Verbatim Prompts brief in `references/lens-briefs.md` (`--project`: `"every instruction file in the repository."`). |
| `--tests` | `verifier` | `<scope>` | `"Run live e2e/smoke suites (fyr verify covers unit, vet, and fyr check) and map every changed source file to its covering test; report only, never patch."` (+ draft `GUIDE-testing` when absent; `--project`: map whole repo). |
| `--project` | `explorer` | `<scope>` | `"Inventory and structure map of the repository: uniformity, orphaned and dead-code candidates."` |
| `--resume` | `explorer` | `project-resume` | Verbatim Resume brief in `references/lens-briefs.md`; store draft as `plan` record `Recon — project resume (<date>)`; main agent fixes at source (`--fix` adds nothing). |
| `--judge "<criterion>"` | `reviewer` (cross-family) | `<scope>-judge` | `"Evaluate strictly against Judge: <criterion> over the scope's diff and verification output only (never the builder's transcript or reasoning). Write .agents/scratch/agents/review-judge-<stamp>.md ending with VERDICT: PASS — <reason> or VERDICT: FAIL — <reason>."` |

Store each agent's `.agents/scratch/agents/<agent>-<stamp>.md` draft (`review` for reviewer/security, `testing` for verifier, `plan` for explorer). Partial turn-limit drafts are noted in the record.

## Step 4: The record

Store single-lens (`--code --docs` or `--judge` alone, no `--fix`) drafts directly as the `review` record; for multi-lens or `--fix`, write a merged `review` record (FAIL-first, verdict per lens including `not run`, severity + confidence, collapsed duplicate `file:line` hits, artifact links, `Not checked`). Append `## Outcome` (`fixed`, `rebutted`, or `left` per finding) when findings are acted on. On `--fix`, Round 2, or when acting on findings (`rebutted`/`## Outcome`), load `references/fix-and-record.md` (rounds, settled findings, clean round, churn stop, rebuttals).

## Step 5: `--fix`

Without `--fix`, report only. With `--fix`, load `references/fix-and-record.md`: apply edits per lens, run project checks bare, log `## Round N`, and resume lens agents in Round 2 (cap: 2 rounds, carrying settled findings unless clean) via `send_message`.

## Step 6: Report

Reply concisely with one verdict per lens (`not run` for failed/timed-out lenses, never 0 findings), the record path, the recommended next step, and a worst-first numbered table of findings (with what `--fix` fixed or rebutted). A review fulfills DoD step 2; remaining DoD steps follow normally.
