# Workflows, Subagents, Parallel Swarm & Build Control

`fyr` pairs Antigravity dispatchers (`invoke_subagent`, `run_workflow`, `swarm`) with embedded skills, subagents, and Python wave scripts. Evidence-ranked model routing (`fyr models`) and calibrated context knees (`internal/models/context_budget.go`) guide execution across stateless sessions. Deterministic Go gates (`internal/gate`, `internal/check`, `internal/watch`) enforce merge safety, doc integrity, and hang detection.

For the full interview-to-DoD lifecycle, read the [Workflow Guide](../Workflow.md). Run `fyr list` to view the live inventory of installed skills and subagents.

## Deterministic build control

Seven Go verbs in `internal/gate` inspect repository state directly instead of trusting prose claims. They enforce write-lease scope, secret hygiene, clean merges, intent alignment, compaction checkpoints, verified handoffs, and opt-in auto-handoff continuation.

```mermaid
sequenceDiagram
    participant Lead as "Coordinator / Main Session"
    participant Gate as "fyr gate"
    participant Land as "fyr land"
    participant WT as "Detached Scratch Worktree"
    participant Brain as "~/.config/fyr/brain.db"
    Lead->>Gate: fyr gate --lease GLOB [--judge TEXT] worktree
    Gate-->>Lead: PASS (lease, modes, numstat, secrets, trailers, judge)
    Lead->>Land: fyr land --message TEXT [--judge TEXT] branch
    Land->>WT: squash-merge onto base HEAD
    Land->>WT: run fyr verify (gofmt, go vet, go test -race, fyr check)
    WT-->>Land: PASS
    Land->>Land: fast-forward main, delete branch, write verify.stamp
    Lead->>Brain: fyr close --title TEXT
    Brain-->>Lead: immutable HANDOFF-* with Verification Digest
```

- **`fyr verify` (`internal/gate/verify.go`, `verify_multistack.go`):** Supports `go.mod`, `go.work`, and safe `--test <cmd>` on non-Go stacks without auto-exec. Runs `gofmt -l`, `go vet ./...`, `go test -race -p <N> -parallel <M> ./...`, and `fyr check` on Go workspaces. Concurrency caps scale automatically from host CPUs, with an optional `FYR_VERIFY_TEST_P` override (`ADR-551`). Writes `.agents/scratch/verify.stamp` (`0600`) with a git tree digest and deletes stale stamps on failure. Pass `--if-fresh` (cannot combine with `--test`) to skip checks when the stamp matches.
- **`fyr gate` (`internal/gate/gate.go`, `internal/gate/judge.go`, `internal/gate/judge_panel.go`):** Audits a clean worktree or branch against four mechanical rules. It verifies `Files:` leases, `120000`/`160000` modes, secret filenames, numstat caps (`50` files / `1,500` lines), surgical secrets (`path:line (<needle-class>)`), and trailers. Before resolving judge models or launching a sandbox, `readGateJudgeDiff` (`internal/gate/judge.go`) hard-refuses diffs over `96 KiB` at preflight (zero new CLI flags; classified as `JUDGE_DIFF_CAP` by `phase_loop.py`). Optional `--judge` runs one confined cross-family check (`internal/isolate`) with staged `0400` `models.json`/`models-policy.json`, retries at most once on `"ERROR"` parse/infra failures before emitting `judge-infra` (`JUDGE_INFRA_ERROR`), and logs `judge_verdicts`. Opt-in `--judge-panel` runs three parallel sandboxes capped at `MaxPanelTries = 2` (`ADR-001`, `ADR-002`).
- **`fyr land` (`internal/gate/land.go`, `internal/gate/land_wave.go`):** Gates a worker branch with optional `--judge` or `--judge-panel`, then squash-merges and runs `fyr verify`. Pass `--wave-file FILE` (with optional `--test CMD`) to stage disjoint wave branches inside `.agents/scratch/land-wt` (`ADR-551`). Wave landing runs fast per-slice checks and one full `Verify`. On failure, `main` stays untouched and bisect reports `bisectedBranch`. Reuses a `flock`-locked `.agents/scratch/land-wt` worktree for Go cache hits, falling back to a temporary worktree when busy. Verifies base cleanliness, fast-forwards `main`, deletes landed branches, and refreshes `.agents/scratch/verify.stamp`.
- **`fyr close` (`internal/gate/close.go`, `cmd/fyr/verb_gate.go`):** Reads `<= 1 MiB` from `--body-file` or stdin (`exit 2` if empty). Verifies `.agents/scratch/verify.stamp`, writes one `handoff`, syncs `DREAM.md` and `TODO.md`, and appends `[session]` to `brain.db` `activity_log` (`ADR-549`).
- **`fyr check-intent` (`internal/gate/intent_check*.go`, `cmd/fyr/verb_check_intent.go`):** Evaluates dirty working-tree edits or `--base` to `--target` branch diffs against an intent anchor. It runs confined cross-family judging and logs `judge_verdicts`. Dirty mode caches `.agents/scratch/intent-check.stamp` (`0600`) for Tier 1 hooks, while branch mode skips working-tree stamp writes.
- **`fyr checkpoint` (`internal/gate/checkpoint.go`, `cmd/fyr/verb_gate.go`):** Saves, shows, or clears `.agents/scratch/compact-ledger-<conv>.md` (`0600`, `<= 2,048` bytes). It harvests git state, open plans, verify status, and hot files, then prints a `/compact` command.

| Panel Control | Default / Limit | Behavior |
|---|---|---|
| **Flags** | `--judge-panel`, `--panel-consensus` (`2/3` or `3/3`), `--judge-models` | Opt-in on `fyr gate --judge` and `fyr land --judge`; `--judge-models` requires three distinct IDs |
| **Deliberation cap** | `MaxPanelTries = 2` (`max 2 tries`) | Try `2` shares anonymized fenced peer rationales only when Try `1` misses consensus |
| **Safety veto** | `denied_actions` to `FAIL` | Any seat attempting a disallowed tool vetoes `PASS` under both `2/3` and `3/3`; under `2/3`, two `FAIL` verdicts early-cancel the third seat (`CANCELED`, omitted from `panel_seat` rows) while two `PASS` verdicts wait for all three seats |
| **Escalation** | `ESCALATE` (`exit 1`) | Exhausting `2` tries writes a `0600` `O_NOFOLLOW` dissent artifact under `.agents/scratch/agents/` |
| **Telemetry (`v15`)** | `panel_seat` / `panel_final` | `metrics.db` credits judge seats individually (`panel_seat`) and workers once (`panel_final`) |

### Opt-in auto-handoff continuation (`fyr continue`)

`fyr continue` (`cmd/fyr/verb_continue.go`, `internal/gate/spawn.go`, `internal/conversations/continuation_config.go`) spawns a fresh same-project conversation after `/fyr-handoff`. It stays disabled by default and creates no SQLite files (`ADR-004`).

- **`fyr continue on` / `off` / `status`:** Toggle per-project or `--global` policy in `~/.config/fyr/continuation.json` (`0600`). Bare `fyr continue off` sets the global kill switch.
- **`fyr continue spawn`:** Calls loopback `CreateConversation` (`internal/conversations/client.go`) with `--handoff`, `--prompt-file`, or stdin, then records lineage in `~/.config/fyr/continuation/chains.json`.
- **Model policy (`ModeHeadless`):** `internal/gate/spawn_model.go` evaluates models against `models-policy.json` in `ModeHeadless`. Both `CreateConversation` and `continuation.json` reject bare tier aliases (`ADR-006`).
- **Fail-closed guards:** Blocks dirty trees (unless `--allow-dirty` has a handoff or compact ledger), `max_hops`, zero-progress stalls, worker mode, releases, and secret paths.
- **Redaction and fallback:** Scrubs sensitive patterns before spawning and exits `3` (`"fallback_manual": true` with `code` `"disabled"`, `"missing_env"`, or `"sandbox_blocked"`) for manual fallback.

## Subagents, parallel workflows, and live model routing

`fyr models` (`internal/models`) caches `agy models` and `agy changelog` (`1 MiB` cap) at `~/.config/fyr/models.json` (`0600`). It resolves canonical model `class` (`frontier`, `fast`, `light`, `unknown`) through four precedence layers: local `~/.config/fyr/models-overrides.json`, curated Antigravity defaults (`512K` context for Neon and Helium), a 24h-cached ETag-conditional `llmleaderboard.com` Rank snapshot (`models-rank-cache.json`), and an `unknown` fallback (`ADR-007`, `ADR-008`). Pass `--offline`, set `FYR_OFFLINE=1`, or run `fyr models policy set --rank-feed off` to disable external metadata fetches (`--pick` and hooks never hit the network). It enforces user-owned `~/.config/fyr/models-policy.json` via `fyr models policy show|set|reset|suggest|check` (`SPEC-fyr-model-routing-policy`). Policies support `disabled_models` and `allowed_models` globs plus hybrid `role_preferences` (`model`, `fallback_models`, `subfamily`, `effort`). Routing is concrete and role-only via `fyr models --pick <role>` (`--tier` is a deprecated no-op). Ranking merges role-partitioned `ModelEvidence` (plus read-only `dev/fyr-eval`) with coding-weighted cold-start priors, Empirical-Bayes, UCB, Pareto efficiency, and headroom penalties. Cross-family diversity (`--caller-model`), `40%/20%` quota shedding, and cached `/usage` pools (`<= 10m` TTL, `internal/models/usage_cache.go`) keep picks under `50 ms`. `fyr models --pick judge --panel 3` (`internal/models/panel.go`) picks three diverse policy-allowed seats, failing closed under `strict` failover.

`CalibratedContextKnee` computes `60%` effective context knees capped at `180k`/`300k` degradation onset without hardcoding model IDs.

```mermaid
flowchart TD
    agyCatalog["agy models + 1 MiB changelog"] --> modelsCache["~/.config/fyr/models.json"]
    policyFile["~/.config/fyr/models-policy.json\n(EvaluateModel + role_preferences)"] --> rolePicker["fyr models --pick role [--caller-model]"]
    metricsEvidence["metrics.db ModelEvidence\n(role-partitioned + dev/fyr-eval)"] --> modelsCache
    usageQuota["agy -p /usage pools"] --> rolePicker
    modelsCache --> rolePicker
    rolePicker --> geminiRoles["planner / builder / mechanical\n(concrete allowed pick)"]
    rolePicker --> judgeRoles["judge / reviewer / verifier\n(cross-family / cross-subfamily)"]
    judgeRoles -- "Pool headroom <= 5%" --> fallbackGemini["Automatic opposite-family failover"]
```

Fourteen Python files under `workflows/` coordinate parallel `run_workflow` subagents with shared routing and telemetry. They include four entry workflows, `fyr_workflow_lib.py`, and nine `fyr_wf_*.py` helper modules:

- **`workflows/fyr_workflow_lib.py` & `workflows/fyr_wf_{redact,redact_pem,redact_scan,redact_kv,env,routing,artifacts,headless,shards}.py`:** The facade loads nine sibling modules with non-symlink realpath checks (`_is_realpath_clean`) and re-exports their helpers. The modules handle redaction (`fyr_wf_redact.py`, `fyr_wf_redact_pem.py`, `fyr_wf_redact_scan.py`, `fyr_wf_redact_kv.py`), `$HOME`/PATH isolation (`fyr_wf_env.py`), cross-family routing (`fyr_wf_routing.py`), and `dir_fd` artifact/manifest I/O (`fyr_wf_artifacts.py`). They also cover bounded subprocess failover (`fyr_wf_headless.py`) and directory/security-weighted sharding (`fyr_wf_shards.py`). Binary lookup excludes enclosing git repositories (including `$HOME/.git`) instead of misreporting missing `PATH` entries. `headless_env()` appends validated `GOPATH/bin` (or `~/go/bin`), `/usr/local/go/bin`, and `~/.local/bin` to `PATH`.
- **`workflows/review_parallel.py`:** Runs `/fyr-review` lenses in parallel and merges JSON verdicts. It splits `overall_status` into `PASS`, `FINDINGS` (clean lenses with findings), and `FAIL` (`BLOCKED` or error).
- **`workflows/release_gate.py`:** Delegates sharding to `fyr_wf_shards.py` (`<= 6` balanced reviewer shards and security-weighted security shards). Security shards pack routine unit tests compactly while keeping non-test and security-test files at full weight. Supports metadata-only `delta_from` for Round 2 delta reviews, bounded concurrency, and a shared HTTP 429 circuit breaker. Manages `.agents/scratch/release.lock` and refuses 0-tag root-commit fallbacks without explicit semver versions. Assigns range-wide `--docs` to the primary living-docs shard (else harness-Markdown shard or shard 1), assigns dependency scans to security shard 1, and instructs shards on 3-bucket review triage.
- **`workflows/phase_loop.py`:** Enforces disjoint `files` leases, runs stateful `inherit` builders, rejects bare tier aliases, and refuses single-slice mechanical wraps. It runs non-`-race` inner loops, defaults to `judge: none`, and caps `DefectPacket` rounds at `2`. Circuit breakers (`STALLED_DIFF`, `JUDGE_DIFF_CAP`, `JUDGE_INFRA_ERROR`) halt stuck loops early, while `ready_branches` preserves passing slices. Default `wave_land=true` writes a `0600` wave manifest and invokes `fyr land --wave-file` once for `>= 2` passing slices. On wave failure, it sets `LAND_FAIL` and excludes failing/bisected branches from `ready_branches`; single slices or `wave_land=false` use single-branch `fyr land`. Opt-in `judge_panel` and `panel_consensus` forward `--judge-panel` and `--panel-consensus 2/3|3/3`, halting immediately on `ESCALATE`.
- **Intent gating (`phase_loop.py`):** Opt-in `check_intent` runs `fyr check-intent` (`--intent-file` over `2,048` bytes), skips duplicate judging, and feeds `DRIFT` to Round 2.
- **`workflows/audit_parallel.py`:** Runs dual-track `/project-audit` and `/fyr-audit` hunters (`phase="hunters"`) and a cross-family/cross-subfamily disprover (`phase="disprover"`), separating Hunter and Disprover models and writing artifacts under `<state_dir>/agents/`.

`PreToolUse` guards `invoke_subagent`, `run_workflow` (enforcing the `~/.gemini/config/workflows/*.py` allowlist), `swarm`, and bash `CreateConversation` curls. On `invoke_subagent`, allowed concrete or orchestrator sessions and `browser` stay on omitted or `inherit` without forcing `"pro"`. Policy-blocked models and `flash` aliases fail with `[MODEL_POLICY]`, while `swarm` injects concrete catalog picks. `PreInvocation` emits a non-blocking `[MODEL_POLICY_VIOLATION]` warning when an interactive session uses a blocked model.

## Unified queue triage (`/fyr-triage`)

`/fyr-triage [backlog|dream|all]` is the single queue front door feeding Agent Briefs, `/fyr-swarm`, and `/fyr-retro` (`ADR-552`). It runs inline in the main thread without adding a `triage` subagent.

- **`default` / `backlog`:** Triages GitHub issues/PRs, `TODO.md` `## Backlog`, and open project `BUG-*` records only. Excludes `DREAM.md` proposals unless you pass an explicit `PROPOSAL-*` ID.
- **`dream`:** Combines `DREAM.md` `PROPOSAL-*` rows with internal `/fyr-dream` Steps 1–4 `MEMORY-*` checks in one numbered list. Approved rule, skill, procedure, memory, and promoted-memory items hand off conditionally to `/fyr-retro` pre-triaged apply. Non-escalating runs apply rejections and memory edits directly. Escalations record under `Triage Dream — <project> (<date>)`, preserving the `Retro —` cursor of `/fyr-retro`. Code and bug proposals route to Agent Briefs or `/fyr-swarm`. Verified harness checkouts auto-detect `/fyr-retro --harness` apply; consumer repos keep harness proposals `queued` (`ADR-070`).
- **`all`:** Runs `backlog` and `dream` together in one grouped view with one numbered approval list.
- **Direct skills and evals:** `/fyr-retro` stays directly callable and remains the sole owner of the `dreamer` subagent. `/fyr-dream` stays intact as the internal memory consolidation engine. Eval row `triage-dream` covers this flow alongside `triage`, `dream`, `retro`, and `dreamer`.

## Drift and trace checking

`fyr check` (`internal/check`, `SPEC-fyr-docs-harness`) runs read-only drift, style, budget, scaffold, and trace checks. It scans tracked Markdown (skipping `DREAM.md`, `TODO.md`, `ROADMAP.md`, `PLAN.md`, `.fyr-noindex`, and vendored dirs) plus `current` records. `todo-sync` flags open `PLAN-*`/`BUG-*` missing from `TODO.md` and emits advisory `dream-proposal-sync:` / `dream-proposal-orphan:` notes for `DREAM.md` (`ADR-548`). `TODO.md` `## Backlog`, `ROADMAP.md` `## Planned`, and `DREAM.md` `## Auto / Proposals` share the `ADR-552` short-row format (`MaxProposalSummaryRunes = 80`, verbatim backticked IDs). Checkboxes stay in `TODO.md` `## Now` only.

1. **CLI and path parity (`docsRule`):** Intersects binary flags with AST-scanned `cmd/fyr/*.go` `FlagSet` calls (`internal/check/flags_ast.go`). It verifies every `fyr` command, repo-relative path, heading anchor, and undocumented flag (`flag-undoc`).
2. **Track 1 style and DB safety (`docs-style`):** Runs five hard rules on git human docs (`internal/check/style.go`). They check frontmatter, guarded destructive blocks, `<= 12` Mermaid nodes, `<details>` for `> 12`-row tables, and banned fluff. Agent-only `brain.db` `guide` and `deploy` records run frontmatter and destructive-command safety checks only. Advisory `docs-style-note` hints (`< 80%` STE, `<repo>/.agents/glossary.json`) run on git Track 1 docs only.
3. **Budgets, frontmatter, and tests (`budget`, `frontmatter`, `test-ref`, `eval-overfit`, `design-ref`, `bug-trail`):** Caps `context/*.md <= 15,000 B`, `context/*.md + rules/*.md <= 24,000 B`, and root `AGENTS.md <= 4,500 B`. Blocks `> 15`-line box-drawing trees and lints `SKILL.md` descriptions (`<= 140` chars). Enforces `agentFrontmatterRule` for non-empty known `tools:` in `agents/<name>/agent.md` (`BUG-008`). Checks `Test*` attribution (`internal/check/test_attr.go`), `eval-overfit`, and `design-ref`. Verifies graduated `BUG-*` records cite live tests plus `Fix` and `Prevention` sections (`bug-trail`).
4. **Specs and requirements (`specsRule`, `spec-structure`, `requirementsRule`):** Flags unlinked or stale `SPEC-*` records and requires five `##` headings (`Purpose`, `Interfaces`, `Data`, `Failure modes`, `Verification`). `requirementsRule` verifies `PRD.md` enforcement sites while skipping local-only record IDs on fresh clones.
5. **Trace completeness (`tracesRule`):** Maps `PRD.md` requirements to `SDD.md` components, maps components to `TDD.md` tests, and confirms each `Test*` exists.
6. **Mandatory 9-item scaffold (`scaffold-docs`):** `scaffoldDocsRule` (`internal/check/scaffold.go`) enforces 9 non-symlink root items (`ADR-549`). Those items include `README.md`, `AGENTS.md`, `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, and `docs/`. Partial `.agents/` trees emit `scaffold-docs-note`, and legacy `LOG.md` emits `scaffold-log-note` pointing to `fyr record log`.

Run `fyr git-check` after any write-capable subagent dispatch. It audits `git status`, unpushed commits, and `git tag` in one read-only call.

## Out-of-band hang inspection (`fyr watch`)

`fyr watch --check` (`internal/watch/watch.go`, `internal/watch/inspect_ro.go`) inspects session stores, scratch artifacts, and child processes in `< 25 ms` without calling an LLM. It opens `.agents/scratch/search.db` read-only, filters ended sessions, and checks Linux `/proc` or macOS `ps`. Exit codes are `0` (clear), `1` (findings), or `2` (invalid `--conv` ID or store error).

- **`[INTERACTIVE_WAIT]`:** Flags child processes waiting on interactive stdin or OpenSSH `(yes/no)?` prompts (`internal/watch/inspect_files.go`).
- **`[STUCK_NO_PROGRESS]`:** Flags active sessions idle past `--idle-sec` with stale scratch artifacts.
- **`[BUDGET_NEAR_LIMIT]`:** Warns when tool calls reach `>= 80%` of the `40` or `120` subagent budget.

## Next steps

Review the full engineering lifecycle, inspect installed skills and subagents, or check CLI flags:

- See all flags in the [CLI Reference](../docs/cli-reference.md) ([`fyr verify`](../docs/cli-reference.md#fyr-verify), [`fyr gate`](../docs/cli-reference.md#fyr-gate), [`fyr land`](../docs/cli-reference.md#fyr-land), [`fyr close`](../docs/cli-reference.md#fyr-close), [`fyr check-intent`](../docs/cli-reference.md#fyr-check-intent), [`fyr checkpoint`](../docs/cli-reference.md#fyr-checkpoint), [`fyr continue`](../docs/cli-reference.md#fyr-continue), [`fyr check`](../docs/cli-reference.md#fyr-check), [`fyr watch`](../docs/cli-reference.md#fyr-watch), [`fyr models`](../docs/cli-reference.md#fyr-models), [`fyr state`](../docs/cli-reference.md#fyr-state)).
- Run `fyr list` for the current skills and subagents, and `fyr models --refresh` for live role picks.
- Read the [Workflow Guide](../Workflow.md) and [Telemetry, Trajectories & Reports](metrics-and-reports.md).
