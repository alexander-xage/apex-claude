<script lang="ts">
  import ApexSelect from './ApexSelect.svelte';
  import { untrack } from 'svelte';
  import { resolveSelectedRepoPath } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import LedgerDrawer from './LedgerDrawer.svelte';
  import { formatEnvBadge, type ProjectModalTab } from './onboarding';
  import SkillsDrawer from './SkillsDrawer.svelte';
  import type { ApexChangedEvent, ApexRepoOverview, Workspace } from './types';
  import WorkersDrawer from './WorkersDrawer.svelte';

  type DrawerTab = 'ledger' | 'workers' | 'skills';

  const DRAWER_TABS: readonly DrawerTab[] = ['ledger', 'workers', 'skills'];

  interface Props {
    client: BackendClient;
    activeWorkspace: Workspace | null;
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    focusRefreshTick: number;
    onOpenLedger: (
      repoRoot: string,
      agent: string,
      itemId: number,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onOpenWorkerDiff: (
      repoRoot: string,
      workerId: string,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onManageProject?: (ws: Workspace, tab?: ProjectModalTab) => void;
  }

  let {
    client,
    activeWorkspace,
    apexRevision,
    lastApexEvent,
    focusRefreshTick,
    onOpenLedger,
    onOpenWorkerDiff,
    onManageProject,
  }: Props = $props();

  let selectedRepoPath = $state('');
  let overview = $state<ApexRepoOverview | null>(null);
  let loading = $state(false);
  let error = $state<string | null>(null);
  let prefillSkill = $state('');
  let activeDrawer = $state<DrawerTab>('ledger');
  let activeWorkerCount = $state<number | null>(null);
  let skillCount = $state<number | null>(null);
  let tablistEl = $state<HTMLDivElement | null>(null);

  let overviewSeq = 0;

  // Keep selectedRepoPath synced with the active workspace's repos/roots.
  $effect(() => {
    const next = resolveSelectedRepoPath(activeWorkspace, selectedRepoPath);
    if (next !== selectedRepoPath) {
      selectedRepoPath = next;
    }
  });

  let canonicalRoot = $derived(overview?.root || selectedRepoPath);

  let totalActiveLedgerCount = $derived(
    overview
      ? overview.agents.reduce((sum, a) => sum + a.counts.inProgress + a.counts.open, 0)
      : 0,
  );

  async function loadOverview(targetPath: string): Promise<void> {
    if (!targetPath) {
      overview = null;
      error = null;
      return;
    }
    const seq = ++overviewSeq;
    loading = overview === null;
    error = null;
    try {
      const res = await client.getRepoOverview(targetPath);
      if (seq !== overviewSeq) return;
      overview = res;
    } catch (err) {
      if (seq !== overviewSeq) return;
      overview = null;
      error = parseApexError(err).message;
    } finally {
      if (seq === overviewSeq) {
        loading = false;
      }
    }
  }

  // Load overview on repo path change.
  $effect(() => {
    const target = selectedRepoPath;
    untrack(() => {
      overview = null;
      activeWorkerCount = null;
      skillCount = null;
      void loadOverview(target);
    });
  });

  let watchedRoot = $derived(
    overview?.root && (overview.isGit || overview.hasApex) ? overview.root : '',
  );

  // Watch/Unwatch canonical root so terminal-side apex edits trigger live updates.
  $effect(() => {
    const root = watchedRoot;
    if (!root) return;

    void client.watchRepo(root).catch(() => {});
    return () => {
      void client.unwatchRepo(root).catch(() => {});
    };
  });

  let lastHandledApexRev = 0;

  // Refresh overview (agent counts, gitPolicy, tiers) on apex:changed for this root.
  $effect(() => {
    const rev = apexRevision;
    const ev = lastApexEvent;
    const root = untrack(() => overview?.root ?? '');
    if (rev > 0 && rev !== lastHandledApexRev && ev && root && ev.repoPath === root) {
      lastHandledApexRev = rev;
      untrack(() => {
        void loadOverview(root);
      });
    }
  });

  function handleSwitcherKeydown(event: KeyboardEvent, currentIdx: number): void {
    let nextIdx = currentIdx;
    switch (event.key) {
      case 'ArrowLeft':
        nextIdx = currentIdx > 0 ? currentIdx - 1 : DRAWER_TABS.length - 1;
        break;
      case 'ArrowRight':
        nextIdx = currentIdx < DRAWER_TABS.length - 1 ? currentIdx + 1 : 0;
        break;
      case 'Home':
        nextIdx = 0;
        break;
      case 'End':
        nextIdx = DRAWER_TABS.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    activeDrawer = DRAWER_TABS[nextIdx];
    const target = tablistEl?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[nextIdx];
    target?.focus();
  }
</script>

<section class="apex-section" data-slot="apex-drawers" aria-label="Apex repository state">
  {#if !activeWorkspace}
    <div class="empty-card">
      <span>Select a workspace to inspect Apex state.</span>
    </div>
  {:else}
    {#if activeWorkspace.repos.length > 1}
      <div class="repo-card" data-slot="repo-selector">
        <div class="repo-selector-row">
          <div class="repo-select-wrap">
            <ApexSelect
              bind:value={selectedRepoPath}
              ariaLabel="Active repository"
              compact={true}
              fullWidth={true}
              options={activeWorkspace.repos.map((repo) => ({
                value: repo.path,
                label: `${repo.name}${repo.branch ? ` (${repo.branch})` : ''}`,
              }))}
            />
          </div>
          {#if onManageProject}
            <button
              type="button"
              class="cfg-btn"
              title="Project Config, Offload & Relocation"
              aria-label="Project Config, Offload and Relocation"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <circle cx="8" cy="8" r="2.25" stroke="currentColor" stroke-width="1.5" />
                <path
                  d="M8 1.75v1.5m0 9.5v1.5M3.58 3.58l1.06 1.06m6.72 6.72 1.06 1.06M1.75 8h1.5m9.5 0h1.5M3.58 12.42l1.06-1.06m6.72-6.72 1.06-1.06"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                />
              </svg>
              <span>Config</span>
            </button>
          {/if}
        </div>
        {#if overview && (overview.offloaded || formatEnvBadge(overview.envTarget) || overview.configPath || overview.layout)}
          {@const envBadge = formatEnvBadge(overview.envTarget)}
          <div class="banner-tags">
            {#if overview.offloaded}
              <span class="meta-pill warn-pill" title={`Offloaded state: ${overview.statePath}`}>offload</span>
            {/if}
            {#if envBadge}
              <span class="meta-pill accent-pill" title={`Environment target: ${envBadge}`}>{envBadge}</span>
            {/if}
            {#if overview.configPath && !overview.offloaded}
              <span class="meta-pill" title={`Static config: ${overview.configPath}`}>cfg</span>
            {/if}
            {#if overview.layout}
              <span class="meta-pill accent-pill">{overview.layout}</span>
            {/if}
          </div>
        {/if}
      </div>
    {:else if overview && overview.isGit}
      {@const envBadge = formatEnvBadge(overview.envTarget)}
      <div
        class="repo-card"
        data-slot="repo-banner"
        title={overview.configPath ? `${overview.root}\nConfig: ${overview.configPath}` : overview.root}
      >
        <div class="repo-top-row">
          <div class="repo-identity">
            <span class="repo-name truncate">{overview.name}</span>
            {#if overview.branch}
              <span class="branch-pill truncate" title={overview.branch}>{overview.branch}</span>
            {/if}
          </div>
          {#if onManageProject}
            <button
              type="button"
              class="cfg-btn"
              title="Project Config, Offload & Relocation"
              aria-label="Project Config, Offload and Relocation"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <circle cx="8" cy="8" r="2.25" stroke="currentColor" stroke-width="1.5" />
                <path
                  d="M8 1.75v1.5m0 9.5v1.5M3.58 3.58l1.06 1.06m6.72 6.72 1.06 1.06M1.75 8h1.5m9.5 0h1.5M3.58 12.42l1.06-1.06m6.72-6.72 1.06-1.06"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                />
              </svg>
              <span>Config</span>
            </button>
          {/if}
        </div>
        {#if overview.offloaded || envBadge || (overview.configPath && !overview.offloaded) || overview.layout}
          <div class="banner-tags">
            {#if overview.offloaded}
              <span class="meta-pill warn-pill" title={`Offloaded state: ${overview.statePath}`}>offload</span>
            {/if}
            {#if envBadge}
              <span class="meta-pill accent-pill" title={`Environment target: ${envBadge}`}>{envBadge}</span>
            {/if}
            {#if overview.configPath && !overview.offloaded}
              <span class="meta-pill" title={`Static config: ${overview.configPath}`}>cfg</span>
            {/if}
            {#if overview.layout}
              <span class="meta-pill accent-pill">{overview.layout}</span>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    {#if overview?.configError}
      <div class="alert-box warn-box" role="alert">
        <div class="alert-head">
          <span class="alert-badge warn-badge">Config</span>
          <span class="alert-text">{overview.configError}</span>
        </div>
        {#if onManageProject}
          <button
            type="button"
            class="cfg-btn"
            onclick={() => onManageProject(activeWorkspace, 'config')}
          >
            Inspect &amp; Fix…
          </button>
        {/if}
      </div>
    {/if}

    {#if error}
      <div class="alert-box err-box" role="alert">
        <span class="alert-badge err-badge">Error</span>
        <span class="alert-text">{error}</span>
      </div>
    {:else if loading && !overview}
      <div class="empty-card">
        <span>Inspecting repository…</span>
      </div>
    {:else if overview && !overview.isGit}
      <div class="notice-card">
        <p class="notice-copy">
          Plain directory workspace (not a git repo). Ledger &amp; worktree views activate when a git/Apex repository is selected.
        </p>
        {#if onManageProject}
          <div class="notice-actions">
            <button
              type="button"
              class="cfg-btn"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              Project Config &amp; Relocate…
            </button>
          </div>
        {/if}
      </div>
    {:else if overview && !overview.hasApex}
      <div class="notice-card">
        <p class="notice-copy">
          Git repository without Apex state (<code>.apex/</code> not found).
        </p>
        {#if onManageProject}
          <div class="notice-actions">
            <button
              type="button"
              class="primary-btn"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              Setup Apex &amp; Config…
            </button>
          </div>
        {/if}
      </div>
      <SkillsDrawer
        {client}
        repoRoot={canonicalRoot}
        tiers={overview.tiers}
        workersEnabled={false}
      />
    {:else if overview}
      <div
        bind:this={tablistEl}
        class="drawer-switcher"
        data-slot="drawer-switcher"
        role="tablist"
        aria-label="Apex drawers"
      >
        <button
          type="button"
          id="apex-tab-ledger"
          class="seg-btn"
          class:active={activeDrawer === 'ledger'}
          data-state={activeDrawer === 'ledger' ? 'active' : 'inactive'}
          role="tab"
          aria-selected={activeDrawer === 'ledger'}
          aria-controls="apex-panel-ledger"
          tabindex={activeDrawer === 'ledger' ? 0 : -1}
          onclick={() => (activeDrawer = 'ledger')}
          onkeydown={(e) => handleSwitcherKeydown(e, 0)}
        >
          <span class="seg-label">Ledger</span>
          <span class="seg-count">{totalActiveLedgerCount}</span>
        </button>

        <button
          type="button"
          id="apex-tab-workers"
          class="seg-btn"
          class:active={activeDrawer === 'workers'}
          data-state={activeDrawer === 'workers' ? 'active' : 'inactive'}
          role="tab"
          aria-selected={activeDrawer === 'workers'}
          aria-controls="apex-panel-workers"
          tabindex={activeDrawer === 'workers' ? 0 : -1}
          onclick={() => (activeDrawer = 'workers')}
          onkeydown={(e) => handleSwitcherKeydown(e, 1)}
        >
          <span class="seg-label">Workers</span>
          {#if !overview.workersEnabled}
            <span class="seg-count dim">off</span>
          {:else if activeWorkerCount !== null}
            <span class="seg-count">{activeWorkerCount}</span>
          {/if}
        </button>

        <button
          type="button"
          id="apex-tab-skills"
          class="seg-btn"
          class:active={activeDrawer === 'skills'}
          data-state={activeDrawer === 'skills' ? 'active' : 'inactive'}
          role="tab"
          aria-selected={activeDrawer === 'skills'}
          aria-controls="apex-panel-skills"
          tabindex={activeDrawer === 'skills' ? 0 : -1}
          onclick={() => (activeDrawer = 'skills')}
          onkeydown={(e) => handleSwitcherKeydown(e, 2)}
        >
          <span class="seg-label">Skills</span>
          {#if skillCount !== null && skillCount > 0}
            <span class="seg-count">{skillCount}</span>
          {/if}
        </button>
      </div>

      <div
        id="apex-panel-ledger"
        class="drawer-panel"
        role="tabpanel"
        aria-labelledby="apex-tab-ledger"
        hidden={activeDrawer !== 'ledger'}
      >
        <LedgerDrawer
          {client}
          repoRoot={canonicalRoot}
          agents={overview.agents}
          {apexRevision}
          {lastApexEvent}
          embedded={true}
          {onOpenLedger}
          onMutated={() => void loadOverview(canonicalRoot)}
        />
      </div>

      <div
        id="apex-panel-workers"
        class="drawer-panel"
        role="tabpanel"
        aria-labelledby="apex-tab-workers"
        hidden={activeDrawer !== 'workers'}
      >
        <WorkersDrawer
          {client}
          repoRoot={canonicalRoot}
          workersEnabled={overview.workersEnabled}
          gitPolicy={overview.gitPolicy}
          {apexRevision}
          {lastApexEvent}
          {focusRefreshTick}
          {prefillSkill}
          embedded={true}
          onActiveCountChange={(count) => (activeWorkerCount = count)}
          {onOpenWorkerDiff}
          onMutated={() => void loadOverview(canonicalRoot)}
        />
      </div>

      <div
        id="apex-panel-skills"
        class="drawer-panel"
        role="tabpanel"
        aria-labelledby="apex-tab-skills"
        hidden={activeDrawer !== 'skills'}
      >
        <SkillsDrawer
          {client}
          repoRoot={canonicalRoot}
          tiers={overview.tiers}
          workersEnabled={overview.workersEnabled}
          embedded={true}
          active={activeDrawer === 'skills'}
          onSkillCountChange={(count) => (skillCount = count)}
          onUseSkillInWorker={(skillName) => {
            activeDrawer = 'workers';
            prefillSkill = '';
            queueMicrotask(() => {
              prefillSkill = skillName;
            });
          }}
        />
      </div>
    {/if}
  {/if}
</section>

<style>
  .apex-section {
    display: flex;
    flex-direction: column;
    gap: 8px;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    min-width: 0;
  }

  .repo-card {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 7px 9px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    min-width: 0;
  }

  .repo-selector-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .repo-select-wrap {
    flex: 1 1 auto;
    min-width: 0;
  }

  .repo-top-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    min-width: 0;
  }

  .repo-identity {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    flex: 1 1 auto;
  }

  .repo-name {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
    min-width: 0;
  }

  .branch-pill {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    max-width: 110px;
    flex-shrink: 1;
  }

  .banner-tags {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px;
  }

  .meta-pill {
    display: inline-flex;
    align-items: center;
    font-size: 10px;
    font-weight: 500;
    line-height: 1.4;
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .meta-pill.warn-pill {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .meta-pill.accent-pill {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .cfg-btn {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-size: 11px;
    font-weight: 500;
    padding: 3px 7px;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    border: 1px solid transparent;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .cfg-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .cfg-btn:focus-visible,
  .primary-btn:focus-visible,
  .seg-btn:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .primary-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    font-size: 11.5px;
    font-weight: 600;
    padding: 5px 10px;
    border-radius: var(--radius-sm, 6px);
    background: var(--accent);
    color: var(--accent-fg, #fff);
    border: 1px solid transparent;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .primary-btn:hover:not(:disabled) {
    opacity: 0.92;
    background: var(--accent);
    border-color: transparent;
  }

  /* Segmented Drawer Switcher */
  .drawer-switcher {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 2px;
    padding: 3px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
  }

  .seg-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 4px;
    min-width: 0;
    padding: 4px 6px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 500;
    line-height: 1.25;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .seg-btn:hover:not(.active) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: transparent;
  }

  .seg-btn.active {
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg);
    font-weight: 600;
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-xs, 0 1px 2px rgba(0, 0, 0, 0.16));
  }

  .seg-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .seg-count {
    font-family: var(--font-mono);
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
    line-height: 1.45;
    flex-shrink: 0;
  }

  .seg-btn.active .seg-count {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .seg-count.dim {
    color: var(--fg-dim);
    background: transparent;
    padding: 0;
  }

  .drawer-panel {
    min-width: 0;
  }

  .drawer-panel[hidden] {
    display: none;
  }

  /* Alerts & Notices */
  .alert-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 6px;
    padding: 8px 10px;
    border-radius: var(--radius-md, 8px);
    font-size: 11.5px;
    line-height: 1.4;
    word-break: break-word;
  }

  .warn-box {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--warn) 26%, transparent);
    color: var(--fg);
  }

  .err-box {
    flex-direction: row;
    align-items: center;
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--err) 26%, transparent);
    color: var(--err);
  }

  .alert-head {
    display: flex;
    align-items: baseline;
    gap: 6px;
    flex-wrap: wrap;
  }

  .alert-badge {
    font-size: 10px;
    font-weight: 600;
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .warn-badge {
    background: color-mix(in srgb, var(--warn) 20%, transparent);
    color: var(--warn);
  }

  .err-badge {
    background: color-mix(in srgb, var(--err) 20%, transparent);
    color: var(--err);
  }

  .alert-text {
    min-width: 0;
  }

  .notice-card {
    padding: 10px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 11.5px;
    color: var(--fg-muted);
    line-height: 1.45;
  }

  .notice-copy {
    margin: 0;
  }

  .notice-copy code {
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 1px 4px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    color: var(--fg);
  }

  .notice-actions {
    margin-top: 8px;
    display: flex;
    gap: 6px;
  }

  .empty-card {
    padding: 10px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-dim);
    font-size: 11.5px;
    text-align: center;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (prefers-reduced-motion: reduce) {
    .cfg-btn,
    .primary-btn,
    .seg-btn {
      transition: none;
    }
  }
</style>
