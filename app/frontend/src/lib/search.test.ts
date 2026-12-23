import { describe, expect, it } from 'vitest';
import {
  countMatchesInText,
  searchStreamBlocks,
  splitHighlightSegments,
  stepMatchIndex,
} from './search';
import { groupToolBlocks, type StreamBlock } from './stream';

describe('splitHighlightSegments', () => {
  it('returns unhighlighted text when query is empty or absent', () => {
    expect(splitHighlightSegments('hello world', '')).toEqual([
      { text: 'hello world', match: false, matchIndex: -1, active: false },
    ]);
    expect(splitHighlightSegments('hello world', '   ')).toEqual([
      { text: 'hello world', match: false, matchIndex: -1, active: false },
    ]);
    expect(splitHighlightSegments('', 'hello')).toEqual([]);
  });

  it('splits case-insensitive plain-text matches with continuous match indices and active flag', () => {
    const spans = splitHighlightSegments('Foo bar FOO baz foo', 'foo', 10, 11);
    expect(spans).toEqual([
      { text: 'Foo', match: true, matchIndex: 10, active: false },
      { text: ' bar ', match: false, matchIndex: -1, active: false },
      { text: 'FOO', match: true, matchIndex: 11, active: true },
      { text: ' baz ', match: false, matchIndex: -1, active: false },
      { text: 'foo', match: true, matchIndex: 12, active: false },
    ]);
  });

  it('preserves HTML/script characters as literal plain text spans', () => {
    const spans = splitHighlightSegments('<img onerror=x> <IMG>', 'img', 0, 0);
    expect(spans).toEqual([
      { text: '<', match: false, matchIndex: -1, active: false },
      { text: 'img', match: true, matchIndex: 0, active: true },
      { text: ' onerror=x> <', match: false, matchIndex: -1, active: false },
      { text: 'IMG', match: true, matchIndex: 1, active: false },
      { text: '>', match: false, matchIndex: -1, active: false },
    ]);
  });
});

describe('searchStreamBlocks', () => {
  const blocks: StreamBlock[] = [
    { id: 'user:1', kind: 'user', text: 'Check OAuth token' },
    {
      id: 'thought:2',
      kind: 'thought',
      text: 'Inspecting oauth middleware',
      collapsed: true,
    },
    {
      id: 'assistant:3',
      kind: 'assistant',
      text: 'Updated oauth handler:\n```go\nfunc VerifyOAuth() {}\n```',
    },
    {
      id: 'tool:tc1',
      kind: 'tool_call',
      toolCallId: 'tc1',
      title: 'Run oauth tests',
      toolKind: 'execute',
      status: 'completed',
      content: [{ type: 'text', text: 'PASS TestOAuth' }],
      locations: [],
      collapsed: true,
    },
    {
      id: 'diff:tc1:0',
      kind: 'diff',
      toolCallId: 'tc1',
      path: 'auth/oauth.go',
      oldText: 'old oauth\n',
      newText: 'new oauth\n',
      collapsed: true,
    },
    {
      id: 'a2a:4',
      kind: 'a2a_message',
      from: 'worker-1',
      summary: 'oauth done',
      body: 'verified oauth flow',
      collapsed: true,
    },
    {
      id: 'sys:5',
      kind: 'system',
      message: 'session resumed: oauth-1',
      level: 'info',
    },
  ];

  it('counts matches across user, assistant prose+code, collapsible blocks, and system blocks', () => {
    const result = searchStreamBlocks(blocks, 'oauth');
    expect(result.query).toBe('oauth');
    // user(1) + thought(1) + assistant prose(1) + assistant code(1) + tool title(1) + tool output(1)
    // + diff path(1) + diff del line(1) + diff add line(1) + a2a summary(1) + a2a body(1) + sys(1) = 12
    expect(result.matches).toHaveLength(12);
    expect(result.blockOffsets).toEqual({
      'user:1': 0,
      'thought:2': 1,
      'assistant:3': 2,
      'tool:tc1': 4,
      'diff:tc1:0': 6,
      'a2a:4': 9,
      'sys:5': 11,
    });
    expect(result.blockMatchCounts).toEqual({
      'user:1': 1,
      'thought:2': 1,
      'assistant:3': 2,
      'tool:tc1': 2,
      'diff:tc1:0': 3,
      'a2a:4': 2,
      'sys:5': 1,
    });
    expect(result.matches[1].collapsible).toBe(true);
    expect(result.matches[2].collapsible).toBe(false);
  });

  it('returns empty results on blank query and wraps navigation cleanly', () => {
    expect(searchStreamBlocks(blocks, '   ').matches).toEqual([]);
    expect(countMatchesInText('aaa', 'aa')).toBe(1);
    expect(stepMatchIndex(-1, 0, 1)).toBe(-1);
    expect(stepMatchIndex(-1, 3, 1)).toBe(0);
    expect(stepMatchIndex(-1, 3, -1)).toBe(2);
    expect(stepMatchIndex(2, 3, 1)).toBe(0);
    expect(stepMatchIndex(0, 3, -1)).toBe(2);
  });

  it('searches inside condensed tool_group blocks and tags parentGroupId', () => {
    const grouped = groupToolBlocks([
      {
        id: 'tool:1',
        kind: 'tool_call',
        toolCallId: '1',
        title: 'read oauth config',
        toolKind: 'read',
        status: 'completed',
        content: [],
        locations: [],
        collapsed: true,
      },
      {
        id: 'tool:2',
        kind: 'tool_call',
        toolCallId: '2',
        title: 'verify token',
        toolKind: 'execute',
        status: 'failed',
        content: [{ type: 'text', text: 'oauth error' }],
        locations: [],
        collapsed: true,
      },
    ]);

    const result = searchStreamBlocks(grouped, 'oauth');
    expect(result.matches).toHaveLength(2);
    expect(result.matches[0]).toMatchObject({
      blockId: 'tool:1',
      parentGroupId: 'tool_group:tool:1',
      collapsible: true,
    });
    expect(result.matches[1]).toMatchObject({
      blockId: 'tool:2',
      parentGroupId: 'tool_group:tool:1',
      collapsible: true,
    });
    expect(result.blockOffsets['tool_group:tool:1']).toBe(0);
    expect(result.blockMatchCounts['tool_group:tool:1']).toBe(2);
    expect(result.blockOffsets['tool:1']).toBe(0);
    expect(result.blockOffsets['tool:2']).toBe(1);
  });
});
