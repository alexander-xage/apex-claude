<script lang="ts">
  import { formatLedgerId } from './apex';
  import { harnessBadge, type BackendClient } from './backend';
  import ChatCanvas from './ChatCanvas.svelte';
  import DiffPane from './DiffPane.svelte';
  import {
    isDetachableTab,
    THREAD_DRAG_MIME,
    threadTab,
    type DropZone,
    type LeafNode,
    type PaneTab,
    type SplitDirection,
  } from './layout';
  import LedgerPane from './LedgerPane.svelte';
  import type { SessionState } from './stream';
  import {
    countChildWorkers,
    resolveWorkerRepoRoot,
    type ThreadsState,
  } from './threads';
  import type { AgentInfo, ApexChangedEvent, Workspace } from './types';

  interface Props {
    pane: LeafNode;
    tabsById: Record<string, PaneTab>;
    isActive: boolean;
    hotkeysEnabled?: boolean;
    isZoomed: boolean;
    canClose: boolean;
    canSwap: boolean;
    canZoom: boolean;
    threads: ThreadsState;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    agents: AgentInfo[];
    client: BackendClient;
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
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
    onQuickLaunchInPane: (paneId: string, harness: string, workspaceId: string) => Promise<void>;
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
    isZoomed,
    canClose,
    canSwap,
    canZoom,
    threads,
    workspaces,
    activeWorkspaceId,
    agents,
    client,
    apexRevision,
    lastApexEvent,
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
    onQuickLaunchInPane,
    onDetachThread,
    onFocusThread,
    onOpenLedgerItem,
    onOpenWorkerDiff,
    onUpdateTabLabel,
  }: Props = $props();

  let paneEl: HTMLElement | undefined = $state();
  let dropZone = $state<DropZone | null>(null);
  let launchingHarness = $state<string | null>(null);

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
  let targetWorkspaceId = $derived(activeWorkspaceId || workspaces[0]?.id || '');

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

  async function handleEmptyLaunch(harnessId: string): Promise<void> {
    if (!targetWorkspaceId || launchingHarness) return;
    launchingHarness = harnessId;
    try {
      await onQuickLaunchInPane(pane.id, harnessId, targetWorkspaceId);
    } finally {
      launchingHarness = null;
    }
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
  ondragover={handleDragOver}
  ondragleave={handleDragLeave}
  ondrop={handleDrop}
>
  <header class="pane-bar">
    <div class="tabs" role="tablist" aria-label={`Tabs in ${pane.id}`}>
      {#if pane.tabs.length === 0}
        <span class="empty-tab">empty pane</span>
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
              onkeydown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  onActivateTab(pane.id, tabId);
                }
              }}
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
              <button
                type="button"
                class="tab-close"
                title="Close tab (Cmd/Ctrl+W)"
                aria-label={`Close tab ${rec?.info.title ?? tab.threadId}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >
                ×
              </button>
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
              onkeydown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  onActivateTab(pane.id, tabId);
                }
              }}
            >
              <span class="tab-badge badge-ledger">LDG</span>
              <span class="tab-title" {title}>{title}</span>
              <button
                type="button"
                class="tab-close"
                title="Close tab (Cmd/Ctrl+W)"
                aria-label={`Close tab ${title}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >
                ×
              </button>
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
              onkeydown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  onActivateTab(pane.id, tabId);
                }
              }}
            >
              <span class="tab-badge badge-diff">DIFF</span>
              <span class="tab-title" {title}>{title}</span>
              <button
                type="button"
                class="tab-close"
                title="Close tab (Cmd/Ctrl+W)"
                aria-label={`Close tab ${title}`}
                onclick={(e) => {
                  e.stopPropagation();
                  onCloseTab(pane.id, tabId);
                }}
              >
                ×
              </button>
            </div>
          {/if}
        {/each}
      {/if}
    </div>

    <div class="pane-actions">
      {#if isDetachableTab(activeTab)}
        <button
          type="button"
          class="pane-btn"
          title="Pop out / Detach thread into floating window (Cmd/Ctrl+Shift+O)"
          aria-label="Detach thread"
          onclick={(e) => {
            e.stopPropagation();
            if (isDetachableTab(activeTab)) {
              onDetachThread(activeTab.threadId);
            }
          }}
        >
          ↗
        </button>
      {/if}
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
      {#if canSwap}
        <button
          type="button"
          class="pane-btn"
          title="Swap with next pane (Cmd/Ctrl+Shift+S)"
          aria-label="Swap pane"
          onclick={(e) => {
            e.stopPropagation();
            onSwap(pane.id);
          }}
        >
          ⇄
        </button>
      {/if}
      {#if canZoom || isZoomed}
        <button
          type="button"
          class="pane-btn"
          class:active-btn={isZoomed}
          title={isZoomed ? 'Unzoom pane (Cmd/Ctrl+Shift+Enter)' : 'Zoom pane (Cmd/Ctrl+Shift+Enter)'}
          aria-label={isZoomed ? 'Unzoom pane' : 'Zoom pane'}
          onclick={(e) => {
            e.stopPropagation();
            onToggleZoom(pane.id);
          }}
        >
          {isZoomed ? '⤡' : '⤢'}
        </button>
      {/if}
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

  {#if activeTab?.kind === 'thread' && activeThread && (activeIsWorker || activeChildCount > 0)}
    <div class="context-bar" aria-label="Thread relationship context">
      <div class="context-left">
        {#if activeIsWorker}
          <span
            class="ctx-pill worker"
            title={activeWorkerId ? `Delegated worker ${activeWorkerId}` : 'Delegated child thread'}
          >
            ↳ {activeWorkerId ? `worker ${activeWorkerId}` : 'child'}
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
            orchestrator · {activeChildCount} {activeChildCount === 1 ? 'worker' : 'workers'}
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
      <ChatCanvas
        {client}
        threadId={activeTab.threadId}
        thread={activeThread}
        {agents}
        focused={isActive && hotkeysEnabled}
        {onUpdateSession}
        {onResumeThread}
        {onRestartThread}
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
    {:else}
      <div class="empty-pane">
        <div class="empty-title">&gt; Empty pane ({pane.id})</div>
        <div class="empty-hint">
          Click or drag a thread from the sidebar, or launch a new thread here:
        </div>
        {#if targetWorkspaceId && agents.length > 0}
          <div class="quick-launch-row">
            {#each agents as agent (agent.id)}
              <button
                type="button"
                class="launch-chip"
                disabled={!agent.available || launchingHarness !== null}
                title={agent.detail || agent.name}
                onclick={() => void handleEmptyLaunch(agent.id)}
              >
                + {agent.badge}
                <span class="chip-name">{agent.name}</span>
              </button>
            {/each}
          </div>
        {:else}
          <div class="empty-hint">Select or add a workspace in the sidebar to launch a thread.</div>
        {/if}
        <div class="shortcut-hint">
          Alt/Cmd+Opt+Arrow focus · Cmd/Ctrl+D split right · Cmd/Ctrl+Shift+D split down · Cmd/Ctrl+Shift+Enter zoom · Cmd/Ctrl+Shift+O detach
        </div>
      </div>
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
    border: 1px solid var(--border);
    background: var(--bg);
    overflow: hidden;
  }

  .pane.active {
    border-color: var(--accent);
  }

  .pane-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    padding: 0 4px 0 0;
    height: 28px;
    flex-shrink: 0;
    min-width: 0;
  }

  .pane.active .pane-bar {
    border-bottom-color: rgba(88, 166, 255, 0.35);
  }

  .tabs {
    display: flex;
    align-items: stretch;
    flex: 1;
    min-width: 0;
    height: 100%;
    overflow-x: auto;
    scrollbar-width: none;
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

  .tab {
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 0 6px 0 8px;
    border-right: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg-muted);
    font-size: 11px;
    cursor: pointer;
    max-width: 190px;
    min-width: 0;
    flex-shrink: 0;
    user-select: none;
  }

  .tab:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .tab.selected {
    background: var(--bg);
    color: var(--fg);
    box-shadow: inset 0 2px 0 var(--accent);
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
    border: 1px solid rgba(63, 185, 80, 0.65);
    background: rgba(63, 185, 80, 0.14);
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
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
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
    border-color: rgba(210, 153, 34, 0.45);
    background: rgba(210, 153, 34, 0.08);
  }

  .ctx-pill.orch {
    color: var(--ok);
    border-color: rgba(63, 185, 80, 0.45);
    background: rgba(63, 185, 80, 0.08);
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
    background: rgba(88, 166, 255, 0.16);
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
