---
name: fyr-handoff
description: "Session handoff (/fyr-handoff): store immutable handoff + Kickoff, commit, push, and ingest once. Not for single tasks (fyr close)."
argument-hint: "What will the next session focus on?"
---

# Session Handoff

Write a structured handoff document summarising the current conversation so a fresh agent can continue the work without re-reading the full chat history.

## Usage

```
/fyr-handoff                     # Handoff stored as a handoff record, changes committed and pushed
/fyr-handoff fix the auth bug    # Tailor the handoff toward the next session's focus
```

Cross-repo work gets its handoff in the project that owns the next step; there is no global handoff location.

Use `/fyr-handoff` at phase/wave boundaries or on `[PRE_COMPACT_DUE]` / `[PRE_COMPACT_HARD]` / `TokenKnee` to store an immutable `HANDOFF-*` record and `Kickoff` for a fresh session (`rules/session-sizing.md`). When auto-continuation is enabled (`fyr continue on`) and approved `who: AI` work remains, Step 6 spawns the next conversation via `fyr continue spawn --handoff <ID> --json` after commit, push, immutable handoff storage, and `fyr metrics ingest`; otherwise (or on any stop condition or refusal), Step 7 prints the manual fenced `Next prompt:` block. To continue in the same conversation on `[PRE_COMPACT_DUE]` / `[PRE_COMPACT_HARD]` / `TokenKnee` instead, run `fyr checkpoint save --next "<next>"` and end the turn with `/compact <focus + next>`; `PreInvocation` rehydrates the next turn via `[FYR_COMPACT_REHYDRATE]`.

What a compaction must keep is the global context's `# Compact instructions` section; Antigravity reads it as prose. A headless or print-mode run whose dispatched agent has not returned says so in its output and names the agent rather than ending quietly. The stamp in a handoff's draft name and title comes from `date +%F-%H%M`, never memory; where the CLI refuses a joined command, run it alone and type its output.

An interactive session ends its turn to wait for a dispatched subagent or a background command and wakes when each one finishes — never poll with `sleep`. Only a print-mode run (`agy -p`) cannot end its turn to wait, because the turn's end is the run's end and a subagent or background command still running is cut off: in print mode only, give a long shell command a large `WaitMsBeforeAsync` so it returns inside the turn, and poll a dispatched subagent, or a command that went async, with `manage_subagents` or `manage_task` (`list`), `sleep 30` between polls, until each is idle and its artifact is on disk. A run knows it is in print mode only from its prompt (`fyr eval` and `fyr auto` say so); never probe the process table or the environment to find out. A print-mode run that must end first names, in its output and in the handoff, each agent still running and its artifact path.

## Step 1: Scan the Session

Read the conversation transcript and identify:

1. **Goal** — What was the user trying to accomplish?
2. **What got done** — Completed changes, files modified, commands run
3. **What's still open** — the active plan's first unticked box with its in-progress note, then its Follow-ups and `Open:` rows, then unfinished work, known issues, blocked items
4. **Key decisions** — the active plan's `## Decisions` rows first, then architecture choices, trade-offs made, rejected alternatives from the transcript
5. **Corrections** — Only what the user actually corrected, each backed by a global `feedback` record (quote the user's words and the record's ID). Anything the agent inferred is not a correction: it goes under `## Agent notes (unverified)`, never into Corrections — the global context's § Resume, then checkpoint gives the newest handoff the win on conflict (only an open plan that postdates it outranks it), so an inferred rule here silently outranks the global context
6. **Environment state** — Running processes, branches checked out, pending commits, dirty working tree

## Step 2: Identify Relevant Artifacts

Do NOT duplicate content that already exists elsewhere. Instead, reference these by record ID, path or URL (`~/.gemini/config/skills/fyr-init-project/references/trail.md`); batch trail lookups (`fyr record list --json` / `fyr record get <id>...`) instead of chaining `echo`/`export` shell loops:

| Artifact | Location |
|---|---|
| Changelog entries (optional) | `change` records (`fyr record list --kind change`) |
| Architecture decisions | `adr` records (`ADR-NNN`) |
| Specs | `spec` records (`SPEC-<app>-<topic>`) |
| Implementation plans | `plan` records (`fyr record list --open --kind plan`) |
| Testing guide | `GUIDE-testing` |
| Deploy guides | `DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp` |
| Pending work & queues | `TODO.md` (active work: `Now`, `Next`, `Backlog` incl. `[operator]`) · `ROADMAP.md` (`Planned` future features/epics) · `DREAM.md` (fenced `Auto / Proposals`) — one short row per entry (`ADR-552`), details in `brain.db` |
| Activity log | `brain.db` `activity_log` (`fyr record log`; reverse-chronological entries managed by `fyr`) |
| Human project docs | `docs/` (`docs/README.md`, `docs/deploy.md`, timeless project guides and routines) |
| Requirements | `PRD.md` |
| Retro and dream records (project scope) | `retro` records |
| Harness-scope retro proposals (queue) | global `proposal` records (`fyr record list --global --kind proposal --open`) |
| Commits | Reference by short SHA |
| PRs / Issues | Reference by `#number` or URL |

List each relevant artifact with a one-line summary of what it contains and why the next agent should read it.

## Step 3: Bring the Trail Current — FIRST, before writing anything

The handoff records the remainder — it is never a substitute for rows already due:

1. Run `date +%F` and use that date everywhere below, and `date +%F-%H%M` for the handoff's draft name (Step 5) — never a date from memory.
2. Closing writes one `handoff` record embedding the verification digest (Step 6, via `fyr close` or `fyr record add handoff`, citing commit range, `path:start-end (Symbol)`, and agents dispatched) rather than a mandatory per-task `change` record; `fyr record add change` is optional (only if a standalone changelog note is requested), while `adr` on structural choices and `bug` on escaped failures remain due before closing.
3. Bring `TODO.md` current yourself (skipped in worker mode, § The worker-mode Kickoff) (Definition of Done step 2): `TODO.md` is the single active-work index (`ADR-541`/`ADR-548`/`ADR-549`/`ADR-552`; empty = zero remaining active work). `Now` names the active phase (its name, plan ID and goal) and mirrors its `- [ ]` boxes, ticked in the commit that ticks the plan, and is empty when no plan is open — on a conflict the plan record wins; `Next` holds at most three phases, one short row each; `Backlog` holds immediate active work (open `BUG-*`, `left: operator` findings, undone `who: user` tasks, handoff continuations, and `[operator]` actions explicitly requested by a deploy guide — never operator-managed personal/remote workstation updates and never low review nits, which are accepted inline via `left: accepted (no backlog)` per `ADR-551`) using the unified short-row format ``- YYYY-MM-DD · [<tag>] <short summary <= 80 chars> (`<ID or ref>`)`` with full details in `brain.db` (long-horizon planned future features/epics without an active `PLAN-*` belong in `ROADMAP.md` under `Planned` in the same short-row format). Run `fyr record sync-todo` (non-worker mode) to refresh `DREAM.md` fenced `## Auto / Proposals`. `## Next Steps` in this handoff summarizes `TODO.md` and never holds an independent hidden queue.
4. Only then write the handoff (Step 4).

## Step 4: Write the Handoff Document

Use this template (its outer fence is four backticks so the Kickoff's inner fence does not close it):

````markdown
# Handoff — YYYY-MM-DD — <topic>

Session: <first 8 chars of the conversation id>   (a feedback record's `session` field)
Conversation: <first 8 chars of the conversation id>…   (elided: the full ID is in the operator's own session list, for `agy --conversation <id>` on the same machine)
Project: <absolute path to project root — the only absolute path in the file>
Branch: <current git branch>

## Context

<1-3 sentences: what was the user working on and why.>

## Completed

- <bullet list of what got done, with file paths>

## Open / In Progress

- <bullet list of unfinished work>
- <include any error messages or blockers>
- Requirements edits awaiting approval: <the exact replacement sentence for `PRD.md`, or `none`>

## Key Decisions

- <decisions made during the session, with rationale>
- <rejected alternatives and why>

## Autonomous Decisions Log

- <choices settled autonomously without asking during build (`by: implementer` / `by: lead`), or `none`>

## Corrections

- <the user's words, verbatim or near> — `FEEDBACK-…` (required: no feedback record, no correction)

## Agent notes (unverified)

- <inferences the agent made this session; the next agent may re-examine them>

## Environment State

- Branch: <branch name>, <clean/dirty>
- Running processes: <any dev servers, watchers, etc.>
- Pending: <uncommitted changes, unstaged files>

## Artifacts to Read

- `<record ID or repo-relative path>` — <one-line summary>

## Next Steps

<If the user provided arguments, tailor this section to what the next session
should focus on. Otherwise, infer from the open items above. Name a skill or
agent to start with only when one is genuinely the first move.>

1. <prioritized action item>
2. <prioritized action item>

## Kickoff

```text
Project: <absolute path>. Run fyr resume (handoff <handoff ID>, plan <plan ID>); do Phase <n> — <name> only.
Files: <the phase's files: line, verbatim>
Standing approvals (closed set): the phase's boxes marked who: AI and the tests they name; the checkpoint's commit and push; the closing handoff (and any `adr`/`bug` or optional `change` record). Never: a who: user box, an Open: row, a release, a deploy, a real-home install, anything outside this repository. Ask only outside the set or on a critical failure.
Done when: <the phase's Checkpoint expect, verbatim>. Then write the handoff with the next Kickoff and end the session.
```
````

### Writing Rules

- **Kickoff is fixed text with blanks filled** (`rules/session-sizing.md`):
  - `Project:` is the absolute path (other paths repo-relative). Pick `<handoff ID>` (`HANDOFF-<stamp>-<slug>`, `<stamp>` from `date +%F-%H%M`, `<slug>` `[a-z0-9-]`) first and pass it to `--id`.
  - Check `git describe --tags --abbrev=0` and open-plan dates live before drafting; fix stale phase headings before copying into `Kickoff`.
  - **No literal `/fyr-release` in auto-spawned Kickoffs:** Never embed literal `/fyr-release` reminders (even parenthetical or future-release notes) in a pre-release `Kickoff` for `fyr continue spawn` — `release_guard` aborts auto-spawn (exit `4`). Keep release reminders outside auto-spawned Kickoffs until pre-release phases close.
  - Copy phase name, `Files:` (omit when absent), and `Done when:` (`Checkpoint` expect) verbatim; by-hand Kickoffs omit `Model:`. For a planless Task, end line 1 with `; do: <one-sentence ask>` and set `Done when:` to DoD. Never expand `Standing approvals`; when idle, write `Nothing queued; start the next task in a fresh conversation.` Unscaffolded repos: print in chat only.
- **Verify-freeze during `fyr verify`:** Never edit tracked files (code, docs, `TODO.md`, `DREAM.md`, checklists) while `fyr verify` runs — concurrent edits invalidate `.agents/scratch/verify.stamp` and force a rerun; draft only under `.agents/scratch/` until it finishes.
- **Concise, portable, redacted:** Link specs/plans by record ID and files by repo-relative path (`<repo>/<path>` for other checkouts; `Project:` is the only absolute path), state branch/commit status, and replace keys, passwords, tokens, PII, `~/.zsh_secrets`, and `.env` values with `<REDACTED>`.
- **Next Steps mirror `TODO.md` once:** Never repeat deploy-guide `§ Operator steps` (link once only if changed) and never carry an item across two handoffs (finish it or ask once, record the answer, and track in `TODO.md`). Put deferred operator items in `TODO.md` `## Backlog` as one short row (`- YYYY-MM-DD · [review] <summary <= 80 chars> (\`REVIEW-...\`)` for `left: operator` review decisions, or `- YYYY-MM-DD · [operator] <summary <= 80 chars> (\`<ref>\`)` for undone `who: user` tasks or operator-only machine actions such as deferred local real-home installs — never remote workstation syncs) first, then summarize `TODO.md` without a hidden queue (`ADR-541`, `ADR-552`).

### The worker-mode Kickoff

A coordinator (`fyr-swarm` skill) fills the canonical worker brief defined in `fyr-swarm` § Write-lease brief for each parallel slice (`Files:`, `Model:`, and `Done when:` from `PLAN-*` or the task table; `Project: this clone, the current directory; never another checkout`; full closed-set `Never:` guards and `Never wins` precedence). Do not duplicate a separate copy of that brief template here.

**Worker mode.** When the Kickoff's `Never` line names push and `TODO.md`, this skill skips Step 3.3's `TODO.md` update, Step 6's push, and its `fyr metrics ingest`, and the handoff says so; the Kickoff wins. Step 5's checks read `TODO.md` but never edit it, and Step 7 reports the skipped ingest and gives the handoff's Kickoff as a proposal for the lead, never a paste. Everything else holds: the `handoff` record (any `change` record is optional), the commit on the worker's branch, and `git checkout --detach HEAD` in `share` worktrees.

## Step 5: Write the Draft (No Mandatory Cold-Read)

Write the draft to `.agents/scratch/handoff-<stamp>.md` (`<stamp>` from `date +%F-%H%M`, run alone; never memory) using the ID chosen for the Kickoff (`HANDOFF-<stamp>-<slug>`). Handoffs are **immutable** once stored — never edit a previous handoff; a new session stores a new one, and the newest is the live one. If Step 6 will commit staged changes, draft `## Environment State` to reflect the clean post-commit branch (or refresh `## Environment State` right after Step 6's commit before storing the record). Do a quick self-check that named paths and record IDs match `TODO.md` and the plan; routine handoffs skip subagent cold-read (run optional `/fyr-review --resume` only when explicitly requested or after major multi-wave transitions).

Reading side: the global context's § Resume, then checkpoint tells every fresh session to read the newest handoff.

### Cold-reader check (optional)

Optional rubric used by `/fyr-review --resume` (not required on routine `/fyr-handoff` runs; when invoked, `/fyr-review --resume` dispatches `explorer` with a 30-call budget and `"write the artifact early, then update it"`). Run the resume order as a fresh reader (`fyr resume`) against the draft or stored handoff: `AGENTS.md` → `fyr record list --open` → this handoff → `TODO.md` Now → the open plans' unticked boxes → the three newest `change` records → `fyr memory show` (an open plan that postdates this handoff outranks it). Ask six things:

1. The status and the single next step as the trail states them.
2. Any named file or record ID that does not exist (`fyr record get` refuses it).
3. Any contradiction between the handoff, `TODO.md` and the plan (and every open `PLAN-*`, open `BUG-*`, and `## Next Steps` item appears in `TODO.md`).
4. Any open plan (`fyr record list --open --kind plan`: a plan is open while it holds an unticked box outside its fenced blocks) that `TODO.md` Now does not name.
5. Any commit since the previous handoff that changed source or doc paths (anything other than an on-demand `.agents/trail.jsonl` export) not covered by this handoff's `## Completed` summary (or an optional `change` record).
6. Anything still left to guess.

When run, fix what comes back at the source (plan, `TODO.md`, or the mutable draft) before locking the immutable record in Step 6.

## Step 6: Close, commit, push, and ingest once

Verify `command -v fyr` and locate `scripts/check-trailers.sh` up front (`~/.gemini/config/skills/fyr-handoff/scripts/check-trailers.sh` or `.agents/skills/fyr-handoff/scripts/check-trailers.sh`, whichever exists first). Run verification, closure, staging, committing, trailer check, and pushing as **separate ordered commands** — never chain commits onto tests or verification (forbid `go test ... && git commit`, `fyr verify && git commit`, or `git add ... && git commit`). One commit, one push, and one `fyr metrics ingest` per conversation.

1. **Stamped closure (when `fyr verify` wrote a valid `.agents/scratch/verify.stamp`):** Run in strict order:
   1. Run `fyr verify` bare if `.agents/scratch/verify.stamp` is stale (or `fyr verify --if-fresh` when `.agents/scratch/verify.stamp` is already fresh on clean `main`; freeze tracked edits until it finishes).
   2. Run `fyr close` **while `verify.stamp` is valid** (`ADR-541`/`ADR-548`/`ADR-549` — embeds `## Verification Digest`, stores the immutable `HANDOFF-*` record, logs `[session]` to `brain.db` `activity_log` (`fyr record log`), and syncs `DREAM.md` `## Auto / Proposals` without auto-committing):
      ```bash
      fyr close --id HANDOFF-<stamp>-<slug> --title "Handoff — <date> — <topic>" --body-file .agents/scratch/handoff-<stamp>.md
      ```
   3. Stage the conversation's, Step 3's, and `fyr close`'s changes (`TODO.md`, `ROADMAP.md` if updated, `DREAM.md`, tracked `.agents/trail.jsonl` if any) by name (`git add <paths...>`), then inspect `git diff --cached --stat`.
   4. Run `git commit -m "<phase, task or handoff summary>"` as its own separate command when changes are staged.
   5. Run the trailer check by its installed path: `bash <handoff skill directory>/scripts/check-trailers.sh` (`~/.gemini/config/skills/fyr-handoff` or `.agents/skills/fyr-handoff`, whichever exists first); exit 1 lists unpushed commits carrying `Claude-Session:` or `Co-Authored-By:`, and any non-zero exit stops the push until reworded.
   6. Run `git push` as a separate command (skipped in worker mode, § The worker-mode Kickoff, which neither pushes nor ingests).
2. **Stamp-less closure (when `fyr verify` did not run — docs-only, mid-task stop, or explicit test override):** Run named `git add <paths...>`, inspect `git diff --cached --stat`, run a separate `git commit -m "<phase, task or handoff summary>"` (never chained onto tests), run `bash <handoff skill directory>/scripts/check-trailers.sh`, then `git push` (skipped in worker mode). Confirm `## Environment State` in `.agents/scratch/handoff-<stamp>.md` matches the committed tree, then store the immutable handoff record **after** commit+push:

```bash
fyr record add handoff --id HANDOFF-<stamp>-<slug> --title "Handoff — <date> — <topic>" --body-file .agents/scratch/handoff-<stamp>.md
```

(Single tasks outside `/fyr-handoff` run `fyr verify`, then `fyr close` — logging `[session]` to `brain.db` `activity_log` (`fyr record log`) and syncing `DREAM.md`/`TODO.md` while `verify.stamp` is valid — then named `git add`, `git diff --cached --stat`, separate `git commit`, trailer check, and `git push` (`commit+push` after `fyr close`) per Definition of Done step 3, skipping `/fyr-handoff` and `fyr metrics ingest`.)

3. **Ingest metrics once:** The session's last call, after storing and pushing (or after storing, when there is no remote or in no-push mode; skipped in worker mode), is `fyr metrics ingest`: the checkpoint feed of the metrics store, so `/fyr-retro` and `fyr metrics show` see this session without waiting for the next dream. Its summary line (`metrics: N sessions, M steps, K events added; …`), or its error and exit status, goes in the report. A failed ingest never edits the handoff (immutable) and never stops the session from ending: the next ingest — the next handoff, `/fyr-retro`, or the next dream — joins every session again.
4. **Retention Path B fallback (when enabled):** If `~/.config/fyr/retention.json` is enabled and `SessionStart` Path A did not run (Path B notice in the session banner), run `fyr conversations prune --from-hook` from the agent shell after metrics ingest.
5. **Auto-continue via `fyr continue spawn` (optional, post-ingest):** Only after Steps 6.1–6.3 complete (never skip storing the immutable `HANDOFF-*` record first), check the mandatory stop conditions below. If any stop condition applies, do not call `fyr continue spawn`; skip to Step 7 and print the manual fenced `Next prompt:` block. Otherwise, when auto-continuation is enabled (`fyr continue status` or an auto-spawn hook cue) and approved `who: AI` work remains, run:

```bash
fyr continue spawn --handoff HANDOFF-<stamp>-<slug> --json
```

Never pass `--allow-dirty` unless executing a mid-turn dirty checkpoint that already has a stored `HANDOFF-*` record or `.agents/scratch/compact-*.md` ledger. `fyr continue spawn` enforces `~/.config/fyr/models-policy.json` in `ModeHeadless` (rejecting bare tier aliases such as `pro`/`flash`/`flash_lite` and any policy-blocked or `orchestrator` model, falling back to an allowed concrete role pick or exiting `4` `model_unavailable`); never bypass it with raw `curl ... CreateConversation` calls (blocked by the bash `[MODEL_POLICY]` guard).

- **Exit `0`:** spawn succeeded. Proceed to Step 7, report the verdict, hop `N/M`, resolved model, and clickable `[Next conversation](conversation://<id>)`, then stop immediately without continuing work in this parent session.
- **Exit `3` (`disabled`, `missing_env`, `sandbox_blocked`) or Exit `4` (guardrail refusal: `max_hops`, `stalled`, `already_spawned`, `dirty_tree`, `worker_mode`, `release_guard`, `model_unavailable`, `missing_handoff`, `nothing_queued`, `secret_path`):** report the code and reason cleanly, fall back to printing the manual fenced `Next prompt:` Kickoff block in Step 7, and stop.
- **Exit `1` or `2` (API or usage error):** report the error, print the manual fenced `Next prompt:` Kickoff block in Step 7, and stop.

### Mandatory stop conditions (never auto-spawn)

When any row below matches, never invoke `fyr continue spawn`. Print the manual fenced `Next prompt:` block in Step 7 and stop.

| Stop condition | Required action |
|---|---|
| Next phase or step is `who: user`, has unresolved `Open:` rows, or needs an operator decision (`ask_question`), `PRD.md` approval, or destructive action | Do not spawn; print manual fenced `Next prompt:` and stop |
| Work is complete (`Nothing queued`) or this is a single-task close (`fyr close`) | Do not spawn; print completion summary / nothing-queued line and stop |
| Target is `/fyr-release` or a release gate | Do not spawn; print manual fenced `Next prompt:` and stop |
| Running as an isolated worker (`work/` branch, linked worktree, `FYR_CHILD`, `fyr-swarm` or `fyr auto` worker) | Do not spawn; follow worker-mode Kickoff rules and stop |
| Uncommitted or dirty tree outside a guarded checkpoint (stored `HANDOFF-*` or `.agents/scratch/compact-*.md`), or failed verification gate | Do not spawn; print manual fenced `Next prompt:` and stop |

## Step 7: Report to User

Before citing any release tag or `fyr` version in the handoff or reply, check `git describe --tags --abbrev=0` or `fyr version` live — never cite a version from memory. After saving, tell the user:

1. A concise 1-sentence verdict and the handoff record's ID
2. Any **Autonomous Decisions Log** entries settled during the session (omit when none)
3. The `fyr metrics ingest` line from Step 6, or its error and exit status
4. Continuation outcome:
   - **If `fyr continue spawn` exited `0`:** report hop `N/M`, resolved `model` (`model_source`), and the clickable `[Next conversation](conversation://<id>)` link, then STOP immediately without executing further work in this parent session.
   - **Otherwise (disabled, mandatory stop condition, or `fyr continue spawn` exited `3`, `4`, or non-zero):** report any refusal code/reason, then print `Next prompt:` ("Start a new conversation, then paste:") followed by the Kickoff block in full, in a fenced block in the reply, ready to paste (the nothing-queued line when nothing remains). Never substitute a file pointer ("paste the Kickoff from the handoff"): the paste is the whole path, and no command prints the block (ADR-058a).

Then this session ends (`rules/session-sizing.md`): a new task in a session that has closed one re-reads that whole context on every turn.

## Cross-References

- The `/fyr-triage` skill (`backlog`, `dream`, `all`) is the unified queue front door (`ADR-552`): `/fyr-triage dream` triages `DREAM.md` global proposals and `MEMORY-*` cards in one pass, handing approved rule/skill proposals and promoted memories into `/fyr-retro`
- The `/fyr-retro` workflow turns corrections into proposals scoped to the project (applied there, recorded as a `retro` record) or to the harness (queued as global `proposal` records)
- The `dreamer` agent, dispatched by `/fyr-retro`, proposes skills and memory consolidations from memory and the trail in a draft the main thread stores as a `retro` record; the `fyr-dream` skill consolidates the memory itself
- The `fyr-project-memory` skill passively stores corrections as global `feedback` records (and procedural memories)
- `change` records (optional standalone changelog notes, plus historical `change` records in the store) — reference these, don't duplicate them
