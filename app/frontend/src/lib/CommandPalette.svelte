<script lang="ts">
  import { tick } from 'svelte';
  import {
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
  let inputEl: HTMLInputElement | undefined = $state();
  let listEl: HTMLUListElement | undefined = $state();

  let ranked = $derived(filterPaletteItems(items, query));

  // Reset search and focus input each time the palette opens.
  $effect(() => {
    if (open) {
      query = '';
      selectedIndex = 0;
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

  function handleKeydown(event: KeyboardEvent): void {
    if (!open) return;

    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onClose();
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
    aria-label="Command Palette"
    tabindex="-1"
    onclick={(e) => {
      if (e.target === e.currentTarget) {
        onClose();
      }
    }}
    onkeydown={handleKeydown}
  >
    <div class="palette">
      <div class="input-row">
        <span class="prompt-glyph" aria-hidden="true">&gt;</span>
        <input
          bind:this={inputEl}
          bind:value={query}
          type="text"
          class="search-input"
          placeholder="Type a command (workspace, thread, resume, ledger, theme, font, health)…"
          aria-label="Filter commands"
          oninput={() => {
            selectedIndex = 0;
          }}
        />
        {#if loadingLedger}
          <span class="meta">loading ledger…</span>
        {/if}
        <span class="kbd">Esc</span>
      </div>

      <ul class="results" bind:this={listEl} role="listbox" aria-label="Matching commands">
        {#if ranked.length === 0}
          <li class="empty">No matching commands for “{query}”.</li>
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
        <span>↑/↓ navigate</span>
        <span>·</span>
        <span>Enter run</span>
        <span>·</span>
        <span>Esc close</span>
        <span class="count">{ranked.length} {ranked.length === 1 ? 'command' : 'commands'}</span>
      </footer>
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    background: var(--backdrop);
    display: flex;
    align-items: flex-start;
    justify-content: center;
    padding-top: 10vh;
    z-index: 60;
  }

  .palette {
    width: min(640px, calc(100vw - 32px));
    max-height: 70vh;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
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

  .prompt-glyph {
    color: var(--accent);
    font-weight: 700;
    flex-shrink: 0;
  }

  .search-input {
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    padding: 2px 0;
    color: var(--fg);
  }

  .search-input:focus-visible {
    outline: none;
  }

  .kbd {
    font-size: 10px;
    color: var(--fg-dim);
    border: 1px solid var(--border);
    padding: 1px 5px;
    flex-shrink: 0;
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
    min-width: 52px;
    text-align: center;
    letter-spacing: 0.04em;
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
