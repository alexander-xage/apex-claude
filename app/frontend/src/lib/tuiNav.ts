export type NavDirection = 'up' | 'down' | 'left' | 'right';
export type ArrowKey = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight';

export interface RectLike {
  left: number;
  top: number;
  right: number;
  bottom: number;
  width: number;
  height: number;
}

export interface SpatialCandidate {
  getBoundingClientRect(): RectLike;
  contains?(other: unknown): boolean;
}

export interface GlobalTuiNavOptions {
  /** Root element to constrain focus discovery (defaults to document.body). */
  root?: HTMLElement | (() => HTMLElement | null);
  /** Optional predicate returning true when global TUI navigation should stay passive. */
  isDisabled?: () => boolean;
  /** Optional resolver returning the active pane/scope root for automatic focus recovery. */
  getActiveScope?: () => HTMLElement | null;
}

const TEXT_INPUT_TYPES = new Set([
  '',
  'text',
  'search',
  'url',
  'email',
  'password',
  'number',
  'tel',
]);

export const FOCUSABLE_SELECTOR = [
  'button',
  'a[href]',
  'input',
  'select',
  'textarea',
  '[tabindex]:not([tabindex="-1"])',
  '[role="tab"]',
  '[role="option"]',
  '[role="menuitem"]',
  '[role="radio"]',
  '[role="checkbox"]',
  '[role="switch"]',
  '[role="treeitem"]',
].join(', ');

const ARROW_KEY_TO_DIR: Record<ArrowKey, NavDirection> = {
  ArrowUp: 'up',
  ArrowDown: 'down',
  ArrowLeft: 'left',
  ArrowRight: 'right',
};

function normalizeDirection(dir: NavDirection | ArrowKey): NavDirection {
  if (dir === 'up' || dir === 'down' || dir === 'left' || dir === 'right') {
    return dir;
  }
  return ARROW_KEY_TO_DIR[dir];
}

function isArrowKey(key: string): key is ArrowKey {
  return (
    key === 'ArrowUp' ||
    key === 'ArrowDown' ||
    key === 'ArrowLeft' ||
    key === 'ArrowRight'
  );
}

interface ElementLike {
  tagName?: string;
  type?: string;
  disabled?: boolean;
  hidden?: boolean;
  isContentEditable?: boolean;
  tabIndex?: number;
  classList?: { contains(name: string): boolean };
  getAttribute?(name: string): string | null;
  hasAttribute?(name: string): boolean;
  closest?(selector: string): unknown;
  getBoundingClientRect?(): RectLike;
  focus?(options?: FocusOptions): void;
  scrollIntoView?(arg?: boolean | ScrollIntoViewOptions): void;
  contains?(other: unknown): boolean;
}

function asElementLike(el: unknown): ElementLike | null {
  if (!el || typeof el !== 'object') return null;
  return el as ElementLike;
}

/**
 * Returns true when `el` is a text-entry control or lives inside an editor /
 * native-arrow region where unmodified arrow keys should move the text caret.
 */
export function isTextEntryElement(el: unknown): boolean {
  const node = asElementLike(el);
  if (!node) return false;

  const tag = (node.tagName ?? '').toUpperCase();
  if (tag === 'TEXTAREA') {
    return true;
  }
  if (tag === 'INPUT') {
    const rawType = (node.type ?? node.getAttribute?.('type') ?? 'text').toLowerCase();
    return TEXT_INPUT_TYPES.has(rawType);
  }

  if (node.isContentEditable === true) {
    return true;
  }
  const contentEditable = node.getAttribute?.('contenteditable');
  if (
    contentEditable === '' ||
    contentEditable === 'true' ||
    contentEditable === 'plaintext-only'
  ) {
    return true;
  }

  if (node.closest?.('.cm-editor, [data-tui-native-arrows]')) {
    return true;
  }

  return false;
}

function isElementDisabledOrHidden(el: ElementLike): boolean {
  if (el.disabled === true || el.hidden === true) {
    return true;
  }
  if (el.hasAttribute?.('disabled') || el.hasAttribute?.('hidden') || el.hasAttribute?.('inert')) {
    return true;
  }
  if (el.getAttribute?.('aria-disabled') === 'true' || el.getAttribute?.('aria-hidden') === 'true') {
    return true;
  }

  const tag = (el.tagName ?? '').toUpperCase();
  if (tag === 'INPUT') {
    const type = (el.type ?? el.getAttribute?.('type') ?? '').toLowerCase();
    if (type === 'hidden') return true;
  }

  if (el.closest?.('[hidden], [inert], [aria-hidden="true"]')) {
    return true;
  }

  if (
    typeof window !== 'undefined' &&
    typeof window.getComputedStyle === 'function' &&
    typeof Element !== 'undefined' &&
    el instanceof Element
  ) {
    const style = window.getComputedStyle(el);
    if (style.display === 'none' || style.visibility === 'hidden' || style.pointerEvents === 'none') {
      return true;
    }
  }

  return false;
}

export function isVisibleFocusableElement(el: unknown): boolean {
  const node = asElementLike(el);
  if (!node) return false;
  if (isElementDisabledOrHidden(node)) return false;

  const rect = node.getBoundingClientRect?.();
  if (!rect || rect.width <= 0 || rect.height <= 0) {
    return false;
  }
  return true;
}

/**
 * Lists all visible, enabled interactive elements inside `root` with a non-zero bounding box.
 */
export function listFocusableElements(root: ParentNode | Element | null | undefined): HTMLElement[] {
  if (!root || typeof (root as ParentNode).querySelectorAll !== 'function') {
    return [];
  }
  const raw = Array.from((root as ParentNode).querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR));
  const result: HTMLElement[] = [];
  for (const el of raw) {
    if (isVisibleFocusableElement(el)) {
      result.push(el);
    }
  }
  return result;
}

/**
 * Geometric 2D directional neighbor lookup for TUI arrow-key navigation.
 *
 * Prefers elements clearly ahead in the requested half-plane with a strong
 * alignment bonus along the cross axis, while gracefully falling back to the
 * nearest candidate in the half-plane so navigation flows smoothly across rows,
 * toolbars, cards, sidebars, and tabs.
 */
export function findSpatialNeighbor<T extends SpatialCandidate>(
  current: T,
  dir: NavDirection | ArrowKey,
  candidates: readonly T[],
): T | null {
  if (candidates.length === 0) return null;

  const direction = normalizeDirection(dir);
  const cur = current.getBoundingClientRect();
  if (cur.width <= 0 || cur.height <= 0) return null;

  const curCx = cur.left + cur.width / 2;
  const curCy = cur.top + cur.height / 2;
  const EDGE_EPS = 2;

  let best: T | null = null;
  let bestScore = Number.POSITIVE_INFINITY;

  for (const cand of candidates) {
    if (cand === current) continue;
    // Never jump out to an ancestor container wrapping the currently focused control.
    if (cand.contains?.(current)) continue;

    const r = cand.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) continue;

    const cx = r.left + r.width / 2;
    const cy = r.top + r.height / 2;

    let primaryDelta = 0;
    let strictAhead = false;
    let primaryGap = 0;
    let overlap = 0;
    let crossGap = 0;
    let centerCrossDist = 0;
    let makesEdgeProgress = false;

    switch (direction) {
      case 'down':
        primaryDelta = cy - curCy;
        makesEdgeProgress = r.bottom > cur.bottom - 0.5;
        strictAhead = r.top >= cur.bottom - EDGE_EPS;
        primaryGap = Math.max(0, r.top - cur.bottom);
        overlap = Math.min(cur.right, r.right) - Math.max(cur.left, r.left);
        crossGap = overlap > 0 ? 0 : Math.max(r.left - cur.right, cur.left - r.right, 0);
        centerCrossDist = Math.abs(cx - curCx);
        break;
      case 'up':
        primaryDelta = curCy - cy;
        makesEdgeProgress = r.top < cur.top + 0.5;
        strictAhead = r.bottom <= cur.top + EDGE_EPS;
        primaryGap = Math.max(0, cur.top - r.bottom);
        overlap = Math.min(cur.right, r.right) - Math.max(cur.left, r.left);
        crossGap = overlap > 0 ? 0 : Math.max(r.left - cur.right, cur.left - r.right, 0);
        centerCrossDist = Math.abs(cx - curCx);
        break;
      case 'right':
        primaryDelta = cx - curCx;
        makesEdgeProgress = r.right > cur.right - 0.5;
        strictAhead = r.left >= cur.right - EDGE_EPS;
        primaryGap = Math.max(0, r.left - cur.right);
        overlap = Math.min(cur.bottom, r.bottom) - Math.max(cur.top, r.top);
        crossGap = overlap > 0 ? 0 : Math.max(r.top - cur.bottom, cur.top - r.bottom, 0);
        centerCrossDist = Math.abs(cy - curCy);
        break;
      case 'left':
        primaryDelta = curCx - cx;
        makesEdgeProgress = r.left < cur.left + 0.5;
        strictAhead = r.right <= cur.left + EDGE_EPS;
        primaryGap = Math.max(0, cur.left - r.right);
        overlap = Math.min(cur.bottom, r.bottom) - Math.max(cur.top, r.top);
        crossGap = overlap > 0 ? 0 : Math.max(r.top - cur.bottom, cur.top - r.bottom, 0);
        centerCrossDist = Math.abs(cy - curCy);
        break;
    }

    if (primaryDelta <= 0.5 || !makesEdgeProgress) {
      continue;
    }

    const aligned = overlap > 0;
    const primaryDist = strictAhead ? primaryGap : primaryDelta;

    let score: number;
    if (aligned && strictAhead) {
      // Strong alignment preference along the requested axis.
      score = primaryDist + centerCrossDist * 0.25;
    } else if (aligned) {
      // Slightly overlapping on the primary axis but aligned on cross axis.
      score = primaryDist + centerCrossDist * 0.25 + 60;
    } else {
      // Smooth half-plane fallback when nothing is directly aligned in the lane.
      score =
        primaryDist +
        crossGap * 2.5 +
        centerCrossDist * 0.35 +
        (strictAhead ? 80 : 200);
    }

    if (score < bestScore) {
      bestScore = score;
      best = cand;
    }
  }

  return best;
}

/**
 * Clean wrap-around linear focus stepping helper (Tab / Shift+Tab).
 */
export function stepLinearFocus<T>(
  current: T | null,
  delta: 1 | -1,
  candidates: readonly T[],
): T | null {
  if (candidates.length === 0) return null;
  if (current === null) {
    return delta > 0 ? candidates[0] : candidates[candidates.length - 1];
  }
  const idx = candidates.indexOf(current);
  if (idx < 0) {
    return delta > 0 ? candidates[0] : candidates[candidates.length - 1];
  }
  return candidates[(idx + delta + candidates.length) % candidates.length];
}

function pickPreferredFocusTarget(candidates: readonly HTMLElement[]): HTMLElement | null {
  if (candidates.length === 0) return null;
  return (
    candidates.find((el) => el.hasAttribute?.('data-tui-autofocus')) ??
    candidates.find((el) => el.getAttribute?.('aria-selected') === 'true') ??
    candidates.find(
      (el) => el.classList?.contains('active') || el.classList?.contains('selected'),
    ) ??
    candidates[0]
  );
}

/**
 * Ensures an interactive element inside `scopeRoot` holds active focus.
 * If `document.activeElement` is null, body, documentElement, outside `scopeRoot`,
 * or no longer visible, automatically focuses the best active candidate inside `scopeRoot`.
 */
export function ensureVisibleActiveFocus(
  scopeRoot?: ParentNode | HTMLElement | null,
  doc: { activeElement: unknown; body?: unknown; documentElement?: unknown } | null = typeof document !==
  'undefined'
    ? document
    : null,
): HTMLElement | null {
  const scope =
    scopeRoot ??
    (typeof document !== 'undefined' ? (document.body as HTMLElement | null) : null);
  if (!scope) return null;

  const active = doc?.activeElement ?? null;
  const activeNode = asElementLike(active);
  const scopeContainsActive =
    active !== null &&
    active !== doc?.body &&
    active !== doc?.documentElement &&
    typeof (scope as Node).contains === 'function' &&
    (scope as Node).contains(active as Node);

  if (scopeContainsActive && activeNode && isVisibleFocusableElement(activeNode)) {
    return active as HTMLElement;
  }

  const candidates = listFocusableElements(scope);
  const best = pickPreferredFocusTarget(candidates);
  if (!best) return null;

  try {
    best.focus({ preventScroll: true });
  } catch {
    best.focus?.();
  }
  return best;
}

function hasNonEmptyTextSelection(): boolean {
  if (typeof window === 'undefined' || typeof window.getSelection !== 'function') {
    return false;
  }
  const sel = window.getSelection();
  return Boolean(sel && !sel.isCollapsed && sel.toString().trim().length > 0);
}

function resolveModalRoot(): HTMLElement | null {
  if (typeof document === 'undefined') return null;
  const dialogs = document.querySelectorAll<HTMLElement>('[aria-modal="true"], [role="dialog"]');
  for (let i = dialogs.length - 1; i >= 0; i--) {
    const dlg = dialogs[i];
    if (isVisibleFocusableElement(dlg)) {
      return dlg;
    }
  }
  return null;
}

/**
 * Installs document-level TUI arrow-key spatial navigation, active-focus
 * preservation on whitespace clicks, and persistent `data-tui-focus="true"`
 * highlighting. Returns a cleanup function.
 */
export function installGlobalTuiNavigation(opts: GlobalTuiNavOptions = {}): () => void {
  if (typeof document === 'undefined') {
    return () => {};
  }

  const docEl = document.documentElement;
  docEl.setAttribute('data-tui-focus', 'true');

  const resolveRoot = (): HTMLElement | null => {
    if (typeof opts.root === 'function') {
      return opts.root() ?? document.body;
    }
    return opts.root ?? document.body;
  };

  const resolveScope = (target?: EventTarget | null): HTMLElement | null => {
    const modal = resolveModalRoot();
    if (modal) return modal;

    if (target instanceof HTMLElement) {
      const nearestScope = target.closest<HTMLElement>(
        '[data-pane-id], [role="dialog"], [aria-modal="true"], aside, main, .shell',
      );
      if (nearestScope && isVisibleFocusableElement(nearestScope)) {
        return nearestScope;
      }
    }

    return opts.getActiveScope?.() ?? resolveRoot();
  };

  const onKeydown = (event: KeyboardEvent): void => {
    if (event.defaultPrevented) return;
    if (opts.isDisabled?.()) return;
    if (!isArrowKey(event.key)) return;
    if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;

    const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;

    if (active) {
      if (isTextEntryElement(active)) return;
      if (active.tagName === 'SELECT') return;
      if (active.closest('[data-tui-arrow-scope="trap"]')) return;
    }

    const searchRoot = resolveModalRoot() ?? resolveRoot();
    if (!searchRoot) return;

    if (
      !active ||
      active === document.body ||
      active === document.documentElement ||
      !searchRoot.contains(active)
    ) {
      const recovered = ensureVisibleActiveFocus(opts.getActiveScope?.() ?? searchRoot);
      if (recovered) {
        event.preventDefault();
        recovered.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
      }
      return;
    }

    const candidates = listFocusableElements(searchRoot);
    const next = findSpatialNeighbor(active, event.key, candidates);
    if (!next) return;

    event.preventDefault();
    try {
      next.focus({ preventScroll: true });
    } catch {
      next.focus();
    }
    next.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  };

  let recoveryQueued = false;
  const scheduleFocusRecovery = (target: EventTarget | null): void => {
    if (recoveryQueued) return;
    recoveryQueued = true;
    queueMicrotask(() => {
      recoveryQueued = false;
      if (opts.isDisabled?.()) return;
      if (hasNonEmptyTextSelection()) return;

      const active = document.activeElement;
      if (active && active !== document.body && active !== document.documentElement) {
        return;
      }
      const scope = resolveScope(target);
      ensureVisibleActiveFocus(scope);
    });
  };

  const onPointerUp = (event: PointerEvent): void => {
    if (event.button !== 0) return;
    scheduleFocusRecovery(event.target);
  };

  const onClick = (event: MouseEvent): void => {
    if (event.button !== 0) return;
    scheduleFocusRecovery(event.target);
  };

  document.addEventListener('keydown', onKeydown, false);
  document.addEventListener('pointerup', onPointerUp, false);
  document.addEventListener('click', onClick, false);

  // Ensure initial active focus highlight as soon as the shell mounts.
  queueMicrotask(() => {
    if (opts.isDisabled?.()) return;
    ensureVisibleActiveFocus(opts.getActiveScope?.() ?? resolveRoot());
  });

  return () => {
    document.removeEventListener('keydown', onKeydown, false);
    document.removeEventListener('pointerup', onPointerUp, false);
    document.removeEventListener('click', onClick, false);
    docEl.removeAttribute('data-tui-focus');
  };
}
