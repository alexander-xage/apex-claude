# Capability tiers

Read by the Orchestrator before it delegates to a subagent or worker. Roles and worker skills ask for a tier; this
table maps each tier to an available model in this harness and explains when to use it. A cell left `default` runs on
the harness's default model; `none` means no model is configured for that tier (a role requiring it stops and reports).

| Tier | Model | When to use |
|---|---|---|
| `fast` | {{fast model or default}} | quick searches, lookups, mechanical edits, formatting |
| `standard` | {{standard model or default}} | most implementation, research, drafting, and debugging work |
| `deep` | {{deep model or default}} | architecture, complex debugging, thorough code review, judging |
| `audit` | {{audit model or default}} | independent second-opinion verification on high-risk diffs |
| `security` | {{security model or none}} | dedicated security review |

## Usage notes

{{Harness-specific model notes discovered at init: aliases, effort/reasoning flags, rate-limit or cost guidance.}}
