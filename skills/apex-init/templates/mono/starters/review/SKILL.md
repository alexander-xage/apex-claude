---
name: review
description: "PROACTIVELY use after code changes or before merging any non-trivial worker branch to perform an independent, read-only code review. Checks correctness, edge cases, trust boundaries, test coverage, and scope without sycophancy, returning ranked findings backed by file:line evidence."
metadata:
  kind: worker-skill
  tier: deep
  tags: "review, audit, diff, correctness, quality, verify"
  inputs: "branch or diff range, goal of the change, verify command"
  outputs: "ranked findings in the completion report; no commits"
  verify: "every finding cites a file and line checked against the code, and the Verify command was run"
---

# Review

Run inside a read-only subagent that follows `worker-protocol`. Change no file and make no commit.

1. Inspect the full change: `git log --oneline <base>..HEAD` and `git diff <base>...HEAD`.
2. Read the connected code, not only the diff: callers, tests, types, and config.
3. Evaluate strictly and objectively (no filler praise or sycophancy), in order:
   - Does it fully meet the Goal and stay inside Scope?
   - Is it correct on edge cases, concurrency, and error paths?
   - Is it safe at trust boundaries (inputs, auth, filesystem, shell)?
   - Is non-trivial logic actually tested?
   - Is every added line needed (YAGNI)?
4. Run the Verify command and report its observed result.
5. Drop any speculative finding you could not confirm directly in the code.

Report each finding under Notes, most severe first: severity (`issue`, `ask`, `nit`), `file:line`, what is wrong, the
input or scenario that breaks it, and the smallest fix. No findings: state "No findings" explicitly.
