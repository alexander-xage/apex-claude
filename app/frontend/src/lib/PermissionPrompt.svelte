<script lang="ts">
  import { findRejectOption, permissionOptionHotkey } from './commands';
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
