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
    embedded?: boolean;
    onActiveCountChange?: (count: number) => void;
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
    embedded = false,
    onActiveCountChange,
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

  let isOpen = $derived(embedded || expanded);

  $effect(() => {
    if (!notice) return;
    const timer = setTimeout(() => {
      notice = null;
    }, 3200);
    return () => clearTimeout(timer);
  });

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

  $effect(() => {
    if (!workersEnabled) {
      onActiveCountChange?.(0);
    } else if (listData) {
      onActiveCountChange?.(listData.counts.active);
    }
  });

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

<section class="drawer" data-slot="workers-drawer" aria-label="Worktrees drawer">
  {#if !embedded}
    <div class="drawer-head">
      <button
        type="button"
        class="drawer-toggle"
        aria-expanded={expanded}
        onclick={() => (expanded = !expanded)}
      >
        <span class="caret" aria-hidden="true">{expanded ? '▾' : '▸'}</span>
        <span>Worktrees</span>
        <span class="head-count">{workersEnabled ? activeCount : 'off'}</span>
      </button>
      {#if expanded && workersEnabled}
        <div class="head-controls">
          <button
            type="button"
            class="pill-btn"
            disabled={pruning}
            title="Prune clean merged workers"
            onclick={() => void handlePrune()}
          >
            {pruning ? '…' : 'Prune'}
          </button>
          <button
            type="button"
            class="icon-action"
            class:active={showSpawnForm}
            title={showSpawnForm ? 'Close spawn form' : 'Spawn worker worktree'}
            aria-label={showSpawnForm ? 'Close spawn form' : 'Spawn worker worktree'}
            aria-expanded={showSpawnForm}
            onclick={() => (showSpawnForm = !showSpawnForm)}
          >
            {showSpawnForm ? '−' : '+'}
          </button>
        </div>
      {/if}
    </div>
  {/if}

  {#if isOpen}
    {#if !workersEnabled}
      <div class="mono-notice">
        Mono-harness mode — <code>.apex/workers/</code> is not initialized in this repo.
      </div>
    {:else}
      <div class="toolbar-strip" title={gitPolicy.path || 'Default git-discipline policy'}>
        <div class="policy-tags">
          <span class="policy-pill">{gitPolicy.workerMerge}</span>
          {#if gitPolicy.conventional}
            <span class="conv-pill" title="Conventional Commits required">conv</span>
          {/if}
        </div>
        <div class="toolbar-actions">
          <button
            type="button"
            class="pill-toggle"
            class:active={showRemoved}
            aria-pressed={showRemoved}
            onclick={() => (showRemoved = !showRemoved)}
          >
            <span>Removed</span>
            <span class="pill-num">{listData?.counts.removed ?? 0}</span>
          </button>
          {#if embedded}
            <button
              type="button"
              class="pill-btn"
              disabled={pruning}
              title="Prune clean merged workers"
              onclick={() => void handlePrune()}
            >
              {pruning ? '…' : 'Prune'}
            </button>
            <button
              type="button"
              class="icon-action"
              class:active={showSpawnForm}
              title={showSpawnForm ? 'Close spawn form' : 'Spawn worker worktree'}
              aria-label={showSpawnForm ? 'Close spawn form' : 'Spawn worker worktree'}
              aria-expanded={showSpawnForm}
              onclick={() => (showSpawnForm = !showSpawnForm)}
            >
              {showSpawnForm ? '−' : '+'}
            </button>
          {/if}
        </div>
      </div>

      {#if conflictState}
        <div class="conflict-box" role="alert">
          <div class="conflict-top">
            <span class="conflict-title">Merge conflict on {conflictState.workerId} (aborted)</span>
            <button
              type="button"
              class="dismiss-btn"
              aria-label="Dismiss merge conflict"
              onclick={() => (conflictState = null)}
            >
              ×
            </button>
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
          <span>{error}</span>
          <button type="button" class="dismiss-btn" onclick={() => (error = null)} aria-label="Dismiss error">
            ×
          </button>
        </div>
      {/if}

      {#if showSpawnForm}
        <form class="sub-card" onsubmit={handleSpawnSubmit}>
          <input
            type="text"
            class="field-input mono-input"
            bind:value={spawnSlug}
            placeholder="Slug (e.g. auth-fix)…"
            aria-label="Worker slug"
            autocomplete="off"
            spellcheck={false}
            disabled={spawning}
            required
          />
          <input
            type="text"
            class="field-input"
            bind:value={spawnSkills}
            placeholder="Skills (comma-separated, optional)…"
            aria-label="Worker skills"
            autocomplete="off"
            spellcheck={false}
            disabled={spawning}
          />
          <div class="form-row">
            <input
              type="text"
              class="field-input mono-input"
              bind:value={spawnItem}
              placeholder="Item (005 or agent/005)…"
              aria-label="Ledger item reference"
              autocomplete="off"
              spellcheck={false}
              disabled={spawning}
            />
            <input
              type="text"
              class="field-input mono-input"
              bind:value={spawnBase}
              placeholder="Base (HEAD)…"
              aria-label="Base branch"
              autocomplete="off"
              spellcheck={false}
              disabled={spawning}
            />
          </div>
          <button type="submit" class="btn-primary full" disabled={spawning || !spawnSlug.trim()}>
            {spawning ? 'Spawning…' : 'Spawn Worker'}
          </button>
        </form>
      {/if}

      {#if loading && !listData}
        <div class="empty-state">Loading worktrees…</div>
      {:else if visibleWorkers.length === 0}
        <div class="empty-state">No active or merged workers.</div>
      {:else}
        <ul class="worker-list" data-slot="workers-list">
          {#each visibleWorkers as w (w.id)}
            {@const label = w.slug ? `w${w.id} ${w.slug}` : `w${w.id}`}
            {@const elig = canMergeWorker(w)}
            <li class="worker-row state-{w.state}" data-state={w.state}>
              <div class="worker-top">
                <button
                  type="button"
                  class="worker-main"
                  disabled={w.state === 'removed'}
                  onclick={() => onOpenWorkerDiff(repoRoot, w.id, 'active', label)}
                  title={`${w.id} (${w.slug}) · ${w.branch} ← ${w.base}${w.liveError ? ` · ${w.liveError}` : ''}`}
                >
                  <span class="status-dot st-{w.state}" aria-hidden="true"></span>
                  <span class="w-id">{w.id}</span>
                  <span class="w-slug truncate">{w.slug}</span>
                  <span class="w-badges">
                    {#if w.ahead > 0}
                      <span class="stat-pill b-ahead">↑{w.ahead}</span>
                    {/if}
                    {#if w.behind > 0}
                      <span class="stat-pill b-behind">↓{w.behind}</span>
                    {/if}
                    {#if w.dirty > 0}
                      <span class="stat-pill b-dirty">~{w.dirty}</span>
                    {/if}
                    {#if w.state === 'merged'}
                      <span class="stat-pill b-merged">merged</span>
                    {:else if w.state === 'removed'}
                      <span class="stat-pill b-removed">rm</span>
                    {/if}
                    {#if w.liveError || (w.worktreeState && w.worktreeState !== 'ok' && w.state === 'active')}
                      <span class="stat-pill b-err" title={w.liveError || `worktree: ${w.worktreeState}`}>!</span>
                    {/if}
                  </span>
                </button>

                <div class="row-actions">
                  {#if w.state === 'active'}
                    <button
                      type="button"
                      class="row-btn ok"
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
                      class="row-btn"
                      title="Open diff in split pane"
                      aria-label={`Split diff ${label}`}
                      onclick={() => onOpenWorkerDiff(repoRoot, w.id, 'split', label)}
                    >
                      ◫
                    </button>
                    <button
                      type="button"
                      class="row-btn danger"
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
                    class="field-input"
                    bind:value={mergeMessage}
                    placeholder={gitPolicy.conventional ? 'feat(scope): summary…' : 'Merge message (optional)…'}
                    aria-label="Merge commit message"
                    autocomplete="off"
                    required={gitPolicy.conventional}
                  />
                  <div class="form-row">
                    <button
                      type="submit"
                      class="btn-primary compact"
                      disabled={busyWorkerId === w.id || (gitPolicy.conventional && !isConventionalCommitMessage(mergeMessage))}
                    >
                      Merge
                    </button>
                    <button type="button" class="btn-ghost" onclick={() => (mergingWorkerId = null)}>
                      Cancel
                    </button>
                  </div>
                </form>
              {/if}

              {#if removingWorkerId === w.id}
                <div class="inline-subform">
                  <div class="chk-group">
                    <label class="chk">
                      <input type="checkbox" bind:checked={removeForce} />
                      <span>Force remove</span>
                    </label>
                    {#if w.external}
                      <label class="chk">
                        <input type="checkbox" bind:checked={removePurge} />
                        <span>Purge external</span>
                      </label>
                    {/if}
                  </div>
                  <div class="form-row">
                    <button
                      type="button"
                      class="btn-danger compact"
                      disabled={busyWorkerId === w.id}
                      onclick={() => void handleRemoveConfirm(w)}
                    >
                      Remove
                    </button>
                    <button type="button" class="btn-ghost" onclick={() => (removingWorkerId = null)}>
                      Cancel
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

  {#if isOpen && notice}
    <div class="inline-ok" data-slot="workers-notice-pill" role="status" aria-live="polite">
      <span class="ok-check" aria-hidden="true">✓</span>
      <span class="ok-text" title={notice}>{notice}</span>
      <button type="button" class="dismiss-btn" onclick={() => (notice = null)} aria-label="Dismiss notice">
        ×
      </button>
    </div>
  {/if}
</section>

<style>
  .drawer {
    position: relative;
    display: flex;
    flex-direction: column;
    gap: 6px;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    min-width: 0;
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 2px 0;
    gap: 6px;
  }

  .drawer-toggle {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 0;
    background: transparent;
    padding: 2px 4px;
    border-radius: var(--radius-xs, 4px);
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 600;
    letter-spacing: 0.02em;
    text-align: left;
    flex: 1;
    cursor: pointer;
    touch-action: manipulation;
    transition: color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .drawer-toggle:hover {
    background: transparent;
    color: var(--fg);
  }

  .caret {
    font-size: 10px;
    color: var(--fg-dim);
  }

  .head-count {
    font-family: var(--font-mono);
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
  }

  .head-controls {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .toolbar-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 5px;
  }

  .policy-tags {
    display: flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
  }

  .policy-pill {
    font-size: 10.5px;
    font-weight: 500;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 2px 7px;
    border-radius: var(--radius-pill, 999px);
  }

  .conv-pill {
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 500;
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    padding: 2px 6px;
    border-radius: var(--radius-pill, 999px);
  }

  .toolbar-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    margin-left: auto;
  }

  .pill-btn,
  .pill-toggle {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 3px 8px;
    border-radius: var(--radius-pill, 999px);
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-muted);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pill-btn:hover:not(:disabled),
  .pill-toggle:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .pill-toggle.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .pill-num {
    font-family: var(--font-mono);
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    opacity: 0.85;
  }

  .icon-action {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    font-size: 14px;
    line-height: 1;
    flex-shrink: 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-action:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border);
  }

  .icon-action.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
  }

  .mono-notice {
    font-size: 11.5px;
    color: var(--fg-muted);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    padding: 10px;
    line-height: 1.45;
  }

  .mono-notice code {
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 1px 4px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    color: var(--fg);
  }

  .sub-card,
  .inline-subform {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .field-input {
    width: 100%;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm, 6px);
    padding: 5px 8px;
    font-family: inherit;
    font-size: 11.5px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mono-input {
    font-family: var(--font-mono);
    font-size: 11px;
  }

  .field-input:focus-visible {
    outline: none;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .form-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .btn-primary,
  .btn-danger,
  .btn-ghost {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 4px 10px;
    border-radius: var(--radius-sm, 6px);
    font-size: 11px;
    font-weight: 600;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-primary.full {
    width: 100%;
    padding: 5px 10px;
  }

  .btn-primary.compact,
  .btn-danger.compact {
    padding: 4px 8px;
  }

  .btn-primary {
    border: 1px solid transparent;
    background: var(--accent);
    color: var(--accent-fg, #fff);
  }

  .btn-primary:hover:not(:disabled) {
    opacity: 0.92;
    background: var(--accent);
    border-color: transparent;
  }

  .btn-danger {
    border: 1px solid color-mix(in srgb, var(--err) 30%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
  }

  .btn-danger:hover:not(:disabled) {
    background: color-mix(in srgb, var(--err) 20%, transparent);
    border-color: color-mix(in srgb, var(--err) 45%, transparent);
  }

  .btn-ghost {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    font-weight: 500;
  }

  .btn-ghost:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .worker-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 260px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .worker-row {
    display: flex;
    flex-direction: column;
    gap: 5px;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    padding: 3px 5px;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .worker-row:hover {
    background: var(--bg-hover);
  }

  .worker-row.state-active {
    background: color-mix(in srgb, var(--ok) 6%, transparent);
  }

  .worker-row.state-active:hover {
    background: color-mix(in srgb, var(--ok) 11%, transparent);
  }

  .worker-top {
    display: flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
  }

  .worker-main {
    display: flex;
    align-items: center;
    gap: 6px;
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    padding: 2px 2px;
    border-radius: var(--radius-xs, 4px);
    text-align: left;
    font-size: 12px;
    cursor: pointer;
    touch-action: manipulation;
  }

  .worker-main:hover:not(:disabled) {
    background: transparent;
    color: var(--fg);
  }

  .status-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .status-dot.st-active {
    background: var(--ok);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--ok) 22%, transparent);
  }

  .status-dot.st-merged {
    background: var(--accent);
  }

  .w-id {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .w-slug {
    color: var(--fg);
    font-weight: 500;
    flex: 1;
    min-width: 0;
  }

  .worker-row.state-removed .w-slug {
    color: var(--fg-dim);
  }

  .w-badges {
    display: flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
  }

  .stat-pill {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10px;
    font-weight: 500;
    padding: 1px 5px;
    border-radius: var(--radius-pill, 999px);
    line-height: 1.35;
  }

  .b-ahead {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .b-behind,
  .b-dirty {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .b-merged {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .b-removed {
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .b-err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    font-weight: 700;
  }

  .row-actions {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
    opacity: 0.4;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .worker-row:hover .row-actions,
  .worker-row:focus-within .row-actions {
    opacity: 1;
  }

  .row-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    padding: 0;
    font-size: 11px;
    line-height: 1;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .row-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    border-color: transparent;
  }

  .row-btn.ok:hover:not(:disabled) {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .row-btn.danger:hover:not(:disabled) {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .chk-group {
    display: flex;
    flex-wrap: wrap;
    gap: 10px;
  }

  .chk {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 11px;
    color: var(--fg-muted);
    cursor: pointer;
  }

  .conflict-box {
    border-radius: var(--radius-md, 8px);
    border: 1px solid color-mix(in srgb, var(--err) 30%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
    padding: 8px 10px;
    font-size: 11px;
  }

  .conflict-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
  }

  .conflict-title {
    font-weight: 600;
  }

  .conflict-files {
    margin: 5px 0 0;
    padding-left: 16px;
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 10.5px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .inline-err {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    border-radius: var(--radius-sm, 6px);
    padding: 6px 8px;
    font-size: 11px;
    line-height: 1.35;
    border: 1px solid color-mix(in srgb, var(--err) 26%, transparent);
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .inline-ok {
    position: absolute;
    left: 4px;
    right: 4px;
    bottom: 6px;
    z-index: 25;
    display: flex;
    align-items: center;
    gap: 6px;
    border-radius: var(--radius-pill, 999px);
    padding: 5px 8px 5px 10px;
    font-size: 11px;
    line-height: 1.3;
    border: 1px solid color-mix(in srgb, var(--ok) 36%, transparent);
    color: var(--fg);
    background: color-mix(in srgb, var(--ok) 15%, var(--bg-surface, var(--bg-elevated)));
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
    backdrop-filter: blur(8px);
  }

  .ok-check {
    color: var(--ok);
    font-weight: 700;
    flex-shrink: 0;
  }

  .ok-text {
    flex: 1 1 auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .dismiss-btn {
    border: 0;
    background: transparent;
    color: inherit;
    padding: 0 4px;
    border-radius: var(--radius-xs, 4px);
    font-size: 13px;
    line-height: 1;
    cursor: pointer;
    flex-shrink: 0;
  }

  .dismiss-btn:hover {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .empty-state {
    padding: 12px 10px;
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

  .drawer-toggle:focus-visible,
  .pill-btn:focus-visible,
  .pill-toggle:focus-visible,
  .icon-action:focus-visible,
  .btn-primary:focus-visible,
  .btn-danger:focus-visible,
  .btn-ghost:focus-visible,
  .worker-main:focus-visible,
  .row-btn:focus-visible,
  .dismiss-btn:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  @media (hover: none) {
    .row-actions {
      opacity: 0.9;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .drawer-toggle,
    .pill-btn,
    .pill-toggle,
    .icon-action,
    .field-input,
    .btn-primary,
    .btn-danger,
    .btn-ghost,
    .worker-row,
    .row-actions,
    .row-btn {
      transition: none;
    }
  }
</style>
