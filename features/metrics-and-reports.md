# Telemetry, Trajectories & Economist Usage Reports

`fyr metrics` and `fyr report` capture the structural shape of Antigravity sessions in `~/.config/fyr/metrics.db` (`internal/metrics`). They track token economics, context knees, second-brain leverage, subagent anomalies, and eval pass rates. Telemetry never stores prompts, source code, or raw file paths.

## Privacy-first telemetry pipeline

`fyr metrics ingest` reads Antigravity transcripts, `.agents/scratch/search.db` (`vet_history`, `read_ledger_stats`), wave status files, and `fyr eval` outcomes into `~/.config/fyr/metrics.db`. Ingest normalizes every shell verb and replaces file paths inside `steps` with salted hashes (`"r:"` ranged, `"f:"` full). Because `metrics.db` contains zero prose, `fyr uninstall` leaves it safely behind as long-term history (`PRD.md` R4).

```mermaid
flowchart LR
    agyConv["Antigravity transcripts\n(tokens, tools, timestamps)"] --> ingestCmd["fyr metrics ingest"]
    searchDB[".agents/scratch/search.db\n(vet history, read ledger)"] --> ingestCmd
    waveStatus["Work waves and eval trials"] --> ingestCmd
    ingestCmd --> metricsDB[("~/.config/fyr/metrics.db\n(shape-only, zero prose)")]
    metricsDB --> showCli["fyr metrics show / trajectory / evals"]
    metricsDB --> reportCmd["fyr report (HTML, --md, --json, --web)"]
    metricsDB --> dreamDigest["DreamTrajectoryDigest\n(shape-only dream input)"]
```

Five mechanics keep metrics accurate, private, and portable across hosts:

- **Forward-only history:** Schema migrations preserve older rows even after Antigravity transcripts expire. `fyr metrics export` writes `0600` JSONL without the `cmd_hash` salt, and `fyr state` transfers sanitized archives offline (`internal/state`).
- **Transcript mapping and joins:** Ingest (`internal/metrics/ingest/agy.go`, `agy_conversation.go`, `agy_tools.go`, `agy_denials.go`, `internal/metrics/events_join.go`) maps `step_type = 23` checkpoints to `"compaction"` steps, tags headless orchestrated workers (`agent_type`) to prevent `commit | ambiguous` collisions with main sessions, credits `fyr close` DoD closures, and joins eval `BrainHome` records. It records `impact_advisory`, `impact_gap`, and `route_drift` events from pinned protobuf fields, anchors `skillPath` to installed skill roots, merges read-only `dev/fyr-eval` trials (`OpenDevEvalFallbackRO`), and reaps stale temp copies (`SweepCopies`).
- **Normalized reliability signals:** Telemetry tracks concrete model IDs with 14-day decayed role-partitioned `ModelEvidence` and classifies judge pairings (`cross_family`, `cross_subfamily`, `same_model`, `unknown`). `IsSQLiteVerb` includes `fyr graph` alongside `fyr ast`, `fyr search`, and `fyr index`. `Search : grep` counts the first non-`cd` `grep`, `rg`, or `git grep` command. Adherence splits `ASTVerbs` from `SearchVerbs` (excluding `fyr index`), tracks `GrepBlocked`, filters `echo`/`true`/`:` noise from `TopBashVerbs`, normalizes `TargetSkill` paths, and separates `ToolErrors` from `HookDenials`. `ExtractASTSubverbs` tracks canonical `fyr ast` flags (`--contracts`, `--symbol`, `--slice`, `--skeleton`, `--affected`, `--impact`, `--impact-diff`, `--path`, `--map`) in `ASTSubverbs`. Worker subagents use a `120`-call budget cap vs `40` for audit roles (`subagentCapForRole`), and `AgentRoles` reconciles unmatched `turn_vets` under `"unlinked"`.
- **Deltas, rollups, and hysteresis:** `Summary.Numbers()` exports `C.ast_verbs.<v>`, `C.search_verbs.<v>`, `C.grep_blocked.<v>`, `C.ast_contracts.<v>`, `H.impact_advisories`, `H.impact_gap_warns`, and `H.route_drift_catches`. `Day` records daily AST, search, and blocked-grep maps. `"agy"`-scoped `RollingKPIDeltas` track the four core AST/grep metrics in JSON digests. `DiagnosticReport` (`internal/metrics/diagnostics.go`) computes period comparisons and `high`/`medium`/`low` signals. Two-day hysteresis (`applyPersistenceHysteresis`) downgrades unconfirmed first-window `"high"` signals to `"medium"`, and `appendJudgeFailRateSignal` downgrades `"judge_fail_rate"` to `"low"` (annotating `"legacy pre-v17 unclassified only"`) whenever `JudgeUnclassified == JudgeFailed` with zero `JudgeSemantic` and zero `JudgeDenied` failures. Rejected-proposal suppression (`loadRejectedSignalRules` and `buildDiagnosticReportWithRejected`) reads sibling `brain.db` read-only (`<= 30 ms` `busy_timeout`, fail-open) and downgrades matching structural signals for 30 days until worsening exceeds `25%` above the prior baseline. Nested-git rollups (`hasGitBoundaryBetween` in `internal/metrics/show/show_projects.go`) preserve independent child `.git` repositories while collapsing plain subdirectories. Sandbox roots stay excluded (`isSandboxProjectRoot`) unless `--include-sandboxes` is passed. Schema `metrics.db` `v17` adds `judge_verdicts.failure_cause` (`JudgeError`, `JudgeDenied`, `JudgeSemantic`, and `JudgeUnclassified` for untagged or wave failures). `Store.JudgeVerdicts` (`internal/metrics/judge_verdicts.go`) excludes scratch and sandbox `project_root` rows (`.agents/scratch/`, `/fyr-eval/`, `/tmp/`) from global `F.judge_failed` when `project == ""`.
- **Orchestration and daily digests:** `fyr metrics record-run --json-in` logs shape-only `orchestration_runs` rows from workflow scripts. `WriteDailyReport` writes one `0600` `O_EXCL` daily summary at `<home>/.config/fyr/reports/YYYY-MM-DD-daily-metrics.html`.

## Wall-time decomposition and trajectory anomaly detection

`fyr metrics show` splits session wall time into four buckets (`model`, `tool`, `wait`, `idle`) alongside `search : grep` and ranged-read rates. `fyr metrics trajectory` (`internal/metrics/report/trajectory.go`) rebuilds parent-to-child subagent trees and detects three performance anomalies automatically.

```mermaid
flowchart TD
    rootSess["Main session (root parent)"] --> childSub["Child subagents (linked to parent)"]
    rootSess --> stepScan["Scan step sequence and tokens"]
    childSub --> stepScan
    stepScan --> kneeCheck{"Peak context >= calibrated\n60% model knee (180k/300k cap)?"}
    kneeCheck -- "Yes" --> anomKnee["Flag KNEE_EXCEEDED"]
    stepScan --> readCheck{"Same file hash read twice\nwithout write or compaction?"}
    readCheck -- "Yes" --> anomRead["Flag REDUNDANT_READ"]
    stepScan --> bashCheck{"Consecutive identical\nBash command hash?"}
    bashCheck -- "Yes" --> anomRetry["Flag RETRY_LOOP"]
```

During consolidation, `Store.DreamTrajectoryDigest` (`internal/metrics/dream_digest.go`) feeds session counts, median peak tokens, anomaly counts, top-5 `RetryPattern` rows (splitting non-denied `Count` from hook-`Denied` via `COALESCE(st.denied, 0)` and ranking by `Count + Denied`), and model pass rates into `fyr dream` and `fyr auto`. Context-knee counts use `60%` effective windows (`models.CalibratedContextKnee`, capped at `180k`/`300k` degradation onset) plus logged `KNEE_EXCEEDED` events. The digest remains strictly shape-only and leaks no session prose.

## Scorecard, diagnostics, and usage reports (`fyr report`)

`fyr report` (`cmd/fyr/verb_report.go`, `internal/metrics/report.go`) runs incremental ingest first unless `--no-ingest` is set. It combines `metrics.db` and `brain.db` into Economist HTML (`~/.config/fyr/reports/<date-time>-metrics.html`, `0600`, zero `<script>` tags), Markdown (`--md`), JSON (`--json`), or localhost `--web` preview (`internal/webpreview`). Inside a git checkout it defaults to `--project`; outside a checkout it defaults to `--global`.

| Section | What It Measures |
|---|---|
| **0. Scorecard** (`internal/metrics/report/report_scorecard.go`) | Four KPI blocks (`Volume & Context`, `Second-Brain`, `Reliability`, `Window Deltas`) plus `Top-5 Diagnostic Signals` (`DiagnosticReport`) |
| **1. Executive Pulse** | Sessions, subagents, turns, tool calls, `model`/`tool`/`wait`/`idle` split, token breakdown, peak context, knee hits, and compactions |
| **2. Second-Brain Leverage** | `Search : grep` ratio, `AST vs Search verbs (ast / search)`, `AST sub-verbs`, `Grep calls (allowed / blocked)`, ranged read %, redundant reads, bash read bypasses, `PreInvocation` p50/p95 latency, timeouts, vet scores, pivots, skills, clamp saves, and `Dependency impact ([IMPACT] / [IMPACT_GAP] / route-drift)` |
| **3. Quality & Learning Loop** | DoD closure rate, verifier verdicts, review findings, escaped bugs, `FEEDBACK-*` corrections, `session_ratings`, tool errors, hook denials, `pass^k` evals, and SIM counts |
| **4. Autonomy & Model Routing** | Work waves, `orchestration_runs`, deterministic gates, model-family share, guarded downgrades, over-budget subagents, quota pools, `fyr auto` asks, judge verdicts (`metrics.db` `v17` `judge_verdicts.failure_cause` split across `JudgeSemantic`/`JudgeDenied`/`JudgeUnclassified` vs excluded `JudgeError`, with global `F.judge_failed` excluding scratch/sandbox `project_root` rows), and `Judge pairings (cross-family / cross-subfamily / same-model)` |
| **Background Autonomy** (`internal/metrics/report/report_autonomy.go`) | Dream runs, duration and outputs, `fyr auto` runs, applied commits, session ratings, kept `work/auto-*` branches, and `PROPOSAL-*` counts |
| **Trigger coverage** (`internal/metrics/trigger_coverage.go`) | Live KPI coverage vs targets (`>= 80%` worker phases, `0` build questions, `>= 1.0` `Search : grep`, read-ledger blocks, `fyr auto` cadence, `>= 80%` DoD closed) |
| **5. Project Breakdown** | Cross-project table in `--global` mode (`Auto findings`, `Handoff lag`, nested-git-safe rollups, excluding sandboxes by default), or top skills and subagents in `--project` mode |
| **Conditional Breakdowns** (`internal/metrics/report/report_sections.go`, `report_sections_extra.go`) | `Agent Roles` (including `AST / Search (contracts)`), `SIM` (problems, attempts, workarounds), `Skill & Rule Telemetry`, and `Tag Cohort` (`--since-tag` pre/post AST/search verbs, `AST --contracts calls`, and allowed/blocked grep calls) |

## Next steps

Generate a usage report, inspect recent token curves, or review full CLI options:

- See all flags in the [CLI Reference for `fyr metrics`](../docs/cli-reference.md#fyr-metrics) and [`fyr report`](../docs/cli-reference.md#fyr-report).
- Run `fyr report --md`, `fyr report --json`, or `fyr report --web` inside any project checkout.
- Run `fyr metrics trajectory --limit 5` to inspect token growth, `REDUNDANT_READ`, and `KNEE_EXCEEDED` flags.
