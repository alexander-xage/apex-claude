import { describe, expect, it } from 'vitest';
import { searchStreamBlocks } from './search';
import {
  applySessionEvent,
  createInitialSessionState,
  expandBlock,
  groupToolBlocks,
  moveBlockFocus,
  type StreamBlock,
} from './stream';
import {
  blockMeasureKey,
  buildLayoutMetrics,
  computeScrollAnchorDelta,
  computeScrollOffsetForIndex,
  computeVirtualWindow,
  estimateBlockHeight,
  pruneMeasuredHeights,
  resolveOffscreenJumpTarget,
} from './virtual';

function buildLargeStream(blockCount: number): StreamBlock[] {
  const blocks: StreamBlock[] = [];
  for (let i = 0; i < blockCount; i++) {
    const mod = i % 4;
    if (mod === 0) {
      blocks.push({
        id: `user:${i}`,
        kind: 'user',
        text: `Prompt #${i}: check module ${i}`,
      });
    } else if (mod === 1) {
      blocks.push({
        id: `tool:tc-${i}`,
        kind: 'tool_call',
        toolCallId: `tc-${i}`,
        title: i === 121 ? 'Inspect needle-target.go' : `Run tool ${i}`,
        toolKind: 'read',
        status: 'completed',
        content: [
          {
            type: 'text',
            text:
              i === 121
                ? 'found critical UNIQUE_OFFSCREEN_MATCH in handler'
                : `output line ${i}`,
          },
        ],
        locations: [],
        collapsed: true,
      });
    } else if (mod === 2) {
      blocks.push({
        id: `assistant:${i}`,
        kind: 'assistant',
        text:
          i % 8 === 2
            ? `Detailed explanation for step ${i}\nline 2\nline 3\nline 4`
            : `Completed step ${i}.`,
      });
    } else {
      blocks.push({
        id: `sys:${i}`,
        kind: 'system',
        message: `checkpoint ${i}`,
        level: 'info',
      });
    }
  }
  return blocks;
}

describe('virtualized TUI scrollback', () => {
  it('windows a 2,000-block stream to a tiny DOM slice with accurate spacers under 16ms', () => {
    const blocks = buildLargeStream(2000);
    const t0 = performance.now();
    const metrics = buildLayoutMetrics(blocks);
    const topWindow = computeVirtualWindow(metrics, 0, 600);
    const midScroll = Math.floor(metrics.totalHeight / 2);
    const midWindow = computeVirtualWindow(metrics, midScroll, 600);
    const bottomScroll = Math.max(0, metrics.totalHeight - 600);
    const bottomWindow = computeVirtualWindow(metrics, bottomScroll, 600);
    const elapsedMs = performance.now() - t0;

    expect(metrics.count).toBe(2000);
    expect(metrics.totalHeight).toBeGreaterThan(60_000);
    expect(elapsedMs).toBeLessThan(16);

    // Every viewport window renders only a small slice of the 2,000 blocks.
    for (const win of [topWindow, midWindow, bottomWindow]) {
      const renderedCount = win.endIndex - win.startIndex;
      expect(renderedCount).toBeGreaterThan(0);
      expect(renderedCount).toBeLessThan(80);
      const renderedHeight = metrics.offsets[win.endIndex] - metrics.offsets[win.startIndex];
      expect(win.topSpacerPx + renderedHeight + win.bottomSpacerPx).toBeCloseTo(
        win.totalHeightPx,
        5,
      );
    }

    expect(topWindow.startIndex).toBe(0);
    expect(topWindow.topSpacerPx).toBe(0);
    expect(topWindow.bottomSpacerPx).toBeGreaterThan(50_000);

    expect(midWindow.startIndex).toBeGreaterThan(500);
    expect(midWindow.topSpacerPx).toBeGreaterThan(20_000);
    expect(midWindow.bottomSpacerPx).toBeGreaterThan(20_000);

    expect(bottomWindow.endIndex).toBe(2000);
    expect(bottomWindow.bottomSpacerPx).toBe(0);
    expect(bottomWindow.topSpacerPx).toBeGreaterThan(50_000);
  });

  it('tracks variable measured heights separately for collapsed vs expanded collapsible blocks', () => {
    const collapsedBlock: StreamBlock = {
      id: 'tool:tc-1',
      kind: 'tool_call',
      toolCallId: 'tc-1',
      title: 'Run tests',
      toolKind: 'bash',
      status: 'completed',
      content: [{ type: 'text', text: 'line1\nline2\nline3\nline4' }],
      locations: [],
      collapsed: true,
    };
    const expandedBlock: StreamBlock = { ...collapsedBlock, collapsed: false };

    const measured = new Map<string, number>();
    measured.set(blockMeasureKey(collapsedBlock), 34);
    measured.set(blockMeasureKey(expandedBlock), 260);

    const collapsedMetrics = buildLayoutMetrics([collapsedBlock], measured);
    const expandedMetrics = buildLayoutMetrics([expandedBlock], measured);

    expect(collapsedMetrics.totalHeight).toBe(34);
    expect(expandedMetrics.totalHeight).toBe(260);

    // Expanding without a cached expanded measurement falls back to expanded estimate, never stale 34px.
    const measuredOnlyCollapsed = new Map<string, number>([[blockMeasureKey(collapsedBlock), 34]]);
    const expandedEstimated = buildLayoutMetrics([expandedBlock], measuredOnlyCollapsed);
    expect(expandedEstimated.totalHeight).toBe(estimateBlockHeight(expandedBlock));
    expect(expandedEstimated.totalHeight).toBeGreaterThan(34);
  });

  it('jumps cleanly to an off-screen collapsed search match in a 2,000-block stream', () => {
    let state = createInitialSessionState();
    const blocks = buildLargeStream(2000);
    state = { ...state, blocks };

    const viewportHeight = 600;
    const initialMetrics = buildLayoutMetrics(state.blocks);
    const bottomScrollTop = Math.max(0, initialMetrics.totalHeight - viewportHeight);
    const bottomWin = computeVirtualWindow(initialMetrics, bottomScrollTop, viewportHeight);

    // Block 121 is far off-screen when pinned at the bottom of a 2,000-block stream.
    expect(bottomWin.startIndex).toBeGreaterThan(121);

    // Search finds the off-screen collapsed tool match.
    const result = searchStreamBlocks(state.blocks, 'UNIQUE_OFFSCREEN_MATCH');
    expect(result.matches).toHaveLength(1);
    const hit = result.matches[0];
    expect(hit.blockId).toBe('tool:tc-121');
    expect(hit.collapsible).toBe(true);

    // Expand the collapsed hit and resolve its off-screen virtual jump target.
    state = expandBlock(state, hit.blockId);
    const expandedBlock = state.blocks[121];
    expect(expandedBlock.kind === 'tool_call' && expandedBlock.collapsed).toBe(false);

    const expandedMetrics = buildLayoutMetrics(state.blocks);
    const jump = resolveOffscreenJumpTarget(
      state.blocks,
      expandedMetrics,
      hit.blockId,
      bottomScrollTop,
      viewportHeight,
      'center',
    );
    expect(jump).not.toBeNull();
    expect(jump!.index).toBe(121);
    expect(jump!.window.startIndex).toBeLessThanOrEqual(121);
    expect(jump!.window.endIndex).toBeGreaterThan(121);

    // Target block's vertical span is centered inside the new viewport.
    const itemTop = expandedMetrics.offsets[121];
    const itemBottom = expandedMetrics.offsets[122];
    expect(itemTop).toBeGreaterThanOrEqual(jump!.targetScrollTop);
    expect(itemBottom).toBeLessThanOrEqual(jump!.targetScrollTop + viewportHeight);
  });

  it('supports keyboard j/k block navigation jumping to off-screen collapsible blocks', () => {
    let state = createInitialSessionState();
    for (let i = 1; i <= 400; i++) {
      state = applySessionEvent(state, {
        seq: i,
        threadId: 't1',
        timestamp: '2026-12-09T00:00:00Z',
        kind: i % 20 === 0 ? 'tool_call' : 'user_message',
        toolCallId: i % 20 === 0 ? `tc-${i}` : undefined,
        title: i % 20 === 0 ? `Tool ${i}` : undefined,
        text: i % 20 !== 0 ? `msg ${i}` : undefined,
      });
    }

    // Pressing `k` with no focus selects the last collapsible block; pressing `j` from top selects first.
    const focusedFirst = moveBlockFocus(state, 1);
    expect(focusedFirst.focusedBlockId).toBe('tool:tc-20');

    const metrics = buildLayoutMetrics(focusedFirst.blocks);
    const viewportHeight = 400;
    const bottomScrollTop = Math.max(0, metrics.totalHeight - viewportHeight);
    const jump = resolveOffscreenJumpTarget(
      focusedFirst.blocks,
      metrics,
      focusedFirst.focusedBlockId!,
      bottomScrollTop,
      viewportHeight,
      'nearest',
    );
    expect(jump).not.toBeNull();
    expect(jump!.window.startIndex).toBeLessThanOrEqual(jump!.index);
    expect(jump!.window.endIndex).toBeGreaterThan(jump!.index);
    expect(jump!.targetScrollTop).toBeLessThan(bottomScrollTop);

    // Already-visible block under 'nearest' keeps scrollTop unchanged.
    const stayTop = computeScrollOffsetForIndex(
      metrics,
      jump!.index,
      viewportHeight,
      'nearest',
      jump!.targetScrollTop,
    );
    expect(stayTop).toBe(jump!.targetScrollTop);
  });

  it('never fights sticky-bottom during scrollTop compensation and prunes evicted heights', () => {
    // Sticky bottom active -> always 0 even when an above-viewport block grows.
    expect(
      computeScrollAnchorDelta({
        pinnedToBottom: true,
        blockTop: 100,
        currentScrollTop: 500,
        oldHeight: 40,
        newHeight: 160,
      }),
    ).toBe(0);

    // Unpinned + above viewport -> compensates by exact delta.
    expect(
      computeScrollAnchorDelta({
        pinnedToBottom: false,
        blockTop: 100,
        currentScrollTop: 500,
        oldHeight: 40,
        newHeight: 160,
      }),
    ).toBe(120);

    // Unpinned + below viewport top -> 0 (no scroll jump).
    expect(
      computeScrollAnchorDelta({
        pinnedToBottom: false,
        blockTop: 600,
        currentScrollTop: 500,
        oldHeight: 40,
        newHeight: 160,
      }),
    ).toBe(0);

    // Prunes evicted block keys from measured height map.
    const blocks = buildLargeStream(10);
    const measured = new Map<string, number>();
    for (const b of blocks) {
      measured.set(blockMeasureKey(b), 50);
    }
    expect(measured.size).toBe(10);

    const remaining = blocks.slice(4);
    const pruned = pruneMeasuredHeights(measured, remaining);
    expect(pruned).toBe(4);
    expect(measured.size).toBe(6);
    for (const b of remaining) {
      expect(measured.has(blockMeasureKey(b))).toBe(true);
    }
  });

  it('measures and jumps cleanly to condensed tool_group blocks and their children', () => {
    const raw: StreamBlock[] = [
      { id: 'user:1', kind: 'user', text: 'run checks' },
      {
        id: 'tool:1',
        kind: 'tool_call',
        toolCallId: '1',
        title: 'read a',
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
        title: 'read b',
        toolKind: 'read',
        status: 'failed',
        content: [],
        locations: [],
        collapsed: true,
      },
    ];

    const collapsed = groupToolBlocks(raw);
    const expanded = groupToolBlocks(raw, { 'tool_group:tool:1': false });
    expect(blockMeasureKey(collapsed[1])).toBe('tool_group:tool:1:c');
    expect(blockMeasureKey(expanded[1])).toBe('tool_group:tool:1:e:2:cc');
    expect(estimateBlockHeight(expanded[1])).toBeGreaterThan(estimateBlockHeight(collapsed[1]));

    const metrics = buildLayoutMetrics(expanded);
    const jump = resolveOffscreenJumpTarget(expanded, metrics, 'tool:2', 0, 400, 'center');
    expect(jump?.index).toBe(1);
  });
});
