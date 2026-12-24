# apex

A skill set and a small CLI for running coding agents on a repo, for any model and any coding harness. The `apex`
binary owns the deterministic part (ledger, workers, skill index); everything else is plain markdown skills that any
harness that reads skills can load.

Two workflows ship:

- **Orchestration-based Workflow** (default). One stateful Master Orchestrator keeps the ledger, plans nothing it
  cannot file as an item, and delegates work to stateless subagents and isolated workers. The Orchestrator is the only
  thing that holds state between sessions, defaulting to subagent/worker delegation and a Builder-Verifier split
  (independent read-only review before merge). Each repo picks one of two airtight per-repo modes via `/apex-init`:
  - **Mono-Harness Orchestration** (default). Single-harness repos relying on harness-native subagents, native worktree
    isolation, standard `git`, and harness-native peer messaging (`agent-protocol`). `/apex-init` installs airtight
    per-repo protocol skills and five starter skills (`implement`, `review`, `research`, `debug`, `draft`) into
    `.agents/skills/`. Never creates `.apex/workers/` (`apex worker` exits `2`).
  - **Multi-Harness Orchestration** (opt-in). Repos moving across harnesses with centralized `apex worker` tracking
    under `.apex/workers/` and `apex channel` for cross-session agent-to-agent messaging. `/apex-init` installs the
    multi-harness per-repo protocol skills and three starter skills (`implement`, `review`, `research`).
- **Multi-Agent Collaboration** (legacy). User-defined Agents, each with its own ledger, handoff and private notes,
  working one item at a time and messaging peers. It is kept for repos that already run it.

The contracts are [docs/design/orchestration.md](docs/design/orchestration.md) (Orchestration-based Workflow) and
[docs/design/agents.md](docs/design/agents.md) (shared state and legacy Multi-Agent Collaboration).

## ApexCode Desktop App

ApexCode (`app/`) is a native desktop shell (custom Go + CEF C-API host + Svelte 5 TUI frontend; zero Electron, zero
Wails) for running multiple coding agents side by side over the Agent Client Protocol (ACP):

- **Supported ACP harnesses & Model Repository:** Antigravity (`agy`), Claude Code (`@anthropic-ai/claude-agent-sdk`
  with embedded Claude ACP bridge, Ultracode toggle, and Agent Teams support), and Codex (`@agentclientprotocol/codex-acp`),
  managed under **Settings → Models** with user-approved installs, isolated multi-account profiles, per-account live ACP
  model discovery (`models.json` from `availableModels` and `configOptions` with drift tracking), and per-ACP TUI
  defaults (**Settings → TUI → Per-ACP Settings**).
- **Screen, pane & media UX:** Ghostty-style topbar **Screen** strip (`Cmd+1`–`9`), per-screen **Pane** splitting (`Cmd+D` /
  `Cmd+Shift+D`) where each Pane hosts a TUI thread and its child **subtabs** (Files, Browser, Swarm, Subagent, Diff,
  Ledger), a dedicated singleton native **Settings** window (`Cmd+,`, with arrow-key-navigable **General**, **TUI**
  Basic/Per-ACP, **Sidebars**, **Models**, **Vault**, **MCP**, **Shortcuts & /**), fluid collapsible sidebars with movable
  sections, 9 built-in themes (including **Midnight Black**
  monochrome UI with color reserved for syntax highlighting, plus Dark TUI, High Contrast, Tokyo Night, Gruvbox Dark,
  Nord, Catppuccin, Light TUI, and Solarized Light), client-side code syntax highlighting, native **chat file links &
  inline media** (clickable `file://` / path / `#L10-L20` links opening in a companion right-side pane, plus inline
  images, audio, video, and PDF previews), `Ctrl+Space` local `whisper.cpp` Push-to-Talk Voice Mode,
  built-in **File Browser** subtab (selectable from New Tab or `/files`, or opened by clicking chat links or via the
  built-in `open_file` MCP tool, with a responsive minified hover-unwrap file rail on narrow panes, line-range
  highlighting, and text/code, image, audio, video, and PDF previews), native Google Antigravity **`/swarm`**
  in-TUI tab (`SwarmPane` auto-opens alongside the thread tab whenever the `agy` ACP session detects a swarm, with
  **Overview**, **Board**, **Members** + worker transcript viewer, and **Graph** + replay backed by Antigravity's
  `.system_generated/swarm/` files and instant ACP tool-call nudge + `swarm:changed` watcher), `agy`-scoped
  `/swarm [task|board]` commands + live Swarm status row in `ChatCanvas`, encrypted **Credential Vault** under
  **Settings → Vault** (`VaultPane`, `/vault`) with 4
  credential types (`secret` env-var injection with echo scrubbing, domain-checked `password` logins, RFC 6238
  `auth_code` TOTP codes that never expose seeds, and host-only `ssh_key` PEM credentials strictly excluded from MCP)
  exposed over a togglable internal + optional external `apexcode-vault`
  Streamable HTTP MCP server (**Settings → MCP**), secure **WSL, Tart, and SSH VM project environments** (`/env`,
  **Manage → Environment**) with live distro/VM discovery, Vault-backed scoped SSH key & password transport (ephemeral
  `0600` zero-wiped keyfiles/askpass, `ForwardAgent=no`, `IdentitiesOnly=yes`, `accept-new`/`strict`/`pinned` SHA256
  host key verification), fail-closed `:ro`-default explicit mount boundaries, opt-in loopback-only MCP reverse tunnels,
  transparent guest ACP/git/`@file` routing, **Host | Guest** File Browser scope toggle, sidebar/chat status badges,
  Start/Stop/Probe/Attach lifecycle controls, and bundled **OS Sandboxing & Remote Helper (`apex-remote`)** (cross-compiled
  static `darwin/arm64`, `linux/amd64`, `linux/arm64`, `windows/amd64` helper binaries bundled with SHA-256 `checksums.json`,
  macOS Seatbelt SBPL / Linux `bwrap` / Windows process-isolation sandboxes with `workspace`/`strict` & `allow`/`loopback`/`deny`
  network policies, 1-click SHA-256-verified remote bootstrap, authenticated framed JSON-RPC 2.0 over SSH/WSL stdio or TLS 1.3
  daemon, and strict MCP/Vault sandbox isolation), built-in native in-pane Chromium **Agentic Browser** (`BrowserPane`,
  New Tab → **Browser** or `/browser [url]`, real native Chromium embedded directly inside split panes via CEF Views
  `CefOverlayController` + in-process CDP with zero open TCP ports + 1-click native Chromium **DevTools** + Agent/Human
  mode + CAPTCHA/SSO handoff + 1-click blind Vault login/2FA autofill + collapsible DOM Refs/Network/Console & on-demand
  redacted Snapshot drawer, backed by a pure-Go control plane with **`ChromiumCEFDriver`** plus optional external
  **Chromium CDP** and **Gecko BiDi** fallbacks, 5-layer zero-leak Vault defense, and togglable internal/external 12-tool
  `apexcode-browser` MCP under **Settings → MCP**), live Claude `/ultracode [on|off]` mid-session, `@file`
  prompt autocomplete with ACP embedded resource blocks, full-width left-aligned inline TUI chat composer with red-highlighted `!` shell mode (running in the project's current working directory), mid-turn steer read receipts, 100-command prompt history (`↑`/`↓` + `↑` to edit queued commands), and in-place `/mode`/`/model`/`/effort` picker
  plus agent-advertised slash commands, full GFM Markdown chat rendering (tables, task lists, ordered/nested lists, H1–H6, callout alerts, strikethrough, horizontal rules, rich inline media & file chips), diff-rendering permission prompts, session cost/context telemetry, right-click
  context menus, external & detached windows (`Cmd+Shift+T` / `Cmd+Shift+O`), launcher prompt box with per-account
  provider/model/effort selectors and `/onboard` guided project onboarding wizard (existing/clone/new repos with static
  per-repo config, local vs offloaded state, and workflow/environment defaults), configurable default project and offload
  directories (**Settings → General**), project/state offloading and workspace relocation (move/copy/relink with active
  thread safety), native folder picker + git clone workspaces, persistent per-session projectless threads (hosted under the global ApexCode store), and full
  thread lifecycle controls (stop, compressed 6-month self-pruning archive/restore with full append-only transcript history & on-demand scroll-back rendering, permanent delete, and idle subprocess reaping).
- **macOS (Apple Silicon `darwin/arm64` only):**
  ```sh
  make app-package-darwin           # builds app/bin/ApexCode.app and app/bin/ApexCode-darwin-arm64.dmg
  scripts/install.sh --with-app     # installs apex CLI + ApexCode.app on Apple Silicon
  ```
- **Documentation:** See [IMPLEMENTATION.md](IMPLEMENTATION.md) for backend architecture and roadmap, and
  [docs/apexcode.md](docs/apexcode.md) for desktop shell details.

## Install

Requires Go 1.26+ and `git`.

```sh
git clone git@github.com:FNGApex/apex-claude.git && cd apex-claude
make install                  # apex, plus the skills of the default workflow, into your harness
make install-orchestration    # the Orchestration-based Workflow
make install-multi-agent      # the Multi-Agent Collaboration (legacy) workflow
make install-custom           # choose the workflow and the harness interactively
make uninstall
```

On Windows, without `make` (PowerShell 5.1 or 7+): `pwsh scripts/install.ps1`. On Linux and macOS, without `make`:
`scripts/install.sh`. Key flags include `--workflow` (`orchestration|multi-agent|both`), `--harness`
(`agents|claude|codex|gemini|t3|custom`), `--skills-dir`, `--prefix`, `--config-dir`, `--with-output-style`,
`--with-claude-mods`, `--check-ponytail`, `--custom` / `--interactive`, `--yes`, `--check`, and `--bin`
(`-Workflow`, `-Harness`, etc. in PowerShell; pass `--help` / `-Help` for the full list).

**Harness presets** decide where skills and the reply style go:

| Preset | Installs skills into |
|---|---|
| `agents` | the shared `.agents/skills/` convention that most harnesses read |
| `claude` | the Claude Code config directory, with its extras (below) |
| `codex` | the Codex skills directory |
| `gemini` | the Gemini / Antigravity skills directory, `~/.gemini/config/skills` |
| `t3` | T3 Code, a multi-provider harness: one run installs into `agents`, `claude`, `codex` and `gemini` |
| `custom` | a directory you name |

The installer never overwrites or removes a skill folder it did not install; it marks its own. `apex` must be on the
`PATH` of the shell your harness runs commands in, since every skill calls a bare `apex`. Restart the harness after
installing. Upgrading an older install, or switching workflow or harness: see [MIGRATION.md](MIGRATION.md), Part 3.

### T3 Code harness

T3 Code routes each delegate to one of several providers and creates child worktrees itself. Two things tie it in:

- **Tier routing.** `.apex/tiers.md` maps each capability tier to a T3 Code provider and model id (the T3 Code
  harness lists them with `orchestrator_capabilities`), so `audit` can run on a different provider than `deep`.
- **Worktrees.** The Orchestrator delegates with the T3 Code harness's `isolation: "worktree"`, then registers the
  child's worktree or branch with `apex worker adopt`. From there `apex worker merge` and `apex worker prune` work as
  for a spawned worker.

### Claude Code extras

Optional, and only for Claude Code:

- `mods/`: Claude Code plugins installed as `<mod>@apex` from the local `apex` marketplace. `token-spend` adds
  `/spend` (token and dollar spend); `usage-footer` adds a footer with what is left of each limit.
- `output-styles/apex.md`: the `reply-style` skill as a Claude Code output style. Pick it with `/output-style Apex`.
- `ponytail`: an optional plugin for the `lean` lens of `/pr-review`. Without it the lens walks its own checklist.

Then adopt the protocol in a repo with one session that runs `/apex-init`. By default `/apex-init` sets up
Mono-Harness Orchestration, installs the airtight per-repo protocol skills into `.agents/skills/`, and scans available
harness models to populate `.apex/tiers.md` (pass "multi-harness" or "collaboration" to pick another mode). Re-running
`/apex-init` later detects template or `tiers.md` drift and refreshes drifted files cleanly. A repo that already holds
prompts, personas, task lists, harness memory or a paned Multi-Agent Collaboration setup is moved over by
[MIGRATION.md](MIGRATION.md).

## Repository layout

An adopted repo holds its state under `.apex/` and its skills under `.agents/skills/`:

```text
<repo>/
  AGENTS.md                     entry point for the harness: where Apex state and skills live
  .apex/
    config.json                 optional static per-repo config (or repo-root apex.config.json): dirs, defaults, env
    LIVE.md                     shared notes: facts true for everyone working in this repo
    git.md                      this repo's commit, push and PR conventions
    tiers.md                    capability tiers, Dev/Review role models, and effort settings
    ledger/orchestrator/        NNN.md items (never deleted), handoff.md, concurrent marker
    orchestrator/               private to the checkout: LIVE.md, RULES.md, reminder skills
    workers/                    Multi-Harness only (git-ignored): <id>.json manifests and <id>/ worktrees
  .agents/skills/
    orchestrator/SKILL.md       the Orchestrator's role card
    orchestrator-protocol/      per-repo airtight protocol skills (plus worker-protocol, sign-off,
                                git-discipline, and agent-protocol in Mono-Harness)
    <starter or domain>/        worker skills: implement, review, research (+ debug, draft in Mono-Harness)
```

### Legacy `.claude/` layout

Repos adopted before this layout keep everything under `.claude/` and keep working: the `apex` CLI finds either layout
(`apex where` prints which). [MIGRATION.md](MIGRATION.md) covers every move: an ad-hoc or foreign AI repo onto Apex
Orchestration, a legacy paned Multi-Agent Collaboration setup (coexist, consolidate, or move the layout only), and
machine installs.

```text
<repo>/.claude/
  skills/<agent>/SKILL.md       role card of a legacy Agent
  apex/<agent>/                 private to the checkout: LIVE.md, RULES.md, reminder skills
  ledger/<agent>/NNN.md         one ledger per Agent, with handoff.md
  LIVE.md, git.md, tiers.md     shared notes, git conventions, tier map
```

## The `apex` CLI

All verbs run in the repo and resolve state paths through `apex where`. Every ledger verb takes `--agent <name>`
(`--agent orchestrator` in the Orchestration-based Workflow, or a named Agent in Multi-Agent Collaboration).

### Ledger

| Verb | Does |
|---|---|
| `add <task\|followup> <title>` | files a new open item, prints its path |
| `list [--status s,s\|all] [--kind k]` | lists items; default status `in-progress,open` |
| `start <id>` | open to in-progress |
| `close <id> <reason>` | to closed |
| `reopen <id>` | in-progress or closed to open |
| `retitle <id> <title>` | replaces an item's title, any status |
| `where [--agent <a>] [--json]` | prints where the repo's Apex state lives; `--agent` narrows it to one Agent |

### Workers

Repo-scoped verbs for managing stateless temporary worker worktrees in **Multi-Harness** repos (all accept `--json`).
In Mono-Harness repos, `.apex/workers/` does not exist and `apex worker` exits `2`.

| Verb | Does |
|---|---|
| `worker spawn <slug> [--base b] [--skill a,b] [--item ref]` | allocates an id, creates branch `apex/<id>-<slug>`, worktree `.apex/workers/<id>/`, and `<id>.json` |
| `worker adopt <worktree-or-branch> [--slug s] [--base b] [--skill a,b] [--item ref]` | registers an external harness worktree or branch (e.g. T3 `isolation: "worktree"`) under `.apex/workers/<id>.json` |
| `worker list [--state s,s\|all]` | lists workers with live git status (`worktree`, `ahead`, `behind`, `dirty`) |
| `worker status <id>` | shows one worker's manifest and live git status |
| `worker merge <id> [--message m]` | `--no-ff` merges a worker's branch into `base` (exits `5` on conflict) |
| `worker remove <id> [--force] [--purge]` | removes an Apex-spawned worktree and branch, or untracks an adopted external worker (`--purge` deletes the external worktree and branch too); keeps `<id>.json` marked `removed` |
| `worker prune` | removes clean `merged` workers and prunes stale worktrees |

### Skills

Repo-scoped verbs for discovering and checking skills across repo, env, and user roots (all accept `--json`):

| Verb | Does |
|---|---|
| `skill list [--kind k] [--tag t] [--source s]` | lists discovered skills |
| `skill search <query...> [--kind k] [--tag t] [--limit n]` | ranks matching skills by name, tags, triggers, description, and domain |
| `skill show <name\|domain/name> [--body]` | prints one skill's metadata and path (`--body` appends the markdown body) |
| `skill check [<path-or-name>]` | validates skill frontmatter (`name`, `description`, `kind`, `tier`) |

### Channel

Cross-session agent-to-agent messaging over a local user-only bus (`~/.apex/channel`), used by Multi-Harness setups and
CLI agents (see [docs/channel.md](docs/channel.md)):

| Verb | Does |
|---|---|
| `channel join --name <n> [--pid p]` | registers a live member on the bus |
| `channel list [--json]` | lists live members (name, pid, start folder) |
| `channel send --from <a> --to <b\|all> [text]` | sends a message to one member or all (reads stdin if text is omitted) |
| `channel recv --name <n> [--wait]` | consumes pending messages as JSON (`--wait` blocks until one arrives) |
| `channel rename --name <old> --to <new>` | renames a live member and moves its pending messages |
| `channel leave --name <n>` | unregisters a member |
| `channel claude [args...]` | launches Claude Code wired into the `apex-channel` MCP server |

### Config

Repo-scoped verbs for managing optional static per-repo configuration (`.apex/config.json` or repo-root
`apex.config.json`), custom/offloaded `stateDir`, `workersDir`, and `skillsDir`, workflow/harness/model/effort defaults,
and target environment (`local`, `wsl`, `tart`, `vm`, `remote`). All verbs accept `--json`, and corrupt configs exit `4`.

| Verb | Does |
|---|---|
| `config show` | prints static config path (if any), resolved `state`/`workers`/`skills` dirs, `offloaded` flag, and configured metadata |
| `config init [--state-dir d] [--workers-dir d] [--skills-dir d] [--project-dir d] [--name n] [--workflow w] [--harness h] [--model m] [--effort e] [--env t] [--env-distro d] [--env-vm v] [--env-host h] [--env-user u] [--env-port p] [--env-workdir w] [--env-credential id] [--env-host-key-policy p] [--env-fingerprint fp] [--env-mount spec] [--env-auto-start] [--env-forward-mcp] [--root-file] [--force]` | writes `.apex/config.json` (or repo-root `apex.config.json` with `--root-file`) |
| `config check` | validates static per-repo config and all resolved directory paths |
| `config offload --state-dir d [--workers-dir d] [--copy-only] [--root-file]` | safely copies or moves Apex state (and optional workers) to a new directory and saves the config pointer |

### Environment

Repo-scoped verbs for inspecting, validating, and mapping paths for configured project environments (`local`, `wsl`,
`tart`, `vm`, `remote`). All verbs accept `--json`, and invalid or unsafe mount/host-key configs exit `4`.

| Verb | Does |
|---|---|
| `env status` | prints resolved environment config, sandbox policy & host sandbox capabilities, helper mode/path, mounts (`ro`/`rw`), credential/host-key settings, and host runtime availability (`wsl`, `tart`, `ssh`) |
| `env check` | validates environment identifiers, sandbox policy/paths, helper/daemon config, `knownHostsPath`, `envAllowlist`, and mount boundaries including symlink traversal checks |
| `env map <path> [--to-guest\|--to-host]` | maps a path between host and guest via explicit mounts, repo `workDir`, or WSL `/mnt/<drive>` rules |

### Standalone Remote & Sandboxing Helper (`apex-remote`)

Zero-dependency cross-compiled helper binary (`cmd/apex-remote`, built for `darwin/arm64`, `linux/amd64`, `linux/arm64`,
and `windows/amd64` with SHA-256 `checksums.json` via `make remote-helpers` and bundled inside ApexCode):

| Subcommand | Does |
|---|---|
| `apex-remote version [--json]` | prints helper version, protocol version, OS/arch, self SHA-256, and detected OS sandbox capabilities (`seatbelt`, `bwrap`, `process-isolation`) |
| `apex-remote run --root <dir> [--sandbox off\|workspace\|strict] [--network allow\|loopback\|deny] [--pass-env K] -- <cmd> [args...]` | executes a command or ACP harness inside the OS sandbox with pure stdio passthrough and scrubbed ambient keys |
| `apex-remote stdio --root <dir> [--sandbox ...] [--require-auth]` | serves authenticated `Content-Length`-framed JSON-RPC 2.0 (`remote/hello`, `exec`, `fs.*`, `git.*`, `acp.*`) over SSH/WSL/Tart stdio |
| `apex-remote daemon --listen <host:port> --root <dir> [--tls-cert p --tls-key p] [--tls-client-ca p] [--token-file p]` | serves authenticated JSON-RPC 2.0 over TCP (non-loopback fails closed without TLS 1.3 + `>=32`-char token; optional mTLS via `--tls-client-ca`) |

### Exit codes

| Code | Means |
|---|---|
| 0 | ok |
| 1 | not found |
| 2 | environment |
| 3 | illegal transition |
| 4 | corrupt state (ledger, worker manifest, or skill frontmatter) |
| 5 | merge conflict |
| 64 | usage |

## Skills

The `orchestration` installer places the global skills in your harness's user skills directory; `/apex-init` installs
the per-repo protocol skills (`orchestrator-protocol`, `worker-protocol`, `sign-off`, `git-discipline`, plus
`agent-protocol` in Mono-Harness) into `<repo>/.agents/skills/` so each repo stays airtight to its chosen mode.

| Skill | Scope | Use |
|---|---|---|
| `orchestrator-protocol` | per-repo | the Orchestrator's session: startup, the item loop, subagent/worker delegation, review |
| `worker-protocol` | per-repo | a worker's session: take one item, work it in its worktree, verify, report |
| `git-discipline` | per-repo | commit, push and PR rules, and the repo's conventions from `git.md` |
| `sign-off` | per-repo | ends a session: log, notes, handoff, cleanup, unpushed commits |
| `state-protocol` | global | the shared rules for `.apex/`: ledger, handoff, notes |
| `reply-style` | global | terse, answer-first replies, for any model |
| `apex-init` | global | adopts or refreshes Apex in a repo: Mono-Harness (default), Multi-Harness, Collaboration, model discovery, drift refresh, or migration |
| `pr-review` | global | `/pr-review <pr> [general\|lean\|security\|mega]`: reviews one pull request through a one-off workflow and serves the draft review before posting; `ponytail` is an alias for `lean` |
| `agent-protocol` | per-repo (Mono) / global (legacy) | peer messaging and Collaboration Agent protocol |

## Capability tiers and effort settings

Skills and workflows name a capability tier or workflow role, never a model. `.apex/tiers.md` (populated by
`/apex-init`'s model scanner) maps each one to a concrete model and effort/reasoning level. The Orchestrator always
passes `model` (and effort where supported) explicitly on delegate calls—never omitting `model`, which would silently
inherit its own `deep` model.

### Workflow role models

| Role | Effort | For |
|---|---|---|
| **Dev Model** (implementer) | `medium`–`high` | scoped implementation, bug fixes, refactors (`medium` routine, `high` complex) |
| **Review Model** (reviewer) | `medium` (always) | independent read-only diff review; `medium` keeps reviews sharp and avoids scope creep |

### Capability tiers

| Tier | Effort | For |
|---|---|---|
| `fast` | `low`–`medium` | cheap, mechanical work: search, lookups, formatting, small edits |
| `standard` | `medium`–`high` | everyday implementation, research, and debugging |
| `deep` | `medium`–`high` | hard reasoning: architecture, planning, judging, complex debugging |
| `audit` | `medium` | an independent second opinion on settled work |
| `security` | `medium`–`high` | security review; has no fallback, so it needs a model mapped |
