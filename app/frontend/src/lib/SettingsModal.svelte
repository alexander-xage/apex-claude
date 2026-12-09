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
    ManagedHarnessStatus,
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
  let harnesses = $state<ManagedHarnessStatus[]>([]);
  let loading = $state(false);
  let busyHarnessId = $state<string | null>(null);
  let error = $state<string | null>(null);
  let signInNotice = $state<string | null>(null);
  let hasLoaded = $state(false);

  // Explicit user-permission confirmation state for installing a harness
  let confirmInstallId = $state<string | null>(null);
  let customBinaryPath = $state('');

  // Multi-account add & API key form state
  let addingAccountFor = $state<string | null>(null);
  let newAccountLabel = $state('');
  let editingKeyFor = $state<string | null>(null); // `${harnessId}:${accountId}`
  let apiKeyDraft = $state('');

  let placement = $derived(
    normalizeSidebarPlacement(prefs.sidebarPlacement ?? defaultSidebarPlacement()),
  );

  async function refreshHarnesses(): Promise<void> {
    loading = true;
    error = null;
    try {
      harnesses = await client.listHarnesses();
      hasLoaded = true;
    } catch (err) {
      error = formatError(err);
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    if (open && activeTab === 'harnesses' && !hasLoaded && !loading) {
      void refreshHarnesses();
    }
  });

  $effect(() => {
    if (!open) return;
    return client.onHarnessesChanged((list) => {
      harnesses = list;
      hasLoaded = true;
    });
  });

  // Re-probe auth status automatically when returning from Terminal after interactive sign-in.
  $effect(() => {
    if (!open || activeTab !== 'harnesses') return;
    const onFocus = (): void => {
      if (!loading) {
        void refreshHarnesses();
      }
    };
    window.addEventListener('focus', onFocus);
    return () => {
      window.removeEventListener('focus', onFocus);
    };
  });

  function beginInstall(h: ManagedHarnessStatus): void {
    error = null;
    signInNotice = null;
    confirmInstallId = h.id;
    customBinaryPath = h.detectedSource ?? '';
  }

  async function approveInstall(h: ManagedHarnessStatus): Promise<void> {
    busyHarnessId = h.id;
    error = null;
    signInNotice = null;
    try {
      await client.installHarness(h.id, h.installKind === 'binary' ? customBinaryPath.trim() : '');
      confirmInstallId = null;
      customBinaryPath = '';
      await refreshHarnesses();
    } catch (err) {
      error = formatError(err);
    } finally {
      busyHarnessId = null;
    }
  }

  async function handleUninstall(id: string): Promise<void> {
    busyHarnessId = id;
    error = null;
    try {
      await client.uninstallHarness(id);
      await refreshHarnesses();
    } catch (err) {
      error = formatError(err);
    } finally {
      busyHarnessId = null;
    }
  }

  async function handleAddAccount(harnessId: string): Promise<void> {
    const label = newAccountLabel.trim();
    if (!label) return;
    error = null;
    try {
      await client.addAccount(harnessId, label);
      newAccountLabel = '';
      addingAccountFor = null;
      await refreshHarnesses();
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleSetActiveAccount(harnessId: string, accountId: string): Promise<void> {
    error = null;
    try {
      await client.setActiveAccount(harnessId, accountId);
      await refreshHarnesses();
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleRemoveAccount(harnessId: string, accountId: string): Promise<void> {
    error = null;
    try {
      await client.removeAccount(harnessId, accountId);
      await refreshHarnesses();
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleLaunchSignIn(harnessId: string, accountId: string): Promise<void> {
    error = null;
    signInNotice = null;
    try {
      const res = await client.launchAccountSignIn(harnessId, accountId);
      signInNotice = res.launched
        ? `${res.detail}. Click Refresh once signed in.`
        : `Run in terminal: ${res.command}`;
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleSaveAPIKey(harnessId: string, accountId: string): Promise<void> {
    error = null;
    try {
      await client.setAccountAPIKey(harnessId, accountId, apiKeyDraft.trim());
      editingKeyFor = null;
      apiKeyDraft = '';
      await refreshHarnesses();
    } catch (err) {
      error = formatError(err);
    }
  }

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
            <div class="section-title">Chat</div>

            <div class="pref-row">
              <span class="pref-label">[SYS] Logs</span>
              <button
                type="button"
                class:selected={Boolean(prefs.showSystemLogs)}
                onclick={() => onUpdatePrefs({ ...prefs, showSystemLogs: !prefs.showSystemLogs })}
              >
                {prefs.showSystemLogs ? 'All' : 'Errors only'}
              </button>
            </div>

            <div class="pref-row">
              <span class="pref-label">Default Harness</span>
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
            <div class="section-title">Sidebars</div>
            <div class="pref-row">
              <span class="pref-label">Left</span>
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
              <span class="pref-label">Right</span>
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
            <div class="section-title">Placement</div>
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
              <span class="section-title">Harnesses</span>
              <button type="button" disabled={loading} onclick={() => void refreshHarnesses()}>
                {loading ? 'Checking…' : '↻ Refresh'}
              </button>
            </div>

            {#if error}
              <div class="err">[err] {error}</div>
            {/if}
            {#if signInNotice}
              <div class="notice">{signInNotice}</div>
            {/if}

            {#if harnesses.length === 0}
              <div class="muted">{loading ? 'Loading…' : 'None'}</div>
            {:else}
              <ul class="health-list">
                {#each harnesses as h (h.id)}
                  {@const busy = busyHarnessId === h.id}
                  <li class="health-row">
                    <div class="health-top">
                      <span class="h-badge">{h.badge}</span>
                      <span class="h-name">{h.name}</span>
                      <span class="h-status" class:status-ready={h.installed} class:status-missing={!h.installed}>
                        {h.installed ? (h.version ? `Installed · ${h.version}` : 'Installed') : 'Not installed'}
                      </span>
                      <div class="btn-group">
                        {#if h.installed}
                          <button type="button" disabled={busy} onclick={() => beginInstall(h)}>
                            {busy ? 'Installing…' : 'Reinstall'}
                          </button>
                          <button type="button" disabled={busy} onclick={() => void handleUninstall(h.id)}>
                            Uninstall
                          </button>
                        {:else}
                          <button
                            type="button"
                            class="selected"
                            disabled={busy}
                            onclick={() => beginInstall(h)}
                          >
                            {busy ? 'Installing…' : 'Install'}
                          </button>
                        {/if}
                      </div>
                    </div>

                    {#if confirmInstallId === h.id}
                      <div class="perm-box">
                        <div class="perm-cmd">{h.installSummary}</div>
                        {#if h.installKind === 'binary'}
                          <input
                            type="text"
                            bind:value={customBinaryPath}
                            placeholder="/path/to/agy"
                            aria-label="Binary path"
                          />
                        {/if}
                        <div class="btn-group">
                          <button
                            type="button"
                            class="selected"
                            disabled={busy}
                            onclick={() => void approveInstall(h)}
                          >
                            {busy ? 'Installing…' : 'Approve & Install'}
                          </button>
                          <button type="button" disabled={busy} onclick={() => (confirmInstallId = null)}>
                            Cancel
                          </button>
                        </div>
                      </div>
                    {/if}

                    {#if h.installed}
                      <div class="accounts-block">
                        <div class="accounts-head">
                          <span class="section-title">Accounts</span>
                          <button
                            type="button"
                            onclick={() => {
                              addingAccountFor = addingAccountFor === h.id ? null : h.id;
                              newAccountLabel = '';
                            }}
                          >
                            + Account
                          </button>
                        </div>

                        {#if addingAccountFor === h.id}
                          <form
                            class="inline-form"
                            onsubmit={(e) => {
                              e.preventDefault();
                              void handleAddAccount(h.id);
                            }}
                          >
                            <input
                              type="text"
                              bind:value={newAccountLabel}
                              placeholder="Account name (e.g. Work)"
                              required
                            />
                            <button type="submit" class="selected">Add</button>
                            <button type="button" onclick={() => (addingAccountFor = null)}>Cancel</button>
                          </form>
                        {/if}

                        {#if h.accounts.length === 0}
                          <div class="muted">No accounts</div>
                        {:else}
                          <ul class="account-list">
                            {#each h.accounts as acc (acc.id)}
                              {@const keyId = `${h.id}:${acc.id}`}
                              <li class="account-row">
                                <div class="account-top">
                                  <button
                                    type="button"
                                    class="acc-select"
                                    class:selected={acc.active}
                                    onclick={() => void handleSetActiveAccount(h.id, acc.id)}
                                  >
                                    {acc.active ? '●' : '○'} {acc.label}
                                  </button>
                                  <span
                                    class="h-status"
                                    class:status-ready={acc.authStatus === 'ready'}
                                    class:status-auth-needed={acc.authStatus !== 'ready'}
                                  >
                                    {acc.authStatus === 'ready'
                                      ? acc.authDetail
                                        ? `Ready · ${acc.authDetail}`
                                        : 'Ready'
                                      : 'Sign in needed'}
                                  </span>
                                  <div class="btn-group">
                                    <button
                                      type="button"
                                      onclick={() => void handleLaunchSignIn(h.id, acc.id)}
                                    >
                                      Sign In
                                    </button>
                                    <button
                                      type="button"
                                      onclick={() => {
                                        editingKeyFor = editingKeyFor === keyId ? null : keyId;
                                        apiKeyDraft = '';
                                      }}
                                    >
                                      {acc.hasApiKey ? 'Key ✓' : 'API Key'}
                                    </button>
                                    <button
                                      type="button"
                                      onclick={() => void handleRemoveAccount(h.id, acc.id)}
                                    >
                                      ×
                                    </button>
                                  </div>
                                </div>

                                {#if editingKeyFor === keyId}
                                  <form
                                    class="inline-form"
                                    onsubmit={(e) => {
                                      e.preventDefault();
                                      void handleSaveAPIKey(h.id, acc.id);
                                    }}
                                  >
                                    <input
                                      type="password"
                                      bind:value={apiKeyDraft}
                                      placeholder={`${h.authEnvKey} (blank to clear)`}
                                    />
                                    <button type="submit" class="selected">Save</button>
                                    <button type="button" onclick={() => (editingKeyFor = null)}>Cancel</button>
                                  </form>
                                {/if}
                              </li>
                            {/each}
                          </ul>
                        {/if}
                      </div>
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

  .pref-label {
    font-size: 12px;
    color: var(--fg);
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
  .status-missing {
    color: var(--err);
  }

  .muted {
    font-size: 11px;
    color: var(--fg-muted);
    word-break: break-all;
  }

  .err {
    color: var(--err);
    font-size: 12px;
  }

  .notice {
    color: var(--accent);
    font-size: 11px;
    border: 1px solid var(--border);
    padding: 6px 8px;
    word-break: break-all;
  }

  .perm-box {
    margin-top: 6px;
    padding: 8px;
    border: 1px solid var(--accent);
    background: var(--bg-elevated);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .perm-cmd {
    font-size: 11px;
    color: var(--fg-muted);
    word-break: break-all;
  }

  .accounts-block {
    margin-top: 8px;
    padding-top: 8px;
    border-top: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .accounts-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .account-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .account-row {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 4px 6px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .account-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .acc-select {
    background: transparent;
    border-color: transparent;
    padding: 2px 6px;
    font-size: 12px;
  }

  .inline-form {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .inline-form input {
    flex: 1;
    min-width: 0;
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
