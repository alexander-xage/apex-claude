import { describe, expect, it, vi } from 'vitest';
import {
  APP_SERVICE_FQN,
  EVENTS,
  METHODS,
  SESSION_METHODS,
  SESSION_SERVICE_FQN,
  WORKSPACE_METHODS,
  WORKSPACE_SERVICE_FQN,
  createWailsBackend,
  formatError,
  harnessBadge,
  normalizeRedockEvent,
  normalizeSessionEvent,
  normalizeSessionSnapshot,
  normalizeThreadRoster,
  normalizeWindowInfo,
  normalizeWindowList,
  normalizeWorkspaceList,
  type WailsAdapter,
} from './backend';
import type {
  AgentInfo,
  PermissionResponse,
  RedockEvent,
  SessionEvent,
  SessionSnapshot,
  ThreadInfo,
  ThreadRoster,
  WindowInfo,
  Workspace,
  WorkspaceInfo,
} from './types';

function makeMockAdapter(): {
  adapter: WailsAdapter;
  callByName: ReturnType<typeof vi.fn>;
  emit: (eventName: string, data: unknown) => void;
  listenerCount: (eventName: string) => number;
} {
  const listeners = new Map<string, Set<(event: { data: unknown }) => void>>();
  const callByName = vi.fn();

  const adapter: WailsAdapter = {
    callByName: (...args) => callByName(...args),
    onEvent(eventName, callback) {
      let set = listeners.get(eventName);
      if (!set) {
        set = new Set();
        listeners.set(eventName, set);
      }
      set.add(callback);
      return () => {
        set.delete(callback);
      };
    },
  };

  return {
    adapter,
    callByName,
    emit(eventName, data) {
      for (const cb of listeners.get(eventName) ?? []) {
        cb({ data });
      }
    },
    listenerCount(eventName) {
      return listeners.get(eventName)?.size ?? 0;
    },
  };
}

describe('createWailsBackend', () => {
  it('uses exact agreed Wails v3 service method FQNs for AppService, WorkspaceService, and SessionService', () => {
    expect(APP_SERVICE_FQN).toBe('apex/app/internal/shell.AppService');
    expect(METHODS.getWorkspaceInfo).toBe('apex/app/internal/shell.AppService.GetWorkspaceInfo');
    expect(METHODS.listWindows).toBe('apex/app/internal/shell.AppService.ListWindows');
    expect(METHODS.spawnSecondaryWindow).toBe(
      'apex/app/internal/shell.AppService.SpawnSecondaryWindow',
    );
    expect(METHODS.focusWindow).toBe('apex/app/internal/shell.AppService.FocusWindow');
    expect(METHODS.closeWindow).toBe('apex/app/internal/shell.AppService.CloseWindow');
    expect(METHODS.detachThread).toBe('apex/app/internal/shell.AppService.DetachThread');
    expect(METHODS.redockThread).toBe('apex/app/internal/shell.AppService.RedockThread');
    expect(METHODS.focusThreadWindow).toBe('apex/app/internal/shell.AppService.FocusThreadWindow');

    expect(WORKSPACE_SERVICE_FQN).toBe('apex/app/internal/shell.WorkspaceService');
    expect(WORKSPACE_METHODS.listWorkspaces).toBe(
      'apex/app/internal/shell.WorkspaceService.ListWorkspaces',
    );
    expect(WORKSPACE_METHODS.addWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.AddWorkspace',
    );
    expect(WORKSPACE_METHODS.removeWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.RemoveWorkspace',
    );
    expect(WORKSPACE_METHODS.pinWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.PinWorkspace',
    );
    expect(WORKSPACE_METHODS.renameWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.RenameWorkspace',
    );

    expect(SESSION_SERVICE_FQN).toBe('apex/app/internal/shell.SessionService');
    expect(SESSION_METHODS.listAgents).toBe('apex/app/internal/shell.SessionService.ListAgents');
    expect(SESSION_METHODS.listThreads).toBe('apex/app/internal/shell.SessionService.ListThreads');
    expect(SESSION_METHODS.createThread).toBe(
      'apex/app/internal/shell.SessionService.CreateThread',
    );
    expect(SESSION_METHODS.restartThread).toBe(
      'apex/app/internal/shell.SessionService.RestartThread',
    );
    expect(SESSION_METHODS.stopThread).toBe('apex/app/internal/shell.SessionService.StopThread');
    expect(SESSION_METHODS.closeThread).toBe('apex/app/internal/shell.SessionService.CloseThread');
    expect(SESSION_METHODS.renameThread).toBe(
      'apex/app/internal/shell.SessionService.RenameThread',
    );
    expect(SESSION_METHODS.sendPrompt).toBe('apex/app/internal/shell.SessionService.SendPrompt');
    expect(SESSION_METHODS.cancelTurn).toBe('apex/app/internal/shell.SessionService.CancelTurn');
    expect(SESSION_METHODS.respondPermission).toBe(
      'apex/app/internal/shell.SessionService.RespondPermission',
    );
    expect(SESSION_METHODS.clearEvents).toBe('apex/app/internal/shell.SessionService.ClearEvents');
    expect(SESSION_METHODS.getThreadSnapshot).toBe(
      'apex/app/internal/shell.SessionService.GetThreadSnapshot',
    );

    expect(EVENTS.windowsChanged).toBe('windows:changed');
    expect(EVENTS.windowRedocked).toBe('window:redocked');
    expect(EVENTS.sessionEvent).toBe('session:event');
    expect(EVENTS.threadsChanged).toBe('threads:changed');
    expect(EVENTS.workspacesChanged).toBe('workspaces:changed');
  });

  it('invokes AppService methods (GetWorkspaceInfo and window controls)', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const expected: WorkspaceInfo = {
      root: '/repo',
      layout: 'apex',
      state: '/repo/.apex',
      skills: '/repo/.agents/skills',
      framing: '/repo/AGENTS.md',
      workers: '/repo/.apex/workers',
      workersEnabled: true,
      live: '/repo/.apex/LIVE.md',
      git: '/repo/.apex/git.md',
      tiers: '/repo/.apex/tiers.md',
    };
    const spawned: WindowInfo = { id: 'w1', kind: 'secondary', title: 'Worker w1' };
    const list: WindowInfo[] = [{ id: 'main', kind: 'main', title: 'ApexCode' }, spawned];

    callByName
      .mockResolvedValueOnce(expected)
      .mockResolvedValueOnce(spawned)
      .mockResolvedValueOnce(list)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined);

    const client = createWailsBackend(adapter);
    await expect(client.getWorkspaceInfo()).resolves.toEqual(expected);
    await expect(client.spawnSecondaryWindow('Worker w1')).resolves.toEqual(spawned);
    await expect(client.listWindows()).resolves.toEqual(list);
    await expect(client.focusWindow('w1')).resolves.toBeUndefined();
    await expect(client.closeWindow('w1')).resolves.toBeUndefined();
  });

  it('invokes CP3 AppService detached window RPCs (DetachThread, RedockThread, FocusThreadWindow)', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const detached: WindowInfo = {
      id: 'w2',
      kind: 'detached',
      title: 'Worker w1 — ApexCode',
      threadId: 't1',
    };

    callByName
      .mockResolvedValueOnce(detached)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('thread not detached'));

    const client = createWailsBackend(adapter);
    await expect(client.detachThread('t1')).resolves.toEqual(detached);
    await expect(client.focusThreadWindow('t1')).resolves.toBeUndefined();
    await expect(client.redockThread('t1')).resolves.toBeUndefined();
    await expect(client.focusThreadWindow('t9')).rejects.toThrow('thread not detached');

    expect(callByName).toHaveBeenNthCalledWith(1, METHODS.detachThread, 't1');
    expect(callByName).toHaveBeenNthCalledWith(2, METHODS.focusThreadWindow, 't1');
    expect(callByName).toHaveBeenNthCalledWith(3, METHODS.redockThread, 't1');
    expect(callByName).toHaveBeenNthCalledWith(4, METHODS.focusThreadWindow, 't9');
  });

  it('invokes WorkspaceService RPCs for single-repo, multi-repo, and directory workspaces', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const ws1: Workspace = {
      id: 'w1',
      name: 'apex-claude',
      roots: ['/work/apex-claude'],
      kind: 'single-repo',
      pinned: true,
      repos: [{ path: '/work/apex-claude', name: 'apex-claude', branch: 'feat/apexcode' }],
    };
    const ws2: Workspace = {
      id: 'w2',
      name: 'stack',
      roots: ['/work/api', '/work/web'],
      kind: 'multi-repo',
      pinned: false,
      repos: [
        { path: '/work/api', name: 'api', branch: 'main' },
        { path: '/work/web', name: 'web', branch: 'main' },
      ],
    };
    const ws3: Workspace = {
      id: 'w3',
      name: 'notes',
      roots: ['/tmp/notes'],
      kind: 'directory',
      pinned: false,
      repos: [],
    };

    callByName
      .mockResolvedValueOnce([ws1, ws2])
      .mockResolvedValueOnce(ws3)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('workspace in use'));

    const client = createWailsBackend(adapter);
    await expect(client.listWorkspaces()).resolves.toEqual([ws1, ws2]);
    await expect(client.addWorkspace({ name: 'notes', roots: ['/tmp/notes'] })).resolves.toEqual(
      ws3,
    );
    await expect(client.pinWorkspace('w2', true)).resolves.toBeUndefined();
    await expect(client.renameWorkspace('w3', 'scratch')).resolves.toBeUndefined();
    await expect(client.removeWorkspace('w1')).rejects.toThrow('workspace in use');

    expect(callByName).toHaveBeenNthCalledWith(1, WORKSPACE_METHODS.listWorkspaces);
    expect(callByName).toHaveBeenNthCalledWith(2, WORKSPACE_METHODS.addWorkspace, {
      name: 'notes',
      roots: ['/tmp/notes'],
    });
    expect(callByName).toHaveBeenNthCalledWith(3, WORKSPACE_METHODS.pinWorkspace, 'w2', true);
    expect(callByName).toHaveBeenNthCalledWith(
      4,
      WORKSPACE_METHODS.renameWorkspace,
      'w3',
      'scratch',
    );
    expect(callByName).toHaveBeenNthCalledWith(5, WORKSPACE_METHODS.removeWorkspace, 'w1');
  });

  it('invokes all 12 multi-thread SessionService RPCs with threadId as first positional argument', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const agents: AgentInfo[] = [
      { id: 'agy', name: 'Antigravity', badge: 'AGY', available: true, detail: '/usr/local/bin/agy' },
      { id: 'claude', name: 'Claude', badge: 'CLD', available: true, detail: '/usr/local/bin/claude-agent-acp' },
      { id: 'codex', name: 'Codex', badge: 'CDX', available: false, detail: 'not found' },
      { id: 'gemini', name: 'Gemini', badge: 'GEM', available: false, detail: 'not found' },
    ];
    const t1: ThreadInfo = {
      threadId: 't1',
      title: 'Antigravity 1',
      workspaceId: 'w1',
      harness: 'agy',
      cwd: '/repo',
      branch: 'feat/apexcode',
      state: 'starting',
      sessionId: '',
      model: '',
      error: '',
      createdAt: '2026-12-09T00:00:00Z',
    };
    const roster: ThreadRoster = { version: 1, threads: [t1] };
    const snapshot: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Antigravity 1',
      sessionId: 'sess-1',
      state: 'idle',
      harness: 'agy',
      model: 'gemini-pro',
      branch: 'feat/apexcode',
      cwd: '/repo',
      permissionMode: 'ask',
      error: '',
      lastSeq: 2,
      truncated: false,
      pendingPermissions: [],
      events: [],
    };
    const permResp: PermissionResponse = {
      requestId: 'p1',
      optionId: 'allow-once',
      outcome: 'selected',
    };

    callByName
      .mockResolvedValueOnce(agents)
      .mockResolvedValueOnce(roster)
      .mockResolvedValueOnce(t1)
      .mockResolvedValueOnce(snapshot)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(t1)
      .mockResolvedValueOnce(undefined);

    const client = createWailsBackend(adapter);
    await expect(client.listAgents()).resolves.toEqual(agents);
    await expect(client.listThreads()).resolves.toEqual(roster);
    await expect(
      client.createThread({ workspaceId: 'w1', harness: 'agy', title: 'Main' }),
    ).resolves.toEqual(t1);
    await expect(client.getThreadSnapshot('t1')).resolves.toEqual(snapshot);
    await expect(client.sendPrompt('t1', 'hello')).resolves.toBeUndefined();
    await expect(client.respondPermission('t1', permResp)).resolves.toBeUndefined();
    await expect(client.cancelTurn('t1')).resolves.toBeUndefined();
    await expect(client.clearEvents('t1')).resolves.toBeUndefined();
    await expect(client.renameThread('t1', 'Renamed')).resolves.toBeUndefined();
    await expect(client.stopThread('t1')).resolves.toBeUndefined();
    await expect(client.restartThread('t1')).resolves.toEqual(t1);
    await expect(client.closeThread('t1')).resolves.toBeUndefined();

    expect(callByName).toHaveBeenNthCalledWith(1, SESSION_METHODS.listAgents);
    expect(callByName).toHaveBeenNthCalledWith(2, SESSION_METHODS.listThreads);
    expect(callByName).toHaveBeenNthCalledWith(3, SESSION_METHODS.createThread, {
      workspaceId: 'w1',
      harness: 'agy',
      title: 'Main',
    });
    expect(callByName).toHaveBeenNthCalledWith(4, SESSION_METHODS.getThreadSnapshot, 't1');
    expect(callByName).toHaveBeenNthCalledWith(5, SESSION_METHODS.sendPrompt, 't1', 'hello');
    expect(callByName).toHaveBeenNthCalledWith(
      6,
      SESSION_METHODS.respondPermission,
      't1',
      permResp,
    );
    expect(callByName).toHaveBeenNthCalledWith(7, SESSION_METHODS.cancelTurn, 't1');
    expect(callByName).toHaveBeenNthCalledWith(8, SESSION_METHODS.clearEvents, 't1');
    expect(callByName).toHaveBeenNthCalledWith(9, SESSION_METHODS.renameThread, 't1', 'Renamed');
    expect(callByName).toHaveBeenNthCalledWith(10, SESSION_METHODS.stopThread, 't1');
    expect(callByName).toHaveBeenNthCalledWith(11, SESSION_METHODS.restartThread, 't1');
    expect(callByName).toHaveBeenNthCalledWith(12, SESSION_METHODS.closeThread, 't1');
  });

  it('subscribes to session:event, threads:changed, workspaces:changed, and windows:changed', () => {
    const { adapter, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const sessionEvents: SessionEvent[] = [];
    const rosters: ThreadRoster[] = [];
    const workspaceLists: Workspace[][] = [];
    const windowLists: WindowInfo[][] = [];
    const redockedEvents: RedockEvent[] = [];

    const offSession = client.onSessionEvent((ev) => sessionEvents.push(ev));
    const offThreads = client.onThreadsChanged((r) => rosters.push(r));
    const offWorkspaces = client.onWorkspacesChanged((ws) => workspaceLists.push(ws));
    const offWindows = client.onWindowsChanged((wins) => windowLists.push(wins));
    const offRedocked = client.onWindowRedocked((ev) => redockedEvents.push(ev));

    // Direct and Wails tuple-wrapped payloads
    emit(EVENTS.sessionEvent, {
      seq: 1,
      threadId: 't1',
      timestamp: '2026-12-09T00:00:01Z',
      kind: 'agent_chunk',
      text: 'hi',
    });
    emit(EVENTS.sessionEvent, [
      {
        seq: 2,
        threadId: 't2',
        timestamp: '2026-12-09T00:00:02Z',
        kind: 'tool_call',
        toolCallId: 'tc-1',
        title: 'Read',
        status: 'in_progress',
      },
    ]);
    // Event missing threadId is rejected
    emit(EVENTS.sessionEvent, { seq: 3, kind: 'agent_chunk', text: 'bad' });

    emit(EVENTS.threadsChanged, [{ version: 2, threads: null }]);
    emit(EVENTS.workspacesChanged, [
      [{ id: 'w1', name: 'dir', roots: ['/tmp'], kind: 'directory', pinned: false, repos: null }],
    ]);
    emit(EVENTS.windowsChanged, [
      [
        { id: 'main', kind: 'main', title: 'ApexCode' },
        { id: 'w2', kind: 'detached', title: 'Thread 1 — ApexCode', threadId: 't1' },
      ],
    ]);
    emit(EVENTS.windowRedocked, { threadId: 't1', windowId: 'w2', reason: 'redock' });
    emit(EVENTS.windowRedocked, [{ threadId: 't2', windowId: 'w3', reason: 'closed' }]);
    emit(EVENTS.windowRedocked, { threadId: 't3', windowId: 'w4', reason: 'terminated' });
    // Malformed redock events are ignored
    emit(EVENTS.windowRedocked, { threadId: 't1', windowId: 'w2', reason: 'close' });
    emit(EVENTS.windowRedocked, { threadId: '', windowId: 'w2', reason: 'redock' });

    expect(sessionEvents).toHaveLength(2);
    expect(sessionEvents[0].threadId).toBe('t1');
    expect(sessionEvents[1].threadId).toBe('t2');
    expect(rosters).toEqual([{ version: 2, threads: [] }]);
    expect(workspaceLists).toEqual([
      [{ id: 'w1', name: 'dir', roots: ['/tmp'], kind: 'directory', pinned: false, repos: [] }],
    ]);
    expect(windowLists).toEqual([
      [
        { id: 'main', kind: 'main', title: 'ApexCode' },
        { id: 'w2', kind: 'detached', title: 'Thread 1 — ApexCode', threadId: 't1' },
      ],
    ]);
    expect(redockedEvents).toEqual([
      { threadId: 't1', windowId: 'w2', reason: 'redock' },
      { threadId: 't2', windowId: 'w3', reason: 'closed' },
      { threadId: 't3', windowId: 'w4', reason: 'terminated' },
    ]);

    offSession();
    offThreads();
    offWorkspaces();
    offWindows();
    offRedocked();
    expect(listenerCount(EVENTS.sessionEvent)).toBe(0);
    expect(listenerCount(EVENTS.threadsChanged)).toBe(0);
    expect(listenerCount(EVENTS.workspacesChanged)).toBe(0);
    expect(listenerCount(EVENTS.windowsChanged)).toBe(0);
    expect(listenerCount(EVENTS.windowRedocked)).toBe(0);
  });
});

describe('normalizers & helpers', () => {
  it('handles nil slices, malformed events, harness badges, and error formatting', () => {
    expect(normalizeWindowList(null)).toEqual([]);
    expect(normalizeWindowInfo({ id: 'w1', kind: 'secondary', title: 'Sec', threadId: '' })).toEqual({
      id: 'w1',
      kind: 'secondary',
      title: 'Sec',
    });
    expect(
      normalizeWindowInfo({ id: 'w2', kind: 'detached', title: 'Det', threadId: 't1' }),
    ).toEqual({
      id: 'w2',
      kind: 'detached',
      title: 'Det',
      threadId: 't1',
    });
    expect(normalizeWindowInfo({ id: 'w3', kind: 'popup', title: 'Bad' })).toBeNull();
    expect(normalizeRedockEvent({ threadId: 't1', windowId: 'w2', reason: 'unknown' })).toBeNull();
    expect(normalizeWorkspaceList(null)).toEqual([]);
    expect(normalizeThreadRoster({ version: 1, threads: null })).toEqual({
      version: 1,
      threads: [],
    });
    expect(normalizeSessionEvent({ seq: 1, kind: 'agent_chunk' })).toBeNull();
    expect(normalizeSessionSnapshot(null)).toMatchObject({
      threadId: '',
      workspaceId: '',
      title: '',
      state: 'stopped',
      pendingPermissions: [],
      events: [],
    });

    expect(harnessBadge('agy')).toBe('AGY');
    expect(harnessBadge('claude')).toBe('CLD');
    expect(harnessBadge('codex')).toBe('CDX');
    expect(harnessBadge('gemini')).toBe('GEM');
    expect(formatError(new Error('boom'))).toBe('boom');
    expect(formatError('plain')).toBe('plain');
    expect(formatError({ message: 'workspace in use' })).toBe('workspace in use');
    expect(formatError(null)).toBe('Unexpected backend error');
  });
});
