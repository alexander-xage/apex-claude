<script lang="ts">
  import ApexSelect from './ApexSelect.svelte';
  import { untrack } from 'svelte';
  import {
    apexEventMatches,
    filterLedgerItems,
    formatCloseReason,
    formatLedgerId,
    resolveSelectedAgent,
    type CloseReasonPrefix,
  } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import type {
    AgentLedger,
    ApexChangedEvent,
    LedgerItem,
    LedgerItemKind,
    LedgerItemList,
  } from './types';

  interface Props {
    client: BackendClient;
    repoRoot: string;
    agents: AgentLedger[];
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    embedded?: boolean;
    onOpenLedger: (
      repoRoot: string,
      agent: string,
      itemId: number,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onMutated?: () => void;
  }

  let {
    client,
    repoRoot,
    agents,
    apexRevision,
    lastApexEvent,
    embedded = false,
    onOpenLedger,
    onMutated,
  }: Props = $props();

  let expanded = $state(true);
  let selectedAgent = $state('');
  let showAddForm = $state(false);
  let showClosed = $state(false);

  let newTitle = $state('');
  let newKind = $state<LedgerItemKind>('task');
  let adding = $state(false);

  // Quick close inline bar for a specific item ID
  let closingItemId = $state<number | null>(null);
  let closePrefix = $state<CloseReasonPrefix>('done');
  let closeText = $state('');
  let actionBusyId = $state<number | null>(null);

  let listData = $state<LedgerItemList | null>(null);
  let loading = $state(false);
  let error = $state<string | null>(null);

  let loadSeq = 0;

  let isOpen = $derived(embedded || expanded);

  // Keep selectedAgent valid whenever agents list changes.
  $effect(() => {
    const next = resolveSelectedAgent(agents, selectedAgent);
    if (next !== selectedAgent) {
      selectedAgent = next;
    }
  });

  let activeAgentMeta = $derived(agents.find((a) => a.agent === selectedAgent) ?? null);
  let visibleItems = $derived(
    listData ? filterLedgerItems(listData.items, { showClosed }) : [],
  );
  let activeCount = $derived(
    listData
      ? listData.counts.inProgress + listData.counts.open
      : activeAgentMeta
        ? activeAgentMeta.counts.inProgress + activeAgentMeta.counts.open
        : 0,
  );
  let closedCount = $derived(listData?.counts.closed ?? activeAgentMeta?.counts.closed ?? 0);

  async function loadItems(): Promise<void> {
    if (!repoRoot || !selectedAgent) {
      listData = null;
      return;
    }
    if (activeAgentMeta?.error) {
      listData = null;
      error = activeAgentMeta.error;
      return;
    }
    const seq = ++loadSeq;
    loading = true;
    error = null;
    try {
      const res = await client.listLedgerItems(repoRoot, selectedAgent);
      if (seq !== loadSeq) return;
      listData = res;
    } catch (err) {
      if (seq !== loadSeq) return;
      error = parseApexError(err).message;
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const _key = `${repoRoot}\0${selectedAgent}\0${activeAgentMeta?.error ?? ''}`;
    void _key;
    untrack(() => {
      closingItemId = null;
      void loadItems();
    });
  });

  $effect(() => {
    const rev = apexRevision;
    const ev = lastApexEvent;
    if (rev > 0 && apexEventMatches(ev, repoRoot, 'ledger')) {
      untrack(() => {
        void loadItems();
      });
    }
  });

  async function handleAddSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (adding || !repoRoot || !selectedAgent) return;
    const title = newTitle.trim();
    if (!title) return;
    adding = true;
    error = null;
    try {
      const created = await client.addLedgerItem(repoRoot, selectedAgent, newKind, title);
      newTitle = '';
      showAddForm = false;
      await loadItems();
      onMutated?.();
      onOpenLedger(
        repoRoot,
        selectedAgent,
        created.id,
        'active',
        `#${formatLedgerId(created.id)} ${created.title}`,
      );
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      adding = false;
    }
  }

  async function handleStart(item: LedgerItem): Promise<void> {
    if (actionBusyId !== null || !repoRoot || !selectedAgent) return;
    actionBusyId = item.id;
    error = null;
    try {
      await client.startLedgerItem(repoRoot, selectedAgent, item.id);
      await loadItems();
      onMutated?.();
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      actionBusyId = null;
    }
  }

  async function handleCloseConfirm(event: SubmitEvent, item: LedgerItem): Promise<void> {
    event.preventDefault();
    if (actionBusyId !== null || !repoRoot || !selectedAgent) return;
    const reason = formatCloseReason(closePrefix, closeText);
    if (!reason) return;
    actionBusyId = item.id;
    error = null;
    try {
      await client.closeLedgerItem(repoRoot, selectedAgent, item.id, reason);
      closingItemId = null;
      closeText = '';
      await loadItems();
      onMutated?.();
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      actionBusyId = null;
    }
  }

  async function handleReopen(item: LedgerItem): Promise<void> {
    if (actionBusyId !== null || !repoRoot || !selectedAgent) return;
    actionBusyId = item.id;
    error = null;
    try {
      await client.reopenLedgerItem(repoRoot, selectedAgent, item.id);
      await loadItems();
      onMutated?.();
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      actionBusyId = null;
    }
  }
</script>

<section class="drawer" data-slot="ledger-drawer" aria-label="Ledger drawer">
  {#if !embedded}
    <div class="drawer-head">
      <button
        type="button"
        class="drawer-toggle"
        aria-expanded={expanded}
        onclick={() => (expanded = !expanded)}
      >
        <span class="caret" aria-hidden="true">{expanded ? '▾' : '▸'}</span>
        <span>Ledger</span>
        <span class="head-count">{activeCount}</span>
      </button>
      <div class="head-controls">
        {#if expanded && selectedAgent && !activeAgentMeta?.error}
          <button
            type="button"
            class="icon-action"
            class:active={showAddForm}
            title={showAddForm ? 'Close add item form' : 'Add ledger item'}
            aria-label={showAddForm ? 'Close add item form' : 'Add ledger item'}
            aria-expanded={showAddForm}
            onclick={() => (showAddForm = !showAddForm)}
          >
            {showAddForm ? '−' : '+'}
          </button>
        {/if}
      </div>
    </div>
  {/if}

  {#if isOpen}
    {#if agents.length === 0}
      <div class="empty-state">No agent ledgers in this repository.</div>
    {:else}
      <div class="agent-row">
        <div class="select-wrap">
          <ApexSelect
            bind:value={selectedAgent}
            ariaLabel="Ledger agent"
            compact={true}
            fullWidth={true}
            options={agents.map((a) => ({
              value: a.agent,
              label: `${a.agent} (${a.counts.inProgress}/${a.counts.open})${a.error ? ' !' : ''}`,
            }))}
          />
        </div>
        <button
          type="button"
          class="pill-toggle"
          class:active={showClosed}
          aria-pressed={showClosed}
          title="Toggle closed items"
          onclick={() => (showClosed = !showClosed)}
        >
          <span>Closed</span>
          <span class="pill-num">{closedCount}</span>
        </button>
        {#if embedded && selectedAgent && !activeAgentMeta?.error}
          <button
            type="button"
            class="icon-action"
            class:active={showAddForm}
            title={showAddForm ? 'Close add item form' : 'Add ledger item'}
            aria-label={showAddForm ? 'Close add item form' : 'Add ledger item'}
            aria-expanded={showAddForm}
            onclick={() => (showAddForm = !showAddForm)}
          >
            {showAddForm ? '−' : '+'}
          </button>
        {/if}
      </div>

      {#if activeAgentMeta?.ticket}
        <div class="ticket-row">
          <span class="ticket-label">Ticket</span>
          <span class="ticket-val">{activeAgentMeta.ticket}</span>
        </div>
      {/if}

      {#if activeAgentMeta?.error}
        <div class="inline-err" role="alert">
          <span>{activeAgentMeta.error}</span>
        </div>
      {/if}

      {#if error && error !== activeAgentMeta?.error}
        <div class="inline-err" role="alert">
          <span>{error}</span>
          <button type="button" class="dismiss-btn" onclick={() => (error = null)} aria-label="Dismiss error">
            ×
          </button>
        </div>
      {/if}

      {#if showAddForm && !activeAgentMeta?.error}
        <form class="sub-card" onsubmit={handleAddSubmit}>
          <input
            type="text"
            class="field-input"
            bind:value={newTitle}
            placeholder="New ledger item title…"
            aria-label="New ledger item title"
            autocomplete="off"
            disabled={adding}
            required
          />
          <div class="form-row">
            <ApexSelect
              bind:value={newKind}
              ariaLabel="Item kind"
              compact={true}
              disabled={adding}
              options={[
                { value: 'task', label: 'Task' },
                { value: 'followup', label: 'Follow-up' },
              ]}
            />
            <button type="submit" class="btn-primary" disabled={adding || !newTitle.trim()}>
              {adding ? 'Adding…' : 'Add Item'}
            </button>
          </div>
        </form>
      {/if}

      {#if loading && !listData}
        <div class="empty-state">Loading ledger…</div>
      {:else if visibleItems.length === 0}
        <div class="empty-state">
          {showClosed ? 'No ledger items yet.' : 'No open or in-progress items.'}
        </div>
      {:else}
        <ul class="item-list" data-slot="ledger-list">
          {#each visibleItems as item (item.id)}
            {@const label = `#${formatLedgerId(item.id)} ${item.title}`}
            <li
              class="item-row status-{item.status}"
              data-state={item.status}
            >
              <div class="item-top">
                <button
                  type="button"
                  class="item-main"
                  onclick={() => onOpenLedger(repoRoot, selectedAgent, item.id, 'active', label)}
                  title={`#${formatLedgerId(item.id)} · ${item.status} · ${item.title}`}
                >
                  <span
                    class="status-dot st-{item.status}"
                    aria-hidden="true"
                  >
                    {#if item.status === 'closed'}✓{/if}
                  </span>
                  <span class="id-tag">{formatLedgerId(item.id)}</span>
                  <span class="item-title truncate">{item.title}</span>
                </button>

                <div class="row-actions">
                  {#if item.status === 'open'}
                    <button
                      type="button"
                      class="row-btn ok"
                      title="Start item"
                      aria-label={`Start ${label}`}
                      disabled={actionBusyId === item.id}
                      onclick={() => void handleStart(item)}
                    >
                      ▶
                    </button>
                  {/if}
                  {#if item.status !== 'closed'}
                    <button
                      type="button"
                      class="row-btn"
                      title="Close item"
                      aria-label={`Close ${label}`}
                      disabled={actionBusyId === item.id}
                      onclick={() => {
                        closingItemId = closingItemId === item.id ? null : item.id;
                        closeText = '';
                      }}
                    >
                      ✓
                    </button>
                  {/if}
                  {#if item.status !== 'open'}
                    <button
                      type="button"
                      class="row-btn"
                      title="Reopen item"
                      aria-label={`Reopen ${label}`}
                      disabled={actionBusyId === item.id}
                      onclick={() => void handleReopen(item)}
                    >
                      ↺
                    </button>
                  {/if}
                  <button
                    type="button"
                    class="row-btn"
                    title="Open in split pane"
                    aria-label={`Split open ${label}`}
                    onclick={() => onOpenLedger(repoRoot, selectedAgent, item.id, 'split', label)}
                  >
                    ◫
                  </button>
                </div>
              </div>

              {#if closingItemId === item.id}
                <form class="quick-close" onsubmit={(e) => void handleCloseConfirm(e, item)}>
                  <ApexSelect
                    bind:value={closePrefix}
                    ariaLabel="Close prefix"
                    compact={true}
                    options={[
                      { value: 'done', label: 'done:' },
                      { value: 'dropped', label: 'dropped:' },
                    ]}
                  />
                  <input
                    type="text"
                    class="field-input"
                    bind:value={closeText}
                    placeholder="Reason…"
                    aria-label="Close reason"
                    autocomplete="off"
                    required
                  />
                  <button
                    type="submit"
                    class="btn-primary compact"
                    disabled={actionBusyId === item.id || !closeText.trim()}
                  >
                    Close
                  </button>
                </form>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .drawer {
    display: flex;
    flex-direction: column;
    gap: 6px;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    min-width: 0;
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 2px 0;
    gap: 6px;
  }

  .drawer-toggle {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 0;
    background: transparent;
    padding: 2px 4px;
    border-radius: var(--radius-xs, 4px);
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 600;
    letter-spacing: 0.02em;
    text-align: left;
    flex: 1;
    cursor: pointer;
    touch-action: manipulation;
    transition: color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .drawer-toggle:hover {
    background: transparent;
    color: var(--fg);
  }

  .caret {
    font-size: 10px;
    color: var(--fg-dim);
  }

  .head-count {
    font-family: var(--font-mono);
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
  }

  .head-controls {
    display: flex;
    gap: 4px;
  }

  .agent-row {
    display: flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
  }

  .select-wrap {
    flex: 1 1 auto;
    min-width: 0;
  }

  .pill-toggle {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 3px 8px;
    border-radius: var(--radius-pill, 999px);
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-muted);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pill-toggle:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .pill-toggle.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .pill-num {
    font-family: var(--font-mono);
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    opacity: 0.85;
  }

  .icon-action {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    font-size: 14px;
    line-height: 1;
    flex-shrink: 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-action:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border);
  }

  .icon-action.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
  }

  .ticket-row {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 11px;
    padding: 0 2px;
  }

  .ticket-label {
    color: var(--fg-dim);
  }

  .ticket-val {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
  }

  .sub-card {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .field-input {
    width: 100%;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm, 6px);
    padding: 5px 8px;
    font-family: inherit;
    font-size: 11.5px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .field-input:focus-visible {
    outline: none;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .form-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
  }

  .btn-primary {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 4px 10px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: var(--accent);
    color: var(--accent-fg, #fff);
    font-size: 11px;
    font-weight: 600;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-primary.compact {
    padding: 4px 8px;
  }

  .btn-primary:hover:not(:disabled) {
    opacity: 0.92;
    background: var(--accent);
    border-color: transparent;
  }

  .item-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 260px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .item-row {
    display: flex;
    flex-direction: column;
    gap: 4px;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    padding: 3px 5px;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .item-row:hover {
    background: var(--bg-hover);
  }

  .item-row.status-in-progress {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .item-row.status-in-progress:hover {
    background: color-mix(in srgb, var(--accent) 16%, transparent);
  }

  .item-top {
    display: flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
  }

  .item-main {
    display: flex;
    align-items: center;
    gap: 6px;
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    padding: 2px 2px;
    border-radius: var(--radius-xs, 4px);
    text-align: left;
    font-size: 12px;
    cursor: pointer;
    touch-action: manipulation;
  }

  .item-main:hover {
    background: transparent;
    color: var(--fg);
  }

  .status-dot {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .status-dot.st-in-progress {
    background: var(--accent);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 24%, transparent);
  }

  .status-dot.st-open {
    background: transparent;
    border: 1.5px solid var(--ok);
  }

  .status-dot.st-closed {
    width: auto;
    height: auto;
    border-radius: 0;
    font-size: 10px;
    color: var(--fg-dim);
  }

  .id-tag {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .item-title {
    color: var(--fg);
    font-weight: 450;
    min-width: 0;
  }

  .item-row.status-in-progress .item-title {
    font-weight: 500;
  }

  .item-row.status-closed .item-title {
    color: var(--fg-dim);
    text-decoration: line-through;
    text-decoration-color: color-mix(in srgb, var(--fg-dim) 50%, transparent);
  }

  .row-actions {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
    opacity: 0.4;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .item-row:hover .row-actions,
  .item-row:focus-within .row-actions {
    opacity: 1;
  }

  .row-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    padding: 0;
    font-size: 10.5px;
    line-height: 1;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .row-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    border-color: transparent;
  }

  .row-btn.ok:hover:not(:disabled) {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .quick-close {
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 5px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .quick-close .field-input {
    flex: 1;
    padding: 3px 6px;
  }

  .inline-err {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid color-mix(in srgb, var(--err) 26%, transparent);
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    padding: 6px 8px;
    font-size: 11px;
    line-height: 1.35;
  }

  .dismiss-btn {
    border: 0;
    background: transparent;
    color: inherit;
    padding: 0 4px;
    border-radius: var(--radius-xs, 4px);
    font-size: 13px;
    line-height: 1;
    cursor: pointer;
    flex-shrink: 0;
  }

  .dismiss-btn:hover {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .empty-state {
    padding: 12px 10px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-dim);
    font-size: 11.5px;
    text-align: center;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .drawer-toggle:focus-visible,
  .pill-toggle:focus-visible,
  .icon-action:focus-visible,
  .btn-primary:focus-visible,
  .item-main:focus-visible,
  .row-btn:focus-visible,
  .dismiss-btn:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  @media (hover: none) {
    .row-actions {
      opacity: 0.9;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .drawer-toggle,
    .pill-toggle,
    .icon-action,
    .field-input,
    .btn-primary,
    .item-row,
    .row-actions,
    .row-btn {
      transition: none;
    }
  }
</style>
