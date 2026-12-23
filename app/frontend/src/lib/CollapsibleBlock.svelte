<script lang="ts">
  import { copyTextToClipboard } from './clipboard';
  import CollapsibleBlock from './CollapsibleBlock.svelte';
  import HighlightedText from './HighlightedText.svelte';
  import { countMatchesInText, formatToolJsonForSearch } from './search';
  import {
    computeLineDiff,
    toolStatusLabel,
    type DisplayCollapsibleBlock,
    type ToolCallBlock,
  } from './stream';

  interface Props {
    block: DisplayCollapsibleBlock;
    focused: boolean;
    focusedBlockId?: string | null;
    searchQuery?: string;
    blockMatchOffset?: number;
    blockMatchCount?: number;
    blockMatchOffsets?: Readonly<Record<string, number>>;
    blockMatchCounts?: Readonly<Record<string, number>>;
    activeMatchIndex?: number;
    onToggle: (id: string) => void;
    onFocus: (id: string) => void;
  }

  let {
    block,
    focused,
    focusedBlockId = null,
    searchQuery = '',
    blockMatchOffset = 0,
    blockMatchCount = 0,
    blockMatchOffsets = {},
    blockMatchCounts = {},
    activeMatchIndex = -1,
    onToggle,
    onFocus,
  }: Props = $props();

  let copiedKey = $state<string | null>(null);
  let copyTimer: ReturnType<typeof setTimeout> | null = null;

  $effect(() => {
    return () => {
      if (copyTimer) {
        clearTimeout(copyTimer);
        copyTimer = null;
      }
    };
  });

  async function handleCopy(key: string, text: string): Promise<void> {
    const ok = await copyTextToClipboard(text);
    if (!ok) return;
    copiedKey = key;
    if (copyTimer) clearTimeout(copyTimer);
    copyTimer = setTimeout(() => {
      if (copiedKey === key) copiedKey = null;
      copyTimer = null;
    }, 1500);
  }

  function singleLinePreview(text: string, maxLen = 72): string {
    const first = text.replace(/\s+/g, ' ').trim();
    if (first.length <= maxLen) return first;
    return `${first.slice(0, maxLen - 1)}…`;
  }

  function formatLocations(tool: ToolCallBlock): string {
    return tool.locations
      .map((loc) => (loc.line !== undefined ? `${loc.path}:${loc.line}` : loc.path))
      .join(', ');
  }

  let diffData = $derived(
    block.kind === 'diff' ? computeLineDiff(block.oldText, block.newText) : null,
  );

  // Precompute sub-field match offsets matching `getBlockSearchTexts(block)` in `search.ts`.
  let toolOffsets = $derived.by(() => {
    if (block.kind !== 'tool_call') {
      return { title: 0, input: 0, content: [] as number[], output: 0 };
    }
    let cursor = blockMatchOffset;
    const title = cursor;
    cursor += countMatchesInText(block.title, searchQuery);

    const input = cursor;
    if (block.rawInput !== undefined && block.rawInput !== null) {
      cursor += countMatchesInText(formatToolJsonForSearch(block.rawInput), searchQuery);
    }

    const content: number[] = [];
    for (const item of block.content) {
      content.push(cursor);
      if (item.type === 'text' && item.text) {
        cursor += countMatchesInText(item.text, searchQuery);
      }
    }

    const output = cursor;
    return { title, input, content, output };
  });

  let diffOffsets = $derived.by(() => {
    if (block.kind !== 'diff' || !diffData) {
      return { path: 0, lines: [] as number[] };
    }
    let cursor = blockMatchOffset;
    const path = cursor;
    cursor += countMatchesInText(block.path, searchQuery);
    const lines: number[] = [];
    for (const line of diffData.lines) {
      lines.push(cursor);
      cursor += countMatchesInText(line.text, searchQuery);
    }
    return { path, lines };
  });

  let a2aBodyOffset = $derived(
    block.kind === 'a2a_message'
      ? blockMatchOffset + countMatchesInText(block.summary, searchQuery)
      : 0,
  );

  let toolTextOutputsCombined = $derived.by(() => {
    if (block.kind !== 'tool_call') return '';
    return block.content
      .filter((item) => item.type === 'text' && item.text)
      .map((item) => item.text as string)
      .join('\n');
  });
</script>

<div
  class="block"
  class:focused
  class:expanded={!block.collapsed}
  class:tool-group={block.kind === 'tool_group'}
  class:tool-group-err={block.kind === 'tool_group' && block.counts.err > 0}
  class:tool-group-running={block.kind === 'tool_group' && block.counts.err === 0 && block.counts.running > 0}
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

    {#if block.kind === 'tool_group'}
      <span class="tag tool">tools</span>
      <span class="meta">({block.counts.total})</span>
      <span class="group-counts">
        {#if block.counts.running > 0}
          <span class="status status-in_progress">{block.counts.running} running</span>
        {/if}
        {#if block.counts.pending > 0}
          <span class="status status-pending">{block.counts.pending} pending</span>
        {/if}
        {#if block.counts.ok > 0}
          <span class="status status-completed">{block.counts.ok} ok</span>
        {/if}
        {#if block.counts.err > 0}
          <span class="status status-failed">{block.counts.err} err</span>
        {/if}
        {#if block.counts.diffs > 0}
          <span class="kind-pill">{block.counts.diffs} {block.counts.diffs === 1 ? 'diff' : 'diffs'}</span>
        {/if}
      </span>
      {#if block.previewTitle}
        <span class="summary-text muted">{block.previewTitle}</span>
      {/if}
      {#if block.collapsed && blockMatchCount > 0}
        <span class="match-pill">{blockMatchCount} {blockMatchCount === 1 ? 'hit' : 'hits'}</span>
      {/if}
    {:else if block.kind === 'thought'}
      <span class="tag thought">thought</span>
      <span class="summary-text muted">
        {singleLinePreview(block.text) || '(empty)'}
      </span>
      {#if block.collapsed && blockMatchCount > 0}
        <span class="match-pill">{blockMatchCount} {blockMatchCount === 1 ? 'hit' : 'hits'}</span>
      {/if}
      <span class="meta">{block.text.length}c</span>
    {:else if block.kind === 'tool_call'}
      <span class="tag tool">tool</span>
      <span class="status status-{block.status}">[{toolStatusLabel(block.status)}]</span>
      {#if block.toolKind}
        <span class="kind-pill">{block.toolKind}</span>
      {/if}
      <span class="summary-text">
        <HighlightedText
          text={block.title}
          query={searchQuery}
          baseMatchIndex={toolOffsets.title}
          {activeMatchIndex}
        />
      </span>
      {#if block.collapsed && blockMatchCount > 0}
        <span class="match-pill">{blockMatchCount} {blockMatchCount === 1 ? 'hit' : 'hits'}</span>
      {/if}
      {#if block.locations.length > 0}
        <span class="meta truncate-meta">{formatLocations(block)}</span>
      {/if}
    {:else if block.kind === 'diff'}
      <span class="tag diff">diff</span>
      <span class="summary-text">
        <HighlightedText
          text={block.path}
          query={searchQuery}
          baseMatchIndex={diffOffsets.path}
          {activeMatchIndex}
        />
      </span>
      {#if block.collapsed && blockMatchCount > 0}
        <span class="match-pill">{blockMatchCount} {blockMatchCount === 1 ? 'hit' : 'hits'}</span>
      {/if}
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
      <span class="summary-text muted">
        <HighlightedText
          text={block.summary}
          query={searchQuery}
          baseMatchIndex={blockMatchOffset}
          {activeMatchIndex}
        />
      </span>
      {#if block.collapsed && blockMatchCount > 0}
        <span class="match-pill">{blockMatchCount} {blockMatchCount === 1 ? 'hit' : 'hits'}</span>
      {/if}
    {/if}
  </button>

  {#if !block.collapsed}
    <div class="detail" class:group-detail={block.kind === 'tool_group'}>
      {#if block.kind === 'tool_group'}
        {#each block.blocks as child (child.id)}
          <CollapsibleBlock
            block={child}
            focused={focusedBlockId === child.id}
            {focusedBlockId}
            {searchQuery}
            blockMatchOffset={blockMatchOffsets[child.id] ?? 0}
            blockMatchCount={blockMatchCounts[child.id] ?? 0}
            {blockMatchOffsets}
            {blockMatchCounts}
            {activeMatchIndex}
            {onToggle}
            {onFocus}
          />
        {/each}
      {:else if block.kind === 'thought'}
        <pre class="pre thought-body"><HighlightedText
            text={block.text}
            query={searchQuery}
            baseMatchIndex={blockMatchOffset}
            {activeMatchIndex}
          /></pre>
      {:else if block.kind === 'tool_call'}
        {#if block.locations.length > 0}
          <div class="detail-row">
            <span class="label">files</span>
            <span class="value">{formatLocations(block)}</span>
          </div>
        {/if}

        {#if block.rawInput !== undefined && block.rawInput !== null}
          {@const inputText = formatToolJsonForSearch(block.rawInput)}
          <div class="detail-section">
            <div class="section-bar">
              <span class="label">input</span>
              <button
                type="button"
                class="copy-btn"
                onclick={() => void handleCopy('input', inputText)}
              >
                {copiedKey === 'input' ? 'Copied' : 'Copy'}
              </button>
            </div>
            <pre class="pre"><HighlightedText
                text={inputText}
                query={searchQuery}
                baseMatchIndex={toolOffsets.input}
                {activeMatchIndex}
              /></pre>
          </div>
        {/if}

        {#if block.content.length > 0}
          <div class="detail-section">
            <div class="section-bar">
              <span class="label">output</span>
              {#if toolTextOutputsCombined.length > 0}
                <button
                  type="button"
                  class="copy-btn"
                  onclick={() => void handleCopy('output', toolTextOutputsCombined)}
                >
                  {copiedKey === 'output' ? 'Copied' : 'Copy'}
                </button>
              {/if}
            </div>
            {#each block.content as item, idx (idx)}
              {#if item.type === 'text' && item.text}
                <pre class="pre"><HighlightedText
                    text={item.text}
                    query={searchQuery}
                    baseMatchIndex={toolOffsets.content[idx] ?? 0}
                    {activeMatchIndex}
                  /></pre>
              {:else if item.type === 'diff'}
                <div class="muted">[diff: {item.path ?? '(file)'} — see diff block below]</div>
              {:else if item.type === 'terminal'}
                <div class="muted">[terminal: {item.terminalId ?? 'attached'}]</div>
              {/if}
            {/each}
          </div>
        {/if}

        {#if block.rawOutput !== undefined && block.rawOutput !== null}
          {@const resultText = formatToolJsonForSearch(block.rawOutput)}
          <div class="detail-section">
            <div class="section-bar">
              <span class="label">result</span>
              <button
                type="button"
                class="copy-btn"
                onclick={() => void handleCopy('result', resultText)}
              >
                {copiedKey === 'result' ? 'Copied' : 'Copy'}
              </button>
            </div>
            <pre class="pre"><HighlightedText
                text={resultText}
                query={searchQuery}
                baseMatchIndex={toolOffsets.output}
                {activeMatchIndex}
              /></pre>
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
                <span class="diff-text">
                  <HighlightedText
                    text={line.text}
                    query={searchQuery}
                    baseMatchIndex={diffOffsets.lines[idx] ?? 0}
                    {activeMatchIndex}
                  />
                </span>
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
        <pre class="pre"><HighlightedText
            text={block.body}
            query={searchQuery}
            baseMatchIndex={a2aBodyOffset}
            {activeMatchIndex}
          /></pre>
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

  .block.tool-group-running {
    border-left-color: var(--accent);
  }

  .block.tool-group-err {
    border-left-color: var(--err);
  }

  .block.focused {
    border-left-color: var(--accent);
  }

  .group-counts {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .detail.group-detail {
    padding: 5px 6px 5px 8px;
    gap: 4px;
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

  .match-pill {
    font-size: 10px;
    padding: 0 4px;
    background: var(--match-bg);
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
    gap: 3px;
  }

  .section-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .copy-btn {
    font-size: 10px;
    padding: 0 6px;
    color: var(--fg-muted);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    line-height: 1.5;
  }

  .copy-btn:hover {
    color: var(--accent);
    border-color: var(--accent);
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
    background: color-mix(in srgb, var(--syn-add) 10%, transparent);
  }

  .diff-del {
    color: var(--err);
    background: color-mix(in srgb, var(--syn-del) 10%, transparent);
  }

  .muted {
    color: var(--fg-muted);
  }
</style>
