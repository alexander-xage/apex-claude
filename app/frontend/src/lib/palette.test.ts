import { describe, expect, it } from 'vitest';
import {
  buildPaletteItems,
  computeAutofillHint,
  filterPaletteItems,
  fuzzyMatch,
  splitMatchedIndices,
  stepPaletteIndex,
  type PaletteContext,
} from './palette';
import { createInitialSessionState } from './stream';
import type { ThreadsState } from './threads';
import type { AgentInfo, Workspace } from './types';

function makeContext(): PaletteContext {
  const workspaces: Workspace[] = [
    {
      id: 'w1',
      name: 'apex-claude',
      roots: ['/work/apex-claude'],
      kind: 'single-repo',
      pinned: true,
      repos: [{ path: '/work/apex-claude', name: 'apex-claude', branch: 'feat/apexcode' }],
    },
    {
      id: 'w2',
      name: 'docs-site',
      roots: ['/work/docs'],
      kind: 'directory',
      pinned: false,
      repos: [],
    },
  ];
  const agents: AgentInfo[] = [
    { id: 'agy', name: 'Antigravity', badge: 'AGY', available: true },
    { id: 'claude', name: 'Claude', badge: 'CLD', available: true },
    { id: 'codex', name: 'Codex', badge: 'CDX', available: false },
    { id: 'gemini', name: 'Gemini', badge: 'GEM', available: true },
  ];
  const threads: ThreadsState = {
    rosterVersion: 1,
    order: ['t1', 't2'],
    byId: {
      t1: {
        info: {
          threadId: 't1',
          title: 'Orchestrator',
          workspaceId: 'w1',
          harness: 'agy',
          cwd: '/work/apex-claude',
          branch: 'feat/apexcode',
          state: 'stopped',
          sessionId: '',
          model: '',
          error: '',
          createdAt: '2026-12-09T00:00:00Z',
        },
        session: { ...createInitialSessionState(), runState: 'stopped', harness: 'agy' },
        hydrated: true,
        seenInRoster: true,
        bufferedEvents: [],
        unread: false,
        unreadA2A: false,
        unreadA2ACount: 0,
      },
      t2: {
        info: {
          threadId: 't2',
          title: 'Worker Frontend',
          workspaceId: 'w1',
          harness: 'claude',
          cwd: '/work/apex-claude',
          branch: 'feat/apexcode',
          state: 'idle',
          sessionId: 'sess-2',
          model: 'sonnet',
          error: '',
          createdAt: '2026-12-09T00:01:00Z',
        },
        session: { ...createInitialSessionState(), runState: 'idle', harness: 'claude' },
        hydrated: true,
        seenInRoster: true,
        bufferedEvents: [],
        unread: false,
        unreadA2A: false,
        unreadA2ACount: 0,
      },
    },
  };

  return {
    workspaces,
    activeWorkspaceId: 'w1',
    threads,
    agents,
    ledgerEntries: [
      {
        repoPath: '/work/apex-claude',
        repoName: 'apex-claude',
        agent: 'main',
        item: {
          id: 7,
          title: 'CP6 Persistence & Resume',
          kind: 'task',
          status: 'in-progress',
          created: '2026-12-09',
        },
      },
    ],
    prefs: { theme: 'dark-tui', fontSize: 13, uiScale: 1 },
  };
}

describe('fuzzyMatch & splitMatchedIndices', () => {
  it('ranks contiguous prefix matches ahead of loose subsequence matches', () => {
    const prefix = fuzzyMatch('res', 'Resume thread: Orchestrator');
    const subseq = fuzzyMatch('res', 'Switch workspace: research-docs');
    expect(prefix).not.toBeNull();
    expect(subseq).not.toBeNull();
    expect((prefix?.score ?? 0)).toBeGreaterThan(subseq?.score ?? 0);
    expect(fuzzyMatch('zzz', 'Resume thread')).toBeNull();
  });

  it('splits character highlight spans deterministically with zero HTML', () => {
    const m = fuzzyMatch('hc', 'High Contrast');
    expect(m).not.toBeNull();
    const spans = splitMatchedIndices('High Contrast', m!.indices);
    expect(spans.map((s) => s.text).join('')).toBe('High Contrast');
    expect(spans.filter((s) => s.matched).map((s) => s.text.toLowerCase()).join('')).toBe('hc');
  });
});

describe('buildPaletteItems & filterPaletteItems', () => {
  it('includes workspace, launch, ledger, focus/resume thread, themes, font size, and health commands', () => {
    const items = buildPaletteItems(makeContext());
    const actionKinds = new Set(items.map((item) => item.action.kind));

    expect(actionKinds.has('switch-workspace')).toBe(true);
    expect(actionKinds.has('launch-thread')).toBe(true);
    expect(actionKinds.has('open-ledger')).toBe(true);
    expect(actionKinds.has('focus-thread')).toBe(true);
    expect(actionKinds.has('resume-thread')).toBe(true);
    expect(actionKinds.has('set-theme')).toBe(true);
    expect(actionKinds.has('adjust-font')).toBe(true);
    expect(actionKinds.has('reset-font')).toBe(true);
    expect(actionKinds.has('open-health')).toBe(true);

    // Stopped thread t1 gets a resume action; idle thread t2 only gets focus.
    expect(items.some((i) => i.action.kind === 'resume-thread' && i.action.threadId === 't1')).toBe(
      true,
    );
    expect(items.some((i) => i.action.kind === 'resume-thread' && i.action.threadId === 't2')).toBe(
      false,
    );

    // All themes exist and current theme is marked active.
    const themeItems = items.filter((i) => i.action.kind === 'set-theme');
    expect(themeItems).toHaveLength(9);
    expect(themeItems.find((i) => i.id === 'theme:dark-tui')?.active).toBe(true);
    expect(themeItems.some((i) => i.id === 'theme:midnight-black')).toBe(true);
  });

  it('filters and ranks commands cleanly by fuzzy query and wraps keyboard stepping', () => {
    const items = buildPaletteItems(makeContext());

    const healthHits = filterPaletteItems(items, 'health');
    expect(healthHits[0]?.item.action).toEqual({ kind: 'open-health' });

    const ledgerHits = filterPaletteItems(items, '007');
    expect(ledgerHits[0]?.item.action).toMatchObject({ kind: 'open-ledger', itemId: 7 });

    const themeHits = filterPaletteItems(items, 'high contrast');
    expect(themeHits[0]?.item.action).toEqual({ kind: 'set-theme', theme: 'high-contrast' });

    const resumeHits = filterPaletteItems(items, 'resume orch');
    expect(resumeHits[0]?.item.action).toEqual({ kind: 'resume-thread', threadId: 't1' });

    expect(stepPaletteIndex(0, 4, -1)).toBe(3);
    expect(stepPaletteIndex(3, 4, 1)).toBe(0);
    expect(stepPaletteIndex(0, 0, 1)).toBe(-1);
  });

  it('populates and top-ranks quick-jump destinations (windows, tabs, settings, files, voice, vault, browser)', () => {
    const ctx: PaletteContext = {
      ...makeContext(),
      windows: [
        { id: 'main', title: 'ApexCode Main', kind: 'main', active: true },
        { id: 'win-2', title: 'Backend Logs', kind: 'secondary' },
      ],
      tabs: [
        { id: 'tab-1', paneId: 'pane-1', title: 'Files: frontend', kind: 'files', active: true },
        { id: 'tab-2', paneId: 'pane-2', title: 'Release Notes', kind: 'browser' },
      ],
    };
    const items = buildPaletteItems(ctx);

    expect(filterPaletteItems(items, 'settings')[0]?.item.action).toEqual({
      kind: 'open-settings',
    });
    expect(filterPaletteItems(items, 'settings voice')[0]?.item.action).toEqual({
      kind: 'open-settings',
      tab: 'voice',
    });
    expect(filterPaletteItems(items, 'settings mcp')[0]?.item.action).toEqual({
      kind: 'open-settings',
      tab: 'mcp',
    });
    expect(filterPaletteItems(items, 'new tab')[0]?.item.action).toEqual({ kind: 'new-tab' });
    expect(filterPaletteItems(items, 'new window')[0]?.item.action).toEqual({ kind: 'new-window' });
    expect(filterPaletteItems(items, 'backend logs')[0]?.item.action).toEqual({
      kind: 'focus-window',
      windowId: 'win-2',
    });
    expect(filterPaletteItems(items, 'release notes')[0]?.item.action).toEqual({
      kind: 'focus-tab',
      paneId: 'pane-2',
      tabId: 'tab-2',
    });
    expect(filterPaletteItems(items, 'voice')[0]?.item.action).toEqual({ kind: 'toggle-voice' });
    expect(filterPaletteItems(items, 'vault')[0]?.item.action).toEqual({ kind: 'open-vault' });
    expect(filterPaletteItems(items, 'files')[0]?.item.action).toEqual({ kind: 'open-files' });
    expect(filterPaletteItems(items, 'browser')[0]?.item.action).toEqual({ kind: 'open-browser' });
    expect(filterPaletteItems(items, 'onboarding')[0]?.item.action).toEqual({
      kind: 'open-onboarding',
    });
  });
});

describe('computeAutofillHint', () => {
  it('returns direct ghost suffix on prefix matches and arrow smart hint on fuzzy matches', () => {
    expect(computeAutofillHint('', 'Settings')).toBe('');
    expect(computeAutofillHint('   ', 'Settings')).toBe('');
    expect(computeAutofillHint('sett', '')).toBe('');
    expect(computeAutofillHint('sett', 'Settings')).toBe('ings');
    expect(computeAutofillHint('SETT', 'Settings')).toBe('ings');
    expect(computeAutofillHint('Settings', 'Settings')).toBe('');
    expect(computeAutofillHint('stt', 'Open Settings')).toBe(' → Open Settings');
    expect(computeAutofillHint('logs', 'Backend Logs')).toBe(' → Backend Logs');
  });
});
