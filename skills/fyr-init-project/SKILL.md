---
name: fyr-init-project
description: "Scaffold a fyr project (/fyr-init-project): .agents/, root docs (AGENTS/PRD/SDD/TDD/TODO/ROADMAP/DREAM), docs/, seed guides, fyr index."
---

# Init Project Workflow

Scaffold a new project, or update an older scaffold, so its rules, skills and agents live in `.agents/` and its trail — records in `fyr`'s brain store (`fyr record`), staying opt-in/untracked in Git by default (exported on demand to `.agents/trail.jsonl` with `fyr record export` and loaded on another machine with `fyr record sync`) — lets a zero-context agent resume. Canonical build, test, deploy, release, and rollback procedures always live in Git so a bare clone works without `fyr` or `brain.db`. The templates ship with this skill in its `assets/` directory; how the trail works is `references/trail.md`.

## Usage

```
/fyr-init-project
```

In a new repository it scaffolds everything below. In a project an older harness scaffolded, it runs as an update that adds only what is missing; Step 1 decides which.

## Step 1: Confirm the project root

Confirm the current workspace is the intended project root (`git rev-parse --show-toplevel` when it is a repo). If `git rev-parse --show-toplevel` fails (not inside a git checkout), confirm with the user that the current directory is the intended project root, run `git init`, and check for nested `*/.git` checkouts (`find . -mindepth 2 -maxdepth 3 -name .git`) to add to `.gitignore` so nested clones are not skipped as `160000` gitlinks or duplicated. If unsure, ask the user.

- **New:** no `.agents/` and no `AGENTS.md`.
- **Update:** `.agents/` or `AGENTS.md` exists. Every step below adds only what is missing and never rewrites or deletes what the project wrote without the user's yes to Step 3's migration line: an update never edits `PRD.md`, an existing `AGENTS.md`, a record, or anything in `.agents/{rules,skills,agents,commands,workflows,scratch}`. Where the note under a file's title differs from the template's (`TODO.md`), it shows both and takes the template's note only on the user's yes. It asks the new-project questions only for a file it creates, leaves out a file it would change that has uncommitted changes and names it in the summary, and a second run adds nothing.
- **Legacy root:** `REQUIREMENTS.md` or retired `LOG.md` at the root — an update whose Step 3 offers the `REQUIREMENTS.md` → `PRD.md` migration line (its last paragraph covers a `PRD.md` already there) and advises retiring legacy `LOG.md` via `git rm LOG.md` (`ADR-549`). A session that finds mandatory scaffold items missing at resume names them (global context § Resume, then checkpoint); this update is the fix.
- **Migration:** `<project>/.agents/docs/` or a legacy file-trail tree exists and no records exist yet in the brain store (`fyr record list` refuses). The trail is still files: Step 4 migrates it before anything else is added. Keep timeless human guides under `docs/` — never migrate them as chronological agent trail.

Every write this skill makes — a root file, a template copy, a `.gitignore` line — first checks that the target path and its directory are not symlinks (`test -L`): a committed link would carry the write outside the project. A linked path is reported and skipped, never written through.

## Step 2: Locate the templates

The templates live next to this SKILL.md (`$ASSETS` below is the directory this prints):

```bash
ls -d ~/.gemini/config/skills/fyr-init-project/assets .agents/skills/fyr-init-project/assets 2>/dev/null | head -1
```

If none exists, say so and stop — do not improvise the templates from memory. The templates live outside the project, so reading them may take one permission approval; a headless run passes the skill directory explicitly (a `read_file` allow-rule for it).

## Step 3: Root files

Respect the audience split across the 9 mandatory scaffold items (`README.md`, `AGENTS.md`, `PRD.md`, `SDD.md`, `TDD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, and `docs/` seeded with `docs/README.md`, `ADR-549`):

- **Track 1 — Git human docs (`README.md`, `SDD.md`, `TDD.md`, `docs/README.md`, and `docs/deploy.md` for multi-target repos):** human-first `docs-ste100-80` prose (short active sentences, 1–3 sentence BLUF per `##` section, safety callouts before destructive commands, `<= 12`-node Mermaid diagrams, `<details>` for `> 12`-row tables, no YAML frontmatter). `README.md` points agents to `AGENTS.md` and holds canonical `## Deploy` steps (or links `docs/deploy.md`). Mandatory `docs/` holds timeless human guides and routines, never chronological agent trail (`ADR-549`).
- **Track 2 — 100% agent-read files & SQLite DBs (`AGENTS.md`, `brain.db` `GUIDE-*`/`DEPLOY-*` records, `activity_log`):** Telegraphic Markdown (`AGENTS.md <= 4,500 B`, native commands/boundaries only — no onboarding prose or directory dumps; points humans to `README.md`). `brain.db` records have no YAML frontmatter and `Caution` before destructive commands; `DEPLOY-*` holds host permissions, quirks, defaults, and Git links only. Activity logs live exclusively in `brain.db` (`activity_log`, `fyr record log`, `ADR-549`).
- **Track 3 — Contracts (`PRD.md`, `TODO.md`, `ROADMAP.md`, `DREAM.md`, and `brain.db` agent-only `SPEC-*`):** shared git agreements (`PRD.md` requirements; `TODO.md` active-work index, `ROADMAP.md` planned future features/epics not yet in `TODO.md` with no active `PLAN-*` per `ADR-549`, and `DREAM.md` `<= 20`-row global proposal projection per `ADR-548` — all three share the unified short-row contract `ADR-552`: one short row per entry with full details in `brain.db`, `- [ ]` checkboxes in `TODO.md` `## Now` only, and ``- YYYY-MM-DD · [<tag>] <summary <= 80 chars> (`<ID or ref>`)`` across queue sections), plus machine-projectable `SPEC-*` contracts in `brain.db`.

Copy each template only when absent, then fill newly copied files (`PRD.md` header only; `README.md` in Step 6); existing files stay intact. Replace every copied template comment with real project text (or one line stating what will go there) so every `##` heading ends with an actionable sentence:

```bash
for f in README.md AGENTS.md PRD.md SDD.md TDD.md TODO.md ROADMAP.md DREAM.md; do
  [ -L "$f" ] && { echo "kept $f: a symlink, not written through"; continue; }
  [ "$f" = PRD.md ] && [ -e REQUIREMENTS.md ] && { echo "PRD.md: the migration below makes it"; continue; }
  [ -e "$f" ] || cp "$ASSETS/$f" "$f"
done
if [ -L docs ] || [ -L docs/README.md ]; then
  echo "kept docs/README.md: a symlink, not written through"
elif [ ! -e docs/README.md ]; then
  mkdir -p docs && cp "$ASSETS/docs/README.md" docs/README.md
fi
```

- `AGENTS.md` (Track 2 — 100% agent-read, Telegraphic Markdown `<= 4,500 B`) — ask the user for a one-paragraph project overview, the project archetype (Go service, **Standalone CLI** / script / library, or standalone TypeScript/React SPA), and the deploy target (none / local-only, a single target, or multi-target such as GCP Cloud Run, remote hosts, or release-artifact publishing); when `go.mod`, root/nested (`web/`, `ui/`) `package.json`, `compose.yaml` / `docker-compose.yml`, or a Dockerfile exists, derive the native `fyr`-free build, run, compose/DB, and test commands from them (`npm ci`, `npm run build`, `npm run preview`, `npm test`, `npm run typecheck` for standalone TS/React; `go build`/`go test -race ./...` for Go; native lint/tests for scripts), print them and ask "confirm or correct", otherwise ask for them; always populate native `fyr`-free build, run, and test commands in `AGENTS.md` (`fyr verify` is only an optional accelerator, never the sole test command), and delete every template command line the user did not confirm; keep `AGENTS.md` strictly Telegraphic Markdown (`<= 4,500 B`) with non-discoverable operational commands, boundaries, and pointers only (no human onboarding prose, no directory-tree dumps; point humans to `README.md`); `## Deploy` points to Git (`README.md` (`## Deploy`) for simple single-target repos, or `docs/deploy.md` for multi-target repos) and names only active `brain.db` host-note records (`DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp`). For a **Standalone CLI** / script or standalone TS/React app without Go, omit `<PORT>`, `go run ./cmd/server/`, and `web/`/`DEPLOY-*` server boilerplate, and explicitly note in `AGENTS.md` that non-Go projects run native test/lint commands (optional `fyr verify --test "<cmd>"`) and close tasks with `fyr close` (or `fyr record add handoff` when no stamp is written). Only list standards that **differ** from the global context; delete `## Boundaries & overrides` if nothing differs.
- No other instruction file is written: the CLI reads the root `AGENTS.md`. Say in the summary that an `AGENTS.md` in a vendored or cloned subtree, if present, is instruction text too, and never keep a template `AGENTS.md` beside source.
- `PRD.md` (Track 3 — shared human + agent contract) — copied with only its header filled (the project name, the overview's first sentence, `Last updated:` from `date +%F`), keeping the template's example `- **R1**`/`- **R2**`/`- **S1**` items inside their ```` ```markdown ```` fences so `fyr check` reports `0` findings on fresh scaffolds until `/fyr-requirements` replaces them with user-approved items. Its problem, users, goals and requirement items are the user's, and nothing is written into them without the user's approval of the exact text. Tell the user to run `/fyr-requirements` (the `fyr-requirements` skill elicits a draft).
- `SDD.md` and `TDD.md` (Track 1 — human docs) — `Last updated:` from `date +%F`, then filled following `docs-ste100-80` (1–3 sentence BLUF opening each `##` section, `<= 12`-node Mermaid diagrams via `mermaid-syntax`, `<details>` folding for `> 12`-row tables) from the code as it is and the answers above: one `M#` row per binary, CLI command/package, or frontend module that exists, one `T#` section per `M#`, each trace table matching them; link `SDD.md` `## Deployment` and `TDD.md` `## Build, run and deploy` to Git (`README.md` (`## Deploy`) or `docs/deploy.md`) plus host-specific `DEPLOY-*` notes; for a **Standalone CLI**, omit HTTP/browser flow placeholders; with no code yet, one row naming the first component and each section's "not yet" line, a diagram kept only when its nodes are real. Until `PRD.md` has active unfenced `R#` items, keep `Satisfies` as `—` and omit placeholder `R#` rows from `SDD.md` `## Trace` so `fyr check` stays green: never invent a requirement ID.
- `TODO.md` (Track 3 — shared human + agent contract, single active-work index) — `## Now` names the open plan's phase and its tasks, or stays empty; `## Next` holds at most three committed phases; `## Backlog` holds open `BUG-*`, `left: operator` findings, undone `who: user` tasks, and `[operator]` per-machine updates (low review nits are accepted inline via `left: accepted (no backlog)`, never auto-queued; `fyr check` enforces `todo-sync` on open `PLAN-*`/`BUG-*`). Planned future features and epics not yet started belong in `ROADMAP.md` (`ADR-549`), and queued global proposals live in `DREAM.md`, not `TODO.md` (`ADR-548`). Note that multi-phase `workers: yes` `PLAN-*` records created by `/fyr-feature` declare `files:`, `model:`, `base-check:`, `judge:`, and `judge-model:` lines per worker phase for `/fyr-swarm` (`fyr gate` / `fyr land`), while single-phase or `workers: no` plans omit them.
- `ROADMAP.md` (Track 3, `ADR-549`) — seeded from `$ASSETS/ROADMAP.md` (no frontmatter); `## Planned` holds planned future features/epics not yet in `TODO.md` (no active `PLAN-*`). Move items to `TODO.md` when work begins.
- `DREAM.md` (Track 3, `ADR-548`) — seeded from `$ASSETS/DREAM.md` (no frontmatter; kept even at `0` rows); marker-fenced `## Auto / Proposals` (`<!-- fyr:auto-proposals:start -->`..`<!-- fyr:auto-proposals:end -->`) syncs via `fyr record sync-todo`, `fyr close`, and clean-`main` `fyr auto`/`fyr dream`.
- `docs/README.md` (Track 1, `ADR-549`) — seeded from `$ASSETS/docs/README.md` via the symlink-guarded copy above (`test -L`), no frontmatter, `docs-ste100-80` prose; replace `<project>` and list timeless human guides and routines (activity log stays in `brain.db` via `fyr record log`).
- **`DESIGN.md` (opt-in Track 1 visual contract — UI repos only):** Ask whether the project has a UI. Do **not** add `DESIGN.md` to the unconditional loop above. Skip it for CLI/backend repos and on `--update` runs unless the user explicitly requests it. When the user opts in:
  ```bash
  DESIGN_SKIP=""
  for p in DESIGN.md docs docs/design docs/design/references docs/design/references/.gitkeep; do
    [ -L "$p" ] && { echo "kept $p: a symlink, not written through"; DESIGN_SKIP=1; }
  done
  if [ -z "${DESIGN_SKIP:-}" ]; then
    [ -e DESIGN.md ] || cp "$ASSETS/DESIGN.md" DESIGN.md
    if [ ! -e docs/design/references ]; then
      mkdir -p docs/design/references && : > docs/design/references/.gitkeep
    elif [ -d docs/design/references ] && [ -z "$(ls -A docs/design/references 2>/dev/null)" ]; then
      : > docs/design/references/.gitkeep
    fi
  fi
  ```
  When `DESIGN.md` is created and `AGENTS.md` is being written in this run, strip `<project>/` prefixes from the copied `DESIGN.md` and add a single conditional pointer line in `AGENTS.md` (`- Visual contract: DESIGN.md and docs/design/references/ (run /fyr-design).`) while keeping `AGENTS.md <= 4,500 B` (`PRD.md` `G2`). Note that optional external references belong under `<project>/docs/design/inspiration/` (created only when used) and transient captures go to gitignored `.agents/scratch/ui-mockups/`.

**Migrating the old root files (an update only).** When `REQUIREMENTS.md` exists, ask once, as one numbered approval line:

```text
Migrate the root doc: REQUIREMENTS.md → PRD.md (requirement text unchanged, the missing PRD sections added as placeholders)? [yes]
```

Only on the user's yes, and only with `REQUIREMENTS.md` committed (`git status --porcelain -- REQUIREMENTS.md` prints nothing):

1. `git mv REQUIREMENTS.md PRD.md`. The template's title and header lines replace line 1, and each `##` section of the template the file lacks (`## Problem`, `## Users`, `## Goals`, `## Open questions`, and any other) is added as the template's placeholder at the template's position. Every other line stays as it was.
2. Check, before anything else is edited; it prints nothing:
   ```bash
   comm -23 <(git show HEAD:REQUIREMENTS.md | sed '1d' | sort) <(sort PRD.md)
   ```
3. The one old line then changed: in the old opening comment, `REQUIREMENTS.md and ROADMAP.md in one commit`, when present, becomes `PRD.md and TODO.md in one commit`.

When `PRD.md` already exists beside `REQUIREMENTS.md`, skip the move, name both files in the summary, and state that `fyr check` reads `PRD.md`. Without the yes, `REQUIREMENTS.md` stays as it is, `PRD.md` is not created beside it (`fyr check` would read `PRD.md` instead), and the summary names it as not migrated.

**Retiring legacy `LOG.md` (advisory).** Git `LOG.md` is retired (`ADR-549`); reverse-chronological activity logs live exclusively in `brain.db` (`activity_log`), queried via `fyr record log`. When a legacy `LOG.md` exists on disk (`fyr check` emits `scaffold-log-note`), do not delete it silently — advise the user in the summary to remove it with `git rm LOG.md`.

## Step 4: The `.agents/` tree and the trail

**Migration first.** When Step 1 found the trail still in files, migrate it before anything else, with the tree committed (the import refuses uncommitted changes):

```bash
fyr record import --dry-run        # counts per kind, every record it would keep, every file to remove
```

Show the user the first line (counts per kind), the `problem` lines and how many files would be removed; on their yes run `fyr record import`:

- Before committing, show every `fyr record import: warning:` line it printed (a record named by ID or list position whose text the redactor would change, stored as written) and fix each so the secret leaves the store (`fyr record edit <ID> --title <title>` or `--body-file <path>`; for a warning on ID or source path, rename that source file and commit before re-running import).
- Run `git rm` by name on every path printed under `remove with git rm by name` (quoted for the shell), and `rm` by name on the printed old memory files.
- Leave `problem` files in place and name them in the summary. The import keeps open plans, the newest handoff, every ADR and bug, specs, deploy docs, guides, and everything those or the project's files reference; the rest stays in git history.

**The tree:**

```bash
if [ -L .agents ]; then echo ".agents is a symlink: the tree is not written through it"; else
(cd "$ASSETS/agents-tree" && find . -type f) | sort | while read -r f; do
  d=".agents/${f#./}"; dir=$(dirname "$d")
  { [ -L "$d" ] || [ -L "$dir" ]; } && { echo "kept $d: a symlink, not written through"; continue; }
  [ -e "$d" ] && continue                                                         # the project's file wins
  [ "${f##*/}" = .gitkeep ] && [ -n "$(ls -A "$dir" 2>/dev/null)" ] && continue   # a .gitkeep only holds an empty directory
  mkdir -p "$dir" && cp "$ASSETS/agents-tree/$f" "$d" && echo "added $d"
done
fi
find .agents -maxdepth 1 | sort
```

That yields:

```
.agents/
├── rules/  skills/  agents/  workflows/  commands/   # project-level customizations
└── scratch/        # gitignored: every generated or temporary file, agents' drafts under scratch/agents/
```

**Seed records.** Each template under `$ASSETS/records/` becomes a record only when the project has none of that ID (`fyr record get <ID>` exits 1):

| Template | Command when absent |
|---|---|
| `GUIDE-testing.md` | `fyr record add guide --id GUIDE-testing --title "Testing guide — <project>" --body-file <filled copy>` |
| `DEPLOY-local.md` | `fyr record add deploy --id DEPLOY-local --title "Deploy — local" --body-file <filled copy>` |
| `DEPLOY-remote.md` | `fyr record add deploy --id DEPLOY-remote --title "Deploy — remote" --body-file "$ASSETS/records/DEPLOY-remote.md"` |
| `DEPLOY-gcp.md` | `fyr record add deploy --id DEPLOY-gcp --title "Deploy — GCP" --body-file "$ASSETS/records/DEPLOY-gcp.md"` |

A filled copy is written to `.agents/scratch/` first and stored in 100% agent-only `brain.db` using concise Telegraphic/Structured Markdown (no YAML frontmatter; keep `Caution` safety callouts before destructive commands; `docs-ste100-80` human prose rules apply strictly to git Track 1 docs). `.agents/trail.jsonl` stays opt-in and untracked by default (`D2`, exported on demand via `fyr record export` / `fyr state export --include-memory`). `GUIDE-testing` is the project's one testing guide; `verifier` fills any missing e2e/smoke `<placeholders>` on its first live e2e run (the tiers it lists are the `testing-strategy` skill's; omit unused Browser e2e / Container smoke / Cloud smoke rows for a **Standalone CLI** or script). Narrow seeded `DEPLOY-local`, `DEPLOY-remote`, and `DEPLOY-gcp` strictly to host-specific standing permissions, workstation quirks, target/rollout metadata, and agent-only notes linking Git (`README.md` (`## Deploy`) or `docs/deploy.md`) — never duplicate canonical build, deploy, release, or rollback shell blocks in `brain.db`:
- `DEPLOY-local`: populate workstation/SDK paths, local non-secret runtime overrides, dependency cadence, and `## Operator steps` standing permissions, deleting unused `<placeholders>` without duplicating canonical build/run/test/cleanup shell blocks.
- `DEPLOY-remote` (non-GCP hosts/compose/static SPAs) and `DEPLOY-gcp` (Cloud Run/GCS+CDN): keep their *Not applicable yet* line until the user names a target; once named, populate host parameters, `Recorded defaults`, `Rollout and network`, `Operate`, and `Operator steps`, never inventing defaults from another project.
- `assets/records/SPEC-TEMPLATE.md` (machine-projectable agent-only `brain.db` contract with 5 required headings and a 4-column Failure modes table) is not seeded: the `fyr-spec` skill copies it when a spec is written.

Antigravity is meant to read `.agents/` natively, but a project skill or agent may not load, and which copy wins a name clash is not guaranteed: a project skill or agent never reuses a harness name — extend one with a differently named skill or a `<project>/.agents/rules/` file. Check the CLI's `/skills` and `/agents` before relying on a project one. `workflows/` is kept for older Antigravity versions; new slash commands are skills.

## Step 5: Memory

Nothing to set up: `fyr memory add` stores a project's memory as `memory` records in `~/.config/fyr/brain.db`, keyed by the main worktree's root, never in the checkout. An old `.agents/memory/` store is migrated by Step 4's import (or the operator's `fyr record import --global`), then removed by name.

## Step 6: README, Deploy Runbook, .gitignore, and Project Index

- If Step 3 copied `README.md` (when no `README.md` existed; an existing `README.md` or symlink is left alone and reported), fill it as Track 1 human-first documentation following `docs-ste100-80` (no YAML frontmatter, 1–3 sentence BLUF per `##` section, safety callouts before destructive commands, `<= 12`-node Mermaid diagram when 3+ components interact, `<details>` for `> 12`-row tables; point agents to `AGENTS.md`) and its `<placeholders>` from the Step 3 answers: the project name, the one-line overview, native `fyr`-free build, run, and test commands first (`fyr verify` as optional accelerator only, never the sole test command), the entry point under `cmd/` (or script/SPA directory), the two or three architecture sentences (entry point, what it talks to, where state lives — from the code, one line saying "not yet" where it has none), `<PORT>` and `<project>` from the run command and the overview (omitting `web/`, `<PORT>`, and server-only lines for a **Standalone CLI** or unused rows on standalone frontend apps), the configuration table from the flags and env vars the code reads (`grep -rn 'flag\.\|os.Getenv' cmd internal` — cite what exists, never invent a setting). Only when `DESIGN.md` was created in Step 3, add a conditional `DESIGN.md` pointer under `## Where things are` (linking `[DESIGN.md](DESIGN.md)` and `<project>/docs/design/references/`, stripping `<project>/` inside the target repo). An existing `README.md` is left alone, whatever its shape.
- **Canonical Git deploy, release, and rollback runbook:**
  - **Simple single-target repo (local only or one straightforward target):** put concrete native build, deploy, verify, and rollback steps directly in `README.md` (`## Deploy`), placing `> [!CAUTION]` before any destructive cleanup or rollback command, and delete the `docs/deploy.md` note from `README.md` (`## Deploy`).
  - **Multi-target repo (GCP Cloud Run, remote hosts, or release-artifact publishers):** if `docs/deploy.md` does not exist (`test ! -e docs/deploy.md` and neither `docs` nor `docs/deploy.md` is a symlink), copy `$ASSETS/docs/deploy.md` into `docs/deploy.md`, fill only active target sections (`Local build and run`, `Release and publish`, `Remote deploy`, `GCP Cloud Run deploy`, `Verify`, `Rollback` — deleting unused sections) as Track 1 `docs-ste100-80` prose with `> [!CAUTION]` before destructive or traffic-shifting commands, and replace the fenced command block in `README.md` (`## Deploy`) with a short summary linking `docs/deploy.md`. An existing `docs/deploy.md` is left alone.
- Append each of these lines that `.gitignore` lacks never removing or reordering a line already there, and only when `.gitignore` is not a symlink (`test ! -L .gitignore`; otherwise report the lines for the user). `.agents/memory` stays ignored so an old store is never committed before it is migrated, and `.agents/trail.jsonl` stays opt-in/untracked by default (`D2`):

```
.DS_Store
.agents/memory
.agents/scratch/*
!.agents/scratch/.gitkeep
```

- Immediately after ensuring `.agents/scratch/*` is in `.gitignore`, build the project's FTS5 and AST graph index (`.agents/scratch/search.db`) by running `fyr index` and `fyr ast --map`, and offer `fyr index --register` for cross-project `--global` search (which works immediately because Step 4 already seeded `GUIDE-testing` and `DEPLOY-*` in `brain.db`):

```bash
fyr index
fyr ast --map
```

## Step 7: Summary, commit, push

Report what was created, or for an update what it added and what it kept as the project's, each record it seeded (ID), the `fyr index` and `fyr ast --map` summary, for a migration the import's counts and the files removed, and remind the user to run `/fyr-requirements` for a `PRD.md` this run created, and for a migration name the files moved and removed. Then, per the global git workflow, stage the created or changed paths by name, read `git diff --cached --stat`, and commit in its own call (`init: scaffold agent tree and project docs`, `init: migrate the trail into records`, or `init: update scaffold to current templates`); an update that changed nothing makes no commit. Push only when `git remote` names a remote, and ask first when Git deploy docs (`docs/deploy.md` or `README.md` (`## Deploy`)) or a `DEPLOY-*` record says a push deploys.
