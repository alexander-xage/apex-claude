import { describe, expect, it, vi } from 'vitest';
import {
  ensureVisibleActiveFocus,
  findSpatialNeighbor,
  installGlobalTuiNavigation,
  isTextEntryElement,
  listFocusableElements,
  stepLinearFocus,
  type RectLike,
} from './tuiNav';

interface MockElement {
  id: string;
  tagName: string;
  type?: string;
  disabled?: boolean;
  hidden?: boolean;
  isContentEditable?: boolean;
  rect: RectLike;
  attrs: Record<string, string>;
  classes: Set<string>;
  closestMatches: Set<string>;
  children: MockElement[];
  focusCount: number;
  getBoundingClientRect(): RectLike;
  getAttribute(name: string): string | null;
  hasAttribute(name: string): boolean;
  closest(selector: string): MockElement | null;
  contains(other: unknown): boolean;
  querySelectorAll(selector: string): MockElement[];
  focus(): void;
  classList: { contains(name: string): boolean };
}

function makeRect(left: number, top: number, width: number, height: number): RectLike {
  return {
    left,
    top,
    right: left + width,
    bottom: top + height,
    width,
    height,
  };
}

function makeEl(
  id: string,
  rect: RectLike,
  opts: {
    tagName?: string;
    type?: string;
    disabled?: boolean;
    hidden?: boolean;
    isContentEditable?: boolean;
    attrs?: Record<string, string>;
    classes?: string[];
    closestMatches?: string[];
    children?: MockElement[];
  } = {},
): MockElement {
  const attrs = opts.attrs ?? {};
  const classes = new Set(opts.classes ?? []);
  const closestMatches = new Set(opts.closestMatches ?? []);
  const children = opts.children ?? [];

  const el: MockElement = {
    id,
    tagName: (opts.tagName ?? 'BUTTON').toUpperCase(),
    type: opts.type,
    disabled: opts.disabled,
    hidden: opts.hidden,
    isContentEditable: opts.isContentEditable,
    rect,
    attrs,
    classes,
    closestMatches,
    children,
    focusCount: 0,
    getBoundingClientRect() {
      return el.rect;
    },
    getAttribute(name: string) {
      return name in el.attrs ? el.attrs[name] : null;
    },
    hasAttribute(name: string) {
      return name in el.attrs;
    },
    closest(selector: string) {
      const parts = selector.split(',').map((s) => s.trim());
      for (const part of parts) {
        if (el.closestMatches.has(part)) return el;
      }
      return null;
    },
    contains(other: unknown) {
      if (other === el) return true;
      return el.children.some((c) => c.contains(other));
    },
    querySelectorAll() {
      const all: MockElement[] = [];
      const walk = (nodes: MockElement[]) => {
        for (const n of nodes) {
          all.push(n);
          walk(n.children);
        }
      };
      walk(el.children);
      return all;
    },
    focus() {
      el.focusCount += 1;
    },
    classList: {
      contains(name: string) {
        return classes.has(name);
      },
    },
  };
  return el;
}

describe('isTextEntryElement', () => {
  it('detects textareas, text-like inputs, contenteditable, and editor/native-arrow scopes', () => {
    const r = makeRect(0, 0, 100, 30);
    expect(isTextEntryElement(makeEl('ta', r, { tagName: 'textarea' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-default', r, { tagName: 'input' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-text', r, { tagName: 'input', type: 'text' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-search', r, { tagName: 'input', type: 'search' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-url', r, { tagName: 'input', type: 'url' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-email', r, { tagName: 'input', type: 'email' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-pw', r, { tagName: 'input', type: 'password' }))).toBe(true);
    expect(isTextEntryElement(makeEl('in-num', r, { tagName: 'input', type: 'number' }))).toBe(true);
    expect(
      isTextEntryElement(makeEl('ce', r, { tagName: 'div', attrs: { contenteditable: 'true' } })),
    ).toBe(true);
    expect(isTextEntryElement(makeEl('ce-prop', r, { tagName: 'div', isContentEditable: true }))).toBe(
      true,
    );
    expect(
      isTextEntryElement(makeEl('cm', r, { tagName: 'div', closestMatches: ['.cm-editor'] })),
    ).toBe(true);
    expect(
      isTextEntryElement(
        makeEl('native', r, { tagName: 'div', closestMatches: ['[data-tui-native-arrows]'] }),
      ),
    ).toBe(true);
  });

  it('returns false for buttons, non-text inputs, selects, and nullish values', () => {
    const r = makeRect(0, 0, 100, 30);
    expect(isTextEntryElement(makeEl('btn', r, { tagName: 'button' }))).toBe(false);
    expect(isTextEntryElement(makeEl('chk', r, { tagName: 'input', type: 'checkbox' }))).toBe(false);
    expect(isTextEntryElement(makeEl('rad', r, { tagName: 'input', type: 'radio' }))).toBe(false);
    expect(isTextEntryElement(makeEl('sub', r, { tagName: 'input', type: 'submit' }))).toBe(false);
    expect(isTextEntryElement(makeEl('sel', r, { tagName: 'select' }))).toBe(false);
    expect(isTextEntryElement(null)).toBe(false);
    expect(isTextEntryElement(undefined)).toBe(false);
  });
});

describe('findSpatialNeighbor', () => {
  it('navigates cleanly in all 4 directions across a 2x2 grid', () => {
    const a = makeEl('A', makeRect(0, 0, 100, 32));
    const b = makeEl('B', makeRect(120, 0, 100, 32));
    const c = makeEl('C', makeRect(0, 48, 100, 32));
    const d = makeEl('D', makeRect(120, 48, 100, 32));
    const all = [a, b, c, d];

    expect(findSpatialNeighbor(a, 'ArrowRight', all)).toBe(b);
    expect(findSpatialNeighbor(a, 'ArrowDown', all)).toBe(c);
    expect(findSpatialNeighbor(a, 'ArrowLeft', all)).toBeNull();
    expect(findSpatialNeighbor(a, 'ArrowUp', all)).toBeNull();

    expect(findSpatialNeighbor(d, 'ArrowLeft', all)).toBe(c);
    expect(findSpatialNeighbor(d, 'ArrowUp', all)).toBe(b);
    expect(findSpatialNeighbor(d, 'ArrowRight', all)).toBeNull();
    expect(findSpatialNeighbor(d, 'ArrowDown', all)).toBeNull();

    // Also supports plain directional labels.
    expect(findSpatialNeighbor(b, 'down', all)).toBe(d);
    expect(findSpatialNeighbor(c, 'right', all)).toBe(d);
  });

  it('walks across a horizontal toolbar and drops cleanly into a wide pane below', () => {
    const t1 = makeEl('t1', makeRect(10, 10, 40, 24));
    const t2 = makeEl('t2', makeRect(56, 10, 40, 24));
    const t3 = makeEl('t3', makeRect(102, 10, 40, 24));
    const prompt = makeEl('prompt', makeRect(10, 56, 380, 60));
    const cardLeft = makeEl('cardLeft', makeRect(10, 136, 180, 36));
    const cardRight = makeEl('cardRight', makeRect(210, 136, 180, 36));
    const all = [t1, t2, t3, prompt, cardLeft, cardRight];

    expect(findSpatialNeighbor(t1, 'ArrowRight', all)).toBe(t2);
    expect(findSpatialNeighbor(t2, 'ArrowRight', all)).toBe(t3);
    expect(findSpatialNeighbor(t2, 'ArrowDown', all)).toBe(prompt);
    expect(findSpatialNeighbor(prompt, 'ArrowUp', all)).toBe(t3);
    // Symmetric tie below wide prompt favors first (leftmost) aligned card.
    expect(findSpatialNeighbor(prompt, 'ArrowDown', all)).toBe(cardLeft);
    expect(findSpatialNeighbor(cardLeft, 'ArrowRight', all)).toBe(cardRight);
  });

  it('jumps seamlessly from sidebar into nearest main-pane control (aligned and half-plane fallback)', () => {
    const sideItem = makeEl('side', makeRect(10, 200, 180, 28));
    const paneTop = makeEl('paneTop', makeRect(240, 80, 320, 28));
    const paneMid = makeEl('paneMid', makeRect(240, 212, 320, 28));
    const paneBot = makeEl('paneBot', makeRect(240, 310, 320, 28));

    // Aligned row wins when vertically overlapping.
    expect(findSpatialNeighbor(sideItem, 'ArrowRight', [sideItem, paneTop, paneMid, paneBot])).toBe(
      paneMid,
    );

    // Smooth fallback to closest vertical neighbor when nothing strictly overlaps vertically.
    const paneNear = makeEl('paneNear', makeRect(240, 255, 320, 28));
    expect(findSpatialNeighbor(sideItem, 'ArrowRight', [sideItem, paneTop, paneNear, paneBot])).toBe(
      paneNear,
    );
  });

  it('ignores enclosing ancestor containers and zero-sized hidden candidates', () => {
    const row1 = makeEl('row1', makeRect(10, 50, 200, 26));
    const row2 = makeEl('row2', makeRect(10, 80, 200, 26));
    const hiddenRow = makeEl('hidden', makeRect(10, 65, 0, 0));
    const listbox = makeEl('listbox', makeRect(0, 40, 220, 300), {
      tagName: 'div',
      children: [row1, row2, hiddenRow],
    });

    expect(findSpatialNeighbor(row1, 'ArrowDown', [listbox, row1, hiddenRow, row2])).toBe(row2);
  });
});

describe('stepLinearFocus', () => {
  it('wraps cleanly forward and backward across candidates', () => {
    const items = ['a', 'b', 'c'];
    expect(stepLinearFocus('a', 1, items)).toBe('b');
    expect(stepLinearFocus('c', 1, items)).toBe('a');
    expect(stepLinearFocus('a', -1, items)).toBe('c');
    expect(stepLinearFocus(null, 1, items)).toBe('a');
    expect(stepLinearFocus(null, -1, items)).toBe('c');
    expect(stepLinearFocus('missing', 1, items)).toBe('a');
    expect(stepLinearFocus('a', 1, [])).toBeNull();
  });
});

describe('listFocusableElements & ensureVisibleActiveFocus', () => {
  it('filters out disabled, hidden, inert, and zero-area controls', () => {
    const good = makeEl('good', makeRect(0, 0, 80, 24));
    const disabledBtn = makeEl('disabled', makeRect(0, 30, 80, 24), { disabled: true });
    const ariaDisabled = makeEl('aria-dis', makeRect(0, 60, 80, 24), {
      attrs: { 'aria-disabled': 'true' },
    });
    const zeroRect = makeEl('zero', makeRect(0, 90, 0, 24));
    const hiddenInput = makeEl('hid', makeRect(0, 120, 80, 24), {
      tagName: 'input',
      type: 'hidden',
    });
    const insideAriaHidden = makeEl('in-hidden', makeRect(0, 150, 80, 24), {
      closestMatches: ['[aria-hidden="true"]'],
    });

    const root = makeEl('root', makeRect(0, 0, 800, 600), {
      tagName: 'div',
      children: [good, disabledBtn, ariaDisabled, zeroRect, hiddenInput, insideAriaHidden],
    });

    const list = listFocusableElements(root as unknown as ParentNode);
    expect(list).toEqual([good]);
  });

  it('prefers data-tui-autofocus, then aria-selected, then .active, then first visible control', () => {
    const first = makeEl('first', makeRect(0, 0, 80, 24));
    const activeCls = makeEl('active', makeRect(0, 30, 80, 24), { classes: ['active'] });
    const selected = makeEl('selected', makeRect(0, 60, 80, 24), {
      attrs: { 'aria-selected': 'true' },
    });
    const auto = makeEl('auto', makeRect(0, 90, 80, 24), {
      attrs: { 'data-tui-autofocus': '' },
    });

    const body = makeEl('body', makeRect(0, 0, 1000, 800), { tagName: 'body' });

    const rootAll = makeEl('r1', makeRect(0, 0, 800, 600), {
      tagName: 'div',
      children: [first, activeCls, selected, auto],
    });
    expect(
      ensureVisibleActiveFocus(rootAll as unknown as HTMLElement, { activeElement: body, body }),
    ).toBe(auto);
    expect(auto.focusCount).toBe(1);

    const rootNoAuto = makeEl('r2', makeRect(0, 0, 800, 600), {
      tagName: 'div',
      children: [first, activeCls, selected],
    });
    expect(
      ensureVisibleActiveFocus(rootNoAuto as unknown as HTMLElement, { activeElement: null, body }),
    ).toBe(selected);
    expect(selected.focusCount).toBe(1);

    const rootActiveOnly = makeEl('r3', makeRect(0, 0, 800, 600), {
      tagName: 'div',
      children: [first, activeCls],
    });
    expect(
      ensureVisibleActiveFocus(rootActiveOnly as unknown as HTMLElement, {
        activeElement: body,
        body,
      }),
    ).toBe(activeCls);
    expect(activeCls.focusCount).toBe(1);

    const rootPlain = makeEl('r4', makeRect(0, 0, 800, 600), {
      tagName: 'div',
      children: [first],
    });
    expect(
      ensureVisibleActiveFocus(rootPlain as unknown as HTMLElement, { activeElement: body, body }),
    ).toBe(first);
    expect(first.focusCount).toBe(1);
  });

  it('preserves focus when a visible interactive element inside scope already has focus, and recovers when outside or hidden', () => {
    const body = makeEl('body', makeRect(0, 0, 1000, 800), { tagName: 'body' });
    const a = makeEl('a', makeRect(0, 0, 80, 24));
    const b = makeEl('b', makeRect(0, 30, 80, 24));
    const outside = makeEl('outside', makeRect(500, 0, 80, 24));
    const hiddenFocused = makeEl('hiddenFocused', makeRect(0, 0, 0, 0));
    const focusSpy = vi.spyOn(a, 'focus');

    const scope = makeEl('scope', makeRect(0, 0, 400, 600), {
      tagName: 'div',
      children: [a, b, hiddenFocused],
    });

    // Already focused visible child -> preserved, no extra focus() call.
    expect(
      ensureVisibleActiveFocus(scope as unknown as HTMLElement, { activeElement: b, body }),
    ).toBe(b);
    expect(focusSpy).not.toHaveBeenCalled();

    // Active element outside scope -> recovers to `a`.
    expect(
      ensureVisibleActiveFocus(scope as unknown as HTMLElement, { activeElement: outside, body }),
    ).toBe(a);
    expect(focusSpy).toHaveBeenCalledTimes(1);

    // Active element hidden (0x0 rect) -> recovers to `a`.
    expect(
      ensureVisibleActiveFocus(scope as unknown as HTMLElement, {
        activeElement: hiddenFocused,
        body,
      }),
    ).toBe(a);
    expect(focusSpy).toHaveBeenCalledTimes(2);
  });

  it('installGlobalTuiNavigation is SSR/headless-safe when document is absent', () => {
    const cleanup = installGlobalTuiNavigation();
    expect(typeof cleanup).toBe('function');
    expect(() => cleanup()).not.toThrow();
  });
});
