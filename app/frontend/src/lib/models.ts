import type { ACPUIPrefs } from './types';

export type EffortLevel = '' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';

export interface SelectOption<T extends string = string> {
  value: T;
  label: string;
}

export const HARNESS_MODELS: Record<string, readonly SelectOption[]> = {
  agy: [
    { value: 'gemini-4-neon', label: 'Gemini 4 Neon' },
    { value: 'gemini-3.1-pro', label: 'Gemini 3.1 Pro' },
    { value: 'gemini-3-flash', label: 'Gemini 3 Flash' },
  ],
  claude: [
    { value: 'claude-sonnet-4-6', label: 'Sonnet 4.6' },
    { value: 'claude-opus-4-6', label: 'Opus 4.6' },
    { value: 'claude-haiku-4-5', label: 'Haiku 4.5' },
  ],
  codex: [
    { value: 'gpt-5.3-codex', label: 'GPT-5.3 Codex' },
    { value: 'o3', label: 'o3' },
    { value: 'o4-mini', label: 'o4-mini' },
  ],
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
    { value: 'max', label: 'Max' },
  ],
  codex: [
    { value: 'low', label: 'Low' },
    { value: 'medium', label: 'Medium' },
    { value: 'high', label: 'High' },
    { value: 'xhigh', label: 'XHigh' },
  ],
};

export function modelsForHarness(harnessId: string): readonly SelectOption[] {
  return HARNESS_MODELS[harnessId] ?? HARNESS_MODELS.agy;
}

export function effortsForHarness(harnessId: string): readonly SelectOption<EffortLevel>[] {
  return HARNESS_EFFORTS[harnessId] ?? HARNESS_EFFORTS.agy;
}

export function defaultModelForHarness(
  harnessId: string,
  acpPrefs?: Record<string, ACPUIPrefs>,
): string {
  const configured = acpPrefs?.[harnessId]?.defaultModel?.trim();
  if (configured) return configured;
  return modelsForHarness(harnessId)[0]?.value ?? '';
}

export function defaultEffortForHarness(
  harnessId: string,
  acpPrefs?: Record<string, ACPUIPrefs>,
): EffortLevel {
  const opts = effortsForHarness(harnessId);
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
