# Review Record, Outcome, and `--fix` Loop Rules

Reference for `skills/fyr-review/SKILL.md` Steps 4–5. Load on `--fix`, Round 2, or when acting on findings (`rebutted`/`## Outcome`).

## 3-bucket review triage (`ADR-551`)

Classify every finding into one of three buckets before acting or writing `## Outcome`:

| Bucket | Criteria | Action | `## Outcome` / `TODO.md` routing |
|---|---|---|---|
| `defect` | High/medium bug, broken contract, or security issue | Fix in-plan/pre-tag + mandatory **sibling-site sweep** (`fyr search` / `fyr search --refs` across matching call sites, sister helpers, and mirrored scripts) | Record `fixed` (`commit`/`file:line`) + sibling-site sweep result in `## Outcome` |
| `actionable doc` | Stale flag, broken link, or drifted symbol/line citation | Fix in closeout using `path:start-end (Symbol)` citations (`fyr check` verifies symbol spans) | Record `fixed` in `## Outcome`; do not spill into `TODO.md` |
| `low nit` | Trivial/speculative hygiene, style, or non-blocking polish | Explicitly accept in the review record — never auto-queue to `TODO.md` | Mark `left: accepted (no backlog)` in the review record (`## Outcome`) |

Only genuine `left: operator — <choice>` product/architecture decisions (including low findings whose fix adds a flag, refusal, or operator step) enter `TODO.md` `## Backlog` (and handoff `Next Steps`) as one short row pointing to the `REVIEW-*` record (``- YYYY-MM-DD · [review] <short summary <= 80 chars> (`REVIEW-...`)``, or `[operator]` for operator-only machine actions; `ADR-552`, full details live in `brain.db`). Never auto-queue `low nit` findings to `TODO.md`.

## Rounds, settled findings, and escalation (Step 4)

- **Settled findings (Round 2):** Pass only already-settled findings (prior-round verified fixes, accepted `left` dispositions, or contested `rebutted` items) in a `Settled findings:` list when dispatching Round 2 — **exclude unverified current-round `fixed` items** so Round 2 verifies them. Settled findings are never re-raised.
- **Clean round:** A round is clean when no unsettled `high` or `medium` finding remains (current-round `high`/`medium` `fixed` items remain unsettled until verified). `low` findings never trigger Round 2.
- **Churn stop:** Stop the loop immediately when a new finding lands on a fix applied in the previous round, and record a dated D-row explaining the disposition — **except** on a `security` medium+ regression, which requires operator escalation (never silently settled by D-row alone).
- **Mechanism stop rule:** Stop and question a mechanism on a second round targeting the same mechanism, or when a fix causes the next round's defect. When two agents contradict each other on one mechanism, treat the underlying rule as the defect and fix the rule before re-dispatching.
- **When Round 2 may be skipped (outside `--fix`):** Allowed when every fix has a regression test that fails without it and `fyr verify` (plus `verifier` when e2e is owed) passes after the fixes — **never** when `security` reported medium severity or higher (then Round 2 resumes `security` over its fixes and `## Outcome` states that in one line).
- **Preference & operator choices:** A fix that shortens the code beats one that adds layers of defense. A low finding whose fix adds a flag, refusal, or operator step is put to the operator as a one-line choice (simpler option recommended) and recorded `left: operator — <choice>` ("fix everything" covers defects, not new gates). A finding counts as fixed only when every trigger it names has a test failing without the fix on the measured arrangement (never a fresh synthetic fixture that hides the trigger).
- **Record shapes:**
  - Single lens (`--code --docs` alone or `--judge` alone) without `--fix`: store the agent's single draft directly as the `review` record.
  - Multi-lens or `--fix`: store a merged `review` record drafted in `.agents/scratch/` (`fyr record add review --title "Review — <scope> (merged)" --body-file <draft>`): `FAIL` first, one verdict per lens, findings with severity + confidence (collapsing same `file:line` hits from multiple lenses into one row), links to every draft, and `Not checked`.
  - **`## Outcome`:** When acted on, the main agent appends `## Outcome` (`fyr record get <ID> --out <scratch>`, append, `fyr record edit <ID> --body-file <scratch>`): one line per finding (`fixed` with commit/`file:line` plus mandatory sibling-site sweep result for defects; `rebutted` with checkable `file:line`/ADR/`AGENTS.md`/user-quote; `left: accepted (no backlog)` for low nits; or `left: operator — <choice>` for genuine product/architecture choices) in the same commit as the fix (include `fyr search --refs <path>` for `documentation` handoffs). Reviewers never amend stored reports.

## `--fix` round mechanics (Step 5)

Main agent applies every edit (`reviewer` and `security` have no edit tools). Cap: at most two rounds (full first round, fix-only second round) unless the operator approves another at the cap.

1. Apply or rebut each finding (`left: operator — <choice>` for low findings adding flags/refusals/operator steps).
2. **Apply per lens:**
   - `--code`, `--simplify`, `--security`: Edit source directly.
   - `--docs`: Dispatch `documentation` for its lane (`README.md`, `SDD.md`, `TDD.md`, project `AGENTS.md` setup/deploy sections, exported `spec`/`guide`/`deploy` records) with `fyr search --refs <path>` output; edit remaining docs yourself (`skills`, `agents`, `rules`, `context`, other `AGENTS.md` sections).
   - `--prompts`: Apply `## Proposed diff` hunks yourself (one finding per edit); leave Group 2 volatile/conflicting proposals and `flag` items in the record for the operator. In a harness checkout, run `go test ./internal/harness -run 'TestRenderedContext|TestAlwaysOnContextBudget' -count=1` bare before committing any `context/` or `rules/` edit.
   - `--tests`: Write missing tests yourself (`verifier` never edits tests).
3. Run project checks bare and read exit status.
4. Append `## Round N` to the record: one line per finding quoted with `fixed at <file:line>`, `rebutted: <reason>`, `in flight: <who>`, or `left: <owner>`.
5. **Round 2 resume prompt:** Run Round 2 only when Round 1 fixed at least one `high` or `medium` finding (current-round `high`/`medium` `fixed` items remain unsettled until Round 2 verifies them; `low` findings and clean rounds with no unsettled `high` or `medium` findings never trigger Round 2). Resume the same lens agents via `send_message` using the conversation ID from `invoke_subagent` (or re-dispatch over the same scope into a new draft/record). Append `---`, that round's fixed lines (`<file:line> — what changed`), a `Settled findings:` list of prior-round verified fixes, accepted `left` items, or contested `rebutted` items (`<id or file:line> — verified/left/rebutted`; **exclude unverified current-round `fixed` items**; settled items are never re-raised, keeping full rebuttal prose in the record), and verbatim:
   `"Verify each fix is correct and complete; look for defects the fixes introduced. Do not re-raise any item in Settled findings. Re-read each declaration a fix touched and every reference to it, not only the finding's own lines: a fix that moves or re-declares something leaves the original exported with no caller, which reads as intentional API and passes a review that only re-checks the finding."`

**Stop & cap:** Stop when a round is clean (no unsettled `high` or `medium` finding remains — all `high`/`medium` fixes verified and nothing stays `in flight`), then write `## Outcome`. Stop immediately on a churn stop (a new finding located at a fix applied in the previous round) and record a dated D-row — or escalate to the operator when a `security` medium+ regression triggers the churn stop. At the round-2 cap (a gate under `fyr-feature` § Gates that need the user; inside a `fyr-feature` build or `/fyr-swarm`, `ADR-517` settles in-scope residue via dated D-row), ask with recommendation first (accept as `left` with owner, run one more round, or abandon). In print-mode/headless runs with no reply, record the question or security churn-stop escalation in the review record, `TODO.md` `Backlog`, and handoff `Next Steps` and stop.
