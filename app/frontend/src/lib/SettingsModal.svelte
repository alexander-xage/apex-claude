<script lang="ts">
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
  let cmdFeedback = $state<string | null>(null);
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
      cmdFeedback = 'Updated local Voice Mode settings';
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
      cmdFeedback = 'Installed open-source whisper.cpp engine';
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
      cmdFeedback = `Downloaded Whisper model ${modelId}`;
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
      cmdFeedback = updated.serverRunning
        ? `Local whisper-server warm (${updated.activeModelId})`
        : 'Voice engine verified';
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
      cmdFeedback =
        field === 'defaultProjectsDir'
          ? `Default Projects Directory → ${picked}`
          : `Default Offload Root → ${picked}`;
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

  function flashBrowserCopy(key: string, label: string): void {
    browserCopiedKey = key;
    cmdFeedback = label;
    if (browserCopyTimer) clearTimeout(browserCopyTimer);
    browserCopyTimer = setTimeout(() => {
      if (browserCopiedKey === key) browserCopiedKey = null;
      browserCopyTimer = null;
    }, 1500);
  }

  async function copyBrowserValue(key: string, value: string, label: string): Promise<void> {
    if (!value) return;
    const ok = await copyTextToClipboard(value);
    if (ok) {
      flashBrowserCopy(key, label);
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
      cmdFeedback = 'Updated apexcode-browser configuration';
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
      cmdFeedback = 'Rotated external Browser MCP bearer token';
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
    await copyBrowserValue('token', st.externalToken, 'Copied external Browser MCP bearer token');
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
    await copyBrowserValue(
      'snippet',
      buildBrowserExternalSnippet(st),
      'Copied apexcode-browser MCP JSON snippet',
    );
  }

  async function refreshHarnesses(): Promise<void> {
    loading = true;
    error = null;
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

  function flashVaultCopy(key: string, label: string): void {
    vaultCopiedKey = key;
    cmdFeedback = label;
    if (vaultCopyTimer) clearTimeout(vaultCopyTimer);
    vaultCopyTimer = setTimeout(() => {
      if (vaultCopiedKey === key) vaultCopiedKey = null;
      vaultCopyTimer = null;
    }, 1500);
  }

  async function copyVaultValue(key: string, value: string, label: string): Promise<void> {
    if (!value) return;
    const ok = await copyTextToClipboard(value);
    if (ok) {
      flashVaultCopy(key, label);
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
      cmdFeedback = 'Rotated external MCP bearer token';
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
    await copyVaultValue('token', st.externalToken, 'Copied external MCP bearer token');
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
    await copyVaultValue(
      'snippet',
      buildExternalMCPConfigSnippet(st),
      'Copied Streamable HTTP MCP JSON snippet',
    );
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
      cmdFeedback = `Saved MCP server ${payload.name}`;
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
    cmdFeedback = null;
    error = null;

    switch (cmd) {
      case '/tab': {
        const match = SETTINGS_TABS.find((t) => t === arg || t.startsWith(arg));
        if (match) {
          activeTab = match;
          cmdFeedback = `Switched to ${match}`;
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
          cmdFeedback = `Theme → ${UI_THEME_LABELS[match]}`;
          cmdText = '';
        } else {
          error = `Unknown theme "${arg}". Try: ${UI_THEMES.join(', ')}`;
        }
        return;
      }
      case '/scale': {
        if (arg === 'reset' || arg === '100' || arg === '100%') {
          setUIScale(DEFAULT_UI_SCALE);
          cmdFeedback = 'UI Scale → 100%';
          cmdText = '';
          return;
        }
        const num = Number(arg.replace('%', ''));
        if (Number.isFinite(num) && num > 0) {
          const factor = num > 10 ? num / 100 : num;
          setUIScale(factor);
          cmdFeedback = `UI Scale → ${formatUIScalePercent(clampUIScale(factor))}`;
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
          cmdFeedback = `Font Size → ${clampFontSize(sz)}px`;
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
          cmdFeedback = `Default harness → ${match.name}`;
          cmdText = '';
        } else {
          error = `Unknown harness "${arg}". Try: ${agents.map((a) => a.id).join(', ')}`;
        }
        return;
      }
      case '/discover':
        activeTab = 'models';
        cmdText = '';
        cmdFeedback = 'Discovering models…';
        void handleDiscoverModels('');
        return;
      case '/refresh':
        cmdText = '';
        cmdFeedback = 'Refreshing…';
        void refreshHarnesses();
        return;
      case '/install': {
        const h = harnesses.find((x) => x.id === arg || x.name.toLowerCase().includes(arg));
        if (h) {
          activeTab = 'models';
          beginInstall(h);
          cmdFeedback = `Confirm install for ${h.name}`;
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
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class={embedded ? 'settings-pane-wrap' : 'backdrop'} onclick={embedded ? undefined : handleBackdropClick}>
    <div
      class={embedded ? 'modal embedded' : 'modal'}
      bind:this={modalEl}
      role={embedded ? 'region' : 'dialog'}
      aria-modal={embedded ? undefined : 'true'}
      aria-label="ApexCode Settings"
    >
      <header class="modal-head">
        <div class="head-left">
          <span class="modal-title">SETTINGS</span>
          <div class="tab-nav" role="tablist" aria-label="Settings sections">
            <button
              type="button"
              role="tab"
              data-tab="general"
              aria-selected={activeTab === 'general'}
              class:selected={activeTab === 'general'}
              onclick={() => (activeTab = 'general')}
            >
              General
            </button>
            <button
              type="button"
              role="tab"
              data-tab="tui"
              aria-selected={activeTab === 'tui'}
              class:selected={activeTab === 'tui'}
              onclick={() => (activeTab = 'tui')}
            >
              TUI
            </button>
            <button
              type="button"
              role="tab"
              data-tab="sidebars"
              aria-selected={activeTab === 'sidebars'}
              class:selected={activeTab === 'sidebars'}
              onclick={() => (activeTab = 'sidebars')}
            >
              Sidebars
            </button>
            <button
              type="button"
              role="tab"
              data-tab="models"
              aria-selected={activeTab === 'models'}
              class:selected={activeTab === 'models'}
              onclick={() => (activeTab = 'models')}
            >
              Models
            </button>
            <button
              type="button"
              role="tab"
              data-tab="voice"
              aria-selected={activeTab === 'voice'}
              class:selected={activeTab === 'voice'}
              onclick={() => (activeTab = 'voice')}
            >
              Voice
            </button>
            <button
              type="button"
              role="tab"
              data-tab="vault"
              aria-selected={activeTab === 'vault'}
              class:selected={activeTab === 'vault'}
              onclick={() => (activeTab = 'vault')}
            >
              Vault
            </button>
            <button
              type="button"
              role="tab"
              data-tab="mcp"
              aria-selected={activeTab === 'mcp'}
              class:selected={activeTab === 'mcp'}
              onclick={() => (activeTab = 'mcp')}
            >
              MCP
            </button>
            <button
              type="button"
              role="tab"
              data-tab="shortcuts"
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

      <div class="settings-cmd-wrap">
        <form class="settings-cmd-bar" onsubmit={runSettingsCommand}>
          <span class="cmd-glyph" aria-hidden="true">/</span>
          <input
            bind:this={cmdInputEl}
            type="text"
            class="cmd-input"
            bind:value={cmdText}
            placeholder="Command… (/tab voice, /tab models, /tab vault, /theme, /scale 110, /font 14, /harness claude)"
            aria-label="Settings command"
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
              cmdFeedback = null;
            }}
            onkeydown={handleCmdKeydown}
          />
          {#if cmdFeedback}
            <span class="cmd-feedback">✓ {cmdFeedback}</span>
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

      <div class="modal-body" class:modal-body-flush={activeTab === 'vault'}>
        {#if activeTab === 'general'}
          <section class="section">
            <div class="section-title">DISPLAY & SCALE</div>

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
            <div class="section-title">DEFAULTS</div>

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

          <section class="section">
            <div class="section-title">PROJECT &amp; OFFLOAD DIRECTORIES</div>
            <p class="hint">
              Default paths used when cloning/creating projects or offloading <code>.apex/</code> state outside repositories.
            </p>

            {#if dirPickError}
              <div class="probe-err" role="alert">[dir] {dirPickError}</div>
            {/if}

            <div class="dir-pref-card">
              <div class="dir-pref-row">
                <label class="pref-label" for="pref-default-projects-dir">
                  Default Projects Directory
                </label>
                <div class="dir-input-row">
                  <input
                    id="pref-default-projects-dir"
                    type="text"
                    class="dir-input"
                    bind:value={defaultProjectsDirDraft}
                    placeholder="~/Documents/GitHub (or custom projects root)"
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
                      class="small-reset-btn"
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

              <div class="dir-pref-row">
                <label class="pref-label" for="pref-default-offload-root">
                  Default Offload Root
                </label>
                <div class="dir-input-row">
                  <input
                    id="pref-default-offload-root"
                    type="text"
                    class="dir-input"
                    bind:value={defaultOffloadRootDraft}
                    placeholder="/Volumes/SSD/apex-state (optional external root)"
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
                      class="small-reset-btn"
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
        {:else if activeTab === 'tui'}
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
              <div class="section-title">BASIC TUI SETTINGS</div>

              <div class="pref-row pref-row-stack">
                <span class="pref-label">Theme</span>
                <div class="theme-grid">
                  {#each UI_THEMES as t (t)}
                    {@const meta = UI_THEME_META[t]}
                    <button
                      type="button"
                      class="theme-chip"
                      class:selected={prefs.theme === t}
                      onclick={() => setTheme(t)}
                    >
                      <span class="theme-swatches" aria-hidden="true">
                        <span class="theme-dot" style="background: {meta.swatches[0]}"></span>
                        <span class="theme-dot" style="background: {meta.swatches[1]}"></span>
                        <span class="theme-dot" style="background: {meta.swatches[2]}"></span>
                      </span>
                      <span>{UI_THEME_LABELS[t]}</span>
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
                <span class="pref-label">[SYS] Logs</span>
                <button
                  type="button"
                  class:selected={Boolean(prefs.showSystemLogs)}
                  onclick={() => onUpdatePrefs({ ...prefs, showSystemLogs: !prefs.showSystemLogs })}
                >
                  {prefs.showSystemLogs ? 'All' : 'Errors only'}
                </button>
              </div>
            </section>
          {:else}
            <section class="section">
              <div class="section-title">PER-ACP SETTINGS</div>
              <p class="hint">
                Configure default model, reasoning effort, and TUI display behavior independently for each ACP harness.
              </p>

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
                        <span class="acp-badge">{agent.badge}</span>
                        <span>{agent.name}</span>
                      </div>
                      {#if hasOverrides}
                        <button
                          type="button"
                          class="small-reset-btn"
                          onclick={() => resetAcpPref(agent.id)}
                        >
                          Reset
                        </button>
                      {/if}
                    </div>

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
                      <span class="pref-label">Thought Blocks</span>
                      <button
                        type="button"
                        class:selected={cfg.showThoughts !== false}
                        onclick={() =>
                          updateAcpPref(agent.id, {
                            showThoughts: cfg.showThoughts === false ? true : false,
                          })}
                      >
                        {cfg.showThoughts === false ? 'Hidden' : 'Shown'}
                      </button>
                    </div>

                    <div class="pref-row">
                      <span class="pref-label">Auto-Expand Tool Calls</span>
                      <button
                        type="button"
                        class:selected={Boolean(cfg.autoExpandTools)}
                        onclick={() =>
                          updateAcpPref(agent.id, {
                            autoExpandTools: !cfg.autoExpandTools,
                          })}
                      >
                        {cfg.autoExpandTools ? 'On' : 'Off'}
                      </button>
                    </div>

                    {#if agent.id === 'claude'}
                      <div class="pref-row">
                        <span class="pref-label">Ultracode (Default)</span>
                        <button
                          type="button"
                          class:selected={Boolean(cfg.ultracode)}
                          onclick={() =>
                            updateAcpPref(agent.id, {
                              ultracode: !cfg.ultracode,
                            })}
                        >
                          {cfg.ultracode ? 'On' : 'Off'}
                        </button>
                      </div>
                    {/if}
                  </div>
                {/each}
              </div>
            </section>
          {/if}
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
        {:else if activeTab === 'models'}
          <section class="section">
            <div class="section-head-row">
              <span class="section-title">MODELS & PROVIDERS</span>
              <div class="btn-group">
                <button
                  type="button"
                  disabled={probingHarnessId !== null}
                  onclick={() => void handleDiscoverModels('')}
                >
                  {probingHarnessId === '__all__' ? 'Discovering…' : 'Discover All Models'}
                </button>
                <button type="button" disabled={loading} onclick={() => void refreshHarnesses()}>
                  {loading ? 'Checking…' : '↻ Refresh'}
                </button>
              </div>
            </div>
            {#if modelRepo?.path}
              <p class="hint">
                Model Repository: <code>{modelRepo.path}</code> (auto-discovered on startup and every 15m; effort variants are folded automatically; no curated/seeded models).
              </p>
            {/if}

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
                            placeholder="Optional: custom local path (leave blank for automatic install)"
                            aria-label="Optional custom binary path"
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

                                {#if h.installed}
                                  {@const cat = catalogForAccount(h.id, acc.id)}
                                  {@const probeKey = `${h.id}:${acc.id}`}
                                  {@const accModels = cat?.models ?? []}
                                  <div class="models-block account-models-block">
                                    <div class="accounts-head">
                                      <span class="section-title">
                                        Models · {acc.label} ({accModels.length})
                                        {#if cat?.driftDetected}
                                          <span class="drift-badge" title={cat.driftSummary || 'ACP model catalog changed'}>
                                            drift: {cat.driftSummary || 'updated'}
                                          </span>
                                        {/if}
                                      </span>
                                      <div class="btn-group">
                                        <button
                                          type="button"
                                          disabled={probingHarnessId !== null}
                                          onclick={() => void handleDiscoverModels(h.id, acc.id)}
                                        >
                                          {probingHarnessId === probeKey ? 'Probing…' : 'Discover'}
                                        </button>
                                        <button
                                          type="button"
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
                                      <div class="muted probe-err">[probe] {cat.probeError}</div>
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
                                          bind:value={newModelId}
                                          placeholder="Model ID (e.g. claude-opus-5-5)"
                                          required
                                        />
                                        <input
                                          type="text"
                                          bind:value={newModelName}
                                          placeholder="Display label (optional)"
                                        />
                                        <button type="submit" class="selected">Add</button>
                                        <button type="button" onclick={() => (addingModelFor = null)}>Cancel</button>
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
                                                <span class="model-row-id">{rm.id}</span>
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
        {:else if activeTab === 'voice'}
          <section class="section">
            <div class="section-head">
              <div class="section-title">LOCAL OPEN-SOURCE VOICE MODE</div>
              <span
                class="mcp-status-pill"
                class:status-on={voiceStatus.engineInstalled && voiceStatus.activeModelReady}
                class:status-err={Boolean(voiceStatus.lastError)}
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
            <p class="section-hint">
              100% local open-source transcription powered by MIT-licensed <code>whisper.cpp</code> and OpenAI Whisper GGML weights. Zero cloud APIs, zero Web Speech API, and zero OS ASR services are used. Hold <strong>Spacebar</strong> (when composer is empty or unfocused), hold the <strong>Mic</strong> button, or press <strong>Ctrl+Shift+Space</strong> mid-sentence.
            </p>

            {#if voiceError || voiceStatus.lastError}
              <div class="err" role="alert">[voice] {voiceError || voiceStatus.lastError}</div>
            {/if}

            {#if voiceStatus.downloading}
              <div class="voice-progress-card" role="status" aria-live="polite">
                <div class="voice-progress-head">
                  <span>Downloading {voiceStatus.downloadTarget || 'asset'}…</span>
                  <span>{voiceStatus.downloadProgress}%</span>
                </div>
                <div class="voice-progress-track">
                  <div
                    class="voice-progress-fill"
                    style="width: {voiceStatus.downloadProgress}%"
                  ></div>
                </div>
              </div>
            {/if}

            <div class="pref-row">
              <div class="builtin-row-label">
                <span class="pref-label">Push-to-Talk Voice Mode</span>
                <span class="builtin-row-sub">Hold Spacebar (~{voiceStatus.config.holdDelayMs}ms) to dictate into the active prompt</span>
              </div>
              <button
                type="button"
                class:selected={voiceStatus.config.enabled}
                disabled={voiceBusy}
                onclick={() => void applyVoiceConfig({ enabled: !voiceStatus.config.enabled })}
              >
                {voiceStatus.config.enabled ? 'Enabled' : 'Disabled'}
              </button>
            </div>

            <div class="pref-row">
              <div class="builtin-row-label">
                <span class="pref-label">Live Streaming Preview</span>
                <span class="builtin-row-sub">Show rolling local transcript while holding Spacebar; refine on release</span>
              </div>
              <button
                type="button"
                class:selected={voiceStatus.config.livePreview}
                disabled={voiceBusy}
                onclick={() =>
                  void applyVoiceConfig({ livePreview: !voiceStatus.config.livePreview })}
              >
                {voiceStatus.config.livePreview ? 'On' : 'Off'}
              </button>
            </div>

            <div class="pref-row">
              <div class="builtin-row-label">
                <span class="pref-label">After Transcription</span>
                <span class="builtin-row-sub">Insert into composer for review/editing, or auto-send immediately on release</span>
              </div>
              <button
                type="button"
                class:selected={voiceStatus.config.autoSend}
                disabled={voiceBusy}
                onclick={() => void applyVoiceConfig({ autoSend: !voiceStatus.config.autoSend })}
              >
                {voiceStatus.config.autoSend ? 'Auto-send' : 'Insert into composer'}
              </button>
            </div>

            <div class="pref-row">
              <div class="builtin-row-label">
                <span class="pref-label">Spacebar Hold Delay (ms)</span>
                <span class="builtin-row-sub">Minimum hold duration (100–2000ms) before recording engages</span>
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
                  aria-label="Spacebar hold delay in milliseconds"
                  onkeydown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      void applyVoiceConfig({});
                    }
                  }}
                />
                <button
                  type="button"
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
              <div class="builtin-row-label">
                <span class="pref-label">Transcription Language</span>
                <span class="builtin-row-sub">Use <code>en</code> for English models or <code>auto</code> for multilingual models</span>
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
          </section>

          <section class="section">
            <div class="section-head">
              <div class="section-title">TRANSCRIPTION ENGINE (WHISPER.CPP)</div>
              <div class="builtin-row-controls">
                <button
                  type="button"
                  class="action-btn"
                  disabled={voiceBusy || voiceStatus.downloading}
                  onclick={() => void handleInstallVoiceEngine()}
                >
                  {voiceStatus.engineInstalled ? 'Reinstall whisper.cpp' : 'Install whisper.cpp'}
                </button>
                <button
                  type="button"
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
            <p class="builtin-row-sub">
              {#if voiceStatus.engineInstalled}
                Engine: <code>{voiceStatus.engineKind || 'whisper-server'}</code>
                {#if voiceStatus.engineBinary}
                  · <code>{voiceStatus.engineBinary}</code>
                {/if}
              {:else if voiceStatus.platformHint}
                {voiceStatus.platformHint}
              {:else}
                Click <strong>Install whisper.cpp</strong> to download the managed local binary, or point to a custom local binary / loopback server below.
              {/if}
            </p>

            <div class="pref-row">
              <div class="builtin-row-label">
                <span class="pref-label">Custom Binary Path</span>
                <span class="builtin-row-sub">Optional path to local <code>whisper-server</code> or <code>whisper-cli</code></span>
              </div>
              <div class="builtin-row-controls">
                <input
                  type="text"
                  class="browser-bin-input"
                  bind:value={voiceCustomBinDraft}
                  placeholder="Managed install if empty"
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
              <div class="builtin-row-label">
                <span class="pref-label">Localhost Server URL</span>
                <span class="builtin-row-sub">Optional loopback-only server (e.g. <code>http://127.0.0.1:8178/inference</code>)</span>
              </div>
              <div class="builtin-row-controls">
                <input
                  type="text"
                  class="browser-bin-input"
                  bind:value={voiceCustomUrlDraft}
                  placeholder="Loopback only (127.0.0.1 / localhost)"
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
          </section>

          <section class="section">
            <div class="section-title">OPEN-SOURCE WHISPER GGML MODELS</div>
            <div class="voice-model-list">
              {#each voiceStatus.models as model (model.id)}
                {@const isActive = voiceStatus.activeModelId === model.id}
                <div class="voice-model-card" class:active={isActive}>
                  <div class="voice-model-main">
                    <div class="mcp-card-head">
                      <span class="mcp-name">{model.name}</span>
                      <span class="mcp-badge">{model.sizeLabel}</span>
                      {#if model.multilingual}
                        <span class="mcp-badge">multilingual</span>
                      {/if}
                      {#if model.installed}
                        <span class="mcp-status-pill status-on">Installed</span>
                      {/if}
                      {#if isActive}
                        <span class="mcp-badge">Active</span>
                      {/if}
                    </div>
                    <p class="builtin-row-sub">{model.description}</p>
                  </div>
                  <div class="builtin-row-controls">
                    {#if !model.installed}
                      <button
                        type="button"
                        class="action-btn"
                        disabled={voiceBusy || voiceStatus.downloading}
                        onclick={() => void handleDownloadVoiceModel(model.id)}
                      >
                        Download
                      </button>
                    {/if}
                    <button
                      type="button"
                      class:selected={isActive}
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
          <section class="section">
            <div class="section-head">
              <div class="section-title">BUILT-IN MCP SERVERS</div>
              <button type="button" class="action-btn" onclick={() => (activeTab = 'vault')}>
                Manage Vault
              </button>
            </div>
            <p class="section-hint">
              Toggle ApexCode's built-in loopback MCP servers independently for internal ACP sessions and external MCP clients (<code>agy</code> CLI, Claude Desktop, etc.).
            </p>

            {#if vaultMCPError}
              <div class="err">[err] {vaultMCPError}</div>
            {/if}

            <div class="builtin-mcp-list">
              <!-- apexcode-vault -->
              <div class="builtin-mcp-card">
                <div class="builtin-mcp-head">
                  <div class="mcp-card-head">
                    <span class="mcp-name">apexcode-vault</span>
                    <span class="mcp-badge">Credential Vault</span>
                  </div>
                  <button type="button" onclick={() => (activeTab = 'vault')}>
                    Manage Credentials →
                  </button>
                </div>

                <div class="pref-row">
                  <div class="builtin-row-label">
                    <span class="pref-label">Internal MCP</span>
                    <span class="builtin-row-sub">Inject into ApexCode ACP sessions (per-thread bearer token)</span>
                  </div>
                  <div class="builtin-row-controls">
                    <span
                      class="mcp-status-pill"
                      class:status-on={vaultMCP.internalEnabled}
                    >
                      {vaultMCP.internalEnabled ? 'Running' : 'Off'}
                    </span>
                    <button
                      type="button"
                      class:selected={vaultMCP.internalEnabled}
                      disabled={vaultMCPBusy}
                      onclick={() => void applyVaultMCPConfig({ internalEnabled: !vaultMCP.internalEnabled })}
                    >
                      {vaultMCP.internalEnabled ? 'Enabled' : 'Disabled'}
                    </button>
                  </div>
                </div>

                <div class="pref-row">
                  <div class="builtin-row-label">
                    <span class="pref-label">External MCP</span>
                    <span class="builtin-row-sub">Expose on localhost for external MCP clients (agy CLI / Claude Desktop)</span>
                  </div>
                  <div class="builtin-row-controls">
                    <span
                      class="mcp-status-pill"
                      class:status-on={vaultMCP.externalRunning}
                      class:status-err={vaultMCP.externalEnabled && Boolean(vaultMCP.externalError)}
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
                      disabled={vaultMCPBusy || Number.parseInt(vaultPortDraft, 10) === vaultMCP.externalPort}
                      onclick={() => void applyVaultMCPConfig({})}
                    >
                      Apply Port
                    </button>
                    <button
                      type="button"
                      class:selected={vaultMCP.externalEnabled}
                      disabled={vaultMCPBusy}
                      onclick={() => void applyVaultMCPConfig({ externalEnabled: !vaultMCP.externalEnabled })}
                    >
                      {vaultMCP.externalEnabled ? 'Enabled' : 'Disabled'}
                    </button>
                  </div>
                </div>

                {#if vaultMCP.externalError}
                  <div class="err">[err] {vaultMCP.externalError}</div>
                {/if}

                {#if vaultMCP.externalEnabled || vaultMCP.externalRunning || vaultMCP.externalToken}
                  {@const extUrl = resolveExternalMCPUrl(vaultMCP)}
                  <div class="ext-config-box">
                    <div class="ext-config-row">
                      <span class="ext-label">URL</span>
                      <code class="ext-val">{extUrl}</code>
                      <button
                        type="button"
                        onclick={() => void copyVaultValue('url', extUrl, 'Copied external MCP URL')}
                      >
                        {vaultCopiedKey === 'url' ? 'Copied ✓' : 'Copy URL'}
                      </button>
                    </div>
                    <div class="ext-config-row">
                      <span class="ext-label">Bearer Token</span>
                      <code class="ext-val">
                        {vaultShowToken && vaultMCP.externalToken
                          ? vaultMCP.externalToken
                          : maskBearerToken(vaultMCP.externalToken)}
                      </code>
                      <div class="btn-group">
                        <button
                          type="button"
                          disabled={!vaultMCP.externalToken}
                          onclick={() => (vaultShowToken = !vaultShowToken)}
                        >
                          {vaultShowToken ? 'Hide' : 'Show'}
                        </button>
                        <button
                          type="button"
                          disabled={vaultMCPBusy}
                          onclick={() => void handleCopyExternalToken()}
                        >
                          {vaultCopiedKey === 'token' ? 'Copied ✓' : 'Copy Token'}
                        </button>
                        <button
                          type="button"
                          disabled={vaultMCPBusy}
                          onclick={() => void handleCopyExternalSnippet()}
                        >
                          {vaultCopiedKey === 'snippet' ? 'Copied ✓' : 'Copy JSON Snippet'}
                        </button>
                        <button
                          type="button"
                          disabled={vaultMCPBusy}
                          onclick={() => void handleRotateExternalToken()}
                        >
                          Rotate Token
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
                    <span class="mcp-name">apexcode-browser</span>
                    <span class="mcp-badge">Agentic Browser</span>
                    <span
                      class="mcp-status-pill"
                      class:status-on={browserActiveEngineLabel !== 'Not detected'}
                      title={browserMCP.chromiumBinary || browserMCP.geckoBinary || 'Engine binary discovery'}
                    >
                      {browserActiveEngineLabel}
                    </span>
                    {#if browserMCP.openTabs > 0}
                      <span class="mcp-badge muted">
                        {browserMCP.openTabs} {browserMCP.openTabs === 1 ? 'tab' : 'tabs'}
                      </span>
                    {/if}
                  </div>
                </div>
                <p class="builtin-row-sub">
                  In-pane embedded Chromium (CEF) agentic browser with domain-verified blind Vault autofill, secret taint scrubbing, and human handoff (with External Chromium CDP &amp; Gecko fallbacks).
                </p>

                {#if browserMCPError}
                  <div class="err">[err] {browserMCPError}</div>
                {/if}

                <div class="pref-row">
                  <div class="builtin-row-label">
                    <span class="pref-label">Browser Engine</span>
                    <span class="builtin-row-sub">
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
                  <div class="builtin-row-label">
                    <span class="pref-label">Custom Binary Path</span>
                    <span class="builtin-row-sub">Optional override path to Chrome/Chromium or Firefox binary</span>
                  </div>
                  <div class="builtin-row-controls">
                    <input
                      type="text"
                      class="browser-bin-input"
                      bind:value={browserCustomBinDraft}
                      placeholder="Auto-detected if empty"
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
                  <div class="builtin-row-label">
                    <span class="pref-label">Internal MCP</span>
                    <span class="builtin-row-sub">Inject into ApexCode ACP sessions (per-thread bearer token)</span>
                  </div>
                  <div class="builtin-row-controls">
                    <span
                      class="mcp-status-pill"
                      class:status-on={browserMCP.internalEnabled}
                    >
                      {browserMCP.internalEnabled ? 'Running' : 'Off'}
                    </span>
                    <button
                      type="button"
                      class:selected={browserMCP.internalEnabled}
                      disabled={browserMCPBusy}
                      onclick={() =>
                        void applyBrowserMCPConfig({
                          internalEnabled: !browserMCP.internalEnabled,
                        })}
                    >
                      {browserMCP.internalEnabled ? 'Enabled' : 'Disabled'}
                    </button>
                  </div>
                </div>

                <div class="pref-row">
                  <div class="builtin-row-label">
                    <span class="pref-label">External MCP</span>
                    <span class="builtin-row-sub">Expose on localhost for external MCP clients (agy CLI / Claude Desktop)</span>
                  </div>
                  <div class="builtin-row-controls">
                    <span
                      class="mcp-status-pill"
                      class:status-on={browserMCP.externalRunning}
                      class:status-err={browserMCP.externalEnabled && Boolean(browserMCP.externalError)}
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
                      class:selected={browserMCP.externalEnabled}
                      disabled={browserMCPBusy}
                      onclick={() =>
                        void applyBrowserMCPConfig({
                          externalEnabled: !browserMCP.externalEnabled,
                        })}
                    >
                      {browserMCP.externalEnabled ? 'Enabled' : 'Disabled'}
                    </button>
                  </div>
                </div>

                {#if browserMCP.externalError}
                  <div class="err">[err] {browserMCP.externalError}</div>
                {/if}

                {#if browserMCP.externalEnabled || browserMCP.externalRunning || browserMCP.externalToken}
                  {@const extBrowserUrl = resolveBrowserExternalUrl(browserMCP)}
                  <div class="ext-config-box">
                    <div class="ext-config-row">
                      <span class="ext-label">URL</span>
                      <code class="ext-val">{extBrowserUrl}</code>
                      <button
                        type="button"
                        onclick={() =>
                          void copyBrowserValue('url', extBrowserUrl, 'Copied external Browser MCP URL')}
                      >
                        {browserCopiedKey === 'url' ? 'Copied ✓' : 'Copy URL'}
                      </button>
                    </div>
                    <div class="ext-config-row">
                      <span class="ext-label">Bearer Token</span>
                      <code class="ext-val">
                        {browserShowToken && browserMCP.externalToken
                          ? browserMCP.externalToken
                          : maskBearerToken(browserMCP.externalToken)}
                      </code>
                      <div class="btn-group">
                        <button
                          type="button"
                          disabled={!browserMCP.externalToken}
                          onclick={() => (browserShowToken = !browserShowToken)}
                        >
                          {browserShowToken ? 'Hide' : 'Show'}
                        </button>
                        <button
                          type="button"
                          disabled={browserMCPBusy}
                          onclick={() => void handleCopyBrowserToken()}
                        >
                          {browserCopiedKey === 'token' ? 'Copied ✓' : 'Copy Token'}
                        </button>
                        <button
                          type="button"
                          disabled={browserMCPBusy}
                          onclick={() => void handleCopyBrowserSnippet()}
                        >
                          {browserCopiedKey === 'snippet' ? 'Copied ✓' : 'Copy JSON Snippet'}
                        </button>
                        <button
                          type="button"
                          disabled={browserMCPBusy}
                          onclick={() => void handleRotateBrowserToken()}
                        >
                          Rotate Token
                        </button>
                      </div>
                    </div>
                  </div>
                {/if}
              </div>
            </div>
          </section>

          <section class="section">
            <div class="section-head">
              <div class="section-title">GLOBAL MCP SERVERS</div>
              <button type="button" class="action-btn" onclick={openNewMCPForm}>
                + Add MCP Server
              </button>
            </div>
            <p class="section-hint">
              Define an MCP server once here and ApexCode injects it into every new or resumed ACP session across all harnesses (Antigravity, Claude, Codex). Built-in <code>apexcode</code> cross-ACP broker is always attached.
            </p>

            {#if mcpError}
              <div class="error-banner">{mcpError}</div>
            {/if}

            {#if mcpFormOpen}
              <form class="mcp-form" onsubmit={handleSaveMCPServer}>
                <div class="mcp-form-row">
                  <label class="mcp-field">
                    <span>Name</span>
                    <input
                      type="text"
                      bind:value={mcpName}
                      placeholder="e.g. github, postgres, context7"
                      required
                    />
                  </label>
                  <div class="mcp-field mcp-transport-field">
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
                        bind:value={mcpCommand}
                        placeholder="e.g. npx, uvx, /usr/local/bin/mcp-server"
                        required
                      />
                    </label>
                    <label class="mcp-field">
                      <span>Args (space-separated)</span>
                      <input
                        type="text"
                        bind:value={mcpArgsText}
                        placeholder="e.g. -y @modelcontextprotocol/server-github"
                      />
                    </label>
                  </div>
                  <label class="mcp-field">
                    <span>Environment variables (one KEY=VALUE per line)</span>
                    <textarea
                      rows="2"
                      bind:value={mcpEnvText}
                      placeholder="GITHUB_TOKEN=ghp_..."
                    ></textarea>
                  </label>
                {:else}
                  <label class="mcp-field">
                    <span>URL</span>
                    <input
                      type="url"
                      bind:value={mcpURL}
                      placeholder="https://example.com/mcp"
                      required
                    />
                  </label>
                  <label class="mcp-field">
                    <span>HTTP Headers (one Name: Value per line)</span>
                    <textarea
                      rows="2"
                      bind:value={mcpHeadersText}
                      placeholder="Authorization: Bearer ..."
                    ></textarea>
                  </label>
                {/if}

                <div class="mcp-form-actions">
                  <button type="submit" class="action-btn" disabled={mcpBusy}>
                    {mcpEditId ? 'Update Server' : 'Save Server'}
                  </button>
                  <button
                    type="button"
                    onclick={() => {
                      mcpFormOpen = false;
                      mcpError = null;
                    }}
                  >
                    Cancel
                  </button>
                </div>
              </form>
            {/if}

            {#if mcpServers.length === 0}
              <p class="empty-hint">
                No global MCP servers configured yet. Click <strong>+ Add MCP Server</strong> to define one for all ACP sessions.
              </p>
            {:else}
              <ul class="mcp-list">
                {#each mcpServers as srv (srv.id)}
                  <li class="mcp-card" class:disabled={!srv.enabled}>
                    <div class="mcp-card-main">
                      <div class="mcp-card-head">
                        <span class="mcp-name">{srv.name}</span>
                        <span class="mcp-badge">{srv.transport}</span>
                        {#if !srv.enabled}
                          <span class="mcp-badge muted">disabled</span>
                        {/if}
                      </div>
                      <div class="mcp-endpoint">
                        {#if srv.transport === 'stdio'}
                          <code>{srv.command}{srv.args?.length ? ' ' + srv.args.join(' ') : ''}</code>
                        {:else}
                          <code>{srv.url}</code>
                        {/if}
                      </div>
                    </div>
                    <div class="mcp-card-actions">
                      <button
                        type="button"
                        class:selected={srv.enabled}
                        disabled={mcpBusy}
                        onclick={() => void handleToggleMCPServer(srv)}
                      >
                        {srv.enabled ? 'Enabled' : 'Disabled'}
                      </button>
                      <button type="button" disabled={mcpBusy} onclick={() => openEditMCPForm(srv)}>
                        Edit
                      </button>
                      <button
                        type="button"
                        class="danger-btn"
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
        {:else}
          <section class="section">
            <div class="section-title">KEYBOARD SHORTCUTS</div>
            <div class="shortcut-grid">
              <span>⌘/Ctrl + T</span><span>New tab (launcher)</span>
              <span>⌘/Ctrl + Shift + T</span><span>New external window</span>
              <span>⌘/Ctrl + W</span><span>Close pane or tab</span>
              <span>⌘/Ctrl + D / ⇧D</span><span>Split pane right / down inside current tab</span>
              <span>Shift + Tab</span><span>Cycle split panes in order (1 → 2 → 3)</span>
              <span>Ctrl + Tab / ⇧Tab</span><span>Next / previous tab</span>
              <span>⌘/Ctrl + [ / ]</span><span>Pin/unpin left / right sidebar</span>
              <span>⌘/Ctrl + B / ⇧B</span><span>Pin/unpin left / right sidebar</span>
              <span>Ctrl + ~ / `</span><span>Open Quick Jump Console (windows, tabs, settings, threads)</span>
              <span>⌘/Ctrl + K</span><span>Open Quick Jump Console</span>
              <span>⌘/Ctrl + ,</span><span>Open Settings</span>
              <span>Hold Spacebar</span><span>Push-to-talk local Voice Mode (empty composer or unfocused)</span>
              <span>Ctrl + Shift + Space</span><span>Push-to-talk local Voice Mode mid-sentence</span>
              <span>Arrow keys / Tab</span><span>Spatial TUI element focus navigation across the shell</span>
              <span>Alt + ← / →</span><span>Files browser Back / Forward history</span>
              <span>⌘/Ctrl + Shift + O</span><span>Pop out / re-dock thread window</span>
              <span>⌘/Ctrl + = / − / 0</span><span>UI scale in / out / reset</span>
            </div>
          </section>

          <section class="section">
            <div class="section-title">CHAT SLASH COMMANDS</div>
            <div class="shortcut-grid">
              <span>/</span><span>Open ACP command & custom skills menu</span>
              <span>/rename &lt;title&gt;</span><span>Rename thread & window title</span>
              <span>/archive</span><span>Archive and settle chat session</span>
              <span>/detach · /redock</span><span>Pop out or re-dock thread window</span>
              <span>/resume · /restart</span><span>Resume or start fresh ACP session</span>
              <span>/stop · /cancel</span><span>Stop session or cancel active turn</span>
              <span>/clear</span><span>Clear local chat scrollback</span>
              <span>/browser [url]</span><span>Open Chromium Agentic Browser tab</span>
              <span>/vault</span><span>Open Credential Vault (Settings → Vault)</span>
              <span>/env</span><span>Open Project Environment &amp; Sandbox controls</span>
              <span>/onboard</span><span>Open Guided Project Onboarding wizard</span>
              <span>/settings</span><span>Open Settings</span>
            </div>
          </section>
        {/if}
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

  .modal.embedded {
    width: 100%;
    max-width: none;
    height: 100%;
    max-height: none;
    border: none;
    box-shadow: none;
    background: var(--bg);
  }

  .settings-cmd-wrap {
    position: relative;
    flex-shrink: 0;
  }

  .settings-cmd-bar {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 5px 14px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .cmd-menu {
    position: absolute;
    top: 100%;
    left: 0;
    right: 0;
    z-index: 40;
    display: flex;
    flex-direction: column;
    gap: 1px;
    border-bottom: 1px solid var(--border-strong);
    background: var(--bg-elevated);
    padding: 4px 6px;
    max-height: 220px;
    overflow-y: auto;
    box-shadow: 0 8px 20px rgba(0, 0, 0, 0.35);
  }

  .cmd-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    width: 100%;
    padding: 4px 8px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg);
    text-align: left;
    font-size: 0.86em;
  }

  .cmd-item.active,
  .cmd-item:hover {
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .cmd-label {
    color: var(--accent);
    font-weight: 600;
    flex-shrink: 0;
  }

  .cmd-detail {
    color: var(--fg-muted);
    font-size: 0.9em;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .cmd-glyph {
    color: var(--accent);
    font-weight: 600;
  }

  .cmd-input {
    flex: 1;
    min-width: 0;
    border: none;
    background: transparent;
    padding: 2px 0;
    font-size: 0.88em;
    outline: none;
  }

  .cmd-feedback {
    color: var(--ok);
    font-size: 0.84em;
    flex-shrink: 0;
  }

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
    background: color-mix(in srgb, var(--accent) 10%, transparent);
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

  .modal-body.modal-body-flush {
    padding: 0;
    gap: 0;
    overflow: hidden;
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

  .pref-row-stack {
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
  }

  .theme-grid {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    width: 100%;
  }

  .theme-chip {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    padding: 4px 9px;
    font-size: 12px;
  }

  .theme-swatches {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding: 2px 3px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .theme-dot {
    width: 7px;
    height: 7px;
    border-radius: 1px;
    display: inline-block;
  }

  button.selected {
    border-color: var(--accent);
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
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

  .subtab-bar {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 3px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    align-self: flex-start;
  }

  .subtab-btn {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    font-size: 12px;
    padding: 4px 10px;
    cursor: pointer;
    transition: background 140ms ease, color 140ms ease, border-color 140ms ease;
  }

  .subtab-btn:hover {
    color: var(--fg);
  }

  .subtab-btn.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .hint {
    margin: 0 0 10px;
    font-size: 12px;
    color: var(--fg-dim);
  }

  .acp-card-list {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .acp-card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    transition: border-color 150ms ease;
  }

  .acp-card:hover {
    border-color: var(--border-strong, var(--accent));
  }

  .acp-card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding-bottom: 6px;
    border-bottom: 1px solid var(--border);
  }

  .acp-card-title {
    display: flex;
    align-items: center;
    gap: 8px;
    font-weight: 600;
    font-size: 12.5px;
    color: var(--fg);
  }

  .acp-badge {
    font-size: 10px;
    color: var(--accent);
    border: 1px solid var(--border);
    padding: 1px 5px;
  }

  .small-reset-btn {
    font-size: 11px;
    padding: 2px 7px;
    color: var(--fg-dim);
  }

  .dir-pref-card {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 10px 12px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .dir-pref-row {
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .dir-input-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .dir-input {
    flex: 1 1 auto;
    min-width: 0;
    padding: 4px 8px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .dir-input:focus {
    outline: none;
    border-color: var(--accent);
  }

  .pref-select {
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 4px 8px;
    font-size: 12px;
    min-width: 190px;
    transition: border-color 140ms ease;
  }

  .pref-select:hover,
  .pref-select:focus {
    border-color: var(--accent);
  }

  .models-block {
    margin-top: 8px;
    padding-top: 8px;
    border-top: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .drift-badge {
    margin-left: 6px;
    font-size: 10px;
    padding: 1px 5px;
    border: 1px solid var(--warn);
    color: var(--warn);
    text-transform: none;
    letter-spacing: 0;
  }

  .probe-err {
    color: var(--warn);
    font-size: 11px;
  }

  .model-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .model-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg);
    font-size: 12px;
    transition: opacity 140ms ease, border-color 140ms ease;
  }

  .model-row.is-current {
    border-color: var(--accent);
  }

  .model-row.is-disabled {
    opacity: 0.52;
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
    font-size: 10.5px;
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

  .model-source {
    font-size: 9.5px;
    text-transform: uppercase;
    padding: 0 3px;
    border-radius: 2px;
    color: var(--fg-dim);
  }

  .model-efforts {
    font-size: 10px;
    color: var(--fg-muted);
    opacity: 0.85;
  }

  .model-source.source-acp {
    color: var(--ok);
  }

  .model-source.source-custom {
    color: var(--accent);
  }

  .chip-remove {
    border: none;
    background: transparent;
    color: var(--fg-dim);
    padding: 0 2px;
    font-size: 11px;
    line-height: 1;
    cursor: pointer;
  }

  .chip-remove:hover {
    color: var(--err);
  }

  .settings-pane-wrap {
    flex: 1;
    min-height: 0;
    width: 100%;
    height: 100%;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .modal.embedded {
    width: 100%;
    max-width: none;
    height: 100%;
    max-height: none;
    border: none;
    box-shadow: none;
    background: var(--bg);
  }

  .backdrop {
    animation: settings-fade-in 140ms ease-out;
  }

  .modal {
    animation: settings-pop-in 170ms cubic-bezier(0.22, 1, 0.36, 1);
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

  .section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 6px;
  }

  .section-hint,
  .empty-hint {
    color: var(--fg-muted);
    font-size: 0.86em;
    line-height: 1.45;
    margin: 0 0 12px;
  }

  .mcp-form {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 12px;
    margin-bottom: 14px;
    border: 1px solid var(--border-strong);
    background: var(--bg);
  }

  .mcp-form-row {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 10px;
  }

  .mcp-field {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 0.85em;
    color: var(--fg-muted);
  }

  .mcp-field input,
  .mcp-field textarea {
    padding: 5px 8px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 0.92em;
  }

  .mcp-form-actions {
    display: flex;
    gap: 8px;
    justify-content: flex-end;
  }

  .mcp-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .mcp-card {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 10px 12px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .mcp-card.disabled {
    opacity: 0.65;
  }

  .mcp-card-main {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .mcp-card-head {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .mcp-name {
    font-weight: 600;
    color: var(--fg);
  }

  .mcp-badge {
    font-size: 0.75em;
    padding: 1px 6px;
    border: 1px solid var(--border-strong);
    color: var(--accent);
    text-transform: uppercase;
  }

  .mcp-badge.muted {
    color: var(--fg-dim);
  }

  .mcp-endpoint {
    font-size: 0.84em;
    color: var(--fg-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .mcp-card-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .builtin-mcp-list {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .builtin-mcp-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px;
    border: 1px solid var(--border-strong);
    background: var(--bg);
  }

  .builtin-mcp-card.phase2-card {
    border-color: var(--border);
    opacity: 0.85;
  }

  .builtin-mcp-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
  }

  .builtin-row-label {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .builtin-row-sub {
    font-size: 0.82em;
    color: var(--fg-muted);
    margin: 0;
  }

  .builtin-row-controls {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .mcp-status-pill {
    font-size: 0.78em;
    padding: 1px 6px;
    border: 1px solid var(--border);
    color: var(--fg-dim);
    text-transform: uppercase;
  }

  .mcp-status-pill.status-on {
    border-color: var(--ok);
    color: var(--ok);
  }

  .mcp-status-pill.status-err {
    border-color: var(--err);
    color: var(--err);
  }

  .port-field {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-size: 0.84em;
    color: var(--fg-muted);
  }

  .port-input {
    width: 78px;
    padding: 2px 6px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg);
    font-variant-numeric: tabular-nums;
  }

  .browser-bin-input {
    width: 220px;
    max-width: 100%;
    padding: 2px 6px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 0.86em;
  }

  .ext-config-box {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px 10px;
    border: 1px solid var(--border);
    background: var(--bg-code);
  }

  .ext-config-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    font-size: 0.85em;
  }

  .ext-label {
    min-width: 92px;
    color: var(--fg-dim);
    font-size: 0.9em;
  }

  .ext-val {
    flex: 1 1 160px;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--fg);
  }

  .voice-progress-card {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px 10px;
    border: 1px solid var(--accent);
    background: color-mix(in srgb, var(--accent) 8%, var(--bg-elevated));
    margin-bottom: 10px;
  }

  .voice-progress-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-size: 0.85em;
    color: var(--fg);
    font-variant-numeric: tabular-nums;
  }

  .voice-progress-track {
    height: 6px;
    background: var(--bg);
    border: 1px solid var(--border);
    overflow: hidden;
  }

  .voice-progress-fill {
    height: 100%;
    background: var(--accent);
    transition: width 120ms linear;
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
    gap: 10px;
    flex-wrap: wrap;
    padding: 8px 10px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .voice-model-card.active {
    border-color: var(--accent);
  }

  .voice-model-main {
    display: flex;
    flex-direction: column;
    gap: 3px;
    min-width: 0;
    flex: 1 1 220px;
  }

  @media (prefers-reduced-motion: reduce) {
    .backdrop,
    .modal {
      animation: none !important;
    }
  }
</style>
