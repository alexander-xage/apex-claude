<script lang="ts">
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import ChatCanvas from './ChatCanvas.svelte';
  import ContextMenu from './ContextMenu.svelte';
  import {
    copyText,
    isEditableTarget,
    openContextMenu,
    type ContextMenuItem,
  } from './contextMenu';
  import LauncherPane from './LauncherPane.svelte';
  import { applyUIPrefsToDocument, defaultUIPrefs } from './prefs';
  import type { SessionState } from './stream';
  import {
    applyThreadRoster,
    applyThreadSnapshot,
    createInitialThreadsState,
    createSessionEventBatcher,
    routeSessionEvents,
    updateThreadSession,
    upsertThreadInfo,
    type SessionEventBatcher,
    type ThreadsState,
  } from './threads';
  import type {
    AgentInfo,
    ModelRepositorySnapshot,
    QuickLaunchOptions,
    UIPrefs,
    Workspace,
  } from './types';

  interface Props {
    windowId: string;
    client: BackendClient;
  }

  let { windowId, client }: Props = $props();

  let isMac = typeof navigator !== 'undefined' && /Mac/i.test(navigator.platform || navigator.userAgent);
  let workspaces = $state<Workspace[]>([]);
  let activeWorkspaceId = $state('');
  let agents = $state<AgentInfo[]>([]);
  let modelRepo = $state<ModelRepositorySnapshot | null>(null);
  let threads = $state<ThreadsState>(createInitialThreadsState());
  let activeThreadId = $state<string | null>(null);
  let uiPrefs = $state<UIPrefs>(defaultUIPrefs());
  let error = $state<string | null>(null);
  let activeEventBatcher: SessionEventBatcher | null = null;

  let activeThread = $derived(activeThreadId ? (threads.byId[activeThreadId] ?? null) : null);
  let title = $derived(activeThread?.info.title ?? 'New Tab');
  let badge = $derived(
    activeThread
      ? harnessBadge(activeThread.session.harness || activeThread.info.harness || 'agy', agents)
      : '',
  );

  async function ensureHydrated(tid: string): Promise<void> {
    if (!tid || threads.byId[tid]?.hydrated) return;
    try {
      const snap = await client.getThreadSnapshot(tid);
      activeEventBatcher?.flush();
      threads = applyThreadSnapshot(threads, snap, new Set([tid]), new Set([tid]));
    } catch (err) {
      error = formatError(err);
    }
  }

  async function load(): Promise<void> {
    error = null;
    try {
      const [wsList, agentList, roster, ui, modelsSnap] = await Promise.all([
        client.listWorkspaces(),
        client.listAgents().catch(() => [] as AgentInfo[]),
        client.listThreads(),
        client.getUIState().catch(() => null),
        client.listModels().catch(() => null),
      ]);
      if (modelsSnap) {
        modelRepo = modelsSnap;
      }
      workspaces = wsList;
      if (ui) {
        uiPrefs = ui.prefs;
        applyUIPrefsToDocument(uiPrefs);
        if (ui.activeWorkspaceId && wsList.some((w) => w.id === ui.activeWorkspaceId)) {
          activeWorkspaceId = ui.activeWorkspaceId;
        }
      }
      if (!activeWorkspaceId && wsList.length > 0) {
        activeWorkspaceId = wsList[0].id;
      }
      agents = agentList;
      threads = applyThreadRoster(threads, roster).state;
    } catch (err) {
      error = formatError(err);
    }
  }

  const pendingInitialPrompts = new Map<string, string>();

  $effect(() => {
    for (const [tid, text] of pendingInitialPrompts) {
      const rec = threads.byId[tid];
      if (!rec) continue;
      if (rec.session.runState === 'idle') {
        pendingInitialPrompts.delete(tid);
        void client.sendPrompt(tid, text).catch((err) => {
          error = formatError(err);
        });
      } else if (rec.session.runState === 'error' || rec.session.runState === 'stopped') {
        pendingInitialPrompts.delete(tid);
      }
    }
  });

  async function handleQuickLaunch(_paneId: string, opts: QuickLaunchOptions): Promise<void> {
    error = null;
    const info = await client.createThread({
      workspaceId: opts.workspaceId,
      scratch: opts.scratch,
      harness: opts.harness,
      model: opts.model,
      effort: opts.effort,
    });
    if (opts.initialPrompt) {
      pendingInitialPrompts.set(info.threadId, opts.initialPrompt);
    }
    threads = upsertThreadInfo(threads, info);
    activeThreadId = info.threadId;
    void ensureHydrated(info.threadId);
  }

  function handleOpenThread(_paneId: string, tid: string): void {
    activeThreadId = tid;
    void ensureHydrated(tid);
  }

  async function handleResume(tid: string): Promise<void> {
    const info = await client.resumeThread(tid);
    threads = upsertThreadInfo(threads, info);
    void ensureHydrated(tid);
  }

  async function handleRestart(tid: string): Promise<void> {
    const info = await client.restartThread(tid);
    threads = upsertThreadInfo(threads, info);
    void ensureHydrated(tid);
  }

  async function handleArchiveThread(tid: string): Promise<void> {
    await client.archiveThread(tid);
    if (activeThreadId === tid) {
      activeThreadId = null;
    }
  }

  async function handleCloseThread(tid: string): Promise<void> {
    await client.closeThread(tid);
    if (activeThreadId === tid) {
      activeThreadId = null;
    }
  }

  function handleUpdateSession(tid: string, updater: (s: SessionState) => SessionState): void {
    threads = updateThreadSession(threads, tid, updater);
  }

  $effect(() => {
    document.title = `${title} — ApexCode`;
  });

  $effect(() => {
    const batcher = createSessionEventBatcher({
      onFlush: (batch) => {
        const focus = activeThreadId ? new Set([activeThreadId]) : new Set<string>();
        threads = routeSessionEvents(threads, batch, focus, focus);
      },
    });
    activeEventBatcher = batcher;

    const offSession = client.onSessionEvent((ev) => batcher.push(ev));
    const offThreads = client.onThreadsChanged((roster) => {
      batcher.flush();
      const applied = applyThreadRoster(threads, roster);
      threads = applied.state;
      if (activeThreadId && !(activeThreadId in threads.byId)) {
        activeThreadId = null;
      }
    });
    const offWorkspaces = client.onWorkspacesChanged((wsList) => {
      workspaces = wsList;
      if (!activeWorkspaceId && wsList.length > 0) activeWorkspaceId = wsList[0].id;
    });
    const offPrefs = client.onUIPrefsChanged((prefs) => {
      uiPrefs = prefs;
      applyUIPrefsToDocument(prefs);
    });
    const offModels = client.onModelsChanged((repo) => {
      modelRepo = repo;
    });

    void load();
    return () => {
      batcher.dispose();
      activeEventBatcher = null;
      offSession();
      offThreads();
      offWorkspaces();
      offPrefs();
      offModels();
    };
  });

  function handleWindowContextMenu(event: MouseEvent): void {
    if (isEditableTarget(event.target)) return;
    const items: ContextMenuItem[] = [];
    const sel = typeof window !== 'undefined' ? window.getSelection()?.toString() ?? '' : '';
    if (sel.trim().length > 0) {
      items.push(
        { label: 'Copy Selection', action: () => copyText(sel) },
        { kind: 'separator' },
      );
    }
    if (activeThreadId && activeThread) {
      const tid = activeThreadId;
      const runState = activeThread.session.runState;
      items.push(
        {
          label: 'New Tab',
          action: () => {
            activeThreadId = null;
          },
        },
        {
          label: runState === 'stopped' || runState === 'error' ? 'Resume Thread' : 'Restart Thread',
          action: () => {
            if (runState === 'stopped' || runState === 'error') {
              void handleResume(tid);
            } else {
              void handleRestart(tid);
            }
          },
        },
        {
          label: 'Copy Thread ID',
          action: () => copyText(tid),
        },
        { kind: 'separator' },
      );
    }
    items.push({
      label: 'Close Window',
      danger: true,
      action: () => void client.closeWindow(windowId),
    });
    openContextMenu(event, items);
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="secondary-shell" oncontextmenu={handleWindowContextMenu}>
  <header class="topbar" class:mac-inset={isMac}>
    <div class="heading">
      {#if activeThread}
        <span class="dot state-{activeThread.session.runState}" aria-hidden="true"></span>
        <span class="pill">{badge}</span>
      {/if}
      <span class="title truncate">{title}</span>
    </div>
    <div class="hint">
      {#if activeThread}
        <button type="button" class="link-btn" onclick={() => (activeThreadId = null)}>New Tab</button>
      {/if}
    </div>
  </header>

  {#if error}
    <div class="error-bar" role="alert">
      <span class="truncate">[err] {error}</span>
      <button type="button" onclick={() => (error = null)}>dismiss</button>
    </div>
  {/if}

  <main class="stage">
    {#if activeThreadId && activeThread}
      <ChatCanvas
        {client}
        threadId={activeThreadId}
        thread={activeThread}
        {agents}
        focused={true}
        showSystemLogs={Boolean(uiPrefs.showSystemLogs)}
        minimalChrome={true}
        onUpdateSession={handleUpdateSession}
        onResumeThread={handleResume}
        onRestartThread={handleRestart}
        onArchiveThread={handleArchiveThread}
      />
    {:else}
      <LauncherPane
        paneId={windowId}
        {workspaces}
        {activeWorkspaceId}
        {threads}
        {agents}
        defaultHarness={uiPrefs.defaultHarness}
        acpPrefs={uiPrefs.acpPrefs}
        {modelRepo}
        onSelectWorkspace={(id) => (activeWorkspaceId = id)}
        onOpenThreadInPane={handleOpenThread}
        onQuickLaunchInPane={handleQuickLaunch}
        onArchiveThread={handleArchiveThread}
        onCloseThread={handleCloseThread}
      />
    {/if}
  </main>
</div>

<ContextMenu />

<style>
  .secondary-shell {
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
    padding: 0 12px;
    height: var(--topbar-min-height, 38px);
    min-height: var(--topbar-min-height, 38px);
    max-height: var(--topbar-min-height, 38px);
    font-size: var(--topbar-font-size, 12px);
    overflow: hidden;
    min-width: 280px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    --wails-draggable: drag;
  }

  .topbar.mac-inset {
    padding-left: var(--mac-traffic-inset, 84px);
  }

  .heading {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
    flex: 1;
  }

  .title {
    font-weight: 600;
    font-size: 12px;
  }

  .pill {
    font-size: 10px;
    border: 1px solid var(--border);
    padding: 0 4px;
    color: var(--accent);
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--fg-dim);
  }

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

  .hint {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .link-btn {
    --wails-draggable: no-drag;
    font-size: 11px;
    padding: 1px 6px;
  }

  .stage {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .error-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    border-bottom: 1px solid var(--err);
    color: var(--err);
    padding: 4px 10px;
    background: rgba(248, 81, 73, 0.08);
    font-size: 12px;
    flex-shrink: 0;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
