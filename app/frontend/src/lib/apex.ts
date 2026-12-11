import type {
  AgentLedger,
  ApexChangedEvent,
  LedgerItem,
  SkillSummary,
  WorkerInfo,
  Workspace,
} from './types';

export type CloseReasonPrefix = 'done' | 'dropped';

/**
 * Matches backend Conventional Commits validation (`type(scope)?!?: summary`).
 */
const CONVENTIONAL_COMMIT_RE = /^[a-z0-9][a-z0-9-]*(\([^)\r\n]+\))?!?: [^\r\n]+$/;

export function isConventionalCommitMessage(message: string): boolean {
  return CONVENTIONAL_COMMIT_RE.test(message.trim());
}

export function defaultMergeMessage(worker: WorkerInfo, conventional: boolean): string {
  if (conventional) {
    const scope = worker.slug ? `(${worker.slug})` : '';
    return `feat${scope}: merge worker ${worker.id}`;
  }
  return `Merge worker ${worker.id} (${worker.slug}) into ${worker.base}`;
}

export function formatLedgerId(id: number): string {
  if (!Number.isFinite(id) || id < 0) return String(id);
  return String(Math.trunc(id)).padStart(3, '0');
}

export function formatCloseReason(prefix: CloseReasonPrefix, summary: string): string {
  const clean = summary.trim();
  if (!clean) return '';
  const lower = clean.toLowerCase();
  if (lower.startsWith('done:') || lower.startsWith('dropped:')) {
    return clean;
  }
  return `${prefix}: ${clean}`;
}

/**
 * Picks the active repo path for the current workspace:
 * - For single-repo / multi-repo workspaces: preserves `preferredPath` if it belongs to `workspace.repos`,
 *   otherwise selects the first repo.
 * - For plain directory workspaces (no repos): returns `workspace.roots[0]` so `GetRepoOverview` can report
 *   a clean non-git / no-apex state.
 */
export function resolveSelectedRepoPath(
  workspace: Workspace | null,
  preferredPath: string,
): string {
  if (!workspace) return '';
  if (workspace.repos.length > 0) {
    if (preferredPath && workspace.repos.some((r) => r.path === preferredPath)) {
      return preferredPath;
    }
    return workspace.repos[0].path;
  }
  return workspace.roots[0] ?? '';
}

export function resolveSelectedAgent(
  agents: AgentLedger[],
  preferredAgent: string,
): string {
  if (agents.length === 0) return '';
  if (preferredAgent && agents.some((a) => a.agent === preferredAgent)) {
    return preferredAgent;
  }
  const healthy = agents.find((a) => !a.error);
  return (healthy ?? agents[0]).agent;
}

export function filterLedgerItems(
  items: LedgerItem[],
  options: { showClosed: boolean; query?: string },
): LedgerItem[] {
  const q = (options.query ?? '').trim().toLowerCase();
  return items.filter((item) => {
    if (!options.showClosed && item.status === 'closed') {
      return false;
    }
    if (!q) return true;
    return (
      item.title.toLowerCase().includes(q) ||
      formatLedgerId(item.id).includes(q) ||
      item.kind.toLowerCase().includes(q) ||
      item.status.toLowerCase().includes(q)
    );
  });
}

export function filterWorkers(workers: WorkerInfo[], showRemoved: boolean): WorkerInfo[] {
  if (showRemoved) return workers;
  return workers.filter((w) => w.state !== 'removed');
}

export function filterSkills(
  skills: SkillSummary[],
  filters: { kind?: string; tier?: string },
): SkillSummary[] {
  const kind = (filters.kind ?? '').trim().toLowerCase();
  const tier = (filters.tier ?? '').trim().toLowerCase();
  return skills.filter((s) => {
    if (kind && s.kind.toLowerCase() !== kind) return false;
    if (tier && (s.tier ?? '').toLowerCase() !== tier) return false;
    return true;
  });
}

export interface MergeEligibility {
  allowed: boolean;
  reason?: string;
}

export function canMergeWorker(worker: WorkerInfo): MergeEligibility {
  if (worker.state === 'merged') {
    return { allowed: false, reason: 'Already merged' };
  }
  if (worker.state === 'removed') {
    return { allowed: false, reason: 'Worker removed' };
  }
  if (worker.liveError) {
    return { allowed: false, reason: worker.liveError };
  }
  const worktreeOk =
    worker.worktreeState === 'ok' ||
    (worker.external && (worker.worktreeState === 'missing' || worker.worktreeState === 'branch'));
  if (!worktreeOk) {
    return {
      allowed: false,
      reason: `Worktree is ${worker.worktreeState || 'unavailable'}`,
    };
  }
  if (worker.dirty > 0) {
    return {
      allowed: false,
      reason: `${worker.dirty} uncommitted change${worker.dirty === 1 ? '' : 's'}`,
    };
  }
  if (worker.ahead === 0) {
    return { allowed: false, reason: 'No commits ahead of base' };
  }
  return { allowed: true };
}

/**
 * Parses a worker's optional `item` field (`"005"` or `"agent/005"`) into `{ agent, itemId }`.
 */
export function parseWorkerItemRef(
  itemRef: string | undefined,
  defaultAgent: string,
): { agent: string; itemId: number } | null {
  const clean = (itemRef ?? '').trim();
  if (!clean) return null;
  const slash = clean.indexOf('/');
  if (slash > 0) {
    const agent = clean.slice(0, slash).trim();
    const idStr = clean.slice(slash + 1).trim();
    if (!agent || !/^\d+$/.test(idStr)) return null;
    const itemId = Number.parseInt(idStr, 10);
    return itemId > 0 ? { agent, itemId } : null;
  }
  if (!/^\d+$/.test(clean) || !defaultAgent) return null;
  const itemId = Number.parseInt(clean, 10);
  return itemId > 0 ? { agent: defaultAgent, itemId } : null;
}

export function apexEventMatches(
  event: ApexChangedEvent | null,
  canonicalRoot: string,
  targetScope: 'ledger' | 'workers',
): boolean {
  if (!event || !canonicalRoot) return false;
  if (event.repoPath !== canonicalRoot) return false;
  return event.scope === 'all' || event.scope === targetScope;
}

export function parseSkillCsv(input: string): string[] {
  return input
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
}

/**
 * Returns true only for Apex Agent role skills (`agent` or `orchestrator`),
 * excluding default/user harness skills, protocol skills, and worker-skills.
 */
export function isApexAgentSkill(skill: Pick<SkillSummary, 'kind'>): boolean {
  const kind = (skill.kind ?? '').trim().toLowerCase();
  return kind === 'agent' || kind === 'orchestrator';
}
