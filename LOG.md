# LOG

<!-- Reverse-chronological activity ledger managed deterministically by fyr. -->

## 2026-12-01

- 15:10 · [dream] queued 3 proposals (ensure fyr-review subagent shells prepend ~/.local/bin to path before invoking fyr) (PROPOSAL-2026-12-01-1510-dream-harness-ensure-fyr-review-subagent-shells)
- 14:59 · [release] Released v9.18.1 — P0 fyr conversations wire-key/empty-updateTime fix (BUG-567) and Wave 1 hardening (CHANGE-2026-12-01-1459-release-v9-18-1)
- 14:05 · [dream] queued 7 proposals (run fyr verify before dispatching pre-commit review subagents on dirty go trees) (PROPOSAL-2026-12-01-1405-dream-harness-run-fyr-verify-before-dispatching)
- 13:29 · [proposal] applied:d74ee576: Document loopback environment requirement for fyr conversations prune (PROPOSAL-2026-11-30-1505-dream-harness-document-loopback-environment-requ)
- 13:29 · [proposal] applied:6177ee58: Clarify sharded preflight security verdict handling for out-of-shard findings (PROPOSAL-2026-12-01-0411-auto-harness-clarify-sharded-preflight-security)
- 13:29 · [proposal] applied:b8267872: Exempt read-only subagents from dirty-tree stop blocks and prevent retry bypass (PROPOSAL-2026-12-01-0411-auto-project-exempt-read-only-subagents-from-dir)
- 13:29 · [proposal] applied:937c70de: Fix SessionDigest request, outcome, and zero-failure error extraction (PROPOSAL-2026-12-01-0411-auto-project-fix-sessiondigest-request-outcome-a)
- 13:10 · [dream] queued 5 proposals (serialize go verification runs during phase gates to prevent cache contention and stop-hook thrashing) (PROPOSAL-2026-12-01-1310-dream-harness-serialize-go-verification-runs-dur)
- 12:06 · [dream] queued assert raw json wire keys in external http/rpc client mock tests (PROPOSAL-2026-12-01-1206-dream-harness-assert-raw-json-wire-keys-in-exter)
- 10:22 · [proposal] rejected: skills/conversations/SKILL.md (55a48056…) (PROPOSAL-2026-11-30-1505-dream-harness-skills-conversations-skill-md-55a4)
- 10:22 · [proposal] rejected: Use ranged reads and honor read-ledger hints to reduce redundant reads (PROPOSAL-2026-11-30-1505-dream-harness-use-ranged-reads-and-honor-read-le)
- 10:22 · [proposal] rejected: Enforce ranged reads and consult read-ledger hints across agent turns (PROPOSAL-2026-12-01-0008-auto-harness-enforce-ranged-reads-and-consult-re)
- 10:22 · [proposal] rejected: Curb forbidden git add and chained test-commit shell patterns in skills (PROPOSAL-2026-12-01-0411-auto-harness-curb-forbidden-git-add-and-chained)
- 10:22 · [proposal] rejected: Harden secret redaction across tail truncation, lowercasing, and todo_sync (PROPOSAL-2026-12-01-0411-auto-project-harden-secret-redaction-across-tail)
- 10:22 · [proposal] rejected: Fix SessionDigest parser leaking tool headers and User-Agent strings (PROPOSAL-2026-12-01-0807-auto-harness-fix-sessiondigest-parser-leaking-to)
- 09:18 · [release] Released v9.18.0 — ADR-542 Dual-Track Audit Architecture (fyr-audit, project-audit, audit_parallel.py) and R1–R4 hardening (CHANGE-2026-12-01-0918-release-v9-18-0)
- 08:07 · [auto] queued Remediate persistent structural regression in large files and co-edits (PROPOSAL-2026-12-01-0807-auto-harness-remediate-persistent-structural-reg)
- 04:11 · [auto] queued Enforce pre-knee compaction checkpoints and tighter subagent scope (PROPOSAL-2026-12-01-0411-auto-harness-enforce-pre-knee-compaction-checkpo)
- 01:27 · [session] Handoff — 2026-12-01 — Dual-Track Audit Upgrade Complete (ADR-542) (HANDOFF-2026-12-01-0122-dual-track-audit-upgrade-complete)
- 00:08 · [auto] queued Standardize non-shell home directory expansion in subprocess callers (PROPOSAL-2026-12-01-0008-auto-project-standardize-non-shell-home-director)

## 2026-11-30

- 22:03 · [dream] queued skills/fyr-harness-audit/skill.md (4bf7a1f1…) (PROPOSAL-2026-11-30-2203-dream-harness-skills-fyr-harness-audit-skill-md)
- 20:20 · [release] Released v9.17.0 — ADR-541 unified TODO.md single work index, LOG.md activity ledger, proposal dedup, and preflight hardening (CHANGE-2026-11-30-2020-release-v9-17-0)
- 18:06 · [session] Handoff — 2026-11-30 — ADR-541 Complete (HANDOFF-2026-11-30-1805-adr-541-complete)
- 14:09 · [session] ADR-541 Phase 3 landed: fyr check TODO.md sync parity, redaction hardening, and PRD test pins (HANDOFF-2026-11-30-1409-adr-541-phase-3-landed-ready-for-phase-4a)
- 13:39 · [session] ADR-541 Phase 2 landed: proposal dedup hardening and auto/dream/close TODO/LOG sync wiring (HANDOFF-2026-11-30-1339-adr-541-phase-2-landed-ready-for-phase-3)
- 12:39 · [session] ADR-541 Phase 1 landed: pure-Go TODO/LOG engine and fyr record sync-todo CLI (HANDOFF-2026-11-30-1239-adr-541-phase-1-landed-ready-for-phase-2)
- 11:24 · [session] Approved ADR-541 unified TODO.md work index and LOG.md activity ledger plan (HANDOFF-2026-11-30-1124-handoff-2026-11-30-adr-541-approved-ready-for-ph)
- 10:34 · [release] Released v9.16.2: bounded transcript tail redaction, symlink/reftable hardening, and 23 triaged skill updates (CHANGE-2026-11-30-1034-release-v9-16-2)
- 07:36 · [session] Triaged 99 global proposals and landed redaction, guard, and skill hardening (HANDOFF-2026-11-30-0736-proposal-triage-and-polish)

## 2026-11-29

- 23:51 · [release] Released v9.16.1: reftable rehydration, checkpoint hardening, and preflight directory auto-sharding (HANDOFF-2026-11-29-2351-handoff-2026-11-29-v9-16-1-polish-clean-slate-hy)
- 22:10 · [release] Released v9.16.0: ADR-540 controlled pre-compaction, fyr checkpoint, and search.db v14 (CHANGE-2026-11-29-2210-release-v9-16-0)
