# <project>

<!-- Track 1: human-first documentation (docs-ste100-80). No YAML frontmatter.
     Write short active prose with a 1-3 sentence BLUF per ## section, place Note/Caution
     safety callouts before destructive commands, cap Mermaid diagrams at <= 12 nodes, and
     fold tables with > 12 rows inside <details>. Agents: read AGENTS.md. -->

<one line: what this project does and for whom — the project overview from /fyr-init-project>

> **Note:** This README is human-first documentation (Track 1, `docs-ste100-80`). Agents read `AGENTS.md` for operational commands and boundaries.

## Quick start

Run the native commands below to build, start, and test the project locally. The same commands appear in `AGENTS.md` (`## Setup commands`), and `GUIDE-testing` (`fyr record get GUIDE-testing`) documents extended test tiers.

```bash
<build command>      # build: go build ./...
<run command>        # run: go run ./cmd/<app>
<test command>       # test: go test -race ./... (optional accelerator: fyr verify)
```

## Architecture

<two or three active sentences: the entry point, external dependencies, and where runtime state lives; replace dense text with a <= 12-node Mermaid diagram when three or more components interact>

```
cmd/<app>/        # entry point: flags, wiring, listener
internal/         # packages, one responsibility each
web/              # frontend assets, when present
docs/             # timeless human guides and routines (index in docs/README.md)
.agents/          # project rules and gitignored scratch/ (trail records live in fyr's brain store)
```

## Configuration

Set flags and environment variables below before starting the service. Runtime data paths default outside the repository, and secrets reference Secret Manager names with no code default.

<!-- Fold tables with > 12 rows inside <details>. -->

| Setting | Flag / env | Default |
|---|---|---|
| `<PORT>` | `PORT` | `8080` |

## Deploy

<!-- Simple single-target repo: replace the placeholder block below with concrete build, deploy, verify, and rollback commands and delete the docs/deploy.md sentence.
     Multi-target repo (GCP Cloud Run, remote hosts, or release artifacts): copy $ASSETS/docs/deploy.md to docs/deploy.md, replace this block with a short summary linking [docs/deploy.md](docs/deploy.md), and delete unused commands. -->

Canonical build, deploy, and rollback steps live in Git so a fresh clone works without `fyr` or `brain.db`. For multi-target workflows see `docs/deploy.md`, or run the single-target commands below.

> [!CAUTION]
> Verify the target environment and back up previous state before running destructive cleanup or rollback commands.

```bash
<build command>      # build artifact
<deploy command>     # deploy to target
<rollback command>   # revert to previous good build
```

Host-specific standing permissions, workstation quirks, and target defaults live in `brain.db` (`DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp`). Run releases through `/fyr-release`.

## Where things are

Use `docs/README.md` for human guides, `AGENTS.md` for agent rules, and `fyr record` for project history.

- Project specs and queues: `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md`, `ROADMAP.md`, and `DREAM.md`
- Human guides and routines: `docs/README.md`
- Activity log (`brain.db`, `ADR-549`): `fyr record log`
- Architecture decisions: `fyr record list --kind adr`
- Changes and bug preventions: `fyr record list --kind change` and `--kind bug`
- Latest session handoff: `fyr record list --kind handoff`
