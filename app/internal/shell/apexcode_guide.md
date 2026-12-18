# ApexCode Agent Guide

This guide explains how **ApexCode** works, how its settings, windows, workspaces, and MCP servers are structured, and how an ACP agent running inside ApexCode can inspect or configure the app safely via the built-in `apexcode` MCP server.

---

## Overview

ApexCode is a native desktop shell (Wails v3 + Svelte 5 + Go) that hosts concurrent **ACP (Agent Client Protocol)** sessions across multiple harnesses (`agy` / Antigravity, `claude` / Claude Code, `codex` / Codex).

- Every ACP session receives an authenticated per-thread bearer token to the in-process `apexcode` HTTP MCP server.
- Sessions are stateless and ledger-scoped (`.apex/` holds ledgers, handoffs, and notes; ApexCode persists workspaces, thread metadata, transcripts, UI prefs, window geometry, and global MCP servers under `<stateDir>`).
- **Guardrail:** Models cannot self-prompt. `send_message` rejects self-targeted messages, and app-control tools never inject user prompts into the caller's own session.

---

## Architecture & State Files

ApexCode stores persistent app state under `<stateDir>` (`~/Library/Application Support/ApexCode` on macOS, `%AppData%\ApexCode` on Windows, `~/.config/ApexCode` on Linux, or `$APEXCODE_STATE_DIR`):

| File | Purpose |
|---|---|
| `workspaces.json` | Registered workspaces, root directories, pinned state, and `activeWorkspaceId`. |
| `ui_state.json` | Main window tabs/splits (`layout`), per-window popout layouts (`windowLayouts`), and `prefs` (theme, font size, UI scale, sidebars, per-ACP defaults). |
| `windows.json` | Saved main window bounds (`mainBounds`), per-screen detached bounds, and open secondary/detached windows restored on restart. |
| `threads.json` + `transcripts/` | Active/archived thread metadata and bounded event transcripts for `session/load` resume. |
| `mcp_servers.json` | Global MCP server definitions (`stdio`, `http`, `sse`) injected into every ACP session. |
| `models.json` | Discovered per-harness and per-account model catalogs and enabled toggles. |
| `APEXCODE_GUIDE.md` | This guide, auto-installed on startup for direct file reading. |

---

## Settings & Preferences

Inspect live settings with `get_app_state` and update any subset with `configure_settings` (changes validate, persist to `ui_state.json`, update native WebView zoom, and broadcast to all open windows):

| Setting | Valid values | Notes |
|---|---|---|
| `theme` | `dark-tui`, `midnight-black`, `high-contrast`, `tokyo-night`, `gruvbox-dark`, `nord`, `catppuccin-mocha`, `light-tui`, `solarized-light` | Applies across all windows. |
| `fontSize` | `11`–`18` (integer px) | Chat/editor monospace font size. |
| `uiScale` | `0.75`–`2.5` (float) | Native WebView zoom factor (e.g. `1.0` = 100%, `1.25` = 125%). |
| `showSystemLogs` | `true` / `false` | Show or hide internal system notices in chat scrollback. |
| `defaultHarness` | `agy`, `claude`, `codex` | Default ACP harness for new launcher tabs. |
| `leftSidebarCollapsed` | `true` / `false` | `false` = pinned open; `true` = auto-collapse hover-peek. |
| `rightSidebarCollapsed` | `true` / `false` | `false` = pinned open; `true` = auto-collapse hover-peek. |
| `sidebarPlacement` | `{ workspaces, threads, apex, windows }` → `"left"` \| `"right"` | Moves sidebar sections between left and right rails. |
| `acpPrefs` | Map of harnessId → `{ defaultModel, defaultEffort, showThoughts, autoExpandTools }` | Merged per harness; omitted harnesses stay unchanged. |

In the UI, Settings also has a command bar (`/` outside inputs) with autocomplete supporting `/tab`, `/theme`, `/scale`, `/font`, `/harness`, `/discover`, `/refresh`, `/install`, and `/close`.

---

## Windows & Workspaces

Control windows and workspace focus with `manage_app_window`:

| `action` | Parameters | Effect |
|---|---|---|
| `spawn_secondary` | optional `title` | Opens a new secondary workspace window. |
| `focus_window` | `windowId` | Brings a window (`main`, `w1`, ...) to front. |
| `close_window` | `windowId` | Closes a secondary window or re-docks a detached window (refuses `main`). |
| `detach_thread` | `threadId` | Pops a thread out into its own floating window. |
| `redock_thread` | `threadId` | Re-docks a detached thread back into the main window. |
| `set_active_workspace` | `workspaceId` | Switches the active workspace in the sidebar. |

Open a local file (text/code, image, PDF) or directory directly in a File Browser tab for the user with `open_file`:

- `path` (required) — absolute path, `~`, or path relative to your thread's working directory.
- `mode` (optional) — `"tab"` (default, active pane) or `"split"` (side-by-side split pane).
- `title` (optional) — custom tab label.

---

## Global MCP Servers

Define an MCP server once and ApexCode injects it into every new or resumed ACP session across all harnesses (`stdio` always; `http` when agent advertises `mcpCapabilities.http`; `sse` when `mcpCapabilities.sse`).

Manage them via Settings → **MCP** (`/tab mcp`) or via the `manage_mcp_servers` MCP tool:

- `action: "list"` — list all configured servers (env/header secret values are redacted in output).
- `action: "save"` — create or update a `stdio` (`command`, `args`, `env`), `http` (`url`, `headers`), or `sse` (`url`, `headers`) server. Name `"apexcode"` is reserved.
- `action: "toggle"` — enable or disable a server by `id` (`enabled: true|false`).
- `action: "delete"` — remove a server by `id`.

Changes apply to newly started or restarted ACP sessions.

---

## Cross-ACP Communication

| Tool | Role | Reporting |
|---|---|---|
| `launch_thread` | Independent top-level peer thread on any harness/account/model/effort/ultracode/workspace/skills | Peer-to-peer via `send_message` (no auto-report). Pass `accountId` (id or label from `get_app_state`) to choose account & its models. |
| `spawn_subagent` | Cross-ACP child subagent on **any** harness/account nested under caller | Auto-reports completion back to caller. Pass `accountId` (id or label) + `model` from `get_app_state.models.accounts`. |
| `spawn_internal_subagent` | Same-harness child subagent locked to caller's harness (optional `accountId` / `model`) | Auto-reports completion back to caller. |
| `list_sessions` / `send_message` | Discover active threads and message peers/children directly | Direct A2A delivery (self-messaging blocked). |
| `delegate_worker` / `worker_status` | Git-worktree-isolated Apex workers (requires `.apex/workers/`) | Auto-reports with branch/ahead/dirty status. |

---

## Keyboard Shortcuts

- `Cmd/Ctrl + T` — New tab (launcher) (`Cmd`-only on macOS)
- `Cmd/Ctrl + Shift + T` — New external window (`Cmd`-only on macOS)
- `Cmd/Ctrl + W` — Close pane or tab (`Cmd`-only on macOS)
- `Cmd/Ctrl + D` / `Shift+D` — Split pane right / down
- `Shift + Tab` — Cycle split panes in order
- `Ctrl + Tab` / `Ctrl + Shift + Tab` — Next / previous tab
- `Cmd/Ctrl + [` — Pin/unpin left sidebar (`Cmd/Ctrl + B` also works)
- `Cmd/Ctrl + ]` — Pin/unpin right sidebar (`Cmd/Ctrl + Shift + B` also works)
- `Cmd/Ctrl + K` or `Cmd/Ctrl + ,` — Open Settings
- `Cmd/Ctrl + Shift + O` — Pop out / re-dock active thread
- `Cmd/Ctrl + =` / `-` / `0` — UI scale in / out / reset
