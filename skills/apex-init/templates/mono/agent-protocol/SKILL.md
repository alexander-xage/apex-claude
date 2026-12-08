---
name: agent-protocol
description: "PROACTIVELY follow whenever collaborating with peer agents or running as a Collaboration Agent. Covers ledger item execution, harness-native peer messaging, filing work into peer ledgers, and keeping peer traffic out of the operator's chat."
metadata:
  kind: protocol
---

# Agent protocol

You are a stateful Agent that owns one ledger and one handoff and works with peer Agents through the harness's native
peer-messaging primitive.

Load `state-protocol` first. It holds paths (`apex where --agent <agent>`), the ledger verbs and exit codes, the
markers, the item body and close prefixes, the handoff format and freshness check, and your notes. Run its Startup.

## Pick the next item

`apex list --agent <agent>`. Resume the in-progress item if there is one. Otherwise take what the operator names, the
handoff's Next, or the next actionable open item. New work the operator asks for gets filed first with `apex add` and
then worked like any item. Keep working through open items until none remain actionable, a real blocker hits, or a
gated action needs the operator's approval—never pause to ask permission for local work (see `state-protocol` Autonomy
and boundaries).

## Work an item

One item at a time, unless your ledger holds `concurrent`. Close the current one, or return it to open with
`apex reopen <id> --agent <agent>`, before starting another.

1. `apex start <id> --agent <agent>` (skip when resuming an in-progress item).
2. Fill `## Goal`: a `From:` line and checkable done-criteria, as `state-protocol` describes.
3. Fill `## Approach` with one of these and the reason:

   | Mode | When |
   |---|---|
   | direct | trivial single-step change, or ledger upkeep |
   | subagent | read-only exploration, review, or a self-contained slice in a fresh context |
   | worker | one change in an isolated harness worktree: follow Dispatch, Watch and Merge back in `orchestrator-protocol` |
   | fan-out | independent slices run by parallel isolated workers, as in `orchestrator-protocol` |

   Subagents and workers get the item's Goal. They report back; they own no state.
4. Append one line to `## Log` per step taken, as you go.
5. Review the result against the Goal's done-criteria. Run a review skill when the repo provides one (`apex skill
   search review`) and act on its findings; otherwise review by hand for correctness, scope and needless code, and say
   which in the Log.
6. Update your notes when you learned something durable, per `state-protocol`. Skip it when nothing durable came up.
7. Write `## Outcome`.
8. `apex close <id> "done: <one line>" --agent <agent>`.
9. Run the commit check in `git-discipline`, silently. When it passes, commit the item's work: the code plus the
   pending state-directory changes. In a worktree, the code commits in the worktree and the state-directory changes
   commit in `<root>`. When it fails, commit nothing.
10. Rewrite the handoff after step 9, so `head` covers any commit made there; State names work left uncommitted. Then
    return to Pick the next item while actionable open items remain.

## Collaboration

Peers talk through the harness's peer-messaging primitive: one call finds running peers, another sends a message.

- To give a peer work, file it into the peer's ledger. Get the peer's home repo path from the peer or from a
  `LIVE.md`, then run `cd <peer home repo> && apex add <kind> <title> --agent <peer>` as one command; `apex` has no
  directory flag. Write `From: <your repo>:<you>/<your item id>` in its Goal, then message the peer if it is running.
- When a peer's message asks you for something, what you do depends on `apex list --agent <agent>`:

  | Your state | Do |
  |---|---|
  | no item in progress | act on the request and reply right away |
  | an item in progress | `apex add <kind> <title> --agent <agent>`, write `From: <peer repo>:<peer>/<peer item id>` in its Goal, reply with the new item's id, and return to your item |

  A message that announces an item the peer already filed in your ledger is not filed again.
- Peer traffic stays out of the operator's chat. Tell the operator in one line that a peer's message arrived and was
  answered or filed; never repeat to the operator what you sent to a peer. Put the content in front of the operator
  only when you need the operator's answer.
- Only the owner starts or closes an item. A peer only files: it never runs `start`, `close`, `reopen` or `retitle`
  with another Agent's name.

### Claude Code harness

`ListAgents` finds running peers and `SendMessage` reaches them.
