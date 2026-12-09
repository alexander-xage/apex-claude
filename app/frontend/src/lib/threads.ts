import {
  applySessionEvent,
  createInitialSessionState,
  hydrateSnapshot,
  type SessionState,
} from './stream';
import type { SessionEvent, SessionSnapshot, ThreadInfo, ThreadRoster } from './types';

export interface ThreadRecord {
  info: ThreadInfo;
  session: SessionState;
  hydrated: boolean;
  seenInRoster: boolean;
  bufferedEvents: SessionEvent[];
  unread: boolean;
}

export interface ThreadsState {
  rosterVersion: number;
  order: string[];
  byId: Record<string, ThreadRecord>;
}

export function createInitialThreadsState(): ThreadsState {
  return {
    rosterVersion: -1,
    order: [],
    byId: {},
  };
}

export function isUnreadActivityEvent(ev: SessionEvent): boolean {
  switch (ev.kind) {
    case 'agent_chunk':
    case 'thought_chunk':
    case 'tool_call':
    case 'tool_update':
    case 'plan':
    case 'permission_request':
    case 'turn_complete':
    case 'error':
    case 'system':
      return true;
    case 'state':
      return ev.state === 'waiting-permission' || ev.state === 'error';
    case 'user_message':
    case 'permission_resolved':
    case 'clear':
      return false;
  }
}

function sessionFromThreadInfo(info: ThreadInfo): SessionState {
  return {
    ...createInitialSessionState(),
    sessionId: info.sessionId,
    runState: info.state,
    harness: info.harness,
    model: info.model,
    branch: info.branch,
    cwd: info.cwd,
    error: info.error,
  };
}

function placeholderInfo(threadId: string, ev?: SessionEvent): ThreadInfo {
  return {
    threadId,
    title: threadId,
    workspaceId: '',
    harness: ev?.harness ?? 'agy',
    cwd: ev?.cwd ?? '',
    branch: ev?.branch ?? '',
    state: ev?.state ?? 'starting',
    sessionId: ev?.sessionId ?? '',
    model: ev?.model ?? '',
    error: ev?.error ?? '',
    createdAt: '',
  };
}

/**
 * Applies a backend `ThreadRoster` (from `ListThreads` or `threads:changed`).
 * Drops rosters whose `version <= state.rosterVersion`.
 * Returns `droppedIds` for confirmed roster threads removed by the backend so the caller can prune panes.
 */
export function applyThreadRoster(
  state: ThreadsState,
  roster: ThreadRoster,
): { state: ThreadsState; droppedIds: string[] } {
  if (roster.version <= state.rosterVersion) {
    return { state, droppedIds: [] };
  }

  const incomingIds = new Set(roster.threads.map((t) => t.threadId));
  const droppedIds: string[] = [];
  const nextById: Record<string, ThreadRecord> = {};
  const nextOrder: string[] = [];

  for (const [id, existing] of Object.entries(state.byId)) {
    if (!incomingIds.has(id)) {
      if (existing.seenInRoster) {
        droppedIds.push(id);
      } else {
        // Preserve locally-created or pre-roster buffered thread until a newer roster includes it.
        nextById[id] = existing;
      }
    }
  }

  for (const info of roster.threads) {
    nextOrder.push(info.threadId);
    const existing = state.byId[info.threadId];
    if (existing) {
      const nextSession = existing.hydrated
        ? existing.session
        : {
            ...existing.session,
            sessionId: info.sessionId,
            runState: info.state,
            harness: info.harness,
            model: info.model,
            branch: info.branch,
            cwd: info.cwd,
            error: info.error,
          };
      nextById[info.threadId] = {
        ...existing,
        info,
        session: nextSession,
        seenInRoster: true,
      };
    } else {
      nextById[info.threadId] = {
        info,
        session: sessionFromThreadInfo(info),
        hydrated: false,
        seenInRoster: true,
        bufferedEvents: [],
        unread: false,
      };
    }
  }

  // Keep any locally-created threads not yet reflected in this roster at the end of order.
  for (const id of state.order) {
    if (!incomingIds.has(id) && nextById[id]) {
      nextOrder.push(id);
    }
  }

  return {
    state: {
      rosterVersion: roster.version,
      order: nextOrder,
      byId: nextById,
    },
    droppedIds,
  };
}

/**
 * Upserts a `ThreadInfo` returned immediately by `CreateThread` or `RestartThread`.
 * Does not advance `rosterVersion`.
 */
export function upsertThreadInfo(state: ThreadsState, info: ThreadInfo): ThreadsState {
  const existing = state.byId[info.threadId];
  const nextOrder = state.order.includes(info.threadId)
    ? state.order
    : [...state.order, info.threadId];

  if (existing) {
    const nextSession = existing.hydrated
      ? existing.session
      : {
          ...existing.session,
          sessionId: info.sessionId,
          runState: info.state,
          harness: info.harness,
          model: info.model,
          branch: info.branch,
          cwd: info.cwd,
          error: info.error,
        };
    return {
      ...state,
      order: nextOrder,
      byId: {
        ...state.byId,
        [info.threadId]: {
          ...existing,
          info,
          session: nextSession,
        },
      },
    };
  }

  return {
    ...state,
    order: nextOrder,
    byId: {
      ...state.byId,
      [info.threadId]: {
        info,
        session: sessionFromThreadInfo(info),
        hydrated: false,
        seenInRoster: false,
        bufferedEvents: [],
        unread: false,
      },
    },
  };
}

/**
 * Removes a thread locally after `CloseThread` resolves.
 */
export function removeThread(state: ThreadsState, threadId: string): ThreadsState {
  if (!(threadId in state.byId) && !state.order.includes(threadId)) {
    return state;
  }
  const nextById = { ...state.byId };
  delete nextById[threadId];
  return {
    ...state,
    order: state.order.filter((id) => id !== threadId),
    byId: nextById,
  };
}

/**
 * Routes a live `session:event` to its owning threadId.
 * Buffers events for threads that are not yet hydrated and tracks unread status
 * relative to `visibleThreadIds` (threads currently displayed in any visible pane).
 */
export function routeSessionEvent(
  state: ThreadsState,
  ev: SessionEvent,
  visibleThreadIds: ReadonlySet<string>,
): ThreadsState {
  const { threadId } = ev;
  if (!threadId) {
    return state;
  }

  const existing = state.byId[threadId];
  const shouldMarkUnread = !visibleThreadIds.has(threadId) && isUnreadActivityEvent(ev);

  if (!existing) {
    const info = placeholderInfo(threadId, ev);
    return {
      ...state,
      byId: {
        ...state.byId,
        [threadId]: {
          info,
          session: sessionFromThreadInfo(info),
          hydrated: false,
          seenInRoster: false,
          bufferedEvents: [ev],
          unread: shouldMarkUnread,
        },
      },
    };
  }

  if (!existing.hydrated) {
    return {
      ...state,
      byId: {
        ...state.byId,
        [threadId]: {
          ...existing,
          bufferedEvents: [...existing.bufferedEvents, ev],
          unread: existing.unread || shouldMarkUnread,
        },
      },
    };
  }

  const nextSession = applySessionEvent(existing.session, ev);
  if (nextSession === existing.session) {
    return state;
  }

  const nextInfo: ThreadInfo =
    ev.kind === 'state'
      ? {
          ...existing.info,
          state: nextSession.runState,
          harness: nextSession.harness || existing.info.harness,
          model: nextSession.model,
          branch: nextSession.branch,
          cwd: nextSession.cwd || existing.info.cwd,
          error: nextSession.error,
          sessionId: nextSession.sessionId,
        }
      : existing.info;

  return {
    ...state,
    byId: {
      ...state.byId,
      [threadId]: {
        ...existing,
        info: nextInfo,
        session: nextSession,
        unread: existing.unread || shouldMarkUnread,
      },
    },
  };
}

/**
 * Hydrates a thread from `GetThreadSnapshot(threadId)`, replaying any buffered events with `seq > snapshot.lastSeq`.
 */
export function applyThreadSnapshot(
  state: ThreadsState,
  snapshot: SessionSnapshot,
  visibleThreadIds: ReadonlySet<string>,
): ThreadsState {
  const { threadId } = snapshot;
  if (!threadId) {
    return state;
  }

  const existing = state.byId[threadId];
  const buffered = existing?.bufferedEvents ?? [];
  const nextSession = hydrateSnapshot(snapshot, buffered);

  const nextInfo: ThreadInfo = {
    threadId,
    title: snapshot.title || existing?.info.title || threadId,
    workspaceId: snapshot.workspaceId || existing?.info.workspaceId || '',
    harness: nextSession.harness || existing?.info.harness || 'agy',
    cwd: nextSession.cwd || existing?.info.cwd || '',
    branch: nextSession.branch || existing?.info.branch || '',
    state: nextSession.runState,
    sessionId: nextSession.sessionId,
    model: nextSession.model,
    error: nextSession.error,
    createdAt: existing?.info.createdAt ?? '',
  };

  const nextOrder = state.order.includes(threadId) ? state.order : [...state.order, threadId];

  return {
    ...state,
    order: nextOrder,
    byId: {
      ...state.byId,
      [threadId]: {
        info: nextInfo,
        session: nextSession,
        hydrated: true,
        seenInRoster: existing?.seenInRoster ?? false,
        bufferedEvents: [],
        unread: visibleThreadIds.has(threadId) ? false : (existing?.unread ?? false),
      },
    },
  };
}

/**
 * Clears the unread flag on every thread currently visible in any pane.
 */
export function clearUnreadForVisible(
  state: ThreadsState,
  visibleThreadIds: ReadonlySet<string>,
): ThreadsState {
  let changed = false;
  let nextById: Record<string, ThreadRecord> | null = null;

  for (const id of visibleThreadIds) {
    const rec = state.byId[id];
    if (rec && rec.unread) {
      if (!nextById) {
        nextById = { ...state.byId };
      }
      nextById[id] = { ...rec, unread: false };
      changed = true;
    }
  }

  return changed && nextById ? { ...state, byId: nextById } : state;
}

/**
 * Applies a local UI state update (block toggle, focus navigation, local /help output) to one thread.
 */
export function updateThreadSession(
  state: ThreadsState,
  threadId: string,
  updater: (session: SessionState) => SessionState,
): ThreadsState {
  const existing = state.byId[threadId];
  if (!existing) {
    return state;
  }
  const nextSession = updater(existing.session);
  if (nextSession === existing.session) {
    return state;
  }
  return {
    ...state,
    byId: {
      ...state.byId,
      [threadId]: {
        ...existing,
        session: nextSession,
      },
    },
  };
}
