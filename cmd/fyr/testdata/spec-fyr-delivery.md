# Spec — fyr: delivery   (2026-12-30)

Status: agreed

## Purpose

Defines how `fyr` builds, embeds, installs, updates, releases, and verifies the Antigravity CLI harness across every workstation without background daemons or hosted services. This spec is the single canonical home of the delivery claim (`AGENTS.md`, `.agents/rules/delivery-map.md`); canonical operator commands live in `docs/deploy.md`.

## The model

Three ways in, no way back, and nothing else:

1. **Checkout place:** A clean git clone of `git@github.com:kesokaj/fyr.git` installs via `fyr install` (rebuilding `~/.local/bin/fyr` with Go) and moves forward via `fyr update` (fast-forward `main`, rebuild, reinstall; refuses dirty trees).
2. **Release-binary place:** A standalone release binary with `embed.go` (`context/`, `skills/`, `agents/`, `commands/`, `rules/`, `workflows/`) installs `~/.gemini/config/` via `fyr install` without Git or Go, and moves forward via `fyr update` over GitHub Releases HTTPS verified against unsigned `SHA256SUMS` (`ADR-053`).
3. **Zip place (offline or restricted):** A hand-downloaded `fyr-vX.Y.Z.zip` (and optional adjacent `SHA256SUMS`) updates via `fyr update --from-zip <file>`, rejecting traversal, reporting `CHECKED` or `UNVERIFIED`, and cleaning temporary directories.

Experience stays on each machine in `~/.config/fyr/`. Five outbound flows leave the machine: (1) redacted `fyr dream` prompts, (2) isolated `fyr eval` sandboxes, (3) isolated `fyr auto` workers, (4) `missing-skill` queries to skills.sh/npm, and (5) opt-outable 24h-cached read-only HTTPS `GET` fetches to `llmleaderboard.com` for Rank metadata/priors (zero user/project/auth data sent; never `/api/subscriptions`, hooks, or `--pick`; `ADR-007`). Harness-target proposals return to the checkout only via operator `/fyr-retro` or an eval-gated `fyr auto` commit pushed by the operator (`PRD.md` R8, R9).

## Where things stand

**Built and shipped** at newest tag v12.1.0, `cmd/fyr` ships 37 action verbs plus `help`: `install`, `update`, `status`, `diff`, `uninstall`, `list`, `render`, `adopt`, `record`, `memory`, `state`, `resume`, `search`, `ast`, `vet`, `hook`, `index`, `graph`, `dream`, `auto`, `conversations`, `continue`, `gc`, `metrics`, `report`, `models`, `eval`, `verify`, `gate`, `land`, `close`, `checkpoint`, `check`, `check-intent`, `git-check`, `watch`, and `version`.

## Interfaces

Primary code surfaces: `embed.go`, `cmd/fyr/ctx_verbs.go`, `cmd/fyr/realhome_guard.go`, `internal/harness/apply.go`, `internal/gate/gate.go`, `internal/gate/verify.go`, `internal/gate/land_wave.go`, `internal/gate/land_wave_manifest.go`, `internal/state/export.go`, `internal/state/import.go`.

```text
fyr install [--repo DIR] [--home DIR] [--dry-run] [--json]
fyr update [--check] [--from-zip FILE] [--repo DIR] [--home DIR] [--dry-run]
fyr status [--repo DIR] [--home DIR] [--json]
fyr diff [--repo DIR] [--home DIR] [--json]
fyr uninstall [--home DIR] [--dry-run] [--json]
fyr verify [--if-fresh] [--test CMD] [--json]
fyr gate [--base REF] [--judge PROMPT [--judge-panel [--panel-consensus 2/3|3/3] [--judge-models M1,M2,M3]]] [REF]
fyr land [--judge PROMPT [--judge-panel [--panel-consensus 2/3|3/3] [--judge-models M1,M2,M3]]] BRANCH
fyr land --wave-file FILE [--test CMD] [--timeout D] [--json]
fyr close --id ID --title TITLE --body-file FILE
fyr state export|import ...
```

| Surface | Contract |
|---|---|
| Global flags | `--home DIR`, `--repo DIR`, `-C DIR` / `--dir DIR` accepted before or after any verb |
| Real-home guard | Any build other than `~/.local/bin/fyr` exits `2` on store-opening verbs unless `--home` is passed |
| Install target | Writes only `~/.gemini/config/{rules,skills,agents,workflows,hooks.json}`, `~/.local/bin/fyr`, and `~/.config/fyr/state.json`; never edits real-home `settings.json` |
| Release artifacts | `fyr-linux-amd64`, `fyr-darwin-arm64`, `fyr-linux-arm64`, `fyr-vX.Y.Z.zip`, unsigned `SHA256SUMS` |
| `fyr close` | Verifies `.agents/scratch/verify.stamp`, stores the closing handoff, syncs fenced `DREAM.md` proposals, and appends the closing entry to `brain.db` `activity_log` without creating `LOG.md` (`ADR-549`) |
| `judge-panel` | Opt-in 3-sandbox confined judge panel (`ADR-001`, `ADR-002`): `2/3` default or `3/3` consensus, hard cap `<= 2` tries with anonymized fenced peer rationales on retry round 2, distinct explicit `--judge-models`, `denied_actions` PASS veto + sanitized reasons, fail-closed `ESCALATE` + `0600` `O_NOFOLLOW` dissent artifact under `.agents/scratch/agents/` |
| `fyr verify` concurrency | Caps Go test concurrency automatically (`-p <N>` with `FYR_VERIFY_TEST_P` override in `[1..64]` plus intra-package `-parallel <M>`) while leaving `GOMAXPROCS` unthrottled (`ADR-551`) |
| `fyr land --wave-file` | Multi-stack Wave-Staging Integration Branch (`ADR-551`): reads `os.OpenRoot`-confined JSON wave manifest (`<= 256 KiB`, disjoint leases), stages slices in `.agents/scratch/land-wt` with fast per-slice verification, runs one authoritative full `Verify`, fast-forwards `main` once + deletes landed branches, or leaves `main` untouched and bisects `bisectedBranch` on failure; rejects combining `--wave-file` with `<branch>`/`--lease`/`--lease-file`/`--message`/`--judge`/`--judge-panel` (exit `2`) |

## Compatibility

Additive flags and new harness files prune cleanly via `~/.config/fyr/state.json`. `fyr uninstall` removes managed files and timers while preserving `~/.config/fyr/` stores (`brain.db`, `metrics.db`, `auto.json`, `auto/`, `retention.json`, `retention/`, `continuation.json`, `continuation/`, `gc.json`, `gc/`, `models-policy.json`, `models-overrides.json`, `audit/`).

## Data

- `~/.config/fyr/state.json`: Install manifest owned by `internal/harness/apply.go`; drives drift checks, orphan pruning, and `fyr uninstall`.
- `.agents/scratch/verify.stamp`: `0600` git tree digest owned by `internal/gate` (`fyr verify`); checked by `Stop` and `fyr close`.
- `<bundle>.zip`: `0600` SHA-256-verified archive owned by `internal/state` (`manifest.json` with `MaxBrainSchema = 7` and `MaxMetricsSchema = 17`, `brain_records.ndjson`, `metrics_sanitized.ndjson`, optional `sim_ledger.ndjson` with `--include-memory`; `activity_log` stays local to `brain.db` per `ADR-549`).

## Failure modes

| Trigger | Observable result | Retry | Action |
|---|---|---|---|
| Non-installed `fyr` build invoked without `--home` on guarded verb | Exit `2` before opening any store (`cmd/fyr/realhome_guard.go`) | no | Pass `--home .agents/scratch/<name>` or run `~/.local/bin/fyr` |
| `fyr update` on dirty git checkout | Exit `1` refusal; zero files modified | no | Commit, stash, or clean the checkout before updating |
| Release download or zip fails `SHA256SUMS` check | Exit `1` refusal; existing binary untouched | yes | Re-download assets or verify GitHub Release tag |
| Skill/agent lint fails (unknown tool, empty/missing `tools:` / `tools: []` per `BUG-008`, `> 140`-char description, disallowed key) | Exit `1` before writing `~/.gemini/config/` | no | Fix offending frontmatter or `knownTools` mismatch and rerun |
| Embedded tree disagrees with git-tracked files | `TestEmbedHoldsOnlyTrackedFiles` fails | no | Remove untracked/ignored files under embedded dirs before building |
| `fyr gate --judge` / `--judge-panel` diff exceeds `96 KiB` | `readGateJudgeDiff` refuses at preflight before model resolution or sandbox launch | no | Narrow the diff range or split into smaller slices before re-running |
| `fyr land --wave-file` manifest invalid (symlink, traversal, `> 256 KiB`, overlapping leases) or conflicting flags | Exit `2` refusal before mutating worktrees or `main` | no | Fix manifest path/entries or drop incompatible single-branch flags |
| `fyr land --wave-file` final `Verify` fails | Exit `1`; `main` untouched and `bisectedBranch` identifies the failing slice | yes | Fix or exclude `bisectedBranch` and re-land remaining `ready_branches` |

## Non-goals

- Supporting non-Antigravity CLIs, hosted update servers, background daemons, or vendoring harness files into consumer repos.

## Verification

- `cmd/fyr/delivery_test.go`: `TestDeliverySpecCurrent`, `TestDeliverySpecBounded`, `TestNewestVersion`
- `cmd/fyr/flags_test.go`, `cmd/fyr/verb_gate_test.go`, `cmd/fyr/verb_land_wave_test.go`: `TestOneRepositoryName`, `TestReorder`, `TestVerbRefusesAnotherVerbsFlag`, `TestCloseWritesLogAndSyncsTodo`, `TestVerbLandWaveHappyPath`, `TestVerbLandWaveInvalidFlags`, `TestVerbLandWaveManifestRefusal`, `TestVerbLandWaveVerifyFailureBisect`
- `internal/harness`: `TestInstallStatusResyncUninstall`, `TestUninstallKeepsModelsPolicy`, `TestLintPermissionKeysByKind`
- `internal/gate`: `TestVerifyHappyAndMustFail`, `TestVerifyTestParallelism`, `TestVerifyGoWorkSafeTestCmdAndNonGoDigest`, `TestGateChecksAndMustFail`, `TestLandAndCloseE2E`, `TestLoadWaveManifest`, `TestLoadWaveManifestSecurityAndSymlinkRoot`, `TestLandWaveGoHappyPath`, `TestLandWaveNonGoHappyPath`, `TestLandWavePerSliceGateFailureLeavesMainUntouched`, `TestLandWaveFinalVerifyFailureBisectsOffendingSlice`, `TestLandWaveMidRunMainMutationRefused`, `TestLandWaveBranchOnlyIgnoresShadowDir`, `TestGateJudgeOversizedDiffPreflight`, `TestGateJudgeOversizedDiffRefusesBeforeModelResolution`, `TestJudgePanelRefusesOversizedDiffBeforeModelResolution`
- `internal/state`: `TestExportDefaultExcludesMemoryAndWritesAtomic0600Manifest`, `TestStateSIMRoundTrip`, `TestStateCLIRejectsCorruptZipSlipAndFutureSchema`
- Root package: `TestEmbedHoldsOnlyTrackedFiles`, `TestHarnessMap`
