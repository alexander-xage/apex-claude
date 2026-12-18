import type { A2AMessageBlock, ToolCallBlock } from './stream';
import type { ThreadRecord } from './threads';
import type { A2ADirection, RunState, ToolCallStatus } from './types';

export const SWARM_FEED_CAP = 200;

const SUBAGENT_TOOL_RE =
  /\[subagent\]|\bsubagent\b|\bswarm\b|invoke_subagent|spawn_subagent|launch_thread|delegate_worker/i;

export interface SwarmSubagentRow {
  id: string;
  title: string;
  status: ToolCallStatus;
  summary: string;
  toolKind: string;
  timestamp?: string;
}

export interface SwarmCoordinatorGroup {
  thread: ThreadRecord;
  children: ThreadRecord[];
  subagents: SwarmSubagentRow[];
  a2aCount: number;
  activeCount: number;
}

export interface SwarmFeedItem {
  id: string;
  threadId: string;
  threadTitle: string;
  from: string;
  fromThreadId?: string;
  to?: string;
  toThreadId?: string;
  direction?: A2ADirection;
  summary: string;
  body: string;
  timestamp?: string;
  seq: number;
}

export interface SwarmActivity {
  coordinators: SwarmCoordinatorGroup[];
  feed: SwarmFeedItem[];
  activeCount: number;
}

/**
 * Builds the canonical Swarm launch/kickoff prompt for the target harness.
 * Shared between LauncherPane, ChatCanvas, and SwarmPane so `/swarm` behaves identically everywhere.
 */
export function buildSwarmPrompt(harness: string, goal: string): string {
  const trimmed = goal.trim();
  const normalizedHarness = harness.trim().toLowerCase();

  if (normalizedHarness === 'agy') {
    if (!trimmed) return '/swarm';
    return /^\/swarm(?:\s|$)/i.test(trimmed) ? trimmed : `/swarm ${trimmed}`;
  }

  if (normalizedHarness === 'claude') {
    const taskLine = trimmed
      ? `Goal: ${trimmed}`
      : 'Goal: Coordinate the current task with parallel workers.';
    return [
      'You are the Swarm Coordinator.',
      taskLine,
      'Split independent work across parallel workers using Claude Agent Teams / native subagents and/or ApexCode MCP tools (`spawn_subagent`, `launch_thread`, `send_message`).',
      'Keep each worker narrowly scoped with clear ownership, verify results before combining them, and report a concise final summary.',
    ].join('\n');
  }

  const taskLine = trimmed
    ? `Goal: ${trimmed}`
    : 'Goal: Coordinate the current task with parallel workers.';
  return [
    'You are the Swarm Coordinator.',
    taskLine,
    'Coordinate parallel workers using ApexCode built-in MCP tools (`spawn_subagent`, `launch_thread`, `delegate_worker`, and `send_message`).',
    'Assign disjoint scopes to each worker, track progress via messages, verify integrated results, and summarize the outcome.',
  ].join('\n');
}

function isRunningState(state: RunState): boolean {
  return state === 'running' || state === 'starting' || state === 'waiting-permission';
}

function isActiveToolStatus(status: ToolCallStatus): boolean {
  return status === 'in_progress' || status === 'pending';
}

export function isSwarmToolCall(block: ToolCallBlock): boolean {
  return (
    SUBAGENT_TOOL_RE.test(block.title) ||
    SUBAGENT_TOOL_RE.test(block.toolKind) ||
    SUBAGENT_TOOL_RE.test(block.toolCallId)
  );
}

function summarizeToolCall(block: ToolCallBlock): string {
  for (const item of block.content) {
    if (item.type === 'text' && item.text) {
      const firstLine = item.text
        .replace(/\r\n/g, '\n')
        .split('\n')
        .map((line) => line.trim())
        .find((line) => line.length > 0);
      if (firstLine) {
        return firstLine.length > 140 ? `${firstLine.slice(0, 139)}…` : firstLine;
      }
    }
  }
  if (typeof block.rawInput === 'string' && block.rawInput.trim()) {
    const s = block.rawInput.trim();
    return s.length > 140 ? `${s.slice(0, 139)}…` : s;
  }
  if (block.rawInput && typeof block.rawInput === 'object') {
    const rec = block.rawInput as Record<string, unknown>;
    for (const key of ['Role', 'role', 'title', 'Prompt', 'prompt', 'task', 'goal', 'brief']) {
      const val = rec[key];
      if (typeof val === 'string' && val.trim()) {
        const s = val.trim().replace(/\s+/g, ' ');
        return s.length > 140 ? `${s.slice(0, 139)}…` : s;
      }
    }
  }
  return '';
}

function extractSubagentRows(thread: ThreadRecord): SwarmSubagentRow[] {
  const rows: SwarmSubagentRow[] = [];
  for (const block of thread.session.blocks) {
    if (block.kind === 'tool_call' && isSwarmToolCall(block)) {
      rows.push({
        id: block.id,
        title: block.title || block.toolCallId,
        status: block.status,
        summary: summarizeToolCall(block),
        toolKind: block.toolKind,
        timestamp: block.timestamp,
      });
    }
  }
  return rows;
}

function parseA2ASeq(blockId: string, fallback: number): number {
  const match = /^a2a:(\d+)$/.exec(blockId);
  if (match) {
    const parsed = Number.parseInt(match[1], 10);
    if (Number.isFinite(parsed)) return parsed;
  }
  return fallback;
}

function toFeedItem(
  thread: ThreadRecord,
  block: A2AMessageBlock,
  seqFallback: number,
): SwarmFeedItem {
  return {
    id: `${thread.info.threadId}:${block.id}`,
    threadId: thread.info.threadId,
    threadTitle: thread.info.title || thread.info.threadId,
    from: block.from,
    fromThreadId: block.fromThreadId,
    to: block.to,
    toThreadId: block.toThreadId,
    direction: block.direction,
    summary: block.summary,
    body: block.body,
    timestamp: block.timestamp,
    seq: parseA2ASeq(block.id, seqFallback),
  };
}

function sortTimestampKey(ts?: string): number {
  if (!ts) return 0;
  const parsed = Date.parse(ts);
  return Number.isFinite(parsed) ? parsed : 0;
}

/**
 * Aggregates swarm coordinators (threads with child threads, native subagent/swarm tool calls,
 * or A2A messages), a chronological A2A feed (newest first, capped at `SWARM_FEED_CAP`), and
 * a total active count (running child threads + running/pending native subagent/swarm tool calls).
 */
export function extractSwarmActivity(threads: readonly ThreadRecord[]): SwarmActivity {
  const byId = new Map<string, ThreadRecord>();
  for (const rec of threads) {
    if (!rec.info.archived) {
      byId.set(rec.info.threadId, rec);
    }
  }

  const activeThreads = [...byId.values()];
  const childrenByParent = new Map<string, ThreadRecord[]>();

  for (const rec of activeThreads) {
    const parentId = rec.info.parentThreadId;
    if (parentId && parentId !== rec.info.threadId && byId.has(parentId)) {
      let bucket = childrenByParent.get(parentId);
      if (!bucket) {
        bucket = [];
        childrenByParent.set(parentId, bucket);
      }
      bucket.push(rec);
    }
  }

  const coordinators: SwarmCoordinatorGroup[] = [];
  const feed: SwarmFeedItem[] = [];
  let totalActiveCount = 0;

  // First collect A2A feed items from all non-archived threads.
  for (const rec of activeThreads) {
    let localIdx = 0;
    for (const block of rec.session.blocks) {
      if (block.kind === 'a2a_message') {
        localIdx += 1;
        feed.push(toFeedItem(rec, block, localIdx));
      }
    }
  }

  // Build coordinator groups for root threads (not attached as a child of another active thread)
  // that have children, native subagent/swarm tool calls, or A2A messages.
  for (const rec of activeThreads) {
    const parentId = rec.info.parentThreadId;
    const isNestedChild = Boolean(parentId && parentId !== rec.info.threadId && byId.has(parentId));
    const children = childrenByParent.get(rec.info.threadId) ?? [];
    const subagents = extractSubagentRows(rec);
    const a2aCount = rec.session.blocks.reduce(
      (sum, b) => sum + (b.kind === 'a2a_message' ? 1 : 0),
      0,
    );

    if (isNestedChild) {
      // Child threads count toward totalActiveCount if running; their own subagent calls count too.
      if (isRunningState(rec.session.runState)) {
        totalActiveCount += 1;
      }
      for (const sa of subagents) {
        if (isActiveToolStatus(sa.status)) {
          totalActiveCount += 1;
        }
      }
      continue;
    }

    if (children.length === 0 && subagents.length === 0 && a2aCount === 0) {
      continue;
    }

    const runningChildren = children.filter((c) => isRunningState(c.session.runState)).length;
    const activeSubagents = subagents.filter((sa) => isActiveToolStatus(sa.status)).length;
    const groupActive = runningChildren + activeSubagents;
    totalActiveCount += activeSubagents; // Running children are counted once in the loop above.

    coordinators.push({
      thread: rec,
      children,
      subagents,
      a2aCount,
      activeCount: groupActive,
    });
  }

  // Sort coordinators: active ones first, then most recent activity.
  coordinators.sort((a, b) => {
    if (a.activeCount !== b.activeCount) return b.activeCount - a.activeCount;
    const aTs = sortTimestampKey(a.thread.info.lastActiveAt || a.thread.info.createdAt);
    const bTs = sortTimestampKey(b.thread.info.lastActiveAt || b.thread.info.createdAt);
    return bTs - aTs;
  });

  // Sort A2A feed newest first, deterministic tie-break on seq.
  feed.sort((a, b) => {
    const aTs = sortTimestampKey(a.timestamp);
    const bTs = sortTimestampKey(b.timestamp);
    if (aTs !== bTs) return bTs - aTs;
    return b.seq - a.seq;
  });

  return {
    coordinators,
    feed: feed.slice(0, SWARM_FEED_CAP),
    activeCount: totalActiveCount,
  };
}

/**
 * Counts active child threads and active native subagent/swarm tool calls owned by one thread.
 */
export function countActiveSwarmForThread(
  thread: ThreadRecord,
  allThreads: readonly ThreadRecord[],
): number {
  const tid = thread.info.threadId;
  let count = 0;
  for (const rec of allThreads) {
    if (rec.info.archived) continue;
    if (rec.info.parentThreadId === tid && isRunningState(rec.session.runState)) {
      count += 1;
    }
  }
  for (const block of thread.session.blocks) {
    if (block.kind === 'tool_call' && isSwarmToolCall(block) && isActiveToolStatus(block.status)) {
      count += 1;
    }
  }
  return count;
}
