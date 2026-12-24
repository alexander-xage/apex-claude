<script lang="ts">
  import ApexLogo from './ApexLogo.svelte';
  import ApexSelect from './ApexSelect.svelte';
  import VaultPane from './VaultPane.svelte';
  import { formatError, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import {
    buildExternalMCPConfigSnippet,
    maskBearerToken,
    resolveExternalMCPUrl,
  } from './vault';
  import {
    defaultEffortForHarness,
    defaultModelForHarness,
    effortsForModel,
    modelsForHarness,
  } from './models';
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
    UI_THEME_META,
    UI_THEMES,
  } from './prefs';
  import {
    buildSettingsCommandCompletions,
    SETTINGS_TABS,
    type SettingsCommandSuggestion,
    type SettingsTab,
  } from './settingsCommands';
  import type {
    ACPUIPrefs,
    AgentInfo,
    BrowserMCPConfig,
    BrowserMCPStatus,
    GlobalMCPServer,
    ManagedHarnessStatus,
    MCPTransport,
    ModelRepositorySnapshot,
    ProviderModelCatalog,
    SidebarSectionId,
    SidebarSide,
    UIPrefs,
    UITheme,
    VaultMCPConfig,
    VaultMCPStatus,
    VoiceConfig,
    VoiceStatus,
    Workspace,
  } from './types';

  interface Props {
    open: boolean;
    embedded?: boolean;
    focused?: boolean;
    client: BackendClient;
    prefs: UIPrefs;
    agents: AgentInfo[];
    workspaces?: Workspace[];
    activeWorkspaceId?: string;
    tabRequest?: { tab: SettingsTab; seq: number } | null;
    onUpdatePrefs: (next: UIPrefs) => void;
    onClose: () => void;
  }

  let {
    open,
    embedded = false,
    focused = true,
    client,
    prefs,
    agents,
    workspaces = [],
    activeWorkspaceId = '',
    tabRequest = null,
    onUpdatePrefs,
    onClose,
  }: Props = $props();

  type TuiSubTab = 'basic' | 'per-acp';

  let activeTab = $state<SettingsTab>('general');
  let activeTuiSubTab = $state<TuiSubTab>('basic');
  let lastAppliedTabSeq = $state(0);
  let vaultPaneRef = $state<{ closeForm: () => boolean } | null>(null);

  $effect(() => {
    if (tabRequest && tabRequest.seq !== lastAppliedTabSeq) {
      lastAppliedTabSeq = tabRequest.seq;
      activeTab = tabRequest.tab;
    }
  });
  let modalEl = $state<HTMLDivElement | null>(null);
  let harnesses = $state<ManagedHarnessStatus[]>([]);
  let modelRepo = $state<ModelRepositorySnapshot | null>(null);
  let mcpServers = $state<GlobalMCPServer[]>([]);
  let loading = $state(false);
  let probingHarnessId = $state<string | null>(null);
  let busyHarnessId = $state<string | null>(null);
  let error = $state<string | null>(null);
  let signInNotice = $state<string | null>(null);
  let hasLoaded = $state(false);
  let cmdInputEl = $state<HTMLInputElement | null>(null);
  let cmdText = $state('');
  let cmdFocused = $state(false);
  let cmdMenuDismissed = $state(false);
  let cmdActiveIdx = $state(0);

  let cmdMenuItems = $derived.by((): SettingsCommandSuggestion[] => {
    if (!cmdFocused || cmdMenuDismissed) return [];
    return buildSettingsCommandCompletions(cmdText, {
      activeTab,
      currentTheme: prefs.theme,
      currentScale: prefs.uiScale,
      currentFontSize: prefs.fontSize,
      defaultHarness: prefs.defaultHarness,
      agents,
      harnesses,
    });
  });

  $effect(() => {
    if (cmdActiveIdx >= cmdMenuItems.length) {
      cmdActiveIdx = 0;
    }
  });

  // Explicit user-permission confirmation state for installing a harness
  let confirmInstallId = $state<string | null>(null);
  let customBinaryPath = $state('');

  // Multi-account add & API key form state
  let addingAccountFor = $state<string | null>(null);
  let newAccountLabel = $state('');
  let editingKeyFor = $state<string | null>(null); // `${harnessId}:${accountId}`
  let apiKeyDraft = $state('');

  // Custom model registration form state
  let addingModelFor = $state<string | null>(null);
  let newModelId = $state('');
  let newModelName = $state('');

  // Global MCP server add/edit form state
  let mcpFormOpen = $state(false);
  let mcpEditId = $state('');
  let mcpName = $state('');
  let mcpTransport = $state<MCPTransport>('stdio');
  let mcpCommand = $state('');
  let mcpArgsText = $state('');
  let mcpEnvText = $state('');
  let mcpURL = $state('');
  let mcpHeadersText = $state('');
  let mcpBusy = $state(false);
  let mcpError = $state<string | null>(null);

  // Built-in MCP servers (apexcode-vault + apexcode-browser)
  let vaultMCP = $state<VaultMCPStatus>({
    internalEnabled: true,
    externalEnabled: false,
    externalPort: 18790,
    externalRunning: false,
    browserInternalEnabled: false,
    browserExternalEnabled: false,
  });
  let vaultPortDraft = $state('18790');
  let vaultMCPBusy = $state(false);
  let vaultMCPError = $state<string | null>(null);
  let vaultShowToken = $state(false);
  let vaultCopiedKey = $state<string | null>(null);
  let vaultCopyTimer: ReturnType<typeof setTimeout> | null = null;

  let browserMCP = $state<BrowserMCPStatus>({
    internalEnabled: false,
    externalEnabled: false,
    externalPort: 18791,
    externalRunning: false,
    engine: 'auto',
    activeEngine: '',
    availableEngines: [],
    embeddedCef: false,
    openTabs: 0,
  });
  let browserPortDraft = $state('18791');
  let browserEngineDraft = $state('auto');
  let browserCustomBinDraft = $state('');
  let browserMCPBusy = $state(false);
  let browserMCPError = $state<string | null>(null);
  let browserShowToken = $state(false);
  let browserCopiedKey = $state<string | null>(null);
  let browserCopyTimer: ReturnType<typeof setTimeout> | null = null;

  // Local Open-Source Voice Mode (whisper.cpp)
  const VOICE_LANGUAGE_OPTIONS = [
    { value: 'en', label: 'English (en)' },
    { value: 'auto', label: 'Auto-detect (multilingual models)' },
    { value: 'es', label: 'Spanish (es)' },
    { value: 'fr', label: 'French (fr)' },
    { value: 'de', label: 'German (de)' },
    { value: 'ja', label: 'Japanese (ja)' },
    { value: 'zh', label: 'Chinese (zh)' },
    { value: 'pt', label: 'Portuguese (pt)' },
    { value: 'ko', label: 'Korean (ko)' },
  ];
  let voiceStatus = $state<VoiceStatus>({
    config: {
      enabled: true,
      modelId: 'base.en',
      autoSend: false,
      livePreview: true,
      holdDelayMs: 300,
      language: 'en',
    },
    engineInstalled: false,
    engineKind: '',
    serverRunning: false,
    activeModelId: 'base.en',
    activeModelReady: false,
    downloading: false,
    downloadProgress: 0,
    models: [],
  });
  let voiceHoldDelayDraft = $state('300');
  let voiceCustomBinDraft = $state('');
  let voiceCustomUrlDraft = $state('');
  let voiceBusy = $state(false);
  let voiceError = $state<string | null>(null);
  let voiceLoaded = $state(false);

  function syncVoiceDrafts(st: VoiceStatus): void {
    voiceStatus = st;
    voiceHoldDelayDraft = String(st.config.holdDelayMs || 300);
    voiceCustomBinDraft = st.config.customBinaryPath ?? '';
    voiceCustomUrlDraft = st.config.customServerUrl ?? '';
    voiceLoaded = true;
  }

  async function refreshVoiceStatus(): Promise<void> {
    try {
      const st = await client.getVoiceStatus();
      syncVoiceDrafts(st);
    } catch (err) {
      voiceError = formatError(err);
    }
  }

  async function applyVoiceConfig(patch: Partial<VoiceConfig>): Promise<void> {
    if (voiceBusy) return;
    voiceBusy = true;
    voiceError = null;
    try {
      const parsedDelay = Number.parseInt(voiceHoldDelayDraft.trim(), 10);
      const nextCfg: VoiceConfig = {
        ...voiceStatus.config,
        holdDelayMs:
          patch.holdDelayMs ??
          (Number.isFinite(parsedDelay) && parsedDelay >= 100 && parsedDelay <= 2000
            ? parsedDelay
            : voiceStatus.config.holdDelayMs || 300),
        customBinaryPath:
          patch.customBinaryPath !== undefined
            ? patch.customBinaryPath
            : voiceCustomBinDraft.trim(),
        customServerUrl:
          patch.customServerUrl !== undefined
            ? patch.customServerUrl
            : voiceCustomUrlDraft.trim(),
        ...patch,
      };
      const updated = await client.updateVoiceConfig(nextCfg);
      syncVoiceDrafts(updated);
    } catch (err) {
      voiceError = formatError(err);
    } finally {
      voiceBusy = false;
    }
  }

  async function handleInstallVoiceEngine(): Promise<void> {
    if (voiceBusy || voiceStatus.downloading) return;
    voiceBusy = true;
    voiceError = null;
    try {
      const updated = await client.installVoiceEngine();
      syncVoiceDrafts(updated);
    } catch (err) {
      voiceError = formatError(err);
    } finally {
      voiceBusy = false;
    }
  }

  async function handleDownloadVoiceModel(modelId: string): Promise<void> {
    if (voiceBusy || voiceStatus.downloading) return;
    voiceBusy = true;
    voiceError = null;
    try {
      const updated = await client.downloadVoiceModel(modelId);
      syncVoiceDrafts(updated);
    } catch (err) {
      voiceError = formatError(err);
    } finally {
      voiceBusy = false;
    }
  }

  async function handleWarmUpVoice(): Promise<void> {
    if (voiceBusy) return;
    voiceBusy = true;
    voiceError = null;
    try {
      const updated = await client.warmUpVoice();
      syncVoiceDrafts(updated);
    } catch (err) {
      voiceError = formatError(err);
    } finally {
      voiceBusy = false;
    }
  }

  // Project & offload directory default drafts (General tab)
  let defaultProjectsDirDraft = $state('');
  let defaultOffloadRootDraft = $state('');
  let dirPickError = $state<string | null>(null);

  $effect(() => {
    defaultProjectsDirDraft = prefs.defaultProjectsDir ?? '';
    defaultOffloadRootDraft = prefs.defaultOffloadRoot ?? '';
  });

  function saveDirectoryPref(field: 'defaultProjectsDir' | 'defaultOffloadRoot', rawValue: string): void {
    dirPickError = null;
    const trimmed = rawValue.trim();
    const next: UIPrefs = { ...prefs };
    if (trimmed) {
      next[field] = trimmed;
    } else {
      delete next[field];
    }
    onUpdatePrefs(next);
  }

  async function browseDirectoryPref(
    field: 'defaultProjectsDir' | 'defaultOffloadRoot',
    title: string,
  ): Promise<void> {
    dirPickError = null;
    try {
      const picked = (await client.pickFolder(title)).trim();
      if (!picked) return;
      if (field === 'defaultProjectsDir') {
        defaultProjectsDirDraft = picked;
      } else {
        defaultOffloadRootDraft = picked;
      }
      saveDirectoryPref(field, picked);
    } catch (err) {
      dirPickError = formatError(err);
    }
  }

  let placement = $derived(
    normalizeSidebarPlacement(prefs.sidebarPlacement ?? defaultSidebarPlacement()),
  );

  let catalogByHarness = $derived.by(() => {
    const map: Record<string, ProviderModelCatalog> = {};
    for (const p of modelRepo?.providers ?? []) {
      map[p.harnessId] = p;
    }
    return map;
  });

  let accountCatalogByKey = $derived.by(() => {
    const map: Record<string, ProviderModelCatalog> = {};
    for (const c of modelRepo?.accounts ?? []) {
      map[`${c.harnessId}:${c.accountId ?? ''}`] = c;
    }
    return map;
  });

  function catalogForAccount(harnessId: string, accountId: string): ProviderModelCatalog | undefined {
    return accountCatalogByKey[`${harnessId}:${accountId}`] ?? catalogByHarness[harnessId];
  }

  function mergedModelOptionsForHarness(harnessId: string): { value: string; label: string }[] {
    return [...modelsForHarness(harnessId, modelRepo)];
  }

  function syncBrowserDrafts(st: BrowserMCPStatus): void {
    browserMCP = st;
    browserPortDraft = String(st.externalPort || 18791);
    browserEngineDraft = !st.engine || st.engine === 'servo' ? 'auto' : st.engine;
    browserCustomBinDraft = st.customBinaryPath ?? '';
  }

  function resolveBrowserExternalUrl(st: BrowserMCPStatus): string {
    if (st.externalUrl) return st.externalUrl;
    const port = st.externalPort > 0 ? st.externalPort : 18791;
    return `http://127.0.0.1:${port}/mcp`;
  }

  function buildBrowserExternalSnippet(st: BrowserMCPStatus): string {
    const url = resolveBrowserExternalUrl(st);
    const token = st.externalToken || '<YOUR_EXTERNAL_TOKEN>';
    return JSON.stringify(
      {
        mcpServers: {
          'apexcode-browser': {
            type: 'http',
            url,
            headers: {
              Authorization: `Bearer ${token}`,
            },
          },
        },
      },
      null,
      2,
    );
  }

  function browserEngineBadgeLabel(st: BrowserMCPStatus): string {
    const raw = (st.activeEngine || '').toLowerCase();
    if (raw === 'chromium-cef' || raw.includes('cef')) return 'Chromium (Embedded)';
    if (raw.includes('gecko') || raw.includes('firefox')) return 'Gecko';
    if (raw.includes('chromium') || raw.includes('chrome')) {
      return st.embeddedCef ? 'Chromium (Embedded)' : 'Chromium';
    }
    if (st.embeddedCef || st.availableEngines.some((e) => e.toLowerCase().includes('cef'))) {
      return 'Chromium (Embedded)';
    }
    if (st.availableEngines.some((e) => e.toLowerCase().includes('chromium'))) return 'Chromium';
    if (st.availableEngines.some((e) => e.toLowerCase().includes('gecko'))) return 'Gecko';
    if (raw) return st.activeEngine;
    return 'Not detected';
  }

  let browserActiveEngineLabel = $derived(browserEngineBadgeLabel(browserMCP));

  function flashBrowserCopy(key: string): void {
    browserCopiedKey = key;
    if (browserCopyTimer) clearTimeout(browserCopyTimer);
    browserCopyTimer = setTimeout(() => {
      if (browserCopiedKey === key) browserCopiedKey = null;
      browserCopyTimer = null;
    }, 1500);
  }

  async function copyBrowserValue(key: string, value: string): Promise<void> {
    if (!value) return;
    const ok = await copyTextToClipboard(value);
    if (ok) {
      flashBrowserCopy(key);
    } else {
      browserMCPError = 'Clipboard copy failed.';
    }
  }

  async function applyBrowserMCPConfig(patch: Partial<BrowserMCPConfig>): Promise<void> {
    if (browserMCPBusy) return;
    browserMCPBusy = true;
    browserMCPError = null;
    try {
      const parsedPort = Number.parseInt(browserPortDraft.trim(), 10);
      const nextCfg: BrowserMCPConfig = {
        internalEnabled: patch.internalEnabled ?? browserMCP.internalEnabled,
        externalEnabled: patch.externalEnabled ?? browserMCP.externalEnabled,
        externalPort:
          patch.externalPort ??
          (Number.isFinite(parsedPort) && parsedPort > 0
            ? parsedPort
            : browserMCP.externalPort || 18791),
        engine: patch.engine ?? (browserEngineDraft || browserMCP.engine || 'auto'),
        customBinaryPath:
          patch.customBinaryPath !== undefined
            ? patch.customBinaryPath
            : browserCustomBinDraft.trim(),
      };
      const updated = await client.updateBrowserMCPConfig(nextCfg);
      syncBrowserDrafts(updated);
    } catch (err) {
      browserMCPError = formatError(err);
      void client
        .getBrowserMCPStatus()
        .then((st) => syncBrowserDrafts(st))
        .catch(() => {});
    } finally {
      browserMCPBusy = false;
    }
  }

  async function handleRotateBrowserToken(): Promise<void> {
    if (browserMCPBusy) return;
    browserMCPBusy = true;
    browserMCPError = null;
    try {
      const updated = await client.rotateBrowserExternalToken();
      syncBrowserDrafts(updated);
      flashBrowserCopy('rotate');
    } catch (err) {
      browserMCPError = formatError(err);
    } finally {
      browserMCPBusy = false;
    }
  }

  async function handleCopyBrowserToken(): Promise<void> {
    let st: BrowserMCPStatus;
    try {
      st = await client.getBrowserMCPStatus();
      syncBrowserDrafts(st);
    } catch (err) {
      browserMCPError = formatError(err);
      return;
    }
    if (!st.externalToken) {
      browserMCPError = 'Enable External MCP to generate a bearer token.';
      return;
    }
    await copyBrowserValue('token', st.externalToken);
  }

  async function handleCopyBrowserSnippet(): Promise<void> {
    let st: BrowserMCPStatus;
    try {
      st = await client.getBrowserMCPStatus();
      syncBrowserDrafts(st);
    } catch (err) {
      browserMCPError = formatError(err);
      return;
    }
    await copyBrowserValue('snippet', buildBrowserExternalSnippet(st));
  }

  async function refreshHarnesses(preserveError = false): Promise<void> {
    loading = true;
    if (!preserveError) {
      error = null;
    }
    try {
      const [hList, mRepo, mcpList, vStatus, bStatus, vcStatus] = await Promise.all([
        client.listHarnesses(),
        client.listModels(),
        client.listMCPServers().catch(() => [] as GlobalMCPServer[]),
        client.getVaultMCPStatus().catch(() => null),
        client.getBrowserMCPStatus().catch(() => null),
        client.getVoiceStatus().catch(() => null),
      ]);
      harnesses = hList;
      modelRepo = mRepo;
      mcpServers = mcpList;
      if (vStatus) {
        vaultMCP = vStatus;
        vaultPortDraft = String(vStatus.externalPort || 18790);
      }
      if (bStatus) {
        syncBrowserDrafts(bStatus);
      }
      if (vcStatus) {
        syncVoiceDrafts(vcStatus);
      }
      hasLoaded = true;
    } catch (err) {
      error = formatError(err);
    } finally {
      loading = false;
    }
  }

  function flashVaultCopy(key: string): void {
    vaultCopiedKey = key;
    if (vaultCopyTimer) clearTimeout(vaultCopyTimer);
    vaultCopyTimer = setTimeout(() => {
      if (vaultCopiedKey === key) vaultCopiedKey = null;
      vaultCopyTimer = null;
    }, 1500);
  }

  async function copyVaultValue(key: string, value: string): Promise<void> {
    if (!value) return;
    const ok = await copyTextToClipboard(value);
    if (ok) {
      flashVaultCopy(key);
    } else {
      vaultMCPError = 'Clipboard copy failed.';
    }
  }

  async function applyVaultMCPConfig(patch: Partial<VaultMCPConfig>): Promise<void> {
    if (vaultMCPBusy) return;
    vaultMCPBusy = true;
    vaultMCPError = null;
    try {
      const parsedPort = Number.parseInt(vaultPortDraft.trim(), 10);
      const nextCfg: VaultMCPConfig = {
        internalEnabled: patch.internalEnabled ?? vaultMCP.internalEnabled,
        externalEnabled: patch.externalEnabled ?? vaultMCP.externalEnabled,
        externalPort:
          patch.externalPort ??
          (Number.isFinite(parsedPort) && parsedPort > 0 ? parsedPort : vaultMCP.externalPort || 18790),
        browserInternalEnabled: patch.browserInternalEnabled ?? vaultMCP.browserInternalEnabled,
        browserExternalEnabled: patch.browserExternalEnabled ?? vaultMCP.browserExternalEnabled,
      };
      const updated = await client.updateVaultMCPConfig(nextCfg);
      vaultMCP = updated;
      vaultPortDraft = String(updated.externalPort || 18790);
    } catch (err) {
      vaultMCPError = formatError(err);
      void client
        .getVaultMCPStatus()
        .then((st) => {
          vaultMCP = st;
          vaultPortDraft = String(st.externalPort || 18790);
        })
        .catch(() => {});
    } finally {
      vaultMCPBusy = false;
    }
  }

  async function handleRotateExternalToken(): Promise<void> {
    if (vaultMCPBusy) return;
    vaultMCPBusy = true;
    vaultMCPError = null;
    try {
      vaultMCP = await client.rotateExternalToken();
      flashVaultCopy('rotate');
    } catch (err) {
      vaultMCPError = formatError(err);
    } finally {
      vaultMCPBusy = false;
    }
  }

  async function handleCopyExternalToken(): Promise<void> {
    let st: VaultMCPStatus;
    try {
      st = await client.getVaultMCPStatus();
      vaultMCP = st;
      vaultPortDraft = String(st.externalPort || 18790);
    } catch (err) {
      vaultMCPError = formatError(err);
      return;
    }
    if (!st.externalToken) {
      vaultMCPError = 'Enable External MCP to generate a bearer token.';
      return;
    }
    await copyVaultValue('token', st.externalToken);
  }

  async function handleCopyExternalSnippet(): Promise<void> {
    let st: VaultMCPStatus;
    try {
      st = await client.getVaultMCPStatus();
      vaultMCP = st;
      vaultPortDraft = String(st.externalPort || 18790);
    } catch (err) {
      vaultMCPError = formatError(err);
      return;
    }
    await copyVaultValue('snippet', buildExternalMCPConfigSnippet(st));
  }

  function parseKeyValueLines(raw: string, sep: '=' | ':'): Record<string, string> {
    const out: Record<string, string> = {};
    for (const line of raw.split('\n')) {
      const trimmed = line.trim();
      if (!trimmed || trimmed.startsWith('#')) continue;
      const idx = trimmed.indexOf(sep);
      if (idx <= 0) continue;
      const k = trimmed.slice(0, idx).trim();
      const v = trimmed.slice(idx + 1).trim();
      if (k) out[k] = v;
    }
    return out;
  }

  function formatKeyValueLines(map: Record<string, string> | undefined, sep: string): string {
    if (!map) return '';
    return Object.entries(map)
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([k, v]) => `${k}${sep}${v}`)
      .join('\n');
  }

  function openNewMCPForm(): void {
    mcpEditId = '';
    mcpName = '';
    mcpTransport = 'stdio';
    mcpCommand = '';
    mcpArgsText = '';
    mcpEnvText = '';
    mcpURL = '';
    mcpHeadersText = '';
    mcpError = null;
    mcpFormOpen = true;
  }

  function openEditMCPForm(srv: GlobalMCPServer): void {
    mcpEditId = srv.id;
    mcpName = srv.name;
    mcpTransport = srv.transport;
    mcpCommand = srv.command ?? '';
    mcpArgsText = (srv.args ?? []).join(' ');
    mcpEnvText = formatKeyValueLines(srv.env, '=');
    mcpURL = srv.url ?? '';
    mcpHeadersText = formatKeyValueLines(srv.headers, ': ');
    mcpError = null;
    mcpFormOpen = true;
  }

  async function handleSaveMCPServer(event: Event): Promise<void> {
    event.preventDefault();
    mcpBusy = true;
    mcpError = null;
    try {
      const existing = mcpServers.find((s) => s.id === mcpEditId);
      const args = mcpArgsText
        .split(/\s+/)
        .map((s) => s.trim())
        .filter(Boolean);
      const env = parseKeyValueLines(mcpEnvText, '=');
      const headers = parseKeyValueLines(mcpHeadersText, ':');
      const payload: GlobalMCPServer = {
        id: mcpEditId,
        name: mcpName.trim(),
        transport: mcpTransport,
        enabled: existing ? existing.enabled : true,
        ...(mcpTransport === 'stdio'
          ? {
              command: mcpCommand.trim(),
              args,
              env,
            }
          : {
              url: mcpURL.trim(),
              headers,
            }),
      };
      mcpServers = await client.saveMCPServer(payload);
      mcpFormOpen = false;
    } catch (err) {
      mcpError = formatError(err);
    } finally {
      mcpBusy = false;
    }
  }

  async function handleToggleMCPServer(srv: GlobalMCPServer): Promise<void> {
    mcpBusy = true;
    mcpError = null;
    try {
      mcpServers = await client.toggleMCPServer(srv.id, !srv.enabled);
    } catch (err) {
      mcpError = formatError(err);
    } finally {
      mcpBusy = false;
    }
  }

  async function handleDeleteMCPServer(srv: GlobalMCPServer): Promise<void> {
    mcpBusy = true;
    mcpError = null;
    try {
      mcpServers = await client.deleteMCPServer(srv.id);
      if (mcpEditId === srv.id) mcpFormOpen = false;
    } catch (err) {
      mcpError = formatError(err);
    } finally {
      mcpBusy = false;
    }
  }

  async function handleDiscoverModels(harnessId = '', accountId = ''): Promise<void> {
    probingHarnessId = harnessId ? `${harnessId}:${accountId}` : '__all__';
    error = null;
    try {
      modelRepo = await client.discoverModels(harnessId, accountId);
    } catch (err) {
      error = formatError(err);
    } finally {
      probingHarnessId = null;
    }
  }

  async function handleToggleModelEnabled(
    harnessId: string,
    accountId: string,
    modelId: string,
    enabled: boolean,
  ): Promise<void> {
    error = null;
    try {
      modelRepo = await client.setModelEnabled(harnessId, accountId, modelId, enabled);
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleAddCustomModel(harnessId: string, accountId: string): Promise<void> {
    const id = newModelId.trim();
    if (!id) return;
    error = null;
    try {
      modelRepo = await client.addCustomModel(harnessId, accountId, id, newModelName.trim());
      newModelId = '';
      newModelName = '';
      addingModelFor = null;
    } catch (err) {
      error = formatError(err);
    }
  }

  async function handleRemoveCustomModel(
    harnessId: string,
    accountId: string,
    modelId: string,
  ): Promise<void> {
    error = null;
    try {
      modelRepo = await client.removeCustomModel(harnessId, accountId, modelId);
    } catch (err) {
      error = formatError(err);
    }
  }

  $effect(() => {
    if (open && (activeTab === 'models' || activeTab === 'tui' || activeTab === 'mcp') && !hasLoaded && !loading) {
      void refreshHarnesses();
    }
  });

  $effect(() => {
    if (open && activeTab === 'voice' && !voiceLoaded) {
      void refreshVoiceStatus();
    }
  });

  $effect(() => {
    if (!open) return;
    const offH = client.onHarnessesChanged((list) => {
      harnesses = list;
      hasLoaded = true;
    });
    const offM = client.onModelsChanged((repo) => {
      modelRepo = repo;
    });
    const offMCP = client.onMCPServersChanged((servers) => {
      mcpServers = servers;
    });
    let vaultCfgFetchSeq = 0;
    const offVaultCfg = client.onVaultConfigChanged((incoming) => {
      // EventVaultConfigChanged redacts externalToken; never retain a potentially rotated/revoked token.
      vaultMCP = incoming;
      vaultPortDraft = String(incoming.externalPort || 18790);
      if (incoming.externalEnabled || incoming.externalRunning) {
        const seq = ++vaultCfgFetchSeq;
        void client
          .getVaultMCPStatus()
          .then((full) => {
            if (seq === vaultCfgFetchSeq) {
              vaultMCP = full;
              vaultPortDraft = String(full.externalPort || 18790);
            }
          })
          .catch(() => {});
      }
    });
    let browserCfgFetchSeq = 0;
    const offBrowserCfg = client.onBrowserConfigChanged((incoming) => {
      // EventBrowserConfigChanged redacts externalToken; never retain a potentially rotated/revoked token.
      syncBrowserDrafts(incoming);
      if (incoming.externalEnabled || incoming.externalRunning) {
        const seq = ++browserCfgFetchSeq;
        void client
          .getBrowserMCPStatus()
          .then((full) => {
            if (seq === browserCfgFetchSeq) {
              syncBrowserDrafts(full);
            }
          })
          .catch(() => {});
      }
    });
    const offVoice = client.onVoiceStatus((st) => {
      syncVoiceDrafts(st);
    });
    return () => {
      offH();
      offM();
      offMCP();
      offVaultCfg();
      offBrowserCfg();
      offVoice();
      if (vaultCopyTimer) {
        clearTimeout(vaultCopyTimer);
        vaultCopyTimer = null;
      }
      if (browserCopyTimer) {
        clearTimeout(browserCopyTimer);
        browserCopyTimer = null;
      }
    };
  });

  // Re-probe auth status automatically when returning from Terminal after interactive sign-in.
  $effect(() => {
    if (!open || activeTab !== 'models') return;
    const onFocus = (): void => {
      if (!loading && !busyHarnessId) {
        void refreshHarnesses(true);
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
    if (embedded) {
      const activeEl = document.activeElement as HTMLElement | null;
      const insidePane = Boolean(modalEl && activeEl && modalEl.contains(activeEl));
      if (!focused && !insidePane) return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if (confirmInstallId) {
        confirmInstallId = null;
        return;
      }
      if (addingAccountFor) {
        addingAccountFor = null;
        return;
      }
      if (editingKeyFor) {
        editingKeyFor = null;
        return;
      }
      if (addingModelFor) {
        addingModelFor = null;
        return;
      }
      if (activeTab === 'vault' && vaultPaneRef?.closeForm()) {
        return;
      }
      onClose();
      return;
    }

    const active = document.activeElement as HTMLElement | null;
    const tag = active?.tagName ?? '';
    const isTextOrNative =
      tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || Boolean(active?.isContentEditable);

    if (!isTextOrNative && event.key === '/' && !event.ctrlKey && !event.metaKey && !event.altKey) {
      event.preventDefault();
      cmdMenuDismissed = false;
      cmdActiveIdx = 0;
      cmdInputEl?.focus();
      return;
    }

    if (!isTextOrNative && !event.ctrlKey && !event.metaKey && !event.altKey && event.key >= '1' && event.key <= String(SETTINGS_TABS.length)) {
      const idx = Number(event.key) - 1;
      const target = SETTINGS_TABS[idx];
      if (target) {
        event.preventDefault();
        activeTab = target;
        const btn = modalEl?.querySelector<HTMLButtonElement>(`.tab-nav button[data-tab="${target}"]`);
        btn?.focus();
        return;
      }
    }

    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      if (isTextOrNative) return;
      const dir = event.key === 'ArrowRight' ? 1 : -1;
      if (active?.closest('.subtab-bar') && activeTab === 'tui') {
        event.preventDefault();
        activeTuiSubTab = activeTuiSubTab === 'basic' ? 'per-acp' : 'basic';
        return;
      }
      if (active?.closest('.filter-bar') && activeTab === 'vault') {
        return;
      }
      event.preventDefault();
      const idx = SETTINGS_TABS.indexOf(activeTab);
      const next = SETTINGS_TABS[(idx + dir + SETTINGS_TABS.length) % SETTINGS_TABS.length];
      activeTab = next;
      const btn = modalEl?.querySelector<HTMLButtonElement>(`.tab-nav button[data-tab="${next}"]`);
      btn?.focus();
      return;
    }

    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (
        active === cmdInputEl ||
        tag === 'SELECT' ||
        tag === 'TEXTAREA' ||
        (tag === 'INPUT' && (active as HTMLInputElement).type === 'range')
      ) {
        return;
      }
      if (!modalEl) return;
      const focusables = Array.from(
        modalEl.querySelectorAll<HTMLElement>(
          'button:not([disabled]), select:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])',
        ),
      ).filter((el) => el.offsetParent !== null);
      if (focusables.length === 0) return;
      event.preventDefault();
      const curIdx = active ? focusables.indexOf(active) : -1;
      const dir = event.key === 'ArrowDown' ? 1 : -1;
      const nextIdx =
        curIdx < 0
          ? dir > 0
            ? 0
            : focusables.length - 1
          : (curIdx + dir + focusables.length) % focusables.length;
      focusables[nextIdx]?.focus();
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

  function getAcpPref(harnessId: string): ACPUIPrefs {
    return prefs.acpPrefs?.[harnessId] ?? {};
  }

  function updateAcpPref(harnessId: string, patch: Partial<ACPUIPrefs>): void {
    const prev = prefs.acpPrefs ?? {};
    const cur = prev[harnessId] ?? {};
    const merged: ACPUIPrefs = { ...cur, ...patch };
    if (!merged.defaultModel) delete merged.defaultModel;
    if (!merged.defaultEffort) delete merged.defaultEffort;
    if (merged.showThoughts === undefined || merged.showThoughts === true) {
      if (patch.showThoughts === true) delete merged.showThoughts;
    }
    if (!merged.autoExpandTools) delete merged.autoExpandTools;
    if (!merged.ultracode) delete merged.ultracode;

    const nextMap: Record<string, ACPUIPrefs> = { ...prev };
    if (Object.keys(merged).length === 0) {
      delete nextMap[harnessId];
    } else {
      nextMap[harnessId] = merged;
    }
    onUpdatePrefs({
      ...prefs,
      acpPrefs: Object.keys(nextMap).length > 0 ? nextMap : undefined,
    });
  }

  function runSettingsCommand(event: Event): void {
    event.preventDefault();
    executeSettingsCommand(cmdText);
  }

  function applyCmdSuggestion(item: SettingsCommandSuggestion): void {
    if (item.kind === 'prefix') {
      cmdText = item.completion;
      cmdMenuDismissed = false;
      cmdActiveIdx = 0;
      cmdInputEl?.focus();
      return;
    }
    if (item.command) {
      executeSettingsCommand(item.command);
      cmdMenuDismissed = false;
      cmdActiveIdx = 0;
    }
  }

  function handleCmdKeydown(event: KeyboardEvent): void {
    if (cmdMenuItems.length > 0) {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        event.stopPropagation();
        cmdActiveIdx = (cmdActiveIdx + 1) % cmdMenuItems.length;
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        event.stopPropagation();
        cmdActiveIdx = (cmdActiveIdx - 1 + cmdMenuItems.length) % cmdMenuItems.length;
        return;
      }
      if (event.key === 'Tab') {
        event.preventDefault();
        event.stopPropagation();
        const item = cmdMenuItems[cmdActiveIdx];
        if (item) {
          cmdText = item.completion;
          cmdMenuDismissed = false;
          cmdActiveIdx = 0;
        }
        return;
      }
      if (event.key === 'Enter') {
        event.preventDefault();
        event.stopPropagation();
        const item = cmdMenuItems[cmdActiveIdx];
        if (item) {
          applyCmdSuggestion(item);
        }
        return;
      }
    }

    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if (cmdMenuItems.length > 0 && cmdText.trim().length > 0) {
        cmdMenuDismissed = true;
        return;
      }
      cmdText = '';
      cmdMenuDismissed = false;
      cmdFocused = false;
      cmdInputEl?.blur();
    }
  }

  function executeSettingsCommand(rawInput: string): void {
    const raw = rawInput.trim();
    if (!raw) return;
    const normalized = '/' + raw.replace(/^\/+/, '');
    const parts = normalized.split(/\s+/);
    const cmd = parts[0].toLowerCase();
    const arg = parts.slice(1).join(' ').trim().toLowerCase();
    error = null;

    switch (cmd) {
      case '/tab': {
        const match = SETTINGS_TABS.find((t) => t === arg || t.startsWith(arg));
        if (match) {
          activeTab = match;
          cmdText = '';
        } else {
          error = `Unknown tab "${arg}". Try: ${SETTINGS_TABS.join(', ')}`;
        }
        return;
      }
      case '/theme': {
        const match = UI_THEMES.find((t) => t === arg || t.includes(arg));
        if (match) {
          setTheme(match);
          cmdText = '';
        } else {
          error = `Unknown theme "${arg}". Try: ${UI_THEMES.join(', ')}`;
        }
        return;
      }
      case '/scale': {
        if (arg === 'reset' || arg === '100' || arg === '100%') {
          setUIScale(DEFAULT_UI_SCALE);
          cmdText = '';
          return;
        }
        const num = Number(arg.replace('%', ''));
        if (Number.isFinite(num) && num > 0) {
          const factor = num > 10 ? num / 100 : num;
          setUIScale(factor);
          cmdText = '';
        } else {
          error = 'Usage: /scale 100 | /scale 1.25 | /scale reset';
        }
        return;
      }
      case '/font': {
        const sz = Number(arg.replace('px', ''));
        if (Number.isFinite(sz)) {
          setFontSize(sz);
          cmdText = '';
        } else {
          error = `Usage: /font <${MIN_FONT_SIZE}-${MAX_FONT_SIZE}>`;
        }
        return;
      }
      case '/harness':
      case '/acp': {
        const match = agents.find((a) => a.id === arg || a.name.toLowerCase().includes(arg));
        if (match) {
          onUpdatePrefs({ ...prefs, defaultHarness: match.id });
          cmdText = '';
        } else {
          error = `Unknown harness "${arg}". Try: ${agents.map((a) => a.id).join(', ')}`;
        }
        return;
      }
      case '/discover':
        activeTab = 'models';
        cmdText = '';
        void handleDiscoverModels('');
        return;
      case '/refresh':
        cmdText = '';
        void refreshHarnesses();
        return;
      case '/install': {
        const h = harnesses.find((x) => x.id === arg || x.name.toLowerCase().includes(arg));
        if (h) {
          activeTab = 'models';
          beginInstall(h);
          cmdText = '';
        } else {
          error = `Unknown harness "${arg}". Try: agy, claude, codex`;
        }
        return;
      }
      case '/close':
        cmdText = '';
        onClose();
        return;
      default:
        error = `Unknown command "${cmd}". Try: /tab, /theme, /scale, /font, /harness, /discover, /refresh, /install, /close`;
    }
  }

  function resetAcpPref(harnessId: string): void {
    const prev = prefs.acpPrefs ?? {};
    if (!(harnessId in prev)) return;
    const nextMap = { ...prev };
    delete nextMap[harnessId];
    onUpdatePrefs({
      ...prefs,
      acpPrefs: Object.keys(nextMap).length > 0 ? nextMap : undefined,
    });
  }

  const SETTINGS_TAB_META: Record<SettingsTab, { title: string; subtitle: string }> = {
    general: { title: 'General', subtitle: 'Display scale, default harness, and project paths' },
    tui: { title: 'Appearance & TUI', subtitle: 'Color themes, typography, and per-ACP defaults' },
    sidebars: { title: 'Sidebars', subtitle: 'Rail visibility and section placement' },
    models: {
      title: 'Models & Providers',
      subtitle: 'Managed harnesses, accounts, and discovered models',
    },
    voice: {
      title: 'Voice Mode',
      subtitle: 'Local open-source push-to-talk via whisper.cpp',
    },
    vault: {
      title: 'Credential Vault',
      subtitle: 'Encrypted secrets, SSH keys, and domain autofill',
    },
    mcp: {
      title: 'MCP Servers',
      subtitle: 'Built-in and global Model Context Protocol servers',
    },
    shortcuts: {
      title: 'Shortcuts & Commands',
      subtitle: 'Keyboard navigation and chat slash commands',
    },
  };
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    class={embedded ? 'settings-pane-wrap' : 'backdrop'}
    data-slot={embedded ? 'settings-pane' : 'modal-backdrop'}
    onclick={embedded ? undefined : handleBackdropClick}
  >
    <div
      class={embedded ? 'modal embedded' : 'modal'}
      data-slot="modal-sheet"
      bind:this={modalEl}
      role={embedded ? 'region' : 'dialog'}
      aria-modal={embedded ? undefined : 'true'}
      aria-label="ApexCode Settings"
    >
      <div class="settings-shell">
        <aside class="settings-sidebar" data-slot="settings-nav">
          <div class="sidebar-brand">
            <span class="brand-lockup">
              <ApexLogo variant="icon" size={18} />
              <span class="modal-title">Settings</span>
            </span>
            <kbd class="kbd-hint" aria-hidden="true">⌘,</kbd>
          </div>

          <div class="tab-nav" role="tablist" aria-label="Settings sections">
            <button
              type="button"
              role="tab"
              data-tab="general"
              data-state={activeTab === 'general' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'general'}
              class:selected={activeTab === 'general'}
              onclick={() => (activeTab = 'general')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <path
                  d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                />
                <circle cx="5.5" cy="4.5" r="1.4" fill="currentColor" />
                <circle cx="10.5" cy="8" r="1.4" fill="currentColor" />
                <circle cx="6.5" cy="11.5" r="1.4" fill="currentColor" />
              </svg>
              <span>General</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="tui"
              data-state={activeTab === 'tui' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'tui'}
              class:selected={activeTab === 'tui'}
              onclick={() => (activeTab = 'tui')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect
                  x="2"
                  y="2.5"
                  width="12"
                  height="11"
                  rx="2"
                  stroke="currentColor"
                  stroke-width="1.4"
                />
                <path
                  d="M5 6.25l2 1.75-2 1.75M8.5 9.75H11"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                />
              </svg>
              <span>TUI</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="sidebars"
              data-state={activeTab === 'sidebars' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'sidebars'}
              class:selected={activeTab === 'sidebars'}
              onclick={() => (activeTab = 'sidebars')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect
                  x="2"
                  y="2.5"
                  width="12"
                  height="11"
                  rx="2"
                  stroke="currentColor"
                  stroke-width="1.4"
                />
                <path d="M5.75 2.5v11M10.25 2.5v11" stroke="currentColor" stroke-width="1.4" />
              </svg>
              <span>Sidebars</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="models"
              data-state={activeTab === 'models' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'models'}
              class:selected={activeTab === 'models'}
              onclick={() => (activeTab = 'models')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <path
                  d="M8 2L13.2 5v6L8 14l-5.2-3V5L8 2z"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linejoin="round"
                />
                <path
                  d="M8 8l5.2-3M8 8v6M8 8L2.8 5"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linejoin="round"
                />
              </svg>
              <span>Models</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="voice"
              data-state={activeTab === 'voice' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'voice'}
              class:selected={activeTab === 'voice'}
              onclick={() => (activeTab = 'voice')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect
                  x="5.75"
                  y="2"
                  width="4.5"
                  height="7.5"
                  rx="2.25"
                  stroke="currentColor"
                  stroke-width="1.4"
                />
                <path
                  d="M3.5 7.75a4.5 4.5 0 0 0 9 0M8 12.25V14.25"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                />
              </svg>
              <span>Voice</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="vault"
              data-state={activeTab === 'vault' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'vault'}
              class:selected={activeTab === 'vault'}
              onclick={() => (activeTab = 'vault')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect
                  x="3"
                  y="7"
                  width="10"
                  height="6.75"
                  rx="1.75"
                  stroke="currentColor"
                  stroke-width="1.4"
                />
                <path
                  d="M5.25 7V5.25a2.75 2.75 0 0 1 5.5 0V7"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                />
              </svg>
              <span>Vault</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="mcp"
              data-state={activeTab === 'mcp' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'mcp'}
              class:selected={activeTab === 'mcp'}
              onclick={() => (activeTab = 'mcp')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <circle cx="4" cy="4.25" r="1.75" stroke="currentColor" stroke-width="1.4" />
                <circle cx="12" cy="4.25" r="1.75" stroke="currentColor" stroke-width="1.4" />
                <circle cx="8" cy="11.75" r="1.75" stroke="currentColor" stroke-width="1.4" />
                <path
                  d="M5.4 5.4l1.8 4.6M10.6 5.4l-1.8 4.6M5.75 4.25h4.5"
                  stroke="currentColor"
                  stroke-width="1.3"
                  stroke-linecap="round"
                />
              </svg>
              <span>MCP</span>
            </button>

            <button
              type="button"
              role="tab"
              data-tab="shortcuts"
              data-state={activeTab === 'shortcuts' ? 'active' : 'inactive'}
              aria-selected={activeTab === 'shortcuts'}
              class:selected={activeTab === 'shortcuts'}
              onclick={() => (activeTab = 'shortcuts')}
            >
              <svg class="nav-icon" width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect
                  x="1.75"
                  y="3.5"
                  width="12.5"
                  height="9"
                  rx="1.75"
                  stroke="currentColor"
                  stroke-width="1.4"
                />
                <path
                  d="M4.5 6.5h1M7.5 6.5h1M10.5 6.5h1M5.25 9.5h5.5"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linecap="round"
                />
              </svg>
              <span>Shortcuts &amp; /</span>
            </button>
          </div>
        </aside>

        <div class="settings-main">
          <header class="modal-head" data-slot="modal-header">
            <div class="head-meta">
              <h2 class="pane-heading">{SETTINGS_TAB_META[activeTab].title}</h2>
              <span class="pane-subtitle">{SETTINGS_TAB_META[activeTab].subtitle}</span>
            </div>

            <div class="head-actions">
              <div class="settings-cmd-wrap">
                <form class="settings-cmd-bar" onsubmit={runSettingsCommand}>
                  <svg class="cmd-search-icon" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <circle cx="7.25" cy="7.25" r="4.75" stroke="currentColor" stroke-width="1.5" />
                    <path d="M10.8 10.8L13.75 13.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
                  </svg>
                  <input
                    bind:this={cmdInputEl}
                    type="text"
                    class="cmd-input"
                    bind:value={cmdText}
                    placeholder="Run command… (/theme, /scale)"
                    aria-label="Settings command"
                    spellcheck="false"
                    autocomplete="off"
                    role="combobox"
                    aria-autocomplete="list"
                    aria-controls="settings-cmd-listbox"
                    aria-expanded={cmdMenuItems.length > 0}
                    onfocus={() => {
                      cmdFocused = true;
                      cmdMenuDismissed = false;
                      cmdActiveIdx = 0;
                    }}
                    onblur={() => {
                      cmdFocused = false;
                    }}
                    oninput={() => {
                      cmdMenuDismissed = false;
                      cmdActiveIdx = 0;
                    }}
                    onkeydown={handleCmdKeydown}
                  />
                  {#if !cmdFocused && !cmdText}
                    <kbd class="kbd-hint" aria-hidden="true">/</kbd>
                  {/if}
                </form>

                {#if cmdMenuItems.length > 0}
                  <div id="settings-cmd-listbox" class="cmd-menu" role="listbox" aria-label="Settings commands">
                    {#each cmdMenuItems as item, idx (item.id)}
                      <button
                        type="button"
                        role="option"
                        aria-selected={idx === cmdActiveIdx}
                        class="cmd-item"
                        class:active={idx === cmdActiveIdx}
                        tabindex="-1"
                        onmousedown={(e) => e.preventDefault()}
                        onmouseenter={() => (cmdActiveIdx = idx)}
                        onclick={() => applyCmdSuggestion(item)}
                      >
                        <span class="cmd-label">{item.label}</span>
                        <span class="cmd-detail">{item.detail}</span>
                      </button>
                    {/each}
                  </div>
                {/if}
              </div>

              <button
                type="button"
                class="icon-close-btn"
                onclick={onClose}
                aria-label="Close settings"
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
            </div>
          </header>

          <div
            class="modal-body"
            class:modal-body-flush={activeTab === 'vault'}
            data-slot="modal-body"
          >
            {#if activeTab === 'general'}
              <div class="body-inner">
                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Display &amp; Scale</h3>
                  </div>

                  <div class="settings-card">
                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">UI Scale</span>
                        <span class="pref-desc">Zoom interface layout and typography uniformly</span>
                      </div>
                      <div class="control-row">
                        <span class="mono-readout">{formatUIScalePercent(prefs.uiScale)}</span>
                        <button
                          type="button"
                          class="step-btn"
                          aria-label="Decrease UI scale"
                          disabled={prefs.uiScale <= MIN_UI_SCALE}
                          onclick={() => setUIScale(stepUIScale(prefs.uiScale, -1))}
                        >
                          −
                        </button>
                        <div class="seg-track" role="group" aria-label="UI scale presets">
                          {#each UI_SCALE_PRESETS as preset (preset)}
                            <button
                              type="button"
                              class="seg-item mono-num"
                              class:selected={Math.abs(prefs.uiScale - preset) < 0.01}
                              onclick={() => setUIScale(preset)}
                            >
                              {formatUIScalePercent(preset)}
                            </button>
                          {/each}
                        </div>
                        <button
                          type="button"
                          class="step-btn"
                          aria-label="Increase UI scale"
                          disabled={prefs.uiScale >= MAX_UI_SCALE}
                          onclick={() => setUIScale(stepUIScale(prefs.uiScale, 1))}
                        >
                          +
                        </button>
                        <button
                          type="button"
                          class="btn-ghost"
                          disabled={Math.abs(prefs.uiScale - DEFAULT_UI_SCALE) < 0.01}
                          onclick={() => setUIScale(DEFAULT_UI_SCALE)}
                        >
                          Reset
                        </button>
                      </div>
                    </div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Defaults</h3>
                  </div>

                  <div class="settings-card">
                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Default Harness</span>
                        <span class="pref-desc">Coding agent pre-selected when starting new threads</span>
                      </div>
                      <div class="seg-track" role="group" aria-label="Default harness">
                        {#each agents as agent (agent.id)}
                          <button
                            type="button"
                            class="seg-item"
                            class:selected={(prefs.defaultHarness || agents[0]?.id || 'agy') === agent.id}
                            onclick={() => onUpdatePrefs({ ...prefs, defaultHarness: agent.id })}
                          >
                            {agent.name}
                          </button>
                        {/each}
                      </div>
                    </div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Project &amp; Offload Directories</h3>
                    <p class="hint">
                      Default paths used when cloning or creating projects, or offloading <code>.apex/</code> state outside repositories.
                    </p>
                  </div>

                  {#if dirPickError}
                    <div class="banner err-banner" role="alert">{dirPickError}</div>
                  {/if}

                  <div class="settings-card">
                    <div class="pref-row pref-row-stack">
                      <div class="pref-meta">
                        <label class="pref-label" for="pref-default-projects-dir">
                          Default Projects Directory
                        </label>
                        <span class="pref-desc">Parent folder pre-filled for Git clones and new projects</span>
                      </div>
                      <div class="dir-input-row">
                        <input
                          id="pref-default-projects-dir"
                          type="text"
                          class="dir-input"
                          spellcheck="false"
                          autocomplete="off"
                          bind:value={defaultProjectsDirDraft}
                          placeholder="~/Documents/GitHub…"
                          onblur={() =>
                            saveDirectoryPref('defaultProjectsDir', defaultProjectsDirDraft)}
                          onkeydown={(e) => {
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              saveDirectoryPref('defaultProjectsDir', defaultProjectsDirDraft);
                            }
                          }}
                        />
                        <button
                          type="button"
                          class="btn-secondary"
                          onclick={() =>
                            void browseDirectoryPref(
                              'defaultProjectsDir',
                              'Select Default Projects Directory',
                            )}
                        >
                          Browse…
                        </button>
                        {#if prefs.defaultProjectsDir}
                          <button
                            type="button"
                            class="btn-ghost"
                            onclick={() => {
                              defaultProjectsDirDraft = '';
                              saveDirectoryPref('defaultProjectsDir', '');
                            }}
                          >
                            Clear
                          </button>
                        {/if}
                      </div>
                    </div>

                    <div class="pref-row pref-row-stack">
                      <div class="pref-meta">
                        <label class="pref-label" for="pref-default-offload-root">
                          Default Offload Root
                        </label>
                        <span class="pref-desc">Optional external volume or folder for offloaded <code>.apex/</code> state</span>
                      </div>
                      <div class="dir-input-row">
                        <input
                          id="pref-default-offload-root"
                          type="text"
                          class="dir-input"
                          spellcheck="false"
                          autocomplete="off"
                          bind:value={defaultOffloadRootDraft}
                          placeholder="/Volumes/SSD/apex-state…"
                          onblur={() =>
                            saveDirectoryPref('defaultOffloadRoot', defaultOffloadRootDraft)}
                          onkeydown={(e) => {
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              saveDirectoryPref('defaultOffloadRoot', defaultOffloadRootDraft);
                            }
                          }}
                        />
                        <button
                          type="button"
                          class="btn-secondary"
                          onclick={() =>
                            void browseDirectoryPref(
                              'defaultOffloadRoot',
                              'Select Default Offload Root Directory',
                            )}
                        >
                          Browse…
                        </button>
                        {#if prefs.defaultOffloadRoot}
                          <button
                            type="button"
                            class="btn-ghost"
                            onclick={() => {
                              defaultOffloadRootDraft = '';
                              saveDirectoryPref('defaultOffloadRoot', '');
                            }}
                          >
                            Clear
                          </button>
                        {/if}
                      </div>
                    </div>
                  </div>
                </section>
              </div>
            {:else if activeTab === 'tui'}
              <div class="body-inner">
                <div class="subtab-bar" role="tablist" aria-label="TUI setting categories">
                  <button
                    type="button"
                    role="tab"
                    class="subtab-btn"
                    aria-selected={activeTuiSubTab === 'basic'}
                    class:selected={activeTuiSubTab === 'basic'}
                    onclick={() => (activeTuiSubTab = 'basic')}
                  >
                    Basic Settings
                  </button>
                  <button
                    type="button"
                    role="tab"
                    class="subtab-btn"
                    aria-selected={activeTuiSubTab === 'per-acp'}
                    class:selected={activeTuiSubTab === 'per-acp'}
                    onclick={() => (activeTuiSubTab = 'per-acp')}
                  >
                    Per-ACP Settings
                  </button>
                </div>

                {#if activeTuiSubTab === 'basic'}
                  <section class="section">
                    <div class="section-header">
                      <h3 class="section-title">Color Theme</h3>
                      <p class="hint">Applies across all panes, code blocks, diffs, and dialogs.</p>
                    </div>

                    <div class="theme-grid" role="radiogroup" aria-label="Color theme">
                      {#each UI_THEMES as t (t)}
                        {@const meta = UI_THEME_META[t]}
                        <button
                          type="button"
                          role="radio"
                          aria-checked={prefs.theme === t}
                          data-state={prefs.theme === t ? 'active' : 'inactive'}
                          class="theme-card"
                          class:selected={prefs.theme === t}
                          onclick={() => setTheme(t)}
                        >
                          <span
                            class="theme-preview"
                            style="background: {meta.swatches[0]}"
                            aria-hidden="true"
                          >
                            <span class="preview-bar" style="background: {meta.swatches[1]}"></span>
                            <span class="preview-accent" style="background: {meta.swatches[2]}"></span>
                          </span>
                          <span class="theme-card-info">
                            <span class="theme-card-name">{UI_THEME_LABELS[t]}</span>
                            <span class="theme-card-scheme">{meta.scheme}</span>
                          </span>
                          {#if prefs.theme === t}
                            <span class="theme-check" aria-hidden="true">✓</span>
                          {/if}
                        </button>
                      {/each}
                    </div>
                  </section>

                  <section class="section">
                    <div class="section-header">
                      <h3 class="section-title">Typography &amp; Output</h3>
                    </div>

                    <div class="settings-card">
                      <div class="pref-row">
                        <div class="pref-meta">
                          <span class="pref-label">Code Font Size</span>
                          <span class="pref-desc">Monospace font size for code blocks, paths, and diffs</span>
                        </div>
                        <div class="control-row">
                          <button
                            type="button"
                            class="step-btn"
                            aria-label="Decrease font size"
                            disabled={prefs.fontSize <= MIN_FONT_SIZE}
                            onclick={() => setFontSize(prefs.fontSize - 1)}
                          >
                            A−
                          </button>
                          <input
                            type="range"
                            class="range-slider"
                            aria-label="Monospace font size in pixels"
                            min={MIN_FONT_SIZE}
                            max={MAX_FONT_SIZE}
                            step="1"
                            value={prefs.fontSize}
                            oninput={(e) => setFontSize(Number((e.currentTarget as HTMLInputElement).value))}
                          />
                          <button
                            type="button"
                            class="step-btn"
                            aria-label="Increase font size"
                            disabled={prefs.fontSize >= MAX_FONT_SIZE}
                            onclick={() => setFontSize(prefs.fontSize + 1)}
                          >
                            A+
                          </button>
                          <span class="mono-readout">{prefs.fontSize}px</span>
                          <button
                            type="button"
                            class="btn-ghost"
                            disabled={prefs.fontSize === DEFAULT_FONT_SIZE}
                            onclick={() => setFontSize(DEFAULT_FONT_SIZE)}
                          >
                            Reset
                          </button>
                        </div>
                      </div>

                      <div class="pref-row">
                        <div class="pref-meta">
                          <span class="pref-label">System Logs</span>
                          <span class="pref-desc">Show all <code>[SYS]</code> diagnostic events or only errors in thread streams</span>
                        </div>
                        <button
                          type="button"
                          class="pill-toggle"
                          class:selected={Boolean(prefs.showSystemLogs)}
                          onclick={() => onUpdatePrefs({ ...prefs, showSystemLogs: !prefs.showSystemLogs })}
                        >
                          <span class="toggle-dot" aria-hidden="true"></span>
                          <span>{prefs.showSystemLogs ? 'All' : 'Errors only'}</span>
                        </button>
                      </div>
                    </div>
                  </section>
                {:else}
                  <section class="section">
                    <div class="section-header">
                      <h3 class="section-title">Per-ACP Defaults</h3>
                      <p class="hint">
                        Configure default model, reasoning effort, and stream display behavior independently for each ACP harness.
                      </p>
                    </div>

                    <div class="acp-card-list">
                      {#each agents as agent (agent.id)}
                        {@const cfg = getAcpPref(agent.id)}
                        {@const modelOpts = mergedModelOptionsForHarness(agent.id)}
                        {@const activeModel = cfg.defaultModel || defaultModelForHarness(agent.id, prefs.acpPrefs, modelRepo)}
                        {@const effortOpts = effortsForModel(agent.id, activeModel, modelRepo)}
                        {@const hasOverrides = Boolean(prefs.acpPrefs?.[agent.id])}
                        <div class="acp-card">
                          <div class="acp-card-head">
                            <div class="acp-card-title">
                              <span class="acp-badge" translate="no">{agent.badge}</span>
                              <span>{agent.name}</span>
                            </div>
                            {#if hasOverrides}
                              <button
                                type="button"
                                class="btn-ghost"
                                onclick={() => resetAcpPref(agent.id)}
                              >
                                Reset
                              </button>
                            {/if}
                          </div>

                          <div class="card-rows">
                            <div class="pref-row">
                              <span class="pref-label">Default Model</span>
                              <ApexSelect
                                ariaLabel={`${agent.name} default model`}
                                compact={true}
                                disabled={modelOpts.length === 0}
                                placeholder="No models discovered yet"
                                value={activeModel}
                                options={modelOpts.map((m) => ({ value: m.value, label: m.label }))}
                                onChange={(val) => updateAcpPref(agent.id, { defaultModel: val })}
                              />
                            </div>

                            <div class="pref-row">
                              <span class="pref-label">Default Effort</span>
                              <ApexSelect
                                ariaLabel={`${agent.name} default effort`}
                                compact={true}
                                value={cfg.defaultEffort || defaultEffortForHarness(agent.id, prefs.acpPrefs, activeModel, modelRepo)}
                                options={effortOpts.map((ef) => ({ value: ef.value, label: ef.label }))}
                                onChange={(val) => updateAcpPref(agent.id, { defaultEffort: val })}
                              />
                            </div>

                            <div class="pref-row">
                              <div class="pref-label-stack">
                                <span class="pref-label">Mid-Run Enter</span>
                                <span class="pref-desc">
                                  {(cfg.midRunDelivery ?? 'queue') === 'steer'
                                    ? 'Steer: wait for active tool, nudge/feed all pending messages at once (Ctrl+Enter interrupts & clears backlog)'
                                    : 'Queue: send follow-ups one by one after each reply (Ctrl+Enter interrupts & clears backlog)'}
                                </span>
                              </div>
                              <ApexSelect
                                ariaLabel={`${agent.name} mid-run Enter behavior`}
                                compact={true}
                                value={cfg.midRunDelivery ?? 'queue'}
                                options={[
                                  { value: 'queue', label: 'Queue (1-by-1)' },
                                  { value: 'steer', label: 'Steer (nudge all)' },
                                ]}
                                onChange={(val) =>
                                  updateAcpPref(agent.id, {
                                    midRunDelivery: val === 'steer' ? 'steer' : 'queue',
                                  })}
                              />
                            </div>

                            <div class="pref-row">
                              <span class="pref-label">Thought Blocks</span>
                              <button
                                type="button"
                                class="pill-toggle"
                                class:selected={cfg.showThoughts !== false}
                                onclick={() =>
                                  updateAcpPref(agent.id, {
                                    showThoughts: cfg.showThoughts === false ? true : false,
                                  })}
                              >
                                <span class="toggle-dot" aria-hidden="true"></span>
                                <span>{cfg.showThoughts === false ? 'Hidden' : 'Shown'}</span>
                              </button>
                            </div>

                            <div class="pref-row">
                              <span class="pref-label">Auto-Expand Tool Calls</span>
                              <button
                                type="button"
                                class="pill-toggle"
                                class:selected={Boolean(cfg.autoExpandTools)}
                                onclick={() =>
                                  updateAcpPref(agent.id, {
                                    autoExpandTools: !cfg.autoExpandTools,
                                  })}
                              >
                                <span class="toggle-dot" aria-hidden="true"></span>
                                <span>{cfg.autoExpandTools ? 'On' : 'Off'}</span>
                              </button>
                            </div>

                            {#if agent.id === 'claude'}
                              <div class="pref-row">
                                <span class="pref-label">Ultracode (Default)</span>
                                <button
                                  type="button"
                                  class="pill-toggle"
                                  class:selected={Boolean(cfg.ultracode)}
                                  onclick={() =>
                                    updateAcpPref(agent.id, {
                                      ultracode: !cfg.ultracode,
                                    })}
                                >
                                  <span class="toggle-dot" aria-hidden="true"></span>
                                  <span>{cfg.ultracode ? 'On' : 'Off'}</span>
                                </button>
                              </div>
                            {/if}
                          </div>
                        </div>
                      {/each}
                    </div>
                  </section>
                {/if}
              </div>
            {:else if activeTab === 'sidebars'}
              <div class="body-inner">
                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Sidebar Visibility</h3>
                  </div>

                  <div class="settings-card">
                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Left Sidebar</span>
                        <span class="pref-desc">Pin or collapse the primary left rail (⌘B / ⌘[)</span>
                      </div>
                      <button
                        type="button"
                        class="pill-toggle"
                        class:selected={!prefs.leftSidebarCollapsed}
                        onclick={() =>
                          onUpdatePrefs({ ...prefs, leftSidebarCollapsed: !prefs.leftSidebarCollapsed })}
                      >
                        <span class="toggle-dot" aria-hidden="true"></span>
                        <span>{prefs.leftSidebarCollapsed ? 'Hidden' : 'Visible'}</span>
                      </button>
                    </div>

                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Right Sidebar</span>
                        <span class="pref-desc">Pin or collapse the secondary right rail (⌘⇧B / ⌘])</span>
                      </div>
                      <button
                        type="button"
                        class="pill-toggle"
                        class:selected={!prefs.rightSidebarCollapsed}
                        onclick={() =>
                          onUpdatePrefs({ ...prefs, rightSidebarCollapsed: !prefs.rightSidebarCollapsed })}
                      >
                        <span class="toggle-dot" aria-hidden="true"></span>
                        <span>{prefs.rightSidebarCollapsed ? 'Hidden' : 'Visible'}</span>
                      </button>
                    </div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Section Placement</h3>
                    <p class="hint">Dock each workbench section on either the left or right rail.</p>
                  </div>

                  <div class="settings-card">
                    {#each SIDEBAR_SECTIONS as sec (sec)}
                      <div class="pref-row">
                        <span class="pref-label">{SIDEBAR_SECTION_LABELS[sec]}</span>
                        <div class="seg-track" role="group" aria-label={`${SIDEBAR_SECTION_LABELS[sec]} side`}>
                          <button
                            type="button"
                            class="seg-item"
                            class:selected={placement[sec] === 'left'}
                            onclick={() => moveSection(sec, 'left')}
                          >
                            ← Left
                          </button>
                          <button
                            type="button"
                            class="seg-item"
                            class:selected={placement[sec] === 'right'}
                            onclick={() => moveSection(sec, 'right')}
                          >
                            Right →
                          </button>
                        </div>
                      </div>
                    {/each}
                  </div>
                </section>
              </div>
            {:else if activeTab === 'models'}
              <div class="body-inner">
                <section class="section">
                  <div class="section-head-row">
                    <div class="section-header">
                      <h3 class="section-title">Managed Harnesses &amp; Catalog</h3>
                      <p class="hint">Auto-discovered on startup and every 15m with effort variants folded automatically.</p>
                    </div>
                    <div class="btn-group">
                      <button
                        type="button"
                        class="btn-primary"
                        disabled={probingHarnessId !== null}
                        onclick={() => void handleDiscoverModels('')}
                      >
                        {probingHarnessId === '__all__' ? 'Discovering…' : 'Discover All Models'}
                      </button>
                      <button
                        type="button"
                        class="btn-secondary"
                        disabled={loading}
                        onclick={() => void refreshHarnesses()}
                      >
                        {loading ? 'Checking…' : '↻ Refresh'}
                      </button>
                    </div>
                  </div>

                  {#if modelRepo?.path}
                    <div class="code-well-row">
                      <span class="code-well-label">Repository</span>
                      <code class="code-well-path truncate" title={modelRepo.path} translate="no">{modelRepo.path}</code>
                    </div>
                  {/if}

                  {#if harnesses.length === 0}
                    <div class="empty-state">{loading ? 'Loading harnesses…' : 'No harnesses found.'}</div>
                  {:else}
                    <ul class="health-list">
                      {#each harnesses as h (h.id)}
                        {@const busy = busyHarnessId === h.id}
                        <li class="health-row">
                          <div class="health-top">
                            <span class="h-badge" translate="no">{h.badge}</span>
                            <span class="h-name">{h.name}</span>
                            <span
                              class="status-pill"
                              class:pill-ok={h.installed}
                              class:pill-err={!h.installed}
                            >
                              {h.installed ? (h.version ? `Installed · ${h.version}` : 'Installed') : 'Not installed'}
                            </span>
                            <div class="btn-group">
                              {#if h.installed}
                                <button type="button" class="btn-secondary" disabled={busy} onclick={() => beginInstall(h)}>
                                  {busy ? 'Installing…' : 'Reinstall'}
                                </button>
                                <button type="button" class="btn-danger" disabled={busy} onclick={() => void handleUninstall(h.id)}>
                                  Uninstall
                                </button>
                              {:else}
                                <button
                                  type="button"
                                  class="btn-primary"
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
                              <code class="perm-cmd">{h.installSummary}</code>
                              {#if h.installKind === 'binary'}
                                <input
                                  type="text"
                                  class="dir-input"
                                  spellcheck="false"
                                  autocomplete="off"
                                  bind:value={customBinaryPath}
                                  placeholder="Optional: custom local path (leave blank for automatic install)…"
                                  aria-label="Optional custom binary path"
                                />
                              {/if}
                              <div class="btn-group">
                                <button
                                  type="button"
                                  class="btn-primary"
                                  disabled={busy}
                                  onclick={() => void approveInstall(h)}
                                >
                                  {busy ? 'Installing…' : 'Approve & Install'}
                                </button>
                                <button type="button" class="btn-ghost" disabled={busy} onclick={() => (confirmInstallId = null)}>
                                  Cancel
                                </button>
                              </div>
                            </div>
                          {/if}

                          {#if h.installed}
                            <div class="accounts-block">
                              <div class="accounts-head">
                                <span class="sub-section-title">Accounts</span>
                                <button
                                  type="button"
                                  class="btn-secondary btn-sm"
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
                                    class="text-field"
                                    autocomplete="off"
                                    aria-label="Account name"
                                    bind:value={newAccountLabel}
                                    placeholder="Account name (e.g. Work)…"
                                    required
                                  />
                                  <button type="submit" class="btn-primary btn-sm">Add</button>
                                  <button type="button" class="btn-ghost btn-sm" onclick={() => (addingAccountFor = null)}>Cancel</button>
                                </form>
                              {/if}

                              {#if h.accounts.length === 0}
                                <div class="muted">No accounts configured</div>
                              {:else}
                                <ul class="account-list">
                                  {#each h.accounts as acc (acc.id)}
                                    {@const keyId = `${h.id}:${acc.id}`}
                                    <li class="account-row" data-state={acc.active ? 'active' : 'inactive'}>
                                      <div class="account-top">
                                        <button
                                          type="button"
                                          class="acc-select"
                                          class:selected={acc.active}
                                          onclick={() => void handleSetActiveAccount(h.id, acc.id)}
                                        >
                                          <span class="acc-dot" class:active={acc.active} aria-hidden="true"></span>
                                          <span>{acc.label}</span>
                                        </button>
                                        <span
                                          class="status-pill"
                                          class:pill-ok={acc.authStatus === 'ready'}
                                          class:pill-warn={acc.authStatus !== 'ready'}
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
                                            class="btn-secondary btn-sm"
                                            onclick={() => void handleLaunchSignIn(h.id, acc.id)}
                                          >
                                            Sign In
                                          </button>
                                          <button
                                            type="button"
                                            class="btn-secondary btn-sm"
                                            class:pill-accent-btn={acc.hasApiKey}
                                            onclick={() => {
                                              editingKeyFor = editingKeyFor === keyId ? null : keyId;
                                              apiKeyDraft = '';
                                            }}
                                          >
                                            {acc.hasApiKey ? 'Key ✓' : 'API Key'}
                                          </button>
                                          <button
                                            type="button"
                                            class="btn-danger btn-icon-sm"
                                            aria-label={`Remove account ${acc.label}`}
                                            title={`Remove ${acc.label}`}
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
                                            class="dir-input"
                                            autocomplete="off"
                                            spellcheck="false"
                                            aria-label={`${h.authEnvKey} API key`}
                                            bind:value={apiKeyDraft}
                                            placeholder={`${h.authEnvKey} (leave blank to clear)…`}
                                          />
                                          <button type="submit" class="btn-primary btn-sm">Save</button>
                                          <button type="button" class="btn-ghost btn-sm" onclick={() => (editingKeyFor = null)}>Cancel</button>
                                        </form>
                                      {/if}

                                      {#if h.installed}
                                        {@const cat = catalogForAccount(h.id, acc.id)}
                                        {@const probeKey = `${h.id}:${acc.id}`}
                                        {@const accModels = cat?.models ?? []}
                                        <div class="models-block">
                                          <div class="accounts-head">
                                            <span class="sub-section-title">
                                              Models · {acc.label} <span class="mono-count">({accModels.length})</span>
                                              {#if cat?.driftDetected}
                                                <span class="drift-badge" title={cat.driftSummary || 'ACP model catalog changed'}>
                                                  drift: {cat.driftSummary || 'updated'}
                                                </span>
                                              {/if}
                                            </span>
                                            <div class="btn-group">
                                              <button
                                                type="button"
                                                class="btn-secondary btn-sm"
                                                disabled={probingHarnessId !== null}
                                                onclick={() => void handleDiscoverModels(h.id, acc.id)}
                                              >
                                                {probingHarnessId === probeKey ? 'Probing…' : 'Discover'}
                                              </button>
                                              <button
                                                type="button"
                                                class="btn-secondary btn-sm"
                                                onclick={() => {
                                                  addingModelFor = addingModelFor === probeKey ? null : probeKey;
                                                  newModelId = '';
                                                  newModelName = '';
                                                }}
                                              >
                                                + Model
                                              </button>
                                            </div>
                                          </div>

                                          {#if cat?.probeError}
                                            <div class="banner warn-banner" role="alert">{cat.probeError}</div>
                                          {/if}

                                          {#if addingModelFor === probeKey}
                                            <form
                                              class="inline-form"
                                              onsubmit={(e) => {
                                                e.preventDefault();
                                                void handleAddCustomModel(h.id, acc.id);
                                              }}
                                            >
                                              <input
                                                type="text"
                                                class="dir-input"
                                                spellcheck="false"
                                                autocomplete="off"
                                                aria-label="Custom model ID"
                                                bind:value={newModelId}
                                                placeholder="Model ID (e.g. claude-opus-5-5)…"
                                                required
                                              />
                                              <input
                                                type="text"
                                                class="text-field"
                                                autocomplete="off"
                                                aria-label="Display label"
                                                bind:value={newModelName}
                                                placeholder="Display label (optional)…"
                                              />
                                              <button type="submit" class="btn-primary btn-sm">Add</button>
                                              <button type="button" class="btn-ghost btn-sm" onclick={() => (addingModelFor = null)}>Cancel</button>
                                            </form>
                                          {/if}

                                          {#if accModels.length === 0}
                                            <div class="muted">No models discovered yet for {acc.label}</div>
                                          {:else}
                                            <ul class="model-list">
                                              {#each accModels as rm (rm.id)}
                                                <li
                                                  class="model-row"
                                                  class:is-current={cat?.currentModelId === rm.id}
                                                  class:is-disabled={rm.enabled === false}
                                                  title={`${rm.id} (${rm.source})${rm.efforts?.length ? ` · efforts: ${rm.efforts.join(', ')}` : ''}${rm.seenAt ? ` · seen ${rm.seenAt}` : ''}`}
                                                >
                                                  <label class="model-toggle">
                                                    <input
                                                      type="checkbox"
                                                      checked={rm.enabled !== false}
                                                      onchange={(e) =>
                                                        void handleToggleModelEnabled(
                                                          h.id,
                                                          acc.id,
                                                          rm.id,
                                                          (e.currentTarget as HTMLInputElement).checked,
                                                        )}
                                                    />
                                                    <span class="model-row-name">{rm.name || rm.id}</span>
                                                    {#if rm.name && rm.name !== rm.id}
                                                      <span class="model-row-id" translate="no">{rm.id}</span>
                                                    {/if}
                                                  </label>
                                                  <div class="model-row-meta">
                                                    {#if rm.efforts && rm.efforts.length > 0}
                                                      <span class="model-efforts">{rm.efforts.join(' · ')}</span>
                                                    {/if}
                                                    <span class="model-source source-{rm.source}">{rm.source}</span>
                                                    {#if rm.source === 'custom'}
                                                      <button
                                                        type="button"
                                                        class="chip-remove"
                                                        aria-label={`Remove ${rm.id}`}
                                                        onclick={() => void handleRemoveCustomModel(h.id, acc.id, rm.id)}
                                                      >
                                                        ×
                                                      </button>
                                                    {/if}
                                                  </div>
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
                            </div>
                          {/if}
                        </li>
                      {/each}
                    </ul>
                  {/if}
                </section>
              </div>
            {:else if activeTab === 'voice'}
              <div class="body-inner">
                <section class="section">
                  <div class="section-head-row">
                    <div class="section-header">
                      <h3 class="section-title">Local Open-Source Voice Mode</h3>
                    </div>
                    <span
                      class="status-pill"
                      class:pill-ok={voiceStatus.engineInstalled && voiceStatus.activeModelReady}
                      class:pill-err={Boolean(voiceStatus.lastError)}
                      class:pill-accent={voiceStatus.downloading}
                      class:pill-warn={!voiceStatus.downloading && !(voiceStatus.engineInstalled && voiceStatus.activeModelReady) && !voiceStatus.lastError}
                    >
                      {voiceStatus.serverRunning
                        ? 'Warm Server'
                        : voiceStatus.engineInstalled && voiceStatus.activeModelReady
                          ? 'Ready'
                          : voiceStatus.downloading
                            ? `Downloading ${voiceStatus.downloadProgress}%`
                            : 'Setup Required'}
                    </span>
                  </div>
                  <p class="hint">
                    100% local open-source transcription powered by MIT-licensed <code>whisper.cpp</code> and OpenAI Whisper GGML weights. Zero cloud APIs or OS ASR services are used. Hold <strong>Ctrl+Space</strong> (macOS &amp; Windows/Linux), hold the <strong>Mic</strong> button, or press <strong>Ctrl+Shift+Space</strong> anytime. Plain Spacebar and Cmd+Space never trigger voice recording.
                  </p>

                  {#if voiceError || voiceStatus.lastError}
                    <div class="banner err-banner" role="alert">{voiceError || voiceStatus.lastError}</div>
                  {/if}

                  {#if voiceStatus.downloading}
                    <div class="voice-progress-card" role="status" aria-live="polite">
                      <div class="voice-progress-head">
                        <span>Downloading {voiceStatus.downloadTarget || 'asset'}…</span>
                        <span class="mono-num">{voiceStatus.downloadProgress}%</span>
                      </div>
                      <div class="voice-progress-track">
                        <div
                          class="voice-progress-fill"
                          style="width: {voiceStatus.downloadProgress}%"
                        ></div>
                      </div>
                    </div>
                  {/if}

                  <div class="settings-card">
                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Push-to-Talk Voice Mode</span>
                        <span class="pref-desc">Hold Ctrl+Space (~{voiceStatus.config.holdDelayMs}ms) to dictate into the active prompt</span>
                      </div>
                      <button
                        type="button"
                        class="pill-toggle"
                        class:selected={voiceStatus.config.enabled}
                        disabled={voiceBusy}
                        onclick={() => void applyVoiceConfig({ enabled: !voiceStatus.config.enabled })}
                      >
                        <span class="toggle-dot" aria-hidden="true"></span>
                        <span>{voiceStatus.config.enabled ? 'Enabled' : 'Disabled'}</span>
                      </button>
                    </div>

                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Live Streaming Preview</span>
                        <span class="pref-desc">Show rolling local transcript while holding Ctrl+Space; refine on release</span>
                      </div>
                      <button
                        type="button"
                        class="pill-toggle"
                        class:selected={voiceStatus.config.livePreview}
                        disabled={voiceBusy}
                        onclick={() =>
                          void applyVoiceConfig({ livePreview: !voiceStatus.config.livePreview })}
                      >
                        <span class="toggle-dot" aria-hidden="true"></span>
                        <span>{voiceStatus.config.livePreview ? 'On' : 'Off'}</span>
                      </button>
                    </div>

                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">After Transcription</span>
                        <span class="pref-desc">Insert into composer for review/editing, or auto-send immediately on release</span>
                      </div>
                      <button
                        type="button"
                        class="pill-toggle"
                        class:selected={voiceStatus.config.autoSend}
                        disabled={voiceBusy}
                        onclick={() => void applyVoiceConfig({ autoSend: !voiceStatus.config.autoSend })}
                      >
                        <span class="toggle-dot" aria-hidden="true"></span>
                        <span>{voiceStatus.config.autoSend ? 'Auto-send' : 'Insert into composer'}</span>
                      </button>
                    </div>

                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">PTT Hold Delay (ms)</span>
                        <span class="pref-desc">Minimum hold duration (100–2000ms) before recording engages</span>
                      </div>
                      <div class="builtin-row-controls">
                        <input
                          type="number"
                          class="port-input"
                          min="100"
                          max="2000"
                          step="50"
                          bind:value={voiceHoldDelayDraft}
                          disabled={voiceBusy}
                          aria-label="Push-to-talk hold delay in milliseconds"
                          onkeydown={(e) => {
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              void applyVoiceConfig({});
                            }
                          }}
                        />
                        <button
                          type="button"
                          class="btn-secondary btn-sm"
                          disabled={
                            voiceBusy ||
                            Number.parseInt(voiceHoldDelayDraft, 10) === voiceStatus.config.holdDelayMs
                          }
                          onclick={() => void applyVoiceConfig({})}
                        >
                          Apply
                        </button>
                      </div>
                    </div>

                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Transcription Language</span>
                        <span class="pref-desc">Use <code>en</code> for English models or <code>auto</code> for multilingual models</span>
                      </div>
                      <div class="builtin-row-controls">
                        <ApexSelect
                          value={voiceStatus.config.language || 'en'}
                          options={VOICE_LANGUAGE_OPTIONS}
                          ariaLabel="Transcription language"
                          compact={true}
                          disabled={voiceBusy}
                          onChange={(val) => void applyVoiceConfig({ language: val })}
                        />
                      </div>
                    </div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-head-row">
                    <div class="section-header">
                      <h3 class="section-title">Transcription Engine (whisper.cpp)</h3>
                    </div>
                    <div class="builtin-row-controls">
                      <button
                        type="button"
                        class="btn-primary btn-sm"
                        disabled={voiceBusy || voiceStatus.downloading}
                        onclick={() => void handleInstallVoiceEngine()}
                      >
                        {voiceStatus.engineInstalled ? 'Reinstall whisper.cpp' : 'Install whisper.cpp'}
                      </button>
                      <button
                        type="button"
                        class="btn-secondary btn-sm"
                        disabled={
                          voiceBusy ||
                          voiceStatus.downloading ||
                          !voiceStatus.engineInstalled ||
                          !voiceStatus.activeModelReady
                        }
                        onclick={() => void handleWarmUpVoice()}
                      >
                        {voiceStatus.serverRunning ? 'Server Warm ✓' : 'Warm Up Server'}
                      </button>
                    </div>
                  </div>

                  <p class="hint">
                    {#if voiceStatus.engineInstalled}
                      Engine: <code>{voiceStatus.engineKind || 'whisper-server'}</code>
                      {#if voiceStatus.engineBinary}
                        · <code>{voiceStatus.engineBinary}</code>
                      {/if}
                    {:else if voiceStatus.platformHint}
                      {voiceStatus.platformHint}
                    {:else}
                      Click <strong>Install whisper.cpp</strong> to download the managed local binary, or point to a custom local binary or loopback server below.
                    {/if}
                  </p>

                  <div class="settings-card">
                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Custom Binary Path</span>
                        <span class="pref-desc">Optional path to local <code>whisper-server</code> or <code>whisper-cli</code></span>
                      </div>
                      <div class="builtin-row-controls">
                        <input
                          type="text"
                          class="browser-bin-input"
                          spellcheck="false"
                          autocomplete="off"
                          bind:value={voiceCustomBinDraft}
                          placeholder="Managed install if empty…"
                          aria-label="Custom whisper.cpp binary path"
                          disabled={voiceBusy}
                          onkeydown={(e) => {
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              void applyVoiceConfig({});
                            }
                          }}
                        />
                        <button
                          type="button"
                          class="btn-secondary btn-sm"
                          disabled={
                            voiceBusy ||
                            voiceCustomBinDraft.trim() === (voiceStatus.config.customBinaryPath ?? '')
                          }
                          onclick={() => void applyVoiceConfig({})}
                        >
                          Save
                        </button>
                      </div>
                    </div>

                    <div class="pref-row">
                      <div class="pref-meta">
                        <span class="pref-label">Localhost Server URL</span>
                        <span class="pref-desc">Optional loopback-only server (e.g. <code>http://127.0.0.1:8178/inference</code>)</span>
                      </div>
                      <div class="builtin-row-controls">
                        <input
                          type="url"
                          class="browser-bin-input"
                          spellcheck="false"
                          autocomplete="off"
                          bind:value={voiceCustomUrlDraft}
                          placeholder="http://127.0.0.1:8178/inference…"
                          aria-label="Custom local whisper server URL"
                          disabled={voiceBusy}
                          onkeydown={(e) => {
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              void applyVoiceConfig({});
                            }
                          }}
                        />
                        <button
                          type="button"
                          class="btn-secondary btn-sm"
                          disabled={
                            voiceBusy ||
                            voiceCustomUrlDraft.trim() === (voiceStatus.config.customServerUrl ?? '')
                          }
                          onclick={() => void applyVoiceConfig({})}
                        >
                          Save
                        </button>
                      </div>
                    </div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Open-Source Whisper GGML Models</h3>
                  </div>

                  <div class="voice-model-list">
                    {#each voiceStatus.models as model (model.id)}
                      {@const isActive = voiceStatus.activeModelId === model.id}
                      <div class="voice-model-card" class:active={isActive}>
                        <div class="voice-model-main">
                          <div class="mcp-card-head">
                            <span class="mcp-name">{model.name}</span>
                            <span class="meta-chip mono-num">{model.sizeLabel}</span>
                            {#if model.multilingual}
                              <span class="meta-chip">Multilingual</span>
                            {/if}
                            {#if model.installed}
                              <span class="status-pill pill-ok">Installed</span>
                            {/if}
                            {#if isActive}
                              <span class="status-pill pill-accent">Active</span>
                            {/if}
                          </div>
                          <p class="pref-desc">{model.description}</p>
                        </div>
                        <div class="builtin-row-controls">
                          {#if !model.installed}
                            <button
                              type="button"
                              class="btn-primary btn-sm"
                              disabled={voiceBusy || voiceStatus.downloading}
                              onclick={() => void handleDownloadVoiceModel(model.id)}
                            >
                              Download
                            </button>
                          {/if}
                          <button
                            type="button"
                            class={isActive ? 'btn-secondary btn-sm is-selected-pill' : 'btn-secondary btn-sm'}
                            disabled={voiceBusy || isActive}
                            onclick={() => void applyVoiceConfig({ modelId: model.id })}
                          >
                            {isActive ? 'Selected' : 'Use Model'}
                          </button>
                        </div>
                      </div>
                    {/each}
                  </div>
                </section>
              </div>
            {:else if activeTab === 'vault'}
              <VaultPane
                bind:this={vaultPaneRef}
                {client}
                {workspaces}
                {activeWorkspaceId}
                embedded={true}
                onOpenSettings={() => (activeTab = 'mcp')}
              />
            {:else if activeTab === 'mcp'}
              <div class="body-inner">
                <section class="section">
                  <div class="section-head-row">
                    <div class="section-header">
                      <h3 class="section-title">Built-in MCP Servers</h3>
                      <p class="hint">
                        Toggle ApexCode's built-in loopback MCP servers independently for internal ACP sessions and external MCP clients (<code>agy</code> CLI, Claude Desktop).
                      </p>
                    </div>
                    <button type="button" class="btn-secondary btn-sm" onclick={() => (activeTab = 'vault')}>
                      Manage Vault
                    </button>
                  </div>

                  {#if vaultMCPError}
                    <div class="banner err-banner" role="alert">{vaultMCPError}</div>
                  {/if}

                  <div class="builtin-mcp-list">
                    <!-- apexcode-vault -->
                    <div class="builtin-mcp-card">
                      <div class="builtin-mcp-head">
                        <div class="mcp-card-head">
                          <span class="mcp-name" translate="no">apexcode-vault</span>
                          <span class="meta-chip">Credential Vault</span>
                        </div>
                        <button type="button" class="btn-ghost btn-sm" onclick={() => (activeTab = 'vault')}>
                          Manage Credentials →
                        </button>
                      </div>

                      <div class="card-rows">
                        <div class="pref-row">
                          <div class="pref-meta">
                            <span class="pref-label">Internal MCP</span>
                            <span class="pref-desc">Inject into ApexCode ACP sessions with a per-thread bearer token</span>
                          </div>
                          <div class="builtin-row-controls">
                            <span
                              class="status-pill"
                              class:pill-ok={vaultMCP.internalEnabled}
                            >
                              {vaultMCP.internalEnabled ? 'Running' : 'Off'}
                            </span>
                            <button
                              type="button"
                              class="pill-toggle"
                              class:selected={vaultMCP.internalEnabled}
                              disabled={vaultMCPBusy}
                              onclick={() => void applyVaultMCPConfig({ internalEnabled: !vaultMCP.internalEnabled })}
                            >
                              <span class="toggle-dot" aria-hidden="true"></span>
                              <span>{vaultMCP.internalEnabled ? 'Enabled' : 'Disabled'}</span>
                            </button>
                          </div>
                        </div>

                        <div class="pref-row">
                          <div class="pref-meta">
                            <span class="pref-label">External MCP</span>
                            <span class="pref-desc">Expose on localhost for external MCP clients (agy CLI / Claude Desktop)</span>
                          </div>
                          <div class="builtin-row-controls">
                            <span
                              class="status-pill"
                              class:pill-ok={vaultMCP.externalRunning}
                              class:pill-err={vaultMCP.externalEnabled && Boolean(vaultMCP.externalError)}
                            >
                              {vaultMCP.externalRunning
                                ? 'Listening'
                                : vaultMCP.externalEnabled && vaultMCP.externalError
                                  ? 'Error'
                                  : 'Off'}
                            </span>
                            <label class="port-field">
                              <span>Port</span>
                              <input
                                type="number"
                                class="port-input"
                                min="1024"
                                max="65535"
                                bind:value={vaultPortDraft}
                                disabled={vaultMCPBusy}
                                aria-label="External Vault MCP port"
                                onkeydown={(e) => {
                                  if (e.key === 'Enter') {
                                    e.preventDefault();
                                    void applyVaultMCPConfig({});
                                  }
                                }}
                              />
                            </label>
                            <button
                              type="button"
                              class="btn-secondary btn-sm"
                              disabled={vaultMCPBusy || Number.parseInt(vaultPortDraft, 10) === vaultMCP.externalPort}
                              onclick={() => void applyVaultMCPConfig({})}
                            >
                              Apply Port
                            </button>
                            <button
                              type="button"
                              class="pill-toggle"
                              class:selected={vaultMCP.externalEnabled}
                              disabled={vaultMCPBusy}
                              onclick={() => void applyVaultMCPConfig({ externalEnabled: !vaultMCP.externalEnabled })}
                            >
                              <span class="toggle-dot" aria-hidden="true"></span>
                              <span>{vaultMCP.externalEnabled ? 'Enabled' : 'Disabled'}</span>
                            </button>
                          </div>
                        </div>
                      </div>

                      {#if vaultMCP.externalError}
                        <div class="banner err-banner" role="alert">{vaultMCP.externalError}</div>
                      {/if}

                      {#if vaultMCP.externalEnabled || vaultMCP.externalRunning || vaultMCP.externalToken}
                        {@const extUrl = resolveExternalMCPUrl(vaultMCP)}
                        <div class="ext-config-box">
                          <div class="ext-config-row">
                            <span class="ext-label">URL</span>
                            <code class="ext-val" translate="no">{extUrl}</code>
                            <button
                              type="button"
                              class="btn-secondary btn-sm"
                              class:is-flashed={vaultCopiedKey === 'url'}
                              onclick={() => void copyVaultValue('url', extUrl)}
                            >
                              {vaultCopiedKey === 'url' ? 'Copied ✓' : 'Copy URL'}
                            </button>
                          </div>
                          <div class="ext-config-row">
                            <span class="ext-label">Bearer Token</span>
                            <code class="ext-val" translate="no">
                              {vaultShowToken && vaultMCP.externalToken
                                ? vaultMCP.externalToken
                                : maskBearerToken(vaultMCP.externalToken)}
                            </code>
                            <div class="btn-group">
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                disabled={!vaultMCP.externalToken}
                                onclick={() => (vaultShowToken = !vaultShowToken)}
                              >
                                {vaultShowToken ? 'Hide' : 'Show'}
                              </button>
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                class:is-flashed={vaultCopiedKey === 'token'}
                                disabled={vaultMCPBusy}
                                onclick={() => void handleCopyExternalToken()}
                              >
                                {vaultCopiedKey === 'token' ? 'Copied ✓' : 'Copy Token'}
                              </button>
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                class:is-flashed={vaultCopiedKey === 'snippet'}
                                disabled={vaultMCPBusy}
                                onclick={() => void handleCopyExternalSnippet()}
                              >
                                {vaultCopiedKey === 'snippet' ? 'Copied ✓' : 'Copy JSON Snippet'}
                              </button>
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                class:is-flashed={vaultCopiedKey === 'rotate'}
                                disabled={vaultMCPBusy}
                                onclick={() => void handleRotateExternalToken()}
                              >
                                {vaultCopiedKey === 'rotate' ? 'Rotated ✓' : 'Rotate Token'}
                              </button>
                            </div>
                          </div>
                        </div>
                      {/if}
                    </div>

                    <!-- apexcode-browser (Chromium Agentic Browser MCP) -->
                    <div class="builtin-mcp-card">
                      <div class="builtin-mcp-head">
                        <div class="mcp-card-head">
                          <span class="mcp-name" translate="no">apexcode-browser</span>
                          <span class="meta-chip">Agentic Browser</span>
                          <span
                            class="status-pill"
                            class:pill-ok={browserActiveEngineLabel !== 'Not detected'}
                            title={browserMCP.chromiumBinary || browserMCP.geckoBinary || 'Engine binary discovery'}
                          >
                            {browserActiveEngineLabel}
                          </span>
                          {#if browserMCP.openTabs > 0}
                            <span class="meta-chip mono-num">
                              {browserMCP.openTabs} {browserMCP.openTabs === 1 ? 'tab' : 'tabs'}
                            </span>
                          {/if}
                        </div>
                      </div>
                      <p class="card-summary">
                        In-pane embedded Chromium (CEF) agentic browser with domain-verified blind Vault autofill, secret taint scrubbing, and human handoff (with External Chromium CDP &amp; Gecko fallbacks).
                      </p>

                      {#if browserMCPError}
                        <div class="banner err-banner" role="alert">{browserMCPError}</div>
                      {/if}

                      <div class="card-rows">
                        <div class="pref-row">
                          <div class="pref-meta">
                            <span class="pref-label">Browser Engine</span>
                            <span class="pref-desc">
                              {#if browserMCP.embeddedCef || browserMCP.chromiumBinary || browserMCP.geckoBinary}
                                Detected: {[
                                  browserMCP.embeddedCef ? 'Embedded Chromium (CEF)' : '',
                                  browserMCP.chromiumBinary ? `Chromium (${browserMCP.chromiumBinary})` : '',
                                  browserMCP.geckoBinary ? `Gecko (${browserMCP.geckoBinary})` : '',
                                ]
                                  .filter(Boolean)
                                  .join(' · ')}
                              {:else}
                                Select Auto (Embedded CEF), Embedded Chromium (CEF), External Chromium (CDP), or Gecko (BiDi)
                              {/if}
                            </span>
                          </div>
                          <div class="builtin-row-controls">
                            <ApexSelect
                              value={browserEngineDraft}
                              options={[
                                { value: 'auto', label: 'Auto (Embedded CEF)' },
                                { value: 'cef', label: 'Embedded Chromium (CEF)' },
                                { value: 'chromium', label: 'External Chromium (CDP)' },
                                { value: 'gecko', label: 'Gecko (BiDi)' },
                              ]}
                              ariaLabel="Browser Engine"
                              compact={true}
                              disabled={browserMCPBusy}
                              onChange={(v) => {
                                browserEngineDraft = v;
                                void applyBrowserMCPConfig({ engine: v });
                              }}
                            />
                          </div>
                        </div>

                        <div class="pref-row">
                          <div class="pref-meta">
                            <span class="pref-label">Custom Binary Path</span>
                            <span class="pref-desc">Optional override path to Chrome/Chromium or Firefox binary</span>
                          </div>
                          <div class="builtin-row-controls">
                            <input
                              type="text"
                              class="browser-bin-input"
                              spellcheck="false"
                              autocomplete="off"
                              bind:value={browserCustomBinDraft}
                              placeholder="Auto-detected if empty…"
                              aria-label="Custom browser binary path"
                              disabled={browserMCPBusy}
                              onkeydown={(e) => {
                                if (e.key === 'Enter') {
                                  e.preventDefault();
                                  void applyBrowserMCPConfig({});
                                }
                              }}
                            />
                            <button
                              type="button"
                              class="btn-secondary btn-sm"
                              disabled={
                                browserMCPBusy ||
                                (browserCustomBinDraft.trim() === (browserMCP.customBinaryPath ?? '') &&
                                  browserEngineDraft === (browserMCP.engine || 'auto'))
                              }
                              onclick={() => void applyBrowserMCPConfig({})}
                            >
                              Save
                            </button>
                          </div>
                        </div>

                        <div class="pref-row">
                          <div class="pref-meta">
                            <span class="pref-label">Internal MCP</span>
                            <span class="pref-desc">Inject into ApexCode ACP sessions with a per-thread bearer token</span>
                          </div>
                          <div class="builtin-row-controls">
                            <span
                              class="status-pill"
                              class:pill-ok={browserMCP.internalEnabled}
                            >
                              {browserMCP.internalEnabled ? 'Running' : 'Off'}
                            </span>
                            <button
                              type="button"
                              class="pill-toggle"
                              class:selected={browserMCP.internalEnabled}
                              disabled={browserMCPBusy}
                              onclick={() =>
                                void applyBrowserMCPConfig({
                                  internalEnabled: !browserMCP.internalEnabled,
                                })}
                            >
                              <span class="toggle-dot" aria-hidden="true"></span>
                              <span>{browserMCP.internalEnabled ? 'Enabled' : 'Disabled'}</span>
                            </button>
                          </div>
                        </div>

                        <div class="pref-row">
                          <div class="pref-meta">
                            <span class="pref-label">External MCP</span>
                            <span class="pref-desc">Expose on localhost for external MCP clients (agy CLI / Claude Desktop)</span>
                          </div>
                          <div class="builtin-row-controls">
                            <span
                              class="status-pill"
                              class:pill-ok={browserMCP.externalRunning}
                              class:pill-err={browserMCP.externalEnabled && Boolean(browserMCP.externalError)}
                            >
                              {browserMCP.externalRunning
                                ? 'Listening'
                                : browserMCP.externalEnabled && browserMCP.externalError
                                  ? 'Error'
                                  : 'Off'}
                            </span>
                            <label class="port-field">
                              <span>Port</span>
                              <input
                                type="number"
                                class="port-input"
                                min="1024"
                                max="65535"
                                bind:value={browserPortDraft}
                                disabled={browserMCPBusy}
                                aria-label="External Browser MCP port"
                                onkeydown={(e) => {
                                  if (e.key === 'Enter') {
                                    e.preventDefault();
                                    void applyBrowserMCPConfig({});
                                  }
                                }}
                              />
                            </label>
                            <button
                              type="button"
                              class="btn-secondary btn-sm"
                              disabled={
                                browserMCPBusy ||
                                Number.parseInt(browserPortDraft, 10) === browserMCP.externalPort
                              }
                              onclick={() => void applyBrowserMCPConfig({})}
                            >
                              Apply Port
                            </button>
                            <button
                              type="button"
                              class="pill-toggle"
                              class:selected={browserMCP.externalEnabled}
                              disabled={browserMCPBusy}
                              onclick={() =>
                                void applyBrowserMCPConfig({
                                  externalEnabled: !browserMCP.externalEnabled,
                                })}
                            >
                              <span class="toggle-dot" aria-hidden="true"></span>
                              <span>{browserMCP.externalEnabled ? 'Enabled' : 'Disabled'}</span>
                            </button>
                          </div>
                        </div>
                      </div>

                      {#if browserMCP.externalError}
                        <div class="banner err-banner" role="alert">{browserMCP.externalError}</div>
                      {/if}

                      {#if browserMCP.externalEnabled || browserMCP.externalRunning || browserMCP.externalToken}
                        {@const extBrowserUrl = resolveBrowserExternalUrl(browserMCP)}
                        <div class="ext-config-box">
                          <div class="ext-config-row">
                            <span class="ext-label">URL</span>
                            <code class="ext-val" translate="no">{extBrowserUrl}</code>
                            <button
                              type="button"
                              class="btn-secondary btn-sm"
                              class:is-flashed={browserCopiedKey === 'url'}
                              onclick={() => void copyBrowserValue('url', extBrowserUrl)}
                            >
                              {browserCopiedKey === 'url' ? 'Copied ✓' : 'Copy URL'}
                            </button>
                          </div>
                          <div class="ext-config-row">
                            <span class="ext-label">Bearer Token</span>
                            <code class="ext-val" translate="no">
                              {browserShowToken && browserMCP.externalToken
                                ? browserMCP.externalToken
                                : maskBearerToken(browserMCP.externalToken)}
                            </code>
                            <div class="btn-group">
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                disabled={!browserMCP.externalToken}
                                onclick={() => (browserShowToken = !browserShowToken)}
                              >
                                {browserShowToken ? 'Hide' : 'Show'}
                              </button>
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                class:is-flashed={browserCopiedKey === 'token'}
                                disabled={browserMCPBusy}
                                onclick={() => void handleCopyBrowserToken()}
                              >
                                {browserCopiedKey === 'token' ? 'Copied ✓' : 'Copy Token'}
                              </button>
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                class:is-flashed={browserCopiedKey === 'snippet'}
                                disabled={browserMCPBusy}
                                onclick={() => void handleCopyBrowserSnippet()}
                              >
                                {browserCopiedKey === 'snippet' ? 'Copied ✓' : 'Copy JSON Snippet'}
                              </button>
                              <button
                                type="button"
                                class="btn-secondary btn-sm"
                                class:is-flashed={browserCopiedKey === 'rotate'}
                                disabled={browserMCPBusy}
                                onclick={() => void handleRotateBrowserToken()}
                              >
                                {browserCopiedKey === 'rotate' ? 'Rotated ✓' : 'Rotate Token'}
                              </button>
                            </div>
                          </div>
                        </div>
                      {/if}
                    </div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-head-row">
                    <div class="section-header">
                      <h3 class="section-title">Global MCP Servers</h3>
                      <p class="hint">
                        Define an MCP server once and inject it into every new or resumed ACP session across all harnesses. Built-in <code>apexcode</code> broker is always attached.
                      </p>
                    </div>
                    <button type="button" class="btn-primary btn-sm" onclick={openNewMCPForm}>
                      + Add MCP Server
                    </button>
                  </div>

                  {#if mcpError}
                    <div class="banner err-banner" role="alert">{mcpError}</div>
                  {/if}

                  {#if mcpFormOpen}
                    <form class="mcp-form" onsubmit={handleSaveMCPServer}>
                      <div class="mcp-form-row">
                        <label class="mcp-field">
                          <span>Name</span>
                          <input
                            type="text"
                            autocomplete="off"
                            spellcheck="false"
                            bind:value={mcpName}
                            placeholder="e.g. github, postgres, context7…"
                            required
                          />
                        </label>
                        <div class="mcp-field">
                          <span>Transport</span>
                          <ApexSelect
                            value={mcpTransport}
                            options={[
                              { value: 'stdio', label: 'stdio (command)' },
                              { value: 'http', label: 'http (Streamable HTTP)' },
                              { value: 'sse', label: 'sse (Server-Sent Events)' },
                            ]}
                            ariaLabel="MCP transport"
                            onChange={(v) => {
                              if (v === 'stdio' || v === 'http' || v === 'sse') mcpTransport = v;
                            }}
                          />
                        </div>
                      </div>

                      {#if mcpTransport === 'stdio'}
                        <div class="mcp-form-row">
                          <label class="mcp-field">
                            <span>Command</span>
                            <input
                              type="text"
                              autocomplete="off"
                              spellcheck="false"
                              bind:value={mcpCommand}
                              placeholder="e.g. npx, uvx, /usr/local/bin/mcp-server…"
                              required
                            />
                          </label>
                          <label class="mcp-field">
                            <span>Args (space-separated)</span>
                            <input
                              type="text"
                              autocomplete="off"
                              spellcheck="false"
                              bind:value={mcpArgsText}
                              placeholder="e.g. -y @modelcontextprotocol/server-github…"
                            />
                          </label>
                        </div>
                        <label class="mcp-field">
                          <span>Environment variables (one KEY=VALUE per line)</span>
                          <textarea
                            rows="2"
                            autocomplete="off"
                            spellcheck="false"
                            bind:value={mcpEnvText}
                            placeholder="GITHUB_TOKEN=ghp_…"
                          ></textarea>
                        </label>
                      {:else}
                        <label class="mcp-field">
                          <span>URL</span>
                          <input
                            type="url"
                            autocomplete="off"
                            spellcheck="false"
                            bind:value={mcpURL}
                            placeholder="https://example.com/mcp…"
                            required
                          />
                        </label>
                        <label class="mcp-field">
                          <span>HTTP Headers (one Name: Value per line)</span>
                          <textarea
                            rows="2"
                            autocomplete="off"
                            spellcheck="false"
                            bind:value={mcpHeadersText}
                            placeholder="Authorization: Bearer …"
                          ></textarea>
                        </label>
                      {/if}

                      <div class="mcp-form-actions">
                        <button
                          type="button"
                          class="btn-ghost"
                          onclick={() => {
                            mcpFormOpen = false;
                            mcpError = null;
                          }}
                        >
                          Cancel
                        </button>
                        <button type="submit" class="btn-primary" disabled={mcpBusy}>
                          {mcpEditId ? 'Update Server' : 'Save Server'}
                        </button>
                      </div>
                    </form>
                  {/if}

                  {#if mcpServers.length === 0}
                    <div class="empty-state">
                      No global MCP servers configured yet. Click <strong>+ Add MCP Server</strong> to define one for all ACP sessions.
                    </div>
                  {:else}
                    <ul class="mcp-list">
                      {#each mcpServers as srv (srv.id)}
                        <li class="mcp-card" class:disabled={!srv.enabled}>
                          <div class="mcp-card-main">
                            <div class="mcp-card-head">
                              <span class="mcp-name">{srv.name}</span>
                              <span class="meta-chip mono-code" translate="no">{srv.transport}</span>
                              {#if !srv.enabled}
                                <span class="status-pill">Disabled</span>
                              {/if}
                            </div>
                            <div class="mcp-endpoint">
                              {#if srv.transport === 'stdio'}
                                <code translate="no">{srv.command}{srv.args?.length ? ' ' + srv.args.join(' ') : ''}</code>
                              {:else}
                                <code translate="no">{srv.url}</code>
                              {/if}
                            </div>
                          </div>
                          <div class="mcp-card-actions">
                            <button
                              type="button"
                              class="pill-toggle"
                              class:selected={srv.enabled}
                              disabled={mcpBusy}
                              onclick={() => void handleToggleMCPServer(srv)}
                            >
                              <span class="toggle-dot" aria-hidden="true"></span>
                              <span>{srv.enabled ? 'Enabled' : 'Disabled'}</span>
                            </button>
                            <button type="button" class="btn-secondary btn-sm" disabled={mcpBusy} onclick={() => openEditMCPForm(srv)}>
                              Edit
                            </button>
                            <button
                              type="button"
                              class="btn-danger btn-sm"
                              disabled={mcpBusy}
                              onclick={() => void handleDeleteMCPServer(srv)}
                            >
                              Remove
                            </button>
                          </div>
                        </li>
                      {/each}
                    </ul>
                  {/if}
                </section>
              </div>
            {:else}
              <div class="body-inner">
                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Keyboard Shortcuts</h3>
                  </div>

                  <div class="settings-card shortcut-card">
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + T</kbd><span>New Screen (launcher)</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + Shift + T</kbd><span>New external window</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + W</kbd><span>Close active subtab, pane, or Screen</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + D / ⇧D</kbd><span>Split pane right / down inside current Screen</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">Shift + Tab</kbd><span>Cycle split panes in order (1 → 2 → 3)</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">Ctrl + Tab / ⇧Tab</kbd><span>Next / previous Screen</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + [ / ]</kbd><span>Pin/unpin left / right sidebar</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + B / ⇧B</kbd><span>Pin/unpin left / right sidebar</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">Ctrl + ~ / `</kbd><span>Open Quick Jump Console (windows, screens, panes, settings, threads)</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + K</kbd><span>Open Quick Jump Console</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + ,</kbd><span>Open Settings window</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + Space</kbd><span>Push-to-talk local Voice Mode (hold to speak, release to transcribe)</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + Shift + Space</kbd><span>Push-to-talk local Voice Mode (alternate shortcut)</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">Arrow keys / Tab</kbd><span>Spatial TUI element focus navigation across the shell</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">Alt + ← / →</kbd><span>Files browser Back / Forward history</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + Shift + O</kbd><span>Pop out / re-dock thread window</span></div>
                    <div class="shortcut-row"><kbd class="kbd-key">⌘/Ctrl + = / − / 0</kbd><span>UI scale in / out / reset</span></div>
                  </div>
                </section>

                <section class="section">
                  <div class="section-header">
                    <h3 class="section-title">Chat Slash Commands</h3>
                  </div>

                  <div class="settings-card shortcut-card">
                    <div class="shortcut-row"><code class="slash-key">/</code><span>Open ACP command &amp; custom skills menu</span></div>
                    <div class="shortcut-row"><code class="slash-key">/rename &lt;title&gt;</code><span>Rename thread &amp; window title</span></div>
                    <div class="shortcut-row"><code class="slash-key">/archive</code><span>Archive and settle chat session</span></div>
                    <div class="shortcut-row"><code class="slash-key">/detach · /redock</code><span>Pop out or re-dock thread window</span></div>
                    <div class="shortcut-row"><code class="slash-key">/resume · /restart</code><span>Resume or start fresh ACP session</span></div>
                    <div class="shortcut-row"><code class="slash-key">/stop · /cancel</code><span>Stop session or cancel active turn</span></div>
                    <div class="shortcut-row"><code class="slash-key">/clear</code><span>Clear local chat scrollback</span></div>
                    <div class="shortcut-row"><code class="slash-key">/browser [url]</code><span>Open Chromium Agentic Browser subtab</span></div>
                    <div class="shortcut-row"><code class="slash-key">/vault</code><span>Open Credential Vault (Settings window → Vault)</span></div>
                    <div class="shortcut-row"><code class="slash-key">/env</code><span>Open Project Environment &amp; Sandbox controls</span></div>
                    <div class="shortcut-row"><code class="slash-key">/onboard</code><span>Open Guided Project Onboarding wizard</span></div>
                    <div class="shortcut-row"><code class="slash-key">/settings</code><span>Open Settings window</span></div>
                  </div>
                </section>
              </div>
            {/if}
          </div>

          {#if error}
            <div class="floating-notice floating-error" role="alert">
              <span class="floating-notice-text">{error}</span>
              <button
                type="button"
                class="floating-notice-dismiss"
                aria-label="Dismiss error"
                onclick={() => (error = null)}
              >
                ×
              </button>
            </div>
          {:else if signInNotice && activeTab === 'models'}
            <div class="floating-notice" role="status" aria-live="polite">
              <span class="floating-notice-text">{signInNotice}</span>
              <button
                type="button"
                class="floating-notice-dismiss"
                aria-label="Dismiss sign-in instructions"
                onclick={() => (signInNotice = null)}
              >
                ×
              </button>
            </div>
          {/if}
        </div>
      </div>
    </div>
  </div>
{/if}

<style>
  .settings-pane-wrap {
    flex: 1;
    min-height: 0;
    width: 100%;
    height: 100%;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .backdrop {
    position: fixed;
    inset: 0;
    background: var(--backdrop);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 900;
    padding: 24px;
    overscroll-behavior: contain;
    animation: settings-fade-in var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .modal {
    width: min(940px, calc(100vw - 48px));
    height: min(680px, calc(100vh - 56px));
    max-width: 100%;
    max-height: 92vh;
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
    container-type: inline-size;
    container-name: settings-modal;
    animation: settings-pop-in 170ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .modal.embedded {
    width: 100%;
    max-width: none;
    height: 100%;
    max-height: none;
    border: none;
    border-radius: 0;
    box-shadow: none;
    background: var(--bg);
    animation: none;
  }

  .settings-shell {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    overflow: hidden;
  }

  /* Left Navigation Rail */
  .settings-sidebar {
    width: 208px;
    flex-shrink: 0;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    display: flex;
    flex-direction: column;
    padding: 16px 12px;
    gap: 14px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .sidebar-brand {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 2px 8px;
  }

  .modal-title {
    font-size: 14px;
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--fg);
  }

  .kbd-hint {
    font-family: var(--font-mono);
    font-size: 10.5px;
    line-height: 1;
    padding: 3px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .tab-nav {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .brand-lockup {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .tab-nav button {
    display: flex;
    align-items: center;
    gap: 9px;
    width: 100%;
    padding: 7px 10px;
    border: 1px solid transparent;
    border-radius: var(--radius-md, 8px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 13px;
    font-weight: 500;
    text-align: left;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .tab-nav button:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .tab-nav button.selected {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg);
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .tab-nav button.selected .nav-icon {
    color: var(--accent);
  }

  .nav-icon {
    flex-shrink: 0;
    color: var(--fg-dim);
    transition: color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  /* Right Main Pane */
  .settings-main {
    position: relative;
    flex: 1 1 auto;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .modal-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 14px;
    padding: 13px 20px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-surface, var(--bg-elevated));
    flex-shrink: 0;
    flex-wrap: wrap;
  }

  .modal.embedded .modal-head {
    background: var(--bg);
  }

  .head-meta {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .pane-heading {
    margin: 0;
    font-size: 14.5px;
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--fg);
    text-wrap: balance;
  }

  .pane-subtitle {
    font-size: 12px;
    color: var(--fg-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .head-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex-shrink: 0;
  }

  .settings-cmd-wrap {
    position: relative;
    width: 288px;
    max-width: 100%;
  }

  .settings-cmd-bar {
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 5px 10px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .settings-cmd-bar:hover {
    border-color: var(--border);
  }

  .settings-cmd-bar:focus-within {
    border-color: var(--accent);
    background: var(--bg);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .cmd-search-icon {
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .cmd-input {
    flex: 1;
    min-width: 0;
    border: none;
    background: transparent;
    padding: 1px 0;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 12.5px;
    color: var(--fg);
    outline: 2px solid transparent;
  }

  .cmd-input:focus,
  .cmd-input:focus-visible {
    background: transparent;
    border: none;
    outline: 2px solid transparent;
    box-shadow: none;
  }

  .cmd-menu {
    position: absolute;
    top: calc(100% + 6px);
    right: 0;
    min-width: 340px;
    max-width: min(440px, calc(100vw - 48px));
    z-index: 40;
    display: flex;
    flex-direction: column;
    gap: 2px;
    border: 1px solid var(--border);
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-surface, var(--bg-elevated));
    padding: 6px;
    max-height: 240px;
    overflow-y: auto;
    overscroll-behavior: contain;
    box-shadow: var(--shadow-lg, 0 20px 56px rgba(0, 0, 0, 0.48));
  }

  .cmd-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    width: 100%;
    padding: 7px 10px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg);
    text-align: left;
    font-size: 12px;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .cmd-item.active,
  .cmd-item:hover {
    background: var(--bg-hover);
  }

  .cmd-label {
    font-family: var(--font-mono);
    color: var(--accent);
    font-weight: 500;
    flex-shrink: 0;
  }

  .cmd-detail {
    color: var(--fg-muted);
    font-size: 11.5px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .floating-notice {
    position: absolute;
    bottom: 18px;
    left: 50%;
    transform: translateX(-50%);
    z-index: 35;
    max-width: min(560px, calc(100% - 40px));
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 9px 14px;
    border-radius: var(--radius-lg, 12px);
    background: color-mix(in srgb, var(--accent) 12%, var(--bg-surface, var(--bg-elevated)));
    border: 1px solid color-mix(in srgb, var(--accent) 36%, transparent);
    color: var(--fg);
    font-size: 12px;
    line-height: 1.45;
    box-shadow: var(--shadow-lg, 0 20px 56px rgba(0, 0, 0, 0.48));
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    user-select: text;
    animation: settings-fade-in var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .floating-notice.floating-error {
    background: color-mix(in srgb, var(--err) 14%, var(--bg-surface, var(--bg-elevated)));
    border-color: color-mix(in srgb, var(--err) 45%, transparent);
    color: var(--err);
  }

  .floating-notice-text {
    word-break: break-word;
  }

  .floating-notice-dismiss {
    border: none;
    background: transparent;
    color: var(--fg-muted);
    padding: 0 4px;
    font-size: 14px;
    line-height: 1;
    border-radius: var(--radius-xs, 4px);
    flex-shrink: 0;
  }

  .floating-notice-dismiss:hover {
    color: var(--fg);
    background: var(--bg-hover);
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
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-close-btn:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  /* Scrollable Body */
  .modal-body {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 20px 24px 28px;
  }

  .modal-body.modal-body-flush {
    padding: 0;
    overflow: hidden;
    display: flex;
    flex-direction: column;
  }

  .body-inner {
    display: flex;
    flex-direction: column;
    gap: 22px;
    max-width: 780px;
    width: 100%;
    margin: 0 auto;
  }

  /* Sections & Grouped Cards */
  .section {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .section-head-row {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .section-header {
    display: flex;
    flex-direction: column;
    gap: 3px;
    min-width: 0;
  }

  .section-title {
    margin: 0;
    font-size: 13px;
    font-weight: 600;
    letter-spacing: -0.01em;
    color: var(--fg);
    text-wrap: balance;
  }

  .sub-section-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg-muted);
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .hint {
    margin: 0;
    font-size: 12px;
    color: var(--fg-muted);
    line-height: 1.5;
  }

  .hint code,
  .pref-desc code {
    font-family: var(--font-mono);
    font-size: 0.9em;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
  }

  .settings-card {
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    overflow: hidden;
  }

  .card-rows {
    display: flex;
    flex-direction: column;
  }

  .pref-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    flex-wrap: wrap;
    padding: 12px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .pref-row:last-child {
    border-bottom: none;
  }

  .pref-row-stack {
    flex-direction: column;
    align-items: stretch;
    gap: 8px;
  }

  .pref-meta {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
    flex: 1 1 200px;
  }

  .pref-label {
    font-size: 13px;
    font-weight: 500;
    color: var(--fg);
  }

  .pref-desc {
    margin: 0;
    font-size: 12px;
    color: var(--fg-muted);
    line-height: 1.45;
  }

  .card-summary {
    margin: 0;
    padding: 0 16px 10px;
    font-size: 12px;
    color: var(--fg-muted);
    line-height: 1.5;
  }

  /* Unified Buttons */
  .btn-primary,
  .btn-secondary,
  .btn-ghost,
  .btn-danger {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 6px 12px;
    font-size: 12.5px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    white-space: nowrap;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-sm {
    padding: 4px 10px;
    font-size: 12px;
  }

  .btn-icon-sm {
    width: 26px;
    height: 26px;
    padding: 0;
    font-size: 14px;
  }

  .btn-primary {
    background: var(--accent);
    color: var(--accent-fg, #ffffff);
    border: 1px solid transparent;
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .btn-primary:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 88%, var(--accent-fg, #ffffff));
  }

  .btn-secondary {
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg);
    border: 1px solid var(--border);
  }

  .btn-secondary:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .btn-secondary.is-selected-pill {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    opacity: 1;
  }

  .btn-secondary.pill-accent-btn,
  .btn-secondary.is-flashed {
    border-color: color-mix(in srgb, var(--ok) 35%, transparent);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .btn-ghost {
    background: transparent;
    color: var(--fg-muted);
    border: 1px solid transparent;
  }

  .btn-ghost:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .btn-danger {
    background: transparent;
    color: var(--err);
    border: 1px solid color-mix(in srgb, var(--err) 28%, transparent);
  }

  .btn-danger:hover:not(:disabled) {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 55%, transparent);
  }

  /* Segmented Control & Pill Toggles */
  .seg-track,
  .subtab-bar {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding: 3px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-wrap: wrap;
  }

  .subtab-bar {
    align-self: flex-start;
  }

  .seg-item,
  .subtab-btn {
    padding: 5px 10px;
    font-size: 12px;
    font-weight: 500;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .seg-item:hover,
  .subtab-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .seg-item.selected,
  .subtab-btn.selected {
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg);
    border-color: var(--border);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .pill-toggle {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    padding: 5px 11px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .pill-toggle:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .pill-toggle.selected {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 42%, transparent);
    color: var(--accent);
  }

  .toggle-dot {
    width: 7px;
    height: 7px;
    border-radius: var(--radius-pill, 999px);
    background: var(--fg-dim);
    flex-shrink: 0;
  }

  .pill-toggle.selected .toggle-dot {
    background: var(--accent);
  }

  .step-btn {
    min-width: 28px;
    height: 28px;
    padding: 0 7px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg);
    font-size: 12px;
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
    width: 112px;
    padding: 0;
    border: 0;
    background: transparent;
    accent-color: var(--accent);
    cursor: pointer;
  }

  .mono-readout {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 12px;
    color: var(--fg);
    padding: 4px 8px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    min-width: 48px;
    text-align: center;
  }

  .mono-num {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .mono-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    font-weight: 400;
  }

  .mono-code {
    font-family: var(--font-mono);
  }

  .btn-group,
  .control-row,
  .builtin-row-controls {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  /* Theme Swatch Cards */
  .theme-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 10px;
    width: 100%;
  }

  .theme-card {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
    text-align: left;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .theme-card:hover {
    background: var(--bg-hover);
    border-color: var(--border-strong);
    transform: translateY(-1px);
  }

  .theme-card.selected {
    border-color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 26%, transparent);
  }

  .theme-preview {
    width: 38px;
    height: 26px;
    border-radius: var(--radius-xs, 4px);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--fg) 16%, transparent);
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    padding: 5px;
    flex-shrink: 0;
  }

  .preview-bar {
    height: 3px;
    width: 72%;
    border-radius: 2px;
    opacity: 0.9;
  }

  .preview-accent {
    height: 5px;
    width: 10px;
    border-radius: 2px;
    align-self: flex-end;
  }

  .theme-card-info {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
    flex: 1 1 auto;
  }

  .theme-card-name {
    font-size: 12.5px;
    font-weight: 500;
    color: var(--fg);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .theme-card-scheme {
    font-size: 10.5px;
    color: var(--fg-dim);
    text-transform: capitalize;
  }

  .theme-check {
    font-size: 12px;
    font-weight: 600;
    color: var(--accent);
    flex-shrink: 0;
  }

  /* Inputs */
  .dir-input-row {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .dir-input,
  .text-field,
  .browser-bin-input,
  .port-input {
    padding: 6px 10px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
    font-size: 12.5px;
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .dir-input {
    flex: 1 1 auto;
    min-width: 0;
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .text-field {
    flex: 1 1 auto;
    min-width: 0;
  }

  .browser-bin-input {
    width: 230px;
    max-width: 100%;
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .port-field {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    color: var(--fg-muted);
  }

  .port-input {
    width: 82px;
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 12px;
  }

  /* Focus Visible Rings */
  .tab-nav button:focus-visible,
  .icon-close-btn:focus-visible,
  .floating-notice-dismiss:focus-visible,
  .btn-primary:focus-visible,
  .btn-secondary:focus-visible,
  .btn-ghost:focus-visible,
  .btn-danger:focus-visible,
  .seg-item:focus-visible,
  .subtab-btn:focus-visible,
  .pill-toggle:focus-visible,
  .step-btn:focus-visible,
  .theme-card:focus-visible,
  .acc-select:focus-visible,
  .chip-remove:focus-visible,
  .range-slider:focus-visible,
  .dir-input:focus-visible,
  .text-field:focus-visible,
  .browser-bin-input:focus-visible,
  .port-input:focus-visible,
  .mcp-field input:focus-visible,
  .mcp-field textarea:focus-visible {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  /* Status Pills & Chips */
  .status-pill {
    display: inline-flex;
    align-items: center;
    padding: 2px 9px;
    border-radius: var(--radius-pill, 999px);
    font-size: 11px;
    font-weight: 500;
    line-height: 1.35;
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    border: 1px solid transparent;
    flex-shrink: 0;
  }

  .status-pill.pill-ok {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 25%, transparent);
  }

  .status-pill.pill-warn {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
    border-color: color-mix(in srgb, var(--warn) 25%, transparent);
  }

  .status-pill.pill-err {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
    border-color: color-mix(in srgb, var(--err) 25%, transparent);
  }

  .status-pill.pill-accent {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 25%, transparent);
  }

  .meta-chip {
    display: inline-flex;
    align-items: center;
    padding: 2px 7px;
    border-radius: var(--radius-xs, 4px);
    font-size: 11px;
    font-weight: 500;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  /* Banners & Empty States */
  .banner {
    padding: 9px 12px;
    border-radius: var(--radius-md, 8px);
    font-size: 12px;
    line-height: 1.45;
    word-break: break-word;
  }

  .err-banner {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--err) 28%, transparent);
  }

  .warn-banner {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--warn) 28%, transparent);
  }

  .empty-state {
    padding: 18px 16px;
    border-radius: var(--radius-lg, 12px);
    border: 1px dashed var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    font-size: 12.5px;
    text-align: center;
    line-height: 1.5;
  }

  .code-well-row {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 7px 12px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    min-width: 0;
  }

  .code-well-label {
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .code-well-path {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg-muted);
    flex: 1 1 auto;
    min-width: 0;
  }

  /* Per-ACP Cards */
  .acp-card-list {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .acp-card {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    overflow: hidden;
  }

  .acp-card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 11px 16px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .acp-card-title {
    display: flex;
    align-items: center;
    gap: 8px;
    font-weight: 600;
    font-size: 13px;
    color: var(--fg);
  }

  .acp-badge,
  .h-badge {
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 500;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-radius: var(--radius-xs, 4px);
    padding: 2px 7px;
    flex-shrink: 0;
  }

  /* Harnesses, Accounts & Models */
  .health-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .health-row {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .health-top {
    display: flex;
    align-items: center;
    gap: 9px;
    flex-wrap: wrap;
  }

  .h-name {
    font-weight: 600;
    font-size: 13.5px;
    color: var(--fg);
    margin-right: auto;
  }

  .perm-box {
    padding: 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .perm-cmd {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg);
    padding: 8px 10px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    word-break: break-all;
  }

  .accounts-block {
    padding-top: 12px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .accounts-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .account-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .account-row {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .account-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .acc-select {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    background: transparent;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    padding: 4px 8px;
    font-size: 12.5px;
    font-weight: 500;
    color: var(--fg-muted);
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .acc-select:hover {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .acc-select.selected {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg);
  }

  .acc-dot {
    width: 7px;
    height: 7px;
    border-radius: var(--radius-pill, 999px);
    border: 1.5px solid var(--fg-dim);
    flex-shrink: 0;
  }

  .acc-dot.active {
    border-color: var(--accent);
    background: var(--accent);
  }

  .inline-form {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  .models-block {
    padding-top: 8px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .drift-badge {
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
    color: var(--warn);
  }

  .model-list {
    list-style: none;
    margin: 0;
    padding: 0;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg);
    overflow: hidden;
  }

  .model-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 7px 10px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
    font-size: 12.5px;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .model-row:last-child {
    border-bottom: none;
  }

  .model-row.is-current {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .model-row.is-disabled {
    opacity: 0.5;
  }

  .model-toggle {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1 1 auto;
    cursor: pointer;
  }

  .model-toggle input[type='checkbox'] {
    margin: 0;
    accent-color: var(--accent);
    cursor: pointer;
    flex-shrink: 0;
  }

  .model-row-name {
    font-weight: 500;
    color: var(--fg);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .model-row-id {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .model-row-meta {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .model-efforts {
    font-size: 11px;
    color: var(--fg-muted);
  }

  .model-source {
    font-family: var(--font-mono);
    font-size: 10px;
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
  }

  .model-source.source-acp {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .model-source.source-custom {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .chip-remove {
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-dim);
    padding: 0 5px;
    font-size: 13px;
    line-height: 1.2;
    cursor: pointer;
    transition:
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .chip-remove:hover {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  /* Voice Mode */
  .voice-progress-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px 14px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .voice-progress-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-size: 12.5px;
    font-weight: 500;
    color: var(--fg);
  }

  .voice-progress-track {
    height: 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg);
    overflow: hidden;
  }

  .voice-progress-fill {
    height: 100%;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent);
    transition: width var(--dur-fast, 120ms) linear;
  }

  .voice-model-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .voice-model-card {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .voice-model-card.active {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    background: color-mix(in srgb, var(--accent) 5%, var(--bg-elevated));
  }

  .voice-model-main {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
    flex: 1 1 240px;
  }

  /* MCP Cards & Forms */
  .builtin-mcp-list,
  .mcp-list {
    display: flex;
    flex-direction: column;
    gap: 12px;
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .builtin-mcp-card {
    display: flex;
    flex-direction: column;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    overflow: hidden;
  }

  .builtin-mcp-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
    padding: 12px 16px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .mcp-card-head {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  .mcp-name {
    font-weight: 600;
    font-size: 13px;
    color: var(--fg);
  }

  .ext-config-box {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin: 0 14px 14px;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-code);
  }

  .ext-config-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    font-size: 12px;
  }

  .ext-label {
    min-width: 88px;
    color: var(--fg-dim);
    font-size: 11.5px;
    font-weight: 500;
  }

  .ext-val {
    flex: 1 1 160px;
    min-width: 0;
    font-family: var(--font-mono);
    font-size: 11.5px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--fg);
  }

  .mcp-form {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding: 16px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .mcp-form-row {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 12px;
  }

  .mcp-field {
    display: flex;
    flex-direction: column;
    gap: 5px;
    font-size: 12px;
    font-weight: 500;
    color: var(--fg-muted);
    min-width: 0;
  }

  .mcp-field input,
  .mcp-field textarea {
    padding: 7px 10px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 12px;
    resize: vertical;
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mcp-form-actions {
    display: flex;
    gap: 8px;
    justify-content: flex-end;
    padding-top: 4px;
  }

  .mcp-card {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
  }

  .mcp-card.disabled {
    opacity: 0.62;
  }

  .mcp-card-main {
    min-width: 0;
    flex: 1 1 220px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .mcp-endpoint {
    font-size: 11.5px;
    color: var(--fg-muted);
    padding: 4px 8px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .mcp-endpoint code {
    font-family: var(--font-mono);
  }

  .mcp-card-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  /* Shortcuts Table */
  .shortcut-card {
    display: flex;
    flex-direction: column;
  }

  .shortcut-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    padding: 9px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    font-size: 12.5px;
    color: var(--fg-muted);
  }

  .shortcut-row:last-child {
    border-bottom: none;
  }

  .shortcut-row span {
    text-align: right;
  }

  .kbd-key,
  .slash-key {
    font-family: var(--font-mono);
    font-size: 11.5px;
    font-weight: 500;
    padding: 3px 8px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .kbd-key {
    color: var(--fg);
  }

  .slash-key {
    color: var(--accent);
  }

  .muted {
    font-size: 12px;
    color: var(--fg-muted);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* Responsive Collapse for Narrow Embedded Split Panes */
  @container settings-modal (max-width: 660px) {
    .settings-shell {
      flex-direction: column;
    }

    .settings-sidebar {
      width: 100%;
      flex-direction: row;
      align-items: center;
      border-right: none;
      border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
      padding: 8px 12px;
      gap: 10px;
      overflow-x: auto;
      overflow-y: hidden;
    }

    .sidebar-brand {
      display: none;
    }

    .tab-nav {
      flex-direction: row;
      gap: 4px;
    }

    .tab-nav button {
      width: auto;
      white-space: nowrap;
      padding: 5px 9px;
      font-size: 12px;
    }

    .modal-head {
      padding: 10px 14px;
    }

    .settings-cmd-wrap {
      width: 200px;
    }

    .modal-body {
      padding: 16px;
    }

    .mcp-form-row {
      grid-template-columns: 1fr;
    }

    .theme-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }

    .shortcut-row {
      flex-direction: column;
      align-items: flex-start;
      gap: 4px;
    }

    .shortcut-row span {
      text-align: left;
    }
  }

  @keyframes settings-fade-in {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }

  @keyframes settings-pop-in {
    from {
      opacity: 0;
      transform: translateY(-6px) scale(0.985);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .backdrop,
    .modal,
    .floating-notice {
      animation: none;
    }

    .tab-nav button,
    .nav-icon,
    .settings-cmd-bar,
    .cmd-item,
    .icon-close-btn,
    .btn-primary,
    .btn-secondary,
    .btn-ghost,
    .btn-danger,
    .seg-item,
    .subtab-btn,
    .pill-toggle,
    .step-btn,
    .theme-card,
    .dir-input,
    .text-field,
    .browser-bin-input,
    .port-input,
    .acc-select,
    .model-row,
    .chip-remove,
    .voice-progress-fill,
    .voice-model-card,
    .mcp-field input,
    .mcp-field textarea {
      transition: none;
    }
  }
</style>
