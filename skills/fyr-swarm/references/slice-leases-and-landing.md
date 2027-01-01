# Slice Leases, Pre-Gate Ratchets, and Landing Discipline

Reference for `skills/fyr-swarm/SKILL.md`.

## 1. Coupled-Contract Slice Leases

Keep coupled contract files inside the same `Files:` write lease so parallel workers never drift on shared invariants:

- **Same-slice rule:** When a change modifies a shared schema, version cap, interface contract, enum table, or generated artifact alongside its consumer or test assertion, place all coupled files in one slice's `Files:` header.
- **Wave sequencing (`after:`):** When splitting coupled surfaces across phases is unavoidable, sequence the dependent phase into a later wave with `after: Phase <N>` rather than running them concurrently in the same wave.
- **Never widen leases mid-flight:** If a worker discovers an unleased coupled file, the worker stops with `BLOCKED` naming the path so the coordinator re-scopes cleanly.

## 2. Pre-Gate Repo-Root Ratchet Tests

Run the repository's root ratchet and architecture fitness tests inside the worker before returning for `fyr gate`:

- For Go repositories with root ratchet suites (budget, diet, audience, layering, or modularity tests), run `go test -count=1 .` alongside the slice's package tests (or the project's equivalent root fitness suite for non-Go stacks).
- Failing fast inside the worker catches skill-diet, audience, file-count, and architecture violations before `fyr gate` and avoids wasted coordinator gate/land round-trips.

## 3. Pre-Wave `TODO.md` Commit & Deterministic Landing Only

- **Commit `TODO.md` `## Now` before Wave 1:** Immediately after plan approval and before branching parallel `work/*` slices, commit the active `PLAN-*` mirror under `TODO.md` `## Now` on `main` so scratch worktrees created during `fyr land` pass `fyr check` on the first pass. Mark post-wave integration, multi-lens review, and closeout phases coordinator-only rather than worker slices.
- **Deterministic landing:** For `>= 2` disjoint passing worker branches, prefer wave-staged landing via `fyr land --wave-file <manifest> --json` (one authoritative `-race` verify and `bisectedBranch` recovery); for a single branch, `wave_land=false`, or `--judge` runs, land completed worker branches one at a time through `fyr gate` -> `fyr land` (budgeting `>= 600s` for serialized `fyr land --judge` full-suite `-race` runs). Never bypass `fyr land` with ad-hoc manual merges, because `fyr land` enforces lease checks, clean working-tree invariants, trailer checks, and authoritative post-merge verification.

## 4. Surviving `work/<slice>` Branch-Ref Recovery

When an active builder worktree (`workspace="share"`) is torn down after completing a turn, the worktree directory disappears while the committed `work/<slice>` branch ref can still survive with unmerged commits:

- Before rebuilding or re-dispatching a slice whose worktree was removed, inspect surviving refs first (`git branch --list 'work/*'`, `git log --oneline main..work/<slice>`, `git diff --stat main...work/<slice>`).
- If valid commits already exist on `work/<slice>` within the slice's `Files:` lease, verify and land that surviving ref sequentially through `fyr gate` -> `fyr land` instead of discarding completed work or duplicating the slice.

## 5. Coupled-Slice Integration Verification

Isolated per-slice passes do not guarantee combined behavior when parallel slices independently add or tune interacting logic (such as search/retrieval graph edges, ranking heuristics, shared parsers, or multi-stage pipelines):

- After landing coupled slices sequentially onto `main`, run the subsystem's combined integration tests and quality/retrieval benchmarks across the merged tree together rather than relying on isolated slice runs alone.
- If combined verification regresses even though each slice passed independently, calibrate the coupled slices together on `main` (or in a follow-up calibration slice) before closing the wave.

## 6. Lease Completeness and Same-File Sibling Sweeps

- **Package-wide test caller check before freezing `Files:`:** Alongside `fyr ast --affected` caller closure (`slice-sizing.md` § 1), search every `*_test.go` file in each touched Go package—not just `<stem>_test.go`—for callers and behavioral assertions on modified symbols before locking a slice's `Files:` lease (and `PLAN-*` `files:` line), so `go test` does not fail in an unleased sibling test file.
- **OS build-tag parity on new test files:** When a slice touches OS-split files (`*_unix.go` / `*_linux.go` / `*_darwin.go` / `*_other.go` or `//go:build` tags) or adds tests calling platform-only `syscall` APIs, lease a build-tagged test file matching the source constraint (`*_unix_test.go` with `//go:build unix` for Unix-wide APIs such as `syscall.Mkfifo`, or `*_linux_test.go` / `*_darwin_test.go` for single-OS APIs) rather than an untagged `*_test.go`.
- **Same-file sibling and dead-helper sweep inside leased files:** Within each leased file, check sibling handlers or queries sharing the same invariant (for example paired `SELECT`/`DELETE` paths or sibling draft-apply functions) and delete any internal helpers or constants left unreferenced after unexporting or refactoring.
