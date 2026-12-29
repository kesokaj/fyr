# CLI Hooks, Prompt Vetting & AST Graph

`fyr` delivers a zero-daemon second brain inside Antigravity CLI sessions via `< 250 ms` fail-open hooks (`~/.gemini/config/hooks.json`). A derived SQLite FTS5 and pure-Go AST symbol graph in `.agents/scratch/search.db` backs queries without CGo. Lean `PreInvocation` (`< 30 ms` target) supplies compaction rehydration, memory recall, context-knee cues, explicit slash routing, advisory coordinator hints, and `[FYR_WORKER_CAPSULE]` worker context.

## Hook lifecycle across a turn

Antigravity calls `fyr hook` across five events (`session-start`, `pre-invocation`, `pre-tool-use`, `post-tool-use`, `stop`) under `< 250 ms` (`PRD.md` R3, `internal/hooks/hook.go`). Every hook obeys a `200 ms` deadline (`defaultHookDeadline`) and fails open if stores are locked or missing. Regular marker files at `~/.config/fyr/no-hooks` or `.agents/scratch/no-hooks` disable hooks (`os.Lstat`; `FYR_RELAY=1` ignores repo-local markers).

```mermaid
sequenceDiagram
    participant Agy as "Antigravity CLI (agy)"
    participant Hook as "fyr hook"
    participant DB as ".agents/scratch/search.db"
    participant Brain as "~/.config/fyr/brain.db"
    Agy->>Hook: session-start (<= 1,500 B capsule)
    Hook-->>Agy: date, active plan, TODO Now, dirty Go count
    Agy->>Hook: pre-invocation (prompt + conversationId)
    Hook->>DB: AST slice, vet_history, git_warm_sig, CHECKPOINT
    Hook->>Brain: matching BUG, ADR, PLAN, MEMORY (>= 0.40)
    Hook-->>Agy: PreInvocationBanner, [MID_FLIGHT_COMPASS]/[INTENT_DRIFT], or {}
    Agy->>Hook: pre-tool-use (toolCall name + args)
    Hook->>DB: clamp/ledger, coordinator, lease, churn, capsule
    Hook-->>Agy: allow, deny ([CHURN_BREAKER]/[LEASE_DRIFT]), or overwrite
    Agy->>Hook: post-tool-use (toolCall result)
    Hook->>DB: mark watchdog_ring completed=1 and errors
    Hook-->>Agy: {}
    Agy->>Hook: stop (turn completion)
    Hook->>DB: record co_activity; check verify and intent stamps
    Hook-->>Agy: allow, [VERIFY_STAMP], or [INTENT_DRIFT] continue
```

At `session-start`, `handleSessionStart` (`internal/hooks/hook_session_start.go`) walks the git index directly (`internal/hooks/guard/hook_git_index.go`) without spawning `git`. It emits a `<= 1,500`-byte `SESSION_START` capsule with the date, active plan, `TODO.md` `Now` items, dirty Go count, and a 1-line partial-scaffold advisory when `.agents/` lacks root `AGENTS.md`. Hook-path SQLite opens cap `busy_timeout` (`<= 15 ms` Antigravity RO / `<= 30 ms` RO / `<= 40 ms` RW) and degrade fail-open under `SQLITE_BUSY` (`ADR-030`). On mid-turn invocations, `PreInvocation` emits `[MID_FLIGHT_COMPASS]` and `[INTENT_DRIFT]` alerts using `search.db` `v17`. `PreToolUse` enforces `[GREP_GUARD]`, `[CHURN_WARN]`/`[CHURN_BREAKER]`, worker-only `[LEASE_DRIFT]`, and once-per-file read-only `[IMPACT]` advisories on writes, while `PostToolUse` marks `completed=1`. `Stop` triggers a one-shot continuation when `.agents/scratch/intent-check.stamp` reports `DRIFT`/`BLOCKED` or when advisory `[IMPACT_GAP]` detects unvisited linked docs or high-confidence co-change peers.

## Pure-Go AST and Markdown symbol graph

`fyr index` maintains a derived symbol and FTS5 cache in `.agents/scratch/search.db`. Warm `PreInvocation` targets `< 30 ms` (pinned `< 40 ms` in tests, `< 80 ms` hard ceiling) and mid-turn dedup stays under `15 ms` via `git_warm_sig` and incremental `applyDirtyPaths` (`internal/search/reconcile.go`). Compaction detection (`scanTranscriptCheckpoint`), parallel slice assembly (`<= 120 ms`), lightweight subagent routing, and timeout fallback stamps (`internal/hooks/hook_deadline.go`) protect latency.

Go `go/ast`, TypeScript/TSX (`internal/symgraph/symbols_ts.go`), Python (`internal/symgraph/symbols_py.go`), Shell (`extractShSymbols` in `internal/symgraph/symbols_code.go`), and Markdown (`internal/symgraph/symbols_md.go`) extractors populate symbols while in-place migrations preserve behavioral tables (`PRD.md` R4). Pure-Go boundary extractors (`boundary_routes.go`, `boundary_env_sql.go`, `boundary_docs.go`, `boundary_py.go`) record `boundary_def`, `boundary_ref`, and `doc_ref` edges. They link HTTP routes (`route:`), env keys (`env:`, never `.env` values), SQL tables (`table:`), and API docs. Pure-stdlib `internal/cochange` mines `<= 1,000` non-merge commits incrementally (skipping `> 25`-file bulk commits) into `search.db` `v17` (`git_cochange_files`, `git_cochange`, `git_cochange_state`). The indexer resolves Go `go.mod` aliases, TS/TSX imports, and Python imports (`resolvePyImportTarget`). It normalizes package paths (`internal/symgraph/pkg_paths.go`) so multiple `package main` directories never collide. Indexing skips generated Go files and omits docs unless `--include-docs` is set. Over `import`, `call`, and `type_ref` edges, `fyr` computes PageRank, Tarjan SCCs (`internal/symgraph/graph_tarjan.go`), Louvain communities (`internal/symgraph/graph_louvain.go`), and structural signals.

```mermaid
flowchart LR
    repoFiles["Tracked repo files\n(Go, TS/TSX, Python, Shell, optional MD)"] --> indexer["fyr index\n(git reconcile)"]
    indexer --> ftsIndex["FTS5 index\n(heading, body, tokens)"]
    indexer --> astGraph["AST graph\n(imports, Tarjan, Louvain)"]
    ftsIndex --> queryEngine["fyr ast / fyr search / PreInvocation"]
    astGraph --> queryEngine
    astGraph --> graphCmd["fyr graph\n(internal/graph, webpreview)"]
    queryEngine --> sliceOut["--slice / --symbol (FTS5 + PageRank)"]
    queryEngine --> contractsOut["--contracts (sigs, specs, ADRs)"]
    queryEngine --> skelOut["--skeleton / --path / --affected / --map"]
```

Query the graph and linked contracts from the terminal or inside subagent reconnaissance:

- **`fyr ast --slice`:** Builds a hybrid FTS5-seeded PageRank slice (`0`–`2` hops, default `2,000` tokens) with linked records (`ADR-544`). CLI mode prints a clean `<= 600 B` `spec_contracts:` digest; hook mode wraps it in a `crypto/rand` `BEGIN DATA` fence.
- **`fyr ast --symbol`:** Fetches exact symbol bodies for one or more `[NAME...]` targets (or exported declarations) within `--budget` tokens (`SPEC-fyr-ast-retrieval`).
- **`fyr ast --contracts`:** Projects exported Go/TS signatures (`[CODE_SIGNATURES]`), linked `SPEC-*` contracts, and accepted `ADR-*` `[GUARDRAILS]` (`internal/search/contracts.go`). It reads per-scope `brain.db` specs (`brain.ListCurrentSpecsCtx`) with `.agents/trail.jsonl` fallback on unsynced clones.
- **`fyr ast --skeleton`:** Prints declaration line ranges and signatures (or Markdown headings) so callers read only needed lines.
- **`fyr ast --affected` & `--path`:** Traces reverse-BFS blast radius (`<= 2` hops) or shortest call and import paths (`<= 6` hops).
- **`fyr ast --impact` & `--impact-diff`:** Computes confidence-decayed multi-hop static, boundary, and doc impact (`<= 4` hops) plus flat 1-hop `git_cochange` for a target or git diff (`HEAD` or `<base>..HEAD`).
- **`fyr ast --map`:** Prints top-10 God Nodes by PageRank, package import dependencies, and dependency cycles.

## Stateful prompt vetting, directives, and decomposition

On `pre-invocation`, `VetPrompt` (`internal/vet/vet.go`) classifies every turn in `< 25 ms` and routes explicit slash commands, compaction rehydration, progressive memory recall, and context-knee cues (`ADR-546`). `EXECUTE_IMPROVED_PROMPT`, `VET_FIRST` blocking gates, unrequested multi-KB skill-digest/pivot dumps, and natural-language `isReleasePrompt` triggers are retired. The hook emits one fenced `text` `PreInvocationBanner` card (`Metadata == nil`) with cryptographic fences (`=====<18-hex>=====`, `internal/vet/fence.go`).

```mermaid
flowchart TD
    promptIn["User prompt"] --> trivialCheck{"PASS_THROUGH?\n(empty, !, /cmd, APPROVAL, TRIVIAL)"}
    trivialCheck -- "Yes" --> emptyOut["Emit {} (0 tokens)\nLog ! in vet_history"]
    trivialCheck -- "No" --> scoreTurn["Classify intent + memory recall\n+ knee/rehydration check"]
    scoreTurn --> splitSub["DecomposeSubtasks\n(FEATURE/TASK only, <= 6 slices)"]
    splitSub --> multiCheck{"len(subtasks) >= 3?"}
    multiCheck -- "Yes" --> coordDir["Advisory COORDINATE_SUBTASKS\nroute: /fyr-swarm (no hard edit block)"]
    multiCheck -- "No" --> execDir["ANSWER_ONLY / CORRECTION /\nENRICH_AND_PROCEED"]
```

Five deterministic mechanics keep enriched turns fast (`< 30 ms` warm target) and low-noise:

1. **Nine intents and explicit `/fyr-release`:** Classifies `APPROVAL`, `CORRECTION`, `QUESTION`, `TRIVIAL`, `TASK`, `BUG`, `FEATURE`, `REVIEW`, and `RELEASE` (explicit `/fyr-release` only; casual `"ship"`/`"deploy"` prose stays `TASK`).
2. **Directive precedence (`preInvocationDirective`):** Orders `PASS_THROUGH` > `COORDINATE_SUBTASKS` (advisory, `>= 3` feature/task slices) > `ANSWER_ONLY` / `CORRECTION` > `ENRICH_AND_PROCEED`. `VET_FIRST` and `EXECUTE_IMPROVED_PROMPT` are retired.
3. **Lean memory recall and explicit slash routing:** Injects up to `4` relevant memories (`validity >= 0.40`) without dumping unrequested multi-KB skill digests or pivot AST slices on routine turns.
4. **Subtask decomposition (`DecomposeSubtasks`):** Splits multi-clause or multi-package `FEATURE`/`TASK` prompts into up to `6` disjoint `SubtaskSlice` items (never on `BUG`/`REVIEW`), emitting an advisory hint at `>= 3` slices.
5. **Card rendering and state:** Resolves exact `agy` `model`, display name, and `thinking` effort (`internal/hooks/telemetry/telemetry_model.go`). `vet_history`, `session_meta`, and `internal/search/compact_state.go` persist turn stats, `!`-bypasses, `[CONTEXT_KNEE_WARNING]` dedup, and `CHECKPOINT` offsets. On main-turn pre-compact and context-knee cues, `PreInvocation` runs a `< 1 ms` read-only `~/.config/fyr/continuation.json` check to surface auto-continuation hints (suppressed on subagent turns).

## Read deduplication and file clamping

On `pre-tool-use`, relaxed dual-gate clamping and a SHA-256 read ledger prevent large-file bloat without stalling small-file retries (`internal/hooks/hook_clamp.go`, `internal/readledger/`).

```mermaid
stateDiagram-v2
    [*] --> CheckTool: PreToolUse read
    CheckTool --> UnrangedCheck: read_file call
    UnrangedCheck --> ClampedDeny: >= 600 lines OR >= 32 KiB, unranged
    ClampedDeny --> [*]: Return [CLAMPED] skeleton + -5 sentinel
    UnrangedCheck --> LedgerCheck: Ranged read or retry
    LedgerCheck --> UnchangedNote: Same SHA-256, <= 250 L & <= 12 KiB
    UnchangedNote --> [*]: Allow + 1-line [UNCHANGED_NOTE]
    LedgerCheck --> UnchangedDeny: Same SHA-256, larger file
    UnchangedDeny --> [*]: Deny + [UNCHANGED] notice
    LedgerCheck --> ModifiedWarn: SHA-256 changed
    ModifiedWarn --> [*]: Allow + [MODIFIED] notice
    LedgerCheck --> AllowedRead: New span or file
    AllowedRead --> [*]: Record 800-line / 46,080 B window
```

- **Relaxed dual-gate clamping:** First unranged reads of `>= 600` lines or `>= 32,768` bytes receive a `[CLAMPED]` denial with a `60`-line skeleton (zero arg rewrites). Explicit bounded reads (`<= 800` lines) of symlink-free `.system_generated/steps/*/output.txt` and `.agents/scratch/` files are allowed without wide-doc clamping. A `-5` sentinel (`clampOnceSentinelLine`) permits ranged reads or an explicit retry.
- **Out-of-root and binary/media bypass:** `PreToolUse` `read_file` and Bash read guards pass through immediately for paths outside the workspace root, unindexed directories, canonicalized binary/media extensions (images, PDFs, Office docs, spreadsheets, audio, and video; excluding text `.svg`), and binary magic headers (`internal/hooks/hook_clamp_binary.go`), skipping both `[CLAMPED]` and line-based `read_ledger` dedup.
- **SHA-256 read ledger:** Tracks `800`-line / `46,080`-byte windows per generation (`StartLine > 0` counts as an explicit ranged read). Small files (`<= 250` lines and `<= 12,288` bytes) allow re-reads with a 1-line `[UNCHANGED_NOTE]` advisory; larger unchanged files keep hard `[UNCHANGED]` dedup. `ParseBashFileReads` (`internal/readledger/`) enforces `[CLAMPED]` and `[UNCHANGED]` across 18 Bash read patterns, single `< path` stdin-redirected reads, and read-only pipes: lossy summarizing pipes (`wc`, `grep`, `rg`, `cut`, `awk`, `jq`, `sort`, `uniq`) never stamp `read_ledger`, `wc` (`MeasureOnly`) also skips `[CLAMPED]` and `[UNCHANGED]`, and `bashReadAdvisory` (`internal/hooks/hook_pretool.go`) emits concise non-blocking (`<= 140 B`) `[BASH_READ]` hints for unranged or lossy-piped tracked reads. Edits keep `-5` sentinels, invalidate overlapping spans, and require a prior read before modifying existing files.

## Advisory coordinator and worker JIT capsules

Isolated subagents and swarm workers share zero parent conversation memory (`PRD.md` R0). `PreToolUse` emits non-blocking coordinator notices on multi-slice turns (denying direct edits only on an explicit opt-in `coordinator-only` marker) and injects `[FYR_WORKER_CAPSULE]` context into worker briefs (`internal/hooks/guard/hook_coordinator.go`, `internal/hooks/hook_worker_capsule.go`).

```mermaid
flowchart LR
    preTool["PreToolUse\n(full Options)"] --> writeCall["write_or_edit"]
    preTool --> dispatchCall["invoke_subagent / swarm add"]
    preTool --> wfCall["run_workflow"]
    writeCall --> exemptCheck{"Opt-in coordinator-only\nmarker present?"}
    exemptCheck -- "No" --> allowWrite["allow\n(pre-write hash check)"]
    exemptCheck -- "Yes (unexempt path)" --> denyWrite["deny [COORDINATOR_GUARD]"]
    dispatchCall --> modelGate["Enforce models-policy.json\n([MODEL_POLICY])"]
    modelGate --> jitGate{"Target anchor AND context\n(or coordinator-only)?"}
    jitGate -- "Yes" --> capOverwrite["Overwrite Model +\n[FYR_WORKER_CAPSULE] <= 1,200 B"]
    wfCall --> wfCheck["Enforce models-policy.json on\nagent() calls; skip trivia"]
```

- **Advisory coordinator (`[COORDINATOR_GUARD]`):** Automatic `COORDINATE_SUBTASKS` turns (`>= 3` feature/task slices) stay advisory with zero hard edit denials (`ADR-546`). Hard denials fire only when an explicit regular `coordinator-only` marker exists (exempting `.agents/scratch/**`, `TODO.md`, linked git worktrees, `!`-bypasses, and worker briefs).
- **Policy-backed model routing:** Enforces `~/.config/fyr/models-policy.json` (`disabled_families`, `disabled_models`, `allowed_models`, `diversity_mode`, `quota_shedding`, hybrid `role_preferences`) across all 10 roles, blocks weak or policy-denied overrides on `invoke_subagent` / `swarm` / raw `curl CreateConversation`, warns on interactive policy violations (`[MODEL_POLICY_VIOLATION]`), and routes cross-family or cross-subfamily fallbacks (`internal/hooks/hook_subagent_models.go`).
- **`[FYR_WORKER_CAPSULE]` (`<= 1,200 B`):** Triggers once when a target path exists and context is non-empty (or `coordinator-only` is active). It keeps `Files:` verbatim and packs fenced blocks in priority order: files, `<= 3` records (`140 B`), top skill (`<= 400 B`), `Hop-0` slice, and `<= 600 B` `spec_contracts`.
- **`run_workflow` allowlist (`internal/hooks/guard/hook_workflow.go`):** Limits scripts to workspace files or `~/.gemini/config/workflows/*.py` (`<= 1 MiB`), rejecting `..` and symlinks. It enforces `models-policy.json` and guarded `model="inherit"` / concrete checks on Python `agent(...)` calls while skipping string literals and comments.

## Watchdog breakers, bash stdin guard, and PostToolUse

`PreToolUse` and `PostToolUse` share a two-layer Watchdog and interactive Bash guard inside the `200 ms` fail-open budget (`internal/hooks/hook_watchdog.go`, `internal/hooks/guard/hook_bash_guard.go`). `watchdog_ring` and `session_meta` in `.agents/scratch/search.db` (`v17`) break loops and budget overruns before burning context. Schema `v17` builds on `v13`–`v16` (`watchdog_ring`, `session_meta` compaction and `updated_at` fields, `auto_vacuum=INCREMENTAL`, `git_cochange*`) with AST-aligned code chunks. Bounded GC prunes `> 24h` orphan blobs, `> 24h` `-2` co-activity and `-3` impact sentinels, legacy ignored-path `co_activity` rows, and `14d` `read_ledger` and `watchdog_ring` rows.

```mermaid
flowchart LR
    preCall["PreToolUse"] --> bashGuard["checkInteractiveBashGuard"]
    preCall --> watchPre["evaluateWatchdogPre"]
    bashGuard -- "Interactive, git safety, or net git" --> bashOut["Deny INTERACTIVE_STDIN, GIT_SAFETY,\nor GIT_TERMINAL_PROMPT=0"]
    watchPre --> ringDB[("search.db v17\nwatchdog_ring + session_meta")]
    ringDB -- "Breach" --> watchDeny["Deny POLL_LOOP, ERROR_LOOP,\nCHURN_BREAKER, LEASE_DRIFT,\nor SUBAGENT_BUDGET"]
    postCall["PostToolUse"] --> postMark["wdMarkPostToolCtx\n(completed=1); returns {}"]
    postMark -.-> ringDB
```

| Breaker / Hook | Implementation | Behavior |
|---|---|---|
| `[INTERACTIVE_STDIN]` | `internal/hooks/guard/hook_bash_guard.go` | Blocks interactive stdin (`read -p`, `ssh` without `-o BatchMode=yes` + command) and prepends `export GIT_TERMINAL_PROMPT=0; ` on network `git` calls |
| `[GIT_SAFETY]` | `internal/hooks/guard/hook_bash_git.go` | Denies broad `git add` (`-A`, `--all`, `--no-ignore-removal`, `.`, `..`, `*`, `:/`, `:(top)`) and chained `git commit` (`&&`, `;`, newline, `&`, including `||` continuations) |
| `[KICKOFF_GUARD]` | `internal/hooks/guard/hook_pretool_ask.go` | Denies mid-build `ask_question` calls during Kickoff or worker turns unless citing a `PRD.md`/ADR conflict, Re-plan trigger, or quota exhaustion |
| `[GREP_GUARD]` | `internal/hooks/guard/hook_pretool_nudge.go` | Hard-denies indexed-symbol greps with redacted AST locations/callers/snippets. One-shot denies (`-4` sentinel) broad non-symbol code greps with FTS5 hits (`ADR-544`), pre-marking chained invocations so retries pass. Passes `-F`/`--fixed-strings` on Rule 2 and parses bundled `-e`/`-f` short-flag clusters |
| `[POLL_LOOP]` | `internal/hooks/hook_watchdog.go` | Breaks repeated polling tool-call loops tracked in `watchdog_ring` |
| `[ERROR_LOOP]` | `internal/hooks/hook_watchdog_ring.go` | Breaks `>= 3` identical failing calls or A-B-A-B repeating error loops in `watchdog_ring` |
| `[SUBAGENT_BUDGET]` | `internal/hooks/hook_watchdog.go` | Tracks per-session `tool_calls` in `session_meta`, warning then denying at `(90, 120)` for builders and `(25, 40)` for audit roles |
| `[MID_FLIGHT_COMPASS]` / `[INTENT_DRIFT]` | `internal/hooks/hook_compass.go` | Emits once-per-state mid-turn `PreInvocation` cards (`<= 600 B`) on live `DRIFT`/`BLOCKED` stamps, scope drift, or `12`-call milestones |
| `[CHURN_WARN]` / `[CHURN_BREAKER]` | `internal/hooks/hook_churn.go` | Warns then denies `(5, 8)` repeated same-file edits or `(3, 4)` edit-fail thrash cycles without passing checks |
| `[LEASE_DRIFT]` | `internal/hooks/guard/hook_lease_drift.go` | Denies writes outside `Files:` on isolated worker sessions (linked worktrees or non-`main` roles) |
| `post-tool-use` | `internal/hooks/hook_watchdog_ring.go` | Marks `watchdog_ring` `completed=1` and failures by `HookToolCall.ID` or tool fallback and returns `{}` |

## Stop verification nudge and co-activity

When a turn ends normally, `handleStopHook` (`internal/hooks/hook_pretool.go`, with policy/stamp helpers in `internal/hooks/hook_stop_policy.go` and `internal/hooks/hook_stop_stamp.go`) records passive `co_activity` pairs to improve future `--slice` ranking. Co-activity collection excludes `.agents/scratch/`, `.git/`, and `node_modules/` and scans a synchronized `24h` window (`gcCoActivitySentinelAge`) so pruned `-2` pair-dedup sentinels never double-count older `14d` reads. Reconcile GC and `fyr gc run --scope db` (`store.gcCtx` in `internal/search/inserter.go`) also purge legacy ignored-path `co_activity` rows using exact case-sensitive `GLOB` and `INSTR` filters. It writes live progress to `<appDataDir>/brain/<conv-id>/fyr-process.md`. If Go files changed without a matching `.agents/scratch/verify.stamp`, `Stop` emits one `[VERIFY_STAMP]` nudge without running `go test`. If `.agents/scratch/intent-check.stamp` holds a live `DRIFT` or `BLOCKED` verdict, `Stop` emits one `[INTENT_DRIFT]` `continue` reason. Read-only roles in `readOnlyStopRoles` (`ADR-543`) bypass `[INTENT_DRIFT]` and skip `[VERIFY_STAMP]` unless that session wrote dirty Go files. Remediate drift and re-run [`fyr check-intent`](../docs/cli-reference.md#fyr-check-intent) before ending the turn.

## Continuous dependency mapping and impact advisories

Detached refreshes keep `.agents/scratch/search.db` current without background daemons or mid-turn write locks (`ADR-030`). Read-only hook advisories surface coupled contracts, linked API docs, and high-confidence git co-change peers right when edits happen.

- **Detached hook refresh (`fyr index --from-hook`):** `SessionStart` and write-bearing `Stop` spawn at most one detached child guarded by `.agents/scratch/index.lock` (`O_NOFOLLOW|O_NONBLOCK` `flock`) and a `30s` `.agents/scratch/index-hook.stamp` debounce. Both files stay protected in `fyr gc` (`internal/gc/label.go`); `FYR_NO_AUTO_INDEX=1` and `no-hooks` disable refreshes. Clean-tree `fyr verify`/`fyr close` and hourly `fyr auto` `finishSweep` also refresh incrementally.
- **`PreToolUse` `[IMPACT]` (`internal/hooks/hook_impact.go`, `internal/hooks/hook_impact_query.go`):** Reuses the open watchdog store on `edit_file` or `write_file` (`<= 20 ms`, `<= 400 B`). SQL impact queries live in `internal/hooks/hook_impact_query.go`. Fires once per file (`-3` sentinel) when linked docs, contract peers, callers, or `>= 60%` `git_cochange` pairs exist.
- **`Stop` `[IMPACT_GAP]` (`internal/hooks/hook_impact.go`, `internal/hooks/hook_impact_query.go`, `hook_stop_stamp.go`):** Emits an advisory `continue` cue once per tree hash (`impact-gap:<treeHash>`). Fires when edits leave linked docs or `>= 75%` `git_cochange` peers unvisited. Verify-nudge takes precedence, and read-only subagent roles skip it.
- **Route-drift checks (`fyr check`):** Pure in-memory `internal/check/boundary_drift.go` skips `search.db`. It flags unmatched OpenAPI/Markdown routes (`route-drift`) and root-relative client calls (`client-route-drift`).

## Repository constellation and web preview (`fyr graph`)

`fyr graph` (`cmd/fyr/verb_graph.go`, `internal/graph/`, `internal/webpreview/`) renders the repository symbol graph with read-only `brain.db` record links (`brain.IndexRecordLinks`). It outputs an offline HTML constellation, JSON, DOT, Markdown, or a localhost preview server. Both `internal/graph` and `internal/webpreview` stay free of SQLite imports.

```mermaid
flowchart LR
    snap["LoadGraphSnapshotWithExtras\n(search.db)"] --> adapt["adaptGraphInput"]
    links["brain.IndexRecordLinks\n(read-only links)"] --> adapt
    adapt --> build["graph.Build"]
    build --> fileOut["HTML / JSON / DOT / MD\n(0600, O_NOFOLLOW)"]
    build --> webSrv["webpreview.Serve\n(127.0.0.1:0, 128-bit token)"]
```

- **Outputs and file safety:** Writes `.agents/scratch/graph.html` (`0600`, `O_NOFOLLOW`) by default and refuses overwrites without `--force`. `--dot`, `--md` (including `## Contract Boundaries` and `## Historical Co-Change` tables; `ADR-030`), and `--json` print to stdout or write `--out`.
- **Localhost web preview (`--web`):** Binds `127.0.0.1:0` behind a 128-bit `crypto/rand` `/<token>/...` path verified with `subtle.ConstantTimeCompare`. It allows `GET` and `HEAD` only (`404`/`405` otherwise) with offline `DefaultHTMLCSP` headers.
- **Interactive `<canvas>` constellation:** Switches granularity (`Packages`, `Files`, `Symbols`) and overlays (`Community`, `Layer`, `In-Degree Heat`, `Agent Read Churn`). Payloads embed via `sanitizeEmbeddedJSON` with zero `innerHTML` or `eval` sinks.

## Next steps

Explore full CLI flags, inspect how brain records feed `PreInvocation`, or preview your symbol graph:

- See all flags in the [CLI Reference for `fyr ast`](../docs/cli-reference.md#fyr-ast), [`fyr search`](../docs/cli-reference.md#fyr-search), [`fyr graph`](../docs/cli-reference.md#fyr-graph), and [`fyr index`](../docs/cli-reference.md#fyr-index).
- Read [Brain Store, Trail & Memory](brain-and-memory.md) to see how matched records feed `PreInvocation` and `fyr resume`.
- Run `fyr ast --map`, `fyr ast --symbol`, `fyr ast --contracts`, or `fyr graph --web` to inspect symbols and contracts.
