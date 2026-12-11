<script lang="ts">
  import antigravityIcon from '../assets/icons/antigravity.svg';
  import claudeIcon from '../assets/icons/claude.svg';
  import codexIcon from '../assets/icons/codex.svg';
  import { formatError, harnessBadge, type BackendClient } from './backend';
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
    AddWorkspaceRequest,
    AgentInfo,
    ModelRepositorySnapshot,
    QuickLaunchOptions,
    Workspace,
  } from './types';

  interface Props {
    paneId: string;
    focused?: boolean;
    client?: BackendClient;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    threads: ThreadsState;
    agents: AgentInfo[];
    defaultHarness?: string;
    acpPrefs?: Record<string, ACPUIPrefs>;
    modelRepo?: ModelRepositorySnapshot | null;
    onSelectWorkspace: (id: string) => void;
    onAddWorkspace?: (req: AddWorkspaceRequest) => Promise<boolean>;
    onOpenSettings?: () => void;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onQuickLaunchInPane: (paneId: string, opts: QuickLaunchOptions) => Promise<void>;
    onArchiveThread?: (threadId: string) => Promise<void>;
    onCloseThread?: (threadId: string) => Promise<void>;
  }

  let {
    paneId,
    focused = false,
    client,
    workspaces,
    activeWorkspaceId,
    threads,
    agents,
    defaultHarness = '',
    acpPrefs,
    modelRepo = null,
    onSelectWorkspace,
    onAddWorkspace,
    onOpenSettings,
    onOpenThreadInPane,
    onQuickLaunchInPane,
    onArchiveThread,
    onCloseThread,
  }: Props = $props();

  let promptEl = $state<HTMLTextAreaElement | null>(null);
  let promptText = $state('');
  let launchMode = $state<'workspace' | 'scratch'>('workspace');
  let selectedWorkspaceId = $state('');
  let selectedHarness = $state('agy');
  let selectedModel = $state('');
  let selectedEffort = $state<EffortLevel>('');
  let launching = $state(false);
  let launchError = $state<string | null>(null);

  // Inline workspace creator state
  let wsCreatorMode = $state<'closed' | 'path' | 'clone'>('closed');
  let newWsName = $state('');
  let newWsRoots = $state('');
  let cloneUrl = $state('');
  let cloneParentDir = $state('');
  let cloneName = $state('');
  let wsCreatorBusy = $state(false);
  let wsCreatorError = $state<string | null>(null);

  $effect(() => {
    if (focused && promptEl && wsCreatorMode === 'closed') {
      const active = document.activeElement;
      if (!active || active === document.body) {
        promptEl.focus();
      }
    }
  });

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

  async function handlePickWorkspaceFolder(): Promise<void> {
    if (!client || !onAddWorkspace || wsCreatorBusy) return;
    wsCreatorBusy = true;
    wsCreatorError = null;
    try {
      const picked = (await client.pickFolder('Select Workspace Folder')).trim();
      if (!picked) return;
      const ok = await onAddWorkspace({ roots: [picked] });
      if (ok) {
        launchMode = 'workspace';
        wsCreatorMode = 'closed';
      }
    } catch (err) {
      wsCreatorError = formatError(err);
    } finally {
      wsCreatorBusy = false;
    }
  }

  async function handleAddWorkspacePath(event: Event): Promise<void> {
    event.preventDefault();
    if (!onAddWorkspace || wsCreatorBusy) return;
    const roots = newWsRoots
      .split(/[\n,]/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (roots.length === 0) {
      wsCreatorError = 'Enter at least one folder path.';
      return;
    }
    wsCreatorBusy = true;
    wsCreatorError = null;
    try {
      const ok = await onAddWorkspace({ name: newWsName.trim() || undefined, roots });
      if (ok) {
        launchMode = 'workspace';
        newWsName = '';
        newWsRoots = '';
        wsCreatorMode = 'closed';
        promptEl?.focus();
      }
    } catch (err) {
      wsCreatorError = formatError(err);
    } finally {
      wsCreatorBusy = false;
    }
  }

  async function handlePickCloneParent(): Promise<void> {
    if (!client || wsCreatorBusy) return;
    try {
      const picked = (await client.pickFolder('Select Clone Destination Folder')).trim();
      if (picked) cloneParentDir = picked;
    } catch (err) {
      wsCreatorError = formatError(err);
    }
  }

  async function handleCloneWorkspace(event: Event): Promise<void> {
    event.preventDefault();
    if (!client || wsCreatorBusy) return;
    const url = cloneUrl.trim();
    const parentDir = cloneParentDir.trim();
    if (!url || !parentDir) {
      wsCreatorError = 'Repository URL and destination folder are required.';
      return;
    }
    wsCreatorBusy = true;
    wsCreatorError = null;
    try {
      const created = await client.cloneWorkspace({
        url,
        parentDir,
        name: cloneName.trim() || undefined,
      });
      launchMode = 'workspace';
      selectedWorkspaceId = created.id;
      onSelectWorkspace(created.id);
      cloneUrl = '';
      cloneParentDir = '';
      cloneName = '';
      wsCreatorMode = 'closed';
      promptEl?.focus();
    } catch (err) {
      wsCreatorError = formatError(err);
    } finally {
      wsCreatorBusy = false;
    }
  }

  function handleHarnessKeydown(event: KeyboardEvent, index: number): void {
    if (agents.length === 0) return;
    if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
      event.preventDefault();
      const next = agents[(index + 1) % agents.length];
      selectedHarness = next.id;
    } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
      event.preventDefault();
      const prev = agents[(index - 1 + agents.length) % agents.length];
      selectedHarness = prev.id;
    }
  }

  async function submitLaunch(): Promise<void> {
    const trimmed = promptText.trim();
    if (trimmed.toLowerCase() === '/settings' && onOpenSettings) {
      promptText = '';
      onOpenSettings();
      return;
    }
    const isScratch = launchMode === 'scratch';
    if (launching || (!isScratch && !selectedWorkspaceId)) return;
    launching = true;
    launchError = null;
    try {
      const { model, effort } = splitModelAndEffort(selectedModel, selectedEffort);
      const initialPrompt = trimmed || undefined;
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
          bind:this={promptEl}
          bind:value={promptText}
          rows="2"
          placeholder="Message… (or /settings)"
          aria-label="Prompt"
          disabled={launching}
          onkeydown={handleKeydown}
        ></textarea>
      </div>

      <div class="controls-bar">
        <!-- Harness icon selector -->
        <div class="icon-group" role="radiogroup" aria-label="Harness">
          {#each agents as agent, idx (agent.id)}
            <button
              type="button"
              role="radio"
              aria-checked={selectedHarness === agent.id}
              class="harness-icon-btn"
              class:selected={selectedHarness === agent.id}
              class:unavail={!agent.available}
              aria-label={agent.name}
              title={agent.available ? agent.name : `${agent.name} (${agent.detail || 'not installed'})`}
              onclick={() => (selectedHarness = agent.id)}
              onkeydown={(e) => handleHarnessKeydown(e, idx)}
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
            <option value={ef.value}>{ef.label}</option>
          {/each}
        </select>

        <!-- Scope & Workspace selector -->
        <div class="scope-group">
          <button
            type="button"
            class="scope-btn"
            class:selected={launchMode === 'workspace'}
            aria-pressed={launchMode === 'workspace'}
            onclick={() => (launchMode = 'workspace')}
          >
            Workspace
          </button>
          <button
            type="button"
            class="scope-btn"
            class:selected={launchMode === 'scratch'}
            aria-pressed={launchMode === 'scratch'}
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
              onchange={() => {
                if (selectedWorkspaceId) onSelectWorkspace(selectedWorkspaceId);
              }}
            >
              {#each workspaces as ws (ws.id)}
                <option value={ws.id}>{ws.name}</option>
              {/each}
            </select>
          {/if}
          {#if onAddWorkspace || client}
            <button
              type="button"
              class="scope-btn"
              class:selected={wsCreatorMode !== 'closed'}
              aria-expanded={wsCreatorMode !== 'closed'}
              title="Create or add workspace"
              onclick={() => {
                wsCreatorError = null;
                wsCreatorMode = wsCreatorMode === 'closed' ? 'path' : 'closed';
              }}
            >
              + New
            </button>
          {/if}
        </div>
      </div>

      {#if launchError}
        <div class="err">[err] {launchError}</div>
      {/if}
    </form>

    {#if wsCreatorMode !== 'closed' && (onAddWorkspace || client)}
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
      <section
        class="card ws-creator"
        aria-label="Create workspace"
        onkeydown={(e) => {
          if (e.key === 'Escape') {
            e.preventDefault();
            wsCreatorMode = 'closed';
            promptEl?.focus();
          }
        }}
      >
        <div class="card-head-row">
          <span class="card-title">New Workspace</span>
          <div class="ws-creator-tabs" role="tablist" aria-label="Workspace creation method">
            {#if client && onAddWorkspace}
              <button
                type="button"
                class="scope-btn"
                disabled={wsCreatorBusy}
                onclick={() => void handlePickWorkspaceFolder()}
              >
                Pick Folder…
              </button>
            {/if}
            {#if onAddWorkspace}
              <button
                type="button"
                role="tab"
                aria-selected={wsCreatorMode === 'path'}
                class="scope-btn"
                class:selected={wsCreatorMode === 'path'}
                onclick={() => {
                  wsCreatorError = null;
                  wsCreatorMode = 'path';
                }}
              >
                Path
              </button>
            {/if}
            {#if client}
              <button
                type="button"
                role="tab"
                aria-selected={wsCreatorMode === 'clone'}
                class="scope-btn"
                class:selected={wsCreatorMode === 'clone'}
                onclick={() => {
                  wsCreatorError = null;
                  wsCreatorMode = 'clone';
                }}
              >
                Clone
              </button>
            {/if}
            <button
              type="button"
              class="scope-btn"
              aria-label="Close workspace creator"
              onclick={() => {
                wsCreatorMode = 'closed';
                promptEl?.focus();
              }}
            >
              ×
            </button>
          </div>
        </div>

        {#if wsCreatorError}
          <div class="err">[err] {wsCreatorError}</div>
        {/if}

        {#if wsCreatorMode === 'path' && onAddWorkspace}
          <form class="ws-form" onsubmit={handleAddWorkspacePath}>
            <input
              type="text"
              class="ws-input"
              bind:value={newWsRoots}
              placeholder="Folder path (e.g. C:\Users\...\my-repo)"
              aria-label="Workspace folder path"
              disabled={wsCreatorBusy}
              required
            />
            <div class="ws-form-row">
              <input
                type="text"
                class="ws-input"
                bind:value={newWsName}
                placeholder="Optional display name"
                aria-label="Workspace name"
                disabled={wsCreatorBusy}
              />
              <button type="submit" class="scope-btn selected" disabled={wsCreatorBusy}>
                {wsCreatorBusy ? 'Adding…' : 'Add Workspace'}
              </button>
            </div>
          </form>
        {:else if wsCreatorMode === 'clone' && client}
          <form class="ws-form" onsubmit={handleCloneWorkspace}>
            <input
              type="text"
              class="ws-input"
              bind:value={cloneUrl}
              placeholder="Git URL (https://… or git@…)"
              aria-label="Git repository URL"
              disabled={wsCreatorBusy}
              required
            />
            <div class="ws-form-row">
              <input
                type="text"
                class="ws-input"
                bind:value={cloneParentDir}
                placeholder="Destination parent folder"
                aria-label="Clone destination folder"
                disabled={wsCreatorBusy}
                required
              />
              <button
                type="button"
                class="scope-btn"
                disabled={wsCreatorBusy}
                onclick={() => void handlePickCloneParent()}
              >
                Browse…
              </button>
            </div>
            <div class="ws-form-row">
              <input
                type="text"
                class="ws-input"
                bind:value={cloneName}
                placeholder="Optional folder name"
                aria-label="Cloned folder name"
                disabled={wsCreatorBusy}
              />
              <button type="submit" class="scope-btn selected" disabled={wsCreatorBusy}>
                {wsCreatorBusy ? 'Cloning…' : 'Clone & Add'}
              </button>
            </div>
          </form>
        {/if}
      </section>
    {/if}

    <div class="launcher-grid">
      <!-- Active Workspaces -->
      <section class="card">
        <div class="card-head-row">
          <span class="card-title">Workspaces</span>
          {#if onAddWorkspace || client}
            <button
              type="button"
              class="scope-btn"
              onclick={() => {
                wsCreatorError = null;
                wsCreatorMode = wsCreatorMode === 'closed' ? 'path' : 'closed';
              }}
            >
              + Add
            </button>
          {/if}
        </div>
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

  .card-head-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .ws-creator {
    gap: 8px;
  }

  .ws-creator-tabs {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .ws-form {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .ws-form-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .ws-input {
    flex: 1;
    min-width: 0;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
    padding: 4px 8px;
    font: inherit;
    font-size: 0.88em;
  }

  .ws-input:focus {
    outline: none;
    border-color: var(--accent);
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
