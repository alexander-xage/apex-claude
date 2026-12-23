import { describe, expect, it } from 'vitest';
import { createInitialSessionState, type ToolCallBlock } from './stream';
import { extractNativeSubagents, nativeSubagentBadge } from './subagents';
import type { ThreadRecord } from './threads';
import type { AgySwarmSnapshot } from './types';

function makeThread(
  harness: string,
  tools: ToolCallBlock[],
): ThreadRecord {
  const session = createInitialSessionState();
  session.harness = harness;
  session.blocks = tools;
  return {
    info: {
      threadId: 't1',
      sessionId: 's1',
      title: 'Main',
      workspaceId: 'w1',
      harness,
      cwd: '/repo',
      branch: 'master',
      state: 'running',
      model: '',
      error: '',
      createdAt: '2026-12-22T00:00:00Z',
    },
    session,
    hydrated: true,
    seenInRoster: true,
    bufferedEvents: [],
    unread: false,
    unreadA2A: false,
    unreadA2ACount: 0,
  };
}

describe('extractNativeSubagents', () => {
  it('detects AGY invoke_subagent calls, extracts conversationId, and ignores ApexCode MCP spawns', () => {
    const thread = makeThread('agy', [
      {
        id: 'tool:mcp1',
        kind: 'tool_call',
        toolCallId: 'mcp1',
        title: 'apexcode:spawn_subagent',
        toolKind: 'other',
        status: 'completed',
        rawInput: { brief: 'cross-acp' },
        content: [],
        locations: [],
        collapsed: true,
      },
      {
        id: 'tool:agy1',
        kind: 'tool_call',
        toolCallId: 'agy1',
        title: 'invoke_subagent',
        toolKind: 'other',
        status: 'in_progress',
        rawInput: {
          TypeName: 'research',
          Role: 'Codebase Researcher',
          Prompt: 'Inspect auth handlers',
          Model: 'flash',
        },
        rawOutput: { conversationId: '11111111-2222-3333-4444-555555555555' },
        content: [],
        locations: [],
        collapsed: true,
      },
    ]);

    const out = extractNativeSubagents(thread);
    expect(out).toHaveLength(1);
    expect(out[0]).toMatchObject({
      id: 'tool:agy1',
      parentThreadId: 't1',
      source: 'agy',
      title: 'Codebase Researcher',
      role: 'Codebase Researcher',
      status: 'running',
      prompt: 'Inspect auth handlers',
      model: 'flash',
      conversationId: '11111111-2222-3333-4444-555555555555',
    });
    expect(nativeSubagentBadge(out[0].source)).toBe('AGY·nat');
  });

  it('detects Claude Agent/Task native subagents with progress log and final result', () => {
    const thread = makeThread('claude', [
      {
        id: 'tool:tu_1',
        kind: 'tool_call',
        toolCallId: 'tu_1',
        title: '[subagent] Explore database layer',
        toolKind: 'other',
        status: 'completed',
        rawInput: {
          subagent_type: 'Explore',
          description: 'Explore database layer',
          prompt: 'Find all SQL queries',
        },
        content: [
          { type: 'text', text: '• Grep: SELECT\n• Read: db.go' },
          { type: 'text', text: 'Found 3 SQL queries in db.go.' },
        ],
        locations: [],
        collapsed: true,
      },
    ]);

    const out = extractNativeSubagents(thread);
    expect(out).toHaveLength(1);
    expect(out[0]).toMatchObject({
      id: 'tool:tu_1',
      source: 'claude',
      title: 'Explore database layer',
      role: 'Explore',
      status: 'completed',
      prompt: 'Find all SQL queries',
      progressLog: '• Grep: SELECT\n• Read: db.go',
      outputText: 'Found 3 SQL queries in db.go.',
    });
    expect(nativeSubagentBadge('claude')).toBe('CLD·nat');
  });

  it('detects Codex spawn_agent subagents and AGY /swarm members without duplicating conversationIds', () => {
    const codexThread = makeThread('codex', [
      {
        id: 'tool:cx1',
        kind: 'tool_call',
        toolCallId: 'cx1',
        title: 'spawn_agent',
        toolKind: 'other',
        status: 'failed',
        rawInput: { agent_type: 'explorer', message: 'Check tests' },
        content: [{ type: 'text', text: 'timed out' }],
        locations: [],
        collapsed: true,
      },
    ]);
    const cx = extractNativeSubagents(codexThread);
    expect(cx).toHaveLength(1);
    expect(cx[0]).toMatchObject({
      source: 'codex',
      role: 'explorer',
      status: 'failed',
      prompt: 'Check tests',
      outputText: 'timed out',
    });

    const agyThread = makeThread('agy', []);
    const swarm: AgySwarmSnapshot = {
      threadId: 't1',
      sessionId: 's1',
      swarmId: 'sw1',
      exists: true,
      title: 'Swarm',
      live: true,
      workingCount: 1,
      waitingCount: 0,
      stoppedCount: 0,
      killedCount: 0,
      postCount: 2,
      members: [
        { name: 'coordinator', conversationId: 'c0', role: 'coordinator', state: 'working', killed: false },
        {
          name: 'worker-ui',
          conversationId: 'c1',
          role: 'worker',
          state: 'working',
          task: 'Build UI',
          model: 'gemini-4-neon',
          killed: false,
        },
      ],
      posts: [],
    };
    const swOut = extractNativeSubagents(agyThread, swarm);
    expect(swOut).toHaveLength(1);
    expect(swOut[0]).toMatchObject({
      id: 'swarm:worker-ui',
      source: 'agy-swarm',
      title: 'worker-ui',
      status: 'running',
      conversationId: 'c1',
      swarmMemberName: 'worker-ui',
      prompt: 'Build UI',
    });
  });
});
