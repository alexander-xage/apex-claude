---
name: implement
description: "PROACTIVELY use whenever implementing a scoped code change, feature, bug fix, or refactor inside an isolated worker. Enforces reading callers and tests first, minimal targeted edits, test coverage for non-trivial logic, raw verification evidence before completion, and clean explicit-path commits."
metadata:
  kind: worker-skill
  tier: standard
  tags: "code, implement, feature, fix, refactor, change, tdd"
  inputs: "goal, scope paths, verify command"
  outputs: "commits on the worker branch, completion report with verification evidence"
  verify: "the brief's Verify command passes with observed output and the worktree is clean"
  requires: "git-discipline"
---

# Implement

Run inside an isolated worker that follows `worker-protocol` (dispatched on the **Dev Model** at **`medium` to `high`**
effort).

1. Read the code the Goal touches and every caller, test and config the change must reach. Stay strictly inside the
   brief's Scope paths; a needed edit outside Scope is a Blocker.
2. Reuse existing helpers and patterns before writing new code. Make the smallest change that fully meets the Goal.
3. **Ignore reviewer scope creep:** when addressing review feedback, fix only findings strictly within the brief's Goal
   and Scope (correctness bugs, edge cases, trust-boundary issues, missing tests for changed logic, broken Verify).
   Ignore any reviewer comment that asks for out-of-scope refactors, unrequested features, drive-by cleanups, or
   gold-plating; list ignored scope-creep items briefly in `## Notes` and do not implement them.
4. For non-trivial behavior or bug fixes, write or update a failing test first (or alongside the change) so the test
   proves the behavior, not just that the code compiles. Trivial edits need no new test.
5. Run the Verify command and inspect the raw output. On failure, fix the cause—never weaken the test—and rerun until
   it passes. Never claim success without observed command output.
6. Commit by explicit path, one reviewable unit per concern, in `git-discipline` format.
7. Confirm `git status --porcelain` prints nothing.

Report Notes: what you left out on purpose, any risk a reviewer should check, and any follow-ups found.
