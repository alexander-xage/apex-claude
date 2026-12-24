import { describe, expect, it } from 'vitest';
import {
  appendA2AMessage,
  appendLocalSystemMessage,
  applySessionEvent,
  computeLineDiff,
  createInitialSessionState,
  expandBlock,
  groupToolBlocks,
  hydrateSnapshot,
  isCollapsibleBlock,
  moveBlockFocus,
  nextDisplayBlockFocus,
  prependHistoryPage,
  setAllCollapsible,
  summarizeA2ABody,
  toggleBlock,
  toolStatusLabel,
  type A2AMessageBlock,
  type DiffBlock,
  type SessionState,
  type ThoughtBlock,
  type ToolCallBlock,
} from './stream';
import type { SessionEvent, SessionSnapshot } from './types';

function ev(partial: Partial<SessionEvent> & Pick<SessionEvent, 'seq' | 'kind'>): SessionEvent {
  return {
    threadId: 't1',
    timestamp: `2026-12-08T20:00:0${partial.seq % 10}Z`,
    ...partial,
  };
}

describe('stream reducer', () => {
  it('coalesces consecutive agent_chunk and thought_chunk events', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(state, ev({ seq: 1, kind: 'user_message', text: 'fix bug' }));
    state = applySessionEvent(state, ev({ seq: 2, kind: 'thought_chunk', text: 'checking ' }));
    state = applySessionEvent(state, ev({ seq: 3, kind: 'thought_chunk', text: 'files' }));
    state = applySessionEvent(state, ev({ seq: 4, kind: 'agent_chunk', text: 'Hello ' }));
    state = applySessionEvent(state, ev({ seq: 5, kind: 'agent_chunk', text: 'world!' }));

    expect(state.blocks).toHaveLength(3);
    expect(state.blocks[0]).toMatchObject({ kind: 'user', text: 'fix bug' });
    expect(state.blocks[1]).toMatchObject({
      kind: 'thought',
      text: 'checking files',
      collapsed: true,
    });
    expect(state.blocks[2]).toMatchObject({ kind: 'assistant', text: 'Hello world!' });
  });

  it('creates and updates tool_call in-place, creates on unknown tool_update, and extracts diffs', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(
      state,
      ev({
        seq: 1,
        kind: 'tool_call',
        toolCallId: 'tc-1',
        title: 'Edit main.go',
        toolKind: 'edit',
        status: 'pending',
        rawInput: { path: 'main.go' },
        locations: [{ path: 'main.go', line: 10 }],
      }),
    );

    // Expand tool block before update to verify collapsed state is preserved across updates.
    state = toggleBlock(state, 'tool:tc-1');
    expect((state.blocks[0] as ToolCallBlock).collapsed).toBe(false);

    state = applySessionEvent(
      state,
      ev({
        seq: 2,
        kind: 'tool_update',
        toolCallId: 'tc-1',
        status: 'completed',
        content: [
          { type: 'text', text: 'updated main.go' },
          { type: 'diff', path: 'main.go', oldText: 'a\nb\n', newText: 'a\nc\nd\n' },
        ],
      }),
    );

    expect(state.blocks).toHaveLength(2);
    const tool = state.blocks[0] as ToolCallBlock;
    expect(tool.status).toBe('completed');
    expect(tool.collapsed).toBe(false);
    expect(tool.toolKind).toBe('edit');
    expect(toolStatusLabel(tool.status)).toBe('ok');

    const diff = state.blocks[1] as DiffBlock;
    expect(diff.kind).toBe('diff');
    expect(diff.toolCallId).toBe('tc-1');
    expect(diff.path).toBe('main.go');
    expect(diff.collapsed).toBe(true);

    // Unknown toolCallId on tool_update creates a new block.
    state = applySessionEvent(
      state,
      ev({
        seq: 3,
        kind: 'tool_update',
        toolCallId: 'tc-unknown',
        title: 'Run tests',
        toolKind: 'execute',
        status: 'in_progress',
      }),
    );

    expect(state.blocks).toHaveLength(3);
    expect(state.blocks[2]).toMatchObject({
      kind: 'tool_call',
      toolCallId: 'tc-unknown',
      title: 'Run tests',
      status: 'in_progress',
      collapsed: true,
    });
  });

  it('maps wire ToolCallStatus values to UI display labels', () => {
    expect(toolStatusLabel('pending')).toBe('pending');
    expect(toolStatusLabel('in_progress')).toBe('running');
    expect(toolStatusLabel('completed')).toBe('ok');
    expect(toolStatusLabel('failed')).toBe('err');
  });

  it('hydrates snapshot with merged tool_call keeping original seq and applies live tool_update', () => {
    const snapshot: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Thread 1',
      sessionId: 'sess-1',
      state: 'running',
      harness: 'agy',
      model: 'gemini-pro',
      branch: 'feat/apexcode',
      cwd: '/repo',
      permissionMode: 'ask',
      error: '',
      lastSeq: 5,
      truncated: false,
      pendingPermissions: [],
      events: [
        ev({ seq: 1, sessionId: 'sess-1', kind: 'user_message', text: 'edit file' }),
        // Merged tool_call in Go ring kept its original seq=2 even though update seq=3 merged into it.
        ev({
          seq: 2,
          sessionId: 'sess-1',
          kind: 'tool_call',
          toolCallId: 'tc-merged',
          title: 'Write file',
          toolKind: 'edit',
          status: 'in_progress',
        }),
        ev({ seq: 5, sessionId: 'sess-1', kind: 'agent_chunk', text: 'Working...' }),
      ],
    };

    const buffered: SessionEvent[] = [
      // Duplicate seq <= lastSeq must be dropped.
      ev({ seq: 5, sessionId: 'sess-1', kind: 'agent_chunk', text: 'Working...' }),
      // Live tool_update seq=6 for the merged tool_call that kept seq=2 must still apply!
      ev({
        seq: 6,
        sessionId: 'sess-1',
        kind: 'tool_update',
        toolCallId: 'tc-merged',
        status: 'completed',
        content: [{ type: 'diff', path: 'foo.ts', oldText: 'old', newText: 'new' }],
      }),
    ];

    const hydrated = hydrateSnapshot(snapshot, buffered);

    expect(hydrated.lastSeq).toBe(6);
    expect(hydrated.blocks.map((b) => b.kind)).toEqual(['user', 'tool_call', 'diff', 'assistant']);
    const tool = hydrated.blocks[1] as ToolCallBlock;
    expect(tool.toolCallId).toBe('tc-merged');
    expect(tool.status).toBe('completed');
    const diff = hydrated.blocks[2] as DiffBlock;
    expect(diff.path).toBe('foo.ts');
    expect(diff.newText).toBe('new');
    // Buffered duplicate seq=5 did not double-append.
    expect(hydrated.blocks[3]).toMatchObject({ kind: 'assistant', text: 'Working...' });
  });

  it('produces identical blocks for live reduction vs snapshot hydration', () => {
    const liveEvents: SessionEvent[] = [
      ev({
        seq: 1,
        sessionId: 's1',
        kind: 'state',
        state: 'idle',
        harness: 'agy',
        cwd: '/repo',
      }),
      ev({ seq: 2, sessionId: 's1', kind: 'user_message', text: 'hi' }),
      ev({ seq: 3, sessionId: 's1', kind: 'thought_chunk', text: 'thinking' }),
      ev({
        seq: 4,
        sessionId: 's1',
        kind: 'tool_call',
        toolCallId: 't1',
        title: 'Read README',
        toolKind: 'read',
        status: 'in_progress',
      }),
      ev({
        seq: 5,
        sessionId: 's1',
        kind: 'tool_update',
        toolCallId: 't1',
        status: 'completed',
        content: [{ type: 'text', text: '# apex' }],
      }),
      ev({ seq: 6, sessionId: 's1', kind: 'agent_chunk', text: 'Done.' }),
    ];

    let liveState = createInitialSessionState();
    for (const item of liveEvents) {
      liveState = applySessionEvent(liveState, item);
    }

    const foldedSnapshot: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Thread 1',
      sessionId: 's1',
      state: 'idle',
      harness: 'agy',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: '',
      error: '',
      lastSeq: 6,
      truncated: false,
      pendingPermissions: [],
      events: [
        ev({ seq: 2, sessionId: 's1', kind: 'user_message', text: 'hi' }),
        ev({ seq: 3, sessionId: 's1', kind: 'thought_chunk', text: 'thinking' }),
        ev({
          seq: 4,
          sessionId: 's1',
          kind: 'tool_call',
          toolCallId: 't1',
          title: 'Read README',
          toolKind: 'read',
          status: 'completed',
          content: [{ type: 'text', text: '# apex' }],
          timestamp: liveEvents[4].timestamp,
        }),
        ev({ seq: 6, sessionId: 's1', kind: 'agent_chunk', text: 'Done.' }),
      ],
    };

    const hydratedState = hydrateSnapshot(foldedSnapshot);
    expect(hydratedState.blocks).toEqual(liveState.blocks);
  });

  it('resets stream only on clear and preserves scrollback across resume state:starting and sessionId fallback', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(
      state,
      ev({
        seq: 1,
        sessionId: 's1',
        kind: 'state',
        state: 'idle',
        harness: 'agy',
        model: 'pro',
        branch: 'main',
        cwd: '/repo',
        permissionMode: 'ask',
      }),
    );
    state = applySessionEvent(state, ev({ seq: 2, sessionId: 's1', kind: 'user_message', text: 'a' }));
    expect(state.blocks).toHaveLength(1);

    // Explicit clear (from ClearEvents or RestartThread) resets blocks while preserving seq monotonicity.
    state = applySessionEvent(state, ev({ seq: 3, sessionId: 's1', kind: 'clear' }));
    expect(state.blocks).toHaveLength(0);
    expect(state.lastSeq).toBe(3);

    state = applySessionEvent(state, ev({ seq: 4, sessionId: 's1', kind: 'user_message', text: 'b' }));
    // stopped clears sessionId, model, permissionMode (omitted => "") while keeping scrollback.
    state = applySessionEvent(
      state,
      ev({
        seq: 5,
        kind: 'state',
        state: 'stopped',
        harness: 'agy',
        cwd: '/repo',
      }),
    );
    expect(state.sessionId).toBe('');
    expect(state.model).toBe('');
    expect(state.permissionMode).toBe('');
    expect(state.harness).toBe('agy');
    expect(state.blocks).toHaveLength(1);

    // ResumeThread transitions stopped/error -> starting WITHOUT EvClear: clears error and preserves scrollback.
    state = applySessionEvent(
      state,
      ev({
        seq: 6,
        kind: 'state',
        state: 'error',
        harness: 'agy',
        cwd: '/repo',
        error: 'crashed',
      }),
    );
    expect(state.error).toBe('crashed');
    state = applySessionEvent(
      state,
      ev({
        seq: 7,
        kind: 'state',
        state: 'starting',
        harness: 'agy',
        cwd: '/repo',
      }),
    );
    expect(state.blocks).toHaveLength(1);
    expect(state.error).toBe('');

    // Fallback to session/new assigns a new sessionId while preserving prior scrollback blocks.
    state = applySessionEvent(state, ev({ seq: 8, sessionId: 's2', kind: 'user_message', text: 'x' }));
    expect(state.blocks).toHaveLength(2);
    state = applySessionEvent(state, ev({ seq: 9, sessionId: 's3', kind: 'user_message', text: 'y' }));
    expect(state.sessionId).toBe('s3');
    expect(state.blocks).toHaveLength(3);
    expect(state.blocks[0]).toMatchObject({ kind: 'user', text: 'b' });
    expect(state.blocks[2]).toMatchObject({ kind: 'user', text: 'y' });

    // expandBlock opens a collapsed block without collapsing an already expanded block.
    state = applySessionEvent(state, ev({ seq: 10, sessionId: 's3', kind: 'thought_chunk', text: 'hmm' }));
    const thoughtId = state.blocks[3].id;
    expect((state.blocks[3] as ThoughtBlock).collapsed).toBe(true);
    state = expandBlock(state, thoughtId);
    expect((state.blocks[3] as ThoughtBlock).collapsed).toBe(false);
    const unchanged = expandBlock(state, thoughtId);
    expect(unchanged).toBe(state);
  });

  it('tracks FIFO pendingPermissions queue and removes resolved requests', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(
      state,
      ev({
        seq: 1,
        kind: 'permission_request',
        requestId: 'p1',
        toolCallId: 't1',
        title: 'Run go test',
        toolKind: 'execute',
        options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }],
      }),
    );
    state = applySessionEvent(
      state,
      ev({
        seq: 2,
        kind: 'permission_request',
        requestId: 'p2',
        toolCallId: 't2',
        title: 'Write file',
        toolKind: 'edit',
        options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }],
      }),
    );

    expect(state.pendingPermissions.map((p) => p.requestId)).toEqual(['p1', 'p2']);

    state = applySessionEvent(
      state,
      ev({ seq: 3, kind: 'permission_resolved', requestId: 'p1', optionId: 'allow', outcome: 'selected' }),
    );
    expect(state.pendingPermissions.map((p) => p.requestId)).toEqual(['p2']);
  });

  it('treats turn_complete cancelled as info, not error', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(state, ev({ seq: 1, kind: 'turn_complete', stopReason: 'cancelled' }));
    expect(state.blocks).toHaveLength(1);
    expect(state.blocks[0]).toMatchObject({
      kind: 'system',
      message: 'turn cancelled',
      level: 'info',
    });
  });

  it('supports collapsible block toggling, focus movement, and reducer-only a2a_message', () => {
    let state: SessionState = createInitialSessionState();
    state = applySessionEvent(state, ev({ seq: 1, kind: 'thought_chunk', text: 'reasoning' }));
    state = appendA2AMessage(state, {
      id: 'a2a:1',
      from: 'backend',
      to: 'frontend',
      body: 'API schema updated\nwith new field',
    });
    state = appendLocalSystemMessage(state, 'help text');

    const collapsible = state.blocks.filter(isCollapsibleBlock);
    expect(collapsible).toHaveLength(2);
    expect(collapsible.every((b) => b.collapsed)).toBe(true);

    state = moveBlockFocus(state, 1);
    expect(state.focusedBlockId).toBe(collapsible[0].id);
    state = moveBlockFocus(state, 1);
    expect(state.focusedBlockId).toBe('a2a:1');
    state = moveBlockFocus(state, -1);
    expect(state.focusedBlockId).toBe(collapsible[0].id);

    state = toggleBlock(state, collapsible[0].id);
    expect((state.blocks[0] as ThoughtBlock).collapsed).toBe(false);

    state = setAllCollapsible(state, false);
    expect(state.blocks.filter(isCollapsibleBlock).every((b) => !b.collapsed)).toBe(true);

    state = setAllCollapsible(state, true);
    expect(state.blocks.filter(isCollapsibleBlock).every((b) => b.collapsed)).toBe(true);
  });

  it('reduces live and hydrated a2a_message events identically with rune-accurate summary fallback', () => {
    const incomingEv = ev({
      seq: 1,
      sessionId: 'sess-1',
      kind: 'a2a_message',
      a2aDirection: 'incoming',
      a2aFrom: 'Backend',
      a2aFromThreadId: 't2',
      a2aTo: 'Frontend',
      a2aToThreadId: 't1',
      a2aBody: '\n\n   API schema updated\nDetails on line 2',
    });
    const outgoingEv = ev({
      seq: 2,
      sessionId: 'sess-1',
      kind: 'a2a_message',
      a2aDirection: 'outgoing',
      a2aFrom: 'Frontend',
      a2aFromThreadId: 't1',
      a2aTo: 'Backend',
      a2aToThreadId: 't2',
      a2aSummary: 'Acked schema update',
      a2aBody: 'Thanks, updating types now.',
    });

    // Live path
    let live = createInitialSessionState();
    live = applySessionEvent(live, incomingEv);
    live = applySessionEvent(live, outgoingEv);

    expect(live.blocks).toHaveLength(2);
    const inBlock = live.blocks[0] as A2AMessageBlock;
    expect(inBlock).toMatchObject({
      id: 'a2a:1',
      kind: 'a2a_message',
      direction: 'incoming',
      from: 'Backend',
      fromThreadId: 't2',
      to: 'Frontend',
      toThreadId: 't1',
      summary: 'API schema updated',
      body: '\n\n   API schema updated\nDetails on line 2',
      collapsed: true,
    });
    const outBlock = live.blocks[1] as A2AMessageBlock;
    expect(outBlock).toMatchObject({
      id: 'a2a:2',
      kind: 'a2a_message',
      direction: 'outgoing',
      from: 'Frontend',
      to: 'Backend',
      summary: 'Acked schema update',
      body: 'Thanks, updating types now.',
      collapsed: true,
    });

    // Snapshot hydration + buffered live tail (with overlapping duplicate seq=1 dropped)
    const snap: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Frontend',
      sessionId: 'sess-1',
      state: 'idle',
      harness: 'agy',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: 'ask',
      error: '',
      lastSeq: 1,
      truncated: false,
      pendingPermissions: [],
      events: [incomingEv],
    };
    const hydrated = hydrateSnapshot(snap, [incomingEv, outgoingEv]);
    expect(hydrated.lastSeq).toBe(2);
    expect(hydrated.blocks).toEqual(live.blocks);
  });

  it('truncates summarizeA2ABody by Unicode runes (<=72 runes) matching Go fallback', () => {
    expect(summarizeA2ABody('')).toBe('message');
    expect(summarizeA2ABody('  \n\t\n  ')).toBe('message');
    expect(summarizeA2ABody('\n\r\n  first line  \nsecond line')).toBe('first line');

    // 72 emoji (each is 2 UTF-16 code units = 144 JS length, but 72 Unicode runes -> must NOT truncate)
    const exactly72Runes = '🚀'.repeat(72);
    expect(exactly72Runes.length).toBe(144);
    expect(summarizeA2ABody(exactly72Runes)).toBe(exactly72Runes);

    // 73 emoji -> truncates cleanly to 71 emoji + ellipsis (72 runes, zero broken surrogate pairs)
    const over72Runes = '🚀'.repeat(73);
    const summarized = summarizeA2ABody(over72Runes);
    expect(Array.from(summarized)).toHaveLength(72);
    expect(summarized).toBe(`${'🚀'.repeat(71)}…`);
  });
});

describe('computeLineDiff', () => {
  it('computes context, added, and deleted lines accurately', () => {
    const diff = computeLineDiff('a\nb\nc\n', 'a\nx\ny\nc\n');
    expect(diff.added).toBe(2);
    expect(diff.removed).toBe(1);
    expect(diff.lines).toEqual([
      { kind: 'context', text: 'a' },
      { kind: 'del', text: 'b' },
      { kind: 'add', text: 'x' },
      { kind: 'add', text: 'y' },
      { kind: 'context', text: 'c' },
    ]);
  });

  it('handles pure additions and empty inputs', () => {
    expect(computeLineDiff('', '')).toEqual({ added: 0, removed: 0, lines: [] });
    const diff = computeLineDiff('', 'line1\nline2');
    expect(diff.added).toBe(2);
    expect(diff.removed).toBe(0);
  });
});

describe('CP7 stream caps and crash recovery state', () => {
  it('enforces block-count and char-count caps, latches truncated only on eviction, and matches snapshot replay', () => {
    const events: SessionEvent[] = [];
    for (let i = 1; i <= 12; i++) {
      events.push(ev({ seq: i, kind: 'user_message', text: `message-${i}` }));
    }

    // Live stream with maxBlocks = 5
    let live = createInitialSessionState();
    for (const e of events.slice(0, 5)) {
      live = applySessionEvent(live, e, { maxBlocks: 5 });
    }
    expect(live.blocks).toHaveLength(5);
    expect(live.truncated).toBe(false);

    // Focus block 1 so we verify evicted focusedBlockId clears cleanly.
    live = { ...live, focusedBlockId: live.blocks[0].id };
    for (const e of events.slice(5)) {
      live = applySessionEvent(live, e, { maxBlocks: 5 });
    }
    expect(live.blocks).toHaveLength(5);
    expect(live.truncated).toBe(true);
    expect(live.focusedBlockId).toBeNull();
    expect(live.blocks.map((b) => b.id)).toEqual([
      'user:8',
      'user:9',
      'user:10',
      'user:11',
      'user:12',
    ]);

    // Snapshot taken after seq 8 (capped suffix [4..8]) + live tail [9..12] reproduces identical blocks.
    const snap: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Thread 1',
      sessionId: 'sess-1',
      state: 'idle',
      harness: 'agy',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: 'ask',
      error: '',
      lastSeq: 8,
      truncated: true,
      pendingPermissions: [],
      events: events.slice(3, 8),
    };
    const replayed = hydrateSnapshot(snap, events.slice(8), { maxBlocks: 5 });
    expect(replayed.truncated).toBe(true);
    expect(replayed.blocks).toEqual(live.blocks);

    // Char-cap eviction + single oversized block clamping
    let charBounded = createInitialSessionState();
    charBounded = applySessionEvent(
      charBounded,
      ev({ seq: 1, kind: 'user_message', text: 'a'.repeat(40) }),
      { maxChars: 60 },
    );
    expect(charBounded.truncated).toBe(false);
    charBounded = applySessionEvent(
      charBounded,
      ev({ seq: 2, kind: 'user_message', text: 'b'.repeat(40) }),
      { maxChars: 60 },
    );
    expect(charBounded.truncated).toBe(true);
    expect(charBounded.blocks).toHaveLength(1);
    expect(charBounded.blocks[0].id).toBe('user:2');

    // Single block > maxChars clamps its tail cleanly.
    charBounded = applySessionEvent(
      charBounded,
      ev({ seq: 3, kind: 'agent_chunk', text: 'x'.repeat(100) + 'TAIL' }),
      { maxChars: 20 },
    );
    expect(charBounded.blocks).toHaveLength(1);
    expect(charBounded.blocks[0].kind === 'assistant' && charBounded.blocks[0].text.length).toBe(20);
    expect(charBounded.blocks[0].kind === 'assistant' && charBounded.blocks[0].text.endsWith('TAIL')).toBe(
      true,
    );
  });

  it('tracks crash recovery transitions and clears omitted recovery fields on healthy state', () => {
    let state = createInitialSessionState();

    // 1. Backoff wait: error + recovering + crashCount 1
    state = applySessionEvent(
      state,
      ev({
        seq: 1,
        kind: 'state',
        state: 'error',
        error: 'process exited',
        recovering: true,
        crashCount: 1,
      }),
    );
    expect(state.runState).toBe('error');
    expect(state.recovering).toBe(true);
    expect(state.crashCount).toBe(1);

    // 2. Active reconnect handshake: starting + recovering + crashCount 1
    state = applySessionEvent(
      state,
      ev({
        seq: 2,
        kind: 'state',
        state: 'starting',
        recovering: true,
        crashCount: 1,
      }),
    );
    expect(state.runState).toBe('starting');
    expect(state.recovering).toBe(true);
    expect(state.crashCount).toBe(1);

    // 3. Recovery succeeded: backend omits recovering & crashCount (omitempty) -> reset to false/0.
    state = applySessionEvent(
      state,
      ev({
        seq: 3,
        kind: 'state',
        state: 'idle',
        sessionId: 'sess-2',
      }),
    );
    expect(state.runState).toBe('idle');
    expect(state.recovering).toBe(false);
    expect(state.crashCount).toBe(0);

    // 4. Exhausted recovery from snapshot: error + recovering=false + crashCount=3
    const snap: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'T1',
      sessionId: '',
      state: 'error',
      harness: 'agy',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: 'ask',
      error: 'crashed 3 times',
      recovering: false,
      crashCount: 3,
      lastSeq: 10,
      truncated: false,
      pendingPermissions: [],
      events: [],
    };
    const hydrated = hydrateSnapshot(snap);
    expect(hydrated.runState).toBe('error');
    expect(hydrated.recovering).toBe(false);
    expect(hydrated.crashCount).toBe(3);
  });

  it('tracks ultracode boolean on initial state, state events, and snapshots', () => {
    let state = createInitialSessionState();
    expect(state.ultracode).toBe(false);

    state = applySessionEvent(
      state,
      ev({ seq: 1, kind: 'state', state: 'idle', harness: 'claude', ultracode: true }),
    );
    expect(state.ultracode).toBe(true);

    state = applySessionEvent(
      state,
      ev({ seq: 2, kind: 'state', state: 'idle', harness: 'claude', ultracode: false }),
    );
    expect(state.ultracode).toBe(false);

    const snap: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Claude',
      sessionId: 's1',
      state: 'idle',
      harness: 'claude',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: 'ask',
      error: '',
      ultracode: true,
      lastSeq: 3,
      truncated: false,
      pendingPermissions: [],
      events: [],
    };
    expect(hydrateSnapshot(snap).ultracode).toBe(true);
  });
});

describe('groupToolBlocks and nextDisplayBlockFocus', () => {
  function makeTool(
    id: string,
    status: ToolCallBlock['status'],
    title: string,
  ): ToolCallBlock {
    return {
      id: `tool:${id}`,
      kind: 'tool_call',
      toolCallId: id,
      title,
      toolKind: 'read',
      status,
      content: [],
      locations: [],
      collapsed: true,
    };
  }

  function makeThought(id: string, text: string): ThoughtBlock {
    return { id: `thought:${id}`, kind: 'thought', text, collapsed: true };
  }

  function makeDiff(id: string, toolCallId: string, path: string): DiffBlock {
    return {
      id: `diff:${id}`,
      kind: 'diff',
      toolCallId,
      path,
      oldText: 'a',
      newText: 'b',
      collapsed: true,
    };
  }

  it('condenses multi-tool runs with interleaved thoughts and owned diffs while keeping leading/trailing thoughts outside', () => {
    const blocks = [
      { id: 'user:1', kind: 'user' as const, text: 'hello' },
      makeThought('1', 'leading'),
      makeTool('tc1', 'completed', 'read a.ts'),
      makeThought('2', 'between tools'),
      makeTool('tc2', 'failed', 'read missing.ts'),
      makeTool('tc3', 'in_progress', 'edit b.ts'),
      makeDiff('d1', 'tc3', 'b.ts'),
      makeThought('3', 'trailing'),
      { id: 'assistant:9', kind: 'assistant' as const, text: 'done' },
    ];

    const display = groupToolBlocks(blocks);
    expect(display.map((b) => b.kind)).toEqual([
      'user',
      'thought',
      'tool_group',
      'thought',
      'assistant',
    ]);

    const group = display[2];
    expect(group.kind).toBe('tool_group');
    if (group.kind !== 'tool_group') return;

    expect(group.id).toBe('tool_group:tool:tc1');
    expect(group.collapsed).toBe(true);
    expect(group.counts).toEqual({
      total: 3,
      ok: 1,
      err: 1,
      running: 1,
      pending: 0,
      thoughts: 1,
      diffs: 1,
    });
    expect(group.previewTitle).toBe('edit b.ts');
    expect(group.blocks.map((b) => b.id)).toEqual([
      'tool:tc1',
      'thought:2',
      'tool:tc2',
      'tool:tc3',
      'diff:d1',
    ]);
  });

  it('leaves isolated single tool calls ungrouped and honors collapse overrides', () => {
    const single = groupToolBlocks([
      makeTool('tc1', 'completed', 'single read'),
      { id: 'assistant:2', kind: 'assistant', text: 'ok' },
    ]);
    expect(single.map((b) => b.kind)).toEqual(['tool_call', 'assistant']);

    const pair = [
      makeTool('tc1', 'completed', 'read 1'),
      makeTool('tc2', 'pending', 'read 2'),
    ];
    const expanded = groupToolBlocks(pair, { 'tool_group:tool:tc1': false }, true);
    expect(expanded[0].kind).toBe('tool_group');
    if (expanded[0].kind === 'tool_group') {
      expect(expanded[0].collapsed).toBe(false);
      expect(expanded[0].previewTitle).toBe('read 2');
    }
  });

  it('navigates focus across collapsed groups and into expanded groups', () => {
    const blocks = [
      makeThought('1', 'lead'),
      makeTool('tc1', 'completed', 'read 1'),
      makeTool('tc2', 'completed', 'read 2'),
      makeThought('2', 'tail'),
    ];

    const collapsedDisplay = groupToolBlocks(blocks);
    expect(nextDisplayBlockFocus(collapsedDisplay, null, 1)).toBe('thought:1');
    expect(nextDisplayBlockFocus(collapsedDisplay, 'thought:1', 1)).toBe('tool_group:tool:tc1');
    expect(nextDisplayBlockFocus(collapsedDisplay, 'tool_group:tool:tc1', 1)).toBe('thought:2');

    const expandedDisplay = groupToolBlocks(blocks, { 'tool_group:tool:tc1': false });
    expect(nextDisplayBlockFocus(expandedDisplay, 'tool_group:tool:tc1', 1)).toBe('tool:tc1');
    expect(nextDisplayBlockFocus(expandedDisplay, 'tool:tc1', 1)).toBe('tool:tc2');
    expect(nextDisplayBlockFocus(expandedDisplay, 'tool:tc2', 1)).toBe('thought:2');
  });

  it('tracks queuedPrompts, activeToolCount, and queuePaused across state events and snapshots', () => {
    let state = createInitialSessionState();
    expect(state.queuedPrompts).toEqual([]);
    expect(state.activeToolCount).toBe(0);
    expect(state.queuePaused).toBe(false);

    state = applySessionEvent(
      state,
      ev({
        seq: 1,
        kind: 'state',
        state: 'running',
        activeToolCount: 2,
        queuedPrompts: [
          { id: 'q1', text: 'steer after tool', mode: 'hard' },
          { id: 'q2', text: 'follow up', mode: 'soft' },
        ],
      }),
    );
    expect(state.activeToolCount).toBe(2);
    expect(state.queuedPrompts).toHaveLength(2);
    expect(state.queuedPrompts[0].mode).toBe('hard');

    state = applySessionEvent(
      state,
      ev({
        seq: 2,
        kind: 'state',
        state: 'idle',
        queuePaused: true,
        queuedPrompts: [{ id: 'q2', text: 'follow up', mode: 'soft' }],
      }),
    );
    expect(state.activeToolCount).toBe(0);
    expect(state.queuePaused).toBe(true);
    expect(state.queuedPrompts.map((q) => q.id)).toEqual(['q2']);

    const snap: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'T1',
      sessionId: 's1',
      state: 'running',
      harness: 'agy',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: 'turbo',
      error: '',
      lastSeq: 5,
      truncated: false,
      pendingPermissions: [],
      queuedPrompts: [{ id: 'q9', text: 'hydrated prompt', mode: 'interrupt' }],
      activeToolCount: 1,
      queuePaused: false,
      events: [],
    };
    const hydrated = hydrateSnapshot(snap);
    expect(hydrated.activeToolCount).toBe(1);
    expect(hydrated.queuedPrompts).toEqual([{ id: 'q9', text: 'hydrated prompt', mode: 'interrupt' }]);
  });

  it('auto-expands inline shell-* tool blocks and keeps consecutive shell blocks ungrouped', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(
      state,
      ev({
        seq: 1,
        kind: 'tool_call',
        toolCallId: 'shell-1',
        title: '! pwd',
        toolKind: 'shell',
        status: 'completed',
        content: [{ type: 'text', text: '/repo' }],
      }),
    );
    state = applySessionEvent(
      state,
      ev({
        seq: 2,
        kind: 'tool_call',
        toolCallId: 'shell-2',
        title: '! ls',
        toolKind: 'shell',
        status: 'completed',
        content: [{ type: 'text', text: 'README.md' }],
      }),
    );

    expect(state.blocks).toHaveLength(2);
    expect(state.blocks[0].kind === 'tool_call' && state.blocks[0].collapsed).toBe(false);
    expect(state.blocks[1].kind === 'tool_call' && state.blocks[1].collapsed).toBe(false);

    const grouped = groupToolBlocks(state.blocks);
    expect(grouped).toHaveLength(2);
    expect(grouped[0].kind).toBe('tool_call');
    expect(grouped[1].kind).toBe('tool_call');
  });

  it('prepends archived history pages in order without duplicates and updates oldestSeq/hasEarlierHistory', () => {
    const snap: SessionSnapshot = {
      threadId: 't1',
      workspaceId: 'w1',
      title: 'Long',
      sessionId: 's1',
      state: 'idle',
      harness: 'agy',
      model: '',
      branch: '',
      cwd: '/repo',
      permissionMode: 'turbo',
      error: '',
      lastSeq: 12,
      truncated: false,
      hasEarlierHistory: true,
      pendingPermissions: [],
      events: [
        ev({ seq: 11, kind: 'user_message', text: 'later question' }),
        ev({ seq: 12, kind: 'agent_chunk', text: 'later answer' }),
      ],
    };
    let state = hydrateSnapshot(snap);
    expect(state.oldestSeq).toBe(11);
    expect(state.hasEarlierHistory).toBe(true);

    state = prependHistoryPage(
      state,
      [
        ev({ seq: 1, kind: 'user_message', text: 'first question' }),
        ev({ seq: 2, kind: 'agent_chunk', text: 'first answer' }),
      ],
      false,
      1,
    );
    expect(state.oldestSeq).toBe(1);
    expect(state.hasEarlierHistory).toBe(false);
    expect(state.truncated).toBe(false);
    expect(state.blocks.map((b) => (b.kind === 'user' || b.kind === 'assistant' ? b.text : ''))).toEqual([
      'first question',
      'first answer',
      'later question',
      'later answer',
    ]);
  });

  it('tracks steer delivery metadata and steer_read timestamps on user blocks', () => {
    let state = createInitialSessionState();
    state = applySessionEvent(
      state,
      ev({
        seq: 10,
        kind: 'user_message',
        text: 'pivot now',
        delivery: 'hard',
        timestamp: '2026-12-24T22:56:18Z',
      }),
    );

    expect(state.blocks).toHaveLength(1);
    const before = state.blocks[0];
    expect(before.kind).toBe('user');
    if (before.kind === 'user') {
      expect(before.delivery).toBe('hard');
      expect(before.steerReadAt).toBeUndefined();
    }

    state = applySessionEvent(
      state,
      ev({
        seq: 11,
        kind: 'steer_read',
        targetSeq: 10,
        timestamp: '2026-12-24T22:56:25Z',
      }),
    );

    const after = state.blocks[0];
    expect(after.kind).toBe('user');
    if (after.kind === 'user') {
      expect(after.delivery).toBe('hard');
      expect(after.steerReadAt).toBe('2026-12-24T22:56:25Z');
    }
  });
});
