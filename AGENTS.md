# AGENTS.md — fyr

Project rules (override `context/`).

## What this repo is

Agent harness (`context/`, `rules/`, `skills/`, `agents/`) and `fyr` binary for Antigravity CLI: `< 250 ms` hooks (`~/.gemini/config/hooks.json`, `R3`, `ADR-511`), second brain, build control (`PRD.md` R0); `SPEC-fyr-delivery` § The model. Rules: `.agents/rules/{delivery-map,customizations-and-redact,eval-and-release}.md`.

## Setup commands

```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race -timeout 30m ./... # auto: test
go build -o .agents/scratch/fyr-head ./cmd/fyr   # self-verify working-tree CLI/check
go run ./cmd/fyr install --home .agents/scratch/home   # scratch install
go run ./cmd/fyr list   # check skills & agents
go mod download   # offline cache (R4)
"$(go env GOPATH)/bin/govulncheck" ./...   # watch NEW (known: DEPLOY-local § Operator steps)
```

Full `-race` needs `>= 480s` (`cmd/fyr` ~452s). `context/*.md`/`rules/*.md` must pass `internal/harness/size_test.go` (`TDD.md` § T1); never raise limits. No `toolchain` in `go.mod` (`ADR-029`). Never hand-edit `docs/cli-reference.md` (regenerate per `.agents/rules/delivery-map.md` #7).

## Layout

- Root docs: `README.md`, `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, `docs/README.md`, `docs/deploy.md`
- Harness: `context/`, `rules/`, `commands/`, `agents/<name>/agent.md` (`ADR-062`), `skills/<name>/`, `embed.go`, `*_test.go` (`.agents/skills`)
- Code & local: `cmd/fyr`, `internal/` (`SDD.md` § Components, `TDD.md`), `.agents/{rules,eval}/` (`GUIDE-eval.md`, `fixture.sh`), `.agents/scratch/` (never `/tmp`)

Trail & activity log: `~/.config/fyr/brain.db` (`fyr record log`; `fyr record export` -> `.agents/trail.jsonl`).

## Rules for working here

- **Scratch `--home` always:** Pass `--home .agents/scratch/<name>` on `fyr install` and writes (`record`, `memory add`, `index`, `search`, `metrics ingest`, `dream`, `eval`, `auto`; `ADR-505` `cmd/fyr/realhome_guard.go`). Except: `fyr eval` (`~/.config/fyr/dev/fyr-eval`), approved `fyr dream` (`GUIDE-testing` § 3e, § 4), `DEPLOY-local` § Operator steps.
- **Dependencies:** Stdlib only except `modernc.org/sqlite` in `internal/sqliteutil` (`internal/{search,metrics,brain}`, RO `internal/dream`; `R4`, `ADR-045`, `ADR-063`; never installer); others need `PRD.md` change.
- **DB schema bumps:** Follow `.agents/rules/eval-and-release.md` (lease `manifest.go` + `archive_security_test.go`, `TableCols` RO guards, no parallel bumps).
- **Deploy & releases:** Steps live in `docs/deploy.md` (host perms: `DEPLOY-local` § Operator steps). Never auto-release; after user-facing changes ahead of tag, state `Time for a new release (<patch|minor|major>) — /fyr-release vX.Y.Z`.
- **Git:** Commit and push on `main` per task.
