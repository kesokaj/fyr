# TDD — fyr

Maps each component in [SDD.md](SDD.md) to its technical contract, data stores, and verification tests.
Status: current · Last updated: 2026-12-22 · Requirements: [PRD.md](PRD.md) · Design: [SDD.md](SDD.md) · CLI: [docs/cli-reference.md](docs/cli-reference.md) · Terms: [docs/glossary.md](docs/glossary.md)

```mermaid
flowchart LR
    prd["PRD.md\nRequirements (R0-R10)"] --> sdd["SDD.md\nComponents (M1-M29)"]
    sdd --> tdd["TDD.md\nContracts & Trace (T1-T29)"]
    tdd --> verify["fyr verify\ngofmt, vet, test -race"]
    tdd --> check["fyr check\nDocs, Specs & Trace"]
    tdd --> eval["fyr eval\nSandboxed Eval Rows"]
```

## T1 — Global context and rules

Renders global context and rules into `~/.gemini/config/rules/` inside fixed byte budgets.

Implements: M1 · Spec: none (size pins below and ADR-035)

- **Interfaces:** `fyr render` merges `context/AGENTS.md` and `context/dev-setup.md` into `~/.gemini/config/rules/AGENTS.md`, ending with the canary word `GANNET`. `rules/*.md` deploys alongside it with allowlisted frontmatter (`description`, `trigger`, `globs`).
- **Size pins (`internal/harness/size_test.go`, `skills_text_test.go`):** Always-on context + rules `<= 9,000 B`; rendered context + rules `<= 13,000 B` (`TestCombinedContextAndRulesUnder13KB`); repo `AGENTS.md <= 4,500 B` (`PRD.md` G2); combined context + rules + `AGENTS.md <= 15,000 B` (inside Antigravity's `24,000 B` block).
- **Errors:** Budget overruns fail `go test ./internal/harness` and `fyr check`. Unlisted frontmatter keys fail install lint.

## T2 — Skills and commands

Packages `36` embedded `skills/<name>/SKILL.md` workflows (including `architecture-diagrams`) and keeps `commands/` empty by design.

Implements: M2 · Spec: none (Agent Skills standard; provenance in `skills/VENDORED.md`)

- **Interfaces:** Each skill ships `skills/<name>/SKILL.md` with progressive `references/*.md` files. Skills trigger by description match or `/name`.
- **Budgets & lint:** `TestSkillListingBudget` (`internal/harness/size_test.go`) caps model-invocable skill listings at `19,500 B`. `LintSkillFrontmatter` (`internal/harness/frontmatter.go`) enforces the `140`-character `description:` cap (`SkillDescriptionLimit`) and rejects unlisted or permission keys.

## T3 — Subagents

Ships seven Antigravity-native subagents verbatim and validates every declared tool name.

Implements: M3 · Spec: none (`agent.md` format; ADR-056, ADR-062, ADR-532)

- **Interfaces:** `agents/<name>/agent.md` defines `builder`, `documentation`, `dreamer`, `explorer`, `reviewer`, `security`, and `verifier` with `subagent: true`, `mainAgent: false`, and an explicit `tools:` list.
- **Contracts & errors:** `builder` owns one write-leased slice in a worktree and follows AST-first guidance (`--contracts`, `--skeleton`, `--symbol`, pinned by `TestBuilderAndRulesASTGuidance` in `internal/harness/ast_guidance_test.go` alongside `rules/fyr-features.md`); `verifier` carries the Boundary Contract Checklist. Any tool outside `knownTools` (`internal/harness/inventory.go`) fails install because unknown tools hang subagents.

## T4 — The embedded harness

Embeds the six harness content directories into the root package for standalone release binaries.

Implements: M4 · Spec: `SPEC-fyr-delivery` (`fyr record get SPEC-fyr-delivery`)

- **Interfaces:** `embed.go` embeds `context/`, `skills/`, `agents/`, `commands/`, `rules/`, and `workflows/`. Release binaries deploy from embedded bytes and refuse `--repo`.
- **Errors:** Any mismatch between tracked git files and embedded files fails `go test .`.

## T5 — The CLI

Exposes all `38` CLI commands (`37` action verbs plus `help`, including `continue` and `gc`), global flags, and help text in `cmd/fyr`. Action verbs support `--json`, excluding write and transfer subcommands (`memory add`, `record add`/`edit`/`export`/`import`/`sync`, `metrics export`/`ingest`). See [docs/cli-reference.md](docs/cli-reference.md) for the generated reference.

Implements: M5 · Spec: `SPEC-fyr-delivery` and per-domain `SPEC-fyr-*` records · Guide: [Delivery & Customization](features/delivery-and-customization.md)

- **Interfaces:** Global flags (`--home DIR`, `--repo DIR`, `-C DIR` / `--dir DIR`, `--help`) work before or after the verb (`cmd/fyr/run_dispatch.go`). `expandHomeFlag` expands `--home` leading `~` or `~/` via `os.UserHomeDir` and leaves `~user` literal; unset `HOME` fails closed. `fyr help <verb>` prints full usage from `cmd/fyr/help_text.go`.
- **GC & producer wiring:** `cmd/fyr/verb_gc.go` serves `gc [run]|status|on|off|mark|keep|adopt|log`. `install --home` auto-labels scratch homes; `record` labels `--out`/`--body-file` and supports `--rm-body-file`; `eval` supports `--keep-sandboxes`; `status` reports a 1-line `gc` summary (text and JSON); `SessionStart` and `fyr auto` wire throttled GC triggers.
- **Real-home guard:** Builds outside `~/.local/bin/fyr` require `--home DIR` before opening stores (`cmd/fyr/realhome_guard.go`, ADR-505).
- **Errors & dependencies:** Usage errors exit `2`; refusals and failed checks exit `1`; `fyr continue spawn` (`cmd/fyr/verb_continue.go`) adds exit `3` (manual fallback) and `4` (guard refusal). Delegates to M6–M8, M10–M14, M19–M21, M23–M26, M28, and M29.

## T6 — The installer

Computes atomic install plans, lints customizations, and tracks `~/.config/fyr/state.json`.

Implements: M6 · Spec: `SPEC-fyr-delivery` (`fyr record get SPEC-fyr-delivery`) · Rules: `AGENTS.md` § Rules for working here

- **Install plan:** `internal/harness/plan.go` installs `~/.gemini/config/{rules,skills,agents,workflows}/` (including `phase_loop.py`, `review_parallel.py`, `release_gate.py`, `audit_parallel.py`, `fyr_workflow_lib.py`, and its sibling helpers `fyr_wf_redact.py`, `fyr_wf_env.py`, `fyr_wf_routing.py`, `fyr_wf_artifacts.py`, `fyr_wf_headless.py`), `~/.gemini/config/hooks.json` (`SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`), and `~/.local/bin/fyr`, pruning orphaned files on upgrade.
- **Rebuild vs copy:** Checkout installs rebuild via `CGO_ENABLED=0 go build`. Plain copies without `.git` and release binaries copy the running binary.
- **Lint & updates:** `internal/harness/inventory.go` and `frontmatter.go` reject flat `agents/*.md`, `> 140`-char skill descriptions, `> 1,024`-char agent descriptions, invalid names, and permission keys. Release updates verify `SHA256SUMS` over HTTPS; checkout updates refuse dirty trees.

## T7 — The brain store

Stores project trails, activity logs, global queues, validity-scored memory, and the isolated SIM ledger in `~/.config/fyr/brain.db` (schema `v7`).

Implements: M7 · Spec: `SPEC-fyr-record`, `SPEC-fyr-graph`, `SPEC-fyr-sim` · Guide: [Brain Store, Trail & Memory](features/brain-and-memory.md)

- **Trail & resume:** `fyr record` handles `add`, `get`, `edit`, `list`, `log`, `export`, `sync`, `sync-todo`, and `import` (`internal/brain/stdin_doc.go`, `export_sync.go`, `activity_log.go`). `fyr record get` adds mutually exclusive `--toc` and `--section <heading>` filters (`ADR-543`). `SyncRepoTodoAndLog`, `OpenRepoProposals`, and `DisplayedRepoProposals` project up to `20` (`MaxTodoProposals`) open proposals plus an overflow count line into root `DREAM.md` (`# DREAM` + fenced `## Auto / Proposals`, empty when `0` queued; `ADR-548`). They strip legacy fenced blocks from `TODO.md` and append redacted entries to `brain.db` `activity_log` (`ADR-549`, retiring Git `LOG.md`). `fyr record sync-todo [--json]` keeps the same verb and flags with an additive `dreamChanged` JSON field. `brain.Resume` defaults to a compact snapshot (`4 KiB` handoff, `3 KiB` plan, top-10 memories `2.5 KiB`). It calls `trail.MissingScaffoldDocs` for a 1-line advisory when `.agents/` lacks any of the nine mandatory scaffold items (`ADR-549`), and emits `DESIGN.md: present (<status>; <N> ref image(s))` when a regular non-symlink `DESIGN.md` exists (`designStatusReadCap = 4096`). Pass `--full` for verbatim output, with `.agents/trail.jsonl` fallback and a daily health brief (`internal/brain/resume_daily.go`).
- **Activity log (`internal/brain/activity_log.go`, `brain.db` `v7`):** Schema `v7` adds `activity_log` keyed by `UNIQUE(scope, ref_id)` (`ADR-549`). `AppendActivityLog` validates lowercase tags (`session`, `proposal`, `dream`, `auto`, `release`, `bug`, `note`), redacts and caps summaries (`240` runes), and deduplicates entries. `ListActivityLog` serves `fyr record log` read-only (`--limit` default `50`, cap `500`, `--tag`, `--since`, `--json`) without creating `brain.db`.
- **Read-only loaders:** `ListTurnRecordsCtx`, `SearchTurnRecordsCtx`, `LoadTurnDataCtx`, and `ListCurrentSpecsCtx` (`internal/brain/turn_records.go`, `turn_specs.go`) query active records per scope without creating `brain.db`. Bounded hook-path RO opens cap `busy_timeout <= 30 ms` and bypass `10s` `openWait` retry loops (`ADR-030`).
- **Memory & operator guard:** `fyr memory` stores `semantic`, `procedural`, and `episodic` cards across project and `--global` scopes. `ComputeMemoryValidity` (`internal/brain/validity.go`) scores cards in `0.00–1.00` using provenance, content-hash staleness (`-0.45`), contradictions (`-0.25`, max `3`), and age decay (`0.35` floor). `operator` provenance cards (`1.00` base) reject automated overwrite, retirement, superseding, or downgrade.
- **SIM ledger (`internal/sim`, `brain.db` `v6+`):** Keeps `sim_*` tables isolated from `fyr resume`, `fyr memory show`, hooks, and `.agents/trail.jsonl`. Schema `v6` adds `sim_attempts.cue` (`MaxCueBytes = 160`), `attribution`, and `diff_sig` (`MaxDiffSigBytes = 4096`). `internal/sim/attribution.go` computes `NormalizeDiffSignature`, `DiffJaccard`, and `InferAttribution` (`isolated`, `confounded`, `no_observed_effect`, `duplicate_diff`). `internal/sim/status.go` (`GetStatus`, `StatusSummary`) backs read-only `fyr auto sim status [--json]`. Shared SQLite helpers live in `internal/sqliteutil`; invalid trail lines abort import.

## T8 — Search

Maintains derived SQLite FTS5 and pure-Go AST indexes (`search.db` schema `v17`) for slicing, symbol bodies, impact analysis, prompt vetting, and `< 250 ms` CLI hooks.

Implements: M8 · Spec: `SPEC-fyr-ast-retrieval`, `SPEC-fyr-pre-hook-coordinator`, `SPEC-fyr-graph`, `SPEC-fyr-docs-harness` · Guide: [CLI Hooks, Prompt Vetting & AST Graph](features/hooks-and-ast-graph.md)

- **Query & contracts (`internal/search`):** `fyr search` ranks records above files (`--refs`, `--open`, `--global`, `--kind`). It splits unquoted multi-word single arguments. `fyr ast` runs `--slice`, `--contracts`, `--skeleton`, `--symbol`, `--path`, `--affected`, `--impact`, `--impact-diff`, `--map`, and `--include-docs`. `--symbol` calls `Scope.BuildSymbolBody` for batched symbol bodies within `--budget`. `--contracts` (`internal/search/contracts.go`) projects Go/TS signatures, `SPEC-*` tables, and `ADR-*` guardrails. `--impact` and `--impact-diff` (`internal/symgraph/impact.go`, `impact_query.go`) refuse `--global`. They run confidence-decayed multi-hop impact BFS (`<= 4` hops, decay `0.55`, cutoff `0.20`) plus flat 1-hop `git_cochange`. `appendColocatedTestImpacts` enriches test impacts with co-located same-package tests and `git_cochange` test peers.
- **AST, boundaries & co-change (`internal/symgraph`, `internal/cochange`):** Extracts Go, TS/TSX, Python, and Shell spans (`symbols`, `sym_refs`). Pure-Go extractors (`boundary_routes.go`, `boundary_env_sql.go`, `boundary_docs.go`, `internal/symgraph/boundary_py.go`) emit `boundary_def`, `boundary_ref`, and `doc_ref` rows. They link HTTP routes (`route:`), env keys (`env:`, never `.env` values), SQL tables (`table:`), and OpenAPI/Markdown docs. `internal/symgraph/boundary_py.go` extracts Python stdlib HTTP dispatch routes, triple-quoted SQL tables, and `ExtractRoutePrefixMounts` (Go 1.22 method-verb prefix mounts and parameterized subrouter prefixes). Pure-stdlib `internal/cochange` mines `<= 1,000` non-merge commits incrementally. It skips `> 25`-file bulk commits and scratch/vendor/lockfiles, resetting on unreachable `last_sha`. `co_activity_hints.go` unions `co_activity` and `git_cochange` in one SQLite query. `ChunkCodeWithSymbols` splits code along AST spans (`<= 40` lines, `<= 1,500 B`) with `path :: symbol` headings. Hybrid `--slice` seeds conceptual queries from FTS5 hits on symbol misses. It computes canonical package paths, Tarjan SCCs, Louvain communities, split hidden coupling (`co_edit` vs `co_read`), and `IncludeVendored` snapshots.
- **Prompt vetter (`internal/vet`, `fyr vet`):** Classifies 9 intent modes, matching explicit `/fyr-release` as `IntentRelease` (retiring natural-language `isReleasePrompt` triggers). Splits multi-package feature/task edits into `<= 6` slices and emits advisory coordinator hints at `>= 3` slices (never on `BUG`/`REVIEW`). Retires `VET_FIRST`, `EXECUTE_IMPROVED_PROMPT`, and unrequested multi-KB skill-digest dumps (`ADR-546`).
- **CLI hooks (`internal/hooks`, `fyr hook`):** Runs `session-start`, `pre-invocation`, `pre-tool-use`, `post-tool-use`, and `stop` under a `200 ms` fail-open deadline (`< 30 ms` warm `PreInvocation` target). Hook-path SQLite opens cap `busy_timeout` (`<= 30 ms` RO / `<= 40 ms` RW) and skip non-essential writes under `SQLITE_BUSY` so hooks degrade fail-open without timeouts (`ADR-030`). `SessionStart` calls `trail.MissingScaffoldDocs` and emits a 1-line advisory when `.agents/` lacks any mandatory scaffold item (`ADR-549`). `ScanTranscriptState` tracks `PLANNER_RESPONSE` tokens, `USER_INPUT` counts, and `CHECKPOINT` resets across `PreToolUse` and `PreInvocation`. `internal/search/compact_state.go` exposes read-only `SessionLastModel` and `SessionAgentRole` without opening writable SQLite handles. `PreInvocation` handles compaction rehydration (`[FYR_COMPACT_REHYDRATE]`), progressive memory recall, context-knee cues (`[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]`/`[CONTEXT_KNEE_WARNING]` with `< 1 ms` fail-open `continuation.json` auto-continue hints via `DedupContextKneeWarningWithAutoContinue`), generation-bucketed `[MID_FLIGHT_COMPASS]`, `[INTENT_DRIFT]`, explicit slash routing, and advisory `>= 3`-slice coordinator notices. `PostToolUse` marks `completed=1`. In `Stop` (`internal/hooks/hook_stop_policy.go`), `readOnlyStopRoles` allow-lists `reviewer`, `security`, `explorer`, `research`, `judge`, `dreamer`, and `verifier`. `isReadOnlyStopRole` accepts `<base>`, `<base>-<digits>`, or `<base>-s<digits>` (ASCII) and rejects spaces or compound names. Those roles bypass `[INTENT_DRIFT]`, and bypass `[VERIFY_STAMP]` unless the session wrote dirty Go files. On live-context ledger errors, `markStopNudgeOnceWithDB` logs redacted telemetry to `Deps.Stderr` and falls back to `.agents/scratch/stop-nudge.stamp` (`<= 8` entries, `4096 B` cap). Subpackages `internal/hooks/guard` and `internal/hooks/telemetry` split enforcement from metrics. Continuous detached dependency mapping (`ADR-030`) adds detached `flock`-locked hook index refreshes, once-per-file read-only `PreToolUse` `[IMPACT]` advisories, and advisory-only `Stop` `[IMPACT_GAP]` cues.
- **Read ledger & guards (`internal/readledger`):** Enforces relaxed dual-gate clamping (`>= 600` lines or `>= 32,768` bytes, no arg rewrite) and bash read dedup, bypassing canonicalized binary/media extensions (excluding `.svg`) and binary magic headers (`internal/hooks/hook_clamp_binary.go`). Small files (`<= 250` lines and `<= 12,288` bytes) emit a 1-line advisory `[UNCHANGED_NOTE]` instead of hard `[UNCHANGED]` denials; larger files keep hard dedup. Lossy pipes skip stamping, while `wc` skips clamp/dedup. One-shot `[CLAMPED]` covers symlink-verified brain step `output.txt` and `> 400`-line ranges on `>= 16 KiB` `.md`/`.txt`/`.log` files. `[GREP_GUARD]` (`ADR-544`) hard-denies indexed-symbol greps with redacted AST snippets (`<= 1,500 B`) and one-shot denies broad code greps (`<= 1,200 B` FTS5 hits). Hook model classification (`hook_subagent_args.go`, `hook_subagent_models.go`, `guard/hook_workflow.go`) uses canonical `class`: `unknown` returns `false`, non-Anthropic `fast` effort-gates to `medium`/`low`/empty, guarded `swarm` roles honor explicit `role_preferences`, and `isActiveCatalogFlashEntry` matches `class == "fast"` (`ADR-008`, `ADR-009`). Guards enforce opt-in `coordinator-only`, `[KICKOFF_GUARD]`, `[INTERACTIVE_STDIN]`, `[GIT_SAFETY]` (`internal/hooks/guard/hook_bash_git.go`), `[RELAY_GUARD]`, and worker-only `[LEASE_DRIFT]`. Watchdogs add `[CHURN_WARN]` and `[CHURN_BREAKER]`; `Stop` enforces verify stamps and drift continuation.
- **Data (`search.db` v17):** Caches AST-aligned FTS5 chunks, `symbols`, `sym_refs`, `projects`, `co_activity`, `git_cochange*`, `read_ledger*`, `session_meta`, `vet_history`, and `watchdog_ring`. In-place `v16 -> v17` migration adds `git_cochange_files`, `git_cochange`, and `git_cochange_state` (`ADR-030`). It clears only derived `symbols`/`sym_refs` and preserves all 6 behavioral tables. New databases enable `auto_vacuum=INCREMENTAL`. Reconcile prunes `> 24h` orphan blobs, `> 24h` `-2`/`-3` sentinels (`gcCoActivitySentinelAge`, excluding `PreInvocationSentinel`), and `> 14d` ledger/ring rows. `collectSessionCoActivity` (`internal/search/co_activity.go`) skips `.agents/scratch/`, `.git/`, and `node_modules/` over a `24h` window. `store.gcCtx` (`internal/search/inserter.go`) purges legacy ignored-path `co_activity` rows during reconcile and `fyr gc run --scope db`. `fyr index --from-hook` takes an `O_NOFOLLOW|O_NONBLOCK` `flock` on `.agents/scratch/index.lock` with `30s` debounce (`.agents/scratch/index-hook.stamp`). It skips on `FYR_NO_AUTO_INDEX=1` or `no-hooks`, refuses `--global`/`--rebuild`/`--register` (exit `2`), and runs detached from `SessionStart` and write-bearing `Stop`. `indexSpawnDetached` is stubbed in `cmd/fyr/testmain_test.go`. `CompactDB` (`internal/search/compact_gc.go`) upgrades legacy `auto_vacuum=NONE`, bounds behavioral tables, and vacuums; `CheckpointWALOnly` truncates WALs on `brain.db` and `metrics.db`. `SessionStart` exposes `SessionStartGC` and `SessionStartIndex`. `PreInvocation` removes consumed `compact-ledger-*.md` files after rehydration (`hook_compaction_rehydrate.go`). `internal/search/dream.go` discovers git, non-git, and global workspaces.

## T9 — Retired (merged into T7 internal/brain)

Project and `--global` memory moved into [T7 — The brain store](#t7--the-brain-store) (`internal/brain/memory.go`). Both share `brain.db` and `SPEC-fyr-record`.

## T10 — Metrics

Stores shape-only session, trial, vet, work-wave, rating, digest, and orchestration telemetry in `~/.config/fyr/metrics.db` (schema `v16`).

Implements: M10 · Spec: `SPEC-fyr-metrics`, `SPEC-fyr-graph`, `SPEC-fyr-sim` · Guide: [Metrics & Reports](features/metrics-and-reports.md)

- **Ingest & privacy (`internal/metrics/ingest`):** Records session shapes, salted read hashes (`r:` vs `f:`), `KNEE_EXCEEDED`, skill reads, and split `compaction_planned`/`compaction_emergency` events. Ingest (`agy_denials.go`, `agy_tools.go`) also records `impact_advisory`, `impact_gap`, and `route_drift` events from pinned protobuf fields. `search.db` sync (`ref='search_db'`) supersedes `agy_step:%` step fallbacks. Never stores prompts, arguments, or tool output. `Store.RunTokens` and `Store.BackfillTrialTokens` populate `trials.tokens` across parent and child sessions, and `trials.skill_loaded` tracks `--expect-skill` outcomes (`-1` unset, `0` missed, `1` loaded). `Store.RunModels` filters to main sessions only, and `internal/metrics/evals_acc.go` rolls up `run_workflow` children.
- **Reports & digests (`internal/metrics/report`):** `fyr report` renders HTML, `--md`, `--json`, `--web` (M24), `--daily-digest`, and `--since-tag` cohorts. Second-Brain Leverage renders `AST vs Search verbs (ast / search)`, `AST sub-verbs` (`FmtASTSubverbs`), `Grep calls (allowed / blocked)`, and `Dependency impact ([IMPACT] / [IMPACT_GAP] / route-drift)`. `Agent Roles` renders `AST / Search (contracts)`, and `Tag Cohort` adds AST/search verbs, `AST --contracts calls`, and allowed/blocked grep rows. `fyr metrics show` renders matching `AST / search verbs`, `grep allowed / blocked`, and `AST sub-verbs` text rows. Reports also include `SelfImprovementEfficiency` (`BuildSelfImprovementEfficiency`), `SIMAttributionCounts`, and a fail-open 1-line `PolicySuggestPointer` when policy updates are warranted. `BuildDailyDigest` writes `latest-daily-digest.json` with `"agy"`-scoped JSON-only `RollingKPIDeltas.{ASTVerbs,SearchVerbs,GrepBlocked,ASTContracts}`, recovery, and `model_shift_audit`.
- **Summaries & evidence (`internal/metrics/show`, `policy_evidence.go`, `policy_evidence_panel.go`):** `IsSQLiteVerb` includes `fyr graph` alongside `fyr ast`, `fyr search`, and `fyr index`. Classifies `IsASTVerb`, `IsSearchVerb` (excluding `fyr index`), `IsGrepVerb` (`grep`, `rg`, `git grep`), and `ExtractASTSubverbs` (`--contracts`, `--symbol`, `--slice`, `--skeleton`, `--affected`, `--impact`, `--impact-diff`, `--path`, `--map`) into additive `Adherence.{ASTVerbs,SearchVerbs,GrepBlocked,ASTSubverbs}` and `Day.{ASTVerbs,SearchVerbs,GrepBlocked}` totals while preserving `SQLiteVerbs`, `GrepCalls`, and `SearchGrepRatio`. `Summary.Numbers()` exports `C.ast_verbs.<v>`, `C.search_verbs.<v>`, `C.grep_blocked.<v>`, `C.ast_contracts.<v>`, `H.impact_advisories`, `H.impact_gap_warns`, and `H.route_drift_catches`. Shared `countStepSearchDetail` populates `AgentRoleMetrics` and `CohortMetrics`. Nested-git project rollups (`hasGitBoundaryBetween` in `show_projects.go`) preserve independent child `.git` repositories while collapsing plain subdirectories. `Store.JudgeVerdicts` (`internal/metrics/judge_verdicts.go`) excludes scratch and sandbox `project_root` rows (`.agents/scratch/`, `/fyr-eval/`, `/tmp/`) from global `F.judge_failed` when `project == ""` (no schema bump). Compares token trajectories against `models.ContextKneeTokens` and emits rate-normalized diagnostics with 2-day hysteresis. `show.Show` invokes `PopulateTrialSkillLoadRate` directly so label-scoped queries report trial skill-load rates. `HealthSignals` tracks `PlannedCompactions` vs `EmergencyCompactions`, and only emergency compactions emit `EMERGENCY_COMPACTION` anomalies. `ModelEvidence` and `LoadPolicyEvidenceRO` aggregate `14`-day decayed role evidence and stratified Tier 1–3 evidence for `policy suggest`.
- **Data (`metrics.db` `v16`):** Holds `sessions`, `steps`, `trials` (adding `v16` `skill_loaded`), `turn_vets`, `work_waves`, `session_ratings`, `judge_verdicts` (with `v15` panel metadata `panel_id`, `panel_round`, `panel_seat`, `consensus_policy`, `row_kind`), `background_runs` (with `halt_reason` plus `v16` `kickoff_bytes`, `evidence_dropped`, `drafts_invalid`, `eval_sessions_saved`, `dup_short_circuits`), `daily_digests`, and `orchestration_runs`, keyed by `repo_id`. `OpenReadOnlyBounded` (`<= 30 ms` `busy_timeout`, no `10s` retry loop) serves bounded hook-path reads (`ADR-030`). `ExportSanitizedState` runs inside a single-connection `BEGIN DEFERRED` WAL read snapshot. `exportTSMSExpr` normalizes Unix-seconds timestamps (`[1e8, 1e11)`) to milliseconds before `--since` filtering; `ImportSanitizedState` backs M26.

## T11 — The dreamer

Discovers all Antigravity workspaces, redacts stale conversations, rates sessions, and queues global proposals in zero-tool plan mode.

Implements: M11 · Spec: `SPEC-fyr-sim` · Guide: [Dream Consolidation & Auto Mode](features/dream-and-auto.md)

- **Discovery:** `internal/dream/targets.go` unions `search.db`, `brain.db`, `conversation_summaries.db`, and `HarnessRepo`. `IsEphemeralPath` and `IsRefusedWorkspace` (`internal/dream/ephemeral.go`) drop system roots, worktrees, and sandboxes.
- **Execution & outputs:** Scrubs sliding-window transcripts, digests, coupling hints, and `<= 6 KiB` SIM slices through M12 before `agy --mode plan` (routed via `models-policy.json` `"dreamer"`). Deduplicates against closed proposals and active memory; syncs clean-`main` `DREAM.md` and `TODO.md` (`chore(fyr): sync DREAM and TODO`) and appends `brain.db` `activity_log` entries (`ADR-549`). `SyncCleanMainTodoAndLog` skips active `.agents/scratch/release.lock` or legacy `preflight.lock` (`2h` TTL) or `15m` repo/session activity. Real runs write `session_ratings`, call `RecordBackgroundRun`, and queue proposals.
- **Errors & dependencies:** Ingest errors do not abort runs; any model tool call aborts without writing proposals. Depends on M10, M12, and headless `agy`.

## T12 — The redactor

Scrubs credentials, secret lines, and PEM blocks from plain text and JSONL using stdlib-only patterns.

Implements: M12 · Spec: none (internal; needles pinned by `internal/redact/needles_test.go`)

- **Contract:** Exposes plain-text, JSONL redaction, and `FirstNeedle` class lookup with zero external dependencies. Raw-text patterns avoid leading `\b` because `\n` and `_` are word characters.
- **Safety invariant:** Over-redaction is preferred over leakage, and every needle carries a pinned benign near-miss in `TestRedactShapes`. `internal/redact/redact_secret.go` uses an iterative scanner with surgical non-secret exemptions (`must-pass:`..`multi-pass:` compounds and valid-JSON plural `tokens` backtick fixtures) and zero blanket `*_test.go` exemptions.
- **Orphan PEM lookback (`internal/redact/blocks_orphan.go`):** On an orphan PEM closing marker, `orphanPEMTailStart` walks back up to `128` lines (`maxOrphanPEMLookbackLines`). It scrubs contiguous PEM base64 and header lines while leaving earlier prose intact.

## T13 — Eval

Runs behavioural evaluation rows in OS-isolated sandboxes, grades checks, and records trial telemetry.

Implements: M13 · Spec: `SPEC-fyr-eval`, `SPEC-fyr-sim` · Guide: [Behavioural Evaluation & OS Isolation](features/eval-and-isolation.md)

- **Suite & execution:** Reads `.agents/eval/GUIDE-eval.md` at `HEAD` (including `handoff-auto-continue`, `handoff-stop-manual`, and `impact-api-doc-sync` rows), falls back to the `GUIDE-eval` record, or reads external `--suite-file PATH`. Supports multi-turn rows (`<= 12` turns), timeouts (`<= 4h`), `--acp`, `--model ID`, `--runs N`, `--parallel N` (`1–25`), and `--expect-skill SLUGS`. `CheckSkillLoaded` (`internal/eval/skill_load.go`) scans committed regular conversation `.db` files for structured `Path`, `AbsolutePath`, or `file_path` reads of `skills/<slug>/SKILL.md` inside a `read_file`/`view_file` tool-call context (enclosing JSON tool-name sibling/parent or protobuf `0x12 0x09 read_file|view_file` + `0x1a` args prefix, rejecting bare `Path` objects and non-read tools), populating `Result.SkillChecked`, `Result.SkillLoaded`, and `metrics.db` `trials.skill_loaded` (`-1` when unchecked or omitted). Validated `--model` values propagate into sandboxes as `FYR_EVAL_MODEL`.
- **Isolation & data:** Calls M22 (`internal/isolate`) with `Options.BrainWatch` (`brain.SnapshotScopes`) to block host leaks and ingest sandbox `BrainHome`. `cmd/fyr` prints per-trial token totals, writes one `testing` record (Wilson interval + tables), and stores `trials.tokens` and `trials.skill_loaded`. After `brain.Add` succeeds, `internal/eval/cleanup.go` (`CleanupTrialSandbox`, `PruneEmptyRunDirs`) deletes passing trial sandboxes and strips heavy subtrees (`home/.cache`, `home/.local/bin/fyr`, `app/.git`, `tmp`) from `FAIL`/`ERROR` trials unless `--keep-sandboxes` is passed. `internal/eval` imports no SQLite driver.
- **Errors:** Missing/real/in-repo `--home`, invalid or interactive-only `--model`, invalid `--expect-skill` slugs (`^[a-z0-9][a-z0-9-]*$`), or out-of-range `--runs`/`--parallel` exit `2` before writing.

## T14 — Drift check

Runs read-only drift, dual-track docs style, spec, requirement, trace, and post-dispatch git checks.

Implements: M14 · Spec: `SPEC-fyr-docs-harness` · Guide: [Workflows & Build Control](features/workflows-and-build-control.md)

- **Checks (`fyr check`):** Validates flags, paths, anchors, budgets, frontmatter, `SPEC-*`, traces, Track 1 style (including optional `DESIGN.md`), opt-in `DESIGN.md` references (`internal/check/design.go`, `design-ref`, `> 500 KiB` advisory `design-ref-note:`), `scaffold-docs`, `eval-overfit`, boundary route drift, and `TODO.md`/`DREAM.md` sync parity. Pure in-memory `internal/check/boundary_drift.go` (never opening `search.db`) runs presence-gated `route-drift` and root-relative `client-route-drift` checks with Go 1.22 method-verb prefix mounts and parameterized prefix-mount matching (`symgraph.ExtractRoutePrefixMounts`; `ADR-030`). `internal/check/symbol_citations.go` verifies cited symbol line ranges within `±2` lines using pure-Go `symgraph` extraction (`ADR-542`). `internal/check/eval_overfit.go` (`ScanSkillEvalOverfit`) scans tracked `skills/**/*.md` (excluding `IsEvalOverfitAllowlisted` and vendored/unindexed paths) for grader-leak phrases and `GUIDE-eval` / `eval row` paired with active row IDs within `96` bytes (`evalOverfitMaxAnchorGap`). `scaffold-docs` (`internal/check/scaffold.go`; `ADR-549`) enforces all nine mandatory scaffold items on full scaffolds (`trail.IsEnforcedScaffoldRepo`). It emits advisory `scaffold-docs-note:` on partial `.agents/` trees and `scaffold-log-note:` when retired `LOG.md` exists on disk. `todo-sync` (`internal/check/todo_sync.go`) fails on missing open `PLAN-*`/`BUG-*` in `TODO.md` and emits advisory `dream-proposal-sync:` / `dream-proposal-orphan:` notes for `DREAM.md` (`ADR-548`). Track 1 style checks cover `README.md`, `SDD.md`, `TDD.md`, `Workflow.md`, `DESIGN.md`, `docs/`, and `features/`.
- **Git check & errors:** `fyr git-check` runs read-only status, unpushed branch, and tag checks. `fyr check` exits `1` on findings; `fyr git-check` exits `2` outside git. Reads trails via `brain.ReadScope` and `trail.Command` without SQLite.
- **Clean-room advisory (`ADR-547`):** Emits non-blocking `clean-room-deploy-note` in `Report.Notes` without failing `fyr check`. Triggers when `AGENTS.md` cites `DEPLOY-remote` or `DEPLOY-gcp` without `docs/deploy.md` or `README.md` `## Deploy` commands.

## T15 — Trail git reads

Centralizes clean-environment git calls, intent stamps, lease matching, and project registration markers.

Implements: M15 · Spec: none (internal helper shared by M7–M8, M10–M11, and M14)

- **Interfaces:** `trail.Command` runs git with `GIT_*` stripped and provides `Dates`, `Log`, `DocsRoot`, `Roots`, and `NoIndexMarkers`. Stdlib only; no SQLite.
- **Intent stamps (`internal/trail/intent_stamp.go`):** Provides symlink-safe `IntentStamp`, `ReadIntentStamp`, `WriteIntentStamp`, and pure-Go `IsIntentStampLiveOnDisk` freshness checks.
- **Scaffold, lease & DREAM/TODO helpers (`internal/trail/{scaffold,lease,dream_proposals,todo_log,proposal_path,todo_log_sim}.go`):** `scaffold.go` provides `MandatoryScaffoldFiles`, `MandatoryScaffoldDirs`, `MissingScaffoldDocs`, `IsEnforcedScaffoldRepo`, and `HasLegacyLogFile` (`ADR-549`). Lease and proposal helpers provide `ParseLease`, `MatchesAnyLease`, `HasHarnessTree`, `ProposalSimilarity`, `NormalizeProposalFilePath`, and `SortAndCapTodoProposalEntries`. Projection helpers provide `ReplaceDreamProposalsBlock` (`MaxTodoProposals` = `20`, maintaining `DREAM.md` and stripping legacy `TODO.md` blocks), `ReplaceTodoProposalsBlock`, and `ValidateTodoAndDreamFiles` with `O_NOFOLLOW` symlink checks.

## T19 — Auto

Manages the global `on | off` switch, hourly OS timer, machine gates, isolated dreaming workers, and the `k=3` harness eval gate.

Implements: M19 · Spec: `SPEC-fyr-sim` · Guide: [Dream Consolidation & Auto Mode](features/dream-and-auto.md)

- **Config & state:** `auto.json` (`0600`, `<= 4 KiB`) stores `enabled`, `conversation_idle` (`1h`, `5m–7d`), and optional RFC 3339 UTC `paused_until`. Lockless `fyr auto pause` (`15m`–`30d`, default `24h`) and `fyr auto resume` toggle pauses while keeping the timer installed. `auto/` (`0700`, `O_NOFOLLOW`) holds `auto.lock`, `auto.log` (`30d` prune), `runs.json` (`0d` ephemeral / `7d` gone prune), `kickoffs/`, `drafts/`, and `inputs/`. `internal/dream` manages `fyr-auto` / `com.fyr.auto` and removes legacy `fyr-dream`.
- **Gates (`G1`–`G9`):** Enforces `G1` switch/`G1_PAUSED`, `G2` lock, `G3` AC power, and `G8` clean tree (git tasks only). `G9` enforces `< 4`/day (`G9_DAILY_CAP` skips hourly `dream`), `4h` cooldown unless `--force`, and `>= 50%` 5h / `>= 30%` week pools. `G4`–`G7` are retired.
- **Workers & rubric:** Three zero-tool `DraftsOnly` classes (`memory-consolidation`, `retro-lite`, `memory-candidates`) run on any root over `SessionDigest`, while `DraftsOnly` `missing-skill` queries `skills.sh` without browsing the repo; clean checkouts add `distill` and harness `harness-edit` (slot 4 reserved for high-severity `auto_skill`). `internal/auto/learning_input.go` stages disk-tree evidence under `.agents/scratch/auto-input/` (`INDEX.md`, `memory.md`, `proposals.md`, `sim.md`, `telemetry.md`, `conversations/*.md`) with `<= 8 KiB` (`diskTreeKickoffMaxBytes`) Kickoff pointers for `harness-edit` and `distill`. Workers run via M22 `isolate.RunWorker` (`30m`, fail-closed); `rubric.go` denies edits outside `skills/` and checks `auto.json`/`runs.json` digests.
- **Drafts, SIM & eval gate:** Drafts scrub through M12 and follow per-class allowlists; `sim_manifest` adds optional printable single-line `cue` (`<= 160` bytes, `internal/auto/sim_manifest.go`). Store-free `fyr auto check-drafts` (`auto.CheckDrafts` in `internal/auto/drafts.go`) validates draft JSONL without opening stores. `internal/auto/apply_verify.go` (`verifySkillEvalOverfit`) runs `check.ScanSkillEvalOverfit` over added diff lines on `skills/**/*.md` before eval. Clean-main sweeps deduplicate proposals, sync `DREAM.md`/`TODO.md` (`chore(fyr): sync DREAM and TODO`; skipping `release.lock`, legacy `preflight.lock`, or `15m` activity), append `brain.db` `activity_log` (`ADR-549`), sync field outcomes (`SyncSIMFieldOutcomes`), run `k=3` eval gates (`<= 24` sessions) in `eval_gate.go` and `sim_gate.go` (duplicate-diff short-circuiting, unloaded-skill tie rejection, Stage A/B SIM attribution, and `background_runs` telemetry), piggyback the opt-outable 24h Rank feed check during catalog refresh (`refreshModelsBestEffort`, splitting a `20s` feed budget from the `10s` `agy` budget; `ADR-007`), and piggyback daily fail-closed auto-GC (`CallerOwnsAutoLock`, `ADR-005`) plus fail-open incremental index refresh (`Ports.IndexRefresh`, `ADR-030`) in `finishSweep`.

## T20 — Deterministic gates

Implements verification stamps, compact checkpoints, lease scope checks, cross-family diff judging, squash landing, and handoff closing.

Implements: M20 · Spec: `SPEC-fyr-delivery`

- **Interfaces:** `gate.Verify` (`verify.go`, `verify_multistack.go`) supports root `go.mod`, `go.work`, explicit safe `--test <cmd>`, and stack-agnostic git tree digests in `.agents/scratch/verify.stamp` (`0600`). `gate.Gate` verifies `Files:` leases, file modes, secret names/lines (`path:line (<needle-class>)`), numstat caps, commit trailers, and optional `--judge` (single-judge or opt-in 3-sandbox `--judge-panel` via `EvaluateJudgePanel` in `judge_panel*.go`: 3 parallel `RunJudgePrint` sandboxes, `2/3` default or `3/3` consensus, `MaxPanelTries = 2`, distinct explicit `--judge-models`, `denied_actions` PASS veto, sanitized reasons, fenced peer rationales on retry round 2, and `0600` `O_NOFOLLOW` dissent artifacts under `.agents/scratch/agents/` on `ESCALATE`, `ADR-001`/`ADR-002`). Before model resolution or launching any judge sandbox, `readGateJudgeDiff` (`internal/gate/judge.go`) hard-refuses diffs over `96 KiB` at preflight (zero new CLI flags).
- **Checkpoints (`internal/gate/checkpoint.go`, `internal/trail/compact_ledger.go`):** `gate.SaveCheckpoint`, `ShowCheckpoint`, and `ClearCheckpoint` manage redacted `0600` compact-recovery ledgers (`<= 2048 B`), labeled in `.gc-manifest.json` for expiry cleanup. Saving arms `planned_compact_gen` in `search.db`.
- **Intent checks (`internal/gate/intent_check.go`, `internal/gate/intent_prompt.go`, `internal/gate/intent_snapshot.go`):** `gate.CheckIntent` caches dirty-tree verdicts in `.agents/scratch/intent-check.stamp`. `--base`/`--target` branch runs write no stamp.
- **Intent payloads & metrics:** Prompts cap diffs at `96 KiB` and total input below `120 KiB`. `RecordVerdict` writes `metrics.db` `judge_verdicts` via callback.
- **Landing & close:** `gate.Land` squash-merges in a scratch worktree, runs `Verify` and optional `--judge`, fast-forwards clean `main`, and deletes the branch. `gate.Close` validates `/fyr-release` (and legacy `/fyr-preflight`) tag directives (`close_guard.go`), removes the active conversation's compact ledger, writes one `handoff` embedding `## Verification Digest`, and CLI `fyr close` syncs `DREAM.md`/`TODO.md` and appends `brain.db` `activity_log` (`ADR-549`). Both `fyr verify` and `fyr close` (`cmd/fyr/verb_gate.go`) run a post-success fail-open incremental index refresh on clean trees (`ADR-030`).
- **Auto-handoff spawn (`internal/gate/spawn.go`, `spawn_guards.go`, `spawn_model.go`):** `gate.Spawn` orchestrates `fyr continue spawn` (`ADR-004`). It validates loopback env, input (`--handoff`, `--prompt-file`, or stdin), clean tree (or guarded `--allow-dirty` with stored handoff or compact ledger), hop cap (`max_hops`, default `6`), double-spawn and stall detection (`HEAD` + open-plan checkbox digest + dirty SHA), worker/release guards, secret-path refusal + M12 redaction, explicit model resolution (`inherit` via RO `search.SessionLastModel` -> catalog `planner` pick, never `"flash"`), and optional parent archival.
- **Errors & dependencies:** Refusals wrap `gate.ErrRefused` (exit `2`); failures wrap `gate.ErrFailed` (exit `1`); `SpawnError` maps exit `2` (usage), `3` (manual fallback), and `4` (guard refusal). Persists judge verdicts via callback without SQLite.

## T21 — Models catalog and quota picker

Maintains `~/.config/fyr/models.json`, user-owned `models-policy.json` and `models-overrides.json`, cached Rank snapshots, quota pools, calibrated context knees, and policy-backed role selection.

Implements: M21 · Spec: `SPEC-fyr-model-routing-policy` · Guide: [Workflows & Build Control](features/workflows-and-build-control.md)

- **Catalog & metadata merge:** `RefreshCatalog` runs `agy models` and `1 MiB` `agy changelog` inside `0700` isolated `probeWorkDir()` (`Setsid: true`, `ANTIGRAVITY_*` stripped) with zero outbound network calls. `metadata.go` (`EnrichCatalogMetadata`) applies canonical `class` (`frontier|fast|light|unknown`) plus a derived backward-compatible JSON `tier` mirror under strict 4-layer precedence: `models-overrides.json` (`overrides.go`: `0600`, `os.OpenRoot`, `64 KiB` cap, strict unknown-field decode, exact ID over stem lookup, preserved across `uninstall` and `fyr gc`) > curated Antigravity defaults (`helium`/`hydrogen` `fast`, `neon`/`carbon`/`argon` `frontier`, `512K` context for `neon`/`helium`, gen-4 parity for `gemini-helium-*`) > cached Rank snapshot > `unknown` fallback (zero static `avoid_for` on fast/unknown models; `ADR-007`, `ADR-008`). `LoadCatalog` re-enriches pre-upgrade (`!MetadataResolved`) entries with zero network calls. `fyr models --bench` runs `45s` sanity probes (`--runs 1..5`, writing `bench` trials).
- **Rank feed & offline guards:** `rank_feed.go` and `rank_cache.go` fetch read-only HTTPS JSON from `https://llmleaderboard.com/api/{changes?limit=1,models/comparison,rank-index}` (never `/api/subscriptions`, zero auth/user/project data) with `If-None-Match` ETag `304` skipping, `8s` timeouts, `4 MiB` response caps, same-host HTTPS redirects, deterministic multi-provider deduplication, coding-weighted cold-start priors (`[0.55, 0.85]` when `>= 2` non-null coding components exist), and `0600` atomic cache writes (`models-rank-cache.json`) with 24h TTL and failure backoff. Refreshes run only on interactive `fyr models`/`--explain`/`--refresh` and `fyr auto`, never in `--pick` (warm or cold) or `< 250 ms` hooks, and skip on `--offline`, `FYR_OFFLINE=1`, or `models-policy.json` `rank_feed: "off"`.
- **Policy & scoring:** `policy*.go` enforces `models-policy.json` (`0600`, `os.OpenRoot`, `flock`, preserved across `uninstall`): `disabled_families`, `disabled_models` and `allowed_models` globs, `rank_feed` (`auto`|`off`), fail-closed `EvaluateModel` (`ModeInteractive`/`ModeHeadless`), `CheckPolicyForHome` (`fyr models policy check`), `failover_policy` (`"strict"` default), `diversity_mode` (`cross_family`, `cross_subfamily`, `none`), `quota_shedding` (`40%/20%`), and hybrid `role_preferences` (`model`, `fallback_models`, `subfamily`, `effort`) (`ADR-006`, `ADR-007`). `scoring.go` and `catalog_ranking.go` combine `ExternalPrior` (override-pinned against peer overwrite; Rank prior yielding to empirical peers once `sumN >= PriorStrength`), decayed efficiency fallback, Empirical-Bayes (`PriorStrength = 4.0`), UCB (`0.04`/`0.06`), and headroom penalties. `policy_suggest*.go` provides read-only stratified `fyr models policy suggest` (`KEEP`/`SWITCH`/`DOWNSHIFT`/`ENABLE`/`DISABLE`). `PickRoleFromCatalogForHome` serves `< 50 ms` warm role-only picks (`--tier` is a deprecated no-op) with `--caller-family` and `--caller-model`; `panel.go` (`PickPanelFromEntriesWithPolicy`, `ResolveRolePanelWithOptions`) selects 3 diverse role-only seats (`--panel 3`, distinct `(family, subfamily)` first). `CalibratedContextKnee` and `ContextKneeTokensForHome` set knees at `60%`, capped at `180k`/`300k` degradation onset.
- **Dependencies:** `internal/harness` and `internal/trail` only (`TestModelsPackageDeps`; no SQLite).

## T22 — OS-native isolation (`internal/isolate`)

Confines evals, cross-family judges, and autonomous workers using Linux Landlock/namespaces and macOS Seatbelt.

Implements: M22 · Spec: `SPEC-fyr-eval`, `SPEC-fyr-model-routing-policy` · Guides: [Eval & Isolation](features/eval-and-isolation.md), [Dream & Auto](features/dream-and-auto.md)

- **Confinement:** Linux uses Landlock ABI v3–v5 with `CLONE_NEWUSER|CLONE_NEWNS|CLONE_NEWPID` (plus `CLONE_NEWNET` when `Network: false`) and private `/proc` + `/dev/pts`. macOS uses Seatbelt `sandbox-exec` with `pseudo-tty` and blocked host Mach services. Fails closed when unavailable.
- **Runners & subpackages:** Splits `ACPClient` (`internal/isolate/acp`), credential scans (`internal/isolate/creds`, including bounded `256 MiB` large-SQLite scanning in `creds_sqlite_large.go`), and `RunWorker` (`internal/isolate/worker`) from core confinement. Also provides `Box`, `Command`, `StageModelsPolicy` (opt-in `0400` staging), and `RunJudgePrint` with `OutsideCheckout`, OAuth (`0600`), caller-model diversity, and post-run checks. `baseSandboxEnv` exports `FYR_NO_AUTO_GC=1`, `FYR_NO_AUTO_INDEX=1`, and `FYR_OFFLINE=1`, `PrepareSelf` stamps `.fyr-gc.json` (`owner_pid`, `1h` TTL), and `TestMain` removes `/tmp/fyr-isolate-bin-*` on exit. `Box.agyEnv` (`internal/isolate/env.go`) propagates validated non-interactive `FYR_EVAL_MODEL`, while `FyrEnv` strips it from host `fyr` calls. `RunJudgePrint` supports `JudgeExecOptions.JSONSchema`, `IntentVerdictSchema`, and strict `ParseIntentVerdict`. Under `SkipStores`, `auditStoreEntry` skips non-symlink `~/.config/fyr/audit/<slug>-<8hex>` working state while keeping symlinks and stray entries watched.
- **Dependencies:** `internal/harness`, `internal/models`, and `internal/trail` (`TestIsolatePackageDeps`; stdlib and raw Linux syscalls only; no SQLite).

## T23 — Out-of-band hang inspector (`internal/watch`)

Detects stalled sessions, interactive prompts, and near-limit subagents in `< 25 ms` without invoking an LLM.

Implements: M23 · Spec: none (CLI contract in `fyr help watch`; ADR-526, ADR-534)

- **Interfaces:** `watch.Check` opens `.agents/scratch/search.db` read-only (`mode=ro`, `query_only=ON`, `OpenCopy` fallback on lock) and checks live processes via Linux `/proc` or macOS `ps`.
- **Findings & errors:** Emits `INTERACTIVE_WAIT` (including OpenSSH prompts), `STUCK_NO_PROGRESS`, and `BUDGET_NEAR_LIMIT` (`>= 80%` of `40`/`120` calls). Invalid `--conv` exits `2`; findings exit `1`; absent stores degrade cleanly. Imports no SQLite driver directly.

## T24 — Foreground in-memory web preview

Serves pre-rendered HTML, JSON, DOT, and Markdown assets over loopback HTTP behind a random URL token.

Implements: M24 · Spec: `SPEC-fyr-graph`, `SPEC-fyr-metrics` · Decision: ADR-528

- **Interfaces & security:** `webpreview.Serve` and `NewHandler` bind `127.0.0.1:0` (warning on non-loopback `--listen`), verify a 128-bit `crypto/rand` `/<token>/...` path in constant time, allow only `GET`/`HEAD` (`405`), block traversal (`404`), send strict offline CSP and `nosniff`/`DENY`/`no-store`, and perform zero disk I/O or cookies. `listenNetwork` selects `tcp4` for literal IPv4 `--listen` hosts (keeping `0.0.0.0` off dual-stack `[::]`) and `tcp` otherwise.
- **Dependencies:** Go stdlib only (`TestWebPreviewPackageDeps`).

## T25 — Repository AST and telemetry constellation

Builds pure-Go, stdlib-only AST and telemetry graphs rendered as offline HTML, JSON, DOT, or Markdown.

Implements: M25 · Spec: `SPEC-fyr-graph` · Decision: ADR-528

- **Interfaces & security:** `graph.Build`, `RenderHTML`, `RenderJSON`, `RenderDOT`, `RenderMarkdown` (including `## Contract Boundaries` and `## Historical Co-Change` tables from `Input.Boundaries` and `Input.GitCoChange`; `ADR-030`), and `WriteFile` (`0600`, `O_NOFOLLOW`, `--force` to overwrite). Embedded JS stays `<= 400` LOC per file with zero DOM-XSS sinks, escaped JSON (`</`, `<!--`, `-->`), and split `HiddenCouplingEditPairs`/`HiddenCouplingReadPairs`.
- **Dependencies:** Go stdlib only (`TestGraphPackageDeps`; zero SQLite).

## T26 — Offline portable state bundles (`internal/state`)

Exports and imports SHA-256-verified `.zip` bundles of project trails and sanitized telemetry.

Implements: M26 · Spec: `SPEC-fyr-delivery`, `SPEC-fyr-sim` · Decisions: ADR-531, ADR-533, ADR-534

- **Interfaces & security:** `state.Export` and `state.Import` use stdlib `archive/zip` with atomic `0600` writes for `manifest.json`, `brain_records.ndjson`, `metrics_sanitized.ndjson` (including `orchestration_runs`), and opt-in `sim_ledger.ndjson` (`--include-memory`). Pre-DB validation rejects symlinks, traversal, duplicates, `> 4 MiB` manifests, SHA-256 mismatches, and schemas `brain > 7` (`MaxBrainSchema = 7`; `ADR-549`) or `metrics > 16`, while preserving `operator` immutability and `v4`–`v6` / `v12`–`v15` compatibility. `state.Import` dry-runs and schema-checks `metrics.db` before mutating `brain.db`. `brain.ImportStateWithSIM` merges brain and SIM rows inside one atomic transaction.
- **Dependencies:** `internal/brain`, `internal/metrics`, `internal/harness`, and `internal/trail`.

## T28 — Automatic conversation retention (`internal/conversations`)

Archives and deletes stale Antigravity conversations in two stages through Antigravity's loopback `ConversationService` API.

Implements: M28 · Spec: `SPEC-fyr-conversations` · Decision: ADR-538 · Guide: [Dream Consolidation & Auto Mode](features/dream-and-auto.md)

- **Config & files:** `retention.json` (`0600`) stores `enabled`, `archive_after` (`2d`), `delete_after` (`14d`), `hook_interval` (`1h`), and per-run caps (`25`/`25`).
- **State & locks:** `~/.config/fyr/retention/` holds `retention.lock` (`flock`), `state.json`, and `retention.log` (`30d` prune). `fyr uninstall` preserves both paths.
- **Safety & readiness:** Protects running, current, pinned, starred, `keep`/`no-prune`, and `#1` latest conversations per project. Checks read-only `metrics`, `search`, `dream`, and `auto` watermarks.
- **CLI & hook trigger:** `cmd/fyr/verb_conversations.go` serves `on`, `off`, `status`, `prune`, and `log`. `SessionStart` spawns a throttled child (Path A) or emits a 1-line notice (Path B).
- **Loopback client & deps:** Accepts `127.0.0.1`, `[::1]`, or `localhost` only with strict pagination caps, `CreateConversation` (`Creator`, `ErrSandboxBlocked`, CSRF scrubbing), and stdlib HTTP (`internal/harness`, `internal/trail`; zero SQLite).
- **Continuation store (`continuation_config.go`, `continuation_chains.go`):** Strict `0600` `~/.config/fyr/continuation.json` (per-project opt-in, global `off` kill switch, `max_hops` `1–20` default `6`, `model_policy` `inherit`/`pick`/`explicit`) plus `no-auto-handoff` sentinels and `flock`-locked `~/.config/fyr/continuation/{chains.json,continuation.lock,continuation.log}` preserved across `uninstall` (`ADR-004`).

## T29 — Disposable-file garbage collection (`internal/gc`)

Sweeps explicitly labeled expired scratch, eval, SQLite, and temp artifacts without deleting unlabeled user files or durable stores.

Implements: M29 · Spec: `SPEC-fyr-gc` · Decision: ADR-005 (CLI contract in `fyr help gc`)

- **Labels & pins (`label.go`, `scratch_file.go`):** Strict `0600` `.fyr-gc.json` markers (`dir`, `children`, or `strip`; `<= 8 KiB`) and `flock`-locked `.agents/scratch/.gc-manifest.json` (`<= 256 KiB`) declare disposable TTLs. `.fyr-keep` pins, `"keep": true` manifest entries, `IsProtectedConfigEntry` (including `models-overrides.json`), and `IsProtectedScratchBase` (including `index.lock` and `index-hook.stamp`; `ADR-030`) override every sweep.
- **Config & state (`config.go`, `files.go`):** `~/.config/fyr/gc.json` (`0600`, `<= 4 KiB`) stores `enabled` (default ON), `hook_interval` (`24h`), `grace_window` (`15m`), `keep_eval_runs` (`3`), and `eval_homes`. `~/.config/fyr/gc/` holds `gc.lock`, `state.json`, and `30d` `gc.log`; `fyr uninstall` preserves both paths. Kill switches: `~/.config/fyr/no-gc`, `.agents/scratch/no-gc`, and `FYR_NO_AUTO_GC=1`.
- **Safety & sweeping (`safety*.go`, `sweep*.go`):** Verifies ancestor chains via `os.OpenRoot` and `Lstat`, unlinks in-tree symlinks without following, and honors recursive mtime grace windows, live `owner_pid`, `release.lock`, and `auto.lock`. `MaxMtimeRecursive` enforces depth cap `64` (`MaxMtimeDepth`, aligned with `gcMaxRemoveDepth`) and fails closed on overflow. Discovers `<home>/.config/fyr/eval/` and `<home>/.config/fyr/dev/*/.config/fyr/eval/` while keeping newest `keep_eval_runs`.
- **Adoption & triggers (`adopt.go`, `status.go`, `format.go`):** `fyr gc adopt` labels only a closed allowlist of legacy `fyr` shapes across `project`, `eval`, and `tmp`. `SessionStart` spawns one throttled detached `fyr gc run --from-hook` child; `fyr auto` runs daily in `finishSweep`.
- **Dependencies:** `internal/harness` and `internal/trail` only (zero SQLite; DB compaction runs via callback to M8).

## Data model

Maps every persistent store, cache, report artifact, and transfer bundle to its governing specification.

<details>
<summary>Persistent stores, caches, reports, and transfer bundles (34 entries)</summary>

| Store | Kind | Holds | Reference |
|---|---|---|---|
| `DREAM.md` | Projection | Deterministic projection of queued global proposals (`# DREAM` + fenced `## Auto / Proposals`; empty when `0` queued) | `PRD.md` R7, `ADR-548` |
| `TODO.md` | Contract | Single active-work index (`Now`, `Next`, `Backlog` only) | `PRD.md` R7, `ADR-541`, `ADR-548`, `ADR-549` |
| `ROADMAP.md` | Contract | Planned future features and epics not yet in `TODO.md` (no active `PLAN-*`) | `PRD.md` R7, `ADR-549` |
| `docs/` | Human docs | Timeless human project explanations and routines (`docs/README.md`, `docs/deploy.md`, never agent trail) | `PRD.md` R7, `ADR-547`, `ADR-549` |
| `~/.config/fyr/brain.db` | Store | Project trail (`repo_id`), reverse-chronological `activity_log`, memory, global queues, and SIM ledger (`v7`) | `SPEC-fyr-record`, `SPEC-fyr-sim`, `ADR-549` |
| `.agents/trail.jsonl` | Export | Project trail NDJSON snapshot (`fyr record export` / `sync`) | `SPEC-fyr-record` |
| `~/.config/fyr/metrics.db` | Store | Shape-only sessions, trials, vets, waves, ratings, verdicts, digests, orchestration (`v16`) | `SPEC-fyr-metrics`, `SPEC-fyr-sim` |
| `.agents/scratch/search.db`, `~/.config/fyr/search.db` | Cache | AST-aligned FTS5 chunks, `symbols`/`sym_refs`, `git_cochange*`, `read_ledger`, `session_meta`, `vet_history`, `co_activity`, `watchdog_ring` (`v17`, `auto_vacuum=INCREMENTAL`, bounded GC) | `SPEC-fyr-ast-retrieval`, `SPEC-fyr-pre-hook-coordinator`, `ADR-005`, `ADR-030` |
| `.agents/scratch/index.lock`, `.agents/scratch/index-hook.stamp` | Cache | Protected `O_NOFOLLOW` `flock` lock and `30s` debounce stamp for detached `fyr index --from-hook` refreshes | `PRD.md` R3, R7, `ADR-030` |
| `.agents/scratch/verify.stamp` | Cache | Tree-hash stamp (`0600`) written by `fyr verify` for `Stop` and `fyr close` | `SPEC-fyr-delivery` |
| `.agents/scratch/intent-check.stamp` | Cache | Intent verdict stamp (`0600`, `<= 16 KiB`) written by dirty-mode `fyr check-intent` for Tier 1 hooks | `SPEC-fyr-pre-hook-coordinator` |
| `.agents/scratch/compact-ledger-<convID>.md` | Cache | Redacted `0600` compact-recovery ledger (`<= 2048 B`) written by `fyr checkpoint save` for rehydration | `SPEC-fyr-pre-hook-coordinator` |
| `.agents/scratch/auto-input/` | Cache | Redacted `fyr auto` disk-tree evidence (`INDEX.md`, `memory.md`, `proposals.md`, `sim.md`, `telemetry.md`, `conversations/*.md`) for `harness-edit`/`distill` workers | `ADR-003`, [Dream & Auto](features/dream-and-auto.md) |
| `.agents/scratch/release.lock` | Cache | Regular non-symlink lock (`2h` TTL; legacy `preflight.lock` dual-read) suppressing `fyr auto`/`dream` `DREAM.md`/`TODO.md` sync during `/fyr-release` | `PRD.md` R3, `ADR-543`, `ADR-546`, `ADR-548`, `ADR-549` |
| `~/.config/fyr/reports/YYYY-MM-DD-daily-metrics.html` | Report | Write-once daily HTML usage report (`0600`, `O_EXCL`) | `SPEC-fyr-metrics` |
| `~/.config/fyr/reports/latest-daily-digest.json` | Report | Latest fail-open `DailyDigest` JSON (`0600`, `<= 64 KiB`) | `SPEC-fyr-metrics` |
| `.agents/scratch/graph.html` | Report | Self-contained offline HTML AST constellation (`0600`) | `SPEC-fyr-graph` |
| `~/.config/fyr/state.json` | State | Installed file manifest for `fyr install` and `fyr uninstall` | `SPEC-fyr-delivery` |
| `~/.config/fyr/auto.json` | State | `fyr auto` switch (`enabled`), `conversation_idle` (`1h` default), and optional `paused_until` (`ADR-543`) | [Dream & Auto](features/dream-and-auto.md) |
| `~/.config/fyr/auto/` | State | `runs.json`, `auto.lock`, `auto.log`, `kickoffs/`, `drafts/`, `inputs/` | [Dream & Auto](features/dream-and-auto.md) |
| `~/.config/fyr/audit/` | Cache | External read-only audit cache (`<slug>-<hash>/`, preserved across `fyr uninstall`, skipped under `isolate` `SkipStores` with `<slug>-<8hex>` and symlink checks) | `skills/fyr-audit/SKILL.md`, `SPEC-fyr-delivery`, `ADR-542` |
| `~/.config/fyr/retention.json` | State | Opt-in conversation retention switch, thresholds (`2d`/`14d`), and hook caps (`0600`) | `SPEC-fyr-conversations` |
| `~/.config/fyr/retention/` | State | `retention.lock`, `state.json`, and `retention.log` (survives `uninstall`) | `SPEC-fyr-conversations` |
| `~/.config/fyr/continuation.json` | State | Opt-in auto-handoff continuation switch, kill switch, per-project overrides, hop cap, and model policy (`0600`; survives `uninstall`) | `SPEC-fyr-conversations`, `ADR-004` |
| `~/.config/fyr/continuation/` | State | `flock`-locked `chains.json` lineage, `continuation.lock`, and `30d` `continuation.log` (`0700`; survives `uninstall`) | `SPEC-fyr-conversations`, `ADR-004` |
| `~/.config/fyr/gc.json` | State | Auto-GC switch (`enabled`, default ON), `hook_interval` (`24h`), `grace_window` (`15m`), `keep_eval_runs` (`3`), and `eval_homes` (`0600`; survives `uninstall`) | `SPEC-fyr-gc`, `ADR-005` |
| `~/.config/fyr/gc/` | State | `flock`-locked `gc.lock`, `state.json`, and `30d` `gc.log` (`0700`; survives `uninstall`) | `SPEC-fyr-gc`, `ADR-005` |
| `.fyr-gc.json` / `.fyr-keep` | Marker | Portable `0600` directory GC label (`dir`/`children`/`strip`) and highest-precedence pin override | `SPEC-fyr-gc`, `ADR-005` |
| `.agents/scratch/.gc-manifest.json` | Marker | `flock`-locked `0600` single-file scratch GC manifest (`<= 256 KiB`) with per-entry TTL, `conv_id`, and `keep` override | `SPEC-fyr-gc`, `ADR-005` |
| `~/.config/fyr/models.json` | Cache | Live `agy models` + `changelog` catalog, canonical `class`, 4-layer metadata, `--bench`, `<= 10m` quotas (`0600`) | `SPEC-fyr-model-routing-policy` |
| `~/.config/fyr/models-policy.json` | State | User-owned routing policy (`disabled_families`, `disabled_models`, `allowed_models`, `rank_feed`, `failover_policy`, `diversity_mode`, `quota_shedding`, hybrid `role_preferences`, `0600`; survives `uninstall`) | `SPEC-fyr-model-routing-policy`, `ADR-006`, `ADR-007` |
| `~/.config/fyr/models-overrides.json` | State | User-owned persistent model metadata overrides (`class`, `speed`, `context_window`, `best_for`, `avoid_for`, `summary`, pricing, `tokens_per_sec`, `external_prior`, `0600`, `64 KiB` cap; survives `uninstall`, protected in `fyr gc`) | `SPEC-fyr-model-routing-policy`, `ADR-007`, `ADR-008` |
| `~/.config/fyr/models-rank-cache.json` | Cache | Rebuildable 24h-cached ETag-conditional `llmleaderboard.com` Rank snapshot with coding cold-start priors and backoff timestamps (`0600`, `4 MiB` cap) | `SPEC-fyr-model-routing-policy`, `ADR-007` |
| `<bundle>.zip` | Bundle | SHA-256-verified `manifest.json`, trail, sanitized metrics, optional SIM (`0600`) | `SPEC-fyr-delivery`, `SPEC-fyr-sim` |

</details>

## Testing strategy

Verification uses `go test -race`, size and lint pins, and four root-package contract tests:

- `TestFunctionLength` caps non-test functions at `50` lines (`rules/code-modularity.md`), excluding explicit `longFuncs` exceptions.
- `TestGitTestPackagesDropGitVariables` ensures every test package calling `git` strips `GIT_*` in `TestMain`.
- `TestAreasRunPatternsExist` verifies every `-run` pattern in `skills/fyr-audit/references/harness-pack.md` matches a real test.
- `TestGoModNoToolchainDirective` pins `go 1.24.4` with zero `toolchain` directive (`ADR-029`; `GO-2026-5024` wontfix).

Behavioural tests run as sandboxed `fyr eval` rows. See `GUIDE-testing` (`fyr record get GUIDE-testing`) and `AGENTS.md` § Setup commands.

## Build, run and deploy

Build and test commands live in `AGENTS.md` § Setup commands. Canonical build, install, release, update, and rollback procedures live in Git-tracked [`docs/deploy.md`](docs/deploy.md) (`ADR-547`). Host-specific standing permissions and machine notes live in `brain.db` (`DEPLOY-local`, `DEPLOY-remote`). Release policy and eval gates live in `.agents/rules/eval-and-release.md`.

## Trace

Maps every component from `SDD.md` to its technical section and primary contract tests.

<details>
<summary>Component trace matrix (M1–M29)</summary>

| Component | Section | Verified by |
|---|---|---|
| M1 | T1 | `TestRenderedContextUnderTarget`, `TestAlwaysOnContextBudget`, `TestCombinedContextAndRulesUnder13KB` |
| M2 | T2 | `TestSkillListingBudget`, `TestSkillFrontmatterDescriptionsUnder140Chars` |
| M3 | T3 | `TestAgentsInstallAsWritten`, `TestKnownToolsAreTheDerivedNames` |
| M4 | T4 | `TestEmbedHoldsOnlyTrackedFiles`, `TestFilesMatchTree` |
| M5 | T5 | `TestHarnessMap`, `TestVocabularyVerbsAndFlags`, `TestCLIDocsFresh`, `TestConversationsFullLifecycle`, `TestSessionStartRetentionPathAAndPathB`, `TestContinueOnOffStatusLifecycleAndFlags`, `TestContinueSpawnExitCodesAndMockLS`, `TestContinueSpawnPromptFileStdinRedactionAndGuards`, `TestContinueRealHomeGuardStatusAndUninstallPreservation`, `TestVerbCheckIntentExitsJSONTextCacheAndGuards`, `TestRecordSyncTodo`, `TestRecordLogCLI`, `TestCloseWritesLogAndSyncsTodo`, `TestModelsPickPanelJSONAndText`, `TestVerbModelsPolicyCheckAndModelFlags`, `TestVerbModelsHelpIncludesPolicyCheck`, `TestVerbModelsRankFeedAndOfflineCLI`, `TestVerbModelsPolicyRankFeedCLI`, `TestRefreshModelsBestEffortRankFeedPolicyAndOffline`, `TestHelpModelsDocumentsOfflineAndRankFeed`, `TestJudgePanelCLIGoldenPathAndMetricsAttribution`, `TestJudgePanelCLIDisagreementEscalation`, `TestVerbAutoSIMStatus`, `TestAutoCheckDraftsCLI`, `TestEvalExpectSkillFlagsAndRefusals`, `TestGCOnOffConfigAndCorruptRecovery`, `TestGCMarkKeepRunAndJSON`, `TestGCFromHookSafetyAndFailOpen`, `TestGCAdoptAndLogSubcommands`, `TestGCDBScopeCompactAndWAL`, `TestGCStatusAndUninstallPreservation`, `TestGCMarkProtectionDryRunParityAndJSONContracts`, `TestInstallScratchLabel`, `TestRecordBodyFileGCAndRemove`, `TestEvalCleanupPostRecordAndKeepSandboxes`, `TestStatusReportsGCLineTextAndJSON`, `TestSessionStartGCSpawner`, `TestSessionStartGC`, `TestAutoDailyGC`, `TestCloseClearsConversationCompactLedger`, `TestIndexFromHook`, `TestIndexDefaultSpawnDetachedCmd`, `TestSessionStartIndexSpawnCLI`, `TestStopIndexSpawnCLI`, `TestVerifyAndCloseRefreshIndexOnCleanTree`, `TestAutoRunOptionsWiresIndexRefresh`, `TestASTImpactCLI`, `TestGraphMarkdownBoundaryCLI` |
| M6 | T6 | `TestInstallStatusResyncUninstall`, `TestResyncRemovesOrphanedPreflightSkillAndWorkflow`, `TestUninstallKeepsModelsPolicy`, `TestLintPermissionKeysByKind`, `TestHelpUninstallNamesGCPreserved` |
| M7 | T7 | `TestAddGetEditList`, `TestBrainSchemaV6ToV7AndActivityLog`, `TestComputeMemoryValidity`, `TestSIMLedger`, `TestSIMv6AttributionAndStatus`, `TestSIMDiffJaccard`, `TestSIMAttributionEnum`, `TestSIMStatusSummary`, `TestSyncRepoTodoAndLog`, `TestResumeCompactAndFull`, `TestResumePartialScaffoldAdvisory`, `TestResumeDesignSummary`, `TestRecordGetTocAndSection`, `TestOpenReadOnlyBounded` |
| M8 | T8 | `TestSearchRanksARecordAboveAFile`, `TestBuildContextSliceAndBudget`, `TestRunHookPreToolUseAndStop`, `TestConversationWorkspaceRootResolution`, `TestListOrphanChildConversations`, `TestListLocalRetentionRows`, `TestSchemaV12ToV13InPlaceUpgrade`, `TestSchemaV13ToV14InPlaceUpgrade`, `TestSchemaV14ToV15InPlaceUpgrade`, `TestSchemaV15ToV16`, `TestSchemaV16ToV17`, `TestSearchDBBoundedGC`, `TestCompactDBAutoVacuumMigrationAndV15Upgrade`, `TestCompactDBReclaimsDiskPages`, `TestCompactDBRefusesForeignDB`, `TestCompactionSessionMetaUpdatedAt`, `TestSessionStartGCAndTrim`, `TestSessionStartGCForwardingAndBounds`, `TestCompactLedgerCleanupAcrossAllRehydratePaths`, `TestRemoveConsumedCompactLedgerSymlinkAndManifest`, `TestChunkCodeWithSymbols`, `TestTSSymbolSpansAndArrows`, `TestPySymbolSpans`, `TestShSymbolSpans`, `TestPreToolUseGrepGuard`, `TestBuildSymbolBody`, `TestPreInvocationZeroMatchSliceEmitsEmpty`, `TestMultiWordSingleArgSearch`, `TestRetrievalQualityAndTokenBudget`, `TestScanTranscriptStateExactTokensResetAndColdRebuild`, `TestSessionLastModelAndRole`, `TestMidTurnPreCompactDue`, `TestMidTurnPreCompactAutoContinueCues`, `TestContextKneeAutoContinueCue`, `TestDedupContextKneeWarningWithAutoContinue`, `TestChurnBreakerSameFileAndReset`, `TestChurnBreakerEditFailThrash`, `TestWorkerLeaseDrift`, `TestMidTurnCompassIntentDriftAndBounds`, `TestMidTurnCompassScopeAndMilestone`, `TestStopIntentDriftLifecycle`, `TestPreInvocationWakeupSkipsReinjection`, `TestTurn2DedupSliceAndImprovedPrompt`, `TestCompassGenerationBucketAndReadOnlySuppression`, `TestClampBrainStepOutputAndWideDocRange`, `TestSmallFileUnchangedAdvisoryVsLargeFileHardDeny`, `TestV11LeanReleaseAndAdvisoryCoordinator`, `TestSessionStartPartialScaffoldAdvisory`, `TestSwarmAndSubagentPolicyRoutingAndCrossSubfamilyNotice`, `TestClassifyModelNudgeReleaseEffortOneShot`, `TestFastExecutionModelForHome`, `TestClassifyModelNudge`, `TestSwarmEvaluateSingleModelPolicyPreferences`, `TestFlashAliasActiveCatalogEntryAndPolicy`, `TestBashCreateConversationCurlHardening`, `TestBashEnvOperandRelayAndGuardUnwrap`, `TestHookWorkflowDualScriptKeysAndGuardedRemediationHints`, `TestDSNReadOnlyWithBusyTimeout`, `TestHookBoundedSQLiteLockDegradation`, `TestMineIncrementalInitialAndIncremental`, `TestMineIncrementalFiltersBulkVendorLockfilesAndMerges`, `TestMineIncrementalForcePushResetAndEdgeRepos`, `TestMineIncrementalCapForcesReset`, `TestMineIncrementalCommitPrefixFilenameNoSpoofing`, `TestDirectionalProb`, `TestGitCoChangeHints`, `TestBoundaryRoutes`, `TestBoundaryEnvAndSQL`, `TestBoundaryDocs`, `TestIndexHookLockDebounceAndSymlinkSafety`, `TestRefreshRegisteredProjects`, `TestSessionStartIndexSpawn`, `TestStopIndexSpawn`, `TestASTImpactDecayBoundariesAndFlatGitCoChange`, `TestASTImpactDiffModes`, `TestASTImpactExactPathNoSuffixCollisionAndSecretFilter`, `TestPreToolImpactCapsule`, `TestStopImpactGapAdvisory`, `TestImpactSentinelGC`, `TestReadHeadSHAFastValidationAndSymlinkRefusal` |
| M10 | T10 | `TestAgyIngestShape`, `TestTrajectoriesLineageAndAnomalies`, `TestCompactionPlannedVsEmergency`, `TestOrchestrationRunsCRUD`, `TestIngestedThroughLookupAndReadOnly`, `TestOpenReadOnlyBounded`, `TestRecordTrialTokensAndBackfill`, `TestRunModelsExcludesSubagents`, `TestEvalsRollsUpWorkflowChildren`, `TestPolicyEvidenceTier1StratifiedAndSimpsonIsolation`, `TestPolicyEvidenceTier2SeparateJudgeVsWorkerCredit`, `TestLoadPolicyEvidenceROReadOnlyAndSymlinkRefusal`, `TestRenderMarkdownReportPolicySuggestPointer`, `TestJudgePanelMetricsV15Migration`, `TestJudgePanelMetricsV15AttributionSplit`, `TestJudgeVerdictsExcludeSandboxSmoke`, `TestSchemaV15ToV16`, `TestReportAutonomyHarness2Telemetry`, `TestExportSanitizedStateTransactionalSnapshot`, `TestExportSanitizedStateUnixSecondsSinceFilter` |
| M11 | T11 | `TestRunIngestsMetricsFirst`, `TestAllConversationsRatedWithoutRegistration`, `TestProjectWatermarkLookupAndNormalization`, `TestProposalDedupeClosedAndMemory`, `TestTodoLogSyncCleanVsDirtyGitBehavior`, `TestTodoLogSyncSkipsOnPreflightLockAndActiveSession`, `TestDreamResolveModelHonorsPolicyAndDreamerRole` |
| M12 | T12 | `TestRedactShapes`, `TestEveryNeedleHasAShapeAndANearMiss`, `TestRedactSurgicalFalsePositiveBoundaries`, `TestFirstNeedleReturnsSafeClassNames` |
| M13 | T13 | `TestSuiteHarness`, `TestSuiteChecks`, `TestEvalRefusesItsHome`, `TestEvalTokenGuardsAndFormatting`, `TestEvalVerbModelEnvPropagation`, `TestValidateSkillSlug`, `TestCheckSkillLoadedStructuredToolKeys`, `TestRunExpectSkills`, `TestCleanupTrialSandboxPassAndSymlinks`, `TestCleanupTrialSandboxFailAndErrorStrip`, `TestCleanupTrialSandboxKeepSandboxes`, `TestCleanupTrialSandboxMustFailRefusals`, `TestPruneEmptyRunDirs` |
| M14 | T14 | `TestDocsRuleVerbs`, `TestTracesRule`, `TestDocsStyleAndAgentsBudget`, `TestTodoSyncCheck`, `TestScaffoldDocsCheck`, `TestSymbolCitationVerification`, `TestCleanRoomDeployAdvisory`, `TestEvalOverfitCheck`, `TestCheckBoundaryRouteDrift` |
| M15 | T15 | `TestCommandIgnoresRepositoryVariables`, `TestRootIsTheWorkTreeTop`, `TestIntentStampReadWriteAndRefusals`, `TestIntentStampLiveOnDisk`, `TestLeaseParseNormalizeAndMatch`, `TestMissingScaffoldDocs`, `TestIsEnforcedScaffoldRepo`, `TestHasLegacyLogFile`, `TestReplaceDreamProposalsBlock`, `TestReplaceTodoProposalsBlock`, `TestValidateTodoAndDreamFiles`, `TestHasHarnessTree`, `TestNormalizeProposalTokensAndSimilarity` |
| M19 | T19 | `TestAutoOnWritesTheConfigAndTheTimer`, `TestKickoffRubricAndAsks`, `TestEvalGate`, `TestAutoEnabledMissingValidAndCorrupt`, `TestProjectRetroWatermarkMissingValidAndCorrupt`, `TestProposalDedupeClosedAndMemory`, `TestTodoLogSyncCleanVsDirtyGitBehavior`, `TestAutoPauseAndResume`, `TestAutoVerbPauseAndResume`, `TestAutoPickModelHonorsPolicyAndFailsClosed`, `TestAutoDiskTreeStaging100KiBCorpusAndCleanup`, `TestAutoCheckDrafts`, `TestSIMManifestCue`, `TestAutoApplyVerifyRejectsEvalOverfit`, `TestAutoEvalGateRejectsUnloadedSkillTie`, `TestAutoPreEvalDupDiffShortCircuit`, `TestAutoBackgroundRunHarness2Telemetry`, `TestAutoDailyGC`, `TestAutoIndexRefresh` |
| M20 | T20 | `TestVerifyHappyAndMustFail`, `TestVerifyGoWorkSafeTestCmdAndNonGoDigest`, `TestLandCloseCheckpointNonGoStackAgnosticStamp`, `TestGateChecksAndMustFail`, `TestGateSecretsSurgicalFalsePositivesAndClassDiagnostic`, `TestGateJudgeWorkerModelCallerCrossSubfamily`, `TestGateJudgeOversizedDiffPreflight`, `TestGateJudgeOversizedDiffRefusesBeforeModelResolution`, `TestLandAndCloseE2E`, `TestSaveCheckpointAutoHarvestAndStamp`, `TestCheckpointCLISaveShowClearAndJSON`, `TestCheckpointGCLabelingAndFailOpen`, `TestCloseCleansUpCompactLedger`, `TestCheckIntentResolutionAndTier`, `TestCheckIntentCleanCacheAndForce`, `TestCheckIntentBranchIsolationVerdictsAndRefusals`, `TestCheckIntentWorkerModelCallerCrossSubfamily`, `TestJudgePanelConsensusMatrix`, `TestJudgePanelDissentArtifactSymlinkRefusal`, `TestJudgePanelDissentArtifactEnsuresAgentsGCMarker`, `TestJudgePanelLandIntegration`, `TestSpawn`, `TestSpawnGuards`, `TestSpawnModel` |
| M21 | T21 | `TestModelsPackageDeps`, `TestModelCatalogRefreshAndRoute`, `TestEffectiveContextBudgetAndKnee`, `TestModelsPreferNonXHighForVerifierAndMechanical`, `TestVerbModelsPickNonXHighForVerifierAndMechanical`, `TestPolicyLoadSaveResetStrictValidation`, `TestPolicyEvaluateModel`, `TestCheckPolicyForHomeCatalogErrorsAndModelIDRe`, `TestPolicyRoutingDiversityPreferencesAndShedding`, `TestColdStartHyperPriorExploreBonusNonXHighSkewAndBenchCalibration`, `TestSuggestPolicyAllFiveActionsAndSampleFloor`, `TestSuggestPolicySimpsonsParadoxTrapAndDisjointLabels`, `TestSuggestPolicyFallbackOnlyRolePreferenceLifecycle`, `TestVerbModelsPolicyCLIAndBenchRuns`, `TestVerbModelsPolicySuggestCLIAndReportPointer`, `TestPickPanelHierarchyAndPolicies`, `TestRankFeedRefresh200And304AndDedupe`, `TestRankFeedDedupeOrder`, `TestRankFeedFailOpenAndRedirectSecurity`, `TestRankFeedOffline`, `TestComputeCodingPrior`, `TestClassifyCostTier`, `TestRankCacheDueAndBackoff`, `TestRankCacheSaveLoadSymlinkOversizedAndLookup`, `TestOverridesLoadValidAndNormalization`, `TestOverridesFilesystemSecurity`, `TestOverridesStrictJSONRefusals`, `TestOverridesFieldBoundsRefusals`, `TestOverridesCanonicalClassAndLegacyTierAlias`, `TestUnknownModelFallback`, `TestCuratedDefaults`, `TestContextWindowCuratedDefaults`, `TestCanonicalClassAndZeroStaticAvoidFor`, `TestMetadataPrecedence4LayersAndRefresh`, `TestLoadCatalogReenrichesLegacyEntries`, `TestExternalPriorPrecedenceAndEmpiricalDominance`, `TestHeliumVersionParity`, `TestCatalogFormattingClassAndExplain`, `TestPolicyRankFeed`, `TestPolicyExcludesRankModels`, `TestPolicyExcludesHighExternalPriorBeforeRanking` |
| M22 | T22 | `TestIsolateLandlockDeniesOutsideWrite`, `TestSeatbeltProfileRender`, `TestStageModelsPolicyConfinementAndOptIn`, `TestWorkerJudgeCallerModelCrossSubfamilyAndPolicyStage`, `TestRunJudgePrintConfined`, `TestRunJudgePrintCustomSchema`, `TestParseIntentVerdict`, `TestAgyEnvEvalModelPropagation`, `TestEvalModelValidationRefusesInvalidAndInteractiveOnly`, `TestPrepareSelfGCMarker`, `TestBaseSandboxEnvDisablesAutoGC`, `TestBaseSandboxEnvDisablesAutoIndex`, `TestBaseSandboxEnvSetsOffline` |
| M23 | T23 | `TestWatchCheck`, `TestV910WatchReadOnlyLivenessAndOpenSSH` |
| M24 | T24 | `TestGenerateToken`, `TestNewHandlerRejectsPathTraversal`, `TestListenNetwork`, `TestWebPreviewPackageDeps` |
| M25 | T25 | `TestGraphEscapingXSS`, `TestGraphDOTAndMarkdown`, `TestGraphMarkdownBoundaryAndCoChange`, `TestGraphPackageDeps` |
| M26 | T26 | `TestExportDefaultExcludesMemoryAndWritesAtomic0600Manifest`, `TestStateSIMRoundTrip` |
| M28 | T28 | `TestValidateLoopbackAddress`, `TestHTTPClientContractAndErrors`, `TestCreateConversationContractAndValidation`, `TestCreateConversationSandboxErrorsAndNoCSRFLeak`, `TestConfigLoadSaveStrict`, `TestContinuationConfigStrictDecodeAndBounds`, `TestContinuationConfigPrecedenceAndSentinels`, `TestContinuationChainsPersistenceLookupAndPrune`, `TestContinuationChainsLockLogAndSymlinkRefusal`, `TestAcquireLockNonBlocking`, `TestPruneSafetyAndGroupingMatrix`, `TestPruneReadinessMatrix`, `TestPruneCascadeOrphansCapsDryRunAndFlags`, `TestVerbsOnOffStatus`, `TestHookHelpers`, `TestConversationsGuardsAndRefusals`, `TestConversationsAutoOnVsOffReadiness`, `TestConversationsStatusAndUninstallPreservation` |
| M29 | T29 | `TestGCConfigParseSpanAndDefaults`, `TestGCConfigLoadSaveStrict`, `TestGCConfigKillSwitch`, `TestGCLockAndStateAndLog`, `TestGCHookThrottleAndDaily`, `TestGCLabelDirMarker`, `TestGCLabelManifest`, `TestGCLabelEnsureAgentsMarker`, `TestGCPinPathAndIsPinned`, `TestGCProtectedAllowlists`, `TestProtectedScratchBase`, `TestGCRemoveSafe`, `TestGCSafetyMtimeAndPIDAndUID`, `TestGCLocksSafety`, `TestGCStatusAndFormatting`, `TestGCSweepRunGuardsAndHooks`, `TestGCSweepEvalTmpAndDB`, `TestGCEvalDeepAndModeSafety`, `TestGCTmpSymlinkResolution`, `TestGCSweepProjectAndSafety`, `TestGCSweepProjectSafetyRegressions`, `TestGCAdoptClosedAllowlist`, `TestGCAdoptSecurityRegressions` |

</details>
