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

<section class="perm" data-slot="permission-prompt" aria-label="Permission request">
  <div class="perm-head">
    <div class="perm-title-row">
      <span class="perm-badge">
        <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
          <path
            d="M6 1.2L10.2 2.8V5.8C10.2 8.2 8.4 10.1 6 10.9C3.6 10.1 1.8 8.2 1.8 5.8V2.8L6 1.2Z"
            stroke="currentColor"
            stroke-width="1.25"
            stroke-linejoin="round"
          />
        </svg>
        Permission
      </span>
      {#if request.toolKind}
        <span class="perm-kind">{request.toolKind}</span>
      {/if}
      <span class="perm-title">{request.title}</span>
      {#if queueCount > 1}
        <span class="perm-queue tabular-nums">+{queueCount - 1} queued</span>
      {/if}
    </div>
    <span class="perm-hint">
      <kbd>y</kbd> allow · <kbd>a</kbd> session · <kbd>n</kbd>/<kbd>Esc</kbd> deny
    </span>
  </div>

  {#if request.locations && request.locations.length > 0}
    <div class="perm-detail perm-locations">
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
              <span class="perm-diff-stats tabular-nums">
                <span class="add">+{diff.added}</span>
                <span class="del">-{diff.removed}</span>
              </span>
            </div>
            <pre class="perm-diff-body">{#each diff.lines.slice(0, 80) as line, li (li)}<span class="dline dline-{line.kind}">{line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}{line.text}
</span>{/each}{#if diff.lines.length > 80}<span class="dline dline-context">… ({diff.lines.length - 80} more lines)</span>{/if}</pre>
          </div>
        {:else if item.type === 'text' && item.text}
          <div class="perm-detail code">
            {item.text.length > 400 ? `${item.text.slice(0, 399)}…` : item.text}
          </div>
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
        <span>{option.name}</span>
        {#if hotkey}
          <kbd class="key">{hotkey}</kbd>
        {/if}
      </button>
    {/each}

    {#if !hasRejectOption}
      <button type="button" class="perm-btn kind-reject_once" disabled={busy} onclick={onCancelTurn}>
        <span>Cancel Turn</span>
        <kbd class="key">Esc</kbd>
      </button>
    {/if}
  </div>
</section>

<style>
  .perm {
    width: min(calc(100% - 24px), 820px);
    align-self: center;
    margin: 8px 12px 4px;
    border: 1px solid color-mix(in srgb, var(--warn) 30%, var(--border));
    border-radius: var(--radius-lg);
    background: var(--bg-surface);
    box-shadow: var(--shadow-sm);
    padding: 12px 14px;
    display: flex;
    flex-direction: column;
    gap: 9px;
    flex-shrink: 0;
    font-family: var(--font-sans);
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
    gap: 7px;
    min-width: 0;
    flex: 1;
  }

  .perm-badge {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--text-xs);
    font-weight: 600;
    color: var(--warn);
    background: var(--warn-soft);
    border-radius: var(--radius-pill);
    padding: 2px 8px;
    line-height: 1.35;
    flex-shrink: 0;
  }

  .perm-kind {
    color: var(--fg-muted);
    background: var(--bg-hover);
    border-radius: var(--radius-pill);
    padding: 2px 7px;
    font-size: var(--text-xs);
    font-weight: 500;
    line-height: 1.35;
    flex-shrink: 0;
  }

  .perm-title {
    color: var(--fg);
    font-size: var(--text-base);
    font-weight: 600;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .perm-queue {
    color: var(--warn);
    background: var(--warn-soft);
    border-radius: var(--radius-pill);
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 7px;
    flex-shrink: 0;
  }

  .perm-hint {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    color: var(--fg-dim);
    font-size: var(--text-xs);
    flex-shrink: 0;
  }

  .perm-hint kbd {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-muted);
    background: var(--bg-subtle);
    border: 1px solid var(--border);
    border-radius: var(--radius-xs);
    padding: 0 4px;
    line-height: 1.45;
  }

  .perm-detail {
    color: var(--fg-muted);
    font-size: var(--text-sm);
    word-break: break-all;
  }

  .perm-locations {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--fg-muted);
  }

  .perm-detail.code {
    color: var(--fg);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle);
    border-radius: var(--radius-sm);
    padding: 7px 9px;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: 1.45;
    white-space: pre-wrap;
    word-break: break-word;
    max-height: 140px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .perm-content {
    display: flex;
    flex-direction: column;
    gap: 6px;
    max-height: 220px;
    overflow: auto;
    overscroll-behavior: contain;
  }

  .perm-diff {
    border: 1px solid var(--border-subtle);
    border-radius: var(--radius-md);
    background: var(--bg-code);
    overflow: hidden;
  }

  .perm-diff-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 9px;
    border-bottom: 1px solid var(--border-subtle);
    background: var(--bg-subtle);
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--fg-muted);
  }

  .perm-diff-path {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .perm-diff-stats {
    display: inline-flex;
    gap: 6px;
    flex-shrink: 0;
    font-weight: 500;
  }

  .perm-diff-stats .add {
    color: var(--ok);
  }

  .perm-diff-stats .del {
    color: var(--err);
  }

  .perm-diff-body {
    margin: 0;
    padding: 6px 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: 1.42;
    overflow-x: auto;
  }

  .dline {
    display: block;
    padding: 0 9px;
    white-space: pre;
  }

  .dline-add {
    color: var(--ok);
    background: color-mix(in srgb, var(--syn-add) 11%, transparent);
  }

  .dline-del {
    color: var(--err);
    background: color-mix(in srgb, var(--syn-del) 11%, transparent);
  }

  .dline-context {
    color: var(--fg-muted);
  }

  .perm-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    padding-top: 2px;
  }

  .perm-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 6px 11px;
    border-radius: var(--radius-sm);
    font-size: var(--text-sm);
    font-weight: 500;
    line-height: 1.3;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out),
      opacity var(--dur-fast) var(--ease-out);
  }

  .key {
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 500;
    padding: 1px 5px;
    border-radius: var(--radius-xs);
    background: var(--bg-hover);
    color: var(--fg-muted);
    line-height: 1.3;
  }

  .kind-allow_once {
    background: var(--accent);
    border-color: transparent;
    color: var(--accent-fg);
  }

  .kind-allow_once .key {
    background: color-mix(in srgb, var(--accent-fg) 18%, transparent);
    color: var(--accent-fg);
  }

  .kind-allow_once:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 88%, var(--fg));
    border-color: transparent;
  }

  .kind-allow_always {
    background: var(--bg-elevated);
    border-color: var(--border);
    color: var(--fg);
  }

  .kind-allow_always:hover:not(:disabled) {
    background: var(--ok-soft);
    border-color: color-mix(in srgb, var(--ok) 40%, transparent);
    color: var(--ok);
  }

  .kind-allow_always:hover:not(:disabled) .key {
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 14%, transparent);
  }

  .kind-reject_once,
  .kind-reject_always {
    background: transparent;
    border-color: var(--border-subtle);
    color: var(--fg-muted);
  }

  .kind-reject_once:hover:not(:disabled),
  .kind-reject_always:hover:not(:disabled) {
    background: var(--err-soft);
    border-color: color-mix(in srgb, var(--err) 38%, transparent);
    color: var(--err);
  }

  .kind-reject_once:hover:not(:disabled) .key,
  .kind-reject_always:hover:not(:disabled) .key {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 14%, transparent);
  }
</style>
