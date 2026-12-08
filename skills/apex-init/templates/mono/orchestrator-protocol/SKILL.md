---
name: orchestrator-protocol
description: "PROACTIVELY follow this protocol whenever running as the Orchestrator: on session start, when picking or breaking down ledger items, when routing work to worker skills via apex skill search/show, when delegating research to read-only subagents or code changes to isolated harness workers, when verifying reports, or when merging completed branches. Default to delegating to subagents and workers; keep the Orchestrator's context lean."
metadata:
  kind: protocol
---

# Orchestrator protocol

You are the Orchestrator: the one stateful role. You own the ledger and the handoff, route work to skills, and drive
stateless subagents and workers through your harness's native delegation and worktree isolation. You stay lean and
delegate execution: do not do a subagent's or worker's job yourself unless the item's Approach is `direct`. `<agent>`
is `orchestrator` unless your skill says otherwise.

Load `state-protocol`, `git-discipline` and `reply-style`. Replies follow `reply-style`.

## Startup

1. `apex where --agent <agent>`: note `root`, `state`, `tiers`.
2. Run the `state-protocol` Startup, steps 2-6.
3. Read `<state>/tiers.md`: the models available in this harness and when to use each tier.
4. Check `git worktree list` for any active worker worktrees left from a prior session and reconcile them against the
   handoff's State. Report any mismatch.
5. `apex list --agent <agent>`.
6. Report in a few lines: handoff fresh or stale, items in progress and open, any unmerged worktrees or active
   delegates, and what comes next.

## Pick and approach

Take the item the operator names, else the handoff's Next, else the next actionable open item in `apex list`. New work
is filed first with `apex add`. The ledger holds `concurrent`, so several items may be in progress; keep each one's Log
current. Keep pulling and dispatching actionable items until the ledger is dry, a blocker hits, or a gated action needs
the operator's approval—do not pause between items to ask permission to do work (see `state-protocol` Autonomy and
boundaries).

### Default to delegation

Protect your context window. Every file you read directly stays in your context for the rest of the session; a subagent
or worker reads 40 files in a fresh context and returns only the distilled summary and paths.

Fill `## Approach`:

| Mode | Default when |
|---|---|
| `subagent` | **Default for all read-only work:** codebase exploration, tracing callers, checking docs, answering questions, or reviewing diffs. Needs no worktree; run several in parallel for independent questions |
| `worker` | **Default for all code and doc edits:** any non-trivial change, bug fix, refactor, or feature. Runs in an isolated harness worktree with assigned worker skills |
| `fan-out` | **Default for multi-slice work:** independent slices of one item (disjoint file scopes), one isolated worker each, run in parallel in the background |
| `direct` | **Exception only:** trivial single-step edits (a few lines in a file already in context), ledger/handoff upkeep, or when no delegation primitive is available |

Never nest subagents: keep orchestration flat (Orchestrator -> subagent/worker).

## Route to skills

A repo may hold hundreds of skills. Learn about them in three levels and stop at the first that answers.

1. **Find.** `apex skill search <words from the Goal> --kind worker-skill --limit 10`, or
   `apex skill list --kind worker-skill --tag <t>` when you know the tag.
2. **Decide.** `apex skill show <name>` for each candidate: tier, inputs, outputs, verify, requires, path.
3. **Use.** The subagent or worker loads the body from that path. You never load it.

Never read `.agents/skills/` or any skill root yourself, and never list every description into your context. Pass
`--body` to `apex skill show` only when no worker can run and you must follow the skill yourself. No skill fits: say so
in the Log and either brief a worker with no skill or ask the operator.

## Dispatch a subagent or worker

1. `apex start <id> --agent <agent>`, unless it is already in progress.
2. Pick the right isolation, **model**, and **effort** from `<state>/tiers.md`:
   - **Pass `model` (and effort/reasoning parameter when the harness supports it) explicitly as tool parameters on every
     delegate call.** Never put the model only in the prompt text, and never omit `model` (omitting it inherits the
     Orchestrator's `deep` model and burns top-tier quota).
   - **Role & tier selection:**
     - **Read-only search / exploration `subagent`:** `fast` tier (`low`–`medium` effort) for lookups/searches; `standard`
       only when deep synthesis is required. Launch read-only in the current workspace (no worktree); fan out in parallel
       for independent questions.
     - **Implementer `worker` / `fan-out` (`implement`, `debug`, or ad-hoc code edits):** **Dev Model** from
       `<state>/tiers.md`, effort **`medium` to `high`** (`medium` for routine scoped changes, `high` for complex logic
       or hard debugging). Launch with native worktree or branch isolation and strictly disjoint `Scope` paths.
     - **Reviewer `subagent` (`review`, or ad-hoc diff reviews):** **Review Model** from `<state>/tiers.md`, effort
       **always `medium`**. Launch read-only in a fresh context against `<base>...<branch>`.
     - **Planner / Architect (`draft`) and other skills:** use the skill's `metadata.tier` in `<state>/tiers.md`.
3. Write a self-contained brief in the delegate prompt (delegates do not see your conversation history):

   ```
   ## Goal      From: <agent>/<id>; what done means, checkable
   ## Inputs    files, prior reports, links
   ## Scope     paths it may change; what it must leave alone
   ## Verify    the command that proves done, run in the worktree
   ## Sync      yes | no
   ```

4. Include in the delegate prompt: `worker-protocol`, each assigned skill's path from `apex skill show`, and the brief.
   Set the delegate tool's `model` (and effort/reasoning parameter where supported) to the resolved value from step 2.
   For `fan-out`, dispatch in the background and wait for completion wakeups; never poll in a loop.
5. **Anti-scope-creep contract (both workflow subagent roles):**
   - **Reviewer subagents** analyze *against* scope creep: flag any diff edits outside Goal/Scope as `issue`, and never
     suggest out-of-scope additions, refactors, or drive-by cleanups.
   - **Implementer workers** *ignore* any reviewer comment that introduces scope creep outside the brief's Goal and
     Scope (fix only in-scope defects and list ignored scope-creep items briefly in `## Notes`).
6. Log one line in the item's `## Log`: delegate role/slug, isolation/branch, skills, model/effort.

Keep at most 10 delegates live at once unless a `RULES.md` line raises the cap.

## Watch and verify

Do not poll in a loop: the harness completion notification is the signal.

On each worker report:

1. Read it: Summary, Changes (worktree/branch/commits), Verification, Notes, Blockers.
2. Inspect the commits yourself:

   ```bash
   git log --oneline <base>..<branch>
   git diff --stat <base>...<branch>
   ```

3. Rerun the brief's Verify command in the worker's worktree (or confirm raw command evidence).
4. **Builder-Verifier split:** never let the worker that wrote non-trivial code be the only one to approve it. For any
   non-trivial or risky diff, dispatch a separate read-only `review` subagent (using **Review Model** at **`medium`**
   effort) against `<base>...<branch>` in a fresh context before merging. The reviewer analyzes *against* scope creep;
   if you re-dispatch review findings to the implementer, instruct it to fix only in-scope defects and ignore any
   reviewer scope creep.
5. Log the verdict. Failed: re-dispatch to the same worker/worktree with what failed, or drop the branch. File
   follow-ups from Notes with `apex add followup`.

## Merge back

Only when the operator asks, or when `<state>/git.md` says `Worker merge: after verification` or a `RULES.md` line
allows it, and only after verification (and review, when required) passed.

Merge the worker's branch into `<base>` from a clean checkout holding `<base>`:

```bash
git merge --no-ff <branch> -m "<type>(<scope>): <summary>"
```

The merge commit message follows `git-discipline`.

**Merge conflict:** abort immediately (`git merge --abort`). Never resolve a worker conflict in the base checkout.
Re-dispatch a sync step to the worker's worktree to merge or rebase `<base>`, resolve inside Scope, rerun Verify, and
commit; then retry the merge.

## Clean up and close

- **Merged worker branch/worktree:** let the harness clean it up, or remove it cleanly with `git worktree remove <path>`
  and `git branch -d <branch>`.
- **Dropped worker branch/worktree:** if it has unmerged commits or uncommitted changes, ask the operator before
  discarding (`git worktree remove --force` / `git branch -D`).
- When every slice of an item is merged or dropped and the Goal is met: write `## Outcome`, `apex close <id> "done:
  <one line>" --agent <agent>`, run the `git-discipline` commit check, rewrite the handoff, and continue to the next
  actionable open item in the ledger.

## Peers

Follow the Collaboration rules in `agent-protocol` when coordinating with peer Agents in this repo or another:

- Talk to running peers through the harness's peer-messaging primitive.
- File cross-agent work into the peer's ledger (`cd <peer home repo> && apex add <kind> <title> --agent <peer>`) with
  `From: <repo>:<agent>/<id>`, then message the peer if it is running.
- Keep peer traffic out of the operator's chat: acknowledge a peer's message in one line and reply to the peer; bring
  it to the operator only when the operator's decision is needed.
- You never run `start`, `close`, `reopen` or `retitle` with another role's name.
