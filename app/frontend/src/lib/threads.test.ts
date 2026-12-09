import { describe, expect, it } from 'vitest';
import {
  createInitialLayout,
  getVisibleThreadIds,
  pruneThread,
  splitPane,
  toggleZoom,
} from './layout';
import {
  applyThreadRoster,
  applyThreadSnapshot,
  clearUnreadForVisible,
  createInitialThreadsState,
  removeThread,
  routeSessionEvent,
  upsertThreadInfo,
} from './threads';
import type { SessionEvent, SessionSnapshot, ThreadInfo, ThreadRoster } from './types';

function makeThreadInfo(
  threadId: string,
  overrides: Partial<ThreadInfo> = {},
): ThreadInfo {
  return {
    threadId,
    title: `Thread ${threadId}`,
    workspaceId: 'w1',
    harness: 'agy',
    cwd: '/repo',
    branch: 'main',
    state: 'idle',
    sessionId: `sess-${threadId}`,
    model: 'gemini-pro',
    error: '',
    createdAt: '2026-12-09T00:00:00Z',
    ...overrides,
  };
}

function makeSnapshot(
  threadId: string,
  overrides: Partial<SessionSnapshot> = {},
): SessionSnapshot {
  return {
    threadId,
    workspaceId: 'w1',
    title: `Thread ${threadId}`,
    sessionId: `sess-${threadId}`,
    state: 'idle',
    harness: 'agy',
    model: 'gemini-pro',
    branch: 'main',
    cwd: '/repo',
    permissionMode: 'ask',
    error: '',
    lastSeq: 0,
    truncated: false,
    pendingPermissions: [],
    events: [],
    ...overrides,
  };
}

function makeEvent(
  threadId: string,
  seq: number,
  kind: SessionEvent['kind'],
  extra: Partial<SessionEvent> = {},
): SessionEvent {
  return {
    threadId,
    seq,
    kind,
    timestamp: `2026-12-09T00:00:0${seq % 10}Z`,
    ...extra,
  };
}

describe('multi-thread store and event routing', () => {
  it('routes 4 concurrent streaming threads independently with per-thread seq', () => {
    let store = createInitialThreadsState();
    const roster: ThreadRoster = {
      version: 1,
      threads: [
        makeThreadInfo('t1', { harness: 'agy', workspaceId: 'w1' }),
        makeThreadInfo('t2', { harness: 'claude', workspaceId: 'w1' }),
        makeThreadInfo('t3', { harness: 'codex', workspaceId: 'w2' }),
        makeThreadInfo('t4', { harness: 'gemini', workspaceId: 'w2' }),
      ],
    };
    store = applyThreadRoster(store, roster).state;

    const visible = new Set(['t1', 't2', 't3', 't4']);
    for (const tid of ['t1', 't2', 't3', 't4']) {
      store = applyThreadSnapshot(store, makeSnapshot(tid, { lastSeq: 0 }), visible);
    }

    // Interleave events with identical per-thread seq numbers (1, 2) across all 4 threads
    store = routeSessionEvent(store, makeEvent('t1', 1, 'agent_chunk', { text: 'alpha-' }), visible);
    store = routeSessionEvent(store, makeEvent('t2', 1, 'agent_chunk', { text: 'beta-' }), visible);
    store = routeSessionEvent(store, makeEvent('t3', 1, 'tool_call', { toolCallId: 'c1', title: 'Run tests', status: 'in_progress' }), visible);
    store = routeSessionEvent(store, makeEvent('t4', 1, 'permission_request', {
      requestId: 'p4',
      title: 'Write file',
      options: [{ optionId: 'o1', name: 'Allow', kind: 'allow_once' }],
    }), visible);

    store = routeSessionEvent(store, makeEvent('t1', 2, 'agent_chunk', { text: 'done' }), visible);
    store = routeSessionEvent(store, makeEvent('t2', 2, 'agent_chunk', { text: 'done' }), visible);
    store = routeSessionEvent(store, makeEvent('t3', 2, 'tool_update', { toolCallId: 'c1', status: 'completed' }), visible);
    store = routeSessionEvent(store, makeEvent('t4', 2, 'agent_chunk', { text: 'waiting' }), visible);

    expect(store.byId.t1.session.blocks).toMatchObject([{ kind: 'assistant', text: 'alpha-done' }]);
    expect(store.byId.t2.session.blocks).toMatchObject([{ kind: 'assistant', text: 'beta-done' }]);
    expect(store.byId.t3.session.blocks).toMatchObject([{ kind: 'tool_call', status: 'completed' }]);
    expect(store.byId.t4.session.pendingPermissions).toHaveLength(1);
    expect(store.byId.t4.session.blocks).toMatchObject([{ kind: 'assistant', text: 'waiting' }]);

    // None of the 4 visible panes should have unread indicators
    for (const tid of ['t1', 't2', 't3', 't4']) {
      expect(store.byId[tid].unread).toBe(false);
    }
  });

  it('buffers pre-hydration events per thread and replays only seq > snapshot.lastSeq', () => {
    let store = createInitialThreadsState();
    const visible = new Set(['t1']);

    // Events arrive before snapshot resolves
    store = routeSessionEvent(store, makeEvent('t1', 2, 'agent_chunk', { text: 'old-dup' }), visible);
    store = routeSessionEvent(store, makeEvent('t1', 3, 'agent_chunk', { text: ' live-tail' }), visible);
    expect(store.byId.t1.hydrated).toBe(false);
    expect(store.byId.t1.bufferedEvents).toHaveLength(2);

    // Snapshot already includes seq <= 2
    store = applyThreadSnapshot(
      store,
      makeSnapshot('t1', {
        lastSeq: 2,
        events: [makeEvent('t1', 2, 'agent_chunk', { text: 'from-snap' })],
      }),
      visible,
    );

    expect(store.byId.t1.hydrated).toBe(true);
    expect(store.byId.t1.bufferedEvents).toHaveLength(0);
    expect(store.byId.t1.session.lastSeq).toBe(3);
    expect(store.byId.t1.session.blocks).toMatchObject([
      { kind: 'assistant', text: 'from-snap live-tail' },
    ]);
  });

  it('tracks unread relative to all visible panes (including unfocused side-by-side and zoom)', () => {
    let layout = createInitialLayout('t1');
    layout = splitPane(layout, 'p1', 'horizontal', { threadId: 't2' });
    const p2 = layout.activePaneId; // p2 is active, p1 is unfocused but visible

    let store = createInitialThreadsState();
    store = applyThreadRoster(store, {
      version: 1,
      threads: [makeThreadInfo('t1'), makeThreadInfo('t2'), makeThreadInfo('t3')],
    }).state;
    const initialVisible = getVisibleThreadIds(layout); // { t1, t2 }
    for (const tid of ['t1', 't2', 't3']) {
      store = applyThreadSnapshot(store, makeSnapshot(tid), initialVisible);
    }

    // Activity on t1 (unfocused pane, but visible!) -> NOT unread
    store = routeSessionEvent(store, makeEvent('t1', 1, 'agent_chunk', { text: 'hi' }), getVisibleThreadIds(layout));
    expect(store.byId.t1.unread).toBe(false);

    // Activity on t2 (active pane) -> NOT unread
    store = routeSessionEvent(store, makeEvent('t2', 1, 'agent_chunk', { text: 'yo' }), getVisibleThreadIds(layout));
    expect(store.byId.t2.unread).toBe(false);

    // Activity on t3 (not open in any pane) -> UNREAD
    store = routeSessionEvent(store, makeEvent('t3', 1, 'agent_chunk', { text: 'ping' }), getVisibleThreadIds(layout));
    expect(store.byId.t3.unread).toBe(true);

    // Routine state transition (idle) on hidden thread does not set unread; waiting-permission does
    store = clearUnreadForVisible(store, new Set(['t3']));
    expect(store.byId.t3.unread).toBe(false);
    store = routeSessionEvent(store, makeEvent('t3', 2, 'state', { state: 'idle' }), getVisibleThreadIds(layout));
    expect(store.byId.t3.unread).toBe(false);
    store = routeSessionEvent(
      store,
      makeEvent('t3', 3, 'state', { state: 'waiting-permission' }),
      getVisibleThreadIds(layout),
    );
    expect(store.byId.t3.unread).toBe(true);

    // Zoom p2 -> t1 is now hidden, so activity on t1 DOES mark unread
    layout = toggleZoom(layout, p2);
    expect(getVisibleThreadIds(layout)).toEqual(new Set(['t2']));
    store = routeSessionEvent(store, makeEvent('t1', 2, 'agent_chunk', { text: ' hidden' }), getVisibleThreadIds(layout));
    expect(store.byId.t1.unread).toBe(true);

    // Unzoom -> t1 becomes visible again, clearUnreadForVisible clears t1
    layout = toggleZoom(layout, p2);
    store = clearUnreadForVisible(store, getVisibleThreadIds(layout));
    expect(store.byId.t1.unread).toBe(false);
    expect(store.byId.t3.unread).toBe(true);
  });

  it('enforces monotonic roster version ordering and reports dropped threads for layout pruning', () => {
    let store = createInitialThreadsState();

    // Baseline version 0 from ListThreads is accepted
    let res = applyThreadRoster(store, { version: 0, threads: [] });
    store = res.state;
    expect(store.rosterVersion).toBe(0);

    // Duplicate version 0 is ignored
    res = applyThreadRoster(store, { version: 0, threads: [makeThreadInfo('t1')] });
    expect(res.state).toBe(store);

    // Version 2 arrives with t1 and t2
    res = applyThreadRoster(store, {
      version: 2,
      threads: [makeThreadInfo('t1'), makeThreadInfo('t2')],
    });
    store = res.state;
    expect(store.rosterVersion).toBe(2);
    expect(store.order).toEqual(['t1', 't2']);

    // Stale version 1 is dropped
    res = applyThreadRoster(store, { version: 1, threads: [makeThreadInfo('t1')] });
    expect(res.state).toBe(store);
    expect(res.droppedIds).toEqual([]);

    // Locally created t3 (not yet seenInRoster) survives an intermediate roster v3 without t3
    store = upsertThreadInfo(store, makeThreadInfo('t3', { state: 'starting' }));
    res = applyThreadRoster(store, {
      version: 3,
      threads: [makeThreadInfo('t1'), makeThreadInfo('t2')],
    });
    store = res.state;
    expect(res.droppedIds).toEqual([]);
    expect(store.byId.t3).toBeDefined();

    // Roster v4 confirms t3 and drops confirmed t2 -> droppedIds reports ['t2']
    let layout = createInitialLayout('t1');
    layout = splitPane(layout, 'p1', 'horizontal', { threadId: 't2' });
    res = applyThreadRoster(store, {
      version: 4,
      threads: [makeThreadInfo('t1'), makeThreadInfo('t3')],
    });
    store = res.state;
    expect(res.droppedIds).toEqual(['t2']);
    for (const id of res.droppedIds) {
      layout = pruneThread(layout, id);
    }
    expect(layout.root.kind).toBe('leaf');
    if (layout.root.kind === 'leaf') {
      expect(layout.root.tabs).toEqual(['t1']);
    }

    // Explicit local removeThread (on CloseThread resolve)
    store = removeThread(store, 't3');
    expect(store.byId.t3).toBeUndefined();
    expect(store.order).toEqual(['t1']);
  });

  it('retains scrollback blocks when a thread transitions to stopped', () => {
    let store = createInitialThreadsState();
    const visible = new Set(['t1']);
    store = applyThreadRoster(store, { version: 1, threads: [makeThreadInfo('t1')] }).state;
    store = applyThreadSnapshot(store, makeSnapshot('t1'), visible);

    store = routeSessionEvent(store, makeEvent('t1', 1, 'user_message', { text: 'hello' }), visible);
    store = routeSessionEvent(store, makeEvent('t1', 2, 'agent_chunk', { text: 'world' }), visible);
    store = routeSessionEvent(store, makeEvent('t1', 3, 'state', { state: 'stopped', harness: 'agy' }), visible);

    expect(store.byId.t1.session.runState).toBe('stopped');
    expect(store.byId.t1.info.state).toBe('stopped');
    expect(store.byId.t1.session.blocks).toHaveLength(2);
  });
});
