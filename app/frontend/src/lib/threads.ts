import {
  applySessionEvent,
  createInitialSessionState,
  hydrateSnapshot,
  normalizeCrashCount,
  type SessionState,
} from './stream';
import type {
  SessionEvent,
  SessionSnapshot,
  ThreadInfo,
  ThreadRoster,
  Workspace,
} from './types';

export interface ThreadRecord {
  info: ThreadInfo;
  session: SessionState;
  hydrated: boolean;
  seenInRoster: boolean;
  bufferedEvents: SessionEvent[];
  unread: boolean;
  unreadA2A: boolean;
  unreadA2ACount: number;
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

export function isIncomingA2AEvent(ev: SessionEvent): boolean {
  return ev.kind === 'a2a_message' && ev.a2aDirection !== 'outgoing';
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
    case 'a2a_message':
      return isIncomingA2AEvent(ev);
    case 'state':
      return ev.state === 'waiting-permission' || ev.state === 'error' || Boolean(ev.recovering);
    case 'user_message':
    case 'steer_read':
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
    recovering: Boolean(info.recovering),
    crashCount: normalizeCrashCount(info.crashCount),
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

function placeholderInfo(threadId: string, ev?: SessionEvent): ThreadInfo {
  return withRecoveryFields(
    {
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
    },
    Boolean(ev?.recovering),
    normalizeCrashCount(ev?.crashCount),
  );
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
            recovering: Boolean(info.recovering),
            crashCount: normalizeCrashCount(info.crashCount),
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
        unreadA2A: false,
        unreadA2ACount: 0,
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
          recovering: Boolean(info.recovering),
          crashCount: normalizeCrashCount(info.crashCount),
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
        unreadA2A: false,
        unreadA2ACount: 0,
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
 * Buffers events for threads that are not yet hydrated and tracks:
 * - `unread` relative to `visibleThreadIds` (threads currently displayed in any visible pane)
 * - `unreadA2A` / `unreadA2ACount` relative to `focusedThreadIds` (defaults to `visibleThreadIds`),
 *   pulsing on incoming `a2a_message` events until the thread is focused.
 */
export function routeSessionEvent(
  state: ThreadsState,
  ev: SessionEvent,
  visibleThreadIds: ReadonlySet<string>,
  focusedThreadIds: ReadonlySet<string> = visibleThreadIds,
): ThreadsState {
  const { threadId } = ev;
  if (!threadId) {
    return state;
  }

  const existing = state.byId[threadId];
  const shouldMarkUnread = !visibleThreadIds.has(threadId) && isUnreadActivityEvent(ev);
  const shouldMarkUnreadA2A = !focusedThreadIds.has(threadId) && isIncomingA2AEvent(ev);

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
          unreadA2A: shouldMarkUnreadA2A,
          unreadA2ACount: shouldMarkUnreadA2A ? 1 : 0,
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
          unreadA2A: existing.unreadA2A || shouldMarkUnreadA2A,
          unreadA2ACount: existing.unreadA2ACount + (shouldMarkUnreadA2A ? 1 : 0),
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
      ? withRecoveryFields(
          {
            ...existing.info,
            state: nextSession.runState,
            harness: nextSession.harness || existing.info.harness,
            model: nextSession.model,
            branch: nextSession.branch,
            cwd: nextSession.cwd || existing.info.cwd,
            error: nextSession.error,
            sessionId: nextSession.sessionId,
          },
          nextSession.recovering,
          nextSession.crashCount,
        )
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
        unreadA2A: existing.unreadA2A || shouldMarkUnreadA2A,
        unreadA2ACount: existing.unreadA2ACount + (shouldMarkUnreadA2A ? 1 : 0),
      },
    },
  };
}

/**
 * Applies a batch of live `session:event` payloads in exact FIFO order using a single shallow
 * clone of `state.byId`, producing at most one reactive `ThreadsState` transition per animation
 * frame across 8+ concurrent streaming panes.
 */
export function routeSessionEvents(
  state: ThreadsState,
  events: readonly SessionEvent[],
  visibleThreadIds: ReadonlySet<string>,
  focusedThreadIds: ReadonlySet<string> = visibleThreadIds,
): ThreadsState {
  if (events.length === 0) {
    return state;
  }

  let nextById: Record<string, ThreadRecord> | null = null;
  const getRecord = (id: string): ThreadRecord | undefined =>
    nextById ? nextById[id] : state.byId[id];
  const setRecord = (id: string, rec: ThreadRecord): void => {
    if (!nextById) {
      nextById = { ...state.byId };
    }
    nextById[id] = rec;
  };

  for (const ev of events) {
    const { threadId } = ev;
    if (!threadId) {
      continue;
    }

    const existing = getRecord(threadId);
    const shouldMarkUnread = !visibleThreadIds.has(threadId) && isUnreadActivityEvent(ev);
    const shouldMarkUnreadA2A = !focusedThreadIds.has(threadId) && isIncomingA2AEvent(ev);

    if (!existing) {
      const info = placeholderInfo(threadId, ev);
      setRecord(threadId, {
        info,
        session: sessionFromThreadInfo(info),
        hydrated: false,
        seenInRoster: false,
        bufferedEvents: [ev],
        unread: shouldMarkUnread,
        unreadA2A: shouldMarkUnreadA2A,
        unreadA2ACount: shouldMarkUnreadA2A ? 1 : 0,
      });
      continue;
    }

    if (!existing.hydrated) {
      setRecord(threadId, {
        ...existing,
        bufferedEvents: [...existing.bufferedEvents, ev],
        unread: existing.unread || shouldMarkUnread,
        unreadA2A: existing.unreadA2A || shouldMarkUnreadA2A,
        unreadA2ACount: existing.unreadA2ACount + (shouldMarkUnreadA2A ? 1 : 0),
      });
      continue;
    }

    const nextSession = applySessionEvent(existing.session, ev);
    if (nextSession === existing.session) {
      continue;
    }

    const nextInfo: ThreadInfo =
      ev.kind === 'state'
        ? withRecoveryFields(
            {
              ...existing.info,
              state: nextSession.runState,
              harness: nextSession.harness || existing.info.harness,
              model: nextSession.model,
              branch: nextSession.branch,
              cwd: nextSession.cwd || existing.info.cwd,
              error: nextSession.error,
              sessionId: nextSession.sessionId,
            },
            nextSession.recovering,
            nextSession.crashCount,
          )
        : existing.info;

    setRecord(threadId, {
      ...existing,
      info: nextInfo,
      session: nextSession,
      unread: existing.unread || shouldMarkUnread,
      unreadA2A: existing.unreadA2A || shouldMarkUnreadA2A,
      unreadA2ACount: existing.unreadA2ACount + (shouldMarkUnreadA2A ? 1 : 0),
    });
  }

  return nextById ? { ...state, byId: nextById } : state;
}

/**
 * High-frequency chunk events that can safely be coalesced across a single animation frame.
 * All other events (`state`, `permission_request`, `tool_call`, `turn_complete`, etc.) flush
 * the queue synchronously in FIFO order so state/permission UI is never delayed by a frame.
 */
export function isBatchableSessionEvent(ev: SessionEvent): boolean {
  return ev.kind === 'agent_chunk' || ev.kind === 'thought_chunk';
}

export interface SessionEventBatcherOptions {
  onFlush: (events: SessionEvent[]) => void;
  scheduleFrame?: (callback: () => void) => number;
  cancelFrame?: (handle: number) => void;
}

export interface SessionEventBatcher {
  push(ev: SessionEvent): void;
  flush(): void;
  dispose(): void;
  pendingCount(): number;
}

/**
 * Queues rapid `agent_chunk` and `thought_chunk` events until the next `requestAnimationFrame`
 * (with immediate synchronous FIFO flush on any non-chunk event and an explicit `flush()` helper
 * for Vitest and snapshot/roster boundaries).
 */
export function createSessionEventBatcher(
  options: SessionEventBatcherOptions,
): SessionEventBatcher {
  const scheduleFrame: (cb: () => void) => number =
    options.scheduleFrame ??
    (typeof globalThis.requestAnimationFrame === 'function'
      ? (cb) => globalThis.requestAnimationFrame(() => cb())
      : (cb) => globalThis.setTimeout(cb, 16) as unknown as number);
  const cancelFrame: (id: number) => void =
    options.cancelFrame ??
    (typeof globalThis.cancelAnimationFrame === 'function'
      ? (id) => globalThis.cancelAnimationFrame(id)
      : (id) => globalThis.clearTimeout(id as unknown as ReturnType<typeof setTimeout>));

  let queue: SessionEvent[] = [];
  let frameHandle: number | null = null;
  let disposed = false;

  function flush(): void {
    if (frameHandle !== null) {
      cancelFrame(frameHandle);
      frameHandle = null;
    }
    if (queue.length === 0) {
      return;
    }
    const batch = queue;
    queue = [];
    options.onFlush(batch);
  }

  function push(ev: SessionEvent): void {
    if (disposed) {
      return;
    }
    queue.push(ev);
    if (!isBatchableSessionEvent(ev)) {
      flush();
      return;
    }
    if (frameHandle === null) {
      frameHandle = scheduleFrame(() => {
        frameHandle = null;
        flush();
      });
    }
  }

  function dispose(): void {
    disposed = true;
    if (frameHandle !== null) {
      cancelFrame(frameHandle);
      frameHandle = null;
    }
    queue = [];
  }

  function pendingCount(): number {
    return queue.length;
  }

  return { push, flush, dispose, pendingCount };
}

/**
 * Hydrates a thread from `GetThreadSnapshot(threadId)`, replaying any buffered events with `seq > snapshot.lastSeq`.
 */
export function applyThreadSnapshot(
  state: ThreadsState,
  snapshot: SessionSnapshot,
  visibleThreadIds: ReadonlySet<string>,
  focusedThreadIds: ReadonlySet<string> = visibleThreadIds,
): ThreadsState {
  const { threadId } = snapshot;
  if (!threadId) {
    return state;
  }

  const existing = state.byId[threadId];
  const buffered = existing?.bufferedEvents ?? [];
  const nextSession = hydrateSnapshot(snapshot, buffered);

  const nextInfo: ThreadInfo = withRecoveryFields(
    {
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
    },
    nextSession.recovering,
    nextSession.crashCount,
  );
  const parentThreadId = snapshot.parentThreadId || existing?.info.parentThreadId;
  if (parentThreadId) {
    nextInfo.parentThreadId = parentThreadId;
  }
  const workerId = snapshot.workerId || existing?.info.workerId;
  if (workerId) {
    nextInfo.workerId = workerId;
  }
  const workerRepoPath = snapshot.workerRepoPath || existing?.info.workerRepoPath;
  if (workerRepoPath) {
    nextInfo.workerRepoPath = workerRepoPath;
  }
  const role = snapshot.role || existing?.info.role;
  if (role) {
    nextInfo.role = role;
  }

  const nextOrder = state.order.includes(threadId) ? state.order : [...state.order, threadId];
  const isFocused = focusedThreadIds.has(threadId);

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
        unreadA2A: isFocused ? false : (existing?.unreadA2A ?? false),
        unreadA2ACount: isFocused ? 0 : (existing?.unreadA2ACount ?? 0),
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
 * Clears the A2A pulse (`unreadA2A` / `unreadA2ACount`) on every currently focused thread
 * (active pane thread or open detached window).
 */
export function clearUnreadA2AForFocused(
  state: ThreadsState,
  focusedThreadIds: ReadonlySet<string>,
): ThreadsState {
  let changed = false;
  let nextById: Record<string, ThreadRecord> | null = null;

  for (const id of focusedThreadIds) {
    const rec = state.byId[id];
    if (rec && (rec.unreadA2A || rec.unreadA2ACount > 0)) {
      if (!nextById) {
        nextById = { ...state.byId };
      }
      nextById[id] = { ...rec, unreadA2A: false, unreadA2ACount: 0 };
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

export interface ThreadTreeRow {
  record: ThreadRecord;
  depth: number;
  connector: '' | '├─' | '└─';
  guides: ('│' | ' ')[];
  isOrphan: boolean;
  childCount: number;
}

/**
 * Builds an ordered display list for the Sidebar Orchestrator -> Worker tree:
 * - Child threads (`parentThreadId`) are grouped nested beneath their parent in roster order
 *   with `├─` / `└─` tree connectors.
 * - Orphan workers (parent closed or absent from the current list) render cleanly at top level
 *   with `isOrphan: true`.
 * - Guarded against self-references and parent cycles so every input record is emitted exactly once.
 */
export function buildThreadTree(records: ThreadRecord[]): ThreadTreeRow[] {
  if (records.length === 0) {
    return [];
  }

  const byId = new Map<string, ThreadRecord>();
  for (const rec of records) {
    byId.set(rec.info.threadId, rec);
  }

  const childrenByParent = new Map<string, ThreadRecord[]>();
  const roots: ThreadRecord[] = [];

  for (const rec of records) {
    const parentId = rec.info.parentThreadId;
    if (parentId && parentId !== rec.info.threadId && byId.has(parentId)) {
      let bucket = childrenByParent.get(parentId);
      if (!bucket) {
        bucket = [];
        childrenByParent.set(parentId, bucket);
      }
      bucket.push(rec);
    } else {
      roots.push(rec);
    }
  }

  const rows: ThreadTreeRow[] = [];
  const visited = new Set<string>();

  function visit(
    rec: ThreadRecord,
    depth: number,
    connector: '' | '├─' | '└─',
    guides: ('│' | ' ')[],
    isOrphan: boolean,
  ): void {
    const tid = rec.info.threadId;
    if (visited.has(tid)) {
      return;
    }
    visited.add(tid);

    const children = (childrenByParent.get(tid) ?? []).filter(
      (child) => !visited.has(child.info.threadId),
    );

    rows.push({
      record: rec,
      depth,
      connector,
      guides,
      isOrphan,
      childCount: children.length,
    });

    for (let i = 0; i < children.length; i++) {
      const child = children[i];
      const isLast = i === children.length - 1;
      const nextGuides: ('│' | ' ')[] =
        depth === 0 ? [] : [...guides, connector === '├─' ? '│' : ' '];
      visit(child, depth + 1, isLast ? '└─' : '├─', nextGuides, false);
    }
  }

  for (const root of roots) {
    const isOrphan = Boolean(
      root.info.parentThreadId &&
        (root.info.parentThreadId === root.info.threadId || !byId.has(root.info.parentThreadId)),
    );
    visit(root, 0, '', [], isOrphan);
  }

  // Emit any cycle members that were unreachable from roots as top-level orphans.
  for (const rec of records) {
    if (!visited.has(rec.info.threadId)) {
      visit(rec, 0, '', [], Boolean(rec.info.parentThreadId));
    }
  }

  return rows;
}

/**
 * Resolves the canonical repository root that owns a worker thread's worktree so
 * the frontend can open `ApexService.GetWorkerDiff(repoRoot, workerId)`.
 */
export function resolveWorkerRepoRoot(
  info: ThreadInfo,
  workspaces: Workspace[],
): string | null {
  if (info.workerRepoPath) {
    return info.workerRepoPath;
  }
  const ws = workspaces.find((w) => w.id === info.workspaceId);
  if (!ws) {
    return null;
  }
  if (ws.repos.length > 0) {
    if (info.cwd) {
      const matched = ws.repos.find(
        (r) => info.cwd === r.path || info.cwd.startsWith(`${r.path}/`),
      );
      if (matched) {
        return matched.path;
      }
    }
    return ws.repos[0].path;
  }
  if (ws.kind === 'single-repo' && ws.roots[0]) {
    return ws.roots[0];
  }
  return null;
}

/**
 * Counts active child threads whose `parentThreadId` matches `parentThreadId`.
 */
export function countChildWorkers(state: ThreadsState, parentThreadId: string): number {
  let count = 0;
  for (const id of state.order) {
    const rec = state.byId[id];
    if (rec && rec.info.parentThreadId === parentThreadId) {
      count++;
    }
  }
  return count;
}

export interface DrainInitialPromptsResult {
  remaining: Record<string, string>;
  ready: Array<{ threadId: string; text: string }>;
  changed: boolean;
}

/**
 * Separates queued initial prompts into those ready to send (thread reached `idle`),
 * those to discard (thread reached `error` or `stopped`), and those still waiting.
 */
export function drainInitialPrompts(
  pending: Record<string, string>,
  threads: ThreadsState,
): DrainInitialPromptsResult {
  const entries = Object.entries(pending);
  if (entries.length === 0) {
    return { remaining: pending, ready: [], changed: false };
  }
  const remaining: Record<string, string> = {};
  const ready: Array<{ threadId: string; text: string }> = [];
  let changed = false;
  for (const [threadId, text] of entries) {
    const rec = threads.byId[threadId];
    if (!rec) {
      remaining[threadId] = text;
      continue;
    }
    if (rec.session.runState === 'idle') {
      ready.push({ threadId, text });
      changed = true;
    } else if (rec.session.runState === 'error' || rec.session.runState === 'stopped') {
      changed = true;
    } else {
      remaining[threadId] = text;
    }
  }
  return { remaining: changed ? remaining : pending, ready, changed };
}
