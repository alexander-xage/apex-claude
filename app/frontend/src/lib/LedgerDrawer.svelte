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

<section class="drawer" aria-label="Ledger drawer">
  <div class="drawer-head">
    <button
      type="button"
      class="drawer-toggle"
      aria-expanded={expanded}
      onclick={() => (expanded = !expanded)}
    >
      <span>{expanded ? '▾' : '▸'} LEDGER ({activeCount})</span>
    </button>
    <div class="head-controls">
      {#if expanded && selectedAgent && !activeAgentMeta?.error}
        <button
          type="button"
          class="head-btn"
          title="Add ledger item"
          aria-expanded={showAddForm}
          onclick={() => (showAddForm = !showAddForm)}
        >
          {showAddForm ? '−' : '+'}
        </button>
      {/if}
    </div>
  </div>

  {#if expanded}
    {#if agents.length === 0}
      <div class="muted">no agent ledgers in repo</div>
    {:else}
      <div class="agent-row">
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
        <button
          type="button"
          class="chip-btn"
          class:active-chip={showClosed}
          title="Toggle closed items"
          onclick={() => (showClosed = !showClosed)}
        >
          closed ({listData?.counts.closed ?? activeAgentMeta?.counts.closed ?? 0})
        </button>
      </div>

      {#if activeAgentMeta?.ticket}
        <div class="ticket-note">ticket: {activeAgentMeta.ticket}</div>
      {/if}

      {#if activeAgentMeta?.error}
        <div class="inline-err" role="alert">
          <span>[ledger] {activeAgentMeta.error}</span>
        </div>
      {/if}

      {#if error && error !== activeAgentMeta?.error}
        <div class="inline-err" role="alert">
          <span>[err] {error}</span>
          <button type="button" class="icon-btn" onclick={() => (error = null)} aria-label="Dismiss">
            ×
          </button>
        </div>
      {/if}

      {#if showAddForm && !activeAgentMeta?.error}
        <form class="mini-form" onsubmit={handleAddSubmit}>
          <input
            type="text"
            bind:value={newTitle}
            placeholder="item title"
            aria-label="New ledger item title"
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
                { value: 'task', label: 'task' },
                { value: 'followup', label: 'followup' },
              ]}
            />
            <button type="submit" class="mini accent" disabled={adding || !newTitle.trim()}>
              {adding ? 'adding…' : '+ Add'}
            </button>
          </div>
        </form>
      {/if}

      {#if loading && !listData}
        <div class="muted">loading…</div>
      {:else if visibleItems.length === 0}
        <div class="muted">
          {showClosed ? 'no ledger items' : 'no open or in-progress items'}
        </div>
      {:else}
        <ul class="item-list">
          {#each visibleItems as item (item.id)}
            {@const label = `#${formatLedgerId(item.id)} ${item.title}`}
            <li class="item-row status-{item.status}">
              <div class="item-top">
                <button
                  type="button"
                  class="item-main"
                  onclick={() => onOpenLedger(repoRoot, selectedAgent, item.id, 'active', label)}
                  title={`#${formatLedgerId(item.id)} [${item.status}] ${item.title}`}
                >
                  <span class="st-glyph st-{item.status}" aria-hidden="true">
                    {item.status === 'in-progress' ? '●' : item.status === 'closed' ? '✓' : '○'}
                  </span>
                  <span class="id-tag">{formatLedgerId(item.id)}</span>
                  <span class="item-title truncate">{item.title}</span>
                </button>

                <div class="row-actions">
                  {#if item.status === 'open'}
                    <button
                      type="button"
                      class="icon-btn ok"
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
                      class="icon-btn"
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
                      class="icon-btn"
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
                    class="icon-btn"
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
                    bind:value={closeText}
                    placeholder="reason"
                    aria-label="Close reason"
                    required
                  />
                  <button type="submit" class="mini accent" disabled={actionBusyId === item.id || !closeText.trim()}>
                    ok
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
    gap: 5px;
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    border-bottom: 1px solid var(--border);
    padding-bottom: 3px;
    gap: 4px;
  }

  .drawer-toggle {
    border: 0;
    background: transparent;
    padding: 0;
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.06em;
    text-align: left;
    flex: 1;
  }

  .drawer-toggle:hover {
    background: transparent;
    color: var(--fg);
  }

  .head-controls {
    display: flex;
    gap: 3px;
  }

  .head-btn {
    padding: 0 5px;
    font-size: 12px;
    line-height: 1.2;
  }

  .agent-row {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .agent-select {
    flex: 1;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 2px 5px;
    font-family: inherit;
    font-size: 11px;
  }

  .chip-btn {
    padding: 1px 5px;
    font-size: 10px;
    color: var(--fg-dim);
    border-color: var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .chip-btn.active-chip {
    color: var(--accent);
    border-color: var(--accent);
  }

  .ticket-note {
    font-size: 10px;
    color: var(--fg-dim);
  }

  .mini-form {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .mini-form input,
  .mini-form select,
  .quick-close input,
  .quick-close select {
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 2px 5px;
    font-family: inherit;
    font-size: 11px;
  }

  .form-row {
    display: flex;
    gap: 4px;
  }

  .form-row select {
    flex: 1;
  }

  .mini {
    padding: 2px 6px;
    font-size: 11px;
  }

  .mini.accent {
    border-color: var(--border-strong);
  }

  .mini.accent:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  .item-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 220px;
    overflow-y: auto;
  }

  .item-row {
    display: flex;
    flex-direction: column;
    gap: 3px;
    background: var(--bg);
    border: 1px solid transparent;
    padding: 2px 3px;
  }

  .item-row.status-in-progress {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
  }

  .item-top {
    display: flex;
    align-items: center;
    gap: 3px;
    min-width: 0;
  }

  .item-main {
    display: flex;
    align-items: center;
    gap: 4px;
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    padding: 1px 2px;
    text-align: left;
    font-size: 11px;
  }

  .item-main:hover {
    background: transparent;
    color: var(--fg);
  }

  .st-glyph {
    font-size: 10px;
    flex-shrink: 0;
  }

  .st-in-progress {
    color: var(--accent);
  }

  .st-open {
    color: var(--ok);
  }

  .st-closed {
    color: var(--fg-dim);
  }

  .id-tag {
    color: var(--fg-dim);
    font-size: 10px;
    flex-shrink: 0;
  }

  .item-title {
    color: var(--fg);
  }

  .item-row.status-closed .item-title {
    color: var(--fg-dim);
  }

  .row-actions {
    display: flex;
    align-items: center;
    gap: 1px;
    flex-shrink: 0;
  }

  .icon-btn {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-dim);
    padding: 0 3px;
    font-size: 11px;
    line-height: 1.2;
  }

  .icon-btn:hover:not(:disabled) {
    color: var(--fg);
    border-color: var(--border);
    background: var(--bg-hover);
  }

  .icon-btn.ok:hover:not(:disabled) {
    color: var(--ok);
    border-color: var(--ok);
  }

  .quick-close {
    display: flex;
    align-items: center;
    gap: 3px;
    padding-top: 2px;
  }

  .quick-close input {
    flex: 1;
    min-width: 0;
  }

  .inline-err {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    padding: 2px 5px;
    font-size: 11px;
  }

  .muted {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
