---
name: testing-strategy
description: "Plan required test tiers (unit, integration, API, e2e, container, smoke) and maintain GUIDE-testing. Not for running release gates."
---

# Testing strategy

Which tests a change owes, in which tier, against which fixture, and how the project records it. The test itself is the `golang` or `typescript` skill's job (`golang/references/testing.md`, `typescript/references/testing.md`); running the tiers is the `verifier` agent's; the release gate is `fyr-release`. This skill decides what is owed and writes it down so the next session does not re-decide.

**Trail:** `~/.gemini/config/skills/fyr-init-project/references/trail.md`; dates from `date +%F`.

## The tiers for this stack

| Tier | Command shape | What it proves | What it cannot prove |
|---|---|---|---|
| Unit | `go test -race ./...`; `vitest run --project unit` | a function or handler does what its test says, in isolation, with hand-written fakes at the boundary | that the real dependency behaves like the fake |
| Integration | `docker compose up -d db` then `go test -race -tags integration ./internal/...` against the real Postgres | the SQL, the migration and the driver settings work against the engine that ships | the HTTP surface |
| API | `httptest` in Go; `curl` against `go run ./cmd/<app>` | the wire shape (status, body per `json-api-style`, headers) | the browser |
| Browser e2e | Playwright against the Go binary that embeds the SPA (`typescript/references/testing.md` § E2E; `reuseExistingServer: false`) | the golden path and one edge case as a person sees them | load, the container |
| Container smoke | `docker build`, `docker run -p 127.0.0.1:8080:8080`, `curl /health` on the container you started (`docker` skill § 4) | the image starts, listens on `PORT`, answers | the cloud's IAM and network |
| Cloud smoke | inside `/fyr-release` only, by the `DEPLOY-gcp` record | the revision serves on Cloud Run | nothing here runs outside the gate |

One tier never stands in for another: a green unit suite says nothing about the container, and a container that answers says nothing about the SQL.

## CLI, harness, and embedded-SQLite tiers

Projects shipping Go CLIs, agent harnesses, or embedded SQLite databases (without Postgres/containers/browsers) owe these tiers in addition to standard unit tests:

| Tier | Command shape | What it proves | What it cannot prove |
|---|---|---|---|
| Go `Fuzz*` targets | `go test -run '^Fuzz' ./...` (seed corpus) and `go test -run=^$ -fuzz='^Fuzz<Target>$' -fuzztime=2s ./internal/<pkg>` (one package per run) | parsers, guards, redactors, fence scanners, and boundary extractors hold invariants without panics or hangs on arbitrary input | semantic completeness beyond the checked invariants |
| Stripped-`PATH` hermeticity | `go test -race ./internal/...` with `PATH=""` and injected `LookPath`/`Env` seams | cross-OS parity (Linux/macOS) with zero hidden reliance on ambient host binaries (`systemctl`, `launchctl`, etc.) | live OS service-manager behaviour |
| `v(N-1)->vN` migration double-import round-trips | `go test -race ./internal/...` seeding a `v(N-1)` SQLite DB, upgrading to `vN`, exporting, and importing twice into a fresh DB | schema upgrades preserve data, repeated imports stay idempotent, and excluded record kinds stay out of trail exports | recovery from physical disk corruption |
| Live-CLI golden envelopes | `go test -race ./internal/...` replaying sanitized captures of live external CLI output | adapters and JSON/text parsers match real tool envelopes rather than hand-written mock assumptions | uncaptured upstream CLI changes after capture |
| Template + binary hook e2e | `go test -race ./internal/hooks` running `init` templates, `DESIGN.md`, and binary reads (e.g., `.png`) through hooks in `t.TempDir()` | scaffolded templates, config files, and non-UTF8/binary payloads pass hook guards and read clamps end-to-end | real-home host permissions or IDE UI wiring |

Match each change to its tier: parser/guard/redactor/boundary edits owe `Fuzz*`; host-binary or OS-service code owes stripped-`PATH` hermeticity; embedded-SQLite schema or export/import edits owe `v(N-1)->vN` double-import round-trips; external CLI adapters owe live-CLI golden envelopes; init templates or binary-file hooks owe template + binary hook e2e.

## What a change owes

| Change kind | Tiers owed |
|---|---|
| A pure function, a package with no I/O | unit |
| A handler, a route, a JSON shape | unit + API |
| SQL, a migration, a repository method | unit (fakes) + integration against compose Postgres |
| A UI route or component | unit (component test) + browser e2e for the golden path when the route is new or its flow changed |
| A Dockerfile, `.dockerignore`, the build, `embed.go` | container smoke |
| A deploy flag, a secret, IAM, the service account | cloud smoke, inside `/fyr-release` |
| A bug fix | the tier where the bug was observable, with the failing test first (`fyr-bug` skill Step 3) |

The plan's Verification section (the `fyr-feature` skill Step 2) names the tiers from this table and the command for each; a task's verify clause names one command and what it prints when done.

## Fixtures

- A real dependency over a mock when the engine's behaviour is the question: Postgres in compose (`skills/docker/references/setup.md` § Step 2), a `testcontainers`-free setup because compose is already there. A fake by hand (`golang/references/testing.md` § Fakes) when the question is the code around the dependency.
- Fixtures state the condition they create and the test proves it holds before the assertion that depends on it (a seeded row is read back; a denied permission is checked to be denied).
- No shared mutable fixture across tests: `t.TempDir()`, a schema per test or a transaction rolled back, a fresh `httptest.Server`.
- Never the production project, never real credentials: compose and emulators locally; the cloud only inside `/fyr-release`.

## What "covered" means

A test is evidence once it has failed for the right reason: written first and run bare before the code (red), then green after; a change to existing behaviour gets a must-fail mutation (`review-standards` § 2: a unique target, restored from a saved copy, the mutated code compiled and a NAMED test failed). Refusal and security tests must assert non-empty output or response text alongside exit codes and clean-diff checks so silent or empty runs cannot pass. "Covered" in a report names the tiers that ran and the tiers that did not; a claim of coverage that names nothing uncovered is read as unverified. Changed code without a covering test is a FAIL in the verifier's log, reported, never hidden.

## The project's testing guide

`GUIDE-testing` is the one guide per project, a `guide` record. Its shape is the `fyr-init-project` template (`fyr-init-project/assets/records/GUIDE-testing.md`): § 1 Commands (the exact commands from `AGENTS.md` § Setup), § 2 Tiers (this skill's table filled for the project), § 3 Fixtures and environment, § 4 What is not covered, § 5 Log format. `/fyr-init-project` stores the template when the project has no guide; `fyr verify` executes Go format/vet/race-test/`fyr check` and writes `.agents/scratch/verify.stamp`; the `verifier` drafts and runs live e2e/container/HTTP smoke tiers; `documentation` maintains the guide when behaviour or interfaces change. Every e2e verification run is a `testing` record titled `Verification — <slug>`, with a `Range reviewed:` line and a `## Status:` of PASS, FAIL or BLOCKED, and names what it did not exercise.

## When NOT to use this skill

Writing the test → `golang`, `typescript`. Running Go unit/vet/check gates → `fyr verify`; running live browser/container/HTTP e2e tiers → dispatch the `verifier` agent (Definition of Done step 1). The release gate and the cloud smoke → `fyr-release`. Reviewing whether tests exist for a diff → `/fyr-review --tests`.
