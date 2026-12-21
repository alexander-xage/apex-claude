import type { EnvironmentState, HostKeyPolicy } from './types';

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
];

const SENSITIVE_ABSOLUTE_PATHS: ReadonlyArray<string> = [
  '/etc',
  '/private/etc',
  '/root',
  '/var/run/docker.sock',
  '/private/var/run/docker.sock',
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

/**
 * Returns an immediate client-side boundary warning if a host mount path points to a
 * root directory, bare home directory, or sensitive credential/system path (or ancestor).
 * Mirrors backend `config.IsSensitiveHostPath` rules (backend still enforces canonical symlink checks).
 */
export function checkMountBoundaryWarning(hostPath: string): string | null {
  const raw = hostPath.trim();
  if (!raw) return null;

  // Reject control chars or NUL
  if (/[\x00-\x1f\x7f]/.test(raw)) {
    return 'Host path contains invalid control characters.';
  }

  // Reject colon (except Windows drive letter prefix like C:\) and comma delimiter smuggling
  const withoutDrive = /^[A-Za-z]:[\\/]/.test(raw) ? raw.slice(2) : raw;
  if (withoutDrive.includes(':') || raw.includes(',')) {
    return 'Host path cannot contain ":" or "," delimiters.';
  }

  const norm = normalizePosixSlashes(raw);

  // Filesystem root `/` or Windows drive root `C:` / `C:/`
  if (norm === '/' || /^[A-Za-z]:\/?$/.test(norm)) {
    return 'Mounting the filesystem root is blocked for host isolation.';
  }

  // Bare $HOME / ~
  if (
    norm === '~' ||
    norm === '$HOME' ||
    norm === '${HOME}' ||
    /^\/(?:Users|home)\/[^/]+$/i.test(norm) ||
    /^[A-Za-z]:\/Users\/[^/]+$/i.test(norm)
  ) {
    return 'Mounting the entire home directory exposes SSH keys and credentials and is blocked.';
  }

  // Parent traversal in relative mount path
  const segments = norm.split('/');
  if (segments.includes('..')) {
    return 'Relative parent traversal ("..") is not allowed in mount paths.';
  }

  // Windows system directory
  const lower = norm.toLowerCase();
  if (/^[a-z]:\/windows(?:\/|$)/.test(lower)) {
    return 'Mounting Windows system directories is blocked for host isolation.';
  }

  // Absolute sensitive system paths (including ancestors like /private, /var, /var/run)
  for (const sens of SENSITIVE_ABSOLUTE_PATHS) {
    if (pathsOverlap(lower, sens)) {
      return `Mounting "${norm}" overlaps sensitive path "${sens}" and is blocked for host isolation.`;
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
  } else {
    const posixHomeMatch = /^\/(?:users|home)\/[^/]+\/(.+)$/.exec(lower);
    const winHomeMatch = /^[a-z]:\/users\/[^/]+\/(.+)$/.exec(lower);
    homeRel = posixHomeMatch?.[1] ?? winHomeMatch?.[1] ?? null;
  }

  if (homeRel) {
    for (const sub of SENSITIVE_HOME_SUBPATHS) {
      if (pathsOverlap(homeRel, sub)) {
        return `Mounting "~/${homeRel}" overlaps sensitive path "~/${sub}" and is blocked.`;
      }
    }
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
