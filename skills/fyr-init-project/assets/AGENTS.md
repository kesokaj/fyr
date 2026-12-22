# AGENTS.md

<!-- Track 2: 100% agent-read (Telegraphic Markdown, <= 4,500 B). Humans: read README.md.
     Keep non-discoverable operational commands, constraints, and pointers only.
     Forbidden here: human onboarding prose, directory-tree dumps, and restating source layout. -->

> Audience: 100% agent-read (Track 2, Telegraphic Markdown, <= 4,500 B). Humans: see `README.md`.

## Scope

<!-- One line: what this repo builds/serves and non-obvious domain boundary. Never write human onboarding prose. -->

## Setup commands

<!-- Non-discoverable native build, run, and test commands first; delete unconfirmed lines.
     Extended tiers/e2e live in GUIDE-testing (`fyr record get GUIDE-testing`). -->

```bash
go mod download          # deps
go build ./cmd/...       # build
go run ./cmd/server/     # run
go vet ./...             # static analysis
go test -race ./...      # native test suite (canonical)
# optional accelerator (never sole test command): fyr verify (format/vet/race or --test "<cmd>" + fyr check -> .agents/scratch/verify.stamp)
```

<!-- Standalone CLI / non-Go / TS app: swap in native entry point and test/lint commands; optional `fyr verify --test "<cmd>"` and close tasks with `fyr close` (or `fyr record add handoff` without a stamp). -->

## Boundaries & overrides

<!-- Only rules that DIFFER from global context (`~/.gemini/config/rules/AGENTS.md`). Delete if none.
     Never duplicate global rules, write human onboarding prose, or paste directory-tree dumps. -->

## Deploy

<!-- Canonical build, deploy, release, and rollback procedures live in Git (`README.md` (`## Deploy`) for simple single-target repos; `docs/deploy.md` for multi-target repos) so a bare git clone works without `fyr` or `brain.db`.
     brain.db DEPLOY-* holds host-specific standing permissions, quirks, target defaults, and agent notes only. Delete inactive target pointers. -->

- Canonical runbook (Git): `README.md` (`## Deploy`) or `docs/deploy.md`.
- Host permissions, defaults & agent notes (`brain.db`): `fyr record get DEPLOY-local` (remote: `DEPLOY-remote`; GCP defaults/operate: `DEPLOY-gcp`).

## Pointers

- Contracts (Track 3): `PRD.md` (requirements), `TODO.md` (single active-work index), `ROADMAP.md` (planned future features, no active `PLAN-*`, `ADR-549`), `DREAM.md` (queued global proposals, `ADR-548`), `fyr record list --kind spec` (`SPEC-*` in agent-only `brain.db`).
- Human docs (Track 1, git): `README.md`, `SDD.md`, `TDD.md`, `docs/` (seeded with `docs/README.md`; add `docs/deploy.md` for multi-target repos).
- Agent-only DB records (`brain.db`): `GUIDE-testing`, `DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp` (host permissions/defaults/notes only; no YAML frontmatter; `Caution` before destructive commands); activity log lives in `brain.db` `activity_log` (`fyr record log`, `ADR-549`).
- Trail & code discovery: `fyr record list --kind adr`, `fyr record log`, `fyr ast --slice` / `--contracts` / `--skeleton`, `fyr search --refs`; scratch under `.agents/scratch/` (never `/tmp`); `.agents/trail.jsonl` stays opt-in/untracked by default.
