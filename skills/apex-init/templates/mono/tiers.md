# Capability tiers

Read by the Orchestrator before it delegates to a subagent or worker. Roles and worker skills ask for a tier or workflow
role; this file maps each one to an available model and effort level in this harness. **Never omit `model` on a delegate
tool call** (omitting it inherits the Orchestrator's `deep` model and burns top-tier quota on routine work). `none`
means no model is configured for that tier (a role requiring it stops and reports).

> [!IMPORTANT]
> **PLAY WITH EFFORT SETTINGS.** Model choice alone is only half the lever—effort/reasoning level directly controls
> latency, token burn, and over-thinking. Do not leave every subagent on `high`/`max`.
>
> - **Reviewers always run on `medium` effort.** Higher effort makes reviewers nitpick and invent scope creep; `medium`
>   keeps reviews sharp, grounded, and fast.
> - **Implementers run on `medium` to `high` effort.** Use `medium` for routine, well-scoped edits and `high` for
>   complex logic, tricky concurrency, or hard debugging.
> - **Read-only search / exploration subagents run on `fast` at `low` or `medium` effort.**
> - Tune effort per repo and model family as you observe quality vs speed/cost.

## Workflow role models

| Role | Model | Effort | When to use |
|---|---|---|---|
| **Dev Model** (implementer) | {{dev model}} | `medium` to `high` | scoped implementation, bug fixes, refactors (`medium` routine, `high` complex) |
| **Review Model** (reviewer) | {{review model}} | `medium` (always) | independent read-only diff review; always `medium` effort |

## Capability tiers

| Tier | Model | Effort | When to use |
|---|---|---|---|
| `fast` | {{fast model}} | `low`–`medium` | quick searches, codebase lookups, mechanical edits, formatting |
| `standard` | {{standard model}} | `medium`–`high` | most implementation, research, and debugging work |
| `deep` | {{deep model}} | `medium`–`high` | architecture, complex planning/drafting, hard debugging, judging |
| `audit` | {{audit model}} | `medium` | independent second-opinion verification on high-risk diffs |
| `security` | {{security model or none}} | `medium`–`high` | dedicated security review |

## Usage notes

{{Harness-specific model notes discovered at init: aliases, effort/reasoning flags/parameters, rate-limit or cost guidance.}}
