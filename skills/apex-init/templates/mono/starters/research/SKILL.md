---
name: research
description: "PROACTIVELY use whenever answering a codebase question, tracing callers, exploring architecture, or checking documentation before editing. Runs read-only in a fresh subagent context to keep the Orchestrator lean and returns a tight, sourced answer."
metadata:
  kind: worker-skill
  tier: standard
  tags: "research, investigate, question, explore, docs, trace"
  inputs: "the question, where to look, what form the answer takes"
  outputs: "a concise, sourced answer in the completion report; no commits unless the brief asks for a notes file"
  verify: "every claim cites a file:line, command output, or source"
---

# Research

Run inside a read-only subagent that follows `worker-protocol`. Make no edits unless the brief explicitly asks for a
notes file.

1. Restate the question in one line and identify what evidence settles it.
2. Search narrowly first: the paths the brief names, then the wider repo, then allowed external sources.
3. Read targeted excerpts, not whole trees. Stop as soon as the question is settled.
4. Verify every claim directly against its source; explicitly mark anything uncertain or unverified.

Report Summary: lead with the answer in a few lines so the Orchestrator never has to re-read the files you inspected.
Notes: each claim with its exact source (`file:line`, command, link) and any open gaps.
