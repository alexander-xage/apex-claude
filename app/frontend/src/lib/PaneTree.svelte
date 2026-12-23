<script lang="ts">
  import type { BackendClient } from './backend';
  import {
    DEFAULT_SPLIT_RATIO,
    findLeaf,
    listLeaves,
    type DropZone,
    type LayoutNode,
    type PaneTab,
    type SplitDirection,
  } from './layout';
  import Pane from './Pane.svelte';
  import PaneTree from './PaneTree.svelte';
  import type { SettingsTab } from './settingsCommands';
  import type { SessionState } from './stream';
  import type { ThreadsState } from './threads';
  import type {
    AddWorkspaceRequest,
    AgentInfo,
    AgySwarmSnapshot,
    ApexChangedEvent,
    BrowserTabInfo,
    EnvironmentStatus,
    QuickLaunchOptions,
    UIPrefs,
    VaultEntryRequest,
    VoiceStatus,
    Workspace,
  } from './types';

  interface Props {
    node: LayoutNode;
    tabsById: Record<string, PaneTab>;
    activePaneId: string;
    hotkeysEnabled?: boolean;
    zoomedPaneId: string | null;
    totalLeafCount?: number;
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
    onFocusPane: (paneId: string) => void;
    onActivateTab: (paneId: string, tabId: string) => void;
    onCloseTab: (paneId: string, tabId: string) => void;
    onClosePane: (paneId: string) => void;
    onSplitPane: (paneId: string, direction: SplitDirection) => void;
    onResizeSplit: (splitId: string, ratio: number) => void;
    onSwapPane: (paneId: string) => void;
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
    node,
    tabsById,
    activePaneId,
    hotkeysEnabled = true,
    zoomedPaneId,
    totalLeafCount,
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
    onFocusPane,
    onActivateTab,
    onCloseTab,
    onClosePane,
    onSplitPane,
    onResizeSplit,
    onSwapPane,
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

  let splitEl: HTMLDivElement | undefined = $state();
  let dragging = $state(false);

  let leafCount = $derived(totalLeafCount ?? listLeaves(node).length);
  let zoomedLeaf = $derived(
    totalLeafCount === undefined && zoomedPaneId ? findLeaf(node, zoomedPaneId) : null,
  );

  function startDividerDrag(
    event: PointerEvent,
    splitId: string,
    direction: SplitDirection,
  ): void {
    if (!splitEl) return;
    event.preventDefault();
    dragging = true;
    const container = splitEl;

    const updateFromClient = (clientX: number, clientY: number): void => {
      const rect = container.getBoundingClientRect();
      if (direction === 'horizontal' && rect.width > 0) {
        onResizeSplit(splitId, (clientX - rect.left) / rect.width);
      } else if (direction === 'vertical' && rect.height > 0) {
        onResizeSplit(splitId, (clientY - rect.top) / rect.height);
      }
    };

    const onMove = (e: PointerEvent): void => {
      updateFromClient(e.clientX, e.clientY);
    };

    const onUp = (): void => {
      dragging = false;
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onUp);
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  }

  function handleDividerKeydown(
    event: KeyboardEvent,
    splitId: string,
    direction: SplitDirection,
    currentRatio: number,
  ): void {
    const step = 0.05;
    if (direction === 'horizontal') {
      if (event.key === 'ArrowLeft') {
        event.preventDefault();
        onResizeSplit(splitId, currentRatio - step);
      } else if (event.key === 'ArrowRight') {
        event.preventDefault();
        onResizeSplit(splitId, currentRatio + step);
      }
    } else {
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        onResizeSplit(splitId, currentRatio - step);
      } else if (event.key === 'ArrowDown') {
        event.preventDefault();
        onResizeSplit(splitId, currentRatio + step);
      }
    }
  }
</script>

{#if zoomedLeaf}
  <Pane
    pane={zoomedLeaf}
    {tabsById}
    isActive={zoomedLeaf.id === activePaneId}
    {hotkeysEnabled}
    isZoomed={true}
    canClose={leafCount > 1 || zoomedLeaf.tabs.length > 0}
    canSwap={leafCount > 1}
    canZoom={true}
    {threads}
    {agySwarms}
    {onSwarmSnapshot}
    {workspaces}
    {activeWorkspaceId}
    {envStatusByWorkspace}
    {filesTabPrefs}
    {agents}
    {client}
    {apexRevision}
    {lastApexEvent}
    {showSystemLogs}
    {defaultHarness}
    {acpPrefs}
    {uiPrefs}
    {modelRepo}
    {voiceStatus}
    {pendingVaultRequests}
    {onUpdatePrefs}
    {onAddWorkspace}
    {onOpenOnboarding}
    onFocus={onFocusPane}
    {onActivateTab}
    {onCloseTab}
    {onClosePane}
    onSplit={onSplitPane}
    onSwap={onSwapPane}
    {onToggleZoom}
    {onDropThread}
    {onUpdateSession}
    {onResumeThread}
    {onRestartThread}
    {onArchiveThread}
    {onCloseThread}
    {onQuickLaunchInPane}
    {onOpenThreadInPane}
    {onSelectWorkspace}
    {onOpenSettings}
    {onOpenVoiceSettings}
    {onOpenEnv}
    {settingsTabRequest}
    {onOpenFilesInPane}
    {onOpenSwarm}
    {onOpenVault}
    {onOpenBrowser}
    {onReplaceBrowserTab}
    {onDetachThread}
    {onFocusThread}
    {onOpenLedgerItem}
    {onOpenWorkerDiff}
    {onUpdateTabLabel}
  />
{:else if node.kind === 'leaf'}
  <Pane
    pane={node}
    {tabsById}
    isActive={node.id === activePaneId}
    {hotkeysEnabled}
    isZoomed={zoomedPaneId === node.id}
    canClose={leafCount > 1 || node.tabs.length > 0}
    canSwap={leafCount > 1}
    canZoom={leafCount > 1}
    {threads}
    {agySwarms}
    {onSwarmSnapshot}
    {workspaces}
    {activeWorkspaceId}
    {envStatusByWorkspace}
    {filesTabPrefs}
    {agents}
    {client}
    {apexRevision}
    {lastApexEvent}
    {showSystemLogs}
    {defaultHarness}
    {acpPrefs}
    {uiPrefs}
    {modelRepo}
    {voiceStatus}
    {pendingVaultRequests}
    {onUpdatePrefs}
    {onAddWorkspace}
    {onOpenOnboarding}
    onFocus={onFocusPane}
    {onActivateTab}
    {onCloseTab}
    {onClosePane}
    onSplit={onSplitPane}
    onSwap={onSwapPane}
    {onToggleZoom}
    {onDropThread}
    {onUpdateSession}
    {onResumeThread}
    {onRestartThread}
    {onArchiveThread}
    {onCloseThread}
    {onQuickLaunchInPane}
    {onOpenThreadInPane}
    {onSelectWorkspace}
    {onOpenSettings}
    {onOpenVoiceSettings}
    {onOpenEnv}
    {settingsTabRequest}
    {onOpenFilesInPane}
    {onOpenSwarm}
    {onOpenVault}
    {onOpenBrowser}
    {onReplaceBrowserTab}
    {onDetachThread}
    {onFocusThread}
    {onOpenLedgerItem}
    {onOpenWorkerDiff}
    {onUpdateTabLabel}
  />
{:else}
  <div
    class="split split-{node.direction}"
    class:dragging
    bind:this={splitEl}
    data-slot="pane-split"
    data-state={dragging ? 'dragging' : 'idle'}
    data-orientation={node.direction}
    data-split-id={node.id}
  >
    <div class="slot" style="flex: 0 0 calc({node.ratio * 100}% - 0.5px);">
      <PaneTree
        node={node.first}
        {tabsById}
        {activePaneId}
        {hotkeysEnabled}
        zoomedPaneId={null}
        totalLeafCount={leafCount}
        {threads}
        {agySwarms}
        {onSwarmSnapshot}
        {workspaces}
        {activeWorkspaceId}
        {envStatusByWorkspace}
        {filesTabPrefs}
        {agents}
        {client}
        {apexRevision}
        {lastApexEvent}
        {showSystemLogs}
        {defaultHarness}
        {acpPrefs}
        {uiPrefs}
        {modelRepo}
        {voiceStatus}
        {pendingVaultRequests}
        {onUpdatePrefs}
        {onAddWorkspace}
        {onOpenOnboarding}
        {onFocusPane}
        {onActivateTab}
        {onCloseTab}
        {onClosePane}
        {onSplitPane}
        {onResizeSplit}
        {onSwapPane}
        {onToggleZoom}
        {onDropThread}
        {onUpdateSession}
        {onResumeThread}
        {onRestartThread}
        {onArchiveThread}
        {onCloseThread}
        {onQuickLaunchInPane}
        {onOpenThreadInPane}
        {onSelectWorkspace}
        {onOpenSettings}
        {onOpenVoiceSettings}
        {onOpenEnv}
        {settingsTabRequest}
        {onOpenFilesInPane}
        {onOpenSwarm}
        {onOpenVault}
        {onOpenBrowser}
        {onReplaceBrowserTab}
        {onDetachThread}
        {onFocusThread}
        {onOpenLedgerItem}
        {onOpenWorkerDiff}
        {onUpdateTabLabel}
      />
    </div>

    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
    <div
      class="divider divider-{node.direction}"
      data-slot="pane-divider"
      data-orientation={node.direction === 'horizontal' ? 'vertical' : 'horizontal'}
      data-state={dragging ? 'dragging' : 'idle'}
      role="separator"
      aria-orientation={node.direction === 'horizontal' ? 'vertical' : 'horizontal'}
      aria-label="Resize split pane"
      aria-valuenow={Math.round(node.ratio * 100)}
      aria-valuemin={15}
      aria-valuemax={85}
      tabindex="0"
      title="Drag to resize · Double-click to reset"
      onpointerdown={(e) => startDividerDrag(e, node.id, node.direction)}
      ondblclick={() => onResizeSplit(node.id, DEFAULT_SPLIT_RATIO)}
      onkeydown={(e) => handleDividerKeydown(e, node.id, node.direction, node.ratio)}
    ></div>

    <div class="slot slot-second">
      <PaneTree
        node={node.second}
        {tabsById}
        {activePaneId}
        {hotkeysEnabled}
        zoomedPaneId={null}
        totalLeafCount={leafCount}
        {threads}
        {agySwarms}
        {onSwarmSnapshot}
        {workspaces}
        {activeWorkspaceId}
        {envStatusByWorkspace}
        {filesTabPrefs}
        {agents}
        {client}
        {apexRevision}
        {lastApexEvent}
        {showSystemLogs}
        {defaultHarness}
        {acpPrefs}
        {uiPrefs}
        {modelRepo}
        {voiceStatus}
        {pendingVaultRequests}
        {onUpdatePrefs}
        {onAddWorkspace}
        {onOpenOnboarding}
        {onFocusPane}
        {onActivateTab}
        {onCloseTab}
        {onClosePane}
        {onSplitPane}
        {onResizeSplit}
        {onSwapPane}
        {onToggleZoom}
        {onDropThread}
        {onUpdateSession}
        {onResumeThread}
        {onRestartThread}
        {onArchiveThread}
        {onCloseThread}
        {onQuickLaunchInPane}
        {onOpenThreadInPane}
        {onSelectWorkspace}
        {onOpenSettings}
        {onOpenVoiceSettings}
        {onOpenEnv}
        {settingsTabRequest}
        {onOpenFilesInPane}
        {onOpenSwarm}
        {onOpenVault}
        {onOpenBrowser}
        {onReplaceBrowserTab}
        {onDetachThread}
        {onFocusThread}
        {onOpenLedgerItem}
        {onOpenWorkerDiff}
        {onUpdateTabLabel}
      />
    </div>
  </div>
{/if}

<style>
  .split {
    display: flex;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
  }

  .split-horizontal {
    flex-direction: row;
  }

  .split-vertical {
    flex-direction: column;
  }

  .split.dragging {
    user-select: none;
  }

  .slot {
    min-width: 0;
    min-height: 0;
    display: flex;
  }

  .slot-second {
    flex: 1 1 0;
  }

  .divider {
    flex: 0 0 1px;
    background: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    position: relative;
    z-index: 4;
    touch-action: none;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  /* Invisible expanded hit target for effortless pointer resizing */
  .divider::before {
    content: '';
    position: absolute;
    background: transparent;
  }

  /* Expanding highlight pill shown smoothly on hover, focus, or active drag */
  .divider::after {
    content: '';
    position: absolute;
    background: color-mix(in srgb, var(--accent) 62%, transparent);
    border-radius: var(--radius-pill, 999px);
    opacity: 0;
    pointer-events: none;
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .divider-horizontal {
    width: 1px;
    cursor: col-resize;
  }

  .divider-horizontal::before {
    top: 0;
    bottom: 0;
    left: -4px;
    right: -4px;
  }

  .divider-horizontal::after {
    top: 0;
    bottom: 0;
    left: -1px;
    width: 3px;
    transform-origin: center;
    transform: scaleX(0.35);
  }

  .divider-vertical {
    height: 1px;
    cursor: row-resize;
  }

  .divider-vertical::before {
    left: 0;
    right: 0;
    top: -4px;
    bottom: -4px;
  }

  .divider-vertical::after {
    left: 0;
    right: 0;
    top: -1px;
    height: 3px;
    transform-origin: center;
    transform: scaleY(0.35);
  }

  .divider:hover::after,
  .split.dragging > .divider::after {
    opacity: 1;
    transform: scale(1);
  }

  .divider:focus-visible::after {
    opacity: 1;
    transform: scale(1);
    background: var(--accent);
  }

  .divider:focus-visible {
    outline: none;
  }

  @media (prefers-reduced-motion: reduce) {
    .divider,
    .divider::after {
      transition: none;
    }
  }
</style>
