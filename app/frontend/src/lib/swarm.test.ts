import { describe, expect, it } from 'vitest';
import {
  buildAgySwarmCommand,
  buildSwarmGraph,
  filterSwarmPosts,
  isSwarmBoardCommand,
  latestPostSnippet,
} from './swarm';
import type { AgySwarmPost, AgySwarmSnapshot } from './types';

function makeSnapshot(overrides: Partial<AgySwarmSnapshot> = {}): AgySwarmSnapshot {
  return {
    threadId: 't-coord',
    sessionId: 'sess-1',
    swarmId: 'sw-1',
    exists: true,
    title: 'Ledger 104',
    live: true,
    workingCount: 1,
    waitingCount: 1,
    stoppedCount: 0,
    killedCount: 0,
    postCount: 0,
    members: [
      {
        name: 'coordinator',
        conversationId: 'c-coord',
        role: 'coordinator',
        state: 'waiting',
        model: 'gemini-pro',
        killed: false,
      },
      {
        name: 'frontend',
        conversationId: 'c-fe',
        role: 'worker',
        state: 'working',
        model: 'gemini-helium',
        killed: false,
      },
      {
        name: 'backend',
        conversationId: 'c-be',
        role: 'worker',
        state: 'waiting',
        model: 'gemini-pro',
        killed: false,
      },
    ],
    posts: [],
    ...overrides,
  };
}

describe('buildAgySwarmCommand', () => {
  it('formats empty, plain, and already-prefixed native /swarm commands', () => {
    expect(buildAgySwarmCommand('')).toBe('/swarm');
    expect(buildAgySwarmCommand('   ')).toBe('/swarm');
    expect(buildAgySwarmCommand('implement board UI')).toBe('/swarm implement board UI');
    expect(buildAgySwarmCommand('/swarm already prefixed')).toBe('/swarm already prefixed');
    expect(buildAgySwarmCommand('/SWARM uppercase prefix')).toBe('/SWARM uppercase prefix');
  });
});

describe('isSwarmBoardCommand', () => {
  it('recognizes board-opening arguments and rejects task goals', () => {
    expect(isSwarmBoardCommand('')).toBe(true);
    expect(isSwarmBoardCommand('  ')).toBe(true);
    expect(isSwarmBoardCommand('board')).toBe(true);
    expect(isSwarmBoardCommand('OPEN')).toBe(true);
    expect(isSwarmBoardCommand('ui')).toBe(true);
    expect(isSwarmBoardCommand('view')).toBe(true);
    expect(isSwarmBoardCommand('fix auth bug')).toBe(false);
    expect(isSwarmBoardCommand('board overview feature')).toBe(false);
  });
});

describe('buildSwarmGraph', () => {
  const posts: AgySwarmPost[] = [
    {
      seq: 1,
      agent: 'coordinator',
      text: 'Briefing everyone',
      kind: 'brief',
      mentions: ['@all', 'coordinator'],
    },
    {
      seq: 2,
      agent: 'frontend',
      text: 'Need schema confirmation',
      mentions: ['backend'],
    },
    {
      seq: 3,
      agent: 'backend',
      text: 'Schema locked',
      mentions: ['frontend', 'coordinator'],
    },
    {
      seq: 4,
      agent: 'ghost-auditor',
      text: 'LGTM',
      mentions: ['coordinator', 'ghost-auditor'],
    },
  ];

  it('aggregates nodes, directed edges, expands @all, and ignores self-mentions', () => {
    const graph = buildSwarmGraph(makeSnapshot({ posts, postCount: posts.length }));
    expect(graph.maxSeq).toBe(4);
    expect(graph.nodes.map((n) => n.name)).toEqual([
      'coordinator',
      'frontend',
      'backend',
      'ghost-auditor',
    ]);

    const byName = Object.fromEntries(graph.nodes.map((n) => [n.name, n]));
    expect(byName.coordinator).toMatchObject({ postCount: 1, mentionCount: 2 });
    expect(byName.frontend).toMatchObject({ postCount: 1, mentionCount: 2 });
    expect(byName.backend).toMatchObject({ postCount: 1, mentionCount: 2 });
    expect(byName['ghost-auditor']).toMatchObject({ postCount: 1, mentionCount: 0 });

    const edgeKey = (e: { from: string; to: string }) => `${e.from}->${e.to}`;
    const edgeMap = Object.fromEntries(graph.edges.map((e) => [edgeKey(e), e]));
    expect(edgeMap['coordinator->frontend']).toEqual({
      from: 'coordinator',
      to: 'frontend',
      count: 1,
      lastSeq: 1,
    });
    expect(edgeMap['coordinator->backend']).toEqual({
      from: 'coordinator',
      to: 'backend',
      count: 1,
      lastSeq: 1,
    });
    expect(edgeMap['coordinator->coordinator']).toBeUndefined();
    expect(edgeMap['ghost-auditor->ghost-auditor']).toBeUndefined();
    expect(edgeMap['frontend->backend']).toEqual({
      from: 'frontend',
      to: 'backend',
      count: 1,
      lastSeq: 2,
    });
    expect(edgeMap['backend->frontend']).toEqual({
      from: 'backend',
      to: 'frontend',
      count: 1,
      lastSeq: 3,
    });
  });

  it('filters graph aggregation cleanly by maxSeq for replay', () => {
    const graph = buildSwarmGraph(makeSnapshot({ posts, postCount: posts.length }), 2);
    expect(graph.maxSeq).toBe(4);
    const byName = Object.fromEntries(graph.nodes.map((n) => [n.name, n]));
    expect(byName.coordinator.postCount).toBe(1);
    expect(byName.frontend.postCount).toBe(1);
    expect(byName.backend.postCount).toBe(0);
    expect(byName['ghost-auditor']).toBeUndefined();
    expect(graph.edges).toHaveLength(3);
  });
});

describe('filterSwarmPosts', () => {
  const posts: AgySwarmPost[] = [
    {
      seq: 1,
      agent: 'coordinator',
      text: 'Kickoff plan',
      kind: 'brief',
      channel: 'general',
      mentions: ['frontend'],
    },
    {
      seq: 2,
      agent: 'frontend',
      text: 'CSS vars verified',
      channel: 'ui',
      mentions: ['coordinator'],
    },
    {
      seq: 3,
      agent: 'backend',
      text: 'Watcher wired',
      channel: 'general',
      mentions: [],
    },
  ];

  it('filters by query (text, agent, #seq, kind), member (author or mention), and channel', () => {
    expect(filterSwarmPosts(posts, { query: 'brief' }).map((p) => p.seq)).toEqual([1]);
    expect(filterSwarmPosts(posts, { query: '#2' }).map((p) => p.seq)).toEqual([2]);
    expect(filterSwarmPosts(posts, { query: 'backend' }).map((p) => p.seq)).toEqual([3]);
    expect(filterSwarmPosts(posts, { query: 'CSS' }).map((p) => p.seq)).toEqual([2]);
    expect(filterSwarmPosts(posts, { member: 'frontend' }).map((p) => p.seq)).toEqual([1, 2]);
    expect(filterSwarmPosts(posts, { channel: 'general' }).map((p) => p.seq)).toEqual([1, 3]);
    expect(
      filterSwarmPosts(posts, { channel: 'general', member: 'frontend' }).map((p) => p.seq),
    ).toEqual([1]);
  });
});

describe('latestPostSnippet', () => {
  it('returns null when empty and trims/caps latest post to <= 96 chars', () => {
    expect(latestPostSnippet(makeSnapshot({ posts: [] }))).toBeNull();

    const longText = 'line one\n   line two   ' + 'x'.repeat(120);
    const res = latestPostSnippet(
      makeSnapshot({
        posts: [
          { seq: 5, agent: 'backend', text: 'older' },
          { seq: 9, agent: 'frontend', text: longText },
          { seq: 7, agent: 'coordinator', text: 'middle' },
        ],
      }),
    );
    expect(res).not.toBeNull();
    expect(res!.seq).toBe(9);
    expect(res!.agent).toBe('frontend');
    expect(res!.snippet.includes('\n')).toBe(false);
    expect(res!.snippet.length).toBe(96);
    expect(res!.snippet.endsWith('…')).toBe(true);
  });
});
