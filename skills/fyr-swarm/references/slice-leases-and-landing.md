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

## 3. Deterministic Landing Only

Always land completed worker branches sequentially through `fyr gate` -> `fyr land`. Never bypass `fyr land` with ad-hoc manual merges, because `fyr land` enforces lease checks, clean working-tree invariants, trailer checks, and authoritative post-merge verification.
