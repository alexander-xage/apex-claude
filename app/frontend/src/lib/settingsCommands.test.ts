import { describe, expect, it } from 'vitest';
import {
  buildSettingsCommandCompletions,
  type SettingsCommandContext,
} from './settingsCommands';

const baseCtx: SettingsCommandContext = {
  activeTab: 'general',
  currentTheme: 'dark-tui',
  currentScale: 1,
  currentFontSize: 13,
  defaultHarness: 'agy',
  agents: [
    { id: 'agy', name: 'Antigravity', available: true },
    { id: 'claude', name: 'Claude Code', available: true },
    { id: 'codex', name: 'Codex', available: false },
  ],
  harnesses: [
    { id: 'agy', name: 'Antigravity', installed: true },
    { id: 'claude', name: 'Claude Code', installed: true },
    { id: 'codex', name: 'Codex', installed: false },
  ],
};

describe('buildSettingsCommandCompletions', () => {
  it('lists all base commands when input is empty or just a slash', () => {
    const empty = buildSettingsCommandCompletions('', baseCtx);
    const slash = buildSettingsCommandCompletions('/', baseCtx);
    expect(empty.map((i) => i.id)).toEqual([
      'tab',
      'theme',
      'scale',
      'font',
      'harness',
      'acp',
      'discover',
      'refresh',
      'install',
      'close',
    ]);
    expect(slash.map((i) => i.id)).toEqual(empty.map((i) => i.id));
  });

  it('filters commands with or without leading slash and prioritizes prefix matches', () => {
    const noSlash = buildSettingsCommandCompletions('th', baseCtx);
    const withSlash = buildSettingsCommandCompletions('/th', baseCtx);
    expect(noSlash[0]?.id).toBe('theme');
    expect(withSlash[0]?.id).toBe('theme');
    expect(noSlash[0]?.completion).toBe('theme ');
    expect(noSlash[0]?.kind).toBe('prefix');
  });

  it('completes /tab arguments and marks active tab', () => {
    const items = buildSettingsCommandCompletions('tab m', baseCtx);
    expect(items).toEqual([
      {
        id: 'tab:models',
        label: '/tab models',
        detail: 'Switch to models',
        completion: 'tab models',
        kind: 'execute',
        command: '/tab models',
      },
      {
        id: 'tab:mcp',
        label: '/tab mcp',
        detail: 'Switch to mcp',
        completion: 'tab mcp',
        kind: 'execute',
        command: '/tab mcp',
      },
    ]);

    const allTabs = buildSettingsCommandCompletions('/tab ', baseCtx);
    expect(allTabs.find((i) => i.id === 'tab:general')?.detail).toBe('current tab');
    expect(allTabs.map((i) => i.command)).toEqual([
      '/tab general',
      '/tab tui',
      '/tab sidebars',
      '/tab models',
      '/tab voice',
      '/tab vault',
      '/tab mcp',
      '/tab shortcuts',
    ]);

    const voiceTab = buildSettingsCommandCompletions('/tab vo', baseCtx);
    expect(voiceTab).toEqual([
      {
        id: 'tab:voice',
        label: '/tab voice',
        detail: 'Switch to voice',
        completion: 'tab voice',
        kind: 'execute',
        command: '/tab voice',
      },
    ]);

    const vaultTab = buildSettingsCommandCompletions('/tab va', baseCtx);
    expect(vaultTab).toEqual([
      {
        id: 'tab:vault',
        label: '/tab vault',
        detail: 'Switch to vault',
        completion: 'tab vault',
        kind: 'execute',
        command: '/tab vault',
      },
    ]);
  });

  it('completes /theme, /scale, /font, /harness, and /install arguments', () => {
    const themes = buildSettingsCommandCompletions('theme dark', baseCtx);
    expect(themes.some((i) => i.command === '/theme dark-tui')).toBe(true);

    const midnight = buildSettingsCommandCompletions('theme mid', baseCtx);
    expect(midnight.map((i) => i.command)).toEqual(['/theme midnight-black']);

    const scales = buildSettingsCommandCompletions('scale res', baseCtx);
    expect(scales.map((i) => i.command)).toEqual(['/scale reset']);

    const fonts = buildSettingsCommandCompletions('font 14', baseCtx);
    expect(fonts.map((i) => i.command)).toEqual(['/font 14']);

    const harnesses = buildSettingsCommandCompletions('harness cl', baseCtx);
    expect(harnesses.map((i) => i.command)).toEqual(['/harness claude']);

    const acps = buildSettingsCommandCompletions('/acp ag', baseCtx);
    expect(acps[0]?.detail).toBe('Antigravity (default)');

    const installs = buildSettingsCommandCompletions('install cod', baseCtx);
    expect(installs[0]?.command).toBe('/install codex');
  });
});
