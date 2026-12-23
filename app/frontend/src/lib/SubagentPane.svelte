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
</script>

<section class="subagent-pane" aria-label={subagent ? `Subagent ${subagent.title}` : 'Native subagent'}>
  <header class="sa-head">
    <div class="sa-head-left">
      <span class="dot state-{subagent?.status ?? 'stopped'}" aria-hidden="true"></span>
      {#if subagent}
        <span class="sa-badge source-{subagent.source}">{nativeSubagentBadge(subagent.source)}</span>
        <span class="sa-title truncate" title={subagent.title}>{subagent.title}</span>
        {#if subagent.role && subagent.role !== subagent.title}
          <span class="sa-meta">({subagent.role})</span>
        {/if}
        {#if subagent.model}
          <span class="sa-chip">{subagent.model}</span>
        {/if}
        <span class="sa-status status-{subagent.status}">{subagent.status}</span>
      {:else}
        <span class="sa-title">Subagent unavailable</span>
      {/if}
    </div>
    <div class="sa-head-actions">
      {#if subagent?.source === 'agy-swarm' && onOpenSwarm}
        <button
          type="button"
          class="mini"
          onclick={() => onOpenSwarm(parentThreadId)}
          title="Open Antigravity Swarm Board"
        >
          Board
        </button>
      {/if}
      {#if subagent?.conversationId || subagent?.swarmMemberName}
        <button
          type="button"
          class="mini"
          disabled={logLoading}
          onclick={() => void refreshTranscript()}
          title="Refresh on-disk transcript"
        >
          {logLoading ? '…' : 'Refresh'}
        </button>
      {/if}
      {#if parentThread}
        <button
          type="button"
          class="mini"
          onclick={() => onFocusParent(parentThreadId)}
          title={`Jump back to parent thread ${parentThread.info.title}`}
        >
          ↑ {parentThread.info.title}
        </button>
      {/if}
    </div>
  </header>

  <div class="sa-body">
    {#if !subagent}
      <div class="sa-empty">
        <p class="muted">
          This native subagent is no longer present in the parent thread's scrollback.
        </p>
        {#if parentThread}
          <button type="button" class="mini" onclick={() => onFocusParent(parentThreadId)}>
            Return to {parentThread.info.title}
          </button>
        {/if}
      </div>
    {:else}
      {#if subagent.prompt}
        <div class="sa-card">
          <div class="sa-card-head">
            <button
              type="button"
              class="sa-collapse-btn"
              onclick={() => (promptCollapsed = !promptCollapsed)}
            >
              <span class="caret" aria-hidden="true">{promptCollapsed ? '▸' : '▾'}</span>
              <span class="sa-label">brief / prompt</span>
            </button>
            <button
              type="button"
              class="mini"
              onclick={() => void handleCopy('prompt', subagent.prompt)}
            >
              {copiedKey === 'prompt' ? 'Copied' : 'Copy'}
            </button>
          </div>
          {#if !promptCollapsed}
            <pre class="sa-pre">{subagent.prompt}</pre>
          {/if}
        </div>
      {/if}

      {#if logError}
        <div class="sa-err">[transcript] {logError}</div>
      {/if}

      {#if agySteps.length > 0}
        <div class="sa-card">
          <div class="sa-card-head">
            <span class="sa-label">live transcript ({agySteps.length} steps)</span>
            {#if subagent.conversationId}
              <span class="sa-meta truncate">{subagent.conversationId}</span>
            {/if}
          </div>
          <div class="sa-steps">
            {#each agySteps as step (step.stepIndex)}
              <div class="sa-step">
                <div class="sa-step-head">
                  <span class="sa-step-idx">#{step.stepIndex}</span>
                  <span class="sa-step-type">{step.type}</span>
                  {#if step.status}
                    <span class="sa-meta">[{step.status}]</span>
                  {/if}
                  {#if step.toolNames && step.toolNames.length > 0}
                    <span class="sa-tools">{step.toolNames.join(', ')}</span>
                  {/if}
                </div>
                {#if step.content}
                  <pre class="sa-pre muted">{step.content}</pre>
                {/if}
              </div>
            {/each}
          </div>
        </div>
      {/if}

      {#if subagent.progressLog}
        <div class="sa-card">
          <div class="sa-card-head">
            <span class="sa-label">activity</span>
          </div>
          <pre class="sa-pre">{subagent.progressLog}</pre>
        </div>
      {/if}

      {#if subagent.outputText}
        <div class="sa-card">
          <div class="sa-card-head">
            <span class="sa-label">result</span>
            <button
              type="button"
              class="mini"
              onclick={() => void handleCopy('output', subagent.outputText)}
            >
              {copiedKey === 'output' ? 'Copied' : 'Copy'}
            </button>
          </div>
          <pre class="sa-pre">{subagent.outputText}</pre>
        </div>
      {:else if subagent.status === 'running' && agySteps.length === 0 && !subagent.progressLog}
        <div class="sa-running-note muted">
          Subagent is running inside {parentThread?.info.harness ?? 'harness'}… output will appear live here.
        </div>
      {/if}
    {/if}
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
  }

  .sa-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 10px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
    flex-shrink: 0;
    min-width: 0;
  }

  .sa-head-left {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
    flex: 1;
  }

  .sa-head-actions {
    display: flex;
    align-items: center;
    gap: 5px;
    flex-shrink: 0;
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.state-running {
    background: var(--accent);
  }

  .dot.state-completed {
    background: var(--ok);
  }

  .dot.state-failed {
    background: var(--err);
  }

  .sa-badge {
    font-size: 10px;
    padding: 0 4px;
    border: 1px solid var(--border);
    color: var(--accent);
    flex-shrink: 0;
  }

  .sa-badge.source-agy-swarm {
    color: var(--warn);
    border-color: var(--warn);
  }

  .sa-title {
    font-weight: 600;
    min-width: 0;
  }

  .sa-meta {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .sa-chip {
    font-size: 10px;
    padding: 0 5px;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .sa-status {
    font-size: 11px;
    flex-shrink: 0;
  }

  .sa-status.status-running {
    color: var(--accent);
  }

  .sa-status.status-completed {
    color: var(--ok);
  }

  .sa-status.status-failed {
    color: var(--err);
  }

  .sa-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .sa-empty {
    padding: 20px;
    text-align: center;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 10px;
  }

  .sa-card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    display: flex;
    flex-direction: column;
  }

  .sa-card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
  }

  .sa-collapse-btn {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 0;
    padding: 0;
    background: transparent;
  }

  .sa-collapse-btn:hover {
    background: transparent;
  }

  .caret {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .sa-label {
    color: var(--fg-muted);
    font-size: 11px;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    font-weight: 600;
  }

  .sa-pre {
    margin: 0;
    padding: 8px 10px;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: inherit;
    font-size: 12px;
    line-height: 1.45;
  }

  .sa-steps {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px;
  }

  .sa-step {
    border-left: 2px solid var(--border);
    background: var(--bg);
    padding: 4px 8px;
  }

  .sa-step-head {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 11px;
    flex-wrap: wrap;
  }

  .sa-step-idx {
    color: var(--fg-dim);
  }

  .sa-step-type {
    color: var(--accent);
    font-weight: 600;
  }

  .sa-tools {
    color: var(--warn);
    font-size: 11px;
  }

  .sa-err {
    color: var(--err);
    font-size: 12px;
    padding: 6px 8px;
    border: 1px solid var(--err);
    background: color-mix(in srgb, var(--err) 8%, var(--bg));
  }

  .sa-running-note {
    font-size: 12px;
    padding: 10px;
    border: 1px dashed var(--border);
  }

  .mini {
    font-size: 11px;
    padding: 1px 7px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .muted {
    color: var(--fg-muted);
  }
</style>
