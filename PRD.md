# PRD — fyr

What `fyr` and the harness are for, who they serve, and what must never drift.
Status: current · Owner: the operator · Last updated: 2026-12-22 · Design: [SDD.md](SDD.md) · Technical design: [TDD.md](TDD.md)

> Immutable without the operator's explicit approval. Agents never edit this file.

## Problem

`agy` sessions start stateless inside one 24,000-byte rules block (Known limits); without a harness, rules repeat each session, decisions vanish, and files drift across machines.

## Users

- **Operator:** Go/TS (or custom `AGENTS.md`) engineer on Linux/macOS (`Apple Silicon`) deciding architecture.
- **Sessions:** `agy` CLI and subagents reading context, loading skills, and keeping the trail.

## Goals

| # | Goal | Metric | Baseline | Target |
|---|---|---|---|---|
| G1 | Global context stays small | hand-written bytes (`TestRenderedContextUnderTarget`) | 14,876 (2026-10-29) | ≤ 15,000 |
| G2 | Repo project rules stay small | `wc -c AGENTS.md` | 2,408 (2026-11-27) | ≤ 4,500 |
| G3 | Docs agree with binary | `fyr check` findings on `main` | 2 (2026-10-29) | 0 at release |

## Non-goals

- **Daemons, proxies, commit gates, CI:** enforced by reading and `< 250 ms` fail-open hooks (`~/.gemini/config/hooks.json`, R3; ADR-511, ADR-522).
- **Plugin/marketplace packaging:** namespaces rename skills and subagents.
- **Real-home `settings.json` edits:** deploys `~/.gemini/config/` only; writes `settings.json` solely in isolated homes (`~/.config/fyr/{eval,sandbox}/<project>/`, `~/sandbox/fyr-auto/`, `~/.config/fyr/dream-agy-home-<pid>/`), never real `$HOME` (ADR-062, ADR-522).
- **Symlinking customization dirs:** copies avoid dangling symlinks and work on binary places.

## Must — non-negotiable

<!-- Numbered R0…; struck items stay as "R3 — struck <date>: <why>". Anchor tests capped at 2–5 per item (ADR-550). -->

Traced in [SDD.md](SDD.md) (R → M) and [TDD.md](TDD.md) (M → tests).

- **R0** — Purpose: the second brain of the Antigravity CLI.
  <!-- provenance: the operator, 2026-10-24; enforced by: TestHarnessMap, TestAddGetEditList, TestSearchRanksARecordAboveAFile -->

  Second brain and build controller for `agy`, with no custom runner (`relay` retired; parallel work uses `invoke_subagent`, `run_workflow`, `swarm`). Deploys harness/hooks (`install`), trail/memory/activity log (`record`, `search`, `memory`), shapes (`metrics`, `report`), policy-backed model routing (`models`, `models policy`, canonical `class` over `models-overrides.json`, curated defaults, 24h Rank snapshots, `unknown`), opt-in two-stage archive/delete retention (`conversations`, gating on `auto`/`metrics ingest` readiness, keeping latest/project), opt-in continuation (`continue`, loopback `CreateConversation` under hop-cap, stall, redaction, clean-tree, worker/release guards), fail-closed GC (`gc`, sweeping only labeled expired `.fyr-gc.json`/`.gc-manifest.json` respecting `.fyr-keep`, never unlabeled/durable records, compacting `search.db`), detached dependency mapping (`ast --impact`/`--impact-diff`, impact advisories, route-drift), and multi-stack build control (`verify`, `gate`, `land`, `close`, `check-intent`, `checkpoint`, `watch`, `check`). `fyr search` splits into `search`, `hook`, `ast`, `vet` (`v9.x` shims, `EXECUTE_IMPROVED_PROMPT`, `VET_FIRST`, auto skill-digest dumps retired). Opt-in `fyr auto` (R3) runs isolated self-improvement; no daemon/proxy acts on sessions.

- **R1** — One source, one vendor.
  <!-- provenance: the operator, 2026-10-24; enforced by: TestAgentsInstallAsWritten, TestRenderedContextFitsAntigravityBlock -->

  `context/AGENTS.md` (+ `context/*.md`) is the sole global context, deployed only to `agy`. Subagents (`agents/<name>/agent.md`) install unchanged; nothing generated commits. (ADR-062.)

- **R2** — Standards, not vendor formats.
  <!-- provenance: the operator, 2026-09-03; enforced by: TestInitProjectRootDocs, TestSkillDirWithoutSkillMdIsSkipped, TestLintAllowListPerKind -->

  Context follows agents.md (`AGENTS.md` at every level; no vendor copy or source-side template). Skills follow Agent Skills `SKILL.md` and drop into `skills/` unchanged.

- **R3** — No daemons, no gates, no CI; two exceptions.
  <!-- provenance: the operator, 2026-09-03; enforced by: TestHookHardDeadlineFallsBackToAllow, TestAutoOnWritesTheConfigAndTheTimer, TestApplyHappyPath -->

  Behaviour comes from context, skills, and subagents — no daemons, proxies, commit gates, or CI; git is backup/versioning only. Two exceptions:
  - **1 — `fyr auto` (hourly OS timer):** `on` installs, `off`/`uninstall` removes; gated by `~/.config/fyr/auto.json` (missing/corrupt = off; `off`/`pause`/`resume` lockless; `pause` sets `paused_until`, skipping dream + workers). Ingests metrics first (R4) and piggybacks opt-out 24h Rank, daily auto-GC, and incremental index refresh (zero new timers).
    - *Dream (`fyr dream`):* sweeps non-sandbox workspaces idle `>= 1h` and changed; redacts inputs/digests before policy-routed tool-free plan mode (never `--dangerously-skip-permissions`) in operator home or `~/.config/fyr/dream-agy-home-<pid>/`; writes `metrics.db` ratings, global `brain.db` proposals, `activity_log`, and clean-`main` `DREAM.md` `## Auto / Proposals` sync (never pushes; skips dirty/non-`main`, `15m` activity, `release.lock`/`preflight.lock`, paused, `G9_DAILY_CAP`).
    - *Workers (R6, R8, R10):* re-read `auto.json` per workspace/apply; need AC + quota (`>= 50%` 5h, `>= 30%` week; unreadable = under); max 4/day, 30m (tamper resets off). Scoped to `skills/`, distilled skills, skill-search asks, derived memory (never consumer code/docs except clean-`main` `DREAM.md`/`TODO.md` sync). On clean non-ahead harness checkouts, `fyr` (never model) squashes `work/auto-*` into one revertible commit after `# auto: test`, `fyr check`, and eval gate (`<= 24` sessions in `~/sandbox/fyr-auto/`); other places stay branch/sandbox/proposal. Never pushes, installs third-party skills/MCP/deps, or lands denied paths (`PRD.md`, `AGENTS.md`, `context/`, `rules/`, `agents/`, Go tests/fixtures); rules need approval, skills need approval or eval gate.
  - **2 — CLI hooks (`~/.gemini/config/hooks.json`):** 5 events (`SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`), one-shot (`fyr hook`); `< 250 ms` fail-open (`~200 ms` -> `allow`/exit 0, no `go`/`git`/network; bypass `no-hooks`). Hook SQLite caps `busy_timeout` (`<= 30 ms` RO / `<= 40 ms` RW) and fails open on `SQLITE_BUSY`. Lean `PreInvocation` (`< 30 ms`) handles rehydration, memory recall, knee/auto-continue (`< 1 ms` RO `continuation.json`), slash routing, and advisory `>= 3`-slice hints (never `BUG`/`REVIEW`; no hard edit denials). `SessionStart` emits partial-scaffold notices and spawns `<= 1` throttled `flock`-locked detached child each for opt-in `conversations prune`, default-ON auto-GC (`24h`; off: `fyr gc off`/`no-gc`/`FYR_NO_AUTO_GC=1`), and `30s`-debounced `index` refresh (also write-bearing `Stop`; off: `FYR_NO_AUTO_INDEX=1`/`no-hooks`). `PreToolUse` enforces skeleton clamp (`>= 600` lines / `32 KiB`, no arg rewrite), advisory `[UNCHANGED]` (`<= 250` lines / `<= 12 KiB`; hard dedup above), once-per-file `[IMPACT]` (`<= 400 B`, `<= 20 ms`), policy routing/class parity (zero network in hooks/`--pick`), `[LEASE_DRIFT]`, and stdin/churn/budget/grep guards. `Stop` emits stamp nudges, intent-drift cues, and advisory `[IMPACT_GAP]` (no tests); `watch`/`gate`/`check-intent`/`checkpoint` run one-shot.

- **R4** — One binary, one dependency, easy on and off.
  <!-- provenance: the operator, 2026-09-29; enforced by: go.mod, TestInstallStatusResyncUninstall, TestUninstallKeepsMetricsStore -->

  Single Go binary; sole dep pure-Go `modernc.org/sqlite` (search, metrics, brain, RO dream; pinned, unvendored; zero SQLite in co-change miner); stdlib Landlock (444–446)/`sandbox-exec`; new deps/cgo need PRD change. Search DBs (`.agents/scratch/search.db`, `~/.config/fyr/search.db`) are rebuildable `auto_vacuum=INCREMENTAL` caches with bounded behavioral/co-change tables; `metrics.db` (shape-only, no args/prose) and `brain.db` (`v7`: trail, memory, feedback, proposals, SIM, `activity_log`) migrate forward and survive `uninstall`; `.agents/trail.jsonl` syncs on demand. Antigravity SQLite opens read-only; `conversations`/`continue` act only via loopback `ConversationService` HTTP+JSON. `install` is idempotent, managed-only, zero real-home `settings.json`; `uninstall` removes manifest + timers and keeps `auto.json`, `auto/`, `retention.json`, `retention/`, `continuation.json`, `continuation/`, `gc.json`, `gc/`, `models-policy.json`, `models-overrides.json`; `update` refuses dirty trees. (ADR-045, ADR-549.)

- **R5** — Hand-added customizations are first class.
  <!-- provenance: the operator, 2026-09-03; enforced by: TestInstallStatusResyncUninstall, TestAdopt -->

  Drop files in `skills/`, `agents/`, `commands/`, or `rules/` (hand, `npx skills add`, `fyr adopt`) + `fyr install` — zero registration, manifest, or code edits.

- **R6** — Development never touches the real home.
  <!-- provenance: the operator, 2026-09-03; enforced by: TestEvalRefusesWithoutHome, TestEvalRefusesItsHome, AGENTS.md -->

  Tests/dev writes pass scratch `--home`, including hook index refreshes (honoring `realhome_guard.go`, refusing `--global`/`--rebuild`/`--register` exit `2`, off in sandboxes via `FYR_NO_AUTO_INDEX=1`). `fyr eval` needs `--home` outside real `$HOME`/checkouts and fail-closed `isolate` confinement (`EACCES` outside). Real `$HOME` deploys are operator-only unless `DEPLOY-local` § Operator steps grants checkpoint permission from clean pushed checkout. (ADR-505, ADR-522.)

- **R7** — Projects remember and stay resumable.
  <!-- provenance: the operator, 2026-09-03; enforced by: TestAddGetEditList, TestExportByteStable, TestScaffoldDocsCheck -->

  Projects keep gitignored `.agents/scratch/` (`0600` compact ledgers, protected `index.lock`/`index-hook.stamp`), nine tracked root items (`README.md`, `AGENTS.md`, `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md` active work, `ROADMAP.md` planned, `DREAM.md` proposals, `docs/`; `ADR-549`), and non-deleted `brain.db` trail + `activity_log` (Git `LOG.md` retired; close writes one handoff with verify digest + `activity_log`). Scaffolded projects stay buildable, testable, deployable, and releasable from Git alone without `brain.db`; `.agents/trail.jsonl` syncs on demand. Validity-scored memory (`semantic`/`procedural`/`episodic`, `< 0.40` hidden) and SIM stay out of trail exports (zips need `--include-memory`). State lives in `~/.config/fyr/`; `auto` reports stay local (R3); root-doc traceability/size ceilings follow `ADR-550`.

- **R8** — One delivery channel, and it is `fyr`.
  <!-- provenance: the operator, 2026-09-17; enforced by: TestHarnessMap, TestGlobalOnlyKinds, TestRankFeedOffline -->

  Three channels only — checkout, embedded binary, or zip (`fyr update --from-zip <file>`) — updated via `fyr update`; no consumer vendoring, copy, service, or dep. `feedback`, `proposal`, and SIM are global-only (project refused; Go projects 1-line metadata into `DREAM.md` `## Auto / Proposals` + `activity_log`); memory/SIM never export to trail (R7). Five outbound flows: (1) redacted dream prompt (R3); (2) isolated `fyr eval` (unredacted sandbox); (3) isolated `fyr auto` workers (sandbox + redacted inputs); (4) unredacted missing-skill queries (skills.sh/npm); (5) opt-out 24h read-only HTTPS `GET` to `https://llmleaderboard.com/api/{changes,models/comparison,rank-index}` (zero user/project/auth data, never `/api/subscriptions`, off via `--offline`/`FYR_OFFLINE=1`/`rank_feed: "off"`, never in hooks/`--pick`). Workers need fail-closed `isolate` (R6) + tripwires (OS confines filesystem, not network; `command(*)` keeps network); experience returns only via operator or eval-gated `fyr auto` commits (R9).

- **R9** — Three procedures, set in stone.
  <!-- provenance: the operator, 2026-10-24; enforced by: TestHarnessMap, TestUpdateNeverInstallsDirtyTree, skills/fyr-release/SKILL.md -->

  Three procedures only (`README.md` § How it works): **Install** (clone or binary via Releases/`gh release download`/`go install` + `fyr install` -> `~/.gemini/config/`, no repo); **Update** (operator pushes `main` or `fyr auto` commits eval-gated `skills/`; checkout refuses dirty trees, ff's, rebuilds, reinstalls; binary checks HTTPS `SHA256SUMS`, replaces binary, reinstalls; zip blocks traversal, checks adjacent `SHA256SUMS` else `UNVERIFIED`, installs via running binary, deletes temp dir; nothing pushes); **Release** (`/fyr-release vX.Y.Z`, operator turn; refuses 0-tag repos without semver tag: review, verify, scoped `fyr eval`, tag `main`, publish binaries, tree zip, unsigned `SHA256SUMS`). Changes need approval, ADR, and one commit for code, docs, map. (ADR-053, ADR-546.)

- **R10** — One behaviour on every place.
  <!-- provenance: the operator, 2026-10-24; enforced by: TestTimerMacOS, TestIsolateLandlockDeniesOutsideWrite -->

  Identical across all three channels (R8) and Linux/macOS, including fail-closed confinement (R6, R8); checkouts land `skills/` commits while binary/zip places queue proposals (R3, R8). Limits live in Known limits. (ADR-047, ADR-522.)

## Should — expected unless a decision says otherwise

None: all items are Must.

## Could — welcome when cheap

None.

## Known limits

- **24,000-byte rules block:** `agy` concatenates `~/.gemini/config/rules/*.md` into one block and drops overflow (BUG-085, ADR-051); tests pin context + rules `<= 19,500 B`.
- **Global root:** `~/.gemini/config/` is Linux/macOS verified, not vendor-guaranteed.
- **Unenumerable tools:** unknown `tools:` hang subagents; `fyr install` fails closed.
- **IDE out of scope:** `agy` CLI only.
- **OS isolation:** `agy --sandbox` confines terminal only; `fyr eval`/`auto` require Landlock (5.13+, 444–446) or macOS `sandbox-exec`, failing closed without Docker/host fallback (ADR-522).
- **Compaction:** CLI-controlled; `checkpoint` ledgers and `rules/session-sizing.md` govern proactive pre-compaction and handoffs (ADR-058, ADR-540).

## Open questions

- ~~`fyr check` R → M → T trace verification (PLAN-2026-10-29-root-docs-and-fyr-serve row 7).~~ Answered 2026-10-29: yes (D40), built row 10 (D54).
