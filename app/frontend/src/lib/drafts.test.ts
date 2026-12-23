import { beforeEach, describe, expect, it } from 'vitest';
import {
  COMPOSER_MAX_ROWS,
  clearThreadDraft,
  computeComposerHeight,
  getThreadDraft,
  resetDraftStoreForTests,
  setThreadDraft,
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
