import { describe, expect, it } from 'vitest';
import {
  apexEventMatches,
  canMergeWorker,
  defaultMergeMessage,
  filterLedgerItems,
  filterSkills,
  filterWorkers,
  formatCloseReason,
  formatLedgerId,
  isApexAgentSkill,
  isConventionalCommitMessage,
  parseSkillCsv,
  parseWorkerItemRef,
  resolveSelectedAgent,
  resolveSelectedRepoPath,
} from './apex';
import type { AgentLedger, LedgerItem, SkillSummary, WorkerInfo, Workspace } from './types';

function makeWorker(overrides: Partial<WorkerInfo> = {}): WorkerInfo {
  return {
    id: '001',
    slug: 'auth-fix',
    state: 'active',
    branch: 'worker/001-auth-fix',
    base: 'feat/apexcode',
    baseSha: 'abc123',
    skills: [],
    created: '2026-12-09T00:00:00Z',
    external: false,
    worktreePath: '/repo/.apex/workers/001',
    worktreeState: 'ok',
    head: 'def456',
    dirty: 0,
    ahead: 2,
    behind: 0,
    ...overrides,
  };
}

describe('apex drawer & inspector helpers', () => {
  it('resolves selected repo path across single-repo, multi-repo, and plain directory workspaces', () => {
    const multi: Workspace = {
      id: 'w1',
      name: 'stack',
      roots: ['/work/api', '/work/web'],
      kind: 'multi-repo',
      pinned: false,
      repos: [
        { path: '/work/api', name: 'api', branch: 'main' },
        { path: '/work/web', name: 'web', branch: 'main' },
      ],
    };
    const dir: Workspace = {
      id: 'w2',
      name: 'notes',
      roots: ['/tmp/notes'],
      kind: 'directory',
      pinned: false,
      repos: [],
    };

    expect(resolveSelectedRepoPath(null, '')).toBe('');
    expect(resolveSelectedRepoPath(multi, '')).toBe('/work/api');
    expect(resolveSelectedRepoPath(multi, '/work/web')).toBe('/work/web');
    expect(resolveSelectedRepoPath(multi, '/other')).toBe('/work/api');
    expect(resolveSelectedRepoPath(dir, '')).toBe('/tmp/notes');
  });

  it('prefers healthy agents when picking default ledger agent', () => {
    const agents: AgentLedger[] = [
      {
        agent: 'broken',
        layout: 'apex',
        dir: '',
        perTicket: false,
        concurrent: false,
        ticket: '',
        counts: { open: 0, inProgress: 0, closed: 0 },
        error: 'split ledger',
      },
      {
        agent: 'main',
        layout: 'apex',
        dir: '/repo/.apex/ledger/main',
        perTicket: false,
        concurrent: false,
        ticket: '',
        counts: { open: 1, inProgress: 1, closed: 0 },
      },
    ];
    expect(resolveSelectedAgent([], '')).toBe('');
    expect(resolveSelectedAgent(agents, '')).toBe('main');
    expect(resolveSelectedAgent(agents, 'broken')).toBe('broken');
  });

  it('formats ledger IDs and close reasons without double-prefixing', () => {
    expect(formatLedgerId(5)).toBe('005');
    expect(formatLedgerId(1234)).toBe('1234');
    expect(formatCloseReason('done', 'merged in abc')).toBe('done: merged in abc');
    expect(formatCloseReason('dropped', 'superseded')).toBe('dropped: superseded');
    expect(formatCloseReason('done', 'done: already prefixed')).toBe('done: already prefixed');
    expect(formatCloseReason('done', '   ')).toBe('');
  });

  it('validates Conventional Commits merge messages and generates clean defaults', () => {
    expect(isConventionalCommitMessage('feat(app): add CP4 drawers')).toBe(true);
    expect(isConventionalCommitMessage('fix!: handle conflict')).toBe(true);
    expect(isConventionalCommitMessage('Merge worker 001')).toBe(false);
    expect(isConventionalCommitMessage('feat:')).toBe(false);

    const w = makeWorker();
    expect(isConventionalCommitMessage(defaultMergeMessage(w, true))).toBe(true);
    expect(defaultMergeMessage(w, false)).toBe('Merge worker 001 (auth-fix) into feat/apexcode');
  });

  it('enforces worker merge eligibility rules', () => {
    expect(canMergeWorker(makeWorker())).toEqual({ allowed: true });
    expect(canMergeWorker(makeWorker({ state: 'merged' })).allowed).toBe(false);
    expect(canMergeWorker(makeWorker({ state: 'removed' })).allowed).toBe(false);
    expect(canMergeWorker(makeWorker({ dirty: 1 })).allowed).toBe(false);
    expect(canMergeWorker(makeWorker({ ahead: 0 })).allowed).toBe(false);
    expect(canMergeWorker(makeWorker({ worktreeState: 'drift' })).allowed).toBe(false);
    expect(canMergeWorker(makeWorker({ liveError: 'git status failed' })).allowed).toBe(false);
    expect(
      canMergeWorker(makeWorker({ external: true, worktreeState: 'branch', ahead: 1 })).allowed,
    ).toBe(true);
  });

  it('parses worker linked ledger item refs', () => {
    expect(parseWorkerItemRef('005', 'main')).toEqual({ agent: 'main', itemId: 5 });
    expect(parseWorkerItemRef('orchestrator/12', 'main')).toEqual({
      agent: 'orchestrator',
      itemId: 12,
    });
    expect(parseWorkerItemRef('005', '')).toBeNull();
    expect(parseWorkerItemRef('bad/ref', 'main')).toBeNull();
    expect(parseWorkerItemRef(undefined, 'main')).toBeNull();
  });

  it('filters ledger items, workers, skills, and matches apex:changed events', () => {
    const items: LedgerItem[] = [
      { id: 1, title: 'Active task', kind: 'task', status: 'in-progress', created: '2026-12-01' },
      { id: 2, title: 'Open followup', kind: 'followup', status: 'open', created: '2026-12-02' },
      { id: 3, title: 'Old item', kind: 'task', status: 'closed', created: '2026-12-03' },
    ];
    expect(filterLedgerItems(items, { showClosed: false }).map((i) => i.id)).toEqual([1, 2]);
    expect(filterLedgerItems(items, { showClosed: true }).map((i) => i.id)).toEqual([1, 2, 3]);
    expect(filterLedgerItems(items, { showClosed: true, query: '002' }).map((i) => i.id)).toEqual([
      2,
    ]);

    const workers = [makeWorker({ id: '001', state: 'active' }), makeWorker({ id: '002', state: 'removed' })];
    expect(filterWorkers(workers, false).map((w) => w.id)).toEqual(['001']);
    expect(filterWorkers(workers, true).map((w) => w.id)).toEqual(['001', '002']);

    const skills: SkillSummary[] = [
      {
        name: 'go-dev',
        ref: 'go-dev',
        description: 'Go',
        kind: 'worker-skill',
        tier: 'standard',
        tags: [],
        triggers: [],
        inputs: [],
        outputs: [],
        verify: [],
        requires: [],
        path: '',
        source: 'repo',
        domain: '',
        shadows: [],
        issues: [],
      },
      {
        name: 'audit',
        ref: 'audit',
        description: 'Audit',
        kind: 'protocol',
        tier: 'audit',
        tags: [],
        triggers: [],
        inputs: [],
        outputs: [],
        verify: [],
        requires: [],
        path: '',
        source: 'user',
        domain: '',
        shadows: [],
        issues: [],
      },
    ];
    expect(filterSkills(skills, { kind: 'worker-skill' }).map((s) => s.name)).toEqual(['go-dev']);
    expect(filterSkills(skills, { tier: 'audit' }).map((s) => s.name)).toEqual(['audit']);

    expect(apexEventMatches({ repoPath: '/repo', scope: 'ledger' }, '/repo', 'ledger')).toBe(true);
    expect(apexEventMatches({ repoPath: '/repo', scope: 'ledger' }, '/repo', 'workers')).toBe(
      false,
    );
    expect(apexEventMatches({ repoPath: '/repo', scope: 'all' }, '/repo', 'workers')).toBe(true);
    expect(apexEventMatches({ repoPath: '/other', scope: 'all' }, '/repo', 'workers')).toBe(false);

    expect(parseSkillCsv(' go-dev , , svelte-ui ')).toEqual(['go-dev', 'svelte-ui']);

    expect(isApexAgentSkill({ kind: 'agent' })).toBe(true);
    expect(isApexAgentSkill({ kind: 'orchestrator' })).toBe(true);
    expect(isApexAgentSkill({ kind: 'Orchestrator' })).toBe(true);
    expect(isApexAgentSkill({ kind: 'skill' })).toBe(false);
    expect(isApexAgentSkill({ kind: 'protocol' })).toBe(false);
    expect(isApexAgentSkill({ kind: 'worker-skill' })).toBe(false);
    expect(isApexAgentSkill({ kind: '' })).toBe(false);
  });
});
