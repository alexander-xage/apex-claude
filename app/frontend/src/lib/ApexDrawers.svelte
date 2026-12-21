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

  let overviewSeq = 0;

  // Keep selectedRepoPath synced with the active workspace's repos/roots.
  $effect(() => {
    const next = resolveSelectedRepoPath(activeWorkspace, selectedRepoPath);
    if (next !== selectedRepoPath) {
      selectedRepoPath = next;
    }
  });

  let canonicalRoot = $derived(overview?.root || selectedRepoPath);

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
</script>

<section class="apex-section" aria-label="Apex repository state">
  {#if !activeWorkspace}
    <div class="muted">select a workspace for Apex state</div>
  {:else}
    {#if activeWorkspace.repos.length > 1}
      <div class="repo-selector">
        <div class="repo-label">
          <span>REPO</span>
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
          {#if onManageProject}
            <button
              type="button"
              class="cfg-btn"
              title="Project Config, Offload & Relocation"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              ⚙ Config
            </button>
          {/if}
        </div>
        {#if overview && (overview.offloaded || formatEnvBadge(overview.envTarget) || overview.configPath)}
          {@const envBadge = formatEnvBadge(overview.envTarget)}
          <div class="banner-tags multi-repo-tags">
            {#if overview.offloaded}
              <span class="meta-tag warn-tag" title={`Offloaded state: ${overview.statePath}`}>offload</span>
            {/if}
            {#if envBadge}
              <span class="meta-tag env-tag" title={`Environment target: ${envBadge}`}>{envBadge}</span>
            {/if}
            {#if overview.configPath && !overview.offloaded}
              <span class="meta-tag" title={`Static config: ${overview.configPath}`}>cfg</span>
            {/if}
            {#if overview.layout}
              <span class="layout-tag">{overview.layout}</span>
            {/if}
          </div>
        {/if}
      </div>
    {:else if overview && overview.isGit}
      {@const envBadge = formatEnvBadge(overview.envTarget)}
      <div class="repo-banner" title={overview.configPath ? `${overview.root}\nConfig: ${overview.configPath}` : overview.root}>
        <span class="truncate">{overview.name}</span>
        {#if overview.branch}
          <span class="branch-tag">({overview.branch})</span>
        {/if}
        <div class="banner-tags">
          {#if overview.offloaded}
            <span class="meta-tag warn-tag" title={`Offloaded state: ${overview.statePath}`}>offload</span>
          {/if}
          {#if envBadge}
            <span class="meta-tag env-tag" title={`Environment target: ${envBadge}`}>{envBadge}</span>
          {/if}
          {#if overview.configPath && !overview.offloaded}
            <span class="meta-tag" title={`Static config: ${overview.configPath}`}>cfg</span>
          {/if}
          {#if overview.layout}
            <span class="layout-tag">{overview.layout}</span>
          {/if}
          {#if onManageProject}
            <button
              type="button"
              class="cfg-btn"
              title="Project Config, Offload & Relocation"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              ⚙ Config
            </button>
          {/if}
        </div>
      </div>
    {/if}

    {#if overview?.configError}
      <div class="config-err-box" role="alert">
        <span>[config] {overview.configError}</span>
        {#if onManageProject}
          <button
            type="button"
            class="cfg-btn"
            onclick={() => onManageProject(activeWorkspace, 'config')}
          >
            Inspect / Fix…
          </button>
        {/if}
      </div>
    {/if}

    {#if error}
      <div class="inline-err" role="alert">
        <span>[apex] {error}</span>
      </div>
    {:else if loading && !overview}
      <div class="muted">inspecting repository…</div>
    {:else if overview && !overview.isGit}
      <div class="plain-notice">
        Plain directory workspace (not a git repo). Ledger &amp; worktree drawers activate when a git/Apex repo is selected.
        {#if onManageProject}
          <div class="notice-actions">
            <button
              type="button"
              class="cfg-btn"
              onclick={() => onManageProject(activeWorkspace, 'config')}
            >
              ⚙ Project Config &amp; Relocate…
            </button>
          </div>
        {/if}
      </div>
    {:else if overview && !overview.hasApex}
      <div class="plain-notice">
        Git repository without Apex state (<code>.apex/</code> not found).
        {#if onManageProject}
          <div class="notice-actions">
            <button
              type="button"
              class="cfg-btn accent-btn"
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
      <LedgerDrawer
        {client}
        repoRoot={canonicalRoot}
        agents={overview.agents}
        {apexRevision}
        {lastApexEvent}
        {onOpenLedger}
        onMutated={() => void loadOverview(canonicalRoot)}
      />

      <WorkersDrawer
        {client}
        repoRoot={canonicalRoot}
        workersEnabled={overview.workersEnabled}
        gitPolicy={overview.gitPolicy}
        {apexRevision}
        {lastApexEvent}
        {focusRefreshTick}
        {prefillSkill}
        {onOpenWorkerDiff}
        onMutated={() => void loadOverview(canonicalRoot)}
      />

      <SkillsDrawer
        {client}
        repoRoot={canonicalRoot}
        tiers={overview.tiers}
        workersEnabled={overview.workersEnabled}
        onUseSkillInWorker={(skillName) => {
          prefillSkill = '';
          queueMicrotask(() => {
            prefillSkill = skillName;
          });
        }}
      />
    {/if}
  {/if}
</section>

<style>
  .apex-section {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .repo-selector {
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .repo-label {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 10px;
    color: var(--fg-muted);
    letter-spacing: 0.06em;
  }

  .repo-banner {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: 11px;
    color: var(--fg-muted);
    padding: 2px 5px;
    background: var(--bg);
    border: 1px solid var(--border);
    min-width: 0;
  }

  .branch-tag {
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .layout-tag {
    font-size: 10px;
    color: var(--accent);
    border: 1px solid color-mix(in srgb, var(--accent) 40%, transparent);
    padding: 0 4px;
    flex-shrink: 0;
  }

  .banner-tags {
    margin-left: auto;
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .multi-repo-tags {
    margin-left: 0;
  }

  .meta-tag {
    font-size: 9.5px;
    padding: 0 4px;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .meta-tag.warn-tag {
    color: var(--warn);
    border-color: color-mix(in srgb, var(--warn) 45%, transparent);
  }

  .meta-tag.env-tag {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
  }

  .cfg-btn {
    font-size: 10px;
    padding: 1px 6px;
    background: var(--bg);
    color: var(--fg-muted);
    border: 1px solid var(--border);
    cursor: pointer;
    flex-shrink: 0;
  }

  .cfg-btn:hover {
    color: var(--accent);
    border-color: var(--accent);
  }

  .cfg-btn.accent-btn {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 55%, transparent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .config-err-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 5px;
    border: 1px solid var(--warn);
    color: var(--warn);
    background: color-mix(in srgb, var(--warn) 8%, transparent);
    padding: 5px 6px;
    font-size: 11px;
    line-height: 1.35;
    word-break: break-word;
  }

  .notice-actions {
    margin-top: 6px;
    display: flex;
    gap: 6px;
  }

  .plain-notice {
    font-size: 11px;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px dashed var(--border);
    padding: 5px 6px;
    line-height: 1.4;
  }

  .inline-err {
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    padding: 3px 6px;
    font-size: 11px;
  }

  .muted {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
