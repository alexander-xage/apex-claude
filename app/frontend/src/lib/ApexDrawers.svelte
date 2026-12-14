<script lang="ts">
  import ApexSelect from './ApexSelect.svelte';
  import { untrack } from 'svelte';
  import { resolveSelectedRepoPath } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import LedgerDrawer from './LedgerDrawer.svelte';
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
  }

  let {
    client,
    activeWorkspace,
    apexRevision,
    lastApexEvent,
    focusRefreshTick,
    onOpenLedger,
    onOpenWorkerDiff,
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
        </div>
      </div>
    {:else if overview && overview.isGit}
      <div class="repo-banner" title={overview.root}>
        <span class="truncate">{overview.name}</span>
        {#if overview.branch}
          <span class="branch-tag">({overview.branch})</span>
        {/if}
        {#if overview.layout}
          <span class="layout-tag">{overview.layout}</span>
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
      </div>
    {:else if overview && !overview.hasApex}
      <div class="plain-notice">
        Git repository without Apex state (<code>.apex/</code> not found).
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

  .repo-label select {
    flex: 1;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 2px 5px;
    font-family: inherit;
    font-size: 11px;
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
    margin-left: auto;
    font-size: 10px;
    color: var(--accent);
    border: 1px solid color-mix(in srgb, var(--accent) 40%, transparent);
    padding: 0 4px;
    flex-shrink: 0;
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
