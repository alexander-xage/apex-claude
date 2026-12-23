<script lang="ts">
  import {
    closeContextMenu,
    subscribeContextMenu,
    type ContextMenuItem,
    type ContextMenuState,
  } from './contextMenu';

  let menu = $state<ContextMenuState>({ open: false, x: 0, y: 0, items: [] });
  let menuEl = $state<HTMLDivElement | null>(null);
  let left = $state(0);
  let top = $state(0);
  let activeIndex = $state(-1);

  $effect(() => {
    return subscribeContextMenu((next) => {
      menu = next;
      if (next.open) {
        left = next.x;
        top = next.y;
        activeIndex = -1;
      }
    });
  });

  // Clamp position within the viewport once mounted/resized.
  $effect(() => {
    if (!menu.open || !menuEl) return;
    const rect = menuEl.getBoundingClientRect();
    const pad = 8;
    const maxX = Math.max(pad, window.innerWidth - rect.width - pad);
    const maxY = Math.max(pad, window.innerHeight - rect.height - pad);
    left = Math.max(pad, Math.min(menu.x, maxX));
    top = Math.max(pad, Math.min(menu.y, maxY));
  });

  function selectableIndices(): number[] {
    const out: number[] = [];
    for (let i = 0; i < menu.items.length; i++) {
      const it = menu.items[i];
      if (it.kind !== 'separator' && !it.disabled) {
        out.push(i);
      }
    }
    return out;
  }

  function invokeItem(item: ContextMenuItem): void {
    if (item.kind === 'separator' || item.disabled) return;
    closeContextMenu();
    item.action();
  }

  $effect(() => {
    if (!menu.open) return;

    const onPointerDown = (e: PointerEvent): void => {
      if (menuEl && e.target instanceof Node && menuEl.contains(e.target)) {
        return;
      }
      closeContextMenu();
    };
    const onKeyDown = (e: KeyboardEvent): void => {
      if (e.key === 'Escape') {
        e.preventDefault();
        closeContextMenu();
        return;
      }
      const indices = selectableIndices();
      if (indices.length === 0) return;
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        const curPos = indices.indexOf(activeIndex);
        activeIndex = indices[(curPos + 1) % indices.length];
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        const curPos = indices.indexOf(activeIndex);
        activeIndex = indices[(curPos - 1 + indices.length) % indices.length];
      } else if (e.key === 'Home') {
        e.preventDefault();
        activeIndex = indices[0];
      } else if (e.key === 'End') {
        e.preventDefault();
        activeIndex = indices[indices.length - 1];
      } else if (e.key === 'Enter' && activeIndex >= 0) {
        e.preventDefault();
        const item = menu.items[activeIndex];
        if (item) invokeItem(item);
      }
    };
    const onDismiss = (): void => closeContextMenu();

    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('keydown', onKeyDown, true);
    window.addEventListener('blur', onDismiss);
    window.addEventListener('resize', onDismiss);
    window.addEventListener('wheel', onDismiss, { passive: true });
    return () => {
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('keydown', onKeyDown, true);
      window.removeEventListener('blur', onDismiss);
      window.removeEventListener('resize', onDismiss);
      window.removeEventListener('wheel', onDismiss);
    };
  });
</script>

{#if menu.open}
  <div
    bind:this={menuEl}
    class="ctx-menu"
    data-slot="context-menu"
    data-state="open"
    role="menu"
    tabindex="-1"
    style={`left:${left}px;top:${top}px;`}
    oncontextmenu={(e) => e.preventDefault()}
  >
    {#each menu.items as item, idx (idx)}
      {#if item.kind === 'separator'}
        <div class="ctx-sep" data-slot="context-menu-separator" role="separator"></div>
      {:else}
        <button
          type="button"
          class="ctx-item"
          class:danger={item.danger}
          class:active={idx === activeIndex}
          data-slot="context-menu-item"
          data-highlighted={idx === activeIndex ? '' : undefined}
          role="menuitem"
          disabled={item.disabled}
          onpointerenter={() => (activeIndex = idx)}
          onclick={() => invokeItem(item)}
        >
          <span class="ctx-label">{item.label}</span>
          {#if item.shortcut}
            <kbd class="ctx-shortcut">{item.shortcut}</kbd>
          {/if}
        </button>
      {/if}
    {/each}
  </div>
{/if}

<style>
  .ctx-menu {
    position: fixed;
    z-index: 9999;
    min-width: 196px;
    max-width: 288px;
    padding: 4px;
    background: color-mix(in srgb, var(--bg-surface) 94%, transparent);
    backdrop-filter: blur(14px);
    -webkit-backdrop-filter: blur(14px);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-md);
    display: flex;
    flex-direction: column;
    gap: 1px;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    user-select: none;
    overscroll-behavior: contain;
    transform-origin: top left;
    animation: ctx-in var(--dur-fast) var(--ease-out);
  }

  @keyframes ctx-in {
    from {
      opacity: 0;
      transform: scale(0.97);
    }
    to {
      opacity: 1;
      transform: scale(1);
    }
  }

  .ctx-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 18px;
    width: 100%;
    padding: 6px 10px;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--fg);
    font-size: 12.5px;
    font-weight: 450;
    line-height: 1.3;
    font-family: inherit;
    text-align: left;
    cursor: pointer;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .ctx-item:hover:not(:disabled),
  .ctx-item.active:not(:disabled) {
    background: var(--accent-soft);
    color: var(--fg);
  }

  .ctx-item.danger {
    color: var(--err);
  }

  .ctx-item.danger:hover:not(:disabled),
  .ctx-item.danger.active:not(:disabled) {
    background: var(--err-soft);
    color: var(--err);
  }

  .ctx-item:disabled {
    color: var(--fg-dim);
    opacity: 0.45;
    cursor: default;
  }

  .ctx-label {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ctx-shortcut {
    color: var(--fg-dim);
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .ctx-item:hover:not(:disabled) .ctx-shortcut,
  .ctx-item.active:not(:disabled) .ctx-shortcut {
    color: var(--fg-muted);
  }

  .ctx-sep {
    height: 1px;
    margin: 4px 6px;
    background: var(--border-subtle);
  }
</style>
