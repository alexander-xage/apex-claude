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
    <div class="palette" data-tui-arrow-scope="trap">
      <div class="input-row">
        <span class="prompt-glyph" aria-hidden="true">&gt;</span>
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
            class="search-input"
            data-tui-autofocus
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
          <span class="kbd kbd-accent" title="Press Tab to autofill">Tab ↹</span>
        {/if}
        {#if loadingLedger}
          <span class="meta">loading…</span>
        {/if}
        <span class="kbd">Ctrl+~</span>
      </div>

      <ul class="results" bind:this={listEl} role="listbox" aria-label="Matching commands">
        {#if ranked.length === 0}
          <li class="empty">No matching destination or command for “{query}”.</li>
        {:else}
          {#each ranked as entry, idx (entry.item.id)}
            {@const isSelected = idx === selectedIndex}
            {@const titleSpans = splitMatchedIndices(entry.item.title, entry.titleIndices)}
            <li role="option" aria-selected={isSelected}>
              <button
                type="button"
                class="row"
                class:selected={isSelected}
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
                  <span class="active-tag">active</span>
                {/if}
              </button>
            </li>
          {/each}
        {/if}
      </ul>

      <footer class="foot">
        <span>↑/↓ pick</span>
        <span>·</span>
        <span>Tab autofill</span>
        <span>·</span>
        <span>Enter jump</span>
        <span>·</span>
        <span>Ctrl+~ / Esc close</span>
        <span class="count">{ranked.length} {ranked.length === 1 ? 'result' : 'results'}</span>
      </footer>
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    background: color-mix(in srgb, var(--backdrop) 65%, transparent);
    display: flex;
    align-items: flex-start;
    justify-content: center;
    padding-top: 12px;
    z-index: 80;
  }

  .palette {
    width: min(680px, calc(100vw - 24px));
    max-height: 68vh;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    border-top: 2px solid var(--accent);
    box-shadow: 0 12px 32px rgba(0, 0, 0, 0.52);
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .input-row {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 10px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
  }

  .input-row:focus-within {
    border-bottom-color: var(--accent);
    box-shadow: inset 0 -1px 0 var(--accent);
  }

  .prompt-glyph {
    color: var(--accent);
    font-weight: 700;
    flex-shrink: 0;
  }

  .input-stage {
    position: relative;
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
  }

  .ghost-layer {
    position: absolute;
    inset: 0;
    pointer-events: none;
    display: flex;
    align-items: center;
    overflow: hidden;
    white-space: pre;
    padding: 2px 0;
    font: inherit;
    line-height: 1.35;
  }

  .ghost-typed {
    visibility: hidden;
    white-space: pre;
  }

  .ghost-suffix {
    color: var(--fg-dim);
    opacity: 0.85;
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
    background: transparent;
    padding: 2px 0;
    color: var(--fg);
  }

  .search-input:focus,
  .search-input:focus-visible {
    outline: none;
    border-color: transparent;
    background: transparent;
  }

  .kbd {
    font-size: 10px;
    color: var(--fg-dim);
    border: 1px solid var(--border);
    padding: 1px 5px;
    flex-shrink: 0;
  }

  .kbd-accent {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 50%, transparent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .meta {
    font-size: 11px;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .results {
    list-style: none;
    margin: 0;
    padding: 4px 0;
    overflow-y: auto;
    flex: 1;
    min-height: 0;
  }

  .empty {
    padding: 14px 12px;
    color: var(--fg-muted);
    font-size: 12px;
  }

  .row {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 6px 10px;
    border: 0;
    border-left: 2px solid transparent;
    background: transparent;
    text-align: left;
  }

  .row:hover,
  .row.selected {
    background: var(--bg-hover);
    border-left-color: var(--accent);
  }

  .badge {
    font-size: 10px;
    padding: 0 5px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    flex-shrink: 0;
    min-width: 54px;
    text-align: center;
    letter-spacing: 0.04em;
  }

  .cat-window {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
  }

  .cat-tab {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 45%, transparent);
  }

  .cat-nav {
    color: var(--accent);
  }

  .cat-workspace {
    color: var(--accent);
  }

  .cat-thread {
    color: var(--ok);
  }

  .cat-launch {
    color: var(--accent);
  }

  .cat-ledger {
    color: var(--warn);
  }

  .cat-theme,
  .cat-font {
    color: var(--fg-muted);
  }

  .cat-health {
    color: var(--ok);
  }

  .row-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }

  .row-title {
    color: var(--fg);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .row-sub {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .hl {
    background: var(--match-bg);
    color: var(--fg);
    padding: 0;
  }

  .active-tag {
    font-size: 10px;
    color: var(--ok);
    border: 1px solid var(--border);
    padding: 0 5px;
    flex-shrink: 0;
  }

  .foot {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 5px 10px;
    border-top: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-dim);
    font-size: 11px;
  }

  .count {
    margin-left: auto;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
