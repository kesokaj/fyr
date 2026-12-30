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

Discover canonical deploy, artifact, and rollback steps from Git first (`docs/deploy.md`, else `README.md` (`## Deploy`)), merging host-specific standing permissions, rollout defaults, and notes from `brain.db` (`DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp`) — stop safely after push if neither documents deploy and rollback. Use `fyr record get <ID> --toc` and `--section <heading>` for large records (`SPEC-fyr-delivery`, `DEPLOY-*`, `GUIDE-testing`). If asked whether an unshipped change is live, answer factually and offer `/fyr-release vX.Y.Z` in one line. Version semantics: additive = MINOR, bug fixes = PATCH, breaking = MAJOR.

## Step 1: Determine the release diff

```bash
command -v fyr git
for p in ~/.gemini/config/skills/fyr-handoff/scripts/check-trailers.sh .agents/skills/fyr-handoff/scripts/check-trailers.sh; do [ -f "$p" ] && echo "$p" && break; done
git status --porcelain --untracked-files=all   # bare status can miss untracked dirs
git describe --tags --abbrev=0                 # default base ref (fails on 0-tag repos)
git log <base>..HEAD --oneline
git diff <base>..HEAD --stat
```

- **Dirty source paths:** Bring modified/untracked files (except tracked `.agents/trail.jsonl`) through DoD in separate steps — `fyr verify`, `fyr close` while `verify.stamp` is valid, named `git add` + `git diff --cached --stat`, secret scan, bare `git commit` (never chained onto tests/verify), then trailer check + `git push` (stamp-less `handoff` stays after push; `references/verification-and-gates.md`).
- **Base ref resolution:** Explicit `<ref>` argument -> last tag (`git describe --tags --abbrev=0`) -> `Range reviewed:` base in the newest `Release — …` (or legacy `Preflight — …`) `review` record -> refuse cleanly (`NO-SHIP` / `BLOCKED`) and require an explicit base ref or explicit semver release target on 0-tag repos (never fall back to root-commit diffs). Query exact SHAs via `git rev-parse` or pass verified short SHAs verbatim — never manually expand short SHAs to 40 chars; fail closed (`NO-SHIP` / `BLOCKED`) if the target range fails to resolve or produces an unexpectedly empty diff.

## Step 2: Review the release diff — reviewer, security, verifier

Never self-review, self-verify, or self-audit. First verify `<project>/.agents/agents/` has no project agent shadowing `reviewer`, `security`, `verifier`, or `explorer` (if found, stop immediately with NO-SHIP in Step 5). Before launching Step 2 gates, create a regular non-symlink `.agents/scratch/release.lock` (2h TTL; prevents background `fyr-auto.timer` `DREAM.md`/`TODO.md` sync commits mid-release; `fyr auto pause` is also available) and remove it after Step 6 completes or on `NO-SHIP`.

- **Parallel orchestration:** Prefer `run_workflow` with `<HOME>/.gemini/config/workflows/release_gate.py` (expanded `$HOME`, never `~`) for `reviewer` (`--code --docs`), `security`, and gated `verifier`; `> 20` files or `> 96 KiB` auto-shards (`<= 6` shards, bounded concurrency, 429 breaker, diverse fallback; full-range `--docs` on primary living-docs shard; shard 1 owns vuln scans; no tests/builds in review/security shards; `references/verification-and-gates.md`). On `NO-SHIP` Round 2 (only when every Round 1 code and security shard reached `COMPLETE` with zero unexamined paths; else re-run incomplete shards over `<release_base>..HEAD`), run delta-only (`base_ref=<r1_head>`, `head_ref=HEAD`, metadata `delta_from=<r1_head>`) + full-range `--docs` + live `verifier`. Optional `fyr gate --base <base> --judge "<criterion>" HEAD` adds a cross-family diff judge. Multi-shard/direct dispatches require coordinator `git diff --stat` + `fyr ast --skeleton`/`--slice` shard manifests, `<base>..HEAD`, date, `Range reviewed: <base>..<head>`, 30-call target / 40-call ceiling (draft by call 12–15, stop opening files by call 32; 15 for verifier re-runs), search-first reading (`fyr ast`/`fyr search` + chunked `StartLine`/`EndLine` windows `<= 400–600` source/docs, `<= 800` spilled/scratch, `<= 32 KB`), and early artifact drafting.
- **Reviewer:** Dispatch when unreviewed commits total 50+ lines or 5+ files (stricter release-gate threshold, distinct from routine 200+ LOC / 8+ files DoD), bundling `--code --docs` (slug `<base>-<head>-code-docs`). Prior reports cover commits only with subsuming `Range reviewed:` AND `## Status: COMPLETE`.
- **Security:** Mandatory whenever any changed path touches auth, crypto, secrets, IAM, input parsing, or dependencies (any size); every non-test release-diff path and trail markdown must be read end-to-end, while `> 400`-line test files may be audited via diff + targeted test hunks/fixture boundaries for secrets/injection/untrusted input (any other unexamined release-diff path under `## Not examined` blocks). Counts only with `## Status: COMPLETE`.
- **Verification (Tier-1 dedup & scoped eval matrix):** `fyr verify` owns Tier-1 (`gofmt -l .`/vet/`-race` on Go or `go.work`, `--test <cmd>` on non-Go stacks, plus `fyr check` -> `.agents/scratch/verify.stamp`); `verifier` runs live e2e/runtime/install/smoke/cross-OS/vuln checks only and skips `-race` reruns when `verify.stamp` is current on HEAD. For release-gate `fyr eval` (`PRD.md` R9 / `ADR-543` O2), PATCH runs fast targeted rows; wide rows (`release`, `fyr-audit`, `feature`) run on those surfaces or MINOR/MAJOR (`--model <id>` sets `FYR_EVAL_MODEL`); reuse a same-day `fyr eval` `PASS` record when zero diff exists under `embed.go`, `cmd/fyr/`, `context/`, `rules/`, `skills/`, `agents/`, `workflows/`, `internal/{hooks,vet,eval,harness,isolate,models,readledger,redact}/`. Use the exit-0 `cli-*.log` `Failed to parse` loop and, on self-hosted `fyr` releases, stage a temp HEAD binary under `.agents/scratch/` (`### Self-Hosted fyr Pre-Cutover Check Skew`; never `go install` in gate shards) per `references/verification-and-gates.md`. All three items there must hold:
  1. A `Verification — …` `testing` log reaching HEAD with `## Status: PASS`.
  2. Every added/changed command (`AGENTS.md`, `GUIDE-testing`, invoked scripts) and tier (changed `plan`s, `TODO.md` Now) derived independently and proven run.
  3. Zero uncleared `FAIL`, `BLOCKED`, failing `IN PROGRESS`, or failing rows in range.

## Step 3: Trail freshness

Inspect and report each (`references/verification-and-gates.md`):
- Newest `change` or `handoff` record matches the release work.
- No future-dated records (`fyr record list`).
- No `TEST-` ID present at `<base>` was deleted (logs are superseded, never removed).
- No `CHANGE-` or `ADR-` record (except `superseded:ADR-NNN` status) was rewritten since `<base>`.
- `TODO.md` general backlog lag since `<base>` is report-only (`fyr check` enforces `todo-sync` on open `PLAN-*`/`BUG-*` and emits advisory `dream-proposal-sync:` / `dream-proposal-orphan:` notes for `DREAM.md`).

## Step 4: Docs freshness

The `--docs` lens rides in Step 2's reviewer dispatch (or runs alone as `reviewer` with `/fyr-review` Docs brief, slug `<base>-<head>-docs`). Docs gaps in `/fyr-release` are **advisory** (apply 3-bucket triage in `references/ship-procedure.md`: fix actionable docs using `path:start-end (Symbol)`, mark low nits `left: accepted (no backlog)`; never block release).

## Step 5: Write the merged gate report

Draft in `.agents/scratch/release-<version>.md` and store via `fyr record add review --title "Release — <version>" --body-file .agents/scratch/release-<version>.md` (always `--body-file` under `.agents/scratch/`, never pipe `echo` into `fyr record`):
- `Range reviewed: <base>..<head>`
- **FAIL-first ordering** with severity and confidence on every finding
- **"What was not checked"** section naming every gap honestly
- Final line written LAST after comparing "What was not checked" against all blocking conditions in `references/verification-and-gates.md`: `VERDICT: SHIP` or `VERDICT: NO-SHIP`.

Blocking conditions (never restate failure as success): any unmet Step 2 verification item 1–3, high-severity or incomplete/`## Not examined`-leaking security report, reviewer `REQUEST CHANGES` / high finding / `IN PROGRESS`, `PRD.md` violation, shadowing review agent, or project `AGENTS.md` release blocks.

## Step 6: Ship or stop

- **NO-SHIP:** Remove `.agents/scratch/release.lock` (and run `fyr auto resume` if paused), stop, report blocking findings, gate report ID, and any Step 1 pre-gate commit SHA; fix defects with sibling-site sweep and re-gate via delta-only Round 2 (`references/verification-and-gates.md`). Never override (`references/ship-procedure.md`).
- **SHIP:** Apply 3-bucket triage (`references/ship-procedure.md`: fix `defect` + sibling-site sweep, fix `actionable doc` using `path:start-end (Symbol)`, mark `low nit` `left: accepted (no backlog)`; only genuine `left: operator` choices enter `TODO.md` `## Backlog` + handoff `Next Steps`), run the bridge check, then execute one clean release commit:
  1. Write the release entry (`date +%F-%H%M`), scratch release notes (marked via `fyr gc mark --ttl 24h --producer release .agents/scratch/release-notes-<version>.md`), and `fyr record log --add --tag release --id vX.Y.Z --summary "..."` (add `[operator]` host rows in `TODO.md` only when deploy docs ask); print notes and proceed (`references/ship-procedure.md`).
  2. Bump the version only where the repo already tracks one.
  3. Stage by name (version bump, modified `TODO.md`/`ROADMAP.md`/`DREAM.md`, tracked `.agents/trail.jsonl`), check `git diff --cached --stat`, re-run secret scan, run bare `git commit`, and create annotated tag `git tag -a <tag> -m "<tag>"` on `HEAD` (verify `git cat-file -t <tag> = tag` and `<tag>^{commit} = HEAD`).
  4. Run the trailer check first by its installed path as a separate step: `bash <handoff skill directory>/scripts/check-trailers.sh` (`~/.gemini/config/skills/fyr-handoff` or `.agents/skills/fyr-handoff`, whichever exists first). Stop on non-zero exit before pushing (reword and re-tag locally). Then run plain `git push` branch and tag separately (never `--force`).
  5. Build, verify, and upload any release artifacts from the tagged clean tree per Git (`docs/deploy.md`, else `README.md` (`## Deploy`)) merged with `DEPLOY-*` notes one asset call at a time (`references/ship-procedure.md`), marking `.agents/scratch/release-<version>`, `.agents/scratch/zipcheck`, and `.agents/scratch/zipcheck.out` via `fyr gc mark --ttl 24h --producer release`.
  6. Read canonical deploy and rollback steps from Git first (`docs/deploy.md`, else `README.md` (`## Deploy`)), then merge host-specific standing permissions and target defaults from `brain.db` `DEPLOY-gcp` (`cloud-run-deploy` + pending `data-gcp` migration jobs before live traffic), `DEPLOY-remote`, or `DEPLOY-local`; stop safely after push if neither Git nor `brain.db` documents deploy + rollback.
  7. On deploy verification failure, run the documented rollback procedure (Git first, merged with `DEPLOY-*`); if undocumented, report the failure and last good revision and stop. Once upload and post-tag real-home smoke succeed, leave the marked release scratch artifacts for the `24h` TTL sweep (or explicitly delete only those 4 named release scratch paths on bare clones), remove `.agents/scratch/release.lock`, and run `fyr auto resume` if paused.

This gate is additive: DoD applies to the released work — Step 1 clears unpaid DoD rows and Steps 2–5 verify the rest.
