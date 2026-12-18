<script lang="ts">
  import { findRejectOption, permissionOptionHotkey } from './commands';
  import { computeLineDiff } from './stream';
  import type { PermissionOption, PermissionRequest, PermissionResponse } from './types';

  interface Props {
    request: PermissionRequest;
    queueCount: number;
    busy: boolean;
    onRespond: (response: PermissionResponse) => void;
    onCancelTurn: () => void;
  }

  let { request, queueCount, busy, onRespond, onCancelTurn }: Props = $props();

  let hasRejectOption = $derived(findRejectOption(request.options) !== undefined);

  function formatInputPreview(raw: unknown): string {
    if (raw === undefined || raw === null) return '';
    if (typeof raw === 'string') return raw;
    try {
      const json = JSON.stringify(raw);
      return json.length > 220 ? `${json.slice(0, 219)}…` : json;
    } catch {
      return String(raw);
    }
  }

  function handleOptionClick(option: PermissionOption): void {
    if (busy) return;
    onRespond({
      requestId: request.requestId,
      optionId: option.optionId,
      outcome: 'selected',
    });
  }
</script>

<section class="perm" aria-label="Permission request">
  <div class="perm-head">
    <div class="perm-title-row">
      <span class="perm-tag">[perm]</span>
      {#if request.toolKind}
        <span class="perm-kind">{request.toolKind}</span>
      {/if}
      <span class="perm-title">{request.title}</span>
      {#if queueCount > 1}
        <span class="perm-queue">+{queueCount - 1} queued</span>
      {/if}
    </div>
    <span class="perm-hint">y allow once · a session · n/Esc deny</span>
  </div>

  {#if request.locations && request.locations.length > 0}
    <div class="perm-detail">
      {request.locations
        .map((loc) => (loc.line !== undefined ? `${loc.path}:${loc.line}` : loc.path))
        .join(', ')}
    </div>
  {/if}

  {#if request.rawInput !== undefined && request.rawInput !== null}
    <div class="perm-detail code">{formatInputPreview(request.rawInput)}</div>
  {/if}

  {#if request.content && request.content.length > 0}
    <div class="perm-content">
      {#each request.content as item, idx (idx)}
        {#if item.type === 'diff'}
          {@const diff = computeLineDiff(item.oldText ?? '', item.newText ?? '')}
          <div class="perm-diff">
            <div class="perm-diff-head">
              <span class="perm-diff-path">{item.path || 'diff'}</span>
              <span class="perm-diff-stats">
                <span class="add">+{diff.added}</span>
                <span class="del">-{diff.removed}</span>
              </span>
            </div>
            <pre class="perm-diff-body">{#each diff.lines.slice(0, 80) as line, li (li)}<span class="dline dline-{line.kind}">{line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}{line.text}
</span>{/each}{#if diff.lines.length > 80}<span class="dline dline-context">… ({diff.lines.length - 80} more lines)</span>{/if}</pre>
          </div>
        {:else if item.type === 'text' && item.text}
          <div class="perm-detail code">{item.text.length > 400 ? `${item.text.slice(0, 399)}…` : item.text}</div>
        {/if}
      {/each}
    </div>
  {/if}

  <div class="perm-actions">
    {#each request.options as option (option.optionId)}
      {@const hotkey = permissionOptionHotkey(option, request.options)}
      <button
        type="button"
        class="perm-btn kind-{option.kind}"
        disabled={busy}
        onclick={() => handleOptionClick(option)}
      >
        {#if hotkey}
          <span class="key">[{hotkey}]</span>
        {/if}
        <span>{option.name}</span>
      </button>
    {/each}

    {#if !hasRejectOption}
      <button type="button" class="perm-btn kind-reject_once" disabled={busy} onclick={onCancelTurn}>
        <span class="key">[n/Esc]</span>
        <span>Cancel turn</span>
      </button>
    {/if}
  </div>
</section>

<style>
  .perm {
    border-top: 1px solid var(--warn);
    border-bottom: 1px solid var(--border);
    background: color-mix(in srgb, var(--warn) 8%, transparent);
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
    flex-shrink: 0;
  }

  .perm-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
  }

  .perm-title-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .perm-tag {
    color: var(--warn);
    font-weight: 600;
    flex-shrink: 0;
  }

  .perm-kind {
    color: var(--fg-muted);
    font-size: 11px;
    flex-shrink: 0;
  }

  .perm-title {
    color: var(--fg);
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .perm-queue {
    color: var(--warn);
    font-size: 11px;
    border: 1px solid var(--warn);
    padding: 0 4px;
    flex-shrink: 0;
  }

  .perm-hint {
    color: var(--fg-muted);
    font-size: 11px;
    flex-shrink: 0;
  }

  .perm-detail {
    color: var(--fg-muted);
    font-size: 12px;
    word-break: break-all;
  }

  .perm-detail.code {
    color: var(--fg);
    background: var(--bg);
    border: 1px solid var(--border);
    padding: 4px 6px;
    white-space: pre-wrap;
    word-break: break-word;
  }

  .perm-content {
    display: flex;
    flex-direction: column;
    gap: 6px;
    max-height: 220px;
    overflow: auto;
  }

  .perm-diff {
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .perm-diff-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 2px 6px;
    border-bottom: 1px solid var(--border);
    font-size: 11px;
    color: var(--fg-muted);
  }

  .perm-diff-path {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .perm-diff-stats {
    display: inline-flex;
    gap: 6px;
    flex-shrink: 0;
  }

  .perm-diff-stats .add {
    color: var(--ok);
  }

  .perm-diff-stats .del {
    color: var(--err);
  }

  .perm-diff-body {
    margin: 0;
    padding: 4px 6px;
    font-size: 11px;
    line-height: 1.35;
    overflow-x: auto;
  }

  .dline {
    display: block;
    white-space: pre;
  }

  .dline-add {
    color: var(--ok);
    background: rgba(63, 185, 80, 0.1);
  }

  .dline-del {
    color: var(--err);
    background: rgba(248, 81, 73, 0.1);
  }

  .dline-context {
    color: var(--fg-muted);
  }

  .perm-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .perm-btn {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    font-size: 12px;
  }

  .key {
    color: var(--accent);
    font-weight: 600;
  }

  .kind-allow_once:hover:not(:disabled),
  .kind-allow_always:hover:not(:disabled) {
    border-color: var(--ok);
    color: var(--ok);
  }

  .kind-reject_once:hover:not(:disabled),
  .kind-reject_always:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }
</style>
