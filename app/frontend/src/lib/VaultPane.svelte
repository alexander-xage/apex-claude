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

  const FILTER_TABS: readonly VaultFilterTab[] = [
    'all',
    'secret',
    'password',
    'auth_code',
    'ssh_key',
    'audit',
  ];

  const CREDENTIAL_KINDS: readonly VaultCredentialKind[] = [
    'secret',
    'password',
    'auth_code',
    'ssh_key',
  ];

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
  let selectedId = $state<string>('');
  let filterTablistEl = $state<HTMLDivElement | null>(null);
  let importTablistEl = $state<HTMLDivElement | null>(null);
  let kindGroupEl = $state<HTMLDivElement | null>(null);
  let railListEl = $state<HTMLUListElement | null>(null);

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

  // Auto-dismiss transient notices so floating feedback clears automatically.
  $effect(() => {
    if (!notice) return;
    const timer = setTimeout(() => {
      notice = null;
    }, 3200);
    return () => clearTimeout(timer);
  });

  $effect(() => {
    if (!browserLaunchNotice) return;
    const timer = setTimeout(() => {
      browserLaunchNotice = null;
    }, 6500);
    return () => clearTimeout(timer);
  });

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

  let selectedCred = $derived(
    filteredCredentials.find((c) => c.id === selectedId) ?? filteredCredentials[0] ?? null,
  );

  $effect(() => {
    const list = filteredCredentials;
    if (list.length === 0) return;
    if (!selectedId || !list.some((c) => c.id === selectedId)) {
      selectedId = list[0].id;
    }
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

  function kindLabel(kind: VaultCredentialKind): string {
    if (kind === 'secret') return 'Secret';
    if (kind === 'password') return 'Password';
    if (kind === 'ssh_key') return 'SSH Key';
    return '2FA';
  }

  function credSubtitle(cred: VaultCredentialSummary): string {
    if (cred.kind === 'secret') return cred.envVar || formatScopeLabel(cred.scope);
    if (cred.kind === 'password') {
      return cred.username || cred.domains?.[0] || formatScopeLabel(cred.scope);
    }
    if (cred.kind === 'ssh_key') {
      return cred.username || cred.allowedHosts?.[0] || cred.sshKeyFingerprint || 'Host-only key';
    }
    return [cred.issuer, cred.account].filter(Boolean).join(' · ') || formatScopeLabel(cred.scope);
  }

  function selectCredential(id: string): void {
    selectedId = id;
    confirmDeleteId = null;
  }

  function jumpToCredential(id: string): void {
    const found = credentials.find((c) => c.id === id);
    if (!found) return;
    if (activeTab !== 'all' && activeTab !== found.kind) {
      activeTab = 'all';
    }
    searchQuery = '';
    selectedId = id;
    confirmDeleteId = null;
  }

  function handleFilterTabKeydown(event: KeyboardEvent, idx: number): void {
    let nextIdx = idx;
    switch (event.key) {
      case 'ArrowLeft':
        nextIdx = idx > 0 ? idx - 1 : FILTER_TABS.length - 1;
        break;
      case 'ArrowRight':
        nextIdx = idx < FILTER_TABS.length - 1 ? idx + 1 : 0;
        break;
      case 'Home':
        nextIdx = 0;
        break;
      case 'End':
        nextIdx = FILTER_TABS.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    activeTab = FILTER_TABS[nextIdx];
    filterTablistEl?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[nextIdx]?.focus();
  }

  function handleImportTabKeydown(event: KeyboardEvent): void {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight' && event.key !== 'Home' && event.key !== 'End') {
      return;
    }
    event.preventDefault();
    const next: VaultImportMode =
      event.key === 'Home'
        ? 'browser'
        : event.key === 'End'
          ? 'dotenv'
          : importMode === 'browser'
            ? 'dotenv'
            : 'browser';
    if (next !== importMode) {
      openImportPanel(next);
    }
    const idx = next === 'browser' ? 0 : 1;
    importTablistEl?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[idx]?.focus();
  }

  function handleKindRadioKeydown(event: KeyboardEvent, idx: number): void {
    if (editingId) return;
    let nextIdx = idx;
    switch (event.key) {
      case 'ArrowLeft':
      case 'ArrowUp':
        nextIdx = idx > 0 ? idx - 1 : CREDENTIAL_KINDS.length - 1;
        break;
      case 'ArrowRight':
      case 'ArrowDown':
        nextIdx = idx < CREDENTIAL_KINDS.length - 1 ? idx + 1 : 0;
        break;
      case 'Home':
        nextIdx = 0;
        break;
      case 'End':
        nextIdx = CREDENTIAL_KINDS.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    formKind = CREDENTIAL_KINDS[nextIdx];
    kindGroupEl?.querySelectorAll<HTMLButtonElement>('[role="radio"]')[nextIdx]?.focus();
  }

  function handleRailKeydown(event: KeyboardEvent, idx: number): void {
    const len = filteredCredentials.length;
    if (len === 0) return;
    let nextIdx = idx;
    if (event.key === 'ArrowDown') {
      nextIdx = idx < len - 1 ? idx + 1 : 0;
    } else if (event.key === 'ArrowUp') {
      nextIdx = idx > 0 ? idx - 1 : len - 1;
    } else if (event.key === 'Home') {
      nextIdx = 0;
    } else if (event.key === 'End') {
      nextIdx = len - 1;
    } else {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    const target = filteredCredentials[nextIdx];
    if (target) {
      selectCredential(target.id);
      railListEl?.querySelectorAll<HTMLButtonElement>('.rail-btn')[nextIdx]?.focus();
    }
  }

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
    if (!scope || scope === 'global') return 'Global';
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
      selectedId = saved.id;
      notice = editingId ? `Updated “${saved.name}”` : `Saved “${saved.name}”`;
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
      if (selectedId === cred.id) {
        selectedId = '';
      }
      notice = `Deleted “${cred.name}”`;
      await refreshAll();
    } catch (err) {
      paneError = formatError(err);
    } finally {
      deletingId = null;
    }
  }
</script>

<div class="vault-pane" class:embedded data-slot="vault-pane">
  <!-- Header -->
  <header class="vault-header">
    <div class="vault-head-left">
      <div class="vault-brand">
        <span class="vault-emblem" aria-hidden="true">
          <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
            <path
              d="M8 1.5 13.25 3.6v4.1c0 3.25-2.2 5.6-5.25 6.8-3.05-1.2-5.25-3.55-5.25-6.8V3.6L8 1.5Z"
              stroke="currentColor"
              stroke-width="1.4"
              stroke-linejoin="round"
            />
            <circle cx="8" cy="7.5" r="1.4" stroke="currentColor" stroke-width="1.3" />
          </svg>
        </span>
        <span class="vault-title">Credential Vault</span>
      </div>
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
        class="btn-quiet"
        class:active={importOpen && importMode === 'browser'}
        title="Import browser passwords (Chrome, Edge, Opera, Firefox, Brave, Vivaldi, Safari, 1Password, Bitwarden)"
        onclick={() => openImportPanel('browser')}
      >
        {importOpen && importMode === 'browser' ? 'Close Import' : 'Import Browser'}
      </button>
      <button
        type="button"
        class="btn-quiet"
        class:active={importOpen && importMode === 'dotenv'}
        title="Auto-discover and import secrets from workspace .env files"
        onclick={() => openImportPanel('dotenv')}
      >
        {importOpen && importMode === 'dotenv' ? 'Close .env' : 'Import .env'}
      </button>
      <button
        type="button"
        class="btn-icon"
        disabled={loading}
        title="Refresh vault"
        aria-label="Refresh vault"
        onclick={() => void refreshAll()}
      >
        <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path
            d="M13.5 8a5.5 5.5 0 1 1-1.45-3.72M13.5 2.5v2.75h-2.75"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
      </button>
      {#if onOpenSettings}
        <button type="button" class="btn-quiet" title="Configure MCP servers in Settings" onclick={onOpenSettings}>
          MCP Settings
        </button>
      {/if}
    </div>
  </header>

  <!-- Live MCP Status Strip -->
  <div class="mcp-strip" aria-label="Vault MCP status">
    <div class="mcp-strip-group">
      <span class="strip-label">Vault MCP</span>
      <button
        type="button"
        class="toggle-chip"
        class:on={mcpStatus.internalEnabled}
        aria-pressed={mcpStatus.internalEnabled}
        disabled={mcpBusy}
        title="Inject apexcode-vault MCP into ApexCode ACP sessions"
        onclick={() => void updateMCPToggle({ internalEnabled: !mcpStatus.internalEnabled })}
      >
        <span class="status-dot" class:ok={mcpStatus.internalEnabled} aria-hidden="true"></span>
        <span>Internal</span>
        <span class="chip-state">{mcpStatus.internalEnabled ? 'On' : 'Off'}</span>
      </button>

      <button
        type="button"
        class="toggle-chip"
        class:on={mcpStatus.externalEnabled}
        aria-pressed={mcpStatus.externalEnabled}
        disabled={mcpBusy}
        title="Expose Streamable HTTP MCP on localhost for external clients"
        onclick={() => void updateMCPToggle({ externalEnabled: !mcpStatus.externalEnabled })}
      >
        <span
          class="status-dot"
          class:ok={mcpStatus.externalRunning}
          class:err={mcpStatus.externalEnabled && Boolean(mcpStatus.externalError)}
          aria-hidden="true"
        ></span>
        <span>External</span>
        <span class="chip-state">{mcpStatus.externalEnabled ? 'On' : 'Off'}</span>
      </button>

      {#if mcpStatus.externalRunning}
        <span class="endpoint-pill" title="External Streamable HTTP MCP endpoint">
          {mcpStatus.externalUrl || `http://127.0.0.1:${mcpStatus.externalPort}/mcp`}
        </span>
        <button
          type="button"
          class="btn-quiet compact"
          onclick={() => void handleCopyExternalConfig()}
        >
          {copiedKey === 'ext-mcp-config' ? 'Copied ✓' : 'Copy MCP Config'}
        </button>
      {/if}
    </div>

    {#if mcpStatus.externalError}
      <div class="strip-err" role="alert">{mcpStatus.externalError}</div>
    {/if}
  </div>

  <!-- Filter Tabs & Search (keeps .filter-bar class for SettingsModal keyboard guard) -->
  <div class="filter-bar">
    <div
      bind:this={filterTablistEl}
      class="filter-tabs"
      role="tablist"
      aria-label="Vault sections"
    >
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'all'}
        tabindex={activeTab === 'all' ? 0 : -1}
        class="filter-tab"
        class:selected={activeTab === 'all'}
        onclick={() => (activeTab = 'all')}
        onkeydown={(e) => handleFilterTabKeydown(e, 0)}
      >
        <span>All</span>
        <span class="tab-count">{counts.total}</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'secret'}
        tabindex={activeTab === 'secret' ? 0 : -1}
        class="filter-tab"
        class:selected={activeTab === 'secret'}
        onclick={() => (activeTab = 'secret')}
        onkeydown={(e) => handleFilterTabKeydown(e, 1)}
      >
        <span>Secrets</span>
        <span class="tab-count">{counts.secrets}</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'password'}
        tabindex={activeTab === 'password' ? 0 : -1}
        class="filter-tab"
        class:selected={activeTab === 'password'}
        onclick={() => (activeTab = 'password')}
        onkeydown={(e) => handleFilterTabKeydown(e, 2)}
      >
        <span>Passwords</span>
        <span class="tab-count">{counts.passwords}</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'auth_code'}
        tabindex={activeTab === 'auth_code' ? 0 : -1}
        class="filter-tab"
        class:selected={activeTab === 'auth_code'}
        onclick={() => (activeTab = 'auth_code')}
        onkeydown={(e) => handleFilterTabKeydown(e, 3)}
      >
        <span>2FA Codes</span>
        <span class="tab-count">{counts.authCodes}</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'ssh_key'}
        tabindex={activeTab === 'ssh_key' ? 0 : -1}
        class="filter-tab"
        class:selected={activeTab === 'ssh_key'}
        onclick={() => (activeTab = 'ssh_key')}
        onkeydown={(e) => handleFilterTabKeydown(e, 4)}
      >
        <span>SSH Keys</span>
        <span class="tab-count">{counts.sshKeys}</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'audit'}
        tabindex={activeTab === 'audit' ? 0 : -1}
        class="filter-tab"
        class:selected={activeTab === 'audit'}
        onclick={() => (activeTab = 'audit')}
        onkeydown={(e) => handleFilterTabKeydown(e, 5)}
      >
        <span>Audit Log</span>
      </button>
    </div>

    {#if activeTab !== 'audit'}
      <div class="search-wrap">
        <svg class="search-icon" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <circle cx="7.25" cy="7.25" r="4.75" stroke="currentColor" stroke-width="1.5" />
          <path d="m11 11 3 3" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
        </svg>
        <input
          type="search"
          class="search-input"
          bind:value={searchQuery}
          placeholder="Search name, env var, domain, issuer…"
          aria-label="Filter credentials"
          autocomplete="off"
          spellcheck={false}
        />
      </div>
    {/if}
  </div>

  {#if paneError}
    <div class="banner banner-err" role="alert">
      <span>{paneError}</span>
      <button type="button" class="banner-dismiss" aria-label="Dismiss error" onclick={() => (paneError = null)}>
        ×
      </button>
    </div>
  {/if}

  <!-- Main Content Region -->
  {#if importOpen}
    <div class="vault-scroll">
      <section
        class="sheet-card import-panel"
        aria-label={importMode === 'browser' ? 'Import browser passwords from CSV' : 'Import secrets from .env'}
      >
        <div class="sheet-head">
          <div class="import-head-left">
            <h3 class="sheet-title">
              {importMode === 'browser' ? 'Import Browser Passwords' : 'Import .env Secrets'}
            </h3>
            <div
              bind:this={importTablistEl}
              class="segmented-switch"
              role="tablist"
              aria-label="Import source"
            >
              <button
                type="button"
                role="tab"
                aria-selected={importMode === 'browser'}
                tabindex={importMode === 'browser' ? 0 : -1}
                class="seg-option"
                class:selected={importMode === 'browser'}
                onclick={() => openImportPanel('browser')}
                onkeydown={handleImportTabKeydown}
              >
                Browser Passwords
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={importMode === 'dotenv'}
                tabindex={importMode === 'dotenv' ? 0 : -1}
                class="seg-option"
                class:selected={importMode === 'dotenv'}
                onclick={() => openImportPanel('dotenv')}
                onkeydown={handleImportTabKeydown}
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
              class="btn-quiet compact"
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
            <div class="inline-banner banner-err" role="alert">
              <span>{importError}</span>
            </div>
          {/if}

          <!-- Detected Installed Browsers -->
          <div class="auto-box">
            <div class="auto-box-head">
              <span class="auto-box-title">
                Detected Browsers ({installedBrowsers.length} installed)
              </span>
              <div class="auto-box-actions">
                {#if otherBrowsers.length > 0}
                  <button
                    type="button"
                    class="btn-ghost tiny"
                    onclick={() => (showUninstalledBrowsers = !showUninstalledBrowsers)}
                  >
                    {showUninstalledBrowsers ? 'Hide not installed' : `+ ${otherBrowsers.length} more`}
                  </button>
                {/if}
                <button
                  type="button"
                  class="btn-ghost tiny"
                  disabled={browserScanBusy}
                  onclick={() => void refreshBrowserImportSources()}
                >
                  {browserScanBusy ? 'Scanning…' : 'Rescan'}
                </button>
              </div>
            </div>

            <div class="browser-grid">
              {#each (showUninstalledBrowsers ? detectedBrowsers : installedBrowsers) as browser (browser.id)}
                <div class="browser-card" class:not-installed={!browser.installed}>
                  <div class="browser-card-top">
                    <span class="browser-name">{browser.name}</span>
                    <span class="pill" class:pill-ok={browser.installed} class:pill-muted={!browser.installed}>
                      {browser.installed ? 'Installed' : 'Not found'}
                    </span>
                  </div>
                  <div class="browser-steps">{browser.exportSteps}</div>
                  <div class="browser-card-actions">
                    {#if browser.canLaunchExport}
                      <button
                        type="button"
                        class="btn-primary compact"
                        disabled={launchingBrowserId === browser.id}
                        onclick={() => void handleLaunchBrowserExport(browser)}
                      >
                        {launchingBrowserId === browser.id ? 'Opening…' : 'Open Export Page'}
                      </button>
                    {/if}
                    {#if browser.exportUrl}
                      <button
                        type="button"
                        class="btn-quiet compact"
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
                Auto-Detected Exports in Downloads / Desktop ({discoveredCSVs.length})
              </span>
              <button
                type="button"
                class="btn-ghost tiny"
                disabled={browserScanBusy}
                onclick={() => void scanBrowserExportsOnly()}
              >
                {browserScanBusy ? 'Scanning…' : 'Scan Downloads'}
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
                      class="btn-primary compact"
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

          <!-- Styled CSV Picker & Dropzone -->
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <div
            class="file-dropzone"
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
              class="btn-soft-accent"
              disabled={importPreviewBusy || importSubmitBusy}
              onclick={() => csvFileInputEl?.click()}
            >
              Choose CSV File…
            </button>
            {#if importFileName}
              <span class="pill pill-domain">{importFileName}</span>
            {:else}
              <span class="dropzone-hint">or drag &amp; drop an exported .csv file here</span>
            {/if}
            {#if importFileName || importCsvText || importFilePath}
              <button
                type="button"
                class="btn-ghost tiny"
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
            <span class="field-label">Or paste exported CSV text</span>
            <textarea
              rows="3"
              class="field-control mono-control"
              bind:value={importCsvText}
              placeholder="name,url,username,password,note…"
              disabled={importSubmitBusy}
              spellcheck={false}
              oninput={() => {
                importFilePath = '';
                importDeleteSource = false;
                importPreview = null;
              }}
            ></textarea>
          </label>

          <div class="form-grid-2">
            <div class="field">
              <span class="field-label">Scope</span>
              <ApexSelect
                value={importScope}
                options={scopeSelectOptions}
                ariaLabel="Import credential scope"
                onChange={(val) => (importScope = val || 'global')}
              />
            </div>
            <div class="field">
              <span class="field-label">Duplicate Logins</span>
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
              <span class="check-hint">Default off: blind browser autofill works without exposing plaintext passwords to agents.</span>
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
                <div class="table-wrap import-table-wrap">
                  <table class="data-table">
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
                          <td class="mono-cell">{entry.domains.join(', ')}</td>
                          <td class="col-caller">{entry.username || '—'}</td>
                          <td>{entry.hasTOTP ? 'TOTP' : '—'}</td>
                          <td>
                            {#if entry.duplicate}
                              <span class="pill pill-warn">
                                {importDuplicateMode === 'update' ? 'Update' : 'Duplicate'}
                              </span>
                            {:else}
                              <span class="pill pill-ok">New</span>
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
              class="btn-quiet"
              disabled={importSubmitBusy}
              onclick={() => closeImportPanel()}
            >
              Cancel
            </button>
            <button
              type="button"
              class="btn-quiet"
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
            <div class="inline-banner banner-err" role="alert">
              <span>{dotEnvError}</span>
            </div>
          {/if}

          <div class="auto-box">
            <div class="auto-box-head">
              <span class="auto-box-title">
                Discovered Workspace .env Files ({discoveredDotEnvs.length})
              </span>
              <div class="auto-box-actions">
                <button
                  type="button"
                  class="btn-ghost tiny"
                  disabled={dotEnvScanBusy}
                  onclick={() => void handleScanDotEnvFolder()}
                >
                  + Scan Folder…
                </button>
                <button
                  type="button"
                  class="btn-ghost tiny"
                  disabled={dotEnvScanBusy}
                  onclick={() => void scanWorkspaceDotEnvs()}
                >
                  {dotEnvScanBusy ? 'Scanning…' : 'Rescan'}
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
                      class="btn-primary compact"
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

          <!-- Styled .env File Picker & Dropzone -->
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <div
            class="file-dropzone"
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
              class="btn-soft-accent"
              disabled={dotEnvPreviewBusy || dotEnvSubmitBusy}
              onclick={() => dotEnvFileInputEl?.click()}
            >
              Choose .env File…
            </button>
            {#if dotEnvFileName}
              <span class="pill pill-domain">{dotEnvFileName}</span>
            {:else}
              <span class="dropzone-hint">or drag &amp; drop a .env file here</span>
            {/if}
            {#if dotEnvFileName || dotEnvText || dotEnvFilePath}
              <button
                type="button"
                class="btn-ghost tiny"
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
            <span class="field-label">Or paste .env content</span>
            <textarea
              rows="3"
              class="field-control mono-control"
              bind:value={dotEnvText}
              placeholder={"OPENAI_API_KEY=sk-…\nDATABASE_URL=postgres://…"}
              disabled={dotEnvSubmitBusy}
              spellcheck={false}
              oninput={() => {
                dotEnvFilePath = '';
                dotEnvPreview = null;
                selectedDotEnvKeys = {};
              }}
            ></textarea>
          </label>

          <div class="form-grid-3">
            <div class="field">
              <span class="field-label">Scope</span>
              <ApexSelect
                value={dotEnvScope}
                options={scopeSelectOptions}
                ariaLabel=".env credential scope"
                onChange={(val) => (dotEnvScope = val || 'global')}
              />
            </div>
            <div class="field">
              <span class="field-label">Environment Tag</span>
              <ApexSelect
                value={dotEnvTag}
                options={ENV_TAG_OPTIONS}
                ariaLabel=".env environment tag"
                onChange={(val) => (dotEnvTag = val)}
              />
            </div>
            <div class="field">
              <span class="field-label">Duplicate Env Vars</span>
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
                    class="btn-ghost tiny"
                    onclick={() => dotEnvPreview && applyDotEnvPreviewSelection(dotEnvPreview, 'secrets')}
                  >
                    Secrets only
                  </button>
                  <button
                    type="button"
                    class="btn-ghost tiny"
                    onclick={() => dotEnvPreview && applyDotEnvPreviewSelection(dotEnvPreview, 'all')}
                  >
                    Select all
                  </button>
                  <button
                    type="button"
                    class="btn-ghost tiny"
                    onclick={() => dotEnvPreview && applyDotEnvPreviewSelection(dotEnvPreview, 'none')}
                  >
                    None
                  </button>
                </div>
              </div>

              {#if dotEnvPreview.entries.length > 0}
                <div class="table-wrap import-table-wrap">
                  <table class="data-table">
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
                          <td><code class="mono-code">{entry.key}</code></td>
                          <td>
                            {#if entry.likelySecret}
                              <span class="pill pill-accent">Secret</span>
                            {:else}
                              <span class="pill pill-muted">Config</span>
                            {/if}
                          </td>
                          <td class="col-time">
                            {entry.empty ? 'empty' : `•••••••• (${entry.valueLength} chars)`}
                          </td>
                          <td>
                            {#if entry.empty}
                              <span class="pill pill-muted">Skipped</span>
                            {:else if entry.duplicate}
                              <span class="pill pill-warn">
                                {dotEnvDuplicateMode === 'update' ? 'Update' : 'Duplicate'}
                              </span>
                            {:else}
                              <span class="pill pill-ok">New</span>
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
              class="btn-quiet"
              disabled={dotEnvSubmitBusy}
              onclick={() => closeImportPanel()}
            >
              Cancel
            </button>
            <button
              type="button"
              class="btn-quiet"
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
    </div>
  {:else if formOpen}
    <div class="vault-scroll">
      <form class="sheet-card cred-form" onsubmit={handleSaveForm}>
        <div class="sheet-head">
          <h3 class="sheet-title">
            {editingId ? 'Edit Credential' : 'New Credential'}
          </h3>
          <div
            bind:this={kindGroupEl}
            class="segmented-switch"
            role="radiogroup"
            aria-label="Credential kind"
          >
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'secret'}
              tabindex={formKind === 'secret' ? 0 : -1}
              class="seg-option"
              class:selected={formKind === 'secret'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'secret')}
              onkeydown={(e) => handleKindRadioKeydown(e, 0)}
            >
              Secret (Env)
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'password'}
              tabindex={formKind === 'password' ? 0 : -1}
              class="seg-option"
              class:selected={formKind === 'password'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'password')}
              onkeydown={(e) => handleKindRadioKeydown(e, 1)}
            >
              Password (Web)
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'auth_code'}
              tabindex={formKind === 'auth_code' ? 0 : -1}
              class="seg-option"
              class:selected={formKind === 'auth_code'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'auth_code')}
              onkeydown={(e) => handleKindRadioKeydown(e, 2)}
            >
              Auth Code (2FA)
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={formKind === 'ssh_key'}
              tabindex={formKind === 'ssh_key' ? 0 : -1}
              class="seg-option"
              class:selected={formKind === 'ssh_key'}
              disabled={Boolean(editingId)}
              onclick={() => (formKind = 'ssh_key')}
              onkeydown={(e) => handleKindRadioKeydown(e, 3)}
            >
              SSH Key
            </button>
          </div>
        </div>

        {#if formError}
          <div class="inline-banner banner-err" role="alert">
            <span>{formError}</span>
          </div>
        {/if}

        <!-- Auth Code otpauth:// quick-import -->
        {#if formKind === 'auth_code'}
          <div class="otp-import-box">
            <label class="field">
              <span class="field-label">Quick-import <code>otpauth://totp/…</code> URI</span>
              <div class="input-with-btn">
                <input
                  type="text"
                  class="field-control mono-control"
                  bind:value={formOtpUri}
                  placeholder="Paste otpauth://totp/Issuer:user@example.com?secret=JBSWY3DPEHPK3PXP…"
                  autocomplete="off"
                  spellcheck={false}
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
                  class="btn-quiet"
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
            <span class="field-label">Name *</span>
            <input
              type="text"
              class="field-control"
              bind:value={formName}
              placeholder={formKind === 'secret'
                ? 'e.g. Stripe Staging Key…'
                : formKind === 'password'
                  ? 'e.g. GitHub Work…'
                  : formKind === 'ssh_key'
                    ? 'e.g. Tart Ubuntu Dev Key…'
                    : 'e.g. GitHub 2FA…'}
              autocomplete="off"
              required
            />
          </label>
          <div class="field">
            <span class="field-label">Scope</span>
            <ApexSelect
              value={formScope}
              options={scopeSelectOptions}
              ariaLabel="Credential scope"
              onChange={(val) => (formScope = val || 'global')}
            />
          </div>
          <div class="field">
            <span class="field-label">Environment Tag</span>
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
              <span class="field-label">Env Var *</span>
              <input
                type="text"
                class="field-control mono-control"
                bind:value={formEnvVar}
                placeholder="e.g. STRIPE_API_KEY…"
                autocomplete="off"
                spellcheck={false}
                required
              />
            </label>
            <label class="field">
              <span class="field-label">Secret Value {editingId ? '(blank keeps existing)' : '*'}</span>
              <div class="input-with-btn">
                <input
                  type={formShowSecret ? 'text' : 'password'}
                  class="field-control mono-control"
                  bind:value={formSecretValue}
                  placeholder={editingId ? '•••••••• (unchanged)' : 'Enter secret value…'}
                  required={!editingId}
                  autocomplete="off"
                  spellcheck={false}
                />
                <button
                  type="button"
                  class="btn-quiet"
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
              <span class="check-hint">Injects <code>{formEnvVar.trim() || 'ENV_VAR'}</code> into ACP agent processes in matching scope.</span>
            </span>
          </label>
        {:else if formKind === 'password'}
          <div class="form-grid-2">
            <label class="field">
              <span class="field-label">Site Domains * (comma-separated)</span>
              <input
                type="text"
                class="field-control mono-control"
                bind:value={formDomainsText}
                placeholder="github.com, *.myapp.com…"
                autocomplete="off"
                spellcheck={false}
                required
              />
            </label>
            <label class="field">
              <span class="field-label">Username / Email</span>
              <input
                type="text"
                class="field-control"
                bind:value={formUsername}
                placeholder="user@example.com…"
                autocomplete="off"
                spellcheck={false}
              />
            </label>
          </div>

          <div class="form-grid-2">
            <label class="field">
              <span class="field-label">Password {editingId ? '(blank keeps existing)' : '*'}</span>
              <div class="input-with-btn">
                <input
                  type={formShowPassword ? 'text' : 'password'}
                  class="field-control mono-control"
                  bind:value={formPassword}
                  placeholder={editingId ? '•••••••• (unchanged)' : 'Enter password…'}
                  required={!editingId}
                  autocomplete="new-password"
                  spellcheck={false}
                />
                <button
                  type="button"
                  class="btn-quiet"
                  onclick={() => (formShowPassword = !formShowPassword)}
                >
                  {formShowPassword ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
            <div class="field">
              <span class="field-label">Linked Auth Code (optional)</span>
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
              <span class="check-hint">Default off: domain-checked blind browser fill only.</span>
            </span>
          </label>
        {:else if formKind === 'ssh_key'}
          <div class="form-grid-2">
            <label class="field">
              <span class="field-label">SSH Username (optional)</span>
              <input
                type="text"
                class="field-control mono-control"
                bind:value={formUsername}
                placeholder="e.g. admin, ubuntu, dev…"
                autocomplete="off"
                spellcheck={false}
              />
            </label>
            <label class="field">
              <span class="field-label">Allowed Hosts / VMs (comma-separated, optional)</span>
              <input
                type="text"
                class="field-control mono-control"
                bind:value={formAllowedHostsText}
                placeholder="ubuntu-dev, 10.0.0.5, *.internal…"
                autocomplete="off"
                spellcheck={false}
              />
            </label>
          </div>

          <label class="field">
            <span class="field-head-inline">
              <span class="field-label">Private Key PEM {editingId ? '(blank keeps existing)' : '*'}</span>
              <button
                type="button"
                class="btn-ghost tiny"
                onclick={() => (formShowSshPrivateKey = !formShowSshPrivateKey)}
              >
                {formShowSshPrivateKey ? 'Mask PEM' : 'Show PEM'}
              </button>
            </span>
            <textarea
              rows="5"
              class="field-control mono-control pem-textarea"
              class:masked-pem={!formShowSshPrivateKey}
              bind:value={formSshPrivateKey}
              placeholder={editingId
                ? '•••••••• (leave blank to keep existing private key)'
                : '-----BEGIN OPENSSH PRIVATE KEY-----\n…\n-----END OPENSSH PRIVATE KEY-----'}
              required={!editingId}
              spellcheck={false}
              autocomplete="off"
            ></textarea>
          </label>

          <div class="form-grid-2">
            <label class="field">
              <span class="field-label">Passphrase (optional)</span>
              <div class="input-with-btn">
                <input
                  type={formShowSshPassphrase ? 'text' : 'password'}
                  class="field-control mono-control"
                  bind:value={formSshPassphrase}
                  placeholder={editingId ? '•••••••• (unchanged if blank)' : 'Optional key passphrase…'}
                  autocomplete="new-password"
                  spellcheck={false}
                />
                <button
                  type="button"
                  class="btn-quiet"
                  onclick={() => (formShowSshPassphrase = !formShowSshPassphrase)}
                >
                  {formShowSshPassphrase ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
            <label class="field">
              <span class="field-label">Public Key (optional)</span>
              <input
                type="text"
                class="field-control mono-control"
                bind:value={formSshPublicKey}
                placeholder="ssh-ed25519 AAAA… user@host"
                autocomplete="off"
                spellcheck={false}
              />
            </label>
          </div>

          <div class="ssh-isolation-note">
            <strong>Host-Only Isolation:</strong> SSH keys are used exclusively by ApexCode's host-side environment transport (Tart / VM / Remote) and are never readable or executable by agents via MCP.
          </div>
        {:else}
          <div class="form-grid-2">
            <label class="field">
              <span class="field-label">Issuer</span>
              <input
                type="text"
                class="field-control"
                bind:value={formIssuer}
                placeholder="e.g. GitHub, AWS, Cloudflare…"
                autocomplete="off"
              />
            </label>
            <label class="field">
              <span class="field-label">Account</span>
              <input
                type="text"
                class="field-control"
                bind:value={formAccount}
                placeholder="e.g. dev@example.com…"
                autocomplete="off"
                spellcheck={false}
              />
            </label>
          </div>

          <div class="form-grid-2">
            <label class="field">
              <span class="field-label">Base32 Seed {editingId ? '(blank keeps existing)' : '*'}</span>
              <div class="input-with-btn">
                <input
                  type={formShowSeed ? 'text' : 'password'}
                  class="field-control mono-control"
                  bind:value={formSeed}
                  placeholder={editingId ? '•••••••• (unchanged)' : 'JBSWY3DPEHPK3PXP…'}
                  required={!editingId}
                  autocomplete="off"
                  spellcheck={false}
                />
                <button
                  type="button"
                  class="btn-quiet"
                  onclick={() => (formShowSeed = !formShowSeed)}
                >
                  {formShowSeed ? 'Hide' : 'Show'}
                </button>
              </div>
            </label>
            <label class="field">
              <span class="field-label">Site Domains (comma-separated)</span>
              <input
                type="text"
                class="field-control mono-control"
                bind:value={formDomainsText}
                placeholder="github.com, *.example.com…"
                autocomplete="off"
                spellcheck={false}
              />
            </label>
          </div>

          <div class="form-grid-3">
            <div class="field">
              <span class="field-label">Digits</span>
              <ApexSelect
                value={formDigits}
                options={DIGITS_OPTIONS}
                ariaLabel="TOTP digits"
                onChange={(val) => (formDigits = val || '6')}
              />
            </div>
            <label class="field">
              <span class="field-label">Period (seconds)</span>
              <input
                type="number"
                class="field-control mono-control"
                min="1"
                max="300"
                step="1"
                bind:value={formPeriod}
              />
            </label>
            <div class="field">
              <span class="field-label">Algorithm</span>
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
          <span class="field-label">Notes (optional)</span>
          <textarea
            rows="2"
            class="field-control"
            bind:value={formNotes}
            placeholder="Non-secret description for humans & agents…"
          ></textarea>
        </label>

        <div class="form-actions">
          <button
            type="button"
            class="btn-quiet"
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
    </div>
  {:else if activeTab === 'audit'}
    <!-- Audit Log Tab -->
    <div class="vault-scroll">
      <section class="audit-section">
        <div class="audit-head">
          <div class="audit-head-meta">
            <h3 class="section-title">Vault Audit Log</h3>
            <span class="section-subtitle">
              {auditEntries.length} recent {auditEntries.length === 1 ? 'entry' : 'entries'} · zero secret values stored
            </span>
          </div>
          <button type="button" class="btn-quiet compact" disabled={auditLoading} onclick={() => void refreshAudit()}>
            {auditLoading ? 'Refreshing…' : 'Refresh Audit'}
          </button>
        </div>

        {#if auditEntries.length === 0}
          <div class="welcome-wrap">
            <div class="welcome-card compact-card">
              <div class="welcome-title">No audit entries yet</div>
              <div class="welcome-sub">
                Every MCP tool invocation, reveal, password read or denial, and secret execution is recorded here.
              </div>
            </div>
          </div>
        {:else}
          <div class="table-wrap">
            <table class="data-table">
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
                    <td class="col-action"><code class="mono-code">{entry.action}</code></td>
                    <td class="col-cred">
                      <span>{entry.credentialName || entry.credentialId || (entry.credentialIds?.join(', ') ?? '—')}</span>
                      {#if entry.scrubbedCount && entry.scrubbedCount > 0}
                        <span class="pill pill-muted">{entry.scrubbedCount} scrubbed</span>
                      {/if}
                    </td>
                    <td class="col-target" title={entry.detail || entry.target || ''}>
                      <span class="truncate">{entry.target || entry.detail || '—'}</span>
                    </td>
                    <td class="col-outcome">
                      <span
                        class="outcome-pill"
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
    </div>
  {:else if credentials.length === 0}
    <!-- Sleek 1Password/Linear Vault Welcome / Ready Card -->
    <div class="vault-scroll welcome-scroll">
      <div class="welcome-card" data-slot="vault-empty-card">
        <div class="welcome-icon" aria-hidden="true">
          <svg width="26" height="26" viewBox="0 0 24 24" fill="none">
            <path
              d="M12 2.5 19.5 5.5v6.1c0 4.8-3.15 8.2-7.5 9.9-4.35-1.7-7.5-5.1-7.5-9.9V5.5L12 2.5Z"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linejoin="round"
            />
            <rect x="9" y="10.5" width="6" height="4.8" rx="1.2" stroke="currentColor" stroke-width="1.5" />
            <path d="M10.3 10.5V9a1.7 1.7 0 0 1 3.4 0v1.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
          </svg>
        </div>
        <h3 class="welcome-title">Encrypted Local Vault</h3>
        <p class="welcome-sub">
          Store API secrets for blind shell injection, web passwords for domain-checked autofill, live 2FA authenticators, and host-only SSH keys — encrypted locally with AES-256-GCM.
        </p>
        {#if vaultStatus.storageBackend}
          <div class="welcome-backend">
            <span class="status-dot ok" aria-hidden="true"></span>
            <span>Master key protected by <strong>{vaultStatus.storageBackend}</strong></span>
          </div>
        {/if}
        <div class="welcome-primary-row">
          <button type="button" class="btn-primary" onclick={() => openAddForm('secret')}>
            + Add Secret
          </button>
          <button type="button" class="btn-quiet" onclick={() => openAddForm('password')}>
            + Add Password
          </button>
          <button type="button" class="btn-quiet" onclick={() => openAddForm('auth_code')}>
            + Add 2FA Code
          </button>
          <button type="button" class="btn-quiet" onclick={() => openAddForm('ssh_key')}>
            + Add SSH Key
          </button>
        </div>
        <div class="welcome-import-row">
          <button type="button" class="btn-ghost" onclick={() => openImportPanel('browser')}>
            Import Browser Passwords…
          </button>
          <span class="dot-sep" aria-hidden="true">·</span>
          <button type="button" class="btn-ghost" onclick={() => openImportPanel('dotenv')}>
            Import Workspace .env…
          </button>
        </div>
      </div>
    </div>
  {:else if filteredCredentials.length === 0}
    <div class="vault-scroll welcome-scroll">
      <div class="welcome-card compact-card">
        <div class="welcome-title">No matching credentials</div>
        <div class="welcome-sub">Try clearing the search query or switching category filters.</div>
        {#if searchQuery.trim() || activeTab !== 'all'}
          <div class="welcome-primary-row">
            <button
              type="button"
              class="btn-quiet"
              onclick={() => {
                searchQuery = '';
                activeTab = 'all';
              }}
            >
              Reset Filters
            </button>
          </div>
        {/if}
      </div>
    </div>
  {:else}
    <!-- Split Master-Detail Layout -->
    <div class="vault-split" data-slot="vault-split">
      <!-- Recessed Entry List Rail -->
      <aside class="vault-rail" aria-label="Vault credentials">
        <ul bind:this={railListEl} class="rail-list">
          {#each filteredCredentials as cred, idx (cred.id)}
            {@const isSelected = selectedCred?.id === cred.id}
            {@const railLive = cred.kind === 'auth_code' ? liveCodes[cred.id] : undefined}
            <li class="rail-item">
              <button
                type="button"
                class="rail-btn"
                class:selected={isSelected}
                data-state={isSelected ? 'active' : 'inactive'}
                aria-current={isSelected ? 'true' : undefined}
                onclick={() => selectCredential(cred.id)}
                onkeydown={(e) => handleRailKeydown(e, idx)}
              >
                <span class="rail-kind-icon kind-{cred.kind}" aria-hidden="true">
                  {#if cred.kind === 'secret'}
                    <svg width="13" height="13" viewBox="0 0 16 16" fill="none">
                      <circle cx="5.5" cy="8" r="2.75" stroke="currentColor" stroke-width="1.4" />
                      <path d="M8.25 8h5.5m-2 0v2m-1.75-2v1.5" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
                    </svg>
                  {:else if cred.kind === 'password'}
                    <svg width="13" height="13" viewBox="0 0 16 16" fill="none">
                      <rect x="3" y="7" width="10" height="6.5" rx="1.5" stroke="currentColor" stroke-width="1.4" />
                      <path d="M5.5 7V5.25a2.5 2.5 0 0 1 5 0V7" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
                    </svg>
                  {:else if cred.kind === 'ssh_key'}
                    <svg width="13" height="13" viewBox="0 0 16 16" fill="none">
                      <path d="M2.5 4.5 6 8l-3.5 3.5M7.5 11.5h6" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
                    </svg>
                  {:else}
                    <svg width="13" height="13" viewBox="0 0 16 16" fill="none">
                      <circle cx="8" cy="8" r="5.5" stroke="currentColor" stroke-width="1.4" />
                      <path d="M8 5v3.25l2 1.25" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
                    </svg>
                  {/if}
                </span>

                <span class="rail-text">
                  <span class="rail-name truncate">{cred.name}</span>
                  <span class="rail-sub truncate" class:mono-sub={cred.kind === 'secret' || cred.kind === 'ssh_key'}>
                    {credSubtitle(cred)}
                  </span>
                </span>

                {#if cred.kind === 'auth_code' && railLive?.code}
                  <span class="rail-totp">{formatTOTPCode(railLive.code)}</span>
                {:else if cred.envTag}
                  <span class="pill pill-env env-{cred.envTag} rail-env">{cred.envTag}</span>
                {/if}
              </button>
            </li>
          {/each}
        </ul>
      </aside>

      <!-- Detail Canvas -->
      {#if selectedCred}
        {@const cred = selectedCred}
        {@const revealed = revealedById[cred.id] ?? null}
        {@const isRevealing = revealingId === cred.id}
        {@const isDeleting = deletingId === cred.id}
        <section class="vault-detail" aria-label={`Details for ${cred.name}`}>
          <div class="detail-inner">
            <!-- Hero Header -->
            <header class="detail-head">
              <div class="detail-identity">
                <div class="detail-badges">
                  <span class="kind-pill kind-{cred.kind}">{kindLabel(cred.kind)}</span>
                  <span class="pill pill-muted">{formatScopeLabel(cred.scope)}</span>
                  {#if cred.envTag}
                    <span class="pill pill-env env-{cred.envTag}">{cred.envTag}</span>
                  {/if}
                  {#if cred.kind === 'secret' && cred.autoInjectShell}
                    <span class="pill pill-ok" title="Auto-injected into workspace shells">Auto-shell</span>
                  {/if}
                  {#if cred.kind === 'ssh_key'}
                    <span class="pill pill-ok" title="Host-side environment auth only; blocked from agent MCP">
                      Host-Only
                    </span>
                    {#if cred.hasPassphrase}
                      <span class="pill pill-warn" title="Encrypted with passphrase">Passphrase</span>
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
                <h3 class="detail-title">{cred.name}</h3>
              </div>

              <div class="detail-actions">
                {#if cred.kind === 'auth_code'}
                  {@const live = liveCodes[cred.id]}
                  <button
                    type="button"
                    class="btn-primary compact"
                    disabled={!live?.code}
                    onclick={() => live?.code && void copyValue(`code:${cred.id}`, live.code, `Copied 2FA code for ${cred.name}`)}
                  >
                    {copiedKey === `code:${cred.id}` ? 'Copied ✓' : 'Copy Code'}
                  </button>
                  <button
                    type="button"
                    class="btn-quiet compact"
                    disabled={isRevealing}
                    onclick={() => void handleToggleReveal(cred)}
                  >
                    {revealed ? 'Hide Seed' : isRevealing ? '…' : 'Reveal Seed'}
                  </button>
                {:else if cred.kind === 'ssh_key'}
                  {#if cred.sshPublicKey}
                    <button
                      type="button"
                      class="btn-primary compact"
                      onclick={() => void copyValue(`pub:${cred.id}`, cred.sshPublicKey!, `Copied public key for ${cred.name}`)}
                    >
                      {copiedKey === `pub:${cred.id}` ? 'Copied ✓' : 'Copy Public Key'}
                    </button>
                  {/if}
                  <button
                    type="button"
                    class="btn-quiet compact"
                    disabled={isRevealing}
                    onclick={() => void handleToggleReveal(cred)}
                  >
                    {revealed ? 'Hide Key' : isRevealing ? '…' : 'Reveal Key'}
                  </button>
                  <button
                    type="button"
                    class="btn-quiet compact"
                    onclick={() => void handleCopyCredentialSecret(cred)}
                  >
                    {copiedKey === `secret:${cred.id}` ? 'Copied ✓' : 'Copy Private'}
                  </button>
                {:else}
                  <button
                    type="button"
                    class="btn-primary compact"
                    onclick={() => void handleCopyCredentialSecret(cred)}
                  >
                    {copiedKey === `secret:${cred.id}`
                      ? 'Copied ✓'
                      : cred.kind === 'password'
                        ? 'Copy Password'
                        : 'Copy Value'}
                  </button>
                  <button
                    type="button"
                    class="btn-quiet compact"
                    disabled={isRevealing}
                    onclick={() => void handleToggleReveal(cred)}
                  >
                    {revealed ? 'Hide' : isRevealing ? '…' : 'Reveal'}
                  </button>
                {/if}

                <button type="button" class="btn-quiet compact" onclick={() => openEditForm(cred)}>
                  Edit
                </button>

                {#if confirmDeleteId === cred.id}
                  <button
                    type="button"
                    class="btn-danger compact"
                    disabled={isDeleting}
                    onclick={() => void handleDelete(cred)}
                  >
                    {isDeleting ? 'Deleting…' : 'Confirm Delete'}
                  </button>
                  <button
                    type="button"
                    class="btn-ghost compact"
                    disabled={isDeleting}
                    onclick={() => (confirmDeleteId = null)}
                  >
                    Cancel
                  </button>
                {:else}
                  <button
                    type="button"
                    class="btn-danger-ghost compact"
                    onclick={() => (confirmDeleteId = cred.id)}
                  >
                    Delete
                  </button>
                {/if}
              </div>
            </header>

            <!-- Prominent Live TOTP Readout Card for Auth Codes -->
            {#if cred.kind === 'auth_code'}
              {@const live = liveCodes[cred.id]}
              {@const period = live?.period || cred.period || 30}
              {@const rem = remainingSecondsFor(live, nowMs)}
              {@const pct = Math.max(0, Math.min(100, (rem / period) * 100))}
              <div class="totp-hero-card" data-slot="totp-card">
                <div class="totp-hero-top">
                  <div class="totp-identity">
                    <span class="totp-eyebrow">One-Time Verification Code</span>
                    {#if cred.issuer || cred.account}
                      <div class="totp-issuer-line">
                        {#if cred.issuer}<span class="totp-issuer">{cred.issuer}</span>{/if}
                        {#if cred.issuer && cred.account}<span class="meta-sep">·</span>{/if}
                        {#if cred.account}<span class="totp-account">{cred.account}</span>{/if}
                      </div>
                    {/if}
                  </div>
                  {#if live?.code}
                    <span class="totp-timer-pill" class:expiring={rem <= 5}>
                      {rem}s
                    </span>
                  {/if}
                </div>

                {#if live?.error}
                  <div class="totp-err" role="alert">{live.error}</div>
                {:else if live?.code}
                  <div class="totp-code-row">
                    <span class="totp-code" class:expiring={rem <= 5} translate="no">
                      {formatTOTPCode(live.code)}
                    </span>
                    <button
                      type="button"
                      class="btn-soft-accent compact"
                      onclick={() => void copyValue(`code:${cred.id}`, live.code, `Copied 2FA code for ${cred.name}`)}
                    >
                      {copiedKey === `code:${cred.id}` ? 'Copied ✓' : 'Copy'}
                    </button>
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
                      style="transform: scaleX({pct / 100});"
                    ></div>
                  </div>
                {:else}
                  <span class="totp-loading">Generating…</span>
                {/if}
              </div>
            {/if}

            <!-- Structured Details Property Card -->
            <div class="detail-card">
              {#if cred.kind === 'secret'}
                {#if cred.envVar}
                  <div class="prop-row">
                    <span class="prop-label">Env Variable</span>
                    <div class="prop-value-group">
                      <code class="mono-code accent-code">{cred.envVar}</code>
                      <button
                        type="button"
                        class="btn-ghost tiny"
                        onclick={() => void copyValue(`envvar:${cred.id}`, cred.envVar!, `Copied ${cred.envVar}`)}
                      >
                        {copiedKey === `envvar:${cred.id}` ? 'Copied' : 'Copy'}
                      </button>
                    </div>
                  </div>
                {/if}
                <div class="prop-row">
                  <span class="prop-label">Value</span>
                  <div class="prop-value-group">
                    <code class="secret-display" class:revealed={Boolean(revealed?.value)}>
                      {revealed?.value ?? '••••••••••••'}
                    </code>
                  </div>
                </div>
              {:else if cred.kind === 'password'}
                {#if cred.domains && cred.domains.length > 0}
                  <div class="prop-row">
                    <span class="prop-label">Domains</span>
                    <div class="domain-pills">
                      {#each cred.domains as d (d)}
                        <span class="pill pill-domain">{d}</span>
                      {/each}
                    </div>
                  </div>
                {/if}
                <div class="prop-row">
                  <span class="prop-label">Username</span>
                  <div class="prop-value-group">
                    <span class="prop-text">{cred.username || '—'}</span>
                    {#if cred.username}
                      <button
                        type="button"
                        class="btn-ghost tiny"
                        onclick={() => void copyValue(`user:${cred.id}`, cred.username!, 'Copied username')}
                      >
                        {copiedKey === `user:${cred.id}` ? 'Copied' : 'Copy'}
                      </button>
                    {/if}
                  </div>
                </div>
                <div class="prop-row">
                  <span class="prop-label">Password</span>
                  <div class="prop-value-group">
                    <code class="secret-display" class:revealed={Boolean(revealed?.password)}>
                      {revealed?.password ?? '••••••••••••'}
                    </code>
                  </div>
                </div>
                {#if cred.linkedAuthCodeId}
                  <div class="prop-row">
                    <span class="prop-label">Linked 2FA</span>
                    <div class="prop-value-group">
                      <button
                        type="button"
                        class="linked-pill"
                        onclick={() => jumpToCredential(cred.linkedAuthCodeId!)}
                      >
                        {authCodeNameById[cred.linkedAuthCodeId] ?? cred.linkedAuthCodeId} →
                      </button>
                    </div>
                  </div>
                {/if}
              {:else if cred.kind === 'ssh_key'}
                {#if cred.sshKeyFingerprint}
                  <div class="prop-row">
                    <span class="prop-label">Fingerprint</span>
                    <div class="prop-value-group">
                      <code class="secret-display">{cred.sshKeyFingerprint}</code>
                      <button
                        type="button"
                        class="btn-ghost tiny"
                        onclick={() => void copyValue(`fp:${cred.id}`, cred.sshKeyFingerprint!, 'Copied SSH key fingerprint')}
                      >
                        {copiedKey === `fp:${cred.id}` ? 'Copied' : 'Copy'}
                      </button>
                    </div>
                  </div>
                {/if}
                {#if cred.username}
                  <div class="prop-row">
                    <span class="prop-label">Username</span>
                    <span class="prop-text mono-text">{cred.username}</span>
                  </div>
                {/if}
                {#if cred.allowedHosts && cred.allowedHosts.length > 0}
                  <div class="prop-row">
                    <span class="prop-label">Allowed Hosts</span>
                    <div class="domain-pills">
                      {#each cred.allowedHosts as host (host)}
                        <span class="pill pill-domain">{host}</span>
                      {/each}
                    </div>
                  </div>
                {/if}
                {#if cred.sshPublicKey}
                  <div class="prop-row">
                    <span class="prop-label">Public Key</span>
                    <div class="prop-value-group">
                      <code class="secret-display truncate-key" title={cred.sshPublicKey}>
                        {cred.sshPublicKey}
                      </code>
                    </div>
                  </div>
                {/if}
                <div class="prop-row stack-row">
                  <span class="prop-label">Private Key</span>
                  {#if revealed?.sshPrivateKey}
                    <pre class="pem-reveal"><code>{revealed.sshPrivateKey}</code></pre>
                  {:else}
                    <code class="secret-display">•••••••••••• (encrypted PEM)</code>
                  {/if}
                </div>
                {#if cred.hasPassphrase}
                  <div class="prop-row">
                    <span class="prop-label">Passphrase</span>
                    <code class="secret-display" class:revealed={Boolean(revealed?.sshPassphrase)}>
                      {revealed?.sshPassphrase ?? '••••••••••••'}
                    </code>
                  </div>
                {/if}
              {:else}
                {#if cred.domains && cred.domains.length > 0}
                  <div class="prop-row">
                    <span class="prop-label">Domains</span>
                    <div class="domain-pills">
                      {#each cred.domains as d (d)}
                        <span class="pill pill-domain">{d}</span>
                      {/each}
                    </div>
                  </div>
                {/if}
                <div class="prop-row">
                  <span class="prop-label">Base32 Seed</span>
                  <div class="prop-value-group">
                    <code class="secret-display" class:revealed={Boolean(revealed?.seed)}>
                      {revealed?.seed ?? '••••••••••••'}
                    </code>
                    {#if revealed?.seed}
                      <button
                        type="button"
                        class="btn-ghost tiny"
                        onclick={() => void copyValue(`secret:${cred.id}`, revealed.seed!, 'Copied TOTP seed')}
                      >
                        {copiedKey === `secret:${cred.id}` ? 'Copied' : 'Copy Seed'}
                      </button>
                    {/if}
                  </div>
                </div>
                <div class="prop-row">
                  <span class="prop-label">Parameters</span>
                  <span class="prop-text mono-text">
                    {cred.digits || 6} digits · {cred.period || 30}s · {cred.algorithm || 'SHA1'}
                  </span>
                </div>
              {/if}

              {#if cred.notes}
                <div class="prop-row stack-row">
                  <span class="prop-label">Notes</span>
                  <div class="cred-notes">{cred.notes}</div>
                </div>
              {/if}
            </div>
          </div>
        </section>
      {/if}
    </div>
  {/if}

  {#if notice || (importOpen && importMode === 'browser' && browserLaunchNotice)}
    <div class="toast-stack" data-slot="vault-toast-stack" aria-live="polite">
      {#if importOpen && importMode === 'browser' && browserLaunchNotice}
        <div class="floating-toast toast-multiline banner-ok" role="status">
          <span class="toast-check" aria-hidden="true">✓</span>
          <span class="toast-text">{browserLaunchNotice}</span>
          <button
            type="button"
            class="banner-dismiss"
            aria-label="Dismiss notice"
            onclick={() => (browserLaunchNotice = null)}
          >
            ×
          </button>
        </div>
      {/if}
      {#if notice}
        <div class="floating-toast banner-ok" role="status">
          <span class="toast-check" aria-hidden="true">✓</span>
          <span class="toast-text">{notice}</span>
          <button
            type="button"
            class="banner-dismiss"
            aria-label="Dismiss notice"
            onclick={() => (notice = null)}
          >
            ×
          </button>
        </div>
      {/if}
    </div>
  {/if}
</div>

<style>
  .vault-pane {
    position: relative;
    container-type: inline-size;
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

  .vault-pane.embedded {
    border: none;
  }

  /* Header */
  .vault-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 10px;
    padding: 12px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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

  .vault-brand {
    display: inline-flex;
    align-items: center;
    gap: 7px;
  }

  .vault-emblem {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    border-radius: var(--radius-sm, 6px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    flex-shrink: 0;
  }

  .vault-title {
    font-size: 14px;
    font-weight: 650;
    letter-spacing: -0.015em;
    color: var(--fg);
  }

  .vault-counts {
    font-size: 11.5px;
    color: var(--fg-muted);
    font-variant-numeric: tabular-nums;
  }

  /* Buttons */
  .btn-primary,
  .btn-quiet,
  .btn-ghost,
  .btn-soft-accent,
  .btn-danger,
  .btn-danger-ghost,
  .btn-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    border-radius: var(--radius-sm, 6px);
    font-size: 12px;
    font-weight: 500;
    padding: 5px 11px;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn-primary {
    background: var(--accent);
    color: var(--accent-fg, #fff);
    border: 1px solid transparent;
    font-weight: 600;
  }

  .btn-primary:hover:not(:disabled) {
    opacity: 0.92;
    background: var(--accent);
    border-color: transparent;
  }

  .btn-quiet {
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg-muted);
    border: 1px solid var(--border);
  }

  .btn-quiet:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border-strong);
  }

  .btn-quiet.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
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

  .btn-soft-accent {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    border: 1px solid color-mix(in srgb, var(--accent) 26%, transparent);
    font-weight: 600;
  }

  .btn-soft-accent:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    border-color: color-mix(in srgb, var(--accent) 42%, transparent);
  }

  .btn-danger {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
    border: 1px solid color-mix(in srgb, var(--err) 35%, transparent);
    font-weight: 600;
  }

  .btn-danger:hover:not(:disabled) {
    background: color-mix(in srgb, var(--err) 20%, transparent);
    border-color: color-mix(in srgb, var(--err) 50%, transparent);
  }

  .btn-danger-ghost {
    background: transparent;
    color: var(--fg-muted);
    border: 1px solid transparent;
  }

  .btn-danger-ghost:hover:not(:disabled) {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
    border-color: color-mix(in srgb, var(--err) 26%, transparent);
  }

  .btn-icon {
    width: 28px;
    height: 28px;
    padding: 0;
    background: transparent;
    color: var(--fg-muted);
    border: 1px solid transparent;
  }

  .btn-icon:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .compact {
    font-size: 11.5px;
    padding: 4px 9px;
  }

  .tiny {
    font-size: 11px;
    padding: 2px 7px;
  }

  /* MCP Strip */
  .mcp-strip {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 7px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    flex-shrink: 0;
  }

  .mcp-strip-group {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .strip-label {
    font-size: 11px;
    font-weight: 600;
    color: var(--fg-dim);
    letter-spacing: 0.02em;
  }

  .toggle-chip {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 11.5px;
    font-weight: 500;
    padding: 3px 10px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg);
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .toggle-chip:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .toggle-chip.on {
    color: var(--fg);
    background: var(--bg-elevated);
    border-color: var(--border);
  }

  .chip-state {
    font-size: 10.5px;
    color: var(--fg-dim);
  }

  .toggle-chip.on .chip-state {
    color: var(--ok);
    font-weight: 600;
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
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--ok) 22%, transparent);
  }

  .status-dot.err {
    background: var(--err);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--err) 22%, transparent);
  }

  .endpoint-pill {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-muted);
    padding: 2px 8px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .strip-err {
    font-size: 11.5px;
    color: var(--err);
  }

  /* Filter Bar */
  .filter-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
    padding: 8px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 12px;
    font-weight: 500;
    padding: 4px 10px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .filter-tab:hover:not(.selected) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: transparent;
  }

  .filter-tab.selected {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    font-weight: 600;
    border-color: transparent;
  }

  .tab-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    opacity: 0.78;
  }

  .search-wrap {
    position: relative;
    display: flex;
    align-items: center;
    min-width: 190px;
    max-width: 280px;
    flex: 1 1 190px;
  }

  .search-icon {
    position: absolute;
    left: 10px;
    color: var(--fg-dim);
    pointer-events: none;
  }

  .search-input {
    width: 100%;
    font-size: 12px;
    padding: 5px 10px 5px 29px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .search-input:focus-visible {
    outline: none;
    background: var(--bg);
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  /* Banners */
  .banner,
  .inline-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    font-size: 12px;
    flex-shrink: 0;
  }

  .banner {
    padding: 8px 16px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .inline-banner {
    padding: 8px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid transparent;
  }

  .banner-err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 26%, transparent);
  }

  .toast-stack {
    position: absolute;
    left: 16px;
    right: 16px;
    bottom: 16px;
    z-index: 35;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 8px;
    pointer-events: none;
  }

  .floating-toast {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    max-width: min(560px, 100%);
    padding: 7px 10px 7px 13px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid transparent;
    font-size: 12px;
    line-height: 1.35;
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
    backdrop-filter: blur(8px);
    pointer-events: auto;
  }

  .floating-toast.toast-multiline {
    border-radius: var(--radius-lg, 12px);
  }

  .floating-toast.banner-ok {
    color: var(--fg);
    background: color-mix(in srgb, var(--ok) 14%, var(--bg-surface, var(--bg-elevated)));
    border-color: color-mix(in srgb, var(--ok) 36%, transparent);
  }

  .toast-check {
    color: var(--ok);
    font-weight: 700;
    flex-shrink: 0;
  }

  .toast-text {
    min-width: 0;
    word-break: break-word;
  }

  .banner-dismiss {
    border: 0;
    background: transparent;
    padding: 2px 6px;
    border-radius: var(--radius-xs, 4px);
    color: inherit;
    font-size: 14px;
    line-height: 1;
    cursor: pointer;
  }

  .banner-dismiss:hover {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  /* Soft Pills */
  .pill {
    display: inline-flex;
    align-items: center;
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    line-height: 1.35;
  }

  .pill-backend {
    color: var(--fg);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .pill-accent {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .pill-ok {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .pill-warn {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .pill-muted {
    color: var(--fg-dim);
  }

  .pill-domain {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .pill-env.env-prod {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
  }

  .pill-env.env-staging {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .pill-env.env-dev {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  /* Full-pane Scroll Containers */
  .vault-scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 18px 20px 28px;
  }

  .welcome-scroll {
    display: flex;
    align-items: center;
    justify-content: center;
  }

  /* Centered Elevated Welcome / Ready Card */
  .welcome-wrap {
    display: flex;
    justify-content: center;
    padding: 20px 0;
  }

  .welcome-card {
    width: 100%;
    max-width: 520px;
    padding: 28px 26px;
    border-radius: var(--radius-xl, 14px);
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: 12px;
  }

  .welcome-card.compact-card {
    max-width: 440px;
    padding: 24px 22px;
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .welcome-icon {
    width: 48px;
    height: 48px;
    border-radius: var(--radius-lg, 12px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    display: flex;
    align-items: center;
    justify-content: center;
  }

  .welcome-title {
    margin: 0;
    font-size: 17px;
    font-weight: 650;
    letter-spacing: -0.02em;
    color: var(--fg);
    text-wrap: balance;
  }

  .welcome-sub {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.55;
    color: var(--fg-muted);
    max-width: 44ch;
    text-wrap: pretty;
  }

  .welcome-backend {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    font-size: 11.5px;
    color: var(--fg-muted);
    padding: 4px 12px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .welcome-backend strong {
    color: var(--fg);
    font-weight: 600;
  }

  .welcome-primary-row {
    display: flex;
    flex-wrap: wrap;
    justify-content: center;
    gap: 8px;
    padding-top: 6px;
  }

  .welcome-import-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    justify-content: center;
    gap: 4px;
    padding-top: 4px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    width: 100%;
  }

  .dot-sep {
    color: var(--fg-dim);
  }

  /* Split Master-Detail Layout */
  .vault-split {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    overflow: hidden;
  }

  .vault-rail {
    width: clamp(220px, 32%, 290px);
    flex-shrink: 0;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 8px;
  }

  .rail-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .rail-btn {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 9px;
    padding: 8px 9px;
    border: 1px solid transparent;
    border-radius: var(--radius-md, 8px);
    background: transparent;
    color: var(--fg);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .rail-btn:hover:not(.selected) {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .rail-btn.selected {
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-xs, 0 1px 2px rgba(0, 0, 0, 0.14));
  }

  .rail-kind-icon {
    width: 26px;
    height: 26px;
    border-radius: var(--radius-sm, 6px);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
  }

  .rail-kind-icon.kind-secret,
  .rail-kind-icon.kind-ssh_key {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .rail-kind-icon.kind-password {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .rail-kind-icon.kind-auth_code {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .rail-text {
    display: flex;
    flex-direction: column;
    gap: 1px;
    flex: 1 1 auto;
    min-width: 0;
  }

  .rail-name {
    font-size: 12.5px;
    font-weight: 550;
    color: var(--fg);
    line-height: 1.3;
  }

  .rail-sub {
    font-size: 11px;
    color: var(--fg-dim);
    line-height: 1.3;
  }

  .rail-sub.mono-sub {
    font-family: var(--font-mono);
    font-size: 10.5px;
  }

  .rail-totp {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 11px;
    font-weight: 600;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    padding: 2px 6px;
    border-radius: var(--radius-xs, 4px);
    flex-shrink: 0;
  }

  .rail-env {
    font-size: 10px;
    padding: 1px 6px;
    flex-shrink: 0;
  }

  /* Detail Canvas */
  .vault-detail {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 20px 24px 32px;
    background: var(--bg);
  }

  .detail-inner {
    max-width: 680px;
    width: 100%;
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .detail-head {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .detail-identity {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .detail-badges {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 5px;
  }

  .kind-pill {
    font-size: 10.5px;
    font-weight: 650;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    letter-spacing: 0.02em;
  }

  .kind-pill.kind-secret,
  .kind-pill.kind-ssh_key {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .kind-pill.kind-password {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .kind-pill.kind-auth_code {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .detail-title {
    margin: 0;
    font-size: 18px;
    font-weight: 650;
    letter-spacing: -0.02em;
    line-height: 1.25;
    color: var(--fg);
    text-wrap: balance;
    word-break: break-word;
  }

  .detail-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  /* TOTP Live Hero Card */
  .totp-hero-card {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 16px 18px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .totp-hero-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 10px;
  }

  .totp-identity {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .totp-eyebrow {
    font-size: 11px;
    font-weight: 600;
    color: var(--fg-dim);
    letter-spacing: 0.02em;
  }

  .totp-issuer-line {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    font-size: 12.5px;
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

  .totp-timer-pill {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 12px;
    font-weight: 600;
    color: var(--fg-muted);
    background: var(--bg);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .totp-timer-pill.expiring {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-color: color-mix(in srgb, var(--warn) 30%, transparent);
  }

  .totp-code-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
  }

  .totp-code {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 28px;
    font-weight: 700;
    letter-spacing: 0.1em;
    color: var(--accent);
    line-height: 1.15;
  }

  .totp-code.expiring {
    color: var(--warn);
  }

  .totp-bar-track {
    width: 100%;
    height: 4px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    overflow: hidden;
  }

  .totp-bar-fill {
    width: 100%;
    height: 100%;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent);
    transform-origin: left center;
    transition:
      transform 250ms linear,
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .totp-bar-fill.expiring {
    background: var(--warn);
  }

  .totp-loading {
    font-size: 12.5px;
    color: var(--fg-dim);
  }

  .totp-err {
    font-size: 12px;
    color: var(--err);
  }

  /* Property Card */
  .detail-card {
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    overflow: hidden;
  }

  .prop-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px 14px;
    padding: 11px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .prop-row:last-child {
    border-bottom: 0;
  }

  .prop-row.stack-row {
    flex-direction: column;
    align-items: stretch;
    gap: 7px;
  }

  .prop-label {
    font-size: 11.5px;
    font-weight: 500;
    color: var(--fg-dim);
    min-width: 96px;
    flex-shrink: 0;
  }

  .prop-value-group {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    flex: 1 1 200px;
    min-width: 0;
  }

  .prop-text {
    font-size: 12.5px;
    color: var(--fg);
    word-break: break-word;
  }

  .mono-text {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 12px;
  }

  .mono-code {
    font-family: var(--font-mono);
    font-size: 11.5px;
    padding: 2px 7px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    color: var(--fg);
  }

  .mono-code.accent-code {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .domain-pills {
    display: flex;
    flex-wrap: wrap;
    gap: 5px;
    flex: 1 1 200px;
  }

  .linked-pill {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-size: 11.5px;
    font-weight: 600;
    padding: 3px 10px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid color-mix(in srgb, var(--accent) 26%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .linked-pill:hover {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
  }

  .secret-display {
    font-family: var(--font-mono);
    font-size: 12px;
    padding: 3px 8px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    word-break: break-all;
  }

  .secret-display.revealed {
    color: var(--fg);
    border-color: var(--border);
  }

  .truncate-key {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .pem-reveal {
    margin: 0;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11px;
    line-height: 1.5;
    max-height: 180px;
    overflow: auto;
    overscroll-behavior: contain;
    white-space: pre;
    width: 100%;
  }

  .cred-notes {
    font-size: 12.5px;
    line-height: 1.55;
    color: var(--fg-muted);
    white-space: pre-wrap;
    word-break: break-word;
  }

  /* Forms & Import Wizard Sheet */
  .sheet-card {
    max-width: 920px;
    width: 100%;
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    gap: 14px;
    padding: 18px 20px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .cred-form {
    max-width: 780px;
  }

  .sheet-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 10px;
    padding-bottom: 10px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .sheet-title {
    margin: 0;
    font-size: 15px;
    font-weight: 650;
    letter-spacing: -0.015em;
    color: var(--fg);
    text-wrap: balance;
  }

  .segmented-switch {
    display: inline-flex;
    flex-wrap: wrap;
    gap: 2px;
    padding: 3px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .seg-option {
    font-size: 11.5px;
    font-weight: 500;
    padding: 4px 10px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .seg-option:hover:not(:disabled):not(.selected) {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .seg-option.selected {
    background: var(--bg-elevated);
    color: var(--fg);
    font-weight: 600;
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-xs, 0 1px 2px rgba(0, 0, 0, 0.14));
  }

  .otp-import-box {
    padding: 12px 14px;
    border-radius: var(--radius-md, 8px);
    border: 1px dashed var(--border-strong);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .form-grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 12px;
  }

  .form-grid-3 {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 12px;
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: 5px;
    min-width: 0;
  }

  .field-label {
    font-size: 11.5px;
    font-weight: 500;
    color: var(--fg-muted);
  }

  .field-label code {
    font-family: var(--font-mono);
    font-size: 11px;
  }

  .field-control {
    width: 100%;
    min-width: 0;
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm, 6px);
    color: var(--fg);
    padding: 6px 10px;
    font-size: 12.5px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .mono-control {
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .field-control:focus-visible {
    outline: none;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .input-with-btn {
    display: flex;
    gap: 6px;
    align-items: stretch;
  }

  .input-with-btn .field-control {
    flex: 1;
    min-width: 0;
  }

  .field-head-inline {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .pem-textarea {
    line-height: 1.45;
    resize: vertical;
  }

  .pem-textarea.masked-pem {
    -webkit-text-security: disc;
  }

  .ssh-isolation-note {
    font-size: 12px;
    color: var(--fg-muted);
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    line-height: 1.45;
  }

  .check-row {
    display: flex;
    align-items: flex-start;
    gap: 9px;
    font-size: 12px;
    color: var(--fg);
    cursor: pointer;
    padding: 10px 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .check-row input[type='checkbox'] {
    margin-top: 2px;
    flex-shrink: 0;
  }

  .check-hint {
    display: block;
    font-size: 11.5px;
    color: var(--fg-muted);
    margin-top: 2px;
    line-height: 1.4;
  }

  .check-hint code {
    font-family: var(--font-mono);
    font-size: 11px;
  }

  .form-actions {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
    padding-top: 6px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  /* Import Wizard Components */
  .import-head-left {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 12px;
  }

  .import-head-right {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .import-instructions {
    margin: 0;
    font-size: 12.5px;
    color: var(--fg-muted);
    line-height: 1.5;
  }

  .import-instructions code {
    font-family: var(--font-mono);
    font-size: 11.5px;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    color: var(--fg);
  }

  .auto-box {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .auto-box-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
  }

  .auto-box-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
  }

  .auto-box-actions {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .auto-empty {
    font-size: 12px;
    color: var(--fg-dim);
    line-height: 1.45;
  }

  .auto-empty code {
    font-family: var(--font-mono);
    font-size: 11.5px;
  }

  .browser-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
    gap: 10px;
  }

  .browser-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-surface, var(--bg-elevated));
  }

  .browser-card.not-installed {
    opacity: 0.7;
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
    font-size: 12.5px;
    color: var(--fg);
  }

  .browser-steps {
    font-size: 11.5px;
    color: var(--fg-muted);
    line-height: 1.4;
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
    padding: 9px 11px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-surface, var(--bg-elevated));
  }

  .discovered-row.selected {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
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
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
  }

  .file-dropzone {
    position: relative;
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1.5px dashed var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .file-dropzone.drop-active {
    border-color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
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

  .dropzone-hint {
    font-size: 12px;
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
    gap: 10px;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .import-summary-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .import-total-note {
    font-size: 11.5px;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .import-table-wrap {
    max-height: 220px;
    overflow-y: auto;
    overscroll-behavior: contain;
    background: var(--bg);
  }

  .import-warnings {
    margin: 0;
    padding-left: 16px;
    font-size: 11.5px;
    color: var(--warn);
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  /* Audit Log & Tables */
  .audit-section {
    max-width: 980px;
    width: 100%;
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .audit-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
  }

  .audit-head-meta {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 10px;
  }

  .section-title {
    margin: 0;
    font-size: 15px;
    font-weight: 650;
    color: var(--fg);
  }

  .section-subtitle {
    font-size: 12px;
    color: var(--fg-muted);
    font-variant-numeric: tabular-nums;
  }

  .table-wrap {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    overflow-x: auto;
    background: var(--bg-surface, var(--bg-elevated));
  }

  .data-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 12px;
  }

  .data-table th,
  .data-table td {
    text-align: left;
    padding: 8px 11px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    vertical-align: middle;
  }

  .data-table tbody tr:last-child td {
    border-bottom: 0;
  }

  .data-table th {
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    font-weight: 600;
    font-size: 11px;
    letter-spacing: 0.02em;
  }

  .data-table tbody tr:hover td {
    background: var(--bg-hover);
  }

  .col-time {
    font-family: var(--font-mono);
    font-size: 11px;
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

  .mono-cell {
    font-family: var(--font-mono);
    font-size: 11.5px;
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

  .col-outcome {
    white-space: nowrap;
  }

  .outcome-pill {
    display: inline-flex;
    align-items: center;
    font-size: 10.5px;
    font-weight: 600;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    text-transform: capitalize;
  }

  .outcome-ok {
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .outcome-denied {
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .outcome-error {
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    color: var(--err);
  }

  .truncate {
    display: block;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .btn-primary:focus-visible,
  .btn-quiet:focus-visible,
  .btn-ghost:focus-visible,
  .btn-soft-accent:focus-visible,
  .btn-danger:focus-visible,
  .btn-danger-ghost:focus-visible,
  .btn-icon:focus-visible,
  .toggle-chip:focus-visible,
  .filter-tab:focus-visible,
  .rail-btn:focus-visible,
  .seg-option:focus-visible,
  .linked-pill:focus-visible,
  .banner-dismiss:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  /* Responsive adaptation for narrow modal / split pane containers */
  @container (max-width: 639px) {
    .vault-split {
      flex-direction: column;
    }

    .vault-rail {
      width: 100%;
      max-height: 190px;
      border-right: 0;
      border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    }

    .vault-detail {
      padding: 14px 16px 24px;
    }

    .form-grid-2,
    .form-grid-3 {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 720px) {
    .form-grid-2,
    .form-grid-3 {
      grid-template-columns: 1fr;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .btn-primary,
    .btn-quiet,
    .btn-ghost,
    .btn-soft-accent,
    .btn-danger,
    .btn-danger-ghost,
    .btn-icon,
    .toggle-chip,
    .filter-tab,
    .search-input,
    .rail-btn,
    .totp-bar-fill,
    .linked-pill,
    .seg-option,
    .field-control,
    .file-dropzone {
      transition: none;
    }
  }
</style>
