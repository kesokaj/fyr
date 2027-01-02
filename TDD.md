# TDD — fyr

Maps each component in [SDD.md](SDD.md) to its technical contract, data stores, and verification tests.
Status: current · Last updated: 2027-01-02 · Requirements: [PRD.md](PRD.md) · Design: [SDD.md](SDD.md) · CLI: [docs/cli-reference.md](docs/cli-reference.md) · Terms: [docs/glossary.md](docs/glossary.md)

```mermaid
flowchart LR
    prd["PRD.md\nR0-R10"] --> sdd["SDD.md\nM1-M29"]
    sdd --> tdd["TDD.md\nT1-T29"]
    tdd --> verify["fyr verify\ngofmt, vet, test"]
    tdd --> check["fyr check\nDocs & Trace"]
    tdd --> eval["fyr eval\nSandboxed Rows"]
```

## T1 — Global context and rules

Renders global context and rules into `~/.gemini/config/rules/` inside fixed byte budgets.

Implements: M1 · Spec: none (size pins below and ADR-035)

- **Interfaces:** `fyr render` merges `context/AGENTS.md` and `context/dev-setup.md` into `~/.gemini/config/rules/AGENTS.md` ending with `GANNET`. `rules/*.md` deploys with allowlisted frontmatter.
- **Pins & errors (`internal/harness/size_test.go`):** Always-on `<= 9,000 B`; rendered context + rules `<= 13,000 B`; repo `AGENTS.md <= 4,500 B` (G2); combined `<= 15,000 B`. Overruns or bad keys fail test and lint.

## T2 — Skills and commands

Packages `37` embedded `skills/<name>/SKILL.md` workflows and keeps `commands/` empty by design.

Implements: M2 · Spec: none (Agent Skills standard; provenance in `skills/VENDORED.md`)

- **Interfaces & lint:** Each skill ships `SKILL.md` plus `references/*.md`. `TestSkillListingBudget` (`internal/harness/size_test.go`) caps listings at `19,500 B`, and `LintSkillFrontmatter` enforces `<= 140`-char descriptions and forbids permission keys.
- **Queue front door (`ADR-552`):** `/fyr-triage [backlog|dream|all]` routes backlog items, `DREAM.md` proposals, and internal `/fyr-dream` Steps 1–4 `MEMORY-*` checks. Approved rule, skill, procedure, or memory items enter `/fyr-retro` pre-triaged apply (`Triage Dream —`, `ADR-070`). Code or bug proposals route to Agent Briefs or `/fyr-swarm`. `/fyr-retro` stays directly callable and owns `dreamer` exclusively; `/fyr-dream` stays the internal memory engine.

## T3 — Subagents

Ships seven Antigravity-native subagents verbatim and validates every declared tool name.

Implements: M3 · Spec: none (`agent.md` format; ADR-056, ADR-062, ADR-532)

- **Contracts & errors:** `agents/<name>/agent.md` defines `builder`, `documentation`, `dreamer`, `explorer`, `reviewer`, `security`, and `verifier`. `builder` follows AST-first guidance (`TestBuilderAndRulesASTGuidance` in `internal/harness/ast_guidance_test.go`); empty or missing `tools:` (`tools: []`) and unknown tools outside `knownTools` fail install and `fyr check`.

## T4 — The embedded harness

Embeds the six harness content directories into the root package for standalone release binaries.

Implements: M4 · Spec: `SPEC-fyr-delivery`

- **Contract:** `embed.go` embeds `context/`, `skills/`, `agents/`, `commands/`, `rules/`, and `workflows/`. Release binaries refuse `--repo`; tracked/embedded mismatches fail `go test .`.

## T5 — The CLI

Exposes `38` CLI commands (`37` action verbs plus `help`) and global flags in `cmd/fyr`. See [docs/cli-reference.md](docs/cli-reference.md).

Implements: M5 · Spec: `SPEC-fyr-delivery` · Guide: [Delivery & Customization](features/delivery-and-customization.md)

- **Dispatch & guards:** Global flags (`--home`, `--repo`, `-C`/`--dir`, `--help`) work before or after verbs (`cmd/fyr/run_dispatch.go`). Builds outside `~/.local/bin/fyr` require `--home` (`cmd/fyr/realhome_guard.go`, ADR-505).
- **Wiring & exits:** Action verbs support `--json` outside write/transfer subcommands. Usage exits `2`; refusals/failures exit `1`; `fyr continue spawn` adds `3` (manual fallback) and `4` (guard refusal).

## T6 — The installer

Computes atomic install plans, lints customizations, and tracks `~/.config/fyr/state.json`.

Implements: M6 · Spec: `SPEC-fyr-delivery` · Rules: `AGENTS.md` § Rules for working here

- **Install & build:** `internal/harness/plan.go` installs `rules/`, `skills/`, `agents/`, `workflows/`, `hooks.json`, and `~/.local/bin/fyr`, pruning orphans. Checkouts rebuild via `CGO_ENABLED=0 go build`; release binaries copy themselves.
- **Lint & updates:** Rejects flat `agents/*.md`, oversize descriptions, invalid names, and permission keys. Release updates check HTTPS `SHA256SUMS`; checkout updates refuse dirty trees.

## T7 — The brain store

Stores project trails, `activity_log`, global queues, memory, and SIM in `~/.config/fyr/brain.db` (`v7`).

Implements: M7 · Spec: `SPEC-fyr-record`, `SPEC-fyr-graph`, `SPEC-fyr-sim` · Guide: [Brain Store, Trail & Memory](features/brain-and-memory.md)

- **Trail, `DREAM.md` & `activity_log`:** `fyr record` serves CRUD, `log`, `export`, `sync`, `sync-todo`, and `import`. `SyncRepoTodoAndLog` projects `<= 20` short-row proposals (`ADR-548`, `ADR-552`) into `DREAM.md` and appends `v7` `activity_log` rows (`ADR-549`).
- **Memory, SIM & RO loaders:** `fyr memory` scores cards `0.00–1.00` while protecting `operator` cards. `internal/sim` isolates `sim_*` (`v6`) from `resume` and exports; hook RO loaders cap `busy_timeout <= 30 ms`.

## T8 — Search

Maintains derived FTS5 and pure-Go AST indexes (`search.db` `v17`) for queries, impact analysis, vetting, and `< 250 ms` hooks.

Implements: M8 · Spec: `SPEC-fyr-ast-retrieval`, `SPEC-fyr-pre-hook-coordinator`, `SPEC-fyr-graph`, `SPEC-fyr-docs-harness` · Guide: [CLI Hooks, Prompt Vetting & AST Graph](features/hooks-and-ast-graph.md)

- **AST, boundaries & co-change:** `fyr search` ranks records above files; `fyr ast` serves `--slice`, `--contracts`, `--skeleton`, `--symbol`, `--path`, `--affected`, `--impact`, `--impact-diff`, and `--map`. `internal/symgraph` and stdlib `internal/cochange` extract multi-language spans, route/env/SQL/doc refs, and incremental `git_cochange`.
- **Vetter, hooks & ledger:** `internal/vet` classifies 9 intents (explicit `/fyr-release`, advisory `>= 3`-slice hints; `ADR-546`). `internal/hooks` runs five events under `< 250 ms` fail-open deadlines (`<= 15 ms` Antigravity RO / `<= 30 ms` RO / `<= 40 ms` RW), detached GC/retention/index spawns, policy checks, `[IMPACT]`/`[IMPACT_GAP]`, and `Stop` drift/stamp gates.
- **Read ledger & compaction:** `internal/readledger` clamps unranged `>= 600` lines / `32 KiB` (binary-exempt; bounded `<= 800`-line spilled/scratch reads allowed), advises on `<= 250` lines / `12 KiB`, and enforces `[GREP_GUARD]` (`ADR-544`; chained identical-retry pass and `grep`/`git grep` `-F` fixed-string Rule 2 pass). `CompactDB` runs `auto_vacuum=INCREMENTAL` and WAL truncation (`ADR-005`, `ADR-030`).

## T9 — Retired (merged into T7 internal/brain)

Project and `--global` memory moved into [T7 — The brain store](#t7--the-brain-store) (`internal/brain/memory.go`). Both share `brain.db` and `SPEC-fyr-record`.

## T10 — Metrics

Stores shape-only session, trial, vet, rating, verdict, digest, and orchestration telemetry in `~/.config/fyr/metrics.db` (`v17`).

Implements: M10 · Spec: `SPEC-fyr-metrics`, `SPEC-fyr-graph`, `SPEC-fyr-sim` · Guide: [Metrics & Reports](features/metrics-and-reports.md)

- **Ingest & privacy:** Records session shapes, salted read hashes, compactions, trial tokens/skill loads, and dependency-impact events. Never stores prompts, arguments, or tool output.
- **Reports, evidence & storage:** Renders HTML, `--md`, `--json`, `--web`, digests, AST/search/grep leverage, SIM attribution, and stratified `policy suggest` evidence. Excludes scratch/sandbox rows from global `F.judge_failed`, suppresses recent (`<= 30d`) operator-rejected structural proposals in `DailyDigest` until `> 25%` worsening, and supports bounded `<= 30 ms` RO opens.

## T11 — The dreamer

Discovers Antigravity workspaces, redacts stale conversations, rates sessions, and queues global proposals in tool-free plan mode.

Implements: M11 · Spec: `SPEC-fyr-sim` · Guide: [Dream Consolidation & Auto Mode](features/dream-and-auto.md)

- **Discovery & execution:** Unions local stores while dropping system roots, `~/Desktop`, `~/Downloads`, `~/.gemini/*/brain/<uuid>`, worktrees, and sandboxes. Redacts inputs via M12 before policy-routed `agy --mode plan`, syncs clean-`main` `DREAM.md`/`TODO.md` (skipping `release.lock` or `15m` activity), and appends `activity_log`.
- **Errors:** Ingest errors do not abort runs; any model tool call aborts without writing proposals.

## T12 — The redactor

Scrubs credentials, secret lines, and PEM blocks from plain text and JSONL using stdlib-only patterns.

Implements: M12 · Spec: none (internal; needles pinned by `internal/redact/needles_test.go`)

- **Contract & safety:** Provides text/JSONL redaction and `FirstNeedle` class lookup with zero deps. Over-redaction beats leakage; every needle has a `TestRedactShapes` near-miss, orphan PEM lookback scans `<= 128` lines, and exemptions stay surgical.

## T13 — Eval

Runs behavioural evaluation rows in OS-isolated sandboxes, grades checks, and records trial telemetry.

Implements: M13 · Spec: `SPEC-fyr-eval`, `SPEC-fyr-sim` · Guide: [Behavioural Evaluation & OS Isolation](features/eval-and-isolation.md)

- **Suite & isolation:** Reads `GUIDE-eval.md` at `HEAD`, `GUIDE-eval`, or `--suite-file`, supporting multi-turn rows, `--acp`, `--model`, `--runs`, `--parallel`, and `--expect-skill`. Runs in M22 sandboxes with `BrainWatch`, writes one `testing` record plus trial metrics, and cleans passing sandboxes (`--keep-sandboxes` opts out).
- **Queue eval rows (`ADR-552`):** `triage-dream` covers `/fyr-triage dream` alongside existing `triage`, `dream`, `retro`, and `dreamer` rows. `TestSuiteHarness` and `TestSuiteChecks` verify `internal/eval` fixture outcomes, and `internal/auto/quota_eval_gates_test.go` verifies `internal/auto` eval-plan mapping.
- **Errors:** Missing/real/in-repo `--home`, invalid `--model`, or invalid `--expect-skill` slugs exit `2`. Imports no SQLite.

## T14 — Drift check

Runs read-only drift, dual-track docs style, spec, requirement, trace, and post-dispatch git checks.

Implements: M14 · Spec: `SPEC-fyr-docs-harness` · Guide: [Workflows & Build Control](features/workflows-and-build-control.md)

- **Checks (`fyr check`):** Validates flags, paths, anchors, `±2`-line symbol citations, budgets, frontmatter, `SPEC-*` contracts, and `R -> M -> T` traces. Enforces Track 1 style, `DESIGN.md` refs, `eval-overfit`, presence-gated `route-drift`, nine-item `scaffold-docs`, `todo-sync`, and clean-room deploy notes.
- **Bug trail (`bug-trail`, `internal/check/bug_trail.go`):** Requires graduated bugs to include `Fix` and `Prevention`/`Graduation` sections and cite existing Go `Test*` symbols.
- **Exits & deps:** `fyr check` exits `1` on findings; `fyr git-check` exits `2` outside git. Reads trails without SQLite.

## T15 — Trail git reads

Centralizes clean-environment git calls, intent stamps, lease matching, and scaffold markers.

Implements: M15 · Spec: none (internal leaf shared by M7–M8, M10–M11, and M14)

- **Contract:** `trail.Command` strips `GIT_*` for safe repo reads. Provides symlink-safe `IntentStamp` and `0600` `CompactLedger` IO, nine-item `scaffold.go` checks, `Files:` leases, and `DREAM.md`/`TODO.md` projection validation with zero internal imports.
- **Short-row projection (`ADR-552`):** Clamps `DREAM.md` display summaries to `MaxProposalSummaryRunes = 80` on UTF-8 word boundaries with verbatim backticked IDs. Full titles stay in `brain.db`, and `- [ ]` checkboxes stay strictly in `TODO.md` `## Now`. Queue rows in `TODO.md` `## Backlog`, `ROADMAP.md` `## Planned`, and `DREAM.md` `## Auto / Proposals` use ``- YYYY-MM-DD · [<tag>] <summary <= 80 runes> (`<ID>`)``.

## T19 — Auto

Manages the `on | off` switch, hourly OS timer, machine gates, isolated workers, and `k=3` harness eval gate.

Implements: M19 · Spec: `SPEC-fyr-sim` · Guide: [Dream Consolidation & Auto Mode](features/dream-and-auto.md)

- **Config & gates (`G1`–`G9`):** `auto.json` (`0600`) tracks `enabled`, idle threshold, and lockless `paused_until`. Enforces switch, lock, AC power, clean tree, `< 4`/day cap (`G9_DAILY_CAP` skips dream), `4h` cooldown, and `50%/30%` quota pools.
- **Workers, eval & piggybacks:** Runs `DraftsOnly` and M22-isolated `distill`/`harness-edit` workers (`30m`, disk-tree `.agents/scratch/auto-input/`). Enforces `skills/` rubric, store-free `check-drafts`, `eval-overfit`, `k=3` eval gate (`<= 24` sessions), and 24h Rank, daily GC, and index piggybacks.

## T20 — Deterministic gates

Implements verification stamps, compact checkpoints, lease checks, diff judging, squash landing, and handoff closing.

Implements: M20 · Spec: `SPEC-fyr-delivery`

- **Verify, gate & close:** `gate.Verify` handles `go.mod`, `go.work`, safe `--test`, `--if-fresh` fresh-stamp skip, concurrent vet/`-race` with automatic `-p`/`-parallel` concurrency caps (`FYR_VERIFY_TEST_P` override), and tree digests. `gate.Land` and `gate.LandWave` (`fyr land --wave-file`) reuse persistent `.agents/scratch/land-wt` for cache hits, multi-stack wave staging, single full verify, and cumulative-prefix bisect. `gate.Gate` checks leases, secrets, trailers, and `--judge`/`--judge-panel` (refusing `> 96 KiB` diffs at preflight); `close` checks `/fyr-release`, syncs `DREAM.md`/`activity_log`, and refreshes index.
- **Checkpoints, intent & spawn:** Manages `0600` compact ledgers, `check-intent` stamps, and guarded `fyr continue spawn` (`ADR-004`). Maps `ErrRefused` (`2`), `ErrFailed` (`1`), and `SpawnError` (`2`/`3`/`4`) without SQLite.

## T21 — Models catalog and quota picker

Maintains `models.json`, user-owned `models-policy.json` and `models-overrides.json`, cached Rank snapshots, quotas, and policy routing.

Implements: M21 · Spec: `SPEC-fyr-model-routing-policy` · Guide: [Workflows & Build Control](features/workflows-and-build-control.md)

- **Catalog & Rank feed:** Probes `agy models` and `changelog` offline; merges canonical `class` across `models-overrides.json` > curated defaults > 24h ETag Rank snapshot (`llmleaderboard.com`, off via `--offline`/`FYR_OFFLINE=1`/`rank_feed: "off"`, never in hooks/`--pick`) > `unknown` (`ADR-007`, `ADR-008`).
- **Policy & deps:** Enforces `EvaluateModel`, globs, diversity, `40%/20%` shedding, `role_preferences`, Empirical-Bayes/UCB ranking, `policy suggest`, `--panel 3`, and `60%` knees. Imports only `internal/harness` and `internal/trail`.

## T22 — OS-native isolation (`internal/isolate`)

Confines evals, judges, and autonomous workers via Linux Landlock/namespaces and macOS Seatbelt.

Implements: M22 · Spec: `SPEC-fyr-eval`, `SPEC-fyr-model-routing-policy` · Guides: [Eval & Isolation](features/eval-and-isolation.md), [Dream & Auto](features/dream-and-auto.md)

- **Confinement & runners:** Uses Landlock v3–v5 with user/mount/PID/net namespaces or macOS `sandbox-exec`, failing closed. Splits `acp`, `creds` (`256 MiB` bounded scan), and `worker`; exports `FYR_NO_AUTO_GC=1`, `FYR_NO_AUTO_INDEX=1`, and `FYR_OFFLINE=1`; zero SQLite.

## T23 — Out-of-band hang inspector (`internal/watch`)

Detects stalled sessions, interactive prompts, and near-limit subagents in `< 25 ms` without an LLM.

Implements: M23 · Spec: none (CLI contract in `fyr help watch`; ADR-526, ADR-534)

- **Contract:** Reads `search.db` read-only (`OpenCopy` fallback) and inspects `/proc` or `ps`. Emits `INTERACTIVE_WAIT`, `STUCK_NO_PROGRESS`, and `BUDGET_NEAR_LIMIT` (`>= 80%`); bad `--conv` exits `2`, findings exit `1`.

## T24 — Foreground in-memory web preview

Serves pre-rendered HTML, JSON, DOT, and Markdown assets over loopback HTTP behind a random token.

Implements: M24 · Spec: `SPEC-fyr-graph`, `SPEC-fyr-metrics` · Decision: ADR-528

- **Contract:** Binds `127.0.0.1:0` (`tcp4` for IPv4), checks a 128-bit `/<token>/...` path in constant time, allows `GET`/`HEAD` only, blocks traversal, and sends offline CSP with stdlib only.

## T25 — Repository AST and telemetry constellation

Builds stdlib-only AST and telemetry graphs rendered as offline HTML, JSON, DOT, or Markdown.

Implements: M25 · Spec: `SPEC-fyr-graph` · Decision: ADR-528

- **Contract:** Renders HTML, JSON, DOT, and Markdown (boundaries and git co-change; `ADR-030`) via `0600` `O_NOFOLLOW` writes. Embedded JS stays `<= 400` LOC/file with escaped JSON and zero SQLite.

## T26 — Offline portable state bundles (`internal/state`)

Exports and imports SHA-256-verified `.zip` bundles of project trails and sanitized telemetry.

Implements: M26 · Spec: `SPEC-fyr-delivery`, `SPEC-fyr-sim` · Decisions: ADR-531, ADR-533, ADR-534

- **Contract:** Uses stdlib `archive/zip` with atomic `0600` writes and opt-in `--include-memory`. Pre-DB checks reject symlinks, traversal, duplicates, `> 4 MiB` manifests, bad SHA-256, and future schemas (`brain > 7`, `metrics > 17`).

## T28 — Automatic conversation retention (`internal/conversations`)

Archives and deletes stale Antigravity conversations in two stages through loopback `ConversationService`.

Implements: M28 · Spec: `SPEC-fyr-conversations` · Decision: ADR-538 · Guide: [Dream Consolidation & Auto Mode](features/dream-and-auto.md)

- **Contract:** `retention.json` (`2d`/`14d`) and `flock` `retention/` survive `uninstall`, protecting active, pinned, starred, `keep`, and latest project conversations. Loopback-only HTTP client (`127.0.0.1`/`[::1]`/`localhost`, zero SQLite) and `continuation.json`/`continuation/` back auto-handoff (`ADR-004`).

## T29 — Disposable-file garbage collection (`internal/gc`)

Sweeps explicitly labeled expired scratch, eval, SQLite, and temp artifacts without deleting unlabeled files.

Implements: M29 · Spec: `SPEC-fyr-gc` · Decision: ADR-005 (CLI contract in `fyr help gc`)

- **Contract:** `.fyr-gc.json` markers (including worker `sandbox/` dirs) and `.agents/scratch/.gc-manifest.json` declare TTLs; `.fyr-keep` and protected allowlists override sweeps. `os.OpenRoot`/`Lstat` checks, depth cap `64`, mtime grace, PID/lock checks, and closed-allowlist `adopt` stay SQLite-free.

## Data model

Maps every persistent store, cache, report artifact, and transfer bundle to its governing specification.

<details>
<summary>Persistent stores, caches, reports, and transfer bundles (34 entries)</summary>

| Store | Kind | Holds | Reference |
|---|---|---|---|
| `DREAM.md` | Projection | Deterministic short-row global proposals (`<= 20` rows, `<= 80` runes) | `PRD.md` R7, `ADR-548`, `ADR-552` |
| `TODO.md` | Contract | Active-work index (`Now` checkboxes, `Next`, short-row `Backlog`) | `PRD.md` R7, `ADR-549`, `ADR-552` |
| `ROADMAP.md` | Contract | Short-row planned future features not yet started | `PRD.md` R7, `ADR-549`, `ADR-552` |
| `docs/` | Human docs | Timeless guides and deploy runbooks (`docs/README.md`, `docs/deploy.md`) | `PRD.md` R7, `ADR-549` |
| `~/.config/fyr/brain.db` | Store | Trail, `activity_log`, memory, global queues, SIM (`v7`) | `SPEC-fyr-record`, `SPEC-fyr-sim` |
| `.agents/trail.jsonl` | Export | Project trail NDJSON snapshot (`export` / `sync`) | `SPEC-fyr-record` |
| `~/.config/fyr/metrics.db` | Store | Shape-only sessions, trials, vets, ratings, verdicts, digests (`v17`) | `SPEC-fyr-metrics` |
| `.agents/scratch/search.db`, `~/.config/fyr/search.db` | Cache | AST FTS5, symbols, boundaries, `git_cochange`, read ledger (`v17`) | `SPEC-fyr-ast-retrieval` |
| `.agents/scratch/index.lock`, `index-hook.stamp` | Cache | `flock` lock and `30s` debounce stamp for hook index refreshes | `ADR-030` |
| `.agents/scratch/verify.stamp` | Cache | Tree-hash stamp (`0600`) written by `fyr verify` | `SPEC-fyr-delivery` |
| `.agents/scratch/intent-check.stamp` | Cache | Dirty-mode intent verdict stamp (`0600`, `<= 16 KiB`) | `SPEC-fyr-pre-hook-coordinator` |
| `.agents/scratch/compact-ledger-<convID>.md` | Cache | Redacted `0600` compact-recovery ledger (`<= 2048 B`) | `SPEC-fyr-pre-hook-coordinator` |
| `.agents/scratch/auto-input/` | Cache | Redacted disk-tree evidence for `harness-edit`/`distill` | `ADR-003` |
| `.agents/scratch/release.lock` | Cache | Lock (`2h` TTL; `preflight.lock` dual-read) pausing git sync during release | `PRD.md` R3, `ADR-549` |
| `~/.config/fyr/reports/YYYY-MM-DD-daily-metrics.html` | Report | Write-once daily HTML usage report (`0600`, `O_EXCL`) | `SPEC-fyr-metrics` |
| `~/.config/fyr/reports/latest-daily-digest.json` | Report | Latest fail-open `DailyDigest` JSON (`0600`, `<= 64 KiB`) | `SPEC-fyr-metrics` |
| `.agents/scratch/graph.html` | Report | Offline HTML AST constellation (`0600`) | `SPEC-fyr-graph` |
| `~/.config/fyr/state.json` | State | Installed file manifest for `install` and `uninstall` | `SPEC-fyr-delivery` |
| `~/.config/fyr/auto.json` | State | `fyr auto` switch, idle threshold, and `paused_until` | `PRD.md` R3 |
| `~/.config/fyr/auto/` | State | `runs.json`, `auto.lock`, `auto.log`, `kickoffs/`, `drafts/`, `inputs/` | `PRD.md` R3 |
| `~/.config/fyr/audit/` | Cache | External read-only audit cache (`<slug>-<hash>/`, survives `uninstall`) | `SPEC-fyr-delivery` |
| `~/.config/fyr/retention.json` | State | Opt-in retention switch, thresholds, and hook caps (`0600`) | `SPEC-fyr-conversations` |
| `~/.config/fyr/retention/` | State | `retention.lock`, `state.json`, `retention.log` (survives `uninstall`) | `SPEC-fyr-conversations` |
| `~/.config/fyr/continuation.json` | State | Opt-in auto-handoff config, hop cap, and model policy (`0600`) | `SPEC-fyr-conversations` |
| `~/.config/fyr/continuation/` | State | `flock`-locked `chains.json`, lock, `30d` log (survives `uninstall`) | `SPEC-fyr-conversations` |
| `~/.config/fyr/gc.json` | State | Auto-GC config (default ON), intervals, grace, eval homes (`0600`) | `SPEC-fyr-gc` |
| `~/.config/fyr/gc/` | State | `flock`-locked `gc.lock`, `state.json`, `30d` log (survives `uninstall`) | `SPEC-fyr-gc` |
| `.fyr-gc.json` / `.fyr-keep` | Marker | Portable `0600` directory GC label and pin override | `SPEC-fyr-gc` |
| `.agents/scratch/.gc-manifest.json` | Marker | `flock`-locked `0600` single-file scratch GC manifest (`<= 256 KiB`) | `SPEC-fyr-gc` |
| `~/.config/fyr/models.json` | Cache | Live `agy` catalog, canonical `class`, 4-layer metadata, quotas (`0600`) | `SPEC-fyr-model-routing-policy` |
| `~/.config/fyr/models-policy.json` | State | User-owned routing policy (`disabled_*`, `allowed_models`, `rank_feed`, `0600`) | `SPEC-fyr-model-routing-policy` |
| `~/.config/fyr/models-overrides.json` | State | User-owned metadata overrides (`0600`, `64 KiB`; survives `uninstall`/`gc`) | `SPEC-fyr-model-routing-policy` |
| `~/.config/fyr/models-rank-cache.json` | Cache | Rebuildable 24h ETag Rank snapshot with coding priors (`0600`, `4 MiB`) | `SPEC-fyr-model-routing-policy` |
| `<bundle>.zip` | Bundle | SHA-256-verified `manifest.json`, trail, metrics, optional SIM (`0600`) | `SPEC-fyr-delivery` |

</details>

## Testing strategy

Verification uses `go test -race`, size and lint pins, and root-package contract tests:

- `TestFunctionLength` caps non-test functions at `50` lines (`rules/code-modularity.md`), excluding explicit `longFuncs` exceptions.
- `TestFileLOCCeilingRatchet` and `TestTestFileLOCCeilingRatchet` (`arch_fitness_test.go`) cap non-test `.go`/`workflows/*.py` at `600` LOC and `*_test.go` at `1000` LOC (grandfathered tables exempt).
- `TestGitTestPackagesDropGitVariables` ensures every test package calling `git` strips `GIT_*` in `TestMain`.
- `TestAreasRunPatternsExist` verifies every `-run` pattern in `skills/fyr-audit/references/harness-pack.md` matches a real test.
- `TestGoModNoToolchainDirective` pins `go 1.24.4` with zero `toolchain` directive (`ADR-029`; `GO-2026-5024` wontfix).
- `TestTrack1DocsSTESentenceRatchet` and `TestRootDocsSizeRatchet` pin STE compliance and root-doc byte ceilings (`ADR-535`, `ADR-550`).
- Go `Fuzz*` suites (`internal/{hooks/guard,readledger,redact,gate,symgraph,check}`), stripped-`PATH` hermeticity tests (`internal/{auto,dream,gate}`), `v(N-1)->vN` migration double-import round-trips (`internal/{metrics,brain,state}`), live-`agy` golden envelopes (`internal/{isolate/worker,models}`), `DESIGN.md`+PNG read-hook e2e (`internal/hooks`), and `TestAuditPreflightSharedHelperASTParity` catch boundary and drift regressions before release.

Behavioural tests run as sandboxed `fyr eval` rows. See `GUIDE-testing` (`fyr record get GUIDE-testing`) and `AGENTS.md` § Setup commands.

## Build, run and deploy

Build and test commands live in `AGENTS.md` § Setup commands. Canonical build, install, release, update, and rollback procedures live in [`docs/deploy.md`](docs/deploy.md) (`ADR-547`). Host-specific standing permissions and notes live in `brain.db` (`DEPLOY-local`, `DEPLOY-remote`). Release policy lives in `.agents/rules/eval-and-release.md`.

## Trace

Maps every component from `SDD.md` to its technical section and `2–5` primary contract tests (`ADR-550`).

<details>
<summary>Component trace matrix (24 active components across M1–M29)</summary>

| Component | Section | Verified by |
|---|---|---|
| M1 | T1 | `TestRenderedContextUnderTarget`, `TestAlwaysOnContextBudget`, `TestCombinedContextAndRulesUnder13KB` |
| M2 | T2 | `TestSkillListingBudget`, `TestSkillFrontmatterDescriptionsUnder140Chars` |
| M3 | T3 | `TestAgentsInstallAsWritten`, `TestKnownToolsAreTheDerivedNames` |
| M4 | T4 | `TestEmbedHoldsOnlyTrackedFiles`, `TestFilesMatchTree` |
| M5 | T5 | `TestHarnessMap`, `TestVocabularyVerbsAndFlags`, `TestCLIDocsFresh` |
| M6 | T6 | `TestInstallStatusResyncUninstall`, `TestUninstallKeepsModelsPolicy`, `TestLintPermissionKeysByKind` |
| M7 | T7 | `TestAddGetEditList`, `TestBrainSchemaV6ToV7AndActivityLog`, `TestSIMLedger` |
| M8 | T8 | `TestSearchRanksARecordAboveAFile`, `TestRunHookPreToolUseAndStop`, `TestPreToolUseGrepGuard` |
| M10 | T10 | `TestAgyIngestShape`, `TestJudgeVerdictFailureCauseSplit`, `TestExportSanitizedStateTransactionalSnapshot` |
| M11 | T11 | `TestRunIngestsMetricsFirst`, `TestTodoLogSyncCleanVsDirtyGitBehavior`, `TestDreamResolveModelHonorsPolicyAndDreamerRole` |
| M12 | T12 | `TestRedactShapes`, `TestEveryNeedleHasAShapeAndANearMiss`, `TestFirstNeedleReturnsSafeClassNames` |
| M13 | T13 | `TestSuiteHarness`, `TestSuiteChecks`, `TestEvalRefusesItsHome` |
| M14 | T14 | `TestDocsRuleVerbs`, `TestTracesRule`, `TestScaffoldDocsCheck` |
| M15 | T15 | `TestCommandIgnoresRepositoryVariables`, `TestMissingScaffoldDocs`, `TestReplaceDreamProposalsBlock`, `TestDreamProposalRowClampAndBacktickID` |
| M19 | T19 | `TestAutoOnWritesTheConfigAndTheTimer`, `TestEvalGate`, `TestAutoDailyGC` |
| M20 | T20 | `TestVerifyHappyAndMustFail`, `TestGateChecksAndMustFail`, `TestLandAndCloseE2E` |
| M21 | T21 | `TestModelsPackageDeps`, `TestPolicyRoutingDiversityPreferencesAndShedding`, `TestMetadataPrecedence4LayersAndRefresh` |
| M22 | T22 | `TestIsolateLandlockDeniesOutsideWrite`, `TestSeatbeltProfileRender`, `TestRunJudgePrintConfined` |
| M23 | T23 | `TestWatchCheck`, `TestV910WatchReadOnlyLivenessAndOpenSSH` |
| M24 | T24 | `TestGenerateToken`, `TestNewHandlerRejectsPathTraversal`, `TestWebPreviewPackageDeps` |
| M25 | T25 | `TestGraphEscapingXSS`, `TestGraphDOTAndMarkdown`, `TestGraphPackageDeps` |
| M26 | T26 | `TestExportDefaultExcludesMemoryAndWritesAtomic0600Manifest`, `TestStateSIMRoundTrip` |
| M28 | T28 | `TestValidateLoopbackAddress`, `TestPruneSafetyAndGroupingMatrix`, `TestContinuationConfigStrictDecodeAndBounds` |
| M29 | T29 | `TestGCConfigParseSpanAndDefaults`, `TestGCRemoveSafe`, `TestGCSweepProjectAndSafety` |

</details>
