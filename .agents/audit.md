---
project_goal: "fyr is a Go CLI and embedded agent harness that deploys rules, skills, agents, commands, and workflows to Antigravity CLI with < 250 ms hooks, a SQLite second brain, and deterministic build control."
archetype: cli
public_saas: false
---

## Lens Overrides

- lens-5-api-ui-ux: off
- lens-6-data-provenance: on
- lens-7-ai-runtime: on
- lens-8-tier2-live-service: on
- lens-8-tier3-public-saas: off

## Do-No-Harm Boundaries (Binding)

- Live binary & real-home parity (`ADR-505`): never mutate live `~/.config/fyr/{brain.db,metrics.db,state.json,work,auto,eval}` or `~/.gemini/config`, or overwrite an installed `fyr` binary during an audit; read-only audit cache uses an external `--state-dir` or the `~/.config/fyr/audit/<slug>-<h>/` carve-out. Compare installed `fyr version` against `HEAD` read-only.
- Scratch `--home` and dry-run first: any `fyr` write probe must pass `--home .agents/scratch/<name>` (`cmd/fyr/realhome_guard.go`); prefer `--dry-run` on `fyr install` and `fyr update`.
- Side-effecting commands never to invoke during audit: real-home `fyr install`, `fyr uninstall`, `fyr auto`, `fyr dream`, `fyr record add`, `fyr memory add`, `fyr eval` without scratch isolation, or any systemd/launchd timer setup.
- Temp & cache paths: store all audit state and Python bytecode strictly in external `<state_dir>` (never `/tmp`, never inside the audited checkout).
- Query & API caps: offline-only static and local SQLite checks; zero paid live LLM calls, zero external network fetches, and zero mutations to `PRD.md`, `TODO.md`, or `brain.db`.

## Critical Paths & Accepted Exclusions

- Money / trust / core paths: `cmd/fyr`, `internal/harness`, `internal/redact`, `internal/isolate`, `internal/gate`, `internal/vet`, `internal/brain`, `internal/metrics`, `internal/search`, `internal/check`, `embed.go`, `workflows`.
- Must-stay-in-sync pairs:
  - `context` / `rules` <-> `internal/harness/size_test.go` (strict byte ceilings; never raise limits).
  - `agents` / `skills` / `commands` / `rules` <-> `internal/harness/inventory.go` (`knownTools` and frontmatter allowlists) and `.agents/rules/customizations-and-redact.md`.
  - `skills/VENDORED.md` <-> vendored and fork skill directories under `skills` (`internal/harness/vendored_test.go`).
  - `PRD.md` / `SDD.md` / `TDD.md` / `AGENTS.md` <-> `.agents/rules/delivery-map.md` and `fyr check`.
- Accepted tradeoffs (auto-reject as intentional):
  - Pure stdlib Go plus `modernc.org/sqlite` only (`PRD.md` R4); never propose external CLI/YAML/logging frameworks.
  - Zero `toolchain` directive in `go.mod` (`ADR-029`).
  - `internal/redact/redact.go` stores vendor prefixes XOR-masked (`needleMask`) by design (`BUG-538`) and redacts whole lines/PEM blocks intentionally; accepted near-misses are pinned in `internal/redact/redact_test.go`.
  - Vendored upstream skill forks recorded in `skills/VENDORED.md` retain upstream license files and intentional harness overrides.
