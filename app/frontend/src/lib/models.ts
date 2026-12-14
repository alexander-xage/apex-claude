import type {
  ACPUIPrefs,
  AgentInfo,
  ModelRepositorySnapshot,
  ProviderModelCatalog,
  RegisteredModel,
} from './types';

export type EffortLevel = '' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';

export interface SelectOption<T extends string = string> {
  value: T;
  label: string;
}

const EFFORT_LABELS: Record<Exclude<EffortLevel, ''>, string> = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
};

export const HARNESS_EFFORTS: Record<string, readonly SelectOption<EffortLevel>[]> = {
  agy: [
    { value: 'low', label: 'Low' },
    { value: 'medium', label: 'Medium' },
    { value: 'high', label: 'High' },
    { value: 'xhigh', label: 'XHigh' },
    { value: 'max', label: 'Max' },
  ],
  claude: [
    { value: 'low', label: 'Low' },
    { value: 'medium', label: 'Medium' },
    { value: 'high', label: 'High' },
    { value: 'xhigh', label: 'XHigh' },
    { value: 'max', label: 'Max' },
  ],
  codex: [
    { value: 'low', label: 'Low' },
    { value: 'medium', label: 'Medium' },
    { value: 'high', label: 'High' },
    { value: 'xhigh', label: 'XHigh' },
  ],
};

export interface ProviderAccountOption {
  key: string;
  harnessId: string;
  accountId: string;
  accountLabel: string;
  providerName: string;
  available: boolean;
  detail?: string;
  showLabel: boolean;
}

/**
 * Expands each ACP provider into per-account entries using `modelRepo.accounts`.
 * Single-account providers keep compact icon-only display (`showLabel: false`);
 * multi-account providers pop up one selectable button per account (`showLabel: true`).
 */
export function providerAccountOptions(
  agents: readonly AgentInfo[],
  modelRepo?: ModelRepositorySnapshot | null,
): ProviderAccountOption[] {
  const accList = modelRepo?.accounts ?? [];
  const out: ProviderAccountOption[] = [];
  for (const agent of agents) {
    const matching = accList.filter((a) => a.harnessId === agent.id && a.accountId);
    if (matching.length === 0) {
      out.push({
        key: `${agent.id}:`,
        harnessId: agent.id,
        accountId: '',
        accountLabel: '',
        providerName: agent.name,
        available: agent.available,
        detail: agent.detail,
        showLabel: false,
      });
      continue;
    }
    const showLabel = matching.length > 1;
    for (const acc of matching) {
      const accId = acc.accountId ?? '';
      out.push({
        key: `${agent.id}:${accId}`,
        harnessId: agent.id,
        accountId: accId,
        accountLabel: acc.accountLabel || accId,
        providerName: agent.name,
        available: agent.available,
        detail: agent.detail,
        showLabel,
      });
    }
  }
  return out;
}

function accountCatalog(
  harnessId: string,
  accountId: string,
  modelRepo?: ModelRepositorySnapshot | null,
): ProviderModelCatalog | null {
  if (accountId && modelRepo?.accounts) {
    const exact = modelRepo.accounts.find(
      (a) => a.harnessId === harnessId && a.accountId === accountId,
    );
    if (exact) return exact;
  }
  if (modelRepo?.providers) {
    const found = modelRepo.providers.find((p) => p.harnessId === harnessId);
    if (found) return found;
  }
  return null;
}

function providerCatalog(
  harnessId: string,
  modelRepo?: ModelRepositorySnapshot | null,
): { currentModelId?: string; models: RegisteredModel[] } | null {
  const cat = accountCatalog(harnessId, '', modelRepo);
  return cat ? { currentModelId: cat.currentModelId, models: cat.models ?? [] } : null;
}

/**
 * Returns ONLY live-discovered ("acp") and user-registered ("custom") models for a specific
 * harness+account pair (falling back to the provider's active catalog if accountId is empty).
 */
export function modelsForAccount(
  harnessId: string,
  accountId: string,
  modelRepo?: ModelRepositorySnapshot | null,
): readonly SelectOption[] {
  const cat = accountCatalog(harnessId, accountId, modelRepo);
  if (!cat || !cat.models || cat.models.length === 0) return [];
  return cat.models
    .filter((rm) => rm.enabled !== false)
    .map((rm) => ({ value: rm.id, label: rm.name || rm.id }));
}

export function defaultModelForAccount(
  harnessId: string,
  accountId: string,
  acpPrefs?: Record<string, ACPUIPrefs>,
  modelRepo?: ModelRepositorySnapshot | null,
): string {
  const opts = modelsForAccount(harnessId, accountId, modelRepo);
  const configured = acpPrefs?.[harnessId]?.defaultModel?.trim();
  if (configured && (opts.length === 0 || opts.some((o) => o.value === configured))) {
    return configured;
  }
  const cat = accountCatalog(harnessId, accountId, modelRepo);
  if (cat?.currentModelId && opts.some((o) => o.value === cat.currentModelId)) {
    return cat.currentModelId;
  }
  return opts[0]?.value ?? '';
}

export function effortsForAccountModel(
  harnessId: string,
  accountId: string,
  modelId: string,
  modelRepo?: ModelRepositorySnapshot | null,
): readonly SelectOption<EffortLevel>[] {
  const cat = accountCatalog(harnessId, accountId, modelRepo);
  const found = cat?.models?.find((m) => m.id === modelId);
  if (found?.efforts && found.efforts.length > 0) {
    const opts: SelectOption<EffortLevel>[] = [];
    for (const raw of found.efforts) {
      const e = normalizeEffort(raw);
      if (e && !opts.some((o) => o.value === e)) {
        opts.push({ value: e, label: EFFORT_LABELS[e] });
      }
    }
    if (opts.length > 0) return opts;
  }
  return effortsForHarness(harnessId);
}

/**
 * Returns ONLY live-discovered ("acp") and user-registered ("custom") models for harnessId.
 * Models are never curated or seeded statically.
 */
export function modelsForHarness(
  harnessId: string,
  modelRepo?: ModelRepositorySnapshot | null,
): readonly SelectOption[] {
  const cat = providerCatalog(harnessId, modelRepo);
  if (!cat || cat.models.length === 0) return [];
  return cat.models
    .filter((rm) => rm.enabled !== false)
    .map((rm) => ({ value: rm.id, label: rm.name || rm.id }));
}

export function effortsForHarness(harnessId: string): readonly SelectOption<EffortLevel>[] {
  return HARNESS_EFFORTS[harnessId] ?? HARNESS_EFFORTS.agy;
}

/**
 * Returns the effort levels reported by the ACP for modelId when available,
 * falling back to the harness's supported effort levels.
 */
export function effortsForModel(
  harnessId: string,
  modelId: string,
  modelRepo?: ModelRepositorySnapshot | null,
): readonly SelectOption<EffortLevel>[] {
  const cat = providerCatalog(harnessId, modelRepo);
  const found = cat?.models.find((m) => m.id === modelId);
  if (found?.efforts && found.efforts.length > 0) {
    const opts: SelectOption<EffortLevel>[] = [];
    for (const raw of found.efforts) {
      const e = normalizeEffort(raw);
      if (e && !opts.some((o) => o.value === e)) {
        opts.push({ value: e, label: EFFORT_LABELS[e] });
      }
    }
    if (opts.length > 0) return opts;
  }
  return effortsForHarness(harnessId);
}

export function defaultModelForHarness(
  harnessId: string,
  acpPrefs?: Record<string, ACPUIPrefs>,
  modelRepo?: ModelRepositorySnapshot | null,
): string {
  const opts = modelsForHarness(harnessId, modelRepo);
  const configured = acpPrefs?.[harnessId]?.defaultModel?.trim();
  if (configured && (opts.length === 0 || opts.some((o) => o.value === configured))) {
    return configured;
  }
  const cat = providerCatalog(harnessId, modelRepo);
  if (cat?.currentModelId && opts.some((o) => o.value === cat.currentModelId)) {
    return cat.currentModelId;
  }
  return opts[0]?.value ?? '';
}

export function defaultEffortForHarness(
  harnessId: string,
  acpPrefs?: Record<string, ACPUIPrefs>,
  modelId = '',
  modelRepo?: ModelRepositorySnapshot | null,
): EffortLevel {
  const opts = modelId
    ? effortsForModel(harnessId, modelId, modelRepo)
    : effortsForHarness(harnessId);
  const configured = normalizeEffort(acpPrefs?.[harnessId]?.defaultEffort ?? '');
  if (configured && opts.some((o) => o.value === configured)) {
    return configured;
  }
  if (opts.some((o) => o.value === 'medium')) {
    return 'medium';
  }
  return opts[0]?.value ?? 'medium';
}

export function normalizeEffort(raw: string): EffortLevel {
  switch (raw.trim().toLowerCase()) {
    case 'low':
      return 'low';
    case 'med':
    case 'medium':
      return 'medium';
    case 'high':
      return 'high';
    case 'xhigh':
    case 'extra-high':
    case 'extra_high':
      return 'xhigh';
    case 'max':
      return 'max';
    default:
      return '';
  }
}

/**
 * Splits a potentially combined model+effort string (e.g. "claude-sonnet-4-6:high",
 * "Gemini 4 Neon (Medium)", "o3-xhigh") into separate model and effort fields.
 */
export function splitModelAndEffort(
  rawModel: string,
  rawEffort = '',
): { model: string; effort: EffortLevel } {
  let model = rawModel.trim();
  let effort = normalizeEffort(rawEffort);
  if (!model) return { model: '', effort };

  const paren = /^(.*?)\s*\(([^()]+)\)\s*$/.exec(model);
  if (paren) {
    const parsed = normalizeEffort(paren[2]);
    if (parsed) {
      return { model: paren[1].trim(), effort: effort || parsed };
    }
  }

  for (const sep of [':', '@', '-', ' ']) {
    const idx = model.lastIndexOf(sep);
    if (idx > 0) {
      const parsed = normalizeEffort(model.slice(idx + 1));
      if (parsed) {
        const prefix = model.slice(0, idx).trim();
        if (prefix) {
          return { model: prefix, effort: effort || parsed };
        }
      }
    }
  }

  return { model, effort };
}
