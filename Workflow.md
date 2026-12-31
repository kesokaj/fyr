# Workflow — Plan to Finish & Feature to Finish

This guide covers the `fyr` engineering lifecycle from session start to verified close. It separates upfront design from uninterrupted execution through deterministic gates. See [`README.md`](README.md) for setup, [`docs/cli-reference.md`](docs/cli-reference.md) for flags, [`docs/glossary.md`](docs/glossary.md) for terms, and [`features/workflows-and-build-control.md`](features/workflows-and-build-control.md) for internals.

## 1. Operating Rules

Antigravity sessions start stateless and degrade past `60%` of each model's context budget (`TokenKnee`). `fyr` keeps sessions focused, repeatable, and traceable across machines.

```mermaid
flowchart LR
    resume["1. Resume\nfyr resume + AST slice"] --> classify["2. Classify\nTrivial, Task, Bug,\nFeature, Swarm, Release"]
    classify --> planGate["3. Plan & Interview\nPLAN-* + cold-reader\n+ one interview"]
    planGate --> buildLoop["4. Build\nRed-first tests + small edits\n(under 60% knee)"]
    buildLoop --> dodGate["5. Three-Step DoD\nfyr verify + review/docs\n+ brain.db records"]
    dodGate --> nextSess["6. Close or Handoff\nfyr close or\n/fyr-handoff"]
    nextSess -. "Kickoff resets context" .-> resume
```

| Rule | Target | Purpose |
|---|---|---|
| **Stay under `TokenKnee`** | `<= 60%` model context ([`rules/session-sizing.md`](rules/session-sizing.md)) | Size sessions to one phase or `<= 3` small tasks; run `fyr checkpoint save` before `/compact` |
| **Decide once, build clean** | Zero mid-build questions (`[KICKOFF_GUARD]`) | Settle scope, `PRD.md`, and `ADR-*` choices before edits |
| **Search before reading** | `fyr ast --slice` / `--symbol` / `--contracts` / `--affected` / `--skeleton` | Cut token waste; hooks enforce `[GREP_GUARD]` and clamp reads over `600` lines |
| **Fail-open hooks, hard gates** | `< 250 ms` hooks + `verify` / `gate` / `land` / `close` | Guide turns without stalls while blocking bad commits |
| **Keep state outside chat** | `~/.config/fyr/brain.db` and `metrics.db` | Preserve `plan`, `adr`, `bug`, `testing`, `review`, `change`, `handoff`, and `activity_log` (`fyr record log`) |

## 2. Classify the Work

Check every operator turn for `PRD.md` or `ADR-*` conflicts first, then select the matching workflow track. See [`rules/fyr-features.md`](rules/fyr-features.md) for the trigger routing table.

```mermaid
flowchart TD
    turnIn["Operator Turn"] --> conflictCheck{"Conflicts with PRD.md\nor active ADR?"}
    conflictCheck -- "Yes" --> conflictStop["Flag conflict and ask\n(no edits or subagents)"]
    conflictCheck -- "No" --> releaseCheck{"Explicit /fyr-release\nvX.Y.Z turn?"}
    releaseCheck -- "Yes" --> releasePath["/fyr-release vX.Y.Z\n(release gate)"]
    releaseCheck -- "No" --> bugCheck{"Broken behavior,\ncrash, or regression?"}
    bugCheck -- "Yes" --> bugPath["/fyr-bug\n(goldfish + red-first fix)"]
    bugCheck -- "No" --> designCheck{"Design choice or\nmulti-sitting scope?"}
    designCheck -- "No: <= 10 lines docs/config" --> trivialPath["Trivial: edit + DoD 2-3"]
    designCheck -- "No: 1 sitting, clear path" --> taskPath["Task: 3-line plan + build + DoD"]
    designCheck -- "Yes" --> featurePath["/fyr-feature\n(+ /fyr-swarm if workers: yes)"]
```

| Track | Trigger | Design | Checks & Review | Close |
|---|---|---|---|---|
| **Trivial** | `<= 10` lines of docs, typo, or config | None | Self-check + DoD 2–3 | `fyr record add handoff` |
| **Task** | Clear single-sitting change | 3-line plan | `fyr verify` + `reviewer` (`200+` L / `8+` F) + `security` | `fyr close` |
| **Bug** (`/fyr-bug`) | Broken behavior or regression | Problem note + `explorer` | Red-first test + `fyr verify` + `reviewer` + `BUG-*` | `fyr close` or `/fyr-handoff` |
| **Feature** (`/fyr-feature`) | New surface, schema, or `2+` phases | `PLAN-*` + conditional cold-reader + interview | Red-first + Checkpoint + conditional `verifier` + `/fyr-review` | `/fyr-handoff` per phase |
| **Swarm** (`/fyr-swarm`) | `3+` disjoint AI slices (`workers: yes`) | `PLAN-*` with `files:`/`judge:` | Worker verify + `fyr gate` + `fyr land` | Worker + coordinator handoff |
| **Triage** (`/fyr-triage`) | Issues, PRs, `TODO.md`, `BUG-*`, `DREAM.md`, `MEMORY-*` | Redundancy + `PRD.md`/`ADR` check | Combined approval gate + conditional `/fyr-retro` | Agent Brief, `/fyr-swarm`, `Dream —` or `Triage Dream —` |
| **Release** (`/fyr-release`) | Explicit `/fyr-release vX.Y.Z` operator turn | Finish dirty-tree DoD first | `workflows/release_gate.py` + `fyr eval` + `SHIP` | Annotated tag, push, deploy |

## 3. Plan to Finish

Non-trivial work moves from `fyr resume` through a stored `PLAN-*` record, an isolated cold-reader check, and one pre-build interview. Read [`skills/fyr-feature/SKILL.md`](skills/fyr-feature/SKILL.md) for the `PLAN-*` schema and worker headers, and [`skills/fyr-handoff/SKILL.md`](skills/fyr-handoff/SKILL.md) for verbatim `## Kickoff` templates.

```mermaid
sequenceDiagram
    participant Op as Operator
    participant Lead as Main Agent
    participant Fyr as "fyr CLI and Brain"
    participant Sub as "Isolated Subagents"
    Op->>Lead: Request new feature or goal
    Lead->>Fyr: fyr resume + fyr ast --slice
    Fyr-->>Lead: Handoff, open plans, PRD, AST slice
    Lead->>Sub: explorer recon brief (10+ unread files)
    Sub-->>Lead: Brief in scratch
    Lead->>Fyr: fyr record add plan (draft PLAN-*)
    Lead->>Sub: reviewer cold-reader check (plan text only)
    Sub-->>Lead: Up to 10 findings
    Lead->>Op: Single pre-build interview (Open rows + workers yes/no)
    Op-->>Lead: Approve plan, PRD, ADRs, and workers decision
    alt workers: no
        Lead->>Fyr: Store Phase 1 /fyr-handoff Kickoff and stop
    else workers: yes
        Lead->>Fyr: Coordinate /fyr-swarm waves -> fyr land -> /fyr-handoff
    end
```

Follow these seven steps in order:

1. **Run `fyr resume`:** Load `AGENTS.md`, open records, the newest handoff, `TODO.md`, open plans, and memory.
2. **Search before opening files:** Query `fyr ast --slice`, `--symbol`, `--contracts`, `--affected`, and `--skeleton`. If scope spans `10+` unread files, dispatch `explorer` and save its brief as a closed recon plan.
3. **Draft `PLAN-*`:** Write the plan in `.agents/scratch/` per [`skills/fyr-feature/SKILL.md`](skills/fyr-feature/SKILL.md) and store it with `fyr record add plan`. Pick worker and judge models with `fyr models --pick`. If a surface exceeds one screen, author a `SPEC-*` record via `/fyr-spec` first.
4. **Run a cold-reader check when owed:** Dispatch `reviewer` once with plan text only (`<= 15` tool calls, `<= 10` findings). Run it for multi-wave, `PRD.md`, architecture, or risk-keyed single-phase plans (concurrency/async, CLI/JSON changes, `2+` packages, or trust boundaries). Skip other single-phase plans with `[-]` listing risk keys checked. Apply accepted fixes with `fyr record edit`.
5. **Hold one pre-build interview:** Settle `Open:` rows, approve `PRD.md` or `ADR-*` updates, confirm test tiers, and record `workers: yes | no`. Plans with `>= 3` disjoint AI slices default to `workers: yes`.
   - If `workers: no`, store Phase 1's `/fyr-handoff` with a verbatim `## Kickoff` block and stop.
   - If `workers: yes`, stay in the session and launch Wave 1 as the `/fyr-swarm` coordinator.
6. **Build autonomously within boundaries:**
   - When a minor choice arises mid-phase, decide it and append a `D-row` (`by: implementer`) under `## Decisions`.
   - Queue closed-set items in `TODO.md` `Backlog` and summarize them in `Next Steps`.
7. **Checkpoint the phase:** Confirm the phase `**Checkpoint:**` check, tick `PLAN-*`, update `TODO.md`, commit, push, and run `/fyr-handoff`. Copy verbatim `## Kickoff` blocks from [`skills/fyr-handoff/SKILL.md`](skills/fyr-handoff/SKILL.md). (`change` is optional per `PRD.md` R7.)

## 4. Feature to Finish

After interview approval, run phases sequentially (`workers: no`) or in parallel swarm waves (`workers: yes`) until verification, review, and DoD close the feature.

### 4.1 Single-track phases (`workers: no`)

Use single-track execution for tightly coupled edits (`1`–`6` files), one phase per fresh session:

1. **Write a failing test first:** Reproduce the behavior, including must-pass and must-fail cases for validators or guards. Confirm it fails as expected.
2. **Make the smallest passing edit:** Follow [`rules/code-modularity.md`](rules/code-modularity.md) and skip unrelated refactors.
3. **Verify and tick progress:** Run the task's `verify:` check and tick `- [x]` in `PLAN-*` with `fyr record edit`.
4. **Close the phase:** Run `fyr verify`, update `TODO.md`, run `fyr record sync-todo` (syncing `DREAM.md` and cleaning legacy `TODO.md` blocks), and run `/fyr-handoff` when phases remain.

### 4.2 Parallel swarm (`workers: yes`)

Use `/fyr-swarm` ([`skills/fyr-swarm/SKILL.md`](skills/fyr-swarm/SKILL.md), [`rules/agy-dispatch.md`](rules/agy-dispatch.md)) for `3+` AI-only slices with disjoint `Files:` leases.

```mermaid
flowchart LR
    quota["1. Pick Models\nfyr models --pick"] --> spawn["2. Spawn Workers\nworkspace=share\ndisjoint Files: leases"]
    spawn --> build["3. Worker Build\nRed-first + commit\n+ verify"]
    build --> gate["4. Mechanical Gate\nfyr gate --lease <glob>"]
    gate --> judge["5. Cross-Family Judge\nDiff + test output only"]
    judge --> land["6. Wave / Sequential Land\nfyr land --wave-file | --lease"]
    land --> knee["7. Wave Audit\nfyr metrics ingest +\ntrajectory"]
```

1. **Pick models once:** Run `fyr models --pick builder` and `fyr models --pick judge` (or `fyr models --pick judge --panel 3`). `PreToolUse` enforces `models-policy.json` (`[MODEL_POLICY]`) across `invoke_subagent`, `swarm`, `run_workflow`, and raw `curl CreateConversation`, while `PreInvocation` warns on policy-blocked interactive sessions (`[MODEL_POLICY_VIOLATION]`).
2. **Assign disjoint write leases:** Declare exact `Files:` globs per slice. Dispatch `builder` ([`agents/builder/agent.md`](agents/builder/agent.md)) for `<= 2` slices. For `>= 3` slices, run [`workflows/phase_loop.py`](workflows/phase_loop.py) (default `judge: none`, fast non-`-race` loop) or native `swarm`.
3. **Gate worker branches:** Workers commit on `work/<slice>`, detach `HEAD`, and never push or touch `main`. Run `fyr gate` to reject out-of-lease files, forbidden modes, numstat spikes, secrets, and trailers.
4. **Judge across families:** Give a cross-family judge only the diff and test output. Route defect packets back to the same worker for at most `2` rounds.
   - **Single judge (`--judge`):** Passes one criterion (`fyr gate --judge` or `fyr land --judge`) to one confined sandbox.
   - **3-sandbox panel (`--judge-panel`):** Adds `--panel-consensus 2/3|3/3` (`2/3` default) and optional `--judge-models m1,m2,m3`.
   - **Cap & escalation:** Caps at `MaxPanelTries = 2` (`max 2 tries`), sharing fenced peer rationales on try `2`. Any `denied_actions` vetoes `PASS` across both `2/3` and `3/3`; under `2/3`, two `FAIL` verdicts early-cancel the third seat (`CANCELED`, omitted from `panel_seat` rows) while two `PASS` verdicts wait for all three seats. Unresolved splits fail closed (`ESCALATE`), write a `0600` dissent artifact under `.agents/scratch/agents/`, and halt `workflows/phase_loop.py`.
5. **Land deterministically and audit:** For `>= 2` disjoint passing branches, stage the wave with `fyr land --wave-file <manifest> --json` (one authoritative `-race` verify and bisect on failure); for a single branch or `--judge` runs, land one branch at a time via `fyr land`. Each land squash-verifies in a detached worktree, fast-forwards `main`, deletes the branch(es), and refreshes `verify.stamp`. Finish with `fyr metrics ingest` and `fyr metrics trajectory`.

### 4.3 Bugs and releases

- **Bug to finish (`/fyr-bug`):** Follow [`skills/fyr-bug/SKILL.md`](skills/fyr-bug/SKILL.md). Write a Problem note, query `fyr ast --slice` and `--affected`, and run blind `explorer` diagnosis without sharing your hypothesis. Add a failing test, apply the smallest fix across matching call sites, run diff `reviewer`, and store a `BUG-*` record.
- **Release to finish (`/fyr-release`):** Follow [`skills/fyr-release/SKILL.md`](skills/fyr-release/SKILL.md) on an explicit `/fyr-release vX.Y.Z` operator turn only. Complete dirty-tree DoD first, then run [`workflows/release_gate.py`](workflows/release_gate.py) and affected `fyr eval` rows (passing `--expect-skill` when checking skill loading). On `VERDICT: SHIP`, create an unsigned annotated tag, push, publish checksum-verified assets, and run Git deploy steps (`docs/deploy.md` or `README.md` `## Deploy`, merged with `DEPLOY-*` host defaults).
- **Autonomous skill loops (`fyr auto`):** Inspect SIM history with `fyr auto sim status`, validate worker JSONL store-free with `fyr auto check-drafts`, and let `.agents/scratch/auto-input/` plus the pre-eval duplicate-diff gate bound skill retries ([Dream & Auto](features/dream-and-auto.md)).

### 4.4 Queue triage and short-row queues

Use `/fyr-triage [backlog|dream|all]` as the unified queue front door (`ADR-552`). Root queue files hold one short row per item while full records stay in `brain.db`.

- **`default` / `backlog` mode:** Triages GitHub issues and PRs, `TODO.md` `## Backlog`, and open `BUG-*` records. Excludes `DREAM.md` unless a `PROPOSAL-*` ID is passed.
- **`dream` mode:** Reads `DREAM.md` `PROPOSAL-*` rows and runs internal `/fyr-dream` Steps 1–4 for one numbered approval list. Also evaluates project and global `MEMORY-*` cards.
- **Conditional `/fyr-retro` handoff:** Approved rule, skill, procedure, memory proposals, and promoted memories hand off to `/fyr-retro` pre-triaged apply. Records save under the non-cursor-moving title `Triage Dream —`.
- **Code routing and `ADR-070`:** Code and bug proposals route to Agent Briefs or `/fyr-swarm`. Verified harness checkouts apply harness items; consumer repos keep them `queued` (`ADR-070`).
- **`all` mode:** Reviews both `backlog` and `dream` queues in one grouped attention view.
- **Direct skills preserved:** `/fyr-retro` remains directly callable and exclusively owns `dreamer` dispatch. `/fyr-dream` remains intact as the internal memory engine.
- **Short-row Track 3 contract (`ADR-552`):** Keep `- [ ]` checkboxes strictly in `TODO.md` `## Now`. Queue rows in `TODO.md` `## Backlog`, `ROADMAP.md` `## Planned`, and `DREAM.md` `## Auto / Proposals` use ``- YYYY-MM-DD · [<tag>] <summary <= 80 runes> (`<ID>`)``. `internal/trail` clamps `DREAM.md` display summaries to `MaxProposalSummaryRunes = 80` with verbatim backticked IDs.

## 5. Definition of Done (DoD)

Every task, bug fix, phase, or feature clears three ordered steps before closing. Fix review findings before stamping verification and pushing.

```mermaid
flowchart LR
    step1["Step 1: Verify\nfyr verify -> verify.stamp"] --> e2eCheck["Optional Step 1b\nverifier (e2e / smoke)"]
    step1 --> step2a["Step 2a: Review\nreviewer + security"]
    e2eCheck --> step2a
    step2a --> step2b["Step 2b: Docs & Trail\ndocs + brain.db + TODO.md"]
    step2b --> step3a["Step 3a: Close Single Task\nfyr close (when stamp fresh)"]
    step3a --> step3b["Step 3b: Stage & Push\nexplicit git add + push"]
    step3b --> step3c["Step 3c: Handoff (if needed)\nfyr record add handoff or /fyr-handoff"]
```

### Step 1: Verify

1. **Run `fyr verify`:** Execute `fyr verify` (or `fyr verify --test "<cmd>"` on non-Go stacks) after final edits. It runs Go/`go.work` checks or the explicit `--test` command plus `fyr check`, then writes `.agents/scratch/verify.stamp`.
2. **Honor explicit test overrides:** When the operator requests one narrower test command, run `gofmt -l .`, `go vet ./...`, and that command.
3. **Dispatch `verifier` only when owed:** Run `verifier` for browser e2e, container smoke, or live HTTP smoke. Store its report with `fyr record add testing`.

### Step 2: Review, Docs, and Trail

1. **Dispatch `reviewer`:** Pass the diff only when changes reach `200+` lines, touch `8+` files, or fix a bug (bundled review). Add `--docs` for interface, CLI, or deploy changes, or run [`workflows/review_parallel.py`](workflows/review_parallel.py) for multi-lens sweeps.
2. **Dispatch `security`:** Run `security` on any diff touching auth, crypto, credentials, IAM, parsing, allowlists, or dependencies. Fix confirmed issues (max `2` rounds) and log outcomes on the `review` record.
3. **Update living docs:** Edit Track 1 docs (`README.md`, `SDD.md`, `TDD.md`, `Workflow.md`, `docs/`, `features/`) and `brain.db` specs/guides when behavior changes. Keep all nine mandatory scaffold items intact (`ADR-549`, verified by `fyr check` `scaffold-docs`). Handle `<= 100`-line edits directly; dispatch `documentation` for larger edits.
4. **Sync trail, `DREAM.md`, and `TODO.md`:** Optionally record `change`, store any `adr` or `bug`, tick `PLAN-*`, run `fyr record sync-todo`, and run `fyr git-check`.

### Step 3: Close

1. **Close stamped single tasks before commit:** For a single self-contained task with a fresh `.agents/scratch/verify.stamp`, run `fyr close --title <title> --body-file <path>` first. It writes the handoff, syncs `DREAM.md` and `TODO.md`, and appends `brain.db` `v7` `activity_log` (`fyr record log`; `ADR-549`).
2. **Export, stage, commit, and push:** If `.agents/trail.jsonl` is tracked, run `fyr record export` first. Inspect `git diff --numstat` and `git diff --cached --stat`, then stage files by name (never `git add -A`). Abort on credential files (`.env*`, `*.pem`, `*.key`, `*.tfvars`, `*.tfstate`), commit with zero trailers, and push.
3. **Run post-push handoff or compaction when needed:**
   - **Stamp-less single task:** Run `fyr record add handoff` after committing and pushing.
   - **In-session compaction (`[PRE_COMPACT_DUE]` or `TokenKnee`):** Run `fyr checkpoint save --next "<next>"` and `/compact <focus + next>` to continue here.
   - **Phase checkpoint, `TokenKnee`, or pause:** Run `/fyr-handoff` after committing and pushing to audit trail parity and write `HANDOFF-*` with a verbatim `## Kickoff`. Run `fyr metrics ingest` once, and optionally auto-spawn via `fyr continue spawn` when enabled for approved `who: AI` work.

### DoD Ownership Matrix

| Step | Action | Trigger | Owner | Artifact |
|---|---|---|---|---|
| **1a** | `fyr verify` | Standard task, phase, or feature | Main agent | `.agents/scratch/verify.stamp` |
| **1b** | `verifier` | Browser e2e, container, or HTTP smoke owed | `verifier` | `TESTING-*` record |
| **2a** | `reviewer` | `200+` lines, `8+` files, or `/fyr-bug` fix | `reviewer` | `REVIEW-*` record |
| **2b** | `security` | Auth, crypto, credentials, IAM, parsing, allowlists, deps | `security` | `REVIEW-*` record |
| **2c** | Living docs + `fyr check` | Behavior, interface, plan, or deploy changed | Main (`<= 100` L) / `documentation` | Updated docs (`0` findings) |
| **2d** | `fyr git-check` + trail | After write subagents and before commit | Main agent | `PLAN-*`, `DREAM.md`, `TODO.md`, `brain.db` `activity_log` |
| **3a** | `fyr close` (pre-commit) | Single task with fresh `verify.stamp` | Main agent | `brain.db` `activity_log` append + `DREAM.md`/`TODO.md` sync |
| **3b** | Stage, check trailers, push | Clean tracked diff ready to land | Main agent | Zero-trailer remote commit |
| **3c** | `fyr record add handoff` / `/fyr-handoff` | Stamp-less task or phase checkpoint (post-push) | Main agent | Immutable `HANDOFF-*` record |
