import { isCollapsibleBlock, type DisplayBlock } from './stream';

export const VIRTUAL_ROW_GAP = 6;
export const DEFAULT_OVERSCAN_PX = 400;
export const DEFAULT_MIN_OVERSCAN_ITEMS = 6;
export const DEFAULT_VIEWPORT_HEIGHT = 600;

const MIN_ESTIMATE_PX = 24;
const MAX_ESTIMATE_PX = 2400;

export interface VirtualLayoutMetrics {
  count: number;
  offsets: Float64Array;
  totalHeight: number;
}

export interface VirtualWindow {
  startIndex: number;
  endIndex: number;
  topSpacerPx: number;
  bottomSpacerPx: number;
  totalHeightPx: number;
}

export interface VirtualWindowOptions {
  overscanPx?: number;
  minOverscanItems?: number;
}

export type ScrollAlign = 'start' | 'center' | 'nearest';

export interface OffscreenJumpTarget {
  index: number;
  targetScrollTop: number;
  window: VirtualWindow;
}

function clamp(value: number, min: number, max: number): number {
  if (value < min) return min;
  if (value > max) return max;
  return value;
}

function estimateWrappedLines(text: string, charsPerLine = 80): number {
  if (!text) return 1;
  let lines = 1;
  let col = 0;
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 10) {
      lines++;
      col = 0;
    } else {
      col++;
      if (col >= charsPerLine) {
        lines++;
        col = 0;
      }
    }
    // Cap scan for huge strings so estimation stays sub-microsecond.
    if (lines >= 120) {
      return 120;
    }
  }
  return lines;
}

/**
 * Measurement cache key for a block. Collapsible blocks include their collapsed flag so
 * toggling a block off-screen (e.g. expanding a search match) never reuses a stale height.
 */
export function blockMeasureKey(block: DisplayBlock): string {
  if (block.kind === 'tool_group') {
    if (block.collapsed) {
      return `${block.id}:c`;
    }
    const childSig = block.blocks.map((b) => (b.collapsed ? 'c' : 'e')).join('');
    return `${block.id}:e:${block.blocks.length}:${childSig}`;
  }
  if (isCollapsibleBlock(block)) {
    return `${block.id}:${block.collapsed ? 'c' : 'e'}`;
  }
  return block.id;
}

/**
 * Deterministic, fast height estimate (in px, including the row's bottom gap) for a stream block
 * prior to DOM measurement via `ResizeObserver`.
 */
export function estimateBlockHeight(block: DisplayBlock, lineHeight = 20): number {
  let raw: number;
  switch (block.kind) {
    case 'tool_group':
      if (block.collapsed) {
        raw = 28 + VIRTUAL_ROW_GAP;
      } else {
        let inner = 0;
        for (const child of block.blocks) {
          inner += estimateBlockHeight(child, lineHeight);
        }
        raw = 34 + inner;
      }
      break;
    case 'user':
      raw = 14 + estimateWrappedLines(block.text, 78) * lineHeight + VIRTUAL_ROW_GAP;
      break;
    case 'assistant':
      raw = 10 + estimateWrappedLines(block.text, 78) * lineHeight + VIRTUAL_ROW_GAP;
      break;
    case 'thought':
      raw = block.collapsed
        ? 28 + VIRTUAL_ROW_GAP
        : 34 + estimateWrappedLines(block.text, 78) * lineHeight + VIRTUAL_ROW_GAP;
      break;
    case 'tool_call': {
      if (block.collapsed) {
        raw = 28 + VIRTUAL_ROW_GAP;
      } else {
        let extraLines = 2;
        for (const item of block.content) {
          if (item.type === 'text' && item.text) {
            extraLines += estimateWrappedLines(item.text, 78);
          }
        }
        if (block.rawInput !== undefined) extraLines += 3;
        if (block.rawOutput !== undefined) extraLines += 3;
        raw = 36 + extraLines * 18 + VIRTUAL_ROW_GAP;
      }
      break;
    }
    case 'diff':
      raw = block.collapsed
        ? 28 + VIRTUAL_ROW_GAP
        : 40 +
          (estimateWrappedLines(block.oldText, 90) + estimateWrappedLines(block.newText, 90)) * 18 +
          VIRTUAL_ROW_GAP;
      break;
    case 'a2a_message':
      raw = block.collapsed
        ? 28 + VIRTUAL_ROW_GAP
        : 38 + estimateWrappedLines(block.body, 78) * lineHeight + VIRTUAL_ROW_GAP;
      break;
    case 'plan':
      raw = 28 + Math.max(1, block.entries.length) * lineHeight + VIRTUAL_ROW_GAP;
      break;
    case 'system':
      raw = 8 + estimateWrappedLines(block.message, 90) * 18 + VIRTUAL_ROW_GAP;
      break;
  }
  return clamp(Math.round(raw), MIN_ESTIMATE_PX, MAX_ESTIMATE_PX);
}

/**
 * Builds prefix-sum vertical offsets (`Float64Array` of length `blocks.length + 1`) from
 * measured block heights with fallback to `estimateBlockHeight`.
 */
export function buildLayoutMetrics(
  blocks: readonly DisplayBlock[],
  measuredHeights?: ReadonlyMap<string, number>,
  lineHeight = 20,
): VirtualLayoutMetrics {
  const count = blocks.length;
  const offsets = new Float64Array(count + 1);
  let y = 0;
  for (let i = 0; i < count; i++) {
    offsets[i] = y;
    const block = blocks[i];
    const measured = measuredHeights?.get(blockMeasureKey(block));
    const h =
      measured !== undefined && Number.isFinite(measured) && measured > 0
        ? measured
        : estimateBlockHeight(block, lineHeight);
    y += h;
  }
  offsets[count] = y;
  return { count, offsets, totalHeight: y };
}

/**
 * Binary search for the first block index `i` whose bottom (`offsets[i + 1]`) exceeds `offsetPx`.
 */
export function findIndexAtOffset(
  offsets: Float64Array,
  count: number,
  offsetPx: number,
): number {
  if (count <= 0) return 0;
  if (offsetPx <= 0) return 0;
  const total = offsets[count];
  if (offsetPx >= total) return count - 1;

  let lo = 0;
  let hi = count - 1;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid + 1] <= offsetPx) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  return lo;
}

/**
 * Computes the visible slice `[startIndex, endIndex)` and top/bottom spacer pixel heights
 * for the current scroll viewport with pixel and minimum-item overscan buffers.
 */
export function computeVirtualWindow(
  metrics: VirtualLayoutMetrics,
  scrollTop: number,
  viewportHeight: number,
  options: VirtualWindowOptions = {},
): VirtualWindow {
  const { count, offsets, totalHeight } = metrics;
  if (count === 0) {
    return {
      startIndex: 0,
      endIndex: 0,
      topSpacerPx: 0,
      bottomSpacerPx: 0,
      totalHeightPx: 0,
    };
  }

  const safeViewport = viewportHeight > 0 ? viewportHeight : DEFAULT_VIEWPORT_HEIGHT;
  const safeScrollTop = clamp(Number.isFinite(scrollTop) ? scrollTop : 0, 0, totalHeight);
  const overscanPx = options.overscanPx ?? DEFAULT_OVERSCAN_PX;
  const minOverscanItems = options.minOverscanItems ?? DEFAULT_MIN_OVERSCAN_ITEMS;

  const visibleStart = findIndexAtOffset(offsets, count, safeScrollTop);
  const visibleEnd = findIndexAtOffset(offsets, count, safeScrollTop + safeViewport);
  const pxStart = findIndexAtOffset(offsets, count, Math.max(0, safeScrollTop - overscanPx));
  const pxEnd = findIndexAtOffset(offsets, count, safeScrollTop + safeViewport + overscanPx);

  const startIndex = Math.max(0, Math.min(pxStart, visibleStart - minOverscanItems));
  const endIndex = Math.min(count, Math.max(pxEnd + 1, visibleEnd + 1 + minOverscanItems));

  const topSpacerPx = offsets[startIndex];
  const bottomSpacerPx = Math.max(0, totalHeight - offsets[endIndex]);

  return {
    startIndex,
    endIndex,
    topSpacerPx,
    bottomSpacerPx,
    totalHeightPx: totalHeight,
  };
}

/**
 * Computes the target `scrollTop` needed to bring block `index` into view under `align`.
 */
export function computeScrollOffsetForIndex(
  metrics: VirtualLayoutMetrics,
  index: number,
  viewportHeight: number,
  align: ScrollAlign = 'nearest',
  currentScrollTop = 0,
): number {
  const { count, offsets, totalHeight } = metrics;
  if (count === 0) return 0;

  const safeViewport = viewportHeight > 0 ? viewportHeight : DEFAULT_VIEWPORT_HEIGHT;
  const maxScroll = Math.max(0, totalHeight - safeViewport);
  const idx = clamp(Math.floor(index), 0, count - 1);
  const itemTop = offsets[idx];
  const itemBottom = offsets[idx + 1];
  const itemHeight = itemBottom - itemTop;

  if (align === 'start') {
    return clamp(itemTop, 0, maxScroll);
  }
  if (align === 'center') {
    return clamp(itemTop - (safeViewport - itemHeight) / 2, 0, maxScroll);
  }

  // 'nearest'
  const safeCurrent = clamp(currentScrollTop, 0, maxScroll);
  if (itemTop >= safeCurrent && itemBottom <= safeCurrent + safeViewport) {
    return safeCurrent;
  }
  if (itemTop < safeCurrent) {
    return clamp(itemTop, 0, maxScroll);
  }
  return clamp(itemBottom - safeViewport, 0, maxScroll);
}

/**
 * Resolves the scroll offset and resulting virtual window needed to jump directly to any
 * block by ID (including off-screen search matches or keyboard-focused collapsible blocks).
 */
export function resolveOffscreenJumpTarget(
  blocks: readonly DisplayBlock[],
  metrics: VirtualLayoutMetrics,
  targetBlockId: string,
  currentScrollTop: number,
  viewportHeight: number,
  align: ScrollAlign = 'center',
  options?: VirtualWindowOptions,
): OffscreenJumpTarget | null {
  const index = blocks.findIndex(
    (b) =>
      b.id === targetBlockId ||
      (b.kind === 'tool_group' && b.blocks.some((child) => child.id === targetBlockId)),
  );
  if (index === -1) {
    return null;
  }
  const targetScrollTop = computeScrollOffsetForIndex(
    metrics,
    index,
    viewportHeight,
    align,
    currentScrollTop,
  );
  const window = computeVirtualWindow(metrics, targetScrollTop, viewportHeight, options);
  return { index, targetScrollTop, window };
}

/**
 * Computes scrollTop compensation when a block's measured height changes.
 * Returns `0` when `pinnedToBottom` is true (never fights sticky auto-scroll) or when the
 * block begins at/below the current viewport top.
 */
export function computeScrollAnchorDelta(params: {
  pinnedToBottom: boolean;
  blockTop: number;
  currentScrollTop: number;
  oldHeight: number;
  newHeight: number;
}): number {
  if (params.pinnedToBottom) {
    return 0;
  }
  const delta = params.newHeight - params.oldHeight;
  if (!Number.isFinite(delta) || Math.abs(delta) < 0.5) {
    return 0;
  }
  if (params.blockTop < params.currentScrollTop) {
    return delta;
  }
  return 0;
}

/**
 * Prunes stale entries from the measured-height cache after block eviction, clear, or
 * thread switch so long-running panes never leak memory.
 */
export function pruneMeasuredHeights(
  measured: Map<string, number>,
  blocks: readonly DisplayBlock[],
): number {
  if (measured.size === 0) {
    return 0;
  }
  const validKeys = new Set<string>();
  for (const block of blocks) {
    validKeys.add(blockMeasureKey(block));
  }
  let removed = 0;
  for (const key of measured.keys()) {
    if (!validKeys.has(key)) {
      measured.delete(key);
      removed++;
    }
  }
  return removed;
}
