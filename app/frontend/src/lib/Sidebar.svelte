<script lang="ts">
  import ApexLogo from './ApexLogo.svelte';
  import ApexSelect from './ApexSelect.svelte';
  import ApexDrawers from './ApexDrawers.svelte';
  import { harnessBadge, type BackendClient } from './backend';
  import { copyText, openContextMenu, type ContextMenuItem } from './contextMenu';
  import { subagentTabId, THREAD_DRAG_MIME } from './layout';
  import {
    extractNativeSubagents,
    nativeSubagentBadge,
    type NativeSubagentItem,
  } from './subagents';
  import {
    envStateLabel,
    envStateTone,
    isActiveSandboxMode,
    isNonLocalTarget,
    sandboxModeLabel,
  } from './env';
  import { formatEnvBadge, type ProjectModalTab } from './onboarding';
  import {
    buildThreadTree,
    resolveWorkerRepoRoot,
    type ThreadsState,
    type ThreadTreeRow,
  } from './threads';
  import type {
    AddWorkspaceRequest,
    AgentInfo,
    AgySwarmSnapshot,
    ApexChangedEvent,
    CreateThreadRequest,
    EnvironmentStatus,
    SidebarPlacement,
    SidebarSectionId,
    SidebarSide,
    WindowInfo,
    Workspace,
  } from './types';

  interface Props {
    side: SidebarSide;
    collapsed: boolean;
    placement: SidebarPlacement;
    defaultHarness?: string;
    onToggleCollapse: () => void;
    onMoveSection: (section: SidebarSectionId, target: SidebarSide) => void;
    onSpawnWindow: () => void;
    onOpenSettings: () => void;
    client: BackendClient;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    workspaceError: string | null;
    envStatusByWorkspace?: Record<string, EnvironmentStatus>;
    threads: ThreadsState;
    visibleThreadIds: ReadonlySet<string>;
    detachedWindows: ReadonlyMap<string, WindowInfo>;
    activeThreadId: string | null;
    activeTabId?: string | null;
    agySwarms?: Record<string, AgySwarmSnapshot>;
    agents: AgentInfo[];
    windows: WindowInfo[];
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    focusRefreshTick: number;
    onSelectWorkspace: (id: string) => void;
    onAddWorkspace: (req: AddWorkspaceRequest) => Promise<boolean>;
    onRemoveWorkspace: (id: string) => Promise<void>;
    onPinWorkspace: (id: string, pinned: boolean) => Promise<void>;
    onDismissWorkspaceError: () => void;
    onLaunchThread: (req: CreateThreadRequest, mode: 'active' | 'split') => Promise<boolean>;
    onFocusThread: (threadId: string) => void;
    onOpenNativeSubagent?: (parentThreadId: string, subagentId: string, label?: string) => void;
    onSplitOpenThread: (threadId: string) => void;
    onDetachThread: (threadId: string) => Promise<void>;
    onRedockThread: (threadId: string) => Promise<void>;
    onFocusDetachedThread: (threadId: string) => Promise<void>;
    onArchiveThread: (threadId: string) => Promise<void>;
    onUnarchiveThread: (threadId: string) => Promise<void>;
    onCloseThread: (threadId: string) => Promise<void>;
    onFocusWindow: (id: string) => Promise<void>;
    onCloseWindow: (id: string) => Promise<void>;
    onOpenLedger: (
      repoRoot: string,
      agent: string,
      itemId: number,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onOpenWorkerDiff: (
      repoRoot: string,
      workerId: string,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onOpenOnboarding?: () => void;
    onManageProject?: (ws: Workspace, tab?: ProjectModalTab) => void;
    onStartEnvironment?: (ws: Workspace) => Promise<void>;
    onStopEnvironment?: (ws: Workspace) => Promise<void>;
    onAttachEnvironment?: (ws: Workspace) => Promise<void>;
    onBrowseGuestFiles?: (ws: Workspace) => void;
  }

  let {
    side,
    collapsed,
    placement,
    defaultHarness = '',
    onToggleCollapse,
    onMoveSection,
    onSpawnWindow,
    onOpenSettings,
    client,
    workspaces,
    activeWorkspaceId,
    workspaceError,
    envStatusByWorkspace = {},
    threads,
    visibleThreadIds,
    detachedWindows,
    activeThreadId,
    activeTabId = null,
    agySwarms = {},
    agents,
    windows,
    apexRevision,
    lastApexEvent,
    focusRefreshTick,
    onSelectWorkspace,
    onAddWorkspace,
    onRemoveWorkspace,
    onPinWorkspace,
    onDismissWorkspaceError,
    onLaunchThread,
    onFocusThread,
    onOpenNativeSubagent,
    onSplitOpenThread,
    onDetachThread,
    onRedockThread,
    onFocusDetachedThread,
    onArchiveThread,
    onUnarchiveThread,
    onCloseThread,
    onFocusWindow,
    onCloseWindow,
    onOpenLedger,
    onOpenWorkerDiff,
    onOpenOnboarding,
    onManageProject,
    onStartEnvironment,
    onStopEnvironment,
    onAttachEnvironment,
    onBrowseGuestFiles,
  }: Props = $props();

  // Auto-collapse (self-hide) hover peek state when sidebar is unpinned (collapsed === true).
  let shellEl = $state<HTMLDivElement | null>(null);
  let peekOpen = $state(false);
  let leaveTimer: ReturnType<typeof setTimeout> | null = null;

  function clearLeaveTimer(): void {
    if (leaveTimer !== null) {
      clearTimeout(leaveTimer);
      leaveTimer = null;
    }
  }

  function handleShellMouseEnter(): void {
    clearLeaveTimer();
    if (collapsed) {
      peekOpen = true;
    }
  }

  function handleShellMouseLeave(): void {
    if (!collapsed) return;
    clearLeaveTimer();
    leaveTimer = setTimeout(() => {
      leaveTimer = null;
      const active = document.activeElement as HTMLElement | null;
      if (
        active &&
        shellEl?.contains(active) &&
        (active.tagName === 'INPUT' || active.tagName === 'TEXTAREA' || active.tagName === 'SELECT')
      ) {
        return;
      }
      peekOpen = false;
    }, 240);
  }

  function handleTogglePin(): void {
    clearLeaveTimer();
    peekOpen = false;
    onToggleCollapse();
  }

  $effect(() => {
    if (!collapsed) {
      clearLeaveTimer();
      peekOpen = false;
    }
  });

  $effect(() => {
    return () => clearLeaveTimer();
  });

  // Add workspace form state (Folder picker or Clone from Git)
  let showAddWorkspace = $state(false);
  let addWsMode = $state<'folder' | 'git'>('folder');
  let newWsName = $state('');
  let newWsRoots = $state('');
  let cloneGitUrl = $state('');
  let cloneParentDir = $state('');
  let addingWs = $state(false);
  let addWsLocalError = $state<string | null>(null);

  // Quick-launch thread form state (In Workspace or Workspaceless Scratch)
  let launchMode = $state<'workspace' | 'scratch'>('workspace');
  let launchWorkspaceId = $state('');
  let launchHarness = $state('agy');
  let launching = $state(false);
  let launchError = $state<string | null>(null);

  let windowsExpanded = $state(true);

  let otherSide = $derived<SidebarSide>(side === 'left' ? 'right' : 'left');
  let moveGlyph = $derived(side === 'left' ? '→' : '←');
  let moveTitle = $derived(`Move to ${otherSide} sidebar`);
  let showWorkspaces = $derived(placement.workspaces === side);
  let showThreads = $derived(placement.threads === side);
  let showApex = $derived(placement.apex === side);
  let showWindows = $derived(placement.windows === side);
  let hasAnySection = $derived(showWorkspaces || showThreads || showApex || showWindows);

  // Sync default harness preference when updated in Settings.
  $effect(() => {
    if (defaultHarness && agents.some((a) => a.id === defaultHarness)) {
      launchHarness = defaultHarness;
    }
  });

  // Keep launchWorkspaceId synced with activeWorkspaceId when valid.
  $effect(() => {
    if (activeWorkspaceId && workspaces.some((w) => w.id === activeWorkspaceId)) {
      launchWorkspaceId = activeWorkspaceId;
    } else if (!workspaces.some((w) => w.id === launchWorkspaceId)) {
      launchWorkspaceId = workspaces[0]?.id ?? '';
    }
  });

  // Default launchHarness to first available agent if current selection isn't listed.
  $effect(() => {
    if (agents.length === 0) return;
    if (!agents.some((a) => a.id === launchHarness)) {
      const firstAvail = agents.find((a) => a.available) ?? agents[0];
      launchHarness = firstAvail.id;
    }
  });

  let activeWorkspace = $derived(
    workspaces.find((w) => w.id === activeWorkspaceId) ?? workspaces[0] ?? null,
  );

  let workspaceById = $derived.by(() => {
    const map = new Map<string, Workspace>();
    for (const ws of workspaces) {
      map.set(ws.id, ws);
    }
    return map;
  });

  let showArchived = $state(false);

  let rosterThreads = $derived.by(() =>
    threads.order
      .map((id) => threads.byId[id])
      .filter((rec): rec is NonNullable<typeof rec> => Boolean(rec) && !rec.info.archived),
  );

  let archivedThreads = $derived.by(() =>
    threads.order
      .map((id) => threads.byId[id])
      .filter((rec): rec is NonNullable<typeof rec> => Boolean(rec) && Boolean(rec.info.archived)),
  );

  // Per-project collapsible thread groups (expanded by default).
  let collapsedThreadGroups = $state<Record<string, boolean>>({});

  function toggleThreadGroup(groupKey: string): void {
    collapsedThreadGroups = {
      ...collapsedThreadGroups,
      [groupKey]: !collapsedThreadGroups[groupKey],
    };
  }

  // Group child MCP subagents/workers under their root conversation so they appear as a single
  // clickable collapsed subagents row alongside harness-native subagents.
  let expandedSubagentGroups = $state<Record<string, boolean>>({});

  function toggleSubagentGroup(parentThreadId: string): void {
    expandedSubagentGroups = {
      ...expandedSubagentGroups,
      [parentThreadId]: !expandedSubagentGroups[parentThreadId],
    };
  }

  const SCRATCH_GROUP_KEY = '__scratch__';

  interface ProjectThreadGroup {
    key: string;
    label: string;
    workspaceId: string | null;
    isScratch: boolean;
    roots: ThreadTreeRow[];
    childrenByParent: Record<string, ThreadTreeRow[]>;
    nativeByParent: Record<string, NativeSubagentItem[]>;
  }

  function buildGroupedTree(records: typeof rosterThreads): {
    roots: ThreadTreeRow[];
    childrenByParent: Record<string, ThreadTreeRow[]>;
    nativeByParent: Record<string, NativeSubagentItem[]>;
  } {
    const rows = buildThreadTree(records);
    const roots: ThreadTreeRow[] = [];
    const childrenByParent: Record<string, ThreadTreeRow[]> = {};
    let currentRootId = '';
    for (const row of rows) {
      if (row.depth === 0) {
        currentRootId = row.record.info.threadId;
        roots.push(row);
      } else if (currentRootId) {
        if (!childrenByParent[currentRootId]) {
          childrenByParent[currentRootId] = [];
        }
        childrenByParent[currentRootId].push(row);
      }
    }
    const nativeByParent: Record<string, NativeSubagentItem[]> = {};
    for (const root of roots) {
      const tid = root.record.info.threadId;
      const native = extractNativeSubagents(root.record, agySwarms[tid] ?? null);
      if (native.length > 0) {
        nativeByParent[tid] = native;
      }
    }
    return { roots, childrenByParent, nativeByParent };
  }

  let projectThreadGroups = $derived.by((): ProjectThreadGroup[] => {
    if (rosterThreads.length === 0) return [];

    const byTid = new Map<string, (typeof rosterThreads)[number]>();
    for (const rec of rosterThreads) {
      byTid.set(rec.info.threadId, rec);
    }

    const resolveGroupKey = (rec: (typeof rosterThreads)[number]): string => {
      let cur: (typeof rosterThreads)[number] | undefined = rec;
      const seen = new Set<string>();
      while (cur) {
        if (cur.info.scratch) return SCRATCH_GROUP_KEY;
        if (cur.info.workspaceId) return cur.info.workspaceId;
        const pid = cur.info.parentThreadId;
        if (!pid || seen.has(pid)) break;
        seen.add(pid);
        cur = byTid.get(pid);
      }
      return SCRATCH_GROUP_KEY;
    };

    const buckets = new Map<string, typeof rosterThreads>();
    for (const rec of rosterThreads) {
      const key = resolveGroupKey(rec);
      const list = buckets.get(key);
      if (list) {
        list.push(rec);
      } else {
        buckets.set(key, [rec]);
      }
    }

    const groups: ProjectThreadGroup[] = [];
    const consumed = new Set<string>();

    // 1. Known workspaces in user-defined order.
    for (const ws of workspaces) {
      const recs = buckets.get(ws.id);
      if (!recs || recs.length === 0) continue;
      consumed.add(ws.id);
      const tree = buildGroupedTree(recs);
      groups.push({
        key: ws.id,
        label: ws.name,
        workspaceId: ws.id,
        isScratch: false,
        ...tree,
      });
    }

    // 2. Any remaining non-scratch workspaceIds not currently in `workspaces`.
    for (const [key, recs] of buckets.entries()) {
      if (key === SCRATCH_GROUP_KEY || consumed.has(key) || recs.length === 0) continue;
      consumed.add(key);
      const tree = buildGroupedTree(recs);
      groups.push({
        key,
        label: key,
        workspaceId: key,
        isScratch: false,
        ...tree,
      });
    }

    // 3. Projectless / unbound threads at the bottom.
    const scratchRecs = buckets.get(SCRATCH_GROUP_KEY);
    if (scratchRecs && scratchRecs.length > 0) {
      const tree = buildGroupedTree(scratchRecs);
      groups.push({
        key: SCRATCH_GROUP_KEY,
        label: 'Projectless',
        workspaceId: null,
        isScratch: true,
        ...tree,
      });
    }

    return groups;
  });

  let totalRootThreads = $derived(
    projectThreadGroups.reduce((sum, g) => sum + g.roots.length, 0),
  );

  // Child windows grouped per workspace (detached thread windows belonging to that workspace).
  let workspaceChildWindows = $derived.by(() => {
    const map: Record<string, WindowInfo[]> = {};
    for (const win of windows) {
      if (win.kind !== 'detached' || !win.threadId) continue;
      const wsId = threads.byId[win.threadId]?.info.workspaceId;
      if (!wsId) continue;
      if (!map[wsId]) map[wsId] = [];
      map[wsId].push(win);
    }
    return map;
  });

  // External windows box: only external (non-main) windows not owned as a workspace child window.
  let externalWindows = $derived(
    windows.filter((win) => {
      if (win.kind === 'main') return false;
      if (win.kind === 'detached' && win.threadId) {
        const wsId = threads.byId[win.threadId]?.info.workspaceId;
        if (wsId && workspaces.some((w) => w.id === wsId)) return false;
      }
      return true;
    }),
  );

  function workspaceKindBadge(ws: Workspace): string {
    switch (ws.kind) {
      case 'single-repo':
        return 'repo';
      case 'multi-repo':
        return `${ws.repos.length || ws.roots.length} repos`;
      case 'directory':
        return 'dir';
    }
  }

  async function handlePickFolder(target: 'add' | 'clone'): Promise<void> {
    addWsLocalError = null;
    try {
      const picked = await client.pickFolder(
        target === 'add' ? 'Select Workspace Folder' : 'Select Clone Destination',
      );
      if (!picked) return;
      if (target === 'add') {
        newWsRoots = picked;
      } else {
        cloneParentDir = picked;
      }
    } catch (err) {
      addWsLocalError = err instanceof Error ? err.message : String(err);
    }
  }

  async function handleAddWorkspaceSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (addingWs) return;
    addWsLocalError = null;

    if (addWsMode === 'git') {
      const url = cloneGitUrl.trim();
      if (!url) return;
      addingWs = true;
      try {
        const ws = await client.cloneWorkspace({
          url,
          parentDir: cloneParentDir.trim() || undefined,
          name: newWsName.trim() || undefined,
        });
        onSelectWorkspace(ws.id);
        cloneGitUrl = '';
        cloneParentDir = '';
        newWsName = '';
        showAddWorkspace = false;
      } catch (err) {
        addWsLocalError = err instanceof Error ? err.message : String(err);
      } finally {
        addingWs = false;
      }
      return;
    }

    const roots = newWsRoots
      .split(/[\n,]/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (roots.length === 0) return;

    addingWs = true;
    try {
      const ok = await onAddWorkspace({
        name: newWsName.trim() || undefined,
        roots,
      });
      if (ok) {
        newWsName = '';
        newWsRoots = '';
        showAddWorkspace = false;
      }
    } finally {
      addingWs = false;
    }
  }

  async function handleLaunch(mode: 'active' | 'split'): Promise<void> {
    if (launching) return;
    const isScratch = launchMode === 'scratch';
    const wsId = isScratch ? '' : launchWorkspaceId || activeWorkspaceId || workspaces[0]?.id || '';
    if (!isScratch && !wsId) {
      launchError = 'Select a workspace or choose Projectless.';
      return;
    }
    launching = true;
    launchError = null;
    try {
      await onLaunchThread(
        {
          workspaceId: wsId,
          scratch: isScratch,
          harness: launchHarness,
        },
        mode,
      );
    } catch (err) {
      launchError = err instanceof Error ? err.message : String(err);
    } finally {
      launching = false;
    }
  }

  function handleThreadDragStart(event: DragEvent, threadId: string): void {
    if (!event.dataTransfer) return;
    event.dataTransfer.setData(THREAD_DRAG_MIME, threadId);
    event.dataTransfer.setData('text/plain', threadId);
    event.dataTransfer.effectAllowed = 'move';
  }

  function handleSectionHeadContextMenu(event: MouseEvent, section: SidebarSectionId): void {
    openContextMenu(event, [
      {
        label: `Move to ${otherSide === 'left' ? 'Left' : 'Right'} Sidebar`,
        action: () => onMoveSection(section, otherSide),
      },
      {
        label: `Collapse ${side === 'left' ? 'Left' : 'Right'} Sidebar`,
        action: () => onToggleCollapse(),
      },
      { kind: 'separator' },
      {
        label: 'Settings',
        action: () => onOpenSettings(),
      },
    ]);
  }

  function handleWorkspaceContextMenu(event: MouseEvent, ws: Workspace): void {
    const items: ContextMenuItem[] = [
      {
        label: 'Select Workspace',
        action: () => onSelectWorkspace(ws.id),
      },
      {
        label: 'New Thread in Workspace',
        action: () => {
          void onLaunchThread({ workspaceId: ws.id, harness: launchHarness }, 'active');
        },
      },
      {
        label: 'Split New Thread in Workspace',
        action: () => {
          void onLaunchThread({ workspaceId: ws.id, harness: launchHarness }, 'split');
        },
      },
      { kind: 'separator' },
      {
        label: ws.pinned ? 'Unpin Workspace' : 'Pin Workspace',
        action: () => void onPinWorkspace(ws.id, !ws.pinned),
      },
    ];
    if (ws.roots[0]) {
      items.push({
        label: 'Copy Path',
        action: () => copyText(ws.roots[0]),
      });
    }
    if (onManageProject) {
      items.push(
        { kind: 'separator' },
        {
          label: 'Project Config & Offload…',
          action: () => onManageProject(ws, 'config'),
        },
        {
          label: 'Environment…',
          action: () => onManageProject(ws, 'environment'),
        },
        {
          label: 'Relocate Directory…',
          action: () => onManageProject(ws, 'relocate'),
        },
      );
    }
    if (isNonLocalTarget(ws.envTarget)) {
      const envSt = envStatusByWorkspace[ws.id];
      const envItems: ContextMenuItem[] = [];
      if (onStartEnvironment) {
        envItems.push({
          label: 'Start Environment',
          disabled: envSt?.state === 'running' || envSt?.state === 'ready' || envSt?.state === 'starting',
          action: () => void onStartEnvironment(ws),
        });
      }
      if (onStopEnvironment) {
        envItems.push({
          label: 'Stop Environment',
          disabled: envSt?.state === 'stopped' || envSt?.state === 'stopping',
          action: () => void onStopEnvironment(ws),
        });
      }
      if (onAttachEnvironment) {
        envItems.push({
          label: 'Attach Terminal',
          action: () => void onAttachEnvironment(ws),
        });
      }
      if (onBrowseGuestFiles) {
        envItems.push({
          label: 'Browse Guest Files',
          action: () => onBrowseGuestFiles(ws),
        });
      }
      if (envItems.length > 0) {
        items.push({ kind: 'separator' }, ...envItems);
      }
    }
    items.push(
      { kind: 'separator' },
      {
        label: 'Remove Workspace',
        danger: true,
        action: () => void onRemoveWorkspace(ws.id),
      },
    );
    openContextMenu(event, items);
  }

  function handleThreadContextMenu(
    event: MouseEvent,
    tid: string,
    title: string,
    isDetached: boolean,
    workerId: string | undefined,
    workerRepoRoot: string | null,
    cwd?: string,
  ): void {
    const items: ContextMenuItem[] = [
      {
        label: isDetached ? 'Focus Floating Window' : 'Open in Active Pane',
        action: () => {
          if (isDetached) {
            void onFocusDetachedThread(tid);
          } else {
            onFocusThread(tid);
          }
        },
      },
    ];
    if (!isDetached) {
      items.push(
        {
          label: 'Open in Split Pane',
          action: () => onSplitOpenThread(tid),
        },
        {
          label: 'Pop Out to External Window',
          action: () => void onDetachThread(tid),
        },
      );
    } else {
      items.push({
        label: 'Re-dock to Main Window',
        action: () => void onRedockThread(tid),
      });
    }
    if (workerId && workerRepoRoot) {
      items.push({
        label: `Open Worker ${workerId} Diff`,
        action: () => onOpenWorkerDiff(workerRepoRoot, workerId, 'split', `w${workerId} ${title}`),
      });
    }
    items.push(
      { kind: 'separator' },
      ...(cwd
        ? [
            {
              label: 'Copy Folder Path',
              action: () => copyText(cwd),
            },
          ]
        : []),
      {
        label: 'Copy Thread ID',
        action: () => copyText(tid),
      },
      { kind: 'separator' },
      {
        label: 'Archive Thread',
        action: () => void onArchiveThread(tid),
      },
      {
        label: 'Delete Thread',
        danger: true,
        action: () => void onCloseThread(tid),
      },
    );
    openContextMenu(event, items);
  }

  function handleArchivedThreadContextMenu(event: MouseEvent, tid: string): void {
    openContextMenu(event, [
      {
        label: 'Restore Thread',
        action: () => void onUnarchiveThread(tid),
      },
      {
        label: 'Copy Thread ID',
        action: () => copyText(tid),
      },
      { kind: 'separator' },
      {
        label: 'Delete Thread',
        danger: true,
        action: () => void onCloseThread(tid),
      },
    ]);
  }

  function handleWindowContextMenu(event: MouseEvent, win: WindowInfo): void {
    openContextMenu(event, [
      {
        label: 'Focus Window',
        action: () => void onFocusWindow(win.id),
      },
      { kind: 'separator' },
      {
        label: win.kind === 'detached' ? 'Re-dock Window' : 'Close Window',
        danger: win.kind !== 'detached',
        action: () => void onCloseWindow(win.id),
      },
    ]);
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  bind:this={shellEl}
  class="sidebar-shell"
  class:sidebar-shell-right={side === 'right'}
  class:collapsed
  class:peeking={collapsed && peekOpen}
  data-slot="sidebar-shell"
  data-side={side}
  data-state={collapsed ? (peekOpen ? 'peeking' : 'collapsed') : 'pinned'}
  onmouseenter={handleShellMouseEnter}
  onmouseleave={handleShellMouseLeave}
>
  <div
    class="sidebar-edge-trigger"
    class:sidebar-edge-trigger-right={side === 'right'}
    aria-hidden="true"
  ></div>

<aside
  class="sidebar"
  class:sidebar-right={side === 'right'}
  data-slot="sidebar"
  aria-label={side === 'left' ? 'Left sidebar' : 'Right sidebar'}
  aria-hidden={collapsed && !peekOpen}
  inert={collapsed && !peekOpen}
>
  <div class="sidebar-top" data-slot="sidebar-header">
    {#if side === 'left'}
      <button
        type="button"
        class="sidebar-top-btn"
        title="Settings (Cmd/Ctrl+K)"
        onclick={onOpenSettings}
      >
        <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <circle cx="8" cy="8" r="2.2" />
          <path d="M13.2 8a5.2 5.2 0 0 0-.08-.9l1.38-1.08-1.3-2.25-1.64.54a5.2 5.2 0 0 0-1.56-.9L9.65 1.7h-2.6l-.35 1.71a5.2 5.2 0 0 0-1.56.9l-1.64-.54-1.3 2.25L3.58 7.1a5.2 5.2 0 0 0 0 1.8L2.2 9.98l1.3 2.25 1.64-.54c.47.38 1 .69 1.56.9l.35 1.71h2.6l.35-1.71c.56-.21 1.09-.52 1.56-.9l1.64.54 1.3-2.25-1.38-1.08c.05-.3.08-.6.08-.9Z" />
        </svg>
        <span>Settings</span>
      </button>
      <button
        type="button"
        class="sidebar-top-btn pin-btn"
        class:pinned={!collapsed}
        title={collapsed
          ? 'Pin left sidebar open (Cmd/Ctrl+[ or Cmd/Ctrl+B)'
          : 'Unpin left sidebar to auto-collapse (Cmd/Ctrl+[ or Cmd/Ctrl+B)'}
        aria-label={collapsed ? 'Pin left sidebar open' : 'Unpin left sidebar'}
        aria-pressed={!collapsed}
        onclick={handleTogglePin}
      >
        <svg class="pin-icon" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
          <path
            fill="currentColor"
            d="M9.828 1.828a1 1 0 0 1 1.414 0l2.93 2.93a1 1 0 0 1-.235 1.595l-2.31 1.155-.524 2.617a1 1 0 0 1-1.688.51L7.12 8.34 3.53 11.93a.75.75 0 0 1-1.06-1.06l3.59-3.59-2.295-2.295a1 1 0 0 1 .51-1.688l2.617-.524 1.155-2.31a1 1 0 0 1 1.781.365Z"
          />
        </svg>
      </button>
    {:else}
      <button
        type="button"
        class="sidebar-top-btn pin-btn"
        class:pinned={!collapsed}
        title={collapsed
          ? 'Pin right sidebar open (Cmd/Ctrl+] or Cmd/Ctrl+Shift+B)'
          : 'Unpin right sidebar to auto-collapse (Cmd/Ctrl+] or Cmd/Ctrl+Shift+B)'}
        aria-label={collapsed ? 'Pin right sidebar open' : 'Unpin right sidebar'}
        aria-pressed={!collapsed}
        onclick={handleTogglePin}
      >
        <svg class="pin-icon" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
          <path
            fill="currentColor"
            d="M9.828 1.828a1 1 0 0 1 1.414 0l2.93 2.93a1 1 0 0 1-.235 1.595l-2.31 1.155-.524 2.617a1 1 0 0 1-1.688.51L7.12 8.34 3.53 11.93a.75.75 0 0 1-1.06-1.06l3.59-3.59-2.295-2.295a1 1 0 0 1 .51-1.688l2.617-.524 1.155-2.31a1 1 0 0 1 1.781.365Z"
          />
        </svg>
      </button>
      <button
        type="button"
        class="sidebar-top-btn"
        title="New external window (Cmd/Ctrl+Shift+T)"
        onclick={onSpawnWindow}
      >
        <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
          <line x1="8" y1="3" x2="8" y2="13" />
          <line x1="3" y1="8" x2="13" y2="8" />
        </svg>
        <span>Window</span>
      </button>
    {/if}
  </div>

  {#if !hasAnySection}
    <div class="muted empty-sidebar">No sections assigned</div>
  {/if}

  <!-- WORKSPACES -->
  {#if showWorkspaces}
  <section class="panel" data-slot="sidebar-section">
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="section-head" oncontextmenu={(e) => handleSectionHeadContextMenu(e, 'workspaces')}>
      <span class="section-title">Workspaces</span>
      <div class="head-actions">
        {#if onOpenOnboarding}
          <button
            type="button"
            class="head-btn onboard-head-btn"
            title="Guided Project Onboarding (new, clone, offload, config)"
            aria-label="Guided project onboarding"
            onclick={onOpenOnboarding}
          >
            ✦
          </button>
        {/if}
        <button
          type="button"
          class="head-btn"
          title="Quick add workspace"
          aria-label={showAddWorkspace ? 'Close add workspace form' : 'Add workspace'}
          aria-expanded={showAddWorkspace}
          onclick={() => (showAddWorkspace = !showAddWorkspace)}
        >
          {showAddWorkspace ? '−' : '+'}
        </button>
        <button
          type="button"
          class="head-btn move-btn"
          title={moveTitle}
          aria-label={`Move Workspaces to ${otherSide} sidebar`}
          onclick={() => onMoveSection('workspaces', otherSide)}
        >
          {moveGlyph}
        </button>
      </div>
    </div>

    {#if workspaceError}
      <div class="inline-err" role="alert" aria-live="polite">
        <span>{workspaceError}</span>
        <button type="button" class="icon-btn" onclick={onDismissWorkspaceError} aria-label="Dismiss error">
          ×
        </button>
      </div>
    {/if}

    {#if showAddWorkspace}
      <form class="mini-form" onsubmit={handleAddWorkspaceSubmit}>
        <div class="mode-tabs" role="tablist" aria-label="Workspace source">
          <button
            type="button"
            class="seg-btn"
            class:seg-active={addWsMode === 'folder'}
            role="tab"
            aria-selected={addWsMode === 'folder'}
            onclick={() => {
              addWsMode = 'folder';
              addWsLocalError = null;
            }}
          >
            Folder
          </button>
          <button
            type="button"
            class="seg-btn"
            class:seg-active={addWsMode === 'git'}
            role="tab"
            aria-selected={addWsMode === 'git'}
            onclick={() => {
              addWsMode = 'git';
              addWsLocalError = null;
            }}
          >
            Clone Git
          </button>
        </div>

        {#if addWsMode === 'folder'}
          <div class="form-row">
            <input
              type="text"
              class="grow"
              bind:value={newWsRoots}
              placeholder="Select folder…"
              aria-label="Workspace folder"
              autocomplete="off"
              spellcheck="false"
              disabled={addingWs}
              required
            />
            <button
              type="button"
              class="mini"
              disabled={addingWs}
              onclick={() => void handlePickFolder('add')}
            >
              Browse…
            </button>
          </div>
        {:else}
          <input
            type="text"
            bind:value={cloneGitUrl}
            placeholder="https://github.com/org/repo.git"
            aria-label="Git repository URL"
            autocomplete="off"
            spellcheck="false"
            disabled={addingWs}
            required
          />
          <div class="form-row">
            <input
              type="text"
              class="grow"
              bind:value={cloneParentDir}
              placeholder="Destination (default ~/Documents/GitHub)…"
              aria-label="Clone destination directory"
              autocomplete="off"
              spellcheck="false"
              disabled={addingWs}
            />
            <button
              type="button"
              class="mini"
              disabled={addingWs}
              onclick={() => void handlePickFolder('clone')}
            >
              Browse…
            </button>
          </div>
        {/if}

        <input
          type="text"
          bind:value={newWsName}
          placeholder="Name (optional)…"
          aria-label="Workspace name"
          autocomplete="off"
          disabled={addingWs}
        />

        {#if addWsLocalError}
          <div class="inline-err" role="alert" aria-live="polite">
            <span>{addWsLocalError}</span>
            <button
              type="button"
              class="icon-btn"
              aria-label="Dismiss error"
              onclick={() => (addWsLocalError = null)}
            >
              ×
            </button>
          </div>
        {/if}

        <div class="form-row">
          <button
            type="submit"
            class="mini primary"
            disabled={addingWs || (addWsMode === 'folder' ? !newWsRoots.trim() : !cloneGitUrl.trim())}
          >
            {addingWs ? (addWsMode === 'git' ? 'Cloning…' : 'Adding…') : addWsMode === 'git' ? 'Clone' : 'Add'}
          </button>
          {#if onOpenOnboarding}
            <button
              type="button"
              class="mini"
              onclick={() => {
                showAddWorkspace = false;
                onOpenOnboarding();
              }}
            >
              Guided…
            </button>
          {/if}
          <button type="button" class="mini" onclick={() => (showAddWorkspace = false)}>
            Cancel
          </button>
        </div>
      </form>
    {/if}

    {#if workspaces.length === 0}
      <div class="empty-ws-box">
        <div class="muted">No workspaces yet</div>
        {#if onOpenOnboarding}
          <button type="button" class="mini primary" onclick={onOpenOnboarding}>
            + Guided Onboarding…
          </button>
        {/if}
      </div>
    {:else}
      <ul class="list">
        {#each workspaces as ws (ws.id)}
          {@const active = ws.id === activeWorkspaceId}
          {@const envBadge = formatEnvBadge(ws.envTarget)}
          {@const envSt = envStatusByWorkspace[ws.id]}
          {@const envTone = envStateTone(envSt?.state)}
          {@const envRunning = envSt?.state === 'running' || envSt?.state === 'ready'}
          {@const wsSandboxMode = ws.sandboxMode || envSt?.sandboxMode || ''}
          <li
            class="ws-item"
            class:active
            data-slot="sidebar-row"
            data-state={active ? 'active' : 'inactive'}
            oncontextmenu={(e) => handleWorkspaceContextMenu(e, ws)}
          >
            <div class="ws-row-top">
              <button
                type="button"
                class="ws-main"
                onclick={() => onSelectWorkspace(ws.id)}
                title={ws.roots.join('\n')}
              >
                <span class="ws-dot" class:active-dot={active} aria-hidden="true"></span>
                <span class="name truncate">{ws.name}</span>
                <span class="kind-badge kind-{ws.kind}">{workspaceKindBadge(ws)}</span>
              </button>
              <div class="row-actions">
                <button
                  type="button"
                  class="icon-btn"
                  class:pinned={ws.pinned}
                  title={ws.pinned ? 'Unpin workspace' : 'Pin workspace'}
                  aria-label={ws.pinned ? `Unpin ${ws.name}` : `Pin ${ws.name}`}
                  onclick={() => void onPinWorkspace(ws.id, !ws.pinned)}
                >
                  {ws.pinned ? '★' : '☆'}
                </button>
                <button
                  type="button"
                  class="icon-btn danger"
                  title="Remove workspace"
                  aria-label={`Remove ${ws.name}`}
                  onclick={() => void onRemoveWorkspace(ws.id)}
                >
                  ×
                </button>
              </div>
            </div>
            {#if ws.offloaded || isActiveSandboxMode(wsSandboxMode) || envBadge}
              <div class="ws-badges-row">
                {#if ws.offloaded}
                  <span class="ws-meta-badge offload-badge" title={`Offloaded state: ${ws.stateDir || 'external'}`}>
                    offload
                  </span>
                {/if}
                {#if isActiveSandboxMode(wsSandboxMode)}
                  <button
                    type="button"
                    class="ws-meta-badge sbx-badge sbx-btn"
                    class:strict={wsSandboxMode === 'strict'}
                    title={`OS Sandbox: ${sandboxModeLabel(wsSandboxMode)}${envSt?.sandboxBackend ? ` (${envSt.sandboxBackend})` : ''} — click for Environment & Sandbox controls`}
                    onclick={(e) => {
                      e.stopPropagation();
                      onManageProject?.(ws, 'environment');
                    }}
                  >
                    sbx
                  </button>
                {/if}
                {#if envBadge}
                  <button
                    type="button"
                    class="ws-meta-badge env-badge env-btn tone-{envTone}"
                    title={`${ws.envSummary || envSt?.summary || envBadge} (${envStateLabel(envSt?.state)}) — click for Environment controls`}
                    onclick={(e) => {
                      e.stopPropagation();
                      onManageProject?.(ws, 'environment');
                    }}
                  >
                    <span class="env-state-glyph" aria-hidden="true">{envRunning ? '●' : '○'}</span>
                    <span>{envBadge}</span>
                  </button>
                {/if}
              </div>
            {/if}
          </li>
          {#if (workspaceChildWindows[ws.id]?.length ?? 0) > 0}
            <li class="ws-children">
              {#each workspaceChildWindows[ws.id] as cwin (cwin.id)}
                <!-- svelte-ignore a11y_no_static_element_interactions -->
                <div class="win-item child-win" oncontextmenu={(e) => handleWindowContextMenu(e, cwin)}>
                  <button
                    type="button"
                    class="win-main"
                    title={`Focus ${cwin.title}`}
                    onclick={() => void onFocusWindow(cwin.id)}
                  >
                    <span class="glyph active-glyph" aria-hidden="true">↳</span>
                    <span class="truncate name">{cwin.title}</span>
                  </button>
                  <div class="row-actions">
                    <button
                      type="button"
                      class="icon-btn redock"
                      title="Re-dock"
                      aria-label={`Re-dock ${cwin.title}`}
                      onclick={() => void onCloseWindow(cwin.id)}
                    >
                      ↙
                    </button>
                  </div>
                </div>
              {/each}
            </li>
          {/if}
          {#if active && ws.repos.length > 0}
            <li class="ws-repos">
              {#each ws.repos as repo (repo.path)}
                <div class="repo-line truncate" title={repo.path}>
                  <span>{repo.name}</span>
                  {#if repo.branch}
                    <span class="meta">({repo.branch})</span>
                  {/if}
                </div>
              {/each}
            </li>
          {:else if active && ws.roots[0]}
            <li class="ws-repos">
              <div class="repo-line truncate" title={ws.roots[0]}>{ws.roots[0]}</div>
            </li>
          {/if}
        {/each}
      </ul>
    {/if}
  </section>
  {/if}

  <!-- QUICK LAUNCH NEW THREAD + LIVE THREAD ROSTER -->
  {#if showThreads}
  <section class="panel" data-slot="sidebar-section">
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="section-head" oncontextmenu={(e) => handleSectionHeadContextMenu(e, 'threads')}>
      <span class="section-title">New Thread</span>
      <div class="head-actions">
        <button
          type="button"
          class="head-btn move-btn"
          title={moveTitle}
          aria-label={`Move Threads to ${otherSide} sidebar`}
          onclick={() => onMoveSection('threads', otherSide)}
        >
          {moveGlyph}
        </button>
      </div>
    </div>

    <form
      class="mini-form"
      onsubmit={(e) => {
        e.preventDefault();
        void handleLaunch('active');
      }}
    >
      <div class="mode-tabs" role="tablist" aria-label="Thread scope">
        <button
          type="button"
          class="seg-btn"
          class:seg-active={launchMode === 'workspace'}
          role="tab"
          aria-selected={launchMode === 'workspace'}
          onclick={() => (launchMode = 'workspace')}
        >
          Workspace
        </button>
        <button
          type="button"
          class="seg-btn"
          class:seg-active={launchMode === 'scratch'}
          role="tab"
          aria-selected={launchMode === 'scratch'}
          onclick={() => (launchMode = 'scratch')}
        >
          Projectless
        </button>
      </div>

      <div class="launch-scope-slot" data-slot="launch-workspace-slot" data-state={launchMode}>
        <ApexSelect
          value={launchMode === 'workspace' ? launchWorkspaceId : ''}
          placeholder={launchMode === 'scratch' ? 'No workspace (projectless)' : 'No workspaces'}
          ariaLabel={launchMode === 'scratch' ? 'No workspace (projectless mode)' : 'Target workspace'}
          compact={true}
          fullWidth={true}
          disabled={launchMode === 'scratch' || launching || workspaces.length === 0}
          options={launchMode === 'workspace'
            ? workspaces.map((ws) => ({
                value: ws.id,
                label: `${ws.name} (${workspaceKindBadge(ws)})`,
              }))
            : []}
          onChange={(nextId) => {
            if (launchMode === 'workspace') {
              launchWorkspaceId = nextId;
            }
          }}
        />
      </div>

      <div class="harness-picker" role="radiogroup" aria-label="Harness">
        {#each agents as agent (agent.id)}
          <button
            type="button"
            class="harness-btn"
            class:selected={launchHarness === agent.id}
            class:unavail={!agent.available}
            role="radio"
            aria-checked={launchHarness === agent.id}
            title={agent.available
              ? `${agent.name} (${agent.detail || 'ready'})`
              : `${agent.name} — unavailable: ${agent.detail || 'binary not found'}`}
            onclick={() => (launchHarness = agent.id)}
          >
            <span class="avail-dot" class:ok={agent.available} aria-hidden="true"></span>
            <span>{agent.badge}</span>
          </button>
        {/each}
      </div>

      {#if launchError}
        <div class="inline-err" role="alert" aria-live="polite">
          <span>{launchError}</span>
          <button
            type="button"
            class="icon-btn"
            aria-label="Dismiss error"
            onclick={() => (launchError = null)}
          >
            ×
          </button>
        </div>
      {/if}

      <div class="form-row">
        <button
          type="submit"
          class="mini primary grow"
          disabled={launching || (launchMode === 'workspace' && !launchWorkspaceId)}
          title="Launch new thread in active pane"
        >
          {launching ? 'Launching…' : 'Launch'}
        </button>
        <button
          type="button"
          class="mini"
          disabled={launching || (launchMode === 'workspace' && !launchWorkspaceId)}
          title="Launch new thread in a split pane"
          onclick={() => void handleLaunch('split')}
        >
          Split
        </button>
      </div>
    </form>
  </section>

  <!-- LIVE THREAD ROSTER -->
  <section class="panel threads-panel" data-slot="sidebar-section">
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="section-head" oncontextmenu={(e) => handleSectionHeadContextMenu(e, 'threads')}>
      <span class="section-title">Threads</span>
      {#if totalRootThreads > 0}
        <span class="section-count">{totalRootThreads}</span>
      {/if}
    </div>

    {#if projectThreadGroups.length === 0}
      <div class="muted empty-hint">No threads yet — launch one above</div>
    {:else}
      <div class="thread-groups">
        {#each projectThreadGroups as group (group.key)}
          {@const groupExpanded = !collapsedThreadGroups[group.key]}
          {@const isActiveProject = group.workspaceId !== null && group.workspaceId === activeWorkspaceId}
          <div
            class="thread-group"
            class:active-project={isActiveProject}
            data-slot="thread-project-group"
            data-state={groupExpanded ? 'open' : 'closed'}
          >
            <button
              type="button"
              class="thread-group-head"
              aria-expanded={groupExpanded}
              title={groupExpanded ? `Collapse ${group.label} threads` : `Expand ${group.label} threads`}
              onclick={() => toggleThreadGroup(group.key)}
            >
              <span class="tg-caret" aria-hidden="true">{groupExpanded ? '▾' : '▸'}</span>
              {#if isActiveProject}
                <span class="tg-active-dot" aria-hidden="true"></span>
              {/if}
              <span class="tg-name truncate">{group.label}</span>
              <span class="tg-count">{group.roots.length}</span>
            </button>

            {#if groupExpanded}
              <ul class="list thread-list">
                {#each group.roots as row (row.record.info.threadId)}
                  {@const rec = row.record}
                  {@const tid = rec.info.threadId}
                  {@const mcpKids = group.childrenByParent[tid] ?? []}
                  {@const nativeKids = group.nativeByParent[tid] ?? []}
                  {@const totalSubagents = mcpKids.length + nativeKids.length}
                  {@const runningSubagents =
                    mcpKids.filter((c) => {
                      const st = c.record.session.runState;
                      return st === 'running' || st === 'starting' || st === 'waiting-permission';
                    }).length + nativeKids.filter((n) => n.status === 'running').length}
                  {@const hasActiveSubagent =
                    mcpKids.some((c) => c.record.info.threadId === activeThreadId) ||
                    nativeKids.some((n) => activeTabId === subagentTabId(tid, n.id))}
                  {@const hasUnreadSubagent = mcpKids.some(
                    (c) => (c.record.unreadA2A || c.record.unread) && !detachedWindows.has(c.record.info.threadId),
                  )}
                  {@const subagentsOpen = Boolean(expandedSubagentGroups[tid])}
                  {@const runState = rec.session.runState}
                  {@const isRecovering = Boolean(rec.session.recovering || rec.info.recovering)}
                  {@const crashCount = rec.session.crashCount || rec.info.crashCount || 0}
                  {@const dotState = isRecovering ? 'recovering' : runState}
                  {@const isVisible = visibleThreadIds.has(tid)}
                  {@const isActive = activeThreadId === tid}
                  {@const detachedWin = detachedWindows.get(tid) ?? null}
                  {@const isDetached = detachedWin !== null}
                  {@const wsObj = workspaceById.get(rec.info.workspaceId)}
                  {@const threadEnvBadge = formatEnvBadge(
                    rec.info.envTarget || (rec.info.scratch ? '' : wsObj?.envTarget),
                  )}
                  {@const threadSandboxMode = rec.info.sandboxMode || ''}
                  {@const threadSandboxBackend = rec.info.sandboxBackend || ''}
                  {@const threadSandboxActive = isActiveSandboxMode(threadSandboxMode)}
                  {@const workerId = rec.info.workerId}
                  {@const branch = rec.session.branch || rec.info.branch}
                  {@const workerRepoRoot = workerId ? resolveWorkerRepoRoot(rec.info, workspaces) : null}
                  {@const hasUnreadA2A = rec.unreadA2A && !isDetached}
                  {@const stateHint = isRecovering ? `recovering${crashCount > 0 ? ` #${crashCount}` : ''}` : runState}
                  <li
                    class="thread-item"
                    class:active={isActive}
                    class:visible={isVisible && !isActive}
                    class:detached={isDetached}
                    class:recovering={isRecovering}
                    class:child-row={row.depth > 0}
                    class:orphan-row={row.isOrphan}
                    class:unread-a2a={hasUnreadA2A}
                    data-slot="sidebar-row"
                    data-state={isActive ? 'active' : 'inactive'}
                    draggable={!isDetached}
                    ondragstart={(e) => {
                      if (!isDetached) handleThreadDragStart(e, tid);
                    }}
                    oncontextmenu={(e) =>
                      handleThreadContextMenu(
                        e,
                        tid,
                        rec.info.title,
                        isDetached,
                        workerId,
                        workerRepoRoot,
                        rec.session.cwd || rec.info.cwd,
                      )}
                  >
                    <button
                      type="button"
                      class="thread-main"
                      onclick={() => {
                        if (isDetached) {
                          void onFocusDetachedThread(tid);
                        } else {
                          onFocusThread(tid);
                        }
                      }}
                      title={isDetached
                        ? `${rec.info.title} [${rec.info.harness}] (${stateHint}) — detached in ${detachedWin.id}; click to focus floating window`
                        : `${rec.info.title} [${rec.info.harness}] (${stateHint})${workerId ? ` · worker ${workerId}` : ''}${branch ? ` (${branch})` : ''} — click to focus, drag onto pane to open/split`}
                    >
                      {#if row.depth > 0}
                        <span class="tree-prefix" aria-hidden="true">
                          {#each row.guides as guide, idx (idx)}<span class="tree-guide">{guide}</span>{/each}{row.connector}
                        </span>
                      {/if}
                      <span class="dot state-{dotState}" aria-hidden="true"></span>
                      <span class="thread-badge">{harnessBadge(rec.info.harness, agents)}</span>
                      <span class="thread-meta">
                        <span class="thread-title truncate">{rec.info.title}</span>
                        {#if workerId || row.isOrphan || threadEnvBadge || threadSandboxActive}
                          <span class="thread-sub-row">
                            {#if threadEnvBadge}
                              <span
                                class="thread-env-chip"
                                title={`Environment: ${rec.info.envSummary || wsObj?.envSummary || threadEnvBadge}`}
                              >
                                {threadEnvBadge}
                              </span>
                            {/if}
                            {#if threadSandboxActive}
                              <span
                                class="thread-sbx-chip"
                                class:strict={threadSandboxMode === 'strict'}
                                title={`OS Sandbox: ${sandboxModeLabel(threadSandboxMode)}${threadSandboxBackend ? ` (${threadSandboxBackend})` : ''}`}
                              >
                                sbx
                              </span>
                            {/if}
                            {#if workerId}
                              <span class="worker-chip" title={`Worker ${workerId}`}>w{workerId}</span>
                            {/if}
                            {#if row.isOrphan}
                              <span class="orphan-chip" title="Parent thread closed or hidden">orphan</span>
                            {/if}
                            {#if workerId && branch}
                              <span class="thread-sub thread-sub-mono truncate" title={branch}>{branch}</span>
                            {/if}
                          </span>
                        {/if}
                      </span>
                      {#if isDetached}
                        <span
                          class="detached-badge"
                          title={`Detached in ${detachedWin.id} — click to focus`}
                          aria-label="Detached window"
                        >
                          ↗
                        </span>
                      {/if}
                      {#if hasUnreadA2A}
                        <span
                          class="a2a-pulse"
                          title={`${rec.unreadA2ACount || 1} unread A2A message${(rec.unreadA2ACount || 1) === 1 ? '' : 's'}`}
                          aria-label="Unread A2A message"
                        >
                          a2a{#if rec.unreadA2ACount > 1}·{rec.unreadA2ACount}{/if}
                        </span>
                      {/if}
                      {#if isRecovering}
                        <span
                          class="recovery-badge"
                          title={crashCount > 0
                            ? `Auto-recovering crashed agent (attempt ${crashCount})`
                            : 'Auto-recovering crashed agent'}
                          aria-label="Recovering"
                        >
                          ↻ rec{#if crashCount > 0}·{crashCount}{/if}
                        </span>
                      {/if}
                      {#if runState === 'waiting-permission'}
                        <span class="perm-flag" title="Waiting for permission" aria-label="Waiting for permission">!</span>
                      {/if}
                      {#if rec.unread && !isDetached && !hasUnreadA2A}
                        <span class="unread-dot" title="Unread activity" aria-label="Unread"></span>
                      {/if}
                    </button>

                    <div class="row-actions">
                      {#if workerId && workerRepoRoot}
                        <button
                          type="button"
                          class="icon-btn diff-btn"
                          title={`Open worker ${workerId} diff`}
                          aria-label={`Open diff for worker ${workerId}`}
                          onclick={() =>
                            onOpenWorkerDiff(
                              workerRepoRoot,
                              workerId,
                              'split',
                              `w${workerId} ${rec.info.title}`,
                            )}
                        >
                          ±
                        </button>
                      {/if}
                      {#if isDetached}
                        <button
                          type="button"
                          class="icon-btn redock"
                          title="Re-dock into active main pane"
                          aria-label={`Re-dock ${rec.info.title}`}
                          onclick={() => void onRedockThread(tid)}
                        >
                          ↙
                        </button>
                      {:else}
                        <button
                          type="button"
                          class="icon-btn"
                          title="Pop out / Detach into floating window"
                          aria-label={`Detach ${rec.info.title}`}
                          onclick={() => void onDetachThread(tid)}
                        >
                          ↗
                        </button>
                        <button
                          type="button"
                          class="icon-btn"
                          title="Open in split pane"
                          aria-label={`Split open ${rec.info.title}`}
                          onclick={() => onSplitOpenThread(tid)}
                        >
                          ◫
                        </button>
                      {/if}
                      <button
                        type="button"
                        class="icon-btn"
                        title="Archive thread (keep history)"
                        aria-label={`Archive ${rec.info.title}`}
                        onclick={() => void onArchiveThread(tid)}
                      >
                        ⊟
                      </button>
                      <button
                        type="button"
                        class="icon-btn danger"
                        title="Delete thread permanently"
                        aria-label={`Delete ${rec.info.title}`}
                        onclick={() => void onCloseThread(tid)}
                      >
                        ×
                      </button>
                    </div>
                  </li>

                  {#if totalSubagents > 0}
                    <li
                      class="subagent-group-row"
                      class:expanded={subagentsOpen}
                      class:has-active={hasActiveSubagent}
                    >
                      <button
                        type="button"
                        class="subagent-group-toggle"
                        aria-expanded={subagentsOpen}
                        title={`Toggle ${totalSubagents} ${totalSubagents === 1 ? 'subagent' : 'subagents'} under ${rec.info.title}`}
                        onclick={() => toggleSubagentGroup(tid)}
                      >
                        <span class="sa-caret" aria-hidden="true">{subagentsOpen ? '▾' : '▸'}</span>
                        {#if runningSubagents > 0}
                          <span class="dot state-running" aria-hidden="true"></span>
                        {/if}
                        <span class="sa-group-label">
                          Subagents <span class="sa-count">({totalSubagents})</span>
                        </span>
                        {#if runningSubagents > 0}
                          <span class="sa-group-running">{runningSubagents} running</span>
                        {/if}
                        {#if hasUnreadSubagent && !subagentsOpen}
                          <span class="unread-dot" title="Unread subagent activity" aria-label="Unread"></span>
                        {/if}
                      </button>
                    </li>

                    {#if subagentsOpen}
                      {#each mcpKids as childRow (childRow.record.info.threadId)}
                        {@const cRec = childRow.record}
                        {@const cTid = cRec.info.threadId}
                        {@const cRunState = cRec.session.runState}
                        {@const cRecovering = Boolean(cRec.session.recovering || cRec.info.recovering)}
                        {@const cDotState = cRecovering ? 'recovering' : cRunState}
                        {@const cVisible = visibleThreadIds.has(cTid)}
                        {@const cActive = activeThreadId === cTid}
                        {@const cDetachedWin = detachedWindows.get(cTid) ?? null}
                        {@const cDetached = cDetachedWin !== null}
                        {@const cWorkerId = cRec.info.workerId}
                        {@const cWorkerRepoRoot = cWorkerId ? resolveWorkerRepoRoot(cRec.info, workspaces) : null}
                        {@const cUnreadA2A = cRec.unreadA2A && !cDetached}
                        <li
                          class="thread-item child-row subagent-child-row"
                          class:active={cActive}
                          class:visible={cVisible && !cActive}
                          class:detached={cDetached}
                          class:recovering={cRecovering}
                          class:unread-a2a={cUnreadA2A}
                          data-slot="sidebar-row"
                          data-state={cActive ? 'active' : 'inactive'}
                          draggable={!cDetached}
                          ondragstart={(e) => {
                            if (!cDetached) handleThreadDragStart(e, cTid);
                          }}
                          oncontextmenu={(e) =>
                            handleThreadContextMenu(e, cTid, cRec.info.title, cDetached, cWorkerId, cWorkerRepoRoot)}
                        >
                          <button
                            type="button"
                            class="thread-main"
                            onclick={() => {
                              if (cDetached) {
                                void onFocusDetachedThread(cTid);
                              } else {
                                onFocusThread(cTid);
                              }
                            }}
                            title={`${cRec.info.title} [${cRec.info.harness}] (${cRunState}) — click to open subagent thread`}
                          >
                            <span class="dot state-{cDotState}" aria-hidden="true"></span>
                            <span class="thread-badge">{harnessBadge(cRec.info.harness, agents)}</span>
                            <span class="thread-meta">
                              <span class="thread-title truncate">{cRec.info.title}</span>
                              <span class="thread-sub-row">
                                {#if cWorkerId}
                                  <span class="worker-chip">w{cWorkerId}</span>
                                {:else}
                                  <span class="subagent-chip">mcp</span>
                                {/if}
                              </span>
                            </span>
                            {#if cUnreadA2A}
                              <span class="a2a-pulse" aria-label="Unread A2A">a2a</span>
                            {/if}
                            {#if cRec.unread && !cDetached && !cUnreadA2A}
                              <span class="unread-dot" aria-label="Unread"></span>
                            {/if}
                          </button>
                          <div class="row-actions">
                            {#if cWorkerId && cWorkerRepoRoot}
                              <button
                                type="button"
                                class="icon-btn diff-btn"
                                title={`Open worker ${cWorkerId} diff`}
                                aria-label={`Open diff for worker ${cWorkerId}`}
                                onclick={() =>
                                  onOpenWorkerDiff(
                                    cWorkerRepoRoot,
                                    cWorkerId,
                                    'split',
                                    `w${cWorkerId} ${cRec.info.title}`,
                                  )}
                              >
                                ±
                              </button>
                            {/if}
                            <button
                              type="button"
                              class="icon-btn"
                              title="Open in split pane"
                              aria-label={`Split open ${cRec.info.title}`}
                              onclick={() => onSplitOpenThread(cTid)}
                            >
                              ◫
                            </button>
                            <button
                              type="button"
                              class="icon-btn danger"
                              title="Close subagent thread"
                              aria-label={`Close ${cRec.info.title}`}
                              onclick={() => void onCloseThread(cTid)}
                            >
                              ×
                            </button>
                          </div>
                        </li>
                      {/each}

                      {#each nativeKids as native (native.id)}
                        {@const nTabId = subagentTabId(tid, native.id)}
                        {@const nActive = activeTabId === nTabId}
                        <li
                          class="thread-item child-row subagent-child-row native-subagent-row"
                          class:active={nActive}
                          data-slot="sidebar-row"
                          data-state={nActive ? 'active' : 'inactive'}
                        >
                          <button
                            type="button"
                            class="thread-main"
                            onclick={() => onOpenNativeSubagent?.(tid, native.id, native.title)}
                            title={`${native.title} [${nativeSubagentBadge(native.source)}] (${native.status}) — click to view live native subagent tab`}
                          >
                            <span
                              class="dot state-{native.status === 'running'
                                ? 'running'
                                : native.status === 'failed'
                                  ? 'error'
                                  : 'idle'}"
                              aria-hidden="true"
                            ></span>
                            <span class="thread-badge native-badge">{nativeSubagentBadge(native.source)}</span>
                            <span class="thread-meta">
                              <span class="thread-title truncate">{native.title}</span>
                              <span class="thread-sub-row">
                                <span class="subagent-chip native-chip">{native.status}</span>
                                {#if native.model}
                                  <span class="thread-sub thread-sub-mono truncate">{native.model}</span>
                                {/if}
                              </span>
                            </span>
                          </button>
                        </li>
                      {/each}
                    {/if}
                  {/if}
                {/each}
              </ul>
            {/if}
          </div>
        {/each}
      </div>
    {/if}

    {#if archivedThreads.length > 0}
      <div class="archived-group">
        <button
          type="button"
          class="archived-toggle"
          aria-expanded={showArchived}
          title="Archived threads are stored compressed for 6 months and self-pruned automatically"
          onclick={() => (showArchived = !showArchived)}
        >
          <span>{showArchived ? '▾' : '▸'} Archived <span class="sa-count">({archivedThreads.length} · 6 mo)</span></span>
        </button>
        {#if showArchived}
          <ul class="item-list archived-list">
            {#each archivedThreads as rec (rec.info.threadId)}
              {@const tid = rec.info.threadId}
              {@const archivedWsName = rec.info.workspaceId
                ? workspaceById.get(rec.info.workspaceId)?.name ?? rec.info.workspaceId
                : ''}
              <li
                class="thread-row archived-row"
                oncontextmenu={(e) => handleArchivedThreadContextMenu(e, tid)}
              >
                <button
                  type="button"
                  class="thread-main"
                  title={`Restore archived thread ${rec.info.title}`}
                  onclick={() => void onUnarchiveThread(tid)}
                >
                  <span class="dot state-stopped" aria-hidden="true"></span>
                  <span class="thread-badge">{harnessBadge(rec.info.harness, agents)}</span>
                  <span class="thread-meta">
                    <span class="thread-title truncate">{rec.info.title}</span>
                    {#if rec.info.scratch || archivedWsName}
                      <span class="thread-sub-row">
                        {#if rec.info.scratch}
                          <span class="scratch-chip">projectless</span>
                        {:else if archivedWsName}
                          <span class="thread-sub truncate">{archivedWsName}</span>
                        {/if}
                      </span>
                    {/if}
                  </span>
                </button>
                <div class="row-actions">
                  <button
                    type="button"
                    class="icon-btn"
                    title="Restore thread to active list"
                    aria-label={`Restore ${rec.info.title}`}
                    onclick={() => void onUnarchiveThread(tid)}
                  >
                    ↺
                  </button>
                  <button
                    type="button"
                    class="icon-btn danger"
                    title="Delete thread permanently"
                    aria-label={`Delete ${rec.info.title}`}
                    onclick={() => void onCloseThread(tid)}
                  >
                    ×
                  </button>
                </div>
              </li>
            {/each}
          </ul>
        {/if}
      </div>
    {/if}
  </section>
  {/if}

  <!-- APEX AGENTIC STATE DRAWERS (CP4: Ledger, Worktrees, Skills & Tiers) -->
  {#if showApex}
  <section class="panel" data-slot="sidebar-section">
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="section-head" oncontextmenu={(e) => handleSectionHeadContextMenu(e, 'apex')}>
      <span class="section-title apex-section-title">
        <ApexLogo variant="mark" accentCore={true} size={13} />
        <span>Apex</span>
      </span>
      <div class="head-actions">
        <button
          type="button"
          class="head-btn move-btn"
          title={moveTitle}
          aria-label={`Move Apex to ${otherSide} sidebar`}
          onclick={() => onMoveSection('apex', otherSide)}
        >
          {moveGlyph}
        </button>
      </div>
    </div>
    <ApexDrawers
      {client}
      {activeWorkspace}
      {apexRevision}
      {lastApexEvent}
      {focusRefreshTick}
      {onOpenLedger}
      {onOpenWorkerDiff}
      {onManageProject}
    />
  </section>
  {/if}

  <!-- WINDOWS (preserved from CP0/CP1) -->
  {#if showWindows}
  <section class="panel" data-slot="sidebar-section">
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="section-head" oncontextmenu={(e) => handleSectionHeadContextMenu(e, 'windows')}>
      <button
        type="button"
        class="section-toggle-inline"
        aria-expanded={windowsExpanded}
        onclick={() => (windowsExpanded = !windowsExpanded)}
      >
        <span class="section-caret" aria-hidden="true">{windowsExpanded ? '▾' : '▸'}</span>
        <span>Windows</span>
      </button>
      <div class="head-actions">
        <button
          type="button"
          class="head-btn"
          title="New external window (Cmd/Ctrl+Shift+T)"
          aria-label="New external window"
          onclick={onSpawnWindow}
        >
          +
        </button>
        <button
          type="button"
          class="head-btn move-btn"
          title={moveTitle}
          aria-label={`Move Windows to ${otherSide} sidebar`}
          onclick={() => onMoveSection('windows', otherSide)}
        >
          {moveGlyph}
        </button>
      </div>
    </div>

    {#if windowsExpanded}
      {#if externalWindows.length === 0}
        <div class="muted empty-hint">No external windows</div>
      {:else}
        <ul class="list">
          {#each externalWindows as win (win.id)}
            <li class="win-item" oncontextmenu={(e) => handleWindowContextMenu(e, win)}>
              <button
                type="button"
                class="win-main"
                title={`Focus ${win.title}`}
                onclick={() => void onFocusWindow(win.id)}
              >
                <span class="glyph" class:active-glyph={win.kind === 'detached'} aria-hidden="true">
                  ↗
                </span>
                <span class="truncate name">{win.title}</span>
              </button>
              <div class="row-actions">
                {#if win.kind === 'detached'}
                  <button
                    type="button"
                    class="icon-btn redock"
                    title="Re-dock"
                    aria-label={`Re-dock ${win.title}`}
                    onclick={() => void onCloseWindow(win.id)}
                  >
                    ↙
                  </button>
                {:else}
                  <button
                    type="button"
                    class="icon-btn danger"
                    title="Close window"
                    aria-label={`Close ${win.title}`}
                    onclick={() => void onCloseWindow(win.id)}
                  >
                    ×
                  </button>
                {/if}
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
  </section>
  {/if}
</aside>
</div>

<style>
  .sidebar-shell {
    position: relative;
    flex: 0 0 auto;
    width: 268px;
    height: 100%;
    min-height: 0;
    overflow: visible;
    z-index: 20;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    transition: width 200ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
    will-change: width;
  }

  .sidebar-shell.collapsed {
    width: 0;
  }

  .sidebar-shell.peeking {
    z-index: 35;
  }

  .sidebar-edge-trigger {
    position: absolute;
    top: 0;
    bottom: 0;
    left: 0;
    width: 10px;
    background: transparent;
    pointer-events: none;
    z-index: 25;
  }

  .sidebar-edge-trigger.sidebar-edge-trigger-right {
    left: auto;
    right: 0;
  }

  .sidebar-shell.collapsed:not(.peeking) .sidebar-edge-trigger {
    pointer-events: auto;
  }

  .sidebar {
    position: absolute;
    top: 0;
    bottom: 0;
    left: 0;
    width: 268px;
    height: 100%;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-left: none;
    box-shadow: none;
    overflow-y: auto;
    overflow-x: hidden;
    overscroll-behavior: contain;
    padding: 10px 8px;
    display: flex;
    flex-direction: column;
    gap: 14px;
    min-height: 0;
    opacity: 1;
    transform: translateX(0);
    transition:
      opacity 180ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      transform 200ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow 180ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color 180ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .sidebar.sidebar-right {
    left: auto;
    right: 0;
    border-right: none;
    border-left: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: none;
  }

  .sidebar-shell.collapsed:not(.peeking) .sidebar {
    opacity: 0;
    transform: translateX(-100%);
    pointer-events: none;
  }

  .sidebar-shell.sidebar-shell-right.collapsed:not(.peeking) .sidebar {
    transform: translateX(100%);
  }

  .sidebar-shell.peeking .sidebar {
    opacity: 1;
    transform: translateX(0);
    pointer-events: auto;
    background: color-mix(in srgb, var(--bg-elevated) 90%, transparent);
    backdrop-filter: blur(18px) saturate(140%);
    -webkit-backdrop-filter: blur(18px) saturate(140%);
    border-right: 1px solid var(--border);
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
  }

  .sidebar-shell.sidebar-shell-right.peeking .sidebar {
    border-right: none;
    border-left: 1px solid var(--border);
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
  }

  .sidebar-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    padding: 0 2px 8px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .sidebar-top-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    font-weight: 500;
    padding: 4px 8px;
    border-radius: var(--radius-sm, 6px);
    color: var(--fg-muted);
    background: transparent;
    border: 1px solid transparent;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .sidebar-top-btn:hover {
    color: var(--fg);
    border-color: transparent;
    background: var(--bg-hover);
  }

  .pin-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    padding: 0;
  }

  .pin-btn .pin-icon {
    transform: rotate(45deg);
    transition:
      transform 160ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pin-btn.pinned {
    color: var(--accent);
    border-color: transparent;
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .pin-btn.pinned:hover {
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    color: var(--accent);
  }

  .pin-btn.pinned .pin-icon {
    transform: rotate(0deg);
  }

  .empty-sidebar {
    padding: 16px 8px;
    text-align: center;
    line-height: 1.5;
  }

  .panel {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
  }

  .threads-panel {
    flex: 0 1 auto;
    min-height: 0;
  }

  .section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    padding: 2px 6px;
    min-height: 24px;
    color: var(--fg-muted);
    font-size: 11.5px;
    font-weight: 500;
    letter-spacing: 0.01em;
  }

  .section-title {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .apex-section-title {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .section-toggle-inline {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    background: transparent;
    border: none;
    padding: 0;
    color: inherit;
    font: inherit;
    letter-spacing: inherit;
    cursor: pointer;
    text-align: left;
    touch-action: manipulation;
    transition: color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .section-toggle-inline:hover {
    color: var(--fg);
    background: transparent;
  }

  .section-caret {
    color: var(--fg-dim);
    width: 10px;
    text-align: center;
    flex-shrink: 0;
  }

  .head-actions {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
  }

  .head-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    padding: 0;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-dim);
    font-size: 12px;
    line-height: 1;
    opacity: 0.55;
    touch-action: manipulation;
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .head-btn.move-btn {
    opacity: 0;
  }

  .panel:hover .head-btn,
  .section-head:focus-within .head-btn,
  .head-btn:focus-visible {
    opacity: 1;
  }

  .head-btn:hover {
    background: var(--bg-hover);
    border-color: transparent;
    color: var(--fg);
  }

  .onboard-head-btn {
    color: var(--accent);
  }

  .section-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    color: var(--fg-dim);
    padding: 0 4px;
    flex-shrink: 0;
  }

  .thread-groups {
    display: flex;
    flex-direction: column;
    gap: 8px;
    overflow-y: auto;
    min-height: 0;
  }

  .thread-group {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .thread-group-head {
    display: flex;
    align-items: center;
    gap: 5px;
    width: 100%;
    padding: 3px 6px;
    border: none;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 500;
    text-align: left;
    min-width: 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .thread-group-head:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .thread-group.active-project .thread-group-head {
    color: var(--fg);
  }

  .tg-caret {
    color: var(--fg-dim);
    width: 9px;
    text-align: center;
    flex-shrink: 0;
  }

  .tg-active-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: var(--accent);
    flex-shrink: 0;
  }

  .tg-name {
    flex: 1 1 auto;
    min-width: 0;
  }

  .tg-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10px;
    font-weight: 400;
    color: var(--fg-dim);
    padding: 0 2px;
    flex-shrink: 0;
  }

  .mini-form {
    display: flex;
    flex-direction: column;
    gap: 7px;
    padding: 8px;
    border-radius: var(--radius-md, 8px);
    background: color-mix(in srgb, var(--fg) 2.5%, transparent);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .mini-form input {
    width: 100%;
    font-family: inherit;
    font-size: 12px;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm, 6px);
    padding: 5px 8px;
    min-width: 0;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mode-tabs {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 2px;
    padding: 2px;
    border-radius: var(--radius-sm, 6px);
    background: color-mix(in srgb, var(--fg) 5%, transparent);
  }

  .launch-scope-slot {
    min-width: 0;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .launch-scope-slot[data-state='scratch'] {
    opacity: 0.72;
  }

  .seg-btn {
    padding: 4px 8px;
    border: none;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 11.5px;
    font-weight: 500;
    line-height: 1.25;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .seg-btn:hover:not(.seg-active) {
    color: var(--fg);
    background: transparent;
  }

  .seg-btn.seg-active {
    color: var(--fg);
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14);
  }

  .form-row {
    display: flex;
    gap: 6px;
    min-width: 0;
  }

  .grow {
    flex: 1 1 auto;
    min-width: 0;
  }

  .mini {
    padding: 5px 10px;
    border-radius: var(--radius-sm, 6px);
    font-size: 11.5px;
    font-weight: 500;
    border: 1px solid var(--border);
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mini:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
    color: var(--fg);
  }

  .mini.primary {
    background: var(--accent);
    border-color: transparent;
    color: var(--accent-fg, #fff);
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mini.primary:hover:not(:disabled) {
    opacity: 0.88;
    background: var(--accent);
    border-color: transparent;
    color: var(--accent-fg, #fff);
  }

  .harness-picker {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 4px;
  }

  .harness-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 4px;
    padding: 4px 4px;
    border-radius: var(--radius-sm, 6px);
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 500;
    background: var(--bg);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .harness-btn:hover:not(.selected) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border);
  }

  .harness-btn.selected {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    color: var(--fg);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .harness-btn.unavail {
    opacity: 0.52;
  }

  .avail-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: var(--fg-dim);
    flex-shrink: 0;
  }

  .avail-dot.ok {
    background: var(--ok);
  }

  .list,
  .archived-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .archived-list {
    margin-top: 4px;
  }

  .thread-list {
    min-height: 0;
  }

  .ws-item {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 4px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    padding: 6px 8px;
    min-width: 0;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ws-row-top {
    position: relative;
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .ws-badges-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px;
    padding-left: 13px;
    min-width: 0;
  }

  .thread-item,
  .win-item,
  .archived-row {
    position: relative;
    display: flex;
    align-items: center;
    gap: 6px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    padding: 6px 8px;
    min-width: 0;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ws-item:hover,
  .thread-item:hover,
  .win-item:hover,
  .archived-row:hover {
    background: var(--bg-hover);
  }

  .ws-item.active,
  .thread-item.active {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    border-color: transparent;
  }

  .ws-item.active::before,
  .thread-item.active::before {
    content: '';
    position: absolute;
    left: 0;
    top: 6px;
    bottom: 6px;
    width: 2px;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent);
    pointer-events: none;
  }

  .thread-item.visible {
    background: color-mix(in srgb, var(--fg) 3.5%, transparent);
  }

  .thread-item.detached {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 28%, transparent);
    border-style: dashed;
  }

  .thread-item.child-row {
    padding-left: 10px;
  }

  .thread-item.subagent-child-row {
    margin-left: 14px;
    padding: 5px 8px;
    border-left: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-top-left-radius: 0;
    border-bottom-left-radius: 0;
  }

  .thread-item.subagent-child-row.active::before {
    left: -1px;
  }

  .thread-item.unread-a2a {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-color: color-mix(in srgb, var(--ok) 30%, transparent);
  }

  .ws-children {
    list-style: none;
    padding-left: 14px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .child-win {
    padding: 4px 8px;
    font-size: 11.5px;
  }

  .ws-main,
  .thread-main,
  .win-main {
    display: flex;
    align-items: center;
    gap: 7px;
    flex: 1 1 auto;
    min-width: 0;
    border: 0;
    background: transparent;
    padding: 0;
    color: var(--fg-muted);
    text-align: left;
    cursor: pointer;
    font: inherit;
    touch-action: manipulation;
    transition: color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ws-item:hover .ws-main,
  .ws-item.active .ws-main,
  .thread-item:hover .thread-main,
  .thread-item.active .thread-main,
  .win-item:hover .win-main,
  .archived-row:hover .thread-main {
    color: var(--fg);
    background: transparent;
  }

  .ws-item.active .name,
  .thread-item.active .thread-title {
    font-weight: 500;
    color: var(--fg);
  }

  .ws-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
    background: transparent;
    border: 1.5px solid var(--fg-dim);
    opacity: 0.65;
  }

  .ws-dot.active-dot {
    background: var(--accent);
    border-color: var(--accent);
    opacity: 1;
  }

  .ws-repos {
    list-style: none;
    padding: 2px 8px 4px 21px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .repo-line {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    min-width: 0;
  }

  .glyph {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .glyph.active-glyph {
    color: var(--accent);
  }

  .name {
    flex: 1 1 auto;
    min-width: 0;
    font-size: 12.5px;
  }

  .tree-prefix {
    font-family: var(--font-mono);
    color: var(--fg-dim);
    font-size: 10.5px;
    line-height: 1;
    flex-shrink: 0;
    white-space: pre;
    user-select: none;
    opacity: 0.65;
  }

  .tree-guide {
    display: inline-block;
    width: 10px;
  }

  .thread-sub-row {
    display: flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
    margin-top: 2px;
  }

  .kind-badge,
  .ws-meta-badge,
  .thread-badge,
  .worker-chip,
  .orphan-chip,
  .scratch-chip,
  .thread-env-chip,
  .thread-sbx-chip,
  .subagent-chip {
    font-family: var(--font-mono);
    font-size: 9.5px;
    font-weight: 500;
    line-height: 1.25;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid transparent;
    flex-shrink: 0;
  }

  .kind-badge {
    color: var(--fg-dim);
    background: color-mix(in srgb, var(--fg) 5%, transparent);
  }

  .kind-badge.kind-single-repo {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .kind-badge.kind-multi-repo {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .ws-meta-badge.offload-badge {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .ws-meta-badge.env-badge {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .ws-meta-badge.env-btn {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    cursor: pointer;
    padding: 1px 6px;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ws-meta-badge.env-btn:hover {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    border-color: transparent;
  }

  .ws-meta-badge.env-btn.tone-ok {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .ws-meta-badge.env-btn.tone-warn {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .ws-meta-badge.env-btn.tone-err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .ws-meta-badge.env-btn.tone-muted {
    color: var(--fg-muted);
    background: color-mix(in srgb, var(--fg) 7%, transparent);
  }

  .ws-meta-badge.sbx-badge {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    text-transform: lowercase;
  }

  .ws-meta-badge.sbx-badge.strict {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .ws-meta-badge.sbx-btn {
    cursor: pointer;
    padding: 1px 5px;
    touch-action: manipulation;
  }

  .ws-meta-badge.sbx-btn:hover {
    background: color-mix(in srgb, var(--ok) 20%, transparent);
    border-color: transparent;
  }

  .env-state-glyph {
    font-size: 7px;
    line-height: 1;
  }

  .thread-badge {
    color: var(--fg-muted);
    background: color-mix(in srgb, var(--fg) 6%, transparent);
  }

  .thread-item.active .thread-badge {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .thread-badge.native-badge {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .worker-chip {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .orphan-chip,
  .scratch-chip,
  .subagent-chip {
    color: var(--fg-dim);
    background: color-mix(in srgb, var(--fg) 6%, transparent);
    text-transform: lowercase;
  }

  .subagent-chip.native-chip {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .thread-env-chip {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    text-transform: lowercase;
  }

  .thread-sbx-chip {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    text-transform: lowercase;
  }

  .thread-sbx-chip.strict {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .a2a-pulse {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 9.5px;
    font-weight: 600;
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-radius: var(--radius-pill, 999px);
    padding: 1px 6px;
    line-height: 1.3;
    flex-shrink: 0;
    animation: a2a-pulse-glow 1.6s ease-in-out infinite;
  }

  @keyframes a2a-pulse-glow {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.45;
    }
  }

  .empty-ws-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
    padding: 6px;
  }

  .empty-hint {
    padding: 4px 6px;
  }

  .thread-meta {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1 1 auto;
  }

  .thread-title {
    font-size: 12.5px;
    line-height: 1.3;
  }

  .thread-sub {
    font-size: 11px;
    color: var(--fg-dim);
    line-height: 1.25;
    min-width: 0;
  }

  .thread-sub-mono {
    font-family: var(--font-mono);
    font-size: 10px;
  }

  .perm-flag {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 15px;
    height: 15px;
    border-radius: var(--radius-pill, 999px);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
    font-weight: 700;
    font-size: 10px;
    flex-shrink: 0;
  }

  .detached-badge {
    color: var(--accent);
    font-size: 10.5px;
    font-weight: 600;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    line-height: 1.2;
    flex-shrink: 0;
  }

  .recovery-badge {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--warn);
    font-size: 9.5px;
    font-weight: 600;
    padding: 1px 5px;
    border-radius: var(--radius-pill, 999px);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    line-height: 1.3;
    flex-shrink: 0;
  }

  .unread-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
    flex-shrink: 0;
  }

  /* Quiet floating row actions: reveal cleanly on hover or keyboard focus-within so titles stay full-width at rest;
     workspace env/sandbox badges live on .ws-badges-row so they are never obscured. */
  .row-actions {
    position: absolute;
    right: 4px;
    top: 50%;
    transform: translateY(-50%);
    display: flex;
    align-items: center;
    gap: 2px;
    padding: 2px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
    opacity: 0;
    z-index: 2;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ws-row-top > .row-actions {
    right: -2px;
  }

  .ws-item:hover .ws-row-top > .row-actions,
  .ws-item:focus-within .ws-row-top > .row-actions,
  .thread-item:hover > .row-actions,
  .thread-item:focus-within > .row-actions,
  .win-item:hover > .row-actions,
  .win-item:focus-within > .row-actions,
  .archived-row:hover > .row-actions,
  .archived-row:focus-within > .row-actions {
    opacity: 1;
  }

  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 20px;
    height: 20px;
    border: 0;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    padding: 0 4px;
    font-size: 11px;
    line-height: 1;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-btn:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .icon-btn.pinned {
    color: var(--warn);
  }

  .icon-btn.diff-btn {
    color: var(--warn);
  }

  .icon-btn.diff-btn:hover {
    color: var(--fg);
  }

  .icon-btn.redock {
    color: var(--accent);
  }

  .icon-btn.redock:hover {
    color: var(--fg);
  }

  .icon-btn.danger:hover {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
  }

  .inline-err {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 6px;
    font-size: 11.5px;
    color: var(--err);
    border: 1px solid color-mix(in srgb, var(--err) 28%, transparent);
    border-radius: var(--radius-sm, 6px);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    padding: 6px 8px;
    word-break: break-word;
  }

  .dot {
    width: 6px;
    height: 6px;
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
    animation: sidebar-recovery-pulse 1.4s ease-in-out infinite;
  }

  @keyframes sidebar-recovery-pulse {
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

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 10px;
    margin-left: 3px;
  }

  .archived-group {
    margin-top: 8px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding-top: 6px;
  }

  .archived-toggle {
    width: 100%;
    text-align: left;
    background: transparent;
    border: none;
    border-radius: var(--radius-sm, 6px);
    color: var(--fg-dim);
    font-size: 11.5px;
    font-weight: 500;
    padding: 5px 8px;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .archived-toggle:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .archived-row {
    opacity: 0.72;
  }

  .archived-row:hover {
    opacity: 1;
  }

  .subagent-group-row {
    list-style: none;
    margin: 0;
    padding: 0 0 0 12px;
  }

  .subagent-group-toggle {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 5px 8px;
    border: 0;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 11.5px;
    text-align: left;
    min-width: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .subagent-group-toggle:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .subagent-group-row.has-active .subagent-group-toggle {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .sa-caret {
    color: var(--fg-dim);
    width: 10px;
    text-align: center;
    flex-shrink: 0;
  }

  .sa-group-label {
    font-weight: 500;
    flex-shrink: 0;
  }

  .sa-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    font-weight: 400;
  }

  .sa-group-running {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--accent);
    font-size: 10px;
    flex-shrink: 0;
  }

  .muted {
    color: var(--fg-dim);
    font-size: 12px;
  }

  @media (prefers-reduced-motion: reduce) {
    .sidebar-shell,
    .sidebar,
    .sidebar-top-btn,
    .pin-btn .pin-icon,
    .section-toggle-inline,
    .head-btn,
    .thread-group-head,
    .mini-form input,
    .launch-scope-slot,
    .seg-btn,
    .mini,
    .mini.primary,
    .harness-btn,
    .ws-item,
    .thread-item,
    .win-item,
    .archived-row,
    .ws-main,
    .thread-main,
    .win-main,
    .ws-meta-badge.env-btn,
    .row-actions,
    .icon-btn,
    .archived-toggle,
    .subagent-group-toggle {
      transition: none;
    }

    .a2a-pulse,
    .dot.state-recovering {
      animation: none;
    }
  }
</style>
