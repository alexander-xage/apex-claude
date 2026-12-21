import type {
  EnvironmentState,
  HelperMode,
  HostKeyPolicy,
  SandboxMode,
  SandboxNetworkPolicy,
} from './types';

export interface MountRow {
  hostPath: string;
  guestPath: string;
  readOnly: boolean;
  tag?: string;
}

export type EnvStateTone = 'ok' | 'warn' | 'err' | 'muted';

export const HOST_KEY_POLICY_OPTIONS: ReadonlyArray<{
  value: HostKeyPolicy;
  label: string;
  detail: string;
}> = [
  {
    value: 'accept-new',
    label: 'accept-new (default)',
    detail: 'Trust on first connect, reject key changes',
  },
  {
    value: 'strict',
    label: 'strict',
    detail: 'Require pre-existing entry in known_hosts',
  },
  {
    value: 'pinned',
    label: 'pinned',
    detail: 'Verify exact SHA256 host key fingerprint before connecting',
  },
];

export const SANDBOX_MODE_OPTIONS: ReadonlyArray<{
  value: SandboxMode;
  label: string;
  detail: string;
}> = [
  {
    value: 'off',
    label: 'Off',
    detail: 'No OS sandbox wrapper — agents run with standard host/guest permissions.',
  },
  {
    value: 'workspace',
    label: 'Workspace',
    detail: 'Restrict writes to workspace & temp directories and deny sensitive host credential paths.',
  },
  {
    value: 'strict',
    label: 'Strict',
    detail: 'Workspace-only writes, network denied by default, and ambient secrets scrubbed.',
  },
];

export const SANDBOX_NETWORK_OPTIONS: ReadonlyArray<{
  value: SandboxNetworkPolicy;
  label: string;
  detail: string;
}> = [
  {
    value: '',
    label: 'Default',
    detail: 'Use mode default (allow in workspace mode, deny in strict mode)',
  },
  {
    value: 'allow',
    label: 'Allow',
    detail: 'Allow outbound network connections',
  },
  {
    value: 'loopback',
    label: 'Loopback only',
    detail: 'Allow localhost / 127.0.0.1 / ::1 only',
  },
  {
    value: 'deny',
    label: 'Deny',
    detail: 'Block all network sockets',
  },
];

export const HELPER_MODE_OPTIONS: ReadonlyArray<{
  value: HelperMode;
  label: string;
  detail: string;
}> = [
  {
    value: 'auto',
    label: 'Auto',
    detail: 'Use bundled apex-remote when available; fall back to plain SSH / WSL exec',
  },
  {
    value: 'required',
    label: 'Required',
    detail: 'Require verified apex-remote helper (fail closed if unavailable)',
  },
  {
    value: 'off',
    label: 'Off',
    detail: 'Disable apex-remote helper and use direct SSH / WSL commands only',
  },
];

const BLOCKED_ENV_ALLOWLIST_VARS: ReadonlySet<string> = new Set([
  'ANTHROPIC_API_KEY',
  'ANTHROPIC_AUTH_TOKEN',
  'OPENAI_API_KEY',
  'CODEX_API_KEY',
  'GEMINI_API_KEY',
  'GOOGLE_API_KEY',
  'GOOGLE_GENAI_API_KEY',
  'CLAUDE_API_KEY',
  'ANTIGRAVITY_API_KEY',
  'XAI_API_KEY',
  'OPENROUTER_API_KEY',
  'AWS_ACCESS_KEY_ID',
  'AWS_SECRET_ACCESS_KEY',
  'AWS_SESSION_TOKEN',
  'GITHUB_TOKEN',
  'GH_TOKEN',
  'NPM_TOKEN',
  'SSH_AUTH_SOCK',
  'SSH_AGENT_PID',
  'SSH_ASKPASS',
  'SSH_ASKPASS_REQUIRE',
  'GIT_ASKPASS',
  'GIT_SSH_COMMAND',
  'BASH_ENV',
  'ENV',
  'PROMPT_COMMAND',
  'LD_PRELOAD',
  'LD_LIBRARY_PATH',
  'DYLD_INSERT_LIBRARIES',
  'DYLD_LIBRARY_PATH',
  'DYLD_FRAMEWORK_PATH',
  'WSLENV',
]);

const SENSITIVE_HOME_SUBPATHS: ReadonlyArray<string> = [
  '.ssh',
  '.aws',
  '.gnupg',
  '.kube',
  '.config/gcloud',
  '.config/gh',
  '.azure',
  '.docker',
  '.npmrc',
  '.netrc',
  '.git-credentials',
  'library/keychains',
  'library/application support/apexcode',
  'library/application support/apexcode canary',
  '.config/apexcode',
  '.config/apexcode canary',
  'appdata/roaming/apexcode',
  'appdata/roaming/apexcode canary',
  '.claude/.credentials.json',
  '.codex/auth.json',
  '.gemini/oauth_creds.json',
  '.gemini/google_accounts.json',
  '.gemini/antigravity-cli',
];

const SENSITIVE_WRITE_HOME_SUBPATHS: ReadonlyArray<string> = [
  '.zshrc',
  '.zshenv',
  '.zprofile',
  '.zlogin',
  '.bashrc',
  '.bash_profile',
  '.bash_login',
  '.profile',
  '.gitconfig',
  'library/launchagents',
  '.config/systemd',
  '.local/share/systemd',
  '.config/autostart',
];

const SENSITIVE_ABSOLUTE_PATHS: ReadonlyArray<string> = [
  '/etc',
  '/private/etc',
  '/root',
  '/var/run/docker.sock',
  '/private/var/run/docker.sock',
];

const SENSITIVE_WRITE_ABSOLUTE_PATHS: ReadonlyArray<string> = [
  '/library/launchagents',
  '/library/launchdaemons',
];

export function isNonLocalTarget(target?: string): boolean {
  const t = (target ?? '').trim().toLowerCase();
  return t !== '' && t !== 'local';
}

export function formatMountSpec(row: MountRow): string {
  const host = row.hostPath.trim();
  const guest = row.guestPath.trim();
  if (!host || !guest) return '';
  const mode = row.readOnly ? 'ro' : 'rw';
  return `${host}:${guest}:${mode}`;
}

export function parseMountInput(raw: string): MountRow | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;

  let readOnly = true;
  let rest = trimmed;
  if (/:ro$/i.test(rest)) {
    readOnly = true;
    rest = rest.slice(0, -3);
  } else if (/:rw$/i.test(rest)) {
    readOnly = false;
    rest = rest.slice(0, -3);
  }

  // Skip leading Windows drive letter like `C:\` or `C:/` when locating `:/` guest boundary.
  const searchFrom = /^[A-Za-z]:[\\/]/.test(rest) ? 2 : 0;
  const sepIdx = rest.indexOf(':/', searchFrom);
  if (sepIdx <= 0) {
    return null;
  }

  const hostPath = rest.slice(0, sepIdx).trim();
  const guestPath = rest.slice(sepIdx + 1).trim();
  if (!hostPath || !guestPath.startsWith('/')) {
    return null;
  }
  return { hostPath, guestPath, readOnly };
}

function normalizePosixSlashes(p: string): string {
  const collapsed = p.replace(/\\/g, '/').replace(/\/+/g, '/');
  if (collapsed.length > 1) {
    return collapsed.replace(/\/+$/, '');
  }
  return collapsed;
}

function pathsOverlap(candidate: string, sensitive: string): boolean {
  return (
    candidate === sensitive ||
    candidate.startsWith(`${sensitive}/`) ||
    sensitive.startsWith(`${candidate}/`)
  );
}

function checkSensitiveHostPath(
  hostPath: string,
  actionVerb: string,
  subjectLabel: string,
  options: { includePersistenceAndDotfiles?: boolean; rejectLeadingDash?: boolean } = {},
): string | null {
  const raw = hostPath.trim();
  if (!raw) return null;

  // Reject control chars or NUL
  if (/[\x00-\x1f\x7f]/.test(raw)) {
    return `${subjectLabel} contains invalid control characters.`;
  }

  if (options.rejectLeadingDash && raw.startsWith('-')) {
    return `${subjectLabel} cannot start with "-".`;
  }

  // Reject colon (except Windows drive letter prefix like C:\) and comma delimiter smuggling
  const withoutDrive = /^[A-Za-z]:[\\/]/.test(raw) ? raw.slice(2) : raw;
  if (withoutDrive.includes(':') || raw.includes(',')) {
    return `${subjectLabel} cannot contain ":" or "," delimiters.`;
  }

  const norm = normalizePosixSlashes(raw);

  // Filesystem root `/` or Windows drive root `C:` / `C:/`
  if (norm === '/' || /^[A-Za-z]:\/?$/.test(norm)) {
    return `${actionVerb} the filesystem root is blocked for host isolation.`;
  }

  // Bare $HOME / ~
  if (
    norm === '~' ||
    norm === '$HOME' ||
    norm === '${HOME}' ||
    /^\/(?:Users|home)\/[^/]+$/i.test(norm) ||
    /^[A-Za-z]:\/Users\/[^/]+$/i.test(norm)
  ) {
    return `${actionVerb} the entire home directory exposes SSH keys and credentials and is blocked.`;
  }

  // Parent traversal in relative path
  const segments = norm.split('/');
  if (segments.includes('..')) {
    return `Relative parent traversal ("..") is not allowed in ${subjectLabel.toLowerCase()}s.`;
  }

  // Windows system directory
  const lower = norm.toLowerCase();
  if (/^[a-z]:\/windows(?:\/|$)/.test(lower)) {
    return `${actionVerb} Windows system directories is blocked for host isolation.`;
  }

  // ApexCode's own state directory env reference
  if (
    lower === '$apexcode_state_dir' ||
    lower === '${apexcode_state_dir}' ||
    lower.startsWith('$apexcode_state_dir/') ||
    lower.startsWith('${apexcode_state_dir}/') ||
    lower === '%apexcode_state_dir%' ||
    lower.startsWith('%apexcode_state_dir%/')
  ) {
    return `${actionVerb} "${norm}" exposes ApexCode's state directory (vault, keys, tokens) and is blocked.`;
  }

  // Absolute sensitive system paths (including ancestors like /private, /var, /var/run)
  const absPaths = options.includePersistenceAndDotfiles
    ? [...SENSITIVE_ABSOLUTE_PATHS, ...SENSITIVE_WRITE_ABSOLUTE_PATHS]
    : SENSITIVE_ABSOLUTE_PATHS;
  for (const sens of absPaths) {
    if (pathsOverlap(lower, sens)) {
      return `${actionVerb} "${norm}" overlaps sensitive path "${sens}" and is blocked for host isolation.`;
    }
  }

  // Sensitive paths inside home (`~/.ssh`, `$HOME/.aws`, `~/.config`, `~/Library/Keychains`, etc.)
  let homeRel: string | null = null;
  if (lower.startsWith('~/')) {
    homeRel = lower.slice(2);
  } else if (lower.startsWith('$home/')) {
    homeRel = lower.slice(6);
  } else if (lower.startsWith('${home}/')) {
    homeRel = lower.slice(8);
  } else if (lower === '%appdata%') {
    return `${actionVerb} "%APPDATA%" exposes ApexCode and application credentials and is blocked.`;
  } else if (lower.startsWith('%appdata%/')) {
    homeRel = `appdata/roaming/${lower.slice(10)}`;
  } else {
    const posixHomeMatch = /^\/(?:users|home)\/[^/]+\/(.+)$/.exec(lower);
    const winHomeMatch = /^[a-z]:\/users\/[^/]+\/(.+)$/.exec(lower);
    homeRel = posixHomeMatch?.[1] ?? winHomeMatch?.[1] ?? null;
  }

  if (homeRel) {
    const homePaths = options.includePersistenceAndDotfiles
      ? [...SENSITIVE_HOME_SUBPATHS, ...SENSITIVE_WRITE_HOME_SUBPATHS]
      : SENSITIVE_HOME_SUBPATHS;
    for (const sub of homePaths) {
      if (pathsOverlap(homeRel, sub)) {
        return `${actionVerb} "~/${homeRel}" overlaps sensitive path "~/${sub}" and is blocked.`;
      }
    }
  }

  return null;
}

/**
 * Returns an immediate client-side boundary warning if a host mount path points to a
 * root directory, bare home directory, or sensitive credential/system path (or ancestor).
 * Mirrors backend `config.IsSensitiveHostPath` rules (backend still enforces canonical symlink checks).
 */
export function checkMountBoundaryWarning(hostPath: string): string | null {
  return checkSensitiveHostPath(hostPath, 'Mounting', 'Host path', {
    includePersistenceAndDotfiles: true,
    rejectLeadingDash: true,
  });
}

/**
 * Returns an immediate client-side boundary warning if a writable sandbox path points to a
 * root directory, bare home directory, shell dotfile, persistence dir, or sensitive credential/system path.
 */
export function checkSandboxWritablePathWarning(writablePath: string): string | null {
  return checkSensitiveHostPath(writablePath, 'Granting sandbox write access to', 'Writable path', {
    includePersistenceAndDotfiles: true,
    rejectLeadingDash: true,
  });
}

/**
 * Returns an immediate client-side boundary warning if a read-only sandbox path points to
 * root `/`, bare `$HOME`, leading `-`, or sensitive credential/system directories.
 */
export function checkSandboxReadOnlyPathWarning(readOnlyPath: string): string | null {
  return checkSensitiveHostPath(
    readOnlyPath,
    'Granting sandbox read-only access to',
    'Read-only path',
    {
      includePersistenceAndDotfiles: false,
      rejectLeadingDash: true,
    },
  );
}

/**
 * Validates a sandbox deny path (permissive for sensitive paths like `~/.ssh` or `/etc/secret`,
 * while blocking control characters and leading `-` flag injection).
 */
export function checkSandboxDenyPathWarning(denyPath: string): string | null {
  const raw = denyPath.trim();
  if (!raw) return null;
  if (/[\x00-\x1f\x7f]/.test(raw)) {
    return 'Deny path contains invalid control characters.';
  }
  if (raw.startsWith('-')) {
    return 'Deny path cannot start with "-".';
  }
  return null;
}

/**
 * Validates an optional custom guest `helperPath`.
 * Mirrors backend `config.ValidateHelperPath`: must be an absolute POSIX path (not bare `/`),
 * with no `..` traversal, whitespace, control chars, or shell metacharacters.
 */
export function checkHelperPathWarning(helperPath: string): string | null {
  const raw = helperPath.trim();
  if (!raw) return null;
  if (/[\x00-\x1f\x7f]/.test(raw)) {
    return 'Helper path contains invalid control characters.';
  }
  if (/\s/.test(raw)) {
    return 'Helper path cannot contain whitespace.';
  }
  if (/[;&|`$<>()'"\\*?[\]{}~!]/.test(raw)) {
    return 'Helper path cannot contain shell metacharacters or "~" (use an absolute path like /usr/local/bin/apex-remote).';
  }
  if (!raw.startsWith('/')) {
    return 'Helper path must be an absolute POSIX path starting with "/" (e.g. /usr/local/bin/apex-remote).';
  }
  const norm = normalizePosixSlashes(raw);
  if (norm === '/') {
    return 'Helper path cannot be bare "/".';
  }
  if (norm.split('/').includes('..')) {
    return 'Helper path cannot contain ".." traversal segments.';
  }
  return null;
}

export function checkGuestPathWarning(guestPath: string): string | null {
  const raw = guestPath.trim();
  if (!raw) return null;
  if (/[\x00-\x1f\x7f]/.test(raw)) {
    return 'Guest path contains invalid control characters.';
  }
  if (!raw.startsWith('/')) {
    return 'Guest path must be an absolute POSIX path starting with "/".';
  }
  const norm = normalizePosixSlashes(raw);
  if (norm === '/') {
    return 'Guest path cannot be bare "/".';
  }
  if (norm.split('/').includes('..')) {
    return 'Guest path cannot contain ".." segments.';
  }
  return null;
}

export function parseEnvAllowlistInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,\n\s]+/)) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

export function checkEnvAllowlistEntryWarning(name: string): string | null {
  const trimmed = name.trim();
  if (!trimmed) return null;
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(trimmed)) {
    return `Invalid environment variable name "${trimmed}".`;
  }
  if (BLOCKED_ENV_ALLOWLIST_VARS.has(trimmed.toUpperCase())) {
    return `"${trimmed}" is blocked from envAllowlist to prevent ambient secret or linker injection.`;
  }
  return null;
}

export function isValidHostFingerprint(fp: string): boolean {
  return /^SHA256:[A-Za-z0-9+/=]{32,64}$/.test(fp.trim());
}

export function envStateTone(state?: EnvironmentState | string): EnvStateTone {
  switch ((state ?? '').toLowerCase()) {
    case 'ready':
    case 'running':
      return 'ok';
    case 'starting':
    case 'stopping':
      return 'warn';
    case 'error':
    case 'unavailable':
      return 'err';
    default:
      return 'muted';
  }
}

export function envStateLabel(state?: EnvironmentState | string): string {
  switch ((state ?? '').toLowerCase()) {
    case 'ready':
      return 'ready';
    case 'running':
      return 'running';
    case 'starting':
      return 'starting';
    case 'stopping':
      return 'stopping';
    case 'stopped':
      return 'stopped';
    case 'error':
      return 'error';
    case 'unavailable':
      return 'unavailable';
    default:
      return 'unknown';
  }
}

export function formatThreadEnvBadge(target?: string, summary?: string): string {
  const t = (target ?? '').trim().toLowerCase();
  if (!t || t === 'local') return '';
  const tag = t.toUpperCase();
  const s = (summary ?? '').trim();
  if (!s) return tag;

  // Extract detail from summary like "tart (ubuntu-dev)" or "wsl (Ubuntu-24.04)"
  const parenMatch = /\(([^)]+)\)/.exec(s);
  if (parenMatch && parenMatch[1].trim()) {
    return `${tag} · ${parenMatch[1].trim()}`;
  }
  if (s.toLowerCase() === t) {
    return tag;
  }
  return `${tag} · ${s}`;
}

export function isActiveSandboxMode(mode?: string): boolean {
  const m = (mode ?? '').trim().toLowerCase();
  return m === 'workspace' || m === 'strict';
}

export function sandboxModeLabel(mode?: string): string {
  const m = (mode ?? '').trim().toLowerCase();
  switch (m) {
    case 'workspace':
      return 'workspace';
    case 'strict':
      return 'strict';
    case 'off':
    case '':
      return 'off';
    default:
      return m;
  }
}

export function formatSandboxBadge(mode?: string, backend?: string): string {
  if (!isActiveSandboxMode(mode)) return '';
  const m = sandboxModeLabel(mode);
  const b = (backend ?? '').trim();
  if (b && b.toLowerCase() !== 'none') {
    return `SBX · ${m} (${b})`;
  }
  return `SBX · ${m}`;
}

export function formatBytes(bytes?: number): string {
  if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes <= 0) {
    return '0 B';
  }
  if (bytes < 1024) {
    return `${Math.round(bytes)} B`;
  }
  if (bytes < 1024 * 1024) {
    return `${(bytes / 1024).toFixed(1)} KB`;
  }
  if (bytes < 1024 * 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function truncateSha256(sha?: string, chars = 12): string {
  const raw = (sha ?? '').trim();
  if (!raw) return '';
  const len = Math.max(4, Math.floor(chars));
  if (raw.length <= len) return raw;
  return `${raw.slice(0, len)}…`;
}

export function parsePathListInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,\n]+/)) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

export function isValidRemoteDaemonAddr(addr: string): boolean {
  const trimmed = addr.trim();
  if (!trimmed || /[\s\x00-\x1f\x7f]/.test(trimmed)) return false;
  if (trimmed.includes('://') || trimmed.includes('/')) return false;

  let host = '';
  let portStr = '';
  if (trimmed.startsWith('[')) {
    const closeIdx = trimmed.indexOf(']');
    if (closeIdx <= 1 || trimmed[closeIdx + 1] !== ':') return false;
    host = trimmed.slice(1, closeIdx);
    portStr = trimmed.slice(closeIdx + 2);
  } else {
    const firstColon = trimmed.indexOf(':');
    const lastColon = trimmed.lastIndexOf(':');
    if (firstColon <= 0 || firstColon !== lastColon) return false;
    host = trimmed.slice(0, firstColon);
    portStr = trimmed.slice(firstColon + 1);
  }

  if (!host || !/^[0-9]+$/.test(portStr)) return false;
  const port = Number(portStr);
  return Number.isInteger(port) && port >= 1 && port <= 65535;
}

export interface ThreadRuntimeMetadata {
  envTarget?: string;
  envSummary?: string;
  guestCwd?: string;
  sandboxMode?: string;
  sandboxBackend?: string;
}

/**
 * Computes authoritative thread runtime metadata from a full `SessionSnapshot` (and its events).
 * Because `SessionSnapshot` and `state` events carry full state, omitted `sandboxMode`/`sandboxBackend`
 * explicitly clear any stale sandbox indicator rather than retaining previous values.
 */
export function resolveSnapshotRuntimeMetadata(
  snapshot: ThreadRuntimeMetadata & {
    events: ReadonlyArray<ThreadRuntimeMetadata & { kind: string }>;
  },
): ThreadRuntimeMetadata {
  let hasStateEvent = false;
  let stateMeta: ThreadRuntimeMetadata = {};
  for (const ev of snapshot.events) {
    if (ev.kind !== 'state') continue;
    hasStateEvent = true;
    stateMeta = {
      envTarget: ev.envTarget,
      envSummary: ev.envSummary,
      guestCwd: ev.guestCwd,
      sandboxMode: ev.sandboxMode,
      sandboxBackend: ev.sandboxBackend,
    };
  }
  const source = hasStateEvent ? stateMeta : snapshot;
  const out: ThreadRuntimeMetadata = {};
  if (source.envTarget) out.envTarget = source.envTarget;
  if (source.envSummary) out.envSummary = source.envSummary;
  if (source.guestCwd) out.guestCwd = source.guestCwd;
  if (source.sandboxMode) out.sandboxMode = source.sandboxMode;
  if (source.sandboxBackend) out.sandboxBackend = source.sandboxBackend;
  return out;
}

/**
 * Applies full runtime metadata fields onto a `ThreadInfo`-like object, explicitly deleting
 * omitted fields so disabling sandboxing never leaves stale `SBX` badges behind.
 */
export function applyRuntimeMetadataToInfo<T extends ThreadRuntimeMetadata>(
  info: T,
  meta: ThreadRuntimeMetadata,
): T {
  const next: T = { ...info };
  if (meta.envTarget) next.envTarget = meta.envTarget;
  else delete next.envTarget;
  if (meta.envSummary) next.envSummary = meta.envSummary;
  else delete next.envSummary;
  if (meta.guestCwd) next.guestCwd = meta.guestCwd;
  else delete next.guestCwd;
  if (meta.sandboxMode) next.sandboxMode = meta.sandboxMode;
  else delete next.sandboxMode;
  if (meta.sandboxBackend) next.sandboxBackend = meta.sandboxBackend;
  else delete next.sandboxBackend;
  return next;
}
