<script lang="ts">
  import { harnessBadge } from './backend';
  import type { ThreadsState } from './threads';
  import type { AgentInfo, Workspace } from './types';

  interface Props {
    paneId: string;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    threads: ThreadsState;
    agents: AgentInfo[];
    defaultHarness?: string;
    onSelectWorkspace: (id: string) => void;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onQuickLaunchInPane: (
      paneId: string,
      harness: string,
      workspaceId: string,
      title?: string,
    ) => Promise<void>;
  }

  let {
    paneId,
    workspaces,
    activeWorkspaceId,
    threads,
    agents,
    defaultHarness = '',
    onSelectWorkspace,
    onOpenThreadInPane,
    onQuickLaunchInPane,
  }: Props = $props();

  let selectedWorkspaceId = $state('');
  let selectedHarness = $state('agy');
  let customTitle = $state('');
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

  let workspaceNameById = $derived.by(() => {
    const map: Record<string, string> = {};
    for (const w of workspaces) map[w.id] = w.name;
    return map;
  });

  let orderedThreads = $derived(
    threads.order.map((id) => threads.byId[id]).filter((r): r is NonNullable<typeof r> => Boolean(r)),
  );

  async function handleLaunch(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (launching || !selectedWorkspaceId) return;
    launching = true;
    launchError = null;
    try {
      await onQuickLaunchInPane(
        paneId,
        selectedHarness,
        selectedWorkspaceId,
        customTitle.trim() || undefined,
      );
      customTitle = '';
    } catch (err) {
      launchError = err instanceof Error ? err.message : String(err);
    } finally {
      launching = false;
    }
  }
</script>

<div class="launcher">
  <div class="launcher-inner">
    <div class="launcher-head">
      <span class="launcher-title">NEW TAB</span>
      <span class="launcher-hint">⌘T new tab · ⌘⇧T new window · ⌘D split · ⌘K settings</span>
    </div>

    <div class="launcher-grid">
      <!-- Launch a new thread -->
      <section class="card launch-card">
        <div class="card-title">LAUNCH NEW THREAD</div>
        <form class="launch-form" onsubmit={handleLaunch}>
          <label class="field">
            <span class="label">workspace</span>
            <select
              bind:value={selectedWorkspaceId}
              disabled={launching || workspaces.length === 0}
            >
              {#each workspaces as ws (ws.id)}
                <option value={ws.id}>{ws.name}</option>
              {/each}
            </select>
          </label>

          <div class="field">
            <span class="label">agent harness</span>
            <div class="harness-row" role="radiogroup" aria-label="Agent harness">
              {#each agents as agent (agent.id)}
                <button
                  type="button"
                  class="harness-pill"
                  class:selected={selectedHarness === agent.id}
                  class:unavail={!agent.available}
                  onclick={() => (selectedHarness = agent.id)}
                  title={agent.available ? agent.name : `${agent.name} (${agent.detail || 'unavailable'})`}
                >
                  <span class="dot" class:ok={agent.available} aria-hidden="true"></span>
                  <span>{agent.badge || agent.id.toUpperCase()}</span>
                  <span class="agent-name">{agent.name}</span>
                </button>
              {/each}
            </div>
          </div>

          <label class="field">
            <span class="label">title (optional — Claude self-names; use /rename anytime)</span>
            <input
              type="text"
              bind:value={customTitle}
              placeholder="leave blank for default"
              disabled={launching}
            />
          </label>

          {#if launchError}
            <div class="err">[err] {launchError}</div>
          {/if}

          <button
            type="submit"
            class="launch-btn"
            disabled={launching || !selectedWorkspaceId}
          >
            {launching ? 'starting…' : 'Launch Thread'}
          </button>
        </form>
      </section>

      <!-- Active Workspaces -->
      <section class="card">
        <div class="card-title">WORKSPACES ({workspaces.length})</div>
        {#if workspaces.length === 0}
          <div class="muted">No workspaces registered</div>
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
                    selectedWorkspaceId = ws.id;
                    onSelectWorkspace(ws.id);
                  }}
                >
                  <span class="glyph">{active ? '●' : '○'}</span>
                  <span class="truncate item-name">{ws.name}</span>
                  <span class="meta truncate">{ws.roots[0] ?? ''}</span>
                </button>
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <!-- Active Threads -->
      <section class="card threads-card">
        <div class="card-title">OPEN EXISTING THREAD ({orderedThreads.length})</div>
        {#if orderedThreads.length === 0}
          <div class="muted">No active threads yet — launch one to get started</div>
        {:else}
          <ul class="item-list">
            {#each orderedThreads as rec (rec.info.threadId)}
              {@const state = rec.session.runState}
              <li>
                <button
                  type="button"
                  class="list-btn"
                  onclick={() => onOpenThreadInPane(paneId, rec.info.threadId)}
                >
                  <span class="dot state-{state}" aria-hidden="true"></span>
                  <span class="badge">{harnessBadge(rec.info.harness, agents)}</span>
                  <span class="truncate item-name">{rec.info.title}</span>
                  <span class="meta">{workspaceNameById[rec.info.workspaceId] ?? ''}</span>
                </button>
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
    padding: 20px 18px;
  }

  .launcher-inner {
    width: 100%;
    max-width: 780px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .launcher-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 12px;
    border-bottom: 1px solid var(--border);
    padding-bottom: 6px;
  }

  .launcher-title {
    color: var(--fg);
    font-weight: 600;
    letter-spacing: 0.08em;
    font-size: 12px;
  }

  .launcher-hint {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .launcher-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
    gap: 12px;
  }

  .launch-card,
  .threads-card {
    grid-column: 1 / -1;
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

  .launch-form {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .label {
    color: var(--fg-dim);
    font-size: 11px;
  }

  select,
  input {
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg);
    padding: 5px 8px;
    font: inherit;
  }

  .harness-row {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .harness-pill {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 4px 9px;
    font-size: 12px;
  }

  .harness-pill.selected {
    border-color: var(--accent);
    color: var(--accent);
    background: rgba(88, 166, 255, 0.1);
  }

  .harness-pill.unavail {
    opacity: 0.55;
  }

  .agent-name {
    color: var(--fg-muted);
    font-size: 11px;
  }

  .launch-btn {
    align-self: flex-start;
    border-color: var(--accent);
    color: var(--accent);
    background: rgba(88, 166, 255, 0.1);
    padding: 5px 14px;
    font-weight: 600;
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

  .badge {
    font-size: 10px;
    color: var(--accent);
    border: 1px solid var(--border);
    padding: 0 4px;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    max-width: 240px;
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

  .dot.ok,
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
