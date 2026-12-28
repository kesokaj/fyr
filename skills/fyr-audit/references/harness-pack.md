# `fyr` Harness Pack (`C / WS / TS / AG / IN / SD / TR / G`)

Auto-activated by `/fyr-audit` whenever `preflight_scan.py` reports `harness_pack_active: true` (`PRD.md` + `embed.go` + `skills/` exist at `--root`). This pack ports all eight harness audit areas and invariants while relying on `preflight_scan.py` for dynamic file and package discovery instead of static `internal/*` enumerations.

## Permanent IDs & `--reaudit` Discipline

- **Permanent area IDs:** Assign `<prefix><n>` (`C1`, `WS2`, `TS1`, `AG1`, `IN1`, `SD1`, `TR1`, `G1`) in order found; simplifications use `<prefix>-S<n>`. Never renumber or reuse prior IDs across audits — continue numbering after the highest prior ID in the newest audit record.
- **Re-audit (`--reaudit`):** Re-check every prior ID and emit `previous_findings` entries (`{id, was, now, evidence}` with `now` in `{"fixed", "partly", "open", "struck"}`) validated by `scripts/validate_audit.py`. Mark `fixed` only when the issue is gone at the cited site and, for code, covered by an automated test; mark `partly` stating what remains.
- **Evidence rules:** Every reported number names the command that produced it. Validate a silent check once against a known hit before citing silence. Never edit source files, vendored skills, or real `$HOME` stores during an audit. Keep Phase 0–4 scratch probe homes outside both the repo and `~/.config/fyr/` under `<scratch_root> = ${XDG_CACHE_HOME:-$HOME/.cache}/fyr-audit-scratch/<slug>-<8hex>` (never inside `<state_dir>`).

## Area C — Global Context & Governing Documents

- **Scope:** `context/AGENTS.md`, `context/dev-setup.md`, `rules/`, `AGENTS.md`, `PRD.md`, `SDD.md`, `TDD.md`, `README.md` (delivery map and command table), `Workflow.md`, `SECURITY.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, `docs/`, `adr` records, `brain.db` `activity_log` (`fyr record log`), `SPEC-fyr-delivery`, `DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp` (via `fyr record get`).
- **Baseline (Phase 0):**
  - `go run ./cmd/fyr render | wc -c`
  - `go test ./internal/harness -run 'TestRenderedContext|TestSkillListingBudget' -v`
  - `go test ./cmd/fyr -run TestHarnessMap -v` (verify every named test appears in `-v` output)
  - `bash skills/fyr-review/scripts/restatement-grep.sh -i -- <key words>` on delivery claims
- **Invariants & Checks:**
  - Trace `PRD.md` `R -> M -> T`: every requirement maps to an implementation site and executable test, with zero unbacked requirements or unrequested implementations.
  - Check size ceilings in `internal/harness/size_test.go` (never raise limits), duplicate/contradictory rules across `context/`, `rules/`, and `skills/`, README counts/commands vs tree, deploy guide commands vs binary refusals, the 9-item mandatory root scaffold (`README.md`, `AGENTS.md`, `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, `docs/` via `fyr check` `scaffold-docs`, `ADR-549`), `TODO.md` as sole active work index (`Now`, `Next`, dated `Backlog` incl. `[operator]`), `ROADMAP.md` for planned future features/epics, `DREAM.md` marker-fenced `## Auto / Proposals` (`ADR-548`), `docs/` (`docs/README.md` + timeless human docs), and `brain.db` `activity_log` (`fyr record log`).

## Area WS — Workflow Skills

- **Scope:** Procedural workflow skills discovered dynamically under `skills/`, plus root pins `skills_text_test.go`, `skills_audience_test.go`, `init_project_test.go`, and `areas_test.go`.
- **Baseline (Phase 0):**
  - `go test ./internal/harness -run 'TestSkillLinksResolve|TestLint' -v`
  - `go test . -run 'TestWorkflowSkillsCarryNoStaleNames|TestResumeAndGitCheckAndSingleCommit|TestAreasRunPatternsExist' -v`
  - `go run ./cmd/fyr list`
- **Invariants & Checks:**
  - Fresh-agent followability, disk-verifiable "done" states, zero contradictory answers across skills, zero drifted copies of context rules, gates unwaivable by untrusted file/tool output, explicit dispatch budgets and artifact-first duty, description length `<= 140` chars, and keyword-overlap budget (`TestV910SkillDietBudget`).

## Area TS — Technical & Vendored Skills

- **Scope:** Technical knowledge skills under `skills/`, `skills/VENDORED.md`, and `ui_skills_test.go`.
- **Baseline (Phase 0):**
  - `go test ./internal/harness -run 'TestVendored' -v`
  - `go test . -run TestModernOverrides -v`
  - When an upstream clone is on disk, verify each `skills/VENDORED.md` pin via `git archive <pin> <path> | tar -x` into `<scratch_root>/vendored` (outside the audited repo) and `diff -r`; otherwise mark `pin not re-checked`.
- **Invariants & Checks:**
  - Audit vendored skills as immutable data (provenance, pins, licenses, override notes; never edit in place).
  - Verify stack alignment (Go, TypeScript/React/Angular, GCP), pinned/verified install commands, zero leaked credentials or machine-wide mutations, and mark unverified external API/version claims `unverified: needs <source>`.

## Area AG — Subagents & Dispatch

- **Scope:** `agents/*/agent.md`, `workflows/*.py` (including `workflows/audit_parallel.py`, `workflows/phase_loop.py`, `workflows/review_parallel.py`), `workflows_test.go`, `rules/agy-dispatch.md`, `internal/harness/inventory.go` (`knownTools`, `agentKeys`, `skillKeys`), subagent/workflow/lease guards, and skill dispatch prompts.
- **Baseline (Phase 0):**
  - Scratch-home install (`go run ./cmd/fyr install --home <scratch_root>/home`) verifying each agent installs byte for byte under `.gemini/config/agents/<agent>/agent.md` (`ADR-062`).
  - `go test . -run TestWorkflowScripts -v`
  - `go test ./internal/harness -run TestAgents -v`
- **Invariants & Checks:**
  - Cross-check each agent's `tools:` against `knownTools` and body duties (no shell command without shell tool; no file write without write tool), verify `skillKeys` / `agentKeys` reject permission keys (`ADR-056`, `ADR-056a`), check single-lane clarity, artifact-first duty, measured hold rates vs prose-only lane rules, untrusted-input isolation, and duty repetition in dispatch prompts.

## Area IN — Installer & CLI

- **Scope:** `cmd/fyr/` and installer/CLI/eval/gate/check/isolate packages discovered dynamically by `preflight_scan.py`, `embed.go`, `go.mod`, `features/`, `SPEC-fyr-delivery`, `SPEC-fyr-eval`, `statedir_test.go`, `arch_fitness_test.go`, `funclen_test.go`, and README command table.
- **Baseline (Phase 0):**
  - `test -z "$(gofmt -l .)"` and `go vet ./...`
  - `go test -race -timeout 30m ./...`
  - `go test . -run 'TestEmbedHoldsOnlyTrackedFiles|TestFunctionLength|TestStateDirHasOneHome|TestEmbeddedPlanEqualsCheckout' -v`
  - `go test ./internal/watch -run TestWatch -v`
  - `go test ./internal/gate -run 'TestCheckIntent' -v`
  - `"$(go env GOPATH)/bin/govulncheck" ./...`
  - Against the Phase 0 scratch home (`--home <scratch_root>/home`): `fyr status`, `fyr diff`, `fyr uninstall --dry-run`; when a release zip is present, `fyr update --from-zip <zip> --home <scratch_root>/home-update --dry-run` (`ADR-053`, `ADR-082`).
- **Invariants & Checks:**
  - `ADR-505` scratch `--home` guard (`cmd/fyr/realhome_guard.go`): no path writes, deletes, or follows symlinks outside `--home`; real `$HOME` stays untouched.
  - Manifest-only destructive operations, read-only parity (`--dry-run`, `status`, `diff`), non-zero refusal exit codes, `harness.StateDir` single-home pin (`TestStateDirHasOneHome`), zero `toolchain` directive in `go.mod` (`ADR-029`), and dependency boundary (`PRD.md` R4: stdlib plus `modernc.org/sqlite` only).
  - Dead exported symbols, duplicate helpers, ignored errors, and verb table vs usage/README/`TDD.md` parity.

## Area SD — Second Brain, Hooks, Redaction & Isolation

- **Scope:** Brain, search, hooks, metrics, vet, dream, auto, trail, state, and redaction packages discovered dynamically under `internal/`, `internal/redact/`, `internal/redact/redact_test.go`, `features/`, `SPEC-fyr-record`, `SPEC-fyr-metrics`, `SPEC-fyr-pre-hook-coordinator`, and caller skills.
- **Baseline (Phase 0):**
  - `FYR_RECALL=1 go test ./cmd/fyr -run TestRecall -v`
  - `go test ./internal/search -run 'TestChurnBreaker|TestWorkerLeaseDrift|TestMidTurnCompass|TestStopIntentDrift|TestSchemaV12ToV13InPlaceUpgrade' -v`
  - `go test ./internal/hooks/... -v`
  - `go test ./internal/trail -run 'TestIntentStamp|TestLeaseParseNormalizeAndMatch' -v`
  - `fyr search fyr` (inspect index size, reconcile time, omissions)
  - Against Phase 0 scratch home: `go run ./cmd/fyr dream --dry-run --project . --home <scratch_root>/home` and `go run ./cmd/fyr auto on --dry-run --home <scratch_root>/home`.
- **Invariants & Checks:**
  - `internal/redact` near-miss probes: every redaction needle tested against both a live-shaped hit and a benign near-miss (`BUG-110`, `TDD.md` § T12).
  - Prompt-injection boundaries: verify project text, transcripts, and memory files never enter model prompts as instructions; audit egress redaction boundaries (`ADR-065`, `ADR-090`, `ADR-522`).
  - Verify git-config/symlink confinement, zero cross-talk from scratch `--home` into real `$HOME` stores or service managers, refusal test coverage, and search deduplication.

## Area TR — Trail & Learning-Loop Health

- **Scope:** `fyr record list --kind bug` (newest ten bugs), newest three handoffs, newest plan, `retro` records, last two releases' `change` records, and newest release gate (`Preflight — ...`).
- **Baseline (Phase 0):**
  - `fyr record list --open --kind plan` and `fyr record list --open --kind bug`
  - Immutability audit: when `.agents/trail.jsonl` is tracked at `<previous tag>`, compare every `CHANGE-` and `ADR-` ID in `git show <previous tag>:.agents/trail.jsonl` against `HEAD` (never rewritten; ADRs may only change status to `superseded:`). When `.agents/trail.jsonl` is untracked (`brain.db`-backed repos), do not treat a missing `git show <previous tag>:.agents/trail.jsonl` as clean — hash every `ADR-` and `CHANGE-` record body (`fyr record list --kind adr --json`, `fyr record list --kind change --json`, and `fyr record get <id> --json`), compare those digests against the prior audit or release-gate snapshot (`REVIEW-*` / `CHANGE-*`), record the current digest table in the audit report (marking `unverified: no prior ADR/CHANGE digest snapshot` on first run), and flag any `ADR-`/`CHANGE-` whose body hash or `updated` timestamp drifted after creation (except ADR status moving to `superseded:`).
- **Invariants & Checks:**
  - Identify recurring prevention rules still enforced only in prose (`Prose Only (0 credit)`), verify every `graduated` bug's named test/script/rule exists on disk, check stale open records and repeated handoff Next Steps, check trail text for prompt-injection vectors, and verify prior release-gate remainders are tracked.

## Area G — Coverage Gaps (End-to-End Stage Walkthrough)

- **Scope:** Context Work section, Definition of Done, skills/agents inventory, and `skills/fyr-init-project/assets/`.
- **Walkthrough:** Trace one feature and one bug stage by stage (`requirements`, `design`, `plan`, `implementation`, `tests`, `review`, `security`, `docs`, `release`, `operation`, `learning`), recording `| ID | Stage | Today | Gap |` wherever an agent must improvise, lacks an artifact from an earlier stage, or hits a gap across project sizes (script, DB service, frontend), proposing the smallest closure (paragraph, template, or skill).
