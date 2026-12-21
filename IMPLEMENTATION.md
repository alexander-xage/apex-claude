# ApexCode Backend Implementation

This document tracks the Go backend architecture and implementation status of **ApexCode** (`app/`), the custom
cross-platform Go + CEF C-API desktop shell for Apex (zero Electron, zero Wails). It is kept up to date alongside the
repository `README.md` and Apex ledger.

> **Design Principle — Stateless, Ledger-Scoped Sessions:** ApexCode prioritizes **session management** (spawning,
> scoping, archiving, resetting, and reaping short-lived sessions) over durable chat-history management. Durable state
> lives in `.apex/` (ledger, handoffs, `LIVE.md`), not in long-running chat logs or `/compact` fragments. The current
> bounded transcript ring and optional `session/load` resume represent the intentional ceiling for local thread storage;
> harnesses own their own chat logs, and new sessions are not given access to prior chats.

---

## Architecture Overview

ApexCode embeds the Svelte 5 TUI frontend (`app/frontend/dist`) inside a custom Go + CEF C-API binary (`app/main.go`,
`app/cefhost_adapter.go`, `app/internal/cefhost/`, `app/cmd/cef-helper/main.c`) and exposes all 7 typed Go services over
an authenticated loopback HTTP/WebSocket RPC server (`app/internal/rpcserver/`):

| Service / Package | Path | Responsibility |
|---|---|---|
| Go + CEF C-API Host | `app/main.go`, `app/cefhost_adapter.go`, `app/internal/cefhost/`, `app/cmd/cef-helper/main.c` | Runtime `dlopen`/`LoadLibraryA` CEF 156 host (zero C++ wrapper), CEF Views multi-window shell, native `CefOverlayController` embedded Chromium panes, OS menus & folder picker, silent `APEXCODE_BACKGROUND=1` mode |
| Loopback RPC & Events | `app/internal/rpcserver/` | Loopback-only (`127.0.0.1:0`) 256-bit Bearer-authenticated `/rpc` reflection dispatcher and `/events` WebSocket broadcaster with DNS-rebinding and iframe guards |
| ACP Transport & Client | `app/internal/acp/` | JSON-RPC 2.0 over stdio, process lifecycle, session streaming, permissions, slash commands |
| Managed Harnesses & Auth | `app/internal/shell/harnesses.go` | User-approved harness installs, isolated multi-account profiles, official per-provider auth & probes |
| Session & Thread Runtime | `app/internal/shell/session.go`, `thread.go`, `events.go` | Thread creation, ACP supervision, auto-recovery, event fan-out, `/rename`, scratch threads |
| Model & Effort Split | `app/internal/shell/model_effort.go` | Splits combined model/effort strings into separate `model` and `effort` fields and ACP env vars |
| Workspaces | `app/internal/shell/workspaces.go` | Multi-root workspaces, git repo/branch discovery, `CloneWorkspace`, root-filesystem pruning |
| Window Management | `app/internal/shell/windows.go` | Main, secondary (`Cmd+Shift+T`), and detached thread windows (`Cmd+Shift+O`), focus & re-dock |
| State Persistence | `app/internal/shell/state.go`, `bounds.go` | JSON state store under OS user config dir (`workspaces.json`, `threads.json`, `ui_state.json`, transcripts, window bounds) |
| Apex Integration & MCP | `app/internal/shell/apex.go`, `mcp.go` | Live `.apex/` ledger/worker/skill inspection and local MCP broker for cross-thread agent messaging |
| Credential Vault & Dual MCP | `app/internal/vault/`, `app/internal/vaultmcp/`, `app/internal/shell/vault_service.go` | AES-256-GCM + OS Keychain 3-type vault (`secret`, `password`, `auth_code` TOTP), echo scrubbing, audit log, and togglable internal/external `apexcode-vault` MCP |
| Chromium Agentic Browser & MCP | `app/internal/browser/`, `app/internal/browsermcp/`, `app/internal/shell/browser_service.go` | Pure-Go browser control plane (`ChromiumCEFDriver` in-pane via CEF Views + in-process CDP, plus optional `ChromiumCDPDriver`/`GeckoBiDiDriver` fallbacks), 5-layer zero-leak Vault autofill, CAPTCHA handoff, DevTools, and 12-tool `apexcode-browser` MCP |

---

## Implemented Subsystems

### 1. Managed Harnesses & Official ACP Auth (`harnesses.go`)
ApexCode manages its own harness installs under `<stateDir>/harnesses/bin/<id>` (installed only after explicit user
confirmation) and isolates per-account profiles under `<stateDir>/harnesses/accounts/<id>/<accountId>`:

- **Antigravity (`agy`):** Binary adoption; signs in with official
  `agy acp --gemini-dir <accDir> --app-data-dir antigravity-cli --login` (using relative `--app-data-dir` under
  `--gemini-dir`), passes the same flags to `agy acp --stdio` (injecting `GEMINI_API_KEY` alongside
  `ANTIGRAVITY_API_KEY` for BYOK accounts), and probes `<accDir>/antigravity-cli/cache/acp-auth-state.json` (`methodId`).
- **Claude Code (`claude`):** Managed `@anthropic-ai/claude-agent-sdk` install paired with the embedded
  `claude_sdk_acp.mjs` ACP bridge (`CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1`, `APEXCODE_CLAUDE_ULTRACODE`, live SDK
  model discovery, live `configOptions` for `model`/`thought_level`/`mode`/`ultracode` via `session/set_config_option`
  and `session/set_model`, and SDK subagent streaming); isolates via `CLAUDE_CONFIG_DIR`, signs in with `claude auth
  login` (or `npx -y @anthropic-ai/claude-code auth login`), and probes `claude auth status` JSON (detecting macOS
  Keychain-backed OAuth logins) with `.credentials.json` fallback.
- **Codex (`codex`):** Managed `@agentclientprotocol/codex-acp` npm install; isolates via `CODEX_HOME`, signs in with
  `codex login` (or `npx -y @openai/codex login`), and probes `$CODEX_HOME/auth.json` plus `codex login status`.
- **Ambient API key & session env isolation (`acp/env.go`, `main.go`, `acp/client.go`, `acp/health.go`, `harnesses.go`, `claude_sdk_acp.mjs`):**
  ApexCode scrubs ambient provider API key environment variables (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`,
  `CLAUDE_API_KEY`, `OPENAI_API_KEY`, `CODEX_API_KEY`, `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_GENAI_API_KEY`,
  `ANTIGRAVITY_API_KEY`, `XAI_API_KEY`, `OPENROUTER_API_KEY`) on app startup and from every spawned ACP/health/auth
  subprocess, strips inherited parent-session vars (`CLAUDECODE`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_CODE_ENTRYPOINT`,
  `CLAUDE_CODE_MESSAGING_TOKEN`, `CLAUDE_AGENT_SDK_VERSION`, `CLAUDE_CODE_SSE_PORT`), sets honest
  `CLAUDE_CODE_ENTRYPOINT=apexcode` for Claude launches, runs `claude auth logout` before deleting removed Claude
  accounts, and preserves explicit in-app BYOK keys (`APEXCODE_EXPLICIT_API_KEY=1`) when configured.

### 2. Model Repository, Discovery, ACP Config & Prompt Files (`models_repo.go`, `model_effort.go`, `session_config.go`, `prompt_files.go`)
- **Model Repository (`<stateDir>/models.json`):** Self-describing versioned catalog storing per-account
  (`harnessId:accountId` across `agy`, `claude`, `codex`) **strictly** live-reported ACP models (`source: "acp"`) and
  explicit user-registered custom models (`"custom"`) — no curated or seeded models. `HarnessManager.StartModelDiscovery`
  runs automatic timed background discovery on startup and every `$APEXCODE_MODEL_DISCOVERY_INTERVAL` (default `15m`,
  `0` disables), probing live ACP `initialize` + `session/new` (`availableModels` merged with `configOptions`
  model/thought_level values, closing the probe session via `session/close` when supported) for each signed-in account.
  Custom scanning rules (`scanACPModels`, `isEffortOnly`, `stripEffortLabel`) filter out standalone effort levels and
  fold effort-level variants (e.g. `gemini-helium-high`, `Gemini 4 Neon (Medium)`) into one base model entry with its
  discovered `efforts: []string` list, track ACP drift automatically, and emit `models:changed`. Designed so
  `/apex-init` can later consume it for `tiers.md` while accepting ACP drift.
- **Live ACP Config, Slash Commands, Ultracode, Antigravity `/swarm` & `@file` Attachments (`session_config.go`, `agy_swarm.go`, `prompt_files.go`, `SwarmPane.svelte`):**
  Applies requested model/effort/ultracode via ACP `session/set_config_option` (with `session/set_model` fallback) on
  session start while keeping auto-approve bypass mode (`session/set_mode`) in sync; exposes live
  `SetMode`/`SetModel`/`SetConfigOption`/`SetUltracode` controls, `/mode`/`/model`/`/effort`/`/ultracode`/`/swarm` and
  `available_commands_update` forwarding; reads and watches native Google Antigravity `/swarm` state under
  `<appData>/brain/<sessionId>/.system_generated/swarm/` (`swarm.json`, `members.json`, `plan.json`, `board.jsonl`,
  worker `transcript.jsonl`, and validated `Screenshot:` files) via `GetAgySwarm`/`ListAgySwarms`/`GetAgySwarmMemberLog`,
  instant `agy` ACP tool-call watcher nudges (`NotifySwarmHint`), and `swarm:changed` to auto-open a per-thread
  `[SWARM]` in-TUI tab (`SwarmPane`: **Overview**, **Board**, **Members**, **Graph**) beside the owning thread tab and
  update the `ChatCanvas` live status row; tracks `usage_update` cost, permission-prompt diffs, and workspace-scoped
  `ListThreadFiles` / `SendPromptWithFiles` (`resource` / `resource_link` blocks with inline text fallback when
  `embeddedContext` is unsupported).
- **Per-ACP TUI Defaults & Themes (`UIPrefs`):** Persists theme (`dark-tui`, `midnight-black`, `high-contrast`,
  `tokyo-night`, `gruvbox-dark`, `nord`, `catppuccin-mocha`, `light-tui`, `solarized-light`), font size, UI scale, and
  per-harness default model, default effort, thought visibility, and tool-call auto-expand toggles in `ui_state.json`
  (`Settings → TUI`) and pre-populates Launcher selectors. `midnight-black` renders strictly monochrome black-and-white
  UI chrome with color confined to client-side syntax highlighting (`syntax.ts` / `HighlightedCode.svelte`).
- **Model & Effort Split:** `SplitModelAndEffort` and `NormalizeEffort` separate combined selectors (e.g.
  `claude-sonnet-4-6:high`, `Gemini 4 Neon (Medium)`, `o3-xhigh`) into distinct `model` and `effort` fields on
  `CreateThreadRequest` and `ThreadInfo`. `ApplyModelAndEffort` injects both generic (`APEXCODE_MODEL`, `APEXCODE_EFFORT`)
  and harness-specific environment variables without mutating unsupported ACP CLI flags.

### 3. Workspaces, File Browser & Scratch Threads (`workspaces.go`, `files.go`, `session.go`, `main.go`)
- Supports native OS folder selection (`WorkspaceService.PickFolder`) and repository cloning
  (`WorkspaceService.CloneWorkspace`).
- Exposes `WorkspaceService.ListDirectory` and `WorkspaceService.ReadFilePreview` (`files.go`) powering the built-in
  **File Browser** tab (`FilesPane.svelte`) with directory navigation and bounded previews for text/code
  (syntax-highlighted), images, and PDFs, plus the built-in `open_file` MCP tool (`mcpbroker`, `mcp_app.go`,
  `ui:open-file` event) so running agents can open files or directories in a tab or side-by-side split.
- Supports workspaceless scratch threads (`CreateThreadRequest.Scratch`), provisioned in an isolated scratch directory.
- Prevents macOS `.app` bundle `os.Getwd() == "/"` from ever being seeded as a workspace and auto-prunes persisted
  filesystem-root entries on `AttachStore`.

### 4. Thread Identity, Persistence, Dismissal, and Lifespan (`session.go`, `thread.go`, `state_store.go`, `windows.go`)
- **Identity & metadata:** Stable monotonic thread IDs (`t1`, `t2`, ...) advance past `threads.json`, `transcripts/`,
  and `scratch/` directories on startup. `ThreadInfo`, `SessionSnapshot`, and `persistedThread` carry explicit
  `Scratch`, `TitleSource` (`default` | `auto` | `user`), `AccountID`, `RequestedModel`/`Model`, `Effort`,
  `Archived`/`ArchivedAt`, and `LastActiveAt`. Persisting `TitleSource` prevents ACP `session_info_update`
  notifications from overwriting user-renamed threads across restarts.
- **Persistence & hydration:** `AttachStore` restores both workspace and scratch threads with their transcripts,
  `lastSessionID`, account, model/effort, and archive state intact, and garbage-collects orphan scratch directories
  under `<stateDir>/scratch/`.
- **Dismissal vs. termination:** `ArchiveThread` / `UnarchiveThread` stops the ACP subprocess and dismisses a thread
  into the collapsible sidebar Archived drawer while preserving its transcript and scratch directory, freeing active
  roster capacity (`maxThreads = 32`) and workspace removal without tombstoning detached windows (`RedockArchived`).
  `CloseThread` permanently deletes the thread, its transcript, and its managed scratch directory.
- **Idle subprocess reaping:** `SessionManager.StartIdleReaper` / `ReapIdle` stops idle ACP subprocesses after
  `$APEXCODE_IDLE_TIMEOUT` (default `30m`, `0` to disable) while retaining scrollback and `lastSessionID` for seamless
  resume.

### 5. Encrypted Credential Vault & Dual MCP (`internal/vault/`, `internal/vaultmcp/`, `vault_service.go`, `VaultPane.svelte`)
- **Encrypted Store (`<stateDir>/vault.enc`):** Pure Go stdlib AES-256-GCM envelope (fresh random 12-byte nonce per write + AAD, atomic `0600`) with master key in macOS Keychain (`dev.apex.apexcode.vault.{active|canary}`), Windows DPAPI, or Linux `secret-tool`/`0600` fallback, plus a 500-entry `vault_audit.jsonl` audit log.
- **Three Credential Types:**
  - `secret`: API keys/tokens injected into subprocess shells (`vault_run`) or HTTP requests (`vault_http`) with single-pass left-to-right echo scrubbing (raw, URL/path-escaped, and Base64 variants) and cloud-metadata/SSRF/redirect blocking, plus opt-in `autoInjectShell` workspace env injection.
  - `password`: website login credentials bound to normalized allowed `domains[]`; domain-checked blind browser fill by default (`allowAgentRead` defaults `false`, fails closed on mismatch or denied read).
  - `auth_code`: RFC 6238 TOTP (`SHA1`/`SHA256`/`SHA512`, `otpauth://totp/...` URI import); Base32 seed is encrypted and never returned to agents—`vault_get_auth_code` returns only the ephemeral current code and remaining seconds while `VaultPane` shows live ticking codes.
- **Togglable Internal + External `apexcode-vault` MCP:** Loopback-only (`127.0.0.1`) Streamable HTTP MCP server exposing `vault_list`, `vault_run`, `vault_http`, `vault_get_auth_code`, `vault_get_password`, and `vault_describe_for_domain` with constant-time Bearer auth and isolated internal per-thread tokens vs rotatable external client token (configured under **Settings → MCP** and **Settings → Vault**; persisted in `vault_mcp.json`).

### 6. Embedded Chromium Agentic Browser & Dual MCP (`internal/browser/`, `internal/browsermcp/`, `browser_service.go`, `BrowserPane.svelte`, `internal/cefhost/`)
- **Native In-Pane Chromium (`ChromiumCEFDriver`) + External Fallbacks:** Pure-Go control plane behind the 14-method `EngineDriver` seam + `EmbeddedController` (`SyncEmbeddedBounds`, `ToggleDevTools`), defaulting to **`ChromiumCEFDriver`** inside ApexCode's CEF 156 host (real native `CefBrowserView` mounted directly inside `BrowserPane` via `CefWindow::AddOverlayView(..., CEF_DOCKING_MODE_CUSTOM, 1)`, driven over in-process `SendDevToolsMessage` with zero open CDP TCP ports and isolated per-profile `CefRequestContext`s). Retains **`ChromiumCDPDriver`** (headless/external Chromium over CDP), optional **`GeckoBiDiDriver`**, and **`MockEngineDriver`** for fast `-race` tests.
- **5-Layer Zero-Leak Vault Autofill, C-Level Network Guard & Anti-CAPTCHA Handoff:** Dual-layer SSRF + RPC-port isolation blocking embedded web tabs from reaching the shell's loopback RPC port (`127.0.0.1:<rpcPort>`, `*.localhost`, non-canonical IPv4, IPv6 loopback/mapped/compat/zone IDs) at **both** C-level `CefResourceRequestHandler::on_before_resource_load` / `on_before_browse` AND CDP `Fetch.enable`; authoritative origin & `securityOrigin` verification (`Page.getFrameTree`, rejecting `CSP: sandbox`/opaque/cross-origin frames and non-loopback HTTP); `Store.ResolveLoginForAutofill` (`allowAgentRead == false`); closure-encapsulated V8 isolated world (`Page.createIsolatedWorld`, `grantUniveralAccess: false`) with private `WeakSet` taint tracking + non-configurable `.value` getter and wrapped `FormData` redaction; fail-closed pure-Go PNG bbox masking (`#111318`) on `CaptureScreenshot`/`browser_screenshot`; single-pass multi-encoding output scrubbing; popup blocking (`on_before_popup`); and automated CAPTCHA/Turnstile/WebAuthn detection transitioning tabs to `awaiting_human`.
- **Togglable Internal + External `apexcode-browser` MCP (`browser_mcp.json`, default external port `18791`):** 12 tools (`browser_open`, `browser_navigate`, `browser_snapshot`, `browser_click`, `browser_type`, `browser_scroll`, `browser_screenshot`, `browser_console`, `browser_network`, `browser_eval`, `browser_fill_login`, `browser_fill_auth_code`) with per-thread ACP session injection and live **Settings → MCP** controls (`auto`/`cef`/`chromium`/`gecko`, legacy `servo` auto-migrated to `auto`).
- **Native In-Pane Browser UI (`BrowserPane.svelte`):** Renders a native `.native-browser-slot` synchronized in DIP coordinates via `ResizeObserver` (`SyncEmbeddedBounds`), with synchronous zero-frame `visible: false` suppression whenever modals, popovers, dropdowns, context menus, sidebar peeks, or split drags are active; compact top chrome bar (Back/Forward/Reload, live URL/security lock, `Chromium` badge, Agent/Human toggle, 1-click blind Vault login/2FA popover & origin chips, 1-click native Chromium **DevTools**, and collapsible **Inspector** drawer for **DOM Refs** / **Network** / **Console** / on-demand redacted **Snapshot**); retains the Control Center fallback when using external Chromium/Gecko.

### 7. Packaging & Platform Support
- macOS builds target **Apple Silicon (`darwin/arm64`) only** (`Makefile`, `app/build/darwin/Taskfile.yml`,
  `.github/workflows/release-apexcode.yml`, `scripts/install.sh --with-app`).
- Ad-hoc code-signed `.app` bundle and `.dmg` produced via `make app-package-darwin`.

---

## Next on the Roadmap

- Full 30-minute soak (`APEXCODE_SOAK_DURATION=30m make app-soak`), live authenticated multi-turn `agy acp` GUI verification, and CI OS installer builds (`.github/workflows/release-apexcode.yml`).
