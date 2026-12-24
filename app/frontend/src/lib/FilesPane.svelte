<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { formatError, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import { isNonLocalTarget } from './env';
  import { highlightCode, type SyntaxToken } from './syntax';
  import { isTextEntryElement } from './tuiNav';
  import type { DirEntry, DirListing, FilePreview, Workspace } from './types';

  interface Props {
    client: BackendClient;
    rootPath: string;
    initialFilePath?: string;
    initialLine?: number;
    initialEndLine?: number;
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
    initialLine,
    initialEndLine,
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
  let viewerColEl = $state<HTMLElement | null>(null);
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
  let railPinned = $state(false);
  let mediaError = $state<string | null>(null);

  interface LineRange {
    start: number;
    end: number;
  }

  let highlightRange = $state<LineRange | null>(null);

  function normalizeLineRange(startLine?: number, endLine?: number): LineRange | null {
    if (typeof startLine !== 'number' || !Number.isFinite(startLine) || startLine < 1) {
      return null;
    }
    const s = Math.floor(startLine);
    const e =
      typeof endLine === 'number' && Number.isFinite(endLine) && endLine >= 1
        ? Math.floor(endLine)
        : s;
    return s <= e ? { start: s, end: e } : { start: e, end: s };
  }

  function decodeBase64ToMediaUrl(
    dataBase64: string,
    mime: string,
  ): { url: string; revoke: boolean } | null {
    if (!dataBase64) return null;
    if (typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function') {
      try {
        const bin = atob(dataBase64);
        const bytes = new Uint8Array(bin.length);
        for (let i = 0; i < bin.length; i++) {
          bytes[i] = bin.charCodeAt(i);
        }
        const blob = new Blob([bytes], { type: mime });
        return { url: URL.createObjectURL(blob), revoke: true };
      } catch {
        return null;
      }
    }
    return { url: `data:${mime};base64,${dataBase64}`, revoke: false };
  }

  function splitTokensIntoLines(tokens: SyntaxToken[]): SyntaxToken[][] {
    const lines: SyntaxToken[][] = [[]];
    for (const tok of tokens) {
      if (!tok.text.includes('\n')) {
        const cleaned = tok.text.endsWith('\r') ? tok.text.slice(0, -1) : tok.text;
        if (cleaned) {
          lines[lines.length - 1].push({ kind: tok.kind, text: cleaned });
        }
        continue;
      }
      const parts = tok.text.split('\n');
      for (let i = 0; i < parts.length; i++) {
        if (i > 0) {
          lines.push([]);
        }
        const part = parts[i].endsWith('\r') ? parts[i].slice(0, -1) : parts[i];
        if (part) {
          lines[lines.length - 1].push({ kind: tok.kind, text: part });
        }
      }
    }
    return lines;
  }

  let currentDirLabel = $derived.by(() => {
    const p = listing?.path ?? currentDir;
    if (!p) return 'Files';
    const trimmed = p.replace(/[\\/]+$/, '');
    if (!trimmed) return '/';
    return trimmed.split(/[\\/]/).pop() || trimmed;
  });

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

  function safeMediaMime(
    mime: string | undefined,
    prefix: 'image/' | 'audio/' | 'video/',
    fallback: string,
  ): string {
    const base = (mime ?? '').trim().toLowerCase().split(';')[0]?.trim() ?? '';
    if (base.startsWith(prefix) && /^[a-z0-9.+-]+\/[a-z0-9.+-]+$/.test(base)) {
      return base;
    }
    return fallback;
  }

  let pdfBlobUrl = $state<string | null>(null);
  let audioDataUrl = $state<string | null>(null);
  let videoDataUrl = $state<string | null>(null);

  $effect(() => {
    const p = preview;
    mediaError = null;
    if (!p || p.kind !== 'pdf' || !p.dataBase64) {
      pdfBlobUrl = null;
      return;
    }
    const res = decodeBase64ToMediaUrl(p.dataBase64, 'application/pdf');
    pdfBlobUrl = res?.url ?? null;
    return () => {
      if (res?.revoke) URL.revokeObjectURL(res.url);
    };
  });

  $effect(() => {
    const p = preview;
    if (!p || p.kind !== 'audio' || !p.dataBase64) {
      audioDataUrl = null;
      return;
    }
    const res = decodeBase64ToMediaUrl(p.dataBase64, safeMediaMime(p.mime, 'audio/', 'audio/mpeg'));
    audioDataUrl = res?.url ?? null;
    return () => {
      if (res?.revoke) URL.revokeObjectURL(res.url);
    };
  });

  $effect(() => {
    const p = preview;
    if (!p || p.kind !== 'video' || !p.dataBase64) {
      videoDataUrl = null;
      return;
    }
    const res = decodeBase64ToMediaUrl(p.dataBase64, safeMediaMime(p.mime, 'video/', 'video/mp4'));
    videoDataUrl = res?.url ?? null;
    return () => {
      if (res?.revoke) URL.revokeObjectURL(res.url);
    };
  });

  let imageDataUrl = $derived.by(() => {
    if (!preview || preview.kind !== 'image' || !preview.dataBase64) return null;
    const mime = safeMediaMime(preview.mime, 'image/', 'image/png');
    return `data:${mime};base64,${preview.dataBase64}`;
  });

  let highlightedLines = $derived.by<SyntaxToken[][]>(() => {
    if (!preview || preview.kind !== 'text' || preview.text === undefined) return [];
    const tokens = highlightCode(preview.text, preview.lang ?? '');
    return splitTokensIntoLines(tokens);
  });

  let lineGutterChars = $derived(Math.max(2, String(highlightedLines.length || 1).length));

  let effectiveHighlightRange = $derived.by<LineRange | null>(() => {
    if (!highlightRange || !preview || preview.kind !== 'text') return null;
    const total = highlightedLines.length;
    if (total <= 0) return null;
    const start = Math.max(1, Math.min(total, highlightRange.start));
    const end = Math.max(start, Math.min(total, highlightRange.end));
    return { start, end };
  });

  let highlightRangeLabel = $derived.by(() => {
    const r = effectiveHighlightRange;
    if (!r) return '';
    return r.start === r.end ? `L${r.start}` : `L${r.start}–${r.end}`;
  });

  function isLineHighlighted(lineNum: number): boolean {
    const r = effectiveHighlightRange;
    return Boolean(r && lineNum >= r.start && lineNum <= r.end);
  }

  async function scrollToHighlightLine(lineNum: number): Promise<void> {
    await tick();
    if (!viewerStageEl) return;
    const target = viewerStageEl.querySelector<HTMLElement>(`[data-line="${lineNum}"]`);
    if (!target) return;
    const stageRect = viewerStageEl.getBoundingClientRect();
    const targetRect = target.getBoundingClientRect();
    const relativeTop = targetRect.top - stageRect.top + viewerStageEl.scrollTop;
    const desiredTop = Math.max(0, relativeTop - viewerStageEl.clientHeight * 0.3);
    viewerStageEl.scrollTop = desiredTop;
  }

  function handleLineNumberClick(event: MouseEvent, lineNum: number): void {
    if (event.shiftKey && effectiveHighlightRange) {
      highlightRange = normalizeLineRange(effectiveHighlightRange.start, lineNum);
    } else if (
      effectiveHighlightRange &&
      effectiveHighlightRange.start === lineNum &&
      effectiveHighlightRange.end === lineNum
    ) {
      highlightRange = null;
    } else {
      highlightRange = { start: lineNum, end: lineNum };
    }
  }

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

  function focusViewerContainer(): void {
    const target = viewerStageEl ?? viewerColEl;
    if (!target) return;
    try {
      target.focus({ preventScroll: true });
    } catch {
      target.focus();
    }
  }

  function focusPreviewPanel(): void {
    const target =
      viewerStageEl ??
      viewerHeadEl?.querySelector<HTMLButtonElement>('button:not(:disabled)') ??
      viewerColEl;
    if (!target) return;
    try {
      target.focus({ preventScroll: true });
    } catch {
      target.focus();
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
    opts: { focusPreview?: boolean; highlightRange?: LineRange | null } = {},
  ): Promise<void> {
    const seq = ++previewReqSeq;
    selectedFilePath = filePath;
    highlightRange = opts.highlightRange ?? null;
    mediaError = null;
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
      previewLoading = false;
      onLabelChange?.(res.name || filePath.split(/[\\/]/).pop() || 'Files');
      if (res.kind === 'text' && opts.highlightRange) {
        const lineCount = res.text ? res.text.split('\n').length : 1;
        const targetLine = Math.max(1, Math.min(lineCount, opts.highlightRange.start));
        await scrollToHighlightLine(targetLine);
        if (seq !== previewReqSeq) return;
      }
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
    highlightRange = null;
    mediaError = null;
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
  let lastPropRoot = '';
  let lastPropFile = '';
  let lastPropScope: 'host' | 'guest' | undefined = undefined;
  let lastPropWorkspaceId = '';
  let lastPropLine: number | undefined = undefined;
  let lastPropEndLine: number | undefined = undefined;

  $effect(() => {
    const startDir = rootPath;
    const startFile = initialFilePath;
    const startScopeProp = initialScope;
    const startWsId = workspaceId;
    const startLine = initialLine;
    const startEndLine = initialEndLine;

    untrack(() => {
      const nextRange = normalizeLineRange(startLine, startEndLine);

      if (!initialized) {
        initialized = true;
        lastPropRoot = startDir;
        lastPropFile = startFile;
        lastPropScope = startScopeProp;
        lastPropWorkspaceId = startWsId;
        lastPropLine = startLine;
        lastPropEndLine = startEndLine;

        if (startWsId) {
          selectedWorkspaceId = startWsId;
        }
        const startScope: 'host' | 'guest' = startScopeProp === 'guest' ? 'guest' : 'host';
        fileScope = startScope;
        const effectiveStartDir = startScope === 'guest' ? '' : startDir;
        highlightRange = startFile ? nextRange : null;

        void loadDir(effectiveStartDir, {
          scopeOverride: startScope,
          historyMode: 'reset',
          focusRow: !startFile,
          selectChildPath: startFile,
        }).then(() => {
          if (startFile) {
            void openFile(startFile, {
              highlightRange: nextRange,
              focusPreview: false,
            });
          }
        });
        return;
      }

      const rootChanged =
        startDir !== lastPropRoot ||
        startScopeProp !== lastPropScope ||
        startWsId !== lastPropWorkspaceId;
      const fileChanged = startFile !== lastPropFile;
      const lineChanged = startLine !== lastPropLine || startEndLine !== lastPropEndLine;

      if (!rootChanged && !fileChanged && !lineChanged) return;

      lastPropRoot = startDir;
      lastPropFile = startFile;
      lastPropScope = startScopeProp;
      lastPropWorkspaceId = startWsId;
      lastPropLine = startLine;
      lastPropEndLine = startEndLine;

      if (rootChanged || fileChanged) {
        if (startWsId) {
          selectedWorkspaceId = startWsId;
        }
        const nextScope: 'host' | 'guest' = startScopeProp === 'guest' ? 'guest' : 'host';
        fileScope = nextScope;
        const effectiveDir = nextScope === 'guest' ? '' : startDir;
        highlightRange = startFile ? nextRange : null;

        if (rootChanged) {
          void loadDir(effectiveDir, {
            scopeOverride: nextScope,
            historyMode: 'reset',
            focusRow: !startFile,
            selectChildPath: startFile,
          }).then(() => {
            if (startFile) {
              void openFile(startFile, { highlightRange: nextRange });
            } else {
              selectedFilePath = '';
              preview = null;
              previewError = null;
            }
          });
        } else if (startFile) {
          void openFile(startFile, { highlightRange: nextRange });
        } else {
          selectedFilePath = '';
          highlightRange = null;
          mediaError = null;
          preview = null;
          previewError = null;
        }
      } else if (lineChanged && startFile) {
        if (selectedFilePath === startFile) {
          highlightRange = nextRange;
          if (nextRange && preview?.kind === 'text') {
            const total = highlightedLines.length;
            const clampedStart = Math.max(1, Math.min(Math.max(1, total), nextRange.start));
            void scrollToHighlightLine(clampedStart);
          }
        } else {
          void openFile(startFile, { highlightRange: nextRange });
        }
      }
    });
  });

  const EXPAND_SCREEN_RATIO = 0.75;
  const MIN_EXPANDED_PANE_PX = 680;
  let compactRail = $state(false);

  function computeCompactRail(): boolean {
    if (!paneRootEl) return false;
    const paneW = paneRootEl.clientWidth;
    if (paneW <= 0) return false;
    const viewportW =
      typeof window !== 'undefined' && window.innerWidth > 0 ? window.innerWidth : paneW;
    return paneW < viewportW * EXPAND_SCREEN_RATIO || paneW < MIN_EXPANDED_PANE_PX;
  }

  $effect(() => {
    const el = paneRootEl;
    if (!el) return;
    const sync = (): void => {
      compactRail = computeCompactRail();
    };
    sync();
    const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(sync) : null;
    ro?.observe(el);
    if (typeof window !== 'undefined') {
      window.addEventListener('resize', sync);
    }
    return () => {
      ro?.disconnect();
      if (typeof window !== 'undefined') {
        window.removeEventListener('resize', sync);
      }
    };
  });

  function isNarrowPane(): boolean {
    return compactRail || computeCompactRail();
  }

  // Auto-focus active file row when the pane becomes focused (avoid expanding narrow rail over an open file).
  let wasFocused = false;
  $effect(() => {
    const nowFocused = focused;
    if (nowFocused && !wasFocused && filteredEntries.length > 0) {
      const active = typeof document !== 'undefined' ? document.activeElement : null;
      const alreadyInside = Boolean(paneRootEl && active && paneRootEl.contains(active));
      if (!alreadyInside) {
        if (isNarrowPane() && selectedFilePath && preview) {
          void tick().then(() => focusPreviewPanel());
        } else {
          const targetIdx = focusedIdx >= 0 ? focusedIdx : 0;
          focusedIdx = targetIdx;
          void tick().then(() => focusEntryRow(targetIdx));
        }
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
      void openFile(entry.path, { focusPreview: opts.focusPreview, highlightRange: null });
    }
  }

  function handleEntryClick(_event: MouseEvent, entry: DirEntry, idx: number): void {
    const collapseNarrowOverlay = !entry.isDir && !railPinned && isNarrowPane();
    handleSelectEntry(entry, idx, { focusPreview: collapseNarrowOverlay });
    if (collapseNarrowOverlay) {
      focusViewerContainer();
    }
  }

  function handleToggleRailPin(event: MouseEvent): void {
    event.stopPropagation();
    const nextPinned = !railPinned;
    railPinned = nextPinned;
    if (!nextPinned) {
      focusViewerContainer();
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

    if (event.key === 'Escape' && isNarrowPane()) {
      event.preventDefault();
      railPinned = false;
      focusViewerContainer();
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

  function entryExtLabel(entry: DirEntry): string {
    if (entry.isDir) return '';
    if (entry.ext) return entry.ext.slice(0, 5).toLowerCase();
    if (entry.kind === 'image') return 'img';
    if (entry.kind === 'audio') return 'aud';
    if (entry.kind === 'video') return 'vid';
    if (entry.kind === 'pdf') return 'pdf';
    if (entry.kind === 'binary') return 'bin';
    return '';
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="files-pane"
  class:rail-compact={compactRail}
  data-slot="files-pane"
  data-rail-mode={compactRail ? 'compact' : 'expanded'}
  bind:this={paneRootEl}
  role="region"
  aria-label="File Explorer"
  onkeydown={handlePaneKeydown}
  onmousedown={handlePaneMouseDown}
  onmouseup={handlePaneMouseUp}
>
  <!-- Unified Top Explorer Navigation & Breadcrumb Bar -->
  <header class="explorer-topbar" data-slot="files-topbar" aria-label="Explorer navigation">
    <div class="nav-group" role="group" aria-label="History and directory controls">
      <button
        type="button"
        class="ghost-icon-btn"
        title="Back (Alt+←)"
        aria-label="Back"
        disabled={!canGoBack}
        onclick={goBack}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M10 3.5 5.5 8 10 12.5" />
        </svg>
      </button>
      <button
        type="button"
        class="ghost-icon-btn"
        title="Forward (Alt+→)"
        aria-label="Forward"
        disabled={!canGoForward}
        onclick={goForward}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M6 3.5 10.5 8 6 12.5" />
        </svg>
      </button>
      <button
        type="button"
        class="ghost-icon-btn"
        title="Parent directory (Backspace)"
        aria-label="Up to parent directory"
        disabled={!canGoUp}
        onclick={() => void goUp()}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M8 12.5V3.5" />
          <path d="M4.25 7.25 8 3.5l3.75 3.75" />
        </svg>
      </button>
      <button
        type="button"
        class="ghost-icon-btn"
        title="Reset to root folder"
        aria-label="Home root folder"
        onclick={goHome}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M2.5 7.25 8 2.75l5.5 4.5" />
          <path d="M4 6.5V13h3V9.75h2V13h3V6.5" />
        </svg>
      </button>
      <button
        type="button"
        class="ghost-icon-btn"
        title="Refresh directory"
        aria-label="Refresh directory"
        onclick={reloadCurrentDir}
      >
        <svg class:spinning={dirLoading} viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.65" />
          <path d="M13.5 2.75v2.75h-2.75" />
        </svg>
      </button>
    </div>

    <div class="path-bar">
      {#if editingPath}
        <form class="path-form" onsubmit={handlePathSubmit}>
          <input
            bind:this={pathInputEl}
            type="text"
            name="directory-path"
            autocomplete="off"
            spellcheck="false"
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
            {#if idx > 0 && breadcrumbs[idx - 1]?.label !== '/'}
              <span class="crumb-sep" aria-hidden="true">/</span>
            {/if}
            <button
              type="button"
              class="crumb-btn"
              class:current={idx === breadcrumbs.length - 1}
              translate="no"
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
          class="ghost-icon-btn path-edit-btn"
          title="Edit directory path"
          aria-label="Edit directory path"
          onclick={startEditingPath}
        >
          <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M11.25 2.5a1.5 1.5 0 0 1 2.12 2.12L6 12l-3 .75.75-3 7.5-7.25Z" />
          </svg>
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
        class="tool-btn mono-btn"
        class:active={showHidden}
        title={showHidden ? 'Hide dotfiles' : 'Show dotfiles'}
        aria-label={showHidden ? 'Hide dotfiles' : 'Show dotfiles'}
        aria-pressed={showHidden}
        onclick={handleToggleHidden}
      >
        .*
      </button>
      <button
        type="button"
        class="ghost-icon-btn"
        title="Choose folder…"
        aria-label="Choose folder"
        onclick={() => void handlePickFolder()}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M2 4.25A1.25 1.25 0 0 1 3.25 3h3l1.25 1.5h5.25A1.25 1.25 0 0 1 14 5.75v6A1.25 1.25 0 0 1 12.75 13h-9.5A1.25 1.25 0 0 1 2 11.75v-7.5Z" />
        </svg>
      </button>
      <span class="entry-count" title="Visible items in directory">
        {filteredEntries.length}{listing?.truncated ? '+' : ''}
        {filteredEntries.length === 1 ? 'item' : 'items'}
      </span>
    </div>
  </header>

  <div class="explorer-body">
    <!-- Left: Recessed File-Tree Sidebar (minifies to hover/focus rail on narrow panes) -->
    <aside
      class="browser-col"
      class:rail-pinned={railPinned}
      data-slot="files-sidebar"
      aria-label="Directory browser"
    >
      <!-- Minified rail strip (visible only in narrow container widths when collapsed) -->
      <div class="rail-strip" data-slot="files-rail-strip" title={`Files: ${currentDirLabel} — Hover or click to expand`}>
        <button
          type="button"
          class="rail-toggle-btn"
          title="Expand and pin file tree"
          aria-label="Expand and pin file tree"
          aria-expanded={railPinned}
          onclick={handleToggleRailPin}
        >
          <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M2 4.25A1.25 1.25 0 0 1 3.25 3h3l1.25 1.5h5.25A1.25 1.25 0 0 1 14 5.75v6A1.25 1.25 0 0 1 12.75 13h-9.5A1.25 1.25 0 0 1 2 11.75v-7.5Z" />
          </svg>
        </button>
        <span class="rail-indicator" aria-hidden="true"></span>
        {#if filteredEntries.length > 0}
          <span class="rail-count" aria-hidden="true">
            {filteredEntries.length > 99 ? '99+' : filteredEntries.length}
          </span>
        {/if}
      </div>

      <div class="sidebar-inner">
        <div class="rail-overlay-header">
          <span class="rail-overlay-title" title={currentDir || currentDirLabel} translate="no">
            <svg viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M2 4.25A1.25 1.25 0 0 1 3.25 3h3l1.25 1.5h5.25A1.25 1.25 0 0 1 14 5.75v6A1.25 1.25 0 0 1 12.75 13h-9.5A1.25 1.25 0 0 1 2 11.75v-7.5Z" />
            </svg>
            <span class="rail-overlay-name">{currentDirLabel}</span>
          </span>
          <button
            type="button"
            class="tool-btn rail-pin-btn"
            class:active={railPinned}
            title={railPinned ? 'Unpin file tree overlay' : 'Pin file tree overlay open'}
            aria-label={railPinned ? 'Unpin file tree overlay' : 'Pin file tree overlay open'}
            aria-pressed={railPinned}
            onclick={handleToggleRailPin}
          >
            {railPinned ? 'Pinned' : 'Pin'}
          </button>
        </div>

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
        <div class="filter-input-wrap">
          <svg class="filter-icon" viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="7" cy="7" r="4.5" />
            <path d="m10.5 10.5 3 3" />
          </svg>
          <input
            bind:this={filterInputEl}
            type="text"
            name="file-filter"
            autocomplete="off"
            spellcheck="false"
            class="filter-input"
            bind:value={filterText}
            placeholder="Filter files…"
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
          {:else}
            <kbd class="filter-kbd" aria-hidden="true">/</kbd>
          {/if}
        </div>
      </div>

      <div class="list-col-header" aria-hidden="true">
        <span>Name</span>
        <span>Size</span>
      </div>

      {#if dirError}
        <div class="status-err" role="alert">{dirError}</div>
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
            {@const extLabel = entryExtLabel(entry)}
            <button
              type="button"
              role="option"
              aria-selected={isSelected}
              data-entry-idx={idx}
              data-state={isSelected ? 'selected' : isFocused ? 'focused' : 'idle'}
              data-tui-autofocus={isFocused ? '' : undefined}
              class="entry-row"
              class:is-dir={entry.isDir}
              class:selected={isSelected}
              class:focused={isFocused}
              onfocus={() => (focusedIdx = idx)}
              onclick={(e) => handleEntryClick(e, entry, idx)}
            >
              <span class="entry-icon kind-{entry.kind}" aria-hidden="true">
                {#if entry.isDir}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M2 4.25A1.25 1.25 0 0 1 3.25 3h3l1.25 1.5h5.25A1.25 1.25 0 0 1 14 5.75v6A1.25 1.25 0 0 1 12.75 13h-9.5A1.25 1.25 0 0 1 2 11.75v-7.5Z" />
                  </svg>
                {:else if entry.kind === 'image'}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <rect x="2.25" y="2.75" width="11.5" height="10.5" rx="1.75" />
                    <circle cx="6" cy="6.25" r="1" />
                    <path d="m2.75 11.5 3.25-3 2.5 2.25 2-1.75 3 2.5" />
                  </svg>
                {:else if entry.kind === 'audio'}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M6.5 11.75V4.25L13 3v7.5" />
                    <circle cx="4.75" cy="11.75" r="1.75" />
                    <circle cx="11.25" cy="10.5" r="1.75" />
                  </svg>
                {:else if entry.kind === 'video'}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <rect x="2" y="3" width="12" height="10" rx="1.75" />
                    <path d="m6.75 5.75 3.75 2.25-3.75 2.25V5.75Z" />
                  </svg>
                {:else if entry.kind === 'pdf'}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M4 2.25h5.25L12.75 5.75v8a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-10.5a1 1 0 0 1 1-1Z" />
                    <path d="M9 2.5v3.5h3.5" />
                  </svg>
                {:else if entry.kind === 'binary'}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M8 2.25 13.25 5.25v5.5L8 13.75 2.75 10.75v-5.5L8 2.25Z" />
                    <path d="M8 13.5V8m0 0 5-2.75M8 8 3 5.25" />
                  </svg>
                {:else}
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M4 2.25h5.25L12.75 5.75v8a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-10.5a1 1 0 0 1 1-1Z" />
                    <path d="M5.5 8.5h5M5.5 11h3.5" />
                  </svg>
                {/if}
              </span>
              <span class="entry-name" title={entry.name} translate="no">
                {entry.name}
              </span>
              {#if entry.isDir}
                <svg class="entry-chevron" viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="m6 4 4 4-4 4" />
                </svg>
              {:else}
                {#if extLabel}
                  <span class="entry-ext" translate="no">{extLabel}</span>
                {/if}
                <span class="entry-size">{formatSize(entry.size)}</span>
              {/if}
            </button>
          {/each}
        {/if}
      </div>

      <footer class="browser-hints" aria-hidden="true">
        <span><kbd>↑↓</kbd> move</span>
        <span><kbd>→</kbd> open</span>
        <span><kbd>⌫</kbd> up</span>
        <span><kbd>Alt+←/→</kbd> hist</span>
      </footer>
      </div>
    </aside>

    <!-- Right: File Viewer -->
    <section
      class="viewer-col"
      bind:this={viewerColEl}
      tabindex="-1"
      data-slot="files-viewer"
      aria-label="File preview"
    >
      {#if previewLoading}
        <div class="viewer-empty" role="status" aria-live="polite">Loading preview…</div>
      {:else if previewError}
        <div class="viewer-empty err-text" role="alert">{previewError}</div>
      {:else if !preview}
        <div class="viewer-empty">
          <div class="empty-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="28" height="28" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">
              <path d="M3 7a2 2 0 0 1 2-2h4.2l1.8 2H19a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
            </svg>
          </div>
          <div class="empty-title">File Explorer</div>
          <div class="empty-hint">
            Select a file to preview code, images, audio, video, or PDFs with syntax highlighting and line numbers.
          </div>
          <div class="empty-meta">
            <kbd>↑</kbd>/<kbd>↓</kbd> browse · <kbd>→</kbd>/<kbd>↵</kbd> open · <kbd>⌫</kbd> parent · <kbd>Alt+←/→</kbd> history
          </div>
        </div>
      {:else}
        <header class="viewer-head" bind:this={viewerHeadEl}>
          <div class="viewer-meta">
            <span class="viewer-name" translate="no">{preview.name}</span>
            <span class="viewer-badge kind-{preview.kind}">{preview.kind}</span>
            {#if highlightRangeLabel && effectiveHighlightRange}
              <button
                type="button"
                class="viewer-badge line-range-badge"
                title="Scroll to highlighted line range"
                onclick={() =>
                  effectiveHighlightRange && void scrollToHighlightLine(effectiveHighlightRange.start)}
              >
                {highlightRangeLabel}
              </button>
            {/if}
            {#if preview.envScope === 'guest'}
              <span class="viewer-badge scope-guest">
                Guest{preview.envTarget ? ` · ${preview.envTarget.toUpperCase()}` : ''}
              </span>
            {/if}
            <span class="viewer-size">{formatSize(preview.size)}</span>
            <span class="viewer-path" title={preview.path} translate="no">{preview.path}</span>
          </div>
          <div class="viewer-actions">
            {#if preview.kind === 'text'}
              <button
                type="button"
                class="tool-btn"
                class:active={wrapLines}
                aria-pressed={wrapLines}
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
              <div class="zoom-group" role="group" aria-label="Image zoom controls">
                <button
                  type="button"
                  class="tool-btn zoom-step"
                  aria-label="Zoom out"
                  onclick={() => stepZoom(-0.25)}
                >
                  −
                </button>
                <button
                  type="button"
                  class="tool-btn zoom-val"
                  class:active={imageZoom === 'fit'}
                  aria-label="Reset zoom to fit"
                  onclick={() => (imageZoom = 'fit')}
                >
                  {imageZoom === 'fit' ? 'Fit' : `${Math.round(imageZoom * 100)}%`}
                </button>
                <button
                  type="button"
                  class="tool-btn zoom-step"
                  aria-label="Zoom in"
                  onclick={() => stepZoom(0.25)}
                >
                  +
                </button>
              </div>
            {:else if preview.kind === 'pdf' || preview.kind === 'audio' || preview.kind === 'video'}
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
          <div class="trunc-banner" role="status" aria-live="polite">{preview.message}</div>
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
            <div
              class="code-lines"
              style={`--line-gutter-width: ${lineGutterChars + 2}ch;`}
            >
              {#each highlightedLines as lineTokens, idx (idx)}
                {@const lineNum = idx + 1}
                {@const isHighlighted = isLineHighlighted(lineNum)}
                <div
                  class="code-line"
                  class:highlighted={isHighlighted}
                  class:hl-start={isHighlighted && lineNum === effectiveHighlightRange?.start}
                  class:hl-end={isHighlighted && lineNum === effectiveHighlightRange?.end}
                  data-line={lineNum}
                  data-highlighted={isHighlighted ? 'true' : undefined}
                >
                  <button
                    type="button"
                    class="line-num"
                    tabindex="-1"
                    aria-label={`Line ${lineNum}`}
                    onclick={(e) => handleLineNumberClick(e, lineNum)}
                  >
                    {lineNum}
                  </button>
                  <span class="line-code">{#each lineTokens as tok, ti (ti)}{#if tok.kind === 'plain'}{tok.text}{:else}<span class="syn-{tok.kind}">{tok.text}</span>{/if}{/each}</span>
                </div>
              {/each}
            </div>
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
            <div class="image-frame">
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
          </div>
        {:else if preview.kind === 'audio' && audioDataUrl}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
          <div
            class="audio-stage"
            bind:this={viewerStageEl}
            tabindex="0"
            role="region"
            aria-label={`Audio preview of ${preview.name}`}
            onkeydown={handleViewerStageKeydown}
          >
            <div class="audio-card">
              <div class="audio-card-head">
                <div class="audio-art" aria-hidden="true">
                  <svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M9 18V5l12-2v13" />
                    <circle cx="6" cy="18" r="3" />
                    <circle cx="18" cy="16" r="3" />
                  </svg>
                </div>
                <div class="audio-info">
                  <div class="audio-title" title={preview.name} translate="no">{preview.name}</div>
                  <div class="audio-meta">
                    <span>{preview.mime || 'audio'}</span>
                    <span aria-hidden="true">·</span>
                    <span>{formatSize(preview.size)}</span>
                  </div>
                </div>
              </div>
              <audio
                class="audio-player"
                controls
                preload="metadata"
                src={audioDataUrl}
                onerror={() =>
                  (mediaError = 'Audio playback failed — this format or codec may not be supported.')}
              ></audio>
              {#if mediaError}
                <div class="media-fallback-err" role="alert">{mediaError}</div>
              {/if}
            </div>
          </div>
        {:else if preview.kind === 'video' && videoDataUrl}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
          <div
            class="video-stage"
            bind:this={viewerStageEl}
            tabindex="0"
            role="region"
            aria-label={`Video preview of ${preview.name}`}
            onkeydown={handleViewerStageKeydown}
          >
            <div class="video-frame">
              <!-- svelte-ignore a11y_media_has_caption -->
              <video
                class="preview-video"
                controls
                playsinline
                preload="metadata"
                src={videoDataUrl}
                onerror={() =>
                  (mediaError = 'Video playback failed — this format or codec may not be supported.')}
              ></video>
            </div>
            {#if mediaError}
              <div class="media-fallback-err" role="alert">{mediaError}</div>
            {/if}
          </div>
        {:else if preview.kind === 'pdf' && pdfBlobUrl}
          <div class="pdf-stage" bind:this={viewerStageEl}>
            <div class="pdf-frame-wrap">
              <iframe class="pdf-frame" src={pdfBlobUrl} title={preview.name}></iframe>
            </div>
          </div>
        {:else}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
          <div
            class="viewer-empty"
            bind:this={viewerStageEl}
            tabindex="0"
            role="region"
            aria-label={`File info for ${preview.name}`}
            onkeydown={handleViewerStageKeydown}
          >
            <div class="empty-title" translate="no">{preview.name}</div>
            <div class="empty-hint">
              {preview.message ||
                (preview.kind === 'binary'
                  ? 'Binary file preview is not supported.'
                  : 'Preview is not available for this file.')}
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
    container-type: inline-size;
    container-name: files-pane;
    display: flex;
    flex-direction: column;
    flex: 1;
    width: 100%;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
  }

  .explorer-topbar {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 7px 12px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
    min-width: 0;
  }

  .nav-group {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
  }

  .ghost-icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ghost-icon-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .ghost-icon-btn:disabled {
    opacity: 0.35;
    cursor: default;
  }

  .spinning {
    animation: files-spin 0.9s linear infinite;
  }

  @keyframes files-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  .path-bar {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 2px 4px 2px 8px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    min-height: 28px;
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .path-bar:focus-within {
    background: var(--bg);
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .path-form {
    flex: 1;
    display: flex;
    min-width: 0;
  }

  .path-input {
    width: 100%;
    font-family: var(--font-mono);
    font-size: 12px;
    padding: 2px 4px;
    border: none;
    background: transparent;
    color: var(--fg);
  }

  .path-input:focus,
  .path-input:focus-visible {
    outline: 2px solid transparent;
    background: transparent;
    box-shadow: none;
  }

  .breadcrumbs {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    flex-wrap: nowrap;
    overflow-x: auto;
    gap: 1px;
    padding-right: 12px;
    font-family: var(--font-mono);
    font-size: 12px;
    scrollbar-width: none;
    mask-image: linear-gradient(to right, #000 calc(100% - 14px), transparent);
    -webkit-mask-image: linear-gradient(to right, #000 calc(100% - 14px), transparent);
  }

  .breadcrumbs::-webkit-scrollbar {
    display: none;
  }

  .crumb-btn {
    padding: 2px 6px;
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 11.5px;
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .crumb-btn.current {
    color: var(--fg);
    font-weight: 500;
  }

  .crumb-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .crumb-sep {
    color: var(--fg-dim);
    opacity: 0.65;
    user-select: none;
    flex-shrink: 0;
    font-size: 11px;
  }

  .path-edit-btn {
    width: 22px;
    height: 22px;
  }

  .topbar-actions {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .tool-btn {
    padding: 3px 9px;
    font-size: 11.5px;
    font-weight: 500;
    line-height: 1.35;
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

  .tool-btn.mono-btn {
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 3px 7px;
  }

  .tool-btn:hover:not(:disabled) {
    color: var(--fg);
    border-color: var(--border);
    background: var(--bg-hover);
  }

  .tool-btn.active {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .ghost-icon-btn:focus-visible,
  .crumb-btn:focus-visible,
  .tool-btn:focus-visible,
  .scope-btn:focus-visible,
  .ws-chip:focus-visible,
  .filter-clear-btn:focus-visible,
  .entry-row:focus-visible,
  .rail-toggle-btn:focus-visible,
  .line-range-badge:focus-visible,
  .code-viewer:focus-visible,
  .image-stage:focus-visible,
  .audio-stage:focus-visible,
  .video-stage:focus-visible,
  .viewer-empty:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -1px;
  }

  .entry-count {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    padding: 0 4px;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  .scope-group {
    display: inline-flex;
    align-items: center;
    padding: 2px;
    gap: 2px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .scope-btn {
    padding: 2px 8px;
    font-size: 11px;
    font-weight: 500;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    white-space: nowrap;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .scope-btn:hover {
    color: var(--fg);
  }

  .scope-btn.active {
    color: var(--fg);
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .explorer-body {
    position: relative;
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    overflow: hidden;
  }

  /* Recessed File-Tree Sidebar */
  .browser-col {
    position: relative;
    width: 296px;
    min-width: 220px;
    max-width: 44%;
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    min-height: 0;
  }

  .rail-strip {
    display: none;
  }

  .rail-toggle-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--accent);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .rail-toggle-btn:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .rail-indicator {
    width: 3px;
    height: 28px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--fg-dim) 32%, transparent);
    flex-shrink: 0;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .rail-strip:hover .rail-indicator {
    background: color-mix(in srgb, var(--accent) 65%, transparent);
  }

  .rail-count {
    font-family: var(--font-mono);
    font-size: 9.5px;
    line-height: 1;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
    user-select: none;
  }

  .sidebar-inner {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    min-width: 0;
  }

  .rail-overlay-header {
    display: none;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 7px 10px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
  }

  .rail-overlay-title {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
  }

  .rail-overlay-title svg {
    color: var(--accent);
    flex-shrink: 0;
  }

  .rail-overlay-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .rail-pin-btn {
    padding: 2px 7px;
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .ws-strip {
    display: flex;
    flex-wrap: wrap;
    gap: 5px;
    padding: 8px 10px 6px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
  }

  .ws-chip {
    padding: 2px 9px;
    font-size: 11px;
    font-weight: 500;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: transparent;
    color: var(--fg-muted);
    max-width: 136px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ws-chip:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .ws-chip.active {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .filter-bar {
    padding: 8px 10px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
  }

  .filter-input-wrap {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 3px 8px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg);
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .filter-input-wrap:focus-within {
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .filter-icon {
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .filter-input {
    flex: 1;
    min-width: 0;
    width: 100%;
    font-size: 12px;
    padding: 2px 0;
    border: none;
    background: transparent;
    color: var(--fg);
  }

  .filter-input:focus,
  .filter-input:focus-visible {
    outline: 2px solid transparent;
    background: transparent;
    box-shadow: none;
  }

  .filter-kbd {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-dim);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-xs, 4px);
    padding: 0 5px;
    line-height: 1.5;
    flex-shrink: 0;
  }

  .filter-clear-btn {
    padding: 0 5px;
    font-size: 13px;
    line-height: 1.2;
    border-radius: var(--radius-xs, 4px);
    border: none;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
  }

  .filter-clear-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .list-col-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 6px 14px 5px;
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-dim);
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
    user-select: none;
  }

  .status-err {
    padding: 7px 12px;
    font-size: 11.5px;
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-bottom: 1px solid color-mix(in srgb, var(--err) 30%, transparent);
  }

  .status-muted {
    padding: 18px 12px;
    font-size: 12px;
    color: var(--fg-dim);
    text-align: center;
  }

  .entry-list {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    display: flex;
    flex-direction: column;
    padding: 6px;
    gap: 1px;
  }

  .entry-row {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    text-align: left;
    padding: 5px 8px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg);
    font-size: 12.5px;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .entry-row:hover {
    background: var(--bg-hover);
  }

  .entry-row.focused {
    background: var(--bg-hover);
  }

  .entry-row.selected {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--fg);
  }

  .entry-icon {
    width: 15px;
    height: 15px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--fg-dim);
  }

  .entry-icon.kind-dir {
    color: var(--accent);
  }

  .entry-icon.kind-image,
  .entry-icon.kind-pdf {
    color: var(--warn);
  }

  .entry-icon.kind-audio {
    color: var(--ok, #4ade80);
  }

  .entry-icon.kind-video {
    color: var(--accent);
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

  .entry-ext {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-xs, 4px);
    flex-shrink: 0;
    line-height: 1.5;
  }

  .entry-chevron {
    flex-shrink: 0;
    color: var(--fg-dim);
    opacity: 0.7;
  }

  .entry-size {
    flex-shrink: 0;
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .browser-hints {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    row-gap: 4px;
    column-gap: 10px;
    padding: 6px 10px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-dim);
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .browser-hints span {
    white-space: nowrap;
  }

  .browser-hints kbd,
  .empty-meta kbd {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-muted);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-xs, 4px);
    padding: 0 4px;
    margin-right: 2px;
  }

  /* Right File Viewer */
  .viewer-col {
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
  }

  .viewer-col:focus {
    outline: none;
  }

  .viewer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px 10px;
    padding: 8px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
    flex-wrap: wrap;
    min-width: 0;
  }

  .viewer-meta {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1 1 180px;
    overflow: hidden;
  }

  .viewer-name {
    font-weight: 600;
    font-size: 13px;
    color: var(--fg);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }

  .viewer-badge {
    font-size: 10.5px;
    font-weight: 500;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .viewer-badge.scope-guest {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .viewer-badge.kind-audio {
    color: var(--ok, #4ade80);
    background: color-mix(in srgb, var(--ok, #4ade80) 14%, transparent);
  }

  .viewer-badge.kind-video {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 14%, transparent));
  }

  .line-range-badge {
    border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 14%, transparent));
    color: var(--accent);
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    text-transform: none;
    letter-spacing: 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .line-range-badge:hover {
    background: color-mix(in srgb, var(--accent) 22%, transparent);
    border-color: color-mix(in srgb, var(--accent) 55%, transparent);
  }

  .viewer-size {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    flex-shrink: 0;
    font-variant-numeric: tabular-nums;
  }

  .viewer-path {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }

  .viewer-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .zoom-group {
    display: inline-flex;
    align-items: center;
    gap: 2px;
  }

  .zoom-step {
    padding: 3px 7px;
    font-family: var(--font-mono);
  }

  .zoom-val {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    min-width: 44px;
    text-align: center;
  }

  .trunc-banner {
    padding: 6px 14px;
    font-size: 11.5px;
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-bottom: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
    flex-shrink: 0;
  }

  .code-viewer {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    overscroll-behavior: contain;
    background: var(--bg-code);
  }

  .code-lines {
    display: flex;
    flex-direction: column;
    min-width: 100%;
    width: max-content;
    padding: 12px 0;
    font-family: var(--font-mono);
    line-height: 1.6;
    font-size: var(--tui-font-size);
  }

  .code-viewer.wrap .code-lines {
    width: 100%;
  }

  .code-line {
    display: flex;
    align-items: stretch;
    min-width: 100%;
  }

  .code-line.highlighted {
    background: color-mix(in srgb, var(--accent) 13%, transparent);
  }

  .code-line.hl-start {
    box-shadow: inset 0 1px 0 color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .code-line.hl-end {
    box-shadow: inset 0 -1px 0 color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .code-line.hl-start.hl-end {
    box-shadow:
      inset 0 1px 0 color-mix(in srgb, var(--accent) 28%, transparent),
      inset 0 -1px 0 color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .line-num {
    box-sizing: content-box;
    width: var(--line-gutter-width, 4ch);
    flex-shrink: 0;
    margin: 0;
    padding: 0 12px 0 10px;
    border: none;
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: transparent;
    text-align: right;
    color: var(--fg-dim);
    opacity: 0.72;
    font-family: inherit;
    font-size: inherit;
    line-height: inherit;
    font-variant-numeric: tabular-nums;
    user-select: none;
    cursor: pointer;
  }

  .line-num:hover {
    color: var(--fg);
    opacity: 1;
  }

  .code-line.highlighted .line-num {
    box-shadow: inset 3px 0 0 var(--accent);
    color: var(--accent);
    font-weight: 600;
    opacity: 1;
    border-right-color: color-mix(in srgb, var(--accent) 30%, transparent);
  }

  .line-code {
    flex: 1;
    min-width: 0;
    min-height: 1.6em;
    padding: 0 18px 0 16px;
    white-space: pre;
    tab-size: 4;
  }

  .code-viewer.wrap .line-code {
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  .syn-keyword {
    color: var(--syn-keyword);
  }

  .syn-string {
    color: var(--syn-string);
  }

  .syn-number {
    color: var(--syn-number);
  }

  .syn-comment {
    color: var(--syn-comment);
    font-style: italic;
  }

  .syn-function {
    color: var(--syn-function);
  }

  .syn-type {
    color: var(--syn-type);
  }

  .syn-operator {
    color: var(--syn-operator);
  }

  .syn-property {
    color: var(--syn-property);
  }

  .syn-punct {
    color: var(--syn-punct);
  }

  .syn-add {
    color: var(--syn-add);
  }

  .syn-del {
    color: var(--syn-del);
  }

  .audio-stage {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    overscroll-behavior: contain;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px;
    background: var(--bg-code);
  }

  .audio-card {
    width: 100%;
    max-width: 460px;
    display: flex;
    flex-direction: column;
    gap: 16px;
    padding: 20px 22px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .audio-card-head {
    display: flex;
    align-items: center;
    gap: 14px;
    min-width: 0;
  }

  .audio-art {
    width: 46px;
    height: 46px;
    border-radius: var(--radius-md, 10px);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--ok, #4ade80);
    background: color-mix(in srgb, var(--ok, #4ade80) 12%, transparent);
    border: 1px solid color-mix(in srgb, var(--ok, #4ade80) 28%, transparent);
  }

  .audio-info {
    display: flex;
    flex-direction: column;
    gap: 3px;
    min-width: 0;
    flex: 1;
  }

  .audio-title {
    font-size: 13.5px;
    font-weight: 600;
    color: var(--fg);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .audio-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .audio-player {
    width: 100%;
    height: 40px;
    border-radius: var(--radius-sm, 6px);
  }

  .video-stage {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    overscroll-behavior: contain;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 12px;
    padding: 20px;
    background: var(--bg-code);
  }

  .video-frame {
    display: flex;
    align-items: center;
    justify-content: center;
    max-width: 100%;
    max-height: 100%;
    padding: 6px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .preview-video {
    display: block;
    max-width: 100%;
    max-height: calc(100vh - 200px);
    width: auto;
    height: auto;
    border-radius: var(--radius-md, 8px);
    background: #000;
  }

  .media-fallback-err {
    padding: 8px 12px;
    border-radius: var(--radius-sm, 6px);
    font-size: 12px;
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--err) 30%, transparent);
    text-align: center;
  }

  .image-stage {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    overscroll-behavior: contain;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px;
    background: var(--bg-code);
  }

  .image-frame {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    max-width: 100%;
    max-height: 100%;
    padding: 6px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .preview-img {
    display: block;
    border-radius: var(--radius-md, 8px);
    background: var(--bg);
  }

  .preview-img.fit {
    max-width: 100%;
    max-height: calc(100vh - 180px);
    object-fit: contain;
  }

  .pdf-stage {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    padding: 12px;
    background: var(--bg-code);
  }

  .pdf-frame-wrap {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    overflow: hidden;
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
    background: var(--bg);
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
    gap: 8px;
    padding: 28px;
    color: var(--fg-dim);
    text-align: center;
  }

  .empty-icon {
    width: 48px;
    height: 48px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    display: inline-flex;
    align-items: center;
    justify-content: center;
    color: var(--fg-dim);
    margin-bottom: 4px;
  }

  .empty-title {
    font-size: 14px;
    font-weight: 600;
    color: var(--fg);
    text-wrap: balance;
  }

  .empty-hint {
    font-size: 12.5px;
    color: var(--fg-muted);
    max-width: 380px;
    line-height: 1.5;
    text-wrap: pretty;
  }

  .empty-meta {
    font-size: 11.5px;
    color: var(--fg-dim);
    margin-top: 4px;
  }

  .err-text {
    color: var(--err);
  }

  /* Responsive Minified Hover File Rail: expanded only at >= 75% screen visibility (>= 680px);
     anything under 75% screen visibility minifies into a 40px hover-unwrap overlay rail. */
  .files-pane.rail-compact .explorer-topbar {
    gap: 6px;
    padding: 6px 8px;
  }

  .files-pane.rail-compact .entry-count {
    display: none;
  }

  .files-pane.rail-compact .explorer-body {
    padding-left: 40px;
  }

  .files-pane.rail-compact .browser-col {
    position: absolute;
    top: 0;
    bottom: 0;
    left: 0;
    z-index: 20;
    width: 40px;
    min-width: 40px;
    max-width: 40px;
    overflow: hidden;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: none;
    transition:
      width 170ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      max-width 170ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color 150ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color 150ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow 170ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .files-pane.rail-compact .browser-col:hover,
  .files-pane.rail-compact .browser-col:focus-within,
  .files-pane.rail-compact .browser-col.rail-pinned {
    width: min(256px, calc(100% - 16px));
    max-width: 256px;
    background: var(--bg-elevated);
    border-right-color: var(--border);
    box-shadow:
      0 12px 32px rgba(0, 0, 0, 0.34),
      2px 0 12px rgba(0, 0, 0, 0.16);
  }

  .files-pane.rail-compact .rail-strip {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 10px;
    position: absolute;
    inset: 0;
    width: 40px;
    padding: 10px 0;
    z-index: 2;
    opacity: 1;
    pointer-events: auto;
    transition: opacity 110ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .files-pane.rail-compact .browser-col:hover .rail-strip,
  .files-pane.rail-compact .browser-col:focus-within .rail-strip,
  .files-pane.rail-compact .browser-col.rail-pinned .rail-strip {
    opacity: 0;
    pointer-events: none;
  }

  .files-pane.rail-compact .sidebar-inner {
    width: 256px;
    max-width: calc(100cqi - 16px);
    opacity: 0;
    pointer-events: none;
    transition: opacity 130ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .files-pane.rail-compact .browser-col:hover .sidebar-inner,
  .files-pane.rail-compact .browser-col:focus-within .sidebar-inner,
  .files-pane.rail-compact .browser-col.rail-pinned .sidebar-inner {
    opacity: 1;
    pointer-events: auto;
  }

  .files-pane.rail-compact .rail-overlay-header {
    display: flex;
  }

  .files-pane.rail-compact .viewer-head {
    padding: 7px 10px;
  }

  @container files-pane (max-width: 480px) {
    .viewer-path {
      display: none;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .spinning {
      animation: none;
    }

    .ghost-icon-btn,
    .path-bar,
    .crumb-btn,
    .tool-btn,
    .scope-btn,
    .ws-chip,
    .filter-input-wrap,
    .entry-row,
    .browser-col,
    .rail-strip,
    .rail-toggle-btn,
    .rail-indicator,
    .sidebar-inner,
    .line-range-badge {
      transition: none;
    }
  }
</style>
