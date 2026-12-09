<script lang="ts">
  import { formatLedgerId } from './apex';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import SettingsModal from './SettingsModal.svelte';
  import {
    addWorkspaceTab,
    closeActiveInTabStrip,
    closeWorkspaceTab,
    createInitialTabStrip,
    cycleWorkspaceTab,
    deserializeTabStrip,
    findTabWithThread,
    getActiveWorkspaceTab,
    selectWorkspaceTab,
    serializeTabStrip,
    updateActiveTabLayout,
    updateAllTabLayouts,
    type TabStripState,
    type WorkspaceTab,
  } from './tabs';
  import { resolveLayoutShortcut } from './commands';
  import {
    applyRedockEvent,
    detachedWindowByThreadId,
    pruneDetachedFromLayout,
  } from './detached';
  import {
    activateTab,
    closePane,
    closeTab,
    dropThreadOnPane,
    focusDirection,
    focusOrOpenTab,
    focusOrOpenThread,
    getActiveTab,
    getActiveThreadId,
    getVisibleThreadIds,
    ledgerTab,
    listLeaves,
    openThreadInPane,
    pruneThread,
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
  import PaneTree from './PaneTree.svelte';
  import {
    applyUIPrefsToDocument,
    DEFAULT_UI_SCALE,
    defaultSidebarPlacement,
    defaultUIPrefs,
    normalizeSidebarPlacement,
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
    SidebarSectionId,
    SidebarSide,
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
  let tabStrip = $state<TabStripState>(createInitialTabStrip());
  let activeWorkspaceTab = $derived(getActiveWorkspaceTab(tabStrip));
  let layout = $derived(activeWorkspaceTab.layout);

  let isMac = typeof navigator !== 'undefined' && /Mac/i.test(navigator.platform || navigator.userAgent);
  let isLinux = typeof navigator !== 'undefined' && /Linux/i.test(navigator.platform || navigator.userAgent);

  let loading = $state(true);
  let windowBusy = $state(false);
  let globalError = $state<string | null>(null);
  let apexRevision = $state(0);
  let lastApexEvent = $state<ApexChangedEvent | null>(null);
  let focusRefreshTick = $state(0);

  // Persistence & Settings modal state
  let uiPrefs = $state<UIPrefs>(defaultUIPrefs());
  let layoutHydrated = $state(false);
  let settingsOpen = $state(false);

  function updateLayout(updater: (prev: LayoutState) => LayoutState): void {
    tabStrip = updateActiveTabLayout(tabStrip, updater);
  }

  function updateAllLayouts(updater: (prev: LayoutState) => LayoutState): void {
    tabStrip = updateAllTabLayouts(tabStrip, updater);
  }

  function workspaceTabLabel(tab: WorkspaceTab): string {
    if (tab.title) return tab.title;
    const t = getActiveTab(tab.layout);
    if (t?.kind === 'thread') {
      return threads.byId[t.threadId]?.info.title ?? t.threadId;
    }
    if (t?.kind === 'ledger') {
      return t.label ?? `#${formatLedgerId(t.itemId)}`;
    }
    if (t?.kind === 'worker-diff') {
      return t.label ?? `diff:${t.workerId}`;
    }
    return 'New Tab';
  }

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
  let modalOpen = $derived(settingsOpen);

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
        const restored = deserializeTabStrip(
          uiState?.layoutJson ?? '',
          validThreadIds,
          validWorkspaceRoots,
        );
        tabStrip = updateAllTabLayouts(restored ?? createInitialTabStrip(), (l) =>
          pruneDetachedFromLayout(l, winList),
        );
      } else {
        for (const droppedId of applied.droppedIds) {
          updateAllLayouts((l) => pruneThread(l, droppedId));
        }
        updateAllLayouts((l) => pruneDetachedFromLayout(l, winList));
      }

      // If starting with an empty single tab & single pane and existing roster threads, open the first docked thread.
      const leaves = listLeaves(layout.root);
      const detachedMap = detachedWindowByThreadId(winList);
      if (
        tabStrip.tabs.length === 1 &&
        leaves.length === 1 &&
        leaves[0].tabs.length === 0 &&
        threads.order.length > 0
      ) {
        const firstDocked = threads.order.find((id) => !detachedMap.has(id));
        if (firstDocked) {
          updateLayout((l) => openThreadInPane(l, leaves[0].id, firstDocked));
        }
      }

      if (isInitialHydration) {
        lastSavedLayoutJson = serializeTabStrip(tabStrip);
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
        updateAllLayouts((l) => pruneThread(l, droppedId));
      }
    });
    const offWorkspaces = client.onWorkspacesChanged((wsList) => {
      workspaces = wsList;
      syncActiveWorkspace(wsList);
    });
    const offWindows = client.onWindowsChanged((winList) => {
      windows = winList;
      updateAllLayouts((l) => pruneDetachedFromLayout(l, winList));
    });
    const offRedocked = client.onWindowRedocked((ev) => {
      updateLayout((l) => applyRedockEvent(l, threads, ev));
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
    const json = serializeTabStrip(tabStrip);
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
        updateLayout((l) =>
          splitPane(l, l.activePaneId, 'horizontal', {
            threadId: info.threadId,
          }),
        );
      } else {
        updateLayout((l) => openThreadInPane(l, l.activePaneId, info.threadId));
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
    title?: string,
  ): Promise<void> {
    globalError = null;
    try {
      const info = await client.createThread({ workspaceId, harness, title });
      threads = upsertThreadInfo(threads, info);
      updateLayout((l) => openThreadInPane(l, paneId, info.threadId));
      void ensureHydrated(info.threadId);
    } catch (err) {
      globalError = formatError(err);
      throw err;
    }
  }

  function handleOpenThreadInPane(paneId: string, threadId: string): void {
    if (detachedWindows.has(threadId)) {
      void handleFocusDetachedThread(threadId);
      return;
    }
    updateLayout((l) => openThreadInPane(l, paneId, threadId));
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
      updateAllLayouts((l) => pruneThread(l, threadId));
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

  // --- Pane layout handlers (scoped to active workspace tab) ---

  function handleFocusPane(paneId: string): void {
    updateLayout((l) => setActivePane(l, paneId));
  }

  function handleFocusThread(threadId: string): void {
    if (detachedWindows.has(threadId)) {
      void handleFocusDetachedThread(threadId);
      return;
    }
    const existingTab = findTabWithThread(tabStrip, threadId);
    if (existingTab) {
      tabStrip = selectWorkspaceTab(tabStrip, existingTab.id);
    }
    updateLayout((l) => focusOrOpenThread(l, threadId));
  }

  function handleSplitOpenThread(threadId: string): void {
    if (detachedWindows.has(threadId)) {
      void handleFocusDetachedThread(threadId);
      return;
    }
    updateLayout((l) => splitPane(l, l.activePaneId, 'horizontal', { threadId }));
  }

  async function handleDetachThread(threadId: string): Promise<void> {
    if (!threadId || detachingIds.has(threadId)) return;
    detachingIds.add(threadId);
    globalError = null;
    try {
      await client.detachThread(threadId);
      // Prune only after DetachThread succeeds so a failed detach never drops the tab.
      updateAllLayouts((l) => pruneThread(l, threadId));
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
        updateLayout((l) => focusOrOpenThread(l, threadId));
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
    updateLayout((l) => activateTab(l, paneId, threadId));
  }

  function handleCloseTab(paneId: string, threadId: string): void {
    updateLayout((l) => closeTab(l, paneId, threadId));
  }

  function handleClosePane(paneId: string): void {
    updateLayout((l) => closePane(l, paneId));
  }

  function handleSplitPane(paneId: string, direction: SplitDirection): void {
    updateLayout((l) => splitPane(l, paneId, direction));
  }

  function handleResizeSplit(splitId: string, ratio: number): void {
    updateLayout((l) => setSplitRatio(l, splitId, ratio));
  }

  function handleSwapPane(paneId: string): void {
    const leaves = listLeaves(layout.root);
    if (leaves.length < 2) return;
    const idx = leaves.findIndex((leaf) => leaf.id === paneId);
    if (idx < 0) return;
    const target = leaves[(idx + 1) % leaves.length];
    updateLayout((l) => swapPanes(l, paneId, target.id));
  }

  function handleToggleZoom(paneId: string): void {
    updateLayout((l) => toggleZoom(l, paneId));
  }

  function handleDropThread(paneId: string, threadId: string, zone: DropZone): void {
    if (detachedWindows.has(threadId)) return;
    updateLayout((l) => dropThreadOnPane(l, paneId, threadId, zone));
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
      updateLayout((l) => splitPane(l, l.activePaneId, 'horizontal', { tab }));
    } else {
      updateLayout((l) => focusOrOpenTab(l, tab));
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
      updateLayout((l) => splitPane(l, l.activePaneId, 'horizontal', { tab }));
    } else {
      updateLayout((l) => focusOrOpenTab(l, tab));
    }
  }

  function handleUpdateTabLabel(tabId: string, label: string): void {
    updateLayout((l) => {
      const existing = l.tabsById?.[tabId];
      if (!existing || existing.kind === 'thread' || existing.label === label) {
        return l;
      }
      return {
        ...l,
        tabsById: {
          ...(l.tabsById ?? {}),
          [tabId]: { ...existing, label },
        },
      };
    });
  }

  // --- Window handlers (CP0/CP1) ---

  async function handleSpawnExternalWindow(): Promise<void> {
    if (windowBusy) return;
    windowBusy = true;
    globalError = null;
    try {
      await client.spawnSecondaryWindow('');
      windows = await client.listWindows();
    } catch (err) {
      globalError = formatError(err);
    } finally {
      windowBusy = false;
    }
  }

  let sidebarPlacement = $derived(
    normalizeSidebarPlacement(uiPrefs.sidebarPlacement ?? defaultSidebarPlacement()),
  );
  let leftSidebarOpen = $derived(!uiPrefs.leftSidebarCollapsed);
  let rightSidebarOpen = $derived(!uiPrefs.rightSidebarCollapsed);

  function handleToggleSidebar(side: SidebarSide): void {
    if (side === 'left') {
      handleUpdateUIPrefs({ ...uiPrefs, leftSidebarCollapsed: !uiPrefs.leftSidebarCollapsed });
    } else {
      handleUpdateUIPrefs({ ...uiPrefs, rightSidebarCollapsed: !uiPrefs.rightSidebarCollapsed });
    }
  }

  function handleMoveSidebarSection(section: SidebarSectionId, target: SidebarSide): void {
    const nextPlacement = { ...sidebarPlacement, [section]: target };
    handleUpdateUIPrefs({
      ...uiPrefs,
      sidebarPlacement: nextPlacement,
      leftSidebarCollapsed: target === 'left' ? false : uiPrefs.leftSidebarCollapsed,
      rightSidebarCollapsed: target === 'right' ? false : uiPrefs.rightSidebarCollapsed,
    });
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

  // --- Global pane & tab keyboard shortcuts ---

  function handleShellKeydown(event: KeyboardEvent): void {
    const shortcut = resolveLayoutShortcut(event);
    if (!shortcut) return;

    if (shortcut.kind === 'open_palette' || shortcut.kind === 'open_settings') {
      event.preventDefault();
      settingsOpen = !settingsOpen;
      return;
    }

    if (shortcut.kind === 'toggle_left_sidebar') {
      event.preventDefault();
      handleToggleSidebar('left');
      return;
    }

    if (shortcut.kind === 'toggle_right_sidebar') {
      event.preventDefault();
      handleToggleSidebar('right');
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
      case 'new_tab':
        tabStrip = addWorkspaceTab(tabStrip);
        return;
      case 'new_window':
        void handleSpawnExternalWindow();
        return;
      case 'focus':
        updateLayout((l) => focusDirection(l, shortcut.direction));
        return;
      case 'split':
        updateLayout((l) => splitPane(l, l.activePaneId, shortcut.direction));
        return;
      case 'toggle_zoom':
        updateLayout((l) => toggleZoom(l));
        return;
      case 'cycle_tab':
        tabStrip = cycleWorkspaceTab(tabStrip, shortcut.delta);
        return;
      case 'close_tab':
        tabStrip = closeActiveInTabStrip(tabStrip);
        return;
      case 'swap_next':
        updateLayout((l) => swapActiveWithNext(l));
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
  <header class="topbar" class:mac-inset={isMac}>
    <div class="topbar-left">
      <button
        type="button"
        class="topbar-btn sidebar-toggle"
        class:active-toggle={leftSidebarOpen}
        title="Toggle left sidebar (Cmd/Ctrl+B)"
        aria-pressed={leftSidebarOpen}
        onclick={() => handleToggleSidebar('left')}
      >
        ◧
      </button>

      <div class="tabstrip" role="tablist" aria-label="Workspace tabs">
        {#each tabStrip.tabs as tab (tab.id)}
          {@const selected = tab.id === tabStrip.activeTabId}
          {@const splitCount = listLeaves(tab.layout.root).length}
          <div
            class="ws-tab"
            class:selected
            role="tab"
            aria-selected={selected}
            tabindex={selected ? 0 : -1}
            onclick={() => (tabStrip = selectWorkspaceTab(tabStrip, tab.id))}
            onkeydown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                tabStrip = selectWorkspaceTab(tabStrip, tab.id);
              }
            }}
          >
            <span class="ws-tab-label truncate">{workspaceTabLabel(tab)}</span>
            {#if splitCount > 1}
              <span class="ws-tab-splits" title={`${splitCount} split panes`}>{splitCount}</span>
            {/if}
            <button
              type="button"
              class="ws-tab-close"
              title="Close tab (Cmd/Ctrl+W)"
              aria-label={`Close tab ${workspaceTabLabel(tab)}`}
              onclick={(e) => {
                e.stopPropagation();
                tabStrip = closeWorkspaceTab(tabStrip, tab.id);
              }}
            >
              ×
            </button>
          </div>
        {/each}
        <button
          type="button"
          class="ws-tab-add"
          title="New tab (Cmd/Ctrl+T)"
          aria-label="New tab"
          onclick={() => (tabStrip = addWorkspaceTab(tabStrip))}
        >
          +
        </button>
      </div>
    </div>

    <div class="topbar-right">
      {#if layout.zoomedPaneId}
        <button
          type="button"
          class="zoom-pill"
          onclick={() => updateLayout((l) => toggleZoom(l, l.zoomedPaneId ?? undefined))}
          title="Click or press Cmd/Ctrl+Shift+Enter to unzoom"
        >
          ZOOMED ⤡
        </button>
      {/if}
      <button
        type="button"
        class="topbar-btn"
        title="New external window (Cmd/Ctrl+Shift+T)"
        disabled={windowBusy}
        onclick={() => void handleSpawnExternalWindow()}
      >
        ↗ Window
      </button>
      <button
        type="button"
        class="topbar-btn"
        title="Settings (Cmd/Ctrl+K or Cmd/Ctrl+,)"
        onclick={() => (settingsOpen = !settingsOpen)}
      >
        ⚙ Settings
      </button>
      <button
        type="button"
        class="topbar-btn sidebar-toggle"
        class:active-toggle={rightSidebarOpen}
        title="Toggle right sidebar (Cmd/Ctrl+Shift+B)"
        aria-pressed={rightSidebarOpen}
        onclick={() => handleToggleSidebar('right')}
      >
        ◨
      </button>
      {#if isLinux}
        <button
          type="button"
          class="topbar-btn win-close-btn"
          title="Close window"
          aria-label="Close window"
          onclick={() => void handleCloseWindow('main')}
        >
          ×
        </button>
      {/if}
    </div>
  </header>

  <div
    class="body"
    class:has-left={leftSidebarOpen}
    class:has-right={rightSidebarOpen}
  >
    {#if leftSidebarOpen}
      <Sidebar
        side="left"
        placement={sidebarPlacement}
        defaultHarness={uiPrefs.defaultHarness}
        onMoveSection={handleMoveSidebarSection}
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
    {/if}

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
          showSystemLogs={Boolean(uiPrefs.showSystemLogs)}
          defaultHarness={uiPrefs.defaultHarness}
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
          onOpenThreadInPane={handleOpenThreadInPane}
          onSelectWorkspace={handleSelectWorkspace}
          onOpenSettings={() => (settingsOpen = true)}
          onDetachThread={(tid) => void handleDetachThread(tid)}
          onFocusThread={handleFocusThread}
          onOpenLedgerItem={(repoPath, agent, itemId) =>
            handleOpenLedger(repoPath, agent, itemId, 'active')}
          onOpenWorkerDiff={handleOpenWorkerDiff}
          onUpdateTabLabel={handleUpdateTabLabel}
        />
      </div>
    </main>

    {#if rightSidebarOpen}
      <Sidebar
        side="right"
        placement={sidebarPlacement}
        defaultHarness={uiPrefs.defaultHarness}
        onMoveSection={handleMoveSidebarSection}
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
    {/if}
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

<SettingsModal
  open={settingsOpen}
  {client}
  prefs={uiPrefs}
  {agents}
  onUpdatePrefs={handleUpdateUIPrefs}
  onClose={() => (settingsOpen = false)}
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
    gap: 8px;
    padding: 4px 10px;
    min-height: 36px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    --wails-draggable: drag;
  }

  .topbar.mac-inset {
    padding-left: 78px;
  }

  .topbar-left,
  .topbar-right {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .topbar-left {
    flex: 1 1 auto;
    overflow: hidden;
  }

  .topbar-right {
    flex-shrink: 0;
  }

  .topbar button,
  .ws-tab {
    --wails-draggable: no-drag;
  }

  .tabstrip {
    display: flex;
    align-items: center;
    gap: 3px;
    min-width: 0;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .ws-tab {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    max-width: 190px;
    padding: 3px 8px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    font-size: 12px;
    cursor: pointer;
    flex-shrink: 0;
  }

  .ws-tab.selected {
    color: var(--fg);
    border-color: var(--accent);
    background: rgba(88, 166, 255, 0.12);
  }

  .ws-tab-label {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ws-tab-splits {
    font-size: 10px;
    color: var(--accent);
    border: 1px solid var(--border);
    padding: 0 3px;
  }

  .ws-tab-close {
    border: none;
    background: transparent;
    padding: 0 2px;
    color: var(--fg-dim);
    font-size: 12px;
    line-height: 1;
  }

  .ws-tab-close:hover {
    color: var(--err);
  }

  .ws-tab-add {
    padding: 2px 7px;
    font-size: 13px;
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .win-close-btn:hover {
    color: var(--err);
    border-color: var(--err);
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

  .topbar-btn.active-toggle {
    color: var(--accent);
    border-color: var(--accent);
  }

  .body {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    flex: 1;
    min-height: 0;
  }

  .body.has-left {
    grid-template-columns: 268px minmax(0, 1fr);
  }

  .body.has-right {
    grid-template-columns: minmax(0, 1fr) 268px;
  }

  .body.has-left.has-right {
    grid-template-columns: 268px minmax(0, 1fr) 268px;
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
