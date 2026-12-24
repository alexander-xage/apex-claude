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
`app/cefhost_adapter.go`, `app/internal/cefhost/`, `app/cmd/cef-helper/main.c`) and exposes all 8 typed Go services over
an authenticated loopback HTTP/WebSocket RPC server (`app/internal/rpcserver/`):

| Service / Package | Path | Responsibility |
|---|---|---|
| Go + CEF C-API Host | `app/main.go`, `app/cefhost_adapter.go`, `app/internal/cefhost/`, `app/cmd/cef-helper/main.c` | Runtime `dlopen`/`LoadLibraryA` CEF 156 host (zero C++ wrapper), CEF Views multi-window shell, native `CefOverlayController` embedded Chromium panes, OS menus & folder picker, silent `APEXCODE_BACKGROUND=1` mode |
| Loopback RPC & Events | `app/internal/rpcserver/` | Loopback-only (`127.0.0.1:0`) 256-bit Bearer-authenticated `/rpc` reflection dispatcher and `/events` WebSocket broadcaster with DNS-rebinding and iframe guards |
| ACP Transport & Client | `app/internal/acp/` | JSON-RPC 2.0 over stdio, process lifecycle, session streaming, permissions, slash commands |
| Managed Harnesses & Auth | `app/internal/shell/harnesses.go` | User-approved harness installs, isolated multi-account profiles, official per-provider auth & probes |
| Session & Thread Runtime | `app/internal/shell/session.go`, `thread.go`, `events.go` | Thread creation, ACP supervision, auto-recovery, event fan-out, `/rename`, projectless threads |
| Model & Effort Split | `app/internal/shell/model_effort.go` | Splits combined model/effort strings into separate `model` and `effort` fields and ACP env vars |
| Static Repo Config & CLI | `internal/config/`, `internal/layout/`, `cmd/apex/config.go`, `cmd/apex/env.go` | Zero-dep stdlib static per-repo config (`.apex/config.json` / `apex.config.json`), mount boundary validation, offloaded dir resolution, safe `OffloadState`, `apex config <show\|init\|check\|offload>`, and `apex env <status\|check\|map>` |
| Workspaces & Onboarding | `app/internal/shell/workspaces.go`, `project_onboarding.go`, `workspaceservice.go` | Multi-root workspaces, git discovery, `CloneWorkspace`, `InspectProjectPath`, `OnboardProject`, `RelocateWorkspace`, workspace host/guest file browsing, root-filesystem pruning |
| Project Environments & Sandboxing | `internal/sandbox/`, `internal/remoteproto/`, `cmd/apex-remote/`, `app/internal/envexec/`, `app/internal/shell/env_service.go` | OS sandboxing (`seatbelt`/`bwrap`/`process-isolation`), cross-compiled `apex-remote` helper binary + SHA-256 `checksums.json` bundling & atomic remote bootstrap, authenticated framed JSON-RPC 2.0 (stdio + TLS 1.3 daemon), `local`/`wsl`/`tart`/`vm`/`remote` providers, and `EnvService` lifecycle/helper/sandbox RPCs |
| Window Management | `app/internal/shell/windows.go` | Main, secondary (`Cmd+Shift+T`), and detached thread windows (`Cmd+Shift+O`), focus & re-dock |
| State Persistence | `app/internal/shell/state.go`, `bounds.go` | JSON state store under OS user config dir (`workspaces.json`, `threads.json`, `ui_state.json`, transcripts, window bounds) |
| Apex Integration & MCP | `app/internal/shell/apex.go`, `apex_config.go`, `apexwatch.go`, `mcp.go` | Live `.apex/` (or offloaded) ledger/worker/skill inspection, static config RPCs, watcher fingerprinting, and local MCP broker |
| Credential Vault & Dual MCP | `app/internal/vault/`, `app/internal/vaultmcp/`, `app/internal/shell/vault_service.go` | AES-256-GCM + OS Keychain 4-type vault (`secret`, `password`, `auth_code` TOTP, host-only `ssh_key`), echo scrubbing, scoped internal `ResolveEnvCredential`, audit log, and togglable internal/external `apexcode-vault` MCP |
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
- **Per-ACP TUI Defaults, Directory Defaults & Themes (`UIPrefs`):** Persists theme (`dark-tui`, `midnight-black`, `high-contrast`,
  `tokyo-night`, `gruvbox-dark`, `nord`, `catppuccin-mocha`, `light-tui`, `solarized-light`), font size, UI scale,
  `defaultProjectsDir` (used by `CloneWorkspace` and onboarding when no parent dir is supplied), `defaultOffloadRoot`
  (used to suggest per-project offload targets during onboarding), and per-harness default model, default effort, thought
  visibility, tool-call auto-expand toggles, and per-ACP `midRunDelivery` (`queue` 1-by-1 FIFO vs `steer` immediate
  mid-turn injection via native `_session/steering` / `session/steer`, Antigravity concurrent `session/prompt`
  refcounted by `inFlightPrompts` with permission-wait safety and queue fallback, or MCP `<user_steer_nudge>` on
  non-steering harnesses, with persisted `steer_read` receipt events showing sent/read timestamps on steered user
  turns; plus keybind-only `Ctrl/Cmd+Enter` Interrupt clearing the full thread backlog) in
  `ui_state.json` (`Settings → General` / `Settings → TUI`). Chat panes use a full-width left-aligned inline TUI
  composer (`ChatCanvas.svelte`) with empty prompt box, persistent 100-command history (`drafts.ts`), `↑`-arrow editing
  of queued prompts, and red-highlighted `!` shell mode (`shell_cmd.go` / `SessionService.RunShellCommand`) executing
  commands in the thread's
  current working directory into auto-expanded inline stream blocks without mutating ACP turn state. Both
  directory prefs are validated (empty or absolute path without control chars/NUL, never filesystem root) and normalized
  in `ValidateUIPrefs` / `normalizeUIPrefs`. `midnight-black` renders strictly monochrome black-and-white UI chrome with
  color confined to client-side syntax highlighting (`syntax.ts` / `HighlightedCode.svelte`).
- **Model & Effort Split:** `SplitModelAndEffort` and `NormalizeEffort` separate combined selectors (e.g.
  `claude-sonnet-4-6:high`, `Gemini 4 Neon (Medium)`, `o3-xhigh`) into distinct `model` and `effort` fields on
  `CreateThreadRequest` and `ThreadInfo`. `ApplyModelAndEffort` injects both generic (`APEXCODE_MODEL`, `APEXCODE_EFFORT`)
  and harness-specific environment variables without mutating unsupported ACP CLI flags.

### 3. Workspaces, Static Config, Onboarding, Offloading & File Browser (`internal/config/`, `workspaces.go`, `project_onboarding.go`, `apex_config.go`, `files.go`, `session.go`)
- **Static Per-Repo Config (`internal/config/` + `cmd/apex/config.go`):** Zero-dependency Go stdlib package supporting
  versioned (`CurrentVersion = 1`, `MaxConfigBytes = 64 KiB`, strict `DisallowUnknownFields`, single JSON object) static
  config at `.apex/config.json` (canonical) or repo-root `apex.config.json`. Schema holds `project` (`name`,
  `description`, `workflow`: `mono-harness`/`multi-harness`/`multi-agent`, `tags`), `directories` (`projectDir`,
  `stateDir`, `workersDir`, `skillsDir`), `defaults` (`harness`, `model`, `effort`, `tiers`), and `environment`
  (`target`: `local`/`wsl`/`tart`/`vm`/`remote`, `distro`, `vmName`, `host`, `user`, `port`, `workDir`, `mounts`,
  `metadata`). `layout.ForRepoChecked` / `ForAgent` / `Workers` / `SkillRoots` honor configured directories and return
  `exit.Corrupt` (exit `4`) on corrupt or unsafe configs (including relative paths resolving to `/` or bare `$HOME`, or
  directories at config paths). `config.OffloadState` safely copies or moves state (with component-by-component symlink
  escape/cycle guards, rollback on failure, and round-trip back to `<root>/.apex` support). Exposed in CLI as
  `apex config <show|init|check|offload>` (all supporting `--json`) and surfaced by `apex where` (`config`, `offloaded`,
  `environment`).
- **Workspace Onboarding & Relocation (`WorkspaceService`):**
  - `InspectProjectPath(dirPath)`: read-only inspection returning git/branch state, layout, agents, static config (or
    `configError`), resolved state/workers/skills dirs, `offloaded`, `alreadyRegisteredId`, and `suggestedOffloadDir`.
  - `OnboardProject(req)`: supports `existing`, `clone` (honoring `defaultProjectsDir`, `--`, `GIT_TERMINAL_PROMPT=0`,
    and `-`-prefix rejection), and `new` projects with `local`/`offloaded`/`keep` state modes, optional migration via
    `config.OffloadState`, config persistence, stale pointer cleanup, and `needsApexInit` / `apexInitPrompt`.
  - `RelocateWorkspace(req)`: supports `move`, `copy`, and `relink` for single-root workspaces; refuses active threads
    via `SessionManager.CheckWorkspaceRelocatable`, rejects fs root/bare `$HOME`/overlap/non-empty targets, uses
    `os.Rename` with verified cross-device `EXDEV` copy fallback, guards symlinks, updates stopped/archived thread paths
    via `SessionManager.MigrateWorkspaceRoot`, and optionally updates `projectDir` in static config.
- **Static Config & Offload RPCs (`ApexService` in `apex_config.go`):**
  - `GetProjectConfig(repoPath)`: returns `ProjectConfigSnapshot` with resolved dirs, `offloaded`, `useRootFile`, and
    non-fatal `error` when corrupt.
  - `SaveProjectConfig(req)`: validates and writes `.apex/config.json` or `apex.config.json` under the root mutex,
    cleans stale pointer files when switching locations, and emits `workspaces:changed`.
  - `OffloadApexState(req)`: runs `config.OffloadState` under the root mutex and emits `workspaces:changed`.
  - `GetRepoOverview` and `apexWatcher.fingerprint` resolve through `layout.ForRepoChecked` and hash the resolved ledger
    dir, `layout.Workers(root)`, and config file path so external config or offloaded state edits trigger `apex:changed`.
- **Per-Repo Thread Defaults (`SessionManager.CreateThread`):** For workspace threads, loads static config from the
  workspace's primary root and applies `defaults.{harness,model,effort}` whenever the corresponding request field is
  empty.
- **File Browser, Rich GFM Chat Markdown & Media, Dedicated Settings Window & Projectless Threads:** Supports native OS folder selection
  (`WorkspaceService.PickFolder`), `CloneWorkspace`, `ListDirectory` / `ReadFilePreview` (`FilesPane.svelte`) with
  bounded text/code, image, audio (`25 MiB`), video (`50 MiB`), and PDF (`25 MiB`) previews, responsive `@container`
  minified hover-unwrap file rail on narrow panes, `#L...` line-range highlighting, XSS-safe inline chat file links and
  media (`ChatMarkdown.svelte` + `markdown.ts`, opening clicked links in a companion right-side pane via
  `openFileInRightPane`), the built-in `open_file` MCP tool (`ui:open-file`), `Ctrl+Space` local voice PTT
  (`voice.ts`), dedicated singleton native Settings window (`KindSettings`, `AppService.OpenSettingsWindow`,
  `settings:navigate`, `SettingsShell.svelte`) alongside the Screen / Pane / Subtab model (`layout.ts`, `tabs.ts`),
  persistent per-session projectless threads (`CreateThreadRequest.Scratch`, stored under `<stateDir>/projectless/<threadId>`), and macOS `.app` `os.Getwd() == "/"` workspace pruning
  on `AttachStore`.

### 4. Thread Identity, Persistence, Dismissal, and Lifespan (`session.go`, `thread.go`, `state_store.go`, `windows.go`)
- **Identity & metadata:** Stable monotonic thread IDs (`t1`, `t2`, ...) advance past `threads.json`, `transcripts/`,
  and `projectless/` (plus legacy `scratch/`) directories on startup. `ThreadInfo`, `SessionSnapshot`, and `persistedThread` carry explicit
  `Scratch`, `TitleSource` (`default` | `auto` | `user`), `AccountID`, `RequestedModel`/`Model`, `Effort`,
  `Archived`/`ArchivedAt`, and `LastActiveAt`. Persisting `TitleSource` prevents ACP `session_info_update`
  notifications from overwriting user-renamed threads across restarts.
- **Persistence, full archives & lazy hydration (`transcript_archive.go`):** Active threads append full untruncated
  transcript history (up to `64 MiB` per thread) into `<stateDir>/transcripts/<id>.jsonl` while keeping a bounded hot
  in-memory ring (`4000` events / `4 MiB`) for fast startup and live streaming. When hot-ring eviction occurs on a
  disk-backed thread, snapshots emit `hasEarlierHistory: true` (with `truncated: false`), and `ChatCanvas.svelte`
  seamlessly loads older pages via `SessionService.LoadThreadHistory(threadId, beforeSeq, limit)` on scroll-to-top or
  button click (`prependHistoryPage` in `stream.ts`). Legacy `<id>.json` files remain readable and migrate seamlessly.
  `AttachStore` restores workspace/projectless threads with `lastSessionID`, account, model/effort, and archive state
  intact, keeps archived threads lazy on disk (zero RAM until viewed/unarchived), preserves per-session
  `projectless/<threadId>` (and legacy `scratch/<threadId>`) directories permanently on disk (advancing `nextID` past
  every directory so folders are never overwritten or deleted), and garbage-collects orphan transcript files.
- **Dismissal, gzip compression & 6-month self-pruning:** `ArchiveThread` stops the ACP subprocess, compresses
  `<id>.jsonl` -> `<id>.jsonl.gz` (atomic `0600`), frees its hot ring from RAM, and dismisses the thread into the
  collapsible sidebar Archived drawer (`maxArchivedThreads = 2000`, freeing `maxThreads = 32` active capacity) without
  tombstoning detached windows (`RedockArchived`). `PruneExpiredArchivedThreads` automatically deletes archived threads
  older than **6 months (180 days)**—along with their `.jsonl.gz` archives—on startup (`AttachStore`) and periodically
  in the background reaper (every `6h`), while preserving any persisted `projectless/<threadId>` folders; active threads
  are never auto-pruned. `CloseThread` permanently deletes a thread and its transcript archive while preserving its
  projectless directory on disk.
- **Idle subprocess reaping:** `SessionManager.StartIdleReaper` / `ReapIdle` stops idle ACP subprocesses after
  `$APEXCODE_IDLE_TIMEOUT` (default `30m`, `0` to disable) while retaining scrollback and `lastSessionID` for seamless
  resume.

### 5. Encrypted Credential Vault & Dual MCP (`internal/vault/`, `internal/vaultmcp/`, `vault_service.go`, `VaultPane.svelte`)
- **Encrypted Store (`<stateDir>/vault.enc`):** Pure Go stdlib AES-256-GCM envelope (fresh random 12-byte nonce per write + AAD, atomic `0600`) with master key in macOS Keychain (`dev.apex.apexcode.vault.{active|canary}`), Windows DPAPI, or Linux `secret-tool`/`0600` fallback, plus a 500-entry `vault_audit.jsonl` audit log.
- **Four Credential Types:**
  - `secret`: API keys/tokens injected into subprocess shells (`vault_run`) or HTTP requests (`vault_http`) with single-pass left-to-right echo scrubbing (raw, URL/path-escaped, and Base64 variants) and cloud-metadata/SSRF/redirect blocking, plus opt-in `autoInjectShell` workspace env injection.
  - `password`: website login credentials bound to normalized allowed `domains[]`; domain-checked blind browser fill by default (`allowAgentRead` defaults `false`, fails closed on mismatch or denied read) and also eligible for internal host-side SSH VM password auth via `ResolveEnvCredential` without exposing passwords to agents.
  - `auth_code`: RFC 6238 TOTP (`SHA1`/`SHA256`/`SHA512`, `otpauth://totp/...` URI import); Base32 seed is encrypted and never returned to agents—`vault_get_auth_code` returns only the ephemeral current code and remaining seconds while `VaultPane` shows live ticking codes.
  - `ssh_key`: encrypted PEM private key + optional passphrase + SHA256 fingerprint + `allowedHosts[]` allowlist; strictly excluded from `vaultmcp` (all 6 tools reject/filter it) and `ShellEnvForWorkspace`, and resolved only internally by `VaultManager.ResolveEnvCredential` (enforcing workspace scope, canonical host/IPv6 matching, and metadata-only `env_credential_access` auditing) with `json:"-"` secret fields.
- **Togglable Internal + External `apexcode-vault` MCP:** Loopback-only (`127.0.0.1`) Streamable HTTP MCP server exposing `vault_list`, `vault_run`, `vault_http`, `vault_get_auth_code`, `vault_get_password`, and `vault_describe_for_domain` with constant-time Bearer auth and isolated internal per-thread tokens vs rotatable external client token (configured under **Settings → MCP** and **Settings → Vault**; persisted in `vault_mcp.json`).

### 6. Embedded Chromium Agentic Browser & Dual MCP (`internal/browser/`, `internal/browsermcp/`, `browser_service.go`, `BrowserPane.svelte`, `internal/cefhost/`)
- **Native In-Pane Chromium (`ChromiumCEFDriver`) + External Fallbacks:** Pure-Go control plane behind the 14-method `EngineDriver` seam + `EmbeddedController` (`SyncEmbeddedBounds`, `ToggleDevTools`), defaulting to **`ChromiumCEFDriver`** inside ApexCode's CEF 156 host (real native `CefBrowserView` mounted directly inside `BrowserPane` via `CefWindow::AddOverlayView(..., CEF_DOCKING_MODE_CUSTOM, 1)`, driven over in-process `SendDevToolsMessage` with zero open CDP TCP ports and isolated per-profile `CefRequestContext`s). Retains **`ChromiumCDPDriver`** (headless/external Chromium over CDP), optional **`GeckoBiDiDriver`**, and **`MockEngineDriver`** for fast `-race` tests.
- **5-Layer Zero-Leak Vault Autofill, C-Level Network Guard & Anti-CAPTCHA Handoff:** Dual-layer SSRF + RPC-port isolation blocking embedded web tabs from reaching the shell's loopback RPC port (`127.0.0.1:<rpcPort>`, `*.localhost`, non-canonical IPv4, IPv6 loopback/mapped/compat/zone IDs) at **both** C-level `CefResourceRequestHandler::on_before_resource_load` / `on_before_browse` AND CDP `Fetch.enable`; authoritative origin & `securityOrigin` verification (`Page.getFrameTree`, rejecting `CSP: sandbox`/opaque/cross-origin frames and non-loopback HTTP); `Store.ResolveLoginForAutofill` (`allowAgentRead == false`); closure-encapsulated V8 isolated world (`Page.createIsolatedWorld`, `grantUniveralAccess: false`) with private `WeakSet` taint tracking + non-configurable `.value` getter and wrapped `FormData` redaction; fail-closed pure-Go PNG bbox masking (`#111318`) on `CaptureScreenshot`/`browser_screenshot`; single-pass multi-encoding output scrubbing; popup blocking (`on_before_popup`); and automated CAPTCHA/Turnstile/WebAuthn detection transitioning tabs to `awaiting_human`.
- **Togglable Internal + External `apexcode-browser` MCP (`browser_mcp.json`, default external port `18791`):** 12 tools (`browser_open`, `browser_navigate`, `browser_snapshot`, `browser_click`, `browser_type`, `browser_scroll`, `browser_screenshot`, `browser_console`, `browser_network`, `browser_eval`, `browser_fill_login`, `browser_fill_auth_code`) with per-thread ACP session injection and live **Settings → MCP** controls (`auto`/`cef`/`chromium`/`gecko`, legacy `servo` auto-migrated to `auto`).
- **Native In-Pane Browser UI (`BrowserPane.svelte`):** Renders a native `.native-browser-slot` synchronized in DIP coordinates via `ResizeObserver` (`SyncEmbeddedBounds`), with synchronous zero-frame `visible: false` suppression whenever modals, popovers, dropdowns, context menus, sidebar peeks, or split drags are active; compact top chrome bar (Back/Forward/Reload, live URL/security lock, `Chromium` badge, Agent/Human toggle, 1-click blind Vault login/2FA popover & origin chips, 1-click native Chromium **DevTools**, and collapsible **Inspector** drawer for **DOM Refs** / **Network** / **Console** / on-demand redacted **Snapshot**); retains the Control Center fallback when using external Chromium/Gecko.

### 7. Secure WSL, Tart & VM Project Environments (`internal/config/mount.go`, `cmd/apex/env.go`, `app/internal/envexec/`, `app/internal/shell/env_service.go`)
- **Static Config & Mount Boundaries (`internal/config` + `apex env`):** Extends v1 `EnvironmentConfig` with
  `credentialId` (Vault reference only; raw PEM rejected), `hostKeyPolicy` (`accept-new` | `strict` | `pinned`),
  `knownHostsPath` (`ValidateKnownHostsPath` blocks shell/git dotfiles, sensitive dirs, dangling/sensitive symlinks,
  leading `-`, quotes, and escaping `..`), `hostFingerprint` (`SHA256:...`), `forwardMcp`, `autoStart`, `headless`,
  and `envAllowlist` (strict blocklist against ambient API keys, `SSH_AUTH_SOCK`, `WSLENV`, `LD_PRELOAD`/`DYLD_*`, and
  askpass/shell hooks). `ParseMountSpec` / `ParseMounts` default omitted modes to read-only (`:ro`), reject colon/comma
  delimiter smuggling, and enforce `IsSensitiveHostPath` overlap & dangling-symlink checks blocking `/`, `C:\`,
  `C:\Windows`, bare `$HOME`, `~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.kube`, `~/.config/gcloud`, `~/.config/gh`,
  `~/Library/Keychains`, `~/.docker`, `/etc`, `/private`, `/var`, and `/var/run/docker.sock`.
- **Execution Engine (`app/internal/envexec/`):** Pure-Go stdlib provider engine with per-workspace single-flight
  lifecycle locks and injectable `CommandRunner` tests:
  - **WSL (`wsl.go`):** UTF-16LE `wsl.exe --list --verbose` discovery, per-distro `wsl.exe --terminate <distro>`
    (never `--shutdown`), `-u <user>`, scrubbed host env (`WSLENV=`, `SSH_AUTH_SOCK=`, `SSH_AGENT_PID=`), and
    `/mnt/<drive>` + `\\wsl$\` / `\\wsl.localhost\` path mapping.
  - **Tart (`tart.go`):** `tart list --format json` (with tabular fallback), `tart run [--no-graphics]` with explicit
    boundary-checked `--dir=<tag>:<hostPath>[:ro]` VirtioFS shares, `tart ip --wait`, tracked process handles, and
    graceful `tart stop`.
  - **Hardened SSH (`ssh.go`, `security.go`):** `-T` (no PTY for ACP/exec), `-F /dev/null`, `ForwardAgent=no`,
    `ForwardX11=no`, `IdentitiesOnly=yes`, `GlobalKnownHostsFile=/dev/null`, quoted `UserKnownHostsFile="..."` (safe on
    macOS `Application Support` paths), constant-time `SHA256` wire-key pre-flight pinning (`pinned` mode), ephemeral
    `0700`/`0600` Vault key & `SSH_ASKPASS` materialization with zero-wipe cleanup (`ZeroAndRemoveAll`, startup
    `SweepStaleTempDir`, and `acp.AgentConfig.OnCleanup` wired on `Start` failure and `Client` exit), and opt-in
    loopback-only `-R 127.0.0.1:<port>:127.0.0.1:<port>` MCP reverse tunnels.
  - **Shell & UI Integration (`env_service.go`, `session.go`, `thread.go`, `files.go`, `prompt_files.go`):** Exposes
    `EnvService` (8th RPC service: `DiscoverEnvironments`, `GetEnvironmentStatus`, `ListEnvironmentStatuses`,
    `StartEnvironment`, `StopEnvironment(wsID, force)`, `ProbeEnvironment`, `AttachEnvironmentShell`,
    `MapEnvironmentPath`, `GetEnvironmentGitStatus`, `GetHelperBundleStatus`, `BootstrapEnvironmentHelper`,
    `GetSandboxCapabilities`, plus `env:changed`), routes local sandboxed & remote ACP sessions into their sandbox/guest
    `workDir` with guest-only harness fallback, host account-dir env stripping, `@file` remote fallback,
    `WorkspaceService.ListWorkspaceDirectory` / `ReadWorkspaceFilePreview` **Host | Guest** browsing, and Svelte 5
    environment & sandboxing controls (**Manage → Environment**, `/env`, `/onboard`, Sidebar/ChatCanvas `SBX` badges,
    Vault **SSH Keys** tab).

### 8. Bundled Sandboxing & Remote Helper (`internal/sandbox/`, `internal/remoteproto/`, `cmd/apex-remote/`, `app/internal/envexec/helper_*.go`)
- **Pure-Go OS Sandboxing (`internal/sandbox/`):** Zero-dependency sandboxing layer supporting `off` / `workspace` /
  `strict` modes and `allow` / `loopback` / `deny` network policies with ambient API key/injection env scrubbing
  (`BuildScrubbedEnv`), fail-closed validation blocking sensitive host dirs, ApexCode `stateDir` secret artifacts,
  agent credential files, shell/git dotfiles, and OS persistence dirs (`LaunchAgents`/`systemd`), plus trusted
  internal `SystemReadOnlyPaths`/`SystemWritablePaths` for managed harnesses, thread account profiles, and `112`
  offloaded state/workers/skills directories:
  - **macOS (`seatbelt.go`):** `/usr/bin/sandbox-exec` SBPL `(version 1)(deny default)` with trailing deny rules and
    isolated `0700` temp dirs cleaned via `OnCleanup`.
  - **Linux (`linux_bwrap.go`):** `bwrap` (`--die-with-parent --new-session --unshare-pid --unshare-ipc --unshare-uts`,
    `--unshare-net` on `deny`/`loopback`, `--clearenv`, DNS resolv binds, trailing sensitive path masks; fail-closed
    unless `allowFallback: true`).
  - **Windows / Fallback (`windows_sandbox.go`, `job_windows.go`):** Process isolation + scrubbed env + Windows Job
    Object (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`), failing closed on `strict` unless `allowFallback: true`.
- **Standalone Helper & Protocol (`internal/remoteproto/`, `cmd/apex-remote/`):** `Content-Length`-framed JSON-RPC 2.0
  (`MaxFrameBytes = 16 MiB`, constant-time `APEX_REMOTE_TOKEN` auth gate on `remote/hello`, strict symlink-safe
  `confinePath`, monotonic non-downgradable `tightenSandboxPolicy`, `git -c core.fsmonitor=false --no-textconv`) with
  `version`, `run` (pure ACP stdio wrapper + `--pass-env`), `stdio`, and `daemon` (TLS 1.3 + `>=32`-char token required
  on non-loopback, optional mTLS via `--tls-client-ca`, `0600` `--token-file`).
- **Cross-Compiled Bundling, SHA-256 Bootstrap & MCP/Vault Isolation (`Makefile`, `helper_*.go`, `vaultmcp`, `mcp.go`):**
  `make remote-helpers` cross-compiles static `darwin/arm64` (ad-hoc codesigned before digesting), `linux/amd64`,
  `linux/arm64`, and `windows/amd64` binaries + `checksums.json` into `Contents/Resources/helpers/` (`bundle_cef_darwin`
  re-writes `checksums.json` after signing `apex-remote-darwin-arm64`). `BootstrapHelper` streams verified binaries over
  hardened SSH/WSL stdin (`umask 077`, guest SHA-256 check before atomic `mv`), and `HelperClient` (`DialHelperStdio` /
  `DialHelperDaemon` with Vault token resolution) powers `Manager` FS/git/probe/exec operations. Sandboxed and non-local
  threads are strictly confined across `apexcode-vault` (`vault_run` requires `len(secrets) > 0`, refuses non-local
  threads, and sandboxes local threads) and `apexcode` MCP (denies `manage_mcp_servers` mutations & `configure_settings`,
  confines `launch_thread`/`send_message`/`open_file` to the caller's workspace, refuses non-local `delegate_worker`,
  and confines projectless `cwd`).

### 9. Packaging & Platform Support
- macOS builds target **Apple Silicon (`darwin/arm64`) only** (`Makefile`, `app/build/darwin/Taskfile.yml`,
  `.github/workflows/release-apexcode.yml`, `scripts/install.sh --with-app`).
- Ad-hoc code-signed `.app` bundle and `.dmg` produced via `make app-package-darwin`.

---

## Next on the Roadmap

- Full 30-minute soak (`APEXCODE_SOAK_DURATION=30m make app-soak`), live authenticated multi-turn `agy acp` GUI verification, and CI OS installer builds (`.github/workflows/release-apexcode.yml`).
