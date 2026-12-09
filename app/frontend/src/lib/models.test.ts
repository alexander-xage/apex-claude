import { describe, expect, it } from 'vitest';
import { splitModelAndEffort } from './models';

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
});
