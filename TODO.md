# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-05-1247-v11-3arm-benchmark-provenance` — **Phase 5: Full `TODO.md` `## Backlog` Clearance (Excluding `## Auto / Proposals`)**
- [ ] Fix `internal/auto/worker.go` (`finishPassBranch`: check `r.again(root)` before `evalGateBranch`) and `internal/symgraph/{rank,slice_render,symbols_ts,sym_graph_bounded}.go` (`maxB <= 0` guard, post-open `f.Stat()` + `io.LimitReader`, skip `tsFindAssignEq` on TS generic default type params `<T = string>`, deduplicate/split `sym_graph_bounded.go`) with red-first tests (`who: AI`)
- [ ] Sync `brain.db` spec parity (`SPEC-fyr-sim` § 1, `SPEC-fyr-eval`, `SPEC-fyr-pre-hook-coordinator`) and pass `fyr check` (`0 findings`) (`who: AI`)
- [ ] Complete hygiene & modularity polish (remove unused `checker.lineCount`, strengthen `TestSymbolCitationFilesCleanOfSecretPatterns`, split oversized files `< 400` LOC without breaching package caps, move `TestPreflightAndRetroSkillRemediationPins`), clear all 5 `left: operator` rows from `## Backlog`, reinstall locally on Dave, commit & push `main` (`who: AI`)
- [ ] Apply recommended v11 model routing policy on Dave (`fyr models policy set ...`) and clear its `[operator]` row from `## Backlog` (`who: user`)
- [ ] Cut and publish `/fyr-release v11.0.0` from an operator turn, clear the final `[operator]` row so `## Backlog` is empty, and close `PLAN-2026-12-05-1247-v11-3arm-benchmark-provenance` (`who: user`)

## Next

## Backlog

- 2026-12-05 — [operator] Apply recommended v11 model routing policy (`fyr models policy set --disable-family anthropic --failover strict --diversity cross_subfamily --soft-shed 40 --hard-shed 20`; `hydrogen:medium` for `builder`/`planner`/`documentation`/`explorer`/`dreamer`/`mechanical`; `neon:medium` for `reviewer`/`security`/`judge`/`verifier` — exact commands and optional Anthropic toggle in `TEST-2026-12-05-1223-v11-phase6-hydrogen-vs-neon-benchmark` § 5; source: `PLAN-2026-12-04-2252-plan-v11-0-0-lean-adaptive-harness-model-routing` Phase 6).
- 2026-12-05 — [operator] Cut and publish explicit versioned release via `/fyr-release v11.0.0` from an operator turn after local reinstall and policy verification (source: `PLAN-2026-12-04-2252-plan-v11-0-0-lean-adaptive-harness-model-routing` Phase 6).
- 2026-12-04 — `internal/auto/worker.go:348-354 (finishPassBranch)`: check `r.again(root)` before `evalGateBranch` so mid-worker `fyr auto pause` skips row 0 eval spend (`left: operator`, source: `REVIEW-2026-12-04-2145-preflight-v10-0-0`).
- 2026-12-04 — `internal/symgraph/{rank,slice_render}.go`: add `maxB <= 0` guard in `TruncateBytesUTF8` and post-open `f.Stat()` + `io.LimitReader` bounds in `ReadIndexable` and `readBoundedRootFile` (`left: operator`, source: `REVIEW-2026-12-04-2145-preflight-v10-0-0`).
- 2026-12-04 — `internal/symgraph/{symbols_ts,sym_graph_bounded}.go`: skip `tsFindAssignEq` on non-assignment TS `function`/method declarations with generic default type params (`<T = string>`) and deduplicate/split `sym_graph_bounded.go` helpers (`left: operator`, source: `REVIEW-2026-12-04-2145-preflight-v10-0-0`).
- 2026-12-04 — Sync `brain.db` spec parity: `SPEC-fyr-sim` § 1 (`35` action verbs / `36` CLI commands, `fyr auto pause`/`resume`), `SPEC-fyr-eval` (`evalHomeRefused`, `sharesRealState`, `FYR_EVAL_MODEL`), and `SPEC-fyr-pre-hook-coordinator` (`advanceOrSkipTurn` predicate & mid-turn skip-write policy after `9bbfc0d8`) (`left: operator`, source: `REVIEW-2026-12-04-2145-preflight-v10-0-0`).
- 2026-12-04 — Hygiene/modularity polish: remove unused `checker.lineCount` wrapper + strengthen `TestSymbolCitationFilesCleanOfSecretPatterns`, split oversized files (`creds_token.go`, `creds_sqlite.go`, `creds_sqlite_test.go`, `chunk_ast_test.go`, `sym_graph_bounded.go`, `symbols_ts.go`, `symgraph_test.go`, `guard_test.go`), and move `TestPreflightAndRetroSkillRemediationPins` from `workflows_edges_test.go` to `skills_text_test.go` (`left: operator`, source: `REVIEW-2026-12-04-2145-preflight-v10-0-0`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-04 · [project/memory] Write literal step version strings in search.db chained schema migrations (PROPOSAL-2026-12-04-0207-dream-project-write-literal-step-version-strings)
- 2026-12-04 · [project/memory] metrics.db forensic query semantics (ms timestamps, NULL sums, orphaned subagents, duplicate commits) (PROPOSAL-2026-12-04-0106-dream-project-metrics-db-forensic-query-semantic)
- 2026-12-04 · [project/proposal] Require explicit EndLine in ranged-read predicate so StartLine-only reads cannot bypass skeleton clamp (PROPOSAL-2026-12-04-0012-auto-project-require-explicit-endline-in-ranged)
- 2026-12-04 · [project/proposal] Enforce fail-closed handling on unparsed shell segments and add Bash/POSIX differential test corpus (PROPOSAL-2026-12-04-0012-auto-project-enforce-fail-closed-handling-on-unp)
- 2026-12-04 · [harness/proposal] Reinforce no-polling async wakeup and separate-command git staging in swarm and handoff skills (PROPOSAL-2026-12-04-0012-auto-harness-reinforce-no-polling-async-wakeup-a)
- 2026-12-04 · [harness/proposal] Clarify preflight shard reviewer verdict rules so sibling shards never trigger REQUEST_CHANGES (PROPOSAL-2026-12-04-0012-auto-harness-clarify-preflight-shard-reviewer-ve)
- 2026-12-04 · [project/memory] SPEC-fyr-delivery is capped at 32 KiB by TestDeliverySpecBounded; archive release notes in CHANGE records (PROPOSAL-2026-12-04-0008-dream-project-spec-fyr-delivery-is-capped-at-32)
- 2026-12-04 · [project/memory] Reuse hookDedupSentinelLine (-4) with namespaced keys instead of PendingLine (-6) for one-shot hook guards (PROPOSAL-2026-12-04-0008-dream-project-reuse-hookdedupsentinelline-4-with)
- 2026-12-04 · [project/memory] internal/hooks/guard sits at the 35/35 prod file cap and internal/search at 34/35 (PROPOSAL-2026-12-04-0008-dream-project-internal-hooks-guard-sits-at-the-3)
- 2026-12-04 · [harness/procedure] Keep coordinator-only closing steps out of workers: yes phases (PROPOSAL-2026-12-04-0008-dream-harness-keep-coordinator-only-closing-step)
- 2026-12-03 · [project/memory] Use a scratch binary and isolated --home for fyr land/verify when new CLI verbs predate real-home install (PROPOSAL-2026-12-03-2304-dream-project-use-a-scratch-binary-and-isolated)
- 2026-12-03 · [project/memory] Preserve read_ledger sentinel line reservations and literal schema-version writes in store_migrate.go (PROPOSAL-2026-12-03-2304-dream-project-preserve-read-ledger-sentinel-line)
- 2026-12-03 · [project/memory] Land CLI flag/subverb branches with a scratch fyr binary, isolated --home, and ~/.local/bin on PATH (PROPOSAL-2026-12-03-2106-dream-project-land-cli-flag-subverb-branches-wit)
- 2026-12-03 · [project/memory] Co-lease cmd/fyr/ctx_verbs.go and docs/cli-reference.md for CLI flag slices (PROPOSAL-2026-12-03-2106-dream-project-co-lease-cmd-fyr-ctx-verbs-go-and)
- 2026-12-03 · [project/memory] PreToolUse KICKOFF_GUARD and COORDINATOR_GUARD false denials on interactive resumed planning (PROPOSAL-2026-12-03-1806-dream-project-pretooluse-kickoff-guard-and-coord)
- 2026-12-03 · [project/memory] HookInput stdin JSON uses camelCase keys and stdin agent identifier (PROPOSAL-2026-12-03-1702-dream-project-hookinput-stdin-json-uses-camelcas)
- 2026-12-03 · [project/memory] Preserve isolate_git_config=False exclusively for fyr land in workflows/fyr_workflow_lib.py (PROPOSAL-2026-12-03-1610-dream-project-preserve-isolate-git-config-false)
- 2026-12-03 · [project/memory] Record headless_env isolate_git_config=False exception for fyr land (PROPOSAL-2026-12-03-1503-dream-project-record-headless-env-isolate-git-co)
- 2026-12-03 · [project/memory] Record accepted static-hook-lexer boundary and 35-file ratchet for internal/hooks/guard (PROPOSAL-2026-12-03-1503-dream-project-record-accepted-static-hook-lexer)
- 2026-12-03 · [harness/procedure] Define static-lexer threat-model boundaries and cap remediation rounds in fyr-review security checklist (PROPOSAL-2026-12-03-1503-dream-harness-define-static-lexer-threat-model-b)
- 2026-12-03 · [project/memory] internal/hooks/guard/ depends on readledger.TokenizeShellSegment across parallel slices (PROPOSAL-2026-12-03-1409-dream-project-internal-hooks-guard-depends-on-re)
- 2026-12-03 · [project/memory] Bash guard truncation, overflow, and unparsed fallbacks must not fail open in non-relay mode (PROPOSAL-2026-12-03-1409-dream-project-bash-guard-truncation-overflow-and)
- 2026-12-03 · [harness/procedure] Add empirical read-only shell probing steps for shell-parser security reviews (PROPOSAL-2026-12-03-1409-dream-harness-add-empirical-read-only-shell-prob)
- 2026-12-03 · [project/memory] internal/hooks/guard and internal/readledger share TokenizeShellSegment and lockstep allowCRLFCont threading (PROPOSAL-2026-12-03-1301-dream-project-internal-hooks-guard-and-internal)
- 2026-12-03 · [project/memory] Cover Bash arithmetic/subscript execution surfaces and dash case-bracket divergences in internal/hooks/guard (PROPOSAL-2026-12-03-1301-dream-project-cover-bash-arithmetic-subscript-ex)
- 2026-12-03 · [harness/rule] Move turn-0 fyr binary path and ranged-read rules into reviewer and security agent prompts (PROPOSAL-2026-12-03-1301-dream-harness-move-turn-0-fyr-binary-path-and-ra)
- 2026-12-03 · [harness/procedure] Batch non-mutating bash and POSIX /bin/sh probes when reviewing shell parsers (PROPOSAL-2026-12-03-1301-dream-harness-batch-non-mutating-bash-and-posix)
- 2026-12-03 · [project/memory] Thread dual-dialect CRLF continuation flag through nested readledger scanners (PROPOSAL-2026-12-03-1207-dream-project-thread-dual-dialect-crlf-continuat)
- 2026-12-03 · [harness/procedure] Empirically verify shell-parser edge cases with inert probes during reviews (PROPOSAL-2026-12-03-1207-dream-harness-empirically-verify-shell-parser-ed)
- 2026-12-03 · [project/memory] Guard CLI wrapper parsers must use matchGNULongOpt and fail closed in non-relay mode (PROPOSAL-2026-12-03-1105-dream-project-guard-cli-wrapper-parsers-must-use)
- 2026-12-03 · [project/memory] Bash parsers in guard and readledger must preserve bare CR and arithmetic quote semantics (PROPOSAL-2026-12-03-1105-dream-project-bash-parsers-in-guard-and-readledg)
- 2026-12-03 · [project/memory] redact.Redact replaces entire matching lines before downstream truncation (PROPOSAL-2026-12-03-1002-dream-project-redact-redact-replaces-entire-matc)
- 2026-12-03 · [project/memory] internal/hooks/guard couples shell tokenization and heredocs to internal/readledger (PROPOSAL-2026-12-03-1002-dream-project-internal-hooks-guard-couples-shell)
- 2026-12-03 · [project/memory] Treat internal/readledger bash lexers as security trust boundaries for hook and watchdog callers (PROPOSAL-2026-12-03-0900-dream-project-treat-internal-readledger-bash-lex)
- 2026-12-03 · [project/memory] Guard non-relay unparsed bailouts against silent bypasses in internal/hooks/guard (PROPOSAL-2026-12-03-0900-dream-project-guard-non-relay-unparsed-bailouts)
- 2026-12-03 · [harness/procedure] Scale preflight shard budget or file cap and add explicit-range read guidance to security shard briefs (PROPOSAL-2026-12-03-0900-dream-harness-scale-preflight-shard-budget-or-fi)
- 2026-12-03 · [harness/skill] skills/golang/SKILL.md (54d3da0b…) (PROPOSAL-2026-12-03-0705-dream-harness-skills-golang-skill-md-54d3da0b-8a)
- 2026-12-03 · [harness/procedure] Resolve shard-1 govulncheck toolchain conflict with preflight PATH constraint (PROPOSAL-2026-12-03-0705-dream-harness-resolve-shard-1-govulncheck-toolch)
- 2026-12-03 · [harness/procedure] Ban Python Path.home() alongside os.path.expanduser in confinement checks (PROPOSAL-2026-12-03-0705-dream-harness-ban-python-path-home-alongside-os)
- 2026-12-03 · [harness/procedure] Scope primary --docs shard diffs with --stat and exclude LOG.md/TODO.md first (PROPOSAL-2026-12-03-0601-dream-harness-scope-primary-docs-shard-diffs-wit)
- 2026-12-03 · [harness/procedure] Peel annotated tags with ^{commit} when verifying preflight Resolved SHAs (PROPOSAL-2026-12-03-0601-dream-harness-peel-annotated-tags-with-commit-wh)
- 2026-12-03 · [project/memory] Separate pre-dequoting redirect stripping from post-dequoted tokens and GNU env -S payloads (PROPOSAL-2026-12-03-0507-dream-project-separate-pre-dequoting-redirect-st)
- 2026-12-03 · [project/memory] Keep readledger Python -c extraction strictly allowlisted and mutating pipe filters marked lossy (PROPOSAL-2026-12-03-0507-dream-project-keep-readledger-python-c-extractio)
- 2026-12-03 · [project/memory] Shell parser differential invariants and bash/dash verification for guard and readledger (PROPOSAL-2026-12-03-0409-dream-project-shell-parser-differential-invarian)
- 2026-12-03 · [project/memory] Do not re-run redirect stripping on post-dequoted tokens in internal/hooks/guard (PROPOSAL-2026-12-03-0409-dream-project-do-not-re-run-redirect-stripping-o)
- 2026-12-03 · [project/memory] internal/hooks/guard and internal/readledger duplicate POSIX shell lexer invariants (PROPOSAL-2026-12-03-0310-dream-project-internal-hooks-guard-and-internal)
- 2026-12-03 · [harness/procedure] Bound blast-radius depth for test-only preflight review shards (PROPOSAL-2026-12-03-0310-dream-harness-bound-blast-radius-depth-for-test)
- 2026-12-03 · [harness/procedure] Align sharded security verdict enum with preflight_gate.py blocking rules (PROPOSAL-2026-12-03-0310-dream-harness-align-sharded-security-verdict-enu)
- 2026-12-03 · [harness/procedure] Add custom shell parser and guard invariants to security review checklist (PROPOSAL-2026-12-03-0310-dream-harness-add-custom-shell-parser-and-guard)
- 2026-12-03 · [harness/procedure] Prefer path-scoped git grep for caller lookups in review subagents (PROPOSAL-2026-12-03-0208-dream-harness-prefer-path-scoped-git-grep-for-ca)
- 2026-12-03 · [harness/procedure] Align sharded security non-blocking FINDINGS contract in fyr-preflight (PROPOSAL-2026-12-03-0208-dream-harness-align-sharded-security-non-blockin)
- 2026-12-03 · [project/proposal] Harden shell guard newline chaining, passthrough filters, and stop-nudge error handling (PROPOSAL-2026-12-03-0114-auto-project-harden-shell-guard-newline-chaining)
- 2026-12-03 · [project/proposal] Accept 64-hex SHA-256 hashes in preflight_gate.py Resolved SHAs validation (PROPOSAL-2026-12-03-0114-auto-project-accept-64-hex-sha-256-hashes-in-pre)
- 2026-12-03 · [harness/proposal] Require symbol-definition lookup before assigning /fyr-swarm Files leases (PROPOSAL-2026-12-03-0114-auto-harness-require-symbol-definition-lookup-be)
- 2026-12-03 · [harness/proposal] Enforce append-only ~/.local/bin PATH fallback and clarify synthetic test fixture guidance (PROPOSAL-2026-12-03-0114-auto-harness-enforce-append-only-local-bin-path)
- 2026-12-03 · [harness/proposal] Add git log.showSignature, gpg.program, and --no-pager to security checklist (PROPOSAL-2026-12-03-0114-auto-harness-add-git-log-showsignature-gpg-progr)
- 2026-12-03 · [harness/procedure] Skip repo-wide PRD.md and LOG.md reads in 30-call preflight code/security shards (PROPOSAL-2026-12-03-0109-dream-harness-skip-repo-wide-prd-md-and-log-md-r)
- 2026-12-03 · [harness/procedure] Pass parent directory paths instead of filenames to bug and trail lookup queries (PROPOSAL-2026-12-03-0109-dream-harness-pass-parent-directory-paths-instea)
- 2026-12-03 · [harness/procedure] Dereference annotated tags with ^{commit} in preflight Resolved SHAs (PROPOSAL-2026-12-03-0109-dream-harness-dereference-annotated-tags-with-co)
- 2026-12-03 · [project/proposal] Require root go test -count=1 . check in Go builder slices for project AGENTS.md (PROPOSAL-2026-12-03-0014-auto-project-require-root-go-test-count-1-check)
- 2026-12-03 · [project/proposal] Deduplicate identical Prior blocks during memory merge (PROPOSAL-2026-12-03-0014-auto-project-deduplicate-identical-prior-blocks)
- 2026-12-03 · [harness/proposal] Ignore legacy CLI aliases in immutable historical ADRs during docs review (PROPOSAL-2026-12-03-0014-auto-harness-ignore-legacy-cli-aliases-in-immuta)
- 2026-12-03 · [harness/proposal] Graduate ~/.local/bin/fyr PATH fallback and python3 -B hygiene into subagent dispatch (PROPOSAL-2026-12-03-0014-auto-harness-graduate-local-bin-fyr-path-fallbac)
- 2026-12-03 · [project/memory] Root Go ratchets enforce cognitive complexity <= 15, function length, and TestMain GIT_* stripping on "git" test literals (PROPOSAL-2026-12-03-0009-dream-project-root-go-ratchets-enforce-cognitive)
- 2026-12-03 · [project/memory] All four workflow entry scripts must enforce isabs and _is_realpath_clean in _load_workflow_lib (CWE-426) (PROPOSAL-2026-12-03-0009-dream-project-all-four-workflow-entry-scripts-mu)
- 2026-12-03 · [harness/procedure] Clarify behavioral-test rule vs. private-helper tests for OS-unrepresentable inputs (PROPOSAL-2026-12-03-0009-dream-harness-clarify-behavioral-test-rule-vs-pr)
- 2026-12-03 · [harness/procedure] Bound sharded review callee reads and supply exact lookup paths/verbs (PROPOSAL-2026-12-03-0009-dream-harness-bound-sharded-review-callee-reads)
- 2026-12-02 · [harness/skill] skills/review-standards/SKILL.md (0fe9639e…) (PROPOSAL-2026-12-02-2302-dream-harness-skills-review-standards-skill-md-0)
- 2026-12-02 · [harness/procedure] Security shard upfront wc -l and <=400-line read planning (PROPOSAL-2026-12-02-2302-dream-harness-security-shard-upfront-wc-l-and-40)
- 2026-12-02 · [harness/procedure] Prefer git grep -n over rg in bounded-budget review subagent shells (PROPOSAL-2026-12-02-2302-dream-harness-prefer-git-grep-n-over-rg-in-bound)
- 2026-12-02 · [harness/procedure] Do not downgrade concrete guard parser-differential bypasses to APPROVE_WITH_NITS (PROPOSAL-2026-12-02-2302-dream-harness-do-not-downgrade-concrete-guard-pa)
- 2026-12-02 · [project/memory] Keep inline _load_workflow_lib bootstrap guards and tests in parity across all workflows/*.py scripts (PROPOSAL-2026-12-02-2201-dream-project-keep-inline-load-workflow-lib-boot)
- 2026-12-02 · [project/memory] skills/project-audit/scripts standalone zero-dependency helper parity and _collect_homes denylist (PROPOSAL-2026-12-02-2102-dream-project-skills-project-audit-scripts-stand)
- 2026-12-02 · [harness/skill] skills/fyr-review/SKILL.md (1f7610ec…) (PROPOSAL-2026-12-02-2102-dream-harness-skills-fyr-review-skill-md-1f7610e)
- 2026-12-02 · [harness/skill] skills/fyr-preflight/SKILL.md (f1739cce…) (PROPOSAL-2026-12-02-2102-dream-harness-skills-fyr-preflight-skill-md-f173)
- 2026-12-02 · [harness/procedure] Scope sharded review diffs and separate bug queries to avoid truncation and budget burn (PROPOSAL-2026-12-02-2102-dream-harness-scope-sharded-review-diffs-and-sep)
- 2026-12-02 · [harness/procedure] Adjust primary --docs shard budget and shard-1 govulncheck/tag verification in preflight (PROPOSAL-2026-12-02-2102-dream-harness-adjust-primary-docs-shard-budget-a)
- 2026-12-02 · [project/memory] Record Go vs Python ~otheruser divergence in home tilde expansion (PROPOSAL-2026-12-02-2009-dream-project-record-go-vs-python-otheruser-dive)
- 2026-12-02 · [harness/procedure] Prime preflight shard briefs with resolved standards paths and batched wc -l ranged reads (PROPOSAL-2026-12-02-2009-dream-harness-prime-preflight-shard-briefs-with)
- 2026-12-02 · [project/memory] Keep shell tokenizer, line-continuation, and quoting rules synchronized across internal/hooks/guard and internal/readledger (PROPOSAL-2026-12-02-1902-dream-project-keep-shell-tokenizer-line-continua)
- 2026-12-02 · [project/memory] Distinguish LossyPipe from MeasureOnly in internal/readledger pipeline evaluation (PROPOSAL-2026-12-02-1902-dream-project-distinguish-lossypipe-from-measure)
- 2026-12-02 · [harness/procedure] Add shell-guard parser bypass and Python tool-path/regex-anchor checks to security-checklist.md (PROPOSAL-2026-12-02-1902-dream-harness-add-shell-guard-parser-bypass-and)
- 2026-12-02 · [project/memory] skills/project-audit/scripts intentionally duplicates helpers inline under a fixed-file-count test constraint (PROPOSAL-2026-12-02-1806-dream-project-skills-project-audit-scripts-inten)
- 2026-12-02 · [harness/procedure] Validate and return absolute paths from shutil.which without expanduser before untrusted-cwd subprocess calls (PROPOSAL-2026-12-02-1806-dream-harness-validate-and-return-absolute-paths)
- 2026-12-02 · [harness/procedure] Use git grep or fyr search instead of assuming external search binaries in review subagents (PROPOSAL-2026-12-02-1806-dream-harness-use-git-grep-or-fyr-search-instead)
- 2026-12-02 · [harness/skill] skills/fyr-review/references/security-checklist.md (da42a791…) (PROPOSAL-2026-12-02-1806-dream-harness-skills-fyr-review-references-secur)
- 2026-12-02 · [harness/procedure] Check Python validation regexes for $ vs \Z trailing-newline bypasses (PROPOSAL-2026-12-02-1806-dream-harness-check-python-validation-regexes-fo)
- 2026-12-02 · [harness/procedure] Sync parallel security brief and resolve security-checklist.md via installed path (PROPOSAL-2026-12-02-1705-dream-harness-sync-parallel-security-brief-and-r)
- 2026-12-02 · [harness/skill] skills/review-standards/references/go-review.md (4512e345…) (PROPOSAL-2026-12-02-1705-dream-harness-skills-review-standards-references)
- 2026-12-02 · [harness/skill] skills/fyr-preflight/references/verification-and-gates.md (d6b5881a…) (PROPOSAL-2026-12-02-1705-dream-harness-skills-fyr-preflight-references-ve)
- 2026-12-02 · [harness/procedure] Require runtime non-constant construction for Go synthetic test credentials (PROPOSAL-2026-12-02-1705-dream-harness-require-runtime-non-constant-const)
- 2026-12-02 · [harness/procedure] Require explicit lightweight --tier flag in fyr-swarm large-diff judge-model guidance (PROPOSAL-2026-12-02-1705-dream-harness-require-explicit-lightweight-tier)
- 2026-12-02 · [harness/procedure] Path-scope diffs and use git grep in budgeted review shards (PROPOSAL-2026-12-02-1705-dream-harness-path-scope-diffs-and-use-git-grep)
- 2026-12-02 · [harness/procedure] Align preflight shard verdict enums, docs-shard budget, and sharding thresholds (PROPOSAL-2026-12-02-1705-dream-harness-align-preflight-shard-verdict-enum)
- 2026-12-02 · [harness/skill] skills/fyr-review/references/lens-briefs.md (74a1aa05…) (PROPOSAL-2026-12-02-1609-dream-harness-skills-fyr-review-references-lens)
- 2026-12-02 · [harness/procedure] Default review and security subagents to git grep for repo symbol lookups (PROPOSAL-2026-12-02-1609-dream-harness-default-review-and-security-subage)
- 2026-12-02 · [project/rule] Handle cross-language Go-Python and subprocess script pairs in hidden_coupling (PROPOSAL-2026-12-02-1503-dream-project-handle-cross-language-go-python-an)
- 2026-12-02 · [project/memory] Update ADR-542 audit script parity contract for shared audit_guard.py helpers and project-audit Round 5 security parity (PROPOSAL-2026-12-02-1409-dream-project-update-adr-542-audit-script-parity)
- 2026-12-02 · [project/memory] PreToolUse read_ledger stamps full file range even when bash cat stdout is truncated (PROPOSAL-2026-12-02-1409-dream-project-pretooluse-read-ledger-stamps-full)
- 2026-12-02 · [harness/skill] skills/fyr-swarm/SKILL.md (eaf01f19…) (PROPOSAL-2026-12-02-1409-dream-harness-skills-fyr-swarm-skill-md-eaf01f19)
- 2026-12-02 · [harness/procedure] Pass verbatim plan acceptance criteria to fyr land --judge (PROPOSAL-2026-12-02-1409-dream-harness-pass-verbatim-plan-acceptance-crit)
- 2026-12-02 · [harness/skill] skills/agy-daemon-update/SKILL.md (b7cc6485…) (PROPOSAL-2026-12-02-1202-dream-harness-skills-agy-daemon-update-skill-md)
- 2026-12-02 · [harness/proposal] draft skills for agy-headless-mode (PROPOSAL-2026-12-02-1202-dream-harness-draft-skills-for-agy-headless-mode)
- 2026-12-02 · [project/memory] Pin Python workflow AST-extraction and audit test-import invariants (PROPOSAL-2026-12-02-1103-dream-project-pin-python-workflow-ast-extraction)
- 2026-12-02 · [project/memory] Stage new embedded harness files before running root package tests (PROPOSAL-2026-12-02-1006-dream-project-stage-new-embedded-harness-files-b)
<!-- fyr:auto-proposals:end -->
