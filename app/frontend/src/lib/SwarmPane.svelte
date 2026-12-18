<script lang="ts">
  import antigravityIcon from '../assets/icons/antigravity.svg';
  import claudeIcon from '../assets/icons/claude.svg';
  import codexIcon from '../assets/icons/codex.svg';
  import ApexSelect, { type ApexSelectOption } from './ApexSelect.svelte';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import {
    defaultEffortForHarness,
    defaultModelForAccount,
    effortsForAccountModel,
    modelsForAccount,
    providerAccountOptions,
    splitModelAndEffort,
    type EffortLevel,
  } from './models';
  import { toolStatusLabel } from './stream';
  import { buildSwarmPrompt, extractSwarmActivity } from './swarm';
  import type { ThreadRecord, ThreadsState } from './threads';
  import type {
    ACPUIPrefs,
    AgentInfo,
    ModelRepositorySnapshot,
    QuickLaunchOptions,
    Workspace,
  } from './types';

  interface Props {
    paneId: string;
    client: BackendClient;
    threads: ThreadsState;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    agents: AgentInfo[];
    defaultHarness?: string;
    acpPrefs?: Record<string, ACPUIPrefs>;
    modelRepo?: ModelRepositorySnapshot | null;
    rootThreadId?: string;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onLaunchSwarm: (paneId: string, opts: QuickLaunchOptions) => Promise<void>;
    onSelectWorkspace?: (id: string) => void;
  }

  let {
    paneId,
    client,
    threads,
    workspaces,
    activeWorkspaceId,
    agents,
    defaultHarness = '',
    acpPrefs,
    modelRepo = null,
    rootThreadId = '',
    onOpenThreadInPane,
    onLaunchSwarm,
    onSelectWorkspace,
  }: Props = $props();

  let selectedHarness = $state('agy');
  let selectedAccountId = $state('');
  let selectedModel = $state('');
  let selectedEffort = $state<EffortLevel>('');
  let ultracodeEnabled = $state(false);
  let launchMode = $state<'workspace' | 'scratch'>('workspace');
  let selectedWorkspaceId = $state('');
  let goalText = $state('');
  let launching = $state(false);
  let launchError = $state<string | null>(null);
  let stoppingIds = $state<Record<string, boolean>>({});
  let expandedFeedIds = $state<Record<string, boolean>>({});
  let showOnlyRoot = $state(false);
  let lastRootProp = $state('');

  // Sync root filter hint when user explicitly opens Swarm from a specific thread.
  $effect(() => {
    if (rootThreadId !== lastRootProp) {
      lastRootProp = rootThreadId;
      showOnlyRoot = false;
    }
  });

  // Sync selected workspace from activeWorkspaceId.
  $effect(() => {
    if (activeWorkspaceId && workspaces.some((w) => w.id === activeWorkspaceId)) {
      selectedWorkspaceId = activeWorkspaceId;
    } else if (!workspaces.some((w) => w.id === selectedWorkspaceId)) {
      selectedWorkspaceId = workspaces[0]?.id ?? '';
    }
  });

  // Sync default harness.
  $effect(() => {
    if (defaultHarness && agents.some((a) => a.id === defaultHarness)) {
      selectedHarness = defaultHarness;
    } else if (agents.length > 0 && !agents.some((a) => a.id === selectedHarness)) {
      selectedHarness = agents[0].id;
    }
  });

  let providerEntries = $derived(providerAccountOptions(agents, modelRepo));

  $effect(() => {
    const entries = providerEntries;
    if (entries.length === 0) return;
    const exact = entries.find(
      (e) => e.harnessId === selectedHarness && e.accountId === selectedAccountId,
    );
    if (exact) return;
    const sameHarness = entries.find((e) => e.harnessId === selectedHarness);
    if (sameHarness) {
      selectedAccountId = sameHarness.accountId;
    }
  });

  let modelOptions = $derived.by(() => {
    const base = [...modelsForAccount(selectedHarness, selectedAccountId, modelRepo)];
    const configured = acpPrefs?.[selectedHarness]?.defaultModel?.trim();
    if (configured && !base.some((m) => m.value === configured)) {
      base.unshift({ value: configured, label: configured });
    }
    return base;
  });

  let effortOptions = $derived(
    effortsForAccountModel(selectedHarness, selectedAccountId, selectedModel, modelRepo),
  );

  let modelSelectOptions = $derived<ApexSelectOption[]>(
    modelOptions.length > 0
      ? modelOptions.map((m) => ({ value: m.value, label: m.label }))
      : [{ value: '', label: 'Default model', disabled: true }],
  );

  let effortSelectOptions = $derived<ApexSelectOption[]>(
    effortOptions.map((ef) => ({ value: ef.value, label: ef.label })),
  );

  let workspaceSelectOptions = $derived<ApexSelectOption[]>(
    workspaces.map((ws) => ({ value: ws.id, label: ws.name })),
  );

  let lastAppliedHarness = $state('');
  let lastAppliedPrefSig = $state('');

  $effect(() => {
    const defModel = defaultModelForAccount(selectedHarness, selectedAccountId, acpPrefs, modelRepo);
    const defEffort = defaultEffortForHarness(selectedHarness, acpPrefs, defModel, modelRepo);
    const defUltra = selectedHarness === 'claude' && Boolean(acpPrefs?.claude?.ultracode);
    const sig = `${selectedHarness}:${selectedAccountId}:${defModel}:${defEffort}:${defUltra}`;
    if (selectedHarness !== lastAppliedHarness || sig !== lastAppliedPrefSig) {
      lastAppliedHarness = selectedHarness;
      lastAppliedPrefSig = sig;
      selectedModel = defModel;
      selectedEffort = defEffort;
      ultracodeEnabled = defUltra;
      return;
    }
    if (modelOptions.length > 0 && !modelOptions.some((m) => m.value === selectedModel)) {
      selectedModel = defModel;
    }
    if (!effortOptions.some((e) => e.value === selectedEffort)) {
      selectedEffort = defEffort;
    }
  });

  let threadList = $derived(
    threads.order
      .map((id) => threads.byId[id])
      .filter((r): r is ThreadRecord => Boolean(r)),
  );

  let activity = $derived(extractSwarmActivity(threadList));

  let visibleCoordinators = $derived(
    showOnlyRoot && rootThreadId
      ? activity.coordinators.filter(
          (g) =>
            g.thread.info.threadId === rootThreadId ||
            g.children.some((c) => c.info.threadId === rootThreadId),
        )
      : activity.coordinators,
  );

  let visibleFeed = $derived(
    showOnlyRoot && rootThreadId
      ? activity.feed.filter(
          (item) =>
            item.threadId === rootThreadId ||
            item.fromThreadId === rootThreadId ||
            item.toThreadId === rootThreadId,
        )
      : activity.feed,
  );

  let focusedRootRecord = $derived(rootThreadId ? (threads.byId[rootThreadId] ?? null) : null);

  function isStoppable(rec: ThreadRecord): boolean {
    const s = rec.session.runState;
    return s === 'running' || s === 'starting' || s === 'waiting-permission';
  }

  function formatShortTime(ts?: string): string {
    if (!ts) return '';
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return '';
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }

  function toggleFeedItem(id: string): void {
    expandedFeedIds = { ...expandedFeedIds, [id]: !expandedFeedIds[id] };
  }

  async function handleStopChild(threadId: string): Promise<void> {
    if (stoppingIds[threadId]) return;
    stoppingIds = { ...stoppingIds, [threadId]: true };
    launchError = null;
    try {
      await client.stopThread(threadId);
    } catch (err) {
      launchError = formatError(err);
    } finally {
      const next = { ...stoppingIds };
      delete next[threadId];
      stoppingIds = next;
    }
  }

  async function handleLaunch(event?: Event): Promise<void> {
    event?.preventDefault();
    const isScratch = launchMode === 'scratch';
    if (launching || (!isScratch && !selectedWorkspaceId)) return;
    launching = true;
    launchError = null;
    try {
      const { model, effort } = splitModelAndEffort(selectedModel, selectedEffort);
      const initialPrompt = buildSwarmPrompt(selectedHarness, goalText);
      await onLaunchSwarm(paneId, {
        harness: selectedHarness,
        accountId: selectedAccountId || undefined,
        workspaceId: isScratch ? '' : selectedWorkspaceId,
        scratch: isScratch,
        model: model || undefined,
        effort: effort || undefined,
        ultracode: selectedHarness === 'claude' && ultracodeEnabled ? true : undefined,
        initialPrompt,
      });
      goalText = '';
    } catch (err) {
      launchError = formatError(err);
    } finally {
      launching = false;
    }
  }
</script>

<div class="swarm-pane" aria-label="Swarm Overview">
  <header class="swarm-header">
    <div class="header-title-row">
      <div class="header-left">
        <span class="swarm-tag">[SWARM]</span>
        <span class="header-title">Multi-Agent Coordinator</span>
        {#if activity.activeCount > 0}
          <span class="active-badge" aria-label={`${activity.activeCount} active swarm workers`}>
            {activity.activeCount} active
          </span>
        {/if}
      </div>
      {#if focusedRootRecord}
        <button
          type="button"
          class="filter-pill"
          class:selected={showOnlyRoot}
          onclick={() => (showOnlyRoot = !showOnlyRoot)}
          title="Filter view to the thread Swarm was opened from"
        >
          {showOnlyRoot
            ? `Showing: ${focusedRootRecord.info.title} · Show all`
            : `Filter: ${focusedRootRecord.info.title}`}
        </button>
      {/if}
    </div>

    <form class="launcher-bar" onsubmit={handleLaunch}>
      <div class="launcher-controls">
        <div class="icon-group" role="radiogroup" aria-label="Swarm harness and account">
          {#each providerEntries as entry (entry.key)}
            {@const isSel = selectedHarness === entry.harnessId && selectedAccountId === entry.accountId}
            {@const fullLabel = entry.accountLabel ? `${entry.providerName} · ${entry.accountLabel}` : entry.providerName}
            <button
              type="button"
              role="radio"
              aria-checked={isSel}
              class="harness-btn"
              class:has-label={entry.showLabel}
              class:selected={isSel}
              class:unavail={!entry.available}
              aria-label={fullLabel}
              title={entry.available ? fullLabel : `${fullLabel} (${entry.detail || 'not installed'})`}
              onclick={() => {
                selectedHarness = entry.harnessId;
                selectedAccountId = entry.accountId;
              }}
            >
              {#if entry.harnessId === 'agy'}
                <img src={antigravityIcon} alt="" class="brand-icon" width="14" height="14" draggable="false" />
              {:else if entry.harnessId === 'claude'}
                <img src={claudeIcon} alt="" class="brand-icon" width="14" height="14" draggable="false" />
              {:else}
                <img src={codexIcon} alt="" class="brand-icon" width="14" height="14" draggable="false" />
              {/if}
              {#if entry.showLabel}
                <span class="acc-label">{entry.accountLabel}</span>
              {/if}
            </button>
          {/each}
        </div>

        <ApexSelect
          bind:value={selectedModel}
          ariaLabel="Swarm model"
          compact={true}
          disabled={launching || modelOptions.length === 0}
          placeholder="Default model"
          options={modelSelectOptions}
        />

        <ApexSelect
          bind:value={selectedEffort}
          ariaLabel="Swarm effort"
          compact={true}
          disabled={launching}
          options={effortSelectOptions}
        />

        {#if selectedHarness === 'claude'}
          <button
            type="button"
            class="toggle-btn"
            class:selected={ultracodeEnabled}
            aria-pressed={ultracodeEnabled}
            disabled={launching}
            title="Enable Claude Ultracode mode on launched coordinator"
            onclick={() => (ultracodeEnabled = !ultracodeEnabled)}
          >
            Ultracode
          </button>
        {/if}

        <div class="scope-group">
          <button
            type="button"
            class="toggle-btn"
            class:selected={launchMode === 'workspace'}
            aria-pressed={launchMode === 'workspace'}
            onclick={() => (launchMode = 'workspace')}
          >
            Workspace
          </button>
          <button
            type="button"
            class="toggle-btn"
            class:selected={launchMode === 'scratch'}
            aria-pressed={launchMode === 'scratch'}
            onclick={() => (launchMode = 'scratch')}
          >
            Scratch
          </button>
          {#if launchMode === 'workspace' && workspaces.length > 0}
            <ApexSelect
              bind:value={selectedWorkspaceId}
              ariaLabel="Swarm workspace"
              compact={true}
              disabled={launching}
              options={workspaceSelectOptions}
              onChange={(id) => {
                if (id) onSelectWorkspace?.(id);
              }}
            />
          {/if}
        </div>
      </div>

      <div class="goal-row">
        <span class="prompt-glyph" aria-hidden="true">&gt;</span>
        <input
          type="text"
          class="goal-input"
          bind:value={goalText}
          disabled={launching}
          placeholder={selectedHarness === 'agy'
            ? 'Swarm goal (dispatches native /swarm <goal>)'
            : 'Swarm goal (launches coordinator with parallel worker tools)'}
          aria-label="Swarm goal"
        />
        <button
          type="submit"
          class="launch-btn"
          disabled={launching || (launchMode === 'workspace' && !selectedWorkspaceId)}
        >
          {launching ? 'Launching…' : 'Launch Swarm'}
        </button>
      </div>

      {#if launchError}
        <div class="err-line" role="alert">[err] {launchError}</div>
      {/if}
    </form>
  </header>

  <div class="swarm-body">
    <section class="swarm-section" aria-label="Active and recent swarms">
      <div class="section-head">
        <span class="section-title">Active &amp; Recent Swarms</span>
        <span class="section-count">{visibleCoordinators.length}</span>
      </div>

      {#if visibleCoordinators.length === 0}
        <div class="empty-state">
          No swarm activity yet. Launch a swarm above or run <code>/swarm &lt;goal&gt;</code> from any Launcher or chat.
        </div>
      {:else}
        <div class="coord-list">
          {#each visibleCoordinators as group (group.thread.info.threadId)}
            {@const coord = group.thread}
            {@const coordHarness = coord.session.harness || coord.info.harness || 'agy'}
            {@const isHighlighted = Boolean(rootThreadId && coord.info.threadId === rootThreadId)}
            <article class="coord-card" class:highlighted={isHighlighted}>
              <div class="coord-row">
                <button
                  type="button"
                  class="coord-open"
                  onclick={() => onOpenThreadInPane(paneId, coord.info.threadId)}
                >
                  <span class="dot state-{coord.session.runState}" aria-hidden="true"></span>
                  <span class="badge">{harnessBadge(coordHarness, agents)}</span>
                  <span class="coord-title truncate">{coord.info.title}</span>
                  {#if coord.session.model || coord.info.model}
                    <span class="meta truncate">
                      {coord.session.model || coord.info.model}{#if coord.session.effort}{' '}({coord.session.effort}){/if}
                    </span>
                  {/if}
                  {#if coord.session.ultracode && coordHarness === 'claude'}
                    <span class="pill ultra">ultracode</span>
                  {/if}
                  {#if group.activeCount > 0}
                    <span class="pill active">{group.activeCount} active</span>
                  {/if}
                  {#if group.a2aCount > 0}
                    <span class="pill muted">{group.a2aCount} msg</span>
                  {/if}
                </button>
                <span class="state-text state-text-{coord.session.runState}">
                  {coord.session.runState}
                </span>
              </div>

              {#if group.children.length > 0 || group.subagents.length > 0}
                <div class="tree-children">
                  {#each group.children as child, idx (child.info.threadId)}
                    {@const isLast = idx === group.children.length - 1 && group.subagents.length === 0}
                    <div class="tree-row">
                      <span class="tree-branch" aria-hidden="true">{isLast ? '└─' : '├─'}</span>
                      <button
                        type="button"
                        class="child-open"
                        onclick={() => onOpenThreadInPane(paneId, child.info.threadId)}
                      >
                        <span class="dot state-{child.session.runState}" aria-hidden="true"></span>
                        <span class="badge small">{harnessBadge(child.session.harness || child.info.harness, agents)}</span>
                        <span class="child-title truncate">{child.info.title}</span>
                        {#if child.info.workerId}
                          <span class="meta">w{child.info.workerId}</span>
                        {/if}
                      </button>
                      <span class="state-text state-text-{child.session.runState}">
                        {child.session.runState}
                      </span>
                      {#if isStoppable(child)}
                        <button
                          type="button"
                          class="row-btn danger"
                          disabled={Boolean(stoppingIds[child.info.threadId])}
                          title="Stop worker thread"
                          onclick={() => void handleStopChild(child.info.threadId)}
                        >
                          {stoppingIds[child.info.threadId] ? '…' : 'Stop'}
                        </button>
                      {/if}
                    </div>
                  {/each}

                  {#each group.subagents as sa, idx (sa.id)}
                    {@const isLast = idx === group.subagents.length - 1}
                    <div class="tree-row subagent-row">
                      <span class="tree-branch" aria-hidden="true">{isLast ? '└─' : '├─'}</span>
                      <button
                        type="button"
                        class="child-open"
                        onclick={() => onOpenThreadInPane(paneId, coord.info.threadId)}
                        title={sa.summary || sa.title}
                      >
                        <span class="status-pill status-{sa.status}">{toolStatusLabel(sa.status)}</span>
                        <span class="child-title truncate">{sa.title}</span>
                        {#if sa.summary && sa.summary !== sa.title}
                          <span class="meta truncate">{sa.summary}</span>
                        {/if}
                      </button>
                    </div>
                  {/each}
                </div>
              {/if}
            </article>
          {/each}
        </div>
      {/if}
    </section>

    <section class="swarm-section feed-section" aria-label="Live swarm message board">
      <div class="section-head">
        <span class="section-title">Live Swarm Message Board (A2A)</span>
        <span class="section-count">{visibleFeed.length}</span>
      </div>

      {#if visibleFeed.length === 0}
        <div class="empty-state">
          No A2A messages recorded yet. Messages exchanged between swarm agents will appear here live.
        </div>
      {:else}
        <div class="feed-list">
          {#each visibleFeed as item (item.id)}
            {@const expanded = Boolean(expandedFeedIds[item.id])}
            <article class="feed-item">
              <div class="feed-row">
                <button
                  type="button"
                  class="feed-toggle"
                  aria-expanded={expanded}
                  onclick={() => toggleFeedItem(item.id)}
                >
                  <span class="feed-chevron" aria-hidden="true">{expanded ? '▾' : '▸'}</span>
                  <span class="feed-route">
                    {item.from}{#if item.to}{' → '}{item.to}{/if}
                  </span>
                  <span class="feed-summary truncate">{item.summary}</span>
                </button>
                <div class="feed-meta">
                  {#if item.timestamp}
                    <span class="meta">{formatShortTime(item.timestamp)}</span>
                  {/if}
                  <button
                    type="button"
                    class="row-btn"
                    title={`Open thread ${item.threadTitle}`}
                    onclick={() => onOpenThreadInPane(paneId, item.threadId)}
                  >
                    Open
                  </button>
                </div>
              </div>
              {#if expanded && item.body}
                <pre class="feed-body">{item.body}</pre>
              {/if}
            </article>
          {/each}
        </div>
      {/if}
    </section>
  </div>
</div>

<style>
  .swarm-pane {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
    color: var(--fg);
  }

  .swarm-header {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 14px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .header-title-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .header-left {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .swarm-tag {
    color: var(--accent);
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 0.05em;
  }

  .header-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
  }

  .active-badge {
    font-size: 10px;
    padding: 1px 6px;
    border: 1px solid var(--ok);
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 12%, transparent);
  }

  .filter-pill {
    font-size: 11px;
    padding: 2px 8px;
    background: var(--bg);
    color: var(--fg-muted);
    border: 1px solid var(--border);
    cursor: pointer;
  }

  .filter-pill.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .launcher-bar {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 8px 10px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .launcher-controls {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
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

  .harness-btn {
    width: 26px;
    height: 24px;
    padding: 0;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    cursor: pointer;
  }

  .harness-btn.has-label {
    width: auto;
    padding: 0 6px;
    gap: 4px;
  }

  .harness-btn.selected {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
  }

  .harness-btn.unavail {
    opacity: 0.5;
  }

  .acc-label {
    font-size: 11px;
    max-width: 72px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .brand-icon {
    display: block;
    object-fit: contain;
  }

  .toggle-btn {
    padding: 2px 8px;
    font-size: 11px;
    background: var(--bg-elevated);
    color: var(--fg-muted);
    border: 1px solid var(--border);
    cursor: pointer;
  }

  .toggle-btn.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }

  .goal-row {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .prompt-glyph {
    color: var(--accent);
    font-weight: 700;
    flex-shrink: 0;
  }

  .goal-input {
    flex: 1;
    min-width: 0;
    padding: 4px 8px;
    font: inherit;
    font-size: 12px;
    color: var(--fg);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    outline: none;
  }

  .goal-input:focus {
    border-color: var(--accent);
  }

  .launch-btn {
    padding: 4px 12px;
    font-size: 12px;
    font-weight: 600;
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    border: 1px solid var(--accent);
    cursor: pointer;
    flex-shrink: 0;
  }

  .launch-btn:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
  }

  .launch-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .err-line {
    font-size: 11px;
    color: var(--err);
  }

  .swarm-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 12px 14px;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .swarm-section {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    border-bottom: 1px solid var(--border);
    padding-bottom: 4px;
  }

  .section-title {
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 0.05em;
    text-transform: uppercase;
    color: var(--fg-muted);
  }

  .section-count {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .empty-state {
    padding: 12px;
    border: 1px dashed var(--border);
    color: var(--fg-muted);
    font-size: 12px;
  }

  .empty-state code {
    color: var(--accent);
    font-family: inherit;
  }

  .coord-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .coord-card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    padding: 6px 8px;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .coord-card.highlighted {
    border-color: var(--accent);
  }

  .coord-row,
  .tree-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .coord-open,
  .child-open {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 2px 4px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg);
    text-align: left;
    cursor: pointer;
    font-size: 12px;
  }

  .coord-open:hover,
  .child-open:hover {
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .coord-title {
    font-weight: 600;
    color: var(--fg);
  }

  .child-title {
    color: var(--fg);
  }

  .tree-children {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding-left: 10px;
  }

  .tree-branch {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .badge {
    font-size: 10px;
    padding: 0 4px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--accent);
    flex-shrink: 0;
  }

  .badge.small {
    font-size: 9px;
  }

  .pill {
    font-size: 10px;
    padding: 0 5px;
    border: 1px solid var(--border);
    flex-shrink: 0;
  }

  .pill.ultra {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .pill.active {
    color: var(--ok);
    border-color: var(--ok);
    background: color-mix(in srgb, var(--ok) 10%, transparent);
  }

  .pill.muted {
    color: var(--fg-muted);
  }

  .status-pill {
    font-size: 10px;
    padding: 0 5px;
    border: 1px solid var(--border);
    flex-shrink: 0;
  }

  .status-pill.status-in_progress {
    color: var(--accent);
    border-color: var(--accent);
  }

  .status-pill.status-pending {
    color: var(--warn);
    border-color: var(--warn);
  }

  .status-pill.status-completed {
    color: var(--ok);
    border-color: var(--ok);
  }

  .status-pill.status-failed {
    color: var(--err);
    border-color: var(--err);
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

  .state-text {
    font-size: 11px;
    flex-shrink: 0;
    color: var(--fg-dim);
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

  .row-btn {
    padding: 1px 6px;
    font-size: 11px;
    background: var(--bg);
    color: var(--fg-muted);
    border: 1px solid var(--border);
    cursor: pointer;
    flex-shrink: 0;
  }

  .row-btn:hover:not(:disabled) {
    color: var(--fg);
    border-color: var(--accent);
  }

  .row-btn.danger:hover:not(:disabled) {
    color: var(--err);
    border-color: var(--err);
  }

  .feed-list {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .feed-item {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .feed-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    min-width: 0;
  }

  .feed-toggle {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    background: transparent;
    border: none;
    color: var(--fg);
    text-align: left;
    cursor: pointer;
    font-size: 12px;
    padding: 0;
  }

  .feed-chevron {
    color: var(--fg-dim);
    width: 10px;
    flex-shrink: 0;
  }

  .feed-route {
    color: var(--accent);
    font-weight: 600;
    flex-shrink: 0;
  }

  .feed-summary {
    color: var(--fg);
    min-width: 0;
  }

  .feed-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .feed-body {
    margin: 0;
    padding: 6px 10px 8px 24px;
    border-top: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    font-family: inherit;
    font-size: 11px;
    white-space: pre-wrap;
    word-break: break-word;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
