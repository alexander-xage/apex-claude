import { describe, expect, it } from 'vitest';
import {
  buildPreviewConfig,
  computeInitialOffloadTarget,
  computeRestoreLocalOffloadTargets,
  deriveProjectNameFromPathOrUrl,
  formatConfigPreviewJson,
  formatEnvBadge,
  formatEnvSummary,
  joinDirPath,
  mergeProjectConfigForManage,
  parseTagsInput,
  slugifyProjectName,
  suggestOffloadPath,
  validateOnboardingStep,
} from './onboarding';
import { normalizeUIPrefsValue } from './prefs';

describe('onboarding helpers', () => {
  it('slugifies project names and extracts names from paths and git URLs', () => {
    expect(slugifyProjectName('My Cool Repo.git')).toBe('my-cool-repo');
    expect(slugifyProjectName('  ///  ')).toBe('project');
    expect(deriveProjectNameFromPathOrUrl('/Users/dev/GitHub/apex-claude/')).toBe('apex-claude');
    expect(deriveProjectNameFromPathOrUrl('C:\\work\\my-app\\')).toBe('my-app');
    expect(deriveProjectNameFromPathOrUrl('https://github.com/org/demo-repo.git')).toBe(
      'demo-repo',
    );
    expect(deriveProjectNameFromPathOrUrl('git@github.com:org/private-tool.git')).toBe(
      'private-tool',
    );
  });

  it('joins POSIX and Windows paths and suggests offload directories', () => {
    expect(joinDirPath('/Volumes/SSD/apex-state/', 'my-app')).toBe('/Volumes/SSD/apex-state/my-app');
    expect(joinDirPath('D:\\ApexState\\', 'my-app')).toBe('D:\\ApexState\\my-app');
    expect(suggestOffloadPath('/Volumes/SSD/apex-state', '/Users/dev/My App')).toBe(
      '/Volumes/SSD/apex-state/my-app',
    );
    expect(suggestOffloadPath('', '/Users/dev/My App')).toBe('');
  });

  it('formats environment badges and summaries cleanly', () => {
    expect(formatEnvBadge('')).toBe('');
    expect(formatEnvBadge('local')).toBe('');
    expect(formatEnvBadge('wsl')).toBe('wsl');
    expect(formatEnvBadge('tart')).toBe('tart');
    expect(formatEnvBadge('vm')).toBe('vm');
    expect(formatEnvBadge('remote')).toBe('remote');

    expect(formatEnvSummary(undefined)).toBe('local');
    expect(formatEnvSummary({ target: 'local' })).toBe('local');
    expect(formatEnvSummary({ target: 'wsl', distro: 'Ubuntu-24.04' })).toBe('wsl (Ubuntu-24.04)');
    expect(formatEnvSummary({ target: 'tart', vmName: 'dev-macos' })).toBe('tart (dev-macos)');
    expect(
      formatEnvSummary({
        target: 'vm',
        user: 'dev',
        host: '10.0.0.5',
        port: 2222,
        workDir: '/srv/app',
      }),
    ).toBe('vm (dev@10.0.0.5:2222 /srv/app)');
  });

  it('builds minimal canonical ProjectConfig JSON previews matching Go schema', () => {
    const cfg = buildPreviewConfig({
      name: 'apex-claude',
      description: 'Core repo',
      workflow: 'multi-harness',
      tags: parseTagsInput('go, svelte, go, '),
      stateMode: 'offloaded',
      stateDir: '/Volumes/SSD/state/apex-claude',
      workersDir: '/Volumes/SSD/workers/apex-claude',
      skillsDir: '.agents/skills',
      harness: 'claude',
      model: 'claude-sonnet-4-5',
      effort: 'high',
      environment: {
        target: 'tart',
        vmName: 'dev-vm',
        host: 'ignored-for-tart',
      },
    });

    expect(cfg).toEqual({
      version: 1,
      project: {
        name: 'apex-claude',
        description: 'Core repo',
        workflow: 'multi-harness',
        tags: ['go', 'svelte'],
      },
      directories: {
        stateDir: '/Volumes/SSD/state/apex-claude',
        workersDir: '/Volumes/SSD/workers/apex-claude',
        skillsDir: '.agents/skills',
      },
      defaults: {
        harness: 'claude',
        model: 'claude-sonnet-4-5',
        effort: 'high',
      },
      environment: {
        target: 'tart',
        vmName: 'dev-vm',
      },
    });
    expect(JSON.parse(formatConfigPreviewJson(cfg))).toEqual(cfg);

    // Local stateMode omits offloaded stateDir / workersDir from preview
    const localCfg = buildPreviewConfig({
      name: 'plain',
      stateMode: 'local',
      stateDir: '/should/not/appear',
      workersDir: '/should/not/appear',
    });
    expect(localCfg).toEqual({
      version: 1,
      project: { name: 'plain' },
    });
  });

  it('validates onboarding wizard steps cleanly', () => {
    const base = {
      source: 'existing' as const,
      path: '/work/repo',
      parentDir: '/work',
      cloneUrl: 'https://github.com/org/repo.git',
      name: 'demo',
      stateMode: 'local' as const,
      offloadStateDir: '',
      envTarget: 'local' as const,
      envPort: '',
    };

    expect(validateOnboardingStep(1, base)).toBeNull();
    expect(validateOnboardingStep(1, { ...base, path: '   ' })).toMatch(/existing project folder/i);
    expect(validateOnboardingStep(1, { ...base, source: 'clone', cloneUrl: '' })).toMatch(/URL/i);
    expect(
      validateOnboardingStep(1, { ...base, source: 'clone', cloneUrl: '--upload-pack=evil' }),
    ).toMatch(/cannot start with "-"/i);
    expect(validateOnboardingStep(1, { ...base, source: 'new', name: 'a/b' })).toMatch(
      /path separators/i,
    );

    expect(validateOnboardingStep(2, { ...base, stateMode: 'offloaded', offloadStateDir: '' })).toMatch(
      /offloaded/i,
    );
    expect(
      validateOnboardingStep(2, {
        ...base,
        stateMode: 'offloaded',
        offloadStateDir: '/Volumes/SSD/state',
      }),
    ).toBeNull();

    expect(validateOnboardingStep(3, { ...base, envTarget: 'remote', envPort: '70000' })).toMatch(
      /65535/,
    );
    expect(validateOnboardingStep(3, { ...base, envTarget: 'remote', envPort: '2222' })).toBeNull();
    expect(validateOnboardingStep(3, { ...base, envTarget: 'tart', envPort: '99999' })).toMatch(
      /65535/,
    );
    expect(
      validateOnboardingStep(3, {
        ...base,
        envTarget: 'tart',
        envHostKeyPolicy: 'pinned',
        envHostFingerprint: '',
      }),
    ).toMatch(/SHA256/);
    expect(
      validateOnboardingStep(3, {
        ...base,
        envTarget: 'tart',
        envHostKeyPolicy: 'pinned',
        envHostFingerprint: 'SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG',
      }),
    ).toBeNull();
  });

  it('normalizes and preserves extended item 113 environment config fields', () => {
    const cfg = buildPreviewConfig({
      name: 'tart-demo',
      environment: {
        target: 'tart',
        vmName: 'ubuntu-dev',
        user: 'admin',
        port: 22,
        workDir: '/workspace/demo',
        credentialId: 'cred-1',
        hostKeyPolicy: 'pinned',
        hostFingerprint: 'SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG',
        forwardMcp: false,
        autoStart: true,
        headless: true,
        envAllowlist: ['GOFLAGS', 'GOFLAGS', 'RUST_LOG'],
        mounts: ['.:/workspace/demo:rw'],
      },
    });
    expect(cfg.environment).toEqual({
      target: 'tart',
      vmName: 'ubuntu-dev',
      user: 'admin',
      port: 22,
      workDir: '/workspace/demo',
      credentialId: 'cred-1',
      hostKeyPolicy: 'pinned',
      hostFingerprint: 'SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG',
      forwardMcp: false,
      autoStart: true,
      headless: true,
      envAllowlist: ['GOFLAGS', 'RUST_LOG'],
      mounts: ['.:/workspace/demo:rw'],
    });

    const merged = mergeProjectConfigForManage(cfg, {
      name: 'tart-demo-renamed',
      environment: { target: 'tart', vmName: 'ubuntu-dev' },
    });
    expect(merged.environment?.credentialId).toBe('cred-1');
    expect(merged.environment?.hostKeyPolicy).toBe('pinned');
    expect(merged.environment?.autoStart).toBe(true);
    expect(merged.environment?.headless).toBe(true);
    expect(merged.environment?.envAllowlist).toEqual(['GOFLAGS', 'RUST_LOG']);
    expect(merged.environment?.mounts).toEqual(['.:/workspace/demo:rw']);

    // Explicitly clearing fields in Manage mode must NOT resurrect prior values
    const cleared = mergeProjectConfigForManage(cfg, {
      name: 'tart-demo',
      environment: {
        target: 'tart',
        vmName: 'ubuntu-dev',
        mounts: [],
        credentialId: '',
        hostKeyPolicy: '',
        knownHostsPath: '',
        hostFingerprint: '',
        autoStart: false,
        forwardMcp: false,
        headless: true,
        envAllowlist: [],
      },
    });
    expect(cleared.environment).toEqual({
      target: 'tart',
      vmName: 'ubuntu-dev',
      forwardMcp: false,
      headless: true,
    });
    expect(cleared.environment?.mounts).toBeUndefined();
    expect(cleared.environment?.credentialId).toBeUndefined();
    expect(cleared.environment?.autoStart).toBeUndefined();
    expect(cleared.environment?.envAllowlist).toBeUndefined();
    expect(cleared.environment?.hostFingerprint).toBeUndefined();
    expect(cleared.environment?.hostKeyPolicy).toBeUndefined();

    // Switching a tart/vm environment back to 'local' must drop all non-local fields cleanly
    const resetLocal = mergeProjectConfigForManage(cfg, {
      name: 'tart-demo',
      environment: {
        target: 'local',
        mounts: [],
        credentialId: '',
        hostKeyPolicy: '',
        knownHostsPath: '',
        hostFingerprint: '',
        autoStart: false,
        envAllowlist: [],
      },
    });
    expect(resetLocal.environment).toEqual({ target: 'local' });
  });

  it('preserves defaultProjectsDir and defaultOffloadRoot in normalizeUIPrefsValue', () => {
    const prefs = normalizeUIPrefsValue({
      theme: 'dark-tui',
      fontSize: 13,
      uiScale: 1,
      defaultProjectsDir: '  /Volumes/Code/Projects  ',
      defaultOffloadRoot: '  /Volumes/SSD/apex-state ',
    });
    expect(prefs.defaultProjectsDir).toBe('/Volumes/Code/Projects');
    expect(prefs.defaultOffloadRoot).toBe('/Volumes/SSD/apex-state');

    const empty = normalizeUIPrefsValue({
      theme: 'dark-tui',
      defaultProjectsDir: '   ',
      defaultOffloadRoot: '',
    });
    expect(empty.defaultProjectsDir).toBeUndefined();
    expect(empty.defaultOffloadRoot).toBeUndefined();
  });

  it('preserves projectDir, defaults.tiers, environment.mounts, and environment.metadata when saving managed config', () => {
    const existing = {
      version: 1,
      project: { name: 'demo', description: 'old' },
      directories: {
        projectDir: '/work/demo',
        stateDir: '/Volumes/SSD/apex/demo',
        workersDir: '/Volumes/SSD/workers/demo',
        skillsDir: '.agents/skills',
      },
      defaults: {
        harness: 'claude',
        tiers: { fast: 'haiku', deep: 'opus' },
      },
      environment: {
        target: 'vm' as const,
        host: '10.0.0.5',
        mounts: ['/host:/guest'],
        metadata: { region: 'us-west', owner: 'team' },
      },
    };

    const merged = mergeProjectConfigForManage(existing, {
      name: 'demo',
      description: 'updated',
      stateDir: '/Volumes/SSD/apex/demo',
      workersDir: '/Volumes/SSD/workers/demo',
      skillsDir: '.agents/skills',
      harness: 'claude',
      environment: { target: 'vm', host: '10.0.0.9' },
    });

    expect(merged.directories?.projectDir).toBe('/work/demo');
    expect(merged.defaults?.tiers).toEqual({ fast: 'haiku', deep: 'opus' });
    expect(merged.environment?.mounts).toEqual(['/host:/guest']);
    expect(merged.environment?.metadata).toEqual({ region: 'us-west', owner: 'team' });
    expect(merged.environment?.host).toBe('10.0.0.9');
    expect(merged.project?.description).toBe('updated');
  });

  it('computes initial offload target and restore-local targets without equaling active paths', () => {
    // Unset defaultOffloadRoot -> empty (never falls back to current resolvedStateDir)
    expect(computeInitialOffloadTarget(undefined, 'demo', '/work/demo/.apex')).toBe('');
    // Suggested path differs from current -> pre-fills suggestion
    expect(
      computeInitialOffloadTarget('/Volumes/SSD/apex', 'demo', '/work/demo/.apex'),
    ).toBe('/Volumes/SSD/apex/demo');
    // Suggested path already equals current resolvedStateDir -> empty
    expect(
      computeInitialOffloadTarget('/Volumes/SSD/apex', 'demo', '/Volumes/SSD/apex/demo/'),
    ).toBe('');

    // Restore Local with no separate workersDir -> workers target empty
    expect(computeRestoreLocalOffloadTargets('/work/demo', undefined)).toEqual({
      targetStateDir: '/work/demo/.apex',
      targetWorkersDir: '',
    });
    // Restore Local with workersDir already at <root>/.apex/workers -> workers target empty
    expect(computeRestoreLocalOffloadTargets('/work/demo', '/work/demo/.apex/workers')).toEqual({
      targetStateDir: '/work/demo/.apex',
      targetWorkersDir: '',
    });
    // Restore Local with relative workersDir resolving to <root>/.apex/workers -> workers target empty
    expect(
      computeRestoreLocalOffloadTargets('/work/demo', '.apex/workers', '/work/demo/.apex/workers'),
    ).toEqual({
      targetStateDir: '/work/demo/.apex',
      targetWorkersDir: '',
    });
    // Restore Local with external workersDir -> restores workers to <root>/.apex/workers
    expect(
      computeRestoreLocalOffloadTargets(
        '/work/demo',
        '/Volumes/SSD/workers/demo',
        '/Volumes/SSD/workers/demo',
      ),
    ).toEqual({
      targetStateDir: '/work/demo/.apex',
      targetWorkersDir: '/work/demo/.apex/workers',
    });
  });
});
