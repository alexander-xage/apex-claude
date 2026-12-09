<script lang="ts">
  import { harnessBadge, type BackendClient } from './backend';
  import ChatCanvas from './ChatCanvas.svelte';
  import { THREAD_DRAG_MIME, type DropZone, type LeafNode, type SplitDirection } from './layout';
  import type { SessionState } from './stream';
  import type { ThreadsState } from './threads';
  import type { AgentInfo, Workspace } from './types';

  interface Props {
    pane: LeafNode;
    isActive: boolean;
    isZoomed: boolean;
    canClose: boolean;
    canSwap: boolean;
    canZoom: boolean;
    threads: ThreadsState;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    agents: AgentInfo[];
    client: BackendClient;
    onFocus: (paneId: string) => void;
    onActivateTab: (paneId: string, threadId: string) => void;
    onCloseTab: (paneId: string, threadId: string) => void;
    onClosePane: (paneId: string) => void;
    onSplit: (paneId: string, direction: SplitDirection) => void;
    onSwap: (paneId: string) => void;
    onToggleZoom: (paneId: string) => void;
    onDropThread: (paneId: string, threadId: string, zone: DropZone) => void;
    onUpdateSession: (threadId: string, updater: (state: SessionState) => SessionState) => void;
    onRestartThread: (threadId: string) => Promise<void>;
    onQuickLaunchInPane: (paneId: string, harness: string, workspaceId: string) => Promise<void>;
    onDetachThread: (threadId: string) => void;
  }

  let {
    pane,
    isActive,
    isZoomed,
    canClose,
    canSwap,
    canZoom,
    threads,
    workspaces,
    activeWorkspaceId,
    agents,
    client,
    onFocus,
    onActivateTab,
    onCloseTab,
    onClosePane,
    onSplit,
    onSwap,
    onToggleZoom,
    onDropThread,
    onUpdateSession,
    onRestartThread,
    onQuickLaunchInPane,
    onDetachThread,
  }: Props = $props();

  let paneEl: HTMLElement | undefined = $state();
  let dropZone = $state<DropZone | null>(null);
  let launchingHarness = $state<string | null>(null);

  let activeThread = $derived(pane.activeTabId ? (threads.byId[pane.activeTabId] ?? null) : null);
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
        {#each pane.tabs as tabThreadId (tabThreadId)}
          {@const rec = threads.byId[tabThreadId]}
          {@const isSelected = pane.activeTabId === tabThreadId}
          <div
            class="tab"
            class:selected={isSelected}
            role="tab"
            aria-selected={isSelected}
            tabindex={isSelected ? 0 : -1}
            draggable="true"
            ondragstart={(e) => handleTabDragStart(e, tabThreadId)}
            onclick={() => onActivateTab(pane.id, tabThreadId)}
            onkeydown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                onActivateTab(pane.id, tabThreadId);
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
            <span class="tab-title" title={rec?.info.title ?? tabThreadId}>
              {rec?.info.title ?? tabThreadId}
            </span>
            {#if rec?.unread && !isSelected}
              <span class="unread-dot" title="Unread activity" aria-label="Unread"></span>
            {/if}
            <button
              type="button"
              class="tab-close"
              title="Close tab (Cmd/Ctrl+W)"
              aria-label={`Close tab ${rec?.info.title ?? tabThreadId}`}
              onclick={(e) => {
                e.stopPropagation();
                onCloseTab(pane.id, tabThreadId);
              }}
            >
              ×
            </button>
          </div>
        {/each}
      {/if}
    </div>

    <div class="pane-actions">
      {#if pane.activeTabId}
        <button
          type="button"
          class="pane-btn"
          title="Pop out / Detach thread into floating window (Cmd/Ctrl+Shift+O)"
          aria-label="Detach thread"
          onclick={(e) => {
            e.stopPropagation();
            if (pane.activeTabId) {
              onDetachThread(pane.activeTabId);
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

  <div class="pane-body">
    {#if pane.activeTabId && activeThread}
      <ChatCanvas
        {client}
        threadId={pane.activeTabId}
        thread={activeThread}
        {agents}
        focused={isActive}
        {onUpdateSession}
        {onRestartThread}
        onFocusPane={() => onFocus(pane.id)}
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
