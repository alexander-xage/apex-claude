import { describe, expect, it } from 'vitest';
import {
  defaultEffortForHarness,
  defaultModelForHarness,
  effortsForHarness,
  effortsForModel,
  modelsForAccount,
  modelsForHarness,
  providerAccountOptions,
  splitModelAndEffort,
} from './models';
import type { ModelRepositorySnapshot } from './types';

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

  it('returns no curated models before discovery and resolves live discovered models & efforts', () => {
    for (const id of ['agy', 'claude', 'codex']) {
      expect(modelsForHarness(id, null)).toEqual([]);
      expect(effortsForHarness(id).every((e) => e.value !== '')).toBe(true);
    }

    const repo: ModelRepositorySnapshot = {
      version: 1,
      path: '/tmp/models.json',
      providers: [
        {
          harnessId: 'agy',
          name: 'Antigravity',
          badge: 'AGY',
          currentModelId: 'gemini-4-neon',
          models: [
            {
              id: 'gemini-4-neon',
              name: 'Gemini 4 Neon',
              source: 'acp',
              enabled: true,
              efforts: ['low', 'medium', 'high', 'xhigh'],
            },
            {
              id: 'gemini-disabled',
              name: 'Disabled Model',
              source: 'acp',
              enabled: false,
            },
          ],
        },
      ],
    };

    expect(modelsForHarness('agy', repo)).toEqual([
      { value: 'gemini-4-neon', label: 'Gemini 4 Neon' },
    ]);
    expect(effortsForModel('agy', 'gemini-4-neon', repo).map((e) => e.value)).toEqual([
      'low',
      'medium',
      'high',
      'xhigh',
    ]);
    expect(defaultModelForHarness('agy', undefined, repo)).toBe('gemini-4-neon');
    expect(defaultEffortForHarness('agy', { agy: { defaultEffort: 'xhigh' } }, 'gemini-4-neon', repo)).toBe('xhigh');
  });

  it('expands multi-account providers and isolates models per account', () => {
    const repo: ModelRepositorySnapshot = {
      version: 1,
      path: '/tmp/models.json',
      providers: [],
      accounts: [
        {
          harnessId: 'claude',
          accountId: 'acc-1',
          accountLabel: 'Personal',
          name: 'Claude Code',
          badge: 'CLD',
          currentModelId: 'claude-opus-5-5',
          models: [{ id: 'claude-opus-5-5', name: 'Opus 5.5', source: 'acp', enabled: true }],
        },
        {
          harnessId: 'claude',
          accountId: 'acc-2',
          accountLabel: 'Work',
          name: 'Claude Code',
          badge: 'CLD',
          currentModelId: 'claude-fable-5-2',
          models: [{ id: 'claude-fable-5-2', name: 'Fable 5.2', source: 'acp', enabled: true }],
        },
      ],
    };

    const opts = providerAccountOptions(
      [{ id: 'claude', name: 'Claude Code', badge: 'CLD', available: true }],
      repo,
    );
    expect(opts).toHaveLength(2);
    expect(opts[0]).toMatchObject({ harnessId: 'claude', accountId: 'acc-1', accountLabel: 'Personal', showLabel: true });
    expect(opts[1]).toMatchObject({ harnessId: 'claude', accountId: 'acc-2', accountLabel: 'Work', showLabel: true });

    expect(modelsForAccount('claude', 'acc-1', repo)).toEqual([{ value: 'claude-opus-5-5', label: 'Opus 5.5' }]);
    expect(modelsForAccount('claude', 'acc-2', repo)).toEqual([{ value: 'claude-fable-5-2', label: 'Fable 5.2' }]);
  });
});
