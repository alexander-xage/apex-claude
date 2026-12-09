import { describe, expect, it, vi } from 'vitest';
import {
  APP_SERVICE_FQN,
  EVENTS,
  METHODS,
  SESSION_METHODS,
  SESSION_SERVICE_FQN,
  createWailsBackend,
  formatError,
  normalizeSessionEvent,
  normalizeSessionSnapshot,
  normalizeWindowList,
  type WailsAdapter,
} from './backend';
import type {
  AgentInfo,
  PermissionResponse,
  SessionEvent,
  SessionSnapshot,
  WindowInfo,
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
  it('uses exact agreed Wails v3 service method FQNs for AppService and SessionService', () => {
    expect(APP_SERVICE_FQN).toBe('apex/app/internal/shell.AppService');
    expect(METHODS.getWorkspaceInfo).toBe('apex/app/internal/shell.AppService.GetWorkspaceInfo');
    expect(METHODS.listWindows).toBe('apex/app/internal/shell.AppService.ListWindows');
    expect(METHODS.spawnSecondaryWindow).toBe(
      'apex/app/internal/shell.AppService.SpawnSecondaryWindow',
    );
    expect(METHODS.focusWindow).toBe('apex/app/internal/shell.AppService.FocusWindow');
    expect(METHODS.closeWindow).toBe('apex/app/internal/shell.AppService.CloseWindow');

    expect(SESSION_SERVICE_FQN).toBe('apex/app/internal/shell.SessionService');
    expect(SESSION_METHODS.startSession).toBe('apex/app/internal/shell.SessionService.StartSession');
    expect(SESSION_METHODS.stopSession).toBe('apex/app/internal/shell.SessionService.StopSession');
    expect(SESSION_METHODS.sendPrompt).toBe('apex/app/internal/shell.SessionService.SendPrompt');
    expect(SESSION_METHODS.cancelTurn).toBe('apex/app/internal/shell.SessionService.CancelTurn');
    expect(SESSION_METHODS.respondPermission).toBe(
      'apex/app/internal/shell.SessionService.RespondPermission',
    );
    expect(SESSION_METHODS.getSessionSnapshot).toBe(
      'apex/app/internal/shell.SessionService.GetSessionSnapshot',
    );
    expect(SESSION_METHODS.clearEvents).toBe('apex/app/internal/shell.SessionService.ClearEvents');
    expect(SESSION_METHODS.listAgents).toBe('apex/app/internal/shell.SessionService.ListAgents');
  });

  it('invokes GetWorkspaceInfo and returns apex where fields', async () => {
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
    callByName.mockResolvedValueOnce(expected);

    const client = createWailsBackend(adapter);
    await expect(client.getWorkspaceInfo()).resolves.toEqual(expected);
    expect(callByName).toHaveBeenCalledWith(METHODS.getWorkspaceInfo);
  });

  it('invokes SpawnSecondaryWindow, FocusWindow, CloseWindow, and ListWindows', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const spawned: WindowInfo = { id: 'w1', kind: 'secondary', title: 'Worker w1' };
    const list: WindowInfo[] = [{ id: 'main', kind: 'main', title: 'ApexCode' }, spawned];

    callByName
      .mockResolvedValueOnce(spawned)
      .mockResolvedValueOnce(list)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined);

    const client = createWailsBackend(adapter);
    await expect(client.spawnSecondaryWindow('Worker w1')).resolves.toEqual(spawned);
    await expect(client.listWindows()).resolves.toEqual(list);
    await expect(client.focusWindow('w1')).resolves.toBeUndefined();
    await expect(client.closeWindow('w1')).resolves.toBeUndefined();

    expect(callByName).toHaveBeenNthCalledWith(1, METHODS.spawnSecondaryWindow, 'Worker w1');
    expect(callByName).toHaveBeenNthCalledWith(2, METHODS.listWindows);
    expect(callByName).toHaveBeenNthCalledWith(3, METHODS.focusWindow, 'w1');
    expect(callByName).toHaveBeenNthCalledWith(4, METHODS.closeWindow, 'w1');
  });

  it('invokes all SessionService RPCs with exact contract payloads', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const snapshot: SessionSnapshot = {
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
    const agents: AgentInfo[] = [{ id: 'agy', name: 'Antigravity', available: true }];
    const permResp: PermissionResponse = {
      requestId: 'p1',
      optionId: 'allow_once',
      outcome: 'selected',
    };

    callByName
      .mockResolvedValueOnce(agents)
      .mockResolvedValueOnce(snapshot)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(snapshot)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined);

    const client = createWailsBackend(adapter);
    await expect(client.listAgents()).resolves.toEqual(agents);
    await expect(client.startSession({ harness: 'agy', cwd: '/repo' })).resolves.toEqual(snapshot);
    await expect(client.sendPrompt('hello')).resolves.toBeUndefined();
    await expect(client.respondPermission(permResp)).resolves.toBeUndefined();
    await expect(client.cancelTurn()).resolves.toBeUndefined();
    await expect(client.getSessionSnapshot()).resolves.toEqual(snapshot);
    await expect(client.clearEvents()).resolves.toBeUndefined();
    await expect(client.stopSession()).resolves.toBeUndefined();

    expect(callByName).toHaveBeenNthCalledWith(1, SESSION_METHODS.listAgents);
    expect(callByName).toHaveBeenNthCalledWith(2, SESSION_METHODS.startSession, {
      harness: 'agy',
      cwd: '/repo',
    });
    expect(callByName).toHaveBeenNthCalledWith(3, SESSION_METHODS.sendPrompt, 'hello');
    expect(callByName).toHaveBeenNthCalledWith(4, SESSION_METHODS.respondPermission, permResp);
    expect(callByName).toHaveBeenNthCalledWith(5, SESSION_METHODS.cancelTurn);
    expect(callByName).toHaveBeenNthCalledWith(6, SESSION_METHODS.getSessionSnapshot);
    expect(callByName).toHaveBeenNthCalledWith(7, SESSION_METHODS.clearEvents);
    expect(callByName).toHaveBeenNthCalledWith(8, SESSION_METHODS.stopSession);
  });

  it('propagates backend errors on rejected calls', async () => {
    const { adapter, callByName } = makeMockAdapter();
    callByName.mockRejectedValueOnce(new Error('cannot close main window'));

    const client = createWailsBackend(adapter);
    await expect(client.closeWindow('main')).rejects.toThrow('cannot close main window');
  });

  it('subscribes and unsubscribes cleanly on windows:changed events', () => {
    const { adapter, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);
    const received: WindowInfo[][] = [];

    const off = client.onWindowsChanged((wins) => received.push(wins));
    expect(listenerCount(EVENTS.windowsChanged)).toBe(1);

    const payload: WindowInfo[] = [
      { id: 'main', kind: 'main', title: 'ApexCode' },
      { id: 'w1', kind: 'secondary', title: 'Window w1' },
    ];
    emit(EVENTS.windowsChanged, payload);
    emit(EVENTS.windowsChanged, [payload]);
    expect(received).toEqual([payload, payload]);

    off();
    expect(listenerCount(EVENTS.windowsChanged)).toBe(0);
    emit(EVENTS.windowsChanged, []);
    expect(received).toHaveLength(2);
  });

  it('subscribes, unwraps tuple payloads, filters malformed items, and unsubscribes on session:event', () => {
    const { adapter, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);
    const received: SessionEvent[] = [];

    const off = client.onSessionEvent((ev) => received.push(ev));
    expect(listenerCount(EVENTS.sessionEvent)).toBe(1);

    const direct: SessionEvent = {
      seq: 1,
      timestamp: '2026-12-08T20:00:00Z',
      sessionId: 's1',
      kind: 'agent_chunk',
      text: 'hi',
    };
    const wrapped: SessionEvent = {
      seq: 2,
      timestamp: '2026-12-08T20:00:01Z',
      sessionId: 's1',
      kind: 'tool_call',
      toolCallId: 't1',
      title: 'Read file',
      toolKind: 'read',
      status: 'in_progress',
    };

    emit(EVENTS.sessionEvent, direct);
    emit(EVENTS.sessionEvent, [wrapped]);
    emit(EVENTS.sessionEvent, { invalid: true });
    expect(received).toEqual([direct, wrapped]);

    off();
    expect(listenerCount(EVENTS.sessionEvent)).toBe(0);
    emit(EVENTS.sessionEvent, direct);
    expect(received).toHaveLength(2);
  });
});

describe('normalizers & error formatting', () => {
  it('filters malformed window entries and handles non-arrays safely', () => {
    expect(normalizeWindowList(null)).toEqual([]);
    expect(normalizeWindowList('bad')).toEqual([]);
    expect(
      normalizeWindowList([
        { id: 'main', kind: 'main', title: 'ApexCode' },
        { id: 'bad', kind: 'unknown', title: 'nope' },
        42,
      ]),
    ).toEqual([{ id: 'main', kind: 'main', title: 'ApexCode' }]);
  });

  it('normalizes session events and partial snapshots safely', () => {
    expect(normalizeSessionEvent(null)).toBeNull();
    expect(normalizeSessionEvent({ seq: 'bad', kind: 'clear' })).toBeNull();
    expect(normalizeSessionSnapshot(null)).toEqual({
      sessionId: '',
      state: 'stopped',
      harness: '',
      model: '',
      branch: '',
      cwd: '',
      permissionMode: '',
      error: '',
      lastSeq: 0,
      truncated: false,
      pendingPermissions: [],
      events: [],
    });
  });

  it('formats Error instances, strings, error-like objects, and unknowns', () => {
    expect(formatError(new Error('boom'))).toBe('boom');
    expect(formatError('plain error')).toBe('plain error');
    expect(formatError({ message: 'runtime failure' })).toBe('runtime failure');
    expect(formatError(null)).toBe('Unexpected backend error');
  });
});
