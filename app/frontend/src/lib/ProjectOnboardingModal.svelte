<script lang="ts">
  import ApexSelect, { type ApexSelectOption } from './ApexSelect.svelte';
  import { formatError, type BackendClient } from './backend';
  import {
    checkEnvAllowlistEntryWarning,
    checkGuestPathWarning,
    checkHelperPathWarning,
    checkMountBoundaryWarning,
    checkSandboxDenyPathWarning,
    checkSandboxReadOnlyPathWarning,
    checkSandboxWritablePathWarning,
    envStateLabel,
    envStateTone,
    formatBytes,
    formatMountSpec,
    formatSandboxBadge,
    HELPER_MODE_OPTIONS,
    HOST_KEY_POLICY_OPTIONS,
    isActiveSandboxMode,
    isNonLocalTarget,
    isValidHostFingerprint,
    isValidRemoteDaemonAddr,
    parseEnvAllowlistInput,
    parseMountInput,
    parsePathListInput,
    SANDBOX_MODE_OPTIONS,
    SANDBOX_NETWORK_OPTIONS,
    truncateSha256,
    type MountRow,
  } from './env';
  import { effortsForModel, modelsForHarness } from './models';
  import {
    buildPreviewConfig,
    computeInitialOffloadTarget,
    computeRestoreLocalOffloadTargets,
    deriveProjectNameFromPathOrUrl,
    formatConfigPreviewJson,
    formatEnvSummary,
    mergeProjectConfigForManage,
    normalizeEnvForPayload,
    parseTagsInput,
    PROJECT_ENV_OPTIONS,
    PROJECT_WORKFLOW_OPTIONS,
    slugifyProjectName,
    suggestOffloadPath,
    validateEnvironmentConfigInput,
    validateOnboardingStep,
    type ProjectModalMode,
    type ProjectModalTab,
    type ProjectOnboardingStep,
  } from './onboarding';
  import type {
    AgentInfo,
    EnvironmentDiscovery,
    EnvironmentProbeResult,
    EnvironmentStatus,
    HelperBootstrapResult,
    HelperBundleInfo,
    HelperMode,
    HostKeyPolicy,
    ModelRepositorySnapshot,
    OffloadApexStateResult,
    OnboardProjectRequest,
    OnboardProjectResult,
    ProjectConfigSnapshot,
    ProjectEnvTarget,
    ProjectEnvironmentConfig,
    ProjectInspection,
    ProjectSourceMode,
    ProjectStateMode,
    ProjectWorkflowMode,
    RelocateMode,
    RelocateWorkspaceResult,
    SandboxCapabilities,
    SandboxMode,
    SandboxNetworkPolicy,
    UIPrefs,
    VaultCredentialSummary,
    Workspace,
  } from './types';

  interface Props {
    open: boolean;
    mode: ProjectModalMode;
    initialTab?: ProjectModalTab;
    initialForceStopPrompt?: boolean;
    openSeq?: number;
    workspace?: Workspace | null;
    client: BackendClient;
    prefs: UIPrefs;
    agents: AgentInfo[];
    modelRepo?: ModelRepositorySnapshot | null;
    onClose: () => void;
    onCompleteOnboarding: (
      result: OnboardProjectResult,
      options: { runInit: boolean; harness?: string; model?: string; effort?: string },
    ) => void;
    onProjectUpdated?: (workspace?: Workspace) => void;
  }

  let {
    open,
    mode,
    initialTab = 'config',
    initialForceStopPrompt = false,
    openSeq = 0,
    workspace = null,
    client,
    prefs,
    agents,
    modelRepo = null,
    onClose,
    onCompleteOnboarding,
    onProjectUpdated,
  }: Props = $props();

  // --- Shared UI state ---
  let busy = $state(false);
  let error = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let showJsonPreview = $state(false);

  $effect(() => {
    if (!notice) return;
    const timer = setTimeout(() => {
      notice = null;
    }, 4000);
    return () => clearTimeout(timer);
  });

  // --- Onboard Wizard state ---
  let step = $state<ProjectOnboardingStep>(1);
  let source = $state<ProjectSourceMode>('existing');
  let existingPath = $state('');
  let parentDir = $state('');
  let cloneUrl = $state('');
  let projectName = $state('');
  let initGit = $state(true);

  let inspecting = $state(false);
  let inspection = $state<ProjectInspection | null>(null);
  let inspectError = $state<string | null>(null);
  let inspectSeq = 0;

  let stateMode = $state<ProjectStateMode>('local');
  let offloadStateDir = $state('');
  let offloadWorkersDir = $state('');
  let skillsDir = $state('');
  let rootConfigFile = $state(false);
  let migrateExistingState = $state(true);
  let writeConfig = $state(true);

  let description = $state('');
  let tagsText = $state('');
  let workflow = $state<ProjectWorkflowMode>('');
  let defaultHarness = $state('');
  let defaultModel = $state('');
  let defaultEffort = $state('');
  let envTarget = $state<ProjectEnvTarget>('local');
  let envDistro = $state('');
  let envVmName = $state('');
  let envHost = $state('');
  let envUser = $state('');
  let envPort = $state('');
  let envWorkDir = $state('');
  let envCredentialId = $state('');
  let envHostKeyPolicy = $state<HostKeyPolicy>('accept-new');
  let envKnownHostsPath = $state('');
  let envHostFingerprint = $state('');
  let envAutoStart = $state(false);
  let envForwardMcp = $state(false);
  let envForwardMcpTouched = $state(false);
  let envHeadless = $state(true);
  let envAllowlistText = $state('');
  let envMounts = $state<MountRow[]>([]);
  let envSandboxMode = $state<SandboxMode>('off');
  let envSandboxNetwork = $state<SandboxNetworkPolicy>('');
  let envSandboxScrubEnv = $state(true);
  let envSandboxAllowFallback = $state(false);
  let envSandboxWritablePathsText = $state('');
  let envSandboxReadOnlyPathsText = $state('');
  let envSandboxDenyPathsText = $state('');
  let envHelperMode = $state<HelperMode>('auto');
  let envHelperPath = $state('');
  let envRemoteDaemonAddr = $state('');
  let envRemoteTlsCaCert = $state('');

  // --- Environment discovery, credentials & live lifecycle state ---
  let envDiscovery = $state<EnvironmentDiscovery | null>(null);
  let envDiscoveryLoading = $state(false);
  let vaultCredentials = $state<VaultCredentialSummary[]>([]);
  let envStatus = $state<EnvironmentStatus | null>(null);
  let envStatusLoading = $state(false);
  let envActionBusy = $state<'start' | 'stop' | 'probe' | 'attach' | 'bootstrap' | null>(null);
  let envForceStopPending = $state(false);
  let envProbeResult = $state<EnvironmentProbeResult | null>(null);
  let helperBundle = $state<HelperBundleInfo | null>(null);
  let helperBundleLoading = $state(false);
  let sandboxCaps = $state<SandboxCapabilities | null>(null);
  let sandboxCapsLoading = $state(false);
  let helperBootstrapResult = $state<HelperBootstrapResult | null>(null);
  let envDiscoverySeq = 0;
  let envStatusSeq = 0;
  let helperBundleSeq = 0;
  let sandboxCapsSeq = 0;

  // --- Manage Mode state ---
  let activeTab = $state<ProjectModalTab>('config');
  let selectedRepoRoot = $state('');
  let configLoading = $state(false);
  let configSnapshot = $state<ProjectConfigSnapshot | null>(null);
  let configSeq = 0;

  // Manage: Offload tab state
  let offloadTargetStateDir = $state('');
  let offloadTargetWorkersDir = $state('');
  let offloadCopyOnly = $state(false);
  let offloadUseRootFile = $state(true);
  let offloadResult = $state<OffloadApexStateResult | null>(null);

  // Manage: Relocate tab state
  let relocateMode = $state<RelocateMode>('move');
  let relocateTargetDir = $state('');
  let relocateTargetIsParent = $state(true);
  let relocateUpdateConfig = $state(true);
  let relocateResult = $state<RelocateWorkspaceResult | null>(null);

  // --- Derived values ---

  let effectiveProjectName = $derived.by(() => {
    if (projectName.trim()) return projectName.trim();
    if (source === 'existing') {
      return inspection?.name || deriveProjectNameFromPathOrUrl(existingPath) || 'project';
    }
    if (source === 'clone') {
      return deriveProjectNameFromPathOrUrl(cloneUrl) || 'project';
    }
    return 'project';
  });

  let effectiveOffloadRoot = $derived(
    prefs.defaultOffloadRoot?.trim() || inspection?.defaultOffloadRoot?.trim() || '',
  );

  let suggestedOffloadDir = $derived.by(() => {
    if (inspection?.suggestedOffloadDir && source === 'existing') {
      return inspection.suggestedOffloadDir;
    }
    return suggestOffloadPath(effectiveOffloadRoot, effectiveProjectName);
  });

  let harnessSelectOptions = $derived<ApexSelectOption[]>([
    { value: '', label: 'Global default' },
    ...agents.map((a) => ({
      value: a.id,
      label: a.name,
      detail: a.available ? a.badge : `${a.badge} (missing)`,
    })),
  ]);

  let resolvedHarnessForModels = $derived(
    defaultHarness || prefs.defaultHarness || agents[0]?.id || 'agy',
  );

  let modelSelectOptions = $derived.by<ApexSelectOption[]>(() => {
    const list = modelsForHarness(resolvedHarnessForModels, modelRepo);
    const opts: ApexSelectOption[] = [{ value: '', label: 'Harness default' }];
    for (const m of list) {
      opts.push({ value: m.value, label: m.label });
    }
    if (defaultModel && !opts.some((o) => o.value === defaultModel)) {
      opts.push({ value: defaultModel, label: defaultModel });
    }
    return opts;
  });

  let effortSelectOptions = $derived.by<ApexSelectOption[]>(() => {
    const list = effortsForModel(resolvedHarnessForModels, defaultModel, modelRepo);
    const opts: ApexSelectOption[] = [{ value: '', label: 'Harness default' }];
    for (const ef of list) {
      if (ef.value) opts.push({ value: ef.value, label: ef.label });
    }
    if (defaultEffort && !opts.some((o) => o.value === defaultEffort)) {
      opts.push({ value: defaultEffort, label: defaultEffort });
    }
    return opts;
  });

  let envCredentialOptions = $derived.by<ApexSelectOption[]>(() => {
    const allowSecret = envTarget === 'remote';
    const eligible = vaultCredentials.filter(
      (c) =>
        c.kind === 'ssh_key' ||
        c.kind === 'password' ||
        (allowSecret && c.kind === 'secret' && !c.autoInjectShell),
    );
    const opts: ApexSelectOption[] = [
      { value: '', label: 'None (default SSH / agentless)' },
    ];
    for (const c of eligible) {
      const kindTag =
        c.kind === 'ssh_key' ? 'SSH Key' : c.kind === 'secret' ? 'Secret' : 'Password';
      const scopeTag = !c.scope || c.scope === 'global' ? 'global' : 'workspace';
      const detail = [kindTag, scopeTag, c.username ? `user:${c.username}` : '']
        .filter(Boolean)
        .join(' · ');
      opts.push({
        value: c.id,
        label: c.name,
        detail,
      });
    }
    if (envCredentialId && !opts.some((o) => o.value === envCredentialId)) {
      opts.push({
        value: envCredentialId,
        label: envCredentialId,
        detail: 'configured credential ID',
      });
    }
    return opts;
  });

  let wslDistroOptions = $derived.by<ApexSelectOption[]>(() => {
    const opts: ApexSelectOption[] = [{ value: '', label: 'Custom / Default distro' }];
    for (const d of envDiscovery?.wslDistros ?? []) {
      const details = [d.state || 'unknown', d.version ? `v${d.version}` : '', d.default ? 'default' : '']
        .filter(Boolean)
        .join(' · ');
      opts.push({
        value: d.name,
        label: d.name,
        detail: details,
      });
    }
    if (envDistro && !opts.some((o) => o.value === envDistro)) {
      opts.push({ value: envDistro, label: envDistro, detail: 'custom' });
    }
    return opts;
  });

  let tartVmOptions = $derived.by<ApexSelectOption[]>(() => {
    const opts: ApexSelectOption[] = [{ value: '', label: 'Select Tart VM or type below' }];
    for (const vm of envDiscovery?.tartVms ?? []) {
      const details = [vm.state || 'unknown', vm.ip || '', vm.diskGb ? `${vm.diskGb}GB` : '']
        .filter(Boolean)
        .join(' · ');
      opts.push({
        value: vm.name,
        label: vm.name,
        detail: details,
      });
    }
    if (envVmName && !opts.some((o) => o.value === envVmName)) {
      opts.push({ value: envVmName, label: envVmName, detail: 'custom' });
    }
    return opts;
  });

  let hostKeyPolicyOptions = $derived<ApexSelectOption[]>(
    HOST_KEY_POLICY_OPTIONS.map((o) => ({
      value: o.value,
      label: o.label,
      detail: o.detail,
    })),
  );

  let envAllowlistEntries = $derived(parseEnvAllowlistInput(envAllowlistText));
  let envAllowlistWarnings = $derived(
    envAllowlistEntries
      .map((name) => checkEnvAllowlistEntryWarning(name))
      .filter((w): w is string => Boolean(w)),
  );

  let envMountSpecs = $derived(
    envMounts.map((row) => formatMountSpec(row)).filter(Boolean),
  );

  let hasMountBoundaryIssue = $derived(
    envMounts.some(
      (row) =>
        Boolean(checkMountBoundaryWarning(row.hostPath)) ||
        Boolean(checkGuestPathWarning(row.guestPath)),
    ),
  );

  let sandboxWritablePaths = $derived(parsePathListInput(envSandboxWritablePathsText));
  let sandboxReadOnlyPaths = $derived(parsePathListInput(envSandboxReadOnlyPathsText));
  let sandboxDenyPaths = $derived(parsePathListInput(envSandboxDenyPathsText));
  let sandboxWritableWarnings = $derived(
    sandboxWritablePaths
      .map((p) => checkSandboxWritablePathWarning(p))
      .filter((w): w is string => Boolean(w)),
  );
  let sandboxReadOnlyWarnings = $derived(
    sandboxReadOnlyPaths
      .map((p) => checkSandboxReadOnlyPathWarning(p))
      .filter((w): w is string => Boolean(w)),
  );
  let sandboxDenyWarnings = $derived(
    sandboxDenyPaths
      .map((p) => checkSandboxDenyPathWarning(p))
      .filter((w): w is string => Boolean(w)),
  );
  let helperPathWarning = $derived(
    isNonLocalTarget(envTarget) ? checkHelperPathWarning(envHelperPath) : null,
  );
  let activeSandboxModeOption = $derived(
    SANDBOX_MODE_OPTIONS.find((o) => o.value === envSandboxMode) ?? SANDBOX_MODE_OPTIONS[0],
  );
  let activeHelperModeOption = $derived(
    HELPER_MODE_OPTIONS.find((o) => o.value === envHelperMode) ?? HELPER_MODE_OPTIONS[0],
  );
  let sandboxHelperConflict = $derived(
    isNonLocalTarget(envTarget) && isActiveSandboxMode(envSandboxMode) && envHelperMode === 'off',
  );
  let remoteDaemonAddrInvalid = $derived(
    envTarget === 'remote' &&
      envRemoteDaemonAddr.trim() !== '' &&
      !isValidRemoteDaemonAddr(envRemoteDaemonAddr),
  );
  let verifiedBundledHelpersCount = $derived(
    (helperBundle?.binaries ?? []).filter((b) => b.verified).length,
  );
  let effectiveLiveSandboxBackend = $derived(
    sandboxCaps?.backend || envStatus?.sandboxBackend || '',
  );
  let canBootstrapHelper = $derived(
    Boolean(workspace?.id) && isNonLocalTarget(envStatus?.target || envTarget),
  );

  let rawEnvFormConfig = $derived.by<ProjectEnvironmentConfig>(() => {
    const parsedPort = envPort.trim() ? Number(envPort.trim()) : undefined;
    const isNonLocal = isNonLocalTarget(envTarget);
    return {
      target: envTarget,
      distro: envDistro,
      vmName: envVmName,
      host: envHost,
      user: envUser,
      port: Number.isFinite(parsedPort) ? parsedPort : undefined,
      workDir: envWorkDir,
      mounts: isNonLocal ? envMountSpecs : [],
      credentialId: isNonLocal ? envCredentialId : '',
      hostKeyPolicy: isNonLocal ? envHostKeyPolicy : '',
      knownHostsPath: isNonLocal ? envKnownHostsPath : '',
      hostFingerprint: isNonLocal ? envHostFingerprint : '',
      forwardMcp: isNonLocal ? envForwardMcp : undefined,
      autoStart: isNonLocal ? envAutoStart : false,
      headless: envTarget === 'tart' ? envHeadless : undefined,
      envAllowlist: isNonLocal ? envAllowlistEntries : [],
      sandbox: isActiveSandboxMode(envSandboxMode)
        ? {
            mode: envSandboxMode,
            network: envSandboxNetwork,
            readOnlyPaths: sandboxReadOnlyPaths,
            writablePaths: sandboxWritablePaths,
            denyPaths: sandboxDenyPaths,
            scrubEnv: envSandboxScrubEnv,
            allowFallback: envSandboxAllowFallback,
          }
        : { mode: 'off' },
      helperMode: isNonLocal ? envHelperMode : '',
      helperPath: isNonLocal ? envHelperPath : '',
      remoteDaemonAddr: envTarget === 'remote' ? envRemoteDaemonAddr : '',
      remoteTlsCaCert: envTarget === 'remote' ? envRemoteTlsCaCert : '',
    };
  });

  let currentEnvConfig = $derived(normalizeEnvForPayload(rawEnvFormConfig));

  let previewConfig = $derived.by(() => {
    const input = {
      name: mode === 'onboard' ? projectName.trim() || effectiveProjectName : projectName.trim(),
      description,
      workflow,
      tags: parseTagsInput(tagsText),
      stateMode: mode === 'onboard' ? stateMode : undefined,
      stateDir: offloadStateDir,
      workersDir: offloadWorkersDir,
      skillsDir,
      harness: defaultHarness,
      model: defaultModel,
      effort: defaultEffort,
      environment: mode === 'manage' ? configSnapshot?.config?.environment : rawEnvFormConfig,
    };
    if (mode === 'manage' && configSnapshot?.exists) {
      return mergeProjectConfigForManage(configSnapshot.config, input);
    }
    return buildPreviewConfig(input);
  });

  let previewJson = $derived(formatConfigPreviewJson(previewConfig));

  let primaryRepoRoot = $derived(workspace?.repos[0]?.path ?? workspace?.roots[0] ?? '');
  let savedEnvConfig = $derived(configSnapshot?.config?.environment);

  let manageRepoOptions = $derived<ApexSelectOption[]>(
    (workspace?.repos ?? []).map((r) => ({
      value: r.path,
      label: `${r.name}${r.branch ? ` (${r.branch})` : ''}`,
    })),
  );

  // --- Initialization & reset when modal opens ---

  let lastOpenKey = '';

  $effect(() => {
    if (!open) {
      lastOpenKey = '';
      return;
    }
    const key = `${mode}:${workspace?.id ?? ''}:${initialTab}:${openSeq}`;
    if (key === lastOpenKey) return;
    lastOpenKey = key;

    busy = false;
    error = null;
    notice = null;
    showJsonPreview = false;

    if (mode === 'onboard') {
      resetOnboardForm();
    } else {
      activeTab = initialTab;
      offloadTargetStateDir = '';
      offloadTargetWorkersDir = '';
      offloadResult = null;
      relocateResult = null;
      relocateMode = 'move';
      relocateTargetDir = prefs.defaultProjectsDir ?? '';
      relocateTargetIsParent = true;
      relocateUpdateConfig = true;
      const root = primaryRepoRoot;
      selectedRepoRoot = root;
      envProbeResult = null;
      helperBootstrapResult = null;
      sandboxCaps = null;
      envForceStopPending = Boolean(initialForceStopPrompt);
      if (root) {
        void loadProjectConfig(root);
      } else {
        configSnapshot = null;
      }
      if (initialTab === 'environment') {
        void loadEnvDiscoveryAndCredentials();
        if (workspace?.id) {
          void loadEnvStatus(workspace.id);
        }
        void loadHelperBundleAndSandboxCaps(workspace?.id);
      }
    }
  });

  // Auto-run discovery + credential list whenever Environment controls become active.
  $effect(() => {
    if (!open) return;
    if ((mode === 'onboard' && step === 3) || (mode === 'manage' && activeTab === 'environment')) {
      if (!envDiscovery && !envDiscoveryLoading) {
        void loadEnvDiscoveryAndCredentials();
      }
      if (mode === 'manage' && activeTab === 'environment') {
        if (workspace?.id && !envStatus && !envStatusLoading) {
          void loadEnvStatus(workspace.id);
        }
        if (!helperBundle && !helperBundleLoading && !sandboxCaps && !sandboxCapsLoading) {
          void loadHelperBundleAndSandboxCaps(workspace?.id);
        }
      }
    }
  });

  async function loadEnvDiscoveryAndCredentials(): Promise<void> {
    const seq = ++envDiscoverySeq;
    envDiscoveryLoading = true;
    try {
      const [disc, creds] = await Promise.all([
        client.discoverEnvironments().catch(() => null),
        client.listCredentials('').catch(() => [] as VaultCredentialSummary[]),
      ]);
      if (seq !== envDiscoverySeq) return;
      if (disc) envDiscovery = disc;
      vaultCredentials = creds;
    } finally {
      if (seq === envDiscoverySeq) {
        envDiscoveryLoading = false;
      }
    }
  }

  async function loadEnvStatus(wsId: string): Promise<void> {
    if (!wsId) return;
    const seq = ++envStatusSeq;
    envStatusLoading = true;
    try {
      const st = await client.getEnvironmentStatus(wsId);
      if (seq !== envStatusSeq) return;
      envStatus = st;
    } catch (err) {
      if (seq !== envStatusSeq) return;
      error = formatError(err);
    } finally {
      if (seq === envStatusSeq) {
        envStatusLoading = false;
      }
    }
  }

  async function loadHelperBundleAndSandboxCaps(wsId?: string): Promise<void> {
    const bSeq = ++helperBundleSeq;
    const sSeq = ++sandboxCapsSeq;
    helperBundleLoading = true;
    sandboxCapsLoading = true;
    try {
      const [bundle, caps] = await Promise.all([
        client.getHelperBundleStatus().catch(() => null),
        client.getSandboxCapabilities(wsId ?? '').catch(() => null),
      ]);
      if (bSeq === helperBundleSeq && bundle) {
        helperBundle = bundle;
      }
      if (sSeq === sandboxCapsSeq && caps) {
        sandboxCaps = caps;
      }
    } finally {
      if (bSeq === helperBundleSeq) {
        helperBundleLoading = false;
      }
      if (sSeq === sandboxCapsSeq) {
        sandboxCapsLoading = false;
      }
    }
  }

  async function handleBootstrapHelper(): Promise<void> {
    if (!workspace?.id || envActionBusy) return;
    envActionBusy = 'bootstrap';
    error = null;
    notice = null;
    try {
      const res = await client.bootstrapEnvironmentHelper(workspace.id);
      helperBootstrapResult = res;
      if (res.sandboxCaps) {
        sandboxCaps = res.sandboxCaps;
      }
      notice = res.uploaded
        ? `Uploaded & verified helper ${res.version || ''} (${res.os}/${res.arch}) to ${res.helperPath}`
        : `Helper already up to date (${res.version || res.os}/${res.arch}) at ${res.helperPath}`;
      void loadEnvStatus(workspace.id);
    } catch (err) {
      error = formatError(err);
    } finally {
      envActionBusy = null;
    }
  }

  function addMountRow(preset?: MountRow): void {
    envMounts = [
      ...envMounts,
      preset ?? { hostPath: '', guestPath: '/workspace', readOnly: true },
    ];
  }

  function addProjectRootMountPreset(): void {
    const hostRoot =
      mode === 'manage'
        ? selectedRepoRoot || workspace?.roots[0] || '.'
        : source === 'existing'
          ? existingPath.trim() || '.'
          : '.';
    const slug = slugifyProjectName(
      mode === 'manage' ? workspace?.name || deriveProjectNameFromPathOrUrl(hostRoot) : effectiveProjectName,
    );
    const guestPath = `/workspace/${slug}`;
    if (envMounts.some((m) => m.guestPath === guestPath)) return;
    envMounts = [...envMounts, { hostPath: hostRoot, guestPath, readOnly: false }];
    if (!envWorkDir.trim()) {
      envWorkDir = guestPath;
    }
  }

  function removeMountRow(index: number): void {
    envMounts = envMounts.filter((_, i) => i !== index);
  }

  function updateMountRow(index: number, patch: Partial<MountRow>): void {
    envMounts = envMounts.map((row, i) => (i === index ? { ...row, ...patch } : row));
  }

  async function handleStartEnv(): Promise<void> {
    if (!workspace?.id || envActionBusy) return;
    envActionBusy = 'start';
    envForceStopPending = false;
    error = null;
    notice = null;
    try {
      const st = await client.startEnvironment(workspace.id);
      envStatus = st;
      notice = `Environment ${st.summary || st.target} is ${envStateLabel(st.state)}`;
    } catch (err) {
      error = formatError(err);
    } finally {
      envActionBusy = null;
    }
  }

  async function handleStopEnv(force = false): Promise<void> {
    if (!workspace?.id || envActionBusy) return;
    envActionBusy = 'stop';
    error = null;
    notice = null;
    try {
      const st = await client.stopEnvironment(workspace.id, force);
      envStatus = st;
      envForceStopPending = false;
      notice = force
        ? `Force-stopped active threads and environment ${st.summary || st.target}`
        : `Stopped environment ${st.summary || st.target}`;
    } catch (err) {
      const msg = formatError(err);
      error = msg;
      if (!force && /active thread/i.test(msg)) {
        envForceStopPending = true;
      }
    } finally {
      envActionBusy = null;
    }
  }

  async function handleProbeEnv(): Promise<void> {
    if (!workspace?.id || envActionBusy) return;
    envActionBusy = 'probe';
    error = null;
    notice = null;
    try {
      const res = await client.probeEnvironment(workspace.id);
      envProbeResult = res;
      envStatus = res.status;
      notice = res.reachable
        ? `Probe succeeded (${res.guestOs || res.status.target})`
        : res.error || 'Environment is not reachable';
    } catch (err) {
      error = formatError(err);
    } finally {
      envActionBusy = null;
    }
  }

  async function handleAttachEnv(): Promise<void> {
    if (!workspace?.id || envActionBusy) return;
    envActionBusy = 'attach';
    error = null;
    notice = null;
    try {
      const res = await client.attachEnvironmentShell(workspace.id);
      notice = res.launched
        ? `${res.detail || 'Launched terminal'}${res.command ? ` · ${res.command}` : ''}`
        : res.detail || res.command || 'Attach command prepared';
    } catch (err) {
      error = formatError(err);
    } finally {
      envActionBusy = null;
    }
  }

  function resetOnboardForm(): void {
    step = 1;
    source = 'existing';
    existingPath = '';
    parentDir = prefs.defaultProjectsDir ?? '';
    cloneUrl = '';
    projectName = '';
    initGit = true;
    inspecting = false;
    inspection = null;
    inspectError = null;
    stateMode = 'local';
    offloadStateDir = '';
    offloadWorkersDir = '';
    skillsDir = '';
    rootConfigFile = false;
    migrateExistingState = true;
    writeConfig = true;
    description = '';
    tagsText = '';
    workflow = '';
    defaultHarness = '';
    defaultModel = '';
    defaultEffort = '';
    envTarget = 'local';
    envDistro = '';
    envVmName = '';
    envHost = '';
    envUser = '';
    envPort = '';
    envWorkDir = '';
    envCredentialId = '';
    envHostKeyPolicy = 'accept-new';
    envKnownHostsPath = '';
    envHostFingerprint = '';
    envAutoStart = false;
    envForwardMcp = false;
    envForwardMcpTouched = false;
    envHeadless = true;
    envAllowlistText = '';
    envMounts = [];
    envSandboxMode = 'off';
    envSandboxNetwork = '';
    envSandboxScrubEnv = true;
    envSandboxAllowFallback = false;
    envSandboxWritablePathsText = '';
    envSandboxReadOnlyPathsText = '';
    envSandboxDenyPathsText = '';
    envHelperMode = 'auto';
    envHelperPath = '';
    envRemoteDaemonAddr = '';
    envRemoteTlsCaCert = '';
  }

  function selectEnvTarget(next: ProjectEnvTarget): void {
    const prev = envTarget;
    envTarget = next;
    if (!envForwardMcpTouched) {
      if (next === 'wsl' && prev !== 'wsl') {
        envForwardMcp = true;
      } else if (prev === 'wsl' && next !== 'wsl') {
        envForwardMcp = false;
      }
    }
  }

  function switchToManageEnvironmentTab(): void {
    error = null;
    notice = null;
    activeTab = 'environment';
    if (primaryRepoRoot && selectedRepoRoot !== primaryRepoRoot) {
      selectedRepoRoot = primaryRepoRoot;
      void loadProjectConfig(primaryRepoRoot);
    }
    void loadEnvDiscoveryAndCredentials();
    if (workspace?.id) {
      void loadEnvStatus(workspace.id);
    }
    void loadHelperBundleAndSandboxCaps(workspace?.id);
  }

  function hydrateEnvFields(env?: ProjectEnvironmentConfig): void {
    const target = env?.target || 'local';
    envTarget = target;
    envDistro = env?.distro ?? '';
    envVmName = env?.vmName ?? '';
    envHost = env?.host ?? '';
    envUser = env?.user ?? '';
    envPort = env?.port ? String(env.port) : '';
    envWorkDir = env?.workDir ?? '';
    envCredentialId = env?.credentialId ?? '';
    envHostKeyPolicy = env?.hostKeyPolicy || 'accept-new';
    envKnownHostsPath = env?.knownHostsPath ?? '';
    envHostFingerprint = env?.hostFingerprint ?? '';
    envAutoStart = Boolean(env?.autoStart);
    envForwardMcp = target === 'wsl' ? env?.forwardMcp !== false : Boolean(env?.forwardMcp);
    envForwardMcpTouched = false;
    envHeadless = env?.headless !== false;
    envAllowlistText = (env?.envAllowlist ?? []).join(', ');
    envMounts = (env?.mounts ?? [])
      .map((raw) => parseMountInput(raw))
      .filter((m): m is MountRow => m !== null);
    envSandboxMode = env?.sandbox?.mode || 'off';
    envSandboxNetwork = env?.sandbox?.network || '';
    envSandboxScrubEnv = env?.sandbox?.scrubEnv !== false;
    envSandboxAllowFallback = Boolean(env?.sandbox?.allowFallback);
    envSandboxWritablePathsText = (env?.sandbox?.writablePaths ?? []).join(', ');
    envSandboxReadOnlyPathsText = (env?.sandbox?.readOnlyPaths ?? []).join(', ');
    envSandboxDenyPathsText = (env?.sandbox?.denyPaths ?? []).join(', ');
    envHelperMode = env?.helperMode || 'auto';
    envHelperPath = env?.helperPath ?? '';
    envRemoteDaemonAddr = env?.remoteDaemonAddr ?? '';
    envRemoteTlsCaCert = env?.remoteTlsCaCert ?? '';
  }

  function hydrateConfigFields(cfg?: ProjectConfigSnapshot['config']): void {
    projectName = cfg?.project?.name ?? workspace?.name ?? '';
    description = cfg?.project?.description ?? '';
    tagsText = (cfg?.project?.tags ?? []).join(', ');
    workflow = cfg?.project?.workflow ?? '';
    offloadStateDir = cfg?.directories?.stateDir ?? '';
    offloadWorkersDir = cfg?.directories?.workersDir ?? '';
    skillsDir = cfg?.directories?.skillsDir ?? '';
    defaultHarness = cfg?.defaults?.harness ?? '';
    defaultModel = cfg?.defaults?.model ?? '';
    defaultEffort = cfg?.defaults?.effort ?? '';
    hydrateEnvFields(cfg?.environment);
  }

  async function loadProjectConfig(repoRoot: string): Promise<void> {
    if (!repoRoot) return;
    const seq = ++configSeq;
    configLoading = true;
    error = null;
    try {
      const snap = await client.getProjectConfig(repoRoot);
      if (seq !== configSeq) return;
      configSnapshot = snap;
      rootConfigFile = snap.useRootFile;
      offloadUseRootFile = snap.useRootFile || !snap.exists;
      hydrateConfigFields(snap.config);
      if (!offloadTargetStateDir) {
        const wsName = workspace?.name || deriveProjectNameFromPathOrUrl(repoRoot);
        offloadTargetStateDir = computeInitialOffloadTarget(
          prefs.defaultOffloadRoot,
          wsName,
          snap.resolvedStateDir,
        );
      }
      offloadTargetWorkersDir = '';
    } catch (err) {
      if (seq !== configSeq) return;
      error = formatError(err);
    } finally {
      if (seq === configSeq) {
        configLoading = false;
      }
    }
  }

  async function inspectPath(targetPath: string): Promise<void> {
    const trimmed = targetPath.trim();
    if (!trimmed) {
      inspection = null;
      inspectError = null;
      return;
    }
    const seq = ++inspectSeq;
    inspecting = true;
    inspectError = null;
    try {
      const res = await client.inspectProjectPath(trimmed);
      if (seq !== inspectSeq) return;
      inspection = res;
      if (!projectName.trim() && res.name) {
        projectName = res.name;
      }
      if (!parentDir.trim() && res.defaultProjectsDir) {
        parentDir = res.defaultProjectsDir;
      }
      if (res.offloaded) {
        stateMode = 'offloaded';
        offloadStateDir = res.config?.directories?.stateDir || res.resolvedStateDir;
        offloadWorkersDir = res.config?.directories?.workersDir || '';
        rootConfigFile = Boolean(res.configPath?.endsWith('apex.config.json'));
      } else if (res.hasApex) {
        stateMode = 'keep';
      }
      if (res.config) {
        description = res.config.project?.description ?? description;
        if (res.config.project?.tags?.length) {
          tagsText = res.config.project.tags.join(', ');
        }
        workflow = res.config.project?.workflow ?? workflow;
        skillsDir = res.config.directories?.skillsDir ?? skillsDir;
        defaultHarness = res.config.defaults?.harness ?? defaultHarness;
        defaultModel = res.config.defaults?.model ?? defaultModel;
        defaultEffort = res.config.defaults?.effort ?? defaultEffort;
        if (res.config.environment) {
          hydrateEnvFields(res.config.environment);
        }
      }
    } catch (err) {
      if (seq !== inspectSeq) return;
      inspection = null;
      inspectError = formatError(err);
    } finally {
      if (seq === inspectSeq) {
        inspecting = false;
      }
    }
  }

  async function pickFolderInto(title: string, setter: (path: string) => void): Promise<void> {
    error = null;
    try {
      const picked = (await client.pickFolder(title)).trim();
      if (picked) {
        setter(picked);
      }
    } catch (err) {
      error = formatError(err);
    }
  }

  function handleNextStep(): void {
    error = null;
    const msg = validateOnboardingStep(step, {
      source,
      path: existingPath,
      parentDir,
      cloneUrl,
      name: projectName,
      stateMode,
      offloadStateDir,
      envTarget,
      envPort,
      envHostKeyPolicy,
      envHostFingerprint,
      envSandboxMode,
      envSandboxWritablePaths: sandboxWritablePaths,
      envSandboxReadOnlyPaths: sandboxReadOnlyPaths,
      envSandboxDenyPaths: sandboxDenyPaths,
      envHelperMode,
      envHelperPath,
      envRemoteDaemonAddr,
    });
    if (msg) {
      error = msg;
      return;
    }
    if (step === 1) {
      if (stateMode === 'offloaded' && !offloadStateDir.trim() && suggestedOffloadDir) {
        offloadStateDir = suggestedOffloadDir;
      }
      step = 2;
    } else if (step === 2) {
      step = 3;
    }
  }

  function handlePrevStep(): void {
    error = null;
    if (step === 3) step = 2;
    else if (step === 2) step = 1;
  }

  async function submitOnboard(runInit: boolean): Promise<void> {
    if (busy) return;
    error = null;
    for (const s of [1, 2, 3] as const) {
      const msg = validateOnboardingStep(s, {
        source,
        path: existingPath,
        parentDir,
        cloneUrl,
        name: projectName,
        stateMode,
        offloadStateDir,
        envTarget,
        envPort,
        envHostKeyPolicy,
        envHostFingerprint,
        envSandboxMode,
        envSandboxWritablePaths: sandboxWritablePaths,
        envSandboxReadOnlyPaths: sandboxReadOnlyPaths,
        envSandboxDenyPaths: sandboxDenyPaths,
        envHelperMode,
        envHelperPath,
        envRemoteDaemonAddr,
      });
      if (msg) {
        step = s;
        error = msg;
        return;
      }
    }
    if (isNonLocalTarget(envTarget)) {
      if (hasMountBoundaryIssue) {
        step = 3;
        error = 'Resolve blocked or invalid mount paths before saving.';
        return;
      }
      if (envAllowlistWarnings.length > 0) {
        step = 3;
        error = envAllowlistWarnings[0];
        return;
      }
    }

    busy = true;
    try {
      const parsedTags = parseTagsInput(tagsText);
      const req: OnboardProjectRequest = {
        source,
        stateMode,
        writeConfig: stateMode === 'offloaded' ? true : writeConfig,
        ...(source === 'existing' ? { path: existingPath.trim() } : {}),
        ...(source === 'clone'
          ? {
              cloneUrl: cloneUrl.trim(),
              parentDir: parentDir.trim() || undefined,
              name: projectName.trim() || undefined,
            }
          : {}),
        ...(source === 'new'
          ? {
              parentDir: parentDir.trim(),
              name: projectName.trim(),
              initGit,
            }
          : {}),
        ...(source === 'existing' && projectName.trim() ? { name: projectName.trim() } : {}),
        ...(stateMode === 'offloaded'
          ? {
              offloadStateDir: offloadStateDir.trim(),
              offloadWorkersDir: offloadWorkersDir.trim() || undefined,
              rootConfigFile,
              migrateExistingState: Boolean(inspection?.hasApex && migrateExistingState),
            }
          : {
              rootConfigFile: writeConfig ? rootConfigFile : undefined,
            }),
        ...(skillsDir.trim() ? { skillsDir: skillsDir.trim() } : {}),
        ...(workflow ? { workflow } : {}),
        ...(defaultHarness ? { defaultHarness } : {}),
        ...(defaultModel ? { defaultModel } : {}),
        ...(defaultEffort ? { defaultEffort } : {}),
        ...(currentEnvConfig ? { environment: currentEnvConfig } : {}),
        ...(description.trim() ? { description: description.trim() } : {}),
        ...(parsedTags.length > 0 ? { tags: parsedTags } : {}),
      };

      const res = await client.onboardProject(req);
      onCompleteOnboarding(res, {
        runInit,
        harness: defaultHarness || prefs.defaultHarness || undefined,
        model: defaultModel || undefined,
        effort: defaultEffort || undefined,
      });
      onClose();
    } catch (err) {
      error = formatError(err);
    } finally {
      busy = false;
    }
  }

  function validateEnvironmentFields(): string | null {
    const baseErr = validateEnvironmentConfigInput({
      envTarget,
      envPort,
      envHostKeyPolicy,
      envHostFingerprint,
      envSandboxMode,
      envSandboxWritablePaths: sandboxWritablePaths,
      envSandboxReadOnlyPaths: sandboxReadOnlyPaths,
      envSandboxDenyPaths: sandboxDenyPaths,
      envHelperMode,
      envHelperPath,
      envRemoteDaemonAddr,
    });
    if (baseErr) return baseErr;
    if (!isNonLocalTarget(envTarget)) return null;
    if (hasMountBoundaryIssue) {
      return 'Resolve blocked or invalid mount paths before saving.';
    }
    if (envAllowlistWarnings.length > 0) {
      return envAllowlistWarnings[0];
    }
    return null;
  }

  async function submitSaveConfig(event: Event): Promise<void> {
    event.preventDefault();
    if (busy || !selectedRepoRoot) return;
    error = null;
    notice = null;
    busy = true;
    try {
      const updated = await client.saveProjectConfig({
        repoPath: selectedRepoRoot,
        config: previewConfig,
        useRootFile: rootConfigFile,
      });
      configSnapshot = updated;
      notice = `Saved static config to ${updated.configPath || (rootConfigFile ? 'apex.config.json' : '.apex/config.json')}`;
      onProjectUpdated?.(workspace ?? undefined);
      if (workspace?.id) {
        void loadEnvStatus(workspace.id);
      }
    } catch (err) {
      error = formatError(err);
    } finally {
      busy = false;
    }
  }

  async function submitSaveEnvironmentConfig(event: Event): Promise<void> {
    event.preventDefault();
    const targetRepoRoot = primaryRepoRoot || selectedRepoRoot;
    if (busy || !targetRepoRoot) return;
    error = null;
    notice = null;
    const envErr = validateEnvironmentFields();
    if (envErr) {
      error = envErr;
      return;
    }
    busy = true;
    try {
      // Preserve every existing non-environment config section untouched.
      const baseCfg = configSnapshot?.config ?? { version: 1 };
      const nextCfg: ProjectConfigSnapshot['config'] = {
        ...baseCfg,
        version: baseCfg.version || 1,
      };
      if (currentEnvConfig) {
        const mergedMeta =
          baseCfg.environment?.metadata && Object.keys(baseCfg.environment.metadata).length > 0
            ? { ...baseCfg.environment.metadata, ...(currentEnvConfig.metadata ?? {}) }
            : currentEnvConfig.metadata;
        nextCfg.environment = {
          ...currentEnvConfig,
          ...(mergedMeta ? { metadata: mergedMeta } : {}),
        };
      } else {
        delete nextCfg.environment;
      }

      const updated = await client.saveProjectConfig({
        repoPath: targetRepoRoot,
        config: nextCfg,
        useRootFile: rootConfigFile,
      });
      selectedRepoRoot = targetRepoRoot;
      configSnapshot = updated;
      hydrateEnvFields(updated.config.environment);
      notice = `Saved environment config (${formatEnvSummary(updated.config.environment)}) to ${updated.configPath || (rootConfigFile ? 'apex.config.json' : '.apex/config.json')}`;
      onProjectUpdated?.(workspace ?? undefined);
      if (workspace?.id) {
        await Promise.all([
          loadEnvStatus(workspace.id),
          loadHelperBundleAndSandboxCaps(workspace.id),
        ]);
      }
    } catch (err) {
      error = formatError(err);
    } finally {
      busy = false;
    }
  }

  async function submitOffloadState(event: Event): Promise<void> {
    event.preventDefault();
    if (busy || !selectedRepoRoot) return;
    const target = offloadTargetStateDir.trim();
    if (!target) {
      error = 'Enter or select a target Apex state directory.';
      return;
    }
    busy = true;
    error = null;
    notice = null;
    offloadResult = null;
    try {
      const res = await client.offloadApexState({
        repoPath: selectedRepoRoot,
        targetStateDir: target,
        targetWorkersDir: offloadTargetWorkersDir.trim() || undefined,
        copyOnly: offloadCopyOnly,
        useRootFile: offloadUseRootFile,
      });
      offloadResult = res;
      notice = res.offloaded
        ? `Offloaded Apex state (${res.copiedFiles} files) to ${res.newStateDir}`
        : `Updated Apex state location (${res.copiedFiles} files) to ${res.newStateDir}`;
      offloadTargetStateDir = '';
      offloadTargetWorkersDir = '';
      await loadProjectConfig(selectedRepoRoot);
      onProjectUpdated?.(workspace ?? undefined);
    } catch (err) {
      error = formatError(err);
    } finally {
      busy = false;
    }
  }

  async function submitRelocate(event: Event): Promise<void> {
    event.preventDefault();
    if (busy || !workspace) return;
    const target = relocateTargetDir.trim();
    if (!target) {
      error = 'Enter or select a target directory.';
      return;
    }
    busy = true;
    error = null;
    notice = null;
    relocateResult = null;
    try {
      const res = await client.relocateWorkspace({
        workspaceId: workspace.id,
        targetDir: target,
        targetIsParent: relocateTargetIsParent,
        mode: relocateMode,
        updateConfig: relocateUpdateConfig,
      });
      relocateResult = res;
      selectedRepoRoot = res.newRoot;
      notice = `Workspace relocated (${res.mode}): ${res.oldRoot} → ${res.newRoot}`;
      onProjectUpdated?.(res.workspace);
      await loadProjectConfig(res.newRoot);
    } catch (err) {
      error = formatError(err);
    } finally {
      busy = false;
    }
  }

  function handleBackdropClick(event: MouseEvent): void {
    if (event.target === event.currentTarget && !busy) {
      onClose();
    }
  }

  function handleWindowKeydown(event: KeyboardEvent): void {
    if (!open) return;
    if (event.key === 'Escape' && !busy) {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#snippet envEditorFields(idPrefix: string)}
  <div class="env-header-row">
    <span class="field-label">Target Environment</span>
    <div class="env-discovery-meta">
      {#if envDiscovery}
        <span class="pill" title="Host OS" translate="no">{envDiscovery.hostOs || 'host'}</span>
        {#if envDiscovery.wslAvailable}
          <span class="pill pill-ok" translate="no">wsl</span>
        {/if}
        {#if envDiscovery.tartAvailable}
          <span class="pill pill-ok" translate="no">tart</span>
        {/if}
        {#if envDiscovery.sshAvailable}
          <span class="pill pill-ok" translate="no">ssh</span>
        {/if}
      {/if}
      <button
        type="button"
        class="mini-btn"
        disabled={envDiscoveryLoading || helperBundleLoading || sandboxCapsLoading}
        onclick={() => {
          void loadEnvDiscoveryAndCredentials();
          if (mode === 'manage') {
            if (workspace?.id) {
              void loadEnvStatus(workspace.id);
            }
            void loadHelperBundleAndSandboxCaps(workspace?.id);
          }
        }}
      >
        {envDiscoveryLoading || helperBundleLoading || sandboxCapsLoading ? 'Scanning…' : '↻ Refresh'}
      </button>
    </div>
  </div>

  <div class="seg-group" role="radiogroup" aria-label="Target environment">
    {#each PROJECT_ENV_OPTIONS as opt (opt.value)}
      <button
        type="button"
        role="radio"
        aria-checked={envTarget === opt.value}
        data-state={envTarget === opt.value ? 'active' : 'inactive'}
        class="seg-btn"
        class:selected={envTarget === opt.value}
        title={opt.detail}
        onclick={() => selectEnvTarget(opt.value)}
      >
        {opt.label}
      </button>
    {/each}
  </div>

  {#if envTarget === 'wsl'}
    <div class="subcard">
      <div class="grid-2">
        <div class="field-group">
          <span class="field-label">Detected WSL Distro</span>
          <ApexSelect
            bind:value={envDistro}
            ariaLabel="WSL Distro"
            compact={true}
            fullWidth={true}
            disabled={busy}
            options={wslDistroOptions}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-wsl-distro`}>Distro Name (custom override)</label>
          <input
            id={`${idPrefix}-wsl-distro`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envDistro}
            placeholder="Ubuntu-24.04…"
            disabled={busy}
          />
        </div>
      </div>

      <div class="grid-2">
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-wsl-user`}>Guest User (optional)</label>
          <input
            id={`${idPrefix}-wsl-user`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envUser}
            placeholder="Default WSL user…"
            disabled={busy}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-wsl-workdir`}>Guest WorkDir (optional)</label>
          <input
            id={`${idPrefix}-wsl-workdir`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envWorkDir}
            placeholder="/home/dev/project…"
            disabled={busy}
          />
        </div>
      </div>

      <div class="env-toggles">
        <label class="check-row">
          <input type="checkbox" bind:checked={envAutoStart} disabled={busy} />
          <span>Auto-start WSL distro when launching threads</span>
        </label>
        <label class="check-row">
          <input
            type="checkbox"
            bind:checked={envForwardMcp}
            onchange={() => (envForwardMcpTouched = true)}
            disabled={busy}
          />
          <span>Forward host MCP servers into WSL (default on)</span>
        </label>
      </div>

      <div class="field-group">
        <label class="field-label" for={`${idPrefix}-wsl-allowlist`}>
          Env Var Allowlist (comma-separated, optional)
        </label>
        <input
          id={`${idPrefix}-wsl-allowlist`}
          type="text"
          class="text-input mono"
          spellcheck="false"
          autocomplete="off"
          bind:value={envAllowlistText}
          placeholder="GOFLAGS, RUST_LOG, NODE_ENV…"
          disabled={busy}
        />
        {#if envAllowlistWarnings.length > 0}
          <div class="mount-warn" role="alert">{envAllowlistWarnings[0]}</div>
        {/if}
      </div>
    </div>
  {:else if envTarget === 'tart'}
    <div class="subcard">
      <div class="grid-2">
        <div class="field-group">
          <span class="field-label">Detected Tart VM</span>
          <ApexSelect
            bind:value={envVmName}
            ariaLabel="Tart VM"
            compact={true}
            fullWidth={true}
            disabled={busy}
            options={tartVmOptions}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-tart-vm`}>Tart VM Name (custom override)</label>
          <input
            id={`${idPrefix}-tart-vm`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envVmName}
            placeholder="ubuntu-dev…"
            disabled={busy}
          />
        </div>
      </div>

      <div class="grid-3">
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-tart-user`}>SSH User</label>
          <input
            id={`${idPrefix}-tart-user`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envUser}
            placeholder="admin…"
            disabled={busy}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-tart-port`}>SSH Port</label>
          <input
            id={`${idPrefix}-tart-port`}
            type="text"
            inputmode="numeric"
            class="text-input mono tabular"
            spellcheck="false"
            autocomplete="off"
            bind:value={envPort}
            placeholder="22"
            disabled={busy}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-tart-workdir`}>Guest WorkDir</label>
          <input
            id={`${idPrefix}-tart-workdir`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envWorkDir}
            placeholder="/Volumes/My Shared Files/workspace…"
            disabled={busy}
          />
        </div>
      </div>

      <div class="grid-2">
        <div class="field-group">
          <span class="field-label">Vault Credential (SSH Key / Password)</span>
          <ApexSelect
            bind:value={envCredentialId}
            ariaLabel="Vault credential"
            compact={true}
            fullWidth={true}
            disabled={busy}
            options={envCredentialOptions}
          />
          <span class="field-hint">
            Add SSH keys or passwords in Settings → Vault (or <code>/vault</code>).
          </span>
        </div>
        <div class="field-group">
          <span class="field-label">SSH Host Key Policy</span>
          <ApexSelect
            bind:value={envHostKeyPolicy}
            ariaLabel="Host key policy"
            compact={true}
            fullWidth={true}
            disabled={busy}
            options={hostKeyPolicyOptions}
          />
        </div>
      </div>

      {#if envHostKeyPolicy === 'pinned' || envHostFingerprint.trim()}
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-tart-fp`}>
            Pinned Host Key Fingerprint (SHA256)
          </label>
          <input
            id={`${idPrefix}-tart-fp`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envHostFingerprint}
            placeholder="SHA256:…"
            disabled={busy}
          />
          {#if envHostFingerprint.trim() && !isValidHostFingerprint(envHostFingerprint)}
            <div class="mount-warn" role="alert">Expected format: SHA256:&lt;base64&gt; (32–64 chars).</div>
          {/if}
        </div>
      {/if}

      <div class="env-toggles">
        <label class="check-row">
          <input type="checkbox" bind:checked={envHeadless} disabled={busy} />
          <span>Run headless (<code>--no-graphics</code>)</span>
        </label>
        <label class="check-row">
          <input type="checkbox" bind:checked={envAutoStart} disabled={busy} />
          <span>Auto-start Tart VM when launching threads</span>
        </label>
        <label class="check-row">
          <input
            type="checkbox"
            bind:checked={envForwardMcp}
            onchange={() => (envForwardMcpTouched = true)}
            disabled={busy}
          />
          <span>Forward host MCP servers over localhost SSH tunnel (opt-in, default off)</span>
        </label>
      </div>

      <!-- Explicit Mounts Builder -->
      <div class="mounts-box">
        <div class="mounts-head">
          <span class="field-label">Explicit Shared Mounts (default read-only)</span>
          <div class="mounts-actions">
            <button
              type="button"
              class="mini-btn"
              disabled={busy}
              onclick={addProjectRootMountPreset}
            >
              + Mount project root (rw)
            </button>
            <button
              type="button"
              class="mini-btn"
              disabled={busy}
              onclick={() => addMountRow()}
            >
              + Add Mount
            </button>
          </div>
        </div>

        {#if envMounts.length === 0}
          <div class="mounts-empty">
            No host directories shared with the VM (strictest isolation). Add explicit mounts as needed.
          </div>
        {:else}
          <div class="mount-rows">
            {#each envMounts as row, idx (idx)}
              {@const hostWarn = checkMountBoundaryWarning(row.hostPath)}
              {@const guestWarn = checkGuestPathWarning(row.guestPath)}
              <div class="mount-row-wrap">
                <div class="mount-row">
                  <input
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    value={row.hostPath}
                    placeholder="Host path (e.g. . or /path/to/repo)…"
                    aria-label={`Mount ${idx + 1} host path`}
                    disabled={busy}
                    oninput={(e) =>
                      updateMountRow(idx, { hostPath: (e.currentTarget as HTMLInputElement).value })}
                  />
                  <button
                    type="button"
                    class="mini-btn"
                    disabled={busy}
                    aria-label={`Browse host folder for mount ${idx + 1}`}
                    title="Browse host folder"
                    onclick={() =>
                      void pickFolderInto('Select Host Mount Folder', (picked) => {
                        updateMountRow(idx, { hostPath: picked });
                      })}
                  >
                    …
                  </button>
                  <span class="mount-arrow" aria-hidden="true">→</span>
                  <input
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    value={row.guestPath}
                    placeholder="/workspace/project…"
                    aria-label={`Mount ${idx + 1} guest path`}
                    disabled={busy}
                    oninput={(e) =>
                      updateMountRow(idx, { guestPath: (e.currentTarget as HTMLInputElement).value })}
                  />
                  <button
                    type="button"
                    class="mini-btn mode-toggle"
                    class:rw={!row.readOnly}
                    disabled={busy}
                    title={row.readOnly ? 'Read-only (click for read-write)' : 'Read-write (click for read-only)'}
                    onclick={() => updateMountRow(idx, { readOnly: !row.readOnly })}
                  >
                    {row.readOnly ? 'ro' : 'rw'}
                  </button>
                  <button
                    type="button"
                    class="mini-btn danger-mini"
                    disabled={busy}
                    aria-label={`Remove mount ${idx + 1}`}
                    onclick={() => removeMountRow(idx)}
                  >
                    ×
                  </button>
                </div>
                {#if hostWarn}
                  <div class="mount-warn" role="alert">Blocked: {hostWarn}</div>
                {/if}
                {#if guestWarn}
                  <div class="mount-warn" role="alert">Guest path: {guestWarn}</div>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </div>

      <div class="field-group">
        <label class="field-label" for={`${idPrefix}-tart-allowlist`}>
          Env Var Allowlist (comma-separated, optional)
        </label>
        <input
          id={`${idPrefix}-tart-allowlist`}
          type="text"
          class="text-input mono"
          spellcheck="false"
          autocomplete="off"
          bind:value={envAllowlistText}
          placeholder="GOFLAGS, RUST_LOG, NODE_ENV…"
          disabled={busy}
        />
        {#if envAllowlistWarnings.length > 0}
          <div class="mount-warn" role="alert">{envAllowlistWarnings[0]}</div>
        {/if}
      </div>
    </div>
  {:else if envTarget === 'vm' || envTarget === 'remote'}
    <div class="subcard">
      <div class="grid-2">
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-env-host`}>Host</label>
          <input
            id={`${idPrefix}-env-host`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envHost}
            placeholder="10.0.0.12 or dev.internal…"
            disabled={busy}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-env-user`}>SSH User</label>
          <input
            id={`${idPrefix}-env-user`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envUser}
            placeholder="dev…"
            disabled={busy}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-env-port`}>SSH Port</label>
          <input
            id={`${idPrefix}-env-port`}
            type="text"
            inputmode="numeric"
            class="text-input mono tabular"
            spellcheck="false"
            autocomplete="off"
            bind:value={envPort}
            placeholder="22"
            disabled={busy}
          />
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-env-workdir`}>Remote WorkDir</label>
          <input
            id={`${idPrefix}-env-workdir`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envWorkDir}
            placeholder="/workspace/project…"
            disabled={busy}
          />
        </div>
      </div>

      <div class="grid-2">
        <div class="field-group">
          <span class="field-label">Vault Credential (SSH Key / Password)</span>
          <ApexSelect
            bind:value={envCredentialId}
            ariaLabel="Vault credential"
            compact={true}
            fullWidth={true}
            disabled={busy}
            options={envCredentialOptions}
          />
          <span class="field-hint">
            Add SSH keys or passwords in Settings → Vault (or <code>/vault</code>).
          </span>
        </div>
        <div class="field-group">
          <span class="field-label">SSH Host Key Policy</span>
          <ApexSelect
            bind:value={envHostKeyPolicy}
            ariaLabel="Host key policy"
            compact={true}
            fullWidth={true}
            disabled={busy}
            options={hostKeyPolicyOptions}
          />
        </div>
      </div>

      {#if envHostKeyPolicy === 'pinned' || envHostFingerprint.trim()}
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-vm-fp`}>
            Pinned Host Key Fingerprint (SHA256)
          </label>
          <input
            id={`${idPrefix}-vm-fp`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envHostFingerprint}
            placeholder="SHA256:…"
            disabled={busy}
          />
          {#if envHostFingerprint.trim() && !isValidHostFingerprint(envHostFingerprint)}
            <div class="mount-warn" role="alert">Expected format: SHA256:&lt;base64&gt; (32–64 chars).</div>
          {/if}
        </div>
      {/if}

      <div class="env-toggles">
        <label class="check-row">
          <input
            type="checkbox"
            bind:checked={envForwardMcp}
            onchange={() => (envForwardMcpTouched = true)}
            disabled={busy}
          />
          <span>Forward host MCP servers over localhost SSH tunnel (opt-in, default off)</span>
        </label>
      </div>

      <!-- Path-Mapping Mounts Builder -->
      <div class="mounts-box">
        <div class="mounts-head">
          <span class="field-label">Explicit Path-Mapping Mounts (default read-only)</span>
          <div class="mounts-actions">
            <button
              type="button"
              class="mini-btn"
              disabled={busy}
              onclick={addProjectRootMountPreset}
            >
              + Mount project root (rw)
            </button>
            <button
              type="button"
              class="mini-btn"
              disabled={busy}
              onclick={() => addMountRow()}
            >
              + Add Mount
            </button>
          </div>
        </div>

        {#if envMounts.length === 0}
          <div class="mounts-empty">
            Optional host↔guest path mappings for synced folders.
          </div>
        {:else}
          <div class="mount-rows">
            {#each envMounts as row, idx (idx)}
              {@const hostWarn = checkMountBoundaryWarning(row.hostPath)}
              {@const guestWarn = checkGuestPathWarning(row.guestPath)}
              <div class="mount-row-wrap">
                <div class="mount-row">
                  <input
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    value={row.hostPath}
                    placeholder="Host path…"
                    aria-label={`Mount ${idx + 1} host path`}
                    disabled={busy}
                    oninput={(e) =>
                      updateMountRow(idx, { hostPath: (e.currentTarget as HTMLInputElement).value })}
                  />
                  <span class="mount-arrow" aria-hidden="true">→</span>
                  <input
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    value={row.guestPath}
                    placeholder="/workspace/project…"
                    aria-label={`Mount ${idx + 1} guest path`}
                    disabled={busy}
                    oninput={(e) =>
                      updateMountRow(idx, { guestPath: (e.currentTarget as HTMLInputElement).value })}
                  />
                  <button
                    type="button"
                    class="mini-btn mode-toggle"
                    class:rw={!row.readOnly}
                    disabled={busy}
                    title={row.readOnly ? 'Read-only (click for read-write)' : 'Read-write (click for read-only)'}
                    onclick={() => updateMountRow(idx, { readOnly: !row.readOnly })}
                  >
                    {row.readOnly ? 'ro' : 'rw'}
                  </button>
                  <button
                    type="button"
                    class="mini-btn danger-mini"
                    disabled={busy}
                    aria-label={`Remove mount ${idx + 1}`}
                    onclick={() => removeMountRow(idx)}
                  >
                    ×
                  </button>
                </div>
                {#if hostWarn}
                  <div class="mount-warn" role="alert">Blocked: {hostWarn}</div>
                {/if}
                {#if guestWarn}
                  <div class="mount-warn" role="alert">Guest path: {guestWarn}</div>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </div>

      <div class="field-group">
        <label class="field-label" for={`${idPrefix}-vm-allowlist`}>
          Env Var Allowlist (comma-separated, optional)
        </label>
        <input
          id={`${idPrefix}-vm-allowlist`}
          type="text"
          class="text-input mono"
          spellcheck="false"
          autocomplete="off"
          bind:value={envAllowlistText}
          placeholder="GOFLAGS, RUST_LOG, NODE_ENV…"
          disabled={busy}
        />
        {#if envAllowlistWarnings.length > 0}
          <div class="mount-warn" role="alert">{envAllowlistWarnings[0]}</div>
        {/if}
      </div>
    </div>
  {/if}

  <!-- Sandboxing & Remote Helper Policy (ALL targets including local) -->
  <div class="subcard sbx-card">
    <div class="section-head-row">
      <span class="subcard-title">Sandboxing &amp; Remote Helper</span>
      {#if isActiveSandboxMode(envSandboxMode)}
        <span class="pill" class:pill-ok={envSandboxMode === 'workspace'} class:pill-warn={envSandboxMode === 'strict'}>
          {formatSandboxBadge(envSandboxMode)}
        </span>
      {:else}
        <span class="pill">Sandbox off</span>
      {/if}
    </div>

    <div class="field-group">
      <span class="field-label">OS Sandbox Mode</span>
      <div class="seg-group" role="radiogroup" aria-label="OS sandbox mode">
        {#each SANDBOX_MODE_OPTIONS as opt (opt.value)}
          <button
            type="button"
            role="radio"
            aria-checked={envSandboxMode === opt.value}
            data-state={envSandboxMode === opt.value ? 'active' : 'inactive'}
            class="seg-btn"
            class:selected={envSandboxMode === opt.value}
            title={opt.detail}
            disabled={busy}
            onclick={() => (envSandboxMode = opt.value)}
          >
            {opt.label}
          </button>
        {/each}
      </div>
      <span class="field-hint">{activeSandboxModeOption.detail}</span>
    </div>

    {#if isActiveSandboxMode(envSandboxMode)}
      <div class="field-group">
        <span class="field-label">Network Policy</span>
        <div class="seg-group" role="radiogroup" aria-label="Sandbox network policy">
          {#each SANDBOX_NETWORK_OPTIONS as opt (opt.value)}
            <button
              type="button"
              role="radio"
              aria-checked={envSandboxNetwork === opt.value}
              data-state={envSandboxNetwork === opt.value ? 'active' : 'inactive'}
              class="seg-btn"
              class:selected={envSandboxNetwork === opt.value}
              title={opt.detail}
              disabled={busy}
              onclick={() => (envSandboxNetwork = opt.value)}
            >
              {opt.label}
            </button>
          {/each}
        </div>
      </div>

      <div class="env-toggles">
        <label class="check-row">
          <input type="checkbox" bind:checked={envSandboxScrubEnv} disabled={busy} />
          <span>Scrub ambient environment secrets &amp; linker vars (API keys, SSH_AUTH_SOCK, LD_PRELOAD)</span>
        </label>
        <label class="check-row">
          <input type="checkbox" bind:checked={envSandboxAllowFallback} disabled={busy} />
          <span>Allow process-only fallback if OS sandbox backend (<code>sandbox-exec</code> / <code>bwrap</code>) is unavailable</span>
        </label>
        <div class="banner warn-banner sbx-fallback-note" role="note">
          <span>
            {#if envSandboxAllowFallback}
              Process-only fallback enabled: if <code>bwrap</code> or <code>sandbox-exec</code> is missing, sessions degrade to env-scrubbed process isolation instead of failing closed.
            {:else}
              Default fail-closed: sessions refuse to start if the OS sandbox backend (<code>bwrap</code> or <code>sandbox-exec</code>) is unavailable unless fallback is enabled.
            {/if}
          </span>
        </div>
      </div>

      <div class="field-group">
        <label class="field-label" for={`${idPrefix}-sbx-writable`}>
          Extra Writable Paths (comma-separated, optional)
        </label>
        <input
          id={`${idPrefix}-sbx-writable`}
          type="text"
          class="text-input mono"
          spellcheck="false"
          autocomplete="off"
          bind:value={envSandboxWritablePathsText}
          placeholder="/tmp/build-cache, ~/go/pkg/mod…"
          disabled={busy}
        />
        {#if sandboxWritableWarnings.length > 0}
          <div class="mount-warn" role="alert">Blocked: {sandboxWritableWarnings[0]}</div>
        {/if}
      </div>

      <div class="grid-2">
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-sbx-readonly`}>
            Extra Read-Only Paths (comma-separated, optional)
          </label>
          <input
            id={`${idPrefix}-sbx-readonly`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envSandboxReadOnlyPathsText}
            placeholder="/opt/toolchains, /usr/local/share…"
            disabled={busy}
          />
          {#if sandboxReadOnlyWarnings.length > 0}
            <div class="mount-warn" role="alert">Blocked: {sandboxReadOnlyWarnings[0]}</div>
          {/if}
        </div>
        <div class="field-group">
          <label class="field-label" for={`${idPrefix}-sbx-deny`}>
            Extra Deny Paths (comma-separated, optional)
          </label>
          <input
            id={`${idPrefix}-sbx-deny`}
            type="text"
            class="text-input mono"
            spellcheck="false"
            autocomplete="off"
            bind:value={envSandboxDenyPathsText}
            placeholder="~/.vault-tokens, /mnt/secrets…"
            disabled={busy}
          />
          {#if sandboxDenyWarnings.length > 0}
            <div class="mount-warn" role="alert">Invalid: {sandboxDenyWarnings[0]}</div>
          {/if}
        </div>
      </div>
    {/if}

    {#if isNonLocalTarget(envTarget)}
      <div class="sbx-divider"></div>

      <div class="field-group">
        <span class="field-label">Remote Helper Mode (<code>apex-remote</code>)</span>
        <div class="seg-group" role="radiogroup" aria-label="Remote helper mode">
          {#each HELPER_MODE_OPTIONS as opt (opt.value)}
            <button
              type="button"
              role="radio"
              aria-checked={envHelperMode === opt.value}
              data-state={envHelperMode === opt.value ? 'active' : 'inactive'}
              class="seg-btn"
              class:selected={envHelperMode === opt.value}
              title={opt.detail}
              disabled={busy}
              onclick={() => (envHelperMode = opt.value)}
            >
              {opt.label}
            </button>
          {/each}
        </div>
        <span class="field-hint">{activeHelperModeOption.detail}</span>
        {#if sandboxHelperConflict}
          <div class="mount-warn" role="alert">
            Conflict: Non-local OS sandboxing requires the remote helper. Switch Helper Mode to Auto/Required or turn Sandbox Mode off.
          </div>
        {/if}
      </div>

      <div class="field-group">
        <label class="field-label" for={`${idPrefix}-helper-path`}>
          Custom Guest Helper Path (optional)
        </label>
        <input
          id={`${idPrefix}-helper-path`}
          type="text"
          class="text-input mono"
          spellcheck="false"
          autocomplete="off"
          bind:value={envHelperPath}
          placeholder="/usr/local/bin/apex-remote…"
          disabled={busy}
        />
        <span class="field-hint">
          Leave blank to use default <code>$HOME/.local/share/apex-remote/bin/apex-remote</code>.
        </span>
        {#if helperPathWarning}
          <div class="mount-warn" role="alert">Invalid: {helperPathWarning}</div>
        {/if}
      </div>

      {#if envTarget === 'remote'}
        <div class="grid-2">
          <div class="field-group">
            <label class="field-label" for={`${idPrefix}-daemon-addr`}>
              Direct mTLS Daemon Address (optional, <code>host:port</code>)
            </label>
            <input
              id={`${idPrefix}-daemon-addr`}
              type="text"
              class="text-input mono"
              spellcheck="false"
              autocomplete="off"
              bind:value={envRemoteDaemonAddr}
              placeholder="dev.internal:8443…"
              disabled={busy}
            />
            {#if remoteDaemonAddrInvalid}
              <div class="mount-warn" role="alert">Expected host:port (e.g. dev.internal:8443 or [::1]:8443).</div>
            {/if}
          </div>
          <div class="field-group">
            <label class="field-label" for={`${idPrefix}-daemon-ca`}>
              TLS CA Cert Path (optional)
            </label>
            <input
              id={`${idPrefix}-daemon-ca`}
              type="text"
              class="text-input mono"
              spellcheck="false"
              autocomplete="off"
              bind:value={envRemoteTlsCaCert}
              placeholder="/path/to/ca.pem…"
              disabled={busy}
            />
          </div>
        </div>
      {/if}
    {/if}
  </div>
{/snippet}

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="backdrop" data-slot="modal-backdrop" onclick={handleBackdropClick}>
    <div
      class="modal"
      data-slot="modal-sheet"
      role="dialog"
      aria-modal="true"
      aria-labelledby="project-modal-title"
    >
      <header class="modal-head" data-slot="modal-header">
        <div class="head-top-row">
          <div class="head-title-wrap">
            <span class="head-icon" aria-hidden="true">
              <svg width="15" height="15" viewBox="0 0 16 16" fill="none">
                <path
                  d="M2.25 4.25A1.5 1.5 0 0 1 3.75 2.75h2.9l1.35 1.5h4.25a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-8.5a1.5 1.5 0 0 1-1.5-1.5v-7.5z"
                  stroke="currentColor"
                  stroke-width="1.4"
                  stroke-linejoin="round"
                />
              </svg>
            </span>
            <h2 id="project-modal-title" class="modal-title">
              {mode === 'onboard' ? 'Project Onboarding' : `Project · ${workspace?.name ?? 'Configuration'}`}
            </h2>
          </div>

          <button
            type="button"
            class="icon-close-btn"
            disabled={busy}
            onclick={onClose}
            aria-label="Close project modal"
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

        <div class="head-nav-row">
          {#if mode === 'onboard'}
            <div class="stepper" role="tablist" aria-label="Onboarding steps">
              <button
                type="button"
                role="tab"
                aria-selected={step === 1}
                data-state={step === 1 ? 'active' : step > 1 ? 'done' : 'pending'}
                class="step-pill"
                class:selected={step === 1}
                class:done={step > 1}
                onclick={() => {
                  error = null;
                  step = 1;
                }}
              >
                <span class="step-num" aria-hidden="true">{step > 1 ? '✓' : '1'}</span>
                <span>Source</span>
              </button>
              <span class="step-connector" aria-hidden="true"></span>
              <button
                type="button"
                role="tab"
                aria-selected={step === 2}
                data-state={step === 2 ? 'active' : step > 2 ? 'done' : 'pending'}
                class="step-pill"
                class:selected={step === 2}
                class:done={step > 2}
                onclick={() => {
                  if (step === 1) handleNextStep();
                  else {
                    error = null;
                    step = 2;
                  }
                }}
              >
                <span class="step-num" aria-hidden="true">{step > 2 ? '✓' : '2'}</span>
                <span>Directories</span>
              </button>
              <span class="step-connector" aria-hidden="true"></span>
              <button
                type="button"
                role="tab"
                aria-selected={step === 3}
                data-state={step === 3 ? 'active' : 'pending'}
                class="step-pill"
                class:selected={step === 3}
                onclick={() => {
                  error = null;
                  for (const s of [1, 2] as const) {
                    const msg = validateOnboardingStep(s, {
                      source,
                      path: existingPath,
                      parentDir,
                      cloneUrl,
                      name: projectName,
                      stateMode,
                      offloadStateDir,
                      envTarget,
                      envPort,
                    });
                    if (msg) {
                      step = s;
                      error = msg;
                      return;
                    }
                  }
                  if (stateMode === 'offloaded' && !offloadStateDir.trim() && suggestedOffloadDir) {
                    offloadStateDir = suggestedOffloadDir;
                  }
                  step = 3;
                }}
              >
                <span class="step-num" aria-hidden="true">3</span>
                <span>Defaults &amp; Env</span>
              </button>
            </div>
          {:else}
            <div class="tab-nav" role="tablist" aria-label="Project management sections">
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'config'}
                data-state={activeTab === 'config' ? 'active' : 'inactive'}
                class="tab-btn"
                class:selected={activeTab === 'config'}
                onclick={() => {
                  error = null;
                  notice = null;
                  activeTab = 'config';
                }}
              >
                Static Config
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'environment'}
                data-state={activeTab === 'environment' ? 'active' : 'inactive'}
                class="tab-btn"
                class:selected={activeTab === 'environment'}
                onclick={switchToManageEnvironmentTab}
              >
                Environment
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'offload'}
                data-state={activeTab === 'offload' ? 'active' : 'inactive'}
                class="tab-btn"
                class:selected={activeTab === 'offload'}
                onclick={() => {
                  error = null;
                  notice = null;
                  activeTab = 'offload';
                }}
              >
                Offload State
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'relocate'}
                data-state={activeTab === 'relocate' ? 'active' : 'inactive'}
                class="tab-btn"
                class:selected={activeTab === 'relocate'}
                onclick={() => {
                  error = null;
                  notice = null;
                  activeTab = 'relocate';
                }}
              >
                Relocate Project
              </button>
            </div>
          {/if}
        </div>
      </header>

      <div class="modal-body" data-slot="modal-body">
        {#if error}
          <div class="banner err-banner" role="alert">
            <span>{error}</span>
            <button
              type="button"
              class="dismiss-btn"
              aria-label="Dismiss error"
              onclick={() => (error = null)}
            >
              ×
            </button>
          </div>
        {/if}

        <!-- ==================== GUIDED ONBOARDING WIZARD ==================== -->
        {#if mode === 'onboard'}
          {#if step === 1}
            <section class="section">
              <div class="section-header">
                <h3 class="section-title">Project Source</h3>
                <p class="hint">
                  Choose an existing repository or folder, clone from Git, or scaffold a fresh project directory.
                </p>
              </div>

              <div class="seg-group" role="radiogroup" aria-label="Project source mode">
                <button
                  type="button"
                  role="radio"
                  aria-checked={source === 'existing'}
                  data-state={source === 'existing' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={source === 'existing'}
                  onclick={() => {
                    source = 'existing';
                    error = null;
                  }}
                >
                  Existing Folder
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={source === 'clone'}
                  data-state={source === 'clone' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={source === 'clone'}
                  onclick={() => {
                    source = 'clone';
                    error = null;
                  }}
                >
                  Clone Git Repo
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={source === 'new'}
                  data-state={source === 'new' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={source === 'new'}
                  onclick={() => {
                    source = 'new';
                    error = null;
                  }}
                >
                  New Project
                </button>
              </div>

              {#if source === 'existing'}
                <div class="field-group">
                  <label class="field-label" for="onboard-existing-path">Project Folder Path</label>
                  <div class="input-row">
                    <input
                      id="onboard-existing-path"
                      type="text"
                      class="text-input mono grow"
                      spellcheck="false"
                      autocomplete="off"
                      bind:value={existingPath}
                      placeholder="/path/to/your/project…"
                      disabled={busy}
                      onblur={() => {
                        if (existingPath.trim()) void inspectPath(existingPath);
                      }}
                    />
                    <button
                      type="button"
                      class="btn"
                      disabled={busy}
                      onclick={() =>
                        void pickFolderInto('Select Existing Project Folder', (picked) => {
                          existingPath = picked;
                          void inspectPath(picked);
                        })}
                    >
                      Browse…
                    </button>
                    <button
                      type="button"
                      class="btn"
                      disabled={busy || inspecting || !existingPath.trim()}
                      onclick={() => void inspectPath(existingPath)}
                    >
                      {inspecting ? 'Scanning…' : 'Inspect'}
                    </button>
                  </div>
                </div>

                {#if inspectError}
                  <div class="banner warn-banner" role="alert">
                    <span>{inspectError}</span>
                  </div>
                {/if}

                {#if inspection}
                  <div class="inspect-card">
                    <div class="inspect-head">
                      <span class="inspect-name">{inspection.name || inspection.root}</span>
                      <div class="pill-row">
                        <span class="pill" class:pill-ok={inspection.isGit}>
                          {inspection.isGit ? `git · ${inspection.branch || 'HEAD'}` : 'Plain dir'}
                        </span>
                        <span class="pill" class:pill-accent={inspection.hasApex}>
                          {inspection.hasApex ? `apex (${inspection.layout || 'apex'})` : 'No apex yet'}
                        </span>
                        {#if inspection.offloaded}
                          <span class="pill pill-warn">Offloaded</span>
                        {/if}
                        {#if inspection.alreadyRegisteredId}
                          <span class="pill">Already in workspaces</span>
                        {/if}
                      </div>
                    </div>

                    <div class="inspect-grid">
                      <span class="k">Root</span>
                      <span class="v mono truncate" title={inspection.root} translate="no">{inspection.root}</span>
                      <span class="k">State Dir</span>
                      <span class="v mono truncate" title={inspection.resolvedStateDir} translate="no">
                        {inspection.resolvedStateDir || '—'}
                      </span>
                      {#if inspection.configPath}
                        <span class="k">Config</span>
                        <span class="v mono truncate" title={inspection.configPath} translate="no">
                          {inspection.configPath}
                        </span>
                      {/if}
                      {#if inspection.agents.length > 0}
                        <span class="k">Agents</span>
                        <span class="v mono">{inspection.agents.join(', ')}</span>
                      {/if}
                    </div>

                    {#if inspection.configError}
                      <div class="banner err-banner" role="alert">
                        <span>Corrupt config: {inspection.configError}</span>
                      </div>
                    {/if}
                  </div>
                {/if}

                <div class="field-group">
                  <label class="field-label" for="onboard-existing-name">Display Name (optional)</label>
                  <input
                    id="onboard-existing-name"
                    type="text"
                    class="text-input"
                    autocomplete="off"
                    bind:value={projectName}
                    placeholder={inspection?.name || 'Auto-detected from folder…'}
                    disabled={busy}
                  />
                </div>
              {:else if source === 'clone'}
                <div class="field-group">
                  <label class="field-label" for="onboard-clone-url">Git Repository URL</label>
                  <input
                    id="onboard-clone-url"
                    type="url"
                    class="text-input mono"
                    spellcheck="false"
                    autocomplete="off"
                    bind:value={cloneUrl}
                    placeholder="https://github.com/org/repo.git or git@github.com:org/repo.git…"
                    disabled={busy}
                  />
                </div>

                <div class="field-group">
                  <label class="field-label" for="onboard-clone-parent">Destination Parent Directory</label>
                  <div class="input-row">
                    <input
                      id="onboard-clone-parent"
                      type="text"
                      class="text-input mono grow"
                      spellcheck="false"
                      autocomplete="off"
                      bind:value={parentDir}
                      placeholder={prefs.defaultProjectsDir || 'Default projects directory…'}
                      disabled={busy}
                    />
                    <button
                      type="button"
                      class="btn"
                      disabled={busy}
                      onclick={() =>
                        void pickFolderInto('Select Clone Destination', (picked) => {
                          parentDir = picked;
                        })}
                    >
                      Browse…
                    </button>
                  </div>
                </div>

                <div class="field-group">
                  <label class="field-label" for="onboard-clone-name">Folder Name (optional)</label>
                  <input
                    id="onboard-clone-name"
                    type="text"
                    class="text-input mono"
                    spellcheck="false"
                    autocomplete="off"
                    bind:value={projectName}
                    placeholder={deriveProjectNameFromPathOrUrl(cloneUrl) || 'Derived from URL…'}
                    disabled={busy}
                  />
                </div>
              {:else}
                <div class="field-group">
                  <label class="field-label" for="onboard-new-parent">Parent Directory</label>
                  <div class="input-row">
                    <input
                      id="onboard-new-parent"
                      type="text"
                      class="text-input mono grow"
                      spellcheck="false"
                      autocomplete="off"
                      bind:value={parentDir}
                      placeholder={prefs.defaultProjectsDir || '/path/to/projects…'}
                      disabled={busy}
                    />
                    <button
                      type="button"
                      class="btn"
                      disabled={busy}
                      onclick={() =>
                        void pickFolderInto('Select Parent Directory', (picked) => {
                          parentDir = picked;
                        })}
                    >
                      Browse…
                    </button>
                  </div>
                </div>

                <div class="field-group">
                  <label class="field-label" for="onboard-new-name">New Project Folder Name</label>
                  <input
                    id="onboard-new-name"
                    type="text"
                    class="text-input mono"
                    spellcheck="false"
                    autocomplete="off"
                    bind:value={projectName}
                    placeholder="my-project…"
                    disabled={busy}
                  />
                </div>

                <label class="check-row">
                  <input type="checkbox" bind:checked={initGit} disabled={busy} />
                  <span>Initialize Git repository (<code>git init</code>)</span>
                </label>
              {/if}
            </section>
          {:else if step === 2}
            <section class="section">
              <div class="section-header">
                <h3 class="section-title">Apex Directories &amp; Offloading</h3>
                <p class="hint">
                  Keep Apex state inside <code>.apex/</code> or offload state &amp; worker worktrees to an external folder or drive.
                </p>
              </div>

              <div class="seg-group" role="radiogroup" aria-label="Apex state location">
                <button
                  type="button"
                  role="radio"
                  aria-checked={stateMode === 'local'}
                  data-state={stateMode === 'local' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={stateMode === 'local'}
                  onclick={() => {
                    stateMode = 'local';
                  }}
                >
                  Local (.apex/)
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={stateMode === 'offloaded'}
                  data-state={stateMode === 'offloaded' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={stateMode === 'offloaded'}
                  onclick={() => {
                    stateMode = 'offloaded';
                    writeConfig = true;
                    rootConfigFile = true;
                    if (!offloadStateDir.trim() && suggestedOffloadDir) {
                      offloadStateDir = suggestedOffloadDir;
                    }
                  }}
                >
                  Offloaded State Directory
                </button>
                {#if source === 'existing' && inspection?.hasApex}
                  <button
                    type="button"
                    role="radio"
                    aria-checked={stateMode === 'keep'}
                    data-state={stateMode === 'keep' ? 'active' : 'inactive'}
                    class="seg-btn"
                    class:selected={stateMode === 'keep'}
                    onclick={() => {
                      stateMode = 'keep';
                    }}
                  >
                    Keep Existing
                  </button>
                {/if}
              </div>

              {#if stateMode === 'offloaded'}
                <div class="subcard">
                  <div class="field-group">
                    <label class="field-label" for="onboard-offload-state">Offloaded State Directory</label>
                    <div class="input-row">
                      <input
                        id="onboard-offload-state"
                        type="text"
                        class="text-input mono grow"
                        spellcheck="false"
                        autocomplete="off"
                        bind:value={offloadStateDir}
                        placeholder={suggestedOffloadDir || '/Volumes/SSD/apex-state/project…'}
                        disabled={busy}
                      />
                      <button
                        type="button"
                        class="btn"
                        disabled={busy}
                        onclick={() =>
                          void pickFolderInto('Select Offloaded Apex State Directory', (picked) => {
                            offloadStateDir = picked;
                          })}
                      >
                        Browse…
                      </button>
                      {#if suggestedOffloadDir}
                        <button
                          type="button"
                          class="btn"
                          disabled={busy}
                          title={`Fill ${suggestedOffloadDir}`}
                          onclick={() => (offloadStateDir = suggestedOffloadDir)}
                        >
                          Use Default Root
                        </button>
                      {/if}
                    </div>
                  </div>

                  <div class="field-group">
                    <label class="field-label" for="onboard-offload-workers">
                      Custom Workers Directory (optional)
                    </label>
                    <div class="input-row">
                      <input
                        id="onboard-offload-workers"
                        type="text"
                        class="text-input mono grow"
                        spellcheck="false"
                        autocomplete="off"
                        bind:value={offloadWorkersDir}
                        placeholder="Defaults to <stateDir>/workers…"
                        disabled={busy}
                      />
                      <button
                        type="button"
                        class="btn"
                        disabled={busy}
                        onclick={() =>
                          void pickFolderInto('Select Workers Worktree Directory', (picked) => {
                            offloadWorkersDir = picked;
                          })}
                      >
                        Browse…
                      </button>
                    </div>
                  </div>

                  <label class="check-row">
                    <input type="checkbox" bind:checked={rootConfigFile} disabled={busy} />
                    <span>
                      Write pointer to repo-root <code>apex.config.json</code> (keeps repo free of <code>.apex/</code>)
                    </span>
                  </label>

                  {#if source === 'existing' && inspection?.hasApex}
                    <label class="check-row">
                      <input type="checkbox" bind:checked={migrateExistingState} disabled={busy} />
                      <span>Migrate existing <code>.apex/</code> state files to the offloaded directory</span>
                    </label>
                  {/if}
                </div>
              {:else}
                <div class="subcard">
                  <label class="check-row">
                    <input type="checkbox" bind:checked={writeConfig} disabled={busy} />
                    <span>Write static project config (<code>.apex/config.json</code>)</span>
                  </label>
                  {#if writeConfig}
                    <label class="check-row">
                      <input type="checkbox" bind:checked={rootConfigFile} disabled={busy} />
                      <span>Use repo-root <code>apex.config.json</code> instead of <code>.apex/config.json</code></span>
                    </label>
                  {/if}
                </div>
              {/if}

              <div class="field-group">
                <label class="field-label" for="onboard-skills-dir">Custom Skills Directory (optional)</label>
                <input
                  id="onboard-skills-dir"
                  type="text"
                  class="text-input mono"
                  spellcheck="false"
                  autocomplete="off"
                  bind:value={skillsDir}
                  placeholder=".agents/skills…"
                  disabled={busy}
                />
              </div>
            </section>
          {:else}
            <section class="section">
              <div class="section-header">
                <h3 class="section-title">Workflow, Defaults &amp; Target Environment</h3>
              </div>

              <div class="field-group">
                <span class="field-label">Apex Workflow Mode</span>
                <div class="choice-grid" role="radiogroup" aria-label="Apex workflow mode">
                  {#each PROJECT_WORKFLOW_OPTIONS as opt (opt.value)}
                    <button
                      type="button"
                      role="radio"
                      aria-checked={workflow === opt.value}
                      data-state={workflow === opt.value ? 'active' : 'inactive'}
                      class="choice-card"
                      class:selected={workflow === opt.value}
                      onclick={() => (workflow = opt.value)}
                    >
                      <span class="choice-top">
                        <span class="choice-title">{opt.label}</span>
                        <span class="choice-radio" class:active={workflow === opt.value} aria-hidden="true"></span>
                      </span>
                      <span class="choice-sub">{opt.detail}</span>
                    </button>
                  {/each}
                </div>
              </div>

              <div class="grid-3">
                <div class="field-group">
                  <span class="field-label">Default Harness</span>
                  <ApexSelect
                    bind:value={defaultHarness}
                    ariaLabel="Project default harness"
                    compact={true}
                    fullWidth={true}
                    disabled={busy}
                    options={harnessSelectOptions}
                  />
                </div>
                <div class="field-group">
                  <span class="field-label">Default Model</span>
                  <ApexSelect
                    bind:value={defaultModel}
                    ariaLabel="Project default model"
                    compact={true}
                    fullWidth={true}
                    disabled={busy}
                    options={modelSelectOptions}
                  />
                </div>
                <div class="field-group">
                  <span class="field-label">Default Effort</span>
                  <ApexSelect
                    bind:value={defaultEffort}
                    ariaLabel="Project default effort"
                    compact={true}
                    fullWidth={true}
                    disabled={busy}
                    options={effortSelectOptions}
                  />
                </div>
              </div>

              <div class="grid-2">
                <div class="field-group">
                  <label class="field-label" for="onboard-desc">Description (optional)</label>
                  <input
                    id="onboard-desc"
                    type="text"
                    class="text-input"
                    autocomplete="off"
                    bind:value={description}
                    placeholder="Short project summary…"
                    disabled={busy}
                  />
                </div>
                <div class="field-group">
                  <label class="field-label" for="onboard-tags">Tags (comma-separated, optional)</label>
                  <input
                    id="onboard-tags"
                    type="text"
                    class="text-input"
                    autocomplete="off"
                    bind:value={tagsText}
                    placeholder="go, svelte, backend…"
                    disabled={busy}
                  />
                </div>
              </div>

              <div class="field-group">
                {@render envEditorFields('onboard')}
              </div>

              <div class="preview-block">
                <button
                  type="button"
                  class="preview-toggle"
                  aria-expanded={showJsonPreview}
                  onclick={() => (showJsonPreview = !showJsonPreview)}
                >
                  <span class="preview-toggle-label">
                    <span class="preview-chevron" class:open={showJsonPreview} aria-hidden="true">▸</span>
                    <span>Live JSON Preview ({rootConfigFile ? 'apex.config.json' : '.apex/config.json'})</span>
                  </span>
                  <span class="mono muted-inline">{formatEnvSummary(currentEnvConfig)}</span>
                </button>
                {#if showJsonPreview}
                  <pre class="json-pre"><code>{previewJson}</code></pre>
                {/if}
              </div>
            </section>
          {/if}

        <!-- ==================== MANAGE EXISTING PROJECT ==================== -->
        {:else}
          {#if workspace && workspace.repos.length > 1 && (activeTab === 'config' || activeTab === 'offload')}
            <div class="repo-picker-row">
              <span class="field-label">Repository</span>
              <ApexSelect
                bind:value={selectedRepoRoot}
                ariaLabel="Repository to configure"
                compact={true}
                fullWidth={true}
                options={manageRepoOptions}
                onChange={(val) => {
                  if (val) {
                    offloadTargetStateDir = '';
                    offloadTargetWorkersDir = '';
                    void loadProjectConfig(val);
                  }
                }}
              />
            </div>
          {/if}

          {#if configLoading && !configSnapshot && activeTab !== 'relocate'}
            <div class="empty-state" aria-live="polite">Loading project configuration…</div>
          {:else if activeTab === 'config'}
            <form class="section" onsubmit={submitSaveConfig}>
              <div class="section-head-row">
                <h3 class="section-title">Static Project Config</h3>
                <div class="pill-row">
                  {#if configSnapshot?.exists}
                    <span class="pill pill-ok">Configured</span>
                  {:else}
                    <span class="pill">Not created yet</span>
                  {/if}
                  {#if configSnapshot?.offloaded}
                    <span class="pill pill-warn">Offloaded</span>
                  {/if}
                </div>
              </div>

              {#if configSnapshot?.error}
                <div class="banner err-banner" role="alert">
                  <span>Config error: {configSnapshot.error}</span>
                </div>
              {/if}

              {#if configSnapshot?.configPath}
                <div class="path-well">
                  <span class="path-well-key">File</span>
                  <code class="path-well-val truncate" title={configSnapshot.configPath} translate="no">
                    {configSnapshot.configPath}
                  </code>
                </div>
              {/if}

              <div class="grid-2">
                <div class="field-group">
                  <label class="field-label" for="cfg-name">Project Name</label>
                  <input
                    id="cfg-name"
                    type="text"
                    class="text-input"
                    autocomplete="off"
                    bind:value={projectName}
                    disabled={busy}
                  />
                </div>
                <div class="field-group">
                  <label class="field-label" for="cfg-tags">Tags (comma-separated)</label>
                  <input
                    id="cfg-tags"
                    type="text"
                    class="text-input"
                    autocomplete="off"
                    bind:value={tagsText}
                    placeholder="go, cli, web…"
                    disabled={busy}
                  />
                </div>
              </div>

              <div class="field-group">
                <label class="field-label" for="cfg-desc">Description</label>
                <input
                  id="cfg-desc"
                  type="text"
                  class="text-input"
                  autocomplete="off"
                  bind:value={description}
                  placeholder="Optional project description…"
                  disabled={busy}
                />
              </div>

              <div class="field-group">
                <span class="field-label">Workflow Mode</span>
                <div class="seg-group" role="radiogroup" aria-label="Workflow mode">
                  {#each PROJECT_WORKFLOW_OPTIONS as opt (opt.value)}
                    <button
                      type="button"
                      role="radio"
                      aria-checked={workflow === opt.value}
                      data-state={workflow === opt.value ? 'active' : 'inactive'}
                      class="seg-btn"
                      class:selected={workflow === opt.value}
                      onclick={() => (workflow = opt.value)}
                    >
                      {opt.label}
                    </button>
                  {/each}
                </div>
              </div>

              <div class="grid-3">
                <div class="field-group">
                  <span class="field-label">Default Harness</span>
                  <ApexSelect
                    bind:value={defaultHarness}
                    ariaLabel="Default harness"
                    compact={true}
                    fullWidth={true}
                    disabled={busy}
                    options={harnessSelectOptions}
                  />
                </div>
                <div class="field-group">
                  <span class="field-label">Default Model</span>
                  <ApexSelect
                    bind:value={defaultModel}
                    ariaLabel="Default model"
                    compact={true}
                    fullWidth={true}
                    disabled={busy}
                    options={modelSelectOptions}
                  />
                </div>
                <div class="field-group">
                  <span class="field-label">Default Effort</span>
                  <ApexSelect
                    bind:value={defaultEffort}
                    ariaLabel="Default effort"
                    compact={true}
                    fullWidth={true}
                    disabled={busy}
                    options={effortSelectOptions}
                  />
                </div>
              </div>

              <div class="env-link-card">
                <div class="env-link-info">
                  <span class="field-label">Target Environment &amp; Sandbox</span>
                  <div class="pill-row">
                    <span class="mono">{formatEnvSummary(savedEnvConfig)}</span>
                    {#if isActiveSandboxMode(savedEnvConfig?.sandbox?.mode)}
                      <span
                        class="pill"
                        class:pill-ok={savedEnvConfig?.sandbox?.mode === 'workspace'}
                        class:pill-warn={savedEnvConfig?.sandbox?.mode === 'strict'}
                      >
                        {formatSandboxBadge(savedEnvConfig?.sandbox?.mode)}
                      </span>
                    {/if}
                  </div>
                </div>
                <button
                  type="button"
                  class="btn"
                  onclick={switchToManageEnvironmentTab}
                >
                  Configure Environment →
                </button>
              </div>

              <div class="field-group">
                <label class="field-label" for="cfg-skills-dir">Skills Directory (optional)</label>
                <input
                  id="cfg-skills-dir"
                  type="text"
                  class="text-input mono"
                  spellcheck="false"
                  autocomplete="off"
                  bind:value={skillsDir}
                  placeholder=".agents/skills…"
                  disabled={busy}
                />
              </div>

              <label class="check-row">
                <input type="checkbox" bind:checked={rootConfigFile} disabled={busy} />
                <span>Store config at repo root (<code>apex.config.json</code>) instead of <code>.apex/config.json</code></span>
              </label>

              <div class="preview-block">
                <button
                  type="button"
                  class="preview-toggle"
                  aria-expanded={showJsonPreview}
                  onclick={() => (showJsonPreview = !showJsonPreview)}
                >
                  <span class="preview-toggle-label">
                    <span class="preview-chevron" class:open={showJsonPreview} aria-hidden="true">▸</span>
                    <span>Preview JSON</span>
                  </span>
                  <span class="mono muted-inline">{rootConfigFile ? 'apex.config.json' : '.apex/config.json'}</span>
                </button>
                {#if showJsonPreview}
                  <pre class="json-pre"><code>{previewJson}</code></pre>
                {/if}
              </div>

              <div class="inline-actions">
                <button type="submit" class="btn btn-accent" disabled={busy || !selectedRepoRoot}>
                  {busy ? 'Saving…' : 'Save Static Config'}
                </button>
              </div>
            </form>
          {:else if activeTab === 'environment'}
            <form class="section" onsubmit={submitSaveEnvironmentConfig}>
              <!-- Live Environment Status & Lifecycle Card -->
              <div class="inspect-card">
                <div class="inspect-head">
                  <div class="env-live-title">
                    <span
                      class="env-status-dot tone-{envStateTone(envStatus?.state)}"
                      aria-hidden="true"
                    ></span>
                    <span class="inspect-name">
                      {envStatus?.summary || formatEnvSummary(currentEnvConfig)}
                    </span>
                    <span class="pill pill-tone-{envStateTone(envStatus?.state)}">
                      {envStatusLoading && !envStatus ? 'Checking…' : envStateLabel(envStatus?.state)}
                    </span>
                  </div>
                  <div class="pill-row">
                    {#if envStatus?.credentialId}
                      <span
                        class="pill"
                        class:pill-ok={envStatus.credentialBound}
                        class:pill-warn={!envStatus.credentialBound}
                      >
                        {envStatus.credentialBound ? 'Vault key bound' : 'Credential missing'}
                      </span>
                    {/if}
                    {#if envStatus?.hostKeyPolicy}
                      <span class="pill">hostKey: {envStatus.hostKeyPolicy}</span>
                    {/if}
                    {#if envStatus?.forwardMcp}
                      <span class="pill pill-accent">MCP forwarded</span>
                    {/if}
                    {#if isActiveSandboxMode(envStatus?.sandboxMode)}
                      <span
                        class="pill"
                        class:pill-ok={envStatus?.sandboxMode === 'workspace'}
                        class:pill-warn={envStatus?.sandboxMode === 'strict'}
                      >
                        {formatSandboxBadge(envStatus?.sandboxMode)}
                      </span>
                    {/if}
                    {#if effectiveLiveSandboxBackend}
                      <span
                        class="pill"
                        class:pill-ok={sandboxCaps ? sandboxCaps.available : effectiveLiveSandboxBackend !== 'none'}
                        class:pill-warn={sandboxCaps ? !sandboxCaps.available : effectiveLiveSandboxBackend === 'none'}
                        title={sandboxCaps?.detail || `Sandbox backend: ${effectiveLiveSandboxBackend}`}
                      >
                        backend: {effectiveLiveSandboxBackend}
                      </span>
                    {/if}
                  </div>
                </div>

                <div class="inspect-grid">
                  {#if envStatus?.guestIp}
                    <span class="k">Guest IP</span>
                    <span class="v mono tabular">{envStatus.guestIp}{envStatus.port ? `:${envStatus.port}` : ''}</span>
                  {/if}
                  {#if envStatus?.guestWorkDir}
                    <span class="k">Guest WorkDir</span>
                    <span class="v mono truncate" title={envStatus.guestWorkDir} translate="no">
                      {envStatus.guestWorkDir}
                    </span>
                  {/if}
                  {#if sandboxCaps}
                    <span class="k">Sandbox Caps</span>
                    <span class="v">
                      <span class="pill-row">
                        <span class="pill" class:pill-ok={sandboxCaps.available} class:pill-warn={!sandboxCaps.available}>
                          {sandboxCaps.backend} ({sandboxCaps.os}/{sandboxCaps.arch})
                        </span>
                        <span class="pill" class:pill-ok={sandboxCaps.fsReadOnlyEnforced} class:pill-warn={!sandboxCaps.fsReadOnlyEnforced}>
                          {sandboxCaps.fsReadOnlyEnforced ? 'FS read-only enforced' : 'FS read-only n/a'}
                        </span>
                        <span class="pill" class:pill-ok={sandboxCaps.networkIsolation} class:pill-warn={!sandboxCaps.networkIsolation}>
                          {sandboxCaps.networkIsolation ? 'Net isolation' : 'No net isolation'}
                        </span>
                      </span>
                      {#if sandboxCaps.detail}
                        <span class="muted-inline"> {sandboxCaps.detail}</span>
                      {/if}
                    </span>
                  {:else if sandboxCapsLoading}
                    <span class="k">Sandbox Caps</span>
                    <span class="v muted-inline">Checking capabilities…</span>
                  {/if}
                  {#if helperBundle}
                    <span class="k">Bundled Helpers</span>
                    <span class="v">
                      <span class="pill-row">
                        <span
                          class="pill tabular"
                          class:pill-ok={helperBundle.available && verifiedBundledHelpersCount > 0}
                          class:pill-warn={!helperBundle.available || verifiedBundledHelpersCount === 0}
                          title={helperBundle.dir || helperBundle.error || 'Helper bundle status'}
                        >
                          {helperBundle.binaries.length} bundled · {verifiedBundledHelpersCount} verified SHA-256
                        </span>
                        {#if helperBundle.version}
                          <span class="pill mono tabular">v{helperBundle.version}</span>
                        {/if}
                        {#each helperBundle.binaries as bin (bin.filename)}
                          <span
                            class="pill mono tabular"
                            class:pill-ok={bin.verified}
                            class:pill-err={!bin.verified}
                            title={`${bin.filename} (${formatBytes(bin.sizeBytes)})\nSHA-256: ${bin.sha256}`}
                          >
                            {bin.verified ? '✓' : '!'} {bin.os}/{bin.arch} ({formatBytes(bin.sizeBytes)})
                          </span>
                        {/each}
                      </span>
                      {#if helperBundle.error}
                        <span class="err-inline"> {helperBundle.error}</span>
                      {/if}
                    </span>
                  {:else if helperBundleLoading}
                    <span class="k">Bundled Helpers</span>
                    <span class="v muted-inline">Verifying checksums…</span>
                  {/if}
                  {#if envStatus?.helperInstalled !== undefined || envStatus?.helperPath}
                    <span class="k">Guest Helper</span>
                    <span class="v mono">
                      <span class="pill" class:pill-ok={envStatus?.helperInstalled} class:pill-warn={!envStatus?.helperInstalled}>
                        {envStatus?.helperInstalled ? 'Installed' : 'Not installed'}
                      </span>
                      {#if envStatus?.helperVersion}
                        <span class="tabular"> v{envStatus.helperVersion}</span>
                      {/if}
                      {#if envStatus?.helperPath}
                        <span class="muted-inline"> · {envStatus.helperPath}</span>
                      {/if}
                    </span>
                  {/if}
                  {#if envStatus?.detail}
                    <span class="k">Detail</span>
                    <span class="v">{envStatus.detail}</span>
                  {/if}
                  {#if envStatus?.error}
                    <span class="k">Error</span>
                    <span class="v err-inline">{envStatus.error}</span>
                  {/if}
                </div>

                <div class="lifecycle-actions">
                  <button
                    type="button"
                    class="btn"
                    disabled={Boolean(envActionBusy) || !workspace?.id || (envStatus ? !envStatus.canStart : false)}
                    onclick={() => void handleStartEnv()}
                  >
                    {envActionBusy === 'start' ? 'Starting…' : '▶ Start'}
                  </button>
                  <button
                    type="button"
                    class="btn"
                    disabled={Boolean(envActionBusy) || !workspace?.id || (envStatus ? !envStatus.canStop : false)}
                    onclick={() => void handleStopEnv(false)}
                  >
                    {envActionBusy === 'stop' ? 'Stopping…' : '■ Stop'}
                  </button>
                  <button
                    type="button"
                    class="btn"
                    disabled={Boolean(envActionBusy) || !workspace?.id}
                    onclick={() => void handleProbeEnv()}
                  >
                    {envActionBusy === 'probe' ? 'Probing…' : '✓ Probe / Test Connection'}
                  </button>
                  <button
                    type="button"
                    class="btn"
                    disabled={Boolean(envActionBusy) || !workspace?.id || (envStatus ? !envStatus.canAttach : false)}
                    onclick={() => void handleAttachEnv()}
                  >
                    {envActionBusy === 'attach' ? 'Launching…' : '⌘ Attach Terminal'}
                  </button>
                  {#if canBootstrapHelper}
                    <button
                      type="button"
                      class="btn btn-accent"
                      disabled={Boolean(envActionBusy) || !workspace?.id}
                      title="Upload & verify bundled apex-remote helper binary on guest"
                      onclick={() => void handleBootstrapHelper()}
                    >
                      {envActionBusy === 'bootstrap' ? 'Deploying…' : '⇧ Deploy / Verify Helper'}
                    </button>
                  {/if}
                </div>

                {#if envForceStopPending}
                  <div class="banner warn-banner" role="alert">
                    <span>Active threads are running in this workspace. Force-stopping will stop those threads first.</span>
                    <div class="force-stop-btns">
                      <button
                        type="button"
                        class="mini-btn danger-mini"
                        disabled={Boolean(envActionBusy)}
                        onclick={() => void handleStopEnv(true)}
                      >
                        Force Stop
                      </button>
                      <button
                        type="button"
                        class="mini-btn"
                        onclick={() => (envForceStopPending = false)}
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                {/if}
              </div>

              {#if helperBootstrapResult}
                <div class="inspect-card">
                  <div class="inspect-head">
                    <span class="subcard-title">Helper Bootstrap Result</span>
                    <div class="pill-row">
                      <span class="pill" class:pill-accent={helperBootstrapResult.uploaded} class:pill-ok={!helperBootstrapResult.uploaded}>
                        {helperBootstrapResult.uploaded ? 'Uploaded' : 'Already up to date'}
                      </span>
                      <span class="pill" class:pill-ok={helperBootstrapResult.verified} class:pill-err={!helperBootstrapResult.verified}>
                        {helperBootstrapResult.verified ? '✓ SHA-256 verified' : 'Unverified'}
                      </span>
                    </div>
                  </div>
                  <div class="inspect-grid">
                    <span class="k">Helper Path</span>
                    <span class="v mono truncate" title={helperBootstrapResult.helperPath} translate="no">
                      {helperBootstrapResult.helperPath || '—'}
                    </span>
                    <span class="k">Platform</span>
                    <span class="v mono">{helperBootstrapResult.os}/{helperBootstrapResult.arch}</span>
                    <span class="k">Version</span>
                    <span class="v mono tabular">
                      {helperBootstrapResult.version || '—'}{#if helperBootstrapResult.protocolVersion}{' '}(proto v{helperBootstrapResult.protocolVersion}){/if}
                    </span>
                    <span class="k">SHA-256</span>
                    <span class="v mono tabular" title={helperBootstrapResult.sha256}>
                      {truncateSha256(helperBootstrapResult.sha256, 16) || '—'}
                    </span>
                    {#if helperBootstrapResult.sandboxCaps}
                      <span class="k">Guest Sandbox</span>
                      <span class="v">
                        <span class="pill-row">
                          <span
                            class="pill"
                            class:pill-ok={helperBootstrapResult.sandboxCaps.available}
                            class:pill-warn={!helperBootstrapResult.sandboxCaps.available}
                          >
                            {helperBootstrapResult.sandboxCaps.backend}
                          </span>
                          <span class="pill" class:pill-ok={helperBootstrapResult.sandboxCaps.fsReadOnlyEnforced}>
                            {helperBootstrapResult.sandboxCaps.fsReadOnlyEnforced ? 'FS-RO' : 'No FS-RO'}
                          </span>
                          <span class="pill" class:pill-ok={helperBootstrapResult.sandboxCaps.networkIsolation}>
                            {helperBootstrapResult.sandboxCaps.networkIsolation ? 'Net-iso' : 'No net-iso'}
                          </span>
                        </span>
                      </span>
                    {/if}
                    {#if helperBootstrapResult.detail}
                      <span class="k">Detail</span>
                      <span class="v">{helperBootstrapResult.detail}</span>
                    {/if}
                  </div>
                </div>
              {/if}

              {#if envProbeResult}
                <div class="inspect-card">
                  <div class="inspect-head">
                    <span class="subcard-title">Probe Result</span>
                    <div class="pill-row">
                      <span
                        class="pill"
                        class:pill-ok={envProbeResult.reachable}
                        class:pill-err={!envProbeResult.reachable}
                      >
                        {envProbeResult.reachable ? 'Reachable' : 'Unreachable'}
                      </span>
                      <span
                        class="pill"
                        class:pill-ok={envProbeResult.guestWorkDirOk}
                        class:pill-warn={!envProbeResult.guestWorkDirOk}
                      >
                        {envProbeResult.guestWorkDirOk ? 'WorkDir ok' : 'WorkDir missing'}
                      </span>
                    </div>
                  </div>
                  <div class="inspect-grid">
                    {#if envProbeResult.guestOs}
                      <span class="k">Guest OS</span>
                      <span class="v mono">{envProbeResult.guestOs}</span>
                    {/if}
                    {#if envProbeResult.gitBranch}
                      <span class="k">Git Branch</span>
                      <span class="v mono">{envProbeResult.gitBranch}</span>
                    {/if}
                    <span class="k">Guest Agents</span>
                    <span class="v">
                      {#if envProbeResult.availableAgents.length > 0}
                        <span class="pill-row">
                          {#each envProbeResult.availableAgents as ag (ag)}
                            <span class="pill pill-accent" translate="no">{ag}</span>
                          {/each}
                        </span>
                      {:else}
                        <span class="muted-inline">None detected on PATH</span>
                      {/if}
                    </span>
                    {#if envProbeResult.helperInstalled !== undefined || envProbeResult.helperVersion || envProbeResult.helperPath}
                      <span class="k">Remote Helper</span>
                      <span class="v mono">
                        <span class="pill" class:pill-ok={envProbeResult.helperInstalled} class:pill-warn={!envProbeResult.helperInstalled}>
                          {envProbeResult.helperInstalled ? 'Installed' : 'Not installed'}
                        </span>
                        {#if envProbeResult.helperVersion}
                          <span class="tabular"> v{envProbeResult.helperVersion}</span>
                        {/if}
                        {#if envProbeResult.helperPath}
                          <span class="muted-inline"> · {envProbeResult.helperPath}</span>
                        {/if}
                      </span>
                    {/if}
                    {#if envProbeResult.sandboxCaps}
                      <span class="k">Guest Sandbox</span>
                      <span class="v">
                        <span class="pill-row">
                          <span
                            class="pill"
                            class:pill-ok={envProbeResult.sandboxCaps.available}
                            class:pill-warn={!envProbeResult.sandboxCaps.available}
                          >
                            {envProbeResult.sandboxCaps.backend} ({envProbeResult.sandboxCaps.os}/{envProbeResult.sandboxCaps.arch})
                          </span>
                          <span class="pill" class:pill-ok={envProbeResult.sandboxCaps.fsReadOnlyEnforced}>
                            {envProbeResult.sandboxCaps.fsReadOnlyEnforced ? 'FS-RO' : 'No FS-RO'}
                          </span>
                          <span class="pill" class:pill-ok={envProbeResult.sandboxCaps.networkIsolation}>
                            {envProbeResult.sandboxCaps.networkIsolation ? 'Net-iso' : 'No net-iso'}
                          </span>
                        </span>
                        {#if envProbeResult.sandboxCaps.detail}
                          <span class="muted-inline"> {envProbeResult.sandboxCaps.detail}</span>
                        {/if}
                      </span>
                    {/if}
                  </div>
                  {#if envProbeResult.warnings && envProbeResult.warnings.length > 0}
                    <div class="banner warn-banner">
                      <span>{envProbeResult.warnings.join(' · ')}</span>
                    </div>
                  {/if}
                  {#if envProbeResult.error}
                    <div class="banner err-banner" role="alert">
                      <span>Probe error: {envProbeResult.error}</span>
                    </div>
                  {/if}
                </div>
              {/if}

              <!-- Environment Configuration Editor -->
              <div class="field-group">
                {@render envEditorFields('manage-env')}
              </div>

              <div class="inline-actions">
                <button
                  type="submit"
                  class="btn btn-accent"
                  disabled={busy || !selectedRepoRoot}
                >
                  {busy ? 'Saving…' : 'Save Environment Config'}
                </button>
              </div>
            </form>
          {:else if activeTab === 'offload'}
            <form class="section" onsubmit={submitOffloadState}>
              <div class="section-head-row">
                <h3 class="section-title">Offload / Move Apex State</h3>
                {#if configSnapshot}
                  <span class="pill" class:pill-warn={configSnapshot.offloaded} class:pill-ok={!configSnapshot.offloaded}>
                    {configSnapshot.offloaded ? 'Offloaded' : 'Local (.apex)'}
                  </span>
                {/if}
              </div>

              {#if configSnapshot}
                <div class="inspect-card">
                  <div class="inspect-grid">
                    <span class="k">Repo Root</span>
                    <span class="v mono truncate" title={configSnapshot.root} translate="no">{configSnapshot.root}</span>
                    <span class="k">State Dir</span>
                    <span class="v mono truncate" title={configSnapshot.resolvedStateDir} translate="no">
                      {configSnapshot.resolvedStateDir}
                    </span>
                    <span class="k">Workers Dir</span>
                    <span class="v mono truncate" title={configSnapshot.resolvedWorkersDir} translate="no">
                      {configSnapshot.resolvedWorkersDir}
                    </span>
                    <span class="k">Skills Dir</span>
                    <span class="v mono truncate" title={configSnapshot.resolvedSkillsDir} translate="no">
                      {configSnapshot.resolvedSkillsDir}
                    </span>
                  </div>
                </div>
              {/if}

              <div class="field-group">
                <label class="field-label" for="offload-state-input">Target State Directory</label>
                <div class="input-row">
                  <input
                    id="offload-state-input"
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    bind:value={offloadTargetStateDir}
                    placeholder="/Volumes/SSD/apex-state/my-repo…"
                    disabled={busy}
                  />
                  <button
                    type="button"
                    class="btn"
                    disabled={busy}
                    onclick={() =>
                      void pickFolderInto('Select Target State Directory', (picked) => {
                        offloadTargetStateDir = picked;
                      })}
                  >
                    Browse…
                  </button>
                </div>
                <div class="quick-fill-row">
                  {#if prefs.defaultOffloadRoot && selectedRepoRoot}
                    <button
                      type="button"
                      class="mini-btn"
                      disabled={busy}
                      onclick={() => {
                        const wsName = workspace?.name || deriveProjectNameFromPathOrUrl(selectedRepoRoot);
                        offloadTargetStateDir = suggestOffloadPath(prefs.defaultOffloadRoot ?? '', wsName);
                      }}
                    >
                      Fill from Default Offload Root
                    </button>
                  {/if}
                  {#if selectedRepoRoot}
                    <button
                      type="button"
                      class="mini-btn"
                      disabled={busy}
                      onclick={() => {
                        const restored = computeRestoreLocalOffloadTargets(
                          selectedRepoRoot,
                          configSnapshot?.config.directories?.workersDir,
                          configSnapshot?.resolvedWorkersDir,
                        );
                        offloadTargetStateDir = restored.targetStateDir;
                        offloadTargetWorkersDir = restored.targetWorkersDir;
                        offloadUseRootFile = false;
                      }}
                    >
                      Restore Local (.apex/)
                    </button>
                  {/if}
                </div>
              </div>

              <div class="field-group">
                <label class="field-label" for="offload-workers-input">
                  Target Workers Directory (optional)
                </label>
                <div class="input-row">
                  <input
                    id="offload-workers-input"
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    bind:value={offloadTargetWorkersDir}
                    placeholder="Defaults to <targetStateDir>/workers…"
                    disabled={busy}
                  />
                  <button
                    type="button"
                    class="btn"
                    disabled={busy}
                    onclick={() =>
                      void pickFolderInto('Select Target Workers Directory', (picked) => {
                        offloadTargetWorkersDir = picked;
                      })}
                  >
                    Browse…
                  </button>
                </div>
              </div>

              <div class="seg-group" role="radiogroup" aria-label="Offload transfer mode">
                <button
                  type="button"
                  role="radio"
                  aria-checked={!offloadCopyOnly}
                  data-state={!offloadCopyOnly ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={!offloadCopyOnly}
                  onclick={() => (offloadCopyOnly = false)}
                >
                  Move State (verify &amp; clean old)
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={offloadCopyOnly}
                  data-state={offloadCopyOnly ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={offloadCopyOnly}
                  onclick={() => (offloadCopyOnly = true)}
                >
                  Copy Only (keep old copy)
                </button>
              </div>

              <label class="check-row">
                <input type="checkbox" bind:checked={offloadUseRootFile} disabled={busy} />
                <span>Write pointer in repo-root <code>apex.config.json</code></span>
              </label>

              {#if offloadResult}
                <div class="inspect-card">
                  <div class="inspect-grid">
                    <span class="k">Moved From</span>
                    <span class="v mono truncate" translate="no">{offloadResult.oldStateDir}</span>
                    <span class="k">Moved To</span>
                    <span class="v mono truncate" translate="no">{offloadResult.newStateDir}</span>
                    <span class="k">Config</span>
                    <span class="v mono truncate" translate="no">{offloadResult.configPath}</span>
                    <span class="k">Files Copied</span>
                    <span class="v mono tabular">
                      {offloadResult.copiedFiles} ({offloadResult.copyOnly ? 'copy only' : 'moved'})
                    </span>
                  </div>
                </div>
              {/if}

              <div class="inline-actions">
                <button
                  type="submit"
                  class="btn btn-accent"
                  disabled={busy || !selectedRepoRoot || !offloadTargetStateDir.trim()}
                >
                  {busy ? 'Offloading…' : offloadCopyOnly ? 'Copy Apex State' : 'Move Apex State'}
                </button>
              </div>
            </form>
          {:else}
            <form class="section" onsubmit={submitRelocate}>
              <div class="section-header">
                <h3 class="section-title">Relocate Project Workspace</h3>
              </div>

              {#if workspace}
                <div class="inspect-card">
                  <div class="inspect-grid">
                    <span class="k">Workspace</span>
                    <span class="v">{workspace.name}</span>
                    <span class="k">Current Root</span>
                    <span class="v mono truncate" title={workspace.roots[0] ?? ''} translate="no">
                      {workspace.roots[0] ?? '—'}
                    </span>
                  </div>
                </div>
              {/if}

              <div class="banner warn-banner" role="note">
                <span>
                  Active threads (starting, idle, running, or waiting for permission) in this workspace must be stopped before relocating. Stopped and archived thread directories update automatically.
                </span>
              </div>

              <div class="seg-group" role="radiogroup" aria-label="Relocation mode">
                <button
                  type="button"
                  role="radio"
                  aria-checked={relocateMode === 'move'}
                  data-state={relocateMode === 'move' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={relocateMode === 'move'}
                  onclick={() => {
                    relocateMode = 'move';
                    relocateTargetIsParent = true;
                  }}
                >
                  Move Directory
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={relocateMode === 'copy'}
                  data-state={relocateMode === 'copy' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={relocateMode === 'copy'}
                  onclick={() => {
                    relocateMode = 'copy';
                    relocateTargetIsParent = true;
                  }}
                >
                  Copy Directory
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={relocateMode === 'relink'}
                  data-state={relocateMode === 'relink' ? 'active' : 'inactive'}
                  class="seg-btn"
                  class:selected={relocateMode === 'relink'}
                  onclick={() => {
                    relocateMode = 'relink';
                    relocateTargetIsParent = false;
                  }}
                >
                  Relink Existing Path
                </button>
              </div>

              <div class="field-group">
                <label class="field-label" for="relocate-target-input">
                  {relocateTargetIsParent ? 'Destination Parent Directory' : 'Target Project Path'}
                </label>
                <div class="input-row">
                  <input
                    id="relocate-target-input"
                    type="text"
                    class="text-input mono grow"
                    spellcheck="false"
                    autocomplete="off"
                    bind:value={relocateTargetDir}
                    placeholder={relocateTargetIsParent ? '/Volumes/Code/Projects…' : '/Volumes/Code/Projects/my-repo…'}
                    disabled={busy}
                  />
                  <button
                    type="button"
                    class="btn"
                    disabled={busy}
                    onclick={() =>
                      void pickFolderInto(
                        relocateTargetIsParent ? 'Select Destination Parent Directory' : 'Select Target Project Folder',
                        (picked) => {
                          relocateTargetDir = picked;
                        },
                      )}
                  >
                    Browse…
                  </button>
                </div>
              </div>

              <label class="check-row">
                <input type="checkbox" bind:checked={relocateTargetIsParent} disabled={busy} />
                <span>Treat target as parent directory (place workspace folder inside target)</span>
              </label>

              <label class="check-row">
                <input type="checkbox" bind:checked={relocateUpdateConfig} disabled={busy} />
                <span>Update static project config path metadata if present</span>
              </label>

              {#if relocateResult}
                <div class="inspect-card">
                  <div class="inspect-grid">
                    <span class="k">Old Root</span>
                    <span class="v mono truncate" translate="no">{relocateResult.oldRoot}</span>
                    <span class="k">New Root</span>
                    <span class="v mono truncate" translate="no">{relocateResult.newRoot}</span>
                    <span class="k">Threads Updated</span>
                    <span class="v mono tabular">{relocateResult.updatedThreads} stopped/archived</span>
                  </div>
                </div>
              {/if}

              <div class="inline-actions">
                <button
                  type="submit"
                  class="btn btn-accent"
                  disabled={busy || !workspace || !relocateTargetDir.trim()}
                >
                  {busy ? 'Relocating…' : 'Relocate Workspace'}
                </button>
              </div>
            </form>
          {/if}
        {/if}
      </div>

      {#if mode === 'onboard'}
        <footer class="modal-foot" data-slot="modal-footer">
          <div class="foot-left">
            {#if step > 1}
              <button type="button" class="btn" disabled={busy} onclick={handlePrevStep}>
                ← Back
              </button>
            {:else}
              <button type="button" class="btn-ghost" disabled={busy} onclick={onClose}>
                Cancel
              </button>
            {/if}
          </div>

          <div class="foot-right">
            {#if step < 3}
              <button type="button" class="btn btn-accent" disabled={busy} onclick={handleNextStep}>
                Next →
              </button>
            {:else}
              <button
                type="button"
                class="btn"
                disabled={busy}
                onclick={() => void submitOnboard(false)}
              >
                {busy ? 'Working…' : 'Save & Open Workspace'}
              </button>
              <button
                type="button"
                class="btn btn-accent"
                disabled={busy}
                onclick={() => void submitOnboard(true)}
              >
                {busy ? 'Working…' : 'Onboard & Run /apex-init'}
              </button>
            {/if}
          </div>
        </footer>
      {/if}

      {#if notice}
        <div
          class="floating-notice"
          class:above-footer={mode === 'onboard'}
          role="status"
          aria-live="polite"
        >
          <span class="floating-notice-text">✓ {notice}</span>
          <button
            type="button"
            class="dismiss-btn"
            aria-label="Dismiss notice"
            onclick={() => (notice = null)}
          >
            ×
          </button>
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 120;
    background: var(--backdrop);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
    overscroll-behavior: contain;
    animation: onboard-fade-in var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .modal {
    position: relative;
    width: min(820px, calc(100vw - 40px));
    max-height: min(88vh, 820px);
    display: flex;
    flex-direction: column;
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border);
    border-radius: var(--radius-xl, 14px);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    box-shadow:
      var(--shadow-lg, 0 20px 56px rgba(0, 0, 0, 0.48)),
      inset 0 1px 0 color-mix(in srgb, var(--fg) 6%, transparent);
    overflow: hidden;
    overscroll-behavior: contain;
    animation: onboard-pop-in 170ms var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .modal-head {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding: 14px 20px 13px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    flex-shrink: 0;
  }

  .head-top-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
  }

  .head-title-wrap {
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

  .modal-title {
    margin: 0;
    font-size: 14.5px;
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--fg);
    text-wrap: balance;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .head-nav-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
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

  .icon-close-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-hover);
  }

  /* Step Indicator Pills */
  .stepper {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .step-connector {
    width: 18px;
    height: 1px;
    background: var(--border);
    flex-shrink: 0;
  }

  .step-pill {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    padding: 5px 11px 5px 7px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-pill, 999px);
    background: transparent;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .step-pill:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .step-num {
    width: 18px;
    height: 18px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    font-weight: 600;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .step-pill.done {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-color: color-mix(in srgb, var(--ok) 28%, transparent);
  }

  .step-pill.done .step-num {
    background: var(--ok);
    color: var(--accent-fg, #ffffff);
  }

  .step-pill.selected {
    color: var(--fg);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 42%, transparent);
  }

  .step-pill.selected .step-num {
    background: var(--accent);
    color: var(--accent-fg, #ffffff);
  }

  /* Manage Mode Tabs */
  .tab-nav {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding: 3px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-wrap: wrap;
  }

  .tab-btn {
    padding: 5px 11px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .tab-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .tab-btn.selected {
    color: var(--fg);
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  /* Modal Body & Footer */
  .modal-body {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 20px 24px 24px;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .modal-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 13px 20px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    flex-shrink: 0;
  }

  .foot-left,
  .foot-right,
  .inline-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  .inline-actions {
    justify-content: flex-end;
    padding-top: 6px;
  }

  .section {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .section-header {
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .section-head-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
  }

  .section-title {
    margin: 0;
    font-size: 13.5px;
    font-weight: 600;
    letter-spacing: -0.01em;
    color: var(--fg);
    text-wrap: balance;
  }

  .subcard-title {
    font-size: 12.5px;
    font-weight: 600;
    color: var(--fg);
  }

  .hint {
    margin: 0;
    font-size: 12.5px;
    color: var(--fg-muted);
    line-height: 1.5;
  }

  .hint code,
  .field-hint code,
  .field-label code,
  .check-row code,
  .banner code {
    font-family: var(--font-mono);
    font-size: 0.9em;
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
  }

  .path-well {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 12px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    min-width: 0;
  }

  .path-well-key {
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .path-well-val {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg-muted);
    flex: 1 1 auto;
    min-width: 0;
  }

  .repo-picker-row {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 10px 14px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  /* Recessed Segmented Controls */
  .seg-group {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 3px;
    padding: 3px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    align-self: flex-start;
  }

  .seg-btn {
    padding: 5px 11px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .seg-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .seg-btn.selected {
    color: var(--fg);
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  /* Spacious Option Cards */
  .choice-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(176px, 1fr));
    gap: 10px;
  }

  .choice-card {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 6px;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .choice-card:hover {
    background: var(--bg-hover);
    border-color: var(--border-strong);
    transform: translateY(-1px);
  }

  .choice-card.selected {
    border-color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 30%, transparent);
  }

  .choice-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .choice-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
  }

  .choice-card.selected .choice-title {
    color: var(--accent);
  }

  .choice-radio {
    width: 14px;
    height: 14px;
    border-radius: var(--radius-pill, 999px);
    border: 1.5px solid var(--border-strong);
    flex-shrink: 0;
  }

  .choice-radio.active {
    border-color: var(--accent);
    background: radial-gradient(circle, var(--accent) 42%, transparent 48%);
  }

  .choice-sub {
    font-size: 11.5px;
    color: var(--fg-muted);
    line-height: 1.4;
  }

  /* Subcards & Forms */
  .subcard {
    display: flex;
    flex-direction: column;
    gap: 14px;
    padding: 14px 16px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 12px;
  }

  .grid-3 {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 12px;
  }

  .field-group {
    display: flex;
    flex-direction: column;
    gap: 5px;
    min-width: 0;
  }

  .field-label {
    font-size: 12px;
    font-weight: 500;
    color: var(--fg-muted);
  }

  .field-hint {
    font-size: 11.5px;
    color: var(--fg-dim);
    line-height: 1.4;
  }

  .input-row {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .text-input {
    width: 100%;
    min-width: 0;
    padding: 7px 10px;
    font-size: 12.5px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .text-input.mono {
    font-size: 12px;
  }

  .grow {
    flex: 1 1 auto;
  }

  /* Buttons */
  .btn,
  .btn-ghost,
  .mini-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    font-weight: 500;
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .btn {
    padding: 7px 13px;
    font-size: 12.5px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-elevated);
    color: var(--fg);
    border: 1px solid var(--border);
  }

  .btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .btn:disabled,
  .btn-ghost:disabled,
  .mini-btn:disabled {
    opacity: 0.48;
    cursor: not-allowed;
  }

  .btn-accent {
    background: var(--accent);
    color: var(--accent-fg, #ffffff);
    border-color: transparent;
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .btn-accent:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 88%, var(--accent-fg, #ffffff));
    border-color: transparent;
    color: var(--accent-fg, #ffffff);
  }

  .btn-ghost {
    padding: 7px 12px;
    font-size: 12.5px;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    border: 1px solid transparent;
  }

  .btn-ghost:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .quick-fill-row {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    margin-top: 4px;
  }

  .mini-btn {
    padding: 4px 9px;
    font-size: 11.5px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-elevated);
    color: var(--fg-muted);
    border: 1px solid var(--border);
  }

  .mini-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .danger-mini {
    color: var(--err);
    border-color: color-mix(in srgb, var(--err) 30%, transparent);
  }

  .danger-mini:hover:not(:disabled) {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 55%, transparent);
  }

  /* Focus-visible rings */
  .icon-close-btn:focus-visible,
  .step-pill:focus-visible,
  .tab-btn:focus-visible,
  .seg-btn:focus-visible,
  .choice-card:focus-visible,
  .text-input:focus-visible,
  .btn:focus-visible,
  .btn-ghost:focus-visible,
  .mini-btn:focus-visible,
  .preview-toggle:focus-visible,
  .dismiss-btn:focus-visible {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .check-row {
    display: inline-flex;
    align-items: center;
    gap: 9px;
    min-height: 24px;
    font-size: 12.5px;
    color: var(--fg);
    cursor: pointer;
    line-height: 1.4;
  }

  .check-row input[type='checkbox'] {
    accent-color: var(--accent);
    margin: 0;
    flex-shrink: 0;
    cursor: pointer;
  }

  /* Inspect / Status / Diagnostic Cards */
  .inspect-card {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding: 14px 16px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .inspect-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
  }

  .inspect-name {
    font-weight: 600;
    color: var(--fg);
    font-size: 13px;
  }

  .inspect-grid {
    display: grid;
    grid-template-columns: 112px minmax(0, 1fr);
    font-size: 12px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .inspect-grid .k,
  .inspect-grid .v {
    padding: 7px 0;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    min-width: 0;
  }

  .inspect-grid .k {
    color: var(--fg-dim);
    font-weight: 500;
    padding-right: 12px;
  }

  .inspect-grid .v {
    color: var(--fg);
  }

  .inspect-grid .k:nth-last-child(2),
  .inspect-grid .v:last-child {
    border-bottom: none;
    padding-bottom: 0;
  }

  /* Soft Semantic Pills */
  .pill-row {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .pill {
    display: inline-flex;
    align-items: center;
    font-size: 11px;
    font-weight: 500;
    line-height: 1.3;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    border: 1px solid transparent;
    color: var(--fg-muted);
  }

  .pill-ok,
  .pill-tone-ok {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    border-color: color-mix(in srgb, var(--ok) 25%, transparent);
  }

  .pill-accent {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 25%, transparent);
  }

  .pill-warn,
  .pill-tone-warn {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-color: color-mix(in srgb, var(--warn) 25%, transparent);
  }

  .pill-err,
  .pill-tone-err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    border-color: color-mix(in srgb, var(--err) 25%, transparent);
  }

  .pill-tone-muted {
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .env-header-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .env-discovery-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .env-live-title {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex-wrap: wrap;
  }

  .env-status-dot {
    width: 8px;
    height: 8px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .env-status-dot.tone-ok {
    background: var(--ok);
    box-shadow: 0 0 0 3px var(--ok-soft, color-mix(in srgb, var(--ok) 16%, transparent));
  }

  .env-status-dot.tone-warn {
    background: var(--warn);
    box-shadow: 0 0 0 3px var(--warn-soft, color-mix(in srgb, var(--warn) 16%, transparent));
  }

  .env-status-dot.tone-err {
    background: var(--err);
    box-shadow: 0 0 0 3px var(--err-soft, color-mix(in srgb, var(--err) 16%, transparent));
  }

  .lifecycle-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    padding-top: 4px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .force-stop-btns {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .env-toggles {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .sbx-card {
    margin-top: 2px;
  }

  .sbx-divider {
    height: 1px;
    background: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    margin: 2px 0;
  }

  .sbx-fallback-note {
    font-size: 11.5px;
    padding: 8px 11px;
  }

  .env-link-card {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 14px;
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-wrap: wrap;
  }

  .env-link-info {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 12.5px;
  }

  /* Mounts Table with Hairline Rows */
  .mounts-box {
    display: flex;
    flex-direction: column;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    overflow: hidden;
  }

  .mounts-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
    padding: 9px 12px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .mounts-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .mounts-empty {
    padding: 12px;
    font-size: 12px;
    color: var(--fg-dim);
  }

  .mount-rows {
    display: flex;
    flex-direction: column;
  }

  .mount-row-wrap {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 8px 12px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .mount-row-wrap:last-child {
    border-bottom: none;
  }

  .mount-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .mount-arrow {
    color: var(--fg-dim);
    font-size: 12px;
    flex-shrink: 0;
  }

  .mode-toggle {
    min-width: 34px;
    font-family: var(--font-mono);
  }

  .mode-toggle.rw {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-color: color-mix(in srgb, var(--warn) 35%, transparent);
  }

  .mount-warn {
    font-size: 11.5px;
    color: var(--err);
    line-height: 1.4;
  }

  .err-inline {
    color: var(--err);
  }

  /* JSON Preview Disclosure */
  .preview-block {
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    overflow: hidden;
  }

  .preview-toggle {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 9px 12px;
    border: none;
    background: transparent;
    color: var(--fg-muted);
    font-size: 12px;
    font-weight: 500;
    text-align: left;
    cursor: pointer;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .preview-toggle:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .preview-toggle-label {
    display: inline-flex;
    align-items: center;
    gap: 7px;
  }

  .preview-chevron {
    display: inline-block;
    transition: transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .preview-chevron.open {
    transform: rotate(90deg);
  }

  .json-pre {
    margin: 0;
    padding: 12px 14px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-code);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11.5px;
    max-height: 220px;
    overflow: auto;
    overscroll-behavior: contain;
    line-height: 1.5;
  }

  /* Banners & Utilities */
  .banner {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 10px;
    padding: 9px 12px;
    border-radius: var(--radius-md, 8px);
    font-size: 12px;
    line-height: 1.45;
    word-break: break-word;
  }

  .err-banner {
    border: 1px solid color-mix(in srgb, var(--err) 30%, transparent);
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .warn-banner {
    border: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .floating-notice {
    position: absolute;
    bottom: 18px;
    left: 50%;
    transform: translateX(-50%);
    z-index: 30;
    max-width: min(620px, calc(100% - 40px));
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 9px 14px;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid color-mix(in srgb, var(--ok) 36%, transparent);
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 12%, var(--bg-surface, var(--bg-elevated)));
    font-size: 12px;
    font-weight: 500;
    line-height: 1.45;
    box-shadow: var(--shadow-lg, 0 20px 56px rgba(0, 0, 0, 0.48));
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    animation: onboard-fade-in var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .floating-notice.above-footer {
    bottom: 70px;
  }

  .floating-notice-text {
    word-break: break-word;
  }

  .dismiss-btn {
    border: none;
    background: transparent;
    color: inherit;
    padding: 0 4px;
    border-radius: var(--radius-xs, 4px);
    font-size: 14px;
    line-height: 1;
    cursor: pointer;
    flex-shrink: 0;
  }

  .dismiss-btn:hover {
    background: color-mix(in srgb, currentColor 14%, transparent);
  }

  .empty-state {
    padding: 20px 16px;
    border-radius: var(--radius-lg, 12px);
    border: 1px dashed var(--border);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    font-size: 12.5px;
    text-align: center;
  }

  .mono {
    font-family: var(--font-mono);
  }

  .tabular {
    font-variant-numeric: tabular-nums;
  }

  .muted-inline {
    color: var(--fg-dim);
    font-size: 11.5px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (max-width: 640px) {
    .grid-2,
    .grid-3 {
      grid-template-columns: 1fr;
    }

    .inspect-grid {
      grid-template-columns: 96px minmax(0, 1fr);
    }
  }

  @keyframes onboard-fade-in {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }

  @keyframes onboard-pop-in {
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

    .icon-close-btn,
    .step-pill,
    .tab-btn,
    .seg-btn,
    .choice-card,
    .text-input,
    .btn,
    .btn-ghost,
    .mini-btn,
    .preview-toggle,
    .preview-chevron {
      transition: none;
    }
  }
</style>
