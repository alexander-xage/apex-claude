---
name: sign-off
description: "PROACTIVELY run when the operator says 'sign off' or invokes /sign-off. Ends a stateful Apex session cleanly: logs or closes in-progress ledger items, updates notes, audits session worktrees and background tasks, writes the handoff, commits state-directory changes, and reports unpushed commits."
metadata:
  kind: protocol
---

# Sign off

The operator's notice that the session ends. Run the seven steps in order, as the role this session was started as. Load
`state-protocol`; ledger, handoff, notes and paths come from it and from `apex where --agent <agent>`. Every stateful
`apex` call passes `--agent <agent>`.

## 1. In-progress items

Find them with `apex list --status in-progress --agent <agent>`. None: skip to step 2.

| Item state | Action |
|---|---|
| Goal met and reviewed | write `## Outcome`, `apex close <id> "done: <one line>" --agent <agent>`, run the `git-discipline` commit check |
| Not done | append one `## Log` line saying where it stopped and what comes next; leave it in progress |

## 2. Notes

Update the notes `state-protocol` defines with what this session learned that a future session needs: a state fact to
`<private>/LIVE.md`, a trap or a do or don't to a reminder skill there, a rule the operator decided to
`<private>/RULES.md`, a fact every role needs to `<state>/LIVE.md`, once. Remove notes the session proved wrong.

## 3. Worktree audit

Run `git worktree list` in `<root>`. Only `<root>` listed: skip to step 4.

For any worktree this session created:

| Worktree state | Action |
|---|---|
| Clean, branch merged into `<base>` (`git branch --merged <base>`) | remove with `git worktree remove <path>` and `git branch -d <branch>` |
| Unmerged commits or uncommitted changes | report path, branch, item and status; ask the operator whether to merge back, keep for next session, or discard. Never remove without that answer |

Worktrees that predate this session stay untouched. Every unmerged worktree kept goes into the handoff in step 4.

## 4. Handoff

Overwrite the handoff in the format `state-protocol` defines. Take `checkout`, `branch` and `head` from the checkout
worked in at this moment. State names the items from step 1, any uncommitted work outside the state directory, and each
unmerged worktree kept (path, branch, item, why it stays).

## 5. Clean up what the session started

Only what this session created or launched. Anything that predates the session stays.

| Kind | What counts | How |
|---|---|---|
| Scratch files | temp files and directories the session created | `rm` the paths |
| Servers | dev servers, watchers, background tasks the session started and that still run | stop the background task, or `kill <pid>` |

## 6. Commit the state directory

Commit the session's state-directory changes in `<root>` per `git-discipline`: on the operator's approval, or
automatically when `<state>/git.md` says so. The commit lands on whatever branch `<root>` has checked out and stages
only the state-directory paths this session changed, never the operator's other staged or unstaged work. Private
folders ignore themselves and are never staged.

## 7. Unpushed commits

For each checkout the session committed in, other than temporary worker worktrees:

```sh
git log --oneline HEAD --not --remotes   # unpushed commits
git rev-parse --abbrev-ref @{u}          # upstream name; fails when there is none
```

Report branch, upstream (or "no upstream") and the commits. Temporary worker branches are never pushed. Push only if
the operator says so, following `git-discipline`.
