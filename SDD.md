# SDD — fyr

How the harness parts fit together: session content, the `fyr` binary, local stores, and isolation boundaries.
Status: current · Last updated: 2026-12-31 · Requirements: [PRD.md](PRD.md) · Technical design: [TDD.md](TDD.md)

<!-- Present-tense architecture readable in minutes. Detailed surface contracts live in SPEC-* (`fyr record get <ID>`), and rationale lives in ADR-* (`fyr record list --kind adr`). 24 active M# components across M1–M29 map PRD requirements to TDD sections (ADR-550). -->

## Context

`fyr` is a local-first harness and build controller for the Antigravity CLI (`agy`). It deploys customization files and enforces memory, code intelligence, verification, and bounded self-improvement without daemons.

- **In scope:** Antigravity customization files, `< 250 ms` hooks, local SQLite stores, OS-confined workers, and offline views.
- **Out of scope:** Other CLIs (R1), daemons, commit gates, CI pipelines (R3), and cloud services (R8).
- **Audience split:** Git human docs follow ASD-STE100; agent files stay concise; SQLite stores are agent-only (`SPEC-fyr-docs-harness`).

### Container view (C4 Level 2)

Runtime containers on an operator machine and three external boundaries (`GitHub`, the model provider, and the opt-out Rank feed).

```mermaid
flowchart LR
  dev["Operator"]
  agy["Antigravity CLI (agy)"]
  harness["Installed Harness<br/>~/.gemini/config/"]
  fyrBin["fyr Binary<br/>CLI & Hooks"]
  brainDB[("brain.db<br/>Trail, Memory, SIM")]
  metricsDB[("metrics.db<br/>Shapes & Ratings")]
  searchDB[("search.db<br/>AST & Ledger")]
  gh[("GitHub")]
  llm[("Model Provider")]
  rank[("llmleaderboard.com")]

  dev -->|install, update| fyrBin
  dev -->|sessions| agy
  gh -->|pull, release, zip| fyrBin
  fyrBin -->|deploy| harness
  harness -->|rules, skills, hooks| agy
  agy -->|verbs, hooks| fyrBin
  fyrBin --> brainDB
  fyrBin --> metricsDB
  fyrBin --> searchDB
  fyrBin -.->|dream, eval, auto| llm
  fyrBin -.->|24h RO GET| rank
```

### Architectural invariants

`TestPackageLayeringAndSQLiteConfinement` locks structural boundaries across every Go package.

- **Single dependency:** `modernc.org/sqlite` is the sole third-party dependency in `go.mod`, confined to `internal/sqliteutil` (R4).
- **Zero-outbound leaves:** `.`, `internal/trail`, `internal/redact`, `internal/graph`, `internal/webpreview`, `internal/readledger`, `internal/isolate/acp`, and `internal/isolate/creds` import zero internal packages.
- **Installer isolation:** `internal/harness` imports only root package `.` and never links SQLite (R4).
- **One-way orchestration:** Domain packages never import `internal/auto`, `internal/dream`, or `internal/gate`.
- **Store lifetimes:** `brain.db` and `metrics.db` migrate forward; `search.db` is a rebuildable cache (R4).
- **CLI split (`ADR-537`):** `search`, `hook`, `ast`, and `vet` are distinct top-level verbs.

## Components

Content dirs (`M1`–`M4`) hold files sessions read; the binary (`M5`–`M29`) deploys them and runs local tools. Shared SQLite helpers live in `internal/sqliteutil`. Retired IDs (`M9`, `M16`–`M18`, `M27`) stay unallocated.

### Component view (C4 Level 3)

The binary layers CLI dispatch over stores, runtime intelligence, control gates, OS sandboxes, and offline views.

```mermaid
flowchart TB
  subgraph sgEntry["CLI and Delivery"]
    emb["M1-M4 Embedded Content"]
    inst["M6 internal/harness"]
    cli["M5 cmd/fyr"]
  end
  subgraph sgCore["Stores and Intelligence"]
    brn["M7 brain, M15 trail"]
    srch["M8 search, hooks, vet"]
    met["M10 internal/metrics"]
    mod["M21 internal/models"]
  end
  subgraph sgOps["Control and Automation"]
    ctrl["M14 check, M20 gate, M23 watch, M29 gc"]
    auto["M11 dream, M13 eval, M19 auto, M28 conversations"]
    iso["M12 redact, M22 isolate"]
  end
  subgraph sgAux["Views and Transfer"]
    aux["M24 webpreview, M25 graph, M26 state"]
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
<summary>Component inventory (24 active components across M1–M29)</summary>

| ID | Component | Responsibility | Satisfies |
|---|---|---|---|
| M1 | `context/`, `rules/` | Global context and always-on rules deployed inside Antigravity's rules budget. | R0, R1, R2, R3, R7 |
| M2 | `skills/`, `commands/` | 37 embedded Agent Skills (including unified `/fyr-triage [backlog|dream|all]`, `/fyr-retro`, `/fyr-dream`) and empty `commands/` dir. | R2, R5, R7 |
| M3 | `agents/` | Seven native subagents (`builder`, `reviewer`, `security`, `verifier`, `explorer`, `documentation`, `dreamer`). | R1, R5, R7 |
| M4 | `embed.go` | Embeds `context/`, `skills/`, `agents/`, `commands/`, `rules/`, and `workflows/` in the binary. | R8, R9 |
| M5 | `cmd/fyr` | Dispatches 38 CLI commands with `--json`, help text, real-home guards, updates, and hook wiring. | R0, R4, R6, R8, R9, R10 |
| M6 | `internal/harness` | Lints, renders, and installs files, `hooks.json`, and workflows; handles drift, uninstall, adopt, releases. | R1, R3, R4, R5, R6, R9, R10 |
| M7 | `internal/brain`, `internal/sim` | Stores trails, `activity_log` (`v7`), memory, SIM ledger, `.agents/trail.jsonl` sync, `DREAM.md` projection, `resume`. | R0, R4, R7 |
| M8 | `internal/search`, `internal/cochange`, `internal/readledger`, `internal/vet`, `internal/symgraph`, `internal/hooks/...` | AST FTS5 chunks, boundaries, git co-change (`search.db` `v17`), `fyr ast`, read ledger, vet, `< 250 ms` hooks. | R0, R3, R4 |
| M10 | `internal/metrics/...` | Ingests shape-only telemetry (`metrics.db` `v17`); builds digests, policy evidence, and reports. | R0, R4 |
| M11 | `internal/dream` | Sweeps idle workspaces, redacts inputs, syncs `DREAM.md`/`TODO.md` + `activity_log`, runs plan-mode ratings. | R0, R3, R8 |
| M12 | `internal/redact` | Scrubs credentials and private keys before outbound prompts with surgical non-secret exemptions. | R3, R8 |
| M13 | `internal/eval` | Runs `GUIDE-eval.md` rows in M22 sandboxes with skill-load checks, token totals, and sandbox cleanup. | R6, R8 |
| M14 | `internal/check` | Checks docs, flags, anchors, citations, route drift, specs, traces, STE style, scaffolds, `eval-overfit`, `git-check`. | R0, R7 |
| M15 | `internal/trail` | Clean-env git reads, intent stamps, compact ledgers, nine-item scaffolds, `80`-rune short-row `DREAM.md`/`TODO.md` helpers (`ADR-552`), leases. | R7 |
| M19 | `internal/auto` | Hourly `fyr auto` timer with quota/pause gates, disk-tree staging, eval-gated `skills/` landing, GC/index piggybacks. | R0, R3, R4, R8, R9, R10 |
| M20 | `internal/gate` | Multi-stack `verify`, lease/judge `gate` (1 or 3 sandboxes), `land`, `close`, `checkpoint`, `check-intent`, `spawn`. | R0, R3, R4, R7, R10 |
| M21 | `internal/models` | Caches `agy` catalog, quotas, 4-layer metadata (`overrides`, defaults, 24h Rank, `unknown`), policy routing, knees. | R0, R4, R8, R10 |
| M22 | `internal/isolate/...` | Fail-closed Landlock/namespaces and Seatbelt sandboxes with bounded credential scans and env isolation. | R4, R6, R8, R10 |
| M23 | `internal/watch` | Read-only (`< 25 ms`) inspector for interactive-stdin waits, hangs, and subagent budgets. | R0, R3, R10 |
| M24 | `internal/webpreview` | Foreground loopback HTTP preview behind a 128-bit URL token with strict offline CSP. | R0, R3, R4, R10 |
| M25 | `internal/graph` | Renders offline AST, boundary, co-change, and co-activity constellations without SQLite. | R0, R4, R7, R10 |
| M26 | `internal/state` | Exports and imports SHA-256-verified `.zip` state bundles with schema guards and `--include-memory`. | R4, R7, R8, R9 |
| M28 | `internal/conversations` | Opt-in retention and auto-handoff continuation via loopback `ConversationService` and `flock` stores. | R0, R3, R4, R6, R7, R10 |
| M29 | `internal/gc` | Fail-closed disposable-file labeling, symlink-safe sweeping, protected allowlists, and legacy adoption. | R0, R3, R4, R6, R7, R10 |

</details>

### Surface specifications

Detailed interfaces, schemas, and failure modes live in current `SPEC-*` records (`fyr record get <ID>`).

| Spec ID | Surface | Components |
|---|---|---|
| `SPEC-fyr-delivery` | Delivery channels, updates, releases, outbound flows | M4, M5, M6, M19 |
| `SPEC-fyr-record` | Trail records, memory validity, provenance, `trail.jsonl` | M7, M15, M26 |
| `SPEC-fyr-sim` | SIM ledger, retrieval cap, feedback sync | M7, M10, M11, M19 |
| `SPEC-fyr-pre-hook-coordinator` | `< 250 ms` hooks, vetter, read ledger, capsules | M8, M21 |
| `SPEC-fyr-metrics` | Session-shape ingest, digests, reports | M10, M24 |
| `SPEC-fyr-eval` | Eval suite format, isolation, scoring | M13, M22 |
| `SPEC-fyr-graph` | AST/co-activity constellation, loopback preview | M24, M25 |
| `SPEC-fyr-docs-harness` | Five-track docs, `fyr check` rules, contract projection | M6, M8, M14 |
| `SPEC-fyr-conversations` | Retention, readiness, loopback client, continuation | M5, M8, M20, M28 |
| `SPEC-fyr-ast-retrieval` | Pure-Go AST, `--symbol`/`--impact`/`--slice`, `search.db` `v17` | M5, M8, M14 |
| `SPEC-fyr-model-routing-policy` | Policy/overrides, canonical `class`, Rank feed, routing | M5, M8, M10, M21, M22 |
| `SPEC-fyr-gc` | Disposable-file labels, sweeping, compaction, adoption | M5, M6, M8, M13, M19, M20, M22, M29 |

## Flows

Four runtime loops drive installation, session hooks, record storage, and hourly consolidation. Delivery across checkout, binary, and zip places lives in `SPEC-fyr-delivery`.

### Install

`fyr install` resolves the harness source, lints artifacts, and updates `~/.gemini/config/` from a manifest.

```mermaid
sequenceDiagram
  participant Dev as Operator
  participant CLI as M5 cmd/fyr
  participant Inst as M6 installer
  participant Cfg as ~/.gemini/config
  Dev->>CLI: fyr install
  CLI->>Inst: resolve source, rebuild if checkout, lint
  Inst->>Cfg: write files and prune orphans
  Inst-->>Dev: written and unchanged counts
```

### Hooks and session turns

Antigravity runs `fyr` hooks one-shot under a `< 250 ms` fail-open budget with capped SQLite lock waits (`<= 15 ms` Antigravity RO / `<= 30 ms` RO / `<= 40 ms` RW). `SessionStart` spawns throttled detached retention, auto-GC, and index children; turn hooks handle recall, rehydration, clamping, `[GREP_GUARD]`, `[IMPACT]`, policy routing, and drift/stamp checks (`SPEC-fyr-pre-hook-coordinator`).

```mermaid
sequenceDiagram
  participant Agy as agy session
  participant Hk as M8 hooks
  participant Brn as M7 brain
  participant Mod as M21 models
  Agy->>Hk: SessionStart / PreInvocation
  Hk->>Brn: load records, specs, memory
  Hk-->>Agy: capsule, memory, knee, advisory
  Agy->>Hk: PreToolUse / PostToolUse
  Hk->>Mod: policy model check
  Hk-->>Agy: allow, clamp, guard, or completed
  Agy->>Hk: Stop
  Hk-->>Agy: allow, verify nudge, or drift
```

### Record and search

Sessions write trail records to `brain.db` and export `.agents/trail.jsonl` only for cross-machine transfer.

```mermaid
sequenceDiagram
  participant Agy as agy session
  participant CLI as M5 cmd/fyr
  participant Brn as M7 brain
  participant Trl as .agents/trail.jsonl
  Agy->>CLI: fyr record add
  CLI->>Brn: allocate ID and store in brain.db
  Agy->>CLI: fyr search query
  CLI-->>Agy: ranked records then files
  opt cross-machine transfer
    Agy->>CLI: fyr record export / sync
    CLI->>Trl: write or load .agents/trail.jsonl
  end
```

### Dream and auto sweep

Hourly `fyr auto` ingests metrics, rates idle sessions in tool-free plan mode, and runs isolated workers when eligible. At sweep end, `finishSweep` piggybacks daily auto-GC and incremental index refresh (`ADR-005`, `ADR-030`). Queued proposals project into `DREAM.md` as `<= 80`-rune short rows (`MaxProposalSummaryRunes = 80`, backticked IDs; `ADR-552`) matching `TODO.md` and `ROADMAP.md`. Operators triage queues through `/fyr-triage [backlog|dream|all]`. Approved rule, skill, procedure, or memory items hand off to `/fyr-retro` pre-triaged apply (`Triage Dream —`, `ADR-070`), while `/fyr-retro` keeps `dreamer`. Code or bug proposals route to Agent Briefs or `/fyr-swarm`; `/fyr-dream` remains the internal memory engine.

```mermaid
sequenceDiagram
  participant Tmr as OS timer
  participant Aut as M19 auto
  participant Met as M10 metrics
  participant Drm as M11 dream
  participant Red as M12 redact
  participant Brn as M7 brain
  Tmr->>Aut: fyr auto run
  Aut->>Met: ingest shapes
  Aut->>Drm: rate idle sessions
  Drm->>Red: scrub inputs
  Red-->>Drm: redacted text
  Drm->>Met: store ratings
  Drm->>Brn: store proposals
```

## Decisions

Architectural decisions live in immutable `ADR-*` records covering AST retrieval, policy routing, lean hooks, clean-room docs, scaffolds, GC, and size ratchets (`ADR-550`). Recent ADRs also cover wave staging (`ADR-551`) and the unified `/fyr-triage` front door plus short-row Track 3 queues (`ADR-552`). Run `fyr record list --kind adr` and `fyr record get <ID>`.

## Cross-cutting

- **Outbound boundary:** Five flows leave the machine: dream prompts, `fyr eval`, `fyr auto` workers, missing-skill queries, and opt-out 24h Rank GETs (`ADR-007`).
- **Process confinement:** `eval`, `auto`, `--judge`, and `check-intent` run under Landlock/namespaces or Seatbelt and fail closed.
- **Subprocess hardening:** Untrusted child runs use allow-listed env vars; `M6` refuses permission keys in frontmatter.
- **Local privacy:** Memory, SIM, metrics, and global records stay in `~/.config/fyr/`; `metrics.db` stores shape only.
- **Observability:** `fyr status` checks drift, auto, and GC; `fyr report` and `fyr metrics show` summarize telemetry.
- **Bounded cost:** No cloud service runs; `fyr auto` caps workers at four 30m runs/day, 24 evals/gate, and 50%/30% quota.

## Deployment

Delivery channels, updates, and releases share one contract in `SPEC-fyr-delivery` (`.agents/rules/delivery-map.md`). `README.md` § How it works holds the map pinned by `TestHarnessMap`. Canonical build, install, release, and rollback commands live in [`docs/deploy.md`](docs/deploy.md) (`ADR-547`); host-only notes live in `DEPLOY-local` and `DEPLOY-remote`.

## Risks

- **Rules block saturation:** Context and `rules/*.md` share Antigravity's 24,000-byte block; size tests pin ceilings.
- **Antigravity runtime drift:** Paths and limits are measured (`PRD.md` § Known limits); smoke checks and `fyr eval` catch changes.
- **Documentation drift:** `fyr check` (G3), `TestRootDocsSizeRatchet`, and `/fyr-review --docs` catch doc and trace drift.
- **Redaction gaps:** New token shapes can evade needles; `internal/redact` pairs each class with `TestRedactShapes`.

## Trace

Maps every requirement in `PRD.md` to the components that satisfy it (`ADR-550`).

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
