<script lang="ts">
  import { tick } from 'svelte';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import CollapsibleBlock from './CollapsibleBlock.svelte';
  import {
    HELP_TEXT,
    parseSlashCommand,
    resolvePermissionKey,
    shouldSubmitPrompt,
  } from './commands';
  import HighlightedText from './HighlightedText.svelte';
  import { parseMessageSegments, type MessageSegment } from './markdown';
  import PermissionPrompt from './PermissionPrompt.svelte';
  import { countMatchesInText, searchStreamBlocks, stepMatchIndex } from './search';
  import {
    appendLocalSystemMessage,
    expandBlock,
    isCollapsibleBlock,
    MAX_CRASH_RETRIES,
    moveBlockFocus,
    setAllCollapsible,
    toggleBlock,
    type SessionState,
    type StreamBlock,
  } from './stream';
  import type { ThreadRecord } from './threads';
  import type { AgentInfo, PermissionResponse } from './types';
  import {
    blockMeasureKey,
    buildLayoutMetrics,
    computeScrollAnchorDelta,
    computeVirtualWindow,
    DEFAULT_VIEWPORT_HEIGHT,
    estimateBlockHeight,
    pruneMeasuredHeights,
    resolveOffscreenJumpTarget,
  } from './virtual';

  interface Props {
    client: BackendClient;
    threadId: string;
    thread: ThreadRecord;
    agents: AgentInfo[];
    focused: boolean;
    onUpdateSession: (threadId: string, updater: (state: SessionState) => SessionState) => void;
    onResumeThread: (threadId: string) => Promise<void>;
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
    onResumeThread,
    onRestartThread,
    onFocusPane,
  }: Props = $props();

  let promptText = $state('');
  let actionBusy = $state(false);
  let respondingPermissionId = $state<string | null>(null);
  let localError = $state<string | null>(null);
  let pinnedToBottom = $state(true);
  let lastThreadId = $state('');

  // Inline scrollback search state (Cmd/Ctrl+F)
  let searchOpen = $state(false);
  let searchQuery = $state('');
  let activeMatchIdx = $state(-1);
  let searchInputEl: HTMLInputElement | undefined = $state();

  // Copy feedback for fenced code blocks
  let copiedCodeKey = $state<string | null>(null);
  let copyTimer: ReturnType<typeof setTimeout> | null = null;

  let streamEl: HTMLDivElement | undefined = $state();
  let promptEl: HTMLTextAreaElement | undefined = $state();

  // Virtualized scrollback viewport & measured height cache
  let scrollTop = $state(0);
  let viewportHeight = $state(DEFAULT_VIEWPORT_HEIGHT);
  let measureRevision = $state(0);
  const measuredHeights = new Map<string, number>();

  let session = $derived(thread.session);
  let activePermission = $derived(session.pendingPermissions[0] ?? null);
  let isRecovering = $derived(session.recovering);
  let isRecoveryExhausted = $derived(
    !session.recovering && session.runState === 'error' && session.crashCount > 0,
  );
  let isTurnActive = $derived(
    session.runState === 'running' || session.runState === 'waiting-permission',
  );
  let canRestart = $derived(
    !session.recovering && (session.runState === 'stopped' || session.runState === 'error'),
  );
  let canStop = $derived(session.recovering || session.runState !== 'stopped');
  let displayStateLabel = $derived(
    session.recovering
      ? session.runState === 'starting'
        ? 'reconnecting'
        : 'recovering'
      : session.runState,
  );
  let displayStateClass = $derived(session.recovering ? 'recovering' : session.runState);
  let hasCollapsible = $derived(session.blocks.some(isCollapsibleBlock));
  let allCollapsed = $derived(
    session.blocks.filter(isCollapsibleBlock).every((block) => block.collapsed),
  );
  let badge = $derived(harnessBadge(session.harness || thread.info.harness || 'agy', agents));

  let activeSearchQuery = $derived(searchOpen ? searchQuery.trim() : '');
  let searchResult = $derived(searchStreamBlocks(session.blocks, activeSearchQuery));
  let totalMatches = $derived(searchResult.matches.length);

  let layoutMetrics = $derived.by(() => {
    void measureRevision;
    return buildLayoutMetrics(session.blocks, measuredHeights);
  });
  let virtualWindow = $derived(computeVirtualWindow(layoutMetrics, scrollTop, viewportHeight));
  let visibleBlocks = $derived(
    session.blocks.slice(virtualWindow.startIndex, virtualWindow.endIndex),
  );

  $effect(() => {
    return () => {
      if (copyTimer) {
        clearTimeout(copyTimer);
        copyTimer = null;
      }
    };
  });

  // Track stream viewport height via ResizeObserver.
  $effect(() => {
    const el = streamEl;
    if (!el) return;
    if (el.clientHeight > 0) {
      viewportHeight = el.clientHeight;
    }
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const nextH = entry.contentRect.height || el.clientHeight;
        if (nextH > 0 && Math.abs(nextH - viewportHeight) >= 1) {
          viewportHeight = nextH;
        }
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  });

  // Clear local error, close search, reset height cache, and re-pin scroll when switching threads.
  $effect(() => {
    if (threadId !== lastThreadId) {
      lastThreadId = threadId;
      localError = null;
      pinnedToBottom = true;
      searchOpen = false;
      searchQuery = '';
      activeMatchIdx = -1;
      measuredHeights.clear();
      scrollTop = 0;
      measureRevision += 1;
    }
  });

  // Prune stale height measurements whenever blocks are evicted or cleared.
  $effect(() => {
    pruneMeasuredHeights(measuredHeights, session.blocks);
  });

  // Keep activeMatchIdx clamped when search results change.
  $effect(() => {
    if (!activeSearchQuery || totalMatches === 0) {
      activeMatchIdx = -1;
    } else if (activeMatchIdx < 0 || activeMatchIdx >= totalMatches) {
      activeMatchIdx = 0;
    }
  });

  // Sticky auto-scroll to bottom while streaming (paused while actively navigating search hits).
  $effect(() => {
    void threadId;
    void session.blocks.length;
    void session.blocks.at(-1);
    void activePermission?.requestId;
    const totalHeight = layoutMetrics.totalHeight;
    if (!pinnedToBottom || !streamEl || (searchOpen && activeSearchQuery.length > 0)) return;
    const targetTop = Math.max(0, totalHeight - viewportHeight);
    if (Math.abs(scrollTop - targetTop) > 1) {
      scrollTop = targetTop;
    }
    void tick().then(() => {
      if (streamEl && pinnedToBottom) {
        streamEl.scrollTop = streamEl.scrollHeight;
        scrollTop = streamEl.scrollTop;
      }
    });
  });

  interface MeasureParams {
    key: string;
    index: number;
    block: StreamBlock;
  }

  function recordMeasuredHeight(params: MeasureParams, rawHeight: number): void {
    if (!Number.isFinite(rawHeight) || rawHeight <= 0) return;
    const prev = measuredHeights.get(params.key);
    const oldHeight = prev ?? estimateBlockHeight(params.block);
    if (prev !== undefined && Math.abs(rawHeight - prev) < 0.5) {
      return;
    }
    const blockTop = layoutMetrics.offsets[params.index] ?? 0;
    measuredHeights.set(params.key, rawHeight);
    measureRevision += 1;
    if (streamEl) {
      const delta = computeScrollAnchorDelta({
        pinnedToBottom,
        blockTop,
        currentScrollTop: streamEl.scrollTop,
        oldHeight,
        newHeight: rawHeight,
      });
      if (delta !== 0) {
        streamEl.scrollTop += delta;
        scrollTop = streamEl.scrollTop;
      }
    }
  }

  function measureBlock(node: HTMLElement, initial: MeasureParams) {
    let current = initial;
    const measure = (): void => {
      const rectHeight = node.getBoundingClientRect().height;
      const height = rectHeight > 0 ? rectHeight : node.offsetHeight;
      recordMeasuredHeight(current, height);
    };

    measure();
    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(() => {
        measure();
      });
      ro.observe(node);
    }

    return {
      update(next: MeasureParams) {
        const keyChanged = next.key !== current.key;
        current = next;
        if (keyChanged) {
          measure();
        }
      },
      destroy() {
        ro?.disconnect();
        ro = null;
      },
    };
  }

  async function scrollToActiveMatch(index: number): Promise<void> {
    if (index < 0 || index >= searchResult.matches.length) return;
    const hit = searchResult.matches[index];
    if (hit.collapsible) {
      onUpdateSession(threadId, (s) => expandBlock(s, hit.blockId));
      await tick();
    }
    if (!streamEl) return;
    const jump = resolveOffscreenJumpTarget(
      session.blocks,
      layoutMetrics,
      hit.blockId,
      streamEl.scrollTop,
      viewportHeight,
      'center',
    );
    if (jump) {
      pinnedToBottom = false;
      scrollTop = jump.targetScrollTop;
      streamEl.scrollTop = jump.targetScrollTop;
    }
    await tick();
    if (!streamEl) return;
    const el = streamEl.querySelector<HTMLElement>(`mark[data-match-index="${index}"]`);
    if (el) {
      pinnedToBottom = false;
      el.scrollIntoView({ block: 'center' });
      scrollTop = streamEl.scrollTop;
    }
  }

  function openSearch(): void {
    searchOpen = true;
    void tick().then(() => {
      searchInputEl?.focus();
      searchInputEl?.select();
    });
  }

  function closeSearch(): void {
    searchOpen = false;
    searchQuery = '';
    activeMatchIdx = -1;
    promptEl?.focus();
  }

  function stepSearch(delta: 1 | -1): void {
    if (totalMatches === 0) return;
    const next = stepMatchIndex(activeMatchIdx, totalMatches, delta);
    activeMatchIdx = next;
    void scrollToActiveMatch(next);
  }

  function handleSearchKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      closeSearch();
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      event.stopPropagation();
      stepSearch(event.shiftKey ? -1 : 1);
    }
  }

  async function handleCopyCode(key: string, code: string): Promise<void> {
    const ok = await copyTextToClipboard(code);
    if (!ok) return;
    copiedCodeKey = key;
    if (copyTimer) clearTimeout(copyTimer);
    copyTimer = setTimeout(() => {
      if (copiedCodeKey === key) copiedCodeKey = null;
      copyTimer = null;
    }, 1500);
  }

  function segmentOffsets(
    segments: MessageSegment[],
    baseOffset: number,
    query: string,
  ): number[] {
    const offsets: number[] = [];
    let cursor = baseOffset;
    for (const seg of segments) {
      offsets.push(cursor);
      if (query) {
        cursor += countMatchesInText(seg.kind === 'code' ? seg.code : seg.text, query);
      }
    }
    return offsets;
  }

  function planEntryOffsets(entries: { content: string }[], baseOffset: number, query: string): number[] {
    const offsets: number[] = [];
    let cursor = baseOffset;
    for (const entry of entries) {
      offsets.push(cursor);
      if (query) {
        cursor += countMatchesInText(entry.content, query);
      }
    }
    return offsets;
  }

  function handleStreamScroll(): void {
    if (!streamEl) return;
    scrollTop = streamEl.scrollTop;
    if (streamEl.clientHeight > 0 && streamEl.clientHeight !== viewportHeight) {
      viewportHeight = streamEl.clientHeight;
    }
    const distanceFromBottom = streamEl.scrollHeight - streamEl.scrollTop - streamEl.clientHeight;
    pinnedToBottom = distanceFromBottom < 24;
  }

  function scrollToBottom(): void {
    pinnedToBottom = true;
    const targetTop = Math.max(0, layoutMetrics.totalHeight - viewportHeight);
    scrollTop = targetTop;
    if (streamEl) {
      streamEl.scrollTop = streamEl.scrollHeight;
      void tick().then(() => {
        if (streamEl && pinnedToBottom) {
          streamEl.scrollTop = streamEl.scrollHeight;
          scrollTop = streamEl.scrollTop;
        }
      });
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
    const jump = resolveOffscreenJumpTarget(
      session.blocks,
      layoutMetrics,
      blockId,
      streamEl.scrollTop,
      viewportHeight,
      'nearest',
    );
    if (jump && Math.abs(jump.targetScrollTop - streamEl.scrollTop) >= 1) {
      pinnedToBottom = false;
      scrollTop = jump.targetScrollTop;
      streamEl.scrollTop = jump.targetScrollTop;
    }
    await tick();
    if (!streamEl) return;
    const button = streamEl.querySelector<HTMLButtonElement>(
      `button[data-block-id="${CSS.escape(blockId)}"]`,
    );
    if (button) {
      button.focus();
      button.scrollIntoView({ block: 'nearest' });
      scrollTop = streamEl.scrollTop;
    }
  }

  async function handleResume(): Promise<void> {
    if (actionBusy) return;
    actionBusy = true;
    localError = null;
    try {
      await onResumeThread(threadId);
      promptEl?.focus();
    } catch (err) {
      localError = formatError(err);
    } finally {
      actionBusy = false;
    }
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
        case 'resume':
          await handleResume();
          return;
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

    if (isRecovering) {
      localError =
        'Agent is recovering automatically. Click Resume now (/resume) to reconnect immediately or Stop (/stop) to cancel.';
      return;
    }
    if (session.runState === 'stopped' || session.runState === 'error') {
      localError = 'Thread is stopped. Click Resume (/resume) to continue or Restart (/restart) for fresh session.';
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

    // Cmd/Ctrl+F opens inline scrollback search for this pane.
    if (
      (event.metaKey || event.ctrlKey) &&
      !event.altKey &&
      !event.shiftKey &&
      event.key.toLowerCase() === 'f'
    ) {
      event.preventDefault();
      openSearch();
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

    if (event.key === 'Escape') {
      if (searchOpen) {
        event.preventDefault();
        closeSearch();
        return;
      }
      if (isTurnActive) {
        event.preventDefault();
        void handleCancelTurn();
      }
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
      <span class="dot state-{displayStateClass}" aria-hidden="true"></span>
      <span class="pill">{badge}</span>
      <span class="head-title truncate" title={thread.info.title}>{thread.info.title}</span>
      <span class="meta">{threadId}</span>
      {#if session.branch}
        <span class="meta truncate" title={session.branch}>({session.branch})</span>
      {/if}
      <span class="state-label state-text-{displayStateClass}">{displayStateLabel}</span>
    </div>

    <div class="head-actions">
      <button
        type="button"
        class="mini"
        class:accent={searchOpen}
        onclick={() => (searchOpen ? closeSearch() : openSearch())}
        title="Search scrollback (Cmd/Ctrl+F)"
      >
        ⌕ find
      </button>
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
          class="mini ok"
          disabled={actionBusy}
          onclick={() => void handleResume()}
          title="Resume session preserving scrollback (/resume)"
        >
          ▶ Resume
        </button>
        <button
          type="button"
          class="mini accent"
          disabled={actionBusy}
          onclick={() => void handleRestart()}
          title="Restart fresh session clearing history (/restart)"
        >
          ↻ Restart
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

  {#if searchOpen}
    <div class="search-bar" role="search" aria-label="Search scrollback">
      <span class="search-glyph" aria-hidden="true">/</span>
      <input
        bind:this={searchInputEl}
        bind:value={searchQuery}
        type="text"
        class="search-input"
        placeholder="find in scrollback (Enter next · Shift+Enter prev · Esc close)"
        aria-label="Search scrollback"
        oninput={() => {
          activeMatchIdx = 0;
          if (searchQuery.trim().length > 0) {
            void tick().then(() => void scrollToActiveMatch(0));
          }
        }}
        onkeydown={handleSearchKeydown}
      />
      <span class="search-count" aria-live="polite">
        {#if activeSearchQuery}
          {totalMatches > 0 ? `${activeMatchIdx + 1}/${totalMatches}` : '0 matches'}
        {/if}
      </span>
      <button
        type="button"
        class="mini"
        disabled={totalMatches === 0}
        title="Previous match (Shift+Enter)"
        onclick={() => stepSearch(-1)}
      >
        ↑
      </button>
      <button
        type="button"
        class="mini"
        disabled={totalMatches === 0}
        title="Next match (Enter)"
        onclick={() => stepSearch(1)}
      >
        ↓
      </button>
      <button type="button" class="mini" title="Close search (Esc)" onclick={closeSearch}>
        ×
      </button>
    </div>
  {/if}

  {#if isRecovering}
    <div class="banner recovering" role="status">
      <span class="truncate">
        {#if session.runState === 'starting'}
          [sys] Reconnecting agent{#if session.crashCount > 0}{' '}(attempt {session.crashCount}/{MAX_CRASH_RETRIES}){/if}…
        {:else}
          [sys] Agent exited unexpectedly — auto-recovery{#if session.crashCount > 0}{' '}attempt {session.crashCount}/{MAX_CRASH_RETRIES}{/if} in progress…
        {/if}
      </span>
      <div class="banner-actions">
        {#if session.runState !== 'starting'}
          <button
            type="button"
            class="mini ok"
            disabled={actionBusy}
            onclick={() => void handleResume()}
            title="Cancel backoff and resume immediately"
          >
            ▶ Resume now
          </button>
        {/if}
        <button
          type="button"
          class="mini danger"
          disabled={actionBusy}
          onclick={() => void handleStop()}
          title="Cancel automatic crash recovery"
        >
          ✕ Stop
        </button>
      </div>
    </div>
  {/if}

  {#if localError || (session.error && !isRecovering)}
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
              {#if isRecovering}
                &gt; Recovering <code>{session.harness || thread.info.harness}</code> in <code>{session.cwd || thread.info.cwd || 'workspace'}</code>…
              {:else if session.runState === 'starting'}
                &gt; Starting <code>{session.harness || thread.info.harness}</code> in <code>{session.cwd || thread.info.cwd || 'workspace'}</code>…
              {:else if isRecoveryExhausted}
                &gt; Thread <code>{threadId}</code> crashed {session.crashCount} {session.crashCount === 1 ? 'time' : 'times'} (auto-recovery paused). Click <strong>Resume</strong> (<code>/resume</code>) or <strong>Restart</strong> (<code>/restart</code>).
              {:else if session.runState === 'stopped' || session.runState === 'error'}
                &gt; Thread <code>{threadId}</code> is {session.runState}. Click <strong>Resume</strong> (<code>/resume</code>) or <strong>Restart</strong> (<code>/restart</code>).
              {:else}
                &gt; Ready ({badge} · <code>{session.cwd || thread.info.cwd}</code>). Send a prompt or run <code>/help</code>.
              {/if}
            </div>
            <div class="dim">
              Enter send · Shift+Enter newline · Cmd/Ctrl+F search · Cmd/Ctrl+K palette · j/k blocks · y/a/n permissions
            </div>
          </div>
        {:else}
          <div class="virtual-list" data-total-blocks={session.blocks.length}>
            {#if virtualWindow.topSpacerPx > 0}
              <div
                class="virtual-spacer"
                style:height="{virtualWindow.topSpacerPx}px"
                aria-hidden="true"
              ></div>
            {/if}
            {#each visibleBlocks as block, offsetIdx (block.id)}
              {@const blockIndex = virtualWindow.startIndex + offsetIdx}
              {@const blockOffset = searchResult.blockOffsets[block.id] ?? 0}
              {@const blockCount = searchResult.blockMatchCounts[block.id] ?? 0}
              <div
                class="virtual-row"
                data-block-index={blockIndex}
                use:measureBlock={{ key: blockMeasureKey(block), index: blockIndex, block }}
              >
                {#if block.kind === 'user'}
                  <div class="user-line">
                    <span class="prompt-glyph" aria-hidden="true">&gt;</span>
                    <pre class="text-body user-text"><HighlightedText
                        text={block.text}
                        query={activeSearchQuery}
                        baseMatchIndex={blockOffset}
                        activeMatchIndex={activeMatchIdx}
                      /></pre>
                  </div>
                {:else if block.kind === 'assistant'}
                  {@const segments = parseMessageSegments(block.text)}
                  {@const segOffsets = segmentOffsets(segments, blockOffset, activeSearchQuery)}
                  <div class="assistant-block">
                    {#each segments as seg, sIdx (sIdx)}
                      {#if seg.kind === 'code'}
                        {@const copyKey = `${block.id}:${sIdx}`}
                        <div class="code-block">
                          <div class="code-head">
                            <span class="code-lang">{seg.lang || 'text'}</span>
                            <button
                              type="button"
                              class="copy-btn"
                              onclick={() => void handleCopyCode(copyKey, seg.code)}
                            >
                              {copiedCodeKey === copyKey ? 'Copied' : 'Copy'}
                            </button>
                          </div>
                          <pre class="code-pre"><code><HighlightedText
                                text={seg.code}
                                query={activeSearchQuery}
                                baseMatchIndex={segOffsets[sIdx] ?? 0}
                                activeMatchIndex={activeMatchIdx}
                              /></code></pre>
                        </div>
                      {:else}
                        <pre class="text-body"><HighlightedText
                            text={seg.text}
                            query={activeSearchQuery}
                            baseMatchIndex={segOffsets[sIdx] ?? 0}
                            activeMatchIndex={activeMatchIdx}
                          /></pre>
                      {/if}
                    {/each}
                  </div>
                {:else if block.kind === 'plan'}
                  {@const entryOffsets = planEntryOffsets(block.entries, blockOffset, activeSearchQuery)}
                  <div class="plan-block">
                    <div class="plan-head">[plan]</div>
                    <ul class="plan-list">
                      {#each block.entries as entry, idx (idx)}
                        <li class="plan-item">
                          <span class="plan-status">[{entry.status}]</span>
                          <span>
                            <HighlightedText
                              text={entry.content}
                              query={activeSearchQuery}
                              baseMatchIndex={entryOffsets[idx] ?? 0}
                              activeMatchIndex={activeMatchIdx}
                            />
                          </span>
                        </li>
                      {/each}
                    </ul>
                  </div>
                {:else if block.kind === 'system'}
                  <div class="sys-line {block.level}">
                    <span class="sys-tag">[{block.level === 'error' ? 'err' : 'sys'}]</span>
                    <pre class="text-body"><HighlightedText
                        text={block.message}
                        query={activeSearchQuery}
                        baseMatchIndex={blockOffset}
                        activeMatchIndex={activeMatchIdx}
                      /></pre>
                  </div>
                {:else}
                  <CollapsibleBlock
                    {block}
                    focused={focused && session.focusedBlockId === block.id}
                    searchQuery={activeSearchQuery}
                    blockMatchOffset={blockOffset}
                    blockMatchCount={blockCount}
                    activeMatchIndex={activeMatchIdx}
                    onToggle={handleToggleBlock}
                    onFocus={handleFocusBlock}
                  />
                {/if}
              </div>
            {/each}
            {#if virtualWindow.bottomSpacerPx > 0}
              <div
                class="virtual-spacer"
                style:height="{virtualWindow.bottomSpacerPx}px"
                aria-hidden="true"
              ></div>
            {/if}
          </div>

          {#if canRestart}
            <div class="resume-bar">
              <span class="muted">
                {#if isRecoveryExhausted}
                  [sys] Auto-recovery exhausted after {session.crashCount} {session.crashCount === 1 ? 'crash' : 'crashes'}. Click Resume to retry or Restart fresh.
                {:else}
                  [sys] Thread is {session.runState} (scrollback restored).
                {/if}
              </span>
              <div class="resume-actions">
                <button
                  type="button"
                  class="mini ok"
                  disabled={actionBusy}
                  onclick={() => void handleResume()}
                >
                  ▶ Resume
                </button>
                <button
                  type="button"
                  class="mini"
                  disabled={actionBusy}
                  onclick={() => void handleRestart()}
                >
                  ↻ Restart fresh
                </button>
              </div>
            </div>
          {/if}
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
      placeholder={isRecovering
        ? 'recovering agent… (click Resume now or Stop)'
        : session.runState === 'idle'
          ? 'prompt or /command (Enter send, Shift+Enter newline)'
          : session.runState === 'starting'
            ? 'starting agent…'
            : session.runState === 'running'
              ? 'running… (Esc or Ctrl+C to cancel)'
              : session.runState === 'waiting-permission'
                ? 'permission pending — press y / a / n (or Esc)'
                : '/resume to continue session · /restart for fresh session · /help'}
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

  .state-text-waiting-permission,
  .state-text-recovering {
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

  .dot.state-waiting-permission,
  .dot.state-recovering {
    background: var(--warn);
  }

  .dot.state-recovering {
    animation: recovery-pulse 1.4s ease-in-out infinite;
  }

  @keyframes recovery-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.35;
    }
  }

  .dot.state-error {
    background: var(--err);
  }

  .mini {
    padding: 1px 6px;
    font-size: 11px;
  }

  .mini.ok {
    border-color: var(--ok);
    color: var(--ok);
  }

  .mini.ok:hover:not(:disabled) {
    background: var(--bg-hover);
  }

  .mini.accent {
    border-color: var(--border-strong);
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

  .search-bar {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 8px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .search-glyph {
    color: var(--accent);
    font-weight: 700;
    flex-shrink: 0;
  }

  .search-input {
    flex: 1;
    min-width: 0;
    padding: 2px 6px;
    font-size: 12px;
  }

  .search-count {
    font-size: 11px;
    color: var(--fg-muted);
    min-width: 58px;
    text-align: right;
    flex-shrink: 0;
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

  .banner.recovering {
    color: var(--warn);
    background: rgba(210, 153, 34, 0.1);
    border-bottom-color: var(--warn);
  }

  .banner-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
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

  .virtual-list {
    display: flex;
    flex-direction: column;
    gap: 0;
    flex-shrink: 0;
  }

  .virtual-spacer {
    flex-shrink: 0;
    pointer-events: none;
  }

  .virtual-row {
    box-sizing: border-box;
    padding-bottom: 6px;
    flex-shrink: 0;
  }

  .virtual-row[data-block-index='0'] .user-line {
    border-top: 0;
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
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .code-block {
    border: 1px solid var(--border);
    background: var(--bg-code);
  }

  .code-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 2px 8px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .code-lang {
    font-size: 11px;
    color: var(--fg-muted);
    letter-spacing: 0.03em;
  }

  .copy-btn {
    font-size: 10px;
    padding: 0 6px;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px solid var(--border);
    line-height: 1.5;
  }

  .copy-btn:hover {
    color: var(--accent);
    border-color: var(--accent);
  }

  .code-pre {
    margin: 0;
    padding: 6px 8px;
    overflow-x: auto;
    white-space: pre;
    font-family: inherit;
    font-size: inherit;
    line-height: 1.45;
  }

  .code-pre code {
    font-family: inherit;
    font-size: inherit;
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

  .resume-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 6px 8px;
    margin-top: 4px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    font-size: 12px;
    flex-wrap: wrap;
  }

  .resume-actions {
    display: flex;
    align-items: center;
    gap: 6px;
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
