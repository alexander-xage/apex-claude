import { formatLedgerId } from './apex';
import { harnessBadge } from './backend';
import {
  DEFAULT_FONT_SIZE,
  DEFAULT_UI_SCALE,
  formatUIScalePercent,
  MAX_FONT_SIZE,
  MAX_UI_SCALE,
  MIN_FONT_SIZE,
  MIN_UI_SCALE,
  UI_THEME_LABELS,
  UI_THEMES,
} from './prefs';
import type { ThreadsState } from './threads';
import type { AgentInfo, LedgerItem, UIPrefs, UITheme, Workspace } from './types';

export type PaletteCategory =
  | 'window'
  | 'tab'
  | 'nav'
  | 'workspace'
  | 'thread'
  | 'launch'
  | 'ledger'
  | 'theme'
  | 'font'
  | 'health';

export type PaletteAction =
  | { kind: 'focus-window'; windowId: string }
  | { kind: 'new-window' }
  | { kind: 'new-tab' }
  | { kind: 'next-screen' }
  | { kind: 'prev-screen' }
  | { kind: 'close-screen' }
  | { kind: 'focus-tab'; paneId: string; tabId: string }
  | { kind: 'open-settings'; tab?: string }
  | { kind: 'open-files' }
  | { kind: 'open-browser' }
  | { kind: 'open-vault' }
  | { kind: 'open-onboarding' }
  | { kind: 'toggle-voice' }
  | { kind: 'switch-workspace'; workspaceId: string }
  | { kind: 'launch-thread'; workspaceId: string; harness: string }
  | { kind: 'focus-thread'; threadId: string }
  | { kind: 'resume-thread'; threadId: string }
  | { kind: 'open-ledger'; repoPath: string; agent: string; itemId: number; label: string }
  | { kind: 'set-theme'; theme: UITheme }
  | { kind: 'adjust-font'; delta: number }
  | { kind: 'reset-font' }
  | { kind: 'adjust-scale'; direction: 1 | -1 }
  | { kind: 'set-scale'; scale: number }
  | { kind: 'reset-scale' }
  | { kind: 'open-health' };

export interface PaletteItem {
  id: string;
  category: PaletteCategory;
  badge: string;
  title: string;
  subtitle?: string;
  keywords?: string;
  active?: boolean;
  action: PaletteAction;
}

export interface PaletteLedgerEntry {
  repoPath: string;
  repoName: string;
  agent: string;
  item: LedgerItem;
}

export interface PaletteWindowEntry {
  id: string;
  title: string;
  kind?: string;
  active?: boolean;
}

export interface PaletteTabEntry {
  id: string;
  paneId: string;
  title: string;
  kind: string;
  active?: boolean;
}

export interface PaletteContext {
  workspaces: Workspace[];
  activeWorkspaceId: string;
  threads: ThreadsState;
  agents: AgentInfo[];
  ledgerEntries: PaletteLedgerEntry[];
  prefs: UIPrefs;
  windows?: PaletteWindowEntry[];
  tabs?: PaletteTabEntry[];
}

export interface FuzzyMatchResult {
  score: number;
  indices: number[];
}

export interface RankedPaletteItem {
  item: PaletteItem;
  score: number;
  titleIndices: number[];
}

export interface HighlightCharSpan {
  text: string;
  matched: boolean;
}

const SETTINGS_SUBTABS: ReadonlyArray<{
  tab: string;
  label: string;
  subtitle: string;
  keywords: string;
}> = [
  {
    tab: 'general',
    label: 'Settings: General',
    subtitle: 'Appearance, default harness, theme & font scale',
    keywords: 'settings general appearance theme font scale default harness preferences',
  },
  {
    tab: 'voice',
    label: 'Settings: Voice',
    subtitle: 'Voice dictation, Cmd+Space / Ctrl+Space push-to-talk & microphone setup',
    keywords: 'settings voice audio mic microphone dictation speech cmd space ctrl space',
  },
  {
    tab: 'vault',
    label: 'Settings: Vault',
    subtitle: 'Credential Vault, secrets, passwords & 2FA',
    keywords: 'settings vault credentials secrets passwords 2fa totp autofill',
  },
  {
    tab: 'harnesses',
    label: 'Settings: Harnesses',
    subtitle: 'Managed ACP harnesses (agy, claude, codex) & auth status',
    keywords: 'settings harnesses acp agy claude codex install auth providers',
  },
  {
    tab: 'models',
    label: 'Settings: Models',
    subtitle: 'Model catalog, defaults & reasoning effort levels',
    keywords: 'settings models llm effort catalog discovery accounts',
  },
  {
    tab: 'mcp',
    label: 'Settings: MCP',
    subtitle: 'Model Context Protocol servers & tool integrations',
    keywords: 'settings mcp servers tools integrations protocol',
  },
  {
    tab: 'browser',
    label: 'Settings: Browser',
    subtitle: 'Built-in browser settings, permissions & Vault autofill',
    keywords: 'settings browser web chromium mozilla autofill',
  },
  {
    tab: 'environments',
    label: 'Settings: Environments',
    subtitle: 'WSL, Tart, VM, remote & OS sandbox environments',
    keywords: 'settings environments env wsl tart vm remote sandbox',
  },
];

function isWordBoundary(text: string, index: number): boolean {
  if (index === 0) return true;
  const prev = text[index - 1];
  return (
    prev === ' ' ||
    prev === '-' ||
    prev === '_' ||
    prev === '/' ||
    prev === ':' ||
    prev === '.' ||
    prev === '(' ||
    prev === '['
  );
}

/**
 * Case-insensitive fuzzy subsequence matcher with bonuses for exact, prefix,
 * word-boundary, and contiguous character matches.
 */
export function fuzzyMatch(query: string, target: string): FuzzyMatchResult | null {
  const q = query.trim().toLowerCase();
  if (!q) {
    return { score: 0, indices: [] };
  }
  const t = target.toLowerCase();
  if (q.length > t.length) {
    return null;
  }

  // Prefer contiguous substring matches when available for clean visual spans.
  const directIdx = t.indexOf(q);
  if (directIdx >= 0) {
    const indices: number[] = [];
    for (let i = 0; i < q.length; i++) {
      indices.push(directIdx + i);
    }
    let score = 200 + q.length * 14 - directIdx * 2 - (t.length - q.length) * 0.25;
    if (directIdx === 0) score += 80;
    if (isWordBoundary(target, directIdx)) score += 30;
    if (t === q) score += 120;
    return { score, indices };
  }

  const indices: number[] = [];
  let qi = 0;
  let score = 0;
  let prevMatch = -2;

  for (let ti = 0; ti < t.length && qi < q.length; ti++) {
    if (t[ti] === q[qi]) {
      indices.push(ti);
      score += 10;
      if (ti === prevMatch + 1) {
        score += 18;
      } else if (prevMatch >= 0) {
        score -= Math.min(8, ti - prevMatch - 1);
      }
      if (isWordBoundary(target, ti)) {
        score += 16;
      }
      if (ti === 0) {
        score += 20;
      }
      prevMatch = ti;
      qi++;
    }
  }

  if (qi < q.length) {
    return null;
  }

  score -= (t.length - q.length) * 0.2;
  return { score, indices };
}

/**
 * Splits `text` into plain-text spans according to matched character indices.
 * Zero HTML — rendered via Svelte `{#each}`.
 */
export function splitMatchedIndices(text: string, indices: number[]): HighlightCharSpan[] {
  if (!text) return [];
  if (indices.length === 0) {
    return [{ text, matched: false }];
  }
  const matchedSet = new Set(indices);
  const spans: HighlightCharSpan[] = [];
  let buf = '';
  let curMatched = matchedSet.has(0);

  for (let i = 0; i < text.length; i++) {
    const m = matchedSet.has(i);
    if (m !== curMatched) {
      if (buf) spans.push({ text: buf, matched: curMatched });
      buf = text[i];
      curMatched = m;
    } else {
      buf += text[i];
    }
  }
  if (buf) {
    spans.push({ text: buf, matched: curMatched });
  }
  return spans;
}

/**
 * Computes the inline ghost autofill suffix for the quick-jump console input.
 * - Direct prefix match (`"sett"`, `"Settings"`) -> `"ings"`
 * - Exact match (`"Settings"`, `"Settings"`) -> `""`
 * - Fuzzy / non-prefix match (`"stt"`, `"Open Settings"`) -> `" → Open Settings"`
 */
export function computeAutofillHint(query: string, topTitle: string): string {
  const trimmed = query.trim();
  if (!trimmed || !topTitle) return '';

  const lowerTitle = topTitle.toLowerCase();
  const lowerTrimmed = trimmed.toLowerCase();
  if (lowerTitle === lowerTrimmed) {
    return '';
  }

  // Only emit direct suffix completion when query has no leading whitespace and
  // is a true prefix of topTitle so monospace inline overlay aligns character-for-character.
  if (query === query.trimStart() && lowerTitle.startsWith(query.toLowerCase())) {
    return topTitle.slice(query.length);
  }

  return ` → ${topTitle}`;
}

export function buildPaletteItems(ctx: PaletteContext): PaletteItem[] {
  const items: PaletteItem[] = [];
  const activeWs =
    ctx.workspaces.find((w) => w.id === ctx.activeWorkspaceId) ?? ctx.workspaces[0] ?? null;

  // 1. Open Windows (jump directly by window title)
  for (const win of ctx.windows ?? []) {
    const kindLabel = win.kind ? ` · ${win.kind}` : '';
    items.push({
      id: `window:${win.id}`,
      category: 'window',
      badge: 'WINDOW',
      title: win.title,
      subtitle: `${win.active ? 'Current window' : 'Jump to window'}${kindLabel}`,
      keywords: `window focus jump switch ${win.title} ${win.id} ${win.kind ?? ''}`,
      active: win.active,
      action: { kind: 'focus-window', windowId: win.id },
    });
  }

  // 2. Open Pane Subtabs & Threads (jump directly by title)
  for (const tab of ctx.tabs ?? []) {
    items.push({
      id: `tab:${tab.paneId}:${tab.id}`,
      category: 'tab',
      badge: tab.kind === 'thread' || tab.kind === 'launcher' ? 'PANE' : 'SUBTAB',
      title: tab.title,
      subtitle: `Jump to ${tab.kind} in ${tab.paneId}${tab.active ? ' · active' : ''}`,
      keywords: `tab subtab pane screen jump focus switch ${tab.title} ${tab.kind} ${tab.paneId}`,
      active: tab.active,
      action: { kind: 'focus-tab', paneId: tab.paneId, tabId: tab.id },
    });
  }

  // 3. Quick Navigation & Top-Level App Destinations
  items.push({
    id: 'nav:settings',
    category: 'nav',
    badge: 'SET',
    title: 'Settings',
    subtitle: 'Open Settings window (General, Voice, Vault, Harnesses, Models, MCP, Browser)',
    keywords: 'open settings preferences config options window',
    action: { kind: 'open-settings' },
  });
  items.push({
    id: 'nav:new-tab',
    category: 'nav',
    badge: 'SCR',
    title: 'New Screen',
    subtitle: 'Open a new Screen (Cmd/Ctrl+T)',
    keywords: 'new screen new tab open launcher create screen tab',
    action: { kind: 'new-tab' },
  });
  items.push({
    id: 'nav:next-screen',
    category: 'nav',
    badge: 'SCR',
    title: 'Next Screen',
    subtitle: 'Switch to the next Screen (Ctrl+Tab)',
    keywords: 'next screen cycle switch screen tab',
    action: { kind: 'next-screen' },
  });
  items.push({
    id: 'nav:prev-screen',
    category: 'nav',
    badge: 'SCR',
    title: 'Previous Screen',
    subtitle: 'Switch to the previous Screen (Ctrl+Shift+Tab)',
    keywords: 'previous prev screen cycle switch screen tab',
    action: { kind: 'prev-screen' },
  });
  items.push({
    id: 'nav:close-screen',
    category: 'nav',
    badge: 'SCR',
    title: 'Close Screen',
    subtitle: 'Close the active Screen',
    keywords: 'close screen remove screen tab',
    action: { kind: 'close-screen' },
  });
  items.push({
    id: 'nav:new-window',
    category: 'window',
    badge: 'WIN',
    title: 'New Window',
    subtitle: 'Open a new external window (Cmd/Ctrl+Shift+T)',
    keywords: 'new window open external secondary spawn window',
    action: { kind: 'new-window' },
  });
  items.push({
    id: 'nav:files',
    category: 'nav',
    badge: 'FILES',
    title: 'Files',
    subtitle: 'Open File Browser subtab in active pane',
    keywords: 'files file browser explorer directory folder open files subtab',
    action: { kind: 'open-files' },
  });
  items.push({
    id: 'nav:browser',
    category: 'nav',
    badge: 'WEB',
    title: 'Browser',
    subtitle: 'Open built-in Browser subtab in active pane',
    keywords: 'browser web url open browser subtab',
    action: { kind: 'open-browser' },
  });
  items.push({
    id: 'nav:vault',
    category: 'nav',
    badge: 'VAULT',
    title: 'Vault',
    subtitle: 'Open Credential Vault in Settings window (secrets, passwords, 2FA)',
    keywords: 'vault credentials secrets passwords 2fa totp open vault',
    action: { kind: 'open-vault' },
  });
  items.push({
    id: 'nav:voice',
    category: 'nav',
    badge: 'VOICE',
    title: 'Voice Mode',
    subtitle: 'Toggle voice dictation (Cmd+Space / Ctrl+Space push-to-talk)',
    keywords: 'voice mode mic microphone dictation speech push to talk cmd space ctrl space toggle voice',
    action: { kind: 'toggle-voice' },
  });
  items.push({
    id: 'nav:onboarding',
    category: 'nav',
    badge: 'INIT',
    title: 'Onboarding',
    subtitle: 'Open Guided Project Onboarding wizard',
    keywords: 'onboarding onboard wizard setup new project clone init',
    action: { kind: 'open-onboarding' },
  });

  // Settings sub-tabs for direct deep-jumping
  for (const st of SETTINGS_SUBTABS) {
    items.push({
      id: `nav:settings:${st.tab}`,
      category: 'nav',
      badge: 'SET',
      title: st.label,
      subtitle: st.subtitle,
      keywords: st.keywords,
      action: { kind: 'open-settings', tab: st.tab },
    });
  }

  // 4. Harness Health & Appearance view
  items.push({
    id: 'health:open',
    category: 'health',
    badge: 'HEALTH',
    title: 'Open Harness Health & Appearance',
    subtitle: 'Check agy, claude, codex status · theme & font settings',
    keywords: 'harness health status auth appearance version',
    action: { kind: 'open-health' },
  });

  // 5. Focus / Resume threads
  for (const tid of ctx.threads.order) {
    const rec = ctx.threads.byId[tid];
    if (!rec) continue;
    const badge = harnessBadge(rec.info.harness, ctx.agents);
    const state = rec.session.runState;
    const isStopped = state === 'stopped' || state === 'error';

    if (isStopped) {
      items.push({
        id: `thread:resume:${tid}`,
        category: 'thread',
        badge: 'RESUME',
        title: `Resume thread: ${rec.info.title}`,
        subtitle: `[${badge}] ${tid} · ${state} · preserves scrollback`,
        keywords: `resume thread ${rec.info.title} ${tid} ${rec.info.harness} ${badge} ${state}`,
        action: { kind: 'resume-thread', threadId: tid },
      });
    }

    items.push({
      id: `thread:focus:${tid}`,
      category: 'thread',
      badge: 'THREAD',
      title: `Focus thread: ${rec.info.title}`,
      subtitle: `[${badge}] ${tid} · ${state}`,
      keywords: `focus switch thread ${rec.info.title} ${tid} ${rec.info.harness} ${badge} ${state}`,
      action: { kind: 'focus-thread', threadId: tid },
    });
  }

  // 6. Launch new thread in active workspace
  if (activeWs) {
    const harnessList: Array<{ id: string; name: string; badge: string; available: boolean }> =
      ctx.agents.length > 0
        ? ctx.agents
        : [
            { id: 'agy', name: 'Antigravity', badge: 'AGY', available: true },
            { id: 'claude', name: 'Claude', badge: 'CLD', available: true },
            { id: 'codex', name: 'Codex', badge: 'CDX', available: true },
          ];
    for (const agent of harnessList) {
      items.push({
        id: `launch:${activeWs.id}:${agent.id}`,
        category: 'launch',
        badge: 'NEW',
        title: `New ${agent.name} thread`,
        subtitle: `${activeWs.name} · [${agent.badge}]${agent.available ? '' : ' (unavailable)'}`,
        keywords: `launch new start thread ${agent.id} ${agent.name} ${agent.badge} ${activeWs.name}`,
        action: { kind: 'launch-thread', workspaceId: activeWs.id, harness: agent.id },
      });
    }
  }

  // 7. Switch workspace
  for (const ws of ctx.workspaces) {
    const isCurrent = ws.id === ctx.activeWorkspaceId;
    items.push({
      id: `workspace:${ws.id}`,
      category: 'workspace',
      badge: 'WS',
      title: `Switch workspace: ${ws.name}`,
      subtitle: `${ws.roots[0] ?? ''}${isCurrent ? ' · current' : ''}`,
      keywords: `workspace switch ${ws.name} ${ws.roots.join(' ')}`,
      active: isCurrent,
      action: { kind: 'switch-workspace', workspaceId: ws.id },
    });
  }

  // 8. Open ledger item
  for (const entry of ctx.ledgerEntries) {
    const num = formatLedgerId(entry.item.id);
    const label = `#${num} ${entry.item.title}`;
    items.push({
      id: `ledger:${entry.repoPath}:${entry.agent}:${entry.item.id}`,
      category: 'ledger',
      badge: 'LDG',
      title: `Open ledger #${num}: ${entry.item.title}`,
      subtitle: `${entry.repoName} · ${entry.agent} · ${entry.item.status}`,
      keywords: `ledger item open #${num} ${entry.item.id} ${entry.item.title} ${entry.agent} ${entry.item.status}`,
      action: {
        kind: 'open-ledger',
        repoPath: entry.repoPath,
        agent: entry.agent,
        itemId: entry.item.id,
        label,
      },
    });
  }

  // 9. Toggle / select theme
  for (const theme of UI_THEMES) {
    const isCurrent = ctx.prefs.theme === theme;
    items.push({
      id: `theme:${theme}`,
      category: 'theme',
      badge: 'THEME',
      title: `Theme: ${UI_THEME_LABELS[theme]}`,
      subtitle: `${theme}${isCurrent ? ' · active' : ''}`,
      keywords: `theme appearance color toggle ${theme} ${UI_THEME_LABELS[theme]}`,
      active: isCurrent,
      action: { kind: 'set-theme', theme },
    });
  }

  // 10. Adjust font size
  items.push({
    id: 'font:increase',
    category: 'font',
    badge: 'FONT',
    title: 'Font size: Increase (+1px)',
    subtitle: `Current ${ctx.prefs.fontSize}px (max ${MAX_FONT_SIZE}px)`,
    keywords: 'font size zoom larger bigger increase monospace +',
    action: { kind: 'adjust-font', delta: 1 },
  });
  items.push({
    id: 'font:decrease',
    category: 'font',
    badge: 'FONT',
    title: 'Font size: Decrease (-1px)',
    subtitle: `Current ${ctx.prefs.fontSize}px (min ${MIN_FONT_SIZE}px)`,
    keywords: 'font size zoom smaller decrease monospace -',
    action: { kind: 'adjust-font', delta: -1 },
  });
  items.push({
    id: 'font:reset',
    category: 'font',
    badge: 'FONT',
    title: `Font size: Reset (${DEFAULT_FONT_SIZE}px)`,
    subtitle: `Current ${ctx.prefs.fontSize}px`,
    keywords: 'font size reset default 13px',
    action: { kind: 'reset-font' },
  });

  // 11. Adjust UI scale (4K / HiDPI native WebView zoom)
  const scalePct = formatUIScalePercent(ctx.prefs.uiScale);
  items.push({
    id: 'scale:in',
    category: 'font',
    badge: 'ZOOM',
    title: 'UI scale: Zoom In (Cmd/Ctrl+=)',
    subtitle: `Current ${scalePct} (max ${formatUIScalePercent(MAX_UI_SCALE)})`,
    keywords: 'ui scale zoom in larger 4k hidpi dpi +',
    action: { kind: 'adjust-scale', direction: 1 },
  });
  items.push({
    id: 'scale:out',
    category: 'font',
    badge: 'ZOOM',
    title: 'UI scale: Zoom Out (Cmd/Ctrl+-)',
    subtitle: `Current ${scalePct} (min ${formatUIScalePercent(MIN_UI_SCALE)})`,
    keywords: 'ui scale zoom out smaller 4k hidpi dpi -',
    action: { kind: 'adjust-scale', direction: -1 },
  });
  items.push({
    id: 'scale:reset',
    category: 'font',
    badge: 'ZOOM',
    title: `UI scale: Reset (${formatUIScalePercent(DEFAULT_UI_SCALE)})`,
    subtitle: `Current ${scalePct}`,
    keywords: 'ui scale zoom reset 100% default 0',
    action: { kind: 'reset-scale' },
  });
  for (const preset of [1.5, 2] as const) {
    const label = formatUIScalePercent(preset);
    items.push({
      id: `scale:${preset}`,
      category: 'font',
      badge: 'ZOOM',
      title: `UI scale: ${label} (4K / HiDPI)`,
      subtitle: `Current ${scalePct}`,
      keywords: `ui scale zoom 4k hidpi ${label}`,
      active: Math.abs(ctx.prefs.uiScale - preset) < 0.01,
      action: { kind: 'set-scale', scale: preset },
    });
  }

  return items;
}

export function filterPaletteItems(items: PaletteItem[], query: string): RankedPaletteItem[] {
  const trimmed = query.trim();
  if (!trimmed) {
    return items.map((item) => ({ item, score: 0, titleIndices: [] }));
  }

  const ranked: Array<RankedPaletteItem & { order: number }> = [];

  for (let idx = 0; idx < items.length; idx++) {
    const item = items[idx];
    const titleMatch = fuzzyMatch(trimmed, item.title);
    const subMatch = item.subtitle ? fuzzyMatch(trimmed, item.subtitle) : null;
    const kwMatch = item.keywords ? fuzzyMatch(trimmed, item.keywords) : null;
    const badgeMatch = fuzzyMatch(trimmed, item.badge);

    let bestScore = Number.NEGATIVE_INFINITY;
    if (titleMatch) bestScore = Math.max(bestScore, titleMatch.score + 40);
    if (subMatch) bestScore = Math.max(bestScore, subMatch.score);
    if (kwMatch) bestScore = Math.max(bestScore, kwMatch.score - 10);
    if (badgeMatch) bestScore = Math.max(bestScore, badgeMatch.score + 10);

    if (bestScore > Number.NEGATIVE_INFINITY) {
      ranked.push({
        item,
        score: bestScore,
        titleIndices: titleMatch ? titleMatch.indices : [],
        order: idx,
      });
    }
  }

  ranked.sort((a, b) => {
    if (b.score !== a.score) return b.score - a.score;
    return a.order - b.order;
  });

  return ranked.map(({ item, score, titleIndices }) => ({ item, score, titleIndices }));
}

export function stepPaletteIndex(current: number, length: number, delta: 1 | -1): number {
  if (length <= 0) return -1;
  if (current < 0 || current >= length) {
    return delta === 1 ? 0 : length - 1;
  }
  return (current + delta + length) % length;
}
