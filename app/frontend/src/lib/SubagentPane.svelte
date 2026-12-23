<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import {
    extractNativeSubagents,
    nativeSubagentBadge,
    type NativeSubagentItem,
  } from './subagents';
  import type { ThreadRecord } from './threads';
  import type { AgySwarmLogEntry, AgySwarmSnapshot } from './types';

  interface Props {
    client: BackendClient;
    parentThread: ThreadRecord | null;
    parentThreadId: string;
    subagentId: string;
    agySwarm?: AgySwarmSnapshot | null;
    onFocusParent: (threadId: string) => void;
    onOpenSwarm?: (threadId: string) => void;
  }

  let {
    client,
    parentThread,
    parentThreadId,
    subagentId,
    agySwarm = null,
    onFocusParent,
    onOpenSwarm,
  }: Props = $props();

  let subagent = $derived<NativeSubagentItem | null>(
    extractNativeSubagents(parentThread, agySwarm).find((s) => s.id === subagentId) ?? null,
  );

  let agySteps = $state<AgySwarmLogEntry[]>([]);
  let logLoading = $state(false);
  let logError = $state<string | null>(null);
  let promptCollapsed = $state(false);
  let copiedKey = $state<string | null>(null);

  async function refreshTranscript(): Promise<void> {
    const current = subagent;
    if (!current) return;
    if (!current.conversationId && !current.swarmMemberName) {
      agySteps = [];
      return;
    }
    logLoading = true;
    logError = null;
    try {
      if (current.swarmMemberName) {
        agySteps = await client.getAgySwarmMemberLog(parentThreadId, current.swarmMemberName);
      } else if (current.conversationId) {
        agySteps = await client.getAgyConversationLog(parentThreadId, current.conversationId);
      }
    } catch (err) {
      logError = formatError(err);
    } finally {
      logLoading = false;
    }
  }

  $effect(() => {
    const cid = subagent?.conversationId;
    const member = subagent?.swarmMemberName;
    const isRunning = subagent?.status === 'running';
    void parentThreadId;
    void subagentId;
    if (!cid && !member) {
      agySteps = [];
      logError = null;
      return;
    }
    void refreshTranscript();
    if (!isRunning) {
      return;
    }
    const timer = setInterval(() => {
      void refreshTranscript();
    }, 1500);
    return () => clearInterval(timer);
  });

  async function handleCopy(key: string, text: string): Promise<void> {
    const ok = await copyTextToClipboard(text);
    if (!ok) return;
    copiedKey = key;
    setTimeout(() => {
      if (copiedKey === key) copiedKey = null;
    }, 1500);
  }
  function stepHasTools(step: AgySwarmLogEntry): boolean {
    return Boolean(step.toolNames && step.toolNames.length > 0);
  }
</script>

<section
  class="subagent-pane"
  data-slot="subagent-pane"
  aria-label={subagent ? `Subagent ${subagent.title}` : 'Native subagent'}
>
  <header class="sa-head" data-slot="subagent-header">
    <div class="sa-head-left">
      <span
        class="dot state-{subagent?.status ?? 'stopped'}"
        data-state={subagent?.status ?? 'stopped'}
        aria-hidden="true"
      ></span>
      {#if subagent}
        <span class="sa-badge source-{subagent.source}">{nativeSubagentBadge(subagent.source)}</span>
        <span class="sa-title truncate" title={subagent.title}>{subagent.title}</span>
        {#if subagent.role && subagent.role !== subagent.title}
          <span class="sa-role-pill truncate" title={subagent.role}>{subagent.role}</span>
        {/if}
        {#if subagent.model}
          <span class="sa-chip truncate" title={subagent.model} translate="no">{subagent.model}</span>
        {/if}
        <span class="sa-status status-{subagent.status}" data-state={subagent.status}>
          {subagent.status}
        </span>
      {:else}
        <span class="sa-title">Subagent unavailable</span>
      {/if}
    </div>
    <div class="sa-head-actions">
      {#if subagent?.source === 'agy-swarm' && onOpenSwarm}
        <button
          type="button"
          class="ghost-btn"
          onclick={() => onOpenSwarm(parentThreadId)}
          title="Open Antigravity Swarm Board"
        >
          Board
        </button>
      {/if}
      {#if subagent?.conversationId || subagent?.swarmMemberName}
        <button
          type="button"
          class="ghost-btn"
          disabled={logLoading}
          aria-label="Refresh transcript"
          onclick={() => void refreshTranscript()}
          title="Refresh on-disk transcript"
        >
          <svg
            class="btn-icon"
            class:spinning={logLoading}
            viewBox="0 0 16 16"
            width="13"
            height="13"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.65" />
            <path d="M13.5 2.75v2.75h-2.75" />
          </svg>
          <span>{logLoading ? 'Refreshing…' : 'Refresh'}</span>
        </button>
      {/if}
      {#if parentThread}
        <button
          type="button"
          class="ghost-btn parent-btn"
          onclick={() => onFocusParent(parentThreadId)}
          title={`Jump back to parent thread ${parentThread.info.title}`}
        >
          <svg
            class="btn-icon"
            viewBox="0 0 16 16"
            width="13"
            height="13"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M8 12.5V3.5" />
            <path d="M4.25 7.25 8 3.5l3.75 3.75" />
          </svg>
          <span class="truncate">{parentThread.info.title}</span>
        </button>
      {/if}
    </div>
  </header>

  <div class="sa-body">
    <div class="sa-stream">
      {#if !subagent}
        <div class="sa-empty">
          <h2 class="sa-empty-title">Subagent unavailable</h2>
          <p class="sa-empty-copy">
            This native subagent is no longer present in the parent thread’s scrollback.
          </p>
          {#if parentThread}
            <button
              type="button"
              class="pill-btn"
              onclick={() => onFocusParent(parentThreadId)}
            >
              Return to {parentThread.info.title}
            </button>
          {/if}
        </div>
      {:else}
        {#if subagent.prompt}
          <article class="sa-card" data-slot="subagent-prompt">
            <div class="sa-card-head">
              <button
                type="button"
                class="sa-collapse-btn"
                aria-expanded={!promptCollapsed}
                onclick={() => (promptCollapsed = !promptCollapsed)}
              >
                <svg
                  class="caret-icon"
                  class:expanded={!promptCollapsed}
                  viewBox="0 0 16 16"
                  width="12"
                  height="12"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.6"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                >
                  <path d="m6 4 4 4-4 4" />
                </svg>
                <span class="sa-label">Brief &amp; Prompt</span>
              </button>
              <button
                type="button"
                class="ghost-btn compact"
                onclick={() => void handleCopy('prompt', subagent.prompt)}
              >
                {copiedKey === 'prompt' ? 'Copied' : 'Copy'}
              </button>
            </div>
            {#if !promptCollapsed}
              <pre class="sa-prose">{subagent.prompt}</pre>
            {/if}
          </article>
        {/if}

        {#if logError}
          <div class="sa-err" role="alert">
            <span class="sa-err-tag">Transcript</span>
            <span class="sa-err-msg">{logError}</span>
          </div>
        {/if}

        {#if agySteps.length > 0}
          <article class="sa-card" data-slot="subagent-transcript">
            <div class="sa-card-head">
              <div class="sa-card-head-left">
                <span class="sa-label">Live Transcript</span>
                <span class="sa-count-pill">{agySteps.length} {agySteps.length === 1 ? 'step' : 'steps'}</span>
              </div>
              {#if subagent.conversationId}
                <span class="sa-cid truncate" title={subagent.conversationId} translate="no">
                  {subagent.conversationId}
                </span>
              {/if}
            </div>
            <div class="sa-steps">
              {#each agySteps as step (step.stepIndex)}
                {@const isTool = stepHasTools(step)}
                {#if step.content}
                  <details class="sa-step-disclosure" class:is-tool={isTool} open={!isTool}>
                    <summary class="sa-step-summary">
                      <svg
                        class="step-chevron"
                        viewBox="0 0 16 16"
                        width="11"
                        height="11"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="1.6"
                        stroke-linecap="round"
                        stroke-linejoin="round"
                        aria-hidden="true"
                      >
                        <path d="m6 4 4 4-4 4" />
                      </svg>
                      <span class="sa-step-idx" translate="no">#{step.stepIndex}</span>
                      <span class="sa-step-type">{step.type}</span>
                      {#if step.status}
                        <span class="sa-step-status">{step.status}</span>
                      {/if}
                      {#if step.toolNames && step.toolNames.length > 0}
                        <span class="sa-tool-pills">
                          {#each step.toolNames as tool (tool)}
                            <span class="sa-tool-pill" translate="no">{tool}</span>
                          {/each}
                        </span>
                      {/if}
                    </summary>
                    <pre class="sa-step-content" class:is-mono={isTool}>{step.content}</pre>
                  </details>
                {:else}
                  <div class="sa-step-static" class:is-tool={isTool}>
                    <span class="sa-step-idx" translate="no">#{step.stepIndex}</span>
                    <span class="sa-step-type">{step.type}</span>
                    {#if step.status}
                      <span class="sa-step-status">{step.status}</span>
                    {/if}
                    {#if step.toolNames && step.toolNames.length > 0}
                      <span class="sa-tool-pills">
                        {#each step.toolNames as tool (tool)}
                          <span class="sa-tool-pill" translate="no">{tool}</span>
                        {/each}
                      </span>
                    {/if}
                  </div>
                {/if}
              {/each}
            </div>
          </article>
        {/if}

        {#if subagent.progressLog}
          <article class="sa-card" data-slot="subagent-activity">
            <div class="sa-card-head">
              <span class="sa-label">Activity</span>
            </div>
            <pre class="sa-code-well">{subagent.progressLog}</pre>
          </article>
        {/if}

        {#if subagent.outputText}
          <article class="sa-card result-card" data-slot="subagent-result">
            <div class="sa-card-head">
              <span class="sa-label">Result</span>
              <button
                type="button"
                class="ghost-btn compact"
                onclick={() => void handleCopy('output', subagent.outputText)}
              >
                {copiedKey === 'output' ? 'Copied' : 'Copy'}
              </button>
            </div>
            <pre class="sa-prose">{subagent.outputText}</pre>
          </article>
        {:else if subagent.status === 'running' && agySteps.length === 0 && !subagent.progressLog}
          <div class="sa-running-note" role="status" aria-live="polite">
            <span class="dot state-running" aria-hidden="true"></span>
            <span>
              Subagent is running inside {parentThread?.info.harness ?? 'harness'}… output will appear live here.
            </span>
          </div>
        {/if}
      {/if}
    </div>
  </div>
</section>

<style>
  .subagent-pane {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
  }

  .sa-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 8px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
    min-width: 0;
  }

  .sa-head-left {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1;
  }

  .sa-head-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.state-running {
    background: var(--accent);
    box-shadow: 0 0 0 3px var(--accent-soft, color-mix(in srgb, var(--accent) 16%, transparent));
    animation: sa-pulse 1.8s var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)) infinite;
  }

  .dot.state-completed {
    background: var(--ok);
  }

  .dot.state-failed {
    background: var(--err);
  }

  @keyframes sa-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.45;
    }
  }

  .sa-badge {
    font-size: 10.5px;
    font-weight: 500;
    padding: 2px 7px;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    flex-shrink: 0;
    letter-spacing: 0.01em;
  }

  .sa-badge.source-agy-swarm {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .sa-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
    min-width: 0;
  }

  .sa-role-pill {
    font-size: 11px;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 8px;
    border-radius: var(--radius-pill, 999px);
    max-width: 140px;
    flex-shrink: 0;
  }

  .sa-chip {
    font-family: var(--font-mono);
    font-size: 10.5px;
    padding: 2px 7px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    max-width: 180px;
    flex-shrink: 0;
  }

  .sa-status {
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    flex-shrink: 0;
    text-transform: capitalize;
  }

  .sa-status.status-running {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .sa-status.status-completed {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .sa-status.status-failed {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .ghost-btn,
  .pill-btn {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 4px 9px;
    font-size: 12px;
    font-weight: 500;
    line-height: 1.3;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ghost-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .ghost-btn.compact {
    padding: 2px 8px;
    font-size: 11.5px;
  }

  .ghost-btn.parent-btn {
    max-width: 210px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .ghost-btn.parent-btn:hover:not(:disabled) {
    border-color: var(--border);
    background: var(--bg-hover);
  }

  .pill-btn {
    padding: 6px 14px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-elevated);
    border-color: var(--border);
    color: var(--fg);
  }

  .pill-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .ghost-btn:focus-visible,
  .pill-btn:focus-visible,
  .sa-collapse-btn:focus-visible,
  .sa-step-summary:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -1px;
  }

  .btn-icon {
    flex-shrink: 0;
  }

  .btn-icon.spinning {
    animation: sa-spin 0.9s linear infinite;
  }

  @keyframes sa-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  .sa-body {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 18px 20px;
  }

  .sa-stream {
    max-width: 860px;
    width: 100%;
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    gap: 14px;
    min-width: 0;
  }

  .sa-empty {
    margin: 28px auto;
    max-width: 420px;
    padding: 24px 20px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    text-align: center;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 10px;
  }

  .sa-empty-title {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    color: var(--fg);
    text-wrap: balance;
  }

  .sa-empty-copy {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.55;
    color: var(--fg-muted);
    text-wrap: pretty;
  }

  .sa-card {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    display: flex;
    flex-direction: column;
    min-width: 0;
    overflow: hidden;
  }

  .sa-card.result-card {
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .sa-card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 8px 12px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    min-width: 0;
  }

  .sa-card-head-left {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .sa-collapse-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    border: 0;
    padding: 2px 4px;
    margin: -2px -4px;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: inherit;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .sa-collapse-btn:hover {
    background: var(--bg-hover);
  }

  .caret-icon {
    color: var(--fg-dim);
    flex-shrink: 0;
    transition: transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .caret-icon.expanded {
    transform: rotate(90deg);
  }

  .sa-label {
    color: var(--fg-muted);
    font-size: 12px;
    font-weight: 600;
    letter-spacing: -0.01em;
  }

  .sa-count-pill {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
  }

  .sa-cid {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    max-width: 240px;
    min-width: 0;
  }

  .sa-prose {
    margin: 0;
    padding: 14px 16px;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
    line-height: 1.6;
    color: var(--fg);
  }

  .sa-code-well {
    margin: 0;
    padding: 12px 14px;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: var(--font-mono);
    font-size: 12px;
    line-height: 1.55;
    color: var(--fg-muted);
    background: var(--bg-code);
    max-height: 360px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .sa-steps {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px;
  }

  .sa-step-disclosure,
  .sa-step-static {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    overflow: hidden;
  }

  .sa-step-static {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 11px;
    flex-wrap: wrap;
  }

  .sa-step-summary {
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 7px 11px;
    list-style: none;
    cursor: pointer;
    flex-wrap: wrap;
    user-select: none;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .sa-step-summary::-webkit-details-marker {
    display: none;
  }

  .sa-step-summary:hover {
    background: var(--bg-hover);
  }

  .step-chevron {
    color: var(--fg-dim);
    flex-shrink: 0;
    transition: transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .sa-step-disclosure[open] > .sa-step-summary .step-chevron {
    transform: rotate(90deg);
  }

  .sa-step-idx {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .sa-step-type {
    font-size: 12px;
    color: var(--fg);
    font-weight: 500;
  }

  .sa-step-status {
    font-size: 10.5px;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .sa-tool-pills {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .sa-tool-pill {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
  }

  .sa-step-content {
    margin: 0;
    padding: 10px 12px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg);
    white-space: pre-wrap;
    word-break: break-word;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 12.5px;
    line-height: 1.55;
    color: var(--fg-muted);
  }

  .sa-step-content.is-mono {
    font-family: var(--font-mono);
    font-size: 11.5px;
    background: var(--bg-code);
  }

  .sa-err {
    display: flex;
    align-items: baseline;
    gap: 8px;
    color: var(--err);
    font-size: 12.5px;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid color-mix(in srgb, var(--err) 35%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .sa-err-tag {
    font-size: 11px;
    font-weight: 600;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    background: color-mix(in srgb, var(--err) 18%, transparent);
    flex-shrink: 0;
  }

  .sa-err-msg {
    min-width: 0;
    word-break: break-word;
  }

  .sa-running-note {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 12.5px;
    color: var(--fg-muted);
    padding: 14px 16px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (prefers-reduced-motion: reduce) {
    .dot.state-running,
    .btn-icon.spinning {
      animation: none;
    }

    .ghost-btn,
    .pill-btn,
    .sa-collapse-btn,
    .caret-icon,
    .sa-step-summary,
    .step-chevron {
      transition: none;
    }
  }
</style>
