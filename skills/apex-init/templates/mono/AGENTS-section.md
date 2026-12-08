## Apex Agents

- **Start:** invoke the Orchestrator skill, `/orchestrator`. When the harness does not list it, read
  `.agents/skills/orchestrator/SKILL.md` and follow it.
- **Sign off:** say "sign off" or run `/sign-off`.
- **Paths:** `apex where` prints them. State lives in `.apex/`, skills in `.agents/skills/`.
- **Workers & Subagents:** delegated subagents and isolated workers are stateless: they follow `worker-protocol`, stay
  in their assigned workspace or worktree, and never write `.apex/` state.
- **Boundaries:** local work is granted by default. Anything that stays on this machine and alters no external or shared
  state—reading, research, code edits, local builds and tests, delegating and verifying subagents and workers, and
  ledger/handoff upkeep—needs no operator approval. Ask the operator only for gated actions (leaving the machine,
  external or irreversible changes, or git actions not granted by `.apex/git.md` or `RULES.md`) and genuine
  tradeoffs—never for permission to do work.
- **Keep working:** open ledger items, code work and research are standing work. Once an item closes, take the next
  actionable item from the ledger and keep going until the ledger is dry, a real blocker hits, or a gated action needs
  the operator's word.

### Cross-Agent communication

1. Talk to a peer Agent whenever the work needs it, through the harness's peer-messaging primitive (see
   `agent-protocol`).
2. When a peer asks you for something: with no item in progress, act on it and reply right away; with an item in
   progress, file the request in your own ledger and reply with the new item's id.
3. Keep peer traffic out of the operator's chat. Acknowledge a peer's message in one line and answer the peer; never
   repeat to the operator what you sent to a peer. Bring it to the operator only when you need the operator's answer.
