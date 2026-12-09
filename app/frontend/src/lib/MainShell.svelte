<script lang="ts">
  import { formatLedgerId } from './apex';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import CommandPalette from './CommandPalette.svelte';
  import { resolveLayoutShortcut } from './commands';
  import {
    applyRedockEvent,
    detachedWindowByThreadId,
    pruneDetachedFromLayout,
  } from './detached';
  import HarnessHealthModal from './HarnessHealthModal.svelte';
  import {
    activateTab,
    closePane,
    closeTab,
    createInitialLayout,
    cycleTab,
    dropThreadOnPane,
    focusDirection,
    focusOrOpenTab,
    focusOrOpenThread,
    getActivePane,
    getActiveTab,
    getActiveThreadId,
    getVisibleThreadIds,
    hydrateLayout,
    ledgerTab,
    listLeaves,
    openThreadInPane,
    pruneThread,
    serializeLayout,
    setActivePane,
    setSplitRatio,
    splitPane,
    swapActiveWithNext,
    swapPanes,
    toggleZoom,
    workerDiffTab,
    type DropZone,
    type LayoutState,
    type SplitDirection,
  } from './layout';
  import {
    buildPaletteItems,
    type PaletteAction,
    type PaletteLedgerEntry,
  } from './palette';
  import PaneTree from './PaneTree.svelte';
  import {
    applyUIPrefsToDocument,
    clampFontSize,
    clampUIScale,
    DEFAULT_FONT_SIZE,
    DEFAULT_UI_SCALE,
    defaultUIPrefs,
    normalizeUIPrefsValue,
    stepUIScale,
  } from './prefs';
  import Sidebar from './Sidebar.svelte';
  import type { SessionState } from './stream';
  import {
    applyThreadRoster,
    applyThreadSnapshot,
    clearUnreadA2AForFocused,
    clearUnreadForVisible,
    createInitialThreadsState,
    createSessionEventBatcher,
    removeThread,
    routeSessionEvents,
    updateThreadSession,
    upsertThreadInfo,
    type SessionEventBatcher,
    type ThreadsState,
  } from './threads';
  import type {
    AddWorkspaceRequest,
    AgentInfo,
    ApexChangedEvent,
    CreateThreadRequest,
    UIPrefs,
    UIState,
    WindowInfo,
    Workspace,
  } from './types';

  interface Props {
    client: BackendClient;
  }

  let { client }: Props = $props();

  let workspaces = $state<Workspace[]>([]);
  let activeWorkspaceId = $state('');
  let workspaceError = $state<string | null>(null);
  let agents = $state<AgentInfo[]>([]);
  let windows = $state<WindowInfo[]>([]);
  let threads = $state<ThreadsState>(createInitialThreadsState());
  let layout = $state<LayoutState>(createInitialLayout());

  let newWindowTitle = $state('');
  let loading = $state(true);
  let windowBusy = $state(false);
  let globalError = $state<string | null>(null);
  let apexRevision = $state(0);
  let lastApexEvent = $state<ApexChangedEvent | null>(null);
  let focusRefreshTick = $state(0);

  // CP6 persistence, palette & health/appearance state
  let uiPrefs = $state<UIPrefs>(defaultUIPrefs());
  let layoutHydrated = $state(false);
  let paletteOpen = $state(false);
  let healthOpen = $state(false);
  let paletteLedgerEntries = $state<PaletteLedgerEntry[]>([]);
  let paletteLedgerLoading = $state(false);
  let paletteLedgerCacheKey = '';
  let paletteLedgerSeq = 0;

  let lastSavedLayoutJson = '';
  let pendingLayoutJson: string | null = null;
  let layoutSaveTimer: ReturnType<typeof setTimeout> | null = null;
  const LAYOUT_SAVE_DEBOUNCE_MS = 300;

  const hydratingIds = new Set<string>();
  const detachingIds = new Set<string>();
  let activeEventBatcher: SessionEventBatcher | null = null;

  let visibleThreadIds = $derived(getVisibleThreadIds(layout));
  let detachedWindows = $derived(detachedWindowByThreadId(windows));
  let activeTab = $derived(getActiveTab(layout));
  let activeThreadId = $derived(getActiveThreadId(layout));
  let activeThread = $derived(activeThreadId ? (threads.byId[activeThreadId] ?? null) : null);
  let activeWorkspace = $derived(
    workspaces.find((w) => w.id === activeWorkspaceId) ?? workspaces[0] ?? null,
  );
  let paneCount = $derived(listLeaves(layout.root).length);
  let modalOpen = $derived(paletteOpen || healthOpen);
  let paletteItems = $derived(
    buildPaletteItems({
      workspaces,
      activeWorkspaceId,
      threads,
      agents,
      ledgerEntries: paletteLedgerEntries,
      prefs: uiPrefs,
    }),
  );

  function getSuppressedUnreadIds(): Set<string> {
    const ids = getVisibleThreadIds(layout);
    for (const win of windows) {
      if (win.kind === 'detached' && win.threadId) {
        ids.add(win.threadId);
      }
    }
    return ids;
  }

  function getFocusedThreadIds(): Set<string> {
    const ids = new Set<string>();
    const activeTid = getActiveThreadId(layout);
    if (activeTid) {
      ids.add(activeTid);
    }
    for (const win of windows) {
      if (win.kind === 'detached' && win.threadId) {
        ids.add(win.threadId);
      }
    }
    return ids;
  }

  function syncActiveWorkspace(nextList: Workspace[]): void {
    if (nextList.length === 0) {
      activeWorkspaceId = '';
      return;
    }
    if (!nextList.some((w) => w.id === activeWorkspaceId)) {
      activeWorkspaceId = nextList[0].id;
    }
  }

  async function ensureHydrated(threadId: string): Promise<void> {
    if (!threadId || hydratingIds.has(threadId)) return;
    const rec = threads.byId[threadId];
    if (rec?.hydrated) return;

    hydratingIds.add(threadId);
    try {
      const snapshot = await client.getThreadSnapshot(threadId);
      activeEventBatcher?.flush();
      threads = applyThreadSnapshot(
        threads,
        snapshot,
        getSuppressedUnreadIds(),
        getFocusedThreadIds(),
      );
    } catch (err) {
      globalError = formatError(err);
    } finally {
      hydratingIds.delete(threadId);
    }
  }

  function flushPendingLayoutSave(): void {
    if (layoutSaveTimer) {
      clearTimeout(layoutSaveTimer);
      layoutSaveTimer = null;
    }
    if (!layoutHydrated || pendingLayoutJson === null) {
      return;
    }
    const json = pendingLayoutJson;
    pendingLayoutJson = null;
    if (json === lastSavedLayoutJson) {
      return;
    }
    lastSavedLayoutJson = json;
    void client.saveLayout(json).catch(() => {});
  }

  function handleUpdateUIPrefs(next: UIPrefs): void {
    const normalized = normalizeUIPrefsValue(next);
    uiPrefs = normalized;
    applyUIPrefsToDocument(normalized);
    void client.saveUIPrefs(normalized).catch((err) => {
      globalError = formatError(err);
    });
  }

  function handleSelectWorkspace(id: string): void {
    if (activeWorkspaceId === id) return;
    activeWorkspaceId = id;
    void client.setActiveWorkspace(id).catch(() => {});
  }

  async function refreshPaletteLedger(): Promise<void> {
    const ws = activeWorkspace;
    const cacheKey = `${ws?.id ?? ''}:${apexRevision}`;
    if (!ws) {
      paletteLedgerEntries = [];
      paletteLedgerCacheKey = cacheKey;
      return;
    }
    if (cacheKey === paletteLedgerCacheKey) {
      return;
    }
    const repoPaths =
      ws.repos.length > 0 ? ws.repos.map((r) => ({ path: r.path, name: r.name })) : ws.roots.map((p) => ({ path: p, name: p.split('/').pop() || p }));

    const seq = ++paletteLedgerSeq;
    paletteLedgerLoading = true;
    try {
      const entries: PaletteLedgerEntry[] = [];
      for (const repo of repoPaths) {
        let overview;
        try {
          overview = await client.getRepoOverview(repo.path);
        } catch {
          continue;
        }
        if (seq !== paletteLedgerSeq) return;
        if (!overview.hasApex) continue;
        for (const agentLedger of overview.agents) {
          try {
            const list = await client.listLedgerItems(overview.root || repo.path, agentLedger.agent);
            if (seq !== paletteLedgerSeq) return;
            for (const item of list.items) {
              if (item.status !== 'closed') {
                entries.push({
                  repoPath: overview.root || repo.path,
                  repoName: overview.name || repo.name,
                  agent: agentLedger.agent,
                  item,
                });
              }
            }
          } catch {
            // Skip unreadable agent ledgers.
          }
        }
      }
      if (seq !== paletteLedgerSeq) return;
      paletteLedgerEntries = entries;
      paletteLedgerCacheKey = cacheKey;
    } finally {
      if (seq === paletteLedgerSeq) {
        paletteLedgerLoading = false;
      }
    }
  }

  async function refreshAll(): Promise<void> {
    loading = true;
    globalError = null;
    try {
      const isInitialHydration = !layoutHydrated;
      const [wsList, agentList, roster, winList, uiState] = await Promise.all([
        client.listWorkspaces(),
        client.listAgents().catch(() => [] as AgentInfo[]),
        client.listThreads(),
        client.listWindows().catch(() => [] as WindowInfo[]),
        isInitialHydration
          ? client.getUIState().catch(
              (): UIState => ({
                activeWorkspaceId: '',
                layoutJson: '',
                prefs: defaultUIPrefs(),
              }),
            )
          : Promise.resolve(null),
      ]);
      workspaces = wsList;
      if (uiState) {
        uiPrefs = uiState.prefs;
        applyUIPrefsToDocument(uiPrefs);
        if (
          uiState.activeWorkspaceId &&
          wsList.some((w) => w.id === uiState.activeWorkspaceId)
        ) {
          activeWorkspaceId = uiState.activeWorkspaceId;
        }
      }
      syncActiveWorkspace(wsList);
      agents = agentList;
      windows = winList;

      activeEventBatcher?.flush();
      const applied = applyThreadRoster(threads, roster);
      threads = applied.state;

      if (isInitialHydration) {
        const validThreadIds = new Set(threads.order);
        const validWorkspaceRoots = new Set<string>();
        for (const ws of wsList) {
          for (const root of ws.roots) {
            if (root) validWorkspaceRoots.add(root);
          }
          for (const repo of ws.repos) {
            if (repo.path) validWorkspaceRoots.add(repo.path);
          }
        }
        const hydrated = hydrateLayout(
          uiState?.layoutJson ?? '',
          validThreadIds,
          validWorkspaceRoots,
        );
        layout = pruneDetachedFromLayout(hydrated.layout, winList);
      } else {
        for (const droppedId of applied.droppedIds) {
          layout = pruneThread(layout, droppedId);
        }
        layout = pruneDetachedFromLayout(layout, winList);
      }

      // If starting with an empty single pane and existing roster threads, open the first docked thread.
      const leaves = listLeaves(layout.root);
      const detachedMap = detachedWindowByThreadId(winList);
      if (leaves.length === 1 && leaves[0].tabs.length === 0 && threads.order.length > 0) {
        const firstDocked = threads.order.find((id) => !detachedMap.has(id));
        if (firstDocked) {
          layout = openThreadInPane(layout, leaves[0].id, firstDocked);
        }
      }

      if (isInitialHydration) {
        lastSavedLayoutJson = serializeLayout(layout);
        pendingLayoutJson = null;
        layoutHydrated = true;
      }
    } catch (err) {
      globalError = formatError(err);
    } finally {
      loading = false;
    }
  }

  // Subscribe first, then hydrate baseline (race-free ordering).
  // Rapid chunk events are batched via requestAnimationFrame so 8+ streaming panes stay smooth.
  $effect(() => {
    const eventBatcher = createSessionEventBatcher({
      onFlush: (batch) => {
        threads = routeSessionEvents(
          threads,
          batch,
          getSuppressedUnreadIds(),
          getFocusedThreadIds(),
        );
      },
    });
    activeEventBatcher = eventBatcher;

    const offSession = client.onSessionEvent((ev) => {
      eventBatcher.push(ev);
    });
    const offThreads = client.onThreadsChanged((roster) => {
      eventBatcher.flush();
      const applied = applyThreadRoster(threads, roster);
      threads = applied.state;
      for (const droppedId of applied.droppedIds) {
        layout = pruneThread(layout, droppedId);
      }
    });
    const offWorkspaces = client.onWorkspacesChanged((wsList) => {
      workspaces = wsList;
      syncActiveWorkspace(wsList);
    });
    const offWindows = client.onWindowsChanged((winList) => {
      windows = winList;
      layout = pruneDetachedFromLayout(layout, winList);
    });
    const offRedocked = client.onWindowRedocked((ev) => {
      layout = applyRedockEvent(layout, threads, ev);
    });
    const offApex = client.onApexChanged((ev) => {
      lastApexEvent = ev;
      apexRevision += 1;
    });
    const offPrefs = client.onUIPrefsChanged((prefs) => {
      uiPrefs = prefs;
      applyUIPrefsToDocument(prefs);
    });

    const onWindowFocus = (): void => {
      focusRefreshTick += 1;
    };
    const onPageHide = (): void => {
      flushPendingLayoutSave();
    };
    window.addEventListener('focus', onWindowFocus);
    window.addEventListener('beforeunload', onPageHide);
    window.addEventListener('pagehide', onPageHide);

    void refreshAll();

    return () => {
      flushPendingLayoutSave();
      eventBatcher.dispose();
      if (activeEventBatcher === eventBatcher) {
        activeEventBatcher = null;
      }
      offSession();
      offThreads();
      offWorkspaces();
      offWindows();
      offRedocked();
      offApex();
      offPrefs();
      window.removeEventListener('focus', onWindowFocus);
      window.removeEventListener('beforeunload', onPageHide);
      window.removeEventListener('pagehide', onPageHide);
    };
  });

  // Debounce-save layout mutations strictly after initial hydration completes so an empty
  // initial layout never overwrites a persisted one.
  $effect(() => {
    if (!layoutHydrated) {
      return;
    }
    const json = serializeLayout(layout);
    if (json === lastSavedLayoutJson) {
      return;
    }
    pendingLayoutJson = json;
    if (layoutSaveTimer) {
      clearTimeout(layoutSaveTimer);
    }
    layoutSaveTimer = setTimeout(() => {
      flushPendingLayoutSave();
    }, LAYOUT_SAVE_DEBOUNCE_MS);
  });

  // Load active workspace's ledger items when Command Palette opens.
  $effect(() => {
    if (paletteOpen) {
      void refreshPaletteLedger();
    }
  });

  // Clear unread indicators (visible panes + detached windows), clear A2A pulse on focus,
  // and hydrate snapshots for visible panes.
  $effect(() => {
    const visible = visibleThreadIds;
    const activeTid = activeThreadId;
    const suppressed = new Set(visible);
    const focused = new Set<string>();
    if (activeTid) {
      focused.add(activeTid);
    }
    for (const tid of detachedWindows.keys()) {
      suppressed.add(tid);
      focused.add(tid);
    }
    let nextThreads = clearUnreadForVisible(threads, suppressed);
    nextThreads = clearUnreadA2AForFocused(nextThreads, focused);
    if (nextThreads !== threads) {
      threads = nextThreads;
    }
    for (const tid of visible) {
      const rec = threads.byId[tid];
      if (rec && !rec.hydrated && !hydratingIds.has(tid)) {
        void ensureHydrated(tid);
      }
    }
  });

  // --- Workspace handlers ---

  async function handleAddWorkspace(req: AddWorkspaceRequest): Promise<boolean> {
    workspaceError = null;
    try {
      const created = await client.addWorkspace(req);
      activeWorkspaceId = created.id;
      void client.setActiveWorkspace(created.id).catch(() => {});
      if (!workspaces.some((w) => w.id === created.id)) {
        workspaces = [...workspaces, created];
      }
      return true;
    } catch (err) {
      workspaceError = formatError(err);
      return false;
    }
  }

  async function handleRemoveWorkspace(id: string): Promise<void> {
    workspaceError = null;
    try {
      await client.removeWorkspace(id);
    } catch (err) {
      workspaceError = formatError(err);
    }
  }

  async function handlePinWorkspace(id: string, pinned: boolean): Promise<void> {
    workspaceError = null;
    try {
      await client.pinWorkspace(id, pinned);
    } catch (err) {
      workspaceError = formatError(err);
    }
  }

  // --- Thread handlers ---

  async function handleLaunchThread(
    req: CreateThreadRequest,
    mode: 'active' | 'split',
  ): Promise<boolean> {
    globalError = null;
    try {
      const info = await client.createThread(req);
      threads = upsertThreadInfo(threads, info);
      if (mode === 'split') {
        layout = splitPane(layout, layout.activePaneId, 'horizontal', {
          threadId: info.threadId,
        });
      } else {
        layout = openThreadInPane(layout, layout.activePaneId, info.threadId);
      }
      void ensureHydrated(info.threadId);
      return true;
    } catch (err) {
      globalError = formatError(err);
      throw err;
    }
  }

  async function handleQuickLaunchInPane(
    paneId: string,
    harness: string,
    workspaceId: string,
  ): Promise<void> {
    globalError = null;
    try {
      const info = await client.createThread({ workspaceId, harness });
      threads = upsertThreadInfo(threads, info);
      layout = openThreadInPane(layout, paneId, info.threadId);
      void ensureHydrated(info.threadId);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleResumeThread(threadId: string): Promise<void> {
    globalError = null;
    const info = await client.resumeThread(threadId);
    threads = upsertThreadInfo(threads, info);
    if (!threads.byId[threadId]?.hydrated) {
      void ensureHydrated(threadId);
    }
  }

  async function handleRestartThread(threadId: string): Promise<void> {
    globalError = null;
    const info = await client.restartThread(threadId);
    threads = upsertThreadInfo(threads, info);
    if (!threads.byId[threadId]?.hydrated) {
      void ensureHydrated(threadId);
    }
  }

  async function handleCloseThread(threadId: string): Promise<void> {
    globalError = null;
    try {
      await client.closeThread(threadId);
      threads = removeThread(threads, threadId);
      layout = pruneThread(layout, threadId);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  function handleUpdateSession(
    threadId: string,
    updater: (session: SessionState) => SessionState,
  ): void {
    threads = updateThreadSession(threads, threadId, updater);
  }

  // --- Pane layout handlers ---

  function handleFocusPane(paneId: string): void {
    layout = setActivePane(layout, paneId);
  }

  function handleFocusThread(threadId: string): void {
    if (detachedWindows.has(threadId)) {
      void handleFocusDetachedThread(threadId);
      return;
    }
    layout = focusOrOpenThread(layout, threadId);
  }

  function handleSplitOpenThread(threadId: string): void {
    if (detachedWindows.has(threadId)) {
      void handleFocusDetachedThread(threadId);
      return;
    }
    layout = splitPane(layout, layout.activePaneId, 'horizontal', { threadId });
  }

  async function handleDetachThread(threadId: string): Promise<void> {
    if (!threadId || detachingIds.has(threadId)) return;
    detachingIds.add(threadId);
    globalError = null;
    try {
      await client.detachThread(threadId);
      // Prune only after DetachThread succeeds so a failed detach never drops the tab.
      layout = pruneThread(layout, threadId);
    } catch (err) {
      globalError = formatError(err);
    } finally {
      detachingIds.delete(threadId);
    }
  }

  async function handleRedockThread(threadId: string): Promise<void> {
    if (!threadId) return;
    globalError = null;
    try {
      await client.redockThread(threadId);
      if (threadId in threads.byId) {
        layout = focusOrOpenThread(layout, threadId);
      }
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleFocusDetachedThread(threadId: string): Promise<void> {
    if (!threadId) return;
    globalError = null;
    try {
      await client.focusThreadWindow(threadId);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  function handleActivateTab(paneId: string, threadId: string): void {
    layout = activateTab(layout, paneId, threadId);
  }

  function handleCloseTab(paneId: string, threadId: string): void {
    layout = closeTab(layout, paneId, threadId);
  }

  function handleClosePane(paneId: string): void {
    layout = closePane(layout, paneId);
  }

  function handleSplitPane(paneId: string, direction: SplitDirection): void {
    layout = splitPane(layout, paneId, direction);
  }

  function handleResizeSplit(splitId: string, ratio: number): void {
    layout = setSplitRatio(layout, splitId, ratio);
  }

  function handleSwapPane(paneId: string): void {
    const leaves = listLeaves(layout.root);
    if (leaves.length < 2) return;
    const idx = leaves.findIndex((leaf) => leaf.id === paneId);
    if (idx < 0) return;
    const target = leaves[(idx + 1) % leaves.length];
    layout = swapPanes(layout, paneId, target.id);
  }

  function handleToggleZoom(paneId: string): void {
    layout = toggleZoom(layout, paneId);
  }

  function handleDropThread(paneId: string, threadId: string, zone: DropZone): void {
    if (detachedWindows.has(threadId)) return;
    layout = dropThreadOnPane(layout, paneId, threadId, zone);
  }

  // --- Apex inspectable pane handlers (CP4) ---

  function handleOpenLedger(
    repoRoot: string,
    agent: string,
    itemId: number,
    mode: 'active' | 'split',
    label?: string,
  ): void {
    const tab = ledgerTab(repoRoot, agent, itemId, label);
    if (mode === 'split') {
      layout = splitPane(layout, layout.activePaneId, 'horizontal', { tab });
    } else {
      layout = focusOrOpenTab(layout, tab);
    }
  }

  function handleOpenWorkerDiff(
    repoRoot: string,
    workerId: string,
    mode: 'active' | 'split',
    label?: string,
  ): void {
    const tab = workerDiffTab(repoRoot, workerId, label);
    if (mode === 'split') {
      layout = splitPane(layout, layout.activePaneId, 'horizontal', { tab });
    } else {
      layout = focusOrOpenTab(layout, tab);
    }
  }

  function handleUpdateTabLabel(tabId: string, label: string): void {
    const existing = layout.tabsById?.[tabId];
    if (!existing || existing.kind === 'thread' || existing.label === label) {
      return;
    }
    layout = {
      ...layout,
      tabsById: {
        ...(layout.tabsById ?? {}),
        [tabId]: { ...existing, label },
      },
    };
  }

  // --- Window handlers (CP0/CP1) ---

  async function handleSpawnWindow(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (windowBusy) return;
    windowBusy = true;
    globalError = null;
    try {
      await client.spawnSecondaryWindow(newWindowTitle.trim());
      newWindowTitle = '';
      windows = await client.listWindows();
    } catch (err) {
      globalError = formatError(err);
    } finally {
      windowBusy = false;
    }
  }

  async function handleFocusWindow(id: string): Promise<void> {
    globalError = null;
    try {
      await client.focusWindow(id);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleCloseWindow(id: string): Promise<void> {
    globalError = null;
    try {
      await client.closeWindow(id);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  // --- Command palette action dispatcher ---

  function handlePaletteAction(action: PaletteAction): void {
    switch (action.kind) {
      case 'switch-workspace':
        handleSelectWorkspace(action.workspaceId);
        return;
      case 'launch-thread':
        void handleLaunchThread(
          { workspaceId: action.workspaceId, harness: action.harness },
          'active',
        ).catch(() => {});
        return;
      case 'focus-thread':
        handleFocusThread(action.threadId);
        return;
      case 'resume-thread':
        handleFocusThread(action.threadId);
        void handleResumeThread(action.threadId).catch((err) => {
          globalError = formatError(err);
        });
        return;
      case 'open-ledger':
        handleOpenLedger(action.repoPath, action.agent, action.itemId, 'active', action.label);
        return;
      case 'set-theme':
        handleUpdateUIPrefs({ ...uiPrefs, theme: action.theme });
        return;
      case 'adjust-font':
        handleUpdateUIPrefs({
          ...uiPrefs,
          fontSize: clampFontSize(uiPrefs.fontSize + action.delta),
        });
        return;
      case 'reset-font':
        handleUpdateUIPrefs({ ...uiPrefs, fontSize: DEFAULT_FONT_SIZE });
        return;
      case 'adjust-scale':
        handleUpdateUIPrefs({
          ...uiPrefs,
          uiScale: stepUIScale(uiPrefs.uiScale, action.direction),
        });
        return;
      case 'set-scale':
        handleUpdateUIPrefs({ ...uiPrefs, uiScale: clampUIScale(action.scale) });
        return;
      case 'reset-scale':
        handleUpdateUIPrefs({ ...uiPrefs, uiScale: DEFAULT_UI_SCALE });
        return;
      case 'open-health':
        healthOpen = true;
        return;
    }
  }

  // --- Global pane keyboard shortcuts ---

  function handleShellKeydown(event: KeyboardEvent): void {
    const shortcut = resolveLayoutShortcut(event);
    if (!shortcut) return;

    if (shortcut.kind === 'open_palette') {
      event.preventDefault();
      healthOpen = false;
      paletteOpen = !paletteOpen;
      return;
    }

    if (shortcut.kind === 'zoom_in') {
      event.preventDefault();
      handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, 1) });
      return;
    }

    if (shortcut.kind === 'zoom_out') {
      event.preventDefault();
      handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, -1) });
      return;
    }

    if (shortcut.kind === 'zoom_reset') {
      event.preventDefault();
      handleUpdateUIPrefs({ ...uiPrefs, uiScale: DEFAULT_UI_SCALE });
      return;
    }

    if (modalOpen) {
      return;
    }

    event.preventDefault();
    switch (shortcut.kind) {
      case 'focus':
        layout = focusDirection(layout, shortcut.direction);
        return;
      case 'split':
        layout = splitPane(layout, layout.activePaneId, shortcut.direction);
        return;
      case 'toggle_zoom':
        layout = toggleZoom(layout);
        return;
      case 'cycle_tab':
        layout = cycleTab(layout, layout.activePaneId, shortcut.delta);
        return;
      case 'close_tab': {
        const active = getActivePane(layout);
        if (active.activeTabId) {
          layout = closeTab(layout, active.id, active.activeTabId);
        } else if (paneCount > 1) {
          layout = closePane(layout, active.id);
        }
        return;
      }
      case 'swap_next':
        layout = swapActiveWithNext(layout);
        return;
      case 'detach_active':
        if (activeThreadId) {
          void handleDetachThread(activeThreadId);
        }
        return;
    }
  }
</script>

<svelte:window onkeydown={handleShellKeydown} />

<div class="shell">
  <header class="topbar">
    <div class="brand">
      <span class="dot ok" aria-hidden="true"></span>
      <span class="title">ApexCode</span>
      <span class="badge">[main]</span>
      {#if layout.zoomedPaneId}
        <button
          type="button"
          class="zoom-pill"
          onclick={() => (layout = toggleZoom(layout, layout.zoomedPaneId ?? undefined))}
          title="Click or press Cmd/Ctrl+Shift+Enter to unzoom"
        >
          ZOOMED ({layout.zoomedPaneId}) ⤡
        </button>
      {/if}
    </div>

    <form class="spawn-form" onsubmit={handleSpawnWindow}>
      <button
        type="button"
        class="topbar-btn"
        title="Command Palette (Cmd/Ctrl+K)"
        onclick={() => {
          healthOpen = false;
          paletteOpen = true;
        }}
      >
        ⌘K Palette
      </button>
      <button
        type="button"
        class="topbar-btn"
        title="Harness Health, Theme & Font Size"
        onclick={() => {
          paletteOpen = false;
          healthOpen = true;
        }}
      >
        ◆ Health
      </button>
      <input
        type="text"
        bind:value={newWindowTitle}
        placeholder="secondary window title"
        aria-label="Secondary window title"
        disabled={windowBusy}
      />
      <button type="submit" disabled={windowBusy}>+ Window</button>
      <button type="button" onclick={() => void refreshAll()} disabled={loading}>↻ Refresh</button>
    </form>
  </header>

  <div class="body">
    <Sidebar
      {client}
      {workspaces}
      {activeWorkspaceId}
      {workspaceError}
      {threads}
      {visibleThreadIds}
      {detachedWindows}
      {activeThreadId}
      {agents}
      {windows}
      {apexRevision}
      {lastApexEvent}
      {focusRefreshTick}
      onSelectWorkspace={handleSelectWorkspace}
      onAddWorkspace={handleAddWorkspace}
      onRemoveWorkspace={handleRemoveWorkspace}
      onPinWorkspace={handlePinWorkspace}
      onDismissWorkspaceError={() => (workspaceError = null)}
      onLaunchThread={handleLaunchThread}
      onFocusThread={handleFocusThread}
      onSplitOpenThread={handleSplitOpenThread}
      onDetachThread={handleDetachThread}
      onRedockThread={handleRedockThread}
      onFocusDetachedThread={handleFocusDetachedThread}
      onCloseThread={handleCloseThread}
      onFocusWindow={handleFocusWindow}
      onCloseWindow={handleCloseWindow}
      onOpenLedger={handleOpenLedger}
      onOpenWorkerDiff={handleOpenWorkerDiff}
    />

    <main class="stage">
      {#if globalError}
        <div class="error-bar" role="alert">
          <span class="truncate">[err] {globalError}</span>
          <button type="button" onclick={() => (globalError = null)}>dismiss</button>
        </div>
      {/if}

      <div class="pane-stage">
        <PaneTree
          node={layout.root}
          tabsById={layout.tabsById ?? {}}
          activePaneId={layout.activePaneId}
          hotkeysEnabled={!modalOpen}
          zoomedPaneId={layout.zoomedPaneId}
          {threads}
          {workspaces}
          {activeWorkspaceId}
          {agents}
          {client}
          {apexRevision}
          {lastApexEvent}
          onFocusPane={handleFocusPane}
          onActivateTab={handleActivateTab}
          onCloseTab={handleCloseTab}
          onClosePane={handleClosePane}
          onSplitPane={handleSplitPane}
          onResizeSplit={handleResizeSplit}
          onSwapPane={handleSwapPane}
          onToggleZoom={handleToggleZoom}
          onDropThread={handleDropThread}
          onUpdateSession={handleUpdateSession}
          onResumeThread={handleResumeThread}
          onRestartThread={handleRestartThread}
          onQuickLaunchInPane={handleQuickLaunchInPane}
          onDetachThread={(tid) => void handleDetachThread(tid)}
          onFocusThread={handleFocusThread}
          onOpenLedgerItem={(repoPath, agent, itemId) =>
            handleOpenLedger(repoPath, agent, itemId, 'active')}
          onOpenWorkerDiff={handleOpenWorkerDiff}
          onUpdateTabLabel={handleUpdateTabLabel}
        />
      </div>
    </main>
  </div>

  <footer class="statusline">
    <div class="status-left">
      {#if activeThread}
        <span class="status-harness">
          [{harnessBadge(activeThread.session.harness || activeThread.info.harness, agents)}{#if activeThread.session.model}{' '}· {activeThread.session.model}{/if}]
        </span>
        {#if activeThread.session.branch}
          <span>·</span>
          <span>{activeThread.session.branch}</span>
        {/if}
        <span>·</span>
        <span class="truncate" title={activeThread.session.cwd || activeThread.info.cwd}>
          {activeThread.session.cwd || activeThread.info.cwd || '—'}
        </span>
        <span>·</span>
        <span
          class="status-state state-text-{activeThread.session.recovering
            ? 'recovering'
            : activeThread.session.runState}"
        >
          {activeThread.session.recovering
            ? activeThread.session.runState === 'starting'
              ? 'reconnecting'
              : 'recovering'
            : activeThread.session.runState}
        </span>
        <span>·</span>
        <span>perm: {activeThread.session.permissionMode || 'ask'}</span>
      {:else if activeTab?.kind === 'ledger'}
        <span class="status-harness">[LEDGER · {activeTab.agent} · #{formatLedgerId(activeTab.itemId)}]</span>
        <span>·</span>
        <span class="truncate" title={activeTab.repoPath}>{activeTab.repoPath}</span>
      {:else if activeTab?.kind === 'worker-diff'}
        <span class="status-harness">[DIFF · worker {activeTab.workerId}]</span>
        <span>·</span>
        <span class="truncate" title={activeTab.repoPath}>{activeTab.repoPath}</span>
      {:else if activeWorkspace}
        <span class="status-harness">[{activeWorkspace.name}]</span>
        <span>·</span>
        <span class="truncate" title={activeWorkspace.roots[0] ?? ''}>
          {activeWorkspace.roots[0] ?? '—'}
        </span>
      {:else}
        <span>{loading ? 'connecting…' : 'no workspace'}</span>
      {/if}
    </div>
    <div class="status-right">
      <span>{paneCount} {paneCount === 1 ? 'pane' : 'panes'}</span>
      <span>·</span>
      <span>{threads.order.length} {threads.order.length === 1 ? 'thread' : 'threads'}</span>
      <span>·</span>
      <span>{windows.length} {windows.length === 1 ? 'window' : 'windows'}</span>
      {#if detachedWindows.size > 0}
        <span>·</span>
        <span class="status-detached">↗ {detachedWindows.size} detached</span>
      {/if}
      <span>·</span>
      <span>{uiPrefs.fontSize}px</span>
      <span>·</span>
      <span>CP7</span>
    </div>
  </footer>
</div>

<CommandPalette
  open={paletteOpen}
  items={paletteItems}
  loadingLedger={paletteLedgerLoading}
  onSelect={handlePaletteAction}
  onClose={() => (paletteOpen = false)}
/>

<HarnessHealthModal
  open={healthOpen}
  {client}
  prefs={uiPrefs}
  onUpdatePrefs={handleUpdateUIPrefs}
  onClose={() => (healthOpen = false)}
/>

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
    padding: 5px 10px;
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

  .zoom-pill {
    font-size: 11px;
    padding: 1px 7px;
    color: var(--accent);
    border-color: var(--accent);
    background: rgba(88, 166, 255, 0.12);
  }

  .spawn-form {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .topbar-btn {
    font-size: 12px;
    color: var(--fg-muted);
  }

  .topbar-btn:hover:not(:disabled) {
    color: var(--accent);
    border-color: var(--accent);
  }

  .spawn-form input {
    width: 190px;
    font-size: 12px;
  }

  .body {
    display: grid;
    grid-template-columns: 268px minmax(0, 1fr);
    flex: 1;
    min-height: 0;
  }

  .stage {
    padding: 6px;
    overflow: hidden;
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
    min-height: 0;
  }

  .pane-stage {
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
  }

  .error-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    border: 1px solid var(--err);
    color: var(--err);
    padding: 4px 10px;
    background: rgba(248, 81, 73, 0.08);
    flex-shrink: 0;
    font-size: 12px;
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
  }

  .status-harness {
    color: var(--fg);
    flex-shrink: 0;
  }

  .status-detached {
    color: var(--accent);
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

  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    display: inline-block;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.ok {
    background: var(--ok);
  }
</style>
