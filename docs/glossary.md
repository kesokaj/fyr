# Glossary — `fyr`

This glossary defines stores, hooks, and workflow terms in `fyr`. Specs and living records live in `brain.db`, not repo files.

## Stores and Records

Local SQLite stores hold records, indexes, and session telemetry.

| Term | Definition |
|---|---|
| `brain.db` | Store at `~/.config/fyr/brain.db` (schema `v7`) for project and global records, memory, proposals, SIM, and `activity_log`. |
| `activity_log` | Reverse-chronological project activity table in `brain.db` (`v7`, `ADR-549`) replacing retired `LOG.md`; query or append via `fyr record log`. |
| `search.db` | Derived index at `.agents/scratch/search.db` (`--global`: `~/.config/fyr/search.db`) for FTS, AST graphs, and read ledgers (`fyr index --rebuild`, `fyr gc run --scope db`). |
| `metrics.db` | Store at `~/.config/fyr/metrics.db` for session shapes (tools, verbs, tokens, evals, digests) without prose. |
| `trail.jsonl` | Optional repo export at `.agents/trail.jsonl`. Write with `fyr record export`; load with `fyr record sync`. |
| `SPEC-*` | Surface contract in `brain.db`, not a repo file. Read with `fyr record get SPEC-*` or list with `fyr record list --kind spec`. |
| `SIM` | Global Self-Improvement Memory ledger in `brain.db` tracking harness issues, fixes, and verdicts (`fyr auto sim list`). |
| `.fyr-gc.json` | Portable `0600` directory marker (`mode: dir\|children\|strip`, `ttl`, `producer`) authorizing `fyr gc` removal after expiry. |
| `.gc-manifest.json` | `flock`-locked manifest at `.agents/scratch/.gc-manifest.json` tracking disposable single-file TTLs and `keep` pins. |
| `.fyr-keep` | Highest-precedence protection pin (`<dir>/.fyr-keep` or `<file>.fyr-keep`) blocking `fyr gc` removal. |

## Runtime, Hooks, and Workflows

These terms govern hook gates, worker leases, and component IDs.

| Term | Definition |
|---|---|
| `TokenKnee` | Calibrated context limit (`60%` of window, capped at `180k`/`300k` degradation onset) where quality drops. Hooks warn here to trigger handoff. |
| `Kickoff` | Zero-question brief setting goal, leased files, checks, and constraints for an autonomous run. |
| `Files:` lease | Allowed path or glob list for a worker. `fyr gate` and `fyr land` reject diffs outside it. |
| `GANNET` | Canary word ending assembled context (`AGENTS.md`). Tests check it to confirm full load. |
| `M1–M29` | Component IDs in `SDD.md` traced in `TDD.md`: `M1`–`M4` harness content, `M5`–`M29` Go packages (`M9` merged; `M16`–`M18`, `M27` retired). |
| `COORDINATE_SUBTASKS` | Advisory `PreInvocation` directive for `>= 3` feature or task slices; hard `[COORDINATOR_GUARD]` blocks require an opt-in `coordinator-only` marker (`VET_FIRST` retired in `v11.0.0`, `ADR-546`). |
| `DraftsOnly` | `fyr auto` mode using a scratch workspace without cloning git, writing JSONL drafts on dirty or non-git dirs. |
| `scaffold-docs` | `fyr check` rule enforcing the 9-item Git scaffold (`README.md`, `AGENTS.md`, `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, `docs/`; `ADR-549`). |
| `/fyr-triage` | Unified queue front door (`backlog`\|`dream`\|`all`; `ADR-552`). Routes backlog items, `DREAM.md` proposals, and `MEMORY-*` verdicts to Agent Briefs, `/fyr-swarm`, or `/fyr-retro` apply. |
| `Short-row queue` | Uniform `ADR-552` queue row (``- YYYY-MM-DD · [<tag>] <summary <= 80 runes> (`<ID>`)``) for `TODO.md` `## Backlog`, `ROADMAP.md` `## Planned`, and `DREAM.md` `## Auto / Proposals`; checkboxes stay in `TODO.md` `## Now`. |

## Track 1–5 Documentation Taxonomy

`Track 1–5` separates human docs from agent files and SQLite records.

| Track | Scope |
|---|---|
| Track 1 | Git human docs (`README.md`, `SDD.md`, `TDD.md`, `Workflow.md`, optional `DESIGN.md`, `docs/`, `features/`), checked for STE (~80%). |
| Track 2 | Agent files (`AGENTS.md`, `context/`, `rules/`, `skills/`, `agents/`) and SQLite stores (`brain.db`, `search.db`, `metrics.db`). |
| Track 3 | Shared contracts (`PRD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, plus `SPEC-*` and `PLAN-*` in `brain.db`). Queue files use the `ADR-552` short-row format. |
| Track 4 | Ephemeral projections (`fyr ast --slice`, `--symbol`, `--contracts`, `--skeleton`), never committed. |
| Track 5 | Immutable trail (`change`, `adr`, `handoff`, `review`, `retro`, `bug`, `testing`) and `activity_log` (`fyr record log`) in `brain.db`. |
