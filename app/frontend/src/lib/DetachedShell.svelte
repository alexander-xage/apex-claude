<script lang="ts">
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import ChatCanvas from './ChatCanvas.svelte';
  import { resolveDetachedShortcut } from './commands';
  import {
    applyDetachedRestartInfo,
    applyDetachedRoster,
    applyDetachedSessionEvents,
    applyDetachedSnapshot,
    applyDetachedWindows,
    createDetachedThreadModel,
    formatDetachedDocumentTitle,
    updateDetachedSession,
    type DetachedThreadModel,
  } from './detached';
  import type { SessionState } from './stream';
  import {
    applyUIPrefsToDocument,
    DEFAULT_UI_SCALE,
    defaultUIPrefs,
    normalizeUIPrefsValue,
    stepUIScale,
  } from './prefs';
  import { createSessionEventBatcher, type SessionEventBatcher } from './threads';
  import type { AgentInfo, UIPrefs, WindowInfo } from './types';

  interface Props {
    windowId: string;
    threadId: string;
    client: BackendClient;
  }

  let { windowId, threadId, client }: Props = $props();

  let model = $state<DetachedThreadModel>(createDetachedThreadModel('', ''));
  let agents = $state<AgentInfo[]>([]);
  let error = $state<string | null>(null);
  let redocking = $state(false);
  let terminating = $state(false);
  let uiPrefs = $state<UIPrefs>(defaultUIPrefs());
  let activeEventBatcher: SessionEventBatcher | null = null;

  let record = $derived(model.record);
  let session = $derived(record.session);
  let displayStateLabel = $derived(
    session.recovering
      ? session.runState === 'starting'
        ? 'reconnecting'
        : 'recovering'
      : session.runState,
  );
  let displayStateClass = $derived(session.recovering ? 'recovering' : session.runState);
  let title = $derived(record.info.title || threadId);
  let badge = $derived(harnessBadge(session.harness || record.info.harness || 'agy', agents));
  let inactive = $derived(model.closed || model.terminated);
  let actionBusy = $derived(redocking || terminating || inactive);
  let workerId = $derived(record.info.workerId ?? '');
  let parentThreadId = $derived(record.info.parentThreadId ?? '');
  let isWorker = $derived(Boolean(workerId || parentThreadId || record.info.role === 'worker'));
  let parentLabel = $derived(model.parentInfo?.title || parentThreadId);

  async function handleJumpToParent(): Promise<void> {
    error = null;
    try {
      if (parentThreadId && model.parentDetachedWindow) {
        await client.focusThreadWindow(parentThreadId);
      } else {
        await client.focusWindow('main');
      }
    } catch (err) {
      error = formatError(err);
    }
  }

  async function hydrate(targetWindowId: string, targetThreadId: string): Promise<void> {
    error = null;
    const [snapRes, winsRes, agentsRes, rosterRes] = await Promise.allSettled([
      client.getThreadSnapshot(targetThreadId),
      client.listWindows(),
      client.listAgents(),
      client.listThreads(),
    ]);

    if (model.windowId !== targetWindowId || model.threadId !== targetThreadId) {
      return;
    }

    if (agentsRes.status === 'fulfilled') {
      agents = agentsRes.value;
    }
    activeEventBatcher?.flush();
    if (rosterRes.status === 'fulfilled') {
      model = applyDetachedRoster(model, rosterRes.value);
    }
    if (winsRes.status === 'fulfilled') {
      model = applyDetachedWindows(model, winsRes.value);
    }
    if (snapRes.status === 'fulfilled') {
      model = applyDetachedSnapshot(model, snapRes.value);
      if (winsRes.status === 'fulfilled') {
        model = applyDetachedWindows(model, winsRes.value);
      }
    } else if (!model.terminated && !model.closed) {
      error = formatError(snapRes.reason);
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

  async function handleRedock(): Promise<void> {
    if (actionBusy) return;
    redocking = true;
    error = null;
    try {
      await client.redockThread(threadId);
    } catch (err) {
      error = formatError(err);
      redocking = false;
    }
  }

  async function handleTerminate(): Promise<void> {
    if (actionBusy) return;
    terminating = true;
    error = null;
    try {
      await client.closeThread(threadId);
    } catch (err) {
      error = formatError(err);
      terminating = false;
    }
  }

  async function handleResumeThread(tid: string): Promise<void> {
    error = null;
    const info = await client.resumeThread(tid);
    model = applyDetachedRestartInfo(model, info);
    if (!model.record.hydrated) {
      const snap = await client.getThreadSnapshot(tid);
      model = applyDetachedSnapshot(model, snap);
    }
  }

  async function handleRestartThread(tid: string): Promise<void> {
    error = null;
    const info = await client.restartThread(tid);
    model = applyDetachedRestartInfo(model, info);
    if (!model.record.hydrated) {
      const snap = await client.getThreadSnapshot(tid);
      model = applyDetachedSnapshot(model, snap);
    }
  }

  function handleUpdateSession(
    _tid: string,
    updater: (state: SessionState) => SessionState,
  ): void {
    model = updateDetachedSession(model, updater);
  }

  function handleDetachedKeydown(event: KeyboardEvent): void {
    const shortcut = resolveDetachedShortcut(event);
    if (!shortcut) return;

    event.preventDefault();
    if (shortcut.kind === 'redock') {
      void handleRedock();
    } else if (shortcut.kind === 'terminate') {
      void handleTerminate();
    } else if (shortcut.kind === 'zoom_in') {
      const next = { ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, 1) };
      uiPrefs = next;
      void client.saveUIPrefs(next).catch(() => {});
    } else if (shortcut.kind === 'zoom_out') {
      const next = { ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, -1) };
      uiPrefs = next;
      void client.saveUIPrefs(next).catch(() => {});
    } else if (shortcut.kind === 'zoom_reset') {
      const next = { ...uiPrefs, uiScale: DEFAULT_UI_SCALE };
      uiPrefs = next;
      void client.saveUIPrefs(next).catch(() => {});
    }
  }

  $effect(() => {
    document.title = formatDetachedDocumentTitle(title);
  });

  // Subscribe first, then hydrate snapshot + listWindows/listThreads (lossless mid-turn detach).
  $effect(() => {
    const activeWindowId = windowId;
    const activeThreadId = threadId;
    model = createDetachedThreadModel(activeWindowId, activeThreadId);
    redocking = false;
    terminating = false;

    let latestWindows: WindowInfo[] = [];

    const eventBatcher = createSessionEventBatcher({
      onFlush: (batch) => {
        model = applyDetachedSessionEvents(model, batch);
      },
    });
    activeEventBatcher = eventBatcher;

    const offSession = client.onSessionEvent((ev) => {
      if (ev.threadId === activeThreadId) {
        eventBatcher.push(ev);
      }
    });
    const offThreads = client.onThreadsChanged((roster) => {
      eventBatcher.flush();
      model = applyDetachedRoster(model, roster);
      if (latestWindows.length > 0) {
        model = applyDetachedWindows(model, latestWindows);
      }
    });
    const offWindows = client.onWindowsChanged((wins) => {
      latestWindows = wins;
      model = applyDetachedWindows(model, wins);
    });
    const offPrefs = client.onUIPrefsChanged((prefs) => {
      uiPrefs = normalizeUIPrefsValue(prefs);
      applyUIPrefsToDocument(uiPrefs);
    });

    void client
      .getUIState()
      .then((ui) => {
        uiPrefs = normalizeUIPrefsValue(ui.prefs);
        applyUIPrefsToDocument(uiPrefs);
      })
      .catch(() => {});

    void hydrate(activeWindowId, activeThreadId);

    return () => {
      eventBatcher.dispose();
      if (activeEventBatcher === eventBatcher) {
        activeEventBatcher = null;
      }
      offSession();
      offThreads();
      offWindows();
      offPrefs();
    };
  });
</script>

<svelte:window onkeydown={handleDetachedKeydown} />

<div class="detached-shell">
  <header class="topbar">
    <div class="heading">
      <span class="glyph" aria-hidden="true">↗</span>
      <span class="dot state-{displayStateClass}" aria-hidden="true"></span>
      <span class="pill">{badge}</span>
      <span class="title truncate" title={title}>{title}</span>
      {#if isWorker}
        <span class="worker-pill" title={workerId ? `Delegated worker ${workerId}` : 'Delegated child thread'}>
          ↳ {workerId ? `worker ${workerId}` : 'child'}
        </span>
      {/if}
      {#if parentThreadId}
        {#if model.rosterVersion >= 0 && !model.parentInfo}
          <span class="meta" title={`Parent thread ${parentThreadId} is closed`}>(parent closed)</span>
        {:else}
          <button
            type="button"
            class="parent-pill"
            title={model.parentDetachedWindow
              ? `Focus parent detached window (${parentLabel})`
              : `Focus parent thread in Main Window (${parentLabel})`}
            onclick={() => void handleJumpToParent()}
          >
            ↑ {parentLabel}
          </button>
        {/if}
      {/if}
      {#if session.branch}
        <span class="meta truncate" title={session.branch}>({session.branch})</span>
      {/if}
      <span class="state-label state-text-{displayStateClass}">{displayStateLabel}</span>
    </div>

    <div class="actions">
      <button
        type="button"
        class="action-btn"
        title="Bring Main Window to front"
        onclick={() => void handleFocusMain()}
      >
        Focus Main
      </button>
      <button
        type="button"
        class="action-btn accent"
        title="Re-dock thread into Main Window without stopping agent (Cmd/Ctrl+Shift+O)"
        disabled={actionBusy}
        onclick={() => void handleRedock()}
      >
        {redocking ? 'Re-docking…' : '↙ Re-dock'}
      </button>
      <button
        type="button"
        class="action-btn danger"
        title="Terminate ACP session and permanently close thread (Cmd/Ctrl+Shift+W)"
        disabled={actionBusy}
        onclick={() => void handleTerminate()}
      >
        {terminating ? 'Terminating…' : '✕ Terminate'}
      </button>
    </div>
  </header>

  {#if error}
    <div class="banner error" role="alert">
      <span class="truncate">[err] {error}</span>
      <button type="button" class="mini" onclick={() => (error = null)}>dismiss</button>
    </div>
  {/if}

  {#if model.terminated}
    <div class="banner warn" role="status">
      <span>[sys] Thread {threadId} was terminated. Closing window…</span>
    </div>
  {:else if model.closed}
    <div class="banner info" role="status">
      <span>[sys] Window re-docked to Main Window (ACP session stays alive).</span>
    </div>
  {/if}

  <main class="stage">
    <ChatCanvas
      {client}
      {threadId}
      thread={record}
      {agents}
      focused={!inactive}
      onUpdateSession={handleUpdateSession}
      onResumeThread={handleResumeThread}
      onRestartThread={handleRestartThread}
    />
  </main>

  <footer class="statusline">
    <div class="status-left">
      <span class="status-harness">
        [{badge}{#if session.model}{' '}· {session.model}{/if}]
      </span>
      {#if session.branch}
        <span>·</span>
        <span>{session.branch}</span>
      {/if}
      <span>·</span>
      <span class="truncate" title={session.cwd || record.info.cwd}>
        {session.cwd || record.info.cwd || '—'}
      </span>
      <span>·</span>
      <span class="status-state state-text-{displayStateClass}">{displayStateLabel}</span>
      <span>·</span>
      <span>perm: {session.permissionMode || 'ask'}</span>
    </div>
    <div class="status-right">
      <span>[detached:{windowId}]</span>
      <span>·</span>
      <span>Cmd/Ctrl+Shift+O re-dock</span>
      <span>·</span>
      <span>Cmd/Ctrl+Shift+W terminate</span>
    </div>
  </footer>
</div>

<style>
  .detached-shell {
    display: flex;
    flex-direction: column;
    height: 100%;
    width: 100%;
    background: var(--bg);
  }

  .topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 5px 10px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    min-width: 0;
  }

  .heading {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
    flex: 1;
  }

  .glyph {
    color: var(--accent);
    flex-shrink: 0;
  }

  .pill {
    color: var(--accent);
    font-size: 10px;
    border: 1px solid var(--border);
    padding: 0 4px;
    background: var(--bg);
    flex-shrink: 0;
    letter-spacing: 0.04em;
  }

  .worker-pill {
    color: var(--warn);
    font-size: 10px;
    border: 1px solid rgba(210, 153, 34, 0.45);
    background: rgba(210, 153, 34, 0.08);
    padding: 0 5px;
    flex-shrink: 0;
  }

  .parent-pill {
    color: var(--fg-muted);
    font-size: 10px;
    border: 1px solid var(--border);
    background: var(--bg);
    padding: 0 5px;
    max-width: 150px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .parent-pill:hover {
    border-color: var(--accent);
    color: var(--accent);
  }

  .title {
    font-weight: 600;
    font-size: 13px;
    color: var(--fg);
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .state-label {
    font-size: 11px;
    flex-shrink: 0;
  }

  .actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .action-btn {
    padding: 2px 8px;
    font-size: 11px;
  }

  .action-btn.accent:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  .action-btn.danger:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .mini {
    padding: 1px 6px;
    font-size: 11px;
  }

  .banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 10px;
    font-size: 12px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .banner.error {
    color: var(--err);
    background: rgba(248, 81, 73, 0.08);
    border-bottom-color: var(--err);
  }

  .banner.warn {
    color: var(--warn);
    background: rgba(210, 153, 34, 0.08);
    border-bottom-color: var(--warn);
  }

  .banner.info {
    color: var(--accent);
    background: rgba(88, 166, 255, 0.08);
    border-bottom-color: var(--accent);
  }

  .stage {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .statusline {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 4px 10px;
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
    gap: 7px;
    min-width: 0;
  }

  .status-right {
    flex-shrink: 0;
    font-size: 11px;
    color: var(--fg-dim);
  }

  .status-harness {
    color: var(--fg);
    flex-shrink: 0;
  }

  .status-state {
    flex-shrink: 0;
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.state-idle {
    background: var(--ok);
  }

  .dot.state-running,
  .dot.state-starting {
    background: var(--accent);
  }

  .dot.state-waiting-permission,
  .dot.state-recovering {
    background: var(--warn);
  }

  .dot.state-recovering {
    animation: detached-recovery-pulse 1.4s ease-in-out infinite;
  }

  @keyframes detached-recovery-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.35;
    }
  }

  .dot.state-error {
    background: var(--err);
  }

  .state-text-idle {
    color: var(--ok);
  }

  .state-text-running,
  .state-text-starting {
    color: var(--accent);
  }

  .state-text-waiting-permission,
  .state-text-recovering {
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
</style>
