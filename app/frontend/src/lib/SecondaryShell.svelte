<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import { applyUIPrefsToDocument } from './prefs';
  import type { WindowInfo, WorkspaceInfo } from './types';

  interface Props {
    windowId: string;
    client: BackendClient;
  }

  let { windowId, client }: Props = $props();

  let workspace = $state<WorkspaceInfo | null>(null);
  let windows = $state<WindowInfo[]>([]);
  let error = $state<string | null>(null);
  let closing = $state(false);

  let selfWindow = $derived(windows.find((w) => w.id === windowId) ?? null);
  let title = $derived(selfWindow?.title ?? `Window ${windowId}`);

  async function load(): Promise<void> {
    error = null;
    try {
      const [ws, wins] = await Promise.all([client.getWorkspaceInfo(), client.listWindows()]);
      workspace = ws;
      windows = wins;
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleFocusMain(): Promise<void> {
    error = null;
    try {
      await client.focusWindow('main');
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleClose(): Promise<void> {
    if (closing) return;
    closing = true;
    error = null;
    try {
      await client.closeWindow(windowId);
    } catch (err) {
      error = formatError(err);
      closing = false;
    }
  }

  $effect(() => {
    document.title = `ApexCode — ${title}`;
  });

  $effect(() => {
    const off = client.onWindowsChanged((next) => {
      windows = next;
    });
    const offPrefs = client.onUIPrefsChanged((prefs) => {
      applyUIPrefsToDocument(prefs);
    });
    void client
      .getUIState()
      .then((ui) => applyUIPrefsToDocument(ui.prefs))
      .catch(() => {});
    void load();
    return () => {
      off();
      offPrefs();
    };
  });
</script>

<div class="detached">
  <header class="topbar">
    <div class="heading">
      <span class="glyph" aria-hidden="true">↗</span>
      <span class="title">{title}</span>
      <span class="badge">[{windowId}]</span>
    </div>

    <div class="actions">
      <button type="button" onclick={() => void handleFocusMain()}>Focus Main</button>
      <button type="button" class="danger" onclick={() => void handleClose()} disabled={closing}>
        Close / Re-dock
      </button>
    </div>
  </header>

  <main class="stage">
    {#if error}
      <div class="error-bar" role="alert">
        <span>[err] {error}</span>
        <button type="button" onclick={() => (error = null)}>dismiss</button>
      </div>
    {/if}

    <section class="card">
      <div class="card-head">
        <span>DETACHED WINDOW // {windowId}</span>
        <span class="meta">secondary</span>
      </div>
      <div class="body">
        <div class="muted">&gt; Secondary OS window connected to Go backend.</div>
        <div class="dim">
          Closing this window notifies the Main Window roster (re-dock flow wires in CP3).
        </div>
      </div>
    </section>

    <section class="card">
      <div class="card-head">
        <span>WORKSPACE</span>
        <span class="meta">{workspace?.layout ?? '—'}</span>
      </div>
      {#if workspace}
        <dl class="kv">
          <dt>root</dt>
          <dd>{workspace.root}</dd>
          <dt>state</dt>
          <dd>{workspace.state}</dd>
          <dt>framing</dt>
          <dd>{workspace.framing}</dd>
        </dl>
      {:else}
        <div class="muted pad">resolving workspace…</div>
      {/if}
    </section>
  </main>

  <footer class="statusline">
    <span>[secondary:{windowId}]</span>
    <span class="truncate" title={workspace?.root ?? ''}>{workspace?.root ?? '—'}</span>
  </footer>
</div>

<style>
  .detached {
    display: flex;
    flex-direction: column;
    height: 100%;
    width: 100%;
  }

  .topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 6px 12px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .heading {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .glyph {
    color: var(--accent);
  }

  .title {
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .badge {
    color: var(--fg-muted);
    font-size: 12px;
  }

  .actions {
    display: flex;
    gap: 6px;
    flex-shrink: 0;
  }

  .danger:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .stage {
    padding: 12px;
    flex: 1;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 12px;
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
  }

  .card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 6px 10px;
    border-bottom: 1px solid var(--border);
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.05em;
  }

  .body {
    padding: 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .kv {
    display: grid;
    grid-template-columns: 80px minmax(0, 1fr);
    gap: 4px 12px;
    margin: 0;
    padding: 10px;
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

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .muted {
    color: var(--fg-muted);
  }

  .dim {
    color: var(--fg-dim);
  }

  .pad {
    padding: 10px;
  }
</style>
