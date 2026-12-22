import {
  DEFAULT_UI_SCALE,
  formatUIScalePercent,
  MAX_FONT_SIZE,
  MIN_FONT_SIZE,
  UI_SCALE_PRESETS,
  UI_THEME_LABELS,
  UI_THEMES,
} from './prefs';
import type { AgentInfo, ManagedHarnessStatus, UITheme } from './types';

export type SettingsTab =
  | 'general'
  | 'tui'
  | 'sidebars'
  | 'models'
  | 'voice'
  | 'vault'
  | 'mcp'
  | 'shortcuts';

export const SETTINGS_TABS: readonly SettingsTab[] = [
  'general',
  'tui',
  'sidebars',
  'models',
  'voice',
  'vault',
  'mcp',
  'shortcuts',
] as const;

export interface SettingsCommandSuggestion {
  id: string;
  label: string;
  detail: string;
  completion: string;
  kind: 'prefix' | 'execute';
  command?: string;
}

export interface SettingsCommandContext {
  activeTab: SettingsTab;
  currentTheme: UITheme;
  currentScale: number;
  currentFontSize: number;
  defaultHarness?: string;
  agents: Pick<AgentInfo, 'id' | 'name' | 'available'>[];
  harnesses: Pick<ManagedHarnessStatus, 'id' | 'name' | 'installed'>[];
}

const FONT_SIZE_PRESETS = [11, 12, 13, 14, 15, 16, 18, 20].filter(
  (sz) => sz >= MIN_FONT_SIZE && sz <= MAX_FONT_SIZE,
);

const FALLBACK_HARNESSES: Pick<ManagedHarnessStatus, 'id' | 'name' | 'installed'>[] = [
  { id: 'agy', name: 'Antigravity', installed: false },
  { id: 'claude', name: 'Claude Code', installed: false },
  { id: 'codex', name: 'Codex', installed: false },
];

export function buildSettingsCommandCompletions(
  raw: string,
  ctx: SettingsCommandContext,
): SettingsCommandSuggestion[] {
  if (raw.includes('\n')) return [];
  const stripped = raw.trimStart().replace(/^\/+/, '');
  const spaceIdx = stripped.search(/\s/);

  if (spaceIdx >= 0) {
    const cmd = stripped.slice(0, spaceIdx).toLowerCase();
    const arg = stripped.slice(spaceIdx + 1).trim().toLowerCase();

    if (cmd === 'tab') {
      return SETTINGS_TABS.filter((t) => !arg || t.includes(arg)).map((t) => ({
        id: `tab:${t}`,
        label: `/tab ${t}`,
        detail: t === ctx.activeTab ? 'current tab' : `Switch to ${t}`,
        completion: `tab ${t}`,
        kind: 'execute',
        command: `/tab ${t}`,
      }));
    }

    if (cmd === 'theme') {
      return UI_THEMES.filter(
        (t) =>
          !arg ||
          t.toLowerCase().includes(arg) ||
          UI_THEME_LABELS[t].toLowerCase().includes(arg),
      ).map((t) => ({
        id: `theme:${t}`,
        label: `/theme ${t}`,
        detail: t === ctx.currentTheme ? `${UI_THEME_LABELS[t]} (current)` : UI_THEME_LABELS[t],
        completion: `theme ${t}`,
        kind: 'execute',
        command: `/theme ${t}`,
      }));
    }

    if (cmd === 'scale') {
      const items: SettingsCommandSuggestion[] = UI_SCALE_PRESETS.map((preset) => {
        const pct = Math.round(preset * 100);
        const formatted = formatUIScalePercent(preset);
        const isCurrent = Math.abs(ctx.currentScale - preset) < 0.01;
        return {
          id: `scale:${pct}`,
          label: `/scale ${pct}`,
          detail: isCurrent ? `${formatted} (current)` : `Set UI scale to ${formatted}`,
          completion: `scale ${pct}`,
          kind: 'execute',
          command: `/scale ${pct}`,
        };
      });
      items.push({
        id: 'scale:reset',
        label: '/scale reset',
        detail: `Reset UI scale to ${formatUIScalePercent(DEFAULT_UI_SCALE)}`,
        completion: 'scale reset',
        kind: 'execute',
        command: '/scale reset',
      });
      return items.filter(
        (item) =>
          !arg ||
          item.label.toLowerCase().includes(arg) ||
          item.detail.toLowerCase().includes(arg),
      );
    }

    if (cmd === 'font') {
      return FONT_SIZE_PRESETS.filter(
        (sz) => !arg || String(sz).includes(arg) || `${sz}px`.includes(arg),
      ).map((sz) => ({
        id: `font:${sz}`,
        label: `/font ${sz}`,
        detail: sz === ctx.currentFontSize ? `${sz}px (current)` : `Set font size to ${sz}px`,
        completion: `font ${sz}`,
        kind: 'execute',
        command: `/font ${sz}`,
      }));
    }

    if (cmd === 'harness' || cmd === 'acp') {
      return ctx.agents
        .filter(
          (a) =>
            !arg ||
            a.id.toLowerCase().includes(arg) ||
            a.name.toLowerCase().includes(arg),
        )
        .sort((a, b) => {
          if (!arg) return 0;
          const aStarts = a.id.toLowerCase().startsWith(arg) ? 0 : 1;
          const bStarts = b.id.toLowerCase().startsWith(arg) ? 0 : 1;
          return aStarts - bStarts;
        })
        .map((a) => ({
          id: `${cmd}:${a.id}`,
          label: `/${cmd} ${a.id}`,
          detail:
            a.id === ctx.defaultHarness
              ? `${a.name} (default)`
              : a.available
                ? a.name
                : `${a.name} (not installed)`,
          completion: `${cmd} ${a.id}`,
          kind: 'execute',
          command: `/${cmd} ${a.id}`,
        }));
    }

    if (cmd === 'install') {
      const list = ctx.harnesses.length > 0 ? ctx.harnesses : FALLBACK_HARNESSES;
      return list
        .filter(
          (h) =>
            !arg ||
            h.id.toLowerCase().includes(arg) ||
            h.name.toLowerCase().includes(arg),
        )
        .sort((a, b) => {
          if (!arg) return 0;
          const aStarts = a.id.toLowerCase().startsWith(arg) ? 0 : 1;
          const bStarts = b.id.toLowerCase().startsWith(arg) ? 0 : 1;
          return aStarts - bStarts;
        })
        .map((h) => ({
          id: `install:${h.id}`,
          label: `/install ${h.id}`,
          detail: h.installed ? `${h.name} (installed)` : h.name,
          completion: `install ${h.id}`,
          kind: 'execute',
          command: `/install ${h.id}`,
        }));
    }

    return [];
  }

  const q = stripped.toLowerCase();
  const harnessNames = ctx.agents.map((a) => a.id).join(', ') || 'agy, claude, codex';
  const base: SettingsCommandSuggestion[] = [
    {
      id: 'tab',
      label: '/tab <section>',
      detail: `Switch settings tab (${SETTINGS_TABS.join(', ')})`,
      completion: 'tab ',
      kind: 'prefix',
    },
    {
      id: 'theme',
      label: '/theme <name>',
      detail: `Change UI theme (${UI_THEMES.length} themes)`,
      completion: 'theme ',
      kind: 'prefix',
    },
    {
      id: 'scale',
      label: '/scale <percent>',
      detail: 'Set UI scale (e.g. 100, 125, reset)',
      completion: 'scale ',
      kind: 'prefix',
    },
    {
      id: 'font',
      label: '/font <px>',
      detail: `Set font size (${MIN_FONT_SIZE}–${MAX_FONT_SIZE}px)`,
      completion: 'font ',
      kind: 'prefix',
    },
    {
      id: 'harness',
      label: '/harness <provider>',
      detail: `Set default harness (${harnessNames})`,
      completion: 'harness ',
      kind: 'prefix',
    },
    {
      id: 'acp',
      label: '/acp <provider>',
      detail: 'Alias for /harness',
      completion: 'acp ',
      kind: 'prefix',
    },
    {
      id: 'discover',
      label: '/discover',
      detail: 'Discover models for installed harnesses',
      completion: 'discover',
      kind: 'execute',
      command: '/discover',
    },
    {
      id: 'refresh',
      label: '/refresh',
      detail: 'Refresh harness and model status',
      completion: 'refresh',
      kind: 'execute',
      command: '/refresh',
    },
    {
      id: 'install',
      label: '/install <harness>',
      detail: 'Install or configure a managed harness',
      completion: 'install ',
      kind: 'prefix',
    },
    {
      id: 'close',
      label: '/close',
      detail: 'Close Settings',
      completion: 'close',
      kind: 'execute',
      command: '/close',
    },
  ];

  if (!q) return base;

  const filtered = base.filter(
    (item) =>
      item.id.includes(q) ||
      item.label.toLowerCase().includes(q) ||
      item.detail.toLowerCase().includes(q),
  );
  return filtered.sort((a, b) => {
    const aStarts = a.id.startsWith(q) ? 0 : 1;
    const bStarts = b.id.startsWith(q) ? 0 : 1;
    return aStarts - bStarts;
  });
}
