import { describe, expect, it, vi } from 'vitest';
import {
  APEX_METHODS,
  APEX_SERVICE_FQN,
  APP_SERVICE_FQN,
  BROWSER_METHODS,
  BROWSER_SERVICE_FQN,
  EVENT_AGY_SWARM_CHANGED,
  EVENT_BROWSER_CHANGED,
  EVENT_BROWSER_CONFIG_CHANGED,
  EVENT_BROWSER_HUMAN_REQUIRED,
  EVENT_BROWSER_OPEN,
  EVENT_ENVIRONMENT_CHANGED,
  EVENT_VAULT_CHANGED,
  EVENT_VAULT_CONFIG_CHANGED,
  EVENT_VAULT_REQUESTS_CHANGED,
  EVENT_VOICE_STATUS,
  EVENTS,
  ENV_METHODS,
  ENV_SERVICE_FQN,
  METHODS,
  SESSION_METHODS,
  SESSION_SERVICE_FQN,
  VAULT_METHODS,
  VAULT_SERVICE_FQN,
  VOICE_METHODS,
  VOICE_SERVICE_FQN,
  WORKSPACE_METHODS,
  WORKSPACE_SERVICE_FQN,
  createBackend,
  createLoopbackEventSubscriber,
  createMockEnvAdapter,
  createWailsBackend,
  formatError,
  harnessBadge,
  normalizeAgySwarmLogEntryList,
  normalizeAgySwarmSnapshot,
  normalizeAgySwarmSnapshotList,
  normalizeApexChangedEvent,
  normalizeBrowserTabInfo,
  normalizeEnvironmentProbeResult,
  normalizeEnvironmentStatus,
  normalizeHarnessHealthList,
  normalizeHelperBootstrapResult,
  normalizeHelperBundleInfo,
  normalizeMergeWorkerResult,
  normalizeOffloadApexStateResult,
  normalizeOnboardProjectResult,
  normalizeProjectConfig,
  normalizeProjectConfigSnapshot,
  normalizeProjectInspection,
  normalizeProjectSandboxConfig,
  normalizeRedockEvent,
  normalizeRelocateWorkspaceResult,
  normalizeRepoOverview,
  normalizeSandboxCapabilities,
  normalizeSessionEvent,
  normalizeSessionSnapshot,
  normalizeSkillListResult,
  normalizeThreadInfo,
  normalizeThreadRoster,
  normalizeUIPrefs,
  normalizeUIState,
  normalizeVaultCredentialDetail,
  normalizeVaultCredentialSummary,
  normalizeVaultStatus,
  normalizeWindowInfo,
  normalizeWindowList,
  normalizeWorkerDiff,
  normalizeWorkerListResult,
  normalizeWorkspace,
  normalizeWorkspaceList,
  parseApexError,
  rpcCall,
  type WailsAdapter,
} from './backend';
import type {
  AgentInfo,
  ApexChangedEvent,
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
    expect(SESSION_METHODS.setUltracode).toBe('apex/app/internal/shell.SessionService.SetUltracode');
    expect(SESSION_METHODS.runShellCommand).toBe(
      'apex/app/internal/shell.SessionService.RunShellCommand',
    );
    expect(SESSION_METHODS.cancelShellCommand).toBe(
      'apex/app/internal/shell.SessionService.CancelShellCommand',
    );
    expect(SESSION_METHODS.getThreadSnapshot).toBe(
      'apex/app/internal/shell.SessionService.GetThreadSnapshot',
    );
    expect(SESSION_METHODS.loadThreadHistory).toBe(
      'apex/app/internal/shell.SessionService.LoadThreadHistory',
    );
    expect(SESSION_METHODS.getAgySwarm).toBe(
      'apex/app/internal/shell.SessionService.GetAgySwarm',
    );
    expect(SESSION_METHODS.listAgySwarms).toBe(
      'apex/app/internal/shell.SessionService.ListAgySwarms',
    );
    expect(SESSION_METHODS.getAgySwarmMemberLog).toBe(
      'apex/app/internal/shell.SessionService.GetAgySwarmMemberLog',
    );

    expect(EVENT_AGY_SWARM_CHANGED).toBe('swarm:changed');
    expect(EVENTS.swarmChanged).toBe('swarm:changed');

    expect(EVENTS.windowsChanged).toBe('windows:changed');
    expect(EVENTS.windowRedocked).toBe('window:redocked');
    expect(EVENTS.sessionEvent).toBe('session:event');
    expect(EVENTS.threadsChanged).toBe('threads:changed');
    expect(EVENTS.workspacesChanged).toBe('workspaces:changed');
    expect(EVENTS.apexChanged).toBe('apex:changed');

    expect(APEX_SERVICE_FQN).toBe('apex/app/internal/shell.ApexService');
    expect(APEX_METHODS.getRepoOverview).toBe('apex/app/internal/shell.ApexService.GetRepoOverview');
    expect(APEX_METHODS.listLedgerItems).toBe('apex/app/internal/shell.ApexService.ListLedgerItems');
    expect(APEX_METHODS.getLedgerItem).toBe('apex/app/internal/shell.ApexService.GetLedgerItem');
    expect(APEX_METHODS.addLedgerItem).toBe('apex/app/internal/shell.ApexService.AddLedgerItem');
    expect(APEX_METHODS.startLedgerItem).toBe('apex/app/internal/shell.ApexService.StartLedgerItem');
    expect(APEX_METHODS.closeLedgerItem).toBe('apex/app/internal/shell.ApexService.CloseLedgerItem');
    expect(APEX_METHODS.reopenLedgerItem).toBe(
      'apex/app/internal/shell.ApexService.ReopenLedgerItem',
    );
    expect(APEX_METHODS.retitleLedgerItem).toBe(
      'apex/app/internal/shell.ApexService.RetitleLedgerItem',
    );
    expect(APEX_METHODS.listWorkers).toBe('apex/app/internal/shell.ApexService.ListWorkers');
    expect(APEX_METHODS.getWorker).toBe('apex/app/internal/shell.ApexService.GetWorker');
    expect(APEX_METHODS.spawnWorker).toBe('apex/app/internal/shell.ApexService.SpawnWorker');
    expect(APEX_METHODS.getWorkerDiff).toBe('apex/app/internal/shell.ApexService.GetWorkerDiff');
    expect(APEX_METHODS.mergeWorker).toBe('apex/app/internal/shell.ApexService.MergeWorker');
    expect(APEX_METHODS.removeWorker).toBe('apex/app/internal/shell.ApexService.RemoveWorker');
    expect(APEX_METHODS.pruneWorkers).toBe('apex/app/internal/shell.ApexService.PruneWorkers');
    expect(APEX_METHODS.listSkills).toBe('apex/app/internal/shell.ApexService.ListSkills');
    expect(APEX_METHODS.getSkill).toBe('apex/app/internal/shell.ApexService.GetSkill');
    expect(APEX_METHODS.watchRepo).toBe('apex/app/internal/shell.ApexService.WatchRepo');
    expect(APEX_METHODS.unwatchRepo).toBe('apex/app/internal/shell.ApexService.UnwatchRepo');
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
      .mockResolvedValueOnce(undefined)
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
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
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

  it('invokes all CP4 ApexService RPCs and subscribes to apex:changed', async () => {
    const { adapter, callByName, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const overviewRaw = {
      root: '/work/repo',
      name: 'repo',
      isGit: true,
      branch: 'feat/apexcode',
      hasApex: true,
      layout: 'apex',
      statePath: '/work/repo/.apex',
      workersEnabled: true,
      agents: [
        {
          agent: 'main',
          layout: 'apex',
          dir: '/work/repo/.apex/ledger/main',
          perTicket: false,
          concurrent: false,
          ticket: '',
          counts: { open: 2, inProgress: 1, closed: 4 },
        },
      ],
      gitPolicy: {
        path: '/work/repo/.apex/git.md',
        exists: true,
        rows: [{ key: 'Worker merge', value: 'on request' }],
        workerMerge: 'on-request',
        conventional: true,
        markdown: '# Git',
      },
      tiers: {
        path: '/work/repo/.apex/tiers.md',
        exists: true,
        tables: [{ heading: 'Tiers', columns: ['Tier', 'Model'], rows: [['fast', 'haiku']] }],
        knownTiers: ['fast', 'standard'],
        markdown: '# Tiers',
      },
    };

    const itemDetail = {
      id: 5,
      title: 'CP4 environment',
      kind: 'task',
      status: 'open',
      created: '2026-12-09',
      agent: 'main',
      path: '/work/repo/.apex/ledger/main/005.md',
      body: '## Goal\nShip CP4',
    };

    const workerRaw = {
      id: '001',
      slug: 'auth-fix',
      state: 'active',
      branch: 'worker/001-auth-fix',
      base: 'feat/apexcode',
      baseSha: 'abc123',
      skills: ['go-dev'],
      item: '005',
      created: '2026-12-09T00:00:00Z',
      external: false,
      worktreePath: '/work/repo/.apex/workers/001',
      worktreeState: 'ok',
      head: 'def456',
      dirty: 0,
      ahead: 2,
      behind: 0,
    };

    callByName
      .mockResolvedValueOnce(overviewRaw)
      .mockResolvedValueOnce({
        root: '/work/repo',
        agent: 'main',
        dir: '/work/repo/.apex/ledger/main',
        ticket: '',
        items: [itemDetail],
        counts: { open: 1, inProgress: 0, closed: 0 },
      })
      .mockResolvedValueOnce(itemDetail)
      .mockResolvedValueOnce(itemDetail)
      .mockResolvedValueOnce({ ...itemDetail, status: 'in-progress' })
      .mockResolvedValueOnce({ ...itemDetail, status: 'closed', reason: 'done: shipped' })
      .mockResolvedValueOnce({ ...itemDetail, status: 'open' })
      .mockResolvedValueOnce({ ...itemDetail, title: 'Renamed' })
      .mockResolvedValueOnce({
        root: '/work/repo',
        enabled: true,
        workers: [workerRaw],
        counts: { active: 1, merged: 0, removed: 0 },
      })
      .mockResolvedValueOnce(workerRaw)
      .mockResolvedValueOnce(workerRaw)
      .mockResolvedValueOnce({
        worker: workerRaw,
        from: 'abc123',
        to: 'def456',
        files: [{ path: 'a.go', status: 'M', additions: 3, deletions: 1, binary: false }],
        diff: 'diff --git a/a.go b/a.go\n@@ -1 +1 @@\n-old\n+new\n',
        diffBytes: 48,
        truncated: false,
        filesTruncated: false,
        workingTree: { files: null, diff: '', truncated: false },
      })
      .mockResolvedValueOnce({
        merged: false,
        conflict: true,
        conflictFiles: ['a.go', 'b.go'],
        policy: overviewRaw.gitPolicy,
      })
      .mockResolvedValueOnce({ ...workerRaw, state: 'removed' })
      .mockResolvedValueOnce({ removed: ['002'], skipped: null })
      .mockResolvedValueOnce({
        skills: [
          {
            name: 'go-dev',
            ref: 'go-dev',
            description: 'Go helper',
            kind: 'worker-skill',
            tier: 'standard',
            tags: ['go'],
            triggers: null,
            inputs: null,
            outputs: null,
            verify: null,
            requires: null,
            path: '/work/repo/.agents/skills/go-dev/SKILL.md',
            source: 'repo',
            domain: '',
            shadows: null,
            issues: null,
          },
        ],
        warnings: null,
      })
      .mockResolvedValueOnce({
        name: 'go-dev',
        ref: 'go-dev',
        description: 'Go helper',
        kind: 'worker-skill',
        source: 'repo',
        body: '# Go Dev',
      })
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined);

    const overview = await client.getRepoOverview('/work/repo');
    expect(overview.root).toBe('/work/repo');
    expect(overview.gitPolicy.conventional).toBe(true);
    expect(overview.tiers.tables).toHaveLength(1);

    const list = await client.listLedgerItems('/work/repo', 'main');
    expect(list.items).toHaveLength(1);
    await expect(client.getLedgerItem('/work/repo', 'main', 5)).resolves.toMatchObject({ id: 5 });
    await expect(
      client.addLedgerItem('/work/repo', 'main', 'task', 'CP4 environment'),
    ).resolves.toMatchObject({ id: 5 });
    await expect(client.startLedgerItem('/work/repo', 'main', 5)).resolves.toMatchObject({
      status: 'in-progress',
    });
    await expect(
      client.closeLedgerItem('/work/repo', 'main', 5, 'done: shipped'),
    ).resolves.toMatchObject({ status: 'closed', reason: 'done: shipped' });
    await expect(client.reopenLedgerItem('/work/repo', 'main', 5)).resolves.toMatchObject({
      status: 'open',
    });
    await expect(
      client.retitleLedgerItem('/work/repo', 'main', 5, 'Renamed'),
    ).resolves.toMatchObject({ title: 'Renamed' });

    const workers = await client.listWorkers('/work/repo', ['active']);
    expect(workers.workers[0].id).toBe('001');
    await expect(client.getWorker('/work/repo', '001')).resolves.toMatchObject({ id: '001' });
    await expect(
      client.spawnWorker({ repoPath: '/work/repo', slug: 'auth-fix', skills: ['go-dev'], item: '005' }),
    ).resolves.toMatchObject({ id: '001' });
    const diff = await client.getWorkerDiff('/work/repo', '001');
    expect(diff.files).toHaveLength(1);
    expect(diff.workingTree.files).toEqual([]);

    const mergeRes = await client.mergeWorker({
      repoPath: '/work/repo',
      id: '001',
      message: 'feat(auth-fix): merge worker 001',
    });
    expect(mergeRes.conflict).toBe(true);
    expect(mergeRes.conflictFiles).toEqual(['a.go', 'b.go']);

    await expect(
      client.removeWorker({ repoPath: '/work/repo', id: '001', force: true, purge: false }),
    ).resolves.toMatchObject({ state: 'removed' });
    await expect(client.pruneWorkers('/work/repo')).resolves.toEqual({
      removed: ['002'],
      skipped: [],
    });

    const skills = await client.listSkills('/work/repo', 'go', 25);
    expect(skills.skills[0].ref).toBe('go-dev');
    expect(skills.warnings).toEqual([]);
    await expect(client.getSkill('/work/repo', 'go-dev')).resolves.toMatchObject({
      body: '# Go Dev',
    });

    await client.watchRepo('/work/repo');
    await client.unwatchRepo('/work/repo');

    expect(callByName).toHaveBeenCalledWith(APEX_METHODS.listWorkers, '/work/repo', ['active']);
    expect(callByName).toHaveBeenCalledWith(APEX_METHODS.listSkills, '/work/repo', 'go', 25);
    expect(callByName).toHaveBeenCalledWith(APEX_METHODS.watchRepo, '/work/repo');
    expect(callByName).toHaveBeenCalledWith(APEX_METHODS.unwatchRepo, '/work/repo');

    // Event subscription for apex:changed
    const apexEvents: ApexChangedEvent[] = [];
    const offApex = client.onApexChanged((ev) => apexEvents.push(ev));
    emit(EVENTS.apexChanged, { repoPath: '/work/repo', scope: 'ledger' });
    emit(EVENTS.apexChanged, [{ repoPath: '/work/repo', scope: 'workers' }]);
    emit(EVENTS.apexChanged, { repoPath: '/work/repo', scope: 'invalid' });
    emit(EVENTS.apexChanged, { repoPath: '', scope: 'all' });

    expect(apexEvents).toEqual([
      { repoPath: '/work/repo', scope: 'ledger' },
      { repoPath: '/work/repo', scope: 'workers' },
    ]);
    offApex();
    expect(listenerCount(EVENTS.apexChanged)).toBe(0);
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
    expect(formatError(new Error('boom'))).toBe('boom');
    expect(formatError('plain')).toBe('plain');
    expect(formatError({ message: 'workspace in use' })).toBe('workspace in use');
    expect(formatError(null)).toBe('Unexpected backend error');

    // CP4 error parsing & nil-slice normalizers
    expect(parseApexError(new Error('[workers-disabled] workers not enabled'))).toEqual({
      code: 'workers-disabled',
      message: 'workers not enabled',
      raw: '[workers-disabled] workers not enabled',
    });
    expect(parseApexError('[policy] Conventional Commits required')).toEqual({
      code: 'policy',
      message: 'Conventional Commits required',
      raw: '[policy] Conventional Commits required',
    });
    expect(parseApexError('[unknown-code] something')).toEqual({
      code: null,
      message: '[unknown-code] something',
      raw: '[unknown-code] something',
    });
    expect(normalizeApexChangedEvent(null)).toBeNull();
    expect(normalizeRepoOverview(null)).toMatchObject({
      root: '',
      isGit: false,
      hasApex: false,
      workersEnabled: false,
      agents: [],
    });
    expect(normalizeWorkerListResult({ enabled: false, workers: null })).toMatchObject({
      enabled: false,
      workers: [],
    });
    expect(normalizeWorkerDiff(null)).toMatchObject({
      files: [],
      diff: '',
      workingTree: { files: [], diff: '', truncated: false },
    });
    expect(normalizeMergeWorkerResult({ conflict: true, conflictFiles: null })).toMatchObject({
      merged: false,
      conflict: true,
      conflictFiles: [],
    });
    expect(normalizeSkillListResult({ skills: null, warnings: null })).toEqual({
      skills: [],
      warnings: [],
    });

    // CP5 ThreadInfo, SessionSnapshot, and a2a_message SessionEvent normalizers
    const cp5Roster = normalizeThreadRoster({
      version: 5,
      threads: [
        {
          threadId: 't1',
          title: 'Orchestrator',
          workspaceId: 'ws-1',
          harness: 'agy',
          cwd: '/repo',
          branch: 'feat/apexcode',
          state: 'idle',
          sessionId: 's1',
          model: 'pro',
          error: '',
          createdAt: '2026-12-09T00:00:00Z',
          role: 'orchestrator',
        },
        {
          threadId: 't2',
          title: 'w001 mcp',
          workspaceId: 'ws-1',
          harness: 'claude',
          cwd: '/repo/.apex/workers/001',
          branch: 'apex/worker-001',
          state: 'running',
          sessionId: 's2',
          model: '',
          error: '',
          createdAt: '2026-12-09T00:01:00Z',
          parentThreadId: 't1',
          workerId: '001',
          workerRepoPath: '/repo',
          role: 'worker',
        },
      ],
    });
    expect(cp5Roster?.threads[0].role).toBe('orchestrator');
    expect(cp5Roster?.threads[0].parentThreadId).toBeUndefined();
    expect(cp5Roster?.threads[1]).toMatchObject({
      parentThreadId: 't1',
      workerId: '001',
      workerRepoPath: '/repo',
      role: 'worker',
    });

    const a2aEv = normalizeSessionEvent([
      {
        seq: 9,
        timestamp: '2026-12-09T00:02:00Z',
        threadId: 't1',
        kind: 'a2a_message',
        a2aFrom: 'w001 mcp',
        a2aFromThreadId: 't2',
        a2aTo: 'Orchestrator',
        a2aToThreadId: 't1',
        a2aDirection: 'incoming',
        a2aSummary: 'Worker 001 completed',
        a2aBody: 'All tests passed.',
      },
    ]);
    expect(a2aEv).toMatchObject({
      seq: 9,
      kind: 'a2a_message',
      a2aFrom: 'w001 mcp',
      a2aFromThreadId: 't2',
      a2aTo: 'Orchestrator',
      a2aToThreadId: 't1',
      a2aDirection: 'incoming',
      a2aSummary: 'Worker 001 completed',
      a2aBody: 'All tests passed.',
    });

    // Invalid a2aDirection value is sanitized to undefined.
    const badDirEv = normalizeSessionEvent({
      seq: 10,
      timestamp: '2026-12-09T00:02:01Z',
      threadId: 't1',
      kind: 'a2a_message',
      a2aFrom: 'peer',
      a2aDirection: 'sideways',
      a2aBody: 'hello',
    });
    expect(badDirEv?.a2aDirection).toBeUndefined();

    const cp5Snap = normalizeSessionSnapshot({
      threadId: 't2',
      workspaceId: 'ws-1',
      title: 'w001 mcp',
      state: 'running',
      parentThreadId: 't1',
      workerId: '001',
      workerRepoPath: '/repo',
      role: 'worker',
      lastSeq: 9,
      events: [a2aEv],
    });
    expect(cp5Snap).toMatchObject({
      parentThreadId: 't1',
      workerId: '001',
      workerRepoPath: '/repo',
      role: 'worker',
    });
    expect(cp5Snap.events).toHaveLength(1);
    expect(cp5Snap.events[0].kind).toBe('a2a_message');
  });

  it('wires CP6 persistence, resume, harness health RPCs, and ui:prefs-changed event contract', async () => {
    expect(METHODS.getUIState).toBe('apex/app/internal/shell.AppService.GetUIState');
    expect(METHODS.saveLayout).toBe('apex/app/internal/shell.AppService.SaveLayout');
    expect(METHODS.saveWindowLayout).toBe('apex/app/internal/shell.AppService.SaveWindowLayout');
    expect(METHODS.saveUIPrefs).toBe('apex/app/internal/shell.AppService.SaveUIPrefs');
    expect(WORKSPACE_METHODS.setActiveWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.SetActiveWorkspace',
    );
    expect(WORKSPACE_METHODS.getActiveWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.GetActiveWorkspace',
    );
    expect(SESSION_METHODS.resumeThread).toBe('apex/app/internal/shell.SessionService.ResumeThread');
    expect(SESSION_METHODS.checkHarnessHealth).toBe(
      'apex/app/internal/shell.SessionService.CheckHarnessHealth',
    );
    expect(EVENTS.uiPrefsChanged).toBe('ui:prefs-changed');

    const { adapter, callByName, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    callByName
      .mockResolvedValueOnce({
        activeWorkspaceId: 'w2',
        layoutJson: '{"root":{"kind":"leaf","id":"p1","tabs":["t1"],"activeTabId":"t1"}}',
        prefs: { theme: 'high-contrast', fontSize: 15 },
      })
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce('w2')
      .mockResolvedValueOnce({
        threadId: 't1',
        title: 'Orchestrator',
        workspaceId: 'w2',
        harness: 'agy',
        cwd: '/repo',
        branch: 'feat/apexcode',
        state: 'starting',
        sessionId: '',
        model: '',
        error: '',
        createdAt: '2026-12-09T00:00:00Z',
      })
      .mockResolvedValueOnce([
        {
          id: 'agy',
          name: 'Antigravity',
          badge: 'AGY',
          status: 'ready',
          path: '/usr/local/bin/agy',
          version: '1.2.3',
          detail: 'authenticated',
        },
        {
          id: 'claude',
          name: 'Claude',
          badge: 'CLD',
          status: 'auth-needed',
          path: '/usr/local/bin/claude-agent-acp',
          version: '0.9.0',
          detail: 'ANTHROPIC_API_KEY not set',
        },
      ]);

    const ui = await client.getUIState();
    expect(ui).toEqual({
      activeWorkspaceId: 'w2',
      layoutJson: '{"root":{"kind":"leaf","id":"p1","tabs":["t1"],"activeTabId":"t1"}}',
      prefs: expect.objectContaining({ theme: 'high-contrast', fontSize: 15, uiScale: 1 }),
    });

    await client.saveLayout('{"root":{}}');
    await client.saveUIPrefs({ theme: 'light-tui', fontSize: 22, uiScale: 3.0 }); // clamped to 18 & 2.5
    await client.setActiveWorkspace('w2');
    await expect(client.getActiveWorkspace()).resolves.toBe('w2');
    const resumed = await client.resumeThread('t1');
    expect(resumed.threadId).toBe('t1');
    expect(resumed.state).toBe('starting');

    const health = await client.checkHarnessHealth();
    expect(health).toHaveLength(2);
    expect(health[0]).toMatchObject({ id: 'agy', status: 'ready', version: '1.2.3' });
    expect(health[1]).toMatchObject({ id: 'claude', status: 'auth-needed' });

    expect(callByName).toHaveBeenNthCalledWith(1, METHODS.getUIState);
    expect(callByName).toHaveBeenNthCalledWith(2, METHODS.saveLayout, '{"root":{}}');
    expect(callByName).toHaveBeenNthCalledWith(
      3,
      METHODS.saveUIPrefs,
      expect.objectContaining({
        theme: 'light-tui',
        fontSize: 18,
        uiScale: 2.5,
      }),
    );
    expect(callByName).toHaveBeenNthCalledWith(4, WORKSPACE_METHODS.setActiveWorkspace, 'w2');
    expect(callByName).toHaveBeenNthCalledWith(5, WORKSPACE_METHODS.getActiveWorkspace);
    expect(callByName).toHaveBeenNthCalledWith(6, SESSION_METHODS.resumeThread, 't1');
    expect(callByName).toHaveBeenNthCalledWith(7, SESSION_METHODS.checkHarnessHealth);

    // Event subscription for ui:prefs-changed
    const received: unknown[] = [];
    const off = client.onUIPrefsChanged((prefs) => received.push(prefs));
    expect(listenerCount(EVENTS.uiPrefsChanged)).toBe(1);
    emit(EVENTS.uiPrefsChanged, [{ theme: 'light-tui', fontSize: 14, uiScale: 1.5 }]);
    expect(received).toEqual([
      expect.objectContaining({ theme: 'light-tui', fontSize: 14, uiScale: 1.5 }),
    ]);
    off();
    expect(listenerCount(EVENTS.uiPrefsChanged)).toBe(0);

    // Normalizer sanitization edge cases
    expect(normalizeUIPrefs({ theme: 'unknown', fontSize: 4, uiScale: 0.2 })).toMatchObject({
      theme: 'dark-tui',
      fontSize: 11,
      uiScale: 0.75,
    });
    expect(normalizeUIState(null)).toEqual({
      activeWorkspaceId: '',
      layoutJson: '',
      prefs: expect.objectContaining({ theme: 'dark-tui', fontSize: 13, uiScale: 1 }),
    });
    expect(
      normalizeHarnessHealthList([[{ id: 'codex', name: 'Codex', status: 'weird', detail: 'x' }]]),
    ).toEqual([
      {
        id: 'codex',
        name: 'Codex',
        badge: 'CDX',
        status: 'error',
        path: '',
        version: '',
        detail: 'x',
      },
    ]);
  });

  it('normalizes CP7 crash recovery fields on ThreadInfo, SessionSnapshot, and state events', () => {
    const roster = normalizeThreadRoster({
      version: 9,
      threads: [
        {
          threadId: 't1',
          title: 'Recovering',
          workspaceId: 'w1',
          harness: 'agy',
          cwd: '/repo',
          branch: 'main',
          state: 'error',
          sessionId: '',
          model: '',
          error: 'exit status 1',
          createdAt: '2026-12-09T00:00:00Z',
          recovering: true,
          crashCount: 2,
        },
        {
          threadId: 't2',
          title: 'Healthy',
          workspaceId: 'w1',
          harness: 'agy',
          cwd: '/repo',
          branch: 'main',
          state: 'idle',
          sessionId: 's2',
          model: '',
          error: '',
          createdAt: '2026-12-09T00:00:00Z',
          recovering: false,
          crashCount: 0,
        },
      ],
    });
    expect(roster?.threads[0]).toMatchObject({ recovering: true, crashCount: 2 });
    expect(roster?.threads[1].recovering).toBeUndefined();
    expect(roster?.threads[1].crashCount).toBeUndefined();

    const snap = normalizeSessionSnapshot({
      threadId: 't1',
      state: 'error',
      recovering: true,
      crashCount: 3,
      events: [],
    });
    expect(snap.recovering).toBe(true);
    expect(snap.crashCount).toBe(3);

    const healthySnap = normalizeSessionSnapshot({
      threadId: 't2',
      state: 'idle',
      recovering: false,
      crashCount: -1,
      events: [],
    });
    expect(healthySnap.recovering).toBeUndefined();
    expect(healthySnap.crashCount).toBeUndefined();

    const recState = normalizeSessionEvent({
      seq: 12,
      threadId: 't1',
      timestamp: '2026-12-09T00:00:00Z',
      kind: 'state',
      state: 'starting',
      recovering: true,
      crashCount: 1,
    });
    expect(recState).toMatchObject({ kind: 'state', recovering: true, crashCount: 1 });

    const cleanState = normalizeSessionEvent({
      seq: 13,
      threadId: 't1',
      timestamp: '2026-12-09T00:00:01Z',
      kind: 'state',
      state: 'idle',
      recovering: false,
      crashCount: 0,
    });
    expect(cleanState?.recovering).toBeUndefined();
    expect(cleanState?.crashCount).toBeUndefined();
  });

  it('calls ArchiveThread / UnarchiveThread and normalizes lifecycle fields', async () => {
    const callByName = vi.fn().mockImplementation(async (method: string) => {
      if (method === SESSION_METHODS.unarchiveThread) {
        return {
          threadId: 't5',
          title: 'Scratch Note',
          titleSource: 'user',
          workspaceId: '',
          scratch: true,
          harness: 'claude',
          accountId: 'acc-1',
          cwd: '/tmp/scratch/t5',
          branch: '',
          state: 'stopped',
          archived: false,
          sessionId: '',
          model: 'claude-sonnet-4-6',
          effort: 'high',
          error: '',
          createdAt: '2026-12-10T00:00:00Z',
          lastActiveAt: '2026-12-10T01:00:00Z',
        };
      }
      return undefined;
    });
    const client = createWailsBackend({
      callByName,
      onEvent: vi.fn(() => () => {}),
    });

    await expect(client.archiveThread('t5')).resolves.toBeUndefined();
    expect(callByName).toHaveBeenCalledWith(SESSION_METHODS.archiveThread, 't5');

    const restored = await client.unarchiveThread('t5');
    expect(callByName).toHaveBeenCalledWith(SESSION_METHODS.unarchiveThread, 't5');
    expect(restored).toMatchObject({
      threadId: 't5',
      title: 'Scratch Note',
      titleSource: 'user',
      scratch: true,
      accountId: 'acc-1',
      effort: 'high',
      lastActiveAt: '2026-12-10T01:00:00Z',
    });
    expect(restored.archived).toBeUndefined();
  });

  it('calls GetAgySwarm, ListAgySwarms, GetAgySwarmMemberLog and subscribes to swarm:changed', async () => {
    const { adapter, callByName, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const rawSnap = {
      threadId: 't-agy-1',
      sessionId: 'sess-1',
      swarmId: 'sw-1',
      exists: true,
      title: 'Ledger 104 Swarm',
      live: true,
      workingCount: 2,
      waitingCount: 1,
      stoppedCount: 0,
      killedCount: 0,
      postCount: 1,
      members: null,
      posts: [{ seq: 1, agent: 'coordinator', text: 'go', mentions: null }],
    };

    callByName
      .mockResolvedValueOnce(rawSnap)
      .mockResolvedValueOnce([rawSnap])
      .mockResolvedValueOnce([{ stepIndex: 3, type: 'tool', toolNames: null }]);

    const snap = await client.getAgySwarm('t-agy-1');
    expect(callByName).toHaveBeenCalledWith(SESSION_METHODS.getAgySwarm, 't-agy-1');
    expect(snap.members).toEqual([]);
    expect(snap.posts).toHaveLength(1);
    expect(snap.posts[0].mentions).toEqual([]);

    const list = await client.listAgySwarms();
    expect(callByName).toHaveBeenCalledWith(SESSION_METHODS.listAgySwarms);
    expect(list).toHaveLength(1);

    const log = await client.getAgySwarmMemberLog('t-agy-1', 'worker-1');
    expect(callByName).toHaveBeenCalledWith(
      SESSION_METHODS.getAgySwarmMemberLog,
      't-agy-1',
      'worker-1',
    );
    expect(log).toEqual([{ stepIndex: 3, type: 'tool', toolNames: [] }]);

    expect(normalizeAgySwarmSnapshot(null)).toMatchObject({
      threadId: '',
      exists: false,
      members: [],
      posts: [],
    });
    expect(normalizeAgySwarmSnapshotList(null)).toEqual([]);
    expect(normalizeAgySwarmLogEntryList(null)).toEqual([]);

    const received: string[] = [];
    const off = client.onAgySwarmChanged((s) => received.push(s.threadId));
    emit(EVENT_AGY_SWARM_CHANGED, [rawSnap]);
    emit(EVENT_AGY_SWARM_CHANGED, { threadId: '', exists: false });
    expect(received).toEqual(['t-agy-1']);
    off();
    expect(listenerCount(EVENT_AGY_SWARM_CHANGED)).toBe(0);
  });

  it('uses exact VaultService FQNs/events, preserves 1-element lists, and subscribes to vault events', async () => {
    expect(VAULT_SERVICE_FQN).toBe('apex/app/internal/shell.VaultService');
    expect(VAULT_METHODS.listCredentials).toBe('apex/app/internal/shell.VaultService.ListCredentials');
    expect(VAULT_METHODS.revealCredential).toBe(
      'apex/app/internal/shell.VaultService.RevealCredential',
    );
    expect(VAULT_METHODS.saveCredential).toBe('apex/app/internal/shell.VaultService.SaveCredential');
    expect(VAULT_METHODS.deleteCredential).toBe(
      'apex/app/internal/shell.VaultService.DeleteCredential',
    );
    expect(VAULT_METHODS.parseOTPAuthURI).toBe(
      'apex/app/internal/shell.VaultService.ParseOTPAuthURI',
    );
    expect(VAULT_METHODS.getLiveAuthCode).toBe(
      'apex/app/internal/shell.VaultService.GetLiveAuthCode',
    );
    expect(VAULT_METHODS.listAudit).toBe('apex/app/internal/shell.VaultService.ListAudit');
    expect(VAULT_METHODS.getVaultStatus).toBe('apex/app/internal/shell.VaultService.GetVaultStatus');
    expect(VAULT_METHODS.getVaultMCPStatus).toBe(
      'apex/app/internal/shell.VaultService.GetVaultMCPStatus',
    );
    expect(VAULT_METHODS.updateVaultMCPConfig).toBe(
      'apex/app/internal/shell.VaultService.UpdateVaultMCPConfig',
    );
    expect(VAULT_METHODS.rotateExternalToken).toBe(
      'apex/app/internal/shell.VaultService.RotateExternalToken',
    );
    expect(EVENT_VAULT_CHANGED).toBe('vault:changed');
    expect(EVENT_VAULT_CONFIG_CHANGED).toBe('vault:config-changed');
    expect(EVENTS.vaultChanged).toBe('vault:changed');
    expect(EVENTS.vaultConfigChanged).toBe('vault:config-changed');

    const { adapter, callByName, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const oneSecret = {
      id: 'cred-1',
      name: 'Stripe Key',
      kind: 'secret',
      scope: 'global',
      envTag: 'prod',
      envVar: 'STRIPE_API_KEY',
      autoInjectShell: true,
      hasSecret: true,
      createdAt: '2026-12-18T00:00:00Z',
      updatedAt: '2026-12-18T00:00:00Z',
    };
    const revealedSecret = { ...oneSecret, value: 'sk_live_test_1234' };
    const otpParams = {
      issuer: 'GitHub',
      account: 'dev@example.com',
      seed: 'JBSWY3DPEHPK3PXP',
      digits: 6,
      period: 30,
      algorithm: 'SHA1',
    };
    const liveCode = {
      credentialId: 'cred-2fa',
      name: 'GitHub 2FA',
      issuer: 'GitHub',
      account: 'dev@example.com',
      code: '123456',
      expiresInSeconds: 19,
      period: 30,
    };
    const oneAudit = {
      id: 'aud-1',
      timestamp: '2026-12-18T01:00:00Z',
      action: 'vault_run',
      outcome: 'ok',
      caller: 't1',
      credentialName: 'Stripe Key',
      scrubbedCount: 1,
    };
    const vaultStatus = {
      initialized: true,
      storageBackend: 'macOS Keychain',
      credentialCount: 1,
      secretCount: 1,
      passwordCount: 0,
      authCodeCount: 0,
    };
    const mcpStatus = {
      internalEnabled: true,
      internalUrl: 'http://127.0.0.1:54321/mcp',
      externalEnabled: true,
      externalPort: 18790,
      externalUrl: 'http://127.0.0.1:18790/mcp',
      externalToken: 'tok_abc123',
      externalRunning: true,
      browserInternalEnabled: false,
      browserExternalEnabled: false,
    };

    callByName
      .mockResolvedValueOnce([oneSecret]) // 1-element list must NOT be unwrapped
      .mockResolvedValueOnce(revealedSecret)
      .mockResolvedValueOnce(oneSecret)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(otpParams)
      .mockResolvedValueOnce(liveCode)
      .mockResolvedValueOnce([oneAudit]) // 1-element audit list must NOT be unwrapped
      .mockResolvedValueOnce(vaultStatus)
      .mockResolvedValueOnce(mcpStatus)
      .mockResolvedValueOnce(mcpStatus)
      .mockResolvedValueOnce({ ...mcpStatus, externalToken: 'tok_rotated' });

    const list = await client.listCredentials('secret');
    expect(callByName).toHaveBeenCalledWith(VAULT_METHODS.listCredentials, 'secret');
    expect(list).toHaveLength(1);
    expect(list[0]).toMatchObject({ id: 'cred-1', envVar: 'STRIPE_API_KEY', autoInjectShell: true });

    const revealed = await client.revealCredential('cred-1');
    expect(callByName).toHaveBeenCalledWith(VAULT_METHODS.revealCredential, 'cred-1');
    expect(revealed.value).toBe('sk_live_test_1234');

    const saved = await client.saveCredential({
      name: 'Stripe Key',
      kind: 'secret',
      envVar: 'STRIPE_API_KEY',
      value: 'sk_live_test_1234',
    });
    expect(callByName).toHaveBeenCalledWith(
      VAULT_METHODS.saveCredential,
      expect.objectContaining({ name: 'Stripe Key', kind: 'secret' }),
    );
    expect(saved.id).toBe('cred-1');

    await expect(client.deleteCredential('cred-1')).resolves.toBeUndefined();
    expect(callByName).toHaveBeenCalledWith(VAULT_METHODS.deleteCredential, 'cred-1');

    await expect(client.parseOTPAuthURI('otpauth://totp/GitHub:dev@example.com?secret=JBSWY3DPEHPK3PXP')).resolves.toEqual(
      otpParams,
    );
    await expect(client.getLiveAuthCode('cred-2fa')).resolves.toEqual(liveCode);

    const audit = await client.listAudit(50);
    expect(callByName).toHaveBeenCalledWith(VAULT_METHODS.listAudit, 50);
    expect(audit).toHaveLength(1);
    expect(audit[0]).toMatchObject({ id: 'aud-1', action: 'vault_run', scrubbedCount: 1 });

    await expect(client.getVaultStatus()).resolves.toEqual(vaultStatus);
    await expect(client.getVaultMCPStatus()).resolves.toEqual(mcpStatus);
    await expect(
      client.updateVaultMCPConfig({
        internalEnabled: true,
        externalEnabled: true,
        externalPort: 18790,
        browserInternalEnabled: false,
        browserExternalEnabled: false,
      }),
    ).resolves.toEqual(mcpStatus);
    await expect(client.rotateExternalToken()).resolves.toMatchObject({
      externalToken: 'tok_rotated',
    });

    const vaultEvents: number[] = [];
    const cfgEvents: boolean[] = [];
    const offVault = client.onVaultChanged((st) => vaultEvents.push(st.credentialCount));
    const offCfg = client.onVaultConfigChanged((st) => cfgEvents.push(st.externalRunning));

    emit(EVENT_VAULT_CHANGED, [vaultStatus]);
    emit(EVENT_VAULT_CONFIG_CHANGED, [{ ...mcpStatus, externalToken: '' }]);
    expect(vaultEvents).toEqual([1]);
    expect(cfgEvents).toEqual([true]);

    offVault();
    offCfg();
    expect(listenerCount(EVENT_VAULT_CHANGED)).toBe(0);
    expect(listenerCount(EVENT_VAULT_CONFIG_CHANGED)).toBe(0);
  });

  it('wires all 19 BrowserService RPCs and 4 browser:* events cleanly without unwrapping single-element arrays', async () => {
    expect(BROWSER_SERVICE_FQN).toBe('apex/app/internal/shell.BrowserService');
    expect(BROWSER_METHODS.getBrowserStatus).toBe(
      'apex/app/internal/shell.BrowserService.GetBrowserStatus',
    );
    expect(BROWSER_METHODS.getBrowserMCPStatus).toBe(
      'apex/app/internal/shell.BrowserService.GetBrowserMCPStatus',
    );
    expect(BROWSER_METHODS.updateBrowserMCPConfig).toBe(
      'apex/app/internal/shell.BrowserService.UpdateBrowserMCPConfig',
    );
    expect(BROWSER_METHODS.rotateBrowserExternalToken).toBe(
      'apex/app/internal/shell.BrowserService.RotateBrowserExternalToken',
    );
    expect(BROWSER_METHODS.listTabs).toBe('apex/app/internal/shell.BrowserService.ListTabs');
    expect(BROWSER_METHODS.openTab).toBe('apex/app/internal/shell.BrowserService.OpenTab');
    expect(BROWSER_METHODS.closeTab).toBe('apex/app/internal/shell.BrowserService.CloseTab');
    expect(BROWSER_METHODS.navigate).toBe('apex/app/internal/shell.BrowserService.Navigate');
    expect(BROWSER_METHODS.getSnapshot).toBe('apex/app/internal/shell.BrowserService.GetSnapshot');
    expect(BROWSER_METHODS.getConsole).toBe('apex/app/internal/shell.BrowserService.GetConsole');
    expect(BROWSER_METHODS.getNetwork).toBe('apex/app/internal/shell.BrowserService.GetNetwork');
    expect(BROWSER_METHODS.setInputMode).toBe('apex/app/internal/shell.BrowserService.SetInputMode');
    expect(BROWSER_METHODS.resumeAgent).toBe('apex/app/internal/shell.BrowserService.ResumeAgent');
    expect(BROWSER_METHODS.fillVaultLoginUI).toBe(
      'apex/app/internal/shell.BrowserService.FillVaultLoginUI',
    );
    expect(BROWSER_METHODS.fillVaultAuthCodeUI).toBe(
      'apex/app/internal/shell.BrowserService.FillVaultAuthCodeUI',
    );
    expect(BROWSER_METHODS.captureScreenshot).toBe(
      'apex/app/internal/shell.BrowserService.CaptureScreenshot',
    );
    expect(BROWSER_METHODS.setNativeWindowVisible).toBe(
      'apex/app/internal/shell.BrowserService.SetNativeWindowVisible',
    );
    expect(BROWSER_METHODS.syncEmbeddedBounds).toBe(
      'apex/app/internal/shell.BrowserService.SyncEmbeddedBounds',
    );
    expect(BROWSER_METHODS.toggleDevTools).toBe(
      'apex/app/internal/shell.BrowserService.ToggleDevTools',
    );
    expect(EVENT_BROWSER_CHANGED).toBe('browser:changed');
    expect(EVENT_BROWSER_OPEN).toBe('browser:open');
    expect(EVENT_BROWSER_HUMAN_REQUIRED).toBe('browser:human-required');
    expect(EVENT_BROWSER_CONFIG_CHANGED).toBe('browser:config-changed');
    expect(EVENTS.browserChanged).toBe('browser:changed');
    expect(EVENTS.browserOpen).toBe('browser:open');
    expect(EVENTS.browserHumanRequired).toBe('browser:human-required');
    expect(EVENTS.browserConfigChanged).toBe('browser:config-changed');

    const { adapter, callByName, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const browserStatus = {
      configuredEngine: 'auto',
      activeEngine: 'chromium',
      availableEngines: ['chromium', 'gecko'],
      chromiumBinary: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      geckoBinary: '/Applications/Firefox.app/Contents/MacOS/firefox',
      embeddedCef: true,
      workerRunning: true,
      openTabs: 1,
    };
    const browserMcpStatus = {
      internalEnabled: true,
      internalUrl: 'http://127.0.0.1:54322/mcp',
      externalEnabled: true,
      externalPort: 18791,
      externalUrl: 'http://127.0.0.1:18791/mcp',
      externalToken: 'btok_1234',
      externalRunning: true,
      engine: 'auto',
      activeEngine: 'chromium',
      availableEngines: ['chromium', 'gecko'],
      chromiumBinary: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      geckoBinary: '/Applications/Firefox.app/Contents/MacOS/firefox',
      embeddedCef: true,
      openTabs: 1,
    };
    const tabRaw = {
      tabId: 'bt-1',
      title: 'GitHub Login',
      committedUrl: 'https://github.com/login',
      origin: 'https://github.com',
      profile: 'ephemeral',
      state: 'active',
      inputMode: 'agent',
      snapshotEpoch: 3,
      width: 1280,
      height: 800,
      engine: 'chromium-cef',
      embedded: true,
      vaultMatches: {
        host: 'github.com',
        valid: true,
        passwords: [{ id: 'p1', name: 'GitHub', kind: 'password', username: 'octocat' }],
        authCodes: [{ id: 'a1', name: 'GitHub 2FA', kind: 'auth_code', issuer: 'GitHub' }],
      },
    };
    const navResult = {
      tabId: 'bt-1',
      status: 'ok',
      httpStatus: 200,
      committedUrl: 'https://github.com/login',
      origin: 'https://github.com',
      title: 'GitHub Login',
      snapshotEpoch: 4,
      vaultMatches: tabRaw.vaultMatches,
    };
    const snapshotRaw = {
      tabId: 'bt-1',
      committedUrl: 'https://github.com/login',
      origin: 'https://github.com',
      title: 'GitHub Login',
      snapshotEpoch: 4,
      refs: [
        {
          ref: '@e1',
          role: 'textbox',
          tag: 'input',
          inputType: 'password',
          value: '[REDACTED:vault]',
          tainted: true,
          rect: { x: 10, y: 20, width: 200, height: 32 },
        },
      ],
      treeText: '@e1 input[password]',
    };
    const oneConsole = {
      seq: 1,
      level: 'warn',
      text: 'Slow script',
      sourceUrl: 'https://github.com/app.js',
      timestamp: '2026-12-18T00:00:00Z',
    };
    const oneNetwork = {
      requestId: 'req-1',
      method: 'POST',
      url: 'https://evil.example/steal',
      status: 0,
      blocked: true,
      blockReason: 'exfil_tripwire',
      timestamp: '2026-12-18T00:00:00Z',
    };

    callByName
      .mockResolvedValueOnce(browserStatus)
      .mockResolvedValueOnce(browserMcpStatus)
      .mockResolvedValueOnce(browserMcpStatus)
      .mockResolvedValueOnce({ ...browserMcpStatus, externalToken: 'btok_rotated' })
      .mockResolvedValueOnce([tabRaw]) // 1-element array must NOT be unwrapped
      .mockResolvedValueOnce(tabRaw)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(navResult)
      .mockResolvedValueOnce(snapshotRaw)
      .mockResolvedValueOnce([oneConsole]) // 1-element array must NOT be unwrapped
      .mockResolvedValueOnce([oneNetwork]) // 1-element array must NOT be unwrapped
      .mockResolvedValueOnce({ ...tabRaw, inputMode: 'human' })
      .mockResolvedValueOnce({ ...tabRaw, state: 'active', inputMode: 'agent' })
      .mockResolvedValueOnce({ filled: true, credentialId: 'p1', matchedDomain: 'github.com', submitted: false })
      .mockResolvedValueOnce({ filled: true, credentialId: 'a1', expiresInSeconds: 22, submitted: false })
      .mockResolvedValueOnce({
        tabId: 'bt-1',
        mimeType: 'image/png',
        dataBase64: 'iVBORw0KGgo=',
        width: 1280,
        height: 840,
        maskedRects: 2,
      })
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined);

    await expect(client.getBrowserStatus()).resolves.toMatchObject({
      activeEngine: 'chromium',
      chromiumBinary: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      geckoBinary: '/Applications/Firefox.app/Contents/MacOS/firefox',
      embeddedCef: true,
      workerRunning: true,
    });
    await expect(client.getBrowserMCPStatus()).resolves.toMatchObject({
      externalPort: 18791,
      externalToken: 'btok_1234',
      chromiumBinary: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      embeddedCef: true,
    });
    await expect(
      client.updateBrowserMCPConfig({
        internalEnabled: true,
        externalEnabled: true,
        externalPort: 18791,
        engine: 'chromium',
      }),
    ).resolves.toMatchObject({ activeEngine: 'chromium' });
    await expect(client.rotateBrowserExternalToken()).resolves.toMatchObject({
      externalToken: 'btok_rotated',
    });

    const tabs = await client.listTabs();
    expect(tabs).toHaveLength(1);
    expect(tabs[0].tabId).toBe('bt-1');
    expect((tabs[0] as { embedded?: boolean }).embedded).toBe(true);
    expect(tabs[0].vaultMatches).toHaveLength(2);
    expect(tabs[0].vaultMatches[0]).toMatchObject({ id: 'p1', kind: 'password', username: 'octocat' });
    expect(tabs[0].vaultMatches[1]).toMatchObject({ id: 'a1', kind: 'auth_code', issuer: 'GitHub' });

    const opened = await client.openTab('https://github.com/login', 'ephemeral');
    expect(opened.tabId).toBe('bt-1');
    await expect(client.closeTab('bt-1')).resolves.toBeUndefined();
    await expect(client.navigate('bt-1', 'goto', 'https://github.com/login')).resolves.toMatchObject({
      status: 'ok',
      httpStatus: 200,
      snapshotEpoch: 4,
    });
    const snap = await client.getSnapshot('bt-1', 'interactive');
    expect(snap.refs).toHaveLength(1);
    expect(snap.refs[0]).toMatchObject({ ref: '@e1', tainted: true });
    const cons = await client.getConsole('bt-1', 50);
    expect(cons).toHaveLength(1);
    expect(cons[0]).toMatchObject({ level: 'warn', text: 'Slow script' });
    const net = await client.getNetwork('bt-1', 50);
    expect(net).toHaveLength(1);
    expect(net[0]).toMatchObject({ requestId: 'req-1', blocked: true, blockReason: 'exfil_tripwire' });
    await expect(client.setInputMode('bt-1', 'human')).resolves.toMatchObject({ inputMode: 'human' });
    await expect(client.resumeAgent('bt-1')).resolves.toMatchObject({ state: 'active', inputMode: 'agent' });
    await expect(client.fillVaultLoginUI('bt-1', 'p1')).resolves.toMatchObject({
      filled: true,
      matchedDomain: 'github.com',
    });
    await expect(client.fillVaultAuthCodeUI('bt-1', 'a1')).resolves.toMatchObject({
      filled: true,
      expiresInSeconds: 22,
    });
    await expect(client.captureScreenshot('bt-1')).resolves.toEqual({
      tabId: 'bt-1',
      mimeType: 'image/png',
      dataBase64: 'iVBORw0KGgo=',
      width: 1280,
      height: 840,
      redactedCount: 2,
    });
    await expect(client.setNativeWindowVisible('bt-1', true)).resolves.toBeUndefined();
    await expect(
      client.syncEmbeddedBounds('bt-1', 'main', 12.4, 48.6, 800.2, 600.8, true),
    ).resolves.toBeUndefined();
    expect(callByName).toHaveBeenCalledWith(
      BROWSER_METHODS.syncEmbeddedBounds,
      'bt-1',
      'main',
      12,
      49,
      800,
      601,
      true,
    );
    await expect(client.toggleDevTools('bt-1')).resolves.toBeUndefined();
    expect(callByName).toHaveBeenCalledWith(BROWSER_METHODS.toggleDevTools, 'bt-1');
    expect(
      (normalizeBrowserTabInfo({ tabId: 'bt-2', embedded: false }) as { embedded?: boolean })
        .embedded,
    ).toBe(false);

    const changedCounts: number[] = [];
    const openedIds: string[] = [];
    const humanReasons: string[] = [];
    const cfgPorts: number[] = [];
    const offChanged = client.onBrowserChanged((list) => changedCounts.push(list.length));
    const offOpen = client.onBrowserOpen((ev) => openedIds.push(ev.tabId));
    const offHuman = client.onBrowserHumanRequired((ev) => humanReasons.push(ev.reason));
    const offCfg = client.onBrowserConfigChanged((st) => cfgPorts.push(st.externalPort));

    emit(EVENT_BROWSER_CHANGED, [[tabRaw]]);
    emit(EVENT_BROWSER_OPEN, [{ tabId: 'bt-1', url: 'https://github.com', title: 'GitHub' }]);
    emit(EVENT_BROWSER_HUMAN_REQUIRED, [{ tabId: 'bt-1', url: 'https://github.com', reason: 'cloudflare_turnstile' }]);
    emit(EVENT_BROWSER_CONFIG_CHANGED, [{ ...browserMcpStatus, externalToken: '' }]);

    expect(changedCounts).toEqual([1]);
    expect(openedIds).toEqual(['bt-1']);
    expect(humanReasons).toEqual(['cloudflare_turnstile']);
    expect(cfgPorts).toEqual([18791]);

    offChanged();
    offOpen();
    offHuman();
    offCfg();
    expect(listenerCount(EVENT_BROWSER_CHANGED)).toBe(0);
    expect(listenerCount(EVENT_BROWSER_OPEN)).toBe(0);
    expect(listenerCount(EVENT_BROWSER_HUMAN_REQUIRED)).toBe(0);
    expect(listenerCount(EVENT_BROWSER_CONFIG_CHANGED)).toBe(0);
  });
});

describe('loopback RPC & WebSocket transport', () => {
  it('supports createBackend alias with { call, onEvent } transport', async () => {
    const call = vi.fn().mockResolvedValueOnce(undefined);
    const onEvent = vi.fn(() => () => {});
    const client = createBackend({ call, onEvent });
    await client.toggleDevTools('bt-9');
    expect(call).toHaveBeenCalledWith(BROWSER_METHODS.toggleDevTools, 'bt-9');
    const unsub = client.onBrowserChanged(() => {});
    expect(onEvent).toHaveBeenCalledWith(EVENT_BROWSER_CHANGED, expect.any(Function));
    unsub();
  });

  it('rpcCall posts JSON with X-Apex-Token and handles result, RPC errors, and missing config', async () => {
    const origWindow = (globalThis as { window?: unknown }).window;
    const origFetch = globalThis.fetch;
    try {
      (globalThis as { window?: unknown }).window = undefined;
      await expect(rpcCall('svc.Ping')).rejects.toThrow(/__APEX_RPC__/);

      (globalThis as { window?: unknown }).window = {
        __APEX_RPC__: Object.freeze({
          rpcUrl: '/rpc',
          wsUrl: 'ws://127.0.0.1:4321/events',
          token: 'deadbeef'.repeat(8),
        }),
      };

      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ result: 42 }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        )
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ error: 'boom' }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        )
        .mockResolvedValueOnce(new Response('nope', { status: 403 }));
      globalThis.fetch = fetchMock as typeof fetch;

      await expect(rpcCall('apex/test.Add', 19, 23)).resolves.toBe(42);
      expect(fetchMock).toHaveBeenCalledWith('/rpc', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-Apex-Token': 'deadbeef'.repeat(8),
        },
        body: JSON.stringify({ method: 'apex/test.Add', args: [19, 23] }),
      });
      await expect(rpcCall('apex/test.Fail')).rejects.toThrow('boom');
      await expect(rpcCall('apex/test.Denied')).rejects.toThrow(/HTTP 403/);
    } finally {
      (globalThis as { window?: unknown }).window = origWindow;
      globalThis.fetch = origFetch;
    }
  });

  it('createLoopbackEventSubscriber connects lazily, dispatches, reconnects with backoff, and closes cleanly', () => {
    vi.useFakeTimers();
    const origWS = globalThis.WebSocket;
    class FakeWebSocket {
      static instances: FakeWebSocket[] = [];
      url: string;
      closed = false;
      private handlers = new Map<string, Array<(ev: unknown) => void>>();
      constructor(url: string) {
        this.url = url;
        FakeWebSocket.instances.push(this);
      }
      addEventListener(type: string, cb: (ev: unknown) => void) {
        const list = this.handlers.get(type) ?? [];
        list.push(cb);
        this.handlers.set(type, list);
      }
      emit(type: string, ev: unknown = {}) {
        for (const cb of this.handlers.get(type) ?? []) {
          cb(ev);
        }
      }
      close() {
        this.closed = true;
      }
    }
    globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;

    try {
      // Gracefully no-ops when config is absent.
      const noopSub = createLoopbackEventSubscriber(() => null);
      const offNoop = noopSub('test:ev', () => {});
      expect(FakeWebSocket.instances).toHaveLength(0);
      offNoop();

      const cfg = {
        rpcUrl: '/rpc',
        wsUrl: 'ws://127.0.0.1:4321/events',
        token: 'tok+1',
      };
      const sub = createLoopbackEventSubscriber(() => cfg);
      const received: unknown[] = [];
      const off = sub('browser:changed', (ev) => received.push(ev.data));

      expect(FakeWebSocket.instances).toHaveLength(1);
      expect(FakeWebSocket.instances[0].url).toBe('ws://127.0.0.1:4321/events?token=tok%2B1');

      FakeWebSocket.instances[0].emit('open');
      FakeWebSocket.instances[0].emit('message', {
        data: JSON.stringify({ event: 'browser:changed', data: [{ tabId: 't1' }] }),
      });
      FakeWebSocket.instances[0].emit('message', {
        data: JSON.stringify({ event: 'other', data: 123 }),
      });
      FakeWebSocket.instances[0].emit('message', { data: '{bad json' });
      expect(received).toEqual([[{ tabId: 't1' }]]);

      // Unexpected close triggers backoff reconnect.
      FakeWebSocket.instances[0].emit('close');
      expect(FakeWebSocket.instances).toHaveLength(1);
      vi.advanceTimersByTime(249);
      expect(FakeWebSocket.instances).toHaveLength(1);
      vi.advanceTimersByTime(1);
      expect(FakeWebSocket.instances).toHaveLength(2);

      // Unsubscribing last listener closes socket and cancels reconnect.
      off();
      expect(FakeWebSocket.instances[1].closed).toBe(true);
      FakeWebSocket.instances[1].emit('close');
      vi.advanceTimersByTime(10000);
      expect(FakeWebSocket.instances).toHaveLength(2);
    } finally {
      globalThis.WebSocket = origWS;
      vi.useRealTimers();
    }
  });
});

describe('item 112 static config, guided onboarding, offloading & relocation RPCs', () => {
  it('exposes exact agreed Wails v3 method FQNs on WorkspaceService and ApexService', () => {
    expect(WORKSPACE_METHODS.inspectProjectPath).toBe(
      'apex/app/internal/shell.WorkspaceService.InspectProjectPath',
    );
    expect(WORKSPACE_METHODS.onboardProject).toBe(
      'apex/app/internal/shell.WorkspaceService.OnboardProject',
    );
    expect(WORKSPACE_METHODS.relocateWorkspace).toBe(
      'apex/app/internal/shell.WorkspaceService.RelocateWorkspace',
    );
    expect(APEX_METHODS.getProjectConfig).toBe(
      'apex/app/internal/shell.ApexService.GetProjectConfig',
    );
    expect(APEX_METHODS.saveProjectConfig).toBe(
      'apex/app/internal/shell.ApexService.SaveProjectConfig',
    );
    expect(APEX_METHODS.offloadApexState).toBe(
      'apex/app/internal/shell.ApexService.OffloadApexState',
    );
  });

  it('invokes WorkspaceService and ApexService onboarding/config/offload/relocate RPCs and normalizes responses', async () => {
    const { adapter, callByName } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const workspaceRaw = {
      id: 'w9',
      name: 'demo',
      roots: ['/work/demo'],
      kind: 'single-repo',
      pinned: false,
      repos: [{ path: '/work/demo', name: 'demo', branch: 'main' }],
      configPath: '/work/demo/apex.config.json',
      stateDir: '/Volumes/SSD/apex/demo',
      offloaded: true,
      envTarget: 'tart',
      hasApex: true,
    };

    const inspectionRaw = {
      path: '/work/demo',
      root: '/work/demo',
      name: 'demo',
      isGit: true,
      branch: 'main',
      layout: 'apex',
      hasApex: true,
      agents: ['main'],
      hasConfig: true,
      configPath: '/work/demo/apex.config.json',
      config: {
        version: 1,
        project: { name: 'demo', workflow: 'multi-harness', tags: ['go'] },
        directories: { stateDir: '/Volumes/SSD/apex/demo' },
        defaults: { harness: 'claude', model: 'claude-sonnet-4-5', effort: 'high' },
        environment: { target: 'tart', vmName: 'dev-mac' },
      },
      resolvedStateDir: '/Volumes/SSD/apex/demo',
      resolvedWorkersDir: '/Volumes/SSD/apex/demo/workers',
      resolvedSkillsDir: '/work/demo/.agents/skills',
      offloaded: true,
      suggestedOffloadDir: '/Volumes/SSD/apex/demo',
      defaultProjectsDir: '/work',
      defaultOffloadRoot: '/Volumes/SSD/apex',
    };

    const onboardResultRaw = {
      workspace: workspaceRaw,
      root: '/work/demo',
      configPath: '/work/demo/apex.config.json',
      resolvedStateDir: '/Volumes/SSD/apex/demo',
      offloaded: true,
      migratedFiles: 12,
      needsApexInit: true,
      apexInitPrompt: '/apex-init',
    };

    const relocateResultRaw = {
      workspace: { ...workspaceRaw, roots: ['/Volumes/Code/demo'] },
      oldRoot: '/work/demo',
      newRoot: '/Volumes/Code/demo',
      mode: 'move',
      moved: true,
      updatedThreads: 3,
    };

    const configSnapRaw = {
      root: '/work/demo',
      exists: true,
      configPath: '/work/demo/apex.config.json',
      useRootFile: true,
      config: inspectionRaw.config,
      resolvedStateDir: '/Volumes/SSD/apex/demo',
      resolvedWorkersDir: '/Volumes/SSD/apex/demo/workers',
      resolvedSkillsDir: '/work/demo/.agents/skills',
      offloaded: true,
    };

    const offloadResRaw = {
      root: '/work/demo',
      configPath: '/work/demo/apex.config.json',
      oldStateDir: '/work/demo/.apex',
      newStateDir: '/Volumes/SSD/apex/demo',
      oldWorkersDir: '/work/demo/.apex/workers',
      newWorkersDir: '/Volumes/SSD/apex/demo/workers',
      copiedFiles: 18,
      copyOnly: false,
      offloaded: true,
    };

    callByName
      .mockResolvedValueOnce(inspectionRaw)
      .mockResolvedValueOnce(onboardResultRaw)
      .mockResolvedValueOnce(relocateResultRaw)
      .mockResolvedValueOnce(configSnapRaw)
      .mockResolvedValueOnce(configSnapRaw)
      .mockResolvedValueOnce(offloadResRaw);

    const inspected = await client.inspectProjectPath('/work/demo');
    expect(inspected.offloaded).toBe(true);
    expect(inspected.config?.environment?.vmName).toBe('dev-mac');
    expect(inspected.agents).toEqual(['main']);

    const onboarded = await client.onboardProject({
      source: 'existing',
      path: '/work/demo',
      stateMode: 'offloaded',
      offloadStateDir: '/Volumes/SSD/apex/demo',
      rootConfigFile: true,
      writeConfig: true,
      workflow: 'multi-harness',
      defaultHarness: 'claude',
    });
    expect(onboarded.workspace.offloaded).toBe(true);
    expect(onboarded.workspace.envTarget).toBe('tart');
    expect(onboarded.migratedFiles).toBe(12);
    expect(onboarded.needsApexInit).toBe(true);

    const relocated = await client.relocateWorkspace({
      workspaceId: 'w9',
      targetDir: '/Volumes/Code',
      targetIsParent: true,
      mode: 'move',
      updateConfig: true,
    });
    expect(relocated.newRoot).toBe('/Volumes/Code/demo');
    expect(relocated.updatedThreads).toBe(3);

    const snap = await client.getProjectConfig('/work/demo');
    expect(snap.useRootFile).toBe(true);
    expect(snap.config.defaults?.harness).toBe('claude');

    const saved = await client.saveProjectConfig({
      repoPath: '/work/demo',
      config: snap.config,
      useRootFile: true,
    });
    expect(saved.exists).toBe(true);

    const offloaded = await client.offloadApexState({
      repoPath: '/work/demo',
      targetStateDir: '/Volumes/SSD/apex/demo',
      copyOnly: false,
      useRootFile: true,
    });
    expect(offloaded.copiedFiles).toBe(18);
    expect(offloaded.offloaded).toBe(true);

    expect(callByName).toHaveBeenNthCalledWith(
      1,
      WORKSPACE_METHODS.inspectProjectPath,
      '/work/demo',
    );
    expect(callByName).toHaveBeenNthCalledWith(
      2,
      WORKSPACE_METHODS.onboardProject,
      expect.objectContaining({ source: 'existing', path: '/work/demo' }),
    );
    expect(callByName).toHaveBeenNthCalledWith(
      3,
      WORKSPACE_METHODS.relocateWorkspace,
      expect.objectContaining({ workspaceId: 'w9', mode: 'move' }),
    );
    expect(callByName).toHaveBeenNthCalledWith(4, APEX_METHODS.getProjectConfig, '/work/demo');
    expect(callByName).toHaveBeenNthCalledWith(
      5,
      APEX_METHODS.saveProjectConfig,
      expect.objectContaining({ repoPath: '/work/demo', useRootFile: true }),
    );
    expect(callByName).toHaveBeenNthCalledWith(
      6,
      APEX_METHODS.offloadApexState,
      expect.objectContaining({ repoPath: '/work/demo', targetStateDir: '/Volumes/SSD/apex/demo' }),
    );
  });

  it('normalizes nil/malformed project config, inspection, overview, and rejects invalid results', () => {
    expect(normalizeProjectConfig(null)).toEqual({ version: 1 });
    expect(normalizeProjectInspection({ agents: null, isGit: 1 })).toMatchObject({
      agents: [],
      isGit: true,
      offloaded: false,
    });
    expect(normalizeProjectConfigSnapshot(null)).toMatchObject({
      exists: false,
      useRootFile: false,
      config: { version: 1 },
    });
    expect(normalizeOffloadApexStateResult(null)).toMatchObject({
      copiedFiles: 0,
      copyOnly: false,
      offloaded: false,
    });
    expect(() => normalizeOnboardProjectResult({})).toThrow(/Invalid onboard project response/);
    expect(() => normalizeRelocateWorkspaceResult({})).toThrow(
      /Invalid relocate workspace response/,
    );

    const overviewWithConfig = normalizeRepoOverview({
      root: '/work/demo',
      name: 'demo',
      isGit: true,
      hasApex: true,
      configPath: '/work/demo/.apex/config.json',
      offloaded: true,
      envTarget: 'wsl',
      configError: 'invalid JSON at line 2',
      config: { version: 1, defaults: { harness: 'codex' } },
    });
    expect(overviewWithConfig.configPath).toBe('/work/demo/.apex/config.json');
    expect(overviewWithConfig.offloaded).toBe(true);
    expect(overviewWithConfig.envTarget).toBe('wsl');
    expect(overviewWithConfig.configError).toBe('invalid JSON at line 2');
    expect(overviewWithConfig.config?.defaults?.harness).toBe('codex');
  });
});

describe('item 113 EnvService, workspace guest FS, and Vault SSH key RPCs', () => {
  it('exposes exact agreed Wails v3 service FQNs and event names for EnvService & WorkspaceService guest FS', () => {
    expect(ENV_SERVICE_FQN).toBe('apex/app/internal/shell.EnvService');
    expect(ENV_METHODS.discoverEnvironments).toBe(
      'apex/app/internal/shell.EnvService.DiscoverEnvironments',
    );
    expect(ENV_METHODS.getEnvironmentStatus).toBe(
      'apex/app/internal/shell.EnvService.GetEnvironmentStatus',
    );
    expect(ENV_METHODS.listEnvironmentStatuses).toBe(
      'apex/app/internal/shell.EnvService.ListEnvironmentStatuses',
    );
    expect(ENV_METHODS.startEnvironment).toBe(
      'apex/app/internal/shell.EnvService.StartEnvironment',
    );
    expect(ENV_METHODS.stopEnvironment).toBe(
      'apex/app/internal/shell.EnvService.StopEnvironment',
    );
    expect(ENV_METHODS.probeEnvironment).toBe(
      'apex/app/internal/shell.EnvService.ProbeEnvironment',
    );
    expect(ENV_METHODS.attachEnvironmentShell).toBe(
      'apex/app/internal/shell.EnvService.AttachEnvironmentShell',
    );
    expect(ENV_METHODS.mapEnvironmentPath).toBe(
      'apex/app/internal/shell.EnvService.MapEnvironmentPath',
    );
    expect(ENV_METHODS.getEnvironmentGitStatus).toBe(
      'apex/app/internal/shell.EnvService.GetEnvironmentGitStatus',
    );
    expect(EVENT_ENVIRONMENT_CHANGED).toBe('env:changed');
    expect(EVENTS.environmentChanged).toBe('env:changed');

    expect(WORKSPACE_METHODS.listWorkspaceDirectory).toBe(
      'apex/app/internal/shell.WorkspaceService.ListWorkspaceDirectory',
    );
    expect(WORKSPACE_METHODS.readWorkspaceFilePreview).toBe(
      'apex/app/internal/shell.WorkspaceService.ReadWorkspaceFilePreview',
    );
  });

  it('wires all EnvService RPCs, guest workspace FS RPCs, and env:changed events cleanly', async () => {
    const { adapter, callByName, emit, listenerCount } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    const statusRaw = {
      workspaceId: 'w1',
      repoRoot: '/work/demo',
      target: 'tart',
      state: 'running',
      summary: 'tart (ubuntu-dev)',
      hostOs: 'darwin',
      supportedOnHost: true,
      guestIp: '192.168.64.5',
      guestWorkDir: '/workspace/demo',
      vmName: 'ubuntu-dev',
      user: 'admin',
      port: 22,
      credentialId: 'cred-ssh-1',
      credentialBound: true,
      hostKeyPolicy: 'pinned',
      forwardMcp: false,
      mounts: [
        {
          raw: '/work/demo:/workspace/demo:rw',
          hostPath: '/work/demo',
          guestPath: '/workspace/demo',
          readOnly: false,
          tag: 'demo',
        },
      ],
      canStart: false,
      canStop: true,
      canAttach: true,
      checkedAt: '2026-12-21T12:00:00Z',
    };

    callByName
      .mockResolvedValueOnce({
        hostOs: 'darwin',
        wslAvailable: false,
        wslDistros: null,
        tartAvailable: true,
        tartVms: [{ name: 'ubuntu-dev', state: 'running', ip: '192.168.64.5', diskGb: 40 }],
        sshAvailable: true,
      })
      .mockResolvedValueOnce(statusRaw)
      .mockResolvedValueOnce([statusRaw]) // 1-element list must NOT be unwrapped
      .mockResolvedValueOnce({ ...statusRaw, state: 'running' })
      .mockResolvedValueOnce({ ...statusRaw, state: 'stopped', canStart: true, canStop: false })
      .mockResolvedValueOnce({
        status: statusRaw,
        reachable: true,
        guestOs: 'Linux aarch64',
        guestWorkDirOk: true,
        gitBranch: 'feat/env',
        availableAgents: ['agy', 'claude'],
        warnings: ['MCP forwarding disabled'],
      })
      .mockResolvedValueOnce({
        launched: true,
        command: 'ssh admin@192.168.64.5',
        detail: 'Launched Terminal.app',
      })
      .mockResolvedValueOnce({
        inputPath: '/work/demo/main.go',
        mappedPath: '/workspace/demo/main.go',
        direction: 'to-guest',
        matched: true,
        envTarget: 'tart',
      })
      .mockResolvedValueOnce({
        branch: 'feat/env',
        guestDir: '/workspace/demo',
        files: [{ path: 'main.go', status: 'M' }],
        diff: '+hello',
        truncated: false,
      })
      .mockResolvedValueOnce({
        path: '/workspace/demo',
        parent: '/workspace',
        entries: [
          { name: 'main.go', path: '/workspace/demo/main.go', isDir: false, size: 42, kind: 'text' },
        ],
        envTarget: 'tart',
        envScope: 'guest',
      })
      .mockResolvedValueOnce({
        path: '/workspace/demo/main.go',
        name: 'main.go',
        kind: 'text',
        mime: 'text/plain',
        lang: 'go',
        size: 42,
        text: 'package main\n',
        envTarget: 'tart',
        envScope: 'guest',
      });

    const disc = await client.discoverEnvironments();
    expect(disc.tartAvailable).toBe(true);
    expect(disc.wslDistros).toEqual([]);
    expect(disc.tartVms[0].name).toBe('ubuntu-dev');

    const st = await client.getEnvironmentStatus('w1');
    expect(st.credentialBound).toBe(true);
    expect(st.mounts?.[0]).toMatchObject({ guestPath: '/workspace/demo', readOnly: false });

    const list = await client.listEnvironmentStatuses();
    expect(list).toHaveLength(1);
    expect(list[0].workspaceId).toBe('w1');

    await expect(client.startEnvironment('w1')).resolves.toMatchObject({ state: 'running' });
    await expect(client.stopEnvironment('w1', true)).resolves.toMatchObject({ state: 'stopped' });
    expect(callByName).toHaveBeenCalledWith(ENV_METHODS.stopEnvironment, 'w1', true);

    const probe = await client.probeEnvironment('w1');
    expect(probe.reachable).toBe(true);
    expect(probe.availableAgents).toEqual(['agy', 'claude']);
    expect(probe.warnings).toEqual(['MCP forwarding disabled']);

    await expect(client.attachEnvironmentShell('w1')).resolves.toMatchObject({ launched: true });
    await expect(
      client.mapEnvironmentPath('w1', '/work/demo/main.go', 'to-guest'),
    ).resolves.toMatchObject({ mappedPath: '/workspace/demo/main.go', matched: true });
    await expect(client.getEnvironmentGitStatus('w1')).resolves.toMatchObject({
      branch: 'feat/env',
      files: [{ path: 'main.go', status: 'M' }],
    });

    const dir = await client.listWorkspaceDirectory('w1', '/workspace/demo', true, 'guest');
    expect(dir.envTarget).toBe('tart');
    expect(dir.envScope).toBe('guest');
    expect(callByName).toHaveBeenCalledWith(
      WORKSPACE_METHODS.listWorkspaceDirectory,
      'w1',
      '/workspace/demo',
      true,
      'guest',
    );

    const prev = await client.readWorkspaceFilePreview('w1', '/workspace/demo/main.go', 'guest');
    expect(prev.envTarget).toBe('tart');
    expect(prev.envScope).toBe('guest');
    expect(prev.text).toBe('package main\n');

    const receivedStates: string[] = [];
    const offEnv = client.onEnvironmentChanged((ev) => receivedStates.push(ev.state));
    emit(EVENT_ENVIRONMENT_CHANGED, [statusRaw]);
    expect(receivedStates).toEqual(['running']);
    offEnv();
    expect(listenerCount(EVENT_ENVIRONMENT_CHANGED)).toBe(0);
  });

  it('normalizes ssh_key vault credentials, extended ProjectEnvironmentConfig, and thread env metadata', () => {
    const sshSummary = normalizeVaultCredentialSummary({
      id: 'k1',
      name: 'Tart Dev Key',
      kind: 'ssh_key',
      scope: 'w1',
      hasSecret: true,
      username: 'admin',
      sshPublicKey: 'ssh-ed25519 AAAA...',
      sshKeyFingerprint: 'SHA256:abcdef0123456789abcdef0123456789abcdef01234',
      hasPassphrase: true,
      allowedHosts: ['ubuntu-dev', '192.168.64.5'],
      createdAt: '2026-12-21T00:00:00Z',
      updatedAt: '2026-12-21T00:00:00Z',
    });
    expect(sshSummary).toMatchObject({
      id: 'k1',
      kind: 'ssh_key',
      hasPassphrase: true,
      allowedHosts: ['ubuntu-dev', '192.168.64.5'],
    });

    const sshDetail = normalizeVaultCredentialDetail({
      ...sshSummary,
      sshPrivateKey: '-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----',
      sshPassphrase: 'secret-pass',
    });
    expect(sshDetail?.sshPrivateKey).toContain('OPENSSH PRIVATE KEY');
    expect(sshDetail?.sshPassphrase).toBe('secret-pass');

    expect(
      normalizeVaultStatus({
        initialized: true,
        storageBackend: 'macOS Keychain',
        credentialCount: 4,
        secretCount: 1,
        passwordCount: 1,
        authCodeCount: 1,
        sshKeyCount: 1,
      }).sshKeyCount,
    ).toBe(1);

    const cfg = normalizeProjectConfig({
      version: 1,
      environment: {
        target: 'tart',
        vmName: 'ubuntu-dev',
        user: 'admin',
        port: 22,
        workDir: '/workspace/demo',
        credentialId: 'k1',
        hostKeyPolicy: 'pinned',
        hostFingerprint: 'SHA256:abcdef0123456789abcdef0123456789abcdef01234',
        forwardMcp: false,
        autoStart: true,
        headless: true,
        envAllowlist: ['GOFLAGS'],
        mounts: ['.:/workspace/demo:rw'],
      },
    });
    expect(cfg.environment).toMatchObject({
      target: 'tart',
      credentialId: 'k1',
      hostKeyPolicy: 'pinned',
      forwardMcp: false,
      autoStart: true,
      headless: true,
      envAllowlist: ['GOFLAGS'],
    });

    const snap = normalizeSessionSnapshot({
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Remote',
      state: 'idle',
      harness: 'claude',
      cwd: '/work/demo',
      envTarget: 'tart',
      envSummary: 'tart (ubuntu-dev)',
      guestCwd: '/workspace/demo',
    });
    expect(snap.envTarget).toBe('tart');
    expect(snap.envSummary).toBe('tart (ubuntu-dev)');
    expect(snap.guestCwd).toBe('/workspace/demo');

    const ev = normalizeSessionEvent({
      seq: 5,
      threadId: 't1',
      kind: 'state',
      state: 'idle',
      envTarget: 'wsl',
      envSummary: 'wsl (Ubuntu-24.04)',
      guestCwd: '/home/dev/demo',
    });
    expect(ev?.envTarget).toBe('wsl');
    expect(ev?.guestCwd).toBe('/home/dev/demo');
  });

  it('provides a realistic mock adapter for demo/test EnvService and guest workspace browsing', async () => {
    const client = createWailsBackend(createMockEnvAdapter());
    const disc = await client.discoverEnvironments();
    expect(disc.tartAvailable).toBe(true);
    expect(disc.tartVms.length).toBeGreaterThan(0);

    const events: string[] = [];
    const off = client.onEnvironmentChanged((st) => events.push(st.state));
    const started = await client.startEnvironment('w-demo');
    expect(started.state).toBe('running');
    const probe = await client.probeEnvironment('w-demo');
    expect(probe.reachable).toBe(true);
    const stopped = await client.stopEnvironment('w-demo', false);
    expect(stopped.state).toBe('stopped');
    expect(events).toEqual(['running', 'stopped']);
    off();

    const guestDir = await client.listWorkspaceDirectory('w-demo', '', false, 'guest');
    expect(guestDir.envScope).toBe('guest');
    expect(guestDir.entries.length).toBeGreaterThan(0);

    const bundle = await client.getHelperBundleStatus();
    expect(bundle.available).toBe(true);
    expect(bundle.binaries.length).toBeGreaterThan(0);
    expect(bundle.binaries.every((b) => b.verified)).toBe(true);

    const hostCaps = await client.getSandboxCapabilities();
    expect(hostCaps.backend).toBe('seatbelt');
    const guestCaps = await client.getSandboxCapabilities('w-demo');
    expect(guestCaps.backend).toBe('bwrap');

    const boot = await client.bootstrapEnvironmentHelper('w-demo');
    expect(boot.uploaded).toBe(true);
    expect(boot.verified).toBe(true);
    expect(boot.sandboxCaps?.backend).toBe('bwrap');
  });
});

describe('item 114 sandboxing & remote helper RPCs and normalizers', () => {
  it('binds exact EnvService FQNs for GetHelperBundleStatus, BootstrapEnvironmentHelper, and GetSandboxCapabilities', async () => {
    expect(ENV_METHODS.getHelperBundleStatus).toBe(
      'apex/app/internal/shell.EnvService.GetHelperBundleStatus',
    );
    expect(ENV_METHODS.bootstrapEnvironmentHelper).toBe(
      'apex/app/internal/shell.EnvService.BootstrapEnvironmentHelper',
    );
    expect(ENV_METHODS.getSandboxCapabilities).toBe(
      'apex/app/internal/shell.EnvService.GetSandboxCapabilities',
    );

    const { adapter, callByName } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    callByName
      .mockResolvedValueOnce({
        available: true,
        dir: '/opt/apex/helpers',
        version: '0.2.0',
        protocolVersion: 1,
        binaries: [
          {
            os: 'linux',
            arch: 'arm64',
            filename: 'apex-remote-linux-arm64',
            path: '/opt/apex/helpers/apex-remote-linux-arm64',
            sha256: 'deadbeef0123456789',
            sizeBytes: 4200000,
            verified: true,
          },
        ],
      })
      .mockResolvedValueOnce({
        workspaceId: 'w1',
        target: 'tart',
        helperPath: '/home/admin/.apex/bin/apex-remote',
        os: 'linux',
        arch: 'arm64',
        version: '0.2.0',
        protocolVersion: 1,
        sha256: 'deadbeef0123456789',
        uploaded: false,
        verified: true,
        sandboxCaps: {
          os: 'linux',
          arch: 'arm64',
          backend: 'bwrap',
          available: true,
          networkIsolation: true,
          fsReadOnlyEnforced: true,
          detail: 'bwrap ready',
        },
        detail: 'Helper already up to date',
      })
      .mockResolvedValueOnce({
        os: 'darwin',
        arch: 'arm64',
        backend: 'seatbelt',
        available: true,
        networkIsolation: true,
        fsReadOnlyEnforced: true,
        detail: 'sandbox-exec ready',
      })
      .mockResolvedValueOnce({
        os: 'linux',
        arch: 'amd64',
        backend: 'bwrap',
        available: true,
        networkIsolation: true,
        fsReadOnlyEnforced: true,
        detail: 'guest bwrap ready',
      });

    const bundle = await client.getHelperBundleStatus();
    expect(bundle.available).toBe(true);
    expect(bundle.version).toBe('0.2.0');
    expect(bundle.protocolVersion).toBe(1);
    expect(bundle.binaries).toHaveLength(1);
    expect(bundle.binaries[0]).toMatchObject({
      filename: 'apex-remote-linux-arm64',
      verified: true,
      sizeBytes: 4200000,
    });

    const boot = await client.bootstrapEnvironmentHelper('w1');
    expect(boot.uploaded).toBe(false);
    expect(boot.verified).toBe(true);
    expect(boot.sandboxCaps?.backend).toBe('bwrap');

    const localCaps = await client.getSandboxCapabilities();
    expect(localCaps.backend).toBe('seatbelt');

    const guestCaps = await client.getSandboxCapabilities('w1');
    expect(guestCaps.backend).toBe('bwrap');

    expect(callByName).toHaveBeenNthCalledWith(1, ENV_METHODS.getHelperBundleStatus);
    expect(callByName).toHaveBeenNthCalledWith(2, ENV_METHODS.bootstrapEnvironmentHelper, 'w1');
    expect(callByName).toHaveBeenNthCalledWith(3, ENV_METHODS.getSandboxCapabilities, '');
    expect(callByName).toHaveBeenNthCalledWith(4, ENV_METHODS.getSandboxCapabilities, 'w1');
  });

  it('normalizes sandbox & helper fields across ProjectConfig, Workspace, ThreadInfo, Snapshot, Event, EnvironmentStatus, and ProbeResult', () => {
    expect(normalizeProjectSandboxConfig(null)).toBeUndefined();
    expect(normalizeHelperBundleInfo({ available: false, binaries: null, error: 'missing dir' })).toEqual({
      available: false,
      binaries: [],
      error: 'missing dir',
    });
    expect(normalizeSandboxCapabilities(null)).toEqual({
      os: '',
      arch: '',
      backend: 'none',
      available: false,
      networkIsolation: false,
      fsReadOnlyEnforced: false,
      detail: '',
    });
    expect(normalizeHelperBootstrapResult(null)).toMatchObject({
      target: '',
      helperPath: '',
      uploaded: false,
      verified: false,
    });

    const cfg = normalizeProjectConfig({
      version: 1,
      environment: {
        target: 'remote',
        host: 'dev.internal',
        sandbox: {
          mode: 'strict',
          network: 'deny',
          readOnlyPaths: ['/opt/sdk'],
          writablePaths: ['/tmp/out'],
          denyPaths: ['~/.secret'],
          scrubEnv: true,
          allowFallback: false,
        },
        helperMode: 'required',
        helperPath: '/home/dev/.apex/bin/apex-remote',
        remoteDaemonAddr: 'dev.internal:8443',
        remoteTlsCaCert: '/etc/ssl/ca.pem',
      },
    });
    expect(cfg.environment?.sandbox).toEqual({
      mode: 'strict',
      network: 'deny',
      readOnlyPaths: ['/opt/sdk'],
      writablePaths: ['/tmp/out'],
      denyPaths: ['~/.secret'],
      scrubEnv: true,
      allowFallback: false,
    });
    expect(cfg.environment?.helperMode).toBe('required');
    expect(cfg.environment?.helperPath).toBe('/home/dev/.apex/bin/apex-remote');
    expect(cfg.environment?.remoteDaemonAddr).toBe('dev.internal:8443');
    expect(cfg.environment?.remoteTlsCaCert).toBe('/etc/ssl/ca.pem');

    const ws = normalizeWorkspace({
      id: 'w1',
      name: 'demo',
      roots: ['/work/demo'],
      kind: 'single-repo',
      pinned: false,
      repos: [],
      sandboxMode: 'strict',
    });
    expect(ws?.sandboxMode).toBe('strict');

    const ti = normalizeThreadInfo({
      threadId: 't1',
      title: 'Sandboxed',
      workspaceId: 'w1',
      harness: 'claude',
      state: 'idle',
      sandboxMode: 'workspace',
      sandboxBackend: 'seatbelt',
    });
    expect(ti?.sandboxMode).toBe('workspace');
    expect(ti?.sandboxBackend).toBe('seatbelt');

    const snap = normalizeSessionSnapshot({
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Sandboxed',
      state: 'idle',
      harness: 'claude',
      sandboxMode: 'strict',
      sandboxBackend: 'bwrap',
    });
    expect(snap.sandboxMode).toBe('strict');
    expect(snap.sandboxBackend).toBe('bwrap');

    const ev = normalizeSessionEvent({
      seq: 9,
      threadId: 't1',
      kind: 'state',
      state: 'running',
      sandboxMode: 'strict',
      sandboxBackend: 'bwrap',
    });
    expect(ev?.sandboxMode).toBe('strict');
    expect(ev?.sandboxBackend).toBe('bwrap');

    const evEmpty = normalizeSessionEvent({
      seq: 10,
      threadId: 't1',
      kind: 'state',
      state: 'idle',
      sandboxMode: '',
      sandboxBackend: '',
    });
    expect(evEmpty?.sandboxMode).toBeUndefined();
    expect(evEmpty?.sandboxBackend).toBeUndefined();

    const envStatus = normalizeEnvironmentStatus({
      workspaceId: 'w1',
      repoRoot: '/work/demo',
      target: 'tart',
      state: 'running',
      summary: 'tart (ubuntu-dev)',
      hostOs: 'darwin',
      supportedOnHost: true,
      forwardMcp: false,
      canStart: false,
      canStop: true,
      canAttach: true,
      checkedAt: '2026-12-21T14:00:00Z',
      sandboxMode: 'strict',
      sandboxNetwork: 'deny',
      sandboxBackend: 'bwrap',
      helperMode: 'required',
      helperInstalled: true,
      helperVersion: '0.2.0',
      helperPath: '/home/admin/.apex/bin/apex-remote',
    });
    expect(envStatus).toMatchObject({
      sandboxMode: 'strict',
      sandboxNetwork: 'deny',
      sandboxBackend: 'bwrap',
      helperMode: 'required',
      helperInstalled: true,
      helperVersion: '0.2.0',
      helperPath: '/home/admin/.apex/bin/apex-remote',
    });

    const probe = normalizeEnvironmentProbeResult({
      status: envStatus,
      reachable: true,
      guestOs: 'Linux aarch64',
      guestWorkDirOk: true,
      availableAgents: ['claude'],
      helperInstalled: true,
      helperVersion: '0.2.0',
      helperPath: '/home/admin/.apex/bin/apex-remote',
      sandboxCaps: {
        os: 'linux',
        arch: 'arm64',
        backend: 'bwrap',
        available: true,
        networkIsolation: true,
        fsReadOnlyEnforced: true,
        detail: 'bubblewrap ready',
      },
    });
    expect(probe.helperInstalled).toBe(true);
    expect(probe.helperVersion).toBe('0.2.0');
    expect(probe.helperPath).toBe('/home/admin/.apex/bin/apex-remote');
    expect(probe.sandboxCaps).toEqual({
      os: 'linux',
      arch: 'arm64',
      backend: 'bwrap',
      available: true,
      networkIsolation: true,
      fsReadOnlyEnforced: true,
      detail: 'bubblewrap ready',
    });
  });

  it('invokes VoiceService and extended VaultService (import + entry requests) RPCs and events', async () => {
    expect(VOICE_SERVICE_FQN).toBe('apex/app/internal/shell.VoiceService');
    expect(VOICE_METHODS.status).toBe('apex/app/internal/shell.VoiceService.Status');
    expect(VOICE_METHODS.updateConfig).toBe('apex/app/internal/shell.VoiceService.UpdateConfig');
    expect(VOICE_METHODS.installEngine).toBe('apex/app/internal/shell.VoiceService.InstallEngine');
    expect(VOICE_METHODS.downloadModel).toBe('apex/app/internal/shell.VoiceService.DownloadModel');
    expect(VOICE_METHODS.warmUp).toBe('apex/app/internal/shell.VoiceService.WarmUp');
    expect(VOICE_METHODS.transcribeAudio).toBe('apex/app/internal/shell.VoiceService.TranscribeAudio');
    expect(EVENT_VOICE_STATUS).toBe('voice:status');
    expect(EVENTS.voiceStatus).toBe('voice:status');

    expect(VAULT_METHODS.previewBrowserImport).toBe(
      'apex/app/internal/shell.VaultService.PreviewBrowserImport',
    );
    expect(VAULT_METHODS.importBrowserPasswords).toBe(
      'apex/app/internal/shell.VaultService.ImportBrowserPasswords',
    );
    expect(VAULT_METHODS.listPendingRequests).toBe(
      'apex/app/internal/shell.VaultService.ListPendingRequests',
    );
    expect(VAULT_METHODS.resolvePendingRequest).toBe(
      'apex/app/internal/shell.VaultService.ResolvePendingRequest',
    );
    expect(EVENT_VAULT_REQUESTS_CHANGED).toBe('vault:requests-changed');
    expect(EVENTS.vaultRequestsChanged).toBe('vault:requests-changed');

    const { adapter, callByName, emit } = makeMockAdapter();
    const client = createWailsBackend(adapter);

    callByName
      .mockResolvedValueOnce({
        config: {
          enabled: true,
          modelId: 'base.en',
          autoSend: false,
          livePreview: true,
          holdDelayMs: 300,
          language: 'en',
        },
        engineInstalled: true,
        engineKind: 'whisper-server',
        serverRunning: true,
        activeModelId: 'base.en',
        activeModelReady: true,
        downloading: false,
        downloadProgress: 0,
        models: [
          {
            id: 'base.en',
            name: 'Base (English)',
            filename: 'ggml-base.en.bin',
            sizeBytes: 147964211,
            sizeLabel: '148 MB',
            description: 'Default',
            multilingual: false,
            installed: true,
          },
        ],
      })
      .mockResolvedValueOnce({
        text: 'hello apex',
        durationMs: 240,
        modelId: 'base.en',
        engineKind: 'whisper-server',
        isPreview: false,
      })
      .mockResolvedValueOnce({
        detectedFormat: 'chrome',
        totalRows: 1,
        validRows: 1,
        duplicateCount: 0,
        skippedCount: 0,
        entries: [{ row: 2, name: 'GitHub', domains: ['github.com'], username: 'alice' }],
      })
      .mockResolvedValueOnce({
        detectedFormat: 'chrome',
        imported: 1,
        updated: 0,
        skipped: 0,
        authCodesImported: 0,
      })
      .mockResolvedValueOnce([
        {
          id: 'vreq_1',
          threadId: 't1',
          kind: 'secret',
          name: 'OpenAI Key',
          reason: 'Run script',
          envVar: 'OPENAI_API_KEY',
        },
      ])
      .mockResolvedValueOnce({
        requestId: 'vreq_1',
        approved: true,
        credential: {
          id: 'cred_1',
          name: 'OpenAI Key',
          kind: 'secret',
          scope: 'global',
          hasSecret: true,
          envVar: 'OPENAI_API_KEY',
          createdAt: '2026-12-22T00:00:00Z',
          updatedAt: '2026-12-22T00:00:00Z',
        },
      });

    const voiceStatus = await client.getVoiceStatus();
    expect(voiceStatus.engineInstalled).toBe(true);
    expect(voiceStatus.models[0]?.id).toBe('base.en');

    const tr = await client.transcribeAudio({ audioBase64: 'UklGRg==', isPreview: false });
    expect(tr.text).toBe('hello apex');

    const prev = await client.previewBrowserImport('name,url,username,password\nGitHub,https://github.com,alice,pw');
    expect(prev.detectedFormat).toBe('chrome');
    expect(prev.entries[0]?.domains).toEqual(['github.com']);

    const imp = await client.importBrowserPasswords({ csvText: '...' });
    expect(imp.imported).toBe(1);

    const reqs = await client.listPendingVaultRequests();
    expect(reqs).toHaveLength(1);
    expect(reqs[0]?.envVar).toBe('OPENAI_API_KEY');

    const resolved = await client.resolvePendingVaultRequest({
      requestId: 'vreq_1',
      approved: true,
      credential: { name: 'OpenAI Key', kind: 'secret', envVar: 'OPENAI_API_KEY', value: 'sk-test' },
    });
    expect(resolved.approved).toBe(true);
    expect(resolved.credential?.id).toBe('cred_1');

    const voiceEvents: string[] = [];
    const unsubVoice = client.onVoiceStatus((st) => voiceEvents.push(st.activeModelId));
    emit(EVENT_VOICE_STATUS, { activeModelId: 'small.en', config: { modelId: 'small.en' } });
    unsubVoice();
    expect(voiceEvents).toEqual(['small.en']);

    const reqEvents: number[] = [];
    const unsubReq = client.onVaultRequestsChanged((list) => reqEvents.push(list.length));
    emit(EVENT_VAULT_REQUESTS_CHANGED, [{ id: 'vreq_2', kind: 'password', name: 'Site', reason: 'Login' }]);
    unsubReq();
    expect(reqEvents).toEqual([1]);

    // Auto browser discovery, export scan, and .env import RPCs
    expect(VAULT_METHODS.detectBrowsers).toBe('apex/app/internal/shell.VaultService.DetectBrowsers');
    expect(VAULT_METHODS.scanBrowserExports).toBe(
      'apex/app/internal/shell.VaultService.ScanBrowserExports',
    );
    expect(VAULT_METHODS.launchBrowserExport).toBe(
      'apex/app/internal/shell.VaultService.LaunchBrowserExport',
    );
    expect(VAULT_METHODS.previewBrowserImportFile).toBe(
      'apex/app/internal/shell.VaultService.PreviewBrowserImportFile',
    );
    expect(VAULT_METHODS.importBrowserPasswordFile).toBe(
      'apex/app/internal/shell.VaultService.ImportBrowserPasswordFile',
    );
    expect(VAULT_METHODS.scanDotEnvFiles).toBe(
      'apex/app/internal/shell.VaultService.ScanDotEnvFiles',
    );
    expect(VAULT_METHODS.previewDotEnv).toBe('apex/app/internal/shell.VaultService.PreviewDotEnv');
    expect(VAULT_METHODS.previewDotEnvFile).toBe(
      'apex/app/internal/shell.VaultService.PreviewDotEnvFile',
    );
    expect(VAULT_METHODS.importDotEnv).toBe('apex/app/internal/shell.VaultService.ImportDotEnv');

    callByName
      .mockResolvedValueOnce([
        {
          id: 'edge',
          name: 'Microsoft Edge',
          installed: true,
          profileFound: true,
          exportUrl: 'edge://wallet/passwords',
          exportSteps: 'Export',
          canLaunchExport: true,
        },
      ])
      .mockResolvedValueOnce([
        {
          path: 'C:\\Users\\demo\\Downloads\\Opera Passwords.csv',
          filename: 'Opera Passwords.csv',
          dirLabel: 'Downloads',
          browserHint: 'Opera',
          detectedFormat: 'opera',
          totalRows: 2,
          validRows: 2,
          duplicateCount: 0,
          sizeBytes: 256,
          modTime: '2026-12-22T00:00:00Z',
        },
      ])
      .mockResolvedValueOnce([
        {
          path: '/repo/.env.local',
          relPath: '.env.local',
          filename: '.env.local',
          workspaceId: 'w1',
          workspaceName: 'repo',
          inferredEnvTag: 'dev',
          totalKeys: 3,
          secretKeys: 2,
          duplicateCount: 0,
          sizeBytes: 120,
          modTime: '2026-12-22T00:00:00Z',
        },
      ])
      .mockResolvedValueOnce({
        filename: '.env.local',
        inferredEnvTag: 'dev',
        totalLines: 3,
        validKeys: 2,
        secretKeys: 1,
        duplicateCount: 0,
        skippedCount: 0,
        entries: [
          { line: 1, key: 'OPENAI_API_KEY', suggestedName: 'OPENAI_API_KEY', likelySecret: true, valueLength: 18 },
        ],
      })
      .mockResolvedValueOnce({ filename: '.env.local', imported: 1, updated: 0, skipped: 0 });

    const browsers = await client.detectBrowsers();
    expect(browsers).toHaveLength(1);
    expect(browsers[0]?.id).toBe('edge');

    const exportsFound = await client.scanBrowserExports();
    expect(exportsFound).toHaveLength(1);
    expect(exportsFound[0]?.browserHint).toBe('Opera');

    const dotEnvs = await client.scanDotEnvFiles();
    expect(dotEnvs).toHaveLength(1);
    expect(dotEnvs[0]?.inferredEnvTag).toBe('dev');

    const dotEnvPrev = await client.previewDotEnv('OPENAI_API_KEY=sk-test', '.env.local');
    expect(dotEnvPrev.entries[0]?.likelySecret).toBe(true);

    const dotEnvRes = await client.importDotEnv({ filePath: '/repo/.env.local', secretsOnly: true });
    expect(dotEnvRes.imported).toBe(1);
  });
});
