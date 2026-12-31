---
name: fyr-swarm
description: "Parallel multi-agent execution (/fyr-swarm) for 3+ independent slices via run_workflow or /swarm, Files: leases, fyr gate/land."
argument-hint: "[plan-id or task slices]"
---

# Swarm — Multi-Agent Parallel Execution

Use parallel execution only when 3+ genuinely independent slices justify coordination overhead (never wrap a single-slice or trivial mechanical edit in a workflow), and keep workers isolated (`workspace="share"`), write-bounded (`Files:`), and deterministically gated (`fyr gate` + `fyr land`). Before dispatching Wave 1, commit the active `PLAN-*` mirror under `TODO.md` `## Now` on `main` (so scratch worktrees pass `fyr check` on first `fyr land`), mark post-wave integration, multi-lens review, and closeout phases coordinator-only (keeping `who: AI` Closeout in a dedicated phase strictly before any `who: user` Release phase so `release_guard` exit `4` never blocks AI closeout), and run a baseline `fyr check` on the coordinator checkout to separate pre-existing doc/spec drift from wave changes; see `references/slice-leases-and-landing.md` for coupled-contract slice leases and pre-gate repo-root ratchet tests, and `references/slice-sizing.md` for pre-dispatch lease closure, `<= 6`-file / `1–2`-package slice budgets, and `> 96 KiB` judge fallbacks. On `PRE_INVOCATION` turns with `Directive: COORDINATE_SUBTASKS`, the `fyr` pre-hooks supply pre-split `Subtasks`, advisory `[COORDINATOR_GUARD]` reminders, and automatic `[FYR_WORKER_CAPSULE]` worker enrichment.

## Orchestration routing table

| Work shape | Tool | What `fyr` controls |
|---|---|---|
| One track or 1–2 slices | Plan and execute in main session | Turn-0 capsule, read clamp, `Stop` stamp, `fyr verify`, `fyr close` |
| Single recon or blind judgement (`reviewer`, `security`, `verifier`, `explorer`) | `invoke_subagent` | Guarded model routing + `[FYR_WORKER_CAPSULE]` |
| 3+ independent slices (`PLAN-*` wave, multi-file refactor, parallel review) | `run_workflow` (`workflows/phase_loop.py` with stateful `inherit` `builder` + `workspace="share"`, policy-checked concrete judge models, or `workflows/review_parallel.py` for read-only reviews) | Disjoint `Files:` validation, single-slice mechanical wrap refusal, `<= 2` Defect Packet loop-back, anti-stuck governor, `fyr gate` per branch, wave-staged or sequential `fyr land` |
| 3+ slices where workers negotiate interfaces mid-flight | Native `/swarm` (`workspace="share"`, `Files:` lease) | `Files:` lease, `[FYR_WORKER_CAPSULE]`, `fyr gate`, `fyr land` |
| Hard single-surface bug or deep trade-off | Recommend `/boost` to operator (routing row only) | Normal session gates |
| Multi-day autonomous campaign | Recommend `/teamwork` or `/goal` to operator (routing row only) | Per-milestone `fyr verify` from `PLAN-*` |

## Coordinator pre-hook workflow (`COORDINATE_SUBTASKS`)

When `PRE_INVOCATION` returns `Directive: COORDINATE_SUBTASKS` (`Route: /fyr-swarm (isolated subtasks; zero shared memory)`), act as Coordinator over isolated slices instead of editing source files directly on the main checkout.

```mermaid
flowchart LR
    preInv["PRE_INVOCATION\n(COORDINATE_SUBTASKS)"] --> inspect["Read enrichment:\nSubtasks + context capsule"]
    inspect --> dispatch["Dispatch workers\n(Files: + workspace=share)"]
    dispatch --> preTool["PreToolUse\n(inject [FYR_WORKER_CAPSULE];\nadvisory [COORDINATOR_GUARD])"]
    preTool --> land["fyr gate ->\nwave/sequential fyr land"]
```

1. **Respect directive precedence:** `PASS_THROUGH` > `COORDINATE_SUBTASKS` (`len(subtasks) >= 3`) > `ANSWER_ONLY` / `CORRECTION` > `ENRICH_AND_PROCEED`. On `PRD.md` or ADR conflicts, flag them with the operator via `ask_question` before dispatching workers.
2. **Consume `Subtasks:`:** Contains up to `6` deterministic slices (`id`, `role`, `goal`, `files`, `skills`, `verify`) with pairwise-disjoint `files` (fileless exploration slices omit `files`). Cap parallel builder slices at `<= 6` files (within `1–2` Go packages) so workers stay within the `120`-call `[SUBAGENT_BUDGET]` ceiling and the `96 KiB` `--judge` split-diff cap; before locking `Files:` leases for symbol deletions, renames, or signature changes, run `fyr ast --affected` and include every production and `_test.go` caller, and pre-split `8+`-file phases before Wave 1 dispatch (see `references/slice-sizing.md`). Use these slices to populate your `Files:` write leases and per-slice verification commands.

## Quota check & prefix model routing

1. Run `agy -p "/usage"` (or check `fyr models`) before spawning any parallel wave; record per-dispatch routing (`Dispatch: <ROLE> · <scope> · <model-id> · <THINKING> [· quota <pct>]`) in briefs/scratch rather than emitting a wait-note summary callout (`context/AGENTS.md` reserves the `> **fyr**` summary callout for the final reply only).
2. `PreToolUse` enforces `~/.config/fyr/models-policy.json` (`disabled_models`, `allowed_models`, hybrid `role_preferences.{model,fallback_models,subfamily,effort}`) across `swarm`, `invoke_subagent`, `run_workflow`, and bash `CreateConversation` calls:
   - **`swarm` (`action="add"` and `action="model"`):** Validates explicit models against `models-policy.json` (denying blocked models with `[MODEL_POLICY]`) and injects concrete role picks from `fyr models --pick <role>` (`--tier` is a deprecated no-op) when omitted or `auto`:
     - `builder-<slice>` / `coder-<slice>` -> concrete `builder` pick (`fyr models --pick builder`).
     - `reviewer-<slice>` / `judge-<slice>` / `security-<slice>` / `verifier-<slice>` -> concrete cross-family pick at `>= 20%` weekly and `>= 30%` 5h Anthropic quota, else cross-subfamily fallback (distinct subfamily from session/builder). Blocked/weak overrides are denied.
     - `explorer-<slice>` / `docs-<slice>` -> concrete `explorer` / `documentation` pick (never bare `flash` aliases when policy blocks flash).
   - **`invoke_subagent` & session guards:** Omit `Model` or pass `"inherit"` on allowed concrete/orchestrator sessions and `browser` (no forced `"pro"` rewrite); pin concrete cross-family models via `swarm` or headless workflows. Policy-blocked `"flash"`/`"flash_lite"` aliases are denied with `[MODEL_POLICY]` (rewritten to `"inherit"` on `browser`). `PreInvocation` emits a non-blocking `[MODEL_POLICY_VIOLATION]` warning on policy-blocked interactive sessions, and bash `CreateConversation` curls with bare tier aliases or omitted `"model"` are denied with `[MODEL_POLICY]`.
3. In native `/swarm`, switch a `waiting` worker's model with `swarm(action="model", ...)` (policy-checked) — never `kill` and `add` a fresh conversation just to change models.

## Write-lease brief (`Files:` header) & JIT `[FYR_WORKER_CAPSULE]`

Give every editing worker its own `workspace="share"` copy and disjoint `Files:` paths — two active workers never edit the same file. Each worker starts fresh and sees zero parent context, so keep briefs self-contained in one canonical format (shared with `fyr-handoff` § The worker-mode Kickoff):

- **`PLAN-*` header mapping:** When dispatching from a multi-phase `PLAN-*` (`fyr record get <PLAN-ID>`), map each worker phase's headers directly: `files:` -> `Files:` (and `--lease` in `fyr gate` / `fyr land`), `model:` -> dispatch `Model`/`model` and `Model:` line (omit if unset), `base-check:` -> worker's fast inner-loop verification command in `Done when:`, and `judge:` / `judge-model:` -> coordinator's `fyr gate --judge "<criterion>" [--judge-model <id>]` and `fyr land --judge "<criterion>" [--judge-model <id>]` (default `judge: none` on deterministic slices; keep worker `judge:` criteria strictly inside `Files:` and never assert coordinator-owned `TODO.md` or `PLAN-*` updates forbidden by worker `Never:`).

```text
Files: <comma-separated repo-relative files or dirs>
Project: this clone, the current directory; never another checkout. Read AGENTS.md, then <fyr record get PLAN-ID; do phase of PLAN-ID only, as a worker | do this task only, as a worker, with no plan: exact task>.
Model: <trimmed model ID; omit line when unset>
Standing approvals (closed set): <phase who: AI boxes or task> and named tests (<base-check or targeted test>); optional change record (or scratch draft if run_workflow lacks trail access); commit on branch work/<name>[-r2] with zero trailers; git checkout --detach HEAD (share worktrees); closing handoff.
Never: push; tick PLAN-* or TODO.md; store records other than closing handoff (and optional change; draft other artifacts under .agents/scratch/agents/ early); merge; touch main; a who: user box or Open: row; a release; a deploy; a real-home install; fyr metrics ingest; fyr continue spawn; edit outside Files:.
Budget & artifact: <= 40 tool calls for specialized subagents (<= 120 for self); write any draft/artifact early under .agents/scratch/agents/, then update it (omit ArtifactMetadata on write_file/edit_file because .agents/scratch/ is a workspace path, not <appDataDir>/brain/<conversation-id>).
Done when: <Checkpoint expect or targeted base-check/test passes> (where Done when names an item under Never, Never wins: name it in the handoff for the coordinator), git checkout --detach HEAD (share worktrees), closing handoff stored, and [done] branch=work/<name> commit=<short-sha> (or finish JSON in run_workflow).
```

- **Automatic `[FYR_WORKER_CAPSULE]` JIT overwrite:** For allowed `invoke_subagent` (`Prompt`) and `swarm(action="add")` (`brief`) calls, `PreToolUse` merges `Model` / `model` routing with an appended `[FYR_WORKER_CAPSULE]` (`<= 1,200 B` wrapped in `=====<18-hex>=====` fences) when **(1)** the brief names file/symbol tokens or `Files:` paths OR `workspacePaths`/`cwd`/`--dir` resolves a checkout, **AND (2)** context lookup finds Hop-0 symbols, `validity >= 0.40` records/memories, or a skill digest (or `coordinator-only` mode is active). Your leading `Files:` header stays verbatim at the top without duplication, and remaining budget fills in strict order: `<= 3` records/memories (`140 B` note cap) > top `1` skill digest (`<= 400 B`) > `Hop-0` AST slice (`<= 600 B`).
- **Idempotency & fallback:** Prompts already carrying `[FYR_WORKER_CAPSULE]` and targetless prompts without an explicit checkout are left untouched. Always keep `Files:` and critical constraints in the brief itself so workers remain self-contained even if a caller ignores non-`Model` `Overwrite` keys.
- **`run_workflow` literal safety & automated phase loop (`workflows/phase_loop.py`):** `PreToolUse` validates `run_workflow` `agent(model=...)` calls against `models-policy.json` (denying blocked models/flash aliases with `[MODEL_POLICY]`, rewriting `browser` to `"inherit"`, and preserving concrete/orchestrator `"inherit"`) without mutating Python string literals, so embed `Files:` and relevant context directly in `run_workflow` `agent()` prompts and require calling `finish` matching the script's `schema`. Validate `run_workflow` Python scripts (which support top-level `await`) via `python3 -c "import ast; ast.parse(open('<script>').read(), mode='exec')"` — never `python3 -m py_compile` (fails on top-level `await` and leaves dirty `__pycache__`). Because `phase_loop.py` forbids workers from editing `PRD.md`, dispatch operator-approved `PRD.md` edits via a direct `builder` subagent instead. For parallel build waves with disjoint leases, prefer `workflows/phase_loop.py` (installed at `<HOME>/.gemini/config/workflows/phase_loop.py`, using expanded `$HOME`, never literal `~`):
  1. Validates pairwise-disjoint `files` leases across `slices` up front and refuses single-slice mechanical wraps (run single-slice mechanical edits directly in the main session or via one direct subagent instead).
  2. Spawns one stateful `builder` subagent (`agents/builder/agent.md`, `type_name="builder"`, `workspace="share"`) per slice on `"inherit"` (legacy `model_tier`/`intent_tier` and bare tier aliases are rejected) so Round 2 runs in the same conversation with full context. Workers run fast non-`-race` scoped inner-loop checks (`go test <packages>` or `verify_cmd`); authoritative `-race` runs at `fyr land` / final `fyr verify`.
  3. Runs deterministic `fyr gate` (`--lease`, `--max-lines`, defaulting to `judge: none` on deterministic slices; cross-family `--judge` with concrete policy-checked `--judge-model` or opt-in `judge_panel` + `panel_consensus` only when a semantic criterion is set and intent gating is inactive) and optional scoped `reviewer`/`security`/`verifier` (`model="inherit"` or headless concrete pick).
     - **Opt-in intent round gating (`check_intent=true` or slice `intent_criterion`):** When active (with `cross_family=true`), `workflows/phase_loop.py` invokes `fyr check-intent --json --base <base> --target <branch>`, merges any distinct `judge_criterion` into that single call, omits `--judge` on `fyr gate`, spills intent anchors `> 2048 B` via `--intent-file`, and skips working-tree `.agents/scratch/intent-check.stamp` IO.
  4. On `FAIL` (or `DRIFT`/`BLOCKED` from `fyr check-intent`), builds a structured `DefectPacket` (`round`, `source`, `findings`, `error_hash`, `required_fixes`) and loops back to the same stateful `builder` (`<= 2` rounds).
  5. Enforces the fail-closed anti-stuck governor: out-of-lease edit (immediate halt, no loop-back), Round-1 judge circuit-breakers (`JUDGE_DIFF_CAP` / `JUDGE_INFRA_ERROR`), repeating `error_hash` (stuck loop), round-2 `FAIL`, builder `BLOCKED`, or call-cap breach escalates (`status="ESCALATE"`) with zero partial landings by default (`land_partial=false`), while still emitting `ready_branches` (`slice_id`, `branch`, `commit`, `files`) for every gate-passing slice so the Coordinator can recover without re-building passing slices.
  6. When slices pass (`land=true`) and `wave_land=true` (default) with `>= 2` passing slices, writes a symlink-safe `0600` manifest under `.agents/scratch/` and invokes `fyr land --wave-file <manifest> --json` once to stage disjoint branches in one scratch worktree with a single authoritative full `Verify` and `bisectedBranch` recovery (on failure: sets `halt_code="LAND_FAIL"`, skips `final_verify`, and excludes failing/bisected branches from `ready_branches`). Single passing slices or `wave_land=false` use single-branch `fyr land` sequentially followed by `fyr verify --if-fresh` on `main`.

## Coordinator write notice (`[COORDINATOR_GUARD]`)

On automatic `COORDINATE_SUBTASKS` turns (`subtask_count >= 3` on `FEATURE`/`TASK` turns in `vet_history`), `PreToolUse` emits an advisory `[COORDINATOR_GUARD]` notice (zero hard edit denials) reminding the Coordinator to delegate multi-slice edits to isolated `workspace="share"` workers. An explicit opt-in regular `coordinator-only` marker (`<root>/.agents/scratch/coordinator-only` or `~/.config/fyr/coordinator-only`) still enforces a hard block on unexempt main-checkout edits until removed or bypassed.

| Write surface | Decision | Notes |
|---|---|---|
| Main checkout source or root docs (except `TODO.md`) | `advisory notice` on auto-`COORDINATE_SUBTASKS`; `hard block` on opt-in `coordinator-only` | Auto multi-slice turns advise without blocking; explicit `coordinator-only` markers block unexempt writes |
| `.agents/scratch/**` and `TODO.md` | `allow` (silent) | Disabled for `.agents/scratch/**` if `.agents/scratch` contains symlinks |
| Linked git worktrees (`workspace="share"` / `"branch"`) | `allow` (silent) | `commonDir != <root>/.git` lets isolated workers edit leased files freely |
| Worker brief sessions (`isWorkerBriefPrompt`) | `allow` (silent) | Matches `[FYR_WORKER_CAPSULE]`, `Project: this clone`, `"This is a Kickoff written by fyr auto."`, `Standing approvals:`, or leading `Files:` |
| Operator `!`-prefixed prompt (`!`) | `allow` (silent) | Persisted in `vet_history` for intentional direct Coordinator edits |

## Watchdog breakers & silent-hang recovery

- **In-band `PreToolUse`/`PostToolUse` Watchdog:**
  - `[INTERACTIVE_STDIN]` blocks interactive editors, pagers, and prompts waiting on stdin, and injects `export GIT_TERMINAL_PROMPT=0; ` via `Overwrite` for network `git` commands.
  - `[POLL_LOOP]` denies `>= 3` consecutive `manage_task` / `manage_subagents` `list`/`status` polls; end the turn to await wakeup or run `fyr watch --check`.
  - `[ERROR_LOOP]` denies `>= 3` consecutive identical failing tool calls or `A-B-A-B` failing error loops recorded across `PreToolUse` and `PostToolUse` in `watchdog_ring` (exempting `finish`, `send_message`, `.agents/scratch/agents/` writes, and `git` commit steps).
  - `[SUBAGENT_BUDGET]` warns at `25`/`90` and blocks at `40` tool calls for specialized subagents (`120` for `self`), nudging completion via artifact write or `finish`.
  - `[CHURN_WARN]` / `[CHURN_BREAKER]` warns at `5` same-file edits or `3` edit-fail thrash cycles and denies at `8` / `4` in the current turn without a passing `run_command` check or newer `intent-check.stamp` (exempts `.agents/scratch/agents/`, `TODO.md`, and `PLAN*.md`).
  - `[LEASE_DRIFT]` (worker-only) denies writes outside the worker brief's `Files:` lease on isolated worker sessions (linked worktrees or non-`main` roles; exempts `.agents/scratch/agents/`).
  - `[MID_FLIGHT_COMPASS]` / `[INTENT_DRIFT]` injects compact (`<= 600 B`, once-per-state) `PreInvocation` alerts on live `DRIFT`/`BLOCKED` `intent-check.stamp`, disjoint multi-package scope drift, or `12`-call milestones, and `Stop` continues once on live `DRIFT`/`BLOCKED`.
  - `[PRE_COMPACT_DUE]` / `[PRE_COMPACT_HARD]` & `[FYR_COMPACT_REHYDRATE]`: Mid-turn compass emits `[PRE_COMPACT_DUE]` once per generation at `80%` of the calibrated knee and `[PRE_COMPACT_HARD]` at `100%`; `PreToolUse` and `PreInvocation` both sync `CHECKPOINT` generations so `read_ledger` never emits false `[UNCHANGED]` denials after compaction, and the next `PreInvocation` injects `[FYR_COMPACT_REHYDRATE]`.
- **Silent-hang recovery:** Pair child dispatches with `schedule(TimerCondition: "<id>", DurationSeconds: 90)` instead of polling. If a timer fires or a worker appears stalled, inspect read-only with `fyr watch --check --conv <id> --json` (exits `1` with `[INTERACTIVE_WAIT]`, `[STUCK_NO_PROGRESS]`, or `[BUDGET_NEAR_LIMIT]`).

## Wave gate & wave-staged / sequential landing (`fyr gate` -> `fyr land`)

1. **Gate every finished slice (strictly serialized):** From the coordinator tree, check each completed worker worktree/branch against its lease (optionally adding `--judge` for an isolated `Network: true` cross-family diff + `verify.stamp` verdict logged to `metrics.db` `judge_verdicts`, with `--judge-model` to override the auto-picked model, or opt-in `--judge-panel [--panel-consensus 2/3|3/3] [--judge-models m1,m2,m3]` for a 3-sandbox diverse panel capped at 2 tries that writes a `0600` dissent artifact and halts `phase_loop.py` immediately on `ESCALATE`, `JUDGE_DIFF_CAP`, or `JUDGE_INFRA_ERROR`):
   ```bash
   fyr gate --lease "<comma-separated Files lease>" [--max-files N --max-lines M] [--judge "<acceptance criterion>" [--judge-model <id> | --judge-panel [--panel-consensus 2/3|3/3] [--judge-models m1,m2,m3]]] <worker-worktree-or-branch>
   ```
   - **Diff & judge caps:** `fyr gate` defaults to `50` files and `1500` lines (`--max-files`/`--max-lines` override legitimately large shards after checking `git diff --stat`), and `--judge` caps split-diff payloads at `96 KiB` (`120 KiB` total prompt) — for `60–96 KiB` diffs, pass a faster policy-allowed cross-family concrete judge model (`--judge-model <id>`, resolved via `fyr models --pick judge` or `models-policy.json` `role_preferences`, verified with `fyr models policy check`; `--tier` is a deprecated no-op) to avoid 3-minute timeouts; when a verified slice branch diff exceeds `96 KiB`, dispatch an isolated read-only `reviewer` subagent over the slice branch 3-dot diff writing only to `.agents/scratch/agents/` as fallback (see `references/slice-sizing.md`).
   - **Avoid stale-HEAD `--judge` stamps on multi-wave branches:** Do not run pre-land `fyr gate <branch> --judge` against a worktree whose `verify.stamp` does not match target HEAD; run `fyr land --judge` sequentially instead, which verifies in a scratch worktree against current HEAD before judging.
   - **Serial detached-worktree discipline:** While workers edit in parallel, strictly serialize every detached-worktree `fyr verify`, `fyr gate`, and `fyr land` sequence onto `main` (budgeting `>= 600s` per serialized `fyr land --judge` run for full scratch-worktree `-race` execution) — never run two detached gate/verify/land operations concurrently, avoiding worktree, `verify.stamp`, and git index lock collisions.
   - Reject slices reporting out-of-lease edits, secret-shaped filenames, missing/failing tests, commit trailers, or a `judge` `FAIL`; message the worker (or re-dispatch) rather than patching across boundaries yourself.
2. **Land wave-staged or sequentially:** For `>= 2` disjoint passing branches, prefer wave staging (`wave_land=true` default in `phase_loop.py`) via a single `fyr land --wave-file <manifest> --json` call (one authoritative `-race` verify, `bisectedBranch` recovery on failure, `ready_branches` preserved for recovery); for a single branch or `wave_land=false`, land strictly sequentially in dependency order:
   ```bash
   fyr land --wave-file .agents/scratch/wave-manifest.json --json
   fyr land --lease "<comma-separated Files lease>" [--max-files N --max-lines M] [--judge "<acceptance criterion>" [--judge-model <id> | --judge-panel [--panel-consensus 2/3|3/3] [--judge-models m1,m2,m3]]] work/<name>
   ```
   A `share` worker detaches HEAD (`git checkout --detach HEAD`) after committing its branch and before `fyr land` runs so `work/<name>` is not held checked out in its worktree. In single-branch / `wave_land=false` mode, complete the verify -> gate -> land cycle for one shard before starting the next; resolve any merge conflict cleanly on a single branch before continuing.
3. **Post-wave verify, knee check & cleanup:** Run `fyr verify --if-fresh` once on `main` after the wave lands. Only AFTER `fyr land` succeeds, kill finished `share` workers via `swarm(action="kill", name="<worker>")` (`kill` deletes the worker's `share` workspace permanently). Before dispatching another wave or sub-wave, run `fyr metrics ingest` + `fyr metrics trajectory`: at wave boundaries or on `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]`/`TokenKnee` (`>= 60%` / `300k` pro/orch), halt new dispatches and either run `/fyr-handoff` (auto-spawns via `fyr continue spawn --handoff <ID> --json` when enabled for an approved `who: AI` next wave, stopping on `who: user`/`Open:`/`/fyr-release` and falling back to manual fenced `Next prompt:` on exit `3`/`4`) or run `fyr checkpoint save --next "<next>"` + `/compact <focus + next>` to continue in-session (`[FYR_COMPACT_REHYDRATE]`, `rules/session-sizing.md`; `change` records are optional). Isolated `fyr-swarm` workers (`work/` branches, linked worktrees, `FYR_CHILD`) never call `fyr continue spawn`.
