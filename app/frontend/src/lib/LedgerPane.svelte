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

  type InlineToken =
    | { kind: 'text'; text: string }
    | { kind: 'code'; text: string }
    | { kind: 'strong'; text: string }
    | { kind: 'em'; text: string };

  type BodyBlock =
    | { kind: 'paragraph'; tokens: InlineToken[] }
    | { kind: 'code'; lang: string; code: string }
    | { kind: 'quote'; tokens: InlineToken[] }
    | { kind: 'hr' }
    | {
        kind: 'list';
        ordered: boolean;
        items: { checked?: boolean; marker?: string; tokens: InlineToken[] }[];
      };

  interface BodySection {
    heading: string;
    level: number;
    blocks: BodyBlock[];
  }

  function tokenizeInline(text: string): InlineToken[] {
    const tokens: InlineToken[] = [];
    const pattern = /(`[^`\n]+`|\*\*[^*\n]+\*\*|\*[^*\n]+\*)/g;
    let lastIndex = 0;
    let match: RegExpExecArray | null;

    while ((match = pattern.exec(text)) !== null) {
      if (match.index > lastIndex) {
        tokens.push({ kind: 'text', text: text.slice(lastIndex, match.index) });
      }
      const raw = match[0];
      if (raw.startsWith('`') && raw.endsWith('`')) {
        tokens.push({ kind: 'code', text: raw.slice(1, -1) });
      } else if (raw.startsWith('**') && raw.endsWith('**')) {
        tokens.push({ kind: 'strong', text: raw.slice(2, -2) });
      } else if (raw.startsWith('*') && raw.endsWith('*')) {
        tokens.push({ kind: 'em', text: raw.slice(1, -1) });
      } else {
        tokens.push({ kind: 'text', text: raw });
      }
      lastIndex = match.index + raw.length;
    }

    if (lastIndex < text.length) {
      tokens.push({ kind: 'text', text: text.slice(lastIndex) });
    }
    return tokens;
  }

  function parseMarkdownSections(raw: string): BodySection[] {
    const normalized = raw.replace(/\r\n/g, '\n').trim();
    if (!normalized) return [];

    const lines = normalized.split('\n');
    const sections: BodySection[] = [];
    let current: BodySection = { heading: '', level: 2, blocks: [] };
    let paraLines: string[] = [];
    let quoteLines: string[] = [];
    let listAcc: {
      ordered: boolean;
      items: { checked?: boolean; marker?: string; tokens: InlineToken[] }[];
    } | null = null;
    let fence: { char: string; len: number; lang: string; lines: string[] } | null = null;

    const flushPara = (): void => {
      if (paraLines.length === 0) return;
      current.blocks.push({ kind: 'paragraph', tokens: tokenizeInline(paraLines.join(' ')) });
      paraLines = [];
    };

    const flushQuote = (): void => {
      if (quoteLines.length === 0) return;
      current.blocks.push({ kind: 'quote', tokens: tokenizeInline(quoteLines.join(' ')) });
      quoteLines = [];
    };

    const flushList = (): void => {
      if (!listAcc) return;
      current.blocks.push({ kind: 'list', ordered: listAcc.ordered, items: listAcc.items });
      listAcc = null;
    };

    const flushAll = (): void => {
      flushPara();
      flushQuote();
      flushList();
    };

    for (const line of lines) {
      if (fence) {
        const closeMatch = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(line);
        if (closeMatch && closeMatch[1][0] === fence.char && closeMatch[1].length >= fence.len) {
          current.blocks.push({ kind: 'code', lang: fence.lang, code: fence.lines.join('\n') });
          fence = null;
        } else {
          fence.lines.push(line);
        }
        continue;
      }

      const openFence = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)$/.exec(line);
      if (openFence) {
        flushAll();
        const marker = openFence[1];
        fence = {
          char: marker[0],
          len: marker.length,
          lang: openFence[2].trim().split(/\s+/)[0] ?? '',
          lines: [],
        };
        continue;
      }

      const headingMatch = /^(#{1,4})\s+(.+?)\s*$/.exec(line);
      if (headingMatch) {
        flushAll();
        if (current.heading || current.blocks.length > 0) {
          sections.push(current);
        }
        current = {
          heading: headingMatch[2],
          level: headingMatch[1].length,
          blocks: [],
        };
        continue;
      }

      if (/^\s*$/.test(line)) {
        flushAll();
        continue;
      }

      if (/^\s*(?:---+|\*\*\*+|___+)\s*$/.test(line)) {
        flushAll();
        current.blocks.push({ kind: 'hr' });
        continue;
      }

      const quoteMatch = /^\s*>\s?(.*)$/.exec(line);
      if (quoteMatch) {
        flushPara();
        flushList();
        quoteLines.push(quoteMatch[1]);
        continue;
      }

      const unorderedMatch = /^\s*[-*+]\s+(.*)$/.exec(line);
      if (unorderedMatch) {
        flushPara();
        flushQuote();
        if (!listAcc || listAcc.ordered) {
          flushList();
          listAcc = { ordered: false, items: [] };
        }
        const rawItem = unorderedMatch[1];
        const taskMatch = /^\[( |x|X)\]\s+(.*)$/.exec(rawItem);
        if (taskMatch) {
          listAcc.items.push({
            checked: taskMatch[1].toLowerCase() === 'x',
            tokens: tokenizeInline(taskMatch[2]),
          });
        } else {
          listAcc.items.push({ tokens: tokenizeInline(rawItem) });
        }
        continue;
      }

      const orderedMatch = /^\s*(\d+)[.)]\s+(.*)$/.exec(line);
      if (orderedMatch) {
        flushPara();
        flushQuote();
        if (!listAcc || !listAcc.ordered) {
          flushList();
          listAcc = { ordered: true, items: [] };
        }
        listAcc.items.push({
          marker: `${orderedMatch[1]}.`,
          tokens: tokenizeInline(orderedMatch[2]),
        });
        continue;
      }

      flushQuote();
      flushList();
      paraLines.push(line.trim());
    }

    if (fence) {
      current.blocks.push({ kind: 'code', lang: fence.lang, code: fence.lines.join('\n') });
    }
    flushAll();
    if (current.heading || current.blocks.length > 0) {
      sections.push(current);
    }

    return sections;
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
  let viewMode = $state<'formatted' | 'raw'>('formatted');

  // Close form state
  let showCloseForm = $state(false);
  let closePrefix = $state<CloseReasonPrefix>('done');
  let closeText = $state('');

  // Inline retitle state
  let editingTitle = $state(false);
  let draftTitle = $state('');

  let loadSeq = 0;

  let parsedSections = $derived(item?.body ? parseMarkdownSections(item.body) : []);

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

<div class="ledger-pane" data-slot="ledger-pane">
  <header class="pane-toolbar">
    <div class="breadcrumb">
      <span class="agent-pill">{agent}</span>
      <span class="crumb-sep" aria-hidden="true">/</span>
      <span class="item-id" translate="no">#{formatLedgerId(itemId)}</span>
      {#if item}
        <span class="status-pill status-{item.status}" data-state={item.status}>
          <span class="status-dot" aria-hidden="true"></span>
          <span>{item.status}</span>
        </span>
        <span class="kind-pill">{item.kind}</span>
      {/if}
    </div>

    <div class="toolbar-actions">
      {#if item && item.status === 'open'}
        <button type="button" class="btn-primary" disabled={busy} onclick={() => void handleStart()}>
          Start
        </button>
      {/if}
      {#if item && item.status !== 'closed'}
        <button
          type="button"
          class="btn-quiet"
          class:active={showCloseForm}
          disabled={busy}
          onclick={() => (showCloseForm = !showCloseForm)}
        >
          {showCloseForm ? 'Cancel Close' : 'Close'}
        </button>
      {/if}
      {#if item && item.status !== 'open'}
        <button type="button" class="btn-quiet" disabled={busy} onclick={() => void handleReopen()}>
          Reopen
        </button>
      {/if}
      {#if item && !editingTitle}
        <button type="button" class="btn-quiet" disabled={busy} onclick={beginRetitle}>
          Retitle
        </button>
      {/if}
      {#if item && item.body.trim()}
        <div class="mode-switch" role="group" aria-label="Body display mode">
          <button
            type="button"
            class="mode-btn"
            class:active={viewMode === 'formatted'}
            aria-pressed={viewMode === 'formatted'}
            onclick={() => (viewMode = 'formatted')}
          >
            Formatted
          </button>
          <button
            type="button"
            class="mode-btn"
            class:active={viewMode === 'raw'}
            aria-pressed={viewMode === 'raw'}
            onclick={() => (viewMode = 'raw')}
          >
            Raw
          </button>
        </div>
      {/if}
      <button
        type="button"
        class="icon-btn"
        disabled={loading || busy}
        onclick={() => void loadItem()}
        title="Refresh ledger item"
        aria-label="Refresh ledger item"
      >
        <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path
            d="M13.5 8a5.5 5.5 0 1 1-1.45-3.72M13.5 2.5v2.75h-2.75"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
      </button>
    </div>
  </header>

  {#if error}
    <div class="err-banner" role="alert">
      <span>{error}</span>
      <button type="button" class="dismiss-btn" onclick={() => (error = null)} aria-label="Dismiss error">
        ×
      </button>
    </div>
  {/if}

  <div class="pane-scroll">
    <div class="issue-shell">
      {#if loading && !item}
        <div class="state-card">Loading ledger item #{formatLedgerId(itemId)}…</div>
      {:else if item}
        <div class="issue-header">
          {#if editingTitle}
            <form class="retitle-form" onsubmit={handleRetitleSubmit}>
              <input
                type="text"
                class="title-input"
                bind:value={draftTitle}
                aria-label="New ledger item title"
                autocomplete="off"
                disabled={busy}
                required
              />
              <div class="form-btns">
                <button type="submit" class="btn-primary" disabled={busy || !draftTitle.trim()}>
                  Save
                </button>
                <button type="button" class="btn-quiet" onclick={() => (editingTitle = false)}>
                  Cancel
                </button>
              </div>
            </form>
          {:else}
            <h2 class="issue-title">{item.title}</h2>
          {/if}

          {#if showCloseForm && item.status !== 'closed'}
            <form class="close-card" onsubmit={handleCloseSubmit}>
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
                class="field-input"
                bind:value={closeText}
                placeholder="Short reason (e.g. merged in abc1234)…"
                aria-label="Close reason summary"
                autocomplete="off"
                disabled={busy}
                required
              />
              <button type="submit" class="btn-primary" disabled={busy || !closeText.trim()}>
                Confirm Close
              </button>
            </form>
          {/if}

          <section class="meta-strip" aria-label="Ledger metadata">
            <div class="meta-chip">
              <span class="meta-k">ID</span>
              <span class="meta-v mono">{formatLedgerId(item.id)}</span>
            </div>
            <div class="meta-chip">
              <span class="meta-k">Status</span>
              <span class="meta-v status-text-{item.status}">{item.status}</span>
            </div>
            <div class="meta-chip">
              <span class="meta-k">Kind</span>
              <span class="meta-v">{item.kind}</span>
            </div>
            <div class="meta-chip">
              <span class="meta-k">Created</span>
              <span class="meta-v mono">{item.created || '—'}</span>
            </div>
            {#if item.closed}
              <div class="meta-chip">
                <span class="meta-k">Closed</span>
                <span class="meta-v mono">{item.closed}</span>
              </div>
            {/if}
            {#if item.path}
              <div class="meta-chip meta-file" title={item.path}>
                <span class="meta-k">File</span>
                <span class="meta-v mono truncate">{item.path}</span>
              </div>
            {/if}
          </section>

          {#if item.reason}
            <div class="reason-callout">
              <span class="reason-label">Resolution</span>
              <span class="reason-text">{item.reason}</span>
            </div>
          {/if}
        </div>

        <div class="issue-body">
          {#if !item.body.trim()}
            <div class="empty-body">No details or log entries yet.</div>
          {:else if viewMode === 'raw'}
            <pre class="raw-body">{item.body}</pre>
          {:else}
            {#each parsedSections as sec, sIdx (`${sIdx}:${sec.heading}`)}
              <section class="md-section" class:has-divider={sIdx > 0}>
                {#if sec.heading}
                  <h3 class="md-heading level-{sec.level}">{sec.heading}</h3>
                {/if}
                <div class="md-blocks">
                  {#each sec.blocks as block, bIdx (bIdx)}
                    {#if block.kind === 'paragraph'}
                      <p class="md-p">
                        {#each block.tokens as tok, tIdx (tIdx)}
                          {#if tok.kind === 'code'}
                            <code class="inline-code">{tok.text}</code>
                          {:else if tok.kind === 'strong'}
                            <strong>{tok.text}</strong>
                          {:else if tok.kind === 'em'}
                            <em>{tok.text}</em>
                          {:else}
                            {tok.text}
                          {/if}
                        {/each}
                      </p>
                    {:else if block.kind === 'quote'}
                      <blockquote class="md-quote">
                        {#each block.tokens as tok, tIdx (tIdx)}
                          {#if tok.kind === 'code'}
                            <code class="inline-code">{tok.text}</code>
                          {:else if tok.kind === 'strong'}
                            <strong>{tok.text}</strong>
                          {:else if tok.kind === 'em'}
                            <em>{tok.text}</em>
                          {:else}
                            {tok.text}
                          {/if}
                        {/each}
                      </blockquote>
                    {:else if block.kind === 'list'}
                      <ul class="md-list" class:ordered={block.ordered}>
                        {#each block.items as li, lIdx (lIdx)}
                          <li class="md-li">
                            {#if li.checked !== undefined}
                              <span
                                class="task-box"
                                class:checked={li.checked}
                                aria-label={li.checked ? 'Completed' : 'Incomplete'}
                              >
                                {li.checked ? '✓' : ''}
                              </span>
                            {:else if block.ordered && li.marker}
                              <span class="list-marker ordered-num">{li.marker}</span>
                            {:else}
                              <span class="list-marker bullet" aria-hidden="true"></span>
                            {/if}
                            <span class="li-text">
                              {#each li.tokens as tok, tIdx (tIdx)}
                                {#if tok.kind === 'code'}
                                  <code class="inline-code">{tok.text}</code>
                                {:else if tok.kind === 'strong'}
                                  <strong>{tok.text}</strong>
                                {:else if tok.kind === 'em'}
                                  <em>{tok.text}</em>
                                {:else}
                                  {tok.text}
                                {/if}
                              {/each}
                            </span>
                          </li>
                        {/each}
                      </ul>
                    {:else if block.kind === 'hr'}
                      <hr class="md-hr" />
                    {:else if block.kind === 'code'}
                      <div class="code-well" translate="no">
                        {#if block.lang}
                          <div class="code-lang">{block.lang}</div>
                        {/if}
                        <pre class="code-pre"><code>{block.code}</code></pre>
                      </div>
                    {/if}
                  {/each}
                </div>
              </section>
            {/each}
          {/if}
        </div>
      {:else}
        <div class="state-card">Ledger item not found.</div>
      {/if}
    </div>
  </div>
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
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
  }

  .pane-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 10px;
    padding: 10px 18px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
  }

  .breadcrumb {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    min-width: 0;
  }

  .agent-pill {
    font-size: 11.5px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg);
  }

  .crumb-sep {
    color: var(--fg-dim);
    font-size: 12px;
  }

  .item-id {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 12px;
    font-weight: 600;
    color: var(--fg-muted);
  }

  .status-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 11px;
    font-weight: 600;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
  }

  .status-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: currentColor;
  }

  .status-pill.status-in-progress {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .status-pill.status-open {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .status-pill.status-closed {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-dim);
  }

  .kind-pill {
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
  }

  .toolbar-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .btn-primary {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 5px 11px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: var(--accent);
    color: var(--accent-fg, #fff);
    font-size: 12px;
    font-weight: 600;
    cursor: pointer;
    touch-action: manipulation;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-primary:hover:not(:disabled) {
    opacity: 0.92;
    background: var(--accent);
    border-color: transparent;
  }

  .btn-quiet {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 5px 10px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    color: var(--fg-muted);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-quiet:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border);
  }

  .btn-quiet.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .mode-switch {
    display: inline-flex;
    padding: 2px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    gap: 2px;
  }

  .mode-btn {
    border: 0;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 500;
    padding: 3px 7px;
    border-radius: var(--radius-xs, 4px);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mode-btn:hover:not(.active) {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .mode-btn.active {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg);
    font-weight: 600;
  }

  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .err-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 8px 18px;
    border-bottom: 1px solid color-mix(in srgb, var(--err) 26%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
    font-size: 12px;
    flex-shrink: 0;
  }

  .dismiss-btn {
    border: 0;
    background: transparent;
    color: inherit;
    padding: 2px 6px;
    border-radius: var(--radius-xs, 4px);
    font-size: 14px;
    line-height: 1;
    cursor: pointer;
  }

  .dismiss-btn:hover {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .pane-scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 24px 28px 44px;
  }

  .issue-shell {
    max-width: 800px;
    width: 100%;
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    gap: 20px;
  }

  .issue-header {
    display: flex;
    flex-direction: column;
    gap: 14px;
    padding-bottom: 18px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .issue-title {
    margin: 0;
    font-size: var(--text-xl, 20px);
    font-weight: 650;
    letter-spacing: -0.02em;
    line-height: 1.28;
    color: var(--fg);
    text-wrap: balance;
    word-break: break-word;
  }

  .retitle-form {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .title-input {
    flex: 1 1 280px;
    min-width: 0;
    font-size: 16px;
    font-weight: 600;
    padding: 7px 10px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    color: var(--fg);
  }

  .form-btns {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .close-card {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .field-input {
    flex: 1 1 200px;
    min-width: 0;
    font-size: 12px;
    padding: 5px 9px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg);
  }

  .meta-strip {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .meta-chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 9px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 11.5px;
    max-width: 100%;
    min-width: 0;
  }

  .meta-file {
    max-width: 340px;
  }

  .meta-k {
    color: var(--fg-dim);
    font-weight: 500;
    flex-shrink: 0;
  }

  .meta-v {
    color: var(--fg);
    font-weight: 500;
    min-width: 0;
  }

  .mono {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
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

  .reason-callout {
    display: flex;
    align-items: baseline;
    gap: 8px;
    padding: 8px 12px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 12px;
    line-height: 1.45;
  }

  .reason-label {
    font-size: 10.5px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .reason-text {
    color: var(--fg);
    word-break: break-word;
  }

  /* Readable Markdown Body */
  .issue-body {
    display: flex;
    flex-direction: column;
    gap: 0;
  }

  .md-section {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .md-section.has-divider {
    margin-top: 20px;
    padding-top: 20px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .md-heading {
    margin: 0;
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--fg);
    scroll-margin-top: 16px;
    text-wrap: balance;
  }

  .md-heading.level-1 {
    font-size: 16px;
  }

  .md-heading.level-2 {
    font-size: 14px;
  }

  .md-heading.level-3,
  .md-heading.level-4 {
    font-size: 13px;
    color: var(--fg-muted);
  }

  .md-blocks {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .md-hr {
    border: 0;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    margin: 4px 0;
  }

  .md-p {
    margin: 0;
    font-size: 13.5px;
    line-height: 1.65;
    color: var(--fg);
    max-width: 72ch;
    text-wrap: pretty;
    word-break: break-word;
  }

  .md-quote {
    margin: 0;
    padding: 6px 12px;
    border-left: 2px solid var(--accent);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-radius: 0 var(--radius-sm, 6px) var(--radius-sm, 6px) 0;
    color: var(--fg-muted);
    font-size: 13px;
    line-height: 1.6;
  }

  .md-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .md-li {
    display: flex;
    align-items: baseline;
    gap: 9px;
    font-size: 13.5px;
    line-height: 1.6;
    color: var(--fg);
  }

  .list-marker.bullet {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: var(--fg-dim);
    flex-shrink: 0;
    transform: translateY(-2px);
  }

  .list-marker.ordered-num {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11.5px;
    color: var(--fg-dim);
    min-width: 18px;
    flex-shrink: 0;
  }

  .task-box {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 14px;
    height: 14px;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid var(--border-strong);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    font-size: 10px;
    font-weight: 700;
    flex-shrink: 0;
    transform: translateY(1px);
  }

  .task-box.checked {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-color: color-mix(in srgb, var(--ok) 45%, transparent);
    color: var(--ok);
  }

  .li-text {
    min-width: 0;
    word-break: break-word;
  }

  .inline-code {
    font-family: var(--font-mono);
    font-size: 0.88em;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
  }

  .code-well {
    border-radius: var(--radius-md, 8px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    overflow: hidden;
  }

  .code-lang {
    padding: 4px 10px;
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .code-pre,
  .raw-body {
    margin: 0;
    padding: 12px 14px;
    font-family: var(--font-mono);
    font-size: 12px;
    line-height: 1.55;
    overflow-x: auto;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--fg);
  }

  .raw-body {
    border-radius: var(--radius-md, 8px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .empty-body,
  .state-card {
    padding: 28px 18px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-dim);
    font-size: 13px;
    text-align: center;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .btn-primary:focus-visible,
  .btn-quiet:focus-visible,
  .mode-btn:focus-visible,
  .icon-btn:focus-visible,
  .dismiss-btn:focus-visible,
  .title-input:focus-visible,
  .field-input:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  @media (prefers-reduced-motion: reduce) {
    .btn-primary,
    .btn-quiet,
    .mode-btn,
    .icon-btn {
      transition: none;
    }
  }
</style>
