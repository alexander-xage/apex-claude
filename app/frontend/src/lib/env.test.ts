import { describe, expect, it } from 'vitest';
import {
  applyRuntimeMetadataToInfo,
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
  formatThreadEnvBadge,
  isActiveSandboxMode,
  isNonLocalTarget,
  isValidHostFingerprint,
  isValidRemoteDaemonAddr,
  parseEnvAllowlistInput,
  parseMountInput,
  parsePathListInput,
  resolveSnapshotRuntimeMetadata,
  sandboxModeLabel,
  truncateSha256,
} from './env';

describe('env helpers', () => {
  it('formats and parses POSIX and Windows mount specs with fail-closed read-only defaults', () => {
    expect(formatMountSpec({ hostPath: '/work/app', guestPath: '/workspace/app', readOnly: true })).toBe(
      '/work/app:/workspace/app:ro',
    );
    expect(formatMountSpec({ hostPath: '.', guestPath: '/workspace', readOnly: false })).toBe(
      '.:/workspace:rw',
    );
    expect(formatMountSpec({ hostPath: '', guestPath: '/workspace', readOnly: true })).toBe('');

    // Default readOnly=true when suffix omitted
    expect(parseMountInput('/work/app:/workspace/app')).toEqual({
      hostPath: '/work/app',
      guestPath: '/workspace/app',
      readOnly: true,
    });
    expect(parseMountInput('/work/app:/workspace/app:rw')).toEqual({
      hostPath: '/work/app',
      guestPath: '/workspace/app',
      readOnly: false,
    });
    expect(parseMountInput('C:\\work\\app:/workspace/app:rw')).toEqual({
      hostPath: 'C:\\work\\app',
      guestPath: '/workspace/app',
      readOnly: false,
    });
    expect(parseMountInput('C:/work/app:/workspace/app:ro')).toEqual({
      hostPath: 'C:/work/app',
      guestPath: '/workspace/app',
      readOnly: true,
    });
    expect(parseMountInput('.:/workspace')).toEqual({
      hostPath: '.',
      guestPath: '/workspace',
      readOnly: true,
    });
    expect(parseMountInput('invalid-spec')).toBeNull();
    expect(parseMountInput('/host:relative/guest')).toBeNull();
  });

  it('flags sensitive host paths and invalid guest paths immediately on the client', () => {
    expect(checkMountBoundaryWarning('/')).toMatch(/filesystem root/i);
    expect(checkMountBoundaryWarning('C:\\')).toMatch(/filesystem root/i);
    expect(checkMountBoundaryWarning('~')).toMatch(/home directory/i);
    expect(checkMountBoundaryWarning('$HOME')).toMatch(/home directory/i);
    expect(checkMountBoundaryWarning('/Users/alice')).toMatch(/home directory/i);
    expect(checkMountBoundaryWarning('~/.ssh')).toMatch(/\.ssh/i);
    expect(checkMountBoundaryWarning('~/.ssh/id_ed25519')).toMatch(/\.ssh/i);
    expect(checkMountBoundaryWarning('~/.aws')).toMatch(/\.aws/i);
    expect(checkMountBoundaryWarning('/Users/alice/.kube/config')).toMatch(/\.kube/i);
    expect(checkMountBoundaryWarning('/etc/passwd')).toMatch(/\/etc/i);
    expect(checkMountBoundaryWarning('/private')).toMatch(/\/private\/etc/i);
    expect(checkMountBoundaryWarning('/var/run')).toMatch(/docker\.sock/i);
    expect(checkMountBoundaryWarning('~/.config')).toMatch(/gcloud/i);
    expect(checkMountBoundaryWarning('~/Library/Keychains')).toMatch(/keychains/i);
    expect(checkMountBoundaryWarning('C:\\Windows\\System32')).toMatch(/Windows/i);
    expect(checkMountBoundaryWarning('/tmp/a:ro')).toMatch(/delimiters/i);
    expect(checkMountBoundaryWarning('/tmp/a,b')).toMatch(/delimiters/i);
    expect(checkMountBoundaryWarning('/var/run/docker.sock')).toMatch(/docker\.sock/i);
    expect(checkMountBoundaryWarning('../secret')).toMatch(/\.\./);

    // Safe project paths return null
    expect(checkMountBoundaryWarning('.')).toBeNull();
    expect(checkMountBoundaryWarning('/Users/alice/Documents/GitHub/apex-claude')).toBeNull();
    expect(checkMountBoundaryWarning('C:\\Users\\alice\\work\\app')).toBeNull();

    // Guest path validation
    expect(checkGuestPathWarning('/workspace/app')).toBeNull();
    expect(checkGuestPathWarning('workspace/app')).toMatch(/absolute POSIX/i);
    expect(checkGuestPathWarning('/')).toMatch(/bare "\/"/i);
    expect(checkGuestPathWarning('/workspace/../etc')).toMatch(/\.\./);
  });

  it('validates envAllowlist entries and host key fingerprints', () => {
    expect(parseEnvAllowlistInput('GOFLAGS, RUST_LOG, GOFLAGS\nNODE_ENV')).toEqual([
      'GOFLAGS',
      'RUST_LOG',
      'NODE_ENV',
    ]);
    expect(checkEnvAllowlistEntryWarning('GOFLAGS')).toBeNull();
    expect(checkEnvAllowlistEntryWarning('ANTHROPIC_API_KEY')).toMatch(/blocked/i);
    expect(checkEnvAllowlistEntryWarning('ssh_auth_sock')).toMatch(/blocked/i);
    expect(checkEnvAllowlistEntryWarning('WSLENV')).toMatch(/blocked/i);
    expect(checkEnvAllowlistEntryWarning('GIT_SSH_COMMAND')).toMatch(/blocked/i);
    expect(checkEnvAllowlistEntryWarning('ANTHROPIC_AUTH_TOKEN')).toMatch(/blocked/i);
    expect(checkEnvAllowlistEntryWarning('LD_PRELOAD')).toMatch(/blocked/i);
    expect(checkEnvAllowlistEntryWarning('123BAD')).toMatch(/Invalid/i);

    expect(isValidHostFingerprint('SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG')).toBe(true);
    expect(isValidHostFingerprint('SHA256:short')).toBe(false);
    expect(isValidHostFingerprint('MD5:aa:bb:cc')).toBe(false);
  });

  it('maps environment states to tones/labels and formats thread environment badges', () => {
    expect(envStateTone('ready')).toBe('ok');
    expect(envStateTone('running')).toBe('ok');
    expect(envStateTone('starting')).toBe('warn');
    expect(envStateTone('stopping')).toBe('warn');
    expect(envStateTone('error')).toBe('err');
    expect(envStateTone('unavailable')).toBe('err');
    expect(envStateTone('stopped')).toBe('muted');
    expect(envStateTone('unknown')).toBe('muted');

    expect(envStateLabel('running')).toBe('running');
    expect(envStateLabel('unavailable')).toBe('unavailable');
    expect(envStateLabel('')).toBe('unknown');

    expect(isNonLocalTarget('')).toBe(false);
    expect(isNonLocalTarget('local')).toBe(false);
    expect(isNonLocalTarget('tart')).toBe(true);
    expect(isNonLocalTarget('wsl')).toBe(true);

    expect(formatThreadEnvBadge('local', 'local')).toBe('');
    expect(formatThreadEnvBadge('tart', 'tart (ubuntu-dev)')).toBe('TART · ubuntu-dev');
    expect(formatThreadEnvBadge('wsl', 'wsl (Ubuntu-24.04)')).toBe('WSL · Ubuntu-24.04');
    expect(formatThreadEnvBadge('vm', '')).toBe('VM');
    expect(formatThreadEnvBadge('remote', 'dev@10.0.0.5')).toBe('REMOTE · dev@10.0.0.5');
  });

  it('formats sandbox badges, byte sizes, truncated SHA-256 digests, and path lists', () => {
    expect(isActiveSandboxMode('')).toBe(false);
    expect(isActiveSandboxMode('off')).toBe(false);
    expect(isActiveSandboxMode('workspace')).toBe(true);
    expect(isActiveSandboxMode('strict')).toBe(true);
    expect(isActiveSandboxMode('STRICT')).toBe(true);

    expect(sandboxModeLabel('')).toBe('off');
    expect(sandboxModeLabel('off')).toBe('off');
    expect(sandboxModeLabel('workspace')).toBe('workspace');
    expect(sandboxModeLabel('STRICT')).toBe('strict');

    expect(formatSandboxBadge('')).toBe('');
    expect(formatSandboxBadge('off')).toBe('');
    expect(formatSandboxBadge('off', 'seatbelt')).toBe('');
    expect(formatSandboxBadge('workspace')).toBe('SBX · workspace');
    expect(formatSandboxBadge('strict')).toBe('SBX · strict');
    expect(formatSandboxBadge('workspace', 'seatbelt')).toBe('SBX · workspace (seatbelt)');
    expect(formatSandboxBadge('strict', 'bwrap')).toBe('SBX · strict (bwrap)');
    expect(formatSandboxBadge('workspace', 'none')).toBe('SBX · workspace');

    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(-5)).toBe('0 B');
    expect(formatBytes(undefined)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytes(4_850_120)).toBe('4.6 MB');
    expect(formatBytes(2 * 1024 * 1024 * 1024)).toBe('2.00 GB');

    expect(truncateSha256('')).toBe('');
    expect(truncateSha256('abc123')).toBe('abc123');
    expect(
      truncateSha256('a1b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0'),
    ).toBe('a1b2c3d4e5f6…');
    expect(
      truncateSha256('a1b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0', 16),
    ).toBe('a1b2c3d4e5f60718…');

    expect(
      parsePathListInput('/tmp/cache, /Volumes/My Shared Files/dir, /tmp/cache\n/opt/tools , '),
    ).toEqual(['/tmp/cache', '/Volumes/My Shared Files/dir', '/opt/tools']);
  });

  it('flags sensitive sandbox writable paths and validates remote daemon host:port addresses', () => {
    expect(checkSandboxWritablePathWarning('/')).toMatch(/filesystem root/i);
    expect(checkSandboxWritablePathWarning('~')).toMatch(/home directory/i);
    expect(checkSandboxWritablePathWarning('~/.ssh')).toMatch(/\.ssh/i);
    expect(checkSandboxWritablePathWarning('~/.aws/credentials')).toMatch(/\.aws/i);
    expect(checkSandboxWritablePathWarning('/etc')).toMatch(/\/etc/i);
    expect(checkSandboxWritablePathWarning('/var/run/docker.sock')).toMatch(/docker\.sock/i);
    expect(checkSandboxWritablePathWarning('~/Library/Keychains')).toMatch(/keychains/i);
    expect(checkSandboxWritablePathWarning('../escape')).toMatch(/\.\./);
    expect(checkSandboxWritablePathWarning('/tmp/build-cache')).toBeNull();
    expect(checkSandboxWritablePathWarning('/Users/alice/go/pkg/mod')).toBeNull();

    expect(isValidRemoteDaemonAddr('dev.internal:8443')).toBe(true);
    expect(isValidRemoteDaemonAddr('127.0.0.1:9443')).toBe(true);
    expect(isValidRemoteDaemonAddr('[::1]:8443')).toBe(true);
    expect(isValidRemoteDaemonAddr('dev.internal')).toBe(false);
    expect(isValidRemoteDaemonAddr(':8443')).toBe(false);
    expect(isValidRemoteDaemonAddr('dev.internal:0')).toBe(false);
    expect(isValidRemoteDaemonAddr('dev.internal:70000')).toBe(false);
    expect(isValidRemoteDaemonAddr('https://dev.internal:8443')).toBe(false);
    expect(isValidRemoteDaemonAddr('dev.internal:8443/rpc')).toBe(false);
    expect(isValidRemoteDaemonAddr('dev.internal:abc')).toBe(false);
  });

  it('blocks shell dotfiles, persistence dirs, and leading-dash paths in sandbox/helper validators (U2)', () => {
    // Shell & git dotfiles + persistence dirs blocked for writablePaths
    for (const p of [
      '~/.zshrc',
      '~/.zshenv',
      '~/.zprofile',
      '~/.zlogin',
      '~/.bashrc',
      '~/.bash_profile',
      '~/.bash_login',
      '~/.profile',
      '~/.gitconfig',
      '~/Library/LaunchAgents',
      '/Library/LaunchAgents',
      '/Library/LaunchDaemons',
      '~/.config/systemd',
      '~/.local/share/systemd',
      '~/.config/autostart',
      '-rf',
    ]) {
      expect(checkSandboxWritablePathWarning(p), `expected block for ${p}`).not.toBeNull();
    }

    // Read-only paths block sensitive creds, bare $HOME, /, and leading -
    expect(checkSandboxReadOnlyPathWarning('~/.ssh')).toMatch(/\.ssh/i);
    expect(checkSandboxReadOnlyPathWarning('~/.aws')).toMatch(/\.aws/i);
    expect(checkSandboxReadOnlyPathWarning('/')).toMatch(/filesystem root/i);
    expect(checkSandboxReadOnlyPathWarning('~')).toMatch(/home directory/i);
    expect(checkSandboxReadOnlyPathWarning('$HOME')).toMatch(/home directory/i);
    expect(checkSandboxReadOnlyPathWarning('-o')).toMatch(/cannot start with "-"/i);
    expect(checkSandboxReadOnlyPathWarning('/opt/toolchains')).toBeNull();
    expect(checkSandboxReadOnlyPathWarning('/usr/local/share')).toBeNull();

    // ApexCode state directories & coding-agent credential files blocked for mounts, ro, and rw
    for (const p of [
      '~/Library/Application Support/ApexCode',
      '~/Library/Application Support/ApexCode Canary',
      '~/Library/Application Support/ApexCode/vault.enc',
      '~/.config/ApexCode',
      '~/.config/ApexCode Canary',
      'C:\\Users\\alice\\AppData\\Roaming\\ApexCode',
      'C:\\Users\\alice\\AppData\\Roaming\\ApexCode Canary',
      '%APPDATA%\\ApexCode',
      '%APPDATA%\\ApexCode Canary',
      '$APEXCODE_STATE_DIR',
      '${APEXCODE_STATE_DIR}/vault.enc',
      '~/.claude',
      '~/.claude/.credentials.json',
      '~/.codex',
      '~/.codex/auth.json',
      '~/.gemini',
      '~/.gemini/oauth_creds.json',
      '~/.gemini/google_accounts.json',
      '~/.gemini/antigravity-cli',
    ]) {
      expect(checkMountBoundaryWarning(p), `mount block for ${p}`).not.toBeNull();
      expect(checkSandboxReadOnlyPathWarning(p), `ro block for ${p}`).not.toBeNull();
      expect(checkSandboxWritablePathWarning(p), `rw block for ${p}`).not.toBeNull();
    }

    // Sibling agent skills dirs remain allowed
    expect(checkSandboxReadOnlyPathWarning('~/.claude/skills')).toBeNull();
    expect(checkSandboxReadOnlyPathWarning('~/.codex/skills')).toBeNull();
    expect(checkSandboxReadOnlyPathWarning('~/.gemini/config/skills')).toBeNull();

    // Deny paths stay permissive for sensitive targets but reject leading - and control chars
    expect(checkSandboxDenyPathWarning('~/.ssh')).toBeNull();
    expect(checkSandboxDenyPathWarning('/etc/secret')).toBeNull();
    expect(checkSandboxDenyPathWarning('--bind')).toMatch(/cannot start with "-"/i);
    expect(checkSandboxDenyPathWarning('/tmp/bad\npath')).toMatch(/control characters/i);

    // Helper path validation rejects ~, relative, bare /, traversal, whitespace, and shell metachars
    expect(checkHelperPathWarning('')).toBeNull();
    expect(checkHelperPathWarning('/usr/local/bin/apex-remote')).toBeNull();
    expect(checkHelperPathWarning('/opt/apex/bin/apex-remote-linux-arm64')).toBeNull();
    expect(checkHelperPathWarning('~/.apex/bin/apex-remote')).toMatch(/metacharacters|~|absolute/i);
    expect(checkHelperPathWarning('apex-remote')).toMatch(/absolute POSIX/i);
    expect(checkHelperPathWarning('/')).toMatch(/bare "\/"/i);
    expect(checkHelperPathWarning('/usr/local/../bin/apex-remote')).toMatch(/\.\./);
    expect(checkHelperPathWarning('/usr/local/bin/apex remote')).toMatch(/whitespace/i);
    expect(checkHelperPathWarning('/usr/local/bin/apex;id')).toMatch(/metacharacters/i);
    expect(checkHelperPathWarning('/usr/local/bin/$(id)')).toMatch(/metacharacters/i);
  });

  it('clears stale sandboxMode/sandboxBackend when omitted on SessionSnapshot or state events (U1)', () => {
    const prevInfo = {
      threadId: 't1',
      sandboxMode: 'strict',
      sandboxBackend: 'seatbelt',
      envTarget: 'local',
    };

    // Snapshot with active sandbox sets metadata
    const activeMeta = resolveSnapshotRuntimeMetadata({
      sandboxMode: 'workspace',
      sandboxBackend: 'bwrap',
      envTarget: 'tart',
      events: [],
    });
    expect(applyRuntimeMetadataToInfo(prevInfo, activeMeta)).toEqual({
      threadId: 't1',
      sandboxMode: 'workspace',
      sandboxBackend: 'bwrap',
      envTarget: 'tart',
    });

    // Snapshot omitting sandboxMode/sandboxBackend clears stale fields
    const disabledMeta = resolveSnapshotRuntimeMetadata({
      envTarget: 'local',
      events: [],
    });
    const cleared = applyRuntimeMetadataToInfo(prevInfo, disabledMeta);
    expect(cleared.sandboxMode).toBeUndefined();
    expect(cleared.sandboxBackend).toBeUndefined();
    expect(cleared.envTarget).toBe('local');

    // Latest state event omitting sandboxMode overrides earlier state event that had sandboxMode
    const transitionedMeta = resolveSnapshotRuntimeMetadata({
      sandboxMode: 'strict',
      sandboxBackend: 'seatbelt',
      events: [
        { kind: 'state', sandboxMode: 'strict', sandboxBackend: 'seatbelt' },
        { kind: 'state', envTarget: 'local' },
      ],
    });
    const clearedByEvent = applyRuntimeMetadataToInfo(prevInfo, transitionedMeta);
    expect(clearedByEvent.sandboxMode).toBeUndefined();
    expect(clearedByEvent.sandboxBackend).toBeUndefined();
  });
});
