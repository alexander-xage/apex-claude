<script lang="ts">
  import { untrack } from 'svelte';
  import {
    apexEventMatches,
    canMergeWorker,
    defaultMergeMessage,
    formatLedgerId,
    isConventionalCommitMessage,
    parseWorkerItemRef,
  } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import { formatBytes, parseUnifiedDiff } from './diff';
  import type {
    ApexChangedEvent,
    GitPolicy,
    WorkerDiff,
  } from './types';

  interface Props {
    client: BackendClient;
    repoPath: string;
    workerId: string;
    apexRevision: number;
    lastApexEvent: ApexChangedEvent | null;
    onOpenLedgerItem?: (repoPath: string, agent: string, itemId: number) => void;
    onLabelChange?: (label: string) => void;
  }

  let {
    client,
    repoPath,
    workerId,
    apexRevision,
    lastApexEvent,
    onOpenLedgerItem,
    onLabelChange,
  }: Props = $props();

  let diffData = $state<WorkerDiff | null>(null);
  let gitPolicy = $state<GitPolicy | null>(null);
  let defaultAgent = $state('');
  let loading = $state(true);
  let busy = $state(false);
  let error = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let conflictFiles = $state<string[]>([]);

  // File filter (null = show all files)
  let selectedFilePath = $state<string | null>(null);

  // Merge form
  let showMergeForm = $state(false);
  let mergeMessage = $state('');

  // Remove confirmation
  let showRemoveConfirm = $state(false);
  let removeForce = $state(false);
  let removePurge = $state(false);

  let loadSeq = 0;

  let parsedFiles = $derived(diffData ? parseUnifiedDiff(diffData.diff) : []);
  let parsedWorkingTree = $derived(
    diffData?.workingTree.diff ? parseUnifiedDiff(diffData.workingTree.diff) : [],
  );
  let visibleParsedFiles = $derived(
    selectedFilePath
      ? parsedFiles.filter((f) => f.path === selectedFilePath || f.oldPath === selectedFilePath)
      : parsedFiles,
  );
  let mergeEligibility = $derived(
    diffData ? canMergeWorker(diffData.worker) : { allowed: false, reason: 'Loading…' },
  );
  let linkedItem = $derived(
    diffData ? parseWorkerItemRef(diffData.worker.item, defaultAgent) : null,
  );
  let totalAdditions = $derived(
    diffData ? diffData.files.reduce((sum, f) => sum + f.additions, 0) : 0,
  );
  let totalDeletions = $derived(
    diffData ? diffData.files.reduce((sum, f) => sum + f.deletions, 0) : 0,
  );
  let requiresConventional = $derived(Boolean(gitPolicy?.conventional));
  let mergeMessageValid = $derived(
    !requiresConventional || isConventionalCommitMessage(mergeMessage),
  );

  async function loadDiff(): Promise<void> {
    if (!repoPath || !workerId) return;
    const seq = ++loadSeq;
    loading = diffData === null;
    error = null;
    try {
      const [diff, overview] = await Promise.all([
        client.getWorkerDiff(repoPath, workerId),
        client.getRepoOverview(repoPath).catch(() => null),
      ]);
      if (seq !== loadSeq) return;
      diffData = diff;
      if (overview) {
        gitPolicy = overview.gitPolicy;
        defaultAgent = overview.agents[0]?.agent ?? '';
      }
      if (diff.worker.id) {
        onLabelChange?.(
          diff.worker.slug ? `w${diff.worker.id} ${diff.worker.slug}` : `w${diff.worker.id}`,
        );
      }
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
    const _key = `${repoPath}\0${workerId}`;
    void _key;
    untrack(() => {
      diffData = null;
      selectedFilePath = null;
      showMergeForm = false;
      showRemoveConfirm = false;
      conflictFiles = [];
      notice = null;
      void loadDiff();
    });
  });

  $effect(() => {
    const rev = apexRevision;
    const ev = lastApexEvent;
    if (rev > 0 && apexEventMatches(ev, repoPath, 'workers')) {
      untrack(() => {
        void loadDiff();
      });
    }
  });

  function openMergeForm(): void {
    if (!diffData) return;
    conflictFiles = [];
    error = null;
    notice = null;
    if (!mergeMessage.trim()) {
      mergeMessage = defaultMergeMessage(diffData.worker, requiresConventional);
    }
    showRemoveConfirm = false;
    showMergeForm = true;
  }

  async function handleMergeSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (!diffData || busy) return;
    if (requiresConventional && !isConventionalCommitMessage(mergeMessage)) {
      error = 'Merge commit message must follow Conventional Commits: type(scope): summary';
      return;
    }
    busy = true;
    error = null;
    notice = null;
    conflictFiles = [];
    try {
      const res = await client.mergeWorker({
        repoPath,
        id: diffData.worker.id,
        message: mergeMessage.trim(),
      });
      gitPolicy = res.policy;
      if (res.conflict) {
        conflictFiles = res.conflictFiles;
        showMergeForm = false;
      } else if (res.merged) {
        showMergeForm = false;
        notice = res.mergedSha
          ? `Merged into ${diffData.worker.base} (${res.mergedSha.slice(0, 8)}).`
          : `Merged into ${diffData.worker.base}.`;
        await loadDiff();
      }
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }

  function openRemoveConfirm(): void {
    if (!diffData) return;
    showMergeForm = false;
    removeForce = diffData.worker.dirty > 0 || diffData.worker.ahead > 0;
    removePurge = false;
    showRemoveConfirm = !showRemoveConfirm;
  }

  async function handleRemoveConfirm(): Promise<void> {
    if (!diffData || busy) return;
    busy = true;
    error = null;
    notice = null;
    try {
      const removed = await client.removeWorker({
        repoPath,
        id: diffData.worker.id,
        force: removeForce,
        purge: removePurge,
      });
      diffData = { ...diffData, worker: removed };
      showRemoveConfirm = false;
      notice = `Worker ${removed.id} removed.`;
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }
</script>

<div class="diff-pane">
  <header class="pane-head">
    <div class="head-top">
      <div class="worker-ident">
        <span class="worker-id">worker {diffData?.worker.id ?? workerId}</span>
        {#if diffData?.worker.slug}
          <span class="worker-slug">{diffData.worker.slug}</span>
        {/if}
        {#if diffData}
          <span class="state-pill state-{diffData.worker.state}">{diffData.worker.state}</span>
          {#if diffData.worker.external}
            <span class="meta-pill">external</span>
          {/if}
        {/if}
      </div>

      <div class="head-actions">
        {#if diffData && diffData.worker.state === 'active'}
          <button
            type="button"
            class="act ok"
            disabled={busy || !mergeEligibility.allowed}
            title={mergeEligibility.allowed
              ? 'Approve and merge worker branch into base'
              : mergeEligibility.reason}
            onclick={openMergeForm}
          >
            ✓ Approve &amp; Merge
          </button>
        {/if}
        {#if diffData && diffData.worker.state !== 'removed'}
          <button
            type="button"
            class="act danger"
            disabled={busy}
            onclick={openRemoveConfirm}
          >
            ✕ Remove
          </button>
        {/if}
        <button
          type="button"
          class="act"
          disabled={loading || busy}
          onclick={() => void loadDiff()}
          title="Refresh diff"
        >
          ↻
        </button>
      </div>
    </div>

    {#if diffData}
      <div class="meta-bar">
        <span class="branch-spec">
          {diffData.worker.branch || '—'} ← {diffData.worker.base || '—'}
        </span>
        {#if diffData.from || diffData.to}
          <span class="dim">({diffData.from.slice(0, 8)}..{diffData.to.slice(0, 8)})</span>
        {/if}
        {#if diffData.worker.ahead > 0}
          <span class="badge-ahead">↑{diffData.worker.ahead} ahead</span>
        {/if}
        {#if diffData.worker.behind > 0}
          <span class="badge-behind">↓{diffData.worker.behind} behind</span>
        {/if}
        {#if diffData.worker.dirty > 0}
          <span class="badge-dirty">~{diffData.worker.dirty} dirty</span>
        {/if}
        {#if diffData.worker.worktreeState && diffData.worker.worktreeState !== 'ok'}
          <span class="badge-warn">wt: {diffData.worker.worktreeState}</span>
        {/if}
        {#if diffData.worker.skills.length > 0}
          <span class="dim">skills: {diffData.worker.skills.join(', ')}</span>
        {/if}
        {#if linkedItem && onOpenLedgerItem}
          <button
            type="button"
            class="item-link"
            onclick={() => onOpenLedgerItem(repoPath, linkedItem.agent, linkedItem.itemId)}
            title="Open linked ledger item"
          >
            item #{formatLedgerId(linkedItem.itemId)} ({linkedItem.agent})
          </button>
        {:else if diffData.worker.item}
          <span class="dim">item: {diffData.worker.item}</span>
        {/if}
      </div>
    {/if}

    {#if gitPolicy}
      <div class="policy-bar">
        <span class="policy-label">git.md:</span>
        <span>worker merge = <strong>{gitPolicy.workerMerge}</strong></span>
        {#if gitPolicy.conventional}
          <span>·</span>
          <span class="policy-conv">Conventional Commits required</span>
        {/if}
        {#if !gitPolicy.exists}
          <span class="dim">(default policy; no git.md)</span>
        {/if}
      </div>
    {/if}

    {#if showMergeForm && diffData}
      <form class="merge-form" onsubmit={handleMergeSubmit}>
        <label class="merge-label">
          <span>
            Merge message {requiresConventional ? '(required: type(scope): summary)' : '(optional)'}:
          </span>
          <input
            type="text"
            bind:value={mergeMessage}
            placeholder={requiresConventional
              ? `feat(${diffData.worker.slug}): summary`
              : `Merge worker ${diffData.worker.id} (${diffData.worker.slug}) into ${diffData.worker.base}`}
            disabled={busy}
            required={requiresConventional}
          />
        </label>
        <div class="form-btns">
          <button
            type="submit"
            class="act ok"
            disabled={busy || !mergeMessageValid}
          >
            {busy ? 'Merging…' : 'Confirm Merge'}
          </button>
          <button type="button" class="act" onclick={() => (showMergeForm = false)}>
            Cancel
          </button>
        </div>
      </form>
    {/if}

    {#if showRemoveConfirm && diffData}
      <div class="remove-bar">
        <span>Remove worker {diffData.worker.id} ({diffData.worker.slug})?</span>
        <label class="chk">
          <input type="checkbox" bind:checked={removeForce} disabled={busy} />
          <span>force (drop uncommitted/unmerged work)</span>
        </label>
        {#if diffData.worker.external}
          <label class="chk">
            <input type="checkbox" bind:checked={removePurge} disabled={busy} />
            <span>purge external worktree &amp; branch</span>
          </label>
        {/if}
        <div class="form-btns">
          <button type="button" class="act danger" disabled={busy} onclick={() => void handleRemoveConfirm()}>
            {busy ? 'Removing…' : 'Confirm Remove'}
          </button>
          <button type="button" class="act" onclick={() => (showRemoveConfirm = false)}>
            Cancel
          </button>
        </div>
      </div>
    {/if}
  </header>

  {#if conflictFiles.length > 0}
    <div class="conflict-banner" role="alert">
      <div class="conflict-head">
        <strong>[conflict] Merge aborted cleanly — {conflictFiles.length} conflicting file{conflictFiles.length === 1 ? '' : 's'}:</strong>
        <button type="button" class="act" onclick={() => (conflictFiles = [])}>dismiss</button>
      </div>
      <ul class="conflict-list">
        {#each conflictFiles as file (file)}
          <li>{file}</li>
        {/each}
      </ul>
    </div>
  {/if}

  {#if error}
    <div class="err-banner" role="alert">
      <span>[err] {error}</span>
      <button type="button" class="act" onclick={() => (error = null)}>dismiss</button>
    </div>
  {/if}

  {#if notice}
    <div class="ok-banner" role="status">
      <span>[ok] {notice}</span>
      <button type="button" class="act" onclick={() => (notice = null)}>dismiss</button>
    </div>
  {/if}

  {#if loading && !diffData}
    <div class="state-msg">Loading worker diff…</div>
  {:else if diffData}
    {#if diffData.truncated || diffData.filesTruncated || diffData.workingTree.truncated}
      <div class="warn-banner">
        Diff output capped ({formatBytes(diffData.diffBytes)})
        {#if diffData.filesTruncated} · file list truncated{/if}
        {#if diffData.workingTree.truncated} · working tree diff truncated{/if}
      </div>
    {/if}

    <div class="diff-body">
      <!-- File Stat Strip -->
      <section class="files-panel" aria-label="Changed files">
        <div class="files-head">
          <span>
            FILES ({diffData.files.length})
            <span class="stat-add">+{totalAdditions}</span>
            <span class="stat-del">-{totalDeletions}</span>
          </span>
          {#if selectedFilePath}
            <button type="button" class="act" onclick={() => (selectedFilePath = null)}>
              show all
            </button>
          {/if}
        </div>
        {#if diffData.files.length === 0}
          <div class="muted-small">No committed file changes between base and branch.</div>
        {:else}
          <ul class="file-list">
            {#each diffData.files as f (f.path)}
              {@const active = selectedFilePath === f.path}
              <li>
                <button
                  type="button"
                  class="file-row"
                  class:active
                  onclick={() => (selectedFilePath = active ? null : f.path)}
                >
                  <span class="file-status status-{f.status}">{f.status}</span>
                  <span class="file-path truncate" title={f.oldPath ? `${f.oldPath} → ${f.path}` : f.path}>
                    {f.oldPath ? `${f.oldPath} → ${f.path}` : f.path}
                  </span>
                  <span class="file-stats">
                    {#if f.binary}
                      <span class="dim">bin</span>
                    {:else}
                      <span class="stat-add">+{f.additions}</span>
                      <span class="stat-del">-{f.deletions}</span>
                    {/if}
                  </span>
                </button>
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <!-- Unified Diff Viewer -->
      <section class="patch-scroll" aria-label="Unified diff">
        {#if visibleParsedFiles.length === 0 && !diffData.diff.trim()}
          <div class="state-msg">No committed patch lines to display.</div>
        {:else}
          {#each visibleParsedFiles as file (file.path)}
            <article class="diff-file">
              <div class="diff-file-head">
                <span class="diff-file-path">
                  {file.oldPath ? `${file.oldPath} → ${file.path}` : file.path}
                </span>
                <span class="diff-file-counts">
                  {#if file.binary}
                    <span class="dim">binary</span>
                  {:else}
                    <span class="stat-add">+{file.additions}</span>
                    <span class="stat-del">-{file.deletions}</span>
                  {/if}
                </span>
              </div>

              {#if file.binary}
                <div class="diff-binary">Binary file differs.</div>
              {:else if file.hunks.length === 0}
                <div class="diff-meta-block">
                  {#each file.headers as hdr, i (i)}
                    <div class="diff-line kind-meta">{hdr}</div>
                  {/each}
                </div>
              {:else}
                <div class="diff-lines">
                  {#each file.hunks as hunk, hIdx (hIdx)}
                    <div class="diff-line kind-hunk">
                      <span class="ln"></span>
                      <span class="ln"></span>
                      <span class="code">{hunk.header}</span>
                    </div>
                    {#each hunk.lines as line, lIdx (lIdx)}
                      <div class="diff-line kind-{line.kind}">
                        <span class="ln">{line.oldLine ?? ''}</span>
                        <span class="ln">{line.newLine ?? ''}</span>
                        <span class="code">{line.text}</span>
                      </div>
                    {/each}
                  {/each}
                </div>
              {/if}
            </article>
          {/each}
        {/if}

        <!-- Uncommitted Working Tree Section -->
        {#if diffData.workingTree.files.length > 0 || diffData.workingTree.diff.trim()}
          <section class="wt-section" aria-label="Uncommitted working tree changes">
            <div class="wt-head">
              UNCOMMITTED WORKING TREE ({diffData.workingTree.files.length} file{diffData.workingTree.files.length === 1 ? '' : 's'})
            </div>
            {#if diffData.workingTree.files.length > 0}
              <ul class="wt-files">
                {#each diffData.workingTree.files as wf (wf.path)}
                  <li>
                    <span class="wt-status">{wf.status || '?'}</span>
                    <span>{wf.path}</span>
                  </li>
                {/each}
              </ul>
            {/if}
            {#each parsedWorkingTree as file (file.path)}
              <article class="diff-file">
                <div class="diff-file-head">
                  <span class="diff-file-path">{file.path}</span>
                  <span class="dim">working tree</span>
                </div>
                <div class="diff-lines">
                  {#each file.hunks as hunk, hIdx (hIdx)}
                    <div class="diff-line kind-hunk">
                      <span class="ln"></span>
                      <span class="ln"></span>
                      <span class="code">{hunk.header}</span>
                    </div>
                    {#each hunk.lines as line, lIdx (lIdx)}
                      <div class="diff-line kind-{line.kind}">
                        <span class="ln">{line.oldLine ?? ''}</span>
                        <span class="ln">{line.newLine ?? ''}</span>
                        <span class="code">{line.text}</span>
                      </div>
                    {/each}
                  {/each}
                </div>
              </article>
            {/each}
          </section>
        {/if}
      </section>
    </div>
  {:else}
    <div class="state-msg">Worker diff unavailable.</div>
  {/if}
</div>

<style>
  .diff-pane {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
  }

  .pane-head {
    display: flex;
    flex-direction: column;
    gap: 5px;
    padding: 8px 12px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .head-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .worker-ident {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .worker-id {
    color: var(--accent);
    font-weight: 600;
  }

  .worker-slug {
    color: var(--fg);
    font-weight: 600;
  }

  .state-pill,
  .meta-pill {
    font-size: 11px;
    padding: 0 6px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
  }

  .state-pill.state-active {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 50%, transparent);
  }

  .state-pill.state-merged {
    color: var(--accent);
    border-color: var(--accent);
  }

  .state-pill.state-removed {
    color: var(--fg-dim);
  }

  .head-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .act {
    padding: 2px 7px;
    font-size: 11px;
  }

  .act.ok:hover:not(:disabled) {
    border-color: var(--ok);
    color: var(--ok);
  }

  .act.danger:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .meta-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    font-size: 11px;
  }

  .branch-spec {
    color: var(--fg);
  }

  .dim {
    color: var(--fg-dim);
  }

  .badge-ahead {
    color: var(--ok);
  }

  .badge-behind {
    color: var(--warn);
  }

  .badge-dirty {
    color: var(--warn);
    font-weight: 600;
  }

  .badge-warn {
    color: var(--err);
  }

  .item-link {
    padding: 0 6px;
    font-size: 11px;
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
  }

  .policy-bar {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    font-size: 11px;
    color: var(--fg-muted);
    padding: 3px 6px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .policy-label {
    color: var(--fg-dim);
  }

  .policy-conv {
    color: var(--warn);
  }

  .merge-form,
  .remove-bar {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 6px 8px;
    border: 1px solid var(--border-strong);
    background: var(--bg);
    font-size: 12px;
  }

  .merge-label {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 11px;
    color: var(--fg-muted);
  }

  .merge-label input {
    width: 100%;
    font-size: 12px;
  }

  .chk {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 11px;
    color: var(--fg-muted);
  }

  .form-btns {
    display: flex;
    gap: 6px;
  }

  .conflict-banner {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 8px 12px;
    border-bottom: 1px solid var(--err);
    background: color-mix(in srgb, var(--err) 12%, transparent);
    color: var(--err);
    font-size: 12px;
    flex-shrink: 0;
  }

  .conflict-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .conflict-list {
    margin: 0;
    padding-left: 18px;
    color: var(--fg);
    font-size: 12px;
  }

  .err-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 12px;
    border-bottom: 1px solid var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    color: var(--err);
    font-size: 12px;
    flex-shrink: 0;
  }

  .ok-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 12px;
    border-bottom: 1px solid var(--ok);
    background: color-mix(in srgb, var(--ok) 8%, transparent);
    color: var(--ok);
    font-size: 12px;
    flex-shrink: 0;
  }

  .warn-banner {
    padding: 4px 12px;
    border-bottom: 1px solid var(--warn);
    background: color-mix(in srgb, var(--warn) 10%, transparent);
    color: var(--warn);
    font-size: 11px;
    flex-shrink: 0;
  }

  .diff-body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .files-panel {
    border-bottom: 1px solid var(--border);
    background: color-mix(in srgb, var(--bg-elevated) 55%, transparent);
    max-height: 150px;
    overflow-y: auto;
    padding: 6px 10px;
    flex-shrink: 0;
  }

  .files-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-size: 11px;
    color: var(--fg-muted);
    margin-bottom: 4px;
    gap: 8px;
  }

  .file-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .file-row {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 2px 6px;
    border: 1px solid transparent;
    background: transparent;
    text-align: left;
    font-size: 11px;
  }

  .file-row:hover {
    background: var(--bg-hover);
  }

  .file-row.active {
    border-color: var(--accent);
    background: var(--bg-hover);
  }

  .file-status {
    width: 14px;
    font-weight: 600;
    flex-shrink: 0;
  }

  .file-status.status-A {
    color: var(--ok);
  }

  .file-status.status-D {
    color: var(--err);
  }

  .file-status.status-M,
  .file-status.status-R,
  .file-status.status-C,
  .file-status.status-T {
    color: var(--accent);
  }

  .file-path {
    flex: 1;
    min-width: 0;
  }

  .file-stats {
    display: flex;
    gap: 5px;
    flex-shrink: 0;
  }

  .stat-add {
    color: var(--ok);
  }

  .stat-del {
    color: var(--err);
  }

  .patch-scroll {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .diff-file {
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .diff-file-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    font-size: 11px;
  }

  .diff-file-path {
    color: var(--fg);
    font-weight: 600;
    word-break: break-all;
  }

  .diff-file-counts {
    display: flex;
    gap: 6px;
    flex-shrink: 0;
  }

  .diff-binary,
  .diff-meta-block {
    padding: 6px 8px;
    font-size: 11px;
    color: var(--fg-muted);
  }

  .diff-lines {
    overflow-x: auto;
    font-family: var(--font-mono);
    font-size: 12px;
    line-height: 1.45;
  }

  .diff-line {
    display: grid;
    grid-template-columns: 42px 42px minmax(0, 1fr);
    min-width: max-content;
  }

  .ln {
    padding: 0 6px;
    text-align: right;
    color: var(--fg-dim);
    user-select: none;
    border-right: 1px solid color-mix(in srgb, var(--border) 50%, transparent);
    font-size: 11px;
  }

  .code {
    padding: 0 8px;
    white-space: pre;
  }

  .diff-line.kind-add {
    background: color-mix(in srgb, var(--syn-add) 14%, transparent);
    color: var(--syn-add);
  }

  .diff-line.kind-del {
    background: color-mix(in srgb, var(--syn-del) 14%, transparent);
    color: var(--syn-del);
  }

  .diff-line.kind-hunk {
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    color: var(--accent);
  }

  .diff-line.kind-meta {
    color: var(--fg-dim);
  }

  .wt-section {
    display: flex;
    flex-direction: column;
    gap: 6px;
    border-top: 1px dashed var(--warn);
    padding-top: 8px;
  }

  .wt-head {
    font-size: 11px;
    color: var(--warn);
    letter-spacing: 0.05em;
  }

  .wt-files {
    list-style: none;
    margin: 0;
    padding: 4px 8px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    font-size: 11px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .wt-status {
    color: var(--warn);
    margin-right: 6px;
    font-weight: 600;
  }

  .state-msg {
    padding: 16px 12px;
    color: var(--fg-dim);
    font-size: 12px;
  }

  .muted-small {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
