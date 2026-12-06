# TDD — <project>

<one line: how each part is built and tested>
Status: draft · Last updated: YYYY-MM-DD · Requirements: [PRD.md](PRD.md) · Design: [SDD.md](SDD.md)

<!-- The technical design: one section T1… per component M… of SDD.md — its interfaces, data, errors, configuration
     and dependencies — each a summary that points at the SPEC record holding the detail (`fyr record get SPEC-…`),
     never a copy of it. Follow docs-ste100-80: short active prose, open every ## section with a short BLUF, draw <= 12-node Mermaid
     diagrams for multi-module boundaries, and fold > 12-row tables in <details>. TODO.md tasks name the section they
     build (→ T1). Kept current by the session that changes the code, in the same commit. -->

## T1 — <component>

Implements: M1 · Spec: SPEC-<app>-<topic> (none yet: <why>)

<!-- Interfaces (CLI, API, files), data and storage, errors and failure modes, configuration, dependencies — a
     line or two each; what the spec record already says is linked, not repeated. -->

- **Interfaces:** <one line>.
- **Errors:** <one line>.
- **Configuration:** <one line>.

## Data model

<!-- The stored entities and their keys, or "no stored data". -->

## Testing strategy

<!-- The tiers this project runs and the command behind each; the procedure is the GUIDE-testing record. -->

See `GUIDE-testing` (`fyr record get GUIDE-testing`).

## Build, run and deploy

<!-- Build and test commands live in `AGENTS.md` (`## Setup commands`) and `README.md`; canonical deploy, release, and rollback procedures live in Git (`README.md` (`## Deploy`) or `docs/deploy.md`); host-specific permissions and defaults live in `brain.db` (`DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp`). -->

See `README.md` (`## Deploy`) or `docs/deploy.md` for canonical deploy and rollback procedures, and `DEPLOY-*` in `brain.db` for host-specific permissions and defaults.

## Trace

<!-- Every component of SDD.md, its section here, and the tests that verify it. A component with no row is a gap. -->

| Component | Section | Verified by |
|---|---|---|
| M1 | T1 | <TestName or command> |
