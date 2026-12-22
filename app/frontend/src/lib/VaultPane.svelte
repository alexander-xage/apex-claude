<script module lang="ts">
  export interface BrowserImportPreviewEntry {
    row: number;
    name: string;
    domains: string[];
    username?: string;
    hasTOTP?: boolean;
    duplicate?: boolean;
  }

  export interface BrowserImportPreview {
    detectedFormat: string;
    totalRows: number;
    validRows: number;
    duplicateCount: number;
    skippedCount: number;
    entries: BrowserImportPreviewEntry[];
    warnings?: string[];
  }

  export interface BrowserImportRequest {
    csvText: string;
    scope?: string;
    duplicateMode?: 'skip' | 'update';
    allowAgentRead?: boolean;
  }

  export interface BrowserImportResult {
    detectedFormat: string;
    imported: number;
    updated: number;
    skipped: number;
    authCodesImported: number;
    warnings?: string[];
  }
</script>

<script lang="ts">
  import ApexSelect, { type ApexSelectOption } from './ApexSelect.svelte';
  import { formatError, type BackendClient } from './backend';
  import { copyTextToClipboard } from './clipboard';
  import {
    buildExternalMCPConfigSnippet,
    formatAuditTimestamp,
    formatTOTPCode,
    parseDomainInput,
  } from './vault';
  import type {
    BrowserFileImportRequest,
    DetectedBrowser,
    DiscoveredBrowserCSV,
    DiscoveredDotEnvFile,
    DotEnvImportPreview,
    DotEnvImportRequest,
    DotEnvImportResult,
    VaultAuditEntry,
    VaultCredentialDetail,
    VaultCredentialInput,
    VaultCredentialKind,
    VaultCredentialSummary,
    VaultMCPConfig,
    VaultMCPStatus,
    VaultStatus,
    Workspace,
  } from './types';

  type VaultFilterTab = 'all' | 'secret' | 'password' | 'auth_code' | 'ssh_key' | 'audit';
  type VaultImportMode = 'browser' | 'dotenv';

  interface BrowserImportClientCapable {
    previewBrowserImport?: (csvText: string) => Promise<BrowserImportPreview>;
    importBrowserPasswords?: (req: BrowserImportRequest) => Promise<BrowserImportResult>;
  }

  interface LiveCodeEntry {
    code: string;
    expiresInSeconds: number;
    period: number;
    fetchedAtMs: number;
    error?: string;
  }

  interface Props {
    client: BackendClient;
    workspaces: Workspace[];
    activeWorkspaceId?: string;
    embedded?: boolean;
    onOpenSettings?: () => void;
    onFormOpenChange?: (open: boolean) => void;
    onPreviewBrowserImport?: (csvText: string) => Promise<BrowserImportPreview>;
    onImportBrowserPasswords?: (req: BrowserImportRequest) => Promise<BrowserImportResult>;
  }

  let {
    client,
    workspaces,
    activeWorkspaceId = '',
    embedded = false,
    onOpenSettings,
    onFormOpenChange,
    onPreviewBrowserImport,
    onImportBrowserPasswords,
  }: Props = $props();

  let credentials = $state<VaultCredentialSummary[]>([]);
  let vaultStatus = $state<VaultStatus>({
    initialized: false,
    storageBackend: '',
    credentialCount: 0,
    secretCount: 0,
    passwordCount: 0,
    authCodeCount: 0,
    sshKeyCount: 0,
  });
  let mcpStatus = $state<VaultMCPStatus>({
    internalEnabled: true,
    externalEnabled: false,
    externalPort: 18790,
    externalRunning: false,
    browserInternalEnabled: false,
    browserExternalEnabled: false,
  });
  let auditEntries = $state<VaultAuditEntry[]>([]);

  let activeTab = $state<VaultFilterTab>('all');
  let searchQuery = $state('');
  let loading = $state(true);
  let mcpBusy = $state(false);
  let auditLoading = $state(false);
  let paneError = $state<string | null>(null);
  let notice = $state<string | null>(null);

  // Ephemeral revealed credentials (never persisted, cleared on hide/edit/delete/unmount)
  let revealedById = $state<Record<string, VaultCredentialDetail>>({});
  let revealingId = $state<string | null>(null);
  let confirmDeleteId = $state<string | null>(null);
  let deletingId = $state<string | null>(null);

  // Copy feedback
  let copiedKey = $state<string | null>(null);
  let copyTimer: ReturnType<typeof setTimeout> | null = null;

  // Live TOTP ticking state
  let liveCodes = $state<Record<string, LiveCodeEntry>>({});
  let nowMs = $state(Date.now());
  const fetchingCodeIds = new Set<string>();

  // Add / Edit form state
  let formOpen = $state(false);

  // Browser password & .env import panel state
  const MAX_IMPORT_CSV_BYTES = 4 * 1024 * 1024;
  const MAX_IMPORT_DOTENV_BYTES = 1 * 1024 * 1024;
  let importOpen = $state(false);
  let importMode = $state<VaultImportMode>('browser');

  // Browser password import state
  let csvFileInputEl = $state<HTMLInputElement | null>(null);
  let csvDropActive = $state(false);
  let importCsvText = $state('');
  let importFileName = $state('');
  let importFilePath = $state('');
  let importDeleteSource = $state(false);
  let importScope = $state('global');
  let importDuplicateMode = $state<'skip' | 'update'>('skip');
  let importAllowAgentRead = $state(false);
  let importPreview = $state<BrowserImportPreview | null>(null);
  let importPreviewBusy = $state(false);
  let importSubmitBusy = $state(false);
  let importError = $state<string | null>(null);
  let detectedBrowsers = $state<DetectedBrowser[]>([]);
  let showUninstalledBrowsers = $state(false);
  let discoveredCSVs = $state<DiscoveredBrowserCSV[]>([]);
  let browserScanBusy = $state(false);
  let browserLaunchNotice = $state<string | null>(null);
  let launchingBrowserId = $state<string | null>(null);

  // .env auto-discovery & import state
  let dotEnvFileInputEl = $state<HTMLInputElement | null>(null);
  let dotEnvDropActive = $state(false);
  let discoveredDotEnvs = $state<DiscoveredDotEnvFile[]>([]);
  let dotEnvScanBusy = $state(false);
  let dotEnvText = $state('');
  let dotEnvFileName = $state('');
  let dotEnvFilePath = $state('');
  let dotEnvScope = $state('global');
  let dotEnvTag = $state('');
  let dotEnvDuplicateMode = $state<'skip' | 'update'>('skip');
  let dotEnvAutoInjectShell = $state(true);
  let dotEnvPreview = $state<DotEnvImportPreview | null>(null);
  let selectedDotEnvKeys = $state<Record<string, boolean>>({});
  let dotEnvPreviewBusy = $state(false);
  let dotEnvSubmitBusy = $state(false);
  let dotEnvError = $state<string | null>(null);

  let installedBrowsers = $derived(detectedBrowsers.filter((b) => b.installed));
  let otherBrowsers = $derived(detectedBrowsers.filter((b) => !b.installed));
  let selectedDotEnvKeyList = $derived(
    Object.entries(selectedDotEnvKeys)
      .filter(([, checked]) => checked)
      .map(([k]) => k),
  );

  // Auto-rescan Downloads/Desktop exports when returning to ApexCode after exporting from a browser.
  $effect(() => {
    if (!importOpen || importMode !== 'browser') return;
    const onFocus = (): void => {
      if (!browserScanBusy) {
        void scanBrowserExportsOnly();
      }
    };
    window.addEventListener('focus', onFocus);
    return () => {
      window.removeEventListener('focus', onFocus);
    };
  });

  const DUPLICATE_MODE_OPTIONS: ApexSelectOption[] = [
    { value: 'skip', label: 'Skip existing (default)' },
    { value: 'update', label: 'Update existing' },
  ];

  $effect(() => {
    onFormOpenChange?.(formOpen || importOpen);
  });

  export function closeForm(): boolean {
    if (importOpen) {
      closeImportPanel();
      return true;
    }
    if (!formOpen) return false;
    formOpen = false;
    formError = null;
    return true;
  }
  let editingId = $state('');
  let formKind = $state<VaultCredentialKind>('secret');
  let formName = $state('');
  let formScope = $state('global');
  let formEnvTag = $state('');
  let formNotes = $state('');

  // Secret form fields
  let formEnvVar = $state('');
  let formSecretValue = $state('');
  let formShowSecret = $state(false);
  let formAutoInjectShell = $state(false);

  // Password form fields
  let formDomainsText = $state('');
  let formUsername = $state('');
  let formPassword = $state('');
  let formShowPassword = $state(false);
  let formLinkedAuthCodeId = $state('');
  let formAllowAgentRead = $state(false);

  // Auth code form fields
  let formOtpUri = $state('');
  let formOtpBusy = $state(false);
  let formIssuer = $state('');
  let formAccount = $state('');
  let formSeed = $state('');
  let formShowSeed = $state(false);
  let formDigits = $state('6');
  let formPeriod = $state('30');
  let formAlgorithm = $state('SHA1');

  // SSH Key form fields
  let formSshPrivateKey = $state('');
  let formShowSshPrivateKey = $state(false);
  let formSshPassphrase = $state('');
  let formShowSshPassphrase = $state(false);
  let formSshPublicKey = $state('');
  let formAllowedHostsText = $state('');

  let formBusy = $state(false);
  let formError = $state<string | null>(null);

  let workspaceNameById = $derived.by(() => {
    const map: Record<string, string> = {};
    for (const ws of workspaces) {
      map[ws.id] = ws.name;
    }
    return map;
  });

  let authCodeCredentials = $derived(
    credentials.filter((c) => c.kind === 'auth_code'),
  );

  let authCodeNameById = $derived.by(() => {
    const map: Record<string, string> = {};
    for (const c of authCodeCredentials) {
      map[c.id] = c.name;
    }
    return map;
  });

  let counts = $derived.by(() => {
    let secrets = 0;
    let passwords = 0;
    let authCodes = 0;
    let sshKeys = 0;
    for (const c of credentials) {
      if (c.kind === 'secret') secrets += 1;
      else if (c.kind === 'password') passwords += 1;
      else if (c.kind === 'auth_code') authCodes += 1;
      else if (c.kind === 'ssh_key') sshKeys += 1;
    }
    return {
      total: credentials.length,
      secrets: vaultStatus.secretCount || secrets,
      passwords: vaultStatus.passwordCount || passwords,
      authCodes: vaultStatus.authCodeCount || authCodes,
      sshKeys: vaultStatus.sshKeyCount || sshKeys,
    };
  });

  let filteredCredentials = $derived.by(() => {
    const q = searchQuery.trim().toLowerCase();
    return credentials.filter((c) => {
      if (activeTab !== 'all' && activeTab !== 'audit' && c.kind !== activeTab) {
        return false;
      }
      if (!q) return true;
      const fields = [
        c.name,
        c.envVar ?? '',
        c.username ?? '',
        c.issuer ?? '',
        c.account ?? '',
        c.sshKeyFingerprint ?? '',
        c.scope,
        workspaceNameById[c.scope] ?? '',
        c.envTag ?? '',
        c.notes ?? '',
        ...(c.domains ?? []),
        ...(c.allowedHosts ?? []),
      ];
      return fields.some((f) => f.toLowerCase().includes(q));
    });
  });

  let visibleAuthCodeIds = $derived(
    activeTab === 'all' || activeTab === 'auth_code'
      ? filteredCredentials.filter((c) => c.kind === 'auth_code').map((c) => c.id)
      : [],
  );

  let scopeSelectOptions = $derived<ApexSelectOption[]>([
    { value: 'global', label: 'Global (all workspaces)' },
    ...workspaces.map((ws) => ({
      value: ws.id,
      label: ws.id === activeWorkspaceId ? `Workspace: ${ws.name} (active)` : `Workspace: ${ws.name}`,
    })),
  ]);

  const ENV_TAG_OPTIONS: ApexSelectOption[] = [
    { value: '', label: 'None' },
    { value: 'dev', label: 'dev' },
    { value: 'staging', label: 'staging' },
    { value: 'prod', label: 'prod' },
  ];

  const DIGITS_OPTIONS: ApexSelectOption[] = [
    { value: '6', label: '6 digits' },
    { value: '8', label: '8 digits' },
  ];

  const ALGORITHM_OPTIONS: ApexSelectOption[] = [
    { value: 'SHA1', label: 'SHA1 (standard)' },
    { value: 'SHA256', label: 'SHA256' },
    { value: 'SHA512', label: 'SHA512' },
  ];

  let linkedAuthCodeOptions = $derived<ApexSelectOption[]>([
    { value: '', label: 'None' },
    ...authCodeCredentials.map((c) => ({
      value: c.id,
      label: c.issuer ? `${c.name} (${c.issuer})` : c.name,
    })),
  ]);

  function flashCopy(key: string, label?: string): void {
    copiedKey = key;
    if (label) notice = label;
    if (copyTimer) clearTimeout(copyTimer);
    copyTimer = setTimeout(() => {
      if (copiedKey === key) copiedKey = null;
      copyTimer = null;
    }, 1500);
  }

  async function copyValue(key: string, value: string, label?: string): Promise<void> {
    if (!value) return;
    const ok = await copyTextToClipboard(value);
    if (ok) {
      flashCopy(key, label);
    } else {
      paneError = 'Clipboard copy failed.';
    }
  }

  function formatScopeLabel(scope: string): string {
    if (!scope || scope === 'global') return 'global';
    return workspaceNameById[scope] ?? scope;
  }

  async function refreshAll(): Promise<void> {
    loading = true;
    paneError = null;
    try {
      const [creds, st, mcp] = await Promise.all([
        client.listCredentials(''),
        client.getVaultStatus(),
        client.getVaultMCPStatus(),
      ]);
      credentials = creds;
      vaultStatus = st;
      mcpStatus = mcp;
    } catch (err) {
      paneError = formatError(err);
    } finally {
      loading = false;
    }
  }

  async function refreshAudit(): Promise<void> {
    auditLoading = true;
    paneError = null;
    try {
      auditEntries = await client.listAudit(100);
    } catch (err) {
      paneError = formatError(err);
    } finally {
      auditLoading = false;
    }
  }

  async function fetchLiveCode(id: string): Promise<void> {
    if (!id || fetchingCodeIds.has(id)) return;
    fetchingCodeIds.add(id);
    try {
      const res = await client.getLiveAuthCode(id);
      liveCodes = {
        ...liveCodes,
        [id]: {
          code: res.code,
          expiresInSeconds: res.expiresInSeconds,
          period: res.period > 0 ? res.period : 30,
          fetchedAtMs: Date.now(),
        },
      };
    } catch (err) {
      liveCodes = {
        ...liveCodes,
        [id]: {
          code: '',
          expiresInSeconds: 0,
          period: 30,
          fetchedAtMs: Date.now(),
          error: formatError(err),
        },
      };
    } finally {
      fetchingCodeIds.delete(id);
    }
  }

  function remainingSecondsFor(entry: LiveCodeEntry | undefined, currentMs: number): number {
    if (!entry || !entry.code) return 0;
    const elapsedSec = Math.max(0, (currentMs - entry.fetchedAtMs) / 1000);
    return Math.max(0, Math.ceil(entry.expiresInSeconds - elapsedSec));
  }

  // Subscribe to backend vault events and load initial state.
  $effect(() => {
    const offVault = client.onVaultChanged((st) => {
      vaultStatus = st;
      void client
        .listCredentials('')
        .then((creds) => {
          credentials = creds;
        })
        .catch(() => {});
      if (activeTab === 'audit') {
        void refreshAudit();
      }
    });
    let cfgFetchSeq = 0;
    const offConfig = client.onVaultConfigChanged((incoming) => {
      // EventVaultConfigChanged intentionally strips externalToken; never carry over a
      // cached token that may have been rotated/revoked. Re-fetch full status when active.
      mcpStatus = incoming;
      if (incoming.externalEnabled || incoming.externalRunning) {
        const seq = ++cfgFetchSeq;
        void client
          .getVaultMCPStatus()
          .then((full) => {
            if (seq === cfgFetchSeq) {
              mcpStatus = full;
            }
          })
          .catch(() => {});
      }
    });

    void refreshAll();

    return () => {
      offVault();
      offConfig();
      revealedById = {};
      importCsvText = '';
      importPreview = null;
      if (copyTimer) {
        clearTimeout(copyTimer);
        copyTimer = null;
      }
    };
  });

  // Load audit entries when switching to Audit tab.
  $effect(() => {
    if (activeTab === 'audit') {
      void refreshAudit();
    }
  });

  // 1-second ticker for live TOTP codes; triggers rollover fetches when codes expire.
  $effect(() => {
    const ids = visibleAuthCodeIds;
    if (ids.length === 0) return;

    for (const id of ids) {
      const existing = liveCodes[id];
      if (!existing || (!existing.error && remainingSecondsFor(existing, Date.now()) <= 0)) {
        void fetchLiveCode(id);
      }
    }

    const interval = setInterval(() => {
      const t = Date.now();
      nowMs = t;
      for (const id of visibleAuthCodeIds) {
        const entry = liveCodes[id];
        if (!entry) {
          void fetchLiveCode(id);
          continue;
        }
        if (entry.error) continue;
        if (remainingSecondsFor(entry, t) <= 0) {
          void fetchLiveCode(id);
        }
      }
    }, 1000);

    return () => {
      clearInterval(interval);
    };
  });

  async function updateMCPToggle(patch: Partial<VaultMCPConfig>): Promise<void> {
    if (mcpBusy) return;
    mcpBusy = true;
    paneError = null;
    try {
      const nextCfg: VaultMCPConfig = {
        internalEnabled: patch.internalEnabled ?? mcpStatus.internalEnabled,
        externalEnabled: patch.externalEnabled ?? mcpStatus.externalEnabled,
        externalPort: patch.externalPort ?? (mcpStatus.externalPort || 18790),
        browserInternalEnabled: patch.browserInternalEnabled ?? mcpStatus.browserInternalEnabled,
        browserExternalEnabled: patch.browserExternalEnabled ?? mcpStatus.browserExternalEnabled,
      };
      mcpStatus = await client.updateVaultMCPConfig(nextCfg);
    } catch (err) {
      paneError = formatError(err);
      // Re-fetch actual status so toggles stay accurate on bind error.
      void client
        .getVaultMCPStatus()
        .then((st) => {
          mcpStatus = st;
        })
        .catch(() => {});
    } finally {
      mcpBusy = false;
    }
  }

  async function handleCopyExternalConfig(): Promise<void> {
    let statusToUse: VaultMCPStatus;
    try {
      statusToUse = await client.getVaultMCPStatus();
      mcpStatus = statusToUse;
    } catch (err) {
      paneError = formatError(err);
      return;
    }
    const snippet = buildExternalMCPConfigSnippet(statusToUse);
    await copyValue('ext-mcp-config', snippet, 'Copied External MCP JSON config');
  }

  function resetForm(kind: VaultCredentialKind): void {
    editingId = '';
    formKind = kind;
    formName = '';
    formScope = 'global';
    formEnvTag = '';
    formNotes = '';
    formEnvVar = '';
    formSecretValue = '';
    formShowSecret = false;
    formAutoInjectShell = false;
    formDomainsText = '';
    formUsername = '';
    formPassword = '';
    formShowPassword = false;
    formLinkedAuthCodeId = '';
    formAllowAgentRead = false;
    formOtpUri = '';
    formIssuer = '';
    formAccount = '';
    formSeed = '';
    formShowSeed = false;
    formDigits = '6';
    formPeriod = '30';
    formAlgorithm = 'SHA1';
    formSshPrivateKey = '';
    formShowSshPrivateKey = false;
    formSshPassphrase = '';
    formShowSshPassphrase = false;
    formSshPublicKey = '';
    formAllowedHostsText = '';
    formError = null;
  }

  function openAddForm(kind?: VaultCredentialKind): void {
    const initialKind: VaultCredentialKind =
      kind ??
      (activeTab === 'secret' ||
      activeTab === 'password' ||
      activeTab === 'auth_code' ||
      activeTab === 'ssh_key'
        ? activeTab
        : 'secret');
    if (importOpen) {
      closeImportPanel();
    }
    resetForm(initialKind);
    formOpen = true;
  }

  function closeImportPanel(): void {
    importOpen = false;
    importCsvText = '';
    importFileName = '';
    importFilePath = '';
    importDeleteSource = false;
    importPreview = null;
    importError = null;
    importPreviewBusy = false;
    importSubmitBusy = false;
    browserLaunchNotice = null;
    dotEnvText = '';
    dotEnvFileName = '';
    dotEnvFilePath = '';
    dotEnvPreview = null;
    selectedDotEnvKeys = {};
    dotEnvError = null;
    dotEnvPreviewBusy = false;
    dotEnvSubmitBusy = false;
  }

  function openImportPanel(mode: VaultImportMode = 'browser'): void {
    if (importOpen && importMode === mode) {
      closeImportPanel();
      return;
    }
    formOpen = false;
    formError = null;
    importMode = mode;
    importError = null;
    dotEnvError = null;
    if (!importOpen) {
      importScope = 'global';
      importDuplicateMode = 'skip';
      importAllowAgentRead = false;
      importDeleteSource = false;
      importPreview = null;
      dotEnvScope = activeWorkspaceId || 'global';
      dotEnvTag = '';
      dotEnvDuplicateMode = 'skip';
      dotEnvAutoInjectShell = true;
      dotEnvPreview = null;
      selectedDotEnvKeys = {};
      importOpen = true;
    }
    if (mode === 'browser') {
      void refreshBrowserImportSources();
    } else {
      void scanWorkspaceDotEnvs();
    }
  }

  async function refreshBrowserImportSources(): Promise<void> {
    if (browserScanBusy) return;
    browserScanBusy = true;
    try {
      const [browsers, exportsFound] = await Promise.all([
        client.detectBrowsers().catch(() => [] as DetectedBrowser[]),
        client.scanBrowserExports().catch(() => [] as DiscoveredBrowserCSV[]),
      ]);
      detectedBrowsers = browsers;
      discoveredCSVs = exportsFound;
    } finally {
      browserScanBusy = false;
    }
  }

  async function scanBrowserExportsOnly(): Promise<void> {
    if (browserScanBusy) return;
    browserScanBusy = true;
    try {
      discoveredCSVs = await client.scanBrowserExports().catch(() => [] as DiscoveredBrowserCSV[]);
    } finally {
      browserScanBusy = false;
    }
  }

  async function handleLaunchBrowserExport(browser: DetectedBrowser): Promise<void> {
    if (launchingBrowserId) return;
    launchingBrowserId = browser.id;
    importError = null;
    browserLaunchNotice = null;
    try {
      const res = await client.launchBrowserExport(browser.id);
      browserLaunchNotice = res.detail || browser.exportSteps;
      if (!res.launched && res.exportUrl) {
        await copyTextToClipboard(res.exportUrl);
        browserLaunchNotice = `${browserLaunchNotice} (Copied ${res.exportUrl} to clipboard)`;
      }
    } catch (err) {
      importError = formatError(err);
    } finally {
      launchingBrowserId = null;
    }
  }

  async function handleCopyBrowserExportUrl(browser: DetectedBrowser): Promise<void> {
    if (!browser.exportUrl) return;
    const ok = await copyTextToClipboard(browser.exportUrl);
    if (ok) {
      flashCopy(`browser-url:${browser.id}`);
      browserLaunchNotice = `Copied ${browser.exportUrl} — paste into ${browser.name}'s address bar, export CSV to Downloads, then return here.`;
    }
  }

  async function handleSelectDiscoveredCSV(csv: DiscoveredBrowserCSV): Promise<void> {
    if (importPreviewBusy || importSubmitBusy) return;
    importPreviewBusy = true;
    importError = null;
    importCsvText = '';
    importFilePath = csv.path;
    importFileName = csv.filename;
    try {
      importPreview = await client.previewBrowserImportFile(csv.path);
    } catch (err) {
      importPreview = null;
      importError = formatError(err);
    } finally {
      importPreviewBusy = false;
    }
  }

  function resolvePreviewImportFn(): ((csvText: string) => Promise<BrowserImportPreview>) | null {
    if (onPreviewBrowserImport) return onPreviewBrowserImport;
    const capable = client as unknown as BrowserImportClientCapable;
    return typeof capable.previewBrowserImport === 'function'
      ? (csvText: string) => capable.previewBrowserImport!(csvText)
      : null;
  }

  function resolveImportPasswordsFn(): ((req: BrowserImportRequest) => Promise<BrowserImportResult>) | null {
    if (onImportBrowserPasswords) return onImportBrowserPasswords;
    const capable = client as unknown as BrowserImportClientCapable;
    return typeof capable.importBrowserPasswords === 'function'
      ? (req: BrowserImportRequest) => capable.importBrowserPasswords!(req)
      : null;
  }

  async function loadBrowserCSVFile(file: File): Promise<void> {
    importError = null;
    if (file.size > MAX_IMPORT_CSV_BYTES) {
      importError = 'CSV file exceeds the 4 MiB limit.';
      return;
    }
    try {
      const text = await file.text();
      importFilePath = '';
      importDeleteSource = false;
      importFileName = file.name;
      importCsvText = text;
      importPreview = null;
      await handlePreviewBrowserImport();
    } catch (err) {
      importError = formatError(err);
    }
  }

  async function handleImportFileSelected(event: Event): Promise<void> {
    const input = event.currentTarget as HTMLInputElement | null;
    const file = input?.files?.[0];
    if (!file) return;
    try {
      await loadBrowserCSVFile(file);
    } finally {
      if (input) input.value = '';
    }
  }

  async function handleCsvDrop(event: DragEvent): Promise<void> {
    event.preventDefault();
    csvDropActive = false;
    if (importPreviewBusy || importSubmitBusy) return;
    const file = event.dataTransfer?.files?.[0];
    if (file) {
      await loadBrowserCSVFile(file);
    }
  }

  async function handlePreviewBrowserImport(): Promise<void> {
    if (importPreviewBusy) return;
    if (importFilePath && !importCsvText.trim()) {
      importPreviewBusy = true;
      importError = null;
      try {
        importPreview = await client.previewBrowserImportFile(importFilePath);
      } catch (err) {
        importPreview = null;
        importError = formatError(err);
      } finally {
        importPreviewBusy = false;
      }
      return;
    }
    if (!importCsvText.trim()) return;
    const previewFn = resolvePreviewImportFn();
    if (!previewFn) {
      importError = 'Browser password CSV preview is unavailable in this client.';
      return;
    }
    importPreviewBusy = true;
    importError = null;
    try {
      importPreview = await previewFn(importCsvText);
    } catch (err) {
      importPreview = null;
      importError = formatError(err);
    } finally {
      importPreviewBusy = false;
    }
  }

  async function handleRunBrowserImport(): Promise<void> {
    if (importSubmitBusy || (!importFilePath && !importCsvText.trim())) return;
    importSubmitBusy = true;
    importError = null;
    try {
      let res: BrowserImportResult;
      if (importFilePath && !importCsvText.trim()) {
        const req: BrowserFileImportRequest = {
          filePath: importFilePath,
          scope: importScope || 'global',
          duplicateMode: importDuplicateMode,
          allowAgentRead: importAllowAgentRead,
          deleteSourceAfterImport: importDeleteSource,
        };
        res = await client.importBrowserPasswordFile(req);
      } else {
        const importFn = resolveImportPasswordsFn();
        if (!importFn) {
          importError = 'Browser password CSV import is unavailable in this client.';
          return;
        }
        res = await importFn({
          csvText: importCsvText,
          scope: importScope || 'global',
          duplicateMode: importDuplicateMode,
          allowAgentRead: importAllowAgentRead,
        });
      }
      const parts: string[] = [];
      if (res.imported > 0) parts.push(`${res.imported} imported`);
      if (res.updated > 0) parts.push(`${res.updated} updated`);
      if (res.authCodesImported > 0) parts.push(`${res.authCodesImported} 2FA linked`);
      if (res.skipped > 0) parts.push(`${res.skipped} skipped`);
      notice = `Browser import (${res.detectedFormat}): ${parts.join(', ') || 'no changes'}`;
      closeImportPanel();
      await refreshAll();
    } catch (err) {
      importError = formatError(err);
    } finally {
      importSubmitBusy = false;
    }
  }

  // --- .env Auto-Discovery & Import handlers ---

  async function scanWorkspaceDotEnvs(extraDirs: string[] = []): Promise<void> {
    if (dotEnvScanBusy) return;
    dotEnvScanBusy = true;
    dotEnvError = null;
    try {
      discoveredDotEnvs = await client.scanDotEnvFiles(extraDirs);
    } catch (err) {
      dotEnvError = formatError(err);
    } finally {
      dotEnvScanBusy = false;
    }
  }

  async function handleScanDotEnvFolder(): Promise<void> {
    try {
      const picked = (await client.pickFolder('Select folder to scan for .env files')).trim();
      if (!picked) return;
      await scanWorkspaceDotEnvs([picked]);
    } catch (err) {
      dotEnvError = formatError(err);
    }
  }

  function applyDotEnvPreviewSelection(preview: DotEnvImportPreview, mode: 'secrets' | 'all' | 'none'): void {
    const next: Record<string, boolean> = {};
    const hasAnySecret = preview.entries.some((e) => !e.empty && e.likelySecret);
    for (const e of preview.entries) {
      if (e.empty) continue;
      if (mode === 'all') {
        next[e.key] = true;
      } else if (mode === 'none') {
        next[e.key] = false;
      } else {
        next[e.key] = hasAnySecret ? e.likelySecret : true;
      }
    }
    selectedDotEnvKeys = next;
  }

  async function handleSelectDiscoveredDotEnv(file: DiscoveredDotEnvFile): Promise<void> {
    if (dotEnvPreviewBusy || dotEnvSubmitBusy) return;
    dotEnvPreviewBusy = true;
    dotEnvError = null;
    dotEnvText = '';
    dotEnvFilePath = file.path;
    dotEnvFileName = file.relPath || file.filename;
    if (file.workspaceId && workspaces.some((w) => w.id === file.workspaceId)) {
      dotEnvScope = file.workspaceId;
    }
    dotEnvTag = file.inferredEnvTag ?? '';
    try {
      const prev = await client.previewDotEnvFile(file.path);
      dotEnvPreview = prev;
      applyDotEnvPreviewSelection(prev, 'secrets');
    } catch (err) {
      dotEnvPreview = null;
      selectedDotEnvKeys = {};
      dotEnvError = formatError(err);
    } finally {
      dotEnvPreviewBusy = false;
    }
  }

  async function loadDotEnvFile(file: File): Promise<void> {
    dotEnvError = null;
    if (file.size > MAX_IMPORT_DOTENV_BYTES) {
      dotEnvError = '.env file exceeds the 1 MiB limit.';
      return;
    }
    try {
      const text = await file.text();
      dotEnvFilePath = '';
      dotEnvFileName = file.name;
      dotEnvText = text;
      dotEnvPreview = null;
      await handlePreviewDotEnvText();
    } catch (err) {
      dotEnvError = formatError(err);
    }
  }

  async function handleDotEnvFileSelected(event: Event): Promise<void> {
    const input = event.currentTarget as HTMLInputElement | null;
    const file = input?.files?.[0];
    if (!file) return;
    try {
      await loadDotEnvFile(file);
    } finally {
      if (input) input.value = '';
    }
  }

  async function handleDotEnvDrop(event: DragEvent): Promise<void> {
    event.preventDefault();
    dotEnvDropActive = false;
    if (dotEnvPreviewBusy || dotEnvSubmitBusy) return;
    const file = event.dataTransfer?.files?.[0];
    if (file) {
      await loadDotEnvFile(file);
    }
  }

  async function handlePreviewDotEnvText(): Promise<void> {
    if (dotEnvPreviewBusy) return;
    if (dotEnvFilePath && !dotEnvText.trim()) {
      dotEnvPreviewBusy = true;
      dotEnvError = null;
      try {
        const prev = await client.previewDotEnvFile(dotEnvFilePath);
        dotEnvPreview = prev;
        if (!dotEnvTag && prev.inferredEnvTag) {
          dotEnvTag = prev.inferredEnvTag;
        }
        applyDotEnvPreviewSelection(prev, 'secrets');
      } catch (err) {
        dotEnvPreview = null;
        selectedDotEnvKeys = {};
        dotEnvError = formatError(err);
      } finally {
        dotEnvPreviewBusy = false;
      }
      return;
    }
    if (!dotEnvText.trim()) return;
    dotEnvPreviewBusy = true;
    dotEnvError = null;
    try {
      const prev = await client.previewDotEnv(dotEnvText, dotEnvFileName || '.env');
      dotEnvPreview = prev;
      if (!dotEnvTag && prev.inferredEnvTag) {
        dotEnvTag = prev.inferredEnvTag;
      }
      applyDotEnvPreviewSelection(prev, 'secrets');
    } catch (err) {
      dotEnvPreview = null;
      selectedDotEnvKeys = {};
      dotEnvError = formatError(err);
    } finally {
      dotEnvPreviewBusy = false;
    }
  }

  async function handleRunDotEnvImport(): Promise<void> {
    if (dotEnvSubmitBusy || (!dotEnvFilePath && !dotEnvText.trim())) return;
    const selected = selectedDotEnvKeyList;
    if (dotEnvPreview && selected.length === 0) {
      dotEnvError = 'Select at least one variable to import.';
      return;
    }
    dotEnvSubmitBusy = true;
    dotEnvError = null;
    try {
      const req: DotEnvImportRequest = {
        ...(dotEnvFilePath && !dotEnvText.trim()
          ? { filePath: dotEnvFilePath }
          : { envText: dotEnvText, filenameHint: dotEnvFileName || '.env' }),
        scope: dotEnvScope || 'global',
        envTag: dotEnvTag || undefined,
        duplicateMode: dotEnvDuplicateMode,
        autoInjectShell: dotEnvAutoInjectShell,
        ...(selected.length > 0 ? { selectedKeys: selected } : { secretsOnly: true }),
      };
      const res: DotEnvImportResult = await client.importDotEnv(req);
      const parts: string[] = [];
      if (res.imported > 0) parts.push(`${res.imported} imported`);
      if (res.updated > 0) parts.push(`${res.updated} updated`);
      if (res.skipped > 0) parts.push(`${res.skipped} skipped`);
      notice = `.env import (${res.filename || '.env'}): ${parts.join(', ') || 'no changes'}`;
      closeImportPanel();
      await refreshAll();
    } catch (err) {
      dotEnvError = formatError(err);
    } finally {
      dotEnvSubmitBusy = false;
    }
  }

  function openEditForm(cred: VaultCredentialSummary): void {
    resetForm(cred.kind);
    editingId = cred.id;
    formName = cred.name;
    formScope = cred.scope || 'global';
    formEnvTag = cred.envTag ?? '';
    formNotes = cred.notes ?? '';
    formEnvVar = cred.envVar ?? '';
    formAutoInjectShell = Boolean(cred.autoInjectShell);
    formDomainsText = (cred.domains ?? []).join(', ');
    formUsername = cred.username ?? '';
    formLinkedAuthCodeId = cred.linkedAuthCodeId ?? '';
    formAllowAgentRead = Boolean(cred.allowAgentRead);
    formIssuer = cred.issuer ?? '';
    formAccount = cred.account ?? '';
    formDigits = String(cred.digits || 6);
    formPeriod = String(cred.period || 30);
    formAlgorithm = cred.algorithm || 'SHA1';
    formSshPublicKey = cred.sshPublicKey ?? '';
    formAllowedHostsText = (cred.allowedHosts ?? []).join(', ');
    formOpen = true;
  }

  async function handleImportOTPAuthURI(rawUri?: string): Promise<void> {
    const uri = (rawUri ?? formOtpUri).trim();
    if (!uri || formOtpBusy) return;
    formOtpBusy = true;
    formError = null;
    try {
      const parsed = await client.parseOTPAuthURI(uri);
      formIssuer = parsed.issuer || formIssuer;
      formAccount = parsed.account || formAccount;
      formSeed = parsed.seed || formSeed;
      if (parsed.digits === 6 || parsed.digits === 8) {
        formDigits = String(parsed.digits);
      }
      if (parsed.period > 0) {
        formPeriod = String(parsed.period);
      }
      if (parsed.algorithm) {
        formAlgorithm = parsed.algorithm.toUpperCase();
      }
      if (!formName.trim()) {
        const autoName = [parsed.issuer, parsed.account].filter(Boolean).join(' · ');
        if (autoName) formName = autoName;
      }
      formOtpUri = '';
      notice = 'Imported otpauth:// parameters';
    } catch (err) {
      formError = formatError(err);
    } finally {
      formOtpBusy = false;
    }
  }

  async function handleSaveForm(event: Event): Promise<void> {
    event.preventDefault();
    if (formBusy) return;
    formBusy = true;
    formError = null;
    try {
      const payload: VaultCredentialInput = {
        ...(editingId ? { id: editingId } : {}),
        name: formName.trim(),
        kind: formKind,
        scope: formScope || 'global',
        envTag: formEnvTag || undefined,
        notes: formNotes.trim() || undefined,
      };

      if (formKind === 'secret') {
        payload.envVar = formEnvVar.trim();
        payload.autoInjectShell = formAutoInjectShell;
        if (formSecretValue.length > 0) {
          payload.value = formSecretValue;
        }
      } else if (formKind === 'password') {
        payload.domains = parseDomainInput(formDomainsText);
        payload.username = formUsername.trim();
        payload.linkedAuthCodeId = formLinkedAuthCodeId || undefined;
        payload.allowAgentRead = formAllowAgentRead;
        if (formPassword.length > 0) {
          payload.password = formPassword;
        }
      } else if (formKind === 'ssh_key') {
        payload.username = formUsername.trim() || undefined;
        payload.allowedHosts = parseDomainInput(formAllowedHostsText);
        if (formSshPublicKey.trim().length > 0) {
          payload.sshPublicKey = formSshPublicKey.trim();
        }
        if (formSshPrivateKey.trim().length > 0) {
          payload.sshPrivateKey = formSshPrivateKey.trim();
        }
        if (formSshPassphrase.length > 0) {
          payload.sshPassphrase = formSshPassphrase;
        }
      } else {
        payload.issuer = formIssuer.trim();
        payload.account = formAccount.trim();
        payload.domains = parseDomainInput(formDomainsText);
        const digitsNum = Number.parseInt(formDigits, 10);
        const periodNum = Number.parseInt(formPeriod, 10);
        payload.digits = digitsNum === 8 ? 8 : 6;
        payload.period = Number.isFinite(periodNum) && periodNum > 0 ? periodNum : 30;
        payload.algorithm = formAlgorithm || 'SHA1';
        if (formSeed.trim().length > 0) {
          payload.seed = formSeed.trim();
        }
      }

      const saved = await client.saveCredential(payload);
      // Drop any cached reveal or stale TOTP code for this credential.
      if (saved.id in revealedById) {
        const nextRevealed = { ...revealedById };
        delete nextRevealed[saved.id];
        revealedById = nextRevealed;
      }
      if (saved.kind === 'auth_code') {
        const nextCodes = { ...liveCodes };
        delete nextCodes[saved.id];
        liveCodes = nextCodes;
      }

      formOpen = false;
      notice = editingId ? `Updated "${saved.name}"` : `Saved "${saved.name}"`;
      await refreshAll();
      if (saved.kind === 'auth_code') {
        void fetchLiveCode(saved.id);
      }
    } catch (err) {
      formError = formatError(err);
    } finally {
      formBusy = false;
    }
  }

  async function handleToggleReveal(cred: VaultCredentialSummary): Promise<void> {
    if (cred.id in revealedById) {
      const next = { ...revealedById };
      delete next[cred.id];
      revealedById = next;
      return;
    }
    revealingId = cred.id;
    paneError = null;
    try {
      const detail = await client.revealCredential(cred.id);
      revealedById = { ...revealedById, [cred.id]: detail };
    } catch (err) {
      paneError = formatError(err);
    } finally {
      revealingId = null;
    }
  }

  async function handleCopyCredentialSecret(cred: VaultCredentialSummary): Promise<void> {
    paneError = null;
    try {
      const detail = revealedById[cred.id] ?? (await client.revealCredential(cred.id));
      const secretText =
        cred.kind === 'secret'
          ? (detail.value ?? '')
          : cred.kind === 'password'
            ? (detail.password ?? '')
            : cred.kind === 'ssh_key'
              ? (detail.sshPrivateKey ?? '')
              : (detail.seed ?? '');
      if (!secretText) {
        paneError = 'No secret material stored on this credential.';
        return;
      }
      const label =
        cred.kind === 'secret'
          ? `Copied ${cred.envVar || cred.name}`
          : cred.kind === 'password'
            ? `Copied password for ${cred.name}`
            : cred.kind === 'ssh_key'
              ? `Copied SSH private key for ${cred.name}`
              : `Copied TOTP seed for ${cred.name}`;
      await copyValue(`secret:${cred.id}`, secretText, label);
    } catch (err) {
      paneError = formatError(err);
    }
  }

  async function handleDelete(cred: VaultCredentialSummary): Promise<void> {
    deletingId = cred.id;
    paneError = null;
    try {
      await client.deleteCredential(cred.id);
      confirmDeleteId = null;
      if (cred.id in revealedById) {
        const next = { ...revealedById };
        delete next[cred.id];
        revealedById = next;
      }
      if (cred.id in liveCodes) {
        const nextCodes = { ...liveCodes };
        delete nextCodes[cred.id];
        liveCodes = nextCodes;
      }
      if (editingId === cred.id) {
        formOpen = false;
      }
      notice = `Deleted "${cred.name}"`;
      await refreshAll();
    } catch (err) {
      paneError = formatError(err);
    } finally {
      deletingId = null;
    }
  }
</script>

<div class="vault-pane" class:embedded>
  <!-- Header -->
  <header class="vault-header">
    <div class="vault-head-left">
      <span class="vault-title">[VAULT]</span>
      <span class="vault-counts">
        {counts.secrets} {counts.secrets === 1 ? 'secret' : 'secrets'} · {counts.passwords} {counts.passwords === 1 ? 'password' : 'passwords'} · {counts.authCodes} {counts.authCodes === 1 ? 'auth code' : 'auth codes'} · {counts.sshKeys} {counts.sshKeys === 1 ? 'SSH key' : 'SSH keys'}
      </span>
      {#if vaultStatus.storageBackend}
        <span class="pill pill-backend" title="Master key storage backend">
          {vaultStatus.storageBackend}
        </span>
      {/if}
    </div>
    <div class="vault-head-actions">
      <button type="button" class="btn-primary" onclick={() => openAddForm()}>
        + Add Credential
      </button>
      <button
        type="button"
        class:btn-primary={importOpen}
        title="Import browser passwords (Chrome, Edge, Opera, Firefox, Brave, Vivaldi, Safari, 1Password, Bitwarden)"
        onclick={() => openImportPanel('browser')}
      >
        {importOpen && importMode === 'browser' ? 'Close Import' : '↑ Import Browser Passwords'}
      </button>
      <button
        type="button"
        title="Auto-discover and import secrets from workspace .env files"
        onclick={() => openImportPanel('dotenv')}
      >
        {importOpen && importMode === 'dotenv' ? 'Close .env' : '↑ Import .env'}
      </button>
      <button type="button" disabled={loading} onclick={() => void refreshAll()}>
        {loading ? 'Loading…' : '↻ Refresh'}
      </button>
      {#if onOpenSettings}
        <button type="button" title="Configure MCP servers in Settings" onclick={onOpenSettings}>
          MCP Settings
        </button>
      {/if}
    </div>
  </header>

  <!-- Live MCP Status Strip -->
  <div class="mcp-strip" aria-label="Vault MCP status">
    <div class="mcp-strip-group">
      <span class="strip-label">apexcode-vault MCP</span>
      <button
        type="button"
        class="toggle-chip"
        class:on={mcpStatus.internalEnabled}
        disabled={mcpBusy}
        title="Inject apexcode-vault MCP into ApexCode ACP sessions"
        onclick={() => void updateMCPToggle({ internalEnabled: !mcpStatus.internalEnabled })}
      >
        <span class="status-dot" class:ok={mcpStatus.internalEnabled}></span>
        Internal MCP: {mcpStatus.internalEnabled ? 'ON' : 'OFF'}
      </button>

      <button
        type="button"
        class="toggle-chip"
        class:on={mcpStatus.externalEnabled}
        disabled={mcpBusy}
        title="Expose Streamable HTTP MCP on localhost for external clients"
        onclick={() => void updateMCPToggle({ externalEnabled: !mcpStatus.externalEnabled })}
      >
        <span
          class="status-dot"
          class:ok={mcpStatus.externalRunning}
          class:err={mcpStatus.externalEnabled && Boolean(mcpStatus.externalError)}
        ></span>
        External MCP: {mcpStatus.externalEnabled ? 'ON' : 'OFF'}
      </button>

      {#if mcpStatus.externalRunning}
        <span class="endpoint-pill" title="External Streamable HTTP MCP endpoint">
          {mcpStatus.externalUrl || `http://127.0.0.1:${mcpStatus.externalPort}/mcp`}
        </span>
        <button
          type="button"
          class="small-btn"
          onclick={() => void handleCopyExternalConfig()}
        >
          {copiedKey === 'ext-mcp-config' ? 'Copied ✓' : 'Copy External MCP Config'}
        </button>
      {/if}
    </div>

    {#if mcpStatus.externalError}
      <div class="strip-err">[err] {mcpStatus.externalError}</div>
    {/if}
  </div>

  <!-- Filter Tabs & Search -->
  <div class="filter-bar">
    <div class="filter-tabs" role="tablist" aria-label="Vault sections">
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'all'}
        class="filter-tab"
        class:selected={activeTab === 'all'}
        onclick={() => (activeTab = 'all')}
      >
        All ({counts.total})
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'secret'}
        class="filter-tab"
        class:selected={activeTab === 'secret'}
        onclick={() => (activeTab = 'secret')}
      >
        Secrets (Env) ({counts.secrets})
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'password'}
        class="filter-tab"
        class:selected={activeTab === 'password'}
        onclick={() => (activeTab = 'password')}
      >
        Passwords (Web) ({counts.passwords})
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'auth_code'}
        class="filter-tab"
        class:selected={activeTab === 'auth_code'}
        onclick={() => (activeTab = 'auth_code')}
      >
        Auth Codes (2FA) ({counts.authCodes})
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'ssh_key'}
        class="filter-tab"
        class:selected={activeTab === 'ssh_key'}
        onclick={() => (activeTab = 'ssh_key')}
      >
        SSH Keys ({counts.sshKeys})
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'audit'}
        class="filter-tab"
        class:selected={activeTab === 'audit'}
        onclick={() => (activeTab = 'audit')}
      >
        Audit Log
      </button>
    </div>

    {#if activeTab !== 'audit'}
      <input
        type="search"
        class="search-input"
        bind:value={searchQuery}
        placeholder="Filter by name, env var, domain, host, issuer…"
        aria-label="Filter credentials"
      />
    {/if}
  </div>

  {#if paneError}
    <div class="banner banner-err" role="alert">
      <span>[err] {paneError}</span>
      <button type="button" class="banner-dismiss" onclick={() => (paneError = null)}>×</button>
    </div>
  {/if}
  {#if notice}
    <div class="banner banner-ok" role="status">
      <span>✓ {notice}</span>
      <button type="button" class="banner-dismiss" onclick={() => (notice = null)}>×</button>
    </div>
  {/if}

  <!-- Scrollable Main Body -->
  <div class="vault-body">
    <!-- Unified Browser Passwords & .env Auto-Import Panel -->
    {#if importOpen}
      <section
        class="cred-form import-panel"
        aria-label={importMode === 'browser' ? 'Import browser passwords from CSV' : 'Import secrets from .env'}
      >
        <div class="form-head">
          <div class="import-head-left">
            <span class="form-title">
              {importMode === 'browser' ? 'IMPORT BROWSER PASSWORDS' : 'IMPORT .ENV SECRETS'}
            </span>
            <div class="kind-switcher" role="tablist" aria-label="Import source">
              <button
                type="button"
                role="tab"
                aria-selected={importMode === 'browser'}
                class="kind-btn"
                class:selected={importMode === 'browser'}
                onclick={() => openImportPanel('browser')}
              >
                Browser Passwords
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={importMode === 'dotenv'}
                class="kind-btn"
                class:selected={importMode === 'dotenv'}
                onclick={() => openImportPanel('dotenv')}
              >
                .env Files
              </button>
            </div>
          </div>
          <div class="import-head-right">
            {#if importMode === 'browser' && importPreview?.detectedFormat}
              <span class="pill pill-accent">format: {importPreview.detectedFormat}</span>
            {:else if importMode === 'dotenv' && dotEnvPreview?.inferredEnvTag}
              <span class="pill pill-accent">env: {dotEnvPreview.inferredEnvTag}</span>
            {/if}
            <button
              type="button"
              class="small-btn"
              disabled={importSubmitBusy || dotEnvSubmitBusy}
              onclick={() => closeImportPanel()}
            >
              Close
            </button>
          </div>
        </div>

        {#if importMode === 'browser'}
          <p class="import-instructions">
            Modern browsers protect saved logins with OS/App-Bound Encryption. Pick an installed browser below to open its official export page — ApexCode automatically detects new CSV exports in <strong>Downloads</strong> or <strong>Desktop</strong> when you switch back, encrypts them locally with AES-256-GCM, and can securely delete the temporary CSV.
          </p>

          {#if importError}
            <div class="banner banner-err" role="alert">
              <span>[err] {importError}</span>
            </div>
          {/if}
          {#if browserLaunchNotice}
            <div class="banner banner-ok" role="status">
              <span>{browserLaunchNotice}</span>
              <button type="button" class="banner-dismiss" onclick={() => (browserLaunchNotice = null)}>×</button>
            </div>
          {/if}

          <!-- Detected Installed Browsers -->
          <div class="auto-box">
            <div class="auto-box-head">
              <span class="auto-box-title">
                DETECTED BROWSERS ({installedBrowsers.length} installed)
              </span>
              <div class="auto-box-actions">
                {#if otherBrowsers.length > 0}
                  <button
                    type="button"
                    class="tiny-btn"
                    onclick={() => (showUninstalledBrowsers = !showUninstalledBrowsers)}
                  >
                    {showUninstalledBrowsers ? 'Hide not installed' : `+ ${otherBrowsers.length} more`}
                  </button>
                {/if}
                <button
                  type="button"
                  class="tiny-btn"
                  disabled={browserScanBusy}
                  onclick={() => void refreshBrowserImportSources()}
                >
                  {browserScanBusy ? 'Scanning…' : '↻ Rescan'}
                </button>
              </div>
            </div>

            <div class="browser-grid">
              {#each (showUninstalledBrowsers ? detectedBrowsers : installedBrowsers) as browser (browser.id)}
                <div class="browser-card" class:not-installed={!browser.installed}>
                  <div class="browser-card-top">
                    <span class="browser-name">{browser.name}</span>
                    <span class="pill" class:pill-ok={browser.installed} class:pill-muted={!browser.installed}>
                      {browser.installed ? 'installed' : 'not found'}
                    </span>
                  </div>
                  <div class="browser-steps">{browser.exportSteps}</div>
                  <div class="browser-card-actions">
                    {#if browser.canLaunchExport}
                      <button
                        type="button"
                        class="small-btn btn-primary"
                        disabled={launchingBrowserId === browser.id}
                        onclick={() => void handleLaunchBrowserExport(browser)}
                      >
                        {launchingBrowserId === browser.id ? 'Opening…' : '↗ Open Export Page'}
                      </button>
                    {/if}
                    {#if browser.exportUrl}
                      <button
                        type="button"
                        class="small-btn"
                        onclick={() => void handleCopyBrowserExportUrl(browser)}
                      >
                        {copiedKey === `browser-url:${browser.id}` ? 'Copied ✓' : 'Copy URL'}
                      </button>
                    {/if}
                  </div>
                </div>
              {/each}
            </div>
          </div>

          <!-- Auto-Discovered Export CSVs in Downloads / Desktop -->
          <div class="auto-box">
            <div class="auto-box-head">
              <span class="auto-box-title">
                AUTO-DETECTED EXPORTS IN DOWNLOADS / DESKTOP ({discoveredCSVs.length})
              </span>
              <button
                type="button"
                class="tiny-btn"
                disabled={browserScanBusy}
                onclick={() => void scanBrowserExportsOnly()}
              >
                {browserScanBusy ? 'Scanning…' : '↻ Scan Downloads'}
              </button>
            </div>
            {#if discoveredCSVs.length === 0}
              <div class="auto-empty">
                No browser password CSV exports found in Downloads or Desktop yet. Export from your browser above and return here (auto-rescans on focus), or choose a CSV file below.
              </div>
            {:else}
              <div class="discovered-list">
                {#each discoveredCSVs as item (item.path)}
                  <div class="discovered-row" class:selected={importFilePath === item.path}>
                    <div class="discovered-main">
                      <span class="discovered-name">{item.filename}</span>
                      <span class="pill pill-accent">{item.browserHint}</span>
                      <span class="pill pill-muted">{item.dirLabel}</span>
                      <span class="pill pill-ok">{item.validRows} logins</span>
                      {#if item.duplicateCount > 0}
                        <span class="pill pill-warn">{item.duplicateCount} existing</span>
                      {/if}
                    </div>
                    <button
                      type="button"
                      class="small-btn btn-primary"
                      disabled={importPreviewBusy || importSubmitBusy}
                      onclick={() => void handleSelectDiscoveredCSV(item)}
                    >
                      {importFilePath === item.path ? 'Loaded ✓' : 'Preview & Import'}
                    </button>
                  </div>
                {/each}
              </div>
            {/if}
          </div>

          <!-- Custom Styled TUI CSV Picker & Dropzone (no OS default file input button) -->
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <div
            class="tui-file-dropzone"
            class:drop-active={csvDropActive}
            ondragover={(e) => {
              e.preventDefault();
              csvDropActive = true;
            }}
            ondragleave={() => (csvDropActive = false)}
            ondrop={(e) => void handleCsvDrop(e)}
          >
            <input
              bind:this={csvFileInputEl}
              class="file-input-hidden"
              type="file"
              accept=".csv,text/csv"
              tabindex="-1"
              aria-hidden="true"
              disabled={importPreviewBusy || importSubmitBusy}
              onchange={(e) => void handleImportFileSelected(e)}
            />
            <button
              type="button"
              class="tui-file-btn"
              disabled={importPreviewBusy || importSubmitBusy}
              onclick={() => csvFileInputEl?.click()}
            >
              ↑ Choose CSV File…
            </button>
            {#if importFileName}
              <span class="pill pill-domain">{importFileName}</span>
            {:else}
              <span class="dropzone-hint">or drag &amp; drop an exported .csv file here</span>
            {/if}
            {#if importFileName || importCsvText || importFilePath}
              <button
                type="button"
                class="small-btn"
                disabled={importPreviewBusy || importSubmitBusy}
                onclick={() => {
                  importCsvText = '';
                  importFileName = '';
                  importFilePath = '';
                  importDeleteSource = false;
                  importPreview = null;
                  importError = null;
                }}
              >
                Clear
              </button>
            {/if}
          </div>

          <label class="field">
            <span>Or paste exported CSV text</span>
            <textarea
              rows="3"
              class="pem-textarea"
              bind:value={importCsvText}
              placeholder="name,url,username,password,note"
              disabled={importSubmitBusy}
              spellcheck="false"
              oninput={() => {
                importFilePath = '';
                importDeleteSource = false;
                importPreview = null;
              }}
            ></textarea>
          </label>

          <div class="form-grid-2">
            <div class="field">
              <span>Scope</span>
              <ApexSelect
                value={importScope}
                options={scopeSelectOptions}
                ariaLabel="Import credential scope"
                onChange={(val) => (importScope = val || 'global')}
              />
            </div>
            <div class="field">
              <span>Duplicate Logins</span>
              <ApexSelect
                value={importDuplicateMode}
                options={DUPLICATE_MODE_OPTIONS}
                ariaLabel="Duplicate login handling"
                onChange={(val) => (importDuplicateMode = val === 'update' ? 'update' : 'skip')}
              />
            </div>
          </div>

          <label class="check-row">
            <input type="checkbox" bind:checked={importAllowAgentRead} disabled={importSubmitBusy} />
            <span>
              <strong>Allow direct agent read</strong>
              <span class="check-hint">Default OFF: blind browser autofill works without exposing plaintext passwords to agents.</span>
            </span>
          </label>

          {#if importFilePath}
            <label class="check-row">
              <input type="checkbox" bind:checked={importDeleteSource} disabled={importSubmitBusy} />
              <span>
                <strong>Securely delete CSV export file after import</strong>
                <span class="check-hint">Overwrites and removes <code>{importFileName}</code> from disk once encrypted into the Vault.</span>
              </span>
            </label>
          {/if}

          {#if importPreview}
            <div class="import-preview-box">
              <div class="import-summary-row">
                <span class="pill pill-ok">{importPreview.validRows} valid</span>
                {#if importPreview.duplicateCount > 0}
                  <span class="pill pill-warn">{importPreview.duplicateCount} duplicates</span>
                {/if}
                {#if importPreview.skippedCount > 0}
                  <span class="pill pill-muted">{importPreview.skippedCount} skipped</span>
                {/if}
                <span class="import-total-note">
                  {importPreview.totalRows} total {importPreview.totalRows === 1 ? 'row' : 'rows'} · passwords masked
                </span>
              </div>

              {#if importPreview.entries.length > 0}
                <div class="audit-table-wrap import-table-wrap">
                  <table class="audit-table">
                    <thead>
                      <tr>
                        <th>Row</th>
                        <th>Name</th>
                        <th>Domains</th>
                        <th>Username</th>
                        <th>2FA</th>
                        <th>Status</th>
                      </tr>
                    </thead>
                    <tbody>
                      {#each importPreview.entries.slice(0, 100) as entry (`${entry.row}:${entry.name}`)}
                        <tr>
                          <td class="col-time">#{entry.row}</td>
                          <td>{entry.name}</td>
                          <td>{entry.domains.join(', ')}</td>
                          <td class="col-caller">{entry.username || '—'}</td>
                          <td>{entry.hasTOTP ? 'TOTP' : '—'}</td>
                          <td>
                            {#if entry.duplicate}
                              <span class="pill pill-warn">
                                {importDuplicateMode === 'update' ? 'update' : 'duplicate'}
                              </span>
                            {:else}
                              <span class="pill pill-ok">new</span>
                            {/if}
                          </td>
                        </tr>
                      {/each}
                    </tbody>
                  </table>
                </div>
                {#if importPreview.entries.length > 100}
                  <div class="import-total-note">
                    Showing first 100 of {importPreview.entries.length} valid entries.
                  </div>
                {/if}
              {/if}

              {#if importPreview.warnings && importPreview.warnings.length > 0}
                <ul class="import-warnings">
                  {#each importPreview.warnings.slice(0, 8) as warn, wi (wi)}
                    <li>{warn}</li>
                  {/each}
                </ul>
              {/if}
            </div>
          {/if}

          <div class="form-actions">
            <button
              type="button"
              disabled={importSubmitBusy}
              onclick={() => closeImportPanel()}
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={importPreviewBusy || importSubmitBusy || (!importFilePath && !importCsvText.trim())}
              onclick={() => void handlePreviewBrowserImport()}
            >
              {importPreviewBusy ? 'Scanning…' : 'Preview CSV'}
            </button>
            <button
              type="button"
              class="btn-primary"
              disabled={
                importSubmitBusy ||
                importPreviewBusy ||
                (!importFilePath && !importCsvText.trim()) ||
                (importPreview !== null && importPreview.validRows === 0)
              }
              onclick={() => void handleRunBrowserImport()}
            >
              {importSubmitBusy
                ? 'Importing…'
                : importPreview
                  ? `Import ${importDuplicateMode === 'update' ? importPreview.validRows : Math.max(0, importPreview.validRows - importPreview.duplicateCount)} Password(s)`
                  : 'Import Passwords'}
            </button>
          </div>
        {:else}
          <!-- Automatic .env Discovery & Import Tab -->
          <p class="import-instructions">
            Automatically discover <code>.env</code>, <code>.env.local</code>, <code>.env.development</code>, <code>.env.staging</code>, and <code>.env.production</code> files across your workspaces, preview variable names with all values masked, and import secrets directly into the encrypted Vault.
          </p>

          {#if dotEnvError}
            <div class="banner banner-err" role="alert">
              <span>[err] {dotEnvError}</span>
            </div>
          {/if}

          <div class="auto-box">
            <div class="auto-box-head">
              <span class="auto-box-title">
                DISCOVERED WORKSPACE .ENV FILES ({discoveredDotEnvs.length})
              </span>
              <div class="auto-box-actions">
                <button
                  type="button"
                  class="tiny-btn"
                  disabled={dotEnvScanBusy}
                  onclick={() => void handleScanDotEnvFolder()}
                >
                  + Scan Folder…
                </button>
                <button
                  type="button"
                  class="tiny-btn"
                  disabled={dotEnvScanBusy}
                  onclick={() => void scanWorkspaceDotEnvs()}
                >
                  {dotEnvScanBusy ? 'Scanning…' : '↻ Rescan'}
                </button>
              </div>
            </div>

            {#if discoveredDotEnvs.length === 0}
              <div class="auto-empty">
                No <code>.env</code> files detected in registered workspaces (example templates are skipped). Click <strong>+ Scan Folder…</strong>, choose a <code>.env</code> file below, or paste variables directly.
              </div>
            {:else}
              <div class="discovered-list">
                {#each discoveredDotEnvs as envFile (envFile.path)}
                  <div class="discovered-row" class:selected={dotEnvFilePath === envFile.path}>
                    <div class="discovered-main">
                      <span class="discovered-name" title={envFile.path}>{envFile.relPath}</span>
                      {#if envFile.workspaceName}
                        <span class="pill pill-domain">{envFile.workspaceName}</span>
                      {/if}
                      {#if envFile.inferredEnvTag}
                        <span class="pill pill-env env-{envFile.inferredEnvTag}">{envFile.inferredEnvTag}</span>
                      {/if}
                      <span class="pill pill-ok">{envFile.secretKeys} secrets</span>
                      <span class="pill pill-muted">{envFile.totalKeys} vars</span>
                      {#if envFile.duplicateCount > 0}
                        <span class="pill pill-warn">{envFile.duplicateCount} existing</span>
                      {/if}
                    </div>
                    <button
                      type="button"
                      class="small-btn btn-primary"
                      disabled={dotEnvPreviewBusy || dotEnvSubmitBusy}
                      onclick={() => void handleSelectDiscoveredDotEnv(envFile)}
                    >
                      {dotEnvFilePath === envFile.path ? 'Loaded ✓' : 'Preview & Select'}
                    </button>
                  </div>
                {/each}
              </div>
            {/if}
          </div>

          <!-- Custom Styled TUI .env File Picker & Dropzone -->
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <div
            class="tui-file-dropzone"
            class:drop-active={dotEnvDropActive}
            ondragover={(e) => {
              e.preventDefault();
              dotEnvDropActive = true;
            }}
            ondragleave={() => (dotEnvDropActive = false)}
            ondrop={(e) => void handleDotEnvDrop(e)}
          >
            <input
              bind:this={dotEnvFileInputEl}
              class="file-input-hidden"
              type="file"
              tabindex="-1"
              aria-hidden="true"
              disabled={dotEnvPreviewBusy || dotEnvSubmitBusy}
              onchange={(e) => void handleDotEnvFileSelected(e)}
            />
            <button
              type="button"
              class="tui-file-btn"
              disabled={dotEnvPreviewBusy || dotEnvSubmitBusy}
              onclick={() => dotEnvFileInputEl?.click()}
            >
              ↑ Choose .env File…
            </button>
            {#if dotEnvFileName}
              <span class="pill pill-domain">{dotEnvFileName}</span>
            {:else}
              <span class="dropzone-hint">or drag &amp; drop a .env file here</span>
            {/if}
            {#if dotEnvFileName || dotEnvText || dotEnvFilePath}
              <button
                type="button"
                class="small-btn"
                disabled={dotEnvPreviewBusy || dotEnvSubmitBusy}
                onclick={() => {
                  dotEnvText = '';
                  dotEnvFileName = '';
                  dotEnvFilePath = '';
                  dotEnvPreview = null;
                  selectedDotEnvKeys = {};
                  dotEnvError = null;
                }}
              >
                Clear
              </button>
            {/if}
          </div>

          <label class="field">
            <span>Or paste .env content</span>
            <textarea
              rows="3"
              class="pem-textarea"
              bind:value={dotEnvText}
              placeholder={"OPENAI_API_KEY=sk-...\nDATABASE_URL=postgres://..."}
              disabled={dotEnvSubmitBusy}
              spellcheck="false"
              oninput={() => {
                dotEnvFilePath = '';
                dotEnvPreview = null;
                selectedDotEnvKeys = {};
              }}
            ></textarea>
          </label>

          <div class="form-grid-3">
            <div class="field">
              <span>Scope</span>
              <ApexSelect
                value={dotEnvScope}
                options={scopeSelectOptions}
                ariaLabel=".env credential scope"
                onChange={(val) => (dotEnvScope = val || 'global')}
              />
            </div>
            <div class="field">
              <span>Environment Tag</span>
              <ApexSelect
                value={dotEnvTag}
                options={ENV_TAG_OPTIONS}
                ariaLabel=".env environment tag"
                onChange={(val) => (dotEnvTag = val)}
              />
            </div>
            <div class="field">
              <span>Duplicate Env Vars</span>
              <ApexSelect
                value={dotEnvDuplicateMode}
                options={DUPLICATE_MODE_OPTIONS}
                ariaLabel="Duplicate env var handling"
                onChange={(val) => (dotEnvDuplicateMode = val === 'update' ? 'update' : 'skip')}
              />
            </div>
          </div>

          <label class="check-row">
            <input type="checkbox" bind:checked={dotEnvAutoInjectShell} disabled={dotEnvSubmitBusy} />
            <span>
              <strong>Auto-inject into workspace shells</strong>
              <span class="check-hint">Makes imported secrets available to ACP agent processes running in the selected scope.</span>
            </span>
          </label>

          {#if dotEnvPreview}
            <div class="import-preview-box">
              <div class="import-summary-row">
                <span class="pill pill-ok">{selectedDotEnvKeyList.length} selected</span>
                <span class="pill pill-accent">{dotEnvPreview.secretKeys} likely secrets</span>
                <span class="pill pill-muted">{dotEnvPreview.validKeys} total vars</span>
                {#if dotEnvPreview.duplicateCount > 0}
                  <span class="pill pill-warn">{dotEnvPreview.duplicateCount} duplicates</span>
                {/if}
                <div class="selection-quick-btns">
                  <button
                    type="button"
                    class="tiny-btn"
                    onclick={() => dotEnvPreview && applyDotEnvPreviewSelection(dotEnvPreview, 'secrets')}
                  >
                    Secrets only
                  </button>
                  <button
                    type="button"
                    class="tiny-btn"
                    onclick={() => dotEnvPreview && applyDotEnvPreviewSelection(dotEnvPreview, 'all')}
                  >
                    Select all
                  </button>
                  <button
                    type="button"
                    class="tiny-btn"
                    onclick={() => dotEnvPreview && applyDotEnvPreviewSelection(dotEnvPreview, 'none')}
                  >
                    None
                  </button>
                </div>
              </div>

              {#if dotEnvPreview.entries.length > 0}
                <div class="audit-table-wrap import-table-wrap">
                  <table class="audit-table">
                    <thead>
                      <tr>
                        <th>Pick</th>
                        <th>Env Var</th>
                        <th>Type</th>
                        <th>Value</th>
                        <th>Status</th>
                      </tr>
                    </thead>
                    <tbody>
                      {#each dotEnvPreview.entries as entry (`${entry.line}:${entry.key}`)}
                        <tr>
                          <td>
                            <input
                              type="checkbox"
                              disabled={entry.empty || dotEnvSubmitBusy}
                              checked={Boolean(selectedDotEnvKeys[entry.key])}
                              aria-label={`Import ${entry.key}`}
                              onchange={(e) => {
                                selectedDotEnvKeys = {
                                  ...selectedDotEnvKeys,
                                  [entry.key]: (e.currentTarget as HTMLInputElement).checked,
                                };
                              }}
                            />
                          </td>
                          <td><code>{entry.key}</code></td>
                          <td>
                            {#if entry.likelySecret}
                              <span class="pill pill-accent">SECRET</span>
                            {:else}
                              <span class="pill pill-muted">config</span>
                            {/if}
                          </td>
                          <td class="col-time">
                            {entry.empty ? 'empty' : `•••••••• (${entry.valueLength} chars)`}
                          </td>
                          <td>
                            {#if entry.empty}
                              <span class="pill pill-muted">skipped</span>
                            {:else if entry.duplicate}
                              <span class="pill pill-warn">
                                {dotEnvDuplicateMode === 'update' ? 'update' : 'duplicate'}
                              </span>
                            {:else}
                              <span class="pill pill-ok">new</span>
                            {/if}
                          </td>
                        </tr>
                      {/each}
                    </tbody>
                  </table>
                </div>
              {/if}

              {#if dotEnvPreview.warnings && dotEnvPreview.warnings.length > 0}
                <ul class="import-warnings">
                  {#each dotEnvPreview.warnings.slice(0, 8) as warn, wi (wi)}
                    <li>{warn}</li>
                  {/each}
                </ul>
              {/if}
            </div>
          {/if}

          <div class="form-actions">
            <button
              type="button"
              disabled={dotEnvSubmitBusy}
              onclick={() => closeImportPanel()}
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={dotEnvPreviewBusy || dotEnvSubmitBusy || (!dotEnvFilePath && !dotEnvText.trim())}
              onclick={() => void handlePreviewDotEnvText()}
            >
              {dotEnvPreviewBusy ? 'Parsing…' : 'Preview .env'}
            </button>
            <button
              type="button"
              class="btn-primary"
              disabled={
                dotEnvSubmitBusy ||
                dotEnvPreviewBusy ||
                (!dotEnvFilePath && !dotEnvText.trim()) ||
                (dotEnvPreview !== null && selectedDotEnvKeyList.length === 0)
              }
              onclick={() => void handleRunDotEnvImport()}
            >
              {dotEnvSubmitBusy
                ? 'Importing…'
                : dotEnvPreview
                  ? `Import ${selectedDotEnvKeyList.length} Secret(s)`
                  : 'Import .env Secrets'}
            </button>
          </div>
        {/if}
      </section>
    {/if}

    <!-- Add / Edit Credential Drawer -->
    {#if formOpen}
      <form class="cred-form" onsubmit={handleSaveForm}>
        <div class="form-head">
          <span class="form-title">
            {editingId ? 'EDIT CREDENTIAL' : 'ADD CREDENTIAL'}
          </span>
          <div class="kind-switcher" role="radiogroup" aria-label="Credential kind">
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'secret'}
              class="kind-btn"
              class:selected={formKind === 'secret'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'secret')}
            >
              Secret (Env)
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'password'}
              class="kind-btn"
              class:selected={formKind === 'password'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'password')}
            >
              Password (Web)
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'auth_code'}
              class="kind-btn"
              class:selected={formKind === 'auth_code'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'auth_code')}
            >
              Auth Code (2FA)
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'ssh_key'}
              class="kind-btn"
              class:selected={formKind === 'ssh_key'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'ssh_key')}
            >
              SSH Key
            </button>
          </div>
        </div>

        {#if formError}
          <div class="banner banner-err" role="alert">
            <span>[err] {formError}</span>
          </div>
        {/if}

        <!-- Auth Code otpauth:// quick-import -->
        {#if formKind === 'auth_code'}
          <div class="otp-import-box">
            <label class="field">
              <span>Quick-import <code>otpauth://totp/...</code> URI</span>
              <div class="input-with-btn">
                <input
                  type="text"
                  bind:value={formOtpUri}
                  placeholder="Paste otpauth://totp/Issuer:user@example.com?secret=JBSWY3DPEHPK3PXP&issuer=Issuer"
                  onpaste={(e) => {
                    const pasted = e.clipboardData?.getData('text') ?? '';
                    if (pasted.trim().toLowerCase().startsWith('otpauth://')) {
                      e.preventDefault();
                      formOtpUri = pasted.trim();
                      void handleImportOTPAuthURI(pasted.trim());
                    }
                  }}
                />
                <button
                  type="button"
                  disabled={formOtpBusy || !formOtpUri.trim()}
                  onclick={() => void handleImportOTPAuthURI()}
                >
                  {formOtpBusy ? 'Parsing…' : 'Import URI'}
                </button>
              </div>
            </label>
          </div>
        {/if}

        <!-- Common Name / Scope / Env Tag -->
        <div class="form-grid-3">
          <label class="field">
            <span>Name *</span>
            <input
              type="text"
              bind:value={formName}
              placeholder={formKind === 'secret'
                ? 'e.g. Stripe Staging Key'
                : formKind === 'password'
                  ? 'e.g. GitHub Work'
                  : formKind === 'ssh_key'
                    ? 'e.g. Tart Ubuntu Dev Key'
                    : 'e.g. GitHub 2FA'}
              required
            />
          </label>
          <div class="field">
            <span>Scope</span>
            <ApexSelect
              value={formScope}
              options={scopeSelectOptions}
              ariaLabel="Credential scope"
              onChange={(val) => (formScope = val || 'global')}
            />
          </div>
          <div class="field">
            <span>Environment Tag</span>
            <ApexSelect
              value={formEnvTag}
              options={ENV_TAG_OPTIONS}
              ariaLabel="Environment tag"
              onChange={(val) => (formEnvTag = val)}
            />
          </div>
        </div>

        <!-- Kind-specific fields -->
        {#if formKind === 'secret'}
          <div class="form-grid-2">
            <label class="field">
              <span>Env Var *</span>
              <input
                type="text"
                bind:value={formEnvVar}
                placeholder="e.g. STRIPE_API_KEY"
                required
              />
            </label>
            <label class="field">
              <span>Secret Value {editingId ? '(blank keeps existing)' : '*'}</span>
              <div class="input-with-btn">
                <input
                  type={formShowSecret ? 'text' : 'password'}
                  bind:value={formSecretValue}
                  placeholder={editingId ? '•••••••• (unchanged)' : 'Enter secret value'}
                  required={!editingId}
                  autocomplete="off"
                />
                <button
                  type="button"
                  onclick={() => (formShowSecret = !formShowSecret)}
                >
                  {formShowSecret ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
          </div>

          <label class="check-row">
            <input type="checkbox" bind:checked={formAutoInjectShell} />
            <span>
              <strong>Auto-inject into workspace shells</strong>
              <span class="check-hint">Injects {formEnvVar.trim() || 'ENV_VAR'} into ACP agent processes in matching scope.</span>
            </span>
          </label>
        {:else if formKind === 'password'}
          <div class="form-grid-2">
            <label class="field">
              <span>Site Domains * (comma-separated)</span>
              <input
                type="text"
                bind:value={formDomainsText}
                placeholder="github.com, *.myapp.com"
                required
              />
            </label>
            <label class="field">
              <span>Username / Email</span>
              <input
                type="text"
                bind:value={formUsername}
                placeholder="user@example.com"
                autocomplete="off"
              />
            </label>
          </div>

          <div class="form-grid-2">
            <label class="field">
              <span>Password {editingId ? '(blank keeps existing)' : '*'}</span>
              <div class="input-with-btn">
                <input
                  type={formShowPassword ? 'text' : 'password'}
                  bind:value={formPassword}
                  placeholder={editingId ? '•••••••• (unchanged)' : 'Enter password'}
                  required={!editingId}
                  autocomplete="new-password"
                />
                <button
                  type="button"
                  onclick={() => (formShowPassword = !formShowPassword)}
                >
                  {formShowPassword ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
            <div class="field">
              <span>Linked Auth Code (optional)</span>
              <ApexSelect
                value={formLinkedAuthCodeId}
                options={linkedAuthCodeOptions}
                ariaLabel="Linked auth code"
                onChange={(val) => (formLinkedAuthCodeId = val)}
              />
            </div>
          </div>

          <label class="check-row">
            <input type="checkbox" bind:checked={formAllowAgentRead} />
            <span>
              <strong>Allow direct agent read</strong>
              <span class="check-hint">Default OFF: domain-checked blind browser fill only.</span>
            </span>
          </label>
        {:else if formKind === 'ssh_key'}
          <div class="form-grid-2">
            <label class="field">
              <span>SSH Username (optional)</span>
              <input
                type="text"
                bind:value={formUsername}
                placeholder="e.g. admin, ubuntu, dev"
                autocomplete="off"
              />
            </label>
            <label class="field">
              <span>Allowed Hosts / VMs (comma-separated, optional)</span>
              <input
                type="text"
                bind:value={formAllowedHostsText}
                placeholder="ubuntu-dev, 10.0.0.5, *.internal"
              />
            </label>
          </div>

          <label class="field">
            <span class="field-head-inline">
              <span>Private Key PEM {editingId ? '(blank keeps existing)' : '*'}</span>
              <button
                type="button"
                class="tiny-btn"
                onclick={() => (formShowSshPrivateKey = !formShowSshPrivateKey)}
              >
                {formShowSshPrivateKey ? 'Mask PEM' : 'Show PEM'}
              </button>
            </span>
            <textarea
              rows="5"
              class="pem-textarea"
              class:masked-pem={!formShowSshPrivateKey}
              bind:value={formSshPrivateKey}
              placeholder={editingId
                ? '•••••••• (leave blank to keep existing private key)'
                : '-----BEGIN OPENSSH PRIVATE KEY-----\n...\n-----END OPENSSH PRIVATE KEY-----'}
              required={!editingId}
              spellcheck="false"
              autocomplete="off"
            ></textarea>
          </label>

          <div class="form-grid-2">
            <label class="field">
              <span>Passphrase (optional)</span>
              <div class="input-with-btn">
                <input
                  type={formShowSshPassphrase ? 'text' : 'password'}
                  bind:value={formSshPassphrase}
                  placeholder={editingId ? '•••••••• (unchanged if blank)' : 'Optional key passphrase'}
                  autocomplete="new-password"
                />
                <button
                  type="button"
                  onclick={() => (formShowSshPassphrase = !formShowSshPassphrase)}
                >
                  {formShowSshPassphrase ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
            <label class="field">
              <span>Public Key (optional)</span>
              <input
                type="text"
                bind:value={formSshPublicKey}
                placeholder="ssh-ed25519 AAAA... user@host"
                spellcheck="false"
              />
            </label>
          </div>

          <div class="ssh-isolation-note">
            <strong>Host-Only Isolation:</strong> SSH keys are used exclusively by ApexCode's host-side environment transport (Tart / VM / Remote) and are never readable or executable by agents via MCP.
          </div>
        {:else}
          <div class="form-grid-2">
            <label class="field">
              <span>Issuer</span>
              <input type="text" bind:value={formIssuer} placeholder="e.g. GitHub, AWS, Cloudflare" />
            </label>
            <label class="field">
              <span>Account</span>
              <input type="text" bind:value={formAccount} placeholder="e.g. dev@example.com" />
            </label>
          </div>

          <div class="form-grid-2">
            <label class="field">
              <span>Base32 Seed {editingId ? '(blank keeps existing)' : '*'}</span>
              <div class="input-with-btn">
                <input
                  type={formShowSeed ? 'text' : 'password'}
                  bind:value={formSeed}
                  placeholder={editingId ? '•••••••• (unchanged)' : 'JBSWY3DPEHPK3PXP'}
                  required={!editingId}
                  autocomplete="off"
                />
                <button
                  type="button"
                  onclick={() => (formShowSeed = !formShowSeed)}
                >
                  {formShowSeed ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
            <label class="field">
              <span>Site Domains (comma-separated)</span>
              <input
                type="text"
                bind:value={formDomainsText}
                placeholder="github.com, *.example.com"
              />
            </label>
          </div>

          <div class="form-grid-3">
            <div class="field">
              <span>Digits</span>
              <ApexSelect
                value={formDigits}
                options={DIGITS_OPTIONS}
                ariaLabel="TOTP digits"
                onChange={(val) => (formDigits = val || '6')}
              />
            </div>
            <label class="field">
              <span>Period (seconds)</span>
              <input type="number" min="1" max="300" step="1" bind:value={formPeriod} />
            </label>
            <div class="field">
              <span>Algorithm</span>
              <ApexSelect
                value={formAlgorithm}
                options={ALGORITHM_OPTIONS}
                ariaLabel="TOTP algorithm"
                onChange={(val) => (formAlgorithm = val || 'SHA1')}
              />
            </div>
          </div>
        {/if}

        <label class="field">
          <span>Notes (optional)</span>
          <textarea
            rows="2"
            bind:value={formNotes}
            placeholder="Non-secret description for humans & agents"
          ></textarea>
        </label>

        <div class="form-actions">
          <button
            type="button"
            disabled={formBusy}
            onclick={() => {
              formOpen = false;
              formError = null;
            }}
          >
            Cancel
          </button>
          <button type="submit" class="btn-primary" disabled={formBusy}>
            {formBusy ? 'Saving…' : editingId ? 'Update Credential' : 'Save Credential'}
          </button>
        </div>
      </form>
    {/if}

    <!-- Audit Log Tab -->
    {#if activeTab === 'audit'}
      <section class="audit-section">
        <div class="audit-head">
          <span class="section-subtitle">
            VAULT AUDIT LOG ({auditEntries.length} recent {auditEntries.length === 1 ? 'entry' : 'entries'} · zero secret values stored)
          </span>
          <button type="button" class="small-btn" disabled={auditLoading} onclick={() => void refreshAudit()}>
            {auditLoading ? 'Refreshing…' : '↻ Refresh Audit'}
          </button>
        </div>

        {#if auditEntries.length === 0}
          <div class="empty-state">
            <div class="empty-title">No vault audit entries yet.</div>
            <div class="empty-sub">
              Every MCP tool invocation, reveal, password read/denial, and secret run is logged here.
            </div>
          </div>
        {:else}
          <div class="audit-table-wrap">
            <table class="audit-table">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Caller</th>
                  <th>Action</th>
                  <th>Credential</th>
                  <th>Target</th>
                  <th>Outcome</th>
                </tr>
              </thead>
              <tbody>
                {#each auditEntries as entry (entry.id || `${entry.timestamp}:${entry.action}:${entry.credentialId ?? ''}`)}
                  <tr>
                    <td class="col-time">{formatAuditTimestamp(entry.timestamp)}</td>
                    <td class="col-caller">{entry.caller || '—'}</td>
                    <td class="col-action"><code>{entry.action}</code></td>
                    <td class="col-cred">
                      {entry.credentialName || entry.credentialId || (entry.credentialIds?.join(', ') ?? '—')}
                      {#if entry.scrubbedCount && entry.scrubbedCount > 0}
                        <span class="pill pill-muted">{entry.scrubbedCount} scrubbed</span>
                      {/if}
                    </td>
                    <td class="col-target" title={entry.detail || entry.target || ''}>
                      <span class="truncate">{entry.target || entry.detail || '—'}</span>
                    </td>
                    <td class="col-outcome">
                      <span
                        class="outcome-badge"
                        class:outcome-ok={entry.outcome === 'ok'}
                        class:outcome-denied={entry.outcome === 'denied'}
                        class:outcome-error={entry.outcome !== 'ok' && entry.outcome !== 'denied'}
                      >
                        {entry.outcome}
                      </span>
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>
    {:else}
      <!-- Credential Cards List -->
      {#if filteredCredentials.length === 0}
        <div class="empty-state">
          {#if credentials.length === 0}
            <div class="empty-title">Vault is empty</div>
            <div class="empty-sub">
              Store API secrets (blind shell/HTTP injection), web passwords (domain-checked), and 2FA authenticators (live TOTP codes) encrypted locally with AES-256-GCM.
            </div>
            <div class="empty-actions">
              <button type="button" class="btn-primary" onclick={() => openAddForm('secret')}>
                + Add Secret
              </button>
              <button type="button" onclick={() => openAddForm('password')}>
                + Add Password
              </button>
              <button type="button" onclick={() => openAddForm('auth_code')}>
                + Add Auth Code (2FA)
              </button>
              <button type="button" onclick={() => openAddForm('ssh_key')}>
                + Add SSH Key
              </button>
              <button type="button" onclick={() => openImportPanel('browser')}>
                ↑ Import Browser Passwords
              </button>
              <button type="button" onclick={() => openImportPanel('dotenv')}>
                ↑ Import .env Secrets
              </button>
            </div>
          {:else}
            <div class="empty-title">No matching credentials</div>
            <div class="empty-sub">Try clearing the filter or switching tabs.</div>
          {/if}
        </div>
      {:else}
        <ul class="cred-list">
          {#each filteredCredentials as cred (cred.id)}
            {@const revealed = revealedById[cred.id] ?? null}
            {@const isRevealing = revealingId === cred.id}
            {@const isDeleting = deletingId === cred.id}
            <li class="cred-card">
              <div class="cred-card-top">
                <div class="cred-title-row">
                  <span class="kind-tag kind-{cred.kind}">
                    {cred.kind === 'secret'
                      ? 'SECRET'
                      : cred.kind === 'password'
                        ? 'PASSWORD'
                        : cred.kind === 'ssh_key'
                          ? 'SSH KEY'
                          : '2FA'}
                  </span>
                  <span class="cred-name">{cred.name}</span>

                  {#if cred.kind === 'secret' && cred.envVar}
                    <span class="pill pill-accent"><code>{cred.envVar}</code></span>
                  {/if}
                  <span class="pill pill-muted">{formatScopeLabel(cred.scope)}</span>
                  {#if cred.envTag}
                    <span class="pill pill-env env-{cred.envTag}">{cred.envTag}</span>
                  {/if}
                  {#if cred.kind === 'secret' && cred.autoInjectShell}
                    <span class="pill pill-ok" title="Auto-injected into workspace shells">auto-shell</span>
                  {/if}
                  {#if cred.kind === 'ssh_key'}
                    <span class="pill pill-ok" title="Host-side environment auth only; blocked from agent MCP">
                      Host-Only
                    </span>
                    {#if cred.hasPassphrase}
                      <span class="pill pill-warn" title="Encrypted with passphrase">passphrase</span>
                    {/if}
                  {/if}
                  {#if cred.kind === 'password'}
                    {#if cred.allowAgentRead}
                      <span class="pill pill-warn" title="Agent may read password when domain matches">
                        Agent Read Allowed
                      </span>
                    {:else}
                      <span class="pill pill-ok" title="Default fail-closed policy">
                        Blind Fill Only
                      </span>
                    {/if}
                  {/if}
                </div>

                <div class="cred-actions">
                  {#if cred.kind === 'auth_code'}
                    {@const live = liveCodes[cred.id]}
                    <button
                      type="button"
                      class="small-btn btn-primary"
                      disabled={!live?.code}
                      onclick={() => live?.code && void copyValue(`code:${cred.id}`, live.code, `Copied 2FA code for ${cred.name}`)}
                    >
                      {copiedKey === `code:${cred.id}` ? 'Copied ✓' : 'Copy Code'}
                    </button>
                    <button
                      type="button"
                      class="small-btn"
                      disabled={isRevealing}
                      onclick={() => void handleToggleReveal(cred)}
                    >
                      {revealed ? 'Hide Seed' : isRevealing ? '…' : 'Reveal Seed'}
                    </button>
                  {:else if cred.kind === 'ssh_key'}
                    {#if cred.sshPublicKey}
                      <button
                        type="button"
                        class="small-btn btn-primary"
                        onclick={() => void copyValue(`pub:${cred.id}`, cred.sshPublicKey!, `Copied public key for ${cred.name}`)}
                      >
                        {copiedKey === `pub:${cred.id}` ? 'Copied ✓' : 'Copy Public Key'}
                      </button>
                    {/if}
                    <button
                      type="button"
                      class="small-btn"
                      disabled={isRevealing}
                      onclick={() => void handleToggleReveal(cred)}
                    >
                      {revealed ? 'Hide Key' : isRevealing ? '…' : 'Reveal Key'}
                    </button>
                    <button
                      type="button"
                      class="small-btn"
                      onclick={() => void handleCopyCredentialSecret(cred)}
                    >
                      {copiedKey === `secret:${cred.id}` ? 'Copied ✓' : 'Copy Private'}
                    </button>
                  {:else}
                    <button
                      type="button"
                      class="small-btn"
                      disabled={isRevealing}
                      onclick={() => void handleToggleReveal(cred)}
                    >
                      {revealed ? 'Hide' : isRevealing ? '…' : 'Reveal'}
                    </button>
                    <button
                      type="button"
                      class="small-btn"
                      onclick={() => void handleCopyCredentialSecret(cred)}
                    >
                      {copiedKey === `secret:${cred.id}` ? 'Copied ✓' : 'Copy'}
                    </button>
                  {/if}

                  <button type="button" class="small-btn" onclick={() => openEditForm(cred)}>
                    Edit
                  </button>

                  {#if confirmDeleteId === cred.id}
                    <button
                      type="button"
                      class="small-btn btn-danger"
                      disabled={isDeleting}
                      onclick={() => void handleDelete(cred)}
                    >
                      {isDeleting ? 'Deleting…' : 'Confirm'}
                    </button>
                    <button
                      type="button"
                      class="small-btn"
                      disabled={isDeleting}
                      onclick={() => (confirmDeleteId = null)}
                    >
                      Cancel
                    </button>
                  {:else}
                    <button
                      type="button"
                      class="small-btn btn-danger-ghost"
                      onclick={() => (confirmDeleteId = cred.id)}
                    >
                      Delete
                    </button>
                  {/if}
                </div>
              </div>

              <!-- Card Details by Kind -->
              <div class="cred-card-body">
                {#if cred.kind === 'secret'}
                  <div class="meta-row">
                    <span class="meta-label">Value</span>
                    <code class="secret-display" class:revealed={Boolean(revealed?.value)}>
                      {revealed?.value ?? '••••••••••••'}
                    </code>
                  </div>
                {:else if cred.kind === 'password'}
                  {#if cred.domains && cred.domains.length > 0}
                    <div class="meta-row">
                      <span class="meta-label">Domains</span>
                      <div class="domain-pills">
                        {#each cred.domains as d (d)}
                          <span class="pill pill-domain">{d}</span>
                        {/each}
                      </div>
                    </div>
                  {/if}
                  <div class="meta-row">
                    <span class="meta-label">Username</span>
                    <span class="meta-val">{cred.username || '—'}</span>
                    {#if cred.username}
                      <button
                        type="button"
                        class="tiny-btn"
                        onclick={() => void copyValue(`user:${cred.id}`, cred.username!, 'Copied username')}
                      >
                        {copiedKey === `user:${cred.id}` ? 'Copied' : 'Copy'}
                      </button>
                    {/if}
                  </div>
                  <div class="meta-row">
                    <span class="meta-label">Password</span>
                    <code class="secret-display" class:revealed={Boolean(revealed?.password)}>
                      {revealed?.password ?? '••••••••••••'}
                    </code>
                  </div>
                  {#if cred.linkedAuthCodeId}
                    <div class="meta-row">
                      <span class="meta-label">Linked 2FA</span>
                      <span class="pill pill-accent">
                        {authCodeNameById[cred.linkedAuthCodeId] ?? cred.linkedAuthCodeId}
                      </span>
                    </div>
                  {/if}
                {:else if cred.kind === 'ssh_key'}
                  {#if cred.sshKeyFingerprint}
                    <div class="meta-row">
                      <span class="meta-label">Fingerprint</span>
                      <code class="secret-display">{cred.sshKeyFingerprint}</code>
                      <button
                        type="button"
                        class="tiny-btn"
                        onclick={() => void copyValue(`fp:${cred.id}`, cred.sshKeyFingerprint!, 'Copied SSH key fingerprint')}
                      >
                        {copiedKey === `fp:${cred.id}` ? 'Copied' : 'Copy'}
                      </button>
                    </div>
                  {/if}
                  {#if cred.username}
                    <div class="meta-row">
                      <span class="meta-label">Username</span>
                      <span class="meta-val">{cred.username}</span>
                    </div>
                  {/if}
                  {#if cred.allowedHosts && cred.allowedHosts.length > 0}
                    <div class="meta-row">
                      <span class="meta-label">Allowed Hosts</span>
                      <div class="domain-pills">
                        {#each cred.allowedHosts as host (host)}
                          <span class="pill pill-domain">{host}</span>
                        {/each}
                      </div>
                    </div>
                  {/if}
                  {#if cred.sshPublicKey}
                    <div class="meta-row">
                      <span class="meta-label">Public Key</span>
                      <code class="secret-display truncate-key" title={cred.sshPublicKey}>
                        {cred.sshPublicKey}
                      </code>
                    </div>
                  {/if}
                  <div class="meta-row">
                    <span class="meta-label">Private Key</span>
                    {#if revealed?.sshPrivateKey}
                      <pre class="pem-reveal"><code>{revealed.sshPrivateKey}</code></pre>
                    {:else}
                      <code class="secret-display">•••••••••••• (encrypted PEM)</code>
                    {/if}
                  </div>
                  {#if cred.hasPassphrase}
                    <div class="meta-row">
                      <span class="meta-label">Passphrase</span>
                      <code class="secret-display" class:revealed={Boolean(revealed?.sshPassphrase)}>
                        {revealed?.sshPassphrase ?? '••••••••••••'}
                      </code>
                    </div>
                  {/if}
                {:else}
                  {@const live = liveCodes[cred.id]}
                  {@const period = live?.period || cred.period || 30}
                  {@const rem = remainingSecondsFor(live, nowMs)}
                  {@const pct = Math.max(0, Math.min(100, (rem / period) * 100))}
                  <div class="totp-row">
                    <div class="totp-meta">
                      {#if cred.issuer || cred.account}
                        <div class="totp-identity">
                          {#if cred.issuer}<span class="totp-issuer">{cred.issuer}</span>{/if}
                          {#if cred.issuer && cred.account}<span class="meta-sep">·</span>{/if}
                          {#if cred.account}<span class="totp-account">{cred.account}</span>{/if}
                        </div>
                      {/if}
                      {#if cred.domains && cred.domains.length > 0}
                        <div class="domain-pills">
                          {#each cred.domains as d (d)}
                            <span class="pill pill-domain">{d}</span>
                          {/each}
                        </div>
                      {/if}
                      <div class="meta-row">
                        <span class="meta-label">Seed</span>
                        <code class="secret-display" class:revealed={Boolean(revealed?.seed)}>
                          {revealed?.seed ?? '••••••••••••'}
                        </code>
                        {#if revealed?.seed}
                          <button
                            type="button"
                            class="tiny-btn"
                            onclick={() => void copyValue(`secret:${cred.id}`, revealed.seed!, 'Copied TOTP seed')}
                          >
                            {copiedKey === `secret:${cred.id}` ? 'Copied' : 'Copy Seed'}
                          </button>
                        {/if}
                      </div>
                    </div>

                    <div class="totp-live-box">
                      {#if live?.error}
                        <span class="totp-err">[err] {live.error}</span>
                      {:else if live?.code}
                        <div class="totp-code-line">
                          <span class="totp-code" class:expiring={rem <= 5}>
                            {formatTOTPCode(live.code)}
                          </span>
                          <span class="totp-rem" class:expiring={rem <= 5}>{rem}s</span>
                        </div>
                        <div
                          class="totp-bar-track"
                          role="progressbar"
                          aria-label="Seconds remaining"
                          aria-valuenow={rem}
                          aria-valuemin={0}
                          aria-valuemax={period}
                        >
                          <div
                            class="totp-bar-fill"
                            class:expiring={rem <= 5}
                            style="width: {pct}%;"
                          ></div>
                        </div>
                      {:else}
                        <span class="totp-loading">Generating…</span>
                      {/if}
                    </div>
                  </div>
                {/if}

                {#if cred.notes}
                  <div class="cred-notes">{cred.notes}</div>
                {/if}
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
  </div>
</div>

<style>
  .vault-pane {
    display: flex;
    flex-direction: column;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
    color: var(--fg);
    overflow: hidden;
  }

  .vault-pane.embedded {
    border: none;
  }

  .vault-pane.embedded .vault-header {
    padding: 8px 14px;
    background: var(--bg-elevated);
    border-top: none;
  }

  .vault-pane.embedded .mcp-strip,
  .vault-pane.embedded .filter-bar,
  .vault-pane.embedded .vault-body {
    padding-left: 14px;
    padding-right: 14px;
  }

  .vault-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
    padding: 8px 14px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  .vault-head-left,
  .vault-head-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    min-width: 0;
  }

  .vault-title {
    font-weight: 700;
    color: var(--accent);
    letter-spacing: 0.04em;
  }

  .vault-counts {
    font-size: 0.86em;
    color: var(--fg-muted);
  }

  .mcp-strip {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 6px 14px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-code);
    flex-shrink: 0;
  }

  .mcp-strip-group {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .strip-label {
    font-size: 0.8em;
    text-transform: uppercase;
    letter-spacing: 0.05em;
    color: var(--fg-dim);
    font-weight: 600;
  }

  .toggle-chip {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 0.84em;
    padding: 2px 8px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg-muted);
  }

  .toggle-chip.on {
    border-color: var(--border-strong);
    color: var(--fg);
  }

  .status-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--fg-dim);
    flex-shrink: 0;
  }

  .status-dot.ok {
    background: var(--ok);
  }

  .status-dot.err {
    background: var(--err);
  }

  .endpoint-pill {
    font-size: 0.82em;
    color: var(--fg-muted);
    padding: 1px 6px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .strip-err {
    font-size: 0.84em;
    color: var(--err);
  }

  .filter-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
    padding: 6px 14px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .filter-tabs {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px;
  }

  .filter-tab {
    font-size: 0.86em;
    padding: 3px 9px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
  }

  .filter-tab:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .filter-tab.selected {
    border-color: var(--accent);
    color: var(--accent);
    background: var(--bg-elevated);
    font-weight: 600;
  }

  .search-input {
    min-width: 200px;
    max-width: 300px;
    flex: 1 1 200px;
    font-size: 0.86em;
    padding: 3px 8px;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    color: var(--fg);
  }

  .banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 6px 14px;
    font-size: 0.86em;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .banner-err {
    color: var(--err);
    background: var(--bg-elevated);
    border-color: var(--err);
  }

  .banner-ok {
    color: var(--ok);
    background: var(--bg-elevated);
  }

  .banner-dismiss {
    border: none;
    background: transparent;
    padding: 0 4px;
    color: inherit;
  }

  .vault-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 12px 14px 20px;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .btn-primary {
    border-color: var(--accent);
    color: var(--accent);
    font-weight: 600;
  }

  .btn-primary:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--accent);
  }

  .small-btn {
    font-size: 0.82em;
    padding: 2px 7px;
  }

  .tiny-btn {
    font-size: 0.78em;
    padding: 1px 5px;
    color: var(--fg-muted);
  }

  .btn-danger {
    border-color: var(--err);
    color: var(--err);
    font-weight: 600;
  }

  .btn-danger-ghost:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  .pill {
    display: inline-flex;
    align-items: center;
    font-size: 0.78em;
    padding: 1px 6px;
    border: 1px solid var(--border);
    background: var(--bg-code);
    color: var(--fg-muted);
    line-height: 1.35;
  }

  .pill-backend {
    border-color: var(--border-strong);
    color: var(--fg);
  }

  .pill-accent {
    border-color: var(--accent);
    color: var(--accent);
  }

  .pill-ok {
    border-color: var(--ok);
    color: var(--ok);
  }

  .pill-warn {
    border-color: var(--warn);
    color: var(--warn);
  }

  .pill-muted {
    color: var(--fg-dim);
  }

  .pill-domain {
    color: var(--fg);
    border-color: var(--border-strong);
  }

  .pill-env.env-prod {
    border-color: var(--err);
    color: var(--err);
  }

  .pill-env.env-staging {
    border-color: var(--warn);
    color: var(--warn);
  }

  .pill-env.env-dev {
    border-color: var(--ok);
    color: var(--ok);
  }

  /* Add / Edit Form */
  .cred-form {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 12px 14px;
    border: 1px solid var(--border-strong);
    background: var(--bg-elevated);
  }

  .form-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
  }

  .form-title {
    font-size: 0.86em;
    font-weight: 700;
    letter-spacing: 0.05em;
    color: var(--accent);
  }

  .kind-switcher {
    display: flex;
    gap: 4px;
  }

  .kind-btn {
    font-size: 0.82em;
    padding: 2px 8px;
    color: var(--fg-muted);
    background: var(--bg);
  }

  .kind-btn.selected {
    border-color: var(--accent);
    color: var(--accent);
    font-weight: 600;
  }

  .otp-import-box {
    padding: 8px 10px;
    border: 1px dashed var(--border-strong);
    background: var(--bg-code);
  }

  .form-grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px;
  }

  .form-grid-3 {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 10px;
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 0.84em;
    color: var(--fg-muted);
    min-width: 0;
  }

  .field input,
  .field textarea {
    width: 100%;
    min-width: 0;
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg);
    padding: 5px 8px;
  }

  .input-with-btn {
    display: flex;
    gap: 6px;
    align-items: stretch;
  }

  .input-with-btn input {
    flex: 1;
    min-width: 0;
  }

  .check-row {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    font-size: 0.85em;
    color: var(--fg);
    cursor: pointer;
    padding: 6px 8px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .check-row input[type='checkbox'] {
    margin-top: 2px;
    flex-shrink: 0;
  }

  .check-hint {
    display: block;
    font-size: 0.9em;
    color: var(--fg-muted);
    margin-top: 2px;
  }

  .form-actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
    padding-top: 4px;
  }

  /* Browser CSV & .env Auto-Import Panel */
  .import-head-left {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
  }

  .import-head-right {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .import-instructions {
    margin: 0;
    font-size: 0.84em;
    color: var(--fg-muted);
    line-height: 1.4;
  }

  .auto-box {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 8px 10px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .auto-box-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
  }

  .auto-box-title {
    font-size: 0.78em;
    font-weight: 700;
    letter-spacing: 0.04em;
    color: var(--fg-muted);
  }

  .auto-box-actions {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .auto-empty {
    font-size: 0.82em;
    color: var(--fg-dim);
    line-height: 1.4;
  }

  .browser-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
    gap: 8px;
  }

  .browser-card {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px 10px;
    border: 1px solid var(--border-strong);
    background: var(--bg-elevated);
  }

  .browser-card.not-installed {
    opacity: 0.72;
    border-style: dashed;
  }

  .browser-card-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
  }

  .browser-name {
    font-weight: 600;
    font-size: 0.88em;
    color: var(--fg);
  }

  .browser-steps {
    font-size: 0.78em;
    color: var(--fg-muted);
    line-height: 1.35;
    flex: 1 1 auto;
  }

  .browser-card-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    padding-top: 2px;
  }

  .discovered-list {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .discovered-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
    padding: 6px 8px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .discovered-row.selected {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 8%, var(--bg-elevated));
  }

  .discovered-main {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    min-width: 0;
    flex: 1 1 200px;
  }

  .discovered-name {
    font-family: var(--font-mono);
    font-size: 0.84em;
    font-weight: 600;
    color: var(--fg);
  }

  .tui-file-dropzone {
    position: relative;
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
    padding: 8px 10px;
    border: 1px dashed var(--border-strong);
    background: var(--bg);
    transition: border-color 120ms ease, background-color 120ms ease;
  }

  .tui-file-dropzone.drop-active {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, var(--bg));
  }

  .file-input-hidden {
    position: absolute;
    width: 1px;
    height: 1px;
    padding: 0;
    margin: -1px;
    overflow: hidden;
    clip: rect(0, 0, 0, 0);
    white-space: nowrap;
    border: 0;
    opacity: 0;
    pointer-events: none;
  }

  .tui-file-btn {
    border: 1px solid var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, var(--bg-elevated));
    color: var(--accent);
    font-weight: 600;
    font-size: 0.84em;
    padding: 4px 10px;
    cursor: pointer;
  }

  .tui-file-btn:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 22%, var(--bg-elevated));
  }

  .dropzone-hint {
    font-size: 0.82em;
    color: var(--fg-dim);
  }

  .selection-quick-btns {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    margin-left: auto;
  }

  .import-preview-box {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 8px 10px;
    border: 1px solid var(--border);
    background: var(--bg-code);
  }

  .import-summary-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .import-total-note {
    font-size: 0.8em;
    color: var(--fg-dim);
  }

  .import-table-wrap {
    max-height: 200px;
    overflow-y: auto;
    background: var(--bg);
  }

  .import-warnings {
    margin: 0;
    padding-left: 16px;
    font-size: 0.8em;
    color: var(--warn);
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  /* Credential Cards */
  .cred-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .cred-card {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .cred-card:hover {
    border-color: var(--border-strong);
  }

  .cred-card-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
  }

  .cred-title-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    min-width: 0;
  }

  .kind-tag {
    font-size: 0.74em;
    font-weight: 700;
    padding: 1px 5px;
    border: 1px solid var(--border-strong);
    background: var(--bg-code);
    letter-spacing: 0.04em;
  }

  .kind-tag.kind-secret {
    color: var(--accent);
    border-color: var(--accent);
  }

  .kind-tag.kind-password {
    color: var(--warn);
    border-color: var(--warn);
  }

  .kind-tag.kind-auth_code {
    color: var(--ok);
    border-color: var(--ok);
  }

  .kind-tag.kind-ssh_key {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, var(--bg-code));
  }

  .field-head-inline {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .pem-textarea {
    font-family: var(--font-mono);
    font-size: 11.5px;
    line-height: 1.4;
    resize: vertical;
  }

  .pem-textarea.masked-pem {
    -webkit-text-security: disc;
  }

  .ssh-isolation-note {
    font-size: 0.82em;
    color: var(--fg-muted);
    padding: 6px 8px;
    border: 1px solid var(--border);
    background: var(--bg-code);
    line-height: 1.4;
  }

  .truncate-key {
    max-width: 420px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .pem-reveal {
    margin: 0;
    padding: 6px 8px;
    background: var(--bg-code);
    border: 1px solid var(--border-strong);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11px;
    max-height: 160px;
    overflow: auto;
    white-space: pre;
    width: 100%;
  }

  .cred-name {
    font-weight: 600;
    color: var(--fg);
  }

  .cred-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 5px;
  }

  .cred-card-body {
    display: flex;
    flex-direction: column;
    gap: 5px;
    font-size: 0.88em;
  }

  .meta-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .meta-label {
    font-size: 0.84em;
    color: var(--fg-dim);
    min-width: 72px;
  }

  .meta-val {
    color: var(--fg);
  }

  .domain-pills {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
  }

  .secret-display {
    padding: 1px 6px;
    background: var(--bg-code);
    border: 1px solid var(--border);
    color: var(--fg-muted);
    word-break: break-all;
  }

  .secret-display.revealed {
    color: var(--fg);
    border-color: var(--border-strong);
  }

  .cred-notes {
    font-size: 0.86em;
    color: var(--fg-muted);
    padding-top: 2px;
  }

  /* Live TOTP Block */
  .totp-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 12px;
  }

  .totp-meta {
    display: flex;
    flex-direction: column;
    gap: 5px;
    min-width: 0;
    flex: 1 1 220px;
  }

  .totp-identity {
    display: flex;
    align-items: center;
    gap: 6px;
    color: var(--fg-muted);
  }

  .totp-issuer {
    color: var(--fg);
    font-weight: 600;
  }

  .meta-sep {
    color: var(--fg-dim);
  }

  .totp-account {
    color: var(--fg-muted);
  }

  .totp-live-box {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 150px;
    padding: 6px 10px;
    border: 1px solid var(--border-strong);
    background: var(--bg-code);
  }

  .totp-code-line {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 10px;
  }

  .totp-code {
    font-size: 1.35em;
    font-weight: 700;
    letter-spacing: 0.08em;
    color: var(--accent);
    font-variant-numeric: tabular-nums;
  }

  .totp-code.expiring {
    color: var(--warn);
  }

  .totp-rem {
    font-size: 0.84em;
    color: var(--fg-muted);
    font-variant-numeric: tabular-nums;
  }

  .totp-rem.expiring {
    color: var(--warn);
    font-weight: 600;
  }

  .totp-bar-track {
    width: 100%;
    height: 4px;
    background: var(--bg-hover);
    overflow: hidden;
  }

  .totp-bar-fill {
    height: 100%;
    background: var(--accent);
    transition: width 250ms linear;
  }

  .totp-bar-fill.expiring {
    background: var(--warn);
  }

  .totp-loading {
    font-size: 0.86em;
    color: var(--fg-dim);
  }

  .totp-err {
    font-size: 0.84em;
    color: var(--err);
  }

  /* Audit Log */
  .audit-section {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .audit-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .section-subtitle {
    font-size: 0.82em;
    color: var(--fg-muted);
    letter-spacing: 0.04em;
    font-weight: 600;
  }

  .audit-table-wrap {
    border: 1px solid var(--border);
    overflow-x: auto;
  }

  .audit-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.85em;
  }

  .audit-table th,
  .audit-table td {
    text-align: left;
    padding: 6px 8px;
    border-bottom: 1px solid var(--border);
    vertical-align: middle;
  }

  .audit-table th {
    background: var(--bg-elevated);
    color: var(--fg-muted);
    font-weight: 600;
    text-transform: uppercase;
    font-size: 0.86em;
    letter-spacing: 0.04em;
  }

  .audit-table tbody tr:hover {
    background: var(--bg-hover);
  }

  .col-time {
    white-space: nowrap;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .col-caller {
    white-space: nowrap;
    color: var(--fg-muted);
  }

  .col-action {
    white-space: nowrap;
  }

  .col-cred {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .col-target {
    max-width: 280px;
    color: var(--fg-muted);
  }

  .truncate {
    display: block;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .col-outcome {
    white-space: nowrap;
  }

  .outcome-badge {
    display: inline-block;
    font-size: 0.84em;
    padding: 1px 6px;
    border: 1px solid var(--border);
    text-transform: uppercase;
    font-weight: 600;
  }

  .outcome-ok {
    color: var(--ok);
    border-color: var(--ok);
  }

  .outcome-denied {
    color: var(--warn);
    border-color: var(--warn);
  }

  .outcome-error {
    color: var(--err);
    border-color: var(--err);
  }

  /* Empty State */
  .empty-state {
    border: 1px dashed var(--border-strong);
    background: var(--bg-elevated);
    padding: 24px 18px;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
  }

  .empty-title {
    font-weight: 700;
    color: var(--fg);
  }

  .empty-sub {
    font-size: 0.88em;
    color: var(--fg-muted);
    max-width: 640px;
  }

  .empty-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    padding-top: 4px;
  }

  @media (max-width: 720px) {
    .form-grid-2,
    .form-grid-3 {
      grid-template-columns: 1fr;
    }
  }
</style>
