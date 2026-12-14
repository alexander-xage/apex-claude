<script lang="ts">
  import { untrack } from 'svelte';
  import {
    apexEventMatches,
    canMergeWorker,
    defaultMergeMessage,
    filterWorkers,
    isConventionalCommitMessage,
    parseSkillCsv,
  } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import type {
    ApexChangedEvent,
    GitPolicy,
    WorkerInfo,
    WorkerListResult,
  } from './types';

  interface Props {
    client: BackendClient;
    repoRoot: string;
    workersEnabled: boolean;
    gitPolicy: GitPolicy;
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    focusRefreshTick: number;
    prefillSkill?: string;
    onOpenWorkerDiff: (
      repoRoot: string,
      workerId: string,
      mode: 'active' | 'split',
      label?: string,
    ) => void;
    onMutated?: () => void;
  }

  let {
    client,
    repoRoot,
    workersEnabled,
    gitPolicy,
    apexRevision,
    lastApexEvent,
    focusRefreshTick,
    prefillSkill = '',
    onOpenWorkerDiff,
    onMutated,
  }: Props = $props();

  let expanded = $state(true);
  let showSpawnForm = $state(false);
  let showRemoved = $state(false);

  // Spawn form state
  let spawnSlug = $state('');
  let spawnBase = $state('');
  let spawnSkills = $state('');
  let spawnItem = $state('');
  let spawning = $state(false);

  // Inline merge state
  let mergingWorkerId = $state<string | null>(null);
  let mergeMessage = $state('');

  // Inline remove state
  let removingWorkerId = $state<string | null>(null);
  let removeForce = $state(false);
  let removePurge = $state(false);

  let busyWorkerId = $state<string | null>(null);
  let pruning = $state(false);

  let listData = $state<WorkerListResult | null>(null);
  let loading = $state(false);
  let error = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let conflictState = $state<{ workerId: string; files: string[] } | null>(null);

  let loadSeq = 0;

  // Allow SkillsDrawer to prefill a skill into the spawn form.
  $effect(() => {
    if (!prefillSkill || !workersEnabled) return;
    untrack(() => {
      const existing = parseSkillCsv(spawnSkills);
      if (!existing.includes(prefillSkill)) {
        spawnSkills = [...existing, prefillSkill].join(', ');
      }
      expanded = true;
      showSpawnForm = true;
    });
  });

  let visibleWorkers = $derived(
    listData ? filterWorkers(listData.workers, showRemoved) : [],
  );
  let activeCount = $derived(listData ? listData.counts.active : 0);

  async function loadWorkers(): Promise<void> {
    if (!repoRoot || !workersEnabled) {
      listData = null;
      return;
    }
    const seq = ++loadSeq;
    loading = listData === null;
    error = null;
    try {
      const states = showRemoved ? ['all'] : [];
      const res = await client.listWorkers(repoRoot, states);
      if (seq !== loadSeq) return;
      listData = res;
    } catch (err) {
      if (seq !== loadSeq) return;
      error = parseApexError(err).message;
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const _key = `${repoRoot}\0${workersEnabled}\0${showRemoved}`;
    void _key;
    untrack(() => {
      mergingWorkerId = null;
      removingWorkerId = null;
      conflictState = null;
      notice = null;
      void loadWorkers();
    });
  });

  $effect(() => {
    const rev = apexRevision;
    const ev = lastApexEvent;
    if (rev > 0 && workersEnabled && apexEventMatches(ev, repoRoot, 'workers')) {
      untrack(() => {
        void loadWorkers();
      });
    }
  });

  $effect(() => {
    const tick = focusRefreshTick;
    if (tick > 0 && workersEnabled && repoRoot) {
      untrack(() => {
        void loadWorkers();
      });
    }
  });

  async function handleSpawnSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (spawning || !repoRoot || !workersEnabled) return;
    const slug = spawnSlug.trim();
    if (!slug) return;
    spawning = true;
    error = null;
    notice = null;
    try {
      const skills = parseSkillCsv(spawnSkills);
      const created = await client.spawnWorker({
        repoPath: repoRoot,
        slug,
        base: spawnBase.trim() || undefined,
        skills: skills.length > 0 ? skills : undefined,
        item: spawnItem.trim() || undefined,
      });
      spawnSlug = '';
      spawnBase = '';
      spawnSkills = '';
      spawnItem = '';
      showSpawnForm = false;
      notice = `Spawned worker ${created.id} (${created.slug}).`;
      await loadWorkers();
      onMutated?.();
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      spawning = false;
    }
  }

  function toggleMergeBar(worker: WorkerInfo): void {
    removingWorkerId = null;
    conflictState = null;
    error = null;
    if (mergingWorkerId === worker.id) {
      mergingWorkerId = null;
      return;
    }
    mergingWorkerId = worker.id;
    mergeMessage = defaultMergeMessage(worker, gitPolicy.conventional);
  }

  async function handleMergeConfirm(event: SubmitEvent, worker: WorkerInfo): Promise<void> {
    event.preventDefault();
    if (busyWorkerId !== null || !repoRoot) return;
    if (gitPolicy.conventional && !isConventionalCommitMessage(mergeMessage)) {
      error = 'Merge message must match Conventional Commits: type(scope): summary';
      return;
    }
    busyWorkerId = worker.id;
    error = null;
    notice = null;
    conflictState = null;
    try {
      const res = await client.mergeWorker({
        repoPath: repoRoot,
        id: worker.id,
        message: mergeMessage.trim(),
      });
      if (res.conflict) {
        conflictState = { workerId: worker.id, files: res.conflictFiles };
        mergingWorkerId = null;
      } else if (res.merged) {
        mergingWorkerId = null;
        notice = res.mergedSha
          ? `Merged ${worker.id} (${res.mergedSha.slice(0, 8)}).`
          : `Merged ${worker.id}.`;
        await loadWorkers();
        onMutated?.();
      }
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busyWorkerId = null;
    }
  }

  function toggleRemoveBar(worker: WorkerInfo): void {
    mergingWorkerId = null;
    error = null;
    if (removingWorkerId === worker.id) {
      removingWorkerId = null;
      return;
    }
    removingWorkerId = worker.id;
    removeForce = worker.dirty > 0 || worker.ahead > 0;
    removePurge = false;
  }

  async function handleRemoveConfirm(worker: WorkerInfo): Promise<void> {
    if (busyWorkerId !== null || !repoRoot) return;
    busyWorkerId = worker.id;
    error = null;
    notice = null;
    try {
      await client.removeWorker({
        repoPath: repoRoot,
        id: worker.id,
        force: removeForce,
        purge: removePurge,
      });
      removingWorkerId = null;
      notice = `Removed worker ${worker.id}.`;
      await loadWorkers();
      onMutated?.();
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busyWorkerId = null;
    }
  }

  async function handlePrune(): Promise<void> {
    if (pruning || !repoRoot || !workersEnabled) return;
    pruning = true;
    error = null;
    notice = null;
    try {
      const res = await client.pruneWorkers(repoRoot);
      const removedCnt = res.removed.length;
      const skippedCnt = res.skipped.length;
      notice =
        removedCnt > 0 || skippedCnt > 0
          ? `Pruned ${removedCnt}${skippedCnt > 0 ? `, skipped ${skippedCnt}` : ''}.`
          : 'No merged workers to prune.';
      await loadWorkers();
      onMutated?.();
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      pruning = false;
    }
  }
</script>

<section class="drawer" aria-label="Worktrees drawer">
  <div class="drawer-head">
    <button
      type="button"
      class="drawer-toggle"
      aria-expanded={expanded}
      onclick={() => (expanded = !expanded)}
    >
      <span>{expanded ? '▾' : '▸'} WORKTREES ({workersEnabled ? activeCount : 'off'})</span>
    </button>
    {#if expanded && workersEnabled}
      <div class="head-controls">
        <button
          type="button"
          class="chip-btn"
          disabled={pruning}
          title="Prune clean merged workers"
          onclick={() => void handlePrune()}
        >
          {pruning ? '…' : 'prune'}
        </button>
        <button
          type="button"
          class="head-btn"
          title="Spawn worker worktree"
          aria-expanded={showSpawnForm}
          onclick={() => (showSpawnForm = !showSpawnForm)}
        >
          {showSpawnForm ? '−' : '+'}
        </button>
      </div>
    {/if}
  </div>

  {#if expanded}
    {#if !workersEnabled}
      <div class="mono-notice">
        Mono-harness mode — <code>.apex/workers/</code> is not initialized in this repo.
      </div>
    {:else}
      <div class="policy-strip" title={gitPolicy.path || 'Default git-discipline policy'}>
        <span>merge: {gitPolicy.workerMerge}</span>
        {#if gitPolicy.conventional}
          <span class="conv-tag">conv</span>
        {/if}
        <button
          type="button"
          class="chip-btn push-right"
          class:active-chip={showRemoved}
          onclick={() => (showRemoved = !showRemoved)}
        >
          removed ({listData?.counts.removed ?? 0})
        </button>
      </div>

      {#if conflictState}
        <div class="conflict-box" role="alert">
          <div class="conflict-top">
            <span>[conflict] worker {conflictState.workerId} (aborted):</span>
            <button type="button" class="icon-btn" onclick={() => (conflictState = null)}>×</button>
          </div>
          <ul class="conflict-files">
            {#each conflictState.files as f (f)}
              <li class="truncate" title={f}>{f}</li>
            {/each}
          </ul>
        </div>
      {/if}

      {#if error}
        <div class="inline-err" role="alert">
          <span>[err] {error}</span>
          <button type="button" class="icon-btn" onclick={() => (error = null)} aria-label="Dismiss">
            ×
          </button>
        </div>
      {/if}

      {#if notice}
        <div class="inline-ok" role="status">
          <span>{notice}</span>
          <button type="button" class="icon-btn" onclick={() => (notice = null)} aria-label="Dismiss">
            ×
          </button>
        </div>
      {/if}

      {#if showSpawnForm}
        <form class="mini-form" onsubmit={handleSpawnSubmit}>
          <input
            type="text"
            bind:value={spawnSlug}
            placeholder="slug (e.g. auth-fix)"
            aria-label="Worker slug"
            disabled={spawning}
            required
          />
          <input
            type="text"
            bind:value={spawnSkills}
            placeholder="skills (comma-sep, optional)"
            aria-label="Worker skills"
            disabled={spawning}
          />
          <div class="form-row">
            <input
              type="text"
              bind:value={spawnItem}
              placeholder="item (005 or agent/005)"
              aria-label="Ledger item reference"
              disabled={spawning}
            />
            <input
              type="text"
              bind:value={spawnBase}
              placeholder="base (HEAD)"
              aria-label="Base branch"
              disabled={spawning}
            />
          </div>
          <button type="submit" class="mini accent" disabled={spawning || !spawnSlug.trim()}>
            {spawning ? 'spawning…' : '+ Spawn Worker'}
          </button>
        </form>
      {/if}

      {#if loading && !listData}
        <div class="muted">loading…</div>
      {:else if visibleWorkers.length === 0}
        <div class="muted">no active or merged workers</div>
      {:else}
        <ul class="worker-list">
          {#each visibleWorkers as w (w.id)}
            {@const label = w.slug ? `w${w.id} ${w.slug}` : `w${w.id}`}
            {@const elig = canMergeWorker(w)}
            <li class="worker-row state-{w.state}">
              <div class="worker-top">
                <button
                  type="button"
                  class="worker-main"
                  disabled={w.state === 'removed'}
                  onclick={() => onOpenWorkerDiff(repoRoot, w.id, 'active', label)}
                  title={`${w.id} (${w.slug}) · ${w.branch} ← ${w.base}${w.liveError ? ` · ${w.liveError}` : ''}`}
                >
                  <span class="w-id">{w.id}</span>
                  <span class="w-slug truncate">{w.slug}</span>
                  <span class="w-badges">
                    {#if w.ahead > 0}
                      <span class="b-ahead">↑{w.ahead}</span>
                    {/if}
                    {#if w.behind > 0}
                      <span class="b-behind">↓{w.behind}</span>
                    {/if}
                    {#if w.dirty > 0}
                      <span class="b-dirty">~{w.dirty}</span>
                    {/if}
                    {#if w.state === 'merged'}
                      <span class="b-merged">merged</span>
                    {:else if w.state === 'removed'}
                      <span class="b-removed">rm</span>
                    {/if}
                    {#if w.liveError || (w.worktreeState && w.worktreeState !== 'ok' && w.state === 'active')}
                      <span class="b-err" title={w.liveError || `worktree: ${w.worktreeState}`}>!</span>
                    {/if}
                  </span>
                </button>

                <div class="row-actions">
                  {#if w.state === 'active'}
                    <button
                      type="button"
                      class="icon-btn ok"
                      title={elig.allowed ? 'Merge worker into base' : elig.reason}
                      aria-label={`Merge ${label}`}
                      disabled={!elig.allowed || busyWorkerId === w.id}
                      onclick={() => toggleMergeBar(w)}
                    >
                      ⎇
                    </button>
                  {/if}
                  {#if w.state !== 'removed'}
                    <button
                      type="button"
                      class="icon-btn"
                      title="Open diff in split pane"
                      aria-label={`Split diff ${label}`}
                      onclick={() => onOpenWorkerDiff(repoRoot, w.id, 'split', label)}
                    >
                      ◫
                    </button>
                    <button
                      type="button"
                      class="icon-btn danger"
                      title="Remove worker"
                      aria-label={`Remove ${label}`}
                      disabled={busyWorkerId === w.id}
                      onclick={() => toggleRemoveBar(w)}
                    >
                      ×
                    </button>
                  {/if}
                </div>
              </div>

              {#if mergingWorkerId === w.id}
                <form class="inline-subform" onsubmit={(e) => void handleMergeConfirm(e, w)}>
                  <input
                    type="text"
                    bind:value={mergeMessage}
                    placeholder={gitPolicy.conventional ? 'feat(scope): summary' : 'merge message (optional)'}
                    aria-label="Merge commit message"
                    required={gitPolicy.conventional}
                  />
                  <div class="form-row">
                    <button
                      type="submit"
                      class="mini ok"
                      disabled={busyWorkerId === w.id || (gitPolicy.conventional && !isConventionalCommitMessage(mergeMessage))}
                    >
                      merge
                    </button>
                    <button type="button" class="mini" onclick={() => (mergingWorkerId = null)}>
                      cancel
                    </button>
                  </div>
                </form>
              {/if}

              {#if removingWorkerId === w.id}
                <div class="inline-subform">
                  <label class="chk">
                    <input type="checkbox" bind:checked={removeForce} />
                    <span>force</span>
                  </label>
                  {#if w.external}
                    <label class="chk">
                      <input type="checkbox" bind:checked={removePurge} />
                      <span>purge external</span>
                    </label>
                  {/if}
                  <div class="form-row">
                    <button
                      type="button"
                      class="mini danger"
                      disabled={busyWorkerId === w.id}
                      onclick={() => void handleRemoveConfirm(w)}
                    >
                      confirm rm
                    </button>
                    <button type="button" class="mini" onclick={() => (removingWorkerId = null)}>
                      cancel
                    </button>
                  </div>
                </div>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .drawer {
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    border-bottom: 1px solid var(--border);
    padding-bottom: 3px;
    gap: 4px;
  }

  .drawer-toggle {
    border: 0;
    background: transparent;
    padding: 0;
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.06em;
    text-align: left;
    flex: 1;
  }

  .drawer-toggle:hover {
    background: transparent;
    color: var(--fg);
  }

  .head-controls {
    display: flex;
    align-items: center;
    gap: 3px;
  }

  .head-btn {
    padding: 0 5px;
    font-size: 12px;
    line-height: 1.2;
  }

  .chip-btn {
    padding: 0 5px;
    font-size: 10px;
    color: var(--fg-dim);
    border-color: var(--border);
    background: var(--bg);
  }

  .chip-btn.active-chip {
    color: var(--accent);
    border-color: var(--accent);
  }

  .push-right {
    margin-left: auto;
  }

  .mono-notice {
    font-size: 11px;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px dashed var(--border);
    padding: 5px 6px;
  }

  .policy-strip {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: 10px;
    color: var(--fg-dim);
  }

  .conv-tag {
    color: var(--warn);
    border: 1px solid color-mix(in srgb, var(--warn) 45%, transparent);
    padding: 0 3px;
  }

  .mini-form,
  .inline-subform {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .mini-form input,
  .inline-subform input[type='text'] {
    width: 100%;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 2px 5px;
    font-family: inherit;
    font-size: 11px;
  }

  .form-row {
    display: flex;
    gap: 4px;
  }

  .mini {
    padding: 2px 6px;
    font-size: 11px;
  }

  .mini.accent:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  .mini.ok:hover:not(:disabled) {
    border-color: var(--ok);
    color: var(--ok);
  }

  .mini.danger:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .worker-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 220px;
    overflow-y: auto;
  }

  .worker-row {
    display: flex;
    flex-direction: column;
    gap: 4px;
    background: var(--bg);
    border: 1px solid transparent;
    padding: 2px 3px;
  }

  .worker-row.state-active {
    border-color: color-mix(in srgb, var(--ok) 25%, transparent);
  }

  .worker-top {
    display: flex;
    align-items: center;
    gap: 3px;
    min-width: 0;
  }

  .worker-main {
    display: flex;
    align-items: center;
    gap: 4px;
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    padding: 1px 2px;
    text-align: left;
    font-size: 11px;
  }

  .worker-main:hover:not(:disabled) {
    background: transparent;
    color: var(--fg);
  }

  .w-id {
    color: var(--accent);
    font-size: 10px;
    flex-shrink: 0;
  }

  .w-slug {
    color: var(--fg);
    flex: 1;
    min-width: 0;
  }

  .w-badges {
    display: flex;
    align-items: center;
    gap: 4px;
    font-size: 10px;
    flex-shrink: 0;
  }

  .b-ahead {
    color: var(--ok);
  }

  .b-behind {
    color: var(--warn);
  }

  .b-dirty {
    color: var(--warn);
    font-weight: 600;
  }

  .b-merged {
    color: var(--accent);
  }

  .b-removed {
    color: var(--fg-dim);
  }

  .b-err {
    color: var(--err);
    font-weight: 700;
  }

  .row-actions {
    display: flex;
    align-items: center;
    gap: 1px;
    flex-shrink: 0;
  }

  .icon-btn {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-dim);
    padding: 0 3px;
    font-size: 11px;
    line-height: 1.2;
  }

  .icon-btn:hover:not(:disabled) {
    color: var(--fg);
    border-color: var(--border);
    background: var(--bg-hover);
  }

  .icon-btn.ok:hover:not(:disabled) {
    color: var(--ok);
    border-color: var(--ok);
  }

  .icon-btn.danger:hover:not(:disabled) {
    color: var(--err);
    border-color: var(--err);
  }

  .chk {
    display: flex;
    align-items: center;
    gap: 4px;
    font-size: 10px;
    color: var(--fg-muted);
  }

  .conflict-box {
    border: 1px solid var(--err);
    background: color-mix(in srgb, var(--err) 12%, transparent);
    color: var(--err);
    padding: 4px 6px;
    font-size: 11px;
  }

  .conflict-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
  }

  .conflict-files {
    margin: 3px 0 0;
    padding-left: 14px;
    color: var(--fg);
    font-size: 10px;
  }

  .inline-err {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    padding: 2px 5px;
    font-size: 11px;
  }

  .inline-ok {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
    border: 1px solid var(--ok);
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 8%, transparent);
    padding: 2px 5px;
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
