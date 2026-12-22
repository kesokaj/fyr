---
trigger: model_decision
description: "Apply when running tests, fyr eval, editing GUIDE-eval.md, checking real-home installs, or cutting a release with /fyr-release."
---

# Eval, testing, and release rules

- **Testing:** `go test` only (root pins in `TDD.md` § Testing strategy + `go test -count=1 .`: `<= 35` non-test files/pkg, complexity `<= 15`, no duplicate helpers, `internal/trail` stdlib-only). Follow `GUIDE-testing` (§ 1, § 3a–3l, § 2/§ 4 `fyr eval <row>...` reporting `n of N`, § 5 post-install). Named-grant eval rows forbid `$(...)` and backticks (`TestSuiteHarness`). Run `fyr eval --runner isolate` and `TEST-2026-09-03-verify-real-home` sequentially with real `$HOME` idle.
- **`GUIDE-eval.md` edits:** `TestSuiteHarness` pins id/agent/grants; `TestSuiteChecks` tests good/bad outcomes (`internal/eval/suite_outcomes_test.go`). Anchor `conversations/*.db` checks to tool-call/output fields (`"CommandLine":...`), include the row prompt in negative fixtures, and update `want` + outcomes together (`BUG-183`, `BUG-191`, `ADR-500`).
- **Docs & binary:** `context/`, `agents/`, or `skills/` edits require `/fyr-review --docs` (search `skills/` directly; `.agents/skills` is a symlink). After `cmd/` or `internal/` edits, install finishes only on a warning-free `fyr status` `binary` line (`TDD.md` § T6); with `DEPLOY-local` permission, checkpoints install from a clean pushed tree.
- **Releases:** Cut unsigned annotated `vX.Y.Z` tags on `main` only via `/fyr-release vX.Y.Z` on an operator turn (`docs/deploy.md`, `DEPLOY-local`, `DEPLOY-remote`, `ADR-053`, `PRD.md` R9). Write `.agents/scratch/release.lock` during `/fyr-release` so `fyr-auto.timer` skips `DREAM.md`/`TODO.md` commits (`ADR-543`, `ADR-546`, `ADR-548`, `ADR-549`). Pre-tag gate (`ADR-543` O2): install clean `main` (`drift none`), run sequential isolated `fyr eval` + real-home `agy -p` for unrowed changed skills + `GUIDE-testing` § 5; reinstall after publish. Unrun checks are NO-SHIP.
