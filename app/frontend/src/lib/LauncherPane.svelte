<script lang="ts">
  import antigravityIcon from '../assets/icons/antigravity.svg';
  import claudeIcon from '../assets/icons/claude.svg';
  import codexIcon from '../assets/icons/codex.svg';
  import { harnessBadge } from './backend';
  import { shouldSubmitPrompt } from './commands';
  import { copyText, openContextMenu } from './contextMenu';
  import {
    defaultEffortForHarness,
    defaultModelForHarness,
    effortsForModel,
    modelsForHarness,
    splitModelAndEffort,
    type EffortLevel,
  } from './models';
  import type { ThreadsState } from './threads';
  import type {
    ACPUIPrefs,
    AgentInfo,
    ModelRepositorySnapshot,
    QuickLaunchOptions,
    Workspace,
  } from './types';

  interface Props {
    paneId: string;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    threads: ThreadsState;
    agents: AgentInfo[];
    defaultHarness?: string;
    acpPrefs?: Record<string, ACPUIPrefs>;
    modelRepo?: ModelRepositorySnapshot | null;
    onSelectWorkspace: (id: string) => void;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onQuickLaunchInPane: (paneId: string, opts: QuickLaunchOptions) => Promise<void>;
    onArchiveThread?: (threadId: string) => Promise<void>;
    onCloseThread?: (threadId: string) => Promise<void>;
  }

  let {
    paneId,
    workspaces,
    activeWorkspaceId,
    threads,
    agents,
    defaultHarness = '',
    acpPrefs,
    modelRepo = null,
    onSelectWorkspace,
    onOpenThreadInPane,
    onQuickLaunchInPane,
    onArchiveThread,
    onCloseThread,
  }: Props = $props();

  let promptText = $state('');
  let launchMode = $state<'workspace' | 'scratch'>('workspace');
  let selectedWorkspaceId = $state('');
  let selectedHarness = $state('agy');
  let selectedModel = $state('');
  let selectedEffort = $state<EffortLevel>('');
  let launching = $state(false);
  let launchError = $state<string | null>(null);

  $effect(() => {
    if (activeWorkspaceId && workspaces.some((w) => w.id === activeWorkspaceId)) {
      selectedWorkspaceId = activeWorkspaceId;
    } else if (!workspaces.some((w) => w.id === selectedWorkspaceId)) {
      selectedWorkspaceId = workspaces[0]?.id ?? '';
    }
  });

  $effect(() => {
    if (defaultHarness && agents.some((a) => a.id === defaultHarness)) {
      selectedHarness = defaultHarness;
    } else if (agents.length > 0 && !agents.some((a) => a.id === selectedHarness)) {
      selectedHarness = agents[0].id;
    }
  });

  let modelOptions = $derived.by(() => {
    const base = [...modelsForHarness(selectedHarness, modelRepo)];
    const configured = acpPrefs?.[selectedHarness]?.defaultModel?.trim();
    if (configured && !base.some((m) => m.value === configured)) {
      base.unshift({ value: configured, label: configured });
    }
    return base;
  });
  let effortOptions = $derived(effortsForModel(selectedHarness, selectedModel, modelRepo));

  let lastAppliedHarness = $state('');
  let lastAppliedPrefSig = $state('');

  $effect(() => {
    const defModel = defaultModelForHarness(selectedHarness, acpPrefs, modelRepo);
    const defEffort = defaultEffortForHarness(selectedHarness, acpPrefs, defModel, modelRepo);
    const sig = `${selectedHarness}:${defModel}:${defEffort}`;
    if (selectedHarness !== lastAppliedHarness || sig !== lastAppliedPrefSig) {
      lastAppliedHarness = selectedHarness;
      lastAppliedPrefSig = sig;
      selectedModel = defModel;
      selectedEffort = defEffort;
      return;
    }
    if (modelOptions.length > 0 && !modelOptions.some((m) => m.value === selectedModel)) {
      selectedModel = defModel;
    }
    if (!effortOptions.some((e) => e.value === selectedEffort)) {
      selectedEffort = defEffort;
    }
  });

  let workspaceNameById = $derived.by(() => {
    const map: Record<string, string> = {};
    for (const w of workspaces) map[w.id] = w.name;
    return map;
  });

  let orderedThreads = $derived(
    threads.order
      .map((id) => threads.byId[id])
      .filter((r): r is NonNullable<typeof r> => Boolean(r) && !r.info.archived),
  );

  async function submitLaunch(): Promise<void> {
    const isScratch = launchMode === 'scratch';
    if (launching || (!isScratch && !selectedWorkspaceId)) return;
    launching = true;
    launchError = null;
    try {
      const { model, effort } = splitModelAndEffort(selectedModel, selectedEffort);
      const initialPrompt = promptText.trim() || undefined;
      await onQuickLaunchInPane(paneId, {
        harness: selectedHarness,
        workspaceId: isScratch ? '' : selectedWorkspaceId,
        scratch: isScratch,
        model: model || undefined,
        effort: effort || undefined,
        initialPrompt,
      });
      promptText = '';
    } catch (err) {
      launchError = err instanceof Error ? err.message : String(err);
    } finally {
      launching = false;
    }
  }

  function handleKeydown(event: KeyboardEvent): void {
    if (shouldSubmitPrompt(event)) {
      event.preventDefault();
      void submitLaunch();
    }
  }
</script>

<div class="launcher">
  <div class="launcher-inner">
    <!-- Clean TUI prompt box -->
    <form
      class="prompt-card"
      onsubmit={(e) => {
        e.preventDefault();
        void submitLaunch();
      }}
    >
      <div class="prompt-input-row">
        <span class="prompt-glyph" aria-hidden="true">&gt;</span>
        <textarea
          bind:value={promptText}
          rows="2"
          placeholder="Message…"
          aria-label="Prompt"
          disabled={launching}
          onkeydown={handleKeydown}
        ></textarea>
      </div>

      <div class="controls-bar">
        <!-- Harness icon selector -->
        <div class="icon-group" role="radiogroup" aria-label="Harness">
          {#each agents as agent (agent.id)}
            <button
              type="button"
              class="harness-icon-btn"
              class:selected={selectedHarness === agent.id}
              class:unavail={!agent.available}
              aria-label={agent.name}
              title={agent.available ? agent.name : `${agent.name} (${agent.detail || 'not installed'})`}
              onclick={() => (selectedHarness = agent.id)}
            >
              {#if agent.id === 'agy'}
                <img src={antigravityIcon} alt="" class="brand-icon" width="16" height="16" draggable="false" />
              {:else if agent.id === 'claude'}
                <img src={claudeIcon} alt="" class="brand-icon" width="16" height="16" draggable="false" />
              {:else}
                <img src={codexIcon} alt="" class="brand-icon codex-icon" width="16" height="16" draggable="false" />
              {/if}
            </button>
          {/each}
        </div>

        <!-- Model selector -->
        <select
          class="compact-select"
          bind:value={selectedModel}
          aria-label="Model"
          disabled={launching || modelOptions.length === 0}
        >
          {#if modelOptions.length === 0}
            <option value="">Discovering models…</option>
          {:else}
            {#each modelOptions as m (m.value)}
              <option value={m.value}>{m.label}</option>
            {/each}
          {/if}
        </select>

        <!-- Effort selector -->
        <select
          class="compact-select"
          bind:value={selectedEffort}
          aria-label="Effort"
          disabled={launching}
        >
          {#each effortOptions as ef (ef.value)}
            <option value={ef.value}>Effort: {ef.label}</option>
          {/each}
        </select>

        <!-- Scope selector -->
        <div class="scope-group">
          <button
            type="button"
            class="scope-btn"
            class:selected={launchMode === 'workspace'}
            onclick={() => (launchMode = 'workspace')}
          >
            Workspace
          </button>
          <button
            type="button"
            class="scope-btn"
            class:selected={launchMode === 'scratch'}
            onclick={() => (launchMode = 'scratch')}
          >
            Scratch
          </button>
          {#if launchMode === 'workspace' && workspaces.length > 0}
            <select
              class="compact-select ws-select"
              bind:value={selectedWorkspaceId}
              aria-label="Workspace"
              disabled={launching}
            >
              {#each workspaces as ws (ws.id)}
                <option value={ws.id}>{ws.name}</option>
              {/each}
            </select>
          {/if}
        </div>
      </div>

      {#if launchError}
        <div class="err">[err] {launchError}</div>
      {/if}
    </form>

    <div class="launcher-grid">
      <!-- Active Workspaces -->
      <section class="card">
        <div class="card-title">Workspaces</div>
        {#if workspaces.length === 0}
          <div class="muted">None</div>
        {:else}
          <ul class="item-list">
            {#each workspaces as ws (ws.id)}
              {@const active = ws.id === selectedWorkspaceId}
              <li>
                <button
                  type="button"
                  class="list-btn"
                  class:active
                  onclick={() => {
                    launchMode = 'workspace';
                    selectedWorkspaceId = ws.id;
                    onSelectWorkspace(ws.id);
                  }}
                  oncontextmenu={(e) => {
                    openContextMenu(e, [
                      {
                        label: 'Select Workspace',
                        action: () => {
                          launchMode = 'workspace';
                          selectedWorkspaceId = ws.id;
                          onSelectWorkspace(ws.id);
                        },
                      },
                      ...(ws.roots[0]
                        ? [
                            {
                              label: 'Copy Path',
                              action: () => copyText(ws.roots[0]),
                            },
                          ]
                        : []),
                    ]);
                  }}
                >
                  <span class="glyph">{active ? '●' : '○'}</span>
                  <span class="truncate item-name">{ws.name}</span>
                </button>
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <!-- Active Threads -->
      <section class="card">
        <div class="card-title">Threads</div>
        {#if orderedThreads.length === 0}
          <div class="muted">None</div>
        {:else}
          <ul class="item-list">
            {#each orderedThreads as rec (rec.info.threadId)}
              {@const tid = rec.info.threadId}
              {@const state = rec.session.runState}
              <li class="thread-item">
                <button
                  type="button"
                  class="list-btn"
                  onclick={() => onOpenThreadInPane(paneId, tid)}
                  oncontextmenu={(e) => {
                    openContextMenu(e, [
                      {
                        label: 'Open in Pane',
                        action: () => onOpenThreadInPane(paneId, tid),
                      },
                      {
                        label: 'Copy Thread ID',
                        action: () => copyText(tid),
                      },
                      ...(onArchiveThread || onCloseThread ? [{ kind: 'separator' as const }] : []),
                      ...(onArchiveThread
                        ? [
                            {
                              label: 'Archive Thread',
                              action: () => void onArchiveThread(tid),
                            },
                          ]
                        : []),
                      ...(onCloseThread
                        ? [
                            {
                              label: 'Delete Thread',
                              danger: true,
                              action: () => void onCloseThread(tid),
                            },
                          ]
                        : []),
                    ]);
                  }}
                >
                  <span class="dot state-{state}" aria-hidden="true"></span>
                  <span class="badge">{harnessBadge(rec.info.harness, agents)}</span>
                  <span class="truncate item-name">{rec.info.title}</span>
                  {#if rec.info.scratch}
                    <span class="meta">scratch</span>
                  {:else if workspaceNameById[rec.info.workspaceId]}
                    <span class="meta truncate">{workspaceNameById[rec.info.workspaceId]}</span>
                  {/if}
                </button>
                {#if onArchiveThread || onCloseThread}
                  <div class="thread-item-actions">
                    {#if onArchiveThread}
                      <button
                        type="button"
                        class="row-action-btn"
                        title="Archive thread (keep history)"
                        aria-label={`Archive ${rec.info.title}`}
                        onclick={() => void onArchiveThread(tid)}
                      >
                        ⊟
                      </button>
                    {/if}
                    {#if onCloseThread}
                      <button
                        type="button"
                        class="row-action-btn danger"
                        title="Delete thread permanently"
                        aria-label={`Delete ${rec.info.title}`}
                        onclick={() => void onCloseThread(tid)}
                      >
                        ×
                      </button>
                    {/if}
                  </div>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      </section>
    </div>
  </div>
</div>

<style>
  .launcher {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    display: flex;
    justify-content: center;
    padding: 24px 18px;
  }

  .launcher-inner {
    width: 100%;
    max-width: 760px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .prompt-card {
    border: 1px solid var(--border-strong);
    background: var(--bg-elevated);
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .prompt-input-row {
    display: flex;
    align-items: flex-start;
    gap: 8px;
  }

  .prompt-glyph {
    color: var(--accent);
    padding-top: 4px;
    font-weight: 600;
  }

  textarea {
    flex: 1;
    min-width: 0;
    resize: none;
    border: none;
    background: transparent;
    color: var(--fg);
    padding: 3px 0;
    font: inherit;
    outline: none;
  }

  .controls-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    padding-top: 8px;
    border-top: 1px solid var(--border);
  }

  .icon-group,
  .scope-group {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .scope-group {
    margin-left: auto;
  }

  .harness-icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 26px;
    padding: 0;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px solid var(--border);
  }

  .harness-icon-btn.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: rgba(88, 166, 255, 0.12);
  }

  .harness-icon-btn.unavail {
    opacity: 0.45;
  }

  .brand-icon {
    width: 16px;
    height: 16px;
    display: block;
    object-fit: contain;
    pointer-events: none;
  }

  .codex-icon {
    filter: invert(1);
  }

  :global([data-theme='light-tui']) .codex-icon {
    filter: none;
  }

  .compact-select {
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg);
    padding: 3px 6px;
    font-size: 11px;
    font-family: inherit;
    height: 26px;
  }

  .ws-select {
    max-width: 140px;
  }

  .scope-btn {
    height: 26px;
    padding: 0 8px;
    font-size: 11px;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px solid var(--border);
  }

  .scope-btn.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: rgba(88, 166, 255, 0.1);
  }

  .launcher-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
    gap: 12px;
  }

  .card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .card-title {
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.06em;
  }

  .item-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .list-btn {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 8px;
    text-align: left;
    padding: 5px 8px;
    background: transparent;
    border-color: transparent;
  }

  .list-btn:hover {
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .list-btn.active {
    border-color: var(--accent);
    background: rgba(88, 166, 255, 0.08);
  }

  .item-name {
    color: var(--fg);
    flex: 1 1 auto;
    min-width: 0;
  }

  .thread-item {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .thread-item .list-btn {
    flex: 1 1 auto;
    min-width: 0;
  }

  .thread-item-actions {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
  }

  .row-action-btn {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-dim);
    padding: 2px 5px;
    font-size: 12px;
    line-height: 1;
    cursor: pointer;
  }

  .row-action-btn:hover {
    color: var(--fg);
    border-color: var(--border);
  }

  .row-action-btn.danger:hover {
    color: var(--err);
    border-color: var(--err);
  }

  .badge {
    font-size: 10px;
    color: var(--accent);
    border: 1px solid var(--border);
    padding: 0 4px;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    max-width: 160px;
  }

  .glyph {
    color: var(--accent);
    font-size: 11px;
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--fg-dim);
    flex-shrink: 0;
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

  .muted {
    color: var(--fg-dim);
    font-size: 12px;
  }

  .err {
    color: var(--err);
    font-size: 12px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
