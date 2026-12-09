<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import ChatCanvas from './ChatCanvas.svelte';
  import { createInitialSessionState, type SessionState } from './stream';
  import type { WindowInfo, WorkspaceInfo } from './types';

  interface Props {
    client: BackendClient;
  }

  let { client }: Props = $props();

  let workspace = $state<WorkspaceInfo | null>(null);
  let windows = $state<WindowInfo[]>([]);
  let sessionState = $state<SessionState>(createInitialSessionState());
  let workspaceExpanded = $state(false);
  let newWindowTitle = $state('');
  let loading = $state(true);
  let busy = $state(false);
  let error = $state<string | null>(null);

  let workspaceName = $derived.by(() => {
    const dir = sessionState.cwd || workspace?.root;
    if (!dir) return '—';
    const parts = dir.split(/[\\/]/).filter(Boolean);
    return parts.at(-1) ?? dir;
  });

  let activeCwd = $derived(sessionState.cwd || workspace?.root || '');

  let workspaceRows = $derived.by(() => {
    if (!workspace) return [];
    const rows: Array<{ key: string; value: string }> = [
      { key: 'root', value: workspace.root },
      { key: 'layout', value: workspace.layout },
      { key: 'state', value: workspace.state },
      { key: 'skills', value: workspace.skills },
      { key: 'framing', value: workspace.framing },
    ];
    if (workspace.workersEnabled && workspace.workers) {
      rows.push({ key: 'workers', value: workspace.workers });
    }
    rows.push(
      { key: 'live', value: workspace.live },
      { key: 'git', value: workspace.git },
      { key: 'tiers', value: workspace.tiers },
    );
    return rows;
  });

  async function refresh(): Promise<void> {
    loading = true;
    error = null;
    try {
      const [ws, wins] = await Promise.all([client.getWorkspaceInfo(), client.listWindows()]);
      workspace = ws;
      windows = wins;
    } catch (err) {
      error = formatError(err);
    } finally {
      loading = false;
    }
  }

  async function handleSpawn(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (busy) return;
    busy = true;
    error = null;
    try {
      await client.spawnSecondaryWindow(newWindowTitle.trim());
      newWindowTitle = '';
      windows = await client.listWindows();
    } catch (err) {
      error = formatError(err);
    } finally {
      busy = false;
    }
  }

  async function handleFocus(id: string): Promise<void> {
    error = null;
    try {
      await client.focusWindow(id);
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleClose(id: string): Promise<void> {
    error = null;
    try {
      await client.closeWindow(id);
    } catch (err) {
      error = formatError(err);
    }
  }

  $effect(() => {
    const off = client.onWindowsChanged((next) => {
      windows = next;
    });
    void refresh();
    return off;
  });
</script>

<div class="shell">
  <header class="topbar">
    <div class="brand">
      <span class="dot ok" aria-hidden="true"></span>
      <span class="title">ApexCode</span>
      <span class="badge">[main]</span>
    </div>

    <form class="spawn-form" onsubmit={handleSpawn}>
      <input
        type="text"
        bind:value={newWindowTitle}
        placeholder="secondary window title (optional)"
        aria-label="Secondary window title"
        disabled={busy}
      />
      <button type="submit" disabled={busy}>+ New Window</button>
      <button type="button" onclick={() => void refresh()} disabled={loading}>↻ Refresh</button>
    </form>
  </header>

  <div class="body">
    <aside class="sidebar">
      <section class="panel">
        <div class="section-head">▾ WORKSPACES</div>
        {#if workspace}
          <div class="ws-entry">
            <span class="dot ok" aria-hidden="true"></span>
            <span class="ws-name" title={workspace.root}>{workspaceName}</span>
            <span class="meta">{workspace.layout}</span>
          </div>
          <div class="ws-sub">
            workers: {workspace.workersEnabled ? 'enabled' : 'disabled'}
          </div>
        {:else if loading}
          <div class="muted">resolving workspace…</div>
        {:else}
          <div class="muted">no workspace resolved</div>
        {/if}
      </section>

      <section class="panel">
        <div class="section-head">▾ SESSION</div>
        <div class="session-summary">
          <div class="ws-entry">
            <span class="dot state-{sessionState.runState}" aria-hidden="true"></span>
            <span class="ws-name">{sessionState.harness || 'agy'}</span>
            <span class="meta">{sessionState.runState}</span>
          </div>
          {#if sessionState.model}
            <div class="ws-sub truncate" title={sessionState.model}>model: {sessionState.model}</div>
          {/if}
          {#if sessionState.branch}
            <div class="ws-sub truncate" title={sessionState.branch}>
              branch: {sessionState.branch}
            </div>
          {/if}
        </div>
      </section>

      <section class="panel">
        <div class="section-head">▾ WINDOWS ({windows.length})</div>
        {#if windows.length === 0}
          <div class="muted">none</div>
        {:else}
          <ul class="window-list">
            {#each windows as win (win.id)}
              <li class="window-item">
                <div class="window-label">
                  <span class="glyph" aria-hidden="true">{win.kind === 'secondary' ? '↗' : '●'}</span>
                  <span class="win-title" title={win.title}>{win.title}</span>
                  <span class="meta">{win.id}</span>
                </div>
                <div class="window-actions">
                  <button type="button" onclick={() => void handleFocus(win.id)}>focus</button>
                  {#if win.kind === 'secondary'}
                    <button type="button" class="danger" onclick={() => void handleClose(win.id)}>
                      close
                    </button>
                  {/if}
                </div>
              </li>
            {/each}
          </ul>
        {/if}
      </section>
    </aside>

    <main class="stage">
      {#if error}
        <div class="error-bar" role="alert">
          <span>[err] {error}</span>
          <button type="button" onclick={() => (error = null)}>dismiss</button>
        </div>
      {/if}

      <section class="card ws-strip">
        <button
          type="button"
          class="card-head toggle-head"
          aria-expanded={workspaceExpanded}
          onclick={() => (workspaceExpanded = !workspaceExpanded)}
        >
          <span class="head-label">
            <span aria-hidden="true">{workspaceExpanded ? '▾' : '▸'}</span>
            <span>WORKSPACE // apex where</span>
            {#if workspace}
              <span class="meta truncate" title={workspace.root}>{workspace.root}</span>
            {/if}
          </span>
          {#if workspace}
            <span class="meta">layout={workspace.layout}</span>
          {:else if loading}
            <span class="meta">loading…</span>
          {:else}
            <span class="meta">disconnected</span>
          {/if}
        </button>

        {#if workspaceExpanded}
          {#if workspace}
            <dl class="kv">
              {#each workspaceRows as row (row.key)}
                <dt>{row.key}</dt>
                <dd>{row.value}</dd>
              {/each}
            </dl>
          {:else if loading}
            <div class="muted pad">loading workspace info from Go backend…</div>
          {:else}
            <div class="muted pad">backend unavailable (run via Wails v3 shell)</div>
          {/if}
        {/if}
      </section>

      <ChatCanvas {client} {workspace} onStateChange={(next) => (sessionState = next)} />
    </main>
  </div>

  <footer class="statusline">
    <div class="status-left">
      <span class="status-harness">
        [{sessionState.harness || 'agy'}{#if sessionState.model}{' '}· {sessionState.model}{/if}]
      </span>
      {#if sessionState.branch}
        <span>·</span>
        <span>{sessionState.branch}</span>
      {/if}
      <span>·</span>
      <span class="truncate" title={activeCwd}>{activeCwd || 'disconnected'}</span>
      <span>·</span>
      <span class="status-state state-text-{sessionState.runState}">{sessionState.runState}</span>
      <span>·</span>
      <span>perm: {sessionState.permissionMode || 'ask'}</span>
    </div>
    <div class="status-right">
      <span>{windows.length} {windows.length === 1 ? 'window' : 'windows'}</span>
      <span>·</span>
      <span>CP1</span>
    </div>
  </footer>
</div>

<style>
  .shell {
    display: flex;
    flex-direction: column;
    height: 100%;
    width: 100%;
  }

  .topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 6px 12px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .brand {
    display: flex;
    align-items: center;
    gap: 8px;
    font-weight: 600;
  }

  .title {
    letter-spacing: 0.02em;
  }

  .badge {
    color: var(--accent);
    font-weight: 400;
  }

  .spawn-form {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .spawn-form input {
    width: 240px;
  }

  .body {
    display: grid;
    grid-template-columns: 260px minmax(0, 1fr);
    flex: 1;
    min-height: 0;
  }

  .sidebar {
    border-right: 1px solid var(--border);
    background: var(--bg-elevated);
    overflow-y: auto;
    padding: 10px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .panel {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .section-head {
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.06em;
    border-bottom: 1px solid var(--border);
    padding-bottom: 4px;
  }

  .session-summary {
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .ws-entry {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .ws-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex: 1;
  }

  .ws-sub {
    color: var(--fg-dim);
    font-size: 12px;
    padding-left: 14px;
  }

  .window-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .window-item {
    border: 1px solid var(--border);
    background: var(--bg);
    padding: 6px 8px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .window-label {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .glyph {
    color: var(--accent);
    flex-shrink: 0;
  }

  .win-title {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .window-actions {
    display: flex;
    gap: 6px;
  }

  .window-actions button {
    padding: 1px 6px;
    font-size: 11px;
  }

  .danger:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .stage {
    padding: 10px;
    overflow: hidden;
    display: flex;
    flex-direction: column;
    gap: 8px;
    min-width: 0;
    min-height: 0;
  }

  .error-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    border: 1px solid var(--err);
    color: var(--err);
    padding: 6px 10px;
    background: rgba(248, 81, 73, 0.08);
    flex-shrink: 0;
  }

  .card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .ws-strip {
    flex-shrink: 0;
  }

  .card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 10px;
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.05em;
  }

  .toggle-head {
    width: 100%;
    border: 0;
    background: transparent;
    text-align: left;
  }

  .toggle-head:hover {
    background: var(--bg-hover);
  }

  .head-label {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1;
  }

  .kv {
    display: grid;
    grid-template-columns: 96px minmax(0, 1fr);
    gap: 4px 12px;
    margin: 0;
    padding: 8px 10px;
    border-top: 1px solid var(--border);
  }

  .kv dt {
    color: var(--fg-muted);
  }

  .kv dd {
    margin: 0;
    word-break: break-all;
  }

  .statusline {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 4px 12px;
    background: var(--bg-elevated);
    border-top: 1px solid var(--border);
    color: var(--fg-muted);
    font-size: 12px;
    flex-shrink: 0;
  }

  .status-left,
  .status-right {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .status-harness {
    color: var(--fg);
    flex-shrink: 0;
  }

  .status-state {
    flex-shrink: 0;
  }

  .state-text-idle {
    color: var(--ok);
  }

  .state-text-running,
  .state-text-starting {
    color: var(--accent);
  }

  .state-text-waiting-permission {
    color: var(--warn);
  }

  .state-text-error {
    color: var(--err);
  }

  .state-text-stopped {
    color: var(--fg-dim);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    display: inline-block;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.ok,
  .dot.state-idle {
    background: var(--ok);
  }

  .dot.state-running,
  .dot.state-starting {
    background: var(--accent);
  }

  .dot.state-waiting-permission {
    background: var(--warn);
  }

  .dot.state-error {
    background: var(--err);
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .muted {
    color: var(--fg-muted);
  }

  .pad {
    padding: 10px;
  }
</style>
