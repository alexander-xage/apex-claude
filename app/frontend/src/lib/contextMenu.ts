export type ContextMenuItem =
  | {
      kind?: 'item';
      label: string;
      shortcut?: string;
      danger?: boolean;
      disabled?: boolean;
      action: () => void;
    }
  | {
      kind: 'separator';
    };

export interface ContextMenuState {
  open: boolean;
  x: number;
  y: number;
  items: ContextMenuItem[];
}

type Listener = (state: ContextMenuState) => void;

const EMPTY_STATE: ContextMenuState = {
  open: false,
  x: 0,
  y: 0,
  items: [],
};

let currentState: ContextMenuState = EMPTY_STATE;
const listeners = new Set<Listener>();

function emit(): void {
  for (const fn of listeners) {
    fn(currentState);
  }
}

export function subscribeContextMenu(fn: Listener): () => void {
  listeners.add(fn);
  fn(currentState);
  return () => {
    listeners.delete(fn);
  };
}

export function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  return target.isContentEditable;
}

export function copyText(text: string): void {
  if (!text) return;
  try {
    void navigator.clipboard?.writeText(text);
  } catch {
    // Ignore clipboard errors in non-secure / headless contexts.
  }
}

function compactItems(items: ContextMenuItem[]): ContextMenuItem[] {
  const out: ContextMenuItem[] = [];
  for (const item of items) {
    if (item.kind === 'separator') {
      if (out.length === 0 || out[out.length - 1].kind === 'separator') {
        continue;
      }
      out.push(item);
    } else {
      out.push(item);
    }
  }
  while (out.length > 0 && out[out.length - 1].kind === 'separator') {
    out.pop();
  }
  return out;
}

export function openContextMenu(event: MouseEvent, items: ContextMenuItem[]): void {
  const compacted = compactItems(items);
  if (compacted.length === 0) return;
  event.preventDefault();
  event.stopPropagation();
  currentState = {
    open: true,
    x: event.clientX,
    y: event.clientY,
    items: compacted,
  };
  emit();
}

export function closeContextMenu(): void {
  if (!currentState.open) return;
  currentState = EMPTY_STATE;
  emit();
}
