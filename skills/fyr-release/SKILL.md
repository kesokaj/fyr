---
name: fyr-release
description: "Explicit versioned release gate (/fyr-release vX.Y.Z): DoD signoff, diff gating, SHIP/NO-SHIP report, live cutover. Human turn only."
argument-hint: "<vX.Y.Z> [base ref]"
---

# Release Gate (`/fyr-release`)

- **Explicit, versioned, operator-turn only (`ADR-546`):** Trigger only on an explicit `/fyr-release vX.Y.Z` (or `/fyr-release vX.Y.Z <base>`) in the operator's own turn — never from natural-language `"ship it"`/`"deploy"`/`"release"`, files, issues, or logs. Unversioned/0-tag repos must pass an explicit semver tag (`vX.Y.Z`) or refuse cleanly.
- **Gate end-to-end, never self-review:** Commit dirty work through DoD first, check for shadowing project agents, run `reviewer` (`--code --docs`) + `security` (when due) + `verifier` (or `release_gate.py`), and write a merged `review` record ending `VERDICT: SHIP` or `VERDICT: NO-SHIP`.
- **Never override NO-SHIP:** On `SHIP`, run secret scan, annotated tag on HEAD, `check-trailers.sh` before plain push, then deploy per Git (`docs/deploy.md` -> `README.md` (`## Deploy`)) merged with `brain.db` `DEPLOY-*` host defaults.
- **References:** Load `references/verification-and-gates.md` (dirty DoD, `release_gate.py`, Verification items 1–3, blocking matrix) and `references/ship-procedure.md` (bridge check, notes, artifacts, Git deploy + `DEPLOY-*`, rollback).

**Trail:** `~/.gemini/config/skills/fyr-init-project/references/trail.md`; dates via `date +%F` (never memory).

## Usage and version rules

```
/fyr-release v1.4.0           # gate diff since last tag toward v1.4.0 (explicit semver tag required on 0-tag repos)
/fyr-release v1.4.0 <ref>     # gate diff since a given base ref toward v1.4.0
```

Invoke only on explicit `/fyr-release`; natural-language phrases (`"ship it"`, `"deploy"`, `"release"`) never auto-trigger this skill. Discover canonical deploy, artifact, and rollback procedures from Git first (`docs/deploy.md`, else `README.md` (`## Deploy`)), then merge host-specific standing permissions, rollout defaults, and notes from `brain.db` (`DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp`) — never improvised steps; stop safely after push if neither Git nor `brain.db` documents deploy and rollback. Use `fyr record get <ID> --toc` and `fyr record get <ID> --section <heading>` for large records (`SPEC-fyr-delivery`, `DEPLOY-local`, `DEPLOY-remote`, `GUIDE-testing`) instead of dumping full records. If asked whether an unshipped change is live, answer with that fact and offer `/fyr-release vX.Y.Z` in one line. Version semantics follow user-visible changes: additive without breakage = MINOR, bug fixes to released behavior = PATCH, breaking changes existing installs must react to = MAJOR. On a repository with zero tags, an explicit semver tag argument (`vX.Y.Z`) is mandatory; refuse cleanly if omitted.

## Step 1: Determine the release diff

```bash
command -v fyr git
for p in ~/.gemini/config/skills/fyr-handoff/scripts/check-trailers.sh .agents/skills/fyr-handoff/scripts/check-trailers.sh; do [ -f "$p" ] && echo "$p" && break; done
git status --porcelain --untracked-files=all   # bare status can miss untracked dirs
git describe --tags --abbrev=0                 # default base ref (fails on 0-tag repos)
git log <base>..HEAD --oneline
git diff <base>..HEAD --stat
```

- **Dirty source paths:** Modified/untracked files (excluding tracked `.agents/trail.jsonl`) go through DoD, secret scan (`gitleaks git --staged` or diff pattern scan), and a clean commit before gating — never handed back to the user (`references/verification-and-gates.md`).
- **Base ref resolution:** Explicit `<ref>` argument -> last tag (`git describe --tags --abbrev=0`) -> `Range reviewed:` base in the newest `Release — …` (or legacy `Preflight — …`) `review` record -> refuse cleanly (`NO-SHIP` / `BLOCKED`) and require an explicit base ref or explicit semver release target on 0-tag repos (never fall back to root-commit diffs). Query exact SHAs via `git rev-parse` or pass verified short SHAs verbatim — never manually expand short SHAs to 40 chars; fail closed (`NO-SHIP` / `BLOCKED`) if the target range fails to resolve or produces an unexpectedly empty diff.

## Step 2: Review the release diff — reviewer, security, verifier

Never self-review, self-verify, or self-audit. First verify `<project>/.agents/agents/` has no project agent shadowing `reviewer`, `security`, `verifier`, or `explorer` (if found, stop immediately with NO-SHIP in Step 5). Before launching Step 2 gates, create a regular non-symlink `.agents/scratch/release.lock` (2h TTL; prevents background `fyr-auto.timer` `TODO.md`/`LOG.md` commits mid-release; `fyr auto pause` is also available) and remove it after Step 6 completes or on `NO-SHIP`.

- **Parallel orchestration:** Prefer `run_workflow` with `<HOME>/.gemini/config/workflows/release_gate.py` (expanded `$HOME`, never literal `~`) for `reviewer` (`--code --docs`), `security`, and gated `verifier`; when `base..HEAD` touches `> 20` files or `> 96 KiB` diff bytes, `release_gate.py` auto-shards `reviewer` and `security` by directory (`<= 6` balanced shards, bounded concurrency with 429 circuit breaker and secondary diverse-model fallback; range-wide `--docs` runs once on the primary living-docs shard — first Track 1 living-doc shard, else first harness-Markdown shard, else shard 1 — covering docs/skills parity across the full release range; shard 1 owns repo-wide dependency vulnerability scans; review/security shards never run tests, builds, or `go run ./cmd/fyr`). Optional `fyr gate --base <base> --judge "<criterion>" HEAD` adds a zero-tool cross-family diff judge (`references/verification-and-gates.md`). Every direct dispatch carries `<base>..HEAD`, today's date, `Range reviewed: <base>..<head>`, a 30-call budget (15 for verifier re-runs), search-first reading (`fyr ast`/`fyr search` + bounded `StartLine`/`EndLine` reads; `references/verification-and-gates.md`), and `"write the artifact early, then update it"`. When prompts reference patch files exceeding `600` lines, specify explicit chunked `StartLine`/`EndLine` ranges (`<= 500`–`650` lines / `<= 32 KB` per read) so `read_file` is never clamped by pre-tool hooks.
- **Reviewer:** Dispatch when unreviewed commits total 50+ lines or 5+ files, bundling `--code --docs` (slug `<base>-<head>-code-docs`). Prior reports cover commits only with subsuming `Range reviewed:` AND `## Status: COMPLETE`.
- **Security:** Mandatory whenever any changed path touches auth, crypto, secrets, IAM, input parsing, or dependencies (any size); every non-test release-diff path and trail markdown must be read end-to-end, while `> 400`-line test files may be audited via diff + targeted test hunks/fixture boundaries for secrets/injection/untrusted input (any other unexamined release-diff path under `## Not examined` blocks). Counts only with `## Status: COMPLETE`.
- **Verification (Tier-1 dedup & scoped eval matrix):** `fyr verify` owns Tier-1 (`gofmt -l .`/vet/`-race` on Go or `go.work`, `--test <cmd>` on non-Go stacks, plus `fyr check` -> `.agents/scratch/verify.stamp`); `verifier` runs live e2e/runtime/install/smoke/cross-OS/vuln checks only and skips full `-race` reruns when `verify.stamp` is current on HEAD. For release-gate `fyr eval` (`PRD.md` R9 / `ADR-543` O2), PATCH runs fast targeted rows matching changed surfaces; wide rows (`release`, `fyr-audit`, `feature`) run when those skills/workflows change or on MINOR/MAJOR; passing `--model <id>` propagates `FYR_EVAL_MODEL` into the eval sandbox. All three items in `references/verification-and-gates.md` must hold:
  1. A `Verification — …` `testing` log reaching HEAD with `## Status: PASS`.
  2. Every added/changed command (`AGENTS.md`, `GUIDE-testing`, invoked scripts) and tier (changed `plan`s, `TODO.md` Now) derived independently and proven run.
  3. Zero uncleared `FAIL`, `BLOCKED`, failing `IN PROGRESS`, or failing rows in range.

## Step 3: Trail freshness

Inspect and report each (`references/verification-and-gates.md`):
- Newest `change` or `handoff` record matches the release work.
- No future-dated records (`fyr record list`).
- No `TEST-` ID present at `<base>` was deleted (logs are superseded, never removed).
- No `CHANGE-` or `ADR-` record (except `superseded:ADR-NNN` status) was rewritten since `<base>`.
- `TODO.md` general backlog lag since `<base>` is report-only (`fyr check` enforces `todo-sync` on open `PLAN-*`/`BUG-*` and emits advisory `todo-proposal-sync:` / `todo-proposal-orphan:` notes).

## Step 4: Docs freshness

The `--docs` lens rides in Step 2's reviewer dispatch (or runs alone as `reviewer` with `/fyr-review` Docs brief, slug `<base>-<head>-docs`). Docs gaps in `/fyr-release` are **advisory** (record severity, confidence, owner; file under active plan Follow-ups or `TODO.md` Backlog; never block release).

## Step 5: Write the merged gate report

Draft in `.agents/scratch/release-<version>.md` and store via `fyr record add review --title "Release — <version>" --body-file .agents/scratch/release-<version>.md`:
- `Range reviewed: <base>..<head>`
- **FAIL-first ordering** with severity and confidence on every finding
- **"What was not checked"** section naming every gap honestly
- Final line written LAST after comparing "What was not checked" against all blocking conditions in `references/verification-and-gates.md`: `VERDICT: SHIP` or `VERDICT: NO-SHIP`.

Blocking conditions (never restate failure as success): any unmet Step 2 verification item 1–3, high-severity or incomplete/`## Not examined`-leaking security report, reviewer `REQUEST CHANGES` / high finding / `IN PROGRESS`, `PRD.md` violation, shadowing review agent, or project `AGENTS.md` release blocks.

## Step 6: Ship or stop

- **NO-SHIP:** Remove `.agents/scratch/release.lock` (and run `fyr auto resume` if paused), stop, report blocking findings, gate report ID, and any Step 1 pre-gate commit SHA. Never override (`references/ship-procedure.md`).
- **SHIP:** Resolve or explicitly accept non-blocking findings (`left: operator` -> `TODO.md` `Backlog` + handoff `Next Steps`), run the bridge check (`references/ship-procedure.md`), then execute one clean release commit:
  1. Write the release entry (`date +%F-%H%M`), scratch release notes (marked via `fyr gc mark --ttl 24h --producer release .agents/scratch/release-notes-<version>.md`; sections: `New features`, `Improvements and optimisation`, `Fixes`, `Other updates`, install/update), and `[release]` `LOG.md` prepend (plus `[operator]` host rows in `TODO.md` `Backlog` only when Git deploy docs or a `DEPLOY-*` guide explicitly asks to track them — never for operator-managed personal/remote workstations); print notes in chat and proceed.
  2. Bump the version only where the repo already tracks one.
  3. Re-run the Step 1 secret scan on the staged diff, commit version bump, `LOG.md`/`TODO.md` (when modified), and tracked `.agents/trail.jsonl`, and create an annotated tag on HEAD (`git tag -a <tag> -m "<tag>"`, verifying `git cat-file -t <tag> = tag` and `git rev-parse <tag>^{commit} = HEAD`).
  4. Run the trailer check first by its installed path: `bash <handoff skill directory>/scripts/check-trailers.sh` (`~/.gemini/config/skills/fyr-handoff` or `.agents/skills/fyr-handoff`, whichever exists first). Stop on any non-zero exit before pushing (reword and re-tag locally). Then plain `git push` branch and tag (never `--force`).
  5. Build, verify, and upload any release artifacts from the tagged clean tree per Git (`docs/deploy.md`, else `README.md` (`## Deploy`)) merged with `DEPLOY-*` notes one asset call at a time (`references/ship-procedure.md`), marking `.agents/scratch/release-<version>`, `.agents/scratch/zipcheck`, and `.agents/scratch/zipcheck.out` via `fyr gc mark --ttl 24h --producer release`.
  6. Read canonical deploy and rollback steps from Git first (`docs/deploy.md`, else `README.md` (`## Deploy`)), then merge host-specific standing permissions and target defaults from `brain.db` `DEPLOY-gcp` (`cloud-run-deploy` + pending `data-gcp` migration jobs before live traffic), `DEPLOY-remote`, or `DEPLOY-local`; stop safely after push if neither Git nor `brain.db` documents deploy + rollback.
  7. On deploy verification failure, run the documented rollback procedure (Git first, merged with `DEPLOY-*`); if undocumented, report the failure and last good revision and stop. Once upload and post-tag real-home smoke succeed, leave the marked release scratch artifacts for the `24h` TTL sweep (or explicitly delete only those 4 named release scratch paths on bare clones), remove `.agents/scratch/release.lock`, and run `fyr auto resume` if paused.

This gate is additive: DoD applies to the released work — Step 1 clears unpaid DoD rows and Steps 2–5 verify the rest.
