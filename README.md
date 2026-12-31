# fyr

`fyr` is an open-source coding harness, build controller, and zero-daemon SQLite/AST second brain for the Antigravity CLI (`agy`) on Linux and macOS (Apple Silicon). It ships one static Go binary (`CGO_ENABLED=0`, `modernc.org/sqlite`) with global context, skills, subagents, rules, workflows, and fail-open CLI hooks. It uses no background daemons, proxies, commit gates, CI, or hosted services ([`LICENSE`](LICENSE), [`SECURITY.md`](SECURITY.md)).

Quick links: [Quickstart](#quickstart-three-ways-in) · [First 5 Minutes](#first-5-minutes) · [Top-10 CLI](#top-10-daily-cli-commands) · [Feature Guides](#feature-guides--architecture) · [How It Works](#how-it-works) · [Deploy & Release](docs/deploy.md) · [Workflow Guide](Workflow.md) · [Glossary](docs/glossary.md)

```mermaid
flowchart LR
    devUser["Operator\n(Linux / macOS ARM)"]
    agy["Antigravity CLI (agy)\nCoding Sessions"]
    fyrSys["fyr Harness & Binary\nHooks, Brain, AST, Gates"]
    stores[("Local SQLite Stores\nbrain.db, metrics.db, search.db")]
    github[("GitHub Repo & Releases\nSource, Binaries, SHA256SUMS")]
    provider[("Model Provider\nCLI, Redacted Dream, Isolated Eval/Auto")]
    devUser --> agy
    devUser --> fyrSys
    agy -- "under 250 ms fail-open hooks" --> fyrSys
    fyrSys --> stores
    github -. "fyr update (optional)" .-> fyrSys
    agy --> provider
    fyrSys -. "redacted dream / isolated eval & auto" .-> provider
```

## Why It Exists

Antigravity sessions start stateless and truncate global rules beyond `24,000` bytes. `fyr` solves three gaps without persistent daemons:

- **Stop context drift:** `fyr install` deploys identical context, skills, subagents, rules, workflows, and `< 250 ms` hooks everywhere. `fyr status` and `fyr diff` catch drift immediately.
- **Keep session memory:** `~/.config/fyr/brain.db` stores searchable project records and memory across sessions. `.agents/scratch/search.db` builds a pure-Go AST graph that primes Turn 0.
- **Measure and verify behaviour:** `fyr metrics` and `fyr report` track session shapes without prose. `fyr eval` and `fyr auto` test and improve skills inside OS sandboxes.

## Quickstart: Three Ways In

Confirm `~/.local/bin` is on your `PATH` and `agy` is installed before choosing an install path. `SPEC-fyr-delivery` § The model defines what each path fetches.

<details>
<summary>PATH setup for non-login shells and Linux systemd user services</summary>

1. **Shells (`~/.bashrc` or `~/.config/shells/env.sh`):** Export `PATH="$HOME/.local/bin:/usr/local/go/bin:$PATH"` before any non-interactive guard.
2. **Linux `systemd --user`:** Add `PATH=$HOME/.local/bin:$PATH` to `~/.config/environment.d/10-local-bin.conf`, then reload and restart the user service.

</details>

### 1. From a source checkout

Use a checkout when you edit skills, rules, or global context (`go` 1.24.4+ and `git` required).

```bash
git clone git@github.com:kesokaj/fyr.git ~/Workspace/fyr
# or HTTPS: git clone https://github.com/kesokaj/fyr.git ~/Workspace/fyr
cd ~/Workspace/fyr
go run ./cmd/fyr install   # builds ~/.local/bin/fyr and deploys ~/.gemini/config/
fyr status                 # ends with "drift none"
```

Run `fyr update` to pull updates on a clean checkout, or `fyr update --check` to inspect status.

### 2. From a release binary (no git or Go)

Release binaries (`fyr-linux-amd64`, `fyr-darwin-arm64`, `fyr-linux-arm64`) embed all six harness directories. Pin `V` from a trusted source and verify `SHA256SUMS` over HTTPS.

> [!NOTE]
> The cleanup step `rm -r "$D"` removes only the fresh temporary directory created by `mktemp -d`.

```bash
V=vX.Y.Z && ASSET=fyr-linux-amd64 \
&& D=$(mktemp -d) && cd "$D" \
&& curl -fsSLO "https://github.com/kesokaj/fyr/releases/download/$V/$ASSET" \
&& curl -fsSLO "https://github.com/kesokaj/fyr/releases/download/$V/SHA256SUMS" \
&& grep -qxF "# fyr $V" SHA256SUMS \
&& awk -v a="$ASSET" '$2 == a {print; found=1} END {exit !found}' SHA256SUMS | sha256sum -c - \
&& chmod +x "$ASSET" \
&& test "$("./$ASSET" version)" = "fyr $V" \
&& mkdir -p ~/.local/bin && mv "$ASSET" ~/.local/bin/fyr && cd ~ && rm -r "$D"
```

On macOS, set `ASSET=fyr-darwin-arm64`, replace `sha256sum -c -` with `shasum -a 256 -c -`, and lift quarantine with `xattr -d com.apple.quarantine`. You can also install via `GOBIN="$HOME/.local/bin" go install github.com/kesokaj/fyr/cmd/fyr@vX.Y.Z`.

Deploy the embedded harness into `~/.gemini/config/` without touching vendor `settings.json`:

```bash
hash -r         # bash (zsh: rehash) so the shell finds ~/.local/bin/fyr
fyr version     # confirm the expected version is first on PATH
fyr install     # deploy the embedded harness
fyr status      # reports "source embedded vX.Y.Z" and "drift none"
```

Run `fyr update` later to verify and download newer releases over HTTPS.

### 3. From a zip archive (no SSH or gh)

Place `fyr-vX.Y.Z.zip` and `SHA256SUMS` in one folder, then run:

```bash
fyr update --from-zip ~/Downloads/fyr-vX.Y.Z.zip
fyr status
```

## First 5 Minutes

After `fyr status` reports `drift none`, run these steps inside any repository. Read [`docs/glossary.md`](docs/glossary.md) for store names, hook terms, and documentation tracks.

1. **Index the repository:** Run `fyr index` for zero-scaffold AST indexing, or `/fyr-init-project` to scaffold the nine mandatory root docs.
2. **Resume every session:** Run `fyr resume` to print `AGENTS.md`, optional `DESIGN.md` summary, open plans, newest handoff, `TODO.md`, and memory.
3. **Read specs and logs from `brain.db`:** Specs (`SPEC-*`), plans, ADRs, guides, and the activity log live in `~/.config/fyr/brain.db`. Run `fyr record list --kind spec`, `fyr record get SPEC-*`, or `fyr record log`.
4. **Query the AST graph first:** Use targeted slices and symbol bodies instead of reading whole source files (`[GREP_GUARD]` blocks broad code `grep`/`rg` calls).
   ```bash
   fyr ast --slice "handlePreInvocation"      # tiered AST capsule and linked records
   fyr ast --contracts internal/search/vet.go # signatures, linked SPEC-* contracts, and ADRs
   fyr ast --symbol internal/search/vet.go    # exported symbol bodies within budget
   fyr ast --affected "CheckAndRecordRead"    # callers, importers, and blast radius
   fyr ast --impact cmd/server/main.go        # multi-hop boundary, doc, and git co-change impact
   fyr ast --impact-diff HEAD                 # weighted impact for uncommitted working-tree edits
   fyr ast --skeleton internal/search/vet.go
   fyr ast --map                              # God Nodes, package edges, and cycles
   fyr graph --web                            # interactive local AST graph preview
   ```
5. **Follow guided workflows:** Use `/fyr-triage [backlog|dream|all]`, `/fyr-feature`, `/fyr-bug`, `/fyr-review`, and `/fyr-handoff`. See [`Workflow.md`](Workflow.md) for the lifecycle and Definition of Done.

## Top-10 Daily CLI Commands

Use these ten commands in daily work. See [`docs/cli-reference.md`](docs/cli-reference.md) for every command and flag, or run `fyr help <command>`. Global flags (`-C`, `--dir`, `--home`, `--repo`, `--help`) work across commands.

| Command | Purpose |
|---|---|
| `fyr install` | Deploy context, skills, subagents, rules, workflows, and hooks |
| `fyr update` | Update a checkout, release binary, or `--from-zip` install |
| `fyr status` | Check version, drift, auto state, and `PATH` shadowing |
| `fyr resume` | Print the seven-step read-only resume (including optional `DESIGN.md` summary) and daily health brief |
| `fyr ast` / `fyr search <words>` | Query AST slices, `--symbol`, `--contracts`, `--skeleton`, `--affected`, `--impact`, `--impact-diff`, `--map`, or search `brain.db` |
| `fyr record add` / `get` / `edit` / `list` / `log` / `sync-todo` | Manage `brain.db` records (`SPEC-*`, `PLAN-*`, `ADR-*`, `HANDOFF-*`), query `activity_log`, and sync `DREAM.md` and `TODO.md` |
| `fyr memory add` / `show` | Save or list validity-scored `semantic`, `procedural`, and `episodic` memory |
| `fyr verify` | Run Go/`go.work` checks (`gofmt`, `go vet`, `go test -race`) or `--test <cmd>`, `fyr check`, and write `verify.stamp` |
| `fyr report` | Render scorecards, diagnostics, and `--daily-digest` in HTML, `--md`, `--json`, or `--web` |
| `fyr auto on` / `off` / `pause` / `resume` / `status` / `run` / `log` / `check-drafts` / `sim` | Control hourly rating, dreaming, draft validation, SIM status, and eval-gated skill runs |

Run `fyr list` to view every installed skill, subagent, rule, and workflow script. Opt-in `fyr continue` spawns a fresh same-project conversation after `/fyr-handoff` under clean-tree, hop-cap, stall, and redaction guards.

## Feature Guides & Architecture

`fyr` splits its runtime into seven subsystems around each Antigravity session. Start with [`Workflow.md`](Workflow.md) for practice, [`SDD.md`](SDD.md) for architecture (`M1`–`M29`), [`TDD.md`](TDD.md) for test pins, or a subsystem guide below.

| Feature Guide | Key Verbs | Focus |
|---|---|---|
| [Delivery, Installer & Customization](features/delivery-and-customization.md) | `install`, `update`, `status`, `adopt`, `state`, `gc` | Atomic deploy, three install paths, offline bundles, budgets, auto-GC, and allowlists |
| [CLI Hooks, Prompt Vetting & AST Graph](features/hooks-and-ast-graph.md) | `ast`, `search`, `index`, `graph`, `hook`, `vet` | `< 250 ms` fail-open hooks, continuous dependency mapping, `[IMPACT]`/`[IMPACT_GAP]`, `[GREP_GUARD]`, read ledger, and AST slicing |
| [Brain Store, Trail & Memory](features/brain-and-memory.md) | `record`, `memory`, `resume` | 15 record kinds and `activity_log` in `brain.db` (`v7`), seven-step resume, `.agents/trail.jsonl`, and decay |
| [Workflows, Swarm & Build Control](features/workflows-and-build-control.md) | `verify`, `gate`, `land`, `close`, `checkpoint`, `continue`, `watch`, `check`, `check-intent`, `models` | Skills, subagents, parallel workflows, model routing, compact checkpoints, opt-in auto-handoff continuation, and fail-closed gates |
| [Telemetry, Trajectories & Reports](features/metrics-and-reports.md) | `metrics`, `report` | Shape-only `metrics.db`, context-knee trajectories, digests, and reports |
| [Behavioural Eval & OS Isolation](features/eval-and-isolation.md) | `eval` | Sandboxed multi-turn/ACP evals, `--expect-skill`, Wilson intervals, Landlock, and Seatbelt |
| [Dream Consolidation & Auto Mode](features/dream-and-auto.md) | `dream`, `auto` | Hourly `on`/`off` runner, `.agents/scratch/auto-input/`, `check-drafts`, `sim status`, dup-diff gate, and `k=3` eval gate |

### Subagents

Seven native subagents handle isolated roles. Run `fyr list` for the 37-skill catalog (including `architecture-diagrams` and `fyr-field-report`), rules, and workflows.

| Subagent | Model | Role |
|---|---|---|
| `builder` | inherit | Implements one write-leased slice in an isolated worktree |
| `documentation` | inherit | Updates living docs when changes exceed 100 lines |
| `dreamer` | inherit | Consolidates skills and low-validity memory for `/fyr-retro` |
| `explorer` | inherit | Runs read-only codebase reconnaissance across 10+ files |
| `reviewer` | inherit | Ranks code, doc, and prompt defects by severity |
| `security` | inherit | Audits auth, crypto, secrets, IAM, and parsing (inherits session model) |
| `verifier` | inherit | Runs browser e2e, container smoke, and live HTTP checks |

## How it works

This map defines how the harness reaches a machine and what leaves one. See [`.agents/rules/delivery-map.md`](.agents/rules/delivery-map.md) for rules pinned by `TestHarnessMap`.

### Delivery, Release & Local Loop

```mermaid
flowchart LR
    subgraph checkoutLane["Your harness checkout"]
        edit["Edit context/, skills/, agents/, commands/, rules/"]
        ship["gofmt, vet, test -race\ncommit and push main"]
        release["/fyr-release vX.Y.Z\ntag, binaries and zip, no key"]
        retroHarness["/fyr-retro --harness\napplies the proposals queued on this machine"]
    end
    subgraph githubLane["GitHub"]
        harnessRepo[("fyr\nmain: what checkout places follow\ntags: release markers")]
        releases[("Releases\nplatform binaries + release zip + SHA256SUMS")]
    end
    subgraph placeLane["Each place"]
        checkoutPlace["Checkout\nthe normal path"]
        binaryPlace["Release binary\nharness built in, no repository"]
        zipPlace["Zip place\nrepo zip downloaded by hand, no tree kept\na development build leaves by install --repo"]
        installer["fyr install / fyr update"]
        homeFiles["~/.gemini/config\ninstalled files, no repository"]
    end
    edit --> ship
    ship -- "git push" --> harnessRepo
    ship --> release
    release -- "tag marks a version" --> harnessRepo
    release -- "binaries, zip and SHA256SUMS" --> releases
    harnessRepo -- "clone once, update pulls" --> checkoutPlace
    releases -- "update downloads and checks" --> binaryPlace
    harnessRepo -. "zip, downloaded by hand; update --from-zip repeats it" .-> zipPlace
    releases -. "release zip + SHA256SUMS, by hand; checked" .-> zipPlace
    checkoutPlace --> installer
    binaryPlace --> installer
    zipPlace -.-> installer
    installer -- "writes files" --> homeFiles
    homeFiles -. "~/.config/fyr/ proposals (same machine only)" .-> retroHarness
    retroHarness --> edit
    linkStyle 0,1,5,6,7,8 stroke:#0B7A74,stroke-width:2px
    linkStyle 2,3,4 stroke:#8A3A78,stroke-width:2px
    linkStyle 9,10,11,12 stroke:#3B4FB8,stroke-width:2px
    linkStyle 13,14 stroke:#A8660F,stroke-width:2px
```

### On-Machine Sessions, Dream, Eval & Auto

```mermaid
flowchart LR
    homeFiles["~/.gemini/config\ninstalled files, no repository"]
    sessions["Antigravity sessions\nfyr-project-memory skill logs, /fyr-retro queues"]
    configDir["~/.config/fyr/\nbrain.db, metrics.db, search.db, state.json\nstays on this machine"]
    dreamer["fyr dream --all\non demand or inside fyr auto\na CLI with no tool granted"]
    evalRun["fyr eval rows\ntyped by you, each row an OS-isolated clone and HOME"]
    autoRun["fyr auto run\nsingle hourly user timer, when turned on\ndream + one OS-isolated dreaming worker: skills/, distilled skills, skills.sh asks, derived memory cards"]
    provider[("the CLI's model provider")]
    rankFeed[("llmleaderboard.com\nopt-out 24h Rank feed")]
    homeFiles -- "read at session start" --> sessions
    sessions -- "logs" --> configDir
    sessions -- "memory, trail, transcripts" --> dreamer
    dreamer -- "proposal records, session_ratings (metrics.db)" --> configDir
    dreamer -. "redacted prompt, no tool granted" .-> provider
    dreamer -. "one conversation per project, in /resume" .-> sessions
    evalRun -- "testing record, metrics.db" --> configDir
    evalRun -. "a sandbox's prompts and the files its agent reads, unredacted" .-> provider
    autoRun -- "report records, runs.json; on clean harness checkout, eval-gated skills/ commit" --> configDir
    autoRun -. "a dreaming worker's prompts and files, unredacted; redacted learning inputs; skills.sh asks" .-> provider
    autoRun -. "opt-out 24h read-only GET" .-> rankFeed
    linkStyle 0 stroke:#3B4FB8,stroke-width:2px
    linkStyle 1 stroke:#A8660F,stroke-width:2px
    linkStyle 2,3,4,5,6,7,8,9,10 stroke:#5B7F1E,stroke-width:2px
```

| Colour | Path | Meaning |
|---|---|---|
| Teal | **update** | Moves a checkout, binary, or zip place forward |
| Indigo | **install** | Writes managed harness files to `~/.gemini/config/` |
| Amber | **local loop** | Proposals stay local until `/fyr-retro --harness` or an eval-gated `fyr auto` branch commit |
| Plum | **release** | `/fyr-release` tags `main` and publishes binaries, zip, and `SHA256SUMS` |
| Olive | **learn** | Local `fyr dream`, `fyr eval`, and `fyr auto` under Landlock or Seatbelt; dashed lines show outbound provider, `skills.sh`, or opt-out `llmleaderboard.com` Rank feed calls |

A dashed line marks a manual step or single-machine gap. See [`SDD.md`](SDD.md) and `SPEC-fyr-delivery` § The model for delivery guarantees.

## Customizing for Your Stack

Global defaults target Go, TypeScript/Tailwind, and Google Cloud, while project rules always win. Override per project in `AGENTS.md`, `.agents/rules/`, and `.agents/skills/`, or edit this checkout and run `fyr install`. `internal/harness/size_test.go` enforces the `13,000`-byte context-plus-rules ratchet (`9,000` B always-on; `15,000` B with repo `AGENTS.md`, inside Antigravity's `24,000`-byte block) and pins `GANNET` ([Delivery & Customization](features/delivery-and-customization.md)).

## Deploy & Release

Canonical build, install, release, update, and rollback runbooks live in [`docs/deploy.md`](docs/deploy.md) so a bare clone works without `fyr` or `brain.db` (`ADR-547`). Host standing permissions stay in `brain.db` (`DEPLOY-local`, `DEPLOY-remote`).

- **Local install:** Verify tests, build the binary, and install from source in [Local build and install](docs/deploy.md#local-build-and-install).
- **3-target release:** Tag `main`, build three binaries, archive zip, verify `SHA256SUMS`, and publish in [Release build and publish](docs/deploy.md#release-build-and-publish).
- **Remote updates:** Pull updates on checkout, release-binary, or zip hosts in [Remote update channels](docs/deploy.md#remote-update-channels).
- **Rollback:** Restore earlier commits or binaries without downgrading SQLite stores in [Rollback](docs/deploy.md#rollback).

## Working on the Harness

Scaffolded repositories track nine mandatory root items (`ADR-549`): [`README.md`](README.md), [`AGENTS.md`](AGENTS.md), [`PRD.md`](PRD.md), [`SDD.md`](SDD.md), [`TDD.md`](TDD.md), [`TODO.md`](TODO.md), [`ROADMAP.md`](ROADMAP.md), [`DREAM.md`](DREAM.md), and [`docs/`](docs/README.md). `fyr check` enforces all nine items with the `scaffold-docs` rule. Queue files (`TODO.md`, `ROADMAP.md`, `DREAM.md`) share one short-row format (`ADR-552`) while full details live in `brain.db`. Use `/fyr-triage [backlog|dream|all]` as the unified queue front door; `/fyr-retro` stays directly callable and owns `dreamer`, while `/fyr-dream` stays the internal memory engine. Requirements (`R0`–`R10`), components (`M1`–`M29`), and test contracts (`T1`–`T29`) trace across these files. Activity history lives in `brain.db` schema `v7` (`activity_log`), queried via `fyr record log`. UI repositories may add an opt-in `DESIGN.md` contract via `/fyr-design`. Embedded harness content lives in `context/`, `rules/`, `skills/`, `agents/`, `commands/`, and `workflows/` (`embed.go`), beside `cmd/fyr`, `internal/`, `docs/`, and `features/`.

Run these checks before claiming completion (`AGENTS.md` § Setup commands):

```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race -timeout 30m ./... # auto: test
go run ./cmd/fyr install --home .agents/scratch/home
go run ./cmd/fyr list
go mod download
"$(go env GOPATH)/bin/govulncheck" ./...
```

Always pass `--home .agents/scratch/<name>` on stateful `fyr` commands during development (`cmd/fyr/realhome_guard.go`). Follow [`docs/deploy.md`](docs/deploy.md) for local real-home installs, releases, and rollbacks. Read [`Workflow.md`](Workflow.md), [`docs/cli-reference.md`](docs/cli-reference.md), [`docs/glossary.md`](docs/glossary.md), [`AGENTS.md`](AGENTS.md), and [`SECURITY.md`](SECURITY.md) next.
