<script lang="ts">
  import { tick } from 'svelte';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import CollapsibleBlock from './CollapsibleBlock.svelte';
  import {
    HELP_TEXT,
    parseSlashCommand,
    resolvePermissionKey,
    shouldSubmitPrompt,
  } from './commands';
  import PermissionPrompt from './PermissionPrompt.svelte';
  import {
    appendLocalSystemMessage,
    isCollapsibleBlock,
    moveBlockFocus,
    setAllCollapsible,
    toggleBlock,
    type SessionState,
  } from './stream';
  import type { ThreadRecord } from './threads';
  import type { AgentInfo, PermissionResponse } from './types';

  interface Props {
    client: BackendClient;
    threadId: string;
    thread: ThreadRecord;
    agents: AgentInfo[];
    focused: boolean;
    onUpdateSession: (threadId: string, updater: (state: SessionState) => SessionState) => void;
    onRestartThread: (threadId: string) => Promise<void>;
    onFocusPane?: () => void;
  }

  let {
    client,
    threadId,
    thread,
    agents,
    focused,
    onUpdateSession,
    onRestartThread,
    onFocusPane,
  }: Props = $props();

  let promptText = $state('');
  let actionBusy = $state(false);
  let respondingPermissionId = $state<string | null>(null);
  let localError = $state<string | null>(null);
  let pinnedToBottom = $state(true);
  let lastThreadId = $state('');

  let streamEl: HTMLDivElement | undefined = $state();
  let promptEl: HTMLTextAreaElement | undefined = $state();

  let session = $derived(thread.session);
  let activePermission = $derived(session.pendingPermissions[0] ?? null);
  let isTurnActive = $derived(
    session.runState === 'running' || session.runState === 'waiting-permission',
  );
  let canRestart = $derived(session.runState === 'stopped' || session.runState === 'error');
  let canStop = $derived(session.runState !== 'stopped');
  let hasCollapsible = $derived(session.blocks.some(isCollapsibleBlock));
  let allCollapsed = $derived(
    session.blocks.filter(isCollapsibleBlock).every((block) => block.collapsed),
  );
  let badge = $derived(harnessBadge(session.harness || thread.info.harness || 'agy', agents));

  // Clear local error and re-pin scroll when switching to a different thread in the same canvas.
  $effect(() => {
    if (threadId !== lastThreadId) {
      lastThreadId = threadId;
      localError = null;
      pinnedToBottom = true;
    }
  });

  // Sticky auto-scroll to bottom while streaming.
  $effect(() => {
    void threadId;
    void session.blocks.length;
    void session.blocks.at(-1);
    void activePermission?.requestId;
    if (!pinnedToBottom || !streamEl) return;
    void tick().then(() => {
      if (streamEl && pinnedToBottom) {
        streamEl.scrollTop = streamEl.scrollHeight;
      }
    });
  });

  function handleStreamScroll(): void {
    if (!streamEl) return;
    const distanceFromBottom = streamEl.scrollHeight - streamEl.scrollTop - streamEl.clientHeight;
    pinnedToBottom = distanceFromBottom < 24;
  }

  function scrollToBottom(): void {
    pinnedToBottom = true;
    if (streamEl) {
      streamEl.scrollTop = streamEl.scrollHeight;
    }
  }

  function resizePrompt(): void {
    if (!promptEl) return;
    promptEl.style.height = 'auto';
    promptEl.style.height = `${Math.min(promptEl.scrollHeight, 128)}px`;
  }

  function isEditableTarget(target: EventTarget | null): boolean {
    if (!(target instanceof HTMLElement)) return false;
    const tag = target.tagName;
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable;
  }

  async function focusBlockElement(blockId: string | null): Promise<void> {
    if (!blockId || !streamEl) return;
    await tick();
    const button = streamEl.querySelector<HTMLButtonElement>(
      `button[data-block-id="${CSS.escape(blockId)}"]`,
    );
    button?.focus();
  }

  async function handleRestart(): Promise<void> {
    if (actionBusy) return;
    actionBusy = true;
    localError = null;
    try {
      await onRestartThread(threadId);
      promptEl?.focus();
    } catch (err) {
      localError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  async function handleStop(): Promise<void> {
    if (actionBusy) return;
    actionBusy = true;
    localError = null;
    try {
      await client.stopThread(threadId);
    } catch (err) {
      localError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  async function handleCancelTurn(): Promise<void> {
    localError = null;
    try {
      await client.cancelTurn(threadId);
    } catch (err) {
      localError = formatError(err);
    }
  }

  async function handleClearEvents(): Promise<void> {
    localError = null;
    try {
      await client.clearEvents(threadId);
    } catch (err) {
      localError = formatError(err);
    }
  }

  async function handleRespondPermission(response: PermissionResponse): Promise<void> {
    if (respondingPermissionId === response.requestId) return;
    respondingPermissionId = response.requestId;
    localError = null;
    try {
      await client.respondPermission(threadId, response);
    } catch (err) {
      localError = formatError(err);
    } finally {
      respondingPermissionId = null;
    }
  }

  async function handleSubmit(): Promise<void> {
    const raw = promptText;
    const trimmed = raw.trim();
    if (!trimmed) return;

    const cmd = parseSlashCommand(trimmed);
    if (cmd) {
      promptText = '';
      void tick().then(resizePrompt);

      switch (cmd.kind) {
        case 'start':
          await handleRestart();
          return;
        case 'stop':
          await handleStop();
          return;
        case 'cancel':
          await handleCancelTurn();
          return;
        case 'clear':
          await handleClearEvents();
          return;
        case 'help':
          onUpdateSession(threadId, (s) => appendLocalSystemMessage(s, HELP_TEXT, 'info'));
          return;
        case 'unknown':
          onUpdateSession(threadId, (s) =>
            appendLocalSystemMessage(s, `unknown command ${cmd.name} — try /help`, 'warn'),
          );
          return;
      }
    }

    if (session.runState === 'stopped' || session.runState === 'error') {
      localError = 'Thread is stopped. Run /start or click Restart first.';
      return;
    }
    if (session.runState !== 'idle') {
      localError = `Thread is ${session.runState}. Press Esc or Ctrl+C to cancel.`;
      return;
    }

    promptText = '';
    void tick().then(resizePrompt);
    localError = null;
    pinnedToBottom = true;

    try {
      await client.sendPrompt(threadId, trimmed);
    } catch (err) {
      promptText = raw;
      void tick().then(resizePrompt);
      localError = formatError(err);
    }
  }

  function handlePromptKeydown(event: KeyboardEvent): void {
    if (shouldSubmitPrompt(event)) {
      event.preventDefault();
      void handleSubmit();
      return;
    }

    if (event.key === 'Escape' && !activePermission) {
      event.preventDefault();
      if (isTurnActive) {
        void handleCancelTurn();
      } else {
        promptEl?.blur();
      }
    }
  }

  function handleGlobalKeydown(event: KeyboardEvent): void {
    // Only the focused pane's active canvas consumes global hotkeys.
    if (!focused) {
      return;
    }

    // Ctrl+C cancels an active turn when nothing is selected for copy.
    if (event.ctrlKey && !event.metaKey && !event.altKey && event.key.toLowerCase() === 'c') {
      const hasSelection = Boolean(window.getSelection()?.toString());
      if (!hasSelection && isTurnActive) {
        event.preventDefault();
        void handleCancelTurn();
      }
      return;
    }

    if (event.ctrlKey || event.metaKey || event.altKey) {
      return;
    }

    const editable = isEditableTarget(event.target);
    const inEmptyPrompt = event.target === promptEl && promptText.length === 0;

    // Inline permission hotkeys (y / a / n / Esc): zero-mouse reachable whenever pending.
    if (activePermission && (!editable || inEmptyPrompt || event.key === 'Escape')) {
      const action = resolvePermissionKey(event.key, activePermission);
      if (action) {
        event.preventDefault();
        if (respondingPermissionId === activePermission.requestId) {
          return;
        }
        if (action.action === 'respond') {
          void handleRespondPermission(action.response);
        } else {
          void handleCancelTurn();
        }
        return;
      }
    }

    if (editable) {
      return;
    }

    if (event.key === 'j' || event.key === 'ArrowDown') {
      if (hasCollapsible) {
        event.preventDefault();
        let nextFocus: string | null = null;
        onUpdateSession(threadId, (s) => {
          const updated = moveBlockFocus(s, 1);
          nextFocus = updated.focusedBlockId;
          return updated;
        });
        void focusBlockElement(nextFocus);
      }
      return;
    }

    if (event.key === 'k' || event.key === 'ArrowUp') {
      if (hasCollapsible) {
        event.preventDefault();
        let nextFocus: string | null = null;
        onUpdateSession(threadId, (s) => {
          const updated = moveBlockFocus(s, -1);
          nextFocus = updated.focusedBlockId;
          return updated;
        });
        void focusBlockElement(nextFocus);
      }
      return;
    }

    if (event.key === 'i') {
      event.preventDefault();
      promptEl?.focus();
      return;
    }

    if (event.key === '/') {
      event.preventDefault();
      if (promptText.length === 0) {
        promptText = '/';
      }
      promptEl?.focus();
      return;
    }

    if (event.key === 'Escape' && isTurnActive) {
      event.preventDefault();
      void handleCancelTurn();
    }
  }

  function handleToggleBlock(id: string): void {
    onUpdateSession(threadId, (s) => toggleBlock(s, id));
  }

  function handleFocusBlock(id: string): void {
    onUpdateSession(threadId, (s) => ({ ...s, focusedBlockId: id }));
  }

  function handleToggleAll(): void {
    onUpdateSession(threadId, (s) => setAllCollapsible(s, !allCollapsed));
  }
</script>

<svelte:window onkeydown={handleGlobalKeydown} />

<section class="canvas" aria-label={`Thread ${thread.info.title}`}>
  <header class="canvas-head">
    <div class="head-left">
      <span class="dot state-{session.runState}" aria-hidden="true"></span>
      <span class="pill">{badge}</span>
      <span class="head-title truncate" title={thread.info.title}>{thread.info.title}</span>
      <span class="meta">{threadId}</span>
      {#if session.branch}
        <span class="meta truncate" title={session.branch}>({session.branch})</span>
      {/if}
      <span class="state-label state-text-{session.runState}">{session.runState}</span>
    </div>

    <div class="head-actions">
      {#if hasCollapsible}
        <button
          type="button"
          class="mini"
          onclick={handleToggleAll}
          title={allCollapsed ? 'Expand all blocks' : 'Collapse all blocks'}
        >
          {allCollapsed ? '▾ all' : '▸ all'}
        </button>
      {/if}
      {#if canRestart}
        <button
          type="button"
          class="mini accent"
          disabled={actionBusy}
          onclick={() => void handleRestart()}
          title="Restart thread session"
        >
          ▶ Restart
        </button>
      {/if}
      {#if isTurnActive}
        <button type="button" class="mini warn" onclick={() => void handleCancelTurn()}>
          ■ Cancel
        </button>
      {/if}
      {#if canStop}
        <button
          type="button"
          class="mini danger"
          disabled={actionBusy}
          onclick={() => void handleStop()}
          title="Stop agent process (keeps scrollback)"
        >
          ✕ Stop
        </button>
      {/if}
      {#if session.blocks.length > 0}
        <button type="button" class="mini" onclick={() => void handleClearEvents()}>clear</button>
      {/if}
    </div>
  </header>

  {#if localError || session.error}
    <div class="banner error" role="alert">
      <span class="truncate">[err] {localError || session.error}</span>
      {#if localError}
        <button type="button" class="mini" onclick={() => (localError = null)}>dismiss</button>
      {/if}
    </div>
  {/if}

  <div class="stream-wrap">
    <div
      class="stream"
      bind:this={streamEl}
      onscroll={handleStreamScroll}
      role="log"
      aria-live="polite"
    >
      {#if !thread.hydrated}
        <div class="empty">
          <div class="muted">&gt; Connecting to thread <code>{threadId}</code>…</div>
        </div>
      {:else}
        {#if session.truncated}
          <div class="sys-line warn">[sys] earlier events truncated (ring buffer cap reached)</div>
        {/if}

        {#if session.blocks.length === 0}
          <div class="empty">
            <div class="muted">
              {#if session.runState === 'starting'}
                &gt; Starting <code>{session.harness || thread.info.harness}</code> in <code>{session.cwd || thread.info.cwd || 'workspace'}</code>…
              {:else if session.runState === 'stopped' || session.runState === 'error'}
                &gt; Thread <code>{threadId}</code> is {session.runState}. Click <strong>Restart</strong> or run <code>/start</code>.
              {:else}
                &gt; Ready ({badge} · <code>{session.cwd || thread.info.cwd}</code>). Send a prompt or run <code>/help</code>.
              {/if}
            </div>
            <div class="dim">
              Enter send · Shift+Enter newline · Esc/Ctrl+C cancel · j/k blocks · y/a/n permissions
            </div>
          </div>
        {:else}
          {#each session.blocks as block (block.id)}
            {#if block.kind === 'user'}
              <div class="user-line">
                <span class="prompt-glyph" aria-hidden="true">&gt;</span>
                <pre class="text-body user-text">{block.text}</pre>
              </div>
            {:else if block.kind === 'assistant'}
              <div class="assistant-block">
                <pre class="text-body">{block.text}</pre>
              </div>
            {:else if block.kind === 'plan'}
              <div class="plan-block">
                <div class="plan-head">[plan]</div>
                <ul class="plan-list">
                  {#each block.entries as entry, idx (idx)}
                    <li class="plan-item">
                      <span class="plan-status">[{entry.status}]</span>
                      <span>{entry.content}</span>
                    </li>
                  {/each}
                </ul>
              </div>
            {:else if block.kind === 'system'}
              <div class="sys-line {block.level}">
                <span class="sys-tag">[{block.level === 'error' ? 'err' : 'sys'}]</span>
                <pre class="text-body">{block.message}</pre>
              </div>
            {:else}
              <CollapsibleBlock
                {block}
                focused={focused && session.focusedBlockId === block.id}
                onToggle={handleToggleBlock}
                onFocus={handleFocusBlock}
              />
            {/if}
          {/each}
        {/if}
      {/if}
    </div>

    {#if !pinnedToBottom}
      <button type="button" class="jump-bottom" onclick={scrollToBottom}>↓ bottom</button>
    {/if}
  </div>

  {#if activePermission}
    <PermissionPrompt
      request={activePermission}
      queueCount={session.pendingPermissions.length}
      busy={respondingPermissionId === activePermission.requestId}
      onRespond={(resp) => void handleRespondPermission(resp)}
      onCancelTurn={() => void handleCancelTurn()}
    />
  {/if}

  <form
    class="prompt-bar"
    onsubmit={(e) => {
      e.preventDefault();
      void handleSubmit();
    }}
  >
    <span class="prompt-prefix" aria-hidden="true">&gt;</span>
    <textarea
      bind:this={promptEl}
      bind:value={promptText}
      rows="1"
      placeholder={session.runState === 'idle'
        ? 'prompt or /command (Enter send, Shift+Enter newline)'
        : session.runState === 'starting'
          ? 'starting agent…'
          : session.runState === 'running'
            ? 'running… (Esc or Ctrl+C to cancel)'
            : session.runState === 'waiting-permission'
              ? 'permission pending — press y / a / n (or Esc)'
              : '/start to restart thread, /help for commands'}
      aria-label={`Prompt for ${thread.info.title}`}
      onfocus={() => onFocusPane?.()}
      oninput={resizePrompt}
      onkeydown={handlePromptKeydown}
    ></textarea>
    <button
      type="submit"
      class="send-btn"
      disabled={promptText.trim().length === 0 || actionBusy}
    >
      send
    </button>
  </form>
</section>

<style>
  .canvas {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
  }

  .canvas-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    min-width: 0;
  }

  .head-left,
  .head-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .head-left {
    flex: 1;
    overflow: hidden;
  }

  .head-actions {
    flex-shrink: 0;
  }

  .head-title {
    color: var(--fg);
    font-size: 12px;
    font-weight: 600;
  }

  .pill {
    color: var(--accent);
    font-size: 10px;
    border: 1px solid var(--border);
    padding: 0 4px;
    background: var(--bg);
    flex-shrink: 0;
    letter-spacing: 0.04em;
  }

  .state-label {
    font-size: 11px;
    flex-shrink: 0;
  }

  .state-text-idle {
    color: var(--ok);
  }

  .state-text-running,
  .state-text-starting {
    color: var(--accent);
  }

  .state-text-waiting-permission {
    color: var(--warn);
  }

  .state-text-error {
    color: var(--err);
  }

  .state-text-stopped {
    color: var(--fg-dim);
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.state-idle {
    background: var(--ok);
  }

  .dot.state-running,
  .dot.state-starting {
    background: var(--accent);
  }

  .dot.state-waiting-permission {
    background: var(--warn);
  }

  .dot.state-error {
    background: var(--err);
  }

  .mini {
    padding: 1px 6px;
    font-size: 11px;
  }

  .mini.accent:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  .mini.warn:hover:not(:disabled) {
    border-color: var(--warn);
    color: var(--warn);
  }

  .mini.danger:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    font-size: 12px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .banner.error {
    color: var(--err);
    background: rgba(248, 81, 73, 0.08);
    border-bottom-color: var(--err);
  }

  .stream-wrap {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .stream {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .empty {
    display: flex;
    flex-direction: column;
    gap: 5px;
    padding: 4px 0;
  }

  .empty code {
    color: var(--accent);
    font-family: inherit;
  }

  .user-line {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    padding: 4px 0 2px;
    border-top: 1px solid var(--border);
  }

  .user-line:first-child {
    border-top: 0;
  }

  .prompt-glyph {
    color: var(--accent);
    font-weight: 700;
    flex-shrink: 0;
  }

  .user-text {
    color: var(--fg);
    font-weight: 600;
  }

  .assistant-block {
    padding: 2px 0 2px 16px;
  }

  .text-body {
    margin: 0;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: inherit;
    font-size: inherit;
    line-height: 1.45;
  }

  .plan-block {
    border-left: 2px solid var(--border-strong);
    padding: 4px 8px;
    background: var(--bg-elevated);
    font-size: 12px;
  }

  .plan-head {
    color: var(--fg-muted);
    font-size: 11px;
    margin-bottom: 3px;
  }

  .plan-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .plan-item {
    display: flex;
    gap: 6px;
  }

  .plan-status {
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .sys-line {
    display: flex;
    align-items: flex-start;
    gap: 6px;
    font-size: 12px;
    color: var(--fg-muted);
  }

  .sys-line.warn {
    color: var(--warn);
  }

  .sys-line.error {
    color: var(--err);
  }

  .sys-tag {
    flex-shrink: 0;
  }

  .jump-bottom {
    position: absolute;
    right: 12px;
    bottom: 10px;
    font-size: 11px;
    padding: 2px 8px;
    background: var(--bg-elevated);
    border: 1px solid var(--accent);
    color: var(--accent);
  }

  .prompt-bar {
    display: flex;
    align-items: flex-end;
    gap: 6px;
    padding: 6px 8px;
    border-top: 1px solid var(--border);
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  .prompt-prefix {
    color: var(--accent);
    font-weight: 700;
    padding-bottom: 4px;
    flex-shrink: 0;
  }

  .prompt-bar textarea {
    flex: 1;
    resize: none;
    min-height: 26px;
    max-height: 128px;
    overflow-y: auto;
    border: 1px solid var(--border);
    background: var(--bg);
    padding: 4px 8px;
  }

  .send-btn {
    flex-shrink: 0;
    padding: 4px 10px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .muted {
    color: var(--fg-muted);
  }

  .dim {
    color: var(--fg-dim);
    font-size: 12px;
  }
</style>
