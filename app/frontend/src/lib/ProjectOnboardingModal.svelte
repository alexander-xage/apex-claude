<script lang="ts">
  import ApexSelect, { type ApexSelectOption } from './ApexSelect.svelte';
  import { formatError, type BackendClient } from './backend';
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
    suggestOffloadPath,
    validateOnboardingStep,
    type ProjectModalMode,
    type ProjectModalTab,
    type ProjectOnboardingStep,
  } from './onboarding';
  import type {
    AgentInfo,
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
    UIPrefs,
    Workspace,
  } from './types';

  interface Props {
    open: boolean;
    mode: ProjectModalMode;
    initialTab?: ProjectModalTab;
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

  let currentEnvConfig = $derived.by<ProjectEnvironmentConfig | undefined>(() => {
    const parsedPort = envPort.trim() ? Number(envPort.trim()) : undefined;
    return normalizeEnvForPayload({
      target: envTarget,
      distro: envDistro,
      vmName: envVmName,
      host: envHost,
      user: envUser,
      port: Number.isFinite(parsedPort) ? parsedPort : undefined,
      workDir: envWorkDir,
    });
  });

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
      environment: currentEnvConfig,
    };
    if (mode === 'manage' && configSnapshot?.exists) {
      return mergeProjectConfigForManage(configSnapshot.config, input);
    }
    return buildPreviewConfig(input);
  });

  let previewJson = $derived(formatConfigPreviewJson(previewConfig));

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
    const key = `${mode}:${workspace?.id ?? ''}:${initialTab}`;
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
      const root = workspace?.repos[0]?.path ?? workspace?.roots[0] ?? '';
      selectedRepoRoot = root;
      if (root) {
        void loadProjectConfig(root);
      } else {
        configSnapshot = null;
      }
    }
  });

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
    envTarget = cfg?.environment?.target || 'local';
    envDistro = cfg?.environment?.distro ?? '';
    envVmName = cfg?.environment?.vmName ?? '';
    envHost = cfg?.environment?.host ?? '';
    envUser = cfg?.environment?.user ?? '';
    envPort = cfg?.environment?.port ? String(cfg.environment.port) : '';
    envWorkDir = cfg?.environment?.workDir ?? '';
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
          envTarget = res.config.environment.target || 'local';
          envDistro = res.config.environment.distro ?? '';
          envVmName = res.config.environment.vmName ?? '';
          envHost = res.config.environment.host ?? '';
          envUser = res.config.environment.user ?? '';
          envPort = res.config.environment.port ? String(res.config.environment.port) : '';
          envWorkDir = res.config.environment.workDir ?? '';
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
      });
      if (msg) {
        step = s;
        error = msg;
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

  async function submitSaveConfig(event: Event): Promise<void> {
    event.preventDefault();
    if (busy || !selectedRepoRoot) return;
    error = null;
    notice = null;
    if (envTarget === 'vm' || envTarget === 'remote') {
      if (envPort.trim() !== '') {
        const parsed = Number(envPort.trim());
        if (!Number.isInteger(parsed) || parsed < 1 || parsed > 65535) {
          error = 'Environment port must be an integer between 1 and 65535.';
          return;
        }
      }
    }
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

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="backdrop" onclick={handleBackdropClick}>
    <div
      class="modal"
      role="dialog"
      aria-modal="true"
      aria-label={mode === 'onboard' ? 'Guided Project Onboarding' : 'Project Configuration & Storage'}
    >
      <header class="modal-head">
        <div class="head-left">
          <span class="modal-title">
            {mode === 'onboard' ? 'PROJECT ONBOARDING' : `PROJECT · ${workspace?.name ?? 'CONFIG'}`}
          </span>

          {#if mode === 'onboard'}
            <div class="stepper" role="tablist" aria-label="Onboarding steps">
              <button
                type="button"
                role="tab"
                aria-selected={step === 1}
                class="step-pill"
                class:selected={step === 1}
                class:done={step > 1}
                onclick={() => {
                  error = null;
                  step = 1;
                }}
              >
                1. Source
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={step === 2}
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
                2. Directories
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={step === 3}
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
                3. Defaults &amp; Env
              </button>
            </div>
          {:else}
            <div class="tab-nav" role="tablist" aria-label="Project management sections">
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'config'}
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
                aria-selected={activeTab === 'offload'}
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

        <button
          type="button"
          class="close-btn"
          disabled={busy}
          onclick={onClose}
          aria-label="Close project modal"
        >
          Esc ×
        </button>
      </header>

      <div class="modal-body">
        {#if error}
          <div class="banner err-banner" role="alert">
            <span>[err] {error}</span>
            <button type="button" class="dismiss-btn" onclick={() => (error = null)}>×</button>
          </div>
        {/if}

        {#if notice}
          <div class="banner ok-banner" role="status">
            <span>✓ {notice}</span>
            <button type="button" class="dismiss-btn" onclick={() => (notice = null)}>×</button>
          </div>
        {/if}

        <!-- ==================== GUIDED ONBOARDING WIZARD ==================== -->
        {#if mode === 'onboard'}
          {#if step === 1}
            <section class="section">
              <div class="section-title">1. PROJECT SOURCE</div>
              <p class="hint">
                Choose an existing repository/folder, clone from Git, or scaffold a fresh project directory.
              </p>

              <div class="seg-group" role="radiogroup" aria-label="Project source mode">
                <button
                  type="button"
                  role="radio"
                  aria-checked={source === 'existing'}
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
                      class="text-input grow"
                      bind:value={existingPath}
                      placeholder="/path/to/your/project"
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
                    <span>[inspect] {inspectError}</span>
                  </div>
                {/if}

                {#if inspection}
                  <div class="inspect-card">
                    <div class="inspect-head">
                      <span class="inspect-name">{inspection.name || inspection.root}</span>
                      <div class="pill-row">
                        <span class="pill" class:pill-ok={inspection.isGit}>
                          {inspection.isGit ? `git · ${inspection.branch || 'HEAD'}` : 'plain dir'}
                        </span>
                        <span class="pill" class:pill-accent={inspection.hasApex}>
                          {inspection.hasApex ? `apex (${inspection.layout || 'apex'})` : 'no apex yet'}
                        </span>
                        {#if inspection.offloaded}
                          <span class="pill pill-warn">offloaded</span>
                        {/if}
                        {#if inspection.alreadyRegisteredId}
                          <span class="pill">already in workspaces</span>
                        {/if}
                      </div>
                    </div>

                    <div class="inspect-grid">
                      <span class="k">Root</span>
                      <span class="v mono truncate" title={inspection.root}>{inspection.root}</span>
                      <span class="k">State Dir</span>
                      <span class="v mono truncate" title={inspection.resolvedStateDir}>
                        {inspection.resolvedStateDir || '—'}
                      </span>
                      {#if inspection.configPath}
                        <span class="k">Config</span>
                        <span class="v mono truncate" title={inspection.configPath}>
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
                        <span>[corrupt config] {inspection.configError}</span>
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
                    bind:value={projectName}
                    placeholder={inspection?.name || 'Auto-detected from folder'}
                    disabled={busy}
                  />
                </div>
              {:else if source === 'clone'}
                <div class="field-group">
                  <label class="field-label" for="onboard-clone-url">Git Repository URL</label>
                  <input
                    id="onboard-clone-url"
                    type="text"
                    class="text-input"
                    bind:value={cloneUrl}
                    placeholder="https://github.com/org/repo.git or git@github.com:org/repo.git"
                    disabled={busy}
                  />
                </div>

                <div class="field-group">
                  <label class="field-label" for="onboard-clone-parent">Destination Parent Directory</label>
                  <div class="input-row">
                    <input
                      id="onboard-clone-parent"
                      type="text"
                      class="text-input grow"
                      bind:value={parentDir}
                      placeholder={prefs.defaultProjectsDir || 'Default projects directory'}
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
                    class="text-input"
                    bind:value={projectName}
                    placeholder={deriveProjectNameFromPathOrUrl(cloneUrl) || 'Derived from URL'}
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
                      class="text-input grow"
                      bind:value={parentDir}
                      placeholder={prefs.defaultProjectsDir || '/path/to/projects'}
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
                    class="text-input"
                    bind:value={projectName}
                    placeholder="my-project"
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
              <div class="section-title">2. APEX DIRECTORIES &amp; OFFLOADING</div>
              <p class="hint">
                Keep Apex state inside <code>.apex/</code> or offload state &amp; worker worktrees to an external folder or drive.
              </p>

              <div class="seg-group" role="radiogroup" aria-label="Apex state location">
                <button
                  type="button"
                  role="radio"
                  aria-checked={stateMode === 'local'}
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
                        class="text-input grow"
                        bind:value={offloadStateDir}
                        placeholder={suggestedOffloadDir || '/Volumes/SSD/apex-state/project'}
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
                        class="text-input grow"
                        bind:value={offloadWorkersDir}
                        placeholder="Defaults to <stateDir>/workers"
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
                  class="text-input"
                  bind:value={skillsDir}
                  placeholder=".agents/skills"
                  disabled={busy}
                />
              </div>
            </section>
          {:else}
            <section class="section">
              <div class="section-title">3. WORKFLOW, DEFAULTS &amp; TARGET ENVIRONMENT</div>

              <div class="field-group">
                <span class="field-label">Apex Workflow Mode</span>
                <div class="choice-grid">
                  {#each PROJECT_WORKFLOW_OPTIONS as opt (opt.value)}
                    <button
                      type="button"
                      class="choice-card"
                      class:selected={workflow === opt.value}
                      onclick={() => (workflow = opt.value)}
                    >
                      <span class="choice-title">{opt.label}</span>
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
                    bind:value={description}
                    placeholder="Short project summary"
                    disabled={busy}
                  />
                </div>
                <div class="field-group">
                  <label class="field-label" for="onboard-tags">Tags (comma-separated, optional)</label>
                  <input
                    id="onboard-tags"
                    type="text"
                    class="text-input"
                    bind:value={tagsText}
                    placeholder="go, svelte, backend"
                    disabled={busy}
                  />
                </div>
              </div>

              <div class="field-group">
                <span class="field-label">Target Environment</span>
                <div class="seg-group" role="radiogroup" aria-label="Target environment">
                  {#each PROJECT_ENV_OPTIONS as opt (opt.value)}
                    <button
                      type="button"
                      role="radio"
                      aria-checked={envTarget === opt.value}
                      class="seg-btn"
                      class:selected={envTarget === opt.value}
                      title={opt.detail}
                      onclick={() => (envTarget = opt.value)}
                    >
                      {opt.label}
                    </button>
                  {/each}
                </div>
              </div>

              {#if envTarget === 'wsl'}
                <div class="subcard">
                  <div class="field-group">
                    <label class="field-label" for="onboard-wsl-distro">WSL Distro</label>
                    <input
                      id="onboard-wsl-distro"
                      type="text"
                      class="text-input"
                      bind:value={envDistro}
                      placeholder="Ubuntu-24.04"
                      disabled={busy}
                    />
                  </div>
                </div>
              {:else if envTarget === 'tart'}
                <div class="subcard">
                  <div class="field-group">
                    <label class="field-label" for="onboard-tart-vm">Tart VM Name</label>
                    <input
                      id="onboard-tart-vm"
                      type="text"
                      class="text-input"
                      bind:value={envVmName}
                      placeholder="macos-dev"
                      disabled={busy}
                    />
                  </div>
                </div>
              {:else if envTarget === 'vm' || envTarget === 'remote'}
                <div class="subcard grid-2">
                  <div class="field-group">
                    <label class="field-label" for="onboard-env-host">Host</label>
                    <input
                      id="onboard-env-host"
                      type="text"
                      class="text-input"
                      bind:value={envHost}
                      placeholder="10.0.0.12 or dev.internal"
                      disabled={busy}
                    />
                  </div>
                  <div class="field-group">
                    <label class="field-label" for="onboard-env-user">User</label>
                    <input
                      id="onboard-env-user"
                      type="text"
                      class="text-input"
                      bind:value={envUser}
                      placeholder="dev"
                      disabled={busy}
                    />
                  </div>
                  <div class="field-group">
                    <label class="field-label" for="onboard-env-port">SSH Port</label>
                    <input
                      id="onboard-env-port"
                      type="text"
                      class="text-input"
                      bind:value={envPort}
                      placeholder="22"
                      disabled={busy}
                    />
                  </div>
                  <div class="field-group">
                    <label class="field-label" for="onboard-env-workdir">Remote WorkDir</label>
                    <input
                      id="onboard-env-workdir"
                      type="text"
                      class="text-input"
                      bind:value={envWorkDir}
                      placeholder="/workspace/project"
                      disabled={busy}
                    />
                  </div>
                </div>
              {/if}

              <div class="preview-block">
                <button
                  type="button"
                  class="preview-toggle"
                  aria-expanded={showJsonPreview}
                  onclick={() => (showJsonPreview = !showJsonPreview)}
                >
                  <span>{showJsonPreview ? '▾' : '▸'} Live JSON Preview ({rootConfigFile ? 'apex.config.json' : '.apex/config.json'})</span>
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
          {#if workspace && workspace.repos.length > 1 && activeTab !== 'relocate'}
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
            <div class="muted">Loading project configuration…</div>
          {:else if activeTab === 'config'}
            <form class="section" onsubmit={submitSaveConfig}>
              <div class="section-head-row">
                <span class="section-title">STATIC PROJECT CONFIG</span>
                <div class="pill-row">
                  {#if configSnapshot?.exists}
                    <span class="pill pill-ok">configured</span>
                  {:else}
                    <span class="pill">not created yet</span>
                  {/if}
                  {#if configSnapshot?.offloaded}
                    <span class="pill pill-warn">offloaded</span>
                  {/if}
                </div>
              </div>

              {#if configSnapshot?.error}
                <div class="banner err-banner" role="alert">
                  <span>[config error] {configSnapshot.error}</span>
                </div>
              {/if}

              {#if configSnapshot?.configPath}
                <div class="meta-line mono truncate" title={configSnapshot.configPath}>
                  File: {configSnapshot.configPath}
                </div>
              {/if}

              <div class="grid-2">
                <div class="field-group">
                  <label class="field-label" for="cfg-name">Project Name</label>
                  <input
                    id="cfg-name"
                    type="text"
                    class="text-input"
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
                    bind:value={tagsText}
                    placeholder="go, cli, web"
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
                  bind:value={description}
                  placeholder="Optional project description"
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

              <div class="field-group">
                <span class="field-label">Target Environment</span>
                <div class="seg-group" role="radiogroup" aria-label="Target environment">
                  {#each PROJECT_ENV_OPTIONS as opt (opt.value)}
                    <button
                      type="button"
                      role="radio"
                      aria-checked={envTarget === opt.value}
                      class="seg-btn"
                      class:selected={envTarget === opt.value}
                      onclick={() => (envTarget = opt.value)}
                    >
                      {opt.label}
                    </button>
                  {/each}
                </div>
              </div>

              {#if envTarget === 'wsl'}
                <div class="subcard">
                  <div class="field-group">
                    <label class="field-label" for="cfg-wsl-distro">WSL Distro</label>
                    <input
                      id="cfg-wsl-distro"
                      type="text"
                      class="text-input"
                      bind:value={envDistro}
                      placeholder="Ubuntu-24.04"
                      disabled={busy}
                    />
                  </div>
                </div>
              {:else if envTarget === 'tart'}
                <div class="subcard">
                  <div class="field-group">
                    <label class="field-label" for="cfg-tart-vm">Tart VM Name</label>
                    <input
                      id="cfg-tart-vm"
                      type="text"
                      class="text-input"
                      bind:value={envVmName}
                      placeholder="macos-dev"
                      disabled={busy}
                    />
                  </div>
                </div>
              {:else if envTarget === 'vm' || envTarget === 'remote'}
                <div class="subcard grid-2">
                  <div class="field-group">
                    <label class="field-label" for="cfg-env-host">Host</label>
                    <input id="cfg-env-host" type="text" class="text-input" bind:value={envHost} disabled={busy} />
                  </div>
                  <div class="field-group">
                    <label class="field-label" for="cfg-env-user">User</label>
                    <input id="cfg-env-user" type="text" class="text-input" bind:value={envUser} disabled={busy} />
                  </div>
                  <div class="field-group">
                    <label class="field-label" for="cfg-env-port">SSH Port</label>
                    <input id="cfg-env-port" type="text" class="text-input" bind:value={envPort} placeholder="22" disabled={busy} />
                  </div>
                  <div class="field-group">
                    <label class="field-label" for="cfg-env-workdir">Remote WorkDir</label>
                    <input id="cfg-env-workdir" type="text" class="text-input" bind:value={envWorkDir} disabled={busy} />
                  </div>
                </div>
              {/if}

              <div class="field-group">
                <label class="field-label" for="cfg-skills-dir">Skills Directory (optional)</label>
                <input
                  id="cfg-skills-dir"
                  type="text"
                  class="text-input"
                  bind:value={skillsDir}
                  placeholder=".agents/skills"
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
                  <span>{showJsonPreview ? '▾' : '▸'} Preview JSON</span>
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
          {:else if activeTab === 'offload'}
            <form class="section" onsubmit={submitOffloadState}>
              <div class="section-head-row">
                <span class="section-title">OFFLOAD / MOVE APEX STATE</span>
                {#if configSnapshot}
                  <span class="pill" class:pill-warn={configSnapshot.offloaded} class:pill-ok={!configSnapshot.offloaded}>
                    {configSnapshot.offloaded ? 'OFFLOADED' : 'LOCAL (.apex)'}
                  </span>
                {/if}
              </div>

              {#if configSnapshot}
                <div class="inspect-card">
                  <div class="inspect-grid">
                    <span class="k">Repo Root</span>
                    <span class="v mono truncate" title={configSnapshot.root}>{configSnapshot.root}</span>
                    <span class="k">State Dir</span>
                    <span class="v mono truncate" title={configSnapshot.resolvedStateDir}>
                      {configSnapshot.resolvedStateDir}
                    </span>
                    <span class="k">Workers Dir</span>
                    <span class="v mono truncate" title={configSnapshot.resolvedWorkersDir}>
                      {configSnapshot.resolvedWorkersDir}
                    </span>
                    <span class="k">Skills Dir</span>
                    <span class="v mono truncate" title={configSnapshot.resolvedSkillsDir}>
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
                    class="text-input grow"
                    bind:value={offloadTargetStateDir}
                    placeholder="/Volumes/SSD/apex-state/my-repo"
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
                    class="text-input grow"
                    bind:value={offloadTargetWorkersDir}
                    placeholder="Defaults to <targetStateDir>/workers"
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
                    <span class="v mono truncate">{offloadResult.oldStateDir}</span>
                    <span class="k">Moved To</span>
                    <span class="v mono truncate">{offloadResult.newStateDir}</span>
                    <span class="k">Config</span>
                    <span class="v mono truncate">{offloadResult.configPath}</span>
                    <span class="k">Files Copied</span>
                    <span class="v mono">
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
              <div class="section-title">RELOCATE PROJECT WORKSPACE</div>

              {#if workspace}
                <div class="inspect-card">
                  <div class="inspect-grid">
                    <span class="k">Workspace</span>
                    <span class="v">{workspace.name}</span>
                    <span class="k">Current Root</span>
                    <span class="v mono truncate" title={workspace.roots[0] ?? ''}>
                      {workspace.roots[0] ?? '—'}
                    </span>
                  </div>
                </div>
              {/if}

              <div class="banner warn-banner" role="note">
                <span>
                  [note] Active threads (starting, idle, running, or waiting for permission) in this workspace must be stopped before relocating. Stopped and archived thread directories update automatically.
                </span>
              </div>

              <div class="seg-group" role="radiogroup" aria-label="Relocation mode">
                <button
                  type="button"
                  role="radio"
                  aria-checked={relocateMode === 'move'}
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
                    class="text-input grow"
                    bind:value={relocateTargetDir}
                    placeholder={relocateTargetIsParent ? '/Volumes/Code/Projects' : '/Volumes/Code/Projects/my-repo'}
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
                    <span class="v mono truncate">{relocateResult.oldRoot}</span>
                    <span class="k">New Root</span>
                    <span class="v mono truncate">{relocateResult.newRoot}</span>
                    <span class="k">Threads Updated</span>
                    <span class="v mono">{relocateResult.updatedThreads} stopped/archived</span>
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
        <footer class="modal-foot">
          <div class="foot-left">
            {#if step > 1}
              <button type="button" class="btn" disabled={busy} onclick={handlePrevStep}>
                ← Back
              </button>
            {:else}
              <button type="button" class="btn" disabled={busy} onclick={onClose}>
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
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 120;
    background: var(--backdrop);
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
  }

  .modal {
    width: min(760px, 100%);
    max-height: min(86vh, 780px);
    display: flex;
    flex-direction: column;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    color: var(--fg);
    box-shadow: 0 18px 48px rgba(0, 0, 0, 0.55);
    overflow: hidden;
  }

  .modal-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 10px 14px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .head-left {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
    min-width: 0;
  }

  .modal-title {
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 0.08em;
    color: var(--accent);
    white-space: nowrap;
  }

  .stepper,
  .tab-nav {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .step-pill,
  .tab-btn {
    padding: 3px 9px;
    font-size: 11px;
    background: transparent;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    cursor: pointer;
  }

  .step-pill:hover,
  .tab-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .step-pill.done {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 45%, transparent);
  }

  .step-pill.selected,
  .tab-btn.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }

  .close-btn {
    padding: 3px 8px;
    font-size: 11px;
    background: transparent;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .close-btn:hover:not(:disabled) {
    color: var(--fg);
    border-color: var(--border-strong);
    background: var(--bg-hover);
  }

  .modal-body {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .modal-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 10px 16px;
    border-top: 1px solid var(--border);
    background: var(--bg);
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
    padding-top: 4px;
  }

  .section {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .section-head-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .section-title {
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 0.08em;
    color: var(--fg-muted);
  }

  .hint {
    margin: 0;
    font-size: 12px;
    color: var(--fg-muted);
    line-height: 1.45;
  }

  .meta-line {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .repo-picker-row {
    display: flex;
    align-items: center;
    gap: 10px;
  }

  .seg-group {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .seg-btn {
    padding: 5px 10px;
    font-size: 12px;
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg-muted);
    cursor: pointer;
  }

  .seg-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .seg-btn.selected {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }

  .choice-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: 6px;
  }

  .choice-card {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 3px;
    padding: 8px 10px;
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg);
    text-align: left;
    cursor: pointer;
  }

  .choice-card:hover {
    background: var(--bg-hover);
    border-color: var(--border-strong);
  }

  .choice-card.selected {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }

  .choice-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
  }

  .choice-card.selected .choice-title {
    color: var(--accent);
  }

  .choice-sub {
    font-size: 10.5px;
    color: var(--fg-dim);
    line-height: 1.3;
  }

  .subcard {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 10px 12px;
    background: var(--bg);
    border: 1px solid var(--border);
  }

  .grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px;
  }

  .grid-3 {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 10px;
  }

  .field-group {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
  }

  .field-label {
    font-size: 11px;
    color: var(--fg-muted);
    letter-spacing: 0.03em;
  }

  .input-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .text-input {
    width: 100%;
    min-width: 0;
    padding: 5px 8px;
    font-family: var(--font-mono);
    font-size: 12px;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
  }

  .text-input:focus {
    outline: none;
    border-color: var(--accent);
  }

  .grow {
    flex: 1 1 auto;
  }

  .btn {
    padding: 5px 11px;
    font-size: 12px;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border-strong);
    white-space: nowrap;
    cursor: pointer;
  }

  .btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--accent);
    color: var(--accent);
  }

  .btn:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .btn-accent {
    color: var(--accent);
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    font-weight: 600;
  }

  .btn-accent:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 22%, transparent);
  }

  .quick-fill-row {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    margin-top: 2px;
  }

  .mini-btn {
    padding: 2px 7px;
    font-size: 11px;
    background: var(--bg);
    color: var(--fg-muted);
    border: 1px solid var(--border);
    cursor: pointer;
  }

  .mini-btn:hover:not(:disabled) {
    color: var(--accent);
    border-color: var(--accent);
  }

  .check-row {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    font-size: 12px;
    color: var(--fg);
    cursor: pointer;
  }

  .check-row input[type='checkbox'] {
    accent-color: var(--accent);
    margin: 0;
  }

  .inspect-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 12px;
    background: var(--bg);
    border: 1px solid var(--border-strong);
  }

  .inspect-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
  }

  .inspect-name {
    font-weight: 600;
    color: var(--fg);
    font-size: 12.5px;
  }

  .pill-row {
    display: flex;
    align-items: center;
    gap: 5px;
    flex-wrap: wrap;
  }

  .pill {
    font-size: 10px;
    padding: 1px 6px;
    border: 1px solid var(--border);
    color: var(--fg-muted);
  }

  .pill-ok {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 50%, transparent);
  }

  .pill-accent {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 50%, transparent);
  }

  .pill-warn {
    color: var(--warn);
    border-color: color-mix(in srgb, var(--warn) 55%, transparent);
  }

  .inspect-grid {
    display: grid;
    grid-template-columns: 92px minmax(0, 1fr);
    gap: 4px 10px;
    font-size: 11.5px;
  }

  .inspect-grid .k {
    color: var(--fg-dim);
  }

  .inspect-grid .v {
    color: var(--fg);
  }

  .preview-block {
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .preview-toggle {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 6px 10px;
    border: none;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11.5px;
    text-align: left;
    cursor: pointer;
  }

  .preview-toggle:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .json-pre {
    margin: 0;
    padding: 10px 12px;
    border-top: 1px solid var(--border);
    background: var(--bg-code);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11.5px;
    max-height: 200px;
    overflow: auto;
    line-height: 1.45;
  }

  .banner {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 8px;
    padding: 7px 10px;
    font-size: 12px;
    line-height: 1.4;
    word-break: break-word;
  }

  .err-banner {
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 9%, transparent);
  }

  .warn-banner {
    border: 1px solid var(--warn);
    color: var(--warn);
    background: color-mix(in srgb, var(--warn) 9%, transparent);
  }

  .ok-banner {
    border: 1px solid var(--ok);
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 9%, transparent);
  }

  .dismiss-btn {
    border: none;
    background: transparent;
    color: inherit;
    padding: 0 4px;
    cursor: pointer;
  }

  .mono {
    font-family: var(--font-mono);
  }

  .muted {
    color: var(--fg-dim);
    font-size: 12px;
  }

  .muted-inline {
    color: var(--fg-dim);
    font-size: 10.5px;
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
  }
</style>
