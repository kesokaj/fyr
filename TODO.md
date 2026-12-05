# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Active plan:** `PLAN-2026-12-06-0007-plan-p1-auto-hardening-w1-w4-2026-12-06` — Wave 1 (parallel `/fyr-swarm`: Phases 1, 2, 3a, 4)

- [ ] Phase 1 — W1: `SessionDigest` filtering & cross-repo attribution (`internal/auto/{session_digest,learning_input,learning_input_sections,drafts}.go` + tests)
- [ ] Phase 2 — W2: Narrow `[KICKOFF_GUARD]` resume header detection (`internal/hooks/guard/hook_pretool_ask.go` + guard/search tests)
- [ ] Phase 3a — W3a: `Auto / Proposals` display cap (`20` rows + overflow footer), `trail.NormalizeProposalFilePath`, `brain.DisplayedRepoProposals`, and `fyr check` parity
- [ ] Phase 4 — W4: Update `security-checklist.md`, `go-review.md:66`, and `skills/golang/SKILL.md:54` + root secret/content test pins

## Next

- Wave 2 (`Phase 3b`, after Phases 1 & 3a): W3b general `30d` TTL, retired skill/workflow expiry, unified `Auto`/`Dream` bucket, and strict `(target, file)` open-proposal dedup
- Wave 3 (`Phase 5`, coordinator-only): isolated E2E smoke, docs & `TODO.md` sync, `fyr verify`, `reviewer` + `security` review, `/fyr-handoff`

## Backlog

- 2026-12-05 — [P1] `internal/auto/session_digest.go` (W1): strip `<USER_REQUEST>` XML wrappers and exclude `read_file` rule/skill bodies from `SessionDigest` `Request`/`Decisions`/`Errors`, and stop attributing global-digest auto proposals to non-`fyr` workspaces (source: `PROPOSAL-2026-12-02-0313-auto-project-filter-rule-skill-file-reads-and-wr`).
- 2026-12-05 — [P1] `internal/hooks/guard/hook_pretool_ask.go` (W2): narrow `[KICKOFF_GUARD]` (`hasKickoffResumeHeader`) so interactive prompts starting with `Project: ... Run fyr resume` (e.g. `/fyr-feature` interviews) do not block `ask_question` (source: `PROPOSAL-2026-12-03-1806-dream-project-pretooluse-kickoff-guard-and-coord`).
- 2026-12-05 — [P1] `internal/brain/export_sync.go`, `internal/trail/todo_log.go`, `internal/auto/proposal_consolidate.go`, `internal/auto/eval_proposals.go`, `internal/dream/proposals_dedupe.go` (W3): add a display cap, general TTL auto-expiry (including retired skill/workflow targets), and stricter `(target, file)` deduplication for `TODO.md` `## Auto / Proposals` before re-enabling `fyr auto` (source: 2026-12-05 v11.0.0 auto/proposal triage).
- 2026-12-05 — [P1] `skills/fyr-review/references/security-checklist.md` & `skills/review-standards/references/go-review.md` (W4): add Python `\Z` vs `$` regex anchoring, `shutil.which` untrusted-`cwd` safety, static-lexer threat-model boundary, and batched `bash`/`dash` empirical probing to `security-checklist.md`; replace constant-folded string-concatenation guidance in `go-review.md:66` with runtime non-constant assembly (source: `PROPOSAL-2026-12-02-1806-dream-harness-check-python-validation-regexes-fo`, `PROPOSAL-2026-12-02-1806-dream-harness-validate-and-return-absolute-paths`, `PROPOSAL-2026-12-02-1705-dream-harness-require-runtime-non-constant-const`, `PROPOSAL-2026-12-03-1503-dream-harness-define-static-lexer-threat-model-b`, `PROPOSAL-2026-12-03-1301-dream-harness-batch-non-mutating-bash-and-posix`).
- 2026-12-05 — [P2] `workflows/release_gate.py` & `skills/fyr-feature/references/cold-reader-and-gates.md` (W5a–W5b): add explicit sibling-shard non-blocking note to `_reviewer_spec` in `workflows/release_gate.py` (matching `_security_spec`), and add coordinator-only closing-phase check (`BUG-540`) to `skills/fyr-feature/references/cold-reader-and-gates.md` (source: `PROPOSAL-2026-12-04-0012-auto-harness-clarify-preflight-shard-reviewer-ve`, `PROPOSAL-2026-12-04-0008-dream-harness-keep-coordinator-only-closing-step`).
- 2026-12-05 — [P2] `skills/fyr-swarm/SKILL.md`, `agents/reviewer/agent.md`, `agents/security/agent.md`, `agents/builder/agent.md`, `rules/agy-dispatch.md`, `AGENTS.md` (W5c–W5d): require symbol-definition lookup before `Files:` leases and verbatim acceptance criteria on `fyr land --judge`; add turn-0 append-only `$HOME/.local/bin/fyr` + `python3 -B` hygiene and aligned `BLOCKED` verdict enum in reviewer/security/builder agent prompts & `agy-dispatch.md`; document `go test -count=1 .` root ratchet check in `AGENTS.md` (source: `PROPOSAL-2026-12-03-0114-auto-harness-require-symbol-definition-lookup-be`, `PROPOSAL-2026-12-02-1409-dream-harness-pass-verbatim-plan-acceptance-crit`, `PROPOSAL-2026-12-03-1301-dream-harness-move-turn-0-fyr-binary-path-and-ra`, `PROPOSAL-2026-12-03-0014-auto-harness-graduate-local-bin-fyr-path-fallbac`, `PROPOSAL-2026-12-03-0014-auto-project-require-root-go-test-count-1-check`).
- 2026-12-05 — [P2] `internal/search/structural_signals_coupling.go` (W6): account for cross-language Go-to-Python test/workflow script edges so `sig:global:hidden_coupling` and `structural_regression` stop firing false alerts on `workflows_test.go` <-> `workflows/*.py` pairs (source: `PROPOSAL-2026-12-02-1503-dream-project-handle-cross-language-go-python-an`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
