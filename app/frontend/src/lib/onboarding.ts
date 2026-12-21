import type {
  HelperMode,
  HostKeyPolicy,
  ProjectConfig,
  ProjectDefaultsConfig,
  ProjectDirectoriesConfig,
  ProjectEnvTarget,
  ProjectEnvironmentConfig,
  ProjectMeta,
  ProjectSandboxConfig,
  ProjectSourceMode,
  ProjectStateMode,
  ProjectWorkflowMode,
  SandboxMode,
  SandboxNetworkPolicy,
} from './types';
import {
  checkHelperPathWarning,
  checkSandboxDenyPathWarning,
  checkSandboxReadOnlyPathWarning,
  checkSandboxWritablePathWarning,
  isActiveSandboxMode,
  isNonLocalTarget,
  isValidHostFingerprint,
  isValidRemoteDaemonAddr,
} from './env';

export type ProjectModalMode = 'onboard' | 'manage';
export type ProjectModalTab = 'config' | 'environment' | 'offload' | 'relocate';
export type ProjectOnboardingStep = 1 | 2 | 3;

export const PROJECT_WORKFLOW_OPTIONS: ReadonlyArray<{
  value: ProjectWorkflowMode;
  label: string;
  detail: string;
}> = [
  { value: '', label: 'Unspecified', detail: 'Let /apex-init decide' },
  {
    value: 'mono-harness',
    label: 'Mono-Harness',
    detail: 'Single harness orchestrator + native subagents',
  },
  {
    value: 'multi-harness',
    label: 'Multi-Harness',
    detail: 'Orchestrator spawning cross-harness workers',
  },
  {
    value: 'multi-agent',
    label: 'Multi-Agent',
    detail: 'Named peer Collaboration Agents with ledgers',
  },
];

export const PROJECT_ENV_OPTIONS: ReadonlyArray<{
  value: ProjectEnvTarget;
  label: string;
  detail: string;
}> = [
  { value: 'local', label: 'Local', detail: 'Run directly on this machine' },
  { value: 'wsl', label: 'WSL', detail: 'Windows Subsystem for Linux distro' },
  { value: 'tart', label: 'Tart VM', detail: 'macOS Apple Silicon Tart VM' },
  { value: 'vm', label: 'VM (SSH)', detail: 'Virtual machine over SSH' },
  { value: 'remote', label: 'Remote', detail: 'Remote SSH host / workspace' },
];

export function slugifyProjectName(raw: string): string {
  const cleaned = raw
    .trim()
    .toLowerCase()
    .replace(/\.git$/i, '')
    .replace(/[^a-z0-9._-]+/g, '-')
    .replace(/^[-._]+|[-._]+$/g, '');
  return cleaned || 'project';
}

export function deriveProjectNameFromPathOrUrl(input: string): string {
  const trimmed = input.trim().replace(/[\\/]+$/, '');
  if (!trimmed) return '';
  // Handle scp-style git@host:org/repo.git
  const normalized = trimmed.replace(/\\/g, '/');
  const lastSlash = normalized.lastIndexOf('/');
  const lastColon = normalized.lastIndexOf(':');
  const cut = Math.max(lastSlash, lastColon);
  const base = cut >= 0 ? normalized.slice(cut + 1) : normalized;
  return base.replace(/\.git$/i, '').trim();
}

export function joinDirPath(base: string, ...parts: string[]): string {
  const cleanBase = base.trim();
  if (!cleanBase) return '';
  const useBackslash = cleanBase.includes('\\') && !cleanBase.includes('/');
  const sep = useBackslash ? '\\' : '/';
  const trimmedBase = cleanBase.replace(/[\\/]+$/, '');
  const cleanParts = parts
    .map((p) => p.trim().replace(/^[\\/]+|[\\/]+$/g, ''))
    .filter(Boolean);
  if (cleanParts.length === 0) return trimmedBase || sep;
  return [trimmedBase || '', ...cleanParts].join(sep);
}

export function suggestOffloadPath(offloadRoot: string, projectNameOrPath: string): string {
  const root = offloadRoot.trim();
  if (!root) return '';
  const rawName = deriveProjectNameFromPathOrUrl(projectNameOrPath) || projectNameOrPath;
  const slug = slugifyProjectName(rawName);
  return joinDirPath(root, slug);
}

export function formatEnvBadge(target?: string): string {
  const t = (target ?? '').trim().toLowerCase();
  if (!t || t === 'local') return '';
  switch (t) {
    case 'wsl':
      return 'wsl';
    case 'tart':
      return 'tart';
    case 'vm':
      return 'vm';
    case 'remote':
      return 'remote';
    default:
      return t;
  }
}

export function formatEnvSummary(env?: ProjectEnvironmentConfig): string {
  const target = (env?.target ?? '').trim().toLowerCase();
  if (!target || target === 'local') return 'local';
  if (target === 'wsl') {
    return env?.distro?.trim() ? `wsl (${env.distro.trim()})` : 'wsl';
  }
  if (target === 'tart') {
    return env?.vmName?.trim() ? `tart (${env.vmName.trim()})` : 'tart';
  }
  if (target === 'vm' || target === 'remote') {
    const user = env?.user?.trim();
    const host = env?.host?.trim();
    const port = env?.port && env.port > 0 ? `:${env.port}` : '';
    const endpoint = host ? `${user ? `${user}@` : ''}${host}${port}` : '';
    const workDir = env?.workDir?.trim();
    const detail = [endpoint, workDir].filter(Boolean).join(' ');
    return detail ? `${target} (${detail})` : target;
  }
  return target;
}

export function parseTagsInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const tag = part.trim();
    if (!tag || seen.has(tag)) continue;
    seen.add(tag);
    out.push(tag);
  }
  return out;
}

export interface PreviewConfigInput {
  name?: string;
  description?: string;
  workflow?: ProjectWorkflowMode;
  tags?: string[];
  projectDir?: string;
  stateMode?: ProjectStateMode;
  stateDir?: string;
  workersDir?: string;
  skillsDir?: string;
  harness?: string;
  model?: string;
  effort?: string;
  tiers?: Record<string, string>;
  environment?: ProjectEnvironmentConfig;
}

export function buildPreviewConfig(input: PreviewConfigInput): ProjectConfig {
  const cfg: ProjectConfig = { version: 1 };

  const project: ProjectMeta = {};
  if (input.name?.trim()) project.name = input.name.trim();
  if (input.description?.trim()) project.description = input.description.trim();
  if (input.workflow) project.workflow = input.workflow;
  const tags = (input.tags ?? []).map((t) => t.trim()).filter(Boolean);
  if (tags.length > 0) project.tags = tags;
  if (Object.keys(project).length > 0) cfg.project = project;

  const directories: ProjectDirectoriesConfig = {};
  if (input.projectDir?.trim()) directories.projectDir = input.projectDir.trim();
  if (input.stateMode === 'offloaded' || input.stateMode === undefined) {
    if (input.stateDir?.trim()) directories.stateDir = input.stateDir.trim();
    if (input.workersDir?.trim()) directories.workersDir = input.workersDir.trim();
  }
  if (input.skillsDir?.trim()) directories.skillsDir = input.skillsDir.trim();
  if (Object.keys(directories).length > 0) cfg.directories = directories;

  const defaults: ProjectDefaultsConfig = {};
  if (input.harness?.trim()) defaults.harness = input.harness.trim();
  if (input.model?.trim()) defaults.model = input.model.trim();
  if (input.effort?.trim()) defaults.effort = input.effort.trim();
  if (input.tiers) {
    const cleanTiers: Record<string, string> = {};
    for (const [k, v] of Object.entries(input.tiers)) {
      if (k.trim() && v.trim()) cleanTiers[k.trim()] = v.trim();
    }
    if (Object.keys(cleanTiers).length > 0) defaults.tiers = cleanTiers;
  }
  if (Object.keys(defaults).length > 0) cfg.defaults = defaults;

  if (input.environment) {
    const env = normalizeEnvForPayload(input.environment);
    if (env) cfg.environment = env;
  }

  return cfg;
}

export function mergeProjectConfigForManage(
  existing: ProjectConfig | undefined,
  input: PreviewConfigInput,
): ProjectConfig {
  const existingEnv = existing?.environment;
  const targetIsLocal = (input.environment?.target ?? '').trim().toLowerCase() === 'local';
  const hasExistingEnvExtras = Boolean(
    existingEnv &&
      (existingEnv.mounts?.length ||
        existingEnv.envAllowlist?.length ||
        existingEnv.credentialId ||
        existingEnv.hostKeyPolicy ||
        existingEnv.knownHostsPath ||
        existingEnv.hostFingerprint ||
        existingEnv.forwardMcp !== undefined ||
        existingEnv.autoStart !== undefined ||
        existingEnv.headless !== undefined ||
        existingEnv.sandbox ||
        existingEnv.helperMode ||
        existingEnv.helperPath ||
        existingEnv.remoteDaemonAddr ||
        existingEnv.remoteTlsCaCert ||
        (existingEnv.metadata && Object.keys(existingEnv.metadata).length > 0)),
  );
  const mergedEnv: ProjectEnvironmentConfig | undefined = targetIsLocal
    ? {
        target: 'local',
        ...(input.environment?.sandbox !== undefined
          ? { sandbox: input.environment.sandbox }
          : existingEnv?.sandbox
            ? { sandbox: { ...existingEnv.sandbox } }
            : {}),
        ...(input.environment?.metadata !== undefined
          ? { metadata: input.environment.metadata }
          : existingEnv?.metadata && Object.keys(existingEnv.metadata).length > 0
            ? { metadata: { ...existingEnv.metadata } }
            : {}),
      }
    : input.environment || hasExistingEnvExtras
      ? {
          ...(input.environment ?? {}),
          ...(input.environment?.mounts === undefined && existingEnv?.mounts?.length
            ? { mounts: [...existingEnv.mounts] }
            : {}),
          ...(input.environment?.credentialId === undefined && existingEnv?.credentialId
            ? { credentialId: existingEnv.credentialId }
            : {}),
          ...(input.environment?.hostKeyPolicy === undefined && existingEnv?.hostKeyPolicy
            ? { hostKeyPolicy: existingEnv.hostKeyPolicy }
            : {}),
          ...(input.environment?.knownHostsPath === undefined && existingEnv?.knownHostsPath
            ? { knownHostsPath: existingEnv.knownHostsPath }
            : {}),
          ...(input.environment?.hostFingerprint === undefined && existingEnv?.hostFingerprint
            ? { hostFingerprint: existingEnv.hostFingerprint }
            : {}),
          ...(input.environment?.forwardMcp === undefined && existingEnv?.forwardMcp !== undefined
            ? { forwardMcp: existingEnv.forwardMcp }
            : {}),
          ...(input.environment?.autoStart === undefined && existingEnv?.autoStart !== undefined
            ? { autoStart: existingEnv.autoStart }
            : {}),
          ...(input.environment?.headless === undefined && existingEnv?.headless !== undefined
            ? { headless: existingEnv.headless }
            : {}),
          ...(input.environment?.envAllowlist === undefined && existingEnv?.envAllowlist?.length
            ? { envAllowlist: [...existingEnv.envAllowlist] }
            : {}),
          ...(input.environment?.sandbox === undefined && existingEnv?.sandbox
            ? { sandbox: { ...existingEnv.sandbox } }
            : {}),
          ...(input.environment?.helperMode === undefined && existingEnv?.helperMode
            ? { helperMode: existingEnv.helperMode }
            : {}),
          ...(input.environment?.helperPath === undefined && existingEnv?.helperPath
            ? { helperPath: existingEnv.helperPath }
            : {}),
          ...(input.environment?.remoteDaemonAddr === undefined && existingEnv?.remoteDaemonAddr
            ? { remoteDaemonAddr: existingEnv.remoteDaemonAddr }
            : {}),
          ...(input.environment?.remoteTlsCaCert === undefined && existingEnv?.remoteTlsCaCert
            ? { remoteTlsCaCert: existingEnv.remoteTlsCaCert }
            : {}),
          ...(input.environment?.metadata === undefined &&
          existingEnv?.metadata &&
          Object.keys(existingEnv.metadata).length > 0
            ? { metadata: { ...existingEnv.metadata } }
            : {}),
        }
      : undefined;

  return buildPreviewConfig({
    ...input,
    projectDir: input.projectDir !== undefined ? input.projectDir : existing?.directories?.projectDir,
    tiers: input.tiers !== undefined ? input.tiers : existing?.defaults?.tiers,
    environment: mergedEnv,
  });
}

function normalizePathForCompare(p: string): string {
  const trimmed = p.trim();
  if (trimmed.length <= 1) return trimmed;
  return trimmed.replace(/[\\/]+$/, '');
}

export function computeInitialOffloadTarget(
  defaultOffloadRoot: string | undefined,
  projectName: string,
  currentResolvedStateDir: string,
): string {
  const suggested = suggestOffloadPath(defaultOffloadRoot ?? '', projectName);
  if (!suggested) return '';
  if (normalizePathForCompare(suggested) === normalizePathForCompare(currentResolvedStateDir)) {
    return '';
  }
  return suggested;
}

export function computeRestoreLocalOffloadTargets(
  repoRoot: string,
  configuredWorkersDir?: string,
  resolvedWorkersDir?: string,
): { targetStateDir: string; targetWorkersDir: string } {
  const targetStateDir = joinDirPath(repoRoot, '.apex');
  const localWorkers = joinDirPath(repoRoot, '.apex', 'workers');
  const curConfigured = (configuredWorkersDir ?? '').trim();
  const curEffective = (resolvedWorkersDir ?? '').trim() || curConfigured;
  const needsWorkersRestore =
    curConfigured.length > 0 &&
    normalizePathForCompare(curEffective) !== normalizePathForCompare(localWorkers);
  return {
    targetStateDir,
    targetWorkersDir: needsWorkersRestore ? localWorkers : '',
  };
}

function isValidHostKeyPolicyValue(value: unknown): value is HostKeyPolicy {
  return value === '' || value === 'accept-new' || value === 'strict' || value === 'pinned';
}

function isValidSandboxModeValue(value: unknown): value is SandboxMode {
  return value === '' || value === 'off' || value === 'workspace' || value === 'strict';
}

function isValidSandboxNetworkValue(value: unknown): value is SandboxNetworkPolicy {
  return value === '' || value === 'allow' || value === 'loopback' || value === 'deny';
}

function isValidHelperModeValue(value: unknown): value is HelperMode {
  return value === '' || value === 'auto' || value === 'required' || value === 'off';
}

function cleanUniqueStrings(items?: string[]): string[] {
  if (!Array.isArray(items)) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of items) {
    if (typeof item !== 'string') continue;
    const cleaned = item.trim();
    if (!cleaned || seen.has(cleaned)) continue;
    seen.add(cleaned);
    out.push(cleaned);
  }
  return out;
}

function normalizeSandboxForPayload(raw?: ProjectSandboxConfig): ProjectSandboxConfig | undefined {
  if (!raw) return undefined;
  const rawMode = (raw.mode ?? '').trim().toLowerCase();
  if (!isValidSandboxModeValue(rawMode) || rawMode === '' || rawMode === 'off') {
    return undefined;
  }
  const sbx: ProjectSandboxConfig = { mode: rawMode };
  const rawNet = (raw.network ?? '').trim().toLowerCase();
  if (isValidSandboxNetworkValue(rawNet) && rawNet !== '') {
    sbx.network = rawNet;
  }
  const ro = cleanUniqueStrings(raw.readOnlyPaths);
  if (ro.length > 0) sbx.readOnlyPaths = ro;
  const rw = cleanUniqueStrings(raw.writablePaths);
  if (rw.length > 0) sbx.writablePaths = rw;
  const deny = cleanUniqueStrings(raw.denyPaths);
  if (deny.length > 0) sbx.denyPaths = deny;
  if (typeof raw.scrubEnv === 'boolean') {
    sbx.scrubEnv = raw.scrubEnv;
  }
  if (raw.allowFallback === true) {
    sbx.allowFallback = true;
  }
  return sbx;
}

export function normalizeEnvForPayload(
  raw?: ProjectEnvironmentConfig,
): ProjectEnvironmentConfig | undefined {
  if (!raw) return undefined;
  const target = (raw.target ?? '').trim() as ProjectEnvTarget;
  const env: ProjectEnvironmentConfig = {};
  if (target) env.target = target;
  const isRemoteSsh = target === 'tart' || target === 'vm' || target === 'remote';
  const isNonLocal = target !== '' && target !== 'local';

  if (target === 'wsl' && raw.distro?.trim()) {
    env.distro = raw.distro.trim();
  }
  if (target === 'tart' && raw.vmName?.trim()) {
    env.vmName = raw.vmName.trim();
  }
  if (target === 'vm' || target === 'remote') {
    if (raw.host?.trim()) env.host = raw.host.trim();
  }
  if (isNonLocal) {
    if (raw.user?.trim()) env.user = raw.user.trim();
    if (raw.workDir?.trim()) env.workDir = raw.workDir.trim();
  }
  if (isRemoteSsh) {
    if (typeof raw.port === 'number' && Number.isFinite(raw.port) && raw.port > 0) {
      env.port = Math.floor(raw.port);
    }
    if (raw.credentialId?.trim()) env.credentialId = raw.credentialId.trim();
    if (isValidHostKeyPolicyValue(raw.hostKeyPolicy) && raw.hostKeyPolicy) {
      env.hostKeyPolicy = raw.hostKeyPolicy;
    }
    if (raw.knownHostsPath?.trim()) env.knownHostsPath = raw.knownHostsPath.trim();
    if (raw.hostFingerprint?.trim()) env.hostFingerprint = raw.hostFingerprint.trim();
  }
  if (target === 'tart' && typeof raw.headless === 'boolean') {
    env.headless = raw.headless;
  }
  if (isNonLocal) {
    if (typeof raw.forwardMcp === 'boolean') {
      env.forwardMcp = raw.forwardMcp;
    }
    if (raw.autoStart === true) {
      env.autoStart = true;
    }
    const allow = cleanUniqueStrings(raw.envAllowlist);
    if (allow.length > 0) env.envAllowlist = allow;
    if (Array.isArray(raw.mounts)) {
      const mounts = raw.mounts.map((m) => m.trim()).filter(Boolean);
      if (mounts.length > 0) env.mounts = mounts;
    }
    const rawHelperMode = (raw.helperMode ?? '').trim().toLowerCase();
    if (isValidHelperModeValue(rawHelperMode) && rawHelperMode) {
      env.helperMode = rawHelperMode;
    }
    if (raw.helperPath?.trim()) {
      env.helperPath = raw.helperPath.trim();
    }
  }
  if (target === 'remote') {
    if (raw.remoteDaemonAddr?.trim()) {
      env.remoteDaemonAddr = raw.remoteDaemonAddr.trim();
    }
    if (raw.remoteTlsCaCert?.trim()) {
      env.remoteTlsCaCert = raw.remoteTlsCaCert.trim();
    }
  }
  const sandbox = normalizeSandboxForPayload(raw.sandbox);
  if (sandbox) {
    env.sandbox = sandbox;
  }
  if (raw.metadata && Object.keys(raw.metadata).length > 0) {
    env.metadata = { ...raw.metadata };
  }
  return Object.keys(env).length > 0 ? env : undefined;
}

export function formatConfigPreviewJson(cfg: ProjectConfig): string {
  return JSON.stringify(cfg, null, 2);
}

export interface EnvironmentValidationInput {
  envTarget: ProjectEnvTarget;
  envPort?: string | number;
  envHostKeyPolicy?: HostKeyPolicy;
  envHostFingerprint?: string;
  envSandboxMode?: SandboxMode;
  envSandboxWritablePaths?: string[];
  envSandboxReadOnlyPaths?: string[];
  envSandboxDenyPaths?: string[];
  envHelperMode?: HelperMode;
  envHelperPath?: string;
  envRemoteDaemonAddr?: string;
}

export function validateEnvironmentConfigInput(form: EnvironmentValidationInput): string | null {
  if (form.envTarget === 'tart' || form.envTarget === 'vm' || form.envTarget === 'remote') {
    const rawPort = form.envPort;
    if (rawPort !== undefined && String(rawPort).trim() !== '') {
      const parsed = Number(rawPort);
      if (!Number.isInteger(parsed) || parsed < 1 || parsed > 65535) {
        return 'Environment port must be an integer between 1 and 65535.';
      }
    }
    if (form.envHostKeyPolicy === 'pinned') {
      const fp = (form.envHostFingerprint ?? '').trim();
      if (!fp || !isValidHostFingerprint(fp)) {
        return 'Pinned host key policy requires a valid SHA256:<base64> fingerprint.';
      }
    } else if (form.envHostFingerprint && form.envHostFingerprint.trim() !== '') {
      if (!isValidHostFingerprint(form.envHostFingerprint)) {
        return 'Host key fingerprint must match SHA256:<base64>.';
      }
    }
  }

  if (isNonLocalTarget(form.envTarget) && form.envHelperPath && form.envHelperPath.trim() !== '') {
    const helperErr = checkHelperPathWarning(form.envHelperPath);
    if (helperErr) return helperErr;
  }

  if (form.envTarget === 'remote') {
    const daemonAddr = (form.envRemoteDaemonAddr ?? '').trim();
    if (daemonAddr !== '' && !isValidRemoteDaemonAddr(daemonAddr)) {
      return 'Remote daemon address must be in host:port format (e.g. dev.internal:8443 or [::1]:8443).';
    }
  }

  if (isActiveSandboxMode(form.envSandboxMode)) {
    if (isNonLocalTarget(form.envTarget) && form.envHelperMode === 'off') {
      return 'Non-local OS sandboxing requires the remote helper (set Helper Mode to Auto or Required, or set Sandbox Mode to Off).';
    }
    for (const p of form.envSandboxWritablePaths ?? []) {
      const warn = checkSandboxWritablePathWarning(p);
      if (warn) return warn;
    }
    for (const p of form.envSandboxReadOnlyPaths ?? []) {
      const warn = checkSandboxReadOnlyPathWarning(p);
      if (warn) return warn;
    }
    for (const p of form.envSandboxDenyPaths ?? []) {
      const warn = checkSandboxDenyPathWarning(p);
      if (warn) return warn;
    }
  }

  return null;
}

export interface OnboardingStepValidationInput extends EnvironmentValidationInput {
  source: ProjectSourceMode;
  path: string;
  parentDir: string;
  cloneUrl: string;
  name: string;
  stateMode: ProjectStateMode;
  offloadStateDir: string;
}

export function validateOnboardingStep(
  step: ProjectOnboardingStep,
  form: OnboardingStepValidationInput,
): string | null {
  if (step === 1) {
    if (form.source === 'existing') {
      if (!form.path.trim()) return 'Select or enter an existing project folder.';
      return null;
    }
    if (form.source === 'clone') {
      const url = form.cloneUrl.trim();
      if (!url) return 'Enter a Git repository URL to clone.';
      if (url.startsWith('-')) return 'Repository URL cannot start with "-".';
      return null;
    }
    if (form.source === 'new') {
      if (!form.parentDir.trim()) return 'Select a parent directory for the new project.';
      const name = form.name.trim();
      if (!name) return 'Enter a folder name for the new project.';
      if (name === '.' || name === '..' || name.includes('/') || name.includes('\\')) {
        return 'Folder name must be a single directory name without path separators.';
      }
      return null;
    }
  }

  if (step === 2) {
    if (form.stateMode === 'offloaded' && !form.offloadStateDir.trim()) {
      return 'Enter or browse for an offloaded Apex state directory.';
    }
    return null;
  }

  if (step === 3) {
    return validateEnvironmentConfigInput(form);
  }

  return null;
}
