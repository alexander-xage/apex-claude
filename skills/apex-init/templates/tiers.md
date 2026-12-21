# Capability tiers

Read by the Orchestrator before it delegates. Roles and worker skills ask for a tier or workflow role; this file maps
each one to a model and effort level per harness. **Never omit `model` on a delegate tool call** (omitting it inherits
the Orchestrator's `deep` model). Keep only the harness columns this repo uses.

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

| Role | Effort | Claude Code | Antigravity | T3 Code | Codex | Other |
|---|---|---|---|---|---|---|
| **Dev Model** (implementer) | `medium`–`high` | `sonnet` | `Gemini Helium (High)` | `claudeAgent/claude-sonnet-5-5 (effort=medium..high)` | default | default |
| **Review Model** (reviewer) | `medium` (always) | `sonnet` | `Gemini Helium (Medium)` | `claudeAgent/claude-sonnet-5-5 (effort=medium)` | default | default |

## Capability tiers

| Tier | Effort | For | Claude Code | Antigravity | T3 Code | Codex | Other |
|---|---|---|---|---|---|---|---|
| `fast` | `low`–`medium` | search, lookups, mechanical edits | `haiku` | `Gemini Helium (Low)` | `claudeAgent/claude-haiku-5-5 (effort=low)` | default | default |
| `standard` | `medium`–`high` | most implementation and debugging | `sonnet` | `Gemini Helium (High)` | `claudeAgent/claude-sonnet-5-5 (effort=medium)` | default | default |
| `deep` | `medium`–`high` | design, hard debugging, judging | `opus` | `Gemini Neon (High)` | `claudeAgent/claude-opus-5-5 (effort=high)` | default | default |
| `audit` | `medium` | an independent second check | `fable` | `Gemini Carbon (Medium)` | `claudeAgent/claude-fable-5-2 (effort=medium)` | default | default |
| `security` | `medium`–`high` | security review | `mythos` | `Gemini Carbon (High)` | none | none | none |

Claude Code takes the alias as the delegate's model, so each tier follows the latest model of its family. Antigravity
(`agy`) delegates take explicit `Gemini Helium (...)` / `gemini-helium-*` (and `Gemini Neon` / `Gemini Carbon`) — never
use `Gemini Hydrogen` (`gemini-4-hydrogen`) or `flash`/`flash_lite` aliases. T3 Code cells
are `providerInstanceId/model (options)`; it also supports Codex and Gemini providers, so list the providers and
models `orchestrator_capabilities` reports and remap a tier or role model to any of them. `none` means no model fits
(`security` stays `none` on T3 Code until configured): a role that needs the tier stops and says so.
