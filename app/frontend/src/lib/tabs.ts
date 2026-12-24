import {
  closePane,
  closeTab,
  createInitialLayout,
  getActivePane,
  hydrateLayout,
  listLeaves,
  serializeLayout,
  type LayoutState,
} from './layout';

/**
 * Top-level Screen strip state.
 *
 * Terminology:
 * - **Screen** (`ScreenTab` / `WorkspaceTab`) = a top-level item in the window's top bar.
 *   Each Screen owns an independent split-pane `LayoutState`.
 * - **Pane** (`LeafNode`) = a split pane inside a Screen, anchored to its TUI thread tab
 *   plus any child **Subtabs** (`files`, `browser`, `swarm`, `subagent`, `ledger`, `worker-diff`).
 */
export interface WorkspaceTab {
  id: string;
  title?: string;
  layout: LayoutState;
}

export type ScreenTab = WorkspaceTab;

export interface TabStripState {
  version: 2;
  tabs: WorkspaceTab[];
  activeTabId: string;
  nextTabId: number;
}

export type ScreenStripState = TabStripState;

export function createInitialTabStrip(initialLayout?: LayoutState): TabStripState {
  const layout = initialLayout ?? createInitialLayout();
  return {
    version: 2,
    tabs: [{ id: 'tab-1', layout }],
    activeTabId: 'tab-1',
    nextTabId: 2,
  };
}

export function getActiveWorkspaceTab(state: TabStripState): WorkspaceTab {
  return state.tabs.find((t) => t.id === state.activeTabId) ?? state.tabs[0];
}

export function addWorkspaceTab(state: TabStripState, initialLayout?: LayoutState): TabStripState {
  const id = `tab-${state.nextTabId}`;
  const tab: WorkspaceTab = {
    id,
    layout: initialLayout ?? createInitialLayout(),
  };
  return {
    ...state,
    tabs: [...state.tabs, tab],
    activeTabId: id,
    nextTabId: state.nextTabId + 1,
  };
}

export function selectWorkspaceTab(state: TabStripState, tabId: string): TabStripState {
  if (state.activeTabId === tabId || !state.tabs.some((t) => t.id === tabId)) {
    return state;
  }
  return { ...state, activeTabId: tabId };
}

export function cycleWorkspaceTab(state: TabStripState, delta: 1 | -1): TabStripState {
  if (state.tabs.length <= 1) return state;
  const idx = state.tabs.findIndex((t) => t.id === state.activeTabId);
  const cur = idx >= 0 ? idx : 0;
  const next = (cur + delta + state.tabs.length) % state.tabs.length;
  return { ...state, activeTabId: state.tabs[next].id };
}

export function closeWorkspaceTab(state: TabStripState, tabId: string): TabStripState {
  if (state.tabs.length <= 1) {
    // Closing the last tab resets it to a fresh empty launcher tab.
    return {
      ...state,
      tabs: [{ id: state.tabs[0].id, layout: createInitialLayout() }],
      activeTabId: state.tabs[0].id,
    };
  }
  const idx = state.tabs.findIndex((t) => t.id === tabId);
  if (idx < 0) return state;
  const nextTabs = state.tabs.filter((t) => t.id !== tabId);
  const nextActive =
    state.activeTabId === tabId
      ? nextTabs[Math.min(idx, nextTabs.length - 1)].id
      : state.activeTabId;
  return {
    ...state,
    tabs: nextTabs,
    activeTabId: nextActive,
  };
}

export function updateActiveTabLayout(
  state: TabStripState,
  updater: (layout: LayoutState) => LayoutState,
): TabStripState {
  const active = getActiveWorkspaceTab(state);
  const nextLayout = updater(active.layout);
  if (nextLayout === active.layout) {
    return state;
  }
  return {
    ...state,
    tabs: state.tabs.map((t) => (t.id === active.id ? { ...t, layout: nextLayout } : t)),
  };
}

export function updateAllTabLayouts(
  state: TabStripState,
  updater: (layout: LayoutState) => LayoutState,
): TabStripState {
  let changed = false;
  const nextTabs = state.tabs.map((t) => {
    const nextLayout = updater(t.layout);
    if (nextLayout !== t.layout) {
      changed = true;
      return { ...t, layout: nextLayout };
    }
    return t;
  });
  return changed ? { ...state, tabs: nextTabs } : state;
}

/**
 * Handles Cmd/Ctrl+W: closes the active subtab/tab inside the current Pane,
 * or closes the Pane if split, or closes the Screen itself when empty.
 */
export function closeActiveInTabStrip(state: TabStripState): TabStripState {
  const active = getActiveWorkspaceTab(state);
  const pane = getActivePane(active.layout);
  const panes = listLeaves(active.layout.root).length;

  if (pane.activeTabId) {
    return updateActiveTabLayout(state, (l) => closeTab(l, pane.id, pane.activeTabId!));
  }
  if (panes > 1) {
    return updateActiveTabLayout(state, (l) => closePane(l, pane.id));
  }
  if (state.tabs.length > 1) {
    return closeWorkspaceTab(state, active.id);
  }
  return state;
}

/**
 * Finds which top-level tab currently holds threadId, if any.
 */
export function findTabWithThread(state: TabStripState, threadId: string): WorkspaceTab | null {
  for (const tab of state.tabs) {
    if (listLeaves(tab.layout.root).some((leaf) => leaf.tabs.includes(threadId))) {
      return tab;
    }
  }
  return null;
}

export function serializeTabStrip(state: TabStripState): string {
  return JSON.stringify({
    version: 2,
    activeTabId: state.activeTabId,
    nextTabId: state.nextTabId,
    tabs: state.tabs.map((t) => ({
      id: t.id,
      title: t.title,
      layout: JSON.parse(serializeLayout(t.layout)),
    })),
  });
}

export function deserializeTabStrip(
  raw: string,
  validThreadIds: ReadonlySet<string>,
  validWorkspaceRoots?: ReadonlySet<string>,
): TabStripState | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  try {
    const parsed = JSON.parse(trimmed) as Record<string, unknown>;
    if (!parsed || typeof parsed !== 'object') return null;

    if (parsed.version === 2 && Array.isArray(parsed.tabs) && parsed.tabs.length > 0) {
      const tabs: WorkspaceTab[] = [];
      let maxNum = 1;
      for (const entry of parsed.tabs) {
        if (!entry || typeof entry !== 'object') continue;
        const rec = entry as Record<string, unknown>;
        const id = typeof rec.id === 'string' && rec.id.trim() ? rec.id.trim() : `tab-${tabs.length + 1}`;
        const m = /^tab-(\d+)$/.exec(id);
        if (m) maxNum = Math.max(maxNum, Number(m[1]));
        const hydrated = hydrateLayout(
          JSON.stringify(rec.layout ?? {}),
          validThreadIds,
          validWorkspaceRoots,
        );
        const layout = hydrated.layout;
        const title = typeof rec.title === 'string' && rec.title.trim() ? rec.title.trim() : undefined;
        tabs.push({ id, title, layout });
      }
      if (tabs.length === 0) return null;
      const activeId =
        typeof parsed.activeTabId === 'string' && tabs.some((t) => t.id === parsed.activeTabId)
          ? parsed.activeTabId
          : tabs[0].id;
      const nextTabId =
        typeof parsed.nextTabId === 'number' && Number.isFinite(parsed.nextTabId)
          ? Math.max(maxNum + 1, Math.floor(parsed.nextTabId))
          : maxNum + 1;
      return { version: 2, tabs, activeTabId: activeId, nextTabId };
    }

    // Legacy v1 single LayoutState upgrade: wrap into Screen 1.
    const legacy = hydrateLayout(trimmed, validThreadIds, validWorkspaceRoots);
    if (legacy.restored) {
      return createInitialTabStrip(legacy.layout);
    }
    return null;
  } catch {
    return null;
  }
}

// Screen-oriented terminology aliases (backwards-compatible with WorkspaceTab/TabStrip names).
export const createInitialScreenStrip = createInitialTabStrip;
export const getActiveScreen = getActiveWorkspaceTab;
export const addScreen = addWorkspaceTab;
export const selectScreen = selectWorkspaceTab;
export const cycleScreen = cycleWorkspaceTab;
export const closeScreen = closeWorkspaceTab;
export const updateActiveScreenLayout = updateActiveTabLayout;
export const updateAllScreenLayouts = updateAllTabLayouts;
export const closeActiveInScreenStrip = closeActiveInTabStrip;
export const findScreenWithThread = findTabWithThread;
export const serializeScreenStrip = serializeTabStrip;
export const deserializeScreenStrip = deserializeTabStrip;
