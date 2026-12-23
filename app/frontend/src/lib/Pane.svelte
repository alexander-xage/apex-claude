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
  import SettingsModal from './SettingsModal.svelte';
  import type { SettingsTab } from './settingsCommands';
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
    onUpdatePrefs?: (next: UIPrefs) => void;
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
    settingsTabRequest?: { tab: SettingsTab; seq: number } | null;
    onOpenFilesInPane?: (paneId: string, rootPath: string) => void;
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
    onUpdatePrefs,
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
    settingsTabRequest = null,
    onOpenFilesInPane,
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
      items.push({
        label: 'Close Tab',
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
        label: 'Close Tab',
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
  data-pane-id={pane.id}
  role="region"
  aria-label={`Pane ${pane.id}`}
  onpointerdown={() => onFocus(pane.id)}
  oncontextmenu={handlePaneContextMenu}
  ondragover={handleDragOver}
  ondragleave={handleDragLeave}
  ondrop={handleDrop}
>
  <header class="pane-bar">
    <div class="pane-bar-spacer" aria-hidden="true"></div>
    <div class="tabs" role="tablist" aria-label={`Tabs in ${pane.id}`}>
      {#if pane.tabs.length === 0}
        <span class="pane-plain-title">New Tab</span>
      {:else}
        {#each pane.tabs as tabId (tabId)}
          {@const tab = tabForId(tabId)}
          {@const isSelected = pane.activeTabId === tabId}
          {#if tab.kind === 'thread'}
            {@const rec = threads.byId[tab.threadId]}
            <div
              class="tab"
              class:selected={isSelected}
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
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-ledger">LDG</span>
              <span class="tab-title" {title}>{title}</span>
            </div>
          {:else if tab.kind === 'settings'}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-settings">SET</span>
              <span class="tab-title" title={tab.label ?? 'Settings'}>{tab.label ?? 'Settings'}</span>
            </div>
          {:else if tab.kind === 'files'}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-files">FILES</span>
              <span class="tab-title" title={tab.label ?? 'Files'}>{tab.label ?? 'Files'}</span>
            </div>
          {:else if tab.kind === 'browser'}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-browser">WEB</span>
              <span class="tab-title" title={tab.label ?? 'Browser'}>{tab.label ?? 'Browser'}</span>
            </div>
          {:else if tab.kind === 'swarm'}
            {@const tabSwarm = tab.rootThreadId ? agySwarms[tab.rootThreadId] : null}
            {@const tabWorkingCount = tab.rootThreadId
              ? (tabSwarm?.exists && tabSwarm.live ? tabSwarm.workingCount : 0)
              : swarmActiveCount}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              oncontextmenu={(e) => handleInnerTabContextMenu(e, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-swarm">SWARM</span>
              <span class="tab-title" title={tab.label ?? 'Swarm'}>{tab.label ?? 'Swarm'}</span>
              {#if tabWorkingCount > 0}
                <span class="tab-swarm-count" aria-label={`${tabWorkingCount} active`}>
                  {tabWorkingCount}
                </span>
              {/if}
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
              <span class="tab-badge badge-subagent">SUB</span>
              <span class="tab-title" title={subTitle}>{subTitle}</span>
            </div>
          {:else}
            {@const title = tab.label ?? `w${tab.workerId}`}
            <div
              class="tab tab-inspector"
              class:selected={isSelected}
              role="tab"
              aria-selected={isSelected}
              tabindex={isSelected ? 0 : -1}
              onclick={() => onActivateTab(pane.id, tabId)}
              onkeydown={(e) => handleInnerTabKeydown(e, tabId)}
            >
              <span class="tab-badge badge-diff">DIFF</span>
              <span class="tab-title" {title}>{title}</span>
            </div>
          {/if}
        {/each}
      {/if}
    </div>

    <div class="pane-actions">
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
        ◫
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
        ⊟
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
          ✕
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
    {:else if activeTab?.kind === 'settings' && uiPrefs && onUpdatePrefs}
      <SettingsModal
        open={true}
        embedded={true}
        focused={isActive && hotkeysEnabled}
        {client}
        prefs={uiPrefs}
        {agents}
        {workspaces}
        {activeWorkspaceId}
        tabRequest={settingsTabRequest}
        {onUpdatePrefs}
        onClose={() => onCloseTab(pane.id, activeTab.id)}
      />
    {:else if activeTab?.kind === 'files'}
      {@const fPref = filesTabPrefs[activeTab.id]}
      <FilesPane
        {client}
        rootPath={activeTab.rootPath}
        initialFilePath={activeTab.filePath}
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
    background: color-mix(in srgb, var(--bg) 94%, var(--bg-elevated));
    overflow: hidden;
    transition: background-color 120ms ease;
  }

  .pane.active {
    background: var(--bg);
  }

  .pane-bar {
    display: grid;
    grid-template-columns: 1fr auto 1fr;
    align-items: center;
    gap: 6px;
    background: color-mix(in srgb, var(--bg-elevated) 72%, var(--bg));
    border-bottom: none;
    box-shadow: inset 0 -1px 0 rgba(255, 255, 255, 0.025);
    padding: 0 4px;
    height: 28px;
    flex-shrink: 0;
    min-width: 0;
  }

  .pane-bar-spacer {
    min-width: 0;
  }

  .pane.active .pane-bar {
    background: var(--bg-elevated);
  }

  .tabs {
    display: flex;
    align-items: stretch;
    justify-content: center;
    min-width: 0;
    max-width: 100%;
    height: 100%;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .pane-actions {
    justify-self: end;
  }

  .tabs::-webkit-scrollbar {
    display: none;
  }

  .empty-tab {
    display: flex;
    align-items: center;
    padding: 0 8px;
    font-size: 11px;
    color: var(--fg-dim);
  }

  .pane-plain-title {
    color: var(--fg-muted);
    font-size: 11px;
    padding: 3px 8px;
    user-select: none;
  }

  .tab {
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    border: none;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    cursor: pointer;
    max-width: 190px;
    min-width: 0;
    flex-shrink: 0;
    user-select: none;
  }

  .tab:hover {
    color: var(--fg);
  }

  .tab.selected {
    background: transparent;
    color: var(--fg);
    font-weight: 600;
  }

  .tab-badge {
    font-size: 10px;
    color: var(--accent);
    flex-shrink: 0;
  }

  .tab-badge.badge-ledger {
    color: var(--ok);
  }

  .tab-badge.badge-diff {
    color: var(--warn);
  }

  .tab-badge.badge-swarm {
    color: var(--accent);
  }

  .tab-badge.badge-subagent {
    color: var(--accent);
  }

  .tab-badge.badge-browser {
    color: var(--ok);
  }

  .tab-swarm-count {
    font-size: 9px;
    font-weight: 700;
    color: var(--ok);
    border: 1px solid color-mix(in srgb, var(--ok) 65%, transparent);
    background: color-mix(in srgb, var(--ok) 14%, transparent);
    padding: 0 3px;
    line-height: 1.25;
    flex-shrink: 0;
  }

  .tab-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tab-close {
    border: 0;
    background: transparent;
    padding: 0 3px;
    font-size: 12px;
    line-height: 1;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .tab-close:hover {
    background: transparent;
    color: var(--err);
  }

  .pane-actions {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
  }

  .pane-btn {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    padding: 1px 5px;
    font-size: 11px;
    line-height: 1.2;
  }

  .pane-btn:hover {
    background: var(--bg-hover);
    border-color: var(--border);
    color: var(--fg);
  }

  .pane-btn.active-btn {
    color: var(--accent);
    border-color: var(--accent);
  }

  .pane-btn.danger:hover {
    color: var(--err);
    border-color: var(--err);
  }

  .pane-body {
    position: relative;
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .empty-pane {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    justify-content: center;
    gap: 10px;
    padding: 20px;
    color: var(--fg-muted);
  }

  .empty-title {
    color: var(--fg);
    font-weight: 600;
  }

  .empty-hint {
    font-size: 12px;
    color: var(--fg-muted);
  }

  .shortcut-hint {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .quick-launch-row {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .launch-chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    font-size: 12px;
  }

  .launch-chip:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  .chip-name {
    color: var(--fg-dim);
    font-size: 11px;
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
    font-size: 9px;
    font-weight: 600;
    color: var(--ok);
    border: 1px solid color-mix(in srgb, var(--ok) 65%, transparent);
    background: color-mix(in srgb, var(--ok) 14%, transparent);
    padding: 0 3px;
    line-height: 1.25;
    flex-shrink: 0;
  }

  .context-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 2px 8px;
    background: color-mix(in srgb, var(--bg-elevated) 55%, var(--bg));
    border-bottom: none;
    font-size: 11px;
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
    font-size: 10px;
    padding: 0 5px;
    border: 1px solid var(--border);
    flex-shrink: 0;
  }

  .ctx-pill.worker {
    color: var(--warn);
    border-color: color-mix(in srgb, var(--warn) 45%, transparent);
    background: color-mix(in srgb, var(--warn) 8%, transparent);
  }

  .ctx-pill.orch {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 45%, transparent);
    background: color-mix(in srgb, var(--ok) 8%, transparent);
  }

  .ctx-btn {
    font-size: 10px;
    padding: 0 6px;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px solid var(--border);
    max-width: 180px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .ctx-btn:hover {
    border-color: var(--accent);
    color: var(--accent);
  }

  .ctx-btn.diff {
    color: var(--warn);
  }

  .ctx-btn.diff:hover {
    border-color: var(--warn);
    color: var(--fg);
  }

  .ctx-branch {
    color: var(--fg-dim);
    font-size: 10px;
  }

  .ctx-muted {
    color: var(--fg-dim);
    font-size: 10px;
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
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    border: 2px dashed var(--accent);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 10;
  }

  .drop-overlay.zone-center {
    inset: 8px;
  }

  .drop-overlay.zone-left {
    top: 4px;
    bottom: 4px;
    left: 4px;
    width: 48%;
  }

  .drop-overlay.zone-right {
    top: 4px;
    bottom: 4px;
    right: 4px;
    width: 48%;
  }

  .drop-overlay.zone-top {
    left: 4px;
    right: 4px;
    top: 4px;
    height: 48%;
  }

  .drop-overlay.zone-bottom {
    left: 4px;
    right: 4px;
    bottom: 4px;
    height: 48%;
  }

  .drop-label {
    background: var(--bg-elevated);
    border: 1px solid var(--accent);
    color: var(--accent);
    padding: 2px 8px;
    font-size: 11px;
  }
</style>
