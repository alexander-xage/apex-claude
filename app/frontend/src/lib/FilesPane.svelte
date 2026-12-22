<script lang="ts">
  import { tick } from 'svelte';
  import { formatError, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import { isNonLocalTarget } from './env';
  import HighlightedCode from './HighlightedCode.svelte';
  import { isTextEntryElement } from './tuiNav';
  import type { DirEntry, DirListing, FilePreview, Workspace } from './types';

  interface Props {
    client: BackendClient;
    rootPath: string;
    initialFilePath?: string;
    workspaceId?: string;
    initialScope?: 'host' | 'guest';
    workspaces?: Workspace[];
    focused?: boolean;
    onLabelChange?: (label: string) => void;
  }

  let {
    client,
    rootPath,
    initialFilePath = '',
    workspaceId = '',
    initialScope,
    workspaces = [],
    focused = true,
    onLabelChange,
  }: Props = $props();

  let paneRootEl = $state<HTMLDivElement | null>(null);
  let listEl = $state<HTMLDivElement | null>(null);
  let pathInputEl = $state<HTMLInputElement | null>(null);
  let filterInputEl = $state<HTMLInputElement | null>(null);
  let viewerHeadEl = $state<HTMLElement | null>(null);
  let viewerStageEl = $state<HTMLDivElement | null>(null);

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

  // Explorer navigation history
  let backHistory = $state<string[]>([]);
  let forwardHistory = $state<string[]>([]);
  let canGoBack = $derived(backHistory.length > 0);
  let canGoForward = $derived(forwardHistory.length > 0);
  let canGoUp = $derived(Boolean(listing?.parent));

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

  // Clamp focusedIdx when filter shrinks/clears entries.
  $effect(() => {
    const len = filteredEntries.length;
    if (len === 0) {
      focusedIdx = -1;
    } else if (focusedIdx < 0 || focusedIdx >= len) {
      focusedIdx = 0;
    }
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

  function focusEntryRow(idx: number): void {
    if (!listEl || idx < 0) return;
    const btn = listEl.querySelector<HTMLButtonElement>(`button[data-entry-idx="${idx}"]`);
    if (btn) {
      try {
        btn.focus({ preventScroll: true });
      } catch {
        btn.focus();
      }
      btn.scrollIntoView({ block: 'nearest' });
    }
  }

  function focusPreviewPanel(): void {
    if (viewerStageEl) {
      try {
        viewerStageEl.focus({ preventScroll: true });
      } catch {
        viewerStageEl.focus();
      }
      return;
    }
    const headBtn = viewerHeadEl?.querySelector<HTMLButtonElement>('button:not(:disabled)');
    if (headBtn) {
      try {
        headBtn.focus({ preventScroll: true });
      } catch {
        headBtn.focus();
      }
    }
  }

  function shouldAutoFocusRow(): boolean {
    if (typeof document === 'undefined') return false;
    const active = document.activeElement;
    if (!active || active === document.body || active === document.documentElement) {
      return focused;
    }
    if (active === filterInputEl || active === pathInputEl) {
      return false;
    }
    return Boolean(paneRootEl && paneRootEl.contains(active));
  }

  interface LoadDirOptions {
    scopeOverride?: 'host' | 'guest';
    historyMode?: 'push' | 'none' | 'reset';
    focusRow?: boolean;
    selectChildPath?: string;
  }

  async function loadDir(targetPath: string, opts: LoadDirOptions = {}): Promise<void> {
    const {
      scopeOverride,
      historyMode = 'push',
      focusRow = false,
      selectChildPath = '',
    } = opts;
    const seq = ++dirReqSeq;
    const prevDir = currentDir;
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

      if (historyMode === 'reset') {
        backHistory = [];
        forwardHistory = [];
      } else if (historyMode === 'push' && prevDir && prevDir !== res.path) {
        backHistory = [...backHistory, prevDir];
        forwardHistory = [];
      }

      listing = res;
      currentDir = res.path;
      pathDraft = res.path;

      let nextIdx = res.entries.length > 0 ? 0 : -1;
      if (selectChildPath) {
        const matchIdx = res.entries.findIndex((e) => e.path === selectChildPath);
        if (matchIdx >= 0) nextIdx = matchIdx;
      } else if (selectedFilePath) {
        const selIdx = res.entries.findIndex((e) => e.path === selectedFilePath);
        if (selIdx >= 0) nextIdx = selIdx;
      }
      focusedIdx = nextIdx;

      if (!selectedFilePath) {
        const dirName = res.path.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || res.path;
        const suffix = res.envScope === 'guest' ? ' (guest)' : '';
        onLabelChange?.(`Files: ${dirName}${suffix}`);
      }

      if (nextIdx >= 0 && (focusRow || shouldAutoFocusRow())) {
        await tick();
        if (seq === dirReqSeq) {
          focusEntryRow(nextIdx);
        }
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

  async function openFile(
    filePath: string,
    opts: { focusPreview?: boolean } = {},
  ): Promise<void> {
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
      if (opts.focusPreview) {
        await tick();
        if (seq === previewReqSeq) {
          focusPreviewPanel();
        }
      }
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

  function goBack(): void {
    if (backHistory.length === 0) return;
    const target = backHistory[backHistory.length - 1];
    const prev = currentDir;
    backHistory = backHistory.slice(0, -1);
    if (prev && prev !== target) {
      forwardHistory = [...forwardHistory, prev];
    }
    filterText = '';
    void loadDir(target, { historyMode: 'none', focusRow: true, selectChildPath: prev });
  }

  function goForward(): void {
    if (forwardHistory.length === 0) return;
    const target = forwardHistory[forwardHistory.length - 1];
    const prev = currentDir;
    forwardHistory = forwardHistory.slice(0, -1);
    if (prev && prev !== target) {
      backHistory = [...backHistory, prev];
    }
    filterText = '';
    void loadDir(target, { historyMode: 'none', focusRow: true });
  }

  function goUp(): boolean {
    if (!listing?.parent) return false;
    const prev = currentDir;
    filterText = '';
    void loadDir(listing.parent, {
      historyMode: 'push',
      focusRow: true,
      selectChildPath: prev,
    });
    return true;
  }

  function goHome(): void {
    filterText = '';
    if (hasGuestEnv && fileScope === 'guest') {
      void loadDir('', { scopeOverride: 'guest', historyMode: 'push', focusRow: true });
    } else {
      void loadDir(resolvedWorkspace?.roots[0] || rootPath, {
        scopeOverride: 'host',
        historyMode: 'push',
        focusRow: true,
      });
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
    backHistory = [];
    forwardHistory = [];
    if (nextScope === 'guest') {
      void loadDir('', { scopeOverride: 'guest', historyMode: 'reset', focusRow: true });
    } else {
      void loadDir(resolvedWorkspace?.roots[0] || rootPath, {
        scopeOverride: 'host',
        historyMode: 'reset',
        focusRow: true,
      });
    }
  }

  function reloadCurrentDir(): void {
    if (hasGuestEnv && fileScope === 'guest') {
      void loadDir(currentDir || '', { scopeOverride: 'guest', historyMode: 'none' });
    } else {
      void loadDir(currentDir || resolvedWorkspace?.roots[0] || rootPath, {
        scopeOverride: 'host',
        historyMode: 'none',
      });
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
    void loadDir(effectiveStartDir, {
      scopeOverride: startScope,
      historyMode: 'reset',
      focusRow: true,
      selectChildPath: startFile,
    }).then(() => {
      if (startFile) {
        void openFile(startFile);
      }
    });
  });

  // Auto-focus active file row when the pane becomes focused.
  let wasFocused = false;
  $effect(() => {
    const nowFocused = focused;
    if (nowFocused && !wasFocused && filteredEntries.length > 0) {
      const active = typeof document !== 'undefined' ? document.activeElement : null;
      const alreadyInside = Boolean(paneRootEl && active && paneRootEl.contains(active));
      if (!alreadyInside) {
        const targetIdx = focusedIdx >= 0 ? focusedIdx : 0;
        focusedIdx = targetIdx;
        void tick().then(() => focusEntryRow(targetIdx));
      }
    }
    wasFocused = nowFocused;
  });

  function handleSelectEntry(
    entry: DirEntry,
    idx: number,
    opts: { focusPreview?: boolean } = {},
  ): void {
    focusedIdx = idx;
    if (entry.isDir) {
      filterText = '';
      void loadDir(entry.path, { historyMode: 'push', focusRow: true });
    } else {
      void openFile(entry.path, { focusPreview: opts.focusPreview });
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
        void loadDir(picked, { scopeOverride: 'host', historyMode: 'push', focusRow: true });
      }
    } catch (err) {
      dirError = formatError(err);
    }
  }

  function startEditingPath(): void {
    pathDraft = currentDir;
    editingPath = true;
    void tick().then(() => {
      pathInputEl?.focus();
      pathInputEl?.select();
    });
  }

  function handlePathSubmit(event: SubmitEvent): void {
    event.preventDefault();
    editingPath = false;
    const target = pathDraft.trim();
    if (target) {
      filterText = '';
      void loadDir(target, { historyMode: 'push', focusRow: true });
    }
  }

  function handlePaneKeydown(event: KeyboardEvent): void {
    // Alt+ArrowLeft / Alt+ArrowRight -> Back / Forward navigation history.
    if (event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
      if (event.key === 'ArrowLeft' && canGoBack) {
        event.preventDefault();
        event.stopPropagation();
        goBack();
        return;
      }
      if (event.key === 'ArrowRight' && canGoForward) {
        event.preventDefault();
        event.stopPropagation();
        goForward();
        return;
      }
    }

    // Pressing "/" outside a text input jumps to filter box.
    if (
      event.key === '/' &&
      !event.ctrlKey &&
      !event.metaKey &&
      !event.altKey &&
      !isTextEntryElement(event.target)
    ) {
      event.preventDefault();
      filterInputEl?.focus();
      filterInputEl?.select();
    }
  }

  function handlePaneMouseDown(event: MouseEvent): void {
    if (event.button === 3 || event.button === 4) {
      event.preventDefault();
      event.stopPropagation();
    }
  }

  function handlePaneMouseUp(event: MouseEvent): void {
    if (event.button === 3) {
      event.preventDefault();
      event.stopPropagation();
      goBack();
    } else if (event.button === 4) {
      event.preventDefault();
      event.stopPropagation();
      goForward();
    }
  }

  function handleFilterKeydown(event: KeyboardEvent): void {
    if (event.key === 'ArrowDown' || event.key === 'Enter') {
      if (filteredEntries.length > 0) {
        event.preventDefault();
        focusedIdx = 0;
        focusEntryRow(0);
      }
    } else if (event.key === 'Escape') {
      event.preventDefault();
      if (filterText) {
        filterText = '';
      }
      if (filteredEntries.length > 0) {
        const idx = focusedIdx >= 0 ? focusedIdx : 0;
        focusedIdx = idx;
        focusEntryRow(idx);
      }
    }
  }

  function handleListKeydown(event: KeyboardEvent): void {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const len = filteredEntries.length;

    if (event.key === 'ArrowDown' || (event.key === 'j' && !event.shiftKey)) {
      if (len === 0) return;
      event.preventDefault();
      const nextIdx = focusedIdx < 0 ? 0 : Math.min(len - 1, focusedIdx + 1);
      focusedIdx = nextIdx;
      focusEntryRow(nextIdx);
      return;
    }

    if (event.key === 'ArrowUp' || (event.key === 'k' && !event.shiftKey)) {
      if (len === 0) return;
      if (focusedIdx > 0) {
        event.preventDefault();
        const prevIdx = focusedIdx - 1;
        focusedIdx = prevIdx;
        focusEntryRow(prevIdx);
        return;
      }
      if (event.key === 'k') {
        event.preventDefault();
        return;
      }
      // At index 0 with ArrowUp: allow global spatial nav to step smoothly up to filter/toolbar.
      return;
    }

    if (event.key === 'Home' && len > 0) {
      event.preventDefault();
      focusedIdx = 0;
      focusEntryRow(0);
      return;
    }

    if (event.key === 'End' && len > 0) {
      event.preventDefault();
      focusedIdx = len - 1;
      focusEntryRow(len - 1);
      return;
    }

    if (
      (event.key === 'ArrowRight' || event.key === 'Enter' || event.key === 'l') &&
      focusedIdx >= 0 &&
      focusedIdx < len
    ) {
      event.preventDefault();
      handleSelectEntry(filteredEntries[focusedIdx], focusedIdx, { focusPreview: true });
      return;
    }

    if (event.key === 'ArrowLeft' || event.key === 'Backspace' || event.key === 'h') {
      if (canGoUp) {
        event.preventDefault();
        goUp();
        return;
      }
      if (canGoBack) {
        event.preventDefault();
        goBack();
        return;
      }
      if (event.key === 'Backspace' || event.key === 'h') {
        event.preventDefault();
      }
    }
  }

  function handleViewerStageKeydown(event: KeyboardEvent): void {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    if (event.key === 'ArrowLeft' || event.key === 'Escape') {
      event.preventDefault();
      const idx = focusedIdx >= 0 && focusedIdx < filteredEntries.length ? focusedIdx : 0;
      focusedIdx = idx;
      focusEntryRow(idx);
      return;
    }
    if (viewerStageEl && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
      const delta = event.key === 'ArrowDown' ? 56 : -56;
      const canScrollDown =
        viewerStageEl.scrollTop + viewerStageEl.clientHeight < viewerStageEl.scrollHeight - 2;
      const canScrollUp = viewerStageEl.scrollTop > 2;
      if ((delta > 0 && canScrollDown) || (delta < 0 && canScrollUp)) {
        event.preventDefault();
        viewerStageEl.scrollBy({ top: delta });
      }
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

  function entryGlyph(entry: DirEntry): string {
    if (entry.isDir) return '▸';
    if (entry.kind === 'image') return '▣';
    if (entry.kind === 'pdf') return '▤';
    if (entry.kind === 'binary') return '◆';
    return '·';
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="files-pane"
  bind:this={paneRootEl}
  role="region"
  aria-label="File Explorer"
  onkeydown={handlePaneKeydown}
  onmousedown={handlePaneMouseDown}
  onmouseup={handlePaneMouseUp}
>
  <!-- Unified Top Explorer Navigation & Breadcrumb Bar -->
  <header class="explorer-topbar" aria-label="Explorer navigation">
    <div class="nav-group" role="group" aria-label="History and directory controls">
      <button
        type="button"
        class="tool-btn nav-btn"
        title="Back (Alt+←)"
        aria-label="Back"
        disabled={!canGoBack}
        onclick={goBack}
      >
        ←
      </button>
      <button
        type="button"
        class="tool-btn nav-btn"
        title="Forward (Alt+→)"
        aria-label="Forward"
        disabled={!canGoForward}
        onclick={goForward}
      >
        →
      </button>
      <button
        type="button"
        class="tool-btn nav-btn"
        title="Parent directory (Backspace)"
        aria-label="Up to parent directory"
        disabled={!canGoUp}
        onclick={() => void goUp()}
      >
        ↑
      </button>
      <button
        type="button"
        class="tool-btn nav-btn"
        title="Reset to root folder"
        aria-label="Home root folder"
        onclick={goHome}
      >
        ⌂
      </button>
      <button
        type="button"
        class="tool-btn nav-btn"
        title="Refresh directory"
        aria-label="Refresh directory"
        onclick={reloadCurrentDir}
      >
        ↻
      </button>
    </div>

    <div class="path-bar">
      {#if editingPath}
        <form class="path-form" onsubmit={handlePathSubmit}>
          <input
            bind:this={pathInputEl}
            type="text"
            class="path-input"
            bind:value={pathDraft}
            aria-label="Directory path"
            onblur={() => (editingPath = false)}
            onkeydown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault();
                editingPath = false;
                focusEntryRow(focusedIdx >= 0 ? focusedIdx : 0);
              }
            }}
          />
        </form>
      {:else}
        <div
          class="breadcrumbs"
          role="navigation"
          aria-label="Breadcrumb path"
          ondblclick={startEditingPath}
        >
          {#each breadcrumbs as crumb, idx (crumb.path)}
            {#if idx > 0 && crumb.label !== '/'}
              <span class="crumb-sep" aria-hidden="true">/</span>
            {/if}
            <button
              type="button"
              class="crumb-btn"
              class:current={idx === breadcrumbs.length - 1}
              onclick={() => {
                filterText = '';
                void loadDir(crumb.path, { historyMode: 'push', focusRow: true });
              }}
            >
              {crumb.label}
            </button>
          {/each}
        </div>
        <button
          type="button"
          class="tool-btn path-edit-btn"
          title="Edit directory path"
          aria-label="Edit directory path"
          onclick={startEditingPath}
        >
          ✎
        </button>
      {/if}
    </div>

    <div class="topbar-actions">
      {#if hasGuestEnv && resolvedWorkspace}
        <div class="scope-group" role="radiogroup" aria-label="Filesystem scope">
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
      <button
        type="button"
        class="tool-btn"
        class:active={showHidden}
        title={showHidden ? 'Hide dotfiles' : 'Show dotfiles'}
        aria-pressed={showHidden}
        onclick={handleToggleHidden}
      >
        .*
      </button>
      <button
        type="button"
        class="tool-btn"
        title="Choose folder…"
        aria-label="Choose folder"
        onclick={() => void handlePickFolder()}
      >
        …
      </button>
      <span class="entry-count" title="Visible items in directory">
        {filteredEntries.length}{listing?.truncated ? '+' : ''}
        {filteredEntries.length === 1 ? 'item' : 'items'}
      </span>
    </div>
  </header>

  <div class="explorer-body">
    <!-- Left: Directory Browser -->
    <aside class="browser-col" aria-label="Directory browser">
      {#if workspaces.length > 0}
        <div class="ws-strip" aria-label="Workspace shortcuts">
          {#each workspaces as ws (ws.id)}
            {#if ws.roots[0]}
              <button
                type="button"
                class="ws-chip"
                class:active={resolvedWorkspace?.id === ws.id ||
                  currentDir === ws.roots[0] ||
                  currentDir.startsWith(ws.roots[0] + '/') ||
                  currentDir.startsWith(ws.roots[0] + '\\')}
                title={ws.roots[0]}
                onclick={() => {
                  filterText = '';
                  selectedWorkspaceId = ws.id;
                  dirError = null;
                  if (isNonLocalTarget(ws.envTarget) && fileScope === 'guest') {
                    void loadDir('', {
                      scopeOverride: 'guest',
                      historyMode: 'push',
                      focusRow: true,
                    });
                  } else {
                    fileScope = 'host';
                    void loadDir(ws.roots[0], {
                      scopeOverride: 'host',
                      historyMode: 'push',
                      focusRow: true,
                    });
                  }
                }}
              >
                {ws.name}
              </button>
            {/if}
          {/each}
        </div>
      {/if}

      <div class="filter-bar">
        <input
          bind:this={filterInputEl}
          type="text"
          class="filter-input"
          bind:value={filterText}
          placeholder="Filter files… (/)"
          aria-label="Filter files in directory"
          onkeydown={handleFilterKeydown}
        />
        {#if filterText}
          <button
            type="button"
            class="filter-clear-btn"
            title="Clear filter"
            aria-label="Clear filter"
            onclick={() => {
              filterText = '';
              focusEntryRow(0);
            }}
          >
            ×
          </button>
        {/if}
      </div>

      <div class="list-col-header" aria-hidden="true">
        <span>NAME</span>
        <span>SIZE</span>
      </div>

      {#if dirError}
        <div class="status-err">[err] {dirError}</div>
      {/if}

      <div
        class="entry-list"
        bind:this={listEl}
        data-tui-arrow-scope
        role="listbox"
        tabindex="-1"
        aria-label="Files and folders"
        onkeydown={handleListKeydown}
      >
        {#if dirLoading && !listing}
          <div class="status-muted">Loading…</div>
        {:else if filteredEntries.length === 0}
          <div class="status-muted">{filterText ? 'No matching files' : 'Empty directory'}</div>
        {:else}
          {#each filteredEntries as entry, idx (entry.path)}
            {@const isSelected = entry.path === selectedFilePath}
            {@const isFocused = idx === focusedIdx}
            <button
              type="button"
              role="option"
              aria-selected={isSelected}
              data-entry-idx={idx}
              data-tui-autofocus={isFocused ? '' : undefined}
              class="entry-row"
              class:is-dir={entry.isDir}
              class:selected={isSelected}
              class:focused={isFocused}
              onfocus={() => (focusedIdx = idx)}
              onclick={() => handleSelectEntry(entry, idx)}
            >
              <span class="entry-glyph" class:dir-glyph={entry.isDir} aria-hidden="true">
                {entryGlyph(entry)}
              </span>
              <span class="entry-badge kind-{entry.kind}">{entryBadge(entry)}</span>
              <span class="entry-name" title={entry.name}>
                {entry.name}
              </span>
              {#if entry.isDir}
                <span class="entry-chevron" aria-hidden="true">›</span>
              {:else}
                <span class="entry-size">{formatSize(entry.size)}</span>
              {/if}
            </button>
          {/each}
        {/if}
      </div>

      <footer class="browser-hints" aria-hidden="true">
        <span>↑↓ move</span>
        <span>·</span>
        <span>→/↵ open</span>
        <span>·</span>
        <span>←/⌫ up</span>
        <span>·</span>
        <span>Alt+←/→ hist</span>
      </footer>
    </aside>

    <!-- Right: File Viewer -->
    <section class="viewer-col" aria-label="File preview">
      {#if previewLoading}
        <div class="viewer-empty">Loading preview…</div>
      {:else if previewError}
        <div class="viewer-empty err-text">[err] {previewError}</div>
      {:else if !preview}
        <div class="viewer-empty">
          <div class="empty-title">File Explorer</div>
          <div class="empty-hint">
            Use ↑/↓ to browse, → or Enter to open folders and preview text, code, images, or PDFs.
          </div>
          <div class="empty-meta">← / Backspace goes up · Alt+← / Alt+→ navigates history</div>
        </div>
      {:else}
        <header class="viewer-head" bind:this={viewerHeadEl}>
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
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
          <div
            class="code-viewer"
            class:wrap={wrapLines}
            bind:this={viewerStageEl}
            tabindex="0"
            role="region"
            aria-label={`Preview of ${preview.name}`}
            onkeydown={handleViewerStageKeydown}
          >
            <pre class="line-gutter" aria-hidden="true">{textLineNumbers}</pre>
            <pre class="code-content"><code><HighlightedCode
                  code={preview.text ?? ''}
                  lang={preview.lang ?? ''}
                /></code></pre>
          </div>
        {:else if preview.kind === 'image' && imageDataUrl}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
          <div
            class="image-stage"
            bind:this={viewerStageEl}
            tabindex="0"
            role="region"
            aria-label={`Image preview of ${preview.name}`}
            onkeydown={handleViewerStageKeydown}
          >
            <img
              src={imageDataUrl}
              alt={preview.name}
              class="preview-img"
              class:fit={imageZoom === 'fit'}
              style={imageZoom === 'fit'
                ? undefined
                : `transform: scale(${imageZoom}); transform-origin: center top;`}
            />
          </div>
        {:else if preview.kind === 'pdf' && pdfBlobUrl}
          <div class="pdf-stage" bind:this={viewerStageEl}>
            <iframe class="pdf-frame" src={pdfBlobUrl} title={preview.name}></iframe>
          </div>
        {:else}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
          <div
            class="viewer-empty"
            bind:this={viewerStageEl}
            tabindex="0"
            role="region"
            aria-label={`Binary file info for ${preview.name}`}
            onkeydown={handleViewerStageKeydown}
          >
            <div class="empty-title">{preview.name}</div>
            <div class="empty-hint">
              {preview.message || 'Binary file preview is not supported.'}
            </div>
            <div class="empty-meta">{preview.mime} · {formatSize(preview.size)}</div>
          </div>
        {/if}
      {/if}
    </section>
  </div>
</div>

<style>
  .files-pane {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
    background: var(--bg);
    color: var(--fg);
  }

  .explorer-topbar {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 6px 10px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
    flex-shrink: 0;
    min-width: 0;
  }

  .nav-group {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
  }

  .nav-btn {
    min-width: 26px;
    text-align: center;
    font-weight: 600;
  }

  .path-bar {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 2px 6px;
    border: 1px solid var(--border);
    background: var(--bg);
    min-height: 26px;
  }

  .path-form {
    flex: 1;
    display: flex;
    min-width: 0;
  }

  .path-input {
    width: 100%;
    font-size: 11.5px;
    padding: 1px 4px;
    border: none;
    background: transparent;
    color: var(--fg);
  }

  .breadcrumbs {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    flex-wrap: nowrap;
    overflow-x: auto;
    gap: 2px;
    font-size: 11.5px;
    scrollbar-width: none;
  }

  .breadcrumbs::-webkit-scrollbar {
    display: none;
  }

  .crumb-btn {
    padding: 1px 5px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11.5px;
    white-space: nowrap;
  }

  .crumb-btn.current {
    color: var(--fg);
    font-weight: 600;
  }

  .crumb-btn:hover {
    color: var(--accent);
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .crumb-sep {
    color: var(--fg-dim);
    user-select: none;
    flex-shrink: 0;
  }

  .path-edit-btn {
    padding: 1px 5px;
    border-color: transparent;
    background: transparent;
    flex-shrink: 0;
  }

  .topbar-actions {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    flex-shrink: 0;
  }

  .tool-btn {
    padding: 2px 7px;
    font-size: 11px;
    line-height: 1.35;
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
    font-size: 11px;
    color: var(--fg-dim);
    padding: 0 4px;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  .scope-group {
    display: inline-flex;
    align-items: center;
    gap: 2px;
  }

  .scope-btn {
    padding: 2px 6px;
    font-size: 10.5px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    cursor: pointer;
    white-space: nowrap;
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

  .explorer-body {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    overflow: hidden;
  }

  .browser-col {
    width: 300px;
    min-width: 220px;
    max-width: 45%;
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--border);
    background: var(--bg-elevated);
    min-height: 0;
  }

  .ws-strip {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    padding: 6px 8px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .ws-chip {
    padding: 1px 6px;
    font-size: 11px;
    border: 1px solid var(--border);
    background: transparent;
    color: var(--fg-muted);
    max-width: 128px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ws-chip.active {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .filter-bar {
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 6px 8px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .filter-input {
    flex: 1;
    min-width: 0;
    width: 100%;
    font-size: 11.5px;
    padding: 3px 7px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
  }

  .filter-clear-btn {
    padding: 2px 6px;
    font-size: 11px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .list-col-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 4px 10px;
    font-size: 10px;
    letter-spacing: 0.06em;
    color: var(--fg-dim);
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
    user-select: none;
  }

  .status-err {
    padding: 6px 8px;
    font-size: 11px;
    color: var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    border-bottom: 1px solid var(--border);
  }

  .status-muted {
    padding: 14px 10px;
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
    gap: 2px;
  }

  .entry-row {
    display: flex;
    align-items: center;
    gap: 6px;
    width: 100%;
    text-align: left;
    padding: 4px 7px;
    border: 1px solid transparent;
    border-left: 2px solid transparent;
    background: transparent;
    color: var(--fg);
    font-size: 12px;
    cursor: pointer;
  }

  .entry-row:hover {
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .entry-row.focused {
    border-left-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 8%, var(--bg-hover));
  }

  .entry-row.selected {
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    border-left-color: var(--accent);
    color: var(--fg);
  }

  .entry-glyph {
    width: 10px;
    text-align: center;
    flex-shrink: 0;
    color: var(--fg-dim);
    font-size: 11px;
  }

  .entry-glyph.dir-glyph {
    color: var(--accent);
  }

  .entry-badge {
    flex-shrink: 0;
    min-width: 34px;
    text-align: center;
    font-size: 9px;
    letter-spacing: 0.04em;
    padding: 1px 4px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-dim);
  }

  .entry-badge.kind-dir {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    background: color-mix(in srgb, var(--accent) 8%, var(--bg));
  }

  .entry-badge.kind-image,
  .entry-badge.kind-pdf {
    color: var(--warn);
    border-color: color-mix(in srgb, var(--warn) 45%, transparent);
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
    color: var(--fg);
  }

  .entry-chevron {
    flex-shrink: 0;
    color: var(--fg-dim);
    font-size: 12px;
  }

  .entry-size {
    flex-shrink: 0;
    font-size: 10.5px;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .browser-hints {
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 4px 8px;
    border-top: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-dim);
    font-size: 10px;
    flex-shrink: 0;
    overflow: hidden;
    white-space: nowrap;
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

  .viewer-badge.scope-guest {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 55%, transparent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .viewer-size {
    font-size: 11px;
    color: var(--fg-dim);
    flex-shrink: 0;
    font-variant-numeric: tabular-nums;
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
