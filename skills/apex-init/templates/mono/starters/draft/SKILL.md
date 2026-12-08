---
name: draft
description: "PROACTIVELY use before implementing a complex feature, refactor, or multi-file change to produce a concrete, file-scoped implementation draft. Maps requirements to exact files, interfaces, edge cases, parallelizable worker slices, and verification commands without modifying production code."
metadata:
  kind: worker-skill
  tier: deep
  tags: "draft, design, spec, architecture, breakdown, slice, tasks"
  inputs: "goal, constraints, relevant codebase paths"
  outputs: "a concrete, file-scoped implementation draft in the completion report (or brief-specified doc); no code edits"
  verify: "every referenced file, symbol, and command was checked against the current repo"
---

# Draft

Run inside a read-only subagent that follows `worker-protocol`. Change no production code (write a draft file only if
the brief explicitly gives a target path).

1. Read the relevant entry points, types, callers, and test patterns in the repo so the draft reflects the real
   codebase, not assumptions.
2. Clarify scope boundaries: what is in scope, what is explicitly out of scope, and any open questions or tradeoffs the
   operator must decide before coding starts.
3. Produce a concrete, step-by-step draft:
   - **Files & symbols:** exact paths to create or modify and the key interfaces/signatures.
   - **Slices (for parallel workers):** partition into disjoint file-scope slices whenever independent work exists,
     explicitly naming any ordering dependencies.
   - **Edge cases & risks:** failure modes, backwards-compatibility traps, and boundary conditions.
   - **Verification:** exact build, test, or check commands that prove each slice is done.
4. Keep the draft tight and actionable—no boilerplate prose.

Report Summary: the recommended approach in 2-3 lines plus any blocking tradeoffs. Notes: the full file-scoped draft
ready for the Orchestrator to dispatch to `implement` workers.
