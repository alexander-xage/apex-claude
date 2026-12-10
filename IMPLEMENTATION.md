# ApexCode Backend Implementation

This document tracks the Go backend architecture and implementation status of **ApexCode** (`app/`), the native Wails
v3 desktop shell for Apex. It is kept up to date alongside the repository `README.md` and Apex ledger.

---

## Architecture Overview

ApexCode embeds the Svelte 5 TUI frontend (`app/frontend/dist`) inside a native Go/Wails v3 binary (`app/main.go`,
`app/wailshost.go`) and exposes typed Go services over Wails bindings and events:

| Service / Package | Path | Responsibility |
|---|---|---|
| Host & Window Lifecycle | `app/main.go`, `app/wailshost.go` | Wails v3 app bootstrap, `MacTitleBarHidden` windows, zoom locking, native OS folder picker |
| ACP Transport & Client | `app/internal/acp/` | JSON-RPC 2.0 over stdio, process lifecycle, session streaming, permissions, slash commands |
| Managed Harnesses & Auth | `app/internal/shell/harnesses.go` | User-approved harness installs, isolated multi-account profiles, official per-provider auth & probes |
| Session & Thread Runtime | `app/internal/shell/session.go`, `thread.go`, `events.go` | Thread creation, ACP supervision, auto-recovery, event fan-out, `/rename`, scratch threads |
| Model & Effort Split | `app/internal/shell/model_effort.go` | Splits combined model/effort strings into separate `model` and `effort` fields and ACP env vars |
| Workspaces | `app/internal/shell/workspaces.go` | Multi-root workspaces, git repo/branch discovery, `CloneWorkspace`, root-filesystem pruning |
| Window Management | `app/internal/shell/windows.go` | Main, secondary (`Cmd+Shift+T`), and detached thread windows (`Cmd+Shift+O`), focus & re-dock |
| State Persistence | `app/internal/shell/state.go`, `bounds.go` | JSON state store under OS user config dir (`workspaces.json`, `threads.json`, `ui_state.json`, transcripts, window bounds) |
| Apex Integration & MCP | `app/internal/shell/apex.go`, `mcp.go` | Live `.apex/` ledger/worker/skill inspection and local MCP broker for cross-thread agent messaging |

---

## Implemented Subsystems

### 1. Managed Harnesses & Official ACP Auth (`harnesses.go`)
ApexCode manages its own harness installs under `<stateDir>/harnesses/bin/<id>` (installed only after explicit user
confirmation) and isolates per-account profiles under `<stateDir>/harnesses/accounts/<id>/<accountId>`:

- **Antigravity (`agy`):** Binary adoption; signs in with official
  `agy acp --gemini-dir <accDir> --app-data-dir <accDir>/antigravity-cli --login`, passes the same flags to
  `agy acp --stdio`, and probes `<accDir>/antigravity-cli/cache/acp-auth-state.json` (`methodId`).
- **Claude Code (`claude`):** Managed `@zed-industries/claude-agent-acp` npm install; isolates via `CLAUDE_CONFIG_DIR`,
  signs in with `claude auth login` (or `npx -y @anthropic-ai/claude-code auth login`), and probes `claude auth status`
  JSON (detecting macOS Keychain-backed OAuth logins) with `.credentials.json` fallback.
- **Codex (`codex`):** Managed `@zed-industries/codex-acp` npm install; isolates via `CODEX_HOME`, signs in with
  `codex login` (or `npx -y @openai/codex login`), and probes `$CODEX_HOME/auth.json` plus `codex login status`.

### 2. Model & Effort Separation (`model_effort.go`)
`SplitModelAndEffort` and `NormalizeEffort` separate combined selectors (e.g. `claude-sonnet-4-6:high`,
`Gemini 4 Neon (Medium)`, `o3-xhigh`) into distinct `model` and `effort` fields on `CreateThreadRequest` and
`ThreadInfo`. `ApplyModelAndEffort` injects both generic (`APEXCODE_MODEL`, `APEXCODE_EFFORT`) and harness-specific
environment variables without mutating unsupported ACP CLI flags.

### 3. Workspaces & Scratch Threads (`workspaces.go`, `session.go`, `main.go`)
- Supports native OS folder selection (`WorkspaceService.PickFolder`) and repository cloning
  (`WorkspaceService.CloneWorkspace`).
- Supports workspaceless scratch threads (`CreateThreadRequest.Scratch`), provisioned in an isolated scratch directory.
- Prevents macOS `.app` bundle `os.Getwd() == "/"` from ever being seeded as a workspace and auto-prunes persisted
  filesystem-root entries on `AttachStore`.

### 4. Packaging & Platform Support
- macOS builds target **Apple Silicon (`darwin/arm64`) only** (`Makefile`, `app/build/darwin/Taskfile.yml`,
  `.github/workflows/release-apexcode.yml`, `scripts/install.sh --with-app`).
- Ad-hoc code-signed `.app` bundle and `.dmg` produced via `make app-package-darwin`.

---

## Next on the Roadmap

### Next: Thread Identity, Persistence, Dismissal, and Lifespan
Design and implement a clean, durable thread lifecycle model across backend (`session.go`, `thread.go`, `state.go`) and
ACP sessions:

1. **Thread Identity:** Stable, globally unique thread IDs decoupled from transient UI pane IDs and ACP subprocess PIDs;
   clear separation between generated/self-named titles, user-edited titles (`/rename`), harness/account binding, and
   workspace vs. scratch origin.
2. **Persistence:** Reliable serialization and hydration of thread metadata, ACP session/conversation resume IDs,
   transcript history, model/effort selection, and workspace/scratch bindings across app restarts and crashes without
   stale or duplicate entries.
3. **Dismissal vs. Termination:** Distinguish dismissing/hiding a thread from a pane or tab, archiving/dismissing a
   finished thread from the active sidebar roster, and hard-closing/terminating a live ACP subprocess (with clean
   transcript retention or explicit deletion).
4. **Lifespan & Cleanup:** Explicit state machine (`starting` → `idle` / `running` / `waiting-permission` → `stopped` /
   `archived` / `deleted`), idle subprocess reaping, scratch directory retention/GC policy, and orphan/detached window
   reconciliation on startup and shutdown.
