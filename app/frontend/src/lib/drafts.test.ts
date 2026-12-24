import { beforeEach, describe, expect, it } from 'vitest';
import {
  COMPOSER_MAX_ROWS,
  MAX_PROMPT_HISTORY,
  clearThreadDraft,
  computeComposerHeight,
  getPromptHistory,
  getThreadDraft,
  pushPromptHistory,
  resetDraftStoreForTests,
  setThreadDraft,
  stepPromptHistory,
  type PromptHistoryCursor,
} from './drafts';

describe('computeComposerHeight', () => {
  const base = {
    lineHeight: 18,
    paddingTop: 4,
    paddingBottom: 4,
    borderTop: 1,
    borderBottom: 1,
  };

  it('expands cleanly up to 4 rows with overflow hidden and includes border height', () => {
    expect(COMPOSER_MAX_ROWS).toBe(4);
    // 1 row: scrollHeight = 18 + 8 = 26 -> border-box height = 28, no scrollbar.
    expect(computeComposerHeight({ ...base, scrollHeight: 26 })).toEqual({
      heightPx: 28,
      overflowY: 'hidden',
    });
    // 3 rows: scrollHeight = 54 + 8 = 62 -> border-box height = 64, no scrollbar.
    expect(computeComposerHeight({ ...base, scrollHeight: 62 })).toEqual({
      heightPx: 64,
      overflowY: 'hidden',
    });
    // Exact 4 rows: scrollHeight = 72 + 8 = 80 -> border-box height = 82, still no scrollbar.
    expect(computeComposerHeight({ ...base, scrollHeight: 80 })).toEqual({
      heightPx: 82,
      overflowY: 'hidden',
    });
  });

  it('clamps at 4 rows and enables vertical scrolling only past 4 rows, then collapses back down', () => {
    // 6 rows: scrollHeight = 108 + 8 = 116 -> clamped to 82 with overflowY=auto.
    expect(computeComposerHeight({ ...base, scrollHeight: 116 })).toEqual({
      heightPx: 82,
      overflowY: 'auto',
    });
    // Collapsed back to 1 row: returns to 28px with overflowY=hidden (no stuck scrollbar).
    expect(computeComposerHeight({ ...base, scrollHeight: 26 })).toEqual({
      heightPx: 28,
      overflowY: 'hidden',
    });
  });
});

describe('per-thread draft store', () => {
  beforeEach(() => {
    resetDraftStoreForTests();
  });

  it('isolates drafts per thread and preserves both text and attached files', () => {
    expect(getThreadDraft('t1')).toEqual({ text: '', files: [] });

    setThreadDraft('t1', 'Draft for thread one', ['src/a.ts']);
    setThreadDraft('t2', 'Draft for thread two', []);

    expect(getThreadDraft('t1')).toEqual({
      text: 'Draft for thread one',
      files: ['src/a.ts'],
    });
    expect(getThreadDraft('t2')).toEqual({
      text: 'Draft for thread two',
      files: [],
    });
    expect(getThreadDraft('t3')).toEqual({ text: '', files: [] });

    // Clearing one thread leaves other thread drafts intact.
    clearThreadDraft('t1');
    expect(getThreadDraft('t1')).toEqual({ text: '', files: [] });
    expect(getThreadDraft('t2')).toEqual({
      text: 'Draft for thread two',
      files: [],
    });

    // Setting empty text and empty files removes the draft entry cleanly.
    setThreadDraft('t2', '', []);
    expect(getThreadDraft('t2')).toEqual({ text: '', files: [] });
  });
});

describe('prompt command history', () => {
  beforeEach(() => {
    resetDraftStoreForTests();
  });

  it('caps history at 100 entries, ignores blanks, and dedupes consecutive duplicates', () => {
    expect(MAX_PROMPT_HISTORY).toBe(100);
    expect(getPromptHistory()).toEqual([]);

    pushPromptHistory('   ');
    expect(getPromptHistory()).toEqual([]);

    pushPromptHistory('first');
    pushPromptHistory('first');
    pushPromptHistory('second');
    pushPromptHistory('first');
    expect(getPromptHistory()).toEqual(['first', 'second', 'first']);

    resetDraftStoreForTests();
    for (let i = 1; i <= 115; i += 1) {
      pushPromptHistory(`cmd-${i}`);
    }
    const entries = getPromptHistory();
    expect(entries).toHaveLength(100);
    expect(entries[0]).toBe('cmd-16');
    expect(entries[99]).toBe('cmd-115');
  });

  it('steps Up/Down through history while preserving and restoring the current unsent box draft', () => {
    const history = ['!git status', '/model', 'fix the tests'];
    let cursor: PromptHistoryCursor = { index: null, draft: '' };

    // Pressing Down while not browsing is a no-op.
    const downIdle = stepPromptHistory('down', history, cursor, 'unsent draft');
    expect(downIdle.changed).toBe(false);
    expect(downIdle.text).toBe('unsent draft');

    // First Up saves "unsent draft" and recalls the latest command.
    const up1 = stepPromptHistory('up', history, cursor, 'unsent draft');
    expect(up1.changed).toBe(true);
    expect(up1.text).toBe('fix the tests');
    cursor = up1.cursor;
    expect(cursor).toEqual({ index: 2, draft: 'unsent draft' });

    // Second and third Up step back to oldest command.
    const up2 = stepPromptHistory('up', history, cursor, up1.text);
    expect(up2.text).toBe('/model');
    cursor = up2.cursor;

    const up3 = stepPromptHistory('up', history, cursor, up2.text);
    expect(up3.text).toBe('!git status');
    cursor = up3.cursor;

    // Further Up at oldest entry is a no-op.
    const up4 = stepPromptHistory('up', history, cursor, up3.text);
    expect(up4.changed).toBe(false);
    expect(up4.text).toBe('!git status');

    // Stepping Down walks forward and restores the exact current box draft at the bottom.
    const down1 = stepPromptHistory('down', history, cursor, up3.text);
    expect(down1.text).toBe('/model');
    cursor = down1.cursor;

    const down2 = stepPromptHistory('down', history, cursor, down1.text);
    expect(down2.text).toBe('fix the tests');
    cursor = down2.cursor;

    const down3 = stepPromptHistory('down', history, cursor, down2.text);
    expect(down3.changed).toBe(true);
    expect(down3.text).toBe('unsent draft');
    expect(down3.cursor).toEqual({ index: null, draft: '' });
  });
});
