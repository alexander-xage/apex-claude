<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import {
    clampFontSize,
    clampUIScale,
    DEFAULT_FONT_SIZE,
    DEFAULT_UI_SCALE,
    defaultSidebarPlacement,
    formatUIScalePercent,
    MAX_FONT_SIZE,
    MAX_UI_SCALE,
    MIN_FONT_SIZE,
    MIN_UI_SCALE,
    normalizeSidebarPlacement,
    SIDEBAR_SECTION_LABELS,
    SIDEBAR_SECTIONS,
    stepUIScale,
    UI_SCALE_PRESETS,
    UI_THEME_LABELS,
    UI_THEMES,
  } from './prefs';
  import type {
    AgentInfo,
    HarnessHealth,
    SidebarSectionId,
    SidebarSide,
    UIPrefs,
    UITheme,
  } from './types';

  interface Props {
    open: boolean;
    client: BackendClient;
    prefs: UIPrefs;
    agents: AgentInfo[];
    onUpdatePrefs: (next: UIPrefs) => void;
    onClose: () => void;
  }

  let { open, client, prefs, agents, onUpdatePrefs, onClose }: Props = $props();

  type SettingsTab = 'general' | 'sidebars' | 'harnesses' | 'shortcuts';
  let activeTab = $state<SettingsTab>('general');
  let healthList = $state<HarnessHealth[]>([]);
  let loading = $state(false);
  let error = $state<string | null>(null);
  let hasChecked = $state(false);

  let placement = $derived(
    normalizeSidebarPlacement(prefs.sidebarPlacement ?? defaultSidebarPlacement()),
  );

  async function runCheck(): Promise<void> {
    loading = true;
    error = null;
    try {
      healthList = await client.checkHarnessHealth();
      hasChecked = true;
    } catch (err) {
      error = formatError(err);
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    if (open && activeTab === 'harnesses' && !hasChecked && !loading) {
      void runCheck();
    }
  });

  function handleBackdropClick(event: MouseEvent): void {
    if (event.target === event.currentTarget) {
      onClose();
    }
  }

  function handleWindowKeydown(event: KeyboardEvent): void {
    if (!open) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    }
  }

  function setTheme(theme: UITheme): void {
    onUpdatePrefs({ ...prefs, theme });
  }

  function setFontSize(size: number): void {
    onUpdatePrefs({ ...prefs, fontSize: clampFontSize(size) });
  }

  function setUIScale(scale: number): void {
    onUpdatePrefs({ ...prefs, uiScale: clampUIScale(scale) });
  }

  function moveSection(section: SidebarSectionId, side: SidebarSide): void {
    onUpdatePrefs({
      ...prefs,
      sidebarPlacement: { ...placement, [section]: side },
      leftSidebarCollapsed: side === 'left' ? false : prefs.leftSidebarCollapsed,
      rightSidebarCollapsed: side === 'right' ? false : prefs.rightSidebarCollapsed,
    });
  }

  function statusLabel(status: HarnessHealth['status']): string {
    switch (status) {
      case 'ready':
        return 'ready';
      case 'auth-needed':
        return 'auth needed';
      case 'missing':
        return 'missing';
      default:
        return 'error';
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="backdrop" onclick={handleBackdropClick}>
    <div class="modal" role="dialog" aria-modal="true" aria-label="ApexCode Settings">
      <header class="modal-head">
        <div class="head-left">
          <span class="modal-title">SETTINGS</span>
          <div class="tab-nav" role="tablist" aria-label="Settings sections">
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'general'}
              class:selected={activeTab === 'general'}
              onclick={() => (activeTab = 'general')}
            >
              General & TUI
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'sidebars'}
              class:selected={activeTab === 'sidebars'}
              onclick={() => (activeTab = 'sidebars')}
            >
              Sidebars
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'harnesses'}
              class:selected={activeTab === 'harnesses'}
              onclick={() => (activeTab = 'harnesses')}
            >
              Harnesses
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'shortcuts'}
              class:selected={activeTab === 'shortcuts'}
              onclick={() => (activeTab = 'shortcuts')}
            >
              Shortcuts & /
            </button>
          </div>
        </div>
        <button type="button" class="close-btn" onclick={onClose} aria-label="Close settings">
          Esc ×
        </button>
      </header>

      <div class="modal-body">
        {#if activeTab === 'general'}
          <section class="section">
            <div class="section-title">APPEARANCE</div>

            <div class="pref-row">
              <span class="pref-label">Theme</span>
              <div class="btn-group">
                {#each UI_THEMES as t (t)}
                  <button
                    type="button"
                    class:selected={prefs.theme === t}
                    onclick={() => setTheme(t)}
                  >
                    {UI_THEME_LABELS[t]}
                  </button>
                {/each}
              </div>
            </div>

            <div class="pref-row">
              <span class="pref-label">Font Size ({prefs.fontSize}px)</span>
              <div class="control-row">
                <button
                  type="button"
                  disabled={prefs.fontSize <= MIN_FONT_SIZE}
                  onclick={() => setFontSize(prefs.fontSize - 1)}
                >
                  A−
                </button>
                <input
                  type="range"
                  min={MIN_FONT_SIZE}
                  max={MAX_FONT_SIZE}
                  step="1"
                  value={prefs.fontSize}
                  oninput={(e) => setFontSize(Number((e.currentTarget as HTMLInputElement).value))}
                />
                <button
                  type="button"
                  disabled={prefs.fontSize >= MAX_FONT_SIZE}
                  onclick={() => setFontSize(prefs.fontSize + 1)}
                >
                  A+
                </button>
                <button
                  type="button"
                  disabled={prefs.fontSize === DEFAULT_FONT_SIZE}
                  onclick={() => setFontSize(DEFAULT_FONT_SIZE)}
                >
                  Reset
                </button>
              </div>
            </div>

            <div class="pref-row">
              <span class="pref-label">UI Scale ({formatUIScalePercent(prefs.uiScale)})</span>
              <div class="control-row">
                <button
                  type="button"
                  disabled={prefs.uiScale <= MIN_UI_SCALE}
                  onclick={() => setUIScale(stepUIScale(prefs.uiScale, -1))}
                >
                  −
                </button>
                {#each UI_SCALE_PRESETS as preset (preset)}
                  <button
                    type="button"
                    class:selected={Math.abs(prefs.uiScale - preset) < 0.01}
                    onclick={() => setUIScale(preset)}
                  >
                    {formatUIScalePercent(preset)}
                  </button>
                {/each}
                <button
                  type="button"
                  disabled={prefs.uiScale >= MAX_UI_SCALE}
                  onclick={() => setUIScale(stepUIScale(prefs.uiScale, 1))}
                >
                  +
                </button>
                <button
                  type="button"
                  disabled={Math.abs(prefs.uiScale - DEFAULT_UI_SCALE) < 0.01}
                  onclick={() => setUIScale(DEFAULT_UI_SCALE)}
                >
                  Reset
                </button>
              </div>
            </div>
          </section>

          <section class="section">
            <div class="section-title">CHAT & TUI BEHAVIOR</div>

            <div class="pref-row">
              <div class="pref-desc">
                <span class="pref-label">[SYS] Status Logs</span>
                <span class="hint">Off by default: only [SYS] error messages appear in chat</span>
              </div>
              <button
                type="button"
                class:selected={Boolean(prefs.showSystemLogs)}
                onclick={() => onUpdatePrefs({ ...prefs, showSystemLogs: !prefs.showSystemLogs })}
              >
                {prefs.showSystemLogs ? 'Show all [SYS]' : 'Errors only'}
              </button>
            </div>

            <div class="pref-row">
              <div class="pref-desc">
                <span class="pref-label">Default ACP Harness</span>
                <span class="hint">Pre-selected harness when launching new threads</span>
              </div>
              <div class="btn-group">
                {#each agents as agent (agent.id)}
                  <button
                    type="button"
                    class:selected={(prefs.defaultHarness || agents[0]?.id || 'agy') === agent.id}
                    onclick={() => onUpdatePrefs({ ...prefs, defaultHarness: agent.id })}
                  >
                    {agent.name}
                  </button>
                {/each}
              </div>
            </div>
          </section>
        {:else if activeTab === 'sidebars'}
          <section class="section">
            <div class="section-title">SIDEBAR VISIBILITY</div>
            <div class="pref-row">
              <span class="pref-label">Left Sidebar (⌘B)</span>
              <button
                type="button"
                class:selected={!prefs.leftSidebarCollapsed}
                onclick={() =>
                  onUpdatePrefs({ ...prefs, leftSidebarCollapsed: !prefs.leftSidebarCollapsed })}
              >
                {prefs.leftSidebarCollapsed ? 'Hidden' : 'Visible'}
              </button>
            </div>
            <div class="pref-row">
              <span class="pref-label">Right Sidebar (⌘⇧B)</span>
              <button
                type="button"
                class:selected={!prefs.rightSidebarCollapsed}
                onclick={() =>
                  onUpdatePrefs({ ...prefs, rightSidebarCollapsed: !prefs.rightSidebarCollapsed })}
              >
                {prefs.rightSidebarCollapsed ? 'Hidden' : 'Visible'}
              </button>
            </div>
          </section>

          <section class="section">
            <div class="section-title">SUBCATEGORY PLACEMENT</div>
            {#each SIDEBAR_SECTIONS as sec (sec)}
              <div class="pref-row">
                <span class="pref-label">{SIDEBAR_SECTION_LABELS[sec]}</span>
                <div class="btn-group">
                  <button
                    type="button"
                    class:selected={placement[sec] === 'left'}
                    onclick={() => moveSection(sec, 'left')}
                  >
                    ← Left
                  </button>
                  <button
                    type="button"
                    class:selected={placement[sec] === 'right'}
                    onclick={() => moveSection(sec, 'right')}
                  >
                    Right →
                  </button>
                </div>
              </div>
            {/each}
          </section>
        {:else if activeTab === 'harnesses'}
          <section class="section">
            <div class="section-head-row">
              <span class="section-title">ACP HARNESS HEALTH</span>
              <button type="button" disabled={loading} onclick={() => void runCheck()}>
                {loading ? 'checking…' : '↻ Re-check'}
              </button>
            </div>

            {#if error}
              <div class="err">[err] {error}</div>
            {/if}

            {#if healthList.length === 0}
              <div class="muted">{loading ? 'Probing harnesses…' : 'No harnesses reported.'}</div>
            {:else}
              <ul class="health-list">
                {#each healthList as h (h.id)}
                  <li class="health-row">
                    <div class="health-top">
                      <span class="h-badge">{h.badge}</span>
                      <span class="h-name">{h.name}</span>
                      <span class="h-status status-{h.status}">{statusLabel(h.status)}</span>
                    </div>
                    {#if h.path}
                      <div class="h-meta">{h.path}{h.version ? ` · ${h.version}` : ''}</div>
                    {/if}
                    {#if h.detail && h.status !== 'ready'}
                      <div class="h-detail">{h.detail}</div>
                    {/if}
                  </li>
                {/each}
              </ul>
            {/if}
          </section>
        {:else}
          <section class="section">
            <div class="section-title">KEYBOARD SHORTCUTS</div>
            <div class="shortcut-grid">
              <span>⌘/Ctrl + T</span><span>New tab (launcher)</span>
              <span>⌘/Ctrl + Shift + T</span><span>New external window</span>
              <span>⌘/Ctrl + W</span><span>Close pane or tab</span>
              <span>⌘/Ctrl + D / ⇧D</span><span>Split pane right / down inside current tab</span>
              <span>⌘/Ctrl + [ / ]</span><span>Previous / next tab</span>
              <span>⌘/Ctrl + B / ⇧B</span><span>Toggle left / right sidebar</span>
              <span>⌘/Ctrl + K or ,</span><span>Open Settings</span>
              <span>⌘/Ctrl + Shift + O</span><span>Pop out / re-dock thread window</span>
              <span>⌘/Ctrl + = / − / 0</span><span>UI scale in / out / reset</span>
            </div>
          </section>

          <section class="section">
            <div class="section-title">CHAT SLASH COMMANDS</div>
            <div class="shortcut-grid">
              <span>/</span><span>Open ACP command & custom skills menu</span>
              <span>/rename &lt;title&gt;</span><span>Rename thread & window title</span>
              <span>/detach · /redock</span><span>Pop out or re-dock thread window</span>
              <span>/resume · /restart</span><span>Resume or start fresh ACP session</span>
              <span>/stop · /cancel</span><span>Stop session or cancel active turn</span>
              <span>/clear</span><span>Clear local chat scrollback</span>
              <span>/settings</span><span>Open Settings</span>
            </div>
          </section>
        {/if}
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
    z-index: 900;
    padding: 20px;
  }

  .modal {
    width: min(720px, 100%);
    max-height: min(620px, 90vh);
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
    gap: 12px;
    padding: 8px 12px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
  }

  .head-left {
    display: flex;
    align-items: center;
    gap: 14px;
    min-width: 0;
  }

  .modal-title {
    font-weight: 600;
    letter-spacing: 0.08em;
    font-size: 12px;
    color: var(--fg);
  }

  .tab-nav {
    display: flex;
    gap: 4px;
  }

  .tab-nav button {
    font-size: 11px;
    padding: 3px 8px;
    border-color: transparent;
    background: transparent;
    color: var(--fg-muted);
  }

  .tab-nav button.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: rgba(88, 166, 255, 0.1);
  }

  .close-btn {
    font-size: 11px;
    color: var(--fg-muted);
  }

  .modal-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 14px;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .section {
    display: flex;
    flex-direction: column;
    gap: 10px;
    border: 1px solid var(--border);
    padding: 10px 12px;
    background: var(--bg);
  }

  .section-head-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .section-title {
    font-size: 11px;
    letter-spacing: 0.08em;
    color: var(--fg-muted);
  }

  .pref-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .pref-desc {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .pref-label {
    font-size: 12px;
    color: var(--fg);
  }

  .hint {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .btn-group,
  .control-row {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  button.selected {
    border-color: var(--accent);
    color: var(--accent);
    background: rgba(88, 166, 255, 0.12);
  }

  .health-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .health-row {
    border: 1px solid var(--border);
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .health-top {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .h-badge {
    font-size: 10px;
    border: 1px solid var(--border);
    padding: 0 4px;
    color: var(--accent);
  }

  .h-name {
    font-weight: 600;
    flex: 1;
  }

  .h-status {
    font-size: 11px;
  }

  .status-ready {
    color: var(--ok);
  }
  .status-auth-needed {
    color: var(--warn);
  }
  .status-missing,
  .status-error {
    color: var(--err);
  }

  .h-meta,
  .h-detail,
  .muted {
    font-size: 11px;
    color: var(--fg-muted);
    word-break: break-all;
  }

  .err {
    color: var(--err);
    font-size: 12px;
  }

  .shortcut-grid {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 6px 16px;
    font-size: 12px;
  }

  .shortcut-grid span:nth-child(odd) {
    color: var(--accent);
    white-space: nowrap;
  }

  .shortcut-grid span:nth-child(even) {
    color: var(--fg-muted);
  }
</style>
