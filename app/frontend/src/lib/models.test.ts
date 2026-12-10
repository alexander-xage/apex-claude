import { describe, expect, it } from 'vitest';
import {
  defaultEffortForHarness,
  defaultModelForHarness,
  effortsForHarness,
  modelsForHarness,
  splitModelAndEffort,
} from './models';

describe('splitModelAndEffort', () => {
  it('splits combined model and effort formats into separate fields', () => {
    expect(splitModelAndEffort('claude-sonnet-4-6:high')).toEqual({
      model: 'claude-sonnet-4-6',
      effort: 'high',
    });
    expect(splitModelAndEffort('Gemini 4 Neon (Medium)')).toEqual({
      model: 'Gemini 4 Neon',
      effort: 'medium',
    });
    expect(splitModelAndEffort('o3-xhigh')).toEqual({
      model: 'o3',
      effort: 'xhigh',
    });
    expect(splitModelAndEffort('claude-opus-4-6:low', 'max')).toEqual({
      model: 'claude-opus-4-6',
      effort: 'max',
    });
  });

  it('omits empty Default options and resolves per-ACP defaults from settings', () => {
    for (const id of ['agy', 'claude', 'codex']) {
      expect(modelsForHarness(id).every((m) => m.value !== '')).toBe(true);
      expect(effortsForHarness(id).every((e) => e.value !== '')).toBe(true);
    }
    expect(defaultModelForHarness('claude')).toBe('claude-sonnet-4-6');
    expect(defaultEffortForHarness('claude')).toBe('medium');
    expect(
      defaultModelForHarness('claude', { claude: { defaultModel: 'claude-opus-4-6' } }),
    ).toBe('claude-opus-4-6');
    expect(
      defaultEffortForHarness('claude', { claude: { defaultEffort: 'max' } }),
    ).toBe('max');
  });
});
