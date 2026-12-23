<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import {
    clampFontSize,
    clampUIScale,
    DEFAULT_FONT_SIZE,
    DEFAULT_UI_SCALE,
    formatUIScalePercent,
    MAX_FONT_SIZE,
    MAX_UI_SCALE,
    MIN_FONT_SIZE,
    MIN_UI_SCALE,
    stepUIScale,
    UI_SCALE_PRESETS,
    UI_THEME_LABELS,
    UI_THEME_META,
    UI_THEMES,
  } from './prefs';
  import type { HarnessHealth, UIPrefs, UITheme } from './types';

  interface Props {
    open: boolean;
    client: BackendClient;
    prefs: UIPrefs;
    onUpdatePrefs: (next: UIPrefs) => void;
    onClose: () => void;
  }

  let { open, client, prefs, onUpdatePrefs, onClose }: Props = $props();

  let healthRows = $state<HarnessHealth[]>([]);
  let loading = $state(false);
  let error = $state<string | null>(null);
  let fetchSeq = 0;

  async function refreshHealth(): Promise<void> {
    const seq = ++fetchSeq;
    loading = true;
    error = null;
    try {
      const rows = await client.checkHarnessHealth();
      if (seq !== fetchSeq) return;
      healthRows = rows;
    } catch (err) {
      if (seq !== fetchSeq) return;
      error = formatError(err);
    } finally {
      if (seq === fetchSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    if (open) {
      void refreshHealth();
    }
  });

  function handleSelectTheme(theme: UITheme): void {
    if (prefs.theme === theme) return;
    onUpdatePrefs({ ...prefs, theme });
  }

  function handleSetFontSize(nextSize: number): void {
    const clamped = clampFontSize(nextSize);
    if (prefs.fontSize === clamped) return;
    onUpdatePrefs({ ...prefs, fontSize: clamped });
  }

  function handleSetUIScale(nextScale: number): void {
    const clamped = clampUIScale(nextScale);
    if (Math.abs(prefs.uiScale - clamped) < 0.001) return;
    onUpdatePrefs({ ...prefs, uiScale: clamped });
  }

  function statusLabel(status: HarnessHealth['status']): string {
    switch (status) {
      case 'ready':
        return 'Ready';
      case 'missing':
        return 'Missing';
      case 'auth-needed':
        return 'Auth Needed';
      case 'error':
        return 'Error';
    }
  }

  function handleKeydown(event: KeyboardEvent): void {
    if (!open) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    }
  }
</script>

<svelte:window onkeydown={handleKeydown} />

{#if open}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div
    class="backdrop"
    data-slot="modal-backdrop"
    role="dialog"
    aria-modal="true"
    aria-labelledby="harness-health-title"
    tabindex="-1"
    onclick={(e) => {
      if (e.target === e.currentTarget) {
        onClose();
      }
    }}
    onkeydown={handleKeydown}
  >
    <div class="modal" data-slot="modal-sheet">
      <header class="modal-head" data-slot="modal-header">
        <div class="head-title">
          <span class="head-icon" aria-hidden="true">
            <svg width="15" height="15" viewBox="0 0 16 16" fill="none">
              <path
                d="M2 8.5h2.5l1.75-4.25 3 7.5 1.75-3.25H14"
                stroke="currentColor"
                stroke-width="1.5"
                stroke-linecap="round"
                stroke-linejoin="round"
              />
            </svg>
          </span>
          <h2 id="harness-health-title" class="modal-heading">Harness Health &amp; Appearance</h2>
        </div>
        <button
          type="button"
          class="icon-close-btn"
          onclick={onClose}
          aria-label="Close harness health and appearance"
          title="Close (Esc)"
        >
          <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path
              d="M4 4l8 8M12 4l-8 8"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linecap="round"
            />
          </svg>
        </button>
      </header>

      <div class="modal-body" data-slot="modal-body">
        <!-- HARNESS HEALTH -->
        <section class="section" aria-labelledby="hh-harnesses-heading">
          <div class="section-head">
            <div class="section-title-wrap">
              <h3 id="hh-harnesses-heading" class="section-title">ACP Harnesses</h3>
              <span class="section-sub">Local CLI detection, version, and authentication health</span>
            </div>
            <button
              type="button"
              class="btn-secondary"
              disabled={loading}
              onclick={() => void refreshHealth()}
            >
              <svg
                width="13"
                height="13"
                viewBox="0 0 16 16"
                fill="none"
                aria-hidden="true"
                class:spin={loading}
              >
                <path
                  d="M13.5 8a5.5 5.5 0 1 1-1.35-3.6M13.5 2.75v2.75h-2.75"
                  stroke="currentColor"
                  stroke-width="1.45"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                />
              </svg>
              <span>{loading ? 'Checking…' : 'Refresh'}</span>
            </button>
          </div>

          {#if error}
            <div class="err-box" role="alert">
              <span class="err-tag">Error</span>
              <span class="err-msg">{error}</span>
            </div>
          {/if}

          <div aria-live="polite">
            {#if loading && healthRows.length === 0}
              <div class="empty-state">Probing agy, claude, codex…</div>
            {:else if healthRows.length === 0}
              <div class="empty-state">No harness status reported.</div>
            {:else}
              <ul class="health-list">
                {#each healthRows as row (row.id)}
                  <li class="health-row" data-state={row.status}>
                    <div class="health-top">
                      <span class="status-dot status-{row.status}" aria-hidden="true"></span>
                      <span class="pill" translate="no">{row.badge}</span>
                      <span class="h-name">{row.name}</span>
                      <span class="status-badge status-{row.status}">
                        {statusLabel(row.status)}
                      </span>
                      {#if row.version}
                        <span class="version truncate" title={row.version} translate="no">
                          {row.version}
                        </span>
                      {/if}
                    </div>

                    {#if row.path || row.detail}
                      <div class="health-meta">
                        {#if row.path}
                          <div class="path-well">
                            <span class="meta-key">Path</span>
                            <code class="meta-path truncate" title={row.path} translate="no">
                              {row.path}
                            </code>
                          </div>
                        {/if}
                        {#if row.detail}
                          <div class="detail-line">
                            <span class="meta-key">Info</span>
                            <span class="detail-text">{row.detail}</span>
                          </div>
                        {/if}
                      </div>
                    {/if}
                  </li>
                {/each}
              </ul>
            {/if}
          </div>
        </section>

        <!-- THEME & FONT CONTROLS -->
        <section class="section" aria-labelledby="hh-appearance-heading">
          <div class="section-head">
            <div class="section-title-wrap">
              <h3 id="hh-appearance-heading" class="section-title">Appearance</h3>
              <span class="section-sub">Persisted automatically across restarts</span>
            </div>
          </div>

          <div class="card-group">
            <div class="control-row control-row-stack">
              <div class="control-label-wrap">
                <span class="control-label">Color Theme</span>
                <span class="control-desc">Choose a dark or light palette for the workbench</span>
              </div>
              <div class="theme-group" role="radiogroup" aria-label="Color theme">
                {#each UI_THEMES as theme (theme)}
                  {@const meta = UI_THEME_META[theme]}
                  <button
                    type="button"
                    role="radio"
                    aria-checked={prefs.theme === theme}
                    data-state={prefs.theme === theme ? 'active' : 'inactive'}
                    class="theme-btn"
                    class:selected={prefs.theme === theme}
                    onclick={() => handleSelectTheme(theme)}
                  >
                    <span class="theme-swatches" aria-hidden="true">
                      <span class="swatch-dot" style="background: {meta.swatches[0]}"></span>
                      <span class="swatch-dot" style="background: {meta.swatches[1]}"></span>
                      <span class="swatch-dot" style="background: {meta.swatches[2]}"></span>
                    </span>
                    <span class="theme-name">{UI_THEME_LABELS[theme]}</span>
                  </button>
                {/each}
              </div>
            </div>

            <div class="control-row">
              <div class="control-label-wrap">
                <span class="control-label">Code Font Size</span>
                <span class="control-desc">Monospace size for code, diffs, and logs</span>
              </div>
              <div class="font-controls">
                <button
                  type="button"
                  class="step-btn"
                  aria-label="Decrease font size"
                  disabled={prefs.fontSize <= MIN_FONT_SIZE}
                  onclick={() => handleSetFontSize(prefs.fontSize - 1)}
                >
                  −
                </button>
                <input
                  type="range"
                  class="range-slider"
                  min={MIN_FONT_SIZE}
                  max={MAX_FONT_SIZE}
                  step="1"
                  value={prefs.fontSize}
                  aria-label="Monospace font size in pixels"
                  oninput={(e) =>
                    handleSetFontSize(Number((e.currentTarget as HTMLInputElement).value))}
                />
                <button
                  type="button"
                  class="step-btn"
                  aria-label="Increase font size"
                  disabled={prefs.fontSize >= MAX_FONT_SIZE}
                  onclick={() => handleSetFontSize(prefs.fontSize + 1)}
                >
                  +
                </button>
                <span class="font-readout">{prefs.fontSize}px</span>
                <button
                  type="button"
                  class="btn-ghost"
                  disabled={prefs.fontSize === DEFAULT_FONT_SIZE}
                  onclick={() => handleSetFontSize(DEFAULT_FONT_SIZE)}
                >
                  Reset
                </button>
              </div>
            </div>

            <div class="control-row control-row-stack">
              <div class="scale-top-row">
                <div class="control-label-wrap">
                  <span class="control-label">UI Scale</span>
                  <span class="control-desc">Interface zoom factor across panes and controls</span>
                </div>
                <div class="font-controls">
                  <button
                    type="button"
                    class="step-btn"
                    aria-label="Zoom out UI scale"
                    disabled={prefs.uiScale <= MIN_UI_SCALE}
                    onclick={() => handleSetUIScale(stepUIScale(prefs.uiScale, -1))}
                  >
                    −
                  </button>
                  <input
                    type="range"
                    class="range-slider"
                    min={MIN_UI_SCALE}
                    max={MAX_UI_SCALE}
                    step="0.05"
                    value={prefs.uiScale}
                    aria-label="UI scale zoom factor"
                    oninput={(e) =>
                      handleSetUIScale(Number((e.currentTarget as HTMLInputElement).value))}
                  />
                  <button
                    type="button"
                    class="step-btn"
                    aria-label="Zoom in UI scale"
                    disabled={prefs.uiScale >= MAX_UI_SCALE}
                    onclick={() => handleSetUIScale(stepUIScale(prefs.uiScale, 1))}
                  >
                    +
                  </button>
                  <span class="font-readout">{formatUIScalePercent(prefs.uiScale)}</span>
                  <button
                    type="button"
                    class="btn-ghost"
                    disabled={Math.abs(prefs.uiScale - DEFAULT_UI_SCALE) < 0.01}
                    onclick={() => handleSetUIScale(DEFAULT_UI_SCALE)}
                  >
                    Reset
                  </button>
                </div>
              </div>

              <div class="preset-track" role="group" aria-label="UI scale presets">
                {#each UI_SCALE_PRESETS as preset (preset)}
                  <button
                    type="button"
                    class="preset-btn"
                    class:selected={Math.abs(prefs.uiScale - preset) < 0.01}
                    onclick={() => handleSetUIScale(preset)}
                  >
                    {formatUIScalePercent(preset)}
                  </button>
                {/each}
              </div>
            </div>
          </div>
        </section>
      </div>
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    background: var(--backdrop);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
    z-index: 55;
    overscroll-behavior: contain;
    animation: hh-fade-in var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .modal {
    width: min(680px, calc(100vw - 32px));
    max-height: min(84vh, 760px);
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border);
    border-radius: var(--radius-xl, 14px);
    box-shadow:
      var(--shadow-lg, 0 20px 56px rgba(0, 0, 0, 0.48)),
      inset 0 1px 0 color-mix(in srgb, var(--fg) 6%, transparent);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    color: var(--fg);
    display: flex;
    flex-direction: column;
    overflow: hidden;
    overscroll-behavior: contain;
    animation: hh-pop-in 170ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .modal-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 14px 18px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    flex-shrink: 0;
  }

  .head-title {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
  }

  .head-icon {
    width: 26px;
    height: 26px;
    border-radius: var(--radius-sm, 6px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .modal-heading {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    letter-spacing: -0.01em;
    color: var(--fg);
    text-wrap: balance;
  }

  .icon-close-btn {
    width: 28px;
    height: 28px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-close-btn:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .icon-close-btn:focus-visible,
  .btn-secondary:focus-visible,
  .btn-ghost:focus-visible,
  .theme-btn:focus-visible,
  .step-btn:focus-visible,
  .preset-btn:focus-visible,
  .range-slider:focus-visible {
    outline: 2px solid transparent;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
    border-color: var(--accent);
  }

  .modal-body {
    padding: 20px 22px;
    overflow-y: auto;
    overscroll-behavior: contain;
    display: flex;
    flex-direction: column;
    gap: 22px;
    flex: 1 1 auto;
    min-height: 0;
  }

  .section {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .section-title-wrap {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .section-title {
    margin: 0;
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
    letter-spacing: -0.01em;
    text-wrap: balance;
  }

  .section-sub {
    font-size: 12px;
    color: var(--fg-muted);
  }

  .btn-secondary {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 5px 11px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    color: var(--fg);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-secondary:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .btn-ghost {
    padding: 4px 9px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-ghost:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .spin {
    animation: hh-spin 0.9s linear infinite;
  }

  .health-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .health-row {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 12px 14px;
    display: flex;
    flex-direction: column;
    gap: 9px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .health-row:hover {
    border-color: var(--border);
  }

  .health-top {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex-wrap: wrap;
  }

  .status-dot {
    width: 8px;
    height: 8px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .status-dot.status-ready {
    background: var(--ok);
    box-shadow: 0 0 0 3px var(--ok-soft, color-mix(in srgb, var(--ok) 16%, transparent));
  }

  .status-dot.status-auth-needed {
    background: var(--warn);
    box-shadow: 0 0 0 3px var(--warn-soft, color-mix(in srgb, var(--warn) 16%, transparent));
  }

  .status-dot.status-error {
    background: var(--err);
    box-shadow: 0 0 0 3px var(--err-soft, color-mix(in srgb, var(--err) 16%, transparent));
  }

  .pill {
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 7px;
    border-radius: var(--radius-xs, 4px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    flex-shrink: 0;
  }

  .h-name {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
    flex-shrink: 0;
  }

  .status-badge {
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid transparent;
    flex-shrink: 0;
    line-height: 1.3;
  }

  .status-badge.status-ready {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-color: color-mix(in srgb, var(--ok) 25%, transparent);
  }

  .status-badge.status-auth-needed {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-color: color-mix(in srgb, var(--warn) 25%, transparent);
  }

  .status-badge.status-missing {
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .status-badge.status-error {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 25%, transparent);
  }

  .version {
    margin-left: auto;
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
    color: var(--fg-muted);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-xs, 4px);
    padding: 1px 6px;
    max-width: 190px;
  }

  .health-meta {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .path-well {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 6px 10px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    min-width: 0;
  }

  .meta-key {
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-dim);
    flex-shrink: 0;
    min-width: 32px;
  }

  .meta-path {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg-muted);
    flex: 1 1 auto;
    min-width: 0;
  }

  .detail-line {
    display: flex;
    align-items: baseline;
    gap: 8px;
    padding: 0 2px;
    font-size: 12px;
    color: var(--fg-muted);
  }

  .detail-text {
    min-width: 0;
    line-height: 1.45;
  }

  .card-group {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    overflow: hidden;
  }

  .control-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 14px;
    flex-wrap: wrap;
    padding: 13px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .control-row:last-child {
    border-bottom: none;
  }

  .control-row-stack {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
  }

  .scale-top-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .control-label-wrap {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .control-label {
    color: var(--fg);
    font-size: 13px;
    font-weight: 500;
  }

  .control-desc {
    color: var(--fg-muted);
    font-size: 12px;
  }

  .theme-group {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 8px;
  }

  @media (max-width: 540px) {
    .theme-group {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }

  .theme-btn {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 7px 10px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    text-align: left;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .theme-btn:hover {
    background: var(--bg-hover);
    border-color: var(--border-strong);
    color: var(--fg);
  }

  .theme-btn.selected {
    border-color: var(--accent);
    color: var(--fg);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .theme-swatches {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding: 3px 4px;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .swatch-dot {
    width: 8px;
    height: 8px;
    border-radius: 2px;
    display: inline-block;
  }

  .theme-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }

  .font-controls {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  .step-btn {
    width: 26px;
    height: 26px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg);
    font-size: 13px;
    font-weight: 500;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .step-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .range-slider {
    padding: 0;
    border: 0;
    background: transparent;
    width: 116px;
    accent-color: var(--accent);
    cursor: pointer;
  }

  .font-readout {
    min-width: 44px;
    text-align: center;
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--fg);
    font-size: 12px;
    padding: 3px 6px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .preset-track {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    padding: 3px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    align-self: flex-end;
    flex-wrap: wrap;
  }

  .preset-btn {
    padding: 4px 10px;
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11.5px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .preset-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .preset-btn.selected {
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg);
    border-color: var(--border);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .err-box {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--err) 28%, transparent);
    border-radius: var(--radius-md, 8px);
    padding: 9px 12px;
    font-size: 12px;
    line-height: 1.45;
  }

  .err-tag {
    font-weight: 600;
    flex-shrink: 0;
  }

  .err-msg {
    min-width: 0;
    word-break: break-word;
  }

  .empty-state {
    padding: 18px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1px dashed var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    font-size: 12.5px;
    text-align: center;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @keyframes hh-fade-in {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }

  @keyframes hh-pop-in {
    from {
      opacity: 0;
      transform: translateY(-6px) scale(0.985);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  @keyframes hh-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .backdrop,
    .modal,
    .spin {
      animation: none;
    }

    .icon-close-btn,
    .btn-secondary,
    .btn-ghost,
    .health-row,
    .theme-btn,
    .step-btn,
    .preset-btn {
      transition: none;
    }
  }
</style>
