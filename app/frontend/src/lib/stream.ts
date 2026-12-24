import type {
  A2ADirection,
  AvailableCommand,
  ConfigOption,
  PermissionRequest,
  PlanEntry,
  PromptDeliveryMode,
  QueuedPromptItem,
  RunState,
  SessionEvent,
  SessionMode,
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
  delivery?: PromptDeliveryMode;
  steerReadAt?: string;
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

export interface ToolGroupCounts {
  total: number;
  ok: number;
  err: number;
  running: number;
  pending: number;
  thoughts: number;
  diffs: number;
}

export interface ToolGroupBlock {
  id: string;
  kind: 'tool_group';
  blocks: CollapsibleStreamBlock[];
  counts: ToolGroupCounts;
  /** Latest active (in_progress/pending) tool title, or the latest failed/last tool title. */
  previewTitle: string;
  collapsed: boolean;
  timestamp?: string;
}

export type DisplayCollapsibleBlock = CollapsibleStreamBlock | ToolGroupBlock;

export type StreamBlock =
  | UserBlock
  | AssistantBlock
  | CollapsibleStreamBlock
  | PlanBlock
  | SystemBlock;

export type DisplayBlock = StreamBlock | ToolGroupBlock;

export interface SessionState {
  sessionId: string;
  runState: RunState;
  harness: string;
  model: string;
  effort: string;
  branch: string;
  cwd: string;
  permissionMode: string;
  availableModes: SessionMode[];
  configOptions: ConfigOption[];
  availableCommands: AvailableCommand[];
  contextUsed: number;
  contextSize: number;
  costAmount: number;
  costCurrency: string;
  error: string;
  ultracode: boolean;
  recovering: boolean;
  crashCount: number;
  lastSeq: number;
  oldestSeq: number;
  truncated: boolean;
  hasEarlierHistory: boolean;
  pendingPermissions: PermissionRequest[];
  queuedPrompts: QueuedPromptItem[];
  activeToolCount: number;
  queuePaused: boolean;
  blocks: StreamBlock[];
  focusedBlockId: string | null;
}

/**
 * Frontend live scrollback caps. Full history stays archived on disk (.jsonl / .jsonl.gz)
 * and loads on demand via `loadThreadHistory`, while the virtualized list keeps DOM size small.
 */
export const MAX_STREAM_BLOCKS = 12000;
export const MAX_STREAM_CHARS = 16 * 1024 * 1024;
export const MAX_CRASH_RETRIES = 3;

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

export function isDisplayCollapsibleBlock(block: DisplayBlock): block is DisplayCollapsibleBlock {
  return block.kind === 'tool_group' || isCollapsibleBlock(block);
}

/**
 * Condenses runs containing 2+ `tool_call` blocks (bridging interleaved `thought` blocks and
 * tool-owned `diff` blocks) into a single `ToolGroupBlock` with a stable ID (`tool_group:<firstId>`).
 * Isolated single tool calls and trailing non-owned thoughts/diffs stay ungrouped.
 */
export function groupToolBlocks(
  blocks: readonly StreamBlock[],
  groupCollapsedOverrides?: Readonly<Record<string, boolean>>,
  defaultCollapsed = true,
): DisplayBlock[] {
  if (blocks.length < 2) {
    return blocks.slice();
  }

  const out: DisplayBlock[] = [];
  for (let i = 0; i < blocks.length; i++) {
    const start = blocks[i];
    if (start.kind !== 'tool_call' || start.toolCallId.startsWith('shell-')) {
      out.push(start);
      continue;
    }

    const run: CollapsibleStreamBlock[] = [];
    const toolCallIds = new Set<string>();
    let toolCount = 0;
    let lastToolOrOwnedDiffIdx = -1;

    let j = i;
    while (j < blocks.length) {
      const cur = blocks[j];
      if (cur.kind === 'tool_call') {
        if (cur.toolCallId.startsWith('shell-')) {
          break;
        }
        run.push(cur);
        toolCallIds.add(cur.toolCallId);
        toolCount++;
        lastToolOrOwnedDiffIdx = run.length - 1;
      } else if (cur.kind === 'thought') {
        run.push(cur);
      } else if (cur.kind === 'diff') {
        run.push(cur);
        if (cur.toolCallId && toolCallIds.has(cur.toolCallId)) {
          lastToolOrOwnedDiffIdx = run.length - 1;
        }
      } else {
        break;
      }
      j++;
    }

    if (toolCount < 2) {
      for (const item of run) {
        out.push(item);
      }
      i = j - 1;
      continue;
    }

    const included = run.slice(0, lastToolOrOwnedDiffIdx + 1);
    const trailing = run.slice(lastToolOrOwnedDiffIdx + 1);

    const counts: ToolGroupCounts = {
      total: toolCount,
      ok: 0,
      err: 0,
      running: 0,
      pending: 0,
      thoughts: 0,
      diffs: 0,
    };

    let lastRunningTitle = '';
    let lastPendingTitle = '';
    let lastFailedTitle = '';
    let lastToolTitle = '';

    for (const item of included) {
      if (item.kind === 'tool_call') {
        lastToolTitle = item.title;
        switch (item.status) {
          case 'completed':
            counts.ok++;
            break;
          case 'failed':
            counts.err++;
            lastFailedTitle = item.title;
            break;
          case 'in_progress':
            counts.running++;
            lastRunningTitle = item.title;
            break;
          case 'pending':
            counts.pending++;
            lastPendingTitle = item.title;
            break;
        }
      } else if (item.kind === 'thought') {
        counts.thoughts++;
      } else if (item.kind === 'diff') {
        counts.diffs++;
      }
    }

    const id = `tool_group:${included[0].id}`;
    const collapsed =
      groupCollapsedOverrides && Object.prototype.hasOwnProperty.call(groupCollapsedOverrides, id)
        ? groupCollapsedOverrides[id]
        : defaultCollapsed;

    out.push({
      id,
      kind: 'tool_group',
      blocks: included,
      counts,
      previewTitle: lastRunningTitle || lastPendingTitle || lastFailedTitle || lastToolTitle,
      collapsed,
      timestamp: included[included.length - 1].timestamp ?? included[0].timestamp,
    });

    for (const item of trailing) {
      out.push(item);
    }
    i = j - 1;
  }

  return out;
}

/**
 * Computes the next focusable collapsible block ID across `displayBlocks` (stepping into
 * expanded `tool_group` children and skipping children of collapsed groups).
 */
export function nextDisplayBlockFocus(
  blocks: readonly DisplayBlock[],
  currentFocusedId: string | null,
  direction: 1 | -1,
): string | null {
  const focusableIds: string[] = [];
  for (const block of blocks) {
    if (block.kind === 'tool_group') {
      focusableIds.push(block.id);
      if (!block.collapsed) {
        for (const child of block.blocks) {
          focusableIds.push(child.id);
        }
      }
    } else if (isCollapsibleBlock(block)) {
      focusableIds.push(block.id);
    }
  }
  if (focusableIds.length === 0) {
    return null;
  }
  const currentIdx = currentFocusedId ? focusableIds.indexOf(currentFocusedId) : -1;
  if (currentIdx === -1) {
    return focusableIds[direction === -1 ? focusableIds.length - 1 : 0];
  }
  const nextIdx = Math.max(0, Math.min(focusableIds.length - 1, currentIdx + direction));
  return focusableIds[nextIdx];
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

export function normalizeCrashCount(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? Math.floor(value) : 0;
}

export function normalizeTokenCount(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? Math.floor(value) : 0;
}

export function formatTokenCount(n: number): string {
  if (n >= 1_000_000) {
    const m = n / 1_000_000;
    return m >= 10 || Number.isInteger(m) ? `${Math.round(m)}M` : `${m.toFixed(1).replace(/\.0$/, '')}M`;
  }
  if (n >= 1_000) {
    const k = n / 1_000;
    return k >= 100 || Number.isInteger(k) ? `${Math.round(k)}k` : `${k.toFixed(1).replace(/\.0$/, '')}k`;
  }
  return String(Math.max(0, Math.floor(n)));
}

export interface ContextUsageDisplay {
  label: string;
  tooltip: string;
  pct: number | null;
  level: 'normal' | 'warn' | 'err';
}

export function formatContextUsage(used: number, size: number): ContextUsageDisplay | null {
  const u = normalizeTokenCount(used);
  const s = normalizeTokenCount(size);
  if (u === 0 && s === 0) return null;
  if (s > 0) {
    const pct = Math.min(100, Math.round((u / s) * 100));
    const level: 'normal' | 'warn' | 'err' = pct >= 90 ? 'err' : pct >= 70 ? 'warn' : 'normal';
    return {
      label: `ctx ${formatTokenCount(u)} / ${formatTokenCount(s)} (${pct}%)`,
      tooltip: `Context window: ${u.toLocaleString()} / ${s.toLocaleString()} tokens (${pct}%)`,
      pct,
      level,
    };
  }
  return {
    label: `ctx ${formatTokenCount(u)}`,
    tooltip: `Context used: ${u.toLocaleString()} tokens`,
    pct: null,
    level: 'normal',
  };
}

export function formatSessionCost(amount: number, currency: string): string | null {
  if (typeof amount !== 'number' || !Number.isFinite(amount) || amount <= 0) return null;
  const cur = (currency || 'USD').trim().toUpperCase();
  const formatted = amount < 0.01 ? amount.toFixed(4) : amount.toFixed(2);
  return cur === 'USD' ? `$${formatted}` : `${formatted} ${cur}`;
}

export function createInitialSessionState(): SessionState {
  return {
    sessionId: '',
    runState: 'stopped',
    harness: 'agy',
    model: '',
    effort: '',
    branch: '',
    cwd: '',
    permissionMode: '',
    availableModes: [],
    configOptions: [],
    availableCommands: [],
    contextUsed: 0,
    contextSize: 0,
    costAmount: 0,
    costCurrency: '',
    error: '',
    ultracode: false,
    recovering: false,
    crashCount: 0,
    lastSeq: 0,
    oldestSeq: 0,
    truncated: false,
    hasEarlierHistory: false,
    pendingPermissions: [],
    queuedPrompts: [],
    activeToolCount: 0,
    queuePaused: false,
    blocks: [],
    focusedBlockId: null,
  };
}

const blockCharCache = new WeakMap<StreamBlock, number>();

function measureUnknownChars(value: unknown): number {
  if (value === undefined || value === null) return 0;
  if (typeof value === 'string') return value.length;
  try {
    return JSON.stringify(value).length;
  } catch {
    return String(value).length;
  }
}

/**
 * Returns the deterministic character footprint of an immutable `StreamBlock`, cached in a WeakMap
 * so cap enforcement across thousands of blocks stays O(n) with ~10ns per block.
 */
export function estimateBlockChars(block: StreamBlock): number {
  const cached = blockCharCache.get(block);
  if (cached !== undefined) {
    return cached;
  }
  let chars = 0;
  switch (block.kind) {
    case 'user':
    case 'assistant':
    case 'thought':
      chars = block.text.length;
      break;
    case 'system':
      chars = block.message.length;
      break;
    case 'plan':
      for (const entry of block.entries) {
        chars += entry.content.length + entry.status.length;
      }
      break;
    case 'diff':
      chars = block.path.length + block.oldText.length + block.newText.length;
      break;
    case 'a2a_message':
      chars =
        block.from.length +
        (block.to?.length ?? 0) +
        block.summary.length +
        block.body.length;
      break;
    case 'tool_call':
      chars = block.title.length + block.toolKind.length;
      chars += measureUnknownChars(block.rawInput);
      chars += measureUnknownChars(block.rawOutput);
      for (const item of block.content) {
        if (item.text) chars += item.text.length;
        if (item.path) chars += item.path.length;
        if (item.oldText) chars += item.oldText.length;
        if (item.newText) chars += item.newText.length;
      }
      break;
  }
  blockCharCache.set(block, chars);
  return chars;
}

function clampSingleBlock(block: StreamBlock, maxChars: number): StreamBlock {
  const limit = Math.max(1, maxChars);
  switch (block.kind) {
    case 'user':
    case 'assistant':
    case 'thought':
      return block.text.length > limit
        ? { ...block, text: block.text.slice(block.text.length - limit) }
        : block;
    case 'system':
      return block.message.length > limit
        ? { ...block, message: block.message.slice(block.message.length - limit) }
        : block;
    case 'a2a_message':
      return block.body.length > limit
        ? { ...block, body: block.body.slice(block.body.length - limit) }
        : block;
    case 'diff': {
      const half = Math.max(1, Math.floor(limit / 2));
      return {
        ...block,
        oldText: block.oldText.length > half ? block.oldText.slice(block.oldText.length - half) : block.oldText,
        newText: block.newText.length > half ? block.newText.slice(block.newText.length - half) : block.newText,
      };
    }
    case 'tool_call': {
      const nextContent = block.content.map((item) => {
        if (item.type === 'text' && item.text && item.text.length > limit) {
          return { ...item, text: item.text.slice(item.text.length - limit) };
        }
        return item;
      });
      return {
        ...block,
        rawInput: measureUnknownChars(block.rawInput) > limit ? undefined : block.rawInput,
        rawOutput: measureUnknownChars(block.rawOutput) > limit ? undefined : block.rawOutput,
        content: nextContent,
      };
    }
    case 'plan':
      return block;
  }
}

/**
 * Enforces deterministic exact-tail block-count and char-count caps so live streams and
 * snapshot+live replays always converge to the exact same suffix.
 * Sets `truncated = true` only when an eviction or clamp actually occurs.
 */
export function enforceBlockCaps(
  state: SessionState,
  maxBlocks = MAX_STREAM_BLOCKS,
  maxChars = MAX_STREAM_CHARS,
): SessionState {
  const blocks = state.blocks;
  if (blocks.length === 0) {
    return state;
  }
  const blockLimit = Math.max(1, Math.floor(maxBlocks));
  const charLimit = Math.max(1, Math.floor(maxChars));

  let dropCount = blocks.length > blockLimit ? blocks.length - blockLimit : 0;
  let totalChars = 0;
  for (let i = dropCount; i < blocks.length; i++) {
    totalChars += estimateBlockChars(blocks[i]);
  }

  while (blocks.length - dropCount > 1 && totalChars > charLimit) {
    totalChars -= estimateBlockChars(blocks[dropCount]);
    dropCount++;
  }

  let nextBlocks = dropCount > 0 ? blocks.slice(dropCount) : blocks;
  let mutated = dropCount > 0;

  if (nextBlocks.length === 1 && estimateBlockChars(nextBlocks[0]) > charLimit) {
    const clamped = clampSingleBlock(nextBlocks[0], charLimit);
    if (clamped !== nextBlocks[0]) {
      nextBlocks = [clamped];
      mutated = true;
    }
  }

  if (!mutated) {
    return state;
  }

  const focusedStillPresent =
    state.focusedBlockId !== null && nextBlocks.some((b) => b.id === state.focusedBlockId);

  return {
    ...state,
    blocks: nextBlocks,
    truncated: true,
    focusedBlockId: focusedStillPresent ? state.focusedBlockId : null,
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
    collapsed: !toolCallId.startsWith('shell-'),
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
  /** Override maximum retained blocks (defaults to `MAX_STREAM_BLOCKS`). */
  maxBlocks?: number;
  /** Override maximum retained characters across blocks (defaults to `MAX_STREAM_CHARS`). */
  maxChars?: number;
}

export function applySessionEvent(
  state: SessionState,
  ev: SessionEvent,
  options: ApplyEventOptions = {},
): SessionState {
  const replay = Boolean(options.replay);
  const maxBlocks = options.maxBlocks ?? MAX_STREAM_BLOCKS;
  const maxChars = options.maxChars ?? MAX_STREAM_CHARS;
  const cap = (s: SessionState): SessionState => enforceBlockCaps(s, maxBlocks, maxChars);

  if (!replay && ev.seq <= state.lastSeq) {
    return state;
  }

  let next: SessionState = {
    ...state,
    lastSeq: replay ? Math.max(state.lastSeq, ev.seq) : ev.seq,
    oldestSeq:
      ev.kind !== 'state' && ev.kind !== 'clear' && ev.seq > 0
        ? state.oldestSeq > 0
          ? Math.min(state.oldestSeq, ev.seq)
          : ev.seq
        : state.oldestSeq,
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
        oldestSeq: 0,
        truncated: false,
        hasEarlierHistory: false,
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
        effort: ev.effort ?? (nextRunState === 'stopped' ? '' : next.effort),
        branch: ev.branch ?? '',
        cwd: ev.cwd ?? '',
        permissionMode: ev.permissionMode ?? '',
        availableModes:
          ev.availableModes !== undefined
            ? ev.availableModes
            : nextRunState === 'stopped'
              ? []
              : next.availableModes,
        configOptions:
          ev.configOptions !== undefined
            ? ev.configOptions
            : nextRunState === 'stopped'
              ? []
              : next.configOptions,
        availableCommands:
          ev.availableCommands !== undefined
            ? ev.availableCommands
            : nextRunState === 'stopped'
              ? []
              : next.availableCommands,
        contextUsed:
          typeof ev.contextUsed === 'number' ? normalizeTokenCount(ev.contextUsed) : next.contextUsed,
        contextSize:
          typeof ev.contextSize === 'number' ? normalizeTokenCount(ev.contextSize) : next.contextSize,
        costAmount:
          typeof ev.costAmount === 'number' && Number.isFinite(ev.costAmount)
            ? ev.costAmount
            : next.costAmount,
        costCurrency: ev.costCurrency ?? next.costCurrency,
        error: ev.error ?? '',
        ultracode: Boolean(ev.ultracode),
        recovering: Boolean(ev.recovering),
        crashCount: normalizeCrashCount(ev.crashCount),
        pendingPermissions: nextPending,
        queuedPrompts: ev.queuedPrompts ?? [],
        activeToolCount: normalizeTokenCount(ev.activeToolCount),
        queuePaused: Boolean(ev.queuePaused),
        hasEarlierHistory:
          ev.hasEarlierHistory !== undefined
            ? Boolean(ev.hasEarlierHistory)
            : next.hasEarlierHistory,
      };
    }

    case 'user_message': {
      const text = ev.text ?? '';
      const block: UserBlock = {
        id: `user:${ev.seq}`,
        kind: 'user',
        text,
        timestamp: ev.timestamp,
        ...(ev.delivery ? { delivery: ev.delivery } : {}),
      };
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
    }

    case 'steer_read': {
      const targetId = typeof ev.targetSeq === 'number' && ev.targetSeq > 0 ? `user:${ev.targetSeq}` : '';
      if (!targetId) {
        return next;
      }
      const readAt = ev.timestamp || new Date().toISOString();
      let changed = false;
      const blocks = next.blocks.map((block) => {
        if (block.kind === 'user' && block.id === targetId && !block.steerReadAt) {
          changed = true;
          return {
            ...block,
            delivery: block.delivery ?? 'hard',
            steerReadAt: readAt,
          };
        }
        return block;
      });
      return changed ? { ...next, blocks } : next;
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
        return cap({
          ...next,
          blocks: [...next.blocks.slice(0, -1), updated],
        });
      }
      const block: AssistantBlock = {
        id: `assistant:${ev.seq}`,
        kind: 'assistant',
        text: chunk,
        timestamp: ev.timestamp,
      };
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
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
        return cap({
          ...next,
          blocks: [...next.blocks.slice(0, -1), updated],
        });
      }
      const block: ThoughtBlock = {
        id: `thought:${ev.seq}`,
        kind: 'thought',
        text: chunk,
        collapsed: true,
        timestamp: ev.timestamp,
      };
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
    }

    case 'tool_call':
    case 'tool_update': {
      return cap({
        ...next,
        blocks: applyToolEvent(next.blocks, ev),
      });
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
        return cap({
          ...next,
          blocks: [...next.blocks.slice(0, -1), updated],
        });
      }
      const block: PlanBlock = {
        id: `plan:${ev.seq}`,
        kind: 'plan',
        entries,
        timestamp: ev.timestamp,
      };
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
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
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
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
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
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
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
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
      return cap({
        ...next,
        blocks: [...next.blocks, block],
      });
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
  options: Omit<ApplyEventOptions, 'replay'> = {},
): SessionState {
  let state: SessionState = {
    sessionId: snapshot.sessionId,
    runState: snapshot.state,
    harness: snapshot.harness,
    model: snapshot.model,
    effort: snapshot.effort ?? '',
    branch: snapshot.branch,
    cwd: snapshot.cwd,
    permissionMode: snapshot.permissionMode,
    availableModes: snapshot.availableModes ?? [],
    configOptions: snapshot.configOptions ?? [],
    availableCommands: snapshot.availableCommands ?? [],
    contextUsed: normalizeTokenCount(snapshot.contextUsed),
    contextSize: normalizeTokenCount(snapshot.contextSize),
    costAmount:
      typeof snapshot.costAmount === 'number' && Number.isFinite(snapshot.costAmount)
        ? snapshot.costAmount
        : 0,
    costCurrency: snapshot.costCurrency ?? '',
    error: snapshot.error,
    ultracode: Boolean(snapshot.ultracode),
    recovering: Boolean(snapshot.recovering),
    crashCount: normalizeCrashCount(snapshot.crashCount),
    lastSeq: 0,
    oldestSeq: 0,
    truncated: snapshot.truncated,
    hasEarlierHistory: Boolean(snapshot.hasEarlierHistory),
    pendingPermissions: [...snapshot.pendingPermissions],
    queuedPrompts: [...(snapshot.queuedPrompts ?? [])],
    activeToolCount: normalizeTokenCount(snapshot.activeToolCount),
    queuePaused: Boolean(snapshot.queuePaused),
    blocks: [],
    focusedBlockId: null,
  };

  for (const ev of snapshot.events) {
    state = applySessionEvent(state, ev, { ...options, replay: true });
  }

  state = {
    ...state,
    lastSeq: Math.max(state.lastSeq, snapshot.lastSeq),
  };

  for (const ev of bufferedEvents) {
    state = applySessionEvent(state, ev, options);
  }

  return state;
}

/**
 * Prepends an older page of archived events (from `SessionService.LoadThreadHistory`) ahead of the
 * currently loaded scrollback without re-evicting the live tail, deduplicating by block ID.
 */
export function prependHistoryPage(
  state: SessionState,
  events: readonly SessionEvent[],
  hasMore: boolean,
  oldestSeq: number,
): SessionState {
  if (events.length === 0) {
    return {
      ...state,
      hasEarlierHistory: hasMore,
    };
  }
  let pageState = createInitialSessionState();
  for (const ev of events) {
    pageState = applySessionEvent(pageState, ev, {
      replay: true,
      maxBlocks: Number.MAX_SAFE_INTEGER,
      maxChars: Number.MAX_SAFE_INTEGER,
    });
  }
  const existingIds = new Set(state.blocks.map((b) => b.id));
  const prepended = pageState.blocks.filter((b) => !existingIds.has(b.id));
  const nextOldest =
    oldestSeq > 0
      ? state.oldestSeq > 0
        ? Math.min(state.oldestSeq, oldestSeq)
        : oldestSeq
      : pageState.oldestSeq > 0
        ? state.oldestSeq > 0
          ? Math.min(state.oldestSeq, pageState.oldestSeq)
          : pageState.oldestSeq
        : state.oldestSeq;
  return {
    ...state,
    oldestSeq: nextOldest,
    hasEarlierHistory: hasMore,
    truncated: false,
    blocks: [...prepended, ...state.blocks],
  };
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
  return enforceBlockCaps({
    ...state,
    blocks: [...state.blocks, block],
  });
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
  return enforceBlockCaps({
    ...state,
    blocks: [...state.blocks, block],
  });
}
