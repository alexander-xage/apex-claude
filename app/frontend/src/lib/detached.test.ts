import { describe, expect, it } from 'vitest';
import {
  applyDetachedRestartInfo,
  applyDetachedRoster,
  applyDetachedSessionEvent,
  applyDetachedSessionEvents,
  applyDetachedSnapshot,
  applyDetachedWindows,
  applyRedockEvent,
  createDetachedThreadModel,
  detachedWindowByThreadId,
  formatDetachedDocumentTitle,
  pruneDetachedFromLayout,
  updateDetachedSession,
} from './detached';
import {
  createInitialLayout,
  findPaneContainingThread,
  listLeaves,
  openThreadInPane,
  splitPane,
} from './layout';
import { toggleBlock } from './stream';
import { applyThreadRoster, createInitialThreadsState } from './threads';
import type {
  PermissionRequest,
  SessionEvent,
  SessionSnapshot,
  ThreadInfo,
  WindowInfo,
} from './types';

function makeThreadInfo(threadId: string, overrides: Partial<ThreadInfo> = {}): ThreadInfo {
  return {
    threadId,
    title: `Thread ${threadId}`,
    workspaceId: 'ws-1',
    harness: 'agy',
    cwd: '/repo',
    branch: 'feat/apexcode',
    state: 'running',
    sessionId: `sess-${threadId}`,
    model: 'gemini-pro',
    error: '',
    createdAt: '2026-12-09T00:00:00Z',
    ...overrides,
  };
}

function makeSnapshot(threadId: string, overrides: Partial<SessionSnapshot> = {}): SessionSnapshot {
  return {
    threadId,
    workspaceId: 'ws-1',
    title: `Thread ${threadId}`,
    sessionId: `sess-${threadId}`,
    state: 'running',
    harness: 'agy',
    model: 'gemini-pro',
    branch: 'feat/apexcode',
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

describe('detached thread hydration (lossless mid-turn)', () => {
  it('buffers pre-hydration events, ignores other threads, replays seq > lastSeq, and preserves inline permissions', () => {
    let model = createDetachedThreadModel('w2', 't1');

    const pendingPerm: PermissionRequest = {
      requestId: 'perm-1',
      toolCallId: 'tc-1',
      title: 'Run go test ./...',
      toolKind: 'execute',
      options: [
        { optionId: 'allow-once', name: 'Allow once', kind: 'allow_once' },
        { optionId: 'deny', name: 'Deny', kind: 'reject_once' },
      ],
    };

    // Live events arrive mid-turn BEFORE GetThreadSnapshot resolves:
    // - seq 3 overlaps snapshot (must be dropped)
    // - seq 4 and 5 are live tail tokens (must be replayed in order)
    // - event for t2 must be ignored
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t2', 1, 'agent_chunk', { text: 'wrong-thread' }),
    );
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 3, 'agent_chunk', { text: 'duplicate-token' }),
    );
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 4, 'agent_chunk', { text: ' world' }),
    );
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 5, 'tool_call', {
        toolCallId: 'tc-1',
        title: 'Run go test ./...',
        status: 'in_progress',
      }),
    );

    expect(model.record.hydrated).toBe(false);
    expect(model.record.bufferedEvents).toHaveLength(3);

    // Snapshot resolves with seq 1..3 and a pending permission prompt
    const snapshot = makeSnapshot('t1', {
      title: 'Worker Alpha',
      state: 'waiting-permission',
      lastSeq: 3,
      pendingPermissions: [pendingPerm],
      events: [
        makeEvent('t1', 1, 'user_message', { text: 'run tests' }),
        makeEvent('t1', 2, 'agent_chunk', { text: 'hello' }),
        makeEvent('t1', 3, 'agent_chunk', { text: ',' }),
      ],
    });
    model = applyDetachedSnapshot(model, snapshot);

    expect(model.record.hydrated).toBe(true);
    expect(model.record.bufferedEvents).toEqual([]);
    expect(model.record.info.title).toBe('Worker Alpha');
    expect(model.record.session.lastSeq).toBe(5);
    expect(model.record.session.runState).toBe('waiting-permission');
    expect(model.record.session.pendingPermissions).toEqual([pendingPerm]);
    expect(model.record.session.blocks).toMatchObject([
      { kind: 'user', text: 'run tests' },
      { kind: 'assistant', text: 'hello, world' },
      { kind: 'tool_call', toolCallId: 'tc-1', status: 'in_progress' },
    ]);

    // Inline permission approved inside detached window -> live events continue seamlessly
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 6, 'permission_resolved', {
        requestId: 'perm-1',
        optionId: 'allow-once',
        outcome: 'selected',
      }),
    );
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 7, 'state', { state: 'running', harness: 'agy', branch: 'feat/apexcode' }),
    );
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 8, 'tool_update', { toolCallId: 'tc-1', status: 'completed' }),
    );

    expect(model.record.session.pendingPermissions).toEqual([]);
    expect(model.record.session.runState).toBe('running');
    expect(model.record.session.blocks[2]).toMatchObject({
      kind: 'tool_call',
      status: 'completed',
    });

    // Local UI updates (e.g. expanding a collapsible block) work identically in detached shell
    const toolBlockId = model.record.session.blocks[2].id;
    model = updateDetachedSession(model, (s) => toggleBlock(s, toolBlockId));
    expect(model.record.session.blocks[2]).toMatchObject({ collapsed: false });
  });

  it('tracks RenameThread, StopThread/Restart, external termination, and pre-mount re-dock via ListWindows', () => {
    let model = createDetachedThreadModel('w2', 't1');

    // Window present in ListWindows baseline
    model = applyDetachedWindows(model, [
      { id: 'main', kind: 'main', title: 'ApexCode' },
      { id: 'w2', kind: 'detached', title: 'Initial — ApexCode', threadId: 't1' },
    ]);
    expect(model.windowConfirmed).toBe(true);
    expect(model.closed).toBe(false);

    // Hydrate snapshot
    model = applyDetachedSnapshot(
      model,
      makeSnapshot('t1', {
        title: 'Initial',
        lastSeq: 1,
        events: [makeEvent('t1', 1, 'agent_chunk', { text: 'retained scrollback' })],
      }),
    );

    // RenameThread arrives via threads:changed v2
    model = applyDetachedRoster(model, {
      version: 2,
      threads: [makeThreadInfo('t1', { title: 'Renamed Worker' })],
    });
    expect(model.record.info.title).toBe('Renamed Worker');
    expect(formatDetachedDocumentTitle(model.record.info.title)).toBe('Renamed Worker — ApexCode');
    expect(model.record.session.blocks).toMatchObject([
      { kind: 'assistant', text: 'retained scrollback' },
    ]);

    // Stale roster v1 is ignored
    model = applyDetachedRoster(model, {
      version: 1,
      threads: [makeThreadInfo('t1', { title: 'Stale Name' })],
    });
    expect(model.record.info.title).toBe('Renamed Worker');

    // StopThread leaves detached window open with scrollback intact, and RestartThread updates metadata
    model = applyDetachedSessionEvent(
      model,
      makeEvent('t1', 2, 'state', { state: 'stopped', harness: 'agy' }),
    );
    expect(model.record.session.runState).toBe('stopped');
    expect(model.record.session.blocks).toHaveLength(1);
    model = applyDetachedRestartInfo(model, makeThreadInfo('t1', { state: 'starting' }));
    expect(model.record.info.state).toBe('starting');

    // External CloseThread removes t1 from roster -> terminated
    model = applyDetachedRoster(model, { version: 3, threads: [] });
    expect(model.terminated).toBe(true);

    // Window disappearing from windows:changed (or absent in initial ListWindows if re-docked pre-mount)
    let earlyClosed = createDetachedThreadModel('w9', 't9');
    earlyClosed = applyDetachedWindows(earlyClosed, [
      { id: 'main', kind: 'main', title: 'ApexCode' },
    ]);
    expect(earlyClosed.closed).toBe(true);
    // Monotonic closed: a stale ListWindows response arriving after a close event cannot un-close it
    earlyClosed = applyDetachedWindows(earlyClosed, [
      { id: 'main', kind: 'main', title: 'ApexCode' },
      { id: 'w9', kind: 'detached', title: 'Stale', threadId: 't9' },
    ]);
    expect(earlyClosed.closed).toBe(true);
  });
});

describe('main window detach, re-dock, and sidebar detached lookup', () => {
  it('maps detached windows by threadId and prunes detached threads from pane layout', () => {
    const windows: WindowInfo[] = [
      { id: 'main', kind: 'main', title: 'ApexCode' },
      { id: 'w1', kind: 'secondary', title: 'Scratchpad' },
      { id: 'w2', kind: 'detached', title: 'Worker 2 — ApexCode', threadId: 't2' },
    ];

    const detachedMap = detachedWindowByThreadId(windows);
    expect(detachedMap.size).toBe(1);
    expect(detachedMap.get('t2')).toEqual(windows[2]);
    expect(detachedMap.has('w1')).toBe(false);

    // Build a 2-pane split with t1 in p1 and t2 in p2
    let layout = createInitialLayout('t1');
    layout = splitPane(layout, 'p1', 'horizontal', { threadId: 't2' });
    expect(listLeaves(layout.root)).toHaveLength(2);

    // Pruning detached windows collapses the empty split pane p2, leaving t1 intact
    layout = pruneDetachedFromLayout(layout, windows);
    expect(listLeaves(layout.root)).toHaveLength(1);
    expect(findPaneContainingThread(layout.root, 't2')).toBeNull();
    expect(findPaneContainingThread(layout.root, 't1')).not.toBeNull();

    // Idempotent when no detached threads remain in layout (preserves object identity)
    const prunedAgain = pruneDetachedFromLayout(layout, windows);
    expect(prunedAgain).toBe(layout);
  });

  it('handles all three window:redocked reasons: redock, closed, and terminated', () => {
    let threads = createInitialThreadsState();
    threads = applyThreadRoster(threads, {
      version: 1,
      threads: [makeThreadInfo('t1'), makeThreadInfo('t2'), makeThreadInfo('t3')],
    }).state;

    // t1 is open in main pane; t2 and t3 were detached and pruned from main panes
    const baseLayout = createInitialLayout('t1');
    expect(findPaneContainingThread(baseLayout.root, 't2')).toBeNull();

    // 1. reason: 'redock' -> opens and focuses thread in active main pane
    const afterRedock = applyRedockEvent(baseLayout, threads, {
      threadId: 't2',
      windowId: 'w2',
      reason: 'redock',
    });
    const pane = findPaneContainingThread(afterRedock.root, 't2');
    expect(pane).not.toBeNull();
    expect(pane?.activeTabId).toBe('t2');
    expect(pane?.tabs).toEqual(['t1', 't2']);

    // 'redock' for a thread no longer in roster is a no-op
    const missingThreadRedock = applyRedockEvent(baseLayout, threads, {
      threadId: 't-gone',
      windowId: 'w9',
      reason: 'redock',
    });
    expect(missingThreadRedock).toBe(baseLayout);

    // 2. reason: 'closed' (OS X button) -> silently returns to sidebar without opening a main tab
    const afterClosed = applyRedockEvent(baseLayout, threads, {
      threadId: 't3',
      windowId: 'w3',
      reason: 'closed',
    });
    expect(afterClosed).toBe(baseLayout);
    expect(findPaneContainingThread(afterClosed.root, 't3')).toBeNull();

    // 3. reason: 'terminated' (CloseThread) -> no-op (roster prune handles removal)
    const afterTerminated = applyRedockEvent(baseLayout, threads, {
      threadId: 't2',
      windowId: 'w2',
      reason: 'terminated',
    });
    expect(afterTerminated).toBe(baseLayout);
    expect(findPaneContainingThread(afterTerminated.root, 't2')).toBeNull();
  });

  it('preserves multi-tab pane when only one tab is detached via windows:changed', () => {
    let layout = createInitialLayout('t1');
    layout = openThreadInPane(layout, 'p1', 't2');
    layout = pruneDetachedFromLayout(layout, [
      { id: 'main', kind: 'main', title: 'ApexCode' },
      { id: 'w2', kind: 'detached', title: 'Thread 2 — ApexCode', threadId: 't2' },
    ]);

    const leaves = listLeaves(layout.root);
    expect(leaves).toHaveLength(1);
    expect(leaves[0].tabs).toEqual(['t1']);
    expect(leaves[0].activeTabId).toBe('t1');
  });

  it('preserves CP5 parent/worker metadata, tracks parent window state, and replays a2a_message losslessly', () => {
    let model = createDetachedThreadModel('w5', 't2');

    model = applyDetachedRoster(model, {
      version: 1,
      threads: [
        makeThreadInfo('t1', { title: 'AGY Orchestrator', role: 'orchestrator' }),
        makeThreadInfo('t2', {
          title: 'w001 oauth',
          parentThreadId: 't1',
          workerId: '001',
          workerRepoPath: '/repo',
          role: 'worker',
          harness: 'claude',
        }),
      ],
    });

    expect(model.parentInfo?.threadId).toBe('t1');
    expect(model.parentInfo?.title).toBe('AGY Orchestrator');
    expect(model.record.info).toMatchObject({
      parentThreadId: 't1',
      workerId: '001',
      workerRepoPath: '/repo',
      role: 'worker',
    });

    // Both parent and worker are detached in separate windows
    model = applyDetachedWindows(model, [
      { id: 'main', kind: 'main', title: 'ApexCode' },
      { id: 'w4', kind: 'detached', title: 'AGY Orchestrator — ApexCode', threadId: 't1' },
      { id: 'w5', kind: 'detached', title: 'w001 oauth — ApexCode', threadId: 't2' },
    ]);
    expect(model.windowConfirmed).toBe(true);
    expect(model.parentDetachedWindow?.id).toBe('w4');

    // Hydrate with an a2a_message brief in snapshot + live incoming a2a_message
    model = applyDetachedSnapshot(
      model,
      makeSnapshot('t2', {
        title: 'w001 oauth',
        parentThreadId: 't1',
        workerId: '001',
        workerRepoPath: '/repo',
        role: 'worker',
        lastSeq: 1,
        events: [
          makeEvent('t2', 1, 'a2a_message', {
            a2aDirection: 'incoming',
            a2aFrom: 'AGY Orchestrator',
            a2aFromThreadId: 't1',
            a2aTo: 'w001 oauth',
            a2aToThreadId: 't2',
            a2aBody: 'Implement oauth middleware',
          }),
        ],
      }),
    );

    expect(model.record.session.blocks).toMatchObject([
      {
        kind: 'a2a_message',
        direction: 'incoming',
        from: 'AGY Orchestrator',
        summary: 'Implement oauth middleware',
      },
    ]);

    // Parent closes -> parentInfo becomes null while worker stays alive
    model = applyDetachedRoster(model, {
      version: 2,
      threads: [
        makeThreadInfo('t2', {
          title: 'w001 oauth',
          parentThreadId: 't1',
          workerId: '001',
          workerRepoPath: '/repo',
          role: 'worker',
        }),
      ],
    });
    expect(model.terminated).toBe(false);
    expect(model.parentInfo).toBeNull();
  });

  it('applies batched session events in FIFO order and tracks CP7 recovery state on detached threads', () => {
    let model = createDetachedThreadModel('w6', 't1');
    model = applyDetachedSnapshot(model, makeSnapshot('t1', { state: 'running', lastSeq: 0 }));

    model = applyDetachedSessionEvents(model, [
      makeEvent('t1', 1, 'agent_chunk', { text: 'part-1 ' }),
      makeEvent('t1', 2, 'agent_chunk', { text: 'part-2' }),
      makeEvent('t1', 3, 'state', {
        state: 'error',
        error: 'unexpected exit',
        recovering: true,
        crashCount: 1,
      }),
    ]);

    expect(model.record.session.blocks).toMatchObject([{ kind: 'assistant', text: 'part-1 part-2' }]);
    expect(model.record.session.recovering).toBe(true);
    expect(model.record.session.crashCount).toBe(1);
    expect(model.record.info.recovering).toBe(true);
    expect(model.record.info.crashCount).toBe(1);

    model = applyDetachedSessionEvents(model, [
      makeEvent('t1', 4, 'state', { state: 'idle' }),
    ]);
    expect(model.record.session.recovering).toBe(false);
    expect(model.record.session.crashCount).toBe(0);
    expect(model.record.info.recovering).toBeUndefined();
    expect(model.record.info.crashCount).toBeUndefined();
  });
});
