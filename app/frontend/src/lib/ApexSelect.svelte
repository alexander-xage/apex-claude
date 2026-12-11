<script lang="ts">
  export interface ApexSelectOption {
    value: string;
    label: string;
    detail?: string;
    disabled?: boolean;
  }

  interface Props {
    value?: string;
    options: readonly ApexSelectOption[];
    placeholder?: string;
    ariaLabel: string;
    disabled?: boolean;
    compact?: boolean;
    fullWidth?: boolean;
    onChange?: (value: string) => void;
  }

  let {
    value = $bindable(''),
    options,
    placeholder = 'Select…',
    ariaLabel,
    disabled = false,
    compact = false,
    fullWidth = false,
    onChange,
  }: Props = $props();

  let open = $state(false);
  let activeIndex = $state(-1);
  let openUp = $state(false);
  let rootEl = $state<HTMLDivElement | null>(null);
  let triggerEl = $state<HTMLButtonElement | null>(null);
  let listEl = $state<HTMLDivElement | null>(null);

  let selectedOption = $derived(options.find((o) => o.value === value) ?? null);
  let displayLabel = $derived(selectedOption?.label ?? placeholder);

  function enabledIndices(): number[] {
    const out: number[] = [];
    for (let i = 0; i < options.length; i++) {
      if (!options[i].disabled) out.push(i);
    }
    return out;
  }

  function openMenu(initialIndex?: number): void {
    if (disabled || options.length === 0) return;
    if (triggerEl) {
      const rect = triggerEl.getBoundingClientRect();
      openUp = window.innerHeight - rect.bottom < 220 && rect.top > 180;
    }
    const indices = enabledIndices();
    if (indices.length === 0) return;
    if (initialIndex !== undefined && indices.includes(initialIndex)) {
      activeIndex = initialIndex;
    } else {
      const curIdx = options.findIndex((o) => o.value === value && !o.disabled);
      activeIndex = curIdx >= 0 ? curIdx : indices[0];
    }
    open = true;
  }

  function closeMenu(returnFocus = true): void {
    if (!open) return;
    open = false;
    activeIndex = -1;
    if (returnFocus) {
      triggerEl?.focus();
    }
  }

  function selectOption(opt: ApexSelectOption): void {
    if (opt.disabled) return;
    value = opt.value;
    onChange?.(opt.value);
    closeMenu(true);
  }

  function moveActive(delta: 1 | -1): void {
    const indices = enabledIndices();
    if (indices.length === 0) return;
    const pos = indices.indexOf(activeIndex);
    const nextPos = pos < 0 ? 0 : (pos + delta + indices.length) % indices.length;
    activeIndex = indices[nextPos];
    scrollActiveIntoView();
  }

  function scrollActiveIntoView(): void {
    requestAnimationFrame(() => {
      const el = listEl?.querySelector<HTMLElement>(`[data-opt-idx="${activeIndex}"]`);
      el?.scrollIntoView({ block: 'nearest' });
    });
  }

  function handleTriggerKeydown(event: KeyboardEvent): void {
    if (disabled) return;
    if (!open) {
      if (event.key === 'Enter' || event.key === ' ' || event.key === 'ArrowDown') {
        event.preventDefault();
        openMenu();
      } else if (event.key === 'ArrowUp') {
        event.preventDefault();
        const indices = enabledIndices();
        openMenu(indices[indices.length - 1]);
      }
      return;
    }

    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      closeMenu(true);
    } else if (event.key === 'Tab') {
      closeMenu(false);
    } else if (event.key === 'ArrowDown') {
      event.preventDefault();
      event.stopPropagation();
      moveActive(1);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      event.stopPropagation();
      moveActive(-1);
    } else if (event.key === 'Home') {
      event.preventDefault();
      event.stopPropagation();
      const indices = enabledIndices();
      if (indices.length > 0) {
        activeIndex = indices[0];
        scrollActiveIntoView();
      }
    } else if (event.key === 'End') {
      event.preventDefault();
      event.stopPropagation();
      const indices = enabledIndices();
      if (indices.length > 0) {
        activeIndex = indices[indices.length - 1];
        scrollActiveIntoView();
      }
    } else if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      event.stopPropagation();
      const opt = options[activeIndex];
      if (opt && !opt.disabled) {
        selectOption(opt);
      }
    } else if (event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey) {
      const ch = event.key.toLowerCase();
      const start = activeIndex >= 0 ? activeIndex + 1 : 0;
      for (let off = 0; off < options.length; off++) {
        const idx = (start + off) % options.length;
        const o = options[idx];
        if (!o.disabled && o.label.toLowerCase().startsWith(ch)) {
          activeIndex = idx;
          scrollActiveIntoView();
          break;
        }
      }
    }
  }

  $effect(() => {
    if (!open) return;
    const onPointerDown = (e: PointerEvent): void => {
      if (rootEl && e.target instanceof Node && rootEl.contains(e.target)) return;
      closeMenu(false);
    };
    const onWindowBlur = (): void => closeMenu(false);
    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('blur', onWindowBlur);
    return () => {
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('blur', onWindowBlur);
    };
  });
</script>

<div class="apex-select" class:compact class:full-width={fullWidth} class:open bind:this={rootEl}>
  <button
    type="button"
    bind:this={triggerEl}
    class="apex-select-trigger"
    aria-label={ariaLabel}
    aria-haspopup="listbox"
    aria-expanded={open}
    {disabled}
    onclick={() => (open ? closeMenu(true) : openMenu())}
    onkeydown={handleTriggerKeydown}
  >
    <span class="apex-select-label truncate">{displayLabel}</span>
    <span class="apex-select-caret" aria-hidden="true">{open ? '▴' : '▾'}</span>
  </button>

  {#if open}
    <div
      bind:this={listEl}
      class="apex-select-menu"
      class:open-up={openUp}
      role="listbox"
      aria-label={ariaLabel}
    >
      {#each options as opt, idx (opt.value)}
        {@const isSelected = opt.value === value}
        {@const isActive = idx === activeIndex}
        <button
          type="button"
          class="apex-select-option"
          class:selected={isSelected}
          class:active={isActive}
          role="option"
          aria-selected={isSelected}
          data-opt-idx={idx}
          disabled={opt.disabled}
          tabindex="-1"
          onmouseenter={() => (activeIndex = idx)}
          onclick={() => selectOption(opt)}
        >
          <span class="opt-mark" aria-hidden="true">{isSelected ? '●' : ' '}</span>
          <span class="opt-label truncate">{opt.label}</span>
          {#if opt.detail}
            <span class="opt-detail truncate">{opt.detail}</span>
          {/if}
        </button>
      {/each}
    </div>
  {/if}
</div>

<style>
  .apex-select {
    position: relative;
    display: inline-flex;
    min-width: 0;
    max-width: 100%;
  }

  .apex-select.full-width {
    display: flex;
    width: 100%;
  }

  .apex-select-trigger {
    display: inline-flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    width: 100%;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 3px 8px;
    font: inherit;
    font-size: 0.9em;
    line-height: 1.3;
    text-align: left;
    cursor: pointer;
  }

  .apex-select.compact .apex-select-trigger {
    padding: 2px 7px;
    font-size: 0.85em;
  }

  .apex-select-trigger:hover:not(:disabled),
  .apex-select.open .apex-select-trigger {
    border-color: var(--accent);
    background: var(--bg-hover);
  }

  .apex-select-label {
    flex: 1 1 auto;
    min-width: 0;
  }

  .apex-select-caret {
    flex-shrink: 0;
    color: var(--fg-dim);
    font-size: 0.85em;
  }

  .apex-select-menu {
    position: absolute;
    left: 0;
    top: calc(100% + 2px);
    min-width: 100%;
    max-width: 340px;
    max-height: 240px;
    overflow-y: auto;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.45);
    padding: 3px;
    display: flex;
    flex-direction: column;
    gap: 1px;
    z-index: 60;
  }

  .apex-select-menu.open-up {
    top: auto;
    bottom: calc(100% + 2px);
  }

  .apex-select-option {
    display: flex;
    align-items: center;
    gap: 6px;
    width: 100%;
    padding: 4px 8px;
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg);
    font: inherit;
    font-size: 0.88em;
    text-align: left;
    cursor: pointer;
  }

  .apex-select-option.active,
  .apex-select-option:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .apex-select-option.selected {
    color: var(--accent);
  }

  .opt-mark {
    width: 10px;
    flex-shrink: 0;
    color: var(--accent);
    font-size: 0.8em;
  }

  .opt-label {
    flex: 1 1 auto;
    min-width: 0;
  }

  .opt-detail {
    flex-shrink: 0;
    max-width: 120px;
    color: var(--fg-dim);
    font-size: 0.85em;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
