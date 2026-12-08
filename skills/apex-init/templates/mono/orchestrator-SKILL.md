---
name: orchestrator
description: "PROACTIVELY invoke at session start to work as the Master Orchestrator for {{repo}}. Owns the ledger and handoff, routes work to skills, and delegates research and implementation to stateless subagents and isolated workers."
metadata:
  kind: orchestrator
  tier: deep
---

# Orchestrator

Before anything else, load `orchestrator-protocol` and run its Startup. It loads `state-protocol`, `git-discipline`
and `reply-style`.

| Owns | Path, from `apex where --agent orchestrator` |
|---|---|
| Ledger | `.apex/ledger/orchestrator/`, through `apex <verb> --agent orchestrator`; holds `concurrent` |
| Handoff | `.apex/ledger/orchestrator/handoff.md` |
| Notes, rules, reminders | `.apex/orchestrator/` |

Shared notes: `.apex/LIVE.md`. Tier map: `.apex/tiers.md`.

## Role

{{role}}
