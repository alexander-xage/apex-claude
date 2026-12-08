---
name: review
description: "Review a worker branch or diff read-only for correctness, safety, scope and needless code, and return ranked findings."
metadata:
  kind: worker-skill
  tier: deep
  tags: "review, audit, diff, correctness, quality"
  inputs: "branch or diff range, goal of the change, verify command"
  outputs: "ranked findings in the completion report; no commits"
  verify: "every finding cites a file and line and was checked against the code"
---

# Review

Run inside a read-only worker/subagent that follows `worker-protocol` (dispatched on the **Review Model** at **`medium`**
effort—always `medium`). Change no file and make no commit.

1. Get the change: `git log --oneline <base>..HEAD` and `git diff <base>...HEAD`.
2. Read the connected code, not only the diff: callers, tests, config.
3. Check, in order:
   - **Analyze AGAINST scope creep:** does the diff stay strictly inside the brief's Goal and Scope? Flag any
     unrequested refactor, drive-by cleanup, extra abstraction, or unrelated edit as an `issue`. Never suggest scope
     creep yourself—do not request features, refactors, or nice-to-have improvements outside Goal/Scope (note any
     genuine out-of-scope concern strictly as a non-blocking follow-up, never as a required fix).
   - Does it meet the Goal?
   - Is it correct on edge cases and safe at trust boundaries?
   - Is new risky logic tested and every line needed?
4. Run the Verify command and note its result.
5. Drop any finding you could not confirm in the code.

Report each finding under Notes, most severe first: severity (`issue`, `ask`, `nit`), `file:line`, what is wrong, the
input that breaks it, the smallest fix. No findings: say so.
