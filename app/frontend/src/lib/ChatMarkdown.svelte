<script module lang="ts">
  import type { BackendClient } from './backend';
  import type { FilePreview } from './types';

  interface CachedMediaEntry {
    preview?: FilePreview;
    error?: string;
    approxBytes: number;
  }

  const MAX_CACHE_ENTRIES = 48;
  const MAX_CACHE_BYTES = 32 * 1024 * 1024;
  const MAX_SINGLE_CACHE_BYTES = 16 * 1024 * 1024;

  const mediaCache = new Map<string, CachedMediaEntry>();
  const inFlightMedia = new Map<string, Promise<CachedMediaEntry>>();
  let totalCachedBytes = 0;

  function getCachedMedia(key: string): CachedMediaEntry | undefined {
    const entry = mediaCache.get(key);
    if (!entry) return undefined;
    // Refresh LRU recency.
    mediaCache.delete(key);
    mediaCache.set(key, entry);
    return entry;
  }

  function setCachedMedia(key: string, entry: CachedMediaEntry): void {
    // Avoid retaining huge video/audio payloads indefinitely in memory.
    if (entry.approxBytes > MAX_SINGLE_CACHE_BYTES) {
      return;
    }
    const existing = mediaCache.get(key);
    if (existing) {
      totalCachedBytes = Math.max(0, totalCachedBytes - existing.approxBytes);
      mediaCache.delete(key);
    }
    mediaCache.set(key, entry);
    totalCachedBytes += entry.approxBytes;

    while (mediaCache.size > MAX_CACHE_ENTRIES || totalCachedBytes > MAX_CACHE_BYTES) {
      const oldestKey = mediaCache.keys().next().value;
      if (oldestKey === undefined || oldestKey === key) break;
      const oldest = mediaCache.get(oldestKey);
      mediaCache.delete(oldestKey);
      if (oldest) {
        totalCachedBytes = Math.max(0, totalCachedBytes - oldest.approxBytes);
      }
    }
  }

  function fetchLocalMedia(client: BackendClient, resolvedPath: string): Promise<CachedMediaEntry> {
    const cached = getCachedMedia(resolvedPath);
    if (cached) {
      return Promise.resolve(cached);
    }
    const inflight = inFlightMedia.get(resolvedPath);
    if (inflight) {
      return inflight;
    }
    const req = client
      .readFilePreview(resolvedPath)
      .then((preview): CachedMediaEntry => {
        const approxBytes = (preview.dataBase64?.length ?? 0) + (preview.text?.length ?? 0);
        const entry: CachedMediaEntry = { preview, approxBytes };
        setCachedMedia(resolvedPath, entry);
        return entry;
      })
      .catch((err: unknown): CachedMediaEntry => {
        const message = err instanceof Error ? err.message : String(err || 'Unable to load file');
        const entry: CachedMediaEntry = { error: message, approxBytes: message.length };
        setCachedMedia(resolvedPath, entry);
        return entry;
      })
      .finally(() => {
        inFlightMedia.delete(resolvedPath);
      });
    inFlightMedia.set(resolvedPath, req);
    return req;
  }

  export function clearChatMediaCache(): void {
    mediaCache.clear();
    inFlightMedia.clear();
    totalCachedBytes = 0;
  }
</script>

<script lang="ts">
  import { untrack } from 'svelte';
  import {
    filePathBasename,
    formatLineRange,
    isExternalHttpUrl,
    parseInlineTokens,
    parseProseLines,
    resolveLocalFilePath,
    type CalloutKind,
    type InlineToken,
    type MediaKind,
  } from './markdown';

  interface Props {
    text: string;
    client: BackendClient;
    cwd?: string;
    mode?: 'prose' | 'inline';
    onOpenFileLink?: (filePath: string, lineStart?: number, lineEnd?: number) => void;
  }

  type MediaLoadState =
    | { status: 'loading' }
    | { status: 'ready'; preview: FilePreview }
    | { status: 'error'; error: string };

  let { text, client, cwd = '', mode = 'prose', onOpenFileLink }: Props = $props();

  let proseLines = $derived(mode === 'prose' ? parseProseLines(text) : []);
  let inlineTokens = $derived(mode === 'inline' ? parseInlineTokens(text) : []);

  let localMediaPaths = $derived.by<string[]>(() => {
    const paths = new Set<string>();
    const collect = (tokens: InlineToken[]): void => {
      for (const tok of tokens) {
        if (tok.kind === 'media' && !tok.external && tok.file) {
          const resolved = resolveLocalFilePath(tok.file.path, cwd);
          if (resolved) paths.add(resolved);
        } else if ((tok.kind === 'strong' || tok.kind === 'em' || tok.kind === 'del') && tok.children) {
          collect(tok.children);
        }
      }
    };
    if (mode === 'prose') {
      for (const line of proseLines) {
        if (line.kind === 'blank' || line.kind === 'hr') continue;
        if (line.kind === 'table') {
          for (const cell of line.headers) collect(cell);
          for (const row of line.rows) {
            for (const cell of row) collect(cell);
          }
        } else if (line.kind === 'callout') {
          for (const cl of line.lines) collect(cl);
        } else {
          collect(line.tokens);
        }
      }
    } else {
      collect(inlineTokens);
    }
    return Array.from(paths);
  });

  let mediaStates = $state<Record<string, MediaLoadState>>({});
  let brokenExternalSrcs = $state<Record<string, boolean>>({});

  $effect(() => {
    const paths = localMediaPaths;
    if (paths.length === 0) return;

    let cancelled = false;
    const currentStates = untrack(() => mediaStates);

    for (const resolvedPath of paths) {
      const cached = getCachedMedia(resolvedPath);
      if (cached) {
        const nextState: MediaLoadState = cached.preview
          ? { status: 'ready', preview: cached.preview }
          : { status: 'error', error: cached.error || 'Unable to preview file' };
        if (currentStates[resolvedPath]?.status !== nextState.status) {
          mediaStates = { ...untrack(() => mediaStates), [resolvedPath]: nextState };
        }
        continue;
      }

      const existing = currentStates[resolvedPath];
      if (existing && (existing.status === 'ready' || existing.status === 'error')) {
        continue;
      }

      if (!existing) {
        mediaStates = { ...untrack(() => mediaStates), [resolvedPath]: { status: 'loading' } };
      }
      void fetchLocalMedia(client, resolvedPath).then((entry) => {
        if (cancelled) return;
        const nextState: MediaLoadState = entry.preview
          ? { status: 'ready', preview: entry.preview }
          : { status: 'error', error: entry.error || 'Unable to preview file' };
        mediaStates = { ...untrack(() => mediaStates), [resolvedPath]: nextState };
      });
    }

    return () => {
      cancelled = true;
    };
  });

  function safeMediaDataUrl(preview: FilePreview): string | null {
    if (!preview.dataBase64) return null;
    const kind: string = preview.kind;
    const rawMime = (preview.mime || '').trim().toLowerCase();
    const fallback =
      kind === 'image'
        ? 'image/png'
        : kind === 'audio'
          ? 'audio/mpeg'
          : kind === 'video'
            ? 'video/mp4'
            : kind === 'pdf'
              ? 'application/pdf'
              : '';
    const mime = rawMime || fallback;
    if (!/^(?:image|audio|video)\/[a-z0-9.+-]+$|^application\/pdf$/i.test(mime)) {
      return null;
    }
    return `data:${mime};base64,${preview.dataBase64}`;
  }

  function formatBytes(bytes?: number): string {
    if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return '';
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }

  function labelAlreadyIncludesLine(label: string, lineStart?: number): boolean {
    if (!lineStart) return false;
    return new RegExp(`(?:#L|:)${lineStart}(?:-L?\\d+)?$`, 'i').test(label.trim());
  }

  function handleOpenFile(filePath: string, lineStart?: number, lineEnd?: number): void {
    const resolved = resolveLocalFilePath(filePath, cwd);
    if (!resolved) return;
    onOpenFileLink?.(resolved, lineStart, lineEnd);
  }

  function mediaFallbackLabel(mediaKind: MediaKind): string {
    switch (mediaKind) {
      case 'image':
        return 'Image';
      case 'audio':
        return 'Audio';
      case 'video':
        return 'Video';
      case 'pdf':
        return 'PDF';
      default:
        return 'File';
    }
  }

  function calloutTitle(kind: CalloutKind): string {
    switch (kind) {
      case 'note':
        return 'Note';
      case 'tip':
        return 'Tip';
      case 'important':
        return 'Important';
      case 'warning':
        return 'Warning';
      case 'caution':
        return 'Caution';
    }
  }
</script>

{#snippet renderTokens(tokens: InlineToken[])}
  {#each tokens as tok, tIdx (tIdx)}
    {#if tok.kind === 'text'}
      {tok.text}
    {:else if tok.kind === 'br'}
      <br />
    {:else if tok.kind === 'code'}
      <code class="inline-code" translate="no">{tok.text}</code>
    {:else if tok.kind === 'strong'}
      <strong>{#if tok.children}{@render renderTokens(tok.children)}{:else}{tok.text}{/if}</strong>
    {:else if tok.kind === 'em'}
      <em>{#if tok.children}{@render renderTokens(tok.children)}{:else}{tok.text}{/if}</em>
    {:else if tok.kind === 'del'}
      <del>{#if tok.children}{@render renderTokens(tok.children)}{:else}{tok.text}{/if}</del>
    {:else if tok.kind === 'link'}
      {#if tok.external && isExternalHttpUrl(tok.href)}
        <a
          class="md-ext-link"
          href={tok.href}
          target="_blank"
          rel="noopener noreferrer"
          title={tok.href}
        >
          <span>{tok.label}</span>
          <svg
            class="md-ext-icon"
            width="11"
            height="11"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"></path>
            <polyline points="15 3 21 3 21 9"></polyline>
            <line x1="10" y1="14" x2="21" y2="3"></line>
          </svg>
        </a>
      {:else if tok.file}
        {@const resolvedPath = resolveLocalFilePath(tok.file.path, cwd)}
        {@const lineRange = formatLineRange(tok.file.lineStart, tok.file.lineEnd)}
        {@const showLineBadge = Boolean(lineRange) && !labelAlreadyIncludesLine(tok.label, tok.file.lineStart)}
        <button
          type="button"
          class="md-file-chip"
          data-file-path={resolvedPath}
          title={lineRange ? `${resolvedPath} (${lineRange})` : resolvedPath}
          onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
        >
          <svg
            class="md-file-icon"
            width="12"
            height="12"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.9"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"></path>
            <polyline points="14 2 14 8 20 8"></polyline>
          </svg>
          <span class="md-file-label" translate="no">{tok.label || filePathBasename(tok.file.path)}</span>
          {#if showLineBadge}
            <span class="md-file-lines" translate="no">:{lineRange}</span>
          {/if}
        </button>
      {:else}
        {tok.label}
      {/if}
    {:else if tok.kind === 'media'}
      {#if tok.external && isExternalHttpUrl(tok.src)}
        {#if tok.mediaKind === 'image' && !brokenExternalSrcs[tok.src]}
          <span class="md-media-wrap">
            <a
              class="md-media-link"
              href={tok.src}
              target="_blank"
              rel="noopener noreferrer"
              title={tok.alt || tok.src}
            >
              <img
                class="md-img"
                src={tok.src}
                alt={tok.alt}
                loading="lazy"
                onerror={() => {
                  brokenExternalSrcs = { ...brokenExternalSrcs, [tok.src]: true };
                }}
              />
            </a>
            {#if tok.alt}
              <span class="md-media-caption">{tok.alt}</span>
            {/if}
          </span>
        {:else if tok.mediaKind === 'audio'}
          <span class="md-media-card">
            <span class="md-media-head">
              <span class="md-media-kind-badge">AUDIO</span>
              <span class="md-media-title truncate">{tok.alt || filePathBasename(tok.src)}</span>
              <a
                class="md-media-open"
                href={tok.src}
                target="_blank"
                rel="noopener noreferrer"
              >Open</a>
            </span>
            <audio class="md-audio" controls preload="metadata" src={tok.src}></audio>
          </span>
        {:else if tok.mediaKind === 'video'}
          <span class="md-media-card">
            <video class="md-video" controls preload="metadata" src={tok.src}>
              <track kind="captions" />
            </video>
            <span class="md-media-head">
              <span class="md-media-kind-badge">VIDEO</span>
              <span class="md-media-title truncate">{tok.alt || filePathBasename(tok.src)}</span>
              <a
                class="md-media-open"
                href={tok.src}
                target="_blank"
                rel="noopener noreferrer"
              >Open</a>
            </span>
          </span>
        {:else}
          <a
            class="md-ext-link"
            href={tok.src}
            target="_blank"
            rel="noopener noreferrer"
            title={tok.src}
          >
            <span>{tok.alt || filePathBasename(tok.src)}</span>
          </a>
        {/if}
      {:else if tok.file}
        {@const resolvedPath = resolveLocalFilePath(tok.file.path, cwd)}
        {@const displayName = tok.alt || filePathBasename(resolvedPath)}
        {@const state = mediaStates[resolvedPath] ?? { status: 'loading' }}
        {#if state.status === 'loading'}
          <span class="md-media-skeleton" role="status" aria-label={`Loading ${displayName}`}>
            <span class="md-skeleton-shimmer" aria-hidden="true"></span>
            <span class="md-skeleton-label truncate">Loading {displayName}…</span>
          </span>
        {:else if state.status === 'ready'}
          {@const preview = state.preview}
          {@const previewKind = preview.kind as string}
          {@const dataUrl = safeMediaDataUrl(preview)}
          {#if previewKind === 'image' && dataUrl}
            <span class="md-media-wrap">
              <button
                type="button"
                class="md-img-btn"
                title={`Open ${preview.name || displayName} in pane`}
                onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
              >
                <img class="md-img" src={dataUrl} alt={tok.alt || preview.name || displayName} />
              </button>
              <span class="md-media-caption">
                <span class="truncate">{tok.alt || preview.name || displayName}</span>
                {#if preview.size > 0}
                  <span class="md-media-meta">{formatBytes(preview.size)}</span>
                {/if}
              </span>
            </span>
          {:else if previewKind === 'audio' && dataUrl}
            <span class="md-media-card">
              <span class="md-media-head">
                <span class="md-media-kind-badge">AUDIO</span>
                <span class="md-media-title truncate" title={resolvedPath}>
                  {tok.alt || preview.name || displayName}
                </span>
                {#if preview.size > 0}
                  <span class="md-media-meta">{formatBytes(preview.size)}</span>
                {/if}
                <button
                  type="button"
                  class="md-media-open"
                  onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
                >Open</button>
              </span>
              <audio class="md-audio" controls preload="metadata" src={dataUrl}></audio>
            </span>
          {:else if previewKind === 'video' && dataUrl}
            <span class="md-media-card">
              <video class="md-video" controls preload="metadata" src={dataUrl}>
                <track kind="captions" />
              </video>
              <span class="md-media-head">
                <span class="md-media-kind-badge">VIDEO</span>
                <span class="md-media-title truncate" title={resolvedPath}>
                  {tok.alt || preview.name || displayName}
                </span>
                {#if preview.size > 0}
                  <span class="md-media-meta">{formatBytes(preview.size)}</span>
                {/if}
                <button
                  type="button"
                  class="md-media-open"
                  onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
                >Open</button>
              </span>
            </span>
          {:else if previewKind === 'pdf' || tok.mediaKind === 'pdf'}
            <button
              type="button"
              class="md-pdf-card"
              title={`Open PDF ${resolvedPath}`}
              onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
            >
              <span class="md-pdf-badge">PDF</span>
              <span class="md-pdf-info">
                <span class="md-pdf-name truncate">{tok.alt || preview.name || displayName}</span>
                <span class="md-pdf-sub truncate">
                  {preview.size > 0 ? `${formatBytes(preview.size)} · ` : ''}Click to open in viewer
                </span>
              </span>
            </button>
          {:else}
            <button
              type="button"
              class="md-media-fallback"
              title={resolvedPath}
              onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
            >
              <span class="md-media-kind-badge">{mediaFallbackLabel(tok.mediaKind)}</span>
              <span class="md-media-title truncate">{displayName}</span>
              {#if preview.message}
                <span class="md-media-meta truncate">{preview.message}</span>
              {:else if preview.size > 0}
                <span class="md-media-meta">{formatBytes(preview.size)}</span>
              {/if}
            </button>
          {/if}
        {:else}
          <button
            type="button"
            class="md-media-fallback is-error"
            title={`${resolvedPath}\n${state.error}`}
            onclick={() => handleOpenFile(tok.file!.path, tok.file!.lineStart, tok.file!.lineEnd)}
          >
            <span class="md-media-kind-badge">{mediaFallbackLabel(tok.mediaKind)}</span>
            <span class="md-media-title truncate">{displayName}</span>
            <span class="md-media-meta">Preview unavailable</span>
          </button>
        {/if}
      {/if}
    {/if}
  {/each}
{/snippet}

{#if mode === 'inline'}
  <div class="inline-markdown" data-slot="chat-markdown-inline">
    {@render renderTokens(inlineTokens)}
  </div>
{:else if proseLines.length > 0}
  <div class="prose-block" data-slot="chat-markdown">
    {#each proseLines as line, lIdx (lIdx)}
      {#if line.kind === 'blank'}
        <div class="prose-gap" aria-hidden="true"></div>
      {:else if line.kind === 'hr'}
        <hr class="prose-hr" />
      {:else if line.kind === 'table'}
        <div class="prose-table-wrap">
          <table class="prose-table">
            <thead>
              <tr>
                {#each line.headers as headerCell, cIdx (cIdx)}
                  <th style:text-align={line.alignments[cIdx] ?? undefined}>
                    {@render renderTokens(headerCell)}
                  </th>
                {/each}
              </tr>
            </thead>
            {#if line.rows.length > 0}
              <tbody>
                {#each line.rows as row, rIdx (rIdx)}
                  <tr>
                    {#each row as cell, cIdx (cIdx)}
                      <td style:text-align={line.alignments[cIdx] ?? undefined}>
                        {@render renderTokens(cell)}
                      </td>
                    {/each}
                  </tr>
                {/each}
              </tbody>
            {/if}
          </table>
        </div>
      {:else if line.kind === 'heading'}
        <div class="prose-heading level-{line.level}" role="heading" aria-level={line.level}>
          {@render renderTokens(line.tokens)}
        </div>
      {:else if line.kind === 'callout'}
        <div class="prose-callout callout-{line.callout}" role="note">
          <div class="prose-callout-title">{calloutTitle(line.callout)}</div>
          {#if line.lines.length > 0}
            <div class="prose-callout-body">
              {#each line.lines as cTokens, cIdx (cIdx)}
                {#if cTokens.length === 0}
                  <div class="prose-callout-gap" aria-hidden="true"></div>
                {:else}
                  <p class="prose-para">{@render renderTokens(cTokens)}</p>
                {/if}
              {/each}
            </div>
          {/if}
        </div>
      {:else if line.kind === 'quote'}
        <div class="prose-quote" style:margin-left="{((line.depth ?? 1) - 1) * 12}px">
          {@render renderTokens(line.tokens)}
        </div>
      {:else if line.kind === 'task'}
        <div class="prose-task" class:is-checked={line.checked} style:padding-left="{line.indent * 16}px">
          <span class="task-box" class:checked={line.checked} aria-hidden="true">
            {#if line.checked}
              <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round">
                <polyline points="20 6 9 17 4 12"></polyline>
              </svg>
            {/if}
          </span>
          <span class="bullet-body">
            {@render renderTokens(line.tokens)}
          </span>
        </div>
      {:else if line.kind === 'ordered'}
        <div class="prose-ordered" style:padding-left="{line.indent * 16}px">
          <span class="ordered-marker" aria-hidden="true">{line.marker}</span>
          <span class="bullet-body">
            {@render renderTokens(line.tokens)}
          </span>
        </div>
      {:else if line.kind === 'bullet'}
        <div class="prose-bullet indent-{Math.min(2, line.indent)}" style:padding-left="{line.indent * 16}px">
          <span class="bullet-dot" aria-hidden="true"></span>
          <span class="bullet-body">
            {@render renderTokens(line.tokens)}
          </span>
        </div>
      {:else}
        <p class="prose-para">
          {@render renderTokens(line.tokens)}
        </p>
      {/if}
    {/each}
  </div>
{/if}

<style>
  .inline-markdown {
    margin: 0;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
    font-size: calc(var(--tui-font-size, 13px) * 1.05);
    font-weight: inherit;
    line-height: 1.55;
    color: var(--fg);
  }

  .prose-block {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
    font-size: calc(var(--tui-font-size, 13px) * 1.05);
    line-height: 1.62;
    color: var(--fg);
    word-break: break-word;
  }

  .prose-gap {
    height: 6px;
    flex-shrink: 0;
  }

  .prose-para {
    margin: 0;
    white-space: pre-wrap;
  }

  .prose-heading {
    margin: 4px 0 2px;
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--fg);
    text-wrap: balance;
  }

  .prose-heading.level-1 {
    font-size: 1.24em;
    line-height: 1.32;
    padding-bottom: 4px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 60%, transparent));
  }

  .prose-heading.level-2 {
    font-size: 1.13em;
    line-height: 1.38;
  }

  .prose-heading.level-3 {
    font-size: 1.04em;
    line-height: 1.44;
  }

  .prose-heading.level-4 {
    font-size: 0.98em;
    line-height: 1.48;
  }

  .prose-heading.level-5 {
    font-size: 0.92em;
    line-height: 1.48;
    color: var(--fg-muted);
  }

  .prose-heading.level-6 {
    font-size: 0.88em;
    line-height: 1.48;
    color: var(--fg-dim);
  }

  .prose-hr {
    width: 100%;
    height: 1px;
    margin: 8px 0;
    border: 0;
    background: var(--border, color-mix(in srgb, var(--fg) 14%, transparent));
  }

  /* GFM Tables */
  .prose-table-wrap {
    width: 100%;
    max-width: 100%;
    overflow-x: auto;
    margin: 6px 0;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 70%, transparent));
    border-radius: var(--radius-md, 8px);
    background: color-mix(in srgb, var(--bg-elevated) 55%, var(--bg));
  }

  .prose-table {
    width: max-content;
    min-width: 100%;
    border-collapse: collapse;
    font-size: 0.94em;
    line-height: 1.48;
    font-variant-numeric: tabular-nums;
  }

  .prose-table th,
  .prose-table td {
    padding: 7px 12px;
    text-align: left;
    vertical-align: top;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-right: 1px solid color-mix(in srgb, var(--border-subtle, var(--border)) 45%, transparent);
    word-break: normal;
    overflow-wrap: break-word;
  }

  .prose-table th:last-child,
  .prose-table td:last-child {
    border-right: 0;
  }

  .prose-table thead th {
    background: var(--bg-elevated, var(--bg-surface));
    color: var(--fg);
    font-weight: 600;
    border-bottom: 1px solid var(--border, color-mix(in srgb, var(--fg) 16%, transparent));
  }

  .prose-table tbody tr:last-child td {
    border-bottom: 0;
  }

  .prose-table tbody tr:hover td {
    background: var(--bg-hover, color-mix(in srgb, var(--fg) 4%, transparent));
  }

  /* GitHub / Gemini callout alerts */
  .prose-callout {
    margin: 6px 0;
    padding: 8px 12px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, var(--border));
    border-left-width: 3px;
    background: color-mix(in srgb, var(--bg-elevated) 70%, var(--bg));
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .prose-callout.callout-note {
    border-left-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 7%, var(--bg-elevated));
  }

  .prose-callout.callout-tip {
    border-left-color: var(--ok);
    background: color-mix(in srgb, var(--ok) 7%, var(--bg-elevated));
  }

  .prose-callout.callout-important {
    border-left-color: var(--syn-function, var(--accent));
    background: color-mix(in srgb, var(--syn-function, var(--accent)) 7%, var(--bg-elevated));
  }

  .prose-callout.callout-warning {
    border-left-color: var(--warn);
    background: color-mix(in srgb, var(--warn) 8%, var(--bg-elevated));
  }

  .prose-callout.callout-caution {
    border-left-color: var(--syn-del, var(--err));
    background: color-mix(in srgb, var(--syn-del, var(--err)) 8%, var(--bg-elevated));
  }

  .prose-callout-title {
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    color: var(--fg);
  }

  .prose-callout.callout-note .prose-callout-title {
    color: var(--accent);
  }

  .prose-callout.callout-tip .prose-callout-title {
    color: var(--ok);
  }

  .prose-callout.callout-important .prose-callout-title {
    color: var(--syn-function, var(--accent));
  }

  .prose-callout.callout-warning .prose-callout-title {
    color: var(--warn);
  }

  .prose-callout.callout-caution .prose-callout-title {
    color: var(--syn-del, var(--err));
  }

  .prose-callout-body {
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .prose-callout-gap {
    height: 4px;
  }

  .prose-quote {
    margin: 2px 0;
    padding: 3px 12px;
    border-left: 2px solid var(--border-strong);
    color: var(--fg-muted);
    white-space: pre-wrap;
  }

  .prose-quote + .prose-quote {
    margin-top: -4px;
    padding-top: 2px;
  }

  .prose-bullet,
  .prose-ordered,
  .prose-task {
    display: flex;
    align-items: flex-start;
    gap: 9px;
  }

  .bullet-dot {
    width: 4.5px;
    height: 4.5px;
    border-radius: 50%;
    background: var(--fg-dim);
    margin-top: 0.62em;
    flex-shrink: 0;
  }

  .prose-bullet.indent-1 .bullet-dot {
    background: transparent;
    border: 1.25px solid var(--fg-dim);
  }

  .prose-bullet.indent-2 .bullet-dot {
    border-radius: 1px;
    background: var(--fg-dim);
  }

  .ordered-marker {
    min-width: 18px;
    font-family: var(--font-mono);
    font-size: 0.9em;
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    text-align: right;
    flex-shrink: 0;
  }

  .task-box {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 14px;
    height: 14px;
    margin-top: 0.25em;
    border-radius: 3px;
    border: 1px solid var(--border-strong, var(--border));
    background: transparent;
    color: var(--accent-fg, #fff);
    flex-shrink: 0;
  }

  .task-box.checked {
    border-color: var(--ok);
    background: var(--ok);
    color: var(--bg, #0b0c0f);
  }

  .prose-task.is-checked .bullet-body {
    color: var(--fg-muted);
  }

  .bullet-body {
    flex: 1;
    min-width: 0;
    white-space: pre-wrap;
  }

  .prose-block strong,
  .inline-markdown strong {
    font-weight: 600;
    color: var(--fg);
  }

  .prose-block em,
  .inline-markdown em {
    font-style: italic;
  }

  .prose-block del,
  .inline-markdown del {
    text-decoration: line-through;
    color: var(--fg-muted);
  }

  .inline-code {
    font-family: var(--font-mono);
    font-size: 0.89em;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg);
  }

  /* Native clickable file chip */
  .md-file-chip {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    max-width: 100%;
    vertical-align: baseline;
    padding: 1px 7px 1px 6px;
    margin: 0 1px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid color-mix(in srgb, var(--accent) 28%, var(--border-subtle, var(--border)));
    background: color-mix(in srgb, var(--accent) 9%, var(--bg-elevated));
    color: var(--accent);
    font-family: var(--font-mono);
    font-size: 0.87em;
    line-height: 1.45;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      border-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .md-file-chip:hover {
    background: color-mix(in srgb, var(--accent) 16%, var(--bg-elevated));
    border-color: color-mix(in srgb, var(--accent) 52%, transparent);
  }

  .md-file-chip:focus-visible,
  .md-img-btn:focus-visible,
  .md-pdf-card:focus-visible,
  .md-media-fallback:focus-visible,
  .md-media-open:focus-visible,
  .md-ext-link:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .md-file-icon {
    flex-shrink: 0;
    opacity: 0.85;
  }

  .md-file-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .md-file-lines {
    font-size: 0.9em;
    font-variant-numeric: tabular-nums;
    padding: 0 4px;
    border-radius: var(--radius-xs, 4px);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    color: var(--accent);
    flex-shrink: 0;
  }

  /* External link */
  .md-ext-link {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    color: var(--accent);
    text-decoration: underline;
    text-decoration-color: color-mix(in srgb, var(--accent) 45%, transparent);
    text-underline-offset: 2px;
    border-radius: var(--radius-xs, 4px);
  }

  .md-ext-link:hover {
    text-decoration-color: var(--accent);
  }

  .md-ext-icon {
    flex-shrink: 0;
    opacity: 0.72;
  }

  /* Inline images & rich media cards */
  .md-media-wrap {
    display: inline-flex;
    flex-direction: column;
    gap: 5px;
    margin: 6px 0;
    max-width: min(520px, 100%);
    vertical-align: top;
  }

  .md-img-btn,
  .md-media-link {
    display: inline-block;
    padding: 0;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 60%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, var(--bg-elevated));
    overflow: hidden;
    cursor: pointer;
    line-height: 0;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .md-img-btn:hover,
  .md-media-link:hover {
    border-color: var(--accent);
  }

  .md-img {
    display: block;
    max-width: 100%;
    max-height: 360px;
    width: auto;
    height: auto;
    object-fit: contain;
  }

  .md-media-caption {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    font-size: 11.5px;
    color: var(--fg-muted);
    padding: 0 2px;
  }

  .md-media-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin: 6px 0;
    padding: 10px 12px;
    max-width: min(520px, 100%);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 60%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 70%, var(--bg)));
  }

  .md-media-head {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    font-size: 12px;
  }

  .md-media-kind-badge {
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.03em;
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 14%, transparent));
    color: var(--accent);
    flex-shrink: 0;
  }

  .md-media-title {
    flex: 1 1 auto;
    min-width: 0;
    color: var(--fg);
    font-weight: 500;
  }

  .md-media-meta {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .md-media-open {
    padding: 2px 8px;
    font-size: 11px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, var(--border));
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg-muted);
    text-decoration: none;
    cursor: pointer;
    flex-shrink: 0;
  }

  .md-media-open:hover {
    color: var(--fg);
    border-color: var(--border);
    background: var(--bg-hover);
  }

  .md-audio {
    width: 100%;
    height: 36px;
  }

  .md-video {
    display: block;
    width: 100%;
    max-height: 340px;
    border-radius: var(--radius-sm, 6px);
    background: #000;
  }

  /* Compact PDF card */
  .md-pdf-card {
    display: inline-flex;
    align-items: center;
    gap: 10px;
    margin: 6px 0;
    padding: 9px 13px;
    max-width: min(420px, 100%);
    text-align: left;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 60%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 70%, var(--bg)));
    color: var(--fg);
    cursor: pointer;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      background-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .md-pdf-card:hover {
    border-color: var(--accent);
    background: var(--bg-hover);
  }

  .md-pdf-badge {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 34px;
    height: 34px;
    border-radius: var(--radius-sm, 6px);
    background: var(--err-soft, color-mix(in srgb, var(--err) 14%, transparent));
    color: var(--err);
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 700;
    flex-shrink: 0;
  }

  .md-pdf-info {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .md-pdf-name {
    font-size: 12.5px;
    font-weight: 500;
    color: var(--fg);
  }

  .md-pdf-sub {
    font-size: 11px;
    color: var(--fg-muted);
  }

  /* Loading skeleton & graceful fallback */
  .md-media-skeleton {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    margin: 6px 0;
    padding: 8px 12px;
    max-width: min(360px, 100%);
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, var(--bg-elevated));
    font-size: 12px;
    color: var(--fg-muted);
  }

  .md-skeleton-shimmer {
    width: 14px;
    height: 14px;
    border-radius: 50%;
    background: color-mix(in srgb, var(--accent) 45%, transparent);
    flex-shrink: 0;
    animation: md-pulse 1.2s ease-in-out infinite;
  }

  .md-skeleton-label {
    min-width: 0;
  }

  .md-media-fallback {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    margin: 4px 0;
    padding: 6px 10px;
    max-width: min(460px, 100%);
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 60%, transparent));
    background: var(--bg-subtle, var(--bg-elevated));
    color: var(--fg);
    font-size: 12px;
    cursor: pointer;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      background-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .md-media-fallback:hover {
    border-color: var(--accent);
    background: var(--bg-hover);
  }

  .md-media-fallback.is-error .md-media-kind-badge {
    background: var(--err-soft, color-mix(in srgb, var(--err) 14%, transparent));
    color: var(--err);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @keyframes md-pulse {
    0%,
    100% {
      opacity: 0.9;
    }
    50% {
      opacity: 0.35;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .md-skeleton-shimmer {
      animation: none;
    }
  }
</style>
