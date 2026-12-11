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
  buildThreadTree,
  clearUnreadA2AForFocused,
  clearUnreadForVisible,
  countChildWorkers,
  createInitialThreadsState,
  createSessionEventBatcher,
  drainInitialPrompts,
  isBatchableSessionEvent,
  isUnreadActivityEvent,
  removeThread,
  resolveWorkerRepoRoot,
  routeSessionEvent,
  routeSessionEvents,
  upsertThreadInfo,
} from './threads';
import type { SessionEvent, SessionSnapshot, ThreadInfo, ThreadRoster, Workspace } from './types';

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

describe('CP5 Orchestrator -> Worker tree and A2A pulse', () => {
  it('builds nested Orchestrator -> Worker tree with connectors and promotes orphans cleanly', () => {
    let store = createInitialThreadsState();
    store = applyThreadRoster(store, {
      version: 1,
      threads: [
        makeThreadInfo('t1', { title: 'Orchestrator', role: 'orchestrator', harness: 'agy' }),
        makeThreadInfo('t2', { title: 'Docs', harness: 'gemini' }),
        makeThreadInfo('t3', {
          title: 'w001 oauth',
          parentThreadId: 't1',
          workerId: '001',
          workerRepoPath: '/repo',
          role: 'worker',
          harness: 'claude',
        }),
        makeThreadInfo('t4', {
          title: 'w002 tests',
          parentThreadId: 't1',
          workerId: '002',
          workerRepoPath: '/repo',
          role: 'worker',
          harness: 'codex',
        }),
        makeThreadInfo('t5', {
          title: 'w003 orphan',
          parentThreadId: 't-closed',
          workerId: '003',
          workerRepoPath: '/repo',
          role: 'worker',
          harness: 'claude',
        }),
      ],
    }).state;

    const records = store.order.map((id) => store.byId[id]);
    const rows = buildThreadTree(records);

    expect(
      rows.map((r) => ({
        id: r.record.info.threadId,
        depth: r.depth,
        connector: r.connector,
        isOrphan: r.isOrphan,
        childCount: r.childCount,
      })),
    ).toEqual([
      { id: 't1', depth: 0, connector: '', isOrphan: false, childCount: 2 },
      { id: 't3', depth: 1, connector: '├─', isOrphan: false, childCount: 0 },
      { id: 't4', depth: 1, connector: '└─', isOrphan: false, childCount: 0 },
      { id: 't2', depth: 0, connector: '', isOrphan: false, childCount: 0 },
      { id: 't5', depth: 0, connector: '', isOrphan: true, childCount: 0 },
    ]);

    expect(countChildWorkers(store, 't1')).toBe(2);
    expect(countChildWorkers(store, 't2')).toBe(0);
  });

  it('guards against self-references and parent cycles in buildThreadTree', () => {
    let store = createInitialThreadsState();
    store = applyThreadRoster(store, {
      version: 1,
      threads: [
        makeThreadInfo('t-self', { parentThreadId: 't-self' }),
        makeThreadInfo('t-a', { parentThreadId: 't-b' }),
        makeThreadInfo('t-b', { parentThreadId: 't-a' }),
      ],
    }).state;

    const rows = buildThreadTree(store.order.map((id) => store.byId[id]));
    expect(rows.map((r) => r.record.info.threadId)).toEqual(['t-self', 't-a', 't-b']);
    expect(rows[0].isOrphan).toBe(true);
    expect(rows[1].isOrphan).toBe(true);
    expect(rows[2].depth).toBe(1);
    expect(rows[2].connector).toBe('└─');
  });

  it('triggers A2A pulse on incoming a2a_message, ignores outgoing/focused, and clears on focus', () => {
    let store = createInitialThreadsState();
    store = applyThreadRoster(store, {
      version: 1,
      threads: [makeThreadInfo('t1'), makeThreadInfo('t2'), makeThreadInfo('t3')],
    }).state;

    // t1 is active & visible; t2 is visible in a split pane but NOT focused; t3 is hidden.
    const visible = new Set(['t1', 't2']);
    const focused = new Set(['t1']);

    for (const tid of ['t1', 't2', 't3']) {
      store = applyThreadSnapshot(store, makeSnapshot(tid), visible, focused);
    }

    // Outgoing A2A echo on t2 (unfocused) does NOT pulse unreadA2A or unread.
    store = routeSessionEvent(
      store,
      makeEvent('t2', 1, 'a2a_message', {
        a2aDirection: 'outgoing',
        a2aFrom: 'Thread t2',
        a2aTo: 'Thread t1',
        a2aBody: 'sending update',
      }),
      visible,
      focused,
    );
    expect(store.byId.t2.unreadA2A).toBe(false);
    expect(store.byId.t2.unreadA2ACount).toBe(0);
    expect(store.byId.t2.unread).toBe(false);

    // Incoming A2A on already-focused t1 does NOT pulse.
    store = routeSessionEvent(
      store,
      makeEvent('t1', 1, 'a2a_message', {
        a2aDirection: 'incoming',
        a2aFrom: 'Thread t2',
        a2aTo: 'Thread t1',
        a2aBody: 'update received',
      }),
      visible,
      focused,
    );
    expect(store.byId.t1.unreadA2A).toBe(false);
    expect(store.byId.t1.unreadA2ACount).toBe(0);

    // Incoming A2A on visible-but-unfocused t2 pulses unreadA2A while preserving unread=false (CP2 invariant).
    store = routeSessionEvent(
      store,
      makeEvent('t2', 2, 'a2a_message', {
        a2aDirection: 'incoming',
        a2aFrom: 'Thread t1',
        a2aTo: 'Thread t2',
        a2aBody: 'please check tests',
      }),
      visible,
      focused,
    );
    expect(store.byId.t2.unreadA2A).toBe(true);
    expect(store.byId.t2.unreadA2ACount).toBe(1);
    expect(store.byId.t2.unread).toBe(false);

    // Duplicate seq <= lastSeq does NOT double-increment unreadA2ACount.
    store = routeSessionEvent(
      store,
      makeEvent('t2', 2, 'a2a_message', {
        a2aDirection: 'incoming',
        a2aFrom: 'Thread t1',
        a2aBody: 'duplicate',
      }),
      visible,
      focused,
    );
    expect(store.byId.t2.unreadA2ACount).toBe(1);

    // Two incoming A2A messages on hidden t3 increment unreadA2ACount and set unread=true.
    store = routeSessionEvent(
      store,
      makeEvent('t3', 1, 'a2a_message', {
        a2aDirection: 'incoming',
        a2aFrom: 'Thread t1',
        a2aBody: 'first ping',
      }),
      visible,
      focused,
    );
    store = routeSessionEvent(
      store,
      makeEvent('t3', 2, 'a2a_message', {
        a2aDirection: 'incoming',
        a2aFrom: 'Thread t1',
        a2aBody: 'second ping',
      }),
      visible,
      focused,
    );
    expect(store.byId.t3.unreadA2A).toBe(true);
    expect(store.byId.t3.unreadA2ACount).toBe(2);
    expect(store.byId.t3.unread).toBe(true);

    // Focusing t2 clears t2's A2A pulse without clearing hidden t3.
    store = clearUnreadA2AForFocused(store, new Set(['t2']));
    expect(store.byId.t2.unreadA2A).toBe(false);
    expect(store.byId.t2.unreadA2ACount).toBe(0);
    expect(store.byId.t3.unreadA2A).toBe(true);
    expect(store.byId.t3.unreadA2ACount).toBe(2);

    // Focusing t3 clears t3's A2A pulse.
    store = clearUnreadA2AForFocused(store, new Set(['t3']));
    expect(store.byId.t3.unreadA2A).toBe(false);
    expect(store.byId.t3.unreadA2ACount).toBe(0);
  });

  it('preserves CP5 parent/worker metadata across snapshot hydration and resolves worker repo root', () => {
    let store = createInitialThreadsState();
    const visible = new Set(['t2']);
    const focused = new Set(['t2']);

    store = applyThreadSnapshot(
      store,
      makeSnapshot('t2', {
        parentThreadId: 't1',
        workerId: '004',
        workerRepoPath: '/work/api',
        role: 'worker',
      }),
      visible,
      focused,
    );

    expect(store.byId.t2.info.parentThreadId).toBe('t1');
    expect(store.byId.t2.info.workerId).toBe('004');
    expect(store.byId.t2.info.workerRepoPath).toBe('/work/api');
    expect(store.byId.t2.info.role).toBe('worker');

    const workspaces: Workspace[] = [
      {
        id: 'ws-multi',
        name: 'stack',
        roots: ['/work/api', '/work/web'],
        kind: 'multi-repo',
        pinned: false,
        repos: [
          { path: '/work/api', name: 'api', branch: 'main' },
          { path: '/work/web', name: 'web', branch: 'main' },
        ],
      },
      {
        id: 'ws-dir',
        name: 'notes',
        roots: ['/work/notes'],
        kind: 'directory',
        pinned: false,
        repos: [],
      },
    ];

    // Direct workerRepoPath wins.
    expect(
      resolveWorkerRepoRoot(
        makeThreadInfo('t2', { workspaceId: 'ws-multi', workerRepoPath: '/work/web' }),
        workspaces,
      ),
    ).toBe('/work/web');

    // Fallback matches cwd prefix in multi-repo workspace.
    expect(
      resolveWorkerRepoRoot(
        makeThreadInfo('t3', { workspaceId: 'ws-multi', cwd: '/work/web/.apex/workers/001' }),
        workspaces,
      ),
    ).toBe('/work/web');

    // Fallback uses first repo when cwd is outside repo tree (e.g. sibling worktree dir).
    expect(
      resolveWorkerRepoRoot(
        makeThreadInfo('t4', { workspaceId: 'ws-multi', cwd: '/tmp/wt-001' }),
        workspaces,
      ),
    ).toBe('/work/api');

    // Non-git directory workspace returns null.
    expect(
      resolveWorkerRepoRoot(makeThreadInfo('t5', { workspaceId: 'ws-dir' }), workspaces),
    ).toBeNull();
  });
});

describe('CP7 high-frequency RAF event batching & crash recovery routing', () => {
  it('batches 8 concurrent streaming panes into one frame flush per animation frame under 16ms', () => {
    const threadIds = Array.from({ length: 8 }, (_, i) => `t${i + 1}`);
    let store = createInitialThreadsState();
    store = applyThreadRoster(store, {
      version: 1,
      threads: threadIds.map((id) => makeThreadInfo(id, { state: 'running' })),
    }).state;
    const visible = new Set(threadIds);
    for (const id of threadIds) {
      store = applyThreadSnapshot(store, makeSnapshot(id, { state: 'running' }), visible);
    }

    let scheduledCallback: (() => void) | null = null;
    let nextFrameId = 1;
    let cancelCalls = 0;
    let flushCount = 0;

    const batcher = createSessionEventBatcher({
      scheduleFrame(cb) {
        scheduledCallback = cb;
        return nextFrameId++;
      },
      cancelFrame() {
        cancelCalls++;
        scheduledCallback = null;
      },
      onFlush(batch) {
        flushCount++;
        store = routeSessionEvents(store, batch, visible);
      },
    });

    // Interleave 200 chunks per thread across all 8 panes (1,600 chunks in one frame).
    const t0 = performance.now();
    for (let seq = 1; seq <= 200; seq++) {
      for (const id of threadIds) {
        const ev = makeEvent(id, seq, seq % 5 === 0 ? 'thought_chunk' : 'agent_chunk', {
          text: `${id}:${seq} `,
        });
        expect(isBatchableSessionEvent(ev)).toBe(true);
        batcher.push(ev);
      }
    }

    expect(flushCount).toBe(0);
    expect(batcher.pendingCount()).toBe(1600);
    expect(scheduledCallback).not.toBeNull();

    // Simulate one animation frame firing.
    scheduledCallback!();
    const elapsedMs = performance.now() - t0;

    expect(flushCount).toBe(1);
    expect(batcher.pendingCount()).toBe(0);
    expect(cancelCalls).toBe(0);
    expect(elapsedMs).toBeLessThan(16);

    for (const id of threadIds) {
      const rec = store.byId[id];
      expect(rec.session.lastSeq).toBe(200);
      const joined = rec.session.blocks
        .map((b) => (b.kind === 'assistant' || b.kind === 'thought' ? b.text : ''))
        .join('');
      expect(joined).toContain(`${id}:1 `);
      expect(joined).toContain(`${id}:200 `);
    }
  });

  it('preserves strict FIFO order and flushes immediately on permission_request or state without frame delay', () => {
    let store = createInitialThreadsState();
    store = applyThreadRoster(store, {
      version: 1,
      threads: [makeThreadInfo('t1', { state: 'running' })],
    }).state;
    const visible = new Set(['t1']);
    store = applyThreadSnapshot(store, makeSnapshot('t1', { state: 'running' }), visible);

    const appliedSeqs: number[] = [];
    const cancelledIds: number[] = [];
    let frameCb: (() => void) | null = null;
    let nextId = 10;

    const batcher = createSessionEventBatcher({
      scheduleFrame(cb) {
        frameCb = cb;
        return nextId++;
      },
      cancelFrame(id) {
        cancelledIds.push(id);
        frameCb = null;
      },
      onFlush(batch) {
        for (const ev of batch) appliedSeqs.push(ev.seq);
        store = routeSessionEvents(store, batch, visible);
      },
    });

    // Queue two chunks (deferred to RAF).
    batcher.push(makeEvent('t1', 1, 'agent_chunk', { text: 'Hello ' }));
    batcher.push(makeEvent('t1', 2, 'agent_chunk', { text: 'world' }));
    expect(batcher.pendingCount()).toBe(2);
    expect(appliedSeqs).toEqual([]);
    expect(frameCb).not.toBeNull();

    // Non-chunk permission_request arrives -> flushes chunks 1, 2 THEN permission 3 synchronously!
    batcher.push(
      makeEvent('t1', 3, 'permission_request', {
        requestId: 'req-1',
        title: 'Run shell command',
        options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }],
      }),
    );

    expect(appliedSeqs).toEqual([1, 2, 3]);
    expect(batcher.pendingCount()).toBe(0);
    expect(cancelledIds).toEqual([10]);
    expect(frameCb).toBeNull();
    expect(store.byId.t1.session.pendingPermissions).toHaveLength(1);
    expect(store.byId.t1.session.blocks[0]).toMatchObject({
      kind: 'assistant',
      text: 'Hello world',
    });

    // dispose() cancels a pending scheduled frame and prevents any post-dispose flush.
    batcher.push(makeEvent('t1', 4, 'agent_chunk', { text: 'stale' }));
    expect(batcher.pendingCount()).toBe(1);
    batcher.dispose();
    expect(cancelledIds).toEqual([10, 11]);
    expect(batcher.pendingCount()).toBe(0);
    batcher.push(makeEvent('t1', 5, 'state', { state: 'idle' }));
    expect(appliedSeqs).toEqual([1, 2, 3]);
  });

  it('propagates crash recovery metadata through roster, live state events, and unread checks', () => {
    let store = createInitialThreadsState();
    const visible = new Set<string>();
    store = applyThreadRoster(store, {
      version: 1,
      threads: [makeThreadInfo('t1', { state: 'error', recovering: true, crashCount: 2 })],
    }).state;

    expect(store.byId.t1.info.recovering).toBe(true);
    expect(store.byId.t1.info.crashCount).toBe(2);
    expect(store.byId.t1.session.recovering).toBe(true);
    expect(store.byId.t1.session.crashCount).toBe(2);

    store = applyThreadSnapshot(
      store,
      makeSnapshot('t1', { state: 'error', recovering: true, crashCount: 2, lastSeq: 5 }),
      visible,
    );
    expect(store.byId.t1.info.recovering).toBe(true);
    expect(store.byId.t1.info.crashCount).toBe(2);

    const recEv = makeEvent('t1', 6, 'state', {
      state: 'starting',
      recovering: true,
      crashCount: 2,
    });
    expect(isUnreadActivityEvent(recEv)).toBe(true);
    store = routeSessionEvents(store, [recEv], visible);
    expect(store.byId.t1.info.state).toBe('starting');
    expect(store.byId.t1.info.recovering).toBe(true);
    expect(store.byId.t1.unread).toBe(true);

    // Recovery succeeds -> omitted fields clear recovering and crashCount on both info and session.
    store = routeSessionEvents(store, [makeEvent('t1', 7, 'state', { state: 'idle' })], visible);
    expect(store.byId.t1.info.state).toBe('idle');
    expect(store.byId.t1.info.recovering).toBeUndefined();
    expect(store.byId.t1.info.crashCount).toBeUndefined();
    expect(store.byId.t1.session.recovering).toBe(false);
    expect(store.byId.t1.session.crashCount).toBe(0);
  });

  it('drains queued initial prompts once threads reach idle and drops errored/stopped ones', () => {
    let store = createInitialThreadsState();
    const visible = new Set<string>(['t1', 't2']);

    // Empty pending map is a no-op.
    const empty = drainInitialPrompts({}, store);
    expect(empty.changed).toBe(false);
    expect(empty.ready).toEqual([]);

    // Queue prompts for starting threads t1 and t2 and hydrate them (as MainShell does).
    let pending: Record<string, string> = {
      t1: '/main',
      t2: 'fix the build',
    };
    store = upsertThreadInfo(store, makeThreadInfo('t1', { state: 'starting' }));
    store = upsertThreadInfo(store, makeThreadInfo('t2', { state: 'starting' }));
    store = applyThreadSnapshot(store, makeSnapshot('t1', { state: 'starting', lastSeq: 0 }), visible);
    store = applyThreadSnapshot(store, makeSnapshot('t2', { state: 'starting', lastSeq: 0 }), visible);

    const whileStarting = drainInitialPrompts(pending, store);
    expect(whileStarting.changed).toBe(false);
    expect(whileStarting.ready).toEqual([]);
    expect(whileStarting.remaining).toBe(pending);

    // t1 transitions to idle -> drained and ready to send; t2 stays queued.
    store = routeSessionEvent(store, makeEvent('t1', 1, 'state', { state: 'idle' }), visible);
    const afterT1Idle = drainInitialPrompts(pending, store);
    expect(afterT1Idle.changed).toBe(true);
    expect(afterT1Idle.ready).toEqual([{ threadId: 't1', text: '/main' }]);
    expect(afterT1Idle.remaining).toEqual({ t2: 'fix the build' });
    pending = afterT1Idle.remaining;

    // t2 transitions to error -> dropped without sending.
    store = routeSessionEvent(
      store,
      makeEvent('t2', 1, 'state', { state: 'error', error: 'boom' }),
      visible,
    );
    const afterT2Error = drainInitialPrompts(pending, store);
    expect(afterT2Error.changed).toBe(true);
    expect(afterT2Error.ready).toEqual([]);
    expect(afterT2Error.remaining).toEqual({});
  });
});
