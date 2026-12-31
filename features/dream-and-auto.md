# Idle-Time Consolidation (`fyr dream`) & Self-Improvement (`fyr auto`)

`fyr dream` and `fyr auto` rate stale Antigravity conversations, consolidate memories in tool-free plan mode, and run eval-gated skill improvements behind one binary `on` / `off` switch (`ADR-523`, `ADR-524`). See [CLI Reference](../docs/cli-reference.md) for all `fyr dream` and `fyr auto` flags.

## Global switch and hourly sweep (`fyr auto` and `fyr dream`)

`fyr auto on` writes `~/.config/fyr/auto.json`, installs one hourly timer (`fyr-auto` / `com.fyr.auto`), and removes legacy `fyr-dream` units. Use `--conversation-idle D` (`1h` default, `5m–7d`) to set staleness. Lockless `fyr auto pause` (`15m–30d`, default `24h`) sets `paused_until` while keeping the timer installed. Hourly runs halt with `G1_PAUSED` until expiry or lockless `fyr auto resume`. `fyr auto status` shows switch and pause state, budget, asks, and any pending `fyr install` banner. `fyr auto log` tails `auto.log` via `O_NOFOLLOW`.

```mermaid
flowchart TD
    timerTick["Hourly timer (fyr auto run)"] --> g1Switch{"G1 on & unpaused (G1_PAUSED)\n& G2 lock free?"}
    g1Switch -- "No" --> stopEarly["Log gate & exit"]
    g1Switch -- "Yes" --> ingestStep["1. fyr metrics ingest"]
    ingestStep -- "< 4/day" --> dreamStep["2. fyr dream --all\n(all workspaces; sliding window)"]
    ingestStep -- "G9_DAILY_CAP" --> machineGates
    dreamStep --> rateStep["3. Redact & rate conversations\n(plan mode -> session_ratings)"]
    rateStep --> machineGates{"4. G3 AC power & G9 quota\n(>= 50%/30%, < 4/day)?"}
    machineGates -- "No" --> freeChecks["Free git checks only"]
    machineGates -- "Yes" --> workerGate{"Clean git tree (G8)?"}
    workerGate -- "No" --> keepProposals["Keep ratings & proposals"]
    workerGate -- "Yes" --> runWorker["5. Spawn 1 isolated worker\n(30m via internal/isolate)"]
    freeChecks --> finishStep["6. Record background_runs (v16+)\n& write daily HTML report"]
    keepProposals --> finishStep
    runWorker --> finishStep
```

During step 2, `fyr dream --all` (`internal/dream/targets.go`) discovers every workspace without registration (`G6` retired):

- **Sources:** Unions `conversation_summaries.db`, `brain.db` scopes, `search.db` projects, and the harness checkout.
- **Refused paths:** `dream.IsEphemeralPath` and `dream.IsRefusedWorkspace` (`internal/dream/ephemeral.go`) skip system roots, `~/Desktop`, `~/Downloads`, `~/.gemini/*/brain/<uuid>`, worktrees, sandboxes, and `.agents/scratch`, pruning them at `0d`.
- **Non-git & global:** Empty `workspace_uris` map to `search.GlobalWorkspace` (`"__global__"`). Non-git dirs stay active, and `agy remote-control serve` counts as an active session.
- **Sliding window:** `AgyConversationTextInWindow` evaluates conversations modified in `(since, now - conversation_idle]` even while another session runs (`G4`, `G5`, `G7` retired). Watermarks advance only to the latest rated timestamp (`<= cutoff`); failures wait `24h`.

During each sweep, `fyr auto` also piggybacks an opt-outable 24h `llmleaderboard.com` Rank feed refresh (`ADR-007`). Disable it with `FYR_OFFLINE=1` or `fyr models policy set --rank-feed off`.

## Stale-conversation rating, diagnostics, and `metrics.db` telemetry

`fyr dream` scrubs conversations, plans, memories, feedback, bounded SIM slices, diagnostics, and hidden-coupling hints through `internal/redact`. It invokes `agy --mode plan` with zero tools to write structured ratings and global `queued` proposals.

- **Knees & diagnostics:** `DreamTrajectoryDigest.KneeExceeded` (`internal/metrics/dream_digest.go`) counts sessions reaching calibrated `60%` knees (`180k`/`300k` degradation onset). `unaddressedDiagnosticSignals` (`internal/auto/diagnostics.go`) triggers `retro-lite` and injects redacted diagnostics into prompts.
- **`session_ratings` & `background_runs` (`metrics.db` v17):** `session_ratings` stores outcome (`1–5`), efficiency (`1–5`), plan alignment, skill action, and target skill. `background_runs` stores run outcomes (`pass`, `fail`, or `blocked` on `G9_USAGE_UNREADABLE` / `G9_POOL_UNREADABLE` / `G3_POWER` with zero workers), `halt_reason`, durations, and efficiency counts (`kickoff_bytes`, `evidence_dropped`, `drafts_invalid`, `eval_sessions_saved`, `dup_short_circuits`).
- **Reports & proposals:** `fyr report` displays ratings and background runs; `fyr auto run` writes one daily HTML report (`0600`, `O_EXCL`). Scores `<= 3` or requested changes queue `PROPOSAL-*` rows after overlap (`>= 0.65`) and normalized `(target, file)` open-proposal deduplication.

## Dreaming worker classes and risk rubric

Each sweep runs at most one isolated worker via `internal/isolate` (`30m` timeout, explicit `--model`, `4` runs/day, `4h` cooldown unless `--force`). Three zero-tool `DraftsOnly` classes (`memory-consolidation`, `retro-lite`, `memory-candidates`) inspect only `SessionDigest` summaries. `SessionDigest` strips prompt metadata wrappers and non-error `read_file` bodies while preserving real errors. `missing-skill` searches `skills.sh` without browsing the repo.

All four `DraftsOnly` classes run on dirty, non-git, and `__global__` roots; code tasks require a clean tree (`G8`). Consumer workspaces omit global daily digests and global SIM signals. Draft attribution routes `target: harness` and `sig:global:*` proposals to the harness repo or `__global__`, never to consumer workspaces. Sweeps unify `Auto` and `Dream` duplicates, enforce normalized `(target, file)` open-proposal deduplication, and auto-seed `holdout.md`. Sweeps edit stale proposals to `rejected` without deleting rows (`R7`): `still_regressing` expires after `14d` and idle machine proposals after `30d`. Retired or missing skill and workflow targets expire immediately, while operator proposals stay untouched.

Workers write drafts to `.agents/scratch/agents/auto-drafts.jsonl` (`provenance: derived`). Run `fyr auto check-drafts` (`--json` supported) to validate draft JSONL store-free before ingest. Go scrubs secrets before archiving under `auto/drafts/` and checks per-class allowlists before writing `brain.db` (`internal/auto/drafts.go`). If every line in a `DraftsOnly` run is invalid, the run fails without advancing watermarks. For `harness-edit` and `distill`, `fyr auto` stages redacted evidence files under `.agents/scratch/auto-input/` and delivers a `<= 8 KiB` Kickoff pointer to `INDEX.md`. Inspect the global Self-Improvement Memory ledger read-only with `fyr auto sim status`.

| Scope | Permitted Classes | Checkout Edits? |
|---|---|---|
| Clean consumer repo | `memory-consolidation`, `retro-lite`, `memory-candidates`, `distill`, `missing-skill` | None (`OutcomeDrafts` / `OutcomeProposal`) |
| Clean harness repo | All above plus `harness-edit` (`skills/`) and harness `distill` | Local `work/auto-*` branch behind `k=3` eval gate |

The risk rubric (`internal/auto/rubric.go`, mirrored in `skills/fyr-auto/SKILL.md`) blocks edits to judges, guards, or non-skill files:

- **Denied paths:** `PRD.md`, `AGENTS.md`, `context/`, `rules/`, `agents/`, `internal/eval/`, `internal/auto/`, `internal/isolate/`, `internal/redact/`, `cmd/fyr/`, `embed.go`, `.agents/eval/`, `skills/fyr-auto/`, `skills/VENDORED.md`, `*_test.go`, CI configs, and manifests.
- **Proposal-only actions:** Pushes, releases, deploys, real-home installs, third-party skills, MCP servers, new deps, or net deletions over `200` lines.
- **Tamper tripwire:** Before and after each worker run, `fyr auto` verifies `auto.json` bytes and `runs.json` SHA-256 digests. Any mismatch disables `fyr auto`.

## The `k=3` behavioural eval gate

Before landing a `harness-edit` or harness `distill` branch (`work/auto-*`), `internal/auto/sim_gate.go` short-circuits duplicate non-trail diffs (`>= 0.85` line-Jaccard similarity against rejected attempts within `30d`). `internal/auto/eval_plan.go` verifies matching eval rows exist (`hasMatchingEvalRows`), including `triage-dream` alongside `triage`, `dream`, `retro`, and `dreamer`. It then runs a bounded `k=3` comparison (`<= 24` sessions) with `fyr eval --expect-skill` across targeted, regression, and `holdout.md` rows, rejecting skill ties when the edited skill never loaded:

```mermaid
sequenceDiagram
    participant Auto as "internal/auto (eval gate)"
    participant Eval as "fyr eval (internal/isolate)"
    participant WT as Detached Worktree
    participant Local as Local Branch
    Auto->>Eval: Run targeted, regression & holdout rows (k=3) on HEAD
    Auto->>Eval: Run same rows (k=3) on candidate (cap 24 sessions)
    alt Any row drops, regression fails, or holdout fails
        Auto-->>Local: Keep work/auto-* & file proposal with scores
    else All rows hold or improve
        Auto->>WT: Squash-merge onto HEAD & run # auto: test + fyr check
        WT-->>Auto: PASS
        Auto->>Local: Re-check G1/G3 & fast-forward 1 commit (no push)
    end
```

`fyr auto` never pushes commits and never writes into your real `$HOME`. On clean `main` scaffolded checkouts, `fyr auto` and `fyr dream` sync `DREAM.md` and `TODO.md` (`chore(fyr): sync DREAM and TODO`, never pushing). Activity entries write strictly to `brain.db` `activity_log` (`fyr record log`), never Git `LOG.md` (`ADR-549`). Root `DREAM.md` maintains fenced `## Auto / Proposals` (`ADR-548`, `ADR-552`), empty at `0` queued proposals and capped at `20` rows plus one overflow line. Rendered rows follow ``- YYYY-MM-DD · [<tag>] <summary <= 80 runes> (`<ID>`)``, clamping display text to `MaxProposalSummaryRunes = 80` while preserving verbatim backticked IDs for `fyr check` and full titles in `brain.db`. `TODO.md` `## Backlog` and `ROADMAP.md` `## Planned` use the same short-row format, keeping checkboxes in `TODO.md` `## Now` only. Sync strips legacy fenced proposal blocks from `TODO.md` while keeping active work untouched. Sync skips active `.agents/scratch/release.lock` (plus legacy `preflight.lock`, `2h` TTL) or repo and session activity within `15m`. Accepted skill edits stay as one local commit marked `install pending` until you review, run `fyr install`, and push (`R8`, `R9`). On binary or zip machines, skill-rewrite findings stay queued as `target: harness` proposals.

<details>
<summary>Active & retired gates and the 6 dreaming task classes</summary>

### `fyr auto` gates (`G1`–`G9`)

| Gate | Status | Checks | Timing |
|---|---|---|---|
| **G1 Switch** | Active | `auto.json` parses strictly (`enabled: true`, `conversation_idle` `5m–7d`, unpaused or `paused_until` expired; else `G1_PAUSED`) | Before run, after ingest/dream, per workspace |
| **G2 Lock** | Active | Non-blocking `flock` on `~/.config/fyr/auto/auto.lock` | Real runs only |
| **G3 Power** | Active | AC power (Linux `/sys/class/power_supply`, macOS `pmset`) | Before sweep and per workspace |
| **G4–G7** | Retired | Replaced by per-conversation `conversation_idle` and auto-discovery (`ADR-524`) | — |
| **G8 Clean** | Scoped | Clean branch with upstream and `0` commits ahead | Git-mutating tasks and `applyBranch` only |
| **G9 Quota** | Active | `< 4` runs/day (`G9_DAILY_CAP` also skips hourly `dream`), `>= 4h` cooldown (`--force` bypasses), pool `>= 50%` 5h / `>= 30%` week | Before hourly `dream` (`G9_DAILY_CAP`) and before starting a worker |

### The 6 dreaming task classes

| Class | Trigger | Scope | Outcome |
|---|---|---|---|
| `memory-consolidation` | `>= 10` closed memory records | Any root (`DraftsOnly`) | `OutcomeDrafts` (`memory`, `proposal`, `finding`) |
| `retro-lite` | Stale sessions or unaddressed diagnostics | Any root (`DraftsOnly`) | `OutcomeDrafts` (`proposal`, `feedback`, `finding`) |
| `memory-candidates` | Pending memory candidates | Any root (`DraftsOnly`) | `OutcomeDrafts` (`memory add`, `finding`) |
| `distill` | Repeated verb/skill sequence (`>= 3`) | Clean git / Harness | `OutcomeProposal` or `OutcomeEvalGate` |
| `missing-skill` | Queued missing-skill proposal | Any root (`DraftsOnly`) | `OutcomeDrafts` (`proposal`, `finding`) |
| `harness-edit` | Eligible `target: harness` proposal | Clean harness repo | `OutcomeEvalGate` (`k=3` gate + tests + `fyr check`) |

</details>

## Triaging proposals and memory (`/fyr-triage dream`)

`/fyr-triage [backlog|dream|all]` is the unified queue front door for local queues and overnight proposals (`ADR-552`). Use `/fyr-triage dream` to review `DREAM.md` proposals and `MEMORY-*` cards in one numbered approval list.

- **Queue modes:** `default`/`backlog` triages GitHub issues/PRs, `TODO.md` `## Backlog`, and open `BUG-*` records only. `dream` triages `DREAM.md` `PROPOSAL-*` rows plus an internal `/fyr-dream` Steps 1–4 `MEMORY-*` check. `all` combines both queues in one grouped view.
- **Kind-based routing:** Approved rule, skill, procedure, and memory proposals plus promoted memories hand off conditionally to `/fyr-retro` pre-triaged apply. Non-escalating runs apply rejections and memory edits directly without invoking `/fyr-retro`. Code and bug proposals route to Agent Briefs or `/fyr-swarm`.
- **Cursor and harness isolation:** Escalated runs record under `Triage Dream — <project> (<date>)`, preserving the `Retro —` cursor of `/fyr-retro`. Verified harness checkouts auto-detect and hand off to `/fyr-retro --harness` apply; consumer repos keep harness proposals `queued` (`ADR-070`; see `SPEC-fyr-delivery` § The model for delivery boundaries).
- **Intact skills and evals:** `/fyr-retro` stays directly callable and remains the sole owner of the `dreamer` subagent. `/fyr-dream` stays intact as the internal memory consolidation engine. Eval row `triage-dream` pins this workflow alongside `triage`, `dream`, `retro`, and `dreamer`.

## Automatic conversation retention (`fyr conversations`)

`fyr conversations` archives and deletes stale Antigravity conversations in two stages via Antigravity's loopback `ConversationService` API (`ADR-538`). It never writes directly to Antigravity SQLite files and never adds a second OS timer.

- **Commands (`on`, `off`, `status`, `prune`, `log`):** `fyr conversations on` writes `~/.config/fyr/retention.json` (`2d` archive, `14d` delete, `1h` hook interval, `25`/`25` caps). `off` disables retention locklessly, `status` shows thresholds and last run, `prune` runs one pass, and `log` tails `retention.log`.
- **Two-stage policy & `#1` protection:** Stage 1 archives idle conversations after `archive_after` (`2d`). Stage 2 deletes archived ones after `delete_after` (`14d`, or `0`). Pruning always protects running, current, pinned, starred, `keep`/`no-prune`, and `#1` latest conversations per project.
- **Readiness gates:** Before mutating, `prune` checks that `fyr metrics ingest` has recorded the conversation. When `fyr auto` is on, non-ephemeral projects also wait for `fyr dream` and `retro-lite` watermarks. Manual runs accept `--force` to skip readiness gates; `--from-hook` refuses `--force`.
- **`SessionStart` Path A/B trigger:** When enabled and past `hook_interval`, `SessionStart` spawns one detached, `flock`-locked `fyr conversations prune --from-hook` child (Path A). Without loopback credentials, Path B skips DB copies above `2 MiB` (fail-open, preventing `ret-rows-*` timeout leaks) and otherwise prints a 1-line capsule notice with ready counts.

## Next steps

Preview automation gates safely, check full CLI flags, or inspect recent session ratings:

- Run `fyr auto status`, `fyr auto sim status`, `fyr auto check-drafts`, `fyr auto log`, or `fyr auto run --dry-run` to inspect state safely.
- Run `/fyr-triage dream` (or `/fyr-triage all`) to triage queued `DREAM.md` proposals and `MEMORY-*` verdicts.
- Preview conversation retention safely with `fyr conversations status` or `fyr conversations prune --dry-run`.
- Check all `fyr dream` and `fyr auto` flags in [CLI Reference](../docs/cli-reference.md).
- View conversation ratings and background runs in `fyr report --web` or `fyr report --md`.
