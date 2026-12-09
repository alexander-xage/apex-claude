import { describe, expect, it } from 'vitest';
import { listLeaves, openThreadInPane, splitPane } from './layout';
import {
  addWorkspaceTab,
  closeActiveInTabStrip,
  createInitialTabStrip,
  cycleWorkspaceTab,
  deserializeTabStrip,
  getActiveWorkspaceTab,
  selectWorkspaceTab,
  serializeTabStrip,
  updateActiveTabLayout,
} from './tabs';

describe('per-tab pane layouts (TabStripState)', () => {
  it('isolates pane splits per tab (Tab 1 = 1 pane, Tab 2 = triple split, Tab 3 = 1 pane)', () => {
    let strip = createInitialTabStrip();
    strip = updateActiveTabLayout(strip, (l) => openThreadInPane(l, l.activePaneId, 't1'));

    // Tab 2: triple split
    strip = addWorkspaceTab(strip);
    const tab2Id = strip.activeTabId;
    strip = updateActiveTabLayout(strip, (l) => {
      let next = openThreadInPane(l, l.activePaneId, 't2');
      next = splitPane(next, next.activePaneId, 'horizontal', { threadId: 't3' });
      next = splitPane(next, next.activePaneId, 'vertical', { threadId: 't4' });
      return next;
    });

    // Tab 3: single pane
    strip = addWorkspaceTab(strip);
    const tab3Id = strip.activeTabId;

    expect(strip.tabs).toHaveLength(3);
    expect(listLeaves(strip.tabs[0].layout.root)).toHaveLength(1);
    expect(listLeaves(strip.tabs[1].layout.root)).toHaveLength(3);
    expect(listLeaves(strip.tabs[2].layout.root)).toHaveLength(1);

    // Cycling tabs preserves each tab's layout
    strip = selectWorkspaceTab(strip, tab2Id);
    expect(listLeaves(getActiveWorkspaceTab(strip).layout.root)).toHaveLength(3);
    strip = cycleWorkspaceTab(strip, 1);
    expect(strip.activeTabId).toBe(tab3Id);
    expect(listLeaves(getActiveWorkspaceTab(strip).layout.root)).toHaveLength(1);

    // Serialize + deserialize roundtrip
    const json = serializeTabStrip(strip);
    const restored = deserializeTabStrip(json, new Set(['t1', 't2', 't3', 't4']));
    expect(restored).not.toBeNull();
    expect(restored!.tabs).toHaveLength(3);
    expect(listLeaves(restored!.tabs[0].layout.root)).toHaveLength(1);
    expect(listLeaves(restored!.tabs[1].layout.root)).toHaveLength(3);
    expect(listLeaves(restored!.tabs[2].layout.root)).toHaveLength(1);
  });

  it('closes empty tab on Cmd+W when multiple tabs exist', () => {
    let strip = createInitialTabStrip();
    strip = addWorkspaceTab(strip);
    expect(strip.tabs).toHaveLength(2);
    strip = closeActiveInTabStrip(strip);
    expect(strip.tabs).toHaveLength(1);
  });
});
