<script lang="ts">
  import ApexLogo from './ApexLogo.svelte';
  import { formatError, type BackendClient } from './backend';
  import ContextMenu from './ContextMenu.svelte';
  import {
    applyUIPrefsToDocument,
    DEFAULT_UI_SCALE,
    defaultUIPrefs,
    normalizeUIPrefsValue,
    stepUIScale,
  } from './prefs';
  import { SETTINGS_TABS, type SettingsTab } from './settingsCommands';
  import SettingsModal from './SettingsModal.svelte';
  import type { AgentInfo, UIPrefs, UIState, Workspace } from './types';

  interface Props {
    windowId: string;
    initialTab?: string;
    client: BackendClient;
  }

  let { windowId, initialTab = '', client }: Props = $props();

  const isMac =
    typeof navigator !== 'undefined' && /Mac/i.test(navigator.platform || navigator.userAgent);
  const isLinux =
    typeof navigator !== 'undefined' && /Linux/i.test(navigator.platform || navigator.userAgent);
  const isWindows =
    typeof navigator !== 'undefined' && /Win/i.test(navigator.platform || navigator.userAgent);
  const showFramelessControls = isLinux || isWindows;

  function mapSettingsTab(raw?: string): SettingsTab {
    const key = (raw ?? '').trim().toLowerCase();
    if (key === 'harnesses') return 'models';
    if (key === 'browser') return 'mcp';
    if ((SETTINGS_TABS as readonly string[]).includes(key)) {
      return key as SettingsTab;
    }
    return 'general';
  }

  let tabSeq = 0;
  let settingsTabRequest = $state<{ tab: SettingsTab; seq: number } | null>(null);
  let uiPrefs = $state<UIPrefs>(defaultUIPrefs());
  let agents = $state<AgentInfo[]>([]);
  let workspaces = $state<Workspace[]>([]);
  let activeWorkspaceId = $state('');
  let error = $state<string | null>(null);
  let appliedInitialTab = false;

  $effect(() => {
    if (!appliedInitialTab && initialTab) {
      appliedInitialTab = true;
      settingsTabRequest = { tab: mapSettingsTab(initialTab), seq: ++tabSeq };
    }
  });

  function handleUpdateUIPrefs(next: UIPrefs): void {
    const normalized = normalizeUIPrefsValue(next);
    uiPrefs = normalized;
    applyUIPrefsToDocument(normalized);
    void client.saveUIPrefs(normalized).catch((err) => {
      error = formatError(err);
    });
  }

  async function handleClose(): Promise<void> {
    try {
      await client.closeWindow(windowId || 'settings');
    } catch {
      if (typeof window !== 'undefined') {
        window.close();
      }
    }
  }

  async function handleMinimize(): Promise<void> {
    try {
      await client.minimizeWindow(windowId || 'settings');
    } catch {
      // Ignore in browser-only preview.
    }
  }

  async function handleToggleMaximize(): Promise<void> {
    try {
      await client.toggleMaximizeWindow(windowId || 'settings');
    } catch {
      // Ignore in browser-only preview.
    }
  }

  function handleWindowKeydown(event: KeyboardEvent): void {
    const mod = event.metaKey || event.ctrlKey;
    if (!mod || event.altKey) return;
    const lower = event.key.length === 1 ? event.key.toLowerCase() : event.key;
    if (!event.shiftKey && lower === 'w') {
      const closeMod = isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey || event.metaKey;
      if (closeMod) {
        event.preventDefault();
        void handleClose();
      }
      return;
    }
    if (event.key === '=' || event.key === '+') {
      event.preventDefault();
      handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, 1) });
      return;
    }
    if (event.key === '-' || event.key === '_') {
      event.preventDefault();
      handleUpdateUIPrefs({ ...uiPrefs, uiScale: stepUIScale(uiPrefs.uiScale, -1) });
      return;
    }
    if (!event.shiftKey && event.key === '0') {
      event.preventDefault();
      handleUpdateUIPrefs({ ...uiPrefs, uiScale: DEFAULT_UI_SCALE });
    }
  }

  $effect(() => {
    const offPrefs = client.onUIPrefsChanged((prefs) => {
      uiPrefs = prefs;
      applyUIPrefsToDocument(prefs);
    });
    const offWorkspaces = client.onWorkspacesChanged((list) => {
      workspaces = list;
      if (!list.some((w) => w.id === activeWorkspaceId)) {
        activeWorkspaceId = list[0]?.id ?? '';
      }
    });
    const offHarnesses = client.onHarnessesChanged(() => {
      void client
        .listAgents()
        .then((list) => {
          agents = list;
        })
        .catch(() => {});
    });
    const offNavigate = client.onSettingsNavigate((ev) => {
      if (ev.tab) {
        settingsTabRequest = { tab: mapSettingsTab(ev.tab), seq: ++tabSeq };
      }
    });

    void Promise.all([
      client.getUIState().catch(
        (): UIState => ({
          activeWorkspaceId: '',
          layoutJson: '',
          prefs: defaultUIPrefs(),
        }),
      ),
      client.listAgents().catch(() => [] as AgentInfo[]),
      client.listWorkspaces().catch(() => [] as Workspace[]),
    ]).then(([uiState, agentList, wsList]) => {
      uiPrefs = uiState.prefs;
      applyUIPrefsToDocument(uiPrefs);
      agents = agentList;
      workspaces = wsList;
      if (
        uiState.activeWorkspaceId &&
        wsList.some((w) => w.id === uiState.activeWorkspaceId)
      ) {
        activeWorkspaceId = uiState.activeWorkspaceId;
      } else {
        activeWorkspaceId = wsList[0]?.id ?? '';
      }
    });

    return () => {
      offPrefs();
      offWorkspaces();
      offHarnesses();
      offNavigate();
    };
  });
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<div class="settings-window" data-slot="settings-shell">
  <header class="settings-topbar" class:mac-inset={isMac} data-slot="settings-topbar">
    <div class="topbar-title">
      <ApexLogo variant="mark" accentCore={true} size={14} />
      <span>Settings</span>
    </div>

    {#if showFramelessControls}
      <div class="win-controls" aria-label="Window controls">
        <button
          type="button"
          class="win-ctrl-btn"
          title="Minimize window"
          aria-label="Minimize window"
          onclick={() => void handleMinimize()}
        >
          ─
        </button>
        <button
          type="button"
          class="win-ctrl-btn"
          title="Maximize or restore window"
          aria-label="Maximize or restore window"
          onclick={() => void handleToggleMaximize()}
        >
          □
        </button>
        <button
          type="button"
          class="win-ctrl-btn win-close-btn"
          title="Close Settings"
          aria-label="Close Settings"
          onclick={() => void handleClose()}
        >
          ×
        </button>
      </div>
    {/if}
  </header>

  {#if error}
    <div class="settings-error" role="alert">
      <span class="error-text">{error}</span>
      <button type="button" class="error-dismiss" onclick={() => (error = null)}>Dismiss</button>
    </div>
  {/if}

  <main class="settings-stage">
    <SettingsModal
      open={true}
      embedded={true}
      focused={true}
      {client}
      prefs={uiPrefs}
      {agents}
      {workspaces}
      {activeWorkspaceId}
      tabRequest={settingsTabRequest}
      onUpdatePrefs={handleUpdateUIPrefs}
      onClose={() => void handleClose()}
    />
  </main>
</div>

<ContextMenu />

<style>
  .settings-window {
    display: flex;
    flex-direction: column;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    overflow: hidden;
  }

  .settings-topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 0 12px;
    height: var(--topbar-min-height, 36px);
    min-height: var(--topbar-min-height, 36px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
    user-select: none;
    --wails-draggable: drag;
    -webkit-app-region: drag;
  }

  .settings-topbar.mac-inset {
    padding-left: var(--mac-traffic-inset, 78px);
  }

  .topbar-title {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    font-size: 12.5px;
    font-weight: 550;
    color: var(--fg-muted);
    letter-spacing: -0.01em;
  }

  .win-controls {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    --wails-draggable: no-drag;
    -webkit-app-region: no-drag;
  }

  .win-ctrl-btn {
    width: 28px;
    height: 24px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg-muted);
    font-size: 12px;
    line-height: 1;
    cursor: pointer;
    --wails-draggable: no-drag;
    -webkit-app-region: no-drag;
  }

  .win-ctrl-btn:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .win-close-btn:hover {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
  }

  .settings-error {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 6px 14px;
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-bottom: 1px solid color-mix(in srgb, var(--err) 28%, transparent);
    color: var(--err);
    font-size: 12px;
    flex-shrink: 0;
  }

  .error-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .error-dismiss {
    border: none;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    cursor: pointer;
    padding: 2px 6px;
    border-radius: var(--radius-xs, 4px);
  }

  .error-dismiss:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .settings-stage {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }
</style>
