# ApexCode Operator Guide

**ApexCode** (`v0.4.0`) is the native-WebView desktop application for Apex, built on **Wails v3 (Go + native OS WebView)** and **Svelte (Vite/TypeScript)**. It lives inside the `apex-claude` monorepo under `app/` (wired via `go.work`), imports `apex`'s core Go packages (`internal/layout`, `internal/ledger`, `internal/worker`, `internal/skills`) directly, hosts agent sessions over **ACP** (Agent Client Protocol over stdio JSON-RPC), and embeds an **in-process Streamable HTTP MCP broker** for zero-daemon worker delegation and cross-session A2A messaging.

The standalone `apex` CLI (`make build`, `GOWORK=off`) remains unchanged for headless and terminal workflows and shares the exact `.apex/` on-disk format with ApexCode.

---

## 1. Prerequisites

### OS WebView Runtimes
ApexCode uses the host operating system's native WebView engine (no bundled Chromium):
- **macOS 13.0+ (Ventura or later, Apple Silicon M-series `arm64` only):** Built-in `WKWebView`. Intel (`amd64` / `x86_64`) Macs are not supported.
- **Linux (Ubuntu 24.04+ / Debian 13+ / Fedora 40+):** GTK4 + WebKitGTK 6.0 runtime (`libgtk-4-1` and `libwebkitgtk-6.0-4` on Debian/Ubuntu; `gtk4` and `webkitgtk6.0` on Fedora/RHEL).
  - *Legacy distros (Ubuntu 22.04 / Debian 12):* Compile from source with `APP_TAGS=gtk3` (`libgtk-3-0-dev` and `libwebkit2gtk-4.1-dev`).
- **Windows 10 (1809+) / Windows 11:** Microsoft Edge `WebView2` runtime (bundled on Windows 11; automatically bootstrapped by the NSIS installer if missing).

### ACP Agent Harnesses
ApexCode launches registered ACP harnesses from your `PATH` (falling back to `~/.local/bin`, `/opt/homebrew/bin`, and `/usr/local/bin` when launched from a GUI dock/launcher):

| Registry ID | Badge | Display Name | Default Command | Dev Override Env Var |
| :--- | :--- | :--- | :--- | :--- |
| `agy` *(default)* | `AGY` | Antigravity | `agy acp --stdio` | `APEXCODE_ACP_COMMAND` or `APEXCODE_ACP_COMMAND_AGY` |
| `claude` | `CLD` | Claude Code | `claude-agent-acp` *(fallback: `claude-code-acp`)* | `APEXCODE_ACP_COMMAND_CLAUDE` |
| `codex` | `CDX` | Codex | `codex-acp` | `APEXCODE_ACP_COMMAND_CODEX` |
| `gemini` | `GEM` | Gemini CLI | `gemini --experimental-acp` | `APEXCODE_ACP_COMMAND_GEMINI` |

Authenticate each harness once in a terminal before launching sessions in ApexCode. Use the **Harness Health** check (`Cmd/Ctrl+K` → *Check Harness Health*, or the sidebar health button) to inspect binary resolution, version, and non-intrusive auth status (`ready`, `missing`, `auth-needed`, `error`).

---

## 2. Installation, Building & Packaging

### Prebuilt Release Artifacts
Tagged releases (`v*`) built by `.github/workflows/release-apexcode.yml` publish platform installers alongside `SHA256SUMS.txt`:
- **macOS (Apple Silicon `arm64` only):** `ApexCode-<version>-darwin-arm64.dmg` (drag `ApexCode.app` to `/Applications`)
- **Linux (`x86_64`):** `ApexCode-<version>-linux-x86_64.AppImage` (`chmod +x` and run) and `apexcode_<version>_linux_amd64.deb` (`sudo apt install ./apexcode_<version>_linux_amd64.deb`)
- **Windows (`amd64`):** `ApexCode-<version>-windows-amd64-installer.exe` (NSIS installer)

Verify any download against `SHA256SUMS.txt`:
```bash
sha256sum -c SHA256SUMS.txt --ignore-missing
```

### Building & Testing from Source
Requirements: **Go 1.26+** and **Node.js 22+ (`npm`)**.

```bash
# Build standalone apex CLI (never pulls Wails dependencies)
make build

# Build Svelte frontend bundle + ApexCode desktop binary (bin/apexcode)
make app-build

# Run Go vet + -race tests and Svelte typechecks + Vitest suite
make app-test

# Run the 8-concurrent-thread streaming soak test (default 30s; set APEXCODE_SOAK_DURATION=30m for full soak)
make app-soak
```

> **Linux `purego` vs `cgo` note:** On Linux machines without `libgtk-4-dev` and `libwebkitgtk-6.0-dev` installed, `Makefile` automatically defaults `APP_TAGS=purego` (`CGO_ENABLED=0`), allowing `make app-build` and `make app-test` to compile and run headless tests with zero C headers. Running the GUI window still requires the runtime `libgtk-4-1` and `libwebkitgtk-6.0-4` shared libraries (plus an X11 or Wayland display). To force native `cgo` compilation on Ubuntu 24.04+, install `libgtk-4-dev libwebkitgtk-6.0-dev libx11-dev` and pass `APP_TAGS=`.

### Platform Packaging Targets
```bash
# macOS Apple Silicon (requires M-series arm64 host with Xcode Command Line Tools: codesign, hdiutil)
make app-package-darwin

# Or install CLI + skills + ApexCode.app directly on Apple Silicon macOS (default /Applications; override with APP_DIR=DIR)
WITH_APP=yes make install

# Linux .deb + .AppImage (requires wails3 v3.1.0 + GTK4/WebKitGTK 6.0 + X11 dev headers)
make app-package-linux

# Windows NSIS installer (requires wails3 v3.1.0 + makensis)
make app-package-windows
```

### Verification Matrix
- **Verified locally (macOS Apple Silicon `darwin/arm64` and Linux CI/dev environment):**
  - `GOWORK=off go test -race ./...` (standalone `apex` CLI + installer tests)
  - `make app-test` (native `darwin/arm64` cgo and Linux `purego`: Go vet + `-race` tests for ACP client, MCP broker, multi-pane/window shell, state persistence, crash recovery supervisor, plus Svelte/TS checks and Vitest suite)
  - `make app-soak` (8-thread `-race` streaming soak test)
  - `make app-build` and `make app-package-darwin` (native Apple Silicon `darwin/arm64` `ApexCode.app` + ad-hoc codesign + `ApexCode-darwin-arm64.dmg`)
  - `cd app && CGO_ENABLED=0 go build -trimpath -tags purego .` (Linux `purego` Go binary compilation)
- **Unverified until the release workflow runs on CI runners (Developer ID notarization, Linux AppImage/deb, Windows NSIS):**
  - macOS Apple Developer ID codesigning + notarization (`macos-latest`, gated on `MACOS_CERTIFICATE_*` and `APPLE_NOTARY_*` repository secrets; falls back to ad-hoc signing when unset)
  - Linux native `cgo` GTK4/WebKitGTK 6.0 `.deb` and `.AppImage` assembly (`ubuntu-24.04`)
  - Windows NSIS installer compilation (`windows-latest`)

---

## 3. Workspaces

Workspaces are the primary organizational unit in the ApexCode sidebar:
- **Single-repo workspace:** Rooted at one git repository (with optional `.apex/` state).
- **Multi-repo workspace:** Groups two or more related repositories or directories under one workspace so top-level threads and workers can collaborate across repos side by side.
- **Plain directory workspace:** Works in any folder even outside git (git and `.apex/` drawers activate automatically for git/Apex roots).

Seed initial workspaces from the CLI via environment variables when desired:
- `APEXCODE_WORKSPACE=/path/to/repo` — overrides the initial default workspace directory.
- `APEXCODE_WORKSPACES=/path/one:/path/two` — seeds additional workspaces on startup (OS path-list separator).

Workspaces, pinned status, and the active workspace selection persist automatically across restarts.

---

## 4. Keyboard Shortcuts & Slash Commands

On macOS use `Cmd` (`⌘`); on Linux and Windows use `Ctrl`.

### Pane Tiling & Window Shortcuts
| Shortcut | Scope | Action |
| :--- | :--- | :--- |
| `Cmd/Ctrl + K` | Main window | Open command palette (workspaces, threads, harnesses, themes, health) |
| `Cmd/Ctrl + F` | Active chat pane | Search scrollback (jumps cleanly across virtualized off-screen blocks & expands collapsed hits) |
| `Alt + Arrow` *(or `Cmd + Opt + Arrow`)* | Main window | Move focus directionally between split panes (`←` `→` `↑` `↓`) |
| `Cmd/Ctrl + D` | Main window | Split active pane horizontally (left / right) |
| `Cmd/Ctrl + Shift + D` | Main window | Split active pane vertically (top / bottom) |
| `Cmd/Ctrl + Shift + Enter` | Main window | Zoom / unzoom active pane |
| `Cmd/Ctrl + [` / `Cmd/Ctrl + ]` *(or `Ctrl + Tab`)* | Active pane | Cycle tabs inside the focused pane stack |
| `Cmd/Ctrl + W` | Main window | Close active tab in pane *(leaves underlying ACP thread running in sidebar)* |
| `Cmd/Ctrl + Shift + S` | Main window | Swap active pane with the next pane |
| `Cmd/Ctrl + Shift + O` | Main or Detached | Pop active thread out into a free-floating OS window, or re-dock detached window back to main |
| `Cmd/Ctrl + Shift + W` | Detached window | Terminate detached thread *(stops ACP child process and closes window)* |

### TUI Stream, Prompt & Permission Controls
| Key | Context | Action |
| :--- | :--- | :--- |
| `Enter` | Prompt bar | Send prompt or execute `/command` |
| `Shift + Enter` | Prompt bar | Insert newline in prompt |
| `Esc` *(or `Ctrl + C`)* | Active turn | Cancel running turn (`session/cancel`) |
| `j` / `k` *(or `↓` / `↑`)* | Stream canvas | Move keyboard focus across stream blocks |
| `Space` / `Enter` | Focused block | Expand or collapse `thought`, `tool_call`, `diff`, or `a2a_message` block |
| `i` *(or `/`)* | Stream canvas | Return focus to prompt input bar |
| `y` | Permission prompt | **Allow once** (`allow_once`) |
| `a` | Permission prompt | **Allow for session** (`allow_always`) |
| `n` *(or `Esc`)* | Permission prompt | **Deny** (`reject_once` / `reject_always`; cancels turn if agent offers no reject option) |

### Prompt Bar Slash Commands
| Command | Action |
| :--- | :--- |
| `/resume` | Resume a stopped or crashed thread, preserving scrollback (`session/load` when supported, `session/new` fallback) |
| `/restart [harness]` | Start a fresh session on the thread (clears history; optionally switches harness ID) |
| `/stop` | Stop the thread's ACP child process while keeping the thread and its scrollback in the roster |
| `/cancel` | Cancel the currently running turn |
| `/clear` | Clear the thread's scrollback history |
| `/help` | Print inline shortcut and command quick reference |

---

## 5. Multi-Pane Tiling & Detached Multi-Monitor Windows

- **Binary Split-Pane Tree:** Any pane in the main window can hold multiple tabs (live ACP threads, worker diff inspectors, or ledger item inspectors) and split horizontally or vertically. Layout ratios and tab stacks persist automatically.
- **Lossless Detach & Re-dock:** All ACP child processes, ring buffers, and permission queues live in the Go backend. Popping a thread out (`Cmd/Ctrl+Shift+O` or clicking `↗`) opens a dedicated OS window bound to that `threadId` without interrupting an active streaming turn or pending permission prompt.
- **Per-Monitor Bounds Persistence:** Detached window size and monitor-relative placement save automatically to `windows.json` and clamp safely inside visible work areas if monitors are unplugged.
- **Safe Close Behavior:** Closing a detached window's OS close button re-docks the thread back into the sidebar with its agent still running. Use **Terminate** (`Cmd/Ctrl+Shift+W`) only when you want to stop the ACP session.

---

## 6. Inherent Apex Drawers (Ledger, Worktrees, Diffs & Skills)

For every git repository in the active workspace that has an `.apex/` directory, the sidebar exposes live drawers backed directly by `apex`'s Go packages and filesystem watchers:
- **Ledger Drawer:** Lists `in-progress`, `open`, and `closed` ledger items per agent. Click an item to open its full markdown body in a dedicated inspector pane, or create/claim/close items directly—100% identical to `apex list` and `apex show` in a terminal.
- **Workers & Worktrees Drawer:** Shows active, merged, and removed workers with live git status (`ahead`, `behind`, `dirty` file count, and worktree health). Open any worker's unified diff + working-tree status in a **Diff Pane**, spawn a worker worktree, merge back (`apex worker merge`, respecting `.apex/git.md` policies), remove, or prune merged worktrees.
- **Skills & Tiers Drawer:** Lists discovered Apex skills (with validation warnings, triggers, and recommended model tiers from `.apex/tiers.md`).

---

## 7. In-Process MCP Broker & Native A2A Orchestration

ApexCode runs an in-process Streamable HTTP MCP server bound strictly to `127.0.0.1:<ephemeral-port>/mcp`. Each ACP session that advertises `mcpCapabilities.http` receives a unique per-session `Authorization: Bearer <token>` injected automatically into `session/new` and `session/load` (revoked immediately on session stop, crash, or app shutdown; DNS-rebinding protected via `Host` and `Origin` checks).

Injected MCP tools on the `apexcode` server:
1. `list_sessions` — Discover live threads in the current or specified `workspaceId` (including role, harness, state, and parent/worker hierarchy).
2. `send_message` — Send a direct A2A message (`to` by `threadId` or unique thread title, `body`, optional `summary`). Idle recipients wake immediately via ACP `session/prompt`; busy or starting/recovering recipients queue messages in a bounded FIFO inbox (64 messages) and drain them automatically as turns finish.
3. `delegate_worker` — Create an isolated git worktree via `apex worker spawn`, launch the chosen ACP harness (`agy`, `claude`, `codex`, `gemini`) inside that worktree, nest the worker under the calling Orchestrator in the sidebar, and dispatch its initial brief. When the brief turn completes, the worker automatically delivers a completion report (including branch `ahead`/`dirty` counts) back to wake the parent Orchestrator (with anti-ping-pong suppression if the worker already called `send_message` to its parent).
4. `worker_status` — Inspect delegated workers' run state, git `ahead`/`dirty` status, worktree path, and latest captured output tail.

---

## 8. State Persistence, Memory Bounds & Crash Recovery

### State Directory
UI preferences (`theme`, `fontSize`), pane layouts, workspaces, window bounds, thread metadata, and compacted transcripts persist atomically (`0700` dirs / `0600` files) under:
- `$APEXCODE_STATE_DIR` when set, else:
  - **macOS:** `~/Library/Application Support/ApexCode/`
  - **Linux:** `~/.config/ApexCode/` (`$XDG_CONFIG_HOME/ApexCode`)
  - **Windows:** `%AppData%\ApexCode\`

Corrupt or oversized state files log once on startup and fall back cleanly to in-memory operation without crashing the app or touching `.apex/`.

### Memory Bounds & Scrollback Virtualization
- Each thread's in-memory `eventRing` and on-disk transcript are bounded by **both** `4,000` compacted events and **`4 MiB`** of payload bytes. Long streaming chunks split cleanly on 32 KiB UTF-8 boundaries; when older events are evicted, `truncated` latches to `true` and the TUI displays an inline truncation notice.
- On the frontend, `ChatCanvas` uses variable-height windowing/virtualization with `requestAnimationFrame` chunk batching so 8+ concurrent streaming panes maintain a tiny DOM footprint and immediate delivery for permission and state updates.

### Automatic Crash Recovery Supervisor
If an established ACP child process exits unexpectedly (e.g., harness crash or OOM—**never** on intentional `/stop`, thread close, app quit, or `-32000` authentication-required errors):
1. Pending tool permission requests are cancelled cleanly, scrollback and queued A2A inbox messages are preserved, and the thread enters auto-recovery (`recovering: true`).
2. The supervisor retries up to **3 times within a 60-second rolling window** using exponential backoff (`1s`, `2s`, `4s`).
3. Each attempt tries ACP `session/load` with the prior `sessionId` when supported by the harness and falls back automatically to `session/new` while keeping prior scrollback intact.
4. During backoff or reconnect, use **Resume now** in the inline recovery banner to reconnect immediately, or **Stop** to cancel recovery. If all 3 attempts fail within the 60-second window, auto-recovery pauses with an inline notice until you manually click **Resume** or **Restart fresh**.

---

## 9. Troubleshooting

- **"not found on PATH" in Harness Health:**
  GUI apps on macOS/Linux often inherit a minimal `PATH`. Either symlink your harness binary into `~/.local/bin` or `/opt/homebrew/bin` (searched automatically by ApexCode), launch `apexcode` from an interactive shell, or set `APEXCODE_ACP_COMMAND_<HARNESS>=/full/path/to/binary`.
- **Authentication required (`-32000`) on session start:**
  Auto-recovery intentionally will not retry auth failures. Run the harness CLI in a terminal to log in (e.g., `agy`, `claude`, `codex`, `gemini`), verify status in **Harness Health**, and click **Resume**.
- **Blank WebView window on Linux with proprietary NVIDIA drivers:**
  Wails v3 automatically sets `WEBKIT_DISABLE_DMABUF_RENDERER=1` when an NVIDIA GPU is detected. If using a hybrid GPU setup where blank rendering persists, export `WEBKIT_DISABLE_DMABUF_RENDERER=1` before launching `apexcode`.
- **Resetting corrupted local UI layout without losing `.apex/` state:**
  Quit ApexCode and remove `ui_state.json` or `windows.json` inside your ApexCode state directory (`~/.config/ApexCode` / `~/Library/Application Support/ApexCode`). Project `.apex/` directories inside your repositories are completely independent and unaffected.
