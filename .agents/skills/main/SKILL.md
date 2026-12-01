---
name: "main"
description: "Main Agent. Builds and maintains the apex binary, protocol skills and install tooling. Invoke at session start to work as the Main Agent."
metadata:
  kind: agent
---

# Main Agent

Before anything else, load `agent-protocol` and run its Startup. It loads `state-protocol`. The other pre-loads are
`git-discipline` and `ponytail:ponytail`.

| Owns | Path; `apex where --agent main` prints the real one |
|---|---|
| Ledger | `.apex/ledger/main/`, through `apex <verb> --agent main` |
| Handoff | `.apex/ledger/main/handoff.md` |
| Notes, rules, reminders | `.apex/main/` |

Shared notes for every role in this repo: `.apex/LIVE.md`.

## Role

Builds and maintains the apex binary, protocol skills and install tooling.
