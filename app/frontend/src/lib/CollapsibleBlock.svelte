<script lang="ts">
  import {
    computeLineDiff,
    toolStatusLabel,
    type CollapsibleStreamBlock,
    type ToolCallBlock,
  } from './stream';

  interface Props {
    block: CollapsibleStreamBlock;
    focused: boolean;
    onToggle: (id: string) => void;
    onFocus: (id: string) => void;
  }

  let { block, focused, onToggle, onFocus }: Props = $props();

  function singleLinePreview(text: string, maxLen = 72): string {
    const first = text.replace(/\s+/g, ' ').trim();
    if (first.length <= maxLen) return first;
    return `${first.slice(0, maxLen - 1)}…`;
  }

  function formatJson(value: unknown): string {
    if (value === undefined || value === null) return '';
    if (typeof value === 'string') return value;
    try {
      return JSON.stringify(value, null, 2);
    } catch {
      return String(value);
    }
  }

  function formatLocations(tool: ToolCallBlock): string {
    return tool.locations
      .map((loc) => (loc.line !== undefined ? `${loc.path}:${loc.line}` : loc.path))
      .join(', ');
  }

  let diffData = $derived(
    block.kind === 'diff' ? computeLineDiff(block.oldText, block.newText) : null,
  );
</script>

<div
  class="block"
  class:focused
  class:expanded={!block.collapsed}
  class:a2a-incoming={block.kind === 'a2a_message' && block.direction !== 'outgoing'}
  class:a2a-outgoing={block.kind === 'a2a_message' && block.direction === 'outgoing'}
>
  <button
    type="button"
    class="summary"
    data-block-id={block.id}
    aria-expanded={!block.collapsed}
    onclick={() => onToggle(block.id)}
    onfocus={() => onFocus(block.id)}
  >
    <span class="caret" aria-hidden="true">{block.collapsed ? '▸' : '▾'}</span>

    {#if block.kind === 'thought'}
      <span class="tag thought">thought</span>
      <span class="summary-text muted">
        {singleLinePreview(block.text) || '(empty)'}
      </span>
      <span class="meta">{block.text.length}c</span>
    {:else if block.kind === 'tool_call'}
      <span class="tag tool">tool</span>
      <span class="status status-{block.status}">[{toolStatusLabel(block.status)}]</span>
      {#if block.toolKind}
        <span class="kind-pill">{block.toolKind}</span>
      {/if}
      <span class="summary-text">{block.title}</span>
      {#if block.locations.length > 0}
        <span class="meta truncate-meta">{formatLocations(block)}</span>
      {/if}
    {:else if block.kind === 'diff'}
      <span class="tag diff">diff</span>
      <span class="summary-text">{block.path}</span>
      {#if diffData}
        <span class="diff-stat">
          <span class="add">+{diffData.added}</span>
          <span class="del">-{diffData.removed}</span>
        </span>
      {/if}
    {:else if block.kind === 'a2a_message'}
      {@const isOutgoing = block.direction === 'outgoing'}
      <span class="tag a2a" class:a2a-out={isOutgoing}>
        [a2a {isOutgoing ? '→' : '←'} {isOutgoing ? (block.to || 'target') : block.from}]
      </span>
      <span class="summary-text muted">{block.summary}</span>
    {/if}
  </button>

  {#if !block.collapsed}
    <div class="detail">
      {#if block.kind === 'thought'}
        <pre class="pre thought-body">{block.text}</pre>
      {:else if block.kind === 'tool_call'}
        {#if block.locations.length > 0}
          <div class="detail-row">
            <span class="label">files</span>
            <span class="value">{formatLocations(block)}</span>
          </div>
        {/if}

        {#if block.rawInput !== undefined && block.rawInput !== null}
          <div class="detail-section">
            <div class="label">input</div>
            <pre class="pre">{formatJson(block.rawInput)}</pre>
          </div>
        {/if}

        {#if block.content.length > 0}
          <div class="detail-section">
            <div class="label">output</div>
            {#each block.content as item, idx (idx)}
              {#if item.type === 'text' && item.text}
                <pre class="pre">{item.text}</pre>
              {:else if item.type === 'diff'}
                <div class="muted">[diff: {item.path ?? '(file)'} — see diff block below]</div>
              {:else if item.type === 'terminal'}
                <div class="muted">[terminal: {item.terminalId ?? 'attached'}]</div>
              {/if}
            {/each}
          </div>
        {/if}

        {#if block.rawOutput !== undefined && block.rawOutput !== null}
          <div class="detail-section">
            <div class="label">result</div>
            <pre class="pre">{formatJson(block.rawOutput)}</pre>
          </div>
        {/if}

        {#if block.locations.length === 0 && block.rawInput === undefined && block.content.length === 0 && block.rawOutput === undefined}
          <div class="muted">(no details)</div>
        {/if}
      {:else if block.kind === 'diff' && diffData}
        {#if diffData.lines.length === 0}
          <div class="muted">(no changes)</div>
        {:else}
          <div class="diff-view">
            {#each diffData.lines as line, idx (idx)}
              <div class="diff-line diff-{line.kind}">
                <span class="diff-prefix" aria-hidden="true">
                  {line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}
                </span>
                <span class="diff-text">{line.text}</span>
              </div>
            {/each}
          </div>
        {/if}
      {:else if block.kind === 'a2a_message'}
        <div class="detail-row">
          <span class="label">dir</span>
          <span class="value">{block.direction === 'outgoing' ? 'outgoing' : 'incoming'}</span>
          <span class="label">from</span>
          <span class="value">
            {block.from}{#if block.fromThreadId && block.fromThreadId !== block.from}{' '}({block.fromThreadId}){/if}
          </span>
          {#if block.to}
            <span class="label">to</span>
            <span class="value">
              {block.to}{#if block.toThreadId && block.toThreadId !== block.to}{' '}({block.toThreadId}){/if}
            </span>
          {/if}
          {#if block.timestamp}
            <span class="label">at</span>
            <span class="value">{block.timestamp}</span>
          {/if}
        </div>
        <pre class="pre">{block.body}</pre>
      {/if}
    </div>
  {/if}
</div>

<style>
  .block {
    border-left: 2px solid var(--border);
    background: var(--bg-elevated);
  }

  .block.a2a-incoming {
    border-left-color: var(--ok);
  }

  .block.a2a-outgoing {
    border-left-color: var(--accent);
  }

  .block.focused {
    border-left-color: var(--accent);
  }

  .summary {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 3px 8px;
    border: 0;
    background: transparent;
    text-align: left;
    min-width: 0;
  }

  .summary:hover {
    background: var(--bg-hover);
  }

  .summary:focus-visible {
    outline: 1px solid var(--accent);
    outline-offset: -1px;
  }

  .caret {
    color: var(--fg-dim);
    flex-shrink: 0;
    width: 10px;
  }

  .tag {
    font-size: 11px;
    flex-shrink: 0;
    text-transform: lowercase;
  }

  .tag.thought {
    color: var(--fg-dim);
  }

  .tag.tool {
    color: var(--accent);
  }

  .tag.diff {
    color: var(--warn);
  }

  .tag.a2a {
    color: var(--ok);
    text-transform: none;
    font-weight: 600;
  }

  .tag.a2a.a2a-out {
    color: var(--accent);
  }

  .status {
    font-size: 11px;
    flex-shrink: 0;
  }

  .status-pending {
    color: var(--fg-dim);
  }

  .status-in_progress {
    color: var(--accent);
  }

  .status-completed {
    color: var(--ok);
  }

  .status-failed {
    color: var(--err);
  }

  .kind-pill {
    color: var(--fg-muted);
    font-size: 11px;
    flex-shrink: 0;
  }

  .a2a-route {
    color: var(--fg);
    flex-shrink: 0;
  }

  .summary-text {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .truncate-meta {
    max-width: 240px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .diff-stat {
    display: inline-flex;
    gap: 5px;
    font-size: 11px;
    flex-shrink: 0;
  }

  .add {
    color: var(--ok);
  }

  .del {
    color: var(--err);
  }

  .detail {
    border-top: 1px solid var(--border);
    padding: 6px 10px;
    background: var(--bg);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .detail-row {
    display: flex;
    align-items: baseline;
    gap: 8px;
    flex-wrap: wrap;
    font-size: 12px;
  }

  .detail-section {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .label {
    color: var(--fg-dim);
    font-size: 11px;
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }

  .value {
    color: var(--fg-muted);
    word-break: break-all;
  }

  .pre {
    margin: 0;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: inherit;
    font-size: 12px;
    line-height: 1.4;
    max-height: 360px;
    overflow-y: auto;
  }

  .thought-body {
    color: var(--fg-muted);
  }

  .diff-view {
    font-size: 12px;
    line-height: 1.4;
    max-height: 360px;
    overflow: auto;
  }

  .diff-line {
    display: flex;
    gap: 6px;
    padding: 0 4px;
    white-space: pre-wrap;
    word-break: break-word;
  }

  .diff-prefix {
    user-select: none;
    flex-shrink: 0;
    width: 10px;
  }

  .diff-text {
    flex: 1;
    min-width: 0;
  }

  .diff-context {
    color: var(--fg-muted);
  }

  .diff-add {
    color: var(--ok);
    background: rgba(63, 185, 80, 0.1);
  }

  .diff-del {
    color: var(--err);
    background: rgba(248, 81, 73, 0.1);
  }

  .muted {
    color: var(--fg-muted);
  }
</style>
