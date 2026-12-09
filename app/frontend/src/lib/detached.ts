import { focusOrOpenThread, pruneThread, type LayoutState } from './layout';
import {
  applySessionEvent,
  createInitialSessionState,
  hydrateSnapshot,
  normalizeCrashCount,
  type SessionState,
} from './stream';
import type { ThreadRecord, ThreadsState } from './threads';
import type {
  RedockEvent,
  SessionEvent,
  SessionSnapshot,
  ThreadInfo,
  ThreadRoster,
  WindowInfo,
} from './types';

/**
 * Returns a map from threadId -> detached WindowInfo for all open detached OS windows.
 * `windows:changed` / `ListWindows()` is the single source of truth for the detached set.
 */
export function detachedWindowByThreadId(windows: WindowInfo[]): Map<string, WindowInfo> {
  const map = new Map<string, WindowInfo>();
  for (const win of windows) {
    if (win.kind === 'detached' && win.threadId) {
      map.set(win.threadId, win);
    }
  }
  return map;
}

/**
 * Removes any currently detached thread tabs from the main window's pane layout
 * so a thread is never duplicated across main panes and a floating OS window.
 */
export function pruneDetachedFromLayout(layout: LayoutState, windows: WindowInfo[]): LayoutState {
  let next = layout;
  for (const win of windows) {
    if (win.kind === 'detached' && win.threadId) {
      next = pruneThread(next, win.threadId);
    }
  }
  return next;
}

/**
 * Applies a backend `window:redocked` event to the main window's pane layout:
 * - `redock`: explicit re-dock (button / Cmd+Shift+O / CloseWindow) -> focus or open in active pane
 *   if the thread still exists in the roster.
 * - `closed`: OS window close button -> silently re-dock to sidebar without opening a pane.
 * - `terminated`: CloseThread -> no-op (roster prune removes the thread).
 */
export function applyRedockEvent(
  layout: LayoutState,
  threads: ThreadsState,
  ev: RedockEvent,
): LayoutState {
  if (ev.reason !== 'redock') {
    return layout;
  }
  if (!ev.threadId || !(ev.threadId in threads.byId)) {
    return layout;
  }
  return focusOrOpenThread(layout, ev.threadId);
}

/**
 * Formats the detached window document title to match the Go backend's SetWindowTitle format.
 */
export function formatDetachedDocumentTitle(title: string): string {
  const clean = title.trim();
  return clean ? `${clean} — ApexCode` : 'ApexCode';
}

export interface DetachedThreadModel {
  windowId: string;
  threadId: string;
  record: ThreadRecord;
  parentInfo: ThreadInfo | null;
  parentDetachedWindow: WindowInfo | null;
  rosterVersion: number;
  windowConfirmed: boolean;
  closed: boolean;
  terminated: boolean;
}

function initialThreadInfo(threadId: string): ThreadInfo {
  return {
    threadId,
    title: threadId,
    workspaceId: '',
    harness: 'agy',
    cwd: '',
    branch: '',
    state: 'starting',
    sessionId: '',
    model: '',
    error: '',
    createdAt: '',
  };
}

export function createDetachedThreadModel(
  windowId: string,
  threadId: string,
): DetachedThreadModel {
  return {
    windowId,
    threadId,
    record: {
      info: initialThreadInfo(threadId),
      session: createInitialSessionState(),
      hydrated: false,
      seenInRoster: false,
      bufferedEvents: [],
      unread: false,
      unreadA2A: false,
      unreadA2ACount: 0,
    },
    parentInfo: null,
    parentDetachedWindow: null,
    rosterVersion: -1,
    windowConfirmed: false,
    closed: false,
    terminated: false,
  };
}

function withRecoveryFields(
  base: ThreadInfo,
  recovering: boolean,
  crashCount: number,
): ThreadInfo {
  const next: ThreadInfo = { ...base };
  if (recovering) {
    next.recovering = true;
  } else {
    delete next.recovering;
  }
  const normalizedCount = normalizeCrashCount(crashCount);
  if (normalizedCount > 0) {
    next.crashCount = normalizedCount;
  } else {
    delete next.crashCount;
  }
  return next;
}

/**
 * Routes a live `session:event` into the detached thread model.
 * Before hydration completes, matching events are buffered in arrival order for lossless replay
 * once `GetThreadSnapshot` resolves.
 */
export function applyDetachedSessionEvent(
  model: DetachedThreadModel,
  ev: SessionEvent,
): DetachedThreadModel {
  if (ev.threadId !== model.threadId) {
    return model;
  }

  if (!model.record.hydrated) {
    return {
      ...model,
      record: {
        ...model.record,
        bufferedEvents: [...model.record.bufferedEvents, ev],
      },
    };
  }

  const nextSession = applySessionEvent(model.record.session, ev);
  if (nextSession === model.record.session) {
    return model;
  }

  const nextInfo: ThreadInfo =
    ev.kind === 'state'
      ? withRecoveryFields(
          {
            ...model.record.info,
            state: nextSession.runState,
            harness: nextSession.harness || model.record.info.harness,
            model: nextSession.model,
            branch: nextSession.branch,
            cwd: nextSession.cwd || model.record.info.cwd,
            error: nextSession.error,
            sessionId: nextSession.sessionId,
          },
          nextSession.recovering,
          nextSession.crashCount,
        )
      : model.record.info;

  return {
    ...model,
    record: {
      ...model.record,
      info: nextInfo,
      session: nextSession,
    },
  };
}

/**
 * Applies a batch of live `session:event` payloads to a detached thread in exact FIFO order.
 */
export function applyDetachedSessionEvents(
  model: DetachedThreadModel,
  events: readonly SessionEvent[],
): DetachedThreadModel {
  let next = model;
  for (const ev of events) {
    next = applyDetachedSessionEvent(next, ev);
  }
  return next;
}

/**
 * Hydrates the detached thread model from `GetThreadSnapshot(threadId)` and replays all buffered
 * events with `seq > snapshot.lastSeq`, guaranteeing zero dropped tokens mid-turn.
 */
export function applyDetachedSnapshot(
  model: DetachedThreadModel,
  snapshot: SessionSnapshot,
): DetachedThreadModel {
  if (snapshot.threadId !== model.threadId) {
    return model;
  }

  const nextSession = hydrateSnapshot(snapshot, model.record.bufferedEvents);
  const nextInfo: ThreadInfo = withRecoveryFields(
    {
      threadId: model.threadId,
      title: snapshot.title || model.record.info.title || model.threadId,
      workspaceId: snapshot.workspaceId || model.record.info.workspaceId || '',
      harness: nextSession.harness || model.record.info.harness || 'agy',
      cwd: nextSession.cwd || model.record.info.cwd || '',
      branch: nextSession.branch || model.record.info.branch || '',
      state: nextSession.runState,
      sessionId: nextSession.sessionId,
      model: nextSession.model,
      error: nextSession.error,
      createdAt: model.record.info.createdAt,
    },
    nextSession.recovering,
    nextSession.crashCount,
  );
  const parentThreadId = snapshot.parentThreadId || model.record.info.parentThreadId;
  if (parentThreadId) {
    nextInfo.parentThreadId = parentThreadId;
  }
  const workerId = snapshot.workerId || model.record.info.workerId;
  if (workerId) {
    nextInfo.workerId = workerId;
  }
  const workerRepoPath = snapshot.workerRepoPath || model.record.info.workerRepoPath;
  if (workerRepoPath) {
    nextInfo.workerRepoPath = workerRepoPath;
  }
  const role = snapshot.role || model.record.info.role;
  if (role) {
    nextInfo.role = role;
  }

  return {
    ...model,
    record: {
      info: nextInfo,
      session: nextSession,
      hydrated: true,
      seenInRoster: model.record.seenInRoster,
      bufferedEvents: [],
      unread: false,
      unreadA2A: false,
      unreadA2ACount: 0,
    },
  };
}

/**
 * Syncs the detached thread's metadata (e.g. title after `RenameThread`), tracks parent thread info
 * for header context, and detects external termination (`CloseThread`) from `threads:changed` /
 * `ListThreads` using monotonic version gating.
 */
export function applyDetachedRoster(
  model: DetachedThreadModel,
  roster: ThreadRoster,
): DetachedThreadModel {
  if (roster.version <= model.rosterVersion) {
    return model;
  }

  const info = roster.threads.find((t) => t.threadId === model.threadId);
  if (!info) {
    return {
      ...model,
      rosterVersion: roster.version,
      terminated: true,
    };
  }

  const parentInfo = info.parentThreadId
    ? (roster.threads.find((t) => t.threadId === info.parentThreadId) ?? null)
    : null;

  const nextSession = model.record.hydrated
    ? model.record.session
    : {
        ...model.record.session,
        sessionId: info.sessionId,
        runState: info.state,
        harness: info.harness,
        model: info.model,
        branch: info.branch,
        cwd: info.cwd,
        error: info.error,
        recovering: Boolean(info.recovering),
        crashCount: normalizeCrashCount(info.crashCount),
      };

  return {
    ...model,
    rosterVersion: roster.version,
    terminated: false,
    parentInfo,
    record: {
      ...model.record,
      info,
      session: nextSession,
      seenInRoster: true,
    },
  };
}

/**
 * Tracks whether this detached window is still open in the backend window roster (`ListWindows`
 * and `windows:changed`), catching a re-dock or close that occurred before mount.
 * Also tracks whether the parent thread (if any) is currently detached in its own window.
 * `closed` is monotonic because detached window IDs are never reused.
 */
export function applyDetachedWindows(
  model: DetachedThreadModel,
  windows: WindowInfo[],
): DetachedThreadModel {
  const parentId = model.record.info.parentThreadId;
  const parentDetachedWindow = parentId
    ? (windows.find((w) => w.kind === 'detached' && w.threadId === parentId) ?? null)
    : null;

  if (model.closed) {
    return parentDetachedWindow === model.parentDetachedWindow
      ? model
      : { ...model, parentDetachedWindow };
  }
  const present = windows.some((w) => w.id === model.windowId && w.kind === 'detached');
  if (present) {
    return {
      ...model,
      windowConfirmed: true,
      parentDetachedWindow,
    };
  }
  return { ...model, closed: true, parentDetachedWindow };
}

export function updateDetachedSession(
  model: DetachedThreadModel,
  updater: (session: SessionState) => SessionState,
): DetachedThreadModel {
  const nextSession = updater(model.record.session);
  if (nextSession === model.record.session) {
    return model;
  }
  return {
    ...model,
    record: {
      ...model.record,
      session: nextSession,
    },
  };
}

export function applyDetachedRestartInfo(
  model: DetachedThreadModel,
  info: ThreadInfo,
): DetachedThreadModel {
  if (info.threadId !== model.threadId) {
    return model;
  }
  const nextSession = model.record.hydrated
    ? model.record.session
    : {
        ...model.record.session,
        sessionId: info.sessionId,
        runState: info.state,
        harness: info.harness,
        model: info.model,
        branch: info.branch,
        cwd: info.cwd,
        error: info.error,
        recovering: Boolean(info.recovering),
        crashCount: normalizeCrashCount(info.crashCount),
      };
  return {
    ...model,
    terminated: false,
    record: {
      ...model.record,
      info,
      session: nextSession,
    },
  };
}
