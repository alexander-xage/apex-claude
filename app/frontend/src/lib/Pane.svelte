<script lang="ts">
  import { getContext } from 'svelte';
  import { formatLedgerId } from './apex';
  import { harnessBadge, type BackendClient } from './backend';
  import BrowserPane from './BrowserPane.svelte';
  import ChatCanvas from './ChatCanvas.svelte';
  import {
    copyText,
    isEditableTarget,
    openContextMenu,
    type ContextMenuItem,
  } from './contextMenu';
  import DiffPane from './DiffPane.svelte';
  import FilesPane from './FilesPane.svelte';
  import LauncherPane from './LauncherPane.svelte';
  import {
    THREAD_DRAG_MIME,
    threadTab,
    type DropZone,
    type LeafNode,
    type PaneTab,
    type SplitDirection,
  } from './layout';
  import LedgerPane from './LedgerPane.svelte';
  import SubagentPane from './SubagentPane.svelte';
  import { extractNativeSubagents } from './subagents';
  import SwarmPane from './SwarmPane.svelte';
  import type { SessionState } from './stream';
  import {
    countChildWorkers,
    resolveWorkerRepoRoot,
    type ThreadsState,
  } from './threads';
  import type {
    AddWorkspaceRequest,
    AgentInfo,
    AgySwarmSnapshot,
    ApexChangedEvent,
    BrowserHostContext,
    BrowserTabInfo,
    EnvironmentStatus,
    QuickLaunchOptions,
    UIPrefs,
    VaultEntryRequest,
    VoiceStatus,
    Workspace,
  } from './types';

  interface Props {
    pane: LeafNode;
    tabsById: Record<string, PaneTab>;
    isActive: boolean;
    hotkeysEnabled?: boolean;
    windowId?: string;
    overlaySuppressed?: boolean;
    isZoomed: boolean;
    canClose: boolean;
    canSwap: boolean;
    canZoom: boolean;
    threads: ThreadsState;
    agySwarms?: Record<string, AgySwarmSnapshot>;
    onSwarmSnapshot?: (snap: AgySwarmSnapshot) => void;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    envStatusByWorkspace?: Record<string, EnvironmentStatus>;
    filesTabPrefs?: Record<string, { workspaceId?: string; initialScope?: 'host' | 'guest' }>;
    agents: AgentInfo[];
    client: BackendClient;
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    showSystemLogs?: boolean;
    defaultHarness?: string;
    acpPrefs?: Record<string, import('./types').ACPUIPrefs>;
    uiPrefs?: UIPrefs;
    modelRepo?: import('./types').ModelRepositorySnapshot | null;
    voiceStatus?: VoiceStatus | null;
    pendingVaultRequests?: VaultEntryRequest[];
    onAddWorkspace?: (req: AddWorkspaceRequest) => Promise<boolean>;
    onOpenOnboarding?: () => void;
    onFocus: (paneId: string) => void;
    onActivateTab: (paneId: string, tabId: string) => void;
    onCloseTab: (paneId: string, tabId: string) => void;
    onClosePane: (paneId: string) => void;
    onSplit: (paneId: string, direction: SplitDirection) => void;
    onSwap: (paneId: string) => void;
    onToggleZoom: (paneId: string) => void;
    onDropThread: (paneId: string, threadId: string, zone: DropZone) => void;
    onUpdateSession: (threadId: string, updater: (state: SessionState) => SessionState) => void;
    onResumeThread: (threadId: string) => Promise<void>;
    onRestartThread: (threadId: string) => Promise<void>;
    onArchiveThread?: (threadId: string) => Promise<void>;
    onCloseThread?: (threadId: string) => Promise<void>;
    onQuickLaunchInPane: (paneId: string, opts: QuickLaunchOptions) => Promise<void>;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onSelectWorkspace: (id: string) => void;
    onOpenSettings: () => void;
    onOpenVoiceSettings?: () => void;
    onOpenEnv?: (workspaceId?: string) => void;
    onOpenFilesInPane?: (paneId: string, rootPath: string) => void;
    onOpenFileLink?: (paneId: string, filePath: string, lineStart?: number, lineEnd?: number) => void;
    onOpenSwarm?: (paneId?: string, rootThreadId?: string) => void;
    onOpenVault?: (paneId?: string) => void;
    onOpenBrowser?: (paneId?: string, url?: string) => void;
    onReplaceBrowserTab?: (paneId: string, oldTabId: string, newTab: BrowserTabInfo) => void;
    onDetachThread: (threadId: string) => void;
    onFocusThread: (threadId: string) => void;
    onOpenLedgerItem: (repoPath: string, agent: string, itemId: number) => void;
    onOpenWorkerDiff: (
      repoRoot: string,
      workerId: string,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onUpdateTabLabel: (tabId: string, label: string) => void;
  }

  let {
    pane,
    tabsById,
    isActive,
    hotkeysEnabled = true,
    windowId,
    overlaySuppressed,
    isZoomed,
    canClose,
    canSwap,
    canZoom,
    threads,
    agySwarms = {},
    onSwarmSnapshot,
    workspaces,
    activeWorkspaceId,
    envStatusByWorkspace = {},
    filesTabPrefs = {},
    agents,
    client,
    apexRevision,
    lastApexEvent,
    showSystemLogs = false,
    defaultHarness = '',
    acpPrefs,
    uiPrefs,
    modelRepo = null,
    voiceStatus = null,
    pendingVaultRequests = [],
    onAddWorkspace,
    onOpenOnboarding,
    onFocus,
    onActivateTab,
    onCloseTab,
    onClosePane,
    onSplit,
    onSwap,
    onToggleZoom,
    onDropThread,
    onUpdateSession,
    onResumeThread,
    onRestartThread,
    onArchiveThread,
    onCloseThread,
    onQuickLaunchInPane,
    onOpenThreadInPane,
    onSelectWorkspace,
    onOpenSettings,
    onOpenVoiceSettings,
    onOpenEnv,
    onOpenFilesInPane,
    onOpenFileLink,
    onOpenSwarm,
    onOpenVault,
    onOpenBrowser,
    onReplaceBrowserTab,
    onDetachThread,
    onFocusThread,
    onOpenLedgerItem,
    onOpenWorkerDiff,
    onUpdateTabLabel,
  }: Props = $props();

  let paneEl: HTMLElement | undefined = $state();
  let dropZone = $state<DropZone | null>(null);

  const browserHostCtx = getContext<BrowserHostContext | undefined>('apexcode:browser-host-context');
  let effectiveWindowId = $derived(windowId ?? browserHostCtx?.windowId ?? 'main');
  let effectiveOverlaySuppressed = $derived(
    Boolean(overlaySuppressed ?? browserHostCtx?.overlaySuppressed ?? false) || Boolean(dropZone),
  );
  let effectiveUIScale = $derived(uiPrefs?.uiScale ?? browserHostCtx?.uiScale ?? 1);

  function tabForId(tabId: string): PaneTab {
    return tabsById[tabId] ?? threadTab(tabId);
  }

  let activeTab = $derived(pane.activeTabId ? tabForId(pane.activeTabId) : null);
  let activeThread = $derived(
    activeTab?.kind === 'thread' ? (threads.byId[activeTab.threadId] ?? null) : null,
  );
  let activeWorkerId = $derived(activeThread?.info.workerId ?? '');
  let activeParentThreadId = $derived(activeThread?.info.parentThreadId ?? '');
  let activeParentRec = $derived(
    activeParentThreadId ? (threads.byId[activeParentThreadId] ?? null) : null,
  );
  let activeWorkerRepoRoot = $derived(
    activeThread && activeWorkerId
      ? resolveWorkerRepoRoot(activeThread.info, workspaces)
      : null,
  );
  let activeIsWorker = $derived(
    Boolean(
      activeThread &&
        (activeWorkerId || activeParentThreadId || activeThread.info.role === 'worker'),
    ),
  );
  let activeChildCount = $derived(
    activeThread ? countChildWorkers(threads, activeThread.info.threadId) : 0,
  );
  let activeNativeSubagentCount = $derived(
    activeThread
      ? extractNativeSubagents(activeThread, agySwarms[activeThread.info.threadId]).length
      : 0,
  );
  let activeTotalSubagentCount = $derived(activeChildCount + activeNativeSubagentCount);
  let swarmActiveCount = $derived.by(() => {
    let total = 0;
    for (const snap of Object.values(agySwarms)) {
      if (snap.exists && snap.live) {
        total += snap.workingCount;
      }
    }
    return total;
  });

  function computeDropZone(event: DragEvent): DropZone {
    if (!paneEl) return 'center';
    const rect = paneEl.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return 'center';
    const rx = (event.clientX - rect.left) / rect.width;
    const ry = (event.clientY - rect.top) / rect.height;
    const edge = 0.22;
    if (rx < edge) return 'left';
    if (rx > 1 - edge) return 'right';
    if (ry < edge) return 'top';
    if (ry > 1 - edge) return 'bottom';
    return 'center';
  }

  function hasThreadPayload(dt: DataTransfer | null): boolean {
    if (!dt) return false;
    return dt.types.includes(THREAD_DRAG_MIME) || dt.types.includes('text/plain');
  }

  function handleDragOver(event: DragEvent): void {
    if (!hasThreadPayload(event.dataTransfer)) return;
    event.preventDefault();
    if (event.dataTransfer) {
      event.dataTransfer.dropEffect = 'move';
    }
    dropZone = computeDropZone(event);
  }

  function handleDragLeave(event: DragEvent): void {
    if (!paneEl) {
      dropZone = null;
      return;
    }
    const related = event.relatedTarget as Node | null;
    if (!related || !paneEl.contains(related)) {
      dropZone = null;
    }
  }

  function handleDrop(event: DragEvent): void {
    event.preventDefault();
    const zone = dropZone ?? computeDropZone(event);
    dropZone = null;
    const threadId =
      event.dataTransfer?.getData(THREAD_DRAG_MIME) ||
      event.dataTransfer?.getData('text/plain') ||
      '';
    if (!threadId || !(threadId in threads.byId)) {
      return;
    }
    onDropThread(pane.id, threadId, zone);
  }

  function handleTabDragStart(event: DragEvent, threadId: string): void {
    if (!event.dataTransfer) return;
    event.dataTransfer.setData(THREAD_DRAG_MIME, threadId);
    event.dataTransfer.setData('text/plain', threadId);
    event.dataTransfer.effectAllowed = 'move';
  }

  function dropLabel(zone: DropZone): string {
    switch (zone) {
      case 'center':
        return 'open tab';
      case 'left':
        return 'split left';
      case 'right':
        return 'split right';
      case 'top':
        return 'split top';
      case 'bottom':
        return 'split bottom';
    }
  }

  function handlePaneContextMenu(event: MouseEvent): void {
    if (isEditableTarget(event.target)) return;
    onFocus(pane.id);
    const mod =
      typeof navigator !== 'undefined' && /mac/i.test(navigator.platform) ? '⌘' : 'Ctrl+';
    const items: ContextMenuItem[] = [];
    const sel = typeof window !== 'undefined' ? window.getSelection()?.toString() ?? '' : '';
    if (sel.trim().length > 0) {
      items.push(
        {
          label: 'Copy Selection',
          shortcut: `${mod}C`,
          action: () => copyText(sel),
        },
        { kind: 'separator' },
      );
    }
    items.push(
      {
        label: 'Split Right',
        shortcut: `${mod}D`,
        action: () => onSplit(pane.id, 'horizontal'),
      },
      {
        label: 'Split Down',
        shortcut: `⇧${mod}D`,
        action: () => onSplit(pane.id, 'vertical'),
      },
    );
    if (canZoom) {
      items.push({
        label: isZoomed ? 'Unzoom Pane' : 'Zoom Pane',
        shortcut: `⇧${mod}↵`,
        action: () => onToggleZoom(pane.id),
      });
    }
    if (canSwap) {
      items.push({
        label: 'Swap with Next Pane',
        shortcut: `⇧${mod}S`,
        action: () => onSwap(pane.id),
      });
    }
    if (activeThread) {
      const tid = activeThread.info.threadId;
      const runState = activeThread.session.runState;
      items.push(
        { kind: 'separator' },
        {
          label: 'Open in External Window',
          shortcut: `⇧${mod}O`,
          action: () => onDetachThread(tid),
        },
        {
          label: runState === 'stopped' || runState === 'error' ? 'Resume Thread' : 'Restart Thread',
          action: () => {
            if (runState === 'stopped' || runState === 'error') {
              void onResumeThread(tid);
            } else {
              void onRestartThread(tid);
            }
          },
        },
        {
          label: 'Copy Thread ID',
          action: () => copyText(tid),
        },
        ...(onArchiveThread
          ? [
              {
                label: 'Archive Thread',
                action: () => void onArchiveThread(tid),
              },
            ]
          : []),
        ...(onCloseThread
          ? [
              {
                label: 'Delete Thread',
                danger: true,
                action: () => void onCloseThread(tid),
              },
            ]
          : []),
      );
    }
    items.push(
      { kind: 'separator' },
      {
        label: 'Settings',
        shortcut: `${mod},`,
        action: () => onOpenSettings(),
      },
    );
    if (pane.activeTabId) {
      const tabId = pane.activeTabId;
      const isSubtab = tabForId(tabId).kind !== 'thread';
      items.push({
        label: isSubtab ? 'Close Subtab' : 'Close Tab',
        shortcut: `${mod}W`,
        danger: true,
        action: () => onCloseTab(pane.id, tabId),
      });
    }
    if (canClose) {
      items.push({
        label: 'Close Pane',
        danger: true,
        action: () => onClosePane(pane.id),
      });
    }
    openContextMenu(event, items);
  }

  function handleInnerTabContextMenu(event: MouseEvent, tabId: string): void {
    onFocus(pane.id);
    const tab = tabForId(tabId);
    const mod =
      typeof navigator !== 'undefined' && /mac/i.test(navigator.platform) ? '⌘' : 'Ctrl+';
    const items: ContextMenuItem[] = [
      {
        label: 'Split Right',
        shortcut: `${mod}D`,
        action: () => onSplit(pane.id, 'horizontal'),
      },
      {
        label: 'Split Down',
        shortcut: `⇧${mod}D`,
        action: () => onSplit(pane.id, 'vertical'),
      },
    ];
    if (tab.kind === 'thread') {
      items.push(
        { kind: 'separator' },
        {
          label: 'Open in External Window',
          shortcut: `⇧${mod}O`,
          action: () => onDetachThread(tab.threadId),
        },
        {
          label: 'Copy Thread ID',
          action: () => copyText(tab.threadId),
        },
        ...(onArchiveThread
          ? [
              {
                label: 'Archive Thread',
                action: () => void onArchiveThread(tab.threadId),
              },
            ]
          : []),
        ...(onCloseThread
          ? [
              {
                label: 'Delete Thread',
                danger: true,
                action: () => void onCloseThread(tab.threadId),
              },
            ]
          : []),
      );
    }
    items.push(
      { kind: 'separator' },
      {
        label: tab.kind === 'thread' ? 'Close Tab' : 'Close Subtab',
        shortcut: `${mod}W`,
        danger: true,
        action: () => onCloseTab(pane.id, tabId),
      },
    );
    openContextMenu(event, items);
  }
  function handleInnerTabKeydown(event: KeyboardEvent, tabId: string): void {
    const idx = pane.tabs.indexOf(tabId);
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      onActivateTab(pane.id, tabId);
    } else if (event.key === 'ArrowRight' && pane.tabs.length > 1 && idx >= 0) {
      event.preventDefault();
      const nextId = pane.tabs[(idx + 1) % pane.tabs.length];
      onActivateTab(pane.id, nextId);
    } else if (event.key === 'ArrowLeft' && pane.tabs.length > 1 && idx >= 0) {
      event.preventDefault();
      const prevId = pane.tabs[(idx - 1 + pane.tabs.length) % pane.tabs.length];
      onActivateTab(pane.id, prevId);
    } else if (event.key === 'Home' && pane.tabs.length > 1) {
      event.preventDefault();
      onActivateTab(pane.id, pane.tabs[0]);
    } else if (event.key === 'End' && pane.tabs.length > 1) {
      event.preventDefault();
      onActivateTab(pane.id, pane.tabs[pane.tabs.length - 1]);
    } else if (event.key === 'Delete') {
      event.preventDefault();
      onCloseTab(pane.id, tabId);
    }
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="pane"
  class:active={isActive}
  class:zoomed={isZoomed}
  bind:this={paneEl}
  data-slot="pane"
  data-state={isActive ? 'active' : 'inactive'}
  data-pane-id={pane.id}
  role="region"
  aria-label={`Pane ${pane.id}`}
  onpointerdown={() => onFocus(pane.id)}
  oncontextmenu={handlePaneContextMenu}
  ondragover={handleDragOver}
  ondragleave={handleDragLeave}
  ondrop={handleDrop}
>
  <header class="pane-bar" data-slot="pane-bar">
    <div class="tabs" role="tablist" aria-label={`Subtabs in pane ${pane.id}`} data-slot="pane-tabs">
      {#if pane.tabs.length === 0}
        <span class="pane-plain-title">New Pane</span>
      {:else}
        {#each pane.tabs as tabId (tabId)}
          {@const tab = tabForId(tabId)}
          {@const isSelected = pane.activeTabId === tabId}
          {#if tab.kind === 'thread'}
            {@const rec = threads.byId[tab.threadId]}
            <div
              class="tab"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              draggable="true"
              ondragstart={(e) => handleTabDragStart(e, tab.threadId)}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span
                class="dot state-{rec?.session.runState ?? rec?.info.state ?? 'stopped'}"
                aria-hidden="true"
              ></span>
              <span class="tab-badge">
                {harnessBadge(rec?.info.harness ?? 'agy', agents)}
              </span>
              <span class="tab-title" title={rec?.info.title ?? tab.threadId}>
                {rec?.info.title ?? tab.threadId}
              </span>
              {#if rec?.unreadA2A && (!isSelected || !isActive)}
                <span
                  class="tab-a2a-pulse"
                  title={`${rec.unreadA2ACount || 1} unread A2A message${(rec.unreadA2ACount || 1) === 1 ? '' : 's'}`}
                  aria-label="Unread A2A message"
                >
                  a2a
                </span>
              {:else if rec?.unread && !isSelected}
                <span class="unread-dot" title="Unread activity" aria-label="Unread"></span>
              {/if}
            </div>
          {:else if tab.kind === 'ledger'}
            {@const title = tab.label ?? `#${formatLedgerId(tab.itemId)} (${tab.agent})`}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-ledger">Ledger</span>
              <span class="tab-title" {title}>{title}</span>
              <button
                type="button"
                class="tab-close"
                title="Close subtab"
                aria-label={`Close ${title}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >×</button>
            </div>
          {:else if tab.kind === 'files'}
            {@const filesLabel = tab.label ?? 'Files'}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              {#if filesLabel !== 'Files'}
                <span class="tab-badge badge-files">Files</span>
              {:else}
                <svg class="tab-icon" viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M2 4.2A1.2 1.2 0 0 1 3.2 3h3l1.3 1.5h5.3A1.2 1.2 0 0 1 14 5.7v6.1a1.2 1.2 0 0 1-1.2 1.2H3.2A1.2 1.2 0 0 1 2 11.8V4.2Z" />
                </svg>
              {/if}
              <span class="tab-title" title={filesLabel}>{filesLabel}</span>
              <button
                type="button"
                class="tab-close"
                title="Close subtab"
                aria-label={`Close ${filesLabel}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >×</button>
            </div>
          {:else if tab.kind === 'browser'}
            {@const browserLabel = tab.label ?? 'Browser'}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-browser">Web</span>
              <span class="tab-title" title={browserLabel}>{browserLabel}</span>
              <button
                type="button"
                class="tab-close"
                title="Close subtab"
                aria-label={`Close ${browserLabel}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >×</button>
            </div>
          {:else if tab.kind === 'swarm'}
            {@const swarmLabel = tab.label ?? 'Swarm'}
            {@const tabSwarm = tab.rootThreadId ? agySwarms[tab.rootThreadId] : null}
            {@const tabWorkingCount = tab.rootThreadId
              ? (tabSwarm?.exists && tabSwarm.live ? tabSwarm.workingCount : 0)
              : swarmActiveCount}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              {#if swarmLabel !== 'Swarm'}
                <span class="tab-badge badge-swarm">Swarm</span>
              {/if}
              <span class="tab-title" title={swarmLabel}>{swarmLabel}</span>
              {#if tabWorkingCount > 0}
                <span class="tab-swarm-count" aria-label={`${tabWorkingCount} active`}>
                  {tabWorkingCount}
                </span>
              {/if}
              <button
                type="button"
                class="tab-close"
                title="Close subtab"
                aria-label={`Close ${swarmLabel}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >×</button>
            </div>
          {:else if tab.kind === 'subagent'}
            {@const parentRec = threads.byId[tab.parentThreadId] ?? null}
            {@const nativeItem = extractNativeSubagents(
              parentRec,
              agySwarms[tab.parentThreadId],
            ).find((s) => s.id === tab.subagentId)}
            {@const subTitle = nativeItem?.title ?? tab.label ?? 'Subagent'}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span
                class="dot state-{nativeItem?.status === 'running'
                  ? 'running'
                  : nativeItem?.status === 'failed'
                    ? 'error'
                    : 'idle'}"
                aria-hidden="true"
              ></span>
              <span class="tab-badge badge-subagent">Sub</span>
              <span class="tab-title" title={subTitle}>{subTitle}</span>
              <button
                type="button"
                class="tab-close"
                title="Close subtab"
                aria-label={`Close ${subTitle}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >×</button>
            </div>
          {:else}
            {@const title = tab.label ?? `w${tab.workerId}`}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              data-slot="pane-tab"
              data-state={isSelected ? 'active' : 'inactive'}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-diff">Diff</span>
              <span class="tab-title" {title}>{title}</span>
              <button
                type="button"
                class="tab-close"
                title="Close subtab"
                aria-label={`Close ${title}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >×</button>
            </div>
          {/if}
        {/each}
      {/if}
    </div>

    <div class="pane-actions" data-slot="pane-actions">
      <button
        type="button"
        class="pane-btn"
        title="Split right (Cmd/Ctrl+D)"
        aria-label="Split right"
        onclick={(e) => {
          e.stopPropagation();
          onSplit(pane.id, 'horizontal');
        }}
      >
        <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect x="2" y="2.5" width="12" height="11" rx="2" />
          <line x1="8" y1="2.5" x2="8" y2="13.5" />
        </svg>
      </button>
      <button
        type="button"
        class="pane-btn"
        title="Split down (Cmd/Ctrl+Shift+D)"
        aria-label="Split down"
        onclick={(e) => {
          e.stopPropagation();
          onSplit(pane.id, 'vertical');
        }}
      >
        <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect x="2" y="2.5" width="12" height="11" rx="2" />
          <line x1="2" y1="8" x2="14" y2="8" />
        </svg>
      </button>
      {#if canClose}
        <button
          type="button"
          class="pane-btn danger"
          title="Close pane"
          aria-label="Close pane"
          onclick={(e) => {
            e.stopPropagation();
            onClosePane(pane.id);
          }}
        >
          <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
            <line x1="4" y1="4" x2="12" y2="12" />
            <line x1="12" y1="4" x2="4" y2="12" />
          </svg>
        </button>
      {/if}
    </div>
  </header>

  {#if activeTab?.kind === 'thread' && activeThread && (activeIsWorker || activeTotalSubagentCount > 0)}
    <div class="context-bar" aria-label="Thread relationship context">
      <div class="context-left">
        {#if activeIsWorker}
          <span
            class="ctx-pill worker"
            title={activeWorkerId
              ? `Delegated worker ${activeWorkerId}`
              : activeThread.info.role === 'subagent'
                ? 'ApexCode subagent'
                : 'Delegated child thread'}
          >
            ↳ {activeWorkerId
              ? `worker ${activeWorkerId}`
              : activeThread.info.role === 'subagent'
                ? 'subagent'
                : 'child'}
          </span>
          {#if activeParentThreadId}
            {#if activeParentRec}
              <button
                type="button"
                class="ctx-btn"
                title={`Jump to parent thread ${activeParentRec.info.title}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onFocusThread(activeParentThreadId);
                }}
              >
                ↑ {activeParentRec.info.title}
              </button>
            {:else}
              <span class="ctx-muted" title={`Parent thread ${activeParentThreadId} is closed`}>
                (parent closed)
              </span>
            {/if}
          {/if}
          {#if activeThread.session.branch || activeThread.info.branch}
            <span class="ctx-branch truncate" title={activeThread.session.branch || activeThread.info.branch}>
              {activeThread.session.branch || activeThread.info.branch}
            </span>
          {/if}
        {:else}
          <span class="ctx-pill orch">
            {activeTotalSubagentCount} {activeTotalSubagentCount === 1 ? 'subagent' : 'subagents'}
          </span>
        {/if}
      </div>

      {#if activeWorkerId && activeWorkerRepoRoot}
        <div class="context-actions">
          <button
            type="button"
            class="ctx-btn diff"
            title={`Open diff for worker ${activeWorkerId}`}
            onclick={(e) => {
              e.stopPropagation();
              onOpenWorkerDiff(
                activeWorkerRepoRoot,
                activeWorkerId,
                'split',
                `w${activeWorkerId} ${activeThread.info.title}`,
              );
            }}
          >
            ± Diff
          </button>
        </div>
      {/if}
    </div>
  {/if}

  <div class="pane-body">
    {#if activeTab?.kind === 'thread' && activeThread}
      {@const threadHarness = activeThread.session.harness || activeThread.info.harness || 'agy'}
      {@const harnessPref = acpPrefs?.[threadHarness]}
      {@const threadWs = activeThread.info.workspaceId
        ? workspaces.find((w) => w.id === activeThread.info.workspaceId)
        : undefined}
      {@const threadEnvStatus = activeThread.info.workspaceId
        ? envStatusByWorkspace[activeThread.info.workspaceId] ?? null
        : null}
      <ChatCanvas
        {client}
        threadId={activeTab.threadId}
        thread={activeThread}
        agySwarm={agySwarms[activeTab.threadId] ?? null}
        envStatus={threadEnvStatus}
        workspaceEnvTarget={threadWs?.envTarget ?? ''}
        workspaceEnvSummary={threadWs?.envSummary ?? ''}
        {agents}
        focused={isActive && hotkeysEnabled}
        {voiceStatus}
        {pendingVaultRequests}
        {showSystemLogs}
        showThoughts={harnessPref?.showThoughts ?? true}
        autoExpandTools={Boolean(harnessPref?.autoExpandTools)}
        midRunDelivery={harnessPref?.midRunDelivery ?? 'queue'}
        {onUpdateSession}
        {onResumeThread}
        {onRestartThread}
        {onArchiveThread}
        onDetachThread={() => onDetachThread(activeTab.threadId)}
        {onOpenSettings}
        {onOpenVoiceSettings}
        {onOpenEnv}
        {onOpenOnboarding}
        onOpenSwarm={onOpenSwarm ? (rootId) => onOpenSwarm(pane.id, rootId) : undefined}
        onOpenVault={onOpenVault ? () => onOpenVault(pane.id) : undefined}
        onOpenBrowser={onOpenBrowser ? (url) => onOpenBrowser(pane.id, url) : undefined}
        onOpenFileLink={onOpenFileLink
          ? (filePath, lineStart, lineEnd) => onOpenFileLink(pane.id, filePath, lineStart, lineEnd)
          : undefined}
        onFocusPane={() => onFocus(pane.id)}
      />
    {:else if activeTab?.kind === 'ledger'}
      <LedgerPane
        {client}
        repoPath={activeTab.repoPath}
        agent={activeTab.agent}
        itemId={activeTab.itemId}
        {apexRevision}
        {lastApexEvent}
        onLabelChange={(label) => onUpdateTabLabel(activeTab.id, label)}
      />
    {:else if activeTab?.kind === 'worker-diff'}
      <DiffPane
        {client}
        repoPath={activeTab.repoPath}
        workerId={activeTab.workerId}
        {apexRevision}
        {lastApexEvent}
        {onOpenLedgerItem}
        onLabelChange={(label) => onUpdateTabLabel(activeTab.id, label)}
      />
    {:else if activeTab?.kind === 'files'}
      {@const fPref = filesTabPrefs[activeTab.id]}
      <FilesPane
        {client}
        rootPath={activeTab.rootPath}
        initialFilePath={activeTab.filePath}
        initialLine={activeTab.lineStart}
        initialEndLine={activeTab.lineEnd}
        workspaceId={fPref?.workspaceId}
        initialScope={fPref?.initialScope}
        {workspaces}
        focused={isActive && hotkeysEnabled}
        onLabelChange={(label) => onUpdateTabLabel(activeTab.id, label)}
      />
    {:else if activeTab?.kind === 'browser'}
      {#key activeTab.tabId}
        <BrowserPane
          {client}
          tabId={activeTab.tabId}
          windowId={effectiveWindowId}
          overlaySuppressed={effectiveOverlaySuppressed}
          isActiveTab={pane.activeTabId === activeTab.id}
          focused={isActive && hotkeysEnabled}
          uiScale={effectiveUIScale}
          onLabelChange={(label) => onUpdateTabLabel(activeTab.id, label)}
          onReopenTab={onReplaceBrowserTab
            ? (newTab) => onReplaceBrowserTab(pane.id, activeTab.id, newTab)
            : undefined}
        />
      {/key}
    {:else if activeTab?.kind === 'swarm'}
      <SwarmPane
        paneId={pane.id}
        {client}
        {threads}
        {agySwarms}
        {onSwarmSnapshot}
        rootThreadId={activeTab.rootThreadId ?? ''}
        {onOpenThreadInPane}
      />
    {:else if activeTab?.kind === 'subagent'}
      <SubagentPane
        {client}
        parentThread={threads.byId[activeTab.parentThreadId] ?? null}
        parentThreadId={activeTab.parentThreadId}
        subagentId={activeTab.subagentId}
        agySwarm={agySwarms[activeTab.parentThreadId] ?? null}
        onFocusParent={onFocusThread}
        onOpenSwarm={onOpenSwarm ? (tid) => onOpenSwarm(pane.id, tid) : undefined}
      />
    {:else}
      <LauncherPane
        paneId={pane.id}
        focused={isActive && hotkeysEnabled}
        {client}
        {workspaces}
        {activeWorkspaceId}
        {threads}
        {agents}
        {defaultHarness}
        {acpPrefs}
        {modelRepo}
        {voiceStatus}
        {onSelectWorkspace}
        {onAddWorkspace}
        {onOpenOnboarding}
        {onOpenSettings}
        {onOpenVoiceSettings}
        {onOpenEnv}
        {onOpenFilesInPane}
        onOpenVault={onOpenVault ? (pId) => onOpenVault(pId) : undefined}
        onOpenBrowser={onOpenBrowser ? (pId, url) => onOpenBrowser(pId, url) : undefined}
        {onOpenThreadInPane}
        {onQuickLaunchInPane}
        {onArchiveThread}
        {onCloseThread}
      />
    {/if}

    {#if dropZone}
      <div class="drop-overlay zone-{dropZone}" aria-hidden="true">
        <span class="drop-label">{dropLabel(dropZone)}</span>
      </div>
    {/if}
  </div>
</div>

<style>
  .pane {
    position: relative;
    display: flex;
    flex-direction: column;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    border: none;
    background: var(--bg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    overflow: hidden;
  }

  .pane-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding: 0 8px;
    height: 32px;
    flex-shrink: 0;
    min-width: 0;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pane.active .pane-bar {
    background: var(--bg);
  }

  .tabs {
    display: flex;
    align-items: center;
    justify-content: flex-start;
    gap: 3px;
    flex: 1 1 auto;
    min-width: 0;
    height: 100%;
    overflow-x: auto;
    overflow-y: hidden;
    scrollbar-width: none;
  }

  .tabs::-webkit-scrollbar {
    display: none;
  }

  .pane-plain-title {
    color: var(--fg-dim);
    font-size: 12px;
    font-weight: 500;
    padding: 2px 10px;
    user-select: none;
  }

  .pane.active .pane-plain-title {
    color: var(--fg-muted);
  }

  .tab {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 0 9px;
    height: 24px;
    border: none;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 12px;
    font-weight: 450;
    cursor: pointer;
    max-width: 210px;
    min-width: 0;
    flex-shrink: 0;
    user-select: none;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pane:not(.active) .tab {
    opacity: 0.72;
  }

  .tab:hover {
    color: var(--fg);
    background: var(--bg-hover);
    opacity: 1;
  }

  .tab.selected {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg);
    font-weight: 500;
    opacity: 1;
  }

  .tab.selected::after {
    content: '';
    position: absolute;
    left: 10px;
    right: 10px;
    bottom: -3px;
    height: 1.5px;
    border-radius: var(--radius-pill, 999px);
    background: var(--border-strong);
    pointer-events: none;
  }

  .pane.active .tab.selected::after {
    background: var(--accent);
  }

  .tab-badge {
    font-family: var(--font-mono);
    font-size: 9.5px;
    font-weight: 500;
    line-height: 1.2;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    flex-shrink: 0;
  }

  .tab-badge.badge-ledger,
  .tab-badge.badge-browser {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .tab-badge.badge-diff {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .tab-icon {
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .tab.selected .tab-icon {
    color: var(--accent);
  }

  .tab-badge.badge-files {
    color: var(--fg-muted);
    background: color-mix(in srgb, var(--fg) 7%, transparent);
  }

  .tab-badge.badge-swarm,
  .tab-badge.badge-subagent {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .tab-swarm-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 9.5px;
    font-weight: 600;
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
    line-height: 1.4;
    flex-shrink: 0;
  }

  .tab-title {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tab-close {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 15px;
    height: 15px;
    padding: 0;
    margin-left: 1px;
    border: none;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-dim);
    font-size: 12px;
    line-height: 1;
    flex-shrink: 0;
    opacity: 0;
    cursor: pointer;
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .tab:hover .tab-close,
  .tab.selected .tab-close,
  .tab-close:focus-visible {
    opacity: 0.72;
  }

  .tab-close:hover {
    opacity: 1;
    background: var(--bg-active, color-mix(in srgb, var(--fg) 10%, transparent));
    color: var(--fg);
  }

  .pane-actions {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
    opacity: 0.35;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pane.active .pane-actions {
    opacity: 0.55;
  }

  .pane-bar:hover .pane-actions,
  .pane-actions:focus-within {
    opacity: 1;
  }

  .pane-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    padding: 0;
    line-height: 1;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pane-btn:hover {
    background: var(--bg-hover);
    border-color: transparent;
    color: var(--fg);
  }

  .pane-btn.danger:hover {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: transparent;
    color: var(--err);
  }

  .pane-body {
    position: relative;
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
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

  .dot.state-waiting-permission {
    background: var(--warn);
  }

  .dot.state-error {
    background: var(--err);
  }

  .unread-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
    flex-shrink: 0;
  }

  .tab-a2a-pulse {
    font-family: var(--font-mono);
    font-size: 9.5px;
    font-weight: 600;
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-radius: var(--radius-pill, 999px);
    padding: 0 5px;
    line-height: 1.4;
    flex-shrink: 0;
  }

  .context-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 10px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 11.5px;
    flex-shrink: 0;
    min-width: 0;
  }

  .context-left,
  .context-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .context-left {
    flex: 1;
    overflow: hidden;
  }

  .context-actions {
    flex-shrink: 0;
  }

  .ctx-pill {
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 8px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid transparent;
    flex-shrink: 0;
  }

  .ctx-pill.worker {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .ctx-pill.orch {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    font-variant-numeric: tabular-nums;
  }

  .ctx-btn {
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-sm, 6px);
    color: var(--fg-muted);
    background: transparent;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    max-width: 200px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ctx-btn:hover {
    background: var(--bg-hover);
    border-color: var(--border);
    color: var(--fg);
  }

  .ctx-btn.diff {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-color: transparent;
  }

  .ctx-btn.diff:hover {
    background: color-mix(in srgb, var(--warn) 20%, transparent);
    border-color: transparent;
    color: var(--fg);
  }

  .ctx-branch {
    font-family: var(--font-mono);
    color: var(--fg-dim);
    font-size: 10.5px;
    min-width: 0;
  }

  .ctx-muted {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .drop-overlay {
    position: absolute;
    pointer-events: none;
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border: 1.5px solid color-mix(in srgb, var(--accent) 55%, transparent);
    border-radius: var(--radius-md, 8px);
    backdrop-filter: blur(2px);
    -webkit-backdrop-filter: blur(2px);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 10;
  }

  .drop-overlay.zone-center {
    inset: 10px;
  }

  .drop-overlay.zone-left {
    top: 8px;
    bottom: 8px;
    left: 8px;
    width: calc(50% - 12px);
  }

  .drop-overlay.zone-right {
    top: 8px;
    bottom: 8px;
    right: 8px;
    width: calc(50% - 12px);
  }

  .drop-overlay.zone-top {
    left: 8px;
    right: 8px;
    top: 8px;
    height: calc(50% - 12px);
  }

  .drop-overlay.zone-bottom {
    left: 8px;
    right: 8px;
    bottom: 8px;
    height: calc(50% - 12px);
  }

  .drop-label {
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
    border-radius: var(--radius-pill, 999px);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
    color: var(--fg);
    padding: 4px 12px;
    font-size: 12px;
    font-weight: 500;
    text-transform: capitalize;
  }

  @media (prefers-reduced-motion: reduce) {
    .pane-bar,
    .tab,
    .pane-actions,
    .pane-btn,
    .ctx-btn {
      transition: none;
    }
  }
</style>
