# Cold-Reader Brief, Gate Rule, and Build Details

Reference for `skills/fyr-feature/SKILL.md` Steps 1–6.

## Gate rule (waivers and headless runs)

For the pre-build interview and standalone invocations of skills that cite this gate rule (`fyr-bug`, `fyr-review`; inside a `fyr-feature` build, `/fyr-swarm`, or handed Kickoff, `ADR-517` overrides mid-build/review-cap asks by settling in-scope items as D-rows and queueing closed-set items in `TODO.md` `Backlog`, summarized in `Next Steps`):

- A gate holds unless the operator's own words in the **same turn** waive it (invocation arguments count, e.g. `"The scope is confirmed as written; do not ask me anything"`). A bare invocation or waiver from an earlier plan/session never waives a gate.
- When waived in the invocation turn, settle recommended defaults as dated D-rows (`by: planner`), queue any closed-set item (secrets, unapproved `PRD.md` edits, new structural ADRs, `who: user` boxes, releases, deploys, unapproved real-home installs) in `TODO.md` `Backlog` (summarized in handoff `Next Steps`), and tick the cold-read box without asking.
- When no reply can arrive at an unwaived gate (a print-mode run like `agy -p`, or a user who said they will not answer), record the questions with recommended options in `TODO.md` `Backlog` and handoff `Next Steps` (creating the handoff if absent) and stop before editing source.

## When to run the cold-read (risk-keyed rule)

- **Mandatory:** Run the Step 3 cold-read for any multi-wave plan or any plan touching `PRD.md` or architecture.
- **Single-phase plans:** Skip the cold-read unless at least one risk key applies:
  - concurrency or async execution
  - a public CLI flag or JSON change
  - 2 or more production packages
  - a trust boundary (auth, path confinement, hook/guard parsing, or external input)
- **Recording a skip:** Mark the plan's `Cold-reader check` box `[-]` and list the risk keys checked (for example: `[-] Cold-reader check — skipped (single-phase; risk keys checked: no concurrency/async, no CLI/JSON change, 1 package, no trust boundary)`).
- **Provenance:** Risk-keyed cold-read gating adapted from EGM (google/elephant-goldfish-model @ b60338c, egm-lite SKILL.md lines 175-182).

## Pre-Cold-Read Checklist

Before dispatching `reviewer` for the Step 3 cold-reader check, verify all six items on the plan draft so an isolated cold-reader within its 15-tool-call budget does not reject the `PLAN-*` blueprint for avoidable traceability or command-path defects:

1. **Every non-trivial design choice is settled or surfaced (zero `Open:` vs. phase-default contradictions):** Confirm each architectural, behavioral, error-handling, or compatibility choice is already recorded as a dated `D-row` or an explicit `Open:` row carrying a concrete recommended default (no silent assumptions left for an implementer to guess), and cross-check every `Open:` row against all phase tasks and `## Interfaces` defaults so zero contradictions exist between an unsettled `Open:` option and preliminary phase-default values.
2. **Every touched output surface has a task + `verify:` clause:** Walk every user-visible or machine-parsed output surface the change touches — CLI text/banners, `--json` schemas, HTML/Markdown reports, flags/help text, and docs — and verify each surface has an explicit task box with a concrete `verify:` and `expect:` clause.
3. **Internal symbol verification & `file:line` citations:** Verify every existing function, type, constant, or helper named in `## Surfaces touched`, `## Interfaces`, or phase tasks via `fyr ast --symbol <file> <name>` or `fyr ast --slice <name>` (or `fyr search <name>` for non-AST/cross-language symbols) and cite its exact `path:line` (or `path:start-end`) location — or explicitly tag planned net-new declarations as `[NEW]` — so the 15-call cold-reader does not exhaust its budget hunting for definitions or reject phantom symbols.
4. **Requirement and ADR traceability links:** Link every behavioral constraint, invariant, or structural decision explicitly to its `PRD.md` requirement ID and governing `ADR-*` record ID (or state `none`) instead of asserting policy from memory.
5. **Installed binary paths in `PLAN-*` command blocks:** Write `verify:`, `base-check:`, and example commands with installed binary paths (such as `fyr` or `"$HOME/.local/bin/fyr"`) — never direct interpreter invocations (e.g., `python3 <script>` or `node <script>`) that binary guards block during execution.
6. **ADR ID collision checks, immutable accepted ADRs, and cross-phase `## Interfaces` contracts:** Before allocating a new `ADR-*` ID, check **both** repo docs (`PRD.md`, `SDD.md`, `TDD.md`, `AGENTS.md`, `docs/`) and `brain.db` (`fyr record list --kind adr`) because local `brain.db` initialization can postdate historical ADRs and numbering is non-contiguous. Never edit an accepted ADR in place — append a new superseding `ADR-*` instead. Whenever parallel or sequenced phases produce and consume shared artifacts, pin exact shared markdown header names, section titles, field-value grammars, and wire schemas verbatim in `## Interfaces`.

### Go Symbol and Contract Lookups (Steps 1–3)

Before reading full Go files or running text `grep` during Step 1 recon, Step 2 interface/surface drafting, or Step 3 cold-read checks, resolve exported Go symbols and package contracts via AST:

- Run `fyr ast --contracts <target>` for exported signatures, struct fields, and linked `SPEC-*`/`ADR-*` guardrails.
- Run `fyr ast --slice <symbol>` and `fyr ast --affected <symbol>` for symbol bodies, callers, and reverse-BFS blast radius.
- Follow up with bounded `read_file` ranges (`StartLine`/`EndLine`) only after AST lookup confirms the exact file and line range.

## Verbatim cold-reader dispatch brief (Step 3)

Run for multi-wave, `PRD.md`, or architecture plans, and for single-phase plans that trigger a risk key above. Dispatch `reviewer` with **only the plan file**, nothing from the conversation, a budget of 15 tool calls, `"write the artifact early, then update it"`, and this verbatim brief:

> You are a fresh reader with no prior context. Read this plan and the code surfaces it names. Answer five things. (1) Gaps: what must be decided before implementation starts that the plan does not decide — interfaces, failure modes, scope edges, misunderstandings of existing code (cite file:line), a Verification or E2E criterion that names an implementation choice, a test fixture in a verify clause that does not produce the condition it claims (say which syscall or code path refuses it), an assumption asserted but not checked, any task box — including `Cold-reader check` and `Checkpoint` boxes — missing a concrete `verify:`/`expect:` clause or a `who:` owner (`who: AI | user | both`), a task changing a command, flag, endpoint, config key or deploy step with no docs clause, a `PRD.md` item the plan touches and does not cite, and every term, acronym or name the plan uses without defining it or citing a file (the naive-reader check). (2) Scope: what does the plan build that the request in `## Why` did not name — an extra endpoint, a second shape for the same operation, configuration for values that never vary? Each is a gap unless a D-row says who asked for it. (3) Readiness: could a first-pass implementer ship this without asking the author a question? List every question you would have to ask, and mark each BLOCKING (two careful implementers would build different things) or NON-BLOCKING (the plan states a default, or a reasonable implementer decides it alone). (4) Sizing: could a fresh session finish and verify each phase from this plan alone? Name the phase that could not and why; it counts as a gap. (5) Parallelism: does every task box in a multi-phase worker phase — including `Checkpoint` (and `Cold-reader check` at plan top) — carry an explicit `who:` owner (`who: AI` on every worker-phase box) and concrete `verify:`/`expect:` clauses, does each worker phase carry a `files:` line (and on a `workers: yes` plan, `model:`, `base-check:`, `judge:` and `judge-model:`), which phases could run at once without sharing a file (two `files:` entries intersect when they are equal, or when one is a directory ending in `/` that is a prefix of the other), and is an `after:` missing? Report at most 10 findings and questions in total across (1)–(5), ranked blocking and high-severity first, one or two sentences each, keeping the report under 80 lines. End with `design ready` only if you have zero gaps, and `implementation ready` only if you have zero BLOCKING questions; otherwise `design needs revision` / `implementation not ready`.

## Step 4–6 execution notes

- **Mid-phase state & findings:** At any stopping point inside a phase, append `— in progress: <where it stopped>; blocker: none | <what>` to the active box and delete that note once ticked. File newly found blockers as a new box above the blocked task ending `— found in: <task>`, bugs via `fyr-bug`, and deferrable work as a single line under Scope's Follow-ups ending `found in: <task>`.
- **Per-layer verification (Go + web stack):** Apply migration and inspect schema -> package tests with `-race` -> API hit with `curl` -> real browser walkthrough (golden path + edge case) -> local container build/run (`docker build`, `docker run`, `curl /health`).
- **E2E vs deploy:** Service e2e builds/runs the container and hits `/health` + one real request; frontend e2e walks the golden path + one edge case (empty, error, unauthenticated) in a real browser. Cloud smoke runs inside `/fyr-release` via `DEPLOY-gcp`, never as a substitute for local e2e.
- **Chat report at Done:** Check `git describe --tags --abbrev=0` or `fyr version` live before citing any version. Lead with a 1–2 line verdict, files by phase, tests added, cold-reader result, review outcome with verbatim rebuttals, e2e result, **Autonomous Decisions Log** (every `by: implementer` or `by: lead` D-row), deferred closed-set items, and a fenced `Next prompt:` block when work remains.

### Wave-boundary review trigger

On multi-wave plans, run a scoped `reviewer` pass (plus `security` when trust boundaries change) after a wave lands and before launching the next wave whenever the wave touches either:
- `> 20` files across the wave, or
- parsers, guards, schema migrations, or `internal/{hooks,gate,isolate}`.

Scope the pass to the wave's landed commit range so defects and sibling sites are caught early instead of piling `60+` files into closeout. Apply 3-bucket triage (`skills/fyr-review/references/fix-and-record.md`): fix defects (with a mandatory sibling-site sweep) before starting the next wave, handle actionable doc fixes at closeout if non-blocking, and accept low nits inline without queueing them to `TODO.md`.

### Verification Serialization

- Run at most one Go test, lint, or `fyr verify` command at a time in a checkout to avoid compile/cache contention and overlapping `.agents/scratch/verify.stamp` writes.
- Finish all phase code edits before launching `fyr verify` once so later edits do not invalidate `.agents/scratch/verify.stamp` and force a rerun.
- Do not launch competing Go commands to work around `Stop`-hook nudges while `fyr verify` runs; wait for the active `fyr verify` run to complete.
