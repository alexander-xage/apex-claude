<script lang="ts">
  import ApexSelect from './ApexSelect.svelte';
  import { untrack } from 'svelte';
  import {
    apexEventMatches,
    formatCloseReason,
    formatLedgerId,
    type CloseReasonPrefix,
  } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import type { ApexChangedEvent, LedgerItemDetail } from './types';

  interface Props {
    client: BackendClient;
    repoPath: string;
    agent: string;
    itemId: number;
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    onLabelChange?: (label: string) => void;
  }

  let {
    client,
    repoPath,
    agent,
    itemId,
    apexRevision,
    lastApexEvent,
    onLabelChange,
  }: Props = $props();

  let item = $state<LedgerItemDetail | null>(null);
  let loading = $state(true);
  let busy = $state(false);
  let error = $state<string | null>(null);

  // Close form state
  let showCloseForm = $state(false);
  let closePrefix = $state<CloseReasonPrefix>('done');
  let closeText = $state('');

  // Inline retitle state
  let editingTitle = $state(false);
  let draftTitle = $state('');

  let loadSeq = 0;

  async function loadItem(): Promise<void> {
    if (!repoPath || !agent || !itemId) return;
    const seq = ++loadSeq;
    loading = item === null;
    error = null;
    try {
      const detail = await client.getLedgerItem(repoPath, agent, itemId);
      if (seq !== loadSeq) return;
      item = detail;
      onLabelChange?.(`#${formatLedgerId(detail.id)} ${detail.title}`);
    } catch (err) {
      if (seq !== loadSeq) return;
      error = parseApexError(err).message;
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  // Initial load and reload on key prop change.
  $effect(() => {
    const _key = `${repoPath}\0${agent}\0${itemId}`;
    void _key;
    untrack(() => {
      item = null;
      showCloseForm = false;
      editingTitle = false;
      void loadItem();
    });
  });

  // Live refresh on matching apex:changed event.
  $effect(() => {
    const rev = apexRevision;
    const ev = lastApexEvent;
    if (rev > 0 && apexEventMatches(ev, repoPath, 'ledger')) {
      untrack(() => {
        void loadItem();
      });
    }
  });

  async function handleStart(): Promise<void> {
    if (!item || busy) return;
    busy = true;
    error = null;
    try {
      item = await client.startLedgerItem(repoPath, agent, item.id);
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }

  async function handleCloseSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (!item || busy) return;
    const reason = formatCloseReason(closePrefix, closeText);
    if (!reason) {
      error = 'Enter a short close reason.';
      return;
    }
    busy = true;
    error = null;
    try {
      item = await client.closeLedgerItem(repoPath, agent, item.id, reason);
      showCloseForm = false;
      closeText = '';
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }

  async function handleReopen(): Promise<void> {
    if (!item || busy) return;
    busy = true;
    error = null;
    try {
      item = await client.reopenLedgerItem(repoPath, agent, item.id);
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }

  function beginRetitle(): void {
    if (!item) return;
    draftTitle = item.title;
    editingTitle = true;
  }

  async function handleRetitleSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (!item || busy) return;
    const nextTitle = draftTitle.trim();
    if (!nextTitle) return;
    busy = true;
    error = null;
    try {
      const updated = await client.retitleLedgerItem(repoPath, agent, item.id, nextTitle);
      item = updated;
      editingTitle = false;
      onLabelChange?.(`#${formatLedgerId(updated.id)} ${updated.title}`);
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }
</script>

<div class="ledger-pane">
  <header class="pane-head">
    <div class="head-top">
      <div class="title-row">
        <span class="item-id">#{formatLedgerId(itemId)}</span>
        <span class="agent-pill">{agent}</span>
        {#if item}
          <span class="status-pill status-{item.status}">{item.status}</span>
          <span class="kind-pill">{item.kind}</span>
        {/if}
      </div>

      <div class="head-actions">
        {#if item && item.status === 'open'}
          <button type="button" class="act ok" disabled={busy} onclick={() => void handleStart()}>
            ▶ Start
          </button>
        {/if}
        {#if item && item.status !== 'closed'}
          <button
            type="button"
            class="act"
            disabled={busy}
            onclick={() => (showCloseForm = !showCloseForm)}
          >
            {showCloseForm ? 'Cancel Close' : '✓ Close'}
          </button>
        {/if}
        {#if item && item.status !== 'open'}
          <button type="button" class="act" disabled={busy} onclick={() => void handleReopen()}>
            ↺ Reopen
          </button>
        {/if}
        {#if item && !editingTitle}
          <button type="button" class="act" disabled={busy} onclick={beginRetitle}>
            ✎ Retitle
          </button>
        {/if}
        <button
          type="button"
          class="act"
          disabled={loading || busy}
          onclick={() => void loadItem()}
          title="Refresh ledger item"
        >
          ↻
        </button>
      </div>
    </div>

    {#if editingTitle}
      <form class="retitle-form" onsubmit={handleRetitleSubmit}>
        <input
          type="text"
          bind:value={draftTitle}
          aria-label="New ledger item title"
          disabled={busy}
          required
        />
        <button type="submit" class="act ok" disabled={busy || !draftTitle.trim()}>Save</button>
        <button type="button" class="act" onclick={() => (editingTitle = false)}>Cancel</button>
      </form>
    {:else if item}
      <h2 class="item-title">{item.title}</h2>
    {/if}

    {#if showCloseForm && item && item.status !== 'closed'}
      <form class="close-form" onsubmit={handleCloseSubmit}>
        <ApexSelect
          bind:value={closePrefix}
          ariaLabel="Close reason prefix"
          compact={true}
          disabled={busy}
          options={[
            { value: 'done', label: 'done:' },
            { value: 'dropped', label: 'dropped:' },
          ]}
        />
        <input
          type="text"
          bind:value={closeText}
          placeholder="short reason (e.g. merged in abc1234)"
          aria-label="Close reason summary"
          disabled={busy}
          required
        />
        <button type="submit" class="act ok" disabled={busy || !closeText.trim()}>
          Confirm Close
        </button>
      </form>
    {/if}
  </header>

  {#if error}
    <div class="err-banner" role="alert">
      <span>[err] {error}</span>
      <button type="button" class="act" onclick={() => (error = null)}>dismiss</button>
    </div>
  {/if}

  {#if loading && !item}
    <div class="state-msg">Loading ledger item #{formatLedgerId(itemId)}…</div>
  {:else if item}
    <section class="frontmatter" aria-label="Ledger frontmatter">
      <div class="fm-row">
        <span class="fm-key">id</span>
        <span class="fm-val">{formatLedgerId(item.id)}</span>
        <span class="fm-key">kind</span>
        <span class="fm-val">{item.kind}</span>
        <span class="fm-key">status</span>
        <span class="fm-val status-text-{item.status}">{item.status}</span>
      </div>
      <div class="fm-row">
        <span class="fm-key">created</span>
        <span class="fm-val">{item.created || '—'}</span>
        {#if item.closed}
          <span class="fm-key">closed</span>
          <span class="fm-val">{item.closed}</span>
        {/if}
        {#if item.path}
          <span class="fm-key">file</span>
          <span class="fm-val truncate" title={item.path}>{item.path}</span>
        {/if}
      </div>
      {#if item.reason}
        <div class="fm-row">
          <span class="fm-key">reason</span>
          <span class="fm-val">{item.reason}</span>
        </div>
      {/if}
    </section>

    <div class="body-scroll">
      {#if item.body.trim()}
        <pre class="item-body">{item.body}</pre>
      {:else}
        <div class="state-msg">No body content yet.</div>
      {/if}
    </div>
  {:else}
    <div class="state-msg">Ledger item not found.</div>
  {/if}
</div>

<style>
  .ledger-pane {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
  }

  .pane-head {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px 12px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .head-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .title-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .item-id {
    color: var(--accent);
    font-weight: 600;
  }

  .agent-pill,
  .kind-pill,
  .status-pill {
    font-size: 11px;
    padding: 0 6px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
  }

  .status-pill.status-in-progress {
    color: var(--accent);
    border-color: var(--accent);
  }

  .status-pill.status-open {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 50%, transparent);
  }

  .status-pill.status-closed {
    color: var(--fg-dim);
  }

  .item-title {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    color: var(--fg);
    word-break: break-word;
  }

  .head-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .act {
    padding: 2px 7px;
    font-size: 11px;
  }

  .act.ok:hover:not(:disabled) {
    border-color: var(--ok);
    color: var(--ok);
  }

  .close-form,
  .retitle-form {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .close-form select {
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 3px 6px;
    font-family: inherit;
    font-size: 12px;
  }

  .close-form input,
  .retitle-form input {
    flex: 1;
    min-width: 0;
    font-size: 12px;
  }

  .err-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 12px;
    border-bottom: 1px solid var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    color: var(--err);
    font-size: 12px;
    flex-shrink: 0;
  }

  .frontmatter {
    display: flex;
    flex-direction: column;
    gap: 3px;
    padding: 6px 12px;
    border-bottom: 1px solid var(--border);
    background: color-mix(in srgb, var(--bg-elevated) 55%, transparent);
    font-size: 11px;
    flex-shrink: 0;
  }

  .fm-row {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    min-width: 0;
  }

  .fm-key {
    color: var(--fg-dim);
  }

  .fm-val {
    color: var(--fg);
    margin-right: 6px;
  }

  .status-text-in-progress {
    color: var(--accent);
  }

  .status-text-open {
    color: var(--ok);
  }

  .status-text-closed {
    color: var(--fg-dim);
  }

  .body-scroll {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 12px;
  }

  .item-body {
    margin: 0;
    font-family: var(--font-mono);
    font-size: 12px;
    line-height: 1.55;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--fg);
  }

  .state-msg {
    padding: 16px 12px;
    color: var(--fg-dim);
    font-size: 12px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
