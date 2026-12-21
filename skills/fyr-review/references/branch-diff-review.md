# Branch-Diff Review from a `main` Checkout

Reference for `skills/fyr-review/SKILL.md` when a read-only reviewer audits an unmerged worker branch (`work/<branch>`) while running in a `main` checkout.

## Rules

1. **Never mutate the working tree:** Never run `git checkout`, `git switch`, `git restore`, or `git stash` to view branch contents.
2. **Do not use working-tree `read_file` for branch edits:** In a `main` checkout, workspace paths reflect `main` rather than `work/<branch>`. Calling `read_file` on a changed path reads the pre-change `main` version (or fails with ENOENT on new files).
3. **Inspect diffs and full target files via `git` (or a provided worktree):**
   - Inspect summary and hunks with `git diff --stat HEAD...work/<branch>` and `git diff HEAD...work/<branch> -- <paths>`.
   - Read a full target file at the branch tip with `git show work/<branch>:<path>` (or read from the explicitly provided mounted worktree path if the dispatch supplies one).
4. **Reserve working-tree `read_file` for unchanged `main` context:** Use workspace `read_file` only for unchanged `main` callers, interfaces, tests, and ratchets needed for flow tracing (`fyr ast --affected` / `fyr search --refs`) against the branch diff.
