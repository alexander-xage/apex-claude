<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import { isNonLocalTarget } from './env';
  import HighlightedCode from './HighlightedCode.svelte';
  import type { DirEntry, DirListing, FilePreview, Workspace } from './types';

  interface Props {
    client: BackendClient;
    rootPath: string;
    initialFilePath?: string;
    workspaceId?: string;
    initialScope?: 'host' | 'guest';
    workspaces?: Workspace[];
    onLabelChange?: (label: string) => void;
  }

  let {
    client,
    rootPath,
    initialFilePath = '',
    workspaceId = '',
    initialScope,
    workspaces = [],
    onLabelChange,
  }: Props = $props();

  let currentDir = $state('');
  let listing = $state<DirListing | null>(null);
  let dirLoading = $state(false);
  let dirError = $state<string | null>(null);
  let showHidden = $state(false);
  let filterText = $state('');
  let pathDraft = $state('');
  let editingPath = $state(false);
  let selectedWorkspaceId = $state('');
  let fileScope = $state<'host' | 'guest'>('host');

  let selectedFilePath = $state('');
  let preview = $state<FilePreview | null>(null);
  let previewLoading = $state(false);
  let previewError = $state<string | null>(null);

  let wrapLines = $state(false);
  let imageZoom = $state<number | 'fit'>('fit');
  let copiedFeedback = $state<'path' | 'content' | null>(null);
  let focusedIdx = $state(-1);

  let filteredEntries = $derived.by(() => {
    const entries = listing?.entries ?? [];
    const q = filterText.trim().toLowerCase();
    if (!q) return entries;
    return entries.filter((e) => e.name.toLowerCase().includes(q));
  });

  let breadcrumbs = $derived.by(() => {
    const p = listing?.path ?? currentDir;
    if (!p) return [] as { label: string; path: string }[];
    const sep = p.includes('\\') && !p.includes('/') ? '\\' : '/';
    const parts = p.split(sep).filter(Boolean);
    const crumbs: { label: string; path: string }[] = [];
    if (sep === '/') {
      crumbs.push({ label: '/', path: '/' });
      let acc = '';
      for (const part of parts) {
        acc += `/${part}`;
        crumbs.push({ label: part, path: acc });
      }
    } else {
      let acc = '';
      for (let i = 0; i < parts.length; i++) {
        acc = i === 0 ? `${parts[i]}\\` : `${acc}${acc.endsWith('\\') ? '' : '\\'}${parts[i]}`;
        crumbs.push({ label: parts[i], path: acc });
      }
    }
    return crumbs;
  });

  let pdfBlobUrl = $state<string | null>(null);

  $effect(() => {
    const p = preview;
    if (!p || p.kind !== 'pdf' || !p.dataBase64) {
      pdfBlobUrl = null;
      return;
    }
    try {
      const bin = atob(p.dataBase64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) {
        bytes[i] = bin.charCodeAt(i);
      }
      const blob = new Blob([bytes], { type: 'application/pdf' });
      const url = URL.createObjectURL(blob);
      pdfBlobUrl = url;
      return () => {
        URL.revokeObjectURL(url);
      };
    } catch {
      pdfBlobUrl = null;
      return;
    }
  });

  let imageDataUrl = $derived.by(() => {
    if (!preview || preview.kind !== 'image' || !preview.dataBase64) return null;
    return `data:${preview.mime || 'image/png'};base64,${preview.dataBase64}`;
  });

  let textLineNumbers = $derived.by(() => {
    if (!preview || preview.kind !== 'text' || preview.text === undefined) return '';
    const count = preview.text === '' ? 1 : preview.text.split('\n').length;
    const nums = new Array<string>(count);
    for (let i = 0; i < count; i++) {
      nums[i] = String(i + 1);
    }
    return nums.join('\n');
  });

  function matchWorkspaceByPath(targetPath: string): Workspace | null {
    const norm = targetPath.trim().replace(/[\\/]+$/, '');
    if (!norm) return null;
    for (const ws of workspaces) {
      for (const r of ws.roots) {
        const nr = r.replace(/[\\/]+$/, '');
        if (norm === nr || norm.startsWith(`${nr}/`) || norm.startsWith(`${nr}\\`)) {
          return ws;
        }
      }
      for (const repo of ws.repos) {
        const nr = repo.path.replace(/[\\/]+$/, '');
        if (norm === nr || norm.startsWith(`${nr}/`) || norm.startsWith(`${nr}\\`)) {
          return ws;
        }
      }
    }
    return null;
  }

  let resolvedWorkspace = $derived.by<Workspace | null>(() => {
    const id = selectedWorkspaceId || workspaceId;
    if (id) {
      const byId = workspaces.find((w) => w.id === id);
      if (byId) return byId;
    }
    return matchWorkspaceByPath(rootPath) ?? matchWorkspaceByPath(currentDir);
  });

  let hasGuestEnv = $derived(
    Boolean(resolvedWorkspace && isNonLocalTarget(resolvedWorkspace.envTarget)),
  );

  let dirReqSeq = 0;
  let previewReqSeq = 0;

  async function loadDir(targetPath: string, scopeOverride?: 'host' | 'guest'): Promise<void> {
    const seq = ++dirReqSeq;
    dirLoading = true;
    dirError = null;
    const ws = resolvedWorkspace;
    const activeScope = scopeOverride ?? (hasGuestEnv ? fileScope : 'host');
    try {
      const res =
        ws && (hasGuestEnv || activeScope === 'guest')
          ? await client.listWorkspaceDirectory(ws.id, targetPath, showHidden, activeScope)
          : await client.listDirectory(targetPath, showHidden);
      if (seq !== dirReqSeq) return;
      listing = res;
      currentDir = res.path;
      pathDraft = res.path;
      focusedIdx = res.entries.length > 0 ? 0 : -1;
      if (!selectedFilePath) {
        const dirName = res.path.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || res.path;
        const suffix = res.envScope === 'guest' ? ' (guest)' : '';
        onLabelChange?.(`Files: ${dirName}${suffix}`);
      }
    } catch (err) {
      if (seq !== dirReqSeq) return;
      dirError = formatError(err);
    } finally {
      if (seq === dirReqSeq) {
        dirLoading = false;
      }
    }
  }

  async function openFile(filePath: string): Promise<void> {
    const seq = ++previewReqSeq;
    selectedFilePath = filePath;
    previewLoading = true;
    previewError = null;
    imageZoom = 'fit';
    const ws = resolvedWorkspace;
    const activeScope = hasGuestEnv ? fileScope : 'host';
    try {
      const res =
        ws && (hasGuestEnv || activeScope === 'guest')
          ? await client.readWorkspaceFilePreview(ws.id, filePath, activeScope)
          : await client.readFilePreview(filePath);
      if (seq !== previewReqSeq) return;
      preview = res;
      onLabelChange?.(res.name || filePath.split(/[\\/]/).pop() || 'Files');
    } catch (err) {
      if (seq !== previewReqSeq) return;
      previewError = formatError(err);
      preview = null;
    } finally {
      if (seq === previewReqSeq) {
        previewLoading = false;
      }
    }
  }

  function handleSwitchScope(nextScope: 'host' | 'guest'): void {
    if (fileScope === nextScope) return;
    fileScope = nextScope;
    listing = null;
    currentDir = '';
    pathDraft = '';
    dirError = null;
    focusedIdx = -1;
    filterText = '';
    selectedFilePath = '';
    preview = null;
    previewError = null;
    if (nextScope === 'guest') {
      void loadDir('', 'guest');
    } else {
      void loadDir(resolvedWorkspace?.roots[0] || rootPath, 'host');
    }
  }

  function reloadCurrentDir(): void {
    if (hasGuestEnv && fileScope === 'guest') {
      void loadDir(currentDir || '', 'guest');
    } else {
      void loadDir(currentDir || resolvedWorkspace?.roots[0] || rootPath, 'host');
    }
  }

  let initialized = false;
  $effect(() => {
    const startDir = rootPath;
    const startFile = initialFilePath;
    if (initialized) return;
    initialized = true;
    if (workspaceId) {
      selectedWorkspaceId = workspaceId;
    }
    const startScope: 'host' | 'guest' = initialScope === 'guest' ? 'guest' : 'host';
    fileScope = startScope;
    const effectiveStartDir = startScope === 'guest' ? '' : startDir;
    void loadDir(effectiveStartDir, startScope).then(() => {
      if (startFile) {
        void openFile(startFile);
      }
    });
  });

  function handleSelectEntry(entry: DirEntry, idx: number): void {
    focusedIdx = idx;
    if (entry.isDir) {
      filterText = '';
      void loadDir(entry.path);
    } else {
      void openFile(entry.path);
    }
  }

  function handleToggleHidden(): void {
    showHidden = !showHidden;
    reloadCurrentDir();
  }

  async function handlePickFolder(): Promise<void> {
    try {
      const picked = await client.pickFolder('Browse Folder');
      if (picked) {
        fileScope = 'host';
        filterText = '';
        void loadDir(picked, 'host');
      }
    } catch (err) {
      dirError = formatError(err);
    }
  }

  function handlePathSubmit(event: SubmitEvent): void {
    event.preventDefault();
    editingPath = false;
    const target = pathDraft.trim();
    if (target) {
      filterText = '';
      void loadDir(target);
    }
  }

  function handleListKeydown(event: KeyboardEvent): void {
    if (filteredEntries.length === 0) return;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      focusedIdx = Math.min(filteredEntries.length - 1, focusedIdx + 1);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      focusedIdx = Math.max(0, focusedIdx - 1);
    } else if (event.key === 'Enter' && focusedIdx >= 0 && focusedIdx < filteredEntries.length) {
      event.preventDefault();
      handleSelectEntry(filteredEntries[focusedIdx], focusedIdx);
    } else if (event.key === 'Backspace' && listing?.parent) {
      event.preventDefault();
      filterText = '';
      void loadDir(listing.parent);
    }
  }

  function stepZoom(delta: number): void {
    const base = imageZoom === 'fit' ? 1 : imageZoom;
    const next = Math.round(Math.max(0.25, Math.min(4, base + delta)) * 100) / 100;
    imageZoom = next;
  }

  async function copyValue(kind: 'path' | 'content', text: string): Promise<void> {
    const ok = await copyTextToClipboard(text);
    if (ok) {
      copiedFeedback = kind;
      setTimeout(() => {
        if (copiedFeedback === kind) copiedFeedback = null;
      }, 1400);
    }
  }

  function formatSize(bytes: number): string {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }

  function entryBadge(entry: DirEntry): string {
    if (entry.isDir) return 'DIR';
    if (entry.kind === 'image') return 'IMG';
    if (entry.kind === 'pdf') return 'PDF';
    if (entry.kind === 'binary') return 'BIN';
    return entry.ext ? entry.ext.slice(0, 4).toUpperCase() : 'TXT';
  }
</script>

<div class="files-pane">
  <!-- Left: Directory Browser -->
  <aside class="browser-col" aria-label="Directory browser">
    <div class="browser-toolbar">
      <button
        type="button"
        class="tool-btn"
        title="Parent directory"
        disabled={!listing?.parent}
        onclick={() => listing?.parent && void loadDir(listing.parent)}
      >
        ↑
      </button>
      <button
        type="button"
        class="tool-btn"
        title="Reset to root folder"
        onclick={() => {
          filterText = '';
          if (hasGuestEnv && fileScope === 'guest') {
            void loadDir('', 'guest');
          } else {
            void loadDir(resolvedWorkspace?.roots[0] || rootPath, 'host');
          }
        }}
      >
        ⌂
      </button>
      <button
        type="button"
        class="tool-btn"
        class:active={showHidden}
        title={showHidden ? 'Hide dotfiles' : 'Show dotfiles'}
        onclick={handleToggleHidden}
      >
        .*
      </button>
      <button
        type="button"
        class="tool-btn"
        title="Refresh directory"
        onclick={reloadCurrentDir}
      >
        ↻
      </button>
      <button
        type="button"
        class="tool-btn"
        title="Choose folder…"
        onclick={() => void handlePickFolder()}
      >
        …
      </button>
      <span class="entry-count">
        {filteredEntries.length}{listing?.truncated ? '+' : ''}
      </span>
    </div>

    {#if hasGuestEnv && resolvedWorkspace}
      <div class="scope-bar" role="radiogroup" aria-label="Filesystem scope">
        <button
          type="button"
          role="radio"
          aria-checked={fileScope === 'host'}
          class="scope-btn"
          class:active={fileScope === 'host'}
          onclick={() => handleSwitchScope('host')}
        >
          Host
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={fileScope === 'guest'}
          class="scope-btn"
          class:active={fileScope === 'guest'}
          title={`Browse guest filesystem (${resolvedWorkspace.envSummary || resolvedWorkspace.envTarget})`}
          onclick={() => handleSwitchScope('guest')}
        >
          Guest · {(resolvedWorkspace.envTarget ?? '').toUpperCase()}
        </button>
      </div>
    {/if}

    {#if workspaces.length > 0}
      <div class="ws-strip" aria-label="Workspace shortcuts">
        {#each workspaces as ws (ws.id)}
          {#if ws.roots[0]}
            <button
              type="button"
              class="ws-chip"
              class:active={resolvedWorkspace?.id === ws.id ||
                currentDir === ws.roots[0] ||
                currentDir.startsWith(ws.roots[0] + '/')}
              title={ws.roots[0]}
              onclick={() => {
                filterText = '';
                selectedWorkspaceId = ws.id;
                listing = null;
                currentDir = '';
                pathDraft = '';
                dirError = null;
                focusedIdx = -1;
                if (isNonLocalTarget(ws.envTarget) && fileScope === 'guest') {
                  void loadDir('', 'guest');
                } else {
                  fileScope = 'host';
                  void loadDir(ws.roots[0], 'host');
                }
              }}
            >
              {ws.name}
            </button>
          {/if}
        {/each}
      </div>
    {/if}

    <div class="path-bar">
      {#if editingPath}
        <form class="path-form" onsubmit={handlePathSubmit}>
          <input
            type="text"
            class="path-input"
            bind:value={pathDraft}
            aria-label="Directory path"
            onblur={() => (editingPath = false)}
          />
        </form>
      {:else}
        <div
          class="breadcrumbs"
          role="button"
          tabindex="0"
          title="Double-click to edit path"
          ondblclick={() => {
            pathDraft = currentDir;
            editingPath = true;
          }}
          onkeydown={(e) => {
            if (e.key === 'Enter') {
              pathDraft = currentDir;
              editingPath = true;
            }
          }}
        >
          {#each breadcrumbs as crumb, idx (crumb.path)}
            {#if idx > 0 && crumb.label !== '/'}
              <span class="crumb-sep">/</span>
            {/if}
            <button
              type="button"
              class="crumb-btn"
              onclick={(e) => {
                e.stopPropagation();
                filterText = '';
                void loadDir(crumb.path);
              }}
            >
              {crumb.label}
            </button>
          {/each}
        </div>
      {/if}
    </div>

    <div class="filter-bar">
      <input
        type="text"
        class="filter-input"
        bind:value={filterText}
        placeholder="Filter files…"
        aria-label="Filter files in directory"
      />
    </div>

    {#if dirError}
      <div class="status-err">[err] {dirError}</div>
    {/if}

    <div
      class="entry-list"
      role="listbox"
      tabindex="0"
      aria-label="Files and folders"
      onkeydown={handleListKeydown}
    >
      {#if dirLoading && !listing}
        <div class="status-muted">Loading…</div>
      {:else if filteredEntries.length === 0}
        <div class="status-muted">{filterText ? 'No matching files' : 'Empty directory'}</div>
      {:else}
        {#each filteredEntries as entry, idx (entry.path)}
          <button
            type="button"
            role="option"
            aria-selected={entry.path === selectedFilePath}
            class="entry-row"
            class:is-dir={entry.isDir}
            class:selected={entry.path === selectedFilePath}
            class:focused={idx === focusedIdx}
            onclick={() => handleSelectEntry(entry, idx)}
          >
            <span class="entry-badge kind-{entry.kind}">{entryBadge(entry)}</span>
            <span class="entry-name" title={entry.name}>
              {entry.name}{entry.isDir ? '/' : ''}
            </span>
            {#if !entry.isDir}
              <span class="entry-size">{formatSize(entry.size)}</span>
            {/if}
          </button>
        {/each}
      {/if}
    </div>
  </aside>

  <!-- Right: File Viewer -->
  <section class="viewer-col" aria-label="File preview">
    {#if previewLoading}
      <div class="viewer-empty">Loading preview…</div>
    {:else if previewError}
      <div class="viewer-empty err-text">[err] {previewError}</div>
    {:else if !preview}
      <div class="viewer-empty">
        <div class="empty-title">File Browser</div>
        <div class="empty-hint">Select a text/code file, image, or PDF from the list to preview it.</div>
      </div>
    {:else}
      <header class="viewer-head">
        <div class="viewer-meta">
          <span class="viewer-name">{preview.name}</span>
          <span class="viewer-badge">{preview.kind.toUpperCase()}</span>
          {#if preview.envScope === 'guest'}
            <span class="viewer-badge scope-guest">
              GUEST{preview.envTarget ? ` · ${preview.envTarget.toUpperCase()}` : ''}
            </span>
          {/if}
          <span class="viewer-size">{formatSize(preview.size)}</span>
          <span class="viewer-path" title={preview.path}>{preview.path}</span>
        </div>
        <div class="viewer-actions">
          {#if preview.kind === 'text'}
            <button
              type="button"
              class="tool-btn"
              class:active={wrapLines}
              onclick={() => (wrapLines = !wrapLines)}
            >
              Wrap
            </button>
            <button
              type="button"
              class="tool-btn"
              onclick={() => void copyValue('content', preview?.text ?? '')}
            >
              {copiedFeedback === 'content' ? 'Copied' : 'Copy'}
            </button>
          {:else if preview.kind === 'image'}
            <button type="button" class="tool-btn" onclick={() => stepZoom(-0.25)}>−</button>
            <button
              type="button"
              class="tool-btn"
              class:active={imageZoom === 'fit'}
              onclick={() => (imageZoom = 'fit')}
            >
              {imageZoom === 'fit' ? 'Fit' : `${Math.round(imageZoom * 100)}%`}
            </button>
            <button type="button" class="tool-btn" onclick={() => stepZoom(0.25)}>+</button>
          {:else if preview.kind === 'pdf'}
            <button
              type="button"
              class="tool-btn"
              onclick={() => preview && void openFile(preview.path)}
            >
              Reload
            </button>
          {/if}
          <button
            type="button"
            class="tool-btn"
            onclick={() => preview && void copyValue('path', preview.path)}
          >
            {copiedFeedback === 'path' ? 'Path Copied' : 'Copy Path'}
          </button>
        </div>
      </header>

      {#if preview.truncated && preview.message}
        <div class="trunc-banner">[notice] {preview.message}</div>
      {/if}

      {#if preview.kind === 'text'}
        <div class="code-viewer" class:wrap={wrapLines}>
          <pre class="line-gutter" aria-hidden="true">{textLineNumbers}</pre>
          <pre class="code-content"><code><HighlightedCode
                code={preview.text ?? ''}
                lang={preview.lang ?? ''}
              /></code></pre>
        </div>
      {:else if preview.kind === 'image' && imageDataUrl}
        <div class="image-stage">
          <img
            src={imageDataUrl}
            alt={preview.name}
            class="preview-img"
            class:fit={imageZoom === 'fit'}
            style={imageZoom === 'fit' ? undefined : `transform: scale(${imageZoom}); transform-origin: center top;`}
          />
        </div>
      {:else if preview.kind === 'pdf' && pdfBlobUrl}
        <div class="pdf-stage">
          <iframe class="pdf-frame" src={pdfBlobUrl} title={preview.name}></iframe>
        </div>
      {:else}
        <div class="viewer-empty">
          <div class="empty-title">{preview.name}</div>
          <div class="empty-hint">{preview.message || 'Binary file preview is not supported.'}</div>
          <div class="empty-meta">{preview.mime} · {formatSize(preview.size)}</div>
        </div>
      {/if}
    {/if}
  </section>
</div>

<style>
  .files-pane {
    display: flex;
    flex: 1;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
    background: var(--bg);
    color: var(--fg);
  }

  .browser-col {
    width: 270px;
    min-width: 200px;
    max-width: 45%;
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--border);
    background: var(--bg-elevated);
    min-height: 0;
  }

  .browser-toolbar {
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 6px 8px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .tool-btn {
    padding: 2px 7px;
    font-size: 11px;
    line-height: 1.3;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    cursor: pointer;
  }

  .tool-btn:hover:not(:disabled) {
    color: var(--fg);
    border-color: var(--border-strong);
    background: var(--bg-hover);
  }

  .tool-btn.active {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }

  .entry-count {
    margin-left: auto;
    font-size: 11px;
    color: var(--fg-dim);
  }

  .scope-bar {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 4px;
    padding: 5px 8px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .scope-btn {
    padding: 2px 6px;
    font-size: 10.5px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg-muted);
    cursor: pointer;
    text-align: center;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .scope-btn:hover {
    color: var(--fg);
    border-color: var(--border-strong);
  }

  .scope-btn.active {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    font-weight: 600;
  }

  .viewer-badge.scope-guest {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 55%, transparent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .ws-strip {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    padding: 5px 8px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .ws-chip {
    padding: 1px 6px;
    font-size: 11px;
    border: 1px solid var(--border);
    background: transparent;
    color: var(--fg-muted);
    max-width: 120px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ws-chip.active {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .path-bar {
    padding: 4px 8px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .path-form {
    display: flex;
  }

  .path-input,
  .filter-input {
    width: 100%;
    font-size: 11px;
    padding: 3px 6px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
  }

  .breadcrumbs {
    display: flex;
    align-items: center;
    flex-wrap: nowrap;
    overflow-x: auto;
    gap: 2px;
    font-size: 11px;
    scrollbar-width: none;
  }

  .breadcrumbs::-webkit-scrollbar {
    display: none;
  }

  .crumb-btn {
    padding: 1px 3px;
    border: none;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    white-space: nowrap;
  }

  .crumb-btn:hover {
    color: var(--accent);
    background: var(--bg-hover);
  }

  .crumb-sep {
    color: var(--fg-dim);
    user-select: none;
  }

  .filter-bar {
    padding: 5px 8px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .status-err {
    padding: 6px 8px;
    font-size: 11px;
    color: var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    border-bottom: 1px solid var(--border);
  }

  .status-muted {
    padding: 12px 10px;
    font-size: 12px;
    color: var(--fg-dim);
  }

  .entry-list {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    padding: 4px;
    gap: 1px;
    outline: none;
  }

  .entry-row {
    display: flex;
    align-items: center;
    gap: 6px;
    width: 100%;
    text-align: left;
    padding: 4px 6px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg);
    font-size: 12px;
    cursor: pointer;
  }

  .entry-row:hover {
    background: var(--bg-hover);
  }

  .entry-row.focused {
    border-color: var(--border);
  }

  .entry-row.selected {
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    color: var(--fg);
  }

  .entry-badge {
    flex-shrink: 0;
    min-width: 32px;
    text-align: center;
    font-size: 9px;
    letter-spacing: 0.04em;
    padding: 1px 3px;
    border: 1px solid var(--border);
    color: var(--fg-dim);
  }

  .entry-badge.kind-dir {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
  }

  .entry-badge.kind-image,
  .entry-badge.kind-pdf {
    color: var(--fg-muted);
    border-color: var(--border-strong);
  }

  .entry-name {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .entry-row.is-dir .entry-name {
    font-weight: 500;
  }

  .entry-size {
    flex-shrink: 0;
    font-size: 10px;
    color: var(--fg-dim);
  }

  /* Right viewer */
  .viewer-col {
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
  }

  .viewer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 6px 10px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
    flex-shrink: 0;
    flex-wrap: wrap;
  }

  .viewer-meta {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1;
  }

  .viewer-name {
    font-weight: 600;
    color: var(--fg);
    white-space: nowrap;
  }

  .viewer-badge {
    font-size: 10px;
    padding: 1px 5px;
    border: 1px solid var(--border-strong);
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .viewer-size {
    font-size: 11px;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .viewer-path {
    font-size: 11px;
    color: var(--fg-dim);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .viewer-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .trunc-banner {
    padding: 4px 10px;
    font-size: 11px;
    color: var(--warn);
    background: color-mix(in srgb, var(--warn) 10%, transparent);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .code-viewer {
    flex: 1;
    min-height: 0;
    overflow: auto;
    display: flex;
    align-items: flex-start;
    background: var(--bg-code);
  }

  .line-gutter {
    margin: 0;
    padding: 10px 8px 10px 10px;
    text-align: right;
    color: var(--fg-dim);
    border-right: 1px solid var(--border);
    user-select: none;
    flex-shrink: 0;
    line-height: 1.5;
    font-size: var(--tui-font-size);
  }

  .code-content {
    margin: 0;
    padding: 10px 14px;
    flex: 1;
    min-width: 0;
    line-height: 1.5;
    font-size: var(--tui-font-size);
    white-space: pre;
    overflow-x: visible;
  }

  .code-viewer.wrap .code-content {
    white-space: pre-wrap;
    word-break: break-word;
  }

  .image-stage {
    flex: 1;
    min-height: 0;
    overflow: auto;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
    background: var(--bg-code);
  }

  .preview-img {
    display: block;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .preview-img.fit {
    max-width: 100%;
    max-height: 100%;
    object-fit: contain;
  }

  .pdf-stage {
    flex: 1;
    min-height: 0;
    display: flex;
    background: var(--bg-code);
  }

  .pdf-frame {
    flex: 1;
    width: 100%;
    height: 100%;
    border: none;
    background: var(--bg);
  }

  .viewer-empty {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 24px;
    color: var(--fg-dim);
    text-align: center;
  }

  .empty-title {
    font-size: 14px;
    font-weight: 600;
    color: var(--fg-muted);
  }

  .empty-hint,
  .empty-meta {
    font-size: 12px;
    color: var(--fg-dim);
  }

  .err-text {
    color: var(--err);
  }
</style>
