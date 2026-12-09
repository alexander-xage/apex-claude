import { describe, expect, it, vi } from 'vitest';
import {
  APP_SERVICE_FQN,
  EVENTS,
  METHODS,
  createWailsBackend,
  formatError,
  normalizeWindowList,
  type WailsAdapter,
} from './backend';
import type { WindowInfo, WorkspaceInfo } from './types';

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
  it('uses exact agreed Wails v3 service method FQNs', () => {
    expect(APP_SERVICE_FQN).toBe('apex/app/internal/shell.AppService');
    expect(METHODS.getWorkspaceInfo).toBe('apex/app/internal/shell.AppService.GetWorkspaceInfo');
    expect(METHODS.listWindows).toBe('apex/app/internal/shell.AppService.ListWindows');
    expect(METHODS.spawnSecondaryWindow).toBe(
      'apex/app/internal/shell.AppService.SpawnSecondaryWindow',
    );
    expect(METHODS.focusWindow).toBe('apex/app/internal/shell.AppService.FocusWindow');
    expect(METHODS.closeWindow).toBe('apex/app/internal/shell.AppService.CloseWindow');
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
});

describe('normalizeWindowList', () => {
  it('filters malformed entries and handles non-arrays safely', () => {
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
});

describe('formatError', () => {
  it('formats Error instances, strings, error-like objects, and unknowns', () => {
    expect(formatError(new Error('boom'))).toBe('boom');
    expect(formatError('plain error')).toBe('plain error');
    expect(formatError({ message: 'runtime failure' })).toBe('runtime failure');
    expect(formatError(null)).toBe('Unexpected backend error');
  });
});
