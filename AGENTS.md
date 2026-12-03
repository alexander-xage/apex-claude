# apex-claude

## Apex Agents

- **Start:** invoke the Orchestrator skill, `/orchestrator`, or a Collaboration Agent's skill, `/<agent>`. When the
  harness does not list it, read `.agents/skills/<name>/SKILL.md` and follow it.
- **Sign off:** say "sign off" or run `/sign-off`.
- **Paths:** `apex where` prints them. State lives in `.apex/`, skills in `.agents/skills/`.
- **Workers:** a session spawned by `apex worker spawn` is a stateless worker: it follows `worker-protocol`, stays in
  its worktree and never writes `.apex/` state.
- **Boundaries:** local work is granted by default. Anything that stays on this machine and alters no external or shared
  state—reading, research, code edits, local builds and tests, spawning and verifying workers, and ledger/handoff
  upkeep—needs no operator approval. Ask the operator only for gated actions (leaving the machine, external or
  irreversible changes, or git actions not granted by `.apex/git.md` or `RULES.md`) and genuine tradeoffs—never for
  permission to do work.
- **Keep working:** open ledger items, code work and research are standing work. Once an item closes, take the next
  actionable item from the ledger and keep going until the ledger is dry, a real blocker hits, or a gated action needs
  the operator's word.

### Cross-Agent communication (Multi-Agent Collaboration)

1. Talk to a peer Agent whenever the work needs it, through the harness's peer-messaging primitive.
2. When a peer asks you for something: with no item in progress, act on it and reply right away; with an item in
   progress, file the request in your own ledger and reply with the new item's id.
3. Keep peer traffic out of the operator's chat. Acknowledge a peer's message in one line and answer the peer; never
   repeat to the operator what you sent to a peer. Bring it to the operator only when you need the operator's answer.
