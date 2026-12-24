export type SplitDirection = 'horizontal' | 'vertical';
export type FocusDirection = 'left' | 'right' | 'up' | 'down';
export type DropZone = 'center' | 'left' | 'right' | 'top' | 'bottom';

export type PaneTabKind =
  | 'thread'
  | 'ledger'
  | 'worker-diff'
  | 'files'
  | 'swarm'
  | 'subagent'
  | 'browser';

export interface ThreadPaneTab {
  kind: 'thread';
  id: string;
  threadId: string;
}

export interface LedgerPaneTab {
  kind: 'ledger';
  id: string;
  repoPath: string;
  agent: string;
  itemId: number;
  label?: string;
}

export interface WorkerDiffPaneTab {
  kind: 'worker-diff';
  id: string;
  repoPath: string;
  workerId: string;
  label?: string;
}

export interface FilesPaneTab {
  kind: 'files';
  id: string;
  rootPath: string;
  filePath?: string;
  lineStart?: number;
  lineEnd?: number;
  label?: string;
}

export interface SwarmPaneTab {
  kind: 'swarm';
  id: string;
  label?: string;
  rootThreadId?: string;
}

export interface SubagentPaneTab {
  kind: 'subagent';
  id: string;
  parentThreadId: string;
  subagentId: string;
  label?: string;
}

export interface BrowserPaneTab {
  kind: 'browser';
  id: string;
  tabId: string;
  label?: string;
}

export type PaneTab =
  | ThreadPaneTab
  | LedgerPaneTab
  | WorkerDiffPaneTab
  | FilesPaneTab
  | SwarmPaneTab
  | SubagentPaneTab
  | BrowserPaneTab;

export interface LeafNode {
  kind: 'leaf';
  id: string;
  tabs: string[];
  activeTabId: string | null;
}

export interface SplitNode {
  kind: 'split';
  id: string;
  direction: SplitDirection;
  ratio: number;
  first: LayoutNode;
  second: LayoutNode;
}

export type LayoutNode = LeafNode | SplitNode;

export interface LayoutState {
  root: LayoutNode;
  activePaneId: string;
  zoomedPaneId: string | null;
  nextId: number;
  /**
   * Metadata map for non-thread (inspectable) pane tabs keyed by tab ID.
   * Optional so persisted or legacy CP2/CP3 layouts without `tabsById` load seamlessly:
   * any tab ID absent from `tabsById` resolves as a `thread` tab with `threadId === tabId`.
   */
  tabsById?: Record<string, PaneTab>;
}

export interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export const MIN_SPLIT_RATIO = 0.15;
export const MAX_SPLIT_RATIO = 0.85;
export const DEFAULT_SPLIT_RATIO = 0.5;
export const THREAD_DRAG_MIME = 'application/x-apex-thread';

const EPS = 1e-6;

export function clampRatio(ratio: number): number {
  if (!Number.isFinite(ratio)) {
    return DEFAULT_SPLIT_RATIO;
  }
  return Math.max(MIN_SPLIT_RATIO, Math.min(MAX_SPLIT_RATIO, ratio));
}

export function threadTab(threadId: string): ThreadPaneTab {
  return { kind: 'thread', id: threadId, threadId };
}

export function ledgerTabId(repoPath: string, agent: string, itemId: number): string {
  return `ledger:${encodeURIComponent(repoPath)}:${encodeURIComponent(agent)}:${itemId}`;
}

export function ledgerTab(
  repoPath: string,
  agent: string,
  itemId: number,
  label?: string,
): LedgerPaneTab {
  const tab: LedgerPaneTab = {
    kind: 'ledger',
    id: ledgerTabId(repoPath, agent, itemId),
    repoPath,
    agent,
    itemId,
  };
  if (label) {
    tab.label = label;
  }
  return tab;
}

export function workerDiffTabId(repoPath: string, workerId: string): string {
  return `worker-diff:${encodeURIComponent(repoPath)}:${encodeURIComponent(workerId)}`;
}

export function workerDiffTab(
  repoPath: string,
  workerId: string,
  label?: string,
): WorkerDiffPaneTab {
  const tab: WorkerDiffPaneTab = {
    kind: 'worker-diff',
    id: workerDiffTabId(repoPath, workerId),
    repoPath,
    workerId,
  };
  if (label) {
    tab.label = label;
  }
  return tab;
}

export const SWARM_TAB_ID = 'swarm';

export function swarmTabId(threadId: string): string {
  return threadId ? `swarm:${threadId}` : SWARM_TAB_ID;
}

export function swarmTab(rootThreadId = '', label = 'Swarm'): SwarmPaneTab {
  const tab: SwarmPaneTab = {
    kind: 'swarm',
    id: swarmTabId(rootThreadId),
    label,
  };
  if (rootThreadId) {
    tab.rootThreadId = rootThreadId;
  }
  return tab;
}

export function subagentTabId(parentThreadId: string, subagentId: string): string {
  return `subagent:${encodeURIComponent(parentThreadId)}:${encodeURIComponent(subagentId)}`;
}

export function subagentTab(
  parentThreadId: string,
  subagentId: string,
  label = 'Subagent',
): SubagentPaneTab {
  return {
    kind: 'subagent',
    id: subagentTabId(parentThreadId, subagentId),
    parentThreadId,
    subagentId,
    label,
  };
}

export function browserTabId(tabId: string): string {
  return `browser:${encodeURIComponent(tabId)}`;
}

export function browserTab(tabId: string, label?: string): BrowserPaneTab {
  const tab: BrowserPaneTab = {
    kind: 'browser',
    id: browserTabId(tabId),
    tabId,
  };
  if (label) {
    tab.label = label;
  }
  return tab;
}

let filesTabSeq = 0;

export function filesTab(
  rootPath = '',
  label?: string,
  filePath?: string,
  lineStart?: number,
  lineEnd?: number,
): FilesPaneTab {
  filesTabSeq += 1;
  const id = `files:${Date.now().toString(36)}-${filesTabSeq}`;
  const baseName = rootPath.replace(/[\\/]+$/, '').split(/[\\/]/).pop();
  const tab: FilesPaneTab = {
    kind: 'files',
    id,
    rootPath,
    label: label || (baseName ? `Files: ${baseName}` : 'Files'),
  };
  if (filePath) {
    tab.filePath = filePath;
  }
  if (typeof lineStart === 'number' && Number.isInteger(lineStart) && lineStart > 0) {
    tab.lineStart = lineStart;
  }
  if (
    typeof lineEnd === 'number' &&
    Number.isInteger(lineEnd) &&
    lineEnd > 0 &&
    (!tab.lineStart || lineEnd >= tab.lineStart)
  ) {
    tab.lineEnd = lineEnd;
  }
  return tab;
}

export function resolveTab(state: LayoutState, tabId: string): PaneTab {
  const registered = state.tabsById?.[tabId];
  if (registered) {
    return registered;
  }
  return threadTab(tabId);
}

export function isDetachableTab(tab: PaneTab | null | undefined): tab is ThreadPaneTab {
  return Boolean(tab && tab.kind === 'thread');
}

function registerTab(
  tabsById: Record<string, PaneTab> | undefined,
  tab: PaneTab,
): Record<string, PaneTab> {
  const current = tabsById ?? {};
  if (tab.kind === 'thread') {
    if (tab.id in current) {
      const next = { ...current };
      delete next[tab.id];
      return next;
    }
    return current;
  }
  return { ...current, [tab.id]: tab };
}

function gcTabsById(
  root: LayoutNode,
  tabsById: Record<string, PaneTab> | undefined,
): Record<string, PaneTab> {
  if (!tabsById) {
    return {};
  }
  const keys = Object.keys(tabsById);
  if (keys.length === 0) {
    return {};
  }
  const live = new Set<string>();
  for (const leaf of listLeaves(root)) {
    for (const tabId of leaf.tabs) {
      live.add(tabId);
    }
  }
  let changed = false;
  const next: Record<string, PaneTab> = {};
  for (const key of keys) {
    if (live.has(key)) {
      next[key] = tabsById[key];
    } else {
      changed = true;
    }
  }
  return changed ? next : tabsById;
}

export function createInitialLayout(initialThreadId?: string): LayoutState {
  const leaf: LeafNode = {
    kind: 'leaf',
    id: 'p1',
    tabs: initialThreadId ? [initialThreadId] : [],
    activeTabId: initialThreadId ?? null,
  };
  return {
    root: leaf,
    activePaneId: leaf.id,
    zoomedPaneId: null,
    nextId: 2,
    tabsById: {},
  };
}

export function findLeaf(node: LayoutNode, paneId: string): LeafNode | null {
  if (node.kind === 'leaf') {
    return node.id === paneId ? node : null;
  }
  return findLeaf(node.first, paneId) ?? findLeaf(node.second, paneId);
}

export function listLeaves(node: LayoutNode): LeafNode[] {
  if (node.kind === 'leaf') {
    return [node];
  }
  return [...listLeaves(node.first), ...listLeaves(node.second)];
}

export function findPaneContainingTab(node: LayoutNode, tabId: string): LeafNode | null {
  if (node.kind === 'leaf') {
    return node.tabs.includes(tabId) ? node : null;
  }
  return findPaneContainingTab(node.first, tabId) ?? findPaneContainingTab(node.second, tabId);
}

export function findPaneContainingThread(node: LayoutNode, threadId: string): LeafNode | null {
  return findPaneContainingTab(node, threadId);
}

export function getActivePane(state: LayoutState): LeafNode {
  return findLeaf(state.root, state.activePaneId) ?? listLeaves(state.root)[0];
}

export function getActiveTab(state: LayoutState): PaneTab | null {
  const activeTabId = getActivePane(state).activeTabId;
  return activeTabId ? resolveTab(state, activeTabId) : null;
}

export function getActiveThreadId(state: LayoutState): string | null {
  const tab = getActiveTab(state);
  return tab?.kind === 'thread' ? tab.threadId : null;
}

/**
 * Returns the set of threadIds currently displayed on screen.
 * Only `thread` tabs are included — inspectable tabs (`ledger`, `worker-diff`) are excluded.
 * When zoomed, only the zoomed pane's active tab is visible; otherwise every leaf's active tab is visible.
 */
export function getVisibleThreadIds(state: LayoutState): Set<string> {
  const visible = new Set<string>();
  const addIfThread = (tabId: string | null): void => {
    if (!tabId) return;
    const tab = resolveTab(state, tabId);
    if (tab.kind === 'thread') {
      visible.add(tab.threadId);
    }
  };
  if (state.zoomedPaneId) {
    const zoomed = findLeaf(state.root, state.zoomedPaneId);
    if (zoomed) {
      addIfThread(zoomed.activeTabId);
      return visible;
    }
  }
  for (const leaf of listLeaves(state.root)) {
    addIfThread(leaf.activeTabId);
  }
  return visible;
}

export function computeLeafRects(
  node: LayoutNode,
  bounds: Rect = { x: 0, y: 0, w: 1, h: 1 },
  out: Map<string, Rect> = new Map(),
): Map<string, Rect> {
  if (node.kind === 'leaf') {
    out.set(node.id, bounds);
    return out;
  }
  const r = clampRatio(node.ratio);
  if (node.direction === 'horizontal') {
    const w1 = bounds.w * r;
    computeLeafRects(node.first, { x: bounds.x, y: bounds.y, w: w1, h: bounds.h }, out);
    computeLeafRects(
      node.second,
      { x: bounds.x + w1, y: bounds.y, w: bounds.w - w1, h: bounds.h },
      out,
    );
  } else {
    const h1 = bounds.h * r;
    computeLeafRects(node.first, { x: bounds.x, y: bounds.y, w: bounds.w, h: h1 }, out);
    computeLeafRects(
      node.second,
      { x: bounds.x, y: bounds.y + h1, w: bounds.w, h: bounds.h - h1 },
      out,
    );
  }
  return out;
}

function mapLeaves(node: LayoutNode, fn: (leaf: LeafNode) => LeafNode): LayoutNode {
  if (node.kind === 'leaf') {
    return fn(node);
  }
  const nextFirst = mapLeaves(node.first, fn);
  const nextSecond = mapLeaves(node.second, fn);
  if (nextFirst === node.first && nextSecond === node.second) {
    return node;
  }
  return { ...node, first: nextFirst, second: nextSecond };
}

function replaceLeaf(node: LayoutNode, paneId: string, replacement: LayoutNode): LayoutNode {
  if (node.kind === 'leaf') {
    return node.id === paneId ? replacement : node;
  }
  const nextFirst = replaceLeaf(node.first, paneId, replacement);
  const nextSecond = replaceLeaf(node.second, paneId, replacement);
  if (nextFirst === node.first && nextSecond === node.second) {
    return node;
  }
  return { ...node, first: nextFirst, second: nextSecond };
}

function updateSplit(node: LayoutNode, splitId: string, ratio: number): LayoutNode {
  if (node.kind === 'leaf') {
    return node;
  }
  if (node.id === splitId) {
    const clamped = clampRatio(ratio);
    return clamped === node.ratio ? node : { ...node, ratio: clamped };
  }
  const nextFirst = updateSplit(node.first, splitId, ratio);
  const nextSecond = updateSplit(node.second, splitId, ratio);
  if (nextFirst === node.first && nextSecond === node.second) {
    return node;
  }
  return { ...node, first: nextFirst, second: nextSecond };
}

interface RemoveLeafResult {
  node: LayoutNode | null;
  removed: boolean;
  promotedSibling: LayoutNode | null;
}

function removeLeafNode(node: LayoutNode, paneId: string): RemoveLeafResult {
  if (node.kind === 'leaf') {
    if (node.id === paneId) {
      return { node: null, removed: true, promotedSibling: null };
    }
    return { node, removed: false, promotedSibling: null };
  }

  const left = removeLeafNode(node.first, paneId);
  if (left.removed) {
    if (left.node === null) {
      return { node: node.second, removed: true, promotedSibling: node.second };
    }
    return {
      node: { ...node, first: left.node },
      removed: true,
      promotedSibling: left.promotedSibling,
    };
  }

  const right = removeLeafNode(node.second, paneId);
  if (right.removed) {
    if (right.node === null) {
      return { node: node.first, removed: true, promotedSibling: node.first };
    }
    return {
      node: { ...node, second: right.node },
      removed: true,
      promotedSibling: right.promotedSibling,
    };
  }

  return { node, removed: false, promotedSibling: null };
}

export function setActivePane(state: LayoutState, paneId: string): LayoutState {
  if (!findLeaf(state.root, paneId)) {
    return state;
  }
  const nextZoom =
    state.zoomedPaneId && state.zoomedPaneId !== paneId ? null : state.zoomedPaneId;
  if (state.activePaneId === paneId && state.zoomedPaneId === nextZoom) {
    return state;
  }
  return {
    ...state,
    activePaneId: paneId,
    zoomedPaneId: nextZoom,
  };
}

export interface SplitOptions {
  threadId?: string;
  tab?: PaneTab;
  place?: 'first' | 'second';
  ratio?: number;
}

export function splitPane(
  state: LayoutState,
  paneId: string,
  direction: SplitDirection,
  options: SplitOptions = {},
): LayoutState {
  const target = findLeaf(state.root, paneId);
  if (!target) {
    return state;
  }

  const initialTab = options.tab ?? (options.threadId ? threadTab(options.threadId) : null);
  const initialTabId = initialTab ? initialTab.id : null;

  const newLeaf: LeafNode = {
    kind: 'leaf',
    id: `p${state.nextId}`,
    tabs: initialTabId ? [initialTabId] : [],
    activeTabId: initialTabId,
  };

  const splitNode: SplitNode = {
    kind: 'split',
    id: `s${state.nextId + 1}`,
    direction,
    ratio: clampRatio(options.ratio ?? DEFAULT_SPLIT_RATIO),
    first: options.place === 'first' ? newLeaf : target,
    second: options.place === 'first' ? target : newLeaf,
  };

  const nextTabsById = initialTab ? registerTab(state.tabsById, initialTab) : (state.tabsById ?? {});

  return {
    root: replaceLeaf(state.root, paneId, splitNode),
    activePaneId: newLeaf.id,
    zoomedPaneId: null,
    nextId: state.nextId + 2,
    tabsById: nextTabsById,
  };
}

export function setSplitRatio(state: LayoutState, splitId: string, ratio: number): LayoutState {
  const nextRoot = updateSplit(state.root, splitId, ratio);
  if (nextRoot === state.root) {
    return state;
  }
  return { ...state, root: nextRoot };
}

export function openTabInPane(state: LayoutState, paneId: string, tab: PaneTab): LayoutState {
  const target = findLeaf(state.root, paneId);
  if (!target) {
    return state;
  }

  const tabId = tab.id;
  const nextRoot = mapLeaves(state.root, (leaf) => {
    if (leaf.id !== paneId) {
      return leaf;
    }
    const tabs = leaf.tabs.includes(tabId) ? leaf.tabs : [...leaf.tabs, tabId];
    if (tabs === leaf.tabs && leaf.activeTabId === tabId) {
      return leaf;
    }
    return { ...leaf, tabs, activeTabId: tabId };
  });

  const nextZoom =
    state.zoomedPaneId && state.zoomedPaneId !== paneId ? null : state.zoomedPaneId;

  return {
    ...state,
    root: nextRoot,
    activePaneId: paneId,
    zoomedPaneId: nextZoom,
    tabsById: registerTab(state.tabsById, tab),
  };
}

/**
 * Opens `tab` in `paneId` without stealing focus (`activePaneId` and `leaf.activeTabId`
 * stay unchanged unless the leaf was empty). For per-thread `swarm` tabs, inserts directly
 * after the owning thread tab when present in the same pane. Always updates `tabsById`
 * even when the tab ID is already present so live labels stay fresh.
 */
export function openTabInPaneBackground(
  state: LayoutState,
  paneId: string,
  tab: PaneTab,
): LayoutState {
  const target = findLeaf(state.root, paneId);
  if (!target) {
    return state;
  }

  const tabId = tab.id;
  const nextRoot = mapLeaves(state.root, (leaf) => {
    if (leaf.id !== paneId) {
      return leaf;
    }
    const nextActiveTabId = leaf.activeTabId ?? tabId;
    if (leaf.tabs.includes(tabId)) {
      if (nextActiveTabId === leaf.activeTabId) {
        return leaf;
      }
      return { ...leaf, activeTabId: nextActiveTabId };
    }
    let tabs: string[];
    const anchorThreadId =
      tab.kind === 'swarm' && tab.rootThreadId
        ? tab.rootThreadId
        : tab.kind === 'subagent' && tab.parentThreadId
          ? tab.parentThreadId
          : '';
    if (anchorThreadId) {
      const hostIdx = leaf.tabs.indexOf(anchorThreadId);
      if (hostIdx >= 0) {
        tabs = [...leaf.tabs.slice(0, hostIdx + 1), tabId, ...leaf.tabs.slice(hostIdx + 1)];
      } else {
        tabs = [...leaf.tabs, tabId];
      }
    } else {
      tabs = [...leaf.tabs, tabId];
    }
    return { ...leaf, tabs, activeTabId: nextActiveTabId };
  });

  return {
    ...state,
    root: nextRoot,
    tabsById: registerTab(state.tabsById, tab),
  };
}

/**
 * Focuses the pane/tab if `tab.id` is already open anywhere in the tree;
 * otherwise opens it as a tab in the currently active pane.
 */
export function focusOrOpenTab(state: LayoutState, tab: PaneTab): LayoutState {
  const existing = findPaneContainingTab(state.root, tab.id);
  if (existing) {
    return openTabInPane(state, existing.id, tab);
  }
  return openTabInPane(state, state.activePaneId, tab);
}

/**
 * Opens a `files` tab on the right side of `sourcePaneId`:
 * - If an adjacent right-side pane already holds a `files` tab in the current Screen,
 *   adds (or updates an existing matching `filePath`) as a subtab in that right-side pane
 *   so multiple file links tab cleanly on the right without infinitely subdividing.
 * - Otherwise splits `sourcePaneId` horizontally and opens the file in the new right-hand pane.
 */
export function openFileInRightPane(
  state: LayoutState,
  sourcePaneId: string,
  tab: FilesPaneTab,
): LayoutState {
  const sourceLeaf = findLeaf(state.root, sourcePaneId) ?? getActivePane(state);
  if (!sourceLeaf) {
    return state;
  }

  const rects = computeLeafRects(state.root);
  const sourceRect = rects.get(sourceLeaf.id);
  if (sourceRect) {
    const sourceCy = sourceRect.y + sourceRect.h / 2;
    let bestPane: LeafNode | null = null;
    let bestGap = Number.POSITIVE_INFINITY;
    let bestPerp = Number.POSITIVE_INFINITY;

    for (const leaf of listLeaves(state.root)) {
      if (leaf.id === sourceLeaf.id) continue;
      const hasFiles = leaf.tabs.some((id) => resolveTab(state, id).kind === 'files');
      if (!hasFiles) continue;
      const rect = rects.get(leaf.id);
      if (!rect) continue;
      if (rect.x < sourceRect.x + sourceRect.w - EPS) continue;
      const overlap =
        Math.min(sourceRect.y + sourceRect.h, rect.y + rect.h) -
        Math.max(sourceRect.y, rect.y);
      if (overlap <= EPS) continue;

      const gap = Math.max(0, rect.x - (sourceRect.x + sourceRect.w));
      const perp = Math.abs(rect.y + rect.h / 2 - sourceCy);
      if (
        !bestPane ||
        gap < bestGap - EPS ||
        (Math.abs(gap - bestGap) <= EPS && perp < bestPerp)
      ) {
        bestPane = leaf;
        bestGap = gap;
        bestPerp = perp;
      }
    }

    if (bestPane) {
      if (tab.filePath) {
        for (const existingId of bestPane.tabs) {
          const existing = resolveTab(state, existingId);
          if (existing.kind === 'files' && existing.filePath === tab.filePath) {
            return openTabInPane(state, bestPane.id, { ...tab, id: existing.id });
          }
        }
      }
      return openTabInPane(state, bestPane.id, tab);
    }
  }

  return splitPane(state, sourceLeaf.id, 'horizontal', { tab, place: 'second' });
}

export function openThreadInPane(
  state: LayoutState,
  paneId: string,
  threadId: string,
): LayoutState {
  return openTabInPane(state, paneId, threadTab(threadId));
}

/**
 * Focuses the pane/tab if `threadId` is already open anywhere in the tree;
 * otherwise opens it as a tab in the currently active pane.
 */
export function focusOrOpenThread(state: LayoutState, threadId: string): LayoutState {
  return focusOrOpenTab(state, threadTab(threadId));
}

export function activateTab(state: LayoutState, paneId: string, tabId: string): LayoutState {
  const target = findLeaf(state.root, paneId);
  if (!target || !target.tabs.includes(tabId)) {
    return state;
  }
  return openTabInPane(state, paneId, resolveTab(state, tabId));
}

export function cycleTab(state: LayoutState, paneId: string, delta: 1 | -1): LayoutState {
  const target = findLeaf(state.root, paneId);
  if (!target || target.tabs.length <= 1) {
    return state;
  }
  const currentIdx = target.activeTabId ? target.tabs.indexOf(target.activeTabId) : 0;
  const baseIdx = currentIdx >= 0 ? currentIdx : 0;
  const nextIdx = (baseIdx + delta + target.tabs.length) % target.tabs.length;
  return activateTab(state, paneId, target.tabs[nextIdx]);
}

export function closePane(state: LayoutState, paneId: string): LayoutState {
  if (!findLeaf(state.root, paneId)) {
    return state;
  }

  if (state.root.kind === 'leaf') {
    if (state.root.tabs.length === 0 && state.root.activeTabId === null && !state.zoomedPaneId) {
      return state;
    }
    const nextRoot: LeafNode = { ...state.root, tabs: [], activeTabId: null };
    return {
      ...state,
      root: nextRoot,
      activePaneId: state.root.id,
      zoomedPaneId: null,
      tabsById: gcTabsById(nextRoot, state.tabsById),
    };
  }

  const res = removeLeafNode(state.root, paneId);
  if (!res.removed || !res.node) {
    return state;
  }

  const remainingLeaves = listLeaves(res.node);
  let nextActive = state.activePaneId;
  if (nextActive === paneId || !findLeaf(res.node, nextActive)) {
    const promoted = res.promotedSibling ? listLeaves(res.promotedSibling)[0] : undefined;
    nextActive = promoted?.id ?? remainingLeaves[0].id;
  }

  let nextZoom = state.zoomedPaneId;
  if (nextZoom === paneId || remainingLeaves.length <= 1 || (nextZoom && !findLeaf(res.node, nextZoom))) {
    nextZoom = null;
  }

  return {
    ...state,
    root: res.node,
    activePaneId: nextActive,
    zoomedPaneId: nextZoom,
    tabsById: gcTabsById(res.node, state.tabsById),
  };
}

export function closeTab(state: LayoutState, paneId: string, tabId: string): LayoutState {
  const target = findLeaf(state.root, paneId);
  if (!target || !target.tabs.includes(tabId)) {
    return state;
  }

  const idx = target.tabs.indexOf(tabId);
  const nextTabs = target.tabs.filter((id) => id !== tabId);

  if (nextTabs.length === 0) {
    if (state.root.kind === 'leaf') {
      const nextRoot: LeafNode = { ...target, tabs: [], activeTabId: null };
      return {
        ...state,
        root: nextRoot,
        zoomedPaneId: null,
        tabsById: gcTabsById(nextRoot, state.tabsById),
      };
    }
    return closePane(state, paneId);
  }

  const nextActiveTab =
    target.activeTabId === tabId
      ? nextTabs[Math.min(idx, nextTabs.length - 1)]
      : target.activeTabId;

  const nextRoot = mapLeaves(state.root, (leaf) =>
    leaf.id === paneId ? { ...leaf, tabs: nextTabs, activeTabId: nextActiveTab } : leaf,
  );

  return { ...state, root: nextRoot, tabsById: gcTabsById(nextRoot, state.tabsById) };
}

/**
 * Swaps tab stacks between two leaf panes while preserving split tree geometry.
 * Unzooms if zoom is active so both swapped panes are visible, and follows active focus.
 */
export function swapPanes(
  state: LayoutState,
  paneAId: string,
  paneBId: string,
): LayoutState {
  if (paneAId === paneBId) {
    return state;
  }
  const leafA = findLeaf(state.root, paneAId);
  const leafB = findLeaf(state.root, paneBId);
  if (!leafA || !leafB) {
    return state;
  }

  const nextRoot = mapLeaves(state.root, (leaf) => {
    if (leaf.id === paneAId) {
      return { ...leaf, tabs: [...leafB.tabs], activeTabId: leafB.activeTabId };
    }
    if (leaf.id === paneBId) {
      return { ...leaf, tabs: [...leafA.tabs], activeTabId: leafA.activeTabId };
    }
    return leaf;
  });

  let nextActive = state.activePaneId;
  if (state.activePaneId === paneAId) {
    nextActive = paneBId;
  } else if (state.activePaneId === paneBId) {
    nextActive = paneAId;
  }

  return {
    ...state,
    root: nextRoot,
    activePaneId: nextActive,
    zoomedPaneId: null,
  };
}

export function swapActiveWithNext(state: LayoutState): LayoutState {
  const leaves = listLeaves(state.root);
  if (leaves.length < 2) {
    return state;
  }
  const idx = leaves.findIndex((leaf) => leaf.id === state.activePaneId);
  if (idx < 0) {
    return state;
  }
  const nextLeaf = leaves[(idx + 1) % leaves.length];
  return swapPanes(state, state.activePaneId, nextLeaf.id);
}

export function toggleZoom(
  state: LayoutState,
  paneId: string = state.activePaneId,
): LayoutState {
  if (!findLeaf(state.root, paneId)) {
    return state;
  }
  if (state.zoomedPaneId === paneId) {
    return { ...state, zoomedPaneId: null };
  }
  if (listLeaves(state.root).length <= 1) {
    return state.zoomedPaneId === null ? state : { ...state, zoomedPaneId: null };
  }
  return {
    ...state,
    activePaneId: paneId,
    zoomedPaneId: paneId,
  };
}

export function focusDirection(state: LayoutState, direction: FocusDirection): LayoutState {
  const rects = computeLeafRects(state.root);
  const current = rects.get(state.activePaneId);
  if (!current) {
    return state;
  }

  const curCx = current.x + current.w / 2;
  const curCy = current.y + current.h / 2;

  interface Candidate {
    id: string;
    hasOverlap: boolean;
    primaryGap: number;
    perpDist: number;
  }

  const candidates: Candidate[] = [];

  for (const [id, rect] of rects.entries()) {
    if (id === state.activePaneId) continue;

    let valid = false;
    let primaryGap = 0;
    let overlap = 0;
    let perpDist = 0;

    const candCx = rect.x + rect.w / 2;
    const candCy = rect.y + rect.h / 2;

    switch (direction) {
      case 'right':
        valid = rect.x >= current.x + current.w - EPS;
        primaryGap = Math.max(0, rect.x - (current.x + current.w));
        overlap = Math.max(
          0,
          Math.min(current.y + current.h, rect.y + rect.h) - Math.max(current.y, rect.y),
        );
        perpDist = Math.abs(candCy - curCy);
        break;
      case 'left':
        valid = rect.x + rect.w <= current.x + EPS;
        primaryGap = Math.max(0, current.x - (rect.x + rect.w));
        overlap = Math.max(
          0,
          Math.min(current.y + current.h, rect.y + rect.h) - Math.max(current.y, rect.y),
        );
        perpDist = Math.abs(candCy - curCy);
        break;
      case 'down':
        valid = rect.y >= current.y + current.h - EPS;
        primaryGap = Math.max(0, rect.y - (current.y + current.h));
        overlap = Math.max(
          0,
          Math.min(current.x + current.w, rect.x + rect.w) - Math.max(current.x, rect.x),
        );
        perpDist = Math.abs(candCx - curCx);
        break;
      case 'up':
        valid = rect.y + rect.h <= current.y + EPS;
        primaryGap = Math.max(0, current.y - (rect.y + rect.h));
        overlap = Math.max(
          0,
          Math.min(current.x + current.w, rect.x + rect.w) - Math.max(current.x, rect.x),
        );
        perpDist = Math.abs(candCx - curCx);
        break;
    }

    if (valid) {
      candidates.push({
        id,
        hasOverlap: overlap > EPS,
        primaryGap,
        perpDist,
      });
    }
  }

  if (candidates.length === 0) {
    return state;
  }

  candidates.sort((a, b) => {
    if (a.hasOverlap !== b.hasOverlap) {
      return a.hasOverlap ? -1 : 1;
    }
    if (Math.abs(a.primaryGap - b.primaryGap) > EPS) {
      return a.primaryGap - b.primaryGap;
    }
    return a.perpDist - b.perpDist;
  });

  return setActivePane(state, candidates[0].id);
}

export function dropThreadOnPane(
  state: LayoutState,
  targetPaneId: string,
  threadId: string,
  zone: DropZone,
): LayoutState {
  switch (zone) {
    case 'center':
      return openThreadInPane(state, targetPaneId, threadId);
    case 'left':
      return splitPane(state, targetPaneId, 'horizontal', { threadId, place: 'first' });
    case 'right':
      return splitPane(state, targetPaneId, 'horizontal', { threadId, place: 'second' });
    case 'top':
      return splitPane(state, targetPaneId, 'vertical', { threadId, place: 'first' });
    case 'bottom':
      return splitPane(state, targetPaneId, 'vertical', { threadId, place: 'second' });
  }
}

/**
 * Removes all tabs whose resolved `PaneTab` matches `predicate`, collapsing any non-root leaves
 * that become empty so no orphan/empty split panes remain.
 */
export function pruneTabsMatching(
  state: LayoutState,
  predicate: (tab: PaneTab) => boolean,
): LayoutState {
  let next = state;
  const leaves = listLeaves(next.root);
  for (const leaf of leaves) {
    for (const tabId of [...leaf.tabs]) {
      if (predicate(resolveTab(next, tabId))) {
        next = closeTab(next, leaf.id, tabId);
      }
    }
  }
  return next;
}

export function pruneTab(state: LayoutState, tabId: string): LayoutState {
  return pruneTabsMatching(state, (tab) => tab.id === tabId);
}

/**
 * Removes all `thread` tabs referencing `threadId` across the tree, plus any associated
 * per-thread `swarm:${threadId}` tab, ignoring other inspectable (`ledger`, `worker-diff`)
 * tabs, and collapsing any non-root leaves that become empty.
 */
export function pruneThread(state: LayoutState, threadId: string): LayoutState {
  if (!threadId) {
    return state;
  }
  const associatedSwarmId = swarmTabId(threadId);
  return pruneTabsMatching(
    state,
    (tab) =>
      (tab.kind === 'thread' && tab.threadId === threadId) ||
      (tab.kind === 'swarm' && (tab.id === associatedSwarmId || tab.rootThreadId === threadId)) ||
      (tab.kind === 'subagent' && tab.parentThreadId === threadId),
  );
}

const MAX_LAYOUT_DEPTH = 16;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function normalizePathPrefix(path: string): string {
  const trimmed = path.trim();
  if (trimmed.length <= 1) return trimmed;
  return trimmed.replace(/[\\/]+$/, '');
}

function isRepoPathInWorkspaceRoots(
  repoPath: string,
  validWorkspaceRoots: ReadonlySet<string>,
): boolean {
  const normRepo = normalizePathPrefix(repoPath);
  if (!normRepo) return false;
  for (const root of validWorkspaceRoots) {
    const normRoot = normalizePathPrefix(root);
    if (!normRoot) continue;
    if (
      normRepo === normRoot ||
      normRepo.startsWith(`${normRoot}/`) ||
      normRepo.startsWith(`${normRoot}\\`)
    ) {
      return true;
    }
  }
  return false;
}

function parseNumericSuffix(id: string): number {
  const match = /(\d+)$/.exec(id);
  if (!match) return 0;
  const parsed = Number.parseInt(match[1], 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

function sanitizeTabsById(raw: unknown): Record<string, PaneTab> {
  if (!isRecord(raw)) {
    return {};
  }
  const out: Record<string, PaneTab> = {};
  for (const [key, value] of Object.entries(raw)) {
    if (!key || !isRecord(value)) continue;
    if (value.kind === 'ledger') {
      if (
        typeof value.repoPath === 'string' &&
        value.repoPath.trim().length > 0 &&
        typeof value.agent === 'string' &&
        value.agent.trim().length > 0 &&
        typeof value.itemId === 'number' &&
        Number.isInteger(value.itemId) &&
        value.itemId > 0
      ) {
        const tab: LedgerPaneTab = {
          kind: 'ledger',
          id: key,
          repoPath: value.repoPath,
          agent: value.agent,
          itemId: value.itemId,
        };
        if (typeof value.label === 'string' && value.label.length > 0) {
          tab.label = value.label;
        }
        out[key] = tab;
      }
    } else if (value.kind === 'worker-diff') {
      if (
        typeof value.repoPath === 'string' &&
        value.repoPath.trim().length > 0 &&
        typeof value.workerId === 'string' &&
        value.workerId.trim().length > 0
      ) {
        const tab: WorkerDiffPaneTab = {
          kind: 'worker-diff',
          id: key,
          repoPath: value.repoPath,
          workerId: value.workerId,
        };
        if (typeof value.label === 'string' && value.label.length > 0) {
          tab.label = value.label;
        }
        out[key] = tab;
      }
    } else if (value.kind === 'settings') {
      // Legacy persisted Settings pane tabs are migrated out now that Settings lives in its own native window.
      continue;
    } else if (value.kind === 'files') {
      const tab: FilesPaneTab = {
        kind: 'files',
        id: key,
        rootPath: typeof value.rootPath === 'string' ? value.rootPath : '',
        label: typeof value.label === 'string' && value.label.length > 0 ? value.label : 'Files',
      };
      if (typeof value.filePath === 'string' && value.filePath.length > 0) {
        tab.filePath = value.filePath;
      }
      if (
        typeof value.lineStart === 'number' &&
        Number.isInteger(value.lineStart) &&
        value.lineStart > 0
      ) {
        tab.lineStart = value.lineStart;
      }
      if (
        typeof value.lineEnd === 'number' &&
        Number.isInteger(value.lineEnd) &&
        value.lineEnd > 0 &&
        (!tab.lineStart || value.lineEnd >= tab.lineStart)
      ) {
        tab.lineEnd = value.lineEnd;
      }
      out[key] = tab;
    } else if (value.kind === 'swarm') {
      const tab: SwarmPaneTab = {
        kind: 'swarm',
        id: key,
        label: typeof value.label === 'string' && value.label.length > 0 ? value.label : 'Swarm',
      };
      if (typeof value.rootThreadId === 'string' && value.rootThreadId.length > 0) {
        tab.rootThreadId = value.rootThreadId;
      }
      out[key] = tab;
    } else if (value.kind === 'subagent') {
      if (
        typeof value.parentThreadId === 'string' &&
        value.parentThreadId.length > 0 &&
        typeof value.subagentId === 'string' &&
        value.subagentId.length > 0
      ) {
        const tab: SubagentPaneTab = {
          kind: 'subagent',
          id: key,
          parentThreadId: value.parentThreadId,
          subagentId: value.subagentId,
          label: typeof value.label === 'string' && value.label.length > 0 ? value.label : 'Subagent',
        };
        out[key] = tab;
      }
    } else if (value.kind === 'browser') {
      if (typeof value.tabId === 'string' && value.tabId.trim().length > 0) {
        const tab: BrowserPaneTab = {
          kind: 'browser',
          id: key,
          tabId: value.tabId.trim(),
        };
        if (typeof value.label === 'string' && value.label.length > 0) {
          tab.label = value.label;
        }
        out[key] = tab;
      }
    }
  }
  return out;
}

interface SanitizeNodeContext {
  seenNodeIds: Set<string>;
  seenThreadIds: Set<string>;
  tabsById: Record<string, PaneTab>;
  validThreadIds: ReadonlySet<string>;
  validWorkspaceRoots?: ReadonlySet<string>;
  maxSuffix: number;
}

function isValidPersistedTab(
  tabId: string,
  ctx: SanitizeNodeContext,
): boolean {
  if (!tabId) return false;
  const meta = ctx.tabsById[tabId];
  if (meta) {
    if (meta.kind === 'files' || meta.kind === 'browser') {
      return true;
    }
    if (meta.kind === 'swarm') {
      if (meta.rootThreadId) {
        return ctx.validThreadIds.has(meta.rootThreadId);
      }
      return true;
    }
    if (meta.kind === 'subagent') {
      return ctx.validThreadIds.has(meta.parentThreadId);
    }
    if (meta.kind === 'ledger' || meta.kind === 'worker-diff') {
      if (ctx.validWorkspaceRoots && ctx.validWorkspaceRoots.size > 0) {
        return isRepoPathInWorkspaceRoots(meta.repoPath, ctx.validWorkspaceRoots);
      }
      return true;
    }
  }
  if (!ctx.validThreadIds.has(tabId)) {
    return false;
  }
  if (ctx.seenThreadIds.has(tabId)) {
    return false;
  }
  ctx.seenThreadIds.add(tabId);
  return true;
}

function sanitizeNode(raw: unknown, depth: number, ctx: SanitizeNodeContext): LayoutNode | null {
  if (depth > MAX_LAYOUT_DEPTH || !isRecord(raw)) {
    return null;
  }
  const kind = raw.kind;
  const id = typeof raw.id === 'string' ? raw.id.trim() : '';
  if (!id || ctx.seenNodeIds.has(id)) {
    return null;
  }
  ctx.seenNodeIds.add(id);
  ctx.maxSuffix = Math.max(ctx.maxSuffix, parseNumericSuffix(id));

  if (kind === 'leaf') {
    const rawTabs = Array.isArray(raw.tabs) ? raw.tabs : [];
    const tabs: string[] = [];
    const seenInLeaf = new Set<string>();
    for (const item of rawTabs) {
      if (typeof item !== 'string' || !item || seenInLeaf.has(item)) continue;
      if (!isValidPersistedTab(item, ctx)) continue;
      seenInLeaf.add(item);
      tabs.push(item);
    }
    const rawActive = typeof raw.activeTabId === 'string' ? raw.activeTabId : null;
    const activeTabId =
      rawActive && tabs.includes(rawActive) ? rawActive : (tabs[0] ?? null);
    return {
      kind: 'leaf',
      id,
      tabs,
      activeTabId,
    };
  }

  if (kind === 'split') {
    const direction = raw.direction;
    if (direction !== 'horizontal' && direction !== 'vertical') {
      return null;
    }
    const first = sanitizeNode(raw.first, depth + 1, ctx);
    const second = sanitizeNode(raw.second, depth + 1, ctx);
    if (!first && !second) {
      return null;
    }
    if (!first) return second;
    if (!second) return first;
    const ratio = clampRatio(typeof raw.ratio === 'number' ? raw.ratio : DEFAULT_SPLIT_RATIO);
    return {
      kind: 'split',
      id,
      direction,
      ratio,
      first,
      second,
    };
  }

  return null;
}

function collapseEmptyNonRootLeaves(node: LayoutNode): LayoutNode | null {
  if (node.kind === 'leaf') {
    return node.tabs.length > 0 ? node : null;
  }
  const first = collapseEmptyNonRootLeaves(node.first);
  const second = collapseEmptyNonRootLeaves(node.second);
  if (!first && !second) {
    return null;
  }
  if (!first) return second;
  if (!second) return first;
  if (first === node.first && second === node.second) {
    return node;
  }
  return { ...node, first, second };
}

/**
 * Parses and validates a persisted layout JSON blob against current threads and workspaces.
 * Returns `null` when `rawJson` is empty, corrupt, or contains no valid layout tree.
 * Stale thread tabs and inspectable tabs outside current workspace roots are pruned, and
 * non-root splits whose leaves become empty are collapsed cleanly.
 */
export function sanitizeLayout(
  rawJson: string | null | undefined,
  validThreadIds: ReadonlySet<string>,
  validWorkspaceRoots?: ReadonlySet<string>,
): LayoutState | null {
  if (typeof rawJson !== 'string' || rawJson.trim().length === 0) {
    return null;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(rawJson);
  } catch {
    return null;
  }
  if (!isRecord(parsed) || !('root' in parsed)) {
    return null;
  }

  const tabsById = sanitizeTabsById(parsed.tabsById);
  const ctx: SanitizeNodeContext = {
    seenNodeIds: new Set<string>(),
    seenThreadIds: new Set<string>(),
    tabsById,
    validThreadIds,
    validWorkspaceRoots,
    maxSuffix: 1,
  };

  const rawRoot = sanitizeNode(parsed.root, 0, ctx);
  if (!rawRoot) {
    return null;
  }

  // Collapse empty split branches; if the entire tree had no surviving tabs, keep a single
  // clean root leaf (preserving single-pane empty layouts without broken empty splits).
  let root: LayoutNode;
  if (rawRoot.kind === 'split') {
    const collapsed = collapseEmptyNonRootLeaves(rawRoot);
    if (collapsed) {
      root = collapsed;
    } else {
      const firstLeaf = listLeaves(rawRoot)[0];
      root = { kind: 'leaf', id: firstLeaf?.id || 'p1', tabs: [], activeTabId: null };
    }
  } else {
    root = rawRoot;
  }

  const leaves = listLeaves(root);
  if (leaves.length === 0) {
    return null;
  }

  const rawActivePaneId = typeof parsed.activePaneId === 'string' ? parsed.activePaneId : '';
  const activePaneId = findLeaf(root, rawActivePaneId) ? rawActivePaneId : leaves[0].id;

  const rawZoomedPaneId = typeof parsed.zoomedPaneId === 'string' ? parsed.zoomedPaneId : null;
  const zoomedPaneId =
    rawZoomedPaneId && leaves.length > 1 && findLeaf(root, rawZoomedPaneId)
      ? rawZoomedPaneId
      : null;

  const rawNextId =
    typeof parsed.nextId === 'number' && Number.isInteger(parsed.nextId) ? parsed.nextId : 2;
  const nextId = Math.max(2, rawNextId, ctx.maxSuffix + 1);

  return {
    root,
    activePaneId,
    zoomedPaneId,
    nextId,
    tabsById: gcTabsById(root, tabsById),
  };
}

export function hydrateLayout(
  rawJson: string | null | undefined,
  validThreadIds: ReadonlySet<string>,
  validWorkspaceRoots?: ReadonlySet<string>,
): { layout: LayoutState; restored: boolean } {
  const sanitized = sanitizeLayout(rawJson, validThreadIds, validWorkspaceRoots);
  if (sanitized) {
    return { layout: sanitized, restored: true };
  }
  return { layout: createInitialLayout(), restored: false };
}

export function serializeLayout(state: LayoutState): string {
  return JSON.stringify({
    root: state.root,
    activePaneId: state.activePaneId,
    zoomedPaneId: state.zoomedPaneId,
    nextId: state.nextId,
    tabsById: state.tabsById ?? {},
  });
}
