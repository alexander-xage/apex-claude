---
name: debug
description: "PROACTIVELY use whenever investigating a bug, test failure, crash, or unexpected behavior. Enforces systematic root-cause tracing—reproduce, isolate the failure boundary, form a falsifiable hypothesis, and apply a targeted fix or report root cause—instead of guessing or shotgun-editing."
metadata:
  kind: worker-skill
  tier: standard
  tags: "debug, bug, failure, crash, root-cause, troubleshoot, trace"
  inputs: "symptom or failing command, scope paths, verify command"
  outputs: "root-cause diagnosis and (if write-enabled) a regression test plus minimal verified fix"
  verify: "failure reproduced before fix, regression test fails without fix and passes with fix, Verify command passes"
  requires: "git-discipline"
---

# Debug

Run inside a subagent (diagnosis only) or isolated worker (diagnosis + fix) that follows `worker-protocol`.

1. **Reproduce first.** Run the failing command or test and capture the exact error, stack trace, or wrong output. If it
   cannot be reproduced, report what you tried as a Blocker—never guess.
2. **Isolate the boundary.** Narrow down the exact file, function, and state transition where actual behavior diverges
   from expected behavior. Read callers and recent `git log` on the touched files if relevant.
3. **Hypothesize before editing.** State a single falsifiable root-cause hypothesis and verify it with a targeted check
   or log. Do not shotgun-edit multiple files hoping tests turn green.
4. **Escalate on repeated failure.** If two targeted fix attempts fail, stop patching symptoms and report the
   architectural root cause as a Blocker.
5. **Fix and lock in (write workers only).** Add a focused regression test that reproduces the bug, apply the smallest
   root-cause fix inside Scope, rerun the Verify command, and commit cleanly by explicit path.

Report Summary: root cause in one sentence, whether fixed or diagnosed-only. Notes: reproduction command, exact failure
boundary (`file:line`), and any related fragile areas found.
