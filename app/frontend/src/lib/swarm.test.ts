import { describe, expect, it } from 'vitest';
import { createInitialSessionState, type StreamBlock } from './stream';
import {
  buildSwarmPrompt,
  countActiveSwarmForThread,
  extractSwarmActivity,
  SWARM_FEED_CAP,
} from './swarm';
import type { ThreadRecord } from './threads';
import type { RunState } from './types';

function makeThread(opts: {
  id: string;
  title?: string;
  harness?: string;
  state?: RunState;
  parentThreadId?: string;
  archived?: boolean;
  lastActiveAt?: string;
  blocks?: StreamBlock[];
}): ThreadRecord {
  return {
    info: {
      threadId: opts.id,
      title: opts.title ?? opts.id,
      workspaceId: 'w1',
      harness: opts.harness ?? 'agy',
      cwd: '/repo',
      branch: 'main',
      state: opts.state ?? 'idle',
      sessionId: `sess-${opts.id}`,
      model: '',
      error: '',
      createdAt: '2026-12-18T10:00:00Z',
      lastActiveAt: opts.lastActiveAt ?? '2026-12-18T10:00:00Z',
      parentThreadId: opts.parentThreadId,
      archived: opts.archived,
    },
    session: {
      ...createInitialSessionState(),
      runState: opts.state ?? 'idle',
      harness: opts.harness ?? 'agy',
      blocks: opts.blocks ?? [],
    },
    hydrated: true,
    seenInRoster: true,
    bufferedEvents: [],
    unread: false,
    unreadA2A: false,
    unreadA2ACount: 0,
  };
}

describe('buildSwarmPrompt', () => {
  it('activates native /swarm for agy', () => {
    expect(buildSwarmPrompt('agy', '')).toBe('/swarm');
    expect(buildSwarmPrompt('agy', '   ')).toBe('/swarm');
    expect(buildSwarmPrompt('agy', 'fix auth')).toBe('/swarm fix auth');
    expect(buildSwarmPrompt('agy', '/swarm already prefixed')).toBe('/swarm already prefixed');
  });

  it('builds coordinator prompt for claude', () => {
    const prompt = buildSwarmPrompt('claude', 'refactor parser');
    expect(prompt).toContain('Swarm Coordinator');
    expect(prompt).toContain('Goal: refactor parser');
    expect(prompt).toContain('Agent Teams');
    expect(prompt).toContain('spawn_subagent');
    expect(prompt).toContain('launch_thread');
    expect(prompt).toContain('send_message');
  });

  it('builds coordinator prompt for codex and other harnesses', () => {
    const codex = buildSwarmPrompt('codex', 'add tests');
    expect(codex).toContain('Swarm Coordinator');
    expect(codex).toContain('Goal: add tests');
    expect(codex).toContain('delegate_worker');
    expect(codex).toContain('spawn_subagent');
    expect(codex).toContain('send_message');

    const empty = buildSwarmPrompt('other', '');
    expect(empty).toContain('Swarm Coordinator');
    expect(empty).toContain('parallel workers');
  });
});

describe('extractSwarmActivity', () => {
  it('groups child threads, native subagent tool calls, and A2A feed cleanly', () => {
    const plain = makeThread({ id: 'plain', title: 'Regular chat' });
    const parent = makeThread({
      id: 'coord',
      title: 'Coordinator',
      harness: 'agy',
      state: 'running',
      lastActiveAt: '2026-12-18T11:00:00Z',
      blocks: [
        {
          id: 'tool:tc1',
          kind: 'tool_call',
          toolCallId: 'tc1',
          title: '[subagent] Codebase Researcher',
          toolKind: 'other',
          status: 'in_progress',
          rawInput: { Role: 'Codebase Researcher', Prompt: 'Inspect auth middleware' },
          content: [],
          locations: [],
          collapsed: true,
          timestamp: '2026-12-18T10:59:00Z',
        },
        {
          id: 'tool:tc2',
          kind: 'tool_call',
          toolCallId: 'tc2',
          title: 'Read README.md',
          toolKind: 'read',
          status: 'completed',
          content: [],
          locations: [],
          collapsed: true,
        },
        {
          id: 'a2a:2',
          kind: 'a2a_message',
          from: 'child-1',
          fromThreadId: 'child-1',
          to: 'coord',
          toThreadId: 'coord',
          direction: 'incoming',
          summary: 'Found race condition',
          body: 'Detailed trace',
          collapsed: true,
          timestamp: '2026-12-18T11:01:00Z',
        },
      ],
    });
    const childRunning = makeThread({
      id: 'child-1',
      title: 'Auth Worker',
      parentThreadId: 'coord',
      state: 'running',
      blocks: [
        {
          id: 'a2a:1',
          kind: 'a2a_message',
          from: 'coord',
          to: 'child-1',
          direction: 'outgoing',
          summary: 'Check mutex ordering',
          body: 'Please audit lock order',
          collapsed: true,
          timestamp: '2026-12-18T10:55:00Z',
        },
      ],
    });
    const childIdle = makeThread({
      id: 'child-2',
      title: 'Docs Worker',
      parentThreadId: 'coord',
      state: 'idle',
    });
    const archivedChild = makeThread({
      id: 'child-arch',
      title: 'Archived Worker',
      parentThreadId: 'coord',
      state: 'running',
      archived: true,
    });

    const activity = extractSwarmActivity([plain, parent, childRunning, childIdle, archivedChild]);

    expect(activity.coordinators).toHaveLength(1);
    const group = activity.coordinators[0];
    expect(group.thread.info.threadId).toBe('coord');
    expect(group.children.map((c) => c.info.threadId)).toEqual(['child-1', 'child-2']);
    expect(group.subagents).toHaveLength(1);
    expect(group.subagents[0]).toMatchObject({
      id: 'tool:tc1',
      title: '[subagent] Codebase Researcher',
      status: 'in_progress',
      summary: 'Codebase Researcher',
    });
    expect(group.a2aCount).toBe(1);
    expect(group.activeCount).toBe(2);
    expect(activity.activeCount).toBe(2);

    // Feed newest first
    expect(activity.feed.map((f) => f.summary)).toEqual([
      'Found race condition',
      'Check mutex ordering',
    ]);
    expect(countActiveSwarmForThread(parent, [plain, parent, childRunning, childIdle])).toBe(2);
  });

  it('caps the A2A feed cleanly at SWARM_FEED_CAP newest items', () => {
    const blocks: StreamBlock[] = [];
    for (let i = 1; i <= SWARM_FEED_CAP + 25; i++) {
      blocks.push({
        id: `a2a:${i}`,
        kind: 'a2a_message',
        from: 'a',
        to: 'b',
        summary: `msg-${i}`,
        body: `body-${i}`,
        collapsed: true,
      });
    }
    const coord = makeThread({ id: 'c1', blocks });
    const activity = extractSwarmActivity([coord]);
    expect(activity.feed).toHaveLength(SWARM_FEED_CAP);
    expect(activity.feed[0].summary).toBe(`msg-${SWARM_FEED_CAP + 25}`);
    expect(activity.feed[SWARM_FEED_CAP - 1].summary).toBe('msg-26');
  });
});
