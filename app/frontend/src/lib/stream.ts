import type {
  A2ADirection,
  PermissionRequest,
  PlanEntry,
  RunState,
  SessionEvent,
  SessionSnapshot,
  ToolCallStatus,
  ToolContent,
  ToolLocation,
} from './types';

export interface UserBlock {
  id: string;
  kind: 'user';
  text: string;
  timestamp?: string;
}

export interface AssistantBlock {
  id: string;
  kind: 'assistant';
  text: string;
  timestamp?: string;
}

export interface ThoughtBlock {
  id: string;
  kind: 'thought';
  text: string;
  collapsed: boolean;
  timestamp?: string;
}

export interface ToolCallBlock {
  id: string;
  kind: 'tool_call';
  toolCallId: string;
  title: string;
  toolKind: string;
  status: ToolCallStatus;
  rawInput?: unknown;
  rawOutput?: unknown;
  content: ToolContent[];
  locations: ToolLocation[];
  collapsed: boolean;
  timestamp?: string;
}

export interface DiffBlock {
  id: string;
  kind: 'diff';
  toolCallId?: string;
  path: string;
  oldText: string;
  newText: string;
  collapsed: boolean;
  timestamp?: string;
}

export interface A2AMessageBlock {
  id: string;
  kind: 'a2a_message';
  from: string;
  fromThreadId?: string;
  to?: string;
  toThreadId?: string;
  direction?: A2ADirection;
  summary: string;
  body: string;
  collapsed: boolean;
  timestamp?: string;
}

export interface PlanBlock {
  id: string;
  kind: 'plan';
  entries: PlanEntry[];
  timestamp?: string;
}

export interface SystemBlock {
  id: string;
  kind: 'system';
  message: string;
  level: 'info' | 'warn' | 'error';
  timestamp?: string;
}

export type CollapsibleStreamBlock = ThoughtBlock | ToolCallBlock | DiffBlock | A2AMessageBlock;

export type StreamBlock =
  | UserBlock
  | AssistantBlock
  | CollapsibleStreamBlock
  | PlanBlock
  | SystemBlock;

export interface SessionState {
  sessionId: string;
  runState: RunState;
  harness: string;
  model: string;
  branch: string;
  cwd: string;
  permissionMode: string;
  error: string;
  lastSeq: number;
  truncated: boolean;
  pendingPermissions: PermissionRequest[];
  blocks: StreamBlock[];
  focusedBlockId: string | null;
}

export interface DiffLine {
  kind: 'context' | 'add' | 'del';
  text: string;
}

export interface ComputedDiff {
  added: number;
  removed: number;
  lines: DiffLine[];
}

export function isCollapsibleBlock(block: StreamBlock): block is CollapsibleStreamBlock {
  return (
    block.kind === 'thought' ||
    block.kind === 'tool_call' ||
    block.kind === 'diff' ||
    block.kind === 'a2a_message'
  );
}

export function toolStatusLabel(status: ToolCallStatus): string {
  switch (status) {
    case 'pending':
      return 'pending';
    case 'in_progress':
      return 'running';
    case 'completed':
      return 'ok';
    case 'failed':
      return 'err';
  }
}

export function createInitialSessionState(): SessionState {
  return {
    sessionId: '',
    runState: 'stopped',
    harness: 'agy',
    model: '',
    branch: '',
    cwd: '',
    permissionMode: '',
    error: '',
    lastSeq: 0,
    truncated: false,
    pendingPermissions: [],
    blocks: [],
    focusedBlockId: null,
  };
}

function getEventToolKind(ev: SessionEvent): string | undefined {
  if (typeof ev.toolKind === 'string' && ev.toolKind.length > 0) {
    return ev.toolKind;
  }
  return undefined;
}

function splitLines(text: string): string[] {
  if (text.length === 0) {
    return [];
  }
  const normalized = text.replace(/\r\n/g, '\n');
  const lines = normalized.split('\n');
  if (lines.length > 0 && lines[lines.length - 1] === '') {
    lines.pop();
  }
  return lines;
}

const MAX_LCS_CELLS = 160_000;

/**
 * Computes line-level diff entries for display inside collapsible diff blocks.
 * Falls back to a compact delete-then-add listing when the edit matrix is large.
 */
export function computeLineDiff(oldText: string, newText: string): ComputedDiff {
  const oldLines = splitLines(oldText);
  const newLines = splitLines(newText);

  if (oldLines.length === 0 && newLines.length === 0) {
    return { added: 0, removed: 0, lines: [] };
  }

  // Trim shared prefix and suffix first to keep DP matrix small.
  let prefix = 0;
  while (
    prefix < oldLines.length &&
    prefix < newLines.length &&
    oldLines[prefix] === newLines[prefix]
  ) {
    prefix++;
  }

  let suffix = 0;
  while (
    suffix < oldLines.length - prefix &&
    suffix < newLines.length - prefix &&
    oldLines[oldLines.length - 1 - suffix] === newLines[newLines.length - 1 - suffix]
  ) {
    suffix++;
  }

  const midOld = oldLines.slice(prefix, oldLines.length - suffix);
  const midNew = newLines.slice(prefix, newLines.length - suffix);

  const lines: DiffLine[] = [];
  for (let i = 0; i < prefix; i++) {
    lines.push({ kind: 'context', text: oldLines[i] });
  }

  let added = 0;
  let removed = 0;

  if (midOld.length === 0) {
    for (const line of midNew) {
      lines.push({ kind: 'add', text: line });
      added++;
    }
  } else if (midNew.length === 0) {
    for (const line of midOld) {
      lines.push({ kind: 'del', text: line });
      removed++;
    }
  } else if (midOld.length * midNew.length > MAX_LCS_CELLS) {
    for (const line of midOld) {
      lines.push({ kind: 'del', text: line });
      removed++;
    }
    for (const line of midNew) {
      lines.push({ kind: 'add', text: line });
      added++;
    }
  } else {
    const n = midOld.length;
    const m = midNew.length;
    const dp = new Int32Array((n + 1) * (m + 1));
    const cols = m + 1;

    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        if (midOld[i] === midNew[j]) {
          dp[i * cols + j] = dp[(i + 1) * cols + (j + 1)] + 1;
        } else {
          const down = dp[(i + 1) * cols + j];
          const right = dp[i * cols + (j + 1)];
          dp[i * cols + j] = down >= right ? down : right;
        }
      }
    }

    let i = 0;
    let j = 0;
    while (i < n && j < m) {
      if (midOld[i] === midNew[j]) {
        lines.push({ kind: 'context', text: midOld[i] });
        i++;
        j++;
      } else if (dp[(i + 1) * cols + j] >= dp[i * cols + (j + 1)]) {
        lines.push({ kind: 'del', text: midOld[i] });
        removed++;
        i++;
      } else {
        lines.push({ kind: 'add', text: midNew[j] });
        added++;
        j++;
      }
    }
    while (i < n) {
      lines.push({ kind: 'del', text: midOld[i] });
      removed++;
      i++;
    }
    while (j < m) {
      lines.push({ kind: 'add', text: midNew[j] });
      added++;
      j++;
    }
  }

  for (let i = oldLines.length - suffix; i < oldLines.length; i++) {
    lines.push({ kind: 'context', text: oldLines[i] });
  }

  return { added, removed, lines };
}

function syncToolDiffBlocks(
  blocks: StreamBlock[],
  toolIndex: number,
  toolCallId: string,
  content: ToolContent[],
  timestamp?: string,
): StreamBlock[] {
  const existingCollapsed = new Map<string, boolean>();
  for (const block of blocks) {
    if (block.kind === 'diff' && block.toolCallId === toolCallId) {
      existingCollapsed.set(block.id, block.collapsed);
    }
  }

  const diffItems = content.filter((item) => item.type === 'diff');
  const nextDiffBlocks: DiffBlock[] = diffItems.map((item, idx) => {
    const id = `diff:${toolCallId}:${idx}`;
    return {
      id,
      kind: 'diff',
      toolCallId,
      path: item.path ?? '(unknown path)',
      oldText: item.oldText ?? '',
      newText: item.newText ?? '',
      collapsed: existingCollapsed.get(id) ?? true,
      timestamp,
    };
  });

  // Remove old extracted diff blocks for this toolCallId and re-insert right after the tool block.
  const withoutOld: StreamBlock[] = [];
  let adjustedToolIndex = toolIndex;
  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i];
    if (block.kind === 'diff' && block.toolCallId === toolCallId) {
      if (i < toolIndex) {
        adjustedToolIndex--;
      }
      continue;
    }
    withoutOld.push(block);
  }

  if (nextDiffBlocks.length === 0) {
    return withoutOld;
  }

  return [
    ...withoutOld.slice(0, adjustedToolIndex + 1),
    ...nextDiffBlocks,
    ...withoutOld.slice(adjustedToolIndex + 1),
  ];
}

function applyToolEvent(blocks: StreamBlock[], ev: SessionEvent): StreamBlock[] {
  const toolCallId = ev.toolCallId || `tool-${ev.seq}`;
  const existingIdx = blocks.findIndex(
    (block): block is ToolCallBlock => block.kind === 'tool_call' && block.toolCallId === toolCallId,
  );

  if (existingIdx >= 0) {
    const current = blocks[existingIdx] as ToolCallBlock;
    const nextToolKind = getEventToolKind(ev);
    const updated: ToolCallBlock = {
      ...current,
      title: ev.title !== undefined && ev.title !== '' ? ev.title : current.title,
      toolKind: nextToolKind !== undefined ? nextToolKind : current.toolKind,
      status: ev.status ?? current.status,
      rawInput: ev.rawInput !== undefined ? ev.rawInput : current.rawInput,
      rawOutput: ev.rawOutput !== undefined ? ev.rawOutput : current.rawOutput,
      content: ev.content !== undefined ? ev.content : current.content,
      locations: ev.locations !== undefined ? ev.locations : current.locations,
      timestamp: ev.timestamp || current.timestamp,
    };
    const nextBlocks = blocks.slice();
    nextBlocks[existingIdx] = updated;
    if (ev.content !== undefined) {
      return syncToolDiffBlocks(nextBlocks, existingIdx, toolCallId, updated.content, ev.timestamp);
    }
    return nextBlocks;
  }

  const created: ToolCallBlock = {
    id: `tool:${toolCallId}`,
    kind: 'tool_call',
    toolCallId,
    title: ev.title || toolCallId,
    toolKind: getEventToolKind(ev) ?? '',
    status: ev.status ?? 'pending',
    rawInput: ev.rawInput,
    rawOutput: ev.rawOutput,
    content: ev.content ?? [],
    locations: ev.locations ?? [],
    collapsed: true,
    timestamp: ev.timestamp,
  };
  const nextBlocks: StreamBlock[] = [...blocks, created];
  if (created.content.length > 0) {
    return syncToolDiffBlocks(
      nextBlocks,
      nextBlocks.length - 1,
      toolCallId,
      created.content,
      ev.timestamp,
    );
  }
  return nextBlocks;
}

export interface ApplyEventOptions {
  /**
   * True while replaying `snapshot.events` during hydration.
   * Skips `seq <= lastSeq` filtering and leaves snapshot-level metadata/pendingPermissions intact.
   */
  replay?: boolean;
}

export function applySessionEvent(
  state: SessionState,
  ev: SessionEvent,
  options: ApplyEventOptions = {},
): SessionState {
  const replay = Boolean(options.replay);

  if (!replay && ev.seq <= state.lastSeq) {
    return state;
  }

  let next: SessionState = {
    ...state,
    lastSeq: replay ? Math.max(state.lastSeq, ev.seq) : ev.seq,
  };

  // Track sessionId updates without clearing scrollback (ResumeThread fallback to session/new
  // may assign a new sessionId while intentionally keeping prior history; only explicit `clear`
  // wipes blocks).
  if (!replay && ev.sessionId && ev.kind !== 'state' && ev.sessionId !== next.sessionId) {
    next = { ...next, sessionId: ev.sessionId };
  }

  switch (ev.kind) {
    case 'clear': {
      return {
        ...next,
        blocks: [],
        truncated: false,
        focusedBlockId: null,
      };
    }

    case 'state': {
      if (replay) {
        return next;
      }
      const nextRunState: RunState = ev.state ?? next.runState;
      const nextPending =
        nextRunState === 'starting' || nextRunState === 'stopped' ? [] : next.pendingPermissions;
      return {
        ...next,
        sessionId: ev.sessionId ?? '',
        runState: nextRunState,
        harness: ev.harness ?? '',
        model: ev.model ?? '',
        branch: ev.branch ?? '',
        cwd: ev.cwd ?? '',
        permissionMode: ev.permissionMode ?? '',
        error: ev.error ?? '',
        pendingPermissions: nextPending,
      };
    }

    case 'user_message': {
      const text = ev.text ?? '';
      const block: UserBlock = {
        id: `user:${ev.seq}`,
        kind: 'user',
        text,
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'agent_chunk': {
      const chunk = ev.text ?? '';
      if (chunk.length === 0) {
        return next;
      }
      const last = next.blocks[next.blocks.length - 1];
      if (last && last.kind === 'assistant') {
        const updated: AssistantBlock = {
          ...last,
          text: last.text + chunk,
          timestamp: ev.timestamp || last.timestamp,
        };
        return {
          ...next,
          blocks: [...next.blocks.slice(0, -1), updated],
        };
      }
      const block: AssistantBlock = {
        id: `assistant:${ev.seq}`,
        kind: 'assistant',
        text: chunk,
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'thought_chunk': {
      const chunk = ev.text ?? '';
      if (chunk.length === 0) {
        return next;
      }
      const last = next.blocks[next.blocks.length - 1];
      if (last && last.kind === 'thought') {
        const updated: ThoughtBlock = {
          ...last,
          text: last.text + chunk,
          timestamp: ev.timestamp || last.timestamp,
        };
        return {
          ...next,
          blocks: [...next.blocks.slice(0, -1), updated],
        };
      }
      const block: ThoughtBlock = {
        id: `thought:${ev.seq}`,
        kind: 'thought',
        text: chunk,
        collapsed: true,
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'tool_call':
    case 'tool_update': {
      return {
        ...next,
        blocks: applyToolEvent(next.blocks, ev),
      };
    }

    case 'plan': {
      const entries = ev.entries ?? [];
      if (entries.length === 0) {
        return next;
      }
      const last = next.blocks[next.blocks.length - 1];
      if (last && last.kind === 'plan') {
        const updated: PlanBlock = {
          ...last,
          entries,
          timestamp: ev.timestamp || last.timestamp,
        };
        return {
          ...next,
          blocks: [...next.blocks.slice(0, -1), updated],
        };
      }
      const block: PlanBlock = {
        id: `plan:${ev.seq}`,
        kind: 'plan',
        entries,
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'permission_request': {
      if (replay || !ev.requestId) {
        return next;
      }
      if (next.pendingPermissions.some((p) => p.requestId === ev.requestId)) {
        return next;
      }
      const req: PermissionRequest = {
        requestId: ev.requestId,
        toolCallId: ev.toolCallId,
        title: ev.title || ev.toolCallId || 'Permission requested',
        toolKind: getEventToolKind(ev),
        rawInput: ev.rawInput,
        content: ev.content,
        locations: ev.locations,
        options: ev.options ?? [],
      };
      return {
        ...next,
        pendingPermissions: [...next.pendingPermissions, req],
      };
    }

    case 'permission_resolved': {
      if (replay || !ev.requestId) {
        return next;
      }
      return {
        ...next,
        pendingPermissions: next.pendingPermissions.filter((p) => p.requestId !== ev.requestId),
      };
    }

    case 'turn_complete': {
      const reason = ev.stopReason ?? 'end_turn';
      if (reason === 'end_turn') {
        return next;
      }
      const message =
        reason === 'cancelled' ? 'turn cancelled' : `turn finished (${reason})`;
      const block: SystemBlock = {
        id: `turn:${ev.seq}`,
        kind: 'system',
        message,
        level: reason === 'refusal' ? 'warn' : 'info',
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'system': {
      const message = ev.message ?? '';
      if (!message) {
        return next;
      }
      const block: SystemBlock = {
        id: `sys:${ev.seq}`,
        kind: 'system',
        message,
        level: 'info',
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'a2a_message': {
      const body = ev.a2aBody ?? '';
      const direction: A2ADirection =
        ev.a2aDirection === 'outgoing' ? 'outgoing' : 'incoming';
      const from = ev.a2aFrom?.trim() || ev.a2aFromThreadId?.trim() || 'unknown';
      const to = ev.a2aTo?.trim() || ev.a2aToThreadId?.trim() || undefined;
      const summary = ev.a2aSummary?.trim() || summarizeA2ABody(body);
      const block: A2AMessageBlock = {
        id: `a2a:${ev.seq}`,
        kind: 'a2a_message',
        from,
        fromThreadId: ev.a2aFromThreadId || undefined,
        to,
        toThreadId: ev.a2aToThreadId || undefined,
        direction,
        summary,
        body,
        collapsed: true,
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    case 'error': {
      const message = ev.message ?? ev.error ?? 'Session error';
      const block: SystemBlock = {
        id: `err:${ev.seq}`,
        kind: 'system',
        message,
        level: 'error',
        timestamp: ev.timestamp,
      };
      return {
        ...next,
        blocks: [...next.blocks, block],
      };
    }

    default:
      return next;
  }
}

/**
 * Hydrates frontend state from `GetSessionSnapshot()` and replays any buffered live events
 * captured while the snapshot RPC was in flight (dropping `seq <= snapshot.lastSeq`).
 */
export function hydrateSnapshot(
  snapshot: SessionSnapshot,
  bufferedEvents: SessionEvent[] = [],
): SessionState {
  let state: SessionState = {
    sessionId: snapshot.sessionId,
    runState: snapshot.state,
    harness: snapshot.harness,
    model: snapshot.model,
    branch: snapshot.branch,
    cwd: snapshot.cwd,
    permissionMode: snapshot.permissionMode,
    error: snapshot.error,
    lastSeq: 0,
    truncated: snapshot.truncated,
    pendingPermissions: [...snapshot.pendingPermissions],
    blocks: [],
    focusedBlockId: null,
  };

  for (const ev of snapshot.events) {
    state = applySessionEvent(state, ev, { replay: true });
  }

  state = {
    ...state,
    lastSeq: Math.max(state.lastSeq, snapshot.lastSeq),
  };

  for (const ev of bufferedEvents) {
    state = applySessionEvent(state, ev);
  }

  return state;
}

export function toggleBlock(state: SessionState, blockId: string): SessionState {
  let changed = false;
  const blocks = state.blocks.map((block) => {
    if (block.id === blockId && isCollapsibleBlock(block)) {
      changed = true;
      return { ...block, collapsed: !block.collapsed };
    }
    return block;
  });
  return changed ? { ...state, blocks, focusedBlockId: blockId } : state;
}

export function expandBlock(state: SessionState, blockId: string): SessionState {
  let changed = false;
  const blocks = state.blocks.map((block) => {
    if (block.id === blockId && isCollapsibleBlock(block) && block.collapsed) {
      changed = true;
      return { ...block, collapsed: false };
    }
    return block;
  });
  return changed ? { ...state, blocks } : state;
}

export function setAllCollapsible(state: SessionState, collapsed: boolean): SessionState {
  let changed = false;
  const blocks = state.blocks.map((block) => {
    if (isCollapsibleBlock(block) && block.collapsed !== collapsed) {
      changed = true;
      return { ...block, collapsed };
    }
    return block;
  });
  return changed ? { ...state, blocks } : state;
}

export function moveBlockFocus(state: SessionState, direction: 1 | -1): SessionState {
  const collapsible = state.blocks.filter(isCollapsibleBlock);
  if (collapsible.length === 0) {
    return state;
  }
  const currentIdx = state.focusedBlockId
    ? collapsible.findIndex((block) => block.id === state.focusedBlockId)
    : -1;
  let nextIdx: number;
  if (currentIdx === -1) {
    nextIdx = direction === -1 ? collapsible.length - 1 : 0;
  } else {
    nextIdx = Math.max(0, Math.min(collapsible.length - 1, currentIdx + direction));
  }
  return {
    ...state,
    focusedBlockId: collapsible[nextIdx].id,
  };
}

let localBlockCounter = 0;

/**
 * Appends a local-only informational/error line (e.g. `/help` output) without touching `lastSeq`.
 */
export function appendLocalSystemMessage(
  state: SessionState,
  message: string,
  level: 'info' | 'warn' | 'error' = 'info',
): SessionState {
  localBlockCounter++;
  const block: SystemBlock = {
    id: `local-sys:${localBlockCounter}`,
    kind: 'system',
    message,
    level,
  };
  return {
    ...state,
    blocks: [...state.blocks, block],
  };
}

/**
 * Derives a 1-line A2A summary matching the Go backend's fallback:
 * first non-empty trimmed line, bounded to <= `maxRunes` Unicode code points (default 72).
 */
export function summarizeA2ABody(body: string, maxRunes = 72): string {
  const lines = body.replace(/\r\n/g, '\n').split('\n');
  let first = '';
  for (const line of lines) {
    const trimmed = line.trim();
    if (trimmed.length > 0) {
      first = trimmed;
      break;
    }
  }
  if (!first) {
    return 'message';
  }
  const runes = Array.from(first);
  if (runes.length <= maxRunes) {
    return first;
  }
  if (maxRunes <= 1) {
    return runes.slice(0, Math.max(0, maxRunes)).join('');
  }
  return `${runes.slice(0, maxRunes - 1).join('')}…`;
}

/**
 * Local helper for appending an `a2a_message` block directly to a SessionState.
 */
export function appendA2AMessage(
  state: SessionState,
  msg: {
    id?: string;
    from: string;
    fromThreadId?: string;
    to?: string;
    toThreadId?: string;
    direction?: A2ADirection;
    summary?: string;
    body: string;
    timestamp?: string;
  },
): SessionState {
  localBlockCounter++;
  const summary = msg.summary?.trim() || summarizeA2ABody(msg.body);
  const block: A2AMessageBlock = {
    id: msg.id ?? `a2a:${localBlockCounter}`,
    kind: 'a2a_message',
    from: msg.from,
    fromThreadId: msg.fromThreadId,
    to: msg.to,
    toThreadId: msg.toThreadId,
    direction: msg.direction,
    summary,
    body: msg.body,
    collapsed: true,
    timestamp: msg.timestamp,
  };
  return {
    ...state,
    blocks: [...state.blocks, block],
  };
}
