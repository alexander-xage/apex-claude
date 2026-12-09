# ApexCode — Architecture, Checkpoints, Release & Use Plan

**ApexCode** is the native-WebView desktop application for Apex, living in the `apex-claude` monorepo (`app/` via `go.work`). It is built on **Wails v3 (Go + native OS WebView)** + **Svelte (Vite/TypeScript)**, directly imports `apex`'s Go packages (`internal/layout`, `internal/ledger`, `internal/worker`, `internal/skills`), speaks **ACP** to all harnesses (`agy acp`, Claude ACP, Codex ACP, Gemini ACP), and embeds an **in-process MCP broker** for native A2A and worker orchestration.

---

## 1. Product Vision & Core Pillars

1. **Pure Go Backend + Native OS WebView (Wails v3)**
   - Uses macOS `WKWebView`, Windows `WebView2`, and Linux `WebKitGTK` — no bundled Chromium/Electron overhead.
   - **Why Wails v3 (not v2):** Wails v3 has native **multi-window** support built in, required for extracting live sessions into free-floating OS windows across monitors.
   - Shares one Go codebase with `apex`: direct package imports for ledger, worktrees, skills, and layout (the standalone `apex` CLI remains intact for headless/terminal use).

2. **TUI-First Main Agent Chat Canvas**
   - The main session view looks and feels like a **high-density terminal TUI**, not a consumer chat app:
     - Monospace typography, strict left-aligned stream (no left/right chat bubbles).
     - Compact, collapsible structured blocks for `thought`, `tool_call`, `diff`, and `a2a_message` (keyboard-expandable, 1-line summary when collapsed).
     - Fixed bottom **statusline** (harness, model/tier, branch/worktree, token/run state, permission mode) + single-line/multi-line **command & prompt bar** (`/commands`, `@mentions`, `!shell`).
     - Keyboard-first navigation (vim/tmux-style focus, scroll, copy, approve/deny without touching the mouse).

3. **Multi-Pane Workspace (Many Top-Level Threads)**
   - Binary split-pane tree (horizontal/vertical splits + tabbed stacks inside any pane) so many independent top-level threads can run side by side in the main window.
   - Any pane can hold a top-level Orchestrator, a Collaboration Agent, a worker, or a diff/ledger inspector.

4. **Interactive Sidebar**
   - **Workspaces (primary organizational unit):** switch or pin workspaces. Each workspace is a logical working context that can map to a single git repo, multiple git repos, or a plain directory — git is a VCS/worktree tool *inside* a workspace, not the organizational backbone.
   - **Live Thread Roster:** every top-level session with live state indicator (`idle`, `running`, `waiting-permission`, `unread-a2a`), harness badge, and nested **Orchestrator → Worker** tree.
   - **Agentic State Drawers:** live `apex` ledger items (`in-progress`, `open`), active worktrees (`ahead`/`dirty` status + quick diff/merge), and A2A message pulse.
   - Drag a thread from the sidebar into any pane split, click to focus, or click **Pop Out** to detach into a floating window.

5. **Free-Floating Detached Windows (Multi-Monitor)**
   - Any top-level thread or worker pane can be extracted into its own independent OS window and dragged to another monitor.
   - **Lossless detach/re-dock:** all ACP processes, ring buffers, and state live in the Go backend. Windows are thin subscribers bound to a `sessionId`, so popping out or re-docking never restarts or interrupts an active turn.

6. **Inherent Agentic Environment (ACP + In-Process MCP)**
   - Every session (including top-level Antigravity via `agy acp`) is hosted over ACP.
   - The Go backend runs an **in-process Streamable HTTP MCP server** and injects it into every `session/new` call via ACP's `mcpServers` field.
   - When a session calls `delegate_worker` or `send_message`, the Go backend owns the target's ACP handle and delivers messages/completions directly via `session/prompt` — waking idle sessions natively with zero polling and zero `apex channel` daemon setup.

---

## 2. System Architecture

```mermaid
flowchart TB
  subgraph UI["Native WebView Windows (Wails v3 + Svelte / Vite)"]
    MW["Main Window: Sidebar + Tiling Pane Tree"]
    DW1["Detached Window 1 (Monitor 2)"]
    DW2["Detached Window 2 (Monitor 3)"]
  end

  subgraph GO["Go Backend (Single Binary)"]
    WM["WindowManager (attach / detach / re-dock)"]
    SM["SessionManager (session registry + event ring buffer)"]
    ACP["ACP Process Pool (stdio JSON-RPC)"]
    MCP["In-Process MCP Broker (Streamable HTTP)"]
    APEX["Apex Core (layout, ledger, worker, skills)"]
  end

  subgraph HARNESS["ACP Child Processes"]
    H1["agy acp (Top-Level Orchestrator)"]
    H2["claude-acp (Worker / Peer)"]
    H3["codex-acp / gemini-acp (Worker / Peer)"]
  end

  MW <--> WM
  DW1 <--> WM
  DW2 <--> WM
  WM <--> SM
  SM <--> ACP
  SM <--> MCP
  SM <--> APEX
  MCP <--> APEX
  ACP <--> H1
  ACP <--> H2
  ACP <--> H3
  H1 -. "MCP tool calls" .-> MCP
  H2 -. "MCP tool calls" .-> MCP
  H3 -. "MCP tool calls" .-> MCP
```

### Key Architectural Invariants
- **Single source of truth for state:** `.apex/` on disk (`ledger`, `handoff.md`, `workers/`, `LIVE.md`, `git.md`, `tiers.md`) remains owned by `apex`'s Go packages. Closing or crashing the GUI never corrupts `.apex/` state.
- **Window-independent sessions:** Closing a detached window defaults to **re-docking** the session to the sidebar (not killing the ACP process); an explicit **Terminate Session** action stops the ACP child.
- **Transport decoupling:** The Go backend speaks ACP over stdio to child harnesses and serves MCP over localhost Streamable HTTP (`127.0.0.1:<ephemeral-port>`, per-run bearer token) to those children.

---

## 3. Checkpoint Structure

Each checkpoint is a self-contained, testable milestone. No checkpoint advances until its **Exit Gate** passes.

| Checkpoint | Name | Scope & Deliverables | Exit Gate (How to Verify) |
| :--- | :--- | :--- | :--- |
| **CP0** | **Wails v3 Shell & Monorepo Scaffold** | Initialize Wails v3 + Svelte (Vite/TS) project under `apex-claude/app/` wired via `go.work` to import `apex` Go packages directly; set up build/test targets; verify native WebView window + Go↔TS bindings + multi-window smoke test. | `wails3 dev` opens Main Window + spawns/closes a secondary OS window on macOS with zero console errors; `go test -race ./...` passes. |
| **CP1** | **Single-Session ACP Engine & TUI Chat** | Port `acp-ui`'s Rust ACP layer (`agent.rs`, `config.rs`) to Go (`internal/acp`); implement `initialize`, `session/new`, `session/prompt`, `session/cancel`, `session/update`, `session/request_permission`; build the **TUI Chat Canvas** (monospace stream, collapsible tool/thought blocks, statusline, prompt bar, permission inline prompt). | Launch `agy acp` from the app, complete a multi-turn coding task with streaming tokens + tool calls + permission approval entirely via keyboard. |
| **CP2** | **Multi-Pane Tiling & Interactive Sidebar** | Implement binary split-pane layout manager (split H/V, resize, swap, tabs, maximize pane); build **Interactive Sidebar** organized by **Workspaces** (single-repo, multi-repo, or non-git), live thread roster with status dots, unread indicators, quick-launch new thread with harness/model picker. | Run 4 concurrent top-level ACP threads across workspaces (mixed harnesses, e.g., AGY + Claude) in split panes simultaneously with independent streaming and keyboard focus switching. |
| **CP3** | **Free-Floating Detached Windows** | Implement `WindowManager` detach/re-dock flow: pop any pane/thread into a dedicated OS window (`window-id` ↔ `session-id`), persist window bounds per monitor, re-dock back into main pane tree, and show detached badge in sidebar (clicking badge focuses the OS window). | Detach an actively streaming thread to a second monitor mid-turn, approve a permission prompt there, and re-dock it without dropping a single token or restarting the ACP process. |
| **CP4** | **Inherent Apex Environment** | Wire `internal/layout`, `internal/ledger`, `internal/worker`, and `internal/skills` into sidebar drawers + inspectable panes: live ledger list/detail, worktree status (`ahead`/`dirty`), inline diff viewer, `apex worker merge` / `remove` / `prune` actions (respecting `.apex/git.md`), and skill/tier selector. | Create a ledger item, spawn a worker worktree, view its diff in a pane, and merge it back — all reflected identically by running `apex list` and `apex worker list` in a terminal. |
| **CP5** | **In-Process MCP Broker & Native A2A** | Build Go Streamable HTTP MCP server injected via ACP `session/new` (`mcpServers`); expose `list_sessions`, `send_message`, `delegate_worker`, `worker_status`; implement idle-session wakeup via `session/prompt` and busy-session queueing; render Orchestrator → Worker trees and A2A message markers in sidebar & TUI stream. | Top-level AGY Orchestrator spawns a Claude/Codex worker in a worktree via MCP, worker reports back and wakes the idle AGY session automatically, and two top-level threads exchange live A2A messages. |
| **CP6** | **Persistence, Resume & Multi-Harness Polish** | Implement `session/load` / transcript replay on app restart; save/restore workspace pane layouts; add harness registry & health checks (`agy acp`, Claude, Codex, Gemini) with auth status; polish TUI ergonomics (search in scrollback, copy code blocks, theme/font tuning). | Quit and relaunch app: workspace layout, sidebar roster, and prior session scrollback restore cleanly; resuming a thread continues the conversation seamlessly. |
| **CP7** | **Hardening, Perf & Packaging** | Profile memory/CPU under 8+ concurrent streaming panes (virtualized TUI scrollback, ring-buffer caps); add crash recovery for dead ACP children; build signed macOS `.app`/`.dmg` (and Linux/Windows targets); write operator docs. | 30-minute soak test with 8 active panes stays responsive (<16ms frame budget, bounded memory); clean install from packaged `.dmg` works on a fresh user profile. |

---

## 4. Release Structure

### Versioning & Compatibility Contract
- **SemVer** (`v0.y.z` pre-1.0, `v1.0.0` GA).
- **Schema lockstep with `apex` CLI:** The app and CLI share the exact `.apex/` layout version. Every release notes the bundled `apex` version; downgrading or uninstalling the app never breaks `apex` CLI usage.

### Release Track (Mapped to Checkpoints)

| Release | Checkpoints | Channel | Target Audience & Goal |
| :--- | :--- | :--- | :--- |
| **`v0.1.0-alpha`** | CP0 – CP1 | `alpha` (internal) | Dogfood single-session TUI chat over `agy acp` daily. |
| **`v0.2.0-alpha`** | CP2 – CP3 | `alpha` (internal) | Multi-pane + multi-monitor detached windows dogfooding across real workspaces. |
| **`v0.3.0-beta`** | CP4 – CP5 | `beta` | Full Apex Multi-Harness workflow (ledger, worktrees, diffs, in-process MCP A2A). Feature-complete for feedback. |
| **`v0.4.0-rc`** | CP6 – CP7 | `beta` / RC | Persistence, performance hardening, signed installers; bug-fix only freeze. |
| **`v1.0.0`** | All + soak | `stable` | General availability; stable `.apex/` + ACP + MCP contract. |

### Distribution & Update Mechanics
- **macOS (primary):** Apple Silicon (`arm64`, M-series only; no Intel support) `ApexCode.app` / `.dmg` signed & notarized, distributed via GitHub Releases and a **Homebrew Cask** (`brew install --cask apexcode`).
- **Linux:** `.AppImage` + `.deb` (WebKitGTK).
- **Windows:** NSIS/MSI installer (Edge WebView2 runtime).
- **Release hygiene:**
  - Automated CI build per tag (`v*`) producing checksums + release notes.
  - Built-in non-intrusive update check (statusline badge only; never auto-restarts while ACP sessions are active).
  - Clean rollback: previous release `.dmg` / cask version works against existing `.apex/` directories without migration.

---

## 5. Use Structure (Operator Workflows)

### Visual Layout Mental Model

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ Main Window                                                             │
├──────────────────┬──────────────────────────┬───────────────────────────┤
│ INTERACTIVE      │ Pane 1: AGY Orchestrator │ Pane 2: Worker w1 (Claude)│
│ SIDEBAR          │ (TUI Chat Canvas)        │ (TUI Chat Canvas)         │
│                  │                          │                           │
│ ▾ Workspaces     │ > item 014: add oauth    │ > [brief] oauth middleware│
│   ● core-stack   │ ▸ tool: apex worker spawn│ ▸ edit: auth/oauth.go     │
│     (2 repos)    │ ▸ mcp: delegate_worker   │ ▸ run: go test ./... ✓    │
│   ○ research     │                          │                           │
│                  │                          │                           │
│ ▾ Live Threads   ├──────────────────────────┴───────────────────────────┤
│   ● orch [AGY]   │ Pane 3: Diff / Ledger Inspector (or Thread 3)        │
│     ├─● w1 [CLD] │   auth/oauth.go  +142 -18   [Approve & Merge]        │
│     └─↗ w2 [CDX] │                                                      │
│   ○ docs [GEM]   ├──────────────────────────────────────────────────────┤
│                  │ [AGY · Pro · master · 2 workers]  > /command or msg  │
│ ▾ Ledger (3)     └──────────────────────────────────────────────────────┘
│ ▾ Worktrees (2)
└──────────────────┘       ↗ Detached OS Window (Monitor 2): Worker w2 [CDX]
```

### Core Daily Workflows

1. **Multi-Harness Orchestration (Single Monitor)**
   - Select a **Workspace** in the sidebar (single-repo or multi-repo) → launch an **Orchestrator** thread (`agy acp`) in Pane 1.
   - Orchestrator picks a ledger item and calls `delegate_worker` via the in-process MCP server (targeting the relevant repo inside the workspace when multi-repo).
   - App automatically creates the worktree (`apex worker spawn`), spawns the chosen harness (Claude/Codex/Gemini) in ACP, nests it under `orch` in the sidebar, and optionally opens it in a split pane.
   - Operator watches streaming TUI output, approves any gated tool permission with one keystroke, inspects the diff in a side pane, and triggers `apex worker merge` when verified.

2. **Multi-Monitor War Room (Detached Windows)**
   - Keep the **Main Window** on Monitor 1 (Sidebar + Orchestrator + Ledger/Diff pane).
   - Hit **Detach** (`Cmd+Shift+P` / click `↗`) on a long-running worker, another workspace's top-level thread, or a review agent → drag its free-floating window to Monitor 2 or 3.
   - Sidebar shows `↗` next to detached threads; clicking it brings that monitor's window to focus. Closing the floating window re-docks the thread silently back into the sidebar without stopping the agent.

3. **Cross-Thread A2A Collaboration**
   - Run two top-level threads in parallel (within the same multi-repo workspace or across separate workspaces) in adjacent panes or across monitors.
   - Thread A calls `send_message(to="frontend", ...)` via MCP; Thread B wakes immediately via ACP `session/prompt`, displays a compact `[a2a ← backend]` TUI banner, handles it, and replies — visible live to the operator without polluting the operator's prompt input.

4. **Keyboard-First TUI Ergonomics**
   - **Pane navigation:** tmux-style leader or `Cmd+Opt+Arrow` to move focus, `Cmd+D` / `Cmd+Shift+D` to split H/V, `Cmd+Shift+Enter` to zoom/unzoom active pane, `Cmd+Shift+O` to pop out / re-dock window.
   - **TUI stream controls:** `Space` / `Enter` on a tool/diff block to expand/collapse, `y` / `n` / `a` for inline permission prompts (`allow once` / `deny` / `allow session`), `Cmd+K` for command palette (switch workspace, spawn thread, open ledger item, switch harness).
   - **Zero-mouse happy path:** Everything from spawning a thread to reviewing a diff and detaching to another monitor is reachable from the keyboard, while the sidebar remains fully clickable/draggable when using a mouse.

---

## 6. Locked Decisions

| Decision | Choice |
| :--- | :--- |
| **App name** | **ApexCode** |
| **Repo placement** | Monorepo inside `apex-claude` (`app/` via `go.work`) |
| **Backend / Shell** | **Wails v3** (Go + native OS WebView, native multi-window) |
| **Frontend framework** | **Svelte** (Vite + TypeScript) |
| **Sidebar backbone** | **Workspaces** (single-repo, multi-repo, or non-git); git is a tool inside a workspace, not the organizational hierarchy |
| **Detached window close** | **Re-dock to sidebar** by default (ACP session stays alive); explicit `Cmd+Shift+W` / menu action to terminate |
