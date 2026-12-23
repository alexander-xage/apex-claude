<script lang="ts">
  import { tick } from 'svelte';
  import { isQuickConsoleShortcut } from './commands';
  import {
    computeAutofillHint,
    filterPaletteItems,
    splitMatchedIndices,
    stepPaletteIndex,
    type PaletteAction,
    type PaletteItem,
  } from './palette';

  interface Props {
    open: boolean;
    items: PaletteItem[];
    loadingLedger?: boolean;
    onSelect: (action: PaletteAction) => void;
    onClose: () => void;
  }

  let { open, items, loadingLedger = false, onSelect, onClose }: Props = $props();

  const listId = $props.id();

  let query = $state('');
  let selectedIndex = $state(0);
  let inputScrollLeft = $state(0);
  let inputEl: HTMLInputElement | undefined = $state();
  let listEl: HTMLUListElement | undefined = $state();

  let ranked = $derived(filterPaletteItems(items, query));
  let selectedEntry = $derived(
    selectedIndex >= 0 && selectedIndex < ranked.length ? ranked[selectedIndex] : null,
  );
  let autofillHint = $derived(
    selectedEntry ? computeAutofillHint(query, selectedEntry.item.title) : '',
  );

  // Reset search and focus input each time the quick console opens.
  $effect(() => {
    if (open) {
      query = '';
      selectedIndex = 0;
      inputScrollLeft = 0;
      void tick().then(() => {
        inputEl?.focus();
      });
    }
  });

  // Clamp selectedIndex whenever filtered items shrink or grow.
  $effect(() => {
    if (ranked.length === 0) {
      selectedIndex = -1;
    } else if (selectedIndex < 0 || selectedIndex >= ranked.length) {
      selectedIndex = 0;
    }
  });

  // Keep selected row scrolled into view.
  $effect(() => {
    const idx = selectedIndex;
    if (!open || idx < 0 || !listEl) return;
    void tick().then(() => {
      const row = listEl?.querySelector<HTMLElement>(`[data-palette-index="${idx}"]`);
      row?.scrollIntoView({ block: 'nearest' });
    });
  });

  function executeIndex(idx: number): void {
    const entry = ranked[idx];
    if (!entry) return;
    onClose();
    onSelect(entry.item.action);
  }

  function applyAutofill(): void {
    const entry = selectedEntry;
    if (!entry) return;
    query = entry.item.title;
    selectedIndex = 0;
    void tick().then(() => {
      if (inputEl) {
        inputEl.focus();
        const end = inputEl.value.length;
        inputEl.setSelectionRange(end, end);
        inputScrollLeft = inputEl.scrollLeft;
      }
    });
  }

  function handleKeydown(event: KeyboardEvent): void {
    if (!open) return;

    if (event.key === 'Escape' || isQuickConsoleShortcut(event)) {
      event.preventDefault();
      event.stopPropagation();
      onClose();
      return;
    }

    if (event.key === 'Tab') {
      event.preventDefault();
      event.stopPropagation();
      if (selectedEntry) {
        applyAutofill();
      }
      return;
    }

    if (event.key === 'ArrowDown' || (event.ctrlKey && event.key.toLowerCase() === 'n')) {
      event.preventDefault();
      event.stopPropagation();
      selectedIndex = stepPaletteIndex(selectedIndex, ranked.length, 1);
      return;
    }

    if (event.key === 'ArrowUp' || (event.ctrlKey && event.key.toLowerCase() === 'p')) {
      event.preventDefault();
      event.stopPropagation();
      selectedIndex = stepPaletteIndex(selectedIndex, ranked.length, -1);
      return;
    }

    if (event.key === 'Enter') {
      event.preventDefault();
      event.stopPropagation();
      executeIndex(selectedIndex);
    }
  }
</script>

{#if open}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div
    class="backdrop"
    data-slot="command-backdrop"
    data-state="open"
    role="dialog"
    aria-modal="true"
    aria-label="Quick Jump Console"
    tabindex="-1"
    onclick={(e) => {
      if (e.target === e.currentTarget) {
        onClose();
      }
    }}
    onkeydown={handleKeydown}
  >
    <div class="palette" data-slot="command-palette" data-tui-arrow-scope="trap">
      <div class="input-row">
        <span class="search-icon" aria-hidden="true">
          <svg width="16" height="16" viewBox="0 0 16 16" fill="none">
            <circle cx="7.2" cy="7.2" r="4.6" stroke="currentColor" stroke-width="1.4" />
            <path
              d="M10.7 10.7L13.6 13.6"
              stroke="currentColor"
              stroke-width="1.4"
              stroke-linecap="round"
            />
          </svg>
        </span>
        <div class="input-stage">
          {#if autofillHint && inputScrollLeft === 0}
            <div class="ghost-layer" aria-hidden="true">
              <span class="ghost-typed">{query}</span><span class="ghost-suffix">{autofillHint}</span>
            </div>
          {/if}
          <input
            bind:this={inputEl}
            bind:value={query}
            type="text"
            name="command-palette-query"
            class="search-input"
            data-slot="command-input"
            data-tui-autofocus
            role="combobox"
            aria-expanded="true"
            aria-controls={listId}
            aria-autocomplete="both"
            aria-activedescendant={selectedIndex >= 0 ? `${listId}-opt-${selectedIndex}` : undefined}
            placeholder="Jump to window, tab, settings, files, thread, or command…"
            aria-label="Quick jump and command filter"
            autocomplete="off"
            spellcheck="false"
            oninput={() => {
              selectedIndex = 0;
              inputScrollLeft = inputEl?.scrollLeft ?? 0;
            }}
            onscroll={() => {
              inputScrollLeft = inputEl?.scrollLeft ?? 0;
            }}
          />
        </div>
        {#if autofillHint}
          <kbd class="kbd kbd-accent" title="Press Tab to autofill">Tab ↹</kbd>
        {/if}
        {#if loadingLedger}
          <span class="meta" aria-live="polite">Loading…</span>
        {/if}
        <kbd class="kbd">Ctrl+~</kbd>
      </div>

      <ul
        id={listId}
        class="results"
        data-slot="command-list"
        bind:this={listEl}
        role="listbox"
        aria-label="Matching commands"
      >
        {#if ranked.length === 0}
          <li class="empty" aria-live="polite">No matching destination or command for “{query}”.</li>
        {:else}
          {#each ranked as entry, idx (entry.item.id)}
            {@const isSelected = idx === selectedIndex}
            {@const titleSpans = splitMatchedIndices(entry.item.title, entry.titleIndices)}
            <li id={`${listId}-opt-${idx}`} role="option" aria-selected={isSelected}>
              <button
                type="button"
                class="row"
                class:selected={isSelected}
                data-slot="command-item"
                data-state={isSelected ? 'active' : 'inactive'}
                data-palette-index={idx}
                onmouseenter={() => (selectedIndex = idx)}
                onclick={() => executeIndex(idx)}
              >
                <span class="badge cat-{entry.item.category}">{entry.item.badge}</span>
                <span class="row-body">
                  <span class="row-title">
                    {#each titleSpans as span, sIdx (sIdx)}{#if span.matched}<mark class="hl">{span.text}</mark>{:else}{span.text}{/if}{/each}
                  </span>
                  {#if entry.item.subtitle}
                    <span class="row-sub truncate">{entry.item.subtitle}</span>
                  {/if}
                </span>
                {#if entry.item.active}
                  <span class="active-tag">
                    <span class="active-dot" aria-hidden="true"></span>
                    Active
                  </span>
                {/if}
              </button>
            </li>
          {/each}
        {/if}
      </ul>

      <footer class="foot">
        <span class="foot-hint"><kbd class="foot-kbd">↑</kbd><kbd class="foot-kbd">↓</kbd> Navigate</span>
        <span class="foot-hint"><kbd class="foot-kbd">Tab</kbd> Autofill</span>
        <span class="foot-hint"><kbd class="foot-kbd">↵</kbd> Jump</span>
        <span class="foot-hint"><kbd class="foot-kbd">Esc</kbd> Close</span>
        <span class="count tabular-nums" aria-live="polite">
          {ranked.length} {ranked.length === 1 ? 'result' : 'results'}
        </span>
      </footer>
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    background: var(--backdrop);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    display: flex;
    align-items: flex-start;
    justify-content: center;
    padding: min(14vh, 108px) 16px 24px;
    z-index: 80;
    overscroll-behavior: contain;
    animation: cp-fade var(--dur-fast) var(--ease-out);
  }

  @keyframes cp-fade {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }

  .palette {
    width: min(640px, 100%);
    max-height: min(66vh, 520px);
    background: var(--bg-surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-xl);
    box-shadow: var(--shadow-lg);
    display: flex;
    flex-direction: column;
    overflow: hidden;
    font-family: var(--font-sans);
    transform-origin: top center;
    animation: cp-pop var(--dur-med) var(--ease-out);
  }

  @keyframes cp-pop {
    from {
      opacity: 0;
      transform: translateY(-6px) scale(0.985);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  .input-row {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 12px 14px;
    border-bottom: 1px solid var(--border-subtle);
    background: transparent;
    transition: border-color var(--dur-fast) var(--ease-out);
  }

  .input-row:focus-within {
    border-bottom-color: color-mix(in srgb, var(--accent) 45%, var(--border));
  }

  .search-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    color: var(--fg-dim);
    flex-shrink: 0;
    transition: color var(--dur-fast) var(--ease-out);
  }

  .input-row:focus-within .search-icon {
    color: var(--accent);
  }

  .input-stage {
    position: relative;
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
  }

  .ghost-layer,
  .search-input {
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: 400;
    letter-spacing: 0;
    line-height: 1.4;
    padding: 2px 0;
  }

  .ghost-layer {
    position: absolute;
    inset: 0;
    pointer-events: none;
    display: flex;
    align-items: center;
    overflow: hidden;
    white-space: pre;
  }

  .ghost-typed {
    visibility: hidden;
    white-space: pre;
  }

  .ghost-suffix {
    color: var(--fg-dim);
    opacity: 0.78;
    white-space: pre;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .search-input {
    position: relative;
    z-index: 1;
    width: 100%;
    min-width: 0;
    border: 0;
    border-radius: 0;
    background: transparent;
    color: var(--fg);
  }

  .search-input:focus,
  .search-input:focus-visible {
    outline: none;
    border-color: transparent;
    background: transparent;
    box-shadow: none;
  }

  .kbd {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    background: var(--bg-subtle);
    border: 1px solid var(--border);
    border-radius: var(--radius-xs);
    padding: 2px 6px;
    line-height: 1.25;
    flex-shrink: 0;
  }

  .kbd-accent {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft);
  }

  .meta {
    font-size: var(--text-xs);
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .results {
    list-style: none;
    margin: 0;
    padding: 6px;
    overflow-y: auto;
    overscroll-behavior: contain;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .empty {
    padding: 28px 16px;
    text-align: center;
    color: var(--fg-muted);
    font-size: var(--text-base);
  }

  .row {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 8px 10px;
    border: 1px solid transparent;
    border-radius: var(--radius-md);
    background: transparent;
    text-align: left;
    font-weight: 450;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out);
  }

  .row:hover,
  .row.selected {
    background: var(--bg-active);
    border-color: transparent;
  }

  .badge {
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 500;
    padding: 2px 7px;
    border-radius: var(--radius-pill);
    background: var(--bg-hover);
    color: var(--fg-muted);
    flex-shrink: 0;
    min-width: 56px;
    text-align: center;
    letter-spacing: 0.02em;
    line-height: 1.3;
  }

  .cat-window,
  .cat-nav,
  .cat-workspace,
  .cat-launch {
    color: var(--accent);
    background: var(--accent-soft);
  }

  .cat-tab,
  .cat-thread,
  .cat-health {
    color: var(--ok);
    background: var(--ok-soft);
  }

  .cat-ledger {
    color: var(--warn);
    background: var(--warn-soft);
  }

  .cat-theme,
  .cat-font {
    color: var(--fg-muted);
    background: var(--bg-hover);
  }

  .row-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .row-title {
    color: var(--fg);
    font-size: var(--text-base);
    font-weight: 500;
    line-height: 1.3;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .row-sub {
    font-size: var(--text-xs);
    color: var(--fg-muted);
    line-height: 1.3;
  }

  .hl {
    background: var(--match-bg);
    color: var(--fg);
    padding: 0 1px;
    border-radius: 2px;
  }

  .active-tag {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 10.5px;
    font-weight: 500;
    color: var(--ok);
    background: var(--ok-soft);
    border-radius: var(--radius-pill);
    padding: 2px 8px;
    flex-shrink: 0;
  }

  .active-dot {
    width: 5px;
    height: 5px;
    border-radius: var(--radius-pill);
    background: var(--ok);
  }

  .foot {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
    padding: 8px 14px;
    border-top: 1px solid var(--border-subtle);
    background: var(--bg-subtle);
    color: var(--fg-dim);
    font-size: var(--text-xs);
  }

  .foot-hint {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .foot-kbd {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-muted);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-xs);
    padding: 0 4px;
    line-height: 1.45;
  }

  .count {
    margin-left: auto;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--fg-dim);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
