<script lang="ts">
  import { setContext, tick } from 'svelte';
  import ApexLogo from './ApexLogo.svelte';
  import { formatLedgerId } from './apex';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import CommandPalette from './CommandPalette.svelte';
  import {
    buildPaletteItems,
    type PaletteAction,
    type PaletteTabEntry,
    type PaletteWindowEntry,
  } from './palette';
  import {
    ensureVisibleActiveFocus,
    installGlobalTuiNavigation,
  } from './tuiNav';
  import VaultRequestPrompt, { type VaultRequestApprovePayload } from './VaultRequestPrompt.svelte';
  import {
    applyRuntimeMetadataToInfo,
    formatSandboxBadge,
    isActiveSandboxMode,
    resolveSnapshotRuntimeMetadata,
  } from './env';
  import { defaultEffortForHarness, defaultModelForHarness } from './models';
  import ContextMenu from './ContextMenu.svelte';
  import { openContextMenu, subscribeContextMenu, type ContextMenuItem } from './contextMenu';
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
  } from './tabs';
  import { resolveLayoutShortcut } from './commands';
  import { clearThreadDraft } from './drafts';
  import {
    applyRedockEvent,
    detachedWindowByThreadId,
    pruneDetachedFromLayout,
  } from './detached';
  import {
    activateTab,
    browserTab,
    browserTabId,
    closePane,
    closeTab,
    dropThreadOnPane,
    filesTab,
    findPaneContainingTab,
    focusDirection,
    focusOrOpenTab,
    focusOrOpenThread,
    getActiveTab,
    getActiveThreadId,
    getVisibleThreadIds,
    ledgerTab,
    listLeaves,
    openFileInRightPane,
    openTabInPane,
    openTabInPaneBackground,
    openThreadInPane,
    pruneThread,
    setActivePane,
    setSplitRatio,
    splitPane,
    subagentTab,
    swarmTab,
    swapActiveWithNext,
    swapPanes,
    toggleZoom,
    workerDiffTab,
    type DropZone,
    type LayoutState,
    type LeafNode,
    type SplitDirection,
  } from './layout';
  import PaneTree from './PaneTree.svelte';
  import ProjectOnboardingModal from './ProjectOnboardingModal.svelte';
  import type { ProjectModalMode, ProjectModalTab } from './onboarding';
  import { SETTINGS_TABS, type SettingsTab } from './settingsCommands';
  import SettingsModal from './SettingsModal.svelte';
  import {
    applyUIPrefsToDocument,
    clampFontSize,
    DEFAULT_FONT_SIZE,
    DEFAULT_UI_SCALE,
    defaultSidebarPlacement,
    defaultUIPrefs,
    normalizeSidebarPlacement,
    normalizeUIPrefsValue,
    stepUIScale,
  } from './prefs';
  import Sidebar from './Sidebar.svelte';
  import { formatContextUsage, formatSessionCost, type SessionState } from './stream';
  import {
    applyThreadRoster,
    applyThreadSnapshot,
    clearUnreadA2AForFocused,
    clearUnreadForVisible,
    createInitialThreadsState,
    createSessionEventBatcher,
    drainInitialPrompts,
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
    AgySwarmSnapshot,
    ApexChangedEvent,
    BrowserHostContext,
    BrowserTabInfo,
    CreateThreadRequest,
    EnvironmentStatus,
    ModelRepositorySnapshot,
    OnboardProjectResult,
    QuickLaunchOptions,
    SessionEvent,
    SessionSnapshot,
    SidebarSectionId,
    SidebarSide,
    UIPrefs,
    UIState,
    VaultEntryRequest,
    VoiceStatus,
    WindowInfo,
    Workspace,
  } from './types';

  interface Props {
    client: BackendClient;
    popout?: {
      windowId: string;
      initialThreadId?: string;
    };
  }

  let { client, popout }: Props = $props();
  let isPopout = $derived(Boolean(popout));
  let currentWindowId = $derived(popout?.windowId ?? 'main');

  // Native CEF browser overlay suppression: true whenever ANY modal backdrop, context menu,
  // command palette, floating select/command dropdown, sidebar hover-peek overlay, split-pane
  // drag, thread drag-and-drop, or hidden document could overlap or obscure a pane.
  const BROWSER_OVERLAY_SELECTOR =
    '.backdrop, [aria-modal="true"], .ctx-menu, .sidebar-shell.peeking, .split.dragging, .apex-select-menu, .cmd-menu, .ws-dropdown-menu, .slash-menu, .vault-popover';
  let contextMenuOpen = $state(false);
  let domOverlayOpen = $state(false);
  let dragOverlayActive = $state(false);
  let documentHidden = $state(typeof document !== 'undefined' ? document.hidden : false);
  let paletteOpen = $state(false);
  let shellEl = $state<HTMLDivElement | null>(null);
  let voiceStatus = $state<VoiceStatus | null>(null);
  let pendingVaultRequests = $state<VaultEntryRequest[]>([]);
  let resolvingVaultReqId = $state<string | null>(null);
  let vaultReqError = $state<string | null>(null);

  let workspaces = $state<Workspace[]>([]);
  let activeWorkspaceId = $state('');
  let workspaceError = $state<string | null>(null);
  let envStatusByWorkspace = $state<Record<string, EnvironmentStatus>>({});
  let filesTabPrefs = $state<
    Record<string, { workspaceId?: string; initialScope?: 'host' | 'guest' }>
  >({});
  let agents = $state<AgentInfo[]>([]);
  let modelRepo = $state<ModelRepositorySnapshot | null>(null);
  let windows = $state<WindowInfo[]>([]);
  let agySwarmsByThread = $state<Record<string, AgySwarmSnapshot>>({});
  let threads = $state<ThreadsState>(createInitialThreadsState());
  let tabStrip = $state<TabStripState>(createInitialTabStrip());
  let activeWorkspaceTab = $derived(getActiveWorkspaceTab(tabStrip));
  let layout = $derived(activeWorkspaceTab.layout);

  let isMac = typeof navigator !== 'undefined' && /Mac/i.test(navigator.platform || navigator.userAgent);
  let isLinux = typeof navigator !== 'undefined' && /Linux/i.test(navigator.platform || navigator.userAgent);
  let isWindows = typeof navigator !== 'undefined' && /Win/i.test(navigator.platform || navigator.userAgent);
  let showFramelessControls = isLinux || isWindows;

  let loading = $state(true);
  let windowBusy = $state(false);
  let globalError = $state<string | null>(null);
  let apexRevision = $state(0);
  let lastApexEvent = $state<ApexChangedEvent | null>(null);
  let focusRefreshTick = $state(0);

  // Persistence state
  let uiPrefs = $state<UIPrefs>(defaultUIPrefs());
  let layoutHydrated = $state(false);
  let fallbackSettingsOpen = $state(false);
  let fallbackSettingsSeq = 0;
  let fallbackSettingsTabRequest = $state<{ tab: SettingsTab; seq: number } | null>(null);

  // Project onboarding / static config / offload / relocation modal state
  let projectModalOpen = $state(false);
  let projectModalMode = $state<ProjectModalMode>('onboard');
  let projectModalTab = $state<ProjectModalTab>('config');
  let projectModalWorkspaceId = $state('');
  let projectModalForceStop = $state(false);
  let projectModalOpenSeq = $state(0);
  let projectModalWorkspace = $derived(
    workspaces.find((w) => w.id === projectModalWorkspaceId) ?? null,
  );
  let browserOverlaySuppressed = $derived(
    paletteOpen ||
      projectModalOpen ||
      fallbackSettingsOpen ||
      contextMenuOpen ||
      domOverlayOpen ||
      dragOverlayActive ||
      documentHidden,
  );

  function handleOpenOnboarding(): void {
    projectModalMode = 'onboard';
    projectModalTab = 'config';
    projectModalWorkspaceId = '';
    projectModalForceStop = false;
    projectModalOpenSeq += 1;
    projectModalOpen = true;
  }

  function handleManageProject(
    ws: Workspace,
    tab: ProjectModalTab = 'config',
    forceStopPrompt = false,
  ): void {
    projectModalMode = 'manage';
    projectModalTab = tab;
    projectModalWorkspaceId = ws.id;
    projectModalForceStop = forceStopPrompt;
    projectModalOpenSeq += 1;
    projectModalOpen = true;
  }

  function refreshEnvironmentStatuses(): void {
    void client
      .listEnvironmentStatuses()
      .then((statuses) => {
        const next: Record<string, EnvironmentStatus> = {};
        for (const st of statuses) {
          if (st.workspaceId) {
            next[st.workspaceId] = st;
          }
        }
        envStatusByWorkspace = next;
      })
      .catch(() => {});
  }

  function handleOpenEnv(workspaceId?: string): void {
    const targetId = workspaceId || activeWorkspaceId || workspaces[0]?.id || '';
    const ws = workspaces.find((w) => w.id === targetId);
    if (!ws) {
      globalError = 'No workspace selected to configure environment.';
      return;
    }
    handleManageProject(ws, 'environment');
  }

  async function handleStartEnvironment(ws: Workspace): Promise<void> {
    globalError = null;
    try {
      const status = await client.startEnvironment(ws.id);
      envStatusByWorkspace = { ...envStatusByWorkspace, [ws.id]: status };
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleStopEnvironment(ws: Workspace): Promise<void> {
    globalError = null;
    try {
      const status = await client.stopEnvironment(ws.id, false);
      envStatusByWorkspace = { ...envStatusByWorkspace, [ws.id]: status };
    } catch (err) {
      const msg = formatError(err);
      if (/active thread/i.test(msg)) {
        globalError = null;
        handleManageProject(ws, 'environment', true);
      } else {
        globalError = msg;
      }
    }
  }

  async function handleAttachEnvironment(ws: Workspace): Promise<void> {
    globalError = null;
    try {
      await client.attachEnvironmentShell(ws.id);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  function handleBrowseGuestFiles(ws: Workspace): void {
    const tab = filesTab(ws.roots[0] || '', `Files: ${ws.name} (guest)`);
    filesTabPrefs = {
      ...filesTabPrefs,
      [tab.id]: { workspaceId: ws.id, initialScope: 'guest' },
    };
    updateLayout((l) => openTabInPane(l, l.activePaneId, tab));
  }

  async function handleCompleteOnboarding(
    result: OnboardProjectResult,
    options: { runInit: boolean; harness?: string; model?: string; effort?: string },
  ): Promise<void> {
    const ws = result.workspace;
    if (!workspaces.some((w) => w.id === ws.id)) {
      workspaces = [...workspaces, ws];
    } else {
      workspaces = workspaces.map((w) => (w.id === ws.id ? ws : w));
    }
    handleSelectWorkspace(ws.id);
    lastApexEvent = { repoPath: result.root || ws.roots[0] || '', scope: 'all' };
    apexRevision += 1;

    void client
      .listWorkspaces()
      .then((list) => {
        workspaces = list;
        syncActiveWorkspace(list);
      })
      .catch(() => {});
    refreshEnvironmentStatuses();

    if (options.runInit) {
      const harness =
        options.harness || uiPrefs.defaultHarness || agents[0]?.id || 'agy';
      const resolvedModel =
        options.model || defaultModelForHarness(harness, uiPrefs.acpPrefs, modelRepo);
      const resolvedEffort =
        options.effort ||
        defaultEffortForHarness(
          harness,
          uiPrefs.acpPrefs,
          resolvedModel,
          modelRepo,
        );
      try {
        await handleQuickLaunchInPane(layout.activePaneId, {
          harness,
          workspaceId: ws.id,
          model: resolvedModel || undefined,
          effort: resolvedEffort || undefined,
          initialPrompt: result.apexInitPrompt || '/apex-init',
        });
      } catch (err) {
        globalError = formatError(err);
      }
    }
  }

  function handleProjectUpdated(updatedWs?: Workspace): void {
    if (updatedWs) {
      workspaces = workspaces.map((w) => (w.id === updatedWs.id ? updatedWs : w));
      if (projectModalWorkspaceId === updatedWs.id) {
        projectModalWorkspaceId = updatedWs.id;
      }
      const root = updatedWs.repos[0]?.path ?? updatedWs.roots[0] ?? '';
      if (root) {
        lastApexEvent = { repoPath: root, scope: 'all' };
      }
    } else if (projectModalWorkspace) {
      const root = projectModalWorkspace.repos[0]?.path ?? projectModalWorkspace.roots[0] ?? '';
      if (root) {
        lastApexEvent = { repoPath: root, scope: 'all' };
      }
    }
    apexRevision += 1;
    void client
      .listWorkspaces()
      .then((list) => {
        workspaces = list;
        syncActiveWorkspace(list);
      })
      .catch(() => {});
    refreshEnvironmentStatuses();
  }

  setContext<BrowserHostContext>('apexcode:browser-host-context', {
    get windowId() {
      return currentWindowId;
    },
    get overlaySuppressed() {
      return browserOverlaySuppressed;
    },
    get uiScale() {
      return uiPrefs.uiScale;
    },
  });

  // Track floating overlays (context menu, modals, sidebar hover-peek, split-pane drag,
  // thread drag-and-drop, and page visibility) so native CEF browser views hide immediately
  // whenever any shell overlay could paint over a pane.
  $effect(() => {
    const offCtx = subscribeContextMenu((state) => {
      contextMenuOpen = state.open;
    });

    if (typeof document === 'undefined' || typeof window === 'undefined') {
      return () => {
        offCtx();
      };
    }

    let checkQueued = false;
    const syncDomOverlay = (): void => {
      checkQueued = false;
      domOverlayOpen = Boolean(document.querySelector(BROWSER_OVERLAY_SELECTOR));
    };
    const scheduleDomOverlayCheck = (): void => {
      if (checkQueued) return;
      checkQueued = true;
      queueMicrotask(syncDomOverlay);
    };

    syncDomOverlay();

    let mo: MutationObserver | null = null;
    if (typeof MutationObserver !== 'undefined' && document.body) {
      mo = new MutationObserver((records) => {
        for (const rec of records) {
          if (rec.type === 'attributes') {
            scheduleDomOverlayCheck();
            return;
          }
          if (rec.addedNodes.length > 0 || rec.removedNodes.length > 0) {
            for (const n of rec.addedNodes) {
              if (n.nodeType === 1) {
                scheduleDomOverlayCheck();
                return;
              }
            }
            for (const n of rec.removedNodes) {
              if (n.nodeType === 1) {
                scheduleDomOverlayCheck();
                return;
              }
            }
          }
        }
      });
      mo.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        attributeFilter: ['class'],
      });
    }

    const onDragStart = (): void => {
      dragOverlayActive = true;
    };
    const onDragEnd = (): void => {
      dragOverlayActive = false;
    };
    const onVisibilityChange = (): void => {
      documentHidden = document.hidden;
    };

    window.addEventListener('dragstart', onDragStart, true);
    window.addEventListener('dragend', onDragEnd, true);
    window.addEventListener('drop', onDragEnd, true);
    document.addEventListener('visibilitychange', onVisibilityChange);

    return () => {
      offCtx();
      mo?.disconnect();
      window.removeEventListener('dragstart', onDragStart, true);
      window.removeEventListener('dragend', onDragEnd, true);
      window.removeEventListener('drop', onDragEnd, true);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  });

  async function openSettingsWindow(tab?: SettingsTab): Promise<void> {
    const targetTab = tab ?? '';
    try {
      await client.openSettingsWindow(targetTab);
      fallbackSettingsOpen = false;
    } catch {
      // Fallback modal overlay only when running in browser-only preview without native window RPC.
      if (tab) {
        fallbackSettingsTabRequest = { tab, seq: ++fallbackSettingsSeq };
      }
      fallbackSettingsOpen = true;
    }
  }

  function handleOpenSettings(): void {
    void openSettingsWindow();
  }

  function handleOpenSettingsTab(tab: SettingsTab): void {
    void openSettingsWindow(tab);
  }

  function handleOpenVoiceSettings(): void {
    void openSettingsWindow('voice');
  }

  function splitFilePath(filePath: string): { dir: string; baseName: string } {
    const normalized = filePath.replace(/[\\/]+$/, '');
    const lastSep = Math.max(normalized.lastIndexOf('/'), normalized.lastIndexOf('\\'));
    if (lastSep <= 0) {
      return { dir: lastSep === 0 ? '/' : '', baseName: normalized || 'Files' };
    }
    return {
      dir: normalized.slice(0, lastSep),
      baseName: normalized.slice(lastSep + 1) || 'Files',
    };
  }

  function handleOpenFilesInPane(paneId: string, rootPath: string): void {
    updateLayout((l) => openTabInPane(l, paneId, filesTab(rootPath)));
  }

  function handleOpenFileLink(
    sourcePaneId: string,
    filePath: string,
    lineStart?: number,
    lineEnd?: number,
  ): void {
    const cleanPath = filePath.trim();
    if (!cleanPath) return;
    const { dir, baseName } = splitFilePath(cleanPath);
    const fallbackRoot = activeWorkspace?.repos[0]?.path ?? activeWorkspace?.roots[0] ?? '';
    const tab = filesTab(dir || fallbackRoot, baseName, cleanPath, lineStart, lineEnd);
    updateLayout((l) => openFileInRightPane(l, sourcePaneId, tab));
  }

  const autoOpenedSwarms = new Set<string>();

  function swarmDetectionKey(snap: AgySwarmSnapshot): string {
    return `${snap.threadId}:${snap.swarmId || snap.sessionId}`;
  }

  function ensureSwarmTabForDetected(snap: AgySwarmSnapshot, onlyIfLive = false): void {
    if (!snap.exists || !snap.threadId) return;
    if (isPopout) {
      if (snap.threadId !== popout?.initialThreadId) return;
    } else if (otherWindows(windows).some((w) => w.threadId === snap.threadId)) {
      return;
    }
    if (onlyIfLive && !snap.live) return;

    const key = swarmDetectionKey(snap);
    const label = snap.title || 'Swarm';
    const tab = swarmTab(snap.threadId, label);

    const existsInAnyTab = tabStrip.tabs.some(
      (ws) => findPaneContainingTab(ws.layout.root, tab.id) !== null,
    );
    if (existsInAnyTab) {
      autoOpenedSwarms.add(key);
      updateAllLayouts((l) => {
        const existingMeta = l.tabsById?.[tab.id];
        if (!existingMeta || existingMeta.kind !== 'swarm' || existingMeta.label === label) {
          return l;
        }
        return {
          ...l,
          tabsById: {
            ...(l.tabsById ?? {}),
            [tab.id]: { ...existingMeta, label },
          },
        };
      });
      return;
    }

    if (autoOpenedSwarms.has(key)) return;
    autoOpenedSwarms.add(key);

    const hostWsTab = findTabWithThread(tabStrip, snap.threadId);
    if (hostWsTab) {
      const hostPane = findPaneContainingTab(hostWsTab.layout.root, snap.threadId);
      if (hostPane) {
        tabStrip = {
          ...tabStrip,
          tabs: tabStrip.tabs.map((ws) =>
            ws.id === hostWsTab.id
              ? { ...ws, layout: openTabInPaneBackground(ws.layout, hostPane.id, tab) }
              : ws,
          ),
        };
        return;
      }
    }

    updateLayout((l) => openTabInPaneBackground(l, l.activePaneId, tab));
  }

  function handleOpenSwarm(paneId?: string, rootThreadId?: string): void {
    const label = (rootThreadId && agySwarmsByThread[rootThreadId]?.title) || 'Swarm';
    const tab = swarmTab(rootThreadId ?? '', label);
    updateLayout((l) => {
      const existing = findPaneContainingTab(l.root, tab.id);
      if (existing) {
        return openTabInPane(l, existing.id, tab);
      }
      return openTabInPane(l, paneId ?? l.activePaneId, tab);
    });
  }

  function handleOpenNativeSubagent(
    parentThreadId: string,
    subagentId: string,
    label?: string,
  ): void {
    const tab = subagentTab(parentThreadId, subagentId, label || 'Subagent');
    updateLayout((l) => {
      const existing = findPaneContainingTab(l.root, tab.id);
      if (existing) {
        return openTabInPane(l, existing.id, tab);
      }
      const parentPane = findPaneContainingTab(l.root, parentThreadId);
      return openTabInPane(l, parentPane?.id ?? l.activePaneId, tab);
    });
  }

  function handleOpenVault(): void {
    handleOpenSettingsTab('vault');
  }

  async function handleOpenBrowser(paneId?: string, url?: string): Promise<void> {
    globalError = null;
    try {
      const info = await client.openTab(url ?? '', 'ephemeral');
      const label = info.title || info.committedUrl || info.url || 'Browser';
      const tab = browserTab(info.tabId, label);
      updateLayout((l) => {
        const existing = findPaneContainingTab(l.root, tab.id);
        if (existing) {
          return openTabInPane(l, existing.id, tab);
        }
        return openTabInPane(l, paneId ?? l.activePaneId, tab);
      });
    } catch (err) {
      globalError = formatError(err);
    }
  }

  function handleReplaceBrowserTab(paneId: string, oldTabId: string, newTab: BrowserTabInfo): void {
    const label = newTab.title || newTab.committedUrl || newTab.url || 'Browser';
    const nextTab = browserTab(newTab.tabId, label);
    updateLayout((l) => {
      const withNew = openTabInPane(l, paneId, nextTab);
      return closeTab(withNew, paneId, oldTabId);
    });
  }

  function otherWindows(list: WindowInfo[]): WindowInfo[] {
    if (!popout) return list;
    return list.filter((w) => w.id !== popout.windowId);
  }

  function collectBrowserTabIds(strip: TabStripState): Set<string> {
    const ids = new Set<string>();
    for (const wsTab of strip.tabs) {
      const byId = wsTab.layout.tabsById ?? {};
      for (const meta of Object.values(byId)) {
        if (meta?.kind === 'browser' && meta.tabId) {
          ids.add(meta.tabId);
        }
      }
    }
    return ids;
  }

  function applyTabStripMutation(next: TabStripState): void {
    const prevIds = collectBrowserTabIds(tabStrip);
    const nextIds = collectBrowserTabIds(next);
    tabStrip = next;
    for (const removedId of prevIds) {
      if (!nextIds.has(removedId)) {
        void client.closeTab(removedId).catch(() => {});
      }
    }
  }

  function updateLayout(updater: (prev: LayoutState) => LayoutState): void {
    tabStrip = updateActiveTabLayout(tabStrip, updater);
  }

  function updateAllLayouts(updater: (prev: LayoutState) => LayoutState): void {
    tabStrip = updateAllTabLayouts(tabStrip, updater);
  }

  function leafTabLabel(tabLayout: LayoutState, leaf: LeafNode): string {
    const activeId = leaf.activeTabId;
    if (!activeId) return 'New Screen';
    const meta = tabLayout.tabsById?.[activeId];
    if (!meta || meta.kind === 'thread') {
      const tid = meta?.kind === 'thread' ? meta.threadId : activeId;
      return threads.byId[tid]?.info.title ?? tid;
    }
    if (meta.kind === 'ledger') {
      return meta.label ?? `#${formatLedgerId(meta.itemId)}`;
    }
    if (meta.kind === 'files') {
      return meta.label ?? 'Files';
    }
    if (meta.kind === 'swarm') {
      return meta.label ?? 'Swarm';
    }
    if (meta.kind === 'subagent') {
      return meta.label ?? 'Subagent';
    }
    if (meta.kind === 'browser') {
      return meta.label ?? 'Browser';
    }
    return meta.label ?? `diff:${meta.workerId}`;
  }

  function handleSelectPagePane(tabId: string, paneId: string): void {
    tabStrip = selectWorkspaceTab(tabStrip, tabId);
    updateLayout((l) => setActivePane(l, paneId));
  }

  let lastSavedLayoutJson = '';
  let pendingLayoutJson: string | null = null;
  let layoutSaveTimer: ReturnType<typeof setTimeout> | null = null;
  const LAYOUT_SAVE_DEBOUNCE_MS = 300;

  const hydratingIds = new Set<string>();
  const detachingIds = new Set<string>();
  let pendingInitialPrompts = $state<Record<string, string>>({});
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

  function mergeSnapshotRuntimeMeta(
    next: ThreadsState,
    snapshot: SessionSnapshot,
  ): ThreadsState {
    const rec = next.byId[snapshot.threadId];
    if (!rec) return next;
    const resolved = resolveSnapshotRuntimeMetadata(snapshot);
    if (
      resolved.envTarget === rec.info.envTarget &&
      resolved.envSummary === rec.info.envSummary &&
      resolved.guestCwd === rec.info.guestCwd &&
      resolved.sandboxMode === rec.info.sandboxMode &&
      resolved.sandboxBackend === rec.info.sandboxBackend
    ) {
      return next;
    }
    return {
      ...next,
      byId: {
        ...next.byId,
        [snapshot.threadId]: {
          ...rec,
          info: applyRuntimeMetadataToInfo(rec.info, resolved),
        },
      },
    };
  }

  function mergeBatchRuntimeMeta(
    state: ThreadsState,
    batch: readonly SessionEvent[],
  ): ThreadsState {
    let nextById: Record<string, (typeof state.byId)[string]> | null = null;
    for (const ev of batch) {
      if (ev.kind !== 'state' || !ev.threadId) continue;
      const current = (nextById ?? state.byId)[ev.threadId];
      if (!current) continue;
      const nextEnvTarget = ev.envTarget || undefined;
      const nextEnvSummary = ev.envSummary || undefined;
      const nextGuestCwd = ev.guestCwd || undefined;
      const nextSandboxMode = ev.sandboxMode || undefined;
      const nextSandboxBackend = ev.sandboxBackend || undefined;
      if (
        nextEnvTarget === current.info.envTarget &&
        nextEnvSummary === current.info.envSummary &&
        nextGuestCwd === current.info.guestCwd &&
        nextSandboxMode === current.info.sandboxMode &&
        nextSandboxBackend === current.info.sandboxBackend
      ) {
        continue;
      }
      if (!nextById) nextById = { ...state.byId };
      nextById[ev.threadId] = {
        ...current,
        info: applyRuntimeMetadataToInfo(current.info, {
          envTarget: nextEnvTarget,
          envSummary: nextEnvSummary,
          guestCwd: nextGuestCwd,
          sandboxMode: nextSandboxMode,
          sandboxBackend: nextSandboxBackend,
        }),
      };
    }
    return nextById ? { ...state, byId: nextById } : state;
  }

  async function ensureHydrated(threadId: string): Promise<void> {
    if (!threadId || hydratingIds.has(threadId)) return;
    const rec = threads.byId[threadId];
    if (rec?.hydrated) return;

    hydratingIds.add(threadId);
    try {
      const snapshot = await client.getThreadSnapshot(threadId);
      activeEventBatcher?.flush();
      const hydrated = applyThreadSnapshot(
        threads,
        snapshot,
        getSuppressedUnreadIds(),
        getFocusedThreadIds(),
      );
      threads = mergeSnapshotRuntimeMeta(hydrated, snapshot);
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
    if (isPopout && popout?.windowId) {
      void client.saveWindowLayout(popout.windowId, json).catch(() => {});
    } else {
      void client.saveLayout(json).catch(() => {});
    }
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
      const [
        wsList,
        agentList,
        roster,
        winList,
        uiState,
        modelsSnap,
        swarmList,
        envStatuses,
        vcStatus,
        pendingReqs,
      ] = await Promise.all([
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
        client.listModels().catch(() => null),
        client.listAgySwarms().catch(() => [] as AgySwarmSnapshot[]),
        client.listEnvironmentStatuses().catch(() => [] as EnvironmentStatus[]),
        client.getVoiceStatus().catch(() => null),
        client.listPendingVaultRequests().catch(() => [] as VaultEntryRequest[]),
      ]);
      if (vcStatus) {
        voiceStatus = vcStatus;
      }
      pendingVaultRequests = pendingReqs;
      if (envStatuses.length > 0) {
        const nextEnvs: Record<string, EnvironmentStatus> = {};
        for (const st of envStatuses) {
          if (st.workspaceId) {
            nextEnvs[st.workspaceId] = st;
          }
        }
        envStatusByWorkspace = nextEnvs;
      }
      if (modelsSnap) {
        modelRepo = modelsSnap;
      }
      if (swarmList.length > 0) {
        const nextSwarms: Record<string, AgySwarmSnapshot> = { ...agySwarmsByThread };
        for (const snap of swarmList) {
          if (snap.threadId) {
            nextSwarms[snap.threadId] = snap;
          }
        }
        agySwarmsByThread = nextSwarms;
      }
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
        if (isPopout) {
          const savedPopoutJson = popout?.windowId
            ? (uiState?.windowLayouts?.[popout.windowId] ?? '')
            : '';
          let initial =
            deserializeTabStrip(savedPopoutJson, validThreadIds, validWorkspaceRoots) ??
            createInitialTabStrip();
          if (popout?.initialThreadId && !findTabWithThread(initial, popout.initialThreadId)) {
            initial = updateActiveTabLayout(initial, (l) =>
              focusOrOpenThread(l, popout.initialThreadId!),
            );
          }
          tabStrip = updateAllTabLayouts(initial, (l) =>
            pruneDetachedFromLayout(l, otherWindows(winList)),
          );
        } else {
          const restored = deserializeTabStrip(
            uiState?.layoutJson ?? '',
            validThreadIds,
            validWorkspaceRoots,
          );
          tabStrip = updateAllTabLayouts(restored ?? createInitialTabStrip(), (l) =>
            pruneDetachedFromLayout(l, otherWindows(winList)),
          );
        }
      } else {
        for (const droppedId of applied.droppedIds) {
          updateAllLayouts((l) => pruneThread(l, droppedId));
        }
        updateAllLayouts((l) => pruneDetachedFromLayout(l, otherWindows(winList)));
      }

      if (isInitialHydration) {
        for (const snap of Object.values(agySwarmsByThread)) {
          if (!snap.exists || !snap.threadId) continue;
          if (!snap.live) {
            autoOpenedSwarms.add(swarmDetectionKey(snap));
          } else {
            ensureSwarmTabForDetected(snap, true);
          }
        }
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
        const routed = routeSessionEvents(
          threads,
          batch,
          getSuppressedUnreadIds(),
          getFocusedThreadIds(),
        );
        threads = mergeBatchRuntimeMeta(routed, batch);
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
      refreshEnvironmentStatuses();
    });
    const offEnvChanged = client.onEnvironmentChanged((status) => {
      if (status.workspaceId) {
        envStatusByWorkspace = { ...envStatusByWorkspace, [status.workspaceId]: status };
      }
    });
    const offWindows = client.onWindowsChanged((winList) => {
      windows = winList;
      updateAllLayouts((l) => pruneDetachedFromLayout(l, otherWindows(winList)));
    });
    const offRedocked = client.onWindowRedocked((ev) => {
      if (!isPopout) {
        updateLayout((l) => applyRedockEvent(l, threads, ev));
      }
    });
    const offApex = client.onApexChanged((ev) => {
      lastApexEvent = ev;
      apexRevision += 1;
    });
    const offPrefs = client.onUIPrefsChanged((prefs) => {
      uiPrefs = prefs;
      applyUIPrefsToDocument(prefs);
    });
    const offOpenFile = client.onOpenFile((ev) => {
      if (isPopout) return;
      const derived = ev.filePath ? splitFilePath(ev.filePath) : null;
      const rootPath = ev.rootPath || derived?.dir || '';
      const label = ev.title || derived?.baseName;
      const tab = filesTab(rootPath, label, ev.filePath, ev.lineStart, ev.lineEnd);
      updateLayout((l) => {
        const sourcePaneId =
          (ev.threadId && findPaneContainingTab(l.root, ev.threadId)?.id) || l.activePaneId;
        if (ev.filePath || ev.mode === 'split') {
          return openFileInRightPane(l, sourcePaneId, tab);
        }
        return openTabInPane(l, sourcePaneId, tab);
      });
    });
    const offHarnesses = client.onHarnessesChanged(() => {
      void client
        .listAgents()
        .then((list) => {
          agents = list;
        })
        .catch(() => {});
    });
    const offModels = client.onModelsChanged((repo) => {
      modelRepo = repo;
    });
    const offSwarm = client.onAgySwarmChanged((snap) => {
      if (!snap.threadId) return;
      agySwarmsByThread = { ...agySwarmsByThread, [snap.threadId]: snap };
      if (layoutHydrated) {
        ensureSwarmTabForDetected(snap, false);
      }
    });
    const offBrowserOpen = client.onBrowserOpen((ev) => {
      if (isPopout || !ev.tabId) return;
      const label = ev.title || ev.url || 'Browser';
      const tab = browserTab(ev.tabId, label);
      updateLayout((l) => focusOrOpenTab(l, tab));
    });
    const offBrowserChanged = client.onBrowserChanged((browserTabs) => {
      if (browserTabs.length === 0) return;
      const byPaneTabId = new Map<string, string>();
      for (const bt of browserTabs) {
        if (!bt.tabId) continue;
        byPaneTabId.set(browserTabId(bt.tabId), bt.title || bt.committedUrl || bt.url || 'Browser');
      }
      if (byPaneTabId.size === 0) return;
      updateAllLayouts((l) => {
        if (!l.tabsById) return l;
        let changed = false;
        let nextTabsById: Record<string, import('./layout').PaneTab> | null = null;
        for (const [paneTabKey, nextLabel] of byPaneTabId.entries()) {
          const existing = l.tabsById[paneTabKey];
          if (existing && existing.kind === 'browser' && existing.label !== nextLabel) {
            if (!nextTabsById) nextTabsById = { ...l.tabsById };
            nextTabsById[paneTabKey] = { ...existing, label: nextLabel };
            changed = true;
          }
        }
        return changed && nextTabsById ? { ...l, tabsById: nextTabsById } : l;
      });
    });
    const offBrowserHuman = client.onBrowserHumanRequired((ev) => {
      if (isPopout || !ev.tabId) return;
      const tab = browserTab(ev.tabId, ev.url || 'Browser');
      updateLayout((l) => focusOrOpenTab(l, tab));
    });
    const offVoiceStatus = client.onVoiceStatus((st) => {
      voiceStatus = st;
    });
    const offVaultRequests = client.onVaultRequestsChanged((reqs) => {
      pendingVaultRequests = reqs;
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
      offEnvChanged();
      offWindows();
      offRedocked();
      offApex();
      offPrefs();
      offOpenFile();
      offHarnesses();
      offModels();
      offSwarm();
      offBrowserOpen();
      offBrowserChanged();
      offBrowserHuman();
      offVoiceStatus();
      offVaultRequests();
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
      const harness = req.harness || uiPrefs.defaultHarness || agents[0]?.id || 'agy';
      const resolvedModel = req.model || defaultModelForHarness(harness, uiPrefs.acpPrefs, modelRepo);
      const resolvedReq: CreateThreadRequest = {
        ...req,
        harness,
        model: resolvedModel,
        effort: req.effort || defaultEffortForHarness(harness, uiPrefs.acpPrefs, resolvedModel, modelRepo),
      };
      const info = await client.createThread(resolvedReq);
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

  // Drain any queued initial prompt once its newly launched thread reaches idle.
  $effect(() => {
    const { remaining, ready, changed } = drainInitialPrompts(pendingInitialPrompts, threads);
    if (!changed) return;
    pendingInitialPrompts = remaining;
    for (const { threadId, text } of ready) {
      void client.sendPrompt(threadId, text).catch((err) => {
        globalError = formatError(err);
      });
    }
  });

  async function handleQuickLaunchInPane(
    paneId: string,
    opts: QuickLaunchOptions,
  ): Promise<void> {
    globalError = null;
    try {
      const info = await client.createThread({
        workspaceId: opts.workspaceId,
        scratch: opts.scratch,
        harness: opts.harness,
        accountId: opts.accountId,
        model: opts.model,
        effort: opts.effort,
        ultracode: opts.ultracode,
      });
      if (opts.initialPrompt) {
        pendingInitialPrompts = { ...pendingInitialPrompts, [info.threadId]: opts.initialPrompt };
      }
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

  async function handleArchiveThread(threadId: string): Promise<void> {
    globalError = null;
    try {
      await client.archiveThread(threadId);
      updateAllLayouts((l) => pruneThread(l, threadId));
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleUnarchiveThread(threadId: string): Promise<void> {
    globalError = null;
    try {
      const info = await client.unarchiveThread(threadId);
      threads = upsertThreadInfo(threads, info);
      handleFocusThread(threadId);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleCloseThread(threadId: string): Promise<void> {
    globalError = null;
    try {
      await client.closeThread(threadId);
      clearThreadDraft(threadId);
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

  function handleCloseTab(paneId: string, tabId: string): void {
    const meta = layout.tabsById?.[tabId];
    updateLayout((l) => closeTab(l, paneId, tabId));
    if (meta?.kind === 'browser') {
      void client.closeTab(meta.tabId).catch(() => {});
    }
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
      if (id === 'main') {
        await client.quitApp();
      } else {
        await client.closeWindow(id);
      }
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleMinimizeWindow(id: string): Promise<void> {
    try {
      await client.minimizeWindow(id);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  async function handleToggleMaximizeWindow(id: string): Promise<void> {
    try {
      await client.toggleMaximizeWindow(id);
    } catch (err) {
      globalError = formatError(err);
    }
  }

  // Global TUI spatial arrow-key navigation & guaranteed visible focus highlight.
  $effect(() => {
    const root = shellEl;
    if (!root) return;
    return installGlobalTuiNavigation({
      root,
      isDisabled: () => paletteOpen,
      getActiveScope: () =>
        root.querySelector<HTMLElement>(`[data-pane-id="${layout.activePaneId}"]`) ?? root,
    });
  });

  // Never leave a dead/unhighlighted page when switching workspace tabs, panes, or inner tabs.
  $effect(() => {
    const _wsTabId = tabStrip.activeTabId;
    const _paneId = layout.activePaneId;
    const _innerTabId = activeTab?.id ?? '';
    void _wsTabId;
    void _innerTabId;
    if (paletteOpen || projectModalOpen || fallbackSettingsOpen || !shellEl) return;
    const targetPaneId = _paneId;
    void tick().then(() => {
      if (paletteOpen || projectModalOpen || fallbackSettingsOpen || !shellEl) return;
      const activePaneEl = shellEl.querySelector<HTMLElement>(`[data-pane-id="${targetPaneId}"]`);
      const scope = activePaneEl ?? shellEl;
      const activeEl = document.activeElement;
      const focusInsidePane = Boolean(activeEl && activeEl !== document.body && scope.contains(activeEl));
      if (!focusInsidePane) {
        ensureVisibleActiveFocus(scope);
      }
    });
  });

  // Fallback global Vault request banner when a pending request is not already shown inside the active ChatCanvas.
  let fallbackVaultRequests = $derived.by(() => {
    const activeIsThread = activeTab?.kind === 'thread' && Boolean(activeThread);
    return pendingVaultRequests.filter((req) => {
      if (!activeIsThread) return true;
      if (!req.threadId) return false; // shown by focused ChatCanvas
      return req.threadId !== activeThreadId;
    });
  });
  let activeFallbackVaultRequest = $derived(fallbackVaultRequests[0] ?? null);

  async function handleApproveFallbackVaultRequest(
    payload: VaultRequestApprovePayload,
  ): Promise<void> {
    if (resolvingVaultReqId === payload.requestId) return;
    resolvingVaultReqId = payload.requestId;
    vaultReqError = null;
    try {
      await client.resolvePendingVaultRequest({
        requestId: payload.requestId,
        approved: true,
        credential: payload.credential,
      });
    } catch (err) {
      vaultReqError = formatError(err);
    } finally {
      resolvingVaultReqId = null;
    }
  }

  async function handleDenyFallbackVaultRequest(reason: string): Promise<void> {
    const req = activeFallbackVaultRequest;
    if (!req || resolvingVaultReqId === req.id) return;
    resolvingVaultReqId = req.id;
    vaultReqError = null;
    try {
      await client.resolvePendingVaultRequest({
        requestId: req.id,
        approved: false,
        reason,
      });
    } catch (err) {
      vaultReqError = formatError(err);
    } finally {
      resolvingVaultReqId = null;
    }
  }

  // Quick Jump Console (Ctrl+~ / Cmd+K) items across open windows, tabs, threads, workspaces & actions.
  let paletteTabTargets = $derived.by(() => {
    const entries: PaletteTabEntry[] = [];
    const lookup = new Map<string, { wsTabId: string; paneId: string; innerTabId: string }>();
    for (const wsTab of tabStrip.tabs) {
      const leaves = listLeaves(wsTab.layout.root);
      for (const leaf of leaves) {
        if (leaf.tabs.length === 0) {
          const key = `${wsTab.id}::${leaf.id}::new`;
          entries.push({
            id: key,
            paneId: leaf.id,
            title: 'New Screen',
            kind: 'launcher',
            active: wsTab.id === tabStrip.activeTabId && leaf.id === wsTab.layout.activePaneId,
          });
          lookup.set(key, { wsTabId: wsTab.id, paneId: leaf.id, innerTabId: '' });
          continue;
        }
        for (const innerTabId of leaf.tabs) {
          const meta = wsTab.layout.tabsById?.[innerTabId];
          const kind = meta?.kind ?? 'thread';
          const title =
            !meta || meta.kind === 'thread'
              ? (threads.byId[meta?.kind === 'thread' ? meta.threadId : innerTabId]?.info.title ??
                innerTabId)
              : meta.label || kind;
          const key = `${wsTab.id}::${leaf.id}::${innerTabId}`;
          entries.push({
            id: key,
            paneId: leaf.id,
            title,
            kind,
            active:
              wsTab.id === tabStrip.activeTabId &&
              leaf.id === wsTab.layout.activePaneId &&
              leaf.activeTabId === innerTabId,
          });
          lookup.set(key, { wsTabId: wsTab.id, paneId: leaf.id, innerTabId });
        }
      }
    }
    return { entries, lookup };
  });

  let paletteWindows = $derived<PaletteWindowEntry[]>(
    windows.map((w) => ({
      id: w.id,
      title: w.title,
      kind: w.kind,
      active: w.id === currentWindowId,
    })),
  );

  let paletteItems = $derived(
    buildPaletteItems({
      workspaces,
      activeWorkspaceId,
      threads,
      agents,
      ledgerEntries: [],
      prefs: uiPrefs,
      windows: paletteWindows,
      tabs: paletteTabTargets.entries,
    }),
  );

  function mapPaletteSettingsTab(raw?: string): SettingsTab {
    const key = (raw ?? '').trim().toLowerCase();
    if (key === 'harnesses') return 'models';
    if (key === 'browser') return 'mcp';
    if ((SETTINGS_TABS as readonly string[]).includes(key)) {
      return key as SettingsTab;
    }
    return 'general';
  }

  function handlePaletteAction(action: PaletteAction): void {
    switch (action.kind) {
      case 'focus-window':
        void handleFocusWindow(action.windowId);
        return;
      case 'new-window':
        void handleSpawnExternalWindow();
        return;
      case 'new-tab':
        tabStrip = addWorkspaceTab(tabStrip);
        return;
      case 'next-screen':
        tabStrip = cycleWorkspaceTab(tabStrip, 1);
        return;
      case 'prev-screen':
        tabStrip = cycleWorkspaceTab(tabStrip, -1);
        return;
      case 'close-screen':
        applyTabStripMutation(closeWorkspaceTab(tabStrip, tabStrip.activeTabId));
        return;
      case 'focus-tab': {
        const target = paletteTabTargets.lookup.get(action.tabId);
        if (target) {
          tabStrip = selectWorkspaceTab(tabStrip, target.wsTabId);
          updateLayout((l) => {
            const focused = setActivePane(l, target.paneId);
            return target.innerTabId
              ? activateTab(focused, target.paneId, target.innerTabId)
              : focused;
          });
        } else {
          updateLayout((l) => activateTab(setActivePane(l, action.paneId), action.paneId, action.tabId));
        }
        return;
      }
      case 'open-settings':
        if (action.tab === 'environments' && activeWorkspaceId) {
          handleOpenEnv(activeWorkspaceId);
          return;
        }
        handleOpenSettingsTab(mapPaletteSettingsTab(action.tab));
        return;
      case 'open-files': {
        const root = activeWorkspace?.repos[0]?.path ?? activeWorkspace?.roots[0] ?? '';
        handleOpenFilesInPane(layout.activePaneId, root);
        return;
      }
      case 'open-browser':
        void handleOpenBrowser(layout.activePaneId);
        return;
      case 'open-vault':
        handleOpenVault();
        return;
      case 'open-onboarding':
        handleOpenOnboarding();
        return;
      case 'toggle-voice':
        if (voiceStatus) {
          void client
            .updateVoiceConfig({ ...voiceStatus.config, enabled: !voiceStatus.config.enabled })
            .then((st) => {
              voiceStatus = st;
            })
            .catch((err) => {
              globalError = formatError(err);
            });
        } else {
          handleOpenVoiceSettings();
        }
        return;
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
        void handleResumeThread(action.threadId)
          .then(() => handleFocusThread(action.threadId))
          .catch((err) => {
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
        handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, action.direction) });
        return;
      case 'set-scale':
        handleUpdateUIPrefs({ ...uiPrefs, uiScale: action.scale });
        return;
      case 'reset-scale':
        handleUpdateUIPrefs({ ...uiPrefs, uiScale: DEFAULT_UI_SCALE });
        return;
      case 'open-health':
        handleOpenSettingsTab('models');
        return;
    }
  }

  // --- Global pane & tab keyboard shortcuts ---

  function handleShellKeydown(event: KeyboardEvent): void {
    const shortcut = resolveLayoutShortcut(event, isMac);
    if (!shortcut) return;

    if (shortcut.kind === 'open_palette') {
      event.preventDefault();
      paletteOpen = !paletteOpen;
      return;
    }

    if (shortcut.kind === 'open_settings') {
      event.preventDefault();
      paletteOpen = false;
      handleOpenSettings();
      return;
    }

    if (shortcut.kind === 'toggle_left_sidebar') {
      if (isPopout) return;
      event.preventDefault();
      handleToggleSidebar('left');
      return;
    }

    if (shortcut.kind === 'toggle_right_sidebar') {
      if (isPopout) return;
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

    if (shortcut.kind === 'cycle_pane') {
      const leaves = listLeaves(layout.root);
      if (leaves.length <= 1) return;
      event.preventDefault();
      const idx = leaves.findIndex((leaf) => leaf.id === layout.activePaneId);
      const next = leaves[(idx + 1) % leaves.length];
      if (next) {
        updateLayout((l) => setActivePane(l, next.id));
      }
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
      case 'select_tab_index': {
        const target = tabStrip.tabs[shortcut.index];
        if (target) {
          tabStrip = selectWorkspaceTab(tabStrip, target.id);
        }
        return;
      }
      case 'close_tab':
        applyTabStripMutation(closeActiveInTabStrip(tabStrip));
        return;
      case 'swap_next':
        updateLayout((l) => swapActiveWithNext(l));
        return;
      case 'detach_active':
        if (activeThreadId) {
          if (popout?.initialThreadId && activeThreadId === popout.initialThreadId) {
            void handleRedockThread(activeThreadId);
          } else {
            void handleDetachThread(activeThreadId);
          }
        }
        return;
    }
  }

  function handleTabContextMenu(event: MouseEvent, tabId: string): void {
    const tab = tabStrip.tabs.find((t) => t.id === tabId);
    if (!tab) return;
    const leaves = listLeaves(tab.layout.root);
    const mod = isMac ? '⌘' : 'Ctrl+';
    const items: ContextMenuItem[] = [
      {
        label: 'New Screen',
        shortcut: `${mod}T`,
        action: () => {
          tabStrip = addWorkspaceTab(tabStrip);
        },
      },
      {
        label: 'New External Window',
        shortcut: `⇧${mod}T`,
        action: () => {
          void handleSpawnExternalWindow();
        },
      },
      { kind: 'separator' },
      {
        label: 'Split Pane Right',
        shortcut: `${mod}D`,
        action: () => {
          tabStrip = selectWorkspaceTab(tabStrip, tabId);
          updateLayout((l) => splitPane(l, l.activePaneId, 'horizontal'));
        },
      },
      {
        label: 'Split Pane Down',
        shortcut: `⇧${mod}D`,
        action: () => {
          tabStrip = selectWorkspaceTab(tabStrip, tabId);
          updateLayout((l) => splitPane(l, l.activePaneId, 'vertical'));
        },
      },
    ];
    if (leaves.length > 1) {
      items.push({
        label: tab.layout.zoomedPaneId ? 'Unzoom Pane' : 'Zoom Active Pane',
        shortcut: `⇧${mod}↵`,
        action: () => {
          tabStrip = selectWorkspaceTab(tabStrip, tabId);
          updateLayout((l) => toggleZoom(l));
        },
      });
    }
    items.push(
      { kind: 'separator' },
      {
        label: 'Close Screen',
        shortcut: `${mod}W`,
        danger: true,
        action: () => {
          applyTabStripMutation(closeWorkspaceTab(tabStrip, tabId));
        },
      },
    );
    if (tabStrip.tabs.length > 1) {
      items.push({
        label: 'Close Other Screens',
        danger: true,
        action: () => {
          const keep = tabStrip.tabs.find((t) => t.id === tabId);
          if (keep) {
            applyTabStripMutation({ ...tabStrip, tabs: [keep], activeTabId: keep.id });
          }
        },
      });
    }
    openContextMenu(event, items);
  }

  function handleTopbarContextMenu(event: MouseEvent): void {
    const mod = isMac ? '⌘' : 'Ctrl+';
    openContextMenu(event, [
      {
        label: 'New Screen',
        shortcut: `${mod}T`,
        action: () => {
          tabStrip = addWorkspaceTab(tabStrip);
        },
      },
      {
        label: 'New External Window',
        shortcut: `⇧${mod}T`,
        action: () => {
          void handleSpawnExternalWindow();
        },
      },
      { kind: 'separator' },
      {
        label: leftSidebarOpen ? 'Hide Left Sidebar' : 'Show Left Sidebar',
        shortcut: `${mod}B`,
        action: () => handleToggleSidebar('left'),
      },
      {
        label: rightSidebarOpen ? 'Hide Right Sidebar' : 'Show Right Sidebar',
        shortcut: `⇧${mod}B`,
        action: () => handleToggleSidebar('right'),
      },
      { kind: 'separator' },
      {
        label: 'Settings',
        shortcut: `${mod},`,
        action: () => {
          handleOpenSettings();
        },
      },
    ]);
  }

  function handleStatuslineContextMenu(event: MouseEvent): void {
    const mod = isMac ? '⌘' : 'Ctrl+';
    openContextMenu(event, [
      {
        label: leftSidebarOpen ? 'Hide Left Sidebar' : 'Show Left Sidebar',
        shortcut: `${mod}B`,
        action: () => handleToggleSidebar('left'),
      },
      {
        label: rightSidebarOpen ? 'Hide Right Sidebar' : 'Show Right Sidebar',
        shortcut: `⇧${mod}B`,
        action: () => handleToggleSidebar('right'),
      },
      { kind: 'separator' },
      {
        label: 'Zoom In',
        shortcut: `${mod}+`,
        action: () => handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, 1) }),
      },
      {
        label: 'Zoom Out',
        shortcut: `${mod}-`,
        action: () => handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, -1) }),
      },
      {
        label: 'Reset Zoom',
        shortcut: `${mod}0`,
        action: () => handleUpdateUIPrefs({ ...uiPrefs, uiScale: DEFAULT_UI_SCALE }),
      },
      { kind: 'separator' },
      {
        label: 'Settings',
        shortcut: `${mod},`,
        action: () => {
          handleOpenSettings();
        },
      },
    ]);
  }
</script>

<svelte:window onkeydown={handleShellKeydown} />

<div class="shell" data-slot="app-shell" bind:this={shellEl}>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <header
    class="topbar"
    class:mac-inset={isMac}
    data-slot="topbar"
    oncontextmenu={handleTopbarContextMenu}
  >
    <span class="topbar-brand" aria-hidden="true" title="ApexCode">
      <ApexLogo variant="mark" accentCore={true} size={15} />
    </span>

    <div class="ghostty-tab-track" data-slot="tab-track" role="tablist" aria-label="Open screens">
      {#each tabStrip.tabs as tab, idx (tab.id)}
        {@const pageSelected = tab.id === tabStrip.activeTabId}
        {@const nextTabSelected =
          idx < tabStrip.tabs.length - 1 && tabStrip.tabs[idx + 1].id === tabStrip.activeTabId}
        {@const showDivider = idx < tabStrip.tabs.length - 1 && !pageSelected && !nextTabSelected}
        {@const leaves = listLeaves(tab.layout.root)}
        {@const singleLeaf = leaves[0]}
        {@const singleLabel = singleLeaf ? leafTabLabel(tab.layout, singleLeaf) : 'New Screen'}
        <div
          class="ghostty-tab"
          class:selected={pageSelected}
          class:has-divider={showDivider}
          data-slot="workspace-tab"
          data-state={pageSelected ? 'active' : 'inactive'}
          role="tab"
          aria-selected={pageSelected}
          tabindex={pageSelected ? 0 : -1}
          onclick={() => (tabStrip = selectWorkspaceTab(tabStrip, tab.id))}
          oncontextmenu={(e) => handleTabContextMenu(e, tab.id)}
          onkeydown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              tabStrip = selectWorkspaceTab(tabStrip, tab.id);
            } else if (e.key === 'ArrowRight') {
              e.preventDefault();
              tabStrip = cycleWorkspaceTab(tabStrip, 1);
            } else if (e.key === 'ArrowLeft') {
              e.preventDefault();
              tabStrip = cycleWorkspaceTab(tabStrip, -1);
            }
          }}
        >
          <button
            type="button"
            class="ghostty-tab-close"
            title={isMac ? 'Close Screen (⌘W)' : 'Close Screen (Ctrl+W)'}
            aria-label={`Close Screen ${singleLabel}`}
            onclick={(e) => {
              e.stopPropagation();
              applyTabStripMutation(closeWorkspaceTab(tabStrip, tab.id));
            }}
          >
            <svg viewBox="0 0 12 12" width="10" height="10" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
              <line x1="2.5" y1="2.5" x2="9.5" y2="9.5" />
              <line x1="9.5" y1="2.5" x2="2.5" y2="9.5" />
            </svg>
          </button>

          {#if leaves.length > 1}
            <div class="ghostty-tab-splits">
              {#each leaves as leaf, leafIdx (leaf.id)}
                {@const paneSelected = pageSelected && tab.layout.activePaneId === leaf.id}
                {#if leafIdx > 0}
                  <span class="ghostty-split-sep" aria-hidden="true">/</span>
                {/if}
                <button
                  type="button"
                  class="ghostty-split-seg"
                  class:pane-selected={paneSelected}
                  onclick={(e) => {
                    e.stopPropagation();
                    handleSelectPagePane(tab.id, leaf.id);
                  }}
                >
                  <span class="truncate">{leafTabLabel(tab.layout, leaf)}</span>
                </button>
              {/each}
            </div>
          {:else}
            <span class="ghostty-tab-label truncate">{singleLabel}</span>
          {/if}

          <span class="ghostty-tab-shortcut" aria-hidden="true">
            {#if idx < 9}
              {isMac ? `⌘${idx + 1}` : `^${idx + 1}`}
            {/if}
          </span>
        </div>
      {/each}
    </div>

    <div class="topbar-right" data-slot="topbar-actions">
      {#if layout.zoomedPaneId}
        <button
          type="button"
          class="zoom-pill"
          onclick={() => updateLayout((l) => toggleZoom(l, l.zoomedPaneId ?? undefined))}
          title="Unzoom active pane"
        >
          Zoomed ⤡
        </button>
      {/if}
      {#if popout?.initialThreadId}
        <button
          type="button"
          class="zoom-pill"
          onclick={() => void handleRedockThread(popout.initialThreadId!)}
          title={isMac ? 'Re-dock to main window (⇧⌘O)' : 'Re-dock to main window (Ctrl+Shift+O)'}
        >
          ↙ Re-dock
        </button>
      {/if}
      <button
        type="button"
        class="ghostty-add-btn"
        title={isMac ? 'New Screen (⌘T)' : 'New Screen (Ctrl+T)'}
        aria-label="New Screen"
        onclick={() => (tabStrip = addWorkspaceTab(tabStrip))}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
          <line x1="8" y1="3" x2="8" y2="13" />
          <line x1="3" y1="8" x2="13" y2="8" />
        </svg>
      </button>
      {#if showFramelessControls}
        <div class="win-controls" aria-label="Window controls">
          <button
            type="button"
            class="topbar-btn win-ctrl-btn"
            title="Minimize window"
            aria-label="Minimize window"
            onclick={() => void handleMinimizeWindow(popout?.windowId ?? 'main')}
          >
            ─
          </button>
          <button
            type="button"
            class="topbar-btn win-ctrl-btn"
            title="Maximize or restore window"
            aria-label="Maximize or restore window"
            onclick={() => void handleToggleMaximizeWindow(popout?.windowId ?? 'main')}
          >
            □
          </button>
          <button
            type="button"
            class="topbar-btn win-ctrl-btn win-close-btn"
            title="Close window"
            aria-label="Close window"
            onclick={() => void handleCloseWindow(popout?.windowId ?? 'main')}
          >
            ×
          </button>
        </div>
      {/if}
    </div>
  </header>

  <div
    class="body"
    class:has-left={!isPopout && leftSidebarOpen}
    class:has-right={!isPopout && rightSidebarOpen}
  >
    {#if !isPopout}
    <Sidebar
      side="left"
      collapsed={!leftSidebarOpen}
      placement={sidebarPlacement}
      defaultHarness={uiPrefs.defaultHarness}
      onToggleCollapse={() => handleToggleSidebar('left')}
      onMoveSection={handleMoveSidebarSection}
      onSpawnWindow={() => void handleSpawnExternalWindow()}
      onOpenSettings={handleOpenSettings}
      {client}
      {workspaces}
      {activeWorkspaceId}
      {workspaceError}
      {envStatusByWorkspace}
      {threads}
      {visibleThreadIds}
      {detachedWindows}
      {activeThreadId}
      activeTabId={activeTab?.id ?? null}
      agySwarms={agySwarmsByThread}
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
      onOpenNativeSubagent={handleOpenNativeSubagent}
      onSplitOpenThread={handleSplitOpenThread}
      onDetachThread={handleDetachThread}
      onRedockThread={handleRedockThread}
      onFocusDetachedThread={handleFocusDetachedThread}
      onArchiveThread={handleArchiveThread}
      onUnarchiveThread={handleUnarchiveThread}
      onCloseThread={handleCloseThread}
      onFocusWindow={handleFocusWindow}
      onCloseWindow={handleCloseWindow}
      onOpenLedger={handleOpenLedger}
      onOpenWorkerDiff={handleOpenWorkerDiff}
      onOpenOnboarding={handleOpenOnboarding}
      onManageProject={handleManageProject}
      onStartEnvironment={handleStartEnvironment}
      onStopEnvironment={handleStopEnvironment}
      onAttachEnvironment={handleAttachEnvironment}
      onBrowseGuestFiles={handleBrowseGuestFiles}
    />
    {/if}

    <main class="stage" data-slot="stage">
      <div class="toast-region" aria-live="polite" aria-atomic="true">
        {#if globalError}
          <div class="error-bar" role="alert" data-slot="toast-banner">
            <span class="error-dot" aria-hidden="true"></span>
            <span class="error-text truncate" title={globalError}>{globalError}</span>
            <button
              type="button"
              class="error-dismiss"
              aria-label="Dismiss error"
              onclick={() => (globalError = null)}
            >
              Dismiss
            </button>
          </div>
        {/if}
      </div>

      <div class="pane-stage">
        <PaneTree
          node={layout.root}
          tabsById={layout.tabsById ?? {}}
          activePaneId={layout.activePaneId}
          hotkeysEnabled={!paletteOpen && !projectModalOpen && !fallbackSettingsOpen}
          zoomedPaneId={layout.zoomedPaneId}
          {threads}
          agySwarms={agySwarmsByThread}
          onSwarmSnapshot={(snap) => {
            if (!snap.threadId) return;
            agySwarmsByThread = { ...agySwarmsByThread, [snap.threadId]: snap };
          }}
          {workspaces}
          {activeWorkspaceId}
          {envStatusByWorkspace}
          {filesTabPrefs}
          {agents}
          {client}
          {apexRevision}
          {lastApexEvent}
          showSystemLogs={Boolean(uiPrefs.showSystemLogs)}
          defaultHarness={uiPrefs.defaultHarness}
          acpPrefs={uiPrefs.acpPrefs}
          {uiPrefs}
          {modelRepo}
          {voiceStatus}
          {pendingVaultRequests}
          onAddWorkspace={handleAddWorkspace}
          onOpenOnboarding={handleOpenOnboarding}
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
          onArchiveThread={handleArchiveThread}
          onCloseThread={handleCloseThread}
          onQuickLaunchInPane={handleQuickLaunchInPane}
          onOpenThreadInPane={handleOpenThreadInPane}
          onSelectWorkspace={handleSelectWorkspace}
          onOpenSettings={handleOpenSettings}
          onOpenVoiceSettings={handleOpenVoiceSettings}
          onOpenEnv={handleOpenEnv}
          onOpenFilesInPane={handleOpenFilesInPane}
          onOpenFileLink={handleOpenFileLink}
          onOpenSwarm={handleOpenSwarm}
          onOpenVault={handleOpenVault}
          onOpenBrowser={(pId, url) => void handleOpenBrowser(pId, url)}
          onReplaceBrowserTab={handleReplaceBrowserTab}
          onDetachThread={(tid) => {
            if (popout?.initialThreadId && tid === popout.initialThreadId) {
              void handleRedockThread(tid);
            } else {
              void handleDetachThread(tid);
            }
          }}
          onFocusThread={handleFocusThread}
          onOpenLedgerItem={(repoPath, agent, itemId) =>
            handleOpenLedger(repoPath, agent, itemId, 'active')}
          onOpenWorkerDiff={handleOpenWorkerDiff}
          onUpdateTabLabel={handleUpdateTabLabel}
        />
      </div>
      {#if activeFallbackVaultRequest}
        <VaultRequestPrompt
          request={activeFallbackVaultRequest}
          queueCount={fallbackVaultRequests.length}
          busy={resolvingVaultReqId === activeFallbackVaultRequest.id}
          error={vaultReqError}
          onApprove={handleApproveFallbackVaultRequest}
          onDeny={handleDenyFallbackVaultRequest}
        />
      {/if}
    </main>

    {#if !isPopout}
    <Sidebar
      side="right"
      collapsed={!rightSidebarOpen}
      placement={sidebarPlacement}
      defaultHarness={uiPrefs.defaultHarness}
      onToggleCollapse={() => handleToggleSidebar('right')}
      onMoveSection={handleMoveSidebarSection}
      onSpawnWindow={() => void handleSpawnExternalWindow()}
      onOpenSettings={handleOpenSettings}
      {client}
      {workspaces}
      {activeWorkspaceId}
      {workspaceError}
      {envStatusByWorkspace}
      {threads}
      {visibleThreadIds}
      {detachedWindows}
      {activeThreadId}
      activeTabId={activeTab?.id ?? null}
      agySwarms={agySwarmsByThread}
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
      onOpenNativeSubagent={handleOpenNativeSubagent}
      onSplitOpenThread={handleSplitOpenThread}
      onDetachThread={handleDetachThread}
      onRedockThread={handleRedockThread}
      onFocusDetachedThread={handleFocusDetachedThread}
      onArchiveThread={handleArchiveThread}
      onUnarchiveThread={handleUnarchiveThread}
      onCloseThread={handleCloseThread}
      onFocusWindow={handleFocusWindow}
      onCloseWindow={handleCloseWindow}
      onOpenLedger={handleOpenLedger}
      onOpenWorkerDiff={handleOpenWorkerDiff}
      onOpenOnboarding={handleOpenOnboarding}
      onManageProject={handleManageProject}
      onStartEnvironment={handleStartEnvironment}
      onStopEnvironment={handleStopEnvironment}
      onAttachEnvironment={handleAttachEnvironment}
      onBrowseGuestFiles={handleBrowseGuestFiles}
    />
    {/if}
  </div>

  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <footer class="statusline" data-slot="statusline" oncontextmenu={handleStatuslineContextMenu}>
    <div class="status-left">
      {#if activeThread}
        {@const threadStateKey = activeThread.session.recovering
          ? 'recovering'
          : activeThread.session.runState}
        <span class="status-dot state-dot-{threadStateKey}" aria-hidden="true"></span>
        <span class="status-harness">
          <span class="status-mono">{harnessBadge(activeThread.session.harness || activeThread.info.harness, agents)}</span>{#if activeThread.session.model}<span class="status-sep" aria-hidden="true">·</span><span class="status-model">{activeThread.session.model}{#if activeThread.session.effort}{' '}({activeThread.session.effort}){/if}</span>{/if}{#if activeThread.session.ultracode && (activeThread.session.harness || activeThread.info.harness) === 'claude'}<span class="status-sep" aria-hidden="true">·</span><span class="status-tag">ultracode</span>{/if}
        </span>
        {#if activeThread.session.branch}
          <span class="status-sep" aria-hidden="true">·</span>
          <span class="status-mono status-branch">{activeThread.session.branch}</span>
        {/if}
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-path truncate" title={activeThread.session.cwd || activeThread.info.cwd}>
          {activeThread.session.cwd || activeThread.info.cwd || '—'}
        </span>
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-state state-text-{threadStateKey}">
          {activeThread.session.recovering
            ? activeThread.session.runState === 'starting'
              ? 'Reconnecting…'
              : 'Recovering…'
            : activeThread.session.runState}
        </span>
        {@const activeSbxMode = activeThread.info.sandboxMode || ''}
        {@const activeSbxBackend = activeThread.info.sandboxBackend || ''}
        {#if isActiveSandboxMode(activeSbxMode)}
          <span class="status-sep" aria-hidden="true">·</span>
          <span
            class="status-sbx"
            title={`OS Sandbox: ${activeSbxMode}${activeSbxBackend ? ` (${activeSbxBackend})` : ''}`}
          >
            {formatSandboxBadge(activeSbxMode)}
          </span>
        {/if}
        {@const ctxInfo = formatContextUsage(
          activeThread.session.contextUsed,
          activeThread.session.contextSize,
        )}
        {@const costLabel = formatSessionCost(
          activeThread.session.costAmount,
          activeThread.session.costCurrency,
        )}
        {#if ctxInfo}
          <span class="status-sep" aria-hidden="true">·</span>
          <span class="status-ctx status-mono ctx-{ctxInfo.level}" title={ctxInfo.tooltip}>
            {ctxInfo.label}
          </span>
        {/if}
        {#if costLabel}
          <span class="status-sep" aria-hidden="true">·</span>
          <span class="status-cost status-mono" title="Session cost">{costLabel}</span>
        {/if}
      {:else if activeTab?.kind === 'ledger'}
        <span class="status-harness">Ledger</span>
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-mono">{activeTab.agent} #{formatLedgerId(activeTab.itemId)}</span>
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-path truncate" title={activeTab.repoPath}>{activeTab.repoPath}</span>
      {:else if activeTab?.kind === 'worker-diff'}
        <span class="status-harness">Diff</span>
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-mono">worker {activeTab.workerId}</span>
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-path truncate" title={activeTab.repoPath}>{activeTab.repoPath}</span>
      {:else if activeTab?.kind === 'swarm'}
        <span class="status-harness">Swarm</span>
      {:else if activeTab?.kind === 'subagent'}
        <span class="status-harness">Subagent</span>
        {#if activeTab.label}
          <span class="status-sep" aria-hidden="true">·</span>
          <span class="truncate" title={activeTab.label}>{activeTab.label}</span>
        {/if}
      {:else if activeTab?.kind === 'browser'}
        <span class="status-harness">Browser</span>
        {#if activeTab.label}
          <span class="status-sep" aria-hidden="true">·</span>
          <span class="truncate" title={activeTab.label}>{activeTab.label}</span>
        {/if}
      {:else if activeWorkspace}
        <span class="status-harness">{activeWorkspace.name}</span>
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-path truncate" title={activeWorkspace.roots[0] ?? ''}>
          {activeWorkspace.roots[0] ?? '—'}
        </span>
      {:else}
        <span class="status-empty" aria-live="polite">{loading ? 'Connecting…' : 'No workspace'}</span>
      {/if}
    </div>
    <div class="status-right">
      <span class="status-count">{paneCount} {paneCount === 1 ? 'pane' : 'panes'}</span>
      <span class="status-sep" aria-hidden="true">·</span>
      <span class="status-count">{threads.order.length} {threads.order.length === 1 ? 'thread' : 'threads'}</span>
      <span class="status-sep" aria-hidden="true">·</span>
      <span class="status-count">{windows.length} {windows.length === 1 ? 'window' : 'windows'}</span>
      {#if detachedWindows.size > 0}
        <span class="status-sep" aria-hidden="true">·</span>
        <span class="status-detached status-count">↗ {detachedWindows.size} detached</span>
      {/if}
      {#if pendingVaultRequests.length > 0}
        <button
          type="button"
          class="status-pill-btn warn"
          title="Pending agent Vault credential request"
          onclick={() => handleOpenVault()}
        >
          Vault ({pendingVaultRequests.length})
        </button>
      {/if}
      {#if voiceStatus}
        <button
          type="button"
          class="status-pill-btn"
          class:ok={voiceStatus.config.enabled && voiceStatus.engineInstalled && voiceStatus.activeModelReady}
          title="Local whisper.cpp Voice Mode (click for Voice Settings)"
          onclick={handleOpenVoiceSettings}
        >
          <span class="voice-dot" aria-hidden="true"></span>
          <span>
            {voiceStatus.config.enabled
              ? voiceStatus.engineInstalled && voiceStatus.activeModelReady
                ? voiceStatus.activeModelId
                : 'Voice setup'
              : 'Voice off'}
          </span>
        </button>
      {/if}
      <button
        type="button"
        class="status-pill-btn status-kbd"
        title="Open Quick Jump Console (Ctrl+~)"
        onclick={() => (paletteOpen = !paletteOpen)}
      >
        Ctrl+~
      </button>
      <span class="status-count status-dim">{uiPrefs.fontSize}px</span>
    </div>
  </footer>
</div>

<CommandPalette
  open={paletteOpen}
  items={paletteItems}
  onSelect={handlePaletteAction}
  onClose={() => (paletteOpen = false)}
/>

<ProjectOnboardingModal
  open={projectModalOpen}
  mode={projectModalMode}
  initialTab={projectModalTab}
  initialForceStopPrompt={projectModalForceStop}
  openSeq={projectModalOpenSeq}
  workspace={projectModalWorkspace}
  {client}
  prefs={uiPrefs}
  {agents}
  {modelRepo}
  onClose={() => (projectModalOpen = false)}
  onCompleteOnboarding={(res, opts) => void handleCompleteOnboarding(res, opts)}
  onProjectUpdated={handleProjectUpdated}
/>

{#if fallbackSettingsOpen}
  <SettingsModal
    open={fallbackSettingsOpen}
    embedded={false}
    focused={true}
    {client}
    prefs={uiPrefs}
    {agents}
    {workspaces}
    {activeWorkspaceId}
    tabRequest={fallbackSettingsTabRequest}
    onUpdatePrefs={handleUpdateUIPrefs}
    onClose={() => (fallbackSettingsOpen = false)}
  />
{/if}

<ContextMenu />

<style>
  .shell {
    display: flex;
    flex-direction: column;
    height: 100%;
    width: 100%;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    background: var(--bg);
    color: var(--fg);
  }

  .topbar {
    display: flex;
    align-items: center;
    gap: var(--topbar-gap, 8px);
    padding: 0 var(--topbar-gap, 10px);
    height: var(--topbar-min-height, 38px);
    min-height: var(--topbar-min-height, 38px);
    max-height: var(--topbar-min-height, 38px);
    font-size: var(--topbar-font-size, 12.5px);
    overflow: hidden;
    min-width: 320px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: none;
    flex-shrink: 0;
    --wails-draggable: drag;
    -webkit-app-region: drag;
  }

  .topbar.mac-inset {
    padding-left: var(--mac-traffic-inset, 78px);
  }

  .topbar-right {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .topbar button,
  .ghostty-tab-track,
  .ghostty-tab {
    --wails-draggable: no-drag;
    -webkit-app-region: no-drag;
  }

  .ghostty-tab-track {
    flex: 1 1 auto;
    min-width: 0;
    height: var(--topbar-pill-height, 30px);
    display: flex;
    align-items: stretch;
    gap: 2px;
    padding: 2px;
    border-radius: var(--topbar-radius, var(--radius-md, 8px));
    background: color-mix(in srgb, var(--fg) 4%, transparent);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    overflow: hidden;
  }

  :global([data-color-scheme='light']) .ghostty-tab-track {
    background: color-mix(in srgb, var(--fg) 5%, transparent);
  }

  .ghostty-tab {
    position: relative;
    flex: 1 1 0;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--topbar-gap, 8px);
    padding: 0 var(--topbar-pad-x, 10px);
    border-radius: max(2px, calc(var(--topbar-radius, var(--radius-md, 8px)) - 2px));
    color: var(--fg-muted);
    font-size: inherit;
    font-weight: 450;
    cursor: pointer;
    user-select: none;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ghostty-tab:hover:not(.selected) {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .ghostty-tab.selected {
    color: var(--fg);
    font-weight: 500;
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow:
      0 1px 2px rgba(0, 0, 0, 0.16),
      inset 0 0 0 1px var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  :global([data-color-scheme='light']) .ghostty-tab.selected {
    background: var(--bg-elevated);
    box-shadow:
      0 1px 2px rgba(0, 0, 0, 0.08),
      inset 0 0 0 1px var(--border);
  }

  .ghostty-tab.has-divider::after {
    content: '';
    position: absolute;
    right: -1.5px;
    top: 24%;
    bottom: 24%;
    width: 1px;
    background: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    pointer-events: none;
  }

  .ghostty-tab-label {
    flex: 1 1 auto;
    min-width: 0;
    text-align: center;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ghostty-tab-splits {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 4px;
    overflow: hidden;
  }

  .ghostty-split-seg {
    display: inline-flex;
    align-items: center;
    flex: 0 1 auto;
    min-width: 0;
    padding: 1px 6px;
    border: none;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: inherit;
    font-size: inherit;
    font-weight: inherit;
    cursor: pointer;
    opacity: 0.68;
    touch-action: manipulation;
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ghostty-split-seg.pane-selected {
    opacity: 1;
    font-weight: 500;
  }

  .ghostty-split-seg:hover {
    opacity: 1;
    background: var(--bg-hover);
  }

  .ghostty-split-sep {
    color: var(--fg-dim);
    flex-shrink: 0;
    font-size: 0.85em;
    opacity: 0.6;
  }

  .ghostty-tab-close {
    flex-shrink: 0;
    width: var(--topbar-icon-size, 18px);
    height: var(--topbar-icon-size, 18px);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: none;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    padding: 0;
    color: var(--fg-dim);
    font-size: inherit;
    line-height: 1;
    opacity: 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ghostty-tab-close :global(svg) {
    width: calc(var(--topbar-icon-size, 18px) * 0.6);
    height: calc(var(--topbar-icon-size, 18px) * 0.6);
  }

  .ghostty-tab:hover .ghostty-tab-close,
  .ghostty-tab:focus-within .ghostty-tab-close,
  .ghostty-tab-close:focus-visible {
    opacity: 1;
  }

  .ghostty-tab-close:hover {
    color: var(--fg);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .ghostty-tab-shortcut {
    flex-shrink: 0;
    min-width: var(--topbar-icon-size, 18px);
    text-align: right;
    color: var(--fg-dim);
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 0.82em;
    font-weight: 400;
    letter-spacing: -0.02em;
    opacity: 0.72;
    pointer-events: none;
  }

  .ghostty-tab.selected .ghostty-tab-shortcut {
    color: var(--fg-muted);
    opacity: 0.88;
  }

  .topbar-brand {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--fg);
    opacity: 0.88;
    padding: 0 2px;
    pointer-events: none;
  }

  .topbar-brand :global(svg) {
    width: calc(var(--topbar-icon-size, 18px) * 0.88);
    height: calc(var(--topbar-icon-size, 18px) * 0.88);
  }

  .ghostty-add-btn {
    width: var(--topbar-pill-height, 30px);
    height: var(--topbar-pill-height, 30px);
    padding: 0;
    border-radius: var(--topbar-radius, var(--radius-sm, 6px));
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg-muted);
    line-height: 1;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ghostty-add-btn :global(svg) {
    width: calc(var(--topbar-icon-size, 18px) * 0.78);
    height: calc(var(--topbar-icon-size, 18px) * 0.78);
  }

  .ghostty-add-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .win-controls {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    margin-left: 2px;
    --wails-draggable: no-drag;
    -webkit-app-region: no-drag;
  }

  .topbar-btn {
    font-size: 12px;
    color: var(--fg-muted);
  }

  .win-ctrl-btn {
    width: 28px;
    height: var(--topbar-pill-height, 26px);
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg-muted);
    font-size: 12px;
    line-height: 1;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .win-ctrl-btn:hover {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: transparent;
  }

  .win-close-btn:hover {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
    border-color: transparent;
  }

  .zoom-pill {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    height: calc(var(--topbar-pill-height, 30px) * 0.82);
    font-size: calc(var(--topbar-font-size, 12px) * 0.88);
    font-weight: 500;
    padding: 0 var(--topbar-pad-x, 10px);
    border-radius: var(--radius-pill, 999px);
    border: 1px solid transparent;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .zoom-pill:hover {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    border-color: transparent;
    color: var(--accent);
  }

  .body {
    display: flex;
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: hidden;
  }

  .stage {
    flex: 1 1 auto;
    padding: 0;
    overflow: hidden;
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    position: relative;
  }

  .toast-region {
    flex-shrink: 0;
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
    gap: 8px;
    margin: 8px 12px 0;
    padding: 7px 10px 7px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid color-mix(in srgb, var(--err) 28%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
    color: var(--fg);
    font-size: 12px;
    min-width: 0;
  }

  .error-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--err);
    flex-shrink: 0;
  }

  .error-text {
    flex: 1 1 auto;
    min-width: 0;
    color: var(--err);
  }

  .error-dismiss {
    flex-shrink: 0;
    font-size: 11px;
    font-weight: 500;
    padding: 3px 8px;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .error-dismiss:hover {
    background: var(--bg-hover);
    border-color: transparent;
    color: var(--fg);
  }

  .statusline {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 0 12px;
    height: 26px;
    min-height: 26px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    font-size: 11px;
    white-space: nowrap;
    overflow: hidden;
    flex-shrink: 0;
  }

  .status-left,
  .status-right {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .status-right {
    flex-shrink: 0;
  }

  .status-sep {
    color: var(--fg-dim);
    opacity: 0.55;
    flex-shrink: 0;
    user-select: none;
  }

  .status-harness {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    color: var(--fg);
    font-weight: 500;
    flex-shrink: 0;
  }

  .status-model {
    color: var(--fg-muted);
    font-weight: 400;
  }

  .status-tag {
    color: var(--accent);
    font-size: 10px;
    font-weight: 500;
  }

  .status-mono {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .status-branch {
    color: var(--fg-muted);
    flex-shrink: 0;
    max-width: 180px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .status-path {
    font-family: var(--font-mono);
    color: var(--fg-dim);
    min-width: 0;
  }

  .status-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .status-dim {
    color: var(--fg-dim);
  }

  .status-empty {
    color: var(--fg-dim);
  }

  .status-detached {
    color: var(--accent);
    flex-shrink: 0;
  }

  .status-sbx {
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 500;
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-xs, 4px);
    flex-shrink: 0;
  }

  .status-ctx {
    color: var(--fg-muted);
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .status-ctx.ctx-warn {
    color: var(--warn);
  }

  .status-ctx.ctx-err {
    color: var(--err);
  }

  .status-cost {
    color: var(--fg-dim);
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .status-state {
    flex-shrink: 0;
    font-weight: 500;
    text-transform: capitalize;
  }

  .status-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .state-dot-idle {
    background: var(--ok);
  }

  .state-dot-running,
  .state-dot-starting {
    background: var(--accent);
  }

  .state-dot-waiting-permission,
  .state-dot-recovering {
    background: var(--warn);
  }

  .state-dot-error {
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

  .status-pill-btn {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 6px;
    line-height: 1.4;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .status-pill-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: transparent;
  }

  .status-pill-btn.ok {
    color: var(--ok);
  }

  .voice-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: var(--fg-dim);
    flex-shrink: 0;
  }

  .status-pill-btn.ok .voice-dot {
    background: var(--ok);
  }

  .status-pill-btn.warn {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-color: transparent;
  }

  .status-pill-btn.warn:hover {
    background: color-mix(in srgb, var(--warn) 20%, transparent);
    color: var(--warn);
  }

  .status-kbd {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-dim);
    background: color-mix(in srgb, var(--fg) 5%, transparent);
    padding: 1px 5px;
  }

  .status-kbd:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (prefers-reduced-motion: reduce) {
    .ghostty-tab,
    .ghostty-split-seg,
    .ghostty-tab-close,
    .ghostty-add-btn,
    .win-ctrl-btn,
    .zoom-pill,
    .error-dismiss,
    .status-pill-btn {
      transition: none;
    }
  }
</style>
