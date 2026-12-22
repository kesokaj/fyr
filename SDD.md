# SDD — fyr

How the harness parts fit together: session content, the `fyr` binary, local stores, and isolation boundaries.
Status: current · Last updated: 2026-12-22 · Requirements: [PRD.md](PRD.md) · Technical design: [TDD.md](TDD.md)

<!-- Present-tense rational architecture readable in ten minutes. Detailed surface contracts live in SPEC-* records (`fyr record get <ID>`), and rationale lives in ADR-* records (`fyr record list --kind adr`). Components are M1–M29; each maps to PRD requirements and to TDD sections. -->

## Context

`fyr` is a local-first harness and build controller for the Antigravity CLI (`agy`). It deploys static customization files and enforces session memory, code intelligence, verification, and bounded self-improvement without background daemons.

- **In scope:** Antigravity customization files, one-shot `< 250 ms` hooks, local SQLite stores, OS-confined workers, and offline views.
- **Out of scope:** Other CLIs (R1), background daemons, commit gates, CI pipelines (R3), and cloud services (R8).
- **Audience split:** Git human docs follow ASD-STE100, agent files stay concise, and SQLite stores are 100% agent-only (`SPEC-fyr-docs-harness`).

### Container view (C4 Level 2)

The diagram shows runtime containers on an operator machine and the three external boundaries (`GitHub`, the model provider, and the opt-out Rank feed).

```mermaid
flowchart LR
  dev["Operator<br/>(Person)"]
  agy["Antigravity CLI (agy)<br/>(Host Runtime)"]
  harness["Installed Harness<br/>(~/.gemini/config/)"]
  fyrBin["fyr Binary<br/>(Go CLI & Hooks)"]
  brainDB[("brain.db<br/>(Trail, Memory, SIM)")]
  metricsDB[("metrics.db<br/>(Session Shapes & Ratings)")]
  searchDB[("search.db<br/>(AST Graph & Read Ledger)")]
  gh[("GitHub<br/>(Repo & Releases)")]
  llm[("Model Provider<br/>(Dream, Eval, Auto)")]
  rank[("llmleaderboard.com<br/>(Opt-out Rank Feed)")]

  dev -->|installs, updates, approves| fyrBin
  dev -->|starts sessions| agy
  gh -->|pull, release, or zip| fyrBin
  fyrBin -->|deploys files and hooks| harness
  harness -->|rules, skills, agents, hooks| agy
  agy -->|CLI verbs and fast hooks| fyrBin
  fyrBin -->|reads and writes| brainDB
  fyrBin -->|ingests and queries| metricsDB
  fyrBin -->|indexes and guards| searchDB
  fyrBin -.->|redacted dream and isolated runs| llm
  fyrBin -.->|24h cached read-only GET| rank
```

### Architectural invariants

Executable fitness tests (`TestPackageLayeringAndSQLiteConfinement`) lock five structural boundaries across every Go package.

- **Single external dependency:** `modernc.org/sqlite` is the only direct third-party dependency in `go.mod`, confined to `internal/sqliteutil` (R4).
- **Zero-outbound leaves:** `.`, `internal/trail`, `internal/redact`, `internal/graph`, `internal/webpreview`, `internal/readledger`, `internal/isolate/acp`, and `internal/isolate/creds` import zero internal packages.
- **Installer isolation:** `internal/harness` imports only root package `.` and never links SQLite (R4).
- **One-way orchestration:** Domain packages never import orchestrators (`internal/auto`, `internal/dream`, `internal/gate`).
- **Permanent vs derived stores:** `brain.db` and `metrics.db` migrate forward permanently; `search.db` is a rebuildable cache (R4).
- **CLI decomposition (`ADR-537` D1):** `fyr search` splits into `search`, `hook`, `ast`, and `vet` (`v9.x` shims retired in `v10.0.0`).

## Components

Content directories (`M1`–`M4`) hold files that sessions read, while the binary (`M5`–`M29`) deploys them and runs local tools. Shared SQLite helpers live in `internal/sqliteutil`. Retired component IDs (`M9` merged into `M7`, `M16`–`M18`, and `M27` relay) stay unallocated so trace history stays stable.

### Component view (C4 Level 3)

The binary layers CLI dispatch over isolated stores, runtime intelligence, control gates, OS sandboxes, and offline views.

```mermaid
flowchart TB
  subgraph sgEntry["CLI and Delivery"]
    emb["M1-M4 Embedded Content<br/>(context, skills, agents, embed.go)"]
    inst["M6 internal/harness<br/>(Installer and Linter)"]
    cli["M5 cmd/fyr<br/>(CLI Dispatcher)"]
  end

  subgraph sgCore["Stores and Runtime Intelligence"]
    brn["M7 brain and M15 trail<br/>(Trail, Memory, SIM, Git)"]
    srch["M8 internal/search<br/>(AST, Hooks, Vet, Ledger)"]
    met["M10 internal/metrics<br/>(Ingest, Reports, Digests)"]
    mod["M21 internal/models<br/>(Catalog and Quota Routing)"]
  end

  subgraph sgOps["Control, Isolation and Automation"]
    ctrl["M14 check, M20 gate, M23 watch, M29 gc<br/>(Drift, Leases, Hang Check, Artifact GC)"]
    auto["M11 dream, M13 eval, M19 auto, M28 conversations<br/>(Sweep, Evals, Self-Improve, Retention, Continue)"]
    iso["M12 redact and M22 isolate<br/>(Redaction, Landlock, Seatbelt)"]
  end

  subgraph sgAux["Offline Views and Transfer"]
    aux["M24 webpreview, M25 graph, M26 state<br/>(Preview, Constellation, Zip)"]
  end

  emb --> inst
  cli --> inst
  cli --> brn
  cli --> srch
  cli --> met
  cli --> mod
  cli --> ctrl
  cli --> auto
  cli --> aux
  ctrl --> brn
  ctrl --> iso
  auto --> brn
  auto --> met
  auto --> mod
  auto --> iso
  srch --> brn
  srch --> mod
  aux --> brn
  aux --> met
```

<details>
<summary>Component inventory (M1–M29)</summary>

| ID | Component | Responsibility | Satisfies |
|---|---|---|---|
| M1 | `context/`, `rules/` | Global context and always-on rules deployed as one size-pinned block under Antigravity's rules budget. | R0, R1, R2, R3, R7 |
| M2 | `skills/`, `commands/` | 36 embedded Agent Skills (`SKILL.md` plus `references/`, including `architecture-diagrams`) and the empty `commands/` operator drop-in directory. | R2, R5, R7 |
| M3 | `agents/` | Seven native Antigravity subagents (`builder`, `reviewer`, `security`, `verifier`, `explorer`, `documentation`, `dreamer`). | R1, R5, R7 |
| M4 | `embed.go` | Embeds `context/`, `skills/`, `agents/`, `commands/`, `rules/`, and `workflows/` into the release binary. | R8, R9 |
| M5 | `cmd/fyr` | Dispatches 38 CLI commands (37 action verbs plus `help`), including `gc` (`verb_gc.go`), `continue` (`verb_continue.go`), `checkpoint` (`verb_gate.go`), `check-intent` (`verb_check_intent.go`), `verb_conversations.go`, `index --from-hook`, `ast --impact`/`--impact-diff`, `record log`/`sync-todo`, `record --rm-body-file`, `eval --keep-sandboxes`, scratch `install --home` auto-labeling, `status` `gc` output, `SessionStart`/`Stop` retention, GC, and detached index wiring, clean-tree `verify`/`close` index refresh, and `auto` daily GC and index piggyback, with `--json` output across action verbs (excluding write/transfer subcommands: `memory add`, `record add`/`edit`/`export`/`import`/`sync`, `metrics export`/`ingest`), help text, real-home guard, and three update paths. | R0, R4, R6, R8, R9, R10 |
| M6 | `internal/harness` | Plans, lints, renders, and installs files, `hooks.json`, and `workflows/*.py`; manages manifests, drift, uninstall, adopt, and releases. | R1, R3, R4, R5, R6, R9, R10 |
| M7 | `internal/brain`, `internal/sim` | Stores project trails, validity-scored memory, reverse-chronological `activity_log` (`internal/brain/activity_log.go`: `AppendActivityLog`, `ListActivityLog`, `brain.db` `v7`; `ADR-549`), and global SIM ledger (`internal/sim/attribution.go`, `internal/sim/status.go`, `sim_attempts.cue`, `attribution`, `diff_sig`), `.agents/trail.jsonl` sync, deterministic `DREAM.md`/`TODO.md` projection with `activity_log` append (`SyncRepoTodoAndLog`, `OpenRepoProposals`, `DisplayedRepoProposals` with a `20`-row cap; `ADR-548`, `ADR-549`), compact default `fyr resume` (with `--full`, unified nine-item `trail.MissingScaffoldDocs` partial-scaffold advisory, and optional `DESIGN.md` summary line), `fyr record get` (`--toc`/`--section`), `fyr record log`, and read-only `fyr auto sim status`. | R0, R4, R7 |
| M8 | `internal/search`, `internal/cochange`, `internal/readledger`, `internal/vet`, `internal/symgraph`, `internal/hooks`, `internal/hooks/guard`, `internal/hooks/telemetry` | Maintains AST-aligned FTS5 chunks, virtual boundary/doc-link `sym_refs`, pure-stdlib git historical co-change (`internal/cochange`), and symbol graph (`search.db` `v17` with `git_cochange_files`, `git_cochange`, `git_cochange_state`, `auto_vacuum=INCREMENTAL`, `CompactDB`, `CheckpointWALOnly`, `session_meta.updated_at`, bounded tables, scratch-free co-activity, synchronized `24h` `-2`/`-3` sentinel GC, and legacy ignored-path `co_activity` purge in `store.gcCtx`), read-only `SessionLastModel`/`SessionAgentRole` (`internal/search/compact_state.go`), hybrid FTS5-seeded `fyr ast --slice`, `fyr ast --symbol` (`BuildSymbolBody`), confidence-decayed multi-hop `fyr ast --impact` / `--impact-diff` with flat 1-hop `git_cochange`, multi-word `fyr search`, relaxed read-dedup ledger (`>= 600`-line / `32 KiB` clamp, `<= 250`-line / `12 KiB` advisory `[UNCHANGED_NOTE]`, binary/media exempt), bounded hook SQLite lock waits (`<= 30 ms` RO / `<= 40 ms` RW fail-open under `SQLITE_BUSY`), lean `< 30 ms` `PreInvocation` (compaction rehydration with consumed ledger cleanup, memory recall, knee cues, `[MODEL_POLICY_VIOLATION]` interactive warnings, explicit `/fyr-release` routing, advisory `>= 3`-slice coordinator notice without `VET_FIRST`/`EXECUTE_IMPROVED_PROMPT`/hard `[COORDINATOR_GUARD]`), `SessionStart` nine-item partial-scaffold advisory (`trail.MissingScaffoldDocs`; `ADR-549`) and detached GC/index hook slots, and `< 250 ms` fail-open hooks with `[GREP_GUARD]`, once-per-file `[IMPACT]`, advisory-only `Stop` `[IMPACT_GAP]`, `[MODEL_POLICY]` enforcement and canonical `class` hook parity (effort-gated fast class, explicit `role_preferences` exemption in `swarm`, `unknown` never upgraded; `ADR-008`, `ADR-009`), `[MID_FLIGHT_COMPASS]`, `[INTENT_DRIFT]`, `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]`/`[CONTEXT_KNEE_WARNING]` auto-continuation cues (`< 1 ms` RO `continuation.json` read), `[FYR_COMPACT_REHYDRATE]`, `[CHURN_WARN]`/`[CHURN_BREAKER]`, `[LEASE_DRIFT]`, and `Stop` drift gate (`ADR-030`). | R0, R3, R4 |
| M10 | `internal/metrics`, `internal/metrics/ingest`, `internal/metrics/show`, `internal/metrics/report` | Ingests session shapes, `trials.tokens` (with backfill), `trials.skill_loaded`, main-session `RunModels`, `run_workflow` child rollups, ratings, verdicts (`metrics.db` `v16` with `row_kind` panel attribution split and `background_runs` efficiency columns), dependency-impact events (`impact_advisory`, `impact_gap`, `route_drift`), and orchestration runs; builds diagnostics, daily digests (`"agy"`-scoped JSON `RollingKPIDeltas`), stratified policy evidence (`policy_evidence.go`, `policy_evidence_panel.go`), nested-git-safe project rollups, and `fyr report` (AST vs Search verb split including `fyr graph`, canonical `AST sub-verbs` including `--impact`/`--impact-diff`, dependency-impact KPIs, allowed vs blocked grep calls including `git grep`, `Summary.Numbers()` deltas, daily series, per-role/tag-cohort AST columns, Self-Improvement Efficiency, SIM attribution telemetry, and optional `PolicySuggestPointer`). | R0, R4 |
| M11 | `internal/dream` | Sweeps idle Antigravity workspaces, redacts inputs, deduplicates proposals against closed/memory records, syncs clean-`main` `DREAM.md`/`TODO.md` (committing `chore(fyr): sync DREAM and TODO`; guarded by `.agents/scratch/release.lock` plus legacy `preflight.lock` and `15m` active-session checks) while appending `brain.db` `activity_log` entries (`ADR-549`), and runs policy-routed tool-free plan-mode rating and consolidation passes. | R0, R3, R8 |
| M12 | `internal/redact` | Scrubs vendor tokens, credentials, and private keys before dream or worker inputs leave the machine, with surgical non-secret exemptions (`must-pass:` compounds and plural `tokens` JSON backtick fixtures) and safe `FirstNeedle` classes. | R3, R8 |
| M13 | `internal/eval` | Executes behavioural benchmark rows (`GUIDE-eval.md`) inside M22 OS-isolated sandboxes with validated `FYR_EVAL_MODEL` propagation, `--expect-skill` skill-load checks (`internal/eval/skill_load.go`), per-trial token totals, parallel scoring, stage timings, and post-`brain.Add` sandbox cleanup (`internal/eval/cleanup.go`: PASS delete, FAIL/ERROR heavy-subtree strip, `--keep-sandboxes` opt-out). | R6, R8 |
| M14 | `internal/check` | Verifies docs, CLI flags, anchors, `±2`-line pure-Go symbol citations (`symbol_citations.go`), pure in-memory presence-gated `route-drift` and root-relative `client-route-drift` checks (`ADR-030`), `SPEC-*` freshness/structure, `PRD`/`SDD`/`TDD` traces, STE style, budgets, nine-item mandatory scaffold completeness (`scaffold.go`: blocking `scaffold-docs`, advisory `scaffold-docs-note:`, and retired `LOG.md` advisory `scaffold-log-note:`; `ADR-549`), `TODO.md`/`DREAM.md` sync parity (`todo-sync`, advisory `dream-proposal-sync:`, `dream-proposal-orphan:`; `ADR-548`), opt-in `DESIGN.md` references (`design.go`, `design-ref`, `design-ref-note:`), `eval-overfit` skill scanning (`internal/check/eval_overfit.go`), clean-room deploy notes (`clean_room.go`), and `fyr git-check`. | R0, R7 |
| M15 | `internal/trail` | Provides safe git repository reads, worktree discovery, no-index markers, pure-Go symlink-safe `IntentStamp` IO/freshness (`intent_stamp.go`), `0600` `CompactLedger` IO (`compact_ledger.go`), shared nine-item scaffold detection (`scaffold.go`: `MandatoryScaffoldFiles`, `MandatoryScaffoldDirs`, `ScaffoldStatus`, `InspectScaffold`, `MissingScaffoldDocs`, `IsEnforcedScaffoldRepo`, `HasLegacyLogFile`; `ADR-549`), deterministic `DREAM.md`/`TODO.md` projection and validation (`dream_proposals.go`, `todo_log.go`: `ValidateTodoAndDreamFiles`), proposal path normalization and similarity (`proposal_path.go`, `todo_log_sim.go`), and shared `Files:` lease matcher (`lease.go`) without outbound internal dependencies. | R7 |
| M19 | `internal/auto` | Runs the single hourly `fyr auto` timer: supports lockless `fyr auto pause`/`resume` (`G1_PAUSED`), gates quota/AC, skips `dream` at `G9_DAILY_CAP`, deduplicates proposals, syncs clean-`main` `DREAM.md`/`TODO.md` (`chore(fyr): sync DREAM and TODO`, guarded by `.agents/scratch/release.lock` plus legacy `preflight.lock` and `15m` activity) and appends `brain.db` `activity_log` (`ADR-549`), routes workers via `models-policy.json`, piggybacks the opt-outable 24h Rank feed check during catalog refresh (`ADR-007`), stages disk-tree evidence under `.agents/scratch/auto-input/` (`<= 8 KiB` Kickoff for `harness-edit`/`distill`), validates drafts store-free (`fyr auto check-drafts`) with `sim_manifest` `cue`, enforces `eval_gate.go` unloaded-skill tie rejection, `0.85` line-Jaccard duplicate-diff short-circuit, and `apply_verify.go` added-line `eval-overfit` guard, lands eval-gated `skills/` commits, and piggybacks daily fail-closed auto-GC plus fail-open incremental index refresh in `finishSweep` (`ADR-005`, `ADR-030`). | R0, R3, R4, R8, R9, R10 |
| M20 | `internal/gate` | Runs multi-stack `verify` (`go.work`, `--test <cmd>`, stack-agnostic git tree digest), `gate` (with `path:line (<needle-class>)` secret diagnostics, `readGateJudgeDiff` `> 96 KiB` preflight refusal before model resolution, and opt-in 3-sandbox `--judge-panel`), `land`, `close` (`/fyr-release` guard, `DREAM.md` sync with `activity_log` append, and compact-ledger cleanup), `checkpoint` (`save`/`show`/`clear` with GC labeling), `check-intent` (dirty-tree stamp cache and `--base`/`--target` branch judging), and opt-in auto-handoff `spawn` (`spawn.go`, `spawn_guards.go`, `spawn_model.go`) with clean-tree, hop-cap, double-spawn, stall, worker/release, redaction, and explicit model guards (`ADR-004`). | R0, R3, R4, R7, R10 |
| M21 | `internal/models` | Caches live `agy` catalog and quota pools; merges 4-layer model metadata (`models-overrides.json` > curated Antigravity `512K` defaults > 24h-cached `llmleaderboard.com` Rank snapshot > `unknown` fallback) with canonical `class` (`frontier|fast|light|unknown`), zero static `avoid_for` on fast/unknown models, and coding-weighted cold-start priors (`ADR-007`, `ADR-008`); enforces user-owned `models-policy.json` (`policy show|set|reset|check|suggest`, `rank_feed: auto|off`, `--offline`), model-level blocking (`disabled_models`, `allowed_models`, fail-closed `EvaluateModel`, hybrid `role_preferences`), role-only concrete routing (`--tier` deprecated no-op), smooth peer hyper-priors, cross-family/cross-subfamily diversity (including 3-seat `--panel 3` routing), `40%/20%` quota shedding, Empirical-Bayes/UCB scoring, and calibrated context knees (`ADR-006`). | R0, R4, R8, R10 |
| M22 | `internal/isolate`, `internal/isolate/acp`, `internal/isolate/creds`, `internal/isolate/worker` | Confines `eval`, `auto`, and `--judge` workers via Linux Landlock/namespaces and macOS Seatbelt, failing closed when unavailable; stages opt-in `0400` `models-policy.json` (`StageModelsPolicy`), propagates `FYR_EVAL_MODEL`, exports `FYR_NO_AUTO_GC=1`, `FYR_NO_AUTO_INDEX=1`, and `FYR_OFFLINE=1`, labels `PrepareSelf` temp dirs with `.fyr-gc.json`, tears down `/tmp/fyr-isolate-bin-*` in `TestMain`, scans large sandbox SQLite DBs within bounded caps (`creds_sqlite_large.go`), and supports `RunJudgePrint` caller-model diversity and `JSONSchema`. | R4, R6, R8, R10 |
| M23 | `internal/watch` | Inspects active sessions, transcripts, and process tables read-only (`< 25 ms`) for interactive-stdin waits, hangs, and budget limits. | R0, R3, R10 |
| M24 | `internal/webpreview` | Serves foreground-only, in-memory HTTP previews on loopback behind a 128-bit URL token with strict offline CSP. | R0, R3, R4, R10 |
| M25 | `internal/graph` | Renders offline AST, boundary, git co-change, and co-activity repository constellations (HTML `<canvas>`, JSON, DOT, Markdown) with zero SQLite imports (`ADR-030`). | R0, R4, R7, R10 |
| M26 | `internal/state` | Exports and imports SHA-256-verified `archive/zip` offline state bundles with zip-slip/schema guards and opt-in `--include-memory`. | R4, R7, R8, R9 |
| M28 | `internal/conversations` | Runs opt-in two-stage retention (`2d` archive, `14d` delete) and auto-handoff continuation (`ADR-004`) via loopback `ConversationService` (`client.go` with `CreateConversation`, `Creator`, `ErrSandboxBlocked`), readiness gates, `SessionStart` Path A/B trigger (`cmd/fyr/verb_conversations.go`), zero-SQLite `~/.config/fyr/continuation.json` + `no-auto-handoff` sentinels (`continuation_config.go`), and `flock`-locked `~/.config/fyr/continuation/{chains.json,continuation.lock,continuation.log}` lineage store (`continuation_chains.go`). | R0, R3, R4, R6, R7, R10 |
| M29 | `internal/gc` | Provides fail-closed, portable disposable-file labeling (`.fyr-gc.json`, `.agents/scratch/.gc-manifest.json`, `.fyr-keep`), symlink-safe sweeping across project/eval/db/tmp scopes, throttled `SessionStart` and daily `fyr auto` triggers, `~/.config/fyr/gc.json` and `gc/` state, protected config and scratch allowlists (including `models-overrides.json`, `index.lock`, and `index-hook.stamp`), status reporting, and closed-allowlist legacy adoption (`ADR-005`, `ADR-007`, `ADR-030`). | R0, R3, R4, R6, R7, R10 |

</details>

### Surface specifications

Detailed interfaces, schemas, and failure modes live in current `SPEC-*` records (`fyr record get <ID>`).

| Spec ID | Surface | Primary components |
|---|---|---|
| `SPEC-fyr-delivery` | Delivery channels, update paths, release artifacts, and outbound flows | M4, M5, M6, M19 |
| `SPEC-fyr-record` | Trail records, memory validity, provenance, and `.agents/trail.jsonl` sync | M7, M15, M26 |
| `SPEC-fyr-sim` | Self-Improvement Memory (SIM) ledger, retrieval cap, and feedback sync | M7, M10, M11, M19 |
| `SPEC-fyr-pre-hook-coordinator` | `< 250 ms` lifecycle hooks, prompt vetting, read ledger, and worker capsules | M8, M21 |
| `SPEC-fyr-metrics` | Session-shape ingest, diagnostics, daily digests, and reports | M10, M24 |
| `SPEC-fyr-eval` | Behavioural suite format, sandbox isolation, and scoring checks | M13, M22 |
| `SPEC-fyr-graph` | AST/co-activity constellation rendering and loopback web preview | M24, M25 |
| `SPEC-fyr-docs-harness` | Five-track doc split, `fyr check` style rules, and contract projection | M6, M8, M14 |
| `SPEC-fyr-conversations` | Two-stage conversation retention, readiness gates, loopback `ConversationService` client, continuation config/lineage, and `SessionStart` Path A/B | M5, M8, M20, M28 |
| `SPEC-fyr-ast-retrieval` | Pure-Go AST chunking, `fyr ast --symbol`/`--impact`/`--impact-diff`, hybrid `--slice`, virtual boundaries, `git_cochange`, `search.db` `v17`, and `[GREP_GUARD]` | M5, M8, M14 |
| `SPEC-fyr-model-routing-policy` | User-owned `models-policy.json` and `models-overrides.json`, canonical `class`, 4-layer metadata precedence, 24h-cached Rank feed (`rank_feed`, `--offline`), fail-closed `EvaluateModel`, role-only routing, hook parity, diversity/shedding, and `policy suggest` | M5, M8, M10, M21, M22 |
| `SPEC-fyr-gc` | Fail-closed disposable-file labeling, symlink-safe sweeping, `search.db` compaction, zero-daemon triggers, and legacy adoption | M5, M6, M8, M13, M19, M20, M22, M29 |

## Flows

Four primary runtime loops drive installation, session hooks, record storage, and hourly consolidation. Delivery and update procedures across checkout, binary, and zip places are specified once in `SPEC-fyr-delivery` (`fyr record get SPEC-fyr-delivery`).

### Install

`fyr install` resolves the harness source, lints every artifact, and updates `~/.gemini/config/` from a manifest.

```mermaid
sequenceDiagram
  participant Dev as Operator
  participant CLI as M5 cmd/fyr
  participant Inst as M6 installer
  participant Cfg as ~/.gemini/config
  Dev->>CLI: fyr install
  CLI->>Inst: resolve checkout or embedded harness
  Inst->>Inst: rebuild binary when source is a checkout
  Inst->>Inst: lint skills, agents, rules, and hooks
  Inst->>Cfg: write planned files and remove dropped manifest entries
  Inst-->>Dev: written and unchanged counts
```

### Hooks and session turns

Antigravity invokes `fyr` hooks as one-shot processes under a `< 250 ms` fail-open budget with no resident daemon. Hook-path SQLite opens cap `busy_timeout` (`<= 30 ms` RO / `<= 40 ms` RW) and degrade fail-open under `SQLITE_BUSY` (`ADR-030`). When `retention.json` opts in, `SessionStart` spawns one throttled `fyr conversations prune --from-hook` child (Path A) or emits a 1-line notice (Path B). When auto-GC is enabled (default ON), `SessionStart` also spawns at most one throttled (24h), `flock`-locked `fyr gc run --from-hook` child (`ADR-005`). `SessionStart` and write-bearing `Stop` spawn at most one detached `flock`-locked, `30s`-debounced index refresh child (`ADR-030`). Mid-turn hooks emit `[MID_FLIGHT_COMPASS]`, `[INTENT_DRIFT]`, and `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]` alerts, enforce `[CHURN_BREAKER]` and `[LEASE_DRIFT]`, emit read-only once-per-file `[IMPACT]` advisories on writes, and continue `Stop` on drift or advisory `[IMPACT_GAP]`. Pre-compact and context-knee hooks perform a `< 1 ms` fail-open read of `~/.config/fyr/continuation.json` to surface `/fyr-handoff` auto-continuation without network calls (`ADR-004`). For controlled pre-compaction (`ADR-540`), `PreToolUse` and `PreInvocation` sync `CHECKPOINT` generations while `PreInvocation` injects `[FYR_COMPACT_REHYDRATE]`. `PreToolUse` also enforces `[GREP_GUARD]` (`ADR-544`), returning self-answering AST locations or FTS5 hits ahead of broad code greps.

```mermaid
sequenceDiagram
  participant Agy as agy session
  participant Hk as M8 hooks
  participant Brn as M7 brain
  participant Mod as M21 models
  Agy->>Hk: SessionStart or PreInvocation
  Hk->>Brn: load active records, specs, and memory
  Hk-->>Agy: capsule, memory, knee, or advisory coordinator/drift notice
  Agy->>Hk: PreToolUse or PostToolUse
  Hk->>Mod: pick model with quota fallback
  Hk-->>Agy: allow, clamp, capsule, churn/lease breaker, or completed ring
  Agy->>Hk: Stop
  Hk-->>Agy: allow, verify stamp nudge, or intent-drift continuation
```

### Record and search

Sessions persist trail records directly to `brain.db` and export `.agents/trail.jsonl` only when moving data across machines.

```mermaid
sequenceDiagram
  participant Agy as agy session
  participant CLI as M5 cmd/fyr
  participant Brn as M7 brain
  participant Trl as .agents/trail.jsonl
  Agy->>CLI: fyr record add (stdin or --body-file)
  CLI->>Brn: allocate ID and store record in brain.db
  CLI-->>Agy: new record ID
  Agy->>CLI: fyr search query
  CLI-->>Agy: ranked records then ranked files
  opt transfer across machines
    Agy->>CLI: fyr record export or sync
    CLI->>Trl: write or load .agents/trail.jsonl
  end
```

### Dream and auto sweep

The hourly `fyr auto` timer ingests metrics, rates stale conversations in tool-free plan mode, and runs isolated workers when eligible. At the end of a sweep, `finishSweep` piggybacks daily fail-closed auto-GC and fail-open incremental index refresh without adding another OS timer (`ADR-005`, `ADR-030`).

```mermaid
sequenceDiagram
  participant Tmr as OS user timer
  participant Aut as M19 auto
  participant Met as M10 metrics
  participant Drm as M11 dream
  participant Red as M12 redact
  participant Brn as M7 brain
  Tmr->>Aut: fyr auto run (hourly when on)
  Aut->>Met: ingest session shapes
  Aut->>Drm: rate idle workspaces in sliding window
  Drm->>Red: scrub conversations, memory, trail, and digests
  Red-->>Drm: redacted prompt text
  Drm->>Met: store session_ratings
  Drm->>Brn: store global proposal records
```

## Decisions

Architectural decisions, alternatives, and operator approvals live in immutable `ADR-*` records. Recent records cover AST retrieval (`ADR-544`), model routing policy (`ADR-545`), the lean adaptive harness (`ADR-546`), and Clean-Room Git Sovereignty (`ADR-547`). They also cover the `DREAM.md` proposal split (`ADR-548`) and the nine-item mandatory scaffold with `brain.db` `v7` `activity_log` (`ADR-549`). Other recent records cover 3-sandbox judge panels (`ADR-001`, `ADR-002`), Harness² learning discipline (`ADR-003`), native auto-handoff continuation (`ADR-004`), and fail-closed garbage collection (`ADR-005`). Model and dependency updates cover policy blocking (`ADR-006`), Rank metadata (`ADR-007`), canonical `class` (`ADR-008`), hook parity (`ADR-009`), and continuous dependency mapping (`ADR-030`). List them with `fyr record list --kind adr`, and read any entry with `fyr record get <ID>`.

## Cross-cutting

Security, privacy, observability, and cost guardrails apply uniformly across stores, redactors, hooks, and isolated workers.

- **Outbound boundary:** Five flows leave the machine: redacted dream prompts, `fyr eval` runs, `fyr auto` workers, missing-skill queries, and opt-outable 24h-cached read-only `llmleaderboard.com` Rank fetches (zero user or project data; `ADR-007`).
- **Process confinement:** `fyr eval`, `fyr auto`, `--judge`, and `fyr check-intent` run under Linux Landlock/namespaces or macOS Seatbelt. They fail closed if unavailable. `fyr check-intent` scrubs diffs with M12 first.
- **Subprocess hardening:** Child processes reading untrusted input receive an allow-listed environment. `M6` refuses permission keys in frontmatter.
- **Local privacy:** Memory, SIM, metrics, and global records stay in `~/.config/fyr/`. `metrics.db` stores session shape only, never prose or arguments.
- **Observability:** `fyr status` reports drift, build info, auto state, and GC status. `fyr report` and `fyr metrics show` summarize shapes, ratings, and health regressions.
- **Bounded cost:** No cloud service runs. `fyr auto` caps workers at four 30-minute runs daily, 24 eval sessions per gate, and 50%/30% pool quota.

## Deployment

Delivery channels, update rules, and release artifacts have one canonical contract in `SPEC-fyr-delivery` (`fyr record get SPEC-fyr-delivery`) per `.agents/rules/delivery-map.md`.

`README.md` § How it works holds the visual delivery map pinned by `TestHarnessMap`. Canonical build, install, release, and rollback commands live in Git-tracked [`docs/deploy.md`](docs/deploy.md) (`ADR-547`). Agent-only `brain.db` records (`DEPLOY-local`, `DEPLOY-remote`) hold host-specific standing permissions, quirks, and operational notes only.

## Risks

Four operational risks threaten instruction delivery, CLI compatibility, doc accuracy, or credential safety. Each risk has automated detection.

- **Rules block saturation:** Global context and `rules/*.md` share Antigravity's 24,000-byte block. `TestAlwaysOnContextBudget`, `TestRenderedContextFitsAntigravityBlock`, and `TestSkillListingBudget` pin byte ceilings.
- **Antigravity runtime drift:** Paths, tool names, and block limits are measured rather than documented (`PRD.md` § Known limits). Real-home smoke checks and `fyr eval` detect changes.
- **Documentation drift:** Prose can fall behind CLI flags, specs, or trace tables. `fyr check` (G3) and `/fyr-review --docs` catch drift before release.
- **Credential redaction gaps:** New vendor token shapes can bypass existing needles. `internal/redact` grows per token class with `TestRedactShapes` and near-miss cases.

## Trace

Maps every requirement in `PRD.md` to the components that satisfy it. Model routing policy and read-only `policy suggest` (`ADR-545`) trace across `M5`, `M8`, `M10`, `M11`, `M19`, `M20`, `M21`, and `M22`. Lean adaptive hooks, `/fyr-release`, two-speed DoD, and multi-stack `verify` (`ADR-546`) trace across `M1`, `M2`, `M3`, `M5`, `M6`, `M7`, `M8`, `M11`, `M12`, `M13`, `M19`, and `M20`. Clean-Room Git Sovereignty (`ADR-547`) traces under `R7` across Git-tracked `docs/deploy.md`, `M1`, `M2`, `M3`, `M7`, `M14`, and `M15`. Harness² learning discipline (`ADR-003`) traces across `M7`, `M10`, `M13`, `M14`, and `M19`. Native auto-handoff continuation (`ADR-004`) traces across `M5`, `M8`, `M12`, `M20`, and `M28`. Fail-closed disposable-file garbage collection (`ADR-005`) traces across `M5`, `M6`, `M8`, `M13`, `M19`, `M20`, `M22`, and `M29`. Model-level policy blocking and role-only concrete routing (`ADR-006`) trace across `M5`, `M8`, `M11`, `M13`, `M19`, `M20`, `M21`, and `M22`. Canonical `class`, local overrides, 24h-cached Rank metadata, and hook classification parity (`ADR-007`, `ADR-008`, `ADR-009`) trace across `M5`, `M6`, `M8`, `M19`, `M21`, `M22`, and `M29`. Continuous detached dependency mapping, bounded hook SQLite lock waits, and read-only impact advisories (`ADR-030`) trace across `M5`, `M7`, `M8`, `M10`, `M14`, `M19`, `M20`, `M22`, `M25`, and `M29`. The `DREAM.md` proposal projection split (`ADR-548`) traces across `M2`, `M5`, `M7`, `M11`, `M14`, `M15`, `M19`, and `M20`. The nine-item mandatory scaffold (`ROADMAP.md`, `docs/`), `scaffold-docs` check rule, and `brain.db` `v7` `activity_log` (`fyr record log`; `ADR-549`) trace across `M5`, `M7`, `M8`, `M11`, `M14`, `M15`, `M19`, `M20`, and `M26`.

| Requirement | Components |
|---|---|
| R0 | M1, M5, M7, M8, M10, M11, M14, M19, M20, M21, M23, M24, M25, M28, M29 |
| R1 | M1, M3, M6 |
| R2 | M1, M2 |
| R3 | M1, M6, M8, M11, M12, M19, M20, M23, M24, M28, M29 |
| R4 | M5, M6, M7, M8, M10, M19, M20, M21, M22, M24, M25, M26, M28, M29 |
| R5 | M2, M3, M6 |
| R6 | M5, M6, M13, M22, M28, M29 |
| R7 | M1, M2, M3, M7, M14, M15, M20, M25, M26, M28, M29 |
| R8 | M4, M5, M11, M12, M13, M19, M21, M22, M26 |
| R9 | M4, M5, M6, M19, M26 |
| R10 | M5, M6, M19, M20, M21, M22, M23, M24, M25, M28, M29 |
