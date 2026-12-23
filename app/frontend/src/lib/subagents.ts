import type { ToolCallBlock } from './stream';
import type { ThreadRecord } from './threads';
import type { AgySwarmSnapshot } from './types';

export type NativeSubagentStatus = 'running' | 'completed' | 'failed';
export type NativeSubagentSource = 'agy' | 'agy-swarm' | 'claude' | 'codex' | 'native';

export interface NativeSubagentItem {
  /** Stable ID within the parent thread (`tool:<toolCallId>` or `swarm:<memberName>`). */
  id: string;
  parentThreadId: string;
  source: NativeSubagentSource;
  title: string;
  role: string;
  status: NativeSubagentStatus;
  prompt: string;
  progressLog: string;
  outputText: string;
  conversationId?: string;
  swarmMemberName?: string;
  model?: string;
  timestamp?: string;
}

const UUID_RE = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/i;

const APEXCODE_MCP_SPAWN_TOOLS = new Set([
  'spawn_subagent',
  'spawn_internal_subagent',
  'delegate_worker',
  'launch_thread',
]);

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function readStr(rec: Record<string, unknown> | null, ...keys: string[]): string {
  if (!rec) return '';
  for (const k of keys) {
    const v = rec[k];
    if (typeof v === 'string' && v.trim().length > 0) {
      return v.trim();
    }
  }
  return '';
}

function normalizeToolName(title: string): string {
  const lower = title.trim().toLowerCase();
  // Strip optional MCP server prefix (e.g. `apexcode:spawn_subagent` or `default_api:invoke_subagent`).
  const colonIdx = lower.lastIndexOf(':');
  const slashIdx = lower.lastIndexOf('/');
  const split = Math.max(colonIdx, slashIdx);
  return split >= 0 ? lower.slice(split + 1).trim() : lower;
}

function isApexCodeMCPSpawn(block: ToolCallBlock): boolean {
  const norm = normalizeToolName(block.title);
  if (APEXCODE_MCP_SPAWN_TOOLS.has(norm)) {
    return true;
  }
  for (const name of APEXCODE_MCP_SPAWN_TOOLS) {
    if (norm.startsWith(`${name} `) || norm.startsWith(`${name}(`)) {
      return true;
    }
  }
  return false;
}

function extractConversationId(rawOutput: unknown, textParts: string[]): string | undefined {
  const outRec = asRecord(rawOutput);
  const direct = readStr(outRec, 'conversationId', 'conversation_id', 'sessionId', 'session_id');
  if (direct) return direct;
  if (typeof rawOutput === 'string') {
    const m = UUID_RE.exec(rawOutput);
    if (m) return m[0];
  } else if (outRec) {
    try {
      const m = UUID_RE.exec(JSON.stringify(outRec));
      if (m) return m[0];
    } catch {
      // ignore
    }
  }
  for (const txt of textParts) {
    const m = UUID_RE.exec(txt);
    if (m) return m[0];
  }
  return undefined;
}

function mapToolStatus(status: ToolCallBlock['status']): NativeSubagentStatus {
  if (status === 'failed') return 'failed';
  if (status === 'completed') return 'completed';
  return 'running';
}

function formatRawOutputFallback(rawOutput: unknown): string {
  if (rawOutput === undefined || rawOutput === null) return '';
  if (typeof rawOutput === 'string') return rawOutput.trim();
  try {
    return JSON.stringify(rawOutput, null, 2);
  } catch {
    return String(rawOutput);
  }
}

function detectNativeSubagentTool(
  block: ToolCallBlock,
  parentThreadId: string,
  harness: string,
): NativeSubagentItem | null {
  if (isApexCodeMCPSpawn(block)) {
    return null;
  }

  const input = asRecord(block.rawInput);
  const titleLower = block.title.trim().toLowerCase();
  const normName = normalizeToolName(block.title);
  const kindLower = (block.toolKind || '').trim().toLowerCase();
  const harnessLower = (harness || '').trim().toLowerCase();

  const textParts = block.content
    .filter((c) => c.type === 'text' && typeof c.text === 'string' && c.text.trim().length > 0)
    .map((c) => (c.text as string).trim());

  const isClaudeSubagent =
    block.toolCallId.startsWith('task:') ||
    titleLower.startsWith('[subagent]') ||
    normName === 'agent' ||
    normName === 'task' ||
    Boolean(readStr(input, 'subagent_type', 'taskId', 'taskType'));

  const isAgySubagent =
    normName === 'invoke_subagent' ||
    titleLower.includes('invoke_subagent') ||
    kindLower.includes('subagent') ||
    (Boolean(readStr(input, 'TypeName', 'typeName')) && Boolean(readStr(input, 'Prompt', 'prompt')));

  const isCodexSubagent =
    normName === 'spawn_agent' ||
    normName === 'run_subagent' ||
    titleLower.startsWith('spawn_agent') ||
    (harnessLower === 'codex' &&
      (titleLower.includes('subagent') || Boolean(readStr(input, 'agent_type'))));

  if (!isClaudeSubagent && !isAgySubagent && !isCodexSubagent) {
    return null;
  }

  let source: NativeSubagentSource = 'native';
  if (isAgySubagent || harnessLower === 'agy') {
    source = 'agy';
  } else if (isClaudeSubagent || harnessLower === 'claude') {
    source = 'claude';
  } else if (isCodexSubagent || harnessLower === 'codex') {
    source = 'codex';
  }

  const cleanedTitle = block.title.replace(/^\[subagent\]\s*/i, '').trim();
  const role =
    readStr(input, 'Role', 'role', 'subagent_type', 'TypeName', 'typeName', 'taskType', 'agent_type') ||
    'subagent';
  const title =
    readStr(input, 'Role', 'role', 'description', 'nickname', 'TypeName', 'typeName', 'subagent_type') ||
    (cleanedTitle && cleanedTitle.toLowerCase() !== 'invoke_subagent' && cleanedTitle.toLowerCase() !== 'agent'
      ? cleanedTitle
      : role);

  const prompt = readStr(input, 'Prompt', 'prompt', 'message', 'instructions', 'description');
  const model = readStr(input, 'Model', 'model') || undefined;
  const status = mapToolStatus(block.status);

  let progressLog = '';
  let outputText = '';
  if (textParts.length >= 2) {
    progressLog = textParts[0];
    outputText = textParts.slice(1).join('\n\n');
  } else if (textParts.length === 1) {
    if (status === 'running') {
      progressLog = textParts[0];
    } else {
      outputText = textParts[0];
    }
  }
  if (!outputText && status !== 'running') {
    outputText = formatRawOutputFallback(block.rawOutput);
  }

  const conversationId =
    source === 'agy' ? extractConversationId(block.rawOutput, textParts) : undefined;

  return {
    id: `tool:${block.toolCallId}`,
    parentThreadId,
    source,
    title,
    role,
    status,
    prompt,
    progressLog,
    outputText,
    ...(conversationId ? { conversationId } : {}),
    ...(model ? { model } : {}),
    ...(block.timestamp ? { timestamp: block.timestamp } : {}),
  };
}

/**
 * Extracts all harness-native subagents spawned inside a thread (Claude Agent/Task, AGY
 * invoke_subagent + /swarm members, Codex spawn_agent) while excluding ApexCode MCP spawns
 * (which already appear as full child ThreadRecords).
 */
export function extractNativeSubagents(
  thread: ThreadRecord | null | undefined,
  agySwarm?: AgySwarmSnapshot | null,
): NativeSubagentItem[] {
  if (!thread) return [];
  const items: NativeSubagentItem[] = [];
  const seenConvIds = new Set<string>();
  const harness = thread.session.harness || thread.info.harness;

  for (const block of thread.session.blocks) {
    if (block.kind !== 'tool_call') continue;
    const item = detectNativeSubagentTool(block, thread.info.threadId, harness);
    if (!item) continue;
    if (item.conversationId) {
      seenConvIds.add(item.conversationId);
    }
    items.push(item);
  }

  if (agySwarm?.exists && Array.isArray(agySwarm.members)) {
    for (const member of agySwarm.members) {
      if (!member.name || member.role === 'coordinator' || member.name === 'coordinator') {
        continue;
      }
      if (member.conversationId && seenConvIds.has(member.conversationId)) {
        continue;
      }
      const status: NativeSubagentStatus = member.killed
        ? 'failed'
        : member.state === 'working'
          ? 'running'
          : 'completed';
      items.push({
        id: `swarm:${member.name}`,
        parentThreadId: thread.info.threadId,
        source: 'agy-swarm',
        title: member.name,
        role: member.role || 'swarm worker',
        status,
        prompt: member.task || '',
        progressLog: member.lastPostSnippet || '',
        outputText: member.lastPostSnippet || '',
        ...(member.conversationId ? { conversationId: member.conversationId } : {}),
        swarmMemberName: member.name,
        ...(member.appliedModel || member.model
          ? { model: member.appliedModel || member.model }
          : {}),
        ...(member.lastPostTime ? { timestamp: member.lastPostTime } : {}),
      });
    }
  }

  return items;
}

export function nativeSubagentBadge(source: NativeSubagentSource): string {
  switch (source) {
    case 'agy':
      return 'AGY·nat';
    case 'agy-swarm':
      return 'SWARM';
    case 'claude':
      return 'CLD·nat';
    case 'codex':
      return 'CDX·nat';
    default:
      return 'NATIVE';
  }
}
