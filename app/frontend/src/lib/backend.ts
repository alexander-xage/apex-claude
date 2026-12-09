import { Call, Events } from '@wailsio/runtime';
import type { WindowInfo, WorkspaceInfo } from './types';

export const APP_SERVICE_FQN = 'apex/app/internal/shell.AppService';

export const METHODS = {
  getWorkspaceInfo: `${APP_SERVICE_FQN}.GetWorkspaceInfo`,
  listWindows: `${APP_SERVICE_FQN}.ListWindows`,
  spawnSecondaryWindow: `${APP_SERVICE_FQN}.SpawnSecondaryWindow`,
  focusWindow: `${APP_SERVICE_FQN}.FocusWindow`,
  closeWindow: `${APP_SERVICE_FQN}.CloseWindow`,
} as const;

export const EVENTS = {
  windowsChanged: 'windows:changed',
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
}

function isWindowInfo(value: unknown): value is WindowInfo {
  if (typeof value !== 'object' || value === null) {
    return false;
  }
  const candidate = value as Record<string, unknown>;
  return (
    typeof candidate.id === 'string' &&
    (candidate.kind === 'main' || candidate.kind === 'secondary') &&
    typeof candidate.title === 'string'
  );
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
  };
}

export const backend: BackendClient = createWailsBackend();
