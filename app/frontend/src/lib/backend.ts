import { Call, Events } from '@wailsio/runtime';
import type {
  AgentInfo,
  PermissionResponse,
  SessionEvent,
  SessionSnapshot,
  StartSessionRequest,
  WindowInfo,
  WorkspaceInfo,
} from './types';

export const APP_SERVICE_FQN = 'apex/app/internal/shell.AppService';
export const SESSION_SERVICE_FQN = 'apex/app/internal/shell.SessionService';

export const METHODS = {
  getWorkspaceInfo: `${APP_SERVICE_FQN}.GetWorkspaceInfo`,
  listWindows: `${APP_SERVICE_FQN}.ListWindows`,
  spawnSecondaryWindow: `${APP_SERVICE_FQN}.SpawnSecondaryWindow`,
  focusWindow: `${APP_SERVICE_FQN}.FocusWindow`,
  closeWindow: `${APP_SERVICE_FQN}.CloseWindow`,
} as const;

export const SESSION_METHODS = {
  startSession: `${SESSION_SERVICE_FQN}.StartSession`,
  stopSession: `${SESSION_SERVICE_FQN}.StopSession`,
  sendPrompt: `${SESSION_SERVICE_FQN}.SendPrompt`,
  cancelTurn: `${SESSION_SERVICE_FQN}.CancelTurn`,
  respondPermission: `${SESSION_SERVICE_FQN}.RespondPermission`,
  getSessionSnapshot: `${SESSION_SERVICE_FQN}.GetSessionSnapshot`,
  clearEvents: `${SESSION_SERVICE_FQN}.ClearEvents`,
  listAgents: `${SESSION_SERVICE_FQN}.ListAgents`,
} as const;

export const EVENTS = {
  windowsChanged: 'windows:changed',
  sessionEvent: 'session:event',
} as const;

export interface WailsAdapter {
  callByName(methodName: string, ...args: unknown[]): Promise<unknown>;
  onEvent(eventName: string, callback: (event: { data: unknown }) => void): () => void;
}

export interface BackendClient {
  getWorkspaceInfo(): Promise<WorkspaceInfo>;
  listWindows(): Promise<WindowInfo[]>;
  spawnSecondaryWindow(title: string): Promise<WindowInfo>;
  focusWindow(id: string): Promise<void>;
  closeWindow(id: string): Promise<void>;
  onWindowsChanged(handler: (windows: WindowInfo[]) => void): () => void;

  startSession(req?: StartSessionRequest): Promise<SessionSnapshot>;
  stopSession(): Promise<void>;
  sendPrompt(text: string): Promise<void>;
  cancelTurn(): Promise<void>;
  respondPermission(req: PermissionResponse): Promise<void>;
  getSessionSnapshot(): Promise<SessionSnapshot>;
  clearEvents(): Promise<void>;
  listAgents(): Promise<AgentInfo[]>;
  onSessionEvent(handler: (event: SessionEvent) => void): () => void;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isWindowInfo(value: unknown): value is WindowInfo {
  if (!isRecord(value)) {
    return false;
  }
  return (
    typeof value.id === 'string' &&
    (value.kind === 'main' || value.kind === 'secondary') &&
    typeof value.title === 'string'
  );
}

function isAgentInfo(value: unknown): value is AgentInfo {
  if (!isRecord(value)) {
    return false;
  }
  return (
    typeof value.id === 'string' &&
    typeof value.name === 'string' &&
    typeof value.available === 'boolean'
  );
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
  return candidate.filter(isWindowInfo);
}

export function normalizeAgentList(raw: unknown): AgentInfo[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  return raw.filter(isAgentInfo);
}

export function normalizeSessionEvent(raw: unknown): SessionEvent | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (typeof candidate.seq !== 'number' || typeof candidate.kind !== 'string') {
    return null;
  }
  return candidate as unknown as SessionEvent;
}

export function normalizeSessionSnapshot(raw: unknown): SessionSnapshot {
  const src = isRecord(raw) ? raw : {};
  return {
    sessionId: typeof src.sessionId === 'string' ? src.sessionId : '',
    state: typeof src.state === 'string' ? (src.state as SessionSnapshot['state']) : 'stopped',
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

    onWindowsChanged(handler: (windows: WindowInfo[]) => void): () => void {
      return adapter.onEvent(EVENTS.windowsChanged, (event) => {
        handler(normalizeWindowList(event.data));
      });
    },

    async startSession(req: StartSessionRequest = {}): Promise<SessionSnapshot> {
      const result = await adapter.callByName(SESSION_METHODS.startSession, req);
      return normalizeSessionSnapshot(result);
    },

    async stopSession(): Promise<void> {
      await adapter.callByName(SESSION_METHODS.stopSession);
    },

    async sendPrompt(text: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.sendPrompt, text);
    },

    async cancelTurn(): Promise<void> {
      await adapter.callByName(SESSION_METHODS.cancelTurn);
    },

    async respondPermission(req: PermissionResponse): Promise<void> {
      await adapter.callByName(SESSION_METHODS.respondPermission, req);
    },

    async getSessionSnapshot(): Promise<SessionSnapshot> {
      const result = await adapter.callByName(SESSION_METHODS.getSessionSnapshot);
      return normalizeSessionSnapshot(result);
    },

    async clearEvents(): Promise<void> {
      await adapter.callByName(SESSION_METHODS.clearEvents);
    },

    async listAgents(): Promise<AgentInfo[]> {
      const result = await adapter.callByName(SESSION_METHODS.listAgents);
      return normalizeAgentList(result);
    },

    onSessionEvent(handler: (event: SessionEvent) => void): () => void {
      return adapter.onEvent(EVENTS.sessionEvent, (event) => {
        const parsed = normalizeSessionEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },
  };
}

export const backend: BackendClient = createWailsBackend();
