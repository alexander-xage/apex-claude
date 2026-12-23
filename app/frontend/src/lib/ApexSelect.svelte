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

  const menuId = $props.id();

  let open = $state(false);
  let activeIndex = $state(-1);
  let openUp = $state(false);
  let rootEl = $state<HTMLDivElement | null>(null);
  let triggerEl = $state<HTMLButtonElement | null>(null);
  let listEl = $state<HTMLDivElement | null>(null);

  let selectedOption = $derived(options.find((o) => o.value === value) ?? null);
  let displayLabel = $derived(selectedOption?.label ?? placeholder);
  let isPlaceholder = $derived(selectedOption === null);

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

<div
  class="apex-select"
  class:compact
  class:full-width={fullWidth}
  class:open
  data-slot="select"
  data-state={open ? 'open' : 'closed'}
  data-disabled={disabled ? '' : undefined}
  data-tui-arrow-scope={open ? 'trap' : undefined}
  bind:this={rootEl}
>
  <button
    type="button"
    role="combobox"
    bind:this={triggerEl}
    class="apex-select-trigger"
    class:is-placeholder={isPlaceholder}
    data-slot="select-trigger"
    data-state={open ? 'open' : 'closed'}
    aria-label={ariaLabel}
    aria-haspopup="listbox"
    aria-expanded={open}
    aria-controls={menuId}
    aria-activedescendant={open && activeIndex >= 0 ? `${menuId}-opt-${activeIndex}` : undefined}
    {disabled}
    onclick={() => (open ? closeMenu(true) : openMenu())}
    onkeydown={handleTriggerKeydown}
  >
    <span class="apex-select-label truncate">{displayLabel}</span>
    <span class="apex-select-caret" class:rotated={open} aria-hidden="true">
      <svg width="12" height="12" viewBox="0 0 12 12" fill="none">
        <path
          d="M3 4.5L6 7.5L9 4.5"
          stroke="currentColor"
          stroke-width="1.4"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </svg>
    </span>
  </button>

  {#if open}
    <div
      id={menuId}
      bind:this={listEl}
      class="apex-select-menu"
      class:open-up={openUp}
      data-slot="select-content"
      data-side={openUp ? 'top' : 'bottom'}
      role="listbox"
      aria-label={ariaLabel}
    >
      {#each options as opt, idx (opt.value)}
        {@const isSelected = opt.value === value}
        {@const isActive = idx === activeIndex}
        <button
          id={`${menuId}-opt-${idx}`}
          type="button"
          class="apex-select-option"
          class:selected={isSelected}
          class:active={isActive}
          data-slot="select-item"
          data-state={isSelected ? 'checked' : 'unchecked'}
          data-highlighted={isActive ? '' : undefined}
          role="option"
          aria-selected={isSelected}
          data-opt-idx={idx}
          disabled={opt.disabled}
          tabindex="-1"
          onmouseenter={() => (activeIndex = idx)}
          onclick={() => selectOption(opt)}
        >
          <span class="opt-mark" aria-hidden="true">
            {#if isSelected}
              <svg width="12" height="12" viewBox="0 0 12 12" fill="none">
                <path
                  d="M2.5 6.2L4.9 8.6L9.5 3.6"
                  stroke="currentColor"
                  stroke-width="1.5"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                />
              </svg>
            {/if}
          </span>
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
    background: var(--bg-subtle);
    color: var(--fg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: 5px 9px;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: 450;
    line-height: 1.35;
    text-align: left;
    cursor: pointer;
    box-shadow: var(--shadow-xs);
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out),
      box-shadow var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .apex-select-trigger.is-placeholder {
    color: var(--fg-muted);
  }

  .apex-select.compact .apex-select-trigger {
    padding: 3px 8px;
    font-size: var(--text-xs);
    gap: 5px;
  }

  .apex-select-trigger:hover:not(:disabled) {
    border-color: var(--border-strong);
    background: var(--bg-hover);
  }

  .apex-select.open .apex-select-trigger {
    border-color: var(--accent);
    background: var(--bg-surface);
    box-shadow: var(--ring);
  }

  .apex-select-label {
    flex: 1 1 auto;
    min-width: 0;
  }

  .apex-select-caret {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--fg-dim);
    transition:
      transform var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .apex-select-trigger:hover:not(:disabled) .apex-select-caret,
  .apex-select.open .apex-select-caret {
    color: var(--fg-muted);
  }

  .apex-select-caret.rotated {
    transform: rotate(180deg);
  }

  .apex-select-menu {
    position: absolute;
    left: 0;
    top: calc(100% + 4px);
    min-width: 100%;
    max-width: 340px;
    max-height: 256px;
    overflow-y: auto;
    overscroll-behavior: contain;
    background: var(--bg-surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-md);
    padding: 4px;
    display: flex;
    flex-direction: column;
    gap: 1px;
    z-index: 60;
    transform-origin: top center;
    animation: select-in var(--dur-fast) var(--ease-out);
  }

  .apex-select-menu.open-up {
    top: auto;
    bottom: calc(100% + 4px);
    transform-origin: bottom center;
    animation-name: select-in-up;
  }

  @keyframes select-in {
    from {
      opacity: 0;
      transform: translateY(-4px) scale(0.985);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  @keyframes select-in-up {
    from {
      opacity: 0;
      transform: translateY(4px) scale(0.985);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  .apex-select-option {
    display: flex;
    align-items: center;
    gap: 7px;
    width: 100%;
    padding: 6px 8px;
    background: transparent;
    border: 1px solid transparent;
    border-radius: var(--radius-xs);
    color: var(--fg);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: 450;
    line-height: 1.3;
    text-align: left;
    cursor: pointer;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .apex-select-option.active,
  .apex-select-option:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .apex-select-option.selected {
    color: var(--fg);
    font-weight: 500;
  }

  .apex-select-option.selected.active,
  .apex-select-option.selected:hover:not(:disabled) {
    background: var(--accent-soft);
  }

  .apex-select-option:disabled {
    color: var(--fg-dim);
    opacity: 0.45;
  }

  .opt-mark {
    width: 14px;
    height: 14px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--accent);
  }

  .opt-label {
    flex: 1 1 auto;
    min-width: 0;
  }

  .opt-detail {
    flex-shrink: 0;
    max-width: 132px;
    color: var(--fg-dim);
    font-family: var(--font-mono);
    font-size: var(--text-xs);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
