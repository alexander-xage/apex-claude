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
        return 'ready';
      case 'missing':
        return 'missing';
      case 'auth-needed':
        return 'auth needed';
      case 'error':
        return 'error';
    }
  }

  function handleKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    }
  }
</script>

{#if open}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div
    class="backdrop"
    role="dialog"
    aria-modal="true"
    aria-label="Harness Health and Appearance Settings"
    tabindex="-1"
    onclick={(e) => {
      if (e.target === e.currentTarget) {
        onClose();
      }
    }}
    onkeydown={handleKeydown}
  >
    <div class="modal">
      <header class="modal-head">
        <div class="head-title">
          <span class="glyph" aria-hidden="true">◆</span>
          <span>HARNESS HEALTH &amp; APPEARANCE</span>
        </div>
        <button type="button" class="mini" onclick={onClose} aria-label="Close">× Esc</button>
      </header>

      <div class="modal-body">
        <!-- HARNESS HEALTH -->
        <section class="section">
          <div class="section-head">
            <span>ACP HARNESSES</span>
            <button
              type="button"
              class="mini"
              disabled={loading}
              onclick={() => void refreshHealth()}
            >
              {loading ? 'checking…' : '↻ Refresh'}
            </button>
          </div>

          {#if error}
            <div class="err-box" role="alert">[err] {error}</div>
          {/if}

          {#if loading && healthRows.length === 0}
            <div class="muted">Probing agy, claude, codex, gemini…</div>
          {:else if healthRows.length === 0}
            <div class="muted">No harness status reported.</div>
          {:else}
            <ul class="health-list">
              {#each healthRows as row (row.id)}
                <li class="health-row">
                  <div class="health-top">
                    <span class="status-dot status-{row.status}" aria-hidden="true"></span>
                    <span class="pill">{row.badge}</span>
                    <span class="h-name">{row.name}</span>
                    <span class="status-badge status-{row.status}">{statusLabel(row.status)}</span>
                    {#if row.version}
                      <span class="version truncate" title={row.version}>{row.version}</span>
                    {/if}
                  </div>
                  <div class="health-meta">
                    {#if row.path}
                      <div class="meta-line truncate" title={row.path}>
                        <span class="meta-key">path</span>
                        <span>{row.path}</span>
                      </div>
                    {/if}
                    {#if row.detail}
                      <div class="meta-line">
                        <span class="meta-key">info</span>
                        <span>{row.detail}</span>
                      </div>
                    {/if}
                  </div>
                </li>
              {/each}
            </ul>
          {/if}
        </section>

        <!-- THEME & FONT CONTROLS -->
        <section class="section">
          <div class="section-head">
            <span>APPEARANCE</span>
            <span class="meta">persisted across restarts</span>
          </div>

          <div class="control-row">
            <span class="control-label">Theme</span>
            <div class="theme-group" role="radiogroup" aria-label="Color theme">
              {#each UI_THEMES as theme (theme)}
                <button
                  type="button"
                  role="radio"
                  aria-checked={prefs.theme === theme}
                  class="theme-btn"
                  class:selected={prefs.theme === theme}
                  onclick={() => handleSelectTheme(theme)}
                >
                  {UI_THEME_LABELS[theme]}
                </button>
              {/each}
            </div>
          </div>

          <div class="control-row">
            <span class="control-label">Font size</span>
            <div class="font-controls">
              <button
                type="button"
                class="mini"
                aria-label="Decrease font size"
                disabled={prefs.fontSize <= MIN_FONT_SIZE}
                onclick={() => handleSetFontSize(prefs.fontSize - 1)}
              >
                −
              </button>
              <input
                type="range"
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
                class="mini"
                aria-label="Increase font size"
                disabled={prefs.fontSize >= MAX_FONT_SIZE}
                onclick={() => handleSetFontSize(prefs.fontSize + 1)}
              >
                +
              </button>
              <span class="font-readout">{prefs.fontSize}px</span>
              <button
                type="button"
                class="mini"
                disabled={prefs.fontSize === DEFAULT_FONT_SIZE}
                onclick={() => handleSetFontSize(DEFAULT_FONT_SIZE)}
              >
                reset
              </button>
            </div>
          </div>

          <div class="control-row">
            <span class="control-label">UI scale</span>
            <div class="font-controls">
              <button
                type="button"
                class="mini"
                aria-label="Zoom out UI scale"
                disabled={prefs.uiScale <= MIN_UI_SCALE}
                onclick={() => handleSetUIScale(stepUIScale(prefs.uiScale, -1))}
              >
                −
              </button>
              <input
                type="range"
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
                class="mini"
                aria-label="Zoom in UI scale"
                disabled={prefs.uiScale >= MAX_UI_SCALE}
                onclick={() => handleSetUIScale(stepUIScale(prefs.uiScale, 1))}
              >
                +
              </button>
              <span class="font-readout">{formatUIScalePercent(prefs.uiScale)}</span>
              {#each UI_SCALE_PRESETS as preset (preset)}
                <button
                  type="button"
                  class="mini"
                  class:selected={Math.abs(prefs.uiScale - preset) < 0.01}
                  onclick={() => handleSetUIScale(preset)}
                >
                  {formatUIScalePercent(preset)}
                </button>
              {/each}
              <button
                type="button"
                class="mini"
                disabled={Math.abs(prefs.uiScale - DEFAULT_UI_SCALE) < 0.01}
                onclick={() => handleSetUIScale(DEFAULT_UI_SCALE)}
              >
                reset
              </button>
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
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 55;
  }

  .modal {
    width: min(640px, calc(100vw - 32px));
    max-height: 82vh;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .modal-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 7px 10px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
  }

  .head-title {
    display: flex;
    align-items: center;
    gap: 7px;
    font-size: 12px;
    font-weight: 600;
    letter-spacing: 0.05em;
  }

  .glyph {
    color: var(--accent);
  }

  .modal-body {
    padding: 12px;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .section {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-size: 11px;
    letter-spacing: 0.06em;
    color: var(--fg-muted);
    border-bottom: 1px solid var(--border);
    padding-bottom: 4px;
  }

  .health-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .health-row {
    border: 1px solid var(--border);
    background: var(--bg);
    padding: 7px 9px;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .health-top {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
  }

  .status-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .status-dot.status-ready {
    background: var(--ok);
  }

  .status-dot.status-auth-needed {
    background: var(--warn);
  }

  .status-dot.status-error {
    background: var(--err);
  }

  .pill {
    font-size: 10px;
    padding: 0 4px;
    border: 1px solid var(--border);
    color: var(--accent);
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  .h-name {
    font-weight: 600;
    flex-shrink: 0;
  }

  .status-badge {
    font-size: 10px;
    padding: 0 5px;
    border: 1px solid var(--border);
    flex-shrink: 0;
  }

  .status-badge.status-ready {
    color: var(--ok);
    border-color: var(--ok);
  }

  .status-badge.status-auth-needed {
    color: var(--warn);
    border-color: var(--warn);
  }

  .status-badge.status-missing {
    color: var(--fg-dim);
  }

  .status-badge.status-error {
    color: var(--err);
    border-color: var(--err);
  }

  .version {
    margin-left: auto;
    color: var(--fg-muted);
    font-size: 11px;
  }

  .health-meta {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding-left: 14px;
  }

  .meta-line {
    display: flex;
    gap: 6px;
    font-size: 11px;
    color: var(--fg-muted);
  }

  .meta-key {
    color: var(--fg-dim);
    flex-shrink: 0;
    width: 30px;
  }

  .control-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .control-label {
    color: var(--fg-muted);
    font-size: 12px;
    min-width: 76px;
  }

  .theme-group {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
  }

  .theme-btn {
    padding: 3px 9px;
    font-size: 12px;
  }

  .theme-btn.selected {
    border-color: var(--accent);
    color: var(--accent);
    background: var(--bg);
  }

  .font-controls {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .font-controls input[type='range'] {
    padding: 0;
    border: 0;
    width: 120px;
    accent-color: var(--accent);
  }

  .font-readout {
    min-width: 34px;
    text-align: right;
    color: var(--fg);
    font-size: 12px;
  }

  .mini {
    padding: 1px 7px;
    font-size: 11px;
  }

  .err-box {
    color: var(--err);
    border: 1px solid var(--err);
    padding: 5px 8px;
    font-size: 12px;
  }

  .muted {
    color: var(--fg-muted);
    font-size: 12px;
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
