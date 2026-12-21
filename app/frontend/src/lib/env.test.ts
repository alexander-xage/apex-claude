import { describe, expect, it } from 'vitest';
import {
  checkEnvAllowlistEntryWarning,
  checkGuestPathWarning,
  checkMountBoundaryWarning,
  envStateLabel,
  envStateTone,
  formatMountSpec,
  formatThreadEnvBadge,
  isNonLocalTarget,
  isValidHostFingerprint,
  parseEnvAllowlistInput,
  parseMountInput,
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
});
