# Slice Sizing, Lease Closure, and Judge Diff Fallback

Reference for `skills/fyr-swarm/SKILL.md`.

## 1. Slice Budgets and Pre-Dispatch Closure

Size every parallel builder slice so it finishes edits, scoped tests, and commit cleanly within both the `120`-call `[SUBAGENT_BUDGET]` ceiling and the `96 KiB` `--judge` split-diff cap.

### Pre-Dispatch Lease Closure and File Budget

1. **Close symbol-change leases with `fyr ast --affected`:** Before locking `Files:` leases for any slice that deletes, renames, or changes the signature of a symbol, run `fyr ast --affected` and include every production and `_test.go` caller in that slice's lease so no worker hits an unleased compile break mid-wave.
2. **Cap each isolated builder slice at `<= 6` files (within `1–2` Go packages):** Even across only `2` packages, `8–12` file slices can exhaust the `120`-call `[SUBAGENT_BUDGET]` ceiling during `-race` verification right before `git commit`.
3. **Pre-split `8+`-file phases before Wave 1 dispatch:** Decompose any phase touching `8+` files into pairwise-disjoint sub-slices before Wave 1 dispatch rather than recovering after a mid-wave budget abort.

## 2. Package Scope Budget (`1–2` Go Packages)

Keep every isolated builder slice scoped to `1–2` Go packages:

- **Why `4`-package slices fail:** Assigning a single builder slice across `4` Go packages simultaneously exhausts subagent tool-call budgets and inflates the branch diff past the `96 KiB` `--judge` split-diff cap.
- **How to split:** Partition multi-package work along package boundaries into disjoint `1–2` package slices (`<= 6` files each), sequencing dependent slices into a later wave via `after: Phase <N>` when contracts couple across packages (see `slice-leases-and-landing.md`).

## 3. Judge Diff Thresholds and `> 96 KiB` Verified-Slice Fallback

`fyr gate --judge` and `fyr land --judge` enforce a `96 KiB` split-diff payload cap (`120 KiB` total prompt). Match the gate strategy to the slice's `git diff --stat` / byte size:

| Verified slice diff size | Gate / review path |
|---|---|
| `<= 60 KiB` | Standard `fyr gate` / `fyr land --judge` with default policy-picked cross-family judge model. |
| `60–96 KiB` | Pass a faster policy-allowed cross-family concrete judge model (`--judge-model <id>`, resolved via `fyr models --pick judge` or `models-policy.json` `role_preferences`, verified with `fyr models policy check`) to avoid 3-minute timeouts. |
| `> 96 KiB` | Keep slice diffs smaller during planning; when an already-verified slice branch still exceeds `96 KiB`, dispatch an isolated read-only `reviewer` subagent over the slice branch 3-dot diff (`git diff <base>...<branch>`) writing only to `.agents/scratch/agents/`, then land deterministically via `fyr land`. |
