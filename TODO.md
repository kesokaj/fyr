# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- [ ] 2026-12-17 · `internal/isolate/landlock_init_linux.go` & `landlock_linux.go` — switch PID 1 capability/securebit/`NO_NEW_PRIVS`/Landlock syscalls to `syscall.AllThreadsSyscall`/`AllThreadsSyscall6` and set `prctl(PR_SET_DUMPABLE, 0)` so sibling Go OS threads are restricted on non-default `fs.suid_dumpable=1` + `yama.ptrace_scope=0` hosts (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `internal/isolate/landlock_init_linux.go:135-143` — call `syscall.Syscall` directly inside `capgetSyscall`/`capsetSyscall` instead of via `landlockSyscall` func var for Go `unsafe.Pointer` Rule 4 liveness (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `internal/brain/store.go:317-360` & `internal/metrics/store.go:303-368` — reject negative SQLite schema versions (`< 0`) in `sqliteutil.UserVersion`/`brain.migrate` and `metrics.readSchemaVersion` to prevent slice-bounds panic on corrupted DB files (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `workflows/{review_parallel,release_gate,audit_parallel}.py` — add bounded post-run on-disk artifact scrubbing on native `agent(...)` paths in `review_parallel.py`/`release_gate.py` and cap `audit_parallel.py:_read_regular_text` at 8 MiB (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `workflows/audit_parallel.py:87-121,198-308` & `workflows_edges_test.go` — remove unreachable drifted redaction/fencing fallback copies in `audit_parallel.py` and unused `_ = hangFyr` in `workflows_edges_test.go` (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `internal/metrics/store_test.go:553-601` & `internal/conversations/client.go:446-448` — drain `<-writerErr` via `t.Cleanup` + assert `sc.Err() == nil` in `TestExportReadTransactionSnapshotConsistency`, and avoid repeating `ErrNonLoopback` prefix text in `classifyTransportError` (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `internal/isolate/isolate.go:278` — add `syscall.O_NONBLOCK` in `openConfinedBinRoot` matching `verifyAgyWrapper` to prevent hang on concurrent FIFO swap (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).
- [ ] 2026-12-17 · `GUIDE-testing:11`, `agents/verifier/agent.md:9`, `skills/fyr-audit/references/harness-pack.md:58`, `DEPLOY-local:16,25` — sync remaining `gofmt -l cmd internal` copies to `test -z "$(gofmt -l .)"` and remove stale `golangci-lint` mention from `DEPLOY-local` (source: `REVIEW-2026-12-17-1119-release-v11-7-4`, `left: operator`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
