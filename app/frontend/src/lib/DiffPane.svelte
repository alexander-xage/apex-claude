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
  import { formatBytes, parseUnifiedDiff, type ParsedDiffLine } from './diff';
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
  let noticeTimer: ReturnType<typeof setTimeout> | null = null;
  let conflictFiles = $state<string[]>([]);

  function clearNotice(): void {
    notice = null;
    if (noticeTimer) {
      clearTimeout(noticeTimer);
      noticeTimer = null;
    }
  }

  function showNotice(msg: string): void {
    notice = msg;
    if (noticeTimer) clearTimeout(noticeTimer);
    noticeTimer = setTimeout(() => {
      if (notice === msg) notice = null;
      noticeTimer = null;
    }, 4000);
  }

  $effect(() => {
    return () => {
      if (noticeTimer) {
        clearTimeout(noticeTimer);
        noticeTimer = null;
      }
    };
  });

  // File filter (null = show all files)
  let selectedFilePath = $state<string | null>(null);
  let diffViewMode = $state<'unified' | 'split'>('unified');

  interface SplitDiffRow {
    kind: 'pair' | 'meta';
    left: ParsedDiffLine | null;
    right: ParsedDiffLine | null;
    metaText?: string;
  }

  function buildSplitRows(lines: ParsedDiffLine[]): SplitDiffRow[] {
    const rows: SplitDiffRow[] = [];
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (line.kind === 'del' || line.kind === 'add') {
        const dels: ParsedDiffLine[] = [];
        const adds: ParsedDiffLine[] = [];
        while (i < lines.length && lines[i].kind === 'del') {
          dels.push(lines[i]);
          i += 1;
        }
        while (i < lines.length && lines[i].kind === 'add') {
          adds.push(lines[i]);
          i += 1;
        }
        const maxLen = Math.max(dels.length, adds.length);
        for (let k = 0; k < maxLen; k += 1) {
          rows.push({
            kind: 'pair',
            left: dels[k] ?? null,
            right: adds[k] ?? null,
          });
        }
        continue;
      }
      if (line.kind === 'meta') {
        rows.push({ kind: 'meta', left: null, right: null, metaText: line.text });
      } else {
        rows.push({ kind: 'pair', left: line, right: line });
      }
      i += 1;
    }
    return rows;
  }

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
      clearNotice();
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
    clearNotice();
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
    clearNotice();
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
        showNotice(
          res.mergedSha
            ? `Merged into ${diffData.worker.base} (${res.mergedSha.slice(0, 8)}).`
            : `Merged into ${diffData.worker.base}.`,
        );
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
    clearNotice();
    try {
      const removed = await client.removeWorker({
        repoPath,
        id: diffData.worker.id,
        force: removeForce,
        purge: removePurge,
      });
      diffData = { ...diffData, worker: removed };
      showRemoveConfirm = false;
      showNotice(`Worker ${removed.id} removed.`);
    } catch (err) {
      error = parseApexError(err).message;
    } finally {
      busy = false;
    }
  }
</script>

<div class="diff-pane" data-slot="diff-pane">
  <header class="pane-head" data-slot="diff-header">
    <div class="head-top">
      <div class="worker-ident">
        <span class="worker-id" translate="no">w{diffData?.worker.id ?? workerId}</span>
        {#if diffData?.worker.slug}
          <span class="worker-slug truncate" title={diffData.worker.slug}>{diffData.worker.slug}</span>
        {/if}
        {#if diffData}
          <span class="state-pill state-{diffData.worker.state}" data-state={diffData.worker.state}>
            <span class="state-dot" aria-hidden="true"></span>
            {diffData.worker.state}
          </span>
          {#if diffData.worker.external}
            <span class="meta-pill">External</span>
          {/if}
        {/if}
      </div>

      <div class="head-actions">
        <div class="view-toggle" role="radiogroup" aria-label="Diff view layout">
          <button
            type="button"
            role="radio"
            aria-checked={diffViewMode === 'unified'}
            class="toggle-seg"
            class:active={diffViewMode === 'unified'}
            onclick={() => (diffViewMode = 'unified')}
          >
            Unified
          </button>
          <button
            type="button"
            role="radio"
            aria-checked={diffViewMode === 'split'}
            class="toggle-seg"
            class:active={diffViewMode === 'split'}
            onclick={() => (diffViewMode = 'split')}
          >
            Split
          </button>
        </div>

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
            <svg
              class="btn-icon"
              viewBox="0 0 16 16"
              width="13"
              height="13"
              fill="none"
              stroke="currentColor"
              stroke-width="1.7"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M3.25 8.5 6.5 11.75 12.75 4.5" />
            </svg>
            <span>Approve &amp; Merge</span>
          </button>
        {/if}
        {#if diffData && diffData.worker.state !== 'removed'}
          <button
            type="button"
            class="act danger"
            disabled={busy}
            onclick={openRemoveConfirm}
          >
            Remove
          </button>
        {/if}
        <button
          type="button"
          class="act icon-only"
          disabled={loading || busy}
          onclick={() => void loadDiff()}
          title="Refresh diff"
          aria-label="Refresh diff"
        >
          <svg
            class="btn-icon"
            class:spinning={loading}
            viewBox="0 0 16 16"
            width="13"
            height="13"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.65" />
            <path d="M13.5 2.75v2.75h-2.75" />
          </svg>
        </button>
      </div>
    </div>

    {#if diffData || gitPolicy}
      <div class="meta-bar">
        {#if diffData}
          <span class="branch-spec" translate="no">
            {diffData.worker.branch || '—'} ← {diffData.worker.base || '—'}
          </span>
          {#if diffData.from || diffData.to}
            <span class="sha-range" translate="no">
              {diffData.from.slice(0, 8)}..{diffData.to.slice(0, 8)}
            </span>
          {/if}
          {#if diffData.worker.ahead > 0}
            <span class="metric-pill tone-ok">↑{diffData.worker.ahead} ahead</span>
          {/if}
          {#if diffData.worker.behind > 0}
            <span class="metric-pill tone-warn">↓{diffData.worker.behind} behind</span>
          {/if}
          {#if diffData.worker.dirty > 0}
            <span class="metric-pill tone-warn">~{diffData.worker.dirty} dirty</span>
          {/if}
          {#if diffData.worker.worktreeState && diffData.worker.worktreeState !== 'ok'}
            <span class="metric-pill tone-err">wt: {diffData.worker.worktreeState}</span>
          {/if}
          {#if diffData.worker.skills.length > 0}
            <span class="dim">Skills: {diffData.worker.skills.join(', ')}</span>
          {/if}
          {#if linkedItem && onOpenLedgerItem}
            <button
              type="button"
              class="item-link"
              onclick={() => onOpenLedgerItem(repoPath, linkedItem.agent, linkedItem.itemId)}
              title="Open linked ledger item"
            >
              #{formatLedgerId(linkedItem.itemId)} · {linkedItem.agent}
            </button>
          {:else if diffData.worker.item}
            <span class="dim" translate="no">item: {diffData.worker.item}</span>
          {/if}
        {/if}

        {#if gitPolicy}
          <span class="policy-inline">
            <span class="policy-key" translate="no">git.md</span>
            <span>merge: <strong>{gitPolicy.workerMerge}</strong></span>
            {#if gitPolicy.conventional}
              <span class="policy-sep" aria-hidden="true">·</span>
              <span class="policy-conv">Conventional Commits</span>
            {/if}
            {#if !gitPolicy.exists}
              <span class="dim">(default)</span>
            {/if}
          </span>
        {/if}
      </div>
    {/if}

    {#if showMergeForm && diffData}
      <form class="merge-form" onsubmit={handleMergeSubmit}>
        <label class="merge-label">
          <span>
            Merge message {requiresConventional ? '(required: type(scope): summary)' : '(optional)'}
          </span>
          <input
            type="text"
            name="merge-message"
            autocomplete="off"
            spellcheck="false"
            bind:value={mergeMessage}
            placeholder={requiresConventional
              ? `feat(${diffData.worker.slug}): summary…`
              : `Merge worker ${diffData.worker.id} (${diffData.worker.slug}) into ${diffData.worker.base}…`}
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
        <div class="remove-title">Remove worker {diffData.worker.id} ({diffData.worker.slug})?</div>
        <div class="remove-checks">
          <label class="chk">
            <input type="checkbox" bind:checked={removeForce} disabled={busy} />
            <span>Force (drop uncommitted/unmerged work)</span>
          </label>
          {#if diffData.worker.external}
            <label class="chk">
              <input type="checkbox" bind:checked={removePurge} disabled={busy} />
              <span>Purge external worktree &amp; branch</span>
            </label>
          {/if}
        </div>
        <div class="form-btns">
          <button
            type="button"
            class="act danger-solid"
            disabled={busy}
            onclick={() => void handleRemoveConfirm()}
          >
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
        <div class="conflict-title-wrap">
          <span class="banner-pill tone-err">Conflict</span>
          <span>
            Merge aborted cleanly — {conflictFiles.length} conflicting
            {conflictFiles.length === 1 ? 'file' : 'files'}
          </span>
        </div>
        <button type="button" class="act" onclick={() => (conflictFiles = [])}>Dismiss</button>
      </div>
      <ul class="conflict-list">
        {#each conflictFiles as file (file)}
          <li translate="no">{file}</li>
        {/each}
      </ul>
    </div>
  {/if}

  {#if error}
    <div class="err-banner" role="alert">
      <div class="banner-msg">
        <span class="banner-pill tone-err">Error</span>
        <span>{error}</span>
      </div>
      <button type="button" class="act" onclick={() => (error = null)}>Dismiss</button>
    </div>
  {/if}

  {#if notice}
    <div class="ok-banner" role="status" aria-live="polite">
      <div class="banner-msg">
        <span class="banner-pill tone-ok">Done</span>
        <span class="truncate">{notice}</span>
      </div>
      <button
        type="button"
        class="toast-dismiss"
        aria-label="Dismiss notice"
        onclick={clearNotice}
      >
        ×
      </button>
    </div>
  {/if}

  {#snippet hunkBlock(hunks: typeof visibleParsedFiles[number]['hunks'])}
    <div class="diff-lines" class:split={diffViewMode === 'split'}>
      {#each hunks as hunk, hIdx (hIdx)}
        <div class="diff-line kind-hunk">
          {#if diffViewMode === 'split'}
            <span class="ln hunk-ln"></span>
            <span class="code hunk-code" style="grid-column: 2 / -1;">{hunk.header}</span>
          {:else}
            <span class="ln hunk-ln"></span>
            <span class="ln hunk-ln"></span>
            <span class="code hunk-code">{hunk.header}</span>
          {/if}
        </div>
        {#if diffViewMode === 'unified'}
          {#each hunk.lines as line, lIdx (lIdx)}
            <div class="diff-line kind-{line.kind}">
              <span class="ln">{line.oldLine ?? ''}</span>
              <span class="ln">{line.newLine ?? ''}</span>
              <span class="code">{line.text}</span>
            </div>
          {/each}
        {:else}
          {#each buildSplitRows(hunk.lines) as row, rIdx (rIdx)}
            {#if row.kind === 'meta'}
              <div class="diff-line kind-meta split-meta">
                <span class="ln"></span>
                <span class="code" style="grid-column: 2 / -1;">{row.metaText}</span>
              </div>
            {:else}
              <div class="diff-split-row">
                <div class="split-cell kind-{row.left?.kind ?? 'empty'}">
                  <span class="ln">{row.left?.oldLine ?? ''}</span>
                  <span class="code">{row.left?.text ?? ''}</span>
                </div>
                <div class="split-cell split-right kind-{row.right?.kind ?? 'empty'}">
                  <span class="ln">{row.right?.newLine ?? ''}</span>
                  <span class="code">{row.right?.text ?? ''}</span>
                </div>
              </div>
            {/if}
          {/each}
        {/if}
      {/each}
    </div>
  {/snippet}

  {#if loading && !diffData}
    <div class="state-msg">Loading worker diff…</div>
  {:else if diffData}
    {#if diffData.truncated || diffData.filesTruncated || diffData.workingTree.truncated}
      <div class="warn-banner" role="status" aria-live="polite">
        Diff output capped ({formatBytes(diffData.diffBytes)})
        {#if diffData.filesTruncated} · file list truncated{/if}
        {#if diffData.workingTree.truncated} · working tree diff truncated{/if}
      </div>
    {/if}

    <div class="diff-body">
      <!-- Slim File Stat Rail -->
      <aside class="files-panel" aria-label="Changed files">
        <div class="files-head">
          <div class="files-head-meta">
            <span class="files-title">Changed Files</span>
            <span class="files-count">{diffData.files.length}</span>
          </div>
          <div class="files-head-right">
            <span class="stat-pill stat-add">+{totalAdditions}</span>
            <span class="stat-pill stat-del">-{totalDeletions}</span>
            {#if selectedFilePath}
              <button type="button" class="clear-filter-btn" onclick={() => (selectedFilePath = null)}>
                All
              </button>
            {/if}
          </div>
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
                  data-state={active ? 'active' : 'inactive'}
                  onclick={() => (selectedFilePath = active ? null : f.path)}
                >
                  <span class="file-status status-{f.status}" aria-label={`Status ${f.status}`}>
                    {f.status}
                  </span>
                  <span
                    class="file-path truncate"
                    title={f.oldPath ? `${f.oldPath} → ${f.path}` : f.path}
                    translate="no"
                  >
                    {f.oldPath ? `${f.oldPath} → ${f.path}` : f.path}
                  </span>
                  <span class="file-stats">
                    {#if f.binary}
                      <span class="stat-pill stat-bin">bin</span>
                    {:else}
                      {#if f.additions > 0}
                        <span class="stat-pill stat-add">+{f.additions}</span>
                      {/if}
                      {#if f.deletions > 0}
                        <span class="stat-pill stat-del">-{f.deletions}</span>
                      {/if}
                    {/if}
                  </span>
                </button>
              </li>
            {/each}
          </ul>
        {/if}
      </aside>

      <!-- Diff Patch Viewer -->
      <section class="patch-scroll" aria-label={diffViewMode === 'split' ? 'Split diff' : 'Unified diff'}>
        {#if visibleParsedFiles.length === 0 && !diffData.diff.trim()}
          <div class="state-msg">No committed patch lines to display.</div>
        {:else}
          {#each visibleParsedFiles as file (file.path)}
            <article class="diff-file">
              <div class="diff-file-head">
                <span class="diff-file-path truncate" title={file.oldPath ? `${file.oldPath} → ${file.path}` : file.path} translate="no">
                  {file.oldPath ? `${file.oldPath} → ${file.path}` : file.path}
                </span>
                <span class="diff-file-counts">
                  {#if file.binary}
                    <span class="stat-pill stat-bin">binary</span>
                  {:else}
                    <span class="stat-pill stat-add">+{file.additions}</span>
                    <span class="stat-pill stat-del">-{file.deletions}</span>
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
                {@render hunkBlock(file.hunks)}
              {/if}
            </article>
          {/each}
        {/if}

        <!-- Uncommitted Working Tree Section -->
        {#if diffData.workingTree.files.length > 0 || diffData.workingTree.diff.trim()}
          <section class="wt-section" aria-label="Uncommitted working tree changes">
            <div class="wt-head">
              <span class="wt-pill">Uncommitted Working Tree</span>
              <span class="wt-count">
                {diffData.workingTree.files.length}
                {diffData.workingTree.files.length === 1 ? 'file' : 'files'}
              </span>
            </div>
            {#if diffData.workingTree.files.length > 0}
              <ul class="wt-files">
                {#each diffData.workingTree.files as wf (wf.path)}
                  <li>
                    <span class="wt-status" translate="no">{wf.status || '?'}</span>
                    <span class="truncate" translate="no">{wf.path}</span>
                  </li>
                {/each}
              </ul>
            {/if}
            {#each parsedWorkingTree as file (file.path)}
              <article class="diff-file">
                <div class="diff-file-head">
                  <span class="diff-file-path truncate" translate="no">{file.path}</span>
                  <span class="meta-pill">Working tree</span>
                </div>
                {@render hunkBlock(file.hunks)}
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
    position: relative;
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
  }

  .pane-head {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 14px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
    min-width: 0;
  }

  .head-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
    min-width: 0;
  }

  .worker-ident {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1 1 180px;
  }

  .worker-id {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
    font-weight: 600;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    padding: 2px 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .worker-slug {
    color: var(--fg);
    font-size: 13.5px;
    font-weight: 600;
    min-width: 0;
  }

  .state-pill,
  .meta-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    flex-shrink: 0;
    text-transform: capitalize;
  }

  .state-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--fg-dim);
  }

  .state-pill.state-active {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .state-pill.state-active .state-dot {
    background: var(--ok);
  }

  .state-pill.state-merged {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .state-pill.state-merged .state-dot {
    background: var(--accent);
  }

  .state-pill.state-removed {
    color: var(--fg-dim);
  }

  .head-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    flex-shrink: 0;
  }

  /* Segmented Split / Unified Pill */
  .view-toggle {
    display: inline-flex;
    align-items: center;
    padding: 2px;
    gap: 2px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .toggle-seg {
    padding: 3px 9px;
    font-size: 11.5px;
    font-weight: 500;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .toggle-seg:hover {
    color: var(--fg);
  }

  .toggle-seg.active {
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg);
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .act {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 4px 10px;
    font-size: 12px;
    font-weight: 500;
    line-height: 1.3;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .act.icon-only {
    padding: 5px;
    width: 28px;
    height: 28px;
    justify-content: center;
    background: transparent;
    border-color: transparent;
  }

  .act:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border);
    color: var(--fg);
  }

  .act.ok {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-color: color-mix(in srgb, var(--ok) 35%, transparent);
  }

  .act.ok:hover:not(:disabled) {
    background: color-mix(in srgb, var(--ok) 20%, transparent);
    border-color: color-mix(in srgb, var(--ok) 55%, transparent);
    color: var(--ok);
  }

  .act.danger {
    background: transparent;
    border-color: transparent;
    color: var(--fg-muted);
  }

  .act.danger:hover:not(:disabled) {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 35%, transparent);
    color: var(--err);
  }

  .act.danger-solid {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 40%, transparent);
  }

  .act.danger-solid:hover:not(:disabled) {
    background: color-mix(in srgb, var(--err) 22%, transparent);
    border-color: var(--err);
  }

  .act:focus-visible,
  .toggle-seg:focus-visible,
  .item-link:focus-visible,
  .file-row:focus-visible,
  .clear-filter-btn:focus-visible,
  .toast-dismiss:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -1px;
  }

  .btn-icon {
    flex-shrink: 0;
  }

  .btn-icon.spinning {
    animation: diff-spin 0.9s linear infinite;
  }

  @keyframes diff-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  .meta-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    font-size: 11.5px;
    color: var(--fg-muted);
    min-width: 0;
  }

  .branch-spec {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    padding: 2px 8px;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .sha-range {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
    color: var(--fg-dim);
  }

  .dim {
    color: var(--fg-dim);
  }

  .metric-pill {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
  }

  .metric-pill.tone-ok {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .metric-pill.tone-warn {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .metric-pill.tone-err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .item-link {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    padding: 2px 8px;
    font-size: 11px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .item-link:hover {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
  }

  .policy-inline {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    margin-left: auto;
    font-size: 11px;
    color: var(--fg-muted);
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .policy-key {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
  }

  .policy-sep {
    color: var(--fg-dim);
  }

  .policy-conv {
    color: var(--warn);
    font-weight: 500;
  }

  .merge-form,
  .remove-bar {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border);
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
    font-size: 12.5px;
  }

  .remove-title {
    font-weight: 600;
    color: var(--fg);
  }

  .remove-checks {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .merge-label {
    display: flex;
    flex-direction: column;
    gap: 5px;
    font-size: 11.5px;
    color: var(--fg-muted);
  }

  .merge-label input {
    width: 100%;
    font-family: var(--font-mono);
    font-size: 12px;
    padding: 6px 10px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
  }

  .merge-label input:focus-visible {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .chk input:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  .chk {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    font-size: 12px;
    color: var(--fg-muted);
    cursor: pointer;
  }

  .form-btns {
    display: flex;
    gap: 6px;
  }

  .banner-pill {
    font-size: 10.5px;
    font-weight: 600;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .banner-pill.tone-err {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 18%, transparent);
  }

  .banner-pill.tone-ok {
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 18%, transparent);
  }

  .banner-msg,
  .conflict-title-wrap {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .conflict-banner {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 9px 14px;
    border-bottom: 1px solid color-mix(in srgb, var(--err) 35%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--fg);
    font-size: 12.5px;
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
    padding-left: 20px;
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 11.5px;
  }

  .err-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 7px 14px;
    font-size: 12px;
    flex-shrink: 0;
    border-bottom: 1px solid color-mix(in srgb, var(--err) 35%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
  }

  .ok-banner {
    position: absolute;
    bottom: 14px;
    right: 14px;
    z-index: 25;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    max-width: min(460px, calc(100% - 28px));
    padding: 6px 10px 6px 10px;
    font-size: 12px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid color-mix(in srgb, var(--ok) 38%, var(--border));
    background: color-mix(in srgb, var(--ok) 14%, var(--bg-surface, var(--bg-elevated)));
    color: var(--fg);
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
    backdrop-filter: blur(10px);
    -webkit-backdrop-filter: blur(10px);
  }

  .toast-dismiss {
    border: none;
    border-radius: var(--radius-pill, 999px);
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    font-size: 14px;
    line-height: 1.2;
    padding: 1px 6px;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .toast-dismiss:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .warn-banner {
    padding: 6px 14px;
    border-bottom: 1px solid color-mix(in srgb, var(--warn) 35%, transparent);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
    font-size: 11.5px;
    flex-shrink: 0;
  }

  /* Two-column modern diff body: slim file rail + spacious patch viewer */
  .diff-body {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: row;
    overflow: hidden;
  }

  .files-panel {
    width: 256px;
    min-width: 200px;
    max-width: 34%;
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 10px 8px;
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .files-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    padding: 0 4px 6px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-wrap: wrap;
  }

  .files-head-meta {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .files-title {
    font-size: 11.5px;
    font-weight: 600;
    color: var(--fg-muted);
  }

  .files-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 6px;
    border-radius: var(--radius-pill, 999px);
  }

  .files-head-right {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .clear-filter-btn {
    padding: 1px 6px;
    font-size: 10.5px;
    font-weight: 500;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    color: var(--accent);
    cursor: pointer;
    touch-action: manipulation;
  }

  .clear-filter-btn:hover {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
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
    gap: 7px;
    padding: 5px 7px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    text-align: left;
    font-size: 12px;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .file-row:hover {
    background: var(--bg-hover);
  }

  .file-row.active {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
  }

  .file-status {
    width: 18px;
    height: 18px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-xs, 4px);
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 600;
    flex-shrink: 0;
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
  }

  .file-status.status-A {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .file-status.status-D {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .file-status.status-M,
  .file-status.status-R,
  .file-status.status-C,
  .file-status.status-T {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .file-path {
    flex: 1;
    min-width: 0;
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg);
  }

  .file-stats {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
  }

  .stat-pill {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    line-height: 1.3;
  }

  .stat-add {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .stat-del {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .stat-bin {
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .patch-scroll {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    overscroll-behavior: contain;
    padding: 12px 14px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .diff-file {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg);
    overflow: hidden;
  }

  .diff-file-head {
    position: sticky;
    top: 0;
    z-index: 2;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 7px 12px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 12px;
    min-width: 0;
  }

  .diff-file-path {
    font-family: var(--font-mono);
    font-size: 12px;
    color: var(--fg);
    font-weight: 600;
    min-width: 0;
  }

  .diff-file-counts {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .diff-binary,
  .diff-meta-block {
    padding: 10px 12px;
    font-size: 12px;
    color: var(--fg-muted);
  }

  .diff-lines {
    overflow-x: auto;
    font-family: var(--font-mono);
    font-size: 12px;
    line-height: 1.55;
    background: var(--bg-code);
  }

  .diff-line {
    display: grid;
    grid-template-columns: 44px 44px minmax(0, 1fr);
    min-width: max-content;
  }

  .diff-lines.split .diff-line.kind-hunk,
  .diff-lines.split .diff-line.split-meta {
    grid-template-columns: 44px minmax(0, 1fr);
    min-width: 100%;
  }

  .diff-split-row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    min-width: 100%;
  }

  .split-cell {
    display: grid;
    grid-template-columns: 44px minmax(0, 1fr);
    min-width: 0;
  }

  .split-cell.split-right {
    border-left: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .split-cell.kind-empty {
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .ln {
    padding: 0 8px;
    text-align: right;
    color: var(--fg-dim);
    user-select: none;
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 11px;
    font-variant-numeric: tabular-nums;
  }

  .code {
    padding: 0 10px;
    white-space: pre;
    overflow-x: visible;
  }

  .split-cell .code {
    overflow-x: hidden;
    text-overflow: clip;
  }

  /* Soft, readable GitHub/Linear-grade diff line washes */
  .diff-line.kind-add,
  .split-cell.kind-add {
    background: color-mix(in srgb, var(--syn-add) 10%, transparent);
    color: var(--fg);
  }

  .diff-line.kind-add .ln,
  .split-cell.kind-add .ln {
    background: color-mix(in srgb, var(--syn-add) 16%, transparent);
    color: var(--syn-add);
  }

  .diff-line.kind-del,
  .split-cell.kind-del {
    background: color-mix(in srgb, var(--syn-del) 10%, transparent);
    color: var(--fg);
  }

  .diff-line.kind-del .ln,
  .split-cell.kind-del .ln {
    background: color-mix(in srgb, var(--syn-del) 16%, transparent);
    color: var(--syn-del);
  }

  .diff-line.kind-hunk {
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .hunk-ln {
    background: transparent;
  }

  .hunk-code {
    color: var(--fg-muted);
    font-size: 11.5px;
    padding-top: 3px;
    padding-bottom: 3px;
  }

  .diff-line.kind-meta {
    color: var(--fg-dim);
  }

  .wt-section {
    display: flex;
    flex-direction: column;
    gap: 10px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding-top: 14px;
  }

  .wt-head {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .wt-pill {
    font-size: 11.5px;
    font-weight: 600;
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    padding: 2px 9px;
    border-radius: var(--radius-pill, 999px);
  }

  .wt-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
    color: var(--fg-dim);
  }

  .wt-files {
    list-style: none;
    margin: 0;
    padding: 6px 10px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    font-family: var(--font-mono);
    font-size: 11.5px;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .wt-files li {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .wt-status {
    color: var(--warn);
    font-weight: 600;
    flex-shrink: 0;
    width: 18px;
    text-align: center;
  }

  .state-msg {
    padding: 28px 16px;
    color: var(--fg-dim);
    font-size: 12.5px;
    text-align: center;
  }

  .muted-small {
    color: var(--fg-dim);
    font-size: 11.5px;
    padding: 6px 4px;
    line-height: 1.45;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (max-width: 760px) {
    .diff-body {
      flex-direction: column;
    }

    .files-panel {
      width: 100%;
      max-width: none;
      max-height: 168px;
      border-right: none;
      border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .btn-icon.spinning {
      animation: none;
    }

    .toggle-seg,
    .act,
    .item-link,
    .file-row,
    .toast-dismiss {
      transition: none;
    }
  }
</style>
