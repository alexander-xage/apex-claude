/**
 * Per-thread composer draft persistence and deterministic 4-row auto-resize math.
 */

export const COMPOSER_MAX_ROWS = 4;
export const MAX_PROMPT_HISTORY = 100;
const DRAFT_STORAGE_KEY = 'apexcode:thread-drafts:v1';
const HISTORY_STORAGE_KEY = 'apexcode:prompt-history:v1';
const MAX_STORED_DRAFTS = 200;

export interface PromptHistoryCursor {
  index: number | null;
  draft: string;
}

export interface PromptHistoryStepResult {
  changed: boolean;
  text: string;
  cursor: PromptHistoryCursor;
}

export interface ThreadDraft {
  text: string;
  files: string[];
}

export interface ComposerHeightInput {
  scrollHeight: number;
  lineHeight: number;
  paddingTop: number;
  paddingBottom: number;
  borderTop: number;
  borderBottom: number;
  maxRows?: number;
}

export interface ComposerHeightResult {
  heightPx: number;
  overflowY: 'hidden' | 'auto';
}

/**
 * Computes border-box textarea height (expanding up to `maxRows` rows, default 4, and
 * collapsing cleanly back to 1 row when empty/shorter) plus exact `overflowY` state.
 * Accounts for vertical borders so `box-sizing: border-box` never triggers a phantom 2px scrollbar.
 */
export function computeComposerHeight(input: ComposerHeightInput): ComposerHeightResult {
  const maxRows = Math.max(1, input.maxRows ?? COMPOSER_MAX_ROWS);
  const safeLine = Number.isFinite(input.lineHeight) && input.lineHeight > 0 ? input.lineHeight : 18;
  const padY = Math.max(0, input.paddingTop || 0) + Math.max(0, input.paddingBottom || 0);
  const borderY = Math.max(0, input.borderTop || 0) + Math.max(0, input.borderBottom || 0);
  const minHeight = Math.ceil(safeLine + padY + borderY);
  const maxHeight = Math.ceil(safeLine * maxRows + padY + borderY);
  const naturalHeight = Math.ceil(Math.max(0, input.scrollHeight || 0) + borderY);

  if (naturalHeight > maxHeight) {
    return { heightPx: maxHeight, overflowY: 'auto' };
  }
  return {
    heightPx: Math.max(minHeight, naturalHeight),
    overflowY: 'hidden',
  };
}

let draftCache: Map<string, ThreadDraft> | null = null;
let historyCache: string[] | null = null;

function readStorage(): Storage | null {
  try {
    if (typeof globalThis !== 'undefined' && 'localStorage' in globalThis && globalThis.localStorage) {
      return globalThis.localStorage;
    }
  } catch {
    // Ignore storage access errors in restricted webviews.
  }
  return null;
}

function ensureLoaded(): Map<string, ThreadDraft> {
  if (draftCache) {
    return draftCache;
  }
  draftCache = new Map<string, ThreadDraft>();
  const storage = readStorage();
  if (!storage) {
    return draftCache;
  }
  try {
    const raw = storage.getItem(DRAFT_STORAGE_KEY);
    if (!raw) return draftCache;
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return draftCache;
    }
    for (const [tid, val] of Object.entries(parsed as Record<string, unknown>)) {
      if (!tid || !val || typeof val !== 'object') continue;
      const rec = val as { text?: unknown; files?: unknown };
      const text = typeof rec.text === 'string' ? rec.text : '';
      const files = Array.isArray(rec.files)
        ? rec.files.filter((f): f is string => typeof f === 'string' && f.length > 0)
        : [];
      if (text.length > 0 || files.length > 0) {
        draftCache.set(tid, { text, files });
      }
    }
  } catch {
    // Ignore corrupt localStorage draft payload.
  }
  return draftCache;
}

function persistDrafts(map: Map<string, ThreadDraft>): void {
  const storage = readStorage();
  if (!storage) {
    return;
  }
  try {
    if (map.size === 0) {
      storage.removeItem(DRAFT_STORAGE_KEY);
      return;
    }
    const obj: Record<string, ThreadDraft> = {};
    for (const [k, v] of map.entries()) {
      obj[k] = v;
    }
    storage.setItem(DRAFT_STORAGE_KEY, JSON.stringify(obj));
  } catch {
    // Ignore quota/storage errors.
  }
}

/**
 * Returns a defensive copy of the saved composer draft for `threadId` (empty when none exists).
 */
export function getThreadDraft(threadId: string): ThreadDraft {
  if (!threadId) {
    return { text: '', files: [] };
  }
  const existing = ensureLoaded().get(threadId);
  if (!existing) {
    return { text: '', files: [] };
  }
  return {
    text: existing.text,
    files: [...existing.files],
  };
}

/**
 * Saves or clears the composer draft for `threadId`. Empty text + empty files removes the entry.
 */
export function setThreadDraft(
  threadId: string,
  text: string,
  files: readonly string[] = [],
): void {
  if (!threadId) return;
  const map = ensureLoaded();
  const cleanFiles = files.filter((f) => typeof f === 'string' && f.length > 0);
  if (text.length === 0 && cleanFiles.length === 0) {
    if (map.delete(threadId)) {
      persistDrafts(map);
    }
    return;
  }
  const prev = map.get(threadId);
  if (
    prev &&
    prev.text === text &&
    prev.files.length === cleanFiles.length &&
    prev.files.every((f, idx) => f === cleanFiles[idx])
  ) {
    return;
  }
  // Refresh LRU insertion order and enforce bounded cap.
  map.delete(threadId);
  map.set(threadId, { text, files: [...cleanFiles] });
  while (map.size > MAX_STORED_DRAFTS) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) break;
    map.delete(oldest);
  }
  persistDrafts(map);
}

/**
 * Removes any saved draft for `threadId` (e.g. after submitting or closing the thread).
 */
export function clearThreadDraft(threadId: string): void {
  if (!threadId) return;
  const map = ensureLoaded();
  if (map.delete(threadId)) {
    persistDrafts(map);
  }
}

/**
 * Resets the in-memory draft cache (and localStorage entry if present) for deterministic tests.
 */
export function resetDraftStoreForTests(): void {
  draftCache = null;
  historyCache = null;
  const storage = readStorage();
  try {
    storage?.removeItem(DRAFT_STORAGE_KEY);
    storage?.removeItem(HISTORY_STORAGE_KEY);
  } catch {
    // ignore
  }
}

function ensureHistoryLoaded(): string[] {
  if (historyCache) {
    return historyCache;
  }
  historyCache = [];
  const storage = readStorage();
  if (!storage) {
    return historyCache;
  }
  try {
    const raw = storage.getItem(HISTORY_STORAGE_KEY);
    if (!raw) return historyCache;
    const parsed = JSON.parse(raw) as unknown;
    if (!Array.isArray(parsed)) return historyCache;
    const entries = parsed.filter((v): v is string => typeof v === 'string' && v.trim().length > 0);
    historyCache = entries.slice(-MAX_PROMPT_HISTORY);
  } catch {
    // Ignore corrupt localStorage history payload.
  }
  return historyCache;
}

function persistHistory(entries: readonly string[]): void {
  const storage = readStorage();
  if (!storage) return;
  try {
    if (entries.length === 0) {
      storage.removeItem(HISTORY_STORAGE_KEY);
      return;
    }
    storage.setItem(HISTORY_STORAGE_KEY, JSON.stringify(entries));
  } catch {
    // Ignore quota/storage errors.
  }
}

/**
 * Returns a defensive copy of stored prompt/command history (oldest -> newest, capped at 100).
 */
export function getPromptHistory(): string[] {
  return [...ensureHistoryLoaded()];
}

/**
 * Appends a submitted prompt/slash/shell command to persistent history, deduping consecutive
 * identical entries and enforcing the 100-command cap.
 */
export function pushPromptHistory(command: string): string[] {
  const clean = command.trim();
  const entries = ensureHistoryLoaded();
  if (!clean) {
    return [...entries];
  }
  if (entries.length === 0 || entries[entries.length - 1] !== clean) {
    entries.push(clean);
    if (entries.length > MAX_PROMPT_HISTORY) {
      entries.splice(0, entries.length - MAX_PROMPT_HISTORY);
    }
    persistHistory(entries);
  }
  return [...entries];
}

/**
 * Pure readline-style Up/Down history stepper that preserves the live unsent composer draft
 * ("current box") at the tip of history and restores it when stepping back down.
 */
export function stepPromptHistory(
  direction: 'up' | 'down',
  history: readonly string[],
  cursor: PromptHistoryCursor,
  currentText: string,
): PromptHistoryStepResult {
  if (direction === 'up') {
    if (history.length === 0) {
      return { changed: false, text: currentText, cursor };
    }
    if (cursor.index === null) {
      const nextIdx = history.length - 1;
      return {
        changed: true,
        text: history[nextIdx],
        cursor: { index: nextIdx, draft: currentText },
      };
    }
    if (cursor.index <= 0) {
      return { changed: false, text: currentText, cursor };
    }
    const nextIdx = cursor.index - 1;
    return {
      changed: true,
      text: history[nextIdx],
      cursor: { index: nextIdx, draft: cursor.draft },
    };
  }

  // direction === 'down'
  if (cursor.index === null) {
    return { changed: false, text: currentText, cursor };
  }
  if (cursor.index < history.length - 1) {
    const nextIdx = cursor.index + 1;
    return {
      changed: true,
      text: history[nextIdx],
      cursor: { index: nextIdx, draft: cursor.draft },
    };
  }
  return {
    changed: true,
    text: cursor.draft,
    cursor: { index: null, draft: '' },
  };
}
