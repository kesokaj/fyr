# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-05 — [P2] `workflows/release_gate.py` & `skills/fyr-feature/references/cold-reader-and-gates.md` (W5a–W5b): add explicit sibling-shard non-blocking note to `_reviewer_spec` in `workflows/release_gate.py` (matching `_security_spec`), and add coordinator-only closing-phase check (`BUG-540`) to `skills/fyr-feature/references/cold-reader-and-gates.md` (source: `PROPOSAL-2026-12-04-0012-auto-harness-clarify-preflight-shard-reviewer-ve`, `PROPOSAL-2026-12-04-0008-dream-harness-keep-coordinator-only-closing-step`).
- 2026-12-05 — [P2] `skills/fyr-swarm/SKILL.md`, `agents/reviewer/agent.md`, `agents/security/agent.md`, `agents/builder/agent.md`, `rules/agy-dispatch.md`, `AGENTS.md` (W5c–W5d): require symbol-definition lookup before `Files:` leases and verbatim acceptance criteria on `fyr land --judge`; add turn-0 append-only `$HOME/.local/bin/fyr` + `python3 -B` hygiene and aligned `BLOCKED` verdict enum in reviewer/security/builder agent prompts & `agy-dispatch.md`; document `go test -count=1 .` root ratchet check in `AGENTS.md` (source: `PROPOSAL-2026-12-03-0114-auto-harness-require-symbol-definition-lookup-be`, `PROPOSAL-2026-12-02-1409-dream-harness-pass-verbatim-plan-acceptance-crit`, `PROPOSAL-2026-12-03-1301-dream-harness-move-turn-0-fyr-binary-path-and-ra`, `PROPOSAL-2026-12-03-0014-auto-harness-graduate-local-bin-fyr-path-fallbac`, `PROPOSAL-2026-12-03-0014-auto-project-require-root-go-test-count-1-check`).
- 2026-12-05 — [P2] `internal/search/structural_signals_coupling.go` (W6): account for cross-language Go-to-Python test/workflow script edges so `sig:global:hidden_coupling` and `structural_regression` stop firing false alerts on `workflows_test.go` <-> `workflows/*.py` pairs (source: `PROPOSAL-2026-12-02-1503-dream-project-handle-cross-language-go-python-an`).
- 2026-12-06 — [left: operator] `internal/auto/proposal_dedupe_test.go:642`: replace pre-existing compile-time string concatenation (`"gh" + "p_FAKEPROPOSALTITLE12345"`) with runtime `strings.Join` per updated `golang` / `go-review` synthetic-credential pin (source: `REVIEW-2026-12-06-1004-release-v11-1-0`).
- 2026-12-06 — [left: operator] `workflows/fyr_workflow_lib.py:17-21`: switch `_SAFE_ARTIFACT_NAME_RE` (and anchored validation regexes) from `$` to `\Z` as defense-in-depth alongside W5a–W5b workflow hygiene (source: `REVIEW-2026-12-06-1004-release-v11-1-0`).
- 2026-12-06 — [left: operator] `internal/brain/export_sync.go`: pre-existing modularity debt (`659` LOC while `internal/brain` sits at the `35/35` package file ratchet) (source: `REVIEW-2026-12-06-1004-release-v11-1-0`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
