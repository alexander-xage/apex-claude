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
    const pad = 6;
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
    role="menu"
    tabindex="-1"
    style={`left:${left}px;top:${top}px;`}
    oncontextmenu={(e) => e.preventDefault()}
  >
    {#each menu.items as item, idx (idx)}
      {#if item.kind === 'separator'}
        <div class="ctx-sep" role="separator"></div>
      {:else}
        <button
          type="button"
          class="ctx-item"
          class:danger={item.danger}
          class:active={idx === activeIndex}
          role="menuitem"
          disabled={item.disabled}
          onpointerenter={() => (activeIndex = idx)}
          onclick={() => invokeItem(item)}
        >
          <span class="ctx-label">{item.label}</span>
          {#if item.shortcut}
            <span class="ctx-shortcut">{item.shortcut}</span>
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
    min-width: 190px;
    max-width: 280px;
    padding: 4px;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    box-shadow: 0 10px 28px rgba(0, 0, 0, 0.45);
    display: flex;
    flex-direction: column;
    gap: 1px;
    font-size: 12px;
    user-select: none;
  }

  .ctx-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    width: 100%;
    padding: 5px 9px;
    border: none;
    background: transparent;
    color: var(--fg);
    font-size: 12px;
    font-family: inherit;
    text-align: left;
    cursor: pointer;
  }

  .ctx-item:hover:not(:disabled),
  .ctx-item.active:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    color: var(--fg);
  }

  .ctx-item.danger {
    color: var(--err);
  }

  .ctx-item.danger:hover:not(:disabled),
  .ctx-item.danger.active:not(:disabled) {
    background: color-mix(in srgb, var(--err) 16%, transparent);
    color: var(--err);
  }

  .ctx-item:disabled {
    color: var(--fg-dim);
    opacity: 0.5;
    cursor: default;
  }

  .ctx-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ctx-shortcut {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .ctx-sep {
    height: 1px;
    margin: 3px 6px;
    background: var(--border);
  }
</style>
