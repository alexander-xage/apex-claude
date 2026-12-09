import { Call, Events } from '@wailsio/runtime';
import type {
  AddWorkspaceRequest,
  AgentInfo,
  CreateThreadRequest,
  PermissionResponse,
  RedockEvent,
  RedockReason,
  RunState,
  SessionEvent,
  SessionSnapshot,
  ThreadInfo,
  ThreadRoster,
  WindowInfo,
  WindowKind,
  Workspace,
  WorkspaceInfo,
  WorkspaceKind,
  WorkspaceRepoInfo,
} from './types';

export const APP_SERVICE_FQN = 'apex/app/internal/shell.AppService';
export const SESSION_SERVICE_FQN = 'apex/app/internal/shell.SessionService';
export const WORKSPACE_SERVICE_FQN = 'apex/app/internal/shell.WorkspaceService';

export const METHODS = {
  getWorkspaceInfo: `${APP_SERVICE_FQN}.GetWorkspaceInfo`,
  listWindows: `${APP_SERVICE_FQN}.ListWindows`,
  spawnSecondaryWindow: `${APP_SERVICE_FQN}.SpawnSecondaryWindow`,
  focusWindow: `${APP_SERVICE_FQN}.FocusWindow`,
  closeWindow: `${APP_SERVICE_FQN}.CloseWindow`,
  detachThread: `${APP_SERVICE_FQN}.DetachThread`,
  redockThread: `${APP_SERVICE_FQN}.RedockThread`,
  focusThreadWindow: `${APP_SERVICE_FQN}.FocusThreadWindow`,
} as const;

export const SESSION_METHODS = {
  listAgents: `${SESSION_SERVICE_FQN}.ListAgents`,
  listThreads: `${SESSION_SERVICE_FQN}.ListThreads`,
  createThread: `${SESSION_SERVICE_FQN}.CreateThread`,
  restartThread: `${SESSION_SERVICE_FQN}.RestartThread`,
  stopThread: `${SESSION_SERVICE_FQN}.StopThread`,
  closeThread: `${SESSION_SERVICE_FQN}.CloseThread`,
  renameThread: `${SESSION_SERVICE_FQN}.RenameThread`,
  sendPrompt: `${SESSION_SERVICE_FQN}.SendPrompt`,
  cancelTurn: `${SESSION_SERVICE_FQN}.CancelTurn`,
  respondPermission: `${SESSION_SERVICE_FQN}.RespondPermission`,
  clearEvents: `${SESSION_SERVICE_FQN}.ClearEvents`,
  getThreadSnapshot: `${SESSION_SERVICE_FQN}.GetThreadSnapshot`,
} as const;

export const WORKSPACE_METHODS = {
  listWorkspaces: `${WORKSPACE_SERVICE_FQN}.ListWorkspaces`,
  addWorkspace: `${WORKSPACE_SERVICE_FQN}.AddWorkspace`,
  removeWorkspace: `${WORKSPACE_SERVICE_FQN}.RemoveWorkspace`,
  pinWorkspace: `${WORKSPACE_SERVICE_FQN}.PinWorkspace`,
  renameWorkspace: `${WORKSPACE_SERVICE_FQN}.RenameWorkspace`,
} as const;

export const EVENTS = {
  windowsChanged: 'windows:changed',
  windowRedocked: 'window:redocked',
  sessionEvent: 'session:event',
  threadsChanged: 'threads:changed',
  workspacesChanged: 'workspaces:changed',
} as const;

export interface WailsAdapter {
  callByName(methodName: string, ...args: unknown[]): Promise<unknown>;
  onEvent(eventName: string, callback: (event: { data: unknown }) => void): () => void;
}

export interface BackendClient {
  // AppService (CP0 + CP3)
  getWorkspaceInfo(): Promise<WorkspaceInfo>;
  listWindows(): Promise<WindowInfo[]>;
  spawnSecondaryWindow(title: string): Promise<WindowInfo>;
  focusWindow(id: string): Promise<void>;
  closeWindow(id: string): Promise<void>;
  detachThread(threadId: string): Promise<WindowInfo>;
  redockThread(threadId: string): Promise<void>;
  focusThreadWindow(threadId: string): Promise<void>;
  onWindowsChanged(handler: (windows: WindowInfo[]) => void): () => void;
  onWindowRedocked(handler: (event: RedockEvent) => void): () => void;

  // WorkspaceService (CP2)
  listWorkspaces(): Promise<Workspace[]>;
  addWorkspace(req: AddWorkspaceRequest): Promise<Workspace>;
  removeWorkspace(id: string): Promise<void>;
  pinWorkspace(id: string, pinned: boolean): Promise<void>;
  renameWorkspace(id: string, name: string): Promise<void>;
  onWorkspacesChanged(handler: (workspaces: Workspace[]) => void): () => void;

  // SessionService (CP2 multi-thread)
  listAgents(): Promise<AgentInfo[]>;
  listThreads(): Promise<ThreadRoster>;
  createThread(req: CreateThreadRequest): Promise<ThreadInfo>;
  restartThread(threadId: string): Promise<ThreadInfo>;
  stopThread(threadId: string): Promise<void>;
  closeThread(threadId: string): Promise<void>;
  renameThread(threadId: string, title: string): Promise<void>;
  sendPrompt(threadId: string, text: string): Promise<void>;
  cancelTurn(threadId: string): Promise<void>;
  respondPermission(threadId: string, req: PermissionResponse): Promise<void>;
  clearEvents(threadId: string): Promise<void>;
  getThreadSnapshot(threadId: string): Promise<SessionSnapshot>;
  onSessionEvent(handler: (event: SessionEvent) => void): () => void;
  onThreadsChanged(handler: (roster: ThreadRoster) => void): () => void;
}

const DEFAULT_BADGES: Record<string, string> = {
  agy: 'AGY',
  claude: 'CLD',
  codex: 'CDX',
  gemini: 'GEM',
};

export function harnessBadge(harness: string, agents?: AgentInfo[]): string {
  const matched = agents?.find((a) => a.id === harness);
  if (matched?.badge) {
    return matched.badge;
  }
  const key = harness.toLowerCase();
  if (DEFAULT_BADGES[key]) {
    return DEFAULT_BADGES[key];
  }
  return (harness || 'AGT').slice(0, 3).toUpperCase();
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isWindowKind(value: unknown): value is WindowKind {
  return value === 'main' || value === 'secondary' || value === 'detached';
}

function isRedockReason(value: unknown): value is RedockReason {
  return value === 'redock' || value === 'closed' || value === 'terminated';
}

export function normalizeWindowInfo(raw: unknown): WindowInfo | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (
    typeof candidate.id !== 'string' ||
    !isWindowKind(candidate.kind) ||
    typeof candidate.title !== 'string'
  ) {
    return null;
  }
  const win: WindowInfo = {
    id: candidate.id,
    kind: candidate.kind,
    title: candidate.title,
  };
  if (typeof candidate.threadId === 'string' && candidate.threadId.length > 0) {
    win.threadId = candidate.threadId;
  }
  return win;
}

export function normalizeRedockEvent(raw: unknown): RedockEvent | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (
    typeof candidate.threadId !== 'string' ||
    candidate.threadId.length === 0 ||
    typeof candidate.windowId !== 'string' ||
    candidate.windowId.length === 0 ||
    !isRedockReason(candidate.reason)
  ) {
    return null;
  }
  return {
    threadId: candidate.threadId,
    windowId: candidate.windowId,
    reason: candidate.reason,
  };
}

function isRunState(value: unknown): value is RunState {
  return (
    value === 'stopped' ||
    value === 'starting' ||
    value === 'idle' ||
    value === 'running' ||
    value === 'waiting-permission' ||
    value === 'error'
  );
}

function isWorkspaceKind(value: unknown): value is WorkspaceKind {
  return value === 'single-repo' || value === 'multi-repo' || value === 'directory';
}

/**
 * Unwraps a single-element tuple `[payload]` if Wails event dispatch wraps the event data.
 */
export function unwrapEventData(raw: unknown): unknown {
  if (Array.isArray(raw) && raw.length === 1) {
    return raw[0];
  }
  return raw;
}

/**
 * Accepts either a direct WindowInfo[] or a single-element tuple [WindowInfo[]]
 * depending on how Wails event dispatch delivers the payload.
 */
export function normalizeWindowList(raw: unknown): WindowInfo[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate.map(normalizeWindowInfo).filter((w): w is WindowInfo => w !== null);
}

export function normalizeAgentList(raw: unknown): AgentInfo[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const out: AgentInfo[] = [];
  for (const item of raw) {
    if (!isRecord(item)) continue;
    if (typeof item.id !== 'string' || typeof item.name !== 'string') continue;
    const badge =
      typeof item.badge === 'string' && item.badge.length > 0
        ? item.badge
        : harnessBadge(item.id);
    out.push({
      id: item.id,
      name: item.name,
      badge,
      available: Boolean(item.available),
      detail: typeof item.detail === 'string' ? item.detail : undefined,
    });
  }
  return out;
}

function normalizeRepoInfo(raw: unknown): WorkspaceRepoInfo | null {
  if (!isRecord(raw) || typeof raw.path !== 'string') {
    return null;
  }
  return {
    path: raw.path,
    name: typeof raw.name === 'string' ? raw.name : '',
    branch: typeof raw.branch === 'string' ? raw.branch : '',
  };
}

export function normalizeWorkspace(raw: unknown): Workspace | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.id !== 'string') {
    return null;
  }
  const roots = Array.isArray(candidate.roots)
    ? candidate.roots.filter((r): r is string => typeof r === 'string')
    : [];
  const repos = Array.isArray(candidate.repos)
    ? candidate.repos.map(normalizeRepoInfo).filter((r): r is WorkspaceRepoInfo => r !== null)
    : [];
  return {
    id: candidate.id,
    name: typeof candidate.name === 'string' ? candidate.name : candidate.id,
    roots,
    kind: isWorkspaceKind(candidate.kind) ? candidate.kind : 'directory',
    pinned: Boolean(candidate.pinned),
    repos,
  };
}

export function normalizeWorkspaceList(raw: unknown): Workspace[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate.map(normalizeWorkspace).filter((w): w is Workspace => w !== null);
}

export function normalizeThreadInfo(raw: unknown): ThreadInfo | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.threadId !== 'string' || !candidate.threadId) {
    return null;
  }
  return {
    threadId: candidate.threadId,
    title: typeof candidate.title === 'string' ? candidate.title : candidate.threadId,
    workspaceId: typeof candidate.workspaceId === 'string' ? candidate.workspaceId : '',
    harness: typeof candidate.harness === 'string' ? candidate.harness : 'agy',
    cwd: typeof candidate.cwd === 'string' ? candidate.cwd : '',
    branch: typeof candidate.branch === 'string' ? candidate.branch : '',
    state: isRunState(candidate.state) ? candidate.state : 'stopped',
    sessionId: typeof candidate.sessionId === 'string' ? candidate.sessionId : '',
    model: typeof candidate.model === 'string' ? candidate.model : '',
    error: typeof candidate.error === 'string' ? candidate.error : '',
    createdAt: typeof candidate.createdAt === 'string' ? candidate.createdAt : '',
  };
}

export function normalizeThreadRoster(raw: unknown): ThreadRoster | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.version !== 'number') {
    return null;
  }
  const threads = Array.isArray(candidate.threads)
    ? candidate.threads.map(normalizeThreadInfo).filter((t): t is ThreadInfo => t !== null)
    : [];
  return {
    version: candidate.version,
    threads,
  };
}

export function normalizeSessionEvent(raw: unknown): SessionEvent | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (
    typeof candidate.seq !== 'number' ||
    typeof candidate.kind !== 'string' ||
    typeof candidate.threadId !== 'string' ||
    candidate.threadId.length === 0
  ) {
    return null;
  }
  return candidate as unknown as SessionEvent;
}

export function normalizeSessionSnapshot(raw: unknown): SessionSnapshot {
  const src = isRecord(raw) ? raw : {};
  return {
    threadId: typeof src.threadId === 'string' ? src.threadId : '',
    workspaceId: typeof src.workspaceId === 'string' ? src.workspaceId : '',
    title: typeof src.title === 'string' ? src.title : '',
    sessionId: typeof src.sessionId === 'string' ? src.sessionId : '',
    state: isRunState(src.state) ? src.state : 'stopped',
    harness: typeof src.harness === 'string' ? src.harness : '',
    model: typeof src.model === 'string' ? src.model : '',
    branch: typeof src.branch === 'string' ? src.branch : '',
    cwd: typeof src.cwd === 'string' ? src.cwd : '',
    permissionMode: typeof src.permissionMode === 'string' ? src.permissionMode : '',
    error: typeof src.error === 'string' ? src.error : '',
    lastSeq: typeof src.lastSeq === 'number' ? src.lastSeq : 0,
    truncated: Boolean(src.truncated),
    pendingPermissions: Array.isArray(src.pendingPermissions)
      ? (src.pendingPermissions as SessionSnapshot['pendingPermissions'])
      : [],
    events: Array.isArray(src.events) ? (src.events as SessionEvent[]) : [],
  };
}

export function formatError(err: unknown): string {
  if (err instanceof Error && err.message) {
    return err.message;
  }
  if (typeof err === 'string' && err.length > 0) {
    return err;
  }
  if (typeof err === 'object' && err !== null && 'message' in err) {
    const msg = (err as { message?: unknown }).message;
    if (typeof msg === 'string' && msg.length > 0) {
      return msg;
    }
  }
  return 'Unexpected backend error';
}

const defaultAdapter: WailsAdapter = {
  callByName: (methodName, ...args) => Call.ByName(methodName, ...args),
  onEvent: (eventName, callback) => Events.On(eventName, (ev) => callback({ data: ev.data })),
};

export function createWailsBackend(adapter: WailsAdapter = defaultAdapter): BackendClient {
  return {
    async getWorkspaceInfo(): Promise<WorkspaceInfo> {
      const result = await adapter.callByName(METHODS.getWorkspaceInfo);
      return result as WorkspaceInfo;
    },

    async listWindows(): Promise<WindowInfo[]> {
      const result = await adapter.callByName(METHODS.listWindows);
      return normalizeWindowList(result);
    },

    async spawnSecondaryWindow(title: string): Promise<WindowInfo> {
      const result = await adapter.callByName(METHODS.spawnSecondaryWindow, title);
      return result as WindowInfo;
    },

    async focusWindow(id: string): Promise<void> {
      await adapter.callByName(METHODS.focusWindow, id);
    },

    async closeWindow(id: string): Promise<void> {
      await adapter.callByName(METHODS.closeWindow, id);
    },

    async detachThread(threadId: string): Promise<WindowInfo> {
      const result = await adapter.callByName(METHODS.detachThread, threadId);
      const win = normalizeWindowInfo(result);
      if (!win) {
        throw new Error('Invalid window response from backend');
      }
      return win;
    },

    async redockThread(threadId: string): Promise<void> {
      await adapter.callByName(METHODS.redockThread, threadId);
    },

    async focusThreadWindow(threadId: string): Promise<void> {
      await adapter.callByName(METHODS.focusThreadWindow, threadId);
    },

    onWindowsChanged(handler: (windows: WindowInfo[]) => void): () => void {
      return adapter.onEvent(EVENTS.windowsChanged, (event) => {
        handler(normalizeWindowList(event.data));
      });
    },

    onWindowRedocked(handler: (event: RedockEvent) => void): () => void {
      return adapter.onEvent(EVENTS.windowRedocked, (event) => {
        const parsed = normalizeRedockEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    async listWorkspaces(): Promise<Workspace[]> {
      const result = await adapter.callByName(WORKSPACE_METHODS.listWorkspaces);
      return normalizeWorkspaceList(result);
    },

    async addWorkspace(req: AddWorkspaceRequest): Promise<Workspace> {
      const result = await adapter.callByName(WORKSPACE_METHODS.addWorkspace, req);
      const ws = normalizeWorkspace(result);
      if (!ws) {
        throw new Error('Invalid workspace response from backend');
      }
      return ws;
    },

    async removeWorkspace(id: string): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.removeWorkspace, id);
    },

    async pinWorkspace(id: string, pinned: boolean): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.pinWorkspace, id, pinned);
    },

    async renameWorkspace(id: string, name: string): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.renameWorkspace, id, name);
    },

    onWorkspacesChanged(handler: (workspaces: Workspace[]) => void): () => void {
      return adapter.onEvent(EVENTS.workspacesChanged, (event) => {
        handler(normalizeWorkspaceList(event.data));
      });
    },

    async listAgents(): Promise<AgentInfo[]> {
      const result = await adapter.callByName(SESSION_METHODS.listAgents);
      return normalizeAgentList(result);
    },

    async listThreads(): Promise<ThreadRoster> {
      const result = await adapter.callByName(SESSION_METHODS.listThreads);
      return normalizeThreadRoster(result) ?? { version: 0, threads: [] };
    },

    async createThread(req: CreateThreadRequest): Promise<ThreadInfo> {
      const result = await adapter.callByName(SESSION_METHODS.createThread, req);
      const info = normalizeThreadInfo(result);
      if (!info) {
        throw new Error('Invalid thread response from backend');
      }
      return info;
    },

    async restartThread(threadId: string): Promise<ThreadInfo> {
      const result = await adapter.callByName(SESSION_METHODS.restartThread, threadId);
      const info = normalizeThreadInfo(result);
      if (!info) {
        throw new Error('Invalid thread response from backend');
      }
      return info;
    },

    async stopThread(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.stopThread, threadId);
    },

    async closeThread(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.closeThread, threadId);
    },

    async renameThread(threadId: string, title: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.renameThread, threadId, title);
    },

    async sendPrompt(threadId: string, text: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.sendPrompt, threadId, text);
    },

    async cancelTurn(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.cancelTurn, threadId);
    },

    async respondPermission(threadId: string, req: PermissionResponse): Promise<void> {
      await adapter.callByName(SESSION_METHODS.respondPermission, threadId, req);
    },

    async clearEvents(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.clearEvents, threadId);
    },

    async getThreadSnapshot(threadId: string): Promise<SessionSnapshot> {
      const result = await adapter.callByName(SESSION_METHODS.getThreadSnapshot, threadId);
      return normalizeSessionSnapshot(result);
    },

    onSessionEvent(handler: (event: SessionEvent) => void): () => void {
      return adapter.onEvent(EVENTS.sessionEvent, (event) => {
        const parsed = normalizeSessionEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    onThreadsChanged(handler: (roster: ThreadRoster) => void): () => void {
      return adapter.onEvent(EVENTS.threadsChanged, (event) => {
        const parsed = normalizeThreadRoster(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },
  };
}

export const backend: BackendClient = createWailsBackend();
